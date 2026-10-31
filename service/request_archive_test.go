package service

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func enableTestRequestArchive(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	originalEnabled, originalDir := constant.RequestArchiveEnabled, constant.RequestArchiveDir
	originalKeepDays, originalKeepCount := constant.RequestArchiveKeepDays, constant.RequestArchiveKeepCount
	constant.RequestArchiveEnabled = true
	constant.RequestArchiveDir = root
	constant.RequestArchiveKeepDays, constant.RequestArchiveKeepCount = 0, 0
	t.Cleanup(func() {
		constant.RequestArchiveEnabled = originalEnabled
		constant.RequestArchiveDir = originalDir
		constant.RequestArchiveKeepDays, constant.RequestArchiveKeepCount = originalKeepDays, originalKeepCount
	})
	return root
}

func newArchiveTestContext(t *testing.T, body []byte) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	request.Header.Set("Content-Type", "application/json")
	storage, err := common.CreateBodyStorage(body)
	require.NoError(t, err)
	c.Request = request
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.RequestIdKey, "req-archive-test")
	c.Set("use_channel", []string{"7"})
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	AttachRequestArchiveCollector(c)
	relayInfo := &relaycommon.RelayInfo{
		OriginModelName: "gpt-test",
		UsingGroup:      "default",
		RetryIndex:      1,
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gpt-upstream"},
	}
	return c, relayInfo
}

func waitForArchiveFiles(t *testing.T, dir string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(dir, "meta.json")); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("archive files were not written into %s", dir)
}

func TestSaveFailedRequestArchiveWritesBodyAndUpstreamError(t *testing.T) {
	root := enableTestRequestArchive(t)
	body := []byte(`{"model":"gpt-test","messages":[]}`)
	c, relayInfo := newArchiveTestContext(t, body)
	requestArchiveCollectorFromContext(c.Request.Context()).recordUpstreamError(http.StatusBadRequest, "application/json", []byte(`{"error":{"message":"bad"}}`))

	dir, ok := saveFailedRequestArchive(c, relayInfo, types.NewOpenAIError(errors.New("upstream bad request"), types.ErrorCodeBadResponseStatusCode, http.StatusBadRequest))
	require.True(t, ok)
	assert.Contains(t, dir, root)
	waitForArchiveFiles(t, dir)

	savedBody, err := os.ReadFile(filepath.Join(dir, "request.body"))
	require.NoError(t, err)
	assert.Equal(t, body, savedBody)
	savedUpstream, err := os.ReadFile(filepath.Join(dir, "upstream_error.txt"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"error":{"message":"bad"}}`, string(savedUpstream))
	metaBytes, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	require.NoError(t, err)
	var meta archivedRequestMeta
	require.NoError(t, common.Unmarshal(metaBytes, &meta))
	assert.Equal(t, "req-archive-test", meta.RequestID)
	assert.Equal(t, "gpt-test", meta.Model)
	assert.Equal(t, "gpt-upstream", meta.UpstreamModel)
	assert.Equal(t, 2, meta.Attempts)
	assert.True(t, meta.RequestBodySaved)
	assert.Equal(t, http.StatusBadRequest, meta.UpstreamErrorStatus)
}

func TestSaveFailedRequestArchiveSkipsLocalAndRateLimitedFailures(t *testing.T) {
	enableTestRequestArchive(t)
	body := []byte(`{"model":"gpt-test"}`)

	c, relayInfo := newArchiveTestContext(t, body)
	_, ok := saveFailedRequestArchive(c, relayInfo, types.NewOpenAIError(errors.New("upstream failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway))
	assert.False(t, ok, "a failure without an upstream response must not be archived")

	c, relayInfo = newArchiveTestContext(t, body)
	requestArchiveCollectorFromContext(c.Request.Context()).recordUpstreamError(http.StatusTooManyRequests, "application/json", []byte(`{"error":"slow down"}`))
	_, ok = saveFailedRequestArchive(c, relayInfo, types.NewOpenAIError(errors.New("rate limited"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests))
	assert.False(t, ok, "a rate-limited upstream response must not be archived")
}

// 含完整请求正文的存档必须使用 0700 目录与 0600 文件，不依赖进程 umask。
func TestWriteRequestArchiveUsesPrivatePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不支持 Unix 权限位")
	}
	dir := filepath.Join(t.TempDir(), "2026-01-01", "sample")
	require.NoError(t, writeRequestArchive(dir, bytes.NewReader([]byte(`{"prompt":"secret"}`)), []byte(`{"error":"x"}`), []byte(`{"k":1}`)))

	dirInfo, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())

	for _, name := range []string{"request.body", "upstream_error.txt", "meta.json"} {
		info, statErr := os.Stat(filepath.Join(dir, name))
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "%s 必须为 0600", name)
	}
}

func TestCleanupRequestArchivesAppliesDayAndCountLimits(t *testing.T) {
	root := t.TempDir()
	writeArchive := func(day, name string, modTime time.Time) string {
		dir := filepath.Join(root, day, name)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "meta.json"), []byte("{}"), 0o644))
		require.NoError(t, os.Chtimes(dir, modTime, modTime))
		return dir
	}

	today := time.Now().Format("2006-01-02")
	oldDay := time.Now().AddDate(0, 0, -40).Format("2006-01-02")
	expired := writeArchive(oldDay, "expired", time.Now().AddDate(0, 0, -40))
	keepNew := writeArchive(today, "keep-new", time.Now())
	keepOld := writeArchive(today, "keep-old", time.Now().Add(-2*time.Hour))

	cleanupRequestArchivesIn(root, 30, 0)
	_, err := os.Stat(expired)
	assert.True(t, os.IsNotExist(err), "archives older than the day limit must be removed")
	assert.DirExists(t, keepNew)

	cleanupRequestArchivesIn(root, 0, 1)
	_, err = os.Stat(keepOld)
	assert.True(t, os.IsNotExist(err), "the oldest archives beyond the count limit must be removed")
	assert.DirExists(t, keepNew)
}

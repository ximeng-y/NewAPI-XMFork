package common

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewReplayableBodyReaderKeepsStorageLifecycleWithCaller(t *testing.T) {
	payload := []byte(`{"model":"test-model","input":"hello"}`)
	storage, err := CreateBodyStorage(payload)
	require.NoError(t, err)
	defer storage.Close()

	body := NewReplayableBodyReader(storage)
	assert.EqualValues(t, len(payload), body.Size())
	_, exposesCloser := any(body).(io.Closer)
	assert.False(t, exposesCloser, "the request body must not expose the storage closer")

	req, err := http.NewRequest(http.MethodPost, "https://example.com", body)
	require.NoError(t, err)
	require.NoError(t, req.Body.Close())

	replayBody, err := body.NewReader()
	require.NoError(t, err, "closing the HTTP request body must not close the storage")
	replay, err := io.ReadAll(replayBody)
	require.NoError(t, err)
	require.NoError(t, replayBody.Close())
	assert.Equal(t, payload, replay)

	require.NoError(t, storage.Close())
	_, err = body.NewReader()
	require.ErrorIs(t, err, ErrStorageClosed)
}

// 请求结束后存档可能仍持有磁盘 reader；文件删除必须等到 reader 关闭，
// 否则 Windows 上删除失败且不再重试，明文 body-*.tmp 会永久残留。
func TestDiskStorageDefersFileRemovalUntilReadersClose(t *testing.T) {
	payload := []byte(`{"model":"test-model","input":"hello"}`)
	previous := GetDiskCacheConfig()
	SetDiskCacheConfig(DiskCacheConfig{
		Enabled:     true,
		ThresholdMB: 0,
		MaxSizeMB:   1,
		Path:        t.TempDir(),
	})
	t.Cleanup(func() { SetDiskCacheConfig(previous) })

	baseline := GetDiskCacheStats()
	storage, err := CreateBodyStorageFromReader(bytes.NewReader(payload), int64(len(payload)), int64(len(payload)))
	require.NoError(t, err)
	require.True(t, storage.IsDisk())
	disk := storage.(*diskStorage)

	reader, err := storage.NewReader()
	require.NoError(t, err)

	require.NoError(t, storage.Close())
	_, statErr := os.Stat(disk.filePath)
	require.NoError(t, statErr, "存储关闭后 reader 未关闭前，文件应当仍在")

	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, payload, got, "存储关闭后，独立 reader 仍必须可读完整内容")
	require.NoError(t, reader.Close())

	_, statErr = os.Stat(disk.filePath)
	assert.True(t, os.IsNotExist(statErr), "最后一个 reader 关闭后文件必须被删除")

	after := GetDiskCacheStats()
	assert.Equal(t, baseline.ActiveDiskFiles, after.ActiveDiskFiles, "只有文件真正删除后才扣减统计")
	assert.Equal(t, baseline.CurrentDiskUsageBytes, after.CurrentDiskUsageBytes)
}

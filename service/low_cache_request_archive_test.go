package service

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func lowCacheTestSettings() operation_setting.LogSettingSnapshot {
	return operation_setting.LogSettingSnapshot{
		LowCacheArchiveEnabled:          true,
		LowCacheArchiveThresholdPercent: 50,
		LowCacheArchiveMinInputTokens:   4096,
		LowCacheArchiveRetentionDays:    7,
		LowCacheArchiveMaxStorageMiB:    1024,
	}
}

func lowCacheTestInfo(cacheRead, inputTotal int64) *relaycommon.RelayInfo {
	info := &relaycommon.RelayInfo{}
	info.EnsureCacheUsageEvidence(relaycommon.CacheUsageSourceOpenAIChat)
	info.CacheUsage.CacheReadReported = true
	info.CacheUsage.CacheReadTokens = cacheRead
	info.CacheUsage.InputTokensKnown = true
	info.CacheUsage.InputTokensTotal = inputTotal
	return info
}

// 阈值是严格小于：命中率正好等于阈值不算低命中；阈值 0 时不匹配任何请求。
func TestJudgeLowCacheArchiveThresholdIsStrict(t *testing.T) {
	settings := lowCacheTestSettings()

	// 5000/10000 正好是 50%
	atThreshold := JudgeLowCacheArchive(lowCacheTestInfo(5000, 10000), settings)
	assert.Equal(t, LowCacheClassificationNormal, atThreshold.Classification)
	assert.False(t, atThreshold.ShouldSave)
	assert.Equal(t, LowCacheArchiveReasonRateNotLow, atThreshold.Reason)

	below := JudgeLowCacheArchive(lowCacheTestInfo(4999, 10000), settings)
	assert.Equal(t, LowCacheClassificationLowHit, below.Classification)
	assert.True(t, below.ShouldSave)
}

// 阈值为 0 时，显式零命中也保留诊断，但绝不满足严格小于条件。
func TestJudgeLowCacheArchiveZeroThresholdSamplesNothing(t *testing.T) {
	settings := lowCacheTestSettings()
	settings.LowCacheArchiveThresholdPercent = 0

	decision := JudgeLowCacheArchive(lowCacheTestInfo(0, 8192), settings)
	assert.Equal(t, LowCacheClassificationZeroHit, decision.Classification)
	assert.False(t, decision.ShouldSave, "命中率 0 不严格小于阈值 0")
	assert.Equal(t, LowCacheArchiveReasonRateNotLow, decision.Reason)
}

// 明确上报的 0 读取判为 zero_hit，但仍需满足最小完整输入。
func TestJudgeLowCacheArchiveZeroHitStillNeedsMinInput(t *testing.T) {
	settings := lowCacheTestSettings()

	small := JudgeLowCacheArchive(lowCacheTestInfo(0, 4095), settings)
	assert.Equal(t, LowCacheClassificationZeroHit, small.Classification)
	assert.False(t, small.ShouldSave)
	assert.Equal(t, LowCacheArchiveReasonInputBelowMin, small.Reason)

	large := JudgeLowCacheArchive(lowCacheTestInfo(0, 4096), settings)
	assert.Equal(t, LowCacheClassificationZeroHit, large.Classification)
	assert.True(t, large.ShouldSave, "4096 正好达到下限，应当留样")
}

// 未知统计不能被当作 0 命中，也不应产生留样。
func TestJudgeLowCacheArchiveUnknownEvidenceIsNotZeroHit(t *testing.T) {
	settings := lowCacheTestSettings()
	info := &relaycommon.RelayInfo{}
	// 只给出缓存读取，没有完整输入分母
	info.EnsureCacheUsageEvidence(relaycommon.CacheUsageSourceOpenAIChat)
	info.CacheUsage.CacheReadReported = true

	decision := JudgeLowCacheArchive(info, settings)
	assert.True(t, decision.InScope)
	assert.Equal(t, LowCacheClassificationUnknown, decision.Classification)
	assert.False(t, decision.ShouldSave)
	assert.Equal(t, LowCacheArchiveReasonUsageUnknown, decision.Reason)
}

// 关闭开关时仍然给出诊断，但不留样。
func TestJudgeLowCacheArchiveDisabledStillDiagnoses(t *testing.T) {
	settings := lowCacheTestSettings()
	settings.LowCacheArchiveEnabled = false

	decision := JudgeLowCacheArchive(lowCacheTestInfo(0, 9000), settings)
	assert.Equal(t, LowCacheClassificationZeroHit, decision.Classification)
	assert.False(t, decision.ShouldSave)
	assert.Equal(t, LowCacheArchiveReasonDisabled, decision.Reason)
}

// 未纳入留样范围的请求不产生诊断元数据。
func TestJudgeLowCacheArchiveWithoutEvidenceIsOutOfScope(t *testing.T) {
	decision := JudgeLowCacheArchive(&relaycommon.RelayInfo{}, lowCacheTestSettings())
	assert.False(t, decision.InScope)
}

// 流式请求必须正常完成才允许留样。
func TestLowCacheArchiveResponseCompleteRequiresCleanStreamEnd(t *testing.T) {
	nonStream := &relaycommon.RelayInfo{}
	assert.True(t, LowCacheArchiveResponseComplete(nonStream), "非流式请求没有额外完成条件")

	noStatus := &relaycommon.RelayInfo{IsStream: true}
	assert.False(t, LowCacheArchiveResponseComplete(noStatus), "流式请求缺少 StreamStatus 时不算完成")

	status := relaycommon.NewStreamStatus()
	status.MarkCompleted()
	status.EndReason = relaycommon.StreamEndReasonDone
	completed := &relaycommon.RelayInfo{IsStream: true, StreamStatus: status}
	assert.True(t, LowCacheArchiveResponseComplete(completed))
	require.Equal(t, relaycommon.ResponseOutcomeCompleted, status.OutcomeSnapshot().Response)

	clientGone := relaycommon.NewStreamStatus()
	clientGone.MarkCompleted()
	clientGone.EndReason = relaycommon.StreamEndReasonClientGone
	assert.False(t, LowCacheArchiveResponseComplete(&relaycommon.RelayInfo{IsStream: true, StreamStatus: clientGone}), "客户端中断不算完成")

	withError := relaycommon.NewStreamStatus()
	withError.MarkCompleted()
	withError.EndReason = relaycommon.StreamEndReasonDone
	withError.RecordError("upstream reported an error frame")
	assert.False(t, LowCacheArchiveResponseComplete(&relaycommon.RelayInfo{IsStream: true, StreamStatus: withError}), "出现流内错误时不算完成")
}

func prepareLowCacheArchiveTestRoot(t *testing.T) {
	t.Helper()
	oldDir := constant.RequestArchiveDir
	constant.RequestArchiveDir = t.TempDir()
	lowCacheArchiveUsedBytes.Store(0)
	lowCacheArchiveWake = nil
	t.Cleanup(func() {
		constant.RequestArchiveDir = oldDir
		lowCacheArchiveUsedBytes.Store(0)
		lowCacheArchiveWake = nil
	})
}

func createLowCacheArchiveTestPackage(
	t *testing.T,
	date string,
	sampleID string,
	savedAt time.Time,
	body string,
) (string, int64) {
	t.Helper()
	ref := date + "/" + sampleID
	dir, ok := lowCacheArchiveFinalDir(ref)
	require.True(t, ok)
	require.NoError(t, os.MkdirAll(dir, 0o700))

	meta := lowCacheArchiveMeta{
		Version:           lowCacheArchiveMetaVersionV2,
		RequestID:         "request-" + sampleID,
		CreatedAt:         savedAt.Unix(),
		ExpiresAt:         savedAt.Add(7 * 24 * time.Hour).Unix(),
		OriginalBodyBytes: int64(len(body)),
		GzipBodyBytes:     int64(len(body)),
	}
	metaBytes, err := common.Marshal(meta)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, lowCacheArchiveBodyFileName), []byte(body), 0o600))
	metaPath := filepath.Join(dir, lowCacheArchiveMetaFileName)
	require.NoError(t, os.WriteFile(metaPath, metaBytes, 0o600))
	require.NoError(t, os.Chtimes(metaPath, savedAt, savedAt))

	size, err := lowCacheArchivePathSize(dir)
	require.NoError(t, err)
	return ref, size
}

func setLowCacheArchiveMaxStorageMiB(t *testing.T, value int) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	setting := operation_setting.GetLogSetting()
	previous := setting.LowCacheArchiveMaxStorageMiB
	setting.LowCacheArchiveMaxStorageMiB = value
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		setting.LowCacheArchiveMaxStorageMiB = previous
		common.OptionMapRWMutex.Unlock()
	})
}

func TestLowCacheArchiveWritePublishesBeforeCapacityReclaim(t *testing.T) {
	prepareLowCacheArchiveTestRoot(t)
	limit := operation_setting.GetLowCacheArchiveSnapshot().LowCacheArchiveMaxStorageBytes()
	lowCacheArchiveUsedBytes.Store(limit - 1)
	lowCacheArchiveWake = make(chan struct{}, 1)

	now := time.Now()
	ref := now.UTC().Format("2006-01-02") + "/0000000000000001"
	finalDir, ok := lowCacheArchiveFinalDir(ref)
	require.True(t, ok)
	body := strings.Repeat("a", 4096)
	job := &lowCacheArchiveJob{
		ref:           ref,
		finalDir:      finalDir,
		tempDir:       filepath.Join(lowCacheArchiveTempRoot(), "job"),
		body:          io.NopCloser(strings.NewReader(body)),
		expectedBytes: int64(len(body)),
		meta: lowCacheArchiveMeta{
			Version:           lowCacheArchiveMetaVersionV2,
			RequestID:         "request-capacity",
			CreatedAt:         now.Unix(),
			ExpiresAt:         now.Add(24 * time.Hour).Unix(),
			OriginalBodyBytes: int64(len(body)),
		},
	}

	lowCacheArchiveWrite(job)

	require.True(t, hasLowCacheArchiveSample(ref, int64(len(body))))
	assert.Greater(t, lowCacheArchiveUsedBytes.Load(), limit)
	assert.Len(t, lowCacheArchiveWake, 1)
}

func TestCleanupLowCacheArchivesUsesStrictCapacityBoundary(t *testing.T) {
	prepareLowCacheArchiveTestRoot(t)
	now := time.Now().UTC()
	oldDate := now.AddDate(0, 0, -1).Format("2006-01-02")
	currentDate := now.Format("2006-01-02")
	oldBody := "old-body"

	oldRef1, oldSize1 := createLowCacheArchiveTestPackage(t, oldDate, "0000000000000001", now.Add(-25*time.Hour), oldBody)
	oldRef2, oldSize2 := createLowCacheArchiveTestPackage(t, oldDate, "0000000000000002", now.Add(-24*time.Hour), oldBody)
	currentRef, currentSize := createLowCacheArchiveTestPackage(t, currentDate, "0000000000000003", now.Add(-time.Hour), "current-body")
	total := oldSize1 + oldSize2 + currentSize

	cleanupLowCacheArchivesAt(now, total)
	assert.True(t, hasLowCacheArchiveSample(oldRef1, int64(len(oldBody))))
	assert.True(t, hasLowCacheArchiveSample(oldRef2, int64(len(oldBody))))
	assert.True(t, hasLowCacheArchiveSample(currentRef, int64(len("current-body"))))

	cleanupLowCacheArchivesAt(now, total-1)
	assert.False(t, hasLowCacheArchiveSample(oldRef1, int64(len(oldBody))))
	assert.False(t, hasLowCacheArchiveSample(oldRef2, int64(len(oldBody))))
	assert.True(t, hasLowCacheArchiveSample(currentRef, int64(len("current-body"))))
	assert.True(t, hasLowCacheArchiveEvictedMarker(oldRef1))
	assert.True(t, hasLowCacheArchiveEvictedMarker(oldRef2))
	assert.Equal(t, currentSize, lowCacheArchiveUsedBytes.Load())
}

func TestCleanupLowCacheArchivesMeasuresAndExpiresDamagedLegalPackage(t *testing.T) {
	prepareLowCacheArchiveTestRoot(t)
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	body := strings.Repeat("damaged-body-", 128)

	ref, _ := createLowCacheArchiveTestPackage(t, date, "0000000000000001", now.Add(-8*24*time.Hour), body)
	sampleDir, ok := lowCacheArchiveFinalDir(ref)
	require.True(t, ok)
	require.NoError(t, os.Remove(filepath.Join(sampleDir, lowCacheArchiveMetaFileName)))
	oldTime := now.Add(-8 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(sampleDir, oldTime, oldTime))

	unrelatedRootDir := filepath.Join(lowCacheArchiveRootDir(), "manual")
	require.NoError(t, os.MkdirAll(unrelatedRootDir, 0o700))
	unrelatedRootFile := filepath.Join(unrelatedRootDir, "keep.txt")
	require.NoError(t, os.WriteFile(unrelatedRootFile, []byte("keep"), 0o600))
	unrelatedSampleDir := filepath.Join(filepath.Dir(sampleDir), "not-a-sample")
	require.NoError(t, os.MkdirAll(unrelatedSampleDir, 0o700))
	unrelatedSampleFile := filepath.Join(unrelatedSampleDir, "keep.txt")
	require.NoError(t, os.WriteFile(unrelatedSampleFile, []byte("keep"), 0o600))

	assert.Equal(t, int64(len(body)), lowCacheArchiveCurrentUsage())
	cleanupLowCacheArchivesAt(now, 1<<60)

	_, err := os.Stat(sampleDir)
	assert.True(t, os.IsNotExist(err))
	assert.FileExists(t, unrelatedRootFile)
	assert.FileExists(t, unrelatedSampleFile)
	assert.False(t, hasLowCacheArchiveEvictedMarker(ref))
	assert.Zero(t, lowCacheArchiveUsedBytes.Load())
}

func TestCleanupLowCacheArchiveEvictedMarkersKeepsResidualReceipt(t *testing.T) {
	prepareLowCacheArchiveTestRoot(t)
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	ref, _ := createLowCacheArchiveTestPackage(t, date, "0000000000000001", now.Add(-time.Hour), "body")
	sampleDir, ok := lowCacheArchiveFinalDir(ref)
	require.True(t, ok)
	require.NoError(t, writeLowCacheArchiveEvictedMarker(ref, now.Add(-time.Hour).Unix()))

	cleanupLowCacheArchiveEvictedMarkers(now)
	assert.True(t, hasLowCacheArchiveEvictedMarker(ref))

	require.NoError(t, os.RemoveAll(sampleDir))
	cleanupLowCacheArchiveEvictedMarkers(now)
	assert.False(t, hasLowCacheArchiveEvictedMarker(ref))
}

func TestCleanupLowCacheArchivesStopsAfterOldDayPartialRemoval(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 目录只读属性不能稳定制造部分删除")
	}
	prepareLowCacheArchiveTestRoot(t)
	now := time.Now().UTC()
	oldDate := now.AddDate(0, 0, -1).Format("2006-01-02")
	currentDate := now.Format("2006-01-02")
	body := "old-and-current-body"

	oldRef, oldSize := createLowCacheArchiveTestPackage(t, oldDate, "0000000000000001", now.Add(-25*time.Hour), body)
	currentRef, currentSize := createLowCacheArchiveTestPackage(t, currentDate, "0000000000000002", now.Add(-time.Hour), body)
	oldDir, ok := lowCacheArchiveFinalDir(oldRef)
	require.True(t, ok)
	oldDateDir := filepath.Dir(oldDir)
	require.NoError(t, os.Chmod(oldDateDir, 0o500))
	t.Cleanup(func() {
		_ = os.Chmod(oldDateDir, 0o700)
	})

	cleanupLowCacheArchivesAt(now, oldSize+currentSize-1)

	assert.DirExists(t, oldDir)
	assert.True(t, hasLowCacheArchiveEvictedMarker(oldRef))
	assert.True(t, hasLowCacheArchiveSample(currentRef, int64(len(body))))
	assert.Equal(t, currentSize, lowCacheArchiveUsedBytes.Load())
	assert.Equal(t, LowCacheArchiveStateWriteFailed, ResolveLowCacheArchiveState(LowCacheArchiveInfo{
		State:             LowCacheArchiveStatePending,
		Ref:               oldRef,
		OriginalBodyBytes: int64(len(body)),
		ExpiresAt:         now.Add(24 * time.Hour).Unix(),
	}, now.Unix()))

	require.NoError(t, os.Chmod(oldDateDir, 0o700))
	cleanupLowCacheArchivesAt(now, oldSize+currentSize-1)

	_, err := os.Stat(oldDir)
	assert.True(t, os.IsNotExist(err))
	assert.True(t, hasLowCacheArchiveEvictedMarker(oldRef))
	assert.True(t, hasLowCacheArchiveSample(currentRef, int64(len(body))))
	assert.Equal(t, currentSize, lowCacheArchiveUsedBytes.Load())
}

func TestCleanupLowCacheArchivesRetriesCurrentResidualAfterRestart(t *testing.T) {
	prepareLowCacheArchiveTestRoot(t)
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	body := "current-residual-body"
	ref, _ := createLowCacheArchiveTestPackage(t, date, "0000000000000001", now.Add(-time.Hour), body)
	sampleDir, ok := lowCacheArchiveFinalDir(ref)
	require.True(t, ok)
	require.NoError(t, writeLowCacheArchiveEvictedMarker(ref, now.Add(24*time.Hour).Unix()))
	require.NoError(t, os.Remove(filepath.Join(sampleDir, lowCacheArchiveMetaFileName)))

	cleanupLowCacheArchivesAt(now, 1<<60)

	_, err := os.Stat(sampleDir)
	assert.True(t, os.IsNotExist(err))
	assert.True(t, hasLowCacheArchiveEvictedMarker(ref))
	assert.Zero(t, lowCacheArchiveUsedBytes.Load())
}

func TestCleanupLowCacheArchivesReadsLatestLimitAfterLock(t *testing.T) {
	prepareLowCacheArchiveTestRoot(t)
	setLowCacheArchiveMaxStorageMiB(t, 1)
	now := time.Now().UTC()
	oldDate := now.AddDate(0, 0, -1).Format("2006-01-02")
	currentDate := now.Format("2006-01-02")
	body := strings.Repeat("x", 700*1024)

	oldRef, _ := createLowCacheArchiveTestPackage(t, oldDate, "0000000000000001", now.Add(-25*time.Hour), body)
	currentRef, _ := createLowCacheArchiveTestPackage(t, currentDate, "0000000000000002", now.Add(-time.Hour), body)

	lowCacheArchiveCapacityMu.Lock()
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		close(started)
		cleanupLowCacheArchives()
		close(done)
	}()
	<-started
	runtime.Gosched()
	setLowCacheArchiveMaxStorageMiB(t, 2)
	lowCacheArchiveCapacityMu.Unlock()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cleanup did not finish after capacity lock was released")
	}
	assert.True(t, hasLowCacheArchiveSample(oldRef, int64(len(body))))
	assert.True(t, hasLowCacheArchiveSample(currentRef, int64(len(body))))
}

func TestCleanupLowCacheArchivesStopsCurrentBatchAfterPartialFailure(t *testing.T) {
	prepareLowCacheArchiveTestRoot(t)
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	body := "current-batch-body"
	refs := make([]string, 0, 12)
	sizes := make([]int64, 0, 12)
	var total int64
	for i := range 12 {
		ref, size := createLowCacheArchiveTestPackage(
			t,
			date,
			fmt.Sprintf("%016x", i+1),
			now.Add(-time.Duration(12-i)*time.Minute),
			body,
		)
		refs = append(refs, ref)
		sizes = append(sizes, size)
		total += size
	}

	blockedMarkerPath, ok := lowCacheArchiveEvictedMarkerPath(refs[0])
	require.True(t, ok)
	require.NoError(t, os.MkdirAll(filepath.Dir(blockedMarkerPath), 0o700))
	require.NoError(t, os.Mkdir(blockedMarkerPath, 0o700))

	limit := total
	for _, size := range sizes[:6] {
		limit -= size
	}
	cleanupLowCacheArchivesAt(now, limit)

	assert.True(t, hasLowCacheArchiveSample(refs[0], int64(len(body))))
	var expectedUsed int64
	for i, ref := range refs {
		if i == 0 {
			expectedUsed += sizes[i]
			continue
		}
		if i < lowCacheArchiveCurrentDayBatch {
			assert.False(t, hasLowCacheArchiveSample(ref, int64(len(body))))
			assert.True(t, hasLowCacheArchiveEvictedMarker(ref))
			continue
		}
		assert.True(t, hasLowCacheArchiveSample(ref, int64(len(body))))
		expectedUsed += sizes[i]
	}
	assert.Equal(t, expectedUsed, lowCacheArchiveUsedBytes.Load())
}

func TestCleanupLowCacheArchivesReclaimsCurrentDayInFiveItemBatches(t *testing.T) {
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	body := "same-size-body"

	testCases := []struct {
		name         string
		reclaimCount int
		limitAfter   func(total, itemSize int64) int64
	}{
		{
			name:         "one item enough still removes the first full batch",
			reclaimCount: 5,
			limitAfter: func(total, itemSize int64) int64 {
				return total - itemSize
			},
		},
		{
			name:         "still over after first batch removes a second full batch",
			reclaimCount: 10,
			limitAfter: func(total, itemSize int64) int64 {
				return total - 6*itemSize
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			prepareLowCacheArchiveTestRoot(t)
			refs := make([]string, 0, 12)
			var total int64
			itemSize := int64(0)
			for i := range 12 {
				sampleID := fmt.Sprintf("%016x", i+1)
				ref, size := createLowCacheArchiveTestPackage(
					t,
					date,
					sampleID,
					now.Add(-time.Duration(12-i)*time.Minute),
					body,
				)
				refs = append(refs, ref)
				total += size
				if i == 0 {
					itemSize = size
				} else {
					require.Equal(t, itemSize, size)
				}
			}

			cleanupLowCacheArchivesAt(now, tc.limitAfter(total, itemSize))

			for i, ref := range refs {
				exists := hasLowCacheArchiveSample(ref, int64(len(body)))
				if i < tc.reclaimCount {
					assert.False(t, exists, "expected oldest sample %d to be reclaimed", i+1)
					assert.True(t, hasLowCacheArchiveEvictedMarker(ref))
				} else {
					assert.True(t, exists, "expected sample %d to remain", i+1)
				}
			}
			assert.True(t, lowCacheArchiveUsedBytes.Load() <= tc.limitAfter(total, itemSize))
		})
	}
}

func TestResolveLowCacheArchiveStateDistinguishesReclaimedFromMissing(t *testing.T) {
	prepareLowCacheArchiveTestRoot(t)
	now := time.Now().UTC()
	date := now.Format("2006-01-02")
	body := "diagnostic-body"

	savedRef, _ := createLowCacheArchiveTestPackage(t, date, "0000000000000001", now.Add(-time.Minute), body)
	evictedRef, _ := createLowCacheArchiveTestPackage(t, date, "0000000000000002", now.Add(-time.Minute), body)
	require.NoError(t, writeLowCacheArchiveEvictedMarker(evictedRef, now.Add(24*time.Hour).Unix()))
	evictedDir, ok := lowCacheArchiveFinalDir(evictedRef)
	require.True(t, ok)
	require.NoError(t, os.RemoveAll(evictedDir))

	expiresAt := now.Add(time.Hour).Unix()
	assert.Equal(t, LowCacheArchiveStateSaved, ResolveLowCacheArchiveState(LowCacheArchiveInfo{
		State:             LowCacheArchiveStatePending,
		Ref:               savedRef,
		OriginalBodyBytes: int64(len(body)),
		ExpiresAt:         expiresAt,
	}, now.Unix()))
	assert.Equal(t, LowCacheArchiveStateEvicted, ResolveLowCacheArchiveState(LowCacheArchiveInfo{
		State:             LowCacheArchiveStatePending,
		Ref:               evictedRef,
		OriginalBodyBytes: int64(len(body)),
		ExpiresAt:         expiresAt,
	}, now.Unix()))
	partialRef, _ := createLowCacheArchiveTestPackage(t, date, "0000000000000004", now.Add(-time.Minute), body)
	require.NoError(t, writeLowCacheArchiveEvictedMarker(partialRef, expiresAt))
	partialDir, ok := lowCacheArchiveFinalDir(partialRef)
	require.True(t, ok)
	require.NoError(t, os.Remove(filepath.Join(partialDir, lowCacheArchiveMetaFileName)))
	assert.Equal(t, LowCacheArchiveStateWriteFailed, ResolveLowCacheArchiveState(LowCacheArchiveInfo{
		State:             LowCacheArchiveStatePending,
		Ref:               partialRef,
		OriginalBodyBytes: int64(len(body)),
		ExpiresAt:         expiresAt,
	}, now.Unix()))
	assert.Equal(t, LowCacheArchiveStateWriteFailed, ResolveLowCacheArchiveState(LowCacheArchiveInfo{
		State:             LowCacheArchiveStatePending,
		Ref:               date + "/0000000000000003",
		OriginalBodyBytes: int64(len(body)),
		ExpiresAt:         expiresAt,
	}, now.Unix()))
	assert.Equal(t, LowCacheArchiveStateExpired, ResolveLowCacheArchiveState(LowCacheArchiveInfo{
		State:     LowCacheArchiveStatePending,
		Ref:       savedRef,
		ExpiresAt: now.Unix(),
	}, now.Unix()))
	assert.Equal(t, LowCacheArchiveStateNotSaved, ResolveLowCacheArchiveState(LowCacheArchiveInfo{
		State:  LowCacheArchiveStateNotSaved,
		Reason: LowCacheArchiveReasonCapacityFull,
	}, now.Unix()))
}

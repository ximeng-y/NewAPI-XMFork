package service

import (
	"testing"

	"github.com/QuantumNous/new-api/relay/common"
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

func lowCacheTestInfo(cacheRead, inputTotal int64) *common.RelayInfo {
	info := &common.RelayInfo{}
	info.EnsureCacheUsageEvidence(common.CacheUsageSourceOpenAIChat)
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
	info := &common.RelayInfo{}
	// 只给出缓存读取，没有完整输入分母
	info.EnsureCacheUsageEvidence(common.CacheUsageSourceOpenAIChat)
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
	decision := JudgeLowCacheArchive(&common.RelayInfo{}, lowCacheTestSettings())
	assert.False(t, decision.InScope)
}

// 流式请求必须正常完成才允许留样。
func TestLowCacheArchiveResponseCompleteRequiresCleanStreamEnd(t *testing.T) {
	nonStream := &common.RelayInfo{}
	assert.True(t, LowCacheArchiveResponseComplete(nonStream), "非流式请求没有额外完成条件")

	noStatus := &common.RelayInfo{IsStream: true}
	assert.False(t, LowCacheArchiveResponseComplete(noStatus), "流式请求缺少 StreamStatus 时不算完成")

	status := common.NewStreamStatus()
	status.MarkCompleted()
	status.EndReason = common.StreamEndReasonDone
	completed := &common.RelayInfo{IsStream: true, StreamStatus: status}
	assert.True(t, LowCacheArchiveResponseComplete(completed))
	require.Equal(t, common.ResponseOutcomeCompleted, status.OutcomeSnapshot().Response)

	clientGone := common.NewStreamStatus()
	clientGone.MarkCompleted()
	clientGone.EndReason = common.StreamEndReasonClientGone
	assert.False(t, LowCacheArchiveResponseComplete(&common.RelayInfo{IsStream: true, StreamStatus: clientGone}), "客户端中断不算完成")

	withError := common.NewStreamStatus()
	withError.MarkCompleted()
	withError.EndReason = common.StreamEndReasonDone
	withError.RecordError("upstream reported an error frame")
	assert.False(t, LowCacheArchiveResponseComplete(&common.RelayInfo{IsStream: true, StreamStatus: withError}), "出现流内错误时不算完成")
}

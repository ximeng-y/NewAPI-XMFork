package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 明确上报的 0 与缺失字段必须区分：缺失不能当作 0 命中。
func TestObserveOpenAIChatPayloadDistinguishesExplicitZeroFromMissing(t *testing.T) {
	explicitZero := &RelayInfo{}
	explicitZero.ObserveOpenAIChatPayload([]byte(`{"usage":{"prompt_tokens":9000,"prompt_tokens_details":{"cached_tokens":0}}}`))
	require.NotNil(t, explicitZero.CacheUsage)
	assert.True(t, explicitZero.CacheUsage.CacheReadReported)
	assert.True(t, explicitZero.CacheUsage.Reliable())
	rate, ok := explicitZero.CacheUsage.HitRatePercent()
	require.True(t, ok)
	assert.Equal(t, float64(0), rate)

	missing := &RelayInfo{}
	missing.ObserveOpenAIChatPayload([]byte(`{"usage":{"prompt_tokens":9000}}`))
	require.NotNil(t, missing.CacheUsage)
	assert.False(t, missing.CacheUsage.CacheReadReported)
	assert.False(t, missing.CacheUsage.Reliable())
	_, ok = missing.CacheUsage.HitRatePercent()
	assert.False(t, ok)
}

// 本地估算或自相矛盾的数据不能当作可靠证据。
func TestCacheUsageEvidenceRejectsEstimatedAndConflictingValues(t *testing.T) {
	estimated := &CacheUsageEvidence{
		CacheReadReported: true,
		InputTokensKnown:  true,
		InputTokensTotal:  8000,
		Estimated:         true,
	}
	assert.False(t, estimated.Reliable())

	conflict := &CacheUsageEvidence{
		CacheReadReported: true,
		InputTokensKnown:  true,
		InputTokensTotal:  8000,
		CacheReadTokens:   9000,
	}
	assert.False(t, conflict.Reliable())

	negativeRead := &RelayInfo{}
	negativeRead.ObserveOpenAIChatPayload([]byte(`{"usage":{"prompt_tokens":8000,"prompt_tokens_details":{"cached_tokens":-1}}}`))
	require.NotNil(t, negativeRead.CacheUsage)
	assert.False(t, negativeRead.CacheUsage.Reliable())
}

// Claude 的完整输入由未缓存输入、缓存读取与缓存创建相加得到。
func TestObserveClaudePayloadSumsCacheCreation(t *testing.T) {
	info := &RelayInfo{}
	info.ObserveClaudePayload([]byte(`{"type":"message_start","message":{"usage":{"input_tokens":100,"cache_read_input_tokens":0,"cache_creation_input_tokens":9000}}}`))
	require.NotNil(t, info.CacheUsage)
	assert.Equal(t, CacheUsageSourceAnthropic, info.CacheUsage.Source)
	assert.True(t, info.CacheUsage.Reliable())
	assert.Equal(t, int64(9100), info.CacheUsage.InputTokensTotal)
	assert.Equal(t, int64(0), info.CacheUsage.CacheReadTokens)
}

// message_delta 只带输出统计，不能覆盖 message_start 取得的缓存证据。
func TestObserveClaudePayloadKeepsMessageStartEvidence(t *testing.T) {
	info := &RelayInfo{}
	info.ObserveClaudePayload([]byte(`{"type":"message_start","message":{"usage":{"input_tokens":100,"cache_read_input_tokens":1000,"cache_creation_input_tokens":8000}}}`))
	info.ObserveClaudePayload([]byte(`{"type":"message_delta","usage":{"output_tokens":20}}`))

	require.NotNil(t, info.CacheUsage)
	assert.True(t, info.CacheUsage.Reliable())
	assert.Equal(t, int64(1000), info.CacheUsage.CacheReadTokens)
	assert.Equal(t, int64(9100), info.CacheUsage.InputTokensTotal)
}

// Gemini 缺少 cachedContentTokenCount 时视为未知，不能推断为无缓存。
func TestObserveGeminiPayloadTreatsMissingCachedCountAsUnknown(t *testing.T) {
	info := &RelayInfo{}
	info.ObserveGeminiPayload([]byte(`{"usageMetadata":{"promptTokenCount":9000}}`))
	require.NotNil(t, info.CacheUsage)
	assert.False(t, info.CacheUsage.CacheReadReported)
	assert.False(t, info.CacheUsage.Reliable())

	withCache := &RelayInfo{}
	withCache.ObserveGeminiPayload([]byte(`{"usageMetadata":{"promptTokenCount":9000,"cachedContentTokenCount":0}}`))
	require.NotNil(t, withCache.CacheUsage)
	assert.True(t, withCache.CacheUsage.Reliable())
}

// Gemini SSE 后帧省略 toolUsePromptTokenCount 时，必须沿用前帧已报告的分量。
func TestObserveGeminiPayloadKeepsEarlierToolUseTokens(t *testing.T) {
	info := &RelayInfo{}
	info.ObserveGeminiPayload([]byte(`{"usageMetadata":{"promptTokenCount":9000,"toolUsePromptTokenCount":9000,"cachedContentTokenCount":5000}}`))
	require.NotNil(t, info.CacheUsage)
	require.Equal(t, int64(18000), info.CacheUsage.InputTokensTotal)

	info.ObserveGeminiPayload([]byte(`{"usageMetadata":{"promptTokenCount":9000}}`))
	assert.Equal(t, int64(18000), info.CacheUsage.InputTokensTotal, "尾帧缺省的工具分量不能把分母降到 9000")
	assert.Equal(t, int64(5000), info.CacheUsage.CacheReadTokens)
	rate, ok := info.CacheUsage.HitRatePercent()
	require.True(t, ok)
	assert.InDelta(t, 27.78, rate, 0.01)
}

// retry 之间必须清空上一次尝试的证据。
func TestResetCacheUsageEvidenceClearsPreviousAttempt(t *testing.T) {
	info := &RelayInfo{}
	info.ObserveOpenAIChatPayload([]byte(`{"usage":{"prompt_tokens":9000,"prompt_tokens_details":{"cached_tokens":0}}}`))
	require.NotNil(t, info.CacheUsage)

	info.ResetCacheUsageEvidence()
	assert.Nil(t, info.CacheUsage)
}

// Responses 的 usage 既可能在根级，也可能在 response 子对象里。
func TestObserveOpenAIResponsesPayloadReadsBothShapes(t *testing.T) {
	flat := &RelayInfo{}
	flat.ObserveOpenAIResponsesPayload([]byte(`{"usage":{"input_tokens":9000,"input_tokens_details":{"cached_tokens":100}}}`))
	require.NotNil(t, flat.CacheUsage)
	assert.True(t, flat.CacheUsage.Reliable())
	assert.Equal(t, int64(100), flat.CacheUsage.CacheReadTokens)

	nested := &RelayInfo{}
	nested.ObserveOpenAIResponsesPayload([]byte(`{"type":"response.completed","response":{"usage":{"input_tokens":9000,"input_tokens_details":{"cached_tokens":100}}}}`))
	require.NotNil(t, nested.CacheUsage)
	assert.True(t, nested.CacheUsage.Reliable())
	assert.Equal(t, int64(100), nested.CacheUsage.CacheReadTokens)
}

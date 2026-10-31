package common

import "github.com/QuantumNous/new-api/common"

// CacheUsageSource 标识缓存证据来自哪个原生上游协议。
type CacheUsageSource string

const (
	CacheUsageSourceOpenAIChat      CacheUsageSource = "openai_chat"
	CacheUsageSourceOpenAIResponses CacheUsageSource = "openai_responses"
	CacheUsageSourceAnthropic       CacheUsageSource = "anthropic"
	CacheUsageSourceGemini          CacheUsageSource = "gemini"
)

// CacheUsageEvidence 保存原生上游 JSON/SSE 在补零、估算或协议转换之前出现的
// 小型缓存读取证据。字段存在性与数值分开保存，缺失（nil）不能等同于明确的 0。
// 只用于低缓存留样的诊断与判定，不参与计费。
type CacheUsageEvidence struct {
	Source CacheUsageSource
	// CacheReadReported 表示原生 payload 明确给出了缓存读取字段。
	CacheReadReported bool
	CacheReadTokens   int64
	// InputTokensKnown 表示完整输入分母可以由可靠原生字段推导。
	InputTokensKnown bool
	InputTokensTotal int64
	// Conflict 表示已取得的原生数值自相矛盾（负数、非正输入、读取大于输入）。
	Conflict bool
	// Estimated 表示证据来自本地估算或补齐。
	Estimated bool
	// Completed 表示已经观察到原生完成事件。
	Completed bool
	// Gemini 的完整输入由 prompt 与 tool 两个分量组成；SSE 后帧可能只报告其中
	// 一个分量，因此按字段存在性分别记住最近一次明确值再求和。
	geminiPromptTokens    int64
	geminiPromptReported  bool
	geminiToolUseTokens   int64
	geminiToolUseReported bool
}

// ResetCacheUsageEvidence 清空本次尝试的缓存证据，避免 retry 之间互相污染。
func (info *RelayInfo) ResetCacheUsageEvidence() {
	if info == nil {
		return
	}
	info.CacheUsage = nil
}

// EnsureCacheUsageEvidence 返回本次尝试的证据集合，按需创建。
func (info *RelayInfo) EnsureCacheUsageEvidence(source CacheUsageSource) *CacheUsageEvidence {
	if info == nil {
		return nil
	}
	if info.CacheUsage == nil {
		info.CacheUsage = &CacheUsageEvidence{Source: source}
	}
	return info.CacheUsage
}

// 缓存读取与完整输入证据是否足以用于判定，且数值自洽。
func (e *CacheUsageEvidence) Reliable() bool {
	if e == nil || e.Estimated || e.Conflict {
		return false
	}
	if !e.CacheReadReported || !e.InputTokensKnown {
		return false
	}
	if e.CacheReadTokens < 0 || e.InputTokensTotal <= 0 {
		return false
	}
	return e.CacheReadTokens <= e.InputTokensTotal
}

// HitRatePercent 返回未格式化的命中率；证据不可靠时第二个返回值为 false。
func (e *CacheUsageEvidence) HitRatePercent() (float64, bool) {
	if !e.Reliable() {
		return 0, false
	}
	return float64(e.CacheReadTokens) * 100 / float64(e.InputTokensTotal), true
}

// 记录一次明确的缓存读取值；未出现的字段不应调用本方法。
func (e *CacheUsageEvidence) observeCacheRead(tokens int64) {
	e.CacheReadReported = true
	e.CacheReadTokens = tokens
	if tokens < 0 {
		e.Conflict = true
	}
}

// 记录一次明确的完整输入总量；非正数视为不可靠。
func (e *CacheUsageEvidence) observeInputTotal(total int64) {
	e.InputTokensKnown = true
	e.InputTokensTotal = total
	if total <= 0 {
		e.Conflict = true
	}
}

// openAIUsageRaw 是 OpenAI Chat/Responses 原生 usage 中存在性字段的解析结构。
type openAIUsageRaw struct {
	PromptTokens         *int64 `json:"prompt_tokens"`
	InputTokens          *int64 `json:"input_tokens"`
	CachedTokens         *int64 `json:"cached_tokens"`
	PromptCacheHitTokens *int64 `json:"prompt_cache_hit_tokens"`
	PromptTokensDetails  *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputTokensDetails *struct {
		CachedTokens *int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

// 缓存读取按既有 canonical 顺序取值：prompt_tokens_details → input_tokens_details
// → cached_tokens → prompt_cache_hit_tokens，不跨来源相加。
func (u *openAIUsageRaw) cacheRead() (int64, bool) {
	if u == nil {
		return 0, false
	}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens != nil {
		return *u.PromptTokensDetails.CachedTokens, true
	}
	if u.InputTokensDetails != nil && u.InputTokensDetails.CachedTokens != nil {
		return *u.InputTokensDetails.CachedTokens, true
	}
	if u.CachedTokens != nil {
		return *u.CachedTokens, true
	}
	if u.PromptCacheHitTokens != nil {
		return *u.PromptCacheHitTokens, true
	}
	return 0, false
}

// ObserveOpenAIChatPayload 记录一段 OpenAI Chat 原生 payload（完整响应体或单个 SSE
// data 片段）根级 usage 的缓存证据。
func (info *RelayInfo) ObserveOpenAIChatPayload(raw []byte) {
	if info == nil || len(raw) == 0 {
		return
	}
	var payload struct {
		Usage *openAIUsageRaw `json:"usage"`
	}
	if err := common.Unmarshal(raw, &payload); err != nil {
		return
	}
	info.applyOpenAIPayload(CacheUsageSourceOpenAIChat, payload.Usage)
}

// ObserveOpenAIResponsesPayload 记录 OpenAI Responses 原生 payload 的缓存证据：
// 非流式响应体在根级 usage，SSE 事件在 response.usage。
func (info *RelayInfo) ObserveOpenAIResponsesPayload(raw []byte) {
	if info == nil || len(raw) == 0 {
		return
	}
	var payload struct {
		Usage    *openAIUsageRaw `json:"usage"`
		Response *struct {
			Usage *openAIUsageRaw `json:"usage"`
		} `json:"response"`
	}
	if err := common.Unmarshal(raw, &payload); err != nil {
		return
	}
	usage := payload.Usage
	if payload.Response != nil && payload.Response.Usage != nil {
		usage = payload.Response.Usage
	}
	info.applyOpenAIPayload(CacheUsageSourceOpenAIResponses, usage)
}

func (info *RelayInfo) applyOpenAIPayload(source CacheUsageSource, usage *openAIUsageRaw) {
	if info == nil || usage == nil {
		return
	}
	evidence := info.EnsureCacheUsageEvidence(source)
	if cacheRead, ok := usage.cacheRead(); ok {
		evidence.observeCacheRead(cacheRead)
	}
	// 完整输入：Chat 以 prompt_tokens 为准，Responses 以 input_tokens 为准；
	// 缺失主字段时回退到另一别名，但绝不把缓存读取加到输入总量上。
	var input *int64
	if source == CacheUsageSourceOpenAIResponses {
		if usage.InputTokens != nil {
			input = usage.InputTokens
		} else {
			input = usage.PromptTokens
		}
	} else {
		if usage.PromptTokens != nil {
			input = usage.PromptTokens
		} else {
			input = usage.InputTokens
		}
	}
	if input != nil {
		evidence.observeInputTotal(*input)
	}
}

// claudeUsageRaw 是 Claude Messages 原生 usage 中存在性字段的解析结构。
type claudeUsageRaw struct {
	InputTokens              *int64 `json:"input_tokens"`
	CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
	CacheCreation            *struct {
		Ephemeral5mInputTokens *int64 `json:"ephemeral_5m_input_tokens"`
		Ephemeral1hInputTokens *int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

// 缓存创建总量只按既有 canonical 规则计一次：优先 cache_creation_input_tokens，
// 否则在 cache_creation 子对象存在时使用 5m + 1h，不与总量重复相加。
func (u *claudeUsageRaw) cacheCreationTotal() (int64, bool) {
	if u.CacheCreationInputTokens != nil {
		return *u.CacheCreationInputTokens, true
	}
	if u.CacheCreation != nil &&
		u.CacheCreation.Ephemeral5mInputTokens != nil &&
		u.CacheCreation.Ephemeral1hInputTokens != nil {
		return *u.CacheCreation.Ephemeral5mInputTokens + *u.CacheCreation.Ephemeral1hInputTokens, true
	}
	return 0, false
}

// ObserveClaudePayload 记录 Claude Messages 原生 payload 的缓存证据。完整消息在根级
// usage，message_start 事件在 message.usage。
func (info *RelayInfo) ObserveClaudePayload(raw []byte) {
	if info == nil || len(raw) == 0 {
		return
	}
	var payload struct {
		Usage   *claudeUsageRaw `json:"usage"`
		Message *struct {
			Usage *claudeUsageRaw `json:"usage"`
		} `json:"message"`
	}
	if err := common.Unmarshal(raw, &payload); err != nil {
		return
	}
	usage := payload.Usage
	if usage == nil && payload.Message != nil {
		usage = payload.Message.Usage
	}
	if usage == nil {
		return
	}

	evidence := info.EnsureCacheUsageEvidence(CacheUsageSourceAnthropic)
	if usage.CacheReadInputTokens != nil {
		evidence.observeCacheRead(*usage.CacheReadInputTokens)
	}
	// 完整输入 = 未缓存输入 + 缓存读取 + 缓存创建，三项都必须明确出现；
	// message_delta 只带输出统计，不会清空 message_start 取得的证据。
	creation, creationOK := usage.cacheCreationTotal()
	if usage.InputTokens != nil && usage.CacheReadInputTokens != nil && creationOK {
		evidence.observeInputTotal(*usage.InputTokens + *usage.CacheReadInputTokens + creation)
	}
}

// geminiUsageRaw 是 Gemini usageMetadata 中存在性字段的解析结构。
type geminiUsageRaw struct {
	PromptTokenCount        *int64 `json:"promptTokenCount"`
	ToolUsePromptTokenCount *int64 `json:"toolUsePromptTokenCount"`
	CachedContentTokenCount *int64 `json:"cachedContentTokenCount"`
}

// ObserveGeminiPayload 记录 Gemini 原生 chunk 的 usageMetadata 缓存证据。
func (info *RelayInfo) ObserveGeminiPayload(raw []byte) {
	if info == nil || len(raw) == 0 {
		return
	}
	var payload struct {
		UsageMetadata *geminiUsageRaw `json:"usageMetadata"`
	}
	if err := common.Unmarshal(raw, &payload); err != nil || payload.UsageMetadata == nil {
		return
	}
	metadata := payload.UsageMetadata

	evidence := info.EnsureCacheUsageEvidence(CacheUsageSourceGemini)
	// 缺少 cachedContentTokenCount 表示未知，不按模型名推断无缓存。
	if metadata.CachedContentTokenCount != nil {
		evidence.observeCacheRead(*metadata.CachedContentTokenCount)
	}
	// 完整输入遵循既有 canonical 语义：promptTokenCount + toolUsePromptTokenCount。
	// Gemini SSE 后帧可能省略之前已上报的分量（见 relaykit/dto/usage_merge_test.go），
	// 因此两个分量分别按字段存在性记忆，缺失时沿用前帧值；cachedContentTokenCount
	// 是子集，不重复相加。
	if metadata.PromptTokenCount != nil {
		evidence.geminiPromptTokens = *metadata.PromptTokenCount
		evidence.geminiPromptReported = true
	}
	if metadata.ToolUsePromptTokenCount != nil {
		evidence.geminiToolUseTokens = *metadata.ToolUsePromptTokenCount
		evidence.geminiToolUseReported = true
	}
	if evidence.geminiPromptReported {
		total := evidence.geminiPromptTokens
		if evidence.geminiToolUseReported {
			total += evidence.geminiToolUseTokens
		}
		evidence.observeInputTotal(total)
	}
}

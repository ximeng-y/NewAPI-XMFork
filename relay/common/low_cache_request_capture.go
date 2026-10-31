package common

import (
	"strings"

	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/tidwall/gjson"
)

// LowCacheFormatBedrockClaude 标识 AWS Bedrock Claude SDK 正文协议。它不是
// relaykit 的协议类型，只用于低缓存诊断分组与展示。
const LowCacheFormatBedrockClaude types.RelayFormat = "bedrock_claude"

// LowCacheDiagnosticInfo 是本请求在最终发送边界的诊断身份，仅供低缓存
// 留样分组与展示使用。它不参与路由、计费、签名或请求正文，也不序列化到日志。
type LowCacheDiagnosticInfo struct {
	// ClientModel 是验证后、任何映射或转换前的客户端模型。
	ClientModel string
	// ActualModel 是最终实际发给上游的模型标识。
	ActualModel string
	// FinalFormat 是最终上游协议，来源与 GetFinalRequestRelayFormat 一致。
	FinalFormat types.RelayFormat
	// ActualKnown 为 true 表示 ActualModel 与 FinalFormat 可确定。
	ActualKnown bool
}

// SetLowCacheClientModel 保存独立的客户端模型值，避免后来从可变 DTO 恢复。
func (info *RelayInfo) SetLowCacheClientModel(model string) {
	if info == nil {
		return
	}
	info.LowCacheDiagnostic.ClientModel = strings.TrimSpace(model)
}

// SetLowCacheOutboundIdentity 在最终正文已构造后固定本次上游身份。
func (info *RelayInfo) SetLowCacheOutboundIdentity(model string) {
	info.SetLowCacheOutboundIdentityWithFormat(model, info.GetFinalRequestRelayFormat())
}

// SetLowCacheOutboundIdentityWithFormat 用于最终协议不是转换链末项的路径，
// 例如 AWS Bedrock SDK 的 Claude 正文。
func (info *RelayInfo) SetLowCacheOutboundIdentityWithFormat(model string, format types.RelayFormat) {
	if info == nil {
		return
	}
	identity := &info.LowCacheDiagnostic
	identity.ActualModel = strings.TrimSpace(model)
	identity.FinalFormat = format
	identity.ActualKnown = identity.ActualModel != "" && identity.FinalFormat != ""
}

// LowCacheOutboundFormat 返回最终上游正文协议。Bedrock 等不走转换链末项的
// 路径以登记时固定的协议为准，避免把 SDK 正文当成普通 Claude 正文。
func (info *RelayInfo) LowCacheOutboundFormat() types.RelayFormat {
	if info == nil {
		return ""
	}
	if info.LowCacheDiagnostic.FinalFormat != "" {
		return info.LowCacheDiagnostic.FinalFormat
	}
	return info.GetFinalRequestRelayFormat()
}

// SetLowCacheOutboundIdentityFromClient 用于透传：正文保持客户端原样，
// 实际模型即客户端模型，协议为当前不转换的最终协议。
func (info *RelayInfo) SetLowCacheOutboundIdentityFromClient() {
	if info == nil {
		return
	}
	info.SetLowCacheOutboundIdentity(info.LowCacheDiagnostic.ClientModel)
}

// ResetLowCacheOutboundIdentity 清空本次尝试的发送身份，保留客户端模型。
func (info *RelayInfo) ResetLowCacheOutboundIdentity() {
	if info == nil {
		return
	}
	info.LowCacheDiagnostic.ActualModel = ""
	info.LowCacheDiagnostic.FinalFormat = ""
	info.LowCacheDiagnostic.ActualKnown = false
}

// LowCacheTopLevelModel 只读取已序列化正文的顶层 model 字段，不构建完整对象。
func LowCacheTopLevelModel(body []byte) string {
	result := gjson.GetBytes(body, "model")
	if result.Type != gjson.String {
		return ""
	}
	return strings.TrimSpace(result.String())
}

// LowCacheGeminiModelFromPath 从最终 Gemini 请求路径提取模型标识，
// 例如 /v1beta/models/gemini-2.0-flash:generateContent 中的模型名。
// 只提取模型，不保留查询参数或鉴权内容。
func LowCacheGeminiModelFromPath(path string) string {
	const marker = "/models/"
	index := strings.Index(path, marker)
	if index < 0 {
		return ""
	}
	rest := path[index+len(marker):]
	if end := strings.IndexAny(rest, ":?#"); end >= 0 {
		rest = rest[:end]
	}
	return strings.TrimSpace(rest)
}

// LowCacheClientModelFromRequest 从已验证的请求对象读取客户端模型。
// 这是唯一可靠的原始来源：模型映射与参数覆盖之后 DTO 与路由值都可能改变。
func LowCacheClientModelFromRequest(request dto.Request) string {
	switch req := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if req != nil {
			return strings.TrimSpace(req.Model)
		}
	case *dto.OpenAIResponsesRequest:
		if req != nil {
			return strings.TrimSpace(req.Model)
		}
	case *dto.OpenAIResponsesCompactionRequest:
		if req != nil {
			return strings.TrimSpace(req.Model)
		}
	case *dto.ClaudeRequest:
		if req != nil {
			return strings.TrimSpace(req.Model)
		}
	}
	// Gemini 模型来自 URL 路径而非正文，由调用方传入路径模型
	return ""
}

// LowCacheTextRequestInScope 判断本次尝试属于本功能支持的文本请求范围。
// 媒体、音频、WebSocket、任务插件与 channel test 一律不采集。
func (info *RelayInfo) LowCacheTextRequestInScope() bool {
	if info == nil || info.IsChannelTest || info.IsGeminiBatchEmbedding {
		return false
	}
	if info.RelayFormat == types.RelayFormatOpenAIRealtime {
		return false
	}
	switch info.GetFinalRequestRelayFormat() {
	case types.RelayFormatClaude, types.RelayFormatOpenAIResponses:
		// /v1/messages 不经 Path2RelayMode，因此不能只依赖 RelayMode
		return true
	case types.RelayFormatGemini:
		if strings.Contains(info.RequestURLPath, ":embedContent") ||
			strings.Contains(info.RequestURLPath, ":batchEmbedContents") {
			return false
		}
		return true
	case types.RelayFormatOpenAI:
		switch info.RelayMode {
		case relayconstant.RelayModeChatCompletions, relayconstant.RelayModeCompletions:
			return true
		}
	}
	return false
}

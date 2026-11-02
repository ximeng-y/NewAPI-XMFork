package controller

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// 低缓存命中率请求体读取接口的 request_id 长度上限，与 Log.RequestId 列宽一致。
const lowCacheRequestBodyMaxRequestIdLength = 64

// 可选的项与来源标识长度上限，只接受服务端生成的标识。
const lowCacheRequestBodyMaxItemIDLength = 32

// lowCacheLogAdminInfo mirrors the small admin_info.low_cache object stored on
// the consume log. Only this shape is parsed; the body never enters the log.
type lowCacheLogAdminInfo struct {
	LowCache *service.LowCacheLogInfo `json:"low_cache"`
}

type lowCacheLogOther struct {
	AdminInfo *lowCacheLogAdminInfo `json:"admin_info"`
}

// GetLowCacheRequestBody returns the archived request body of one consume log.
// Administrators and root only; the body never comes from the caller-supplied
// path. Optional item_id/source select one item and body source inside the
// same diagnosis package.
func GetLowCacheRequestBody(c *gin.Context) {
	requestId := strings.TrimSpace(c.Param("request_id"))
	if requestId == "" || len(requestId) > lowCacheRequestBodyMaxRequestIdLength {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid request id"))
		return
	}

	itemID := strings.TrimSpace(c.Query("item_id"))
	if itemID == "" {
		itemID = "current"
	}
	source := strings.TrimSpace(c.Query("source"))
	if source == "" {
		source = "client"
	}
	if len(itemID) > lowCacheRequestBodyMaxItemIDLength ||
		!validLowCacheItemID(itemID) ||
		(source != service.LowCacheArchiveSourceClient && source != service.LowCacheArchiveSourceUpstream) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid request body selection"))
		return
	}

	logs, err := model.FindConsumeLogsByRequestId(requestId)
	if err != nil {
		common.SysError(common.LogText("failed to query consume log for request body: %s", err.Error()))
		common.ApiError(c, common.NewMessage("Failed to query logs"))
		return
	}
	if len(logs) == 0 {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Log not found"))
		return
	}

	info := extractLowCacheLogInfo(logs)
	if info == nil {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("No cache diagnosis is recorded for this request"))
		return
	}

	state := string(service.ResolveLowCacheArchiveState(info.Archive, time.Now().Unix()))
	response := gin.H{
		"request_id":          requestId,
		"classification":      info.Classification,
		"input_tokens_total":  info.InputTokensTotal,
		"cache_read_tokens":   info.CacheReadTokens,
		"hit_rate_percent":    info.HitRatePercent,
		"created_at":          info.Archive.CreatedAt,
		"expires_at":          info.Archive.ExpiresAt,
		"state":               state,
		"reason":              info.Archive.Reason,
		"original_body_bytes": info.Archive.OriginalBodyBytes,
		"selected_item_id":    itemID,
		"selected_source":     source,
	}

	if state != string(service.LowCacheArchiveStateSaved) {
		common.ApiSuccess(c, response)
		return
	}

	selection, readErr := service.ReadLowCacheArchiveSelection(info.Archive, itemID, source)
	if readErr != nil {
		if errors.Is(readErr, service.ErrLowCacheArchiveItemNotFound) {
			common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Request body item not found"))
			return
		}
		// 父包本身不可读：沿用原有失败状态语义
		response["state"] = string(service.LowCacheArchiveStateWriteFailed)
		response["reason"] = "archive_unavailable"
		common.ApiSuccess(c, response)
		return
	}

	response["archive_version"] = selection.ArchiveVersion
	response["history_state"] = selection.HistoryState
	response["history_requested"] = selection.HistoryRequested
	response["history_candidate_count"] = lowCacheHistoryCandidateCount(selection.Items)
	response["history_available"] = selection.HistoryAvailable
	response["history_reason"] = selection.HistoryReason
	response["items"] = selection.Items
	response["body_state"] = selection.BodyState
	response["body_reason"] = selection.BodyReason
	if selection.Body != nil {
		response["original_body_bytes"] = len(selection.Body)
	}
	if selection.BodyState == service.LowCacheArchiveSourceStateSaved && selection.Body != nil {
		response["body"] = string(selection.Body)
	}
	common.ApiSuccess(c, response)
}

// validLowCacheItemID 只接受 current 或服务端生成的 previous-N。
func validLowCacheItemID(itemID string) bool {
	if itemID == "current" {
		return true
	}
	if !strings.HasPrefix(itemID, "previous-") {
		return false
	}
	suffix := strings.TrimPrefix(itemID, "previous-")
	if suffix == "" || len(suffix) > 3 {
		return false
	}
	for _, r := range suffix {
		if r < '1' || r > '9' {
			return false
		}
	}
	return true
}

func lowCacheHistoryCandidateCount(items []service.LowCacheArchiveItemView) int {
	count := 0
	for _, item := range items {
		if item.ItemID != "current" {
			count++
		}
	}
	return count
}

// extractLowCacheLogInfo picks the low cache diagnosis from the latest consume
// log of the request that carries one.
func extractLowCacheLogInfo(logs []*model.Log) *service.LowCacheLogInfo {
	for _, log := range logs {
		if log == nil || strings.TrimSpace(log.Other) == "" {
			continue
		}
		var other lowCacheLogOther
		if err := common.UnmarshalJsonStr(log.Other, &other); err != nil {
			continue
		}
		if other.AdminInfo != nil && other.AdminInfo.LowCache != nil {
			return other.AdminInfo.LowCache
		}
	}
	return nil
}

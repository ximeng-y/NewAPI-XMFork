package controller

import (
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

// lowCacheLogAdminInfo mirrors the small admin_info.low_cache object stored on
// the consume log. Only this shape is parsed; the body never enters the log.
type lowCacheLogAdminInfo struct {
	LowCache *service.LowCacheLogInfo `json:"low_cache"`
}

type lowCacheLogOther struct {
	AdminInfo *lowCacheLogAdminInfo `json:"admin_info"`
}

// GetLowCacheRequestBody returns the archived client request body of one
// consume log. Administrators and root only; the body never comes from the
// caller-supplied path.
func GetLowCacheRequestBody(c *gin.Context) {
	requestId := strings.TrimSpace(c.Param("request_id"))
	if requestId == "" || len(requestId) > lowCacheRequestBodyMaxRequestIdLength {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid request id"))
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

	response := gin.H{
		"request_id":          requestId,
		"classification":      info.Classification,
		"input_tokens_total":  info.InputTokensTotal,
		"cache_read_tokens":   info.CacheReadTokens,
		"hit_rate_percent":    info.HitRatePercent,
		"created_at":          info.Archive.CreatedAt,
		"expires_at":          info.Archive.ExpiresAt,
		"state":               string(service.ResolveLowCacheArchiveState(info.Archive, time.Now().Unix())),
		"reason":              info.Archive.Reason,
		"original_body_bytes": info.Archive.OriginalBodyBytes,
	}

	if response["state"] != string(service.LowCacheArchiveStateSaved) {
		common.ApiSuccess(c, response)
		return
	}

	body, readErr := service.ReadLowCacheArchiveBody(info.Archive)
	if readErr != nil {
		// 正文不可用时明确返回失败状态，不能只根据 HTTP 200 判断成功
		response["state"] = string(service.LowCacheArchiveStateWriteFailed)
		response["reason"] = "archive_unavailable"
		common.ApiSuccess(c, response)
		return
	}
	response["body"] = string(body)
	common.ApiSuccess(c, response)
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

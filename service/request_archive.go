package service

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

// requestArchiveCollector carries the upstream error response of the latest
// failed upstream call through the request context, so RelayErrorHandler can
// hand it to the failed-request archive without changing its signature.
type requestArchiveCollector struct {
	mu             sync.Mutex
	upstreamStatus int
	upstreamType   string
	upstreamBody   []byte
}

type requestArchiveContextKey struct{}

// AttachRequestArchiveCollector installs a per-request collector when the
// failed-request archive is enabled; it is a no-op otherwise.
func AttachRequestArchiveCollector(c *gin.Context) {
	if c == nil || c.Request == nil || !constant.RequestArchiveEnabled {
		return
	}
	collector := &requestArchiveCollector{}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), requestArchiveContextKey{}, collector))
}

func requestArchiveCollectorFromContext(ctx context.Context) *requestArchiveCollector {
	collector, _ := ctx.Value(requestArchiveContextKey{}).(*requestArchiveCollector)
	return collector
}

// RecordUpstreamError stores the non-2xx upstream response of an attempt for
// the failed-request archive. Callers outside this package (task submissions)
// use this; relay handlers in this package call the collector directly.
func RecordUpstreamError(c *gin.Context, statusCode int, contentType string, body []byte) {
	if c == nil || c.Request == nil {
		return
	}
	requestArchiveCollectorFromContext(c.Request.Context()).recordUpstreamError(statusCode, contentType, body)
}

func (col *requestArchiveCollector) recordUpstreamError(statusCode int, contentType string, body []byte) {
	if col == nil {
		return
	}
	col.mu.Lock()
	defer col.mu.Unlock()
	col.upstreamStatus = statusCode
	col.upstreamType = contentType
	col.upstreamBody = append([]byte(nil), body...)
}

// ResetUpstreamErrorCapture drops any captured upstream error at the start of
// a relay attempt, so a final failure is never archived with the response of an
// earlier attempt.
func ResetUpstreamErrorCapture(c *gin.Context) {
	if c == nil || c.Request == nil {
		return
	}
	col := requestArchiveCollectorFromContext(c.Request.Context())
	if col == nil {
		return
	}
	col.mu.Lock()
	defer col.mu.Unlock()
	col.upstreamStatus = 0
	col.upstreamType = ""
	col.upstreamBody = nil
}

// upstreamError returns the last upstream non-2xx response and whether one was
// captured at all.
func (col *requestArchiveCollector) upstreamError() (bool, int, string, []byte) {
	if col == nil {
		return false, 0, "", nil
	}
	col.mu.Lock()
	defer col.mu.Unlock()
	if col.upstreamStatus == 0 {
		return false, 0, "", nil
	}
	return true, col.upstreamStatus, col.upstreamType, append([]byte(nil), col.upstreamBody...)
}

type archivedRequestMeta struct {
	RequestID                string   `json:"request_id"`
	CreatedAt                string   `json:"created_at"`
	RequestPath              string   `json:"request_path,omitempty"`
	Method                   string   `json:"method,omitempty"`
	Model                    string   `json:"model,omitempty"`
	UpstreamModel            string   `json:"upstream_model,omitempty"`
	Group                    string   `json:"group,omitempty"`
	UserId                   int      `json:"user_id,omitempty"`
	Username                 string   `json:"username,omitempty"`
	TokenName                string   `json:"token_name,omitempty"`
	ChannelId                int      `json:"channel_id,omitempty"`
	ChannelName              string   `json:"channel_name,omitempty"`
	StatusCode               int      `json:"status_code"`
	ErrorCode                string   `json:"error_code,omitempty"`
	ErrorType                string   `json:"error_type,omitempty"`
	ErrorMessage             string   `json:"error_message,omitempty"`
	IsStream                 bool     `json:"is_stream"`
	UseTimeSeconds           int      `json:"use_time_seconds,omitempty"`
	Attempts                 int      `json:"attempts,omitempty"`
	UsedChannels             []string `json:"used_channels,omitempty"`
	RequestBodySaved         bool     `json:"request_body_saved"`
	UpstreamErrorStatus      int      `json:"upstream_error_status,omitempty"`
	UpstreamErrorContentType string   `json:"upstream_error_content_type,omitempty"`
}

var requestArchiveLastCleanup atomic.Int64

const requestArchiveCleanupInterval = 10 * time.Minute

func requestArchiveRootDir() string {
	dir := strings.TrimSpace(constant.RequestArchiveDir)
	if dir == "" {
		dir = "data/request-archive"
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

// saveFailedRequestArchive persists the client request body and the upstream
// error response of a finally failed attempt. Files are written asynchronously;
// the returned directory is the absolute path recorded in the error log.
func saveFailedRequestArchive(c *gin.Context, relayInfo *relaycommon.RelayInfo, apiErr *types.NewAPIError) (string, bool) {
	if c == nil || c.Request == nil || apiErr == nil || !constant.RequestArchiveEnabled {
		return "", false
	}
	if apiErr.StatusCode == http.StatusTooManyRequests {
		return "", false
	}
	// Only failures that reached an upstream are archived: a local error
	// (conversion, validation, quota) has no upstream response to record.
	hasUpstream, upstreamStatus, upstreamType, upstreamBody := requestArchiveCollectorFromContext(c.Request.Context()).upstreamError()
	if !hasUpstream || upstreamStatus == http.StatusTooManyRequests {
		return "", false
	}

	now := time.Now()
	requestID := c.GetString(common.RequestIdKey)
	if requestID == "" {
		requestID = strconv.FormatInt(now.UnixNano(), 10)
	}
	dir, err := filepath.Abs(filepath.Join(
		requestArchiveRootDir(),
		now.Format("2006-01-02"),
		now.Format("150405")+"_"+sanitizeArchiveName(requestID),
	))
	if err != nil {
		common.SysError(common.LogText("failed to resolve request archive path: %v", err))
		return "", false
	}

	var bodyReader io.ReadCloser
	if cached, ok := c.Get(common.KeyBodyStorage); ok {
		if storage, ok := cached.(common.BodyStorage); ok {
			if reader, readerErr := storage.NewReader(); readerErr == nil {
				bodyReader = reader
			}
		}
	}

	meta := buildArchivedRequestMeta(c, relayInfo, apiErr)
	meta.RequestID = requestID
	meta.CreatedAt = now.Format(time.RFC3339)
	meta.RequestBodySaved = bodyReader != nil
	meta.UpstreamErrorStatus = upstreamStatus
	meta.UpstreamErrorContentType = upstreamType
	metaBytes, err := common.Marshal(meta)
	if err != nil {
		if bodyReader != nil {
			_ = bodyReader.Close()
		}
		return "", false
	}

	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				common.SysError(common.LogText("request archive writer panic: %v", r))
			}
		}()
		if bodyReader != nil {
			defer bodyReader.Close()
		}
		if writeErr := writeRequestArchive(dir, bodyReader, upstreamBody, metaBytes); writeErr != nil {
			common.SysError(common.LogText("failed to write request archive %s: %v", dir, writeErr))
			return
		}
		cleanupRequestArchives()
	})

	return dir, true
}

func buildArchivedRequestMeta(c *gin.Context, relayInfo *relaycommon.RelayInfo, apiErr *types.NewAPIError) archivedRequestMeta {
	meta := archivedRequestMeta{
		StatusCode:   apiErr.StatusCode,
		ErrorCode:    string(apiErr.GetErrorCode()),
		ErrorType:    string(apiErr.GetErrorType()),
		ErrorMessage: apiErr.MaskSensitiveErrorWithStatusCode(common.UpstreamAddresses(c)...),
	}
	if c.Request != nil {
		meta.Method = c.Request.Method
		if c.Request.URL != nil {
			meta.RequestPath = c.Request.URL.Path
		}
	}
	meta.UserId = c.GetInt("id")
	meta.Username = c.GetString("username")
	meta.TokenName = c.GetString("token_name")
	meta.ChannelId = common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	meta.ChannelName = common.GetContextKeyString(c, constant.ContextKeyChannelName)
	meta.IsStream = common.GetContextKeyBool(c, constant.ContextKeyIsStream)
	meta.UsedChannels = c.GetStringSlice("use_channel")
	if startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime); !startTime.IsZero() {
		meta.UseTimeSeconds = int(time.Since(startTime).Seconds())
	}
	if relayInfo != nil {
		meta.Model = relayInfo.OriginModelName
		meta.Group = relayInfo.UsingGroup
		meta.IsStream = meta.IsStream || relayInfo.IsStream
		meta.Attempts = relayInfo.RetryIndex + 1
		if relayInfo.ChannelMeta != nil {
			meta.UpstreamModel = relayInfo.UpstreamModelName
		}
	}
	return meta
}

// writeRequestArchive persists one archive directory. The archive holds the full
// client request body, so the directory is 0700 and every file is 0600 instead of
// relying on the process umask.
func writeRequestArchive(dir string, body io.Reader, upstreamBody, metaBytes []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if body != nil {
		bodyFile, err := os.OpenFile(filepath.Join(dir, "request.body"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err = io.Copy(bodyFile, body); err != nil {
			_ = bodyFile.Close()
			return err
		}
		if err = bodyFile.Close(); err != nil {
			return err
		}
	}
	if len(upstreamBody) > 0 {
		if err := os.WriteFile(filepath.Join(dir, "upstream_error.txt"), upstreamBody, 0o600); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, "meta.json"), metaBytes, 0o600)
}

func sanitizeArchiveName(name string) string {
	var builder strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			builder.WriteRune(r)
		default:
			builder.WriteByte('_')
		}
		if builder.Len() >= 64 {
			break
		}
	}
	if builder.Len() == 0 {
		return "request"
	}
	return builder.String()
}

// cleanupRequestArchives applies the retention limits after a successful write.
// It is throttled so archive writers do not scan the directory on every failure.
func cleanupRequestArchives() {
	if !constant.RequestArchiveEnabled {
		return
	}
	now := time.Now().Unix()
	last := requestArchiveLastCleanup.Load()
	if now-last < int64(requestArchiveCleanupInterval.Seconds()) {
		return
	}
	if !requestArchiveLastCleanup.CompareAndSwap(last, now) {
		return
	}
	cleanupRequestArchivesIn(requestArchiveRootDir(), constant.RequestArchiveKeepDays, constant.RequestArchiveKeepCount)
}

// CleanupRequestArchivesOnStartup runs the retention sweep once at boot and
// starts the throttle window used by writers.
func CleanupRequestArchivesOnStartup() {
	if !constant.RequestArchiveEnabled {
		return
	}
	requestArchiveLastCleanup.Store(time.Now().Unix())
	cleanupRequestArchivesIn(requestArchiveRootDir(), constant.RequestArchiveKeepDays, constant.RequestArchiveKeepCount)
}

type archivedRequestEntry struct {
	path    string
	modTime time.Time
}

// cleanupRequestArchivesIn removes date directories older than keepDays and,
// when keepCount is positive, the oldest request directories beyond the limit.
func cleanupRequestArchivesIn(root string, keepDays, keepCount int) {
	dateEntries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			common.SysError(common.LogText("failed to read request archive directory %s: %v", root, err))
		}
		return
	}

	cutoff := time.Now().AddDate(0, 0, -keepDays)
	cutoffDay := time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, cutoff.Location())

	var archives []archivedRequestEntry
	for _, dateEntry := range dateEntries {
		if !dateEntry.IsDir() {
			continue
		}
		date, parseErr := time.ParseInLocation("2006-01-02", dateEntry.Name(), time.Local)
		if parseErr != nil {
			continue
		}
		dateDir := filepath.Join(root, dateEntry.Name())
		if keepDays > 0 && date.Before(cutoffDay) {
			if err := os.RemoveAll(dateDir); err != nil {
				common.SysError(common.LogText("failed to remove expired request archive %s: %v", dateDir, err))
			}
			continue
		}
		requestEntries, readErr := os.ReadDir(dateDir)
		if readErr != nil {
			continue
		}
		for _, requestEntry := range requestEntries {
			if !requestEntry.IsDir() {
				continue
			}
			info, infoErr := requestEntry.Info()
			if infoErr != nil {
				continue
			}
			archives = append(archives, archivedRequestEntry{
				path:    filepath.Join(dateDir, requestEntry.Name()),
				modTime: info.ModTime(),
			})
		}
	}

	if keepCount <= 0 || len(archives) <= keepCount {
		return
	}
	sort.Slice(archives, func(i, j int) bool { return archives[i].modTime.Before(archives[j].modTime) })
	for _, entry := range archives[:len(archives)-keepCount] {
		if err := os.RemoveAll(entry.path); err != nil {
			common.SysError(common.LogText("failed to remove excess request archive %s: %v", entry.path, err))
		}
	}
}

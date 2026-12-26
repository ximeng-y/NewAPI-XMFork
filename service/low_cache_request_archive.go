package service

import (
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// 低缓存命中率请求体留样：判定依据是原生上游 usage（见 relay/common/cache_usage_evidence.go），
// 留样内容为客户端原始 JSON 请求体。任何失败都不影响转发、响应和计费。

const (
	lowCacheArchiveDirName          = "low-cache"
	lowCacheArchiveTempDirName      = ".tmp"
	lowCacheArchiveBodyFileName     = "request.json.gz"
	lowCacheArchiveUpstreamFileName = "upstream.json.gz"
	lowCacheArchiveMetaFileName     = "meta.json"
	lowCacheArchiveVersion          = 1
	lowCacheArchiveMetaVersionV2    = 2
	lowCacheArchiveMaxQueuedJobs    = 4
	lowCacheArchiveCleanupPeriod    = time.Hour
	lowCacheArchiveCurrentDayBatch  = 5
	lowCacheArchiveShutdownGrace    = 5 * time.Second
	lowCacheArchiveCurrentItemID    = "current"
	lowCacheArchiveHistoryDirFormat = "previous-%d"
	lowCacheArchiveEvictedDirName   = ".evicted"
	lowCacheArchiveEvictedFileExt   = ".json"
)

// v2 诊断包中正文来源名称。
const (
	LowCacheArchiveSourceClient   = "client"
	LowCacheArchiveSourceUpstream = "upstream"
)

// v2 诊断包中正文来源状态。
const (
	LowCacheArchiveSourceStateSaved        = "saved"
	LowCacheArchiveSourceStatePending      = "pending"
	LowCacheArchiveSourceStateNotCaptured  = "not_captured"
	LowCacheArchiveSourceStateWriteFailed  = "write_failed"
	LowCacheArchiveSourceStateCapacityFull = "capacity_full"
	LowCacheArchiveSourceStateQueueFull    = "queue_full"
	LowCacheArchiveSourceStateNotRecorded  = "not_recorded"
)

// v2 诊断包中历史状态。
const (
	LowCacheHistoryStateReady       = "ready"
	LowCacheHistoryStatePartial     = "partial"
	LowCacheHistoryStateDisabled    = "disabled"
	LowCacheHistoryStateUnavailable = "unavailable"
	LowCacheHistoryStateNotRecorded = "not_recorded"
)

// 缓存诊断分类。
const (
	LowCacheClassificationZeroHit = "zero_hit"
	LowCacheClassificationLowHit  = "low_hit"
	LowCacheClassificationNormal  = "normal"
	LowCacheClassificationUnknown = "unknown"
)

// 留样状态。
type LowCacheArchiveState string

const (
	LowCacheArchiveStateNotSaved    LowCacheArchiveState = "not_saved"
	LowCacheArchiveStatePending     LowCacheArchiveState = "pending"
	LowCacheArchiveStateSaved       LowCacheArchiveState = "saved"
	LowCacheArchiveStateExpired     LowCacheArchiveState = "expired"
	LowCacheArchiveStateEvicted     LowCacheArchiveState = "evicted"
	LowCacheArchiveStateWriteFailed LowCacheArchiveState = "write_failed"
)

// 未留样原因。
const (
	LowCacheArchiveReasonInputBelowMin = "input_below_min"
	LowCacheArchiveReasonRateNotLow    = "rate_not_low"
	LowCacheArchiveReasonUsageUnknown  = "usage_unknown"
	LowCacheArchiveReasonDisabled      = "disabled"
	LowCacheArchiveReasonConsumeLogOff = "consume_log_disabled"
	LowCacheArchiveReasonQueueFull     = "queue_full"
	LowCacheArchiveReasonReaderFailed  = "reader_failed"
	LowCacheArchiveReasonCapacityFull  = "capacity_full"
	LowCacheArchiveReasonWriteFailed   = "write_failed"
)

var errLowCacheArchiveCapacity = errors.New("low cache archive capacity exhausted")

// lowCacheArchiveRefPattern 校验服务端生成的相对引用，拒绝任何客户端可控路径。
var lowCacheArchiveRefPattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}/[0-9a-f]{16}$`)

// LowCacheArchiveInfo 是日志 other.admin_info.low_cache.archive 的结构。
type LowCacheArchiveInfo struct {
	State             LowCacheArchiveState `json:"state"`
	Reason            string               `json:"reason,omitempty"`
	Ref               string               `json:"ref,omitempty"`
	OriginalBodyBytes int64                `json:"original_body_bytes,omitempty"`
	CreatedAt         int64                `json:"created_at,omitempty"`
	ExpiresAt         int64                `json:"expires_at,omitempty"`
}

// LowCacheLogInfo 是日志 other.admin_info.low_cache 的结构，只在管理员视图出现。
// 未知指标保持 null 与 known 标志，不能写成可靠的 0。
type LowCacheLogInfo struct {
	Version               int                 `json:"version"`
	Source                string              `json:"source,omitempty"`
	CacheReadReported     bool                `json:"cache_read_reported"`
	InputTokensTotalKnown bool                `json:"input_tokens_total_known"`
	InputTokensTotal      *int64              `json:"input_tokens_total"`
	CacheReadTokens       *int64              `json:"cache_read_tokens"`
	HitRatePercent        *float64            `json:"hit_rate_percent"`
	Classification        string              `json:"classification"`
	ThresholdPercent      float64             `json:"threshold_percent"`
	MinInputTokens        int                 `json:"min_input_tokens"`
	Archive               LowCacheArchiveInfo `json:"archive"`
}

// lowCacheArchiveSourceMeta 是一种正文来源在诊断包内的状态与长度。
type lowCacheArchiveSourceMeta struct {
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
	OriginalBytes int64  `json:"original_bytes,omitempty"`
	GzipBytes     int64  `json:"gzip_bytes,omitempty"`
}

// lowCacheArchiveCacheMeta 是可靠的原生缓存指标；未知时不出现在包内。
type lowCacheArchiveCacheMeta struct {
	Source         string  `json:"source,omitempty"`
	CacheRead      int64   `json:"cache_read_tokens"`
	InputTotal     int64   `json:"input_tokens_total"`
	HitRate        float64 `json:"hit_rate_percent"`
	Classification string  `json:"classification,omitempty"`
}

// lowCacheArchiveRequestMeta 描述诊断包内的一个请求项（本次或历史）。
// 只保存非密钥字段，不包含请求头、Key 或错误对象。
type lowCacheArchiveRequestMeta struct {
	RequestID   string                    `json:"request_id,omitempty"`
	Attempt     int                       `json:"attempt"`
	Sequence    uint64                    `json:"sequence,omitempty"`
	SentAt      int64                     `json:"sent_at,omitempty"`
	Status      string                    `json:"status,omitempty"`
	ChannelID   int                       `json:"channel_id,omitempty"`
	UserID      int                       `json:"user_id,omitempty"`
	TokenID     int                       `json:"token_id,omitempty"`
	ClientModel string                    `json:"client_model,omitempty"`
	RouteModel  string                    `json:"route_model,omitempty"`
	ActualModel string                    `json:"actual_model,omitempty"`
	Format      string                    `json:"format,omitempty"`
	Cache       *lowCacheArchiveCacheMeta `json:"cache,omitempty"`
	Client      lowCacheArchiveSourceMeta `json:"client"`
	Upstream    lowCacheArchiveSourceMeta `json:"upstream"`
}

// lowCacheArchiveMeta 是留样目录内的 meta.json，不含正文与鉴权请求头。
// 版本 1 保持原有字段含义；版本 2 增加双来源与历史描述。
type lowCacheArchiveMeta struct {
	Version           int     `json:"version"`
	RequestID         string  `json:"request_id"`
	CreatedAt         int64   `json:"created_at"`
	ExpiresAt         int64   `json:"expires_at"`
	OriginalBodyBytes int64   `json:"original_body_bytes"`
	GzipBodyBytes     int64   `json:"gzip_body_bytes"`
	Model             string  `json:"model,omitempty"`
	RequestPath       string  `json:"request_path,omitempty"`
	Source            string  `json:"source,omitempty"`
	CacheReadTokens   int64   `json:"cache_read_tokens"`
	InputTokensTotal  int64   `json:"input_tokens_total"`
	HitRatePercent    float64 `json:"hit_rate_percent"`

	HistoryState     string                       `json:"history_state,omitempty"`
	HistoryRequested *int                         `json:"history_requested"`
	HistoryReason    string                       `json:"history_reason,omitempty"`
	HistoryConfig    *int                         `json:"history_config_count,omitempty"`
	IdentityKnown    *bool                        `json:"identity_known,omitempty"`
	Current          *lowCacheArchiveRequestMeta  `json:"current,omitempty"`
	History          []lowCacheArchiveRequestMeta `json:"history,omitempty"`
}

type lowCacheArchiveEvictedMarker struct {
	Ref       string `json:"ref"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
}

type lowCacheArchiveCleanupPackage struct {
	ref             string
	path            string
	size            int64
	createdAt       int64
	expiresAt       int64
	savedAt         time.Time
	readable        bool
	evictionPending bool
}

type lowCacheArchiveInventory struct {
	all                map[string][]lowCacheArchiveCleanupPackage
	capacityCandidates map[string][]lowCacheArchiveCleanupPackage
	totalBytes         int64
}

type lowCacheArchiveRemoval struct {
	freed           int64
	fullyRemoved    bool
	needsCorrection bool
}

type lowCacheArchiveJob struct {
	ref           string
	finalDir      string
	tempDir       string
	body          io.ReadCloser
	expectedBytes int64
	meta          lowCacheArchiveMeta
	capture       *lowCacheRecentArchiveCapture
	// extraBytes 统计本次包内历史与上游来源实际写入的 gzip 字节。
	extraBytes int64
	// recentTimedOut 表示有近期项未在等待预算内写完，未完成的来源不能留下 pending。
	recentTimedOut bool
}

var (
	lowCacheArchiveQueue      chan *lowCacheArchiveJob
	lowCacheArchivePending    sync.Map // ref -> struct{}，只包含排队与写入中的任务
	lowCacheArchiveUsedBytes  atomic.Int64
	lowCacheArchiveCapacityMu sync.Mutex
	lowCacheArchiveWake       chan struct{}
	lowCacheArchiveStop       chan struct{}
	lowCacheArchiveStopOnce   sync.Once
	lowCacheArchiveWG         sync.WaitGroup
	lowCacheArchiveStartOnce  sync.Once
)

// lowCacheArchiveRootDir 返回本次留样专属的 low-cache 根目录。
func lowCacheArchiveRootDir() string {
	return filepath.Join(requestArchiveRootDir(), lowCacheArchiveDirName)
}

func lowCacheArchiveTempRoot() string {
	return filepath.Join(lowCacheArchiveRootDir(), lowCacheArchiveTempDirName)
}

func lowCacheArchiveFinalDir(ref string) (string, bool) {
	if !lowCacheArchiveRefPattern.MatchString(ref) {
		return "", false
	}
	dir := filepath.Join(lowCacheArchiveRootDir(), filepath.FromSlash(ref))
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	root, err := filepath.Abs(lowCacheArchiveRootDir())
	if err != nil {
		return "", false
	}
	// 目录穿越防护：解析后的绝对路径必须仍在专属根目录内
	if abs == root || !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
		return "", false
	}
	return abs, true
}

func newLowCacheArchiveRef(now time.Time) (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return now.UTC().Format("2006-01-02") + "/" + hex.EncodeToString(buf), nil
}

// StartLowCacheArchive 建立容量基线、清理半成品并启动单 writer 与过期清理。
// 近期请求缓冲在同一生命周期内启动，不新增独立入口。
func StartLowCacheArchive() {
	lowCacheArchiveStartOnce.Do(func() {
		lowCacheArchiveQueue = make(chan *lowCacheArchiveJob, lowCacheArchiveMaxQueuedJobs)
		lowCacheArchiveWake = make(chan struct{}, 1)
		lowCacheArchiveStop = make(chan struct{})

		removeLowCacheArchiveTempDirs()
		lowCacheArchiveUsedBytes.Store(lowCacheArchiveCurrentUsage())

		lowCacheArchiveWG.Add(2)
		go func() {
			defer lowCacheArchiveWG.Done()
			lowCacheArchiveWriterLoop()
		}()
		go func() {
			defer lowCacheArchiveWG.Done()
			lowCacheArchiveCleanupLoop()
		}()
		startLowCacheRecent()
	})
}

// ShutdownLowCacheArchive 停止接收新任务，按既有停机预算处理队列后退出。
func ShutdownLowCacheArchive() {
	shutdownLowCacheRecent()
	lowCacheArchiveStopOnce.Do(func() {
		if lowCacheArchiveStop == nil {
			return
		}
		close(lowCacheArchiveStop)
		done := make(chan struct{})
		go func() {
			lowCacheArchiveWG.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(lowCacheArchiveShutdownGrace):
			common.SysError(common.LogText("low cache archive shutdown timed out, dropping queued jobs"))
		}
		// 不论是否在预算内退出，队列里剩余的任务都要结算，否则正文句柄与
		// 近期引用不会被释放。
		lowCacheArchiveDropQueued()
	})
}

func lowCacheArchiveDropQueued() {
	if lowCacheArchiveQueue == nil {
		return
	}
	for {
		select {
		case job := <-lowCacheArchiveQueue:
			if job == nil {
				continue
			}
			closeLowCacheArchiveJob(job)
			lowCacheArchivePending.Delete(job.ref)
			_ = os.RemoveAll(job.tempDir)
		default:
			return
		}
	}
}

func closeLowCacheArchiveJob(job *lowCacheArchiveJob) {
	if job == nil {
		return
	}
	if job.body != nil {
		_ = job.body.Close()
		job.body = nil
	}
	if job.capture != nil {
		releaseLowCacheRecentArchiveCapture(job.capture)
		job.capture = nil
	}
}

func lowCacheArchiveWriterLoop() {
	for {
		select {
		case <-lowCacheArchiveStop:
			return
		case job := <-lowCacheArchiveQueue:
			if job == nil {
				continue
			}
			lowCacheArchiveWrite(job)
			lowCacheArchivePending.Delete(job.ref)
			select {
			case <-lowCacheArchiveStop:
				lowCacheArchiveDropQueued()
				return
			default:
			}
		}
	}
}

func lowCacheArchiveCleanupLoop() {
	cleanupLowCacheArchives()
	ticker := time.NewTicker(lowCacheArchiveCleanupPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-lowCacheArchiveStop:
			return
		case <-lowCacheArchiveWake:
			cleanupLowCacheArchives()
		case <-ticker.C:
			cleanupLowCacheArchives()
		}
	}
}

// cappedWriter 把近期缓冲的写入限制在剩余预算内，超出时立即失败。
type cappedWriter struct {
	w         io.Writer
	remaining int64
	written   int64
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > c.remaining {
		return 0, errLowCacheArchiveCapacity
	}
	n, err := c.w.Write(p)
	c.remaining -= int64(n)
	c.written += int64(n)
	return n, err
}

// lowCacheArchiveWrite 完整发布一个样本，再按发布后的实际占用唤醒容量回收。
// 任何失败都不会留下可读的半成品。
func lowCacheArchiveWrite(job *lowCacheArchiveJob) {
	defer closeLowCacheArchiveJob(job)

	// 等待本次与候选的近期写盘有界完成；不发生在请求主线上
	if job.capture != nil {
		if !waitLowCacheRecentItem(job.capture.Current, 0) {
			job.recentTimedOut = true
		}
		for _, candidate := range job.capture.Candidates {
			if !waitLowCacheRecentItem(candidate, 0) {
				job.recentTimedOut = true
			}
		}
	}
	job.refreshMetaFromCapture()

	lowCacheArchiveCapacityMu.Lock()
	defer lowCacheArchiveCapacityMu.Unlock()

	if err := os.MkdirAll(job.tempDir, 0o700); err != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive temp dir failed: %v", err))
		return
	}

	bodyPath := filepath.Join(job.tempDir, lowCacheArchiveBodyFileName)
	bodyFile, err := os.OpenFile(bodyPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive body file failed: %v", err))
		return
	}

	gzWriter := gzip.NewWriter(bodyFile)
	written, copyErr := io.Copy(gzWriter, job.body)
	closeErr := gzWriter.Close()
	fileErr := bodyFile.Close()

	if copyErr != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive body copy failed: %v", copyErr))
		return
	}
	if closeErr != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive gzip finalize failed: %v", closeErr))
		return
	}
	if fileErr != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive body close failed: %v", fileErr))
		return
	}
	if written != job.expectedBytes {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive body size mismatch: expected %d, wrote %d", job.expectedBytes, written))
		return
	}

	bodyInfo, err := os.Stat(bodyPath)
	if err != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive body stat failed: %v", err))
		return
	}
	gzipBytes := bodyInfo.Size()
	job.meta.GzipBodyBytes = gzipBytes
	if job.meta.Current != nil {
		// 本次客户端正文由 job.body 直接写入，写入成功即可读
		job.meta.Current.Client.State = LowCacheArchiveSourceStateSaved
		job.meta.Current.Client.Reason = ""
		job.meta.Current.Client.GzipBytes = gzipBytes
		job.meta.Current.Client.OriginalBytes = written
	}

	// 本次上游正文：来源复制失败只影响该来源
	if job.meta.Current != nil && job.capture != nil {
		job.writeCapturedSource(job.capture.Current, LowCacheArchiveSourceUpstream, filepath.Join(job.tempDir, lowCacheArchiveUpstreamFileName), &job.meta.Current.Upstream)
	}

	// 历史项：优先上游来源，其次客户端来源；单个来源失败不影响其他来源
	for index, candidate := range job.capture.candidatesOrNil() {
		target := filepath.Join(job.tempDir, fmt.Sprintf(lowCacheArchiveHistoryDirFormat, index+1))
		if err := os.MkdirAll(target, 0o700); err != nil {
			continue
		}
		meta := &job.meta.History[index]
		job.writeCapturedSource(candidate, LowCacheArchiveSourceUpstream, filepath.Join(target, "upstream.json.gz"), &meta.Upstream)
		job.writeCapturedSource(candidate, LowCacheArchiveSourceClient, filepath.Join(target, "request.json.gz"), &meta.Client)
	}

	lowCacheArchiveUpdateHistorySummary(&job.meta)

	metaBytes, err := common.Marshal(job.meta)
	if err != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive meta marshal failed: %v", err))
		return
	}
	if err := os.WriteFile(filepath.Join(job.tempDir, lowCacheArchiveMetaFileName), metaBytes, 0o600); err != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive meta write failed: %v", err))
		return
	}

	parent := filepath.Dir(job.finalDir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive parent dir failed: %v", err))
		return
	}
	// 关闭文件后再 rename 发布最终目录
	if err := os.Rename(job.tempDir, job.finalDir); err != nil {
		failLowCacheArchiveWrite(job, common.LogText("low cache archive publish failed: %v", err))
		return
	}
	packageBytes := gzipBytes + int64(len(metaBytes)) + job.extraBytes
	used := lowCacheArchiveUsedBytes.Add(packageBytes)
	if used <= operation_setting.GetLowCacheArchiveSnapshot().LowCacheArchiveMaxStorageBytes() {
		return
	}
	// 容量为 1 的信号合并并发通知；实际回收由既有单 cleaner 扫描磁盘完成。
	select {
	case lowCacheArchiveWake <- struct{}{}:
	default:
	}
}

// candidatesOrNil 返回冻结的历史候选，没有候选时为空切片。
func (capture *lowCacheRecentArchiveCapture) candidatesOrNil() []*lowCacheRecentItem {
	if capture == nil {
		return nil
	}
	return capture.Candidates
}

// writeCapturedSource 原样复制一个近期来源的 gzip 快照到诊断包。任何失败都
// 只更新该来源状态，删除半成品，不影响其他来源。
func (job *lowCacheArchiveJob) writeCapturedSource(item *lowCacheRecentItem, source, dstPath string, meta *lowCacheArchiveSourceMeta) {
	if item == nil {
		return
	}
	snapshot := snapshotLowCacheRecentItem(item)
	meta.OriginalBytes = sourceOriginalBytes(snapshot, source)
	var srcPath string
	var captured lowCacheRecentSource
	if source == LowCacheArchiveSourceUpstream {
		captured = snapshot.Upstream
		srcPath = snapshot.UpstreamPath
	} else {
		captured = snapshot.Client
		srcPath = snapshot.ClientPath
	}
	if captured.State != lowCacheRecentSourceSaved {
		if captured.State == "" || job.recentTimedOut {
			// 等待预算内没有写完：包已发布，不能留下永远 pending 的来源
			meta.State = LowCacheArchiveSourceStateWriteFailed
			meta.Reason = "incomplete_body"
			return
		}
		meta.State = captured.State
		meta.Reason = captured.Reason
		return
	}
	written, err := lowCacheRecentCopyFile(srcPath, dstPath)
	if err != nil {
		_ = os.Remove(dstPath)
		meta.State = LowCacheArchiveSourceStateWriteFailed
		meta.Reason = "write_failed"
		return
	}
	meta.State = LowCacheArchiveSourceStateSaved
	meta.GzipBytes = written
	job.extraBytes += written
}

// refreshMetaFromCapture 在等待近期写入完成后刷新本次项的可靠指标与来源状态。
// 本次客户端正文仍由 job.body 直接写入 request.json.gz，状态由写入结果决定。
func (job *lowCacheArchiveJob) refreshMetaFromCapture() {
	if job.capture == nil || job.capture.Current == nil || job.meta.Current == nil {
		return
	}
	snapshot := snapshotLowCacheRecentItem(job.capture.Current)
	job.meta.Current.Cache = cacheMetaOf(snapshot)
	job.meta.Current.SentAt = snapshot.SentAt
	job.meta.Current.Status = snapshot.Status
	job.meta.Current.Sequence = snapshot.Sequence
	if snapshot.Upstream.State != "" {
		job.meta.Current.Upstream.State = snapshot.Upstream.State
		job.meta.Current.Upstream.Reason = snapshot.Upstream.Reason
		job.meta.Current.Upstream.OriginalBytes = snapshot.Upstream.OriginalBytes
	}
	for index := range job.meta.History {
		if index >= len(job.capture.Candidates) {
			break
		}
		candidate := snapshotLowCacheRecentItem(job.capture.Candidates[index])
		job.meta.History[index].Cache = cacheMetaOf(candidate)
		job.meta.History[index].Status = candidate.Status
		job.meta.History[index].SentAt = candidate.SentAt
		job.meta.History[index].Sequence = candidate.Sequence
	}
}

func sourceOriginalBytes(snapshot lowCacheRecentSnapshot, source string) int64 {
	if source == LowCacheArchiveSourceUpstream {
		return snapshot.Upstream.OriginalBytes
	}
	return snapshot.Client.OriginalBytes
}

func cacheMetaOf(snapshot lowCacheRecentSnapshot) *lowCacheArchiveCacheMeta {
	if !snapshot.Metrics.Known {
		return nil
	}
	return &lowCacheArchiveCacheMeta{
		Source:         snapshot.Metrics.Source,
		CacheRead:      snapshot.Metrics.CacheRead,
		InputTotal:     snapshot.Metrics.InputTotal,
		HitRate:        snapshot.Metrics.HitRate,
		Classification: snapshot.Metrics.Classification,
	}
}

// lowCacheArchiveUpdateHistorySummary 依据各历史项的可读来源归并历史状态。
func lowCacheArchiveUpdateHistorySummary(meta *lowCacheArchiveMeta) {
	if meta == nil {
		return
	}
	switch {
	case meta.HistoryRequested == nil:
		meta.HistoryState = LowCacheHistoryStateUnavailable
		if meta.HistoryReason == "" {
			meta.HistoryReason = lowCacheHistoryReasonCaptureUnavailable
		}
	case *meta.HistoryRequested == 0:
		meta.HistoryState = LowCacheHistoryStateDisabled
		meta.HistoryReason = ""
	case meta.IdentityKnown != nil && !*meta.IdentityKnown:
		meta.HistoryState = LowCacheHistoryStateUnavailable
		meta.HistoryReason = lowCacheHistoryReasonIdentityUnknown
	default:
		usable := 0
		for _, item := range meta.History {
			if item.Upstream.State == LowCacheArchiveSourceStateSaved || item.Client.State == LowCacheArchiveSourceStateSaved {
				usable++
			}
		}
		if len(meta.History) >= *meta.HistoryRequested && usable == len(meta.History) {
			meta.HistoryState = LowCacheHistoryStateReady
			meta.HistoryReason = ""
			return
		}
		meta.HistoryState = LowCacheHistoryStatePartial
		if meta.HistoryReason == "" {
			if len(meta.History) < *meta.HistoryRequested {
				meta.HistoryReason = lowCacheHistoryReasonCandidateShortage
			} else {
				meta.HistoryReason = lowCacheHistoryReasonSourceUnavailable
			}
		}
	}
}

func failLowCacheArchiveWrite(job *lowCacheArchiveJob, message string) {
	if message != "" {
		common.SysError(message)
	}
	// 写失败清理自己的半成品，绝不发布截断正文
	if job != nil && job.tempDir != "" {
		_ = os.RemoveAll(job.tempDir)
	}
}

// LowCacheArchiveDecision 是一次请求的缓存判定结果。
type LowCacheArchiveDecision struct {
	InScope        bool
	Classification string
	Reliable       bool
	Source         string
	CacheRead      int64
	InputTotal     int64
	HitRate        float64
	ShouldSave     bool
	Reason         string
	Threshold      float64
	MinInputTokens int
}

// LowCacheArchiveResponseComplete 判断最终响应是否完整成功。SSE 除正常结束外还要求
// 原生完成事件，裸 EOF、失败、取消、超时、扫描错误都不算完成。
func LowCacheArchiveResponseComplete(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	if !info.IsStream {
		return true
	}
	if info.StreamStatus == nil {
		return false
	}
	snapshot := info.StreamStatus.OutcomeSnapshot()
	if snapshot.Response != relaycommon.ResponseOutcomeCompleted || snapshot.HasErrors {
		return false
	}
	if snapshot.EndReason != relaycommon.StreamEndReasonDone && snapshot.EndReason != relaycommon.StreamEndReasonEOF {
		return false
	}
	return info.StreamStatus.EndError == nil
}

// JudgeLowCacheArchive 依据原生证据与当前设置判定留样结果。
func JudgeLowCacheArchive(info *relaycommon.RelayInfo, settings operation_setting.LogSettingSnapshot) LowCacheArchiveDecision {
	decision := LowCacheArchiveDecision{
		Threshold:      settings.LowCacheArchiveThresholdPercent,
		MinInputTokens: settings.LowCacheArchiveMinInputTokens,
	}
	if info == nil || info.CacheUsage == nil {
		return decision
	}
	decision.InScope = true
	decision.Source = string(info.CacheUsage.Source)
	if !info.CacheUsage.Reliable() {
		decision.Classification = LowCacheClassificationUnknown
		decision.Reason = LowCacheArchiveReasonUsageUnknown
		return decision
	}
	hitRate, ok := info.CacheUsage.HitRatePercent()
	if !ok {
		decision.Classification = LowCacheClassificationUnknown
		decision.Reason = LowCacheArchiveReasonUsageUnknown
		return decision
	}
	decision.Reliable = true
	decision.CacheRead = info.CacheUsage.CacheReadTokens
	decision.InputTotal = info.CacheUsage.InputTokensTotal
	decision.HitRate = hitRate

	switch {
	case decision.CacheRead == 0:
		decision.Classification = LowCacheClassificationZeroHit
	case hitRate < settings.LowCacheArchiveThresholdPercent:
		decision.Classification = LowCacheClassificationLowHit
	default:
		decision.Classification = LowCacheClassificationNormal
		decision.Reason = LowCacheArchiveReasonRateNotLow
		return decision
	}

	switch {
	case !settings.LowCacheArchiveEnabled:
		decision.Reason = LowCacheArchiveReasonDisabled
	case decision.InputTotal < int64(settings.LowCacheArchiveMinInputTokens):
		decision.Reason = LowCacheArchiveReasonInputBelowMin
	case !(hitRate < settings.LowCacheArchiveThresholdPercent):
		// 阈值是严格小于，零命中同样受约束：阈值为 0 时不匹配任何请求
		decision.Reason = LowCacheArchiveReasonRateNotLow
	case !LowCacheArchiveResponseComplete(info):
		decision.Reason = LowCacheArchiveReasonUsageUnknown
	default:
		decision.ShouldSave = true
	}
	return decision
}

// AttachLowCacheDiagnosis 在消费日志生成后、写入前附加诊断并提交留样任务。
// 返回值是写入日志的小型结构；ok 为 false 表示该请求不应产生诊断元数据。
func AttachLowCacheDiagnosis(c *gin.Context, relayInfo *relaycommon.RelayInfo) (*LowCacheLogInfo, bool) {
	if c == nil || relayInfo == nil {
		return nil, false
	}
	settings := operation_setting.GetLowCacheArchiveSnapshot()
	decision := JudgeLowCacheArchive(relayInfo, settings)
	if !decision.InScope {
		return nil, false
	}
	// 正常请求也更新近期元数据，随后才进入“不写日志元数据”的提前返回
	UpdateLowCacheRecentMetrics(relayInfo, decision)
	// 只有可靠的低命中／零命中才写诊断，避免为每个正常请求增加日志体积
	if !decision.Reliable || decision.Classification == LowCacheClassificationNormal {
		return nil, false
	}

	now := time.Now()
	info := &LowCacheLogInfo{
		Version:               lowCacheArchiveVersion,
		Source:                decision.Source,
		CacheReadReported:     true,
		InputTokensTotalKnown: true,
		InputTokensTotal:      common.GetPointer(decision.InputTotal),
		CacheReadTokens:       common.GetPointer(decision.CacheRead),
		HitRatePercent:        common.GetPointer(decision.HitRate),
		Classification:        decision.Classification,
		ThresholdPercent:      decision.Threshold,
		MinInputTokens:        decision.MinInputTokens,
		Archive: LowCacheArchiveInfo{
			State:  LowCacheArchiveStateNotSaved,
			Reason: decision.Reason,
		},
	}

	if !decision.ShouldSave {
		return info, true
	}
	if !common.LogConsumeEnabled {
		info.Archive.Reason = LowCacheArchiveReasonConsumeLogOff
		return info, true
	}

	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		info.Archive.Reason = LowCacheArchiveReasonReaderFailed
		return info, true
	}
	bodySize := storage.Size()
	if bodySize <= 0 {
		info.Archive.Reason = LowCacheArchiveReasonReaderFailed
		return info, true
	}

	ref, err := newLowCacheArchiveRef(now)
	if err != nil {
		info.Archive.Reason = LowCacheArchiveReasonWriteFailed
		return info, true
	}
	finalDir, ok := lowCacheArchiveFinalDir(ref)
	if !ok {
		info.Archive.Reason = LowCacheArchiveReasonWriteFailed
		return info, true
	}
	reader, err := storage.NewReader()
	if err != nil {
		info.Archive.Reason = LowCacheArchiveReasonReaderFailed
		return info, true
	}

	expiresAt := now.Add(time.Duration(settings.LowCacheArchiveRetentionSeconds()) * time.Second).Unix()
	requestID := c.GetString(common.RequestIdKey)
	requestPath := ""
	if c.Request != nil && c.Request.URL != nil {
		requestPath = c.Request.URL.Path
	}

	// 从近期缓冲转交本次项与已固定的历史候选；转交后由归档 job 释放
	capture := takeLowCacheRecentForArchive(requestID)
	identityKnown := relayInfo.LowCacheDiagnostic.ActualKnown && relayInfo.LowCacheDiagnostic.ActualModel != ""
	if capture != nil && capture.IdentityKnown {
		identityKnown = true
	}

	historyMeta := make([]lowCacheArchiveRequestMeta, 0, len(captureCandidates(capture)))
	for _, candidate := range captureCandidates(capture) {
		historyMeta = append(historyMeta, lowCacheArchiveRequestMetaOf(candidate))
	}

	job := &lowCacheArchiveJob{
		ref:           ref,
		finalDir:      finalDir,
		tempDir:       filepath.Join(lowCacheArchiveTempRoot(), strings.ReplaceAll(ref, "/", "_")),
		body:          reader,
		expectedBytes: bodySize,
		capture:       capture,
		meta: lowCacheArchiveMeta{
			Version:           lowCacheArchiveMetaVersionV2,
			RequestID:         requestID,
			CreatedAt:         now.Unix(),
			ExpiresAt:         expiresAt,
			OriginalBodyBytes: bodySize,
			Model:             relayInfo.OriginModelName,
			RequestPath:       requestPath,
			Source:            decision.Source,
			CacheReadTokens:   decision.CacheRead,
			InputTokensTotal:  decision.InputTotal,
			HitRatePercent:    decision.HitRate,
			HistoryRequested:  historyRequestedPointer(capture),
			HistoryConfig:     common.GetPointer(settings.LowCacheArchiveHistoryCountClamped()),
			IdentityKnown:     common.GetPointer(identityKnown),
			History:           historyMeta,
			Current: &lowCacheArchiveRequestMeta{
				RequestID:   requestID,
				Attempt:     relayInfo.RetryIndex,
				SentAt:      now.Unix(),
				Status:      lowCacheRecentStatusCompleted,
				ChannelID:   relayInfo.GetChannelID(),
				UserID:      relayInfo.UserId,
				TokenID:     relayInfo.TokenId,
				ClientModel: relayInfo.LowCacheDiagnostic.ClientModel,
				RouteModel:  relayInfo.GetUpstreamModelName(),
				ActualModel: relayInfo.LowCacheDiagnostic.ActualModel,
				Format:      string(relayInfo.LowCacheOutboundFormat()),
				Cache: &lowCacheArchiveCacheMeta{
					Source:         decision.Source,
					CacheRead:      decision.CacheRead,
					InputTotal:     decision.InputTotal,
					HitRate:        decision.HitRate,
					Classification: decision.Classification,
				},
				Client:   lowCacheArchiveSourceMeta{State: LowCacheArchiveSourceStatePending},
				Upstream: lowCacheArchiveSourceMeta{State: LowCacheArchiveSourceStateNotCaptured},
			},
		},
	}
	if capture != nil && capture.Current != nil {
		snapshot := snapshotLowCacheRecentItem(capture.Current)
		job.meta.Current.Attempt = snapshot.Attempt
		job.meta.Current.Sequence = snapshot.Sequence
		job.meta.Current.SentAt = snapshot.SentAt
		job.meta.Current.Status = snapshot.Status
		job.meta.Current.UserID = snapshot.UserID
		job.meta.Current.TokenID = snapshot.TokenID
		job.meta.Current.ClientModel = snapshot.ClientModel
		job.meta.Current.RouteModel = snapshot.RouteModel
		job.meta.Current.ActualModel = snapshot.ActualModel
		job.meta.Current.Format = snapshot.Format
		if cache := cacheMetaOf(snapshot); cache != nil {
			job.meta.Current.Cache = cache
		}
	}
	job.meta.HistoryReason = captureHistoryReason(capture)

	info.Archive = LowCacheArchiveInfo{
		State:             LowCacheArchiveStatePending,
		Ref:               ref,
		OriginalBodyBytes: bodySize,
		CreatedAt:         now.Unix(),
		ExpiresAt:         expiresAt,
	}

	if !enqueueLowCacheArchive(job) {
		info.Archive.State = LowCacheArchiveStateNotSaved
		info.Archive.Reason = LowCacheArchiveReasonQueueFull
		info.Archive.Ref = ""
		info.Archive.OriginalBodyBytes = 0
	}
	return info, true
}

// captureCandidates 返回冻结的历史候选；没有采集上下文时为空。
func captureCandidates(capture *lowCacheRecentArchiveCapture) []*lowCacheRecentItem {
	if capture == nil {
		return nil
	}
	return capture.Candidates
}

// historyRequestedPointer 返回发送时快照的 N；没有采集上下文时为 null。
func historyRequestedPointer(capture *lowCacheRecentArchiveCapture) *int {
	if capture == nil || !capture.RequestedKnown {
		return nil
	}
	return common.GetPointer(capture.Requested)
}

func captureHistoryReason(capture *lowCacheRecentArchiveCapture) string {
	if capture == nil || !capture.RequestedKnown {
		return lowCacheHistoryReasonCaptureUnavailable
	}
	if capture.Requested <= 0 {
		return ""
	}
	if !capture.IdentityKnown {
		return lowCacheHistoryReasonIdentityUnknown
	}
	return capture.HistoryReason
}

// lowCacheArchiveRequestMetaOf 把近期项快照映射为诊断包内的历史项元数据。
func lowCacheArchiveRequestMetaOf(item *lowCacheRecentItem) lowCacheArchiveRequestMeta {
	snapshot := snapshotLowCacheRecentItem(item)
	return lowCacheArchiveRequestMeta{
		RequestID:   snapshot.RequestID,
		Attempt:     snapshot.Attempt,
		Sequence:    snapshot.Sequence,
		SentAt:      snapshot.SentAt,
		Status:      snapshot.Status,
		ChannelID:   snapshot.ChannelID,
		UserID:      snapshot.UserID,
		TokenID:     snapshot.TokenID,
		ClientModel: snapshot.ClientModel,
		RouteModel:  snapshot.RouteModel,
		ActualModel: snapshot.ActualModel,
		Format:      snapshot.Format,
		Cache:       cacheMetaOf(snapshot),
		Client:      lowCacheArchiveSourceMetaFromSnapshot(snapshot.Client),
		Upstream:    lowCacheArchiveSourceMetaFromSnapshot(snapshot.Upstream),
	}
}

func lowCacheArchiveSourceMetaFromSnapshot(src lowCacheRecentSource) lowCacheArchiveSourceMeta {
	state := src.State
	if state == "" {
		state = LowCacheArchiveSourceStatePending
	}
	return lowCacheArchiveSourceMeta{
		State:         state,
		Reason:        src.Reason,
		OriginalBytes: src.OriginalBytes,
		GzipBytes:     src.GzipBytes,
	}
}

// enqueueLowCacheArchive 非阻塞提交；队列满时立即关闭 reader 并返回 false。
func enqueueLowCacheArchive(job *lowCacheArchiveJob) bool {
	if job == nil {
		return false
	}
	if lowCacheArchiveQueue == nil {
		closeLowCacheArchiveJob(job)
		return false
	}
	select {
	case <-lowCacheArchiveStop:
		closeLowCacheArchiveJob(job)
		return false
	default:
	}
	lowCacheArchivePending.Store(job.ref, struct{}{})
	select {
	case lowCacheArchiveQueue <- job:
		return true
	default:
		lowCacheArchivePending.Delete(job.ref)
		closeLowCacheArchiveJob(job)
		return false
	}
}

// lowCacheArchiveCurrentUsage 只统计合法 ref 下的实际落盘字节；回收凭据、
// 临时目录和其它归档不属于正式样本配额。
func lowCacheArchiveCurrentUsage() int64 {
	return scanLowCacheArchivePackages().totalBytes
}

// scanLowCacheArchivePackages 一次扫描合法 ref，分别返回全部实际占用目录和
// 可回收容量候选。元数据或正文损坏的目录仍计入占用并保留到期清理机会；
// 已写入回收凭据的残留继续作为容量候选，等待完成删除。
func scanLowCacheArchivePackages() lowCacheArchiveInventory {
	inventory := lowCacheArchiveInventory{
		all:                make(map[string][]lowCacheArchiveCleanupPackage),
		capacityCandidates: make(map[string][]lowCacheArchiveCleanupPackage),
	}
	root := lowCacheArchiveRootDir()
	dateEntries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			common.SysError(common.LogText("failed to read low cache archive root: %v", err))
		}
		return inventory
	}

	retention := operation_setting.GetLowCacheArchiveSnapshot().LowCacheArchiveRetentionSeconds()
	for _, dateEntry := range dateEntries {
		if !dateEntry.IsDir() {
			continue
		}
		dateName := dateEntry.Name()
		date, err := time.Parse("2006-01-02", dateName)
		if err != nil || date.Format("2006-01-02") != dateName {
			continue
		}
		dateDir := filepath.Join(root, dateName)
		sampleEntries, err := os.ReadDir(dateDir)
		if err != nil {
			continue
		}
		for _, sampleEntry := range sampleEntries {
			if !sampleEntry.IsDir() {
				continue
			}
			ref := dateName + "/" + sampleEntry.Name()
			if !lowCacheArchiveRefPattern.MatchString(ref) {
				continue
			}
			sampleDir, ok := lowCacheArchiveFinalDir(ref)
			if !ok {
				continue
			}
			sampleInfo, err := sampleEntry.Info()
			if err != nil {
				continue
			}
			size, sizeErr := lowCacheArchivePathSize(sampleDir)
			if sizeErr != nil {
				common.SysError(common.LogText("failed to measure low cache archive %s: %v", ref, sizeErr))
			}
			item := lowCacheArchiveCleanupPackage{
				ref:       ref,
				path:      sampleDir,
				size:      size,
				expiresAt: sampleInfo.ModTime().Unix() + retention,
				savedAt:   sampleInfo.ModTime(),
			}
			if marker, markerOK := readLowCacheArchiveEvictedMarker(ref); markerOK {
				item.evictionPending = true
				if marker.ExpiresAt > 0 {
					item.expiresAt = marker.ExpiresAt
				}
			}
			metaPath := filepath.Join(sampleDir, lowCacheArchiveMetaFileName)
			metaBytes, err := os.ReadFile(metaPath)
			if err == nil {
				var meta lowCacheArchiveMeta
				if common.Unmarshal(metaBytes, &meta) == nil {
					item.createdAt = meta.CreatedAt
					if meta.ExpiresAt > 0 {
						item.expiresAt = meta.ExpiresAt
					}
					if meta.OriginalBodyBytes > 0 {
						bodyInfo, bodyErr := os.Stat(filepath.Join(sampleDir, lowCacheArchiveBodyFileName))
						if bodyErr == nil && bodyInfo.Mode().IsRegular() && meta.GzipBodyBytes > 0 && bodyInfo.Size() == meta.GzipBodyBytes {
							if metaInfo, metaErr := os.Stat(metaPath); metaErr == nil {
								item.savedAt = metaInfo.ModTime()
							}
							item.readable = true
						}
					}
				}
			}
			inventory.all[dateName] = append(inventory.all[dateName], item)
			inventory.totalBytes += size
			if item.readable || item.evictionPending {
				inventory.capacityCandidates[dateName] = append(inventory.capacityCandidates[dateName], item)
			}
		}
	}
	for date := range inventory.capacityCandidates {
		items := inventory.capacityCandidates[date]
		sort.Slice(items, func(i, j int) bool {
			if items[i].createdAt != items[j].createdAt {
				return items[i].createdAt < items[j].createdAt
			}
			if !items[i].savedAt.Equal(items[j].savedAt) {
				return items[i].savedAt.Before(items[j].savedAt)
			}
			return items[i].ref < items[j].ref
		})
	}
	return inventory
}

func lowCacheArchivePathSize(path string) (int64, error) {
	var total int64
	err := filepath.WalkDir(path, func(_ string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// removeLowCacheArchiveTempDirs 清理上次进程遗留的半成品，不触碰最终目录。
func removeLowCacheArchiveTempDirs() {
	_ = os.RemoveAll(lowCacheArchiveTempRoot())
}

// cleanupLowCacheArchives 重读最新上限与实际占用，再清理过期样本和超额样本。
func cleanupLowCacheArchives() {
	lowCacheArchiveCapacityMu.Lock()
	defer lowCacheArchiveCapacityMu.Unlock()

	// 配置和时间必须在拿到容量锁后读取，避免等待 writer 期间使用过期快照。
	limit := operation_setting.GetLowCacheArchiveSnapshot().LowCacheArchiveMaxStorageBytes()
	cleanupLowCacheArchivesLocked(time.Now(), limit)
}

func cleanupLowCacheArchivesAt(now time.Time, limit int64) {
	lowCacheArchiveCapacityMu.Lock()
	defer lowCacheArchiveCapacityMu.Unlock()
	cleanupLowCacheArchivesLocked(now, limit)
}

func cleanupLowCacheArchivesLocked(now time.Time, limit int64) {
	removeLowCacheArchiveTempDirs()
	cleanupLowCacheArchiveEvictedMarkers(now)

	inventory := scanLowCacheArchivePackages()
	currentDate := now.UTC().Format("2006-01-02")
	nowUnix := now.Unix()
	removed := make(map[string]bool)
	attempted := make(map[string]bool)

	// 正常路径只使用这一份扫描结果；删除量按实际释放字节递减。
	for _, items := range inventory.all {
		for _, item := range items {
			if item.expiresAt <= 0 || nowUnix < item.expiresAt {
				continue
			}
			attempted[item.ref] = true
			removal := removeLowCacheArchivePackage(item, false)
			inventory.totalBytes = max(inventory.totalBytes-removal.freed, 0)
			if removal.fullyRemoved {
				removed[item.ref] = true
			}
			if removal.needsCorrection {
				inventory = scanLowCacheArchivePackages()
				lowCacheArchiveUsedBytes.Store(inventory.totalBytes)
				return
			}
		}
	}
	lowCacheArchiveUsedBytes.Store(inventory.totalBytes)

	dates := make([]string, 0, len(inventory.all))
	for date := range inventory.all {
		dates = append(dates, date)
	}
	sort.Strings(dates)

	// 已有回收凭据但尚未删完的残留优先续收，即使当前占用已低于上限。
	for _, date := range dates {
		if date >= currentDate {
			continue
		}
		hasPending := false
		for _, item := range inventory.capacityCandidates[date] {
			if item.evictionPending && !removed[item.ref] && !attempted[item.ref] {
				hasPending = true
				break
			}
		}
		if !hasPending {
			continue
		}
		pending := make([]lowCacheArchiveCleanupPackage, 0)
		for _, item := range inventory.capacityCandidates[date] {
			if !removed[item.ref] && !attempted[item.ref] {
				pending = append(pending, item)
			}
		}
		failed := false
		for _, item := range pending {
			attempted[item.ref] = true
			removal := removeLowCacheArchivePackage(item, true)
			inventory.totalBytes = max(inventory.totalBytes-removal.freed, 0)
			if removal.fullyRemoved {
				removed[item.ref] = true
			} else {
				failed = true
			}
			if removal.needsCorrection {
				inventory = scanLowCacheArchivePackages()
				lowCacheArchiveUsedBytes.Store(inventory.totalBytes)
				return
			}
		}
		lowCacheArchiveUsedBytes.Store(inventory.totalBytes)
		if failed {
			return
		}
		for _, item := range inventory.all[date] {
			if !removed[item.ref] {
				return
			}
		}
	}

	currentPending := make([]lowCacheArchiveCleanupPackage, 0)
	for _, item := range inventory.capacityCandidates[currentDate] {
		if item.evictionPending && !removed[item.ref] && !attempted[item.ref] {
			currentPending = append(currentPending, item)
		}
	}
	for start := 0; start < len(currentPending); start += lowCacheArchiveCurrentDayBatch {
		end := min(start+lowCacheArchiveCurrentDayBatch, len(currentPending))
		failed := false
		for _, item := range currentPending[start:end] {
			attempted[item.ref] = true
			removal := removeLowCacheArchivePackage(item, true)
			inventory.totalBytes = max(inventory.totalBytes-removal.freed, 0)
			if removal.fullyRemoved {
				removed[item.ref] = true
			} else {
				failed = true
			}
			if removal.needsCorrection {
				inventory = scanLowCacheArchivePackages()
				lowCacheArchiveUsedBytes.Store(inventory.totalBytes)
				return
			}
		}
		lowCacheArchiveUsedBytes.Store(inventory.totalBytes)
		if failed {
			return
		}
	}

	if inventory.totalBytes <= limit {
		return
	}

	// 旧日整日是不可拆的回收单位。最早旧日只要仍有残留，本轮立即结束，
	// 不继续删除更新日期或当天样本。
	for _, date := range dates {
		if date >= currentDate || inventory.totalBytes <= limit {
			break
		}
		candidates := make([]lowCacheArchiveCleanupPackage, 0)
		for _, item := range inventory.capacityCandidates[date] {
			if !removed[item.ref] && !attempted[item.ref] {
				candidates = append(candidates, item)
			}
		}
		for _, item := range candidates {
			attempted[item.ref] = true
			removal := removeLowCacheArchivePackage(item, true)
			inventory.totalBytes = max(inventory.totalBytes-removal.freed, 0)
			if removal.fullyRemoved {
				removed[item.ref] = true
			}
			if removal.needsCorrection {
				inventory = scanLowCacheArchivePackages()
				lowCacheArchiveUsedBytes.Store(inventory.totalBytes)
				return
			}
		}
		_ = os.Remove(filepath.Join(lowCacheArchiveRootDir(), date))
		lowCacheArchiveUsedBytes.Store(inventory.totalBytes)
		for _, item := range inventory.all[date] {
			if removed[item.ref] {
				continue
			}
			return
		}
	}

	// 仅剩当天时按真实保存时间分批回收；每批必须完整处理后才重新判断。
	currentItems := make([]lowCacheArchiveCleanupPackage, 0)
	for _, item := range inventory.capacityCandidates[currentDate] {
		if !removed[item.ref] && !attempted[item.ref] {
			currentItems = append(currentItems, item)
		}
	}
	for start := 0; start < len(currentItems) && inventory.totalBytes > limit; start += lowCacheArchiveCurrentDayBatch {
		end := min(start+lowCacheArchiveCurrentDayBatch, len(currentItems))
		failed := false
		for _, item := range currentItems[start:end] {
			attempted[item.ref] = true
			removal := removeLowCacheArchivePackage(item, true)
			inventory.totalBytes = max(inventory.totalBytes-removal.freed, 0)
			if removal.fullyRemoved {
				removed[item.ref] = true
			} else {
				failed = true
			}
			if removal.needsCorrection {
				inventory = scanLowCacheArchivePackages()
				lowCacheArchiveUsedBytes.Store(inventory.totalBytes)
				return
			}
		}
		lowCacheArchiveUsedBytes.Store(inventory.totalBytes)
		if failed {
			return
		}
	}
}

// removeLowCacheArchivePackage 仅在回收凭据已落盘后执行容量删除；返回实际
// 释放字节和是否完整移除，异常测量则要求调用方重新校正占用。
func removeLowCacheArchivePackage(item lowCacheArchiveCleanupPackage, markEvicted bool) lowCacheArchiveRemoval {
	if markEvicted && !item.evictionPending {
		if !item.readable {
			return lowCacheArchiveRemoval{}
		}
		if err := writeLowCacheArchiveEvictedMarker(item.ref, item.expiresAt); err != nil {
			common.SysError(common.LogText("failed to record low cache archive eviction for %s: %v", item.ref, err))
			return lowCacheArchiveRemoval{}
		}
	}

	removeErr := os.RemoveAll(item.path)
	remaining, sizeErr := lowCacheArchivePathSize(item.path)
	needsCorrection := false
	if errors.Is(sizeErr, os.ErrNotExist) {
		remaining = 0
		sizeErr = nil
	}
	if sizeErr != nil {
		common.SysError(common.LogText("failed to measure remaining low cache archive %s: %v", item.ref, sizeErr))
		remaining = item.size
		needsCorrection = true
	}
	_, statErr := os.Stat(item.path)
	fullyRemoved := errors.Is(statErr, os.ErrNotExist)
	if statErr != nil && !fullyRemoved {
		needsCorrection = true
	}
	if removeErr != nil {
		common.SysError(common.LogText("failed to reclaim low cache archive %s: %v", item.ref, removeErr))
	}
	return lowCacheArchiveRemoval{
		freed:           max(item.size-remaining, 0),
		fullyRemoved:    fullyRemoved,
		needsCorrection: needsCorrection,
	}
}

func lowCacheArchiveEvictedMarkerPath(ref string) (string, bool) {
	if !lowCacheArchiveRefPattern.MatchString(ref) {
		return "", false
	}
	parts := strings.SplitN(ref, "/", 2)
	if len(parts) != 2 {
		return "", false
	}
	return filepath.Join(
		lowCacheArchiveRootDir(),
		lowCacheArchiveEvictedDirName,
		parts[0],
		parts[1]+lowCacheArchiveEvictedFileExt,
	), true
}

func writeLowCacheArchiveEvictedMarker(ref string, expiresAt int64) error {
	path, ok := lowCacheArchiveEvictedMarkerPath(ref)
	if !ok {
		return errors.New("invalid low cache archive ref")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := common.Marshal(lowCacheArchiveEvictedMarker{
		Ref:       ref,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func readLowCacheArchiveEvictedMarker(ref string) (lowCacheArchiveEvictedMarker, bool) {
	path, ok := lowCacheArchiveEvictedMarkerPath(ref)
	if !ok {
		return lowCacheArchiveEvictedMarker{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return lowCacheArchiveEvictedMarker{}, false
	}
	var marker lowCacheArchiveEvictedMarker
	if common.Unmarshal(data, &marker) != nil {
		return lowCacheArchiveEvictedMarker{}, false
	}
	return marker, marker.Ref == ref
}

func hasLowCacheArchiveEvictedMarker(ref string) bool {
	_, ok := readLowCacheArchiveEvictedMarker(ref)
	return ok
}

// cleanupLowCacheArchiveEvictedMarkers 让回收凭据跟随对应样本的原 ExpiresAt
// 过期；样本仍有残留时保留凭据以便继续回收，损坏或旧格式凭据按文件修改时间
// 叠加配置保留期处理。
func cleanupLowCacheArchiveEvictedMarkers(now time.Time) {
	root := filepath.Join(lowCacheArchiveRootDir(), lowCacheArchiveEvictedDirName)
	dateEntries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			common.SysError(common.LogText("failed to read low cache eviction directory: %v", err))
		}
		return
	}
	retention := operation_setting.GetLowCacheArchiveSnapshot().LowCacheArchiveRetentionSeconds()
	for _, dateEntry := range dateEntries {
		if !dateEntry.IsDir() {
			continue
		}
		dateName := dateEntry.Name()
		date, err := time.Parse("2006-01-02", dateName)
		if err != nil || date.Format("2006-01-02") != dateName {
			continue
		}
		dateDir := filepath.Join(root, dateName)
		markerEntries, err := os.ReadDir(dateDir)
		if err != nil {
			continue
		}
		for _, markerEntry := range markerEntries {
			if markerEntry.IsDir() || !strings.HasSuffix(markerEntry.Name(), lowCacheArchiveEvictedFileExt) {
				continue
			}
			sampleID := strings.TrimSuffix(markerEntry.Name(), lowCacheArchiveEvictedFileExt)
			ref := dateName + "/" + sampleID
			if !lowCacheArchiveRefPattern.MatchString(ref) {
				continue
			}
			markerPath := filepath.Join(dateDir, markerEntry.Name())
			expiresAt := int64(0)
			if data, readErr := os.ReadFile(markerPath); readErr == nil {
				var marker lowCacheArchiveEvictedMarker
				if common.Unmarshal(data, &marker) == nil && marker.Ref == ref {
					expiresAt = marker.ExpiresAt
				}
			}
			if expiresAt <= 0 {
				if info, statErr := markerEntry.Info(); statErr == nil {
					expiresAt = info.ModTime().Unix() + retention
				}
			}
			if expiresAt > 0 && now.Unix() >= expiresAt {
				sampleDir, ok := lowCacheArchiveFinalDir(ref)
				if !ok {
					continue
				}
				if _, statErr := os.Stat(sampleDir); statErr == nil || !errors.Is(statErr, os.ErrNotExist) {
					// 样本仍未完全删除时保留凭据，供后续继续回收。
					continue
				}
				if removeErr := os.Remove(markerPath); removeErr != nil {
					common.SysError(common.LogText("failed to remove expired low cache eviction marker %s: %v", ref, removeErr))
				}
			}
		}
		_ = os.Remove(dateDir)
	}
}

// ResolveLowCacheArchiveState 解析当前状态。过期优先于文件存在，且绝不返回写入中的半成品。
func ResolveLowCacheArchiveState(info LowCacheArchiveInfo, now int64) LowCacheArchiveState {
	if info.State == LowCacheArchiveStateNotSaved {
		return LowCacheArchiveStateNotSaved
	}
	if info.Ref == "" {
		return LowCacheArchiveStateWriteFailed
	}
	if info.ExpiresAt > 0 && now >= info.ExpiresAt {
		return LowCacheArchiveStateExpired
	}
	if _, pending := lowCacheArchivePending.Load(info.Ref); pending {
		return LowCacheArchiveStatePending
	}
	if hasLowCacheArchiveSample(info.Ref, info.OriginalBodyBytes) {
		return LowCacheArchiveStateSaved
	}
	if hasLowCacheArchiveEvictedMarker(info.Ref) {
		dir, ok := lowCacheArchiveFinalDir(info.Ref)
		if !ok {
			return LowCacheArchiveStateWriteFailed
		}
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			return LowCacheArchiveStateEvicted
		}
	}
	return LowCacheArchiveStateWriteFailed
}

func hasLowCacheArchiveSample(ref string, expectedBytes int64) bool {
	dir, ok := lowCacheArchiveFinalDir(ref)
	if !ok {
		return false
	}
	metaBytes, err := os.ReadFile(filepath.Join(dir, lowCacheArchiveMetaFileName))
	if err != nil {
		return false
	}
	var meta lowCacheArchiveMeta
	if err := common.Unmarshal(metaBytes, &meta); err != nil {
		return false
	}
	if expectedBytes > 0 && meta.OriginalBodyBytes != expectedBytes {
		return false
	}
	if meta.OriginalBodyBytes <= 0 {
		return false
	}
	bodyInfo, err := os.Stat(filepath.Join(dir, lowCacheArchiveBodyFileName))
	if err != nil || !bodyInfo.Mode().IsRegular() {
		return false
	}
	return true
}

// ReadLowCacheArchiveBody 完整解压一份已保存样本。任何不完整都整份失败，不返回截断正文。
func ReadLowCacheArchiveBody(info LowCacheArchiveInfo) ([]byte, error) {
	if info.Ref == "" {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	dir, ok := lowCacheArchiveFinalDir(info.Ref)
	if !ok {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	metaBytes, err := os.ReadFile(filepath.Join(dir, lowCacheArchiveMetaFileName))
	if err != nil {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	var meta lowCacheArchiveMeta
	if err := common.Unmarshal(metaBytes, &meta); err != nil {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	if meta.OriginalBodyBytes <= 0 {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	if info.OriginalBodyBytes > 0 && meta.OriginalBodyBytes != info.OriginalBodyBytes {
		return nil, common.NewMessage("Request body sample metadata does not match")
	}
	return readLowCacheArchiveFile(dir, filepath.Join(dir, lowCacheArchiveBodyFileName), meta.OriginalBodyBytes, meta.GzipBodyBytes)
}

// readLowCacheArchiveFile 按记录的原始长度有界解压并核对完整性。
func readLowCacheArchiveFile(dir string, path string, originalBytes, gzipBytes int64) ([]byte, error) {
	filePath := path
	if filePath == "" {
		filePath = filepath.Join(dir, lowCacheArchiveBodyFileName)
	}
	stat, err := os.Stat(filePath)
	if err != nil || !stat.Mode().IsRegular() {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	if gzipBytes > 0 && stat.Size() != gzipBytes {
		return nil, common.NewMessage("Request body sample is corrupted")
	}
	file, err := os.Open(filePath)
	if err != nil {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		return nil, common.NewMessage("Request body sample is corrupted")
	}
	defer gzReader.Close()

	// 以原始长度加一作为有界读取上限，读完核对实际长度
	limit := originalBytes + 1
	if limit <= 0 {
		return nil, common.NewMessage("Request body sample is corrupted")
	}
	body, err := io.ReadAll(io.LimitReader(gzReader, limit))
	if err != nil {
		return nil, common.NewMessage("Request body sample is corrupted")
	}
	if int64(len(body)) != originalBytes {
		return nil, common.NewMessage("Request body sample is incomplete")
	}
	return body, nil
}

// ErrLowCacheArchiveItemNotFound 表示合法格式的项不属于该父诊断包。
var ErrLowCacheArchiveItemNotFound = errors.New("low cache archive item not found")

// LowCacheArchiveSourceView 是某个正文来源的可读状态；不包含磁盘路径。
type LowCacheArchiveSourceView struct {
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
	OriginalBytes int64  `json:"original_bytes"`
	GzipBytes     int64  `json:"gzip_bytes,omitempty"`
}

// LowCacheArchiveItemView 是诊断包内一个请求项的可展示元数据。
type LowCacheArchiveItemView struct {
	ItemID           string                    `json:"item_id"`
	RequestID        string                    `json:"request_id,omitempty"`
	Attempt          int                       `json:"attempt"`
	Sequence         uint64                    `json:"sequence,omitempty"`
	SentAt           int64                     `json:"sent_at,omitempty"`
	Status           string                    `json:"status,omitempty"`
	ChannelID        int                       `json:"channel_id,omitempty"`
	UserID           int                       `json:"user_id,omitempty"`
	TokenID          int                       `json:"token_id,omitempty"`
	ClientModel      string                    `json:"client_model,omitempty"`
	RouteModel       string                    `json:"route_model,omitempty"`
	ActualModel      string                    `json:"actual_model,omitempty"`
	Format           string                    `json:"format,omitempty"`
	Classification   string                    `json:"classification,omitempty"`
	CacheReadTokens  *int64                    `json:"cache_read_tokens"`
	InputTokensTotal *int64                    `json:"input_tokens_total"`
	HitRatePercent   *float64                  `json:"hit_rate_percent"`
	Client           LowCacheArchiveSourceView `json:"client"`
	Upstream         LowCacheArchiveSourceView `json:"upstream"`
}

// LowCacheArchiveSelection 是扩展读取接口的结果，正文只在所选来源可读时返回。
type LowCacheArchiveSelection struct {
	ArchiveVersion   int
	HistoryState     string
	HistoryRequested *int
	HistoryReason    string
	Items            []LowCacheArchiveItemView
	HistoryAvailable int
	SelectedItemID   string
	SelectedSource   string
	BodyState        string
	BodyReason       string
	Body             []byte
}

// ReadLowCacheArchiveSelection 读取父归档包中选中的项与正文来源。v1 包只提供
// 本次客户端正文；历史与上游来源明确标记为未记录。
func ReadLowCacheArchiveSelection(info LowCacheArchiveInfo, itemID, source string) (*LowCacheArchiveSelection, error) {
	if info.Ref == "" {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	dir, ok := lowCacheArchiveFinalDir(info.Ref)
	if !ok {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	metaBytes, err := os.ReadFile(filepath.Join(dir, lowCacheArchiveMetaFileName))
	if err != nil {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	var meta lowCacheArchiveMeta
	if err := common.Unmarshal(metaBytes, &meta); err != nil {
		return nil, common.NewMessage("Request body sample is unavailable")
	}
	if info.OriginalBodyBytes > 0 && meta.OriginalBodyBytes != info.OriginalBodyBytes {
		return nil, common.NewMessage("Request body sample metadata does not match")
	}

	selection := &LowCacheArchiveSelection{
		ArchiveVersion: meta.Version,
		SelectedItemID: itemID,
		SelectedSource: source,
	}

	if meta.Version < lowCacheArchiveMetaVersionV2 {
		selection.HistoryState = LowCacheHistoryStateNotRecorded
		selection.Items = []LowCacheArchiveItemView{{
			ItemID:    lowCacheArchiveCurrentItemID,
			RequestID: meta.RequestID,
			Status:    lowCacheRecentStatusCompleted,
			Client: LowCacheArchiveSourceView{
				State:         LowCacheArchiveSourceStateSaved,
				OriginalBytes: meta.OriginalBodyBytes,
				GzipBytes:     meta.GzipBodyBytes,
			},
			Upstream: LowCacheArchiveSourceView{State: LowCacheArchiveSourceStateNotRecorded},
		}}
		if itemID != lowCacheArchiveCurrentItemID {
			return nil, ErrLowCacheArchiveItemNotFound
		}
		if source != LowCacheArchiveSourceClient {
			selection.BodyState = LowCacheArchiveSourceStateNotRecorded
			selection.BodyReason = LowCacheHistoryStateNotRecorded
			return selection, nil
		}
		selection.BodyState = LowCacheArchiveSourceStateSaved
		body, readErr := readLowCacheArchiveFile(dir, "", meta.OriginalBodyBytes, meta.GzipBodyBytes)
		if readErr != nil {
			selection.BodyState = LowCacheArchiveSourceStateWriteFailed
			selection.BodyReason = "archive_unavailable"
			return selection, nil
		}
		selection.Body = body
		return selection, nil
	}

	selection.HistoryState = meta.HistoryState
	selection.HistoryRequested = meta.HistoryRequested
	selection.HistoryReason = meta.HistoryReason
	selection.Items = lowCacheArchiveItemViews(meta)
	selection.HistoryAvailable = lowCacheArchiveHistoryAvailable(selection.Items)
	if selection.HistoryState == "" {
		selection.HistoryState = LowCacheHistoryStateNotRecorded
	}

	index := -1
	for i := range selection.Items {
		if selection.Items[i].ItemID == itemID {
			index = i
			break
		}
	}
	if index < 0 {
		return nil, ErrLowCacheArchiveItemNotFound
	}
	item := &selection.Items[index]
	var selectedSource LowCacheArchiveSourceView
	if source == LowCacheArchiveSourceUpstream {
		selectedSource = item.Upstream
	} else {
		selectedSource = item.Client
	}
	selection.BodyState = selectedSource.State
	selection.BodyReason = selectedSource.Reason
	if selectedSource.State != LowCacheArchiveSourceStateSaved {
		return selection, nil
	}

	path := ""
	switch {
	case itemID == lowCacheArchiveCurrentItemID && source == LowCacheArchiveSourceUpstream:
		path = filepath.Join(dir, lowCacheArchiveUpstreamFileName)
	case itemID != lowCacheArchiveCurrentItemID && source == LowCacheArchiveSourceUpstream:
		path = filepath.Join(dir, itemID, "upstream.json.gz")
	case itemID != lowCacheArchiveCurrentItemID:
		path = filepath.Join(dir, itemID, "request.json.gz")
	default:
		path = filepath.Join(dir, lowCacheArchiveBodyFileName)
	}
	body, readErr := readLowCacheArchiveFile(dir, path, selectedSource.OriginalBytes, selectedSource.GzipBytes)
	if readErr != nil {
		selection.BodyState = LowCacheArchiveSourceStateWriteFailed
		selection.BodyReason = "archive_unavailable"
		return selection, nil
	}
	selection.Body = body
	return selection, nil
}

func lowCacheArchiveItemViews(meta lowCacheArchiveMeta) []LowCacheArchiveItemView {
	views := make([]LowCacheArchiveItemView, 0, len(meta.History)+1)
	if meta.Current != nil {
		views = append(views, lowCacheArchiveCurrentView(*meta.Current))
	} else {
		views = append(views, lowCacheArchiveCurrentView(lowCacheArchiveRequestMeta{
			RequestID: meta.RequestID,
			Status:    lowCacheRecentStatusCompleted,
			Client:    lowCacheArchiveSourceMeta{State: LowCacheArchiveSourceStateSaved, OriginalBytes: meta.OriginalBodyBytes, GzipBytes: meta.GzipBodyBytes},
			Upstream:  lowCacheArchiveSourceMeta{State: LowCacheArchiveSourceStateNotCaptured},
			Cache: &lowCacheArchiveCacheMeta{
				Source:         meta.Source,
				CacheRead:      meta.CacheReadTokens,
				InputTotal:     meta.InputTokensTotal,
				HitRate:        meta.HitRatePercent,
				Classification: LowCacheClassificationUnknown,
			},
		}))
	}
	for index, item := range meta.History {
		view := lowCacheArchiveItemViewOf(item)
		view.ItemID = fmt.Sprintf("previous-%d", index+1)
		views = append(views, view)
	}
	return views
}

func lowCacheArchiveCurrentView(item lowCacheArchiveRequestMeta) LowCacheArchiveItemView {
	view := lowCacheArchiveItemViewOf(item)
	view.ItemID = lowCacheArchiveCurrentItemID
	return view
}

func lowCacheArchiveItemViewOf(item lowCacheArchiveRequestMeta) LowCacheArchiveItemView {
	view := LowCacheArchiveItemView{
		RequestID:   item.RequestID,
		Attempt:     item.Attempt,
		Sequence:    item.Sequence,
		SentAt:      item.SentAt,
		Status:      item.Status,
		ChannelID:   item.ChannelID,
		UserID:      item.UserID,
		TokenID:     item.TokenID,
		ClientModel: item.ClientModel,
		RouteModel:  item.RouteModel,
		ActualModel: item.ActualModel,
		Format:      item.Format,
		Client: LowCacheArchiveSourceView{
			State:         item.Client.State,
			Reason:        item.Client.Reason,
			OriginalBytes: item.Client.OriginalBytes,
			GzipBytes:     item.Client.GzipBytes,
		},
		Upstream: LowCacheArchiveSourceView{
			State:         item.Upstream.State,
			Reason:        item.Upstream.Reason,
			OriginalBytes: item.Upstream.OriginalBytes,
			GzipBytes:     item.Upstream.GzipBytes,
		},
	}
	if item.Cache != nil {
		view.Classification = item.Cache.Classification
		view.CacheReadTokens = &item.Cache.CacheRead
		view.InputTokensTotal = &item.Cache.InputTotal
		view.HitRatePercent = &item.Cache.HitRate
	}
	return view
}

// lowCacheArchiveHistoryAvailable 统计至少有一种完整正文的历史项。
func lowCacheArchiveHistoryAvailable(items []LowCacheArchiveItemView) int {
	available := 0
	for _, item := range items {
		if item.ItemID == lowCacheArchiveCurrentItemID {
			continue
		}
		if item.Client.State == LowCacheArchiveSourceStateSaved || item.Upstream.State == LowCacheArchiveSourceStateSaved {
			available++
		}
	}
	return available
}

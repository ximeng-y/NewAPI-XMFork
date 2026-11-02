package service

import (
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// 低缓存留样的近期请求缓冲：在最终发送边界保存本次客户端与上游正文的临时磁盘
// 快照，并维护同渠道、同实际模型、同最终协议的有界请求索引。它只服务于诊断包
// 与可视化，不参与转发、计费或路由。进程重启时整个缓冲被清空。

const (
	lowCacheRecentDirName       = "low-cache-recent"
	lowCacheRecentTempDirName   = ".tmp"
	lowCacheRecentClientFile    = "client.json.gz"
	lowCacheRecentUpstreamFile  = "upstream.json.gz"
	lowCacheRecentBudgetCap     = int64(128 << 20)
	lowCacheRecentMaxListed     = 2048
	lowCacheRecentMaxQueuedJobs = 8
	lowCacheRecentCleanupPeriod = time.Hour
	lowCacheRecentShutdownGrace = 3 * time.Second
	lowCacheRecentWaitPerItem   = 5 * time.Second
	lowCacheRecentMetaReserve   = int64(4096)
)

// 来源状态。空字符串表示尚未开始写入；saved 表示磁盘快照完整可读。
const (
	lowCacheRecentSourceSaved        = "saved"
	lowCacheRecentSourceNotCaptured  = "not_captured"
	lowCacheRecentSourceWriteFailed  = "write_failed"
	lowCacheRecentSourceCapacityFull = "capacity_full"
	lowCacheRecentSourceQueueFull    = "queue_full"
)

// 来源缺失原因。
const (
	lowCacheRecentReasonReaderFailed   = "reader_failed"
	lowCacheRecentReasonNoReplaySource = "no_replay_source"
	lowCacheRecentReasonWriteFailed    = "write_failed"
	lowCacheRecentReasonCapacityFull   = "capacity_full"
	lowCacheRecentReasonQueueFull      = "queue_full"
	lowCacheRecentReasonIncomplete     = "incomplete_body"
	lowCacheRecentReasonShutdown       = "shutdown"
)

// 历史不完整原因，由归档写入时归并。
const (
	lowCacheHistoryReasonCandidateShortage  = "candidate_shortage"
	lowCacheHistoryReasonIdentityUnknown    = "identity_unknown"
	lowCacheHistoryReasonCaptureUnavailable = "capture_unavailable"
	lowCacheHistoryReasonSourceUnavailable  = "source_unavailable"
)

// 请求尝试完成状态。
const (
	lowCacheRecentStatusSending   = "in_progress"
	lowCacheRecentStatusCompleted = "completed"
	lowCacheRecentStatusFailed    = "failed"
)

// lowCacheRecentMetrics 是可展示的原生缓存指标；未知时 Known 为 false。
type lowCacheRecentMetrics struct {
	Known          bool
	Source         string
	CacheRead      int64
	InputTotal     int64
	HitRate        float64
	Classification string
}

// lowCacheRecentSource 是一个请求某一种正文来源的快照状态。
type lowCacheRecentSource struct {
	State         string
	Reason        string
	OriginalBytes int64
	GzipBytes     int64
}

// lowCacheRecentItem 是一个已发送尝试的正文快照与小型元数据。除 done 与
// settled 外，字段都在 lowCacheRecentMu 保护下读写。
type lowCacheRecentItem struct {
	id          string
	dir         string
	requestID   string
	attempt     int
	seq         uint64
	sentAt      int64
	expiresAt   int64
	groupKey    string
	channelID   int
	userID      int
	tokenID     int
	clientModel string
	routeModel  string
	actualModel string
	format      types.RelayFormat
	status      string
	metrics     lowCacheRecentMetrics
	client      lowCacheRecentSource
	upstream    lowCacheRecentSource

	// accounted 是该项当前计入预算的字节（在途预留或落盘大小）。
	accounted int64
	pins      int
	listed    bool
	deleted   bool
	settled   bool
	done      chan struct{}
}

// lowCacheAttempt 是一个业务请求当前的尝试上下文。重试会替换 current 与
// candidates；归档入队后由归档 job 接管引用。
type lowCacheAttempt struct {
	mu             sync.Mutex
	requestID      string
	attemptIndex   int
	status         string
	sent           bool
	current        *lowCacheRecentItem
	candidates     []*lowCacheRecentItem
	requestedN     int
	requestedKnown bool
	identityKnown  bool
	historyReason  string
}

type lowCacheRecentJob struct {
	item          *lowCacheRecentItem
	client        io.ReadCloser
	clientBytes   int64
	upstream      io.ReadCloser
	upstreamBytes int64
}

// lowCacheRecentArchiveCapture 是本次低命中请求冻结的历史候选。归档 job 接管
// 其中的引用，并在写入结束后释放。
type lowCacheRecentArchiveCapture struct {
	Current        *lowCacheRecentItem
	Candidates     []*lowCacheRecentItem
	Requested      int
	RequestedKnown bool
	IdentityKnown  bool
	HistoryReason  string
}

var (
	lowCacheRecentMu        sync.Mutex
	lowCacheRecentGroups    map[string][]*lowCacheRecentItem
	lowCacheRecentListed    int
	lowCacheRecentUsed      int64
	lowCacheRecentQueue     chan *lowCacheRecentJob
	lowCacheRecentStop      chan struct{}
	lowCacheRecentStopOnce  sync.Once
	lowCacheRecentStartOnce sync.Once
	lowCacheRecentWG        sync.WaitGroup
	lowCacheRecentSeq       atomic.Uint64
	lowCacheRecentAttempts  sync.Map // requestID -> *lowCacheAttempt
)

func lowCacheRecentRootDir() string {
	return filepath.Join(requestArchiveRootDir(), lowCacheRecentDirName)
}

func lowCacheRecentTempRoot() string {
	return filepath.Join(lowCacheRecentRootDir(), lowCacheRecentTempDirName)
}

func startLowCacheRecent() {
	lowCacheRecentStartOnce.Do(func() {
		lowCacheRecentQueue = make(chan *lowCacheRecentJob, lowCacheRecentMaxQueuedJobs)
		lowCacheRecentStop = make(chan struct{})
		lowCacheRecentGroups = make(map[string][]*lowCacheRecentItem)
		// 重启清空本进程专属近期缓冲；已冻结诊断包不受影响
		_ = os.RemoveAll(lowCacheRecentRootDir())
		lowCacheRecentWG.Add(2)
		go func() {
			defer lowCacheRecentWG.Done()
			lowCacheRecentWriterLoop()
		}()
		go func() {
			defer lowCacheRecentWG.Done()
			lowCacheRecentCleanupLoop()
		}()
	})
}

func shutdownLowCacheRecent() {
	lowCacheRecentStopOnce.Do(func() {
		if lowCacheRecentStop == nil {
			return
		}
		close(lowCacheRecentStop)
		done := make(chan struct{})
		go func() {
			lowCacheRecentWG.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(lowCacheRecentShutdownGrace):
			// 超出停机预算后丢弃排队任务，只结算引用，不再等待压缩
		}
		lowCacheRecentDropQueued()
		// 整个近期缓冲是本进程专属的临时数据，停机时一并清空
		lowCacheRecentMu.Lock()
		lowCacheRecentGroups = nil
		lowCacheRecentListed = 0
		lowCacheRecentUsed = 0
		lowCacheRecentMu.Unlock()
		_ = os.RemoveAll(lowCacheRecentRootDir())
	})
}

func lowCacheRecentDropQueued() {
	if lowCacheRecentQueue == nil {
		return
	}
	for {
		select {
		case job := <-lowCacheRecentQueue:
			if job == nil {
				continue
			}
			lowCacheRecentDiscard(job, lowCacheRecentSourceWriteFailed, lowCacheRecentReasonShutdown)
		default:
			return
		}
	}
}

func lowCacheRecentWriterLoop() {
	for {
		select {
		case <-lowCacheRecentStop:
			return
		case job := <-lowCacheRecentQueue:
			if job == nil {
				continue
			}
			lowCacheRecentWriteJob(job)
		}
	}
}

func lowCacheRecentCleanupLoop() {
	cleanupLowCacheRecent()
	ticker := time.NewTicker(lowCacheRecentCleanupPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-lowCacheRecentStop:
			return
		case <-ticker.C:
			cleanupLowCacheRecent()
		}
	}
}

// lowCacheRecentWriteJob 把一份请求的两个来源写成独立 gzip 快照，全部成功后再
// rename 发布。来源失败只影响该来源，绝不写出截断正文。
func lowCacheRecentWriteJob(job *lowCacheRecentJob) {
	item := job.item
	tempDir := filepath.Join(lowCacheRecentTempRoot(), strings.ReplaceAll(item.id, "/", "_"))
	budget := item.accounted

	cState, cReason, cGzip := item.client.State, item.client.Reason, int64(0)
	uState, uReason, uGzip := item.upstream.State, item.upstream.Reason, int64(0)
	if cState == "" {
		cState, cReason, cGzip = lowCacheRecentWriteSource(job.client, job.clientBytes, filepath.Join(tempDir, lowCacheRecentClientFile), &budget)
	}
	if job.client != nil {
		_ = job.client.Close()
	}
	if uState == "" {
		uState, uReason, uGzip = lowCacheRecentWriteSource(job.upstream, job.upstreamBytes, filepath.Join(tempDir, lowCacheRecentUpstreamFile), &budget)
	}
	if job.upstream != nil {
		_ = job.upstream.Close()
	}

	if cState != lowCacheRecentSourceSaved && uState != lowCacheRecentSourceSaved {
		_ = os.RemoveAll(tempDir)
		lowCacheRecentFinish(item, cState, cReason, cGzip, uState, uReason, uGzip)
		return
	}
	if err := os.MkdirAll(filepath.Dir(item.dir), 0o700); err != nil {
		_ = os.RemoveAll(tempDir)
		lowCacheRecentFinish(item, lowCacheRecentSourceWriteFailed, lowCacheRecentReasonWriteFailed, 0,
			lowCacheRecentSourceWriteFailed, lowCacheRecentReasonWriteFailed, 0)
		return
	}
	if err := os.Rename(tempDir, item.dir); err != nil {
		_ = os.RemoveAll(tempDir)
		lowCacheRecentFinish(item, lowCacheRecentSourceWriteFailed, lowCacheRecentReasonWriteFailed, 0,
			lowCacheRecentSourceWriteFailed, lowCacheRecentReasonWriteFailed, 0)
		return
	}
	lowCacheRecentFinish(item, cState, cReason, cGzip, uState, uReason, uGzip)
}

func lowCacheRecentWriteSource(reader io.ReadCloser, expected int64, path string, budget *int64) (string, string, int64) {
	if reader == nil {
		return lowCacheRecentSourceNotCaptured, lowCacheRecentReasonNoReplaySource, 0
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return lowCacheRecentSourceWriteFailed, lowCacheRecentReasonWriteFailed, 0
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return lowCacheRecentSourceWriteFailed, lowCacheRecentReasonWriteFailed, 0
	}
	capped := &cappedWriter{w: file, remaining: *budget}
	gzWriter := gzip.NewWriter(capped)
	rawBytes, copyErr := io.Copy(gzWriter, reader)
	closeGzipErr := gzWriter.Close()
	closeFileErr := file.Close()
	written := capped.written
	*budget -= written
	switch {
	case errors.Is(copyErr, errLowCacheArchiveCapacity):
		_ = os.Remove(path)
		return lowCacheRecentSourceCapacityFull, lowCacheRecentReasonCapacityFull, 0
	case copyErr != nil:
		_ = os.Remove(path)
		return lowCacheRecentSourceWriteFailed, lowCacheRecentReasonWriteFailed, 0
	case closeGzipErr != nil || closeFileErr != nil:
		_ = os.Remove(path)
		return lowCacheRecentSourceWriteFailed, lowCacheRecentReasonWriteFailed, 0
	case expected > 0 && rawBytes != expected:
		_ = os.Remove(path)
		return lowCacheRecentSourceWriteFailed, lowCacheRecentReasonIncomplete, 0
	}
	return lowCacheRecentSourceSaved, "", written
}

// lowCacheRecentFinish 结算一个近期项在内存中的最终状态并关闭 done。
func lowCacheRecentFinish(item *lowCacheRecentItem, cState, cReason string, cGzip int64, uState, uReason string, uGzip int64) {
	if item == nil {
		return
	}
	var dirs []string
	lowCacheRecentMu.Lock()
	if !item.settled {
		item.settled = true
		item.client.State = cState
		item.client.Reason = cReason
		item.client.GzipBytes = cGzip
		item.upstream.State = uState
		item.upstream.Reason = uReason
		item.upstream.GzipBytes = uGzip
		actual := cGzip + uGzip
		lowCacheRecentUsed += actual - item.accounted
		item.accounted = actual
		dirs = append(dirs, lowCacheRecentMaybeDeleteLocked(item)...)
	}
	lowCacheRecentMu.Unlock()
	select {
	case <-item.done:
	default:
		close(item.done)
	}
	removeLowCacheRecentDirs(dirs)
}

func lowCacheRecentMaybeDeleteLocked(item *lowCacheRecentItem) []string {
	if item == nil || item.deleted || item.listed || item.pins > 0 || !item.settled {
		return nil
	}
	item.deleted = true
	lowCacheRecentUsed -= item.accounted
	item.accounted = 0
	return []string{item.dir}
}

func removeLowCacheRecentDirs(dirs []string) {
	for _, dir := range dirs {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
	}
}

// cleanupLowCacheRecent 清理到期项，并按当前设置收缩每组与全局索引。
func cleanupLowCacheRecent() {
	settings := operation_setting.GetLowCacheArchiveSnapshot()
	n := settings.LowCacheArchiveHistoryCountClamped()
	now := time.Now().Unix()

	var dirs []string
	lowCacheRecentMu.Lock()
	for key, group := range lowCacheRecentGroups {
		kept := make([]*lowCacheRecentItem, 0, len(group))
		for _, item := range group {
			if item == nil {
				continue
			}
			expired := item.expiresAt > 0 && now >= item.expiresAt
			if expired || !settings.LowCacheArchiveEnabled || n <= 0 {
				item.listed = false
				lowCacheRecentListed--
				dirs = append(dirs, lowCacheRecentMaybeDeleteLocked(item)...)
				continue
			}
			kept = append(kept, item)
		}
		for len(kept) > n {
			found := -1
			for i, item := range kept {
				if item.pins == 0 {
					found = i
					break
				}
			}
			if found < 0 {
				break
			}
			item := kept[found]
			kept = append(kept[:found], kept[found+1:]...)
			item.listed = false
			lowCacheRecentListed--
			dirs = append(dirs, lowCacheRecentMaybeDeleteLocked(item)...)
		}
		if len(kept) == 0 {
			delete(lowCacheRecentGroups, key)
		} else {
			lowCacheRecentGroups[key] = kept
		}
	}
	for lowCacheRecentListed > lowCacheRecentMaxListed {
		if !lowCacheRecentEvictOldestLocked(now, &dirs) {
			break
		}
	}
	lowCacheRecentMu.Unlock()

	removeLowCacheRecentDirs(dirs)
	// 临时目录属于正在写入的 job，不能在这里整体删除；启动与停机时会清空
	// 整个近期缓冲，足以回收异常退出留下的残留。
}

// InitLowCacheRequestCapture 在取得 RelayInfo 后建立本业务请求的采集上下文，
// 并在模型可能被映射或转换前固定客户端模型。
func InitLowCacheRequestCapture(c *gin.Context, info *relaycommon.RelayInfo) {
	if info == nil || info.RequestId == "" || !info.LowCacheTextRequestInScope() {
		return
	}
	clientModel := relaycommon.LowCacheClientModelFromRequest(info.Request)
	if clientModel == "" && info.GetFinalRequestRelayFormat() == types.RelayFormatGemini &&
		c != nil && c.Request != nil && c.Request.URL != nil {
		clientModel = relaycommon.LowCacheGeminiModelFromPath(c.Request.URL.Path)
	}
	info.SetLowCacheClientModel(clientModel)
	lowCacheRecentAttempts.Store(info.RequestId, &lowCacheAttempt{
		requestID: info.RequestId,
		status:    lowCacheRecentStatusSending,
	})
}

// BeginLowCacheAttempt 在每次尝试开始时重置发送身份，并释放上一次尝试的引用。
func BeginLowCacheAttempt(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	info.ResetLowCacheOutboundIdentity()
	attempt := lowCacheAttemptOf(info.RequestId)
	if attempt == nil {
		return
	}
	var dirs []string
	attempt.mu.Lock()
	current := attempt.current
	candidates := attempt.candidates
	attempt.current = nil
	attempt.candidates = nil
	attempt.sent = false
	attempt.attemptIndex = info.RetryIndex
	attempt.status = lowCacheRecentStatusSending
	attempt.requestedN = 0
	attempt.requestedKnown = false
	attempt.identityKnown = false
	attempt.historyReason = ""
	attempt.mu.Unlock()

	lowCacheRecentMu.Lock()
	lowCacheRecentReleaseItemLocked(current, &dirs)
	for _, candidate := range candidates {
		lowCacheRecentReleaseItemLocked(candidate, &dirs)
	}
	lowCacheRecentMu.Unlock()
	removeLowCacheRecentDirs(dirs)
}

// MarkLowCacheAttemptFailed 只更新已发送尝试的失败状态。
func MarkLowCacheAttemptFailed(info *relaycommon.RelayInfo) {
	attempt := lowCacheAttemptOf(lowCacheAttemptRequestID(info))
	if attempt == nil {
		return
	}
	attempt.mu.Lock()
	attempt.status = lowCacheRecentStatusFailed
	item := attempt.current
	attempt.mu.Unlock()
	if item == nil {
		return
	}
	lowCacheRecentMu.Lock()
	if item.status == lowCacheRecentStatusSending {
		item.status = lowCacheRecentStatusFailed
	}
	lowCacheRecentMu.Unlock()
}

// MarkLowCacheAttemptSucceeded 标记本次业务请求的最终尝试成功。
func MarkLowCacheAttemptSucceeded(info *relaycommon.RelayInfo) {
	attempt := lowCacheAttemptOf(lowCacheAttemptRequestID(info))
	if attempt == nil {
		return
	}
	attempt.mu.Lock()
	attempt.status = lowCacheRecentStatusCompleted
	item := attempt.current
	attempt.mu.Unlock()
	if item == nil {
		return
	}
	lowCacheRecentMu.Lock()
	if item.status == lowCacheRecentStatusSending {
		item.status = lowCacheRecentStatusCompleted
	}
	lowCacheRecentMu.Unlock()
}

// FinishLowCacheRequestCapture 在请求结束时释放尚未转交归档的引用。
func FinishLowCacheRequestCapture(info *relaycommon.RelayInfo) {
	requestID := lowCacheAttemptRequestID(info)
	if requestID == "" {
		return
	}
	value, ok := lowCacheRecentAttempts.LoadAndDelete(requestID)
	if !ok {
		return
	}
	attempt, _ := value.(*lowCacheAttempt)
	if attempt == nil {
		return
	}
	var dirs []string
	attempt.mu.Lock()
	status := attempt.status
	current := attempt.current
	candidates := attempt.candidates
	attempt.current = nil
	attempt.candidates = nil
	attempt.mu.Unlock()

	lowCacheRecentMu.Lock()
	if current != nil && status == lowCacheRecentStatusFailed && current.status == lowCacheRecentStatusSending {
		current.status = lowCacheRecentStatusFailed
	}
	lowCacheRecentReleaseItemLocked(current, &dirs)
	for _, candidate := range candidates {
		lowCacheRecentReleaseItemLocked(candidate, &dirs)
	}
	lowCacheRecentMu.Unlock()
	removeLowCacheRecentDirs(dirs)
}

// UpdateLowCacheRecentMetrics 在 AttachLowCacheDiagnosis 入口更新本次请求的
// 原生缓存指标与完成状态；正常请求也会更新，但不写日志元数据。
func UpdateLowCacheRecentMetrics(info *relaycommon.RelayInfo, decision LowCacheArchiveDecision) {
	attempt := lowCacheAttemptOf(lowCacheAttemptRequestID(info))
	if attempt == nil {
		return
	}
	attempt.mu.Lock()
	item := attempt.current
	attempt.mu.Unlock()
	if item == nil {
		return
	}
	lowCacheRecentMu.Lock()
	if decision.Reliable {
		item.metrics = lowCacheRecentMetrics{
			Known:          true,
			Source:         decision.Source,
			CacheRead:      decision.CacheRead,
			InputTotal:     decision.InputTotal,
			HitRate:        decision.HitRate,
			Classification: decision.Classification,
		}
	}
	if LowCacheArchiveResponseComplete(info) {
		item.status = lowCacheRecentStatusCompleted
	}
	lowCacheRecentMu.Unlock()
}

// takeLowCacheRecentForArchive 把本次尝试的项与候选转交归档 job。转交后
// FinishLowCacheRequestCapture 不再释放这些引用。
func takeLowCacheRecentForArchive(requestID string) *lowCacheRecentArchiveCapture {
	attempt := lowCacheAttemptOf(requestID)
	if attempt == nil {
		return nil
	}
	attempt.mu.Lock()
	capture := &lowCacheRecentArchiveCapture{
		Current:        attempt.current,
		Candidates:     attempt.candidates,
		Requested:      attempt.requestedN,
		RequestedKnown: attempt.requestedKnown,
		IdentityKnown:  attempt.identityKnown,
		HistoryReason:  attempt.historyReason,
	}
	attempt.current = nil
	attempt.candidates = nil
	attempt.mu.Unlock()
	return capture
}

func releaseLowCacheRecentArchiveCapture(capture *lowCacheRecentArchiveCapture) {
	if capture == nil {
		return
	}
	var dirs []string
	lowCacheRecentMu.Lock()
	lowCacheRecentReleaseItemLocked(capture.Current, &dirs)
	for _, candidate := range capture.Candidates {
		lowCacheRecentReleaseItemLocked(candidate, &dirs)
	}
	lowCacheRecentMu.Unlock()
	removeLowCacheRecentDirs(dirs)
}

func lowCacheRecentReleaseItemLocked(item *lowCacheRecentItem, dirs *[]string) {
	if item == nil {
		return
	}
	if item.pins > 0 {
		item.pins--
	}
	*dirs = append(*dirs, lowCacheRecentMaybeDeleteLocked(item)...)
}

func lowCacheAttemptRequestID(info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	return info.RequestId
}

func lowCacheAttemptOf(requestID string) *lowCacheAttempt {
	if requestID == "" {
		return nil
	}
	if value, ok := lowCacheRecentAttempts.Load(requestID); ok {
		attempt, _ := value.(*lowCacheAttempt)
		return attempt
	}
	return nil
}

// RegisterLowCacheSend 在最终 HTTP 请求构造完成、发送之前登记本次尝试。
// finalURL 是最终发送地址；upstreamGetBody 必须是独立重放来源。
func RegisterLowCacheSend(c *gin.Context, info *relaycommon.RelayInfo, finalURL string, upstreamGetBody func() (io.ReadCloser, error), upstreamBytes int64) {
	if c == nil || info == nil || !info.LowCacheTextRequestInScope() {
		return
	}
	settings := operation_setting.GetLowCacheArchiveSnapshot()
	if !settings.LowCacheArchiveEnabled || !common.LogConsumeEnabled {
		return
	}
	// 近期 worker 未启动（例如 handler 测试直接构造路由）时没有写盘方与索引，
	// 登记只会产生无人消费的 reader，直接跳过。
	if lowCacheRecentQueue == nil {
		return
	}
	// Gemini 的实际模型只存在于最终发送 URL
	if info.GetFinalRequestRelayFormat() == types.RelayFormatGemini {
		if model := relaycommon.LowCacheGeminiModelFromPath(finalURL); model != "" {
			info.SetLowCacheOutboundIdentity(model)
		}
	}

	attempt := lowCacheAttemptOf(info.RequestId)
	if attempt == nil {
		return
	}
	attempt.mu.Lock()
	if attempt.sent {
		attempt.mu.Unlock()
		return
	}
	attempt.sent = true
	clientModel := info.LowCacheDiagnostic.ClientModel
	actualModel := info.LowCacheDiagnostic.ActualModel
	finalFormat := info.LowCacheOutboundFormat()
	identityKnown := info.LowCacheDiagnostic.ActualKnown && actualModel != "" && finalFormat != ""
	attempt.mu.Unlock()

	clientReader, clientBytes, clientState, clientReason := lowCacheRecentOpenClientSource(c)
	if clientBytes < 0 {
		clientBytes = 0
	}
	upstreamReader, upstreamState, upstreamReason := lowCacheRecentOpenUpstreamSource(upstreamGetBody)
	if upstreamBytes < 0 {
		upstreamBytes = 0
	}

	sentAt := time.Now()
	seq := lowCacheRecentSeq.Add(1)
	itemID := fmt.Sprintf("%s/%016x", sentAt.UTC().Format("20060102"), seq)
	itemDir := filepath.Join(lowCacheRecentRootDir(), filepath.FromSlash(itemID))
	expiresAt := sentAt.Unix() + settings.LowCacheArchiveRetentionSeconds()

	item := &lowCacheRecentItem{
		id:          itemID,
		dir:         itemDir,
		requestID:   info.RequestId,
		attempt:     info.RetryIndex,
		seq:         seq,
		sentAt:      sentAt.Unix(),
		expiresAt:   expiresAt,
		channelID:   info.GetChannelID(),
		userID:      info.UserId,
		tokenID:     info.TokenId,
		clientModel: clientModel,
		routeModel:  info.GetUpstreamModelName(),
		actualModel: actualModel,
		format:      finalFormat,
		status:      lowCacheRecentStatusSending,
		client:      lowCacheRecentSource{State: clientState, Reason: clientReason, OriginalBytes: clientBytes},
		upstream:    lowCacheRecentSource{State: upstreamState, Reason: upstreamReason, OriginalBytes: upstreamBytes},
		pins:        1,
		done:        make(chan struct{}),
	}
	if identityKnown {
		item.groupKey = fmt.Sprintf("%d\x00%s\x00%s", item.channelID, actualModel, string(finalFormat))
	}

	requestedN := settings.LowCacheArchiveHistoryCountClamped()
	historyReason := ""
	var candidates []*lowCacheRecentItem
	started := false
	var dirs []string

	lowCacheRecentMu.Lock()
	if requestedN > 0 && identityKnown {
		candidates = lowCacheRecentSelectCandidatesLocked(item.groupKey, info.RequestId, requestedN, sentAt.Unix(), &dirs)
		for _, candidate := range candidates {
			candidate.pins++
		}
		if len(candidates) < requestedN {
			historyReason = lowCacheHistoryReasonCandidateShortage
		}
	}
	reserve := clientBytes + upstreamBytes + lowCacheRecentMetaReserve
	limit := min(lowCacheRecentBudgetCap, settings.LowCacheArchiveMaxStorageBytes())
	// 预算不足时先释放最早的未固定项；仍不足则本次正文明确标记容量满
	for reserve > limit-lowCacheRecentUsed {
		if !lowCacheRecentEvictOldestLocked(sentAt.Unix(), &dirs) {
			break
		}
	}
	if reserve <= limit-lowCacheRecentUsed {
		lowCacheRecentUsed += reserve
		item.accounted = reserve
		started = true
	}
	if requestedN > 0 && identityKnown {
		lowCacheRecentInsertLocked(item, requestedN, sentAt.Unix(), &dirs)
	}
	lowCacheRecentMu.Unlock()
	removeLowCacheRecentDirs(dirs)

	attempt.mu.Lock()
	attempt.current = item
	attempt.candidates = candidates
	attempt.requestedN = requestedN
	attempt.requestedKnown = true
	attempt.identityKnown = identityKnown
	attempt.historyReason = historyReason
	attempt.mu.Unlock()

	if !started {
		// 未计入预算时也要关闭已打开的来源 reader，避免磁盘正文句柄长期占用
		lowCacheRecentDiscard(&lowCacheRecentJob{
			item:     item,
			client:   clientReader,
			upstream: upstreamReader,
		}, lowCacheRecentSourceCapacityFull, lowCacheRecentReasonCapacityFull)
		return
	}

	job := &lowCacheRecentJob{
		item:          item,
		client:        clientReader,
		clientBytes:   clientBytes,
		upstream:      upstreamReader,
		upstreamBytes: upstreamBytes,
	}
	if lowCacheRecentQueue == nil {
		lowCacheRecentDiscard(job, lowCacheRecentSourceNotCaptured, lowCacheRecentReasonShutdown)
		return
	}
	select {
	case <-lowCacheRecentStop:
		lowCacheRecentDiscard(job, lowCacheRecentSourceWriteFailed, lowCacheRecentReasonShutdown)
		return
	default:
	}
	select {
	case lowCacheRecentQueue <- job:
	default:
		lowCacheRecentDiscard(job, lowCacheRecentSourceQueueFull, lowCacheRecentReasonQueueFull)
	}
}

// lowCacheRecentDiscard 丢弃一个未写盘的 job：关闭 reader 并结算明确的状态。
func lowCacheRecentDiscard(job *lowCacheRecentJob, state, reason string) {
	item := job.item
	closeLowCacheRecentReaders(job)
	cState, cReason := item.client.State, item.client.Reason
	if cState == "" {
		cState, cReason = state, reason
	}
	uState, uReason := item.upstream.State, item.upstream.Reason
	if uState == "" {
		uState, uReason = state, reason
	}
	lowCacheRecentFinish(item, cState, cReason, 0, uState, uReason, 0)
}

func closeLowCacheRecentReaders(job *lowCacheRecentJob) {
	if job.client != nil {
		_ = job.client.Close()
		job.client = nil
	}
	if job.upstream != nil {
		_ = job.upstream.Close()
		job.upstream = nil
	}
}

func lowCacheRecentOpenClientSource(c *gin.Context) (io.ReadCloser, int64, string, string) {
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return nil, 0, lowCacheRecentSourceNotCaptured, lowCacheRecentReasonReaderFailed
	}
	size := storage.Size()
	reader, err := storage.NewReader()
	if err != nil {
		return nil, size, lowCacheRecentSourceNotCaptured, lowCacheRecentReasonReaderFailed
	}
	return reader, size, "", ""
}

func lowCacheRecentOpenUpstreamSource(getBody func() (io.ReadCloser, error)) (io.ReadCloser, string, string) {
	if getBody == nil {
		return nil, lowCacheRecentSourceNotCaptured, lowCacheRecentReasonNoReplaySource
	}
	reader, err := getBody()
	if err != nil || reader == nil {
		return nil, lowCacheRecentSourceNotCaptured, lowCacheRecentReasonNoReplaySource
	}
	return reader, "", ""
}

// lowCacheRecentSelectCandidatesLocked 选择同组中发送序号更小的最近 N 个
// 不同业务请求；顺序为从近到远。已经到期的项不再入选，并顺手解除登记、
// 移出分组，不依靠小时级清理来定义可采集的历史范围；留在组内会让后续的
// 组内收缩与全局淘汰对其重复扣减登记数。
func lowCacheRecentSelectCandidatesLocked(groupKey, requestID string, n int, now int64, dirs *[]string) []*lowCacheRecentItem {
	if n <= 0 {
		return nil
	}
	group := lowCacheRecentGroups[groupKey]
	candidates := make([]*lowCacheRecentItem, 0, n)
	removed := false
	for i := len(group) - 1; i >= 0 && len(candidates) < n; i-- {
		item := group[i]
		if item == nil || item.requestID == requestID {
			continue
		}
		if item.expiresAt > 0 && now >= item.expiresAt {
			item.listed = false
			lowCacheRecentListed--
			group = append(group[:i], group[i+1:]...)
			removed = true
			*dirs = append(*dirs, lowCacheRecentMaybeDeleteLocked(item)...)
			continue
		}
		candidates = append(candidates, item)
	}
	if removed {
		if len(group) == 0 {
			delete(lowCacheRecentGroups, groupKey)
		} else {
			lowCacheRecentGroups[groupKey] = group
		}
	}
	return candidates
}

// lowCacheRecentInsertLocked 把本次项插入分组，并维持组内与全局索引上限。
func lowCacheRecentInsertLocked(item *lowCacheRecentItem, n int, now int64, dirs *[]string) {
	groupKey := item.groupKey
	group := lowCacheRecentGroups[groupKey]
	kept := make([]*lowCacheRecentItem, 0, len(group)+1)
	for _, existing := range group {
		if existing == nil {
			continue
		}
		if existing.requestID == item.requestID {
			existing.listed = false
			lowCacheRecentListed--
			*dirs = append(*dirs, lowCacheRecentMaybeDeleteLocked(existing)...)
			continue
		}
		kept = append(kept, existing)
	}
	// 先写回最新成员，让全局淘汰与组内收缩都基于同一份状态工作
	if len(kept) == 0 {
		delete(lowCacheRecentGroups, groupKey)
	} else {
		lowCacheRecentGroups[groupKey] = kept
	}

	for lowCacheRecentListed > lowCacheRecentMaxListed {
		if !lowCacheRecentEvictOldestLocked(now, dirs) {
			break
		}
	}

	// 全局淘汰可能已移除本组成员，按最新成员重建 kept，避免重复扣减
	kept = append(kept[:0], lowCacheRecentGroups[groupKey]...)
	item.listed = true
	lowCacheRecentListed++
	kept = append(kept, item)

	for len(kept) > n {
		found := -1
		for i, existing := range kept {
			if existing.pins == 0 {
				found = i
				break
			}
		}
		if found < 0 {
			break
		}
		existing := kept[found]
		kept = append(kept[:found], kept[found+1:]...)
		existing.listed = false
		lowCacheRecentListed--
		*dirs = append(*dirs, lowCacheRecentMaybeDeleteLocked(existing)...)
	}
	if len(kept) == 0 {
		delete(lowCacheRecentGroups, groupKey)
	} else {
		lowCacheRecentGroups[groupKey] = kept
	}
}

// lowCacheRecentEvictOldestLocked 释放全局发送序号最小的未固定项。
func lowCacheRecentEvictOldestLocked(now int64, dirs *[]string) bool {
	var oldest *lowCacheRecentItem
	var oldestKey string
	for key, group := range lowCacheRecentGroups {
		for _, item := range group {
			if item == nil || item.pins > 0 {
				continue
			}
			if oldest == nil || item.seq < oldest.seq {
				oldest = item
				oldestKey = key
			}
		}
	}
	if oldest == nil {
		return false
	}
	group := lowCacheRecentGroups[oldestKey]
	for i, item := range group {
		if item == oldest {
			group = append(group[:i], group[i+1:]...)
			break
		}
	}
	if len(group) == 0 {
		delete(lowCacheRecentGroups, oldestKey)
	} else {
		lowCacheRecentGroups[oldestKey] = group
	}
	oldest.listed = false
	lowCacheRecentListed--
	*dirs = append(*dirs, lowCacheRecentMaybeDeleteLocked(oldest)...)
	return true
}

// waitLowCacheRecentItem 有界等待一个近期项写盘完成。返回是否已完成。
func waitLowCacheRecentItem(item *lowCacheRecentItem, timeout time.Duration) bool {
	if item == nil {
		return false
	}
	if timeout <= 0 {
		timeout = lowCacheRecentWaitPerItem
	}
	select {
	case <-item.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// lowCacheRecentSnapshot 是近期项元数据的锁内副本。
type lowCacheRecentSnapshot struct {
	RequestID    string
	Attempt      int
	Sequence     uint64
	SentAt       int64
	ChannelID    int
	UserID       int
	TokenID      int
	ClientModel  string
	RouteModel   string
	ActualModel  string
	Format       string
	Status       string
	Metrics      lowCacheRecentMetrics
	Client       lowCacheRecentSource
	Upstream     lowCacheRecentSource
	ClientPath   string
	UpstreamPath string
}

func snapshotLowCacheRecentItem(item *lowCacheRecentItem) lowCacheRecentSnapshot {
	if item == nil {
		return lowCacheRecentSnapshot{}
	}
	lowCacheRecentMu.Lock()
	defer lowCacheRecentMu.Unlock()
	snapshot := lowCacheRecentSnapshot{
		RequestID:   item.requestID,
		Attempt:     item.attempt,
		Sequence:    item.seq,
		SentAt:      item.sentAt,
		ChannelID:   item.channelID,
		UserID:      item.userID,
		TokenID:     item.tokenID,
		ClientModel: item.clientModel,
		RouteModel:  item.routeModel,
		ActualModel: item.actualModel,
		Format:      string(item.format),
		Status:      item.status,
		Metrics:     item.metrics,
		Client:      item.client,
		Upstream:    item.upstream,
	}
	if item.client.State == lowCacheRecentSourceSaved {
		snapshot.ClientPath = filepath.Join(item.dir, lowCacheRecentClientFile)
	}
	if item.upstream.State == lowCacheRecentSourceSaved {
		snapshot.UpstreamPath = filepath.Join(item.dir, lowCacheRecentUpstreamFile)
	}
	return snapshot
}

// lowCacheRecentCopyFile 把一份近期 gzip 快照原样复制到诊断包，空间不足时
// 整份跳过，不写出半截正文。
func lowCacheRecentCopyFile(srcPath, dstPath string, remaining *int64) (int64, error) {
	stat, err := os.Stat(srcPath)
	if err != nil || !stat.Mode().IsRegular() {
		return 0, os.ErrNotExist
	}
	if stat.Size() > *remaining {
		return 0, errLowCacheArchiveCapacity
	}
	src, err := os.Open(srcPath)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	capped := &cappedWriter{w: dst, remaining: *remaining}
	written, copyErr := io.Copy(capped, src)
	closeErr := dst.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return 0, closeErr
	}
	if written != stat.Size() {
		_ = os.Remove(dstPath)
		return 0, errLowCacheArchiveCapacity
	}
	*remaining -= written
	return written, nil
}

package operation_setting

import (
	"math"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const LogMaxRangeDaysOptionKey = "log_setting.max_range_days"

const (
	LowCacheArchiveEnabledOptionKey         = "log_setting.low_cache_archive_enabled"
	LowCacheArchiveThresholdOptionKey       = "log_setting.low_cache_archive_threshold_percent"
	LowCacheArchiveMinInputTokensOptionKey  = "log_setting.low_cache_archive_min_input_tokens"
	LowCacheArchiveRetentionDaysOptionKey   = "log_setting.low_cache_archive_retention_days"
	LowCacheArchiveMaxStorageMiBOptionKey   = "log_setting.low_cache_archive_max_storage_mib"
	LowCacheArchiveHistoryCountOptionKey    = "log_setting.low_cache_archive_history_count"
	lowCacheArchiveMaxRetentionDays         = 36500
	lowCacheArchiveMaxSafelyRepresentableMi = 1 << 42
	lowCacheArchiveMaxHistoryCount          = 20
)

// LogSetting limits how far regular users can reach into usage logs and holds
// the low cache-hit-rate request body sampling options.
type LogSetting struct {
	// UserExportEnabled lets regular users export their own usage logs.
	// Administrators can always export.
	UserExportEnabled bool `json:"user_export_enabled"`
	// MaxRangeDays is the longest time range a user can search in their logs
	// and dashboard, and the longest range any export can cover.
	MaxRangeDays int `json:"max_range_days"`

	// LowCacheArchiveEnabled turns request body sampling on. It is independent
	// of the failed-request archive switch.
	LowCacheArchiveEnabled bool `json:"low_cache_archive_enabled"`
	// LowCacheArchiveThresholdPercent samples requests whose cache hit rate is
	// strictly below this value. 0 therefore matches nothing.
	LowCacheArchiveThresholdPercent float64 `json:"low_cache_archive_threshold_percent"`
	// LowCacheArchiveMinInputTokens is the smallest complete input that can be
	// sampled; a request at exactly this value qualifies.
	LowCacheArchiveMinInputTokens int `json:"low_cache_archive_min_input_tokens"`
	// LowCacheArchiveRetentionDays is how long a sample stays readable. It is
	// snapshotted per sample, so changing it never rewrites existing expiry.
	LowCacheArchiveRetentionDays int `json:"low_cache_archive_retention_days"`
	// LowCacheArchiveMaxStorageMiB caps the on-disk bytes used by samples.
	LowCacheArchiveMaxStorageMiB int `json:"low_cache_archive_max_storage_mib"`
	// LowCacheArchiveHistoryCount is how many earlier requests of the same
	// channel and final model are kept for comparison in a diagnosis package.
	// 0 keeps the current request bodies but records no history.
	LowCacheArchiveHistoryCount int `json:"low_cache_archive_history_count"`
}

var logSetting = LogSetting{
	UserExportEnabled: true,
	MaxRangeDays:      365,

	LowCacheArchiveEnabled:          true,
	LowCacheArchiveThresholdPercent: 50,
	LowCacheArchiveMinInputTokens:   4096,
	LowCacheArchiveRetentionDays:    7,
	LowCacheArchiveMaxStorageMiB:    1024,
	LowCacheArchiveHistoryCount:     5,
}

func init() {
	config.GlobalConfig.Register("log_setting", &logSetting)
}

func GetLogSetting() *LogSetting {
	return &logSetting
}

func (s *LogSetting) MaxRangeSeconds() int64 {
	return int64(max(s.MaxRangeDays, 1)) * 24 * 60 * 60
}

// LogSettingSnapshot is a copy of the low cache archive settings taken under the
// option read lock. Async workers must use it instead of GetLogSetting(), whose
// returned pointer is mutated in place when an option changes.
type LogSettingSnapshot struct {
	LowCacheArchiveEnabled          bool
	LowCacheArchiveThresholdPercent float64
	LowCacheArchiveMinInputTokens   int
	LowCacheArchiveRetentionDays    int
	LowCacheArchiveMaxStorageMiB    int
	LowCacheArchiveHistoryCount     int
}

// GetLowCacheArchiveSnapshot copies the low cache archive settings under the
// option map read lock so a concurrent settings update cannot tear the read.
func GetLowCacheArchiveSnapshot() LogSettingSnapshot {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return LogSettingSnapshot{
		LowCacheArchiveEnabled:          logSetting.LowCacheArchiveEnabled,
		LowCacheArchiveThresholdPercent: logSetting.LowCacheArchiveThresholdPercent,
		LowCacheArchiveMinInputTokens:   logSetting.LowCacheArchiveMinInputTokens,
		LowCacheArchiveRetentionDays:    logSetting.LowCacheArchiveRetentionDays,
		LowCacheArchiveMaxStorageMiB:    logSetting.LowCacheArchiveMaxStorageMiB,
		LowCacheArchiveHistoryCount:     logSetting.LowCacheArchiveHistoryCount,
	}
}

// LowCacheArchiveHistoryCountClamped returns the history count clamped to the
// supported range, so a stored value from an older or patched configuration
// cannot exceed the archive read limit.
func (s LogSettingSnapshot) LowCacheArchiveHistoryCountClamped() int {
	return min(max(s.LowCacheArchiveHistoryCount, 0), lowCacheArchiveMaxHistoryCount)
}

// LowCacheArchiveMaxStorageBytes returns the capacity in bytes.
func (s LogSettingSnapshot) LowCacheArchiveMaxStorageBytes() int64 {
	return int64(max(s.LowCacheArchiveMaxStorageMiB, 1)) * 1024 * 1024
}

// LowCacheArchiveRetentionSeconds returns the retention in seconds, clamped so
// the multiplication cannot overflow.
func (s LogSettingSnapshot) LowCacheArchiveRetentionSeconds() int64 {
	days := min(max(s.LowCacheArchiveRetentionDays, 1), lowCacheArchiveMaxRetentionDays)
	return int64(days) * 24 * 60 * 60
}

func ValidateLogMaxRangeDays(value string) error {
	days, err := strconv.Atoi(value)
	if err != nil || days < 1 {
		return common.NewMessage("The longest log time range must be at least 1 day")
	}
	return nil
}

// IsLowCacheArchiveOption reports whether the key belongs to the low cache
// archive settings block.
func IsLowCacheArchiveOption(key string) bool {
	switch key {
	case LowCacheArchiveEnabledOptionKey,
		LowCacheArchiveThresholdOptionKey,
		LowCacheArchiveMinInputTokensOptionKey,
		LowCacheArchiveRetentionDaysOptionKey,
		LowCacheArchiveMaxStorageMiBOptionKey,
		LowCacheArchiveHistoryCountOptionKey:
		return true
	}
	return false
}

// ValidateLowCacheArchiveOption validates one low cache archive option value.
func ValidateLowCacheArchiveOption(key string, value string) error {
	switch key {
	case LowCacheArchiveEnabledOptionKey:
		if value != "true" && value != "false" {
			return common.NewMessage("Low cache archive switch must be true or false")
		}
		return nil
	case LowCacheArchiveThresholdOptionKey:
		percent, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(percent) || math.IsInf(percent, 0) || percent < 0 || percent > 100 {
			return common.NewMessage("Low cache hit-rate threshold must be a number between 0 and 100")
		}
		return nil
	case LowCacheArchiveMinInputTokensOptionKey:
		// 0 表示不限制大小；完整输入本身必须大于 0，因此 0 与 1 等价
		tokens, err := strconv.Atoi(value)
		if err != nil || tokens < 0 {
			return common.NewMessage("Minimum complete input must not be negative")
		}
		return nil
	case LowCacheArchiveRetentionDaysOptionKey:
		days, err := strconv.Atoi(value)
		if err != nil || days < 1 || days > lowCacheArchiveMaxRetentionDays {
			return common.NewMessage("Low cache archive retention must be between 1 and 36500 days")
		}
		return nil
	case LowCacheArchiveMaxStorageMiBOptionKey:
		mib, err := strconv.Atoi(value)
		if err != nil || mib < 1 || mib > lowCacheArchiveMaxSafelyRepresentableMi {
			return common.NewMessage("Low cache archive capacity must be at least 1 MiB and fit safely in bytes")
		}
		return nil
	case LowCacheArchiveHistoryCountOptionKey:
		count, err := strconv.Atoi(value)
		if err != nil || count < 0 || count > lowCacheArchiveMaxHistoryCount {
			return common.NewMessage("Low cache archive history count must be an integer between 0 and 20")
		}
		return nil
	}
	return nil
}

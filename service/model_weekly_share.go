package service

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
	"github.com/samber/hot"
)

const (
	WeeklyShareStateNormal  = "normal"
	WeeklyShareStateWarned  = "warned"
	WeeklyShareStateBlocked = "blocked"

	WeeklyShareOutcomeAllow = "allow"
	WeeklyShareOutcomeWarn  = "warn"
	WeeklyShareOutcomeBlock = "block"

	WeeklyShareCodeExceeded = "model_weekly_share_exceeded"
	WeeklyShareCodeWarning  = "model_weekly_share_warning"

	weeklyShareUsageCacheNamespace = "new-api:model_weekly_share:usage:v1"
	weeklyShareCapCacheNamespace   = "new-api:model_weekly_share:cap:v1"
	weeklyShareStateCacheNamespace = "new-api:model_weekly_share:state:v1"

	weeklyShareUsageTTL = 60 * time.Second
	weeklyShareCapTTL   = 60 * time.Second
)

// WeeklyShareDecision is the outcome of one weekly share check.
type WeeklyShareDecision struct {
	Outcome     string
	NextState   string
	ModelName   string
	Spent       int64
	Quota       int64
	CapPercent  int
	WarnPercent int
	Code        string
}

type weeklyShareUsageEntry struct {
	SpentByModel          map[string]int64 `json:"spent_by_model"`
	Quota                 int64            `json:"quota"`
	HasActiveSubscription bool             `json:"has_active_subscription"`
}

// modelWeeklyShareNow is replaceable in tests to simulate another week.
var modelWeeklyShareNow = time.Now

var (
	weeklyShareUsageCacheOnce   sync.Once
	weeklyShareUsageCache       *cachex.HybridCache[weeklyShareUsageEntry]
	weeklyShareCapCacheOnce     sync.Once
	weeklyShareCapCache         *cachex.HybridCache[int]
	weeklyShareStateCacheOnce   sync.Once
	weeklyShareStateCache       *cachex.HybridCache[string]
	weeklyShareStateMu          sync.Mutex
	weeklyShareStateUpdateLocks [64]sync.Mutex
)

func weeklyShareRedisEnabled() bool {
	return common.RedisEnabled && common.RDB != nil
}

func getWeeklyShareUsageCache() *cachex.HybridCache[weeklyShareUsageEntry] {
	weeklyShareUsageCacheOnce.Do(func() {
		weeklyShareUsageCache = cachex.NewHybridCache[weeklyShareUsageEntry](cachex.HybridCacheConfig[weeklyShareUsageEntry]{
			Namespace:    cachex.Namespace(weeklyShareUsageCacheNamespace),
			Redis:        common.RDB,
			RedisEnabled: weeklyShareRedisEnabled,
			RedisCodec:   cachex.JSONCodec[weeklyShareUsageEntry]{},
			Memory: func() *hot.HotCache[string, weeklyShareUsageEntry] {
				return hot.NewHotCache[string, weeklyShareUsageEntry](hot.LRU, 100_000).
					WithTTL(weeklyShareUsageTTL).
					WithJanitor().
					Build()
			},
		})
	})
	return weeklyShareUsageCache
}

func getWeeklyShareCapCache() *cachex.HybridCache[int] {
	weeklyShareCapCacheOnce.Do(func() {
		weeklyShareCapCache = cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{
			Namespace:    cachex.Namespace(weeklyShareCapCacheNamespace),
			Redis:        common.RDB,
			RedisEnabled: weeklyShareRedisEnabled,
			RedisCodec:   cachex.IntCodec{},
			Memory: func() *hot.HotCache[string, int] {
				return hot.NewHotCache[string, int](hot.LRU, 100_000).
					WithTTL(weeklyShareCapTTL).
					WithJanitor().
					Build()
			},
		})
	})
	return weeklyShareCapCache
}

func getWeeklyShareStateCache() *cachex.HybridCache[string] {
	weeklyShareStateCacheOnce.Do(func() {
		weeklyShareStateCache = cachex.NewHybridCache[string](cachex.HybridCacheConfig[string]{
			Namespace:    cachex.Namespace(weeklyShareStateCacheNamespace),
			Redis:        common.RDB,
			RedisEnabled: weeklyShareRedisEnabled,
			RedisCodec:   cachex.StringCodec{},
			Memory: func() *hot.HotCache[string, string] {
				return hot.NewHotCache[string, string](hot.LRU, 100_000).
					WithTTL(time.Hour).
					WithJanitor().
					Build()
			},
		})
	})
	return weeklyShareStateCache
}

// resetWeeklyShareUsageCacheForTest drops only the usage cache, keeping state.
func resetWeeklyShareUsageCacheForTest() {
	weeklyShareUsageCache = nil
	weeklyShareUsageCacheOnce = sync.Once{}
}

// ResetModelWeeklyShareCaches clears usage, cap and state caches. Used by
// tests and troubleshooting; not part of the request path.
func ResetModelWeeklyShareCaches() {
	weeklyShareUsageCache = nil
	weeklyShareUsageCacheOnce = sync.Once{}
	weeklyShareCapCache = nil
	weeklyShareCapCacheOnce = sync.Once{}
	weeklyShareStateCache = nil
	weeklyShareStateCacheOnce = sync.Once{}
}

// WeekStartUnix returns the Unix timestamp of Monday 00:00 in the local time
// zone of now.
func WeekStartUnix(now time.Time) int64 {
	local := now.Local()
	offsetDays := (int(local.Weekday()) + 6) % 7
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location()).
		AddDate(0, 0, -offsetDays).Unix()
}

func weeklyShareWeekEndUnix(weekStart int64) int64 {
	return time.Unix(weekStart, 0).In(time.Local).AddDate(0, 0, 7).Unix()
}

func getWeeklyShareSpent(userId int, resolvedModel string) (capPercent int, entry weeklyShareUsageEntry, ok bool) {
	if userId <= 0 || resolvedModel == "" || !setting.GetModelWeeklyShareEnabled() {
		return 0, entry, false
	}
	if !common.LogConsumeEnabled {
		return 0, entry, false
	}

	capPercent, err := getModelWeeklyShareCap(resolvedModel)
	if err != nil {
		common.SysError(common.LogText("model weekly share cap lookup failed: %s", err.Error()))
		return 0, entry, false
	}
	if capPercent <= 0 || capPercent >= 100 {
		return 0, entry, false
	}

	weekStart := WeekStartUnix(modelWeeklyShareNow())
	usageKey := fmt.Sprintf("usage:%d:%d", userId, weekStart)
	usageCache := getWeeklyShareUsageCache()
	if cached, found, err := usageCache.Get(usageKey); err == nil && found {
		entry = cached
	} else if err != nil {
		common.SysError(common.LogText("model weekly share usage cache get failed: %s", err.Error()))
		return 0, entry, false
	} else {
		spent, err := model.GetModelWeeklyShareSpentSince(userId, weekStart)
		if err != nil {
			common.SysError(common.LogText("model weekly share usage query failed: %s", err.Error()))
			return 0, entry, false
		}
		quota, hasActive, err := model.GetUserActiveSubscriptionTotalAmount(userId)
		if err != nil {
			common.SysError(common.LogText("model weekly share subscription query failed: %s", err.Error()))
			return 0, entry, false
		}
		entry = weeklyShareUsageEntry{SpentByModel: spent, Quota: quota, HasActiveSubscription: hasActive}
		if err := usageCache.SetWithTTL(usageKey, entry, weeklyShareUsageTTL); err != nil {
			common.SysError(common.LogText("model weekly share usage cache set failed: %s", err.Error()))
		}
	}
	if !entry.HasActiveSubscription || entry.Quota <= 0 {
		return capPercent, entry, false
	}
	return capPercent, entry, true
}

func getModelWeeklyShareCap(modelName string) (int, error) {
	cache := getWeeklyShareCapCache()
	if cached, found, err := cache.Get(modelName); err == nil && found {
		return cached, nil
	} else if err != nil {
		return 0, err
	}
	percent, _, err := model.GetModelWeeklySharePercent(modelName)
	if err != nil {
		return 0, err
	}
	if err := cache.SetWithTTL(modelName, percent, weeklyShareCapTTL); err != nil {
		common.SysError(common.LogText("model weekly share cap cache set failed: %s", err.Error()))
	}
	return percent, nil
}

func weeklyShareStateLock(key string) *sync.Mutex {
	h := uint32(0)
	for i := range len(key) {
		h = h*31 + uint32(key[i])
	}
	return &weeklyShareStateUpdateLocks[h%uint32(len(weeklyShareStateUpdateLocks))]
}

// DecideModelWeeklyShare evaluates whether the request for resolvedModel from
// userId is allowed under the weekly per-model share limit. It never blocks a
// request when the feature is disabled, unconfigured, logs are off, or a
// backend query fails.
func DecideModelWeeklyShare(c *gin.Context, userId int, resolvedModel string, mainLoop func() bool) WeeklyShareDecision {
	allowDecision := WeeklyShareDecision{Outcome: WeeklyShareOutcomeAllow, NextState: WeeklyShareStateNormal, ModelName: resolvedModel}
	capPercent, entry, ok := getWeeklyShareSpent(userId, resolvedModel)
	if !ok {
		return allowDecision
	}
	warnPercent := setting.GetModelWeeklyShareWarnPercent()
	weekStart := WeekStartUnix(modelWeeklyShareNow())
	spent := entry.SpentByModel[resolvedModel]

	stateKey := fmt.Sprintf("state:%d:%d:%s", userId, weekStart, resolvedModel)
	stateCache := getWeeklyShareStateCache()
	lock := weeklyShareStateLock(stateKey)
	lock.Lock()
	defer lock.Unlock()

	currentState := WeeklyShareStateNormal
	if cached, found, err := stateCache.Get(stateKey); err == nil && found && cached != "" {
		currentState = cached
	} else if err != nil {
		common.SysError(common.LogText("model weekly share state cache get failed: %s", err.Error()))
		return allowDecision
	}

	outcome, nextState := evaluateWeeklyShareState(currentState, spent, entry.Quota, capPercent, warnPercent, true)
	if outcome == WeeklyShareOutcomeWarn && (mainLoop == nil || !mainLoop()) {
		// Background requests do not consume the one-time reminder.
		outcome, nextState = WeeklyShareOutcomeAllow, WeeklyShareStateNormal
	}
	if nextState != currentState {
		ttl := weeklyShareWeekEndUnix(weekStart) - modelWeeklyShareNow().Unix()
		if ttl <= 0 {
			ttl = 1
		}
		if err := stateCache.SetWithTTL(stateKey, nextState, time.Duration(ttl)*time.Second); err != nil {
			common.SysError(common.LogText("model weekly share state cache set failed: %s", err.Error()))
		}
	}

	decision := WeeklyShareDecision{
		Outcome:     outcome,
		NextState:   nextState,
		ModelName:   resolvedModel,
		Spent:       spent,
		Quota:       entry.Quota,
		CapPercent:  capPercent,
		WarnPercent: warnPercent,
	}
	switch outcome {
	case WeeklyShareOutcomeBlock:
		decision.Code = WeeklyShareCodeExceeded
	case WeeklyShareOutcomeWarn:
		decision.Code = WeeklyShareCodeWarning
	}
	return decision
}

func evaluateWeeklyShareState(state string, spent, quota int64, capPercent, warnPercent int, mainLoop bool) (outcome, nextState string) {
	switch state {
	case WeeklyShareStateWarned, WeeklyShareStateBlocked:
	default:
		state = WeeklyShareStateNormal
	}
	if quota <= 0 || capPercent <= 0 || capPercent >= 100 {
		return WeeklyShareOutcomeAllow, state
	}
	if warnPercent <= 0 || warnPercent > 100 {
		warnPercent = 80
	}

	s := big.NewInt(spent)
	p := big.NewInt(int64(capPercent))
	q := big.NewInt(quota)
	w := big.NewInt(int64(warnPercent))

	// Hard block: S*100 > P*Q
	hardLHS := new(big.Int).Mul(s, big.NewInt(100))
	hardRHS := new(big.Int).Mul(p, q)
	overCap := hardLHS.Cmp(hardRHS) > 0

	// Reminder line: S*100*100 >= P*W*Q
	warnLHS := new(big.Int).Mul(hardLHS, big.NewInt(100))
	warnRHS := new(big.Int).Mul(new(big.Int).Mul(p, w), q)
	atWarnLine := warnLHS.Cmp(warnRHS) >= 0

	if overCap {
		return WeeklyShareOutcomeBlock, WeeklyShareStateBlocked
	}
	if atWarnLine {
		if state == WeeklyShareStateNormal {
			if mainLoop {
				return WeeklyShareOutcomeWarn, WeeklyShareStateWarned
			}
			return WeeklyShareOutcomeAllow, WeeklyShareStateNormal
		}
		if state == WeeklyShareStateBlocked {
			return WeeklyShareOutcomeBlock, WeeklyShareStateBlocked
		}
		return WeeklyShareOutcomeAllow, WeeklyShareStateWarned
	}
	// Below the reminder line.
	if state == WeeklyShareStateNormal {
		return WeeklyShareOutcomeAllow, WeeklyShareStateNormal
	}
	return WeeklyShareOutcomeAllow, WeeklyShareStateNormal
}

// ModelWeeklyShareMainLoopRequest reports whether the request carries a
// non-empty tools array, i.e. it is a main-loop coding-agent request. When the
// body cannot be read or judged, it is treated as a main-loop request.
func ModelWeeklyShareMainLoopRequest(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return true
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return true
	}
	if storage.Size() == 0 {
		return true
	}
	results, err := common.ReadBodyJSONFields(storage, "tools")
	if err != nil || len(results) == 0 {
		return true
	}
	tools := results[0]
	if !tools.Exists() {
		// A complete JSON body without a tools member is a background request.
		// Only an unreadable/missing body (or a malformed one) falls back to
		// main-loop behavior.
		if storageBytes, readErr := storage.Bytes(); readErr == nil && len(storageBytes) > 0 {
			trimmed := strings.TrimSpace(string(storageBytes))
			if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
				return false
			}
		}
		return true
	}
	if !tools.IsArray() {
		return false
	}
	return len(tools.Array()) > 0
}

// ModelWeeklyShareMessage renders the localized rejection message for a
// blocked or warning decision.
func ModelWeeklyShareMessage(c *gin.Context, d WeeklyShareDecision) string {
	share := "0.0"
	if d.Quota > 0 {
		share = strconv.FormatFloat(float64(d.Spent)*100/float64(d.Quota), 'f', 1, 64)
	}
	params := map[string]any{
		"Model": d.ModelName,
		"Spent": logger.FormatQuota(int(d.Spent)),
		"Share": share,
		"Cap":   d.CapPercent,
	}
	key := i18n.MsgModelWeeklyShareWarning
	if d.Outcome == WeeklyShareOutcomeBlock {
		key = i18n.MsgModelWeeklyShareExceeded
	}
	return i18n.T(c, key, params)
}

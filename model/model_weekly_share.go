package model

import (
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/samber/hot"
)

const (
	modelWeeklyShareCapCacheNamespace = "new-api:model_weekly_share:cap:v1"
	modelWeeklyShareCapTTL            = 60 * time.Second
)

var (
	modelWeeklyShareCapCacheMu sync.Mutex
	modelWeeklyShareCapCache   *cachex.HybridCache[int]
)

func getModelWeeklyShareCapCache() *cachex.HybridCache[int] {
	modelWeeklyShareCapCacheMu.Lock()
	defer modelWeeklyShareCapCacheMu.Unlock()
	if modelWeeklyShareCapCache == nil {
		modelWeeklyShareCapCache = cachex.NewHybridCache[int](cachex.HybridCacheConfig[int]{
			Namespace: cachex.Namespace(modelWeeklyShareCapCacheNamespace),
			Redis:     common.RDB,
			RedisEnabled: func() bool {
				return common.RedisEnabled && common.RDB != nil
			},
			RedisCodec: cachex.IntCodec{},
			Memory: func() *hot.HotCache[string, int] {
				return hot.NewHotCache[string, int](hot.LRU, 100_000).
					WithTTL(modelWeeklyShareCapTTL).
					WithJanitor().
					Build()
			},
		})
	}
	return modelWeeklyShareCapCache
}

// InvalidateModelWeeklyShareCapCache drops the cached per-model weekly share
// percents so a saved model configuration takes effect on the next request.
func InvalidateModelWeeklyShareCapCache() {
	modelWeeklyShareCapCacheMu.Lock()
	defer modelWeeklyShareCapCacheMu.Unlock()
	if modelWeeklyShareCapCache != nil {
		if err := modelWeeklyShareCapCache.Purge(); err != nil {
			common.SysError(common.LogText("model weekly share cap cache purge failed: %s", err.Error()))
		}
	}
}

// GetModelWeeklyShareSpentSince returns each model's consume-quota total for
// a user from since (inclusive) up to now.
func GetModelWeeklyShareSpentSince(userId int, since int64) (map[string]int64, error) {
	if LOG_DB == nil {
		return nil, errors.New("log database is not initialized")
	}
	rows := []struct {
		ModelName string `gorm:"column:model_name"`
		Quota     int64  `gorm:"column:quota"`
	}{}
	err := LOG_DB.Model(&Log{}).
		Select("model_name, COALESCE(SUM(quota), 0) AS quota").
		Where("user_id = ? AND type = ? AND created_at >= ?", userId, LogTypeConsume, since).
		Group("model_name").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	spent := make(map[string]int64, len(rows))
	for _, row := range rows {
		if row.ModelName == "" {
			continue
		}
		spent[row.ModelName] = row.Quota
	}
	return spent, nil
}

// GetUserActiveSubscriptionTotalAmount returns the total quota of a user's
// currently active subscriptions and whether any active subscription exists.
func GetUserActiveSubscriptionTotalAmount(userId int) (total int64, hasActive bool, err error) {
	row := struct {
		Count int64 `gorm:"column:count"`
		Total int64 `gorm:"column:total"`
	}{}
	err = DB.Model(&UserSubscription{}).
		Select("COUNT(*) AS count, COALESCE(SUM(amount_total), 0) AS total").
		Where("user_id = ? AND status = ? AND end_time > ?", userId, "active", common.GetTimestamp()).
		Scan(&row).Error
	if err != nil {
		return 0, false, err
	}
	return row.Total, row.Count > 0, nil
}

// GetModelWeeklyShareCap returns the cached weekly share percent for a model
// name. The cache is dropped by InvalidateModelWeeklyShareCapCache (called
// after model metadata changes), so saved values apply on the next request.
func GetModelWeeklyShareCap(modelName string) (int, error) {
	if modelName == "" {
		return 0, nil
	}
	cache := getModelWeeklyShareCapCache()
	if cached, found, err := cache.Get(modelName); err == nil && found {
		return cached, nil
	} else if err != nil {
		return 0, err
	}
	percent, _, err := resolveModelWeeklySharePercent(modelName)
	if err != nil {
		return 0, err
	}
	if err := cache.SetWithTTL(modelName, percent, modelWeeklyShareCapTTL); err != nil {
		common.SysError(common.LogText("model weekly share cap cache set failed: %s", err.Error()))
	}
	return percent, nil
}

func resolveModelWeeklySharePercent(modelName string) (percent int, found bool, err error) {
	var allMeta []Model
	if err := DB.Find(&allMeta).Error; err != nil {
		return 0, false, err
	}
	resolved := resolveModelMetadata(allMeta, []string{modelName})
	meta := resolved[modelName]
	if meta == nil {
		return 0, false, nil
	}
	return meta.WeeklySharePercent, true, nil
}

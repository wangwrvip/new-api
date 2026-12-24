package model

import (
	"github.com/QuantumNous/new-api/common"
)

// GetModelWeeklyShareSpentSince returns each model's consume-quota total for
// a user from since (inclusive) up to now.
func GetModelWeeklyShareSpentSince(userId int, since int64) (map[string]int64, error) {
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

// GetModelWeeklySharePercent resolves the weekly share percent configured for
// a model name using the same metadata matching rules as pricing and model
// metadata lookup (exact first, then prefix/contains/suffix rules).
func GetModelWeeklySharePercent(modelName string) (percent int, found bool, err error) {
	if modelName == "" {
		return 0, false, nil
	}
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

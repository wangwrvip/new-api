package service

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupWeeklyShareTest(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.UserSubscription{}, &model.Model{}, &model.User{}))

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldLogConsume := common.LogConsumeEnabled
	oldEnabled := setting.GetModelWeeklyShareEnabled()
	oldWarn := setting.GetModelWeeklyShareWarnPercent()
	oldRedis := common.RedisEnabled

	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.LogConsumeEnabled = true
	common.RedisEnabled = false
	require.NoError(t, setting.UpdateModelWeeklyShareWarnPercent("80"))
	ResetModelWeeklyShareCaches()

	t.Cleanup(func() {
		ResetModelWeeklyShareCaches()
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		common.LogConsumeEnabled = oldLogConsume
		common.RedisEnabled = oldRedis
		setting.SetModelWeeklyShareEnabled(oldEnabled)
		require.NoError(t, setting.UpdateModelWeeklyShareWarnPercent(strconv.Itoa(oldWarn)))
		require.NoError(t, sqlDB.Close())
	})
	return db
}

func TestGetModelWeeklyShareSpentSince(t *testing.T) {
	db := setupWeeklyShareTest(t)
	now := time.Now().Unix()
	rows := []model.Log{
		{UserId: 1, Type: model.LogTypeConsume, ModelName: "a", Quota: 100, CreatedAt: now},
		{UserId: 1, Type: model.LogTypeConsume, ModelName: "a", Quota: 25, CreatedAt: now},
		{UserId: 1, Type: model.LogTypeConsume, ModelName: "b", Quota: 50, CreatedAt: now},
		{UserId: 1, Type: model.LogTypeConsume, ModelName: "a", Quota: 400, CreatedAt: now - 8*86400},
		{UserId: 1, Type: model.LogTypeError, ModelName: "a", Quota: 900, CreatedAt: now},
		{UserId: 2, Type: model.LogTypeConsume, ModelName: "a", Quota: 900, CreatedAt: now},
	}
	require.NoError(t, db.Create(&rows).Error)
	got, err := model.GetModelWeeklyShareSpentSince(1, now-7*86400)
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"a": 125, "b": 50}, got)
}

func TestGetUserActiveSubscriptionTotalAmount(t *testing.T) {
	db := setupWeeklyShareTest(t)
	now := common.GetTimestamp()
	subs := []model.UserSubscription{
		{UserId: 1, AmountTotal: 700, Status: "active", EndTime: now + 3600},
		{UserId: 1, AmountTotal: 300, Status: "active", EndTime: now + 7200},
		{UserId: 1, AmountTotal: 999, Status: "active", EndTime: now - 1},
		{UserId: 2, AmountTotal: 500, Status: "active", EndTime: now + 3600},
	}
	require.NoError(t, db.Create(&subs).Error)
	total, has, err := model.GetUserActiveSubscriptionTotalAmount(1)
	require.NoError(t, err)
	assert.True(t, has)
	assert.Equal(t, int64(1000), total)
	total, has, err = model.GetUserActiveSubscriptionTotalAmount(3)
	require.NoError(t, err)
	assert.False(t, has)
	assert.Equal(t, int64(0), total)
}

func TestEvaluateWeeklyShareState(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name        string
		state       string
		spent       int64
		quota       int64
		capPercent  int
		warnPercent int
		mainLoop    bool
		wantOutcome string
		wantNext    string
	}{
		{"normal just below warn", WeeklyShareStateNormal, 47999, 100000, 60, 80, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
		{"normal at warn line", WeeklyShareStateNormal, 48000, 100000, 60, 80, true, WeeklyShareOutcomeWarn, WeeklyShareStateWarned},
		{"background request at warn line does not consume warning", WeeklyShareStateNormal, 48000, 100000, 60, 80, false, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
		{"normal at exact cap warns once", WeeklyShareStateNormal, 60000, 100000, 60, 80, true, WeeklyShareOutcomeWarn, WeeklyShareStateWarned},
		{"normal over cap blocks even background", WeeklyShareStateNormal, 60001, 100000, 60, 80, false, WeeklyShareOutcomeBlock, WeeklyShareStateBlocked},
		{"warned inside range allows", WeeklyShareStateWarned, 50000, 100000, 60, 80, true, WeeklyShareOutcomeAllow, WeeklyShareStateWarned},
		{"warned over cap blocks", WeeklyShareStateWarned, 60001, 100000, 60, 80, true, WeeklyShareOutcomeBlock, WeeklyShareStateBlocked},
		{"warned drops below warn resets", WeeklyShareStateWarned, 47999, 100000, 60, 80, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
		{"blocked stays blocked until below warn", WeeklyShareStateBlocked, 50000, 100000, 60, 80, true, WeeklyShareOutcomeBlock, WeeklyShareStateBlocked},
		{"blocked recovers below warn", WeeklyShareStateBlocked, 47999, 100000, 60, 80, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
		{"full cap never restricts", WeeklyShareStateNormal, 99999, 100000, 100, 80, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
		{"zero quota allows", WeeklyShareStateNormal, 99999, 0, 60, 80, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
		{"zero cap allows", WeeklyShareStateNormal, 99999, 100000, 0, 80, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			outcome, next := evaluateWeeklyShareState(tc.state, tc.spent, tc.quota, tc.capPercent, tc.warnPercent, tc.mainLoop)
			assert.Equal(t, tc.wantOutcome, outcome)
			assert.Equal(t, tc.wantNext, next)
		})
	}
}

func TestModelWeeklyShareMainLoopRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name string
		body string
		want bool
	}{
		{"tools non-empty", `{"tools":[{"type":"function"}]}`, true},
		{"tools empty array", `{"tools":[]}`, false},
		{"no tools", `{}`, false},
		{"tools not an array", `{"tools":"x"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			assert.Equal(t, tc.want, ModelWeeklyShareMainLoopRequest(c))
		})
	}
	t.Run("missing body defaults to main loop", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		assert.True(t, ModelWeeklyShareMainLoopRequest(c))
	})
}

func TestDecideModelWeeklyShareAllowsWhenDisabledOrUnconfigured(t *testing.T) {
	db := setupWeeklyShareTest(t)
	now := common.GetTimestamp()
	require.NoError(t, db.Create(&model.UserSubscription{UserId: 1, AmountTotal: 100000, Status: "active", EndTime: now + 3600}).Error)
	require.NoError(t, db.Create(&model.Model{ModelName: "share-model", WeeklySharePercent: 60, Status: 1}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 60001, CreatedAt: now}).Error)
	resetWeeklyShareUsageCacheForTest()

	setting.SetModelWeeklyShareEnabled(false)
	decision := DecideModelWeeklyShare(nil, 1, "share-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeAllow, decision.Outcome)

	setting.SetModelWeeklyShareEnabled(true)
	decision = DecideModelWeeklyShare(nil, 1, "unconfigured-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeAllow, decision.Outcome)

	require.NoError(t, db.Create(&model.Model{ModelName: "full-model", WeeklySharePercent: 100, Status: 1}).Error)
	resetWeeklyShareUsageCacheForTest()
	decision = DecideModelWeeklyShare(nil, 1, "full-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeAllow, decision.Outcome)
}

func TestDecideModelWeeklyShareSubscriptionQuotaAndZeroQuota(t *testing.T) {
	db := setupWeeklyShareTest(t)
	now := common.GetTimestamp()
	// Zero-quota active subscription: Q <= 0 must allow.
	require.NoError(t, db.Create(&model.UserSubscription{UserId: 7, AmountTotal: 0, Status: "active", EndTime: now + 3600}).Error)
	require.NoError(t, db.Create(&model.Model{ModelName: "share-model", WeeklySharePercent: 60, Status: 1}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 7, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 99999, CreatedAt: now}).Error)
	setting.SetModelWeeklyShareEnabled(true)
	ResetModelWeeklyShareCaches()
	decision := DecideModelWeeklyShare(nil, 7, "share-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeAllow, decision.Outcome)

	// Subscription total 100000, spent 60001, wallet quota large but ignored.
	require.NoError(t, db.Create(&model.User{Id: 1, Quota: 10_000_000}).Error)
	require.NoError(t, db.Create(&model.UserSubscription{UserId: 1, AmountTotal: 100000, Status: "active", EndTime: now + 3600}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 60001, CreatedAt: now}).Error)
	ResetModelWeeklyShareCaches()
	decision = DecideModelWeeklyShare(nil, 1, "share-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeBlock, decision.Outcome)
	assert.Equal(t, WeeklyShareCodeExceeded, decision.Code)
	assert.Equal(t, int64(60001), decision.Spent)
	assert.Equal(t, int64(100000), decision.Quota)
	assert.Equal(t, 60, decision.CapPercent)
	assert.Equal(t, 80, decision.WarnPercent)
}

func TestDecideModelWeeklyShareNoSubscriptionAllowsEvenWithWallet(t *testing.T) {
	db := setupWeeklyShareTest(t)
	now := common.GetTimestamp()
	// No active subscription (only an expired one), wallet quota is large.
	require.NoError(t, db.Create(&model.UserSubscription{UserId: 1, AmountTotal: 100000, Status: "expired", EndTime: now - 3600}).Error)
	require.NoError(t, db.Create(&model.User{Id: 1, Quota: 10_000_000}).Error)
	require.NoError(t, db.Create(&model.Model{ModelName: "share-model", WeeklySharePercent: 60, Status: 1}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 60001, CreatedAt: now}).Error)
	setting.SetModelWeeklyShareEnabled(true)
	ResetModelWeeklyShareCaches()
	decision := DecideModelWeeklyShare(nil, 1, "share-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeAllow, decision.Outcome)
}

func TestDecideModelWeeklyShareMidWeekSubscriptionLiftsBlocked(t *testing.T) {
	db := setupWeeklyShareTest(t)
	now := common.GetTimestamp()
	require.NoError(t, db.Create(&model.Model{ModelName: "share-model", WeeklySharePercent: 60, Status: 1}).Error)
	require.NoError(t, db.Create(&model.UserSubscription{UserId: 1, AmountTotal: 100, Status: "active", EndTime: now + 3600}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 61, CreatedAt: now}).Error)
	setting.SetModelWeeklyShareEnabled(true)
	ResetModelWeeklyShareCaches()

	decision := DecideModelWeeklyShare(nil, 1, "share-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeBlock, decision.Outcome)
	assert.Equal(t, WeeklyShareStateBlocked, decision.NextState)

	// Add a new active subscription so Q grows to 1000: occupancy 6.1% < 80%.
	require.NoError(t, db.Create(&model.UserSubscription{UserId: 1, AmountTotal: 1000, Status: "active", EndTime: now + 7200}).Error)
	resetWeeklyShareUsageCacheForTest()
	decision = DecideModelWeeklyShare(nil, 1, "share-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeAllow, decision.Outcome)
	assert.Equal(t, WeeklyShareStateNormal, decision.NextState)
}

func TestDecideModelWeeklyShareWarnsOnceUnderConcurrency(t *testing.T) {
	db := setupWeeklyShareTest(t)
	now := common.GetTimestamp()
	require.NoError(t, db.Create(&model.Model{ModelName: "share-model", WeeklySharePercent: 60, Status: 1}).Error)
	require.NoError(t, db.Create(&model.UserSubscription{UserId: 1, AmountTotal: 100000, Status: "active", EndTime: now + 3600}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: 48000, CreatedAt: now}).Error)
	setting.SetModelWeeklyShareEnabled(true)
	ResetModelWeeklyShareCaches()

	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	warns := 0
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			decision := DecideModelWeeklyShare(nil, 1, "share-model", func() bool { return true })
			if decision.Outcome == WeeklyShareOutcomeWarn {
				mu.Lock()
				warns++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, 1, warns)
}

func TestDecideModelWeeklyShareAllowsOnLogQueryError(t *testing.T) {
	db := setupWeeklyShareTest(t)
	now := common.GetTimestamp()
	require.NoError(t, db.Create(&model.Model{ModelName: "share-model", WeeklySharePercent: 60, Status: 1}).Error)
	require.NoError(t, db.Create(&model.UserSubscription{UserId: 1, AmountTotal: 100000, Status: "active", EndTime: now + 3600}).Error)
	setting.SetModelWeeklyShareEnabled(true)
	require.NoError(t, setting.UpdateModelWeeklyShareWarnPercent("80"))
	ResetModelWeeklyShareCaches()
	// A nil LOG_DB forces the usage query to fail after the model cap is
	// resolved; it must not panic and must allow the request.
	model.LOG_DB = nil
	decision := DecideModelWeeklyShare(nil, 1, "share-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeAllow, decision.Outcome)

	// Logging disabled must also allow without querying logs.
	model.LOG_DB = db
	common.LogConsumeEnabled = false
	ResetModelWeeklyShareCaches()
	decision = DecideModelWeeklyShare(nil, 1, "share-model", func() bool { return true })
	assert.Equal(t, WeeklyShareOutcomeAllow, decision.Outcome)
}

func TestModelWeeklyShareMessage(t *testing.T) {
	require.NoError(t, i18n.Init())
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request.Header.Set("Accept-Language", "zh-CN")

	block := WeeklyShareDecision{Outcome: WeeklyShareOutcomeBlock, ModelName: "share-model", Spent: 60001, Quota: 100000, CapPercent: 60, WarnPercent: 80, Code: WeeklyShareCodeExceeded}
	message := ModelWeeklyShareMessage(c, block)
	assert.Contains(t, message, "share-model")
	assert.Contains(t, message, "60%")
	assert.Contains(t, message, "请切换到其他模型")

	warn := WeeklyShareDecision{Outcome: WeeklyShareOutcomeWarn, ModelName: "share-model", Spent: 48000, Quota: 100000, CapPercent: 60, WarnPercent: 80, Code: WeeklyShareCodeWarning}
	message = ModelWeeklyShareMessage(c, warn)
	assert.Contains(t, message, "请先压缩上下文")
	assert.Contains(t, message, "48.0%")
}

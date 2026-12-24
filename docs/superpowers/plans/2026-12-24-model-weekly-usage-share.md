# 模型单周使用占比限制 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 按用户、按自然周、按消费金额（quota 单位）限制单个模型占该用户额度的比例，超限返回 403 换模型提示，接近上限时拒绝下一个带工具的请求一次并提醒先压缩上下文。

**Architecture:** 设置存 `setting` 包并由 `model/option.go` 读写；`model/model_weekly_share.go` 只做两条 SQL（本周各模型消费合计、生效订阅额度合计）；`service/model_weekly_share.go` 持有缓存、状态机与文案；HTTP 检查在 `middleware/distributor.go` 的 `Distribute()`（紧跟令牌模型权限），WebSocket 检查在 `relay/responses_websocket.go` 的 `runCall`（紧跟 `checkResponsesWSModelAccess`）；两边都用 `relay/helper.ResolveBillingModelName` 解析模型名；控制台新增 Security 区块。

**Tech Stack:** Go 1.26 / Gin / GORM v2 / `pkg/cachex.HybridCache`；React 19 + TypeScript + react-hook-form + zod + i18next。

**Spec:** `docs/superpowers/specs/2026-12-24-model-weekly-usage-share-design.md`

> **NOTE (2026-12-24 修订)**：本计划描述的是最初的「按用户/全局 JSON 占比列表」方案，已被用户需求修订为「模型配置页设置每模型占比、按用户生效订阅额度之和 × 模型占比判断」。最终口径以 `docs/superpowers/specs/2026-12-24-model-weekly-usage-share-design.md`（已按修订重写）和 `docs/comet/changes/model-weekly-usage-share/brief.md` 为准；本文件仅保留最初的实施过程记录。


## Global Constraints

- 前置：实现必须在 Comet Native change 的 Build 阶段进行；进入第一个任务前先确认有 active change 且处于 Build。
- 所有 Go 代码改动前读 `AGENTS.md`；改消费日志读取前读 `.agents/rules/billing.md`；改前端前读 `web/AGENTS.md`。
- 设置项精确值：`ModelWeeklyShareEnabled` 默认 `false`；`ModelWeeklyShareLimits` JSON 对象、键非空、最多 500 项、值为 1–100 的整数；`ModelWeeklyShareWarnPercent` 1–99、默认 `80`。
- 规则精确值：周 = 服务器本地时区周一 00:00 起；S = 本周该模型消费 `SUM(logs.quota)`（`type = LogTypeConsume`）；Q = 有生效订阅（`status='active' AND end_time > now`）时为全部 `amount_total` 之和且钱包不参与，否则为钱包余额在本周第一次请求时的快照；`Q <= 0` 允许；`P = 100` 或未配置的模型不检查。
- 状态机：`normal`/`warned`/`blocked`，比较全部整数：
  - 硬停：`S*100 > P*Q`；提醒线及以上：`S*100*100 >= P*W*Q`；提醒线以下：`S*100*100 < P*W*Q`。
  - `normal` + 提醒线及以上：仅「主循环请求」转 `warned` 并拒绝一次，非主循环放行且状态不变；`warned` + 低于提醒线 → `normal`；`blocked` + 低于提醒线 → `normal`；`blocked` 其他情况拒绝所有请求。
- 报错：HTTP 状态 403，错误码 `model_weekly_share_exceeded` / `model_weekly_share_warning`；WS 同样 403 且 `ErrOptionWithSkipRetry()`。
- 后端文案键：`weekly_share.exceeded` / `weekly_share.warning`，zh-CN 精确为：
  - `模型 {{.Model}} 本周已消费 {{.Spent}}，占你额度的 {{.Share}}%（上限 {{.Cap}}%）。请切换到其他模型，下周恢复。`
  - `模型 {{.Model}} 本周已消费 {{.Spent}}，占你额度的 {{.Share}}%，接近上限 {{.Cap}}%。请先压缩上下文（例如执行 /compact），再继续使用或切换模型。`
  - `{{.Share}}` 为 S/Q×100 保留一位小数；`{{.Spent}}` 用 `logger.FormatQuota(int(S))`。
- 被拒绝的请求不扣费、不访问上游；日志库查询失败或消费日志关闭时放行并写 `common.SysError`。
- 新增后端测试文件只允许一个：`service/model_weekly_share_test.go`；其余测试扩展既有文件。前端新增测试放 `__tests__/`。
- 数据库只按 PostgreSQL 验证方向实现（GORM 通用写法），不声明 MySQL 三库兼容。
- 每个任务结束提交一次；提交信息用 `feat:` / `test:` 前缀。

## Review Focus

以下条件没有单独的显式需求，但错了会直接伤到用户；每个都配有测试：

1. 生效订阅的 `amount_total = 0`（不限量套餐）：Q 为 0，必须放行而不是除零或拦截 —— Task 4。
2. 请求模型名带修饰后缀（如 `share-model@thinking:on`）而上限配在基础名上：必须解析到同一个计费名并共用消费 —— Task 5。
3. 提醒区间的后台请求（无 `tools` 或 `"tools": []`）：不得消耗一次性提醒，之后第一个带工具的请求仍须被提醒一次 —— Task 4 + Task 5。
4. 两个主循环请求并发跨过提醒线：只能有一个被拒绝为提醒 —— Task 4。
5. 钱包快照周内不变（消费或余额变动不缩小 Q），周中买新订阅使 Q 变大并解除 `blocked` —— Task 4。

---

### Task 1: 设置与 option 接入

**Files:**
- Create: `setting/model_weekly_share.go`
- Modify: `model/option.go`（`InitOptionMap` 约 158 行后、`validateOptionValue`、`updateOptionMap` 的 bool/int/JSON 分支）
- Test: `model/option_auto_group_test.go`（追加用例）

**Interfaces:**
- Produces:
  - `setting.ModelWeeklyShareLimits2JSONString() string`
  - `setting.CheckModelWeeklyShareLimits(jsonStr string) error`
  - `setting.UpdateModelWeeklyShareLimitsByJSONString(jsonStr string) error`
  - `setting.CheckModelWeeklyShareWarnPercent(value string) error`
  - `setting.UpdateModelWeeklyShareWarnPercent(value string) error`
  - `setting.GetModelWeeklyShareEnabled() bool`
  - `setting.SetModelWeeklyShareEnabled(enabled bool)`
  - `setting.GetModelWeeklyShareWarnPercent() int`
  - `setting.GetModelWeeklyShareCap(modelName string) (percent int, ok bool)`（RLock 返回）
- 状态由 `setting` 包内 `sync.RWMutex` 保护；默认 limits 为空 map、warn 80、enabled false。

- [ ] **Step 1: 写失败的测试** —— 在 `model/option_auto_group_test.go` 追加：

```go
func TestValidateOptionValueChecksModelWeeklyShareLimits(t *testing.T) {
	for _, value := range []string{"", "[]", `{"a":0}`, `{"a":101}`, `{"a":60.5}`, `{"":60}`, `{"a":"60"}`} {
		t.Run(value, func(t *testing.T) { assert.Error(t, validateOptionValue("ModelWeeklyShareLimits", value)) })
	}
	require.NoError(t, validateOptionValue("ModelWeeklyShareLimits", `{"claude-sonnet":60}`))
	require.NoError(t, validateOptionValue("ModelWeeklyShareLimits", `{"claude-sonnet":100}`))
	require.NoError(t, validateOptionValue("ModelWeeklyShareLimits", `{}`))
}

func TestValidateOptionValueChecksModelWeeklyShareWarnPercent(t *testing.T) {
	for _, value := range []string{"", "0", "100", "-1", "1.5", "abc"} {
		assert.Error(t, validateOptionValue("ModelWeeklyShareWarnPercent", value), value)
	}
	require.NoError(t, validateOptionValue("ModelWeeklyShareWarnPercent", "1"))
	require.NoError(t, validateOptionValue("ModelWeeklyShareWarnPercent", "99"))
}
```

- [ ] **Step 2: 运行并确认失败** —— `GOWORK=off go test ./model/ -run TestValidateOptionValueChecksModelWeeklyShare -v`，期望 `validateOptionValue` 返回 nil 导致断言失败。

- [ ] **Step 3: 实现设置文件与 option 接入**

`setting/model_weekly_share.go`：导出上列函数；`CheckModelWeeklyShareLimits` 用 `common.UnmarshalJsonStr(jsonStr, &parsed)` 解成 `map[string]int`，拒绝 `len(parsed) > 500`、空键（`strings.TrimSpace(k)===""`）、值不在 1–100；`Update...Limits` 先校验再整体替换 map；`Check...WarnPercent` 用 `strconv.Atoi` 并要求 1–99；`Get...Cap` 返回 `map[modelName]`，不存在时 `ok=false`。

`model/option.go`：
- `InitOptionMap`：三个键分别用 `strconv.FormatBool(setting.GetModelWeeklyShareEnabled())`、`setting.ModelWeeklyShareLimits2JSONString()`、`strconv.Itoa(setting.GetModelWeeklyShareWarnPercent())`。
- `validateOptionValue` 末尾前加两分支：`if key == "ModelWeeklyShareLimits" { return setting.CheckModelWeeklyShareLimits(value) }` 与 `if key == "ModelWeeklyShareWarnPercent" { return setting.CheckModelWeeklyShareWarnPercent(value) }`。
- `updateOptionMap` 的 `strings.HasSuffix(key, "Enabled")` switch 加 `case "ModelWeeklyShareEnabled": setting.SetModelWeeklyShareEnabled(boolValue)`；整数区加 `case "ModelWeeklyShareWarnPercent": err = setting.UpdateModelWeeklyShareWarnPercent(value)`；JSON 区加 `case "ModelWeeklyShareLimits": err = setting.UpdateModelWeeklyShareLimitsByJSONString(value)`。

- [ ] **Step 4: 运行通过并提交**

`GOWORK=off go test ./model/ -run TestValidateOptionValue -v` 期望 PASS。
```bash
git add setting/model_weekly_share.go model/option.go model/option_auto_group_test.go
git commit -m "feat: add model weekly share settings and option validation"
```

---

### Task 2: 数据查询（消费合计与订阅额度）

**Files:**
- Create: `model/model_weekly_share.go`
- Test: `service/model_weekly_share_test.go`（本任务先放这两个查询的用例，后续任务补充）

**Interfaces:**
- Produces:
  - `model.GetModelWeeklyShareSpentSince(userId int, since int64) (map[string]int64, error)`
  - `model.GetUserActiveSubscriptionTotalAmount(userId int) (total int64, hasActive bool, err error)`
- Consumes: `model.LogTypeConsume`（值 2，`model/log.go`），`LOG_DB`，`DB`、`UserSubscription`。

- [ ] **Step 1: 写失败的测试** —— 新建 `service/model_weekly_share_test.go`，先在包 `service` 里写一个 sqlite 夹具（后续任务复用）：

```go
func setupWeeklyShareDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB(); require.NoError(t, err); sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.UserSubscription{}, &model.User{}, &model.Channel{}, &model.Ability{}))
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldTypes := ... // 保存/恢复 common.SetDatabaseTypes(sqlite, sqlite)
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLogDB; 恢复数据库类型; sqlDB.Close() })
	return db
}
```
（`common.SetDatabaseTypes` 与 `MainDatabaseType`/`LogDatabaseType` 的保存写法模仿 `service/text_quota_test.go:80-84`。）

用例：
```go
func TestGetModelWeeklyShareSpentSince(t *testing.T) {
	db := setupWeeklyShareDB(t)
	now := time.Now().Unix()
	rows := []model.Log{
		{UserId: 1, Type: model.LogTypeConsume, ModelName: "a", Quota: 100, CreatedAt: now},
		{UserId: 1, Type: model.LogTypeConsume, ModelName: "a", Quota: 25, CreatedAt: now},
		{UserId: 1, Type: model.LogTypeConsume, ModelName: "b", Quota: 50, CreatedAt: now},
		{UserId: 1, Type: model.LogTypeConsume, ModelName: "a", Quota: 400, CreatedAt: now - 8*86400}, // 上周
		{UserId: 1, Type: model.LogTypeError, ModelName: "a", Quota: 900, CreatedAt: now},               // 非消费
		{UserId: 2, Type: model.LogTypeConsume, ModelName: "a", Quota: 900, CreatedAt: now},            // 他人
	}
	require.NoError(t, db.Create(&rows).Error)
	got, err := model.GetModelWeeklyShareSpentSince(1, now-7*86400)
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"a": 125, "b": 50}, got)
}

func TestGetUserActiveSubscriptionTotalAmount(t *testing.T) {
	db := setupWeeklyShareDB(t)
	now := common.GetTimestamp()
	subs := []model.UserSubscription{
		{UserId: 1, PlanId: 1, AmountTotal: 700, Status: "active", EndTime: now + 3600},
		{UserId: 1, PlanId: 2, AmountTotal: 300, Status: "active", EndTime: now + 7200},
		{UserId: 1, PlanId: 3, AmountTotal: 999, Status: "active", EndTime: now - 1}, // 过期
		{UserId: 2, PlanId: 1, AmountTotal: 500, Status: "active", EndTime: now + 3600},
	}
	require.NoError(t, db.Create(&subs).Error)
	total, has, err := model.GetUserActiveSubscriptionTotalAmount(1)
	require.NoError(t, err); assert.True(t, has); assert.Equal(t, int64(1000), total)
	total, has, err = model.GetUserActiveSubscriptionTotalAmount(3)
	require.NoError(t, err); assert.False(t, has); assert.Equal(t, int64(0), total)
}
```

- [ ] **Step 2: 运行并确认失败** —— `GOWORK=off go test ./service/ -run 'TestGet(ModelWeeklyShareSpentSince|UserActiveSubscriptionTotalAmount)' -v`，期望编译失败（函数未定义）。夹具中保存/恢复数据库类型的代码先按 `text_quota_test.go` 配好，使包可编译。

- [ ] **Step 3: 实现 `model/model_weekly_share.go`**

```go
func GetModelWeeklyShareSpentSince(userId int, since int64) (map[string]int64, error) {
	rows := []struct {
		ModelName string `gorm:"column:model_name"`
		Quota     int64  `gorm:"column:quota"`
	}{}
	err := LOG_DB.Table("logs").
		Select("model_name, COALESCE(SUM(quota), 0) AS quota").
		Where("user_id = ? AND type = ? AND created_at >= ?", userId, LogTypeConsume, since).
		Group("model_name").Scan(&rows).Error
	// rows → map[string]int64，跳过空 model_name
}

func GetUserActiveSubscriptionTotalAmount(userId int) (total int64, hasActive bool, err error) {
	row := struct{ Count, Total int64 }{}
	err = DB.Model(&UserSubscription{}).
		Select("COUNT(*) AS count, COALESCE(SUM(amount_total), 0) AS total").
		Where("user_id = ? AND status = ? AND end_time > ?", userId, "active", common.GetTimestamp()).
		Scan(&row).Error
	return row.Total, row.Count > 0, err
}
```
（`Scan` 到匿名 struct 时字段映射按列名 `count`/`total`。）

- [ ] **Step 4: 运行通过并提交**

`GOWORK=off go test ./service/ -run 'TestGet(ModelWeeklyShareSpentSince|UserActiveSubscriptionTotalAmount)' -v` 期望 PASS。
```bash
git add model/model_weekly_share.go service/model_weekly_share_test.go
git commit -m "feat: add model weekly share usage queries"
```

---

### Task 3: 后端 i18n 文案

**Files:**
- Modify: `i18n/keys.go`、`i18n/locales/en.yaml`、`i18n/locales/zh-CN.yaml`、`i18n/locales/zh-TW.yaml`

**Interfaces:**
- Produces: `i18n.MsgModelWeeklyShareExceeded = "weekly_share.exceeded"`、`i18n.MsgModelWeeklyShareWarning = "weekly_share.warning"`，params：`Model`、`Spent`、`Share`、`Cap`。

- [ ] **Step 1: 加键与三个语言文件**

`keys.go` 在 `MsgRateLimitTotalReached` 后：

```go
MsgModelWeeklyShareExceeded = "weekly_share.exceeded"
MsgModelWeeklyShareWarning  = "weekly_share.warning"
```

`i18n/locales/zh-CN.yaml`（放 `rate_limit.*` 之后，顺序与 keys 无关，但保持相邻）：
```yaml
weekly_share.exceeded: "模型 {{.Model}} 本周已消费 {{.Spent}}，占你额度的 {{.Share}}%（上限 {{.Cap}}%）。请切换到其他模型，下周恢复。"
weekly_share.warning: "模型 {{.Model}} 本周已消费 {{.Spent}}，占你额度的 {{.Share}}%，接近上限 {{.Cap}}%。请先压缩上下文（例如执行 /compact），再继续使用或切换模型。"
```
`en.yaml`：
```yaml
weekly_share.exceeded: "Model {{.Model}} has used {{.Spent}} this week, {{.Share}}% of your quota (limit {{.Cap}}%). Please switch to another model; the limit resets next week."
weekly_share.warning: "Model {{.Model}} has used {{.Spent}} this week, {{.Share}}% of your quota, close to the {{.Cap}}% limit. Compact your context first (for example /compact), then continue or switch models."
```
`zh-TW.yaml`：
```yaml
weekly_share.exceeded: "模型 {{.Model}} 本週已消費 {{.Spent}}，佔你額度的 {{.Share}}%（上限 {{.Cap}}%）。請切換到其他模型，下週恢復。"
weekly_share.warning: "模型 {{.Model}} 本週已消費 {{.Spent}}，佔你額度的 {{.Share}}%，接近上限 {{.Cap}}%。請先壓縮上下文（例如執行 /compact），再繼續使用或切換模型。"
```

- [ ] **Step 2: 运行既有语言一致性测试** —— `GOWORK=off go test ./i18n/ -run TestLocalesRenderEveryKey -v` 期望 PASS（三语言键集合与 `keys.go` 完全一致、无残余 `{{`）。

- [ ] **Step 3: 提交**

```bash
git add i18n/keys.go i18n/locales/en.yaml i18n/locales/zh-CN.yaml i18n/locales/zh-TW.yaml
git commit -m "feat: add model weekly share messages"
```

---

### Task 4: 核心决策（周窗口、缓存、状态机、文案）

**Files:**
- Create: `service/model_weekly_share.go`
- Modify: `service/model_weekly_share_test.go`

**Interfaces:**
- Consumes: `setting.GetModelWeeklyShareEnabled/GetModelWeeklyShareCap/GetModelWeeklyShareWarnPercent`、`model.GetModelWeeklyShareSpentSince`、`model.GetUserActiveSubscriptionTotalAmount`、`model.GetUserQuota(userId, true)`、`i18n.MsgModelWeeklyShare*`、`logger.FormatQuota`、`common.ReadBodyJSONFields`。
- Produces（均为 `package service` 导出）：
  - `const WeeklyShareStateNormal = "normal"`, `WeeklyShareStateWarned = "warned"`, `WeeklyShareStateBlocked = "blocked"`
  - `const WeeklyShareOutcomeAllow = "allow"`, `WeeklyShareOutcomeWarn = "warn"`, `WeeklyShareOutcomeBlock = "block"`
  - `const WeeklyShareCodeExceeded = "model_weekly_share_exceeded"`, `WeeklyShareCodeWarning = "model_weekly_share_warning"`
  - `type WeeklyShareDecision struct { Outcome, ModelName string; Spent, Quota int64; CapPercent, WarnPercent int; Code string }`
  - `func WeekStartUnix(now time.Time) int64`（本地时区，周一 00:00）
  - `func ModelWeeklyShareMainLoopRequest(c *gin.Context) bool`
  - `func DecideModelWeeklyShare(c *gin.Context, userId int, resolvedModel string, mainLoop bool) WeeklyShareDecision`
  - `func ModelWeeklyShareMessage(c *gin.Context, d WeeklyShareDecision) string`
  - 包内可测纯函数：`func evaluateWeeklyShareState(state string, spent, quota int64, capPercent, warnPercent int, mainLoop bool) (outcome string, nextState string)`
  - 包内夹具复位：`func resetModelWeeklyShareCachesForTest()`、`func resetWeeklyShareUsageCacheForTest()`
  - 导出测试/运维复位：`func ResetModelWeeklyShareCaches()`（清空三个缓存，供跨包测试和排障用）

- [ ] **Step 1: 写失败的测试** —— 在 `service/model_weekly_share_test.go` 追加（夹具还负责：`i18n.Init()`、`common.LogConsumeEnabled = true`、保存并恢复三个设置值、每个用例前后调用 `resetModelWeeklyShareCachesForTest()`）：

状态机表驱动（Q=100000、P=60、W=80：提醒线 S=48000、超限 S=60001）：
```go
func TestEvaluateWeeklyShareState(t *testing.T) {
	cases := []struct{ state string; spent int64; quota int64; mainLoop bool; wantOutcome, wantNext string }{
		{WeeklyShareStateNormal, 47999, 100000, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
		{WeeklyShareStateNormal, 48000, 100000, true, WeeklyShareOutcomeWarn, WeeklyShareStateWarned},
		{WeeklyShareStateNormal, 48000, 100000, false, WeeklyShareOutcomeAllow, WeeklyShareStateNormal}, // 后台请求不消耗提醒
		{WeeklyShareStateNormal, 60000, 100000, true, WeeklyShareOutcomeAllow, WeeklyShareStateWarned},
		{WeeklyShareStateNormal, 60001, 100000, false, WeeklyShareOutcomeBlock, WeeklyShareStateBlocked},
		{WeeklyShareStateWarned, 50000, 100000, true, WeeklyShareOutcomeAllow, WeeklyShareStateWarned},
		{WeeklyShareStateWarned, 60001, 100000, true, WeeklyShareOutcomeBlock, WeeklyShareStateBlocked},
		{WeeklyShareStateWarned, 47999, 100000, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
		{WeeklyShareStateBlocked, 50000, 100000, true, WeeklyShareOutcomeBlock, WeeklyShareStateBlocked},
		{WeeklyShareStateBlocked, 47999, 100000, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal},
		{WeeklyShareStateNormal, 99999, 100000, true, WeeklyShareOutcomeAllow, WeeklyShareStateNormal}, // 上限 100 不拦截由调用方保证
	}
	// 额外三条：quota<=0 / capPercent>=100 时一律 allow 且状态不变；cap=60,warn=80 下 spent=76000,quota=100000（76%）为下方
}
```
（上表第 4 行 60000 是恰好 60% = 上限：未超过，转 warned 并提醒。）

其他用例：
- `TestDecideModelWeeklyShareAllowsWhenDisabledOrUnconfigured`：disabled → allow 且未查库（可令 LOG_DB=nil 验证不恐慌）；未配置模型、cap=100 → allow。
- `TestDecideModelWeeklyShareSubscriptionQuotaAndZeroQuota`：`amount_total = 0` 的生效订阅 → allow；订阅总额 100000 + 日志 `share-model` 消费 60001 → block，`Spent=60001, Quota=100000, CapPercent=60, WarnPercent=80, Code=WeeklyShareCodeExceeded`；同一用户钱包 `quota` 很大也不影响 Q。
- `TestDecideModelWeeklyShareWalletSnapshotStaysForWeek`：无订阅，用户 `quota=500`；第一次请求（消费 0）后把用户 `quota` 改为 100 并消费 400；清掉 usage 缓存（保留钱包快照缓存，用包内 helper 单独清零 `weeklyShareUsageCache`）后再次判断 → 仍以 500 为 Q（如 S=400 时 80% 提醒线 = 400，恰好 `>=` 应 warn）。周切换后（把 WeekStartUnix 的时钟……见下）—— 为实现可测，`service/model_weekly_share.go` 用包级 `var modelWeeklyShareNow = time.Now`，测试替换它模拟下一周；快照按周键自然失效。
- `TestDecideModelWeeklyShareMidWeekSubscriptionLiftsBlocked`：先无订阅、钱包快照 100、S=61 使模型 blocked；随后插入生效订阅 `amount_total=1000`，清 usage 缓存，下一次请求 `blocked` + 占用率 6.1% < 80% → 允许并回到 `normal`。
- `TestDecideModelWeeklyShareWarnsOnceUnderConcurrency`：Q=100000、P=60、W=80、S=48000；8 个 goroutine 同时以主循环请求调用 `DecideModelWeeklyShare`，统计 `Outcome == WeeklyShareOutcomeWarn` 的个数恰好为 1。
- `TestDecideModelWeeklyShareAllowsOnLogQueryError`：令 `model.LOG_DB = nil`（或关闭）时调用 → allow 且不 panic（错误被记录）。
- `TestModelWeeklyShareMainLoopRequest`：表驱动 body `{"tools":[{"type":"function"}]}` → true；`{"tools":[]}` → false；`{}` → false；`{"tools":"x"}` → false；无请求体/读取失败路径 → true（用 `&gin.Context{}` 或坏 body 验证）。
- `TestModelWeeklyShareMessage`：`i18n.Init()`；`c` 设定语言 `zh-CN`（请求头 `Accept-Language`），block 文案包含模型名、`60%`、`model_weekly_share_exceeded` 对应的句子片段 `请切换到其他模型`；`Spent` 用非零 S 时文案含 `¥` 或 `＄`（按默认 USD 展示）。

- [ ] **Step 2: 运行确认失败** —— `GOWORK=off go test ./service/ -run 'Test(EvaluateWeeklyShareState|DecideModelWeeklyShare|ModelWeeklyShareMainLoopRequest|ModelWeeklyShareMessage)' -v` 期望编译失败。

- [ ] **Step 3: 实现 `service/model_weekly_share.go`**

实现要点（签名见 Interfaces）：
- `WeekStartUnix(now)`：`local := now`；`offsetDays := (int(local.Weekday())+6)%7`；`time.Date(y,m,d,0,0,0,0,local.Location()).AddDate(0,0,-offsetDays).Unix()`。`weekEnd := time.Unix(weekStart,0).AddDate(0,0,7).Unix()`（`AddDate` 处理夏令时）。
- 缓存：三个 `sync.Once` 懒初始化的 `cachex.HybridCache`，命名空间 `new-api:model_weekly_share:usage:v1`（值 `weeklyShareUsageEntry{SpentByModel map[string]int64; Quota int64}`、`JSONCodec`）、`...:wallet:v1`（值 `weeklyShareWalletSnapshot{Quota int64}`、`JSONCodec`）、`...:state:v1`（`StringCodec`）；配置 `Redis: common.RDB`, `RedisEnabled: func() bool { return common.RedisEnabled && common.RDB != nil }`, 内存 `hot.NewHotCache[string,V](hot.LRU, 100000).WithTTL(time.Hour).WithJanitor().Build()`。
- 键：usage `fmt.Sprintf("usage:%d:%d", userId, weekStart)` TTL 60s；wallet `fmt.Sprintf("wallet:%d:%d", userId, weekStart)` TTL `weekEnd - now`（至少 1s）；state `fmt.Sprintf("state:%d:%d:%s", userId, weekStart, resolvedModel)` TTL 同周剩余。
- `getWeeklyShareUsage`：读 usage 缓存；未命中则 `model.GetModelWeeklyShareSpentSince(userId, weekStart)`，再取 Q：`model.GetUserActiveSubscriptionTotalAmount(userId)`，`hasActive` 为真时 Q=total；否则读 wallet 缓存，未命中 `model.GetUserQuota(userId, true)` 写入快照，Q=快照值；写入 usage 缓存 60s。任何查询/缓存错误原样返回。
- `DecideModelWeeklyShare`：`userId <= 0 || resolvedModel == "" || !setting.GetModelWeeklyShareEnabled()` → allow；`cap, ok := setting.GetModelWeeklyShareCap(resolvedModel)`，`!ok || cap >= 100` → allow；`weekStart := WeekStartUnix(modelWeeklyShareNow())`；取 usage，错误 → `common.SysError(common.LogText("model weekly share usage query failed: %s", err.Error()))` 并 allow；`entry.Quota <= 0` → allow；`spent := entry.SpentByModel[resolvedModel]`；`weeklyShareStateMu.Lock()` 包住 state 缓存的 Get → `evaluateWeeklyShareState` → 变化或首次写入 `SetWithTTL`（错误 SysError 后继续）；缓存 Get 错误 → SysError 并 allow。按结果填 `WeeklyShareDecision`（warn 填 `WeeklyShareCodeWarning`，block 填 `WeeklyShareCodeExceeded`，allow 留空）。`modelWeeklyShareNow` 为包级 `var modelWeeklyShareNow = time.Now`。
- `evaluateWeeklyShareState`：先守卫 `quota <= 0 || capPercent <= 0 || capPercent >= 100` → `allow, state`；用 `math/big` 做 `S*100 ? P*Q` 与 `S*100*100 ? P*W*Q` 比较（避免溢出）；再按 Global Constraints 状态表分支；未知状态按 `normal`。
- `ModelWeeklyShareMainLoopRequest(c)`：`storage, err := common.GetBodyStorage(c)`，错误 → true；`results, err := common.ReadBodyJSONFields(storage, "tools")`，错误或长度 0 → true；`r := results[0]`；`!r.Exists() || !r.IsArray()` → false；`len(r.Array()) > 0`。
- `ModelWeeklyShareMessage(c, d)`：`share := strconv.FormatFloat(float64(d.Spent)*100/float64(d.Quota), 'f', 1, 64)`；params `Model, Spent: logger.FormatQuota(int(d.Spent)), Share: share, Cap: d.CapPercent`；`block` 用 `i18n.MsgModelWeeklyShareExceeded`，否则 `i18n.MsgModelWeeklyShareWarning`；`i18n.T(c, key, params)`。
- `resetModelWeeklyShareCachesForTest()`：把三个 cache 指针置 nil 并重置对应 `sync.Once`；`resetWeeklyShareUsageCacheForTest()` 只重置 usage cache 指针与它的 `sync.Once`（用于钱包快照跨刷新保持不变的测试）；`ResetModelWeeklyShareCaches()` 仅转调前者，供跨包测试使用。（测试清理时同时恢复 `common.RedisEnabled = false`、`modelWeeklyShareNow = time.Now`。）

- [ ] **Step 4: 运行全部新用例** —— `GOWORK=off go test ./service/ -run 'Test(EvaluateWeeklyShareState|DecideModelWeeklyShare|ModelWeeklyShareMainLoopRequest|ModelWeeklyShareMessage|GetModelWeeklyShare)' -v` 期望 PASS。

- [ ] **Step 5: 提交**

```bash
git add service/model_weekly_share.go service/model_weekly_share_test.go
git commit -m "feat: decide model weekly share limits with in-memory state"
```

---

### Task 5: 导出计费模型名解析 + HTTP 入口

**Files:**
- Modify: `relay/helper/price.go:67` 与 `:309`（`resolveBillingModelName` → `ResolveBillingModelName`）
- Modify: `middleware/distributor.go`（import `relay/helper`；`if !pinned` 内、令牌模型权限检查后）
- Test: `middleware/distributor_test.go`（追加）

**Interfaces:**
- Produces: `helper.ResolveBillingModelName(origin string) string`（原 `resolveBillingModelName` 导出改名；未配置任何价格/倍率时返回 `BaseModelName(origin)`）。
- Consumes: `service.DecideModelWeeklyShare`、`service.ModelWeeklyShareMainLoopRequest`、`service.ModelWeeklyShareMessage`、`service.WeeklyShareOutcomeAllow`、`abortWithOpenAiMessage(c, http.StatusForbidden, msg, types.ErrorCode(decision.Code))`。

- [ ] **Step 1: 写失败的测试** —— 在 `middleware/distributor_test.go` 追加一个夹具与一个测试。夹具模仿 `middleware/task_plugin_test.go:2036` 的 sqlite 写法并保存/恢复：`model.DB`、`model.LOG_DB`、`common.MainDatabaseType()/LogDatabaseType()`（用 `SetDatabaseTypes(SQLite, SQLite)`）、`common.RedisEnabled=false`、`common.MemoryCacheEnabled=false`、`common.RetryTimes=0`、`common.LogConsumeEnabled=true`、三个 weekly-share 设置（用 Task 1 的 getter 保存、cleanup 恢复）；`require.NoError(t, i18n.Init())`。迁移 `model.Log, model.UserSubscription, model.User, model.Channel, model.Ability`。创建：

```go
ch := model.Channel{Name: "weekly-share", Type: constant.ChannelTypeOpenAI, Key: "sk-test", Status: common.ChannelStatusEnabled}
db.Create(&ch)
db.Create(&model.Ability{Group: "default", Model: "share-model", ChannelId: ch.Id, Enabled: true, Weight: 1})
```
（`Channel` 的 `Group` 字段也设 `"default"`；若 `SetupContextForSelectedChannel` 需要更多字段，按 `middleware/task_plugin_test.go` 里可用的最小渠道字段补齐。）

测试 `TestDistributeModelWeeklyShare`，表驱动设置 `setting.UpdateModelWeeklyShareLimitsByJSONString("{\"share-model\":60}")`、`setting.UpdateModelWeeklyShareWarnPercent("80")`、`setting.SetModelWeeklyShareEnabled(true)`；创建生效订阅 `AmountTotal: 100000, Status: "active", EndTime: now+3600`；日志 `{UserId: 1, Type: model.LogTypeConsume, ModelName: "share-model", Quota: S, CreatedAt: now}`。router：

```go
router := gin.New()
router.POST("/v1/chat/completions", func(c *gin.Context) { c.Set("id", 1); c.Set("username", "u"); common.SetContextKey(c, constant.ContextKeyUsingGroup, "default") }, Distribute(), func(c *gin.Context) { downstream++; c.Status(http.StatusOK) })
```

用例（每个子用例重置 caches：由于测试在 `middleware` 包，不能调用 `service` 的未导出 helper；给 `service` 增加导出 `func ResetModelWeeklyShareCaches()`（只供测试/运维用的空缓存）——**在 Task 4 中一并导出**，本任务使用）：
1. `S=60001`，请求体 `{"model":"share-model","messages":[]}` → 403，`error.code == "model_weekly_share_exceeded"`，`error.message` 含 `share-model` 与 `60%`，`downstream == 0`。
2. `S=60001`，请求模型 `"share-model@thinking:on"`（日志记在 `share-model`）→ 403 同一 code（锁定 Review Focus 第 2 条：后缀解析到基础名）。
3. `S=48000`（恰好 48%），先发无 `tools` 的请求 `{"model":"share-model","messages":[]}` → 200；再发带 `"tools":[{"type":"function","function":{"name":"t"}}]` → 403 `error.code == "model_weekly_share_warning"`，message 含 `请先压缩上下文`；再发一次带 tools → 200（提醒只一次）。
4. `S=48000`，先发 `"tools":[]` → 200；随后带非空 tools → 403 warning（锁定 Review Focus 第 3 条）。
5. 未配置的模型 `"other-model"`（为它也建 ability）→ 200；`setting.SetModelWeeklyShareEnabled(false)` 时 `share-model` 超限也 → 200。

断言响应体 JSON 用 `assert.JSONEq`/解码 `struct{ Error struct{ Message, Code string } }`，消息尾部带 `(request id: ...)` 所以用 `assert.Contains`。

- [ ] **Step 2: 运行确认失败** —— `GOWORK=off go test ./middleware/ -run TestDistributeModelWeeklyShare -v` 期望编译失败（`ResetModelWeeklyShareCaches`/中间件检查不存在）。

- [ ] **Step 3: 实现**

- `relay/helper/price.go`：`resolveBillingModelName` 改名为 `ResolveBillingModelName`，第 67 行调用同步改名；不保留旧函数。
- `middleware/distributor.go`：在令牌模型权限 `if modelLimitEnable { ... }` 块之后、`if shouldSelectChannel {` 之前（仍在 `if !pinned` 内）加：

```go
if modelRequest.Model != "" {
	resolvedModel := helper.ResolveBillingModelName(modelRequest.Model)
	decision := service.DecideModelWeeklyShare(c, c.GetInt("id"), resolvedModel, service.ModelWeeklyShareMainLoopRequest(c))
	if decision.Outcome != service.WeeklyShareOutcomeAllow {
		abortWithOpenAiMessage(c, http.StatusForbidden, service.ModelWeeklyShareMessage(c, decision), types.ErrorCode(decision.Code))
		return
	}
}
```
`ResetModelWeeklyShareCaches()` 直接在 Task 4 的实现里一并导出，Task 5/6 直接调用。

- [ ] **Step 4: 运行通过** —— `GOWORK=off go test ./middleware/ -run TestDistributeModelWeeklyShare -v` 与 `GOWORK=off go test ./relay/helper/ -run TestModelPriceHelper -v` 均 PASS（确认改名未破坏计费名解析）。若 `distributor_test` 因测试顺序共享 sqlite 内存库冲突，用 `fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))` 形式的 DSN（见 `service/channel_select_auto_groups_test.go:32`）。

- [ ] **Step 5: 提交**

```bash
git add relay/helper/price.go middleware/distributor.go middleware/distributor_test.go service/model_weekly_share.go
git commit -m "feat: enforce model weekly share in HTTP distributor"
```

---

### Task 6: Responses WebSocket 入口

**Files:**
- Modify: `relay/responses_websocket.go`（`runCall` 中 `checkResponsesWSModelAccess` 之后；新增 `checkResponsesWSModelWeeklyShare`）
- Test: `relay/responses_websocket_test.go`（追加 `TestCheckResponsesWSModelWeeklyShare`）

**Interfaces:**
- Produces: `func checkResponsesWSModelWeeklyShare(c *gin.Context, modelName string) *types.NewAPIError`（包内）。
- Consumes: `helper.ResolveBillingModelName`、`service.DecideModelWeeklyShare`、`service.ModelWeeklyShareMainLoopRequest`、`service.ModelWeeklyShareMessage`、`service.ResetModelWeeklyShareCaches`、`service.WeeklyShareOutcomeAllow`。

- [ ] **Step 1: 写失败的测试** —— 在 `relay/responses_websocket_test.go` 追加：sqlite 夹具（迁移 `model.Log, model.UserSubscription, model.User`，`model.DB, model.LOG_DB = db, db`，`common.SetDatabaseTypes(SQLite, SQLite)`，保存/恢复三个设置与 `common.RedisEnabled=false`、`common.LogConsumeEnabled=true`，`i18n.Init()`，每个子用例 `service.ResetModelWeeklyShareCaches()`）。在每个子用例构造：

```go
c, _ := gin.CreateTestContext(httptest.NewRecorder())
c.Set("id", 1)
body := `{"model":"ws-model","tools":[{"type":"function","name":"t"}]}`
c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
```
（`ModelWeeklyShareMainLoopRequest` 读 body 存储；该请求无 `Content-Type` 时 `GetBodyStorage` 仍可读 `Bytes()`，如失败请补 `c.Request.Header.Set("Content-Type", "application/json")`。）用例：
- 生效订阅 `AmountTotal: 100000, EndTime: now+3600`，上限 `{"ws-model":60}`，开启；日志 `ws-model` quota 60001 → `apiErr != nil`，`StatusCode == http.StatusForbidden`，`GetErrorCode() == types.ErrorCode("model_weekly_share_exceeded")`，`assert.False(t, service.ShouldRetryRelayError(c, apiErr, 2))`，`apiErr.Error()` 含 `ws-model`。
- 日志 quota 48000：第一次（带 tools）→ warning 码；再次带 tools → nil（放行）；无 tools 的 body 先发时不触发提醒（先 body `{"model":"ws-model"}` → nil，再带 tools → warning）——`ResetModelWeeklyShareCaches()` 放在子用例开头，状态清空。
- 关闭开关 → nil。

- [ ] **Step 2: 运行确认失败** —— `GOWORK=off go test ./relay/ -run TestCheckResponsesWSModelWeeklyShare -v` 期望编译失败。

- [ ] **Step 3: 实现**

`relay/responses_websocket.go`：

```go
func checkResponsesWSModelWeeklyShare(c *gin.Context, modelName string) *types.NewAPIError {
	resolvedModel := helper.ResolveBillingModelName(modelName)
	decision := service.DecideModelWeeklyShare(c, c.GetInt("id"), resolvedModel, service.ModelWeeklyShareMainLoopRequest(c))
	if decision.Outcome == service.WeeklyShareOutcomeAllow {
		return nil
	}
	return types.NewErrorWithStatusCode(errors.New(service.ModelWeeklyShareMessage(c, decision)), types.ErrorCode(decision.Code), http.StatusForbidden, types.ErrOptionWithSkipRetry())
}
```
在 `runCall` 的 `if apiErr = checkResponsesWSModelAccess(c, modelName); apiErr != nil { return apiErr }` 之后插入：
```go
if apiErr = checkResponsesWSModelWeeklyShare(c, modelName); apiErr != nil {
	return apiErr
}
```
（位置在 `service.GetChannelConstraints...` 与 `PrepareRequestBilling` 之前；403 使会话关闭是既有行为 `runRequest` 第 240 行，不改。）

- [ ] **Step 4: 运行通过** —— `GOWORK=off go test ./relay/ -run 'Test(CheckResponsesWSModelWeeklyShare|CheckResponsesWSModelAccess)' -v` 与 `GOWORK=off go test ./relay/ -run TestNormalizeResponsesWS -v` PASS。

- [ ] **Step 5: 提交**

```bash
git add relay/responses_websocket.go relay/responses_websocket_test.go
git commit -m "feat: enforce model weekly share on responses websocket"
```

---

### Task 7: 控制台设置区块与前端 i18n

**Files:**
- Modify: `web/src/features/system-settings/types.ts`（`SecuritySettings` 加 `ModelWeeklyShareEnabled: boolean`、`ModelWeeklyShareLimits: string`、`ModelWeeklyShareWarnPercent: number`、`LogConsumeEnabled: boolean`）
- Modify: `web/src/features/system-settings/security/index.tsx`（`defaultSecuritySettings` 加 4 键：`false`、`'{}'`、`80`、`true`）
- Modify: `web/src/features/system-settings/security/section-registry.tsx`（导入并在 `rate-limit` 后新增区块）
- Create: `web/src/features/system-settings/request-limits/model-weekly-share-utils.ts`
- Create: `web/src/features/system-settings/request-limits/model-weekly-share-dialog.tsx`
- Create: `web/src/features/system-settings/request-limits/model-weekly-share-editor.tsx`
- Create: `web/src/features/system-settings/request-limits/model-weekly-share-section.tsx`
- Test: `web/src/features/system-settings/request-limits/__tests__/model-weekly-share-section.test.tsx`
- i18n: `web/src/i18n/locales/*.json`（先改 `en.json`，再跑 `sync-i18n`，再补 `zh.json`/`zh-TW.json`）

**Interfaces:**
- `model-weekly-share-utils.ts`：
  - `type WeeklyShareLimits = Record<string, number>`
  - `parseWeeklyShareLimits(value: string): WeeklyShareLimits`（非法时返回 `{}`）
  - `isValidWeeklyShareLimits(value: string): boolean`（对象、键去空格非空、≤500 项、值为 1–100 整数）
  - `canonicalWeeklyShareLimitsJson(map: WeeklyShareLimits): string`（键排序，`JSON.stringify(sorted, null, 2)`）
- `model-weekly-share-section.tsx`：`export function ModelWeeklyShareSection({ defaultValues, logConsumeEnabled }: { defaultValues: { ModelWeeklyShareEnabled: boolean; ModelWeeklyShareLimits: string; ModelWeeklyShareWarnPercent: number }; logConsumeEnabled: boolean })`；表单保存只提交与 `defaultValues` 不同的键（与 `rate-limit-section.tsx:106-115` 相同写法），`ModelWeeklyShareLimits` 总是提交 `canonicalWeeklyShareLimitsJson(parseWeeklyShareLimits(value))`；`logConsumeEnabled === false` 时在表单顶部渲染 `<Alert variant='destructive'>` 警告。
- `section-registry.tsx` 区块对象：
  ```tsx
  { id: 'model-weekly-share', titleKey: 'Model Weekly Share',
    build: (settings) => <ModelWeeklyShareSection logConsumeEnabled={settings.LogConsumeEnabled} defaultValues={{ ModelWeeklyShareEnabled: settings.ModelWeeklyShareEnabled, ModelWeeklyShareLimits: settings.ModelWeeklyShareLimits, ModelWeeklyShareWarnPercent: settings.ModelWeeklyShareWarnPercent }} /> }
  ```

- [ ] **Step 1: 写失败的测试** —— 新建测试文件，参照 `__tests__/context-limit-section.test.tsx`（render helper 用 `QueryClientProvider` + `SettingsPageProvider` + `actionsContainer`），`vi.mock('../../api', ...)` 仅 mock `updateSystemOption: vi.fn()`。用例：
  1. 渲染默认 `ModelWeeklyShareLimits: '{\n  "share-model": 60\n}'` → 可视化编辑器表格中可见 `share-model` 与 `60`（按 `screen.getByDisplayValue('share-model')` / 文本 `60`）。
  2. `ModelWeeklyShareLimits` 改为非法 `'{"a":101}'`（通过 JSON 模式切换后编辑 textarea，或对组件直接传非法默认值不合法——用用户交互：点 `JSON Mode`，在 textarea 输入，期望保存按钮 disabled 或出现 `Invalid JSON format or values out of allowed range`）。
  3. 开启状态从 `enabled=false` 改为 `true`、`WarnPercent` 80→70（用 `fireEvent.change`）→ 点 `Save weekly share limits` → `updateSystemOption` 以 `{ key: 'ModelWeeklyShareEnabled', value: 'true' }` 与 `{ key: 'ModelWeeklyShareWarnPercent', value: 70 }`（数字转换按 `useUpdateOption` 的现有提交约定；参考 context-limit 测试对 value 的断言格式）调用，而 `ModelWeeklyShareLimits` 未被调用。
  4. `logConsumeEnabled={false}` → 出现 `Usage logs are disabled` 文案。

- [ ] **Step 2: 运行确认失败** —— `env -C web bun run vitest run src/features/system-settings/request-limits/__tests__/model-weekly-share-section.test.tsx` 期望模块不存在。

- [ ] **Step 3: 实现前端组件**

- `utils`：`isValidWeeklyShareLimits` 解析后用 `Object.entries` 校验键（`k.trim() !== ''`）、`Number.isInteger(v) && v >= 1 && v <= 100`、`len <= 500`；`canonical` 用 `Object.keys(map).sort()`。
- `dialog`：参照 `rate-limit-dialog.tsx`：zod `modelName: z.string().trim().min(1)`、`capPercent: z.number().int().min(1).max(100)`，标题 `Edit model cap` / `Add model cap`，字段标签 `Model`、`Weekly cap (%)`，错误消息 `Model name is required`、`Cap must be an integer between 1 and 100`，保存回调 `onSave({ modelName, capPercent })`。
- `editor`：参照 `rate-limit-visual-editor.tsx`：两张 `Input` 搜索（placeholder `Search model names...`）、按钮 `Add model cap`，`StaticDataTable` 列 `Model`、`Weekly cap (%)`（显示 `${v}%`）、`Actions`（`StaticRowActions` 传 `Edit`/`Delete`/`Open menu`，删除直接改 JSON）；空态 `No model caps configured. Click "Add model cap" to get started.` / 搜索空态 `No models match your search`；保存时更新/重命名/删除键并产出 `canonicalWeeklyShareLimitsJson`；重命名用现有 `rate-limit` 同样的 `delete parsed[旧键]` 方式。
- `section`：`SettingsSection title={t('Model Weekly Share')}`；`SettingsPageFormActions saveLabel='Save weekly share limits' isSaving={updateOption.isPending}`；`SettingsSwitchItem` 开关 `Enable weekly model share limits`，描述 `Limits how much of a user's quota one model may consume within a calendar week (Monday 00:00, server time). Requests over the cap are rejected and asked to switch models.`；数字输入 `Warn threshold (% of cap)`（min 1, max 99，`Number(e.target.value) || 0`），描述 `Reject the first tool-bearing request at or above this share of the cap to remind the user to compact context.`；上限编辑区标签 `Model share caps`，顶部提示 `Model name must match the model name shown in usage logs. Models not listed are unlimited (100%).`，`JSON Mode`/`Visual Mode` 切换与 `JsonCodeEditor`（同 `rate-limit-section.tsx:243-319`）；表单校验 `ModelWeeklyShareWarnPercent: z.number().int().min(1).max(99)`、`ModelWeeklyShareLimits.refine(isValidWeeklyShareLimits, { message: t('Invalid JSON format or values out of allowed range') })`；警告 Alert 文案 `Usage logs are disabled, so weekly share limits will not take effect.`（`AlertTitle`）+ `Turn on Log Consume in the log settings.`（`AlertDescription`）。
- `onSubmit`：计算差异时把数字/布尔/字符串统一交给 `useUpdateOption`；`const normalized = { ...values, ModelWeeklyShareLimits: canonicalWeeklyShareLimitsJson(parseWeeklyShareLimits(values.ModelWeeklyShareLimits)) }`，比较 `normalized[k] !== defaultValues[k]`（`ModelWeeklyShareLimits` 与默认值比较用规范化后的默认值以免误提交），只提交变化键。

- [ ] **Step 4: 类型检查、lint、测试**

`env -C web ./node_modules/.bin/tsgo -b`（0 错误）；`env -C web ./node_modules/.bin/oxlint -c .oxlintrc.json src/features/system-settings/request-limits/model-weekly-share-section.tsx src/features/system-settings/request-limits/model-weekly-share-editor.tsx src/features/system-settings/request-limits/model-weekly-share-dialog.tsx src/features/system-settings/request-limits/model-weekly-share-utils.ts src/features/system-settings/security/section-registry.tsx src/features/system-settings/security/index.tsx src/features/system-settings/types.ts`（新增文件 0 error）；`env -C web bun run vitest run src/features/system-settings/request-limits/__tests__/model-weekly-share-section.test.tsx` PASS。

- [ ] **Step 5: i18n 同步并补中文**

先把本任务组件用到的全部英文键写入 `web/src/i18n/locales/en.json`（键按现有文件字母/既有顺序插入，值同键），键清单：
`Model Weekly Share`、`Enable weekly model share limits`、`Warn threshold (% of cap)`、`Model share caps`、`Add model cap`、`Edit model cap`、`Search model names...`、`No models match your search`、`No model caps configured. Click "Add model cap" to get started.`、`Weekly cap (%)`、`Model is required` 对应实际用 `Model name is required`、`Cap must be an integer between 1 and 100`、`Save weekly share limits`、`Model name must match the model name shown in usage logs. Models not listed are unlimited (100%).`、`Limits how much of a user's quota one model may consume within a calendar week (Monday 00:00, server time). Requests over the cap are rejected and asked to switch models.`、`Reject the first tool-bearing request at or above this share of the cap to remind the user to compact context.`、`Usage logs are disabled, so weekly share limits will not take effect.`、`Turn on Log Consume in the log settings.`、`Invalid JSON format or values out of allowed range`（如已存在复用现有键）。
然后 `env -C web node scripts/sync-i18n.mjs`；再把 `zh.json` 中新增键补成中文（`Model Weekly Share`→`模型单周占比`、`Enable weekly model share limits`→`启用模型单周占比限制` 等逐键翻译；`zh-TW.json` 同理，其余语言保留 sync 填充的英文）。`git diff` 检查七个 locale 文件只有新增键与顺序变化。

- [ ] **Step 6: 提交**

```bash
git add web/src/features/system-settings web/src/i18n/locales
git commit -m "feat: add model weekly share console settings"
```

---

## 收尾验证（不属于单个任务）

- `GOWORK=off go build ./setting/ ./model/ ./service/ ./middleware/ ./relay/ ./relay/helper/ ./i18n/ ./controller/`，`GOWORK=off go vet ./setting/ ./model/ ./service/ ./middleware/ ./relay/ ./relay/helper/ ./i18n/`。
- `GOWORK=off go test ./setting/ -run WeeklyShare -v`（若有旧测试运行较慢可只跑相关）、`GOWORK=off go test ./model/ -run TestValidateOptionValue -v`、`GOWORK=off go test ./service/ -run WeeklyShare -v`、`GOWORK=off go test ./i18n/ -v`、`GOWORK=off go test ./middleware/ -run TestDistributeModelWeeklyShare -v`、`GOWORK=off go test ./relay/ -run 'Test(CheckResponsesWSModelWeeklyShare|CheckResponsesWSModelAccess)' -v`。
- PostgreSQL 聚合验证（可选，需 `TEST_POSTGRES_DSN`）：按 `model/channel_priority_test.go:58-101` 的 `TEST_POSTGRES_DSN` 模式在 `service/model_weekly_share_test.go` 加一个 `TestModelWeeklyShareQueriesPostgres`（表名前缀 `weekly_share_test_`，迁移 `Log, UserSubscription`），校验两条查询结果；仓库只有 PG 现网，不跑 MySQL。没有 DSN 时 `t.Skip`，汇报里写明未跑。
- 前端：`env -C web ./node_modules/.bin/tsgo -b`；`env -C web bun run vitest run src/features/system-settings/request-limits/__tests__/model-weekly-share-section.test.tsx`。
- 实机（Comet Verify 或构建后）：用 Claude Code 指向本地网关，配置一个低上限，验证提醒报错立刻显示且无自动重试、`/compact` 后可用、超限报错提示换模型；若 403 被重试，记录并按设计第 8 节更换状态码。

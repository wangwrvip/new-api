# Outcome

网关管理员可在控制台「模型」页面（渠道下面的 Models）的模型配置中，为每个模型设置「每周额度占比 (%)」。每个用户在某个模型上，本周消费金额不得超过「自己生效订阅套餐额度 × 该模型占比」。超过上限的请求返回 403 并提示切换其他模型，下周自动恢复；达到提醒线时，拒绝接下来的第一个带工具定义的请求一次，提醒用户先压缩上下文。没有生效订阅套餐的用户不受影响；未启用或模型未设占比时网关行为与现状一致。

# Scope

- 控制台「模型」页面（`/models/metadata`）的编辑模型抽屉新增「每周额度占比 (%)」字段（0–100 整数，100 或 0 为不限用，默认 100），随模型配置保存到 `models` 表新列 `weekly_share_percent`；创建与更新模型时校验范围。
- 「系统设置 → 安全」保留「Model Weekly Share」区块，仅含总开关 `ModelWeeklyShareEnabled`（默认关）与提醒线 `ModelWeeklyShareWarnPercent`（1–99，默认 80）；不再有按模型的 JSON 列表设置项，也不再有按用户或个人钱包的配置。
- 占比读取：请求的计费模型名（`helper.ResolveBillingModelName`）按模型元数据匹配规则（精确优先，其次前缀/后缀/包含）解析到模型记录，取其 `weekly_share_percent`；未匹配记录、值为 0 或 100 时不检查。
- 额度 Q：该用户所有生效订阅（`status = active` 且 `end_time > now`）的 `amount_total` 之和；没有生效订阅的用户不受限制；`Q <= 0`（如不限量套餐）放行。
- 消费金额 S：该用户本周起在计费模型名上的消费日志 `quota` 合计。
- 规则与状态机：`normal` / `warned` / `blocked`；比较全部用整数。硬停 `S*100 > P*Q`；提醒线及以上 `S*100*100 >= P*W*Q`；提醒只拒绝「主循环请求」（请求体带非空 `tools`），每次从下方跨过提醒线只提醒一次；`blocked` 在占用率低于提醒线（含额度 Q 增大）后恢复，下周随自然周切换自动恢复。
- 入口：HTTP `Distribute()`（紧跟令牌模型权限检查）与 Responses WebSocket 的 `runCall`（紧跟 `checkResponsesWSModelAccess`），共用 `service.DecideModelWeeklyShare`。
- 报错：HTTP/WS 状态 403，错误码 `model_weekly_share_exceeded` / `model_weekly_share_warning`；后端文案 `weekly_share.exceeded` / `weekly_share.warning` 三语言（zh-CN 精确文本见设计文档第 8 节）。
- 实施计划：`docs/superpowers/plans/2026-12-24-model-weekly-usage-share.md`（实现前按本 brief 与完整目标规格修订）；设计文档：`docs/superpowers/specs/2026-12-24-model-weekly-usage-share-design.md`（同上修订）。

## 目录结构

### 新建

- `setting/model_weekly_share.go` — 总开关与提醒线两个设置及其校验、读写。
- `model/model_weekly_share.go` — 本周各模型消费合计、生效订阅额度合计两条 GORM 查询，以及模型元数据占比缓存解析。
- `service/model_weekly_share.go` — 周窗口、缓存、状态机、主循环请求判断、报错文案。
- `service/model_weekly_share_test.go` — 上述逻辑的唯一新增后端测试文件。
- `web/src/features/system-settings/request-limits/model-weekly-share-section.tsx` — 「安全」中的开关与提醒线表单。
- `web/src/features/system-settings/request-limits/__tests__/model-weekly-share-section.test.tsx` — 该区块组件测试。

### 修改

- `model/model_meta.go` — `Model` 结构体加 `WeeklySharePercent` 列，创建/更新持久化该列。
- `controller/model_meta.go` — 创建与更新模型时校验占比范围；`controller/model_management_test.go` — 校验用例。
- `model/option.go` — 注册与更新两个设置项；`model/option_auto_group_test.go` — 校验用例。
- `relay/helper/price.go` — `resolveBillingModelName` 导出为 `ResolveBillingModelName`。
- `middleware/distributor.go` — `Distribute()` 中加入占比检查；`middleware/distributor_test.go` — 入口用例。
- `relay/responses_websocket.go` — `runCall` 中加入占比检查；`relay/responses_websocket_test.go` — 入口用例。
- `i18n/keys.go`、`i18n/locales/{en,zh-CN,zh-TW}.yaml` — 新增两个消息键。
- `web/src/features/models/lib/model-form.ts` — 表单 schema、默认值与保存载荷加入占比字段。
- `web/src/features/models/components/drawers/model-mutate-drawer.tsx` — 编辑模型抽屉新增占比输入框；`web/src/features/models/__tests__/metadata-editing.test.tsx` — 交互用例。
- `web/src/features/models/types.ts` — `Model` 类型加 `weekly_share_percent`。
- `web/src/features/system-settings/types.ts`、`security/index.tsx`、`security/section-registry.tsx` — 区块接入。
- `web/src/i18n/locales/*.json` — 新增文案键并同步七个语言。

### 删除

无

### 明确不建

- 按用户的个人占比配置 — 用户明确要求不针对单个用户配置。
- 「安全」里的按模型 JSON 上限列表 — 占比改在模型配置页维护。
- 自动模型映射或渠道切换 — 不替用户改请求模型。
- 新数据库表 — 占比列放 `models` 表，用量与额度取既有消费日志与订阅。

# Non-goals

- 不自动把请求转发给其他模型。
- 不覆盖异步任务入口（`/v1/tasks` 等），其用量仍计入总量。
- 不做按用户、分组、令牌的差异化上限；不支持在占比配置中使用通配符（沿用模型元数据已有的匹配规则）。
- 不区分管理员与普通用户，规则对所有用户一视同仁。
- 不支持 gizmo 类模型（日志中记为 `gpt-4-gizmo-*` 通配名）。
- 不做多次提醒；硬停时不豁免压缩请求。
- 纯钱包余额用户不受限制，不按钱包余额计算额度。

# Acceptance examples

- 模型 `share-model` 在模型记录中配置占比 60%，用户有生效订阅 `amount_total=100000`，本周该模型消费 60001 时，请求 `share-model` 返回 403、错误码 `model_weekly_share_exceeded`，提示含模型名与 `60%`，请求不进入下游处理也不扣费。
- 同一用户本周该模型消费 60000（恰好 60%，未超过上限）时，带非空 `tools` 的请求被拒绝一次并返回 `model_weekly_share_warning`，提示先压缩上下文；随后再次请求成功，不再提醒。
- 占比达到提醒线（60%×80%=48%，即消费 48000）但未超过上限时，无 `tools` 或 `tools` 为空数组的请求直接放行且不消耗提醒；之后第一个带非空 `tools` 的请求才被提醒一次。
- 没有生效订阅套餐的用户即使该模型配置了占比也直接放行；已处于 `blocked` 的用户新增生效订阅使额度 Q 增大、占用率低于提醒线后，请求恢复放行并回到 `normal`。
- 请求模型名带修饰后缀（如 `share-model@thinking:on`）解析到与消费日志一致的计费名 `share-model`，按该模型记录的占比判断并共用本周消费；未配置占比、占比为 0 或 100 的模型不检查。
- 生效订阅的 `amount_total = 0` 导致 `Q <= 0` 时直接放行，不做除零或拦截。
- 功能未启用、消费日志关闭或日志库查询出错时放行（查询出错另写服务器日志），网关行为与现状一致。
- Responses WebSocket 入口的 `response.create` 与 HTTP 入口判断一致：达到上限或提醒条件时返回 403 且错误不可重试，未进入计费准备。
- 在控制台「模型」页面编辑模型可设置并保存「每周额度占比 (%)」，保存后下一次请求按新值判断，创建与更新时拒绝小于 0 或大于 100 的值；「系统设置 → 安全」区块可开关总开关与提醒线，消费日志关闭时显示不会生效的警告。
- 多个主循环请求并发同时跨过提醒线时，只有一个得到提醒拒绝。

# Constraints and invariants

- 规则与项目约定以 `AGENTS.md` 为准：根模块 JSON 编解码只用 `common.*` 封装；测试用 testify 且新增后端测试文件只允许一个（`service/model_weekly_share_test.go`）；后端客户端文案走 `i18n/keys.go` 与三个 yaml（键集合一致）；前端文案以英文原串为键并同步七个语言文件。
- 本功能读取消费日志 `quota`，属于触及计费：实现前须完整阅读 `.agents/rules/billing.md`；本功能不计算费用，比例比较全部使用整数（必要时 `math/big` 防止乘法溢出）。
- 数据库代码使用 GORM 通用写法；现有 `models` 表新增一列，需 `AutoMigrate` 自动迁移；只按 PostgreSQL 现网方向正确，不声明 MySQL 三库兼容。
- 报错状态码 403 且编码工具不得自动重试；实现后用 Claude Code 实测，若 403 被重试则按设计第 8 节更换状态码。
- 只有功能启用且模型占比在 1–99 时，请求才读缓存、查日志库与订阅表；缓存约 60 秒刷新（`pkg/cachex.HybridCache`），可接受约 1 分钟滞后。
- 目录结构指定的模块之外不新增实现文件；`docs/` 下除本 change 与现有设计/计划文档外不新增文件。

# Decisions

- 占比配置位置：模型配置页（渠道下面的 Models，`/models/metadata`）的模型编辑抽屉，存 `models.weekly_share_percent`（0–100，100 或 0 表示不限用，默认 100）；不再在「安全」里维护按模型的 JSON 列表。
- 全局开关与提醒线仍在「系统设置 → 安全」的「Model Weekly Share」区块：`ModelWeeklyShareEnabled`（默认关）、`ModelWeeklyShareWarnPercent`（1–99，默认 80）。
- 计量单位：消费金额（quota 单位，`logs.quota`），不按 token 或请求次数。
- 分母 Q：该用户全部生效订阅的 `amount_total` 之和；没有生效订阅的用户不受限制；`Q <= 0` 放行；不按钱包余额计算。
- 周：自然周，服务器本地时区周一 00:00 起（参照 `model/usage_report_window.go:28`）。
- 提醒：方案 A（到提醒线时停一次）；提醒线默认 80% 且兼作恢复线；每次从下方跨过提醒线只提醒一次；只拒绝带非空 `tools` 的主循环请求。
- 报错：403 + 专用错误码；文案为设计文档第 8 节的简体中文精确文本及其英文、繁体译文。
- 聚合键与占比查找键：消费日志记录的模型名，即 `helper.ResolveBillingModelName` 解析后的计费名；模型记录按既有元数据匹配规则（精确优先，其次前缀/后缀/包含）解析。
- 两个入口：HTTP `Distribute()` 与 Responses WebSocket `runCall`，判断逻辑共用 `service.DecideModelWeeklyShare`。
- 规则对所有用户生效，管理员也受约束。

# Open questions

无。

# Verification expectations

- Go 单元测试：模型占比字段保存与范围校验、状态机表驱动、Q 取数（订阅合计）、无订阅放行、并发提醒只一次、主循环请求判断、文案渲染；`Distribute()` 级别 403 与提示、后缀模型名与元数据匹配、后台请求不消耗提醒、未配置/未启用放行；WebSocket 入口同样覆盖。
- i18n 语言一致性测试覆盖新增两个键。
- 前端：模型编辑抽屉占比用例、安全区块组件测试、tsgo 类型检查、所涉文件 oxlint、七个语言文件同步。
- 实机：Claude Code 连本地网关触发提醒与硬停，确认报错立刻显示无自动重试，`/compact` 后可用。
- PostgreSQL 聚合查询验证（若本机有 `TEST_POSTGRES_DSN` 则执行，否则如实记录跳过）。

# 模型单周使用占比限制：设计

- 状态：已确认（随 Shape 修订）
- 日期：2026-12-24
- 范围：new-api 根模块（后端 + 控制台）；不涉及 `relaykit/`、`tokenkit/`

## 1. 背景与意图

网关上游有两个套餐，各带一批不重合的模型。放任不管时，用量会集中在热门模型所在的套餐上：一边提前用完，另一边基本闲置。

管理员给热门模型设一个上限：**每个用户、每周，该模型上的消费金额不得超过「自己生效订阅套餐额度 × 该模型占比」**。到了上限，网关拒绝这个模型的请求，并提示用户换用其他模型。

用户主要在 Claude Code 等 AI 编码工具里使用这些模型。带着很长的上下文换到另一个模型后，压缩上下文（compact）容易失败，所以需要在**接近上限时提前提醒**用户：趁当前模型还能用，先压缩上下文，再切换。

## 2. 目标

- 每个模型在控制台「模型」页面（渠道下面的 Models，`/models/metadata`）的编辑抽屉中配置「每周额度占比 (%)」，存 `models.weekly_share_percent`（0–100 整数，100 或 0 表示不限用，默认 100）。
- 按用户、按自然周，统计每个模型的消费金额（消费日志 `quota`，不按 token 或请求次数）占该用户生效订阅额度之和的比例。
- 占比超过上限：该模型的请求一律被拒绝，报错提示换模型；进入下一周自动恢复。
- 占比接近上限：拒绝接下来的第一个主循环请求一次，报错提醒用户先压缩上下文；之后照常放行，直到真的到上限。
- 在控制台配置，保存后立即生效；未启用或模型未配占比时网关行为与现在一致。

## 3. 非目标

- 不自动把请求转给别的模型：不做模型映射，不改渠道选择。
- 不在模型回复里插入文字，不发站外推送。
- 不做控制台的「本周占比」展示页（以后可以作为补充）。
- 不做按用户、按分组、按令牌的差异化上限；不支持在占比配置中写通配符。
- 不拦截异步任务入口（`router/task-router.go` 的 `/v1/tasks` 等）与 Midjourney 提交入口（`/mj/submit/*`、`/mj/insight-face/swap`、`/:mode/mj/...`）。这些请求不经过本检查，它们的用量照常计入总量。
- 不区分管理员与普通用户，规则对所有用户一视同仁。
- 不支持 gizmo 类模型：它们在消费日志里被改写成 `gpt-4-gizmo-*` 这样的通配名，没法按单个模型统计。
- 纯钱包余额用户不受限制，不按钱包余额计算额度。

## 4. 反目标（做到了也算失败）

- 被拒绝的请求产生了扣费，或者打到了上游。
- 消费日志关闭或日志库查询出错时把用户误拦。这种情况应当放行并留下日志。
- 未启用时，给请求增加数据库查询。
- 刚到提醒线附近时反复「放行一个、拒绝一个」。
- 留下一个不明显的新入口：换一条连接方式就能绕过限制。

## 5. 约束

- 项目规则以 `AGENTS.md` 为准（JSON 封装、测试质量、i18n、前端复用现有组件等）。
- 本功能读取消费日志 `quota`，按 `AGENTS.md` 的定义属于触及计费：实现前必须完整阅读 `.agents/rules/billing.md`。本功能不计算任何费用，比例比较全部用整数运算（`math/big` 防溢出）。
- 数据库代码用 GORM 通用写法。`models` 表新增一列，由 `AutoMigrate` 迁移；验证只跑 PostgreSQL（owner 的裁决），汇报时不写「三库兼容」。
- 返回给 AI 客户端的报错文案走后端 i18n：`i18n/keys.go` 和 `i18n/locales/{en,zh-CN,zh-TW}.yaml`。控制台文案以英文原文为键，七个语言文件同步。
- 前端改动前必须读 `web/AGENTS.md`。
- 测试用 testify；优先扩展既有测试文件，新增后端测试文件至多一个（`service/model_weekly_share_test.go`）。
- 除本文档外不在 `docs/` 下新增文件。
- 实现必须在 Comet change 的 Build 阶段进行（仓库有写入门禁）。

## 6. 方案比较

三条路共用同一套核心：在 `Distribute()` 现有的「令牌模型权限」检查（`middleware/distributor.go:57`）旁边加一道占比检查。这时用户和模型都已确定，还没选渠道、也没扣费。区别只在「接近上限时的提醒怎么送到用户面前」。

| 方案 | 做法 | 代价 |
|---|---|---|
| **A. 到提醒线时停一次**（选定） | 跨过提醒线后，拒绝接下来的第一个主循环请求，报错里写明原因；之后照常放行 | 每次跨线打断一个回合；没人守着时，自动任务会停在这里 |
| B. 回复末尾带一句 | 不打断请求，在模型回复最后追加一行提醒 | 要改写每种协议的流式和非流式响应；那一行看起来像模型自己说的话并留在对话历史里；可能搅乱编码工具的后台小请求；支持的工具越多，要维护的地方越多 |
| C. 站外推送 + 控制台页面 | 走现有的用户通知（`service/user_notify.go:68`）推一条，控制台加展示页 | 不在工具里，埋头写代码时容易错过；每个用户要先配好通知渠道 |

选 A 的理由：提醒的意义是在到上限之前被用户看到。报错是编码工具一定会显示的信息通道，哪种工具、哪种协议都适用，代码也最少，而且和到上限时的拒绝走同一条路。停下来的这一下，正好是用户本来就要停下来压缩的时候。

计量口径：

- **按消费金额（quota 单位），不按 token，也不按请求次数**：token 数不反映套餐被消耗的多少，一次长上下文请求能顶几十次短对话。
- **分母是用户全部生效订阅的 `amount_total` 之和**，不再有个人钱包快照、起算量等概念；无生效订阅的用户放行。
- **按模型配置，不按用户配置**：管理员要求占比配在模型配置页，每个用户按自己的套餐额度 × 同一模型占比执行。

## 7. 规则

### 7.1 定义

- **周**：自然周，周一开始，按服务器本地时区的 0 点计算。
- **S**：该用户本周在该模型上的消费金额（消费日志中该模型的 `quota` 合计，只统计消费类型日志行）。
- **Q**：该用户所有生效订阅（`status = active` 且 `end_time > now`）的 `amount_total` 之和；没有生效订阅的用户不受限制；`Q <= 0`（如不限量套餐）放行。
- **P**：该模型的 `weekly_share_percent`；`P = 0`、`P = 100` 或未配置的模型不检查。
- **占比** = S / Q。
- **占用率 o** = S / (P × Q) × 100，表示用自己的上限衡量的消耗程度。
- **W**：提醒线（设置项），是上限的百分比，默认 80。

占比与模型的绑定：请求模型名先经 `helper.ResolveBillingModelName` 换算成与消费日志一致的计费模型名，再按模型元数据既有匹配规则（精确名优先，其次前缀、后缀、包含规则）找到模型记录，取 `weekly_share_percent`。绝大多数情况下和请求里的名字相同；带修饰后缀的请求会被记成去掉后缀的名字。

### 7.2 状态机

每个（用户, 模型, 周）有一个状态，取值 `normal`、`warned`、`blocked`。每次请求按下面的顺序判断：

| 当前状态 | 条件 | 动作 |
|---|---|---|
| `normal` | o > 100% | 转 `blocked`，拒绝（硬停） |
| `normal` | o ≥ W% | 转 `warned`，拒绝这一次（提醒） |
| `normal` | 其他 | 放行 |
| `warned` | o > 100% | 转 `blocked`，拒绝（硬停） |
| `warned` | o < W% | 转 `normal`，放行 |
| `warned` | 其他 | 放行 |
| `blocked` | o < W% | 转 `normal`，放行（恢复） |
| `blocked` | 其他 | 拒绝（硬停） |

两点说明：

- **提醒只拒绝「主循环请求」**，也就是请求体里带非空 `tools` 数组的请求。编码工具的后台小请求（起标题、分类等）没有工具定义，拦了用户也看不见，所以直接放行，状态不变，等主循环请求来了再提醒。
- **硬停拒绝所有请求**，包括后台小请求。

`blocked` 要等占用率回落到提醒线以下才恢复。否则在临界点上会反复「放行一个、拒绝一个」。实际情况下金额只增不减，被拦后通常到下周恢复；只有 Q 变大（如用户新增生效订阅）时才会在中途恢复。

比较一律用整数：硬停当 `S × 100 > P × Q`；在提醒线及以上当 `S × 100 × 100 ≥ P × W × Q`；在提醒线以下当 `S × 100 × 100 < P × W × Q`。

### 7.3 例子

设模型 A 的 `weekly_share_percent` 为 60%、提醒线 80%。用户有生效订阅总额 100000：

| A 的本周消费 S | 发生什么 | 提示里的占比 |
|---|---|---|
| 0 – 48000 | 正常 | — |
| 到 48000 | 提醒一次：先压缩上下文 | 48.0% |
| 48000 – 60000 | 正常 | — |
| 超过 60000 | 硬停：请换模型 | 60.0% |
| 用户改用别的模型 | A 一直拒绝到下周 | — |
| 下周开始 | A 恢复，提醒重新就位 | — |

### 7.4 考虑过但不做

- **硬停时豁免压缩请求**：网关没法可靠识别各种编码工具的压缩请求。Codex 的 `/v1/responses/compact` 可以按路径认出来，Claude Code 的压缩是普通请求。靠提前提醒解决这个问题。
- **多次提醒**（例如 80%、90%、95% 各提醒一次）：每多一次提醒就多打断一个回合。每次从下方跨过提醒线只提醒一次。

## 8. 报错

- HTTP 入口的报错形式沿用 `abortWithOpenAiMessage`（`middleware/utils.go:14`）。`error.code` 两种：硬停 `model_weekly_share_exceeded`，提醒 `model_weekly_share_warning`。
- 状态码用 403，和现有的「该令牌无权访问模型」一致（`middleware/distributor.go:71`）。不用 429，因为编码工具遇到 429 会自动重试。
- **构建时必须实测**：用 Claude Code 连本地网关，分别触发提醒和硬停，确认报错立刻出现、没有触发自动重试。如果 403 也被重试，换一个不会被重试的状态码。
- 文案（简体中文如下；英文、繁体由实现者翻译，已写入三个 yaml）：
  - 硬停：`模型 {{.Model}} 本周已消费 {{.Spent}}，占你额度的 {{.Share}}%（上限 {{.Cap}}%）。请切换到其他模型，下周恢复。`
  - 提醒：`模型 {{.Model}} 本周已消费 {{.Spent}}，占你额度的 {{.Share}}%，接近上限 {{.Cap}}%。请先压缩上下文（例如执行 /compact），再继续使用或切换模型。`
  - `Share` 是 S / Q，保留一位小数；`Spent` 用 `logger.FormatQuota(int(S))`。
- 被拒绝的请求不扣费、不访问上游。服务器日志沿用现有辅助函数的记录。

## 9. 设置项

模型配置页（`/models/metadata` 编辑模型抽屉）：

| 字段 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `weekly_share_percent` | 整数 0–100 | 100 | 各模型的每周额度占比；0 或 100 不限用 |

- 创建与更新模型时校验范围，拒绝时返回错误且不改变已有记录。
- 「系统设置 → 安全」区块「Model Weekly Share」：

| 键 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `ModelWeeklyShareEnabled` | 布尔 | `false` | 总开关 |
| `ModelWeeklyShareWarnPercent` | 整数 | `80` | 提醒线，取上限的 1–99% |

- 保存时校验：提醒线 1–99；接入方式参照 `ModelRequestRateLimitGroup`：`model/option.go` 里注册和更新，`controller/option.go` 里校验。
- 修改立即生效：下一次请求就按新值判断。
- 控制台区块排「Rate Limiting」之后；上限列表不再放在这里，改为模型配置页的字段。
- 消费日志关闭时（`LogConsumeEnabled = false`），安全区块显示警告：限制不会生效。

## 10. 用量从哪里来

- 数据源是消费日志 `logs` 表（结构见 `model/log.go:58`），只取 `type` 为消费类型的行，按 `model_name` 分组求和 `quota`。
- 条件是 `user_id` 等于当前用户、`created_at` 不早于本周一 0 点。
- **聚合键是消费日志里记录的模型名**，等于 `helper.ResolveBillingModelName` 解析后的计费模型名。请求进来时用同一个解析函数换算，再查模型占比，保证「配置的键」「统计的键」「拦截的对象」是同一个名字。
- 前提：消费日志开启；日志保留期不少于 7 天。

## 11. 额度 Q 的取数

- 查该用户 `status = active` 且 `end_time > now` 的订阅，把 `amount_total` 求和，同时得到是否有生效订阅。
- 没有生效订阅 → 放行；`Q <= 0` → 放行。
- 不读钱包余额。

## 12. 缓存与状态

- 每个用户本周的聚合结果（各模型消费合计、Q）缓存约 60 秒，用 `pkg/cachex.HybridCache`；键是用户 id 加本周起点时间戳，进入下一周自然是新的键。
- 模型 `weekly_share_percent` 缓存约 60 秒（按模型名缓存 `int`），在 `model.RefreshPricing()` 中失效：模型创建、更新、删除、同步后控制器都会调用它，保存新占比后下一次请求即按新值判断。
- 状态机的状态每个（用户, 模型, 周）一条，有效期到本周结束。
- 只有「功能已启用，并且请求的模型配了 1–99 的上限」时，才读缓存、查日志库、查订阅。其他请求没有额外开销。
- 可接受的滞后：约 1 分钟。占比可能小幅超过上限之后才拦，这是预期的。
- 日志库查询失败，或消费日志关闭：放行，并写一条服务器日志。

## 13. 检查位置

两个入口，都是紧随各自的模型权限检查之后。这时用户和模型都已确定，还没选渠道、没扣费。

- **HTTP 入口**：`middleware/distributor.go` 的 `Distribute()`，紧跟令牌模型权限检查；固定渠道（pinned）的请求也检查；异步任务提交请求（`relay_mode == RelayModeVideoSubmit`，或已标记 `resolved_task_model` / `task_request` / `task_plugin_key` / `expected_task_plugin_key`）与 Midjourney 提交类 `relay_mode`（`RelayModeMidjourneyImagine`、`RelayModeMidjourneyDescribe`、`RelayModeMidjourneyBlend`、`RelayModeMidjourneyChange`、`RelayModeMidjourneySimpleChange`、`RelayModeMidjourneyAction`、`RelayModeMidjourneyModal`、`RelayModeMidjourneyShorten`、`RelayModeSwapFace`、`RelayModeMidjourneyUpload`、`RelayModeMidjourneyVideo`、`RelayModeMidjourneyEdits`，覆盖 `/mj/submit/*`、`/mj/insight-face/swap`、`/:mode/mj/...`）豁免，其消费仍计入 S。
- **Responses 的 WebSocket 入口**：`GET /v1/responses` 不经过 `Distribute()`，每个 `response.create` 事件在 `relay/responses_websocket.go` 的 `runCall` 中先调 `checkResponsesWSModelAccess`，再调 `checkResponsesWSModelWeeklyShare`。报错走该入口现有的错误渲染方式（403，`ErrOptionWithSkipRetry`）。

判断逻辑是同一份代码，两个入口都调用 `service.DecideModelWeeklyShare`。

## 14. 实现结构

- `setting/model_weekly_share.go`：`GetModelWeeklyShareEnabled` / `SetModelWeeklyShareEnabled`、`GetModelWeeklyShareWarnPercent` / `CheckModelWeeklyShareWarnPercent` / `UpdateModelWeeklyShareWarnPercent`。
- `model/model_weekly_share.go`：`GetModelWeeklyShareSpentSince`、`GetUserActiveSubscriptionTotalAmount`、`GetModelWeeklyShareCap`（复用 `resolveModelMetadata` 并缓存）、`InvalidateModelWeeklyShareCapCache`；`model.WeeklySharePercent` 列默认 100。
- `model/model_meta.go`：`Model.WeeklySharePercent` 列（gorm `default:100`；0 也视作不限用），`ValidateWeeklySharePercent`。
- `service/model_weekly_share.go`：`WeekStartUnix`、`DecideModelWeeklyShare`、`evaluateWeeklyShareState`、`ModelWeeklyShareMainLoopRequest`、`ModelWeeklyShareMessage`、`ResetModelWeeklyShareCaches`。
- `relay/helper/price.go`：`ResolveBillingModelName`（原 `resolveBillingModelName` 导出）。
- 控制台：`web/src/features/models/lib/model-form.ts`、`model-mutate-drawer.tsx`、`types.ts`；`web/src/features/system-settings/request-limits/model-weekly-share-section.tsx`、`security/section-registry.tsx`、`security/index.tsx`、`types.ts`。

## 15. 验证

- 状态机表驱动测试（`service/model_weekly_share_test.go`）：三个状态、提醒线、上限、上限 100、Q<=0、并发只提醒一次。
- 查询测试：`GetModelWeeklyShareSpentSince`、`GetUserActiveSubscriptionTotalAmount`。
- `Distribute()` 级别测试（`middleware/distributor_test.go`）：403 与错误码、恰好上限提醒一次、后台请求不消耗提醒、未配置/未启用放行、带后缀模型名按计费名匹配。
- WebSocket 入口测试（`relay/responses_websocket_test.go`）：达到上限与提醒的 403 及不可重试。
- 模型元数据校验测试（`controller/model_management_test.go`）：创建与更新拒绝越界值、保存生效；缓存先预热后保存新值，下一次 `GetModelWeeklyShareCap` 读到新值。
- i18n `TestLocalesRenderEveryKey` 覆盖新增两个键。
- 前端：`metadata-editing.test.tsx` 模型占比保存、`model-weekly-share-section.test.tsx` 区块测试、tsgo、oxlint、七语言同步。
- PostgreSQL 聚合查询验证：本机未配置 `TEST_POSTGRES_DSN`，跳过并如实记录。
- 实机：Claude Code 连本地网关触发提醒与硬停（待要验证时执行）。

## 16. 设计者替你做的裁定

1. 按消费金额（额度单位）计量，不按 token，也不按请求次数。
2. 分母 Q = 该用户全部生效订阅的 `amount_total` 之和；无订阅用户不受限；`Q <= 0` 放行；不读钱包。
3. 占比配在模型记录上（`models.weekly_share_percent`），100 或 0 不限用。
4. 模型名按计费名解析 + 模型元数据既有匹配规则（精确优先，其次前缀/后缀/包含）找到占比。
5. 周从周一 0 点起算，用服务器时区。
6. 提醒线是上限的 80%，同时兼作恢复线。
7. 提醒只拒绝带非空 `tools` 的请求，每次从下方跨过提醒线只提醒一次。
8. 报错用 403 加专门的错误码。
9. 总开关、提醒线是全局设置，不按用户或分组区分。
10. 规则对所有用户生效，管理员也不例外。
11. 消费日志关闭或日志库出错时放行。
12. 控制台的「本周占比」展示页这次不做。
13. Responses 的 WebSocket 入口也拦截，异步任务入口（含 Midjourney 提交接口）不拦截；固定渠道的请求也检查。`Distribute()` 用 `isTaskSubmissionRequest` 豁免经它到达 `RelayTask`/`RelayTaskPluginEndpoint` 的异步任务提交以及 Midjourney 提交类 `relay_mode`。

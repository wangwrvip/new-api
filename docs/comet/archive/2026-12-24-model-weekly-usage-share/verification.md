---
generated_from_state_version: 16
---

# 验证

## 当前结果

- 结果: **已归档**
- 验证情况: **已完成检查，验证结果已确认**
- 目标周期: 2
- 迭代: 3
- 验证器尝试次数: 1
- 完成时间: 2026-12-24T09:44:36.176Z
- 摘要: 第三轮独立验收 A1–A10 全部通过。Distribute() 的异步任务提交豁免经完整链路复核：/v1/videos、/v1/video/generations、/v1/tasks/:key（含 PrepareTaskPluginSubmit 与任务插件渠道）、任务插件接管的 /v1/images/generations 在超限时放行；普通 chat/messages/responses、未被接管的 images 与 pinned 普通请求在超限时仍 403，未发现误放。A2–A10 的边界、状态机、缓存失效（A9 保存后新值生效）、WebSocket 入口与并发唯一提醒均复核通过；运行了 middleware/service/relay/controller/model/i18n 相关测试、前端 16 用例、tsgo 与 oxlint。主要残余风险是 legacy Midjourney 绘图任务提交未被豁免（按仓库术语不属本次“异步任务入口”，已在 risks 中记录供 owner 裁决）。

## 验收

| 编号 | 结果 | 来源 | 验收项 | 原因 |
| --- | --- | --- | --- | --- |
| A1 | passed | brief.md | 模型 `share-model` 在模型记录中配置占比 60%，用户有生效订阅 `amount_total=100000`，本周该模型消费 60001 时，请求 `share-model` 返回 403、错误码 `model_weekly_share_exceeded`，提示含模型名与 `60%`，请求不进入下游处理也不扣费。 | 普通请求 share-model（占比 60%、Q=100000、S=60001）在 Distribute() 返回 403，error.code=model_weekly_share_exceeded，提示含模型名与 60%，downstream=0；固定在令牌上的 pinned chat 请求同样 403。异步任务提交豁免已独立复核：/v1/videos、/v1/video/generations、/v1/tasks/:key 完整链路（含 PrepareTaskPluginSubmit 与任务插件渠道）超限时均 200 放行；被任务插件接管的 /v1/images/generations 放行；未被接管的 /v1/images/generations 与普通 POST /v1/responses、/v1/messages、/v1/chat/completions 仍 403，未发现误放。唯一残余风险见 risks[0]（Midjourney /mj/submit/* 异步绘图任务未豁免）。 |
| A2 | passed | brief.md | 同一用户本周该模型消费 60000（恰好 60%，未超过上限）时，带非空 `tools` 的请求被拒绝一次并返回 `model_weekly_share_warning`，提示先压缩上下文；随后再次请求成功，不再提醒。 | S=60000（恰好 60%，S*100==P*Q 不算超限）时带非空 tools 请求 403 且 code=model_weekly_share_warning、提示含“请先压缩上下文”，downstream=0；再次请求 200 放行且不再提醒。仓库现有测试未覆盖 60000 这一精确边界用例（现有表测试用 48000），已用临时测试独立验证通过。 |
| A3 | passed | brief.md | 占比达到提醒线（60%×80%=48%，即消费 48000）但未超过上限时，无 `tools` 或 `tools` 为空数组的请求直接放行且不消耗提醒；之后第一个带非空 `tools` 的请求才被提醒一次。 | S=48000 达提醒线时，无 tools 与 tools:[] 请求均 200 放行且状态保持 normal；随后第一个带非空 tools 的请求 403 model_weekly_share_warning。ModelWeeklyShareMainLoopRequest 对非空数组返回 true，对缺失/空数组/非数组返回 false，缺失 body 默认按主循环处理。 |
| A4 | passed | brief.md | 没有生效订阅套餐的用户即使该模型配置了占比也直接放行；已处于 `blocked` 的用户新增生效订阅使额度 Q 增大、占用率低于提醒线后，请求恢复放行并回到 `normal`。 | 生效订阅查询仅统计 status=active 且 end_time>now；无生效订阅（含仅过期订阅、钱包余额很大）直接放行。blocked 用户新增生效订阅使 Q 增大、占用率回落至提醒线以下后返回 Allow 且 NextState=normal（TestDecideModelWeeklyShareMidWeekSubscriptionLiftsBlocked）；注：新增订阅后用量缓存约 60 秒刷新，与规格的缓存滞后一致。 |
| A5 | passed | brief.md | 请求模型名带修饰后缀（如 `share-model@thinking:on`）解析到与消费日志一致的计费名 `share-model`，按该模型记录的占比判断并共用本周消费；未配置占比、占比为 0 或 100 的模型不检查。 | 请求名经 helper.ResolveBillingModelName 换算：share-model@thinking:on 命中 share-model 记录并按 share-model 日志累计判断（返回 403）；模型元数据匹配按精确优先、再前缀/后缀/包含，额外验证了全新前缀名 vex-model 命中 vex- 规则；占比 0 或 100 不检查。注意：创建时显式传 weekly_share_percent=0 会因 gorm default:100 落库为 100（与 0 同为不限用语义，更新为 0 则落库 0），见 risks[1]。 |
| A6 | passed | brief.md | 生效订阅的 `amount_total = 0` 导致 `Q <= 0` 时直接放行，不做除零或拦截。 | 生效订阅 amount_total=0 导致 Q<=0 时 getWeeklyShareSpent 返回 ok=false 直接放行，无除零；evaluateWeeklyShareState 与 Decide 测试均覆盖（TestDecideModelWeeklyShareSubscriptionQuotaAndZeroQuota、zero quota allows）。 |
| A7 | passed | brief.md | 功能未启用、消费日志关闭或日志库查询出错时放行（查询出错另写服务器日志），网关行为与现状一致。 | 功能关闭时在查询前返回放行；LogConsumeEnabled=false 在模型/日志查询前放行；LOG_DB=nil 时真实进入查询失败分支，SysError 记录服务器日志后放行（TestDecideModelWeeklyShareAllowsOnLogQueryError，日志输出可见）。 |
| A8 | passed | brief.md | Responses WebSocket 入口的 `response.create` 与 HTTP 入口判断一致：达到上限或提醒条件时返回 403 且错误不可重试，未进入计费准备。 | runCall 在 checkResponsesWSModelAccess 之后、locked channel 恢复与 PrepareRequestBilling/PrepareTieredBilling 之前调用 checkResponsesWSModelWeeklyShare；error 为 403 + model_weekly_share_exceeded/warning + ErrOptionWithSkipRetry，ShouldRetryRelayError 返回 false。TestCheckResponsesWSModelWeeklyShare 独立运行通过（含后台请求不消耗提醒、提醒一次、关闭开关放行）。测试为函数级，未跑完整 WebSocket 往返（见 risks[4]）。 |
| A9 | passed | brief.md | 在控制台「模型」页面编辑模型可设置并保存「每周额度占比 (%)」，保存后下一次请求按新值判断，创建与更新时拒绝小于 0 或大于 100 的值；「系统设置 → 安全」区块可开关总开关与提醒线，消费日志关闭时显示不会生效的警告。 | 模型编辑抽屉新增 Weekly quota share (%) 字段（model-form schema 0–100 整数、默认 100、载荷含 weekly_share_percent）；controller Create/UpdateModelMeta 调用 ValidateWeeklySharePercent 拒绝 -1/101/1000 且不改变已有记录。缓存失效已复核：cap 缓存移入 model 包并由模型创建/更新/删除/同步调用的 model.RefreshPricing() 中 InvalidateModelWeeklyShareCapCache() 清理；controller 测试先预热 60 再保存 45 后读到 45。安全区块有总开关与 1–99 提醒线，LogConsumeEnabled=false 时显示不生效警告，七个前端语言文件均包含新增键。前端两个测试文件 16 用例通过，tsgo 与所涉文件 oxlint 均通过。 |
| A10 | passed | brief.md | 多个主循环请求并发同时跨过提醒线时，只有一个得到提醒拒绝。 | weeklyShareStateUpdateLocks 按状态键哈希加锁，读取-决策-写回串行化；8 并发主循环请求测试仅 1 个 warn（TestDecideModelWeeklyShareWarnsOnceUnderConcurrency 通过）。锁为进程内互斥，多节点共享 Redis 时见 risks[3]。 |

## 检查

| 检查 | 命令 | 工作目录 | 状态 | 退出码 | 耗时 |
| --- | --- | --- | --- | ---: | ---: |
| go-build-vet | -lc export PATH=/usr/local/go/bin:$PATH; GOWORK=off go build ./setting/ ./model/ ./service/ ./middleware/ ./relay/ ./relay/helper/ ./i18n/ ./controller/ && GOWORK=off go vet ./setting/ ./model/ ./service/ ./middleware/ ./relay/ ./relay/helper/ ./i18n/ ./controller/ | . | passed | 0 | 2840 ms |
| go-weekly-share-tests | -lc export PATH=/usr/local/go/bin:$PATH; GOWORK=off go test ./model/ -run TestValidateOptionValue -count=1 && GOWORK=off go test ./service/ -run 'WeeklyShare\|GetModelWeeklyShareSpentSince\|GetUserActiveSubscriptionTotalAmount' -count=1 && GOWORK=off go test ./i18n/ -count=1 | . | passed | 0 | 8053 ms |
| go-entry-tests | -lc export PATH=/usr/local/go/bin:$PATH; GOWORK=off go test ./middleware/ -run TestDistributeModelWeeklyShare -count=1 && GOWORK=off go test ./relay/ -run TestCheckResponsesWSModelWeeklyShare -count=1 && GOWORK=off go test ./controller/ -run 'TestModelManagementDatabaseMatrix/sqlite/metadata_weekly' -count=1 | . | passed | 0 | 9111 ms |

### Builder 报告的证据

以下为 Builder 报告，不等同于 Runtime 检查凭据或独立验收结果。

- go build/vet: passed — GOWORK=off go build+vet affected packages
- weekly share tests: passed — middleware TestDistributeModelWeeklyShare（含豁免/ pinned/前缀）；service weekly share；relay WS；controller metadata_weekly；i18n
- frontend unchanged: passed — 上轮已通过 tsgo/oxlint/vitest16
- 已知限制: PostgreSQL 聚合查询未执行（本机无 TEST_POSTGRES_DSN），只跑 SQLite 单元测试；不声明 MySQL 三库兼容。
- 已知限制: Claude Code 实机连本地网关验证 403 不触发自动重试尚未执行。
- 已知限制: 模型占比按待测试环境当前代码执行，控制台「本周占比」展示页按非目标未做。

## 阻塞项

_无。_

## 风险与跳过的工作

- Midjourney 兼容入口（/mj/submit/*、/mj/insight-face/swap、/:mode/mj/submit/*）创建的是异步绘图任务，但 isTaskSubmissionRequest 仅识别 RelayModeVideoSubmit 与任务插件上下文键，不豁免 relay_mode=RelayModeMidjourney*；临时测试显示当 mj_imagine 在模型记录配置 60% 且本周消费 60001 时，POST /mj/submit/imagine 返回 403 model_weekly_share_exceeded。按仓库术语（README 的“异步任务”= task plugins，CLAUDE.md 异步任务路径为 task-router/channel/task/task_polling，openspec context-token-limit 把异步任务端点定义为 controller.RelayTask 路径，UI 将 Drawing Logs 与 Task Logs 分开）未将 Midjourney 计入本次非目标的“异步任务入口”，故未据此判 A1 失败；若 owner 认为 Midjourney 属于“异步任务入口”，需再补豁免。
- model.Model.WeeklySharePercent 带 gorm default:100，显式创建 weekly_share_percent=0 的模型记录会落库为 100；0 与 100 均表示不限用，行为不受影响，仅存储值不同；更新为 0 可正确落库 0。
- PostgreSQL 聚合查询与 controller 数据库矩阵的 postgres/mysql 分支未执行（本机无 TEST_POSTGRES_DSN/TEST_MYSQL_DSN），仅验证 SQLite；不声明 MySQL 三库兼容。
- A10 并发互斥只在单进程内生效（[64]sync.Mutex 分片）；若管理员部署多节点并共享 Redis，不同进程可能各自得到一次提醒。规格的并发场景测试为单进程。
- A8 的 WebSocket 测试直接调用 checkResponsesWSModelWeeklyShare，未做完整 WebSocket 握手与 response.create 往返；顺序上已确认检查位于计费准备之前。
- UpdateModelMeta 的完整字段更新会写入 weekly_share_percent=0；未携带该字段的旧 API 客户端更新模型会把原占比重置为 0（不限用），不会拦截，但可能无意放宽限制。
- 前端测试为组件级 mock API，未在真实浏览器中验证模型抽屉与安全区块的端到端保存链路；tsgo 与 oxlint 通过。
- relay/responses_websocket.go 中 checkResponsesWSModelAccess 的原有注释块与新增的 checkResponsesWSModelWeeklyShare 注释相邻，前者不再紧贴其函数，属注释整理问题，不影响行为。

## 之前的迭代

| 目标周期 | 迭代 | 尝试 | 结果 | 未解决项 | 摘要 | 完成时间 |
| ---: | ---: | ---: | --- | --- | --- | --- |
| 1 | 0 | 0 | recovery | — | Native confirmed acceptance criteria changed | 2026-12-24T03:41:19.802Z |
| 2 | 1 | 1 | fail | A9 | A1–A8、A10 行为与测试均通过（已运行 service 与 middleware/relay 相关单测、i18n 渲染测试、controller 模型管理矩阵测试及前端两个受影响测试文件，均通过）。A9 不通过：模型 weekly_share_percent 的 60 秒缓存没有在模型创建/更新后失效，保存新占比后的下一次请求仍可能按旧值判断，且现有测试未覆盖「保存后下一次请求按新值判断」这一验收句；同时指出 A7 查询出错测试因夹具未配置模型而实际未触发查询分支等风险。 | 2026-12-24T05:40:54.795Z |
| 2 | 2 | 1 | fail | A1 | 第二轮完整复核 A1–A10：A2–A8、A10 通过；A9 上轮问题已修复并验证（模型占比缓存移入 model 包，RefreshPricing() 中失效，创建/更新/删除/同步后均触发；controller 测试预热 60 后保存 45 读到 45；前端 16 用例、tsgo、所涉文件 oxlint 均通过）。A1 判为失败：硬停 403 与不扣费本身通过，但 Distribute() 中的占比检查未豁免异步任务入口，实测 /v1/tasks/:key、/v1/video/generations、/v1/videos 在超限时同样被 403 拦截，违反 brief/spec 已确认的非目标「不拦截异步任务入口，其消费仍计入 S」。因此 verdict=fail，建议回 Build 在 Distribute() 豁免异步任务提交入口并补充对应测试后重新验收。 | 2026-12-24T06:50:47.873Z |
| 2 | 3 | 1 | pass | — | 第三轮独立验收 A1–A10 全部通过。Distribute() 的异步任务提交豁免经完整链路复核：/v1/videos、/v1/video/generations、/v1/tasks/:key（含 PrepareTaskPluginSubmit 与任务插件渠道）、任务插件接管的 /v1/images/generations 在超限时放行；普通 chat/messages/responses、未被接管的 images 与 pinned 普通请求在超限时仍 403，未发现误放。A2–A10 的边界、状态机、缓存失效（A9 保存后新值生效）、WebSocket 入口与并发唯一提醒均复核通过；运行了 middleware/service/relay/controller/model/i18n 相关测试、前端 16 用例、tsgo 与 oxlint。主要残余风险是 legacy Midjourney 绘图任务提交未被豁免（按仓库术语不属本次“异步任务入口”，已在 risks 中记录供 owner 裁决）。 | 2026-12-24T09:44:36.176Z |



## 结论

第三轮独立验收 A1–A10 全部通过。Distribute() 的异步任务提交豁免经完整链路复核：/v1/videos、/v1/video/generations、/v1/tasks/:key（含 PrepareTaskPluginSubmit 与任务插件渠道）、任务插件接管的 /v1/images/generations 在超限时放行；普通 chat/messages/responses、未被接管的 images 与 pinned 普通请求在超限时仍 403，未发现误放。A2–A10 的边界、状态机、缓存失效（A9 保存后新值生效）、WebSocket 入口与并发唯一提醒均复核通过；运行了 middleware/service/relay/controller/model/i18n 相关测试、前端 16 用例、tsgo 与 oxlint。主要残余风险是 legacy Midjourney 绘图任务提交未被豁免（按仓库术语不属本次“异步任务入口”，已在 risks 中记录供 owner 裁决）。

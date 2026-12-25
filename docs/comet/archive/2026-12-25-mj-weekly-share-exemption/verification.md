---
generated_from_state_version: 8
---

# 验证

## 当前结果

- 结果: **已归档**
- 验证情况: **已完成检查，验证结果已确认**
- 目标周期: 1
- 迭代: 1
- 验证器尝试次数: 1
- 完成时间: 2026-12-25T00:21:30.811Z
- 摘要: Independent verification of mj-weekly-share-exemption (candidate 1456b444-0a08-4ed7-8726-a5b6469f31ef, commit 17b8219d3). go build ./middleware/ and go vet ./middleware/ pass; full go test ./middleware/ passes; TestDistributeModelWeeklyShare -v passes all 7 tests including Midjourney exemption; service WeeklyShare tests, relay TestCheckResponsesWSModelWeeklyShare, controller metadata weekly share sqlite subtest, model option validation, i18n tests, and frontend 16 weekly-share tests all pass. Overlay tests under /tmp independently confirmed additional MJ submission routes (describe/blend/change/simple-change/modal/shorten/edits/mode-prefixed variants) are exempt, MJ query routes remain unchecked, MJ logs still count for normal requests, zero-quota/no-subscription/disabled/log-error paths allow, and blocked recovers after subscription increase. All 11 acceptance criteria satisfied; no failing scoped evidence. Runtime checks go-build-vet and go-weekly-share-tests were bound passed evidence (exit 0) and corroborated by reruns. Repository untouched (overlay tests lived in /tmp).

## 验收

| 编号 | 结果 | 来源 | 验收项 | 原因 |
| --- | --- | --- | --- | --- |
| A1 | passed | brief.md | 模型 `share-model` 在模型记录中配置占比 60%，用户有生效订阅 `amount_total=100000`，本周该模型消费 60001 时，请求 `share-model` 返回 403、错误码 `model_weekly_share_exceeded`，提示含模型名与 `60%`，请求不进入下游处理也不扣费。 | TestDistributeModelWeeklyShare 'over cap blocks' and TestVerifierExactCapWarnOnceThroughDistribute confirm 403 model_weekly_share_exceeded with model name and 60% at S=60001, Q=100000, P=60, downstream=0; Decision code and abortWithOpenAiMessage path never reach channel selection/billing. Also verified with mj_imagine/swap_face/mj_upscale over cap on normal chat requests. |
| A2 | passed | brief.md | 同一用户本周该模型消费 60000（恰好 60%，未超过上限）时，带非空 `tools` 的请求被拒绝一次并返回 `model_weekly_share_warning`，提示先压缩上下文；随后再次请求成功，不再提醒。 | Overlay TestVerifierExactCapWarnOnceThroughDistribute: S=60000 with non-empty tools returns 403 model_weekly_share_warning containing 请先压缩上下文, then second identical request returns 200 and reaches downstream. Existing TestDistributeModelWeeklyShare 'main loop at warn line warns once' and state table 'normal at exact cap warns once' also pass. |
| A3 | passed | brief.md | 占比达到提醒线（60%×80%=48%，即消费 48000）但未超过上限时，无 `tools` 或 `tools` 为空数组的请求直接放行且不消耗提醒；之后第一个带非空 `tools` 的请求才被提醒一次。 | TestDistributeModelWeeklyShareWarningOnceAndConsumedByMainLoop and state table confirm at S=48000 (48%): no-tools and tools:[] requests pass with downstream=1 and state stays normal; first subsequent non-empty tools request is warned once (403 model_weekly_share_warning). |
| A4 | passed | brief.md | 没有生效订阅套餐的用户即使该模型配置了占比也直接放行；已处于 `blocked` 的用户新增生效订阅使额度 Q 增大、占用率低于提醒线后，请求恢复放行并回到 `normal`。 | Overlay TestVerifierNoSubscriptionAndZeroQuotaAndCapBoundsThroughDistribute (expired-only subscription allows), service TestDecideModelWeeklyShareNoSubscriptionAllowsEvenWithWallet, and TestVerifierBlockedRecoversAfterNewSubscriptionThroughDistribute (blocked then added active subscription Q=1,000,000 with cache reset -> 200 downstream=1) confirm allow and recovery to normal. |
| A5 | passed | brief.md | 请求模型名带修饰后缀（如 `share-model@thinking:on`）解析到与消费日志一致的计费名 `share-model`，按该模型记录的占比判断并共用本周消费；未配置占比、占比为 0 或 100 的模型不检查。 | TestDistributeModelWeeklyShare 'modifier suffix resolves to the same model record' and overlay TestVerifierSuffixModelSharesSpendThroughDistribute confirm share-model@thinking:on resolves to share-model and shares weekly spend (warn at 48000, then allow). Cap bounds 0/100 allow via overlay after cache invalidation; prefix metadata rule covered by TestDistributeModelWeeklySharePinnedChannelAndPrefixRule. |
| A6 | passed | brief.md | 生效订阅的 `amount_total = 0` 导致 `Q <= 0` 时直接放行，不做除零或拦截。 | Overlay subtest 'zero amount_total allows' passes with AmountTotal=0 and S=99999. Service TestDecideModelWeeklyShareSubscriptionQuotaAndZeroQuota and state table 'zero quota allows' also pass; code returns allow when entry.Quota <= 0 without dividing. |
| A7 | passed | brief.md | 功能未启用、消费日志关闭或日志库查询出错时放行（查询出错另写服务器日志），网关行为与现状一致。 | Overlay TestVerifierLogConsumeOffAndQueryErrorAllowThroughDistribute covers LogConsumeEnabled=false and LOG_DB query error (dropped logs table): both return 200 downstream=1. Service TestDecideModelWeeklyShareAllowsOnLogQueryError logs 'model weekly share usage query failed' and allows; disabled setting covered in TestDistributeModelWeeklyShare 'disabled allows'. |
| A8 | passed | brief.md | Responses WebSocket 入口的 `response.create` 与 HTTP 入口判断一致：达到上限或提醒条件时返回 403 且错误不可重试，未进入计费准备。 | relay/responses_websocket.go runCall calls checkResponsesWSModelWeeklyShare immediately after checkResponsesWSModelAccess and before PrepareRequestBilling (line 297-313). TestCheckResponsesWSModelWeeklyShare passes: over-cap returns 403 model_weekly_share_exceeded, ShouldRetryRelayError false, warn-line background allow then main-loop warn once then allow, disabled allows. |
| A9 | passed | brief.md | 在控制台「模型」页面编辑模型可设置并保存「每周额度占比 (%)」，保存后下一次请求按新值判断，创建与更新时拒绝小于 0 或大于 100 的值；「系统设置 → 安全」区块可开关总开关与提醒线，消费日志关闭时显示不会生效的警告。 | controller/model_meta.go validates WeeklySharePercent on create/update via ValidateWeeklySharePercent; controller/model_management_test.go sqlite subtest passes (rejects -1/101/1000 without changing record, saves 60/45 and GetModelWeeklyShareCap reflects new value via RefreshPricing cache invalidation). Frontend metadata-editing.test.tsx and model-weekly-share-section.test.tsx pass (16 tests), including warning when usage logs disabled, switch/warn threshold validation, and locale keys present in 7 language files. Backend option validation TestValidateOptionValueChecksModelWeeklyShareWarnPercent passes. |
| A10 | passed | brief.md | 多个主循环请求并发同时跨过提醒线时，只有一个得到提醒拒绝。 | service TestDecideModelWeeklyShareWarnsOnceUnderConcurrency (8 goroutines at S=48000) asserts exactly 1 warn; state cache guarded by per-key mutex weeklyShareStateLock. |
| A11 | passed | brief.md | Midjourney 异步任务提交接口不受占比限制：`mj_imagine` 配置占比 60%、用户有生效订阅 `amount_total=100000`、本周 `mj_imagine` 消费 60001（超过上限）时，`POST /mj/submit/imagine` 与 `POST /fast/mj/submit/imagine` 仍放行且进入下游处理，不返回 403；`POST /mj/insight-face/swap`、`POST /mj/submit/action`、`POST /mj/submit/video`、`POST /mj/submit/upload-discord-images` 等提交路由同样豁免；同时普通 `POST /v1/chat/completions` 对超限的 `share-model` 仍返回 403，且 Midjourney 提交的消费日志仍计入该用户后续普通请求的 S。 | TestDistributeModelWeeklyShareExemptsMidjourneySubmission passes (imagine, /fast/mj/submit/imagine, /mj/insight-face/swap, /mj/submit/action with customId MJ::JOB::upsample::1::abc -> mj_upscale, /mj/submit/video, /mj/submit/upload-discord-images; all 200 downstream=1; midjourney usage still counts for normal chat request -> 403 model_weekly_share_exceeded). Overlay tests additionally verified describe, blend, change, simple-change, modal, shorten, edits, /fast/mj/submit/video, /fast/mj/insight-face/swap, /fast/mj/submit/upload-discord-images, action variation/reroll -> all 200 downstream=1; MJ query routes /mj/task/:id/fetch, /mj/task/:id/image-seed, /mj/task/list-by-condition, /fast/mj/task/:id/fetch pass with downstream=1 (shouldSelectChannel=false, no model); other async exemptions /v1/videos, /v1/video/generations, /v1/tasks/plugin pass; pinned normal request still blocked. isTaskSubmissionRequest lists all 12 MJ submission relay modes plus VideoSubmit. |

## 检查

| 检查 | 命令 | 工作目录 | 状态 | 退出码 | 耗时 |
| --- | --- | --- | --- | ---: | ---: |
| go-build-vet | -lc export PATH=/usr/local/go/bin:$PATH; GOWORK=off go build ./middleware/ ./service/ ./relay/ ./controller/ ./model/ ./setting/ && GOWORK=off go vet ./middleware/ ./service/ ./relay/ ./controller/ ./model/ ./setting/ | . | passed | 0 | 10263 ms |
| go-weekly-share-tests | -lc export PATH=/usr/local/go/bin:$PATH; GOWORK=off go test ./middleware/ -run TestDistributeModelWeeklyShare -count=1 && GOWORK=off go test ./service/ -run WeeklyShare -count=1 && GOWORK=off go test ./relay/ -run TestCheckResponsesWSModelWeeklyShare -count=1 | . | passed | 0 | 12337 ms |

### Builder 报告的证据

以下为 Builder 报告，不等同于 Runtime 检查凭据或独立验收结果。

- go build/vet middleware: passed — GOWORK=off go build ./middleware/ && GOWORK=off go vet ./middleware/
- middleware tests: passed — GOWORK=off go test ./middleware/ -count=1 全量通过；-run TestDistributeModelWeeklyShare 含新增 Midjourney 用例
- 已知限制: PostgreSQL 聚合查询未执行（本机无 TEST_POSTGRES_DSN），只跑 SQLite 单元测试；不声明 MySQL 三库兼容。
- 已知限制: Claude Code 实机连本地网关验证 403 不触发自动重试尚未执行。
- 已知限制: 模型占比按待测试环境当前代码执行，控制台「本周占比」展示页按非目标未做。

## 阻塞项

_无。_

## 风险与跳过的工作

- PostgreSQL/MySQL matrix subtests were skipped (TEST_POSTGRES_DSN/TEST_MYSQL_DSN unset); only SQLite DB path verified. Project memory notes owner decided PostgreSQL-only for this feature and not to claim three-DB compatibility, but PostgreSQL aggregation query remains unexecuted in this environment.
- Real Claude Code client against local gateway (403 no auto-retry) was not executed; relies on ErrOptionWithSkipRetry/403 test and existing builder-known-limit.
- isTaskSubmissionRequest exemption relies on relay_mode set by getModelRequest; unknown MJ-like paths with /mj/ substring but unrecognized suffix return invalid parse model 400 before the check, which is existing behavior and not a regression.

## 之前的迭代

| 目标周期 | 迭代 | 尝试 | 结果 | 未解决项 | 摘要 | 完成时间 |
| ---: | ---: | ---: | --- | --- | --- | --- |
| 1 | 1 | 1 | pass | — | Independent verification of mj-weekly-share-exemption (candidate 1456b444-0a08-4ed7-8726-a5b6469f31ef, commit 17b8219d3). go build ./middleware/ and go vet ./middleware/ pass; full go test ./middleware/ passes; TestDistributeModelWeeklyShare -v passes all 7 tests including Midjourney exemption; service WeeklyShare tests, relay TestCheckResponsesWSModelWeeklyShare, controller metadata weekly share sqlite subtest, model option validation, i18n tests, and frontend 16 weekly-share tests all pass. Overlay tests under /tmp independently confirmed additional MJ submission routes (describe/blend/change/simple-change/modal/shorten/edits/mode-prefixed variants) are exempt, MJ query routes remain unchecked, MJ logs still count for normal requests, zero-quota/no-subscription/disabled/log-error paths allow, and blocked recovers after subscription increase. All 11 acceptance criteria satisfied; no failing scoped evidence. Runtime checks go-build-vet and go-weekly-share-tests were bound passed evidence (exit 0) and corroborated by reruns. Repository untouched (overlay tests lived in /tmp). | 2026-12-25T00:21:30.811Z |



## 结论

Independent verification of mj-weekly-share-exemption (candidate 1456b444-0a08-4ed7-8726-a5b6469f31ef, commit 17b8219d3). go build ./middleware/ and go vet ./middleware/ pass; full go test ./middleware/ passes; TestDistributeModelWeeklyShare -v passes all 7 tests including Midjourney exemption; service WeeklyShare tests, relay TestCheckResponsesWSModelWeeklyShare, controller metadata weekly share sqlite subtest, model option validation, i18n tests, and frontend 16 weekly-share tests all pass. Overlay tests under /tmp independently confirmed additional MJ submission routes (describe/blend/change/simple-change/modal/shorten/edits/mode-prefixed variants) are exempt, MJ query routes remain unchecked, MJ logs still count for normal requests, zero-quota/no-subscription/disabled/log-error paths allow, and blocked recovers after subscription increase. All 11 acceptance criteria satisfied; no failing scoped evidence. Runtime checks go-build-vet and go-weekly-share-tests were bound passed evidence (exit 0) and corroborated by reruns. Repository untouched (overlay tests lived in /tmp).

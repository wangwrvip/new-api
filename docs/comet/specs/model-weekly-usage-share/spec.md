# 模型单周使用占比限制

## 行为要求

- 每个模型记录（`models` 表）新增「每周额度占比 (%)」字段 `weekly_share_percent`，取 0–100 的整数，默认 100；值 100 或 0 表示不限用，1–99 为限用占比。
- 控制台「模型」页面（`/models/metadata`，渠道下面的 Models）的编辑模型抽屉可查看与编辑该字段；创建模型与更新模型时拒绝小于 0 或大于 100 或非整数的值，拒绝不改变已有记录；保存后下一次请求按新值判断。
- 设置项 `ModelWeeklyShareEnabled`（默认 `false`）是总开关；关闭时所有请求放行，不按模型占比拦截。
- 设置项 `ModelWeeklyShareWarnPercent` 是 1–99 的整数（默认 80），表示提醒线，取该模型占比的百分比；保存时拒绝 1–99 之外的值，被拒绝的保存不改变已有设置。
- 周是服务器本地时区周一 00:00 起的自然周。
- 消费金额 S 是该用户本周（周一起）在计费模型名上的消费日志 `quota` 合计，只统计消费类型日志行。
- 请求的模型名先经 `helper.ResolveBillingModelName` 换算成与消费日志一致的计费模型名，再按模型记录匹配规则（精确名优先，其次前缀、后缀、包含规则）找到模型记录并取其 `weekly_share_percent`；未匹配到模型记录、占比为 0 或 100 时不检查。
- 额度 Q 是该用户所有生效订阅（`status = active` 且 `end_time` 晚于当前时间）的 `amount_total` 之和；用户没有生效订阅时不受占比限制，直接放行；Q 小于等于 0 时直接放行，不做除零或拦截。
- 上限为 P（模型记录占比）、提醒线为 W 时，`S*100 > P*Q` 为超过上限；未超过上限且 `S*100*100 >= P*W*Q` 为达到提醒线。比较使用整数运算。
- 超过上限时请求返回 403，错误码 `model_weekly_share_exceeded`，消息包含模型名、已消费金额、占额度的百分比（保留一位小数）与上限百分比；被拒绝的请求不访问上游、不扣费。
- 达到提醒线时，请求体带非空 `tools` 数组的请求被拒绝一次，返回 403、错误码 `model_weekly_share_warning`，消息包含模型名、已消费金额、占额度的百分比、上限百分比，并提示先压缩上下文。
- 达到提醒线时，不带 `tools` 或 `tools` 是空数组的请求放行，不改变状态，也不消耗提醒机会；之后第一个带非空 `tools` 数组的请求才被提醒。
- 状态按（用户、模型、周）记录，取值为 `normal`、`warned`、`blocked`：拒绝为提醒后转 `warned`；超过上限转 `blocked`；`warned` 或 `blocked` 在占用率回落到提醒线以下（包括额度 Q 增大导致的回落）后转 `normal` 并放行；进入下一自然周后状态与累计消费自然清零。
- 多个主循环请求并发同时跨过提醒线时，只有一个请求被拒绝为提醒。
- HTTP 入口在 `Distribute()` 中、令牌模型权限检查之后、选择渠道与计费之前执行占比检查；请求固定到某个渠道时同样执行。
- 异步任务提交入口不执行占比检查，直接放行：经 `Distribute()` 到达的异步任务提交（`relay_mode` 为 `RelayModeVideoSubmit`，或带有 `resolved_task_model`、`task_request`、`task_plugin_key`、`expected_task_plugin_key` 上下文），以及 Midjourney 提交类 `relay_mode`（`RelayModeMidjourneyImagine`、`RelayModeMidjourneyDescribe`、`RelayModeMidjourneyBlend`、`RelayModeMidjourneyChange`、`RelayModeMidjourneySimpleChange`、`RelayModeMidjourneyAction`、`RelayModeMidjourneyModal`、`RelayModeMidjourneyShorten`、`RelayModeSwapFace`、`RelayModeMidjourneyUpload`、`RelayModeMidjourneyVideo`、`RelayModeMidjourneyEdits`），覆盖 `/mj/submit/*`、`/mj/insight-face/swap` 与 `/:mode/mj/...` 路由。被豁免入口的消费仍按消费日志计入 S。
- Responses WebSocket 入口在每个 `response.create` 的 `runCall` 中、`checkResponsesWSModelAccess` 之后、计费准备之前执行同一判断，返回 403 且不可重试。
- 消费日志关闭或日志库查询出错时请求放行；查询出错时写入服务器错误日志。
- 用量、订阅额度与模型占比缓存约 60 秒刷新，按周生成新键。
- 控制台「系统设置 → 安全」的「Model Weekly Share」区块可编辑总开关与提醒线并保存；消费日志关闭时该区块显示警告，说明限制不会生效。
- 后端文案键 `weekly_share.exceeded` 与 `weekly_share.warning` 在 en、zh-CN、zh-TW 三个语言文件中存在且可正常渲染。

## 非目标

- 不自动把请求改发给其他模型，不做模型映射或渠道切换。
- 不在模型回复中插入文字，不发站外推送。
- 不拦截异步任务入口（含 Midjourney 提交入口），其消费仍计入 S。
- 不做按用户、分组、令牌区分的上限；管理员与普通用户同样受约束。
- 不支持在占比配置中写通配符；模型按既有元数据匹配规则解析。
- 不支持日志中被记为 `gpt-4-gizmo-*` 通配名的模型。
- 不做多次提醒，硬停时不豁免压缩请求。
- 不做控制台的「本周占比」展示页。
- 纯钱包余额用户不受限制，不按钱包余额计算额度。

## 场景

### Scenario: 超过上限的请求被拒绝

验收：A1

给定模型 `share-model` 的 `weekly_share_percent` 为 60，用户有生效订阅 `amount_total=100000`，本周该模型消费 60001，请求 `share-model` 得到 403、错误码 `model_weekly_share_exceeded`，消息含模型名与 `60%`，且未进入渠道选择与计费。

### Scenario: 恰好等于上限时先提醒一次

验收：A2

给定本周该模型消费 60000（恰好 60%，未超过上限），带非空 `tools` 的请求被拒绝一次并得到 `model_weekly_share_warning`，消息提示先压缩上下文；随后再次请求成功且不再提醒。

### Scenario: 提醒区间里的后台请求不消耗提醒

验收：A3

给定占比达到提醒线 48% 但未超过上限，无 `tools` 或 `tools` 为空数组的请求直接放行，状态不变；之后第一个带非空 `tools` 的请求被拒绝为提醒一次。

### Scenario: 无订阅用户放行与订阅解除拦截

验收：A4

给定用户没有生效订阅，即使模型配置了占比也直接放行；处于 `blocked` 的用户新增生效订阅使额度 Q 增大、占用率低于提醒线后，请求恢复放行并回到 `normal`。

### Scenario: 模型名按计费名匹配与占比边界值

验收：A5

给定模型记录 `share-model` 占比 60、消费日志记在该名下，请求 `share-model@thinking:on` 解析到同一计费名并按该记录判断、共用本周消费；未配置占比、占比为 0 或 100 的模型不检查。

### Scenario: 零额度放行

验收：A6

给定生效订阅的 `amount_total = 0` 导致 Q 小于等于 0，请求直接放行，不做除零或拦截。

### Scenario: 未启用、日志关闭或查询出错时放行

验收：A7

给定功能未启用、消费日志关闭或日志库查询出错，请求放行；查询出错时写入服务器错误日志；不启用时网关行为与现状一致。

### Scenario: Responses WebSocket 入口一致拦截

验收：A8

给定满足上限或提醒条件，WebSocket 的 `response.create` 返回 403 且错误不可重试，未进入计费准备，与 HTTP 入口判断一致。

### Scenario: 模型配置页占比与安全区块设置

验收：A9

给定打开控制台「模型」页面编辑模型可设置并保存「每周额度占比 (%)」，保存后下一次请求按新值判断，创建与更新时拒绝小于 0 或大于 100 的值；打开「系统设置 → 安全」的「Model Weekly Share」区块可开关总开关与提醒线；消费日志关闭时区块显示不会生效的警告。

### Scenario: 并发跨线只提醒一次

验收：A10

给定多个主循环请求并发同时跨过提醒线，只有一个得到提醒拒绝，其余正常放行。

### Scenario: Midjourney 提交入口豁免

验收：A11

给定 `mj_imagine` 的 `weekly_share_percent` 为 60、用户有生效订阅 `amount_total=100000`、本周 `mj_imagine` 消费 60001（超过上限），`POST /mj/submit/imagine` 与 `POST /fast/mj/submit/imagine` 仍放行并进入下游处理，不返回 403；`POST /mj/insight-face/swap`、`POST /mj/submit/action`、`POST /mj/submit/video`、`POST /mj/submit/upload-discord-images` 等提交路由同样豁免；同时普通 `POST /v1/chat/completions` 对超限的 `share-model` 仍返回 403，且 Midjourney 提交的消费日志仍计入该用户后续普通请求的 S。

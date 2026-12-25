# 目标

Midjourney 异步任务提交接口与其它异步任务入口一样不受模型单周使用占比限制：即使该用户本周在对应 Midjourney 模型上的消费已经达到提醒线或超过上限，`/mj/submit/*`、`/mj/insight-face/swap` 以及带模式前缀的 `/:mode/mj/...` 提交请求仍直接放行并进入下游任务提交；其消费照常计入本周消费 S。普通同步请求（chat、messages、responses、未被任务插件接管的 images 等）与现有拦截规则保持不变。

# 范围

- `middleware/distributor.go` 的 `isTaskSubmissionRequest` 增加 Midjourney 提交类 relay_mode 豁免：`RelayModeMidjourneyImagine`、`RelayModeMidjourneyDescribe`、`RelayModeMidjourneyBlend`、`RelayModeMidjourneyChange`、`RelayModeMidjourneySimpleChange`、`RelayModeMidjourneyAction`、`RelayModeMidjourneyModal`、`RelayModeMidjourneyShorten`、`RelayModeSwapFace`、`RelayModeMidjourneyUpload`、`RelayModeMidjourneyVideo`、`RelayModeMidjourneyEdits`。`getModelRequest` 在 `/mj/` 与 `/:mode/mj/` 路径上设置这些 relay_mode，豁免因此覆盖 `/mj/submit/*`、`/mj/insight-face/swap` 及其模式前缀形式。
- Midjourney 查询类路由（`/mj/task/:id/fetch`、`/mj/task/:id/image-seed`、`/mj/task/list-by-condition` 等）原本不按模型做占比检查（不选择渠道、模型名为空），行为不变。
- 其它异步任务入口豁免、普通请求的硬停与提醒规则、状态机、报错文案和前端配置全部不变。
- 设计文档中的豁免说明同步补充 Midjourney。

## 目录结构

### 新建

无

### 修改

- `middleware/distributor.go` — `isTaskSubmissionRequest` 增加 Midjourney 提交类 relay_mode 判断，并更新对应注释。
- `middleware/distributor_test.go` — 在现有每周占比入口测试中增加 Midjourney 提交接口豁免用例，并保留普通请求仍被拦截的验证。
- `docs/superpowers/specs/2026-12-24-model-weekly-usage-share-design.md` — 豁免说明补充 Midjourney 提交接口。

### 删除

无

### 明确不建

- 不新增测试文件 — 复用现有 `middleware/distributor_test.go` 中的测试与夹具。
- 不改 `service/model_weekly_share.go`、`relay/responses_websocket.go` — 入口只有 HTTP `Distribute()` 需要扩展 Midjourney 豁免，判断逻辑不变。
- 不新增 Midjourney 专属配置项或控制台界面 — 豁免是固定行为，不提供开关。

# 非目标

- 不改变 Midjourney 的任务创建、计费、扣费、轮询或消费日志记录；被豁免请求的消费仍按现有日志计入 S。
- 不豁免普通同步请求（`/v1/chat/completions`、`/v1/messages`、`/v1/responses`、未被任务插件接管的 `/v1/images/generations` 等）。
- 不改变其它异步任务入口、模型占比配置、提醒线或控制台界面。
- 不豁免 Midjourney 图像读取、任务查询等只读接口到任何额外权限（它们不经过占比判断）。

# 验收示例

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
- Midjourney 异步任务提交接口不受占比限制：`mj_imagine` 配置占比 60%、用户有生效订阅 `amount_total=100000`、本周 `mj_imagine` 消费 60001（超过上限）时，`POST /mj/submit/imagine` 与 `POST /fast/mj/submit/imagine` 仍放行且进入下游处理，不返回 403；`POST /mj/insight-face/swap`、`POST /mj/submit/action`、`POST /mj/submit/video`、`POST /mj/submit/upload-discord-images` 等提交路由同样豁免；同时普通 `POST /v1/chat/completions` 对超限的 `share-model` 仍返回 403，且 Midjourney 提交的消费日志仍计入该用户后续普通请求的 S。

# 约束与不变量

- 规则与项目约定以 `AGENTS.md` 为准：后端测试用 testify，不新增测试文件，沿用 `middleware/distributor_test.go`；不改变计费字段与日志写入。
- 豁免只改变入口检查，不改变状态机、缓存、文案和设置项。
- 比对基线为当前 canonical 规格 `docs/comet/specs/model-weekly-usage-share/spec.md` 与设计文档 `docs/superpowers/specs/2026-12-24-model-weekly-usage-share-design.md`。

# 决策

- 豁免方式：在 `isTaskSubmissionRequest` 中按 Midjourney 提交类 relay_mode 判定，而不是按 URL 前缀粗放放行；这样只豁免真正创建异步任务的提交入口，且与已有 `RelayModeVideoSubmit` 判定方式一致。
- 判定位置：`getModelRequest` 已在 `/mj/` 与 `/:mode/mj/` 分支设置 `relay_mode`，`Distribute()` 在调用 `isTaskSubmissionRequest` 前已解析出模型，因此无需改路由或 controller。

# 验证预期

- 现有及新增的 `middleware` 测试覆盖：`/mj/submit/imagine`、`/fast/mj/submit/imagine`、`/mj/insight-face/swap`、`/mj/submit/action`、`/mj/submit/video`、`/mj/submit/upload-discord-images` 在 `mj_imagine` 等模型超限时返回 200 且进入下游；普通 chat 请求仍 403；原有异步任务豁免测试保持通过。
- 定向运行 `GOWORK=off go build ./middleware/`、`GOWORK=off go vet ./middleware/` 与 `GOWORK=off go test ./middleware/ -run TestDistributeModelWeeklyShare -count=1`。

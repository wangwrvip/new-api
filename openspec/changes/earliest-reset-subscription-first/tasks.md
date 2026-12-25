# Tasks

## 1. 选择顺序

- [x] 1.1 在 `model/subscription.go` 的 `PreConsumeUserSubscription` 遍历候选前，对查到的生效订阅按有效损失时间（`next_reset_time > 0 ? next_reset_time : end_time`）升序、`end_time` 升序、`id` 升序排序。验证：`go build ./model/` 通过，排序逻辑被后续测试覆盖。 <!-- comet-task:5b6fbf42-f5be-44fb-8bf8-66c7bef05ee5 -->
- [x] 1.2 在 `model/subscription_reset_test.go` 新增回归测试，覆盖：重置时间更近优先、不重置按 `end_time` 参与、并列按 `end_time`/`id`、剩余额度不足回退、非生效订阅排除、同 `requestId` 幂等不重选。验证：`GOWORK=off go test ./model/ -run <新增测试> -count=1` 通过。 <!-- comet-task:6803787e-8df5-492d-8d8e-51a945903846 -->

## 2. 验证与构建

- [x] 2.1 运行 `GOWORK=off go test ./model/ -count=1` 与 `GOWORK=off go test ./service/ -count=1`，确认订阅计费相关测试无回归。验证：两组测试均通过。 <!-- comet-task:600a98e1-acfe-43b1-82bd-385e3ea6415d -->
- [x] 2.2 运行 `GOWORK=off go vet ./model/ ./service/` 与 `GOWORK=off go build ./...`（需先确保 `web/dist/index.html` 占位存在）。验证：退出码 0。 <!-- comet-task:5e1ae195-8439-4870-bd90-8afd3de4195c -->

## Workflow follow-up

- verify 阶段运行 `/comet-verify`，记录验证报告与 `verify_result: pass`。
- 归档前最终确认后运行 `/comet-archive`。

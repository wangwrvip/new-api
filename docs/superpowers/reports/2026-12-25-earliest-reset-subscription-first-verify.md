# 验证报告：earliest-reset-subscription-first

日期：2026-12-25
分支：`main` @ `d0aa73c52`（base `c6a50346a`）
验证模式：full（4 tasks / 1 delta capability / 2 源码文件 + OpenSpec 产物）

## Summary

| 维度 | 状态 |
| --- | --- |
| Completeness | 4/4 tasks 完成；2/2 requirements 有实现 |
| Correctness | 2/2 requirements、6/6 scenarios 有测试证据 |
| Coherence | 遵循 design.md 决策（有效损失时间排序在内存中进行、只改候选顺序） |

## 检查项

1. tasks.md 全部任务已完成：PASS（4/4 `[x]`）。
2. 实现符合设计决策：PASS。`model/subscription.go` 的 `PreConsumeUserSubscription` 在查出生效订阅后，遍历前用 `slices.SortFunc` 按 `effectiveSubscriptionLossTime`（`next_reset_time > 0 ? next_reset_time : end_time`）升序、`end_time` 升序、`id` 升序排序；查条件、`lockForUpdate`、余额不足跳过、幂等记录复用与错误文案未变。
3. Design Doc：本 change 为 tweak 轻量流程，无 `docs/superpowers/specs/` Design Doc；OpenSpec `design.md` 存在且与实现一致。
4. 能力规格场景全部通过：见下表。
5. proposal.md 目标已满足：多订阅时按最早重置/失效时间优先扣减。
6. delta spec 与 design.md 无矛盾。
7. 设计文档可定位：不适用（tweak 无 Design Doc）。

## 构建与测试证据

- `GOWORK=off go test ./model/ -run TestPreConsumeUserSubscriptionSelectsEarliestEffectiveLossTime -count=1`：PASS（6 个子测试）。
- `GOWORK=off go test ./model/ -count=1`：PASS。
- `GOWORK=off go test ./service/ -count=1`：PASS。
- `GOWORK=off go vet ./model/ ./service/`：PASS（exit 0）。
- `GOWORK=off go build ./model/ ./service/ ./relay/ ./controller/ ./middleware/`：PASS（exit 0）。
- `openspec validate earliest-reset-subscription-first`：valid。
- 红绿验证：新增测试在实现前因 `selected 9801 != 9802` 失败，实现后通过。

## Requirement / Scenario 覆盖

| Requirement | 实现 | 证据 |
| --- | --- | --- |
| 多订阅按有效损失时间优先扣减 | `model/subscription.go` `PreConsumeUserSubscription` 排序 + `effectiveSubscriptionLossTime` | `model/subscription_reset_test.go` `TestPreConsumeUserSubscriptionSelectsEarliestEffectiveLossTime` |
| 幂等预扣保持原订阅绑定 | 同函数已有 `SubscriptionPreConsumeRecord` 分支未改 | 同测试 `same request id keeps its original subscription` |

Scenarios（6/6）：
- 重置时间更近的订阅先被扣减 → `closer reset wins over earlier end time`。
- 不重置的订阅按结束时间参与排序 → `non resetting subscription uses end time in the same ordering`。
- 并列排序 → `ties break by end time then id`。
- 剩余额度不足时回退 → `falls through when earliest remaining quota is insufficient`。
- 非生效订阅不参与 → `inactive subscriptions are ignored`。
- 重复预扣不重选 → `same request id keeps its original subscription`。

## 已知限制与非阻塞说明

1. 只在 SQLite 上运行测试；本机无 `TEST_POSTGRES_DSN` / `TEST_MYSQL_DSN`，未执行 PostgreSQL/MySQL 实库验证。本次改动未修改 SQL 语句或 schema，排序在 Go 内存完成，查询本身保持原样。
2. 并发语义未改变（沿用现有 `lockForUpdate` 事务）；多节点并发扣减仍依赖既有行锁机制。
3. 未在真实前端验证，因为改动不涉及前端。

## 结论

无 CRITICAL / IMPORTANT / WARNING 问题，验证通过（verify_result: pass）。

# Design：多订阅按最早重置时间优先扣减

## Context

`PreConsumeUserSubscription` 在一个事务内锁定用户全部生效订阅，当前按 `end_time asc, id asc` 排序后逐条尝试预扣，跳过剩余额度不足以覆盖本次预扣金额的订阅。带 `QuotaResetPeriod` 的订阅每次重置会把 `amount_used` 清零（`maybeResetUserSubscriptionWithPlanTx`），因此 `next_reset_time` 更近的订阅里未用完的额度更先作废。

## 决策

- **排序键采用「有效损失时间」**：`next_reset_time > 0 ? next_reset_time : end_time`，升序；并列再按 `end_time asc, id asc`。理由：从不重置的订阅（`next_reset_time = 0`）只有结束时间决定额度何时失效，直接参与同一排序即可，不需要把不重置的订阅单独分组。用户已确认该口径以及并列规则。
- **在 Go 内存中排序，不改 SQL `Order`**：`PreConsumeUserSubscription` 需要逐条处理 `maybeResetUserSubscriptionWithPlanTx`（其中可能推进 `next_reset_time`），并且候选集是同一用户的少量订阅；在查询后、遍历前用 `slices.SortFunc` 按有效损失时间排序，避免在 SQL 中写 `CASE WHEN` 以兼容三种数据库方言。
  - 另一种做法是 SQL `ORDER BY CASE WHEN next_reset_time > 0 THEN next_reset_time ELSE end_time END`，但不同方言对 CASE 排序与可空性一致，仍可用；选用内存排序是因为候选集小、逻辑可单测、不涉及 SQL 方言差异。
- **只改候选顺序**：`lockForUpdate` 查询条件、剩余额度跳过、幂等预扣记录复用、错误文案全部保持现状。
- **考虑过「重置时间优先但把不重置订阅放最后」**：会对一个没有重置周期但快过期的订阅不公平，且需要额外分组规则；被用户否定（选「有效损失时间优先」）。

## 风险与权衡

- [排序键在内存中计算，若 `next_reset_time` 过期但尚未被 `ResetDueSubscriptions` 处理] → `maybeResetUserSubscriptionWithPlanTx` 在遍历时按现有逻辑先重置 `amount_used`，排序时把过期 `next_reset_time`（<= now）当有效损失时间会把它排最前，随后在该候选上完成重置并扣费，行为合理；无需额外处理。
- [候选集合大小] → 单用户订阅数通常很小，内存排序成本可忽略。
- [多节点并发] → 现有 `lockForUpdate` 与事务不变，只改顺序，不改变并发语义。

## 测试策略

在 `model/subscription_reset_test.go` 现有订阅测试风格下新增一个测试（复用 `truncateTables`、建 plan/user_subscription、调用 `PreConsumeUserSubscription`）：

1. 重置时间更近但结束时间更晚的订阅先被扣，验证选中 `UserSubscriptionId` 与 `amount_used`。
2. `next_reset_time = 0` 的订阅按 `end_time` 参与排序。
3. 有效损失时间相同按 `end_time asc`、再按 `id asc`。
4. 首个候选剩余额度不足时回退到下一个。
5. 过期/取消的订阅不参与。

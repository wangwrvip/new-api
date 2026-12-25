## Why

一个用户同时拥有多个生效订阅时，当前预扣费按订阅结束时间（`end_time asc, id asc`）依次尝试扣减。对带额度重置周期的订阅，真正影响用户利益的是下次额度重置时间（`next_reset_time`）——重置时间更近的订阅中未用完的额度会先被清零。现有排序没有把重置时间纳入优先级，导致重置时间更近的订阅额度可能来不及使用，而重置时间更远的订阅先被消耗。

## What Changes

- 多订阅预扣费选择顺序改为按「有效损失时间」升序：订阅 `next_reset_time > 0` 时取 `next_reset_time`，否则取 `end_time`；并列为 `end_time` 升序、`id` 升序。
- 保持现有行为：仅 `status = active` 且 `end_time > now` 的订阅参与；选中订阅剩余额度不足当前预扣金额时按同一顺序尝试下一个；所有候选不足时返回现有「订阅额度不足」错误；同一 `requestId` 的幂等预扣仍绑定原订阅。

## Capabilities

### New Capabilities

- `subscription-quota-selection`: 用户持有多个生效订阅时，订阅额度扣减的候选选择顺序与回退规则。

### Modified Capabilities

无。

## Impact

- 仅后端计费预扣选择顺序（`model/subscription.go` 的 `PreConsumeUserSubscription`）。
- 补一条模型层回归测试，验证有效损失时间排序、并列排序、剩余额度不足回退。
- 不改数据库 schema、公开 API、前端展示、订阅重置/过期流程或其他订阅查询（列表展示、过期处理等排序保持现状）。

## 非目标

- 不改订阅列表展示顺序、过期处理顺序或管理员重置顺序。
- 不改变 `next_reset_time` 的计算与重置时机。
- 不新增按用户配置的订阅优先级开关或前端设置。

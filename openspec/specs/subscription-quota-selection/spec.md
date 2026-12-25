# subscription-quota-selection Specification

## Purpose
TBD - created by archiving change earliest-reset-subscription-first. Update Purpose after archive.

## Requirements

### Requirement: 多订阅按有效损失时间优先扣减

当用户有多个生效订阅（`status = active` 且 `end_time` 晚于当前时间）时，系统 SHALL 按「有效损失时间」升序选择订阅额度扣减的候选：订阅的 `next_reset_time` 大于 0 时取 `next_reset_time`，否则取 `end_time`；有效损失时间相同时按 `end_time` 升序，再按记录 `id` 升序。

#### Scenario: 重置时间更近的订阅先被扣减

- **WHEN** 用户有两个生效订阅，订阅 A 的 `next_reset_time` 更早但 `end_time` 更晚，订阅 B 的 `next_reset_time` 更晚
- **THEN** 扣减先作用于订阅 A

#### Scenario: 不重置的订阅按结束时间参与排序

- **WHEN** 用户有两个生效订阅，订阅 A 的 `next_reset_time = 0` 且 `end_time` 更早，订阅 B 有 `next_reset_time` 且晚于 A 的 `end_time`
- **THEN** 扣减先作用于订阅 A

#### Scenario: 并列排序

- **WHEN** 两个生效订阅的有效损失时间相同
- **THEN** 系统按 `end_time` 升序选择，仍相同则按 `id` 升序选择

#### Scenario: 剩余额度不足时回退

- **WHEN** 排序第一的生效订阅剩余额度不足以覆盖本次预扣金额
- **THEN** 系统按同一顺序尝试下一个订阅，若都无足够额度则返回现有的订阅额度不足错误

#### Scenario: 非生效订阅不参与

- **WHEN** 用户的某个订阅已过期（`end_time` 不晚于当前时间）或状态不是 `active`
- **THEN** 该订阅不参与扣减候选

### Requirement: 幂等预扣保持原订阅绑定

同一 `requestId` 重复预扣时，系统 SHALL 继续返回该请求首次绑定的订阅与预扣金额，不因订阅排序变化而改选其他订阅。

#### Scenario: 重复预扣不重选

- **WHEN** 同一 `requestId` 的预扣记录已存在
- **THEN** 系统返回记录中的订阅与预扣金额，不重新遍历候选订阅

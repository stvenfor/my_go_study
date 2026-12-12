---
status: accepted
owner: backend
last-reviewed: 2026-11-27
supersedes: -
---

# Reverse fulfillment must restore stock and recycle virtual codes

Status: **已实施（2026-11-25，用户指令「全部实施」后落地；人尚未逐条复核）**。本 ADR 的存在本身就是对一处编排失误的更正：
coordinator 曾把「取消已支付订单不回补库存、不回收兑换码」归因给 ADR-0015，
而 [`0015`](./0015-mall-cny-refund-to-wallet.md) 通篇只裁定退款资金去向，**一字未提库存与兑换码**。
所以这不是「被既有决策批准的现状」，而是一个从未被记录的空白。

## 取证（HEAD `daac894`，2026-11-25 实测）

| 事实 | 位置 |
|---|---|
| 库存只在**支付成功**时扣，不在下单时扣 | `repo_postgres.go:323-324` 的 CAS `UPDATE … stock_qty = stock_qty - ?` 位于 `PayOrderLocal`（`:285-488`）事务内 |
| 下单只做预检，不锁定不扣减 | `service.go:347` 读 `stock_qty` 比较后返回 `ErrStockInsufficient` |
| 取消未付订单**不回补** → 语义正确 | `CancelUnpaidOrder`（`:489-534`）只翻状态 + 写 `wys_mall_order_log`；没扣过，无东西可还 |
| **取消已付订单不回补 → 真缺陷** | `CancelPaidOrder`（`:536-581`）同上，但此时库存已扣，永久不还 |
| 已发放的兑换码不回收 | `wys_mall_virtual_code.order_item_id` 无反向清理路径 |
| `WysMallSKU.Version` 字段存在但全仓零使用 | 乐观锁只在字段层面预留 |

后果：**少卖型库存泄漏**。一笔已付订单被取消，`stock_qty` 与真实可售数量永久背离，且没有任何台账能反查差异。

## 决定（建议）

任何使订单进入 `cancelled` / 退货通过的资金逆向动作，必须在**同一事务内**完成库存逆向：

1. **回补库存**：按 `wys_mall_order_item` 逐行 `stock_qty += qty`，仅限 `kind=0 实体`；
   虚拟商品（`kind=1`）不动库存。
2. **回收兑换码**：把该行已发放的 `wys_mall_virtual_code` 从 `status=1 已发` 恢复为 `0 未用`，
   清空 `order_item_id`。若码已被使用则拒绝整单取消并转人工（不可回收 = 不可静默放行）。
3. **留痕**：库存与兑换码的每次增减写 `wys_mall_stock_log`（新增表，随 ma-2 落）；
   状态变更仍写 `wys_mall_order_log`。
4. **幂等**：回补必须以「本订单是否已回补过」为闸门（沿用 `PayOrderLocal` 的 `alreadySettled` 判定思路），
   并发取消 / 取消 + 退货通过同时到达时**只补一次**。
5. 资金动作前置门不变：**先 `LockOrderForSettle` 拿行锁，再动库存与钱**（`repository.go:76-79` 的既有纪律）。

## 拒绝的替代方案

- **不拒绝取消，只记差异表**：把泄漏留给对账发现 —— 拒绝，因为少卖直接伤买家可见库存，且无自愈路径。
- **异步补偿（RabbitMQ 投递回补任务）**：拒绝，因为库存、资金、订单状态必须同事务，
  异步会把「钱退了库存没回」变成可持久化的中间态；本仓库 `txdb` 已支持跨包同事务，无需引入队列。
- **顺带引入 `locked_qty` 锁定库存模型**：拆到 `ma-9` 单独批 —— 那是正向下单行为变更，
  与本 ADR 的「逆向必须对称」是两件事，混在一起会让 ma-1 的缺陷修复等一个未批的口径。

## 后果

- 超卖风险仍在（下单不占库存，先付先得），本 ADR **不解决超卖**，只解决泄漏；超卖归 `ma-9`。
- 已发放后被回收的兑换码若已被买家看到（码在订单详情明文返回），存在「码回收但用户已知」的争议态
  → `ma-1` 需在 acceptance-record 登记该残留，是否禁止实体外的兑换码单取消需产品拍板。
- 虚拟商品退款但码不可回收（已使用）→ 需要人工审批闸门，属 `ma-8` 范围。

## 关联

- 配套：[`0020`](./0020-mall-original-channel-refund.md)（资金腿去向，已人批）
- Slice：`plans/slices/ma-1-stock-restore-on-cancel.md`（已实施，见 `docs/archive/acceptance/2026-11-25-mall-aftersales-implementation.md`）
- Program：`plans/2026-11-25-mall-aftersales-program.md` 风险表 R1

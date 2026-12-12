---
status: accepted
owner: backend
last-reviewed: 2026-11-27
supersedes: -
---

# Mall refunds return along the original channel (channel side mocked)

Status: **2026-11-25 人批**。本 ADR **取代** [`0015-mall-cny-refund-to-wallet.md`](./0015-mall-cny-refund-to-wallet.md)（0015 标 Superseded，文件保留）。

## 决定

退款按「**原路退回**」建模：资金回到它进入时的那条腿，不再统一打进现金钱包。

| 支付腿 | 原路去向 | 本轮实现 |
|---|---|---|
| 微信（2）/ 支付宝（1） | 对应渠道退款 | **Mock**：落 `wys_mall_refund` 流水并推进到成功，不调真实渠道 API |
| 余额（6） | 现金钱包 | 沿用 `walletSvc.Credit` —— 这条腿的「原路」本来就是钱包 |
| 积分（5） | 积分台账 | 沿用 `pointsSvc.Credit`（`service.go:790` 不变） |
| Apple / 华为 IAP（3/4） | 渠道退款 | Mock，且随 `ma-X2` gate 掉假成功后才允许进入退款流程 |

**Mock 的形状要求**（不是随便 return nil）：表结构、状态机、幂等键、查询接口必须与真实渠道退款一致，
使得将来替换实现时**调用方零改动**。具体：

- `wys_mall_refund` 从预留表变为有写入路径；`refund_no` 作幂等键（对齐 `wys_payment_records.out_trade_no` 的角色）。
- 状态机沿用支付侧的单向核销纪律：`pending → succeeded` 只向前，重复核销返回「已处理」而非二次退款。
- 部分退款需要 `wys_mall_payment.refunded_amount`，一笔支付可挂多条退款流水（原 0015 时代无此需求）。
- 超时/不确定态**不得盲重试**：必须先查原退款请求状态（复用 `payment.QueryStalePending` 的查单兜底模式）。

## 0015 的立场为什么可以推翻

0015 的原文理由是 *"Local-sim has no real PSP reverse"* —— 那是一个**能力缺失**的自述，不是业务偏好。
现在两件事变了：

1. 渠道支付侧已有真实 prepay / 验签 / 核销 / 对账全链（`app/internal/payment/` 3213 行），
   退款缺的是同形态的一条腿，不是架构空白。
2. 售后域（Return）本轮立为一等对象，退款金额必须与「退了哪几件、退多少」对齐，
   钱包 Credit 这种「一律全额进余额」无法表达部分退款与渠道差异。

保留的仍是 0015 的**保守内核**：本轮不接真实渠道退款 API（商户退款权限、密钥、回调均未就绪），
所以资金并未真的出账 —— 这是 mock 与真实渠道退款的唯一区别，**必须写进 acceptance-record 与 placeholder-inventory**，
不许因为链路跑通就自称「退款已上线」。

## 后果

- **存量钱包退款不回滚**：切换日之前已经打进现金钱包的退款是既成的资金事实，追溯冲正会把用户余额搞乱。
  只在文档登记口径切换日（`ma-5` 出 acceptance-record 时确定）。
- **现金腿从「进余额」变成「出账」**：对买家是可感知的行为变更，Flutter 侧退款文案与余额页需跨仓 Brief 对齐。
- `ma-5` 必须**原子替换**钱包 Credit 调用：同一改动内落退款流水并移除钱包腿，
  配「一个订单的同一笔现金只允许一条退款腿成功」的不变量测试 —— 否则就是重复返还（Program 风险 R1）。
- 混合支付单（`payment_mode=3`）两腿分别退，沿用 ADR-0019 的「两腿并列、互不净额」。

## 关联

- 取代：ADR-0015
- 配套（独立决策，**待批**）：[`0021-mall-reverse-fulfillment-stock-restore.md`](./0021-mall-reverse-fulfillment-stock-restore.md)
- Slice：`plans/slices/ma-5-refund-original-channel-mock.md`（待出）
- Program：`plans/2026-11-25-mall-aftersales-program.md`

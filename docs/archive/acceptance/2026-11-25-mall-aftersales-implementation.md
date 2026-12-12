---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# Acceptance Record — mall-aftersales（ma-1..ma-9 + ma-X2）

- 日期：2026-11-25
- 范围：`plans/2026-11-25-mall-aftersales-program.md` 的 ma-1 / ma-2（复核）/ ma-3 / ma-4 / ma-5 / ma-6 / ma-7 / ma-8 / ma-9 / ma-X2
- 工作树：`/Users/qpy/Desktop/github/my_go_study`（main，未 commit）
- 指令来源：用户「全部实施，执行完毕后告诉我」（2026-11-25）

## status: **Degraded**

note：后端对象与链路已落地并通过单测/集成；降级原因有三，均为已知边界而不是隐藏缺口：

1. 微信/支付宝退款只落 **mock** 退款单（ADR-0020 人批口径），未调真实渠道退款 API。
2. Apple / 华为 IAP 的支付与退款一律**显式拒绝**（`ErrIAPPaymentUnsupported` / `ErrIAPRefundUnsupported`），不假成功。
3. `ma-X1` Flutter 支付 pending 适配未做 —— 目标仓 `../../my_ai_project` 在本机不存在，记 **Deferred**。

## 落地对象

| 能力 | 入口 | 状态 |
|------|------|------|
| 库存台账 | `wys_mall_stock_log`，支付扣减 biz 1 / 取消回补 biz 2 / 退货回补 biz 3 / 后台调整 biz 4 | Migrated |
| 已付取消回补 | `CancelPaidOrder`：同事务回补实体库存、回收已发兑换码（不可回收整单失败）、余额/积分或原路退款 | Migrated |
| 下单锁库存 | `PayOrderLocal` 支付时 `stock_qty -= qty` 且 `locked_qty = GREATEST(locked_qty-qty,0)`；`CreateOrder` 原子预占；`CancelUnpaidOrder` 释放；货架可售 = `stock_qty - locked_qty` | Migrated |
| 退货政策 | `ResolveReturnPolicy`（子类目→父类目→`category_id=0`）+ `CheckReturnEligibility` reason codes | Migrated |
| Return 主链路 | 申请/列表/详情/撤销/寄回/商家审核/收货 | Migrated |
| Shipment | 商家建发货单（可自动带剩余实体行）/买家查/买家签收 | Migrated |
| Refund | 原路：余额入钱包、微信/支付宝 mock 成功、积分腿独立；`out_refund_no` 幂等 | Degraded（渠道 mock） |
| 后台管理 | 商品改/删、SKU 改/删（库存调整写 biz 4 流水）、退货政策读/写 | Migrated |
| 商家订单 | 门店订单列表/详情 | Migrated |
| HTTP | 21 条新路由（buyer/staff/manage），权限 `mall.aftersales.write` / `mall.catalog.write` | Migrated |

## 关键行为

- **取消已付**：先 `LockOrderForSettle`，再回补库存/回收码/退款；兑换码必须恰好 `qty` 且全为已发，否则 `ErrCodeNotRecoverable` 整单回滚。
- **退货收货**：回补库存（政策 `restock_on_refund=1`）、写 biz 3 流水、累加 `order_item.returned_qty`、退款、退货单完成、订单全退时关单。
- **退款幂等**：`(payment_channel, out_refund_no)` 先查后插，重复插入唯一键冲突按「已存在」处理；生产库另有 partial unique index 兜底。
- **IAP 闸门**：`settleLocal` 与 `issueRefund` 均在渠道归一后拦截，避免假成功。

## 实测（原始输出）

工具链：`GOTOOLCHAIN=local /usr/local/go/bin/go`（默认 go1.27.3 编不过 grpc，属既有锁区问题）。

```
$ go -C app test ./internal/mall/ ./internal/delivery/http/router/ -count=1
ok  	app/internal/mall	0.996s
ok  	app/internal/delivery/http/router	1.642s

$ go build all
=== build all OK ===

$ go -C app test -tags=integration ./internal/mall/ -count=1   # scratch 库 p03_it
ok  	app/internal/mall	9.635s
```

集成用例新增：

- `TestAftersalesCancelRestoresStockAndCodes`：取消已付混合单（实体 + 兑换码）→ 库存 5→6、码 `status=0` 且 `order_item_id IS NULL`、余额退回、`refunded_amount=5.00`、退款单 1 条。
- `TestAftersalesConcurrentCancelRestoresOnce`：5 路并发取消 → 库存只 +2、余额只退一次、退款单 1 条、库存流水 `Σdelta=+2`。
- `TestAftersalesReturnCompleteRefundsAndRestocks`：退货收货 → 库存 1→2、`returned_qty=1`、订单关单、余额退回、退货单 Completed。

### 迁移验证（scratch 库 `ma_verify`）

- `mall_schema.sql` + `20261125110000_mall_aftersales.up.sql`：17 张 `wys_mall_%`，`locked_qty` 存在，`mall.aftersales.write` 权限种子 1 条。
- `down.sql`：6 张新表与 `locked_qty` 计数均为 0。
- 再次 up：6 表 / 1 列恢复，up/down 幂等。
- 双真相源：`TestMallSchemaParity` / `TestMallSchemaDownCoversUp` 通过。

## 未做 / Deferred

- **ma-X1 Flutter**：`../../my_ai_project` 不存在，跨仓支付 pending 适配无法实施；接口契约已在后端就绪。
- 真实微信/支付宝退款 API、真实物流轨迹、多包裹/多仓：按 Program 显式不做。
- IAP 退款：显式拒绝，待 IAP 专项。
- 退款渠道 mock 的渠道侧对账文件未做（Program 不做）。

## 残留风险

- 兑换码回收后买家可能已在订单详情看到明文码，存在「码已回收但用户已知」争议态；需产品拍板是否禁止此类单取消。
- 超卖风险未彻底消除：`CreateOrder` 预占已挡并发，但未付订单长期占用 `locked_qty` 仍未做超时释放任务（ADR-0021 后果段）。
- 生产库 partial unique index 与 AutoMigrate 形态不同；集成测试靠先查后插，生产靠索引兜底，两形态都已验证语法/行为，但未做真实渠道回调并发压测。
- 未 commit、未 push（AGENTS.md：仅人指令）。

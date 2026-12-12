# Slice — ma-1-stock-restore-on-cancel

> 前置门：**`docs/adr/0021` 未批不得动工**（Program §5 阻塞项）。本 Brief 待人批。

## Slice Brief

- SOURCE_MODULE: `app/internal/mall`（`CancelPaidOrder`、`service.go:766-790` 退款链）、`model/entity/mall.go`
- TARGET_MODULE: 同一批文件 + 新增 `wys_mall_stock_log` 台账
- Source entry: `repo_postgres.go:536-581`（`CancelPaidOrder`）、`repo_postgres.go:323-331`（扣减侧，**只读参考**）、`service.go:753`（未付取消）、`service.go:766`（已付取消）、`repository.go:76-79`（`LockOrderForSettle` 注释）
- Target entry: `CancelPaidOrder` 事务体内新增回补段；`model/entity/aftersales.go` 若 ma-2 未落则本片只加 `WysMallStockLog` 一个实体
- **本轮 ONLY**（4 项，全做完才算可验收）:
  1. **回补库存**：`CancelPaidOrder` 在**同一 `txdb` 事务内**按 `wys_mall_order_item` 逐行 `stock_qty += qty`，仅限 `kind=0 实体`；虚拟商品行跳过。行锁顺序沿用既有纪律：先 `LockOrderForSettle` 拿订单行锁，再动库存。
  2. **回收兑换码**：该订单行 `status=1 已发` 的 `wys_mall_virtual_code` 恢复为 `0 未用` 并清空 `order_item_id`；若存在 `status` 不可回收的码 → **整单拒绝取消**，返回新错误哨兵 `ErrCodeNotRecoverable`，绝不静默部分回补。
  3. **幂等闸门**：以「本订单是否已回补过」为唯一判据（沿用 `PayOrderLocal` 的 `alreadySettled` 思路，落 `wys_mall_stock_log` 存在性检查或订单状态 CAS 之一，二选一并在注释写明选了哪个及为什么）。并发下 `CancelPaidOrder` × N、以及「取消」与后续退货通过并发到达，库存只补一次。
  4. **留痕**：新增 `wys_mall_stock_log`（`log_id, sku_id, order_id, order_item_id, delta, reason, actor_user_id, created_at`）与实体；回补与扣减两侧**都**写这条台账，使 `stock_qty` 可被 SQL 全量反推（扣减侧写入不得改变既有 CAS 结果）。
- 不做:
  - **不引入 `locked_qty` / 下单锁库存**（那是 `ma-9`，未批口径）
  - **不改退款资金路径**：钱包 Credit / 积分 Credit 的既有算式与调用点本片一字不动（ADR-0020 的落地归 `ma-5`）
  - 不改 `PayOrderLocal` 的扣减算式与 `WHERE stock_qty >= ?` 条件
  - 不动 `service.go:347` 下单预检
  - 不做退货（Return）任何代码 —— 表在 ma-2，链路在 ma-4
  - 不新增 HTTP 路由、不动 `router.go` / `handler.go`（本片纯仓储 + Service 内部）
  - 不动 `app/internal/payment/**`、`transactions`（h6b）、`go.mod`/`go.sum`（h2）、`model/entity/im.go`/`schemaboot*`（h10/h5）
  - 不 commit、不 push
- 验收:
  - [ ] 取消已付实体单后，SQL 复证 `stock_qty` 回到扣减前的值
  - [ ] 取消已付虚拟单后，兑换码 `status=0` 且 `order_item_id IS NULL`
  - [ ] 兑换码不可回收时整单取消失败，且**库存与订单状态一起回滚**（无部分回补中间态）
  - [ ] 并发用例：同单 5 路并发取消 → `stock_qty` 只加一次（integration 测试，非 mock 断言）
  - [ ] 「取消」与「退货式回补」两条路径并发不双补（若 ma-4 未落，则以同函数双调用 + 幂等闸门证明，并在 record 注明覆盖边界）
  - [ ] 未付取消**不回补**的行为保持不变（回归测试锁死，防止有人顺手「对称」改错方向）
  - [ ] `wys_mall_stock_log` 满足 `stock_qty = 初值 - Σ扣 + Σ回补`，测试或 SQL 二选一证明
  - [ ] acceptance-record 登记残留：**超卖风险未解决**（下单不占库存）、**已发放后被回收的码买家可能已知**
  - [ ] 状态词只用五态；只改后端未跨仓 → 按实际达标情况写 `Migrated`（若三项 ONLY 全绿且无跨仓半段）或 `Degraded` + note
- 文件白名单:
  - `app/internal/mall/repo_postgres.go`
  - `app/internal/mall/service.go`（**仅限**取消链的调用顺序与错误传递；`516-528` 分流段与 `766-790` 资金段不改）
  - `app/internal/mall/repository.go`（新增哨兵与仓储方法签名）
  - `app/internal/mall/*_test.go`（新增 + 修改）
  - `model/entity/mall.go`、`model/entity/aftersales.go`（仅 `WysMallStockLog`）
  - `migrations/20261125*__mall_stock_log.{up,down}.sql` + `app/internal/repository/postgres/sql/mall_schema.sql`（**两侧同名同形**）
  - `docs/archive/acceptance/2026-11-25-ma-1-stock-restore-on-cancel.md`
  - `docs/reference/placeholder-inventory.md`（追加式）
  - `plans/slices/ma-1-stock-restore-on-cancel.md`（仅 Context Card）
- 文件黑名单:
  - `app/internal/payment/**`、`app/internal/transaction/**`、`app/internal/usecase/**`
  - `app/internal/mall/router.go`、`app/internal/mall/handler.go`、`app/internal/delivery/http/router/**`
  - `app/cmd/api/main.go`、`app/cmd/worker/main.go`（本片无需装配改动；若确实需要，停下报 Blocked）
  - `docs/adr/**`（0021 是 coordinator 代笔的决策记录，只读引用）
  - `app/go.mod`、`app/go.sum`
  - Flutter 仓（跨仓另开 Brief）
- 验证命令:
  - `go -C app test ./internal/mall/ -run 'Cancel|Stock|Restore|Reclaim|Concurrent' -count=1`
  - `go -C app test ./internal/mall/ -tags=integration -run 'Concurrent.*Restore' -count=1`（连 scratch 库 `ma1_it`，`P03_PG_DBNAME=ma1_it`；**绝不连业务库 `my_go_study`**）
  - `go -C app test ./internal/mall/ -count=1`（全量回归，证明正向链路未受影响）
  - `GOTOOLCHAIN=local go build all`（默认 go1.27.3 下 exit 1 与本片无关，见 current.md 工具链节）
  - 迁移两侧同名复证：`make migrate-up` + `make migrate-down` + 两形态（migrate 建库 / `auto_migrate=true` 从零建），`grep -c 42704` 必须为 0、`pg_indexes` 零重复索引（h10 的硬口径）
  - 台账一致性 SQL（scratch 库）：`select sku_id, sum(delta) from wys_mall_stock_log group by sku_id;`
- 证据: `docs/archive/acceptance/2026-11-25-ma-1-stock-restore-on-cancel.md`

## Context Card — ma-1-stock-restore-on-cancel

- 已完成（2026-11-25）：同事务回补实体库存、回收已发兑换码（不可回收整单回滚）、
  扣减/回补两侧写 `wys_mall_stock_log`（biz 1/2）；幂等由 `LockOrderForSettle` 状态 CAS 保证。
  证据：`docs/archive/acceptance/2026-11-25-mall-aftersales-implementation.md`。
- 未做/Deferred：IAP 退款显式拒绝；渠道退款 mock；兑换码「买家已知」争议态待人裁。
- 关键文件:
  - `app/internal/mall/repo_postgres.go`（`CancelPaidOrder` / `PayOrderLocal` / `CancelUnpaidOrder`）
  - `app/internal/mall/service.go`（取消链、`issueRefund` 调用）
  - `app/internal/txdb/txdb.go`（事务传递）、`app/internal/mall/repository.go`（行锁端口）
- harness: `go build all` OK；`go -C app test ./internal/mall/ ./internal/delivery/http/router/` OK；
  `-tags=integration ./internal/mall/`（scratch 库 `p03_it`）OK，含 5 路并发取消。
- 下一 Slice 建议:
  - ma-2 落 `wys_mall_shipment` / `wys_mall_return*` / `wys_mall_return_policy` 与启用 `wys_mall_category`
  - ma-9 若批，则把本片第 3 项的幂等闸门从「订单状态 CAS」升级为「锁定量释放」
- 已知坑:
  - **方向别搞反**：`CancelUnpaidOrder` 不回补是**正确**的（库存在 `PayOrderLocal` 才扣，不在下单时扣）。看到「取消没还库存」就顺手对称改未付路径 = 凭空加库存 = 超卖，判不合格。
  - 回补必须与订单状态翻转**同事务**，且必须在 `LockOrderForSettle` 之后；否则两个并发支付/取消会各自补一次。
  - 幂等判据只能有**一个**来源（台账存在性 or 状态 CAS），两个都写会导致「第一个失败回滚但第二个已提交」的错乱。
  - 两侧建表真相源（`migrations/` 与 `repository/postgres/sql/mall_schema.sql`）不同形 → `auto_migrate` 静默 `42704`（`BestEffort` 会吞掉），h10 已实证，勿依赖 health 绿。
  - 业务库 `my_go_study` 只允许 `SELECT`；集成测试连 scratch 库。
  - `go build all` 需 `GOTOOLCHAIN=local`，否则 grpc/x-net 的 `TrailerPrefix` 报错会被误当成本片改动引起的。

# Program — mall-aftersales（商城逆向履约与售后域补齐）

> 立项：2026-11-25 ｜ 状态：**已实施（2026-11-25，用户指令全量落地；待人逐条复核）** ｜ 角色：planner/coordinator（规划时零 `.go` 改动）
> 来源：微信文章《企业级 AI Agent：AI Coding + Ontology + Harness + FDE》的**对象清单**部分。
> 人裁范围：**只做业务对象缺口**（Shipment / Return / Refund / Inventory / Policy），
> **不做** Ontology 查询层 / Agent 工具 / Harness / Evaluation 这四层。

## §背景 — 为什么这么切

对照文章的电商核心对象表逐一取证，本仓库商城（`app/internal/mall/` 3644 行 + `app/internal/payment/` 3213 行）
的正向链路（目录→购物车→下单→四渠道支付→履约→T+1 对账）已经达标，**逆向链路是空的**：

| 文章对象 | 本仓库实测 | 证据 |
|---|---|---|
| Customer / Product / SKU / Order / OrderItem / Payment | ✅ 齐全 | `wys_mall_*` 11 表 |
| **Refund** | ⚠️ `wys_mall_refund` **预留表零写入路径**；退款实际走钱包 Credit | `service.go:766-790` |
| **Return** | ❌ 无表、无状态机、无接口 | 全仓 grep 零命中 |
| **Shipment** | ❌ **完全没有**：实体商品只有收货人三字段快照，无运单、无签收 | 11 表清单 |
| **Inventory** | ❌ **已付取消不回补库存 = 库存泄漏**；无锁定库存、无仓库维度 | 见下「两处更正」 |
| **Policy** | ❌ 无退货政策；`wys_mall_category` 预留表零代码路径 | 无 repo 方法 |
| 后台管理端 | ❌ 只有 create，无改价/上下架/发货/审核；无 admin 路由与权限键 | `grep -rn admin app/internal/mall/` **零命中** |

### 两处更正（推翻 coordinator 上一轮的说法，必须记下来）

1. **ADR-0015 不管库存**。`docs/adr/0015-mall-cny-refund-to-wallet.md` 通篇只裁定「退款资金去向（钱包 vs 原路）」，
   一字未提库存与兑换码。我上一轮把「取消已支付订单不回补库存、不回收兑换码」归因给 ADR-0015 —— **误标**。
   库存回补是一个**尚未立 ADR 的开放决策**，不是被既有决策批准的现状 → 另出 `docs/adr/0021`（**待批**）。

2. **库存是在「支付」时扣的，不是「下单」时**，所以缺陷性质与我上一轮说的相反：
   - `repo_postgres.go:323-324` 的 CAS 扣减位于 **`PayOrderLocal`**（`:285-488`）事务内；
   - `service.go:347` 只是下单**预检**（读 `stock_qty` 比较），不锁定、不扣减；
   - → `CancelUnpaidOrder`（`:489-534`）不回补库存是**正确的**（没扣过，无东西可还）；
   - → `CancelPaidOrder`（`:536-581`）不回补是**真缺陷**：它只翻状态 + 写 `wys_mall_order_log`，
     `stock_qty` 已扣却永久不还 ⇒ **少卖型库存泄漏**，且已发放的 `wys_mall_virtual_code` 也不回收。

## §目标

1. 把 Shipment / Return / Refund / Policy 从「不存在」变成一等对象（有表、有状态机、有接口）。
2. 修掉库存泄漏：逆向动作（取消已付 / 退货通过）必须回补库存并回收兑换码。
3. 退款语义从「进钱包」改为「原路退回」，渠道侧 **mock 但形状与真实一致**（人批）。
4. 补齐后台管理端（手录物流与审核退款的前置，不再是可选项）。

## §不做（显式拒绝，防扩范围）

- **Ontology 查询层 / 统一 context 端点**（人本轮不批）。
- **Agent 工具、Eino 链路改造、Harness 留痕、Evaluation 集、Canary**（人本轮不批）。
- **不引入 RDF / OWL / SPARQL / Jena**：单一 Postgres、对象 < 12 个，文章自己留了口子。
- **不接真实渠道退款 API**（微信 refund / alipay trade.refund 仅 mock）。
- **不改正向支付主路径**：`PayOrderLocal` 与 `service.go:660-730` 的算式在 ADR-0019 口径② 下是正确的，
  任何「先算抵扣再收现金」= 二次打折 / 反向资损，判不合格。
- **不动 `transactions` 单位**（h6b 锁区）、不动 `go.mod`/`go.sum`（h2 锁区）。
- 不做购物车页、地址簿联动、多仓库/多包裹（本轮表结构预留位但不实现）。

## §Epic 队列

单个 Epic：[`plans/epics/mall-aftersales.md`](./epics/mall-aftersales.md)（差距表 + Slice backlog + 文件锁）。

派发顺序（队首可派 = ma-1 / ma-2，文件锁互不重叠）：

```text
ma-1 库存回补与兑换码回收（修缺陷，独立）      ── 无依赖，队首
ma-2 售后域 schema 与实体（5 新表 + 启用 category）── 无依赖，队首（与 ma-1 并行）
ma-3 退货政策表 + 资格判定（纯后端规则）        ── dep ma-2
ma-4 退货申请 Return 主链路                    ── dep ma-2, ma-3
ma-5 退款原路退回（mock 渠道，取代 ADR-0015）    ── dep ma-4（+ 解锁 payment 域）
ma-6 发货与 Shipment 手录/查询                 ── dep ma-2
ma-7 商品/SKU 管理端读改写                     ── dep ma-2
ma-8 卖家订单列表/详情 + 售后审核权限锚点        ── dep ma-7, ma-4
ma-9 下单锁库存（locked_qty）                  ── 待批（口径变更，非缺陷）
ma-X1 Flutter 渠道支付 pending 适配（跨仓）     ── 独立，建议插队
```

## §决策记录

| ADR | 内容 | 状态 |
|---|---|---|
| [`0020`](../docs/adr/0020-mall-original-channel-refund.md) | 退款按原路退回；渠道 mock | **人批（2026-11-25）**，取代 0015 |
| [`0021`](../docs/adr/0021-mall-reverse-fulfillment-stock-restore.md) | 逆向履约必须回补库存 / 回收兑换码 | **待批** |
| 0015 | CNY 退款进钱包 | **Superseded by 0020**（文件保留 + 加 superseded 标注） |

## §风险

| # | 风险 | 处置 |
|---|---|---|
| R1 | 改退款路径造成**资金重复返还**（钱包 Credit 与原路退款并存一段时间） | ma-5 必须原子替换：落退款流水的同事务内**移除**钱包 Credit 调用，并出「同一订单退款只有一条腿成功」的不变量测试 |
| R2 | 存量已进钱包的历史退款追溯回滚会把用户余额搞乱 | **明确不回滚**（ADR-0020 §后果），只在文档与 placeholder-inventory 登记口径切换日 |
| R3 | 两侧建表真相源不同形（`migrations/` vs `app/internal/repository/postgres/sql/mall_schema.sql`）→ `auto_migrate` 静默 `SQLSTATE 42704` | h10 已踩过：ma-2 验收必须**两形态实跑** + `pg_indexes` 零重复 |
| R4 | 新增路由打破路由基线快照测试 | `app/internal/delivery/http/router/domain_routes_test.go:110-134` 必须在同一改动内更新，否则 CI 红 |
| R5 | 后台管理端权限键不存在，误用 `mall.catalog.write` 承载发货/退款审核 | ma-8 专门裁定权限锚点；在此之前 ma-6/ma-7 的写接口只挂到 catalog.write 并在 acceptance-record 标注降级 |
| R6 | 无真实物流数据源，`query`/签收判定拿不到 `SIGNED` | 人裁定：**自建 + 后台手录**。ma-6 必须让「未签收」成为默认态，政策判定遇缺数据时**判不合格**而非放行（no-silent-accept） |
| R7 | `go build all` 在默认 go1.27.3 下 exit 1（x/net `TrailerPrefix`，与本片无关） | 各 Slice 验证命令统一带 `GOTOOLCHAIN=local`；见 `.harness/changes/current.md`「工具链」节 |

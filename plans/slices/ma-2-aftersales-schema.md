# Slice — ma-2-aftersales-schema

> 前置门：本 Brief 待人批。与 `ma-1` 白名单零重叠，可同批并行派发。

## Slice Brief

- SOURCE_MODULE: `migrations/`、`app/internal/repository/postgres/sql/mall_schema.sql`、`model/entity/mall.go`
- TARGET_MODULE: 售后域 5 张新表 + 1 张预留表启用 + 2 张既有表补列，以及对应 entity
- Source entry: `migrations/20260921180000_mall_schema.up.sql`（229 行，11 表基线）、`migrations/20261104160000_payment_ledger.up.sql`（幂等锚点写法参考）、`model/entity/mall.go`（表名常量 + 状态常量惯例）
- Target entry: `model/entity/aftersales.go`（新建，售后域实体集中处）+ `migrations/20261125*__mall_aftersales_schema.{up,down}.sql`
- **本轮 ONLY**（4 项，全做完才算可验收）:
  1. **建 5 张表**（`wys_` 前缀，AGENTS.md §表命名硬规则）：
     - `wys_mall_shipment`：`shipment_id` PK、`order_id`、`store_id`、`carrier`（文本，手录）、`tracking_no`、`status`（0 待发出 / 1 已发出 / 2 已签收 / 3 异常）、`signed_at`、`operator_user_id`、`created_at/updated_at`；部分唯一 `uq(order_id, tracking_no) WHERE tracking_no <> ''`
     - `wys_mall_return`：`return_id` PK、`return_no` 唯一、`order_id`、`buyer_user_id`、`store_id`、`reason_code`、`reason_text`、`status`（0 待审核 / 1 通过待寄回 / 2 已收货 / 3 退款中 / 4 已完成 / 5 已拒绝 / 6 已撤销）、`refund_amount numeric(10,2)`、`refund_points bigint`、`policy_snapshot jsonb`、`reviewer_user_id`、`reviewed_at`、`completed_at`
     - `wys_mall_return_item`：`return_item_id` PK、`return_id`、`order_item_id`、`sku_id`、`qty` CHECK > 0、`line_amount`、`line_points`（**行级**，为部分退款留位）
     - `wys_mall_return_log`：`log_id` PK、`return_id`、`from_status`、`to_status`、`actor_user_id`、`note`（只追加，对齐 `wys_mall_order_log` 形态）
     - `wys_mall_return_policy`：`policy_id` PK、`store_id`、`category_id`、`product_kind`、`returnable bool`、`window_days int`、`max_refund_ratio numeric(5,2)`、`requires_review bool`、`status`、`updated_at`；部分唯一 `uq(store_id, category_id, product_kind)`
  2. **启用 `wys_mall_category`**：本片只补 entity + 列校验口径（`parent_id` 自引用、`status`、`sort`），并在 `docs/mall-aftersales-schema.md` 写明「政策挂类目」的外键语义（**不建物理外键**，沿用全仓无 FK 的既有做法）
  3. **补两张既有表**：`wys_mall_refund` 加 `out_refund_no`（唯一，幂等锚点）、`refunded_amount`、`reason`、`operator_user_id`、`succeeded_at`；`wys_mall_payment` 加 `refunded_amount numeric(10,2) DEFAULT 0`（部分退款需要）
  4. **两侧真相源同形**：上述 DDL 同步落到 `app/internal/repository/postgres/sql/mall_schema.sql`，索引/唯一约束**两侧同名**；`.down.sql` 真能还原（DROP 顺序与依赖相反）
- 不做:
  - **不写任何仓储/Service/handler 代码** —— 表建了没代码是本片预期态，登记为 `Placeholder` 而非自称完成
  - 不建物理外键、不做数据回填（新表初始为空）
  - 不改 `wys_mall_order` / `wys_mall_order_item` / `wys_mall_sku` 的任何既有列与 CHECK
  - 不动 `app/internal/payment/**` 的两张 `wys_payment_*` 表
  - 不做多仓库 / 多包裹 / 拆单建模（`shipment` 已是 1:N 形状，够用；再加 `warehouse_id` 属未批范围）
  - 不 seed 政策数据（`ma-3` 或后台 `ma-7` 负责）
  - 不动 `ma-1` 锁区的 `repo_postgres.go` / `service.go` / `repository.go`
  - 不 commit、不 push
- 验收:
  - [ ] 5 张新表 + 2 处补列在 **migrate 建库** 与 **`auto_migrate=true` 从零建** 两种形态下**字段与约束一致**，且两侧 `grep -c 42704` = 0、`pg_indexes` 零重复索引
  - [ ] `make migrate-down` 真跑成功并回到改前结构（贴真实输出，不许靠 `auto_migrate` 成功与否推断）
  - [ ] entity 落 `model/entity/aftersales.go`：表名常量、状态常量（每态带注释语义）、JSON 字段 snake_case，对齐 `model/entity/mall.go` 的写法
  - [ ] 所有状态枚举列有 `CHECK` 约束，`qty`/`refund_amount` 有非负/正值约束（`wys_mall_refund.amount CHECK > 0` 的先例）
  - [ ] `wys_mall_return` 支持**部分退款**：行级 `return_item` 金额相加 ≤ 订单行实付，SQL 层有可校验路径（约束或查询口径写进文档）
  - [ ] `docs/mall-aftersales-schema.md`：对象图（Order → Return → ReturnItem → Refund、Order → Shipment）、每列语义、状态机迁移表、`sku_id` vs `sku_code` vs 兑换码的标识口径
  - [ ] `docs/reference/placeholder-inventory.md` 登记「5 表已建、零读写路径」= **`Placeholder`**（这是本片唯一合法完成态，除非同批带上 ma-4）
  - [ ] 路由基线测试不受影响（本片不加路由，`domain_routes_test.go` 应零改动 → 用它证明没扩范围）
- 文件白名单:
  - `migrations/20261125*__mall_aftersales_schema.{up,down}.sql`（新建）
  - `app/internal/repository/postgres/sql/mall_schema.sql`
  - `model/entity/aftersales.go`（新建）
  - `model/entity/mall.go`（仅新增 refund/payment 补列对应的字段）
  - `docs/mall-aftersales-schema.md`（新建）
  - `docs/archive/acceptance/2026-11-25-ma-2-aftersales-schema.md`
  - `docs/reference/placeholder-inventory.md`（追加式）
  - `plans/slices/ma-2-aftersales-schema.md`（仅 Context Card）
- 文件黑名单:
  - `app/internal/mall/**`（任何 `.go` —— 本片不写仓储与 Service，守 R3/文件锁）
  - `app/internal/payment/**`、`app/internal/transaction/**`
  - `app/internal/delivery/http/router/**`、`app/internal/mall/router.go`
  - `app/cmd/**`
  - `docs/adr/**`
  - `app/go.mod`、`app/go.sum`、`model/entity/im.go`、`schemaboot*`（h10/h5/h2 锁区）
- 验证命令:
  - `make migrate-up && make migrate-down && make migrate-up`（真实输出贴进证据；`.down.sql` 必须真能还原）
  - 形态 A（迁移建库）：新建 scratch 库 `ma2_mig` → `make migrate-up` → `\d+ wys_mall_return` 等逐表贴结构
  - 形态 B（autoMigrate 建库）：新建 scratch 库 `ma2_boot` → `APP_ENV` 指过去起 API → `grep -c 42704` 日志为 0
  - 两侧一致性：`docker exec … psql -Atc "select table_name, column_name, data_type, is_nullable from information_schema.columns where table_name like 'wys_mall%' order by 1,2;"` 两库各跑一次并 `diff`
  - 重复索引复证：`select indexname from pg_indexes where tablename like 'wys_mall%' …`（h10 口径）
  - `GOTOOLCHAIN=local go build all`、`go -C model test ./... `（若加 entity 单测）
  - 路由零改动证明：`go -C app test ./internal/delivery/http/router/ -count=1` 且 `git diff --name-only` 不含 `router.go`
- 证据: `docs/archive/acceptance/2026-11-25-ma-2-aftersales-schema.md`

## 范围调整（落地时确定，2026-11-25）

- **「启用 `wys_mall_category`」移出本片 → 移交 ma-7**。
  原因：类目要真正可用必须同时改 `handler.go` / `service.go` / `repo_postgres.go`
  的目录读写面（`CreateProduct` 现在根本没有 `category_id` 入参），
  而 `repo_postgres.go` 受 Epic 文件锁串行（ma-1→4→5→6），ma-2 只持 DDL/实体锁。
  ma-7 已把「商品挂类目 + 类目列表」列入自己的 ONLY 清单。
- **本片顺带修掉存量缺陷 D-1**（已付订单取消被 `chk_wys_mall_order_channel_when_paid` 拦死，
  临时库已复现 SQLSTATE 42809），否则 ma-1 / ma-5 的取消与退款链路无法落库。
  取证与修法见 `docs/archive/acceptance/2026-11-25-ma-2-aftersales-schema.md`。
- 实测状态：`Migrated`（DDL + 实体 + 双真相闸门），域能力仍 `Placeholder`（0 路由）。

## Context Card — ma-2-aftersales-schema

- 已完成:（待 executor 填）
- 未做/Deferred:
- 关键文件:
  - `migrations/20260921180000_mall_schema.up.sql`（11 表基线与约束写法）
  - `app/internal/repository/postgres/sql/mall_schema.sql`（245 行第二真相源，**必须同步**）
  - `migrations/20261104160000_payment_ledger.up.sql`（唯一索引 + 幂等锚点惯例）
- harness: post ok? — 待填
- 下一 Slice 建议:
  - ma-3 消费 `wys_mall_return_policy`；ma-4 消费 `wys_mall_return*`；ma-6 消费 `wys_mall_shipment`
- 已知坑:
  - **两侧真相源**是本片最大的坑：只改 `migrations/` 会让 `auto_migrate` 形态缺表，只改 `sql/mall_schema.sql` 会让迁移库缺表，且 `BestEffort` 会**静默吞掉** `SQLSTATE 42704`（h10 已实证）。验收必须两形态都实跑。
  - 业务库 `my_go_study` 只允许 `SELECT`，**禁止对它跑任何 DDL**；迁移复验一律在 scratch 库。
  - `notify_raw` 教训（payment 域）：渠道原始报文若可能非 JSON（微信 XML），列要用 `text` 不要 `jsonb`，否则 `SQLSTATE 22P02`。本片 `policy_snapshot` 是本程序生成的 JSON，可用 `jsonb`。
  - 无物理外键是全仓既有选择，本片不要擅自加 FK，也不要改既有表的 FK。
  - `wys_mall_refund.amount CHECK > 0` 已存在，补列时不要把它 `ALTER` 没了（`.down.sql` 要能还原 CHECK）。

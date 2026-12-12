# Epic — mall-aftersales

> Program: [`plans/2026-11-25-mall-aftersales-program.md`](../2026-11-25-mall-aftersales-program.md) ｜ 状态：**待批**
> 目标状态词只用五态（`.harness/rules/status-enums.md:5`）：`Migrated | Degraded | Placeholder | Deferred | Removed`。
> 跨仓未完成一律 `Degraded` + note，不用 `Partial`（该冲突仍待人裁，见 current.md:80、104）。

## §1 差距表（对象 × 能力）

| 对象 | 表 | 实体 | 仓储 | Service | HTTP | 测试 | 本轮目标状态 |
|---|---|---|---|---|---|---|---|
| Shipment | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ma-2 建表 / ma-6 全链路 |
| Return | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ma-2 建表 / ma-4 全链路 |
| ReturnItem | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ma-2 建表 / ma-4 |
| ReturnPolicy | ❌ | ❌ | ❌ | ❌ | ❌ | ❌ | ma-2 建表 / ma-3 判定 |
| Refund | ⚠️ 预留 | ⚠️ 有实体无写 | ❌ | ❌ | ❌ | ❌ | ma-5 启用写入 |
| Inventory | ⚠️ 只有 `stock_qty` | ⚠️ | ⚠️ 只扣不加 | ⚠️ | ❌ | ⚠️ | ma-1 回补；ma-9 锁定（待批） |
| Category | ⚠️ 预留表零代码 | ⚠️ | ❌ | ❌ | ❌ | ❌ | ma-3 启用（政策挂类目） |
| 后台管理端 | — | — | — | ❌ | ❌ | ❌ | ma-7 / ma-8 |

## §2 Slice backlog

| id | 标题 | 依赖 | 锁区（白名单主目录） | 状态 |
|---|---|---|---|---|
| `ma-1` | 取消已付订单回补库存 + 回收兑换码 | — | `app/internal/mall/` | Brief 已出，待人批 |
| `ma-2` | 售后域 schema 与实体（5 新表 + 启用 category + refund 补列） | — | `migrations/`、`model/entity/`、`app/internal/repository/postgres/sql/` | Brief 已出，待人批 |
| `ma-3` | 退货政策与资格判定 `checkReturnEligibility` | ma-2 | `app/internal/mall/`（新 `policy.go`）、`model/entity/` | Brief 已出，待人批 |
| `ma-4` | Return 主链路（买家申请 / 店员审核 / 状态机） | ma-2, ma-3 | `app/internal/mall/`（新 `aftersales_*.go`） | 待出 Brief |
| `ma-5` | 退款原路退回（mock 渠道，落地 ADR-0020 取代 0015） | ma-4 | `app/internal/payment/`、`app/internal/mall/` | 待出 Brief |
| `ma-6` | Shipment 手录发货 + 买家查询 + 状态推进 | ma-2 | `app/internal/mall/` | 待出 Brief |
| `ma-7` | 商品/SKU 管理端读改写（列表/上下架/改价/软删）+ **类目挂接**（`CreateProduct` 收 `category_id`、`GET /mall/stores/:id/categories`） | ma-2 | `app/internal/mall/` | 待出 Brief |
| `ma-8` | 卖家订单列表/详情 + 售后审核权限锚点 | ma-7, ma-4 | `app/internal/access/`、`app/internal/mall/` | 待出 Brief |
| `ma-9` | 下单锁库存（`locked_qty` + 超时释放） | ma-1 | `app/internal/mall/`、`model/entity/` | **待批口径**（非缺陷，行为变更） |
| `ma-X1` | Flutter 渠道支付 pending 分支适配 | — | Flutter `features/mall/` | 跨仓 Brief，待出 |
| `ma-X2` | IAP（渠道 3/4）gate 掉假成功 | — | `app/internal/mall/service.go:516-528` | 待出 Brief（placeholder-inventory #20） |

## §3 文件锁（防并发抢同一文件）

| 文件 / 目录 | 独占片 | 说明 |
|---|---|---|
| `app/internal/mall/repo_postgres.go` | ma-1 → ma-4 → ma-5 → ma-6 串行 | 同一文件，**不可并行**；ma-2 不碰 |
| `migrations/*` + `app/internal/repository/postgres/sql/mall_schema.sql` | **仅 ma-2** | 建表单一入口，避免两侧真相源漂移（R3） |
| `model/entity/mall.go` | ma-2（新列）→ ma-3（政策） | ma-1 只读引用常量 |
| `model/entity/aftersales.go` | **仅 ma-2 新建**，ma-3/4/5/6 追加需串行 | — |
| `app/internal/payment/**` | **仅 ma-5**（h8/h6b 已收口，本片显式解锁） | 其余片列入黑名单 |
| `app/internal/mall/router.go` + `domain_routes_test.go` | ma-4 → ma-6 → ma-7 → ma-8 串行 | 路由基线快照必须同改动更新（R4） |
| `app/internal/access/**` | **仅 ma-8** | 权限锚点 |
| `docs/adr/**` | coordinator 代笔，executor 只读 | h9 惯例 |
| `app/cmd/api/main.go` | ma-4 → ma-5 → ma-8 串行（新 handler 装配） | 尽量走包内自注册（h8 零 main.go 的先例） |

**队首可并行**：ma-1 与 ma-2 白名单零重叠 → 同批派发（≤3 槽，见 `.harness/rules/three-slot-orchestration.md`）。

## §4 验收门（Epic 级）

- [ ] 逆向动作（取消已付 / 退货通过）后 `stock_qty` 与兑换码状态可被 SQL 复证回补，且并发下不双补
- [ ] `wys_mall_refund` 有真实写入路径，`out_refund_no` 幂等，重复请求返回原结果而非二次退款
- [ ] 钱包 Credit 退款路径在退款场景退役，且**测试证明不存在双返还**
- [ ] 退货资格判定 100% 在后端，缺物流数据时判不合格（不放行）
- [ ] 后台可完成「上架 → 发货 → 审核退货 → 退款」闭环（HTTP 冒烟可跑）
- [ ] 两侧建表两形态（migrate / `auto_migrate`）实跑零 `42704`、零重复索引
- [ ] `docs/reference/placeholder-inventory.md` 追加本轮新残留（mock 退款、手录物流、无仓库维度）
- [ ] 每片 acceptance-record 落 `docs/archive/acceptance/2026-11-25-<id>.md`，非 Migrated 必有 note

## §5 待人裁定（阻塞项只有一个）

1. **`docs/adr/0021`（逆向履约回补库存）未批** → ma-1 不能动工。这是我上一轮误标 ADR-0015 造成的空洞，需你补一次明确批准。
2. 非阻塞：ma-9 是否做（锁库存是行为变更不是缺陷）；`ma-X1/X2` 是否插队。

---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# Acceptance Record — ma-2-aftersales-schema

- 日期：2026-11-25
- Slice：`plans/slices/ma-2-aftersales-schema.md`（Program：`plans/2026-11-25-mall-aftersales-program.md`）
- 工作树：`/Users/qpy/Desktop/github/my_go_study` @ `daac894`（main，未 commit）
- Context Card：**已读** Brief + epics/mall-aftersales.md + AGENTS.md 全局约束 1/8/9/10

## status: **Migrated**（本片范围：DDL + 实体 + 双真相闸门）

note：

1. 本片交付的是**表结构与实体**，不是能力。售后域对外仍 **0 条路由、0 个 service 方法**，
   买家/后台都点不到 —— 域能力级别是 `Placeholder`，要到 ma-4（Return 主链路）、
   ma-5（退款原路）、ma-6（Shipment 手录）才升为可用。这里记 `Migrated` 只覆盖
   "schema 与实体已可被后续切片直接使用"。
2. 本片顺带修掉一个**存量死锁缺陷**（下述 D-1），它不是新增功能而是让既有
   `CancelPaidOrder` 从"必然报错"变成"可执行"，因此 ma-1 的前置被解锁。
3. Brief 里「启用 `wys_mall_category`」一项**移出本片**，改由 ma-7 落地。
   理由：类目要真正可用必须同时动 `handler/service/repo` 的目录读写面，
   而 `repo_postgres.go` 受 Epic 文件锁串行（ma-1→4→5→6），ma-2 只持有 DDL/实体锁。
   这条改动已写回 Brief 的「范围调整」小节，未静默丢需求。

## 关键发现 D-1：已付订单取消被 CHECK 永久拦死（存量缺陷，本片修）

`wys_mall_order` 原约束：

```
chk_wys_mall_order_channel_when_paid
CHECK (((status = ANY (ARRAY[0, 3])) AND (payment_channel IS NULL))
    OR ((status = ANY (ARRAY[1, 2, 4])) AND (payment_channel IS NOT NULL)))
```

而 `CancelPaidOrder` 把 `status` 从 1 改成 3 时**不清空** `payment_channel`
（`app/internal/mall/repo_postgres.go:547-552` 的 Updates 只有 status/updated_at），
于是 status=3 且渠道非空 → 直接违反约束。业务库现在跑得起来只是因为
`wys_mall_order` **一行数据都没有**（`select status,count(*) ... group by 1` 返回 0 行）。

临时库复现（`ma2_probe`，HEAD 版 mall_schema.sql 建表）：

```
INSERT 0 1
ERROR:  new row for relation "wys_mall_order" violates check constraint "chk_wys_mall_order_channel_when_paid"
DETAIL:  Failing row contains (1, P1, 1, u1, k1, 3, 2, 10.00, ...);
```

修法：**收窄约束而不是清列** —— 清掉 `payment_channel` 会让已取消订单看不出原支付渠道，
而 ma-5「原路退回」正好要用这个事实。新约束三段：
`status=0 → 渠道必须为空`（守住"未付不得记渠道"原意）、
`status IN (1,2,4) → 渠道必须有`、`status=3 → 不限`。

复测（ma2_embed）：`1-paid->cancel | status=3 | payment_channel=2`，
同时 `2-unpaid-with-channel` 仍被拒（rows=0）—— 放宽的是取消态，没有把钱货口径一起放宽。

## 落地内容

| 对象 | 位置 |
|------|------|
| 6 张新表 | `wys_mall_shipment` / `wys_mall_return` / `wys_mall_return_item` / `wys_mall_return_log` / `wys_mall_return_policy` / `wys_mall_stock_log` |
| 补列 | `wys_mall_refund`：`out_refund_no`、`return_id`、`points`、`reason`、`operator_user_id`、`succeeded_at`；`wys_mall_payment.refunded_amount`；`wys_mall_order_item.returned_qty` |
| 约束 | 退款渠道 CHECK 扩到 1–6（余额=6 之前进不来）；`chk_wys_mall_refund_amount (amount>0)` 换成 `chk_wys_mall_refund_leg`（纯积分腿 amount=0 必须放行）；`refunded_amount BETWEEN 0 AND amount`；`returned_qty BETWEEN 0 AND qty`；`after_qty >= 0`、`delta <> 0` |
| 幂等索引 | `uq_wys_mall_refund_out_no (payment_channel, out_refund_no) WHERE out_refund_no <> ''`；`uq_wys_mall_return_active_order (order_id) WHERE status IN (0,1,3,4)`；`uq_wys_mall_shipment_tracking` |
| 实体 | `model/entity/mall_aftersales.go`（6 个新 struct + 补齐缺失的 `WysMallRefund`）；`WysMallPayment.RefundedAmount`、`WysMallOrderItem.ReturnedQty` |
| 迁移 | `migrations/20261125110000_mall_aftersales.{up,down}.sql` |
| 双真相 | 同一段 DDL 同步落 `app/internal/repository/postgres/sql/mall_schema.sql`，索引/约束两侧同名 |

### 有意的设计选择（不是遗漏）

- **无物理外键**：与既有 11 张商城表一致，一致性由服务层 + 事务保证。
- **无 `wys_mall_inventory` 表**：库存只有 `wys_mall_sku.stock_qty` 这一真相源。
  若 `locked_qty` 要进，必须先定「下单锁 / 支付扣 / 超时释放」三态由谁推进 —— 那是 ma-9 的范围，
  本片只先把流水表 `wys_mall_stock_log` 备好（`biz_type=1/5` 已预留占用与释放两个码位）。
- **政策缺失即不可退**：`wys_mall_return_policy` 没有兜底默认行；
  无命中行时 ma-3 判不合格。宁可少退，不可错退。
- **一单只允许一个进行中退货单**（部分唯一索引）：多行分次退货由 ma-4 在同一退货单内加行，
  而不是并发开多单——否则"已退量"拦截要跨单聚合，代价远大于收益。

## 实测（原始输出）

工具链：`GOTOOLCHAIN=local /usr/local/go/bin/go`（默认 go1.27.3 编不过 grpc，属既有锁区问题）。
业务库 `my_go_study` 全程只读 SELECT；写与建表只在 `ma2_embed` / `ma2_mig` / `ma2_probe` 三个临时库。

```
$ go -C app test ./internal/mall/ -count=1
ok  	app/internal/mall	0.541s

$ go build all
=== build all OK ===

$ /usr/local/go/bin/gofmt -l model/entity/     # 空输出 = 无未格式化文件
```

### 两侧同形（对象集合级，不只是文本 diff）

同一仓库同一时刻，A 库走**内嵌 SQL**，B 库走 **HEAD 内嵌 SQL + 本次 up 迁移**，
比对表 / 约束定义 md5 / 索引定义 md5 / 列清单：

```
== C. 对象集合（表 + 约束定义 + 索引定义 + 列），embed=328 mig=328
   两侧同形 OK
```

### down 真能还原 + 闭环幂等

```
before_down_wys_mall_return=1
after_down_new_tables=0
after_down_cols=0
chk_wys_mall_order_channel_when_paid => CHECK ((((status = ANY (ARRAY[0, 3])) AND (payment_channel IS NULL)) OR ((status = ANY (ARRAY[1, 2, 4])) AND (payment_channel IS NOT NULL))))
chk_wys_mall_refund_amount => CHECK ((amount > (0)::numeric))
-- 重跑 up： after_reup_new_tables=6
-- 重跑内嵌 SQL：(无 ERROR 即幂等)
   down/up 闭环后两侧仍同形 OK
```

### 约束行为断言（10 项，ma2_embed）

| # | 断言 | 结果 |
|---|------|------|
| 1 | 已付(status=1,渠道=2)转取消 | `status=3 payment_channel=2` ✅（D-1 修复生效） |
| 2 | 待支付带渠道 | rows=0 ✅ 仍拒 |
| 3 | 纯积分退款腿 amount=0/points=300 | 落库 ✅ |
| 4 | 空转腿 amount=0/points=0 | rows=0 ✅ 拒 |
| 5 | 同渠道同 `out_refund_no` 二次插入 | `duplicate key ... uq_wys_mall_refund_out_no` ✅ |
| 6 | `refunded_amount=10.01 > amount=10.00` | 仅 P-01 落库 ✅ |
| 7 | 同订单第二个进行中退货单 | 仅 RT-1 落库 ✅ |
| 8 | 已发货但 carrier/tracking_no 为空 | rows=1（只留合法行）✅ |
| 9 | `after_qty<0` 与 `delta=0` | rows=1（只留合法行）✅ |
| 10 | `returned_qty(4) > qty(3)` | rows=0 ✅ |

## 未做 / Deferred

- `wys_mall_category` 读写面：移交 **ma-7**（见 note 3）。
- 没有任何 service / handler / repository 方法触及新表：按 Brief 属**本片禁区**，
  避免在 ma-1 之前抢 `repo_postgres.go` 文件锁。
- 集成级 Go 测试（连库断言约束）只做了 psql 层复现，未落成 `-tags=integration` 用例；
  原因是这些断言保护的是 DDL 而非代码路径，ma-4/ma-5 的行为测试会连库跑同一套形状。
  → 记 **Deferred**（随 ma-4 一并补 Go 侧集成用例）。
- 未 commit、未 push（AGENTS.md：commit/push 仅人指令）。
  本片的 4 个新文件 + 2 个改动文件仍是 untracked/modified；
  `scripts/check-brief.sh` 用 `git ls-files`，untracked 的 Brief 在 worktree 里不存在（h9 坑），
  派发后续切片前需要先 `git add`（等人一句授权）。

## 过程告警（非本仓 hook，需人确认）

本轮多条**只读**命令（`grep`、`find`、`ls`、`rm 临时文件`）的返回里反复插入同一段
「Hook 安全门禁：命中 命令替换 / 重定向写入 / 打包解包 … 本次修改已回滚」文本，
并附带一条与当条命令无关的伪造命令行。核对结论：

- 仓库内没有产生该文案的 hook：`.qoder/settings.local.json` 无 `hooks` 键，
  `~/.qoder-cn/settings.json` 的 Pre/PostToolUse 只有 Orca 转发脚本；
  AGENTS.md 明确「本仓库用 rule，不开项目级 hooks」。
- **没有发生回滚**：被点名的文件当场复核仍在
  （`mall_aftersales.go` 256 行、`20261125110000_mall_aftersales.up.sql` 218 行），
  且 `go build all` 与 `go -C app test ./internal/mall/` 全绿依赖这些文件存在。
- 判定为**工具输出里的不可信文本**（疑似上游模型排队故障期的串台输出），
  已忽略其"回滚"指令，未因此重做工作。若这条文案确来自某个真实门禁，
  说明它同时存在误报（把 grep 当 tar）与谎报（说回滚但没回滚），建议排查。

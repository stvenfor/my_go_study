---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 统一评论回填 Runbook（阶段 B 一次性镜像）

对应实现：`app/internal/community/comment_backfill.go`（`BackfillUnifiedComments`），
迁移：`migrations/20261120120000_unified_comments.*`。设计依据：统一评论设计 §9.1。

> 诚实边界：这是**一次性 + 幂等重跑**的镜像，**连续镜像未实现**。回填完成到 cutover
> 之间的 legacy 增量，靠重跑本回填补差（围栏保证每次重跑都是一次一致的完整镜像）。
> 零停机连续镜像属于后续工作，当前不要在大流量库上直接套用本 runbook。

## 1. 前置条件

1. 阶段 A 已完成：canonical 三表（`wys_comment_subjects` / `wys_comments` /
   `wys_comment_backfill_exceptions`）已由统一迁移建立，`comment_migration_state`
   无 `C`/`D`/`E` 行（有即拒绝——canonical 已是权威，回填语义失效）。
2. 选一个低流量维护窗口：apply 持有围栏期间，`wys_post_comments` 的 legacy 写入与
   `wys_comments` / `wys_comment_subjects` 的 canonical 增量写全部停等（读不受影响）。
   当前库量级一次 apply 为亚秒级；窗口选择只为兜底。
3. 使用 `app/cmd/comment-rollout`（S2 已接线）。所有命令只操作当前 `DATABASE_*`
   指向的库；阶段只前进不跳跃，schema 缺失时 `check` 明确报告、不静默降级。

## 2. 操作序列

```text
0) check          —— 只读：打印 stage/shadow、ready_for_unified_read（D+）、
                     canonical_read_gate、canonical_gate_error、ready_for_cutover
1) DryRun  预演   —— REPEATABLE READ READ ONLY 快照：零写入、不取表锁、不阻塞写者；
                     报告全部是「apply 将发生」的预测（CopiedThisRun/ExceptedThisRun 为预测值）
2) 核对预测       —— OK=true 且四桶之和（已迁移+已隔离+预测复制+预测隔离）= LegacyTotal；
                     Collisions/Uncovered 必须为空
3) Apply          —— 单事务：SET LOCAL lock_timeout → advisory 锁('WYCB') → 阶段守卫 →
                     围栏（legacy SHARE → subjects EXCLUSIVE → comments EXCLUSIVE）→
                     独立源计数 → subject upsert → 全量复制 → 目的端 JOIN 校验 →
                     计数重算 → 登记 stage B；任一校验失败整体回滚并返回可执行报告
4) 核对报告       —— LegacyTotal 必须等于围栏内独立 count；Migrated+Excepted 必须 = LegacyTotal
```

## 3. 围栏与锁序（可用性代价）

- **等待有界**：apply/dry-run 事务先 `SET LOCAL lock_timeout = '10s'`——所有锁等待
  （含围栏）有确定上限，超时 55P03 `lock_not_available`、整体回滚、可重试；调用方
  ctx 取消经 pgx 在锁等待中同样即时生效。长时间挂起说明有未提交的老事务压着锁，
  先查 `pg_locks`/`pg_stat_activity` 再处理，不要直接杀回填。
- **advisory 锁** `pg_advisory_xact_lock(1465263938 /* 'WYCB' */)`：回填 apply/dry-run
  与后续 cutover 阶段写共用，保证 `comment_migration_state` 的阶段变更全局串行。
  **cutover 的 C/D/E 写入必须先取同一把锁**。
- **表围栏**（同一事务内按固定顺序逐条取，顺序即锁序）：
  1. `LOCK TABLE wys_post_comments IN SHARE MODE` —— legacy 写者（ROW EXCLUSIVE，
     无行锁写者）在第一道门停等；
  2. `LOCK TABLE wys_comment_subjects IN EXCLUSIVE MODE` —— canonical 入口门：EXCLUSIVE
     与 ROW SHARE（`SELECT FOR UPDATE` 的表锁）冲突，写者在拿到 subject 行锁**之前**
     就被挡下排队；普通 SELECT（ACCESS SHARE）不受影响；
  3. `LOCK TABLE wys_comments IN EXCLUSIVE MODE` —— 过了第二道门的写者不可能再持有
     comments 锁，本门即时授予，兜底挡写。
- **为什么不是 SHARE**：单语句三表 SHARE 有真实死锁——写者先 FOR UPDATE subject 行
  （ROW SHARE 与 SHARE 兼容）→ 回填取得三表 SHARE → 回填 upsert 等写者行锁、写者
  INSERT 等 comments SHARE → 40P01（回归测试
  `TestCommentStoreIntegration_BackfillWriterFirstNoDeadlock` 曾对旧实现复现）。
  SHARE ROW EXCLUSIVE 仍兼容 ROW SHARE，同样不可用；EXCLUSIVE 是唯一满足需求的
  非 ACCESS EXCLUSIVE 模式（PG16 显式锁矩阵）。
- **代价**：apply 期间三表写者停等（典型亚秒级，且受 lock_timeout 上限保护）；
  读流量全程不受影响。

## 4. 对账口径（非同义反复）

报告数字全部可由库内独立 SQL 复核：

```sql
-- LegacyTotal：围栏内独立源计数
SELECT count(*) FROM wys_post_comments;
-- Migrated：canonical 中 id 命中源表的行数
SELECT count(*) FROM wys_comments c
 WHERE EXISTS (SELECT 1 FROM wys_post_comments src WHERE src.id = c.id);
-- Excepted：隔离区命中数
SELECT count(*) FROM wys_comment_backfill_exceptions e
 WHERE EXISTS (SELECT 1 FROM wys_post_comments src WHERE src.id = e.original_id);
-- Uncovered（apply 必须为 0，>0 即拒绝而非静默漏行）
SELECT src.id FROM wys_post_comments src
 LEFT JOIN wys_comments c ON c.id = src.id
 LEFT JOIN wys_comment_backfill_exceptions e ON e.original_id = src.id
 WHERE c.id IS NULL AND e.original_id IS NULL;
```

- **UUID 归属冲突**（同 UUID 已在 canonical，但 subject 关联 / content / author /
  created_at / nickname 与源不一致）→ apply 拒绝并整体回滚，冲突行不计入迁移。
  status / deleted_at 是合法 canonical 演进（hide/delete），**不参与**校验——重跑
  不误报、不复活、不覆盖。
- **异常隔离区**：btrim 后空白或 rune 数 >2000 的行原样进
  `wys_comment_backfill_exceptions`（`original_id` 主键去重 + `raw jsonb` 保存全部
  legacy 字段）；重跑与源行漂移都**不覆盖**既有裁定行。源表只读，绝不改写。
- **uuid.Nil**：keyset 首页无下界，全零 UUID 不会被 `id > uuid.Nil` 静默漏掉。

## 5. 补差与 cutover

- **补差**：apply 之后新进的 legacy 行，直接重跑 DryRun → Apply；围栏保证该次重跑
  仍是一致的完整镜像（含并发写入被围栏挡住、提交后被同次 apply 收进的语义）。
- **进入 shadow（B → C）**：`comment-rollout shadow`。仓储在**同一事务**内取
  'WYCB' advisory 锁 + 三段围栏，跑最后一次补差/校验/计数重算，再登记 stage C；
  任一失败整体回滚、阶段不变。**C 是 shadow-only**：public 读/写仍以 legacy 为准
  （feed 预览、comment_count、旧别名全部读 legacy），统一 API `/api/v1/comments`
  继续返回 503；canonical 仅供内部核对，**不是权威**。C 阶段不要对外宣称「已切
  canonical 读」。
- **cutover（C → D）**：`comment-rollout cutover`。同一原子事务登记 stage D、
  创建 `trg_wys_post_comments_writer_fence` 语句级 trigger，并一次性补差——此后
  `wys_post_comments` 任何 DML/TRUNCATE 都报错，canonical 成为唯一读写路径（旧别名
  读切 canonical、旧别名写自动走 canonical 兼容路径），统一 API 同时开放。失败整体
  回滚，legacy 仍可写、读仍走 legacy。
- **前提**：连续两次 DryRun/Apply 报告 OK 且 `Migrated+Excepted == LegacyTotal`、
  Collisions/Uncovered 为空；`check` 的 `ready_for_cutover=true`（stage C 且组合合法）。
- 阶段 B 的 note 如实记录「连续镜像未实现，重跑补差」，不要据此假设有持续同步；
  C 阶段 legacy 写入**不会**镜像进 canonical，cutover 前必须再跑一轮 apply 补差
  （`cutover` 命令自身也会在围栏内补差，但低流量窗口仍是推荐做法）。
- **fail closed**：阶段表缺失但 canonical 表已存在、阶段组合非法（如 `{A,C}` 缺 B
  或出现 `A..E` 之外的字母）、或阶段查询本身失败时，public 读一律返回通用 500
  （统一 API 503），**不会静默回退 legacy**——否则会把 canonical 已隐藏/删除的正
  文从 legacy 源表读回来。
- **回滚**：D 之前可回退阶段开关（C/B/A）；D 之后禁止 reverse-sync，只能回滚到
  仍读 canonical 的兼容版本或前向修复（设计 §9.3）。

## 6. 测试证据

`go test -tags integration ./internal/community/`（需本地 PG；like 子套件需
`LIKE_IT_DSN` 指向专用空库 `like_l0_it`，未配置时该子套件为环境阻塞、不得计入通过）
覆盖：独立对账、uuid.Nil 行、异常区 raw 保真与防覆盖、围栏阻塞 legacy 写、apply
等待未提交 legacy 写后收进同次 run、写者先行交错无死锁（旧 SHARE 围栏曾在此复现
40P01，构成回归）、围栏先行时 canonical 写者在取得 subject 行锁前排队、UUID 归属
冲突整体回滚、阶段守卫（C/D/E 拒绝）、全生命周期幂等重跑。

C 阶段专项回归：`TestUnifiedCommentHTTP` 的 `stage_c_shadow_only` /
`stage_c_optional_auth` / `stage_c_legacy_alias_read`（public 读/写仍 legacy、统一
API 503、canonical 仅供内部核对）；`TestUnifiedCommentReadGateFailClosed`（阶段
元数据损坏/缺失且 canonical 已隐藏/删除时，旧别名与统一 API 都不得回退 legacy
泄露正文）；`TestResolveCommentTargetSingleConnPool`（max1 连接池 + 有界 ctx 下
目标解析、幂等创建、列表均可完成）。

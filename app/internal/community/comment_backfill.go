// comment_backfill.go legacy 评论回填（设计 §9.1，阶段 B 的一次性 + 幂等工具）。
//
// 覆盖范围：subject 覆盖全部 wys_posts / wys_short_videos / wys_articles（含软删，不按可见性
// 过滤）；legacy 评论复制 wys_post_comments 全部行（含 deleted_at 非空 → status=2），
// 全部拍平为根（root_id/reply_to_id=NULL，不猜回复关系），reply_to_nickname 进
// legacy_reply_to_nickname，client_msg_id=NULL，评论点赞一律从 0 起（wys_post_likes 是帖子
// 点赞，禁止映射）。
//
// APPLY 同步安全（一次性镜像的正确性前提，连续镜像未实现）：
//   1. 等待有界：事务内先 SET LOCAL lock_timeout——围栏/锁等待有确定上限（超时 55P03、
//      整体回滚可重试）；ctx 取消经 pgx 在锁等待中同样生效；
//   2. advisory 锁 pg_advisory_xact_lock(WYCB) 先取——回填 apply/dry-run 与后续 cutover
//      阶段写共用同一把锁，stage 变更串行；
//   3. 维护围栏同一事务内按固定顺序逐条取：legacy 表 SHARE → subjects EXCLUSIVE →
//      comments EXCLUSIVE。EXCLUSIVE 与 ROW SHARE（SELECT FOR UPDATE 的表锁）冲突，
//      是唯一能把「先拿 subject 行锁再写」的 canonical 写者挡在入口的非 ACCESS EXCLUSIVE
//      模式；普通 SELECT（ACCESS SHARE）不受影响。写者一旦被挡在 subjects 门上就不可能
//      持有任何 subjects/comments 行锁或 ROW EXCLUSIVE，回填随后的行操作无环可成。
//      旧实现（单语句三表 SHARE）有真实死锁：写者 FOR UPDATE subject 行（ROW SHARE 与
//      SHARE 兼容）→ 回填取得三表 SHARE → 回填 upsert 等写者行锁、写者 INSERT 等
//      comments SHARE → 40P01。SHARE ROW EXCLUSIVE 仍兼容 ROW SHARE，不可替代；
//      可用性代价：apply 期间三张表的写者全部排队，当前小库是亚秒级维护窗口，
//      大库/零停机需求必须改走镜像方案（未实现，见 runbook）；
//   4. 独立源计数（SQL count，非枚举累加）+ 目的端 JOIN 校验（subject 关联 + 不可变字段
//      content/author/created_at/nickname 逐行比对；status/deleted_at 是合法 canonical 变化，
//      不参与校验）——对账不是「枚举累加自己」，任何漏行/冲突都拒绝而不是计入；
//   5. 同 UUID 但 subject/内容/作者/时间不匹配 = 归属冲突 → 拒绝并整体回滚（可执行报告）；
//   6. dry-run 用 REPEATABLE READ READ ONLY 一致快照，零写入、不取表锁；报告全部是预测。
//
// 主题 ID：DeterministicCommentSubjectID 用 uuid.NewSHA1 从 (target_type, target_id) 派生，
// 重跑得到同一 subject，绝不重复。孤立目标（legacy 评论引用的帖子已不存在）保留 subject 且
// author_id=NULL（真实未知，不填占位 actor）。
//
// 异常隔离：内容违反新表 CHECK（btrim 后空白或 rune 数 > 2000）的原样进
// wys_comment_backfill_exceptions（original_id 主键 + raw jsonb 全字段原样），重跑不重复、
// 不覆盖既有裁定行；源表只读，绝不改写。
//
// 阶段守卫：comment_migration_state 出现 C/D/E 即拒绝（apply 与 dry-run 皆拒）——canonical
// 已是权威，此时「回填」语义失效；apply 成功后登记阶段 B 行（note 明确：一次性镜像，
// 连续镜像未实现）。重跑绝不覆盖 canonical 已有行（INSERT ON CONFLICT DO NOTHING），
// 也绝不复活已删除状态（已存在行完全跳过，状态变化是合法的 canonical 演进）。
package community

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
)

// commentSubjectNamespace 统一评论 subject 的确定性命名空间。
var commentSubjectNamespace = uuid.NewSHA1(uuid.NameSpaceURL, []byte("wys-comment-subject-v1"))

// DeterministicCommentSubjectID 同一 (target_type, target_id) 永远派生同一 subject id。
func DeterministicCommentSubjectID(targetType string, targetID uuid.UUID) uuid.UUID {
	return uuid.NewSHA1(commentSubjectNamespace, []byte(targetType+":"+targetID.String()))
}

// legacyContentReason 新表 CHECK 是 char_length(btrim(content)) BETWEEN 1 AND 2000；
// PG btrim 只去空格，Go 侧用 Trim(content, " ") 对齐（TrimSpace 会把 \t\n 也算空白，口径分叉）。
// 返回空串表示可入 canonical，否则返回写入隔离表的 reason。
func legacyContentReason(content string) string {
	n := utf8.RuneCountInString(strings.Trim(content, " "))
	if n == 0 {
		return "blank content after btrim"
	}
	if n > 2000 {
		return fmt.Sprintf("content too long: %d chars > 2000", n)
	}
	return ""
}

// wysBackfillAdvisoryKey 回填/切换共用的 advisory 锁（'WYCB'）。
// 回填 apply/dry-run 先取；后续 cutover（stage C/D/E 写入）也必须取同一把锁，
// 保证 comment_migration_state 的阶段变更全局串行。
const wysBackfillAdvisoryKey int64 = 1465263938

// applyLockTimeoutSQL 围栏/锁等待的确定上限（事务局部）：超时 55P03 lock_not_available，
// apply 整体回滚、可重试；ctx 取消经 pgx 在锁等待中同样生效。
const applyLockTimeoutSQL = `SET LOCAL lock_timeout = '10s'`

// 维护围栏（同一事务内按序逐条取得；顺序即锁序，见文件头 §3）：
const (
	// 第一道门：legacy 写者（INSERT/UPDATE/DELETE，ROW EXCLUSIVE；legacy 无行锁写者）
	// 停等本事务。SHARE 与 ROW EXCLUSIVE 冲突，本事务不需要 legacy 行锁，不会成环。
	backfillFenceLegacySQL = `LOCK TABLE wys_post_comments IN SHARE MODE`
	// 第二道门（canonical 入口）：EXCLUSIVE 与 ROW SHARE 冲突——SELECT FOR UPDATE 必须先
	// 取表锁 ROW SHARE，因此写者在拿到 subject 行锁之前就被挡在门外排队；
	// 普通 SELECT（ACCESS SHARE）与 EXCLUSIVE 兼容，读者不受影响。
	backfillFenceSubjectsSQL = `LOCK TABLE wys_comment_subjects IN EXCLUSIVE MODE`
	// 第三道门：过了 subjects 门的写者不可能持有 comments 的任何锁（其入口即第二道门），
	// 本门即时授予，兜底挡 INSERT/UPDATE/DELETE（ROW EXCLUSIVE）。
	backfillFenceCommentsSQL = `LOCK TABLE wys_comments IN EXCLUSIVE MODE`
)

// acquireBackfillFence 按固定顺序逐条取维护围栏：legacy SHARE → subjects EXCLUSIVE →
// comments EXCLUSIVE。拿到 subjects EXCLUSIVE 即意味着没有任何并发 canonical 写者还持有
// subjects/comments 的 ROW SHARE 或行锁（否则本门等不到），回填随后的行操作不与他人成环；
// 反向时序（写者已持 subject 行锁）下本门在第二句等待、不持有 comments 任何锁，写者的
// INSERT 照常执行后提交放行——两种交错都不可能回到旧 SHARE 围栏的 40P01 死锁。
func acquireBackfillFence(ctx context.Context, db *gorm.DB) error {
	steps := []struct{ name, sql string }{
		{"legacy SHARE", backfillFenceLegacySQL},
		{"subjects EXCLUSIVE", backfillFenceSubjectsSQL},
		{"comments EXCLUSIVE", backfillFenceCommentsSQL},
	}
	for _, s := range steps {
		if err := db.WithContext(ctx).Exec(s.sql).Error; err != nil {
			return fmt.Errorf("backfill fence %s: %w", s.name, err)
		}
	}
	return nil
}

// BackfillOptions DryRun=true 只读预演：REPEATABLE READ READ ONLY 一致快照，
// 不写任何行、不取表锁（不阻塞写者）；报告即「apply 将发生」的预测而非已发生。
type BackfillOptions struct {
	DryRun bool
}

// BackfillReport 回填/预演的对账报告。所有总数都来自目的端 SQL JOIN / 独立源计数，
// 不是枚举累加——报告数字可与库内实际状态独立复核。
type BackfillReport struct {
	DryRun bool
	// LegacyTotal 围栏内（apply）或快照内（dry-run）独立读出的源行总数。
	LegacyTotal int64
	// Migrated / Excepted：目的端 JOIN 读出的真实归宿行数（含既往 run）。
	// Migrated = canonical 中 id 命中源表的行数；Excepted = 隔离表中命中源表的行数。
	Migrated int64
	Excepted int64
	// CopiedThisRun / ExceptedThisRun：本次 run 实际写入行数（apply，取 RowsAffected）；
	// DryRun=true 时这两项是「预测将写入」，不是已发生。
	CopiedThisRun   int64
	ExceptedThisRun int64
	// SubjectsCreated / SubjectsExisting：subject 批量 upsert 的真实结果（RowsAffected 与差额）。
	SubjectsCreated  int64
	SubjectsExisting int64
	// Collisions：同 UUID 已在 canonical，但 subject 关联或不可变字段与源不一致（归属冲突）。
	// 最多列 20 个样本；apply 遇到即拒绝并整体回滚。
	CollisionCount int64
	Collisions     []uuid.UUID
	// Uncovered：源行在 canonical 与隔离表都无归宿（apply 必须为 0，>0 即拒绝而非静默漏行）。
	// dry-run 不报此项（未复制的源行就是预测写入本身）。
	UncoveredCount int64
	Uncovered      []uuid.UUID
	OK             bool
}

// BackfillUnifiedComments 阶段 B 回填。apply 单事务 + 围栏：任一校验失败整体回滚；
// dry-run 只读快照，失败以报告（OK=false + 明细）表达，不报错。
func (r *PostgresRepository) BackfillUnifiedComments(ctx context.Context, opts BackfillOptions) (BackfillReport, error) {
	var report BackfillReport
	report.DryRun = opts.DryRun

	if opts.DryRun {
		ro := r.db.WithContext(ctx).Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
		if ro.Error != nil {
			return BackfillReport{}, ro.Error
		}
		defer func() { _ = ro.Rollback() }()
		if err := runUnifiedBackfill(ctx, ro, &report); err != nil {
			return BackfillReport{}, err
		}
		return report, nil
	}

	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return runUnifiedBackfill(ctx, tx, &report)
	})
	if err != nil {
		// 连同已填充的诊断字段（Collisions 等）一起返回，便于定位拒绝原因。
		return report, err
	}
	return report, nil
}

func runUnifiedBackfill(ctx context.Context, db *gorm.DB, report *BackfillReport) error {
	// 0) 等待有界 + advisory：锁等待上限（SET LOCAL，见 applyLockTimeoutSQL），
	//    advisory 序列化 stage 变更（后续 cutover 阶段写共用同一 key）。
	if err := db.WithContext(ctx).Exec(applyLockTimeoutSQL).Error; err != nil {
		return err
	}
	if err := db.WithContext(ctx).Exec(`SELECT pg_advisory_xact_lock(?)`, wysBackfillAdvisoryKey).Error; err != nil {
		return err
	}

	// 1) 阶段守卫：C/D/E 出现即拒（读口径下 canonical 已是权威）。
	var blocked int64
	if err := db.WithContext(ctx).Raw(
		`SELECT count(*) FROM comment_migration_state WHERE stage IN ('C','D','E')`).Scan(&blocked).Error; err != nil {
		return err
	}
	if blocked > 0 {
		return errors.New("backfill refused: migration stage C/D/E entered; canonical is authoritative, backfill is stage-B only")
	}

	// 2-8) 围栏内补差 + 校验 + 重算（与阶段推进事务共用同一核心）。
	if err := runBackfillCoreSteps(ctx, db, report); err != nil {
		return err
	}

	// dry-run 是 REPEATABLE READ READ ONLY 快照：预测即结束，绝不写阶段 B
	// （写 marker 会在只读事务里 SQLSTATE 25006，也会让预演改写真实状态）。
	if report.DryRun {
		return nil
	}

	// 9) 阶段 B 登记（幂等，与补差同一事务原子提交）。note 如实：一次性镜像，连续镜像未实现。
	return db.WithContext(ctx).Exec(
		`INSERT INTO comment_migration_state (stage, note)
		 VALUES ('B', 'one-shot mirror applied under maintenance fence; continuous mirroring NOT implemented — rerun this backfill to catch up')
		 ON CONFLICT (stage) DO NOTHING`).Error
}

// runBackfillCoreSteps 回填与阶段推进共用的核心（同一事务/快照内执行）：
// 围栏（apply）→ 独立源计数 → subject 全量 upsert → 幂等补差复制 → 目的端校验 →
// OK 判定（apply 失败即拒绝回滚）→ 计数重算（apply）。
// 前置假设：调用方已取 advisory 'WYCB' 并完成各自的阶段守卫。
func runBackfillCoreSteps(ctx context.Context, db *gorm.DB, report *BackfillReport) error {
	// apply：维护围栏（legacy SHARE → subjects EXCLUSIVE → comments EXCLUSIVE，
	// 固定顺序见 acquireBackfillFence；dry-run 不取表锁，快照已保证一致读）。
	if !report.DryRun {
		if err := acquireBackfillFence(ctx, db); err != nil {
			return err
		}
	}

	// 独立源计数：围栏内（apply）或快照内（dry-run）的 SQL count，非枚举累加。
	if err := db.WithContext(ctx).Raw(`SELECT count(*) FROM wys_post_comments`).Scan(&report.LegacyTotal).Error; err != nil {
		return err
	}

	// subject：三类目标全量（含软删），确定性 ID + ON CONFLICT DO NOTHING。
	// canonical target_id 是 uuid：历史库可能存在非 UUID 主键（如早期 bigint 文章），
	// 这类目标无法映射为 subject，SQL 层显式过滤；posts/videos 的 uuid 主键下是 no-op。
	subjects := make([]entity.WysCommentSubject, 0, 256)
	if err := collectTargetSubjects(db, &subjects, entity.CommentTargetPost, `SELECT id, user_id FROM wys_posts`+uuidTargetOnly); err != nil {
		return err
	}
	if err := collectTargetSubjects(db, &subjects, entity.CommentTargetVideo, `SELECT id, user_id FROM wys_short_videos`+uuidTargetOnly); err != nil {
		return err
	}
	if err := collectTargetSubjects(db, &subjects, entity.CommentTargetArticle, `SELECT id, author_id FROM wys_articles`+uuidTargetOnly); err != nil {
		return err
	}

	// legacy 评论里可能引用已不存在的帖子：这些 post_id 补孤立 subject（author_id=NULL）。
	var postIDs []uuid.UUID
	if err := db.WithContext(ctx).Raw(`SELECT DISTINCT post_id FROM wys_post_comments`).Scan(&postIDs).Error; err != nil {
		return err
	}
	known := make(map[uuid.UUID]struct{}, len(subjects))
	for _, s := range subjects {
		if s.TargetType == entity.CommentTargetPost {
			known[s.TargetID] = struct{}{}
		}
	}
	for _, pid := range postIDs {
		if _, ok := known[pid]; ok {
			continue
		}
		subjects = append(subjects, entity.WysCommentSubject{
			ID:         DeterministicCommentSubjectID(entity.CommentTargetPost, pid),
			TargetType: entity.CommentTargetPost,
			TargetID:   pid,
			AuthorID:   nil,
		})
	}

	if err := upsertSubjects(ctx, db, subjects, report); err != nil {
		return err
	}

	// legacy 评论全量复制（apply）或逐行预测（dry-run）。
	if err := copyLegacyComments(ctx, db, report); err != nil {
		return err
	}

	// 独立校验：目的端 JOIN 读出真实归宿 + 归属冲突/漏行检测。
	if err := verifyBackfillDestination(ctx, db, report); err != nil {
		return err
	}

	// 对账（非同义反复）：SQL 计数与检测结果决定 OK。
	if report.DryRun {
		// 每个源行必须落在四个互斥桶之一：已迁移 / 已隔离 / 预测复制 / 预测隔离。
		// 枚举与 SQL 计数两条独立路径对不上（如 uuid.Nil 被漏枚举）即预测失败。
		report.OK = report.CollisionCount == 0 &&
			report.Migrated+report.Excepted+report.CopiedThisRun+report.ExceptedThisRun == report.LegacyTotal
		return nil
	}
	report.OK = report.CollisionCount == 0 && report.UncoveredCount == 0 &&
		report.Migrated+report.Excepted == report.LegacyTotal
	if !report.OK {
		return backfillRefusalError(report)
	}

	// 计数重算（§4.4/§4.5 口径）：围栏内 canonical 写被本事务独占，无并发增量。
	return recomputeUnifiedCounters(ctx, db)
}

// backfillRefusalError 把拒绝原因拼成可执行信息（含样本 ID 与对账数字）。
func backfillRefusalError(report *BackfillReport) error {
	var b strings.Builder
	b.WriteString("backfill refused: ")
	if report.CollisionCount > 0 {
		fmt.Fprintf(&b, "%d destination UUID collision(s) fail subject/content/author/created_at/nickname verification (sample %v); these source ids cannot be claimed as migrated — remap or fix destination rows first; ",
			report.CollisionCount, report.Collisions)
	}
	if report.UncoveredCount > 0 {
		fmt.Fprintf(&b, "%d source row(s) uncovered — in neither canonical nor exception table (sample %v); refused rather than silently missed; ",
			report.UncoveredCount, report.Uncovered)
	}
	if report.Migrated+report.Excepted != report.LegacyTotal {
		fmt.Fprintf(&b, "destination total %d+%d != independent source count %d; ",
			report.Migrated, report.Excepted, report.LegacyTotal)
	}
	msg := strings.TrimSuffix(b.String(), "; ")
	if msg == "backfill refused:" {
		msg = "backfill refused: reconciliation failed"
	}
	return errors.New(msg)
}

// backfillCollisionSQL / backfillUncoveredSQL / 计数 SQL：目的端独立校验。
// 冲突判定只比对不可变字段（subject 关联、content、author、created_at、nickname）；
// status/deleted_at 等合法 canonical 演进（hide/delete）不参与，重跑不误报。
const (
	backfillCollisionSQL = `
		SELECT src.id FROM wys_post_comments src
		JOIN wys_comments c ON c.id = src.id
		JOIN wys_comment_subjects s ON s.id = c.subject_id
		WHERE s.target_type IS DISTINCT FROM 'post'
		   OR s.target_id  IS DISTINCT FROM src.post_id
		   OR c.content    IS DISTINCT FROM src.content
		   OR c.author_id  IS DISTINCT FROM src.user_id
		   OR c.created_at IS DISTINCT FROM src.created_at
		   OR c.legacy_reply_to_nickname IS DISTINCT FROM src.reply_to_nickname
		ORDER BY src.id LIMIT 21`
	backfillCollisionCountSQL = `
		SELECT count(*) FROM wys_post_comments src
		JOIN wys_comments c ON c.id = src.id
		JOIN wys_comment_subjects s ON s.id = c.subject_id
		WHERE s.target_type IS DISTINCT FROM 'post'
		   OR s.target_id  IS DISTINCT FROM src.post_id
		   OR c.content    IS DISTINCT FROM src.content
		   OR c.author_id  IS DISTINCT FROM src.user_id
		   OR c.created_at IS DISTINCT FROM src.created_at
		   OR c.legacy_reply_to_nickname IS DISTINCT FROM src.reply_to_nickname`
	backfillUncoveredSQL = `
		SELECT src.id FROM wys_post_comments src
		LEFT JOIN wys_comments c ON c.id = src.id
		LEFT JOIN wys_comment_backfill_exceptions e ON e.original_id = src.id
		WHERE c.id IS NULL AND e.original_id IS NULL
		ORDER BY src.id LIMIT 21`
	backfillMigratedCountSQL = `
		SELECT count(*) FROM wys_comments c
		WHERE EXISTS (SELECT 1 FROM wys_post_comments src WHERE src.id = c.id)`
	backfillExceptedCountSQL = `
		SELECT count(*) FROM wys_comment_backfill_exceptions e
		WHERE EXISTS (SELECT 1 FROM wys_post_comments src WHERE src.id = e.original_id)`
)

// verifyBackfillDestination 目的端独立校验（围栏内 / 快照内）：
// 冲突样本与计数、漏行、Migrated/Excepted 真实总数。
func verifyBackfillDestination(ctx context.Context, db *gorm.DB, report *BackfillReport) error {
	var sample []uuid.UUID
	if err := db.WithContext(ctx).Raw(backfillCollisionSQL).Scan(&sample).Error; err != nil {
		return err
	}
	if len(sample) > 0 {
		if len(sample) > 20 {
			sample = sample[:20]
		}
		report.Collisions = sample
		if err := db.WithContext(ctx).Raw(backfillCollisionCountSQL).Scan(&report.CollisionCount).Error; err != nil {
			return err
		}
	}

	if !report.DryRun {
		var uncovered []uuid.UUID
		if err := db.WithContext(ctx).Raw(backfillUncoveredSQL).Scan(&uncovered).Error; err != nil {
			return err
		}
		if len(uncovered) > 0 {
			if len(uncovered) > 20 {
				uncovered = uncovered[:20]
			}
			report.Uncovered = uncovered
			if err := db.WithContext(ctx).Raw(`
				SELECT count(*) FROM wys_post_comments src
				LEFT JOIN wys_comments c ON c.id = src.id
				LEFT JOIN wys_comment_backfill_exceptions e ON e.original_id = src.id
				WHERE c.id IS NULL AND e.original_id IS NULL`).Scan(&report.UncoveredCount).Error; err != nil {
				return err
			}
		}
	}

	if err := db.WithContext(ctx).Raw(backfillMigratedCountSQL).Scan(&report.Migrated).Error; err != nil {
		return err
	}
	return db.WithContext(ctx).Raw(backfillExceptedCountSQL).Scan(&report.Excepted).Error
}

// uuidTargetOnly 只放行能表示为 canonical uuid target_id 的主键；非 UUID 历史主键跳过。
const uuidTargetOnly = ` WHERE id::text ~ '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'`

// collectTargetSubjects 把 (id, author 列) 行变成 subject 行；query 由调用方给出三类目标的作者列。
func collectTargetSubjects(db *gorm.DB, subjects *[]entity.WysCommentSubject, targetType, query string) error {
	rows, err := db.Raw(query).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, authorID string
		if err := rows.Scan(&id, &authorID); err != nil {
			return err
		}
		tid, err := uuid.Parse(id)
		if err != nil {
			return fmt.Errorf("target id %q: %w", id, err)
		}
		var authorPtr *string
		if authorID != "" {
			authorPtr = &authorID
		}
		*subjects = append(*subjects, entity.WysCommentSubject{
			ID:         DeterministicCommentSubjectID(targetType, tid),
			TargetType: targetType,
			TargetID:   tid,
			AuthorID:   authorPtr,
		})
	}
	return rows.Err()
}

func upsertSubjects(ctx context.Context, db *gorm.DB, subjects []entity.WysCommentSubject, report *BackfillReport) error {
	if len(subjects) == 0 {
		return nil
	}
	if report.DryRun {
		ids := make([]uuid.UUID, len(subjects))
		for i := range subjects {
			ids[i] = subjects[i].ID
		}
		var existing int64
		if err := db.WithContext(ctx).Model(&entity.WysCommentSubject{}).
			Where("id IN ?", ids).Count(&existing).Error; err != nil {
			return err
		}
		report.SubjectsExisting = existing
		report.SubjectsCreated = int64(len(subjects)) - existing
		return nil
	}
	const batch = 500
	for start := 0; start < len(subjects); start += batch {
		end := start + batch
		if end > len(subjects) {
			end = len(subjects)
		}
		chunk := subjects[start:end]
		res := db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk)
		if res.Error != nil {
			return res.Error
		}
		report.SubjectsCreated += res.RowsAffected
		report.SubjectsExisting += int64(len(chunk)) - res.RowsAffected
	}
	return nil
}

// legacyCommentRow legacy 源行的 Scan 载体（列名与真实迁移 wys_post_comments 完全一致）。
type legacyCommentRow struct {
	ID        uuid.UUID
	PostID    uuid.UUID
	UserID    string
	Content   string
	Nickname  *string    `gorm:"column:reply_to_nickname"`
	DeletedAt *time.Time
	CreatedAt time.Time
}

// legacyExceptionRaw 隔离行的全字段原样 JSON（含 nickname/created_at/deleted_at），
// 供后续人工裁定与潜在修复使用；源表永远只读。
type legacyExceptionRaw struct {
	ID              uuid.UUID  `json:"id"`
	PostID          uuid.UUID  `json:"post_id"`
	UserID          string     `json:"user_id"`
	Content         string     `json:"content"`
	ReplyToNickname *string    `json:"reply_to_nickname"`
	CreatedAt       *time.Time `json:"created_at"`
	DeletedAt       *time.Time `json:"deleted_at"`
}

// copyLegacyComments 分块（keyset by id）读取 legacy 行后逐块落库。
// 必须先物化整块再写：apply 路径 db 是事务连接，Rows() 游标未关时不能在同一连接上 Exec。
// 首页不带 id > 下界：uuid.Nil（全零）是最小 UUID，`> uuid.Nil` 会把它静默漏掉。
func copyLegacyComments(ctx context.Context, db *gorm.DB, report *BackfillReport) error {
	const batch = 500
	first := true
	lastID := uuid.Nil
	for {
		var chunk []legacyCommentRow
		var err error
		if first {
			err = db.WithContext(ctx).Raw(
				`SELECT id, post_id, user_id, content, reply_to_nickname, deleted_at, created_at
				 FROM wys_post_comments ORDER BY id LIMIT ?`, batch).Scan(&chunk).Error
		} else {
			err = db.WithContext(ctx).Raw(
				`SELECT id, post_id, user_id, content, reply_to_nickname, deleted_at, created_at
				 FROM wys_post_comments WHERE id > ? ORDER BY id LIMIT ?`, lastID, batch).Scan(&chunk).Error
		}
		if err != nil {
			return err
		}
		if len(chunk) == 0 {
			return nil
		}
		first = false

		toInsert := make([]entity.WysComment, 0, len(chunk))
		for i := range chunk {
			row := &chunk[i]
			if reason := legacyContentReason(row.Content); reason != "" {
				if report.DryRun {
					var n int64
					if err := db.WithContext(ctx).Raw(
						`SELECT count(*) FROM wys_comment_backfill_exceptions WHERE original_id = ?`, row.ID).
						Scan(&n).Error; err != nil {
						return err
					}
					if n > 0 {
						continue // 已隔离行：计入 Excepted（SQL 校验），本次不写
					}
					report.ExceptedThisRun++
				} else {
					raw, merr := json.Marshal(legacyExceptionRaw{
						ID: row.ID, PostID: row.PostID, UserID: row.UserID, Content: row.Content,
						ReplyToNickname: row.Nickname,
						CreatedAt:       &row.CreatedAt,
						DeletedAt:       row.DeletedAt,
					})
					if merr != nil {
						return fmt.Errorf("exception raw marshal %s: %w", row.ID, merr)
					}
					res := db.WithContext(ctx).Exec(
						`INSERT INTO wys_comment_backfill_exceptions (original_id, post_id, user_id, content, reason, raw)
						 VALUES (?, ?, ?, ?, ?, ?::jsonb) ON CONFLICT (original_id) DO NOTHING`,
						row.ID, row.PostID, row.UserID, row.Content, reason, string(raw))
					if res.Error != nil {
						return res.Error
					}
					report.ExceptedThisRun += res.RowsAffected
				}
				continue
			}
			status := entity.CommentStatusVisible
			if row.DeletedAt != nil {
				status = entity.CommentStatusDeleted
			}
			if report.DryRun {
				var n int64
				if err := db.WithContext(ctx).Model(&entity.WysComment{}).
					Where("id = ?", row.ID).Count(&n).Error; err != nil {
					return err
				}
				if n > 0 {
					continue // 已迁移行：计入 Migrated（SQL 校验），本次不写
				}
				report.CopiedThisRun++
				continue
			}
			toInsert = append(toInsert, entity.WysComment{
				ID:                    row.ID,
				SubjectID:             DeterministicCommentSubjectID(entity.CommentTargetPost, row.PostID),
				AuthorID:              row.UserID,
				Content:               row.Content,
				LegacyReplyToNickname: row.Nickname,
				PayloadHash:           CanonicalPayloadHash(entity.CommentTargetPost, row.PostID, row.UserID, row.Content, nil, nil),
				ClientMsgID:           nil,
				Status:                status,
				DeletedAt:             row.DeletedAt,
				CreatedAt:             row.CreatedAt,
				UpdatedAt:             row.CreatedAt,
			})
		}
		if !report.DryRun && len(toInsert) > 0 {
			// 批量插入；ON CONFLICT (id) DO NOTHING 保证重跑零覆盖、零复活。
			res := db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&toInsert)
			if res.Error != nil {
				return res.Error
			}
			report.CopiedThisRun += res.RowsAffected
		}
		lastID = chunk[len(chunk)-1].ID
		if len(chunk) < batch {
			return nil
		}
	}
}

// recomputeUnifiedCounters 计数口径重算（§4.4）：comment_count 对 count(status=0)，
// root_count 对 C(r) 谓词行数，reply_count 对 count(root_id=? AND status=0)，
// score 对 2*like_count+reply_count。全部由 canonical 行推导，不读 legacy。
func recomputeUnifiedCounters(ctx context.Context, db *gorm.DB) error {
	if err := db.WithContext(ctx).Exec(`
		UPDATE wys_comments r
		SET reply_count = (SELECT count(*) FROM wys_comments d
		                   WHERE d.root_id = r.id AND d.status = 0),
		    score       = 2 * r.like_count + (SELECT count(*) FROM wys_comments d
		                   WHERE d.root_id = r.id AND d.status = 0)
		WHERE r.root_id IS NULL`).Error; err != nil {
		return err
	}
	return db.WithContext(ctx).Exec(`
		UPDATE wys_comment_subjects s
		SET comment_count = (SELECT count(*) FROM wys_comments c
		                     WHERE c.subject_id = s.id AND c.status = 0),
		    root_count    = (SELECT count(*) FROM wys_comments r
		                     WHERE r.subject_id = s.id AND r.root_id IS NULL
		                       AND (r.status = 0 OR EXISTS (
		                             SELECT 1 FROM wys_comments d
		                             WHERE d.subject_id = r.subject_id AND d.root_id = r.id AND d.status = 0))),
		    updated_at    = now()`).Error
}

// comment_rollout.go 统一评论切换的门与阶段推进（设计 §9.3）。
//
// 阶段机（comment_migration_state，stage 为主键、行累积）：
//
//	A 迁移建立 canonical 三表；B 回填 apply；C shadow-only（public 读/写仍以 legacy
//	为准，canonical 仅供内部核对，不对外权威）；D 原子切换（canonical 读/写开启 +
//	legacy 读别名/写入冻结）；E 收尾。
//
// 当前阶段 = 已出现字母的最大值；组合校验要求出现字母构成 A..当前 的连续前缀
// （如 {A,C} 缺 B → 非法，fail closed：canonical/legacy 读与写全部拒绝，防止在归属
// 未知 / 篡改过的库上继续写 legacy 丢数据，或把未镜像的 canonical 当权威读出去）。
//
// 无缓存：每次调用都新读 comment_migration_state——切换必须对下一个请求立即生效，
// 任何进程不得持有过期阶段快照（D 提交后旧进程若缓存 C，legacy 别名会继续写 legacy）。
//
// 阶段推进（EnterCommentShadow B→C / CutoverCommentsToCanonical C→D）与回填 apply
// 完全同构且原子：SET LOCAL lock_timeout（等待有界）→ advisory 'WYCB'（与回填/cutover
// 串行）→ 阶段守卫 → 三道门维护围栏 → 独立源计数 → subject upsert → 幂等补差复制 →
// 目的端 JOIN 校验 → 计数重算 → 阶段登记。任一校验失败整体回滚——「先补差再切换」
// 与「切换登记」同一事务，不存在丢写窗口。cutover 额外在 wys_post_comments 上建立
// statement 级写入栅栏 trigger（拦截 DML/TRUNCATE），legacy 写入在 D 提交瞬间物理冻结。
package community

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// 统一评论切换阶段（comment_migration_state.stage）。
const (
	CommentStageA = "A"
	CommentStageB = "B"
	CommentStageC = "C"
	CommentStageD = "D"
	CommentStageE = "E"
)

// errStageSchemaAbsent comment_migration_state 不存在（SQLSTATE 42P01）——迁移未执行。
// 经 errors.Is 识别，不引入对 pgconn 类型的直接依赖。
var errStageSchemaAbsent = errors.New("comment_migration_state missing")

// CommentStage 当前切换阶段的判定结果（每次调用新读，无缓存）。
type CommentStage struct {
	// Current 已出现的最大阶段字母；"" 表示 schema 缺失、组合非法或空表。
	Current string
	// SchemaPresent comment_migration_state 表可读（迁移已执行）。
	SchemaPresent bool
	// Valid 阶段组合是 A..Current 的连续前缀。
	Valid bool
	// Reason !Valid 或 !SchemaPresent 时的人类可读原因。
	Reason string
	// Shadow 影子阶段已登记（C/D/E）：canonical 可供内部核对，但 public 仍读 legacy。
	Shadow bool
	// ReadCanonical public canonical 读已权威（阶段 D/E）。C 不是可读切换点。
	ReadCanonical bool
	// WriteCanonical canonical 写已权威（阶段 D/E）。
	WriteCanonical bool
}

// readStageSet 读出已出现的阶段字母集合；42P01 → errStageSchemaAbsent。
func readStageSet(ctx context.Context, db *gorm.DB) (map[byte]bool, error) {
	var stages []string
	if err := db.WithContext(ctx).Raw(`SELECT stage FROM comment_migration_state`).Scan(&stages).Error; err != nil {
		var state interface{ SQLState() string }
		if errors.As(err, &state) && state.SQLState() == "42P01" {
			return nil, errStageSchemaAbsent
		}
		return nil, err
	}
	present := make(map[byte]bool, len(stages))
	for _, s := range stages {
		if len(s) != 1 {
			return nil, fmt.Errorf("comment_migration_state 非法阶段行 %q", s)
		}
		present[s[0]] = true
	}
	return present, nil
}

// validateStageSet 阶段组合校验：连续前缀 + 派生读/写权威开关。
func validateStageSet(present map[byte]bool) CommentStage {
	stage := CommentStage{SchemaPresent: true}
	var max byte
	for c := range present {
		if c < 'A' || c > 'E' {
			stage.Reason = fmt.Sprintf("非法阶段字母 %q", string(c))
			return stage
		}
		if c > max {
			max = c
		}
	}
	if max == 0 {
		stage.Reason = "comment_migration_state 为空（统一评论迁移未完成）"
		return stage
	}
	for c := byte('A'); c < max; c++ {
		if !present[c] {
			stage.Reason = fmt.Sprintf("阶段组合不连续：有 %q 缺 %q", string(max), string(c))
			return stage
		}
	}
	stage.Current = string(max)
	stage.Valid = true
	if max >= 'C' {
		stage.Shadow = true
	}
	if max >= 'D' {
		stage.ReadCanonical = true
		stage.WriteCanonical = true
	}
	return stage
}

// CommentStageInfo 当前阶段判定（服务层切换门共用；错误只在真实 DB 故障时返回）。
func (r *PostgresRepository) CommentStageInfo(ctx context.Context) (CommentStage, error) {
	present, err := readStageSet(ctx, r.db)
	if err != nil {
		if errors.Is(err, errStageSchemaAbsent) {
			return CommentStage{Reason: "comment_migration_state 不存在（统一评论迁移未执行）"}, nil
		}
		return CommentStage{}, err
	}
	return validateStageSet(present), nil
}

// canonicalTablesPresent 判断 canonical 表是否已建。用于区分「迁移从未执行」
// （legacy 读合法）与「阶段元数据缺失但 canonical 已存在」（损坏，必须 fail closed）。
func canonicalTablesPresent(ctx context.Context, db *gorm.DB) (bool, error) {
	var present bool
	err := db.WithContext(ctx).Raw(
		`SELECT to_regclass('wys_comment_subjects') IS NOT NULL OR to_regclass('wys_comments') IS NOT NULL`,
	).Scan(&present).Error
	return present, err
}

// CommentReadGate legacy/public 读是否已切 canonical。与旧 CommentReadSwitched 不同，
// 这里不吞错：
//
//	true, nil   → 阶段 D/E：读 canonical；
//	false, nil  → 迁移未执行（canonical 表也不存在）：读 legacy 是唯一合法来源；
//	false, err  → 阶段非法/DB 故障/「元数据缺失但 canonical 存在」：拒绝回退 legacy
//	              （否则可能把 canonical 已隐藏/删除、legacy 仍可读的正文泄露出去）。
func (r *PostgresRepository) CommentReadGate(ctx context.Context) (bool, error) {
	present, err := readStageSet(ctx, r.db)
	if err != nil {
		if errors.Is(err, errStageSchemaAbsent) {
			canonical, cerr := canonicalTablesPresent(ctx, r.db)
			if cerr != nil {
				return false, cerr
			}
			if canonical {
				return false, fmt.Errorf("comment read gate: stage metadata missing while canonical tables exist")
			}
			return false, nil
		}
		return false, err
	}
	stage := validateStageSet(present)
	if !stage.Valid {
		return false, fmt.Errorf("comment read gate: %s", stage.Reason)
	}
	return stage.ReadCanonical, nil
}

// CommentWriteGate legacy 别名写的三态门：
//
//	true, nil   → 阶段 D/E：写 canonical；
//	false, nil  → 迁移未执行（canonical 表也不存在）或阶段 A/B/C：写 legacy（切换前的正常路径）；
//	false, err  → 组合非法/DB 故障/「元数据缺失但 canonical 存在」：拒绝任何写入
//	              （fail closed，防止丢写/双写分叉）。
func (r *PostgresRepository) CommentWriteGate(ctx context.Context) (bool, error) {
	present, err := readStageSet(ctx, r.db)
	if err != nil {
		if errors.Is(err, errStageSchemaAbsent) {
			canonical, cerr := canonicalTablesPresent(ctx, r.db)
			if cerr != nil {
				return false, cerr
			}
			if canonical {
				return false, fmt.Errorf("comment write gate: stage metadata missing while canonical tables exist")
			}
			return false, nil
		}
		return false, err
	}
	stage := validateStageSet(present)
	if !stage.Valid {
		return false, fmt.Errorf("comment stage gate: %s", stage.Reason)
	}
	return stage.WriteCanonical, nil
}

// 阶段登记 note（如实记录能力边界，运维据此判断，不得据此假设有持续同步）。
const (
	stageShadowNote  = "shadow-only: public reads/writes stay on legacy; canonical is for internal verification only and is NOT authoritative until cutover; continuous mirroring NOT implemented — rerun backfill/cutover to catch up"
	stageCutoverNote = "cutover committed under maintenance fence; canonical reads/writes authoritative; wys_post_comments writes frozen by statement trigger trg_wys_post_comments_writer_fence"
)

// EnterCommentShadow 阶段 B→C：围栏内最后一次差量补齐 + 校验 + 计数重算 + stage C 登记，
// 单事务原子。前置：阶段 B 已登记（回填 apply 已完成）。
func (r *PostgresRepository) EnterCommentShadow(ctx context.Context) (BackfillReport, error) {
	return r.advanceCommentStage(ctx, CommentStageC, stageShadowNote)
}

// CutoverCommentsToCanonical 阶段 C→D：同上 + stage D 登记 + legacy 写入栅栏 trigger。
// 提交后 legacy 写入被物理冻结，canonical 成为唯一写路径。
func (r *PostgresRepository) CutoverCommentsToCanonical(ctx context.Context) (BackfillReport, error) {
	return r.advanceCommentStage(ctx, CommentStageD, stageCutoverNote)
}

// advanceCommentStage 阶段推进事务（B→C / C→D）：advisory + 阶段守卫 + 围栏内补差 +
// 登记，全部原子；任一失败整体回滚且阶段不变。
func (r *PostgresRepository) advanceCommentStage(ctx context.Context, target, note string) (BackfillReport, error) {
	var report BackfillReport
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 等待有界 + advisory（与回填 apply / cutover 共用 'WYCB'，stage 变更全局串行）。
		if err := tx.WithContext(ctx).Exec(applyLockTimeoutSQL).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Exec(`SELECT pg_advisory_xact_lock(?)`, wysBackfillAdvisoryKey).Error; err != nil {
			return err
		}

		// 阶段守卫：当前必须恰为前驱，目标及其后不得已出现。
		present, err := readStageSet(ctx, tx)
		if err != nil {
			return err
		}
		stage := validateStageSet(present)
		if !stage.SchemaPresent || !stage.Valid {
			return fmt.Errorf("stage %s refused: %s", target, stage.Reason)
		}
		pred := string(target[0] - 1)
		if stage.Current != pred {
			return fmt.Errorf("stage %s refused: current stage is %q, must be %q", target, stage.Current, pred)
		}

		// 围栏内最后一次差量补齐 + 校验 + 计数重算（与回填 apply 共用核心）。
		report.DryRun = false
		if err := runBackfillCoreSteps(ctx, tx, &report); err != nil {
			return err
		}

		// 阶段登记（目标行为主键，ON CONFLICT 理论不可达——守卫已拒绝重复推进）。
		if err := tx.WithContext(ctx).Exec(
			`INSERT INTO comment_migration_state (stage, note) VALUES (?, ?) ON CONFLICT (stage) DO NOTHING`,
			target, note).Error; err != nil {
			return err
		}
		if target == CommentStageD {
			return createWriterFenceTrigger(ctx, tx)
		}
		return nil
	})
	if err != nil {
		return report, err
	}
	return report, nil
}

// createWriterFenceTrigger 建立 legacy 写入栅栏：statement 级 BEFORE trigger 拦截
// wys_post_comments 的一切 DML/TRUNCATE。逐条 Exec（$$ 引体内不拆，见回填迁移拆分教训）。
// 事务持 legacy SHARE → CREATE TRIGGER 需 ACCESS EXCLUSIVE：同事务锁升级允许；
// 长读事务会让本步等待（lock_timeout 兜底）。回滚场景由运维 runbook 手工 DROP。
func createWriterFenceTrigger(ctx context.Context, db *gorm.DB) error {
	const fnSQL = `CREATE OR REPLACE FUNCTION wys_comment_writer_fence() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'wys_post_comments is frozen: unified comments cutover committed (comment_migration_state stage D)';
END $$;`
	const dropSQL = `DROP TRIGGER IF EXISTS trg_wys_post_comments_writer_fence ON wys_post_comments`
	const trgSQL = `CREATE TRIGGER trg_wys_post_comments_writer_fence
	BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON wys_post_comments
	FOR EACH STATEMENT EXECUTE FUNCTION wys_comment_writer_fence()`
	if err := db.WithContext(ctx).Exec(fnSQL).Error; err != nil {
		return fmt.Errorf("writer fence function: %w", err)
	}
	if err := db.WithContext(ctx).Exec(dropSQL).Error; err != nil {
		return fmt.Errorf("writer fence drop: %w", err)
	}
	if err := db.WithContext(ctx).Exec(trgSQL).Error; err != nil {
		return fmt.Errorf("writer fence trigger: %w", err)
	}
	return nil
}

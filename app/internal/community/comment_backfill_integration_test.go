//go:build integration

// comment_backfill_integration_test.go 回填生命周期 + APPLY 同步安全集成测试
// （真实 legacy 源表 fixture + 真实 up 迁移产物；设计 §9.1 全链路）。
//
// 执行顺序契约：生命周期在前建立共享 fixture，其后专项测试全部基于自身行的增量断言，
// 互不依赖绝对总数。legacy 源表在统一迁移的临时库中不存在，按真实迁移的列口径建最小
// fixture（wys_posts / wys_short_videos / wys_post_comments；wys_articles 由统一迁移自带）。
package community

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"model/entity"
)

// ensureBackfillSourceTables legacy 源表最小口径（幂等，专项测试可独立 -run 运行）。
func ensureBackfillSourceTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS wys_posts (
			id         uuid PRIMARY KEY,
			user_id    varchar(64) NOT NULL,
			deleted_at timestamptz,
			created_at timestamptz)`,
		`CREATE TABLE IF NOT EXISTS wys_short_videos (
			id         uuid PRIMARY KEY,
			user_id    varchar(64) NOT NULL,
			deleted_at timestamptz,
			created_at timestamptz)`,
		`CREATE TABLE IF NOT EXISTS wys_post_comments (
			id                uuid PRIMARY KEY,
			post_id           uuid NOT NULL,
			user_id           varchar(64) NOT NULL,
			content           text NOT NULL,
			reply_to_nickname varchar(100),
			deleted_at        timestamptz,
			created_at        timestamptz)`,
	} {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func insertLegacyRow(t *testing.T, db *gorm.DB, id, postID uuid.UUID, user, content string, nickname *string, deletedAt, createdAt *time.Time) {
	t.Helper()
	if err := db.Exec(`INSERT INTO wys_post_comments (id, post_id, user_id, content, reply_to_nickname, deleted_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		id, postID, user, content, nickname, deletedAt, createdAt).Error; err != nil {
		t.Fatal(err)
	}
}

func TestCommentStoreIntegration_BackfillLifecycle(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()

	ensureBackfillSourceTables(t, db)

	postA := uuid.MustParse("a0000000-0000-0000-0000-00000000000a")
	postB := uuid.MustParse("a0000000-0000-0000-0000-00000000000b") // 软删帖
	postGhost := uuid.MustParse("a0000000-0000-0000-0000-00000000000c") // 孤立目标
	videoV := uuid.MustParse("a0000000-0000-0000-0000-00000000000d")
	articleX := uuid.MustParse("a0000000-0000-0000-0000-00000000000e")
	seedTime := time.Date(2025, 5, 1, 10, 0, 0, 123456000, time.UTC)

	legacy := []struct {
		id       uuid.UUID
		postID   uuid.UUID
		user     string
		content  string
		nickname *string
		deleted  bool
	}{
		{uuid.MustParse("b0000000-0000-0000-0000-000000000001"), postA, "u1", "hello world", nil, false},
		{uuid.MustParse("b0000000-0000-0000-0000-000000000002"), postA, "u2", "deleted comment", nil, true},
		{uuid.MustParse("b0000000-0000-0000-0000-000000000003"), postA, "u3", "reply via nickname", strPtr("老王"), false},
		{uuid.MustParse("b0000000-0000-0000-0000-000000000004"), postB, "u4", "   ", nil, false},                        // 空白 → 异常
		{uuid.MustParse("b0000000-0000-0000-0000-000000000005"), postB, "u5", strings.Repeat("x", 2001), nil, false},   // 超长 → 异常
		{uuid.MustParse("b0000000-0000-0000-0000-000000000006"), postB, "u6", "  ", nil, false},                        // 仅空格 → 异常
		{uuid.MustParse("b0000000-0000-0000-0000-000000000007"), postGhost, "u7", "orphan target", nil, false},
	}
	for _, c := range legacy {
		var deletedAt *time.Time
		if c.deleted {
			d := seedTime.Add(time.Hour)
			deletedAt = &d
		}
		createdAt := seedTime
		insertLegacyRow(t, db, c.id, c.postID, c.user, c.content, c.nickname, deletedAt, &createdAt)
	}
	for _, ins := range []struct {
		sql    string
		id     uuid.UUID
		author string
		deleted bool
	}{
		{`INSERT INTO wys_posts (id, user_id, deleted_at, created_at) VALUES (?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`, postA, "u-post-a", false},
		{`INSERT INTO wys_posts (id, user_id, deleted_at, created_at) VALUES (?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`, postB, "u-post-b", true},
		{`INSERT INTO wys_short_videos (id, user_id, deleted_at, created_at) VALUES (?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`, videoV, "u-video", false},
	} {
		if err := db.Exec(ins.sql, ins.id, ins.author, boolTime(ins.deleted, seedTime), seedTime).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec(`INSERT INTO wys_articles (id, author_id, title, body, status, source, created_at)
		VALUES (?, ?, ?, ?, ?, 'legacy_row', ?) ON CONFLICT (id) DO NOTHING`,
		articleX, "u-article", "backfill subject article", "article body for subject coverage", 1, seedTime).Error; err != nil {
		t.Fatal(err)
	}

	subA := DeterministicCommentSubjectID(entity.CommentTargetPost, postA)
	subB := DeterministicCommentSubjectID(entity.CommentTargetPost, postB)
	subGhost := DeterministicCommentSubjectID(entity.CommentTargetPost, postGhost)
	subV := DeterministicCommentSubjectID(entity.CommentTargetVideo, videoV)
	subX := DeterministicCommentSubjectID(entity.CommentTargetArticle, articleX)

	// ---- 1) dry-run：报告即 apply 将发生的结果，且零写入 ----
	dry, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !dry.OK || dry.DryRun != true || dry.LegacyTotal != 7 ||
		dry.CopiedThisRun != 4 || dry.ExceptedThisRun != 3 || dry.SubjectsCreated != 5 ||
		dry.Migrated != 0 || dry.Excepted != 0 || dry.CollisionCount != 0 {
		t.Fatalf("dry-run report mismatch: %+v", dry)
	}
	var n int64
	if err := db.Model(&entity.WysComment{}).Where("id IN ?", legacyIDs(legacy)).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("dry-run must not write canonical rows: n=%d err=%v", n, err)
	}
	if err := db.Model(&entity.WysCommentSubject{}).Where("id IN ?", []uuid.UUID{subA, subB, subGhost, subV, subX}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("dry-run must not write subjects: n=%d err=%v", n, err)
	}
	if err := db.Raw(`SELECT count(*) FROM comment_migration_state WHERE stage = 'B'`).Scan(&n).Error; err != nil || n != 0 {
		t.Fatalf("dry-run must not register stage B: n=%d err=%v", n, err)
	}

	// ---- 2) apply：全量镜像 + 异常隔离 + 计数重算 + 阶段 B 登记 ----
	rep, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.LegacyTotal != 7 || rep.CopiedThisRun != 4 || rep.ExceptedThisRun != 3 ||
		rep.Migrated != 4 || rep.Excepted != 3 || rep.SubjectsCreated != 5 {
		t.Fatalf("apply report mismatch: %+v", rep)
	}

	c1 := fetchComment(t, db, legacy[0].id)
	if c1.Status != entity.CommentStatusVisible || c1.ClientMsgID != nil ||
		c1.Content != "hello world" || !c1.CreatedAt.Equal(seedTime) ||
		c1.PayloadHash != CanonicalPayloadHash(entity.CommentTargetPost, postA, "u1", "hello world", nil, nil) ||
		c1.RootID != nil || c1.ReplyToID != nil {
		t.Fatalf("normal row fidelity broken: %+v", c1)
	}
	if c2 := fetchComment(t, db, legacy[1].id); c2.Status != entity.CommentStatusDeleted || c2.DeletedAt == nil {
		t.Fatalf("soft-deleted legacy row must map to status=2 with deleted_at preserved: %+v", c2)
	}
	if c3 := fetchComment(t, db, legacy[2].id); c3.LegacyReplyToNickname == nil || *c3.LegacyReplyToNickname != "老王" {
		t.Fatalf("nickname must be preserved without inventing reply relations: %+v", c3)
	}

	// 孤立目标：subject 存在且 author_id=NULL（真实未知，不填占位作者）。
	if s := fetchSubject(t, db, subGhost); s.AuthorID != nil {
		t.Fatalf("orphan subject must keep author_id NULL, got %+v", s.AuthorID)
	}
	if s := fetchSubject(t, db, subA); s.AuthorID == nil || *s.AuthorID != "u-post-a" {
		t.Fatalf("post author subject mismatch: %+v", s.AuthorID)
	}
	if s := fetchSubject(t, db, subX); s.TargetType != entity.CommentTargetArticle || s.AuthorID == nil || *s.AuthorID != "u-article" {
		t.Fatalf("article subject mismatch: %+v", s)
	}
	// 软删帖同样有 subject（含软删全量覆盖）。
	_ = fetchSubject(t, db, subB)

	// 计数重算：全部由 canonical 行谓词推导。
	if s := fetchSubject(t, db, subA); s.CommentCount != 2 || s.RootCount != 2 {
		t.Fatalf("postA counters: cc=%d rc=%d want 2/2", s.CommentCount, s.RootCount)
	}
	if s := fetchSubject(t, db, subGhost); s.CommentCount != 1 || s.RootCount != 1 {
		t.Fatalf("ghost counters: cc=%d rc=%d want 1/1", s.CommentCount, s.RootCount)
	}
	if s := fetchSubject(t, db, subV); s.CommentCount != 0 || s.RootCount != 0 {
		t.Fatalf("video counters: cc=%d rc=%d want 0/0", s.CommentCount, s.RootCount)
	}

	// 异常隔离表：本组 3 行、reason 正确、raw jsonb 原样保留。
	if err := db.Raw(`SELECT count(*) FROM wys_comment_backfill_exceptions WHERE original_id IN ?`, legacyIDs(legacy)).Scan(&n).Error; err != nil || n != 3 {
		t.Fatalf("exception rows=%d err=%v want 3", n, err)
	}
	var reason string
	if err := db.Raw(`SELECT reason FROM wys_comment_backfill_exceptions WHERE original_id = ?`, legacy[4].id).Scan(&reason).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reason, "too long") {
		t.Fatalf("overlength reason mismatch: %q", reason)
	}
	var rawText string
	if err := db.Raw(`SELECT raw::text FROM wys_comment_backfill_exceptions WHERE original_id = ?`, legacy[3].id).Scan(&rawText).Error; err != nil {
		t.Fatal(err)
	}
	var rawObj legacyExceptionRaw
	if err := json.Unmarshal([]byte(rawText), &rawObj); err != nil {
		t.Fatalf("exception raw must be valid jsonb: %v (%s)", err, rawText)
	}
	if rawObj.Content != "   " || rawObj.UserID != "u4" || rawObj.PostID != postB {
		t.Fatalf("exception raw fidelity broken: %+v", rawObj)
	}

	if err := db.Raw(`SELECT count(*) FROM comment_migration_state WHERE stage = 'B'`).Scan(&n).Error; err != nil || n != 1 {
		t.Fatalf("stage B marker rows=%d err=%v want 1", n, err)
	}
	var note string
	if err := db.Raw(`SELECT note FROM comment_migration_state WHERE stage = 'B'`).Scan(&note).Error; err != nil {
		t.Fatal(err)
	}
	// note 必须如实：连续镜像未实现，重跑回填补差。
	if !strings.Contains(note, "NOT implemented") || !strings.Contains(note, "rerun") {
		t.Fatalf("stage B note must honestly state continuous mirroring is not implemented: %q", note)
	}

	// ---- 3) 幂等重跑：零写入、零复活、全部行计入 Migrated/Excepted ----
	rep2, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep2.OK || rep2.CopiedThisRun != 0 || rep2.ExceptedThisRun != 0 ||
		rep2.Migrated != 4 || rep2.Excepted != 3 ||
		rep2.SubjectsCreated != 0 || rep2.SubjectsExisting != 5 || rep2.LegacyTotal != 7 {
		t.Fatalf("rerun report mismatch: %+v", rep2)
	}

	// ---- 4) 不覆盖 cutover 后 canonical 行、不复活已删除状态 ----
	// 真实状态操作隐藏一条回填行；真实创建路径写入一条 cutover 后新行。
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, legacy[0].id, "admin")); err != nil {
		t.Fatal(err)
	}
	cutover, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subA, TargetType: entity.CommentTargetPost, TargetID: postA,
		AuthorID: "u-post-a", Content: "post-cutover canonical row", ClientMsgID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	rep3, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep3.OK || rep3.CopiedThisRun != 0 || rep3.ExceptedThisRun != 0 ||
		rep3.Migrated != 4 || rep3.Excepted != 3 {
		t.Fatalf("post-cutover rerun report: %+v", rep3)
	}
	if row := fetchComment(t, db, legacy[0].id); row.Status != entity.CommentStatusHidden {
		t.Fatalf("rerun must not resurrect hidden state, got %d", row.Status)
	}
	if row := fetchComment(t, db, legacy[1].id); row.Status != entity.CommentStatusDeleted {
		t.Fatalf("rerun must not resurrect deleted state, got %d", row.Status)
	}
	if row := fetchComment(t, db, cutover.ID); row.ClientMsgID == nil || row.Content != "post-cutover canonical row" {
		t.Fatalf("rerun must not touch post-cutover canonical row: %+v", row)
	}
	// 重算后计数与谓词一致（隐藏行不计数、cutover 行计入）。
	if s := fetchSubject(t, db, subA); s.CommentCount != 2 || s.RootCount != 2 {
		t.Fatalf("post-cutover counters: cc=%d rc=%d want 2/2", s.CommentCount, s.RootCount)
	}

	// ---- 5) 阶段守卫：C/D/E 出现即拒（dry-run 与 apply 皆拒），清理后恢复 ----
	if err := db.Exec(`INSERT INTO comment_migration_state (stage, note) VALUES ('C', 'guard probe') ON CONFLICT (stage) DO NOTHING`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{DryRun: true}); err == nil || !strings.Contains(err.Error(), "backfill refused") {
		t.Fatalf("dry-run under stage C must be refused, got %v", err)
	}
	if _, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{}); err == nil || !strings.Contains(err.Error(), "backfill refused") {
		t.Fatalf("apply under stage C must be refused, got %v", err)
	}
	if err := db.Exec(`DELETE FROM comment_migration_state WHERE stage = 'C'`).Error; err != nil {
		t.Fatal(err)
	}
	if dryAgain, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{DryRun: true}); err != nil || !dryAgain.OK {
		t.Fatalf("guard cleanup must restore backfill eligibility: %+v err=%v", dryAgain, err)
	}
}

// TestCommentStoreIntegration_BackfillReconciliationIndependent 对账非同义反复：
// 报告数字必须与外部观察者用独立 SQL 从库里读出的数字一致（LegacyTotal 是围栏内独立
// count，Migrated/Excepted 是目的端 JOIN），枚举漏行或虚报立即暴露。
func TestCommentStoreIntegration_BackfillReconciliationIndependent(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	ensureBackfillSourceTables(t, db)

	var srcTotal int64
	if err := db.Raw(`SELECT count(*) FROM wys_post_comments`).Scan(&srcTotal).Error; err != nil {
		t.Fatal(err)
	}

	rcPost := uuid.New()
	rcRow := uuid.New()
	rcTime := time.Date(2025, 7, 2, 9, 15, 0, 0, time.UTC)
	insertLegacyRow(t, db, rcRow, rcPost, "u-rc", "reconciliation probe", nil, nil, &rcTime)

	// 独立 dry-run：LegacyTotal 必须等于库内真实源行数（含新增行），四桶之和守恒。
	dry, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !dry.OK || dry.LegacyTotal != srcTotal+1 {
		t.Fatalf("dry-run LegacyTotal must equal independent source count %d, got %+v", srcTotal+1, dry)
	}
	if dry.CopiedThisRun+dry.ExceptedThisRun+dry.Migrated+dry.Excepted != dry.LegacyTotal {
		t.Fatalf("dry-run buckets must cover every source row: %+v", dry)
	}

	rep, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK || rep.LegacyTotal != srcTotal+1 || rep.CopiedThisRun != 1 {
		t.Fatalf("apply report mismatch (want legacy=%d copied=1): %+v", srcTotal+1, rep)
	}
	// 目的端独立复核：canonical 命中源表行数 + 隔离命中数 == 源总数。
	var migrated, excepted int64
	if err := db.Raw(`SELECT count(*) FROM wys_comments c
		WHERE EXISTS (SELECT 1 FROM wys_post_comments src WHERE src.id = c.id)`).Scan(&migrated).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw(`SELECT count(*) FROM wys_comment_backfill_exceptions e
		WHERE EXISTS (SELECT 1 FROM wys_post_comments src WHERE src.id = e.original_id)`).Scan(&excepted).Error; err != nil {
		t.Fatal(err)
	}
	if rep.Migrated != migrated || rep.Excepted != excepted || migrated+excepted != srcTotal+1 {
		t.Fatalf("destination verification mismatch: report=%+v independent migrated=%d excepted=%d src=%d",
			rep, migrated, excepted, srcTotal+1)
	}
	if row := fetchComment(t, db, rcRow); row.Content != "reconciliation probe" || !row.CreatedAt.Equal(rcTime) {
		t.Fatalf("newly inserted legacy row must be mirrored with fidelity: %+v", row)
	}

	// 重跑：零新增写入，归宿数字不变。
	rep2, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep2.OK || rep2.CopiedThisRun != 0 || rep2.Migrated != migrated || rep2.Excepted != excepted {
		t.Fatalf("rerun must be a pure verification pass: %+v", rep2)
	}
}

// TestCommentStoreIntegration_BackfillUUIDZeroRow WHERE id > uuid.Nil 会静默漏掉全零 UUID
// （Nil 即最小 UUID）；首页无下界的 keyset 必须把它复制进 canonical。
func TestCommentStoreIntegration_BackfillUUIDZeroRow(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	ensureBackfillSourceTables(t, db)

	zPost := uuid.New()
	zTime := time.Date(2025, 8, 3, 6, 45, 0, 0, time.UTC)
	insertLegacyRow(t, db, uuid.Nil, zPost, "u-zero", "zero uuid row", nil, nil, &zTime)

	rep, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK {
		t.Fatalf("uuid-zero backfill must reconcile: %+v", rep)
	}
	row := fetchComment(t, db, uuid.Nil)
	if row.Content != "zero uuid row" || row.AuthorID != "u-zero" || !row.CreatedAt.Equal(zTime) {
		t.Fatalf("uuid.Nil legacy row must be mirrored, got %+v", row)
	}
	if row.RootID != nil || row.SubjectID != DeterministicCommentSubjectID(entity.CommentTargetPost, zPost) {
		t.Fatalf("uuid.Nil row subject derivation broken: %+v", row)
	}
	rep2, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep2.OK || rep2.CopiedThisRun != 0 {
		t.Fatalf("rerun must not re-copy uuid.Nil row: %+v", rep2)
	}
}

// TestCommentStoreIntegration_BackfillExceptionRawPreserved 隔离区 raw jsonb 必须原样保留
// 全部 legacy 字段（含 nickname/created_at/deleted_at），重跑与源行漂移都不得覆盖既有裁定行。
func TestCommentStoreIntegration_BackfillExceptionRawPreserved(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	ensureBackfillSourceTables(t, db)

	exPost := uuid.New()
	exRow := uuid.New()
	exCreated := time.Date(2025, 6, 1, 8, 30, 0, 555000000, time.UTC)
	exDeleted := exCreated.Add(2 * time.Hour)
	nickname := "昵称原值"
	insertLegacyRow(t, db, exRow, exPost, "u-ex", "   ", &nickname, &exDeleted, &exCreated)

	if _, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{}); err != nil {
		t.Fatal(err)
	}
	var rawText string
	if err := db.Raw(`SELECT raw::text FROM wys_comment_backfill_exceptions WHERE original_id = ?`, exRow).Scan(&rawText).Error; err != nil {
		t.Fatal(err)
	}
	var rawObj legacyExceptionRaw
	if err := json.Unmarshal([]byte(rawText), &rawObj); err != nil {
		t.Fatal(err)
	}
	if rawObj.ID != exRow || rawObj.PostID != exPost || rawObj.UserID != "u-ex" || rawObj.Content != "   " ||
		rawObj.ReplyToNickname == nil || *rawObj.ReplyToNickname != "昵称原值" ||
		rawObj.CreatedAt == nil || !rawObj.CreatedAt.Equal(exCreated) ||
		rawObj.DeletedAt == nil || !rawObj.DeletedAt.Equal(exDeleted) {
		t.Fatalf("exception raw must preserve every legacy field: %s -> %+v", rawText, rawObj)
	}
	var n int64
	if err := db.Model(&entity.WysComment{}).Where("id = ?", exRow).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("exception row must stay out of canonical: n=%d err=%v", n, err)
	}

	// 源行漂移后重跑：既有裁定行（reason + raw）必须原样保留，绝不覆盖。
	if err := db.Exec(`UPDATE wys_post_comments SET reply_to_nickname = '漂移后', created_at = ?, deleted_at = NULL WHERE id = ?`,
		exCreated.Add(9*time.Hour), exRow).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{}); err != nil {
		t.Fatal(err)
	}
	var ruling struct {
		Raw    string `gorm:"column:raw"`
		Reason string `gorm:"column:reason"`
	}
	if err := db.Raw(`SELECT raw::text AS raw, reason FROM wys_comment_backfill_exceptions WHERE original_id = ?`, exRow).Scan(&ruling).Error; err != nil {
		t.Fatal(err)
	}
	if ruling.Raw != rawText || !strings.Contains(ruling.Reason, "blank") {
		t.Fatalf("rerun must not overwrite the existing ruling row: raw=%s reason=%q", ruling.Raw, ruling.Reason)
	}
}

// TestCommentStoreIntegration_BackfillFenceBlocksLegacyWrite 围栏语义：SHARE 锁持有期间
// legacy 源写入必须停等；释放后写入完成，重跑回填补上该行（绝不静默漏行）。
func TestCommentStoreIntegration_BackfillFenceBlocksLegacyWrite(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	ensureBackfillSourceTables(t, db)

	fPost := uuid.New()
	fRow := uuid.New()
	fTime := time.Date(2025, 9, 4, 12, 0, 0, 0, time.UTC)

	tx1 := db.Begin()
	if tx1.Error != nil {
		t.Fatal(tx1.Error)
	}
	if err := tx1.Exec(`LOCK TABLE wys_post_comments IN SHARE MODE`).Error; err != nil {
		t.Fatal(err)
	}
	inserted := make(chan error, 1)
	go func() {
		inserted <- db.Exec(`INSERT INTO wys_post_comments (id, post_id, user_id, content, created_at)
			VALUES (?, ?, ?, ?, ?)`, fRow, fPost, "u-fence", "fenced write", fTime).Error
	}()
	select {
	case err := <-inserted:
		t.Fatalf("legacy write must block while SHARE fence is held, finished with err=%v", err)
	case <-time.After(400 * time.Millisecond):
	}
	if err := tx1.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-inserted:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("fenced legacy write must complete after fence release")
	}

	rep, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK {
		t.Fatalf("catch-up backfill must reconcile: %+v", rep)
	}
	if row := fetchComment(t, db, fRow); row.Content != "fenced write" || row.AuthorID != "u-fence" {
		t.Fatalf("row written during the fence window must be mirrored on rerun: %+v", row)
	}
}

// TestCommentStoreIntegration_BackfillApplyBlocksBehindUncommittedLegacyWrite apply 的围栏
// 必须等到未提交的 legacy 写结束：提交后该行进入同一次 apply（同一围栏内独立计数 + 复制），
// 绝不在计数与复制之间产生「读到了但没复制」的窗口。
func TestCommentStoreIntegration_BackfillApplyBlocksBehindUncommittedLegacyWrite(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	ensureBackfillSourceTables(t, db)

	var srcTotal int64
	if err := db.Raw(`SELECT count(*) FROM wys_post_comments`).Scan(&srcTotal).Error; err != nil {
		t.Fatal(err)
	}

	uPost := uuid.New()
	uRow := uuid.New()
	uTime := time.Date(2025, 9, 5, 13, 30, 0, 0, time.UTC)
	tx2 := db.Begin()
	if tx2.Error != nil {
		t.Fatal(tx2.Error)
	}
	if err := tx2.Exec(`INSERT INTO wys_post_comments (id, post_id, user_id, content, created_at)
		VALUES (?, ?, ?, ?, ?)`, uRow, uPost, "u-inflight", "inflight write", uTime).Error; err != nil {
		t.Fatal(err)
	}

	type applyResult struct {
		rep BackfillReport
		err error
	}
	done := make(chan applyResult, 1)
	go func() {
		rep, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
		done <- applyResult{rep, err}
	}()
	select {
	case r := <-done:
		t.Fatalf("apply must block behind the uncommitted legacy write, got %+v err=%v", r.rep, r.err)
	case <-time.After(400 * time.Millisecond):
	}
	if err := tx2.Commit().Error; err != nil {
		t.Fatal(err)
	}
	var r applyResult
	select {
	case r = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("apply must finish after the in-flight legacy write commits")
	}
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !r.rep.OK || r.rep.LegacyTotal != srcTotal+1 {
		t.Fatalf("apply must include the committed in-flight row (legacy=%d want %d): %+v",
			r.rep.LegacyTotal, srcTotal+1, r.rep)
	}
	if row := fetchComment(t, db, uRow); row.Content != "inflight write" {
		t.Fatalf("in-flight row must be mirrored by the same apply run: %+v", row)
	}
}

// TestCommentStoreIntegration_BackfillWriterFirstNoDeadlock 写者先行交错（确定性）：
// 写者事务先 FOR UPDATE subject 行（表锁 ROW SHARE）再 INSERT comments —— CommentStore
// 全部 canonical 写路径的锁序。真实回填 apply 必须阻塞在 subjects EXCLUSIVE 门上且不持有
// comments 任何表锁，写者 INSERT 立即可行、提交放行 apply；双方无 40P01、计数精确。
// 旧的单语句三表 SHARE 围栏在此交错下：回填取得三表 SHARE 后等写者行锁，写者 INSERT 等
// comments SHARE → deadlock_timeout 后 40P01 —— 本测试对其构成回归。
func TestCommentStoreIntegration_BackfillWriterFirstNoDeadlock(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	ensureBackfillSourceTables(t, db)

	subID, _ := newSubject(t, db)

	writerTx := db.Begin()
	if writerTx.Error != nil {
		t.Fatal(writerTx.Error)
	}
	if err := writerTx.Exec(`SELECT id FROM wys_comment_subjects WHERE id = ? FOR UPDATE`, subID).Error; err != nil {
		t.Fatal(err)
	}

	type applyResult struct {
		rep BackfillReport
		err error
	}
	applyDone := make(chan applyResult, 1)
	go func() {
		rep, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
		applyDone <- applyResult{rep, err}
	}()
	select {
	case r := <-applyDone:
		t.Fatalf("apply must block at the subjects EXCLUSIVE gate while the writer holds FOR UPDATE, got rep=%+v err=%v", r.rep, r.err)
	case <-time.After(400 * time.Millisecond):
	}

	// 写者恢复：INSERT comments 必须立即可行（新围栏下回填不持有 comments 表锁；
	// 旧 SHARE 围栏下此处停等并与回填成环，deadlock_timeout 后 40P01）。
	wTime := time.Now().UTC()
	wRow := uuid.New()
	if err := writerTx.Exec(`INSERT INTO wys_comments (id, subject_id, author_id, content, payload_hash, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 0, ?, ?)`, wRow, subID, "u-gate-writer", "writer-first row", seedHash(), wTime, wTime).Error; err != nil {
		t.Fatalf("writer INSERT must proceed without deadlock (old SHARE fence would 40P01 here): %v", err)
	}
	if err := writerTx.Commit().Error; err != nil {
		t.Fatal(err)
	}

	var r applyResult
	select {
	case r = <-applyDone:
	case <-time.After(5 * time.Second):
		t.Fatal("apply must finish after the writer commits")
	}
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !r.rep.OK {
		t.Fatalf("apply report must reconcile: %+v", r.rep)
	}
	// counts exact：写者行真实存在，且被围栏内的计数重算计入 subject 谓词。
	row := fetchComment(t, db, wRow)
	if row.Content != "writer-first row" || row.Status != entity.CommentStatusVisible {
		t.Fatalf("writer row fidelity broken: %+v", row)
	}
	s := fetchSubject(t, db, subID)
	if s.CommentCount != 1 || s.RootCount != 1 {
		t.Fatalf("subject counters after apply: cc=%d rc=%d want 1/1", s.CommentCount, s.RootCount)
	}
}

// TestCommentStoreIntegration_BackfillGateQueuesCanonicalWriter 围栏先行（确定性）：
// 用与 apply 第二道围栏逐字相同的手动门模拟「回填已持围栏」——canonical 写者必须在取得
// subject 行锁之前排队（EXCLUSIVE 与其 ROW SHARE 冲突），围栏释放后正常完成、计数精确。
func TestCommentStoreIntegration_BackfillGateQueuesCanonicalWriter(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()

	subID, targetID := newSubject(t, db)

	gate := db.Begin()
	if gate.Error != nil {
		t.Fatal(gate.Error)
	}
	if err := gate.Exec(`LOCK TABLE wys_comment_subjects IN EXCLUSIVE MODE`).Error; err != nil {
		t.Fatal(err)
	}

	type createResult struct {
		c   *entity.WysComment
		err error
	}
	created := make(chan createResult, 1)
	go func() {
		c, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
			SubjectID: subID, TargetType: entity.CommentTargetPost, TargetID: targetID,
			AuthorID: "u-queued", Content: "queued behind gate", ClientMsgID: uuid.NewString(),
		})
		created <- createResult{c, err}
	}()
	select {
	case r := <-created:
		t.Fatalf("canonical writer must queue at the EXCLUSIVE gate before its subject row lock, got %+v err=%v", r.c, r.err)
	case <-time.After(400 * time.Millisecond):
	}

	if err := gate.Commit().Error; err != nil {
		t.Fatal(err)
	}
	var r createResult
	select {
	case r = <-created:
	case <-time.After(5 * time.Second):
		t.Fatal("canonical writer must resume after the gate releases")
	}
	if r.err != nil {
		t.Fatal(r.err)
	}
	row := fetchComment(t, db, r.c.ID)
	if row.Content != "queued behind gate" || row.AuthorID != "u-queued" {
		t.Fatalf("queued writer row fidelity broken: %+v", row)
	}
	s := fetchSubject(t, db, subID)
	if s.CommentCount != 1 || s.RootCount != 1 {
		t.Fatalf("subject counters after queued create: cc=%d rc=%d want 1/1", s.CommentCount, s.RootCount)
	}
}

// TestCommentStoreIntegration_BackfillCollisionRollback 目的端已存在同 UUID 但 subject 关联 /
// 不可变字段与源不一致 = UUID 归属冲突：apply 必须整体回滚并给出可执行报告，
// 绝不把冲突行计入迁移；dry-run 以 OK=false + 明细预测失败。
func TestCommentStoreIntegration_BackfillCollisionRollback(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	ensureBackfillSourceTables(t, db)

	colPost := uuid.New()
	colRow := uuid.New()
	bystanderRow := uuid.New() // 与冲突行同批的正常行，用于验证整体回滚
	colTime := time.Date(2025, 10, 6, 15, 0, 0, 0, time.UTC)
	insertLegacyRow(t, db, colRow, colPost, "u-collide", "collide me", nil, nil, &colTime)
	insertLegacyRow(t, db, bystanderRow, colPost, "u-collide", "innocent bystander", nil, nil, &colTime)

	// 目的端劫持：同 UUID 挂在别的 subject 上（错误归属），内容也不同。
	hijackSubject, hijackTarget := newSubject(t, db)
	if hijackTarget == colPost {
		t.Fatal("hijack subject must not target the legacy post")
	}
	hijacked := entity.WysComment{
		ID: colRow, SubjectID: hijackSubject, AuthorID: "u-hijack",
		Content: "hijacked row", PayloadHash: seedHash(), Status: entity.CommentStatusVisible,
		CreatedAt: colTime.Add(time.Hour), UpdatedAt: colTime.Add(time.Hour),
	}
	if err := db.Create(&hijacked).Error; err != nil {
		t.Fatal(err)
	}

	// 共享测试库可能有前序用例登记的阶段行：以「前/后不变」证明 dry-run 零写入。
	var stagesBefore int64
	if err := db.Raw(`SELECT count(*) FROM comment_migration_state`).Scan(&stagesBefore).Error; err != nil {
		t.Fatal(err)
	}
	dry, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dry.OK || dry.CollisionCount != 1 || len(dry.Collisions) != 1 || dry.Collisions[0] != colRow {
		t.Fatalf("dry-run must predict the UUID ownership collision: %+v", dry)
	}
	// 零写入回归（SQLSTATE 25006）：只读快照不得登记阶段、补行或隔离任何东西。
	var n int64
	var stagesAfter int64
	if err := db.Raw(`SELECT count(*) FROM comment_migration_state`).Scan(&stagesAfter).Error; err != nil || stagesAfter != stagesBefore {
		t.Fatalf("dry-run must not write migration markers: before=%d after=%d err=%v", stagesBefore, stagesAfter, err)
	}
	if err := db.Model(&entity.WysComment{}).Where("id = ?", bystanderRow).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("dry-run must not copy canonical rows: n=%d err=%v", n, err)
	}
	if err := db.Model(&entity.WysCommentSubject{}).Where("target_id = ?", colPost).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("dry-run must not create subjects: n=%d err=%v", n, err)
	}

	var stageBBefore int64
	if err := db.Raw(`SELECT count(*) FROM comment_migration_state WHERE stage = 'B'`).Scan(&stageBBefore).Error; err != nil {
		t.Fatal(err)
	}
	rep, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{})
	if err == nil || !strings.Contains(err.Error(), "collision") || !strings.Contains(err.Error(), "backfill refused") {
		t.Fatalf("apply must refuse with an actionable collision report, got err=%v rep=%+v", err, rep)
	}
	if rep.CollisionCount != 1 || len(rep.Collisions) != 1 || rep.Collisions[0] != colRow {
		t.Fatalf("refusal report must name the colliding source id: %+v err=%v", rep, err)
	}

	// 整体回滚：劫持行原样、无辜行未写入、本组 subject/异常区/阶段登记全部不存在。
	var fresh entity.WysComment
	if err := db.First(&fresh, "id = ?", colRow).Error; err != nil {
		t.Fatal(err)
	}
	if fresh.Content != "hijacked row" || fresh.AuthorID != "u-hijack" || fresh.Status != entity.CommentStatusVisible {
		t.Fatalf("hijacked destination row must be untouched by the refused apply: %+v", fresh)
	}
	if err := db.Model(&entity.WysComment{}).Where("id = ?", bystanderRow).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("refused apply must roll back the innocent row too: n=%d err=%v", n, err)
	}
	if err := db.Model(&entity.WysCommentSubject{}).Where("target_id = ?", colPost).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("refused apply must roll back subjects for this group: n=%d err=%v", n, err)
	}
	if err := db.Raw(`SELECT count(*) FROM comment_migration_state WHERE stage = 'B'`).Scan(&n).Error; err != nil || n != stageBBefore {
		t.Fatalf("refused apply must keep the stage-B marker atomic with the data: before=%d after=%d err=%v", stageBBefore, n, err)
	}
	if err := db.Raw(`SELECT count(*) FROM wys_comment_backfill_exceptions WHERE original_id IN (?)`,
		[]uuid.UUID{colRow, bystanderRow}).Scan(&n).Error; err != nil || n != 0 {
		t.Fatalf("refused apply must not write exception rows: n=%d err=%v", n, err)
	}

	// 源表只读契约：冲突场景下源行原样保留。
	var srcContent string
	if err := db.Raw(`SELECT content FROM wys_post_comments WHERE id = ?`, colRow).Scan(&srcContent).Error; err != nil {
		t.Fatal(err)
	}
	if srcContent != "collide me" {
		t.Fatalf("source table must never be rewritten: %q", srcContent)
	}
}

func strPtr(s string) *string { return &s }

func boolTime(deleted bool, base time.Time) *time.Time {
	if !deleted {
		return nil
	}
	d := base.Add(time.Hour)
	return &d
}

func legacyIDs(rows []struct {
	id       uuid.UUID
	postID   uuid.UUID
	user     string
	content  string
	nickname *string
	deleted  bool
}) []uuid.UUID {
	ids := make([]uuid.UUID, len(rows))
	for i := range rows {
		ids[i] = rows[i].id
	}
	return ids
}

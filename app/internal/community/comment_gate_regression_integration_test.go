//go:build integration

// comment_gate_regression_integration_test.go 针对 coordinator review 的两条真实 PG 回归：
//
//  1. 阶段元数据损坏/缺失时，读门必须 fail closed：canonical 已隐藏/删除、legacy 仍有
//     可读正文时，旧别名/统一 API 都不得回退 legacy 泄露正文。
//  2. ResolveCommentTarget 在连接池上限为 1 时必须能在有界 ctx 内完成（目标行游标
//     不得跨到第二条查询，否则自我饿死直到超时）。
package community

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"app/internal/access"
	"app/internal/delivery/http/middleware"
	"common/config"
	jwtmanager "common/jwt"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model/entity"
)

// TestUnifiedCommentReadGateFailClosed 阶段元数据异常时绝不回退 legacy。
func TestUnifiedCommentReadGateFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUnifiedHTTPDB(t)
	ctx := context.Background()

	postID, commentID := uuid.New(), uuid.New()
	const legacyBody = "legacy-secret-body"
	if err := db.Exec(`INSERT INTO wys_posts (id, user_id) VALUES (?, ?)`, postID, "u-author").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO wys_post_comments (id, post_id, user_id, content, created_at)
		VALUES (?, ?, ?, ?, now())`, commentID, postID, "u-legacy", legacyBody).Error; err != nil {
		t.Fatal(err)
	}

	repo := NewPostgresRepository(db)
	svc := NewService(repo, nil, nil).WithUnifiedComments(repo, access.NewService(access.NewPostgresRepository(db)))

	jwtMgr := jwtmanager.NewManager(config.JWTConfig{Secret: "gate-it-secret-0123456789", ExpireHours: 1})
	engine := gin.New()
	NewRouter(svc, middleware.LocalSessionAuth(jwtMgr, nil), nil, true).Register(engine)

	// 推进到 D：canonical 成为 public 读权威。
	if _, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{DryRun: false}); err != nil {
		t.Fatalf("backfill apply: %v", err)
	}
	if _, err := repo.EnterCommentShadow(ctx); err != nil {
		t.Fatalf("shadow: %v", err)
	}
	if _, err := repo.CutoverCommentsToCanonical(ctx); err != nil {
		t.Fatalf("cutover: %v", err)
	}

	oldAlias := "/api/v1/community/posts/" + postID.String() + "/comments"
	unified := "/api/v1/comments?target_type=post&target_id=" + postID.String()
	get := func(path string) uhResp {
		return uhCall(t, engine, http.MethodGet, path, "", nil, nil)
	}
	corrupt := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatalf("制造阶段异常失败: %v", err)
		}
	}
	restore := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatalf("恢复阶段失败: %v", err)
		}
	}

	// canonical 隐藏：public 读应看不到；legacy 正文仍在源表（可被误回退泄露）。
	if err := db.Exec(`UPDATE wys_comments SET status = ? WHERE id = ?`, entity.CommentStatusHidden, commentID).Error; err != nil {
		t.Fatal(err)
	}
	r := get(oldAlias)
	uhExpectStatus(t, r, http.StatusOK, "canonical hidden 正常读")
	uhAssertNoLeak(t, r, legacyBody)

	corrupt(`INSERT INTO comment_migration_state (stage, note) VALUES ('Q', 'corrupt')`)
	r = get(oldAlias)
	uhExpectStatus(t, r, http.StatusInternalServerError, "非法阶段：旧别名必须 fail closed")
	uhAssertNoLeak(t, r, legacyBody)
	r = get(unified)
	uhExpectStatus(t, r, http.StatusServiceUnavailable, "非法阶段：统一 API 503")
	uhAssertNoLeak(t, r, legacyBody)
	restore(`DELETE FROM comment_migration_state WHERE stage = 'Q'`)

	// canonical 删除（终态墓碑）：同样不得把 legacy 正文读回来。
	if err := db.Exec(`UPDATE wys_comments SET status = ?, deleted_at = now() WHERE id = ?`,
		entity.CommentStatusDeleted, commentID).Error; err != nil {
		t.Fatal(err)
	}
	r = get(oldAlias)
	uhExpectStatus(t, r, http.StatusOK, "canonical deleted 正常读")
	uhAssertNoLeak(t, r, legacyBody)

	corrupt(`INSERT INTO comment_migration_state (stage, note) VALUES ('Q', 'corrupt-2')`)
	r = get(oldAlias)
	uhExpectStatus(t, r, http.StatusInternalServerError, "非法阶段（deleted）：旧别名 fail closed")
	uhAssertNoLeak(t, r, legacyBody)
	restore(`DELETE FROM comment_migration_state WHERE stage = 'Q'`)

	// 阶段表整体缺失但 canonical 表存在：不能当作「迁移未执行」退回 legacy。
	if err := db.Exec(`ALTER TABLE comment_migration_state RENAME TO comment_migration_state_missing`).Error; err != nil {
		t.Fatal(err)
	}
	r = get(oldAlias)
	uhExpectStatus(t, r, http.StatusInternalServerError, "阶段表缺失+canonical 存在：旧别名 fail closed")
	uhAssertNoLeak(t, r, legacyBody)
	r = get(unified)
	uhExpectStatus(t, r, http.StatusServiceUnavailable, "阶段表缺失：统一 API 503")
	uhAssertNoLeak(t, r, legacyBody)

	// 证明 legacy 源数据确实仍可读（否则上面的「不泄露」没有意义）。
	var legacy int64
	if err := db.Table("wys_post_comments").Where("id = ?", commentID).Count(&legacy).Error; err != nil || legacy != 1 {
		t.Fatalf("legacy 源正文应仍在库中: n=%d err=%v", legacy, err)
	}
}

// TestResolveCommentTargetSingleConnPool 连接池上限 1：目标解析/幂等创建/列表
// 都必须在有界 ctx 内完成，不能因为未关闭的游标饿死后续查询。
func TestResolveCommentTargetSingleConnPool(t *testing.T) {
	db := newUnifiedHTTPDB(t)
	ctx := context.Background()

	postID, deletedPostID := uuid.New(), uuid.New()
	for _, sql := range []string{
		`INSERT INTO wys_posts (id, user_id) VALUES ('` + postID.String() + `', 'u-author')`,
		`INSERT INTO wys_posts (id, user_id, deleted_at) VALUES ('` + deletedPostID.String() + `', 'u-author', now())`,
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}

	var dbName string
	if err := db.Raw(`SELECT current_database()`).Scan(&dbName).Error; err != nil {
		t.Fatal(err)
	}
	src, err := resolveAdminSource()
	if err != nil {
		t.Fatal(err)
	}
	poolDB, err := gorm.Open(postgres.Open(buildDSN(src, dbName)), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开 max1 连接: %v", err)
	}
	sqlDB, err := poolDB.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	defer sqlDB.Close()

	repo := NewPostgresRepository(poolDB)
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	target, err := repo.ResolveCommentTarget(lookupCtx, entity.CommentTargetPost, postID)
	if err != nil {
		t.Fatalf("max1 下解析可见目标失败（游标可能未释放）: %v", err)
	}
	if target.TargetID != postID || target.AuthorID == nil || *target.AuthorID != "u-author" || target.SubjectExists {
		t.Fatalf("目标解析字段不符: %+v", target)
	}

	if _, err := repo.ResolveCommentTarget(lookupCtx, entity.CommentTargetPost, deletedPostID); !errors.Is(err, ErrCommentTargetMissing) {
		t.Fatalf("不可见目标应 ErrCommentTargetMissing，得到 %v", err)
	}
	if _, err := repo.ResolveCommentTarget(lookupCtx, entity.CommentTargetPost, uuid.New()); !errors.Is(err, ErrCommentTargetMissing) {
		t.Fatalf("不存在目标应 ErrCommentTargetMissing，得到 %v", err)
	}
	if _, err := repo.ResolveCommentTarget(lookupCtx, "bogus", postID); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("非法 target_type 应 ErrCommentInvalid，得到 %v", err)
	}
	if _, err := repo.ResolveCommentTarget(lookupCtx, entity.CommentTargetPost, uuid.Nil); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("空 target_id 应 ErrCommentInvalid，得到 %v", err)
	}

	if err := repo.EnsureSubject(lookupCtx, target.SubjectID, entity.CommentTargetPost, postID, target.AuthorID); err != nil {
		t.Fatal(err)
	}
	row, created, err := repo.CreateUnifiedCommentIdempotent(lookupCtx, CommentCreateInput{
		SubjectID: target.SubjectID, TargetType: entity.CommentTargetPost, TargetID: postID,
		SubjectAuthorID: target.AuthorID, AuthorID: "u-commenter",
		Content: "single-conn root", ClientMsgID: "k-single-conn",
	})
	if err != nil || !created {
		t.Fatalf("max1 下创建失败: created=%v err=%v", created, err)
	}
	replay, createdAgain, err := repo.CreateUnifiedCommentIdempotent(lookupCtx, CommentCreateInput{
		SubjectID: target.SubjectID, TargetType: entity.CommentTargetPost, TargetID: postID,
		SubjectAuthorID: target.AuthorID, AuthorID: "u-commenter",
		Content: "single-conn root", ClientMsgID: "k-single-conn",
	})
	if err != nil || createdAgain || replay.ID != row.ID {
		t.Fatalf("max1 下幂等重放不符: created=%v id=%v err=%v", createdAgain, replay, err)
	}
	page, err := repo.ListUnifiedRoots(lookupCtx, CommentListFilter{SubjectID: target.SubjectID, Sort: CommentSortLatest, Limit: 20})
	if err != nil || len(page.List) != 1 || page.TotalVisible != 1 || page.TotalRoots != 1 {
		t.Fatalf("max1 下列表失败: page=%+v err=%v", page, err)
	}
	if _, err := repo.ListUnifiedReplies(lookupCtx, row.ID, "", 20); err != nil {
		t.Fatalf("max1 下根回复列表失败: %v", err)
	}
	if _, err := repo.ListUnifiedReplies(lookupCtx, uuid.New(), "", 20); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("不存在的根应 ErrCommentNotFound，得到 %v", err)
	}
}

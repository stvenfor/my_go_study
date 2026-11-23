//go:build integration

package article

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"model/entity"
)

// ---- lab 种子：账号校验 / 幂等 / source 标记 ----

func TestArticleIntegration_EnsureSeedAuthorValidation(t *testing.T) {
	db := openArticleDB(t)
	ctx := context.Background()

	t.Setenv(LabSeedGateEnv, "1")
	t.Setenv(LabSeedAuthorEnv, "seed-author")

	// 账号不存在：明确可执行错误，绝不写行。
	_, err := EnsureSeed(ctx, db)
	if err == nil || os.Getenv(LabSeedAuthorEnv) == "" { // env 必须仍在（防误清）
		t.Fatalf("missing author must error, got %v", err)
	}
	var n int64
	if err := db.Model(&entity.WysArticle{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("failed seed must not write rows, got %d", n)
	}

	// 停用账号同样拒绝。
	insertUser(t, db, "seed-author", entity.UserStatusDisabled, false)
	if _, err := EnsureSeed(ctx, db); err == nil {
		t.Fatal("disabled author must be rejected")
	}

	// 软删账号同样拒绝。
	insertUser(t, db, "seed-author", entity.UserStatusActive, true)
	if _, err := EnsureSeed(ctx, db); err == nil {
		t.Fatal("soft-deleted author must be rejected")
	}

	// 真实活跃账号：3 行种子，全部 source=lab_seed；草稿行验证可见性口径。
	insertUser(t, db, "seed-author", entity.UserStatusActive, false)
	rep, err := EnsureSeed(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Skipped || rep.Inserted != 3 || rep.Existing != 0 {
		t.Fatalf("first seed report: %+v", rep)
	}
	if err := db.Model(&entity.WysArticle{}).
		Where("source = ?", entity.ArticleSourceLabSeed).Count(&n).Error; err != nil || n != 3 {
		t.Fatalf("lab_seed rows=%d err=%v want 3", n, err)
	}

	// 重跑幂等：0 插入 3 已存在，无重复行。
	rep2, err := EnsureSeed(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Inserted != 0 || rep2.Existing != 3 {
		t.Fatalf("rerun seed report: %+v", rep2)
	}
	if err := db.Model(&entity.WysArticle{}).Count(&n).Error; err != nil || n != 3 {
		t.Fatalf("rerun must not duplicate rows: %d err=%v", n, err)
	}
}

// ---- 仓储可见性：公开谓词 / 作者 / 管理员 / 软删 ----

func TestArticleIntegration_RepositoryVisibility(t *testing.T) {
	db := openArticleDB(t)
	ctx := context.Background()
	repo := NewPostgresRepository(db)

	vis := uuid.MustParse("c0000000-0000-0000-0000-000000000001")
	draft := uuid.MustParse("c0000000-0000-0000-0000-000000000002")
	deleted := uuid.MustParse("c0000000-0000-0000-0000-000000000003")
	insertArticle(t, db, vis, "u-author", entity.ArticleStatusPublished, false)
	insertArticle(t, db, draft, "u-author", entity.ArticleStatusDraft, false)
	insertArticle(t, db, deleted, "u-author", entity.ArticleStatusPublished, true)

	// GetVisible：公开谓词只放行 Published 且未软删。
	if a, err := repo.GetVisible(ctx, vis); err != nil || a.ID != vis {
		t.Fatalf("GetVisible published: %v %+v", err, a)
	}
	for _, id := range []uuid.UUID{draft, deleted, uuid.New()} {
		if _, err := repo.GetVisible(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("GetVisible %s must be not found, got %v", id, err)
		}
	}

	// ExistsVisible：评论 subject 写路径用。
	if ok, err := repo.ExistsVisible(ctx, vis); err != nil || !ok {
		t.Fatalf("ExistsVisible published: ok=%v err=%v", ok, err)
	}
	for _, id := range []uuid.UUID{draft, deleted, uuid.New()} {
		if ok, err := repo.ExistsVisible(ctx, id); err != nil || ok {
			t.Fatalf("ExistsVisible %s: ok=%v err=%v want false/nil", id, ok, err)
		}
	}

	// GetForViewer：作者看自己的草稿；管理员看全部未软删；他人与匿名按公开口径。
	if a, err := repo.GetForViewer(ctx, draft, "u-author", false); err != nil || a.ID != draft {
		t.Fatalf("author draft: %v %+v", err, a)
	}
	if _, err := repo.GetForViewer(ctx, draft, "u-other", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other viewer draft must be not found, got %v", err)
	}
	if a, err := repo.GetForViewer(ctx, draft, "u-admin", true); err != nil || a.ID != draft {
		t.Fatalf("admin draft: %v %+v", err, a)
	}
	if _, err := repo.GetForViewer(ctx, deleted, "u-admin", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("admin must not see soft-deleted, got %v", err)
	}
	if _, err := repo.GetForViewer(ctx, uuid.New(), "u-any", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing article must be not found, got %v", err)
	}

	// 与纯谓词一致：取出的行再过 ArticleViewable 必须为真。
	a, err := repo.GetForViewer(ctx, vis, "", false)
	if err != nil || !ArticleViewable(a, "", false) {
		t.Fatalf("repo and predicate must agree: %v %+v", err, a)
	}
}

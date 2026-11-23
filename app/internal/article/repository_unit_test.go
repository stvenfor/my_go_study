// repository_unit_test.go 纯谓词与种子门控的单元测试（无需数据库；门控路径在触碰 db 前返回）。
package article

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"model/entity"
)

func TestArticleViewable(t *testing.T) {
	pub := &entity.WysArticle{AuthorID: "u1", Status: entity.ArticleStatusPublished}
	draft := &entity.WysArticle{AuthorID: "u1", Status: entity.ArticleStatusDraft}
	hidden := &entity.WysArticle{AuthorID: "u1", Status: entity.ArticleStatusHidden}
	deleted := &entity.WysArticle{AuthorID: "u1", Status: entity.ArticleStatusPublished, DeletedAt: ptr(time.Now())}

	cases := []struct {
		a       *entity.WysArticle
		viewer  string
		isAdmin bool
		want    bool
	}{
		{nil, "u1", false, false},
		{deleted, "u1", false, false},   // 软删对作者也不可见
		{deleted, "u1", true, false},    // 软删对管理员也不可见
		{pub, "", false, true},          // 匿名看 Published
		{pub, "u2", false, true},
		{pub, "", true, true},
		{draft, "", false, false},       // 草稿对匿名不可见
		{draft, "u2", false, false},     // 草稿对他人不可见
		{draft, "u1", false, true},      // 作者看自己的草稿
		{draft, "u1", true, true},
		{draft, "", true, true},         // 管理员看全部未软删
		{hidden, "u2", false, false},
		{hidden, "u1", false, true},
		{hidden, "u2", true, true},
	}
	for i, c := range cases {
		if got := ArticleViewable(c.a, c.viewer, c.isAdmin); got != c.want {
			t.Fatalf("case %d: viewable=%v want %v (viewer=%q admin=%v)", i, got, c.want, c.viewer, c.isAdmin)
		}
	}
}

func TestEnsureSeed_GateAndAuthorEnv(t *testing.T) {
	t.Setenv(LabSeedGateEnv, "")
	t.Setenv(LabSeedAuthorEnv, "some-user")

	// 门未开：跳过且不触碰 db（nil 安全）。
	rep, err := EnsureSeed(context.Background(), nil)
	if err != nil {
		t.Fatalf("gate off must not error: %v", err)
	}
	if !rep.Skipped || rep.Reason == "" {
		t.Fatalf("gate off must skip with reason: %+v", rep)
	}

	// 门开但缺作者 env：明确可执行错误，不触碰 db。
	t.Setenv(LabSeedGateEnv, "1")
	t.Setenv(LabSeedAuthorEnv, "")
	_, err = EnsureSeed(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), LabSeedAuthorEnv) {
		t.Fatalf("missing author env must name the env var, got %v", err)
	}

	// 门关时即使作者 env 已设也跳过（显式双门控）。
	t.Setenv(LabSeedGateEnv, "0")
	rep, err = EnsureSeed(context.Background(), nil)
	if err != nil || !rep.Skipped {
		t.Fatalf("gate=0 must skip: %+v err=%v", rep, err)
	}
}

func TestLabSeedArticleID_Deterministic(t *testing.T) {
	a, b := labSeedArticleID(1), labSeedArticleID(1)
	if a != b || a == uuid.Nil {
		t.Fatalf("lab seed id must be deterministic non-nil: %s vs %s", a, b)
	}
	if labSeedArticleID(2) == a {
		t.Fatal("different slot must give different id")
	}
}

func TestErrNotFoundSentinel(t *testing.T) {
	if !errors.Is(ErrNotFound, ErrNotFound) || ErrNotFound.Error() == "" {
		t.Fatal("ErrNotFound sentinel broken")
	}
}

func ptr[T any](v T) *T { return &v }

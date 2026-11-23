package community

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"model/entity"
)

func TestDeterministicCommentSubjectID_StableAndDistinct(t *testing.T) {
	target := uuid.MustParse("00000000-0000-0000-0000-00000000abc1")
	a := DeterministicCommentSubjectID(entity.CommentTargetPost, target)
	b := DeterministicCommentSubjectID(entity.CommentTargetPost, target)
	if a != b {
		t.Fatal("same target must derive the same subject id")
	}
	if a == uuid.Nil {
		t.Fatal("derived id must not be nil")
	}
	video := DeterministicCommentSubjectID(entity.CommentTargetVideo, target)
	other := DeterministicCommentSubjectID(entity.CommentTargetPost, uuid.New())
	if a == video || a == other {
		t.Fatal("different type/target must derive different subject ids")
	}
}

func TestCommentTargetPostLiteralMatchesEntity(t *testing.T) {
	// 校验 SQL 的 'post' 字面量：目的端校验 SQL 硬编码了该值，常量漂移必须立刻暴露。
	if entity.CommentTargetPost != "post" {
		t.Fatalf("entity.CommentTargetPost = %q; backfill verification SQL hardcodes 'post'", entity.CommentTargetPost)
	}
}

func TestLegacyContentReason(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string // 空串 = 可入 canonical
	}{
		{"normal", "hello 世界", ""},
		{"exactly 2000 chars", strings.Repeat("x", 2000), ""},
		{"2001 chars", strings.Repeat("x", 2001), "content too long: 2001 chars > 2000"},
		{"blank", "", "blank content after btrim"},
		{"spaces only", "   ", "blank content after btrim"},
		{"spaces around ok", "  hi  ", ""},
		// PG btrim 只去空格：纯控制字符按 char_length 计，仍可入 canonical（与 DB CHECK 一致）。
		{"tabs count as content", "\t\n", ""},
		{"CJK 1000 chars", strings.Repeat("中", 1000), ""},
		{"CJK 2000 chars", strings.Repeat("中", 2000), ""},
		{"CJK 2001 chars", strings.Repeat("中", 2001), "content too long: 2001 chars > 2000"},
	}
	for _, c := range cases {
		if got := legacyContentReason(c.content); got != c.want {
			t.Fatalf("%s: reason=%q want %q", c.name, got, c.want)
		}
	}
}

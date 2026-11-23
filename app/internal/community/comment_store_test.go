package community

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"model/entity"
)

func TestCanonicalPayloadHash_StableAndUnambiguous(t *testing.T) {
	target := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	root := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	h1 := CanonicalPayloadHash("post", target, "u1", "hello", &root, nil)
	h2 := CanonicalPayloadHash("POST", target, "u1", "hello", &root, nil)
	if h1 != h2 {
		t.Fatal("target_type normalization changed hash")
	}
	if len(h1) != 64 {
		t.Fatalf("hash len=%d want 64", len(h1))
	}
	// pipe 拼接会把 a|b 与 a|b 冲突；规范化 JSON 不会。
	a := CanonicalPayloadHash("post", target, "u|1", "hello", nil, nil)
	b := CanonicalPayloadHash("post", target, "u", "1|hello", nil, nil)
	if a == b {
		t.Fatal("separator ambiguity: different payloads produced same hash")
	}
}

func TestCommentCursorRoundTrip(t *testing.T) {
	// 微秒精度必须无损：同毫秒内不同微秒的行靠它区分（PG timestamptz 精度）。
	base := time.Date(2026, 11, 20, 12, 0, 0, 123456789, time.UTC)
	want := commentCursor{
		Score:       10,
		CreatedAtUS: base.UnixMicro(),
		ID:          uuid.MustParse("00000000-0000-0000-0000-000000000003").String(),
	}
	got, err := decodeCommentCursor(encodeCommentCursor(want))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("cursor round trip got %+v want %+v", got, want)
	}
	if got.CreatedAtUS%1000 == 0 {
		t.Fatal("cursor fixture must carry sub-millisecond precision")
	}
	if _, err := decodeCommentCursor("not-base64!!"); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("malformed cursor err=%v", err)
	}
	empty, err := decodeCommentCursor("")
	if err != nil || empty != (commentCursor{}) {
		t.Fatalf("empty cursor got %+v err=%v", empty, err)
	}
}

func TestContainerDelta_AllTransitions(t *testing.T) {
	cases := []struct {
		before, after bool
		want          int64
	}{
		{false, false, 0},
		{false, true, 1},
		{true, true, 0},
		{true, false, -1},
	}
	for _, c := range cases {
		if got := containerDelta(c.before, c.after); got != c.want {
			t.Fatalf("containerDelta(%v,%v)=%d want %d", c.before, c.after, got, c.want)
		}
	}
}

func TestValidateCommentCreate_RequiredClientMsgID(t *testing.T) {
	target := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	base := CommentCreateInput{
		SubjectID:  uuid.MustParse("00000000-0000-0000-0000-000000000009"),
		TargetType: entity.CommentTargetPost,
		TargetID:   target,
		AuthorID:   "u1",
		Content:    "hello",
	}
	if err := ValidateCommentCreate(base); !errors.Is(err, ErrCommentInvalid) || !strings.Contains(err.Error(), "client_msg_id") {
		t.Fatalf("missing client_msg_id err=%v", err)
	}
	base.ClientMsgID = uuid.NewString()
	if err := ValidateCommentCreate(base); err != nil {
		t.Fatalf("valid input rejected: %v", err)
	}
	base.Content = strings.Repeat("x", 2001)
	if err := ValidateCommentCreate(base); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("overlength content accepted: %v", err)
	}
	// 1000 个中文（3000 bytes）应通过：DB CHECK 是 char_length，不是 octet_length。
	base.Content = strings.Repeat("中", 1000)
	if err := ValidateCommentCreate(base); err != nil {
		t.Fatalf("CJK content rejected by byte count: %v", err)
	}
}

func TestCommentScore_MatchesEntityHelper(t *testing.T) {
	if got := entity.CommentScore(5, 3); got != 13 {
		t.Fatalf("score=%d want 13", got)
	}
}

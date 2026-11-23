// unified_comment_feed_test.go feed 计数/预览在 cutover 前后的取值来源回归护栏。
//
// cutover 前：帖子 CommentCount/预览来自 legacy 表；cutover 后必须整页批量读 canonical，
// 否则旧列会显示过期总数（真实 PG 已在 HTTP 集成测试覆盖，本文件用最小 stub 锁定分支）。
package community

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"model/entity"
)

type feedRepoStub struct {
	anonReadStubRepo
	legacyPreview []entity.WysPostComment
	authors       map[string]entity.AuthorProfile
}

func (s feedRepoStub) PreviewComments(context.Context, uuid.UUID, int) ([]entity.WysPostComment, error) {
	return s.legacyPreview, nil
}

func (s feedRepoStub) AuthorsByIDs(context.Context, []string) (map[string]entity.AuthorProfile, error) {
	return s.authors, nil
}

// feedStoreStub 只实现 loadFeedCanonical 实际调用的两个方法；其余经嵌入接口兜底（不应被调用）。
type feedStoreStub struct {
	UnifiedCommentStore
	switched  bool
	gateErr   error
	summaries map[uuid.UUID]CommentSummary
}

func (s feedStoreStub) CommentReadGate(context.Context) (bool, error) { return s.switched, s.gateErr }

func (s feedStoreStub) PostCommentSummaries(context.Context, []uuid.UUID, int) (map[uuid.UUID]CommentSummary, error) {
	return s.summaries, nil
}

func TestFeedCanonicalAfterCutover(t *testing.T) {
	ctx := context.Background()
	post := entity.WysPost{
		ID: uuid.New(), UserID: "u-author", Content: "post body",
		ImageURLs: []byte("[]"), CommentCount: 99,
	}
	subjectID := DeterministicCommentSubjectID(entity.CommentTargetPost, post.ID)
	canonicalRow := entity.WysComment{
		ID: uuid.New(), SubjectID: subjectID, AuthorID: "u-commenter",
		Content: "canonical preview", Status: entity.CommentStatusVisible,
		CreatedAt: time.Now().UTC(),
	}
	authors := map[string]entity.AuthorProfile{
		"u-author":    {UserID: "u-author", Nickname: "作者"},
		"u-commenter": {UserID: "u-commenter", Nickname: "评论者"},
	}
	store := feedStoreStub{
		switched: true,
		summaries: map[uuid.UUID]CommentSummary{
			subjectID: {Count: 7, Preview: []entity.WysComment{canonicalRow}},
		},
	}
	svc := NewService(feedRepoStub{
		legacyPreview: []entity.WysPostComment{{
			ID: uuid.New(), PostID: post.ID, UserID: "u-legacy", Content: "legacy preview",
		}},
		authors: authors,
	}, nil, nil).WithUnifiedComments(store, nil)

	out, err := svc.mapPosts(ctx, []entity.WysPost{post}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatalf("期望 1 条 post，得到 %d", len(out))
	}
	if out[0].CommentCount != 7 {
		t.Fatalf("cutover 后 CommentCount 应读 canonical（7），得到 %d", out[0].CommentCount)
	}
	if len(out[0].PreviewComments) != 1 || out[0].PreviewComments[0].Content != "canonical preview" ||
		out[0].PreviewComments[0].Nickname != "评论者" {
		t.Fatalf("cutover 后预览应读 canonical: %+v", out[0].PreviewComments)
	}
}

func TestFeedLegacyBeforeCutover(t *testing.T) {
	ctx := context.Background()
	post := entity.WysPost{
		ID: uuid.New(), UserID: "u-author", Content: "post body",
		ImageURLs: []byte("[]"), CommentCount: 99,
	}
	store := feedStoreStub{switched: false}
	svc := NewService(feedRepoStub{
		legacyPreview: []entity.WysPostComment{{
			ID: uuid.New(), PostID: post.ID, UserID: "u-legacy", Content: "legacy preview",
		}},
		authors: map[string]entity.AuthorProfile{
			"u-author": {UserID: "u-author", Nickname: "作者"},
			"u-legacy": {UserID: "u-legacy", Nickname: "老评论"},
		},
	}, nil, nil).WithUnifiedComments(store, nil)

	out, err := svc.mapPosts(ctx, []entity.WysPost{post}, "")
	if err != nil {
		t.Fatal(err)
	}
	if out[0].CommentCount != 99 {
		t.Fatalf("未切读时应保留 legacy 计数，得到 %d", out[0].CommentCount)
	}
	if len(out[0].PreviewComments) != 1 || out[0].PreviewComments[0].Content != "legacy preview" {
		t.Fatalf("未切读时预览应读 legacy: %+v", out[0].PreviewComments)
	}
}

// TestFeedFailsClosedOnStageLookupError 阶段查询失败时 feed 不得静默回退 legacy：
// 否则 canonical 已隐藏/删除、legacy 仍可读的正文会通过预览泄露。
func TestFeedFailsClosedOnStageLookupError(t *testing.T) {
	ctx := context.Background()
	post := entity.WysPost{
		ID: uuid.New(), UserID: "u-author", Content: "post body",
		ImageURLs: []byte("[]"), CommentCount: 99,
	}
	store := feedStoreStub{
		switched: false,
		gateErr:  errors.New("comment read gate: invalid stage"),
	}
	svc := NewService(feedRepoStub{
		legacyPreview: []entity.WysPostComment{{
			ID: uuid.New(), PostID: post.ID, UserID: "u-legacy", Content: "legacy secret body",
		}},
		authors: map[string]entity.AuthorProfile{"u-author": {UserID: "u-author", Nickname: "作者"}},
	}, nil, nil).WithUnifiedComments(store, nil)

	out, err := svc.mapPosts(ctx, []entity.WysPost{post}, "")
	if err == nil {
		t.Fatalf("阶段查询失败必须返回错误，得到 %+v", out)
	}
	if out != nil {
		t.Fatalf("失败时不得返回任何 DTO（可能含 legacy 正文）：%+v", out)
	}
}

package entity

import "testing"

func TestCommentScore_RootsOnly(t *testing.T) {
	if got := CommentScore(3, 4); got != 10 {
		t.Fatalf("CommentScore(3,4)=%d want 10", got)
	}
	if got := CommentScore(0, 0); got != 0 {
		t.Fatalf("CommentScore(0,0)=%d want 0", got)
	}
	if got := CommentScore(7, 0); got != 14 {
		t.Fatalf("CommentScore(7,0)=%d want 14", got)
	}
}

func TestCommentEntityTableNames(t *testing.T) {
	cases := []struct{ got, want string }{
		{WysCommentSubject{}.TableName(), "wys_comment_subjects"},
		{WysComment{}.TableName(), "wys_comments"},
		{WysCommentLike{}.TableName(), "wys_comment_likes"},
		{WysCommentModerationLog{}.TableName(), "wys_comment_moderation_log"},
		{WysArticle{}.TableName(), "wys_articles"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Fatalf("TableName=%s want %s", c.got, c.want)
		}
	}
}

func TestCommentStatusConstants(t *testing.T) {
	if CommentStatusVisible != 0 || CommentStatusHidden != 1 || CommentStatusDeleted != 2 {
		t.Fatal("comment status constants drifted")
	}
	if ArticleStatusDraft != 0 || ArticleStatusPublished != 1 || ArticleStatusHidden != 2 {
		t.Fatal("article status constants drifted")
	}
}

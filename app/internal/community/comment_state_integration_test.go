//go:build integration

// comment_state_integration_test.go 状态操作的隔离库集成测试（设计 §4.3/§4.5 全量增量矩阵）。
//
// 全部用例通过真实 CommentStore 状态方法驱动（Hide/Unhide/Delete/ModDelete/Pin/Unpin），
// 不手工 UPDATE 计数；手工 SQL 仅用于构造回滚用例的「故意破坏的前置状态」与审计行断言。
package community

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"model/entity"
)

func createUnifiedRoot(t *testing.T, repo *PostgresRepository, subjectID, targetID uuid.UUID, author, content string) *entity.WysComment {
	t.Helper()
	row, err := repo.CreateUnifiedComment(ctxBg(), CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: author, Content: content, ClientMsgID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func createUnifiedReply(t *testing.T, repo *PostgresRepository, subjectID, targetID, rootID, replyToID uuid.UUID, author, content string) *entity.WysComment {
	t.Helper()
	row, err := repo.CreateUnifiedComment(ctxBg(), CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: author, Content: content, ClientMsgID: uuid.NewString(),
		RootID:   &rootID, ReplyToID: &replyToID,
	})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func ctxBg() context.Context { return context.Background() }

func countAudit(t *testing.T, db *gorm.DB, commentID uuid.UUID, action string) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&entity.WysCommentModerationLog{}).
		Where("comment_id = ? AND action = ?", commentID, action).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func countAuditAll(t *testing.T, db *gorm.DB, commentID uuid.UUID) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&entity.WysCommentModerationLog{}).
		Where("comment_id = ?", commentID).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func fetchComment(t *testing.T, db *gorm.DB, id uuid.UUID) entity.WysComment {
	t.Helper()
	var c entity.WysComment
	if err := db.First(&c, "id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	return c
}

func stateIn(t *testing.T, id uuid.UUID, actor string) CommentStateInput {
	t.Helper()
	return CommentStateInput{CommentID: id, ActorID: actor}
}

// ---- §4.5：根的 hide/unhide（含「unhide 隐藏根且有可见后代 → root_count 不变」关键用例） ----

func TestCommentStoreIntegration_HideUnhideRootDeltas(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	subjectID, targetID := newSubject(t, db)

	root := createUnifiedRoot(t, repo, subjectID, targetID, "u1", "root to hide")
	reply := createUnifiedReply(t, repo, subjectID, targetID, root.ID, root.ID, "u2", "keeps container alive")

	// 根先置顶：hide 必须级联清置顶。
	if _, err := repo.PinUnifiedComment(ctxBg(), stateIn(t, root.ID, "u-author")); err != nil {
		t.Fatal(err)
	}

	// 隐藏可见根（仍有可见后代）：comment_count −1；C true→true → root_count 0；score 不变；置顶清除。
	res, err := repo.HideUnifiedComment(ctxBg(), stateIn(t, root.ID, "admin"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Comment.Status != entity.CommentStatusHidden {
		t.Fatalf("hide result changed=%v status=%d", res.Changed, res.Comment.Status)
	}
	s := fetchSubject(t, db, subjectID)
	rootRow := fetchComment(t, db, root.ID)
	if s.CommentCount != 1 || s.RootCount != 1 {
		t.Fatalf("hide root w/ visible child: comment_count=%d root_count=%d", s.CommentCount, s.RootCount)
	}
	if rootRow.IsPinned {
		t.Fatal("hide must cascade-clear pin on visible root")
	}
	if rootRow.Score != entity.CommentScore(rootRow.LikeCount, rootRow.ReplyCount) {
		t.Fatalf("hide root must keep score identity: score=%d like=%d reply=%d", rootRow.Score, rootRow.LikeCount, rootRow.ReplyCount)
	}
	if countAudit(t, db, root.ID, entity.CommentActionHide) != 1 {
		t.Fatal("hide must write exactly one hide audit row")
	}
	if countAudit(t, db, root.ID, entity.CommentActionUnpin) != 0 {
		t.Fatal("cascade pin clear must not write a separate unpin audit row")
	}

	// unhide 隐藏根（原有可见后代）：C 前后均 true → root_count 不变（设计 §4.5 关键行）。
	res, err = repo.UnhideUnifiedComment(ctxBg(), stateIn(t, root.ID, "admin"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Comment.Status != entity.CommentStatusVisible {
		t.Fatalf("unhide result changed=%v status=%d", res.Changed, res.Comment.Status)
	}
	if s = fetchSubject(t, db, subjectID); s.CommentCount != 2 || s.RootCount != 1 {
		t.Fatalf("unhide root w/ visible child: comment_count=%d root_count=%d", s.CommentCount, s.RootCount)
	}

	// 隐藏根且无可见后代：先隐藏后代（根仍可见 → C true→true → root_count 不变），
	// 再隐藏根本身（此时无可见后代 → C true→false → root_count −1）。
	if _, err := repo.HideUnifiedComment(ctxBg(), stateIn(t, reply.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if s = fetchSubject(t, db, subjectID); s.RootCount != 1 || s.CommentCount != 1 {
		t.Fatalf("hide reply of visible root: root_count=%d comment_count=%d", s.RootCount, s.CommentCount)
	}
	if _, err := repo.HideUnifiedComment(ctxBg(), stateIn(t, root.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if s = fetchSubject(t, db, subjectID); s.RootCount != 0 || s.CommentCount != 0 {
		t.Fatalf("hide container-less root: root_count=%d comment_count=%d", s.RootCount, s.CommentCount)
	}

	// unhide 无可见后代的隐藏根：C false→true → root_count +1。
	if _, err := repo.UnhideUnifiedComment(ctxBg(), stateIn(t, root.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if s = fetchSubject(t, db, subjectID); s.RootCount != 1 || s.CommentCount != 1 {
		t.Fatalf("unhide root w/o visible children: root_count=%d comment_count=%d", s.RootCount, s.CommentCount)
	}
}

// ---- §4.5：后代的 hide/unhide（reply_count/score 增量 + 最后可见后代往返） ----

func TestCommentStoreIntegration_DescendantHideUnhideDeltas(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	subjectID, targetID := newSubject(t, db)

	root := createUnifiedRoot(t, repo, subjectID, targetID, "u1", "root")
	replyA := createUnifiedReply(t, repo, subjectID, targetID, root.ID, root.ID, "u2", "reply a")
	replyB := createUnifiedReply(t, repo, subjectID, targetID, root.ID, root.ID, "u3", "reply b")
	if _, err := repo.LikeUnifiedComment(ctx, replyA.ID, "u-liker", true); err != nil {
		t.Fatal(err)
	}

	// 隐藏非最后可见后代：comment_count −1；根 reply_count −1、score −1（2*like+reply 恒等式）；
	// 根仍有可见后代 → root_count 不变。
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, replyA.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	s := fetchSubject(t, db, subjectID)
	rootRow := fetchComment(t, db, root.ID)
	if s.CommentCount != 2 || s.RootCount != 1 || rootRow.ReplyCount != 1 {
		t.Fatalf("hide non-last reply: cc=%d rc=%d root_reply=%d", s.CommentCount, s.RootCount, rootRow.ReplyCount)
	}
	if rootRow.Score != entity.CommentScore(rootRow.LikeCount, rootRow.ReplyCount) {
		t.Fatalf("score identity broken: %d vs like=%d reply=%d", rootRow.Score, rootRow.LikeCount, rootRow.ReplyCount)
	}

	// unhide 后代：反向增量。
	if _, err := repo.UnhideUnifiedComment(ctx, stateIn(t, replyA.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if s = fetchSubject(t, db, subjectID); s.CommentCount != 3 {
		t.Fatalf("unhide reply: cc=%d", s.CommentCount)
	}
	if rootRow = fetchComment(t, db, root.ID); rootRow.ReplyCount != 2 {
		t.Fatalf("unhide reply: reply_count=%d want 2", rootRow.ReplyCount)
	}

	// 隐藏根（可见后代仍在 → 容器不变），再隐藏最后一条可见后代：C true→false → root_count −1。
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, replyA.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, root.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if s = fetchSubject(t, db, subjectID); s.RootCount != 1 || s.CommentCount != 1 {
		t.Fatalf("hide root of visible reply: root_count=%d comment_count=%d", s.RootCount, s.CommentCount)
	}
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, replyB.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if s = fetchSubject(t, db, subjectID); s.RootCount != 0 || s.CommentCount != 0 {
		t.Fatalf("hide last visible descendant: root_count=%d comment_count=%d", s.RootCount, s.CommentCount)
	}

	// 计数永不为负 + score 恒等式全程成立。
	if s.CommentCount < 0 || s.RootCount < 0 {
		t.Fatalf("negative counters: %+v", s)
	}
	if r := fetchComment(t, db, root.ID); r.Score != entity.CommentScore(r.LikeCount, r.ReplyCount) {
		t.Fatalf("score identity broken after round trip: %+v", r)
	}
}

// ---- 作者删除 / 管理员删除：增量与审计区分、墓碑正文保留 ----

func TestCommentStoreIntegration_DeleteAuthorAndModDeltas(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	subjectID, targetID := newSubject(t, db)

	root := createUnifiedRoot(t, repo, subjectID, targetID, "u1", "author deletes me")
	originalContent := root.Content

	// 作者删除可见根（无可见后代）：comment_count −1、root_count −1、审计动作 delete；
	// DB 原文保留（公开 DTO 裁剪是 S2 service 的事）。
	res, err := repo.DeleteUnifiedComment(ctx, stateIn(t, root.ID, "u1"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Comment.Status != entity.CommentStatusDeleted || res.Comment.DeletedAt == nil {
		t.Fatalf("author delete result: %+v", res.Comment)
	}
	s := fetchSubject(t, db, subjectID)
	if s.CommentCount != 0 || s.RootCount != 0 {
		t.Fatalf("author delete root deltas: cc=%d rc=%d", s.CommentCount, s.RootCount)
	}
	if countAudit(t, db, root.ID, entity.CommentActionDelete) != 1 ||
		countAudit(t, db, root.ID, entity.CommentActionModDelete) != 0 {
		t.Fatal("author delete audit must be action=delete")
	}
	if row := fetchComment(t, db, root.ID); row.Content != originalContent {
		t.Fatal("deleted comment must retain DB original content for moderation audit")
	}

	// 作者删除可见根（有可见后代）：root_count 0。
	root2 := createUnifiedRoot(t, repo, subjectID, targetID, "u2", "root with children")
	createUnifiedReply(t, repo, subjectID, targetID, root2.ID, root2.ID, "u3", "child")
	if _, err := repo.DeleteUnifiedComment(ctx, stateIn(t, root2.ID, "u2")); err != nil {
		t.Fatal(err)
	}
	if s = fetchSubject(t, db, subjectID); s.RootCount != 1 || s.CommentCount != 1 {
		t.Fatalf("author delete root w/ children: cc=%d rc=%d", s.CommentCount, s.RootCount)
	}

	// 管理员对隐藏根 mod_delete：双方均非可见 → 零增量；审计动作 mod_delete。
	root3 := createUnifiedRoot(t, repo, subjectID, targetID, "u4", "hidden then mod-deleted")
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, root3.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	before := fetchSubject(t, db, subjectID)
	if _, err := repo.ModDeleteUnifiedComment(ctx, stateIn(t, root3.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if s = fetchSubject(t, db, subjectID); s.CommentCount != before.CommentCount || s.RootCount != before.RootCount {
		t.Fatalf("hidden→deleted must be zero visible delta: cc %d→%d rc %d→%d",
			before.CommentCount, s.CommentCount, before.RootCount, s.RootCount)
	}
	if countAudit(t, db, root3.ID, entity.CommentActionModDelete) != 1 {
		t.Fatal("admin delete audit must be action=mod_delete")
	}

	// 管理员删除可见后代：与隐藏同口径（reply_count −1、score −1）。
	root4 := createUnifiedRoot(t, repo, subjectID, targetID, "u5", "root with mod-deleted child")
	child := createUnifiedReply(t, repo, subjectID, targetID, root4.ID, root4.ID, "u6", "child")
	before4 := fetchSubject(t, db, subjectID)
	if _, err := repo.ModDeleteUnifiedComment(ctx, stateIn(t, child.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	r4 := fetchComment(t, db, root4.ID)
	if r4.ReplyCount != 0 || r4.Score != entity.CommentScore(r4.LikeCount, r4.ReplyCount) {
		t.Fatalf("mod delete descendant deltas: reply=%d score=%d", r4.ReplyCount, r4.Score)
	}
	if s = fetchSubject(t, db, subjectID); s.CommentCount != before4.CommentCount-1 {
		t.Fatalf("mod delete descendant: cc=%d want %d", s.CommentCount, before4.CommentCount-1)
	}
}

// ---- 终态墓碑：deleted 永不复活 + 幂等重放不加审计/计数 ----

func TestCommentStoreIntegration_TerminalDeleteAndIdempotentReplays(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	subjectID, targetID := newSubject(t, db)

	root := createUnifiedRoot(t, repo, subjectID, targetID, "u1", "delete once")
	if _, err := repo.DeleteUnifiedComment(ctx, stateIn(t, root.ID, "u1")); err != nil {
		t.Fatal(err)
	}
	s0 := fetchSubject(t, db, subjectID)
	audit0 := countAuditAll(t, db, root.ID)

	// hide/unhide 已删除评论：一律拒绝（终态，永不复活）。
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, root.ID, "admin")); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("hide on deleted must be refused, got %v", err)
	}
	if _, err := repo.UnhideUnifiedComment(ctx, stateIn(t, root.ID, "admin")); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("unhide on deleted must be refused (never revived), got %v", err)
	}
	if row := fetchComment(t, db, root.ID); row.Status != entity.CommentStatusDeleted {
		t.Fatalf("deleted comment must stay deleted after refused transitions, got %d", row.Status)
	}

	// delete / mod_delete 重放：幂等成功空操作（Changed=false），不加审计、不动计数。
	if res, err := repo.DeleteUnifiedComment(ctx, stateIn(t, root.ID, "u1")); err != nil || res.Changed {
		t.Fatalf("delete replay: err=%v changed=%v want nil/false", err, res.Changed)
	}
	if res, err := repo.ModDeleteUnifiedComment(ctx, stateIn(t, root.ID, "admin")); err != nil || res.Changed {
		t.Fatalf("mod delete replay: err=%v changed=%v want nil/false", err, res.Changed)
	}
	if s := fetchSubject(t, db, subjectID); s.CommentCount != s0.CommentCount || s.RootCount != s0.RootCount {
		t.Fatal("replays must not move counters")
	}
	if n := countAuditAll(t, db, root.ID); n != audit0 {
		t.Fatalf("replays must not add audit rows: %d → %d", audit0, n)
	}

	// hide 已隐藏 / unhide 已可见：幂等重放。
	hidden := createUnifiedRoot(t, repo, subjectID, targetID, "u2", "hide twice")
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, hidden.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	sAfterHide := fetchSubject(t, db, subjectID)
	if res, err := repo.HideUnifiedComment(ctx, stateIn(t, hidden.ID, "admin")); err != nil || res.Changed {
		t.Fatalf("hide replay: err=%v changed=%v", err, res.Changed)
	}
	if s := fetchSubject(t, db, subjectID); s.CommentCount != sAfterHide.CommentCount || s.RootCount != sAfterHide.RootCount {
		t.Fatal("hide replay must not move counters")
	}
	if _, err := repo.UnhideUnifiedComment(ctx, stateIn(t, hidden.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if res, err := repo.UnhideUnifiedComment(ctx, stateIn(t, hidden.ID, "admin")); err != nil || res.Changed {
		t.Fatalf("unhide visible replay: err=%v changed=%v", err, res.Changed)
	}
	if s := fetchSubject(t, db, subjectID); s.CommentCount != 1 || s.RootCount != 1 {
		t.Fatalf("unhide cycle must net exactly one visible root: cc=%d rc=%d", s.CommentCount, s.RootCount)
	}
	if n := countAudit(t, db, hidden.ID, entity.CommentActionHide); n != 1 {
		t.Fatalf("hide audit rows=%d want 1", n)
	}
	if n := countAudit(t, db, hidden.ID, entity.CommentActionUnhide); n != 1 {
		t.Fatalf("unhide audit rows=%d want 1", n)
	}
}

// ---- 置顶：单可见置顶、原子替换、幂等、边界拒绝 ----

func TestCommentStoreIntegration_PinFlows(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	subjectID, targetID := newSubject(t, db)

	rootA := createUnifiedRoot(t, repo, subjectID, targetID, "u1", "root a")
	rootB := createUnifiedRoot(t, repo, subjectID, targetID, "u2", "root b")
	descendant := createUnifiedReply(t, repo, subjectID, targetID, rootA.ID, rootA.ID, "u3", "descendant")

	// 置顶可见根；重复置顶为幂等空操作（不加审计）。
	if _, err := repo.PinUnifiedComment(ctx, stateIn(t, rootA.ID, "u-author")); err != nil {
		t.Fatal(err)
	}
	if r := fetchComment(t, db, rootA.ID); !r.IsPinned {
		t.Fatal("root A should be pinned")
	}
	if res, err := repo.PinUnifiedComment(ctx, stateIn(t, rootA.ID, "u-author")); err != nil || res.Changed {
		t.Fatalf("re-pin replay: err=%v changed=%v want nil/false", err, res.Changed)
	}
	if n := countAudit(t, db, rootA.ID, entity.CommentActionPin); n != 1 {
		t.Fatalf("pin audit rows=%d want 1", n)
	}

	// 换根置顶：原子替换——旧根清除 + unpin 审计，新根置顶 + pin 审计，返回 ReplacedPin。
	res, err := repo.PinUnifiedComment(ctx, stateIn(t, rootB.ID, "u-author"))
	if err != nil {
		t.Fatal(err)
	}
	if res.ReplacedPin == nil || *res.ReplacedPin != rootA.ID {
		t.Fatalf("replacement must report replaced pin %v", res.ReplacedPin)
	}
	if r := fetchComment(t, db, rootA.ID); r.IsPinned {
		t.Fatal("old pinned root must be cleared")
	}
	if r := fetchComment(t, db, rootB.ID); !r.IsPinned {
		t.Fatal("new root must be pinned")
	}
	if countAudit(t, db, rootA.ID, entity.CommentActionUnpin) != 1 ||
		countAudit(t, db, rootB.ID, entity.CommentActionPin) != 1 {
		t.Fatal("replacement must audit unpin(old) + pin(new)")
	}

	// 取消置顶 + 幂等重放。
	if _, err := repo.UnpinUnifiedComment(ctx, stateIn(t, rootB.ID, "u-author")); err != nil {
		t.Fatal(err)
	}
	if r := fetchComment(t, db, rootB.ID); r.IsPinned {
		t.Fatal("unpin must clear pin")
	}
	if res, err := repo.UnpinUnifiedComment(ctx, stateIn(t, rootB.ID, "u-author")); err != nil || res.Changed {
		t.Fatalf("unpin replay: err=%v changed=%v", err, res.Changed)
	}
	if n := countAudit(t, db, rootB.ID, entity.CommentActionUnpin); n != 1 {
		t.Fatalf("unpin audit rows=%d want 1", n)
	}

	// 边界：非根、隐藏根、不存在、取消非根置顶。
	if _, err := repo.PinUnifiedComment(ctx, stateIn(t, descendant.ID, "u-author")); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("pin descendant must be invalid, got %v", err)
	}
	if _, err := repo.UnpinUnifiedComment(ctx, stateIn(t, descendant.ID, "u-author")); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("unpin descendant must be invalid, got %v", err)
	}
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, rootB.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.PinUnifiedComment(ctx, stateIn(t, rootB.ID, "u-author")); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("pin hidden root must be invalid, got %v", err)
	}
	if _, err := repo.PinUnifiedComment(ctx, stateIn(t, uuid.New(), "u-author")); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("pin missing must be not found, got %v", err)
	}

	// 隐藏已置顶可见根：级联清置顶（unpin 审计不新增，hide 行即审计）。
	if _, err := repo.UnhideUnifiedComment(ctx, stateIn(t, rootB.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.PinUnifiedComment(ctx, stateIn(t, rootB.ID, "u-author")); err != nil {
		t.Fatal(err)
	}
	unpinBefore := countAudit(t, db, rootB.ID, entity.CommentActionUnpin)
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, rootB.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if r := fetchComment(t, db, rootB.ID); r.IsPinned {
		t.Fatal("hide pinned root must cascade-clear pin")
	}
	if n := countAudit(t, db, rootB.ID, entity.CommentActionUnpin); n != unpinBefore {
		t.Fatalf("cascade clear must not write separate unpin audit: %d → %d", unpinBefore, n)
	}

	// 状态操作缺 actor：信任边界要求已验证身份，store 直接拒绝。
	if _, err := repo.PinUnifiedComment(ctx, CommentStateInput{CommentID: rootA.ID}); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("missing actor must be invalid, got %v", err)
	}
}

// ---- 不可变字段：状态操作只允许碰 status/is_pinned/计数/updated_at ----

func TestCommentStoreIntegration_StateOpsKeepImmutableFields(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	subjectID, targetID := newSubject(t, db)

	root := createUnifiedRoot(t, repo, subjectID, targetID, "u1", "immutable check")
	reply := createUnifiedReply(t, repo, subjectID, targetID, root.ID, root.ID, "u2", "reply immutable")
	before := fetchComment(t, db, reply.ID)

	for _, op := range []struct {
		name string
		fn   func(context.Context, CommentStateInput) (*CommentStateResult, error)
	}{
		{"hide", repo.HideUnifiedComment},
		{"unhide", repo.UnhideUnifiedComment},
		{"delete", repo.DeleteUnifiedComment},
	} {
		if _, err := op.fn(ctx, stateIn(t, reply.ID, "actor")); err != nil {
			t.Fatalf("%s: %v", op.name, err)
		}
		after := fetchComment(t, db, reply.ID)
		beforeClient, afterClient := "", ""
		if before.ClientMsgID != nil {
			beforeClient = *before.ClientMsgID
		}
		if after.ClientMsgID != nil {
			afterClient = *after.ClientMsgID
		}
		if after.SubjectID != before.SubjectID || after.RootID == nil || *after.RootID != *before.RootID ||
			after.ReplyToID == nil || *after.ReplyToID != *before.ReplyToID ||
			after.AuthorID != before.AuthorID || after.Content != before.Content ||
			after.PayloadHash != before.PayloadHash || afterClient != beforeClient {
			t.Fatalf("%s mutated immutable fields: %+v → %+v", op.name, before, after)
		}
		if after.CreatedAt != before.CreatedAt {
			t.Fatalf("%s moved created_at", op.name)
		}
	}
}

// ---- 并发混流：点赞 / 回复 / 状态操作同 subject 并发——无死锁、计数零漂移 ----

func TestCommentStoreIntegration_StateOpsConcurrentNoDrift(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	subjectID, targetID := newSubject(t, db)

	// rootA：只承载 hide/unhide（任何状态下 hide/unhide 都是合法迁移，天然无竞态拒绝）；
	// rootB：永不隐藏，承载点赞 / 新回复 / 置顶（这些操作要求目标可见）。
	rootA := createUnifiedRoot(t, repo, subjectID, targetID, "u-a", "toggle target")
	rootB := createUnifiedRoot(t, repo, subjectID, targetID, "u-b", "stable target")
	existing := createUnifiedReply(t, repo, subjectID, targetID, rootA.ID, rootA.ID, "u-seed", "seed reply")
	replyStable := createUnifiedReply(t, repo, subjectID, targetID, rootB.ID, rootB.ID, "u-seed", "stable reply")

	const workers = 12
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch i % 6 {
			case 0: // 点赞 rootB
				if _, err := repo.LikeUnifiedComment(ctx, rootB.ID, fmt.Sprintf("u-like-%d", i), true); err != nil {
					errs[i] = err
				}
			case 1: // 新建回复（挂在永不隐藏的 rootB 下）
				if _, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
					SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
					AuthorID: fmt.Sprintf("u-w-%d", i), Content: "concurrent reply", ClientMsgID: uuid.NewString(),
					RootID: &rootB.ID, ReplyToID: &rootB.ID,
				}); err != nil {
					errs[i] = err
				}
			case 2: // 隐藏/恢复既有回复（hide/unhide 恒合法）
				if _, err := repo.HideUnifiedComment(ctx, stateIn(t, existing.ID, "admin")); err != nil {
					errs[i] = err
				}
				if _, err := repo.UnhideUnifiedComment(ctx, stateIn(t, existing.ID, "admin")); err != nil {
					errs[i] = err
				}
			case 3: // 置顶/取消置顶 rootB（幂等）
				if _, err := repo.PinUnifiedComment(ctx, stateIn(t, rootB.ID, "u-author")); err != nil {
					errs[i] = err
				}
				if _, err := repo.UnpinUnifiedComment(ctx, stateIn(t, rootB.ID, "u-author")); err != nil {
					errs[i] = err
				}
			case 4: // 隐藏/恢复 rootA（恒合法）
				if _, err := repo.HideUnifiedComment(ctx, stateIn(t, rootA.ID, "admin")); err != nil {
					errs[i] = err
				}
				if _, err := repo.UnhideUnifiedComment(ctx, stateIn(t, rootA.ID, "admin")); err != nil {
					errs[i] = err
				}
			case 5: // 点赞永不隐藏的回复
				if _, err := repo.LikeUnifiedComment(ctx, replyStable.ID, fmt.Sprintf("u-like-%d", i), true); err != nil {
					errs[i] = err
				}
			}
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("worker %d: 并发写路径必须零错误（锁序 subject→root→target）: %v", i, errs[i])
		}
	}

	// 对账：计数与谓词精确一致（§4.4），score 恒等式成立，无负数。
	var cc, rc, neg int64
	if err := db.Raw(`SELECT count(*) FROM wys_comments WHERE subject_id = ? AND status = 0`, subjectID).Scan(&cc).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw(`
		SELECT count(*) FROM wys_comments r
		WHERE r.subject_id = ? AND r.root_id IS NULL
		  AND (r.status = 0 OR EXISTS (SELECT 1 FROM wys_comments d
		        WHERE d.subject_id = r.subject_id AND d.root_id = r.id AND d.status = 0))`, subjectID).Scan(&rc).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Raw(`
		SELECT count(*) FROM wys_comment_subjects
		WHERE id = ? AND (comment_count < 0 OR root_count < 0)`, subjectID).Scan(&neg).Error; err != nil {
		t.Fatal(err)
	}
	if neg != 0 {
		t.Fatalf("subject has negative counters")
	}
	if err := db.Raw(`
		SELECT count(*) FROM wys_comments
		WHERE subject_id = ?
		  AND (like_count < 0 OR reply_count < 0 OR score < 0)`, subjectID).Scan(&neg).Error; err != nil {
		t.Fatal(err)
	}
	s := fetchSubject(t, db, subjectID)
	if s.CommentCount != cc {
		t.Fatalf("comment_count=%d want %d", s.CommentCount, cc)
	}
	if s.RootCount != rc {
		t.Fatalf("root_count=%d want %d", s.RootCount, rc)
	}
	if neg != 0 {
		t.Fatalf("found %d rows with negative counters", neg)
	}
	for _, root := range []*entity.WysComment{rootA, rootB} {
		rootRow := fetchComment(t, db, root.ID)
		if rootRow.Score != entity.CommentScore(rootRow.LikeCount, rootRow.ReplyCount) {
			t.Fatalf("root %s score identity broken: %+v", root.ID, rootRow)
		}
		var replyCount int64
		if err := db.Model(&entity.WysComment{}).
			Where("root_id = ? AND status = 0", root.ID).Count(&replyCount).Error; err != nil {
			t.Fatal(err)
		}
		if rootRow.ReplyCount != replyCount {
			t.Fatalf("root %s reply_count=%d want %d", root.ID, rootRow.ReplyCount, replyCount)
		}
	}
}

// ---- 回滚：故意破坏的前置状态使增量越界 → CHECK 中止事务 → 无半套变更 ----

func TestCommentStoreIntegration_StateOpRollbackOnCounterViolation(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := ctxBg()
	subjectID, targetID := newSubject(t, db)

	root := createUnifiedRoot(t, repo, subjectID, targetID, "u1", "rollback probe")
	auditBefore := countAuditAll(t, db, root.ID)

	// 破坏前置状态：comment_count=0，hide 的 −1 会撞 CHECK (comment_count >= 0)。
	if err := db.Exec(`UPDATE wys_comment_subjects SET comment_count = 0 WHERE id = ?`, subjectID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, root.ID, "admin")); err == nil {
		t.Fatal("counter underflow must abort the transaction")
	}

	// 回滚必须完整：状态未变、审计未写、其余计数未动。
	if row := fetchComment(t, db, root.ID); row.Status != entity.CommentStatusVisible {
		t.Fatalf("status change must roll back, got %d", row.Status)
	}
	if n := countAuditAll(t, db, root.ID); n != auditBefore {
		t.Fatalf("audit rows must roll back: %d → %d", auditBefore, n)
	}
	s := fetchSubject(t, db, subjectID)
	if s.RootCount != 1 {
		t.Fatalf("root_count must roll back, got %d", s.RootCount)
	}

	// 修复前置状态后同一操作必须成功（事务边界外无残留脏状态）。
	if err := db.Exec(`UPDATE wys_comment_subjects SET comment_count = 1 WHERE id = ?`, subjectID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.HideUnifiedComment(ctx, stateIn(t, root.ID, "admin")); err != nil {
		t.Fatal(err)
	}
	if s := fetchSubject(t, db, subjectID); s.CommentCount != 0 || s.RootCount != 0 {
		t.Fatalf("post-fix hide: cc=%d rc=%d", s.CommentCount, s.RootCount)
	}
}

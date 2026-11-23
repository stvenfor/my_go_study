//go:build integration

// zz_unified_comment_http_integration_test.go 统一评论 HTTP 全链路集成测试。
//
// 自建独立临时库（不与包级共享库混用，避免阶段/写入栅栏污染其他用例）：
// 真实 up 迁移 SQL + 真实 legacy 源表/用户/角色 fixture，走真实阶段推进
// A →(apply) B →(shadow) C →(cutover) D，再用 httptest 验证：
//   - 精确信封（空 list 为 []、pinned 为 null、cursor.next 为 null）与 D 前 503；
//   - 阶段 C 仅 shadow：public 读/写仍 legacy，canonical 只供内部核对；
//   - 可选鉴权（匿名放行 / 半凭据 401 / 停用账号 403 且 handler 不执行 / 合法身份保留）；
//   - post / video / article 三类目标及公开可见性（404 不泄露存在性）；
//   - 创建/幂等重放/409 conflict_with、回复、点赞、置顶、审核、终态删除；
//   - 墓碑正文与作者/嵌套 reply_to_author/legacy 别名全部脱敏；
//   - legacy 别名读写与 canonical 同源（旧信封/扁平序保留），cutover 后 legacy 写入被 fence。
package community

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"app/internal/access"
	"app/internal/article"
	"app/internal/delivery/http/dto/response"
	"app/internal/delivery/http/middleware"
	"common/config"
	jwtmanager "common/jwt"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model/entity"
)

// ---- 独立库 harness ----

func newUnifiedHTTPDB(t *testing.T) *gorm.DB {
	t.Helper()
	src, err := resolveAdminSource()
	if err != nil {
		t.Fatal(err)
	}
	admin, err := gorm.Open(postgres.Open(buildDSN(src, "postgres")), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接维护库失败 host=%s:%s（口令不回显）: %v", src.host, src.port, err)
	}
	suffix, err := randomHex(4)
	if err != nil {
		t.Fatal(err)
	}
	name := "comment_http_it_" + fmt.Sprint(time.Now().Unix()) + "_" + suffix
	if err := admin.Exec(fmt.Sprintf(`CREATE DATABASE %q`, name)).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = admin.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, name))
	})
	db, err := gorm.Open(postgres.Open(buildDSN(src, name)), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := execMigrationSQL(db, migrationsPath(t, upMigrationFile)); err != nil {
		t.Fatal(err)
	}
	for _, ddl := range unifiedHTTPFixtureDDL {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("fixture DDL 失败: %v", err)
		}
	}
	return db
}

// unifiedHTTPFixtureDDL 真实列口径的源表/账号/角色 fixture（统一迁移不建这些表）。
var unifiedHTTPFixtureDDL = []string{
	`CREATE TABLE wys_posts (
		id         uuid PRIMARY KEY,
		user_id    varchar(64) NOT NULL,
		deleted_at timestamptz,
		created_at timestamptz NOT NULL DEFAULT now())`,
	`CREATE TABLE wys_short_videos (
		id         uuid PRIMARY KEY,
		user_id    varchar(64) NOT NULL,
		status     smallint NOT NULL DEFAULT 1,
		deleted_at timestamptz,
		created_at timestamptz NOT NULL DEFAULT now())`,
	`CREATE TABLE wys_post_comments (
		id                uuid PRIMARY KEY,
		post_id           uuid NOT NULL,
		user_id           varchar(64) NOT NULL,
		content           text NOT NULL,
		reply_to_nickname varchar(100),
		deleted_at        timestamptz,
		created_at        timestamptz)`,
	`CREATE TABLE users (
		user_id             varchar(64) PRIMARY KEY,
		user_name           varchar(128) NOT NULL,
		email               varchar(255) NOT NULL,
		phone               varchar(32),
		password_hash       varchar(255) NOT NULL,
		status              smallint NOT NULL DEFAULT 0,
		email_verified_at   timestamptz,
		phone_verified_at   timestamptz,
		failed_login_count  integer NOT NULL DEFAULT 0,
		locked_until        timestamptz,
		password_changed_at timestamptz,
		last_login_at       timestamptz,
		avatar_url          text,
		current_store_id    integer,
		created_at          timestamptz NOT NULL DEFAULT now(),
		updated_at          timestamptz NOT NULL DEFAULT now(),
		deleted_at          timestamptz)`,
	`CREATE TABLE user_role (
		user_id    varchar(64) NOT NULL,
		role_code  varchar(64) NOT NULL,
		store_id   integer,
		granted_by varchar(64),
		created_at timestamptz NOT NULL DEFAULT now())`,
}

type unifiedTestGate struct{ denied map[string]bool }

func (g unifiedTestGate) AllowsRequest(_ context.Context, userID string) error {
	if g.denied[userID] {
		return errors.New("account disabled")
	}
	return nil
}

// ---- HTTP 调用与断言工具 ----

type uhResp struct {
	status int
	raw    []byte
	json   map[string]any
}

func uhCall(t *testing.T, engine *gin.Engine, method, path, bearer string, headers map[string]string, payload any) uhResp {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(raw)
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, body)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	out := uhResp{status: rec.Code, raw: rec.Body.Bytes()}
	_ = json.Unmarshal(out.raw, &out.json)
	return out
}

func uhData(t *testing.T, r uhResp) map[string]any {
	t.Helper()
	d, ok := r.json["data"].(map[string]any)
	if !ok {
		t.Fatalf("data 不是对象: status=%d body=%s", r.status, string(r.raw))
	}
	return d
}

func uhList(t *testing.T, d map[string]any) []any {
	t.Helper()
	list, ok := d["list"].([]any)
	if !ok {
		t.Fatalf("list 不是数组: %v", d["list"])
	}
	return list
}

func uhStr(t *testing.T, m map[string]any, key string) string {
	t.Helper()
	v, ok := m[key].(string)
	if !ok {
		t.Fatalf("字段 %s 不是字符串: %v", key, m[key])
	}
	return v
}

func uhBool(t *testing.T, m map[string]any, key string) bool {
	t.Helper()
	v, ok := m[key].(bool)
	if !ok {
		t.Fatalf("字段 %s 不是布尔: %v", key, m[key])
	}
	return v
}

func uhNum(t *testing.T, m map[string]any, key string) int64 {
	t.Helper()
	v, ok := m[key].(float64)
	if !ok {
		t.Fatalf("字段 %s 不是数字: %v", key, m[key])
	}
	return int64(v)
}

func uhFind(t *testing.T, list []any, id string) map[string]any {
	t.Helper()
	for _, it := range list {
		m, ok := it.(map[string]any)
		if ok && uhStr(t, m, "id") == id {
			return m
		}
	}
	t.Fatalf("列表中找不到 id=%s", id)
	return nil
}

func uhExpectStatus(t *testing.T, r uhResp, want int, label string) {
	t.Helper()
	if r.status != want {
		t.Fatalf("%s: status=%d 期望 %d, body=%s", label, r.status, want, string(r.raw))
	}
}

func uhExpectCode(t *testing.T, r uhResp, want int, label string) {
	t.Helper()
	code, ok := r.json["code"].(float64)
	if !ok || int(code) != want {
		t.Fatalf("%s: code=%v 期望 %d, body=%s", label, r.json["code"], want, string(r.raw))
	}
}

func uhAssertNoLeak(t *testing.T, r uhResp, secrets ...string) {
	t.Helper()
	raw := string(r.raw)
	for _, s := range secrets {
		if s == "" {
			continue
		}
		if strings.Contains(raw, s) {
			t.Fatalf("响应泄露了 %q: %s", s, raw)
		}
	}
}

// uhAssertEmptyEnvelope 精确空信封：list=[]、pinned=null、cursor={next:null,has_more:false}、总计 0。
func uhAssertEmptyEnvelope(t *testing.T, r uhResp) {
	t.Helper()
	uhExpectStatus(t, r, 200, "空列表")
	d := uhData(t, r)
	if list := uhList(t, d); len(list) != 0 {
		t.Fatalf("期望空 list，得到 %d 条", len(list))
	}
	if !strings.Contains(string(r.raw), `"list":[]`) {
		t.Fatalf("空 list 必须以 [] 输出: %s", string(r.raw))
	}
	if d["pinned"] != nil {
		t.Fatalf("空列表 pinned 必须为 null: %v", d["pinned"])
	}
	cur, ok := d["cursor"].(map[string]any)
	if !ok {
		t.Fatalf("cursor 不是对象: %v", d["cursor"])
	}
	if cur["next"] != nil || uhBool(t, cur, "has_more") {
		t.Fatalf("cursor 应为 {next:null,has_more:false}: %v", cur)
	}
	if uhNum(t, d, "total_visible") != 0 || uhNum(t, d, "total_roots") != 0 {
		t.Fatalf("空列表总计应为 0: %v", d)
	}
}

// TestUnifiedCommentHTTP 单一顺序用例：阶段推进与数据状态强相关，子步骤共享同一临时库。
func TestUnifiedCommentHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	db := newUnifiedHTTPDB(t)

	// ---- 固定身份与目标 ----
	const (
		uAuthor    = "u-author"
		uCommenter = "u-commenter"
		uOther     = "u-other"
		uAdmin     = "u-admin"
		uDisabled  = "u-disabled"
		uLegacy    = "u-legacy"
	)
	postID := uuid.New()
	postOtherID := uuid.New()
	postDeletedID := uuid.New()
	videoID := uuid.New()
	videoReviewID := uuid.New()
	articlePubID := uuid.New()
	articleDraftID := uuid.New()
	articleDeletedID := uuid.New()
	legacyCommentID := uuid.New()

	insertUser := func(userID, nick string, status int16) {
		t.Helper()
		if err := db.Exec(`INSERT INTO users (user_id, user_name, email, password_hash, status, avatar_url)
			VALUES (?, ?, ?, 'x', ?, '')`, userID, nick, userID+"@example.invalid", status).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []struct {
		id, nick string
		status   int16
	}{
		{uAuthor, "nick-u-author", entity.UserStatusActive},
		{uCommenter, "nick-u-commenter", entity.UserStatusActive},
		{uOther, "nick-u-other", entity.UserStatusActive},
		{uAdmin, "nick-u-admin", entity.UserStatusActive},
		{uDisabled, "nick-u-disabled", entity.UserStatusDisabled},
		{uLegacy, "nick-u-legacy", entity.UserStatusActive},
	} {
		insertUser(u.id, u.nick, u.status)
	}
	if err := db.Exec(`INSERT INTO user_role (user_id, role_code, store_id) VALUES (?, ?, NULL)`,
		uAdmin, entity.RolePlatformAdmin).Error; err != nil {
		t.Fatal(err)
	}
	for _, ddl := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO wys_posts (id, user_id) VALUES (?, ?)`, []any{postID, uAuthor}},
		{`INSERT INTO wys_posts (id, user_id) VALUES (?, ?)`, []any{postOtherID, uAuthor}},
		{`INSERT INTO wys_posts (id, user_id, deleted_at) VALUES (?, ?, now())`, []any{postDeletedID, uAuthor}},
		{`INSERT INTO wys_short_videos (id, user_id, status) VALUES (?, ?, ?)`, []any{videoID, uAuthor, entity.ShortVideoStatusNormal}},
		{`INSERT INTO wys_short_videos (id, user_id, status) VALUES (?, ?, ?)`, []any{videoReviewID, uAuthor, entity.ShortVideoStatusReviewing}},
		{`INSERT INTO wys_articles (id, author_id, title, body, status) VALUES (?, ?, ?, ?, ?)`,
			[]any{articlePubID, uAuthor, "公开文章", "公开正文", entity.ArticleStatusPublished}},
		{`INSERT INTO wys_articles (id, author_id, title, body, status) VALUES (?, ?, ?, ?, ?)`,
			[]any{articleDraftID, uAuthor, "草稿文章", "草稿正文", entity.ArticleStatusDraft}},
		{`INSERT INTO wys_articles (id, author_id, title, body, status, deleted_at) VALUES (?, ?, ?, ?, ?, now())`,
			[]any{articleDeletedID, uAuthor, "已删文章", "已删正文", entity.ArticleStatusPublished}},
		// 唯一一条历史 legacy 评论（cutover 前写入，回填后进入 canonical）。
		{`INSERT INTO wys_post_comments (id, post_id, user_id, content, created_at) VALUES (?, ?, ?, ?, ?)`,
			[]any{legacyCommentID, postID, uLegacy, "legacy hello", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}},
	} {
		if err := db.Exec(ddl.sql, ddl.args...).Error; err != nil {
			t.Fatal(err)
		}
	}

	repo := NewPostgresRepository(db)
	accessSvc := access.NewService(access.NewPostgresRepository(db))
	svc := NewService(repo, nil, nil).WithUnifiedComments(repo, accessSvc)

	jwtMgr := jwtmanager.NewManager(config.JWTConfig{Secret: "unified-http-it-secret-0123456789", ExpireHours: 1})
	auth := middleware.LocalSessionAuth(jwtMgr, nil)
	gate := middleware.RequireActiveAccount(unifiedTestGate{denied: map[string]bool{uDisabled: true}})

	engine := gin.New()
	NewRouter(svc, auth, gate, false).Register(engine)
	articleSvc := article.NewService(article.NewPostgresRepository(db), accessSvc)
	article.NewRouter(articleSvc, auth, gate).Register(engine)

	tokenOf := func(userID string) string {
		t.Helper()
		tok, err := jwtMgr.GenerateUUID(userID, userID+"@example.invalid", userID)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	authorTok, commenterTok, otherTok, adminTok, disabledTok :=
		tokenOf(uAuthor), tokenOf(uCommenter), tokenOf(uOther), tokenOf(uAdmin), tokenOf(uDisabled)

	commentPath := func(targetType string, target uuid.UUID) string {
		return "/api/v1/comments?target_type=" + targetType + "&target_id=" + target.String()
	}
	canonicalCount := func() int64 {
		t.Helper()
		var n int64
		if err := db.Model(&entity.WysComment{}).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	createPayload := func(targetType string, target uuid.UUID, content, key string, replyTo *string) map[string]any {
		return map[string]any{
			"target_type": targetType, "target_id": target.String(),
			"content": content, "client_msg_id": key, "reply_to_id": replyTo,
		}
	}

	// ---- 阶段 A：schema 已就绪但未到 C/D ----
	t.Run("stage_a_reads_503_writes_401", func(t *testing.T) {
		r := uhCall(t, engine, http.MethodGet, commentPath("post", postID), "", nil, nil)
		uhExpectStatus(t, r, http.StatusServiceUnavailable, "阶段 A 读")
		uhExpectCode(t, r, response.CodeNotImplemented, "阶段 A 读")

		r = uhCall(t, engine, http.MethodPost, "/api/v1/comments", commenterTok, nil,
			createPayload("post", postID, "early", "k-early", nil))
		uhExpectStatus(t, r, http.StatusServiceUnavailable, "阶段 A 写")
		uhExpectCode(t, r, response.CodeNotImplemented, "阶段 A 写")

		r = uhCall(t, engine, http.MethodPost, "/api/v1/comments", "", nil,
			createPayload("post", postID, "anon", "k-anon", nil))
		uhExpectStatus(t, r, http.StatusUnauthorized, "匿名写")

		if n := canonicalCount(); n != 0 {
			t.Fatalf("阶段 A 不应有 canonical 行，得到 %d", n)
		}
	})

	// ---- 回填：dry-run 零写；apply 登记 B；shadow 进 C ----
	t.Run("backfill_and_shadow", func(t *testing.T) {
		dry, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{DryRun: true})
		if err != nil {
			t.Fatal(err)
		}
		if !dry.OK || dry.LegacyTotal != 1 || dry.CopiedThisRun != 1 {
			t.Fatalf("dry-run 报告不符: %+v", dry)
		}
		if n := canonicalCount(); n != 0 {
			t.Fatalf("dry-run 不得写 canonical，得到 %d 行", n)
		}
		applied, err := repo.BackfillUnifiedComments(ctx, BackfillOptions{DryRun: false})
		if err != nil {
			t.Fatal(err)
		}
		if !applied.OK || applied.CopiedThisRun != 1 || applied.UncoveredCount != 0 {
			t.Fatalf("apply 报告不符: %+v", applied)
		}
		if _, err := repo.EnterCommentShadow(ctx); err != nil {
			t.Fatalf("进入 shadow: %v", err)
		}
		stage, err := repo.CommentStageInfo(ctx)
		if err != nil || stage.Current != CommentStageC || !stage.Shadow || stage.ReadCanonical || stage.WriteCanonical {
			t.Fatalf("阶段 C 判定不符（应为 shadow-only）: %+v err=%v", stage, err)
		}
	})

	// ---- 阶段 C：shadow-only——public 读/写均未切换，canonical 仅供内部核对 ----
	t.Run("stage_c_shadow_only", func(t *testing.T) {
		for _, p := range []string{commentPath("post", postID), commentPath("post", postOtherID)} {
			r := uhCall(t, engine, http.MethodGet, p, "", nil, nil)
			uhExpectStatus(t, r, http.StatusServiceUnavailable, "C public 读 "+p)
			uhExpectCode(t, r, response.CodeNotImplemented, "C public 读 "+p)
		}

		r := uhCall(t, engine, http.MethodPost, "/api/v1/comments", commenterTok, nil,
			createPayload("post", postID, "still 503", "k-c", nil))
		uhExpectStatus(t, r, http.StatusServiceUnavailable, "C 写")
		uhExpectCode(t, r, response.CodeNotImplemented, "C 写")

		// 内部核对可以读 canonical（shadow 的意义），但这条不经 public API。
		subjectID := DeterministicCommentSubjectID(entity.CommentTargetPost, postID)
		rows, total, err := repo.ListUnifiedFlat(ctx, subjectID, 0, 20)
		if err != nil || total != 1 || len(rows) != 1 || rows[0].ID != legacyCommentID {
			t.Fatalf("C 内部 canonical 核对不符: total=%d rows=%v err=%v", total, rows, err)
		}

		switched, err := repo.CommentReadGate(ctx)
		if err != nil || switched {
			t.Fatalf("C 的 public 读门必须 false,nil；得到 switched=%v err=%v", switched, err)
		}
		if n := canonicalCount(); n != 1 {
			t.Fatalf("C 阶段不应新增 canonical 行，得到 %d", n)
		}
	})

	t.Run("stage_c_optional_auth", func(t *testing.T) {
		// C 阶段 public 读统一 API 仍是 503；可选链只负责身份校验/拒绝。
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, commentPath("post", postID), "", nil, nil),
			http.StatusServiceUnavailable, "匿名读（C 未开放）")

		// 半凭据（只有会话头没有 Authorization）→ 401。
		r := uhCall(t, engine, http.MethodGet, commentPath("post", postID), "", map[string]string{"X-Session-ID": "sess-1"}, nil)
		uhExpectStatus(t, r, http.StatusUnauthorized, "半凭据读")
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID), "", map[string]string{"X-Device-ID": "dev-1"}, nil)
		uhExpectStatus(t, r, http.StatusUnauthorized, "设备头读")

		// 无效 token → 401。
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID), "not-a-token", nil, nil)
		uhExpectStatus(t, r, http.StatusUnauthorized, "无效 token 读")

		// 停用账号 → 403（gate 在 handler 前），且不会新增任何行。
		before := canonicalCount()
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID), disabledTok, nil, nil)
		uhExpectStatus(t, r, http.StatusForbidden, "停用账号读")
		r = uhCall(t, engine, http.MethodPost, "/api/v1/comments", disabledTok, nil,
			createPayload("post", postID, "should not run", "k-disabled", nil))
		uhExpectStatus(t, r, http.StatusForbidden, "停用账号写")
		if after := canonicalCount(); after != before {
			t.Fatalf("gate 拒绝后 handler 仍改了库: %d → %d", before, after)
		}

		// 合法身份通过可选链后同样只能得到 503（能力位断言移到 D 阶段）。
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, commentPath("post", postID), authorTok, nil, nil),
			http.StatusServiceUnavailable, "目标作者读（C 未开放）")
	})

	t.Run("stage_c_legacy_alias_read", func(t *testing.T) {
		// C 阶段 legacy 读写必须成对留在 legacy：旧 GET 读 legacy，新写的 legacy 行
		// 也能被旧 GET 看到，而 canonical/public 统一 API 完全不受影响。
		r := uhCall(t, engine, http.MethodGet,
			"/api/v1/community/posts/"+postID.String()+"/comments?page=1&size=50", otherTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "旧 GET 别名")
		d := uhData(t, r)
		list := uhList(t, d)
		pag, ok := d["pagination"].(map[string]any)
		if !ok {
			t.Fatalf("旧信封缺 pagination: %v", d)
		}
		if len(list) != 1 || uhNum(t, pag, "total") != 1 || uhNum(t, pag, "page") != 1 || uhNum(t, pag, "size") != 50 {
			t.Fatalf("旧 GET 信封不符: %v", d)
		}
		if _, hasCursor := d["cursor"]; hasCursor {
			t.Fatalf("旧信封不应带 cursor: %v", d)
		}
		item := list[0].(map[string]any)
		if uhStr(t, item, "content") != "legacy hello" || uhStr(t, item, "nickname") != "nick-u-legacy" ||
			uhStr(t, item, "post_id") != postID.String() || uhStr(t, item, "create_time") == "" {
			t.Fatalf("旧字段形状不符: %v", item)
		}

		// C 阶段临时 legacy 写（无 fence）：旧 GET 立即可见，canonical 零变化。
		tempLegacyID := uuid.New()
		if err := db.Exec(`INSERT INTO wys_post_comments (id, post_id, user_id, content, created_at)
			VALUES (?, ?, ?, 'c-stage legacy', now())`, tempLegacyID, postID, uLegacy).Error; err != nil {
			t.Fatalf("C 阶段 legacy 写应被允许: %v", err)
		}
		r = uhCall(t, engine, http.MethodGet,
			"/api/v1/community/posts/"+postID.String()+"/comments?page=1&size=50", otherTok, nil, nil)
		if got := len(uhList(t, uhData(t, r))); got != 2 {
			t.Fatalf("C 阶段旧 GET 应读到 2 条 legacy，得到 %d", got)
		}
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, commentPath("post", postID), "", nil, nil),
			http.StatusServiceUnavailable, "C 阶段统一读仍 503")
		if n := canonicalCount(); n != 1 {
			t.Fatalf("C 阶段 legacy 写不应镜像 canonical，得到 %d 行", n)
		}
		// 删除临时行，保持后续 D 阶段计数可预期。
		if err := db.Exec(`DELETE FROM wys_post_comments WHERE id = ?`, tempLegacyID).Error; err != nil {
			t.Fatalf("清理 C 阶段临时 legacy 行: %v", err)
		}
	})

	// ---- Cutover：写入栅栏 + 旧别名写 canonical ----
	t.Run("cutover_and_legacy_write", func(t *testing.T) {
		if _, err := repo.CutoverCommentsToCanonical(ctx); err != nil {
			t.Fatalf("cutover: %v", err)
		}
		stage, err := repo.CommentStageInfo(ctx)
		if err != nil || stage.Current != CommentStageD || !stage.Shadow || !stage.ReadCanonical || !stage.WriteCanonical {
			t.Fatalf("阶段 D 判定不符: %+v err=%v", stage, err)
		}

		err = db.Exec(`INSERT INTO wys_post_comments (id, post_id, user_id, content, created_at)
			VALUES (?, ?, ?, 'fenced', now())`, uuid.New(), postID, uLegacy).Error
		if err == nil {
			t.Fatal("cutover 后 legacy 表写入应被 fence 拒绝")
		}
		if msg := err.Error(); !strings.Contains(msg, "frozen") && !strings.Contains(msg, "fence") {
			t.Fatalf("fence 错误信息不符: %v", err)
		}

		r := uhCall(t, engine, http.MethodPost, "/api/v1/community/posts/"+postID.String()+"/comments",
			commenterTok, nil, map[string]any{"content": "alias canonical", "reply_to_nickname": "old-nick"})
		uhExpectStatus(t, r, http.StatusCreated, "旧 POST 别名")
		item := uhData(t, r)
		aliasID := uhStr(t, item, "id")
		if uhStr(t, item, "content") != "alias canonical" || uhStr(t, item, "reply_to_nickname") != "old-nick" ||
			uhStr(t, item, "nickname") != "nick-u-commenter" {
			t.Fatalf("旧 POST 别名返回不符: %v", item)
		}
		var canonical int64
		if err := db.Model(&entity.WysComment{}).Where("id = ?", aliasID).Count(&canonical).Error; err != nil || canonical != 1 {
			t.Fatalf("旧 POST 别名未写 canonical: n=%d err=%v", canonical, err)
		}

		r = uhCall(t, engine, http.MethodGet,
			"/api/v1/community/posts/"+postID.String()+"/comments?page=1&size=50", otherTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "cutover 后旧 GET")
		d := uhData(t, r)
		list := uhList(t, d)
		if len(list) != 2 || uhNum(t, d["pagination"].(map[string]any), "total") != 2 {
			t.Fatalf("旧 GET 应读到 canonical 2 条: %v", d)
		}
		if uhStr(t, list[0].(map[string]any), "id") != legacyCommentID.String() ||
			uhStr(t, list[1].(map[string]any), "id") != aliasID {
			t.Fatalf("旧 GET 扁平升序不符: %v", list)
		}
	})

	// ---- 阶段 D：public canonical 读开启，可选链保留真实身份 ----
	t.Run("stage_d_optional_auth_capabilities", func(t *testing.T) {
		findLegacy := func(list []any) map[string]any {
			t.Helper()
			for _, raw := range list {
				item := raw.(map[string]any)
				if uhStr(t, item, "id") == legacyCommentID.String() {
					return item
				}
			}
			t.Fatalf("未找到回填评论 %s", legacyCommentID)
			return nil
		}

		// 匿名：能力位全 false（服务端派生，无伪造身份）。
		r := uhCall(t, engine, http.MethodGet, commentPath("post", postID), "", nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "匿名读")
		item := findLegacy(uhList(t, uhData(t, r)))
		for _, k := range []string{"can_reply", "can_like", "can_delete", "can_pin", "can_moderate", "is_liked"} {
			if uhBool(t, item, k) {
				t.Fatalf("匿名 %s 应为 false", k)
			}
		}

		// 目标作者：可置顶/回复/点赞，不可删他人评论、不可审核。
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID), authorTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "目标作者读")
		item = findLegacy(uhList(t, uhData(t, r)))
		if !uhBool(t, item, "can_pin") || uhBool(t, item, "can_delete") || uhBool(t, item, "can_moderate") {
			t.Fatalf("目标作者能力位不符: %v", item)
		}

		// 管理员：审核/置顶/删除全开。
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID), adminTok, nil, nil)
		item = findLegacy(uhList(t, uhData(t, r)))
		if !uhBool(t, item, "can_moderate") || !uhBool(t, item, "can_pin") || !uhBool(t, item, "can_delete") {
			t.Fatalf("管理员能力位不符: %v", item)
		}

		// 评论实际作者：可删自己的评论。
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID), tokenOf(uLegacy), nil, nil)
		item = findLegacy(uhList(t, uhData(t, r)))
		if !uhBool(t, item, "can_delete") || uhBool(t, item, "can_pin") || uhBool(t, item, "can_moderate") {
			t.Fatalf("评论作者能力位不符: %v", item)
		}
	})

	t.Run("stage_d_target_visibility_and_query_validation", func(t *testing.T) {
		cases := []string{
			commentPath("post", postDeletedID),
			commentPath("video", videoReviewID),
			commentPath("article", articleDraftID),
			"/api/v1/comments?target_type=post&target_id=" + uuid.NewString(),
		}
		for _, p := range cases {
			r := uhCall(t, engine, http.MethodGet, p, "", nil, nil)
			uhExpectStatus(t, r, http.StatusNotFound, "不可见目标 "+p)
			uhExpectCode(t, r, response.CodeNotFound, "不可见目标 "+p)
		}
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet,
			"/api/v1/comments?target_type=nope&target_id="+postID.String(), "", nil, nil),
			http.StatusBadRequest, "非法 target_type")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet,
			"/api/v1/comments?target_type=short_video&target_id="+postID.String(), "", nil, nil),
			http.StatusBadRequest, "short_video 不是合法 target_type")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet,
			"/api/v1/comments?target_type=post&target_id=bad", "", nil, nil),
			http.StatusBadRequest, "非法 target_id")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet,
			commentPath("post", postID)+"&limit=0", "", nil, nil),
			http.StatusBadRequest, "非法 limit")

		// 合法但尚无任何评论的目标：空信封；非法 sort/cursor 仍须 400（不能被空提前返回吞掉）。
		uhAssertEmptyEnvelope(t, uhCall(t, engine, http.MethodGet, commentPath("post", postOtherID), "", nil, nil))
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet,
			commentPath("post", postOtherID)+"&sort=bogus", "", nil, nil),
			http.StatusBadRequest, "无 subject 时非法 sort")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet,
			commentPath("post", postOtherID)+"&cursor=not-base64", "", nil, nil),
			http.StatusBadRequest, "无 subject 时非法 cursor")
	})

	// ---- 统一写路径（阶段 D）----
	var rootID, replyID, videoCommentID string
	t.Run("create_idempotency_conflict", func(t *testing.T) {
		r := uhCall(t, engine, http.MethodPost, "/api/v1/comments", otherTok, nil,
			createPayload("post", postID, "secret-unified-root", "k-root-1", nil))
		uhExpectStatus(t, r, http.StatusCreated, "创建根评论")
		item := uhData(t, r)
		rootID = uhStr(t, item, "id")
		if uhStr(t, item, "content") != "secret-unified-root" || uhStr(t, item, "content_state") != "visible" {
			t.Fatalf("创建返回不符: %v", item)
		}
		author := item["author"].(map[string]any)
		if uhStr(t, author, "user_id") != uOther || uhBool(t, author, "is_author") {
			t.Fatalf("作者派生不符: %v", author)
		}
		if !uhBool(t, item, "can_like") || !uhBool(t, item, "can_reply") || !uhBool(t, item, "can_delete") ||
			uhBool(t, item, "can_pin") || uhBool(t, item, "can_moderate") {
			t.Fatalf("作者能力位不符: %v", item)
		}

		// 同 key 同内容：200 重放同一行。
		r = uhCall(t, engine, http.MethodPost, "/api/v1/comments", otherTok, nil,
			createPayload("post", postID, "secret-unified-root", "k-root-1", nil))
		uhExpectStatus(t, r, http.StatusOK, "幂等重放")
		if got := uhStr(t, uhData(t, r), "id"); got != rootID {
			t.Fatalf("重放应复用同一行: %s != %s", got, rootID)
		}

		// 同 key 改内容：409 + conflict_with。
		r = uhCall(t, engine, http.MethodPost, "/api/v1/comments", otherTok, nil,
			createPayload("post", postID, "changed", "k-root-1", nil))
		uhExpectStatus(t, r, http.StatusConflict, "同 key 改内容")
		if got := uhStr(t, uhData(t, r), "conflict_with"); got != rootID {
			t.Fatalf("conflict_with 不符: %s != %s", got, rootID)
		}

		// 缺 key / 超长正文 → 400。
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments", otherTok, nil,
			createPayload("post", postID, "no key", "", nil)), http.StatusBadRequest, "缺 client_msg_id")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments", otherTok, nil,
			createPayload("post", postID, strings.Repeat("字", 2001), "k-long", nil)), http.StatusBadRequest, "超长正文")

		// 回复：根下回复，作者回复标记由服务端派生。
		r = uhCall(t, engine, http.MethodPost, "/api/v1/comments", authorTok, nil,
			createPayload("post", postID, "author reply", "k-reply-1", &rootID))
		uhExpectStatus(t, r, http.StatusCreated, "创建回复")
		item = uhData(t, r)
		replyID = uhStr(t, item, "id")
		if uhStr(t, item, "root_id") != rootID || uhStr(t, item, "reply_to_id") != rootID ||
			!uhBool(t, item, "is_author_reply") || !uhBool(t, item, "can_delete") {
			t.Fatalf("回复字段不符: %v", item)
		}
		if ra, ok := item["reply_to_author"].(map[string]any); !ok || uhStr(t, ra, "user_id") != uOther {
			t.Fatalf("reply_to_author 不符: %v", item["reply_to_author"])
		}
	})

	subjectCounts := func(sid uuid.UUID) (int64, int64) {
		t.Helper()
		var s entity.WysCommentSubject
		if err := db.Select("comment_count", "root_count").Where("id = ?", sid).First(&s).Error; err != nil {
			t.Fatal(err)
		}
		return s.CommentCount, s.RootCount
	}
	commentRow := func(id string) entity.WysComment {
		t.Helper()
		var c entity.WysComment
		if err := db.Where("id = ?", id).First(&c).Error; err != nil {
			t.Fatal(err)
		}
		return c
	}
	newVisiblePost := func() uuid.UUID {
		t.Helper()
		id := uuid.New()
		if err := db.Exec(`INSERT INTO wys_posts (id, user_id) VALUES (?, ?)`, id, uAuthor).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}

	// ---- 输入边界：raw rune 上限/空白/幂等键长度必须在入库前 400，绝不落到 SQL 500 ----
	t.Run("input_validation_bounds", func(t *testing.T) {
		boundsPost := newVisiblePost()
		path := "/api/v1/comments"

		// 2000 个字符正文本身合法；多一个换行（PG btrim 不去换行）必须 400。
		body := strings.Repeat("字", maxCommentContentRunes)
		r := uhCall(t, engine, http.MethodPost, path, commenterTok, nil,
			createPayload("post", boundsPost, body, strings.Repeat("k", maxCommentClientMsgIDRunes), nil))
		uhExpectStatus(t, r, http.StatusCreated, "2000 rune 正文 + 64 字符 key")

		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, path, commenterTok, nil,
			createPayload("post", boundsPost, body+"\n", "k-over-run", nil)),
			http.StatusBadRequest, "2001 raw rune（尾随换行）")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, path, commenterTok, nil,
			createPayload("post", boundsPost, " \t\n\u3000 ", "k-blank", nil)),
			http.StatusBadRequest, "纯空白正文")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, path, commenterTok, nil,
			createPayload("post", boundsPost, "key too long", strings.Repeat("k", maxCommentClientMsgIDRunes+1), nil)),
			http.StatusBadRequest, "65 字符 client_msg_id")

		// 内部换行/制表符的短正文必须接受（不许误判为超长/空白）。
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, path, commenterTok, nil,
			createPayload("post", boundsPost, "a\tb\n换行", "k-inner-ws", nil)),
			http.StatusCreated, "内部空白正文")
	})

	// ---- 幂等重放必须早于可变父评论可见性：父隐藏/删除后同 key 重试仍返回首次结果 ----
	t.Run("reply_replay_after_parent_mutation", func(t *testing.T) {
		replayPost := newVisiblePost()
		path := "/api/v1/comments"

		r := uhCall(t, engine, http.MethodPost, path, otherTok, nil,
			createPayload("post", replayPost, "parent body", "k-parent", nil))
		uhExpectStatus(t, r, http.StatusCreated, "创建父根")
		parentID := uhStr(t, uhData(t, r), "id")

		r = uhCall(t, engine, http.MethodPost, path, commenterTok, nil,
			createPayload("post", replayPost, "child body", "k-child", &parentID))
		uhExpectStatus(t, r, http.StatusCreated, "创建回复")
		childID := uhStr(t, uhData(t, r), "id")

		subjectID := DeterministicCommentSubjectID(entity.CommentTargetPost, replayPost)

		// 管理员隐藏父根：子回复仍可见；父 reply_count 不变。
		r = uhCall(t, engine, http.MethodPatch, path+"/"+parentID+"/moderation", adminTok, nil,
			map[string]any{"action": "hide", "reason": "parent hidden"})
		uhExpectStatus(t, r, http.StatusOK, "隐藏父根")
		commentCount, rootCount := subjectCounts(subjectID)
		parentReplyCount := commentRow(parentID).ReplyCount
		if commentCount != 1 || rootCount != 1 || parentReplyCount != 1 {
			t.Fatalf("隐藏父根后计数不符: comment=%d root=%d reply=%d", commentCount, rootCount, parentReplyCount)
		}

		// 同 key 同内容重试：200 返回原子评论，正文不被改写/复活，计数零变化。
		r = uhCall(t, engine, http.MethodPost, path, commenterTok, nil,
			createPayload("post", replayPost, "child body", "k-child", &parentID))
		uhExpectStatus(t, r, http.StatusOK, "父隐藏后重放")
		item := uhData(t, r)
		if uhStr(t, item, "id") != childID || uhStr(t, item, "content") != "child body" {
			t.Fatalf("重放必须返回原回复: %v", item)
		}
		if c, rc := subjectCounts(subjectID); c != commentCount || rc != rootCount {
			t.Fatalf("重放改了计数: comment %d→%d root %d→%d", commentCount, c, rootCount, rc)
		}
		if got := commentRow(parentID).ReplyCount; got != parentReplyCount {
			t.Fatalf("重放改了父 reply_count: %d→%d", parentReplyCount, got)
		}

		// 管理员删除父根（hidden→deleted 零增量）；同 key 重试仍是 200 原回复。
		r = uhCall(t, engine, http.MethodDelete, path+"/"+parentID, adminTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "管理员删除父根")
		hiddenCount, hiddenRoots := subjectCounts(subjectID)
		r = uhCall(t, engine, http.MethodPost, path, commenterTok, nil,
			createPayload("post", replayPost, "child body", "k-child", &parentID))
		uhExpectStatus(t, r, http.StatusOK, "父删除后重放")
		if got := uhStr(t, uhData(t, r), "id"); got != childID {
			t.Fatalf("父删除后重放应返回原回复: %s != %s", got, childID)
		}
		if c, rc := subjectCounts(subjectID); c != hiddenCount || rc != hiddenRoots {
			t.Fatalf("父删除后重放改了计数: comment %d→%d root %d→%d", hiddenCount, c, hiddenRoots, rc)
		}

		// 同 key 改内容仍然 409（hash 用的是不可变 ID + 原内容）。
		r = uhCall(t, engine, http.MethodPost, path, commenterTok, nil,
			createPayload("post", replayPost, "child body v2", "k-child", &parentID))
		uhExpectStatus(t, r, http.StatusConflict, "父删除后同 key 改内容")
	})

	// ---- 并发同 key：恰好一个 201，其余 200，全部指向同一行 ----
	t.Run("concurrent_same_key", func(t *testing.T) {
		concurrentPost := newVisiblePost()
		payload := createPayload("post", concurrentPost, "race body", "k-race", nil)
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		const n = 8
		type result struct {
			status int
			id     string
		}
		out := make(chan result, n)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				req := httptest.NewRequest(http.MethodPost, "/api/v1/comments", bytes.NewReader(raw))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+commenterTok)
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, req)
				var body struct {
					Data struct {
						ID string `json:"id"`
					} `json:"data"`
				}
				_ = json.Unmarshal(rec.Body.Bytes(), &body)
				out <- result{status: rec.Code, id: body.Data.ID}
			}()
		}
		close(start)
		wg.Wait()
		close(out)

		var created, replayed int
		var id string
		for r := range out {
			switch r.status {
			case http.StatusCreated:
				created++
			case http.StatusOK:
				replayed++
			}
			if id == "" {
				id = r.id
			} else if r.id != id {
				t.Fatalf("并发同 key 返回了不同 id: %s != %s", r.id, id)
			}
		}
		if created != 1 || replayed != n-1 {
			t.Fatalf("并发同 key 应 1×201 + %d×200，得到 created=%d replayed=%d", n-1, created, replayed)
		}
		var rows int64
		if err := db.Model(&entity.WysComment{}).Where("id = ?", id).Count(&rows).Error; err != nil || rows != 1 {
			t.Fatalf("并发同 key 应只落 1 行: n=%d err=%v", rows, err)
		}
		sid := DeterministicCommentSubjectID(entity.CommentTargetPost, concurrentPost)
		if c, rc := subjectCounts(sid); c != 1 || rc != 1 {
			t.Fatalf("并发计数应只 +1: comment=%d root=%d", c, rc)
		}
	})

	t.Run("video_and_article_targets", func(t *testing.T) {
		uhAssertEmptyEnvelope(t, uhCall(t, engine, http.MethodGet, commentPath("video", videoID), "", nil, nil))
		r := uhCall(t, engine, http.MethodPost, "/api/v1/comments", commenterTok, nil,
			createPayload("video", videoID, "video hello", "k-video", nil))
		uhExpectStatus(t, r, http.StatusCreated, "视频评论")
		videoCommentID = uhStr(t, uhData(t, r), "id")
		r = uhCall(t, engine, http.MethodGet, commentPath("video", videoID), "", nil, nil)
		d := uhData(t, r)
		if len(uhList(t, d)) != 1 || uhNum(t, d, "total_visible") != 1 {
			t.Fatalf("视频评论列表不符: %v", d)
		}
		if uhStr(t, uhList(t, d)[0].(map[string]any), "target_type") != "video" {
			t.Fatalf("target_type 应为 video")
		}

		// 跨目标回复必须拒绝（回复对象属于另一个 subject）。
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments", commenterTok, nil,
			createPayload("post", postID, "cross", "k-cross", &videoCommentID)), http.StatusBadRequest, "跨目标回复")
		// 不存在 / 不可见的视频回复。
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments", commenterTok, nil,
			createPayload("video", videoReviewID, "review", "k-review", nil)), http.StatusNotFound, "审核中视频")

		uhAssertEmptyEnvelope(t, uhCall(t, engine, http.MethodGet, commentPath("article", articlePubID), "", nil, nil))
		r = uhCall(t, engine, http.MethodPost, "/api/v1/comments", commenterTok, nil,
			createPayload("article", articlePubID, "article hello", "k-article", nil))
		uhExpectStatus(t, r, http.StatusCreated, "文章评论")
		r = uhCall(t, engine, http.MethodGet, commentPath("article", articlePubID), "", nil, nil)
		if uhNum(t, uhData(t, r), "total_visible") != 1 {
			t.Fatalf("文章评论列表不符: %s", string(r.raw))
		}
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments", commenterTok, nil,
			createPayload("article", articleDraftID, "draft", "k-draft", nil)), http.StatusNotFound, "草稿文章")
	})

	t.Run("article_get_visibility", func(t *testing.T) {
		path := func(id uuid.UUID) string { return "/api/v1/articles/" + id.String() }
		r := uhCall(t, engine, http.MethodGet, path(articlePubID), "", nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "匿名读公开文章")
		if uhStr(t, uhData(t, r), "title") != "公开文章" {
			t.Fatalf("文章字段不符: %s", string(r.raw))
		}
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, path(articleDraftID), "", nil, nil),
			http.StatusNotFound, "匿名读草稿")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, path(articleDraftID), authorTok, nil, nil),
			http.StatusOK, "作者读草稿")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, path(articleDraftID), adminTok, nil, nil),
			http.StatusOK, "管理员读草稿")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, path(articleDraftID), otherTok, nil, nil),
			http.StatusNotFound, "他人读草稿")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, path(articleDeletedID), adminTok, nil, nil),
			http.StatusNotFound, "已删文章")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, "/api/v1/articles/not-a-uuid", "", nil, nil),
			http.StatusNotFound, "非法文章 id")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, path(articlePubID), "bad-token", nil, nil),
			http.StatusUnauthorized, "文章无效 token")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, path(articlePubID), "", map[string]string{"X-Session-ID": "s"}, nil),
			http.StatusUnauthorized, "文章半凭据")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, path(articlePubID), disabledTok, nil, nil),
			http.StatusForbidden, "文章停用账号")
	})

	t.Run("pagination_and_replies", func(t *testing.T) {
		r := uhCall(t, engine, http.MethodGet, commentPath("post", postID)+"&limit=2", "", nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "分页第一页")
		d := uhData(t, r)
		page1 := uhList(t, d)
		if len(page1) != 2 || uhNum(t, d, "total_roots") != 3 || uhNum(t, d, "total_visible") != 4 {
			t.Fatalf("第一页不符: %v", d)
		}
		cur := d["cursor"].(map[string]any)
		next, _ := cur["next"].(string)
		if next == "" || !uhBool(t, cur, "has_more") {
			t.Fatalf("第一页 cursor 不符: %v", cur)
		}
		// latest：最新两根（回复根、旧别名根），旧回填根在第二页。
		if uhStr(t, page1[0].(map[string]any), "id") != rootID {
			t.Fatalf("第一页首位应为最新根: %v", page1[0])
		}

		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID)+"&limit=2&cursor="+next, "", nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "分页第二页")
		d = uhData(t, r)
		page2 := uhList(t, d)
		if len(page2) != 1 || uhStr(t, page2[0].(map[string]any), "id") != legacyCommentID.String() {
			t.Fatalf("第二页不符: %v", d)
		}
		cur = d["cursor"].(map[string]any)
		if cur["next"] != nil || uhBool(t, cur, "has_more") {
			t.Fatalf("末页 cursor 应为 {next:null,has_more:false}: %v", cur)
		}

		r = uhCall(t, engine, http.MethodGet, "/api/v1/comments/"+rootID+"/replies", "", nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "回复列表")
		d = uhData(t, r)
		replies := uhList(t, d)
		if len(replies) != 1 || uhNum(t, d, "total_visible") != 1 || uhNum(t, d, "total_roots") != 0 {
			t.Fatalf("回复列表不符: %v", d)
		}
		reply := replies[0].(map[string]any)
		if uhStr(t, reply, "id") != replyID || uhStr(t, reply, "root_id") != rootID {
			t.Fatalf("回复字段不符: %v", reply)
		}
		ra := reply["reply_to_author"].(map[string]any)
		if uhStr(t, ra, "user_id") != uOther || uhBool(t, ra, "is_author") {
			t.Fatalf("reply_to_author 不符: %v", ra)
		}

		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, "/api/v1/comments/"+uuid.NewString()+"/replies", "", nil, nil),
			http.StatusNotFound, "不存在根的回复")
		uhExpectStatus(t, uhCall(t, engine, http.MethodGet, "/api/v1/comments/"+replyID+"/replies", "", nil, nil),
			http.StatusBadRequest, "对回复再取回复")
	})

	t.Run("like", func(t *testing.T) {
		r := uhCall(t, engine, http.MethodPost, "/api/v1/comments/"+rootID+"/like", authorTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "点赞")
		d := uhData(t, r)
		if uhNum(t, d, "like_count") != 1 || !uhBool(t, d, "is_liked") {
			t.Fatalf("点赞返回不符: %v", d)
		}
		// 重复点赞幂等。
		r = uhCall(t, engine, http.MethodPost, "/api/v1/comments/"+rootID+"/like", authorTok, nil, nil)
		if uhNum(t, uhData(t, r), "like_count") != 1 {
			t.Fatalf("重复点赞应幂等: %s", string(r.raw))
		}
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID)+"&limit=50", authorTok, nil, nil)
		item := uhFind(t, uhList(t, uhData(t, r)), rootID)
		if uhNum(t, item, "like_count") != 1 || !uhBool(t, item, "is_liked") {
			t.Fatalf("作者视角点赞态不符: %v", item)
		}
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID)+"&limit=50", "", nil, nil)
		item = uhFind(t, uhList(t, uhData(t, r)), rootID)
		if uhNum(t, item, "like_count") != 1 || uhBool(t, item, "is_liked") {
			t.Fatalf("匿名视角点赞态不符: %v", item)
		}
		r = uhCall(t, engine, http.MethodDelete, "/api/v1/comments/"+rootID+"/like", authorTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "取消点赞")
		if uhNum(t, uhData(t, r), "like_count") != 0 {
			t.Fatalf("取消点赞后计数不符: %s", string(r.raw))
		}
	})

	t.Run("pin", func(t *testing.T) {
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments/"+rootID+"/pin", commenterTok, nil, nil),
			http.StatusForbidden, "非目标作者置顶")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments/"+replyID+"/pin", authorTok, nil, nil),
			http.StatusBadRequest, "置顶回复")
		r := uhCall(t, engine, http.MethodPost, "/api/v1/comments/"+rootID+"/pin", authorTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "目标作者置顶")
		if !uhBool(t, uhData(t, r), "is_pinned") {
			t.Fatalf("置顶返回不符: %s", string(r.raw))
		}
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID)+"&limit=50", "", nil, nil)
		d := uhData(t, r)
		pinned, ok := d["pinned"].(map[string]any)
		if !ok || uhStr(t, pinned, "id") != rootID {
			t.Fatalf("列表 pinned 不符: %v", d["pinned"])
		}
		for _, it := range uhList(t, d) {
			if uhStr(t, it.(map[string]any), "id") == rootID {
				t.Fatalf("置顶根不应重复出现在 list")
			}
		}
		if uhNum(t, d, "total_roots") != 3 {
			t.Fatalf("total_roots 应包含置顶根: %v", d)
		}
		r = uhCall(t, engine, http.MethodDelete, "/api/v1/comments/"+rootID+"/pin", authorTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "取消置顶")
		if uhBool(t, uhData(t, r), "is_pinned") {
			t.Fatalf("取消置顶返回不符: %s", string(r.raw))
		}
		// 重新置顶，供审核隐藏时验证 pin 清理。
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments/"+rootID+"/pin", adminTok, nil, nil),
			http.StatusOK, "管理员置顶")
	})

	t.Run("moderation", func(t *testing.T) {
		uhExpectStatus(t, uhCall(t, engine, http.MethodPatch, "/api/v1/comments/"+rootID+"/moderation", authorTok, nil,
			map[string]any{"action": "hide"}), http.StatusForbidden, "非管理员隐藏")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPatch, "/api/v1/comments/"+uuid.NewString()+"/moderation", adminTok, nil,
			map[string]any{"action": "hide"}), http.StatusNotFound, "隐藏不存在评论")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPatch, "/api/v1/comments/"+rootID+"/moderation", adminTok, nil,
			map[string]any{"action": "bogus"}), http.StatusBadRequest, "非法审核动作")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPatch, "/api/v1/comments/"+rootID+"/moderation", adminTok, nil,
			map[string]any{"action": "hide", "reason": strings.Repeat("r", maxCommentReasonRunes+1)}),
			http.StatusBadRequest, "超长 reason")

		r := uhCall(t, engine, http.MethodPatch, "/api/v1/comments/"+rootID+"/moderation", adminTok, nil,
			map[string]any{"action": "hide", "reason": "it-invalid"})
		uhExpectStatus(t, r, http.StatusOK, "管理员隐藏")
		if uhStr(t, uhData(t, r), "status") != "hidden" {
			t.Fatalf("隐藏返回不符: %s", string(r.raw))
		}

		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID)+"&limit=50", "", nil, nil)
		d := uhData(t, r)
		if d["pinned"] != nil {
			t.Fatalf("隐藏后置顶应被清除: %v", d["pinned"])
		}
		item := uhFind(t, uhList(t, d), rootID)
		uhAssertNoLeak(t, r, "secret-unified-root")
		if uhStr(t, item, "content") != "" || uhStr(t, item, "content_state") != "hidden" {
			t.Fatalf("隐藏正文必须为空: %v", item)
		}
		if author := item["author"].(map[string]any); uhStr(t, author, "user_id") != uOther {
			t.Fatalf("隐藏应保留作者展示信息: %v", author)
		}
		if uhBool(t, item, "can_pin") || uhBool(t, item, "can_like") || uhBool(t, item, "can_reply") {
			t.Fatalf("隐藏评论能力位不符: %v", item)
		}
		if uhNum(t, d, "total_visible") != 3 || uhNum(t, d, "total_roots") != 3 {
			t.Fatalf("隐藏后总计不符: %v", d)
		}

		// 隐藏根仍作为可见后代的容器；回复可见。
		r = uhCall(t, engine, http.MethodGet, "/api/v1/comments/"+rootID+"/replies", "", nil, nil)
		if replies := uhList(t, uhData(t, r)); len(replies) != 1 {
			t.Fatalf("隐藏根下的可见回复不应受影响: %v", r.raw)
		}
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments", commenterTok, nil,
			createPayload("post", postID, "reply hidden", "k-hidden", &rootID)), http.StatusBadRequest, "回复隐藏评论")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments/"+rootID+"/like", commenterTok, nil, nil),
			http.StatusBadRequest, "点赞隐藏评论")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments/"+rootID+"/pin", authorTok, nil, nil),
			http.StatusBadRequest, "置顶隐藏评论")

		uhExpectStatus(t, uhCall(t, engine, http.MethodPatch, "/api/v1/comments/"+rootID+"/moderation", adminTok, nil,
			map[string]any{"action": "unhide"}), http.StatusOK, "管理员取消隐藏")
		// 已可见时 unhide 是幂等 no-op（不复活墓碑、不改计数），仍返回 visible。
		r = uhCall(t, engine, http.MethodPatch, "/api/v1/comments/"+rootID+"/moderation", adminTok, nil,
			map[string]any{"action": "unhide"})
		uhExpectStatus(t, r, http.StatusOK, "重复取消隐藏")
		if uhStr(t, uhData(t, r), "status") != "visible" {
			t.Fatalf("重复取消隐藏应保持 visible: %s", string(r.raw))
		}
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID)+"&limit=50", "", nil, nil)
		item = uhFind(t, uhList(t, uhData(t, r)), rootID)
		if uhStr(t, item, "content") != "secret-unified-root" || uhStr(t, item, "content_state") != "visible" {
			t.Fatalf("取消隐藏后正文应恢复: %v", item)
		}

		var actions []string
		if err := db.Raw(`SELECT action FROM wys_comment_moderation_log WHERE comment_id = ? ORDER BY id`,
			rootID).Scan(&actions).Error; err != nil {
			t.Fatal(err)
		}
		if len(actions) < 2 || actions[len(actions)-2] != entity.CommentActionHide || actions[len(actions)-1] != entity.CommentActionUnhide {
			t.Fatalf("审核审计不符: %v", actions)
		}
	})

	t.Run("tombstone_and_replay", func(t *testing.T) {
		uhExpectStatus(t, uhCall(t, engine, http.MethodDelete, "/api/v1/comments/"+rootID, commenterTok, nil, nil),
			http.StatusForbidden, "非作者删除")
		r := uhCall(t, engine, http.MethodDelete, "/api/v1/comments/"+rootID, otherTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "作者删除")
		if uhStr(t, uhData(t, r), "status") != "deleted" {
			t.Fatalf("删除返回不符: %s", string(r.raw))
		}
		// 终态幂等重放。
		r = uhCall(t, engine, http.MethodDelete, "/api/v1/comments/"+rootID, otherTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "重复删除")
		if uhStr(t, uhData(t, r), "status") != "deleted" {
			t.Fatalf("重复删除返回不符: %s", string(r.raw))
		}

		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID)+"&limit=50", "", nil, nil)
		d := uhData(t, r)
		uhAssertNoLeak(t, r, "secret-unified-root", "nick-u-other")
		item := uhFind(t, uhList(t, d), rootID)
		author := item["author"].(map[string]any)
		if uhStr(t, item, "content") != "" || uhStr(t, item, "content_state") != "deleted" ||
			uhStr(t, author, "user_id") != "" || uhStr(t, author, "nickname") != "" || uhStr(t, author, "avatar") != "" {
			t.Fatalf("墓碑脱敏不符: %v", item)
		}
		if item["legacy_reply_to_nickname"] != nil || item["reply_to_author"] != nil {
			t.Fatalf("墓碑嵌套/别名身份必须清空: %v", item)
		}
		if uhNum(t, d, "total_visible") != 3 || uhNum(t, d, "total_roots") != 3 {
			t.Fatalf("删除后总计不符（可见后代仍撑住根容器）: %v", d)
		}
		if d["pinned"] != nil {
			t.Fatalf("删除后不得残留置顶: %v", d["pinned"])
		}

		// 回复列表：reply_to_author 指向墓碑 → 清空。
		r = uhCall(t, engine, http.MethodGet, "/api/v1/comments/"+rootID+"/replies", "", nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "墓碑根的回复列表")
		reply := uhList(t, uhData(t, r))[0].(map[string]any)
		if reply["reply_to_author"] != nil {
			t.Fatalf("指向墓碑的 reply_to_author 必须清空: %v", reply["reply_to_author"])
		}

		// 创建幂等重放必须返回脱敏墓碑（不得回吐 DB 原文）。
		r = uhCall(t, engine, http.MethodPost, "/api/v1/comments", otherTok, nil,
			createPayload("post", postID, "secret-unified-root", "k-root-1", nil))
		uhExpectStatus(t, r, http.StatusOK, "墓碑重放创建")
		uhAssertNoLeak(t, r, "secret-unified-root", "nick-u-other")
		item = uhData(t, r)
		if uhStr(t, item, "id") != rootID || uhStr(t, item, "content") != "" || uhStr(t, item, "content_state") != "deleted" {
			t.Fatalf("墓碑重放返回不符: %v", item)
		}

		uhExpectStatus(t, uhCall(t, engine, http.MethodPost, "/api/v1/comments/"+rootID+"/like", authorTok, nil, nil),
			http.StatusBadRequest, "点赞墓碑")
		uhExpectStatus(t, uhCall(t, engine, http.MethodPatch, "/api/v1/comments/"+rootID+"/moderation", adminTok, nil,
			map[string]any{"action": "unhide"}), http.StatusBadRequest, "墓碑不可复活")

		var actions []string
		if err := db.Raw(`SELECT action FROM wys_comment_moderation_log WHERE comment_id = ?`, rootID).Scan(&actions).Error; err != nil {
			t.Fatal(err)
		}
		found := false
		for _, a := range actions {
			found = found || a == entity.CommentActionDelete
		}
		if !found {
			t.Fatalf("作者删除应写 delete 审计: %v", actions)
		}
	})

	t.Run("admin_mod_delete_container_transition", func(t *testing.T) {
		// 管理员删除他人的回复 → 根容器（已墓碑、无可见后代）从列表消失。
		r := uhCall(t, engine, http.MethodDelete, "/api/v1/comments/"+replyID, adminTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "管理员删除回复")
		var actions []string
		if err := db.Raw(`SELECT action FROM wys_comment_moderation_log WHERE comment_id = ?`, replyID).Scan(&actions).Error; err != nil {
			t.Fatal(err)
		}
		if len(actions) != 1 || actions[0] != entity.CommentActionModDelete {
			t.Fatalf("管理员删除应写 mod_delete 审计: %v", actions)
		}
		r = uhCall(t, engine, http.MethodGet, commentPath("post", postID)+"&limit=50", "", nil, nil)
		d := uhData(t, r)
		if uhNum(t, d, "total_visible") != 2 || uhNum(t, d, "total_roots") != 2 {
			t.Fatalf("删除最后可见后代后根容器应消失: %v", d)
		}
		for _, it := range uhList(t, d) {
			if uhStr(t, it.(map[string]any), "id") == rootID {
				t.Fatalf("空墓碑根不应出现在列表")
			}
		}
		r = uhCall(t, engine, http.MethodGet, "/api/v1/comments/"+rootID+"/replies", "", nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "墓碑根回复列表")
		if uhNum(t, uhData(t, r), "total_visible") != 0 {
			t.Fatalf("回复全部删除后 total_visible 应为 0: %s", string(r.raw))
		}
	})

	// ---- legacy 别名读与 canonical 同源（最终态）----
	t.Run("legacy_alias_final_parity", func(t *testing.T) {
		r := uhCall(t, engine, http.MethodGet,
			"/api/v1/community/posts/"+postID.String()+"/comments?page=1&size=50", otherTok, nil, nil)
		uhExpectStatus(t, r, http.StatusOK, "旧 GET 最终态")
		d := uhData(t, r)
		list := uhList(t, d)
		if len(list) != 2 || uhNum(t, d["pagination"].(map[string]any), "total") != 2 {
			t.Fatalf("旧 GET 最终态条数不符: %v", d)
		}
		if uhStr(t, list[0].(map[string]any), "id") != legacyCommentID.String() ||
			uhStr(t, list[0].(map[string]any), "content") != "legacy hello" {
			t.Fatalf("旧 GET 首条不符: %v", list[0])
		}
	})

	t.Run("article_lab_seed_gating", func(t *testing.T) {
		t.Setenv(article.LabSeedGateEnv, "")
		rep, err := article.EnsureSeed(ctx, db)
		if err != nil || !rep.Skipped {
			t.Fatalf("门关时种子应跳过: %+v err=%v", rep, err)
		}
		t.Setenv(article.LabSeedGateEnv, "1")
		t.Setenv(article.LabSeedAuthorEnv, "")
		if _, err := article.EnsureSeed(ctx, db); err == nil {
			t.Fatal("缺失作者 env 应报错")
		}
		t.Setenv(article.LabSeedAuthorEnv, uDisabled)
		if _, err := article.EnsureSeed(ctx, db); err == nil {
			t.Fatal("停用账号不得作为种子作者")
		}
		t.Setenv(article.LabSeedAuthorEnv, uAuthor)
		rep, err = article.EnsureSeed(ctx, db)
		if err != nil || rep.Inserted != 3 {
			t.Fatalf("有效账号应写入 3 条种子: %+v err=%v", rep, err)
		}
		rep, err = article.EnsureSeed(ctx, db)
		if err != nil || rep.Inserted != 0 || rep.Existing != 3 {
			t.Fatalf("种子重跑应幂等: %+v err=%v", rep, err)
		}
	})
}

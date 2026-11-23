// router_lab_optional_auth_test.go 联调读路由必须「可选鉴权」而非「无鉴权」。
//
// 真实 LocalSessionAuth + RequireActiveAccount 驱动 NewRouter：匿名读仍放行，
// 但合法身份必须传到 service（关注 tab / is_mine / is_liked），半套凭据、坏 token、
// 停用账号必须 401/403 且 handler 永不执行——不能静默降级成匿名。
package community

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"app/internal/delivery/http/middleware"
	"common/config"
	jwtmanager "common/jwt"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"model/entity"
)

type labAccountChecker struct{ deny map[string]bool }

func (c labAccountChecker) AllowsRequest(_ context.Context, userID string) error {
	if c.deny[userID] {
		return errors.New("account disabled")
	}
	return nil
}

// viewerRecordingRepo 记录 ListPosts 收到的 viewer/tab，并返回一条「本人」帖子，
// 让 is_mine/is_liked 直接反映身份是否穿透到 service。
type viewerRecordingRepo struct {
	anonReadStubRepo
	seenViewer string
	seenTab    string
	called     bool
	searched   bool
}

func (r *viewerRecordingRepo) ListPosts(_ context.Context, viewerID, tab string, _, _ int) ([]entity.WysPost, int64, error) {
	r.called = true
	r.seenViewer = viewerID
	r.seenTab = tab
	author := viewerID
	if author == "" {
		// 真实帖子作者列非空；匿名时用固定作者，避免 ""=="" 把 is_mine 误判为 true。
		author = "author-lab"
	}
	return []entity.WysPost{{
		ID: uuid.New(), UserID: author, Content: "lab post", ImageURLs: []byte("[]"),
	}}, 1, nil
}

func (r *viewerRecordingRepo) LikedPostIDs(_ context.Context, viewerID string, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	if viewerID != "" {
		for _, id := range ids {
			out[id] = true
		}
	}
	return out, nil
}

func (r *viewerRecordingRepo) SearchUsers(_ context.Context, q string, _, _ int) ([]entity.AuthorProfile, int64, error) {
	r.searched = true
	return []entity.AuthorProfile{}, 0, nil
}

func labOptionalEngine(t *testing.T, repo *viewerRecordingRepo, deny map[string]bool, allowAnonRead bool) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	jwtMgr := jwtmanager.NewManager(config.JWTConfig{Secret: "lab-optional-auth-secret", ExpireHours: 1})
	auth := middleware.LocalSessionAuth(jwtMgr, nil)
	gate := middleware.RequireActiveAccount(labAccountChecker{deny: deny})
	engine := gin.New()
	NewRouter(NewService(repo, nil, nil), auth, gate, allowAnonRead).Register(engine)
	return engine
}

func labToken(t *testing.T, userID string) string {
	t.Helper()
	mgr := jwtmanager.NewManager(config.JWTConfig{Secret: "lab-optional-auth-secret", ExpireHours: 1})
	token, err := mgr.GenerateUUID(userID, userID+"@example.com", "ok")
	if err != nil {
		t.Fatalf("GenerateUUID: %v", err)
	}
	return token
}

func labGET(engine *gin.Engine, path, token, session, device string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if session != "" {
		req.Header.Set("X-Session-ID", session)
	}
	if device != "" {
		req.Header.Set("X-Device-ID", device)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

type labPostItem struct {
	UserID  string `json:"user_id"`
	IsMine  bool   `json:"is_mine"`
	IsLiked bool   `json:"is_liked"`
}

func decodeLabPosts(t *testing.T, w *httptest.ResponseRecorder) []labPostItem {
	t.Helper()
	var body struct {
		Data struct {
			List []labPostItem `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("解析响应失败: %v body=%s", err, w.Body.String())
	}
	return body.Data.List
}

// TestCommunityLabReadsKeepValidIdentity 合法 token 在联调读路由必须保留身份：
// 关注 tab 透传 + is_mine/is_liked 为 true。
func TestCommunityLabReadsKeepValidIdentity(t *testing.T) {
	repo := &viewerRecordingRepo{}
	engine := labOptionalEngine(t, repo, nil, true)
	w := labGET(engine, "/api/v1/community/posts?tab=following", labToken(t, "user-lab"), "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("合法身份 GET 应 200，得到 %d body=%s", w.Code, w.Body.String())
	}
	if repo.seenViewer != "user-lab" {
		t.Fatalf("viewer 应传到 repo，得到 %q", repo.seenViewer)
	}
	if repo.seenTab != PostTabFollowing {
		t.Fatalf("关注 tab 应透传，得到 %q", repo.seenTab)
	}
	list := decodeLabPosts(t, w)
	if len(list) != 1 || !list[0].IsMine || !list[0].IsLiked {
		t.Fatalf("个性化标记应基于真实身份：%+v", list)
	}
}

// TestCommunityLabReadsAnonStillAllowed 匿名读仍放行，且身份为空。
func TestCommunityLabReadsAnonStillAllowed(t *testing.T) {
	repo := &viewerRecordingRepo{}
	engine := labOptionalEngine(t, repo, nil, true)
	w := labGET(engine, "/api/v1/community/posts", "", "", "")
	if w.Code != http.StatusOK {
		t.Fatalf("匿名 GET 应 200，得到 %d", w.Code)
	}
	if repo.seenViewer != "" {
		t.Fatalf("匿名请求 viewer 应为空，得到 %q", repo.seenViewer)
	}
	list := decodeLabPosts(t, w)
	if len(list) != 1 || list[0].IsMine || list[0].IsLiked {
		t.Fatalf("匿名不得出现个性化标记：%+v", list)
	}
}

// TestCommunityLabReadsRejectBadCredentials 带凭据就必须过严格链：
// 半套凭据/坏 token → 401，handler 不执行。
func TestCommunityLabReadsRejectBadCredentials(t *testing.T) {
	cases := []struct {
		name, token, session, device string
	}{
		{"session only", "", "sess-1", ""},
		{"device only", "", "", "dev-1"},
		{"bad token", "not-a-jwt", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &viewerRecordingRepo{}
			engine := labOptionalEngine(t, repo, nil, true)
			w := labGET(engine, "/api/v1/community/posts", tc.token, tc.session, tc.device)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("期望 401，得到 %d body=%s", w.Code, w.Body.String())
			}
			if repo.called {
				t.Fatal("401 时 service 不应执行")
			}
		})
	}
}

// TestCommunityLabReadsDeniedAccountNeverReachesHandler 有效 token + 停用账号 → 403，
// feed/search handler 绝不执行（这是可选链嵌套顺序的回归点）。
func TestCommunityLabReadsDeniedAccountNeverReachesHandler(t *testing.T) {
	cases := []struct {
		name, path string
		reached    func(*viewerRecordingRepo) bool
	}{
		{"feed", "/api/v1/community/posts", func(r *viewerRecordingRepo) bool { return r.called }},
		{"following feed", "/api/v1/community/posts?tab=following", func(r *viewerRecordingRepo) bool { return r.called }},
		{"user search", "/api/v1/community/search?q=hi&type=user", func(r *viewerRecordingRepo) bool { return r.searched }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &viewerRecordingRepo{}
			engine := labOptionalEngine(t, repo, map[string]bool{"user-lab": true}, true)
			w := labGET(engine, tc.path, labToken(t, "user-lab"), "", "")
			if w.Code != http.StatusForbidden {
				t.Fatalf("停用账号应 403，得到 %d body=%s", w.Code, w.Body.String())
			}
			if tc.reached(repo) {
				t.Fatal("gate 拒绝后 handler 执行了——可选链嵌套顺序被破坏")
			}
		})
	}
}

// TestCommunityStrictReadsAcceptValidIdentity 严格环境合法 token 仍应通过。
func TestCommunityStrictReadsAcceptValidIdentity(t *testing.T) {
	repo := &viewerRecordingRepo{}
	engine := labOptionalEngine(t, repo, nil, false)
	w := labGET(engine, "/api/v1/community/posts", labToken(t, "user-lab"), "", "")
	if w.Code != http.StatusOK || repo.seenViewer != "user-lab" {
		t.Fatalf("严格环境合法身份应 200 且 viewer 透传：code=%d viewer=%q", w.Code, repo.seenViewer)
	}
}

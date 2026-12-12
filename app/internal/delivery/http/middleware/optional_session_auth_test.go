// optional_session_auth_test.go 可选鉴权链的真实链路回归：
// 用真实 LocalSessionAuth（JWT 解析）+ 真实 RequireActiveAccount 组合，
// 重点证明带凭据请求被 gate 拒绝时受保护 handler 永不执行（Gin c.Next 嵌套陷阱）。
package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"common/config"
	jwtmanager "common/jwt"
	"github.com/gin-gonic/gin"
)

type fakeAccountChecker struct{ deny map[string]bool }

func (f fakeAccountChecker) AllowsRequest(_ context.Context, userID string) error {
	if f.deny[userID] {
		return errors.New("account disabled")
	}
	return nil
}

// newOptionalTestEngine 装配真实链：LocalSessionAuth(真实 JWT 管理器, nil sessionUC)
// → RequireActiveAccount(fakeAccountChecker) → 可选链 → 标记 handler。
func newOptionalTestEngine(t *testing.T, deny map[string]bool) (*gin.Engine, *bool, *string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	jwtMgr := jwtmanager.NewManager(config.JWTConfig{Secret: "optional-auth-test-secret", ExpireHours: 1})
	strictAuth := LocalSessionAuth(jwtMgr, nil)
	strictGate := RequireActiveAccount(fakeAccountChecker{deny: deny})

	handlerRan := false
	viewerSeen := ""
	engine := gin.New()
	protected := engine.Group("/api/v1/comments", OptionalSessionAuthChain(strictAuth, strictGate)...)
	protected.GET("", func(c *gin.Context) {
		handlerRan = true
		if user, ok := GetSupabaseUser(c); ok {
			viewerSeen = user.ID
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	return engine, &handlerRan, &viewerSeen
}

func doRequest(t *testing.T, engine *gin.Engine, token, session, device string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/comments", nil)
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

func validToken(t *testing.T) string {
	t.Helper()
	mgr := jwtmanager.NewManager(config.JWTConfig{Secret: "optional-auth-test-secret", ExpireHours: 1})
	token, err := mgr.GenerateUUID("user-optional-ok", "ok@example.com", "ok")
	if err != nil {
		t.Fatalf("GenerateUUID: %v", err)
	}
	return token
}

func TestOptionalAuth_AnonymousSkipsAll(t *testing.T) {
	engine, ran, _ := newOptionalTestEngine(t, nil)
	w := doRequest(t, engine, "", "", "")
	if w.Code != http.StatusOK || !*ran {
		t.Fatalf("匿名请求应 200 且 handler 执行：code=%d ran=%v", w.Code, *ran)
	}
}

func TestOptionalAuth_SessionHeaderOnlyStill401(t *testing.T) {
	engine, ran, _ := newOptionalTestEngine(t, nil)
	w := doRequest(t, engine, "", "sess-1", "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("只有 X-Session-ID 无 Authorization 应 401（走 strict 链），得到 %d body=%s", w.Code, w.Body.String())
	}
	if *ran {
		t.Fatal("401 时 handler 不应执行")
	}
}

func TestOptionalAuth_DeviceHeaderOnlyStill401(t *testing.T) {
	engine, ran, _ := newOptionalTestEngine(t, nil)
	w := doRequest(t, engine, "", "", "dev-1")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("只有 X-Device-ID 无 Authorization 应 401，得到 %d", w.Code)
	}
	if *ran {
		t.Fatal("401 时 handler 不应执行")
	}
}

func TestOptionalAuth_BadTokenStill401(t *testing.T) {
	engine, ran, _ := newOptionalTestEngine(t, nil)
	w := doRequest(t, engine, "not-a-jwt", "", "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("坏 token 应 401，得到 %d", w.Code)
	}
	if *ran {
		t.Fatal("401 时 handler 不应执行")
	}
}

func TestOptionalAuth_GateDenyPreventsHandler(t *testing.T) {
	// 核心证明：有效 token + 账号停用 → gate 403，受保护 handler 绝不执行。
	engine, ran, _ := newOptionalTestEngine(t, map[string]bool{"user-optional-ok": true})
	w := doRequest(t, engine, validToken(t), "", "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("停用账号应 403，得到 %d body=%s", w.Code, w.Body.String())
	}
	if *ran {
		t.Fatal("gate 拒绝后受保护 handler 执行了——可选链嵌套顺序被破坏")
	}
}

func TestOptionalAuth_ValidIdentityPassesGate(t *testing.T) {
	engine, ran, viewer := newOptionalTestEngine(t, nil)
	w := doRequest(t, engine, validToken(t), "", "")
	if w.Code != http.StatusOK || !*ran {
		t.Fatalf("有效身份应 200 且 handler 执行：code=%d ran=%v body=%s", w.Code, *ran, w.Body.String())
	}
	if *viewer != "user-optional-ok" {
		t.Fatalf("handler 应看到会话身份，得到 %q", *viewer)
	}
}

func TestOptionalAuth_NilGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	jwtMgr := jwtmanager.NewManager(config.JWTConfig{Secret: "optional-auth-test-secret", ExpireHours: 1})
	handlerRan := false
	engine := gin.New()
	protected := engine.Group("/x", OptionalSessionAuthChain(LocalSessionAuth(jwtMgr, nil), nil)...)
	protected.GET("", func(c *gin.Context) { handlerRan = true; c.Status(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !handlerRan {
		t.Fatalf("gate 为 nil 时匿名应 200：code=%d ran=%v", w.Code, handlerRan)
	}
}

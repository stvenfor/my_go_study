package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"app/internal/delivery/http/controller"
	"app/internal/delivery/http/middleware"
	"common/config"
	jwtmanager "common/jwt"
	"core/rongcloud"
	"model/repository"

	"app/internal/auth"
	"app/internal/im"
	"github.com/gin-gonic/gin"
)

// The test only reads sessions. Promoted write methods must never be called.
type imTestSessionReader struct {
	repository.SessionRepository
	sessions map[string]*repository.DeviceSession
}

func (s imTestSessionReader) Get(_ context.Context, userID string) (*repository.DeviceSession, error) {
	return s.sessions[userID], nil
}

func TestImSessionAuthenticationAndUpstreamErrors(t *testing.T) {
	const (
		ownID  = "ce518586-175f-4bc6-9a03-2bfe229d340b"
		peerID = "35134629-16f5-42c9-a653-43d1a5f7231d"
	)
	jwt := jwtmanager.NewManager(config.JWTConfig{Secret: "test-only", ExpireHours: 1})
	token, err := jwt.GenerateUUID(ownID, "alice@example.test", "Alice")
	if err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewDeviceSessionUsecase(imTestSessionReader{sessions: map[string]*repository.DeviceSession{
		ownID:  {SessionID: "own-session", DeviceID: "own-device"},
		peerID: {SessionID: "peer-session", DeviceID: "peer-device"},
	}}, config.AuthConfig{}, "dev")
	auth := middleware.LocalSessionAuth(jwt, sessions)

	for _, tc := range []struct {
		name, bearer, session, device, key, upstreamBody string
		upstreamStatus, wantHTTP, wantCode, wantCalls    int
	}{
		{name: "anonymous", key: "fake-app-key", wantHTTP: 401, wantCode: 10023},
		{name: "missing session", bearer: token, key: "fake-app-key", wantHTTP: 401, wantCode: 10022},
		{name: "peer session cannot be used", bearer: token, session: "peer-session", device: "peer-device", key: "fake-app-key", wantHTTP: 401, wantCode: 10021},
		{name: "missing configuration", bearer: token, session: "own-session", device: "own-device", wantHTTP: 503, wantCode: 50000},
		{name: "upstream HTTP error", bearer: token, session: "own-session", device: "own-device", key: "fake-app-key", upstreamStatus: 502, upstreamBody: "sensitive-upstream-marker", wantHTTP: 502, wantCode: 50000, wantCalls: 1},
		{name: "upstream application error", bearer: token, session: "own-session", device: "own-device", key: "fake-app-key", upstreamStatus: 200, upstreamBody: `{"code":1002,"token":"sensitive-upstream-marker"}`, wantHTTP: 502, wantCode: 50000, wantCalls: 1},
		{name: "upstream mismatched user", bearer: token, session: "own-session", device: "own-device", key: "fake-app-key", upstreamStatus: 200, upstreamBody: `{"code":200,"userId":"` + peerID + `","token":"sensitive-upstream-marker"}`, wantHTTP: 502, wantCode: 50000, wantCalls: 1},
		{name: "body and query cannot change user", bearer: token, session: "own-session", device: "own-device", key: "fake-app-key", upstreamStatus: 200, upstreamBody: `{"code":200,"userId":"` + ownID + `","token":"fake-im-token"}`, wantHTTP: 200, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.FormValue("userId") != ownID {
					t.Error("upstream user differs from authenticated user")
				}
				w.WriteHeader(tc.upstreamStatus)
				_, _ = w.Write([]byte(tc.upstreamBody))
			}))
			defer upstream.Close()
			client := rongcloud.NewClient(rongcloud.Config{
				AppKey: tc.key, AppSecret: "fake-secret", APIBaseURL: upstream.URL, HTTPClient: upstream.Client(),
			})
			r := gin.New()
			registerImRoutes(r.Group("/api/v1"), auth, controller.NewImController(im.NewImSessionUsecase(client, nil), nil, nil, nil), nil)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/im/session?userId="+peerID,
				strings.NewReader(`{"user_id":"`+peerID+`","userId":"`+peerID+`"}`))
			req.Header.Set("Content-Type", "application/json")
			if tc.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			req.Header.Set("X-Session-ID", tc.session)
			req.Header.Set("X-Device-ID", tc.device)
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)

			var envelope struct {
				Code int
				Data im.ImSessionOutput
			}
			if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
				t.Fatal("response is not a project envelope")
			}
			if res.Code != tc.wantHTTP || envelope.Code != tc.wantCode || int(calls.Load()) != tc.wantCalls {
				t.Fatalf("HTTP=%d code=%d upstream calls=%d", res.Code, envelope.Code, calls.Load())
			}
			if strings.Contains(res.Body.String(), "sensitive-upstream-marker") {
				t.Fatal("upstream payload leaked")
			}
			if tc.wantHTTP == 200 &&
				(envelope.Data.UserID != ownID || envelope.Data.Token != "fake-im-token" || res.Header().Get("Cache-Control") != "no-store") {
				t.Fatal("unexpected IM session response")
			}
		})
	}
}

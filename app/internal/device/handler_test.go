package device

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"app/internal/delivery/http/authctx"
	"app/internal/delivery/http/dto/response"
	pkgauth "common/auth"
	"github.com/gin-gonic/gin"
)

// errBoom 模拟仓储故障（handler 应回 500 且不回内部细节）。
var errBoom = errors.New("boom")

// withIdentity 冒充 LocalSessionAuth / SupabaseSessionAuth 写入的会话身份。
func withIdentity(userID string) gin.HandlerFunc {
	return func(c *gin.Context) {
		authctx.SetIdentity(c, pkgauth.SupabaseUser{ID: userID}, "token-"+userID)
		c.Next()
	}
}

// newTestEngine 用真实 Router 装配，顺带验证四条路由的最终路径。
func newTestEngine(t *testing.T, svc *Service, auth gin.HandlerFunc) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewRouter(svc, auth, nil).Register(r)
	return r
}

func doJSON(t *testing.T, r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var buf *bytes.Buffer
	if body == "" {
		buf = bytes.NewBuffer(nil)
	} else {
		buf = bytes.NewBufferString(body)
	}
	req := httptest.NewRequest(method, path, buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

type apiResp struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func decode(t *testing.T, w *httptest.ResponseRecorder) apiResp {
	t.Helper()
	var out apiResp
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %s", w.Body.String())
	}
	return out
}

// 未登录：没经过 SessionAuth，四条路由都必须 401 且不带业务数据。
func TestHandler_Unauthorized(t *testing.T) {
	svc := newTestService(newMemRepo())
	gin.SetMode(gin.TestMode)
	// 不经 SessionAuth（无身份），验证 handler 自身的 401 兜底。
	r := gin.New()
	h := newHandler(svc)
	r.POST("/api/v1/devices", h.Bind)
	r.GET("/api/v1/devices", h.List)
	r.POST("/api/v1/devices/:sn/telemetry", h.ReportTelemetry)
	r.GET("/api/v1/devices/:sn/firmware", h.Firmware)

	cases := []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/devices", `{"sn":"ACME-001"}`},
		{http.MethodGet, "/api/v1/devices", ""},
		{http.MethodPost, "/api/v1/devices/ACME-001/telemetry", `{"items":[{"metric":"heart_rate","value":70,"recorded_at":"2026-12-12T09:58:00Z","client_msg_id":"m-1"}]}`},
		{http.MethodGet, "/api/v1/devices/ACME-001/firmware", ""},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			w := doJSON(t, r, tc.method, tc.path, tc.body)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
		})
	}
}

// Router 在 sessionAuth 为 nil 时不应注册任何设备路由（否则等于开了无鉴权写口）。
func TestRouter_SkipsWhenSessionAuthNil(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	NewRouter(newTestService(newMemRepo()), nil, nil).Register(r)
	for _, route := range r.Routes() {
		if route.Path == "/api/v1/devices" {
			t.Fatalf("sessionAuth 为 nil 却注册了 %s", route.Path)
		}
	}
}

func TestHandler_BindAndList(t *testing.T) {
	svc := newTestService(newMemRepo())
	r := newTestEngine(t, svc, withIdentity("u1"))

	w := doJSON(t, r, http.MethodPost, "/api/v1/devices",
		`{"sn":"acme-001","name":"手环","firmware_version":"1.2.3"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("bind status = %d, body = %s", w.Code, w.Body.String())
	}
	resp := decode(t, w)
	if resp.Code != 0 {
		t.Fatalf("bind code = %d", resp.Code)
	}
	var dev DeviceDTO
	if err := json.Unmarshal(resp.Data, &dev); err != nil {
		t.Fatal(err)
	}
	if dev.SN != "ACME-001" || dev.FirmwareVersion != "1.2.3" || dev.LastSeenAt != nil {
		t.Fatalf("bind data = %+v", dev)
	}

	w = doJSON(t, r, http.MethodGet, "/api/v1/devices", "")
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d", w.Code)
	}
	var listData struct {
		List []DeviceDTO `json:"list"`
	}
	if err := json.Unmarshal(decode(t, w).Data, &listData); err != nil {
		t.Fatal(err)
	}
	if len(listData.List) != 1 || listData.List[0].SN != "ACME-001" {
		t.Fatalf("list = %+v", listData.List)
	}
}

func TestHandler_BindInvalidSN(t *testing.T) {
	r := newTestEngine(t, newTestService(newMemRepo()), withIdentity("u1"))
	w := doJSON(t, r, http.MethodPost, "/api/v1/devices", `{"sn":"坏 SN"}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if resp := decode(t, w); resp.Code != response.CodeInvalidParams {
		t.Fatalf("code = %d", resp.Code)
	}
}

// 幂等重复上报（HTTP 层）：第二次必须 accepted=0 / duplicated=N。
func TestHandler_TelemetryIdempotent(t *testing.T) {
	repo := newMemRepo()
	svc := newTestService(repo)
	r := newTestEngine(t, svc, withIdentity("u1"))

	if w := doJSON(t, r, http.MethodPost, "/api/v1/devices",
		`{"sn":"ACME-001","firmware_version":"1.2.3"}`); w.Code != http.StatusOK {
		t.Fatalf("bind status = %d", w.Code)
	}

	body := `{"items":[
		{"metric":"heart_rate","value":72,"recorded_at":"2026-12-12T09:58:00Z","client_msg_id":"m-1"},
		{"metric":"battery.level","value":0,"recorded_at":"2026-12-12T09:59:00Z","client_msg_id":"m-2"}
	]}`
	for i, want := range []TelemetryReportResult{{Accepted: 2}, {Accepted: 0, Duplicated: 2}} {
		w := doJSON(t, r, http.MethodPost, "/api/v1/devices/ACME-001/telemetry", body)
		if w.Code != http.StatusOK {
			t.Fatalf("第 %d 次上报 status = %d, body = %s", i+1, w.Code, w.Body.String())
		}
		var got TelemetryReportResult
		if err := json.Unmarshal(decode(t, w).Data, &got); err != nil {
			t.Fatal(err)
		}
		if got.Accepted != want.Accepted || got.Duplicated != want.Duplicated {
			t.Fatalf("第 %d 次上报 = %+v, want %+v", i+1, got, want)
		}
	}
	if repo.telemetryCount() != 2 {
		t.Fatalf("实际落库 %d 条", repo.telemetryCount())
	}
}

func TestHandler_TelemetryBatchTooLarge(t *testing.T) {
	svc := newTestService(newMemRepo())
	r := newTestEngine(t, svc, withIdentity("u1"))
	if w := doJSON(t, r, http.MethodPost, "/api/v1/devices", `{"sn":"ACME-001"}`); w.Code != http.StatusOK {
		t.Fatalf("bind status = %d", w.Code)
	}

	var buf bytes.Buffer
	buf.WriteString(`{"items":[`)
	for i := 0; i <= MaxTelemetryBatch; i++ {
		if i > 0 {
			buf.WriteByte(',')
		}
		fmt.Fprintf(&buf, `{"metric":"heart_rate","value":70,"recorded_at":"2026-12-12T09:58:00Z","client_msg_id":"m-%d"}`, i)
	}
	buf.WriteString(`]}`)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/devices/ACME-001/telemetry", &buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if resp := decode(t, w); resp.Code != response.CodeInvalidParams {
		t.Fatalf("code = %d", resp.Code)
	}
}

func TestHandler_TelemetryValueMissing(t *testing.T) {
	svc := newTestService(newMemRepo())
	r := newTestEngine(t, svc, withIdentity("u1"))
	if w := doJSON(t, r, http.MethodPost, "/api/v1/devices", `{"sn":"ACME-001"}`); w.Code != http.StatusOK {
		t.Fatalf("bind status = %d", w.Code)
	}
	w := doJSON(t, r, http.MethodPost, "/api/v1/devices/ACME-001/telemetry",
		`{"items":[{"metric":"heart_rate","recorded_at":"2026-12-12T09:58:00Z","client_msg_id":"m-1"}]}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("value 缺失应 400，实际 %d", w.Code)
	}
}

// 未绑定 / 别人的 SN：404 而不是 200，也不是 403（不泄露归属）。
func TestHandler_TelemetryNotBound(t *testing.T) {
	svc := newTestService(newMemRepo())
	r := newTestEngine(t, svc, withIdentity("u2"))
	w := doJSON(t, r, http.MethodPost, "/api/v1/devices/ACME-404/telemetry",
		`{"items":[{"metric":"heart_rate","value":70,"recorded_at":"2026-12-12T09:58:00Z","client_msg_id":"m-1"}]}`)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if resp := decode(t, w); resp.Code != response.CodeNotFound {
		t.Fatalf("code = %d", resp.Code)
	}
}

func TestHandler_Firmware(t *testing.T) {
	svc := newTestService(newMemRepo())
	r := newTestEngine(t, svc, withIdentity("u1"))

	// 设备不存在 → 404
	w := doJSON(t, r, http.MethodGet, "/api/v1/devices/ACME-404/firmware", "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}

	if w := doJSON(t, r, http.MethodPost, "/api/v1/devices",
		`{"sn":"ACME-001","firmware_version":"2.0.0"}`); w.Code != http.StatusOK {
		t.Fatalf("bind status = %d", w.Code)
	}
	w = doJSON(t, r, http.MethodGet, "/api/v1/devices/acme-001/firmware", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var fw FirmwareDTO
	if err := json.Unmarshal(decode(t, w).Data, &fw); err != nil {
		t.Fatal(err)
	}
	if fw.SN != "ACME-001" || fw.FirmwareVersion != "2.0.0" || fw.LastSeenAt != nil {
		t.Fatalf("firmware = %+v", fw)
	}
}

func TestHandler_RepositoryErrorIs500(t *testing.T) {
	repo := newMemRepo()
	repo.getErr = errBoom
	r := newTestEngine(t, newTestService(repo), withIdentity("u1"))
	w := doJSON(t, r, http.MethodGet, "/api/v1/devices/ACME-001/firmware", "")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	// 仓储错误不能把内部细节回给客户端。
	if resp := decode(t, w); resp.Message != "服务器内部错误" {
		t.Fatalf("message = %q", resp.Message)
	}
}

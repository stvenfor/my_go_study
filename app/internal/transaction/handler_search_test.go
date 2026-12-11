package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"model/entity"
)

type fakeSearchStore struct {
	res *SearchResult
	err error
	got SearchQuery
}

func (f *fakeSearchStore) Index(context.Context, *entity.Transaction) error { return nil }
func (f *fakeSearchStore) Delete(context.Context, int64) error              { return nil }
func (f *fakeSearchStore) Bulk(context.Context, []BulkAction) error         { return nil }
func (f *fakeSearchStore) SearchPage(_ context.Context, q SearchQuery) (*SearchResult, error) {
	f.got = q
	if f.err != nil {
		return nil, f.err
	}
	return f.res, nil
}

func newSearchTestHandler(store SearchStore) (*handler, *gin.Engine) {
	gin.SetMode(gin.TestMode)
	h := newHandler(NewService(&mockRepository{}))
	h.svc.SetSearchStore(store, nil)
	r := gin.New()
	r.GET("/search/transactions", withSupabaseContext("session-user", "token"), h.SearchPage)
	return h, r
}

func TestHandler_SearchPageEnvelopeAndIsolation(t *testing.T) {
	note := "午饭"
	uid := "session-user"
	store := &fakeSearchStore{res: &SearchResult{
		Items: []SearchHit{{
			Transaction: entity.Transaction{ID: 8, UserID: &uid, Type: "expense", Category: "餐饮", Amount: 12.5, Date: "2026-09-28", Note: &note},
			Highlight:   map[string][]string{"note": {"<em>午饭</em>"}},
		}},
		Total: 1, TookMS: 5, NextCursor: "abc",
	}}
	_, r := newSearchTestHandler(store)

	req := httptest.NewRequest(http.MethodGet,
		"/search/transactions?q=%E5%8D%88%E9%A5%AD&sort=amount_desc&size=10&user_id=attacker", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if store.got.UserID != "session-user" {
		t.Fatalf("user_id 必须取会话身份，实际=%q", store.got.UserID)
	}
	if store.got.Q != "午饭" || store.got.Sort != SortAmountDesc || store.got.Size != 10 {
		t.Fatalf("query=%+v", store.got)
	}

	var body struct {
		Code int `json:"code"`
		Data struct {
			Items []struct {
				ID        int64               `json:"id"`
				Amount    float64             `json:"amount"`
				Highlight map[string][]string `json:"highlight"`
			} `json:"items"`
			Total      int64  `json:"total"`
			TookMS     int64  `json:"took_ms"`
			NextCursor string `json:"next_cursor"`
			Degraded   bool   `json:"degraded"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != 0 || body.Data.Total != 1 || body.Data.TookMS != 5 || body.Data.NextCursor != "abc" {
		t.Fatalf("body=%s", w.Body.String())
	}
	if len(body.Data.Items) != 1 || body.Data.Items[0].ID != 8 || body.Data.Items[0].Amount != 12.5 {
		t.Fatalf("items=%+v", body.Data.Items)
	}
	if got := body.Data.Items[0].Highlight["note"]; len(got) != 1 {
		t.Fatalf("highlight=%v", body.Data.Items[0].Highlight)
	}
}

func TestHandler_SearchPageUnavailable(t *testing.T) {
	_, r := newSearchTestHandler(nil)
	req := httptest.NewRequest(http.MethodGet, "/search/transactions?q=x", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestHandler_SearchPageRejectsInvalidParams(t *testing.T) {
	_, r := newSearchTestHandler(&fakeSearchStore{res: &SearchResult{}})
	for _, target := range []string{
		"/search/transactions?sort=score_desc",
		"/search/transactions?size=0",
		"/search/transactions?size=abc",
	} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d body=%s", target, w.Code, w.Body.String())
		}
	}
}

func TestHandler_SearchPageUnauthorized(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := newHandler(NewService(&mockRepository{}))
	h.svc.SetSearchStore(&fakeSearchStore{res: &SearchResult{}}, nil)
	r := gin.New()
	r.GET("/search/transactions", h.SearchPage)

	req := httptest.NewRequest(http.MethodGet, "/search/transactions?q=x", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestHandler_SearchPageBadRequestFromStore(t *testing.T) {
	store := &fakeSearchStore{err: ErrInvalidSearchQuery}
	_, r := newSearchTestHandler(store)
	req := httptest.NewRequest(http.MethodGet, "/search/transactions?from=2026/01/01", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

// 故障注入：ES 5xx / 网络错误 → 502，body 不透传内部细节。
func TestHandler_SearchPageBackendFailure(t *testing.T) {
	_, r := newSearchTestHandler(&fakeSearchStore{err: errors.New("es search: status 503")})
	req := httptest.NewRequest(http.MethodGet, "/search/transactions?q=x", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestHandler_SearchPageDegradedFlag(t *testing.T) {
	_, r := newSearchTestHandler(&fakeSearchStore{res: &SearchResult{Degraded: true}})
	req := httptest.NewRequest(http.MethodGet, "/search/transactions?q=x", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var body struct {
		Data struct {
			Degraded bool `json:"degraded"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Data.Degraded {
		t.Fatalf("body=%s", w.Body.String())
	}
}

package transaction

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"model/entity"
)

func TestSearchFiltersByUserID(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/_search") {
			t.Fatalf("path=%s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		_, _ = w.Write([]byte(`{"took":3,"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_source":{"id":1,"user_id":"user-a","type":"expense","category":"餐饮","note":"午饭","amount":12.5,"date":"2026-09-28"}}]}}`))
	}))
	defer srv.Close()

	store := NewESStore(srv.URL)
	items, err := store.Search(context.Background(), "user-a", "午饭", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != 1 {
		t.Fatalf("items=%v", items)
	}
	q, _ := gotBody["query"].(map[string]any)
	boolQ, _ := q["bool"].(map[string]any)
	filter, _ := boolQ["filter"].([]any)
	if len(filter) == 0 {
		t.Fatal("missing user_id filter")
	}
	term := filter[0].(map[string]any)["term"].(map[string]any)
	if term["user_id"] != "user-a" {
		t.Fatalf("filter=%v", term)
	}
	// 默认排序 date desc + id desc。
	sortClauseRaw, _ := gotBody["sort"].([]any)
	if len(sortClauseRaw) != 2 {
		t.Fatalf("sort=%v", gotBody["sort"])
	}
	if _, ok := sortClauseRaw[0].(map[string]any)["date"]; !ok {
		t.Fatalf("sort[0]=%v", sortClauseRaw[0])
	}
}

func TestIndexPayload(t *testing.T) {
	var method, path string
	var doc map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &doc)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	uid := "u1"
	note := "hello"
	store := NewESStore(srv.URL)
	err := store.Index(context.Background(), &entity.Transaction{
		ID: 42, UserID: &uid, Type: "expense", Category: "餐饮", Amount: 9, Date: "2026-01-01", Note: &note,
	})
	if err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPut || !strings.HasSuffix(path, "/transactions/_doc/42") {
		t.Fatalf("%s %s", method, path)
	}
	if doc["user_id"] != "u1" || doc["note"] != "hello" {
		t.Fatalf("doc=%v", doc)
	}
	if doc["deleted"] != false {
		t.Fatalf("deleted=%v", doc["deleted"])
	}
}

func TestEnsureIndexCreatesVersionedIndexWithAlias(t *testing.T) {
	var headPath, putPath string
	var mapping map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/_alias/transactions":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodHead:
			headPath = r.URL.Path
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPut:
			putPath = r.URL.Path
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &mapping)
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	store := NewESStore(srv.URL)
	if store.Alias() != "transactions" || store.IndexName() != "transactions_v1" {
		t.Fatalf("alias=%s index=%s", store.Alias(), store.IndexName())
	}
	if err := store.EnsureIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	if headPath != "/transactions" || putPath != "/transactions_v1" {
		t.Fatalf("head=%s put=%s", headPath, putPath)
	}

	aliases, _ := mapping["aliases"].(map[string]any)
	if _, ok := aliases["transactions"]; !ok {
		t.Fatalf("aliases=%v", mapping["aliases"])
	}
	props := mapping["mappings"].(map[string]any)["properties"].(map[string]any)
	amount, _ := props["amount"].(map[string]any)
	if amount["type"] != "scaled_float" || amount["scaling_factor"] != float64(100) {
		t.Fatalf("amount mapping=%v", amount)
	}
}

func TestEnsureIndexExistsShortCircuits(t *testing.T) {
	puts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			puts++
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := NewESStore(srv.URL).EnsureIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	if puts != 0 {
		t.Fatalf("alias 已存在时不应重建索引, puts=%d", puts)
	}
}

func TestEnsureIndexMigratesLegacyIndex(t *testing.T) {
	var calls []string
	var createBody map[string]any
	var reindexBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/_alias/transactions":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodHead && r.URL.Path == "/transactions":
			w.WriteHeader(http.StatusOK) // 旧物理索引存在（名 = 现在的别名）
		case r.Method == http.MethodPut && r.URL.Path == "/transactions_v1":
			_ = json.Unmarshal(body, &createBody)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/_reindex":
			_ = json.Unmarshal(body, &reindexBody)
			_, _ = w.Write([]byte(`{"created":2,"failures":[]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/transactions":
			_, _ = w.Write([]byte(`{"acknowledged":true}`))
		case r.Method == http.MethodPut && r.URL.Path == "/transactions_v1/_alias/transactions":
			_, _ = w.Write([]byte(`{"acknowledged":true}`))
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	if err := NewESStore(srv.URL).EnsureIndex(context.Background()); err != nil {
		t.Fatal(err)
	}

	// 旧索引存在时，建 v1 不能带 aliases（ES 不允许索引名与别名重名）。
	if _, has := createBody["aliases"]; has {
		t.Fatalf("迁移时不应带 aliases: %v", createBody["aliases"])
	}
	src := reindexBody["source"].(map[string]any)
	dest := reindexBody["dest"].(map[string]any)
	if src["index"] != "transactions" || dest["index"] != "transactions_v1" {
		t.Fatalf("reindex body=%v", reindexBody)
	}

	want := []string{
		"GET /_alias/transactions",
		"HEAD /transactions",
		"PUT /transactions_v1",
		"POST /_reindex",
		"DELETE /transactions",
		"PUT /transactions_v1/_alias/transactions",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls=%v", calls)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls=%v", calls)
		}
	}
}

func TestEnsureIndexAbortsWhenReindexHasFailures(t *testing.T) {
	deleted := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/_alias/transactions":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodHead && r.URL.Path == "/transactions":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPut && r.URL.Path == "/transactions_v1":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/_reindex":
			_, _ = w.Write([]byte(`{"created":1,"failures":[{"cause":{"reason":"mapper_parsing_exception"}}]}`))
		case r.Method == http.MethodDelete:
			deleted = true
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	if err := NewESStore(srv.URL).EnsureIndex(context.Background()); err == nil {
		t.Fatal("reindex 有失败必须报错")
	}
	if deleted {
		t.Fatal("reindex 失败时不能删旧索引")
	}
}

func TestSearchPageCursorAndHighlight(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		bodies = append(bodies, body)
		_, _ = w.Write([]byte(`{
  "took": 7,
  "timed_out": false,
  "hits": {
    "total": {"value": 42, "relation": "eq"},
    "hits": [
      {"_source":{"id":2,"user_id":"u","type":"expense","category":"餐饮","note":"午饭","amount":12.5,"date":"2026-09-28"},
       "highlight":{"note":["<em>午饭</em>"],"category.text":["<em>餐饮</em>"]},
       "sort":[1735603200000,2]},
      {"_source":{"id":1,"user_id":"u","type":"expense","category":"餐饮","note":"早餐","amount":8,"date":"2026-09-27"},
       "sort":[1735516800000,1]}
    ]
  }
}`))
	}))
	defer srv.Close()

	store := NewESStore(srv.URL)
	res, err := store.SearchPage(context.Background(), SearchQuery{UserID: "u", Q: "午饭", Size: 2, Sort: SortDateDesc})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 42 || res.TookMS != 7 || res.Degraded {
		t.Fatalf("result=%+v", res)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items=%d", len(res.Items))
	}
	if got := res.Items[0].Highlight["note"]; len(got) != 1 || got[0] != "<em>午饭</em>" {
		t.Fatalf("highlight=%v", res.Items[0].Highlight)
	}
	if _, ok := res.Items[0].Highlight["category"]; !ok {
		t.Fatalf("category.text 应归一为 category: %v", res.Items[0].Highlight)
	}
	if res.NextCursor == "" {
		t.Fatal("满页应返回 next_cursor")
	}

	// 第二页：cursor 回填为 search_after。
	if _, err := store.SearchPage(context.Background(), SearchQuery{UserID: "u", Size: 2, Cursor: res.NextCursor}); err != nil {
		t.Fatal(err)
	}
	after, ok := bodies[1]["search_after"].([]any)
	if !ok || len(after) != 2 {
		t.Fatalf("search_after=%v", bodies[1]["search_after"])
	}
	if after[0].(float64) != 1735516800000 {
		t.Fatalf("search_after[0]=%v", after[0])
	}

	// 游标可被 URL 安全传输。
	if _, err := base64.RawURLEncoding.DecodeString(res.NextCursor); err != nil {
		t.Fatalf("cursor 不是 raw-url base64: %v", err)
	}
}

func TestSearchPageFiltersAndValidation(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		_, _ = w.Write([]byte(`{"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`))
	}))
	defer srv.Close()

	store := NewESStore(srv.URL)
	_, err := store.SearchPage(context.Background(), SearchQuery{
		UserID: "u", Type: "expense", Category: "餐饮", DateFrom: "2026-09-01", DateTo: "2026-09-30", Sort: SortAmountAsc,
	})
	if err != nil {
		t.Fatal(err)
	}
	filters := body["query"].(map[string]any)["bool"].(map[string]any)["filter"].([]any)
	if len(filters) != 4 { // user_id + type + category + date range
		t.Fatalf("filters=%v", filters)
	}
	sorts := body["sort"].([]any)
	if _, ok := sorts[0].(map[string]any)["amount"]; !ok {
		t.Fatalf("sort=%v", sorts)
	}

	cases := []SearchQuery{
		{UserID: "u", DateFrom: "2026/09/01"},
		{UserID: "u", Sort: "score_desc"},
		{UserID: "u", Cursor: "not-base64"},
	}
	for _, c := range cases {
		if _, err := store.SearchPage(context.Background(), c); err == nil {
			t.Fatalf("应报参数错误: %+v", c)
		} else if !strings.Contains(err.Error(), ErrInvalidSearchQuery.Error()) {
			t.Fatalf("错误未包裹 ErrInvalidSearchQuery: %v", err)
		}
	}

	if _, err := store.SearchPage(context.Background(), SearchQuery{UserID: ""}); err == nil {
		t.Fatal("缺 user_id 应报错")
	}
}

func TestBulkBuildsNDJSON(t *testing.T) {
	var raw string
	var contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_bulk" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		contentType = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		raw = string(b)
		_, _ = w.Write([]byte(`{"errors":false,"items":[]}`))
	}))
	defer srv.Close()

	err := NewESStore(srv.URL).Bulk(context.Background(), []BulkAction{
		{Op: BulkOpIndex, ID: 1, Doc: map[string]any{"id": 1, "note": "午饭"}},
		{Op: BulkOpDelete, ID: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "application/x-ndjson" {
		t.Fatalf("content-type=%s", contentType)
	}
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines=%d raw=%s", len(lines), raw)
	}
	if !strings.Contains(lines[0], `"index"`) || !strings.Contains(lines[2], `"delete"`) {
		t.Fatalf("ndjson=%s", raw)
	}
	if err := NewESStore(srv.URL).Bulk(context.Background(), nil); err != nil {
		t.Fatalf("空批次应直接成功: %v", err)
	}
}

func TestBulkSurfacesItemError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"errors":true,"items":[{"index":{"status":400,"error":{"type":"mapper_parsing_exception","reason":"bad amount"}}}]}`))
	}))
	defer srv.Close()

	err := NewESStore(srv.URL).Bulk(context.Background(), []BulkAction{{Op: BulkOpIndex, ID: 1, Doc: map[string]any{"id": 1}}})
	if err == nil || !strings.Contains(err.Error(), "mapper_parsing_exception") {
		t.Fatalf("err=%v", err)
	}
}

func TestESStoreBasicAuthAndPing(t *testing.T) {
	var user, pass string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ = r.BasicAuth()
		if r.URL.Path != "/" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	store := NewESStore(srv.URL, WithBasicAuth("elastic", "secret"), WithIndexPrefix("demo"), WithTimeout(0))
	if store.Alias() != "demo" || store.IndexName() != "demo_v1" {
		t.Fatalf("alias=%s index=%s", store.Alias(), store.IndexName())
	}
	if err := store.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
	if user != "elastic" || pass != "secret" {
		t.Fatalf("auth=%s/%s", user, pass)
	}
}

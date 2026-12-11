// repo_es.go 用最小 HTTP REST 访问 Elasticsearch（不引入官方 Go client）。
//
// 原 internal/repository/es/transaction_store.go。TransactionStore → ESStore，
// 与 PostgresRepository / SupabaseRepository 同处一个 transaction 包。
//
// 索引约定（P0）：
//   - 物理索引 `<prefix>_v1`（prefix 默认 transactions），对外只认别名 `<prefix>`；
//   - mapping 变更时升 TransactionsIndexVersion 并全量 reindex，别名原子切换；
//   - amount 用 scaled_float(scaling_factor=100)，与 DB 的 DECIMAL(12,2) 精确对齐到分；
//   - 支持 Basic Auth / 超时，兼容带安全插件的 ES。
package transaction

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"model/entity"
)

const (
	// DefaultIndexPrefix 索引别名 / 物理索引前缀。
	DefaultIndexPrefix = "transactions"
	// TransactionsIndexVersion 物理索引版本；mapping 变更时 +1 并 reindex。
	TransactionsIndexVersion = 1
	defaultESTimeout         = 5 * time.Second
)

// 搜索排序（白名单；未知值由 handler 拒绝）。
const (
	SortDateDesc   = "date_desc"
	SortDateAsc    = "date_asc"
	SortAmountDesc = "amount_desc"
	SortAmountAsc  = "amount_asc"
)

// ErrInvalidSearchQuery 搜索参数非法（日期格式 / 排序 / 游标），HTTP 层映射 400。
var ErrInvalidSearchQuery = errors.New("invalid search query")

// Bulk 操作类型。
const (
	BulkOpIndex  = "index"
	BulkOpDelete = "delete"
)

// NormalizeSort 校验排序参数；空值回落 date_desc，未知值返回 false。
func NormalizeSort(raw string) (string, bool) {
	switch v := strings.TrimSpace(raw); v {
	case "":
		return SortDateDesc, true
	case SortDateDesc, SortDateAsc, SortAmountDesc, SortAmountAsc:
		return v, true
	default:
		return "", false
	}
}

// SearchQuery 一次搜索请求（user_id 必填，其余可选）。
type SearchQuery struct {
	UserID   string
	Q        string
	Type     string
	Category string
	DateFrom string // YYYY-MM-DD
	DateTo   string // YYYY-MM-DD
	Size     int
	Sort     string
	Cursor   string // 上一页返回的 next_cursor（不透明）
}

// SearchHit 单条命中（文档 + 高亮）。
type SearchHit struct {
	Transaction entity.Transaction
	Highlight   map[string][]string
}

// SearchResult 搜索页结果。
type SearchResult struct {
	Items      []SearchHit
	Total      int64
	TookMS     int64
	NextCursor string
	Degraded   bool // ES 超时或 total 非精确
}

// BulkAction outbox relay 的一次批量写。
type BulkAction struct {
	Op  string
	ID  int64
	Doc map[string]any // Op=index 时必填
}

// ESStore 交易索引读写（REST）。
type ESStore struct {
	base     string
	client   *http.Client
	alias    string // 搜索/写入统一走别名
	index    string // 物理索引，如 transactions_v1
	username string
	password string
}

// ESOption 构造参数。
type ESOption func(*ESStore)

// WithBasicAuth 配置 Basic Auth（空用户名不启用）。
func WithBasicAuth(username, password string) ESOption {
	return func(s *ESStore) {
		s.username = strings.TrimSpace(username)
		s.password = password
	}
}

// WithIndexPrefix 配置索引前缀 / 别名，默认 transactions。
func WithIndexPrefix(prefix string) ESOption {
	return func(s *ESStore) {
		if p := strings.TrimSpace(prefix); p != "" {
			s.alias = p
		}
	}
}

// WithTimeout 配置 HTTP 超时，默认 5s。
func WithTimeout(d time.Duration) ESOption {
	return func(s *ESStore) {
		if d > 0 {
			s.client.Timeout = d
		}
	}
}

// NewESStore baseURL 如 http://elasticsearch:9200（无尾斜杠亦可）。
func NewESStore(baseURL string, opts ...ESOption) *ESStore {
	s := &ESStore{
		base:  strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		alias: DefaultIndexPrefix,
		client: &http.Client{
			Timeout: defaultESTimeout,
		},
	}
	for _, opt := range opts {
		opt(s)
	}
	s.index = fmt.Sprintf("%s_v%d", s.alias, TransactionsIndexVersion)
	return s
}

// Alias 搜索/写入使用的别名。
func (s *ESStore) Alias() string { return s.alias }

// IndexName 物理索引名。
func (s *ESStore) IndexName() string { return s.index }

// EnsureIndex 确保物理索引 + 别名存在（已存在则忽略）。
//
// 升级路径：P0 之前物理索引就叫 transactions（与现在的别名同名，ES 不允许索引与别名重名）。
// 检测到这种旧索引时先建 v1 → _reindex → 删旧索引 → 挂别名，一步完成迁移。
// 数据量大时应改用 scripts/reindex_transactions_es.sh（本函数受 5s 超时限制）。
func (s *ESStore) EnsureIndex(ctx context.Context) error {
	status, _, err := s.do(ctx, http.MethodGet, "/_alias/"+s.alias, nil, "")
	if err != nil {
		return fmt.Errorf("es get alias: %w", err)
	}
	switch {
	case status == http.StatusOK:
		return nil
	case status != http.StatusNotFound:
		return fmt.Errorf("es get alias: unexpected status %d", status)
	}

	// 别名不存在。HEAD 同名索引：200 说明是 P0 之前的旧物理索引。
	status, _, err = s.do(ctx, http.MethodHead, "/"+s.alias, nil, "")
	if err != nil {
		return fmt.Errorf("es head legacy index: %w", err)
	}
	if status == http.StatusOK {
		return s.migrateLegacyIndex(ctx)
	}
	return s.createIndex(ctx)
}

// createIndex 建 v1 并原子挂上别名。
func (s *ESStore) createIndex(ctx context.Context) error {
	status, b, err := s.do(ctx, http.MethodPut, "/"+s.index, []byte(indexDefinition(s.alias, true)), "application/json")
	if err != nil {
		return fmt.Errorf("es ensure index: %w", err)
	}
	if status == http.StatusOK || status == http.StatusCreated {
		return nil
	}
	if status == http.StatusBadRequest && bytes.Contains(b, []byte("resource_already_exists")) {
		// 物理索引在、别名丢（上次建索引被打断）→ 补别名即可。
		return s.attachAlias(ctx)
	}
	return fmt.Errorf("es ensure index: %s: %s", http.StatusText(status), truncate(b, 200))
}

func (s *ESStore) attachAlias(ctx context.Context) error {
	st, ab, aerr := s.do(ctx, http.MethodPut, "/"+s.index+"/_alias/"+s.alias, nil, "")
	if aerr != nil {
		return fmt.Errorf("es attach alias: %w", aerr)
	}
	if st >= 200 && st < 300 {
		return nil
	}
	return fmt.Errorf("es attach alias: status %d: %s", st, truncate(ab, 200))
}

// migrateLegacyIndex 旧索引（名 = 别名）→ v1 + 别名。
func (s *ESStore) migrateLegacyIndex(ctx context.Context) error {
	// 1) 建 v1，先不挂别名（与旧索引同名会冲突）。
	status, b, err := s.do(ctx, http.MethodPut, "/"+s.index, []byte(indexDefinition(s.alias, false)), "application/json")
	if err != nil {
		return fmt.Errorf("es create index for legacy migration: %w", err)
	}
	if status != http.StatusOK && status != http.StatusCreated &&
		!(status == http.StatusBadRequest && bytes.Contains(b, []byte("resource_already_exists"))) {
		return fmt.Errorf("es create index for legacy migration: %s: %s", http.StatusText(status), truncate(b, 200))
	}

	// 2) 同步 reindex（旧索引 → v1）。
	reindexBody := fmt.Sprintf(`{"source":{"index":%q,"size":1000},"dest":{"index":%q}}`, s.alias, s.index)
	status, b, err = s.do(ctx, http.MethodPost, "/_reindex", []byte(reindexBody), "application/json")
	if err != nil {
		return fmt.Errorf("es reindex legacy: %w", err)
	}
	if status >= 300 {
		return fmt.Errorf("es reindex legacy: status %d: %s", status, truncate(b, 200))
	}
	var reindexed struct {
		Failures []json.RawMessage `json:"failures"`
	}
	if err := json.Unmarshal(b, &reindexed); err != nil {
		return fmt.Errorf("es reindex legacy decode: %w", err)
	}
	if len(reindexed.Failures) > 0 {
		return fmt.Errorf("es reindex legacy: %d 条失败: %s", len(reindexed.Failures), truncate(b, 300))
	}

	// 3) 删旧索引，4) 挂别名。删成功但挂别名失败时，下次启动会走 attachAlias 自愈。
	if status, b, err = s.do(ctx, http.MethodDelete, "/"+s.alias, nil, ""); err != nil || status >= 300 {
		return fmt.Errorf("es delete legacy index: status %d: %s: %v", status, truncate(b, 200), err)
	}
	return s.attachAlias(ctx)
}

// Ping 探活（GET /）。
func (s *ESStore) Ping(ctx context.Context) error {
	status, b, err := s.do(ctx, http.MethodGet, "/", nil, "")
	if err != nil {
		return err
	}
	if status >= 300 {
		return fmt.Errorf("es ping: status %d: %s", status, truncate(b, 200))
	}
	return nil
}

// SearchDocument 交易 → ES 文档。写路径（Index）与 outbox payload 共用同一形状。
func SearchDocument(t *entity.Transaction) map[string]any {
	if t == nil {
		return nil
	}
	userID := ""
	if t.UserID != nil {
		userID = *t.UserID
	}
	note := ""
	if t.Note != nil {
		note = *t.Note
	}
	doc := map[string]any{
		"id":       t.ID,
		"user_id":  userID,
		"type":     t.Type,
		"category": t.Category,
		"note":     note,
		"amount":   t.Amount,
		"date":     t.Date,
		"deleted":  false,
	}
	if t.CreatedAt != nil {
		doc["created_at"] = t.CreatedAt
	}
	if t.UpdatedAt != nil {
		doc["updated_at"] = t.UpdatedAt
	}
	return doc
}

// Index 写入/覆盖文档；id 用交易主键字符串。
func (s *ESStore) Index(ctx context.Context, t *entity.Transaction) error {
	if t == nil {
		return nil
	}
	payload, err := json.Marshal(SearchDocument(t))
	if err != nil {
		return err
	}
	status, b, err := s.do(ctx, http.MethodPut, fmt.Sprintf("/%s/_doc/%d", s.alias, t.ID), payload, "application/json")
	if err != nil {
		return fmt.Errorf("es index: %w", err)
	}
	if status >= 200 && status < 300 {
		return nil
	}
	return fmt.Errorf("es index: status %d: %s", status, truncate(b, 200))
}

// Delete 按交易 id 删文档；404 视为成功。
func (s *ESStore) Delete(ctx context.Context, id int64) error {
	status, b, err := s.do(ctx, http.MethodDelete, fmt.Sprintf("/%s/_doc/%d", s.alias, id), nil, "")
	if err != nil {
		return fmt.Errorf("es delete: %w", err)
	}
	if status == http.StatusNotFound || (status >= 200 && status < 300) {
		return nil
	}
	return fmt.Errorf("es delete: status %d: %s", status, truncate(b, 200))
}

// Bulk 批量写（NDJSON）。整批失败返回 error，relay 按指数退避重投。
// 单条 404（删不存在文档）不算错误；其它 item 级错误汇总成一条 error。
func (s *ESStore) Bulk(ctx context.Context, actions []BulkAction) error {
	if len(actions) == 0 {
		return nil
	}
	var buf bytes.Buffer
	for _, a := range actions {
		switch a.Op {
		case BulkOpDelete:
			meta, _ := json.Marshal(map[string]any{
				"delete": map[string]any{"_index": s.alias, "_id": strconv.FormatInt(a.ID, 10)},
			})
			buf.Write(meta)
			buf.WriteByte('\n')
		case BulkOpIndex:
			meta, _ := json.Marshal(map[string]any{
				"index": map[string]any{"_index": s.alias, "_id": strconv.FormatInt(a.ID, 10)},
			})
			doc, err := json.Marshal(a.Doc)
			if err != nil {
				return fmt.Errorf("es bulk marshal doc %d: %w", a.ID, err)
			}
			buf.Write(meta)
			buf.WriteByte('\n')
			buf.Write(doc)
			buf.WriteByte('\n')
		default:
			return fmt.Errorf("es bulk: unknown op %q", a.Op)
		}
	}

	status, b, err := s.do(ctx, http.MethodPost, "/_bulk", buf.Bytes(), "application/x-ndjson")
	if err != nil {
		return fmt.Errorf("es bulk: %w", err)
	}
	if status >= 300 {
		return fmt.Errorf("es bulk: status %d: %s", status, truncate(b, 200))
	}

	var parsed struct {
		Errors bool `json:"errors"`
		Items  []map[string]struct {
			Status int `json:"status"`
			Error  *struct {
				Type   string `json:"type"`
				Reason string `json:"reason"`
			} `json:"error"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return fmt.Errorf("es bulk decode: %w", err)
	}
	if !parsed.Errors {
		return nil
	}
	for _, item := range parsed.Items {
		for op, res := range item {
			if res.Error != nil {
				return fmt.Errorf("es bulk item %s failed: %s: %s", op, res.Error.Type, res.Error.Reason)
			}
		}
	}
	return fmt.Errorf("es bulk: errors=true without detail")
}

// Search 兼容旧接口：仅返回文档（无高亮 / 游标）。
func (s *ESStore) Search(ctx context.Context, userID, q string, limit int) ([]entity.Transaction, error) {
	res, err := s.SearchPage(ctx, SearchQuery{UserID: userID, Q: q, Size: limit, Sort: SortDateDesc})
	if err != nil {
		return nil, err
	}
	out := make([]entity.Transaction, 0, len(res.Items))
	for _, h := range res.Items {
		out = append(out, h.Transaction)
	}
	return out, nil
}

// SearchPage 分页搜索：强制 user_id、可选 type/category/日期区间，search_after 游标 + 高亮。
func (s *ESStore) SearchPage(ctx context.Context, q SearchQuery) (*SearchResult, error) {
	userID := strings.TrimSpace(q.UserID)
	if userID == "" {
		return nil, fmt.Errorf("user_id required")
	}

	size := q.Size
	if size <= 0 {
		size = 20
	}
	if size > 100 {
		size = 100
	}

	filters := []any{map[string]any{"term": map[string]any{"user_id": userID}}}
	if v := strings.TrimSpace(q.Type); v != "" {
		filters = append(filters, map[string]any{"term": map[string]any{"type": v}})
	}
	if v := strings.TrimSpace(q.Category); v != "" {
		filters = append(filters, map[string]any{"term": map[string]any{"category": v}})
	}
	dateRange := map[string]any{}
	if v := strings.TrimSpace(q.DateFrom); v != "" {
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return nil, fmt.Errorf("%w: date_from 需为 YYYY-MM-DD", ErrInvalidSearchQuery)
		}
		dateRange["gte"] = v
	}
	if v := strings.TrimSpace(q.DateTo); v != "" {
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return nil, fmt.Errorf("%w: date_to 需为 YYYY-MM-DD", ErrInvalidSearchQuery)
		}
		dateRange["lte"] = v
	}
	if len(dateRange) > 0 {
		filters = append(filters, map[string]any{"range": map[string]any{"date": dateRange}})
	}

	boolQuery := map[string]any{"filter": filters}
	if term := strings.TrimSpace(q.Q); term != "" {
		boolQuery["must"] = []any{
			map[string]any{
				"multi_match": map[string]any{
					"query":    term,
					"fields":   []string{"note^3", "note.ngram^1.5", "category.text^2", "category.ngram", "type"},
					"type":     "best_fields",
					"operator": "or",
				},
			},
		}
	}

	sortKey, ok := NormalizeSort(q.Sort)
	if !ok {
		return nil, fmt.Errorf("%w: 不支持的排序: %s", ErrInvalidSearchQuery, q.Sort)
	}

	body := map[string]any{
		"size":             size,
		"track_total_hits": true,
		"query":            map[string]any{"bool": boolQuery},
		"sort":             sortClause(sortKey),
		"highlight": map[string]any{
			"pre_tags":  []string{"<em>"},
			"post_tags": []string{"</em>"},
			"fields": map[string]any{
				"note":          map[string]any{},
				"category.text": map[string]any{},
			},
			"fragment_size":       120,
			"number_of_fragments": 3,
		},
	}
	if cursor := strings.TrimSpace(q.Cursor); cursor != "" {
		raw, err := decodeCursor(cursor)
		if err != nil {
			return nil, fmt.Errorf("%w: 无效的 cursor: %v", ErrInvalidSearchQuery, err)
		}
		body["search_after"] = raw
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	status, b, err := s.do(ctx, http.MethodPost, "/"+s.alias+"/_search", payload, "application/json")
	if err != nil {
		return nil, fmt.Errorf("es search: %w", err)
	}
	if status >= 300 {
		return nil, fmt.Errorf("es search: status %d: %s", status, truncate(b, 200))
	}

	var parsed struct {
		Took     int64 `json:"took"`
		TimedOut bool  `json:"timed_out"`
		Hits     struct {
			Total struct {
				Value    int64  `json:"value"`
				Relation string `json:"relation"`
			} `json:"total"`
			Hits []struct {
				Source struct {
					ID       int64      `json:"id"`
					UserID   string     `json:"user_id"`
					Type     string     `json:"type"`
					Category string     `json:"category"`
					Note     string     `json:"note"`
					Amount   float64    `json:"amount"`
					Date     string     `json:"date"`
					Created  *time.Time `json:"created_at"`
					Updated  *time.Time `json:"updated_at"`
				} `json:"_source"`
				Highlight map[string][]string `json:"highlight"`
				Sort      []json.RawMessage   `json:"sort"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.Unmarshal(b, &parsed); err != nil {
		return nil, fmt.Errorf("es search decode: %w", err)
	}

	out := &SearchResult{
		Items:    make([]SearchHit, 0, len(parsed.Hits.Hits)),
		Total:    parsed.Hits.Total.Value,
		TookMS:   parsed.Took,
		Degraded: parsed.TimedOut || (parsed.Hits.Total.Relation != "" && parsed.Hits.Total.Relation != "eq"),
	}
	for _, h := range parsed.Hits.Hits {
		uid := h.Source.UserID
		var note *string
		if h.Source.Note != "" {
			n := h.Source.Note
			note = &n
		}
		out.Items = append(out.Items, SearchHit{
			Transaction: entity.Transaction{
				ID:        h.Source.ID,
				UserID:    &uid,
				Type:      h.Source.Type,
				Category:  h.Source.Category,
				Amount:    h.Source.Amount,
				Date:      h.Source.Date,
				Note:      note,
				CreatedAt: h.Source.Created,
				UpdatedAt: h.Source.Updated,
			},
			Highlight: normalizeHighlight(h.Highlight),
		})
	}

	// 只有「取满一页」才给下一页游标；sort 值原样（json.RawMessage）封装，避免精度漂移。
	if len(parsed.Hits.Hits) == size {
		last := parsed.Hits.Hits[len(parsed.Hits.Hits)-1]
		if len(last.Sort) > 0 {
			if raw, err := json.Marshal(last.Sort); err == nil {
				out.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
			}
		}
	}
	return out, nil
}

// sortClause 排序白名单 → ES sort DSL；id 作次级排序保证游标稳定。
func sortClause(sortKey string) []any {
	switch sortKey {
	case SortDateAsc:
		return []any{map[string]any{"date": map[string]any{"order": "asc"}}, map[string]any{"id": map[string]any{"order": "asc"}}}
	case SortAmountDesc:
		return []any{map[string]any{"amount": map[string]any{"order": "desc"}}, map[string]any{"id": map[string]any{"order": "desc"}}}
	case SortAmountAsc:
		return []any{map[string]any{"amount": map[string]any{"order": "asc"}}, map[string]any{"id": map[string]any{"order": "asc"}}}
	default:
		return []any{map[string]any{"date": map[string]any{"order": "desc"}}, map[string]any{"id": map[string]any{"order": "desc"}}}
	}
}

// normalizeHighlight 把 ES 的 category.text 收敛成对外的 category key。
func normalizeHighlight(in map[string][]string) map[string][]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		key := k
		if key == "category.text" {
			key = "category"
		}
		out[key] = append(out[key], v...)
	}
	return out
}

func decodeCursor(cursor string) (json.RawMessage, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, err
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] != '[' || !json.Valid(b) {
		return nil, fmt.Errorf("cursor 不是合法 JSON 数组")
	}
	return json.RawMessage(b), nil
}

// do 统一发请求：Basic Auth + Content-Type + 状态码/响应体。
func (s *ESStore) do(ctx context.Context, method, path string, body []byte, contentType string) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, r)
	if err != nil {
		return 0, nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if s.username != "" || s.password != "" {
		req.SetBasicAuth(s.username, s.password)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, readErr := io.ReadAll(res.Body)
	if readErr != nil {
		return res.StatusCode, nil, readErr
	}
	return res.StatusCode, b, nil
}

// indexDefinition 物理索引定义（settings + alias + mapping）。
//
// 中文分析：standard 分词器会把 CJK 切成单字（"午饭" → 午/饭），match 已可命中；
// ngram(2-3) 子字段补「跨词片段」召回，无需安装 IK 插件（stock ES 直接可用）。
func indexDefinition(alias string, withAlias bool) string {
	aliasBlock := ""
	if withAlias {
		aliasBlock = fmt.Sprintf("\"aliases\": { %q: {} },\n  ", alias)
	}
	return fmt.Sprintf(`{
  "settings": {
    "number_of_shards": 1,
    "number_of_replicas": 0,
    "analysis": {
      "tokenizer": {
        "tx_ngram_tokenizer": {
          "type": "ngram",
          "min_gram": 2,
          "max_gram": 3,
          "token_chars": ["letter", "digit"]
        }
      },
      "analyzer": {
        "tx_ngram": {
          "type": "custom",
          "tokenizer": "tx_ngram_tokenizer",
          "filter": ["lowercase"]
        }
      }
    }
  },
  %s"mappings": {
    "properties": {
      "id":      { "type": "long" },
      "user_id": { "type": "keyword" },
      "type":    { "type": "keyword" },
      "category": {
        "type": "keyword",
        "fields": {
          "text":  { "type": "text" },
          "ngram": { "type": "text", "analyzer": "tx_ngram" }
        }
      },
      "note": {
        "type": "text",
        "fields": {
          "keyword": { "type": "keyword", "ignore_above": 256 },
          "ngram":   { "type": "text", "analyzer": "tx_ngram" }
        }
      },
      "amount":     { "type": "scaled_float", "scaling_factor": 100 },
      "date":       { "type": "date", "format": "strict_date||yyyy-MM-dd" },
      "created_at": { "type": "date" },
      "updated_at": { "type": "date" },
      "deleted":    { "type": "boolean" }
    }
  }
}`, aliasBlock)
}

func truncate(b []byte, n int) string {
	s := string(b)
	if len(s) <= n {
		return s
	}
	return s[:n]
}

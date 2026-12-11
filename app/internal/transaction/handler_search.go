// handler_search.go 交易全文搜索（P1 新接口）。
//
// 与 legacy GET /api/v1/transactions/search 的区别：
//   - 统一响应信封 {code,data}，data 带 total/took_ms/next_cursor/degraded；
//   - 支持 type/category/from/to 过滤、四种排序、search_after 游标分页、高亮。
//
// 安全：user_id 只取会话身份，query 上的任何 user_id 参数一律忽略（不可越权）。
package transaction

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"app/internal/delivery/http/dto/response"
	"app/internal/shared"
	"common/metrics"
	"github.com/gin-gonic/gin"
)

// SearchPage GET /api/v1/search/transactions
func (h *handler) SearchPage(c *gin.Context) {
	_, userID, ok := h.authContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}

	sortKey, ok := NormalizeSort(c.Query("sort"))
	if !ok {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams,
			"sort 仅支持 date_desc/date_asc/amount_desc/amount_asc")
		return
	}

	size := 20
	if raw := strings.TrimSpace(c.Query("size")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "size 需为正整数")
			return
		}
		size = n
	}

	query := SearchQuery{
		UserID:   userID,
		Q:        strings.TrimSpace(c.Query("q")),
		Type:     strings.TrimSpace(c.Query("type")),
		Category: strings.TrimSpace(c.Query("category")),
		DateFrom: strings.TrimSpace(c.Query("from")),
		DateTo:   strings.TrimSpace(c.Query("to")),
		Size:     size,
		Sort:     sortKey,
		Cursor:   strings.TrimSpace(c.Query("cursor")),
	}

	res, err := h.svc.SearchPage(c.Request.Context(), query)
	if err != nil {
		switch {
		case errors.Is(err, shared.ErrSearchUnavailable):
			metrics.ESSearchTotal.WithLabelValues("unavailable").Inc()
			response.Error(c, http.StatusServiceUnavailable, response.CodeInternalError, "搜索暂不可用")
		case errors.Is(err, ErrInvalidSearchQuery):
			metrics.ESSearchTotal.WithLabelValues("error").Inc()
			response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		default:
			metrics.ESSearchTotal.WithLabelValues("error").Inc()
			response.Error(c, http.StatusBadGateway, response.CodeInternalError, err.Error())
		}
		return
	}

	if res.Degraded {
		metrics.ESSearchTotal.WithLabelValues("degraded").Inc()
	} else {
		metrics.ESSearchTotal.WithLabelValues("ok").Inc()
	}
	response.Success(c, newSearchResponse(res))
}

type searchItem struct {
	ID        int64               `json:"id"`
	UserID    string              `json:"user_id,omitempty"`
	Type      string              `json:"type"`
	Category  string              `json:"category"`
	Amount    float64             `json:"amount"`
	Date      string              `json:"date"`
	Note      *string             `json:"note,omitempty"`
	Highlight map[string][]string `json:"highlight,omitempty"`
}

type searchResponse struct {
	Items      []searchItem `json:"items"`
	Total      int64        `json:"total"`
	TookMS     int64        `json:"took_ms"`
	NextCursor string       `json:"next_cursor,omitempty"`
	Degraded   bool         `json:"degraded"`
}

func newSearchResponse(res *SearchResult) searchResponse {
	out := searchResponse{
		Items:      make([]searchItem, 0, len(res.Items)),
		Total:      res.Total,
		TookMS:     res.TookMS,
		NextCursor: res.NextCursor,
		Degraded:   res.Degraded,
	}
	for _, hit := range res.Items {
		out.Items = append(out.Items, searchItem{
			ID:        hit.Transaction.ID,
			UserID:    derefString(hit.Transaction.UserID),
			Type:      hit.Transaction.Type,
			Category:  hit.Transaction.Category,
			Amount:    hit.Transaction.Amount,
			Date:      hit.Transaction.Date,
			Note:      hit.Transaction.Note,
			Highlight: hit.Highlight,
		})
	}
	return out
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

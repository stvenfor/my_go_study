// handler.go 文章只读 HTTP。
package article

import (
	"errors"
	"net/http"

	"app/internal/delivery/http/authctx"
	"app/internal/delivery/http/dto/response"
	"github.com/gin-gonic/gin"
)

type handler struct {
	svc *Service
}

func newHandler(svc *Service) *handler {
	return &handler{svc: svc}
}

// Get GET /api/v1/articles/:id
func (h *handler) Get(c *gin.Context) {
	viewerID := ""
	if user, _, ok := authctx.SupabaseAuthContext(c); ok {
		viewerID = user.ID
	}
	dto, err := h.svc.Get(c.Request.Context(), c.Param("id"), viewerID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			response.Error(c, http.StatusNotFound, response.CodeNotFound, "文章不存在")
			return
		}
		response.Error(c, http.StatusInternalServerError, response.CodeInternalError, "获取文章失败")
		return
	}
	response.Success(c, dto)
}

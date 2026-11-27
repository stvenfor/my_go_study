// handler.go 行政区划 HTTP。
package region

import (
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

// List GET /api/v1/regions?parent_code=
func (h *handler) List(c *gin.Context) {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	list, err := h.svc.List(c.Request.Context(), c.Query("parent_code"))
	if err != nil {
		response.Error(c, http.StatusInternalServerError, response.CodeInternalError, "服务器错误")
		return
	}
	response.Success(c, gin.H{"list": list})
}

// Tree GET /api/v1/regions/tree
func (h *handler) Tree(c *gin.Context) {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	list, err := h.svc.Tree(c.Request.Context())
	if err != nil {
		response.Error(c, http.StatusInternalServerError, response.CodeInternalError, "服务器错误")
		return
	}
	response.Success(c, gin.H{"list": list})
}

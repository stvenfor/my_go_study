// handler.go 车友会 HTTP。
package club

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

// Overview GET /api/v1/home/club
func (h *handler) Overview(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	out, err := h.svc.Overview(c.Request.Context(), user.ID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, out)
}

// Posts GET /api/v1/home/club/posts?filter=
func (h *handler) Posts(c *gin.Context) {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	list, err := h.svc.Posts(c.Request.Context(), c.Query("filter"))
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, gin.H{"list": list})
}

// Join POST /api/v1/home/club/join
func (h *handler) Join(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	if err := h.svc.Join(c.Request.Context(), user.ID); err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, gin.H{"joined": true})
}

func writeError(c *gin.Context, err error) {
	if errors.Is(err, ErrClubNotFound) {
		response.Error(c, http.StatusNotFound, response.CodeNotFound, "车友会不存在")
		return
	}
	response.Error(c, http.StatusInternalServerError, response.CodeInternalError, "服务器错误")
}

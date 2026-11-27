// handler.go 音乐域 HTTP。
package music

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

// List GET /api/v1/music/tracks
func (h *handler) List(c *gin.Context) {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	list, err := h.svc.List(c.Request.Context())
	if err != nil {
		response.Error(c, http.StatusInternalServerError, response.CodeInternalError, "服务器错误")
		return
	}
	response.Success(c, gin.H{"list": list})
}

// NowPlaying GET /api/v1/music/now-playing?track_id=
func (h *handler) NowPlaying(c *gin.Context) {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	track, err := h.svc.NowPlaying(c.Request.Context(), c.Query("track_id"))
	if err != nil {
		if errors.Is(err, ErrTrackNotFound) {
			response.Error(c, http.StatusNotFound, response.CodeNotFound, "曲目不存在")
			return
		}
		response.Error(c, http.StatusInternalServerError, response.CodeInternalError, "服务器错误")
		return
	}
	response.Success(c, gin.H{"track": track})
}

// content_handler.go 首页静态内容（全部服务 / 收藏 / 搜索 / 热榜 / 报告 / 策略）HTTP。
package home

import (
	"errors"
	"net/http"

	"app/internal/delivery/http/authctx"
	"app/internal/delivery/http/dto/response"
	"github.com/gin-gonic/gin"
)

// favoriteRequest POST /api/v1/home/favorites 请求体。
type favoriteRequest struct {
	ServiceID string `json:"service_id"`
}

// Catalog GET /api/v1/home/catalog 全部服务 + 收藏 id。
func (ctrl *handler) Catalog(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	out, err := ctrl.uc.Catalog(c.Request.Context(), user.ID)
	if err != nil {
		writeHomeTodoError(c, err)
		return
	}
	response.Success(c, out)
}

// AddFavorite POST /api/v1/home/favorites 新增收藏。
func (ctrl *handler) AddFavorite(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	var req favoriteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数无效")
		return
	}
	out, err := ctrl.uc.AddFavorite(c.Request.Context(), user.ID, req.ServiceID)
	if err != nil {
		writeHomeContentError(c, err)
		return
	}
	response.Success(c, out)
}

// RemoveFavorite DELETE /api/v1/home/favorites/:serviceId 删除收藏。
func (ctrl *handler) RemoveFavorite(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	out, err := ctrl.uc.RemoveFavorite(c.Request.Context(), user.ID, c.Param("serviceId"))
	if err != nil {
		writeHomeContentError(c, err)
		return
	}
	response.Success(c, out)
}

// SearchMeta GET /api/v1/home/search/meta 搜索页文案 + 热榜 tab 默认榜单。
func (ctrl *handler) SearchMeta(c *gin.Context) {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	out, err := ctrl.uc.SearchMeta(c.Request.Context())
	if err != nil {
		writeHomeTodoError(c, err)
		return
	}
	response.Success(c, out)
}

// HotRank GET /api/v1/home/hot-rank?tab=&category= 热榜详情。
func (ctrl *handler) HotRank(c *gin.Context) {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	out, err := ctrl.uc.HotRank(c.Request.Context(), c.Query("tab"), c.Query("category"))
	if err != nil {
		writeHomeTodoError(c, err)
		return
	}
	response.Success(c, out)
}

// LearningReport GET /api/v1/home/learning-report 学习报告。
func (ctrl *handler) LearningReport(c *gin.Context) {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	out, err := ctrl.uc.LearningReport(c.Request.Context())
	if err != nil {
		writeHomeTodoError(c, err)
		return
	}
	response.Success(c, out)
}

// Strategy GET /api/v1/home/strategy 投资策略。
func (ctrl *handler) Strategy(c *gin.Context) {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	out, err := ctrl.uc.Strategy(c.Request.Context())
	if err != nil {
		writeHomeTodoError(c, err)
		return
	}
	response.Success(c, out)
}

func writeHomeContentError(c *gin.Context, err error) {
	if errors.Is(err, ErrFavoriteInvalid) {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "service_id 无效")
		return
	}
	writeHomeTodoError(c, err)
}

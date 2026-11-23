// unified_comment_handler.go 统一评论 HTTP（/api/v1/comments）。
//
// 身份全部来自 authctx（中间件已验证）；本文件只做参数解析与错误映射，
// 能力位/权限由 service 派生。404/409/401/403 的映射与既有习惯一致。
package community

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"app/internal/delivery/http/authctx"
	"app/internal/delivery/http/dto/response"
	"github.com/gin-gonic/gin"
)

func authedViewer(c *gin.Context) (string, bool) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok || user.ID == "" {
		return "", false
	}
	return user.ID, true
}

func parseCommentLimit(c *gin.Context, fallback int) (int, error) {
	raw := strings.TrimSpace(c.Query("limit"))
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 || n > 50 {
		return 0, ErrCommentInvalid
	}
	return n, nil
}

// ListUnifiedComments GET /api/v1/comments
func (h *handler) ListUnifiedComments(c *gin.Context) {
	limit, err := parseCommentLimit(c, 20)
	if err != nil {
		writeUnifiedError(c, err)
		return
	}
	data, err := h.svc.ListUnifiedComments(c.Request.Context(), viewerID(c),
		c.Query("target_type"), c.Query("target_id"), c.Query("sort"), c.Query("cursor"), limit)
	if err != nil {
		writeUnifiedError(c, err)
		return
	}
	response.Success(c, data)
}

// ListUnifiedReplies GET /api/v1/comments/:id/replies
func (h *handler) ListUnifiedReplies(c *gin.Context) {
	limit, err := parseCommentLimit(c, 20)
	if err != nil {
		writeUnifiedError(c, err)
		return
	}
	data, err := h.svc.ListUnifiedReplies(c.Request.Context(), viewerID(c),
		c.Param("id"), c.Query("cursor"), limit)
	if err != nil {
		writeUnifiedError(c, err)
		return
	}
	response.Success(c, data)
}

// CreateUnifiedComment POST /api/v1/comments
func (h *handler) CreateUnifiedComment(c *gin.Context) {
	userID, ok := authedViewer(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	var body struct {
		TargetType  string  `json:"target_type"`
		TargetID    string  `json:"target_id"`
		Content     string  `json:"content"`
		ReplyToID   *string `json:"reply_to_id"`
		ClientMsgID string  `json:"client_msg_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	data, created, err := h.svc.CreateUnifiedComment(c.Request.Context(), userID, UnifiedCreateCommentInput{
		TargetType: body.TargetType, TargetID: body.TargetID, Content: body.Content,
		ReplyToID: body.ReplyToID, ClientMsgID: body.ClientMsgID,
	})
	if err != nil {
		writeUnifiedError(c, err)
		return
	}
	if created {
		response.SuccessCreated(c, data)
		return
	}
	response.Success(c, data)
}

// LikeUnifiedComment POST /api/v1/comments/:id/like
func (h *handler) LikeUnifiedComment(c *gin.Context) {
	h.setUnifiedLike(c, true)
}

// UnlikeUnifiedComment DELETE /api/v1/comments/:id/like
func (h *handler) UnlikeUnifiedComment(c *gin.Context) {
	h.setUnifiedLike(c, false)
}

func (h *handler) setUnifiedLike(c *gin.Context, liked bool) {
	userID, ok := authedViewer(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	data, err := h.svc.SetUnifiedCommentLike(c.Request.Context(), userID, c.Param("id"), liked)
	if err != nil {
		writeUnifiedError(c, err)
		return
	}
	response.Success(c, data)
}

// DeleteUnifiedComment DELETE /api/v1/comments/:id
func (h *handler) DeleteUnifiedComment(c *gin.Context) {
	userID, ok := authedViewer(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	data, err := h.svc.DeleteUnifiedComment(c.Request.Context(), userID, c.Param("id"))
	if err != nil {
		writeUnifiedError(c, err)
		return
	}
	response.Success(c, data)
}

// PinUnifiedComment POST /api/v1/comments/:id/pin
func (h *handler) PinUnifiedComment(c *gin.Context) {
	h.setUnifiedPin(c, true)
}

// UnpinUnifiedComment DELETE /api/v1/comments/:id/pin
func (h *handler) UnpinUnifiedComment(c *gin.Context) {
	h.setUnifiedPin(c, false)
}

func (h *handler) setUnifiedPin(c *gin.Context, pinned bool) {
	userID, ok := authedViewer(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	data, err := h.svc.SetUnifiedCommentPin(c.Request.Context(), userID, c.Param("id"), pinned)
	if err != nil {
		writeUnifiedError(c, err)
		return
	}
	response.Success(c, data)
}

// ModerateUnifiedComment PATCH /api/v1/comments/:id/moderation
func (h *handler) ModerateUnifiedComment(c *gin.Context) {
	userID, ok := authedViewer(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	var body struct {
		Action string  `json:"action"`
		Reason *string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	data, err := h.svc.ModerateUnifiedComment(c.Request.Context(), userID, c.Param("id"), body.Action, body.Reason)
	if err != nil {
		writeUnifiedError(c, err)
		return
	}
	response.Success(c, data)
}

func writeUnifiedError(c *gin.Context, err error) {
	var conflict *CommentConflictError
	switch {
	case errors.As(err, &conflict):
		response.ErrorWithData(c, http.StatusConflict, response.CodeInvalidParams,
			"同一 client_msg_id 对应不同内容", gin.H{"conflict_with": conflict.ID.String()})
	case errors.Is(err, ErrCommentUnauthenticated):
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
	case errors.Is(err, ErrForbidden):
		response.Error(c, http.StatusForbidden, response.CodeForbidden, "无权限")
	case errors.Is(err, ErrCommentTargetMissing), errors.Is(err, ErrCommentNotFound), errors.Is(err, ErrNotFound):
		response.Error(c, http.StatusNotFound, response.CodeNotFound, "资源不存在")
	case errors.Is(err, ErrCommentNotAvailable):
		response.Error(c, http.StatusServiceUnavailable, response.CodeNotImplemented, "统一评论尚未启用")
	case errors.Is(err, ErrCommentConflict):
		response.Error(c, http.StatusConflict, response.CodeInvalidParams, "评论创建冲突，请重试")
	case errors.Is(err, ErrCommentInvalid), errors.Is(err, ErrInvalid):
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
	default:
		response.Error(c, http.StatusInternalServerError, response.CodeInternalError, "操作失败")
	}
}

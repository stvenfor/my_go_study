// handler.go 我的服务域 HTTP。
package mine_service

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

func (h *handler) SmsTemplates(c *gin.Context) {
	if !h.requireUser(c) {
		return
	}
	list, err := h.svc.SmsTemplates(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, gin.H{"list": list})
}

func (h *handler) Reminders(c *gin.Context) {
	if !h.requireUser(c) {
		return
	}
	out, err := h.svc.Reminders(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, out)
}

func (h *handler) BuyQA(c *gin.Context) {
	if !h.requireUser(c) {
		return
	}
	list, err := h.svc.BuyQA(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, gin.H{"list": list})
}

func (h *handler) Posters(c *gin.Context) {
	if !h.requireUser(c) {
		return
	}
	list, err := h.svc.Posters(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, gin.H{"list": list})
}

func (h *handler) PaymentCode(c *gin.Context) {
	if !h.requireUser(c) {
		return
	}
	out, err := h.svc.PaymentCode(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, out)
}

func (h *handler) Invite(c *gin.Context) {
	if !h.requireUser(c) {
		return
	}
	out, err := h.svc.Invite(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, out)
}

func (h *handler) CreateCooperation(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	var body struct {
		Company string `json:"company"`
		Contact string `json:"contact"`
		Note    string `json:"note"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	out, err := h.svc.CreateCooperation(c.Request.Context(), user.ID, CooperationInput{
		Company: body.Company,
		Contact: body.Contact,
		Note:    body.Note,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	response.SuccessCreated(c, gin.H{"id": out.ID, "status": out.Status})
}

func (h *handler) CreateFeedback(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	out, err := h.svc.CreateFeedback(c.Request.Context(), user.ID, body.Content)
	if err != nil {
		writeError(c, err)
		return
	}
	response.SuccessCreated(c, gin.H{"id": out.ID, "status": out.Status})
}

func (h *handler) requireUser(c *gin.Context) bool {
	if _, _, ok := authctx.SupabaseAuthContext(c); !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return false
	}
	return true
}

func writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrPaymentCodeNotFound):
		response.Error(c, http.StatusNotFound, response.CodeNotFound, "收款码未配置")
	case errors.Is(err, ErrInviteNotFound):
		response.Error(c, http.StatusNotFound, response.CodeNotFound, "邀请信息未配置")
	case errors.Is(err, ErrCompanyRequired), errors.Is(err, ErrContactRequired), errors.Is(err, ErrFeedbackRequired):
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
	default:
		response.Error(c, http.StatusInternalServerError, response.CodeInternalError, "服务器错误")
	}
}

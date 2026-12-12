// sse_controller.go SSE completions HTTP 控制器。
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"app/internal/assistant"
	"app/internal/delivery/http/dto/request"
	"app/internal/delivery/http/dto/response"
	"common/config"
	"github.com/gin-gonic/gin"
	"model/entity"
)

// SseController SSE 生成流控制器。
type SseController struct {
	uc   *assistant.CompletionUsecase
	cfg  config.SSEConfig
	gate *StreamGate
}

// NewSseController 创建控制器。gate 为 nil 时不做在途限制（仅测试场景）。
func NewSseController(uc *assistant.CompletionUsecase, cfg config.SSEConfig, gate *StreamGate) *SseController {
	return &SseController{uc: uc, cfg: cfg, gate: gate}
}

// Completions POST /api/v1/sse/completions
func (ctrl *SseController) Completions(c *gin.Context) {
	user, _, ok := supabaseAuthContext(c)
	if !ok {
		response.BackendError(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req request.CompletionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BackendError(c, http.StatusBadRequest, "invalid request")
		return
	}

	ucReq := assistant.CompletionRequest{
		Prompt:          req.Prompt,
		ConversationID:  req.ConversationIDValue(),
		ClientRequestID: req.ClientRequestID,
	}
	if req.Options != nil {
		ucReq.Model = req.Options.Model
		if req.Options.Temperature != nil {
			ucReq.Temperature = *req.Options.Temperature
		}
		if req.Options.MaxTokens != nil {
			ucReq.MaxTokens = *req.Options.MaxTokens
		}
	}

	// 抢闸门在开流之前：抢不到就不启动上游生成，避免白跑一次 Provider 调用。
	// 用户键带 feature 前缀：全局门共用，每用户门按功能各算一路，
	// 否则「AI 小石头流着 + 客服 Agent 也流着」会被误判成同一用户抢名额。
	release, blockedBy := ctrl.gate.Acquire(c.Request.Context(), "sse:"+user.ID)
	if release == nil {
		// Retry-After 让客户端退避，否则立刻重试只会把闸门再挤一次。
		c.Header("Retry-After", "1")
		response.BackendError(c, http.StatusTooManyRequests, "too many concurrent streams ("+blockedBy+")")
		return
	}
	defer release()

	streamCtx := c.Request.Context()
	if timeout := ctrl.cfg.RequestTimeout(); timeout > 0 {
		var cancel context.CancelFunc
		streamCtx, cancel = context.WithTimeout(streamCtx, timeout)
		defer cancel()
	}

	ch, err := ctrl.uc.Stream(streamCtx, user.ID, ucReq)
	if err != nil {
		status, msg := mapCompletionPreStreamError(err)
		response.BackendError(c, status, msg)
		return
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	c.Writer.Header().Set("Cache-Control", "no-cache, no-transform")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return
	}

	keepalive := ctrl.cfg.KeepaliveOrDefault()
	ticker := time.NewTicker(keepalive)
	defer ticker.Stop()

	for {
		select {
		case <-streamCtx.Done():
			return
		case <-ticker.C:
			_, _ = c.Writer.Write([]byte(": keepalive\n\n"))
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if err := writeSSEFrame(c, ev); err != nil {
				return
			}
			flusher.Flush()
			if ev.Event == entity.SSEEventDone || ev.Event == entity.SSEEventError {
				return
			}
		}
	}
}

func writeSSEFrame(c *gin.Context, frame entity.SSEFrame) error {
	raw, err := json.Marshal(frame.Data)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", frame.Event, raw)
	return err
}

func mapCompletionPreStreamError(err error) (int, string) {
	switch {
	case errors.Is(err, assistant.ErrSSEDisabled):
		return http.StatusServiceUnavailable, "sse disabled"
	case errors.Is(err, assistant.ErrPromptEmpty):
		return http.StatusBadRequest, "prompt is required"
	case errors.Is(err, assistant.ErrPromptTooLarge):
		return http.StatusBadRequest, "prompt too large"
	case errors.Is(err, assistant.ErrRateLimited):
		return http.StatusTooManyRequests, "rate limit exceeded"
	case errors.Is(err, assistant.ErrConversationInvalid):
		return http.StatusBadRequest, "conversation not found or expired"
	case errors.Is(err, assistant.ErrProviderUnavailable):
		return http.StatusServiceUnavailable, "provider unavailable"
	default:
		return http.StatusInternalServerError, err.Error()
	}
}

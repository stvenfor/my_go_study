// handler.go 蓝牙设备域的 HTTP 层。
//
// 只做三件事：取会话身份、解析路径/JSON、把 service 错误翻成统一响应。
// 业务校验一律在 service，handler 不重复判一遍（否则两条路径会漂移）。
package device

import (
	"errors"
	"net/http"
	"time"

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

// Bind POST /api/v1/devices
func (h *handler) Bind(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	var body struct {
		SN              string `json:"sn" binding:"required"`
		Name            string `json:"name"`
		FirmwareVersion string `json:"firmware_version"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	out, err := h.svc.BindDevice(c.Request.Context(), user.ID, BindDeviceInput{
		SN:              body.SN,
		Name:            body.Name,
		FirmwareVersion: body.FirmwareVersion,
	})
	if err != nil {
		writeDeviceError(c, err)
		return
	}
	response.Success(c, out)
}

// List GET /api/v1/devices
func (h *handler) List(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	list, err := h.svc.ListDevices(c.Request.Context(), user.ID)
	if err != nil {
		writeDeviceError(c, err)
		return
	}
	response.Success(c, gin.H{"list": list})
}

// ReportTelemetry POST /api/v1/devices/{sn}/telemetry
//
// value 用 *float64：0 是合法读数（例如电流为 0），不能用零值判断「没传」。
// recorded_at 直接声明为 time.Time —— encoding/json 会按 RFC3339 解析，
// 格式不对就在绑定阶段拿 400，不用手工 parse。
func (h *handler) ReportTelemetry(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	var body struct {
		Items []struct {
			Metric      string    `json:"metric"`
			Value       *float64  `json:"value"`
			RecordedAt  time.Time `json:"recorded_at"`
			ClientMsgID string    `json:"client_msg_id"`
		} `json:"items" binding:"required"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	items := make([]TelemetryInput, 0, len(body.Items))
	for _, it := range body.Items {
		if it.Value == nil {
			response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误：value 缺失")
			return
		}
		items = append(items, TelemetryInput{
			Metric:      it.Metric,
			Value:       *it.Value,
			RecordedAt:  it.RecordedAt,
			ClientMsgID: it.ClientMsgID,
		})
	}
	out, err := h.svc.ReportTelemetry(c.Request.Context(), user.ID, c.Param("sn"), items)
	if err != nil {
		writeDeviceError(c, err)
		return
	}
	response.Success(c, out)
}

// Firmware GET /api/v1/devices/{sn}/firmware
func (h *handler) Firmware(c *gin.Context) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return
	}
	out, err := h.svc.Firmware(c.Request.Context(), user.ID, c.Param("sn"))
	if err != nil {
		writeDeviceError(c, err)
		return
	}
	response.Success(c, out)
}

// writeDeviceError 错误 → HTTP 码/业务码映射，口径与 wallet / points 等域一致。
func writeDeviceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrSNInvalid),
		errors.Is(err, ErrDeviceFieldInvalid),
		errors.Is(err, ErrTelemetryInvalid),
		errors.Is(err, ErrTelemetryEmpty),
		errors.Is(err, ErrTelemetryBatchTooLarge):
		// 校验类错误带具体原因（第几条、哪个字段），客户端面板能直接显示。
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
	case errors.Is(err, ErrDeviceNotFound):
		// 未绑定与不属于当前用户合并成 404：不给探测某 SN 是否存在的机会。
		response.Error(c, http.StatusNotFound, response.CodeNotFound, "设备不存在或未绑定")
	case errors.Is(err, ErrUserIDRequired):
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
	default:
		response.Error(c, http.StatusInternalServerError, response.CodeInternalError, "服务器内部错误")
	}
}

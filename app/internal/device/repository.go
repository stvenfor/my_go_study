// repository.go 蓝牙设备域的仓储契约与错误哨兵。
//
// 拆成接口而不是直接依赖 Postgres 实现：service 的校验 / 幂等语义要能脱离
// 数据库测试（本域测试用内存桩，跟 points / membership 同款），也方便后续
// 把遥测落库换成时序库而不用改 service。
package device

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrDeviceNotFound 设备未绑定到当前用户（也用于「别人的 SN」——不区分，
	// 避免用 404/403 的差异探测某 SN 是否存在于系统里）。
	ErrDeviceNotFound = errors.New("设备不存在或未绑定")
	// ErrSNInvalid 序列号格式不合法（空、超长、含非法字符）。
	ErrSNInvalid = errors.New("设备序列号非法")
	// ErrDeviceFieldInvalid name / firmware_version 超长或含非法字符。
	ErrDeviceFieldInvalid = errors.New("设备字段非法")
	// ErrTelemetryInvalid 单条遥测数据不合法（metric / value / 时间戳 / 幂等键）。
	ErrTelemetryInvalid = errors.New("遥测数据非法")
	// ErrTelemetryEmpty 空批次上报：多半是客户端组包 bug，显式报错比静默 0 条好。
	ErrTelemetryEmpty = errors.New("遥测批次为空")
	// ErrTelemetryBatchTooLarge 单次上报超上限。
	ErrTelemetryBatchTooLarge = errors.New("遥测批次超上限")
	// ErrUserIDRequired 缺会话身份（handler 已先挡一层，service 侧再兜住）。
	ErrUserIDRequired = errors.New("缺少用户身份")
)

// Repository 设备绑定与遥测的持久化契约。
type Repository interface {
	// UpsertDevice 绑定 / 更新设备，按 (user_id, device_sn) 冲突即更新，返回落库后的行。
	UpsertDevice(ctx context.Context, d *UserDevice) (*UserDevice, error)
	// ListDevicesByUser 当前用户全部设备，最新绑定在前。
	ListDevicesByUser(ctx context.Context, userID string) ([]UserDevice, error)
	// GetDevice 按用户 + SN 取绑定；未绑定时返回 (nil, nil)，由 service 转成业务错误。
	GetDevice(ctx context.Context, userID, deviceSN string) (*UserDevice, error)
	// InsertTelemetryBatch 批量写入遥测，重复的 (device_sn, client_msg_id) 直接跳过，
	// 返回**实际新增**条数（调用方据此算幂等命中数）；同时把设备 last_seen_at 推进到 seenAt。
	InsertTelemetryBatch(ctx context.Context, userID, deviceSN string, rows []TelemetryRow, seenAt time.Time) (int64, error)
}

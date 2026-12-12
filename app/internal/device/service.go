// service.go 蓝牙设备域的业务规则：绑定 / 列表 / 遥测上报 / 固件查询。
//
// 校验放在这里而不是 handler：批量上限、时间戳窗口这类规则跟「数据能不能进
// 库」是同一件事，gRPC 或定时补偿任务复用同一套写入时必须一起受约束。
package device

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// MaxDeviceSNLen 设备序列号上限，与表字段 TEXT 的实际使用口径对齐；
	// BLE 模组常见 SN 在 20~32 位，留一倍余量。
	MaxDeviceSNLen = 64
	// MaxDeviceNameLen 设备别名上限（用户可改）。
	MaxDeviceNameLen = 64
	// MaxFirmwareLen 固件版本串上限（形如 1.2.3 / v1.2.3-rc1+build）。
	MaxFirmwareLen = 64
	// MaxMetricLen 指标名上限（形如 temperature / battery.level）。
	MaxMetricLen = 64
	// MaxClientMsgIDLen 幂等键上限（客户端常用 UUID，36 位）。
	MaxClientMsgIDLen = 64
	// MaxTelemetryBatch 单次上报条数上限。
	// 客户端断网期间本地缓存，重连后一次性补传，200 条 ≈ 一批几十 KB；
	// 再大就容易撞上网关请求体上限与单事务时长，让客户端分包重传更稳。
	MaxTelemetryBatch = 200
	// TelemetryMaxAge 采样时间允许的最早值：超过 30 天的点视为时钟错误或积压数据。
	TelemetryMaxAge = 30 * 24 * time.Hour
	// TelemetryClockSkew 采样时间允许的超前量：设备时钟漂移常见，留 10 分钟。
	TelemetryClockSkew = 10 * time.Minute
)

var (
	// snPattern 允许字母数字开头，后接字母数字 / 下划线 / 连字符：挡住空格、
	// 中文、路径分隔符等——SN 会出现在 URL 路径里（/{sn}/telemetry）。
	snPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	// metricPattern 指标名允许点号与冒号分段（battery.level / ble:rssi）。
	metricPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
	// clientMsgIDPattern 幂等键同口径：只挡空白、控制字符与超长。
	clientMsgIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
	// firmwarePattern 版本串允许点号与常见的 + - 后缀。
	firmwarePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
)

// BindDeviceInput POST /api/v1/devices 入参。
type BindDeviceInput struct {
	SN              string
	Name            string
	FirmwareVersion string
}

// DeviceDTO 对外设备读模型。
//
// 不回传 user_id：会话已经确定归属，带上只会让客户端有机会把它当参数回传。
type DeviceDTO struct {
	SN              string  `json:"sn"`
	Name            string  `json:"name"`
	FirmwareVersion string  `json:"firmware_version"`
	LastSeenAt      *string `json:"last_seen_at"` // RFC3339；null = 从未上报
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
}

// TelemetryInput 单条遥测入参。
type TelemetryInput struct {
	Metric      string
	Value       float64
	RecordedAt  time.Time
	ClientMsgID string
}

// TelemetryReportResult 上报结果：新增 / 幂等命中。
type TelemetryReportResult struct {
	Accepted   int `json:"accepted"`
	Duplicated int `json:"duplicated"`
}

// FirmwareDTO 固件查询结果。
type FirmwareDTO struct {
	SN              string  `json:"sn"`
	FirmwareVersion string  `json:"firmware_version"`
	LastSeenAt      *string `json:"last_seen_at"`
}

// Service 蓝牙设备用例。
type Service struct {
	repo  Repository
	nowFn func() time.Time
}

// NewService 创建。
func NewService(repo Repository) *Service {
	return &Service{repo: repo, nowFn: time.Now}
}

// WithClock 测试用固定时钟。
func (s *Service) WithClock(now func() time.Time) *Service {
	s.nowFn = now
	return s
}

// BindDevice 绑定 / 更新设备（幂等：同 SN 重复绑定只更新 name 与固件版本）。
func (s *Service) BindDevice(ctx context.Context, userID string, in BindDeviceInput) (*DeviceDTO, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, ErrUserIDRequired
	}
	sn, err := normalizeSN(in.SN)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if utf8.RuneCountInString(name) > MaxDeviceNameLen {
		return nil, fmt.Errorf("%w: name 超过 %d 字符", ErrDeviceFieldInvalid, MaxDeviceNameLen)
	}
	fw := strings.TrimSpace(in.FirmwareVersion)
	if fw != "" && !firmwarePattern.MatchString(fw) {
		return nil, fmt.Errorf("%w: firmware_version 格式非法", ErrDeviceFieldInvalid)
	}
	row, err := s.repo.UpsertDevice(ctx, &UserDevice{
		UserID:          userID,
		DeviceSN:        sn,
		Name:            name,
		FirmwareVersion: fw,
	})
	if err != nil {
		return nil, err
	}
	if row == nil {
		// 仓储回读失败但不报错的极端情况：不返回半个对象给客户端。
		return nil, ErrDeviceNotFound
	}
	dto := toDeviceDTO(*row)
	return &dto, nil
}

// ListDevices 当前用户设备列表。
func (s *Service) ListDevices(ctx context.Context, userID string) ([]DeviceDTO, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, ErrUserIDRequired
	}
	rows, err := s.repo.ListDevicesByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]DeviceDTO, 0, len(rows))
	for _, row := range rows {
		out = append(out, toDeviceDTO(row))
	}
	return out, nil
}

// ReportTelemetry 批量上报。
//
// 先确认 SN 属于当前用户再落库：否则任何人拿到一个 SN 就能往别人的设备曲线里
// 写脏点，而曲线是固件排障的唯一依据。
func (s *Service) ReportTelemetry(
	ctx context.Context,
	userID, deviceSN string,
	items []TelemetryInput,
) (*TelemetryReportResult, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, ErrUserIDRequired
	}
	sn, err := normalizeSN(deviceSN)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrTelemetryEmpty
	}
	if len(items) > MaxTelemetryBatch {
		return nil, fmt.Errorf("%w: 单次最多 %d 条，本次 %d 条", ErrTelemetryBatchTooLarge, MaxTelemetryBatch, len(items))
	}

	now := s.nowFn()
	rows := make([]TelemetryRow, 0, len(items))
	var seenAt time.Time
	for i, it := range items {
		metric := strings.TrimSpace(it.Metric)
		if metric == "" || len(metric) > MaxMetricLen || !metricPattern.MatchString(metric) {
			return nil, fmt.Errorf("%w: 第 %d 条 metric 非法", ErrTelemetryInvalid, i+1)
		}
		// NaN / Inf 会污染后续聚合（AVG 变 NaN），必须在入口挡住。
		if math.IsNaN(it.Value) || math.IsInf(it.Value, 0) {
			return nil, fmt.Errorf("%w: 第 %d 条 value 非有限数", ErrTelemetryInvalid, i+1)
		}
		msgID := strings.TrimSpace(it.ClientMsgID)
		if msgID == "" || len(msgID) > MaxClientMsgIDLen || !clientMsgIDPattern.MatchString(msgID) {
			return nil, fmt.Errorf("%w: 第 %d 条 client_msg_id 非法", ErrTelemetryInvalid, i+1)
		}
		if it.RecordedAt.IsZero() {
			return nil, fmt.Errorf("%w: 第 %d 条 recorded_at 缺失", ErrTelemetryInvalid, i+1)
		}
		if it.RecordedAt.Before(now.Add(-TelemetryMaxAge)) {
			return nil, fmt.Errorf("%w: 第 %d 条 recorded_at 早于 %d 天前", ErrTelemetryInvalid, i+1, int(TelemetryMaxAge.Hours()/24))
		}
		if it.RecordedAt.After(now.Add(TelemetryClockSkew)) {
			return nil, fmt.Errorf("%w: 第 %d 条 recorded_at 超前于服务端时间", ErrTelemetryInvalid, i+1)
		}
		rows = append(rows, TelemetryRow{
			DeviceSN:    sn,
			Metric:      metric,
			Value:       it.Value,
			RecordedAt:  it.RecordedAt,
			ClientMsgID: msgID,
			CreatedAt:   now,
		})
		if it.RecordedAt.After(seenAt) {
			seenAt = it.RecordedAt
		}
	}

	dev, err := s.repo.GetDevice(ctx, userID, sn)
	if err != nil {
		return nil, err
	}
	if dev == nil {
		return nil, ErrDeviceNotFound
	}

	inserted, err := s.repo.InsertTelemetryBatch(ctx, userID, sn, rows, seenAt)
	if err != nil {
		return nil, err
	}
	// 幂等命中数 = 本批条数 - 实际新增数：重复上报同 client_msg_id 时 accepted
	// 归零、duplicated 全量，客户端可据此判断「是否已经落过」而不是重试。
	dup := len(rows) - int(inserted)
	if dup < 0 {
		dup = 0
	}
	return &TelemetryReportResult{Accepted: int(inserted), Duplicated: dup}, nil
}

// Firmware 固件版本 + 最近上报时间。
func (s *Service) Firmware(ctx context.Context, userID, deviceSN string) (*FirmwareDTO, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, ErrUserIDRequired
	}
	sn, err := normalizeSN(deviceSN)
	if err != nil {
		return nil, err
	}
	row, err := s.repo.GetDevice(ctx, userID, sn)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrDeviceNotFound
	}
	return &FirmwareDTO{
		SN:              row.DeviceSN,
		FirmwareVersion: row.FirmwareVersion,
		LastSeenAt:      formatTimePtr(row.LastSeenAt),
	}, nil
}

// normalizeSN 去空白 + 统一大写。
//
// 统一大写是为了让「绑定用 sn001、查询用 SN001」命中同一行：BLE 设备标签
// 大小写混写很常见，不做归一会绑出两条记录且遥测各算一半。
func normalizeSN(raw string) (string, error) {
	sn := strings.ToUpper(strings.TrimSpace(raw))
	if sn == "" {
		return "", fmt.Errorf("%w: 不能为空", ErrSNInvalid)
	}
	if len(sn) > MaxDeviceSNLen || !snPattern.MatchString(sn) {
		return "", fmt.Errorf("%w: 仅允许字母数字与 _-，长度 1~%d", ErrSNInvalid, MaxDeviceSNLen)
	}
	return sn, nil
}

func toDeviceDTO(row UserDevice) DeviceDTO {
	return DeviceDTO{
		SN:              row.DeviceSN,
		Name:            row.Name,
		FirmwareVersion: row.FirmwareVersion,
		LastSeenAt:      formatTimePtr(row.LastSeenAt),
		CreatedAt:       row.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:       row.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func formatTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

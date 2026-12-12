// repo_postgres.go 蓝牙设备域的 GORM 实现。
//
// 行结构体定义在本包而不是 model/entity：本域的表只有本域读写（不属于跨域
// 实体），跟 transliter / club / region 这些内容域的处置一致；也避免为了两张
// 私有表去动 model 模块的 entity 清单。
package device

import (
	"context"
	"errors"
	"time"

	"app/internal/txdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	UserDeviceTable      = "user_devices"
	DeviceTelemetryTable = "device_telemetry"
)

// UserDevice 绑定关系行（表 user_devices）。
type UserDevice struct {
	ID              int64      `json:"id" gorm:"column:id;primaryKey"`
	UserID          string     `json:"user_id" gorm:"column:user_id"`
	DeviceSN        string     `json:"device_sn" gorm:"column:device_sn"`
	Name            string     `json:"name" gorm:"column:name"`
	FirmwareVersion string     `json:"firmware_version" gorm:"column:firmware_version"`
	LastSeenAt      *time.Time `json:"last_seen_at" gorm:"column:last_seen_at"`
	CreatedAt       time.Time  `json:"created_at" gorm:"column:created_at"`
	UpdatedAt       time.Time  `json:"updated_at" gorm:"column:updated_at"`
}

func (UserDevice) TableName() string { return UserDeviceTable }

// TelemetryRow 单条遥测点（表 device_telemetry）。
type TelemetryRow struct {
	ID          int64     `json:"id" gorm:"column:id;primaryKey"`
	DeviceSN    string    `json:"device_sn" gorm:"column:device_sn"`
	Metric      string    `json:"metric" gorm:"column:metric"`
	Value       float64   `json:"value" gorm:"column:value"`
	RecordedAt  time.Time `json:"recorded_at" gorm:"column:recorded_at"`
	ClientMsgID string    `json:"client_msg_id" gorm:"column:client_msg_id"`
	CreatedAt   time.Time `json:"created_at" gorm:"column:created_at"`
}

func (TelemetryRow) TableName() string { return DeviceTelemetryTable }

// PostgresRepository 设备 Postgres 实现。
type PostgresRepository struct {
	db *gorm.DB
}

// NewPostgresRepository 创建。
func NewPostgresRepository(db *gorm.DB) *PostgresRepository {
	return &PostgresRepository{db: db}
}

var _ Repository = (*PostgresRepository)(nil)

// UpsertDevice 绑定 / 更新设备。
//
// name 与 firmware_version 用 NULLIF 保留旧值：客户端有时只补传 SN（例如首次
// 配网后还没读到固件版本），直接覆盖会把已登记的固件版本清成空串，后续
// /firmware 就查不出来了。
func (r *PostgresRepository) UpsertDevice(ctx context.Context, d *UserDevice) (*UserDevice, error) {
	now := time.Now()
	row := UserDevice{
		UserID:          d.UserID,
		DeviceSN:        d.DeviceSN,
		Name:            d.Name,
		FirmwareVersion: d.FirmwareVersion,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	err := txdb.DB(ctx, r.db).WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}, {Name: "device_sn"}},
		DoUpdates: clause.Assignments(map[string]any{
			"name":             gorm.Expr("COALESCE(NULLIF(EXCLUDED.name, ''), user_devices.name)"),
			"firmware_version": gorm.Expr("COALESCE(NULLIF(EXCLUDED.firmware_version, ''), user_devices.firmware_version)"),
			"updated_at":       now,
		}),
	}).Create(&row).Error
	if err != nil {
		return nil, err
	}
	// 冲突分支不会回填自增 id / created_at，统一回读一次拿权威行。
	return r.GetDevice(ctx, d.UserID, d.DeviceSN)
}

func (r *PostgresRepository) ListDevicesByUser(ctx context.Context, userID string) ([]UserDevice, error) {
	var rows []UserDevice
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("user_id = ?", userID).
		Order("created_at DESC, id DESC").
		Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) GetDevice(ctx context.Context, userID, deviceSN string) (*UserDevice, error) {
	var row UserDevice
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("user_id = ? AND device_sn = ?", userID, deviceSN).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// InsertTelemetryBatch 批量写遥测 + 推进 last_seen_at。
//
// 两件事同事务：否则「点写进去了但 last_seen_at 没动」会让 /firmware 显示的
// 上线时间停在旧值。幂等靠唯一索引 (device_sn, client_msg_id) 做 DoNothing，
// RowsAffected 就是真正新增的条数——不靠先 SELECT 再 INSERT，那在重连并发
// 重传时必然打穿。
func (r *PostgresRepository) InsertTelemetryBatch(
	ctx context.Context,
	userID, deviceSN string,
	rows []TelemetryRow,
	seenAt time.Time,
) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	var inserted int64
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "device_sn"}, {Name: "client_msg_id"}},
			DoNothing: true,
		}).Create(&rows)
		if res.Error != nil {
			return res.Error
		}
		inserted = res.RowsAffected
		// GREATEST 保证 last_seen_at 只前进不回退（补传的旧数据不覆盖较新的上线时间）。
		return tx.Model(&UserDevice{}).
			Where("user_id = ? AND device_sn = ?", userID, deviceSN).
			Updates(map[string]any{
				"last_seen_at": gorm.Expr("GREATEST(COALESCE(last_seen_at, ?), ?)", seenAt, seenAt),
				"updated_at":   time.Now(),
			}).Error
	})
	return inserted, err
}

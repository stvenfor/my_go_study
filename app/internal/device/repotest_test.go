package device

import (
	"context"
	"sync"
	"time"
)

// memRepo device.Repository 的内存桩：幂等语义按真实唯一键
// ((user_id, device_sn) / (device_sn, client_msg_id)) 实现，让 service 的
// 幂等 / 上限 / 归属校验能在无数据库环境下被验证。
type memRepo struct {
	mu      sync.Mutex
	devices map[string]UserDevice // userID|sn
	seen    map[string]struct{}   // sn|client_msg_id
	rows    []TelemetryRow
	seq     int64
	// getErr / upsertErr 让用例能模拟仓储故障（handler 应回 500）。
	getErr    error
	upsertErr error
	insertErr error
}

func newMemRepo() *memRepo {
	return &memRepo{
		devices: map[string]UserDevice{},
		seen:    map[string]struct{}{},
	}
}

func devKey(userID, sn string) string { return userID + "|" + sn }
func msgKey(sn, msgID string) string  { return sn + "|" + msgID }

func (m *memRepo) UpsertDevice(_ context.Context, d *UserDevice) (*UserDevice, error) {
	if m.upsertErr != nil {
		return nil, m.upsertErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k := devKey(d.UserID, d.DeviceSN)
	now := d.UpdatedAt
	row, ok := m.devices[k]
	if !ok {
		m.seq++
		row = UserDevice{
			ID:        m.seq,
			UserID:    d.UserID,
			DeviceSN:  d.DeviceSN,
			CreatedAt: now,
		}
	}
	if d.Name != "" {
		row.Name = d.Name
	}
	if d.FirmwareVersion != "" {
		row.FirmwareVersion = d.FirmwareVersion
	}
	row.UpdatedAt = now
	m.devices[k] = row
	cp := row
	return &cp, nil
}

func (m *memRepo) ListDevicesByUser(_ context.Context, userID string) ([]UserDevice, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []UserDevice
	for _, row := range m.devices {
		if row.UserID == userID {
			out = append(out, row)
		}
	}
	return out, nil
}

func (m *memRepo) GetDevice(_ context.Context, userID, sn string) (*UserDevice, error) {
	if m.getErr != nil {
		return nil, m.getErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.devices[devKey(userID, sn)]
	if !ok {
		return nil, nil
	}
	cp := row
	return &cp, nil
}

func (m *memRepo) InsertTelemetryBatch(_ context.Context, userID, sn string, rows []TelemetryRow, seenAt time.Time) (int64, error) {
	if m.insertErr != nil {
		return 0, m.insertErr
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var inserted int64
	for _, row := range rows {
		if _, ok := m.seen[msgKey(sn, row.ClientMsgID)]; ok {
			continue
		}
		m.seen[msgKey(sn, row.ClientMsgID)] = struct{}{}
		m.rows = append(m.rows, row)
		inserted++
	}
	if k := devKey(userID, sn); m.devices[k].DeviceSN == sn {
		dev := m.devices[k]
		if dev.LastSeenAt == nil || seenAt.After(*dev.LastSeenAt) {
			t := seenAt
			dev.LastSeenAt = &t
			m.devices[k] = dev
		}
	}
	return inserted, nil
}

// telemetryCount 测试断言用：库里实际点数。
func (m *memRepo) telemetryCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

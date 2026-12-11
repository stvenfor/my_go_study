// Package outbox 通用事务 outbox：业务事务内落事件，relay 异步投递到 MQ。
//
// 解决的问题：先提交 DB、再直接 publish MQ，中间崩溃/连接断开/confirm 失败就永久
// 丢事件（例：支付已核销但用户永远收不到通知）。写路径把事件与业务写在**同一事务**，
// 提交成功即事件必达；投递语义至少一次，消费侧按 task_id 幂等去重。
//
// 与 app/internal/transaction 的 search_outbox 是同一套模式的不同落点：
// 那个面向 ES 文档，这个面向 MQ 消息，因此单独一张表、单独一个 relay。
package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"app/internal/txdb"
	"gorm.io/gorm"
)

// 状态机取值，与 migrations/20261211130000_event_outbox.up.sql 的 CHECK 一致。
const (
	statusPending    = "pending"
	statusProcessing = "processing"
	statusDone       = "done"
	statusDead       = "dead"
)

// Event 一条待投递事件。Type 与队列信封的 type 一致（如 realtime:push_notify），
// relay 据此路由到对应队列；Payload 是信封 payload 的原始 JSON。
type Event struct {
	Aggregate string
	Type      string
	Payload   json.RawMessage
}

// ClaimedEvent 已认领的事件（带 outbox 主键）。
type ClaimedEvent struct {
	ID int64
	Event
}

// TaskID 该事件的幂等任务 ID。
//
// 必须由 outbox 主键派生：relay 可能在「发布成功、标记 done 前」崩溃并重发，
// 只有 task_id 稳定，消费侧的去重（mq:dedup:*）才能把重复投递吃掉。
func (e ClaimedEvent) TaskID() string { return fmt.Sprintf("outbox-%d", e.ID) }

// Publisher 投递端口。MQ 适配器见 app/internal/repository/queue。
type Publisher interface {
	Publish(ctx context.Context, ev ClaimedEvent) error
}

// Writer outbox 写入侧。
type Writer struct {
	db *gorm.DB
}

// NewWriter 创建写入器；db 为 nil 时 Enqueue 直接返回错误（装配期应保证非 nil）。
func NewWriter(db *gorm.DB) *Writer { return &Writer{db: db} }

// outboxRow event_outbox 表映射。
type outboxRow struct {
	ID            int64     `gorm:"primaryKey"`
	Aggregate     string    `gorm:"column:aggregate"`
	EventType     string    `gorm:"column:event_type"`
	Payload       string    `gorm:"column:payload;type:jsonb"`
	Status        string    `gorm:"column:status"`
	Attempts      int       `gorm:"column:attempts"`
	NextAttemptAt time.Time `gorm:"column:next_attempt_at"`
	LastError     *string   `gorm:"column:last_error"`
	CreatedAt     time.Time `gorm:"column:created_at"`
	UpdatedAt     time.Time `gorm:"column:updated_at"`
}

func (outboxRow) TableName() string { return "event_outbox" }

// Enqueue 在调用方事务内写入事件。
//
// 用 txdb.DB 取事务句柄：调用方只要用 txdb.Begin 包住业务写，这里自动跟着回滚；
// 没有事务时退回默认连接（等价于「单独一条 insert」，不推荐，但不会静默丢弃）。
func (w *Writer) Enqueue(ctx context.Context, events ...Event) error {
	if len(events) == 0 {
		return nil
	}
	if w == nil || w.db == nil {
		return fmt.Errorf("outbox writer not initialised")
	}
	db := txdb.DB(ctx, w.db).WithContext(ctx)
	now := time.Now().UTC()
	for _, ev := range events {
		ev.Type = strings.TrimSpace(ev.Type)
		if ev.Type == "" {
			return fmt.Errorf("outbox event type is empty")
		}
		payload := ev.Payload
		if len(payload) == 0 {
			payload = json.RawMessage(`{}`)
		}
		if !json.Valid(payload) {
			return fmt.Errorf("outbox payload for %s is not valid json", ev.Type)
		}
		row := outboxRow{
			Aggregate:     ev.Aggregate,
			EventType:     ev.Type,
			Payload:       string(payload),
			Status:        statusPending,
			NextAttemptAt: now,
		}
		if err := db.Create(&row).Error; err != nil {
			return fmt.Errorf("insert event_outbox(%s): %w", ev.Type, err)
		}
	}
	return nil
}

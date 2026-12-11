// search_outbox.go 搜索索引 outbox 的写入侧（与业务写同事务）。
//
// 设计：PG 提交 ⇔ 事件落库，二者原子；relay（outbox_relay.go）异步批量推 ES。
// 投递语义为「至少一次」，ES 文档按主键幂等，重复投递安全。
package transaction

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
	"model/entity"
)

const (
	// SearchOutboxAggregateTransaction 交易搜索的聚合名。
	SearchOutboxAggregateTransaction = "transaction"
)

const (
	outboxStatusPending    = "pending"
	outboxStatusProcessing = "processing"
	outboxStatusDone       = "done"
	outboxStatusDead       = "dead"
)

// searchOutboxRow search_outbox 表映射（见 migrations/20261211121000_search_outbox.up.sql）。
type searchOutboxRow struct {
	ID            int64     `gorm:"primaryKey"`
	Aggregate     string    `gorm:"column:aggregate"`
	EntityID      int64     `gorm:"column:entity_id"`
	UserID        string    `gorm:"column:user_id"`
	Op            string    `gorm:"column:op"`
	Payload       *string   `gorm:"column:payload;type:jsonb"`
	Status        string    `gorm:"column:status"`
	Attempts      int       `gorm:"column:attempts"`
	NextAttemptAt time.Time `gorm:"column:next_attempt_at"`
	LastError     *string   `gorm:"column:last_error"`
	CreatedAt     time.Time `gorm:"column:created_at"`
	UpdatedAt     time.Time `gorm:"column:updated_at"`
}

func (searchOutboxRow) TableName() string { return "search_outbox" }

// enqueueSearchIndex 写一条 index 事件（文档快照进 payload）。
func enqueueSearchIndex(tx *gorm.DB, item *entity.Transaction) error {
	if item == nil {
		return nil
	}
	doc, err := json.Marshal(SearchDocument(item))
	if err != nil {
		return err
	}
	userID := ""
	if item.UserID != nil {
		userID = *item.UserID
	}
	payload := string(doc)
	return tx.Create(&searchOutboxRow{
		Aggregate:     SearchOutboxAggregateTransaction,
		EntityID:      item.ID,
		UserID:        userID,
		Op:            BulkOpIndex,
		Payload:       &payload,
		Status:        outboxStatusPending,
		NextAttemptAt: time.Now().UTC(),
	}).Error
}

// enqueueSearchDelete 写一条 delete 事件（payload 为空）。
func enqueueSearchDelete(tx *gorm.DB, id int64, userID string) error {
	return tx.Create(&searchOutboxRow{
		Aggregate:     SearchOutboxAggregateTransaction,
		EntityID:      id,
		UserID:        userID,
		Op:            BulkOpDelete,
		Status:        outboxStatusPending,
		NextAttemptAt: time.Now().UTC(),
	}).Error
}

//go:build integration

// outbox_relay_integration_test.go search_outbox + relay 的真库用例。
//
// 默认跳过；必须指向**一次性 scratch 库**（会建/清 search_outbox 表）：
//
//	OUTBOX_IT_DATABASE_URL='host=localhost user=postgres password=postgres dbname=outbox_it port=5432 sslmode=disable' \
//	  go -C app test -tags=integration ./internal/transaction -run OutboxRelay -count=1
package transaction

import (
	"context"
	"os"
	"testing"
	"time"

	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model/entity"
)

type recordingStore struct {
	actions []BulkAction
	err     error
}

func (r *recordingStore) Index(context.Context, *entity.Transaction) error { return nil }
func (r *recordingStore) Delete(context.Context, int64) error              { return nil }
func (r *recordingStore) SearchPage(context.Context, SearchQuery) (*SearchResult, error) {
	return &SearchResult{}, nil
}
func (r *recordingStore) Bulk(_ context.Context, actions []BulkAction) error {
	r.actions = append(r.actions, actions...)
	return r.err
}

const outboxTestDDL = `
CREATE TABLE IF NOT EXISTS search_outbox (
    id              bigserial   PRIMARY KEY,
    aggregate       text        NOT NULL,
    entity_id       bigint      NOT NULL,
    user_id         text        NOT NULL DEFAULT '',
    op              text        NOT NULL CHECK (op IN ('index', 'delete')),
    payload         jsonb,
    status          text        NOT NULL DEFAULT 'pending'
                                CHECK (status IN ('pending', 'processing', 'done', 'dead')),
    attempts        integer     NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error      text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
)`

func TestOutboxRelayIntegration(t *testing.T) {
	dsn := os.Getenv("OUTBOX_IT_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 OUTBOX_IT_DATABASE_URL，跳过 outbox relay 集成测试")
	}
	db, err := gorm.Open(gormpostgres.New(gormpostgres.Config{DSN: dsn}), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接数据库失败: %v", err)
	}
	if err := db.Exec(outboxTestDDL).Error; err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	uid := "it-outbox"
	if err := db.Exec("DELETE FROM search_outbox WHERE user_id = ?", uid).Error; err != nil {
		t.Fatalf("清理旧数据失败: %v", err)
	}
	ctx := context.Background()

	// 1) index 事件 → 批量投递成功 → done。
	item := &entity.Transaction{ID: 9001, UserID: &uid, Type: "expense", Category: "餐饮", Amount: 12.5, Date: "2026-09-28"}
	if err := db.Transaction(func(tx *gorm.DB) error { return enqueueSearchIndex(tx, item) }); err != nil {
		t.Fatalf("写 outbox 失败: %v", err)
	}
	store := &recordingStore{}
	relay := NewOutboxRelay(db, store, nil)
	n, err := relay.Drain(ctx)
	if err != nil || n != 1 {
		t.Fatalf("Drain n=%d err=%v", n, err)
	}
	if len(store.actions) != 1 || store.actions[0].ID != 9001 || store.actions[0].Op != BulkOpIndex {
		t.Fatalf("actions=%+v", store.actions)
	}
	var done int64
	db.Model(&searchOutboxRow{}).Where("user_id = ? AND status = ?", uid, outboxStatusDone).Count(&done)
	if done != 1 {
		t.Fatalf("done=%d", done)
	}

	// 2) delete 事件 + 投递失败 → pending 且 attempts=1，next_attempt_at 后移。
	if err := db.Transaction(func(tx *gorm.DB) error { return enqueueSearchDelete(tx, 9001, uid) }); err != nil {
		t.Fatalf("写 delete outbox 失败: %v", err)
	}
	failing := &recordingStore{err: context.DeadlineExceeded}
	if _, err := NewOutboxRelay(db, failing, nil).Drain(ctx); err == nil {
		t.Fatal("投递失败应返回 error")
	}
	var row searchOutboxRow
	if err := db.Where("user_id = ? AND op = ?", uid, BulkOpDelete).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Status != outboxStatusPending || row.Attempts != 1 || row.LastError == nil {
		t.Fatalf("row=%+v", row)
	}
	if !row.NextAttemptAt.After(time.Now()) {
		t.Fatalf("next_attempt_at 未后移: %v", row.NextAttemptAt)
	}

	// 3) 超过 maxAttempts → dead，不再重投。
	deadRelay := NewOutboxRelay(db, failing, nil)
	deadRelay.maxAttempts = 1
	// 把 next_attempt_at 拨回现在，确保本轮可认领。
	db.Exec("UPDATE search_outbox SET next_attempt_at = now() WHERE user_id = ? AND status = 'pending'", uid)
	if _, err := deadRelay.Drain(ctx); err == nil {
		t.Fatal("投递失败应返回 error")
	}
	var dead int64
	db.Model(&searchOutboxRow{}).Where("user_id = ? AND status = ?", uid, outboxStatusDead).Count(&dead)
	if dead != 1 {
		t.Fatalf("dead=%d", dead)
	}
}

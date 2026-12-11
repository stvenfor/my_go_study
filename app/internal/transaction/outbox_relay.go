// outbox_relay.go 搜索索引 outbox 的投递侧。
//
// 循环：认领一批 pending（或超时未完成的 processing）→ 批量推 ES → 标记 done；
// 失败按指数退避重投，超过 maxAttempts 置 dead 留人工排查，不再阻塞队列。
package transaction

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"common/metrics"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

const (
	defaultRelayInterval    = 2 * time.Second
	defaultRelayBatch       = 200
	defaultRelayMaxAttempts = 8
	// relayProcessingLease processing 行超过该时长视为 relay 崩溃，可被重新认领。
	relayProcessingLeaseSQL = "5 minutes"
)

// OutboxRelay 把 search_outbox 批量同步到 ES。
type OutboxRelay struct {
	db          *gorm.DB
	store       SearchStore
	log         *zap.Logger
	interval    time.Duration
	batch       int
	maxAttempts int
}

// NewOutboxRelay 创建 relay；store 为 nil 时 Run 直接返回。
func NewOutboxRelay(db *gorm.DB, store SearchStore, log *zap.Logger) *OutboxRelay {
	return &OutboxRelay{
		db:          db,
		store:       store,
		log:         log,
		interval:    defaultRelayInterval,
		batch:       defaultRelayBatch,
		maxAttempts: defaultRelayMaxAttempts,
	}
}

// Run 阻塞循环，ctx 取消即退出（API/worker 进程生命周期）。
func (r *OutboxRelay) Run(ctx context.Context) {
	if r == nil || r.db == nil || r.store == nil {
		return
	}
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		if _, err := r.Drain(ctx); err != nil && ctx.Err() == nil && r.log != nil {
			r.log.Warn("搜索 outbox 投递失败（下轮重试）", zap.Error(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type claimedOutboxRow struct {
	ID       int64
	EntityID int64
	Op       string
	Payload  *string
	Attempts int
}

const claimOutboxSQL = `
UPDATE search_outbox
SET    status = 'processing', updated_at = now()
WHERE  id IN (
    SELECT id
    FROM   search_outbox
    WHERE  aggregate = ?
      AND  ( (status = 'pending' AND next_attempt_at <= now())
          OR (status = 'processing' AND updated_at < now() - interval '` + relayProcessingLeaseSQL + `') )
    ORDER BY id
    LIMIT ?
    FOR UPDATE SKIP LOCKED
)
RETURNING id, entity_id, op, payload, attempts`

// Drain 处理一批，返回成功投递条数。
func (r *OutboxRelay) Drain(ctx context.Context) (int, error) {
	if r == nil || r.db == nil || r.store == nil {
		return 0, nil
	}

	claimed, err := r.claim(ctx)
	if err != nil {
		return 0, err
	}
	if len(claimed) == 0 {
		return 0, nil
	}

	actions := make([]BulkAction, 0, len(claimed))
	ids := make([]int64, 0, len(claimed))
	attempted := make([]claimedOutboxRow, 0, len(claimed))
	for _, row := range claimed {
		if row.Op == BulkOpDelete {
			actions = append(actions, BulkAction{Op: BulkOpDelete, ID: row.EntityID})
			ids = append(ids, row.ID)
			attempted = append(attempted, row)
			continue
		}
		var doc map[string]any
		if row.Payload == nil || json.Unmarshal([]byte(*row.Payload), &doc) != nil || doc == nil {
			r.markDead(ctx, row.ID, "payload 非法（非 JSON 对象）")
			continue
		}
		actions = append(actions, BulkAction{Op: BulkOpIndex, ID: row.EntityID, Doc: doc})
		ids = append(ids, row.ID)
		attempted = append(attempted, row)
	}

	if len(actions) == 0 {
		return 0, nil
	}

	if err := r.store.Bulk(ctx, actions); err != nil {
		r.markFailed(ctx, attempted, err)
		return 0, fmt.Errorf("bulk %d 条失败: %w", len(actions), err)
	}

	if err := r.db.WithContext(ctx).
		Exec("UPDATE search_outbox SET status = ?, updated_at = now(), last_error = NULL WHERE id IN ?",
			outboxStatusDone, ids).Error; err != nil {
		return 0, fmt.Errorf("标记 outbox done 失败: %w", err)
	}
	metrics.ESOutboxRelayTotal.WithLabelValues("processed").Add(float64(len(ids)))
	return len(ids), nil
}

func (r *OutboxRelay) claim(ctx context.Context) ([]claimedOutboxRow, error) {
	rows, err := r.db.WithContext(ctx).Raw(claimOutboxSQL, SearchOutboxAggregateTransaction, r.batch).Rows()
	if err != nil {
		return nil, fmt.Errorf("认领 outbox 失败: %w", err)
	}
	defer rows.Close()

	var out []claimedOutboxRow
	for rows.Next() {
		var row claimedOutboxRow
		if err := rows.Scan(&row.ID, &row.EntityID, &row.Op, &row.Payload, &row.Attempts); err != nil {
			return nil, fmt.Errorf("扫描 outbox 失败: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *OutboxRelay) markFailed(ctx context.Context, claimed []claimedOutboxRow, cause error) {
	msg := cause.Error()
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	failed, dead := 0, 0
	for _, row := range claimed {
		attempts := row.Attempts + 1
		status := outboxStatusPending
		if attempts >= r.maxAttempts {
			status = outboxStatusDead
			dead++
		} else {
			failed++
		}
		err := r.db.WithContext(ctx).Exec(`
UPDATE search_outbox
SET    status = ?, attempts = ?, next_attempt_at = ?, last_error = ?, updated_at = now()
WHERE  id = ?`, status, attempts, time.Now().UTC().Add(relayBackoff(attempts)), msg, row.ID).Error
		if err != nil && r.log != nil {
			r.log.Warn("更新 outbox 失败状态出错", zap.Int64("id", row.ID), zap.Error(err))
		}
	}
	metrics.ESOutboxRelayTotal.WithLabelValues("failed").Add(float64(failed))
	metrics.ESOutboxRelayTotal.WithLabelValues("dead").Add(float64(dead))
	if r.log != nil {
		r.log.Warn("搜索 outbox 投递失败",
			zap.Int("failed", failed), zap.Int("dead", dead), zap.String("cause", msg))
	}
}

func (r *OutboxRelay) markDead(ctx context.Context, id int64, reason string) {
	if err := r.db.WithContext(ctx).
		Exec("UPDATE search_outbox SET status = ?, last_error = ?, updated_at = now() WHERE id = ?",
			outboxStatusDead, reason, id).Error; err != nil {
		if r.log != nil {
			r.log.Warn("标记 outbox dead 失败", zap.Int64("id", id), zap.Error(err))
		}
		return
	}
	metrics.ESOutboxRelayTotal.WithLabelValues("dead").Inc()
}

// relayBackoff 1s, 2s, 4s … 封顶 5 分钟。
func relayBackoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := time.Second << uint(attempts-1)
	if d > 5*time.Minute {
		d = 5 * time.Minute
	}
	return d
}

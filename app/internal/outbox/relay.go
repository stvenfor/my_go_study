// relay.go 事务 outbox 的投递侧。
//
// 循环：认领一批 pending（或超时未完成的 processing）→ 逐条 publish 到 MQ → 标记 done；
// 失败按指数退避重投，超过 maxAttempts 置 dead 留人工排查，不再阻塞队列。
//
// 逐条而不是批量：MQ 没有批量发布原语，且逐条能保证同一聚合的事件按 id 顺序投递；
// 一条失败不影响同批其它事件的进度（各自 markFailed）。
package outbox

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

// Relay 把 event_outbox 投递到 MQ（经 Publisher 端口）。
type Relay struct {
	db          *gorm.DB
	publisher   Publisher
	log         *zap.Logger
	interval    time.Duration
	batch       int
	maxAttempts int
}

// NewRelay 创建 relay；db / publisher 为 nil 时 Run 直接返回。
func NewRelay(db *gorm.DB, publisher Publisher, log *zap.Logger) *Relay {
	if log == nil {
		log = zap.NewNop()
	}
	return &Relay{
		db:          db,
		publisher:   publisher,
		log:         log,
		interval:    defaultRelayInterval,
		batch:       defaultRelayBatch,
		maxAttempts: defaultRelayMaxAttempts,
	}
}

// Run 阻塞循环，ctx 取消即退出（worker 进程生命周期）。
func (r *Relay) Run(ctx context.Context) {
	if r == nil || r.db == nil || r.publisher == nil {
		return
	}
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		if _, err := r.Drain(ctx); err != nil && ctx.Err() == nil {
			r.log.Warn("事务 outbox 投递失败（下轮重试）", zap.Error(err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type claimedOutboxRow struct {
	ID        int64
	EventType string
	Payload   *string
	Attempts  int
}

const claimOutboxSQL = `
UPDATE event_outbox
SET    status = 'processing', updated_at = now()
WHERE  id IN (
    SELECT id
    FROM   event_outbox
    WHERE  ( (status = 'pending' AND next_attempt_at <= now())
          OR (status = 'processing' AND updated_at < now() - interval '` + relayProcessingLeaseSQL + `') )
    ORDER BY id
    LIMIT ?
    FOR UPDATE SKIP LOCKED
)
RETURNING id, event_type, payload, attempts`

// Drain 处理一批，返回成功投递条数。
func (r *Relay) Drain(ctx context.Context) (int, error) {
	if r == nil || r.db == nil || r.publisher == nil {
		return 0, nil
	}
	claimed, err := r.claim(ctx)
	if err != nil {
		return 0, err
	}
	if len(claimed) == 0 {
		return 0, nil
	}

	published := 0
	var firstErr error
	for _, row := range claimed {
		ev := ClaimedEvent{ID: row.ID, Event: Event{Type: row.EventType}}
		if row.Payload != nil && *row.Payload != "" {
			ev.Payload = json.RawMessage(*row.Payload)
		}
		if err := r.publisher.Publish(ctx, ev); err != nil {
			r.markFailed(ctx, row, err)
			if firstErr == nil {
				firstErr = fmt.Errorf("publish outbox %d (%s): %w", row.ID, row.EventType, err)
			}
			continue
		}
		if err := r.markDone(ctx, row.ID); err != nil && firstErr == nil {
			firstErr = err
		}
		published++
	}
	metrics.MQOutboxRelayTotal.WithLabelValues("processed").Add(float64(published))
	return published, firstErr
}

func (r *Relay) claim(ctx context.Context) ([]claimedOutboxRow, error) {
	rows, err := r.db.WithContext(ctx).Raw(claimOutboxSQL, r.batch).Rows()
	if err != nil {
		return nil, fmt.Errorf("认领 outbox 失败: %w", err)
	}
	defer rows.Close()

	var out []claimedOutboxRow
	for rows.Next() {
		var row claimedOutboxRow
		if err := rows.Scan(&row.ID, &row.EventType, &row.Payload, &row.Attempts); err != nil {
			return nil, fmt.Errorf("扫描 outbox 失败: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *Relay) markDone(ctx context.Context, id int64) error {
	if err := r.db.WithContext(ctx).
		Exec("UPDATE event_outbox SET status = ?, updated_at = now(), last_error = NULL WHERE id = ?",
			statusDone, id).Error; err != nil {
		return fmt.Errorf("标记 outbox done 失败: %w", err)
	}
	return nil
}

// markFailed 记一次失败：未超限回 pending（指数退避），超限置 dead。
//
// 注意这里不改变已发布成功的事实——publish 返回 error 才走到这里，
// 但 MQ 侧仍可能是「实际投递成功、confirm 丢失」的重复投递，由消费侧幂等兜住。
func (r *Relay) markFailed(ctx context.Context, row claimedOutboxRow, cause error) {
	msg := cause.Error()
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	attempts := row.Attempts + 1
	status := statusPending
	result := "failed"
	if attempts >= r.maxAttempts {
		status = statusDead
		result = "dead"
	}
	if err := r.db.WithContext(ctx).Exec(`
UPDATE event_outbox
SET    status = ?, attempts = ?, next_attempt_at = ?, last_error = ?, updated_at = now()
WHERE  id = ?`, status, attempts, time.Now().UTC().Add(relayBackoff(attempts)), msg, row.ID).Error; err != nil {
		r.log.Warn("更新 outbox 失败状态出错", zap.Int64("id", row.ID), zap.Error(err))
	}
	metrics.MQOutboxRelayTotal.WithLabelValues(result).Inc()
	r.log.Warn("事务 outbox 投递失败",
		zap.Int64("id", row.ID),
		zap.String("type", row.EventType),
		zap.Int("attempts", attempts),
		zap.String("status", status),
		zap.String("cause", msg),
	)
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

// handler_dedup_task_test.go 消费幂等（mq:dedup:*）的行为锁定。
package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// fakeDedup 记录 Claim/Release 调用，替代 Redis。
type fakeDedup struct {
	claimOK    bool
	claimErr   error
	releaseErr error

	claims   int
	releases int
	lastKey  string
	lastTTL  time.Duration
}

func (f *fakeDedup) Claim(_ context.Context, key string, ttl time.Duration) (bool, error) {
	f.claims++
	f.lastKey = key
	f.lastTTL = ttl
	return f.claimOK, f.claimErr
}

func (f *fakeDedup) Release(_ context.Context, key string) error {
	f.releases++
	f.lastKey = key
	return f.releaseErr
}

const smsEnvelope = `{"type":"sms:send","task_id":"t1","payload":{"phone":"13800000000","message":"code"}}`

// 重复投递（幂等键已被占用）必须 ACK 掉，且不执行业务逻辑。
func TestDispatchSkipsDuplicateTask(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	d := &fakeDedup{claimOK: false}
	h := &Handler{log: zap.New(core), dedup: d, dedupTTL: 24 * time.Hour}

	if err := h.Dispatch(context.Background(), []byte(smsEnvelope)); err != nil {
		t.Fatalf("重复任务应 ACK（返回 nil），got %v", err)
	}
	if d.claims != 1 {
		t.Fatalf("claims=%d, want 1", d.claims)
	}
	if d.lastKey != "mq:dedup:sms:send:t1" {
		t.Fatalf("幂等键=%q", d.lastKey)
	}
	if d.releases != 0 {
		t.Fatalf("成功/重复路径不应释放键，releases=%d", d.releases)
	}
	// 占位 SMS 分支会在真正执行时打 Warn；重复跳过时不应看到它。
	if logs.FilterMessage(smsPlaceholderMsg).Len() != 0 {
		t.Fatalf("重复任务不应执行业务逻辑: %+v", logs.All())
	}
}

// 首次执行成功后保留幂等键（TTL 内继续挡重复）。
func TestDispatchKeepsDedupKeyOnSuccess(t *testing.T) {
	core, _ := observer.New(zap.InfoLevel)
	d := &fakeDedup{claimOK: true}
	h := &Handler{log: zap.New(core), dedup: d, dedupTTL: 12 * time.Hour}

	if err := h.Dispatch(context.Background(), []byte(smsEnvelope)); err != nil {
		t.Fatalf("dispatch err=%v", err)
	}
	if d.releases != 0 {
		t.Fatalf("成功路径不得释放幂等键，releases=%d", d.releases)
	}
	if d.lastTTL != 12*time.Hour {
		t.Fatalf("TTL=%s，应取配置值", d.lastTTL)
	}
}

// 执行失败必须回滚幂等键，否则重投会被自己挡成永久丢失。
func TestDispatchReleasesDedupKeyOnFailure(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	d := &fakeDedup{claimOK: true}
	h := &Handler{log: zap.New(core), dedup: d, dedupTTL: time.Hour}

	bad := `{"type":"nope:task","task_id":"t2","payload":{}}`
	if err := h.Dispatch(context.Background(), []byte(bad)); err == nil {
		t.Fatal("未知任务类型必须返回 error（交重试/死信）")
	}
	if d.releases != 1 {
		t.Fatalf("失败后应释放幂等键，releases=%d", d.releases)
	}
	if d.lastKey != "mq:dedup:nope:task:t2" {
		t.Fatalf("释放的键=%q", d.lastKey)
	}
	if logs.FilterMessage("重复任务已跳过（幂等键命中）").Len() != 0 {
		t.Fatalf("不应误判为重复: %+v", logs.All())
	}
}

// Redis 故障时 fail-open：不能把整条任务链卡进重试/死信。
func TestDispatchFailOpenWhenDedupStoreErrors(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	d := &fakeDedup{claimErr: errors.New("redis down")}
	h := &Handler{log: zap.New(core), dedup: d, dedupTTL: time.Hour}

	if err := h.Dispatch(context.Background(), []byte(smsEnvelope)); err != nil {
		t.Fatalf("去重不可用时应继续执行并成功，got %v", err)
	}
	if logs.FilterMessage("消费去重不可用，按未去重继续").Len() != 1 {
		t.Fatalf("应留一条 Warn 痕迹: %+v", logs.All())
	}
}

// 释放失败要留 Error（否则重投会被静默挡掉）。
func TestDispatchLogsReleaseFailure(t *testing.T) {
	core, logs := observer.New(zap.ErrorLevel)
	d := &fakeDedup{claimOK: true, releaseErr: errors.New("redis down")}
	h := &Handler{log: zap.New(core), dedup: d, dedupTTL: time.Hour}

	if err := h.Dispatch(context.Background(), []byte(`{"type":"nope:task","task_id":"t3"}`)); err == nil {
		t.Fatal("业务错误仍须上抛")
	}
	if logs.FilterMessage("释放消费幂等键失败（重投会被去重挡掉）").Len() != 1 {
		t.Fatalf("应留一条 Error 痕迹: %+v", logs.All())
	}
}

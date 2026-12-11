// outbox_test.go outbox 写入校验与幂等任务 ID（不需要数据库）。
package outbox

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestEnqueueRejectsEmptyType(t *testing.T) {
	w := NewWriter(nil)
	if err := w.Enqueue(context.Background(), Event{Type: "  "}); err == nil {
		t.Fatal("空任务类型必须报错")
	}
}

func TestEnqueueWithoutDBReturnsError(t *testing.T) {
	w := NewWriter(nil)
	err := w.Enqueue(context.Background(), Event{Type: "realtime:push_notify"})
	if err == nil {
		t.Fatal("未装配 db 时必须报错，不能静默丢弃")
	}
}

func TestEnqueueRejectsInvalidPayload(t *testing.T) {
	w := NewWriter(nil)
	err := w.Enqueue(context.Background(), Event{Type: "realtime:push_notify", Payload: json.RawMessage(`{`)})
	if err == nil {
		t.Fatal("非法 JSON 载荷必须报错（否则 relay 会把它当空对象投递）")
	}
}

func TestEnqueueNoEventsIsNoop(t *testing.T) {
	w := NewWriter(nil)
	if err := w.Enqueue(context.Background()); err != nil {
		t.Fatalf("空事件列表不应报错: %v", err)
	}
}

// TaskID 必须由主键稳定派生：relay 重发同一行时消费侧才能去重。
func TestClaimedEventTaskIDIsStable(t *testing.T) {
	ev := ClaimedEvent{ID: 42}
	if got := ev.TaskID(); got != "outbox-42" {
		t.Fatalf("TaskID=%q", got)
	}
	if got := ev.TaskID(); got != "outbox-42" {
		t.Fatalf("同一行两次调用结果必须一致，got %q", got)
	}
}

func TestRelayBackoffGrowsAndCaps(t *testing.T) {
	if got := relayBackoff(1); got != time.Second {
		t.Fatalf("attempt=1 got %s", got)
	}
	if got := relayBackoff(3); got != 4*time.Second {
		t.Fatalf("attempt=3 got %s", got)
	}
	if got := relayBackoff(20); got != 5*time.Minute {
		t.Fatalf("attempt=20 应封顶 5m，got %s", got)
	}
}

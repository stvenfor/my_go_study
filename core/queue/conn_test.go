// conn_test.go 重连退避与延迟队列档位（不需要真 broker 的纯逻辑）。
package queue

import (
	"testing"
	"time"
)

func TestNextBackoffDoublesAndCaps(t *testing.T) {
	cases := []struct{ in, want time.Duration }{
		{time.Second, 2 * time.Second},
		{16 * time.Second, 30 * time.Second}, // 32s 超过上限，封顶 30s
		{30 * time.Second, 30 * time.Second},
	}
	for _, c := range cases {
		if got := nextBackoff(c.in); got != c.want {
			t.Fatalf("nextBackoff(%s)=%s, want %s", c.in, got, c.want)
		}
	}
}

func TestDelayQueueNameRoundsUpToBucket(t *testing.T) {
	cases := []struct {
		delay     time.Duration
		wantQueue string
		wantTTL   time.Duration
	}{
		{time.Second, "q.delay.5s", 5 * time.Second},
		{6 * time.Second, "q.delay.15s", 15 * time.Second},
		{30 * time.Second, "q.delay.30s", 30 * time.Second},
		{31 * time.Second, "q.delay.60s", time.Minute},
		{25 * time.Hour, "", 0},
	}
	for _, c := range cases {
		name, ttl, err := delayQueueName("q", c.delay)
		if c.wantQueue == "" {
			if err == nil {
				t.Fatalf("delay=%s 超档应报错，得到 %s", c.delay, name)
			}
			continue
		}
		if err != nil {
			t.Fatalf("delay=%s 意外报错: %v", c.delay, err)
		}
		if name != c.wantQueue || ttl != c.wantTTL {
			t.Fatalf("delay=%s got(%s,%s) want(%s,%s)", c.delay, name, ttl, c.wantQueue, c.wantTTL)
		}
	}
	if _, _, err := delayQueueName("q", 0); err == nil {
		t.Fatal("delay<=0 必须报错")
	}
}

// 延迟队列靠死信回到原队列：routing key 必须是业务队列名，不能是延迟队列自己。
func TestDelayQueueArgsDeadLettersToBaseQueue(t *testing.T) {
	args := delayQueueArgs("my.tasks.payment", time.Minute)
	if got := args["x-dead-letter-routing-key"]; got != "my.tasks.payment" {
		t.Fatalf("x-dead-letter-routing-key=%v", got)
	}
	if got := args["x-dead-letter-exchange"]; got != "" {
		t.Fatalf("x-dead-letter-exchange=%v，应走默认交换机", got)
	}
	if got := args["x-message-ttl"]; got != int64(60000) {
		t.Fatalf("x-message-ttl=%v，期望 60000ms", got)
	}
}

func TestTaskTypeOfFallsBackToUnknown(t *testing.T) {
	if got := taskTypeOf([]byte(`{"type":"payment:reconcile"}`)); got != "payment:reconcile" {
		t.Fatalf("got %q", got)
	}
	if got := taskTypeOf([]byte(`not-json`)); got != "unknown" {
		t.Fatalf("畸形载荷应归 unknown，got %q", got)
	}
}

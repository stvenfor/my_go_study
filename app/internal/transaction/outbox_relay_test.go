package transaction

import (
	"context"
	"testing"
	"time"
)

func TestRelayBackoff(t *testing.T) {
	cases := map[int]time.Duration{
		0:  time.Second,
		1:  time.Second,
		2:  2 * time.Second,
		3:  4 * time.Second,
		8:  128 * time.Second,
		20: 5 * time.Minute,
	}
	for attempts, want := range cases {
		if got := relayBackoff(attempts); got != want {
			t.Fatalf("relayBackoff(%d)=%s want %s", attempts, got, want)
		}
	}
}

func TestOutboxRelayRunNoStore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	// store=nil 时 Run 直接返回，不应 panic 或泄漏 goroutine。
	NewOutboxRelay(nil, nil, nil).Run(ctx)
}

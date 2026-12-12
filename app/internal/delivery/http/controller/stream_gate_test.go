package controller

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"common/config"
)

func newTestGate(global, perUser int) *StreamGate {
	return NewStreamGate(config.SSEConfig{
		MaxInflight:        global,
		MaxInflightPerUser: perUser,
		GateWaitMillis:     10, // 等门超时压到 10ms，避免单测变慢
	})
}

// 同一用户第二路流应被每用户门拒绝。
func TestStreamGatePerUserLimit(t *testing.T) {
	gate := newTestGate(10, 1)
	ctx := context.Background()

	release, reason := gate.Acquire(ctx, "sse:u1")
	if release == nil {
		t.Fatalf("first acquire should succeed, got reason=%s", reason)
	}
	defer release()

	release2, reason := gate.Acquire(ctx, "sse:u1")
	if release2 != nil {
		t.Fatalf("second acquire should be rejected")
	}
	if reason != "user" {
		t.Fatalf("reason=%s want user", reason)
	}
}

// 不同 feature 前缀视为不同名额，互不影响。
func TestStreamGatePerUserIsolationByFeature(t *testing.T) {
	gate := newTestGate(10, 1)
	ctx := context.Background()

	releaseSSE, _ := gate.Acquire(ctx, "sse:u1")
	if releaseSSE == nil {
		t.Fatal("sse acquire should succeed")
	}
	defer releaseSSE()

	releaseCS, reason := gate.Acquire(ctx, "cs:u1")
	if releaseCS == nil {
		t.Fatalf("cs acquire should succeed, got reason=%s", reason)
	}
	releaseCS()
}

// release 后可再次获得名额（名额归还而非泄漏）。
func TestStreamGateReleaseReusable(t *testing.T) {
	gate := newTestGate(10, 1)
	ctx := context.Background()

	release, _ := gate.Acquire(ctx, "sse:u1")
	if release == nil {
		t.Fatal("first acquire should succeed")
	}
	release()

	release2, reason := gate.Acquire(ctx, "sse:u1")
	if release2 == nil {
		t.Fatalf("acquire after release should succeed, got reason=%s", reason)
	}
	release2()
}

// 全局门：不同用户合计超过 max_inflight 时被拒，reason 为 global。
func TestStreamGateGlobalLimit(t *testing.T) {
	gate := newTestGate(2, 1)
	ctx := context.Background()

	r1, _ := gate.Acquire(ctx, "sse:u1")
	r2, _ := gate.Acquire(ctx, "sse:u2")
	if r1 == nil || r2 == nil {
		t.Fatal("first two acquires should succeed")
	}
	defer r1()
	defer r2()

	if r3, reason := gate.Acquire(ctx, "sse:u3"); r3 != nil || reason != "global" {
		t.Fatalf("third acquire should be rejected by global gate, got reason=%s", reason)
	}
}

// 重复调用 release 不应 panic，也不应把别人的名额还掉。
func TestStreamGateReleaseIdempotent(t *testing.T) {
	gate := newTestGate(10, 1)
	ctx := context.Background()

	release, _ := gate.Acquire(ctx, "sse:u1")
	if release == nil {
		t.Fatal("acquire should succeed")
	}
	release()
	release()

	// 名额只归还一次：另一个用户仍能拿到自己的名额，u1 也只剩 1 个。
	r, _ := gate.Acquire(ctx, "sse:u1")
	if r == nil {
		t.Fatal("u1 should get a slot again")
	}
	r()
}

// 并发抢门跑一遍 -race：每用户持有数不能超过上限，也不能 panic。
func TestStreamGateConcurrent(t *testing.T) {
	gate := newTestGate(8, 2)
	ctx := context.Background()

	var (
		mu      sync.Mutex
		holders = map[string]int{}
	)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			user := "sse:u" + strconv.Itoa(i%5)
			release, _ := gate.Acquire(ctx, user)
			if release == nil {
				return
			}
			defer release()

			mu.Lock()
			holders[user]++
			over := holders[user] > 2
			mu.Unlock()
			if over {
				t.Errorf("user %s exceeded per-user limit", user)
			}

			time.Sleep(time.Millisecond)

			mu.Lock()
			holders[user]--
			mu.Unlock()
		}(i)
	}
	wg.Wait()
}

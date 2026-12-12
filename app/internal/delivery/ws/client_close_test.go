package ws

import (
	"sync"
	"testing"

	"go.uber.org/zap"
	"model/entity"
)

// TestSendAfterUnregisterDoesNotPanic 回归：广播用的 client 快照可能已被 Unregister。
// 旧实现 Unregister 里 close(send)，并发 Send 会 "send on closed channel" panic，
// 且 select 的 default 分支兜不住（向已关闭 channel 发送必定 panic）。
func TestSendAfterUnregisterDoesNotPanic(t *testing.T) {
	hub := NewHub()
	client := NewClient(hub, nil, zap.NewNop())
	client.userID = "u1"
	hub.Register(client)
	client.Subscribe([]string{entity.TopicSysNotify})
	hub.Unregister(client)

	// 注销后连续 Send 必须静默丢弃。
	client.Send(entity.RealtimeEnvelope{Type: "event", Topic: entity.TopicSysNotify})
	client.Send(entity.RealtimeEnvelope{Type: "event", Topic: entity.TopicSysNotify})
}

// TestConcurrentUnregisterAndBroadcast 广播与注销并发，不应 panic。
func TestConcurrentUnregisterAndBroadcast(t *testing.T) {
	for i := 0; i < 200; i++ {
		hub := NewHub()
		client := NewClient(hub, nil, zap.NewNop())
		client.userID = "u1"
		hub.Register(client)
		client.Subscribe([]string{entity.TopicSysNotify})

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 20; j++ {
				hub.BroadcastToUser("u1", entity.TopicSysNotify, entity.RealtimeEnvelope{
					Type:  "event",
					Topic: entity.TopicSysNotify,
				})
				hub.BroadcastToTopicExcept("u2", entity.TopicSysNotify, entity.RealtimeEnvelope{
					Type:  "event",
					Topic: entity.TopicSysNotify,
				})
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			hub.Unregister(client)
		}()
		close(start)
		wg.Wait()
	}
}

// TestUnregisterTwiceIsSafe 重复注销（读循环退出与主动关闭同时发生）不应 panic。
func TestUnregisterTwiceIsSafe(t *testing.T) {
	hub := NewHub()
	client := NewClient(hub, nil, zap.NewNop())
	client.userID = "u1"
	hub.Register(client)
	hub.Unregister(client)
	hub.Unregister(client)
}

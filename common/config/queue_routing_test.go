// queue_routing_test.go 队列路由/去重/延迟重投配置的解析与回落规则。
package config

import (
	"testing"
	"time"
)

func TestRouteForTypeFallsBackToDefaultQueue(t *testing.T) {
	cfg := Config{}
	q := cfg.Queue
	r := q.RouteForType("payment:reconcile")
	if r.Name != "my_go_study.tasks" {
		t.Fatalf("未配置 routing 时应回落默认队列，got %q", r.Name)
	}
	if r.Prefetch != 10 || r.MaxRetries != 3 {
		t.Fatalf("默认参数 prefetch=%d maxRetries=%d", r.Prefetch, r.MaxRetries)
	}
}

func TestRouteForTypeResolvesConfiguredPrefix(t *testing.T) {
	q := QueueConfig{
		RabbitMQ: QueueRabbitMQConfig{Queue: "base.tasks", Prefetch: 10, MaxRetries: 3},
		Routing: map[string]QueueRouteConfig{
			"payment": {Queue: "base.tasks.payment", Prefetch: 2, MaxRetries: 6},
		},
	}
	r := q.RouteForType("payment:reconcile")
	if r.Name != "base.tasks.payment" || r.Prefetch != 2 || r.MaxRetries != 6 {
		t.Fatalf("路由解析错误: %+v", r)
	}
	if r.DLQ != "base.tasks.payment.dlq" || r.DLX != "base.tasks.payment.dlx" {
		t.Fatalf("DLQ/DLX 应按队列名派生: %+v", r)
	}
	// 未配置前缀仍回落默认队列。
	if got := q.RouteForType("sms:send"); got.Name != "base.tasks" {
		t.Fatalf("sms 应回落默认队列，got %q", got.Name)
	}
}

func TestRouteDerivesQueueNameWhenEmpty(t *testing.T) {
	q := QueueConfig{Routing: map[string]QueueRouteConfig{"realtime": {}}}
	r := q.RouteForType("realtime:push_notify")
	if r.Name != "my_go_study.tasks.realtime" {
		t.Fatalf("空队列名应按 <默认队列>.<前缀> 派生，got %q", r.Name)
	}
	if r.Prefetch != 10 || r.MaxRetries != 3 {
		t.Fatalf("未配 prefetch/max_retries 应沿用默认值: %+v", r)
	}
}

func TestQueueNamesDedupsAndKeepsOrder(t *testing.T) {
	q := QueueConfig{
		RabbitMQ: QueueRabbitMQConfig{Queue: "base"},
		Routing: map[string]QueueRouteConfig{
			"payment": {Queue: "base"},
			"sms":     {Queue: "base.sms"},
		},
	}
	names := q.QueueNames()
	if len(names) != 2 || names[0] != "base" || names[1] != "base.sms" {
		t.Fatalf("QueueNames=%v", names)
	}
}

func TestDedupTTLAndRetryDelayDefaults(t *testing.T) {
	q := QueueConfig{}
	if got := q.DedupTTL(); got != 24*time.Hour {
		t.Fatalf("默认去重 TTL=%s", got)
	}
	if got := q.RetryDelay(); got != 0 {
		t.Fatalf("默认应即时重投，got %s", got)
	}
	q.DedupTTLHours = 2
	q.RetryDelaySeconds = 30
	if got := q.DedupTTL(); got != 2*time.Hour {
		t.Fatalf("DedupTTL=%s", got)
	}
	if got := q.RetryDelay(); got != 30*time.Second {
		t.Fatalf("RetryDelay=%s", got)
	}
}

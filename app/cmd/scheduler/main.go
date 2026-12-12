// =============================================================================
// main.go — 定时任务进程入口（make run-scheduler → go -C app run ./cmd/scheduler）
//
// 职责：只做「到点 → 入队」，真正的执行在 worker 的 Dispatch 里。
//
// 【为什么从 worker 拆出来】
//
//	ticker 是「每个时间片入队一次」的语义，天然要求单副本；而 worker 需要多副本
//	才能提高消费吞吐。两者放同一个进程里，扩 worker 副本数就会把通知/查单重复入队。
//	拆成独立进程后，worker 可以随便横向扩，scheduler 固定 1 副本即可。
//
// =============================================================================
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"common/config"
	"common/logger"
	"core/queue"
	"go.uber.org/zap"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "Scheduler 启动失败: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	env := os.Getenv("APP_ENV")
	if env == "" {
		env = "dev"
	}

	cfg, err := config.Load(config.ResolveConfigDir(), env)
	if err != nil {
		return err
	}
	if !cfg.Scheduler.Enabled {
		return fmt.Errorf("scheduler.enabled=false，无需启动 Scheduler")
	}
	if !cfg.Queue.Enabled {
		return fmt.Errorf("queue.enabled=false，定时任务需要 RabbitMQ 入队")
	}

	log, err := logger.Init(cfg.Log)
	if err != nil {
		return err
	}
	defer logger.Sync()

	queueClient, err := queue.NewClient(*cfg, log)
	if err != nil {
		return fmt.Errorf("连接 RabbitMQ 失败: %w", err)
	}
	defer func() {
		if err := queueClient.Close(); err != nil {
			log.Warn("关闭 RabbitMQ 客户端失败", zap.Error(err))
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 两条 ticker 各自独立：某一类任务配置关闭时只是那个 goroutine 直接返回。
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		queue.RunHourlyNotifyTicker(ctx, queueClient, *cfg, log)
	}()
	go func() {
		defer wg.Done()
		queue.RunPaymentJobsTicker(ctx, queueClient, *cfg, log)
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Info("收到关机信号，停止定时任务...")
	cancel()
	wg.Wait()
	log.Info("Scheduler 已关闭")
	return nil
}

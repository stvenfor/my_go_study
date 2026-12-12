// serve.go 进程生命周期：启动 HTTP/gRPC、等待关机信号、按序优雅关闭。
//
// 关闭顺序与启动顺序相反：先停 gRPC（不再接新 RPC）→ 关 MQ 连接（不再投递任务）
// → 最后 Shutdown HTTP（等存量请求收尾）。这样 worker 不会拿到「已关闭实例」
// 入队的任务。
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.uber.org/zap"
)

// serve 阻塞运行直到收到 SIGINT/SIGTERM，然后优雅关闭。
func (rt *appRuntime) serve() error {
	server := &http.Server{
		Addr:              net.JoinHostPort(rt.cfg.Server.Host, fmt.Sprint(rt.cfg.Server.Port)),
		Handler:           rt.engine,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		rt.log.Info("HTTP 服务启动", zap.Int("port", rt.cfg.Server.Port), zap.String("env", rt.cfg.AppEnv))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			rt.log.Fatal("HTTP 服务异常退出", zap.Error(err))
		}
	}()

	if rt.grpc != nil {
		go func() {
			if err := rt.grpc.Serve(); err != nil {
				rt.log.Fatal("gRPC 服务异常退出", zap.Error(err))
			}
		}()
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	rt.log.Info("收到关机信号，开始优雅关闭...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if rt.grpc != nil {
		rt.grpc.GracefulStop()
		rt.log.Info("gRPC 已关闭")
	}

	if rt.queue != nil {
		if err := rt.queue.Close(); err != nil {
			rt.log.Warn("关闭 RabbitMQ 客户端失败", zap.Error(err))
		}
	}

	if err := server.Shutdown(ctx); err != nil {
		return fmt.Errorf("优雅关机失败: %w", err)
	}
	rt.log.Info("服务已关闭")
	return nil
}

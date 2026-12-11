// =============================================================================
// main.go — Catalog 服务入口（商品 / SKU / 库存）
//
// 拆分后的独立进程：只开 gRPC，不接待用户直连（内部凭证鉴权）。
// 启动：make run-catalog（等效 go -C app run ./cmd/catalog）
//
// 端口：mall_split.catalog_addr，留空用 9091。
// =============================================================================
package main

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	grpcdelivery "app/internal/delivery/grpc"
	grpcauth "app/internal/delivery/grpc/interceptor"
	"app/internal/mall"
	"common/config"
	"common/logger"
	"core/database"
	"go.uber.org/zap"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "catalog 启动失败: %v\n", err)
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
	if !cfg.GRPC.Enabled {
		return fmt.Errorf("grpc.enabled=false，catalog 服务依赖 gRPC")
	}
	if strings.TrimSpace(cfg.GRPC.InternalToken) == "" {
		return fmt.Errorf("grpc.internal_token 为空：catalog 拒绝在无鉴权的情况下启动")
	}

	log, err := logger.Init(cfg.Log)
	if err != nil {
		return err
	}
	defer logger.Sync()

	db, err := database.NewPostgres(cfg.Database)
	if err != nil {
		return fmt.Errorf("连接 Postgres 失败: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer func() { _ = sqlDB.Close() }()

	repo := mall.NewPostgresRepository(db)
	// access / points / wallet 只在写管理接口使用；catalog 只读与库存链路不依赖它们。
	svc := mall.NewService(repo, nil, nil, nil)
	resv := mall.NewReservationRepository(db)

	port := portFromAddr(cfg.MallSplit.CatalogAddr, 9091)
	gs, err := grpcdelivery.NewServer(grpcdelivery.Options{
		Port:          port,
		Log:           log,
		Authenticator: grpcauth.NewInternalOnly(cfg.GRPC.InternalToken),
		Catalog:       grpcdelivery.NewCatalogServer(svc, repo, resv),
	})
	if err != nil {
		return err
	}
	go func() {
		if err := gs.Serve(); err != nil {
			log.Error("catalog gRPC 异常退出", zap.Error(err))
		}
	}()
	log.Info("catalog 服务已启动", zap.Int("port", port))

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Info("收到关机信号，catalog 优雅退出")
	gs.GracefulStop()
	return nil
}

// portFromAddr 从 "host:port" 解析端口；空/非法时回落 fallback。
func portFromAddr(addr string, fallback int) int {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fallback
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return fallback
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return fallback
	}
	return port
}

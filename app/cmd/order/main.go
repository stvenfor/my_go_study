// =============================================================================
// main.go — Order 服务入口（订单 / 订单项 / 支付履约）
//
// 拆分后的独立进程：只开 gRPC，不接待用户直连（内部凭证鉴权）。
// 启动：make run-order（等效 go -C app run ./cmd/order）
//
// 额外职责：库存预留对账 —— 每分钟释放已过期未确认的预留，防止
// 「调用方崩在 Reserve 与 Release 之间」导致 locked_qty 永久占用。
//
// 端口：mall_split.order_addr，留空用 9092。
// =============================================================================
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"app/internal/access"
	catalogclient "app/internal/client/catalog"
	grpcdelivery "app/internal/delivery/grpc"
	grpcauth "app/internal/delivery/grpc/interceptor"
	"app/internal/mall"
	"app/internal/points"
	"app/internal/wallet"
	"common/config"
	"common/logger"
	"core/database"
	"go.uber.org/zap"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "order 启动失败: %v\n", err)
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
		return fmt.Errorf("grpc.enabled=false，order 服务依赖 gRPC")
	}
	if strings.TrimSpace(cfg.GRPC.InternalToken) == "" {
		return fmt.Errorf("grpc.internal_token 为空：order 拒绝在无鉴权的情况下启动")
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
	// 履约/退款要用积分与钱包：full 模式下订单进程自己完成 SettleChannelPaid，
	// 缺了这两个服务，混合单（现金 + 积分）与已付取消退款会直接失败。
	svc := mall.NewService(
		repo,
		access.NewService(access.NewPostgresRepository(db)),
		points.NewService(points.NewPostgresRepository(db), points.NewPointsTaskProgress(db)),
		wallet.NewService(wallet.NewPostgresRepository(db)),
	).WithLogger(log)
	resv := mall.NewReservationRepository(db)

	// full 模式：库存确认/释放由本进程在核销后调用 catalog 完成。
	if cfg.MallSplit.UseRemoteOrder() {
		if strings.TrimSpace(cfg.MallSplit.CatalogAddr) == "" {
			return fmt.Errorf("mall_split.mode=full 需要 mall_split.catalog_addr")
		}
		catalogClient, cErr := catalogclient.New(cfg.MallSplit.CatalogAddr, cfg.MallSplit.Timeout(), cfg.GRPC.InternalToken)
		if cErr != nil {
			return fmt.Errorf("catalog 客户端创建失败: %w", cErr)
		}
		defer func() {
			if err := catalogClient.Close(); err != nil {
				log.Warn("关闭 catalog 客户端失败", zap.Error(err))
			}
		}()
		svc.SetRemoteStock(catalogClient, cfg.MallSplit.ReserveTTL())
		log.Info("库存已切换 catalog 三段式（预留/确认/释放）",
			zap.String("catalog_addr", cfg.MallSplit.CatalogAddr))
	}

	port := portFromAddr(cfg.MallSplit.OrderAddr, 9092)
	gs, err := grpcdelivery.NewServer(grpcdelivery.Options{
		Port:          port,
		Log:           log,
		Authenticator: grpcauth.NewInternalOnly(cfg.GRPC.InternalToken),
		Order:         grpcdelivery.NewOrderServer(svc, repo),
	})
	if err != nil {
		return err
	}
	go func() {
		if err := gs.Serve(); err != nil {
			log.Error("order gRPC 异常退出", zap.Error(err))
		}
	}()
	log.Info("order 服务已启动", zap.Int("port", port))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go runReservationReconciler(ctx, resv, log)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Info("收到关机信号，order 优雅退出")
	cancel()
	gs.GracefulStop()
	return nil
}

// runReservationReconciler 库存预留对账（每分钟）：
//  1. 已支付但预留仍 reserved → Confirm（核销时确认失败/进程崩溃）；
//  2. 已取消但预留仍 reserved → Release（取消时释放失败）；
//  3. 超过 TTL 且订单未支付的预留 → 释放（调用方崩在 Reserve 与 Release 之间）。
func runReservationReconciler(ctx context.Context, resv *mall.ReservationRepository, log *zap.Logger) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			confirmed, released, err := resv.Reconcile(ctx, 200)
			if err != nil {
				log.Warn("库存预留对账失败（已付/已取消）", zap.Error(err))
			} else if confirmed > 0 || released > 0 {
				log.Info("库存预留对账：已补确认/释放",
					zap.Int("confirmed", confirmed), zap.Int("released", released))
			}
			n, err := resv.ExpirePending(ctx, time.Now(), 200)
			if err != nil {
				log.Warn("库存预留对账失败（过期释放）", zap.Error(err))
				continue
			}
			if n > 0 {
				log.Info("库存预留对账：已释放过期预留", zap.Int("orders", n))
			}
		}
	}
}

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

// =============================================================================
// main.go — RabbitMQ Worker 入口（make run-worker → go -C app run ./cmd/worker）
//
// 职责：消费 RabbitMQ 任务（Push/SMS/JPush/定时广播），经 Redis Pub/Sub 广播到各 BFF 实例。
// =============================================================================
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"app/internal/access"
	"app/internal/auth"
	orderclient "app/internal/client/order"
	"app/internal/delivery/worker"
	"app/internal/mall"
	"app/internal/outbox"
	"app/internal/payment"
	"app/internal/points"
	"app/internal/push"
	"app/internal/repository/postgres"
	repoqueue "app/internal/repository/queue"
	redisrepo "app/internal/repository/redis"
	"app/internal/schemaboot"
	"app/internal/wallet"
	"common/config"
	"common/logger"
	"common/metrics"
	"core/database"
	"core/jpush"
	"core/queue"
	"go.uber.org/zap"
	"model/entity"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "Worker 启动失败: %v\n", err)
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
	if !cfg.Queue.Enabled {
		return fmt.Errorf("queue.enabled=false，无需启动 Worker；如需异步 Push 请在 config.dev.yaml 启用 queue.enabled")
	}

	log, err := logger.Init(cfg.Log)
	if err != nil {
		return err
	}
	defer logger.Sync()

	redisClient, err := database.NewRedis(cfg.Redis)
	if err != nil {
		return err
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			log.Warn("关闭 Redis 失败", zap.Error(err))
		}
	}()

	eventRepo := redisrepo.NewRealtimeEventRepository(redisClient)
	sessionRepo := redisrepo.NewSessionRepository(redisClient)
	publisher := queue.NewFanoutPublisher(redisClient, cfg.Queue.PubSubChannel())
	pushUC := worker.NewDeliveryPushUsecase(eventRepo, *cfg, publisher)
	queueClient, err := queue.NewClient(*cfg, log)
	if err != nil {
		return fmt.Errorf("连接 RabbitMQ 失败: %w", err)
	}
	defer func() {
		if err := queueClient.Close(); err != nil {
			log.Warn("关闭 RabbitMQ 客户端失败", zap.Error(err))
		}
	}()

	db, err := database.NewPostgres(cfg.Database)
	if err != nil {
		return fmt.Errorf("连接 Postgres 失败: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer func() { _ = sqlDB.Close() }()

	// Worker 与 API 同一套 schema 闸门（parity-p0-1）：生产路径零 DDL，版本落后即退出。
	if err := schemaboot.Boot(db, schemaboot.Options{
		AppEnv:        cfg.AppEnv,
		AutoMigrate:   cfg.Database.AutoMigrate,
		VersionCheck:  cfg.Database.SchemaVersionCheck,
		MigrationsDir: cfg.Database.MigrationsDir,
		BestEffort: []schemaboot.Step{
			{Name: "极光设备表", Fn: func() error { return postgres.EnsurePushDeviceSchema(db) }},
			{Name: "渠道支付流水表", Fn: func() error { return payment.EnsureSchema(db) }},
		},
	}, log); err != nil {
		return err
	}

	jpushClient := jpush.NewClient(jpush.Config{
		AppKey:         cfg.ThirdParty.JPushAppKey,
		MasterSecret:   cfg.ThirdParty.JPushMasterSecret,
		APNsProduction: cfg.ThirdParty.JPushAPNsProduction,
	})
	jpushUC := push.NewJPushUsecase(postgres.NewPushDeviceRepository(db), jpushClient)
	if pushUC != nil {
		pushUC.SetOfflinePusher(jpushUC)
	}

	handler := worker.NewHandler(pushUC, sessionRepo, queueClient, *cfg, redisClient, log).WithJPush(jpushUC)
	// 邮件：SMTP 已配置则真发，未配置时实现内部只打日志（token 可见，便于本地联调）。
	handler.WithEmailSender(auth.NewSMTPEmailSender(cfg.Email))

	// 查单兜底会把 pending 流水核销成已付，核销后必须由本进程触发履约，
	// 否则留下「钱已收、单未付」。履约路径有两种：
	//   - 默认（monolith / catalog_remote）：进程内 mall.Service 就地发货；
	//   - full：调 order 服务 HandlePaymentPaid，库存由 catalog 侧确认扣减。
	paymentSvc := payment.NewService(cfg.ThirdParty, payment.NewPostgresRepository(db)).
		WithLogger(log).
		WithLocation(cfg.Scheduler.Location()).
		// 「支付成功」通知走事务 outbox：与核销同事务落库，relay 异步投递。
		WithOutbox(outbox.NewWriter(db))
	if cfg.MallSplit.UseRemoteOrder() {
		if strings.TrimSpace(cfg.MallSplit.OrderAddr) == "" {
			return fmt.Errorf("mall_split.mode=full 需要 mall_split.order_addr")
		}
		if strings.TrimSpace(cfg.GRPC.InternalToken) == "" {
			return fmt.Errorf("mall_split.mode=full 需要 grpc.internal_token：order 服务拒绝无鉴权调用")
		}
		orderClient, err := orderclient.New(cfg.MallSplit.OrderAddr, cfg.MallSplit.Timeout(), cfg.GRPC.InternalToken)
		if err != nil {
			return fmt.Errorf("order 客户端创建失败: %w", err)
		}
		defer func() {
			if err := orderClient.Close(); err != nil {
				log.Warn("关闭 order 客户端失败", zap.Error(err))
			}
		}()
		paymentSvc.RegisterSettler(entity.PaymentRefMallOrder, worker.NewOrderSettler(orderClient))
		log.Info("支付履约已切换到 order 服务", zap.String("addr", cfg.MallSplit.OrderAddr))
	} else {
		mall.NewService(
			mall.NewPostgresRepository(db),
			access.NewService(access.NewPostgresRepository(db)),
			points.NewService(points.NewPostgresRepository(db), points.NewPointsTaskProgress(db)),
			wallet.NewService(wallet.NewPostgresRepository(db)),
		).WithLogger(log).WithPayment(paymentSvc)
	}
	handler.WithPayment(paymentSvc)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 事务 outbox：把 DB 事务里落的 MQ 事件异步投递（目前接支付核销成功的推送）。
	if publisher := repoqueue.NewOutboxPublisher(queueClient); publisher != nil {
		go outbox.NewRelay(db, publisher, log).Run(ctx)
		log.Info("事务 outbox relay 已启动")
	}

	// 每个队列一条独立消费循环：某个类型打满 prefetch 不会挤占其它类型。
	// 未配置 routing 时只有默认队列一条，行为与升级前一致。
	consumers := make([]*queue.Consumer, 0, 1+len(cfg.Queue.Routes()))
	seenQueues := map[string]bool{}
	routes := append([]config.QueueRoute{cfg.Queue.DefaultRoute()}, cfg.Queue.Routes()...)
	for _, route := range routes {
		if seenQueues[route.Name] {
			continue
		}
		seenQueues[route.Name] = true
		c, err := queue.NewConsumerForRoute(*cfg, route, log)
		if err != nil {
			return fmt.Errorf("创建 RabbitMQ 消费者失败（%s）: %w", route.Name, err)
		}
		consumers = append(consumers, c)
	}
	defer func() {
		for _, c := range consumers {
			if err := c.Close(); err != nil {
				log.Warn("关闭 RabbitMQ 消费者失败", zap.String("queue", c.Queue()), zap.Error(err))
			}
		}
	}()

	runDone := make(chan struct{})
	var runWG sync.WaitGroup
	for _, c := range consumers {
		runWG.Add(1)
		go func(c *queue.Consumer) {
			defer runWG.Done()
			log.Info("RabbitMQ Worker 启动",
				zap.String("queue", c.Queue()),
				zap.String("dlq", c.DLQ()),
				zap.Int("prefetch", c.Prefetch()),
				zap.Bool("dlq_wired", c.DLQWired()),
				zap.String("pubsub_channel", cfg.Queue.PubSubChannel()),
			)
			if err := c.Run(ctx, handler); err != nil && err != context.Canceled {
				log.Error("RabbitMQ Worker 异常退出", zap.String("queue", c.Queue()), zap.Error(err))
			}
		}(c)
	}
	go func() {
		defer close(runDone)
		runWG.Wait()
	}()

	// 定时任务（整点通知 / 支付查单）在 cmd/scheduler 里：ticker 要求单副本，
	// worker 要能横向扩，两者绑在一起会把任务重复入队。这里只消费。

	// 指标端口：worker 没有业务 HTTP，但 mq_inflight / go_goroutines 只有消费进程看得到，
	// 所以单独开一个只读 /metrics（默认只听本机；容器内由 compose 注入 0.0.0.0 供 Prometheus 抓）。
	metricsSrv := startMetricsServer(log)
	defer func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shutdownCancel()
		if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
			log.Warn("关闭 Worker 指标端口失败", zap.Error(err))
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Info("收到关机信号，停止消费...")
	// 顺序不能变：cancel → 等 Run 退出（此后不再接收新消息）→ 等在途处理完成 → defer 里关连接。
	// 否则 WaitGroup 会与 Run 里的 Add 竞争，或在途消息被半路掐断。
	cancel()
	<-runDone
	for _, c := range consumers {
		c.Wait()
	}
	log.Info("Worker 已关闭")
	return nil
}

// startMetricsServer 启动只读指标端口（WORKER_METRICS_ADDR，默认 127.0.0.1:9101）。
//
// 端口起不来只告警、不影响消费：指标是观测手段，不能成为消费链路的启动前置条件。
func startMetricsServer(log *zap.Logger) *http.Server {
	addr := strings.TrimSpace(os.Getenv("WORKER_METRICS_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:9101"
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", metrics.Handler())
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		log.Info("Worker 指标端口已启动", zap.String("addr", addr))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Warn("Worker 指标端口启动失败", zap.String("addr", addr), zap.Error(err))
		}
	}()
	return srv
}

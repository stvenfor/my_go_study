// =============================================================================
// main.go — 应用唯一入口（make run → go -C app run ./cmd/api）
//
// 职责：加载配置 → 连接 PG/Redis → 按 Supabase 开关组装依赖 → 启动 HTTP+WS → 优雅退出
// 详细启动顺序见 AGENTS.md §「应用启动与依赖注入」
// =============================================================================
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	grpcdelivery "app/internal/delivery/grpc"
	grpcauth "app/internal/delivery/grpc/interceptor"
	"app/internal/delivery/http/controller"
	"app/internal/delivery/http/handler"
	"app/internal/delivery/http/middleware"
	"app/internal/delivery/http/router"
	wshandler "app/internal/delivery/ws"
	"github.com/gin-gonic/gin"

	// 已切成垂直切片的域（阶段 3：批 1 通用域 + 批 2 汽车业务域 + 批 3 电商/社区域）。
	// 每域自带 Service + Router。
	"app/internal/access"
	"app/internal/after_sales"
	"app/internal/article"
	catalogclient "app/internal/client/catalog"
	"app/internal/club"
	"app/internal/community"
	"app/internal/deal_invoice"
	"app/internal/device"
	"app/internal/home"
	"app/internal/life_service"
	"app/internal/mall"
	"app/internal/membership"
	"app/internal/mine_service"
	"app/internal/music"
	"app/internal/new_car_follow"
	"app/internal/outbox"
	"app/internal/payment"
	"app/internal/points"
	"app/internal/purchase_calculator"
	"app/internal/region"
	"app/internal/schemaboot"
	"app/internal/shared"
	"app/internal/short_video"
	"app/internal/transaction"
	"app/internal/transliter"
	"app/internal/used_car"
	"app/internal/wallet"

	"app/internal/rag"
	llmrepo "app/internal/repository/llm"
	"app/internal/repository/postgres"
	repoqueue "app/internal/repository/queue"
	redisrepo "app/internal/repository/redis"
	sbrepo "app/internal/repository/supabase"
	"app/internal/usecase"
	"common/config"
	jwtmanager "common/jwt"
	"common/logger"
	"common/metrics"
	"core/authz"
	"core/database"
	"core/jpush"
	"core/queue"
	"core/rongcloud"
	pkgsb "core/supabase"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"model/entity"
	"model/provider"
	"model/repository"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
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

	log, err := logger.Init(cfg.Log)
	if err != nil {
		return err
	}
	defer logger.Sync()

	if findings := cfg.SecretFindings(); len(findings) > 0 {
		// lab 环境放行但必须可见：部署前照单改掉（校验入口 common/config/secrets.go）。
		log.Warn("密钥体检：存在联调可用、生产必改的配置",
			zap.Strings("findings", findings),
			zap.String("app_env", cfg.AppEnv),
			zap.String("inventory", "docs/startup-guide.md#密钥"),
		)
	}

	if !cfg.Supabase.Enabled() && !cfg.Auth.IsLocalProvider() {
		log.Warn("Supabase 未启用：请检查 configs/supabase.env，或设置 auth.provider=local")
	}

	db, err := database.NewPostgres(cfg.Database)
	if err != nil {
		return err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	// 连接池指标：等连接时长才是「池子不够」的直接证据（goroutine 数看不出来）。
	metrics.Registry.MustRegister(metrics.NewDBPoolCollector(sqlDB))

	// 启动期唯一 DDL 入口（parity-p0-1）：auto_migrate=false 时这里一条 DDL 都不跑，
	// 只校验 schema_migrations 版本，落后即拒绝启动。
	if err := schemaboot.Boot(db, schemaboot.Options{
		AppEnv:        cfg.AppEnv,
		AutoMigrate:   cfg.Database.AutoMigrate,
		VersionCheck:  cfg.Database.SchemaVersionCheck,
		MigrationsDir: cfg.Database.MigrationsDir,
		Required: []schemaboot.Step{
			{Name: "核心建表链（AutoMigrate + 内嵌 SQL）", Fn: func() error { return autoMigrate(db) }},
		},
		BestEffort: []schemaboot.Step{
			{Name: "会员订阅表", Fn: func() error { return membership.EnsureSchema(db) }},
			{Name: "渠道支付流水表", Fn: func() error { return payment.EnsureSchema(db) }},
			{Name: "成交发票表", Fn: func() error { return deal_invoice.EnsureSchema(db) }},
			{Name: "二手车业务单表", Fn: func() error { return used_car.EnsureSchema(db) }},
			{Name: "新车跟进档案表", Fn: func() error { return new_car_follow.EnsureSchema(db) }},
			{Name: "售后专区表", Fn: func() error { return after_sales.EnsureSchema(db) }},
			{Name: "音乐曲目表", Fn: func() error { return music.EnsureSchema(db) }},
			{Name: "我的服务内容表", Fn: func() error { return mine_service.EnsureSchema(db) }},
			{Name: "生活服务内容表", Fn: func() error { return life_service.EnsureSchema(db) }},
			{Name: "车友会表", Fn: func() error { return club.EnsureSchema(db) }},
			{Name: "跟读 Feed 表", Fn: func() error { return transliter.EnsureSchema(db) }},
			{Name: "行政区划表", Fn: func() error { return region.EnsureSchema(db) }},
			{Name: "社区搜索索引", Fn: func() error { return community.EnsureSearchIndexes(db) }},
			{Name: "极光设备表", Fn: func() error { return postgres.EnsurePushDeviceSchema(db) }},
			{Name: "融云 IM 表", Fn: func() error { return postgres.EnsureImSchema(db) }},
		},
	}, log); err != nil {
		return err
	}

	redisClient, err := database.NewRedis(cfg.Redis)
	if err != nil {
		return err
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			log.Warn("关闭 Redis 失败", zap.Error(err))
		}
	}()

	jwtMgr := jwtmanager.NewManager(cfg.JWT)
	// 演示种子只在联调/开发 APP_ENV 下自动执行（parity-p0-5）：正式环境启动不得
	// 往真实库里写 13400000000 这类假数据。
	labSeeds := config.IsLabAppEnv(cfg.AppEnv)
	sessionRepo := redisrepo.NewSessionRepository(redisClient)
	deviceSessionUC := usecase.NewDeviceSessionUsecase(sessionRepo, cfg.Auth, cfg.AppEnv)
	var sessionAuthUC usecase.SessionAuth
	var phoneOTPUC usecase.PhoneOTPAuth
	var wechatLoginUC usecase.WeChatLoginAuth
	var huaweiLoginUC usecase.HuaweiLoginAuth
	var profileController *controller.ProfileController
	var profileUC *usecase.ProfileUsecase

	// 批 1 已切片的域 Service（原 usecase.AccessUsecase / PointsUsecase /
	// CashWalletUsecase / HomeTodoUsecase 一并下沉到各域）。
	var accessSvc *access.Service
	var homeSvc *home.Service
	var pointsSvc *points.Service
	var walletSvc *wallet.Service
	// 批 2 已切片的汽车业务 5 域 Service（原 usecase.UsedCarOrderUsecase /
	// NewCarFollowUsecase / AfterSalesZoneUsecase / DealInvoiceUsecase /
	// PurchaseQuoteUsecase 一并下沉到各域）。
	var usedCarSvc *used_car.Service
	var newCarFollowSvc *new_car_follow.Service
	var afterSalesSvc *after_sales.Service
	var dealInvoiceSvc *deal_invoice.Service
	var purchaseCalcSvc *purchase_calculator.Service
	// 批 3 已切片的电商 + 社区 6 域 Service（原 usecase.MallUsecase /
	// MembershipUsecase / PaymentUsecase / CommunityUsecase / ShortVideoUsecase /
	// TransactionUsecase 一并下沉到各域）。
	var mallSvc *mall.Service
	// mallRepo 单独持有：catalog gRPC server 的批量 SKU 查询需要直接读仓储。
	var mallRepo mall.Repository
	var membershipSvc *membership.Service
	var paymentSvc *payment.Service
	var communitySvc *community.Service
	var shortVideoSvc *short_video.Service
	var transactionSvc *transaction.Service
	// transactionOutbox 本地 Postgres 写路径启用事务 outbox（需 search_outbox 表已迁移）。
	transactionOutbox := false
	var addressController *controller.AddressController
	var sbClient *pkgsb.Client
	var jpushController *controller.JPushController
	var imController *controller.ImController
	var realtimeController *controller.RealtimeController
	var pushUC *usecase.RealtimePushUsecase
	var sseController *controller.SseController
	var csAgentController *controller.CsAgentController
	var wsGateway *wshandler.Handler
	var queueClient *queue.Client
	var fanoutSub *queue.FanoutSubscriber
	var communityRepo *community.PostgresRepository
	var articleRepo *article.PostgresRepository
	var articleSvc *article.Service

	var accountGate gin.HandlerFunc
	var verifiedGate gin.HandlerFunc
	businessEnabled := cfg.Auth.IsLocalProvider() || cfg.Supabase.Enabled()
	if cfg.Auth.IsLocalProvider() {
		authStack := buildLocalAuthStack(db, redisClient, jwtMgr, cfg)
		localAuth := authStack.Auth
		sessionAuthUC = localAuth
		phoneOTPUC = localAuth
		wechatLoginUC = usecase.NewWeChatAuthUsecase(cfg.ThirdParty, localAuth)
		huaweiLoginUC = usecase.NewHuaweiAuthUsecase(cfg.ThirdParty, localAuth)
		accountGate = authStack.AccountGate
		verifiedGate = authStack.VerifiedGate
		profileRepo := postgres.NewProfileRepository(db)
		storeStatsRepo := postgres.NewStoreStatsRepository(db)
		profileUC = usecase.NewProfileUsecase(profileRepo, storeStatsRepo)
		profileController = controller.NewProfileController(profileUC)
		accessSvc = access.NewService(access.NewPostgresRepository(db))
		// Casbin 授权器（可选）：基于 GORM 适配器，策略持久化于 casbin_rule 表。
		// 若构造失败，仅 Warn 不中断启动，权限判定保持原有 SQL 逻辑。
		// gorm-adapter 在表不存在时会自己 CREATE TABLE —— 那是绕过 auto_migrate 闸门的 DDL，
		// 所以闸门关着且表缺失时直接不构造（表由 migrations/20260923167500 建）。
		casbinTableOK, casbinTableErr := schemaboot.HasTable(db, "casbin_rule")
		if casbinTableErr != nil {
			log.Warn("检查 casbin_rule 失败，跳过 Casbin 构造", zap.Error(casbinTableErr))
		}
		if !casbinTableOK && !cfg.Database.AutoMigrate {
			log.Info("casbin_rule 不存在且启动期 DDL 已关闭：权限判定保持原有 SQL 逻辑",
				zap.String("create_via", "make migrate-up"))
		} else if casbinEnforcer, casbinErr := authz.NewEnforcer(db); casbinErr != nil {
			log.Warn("Casbin Enforcer 构造失败，权限判定回退原有 SQL 逻辑", zap.Error(casbinErr))
		} else {
			accessSvc.SetEnforcer(casbinEnforcer)
			log.Info("Casbin Enforcer 已就绪")
		}
		pointsSvc = points.NewService(points.NewPostgresRepository(db), points.NewPointsTaskProgress(db))
		walletSvc = wallet.NewService(wallet.NewPostgresRepository(db))
		mallRepo = mall.NewPostgresRepository(db)
		mallSvc = mall.NewService(mallRepo, accessSvc, pointsSvc, walletSvc).WithLogger(log)
		membershipRepo := membership.NewPostgresRepository(db)
		// payment 只建一次实例：流水仓储要有 DB，回调核销要回调 mall 做发货。
		// （原先这里与下方各建一次、都无仓储，等于「生成即丢 out_trade_no」。）
		paymentSvc = payment.NewService(cfg.ThirdParty, payment.NewPostgresRepository(db)).WithLogger(log).
			// API 也会核销回调：「支付成功」通知与核销同事务落 outbox，由 worker relay 投递。
			WithOutbox(outbox.NewWriter(db))
		mallSvc.WithPayment(paymentSvc)
		// 商品读路径切换（P2）：mode != monolith 时走 catalog gRPC。
		if cfg.MallSplit.UseRemoteCatalog() {
			catalogAddr := strings.TrimSpace(cfg.MallSplit.CatalogAddr)
			if catalogAddr == "" {
				catalogAddr = fmt.Sprintf("127.0.0.1:%d", cfg.GRPC.Port)
			}
			if cfg.GRPC.InternalToken == "" {
				log.Warn("mall_split 已启用但 grpc.internal_token 为空：跨服务调用会被拒绝")
			}
			catalogClient, cErr := catalogclient.New(catalogAddr, cfg.MallSplit.Timeout(), cfg.GRPC.InternalToken)
			if cErr != nil {
				log.Warn("catalog 客户端创建失败，回落本地商品读路径", zap.Error(cErr))
			} else {
				mallSvc.SetRemoteCatalog(catalogClient)
				log.Info("商品读路径已切换 catalog gRPC", zap.String("addr", catalogAddr))
				// full：库存也交给 catalog（预留 → 确认 / 释放），本地不再动 locked_qty。
				// catalog 客户端不可用时不降级到本地库存：双写会比下单失败更糟。
				if cfg.MallSplit.UseRemoteOrder() {
					mallSvc.SetRemoteStock(catalogClient, cfg.MallSplit.ReserveTTL())
					log.Info("库存已切换 catalog 三段式（预留/确认/释放）",
						zap.String("reservation_ttl", cfg.MallSplit.ReserveTTL().String()))
				}
			}
		}
		huaweiVerifier := membership.NewLiveHuaweiSubscriptionVerifier(cfg.ThirdParty.HuaweiIAP)
		appleVerifier := membership.NewLiveAppleReceiptVerifier(cfg.ThirdParty.AppleIAP)
		membershipSvc = membership.NewService(membershipRepo, walletSvc, paymentSvc, huaweiVerifier, appleVerifier, cfg.AppEnv)
		communityRepo = community.NewPostgresRepository(db)
		articleRepo = article.NewPostgresRepository(db)
		shortVideoSvc = short_video.NewService(short_video.NewPostgresRepository(db), accessSvc,
			cfg.ShortVideo.ShortVideoAutoAllowUnreviewed(cfg.AppEnv), cfg.AppEnv)
		seedIfLab(labSeeds, log, "小视频种子（13400000000 / 16 条）", func() error { return short_video.EnsureSeed(db) })
		addressRepo := postgres.NewAddressRepository(db)
		addressUC := usecase.NewAddressUsecase(addressRepo)
		addressController = controller.NewAddressController(addressUC)
		homeSvc = home.NewService(home.NewPostgresRepository(db), accessSvc)
		seedIfLab(labSeeds, log, "首页待办种子（门店1）", func() error {
			return homeSvc.EnsureSeed(context.Background(), 1, "")
		})
		seedIfLab(labSeeds, log, "首页待办装箱演示（13400000000 / 1大3中4小）", func() error {
			return home.EnsurePackingDemo(db)
		})
		dealInvoiceSvc = deal_invoice.NewService(deal_invoice.NewPostgresRepository(db), accessSvc)
		seedIfLab(labSeeds, log, "成交发票种子（13400000000）", func() error { return deal_invoice.EnsureSeed(db) })
		usedCarSvc = used_car.NewService(used_car.NewPostgresRepository(db), accessSvc)
		seedIfLab(labSeeds, log, "二手车业务单种子（13400000000）", func() error { return used_car.EnsureSeed(db) })
		newCarFollowSvc = new_car_follow.NewService(new_car_follow.NewPostgresRepository(db), accessSvc)
		seedIfLab(labSeeds, log, "新车跟进档案种子（13400000000）", func() error { return new_car_follow.EnsureSeed(db) })
		afterSalesSvc = after_sales.NewService(after_sales.NewPostgresRepository(db), accessSvc)
		purchaseCalcSvc = purchase_calculator.NewService(purchase_calculator.NewPostgresRepository(db))
		seedIfLab(labSeeds, log, "购车金融产品种子", func() error { return purchase_calculator.EnsureSeed(db) })
		seedIfLab(labSeeds, log, "商城种子商品（门店1 ≥35 条）", func() error { return mall.EnsureSeed(db) })
		transactionOutbox = cfg.Elasticsearch.Enabled()
		if transactionOutbox && !db.Migrator().HasTable("search_outbox") {
			log.Warn("search_outbox 表不存在（未执行 20261211121000 迁移），交易搜索回退同步 best-effort 写 ES")
			transactionOutbox = false
		}
		transactionSvc = transaction.NewService(transaction.NewPostgresRepository(db,
			transaction.WithSearchOutbox(transactionOutbox)))
		log.Info("Auth provider=local（本机 Postgres Auth + 业务表）")
		if phones := cfg.Auth.DevTestPhones(); len(phones) > 0 {
			log.Info("测试 OTP 账号已启用（多端 session 豁免）",
				zap.Strings("phones", phones),
				zap.Int("session_whitelist_emails", len(cfg.Auth.SessionWhitelistEmails)),
			)
		}
	} else if cfg.Supabase.Enabled() {
		var err error
		sbClient, err = pkgsb.New(cfg.Supabase)
		if err != nil {
			return fmt.Errorf("初始化 Supabase 失败: %w", err)
		}
		supabaseAuthUC := usecase.NewSupabaseAuthUsecase(sbClient)
		sessionAuthUC = supabaseAuthUC
		phoneOTPUC = usecase.NewPhoneOTPUsecase(sbClient, cfg.Auth, cfg.AppEnv)
		profileRepo := sbrepo.NewProfileRepository(sbClient)
		storeStatsRepo := postgres.NewStoreStatsRepository(db)
		profileUC = usecase.NewProfileUsecase(profileRepo, storeStatsRepo)
		profileController = controller.NewProfileController(profileUC)
		transactionSvc = transaction.NewService(transaction.NewSupabaseRepository(sbClient))
		log.Info("Auth provider=supabase（认证 + profile + transactions）", zap.String("url", cfg.Supabase.URL))
	} else {
		log.Warn("未启用业务认证：请设置 auth.provider=local，或配置 SUPABASE_URL / SUPABASE_ANON_KEY")
	}

	if transactionSvc != nil && cfg.Elasticsearch.Enabled() {
		txES := transaction.NewESStore(cfg.Elasticsearch.BaseURL(),
			transaction.WithBasicAuth(cfg.Elasticsearch.Username, cfg.Elasticsearch.Password),
			transaction.WithIndexPrefix(cfg.Elasticsearch.IndexPrefixOrDefault()),
			transaction.WithTimeout(cfg.Elasticsearch.Timeout()),
		)
		if err := txES.EnsureIndex(context.Background()); err != nil {
			log.Warn("Elasticsearch transactions 索引准备失败（写路径降级，搜索可能 503）", zap.Error(err))
		} else {
			log.Info("Elasticsearch transactions 索引已就绪",
				zap.String("url", cfg.Elasticsearch.BaseURL()),
				zap.String("alias", txES.Alias()),
				zap.String("index", txES.IndexName()),
			)
			if err := txES.Ping(context.Background()); err != nil {
				log.Warn("Elasticsearch 探活失败（搜索将返回 503）", zap.Error(err))
			}
		}
		transactionSvc.SetSearchStore(txES, log)

		// outbox relay 只在本地 Postgres 写路径下启动（Supabase 仓储仍走同步 best-effort）。
		if transactionOutbox {
			relayCtx, relayCancel := context.WithCancel(context.Background())
			defer relayCancel()
			go transaction.NewOutboxRelay(db, txES, log).Run(relayCtx)
			log.Info("搜索 outbox relay 已启动")
		}
	}

	if businessEnabled {
		hub := wshandler.NewHub()
		// SSE / 客服 Agent 共用一个全局在途闸门（各自每用户名额独立计数）。
		streamGate := controller.NewStreamGate(cfg.SSE)
		ticketRepo := redisrepo.NewWSTicketRepository(redisClient)
		eventRepo := redisrepo.NewRealtimeEventRepository(redisClient)
		presenceRepo := redisrepo.NewPresenceRepository(redisClient)
		ticketUC := usecase.NewRealtimeTicketUsecase(ticketRepo, *cfg)
		syncUC := usecase.NewRealtimeSyncUsecase(eventRepo, *cfg)
		presenceUC := usecase.NewRealtimePresenceUsecase(presenceRepo, hub)
		wsGateway = wshandler.NewHandler(hub, ticketUC, presenceUC, log)

		var pushEnqueuer usecase.PushEnqueuer
		if cfg.Queue.Enabled {
			var qErr error
			queueClient, qErr = queue.NewClient(*cfg, log)
			if qErr != nil {
				return fmt.Errorf("连接 RabbitMQ 失败: %w", qErr)
			}
			// DLQ 深度只有 API 进程能暴露（Worker 无 /metrics）；采集失败则不出数。
			metrics.Registry.MustRegister(metrics.NewDepthCollector(
				"rabbitmq_dlq_messages",
				"Dead-letter queue depth for the async task queue.",
				map[string]string{"queue": queueClient.DLQ()},
				func() (float64, error) {
					depth, err := queueClient.DLQDepth()
					return float64(depth), err
				},
			))
			// 每个业务队列的堆积深度（按类型拆队列后逐个暴露；单队列模式只有一条）。
			for _, name := range queueClient.QueueNames() {
				queueName := name
				metrics.Registry.MustRegister(metrics.NewDepthCollector(
					"mq_queue_depth",
					"Messages ready in the task queue, by queue name.",
					map[string]string{"queue": queueName},
					func() (float64, error) {
						depth, err := queueClient.Depth(queueName)
						return float64(depth), err
					},
				))
			}
			pushEnqueuer = repoqueue.NewPushEnqueuer(queueClient)
			fanoutSub = queue.NewFanoutSubscriber(
				redisClient,
				cfg.Queue.PubSubChannel(),
				hub.BroadcastToUser,
				log,
			)
			go func() {
				log.Info("Redis Pub/Sub 订阅已启动", zap.String("channel", cfg.Queue.PubSubChannel()))
				if err := fanoutSub.Run(context.Background()); err != nil && err != context.Canceled {
					log.Error("Pub/Sub 订阅异常退出", zap.Error(err))
				}
			}()
			log.Info("异步队列已启用", zap.Bool("queue_enabled", true))
		}

		pushUC = usecase.NewRealtimePushUsecase(eventRepo, *cfg, hub, pushEnqueuer)
		realtimeController = controller.NewRealtimeController(ticketUC, syncUC, pushUC)
		if communityRepo != nil {
			// community 属批 3、realtime（pushUC）属批 4：本域只声明消费端最小接口
			// PushNotifier，装配处用适配器把 PushRequest 桥到 RealtimePushInput。
			// 批 4 切完 realtime 后删除适配器，直接传 realtime 域的公开 Service。
			communitySvc = community.NewService(communityRepo, communityPushAdapter{uc: pushUC}, cfg.Community.AskEveryoneInviteUserIDs)
			// 互动通知（点赞/评论/关注）走 MQ 的 notify:fanout：接口只入队，
			// worker 展开成单用户推送（可重试/死信）。队列未启用时为 nil，静默不通知。
			communitySvc.WithFanoutNotifier(repoqueue.NewFanoutNotifier(queueClient))
			// 统一评论：同一实例实现 CommentStore/CommentLookup/CommentRollout；
			// admin 能力由 access 的 platform_admin 角色派生。A/B/C 时统一 API 返回 503，
			// legacy 读写保持成对；C 仅内部 shadow 核对；D 原子切换后读/写 canonical。
			if accessSvc != nil {
				communitySvc.WithUnifiedComments(communityRepo, accessSvc)
			}
			seedIfLab(labSeeds, log, "社区话题/动态种子", func() error { return communitySvc.EnsureSeed(context.Background()) })
		}
		if articleRepo != nil && accessSvc != nil {
			articleSvc = article.NewService(articleRepo, accessSvc)
			// 文章种子：外层 IsLabAppEnv 门 + 包内 WYS_ARTICLE_LAB_SEED / _AUTHOR 双门控；
			// 作者必须是真实 active 账号，缺账号明确报错（不编造作者）。
			seedIfLab(labSeeds, log, "文章联调种子（WYS_ARTICLE_LAB_SEED=1）", func() error {
				report, err := article.EnsureSeed(context.Background(), db)
				if err != nil {
					return err
				}
				if report.Skipped {
					log.Info("文章种子跳过", zap.String("reason", report.Reason))
					return nil
				}
				return nil
			})
		}
		log.Info("Realtime WebSocket 已启用",
			zap.String("ws_path", cfg.Realtime.WsPath),
			zap.String("ws_url", cfg.Realtime.WSURL(cfg.Server.Port)),
		)

		if cfg.SSE.Enabled {
			streamProvider := buildSSEProvider(cfg.SSE, log)
			convRepo := redisrepo.NewConversationRepository(redisClient)
			limiter := usecase.NewMemoryRateLimiter(cfg.SSE.RateLimitPerUserPerMinute)
			completionUC := usecase.NewCompletionUsecase(streamProvider, convRepo, limiter, cfg.SSE)
			sseController = controller.NewSseController(completionUC, cfg.SSE, streamGate)
			log.Info("SSE completions 已启用",
				zap.String("provider", cfg.SSE.ProviderName()),
				zap.Int("conversation_ttl_seconds", cfg.SSE.ConversationTTLSeconds),
				zap.Int("max_turns", cfg.SSE.MaxTurnsOrDefault()),
				zap.Int("max_inflight", cfg.SSE.MaxInflightOrDefault()),
				zap.Int("max_inflight_per_user", cfg.SSE.MaxInflightPerUserOrDefault()),
			)
		}

		if cfg.CsAgent.Enabled {
			csOpts := make([]usecase.CsAgentOption, 0, 2)
			if r, llm := buildCsAgentRAG(cfg, log); r != nil && llm != nil {
				csOpts = append(csOpts, usecase.WithRetriever(r), usecase.WithLLM(llm))
			}
			csUC := usecase.NewCsAgentUsecase(transactionSvc, cfg.CsAgent, csOpts...)
			csAgentController = controller.NewCsAgentController(csUC, cfg.CsAgent, streamGate)
			log.Info("客服 Agent 已启用",
				zap.String("provider", cfg.CsAgent.Provider),
				zap.String("model", cfg.CsAgent.ModelName()),
				zap.Bool("rag_enabled", len(csOpts) > 0),
			)
		}
	}

	if businessEnabled {
		pushDeviceRepo := postgres.NewPushDeviceRepository(db)
		jpushClient := jpush.NewClient(jpush.Config{
			AppKey:         cfg.ThirdParty.JPushAppKey,
			MasterSecret:   cfg.ThirdParty.JPushMasterSecret,
			APNsProduction: cfg.ThirdParty.JPushAPNsProduction,
		})
		jpushUC := usecase.NewJPushUsecase(pushDeviceRepo, jpushClient)
		jpushController = controller.NewJPushController(jpushUC)
		if pushUC != nil {
			pushUC.SetOfflinePusher(jpushUC)
		}
		if cfg.ThirdParty.JPushConfigured() {
			log.Info("JPush 服务端已配置")
		} else {
			log.Info("JPush 服务端未配置（跳过真实下发；登记 API 仍可用）")
		}

		rcClient := rongcloud.NewClient(rongcloud.Config{
			AppKey:     cfg.ThirdParty.RongCloudAppKey,
			AppSecret:  cfg.ThirdParty.RongCloudAppSecret,
			APIBaseURL: cfg.ThirdParty.RongCloudAPIBaseURL,
		})
		imUserLookup := postgres.NewImUserLookupRepository(db)
		imSessionUC := usecase.NewImSessionUsecase(rcClient, imUserLookup)
		imFriendUC := usecase.NewImFriendUsecase(postgres.NewImFriendRepository(db), imUserLookup)
		imGroupUC := usecase.NewImGroupUsecase(postgres.NewImGroupRepository(db), rcClient)
		imBackupUC := usecase.NewImBackupUsecase(postgres.NewImBackupRepository(db))
		imController = controller.NewImController(imSessionUC, imFriendUC, imGroupUC, imBackupUC)
		if profileUC != nil {
			profileUC.SetStoreGroupSync(imGroupUC)
		}
		if accessSvc != nil {
			accessSvc.SetStoreGroupSync(imGroupUC)
		}
		if cfg.ThirdParty.RongCloudConfigured() {
			log.Info("融云 IM 服务端已配置")
		} else {
			log.Info("融云 IM 服务端未配置（/im/session 将返回未配置）")
		}
	}

	// 内容域：音乐 / 我的服务 / 生活服务 / 车友会 / 跟读 Feed / 行政区划。
	// 只依赖 DB；种子仅在非 prod 环境写入，避免真实环境出现演示内容。
	musicSvc := music.NewService(music.NewPostgresRepository(db))
	seedIfLab(labSeeds, log, "音乐曲目种子", func() error { return music.EnsureSeed(db) })
	mineSvc := mine_service.NewService(mine_service.NewPostgresRepository(db))
	seedIfLab(labSeeds, log, "我的服务内容种子", func() error { return mine_service.EnsureSeed(db) })
	lifeSvc := life_service.NewService(life_service.NewPostgresRepository(db))
	seedIfLab(labSeeds, log, "生活服务内容种子", func() error { return life_service.EnsureSeed(db) })
	clubSvc := club.NewService(club.NewPostgresRepository(db))
	seedIfLab(labSeeds, log, "车友会种子", func() error { return club.EnsureSeed(db) })
	transliterSvc := transliter.NewService(transliter.NewPostgresRepository(db))
	seedIfLab(labSeeds, log, "跟读 Feed 种子", func() error { return transliter.EnsureSeed(db) })
	regionSvc := region.NewService(region.NewPostgresRepository(db))
	seedIfLab(labSeeds, log, "行政区划种子", func() error { return region.EnsureSeed(db) })

	// 蓝牙设备域：只依赖 DB（绑定表 + 遥测表由 migrations/ 建，不在启动期建表）。
	deviceSvc := device.NewService(device.NewPostgresRepository(db))

	userHandler := handler.NewUserHandler(sessionAuthUC, deviceSessionUC, phoneOTPUC, wechatLoginUC, huaweiLoginUC)

	// paymentSvc 在业务装配段已建好（带流水仓储），此处不再另起无仓储实例。

	var analyticsUC *usecase.AnalyticsUsecase
	analyticsRepo := postgres.NewAnalyticsRepository(db)
	analyticsUC = usecase.NewAnalyticsUsecase(analyticsRepo)
	seedIfLab(labSeeds, log, "analytics 演示数据", func() error {
		return analyticsUC.EnsureSeedData(context.Background())
	})

	// 业务会话中间件在装配层构造一次，既给 router.Setup 里的遗留路由用，
	// 也给各域 Router 用（域内 sessionAuth 为 nil 时会跳过注册）。
	var sessionAuth gin.HandlerFunc
	if businessEnabled && deviceSessionUC != nil {
		if cfg.Auth.IsLocalProvider() {
			sessionAuth = middleware.LocalSessionAuth(jwtMgr, deviceSessionUC)
		} else {
			sessionAuth = middleware.SupabaseSessionAuth(cfg.Supabase, deviceSessionUC)
		}
	}

	// 批 1 已切片的域路由（各自 Register + 自带 auth 链）。
	// sessionAuth 为 nil 时域内跳过，无需在此判 businessAuth。
	var domainRouters []shared.Registrable
	if accessSvc != nil {
		domainRouters = append(domainRouters, access.NewRouter(accessSvc, sessionAuth, accountGate))
	}
	if homeSvc != nil {
		domainRouters = append(domainRouters, home.NewRouter(homeSvc, sessionAuth, accountGate))
	}
	if pointsSvc != nil {
		domainRouters = append(domainRouters, points.NewRouter(pointsSvc, sessionAuth, accountGate))
	}
	if walletSvc != nil {
		domainRouters = append(domainRouters, wallet.NewRouter(walletSvc, sessionAuth, accountGate))
	}

	// 批 2 已切片的汽车业务 5 域路由。
	// purchase_calculator 是公开域（无身份、无 SessionAuth），只在本地
	// provider 下装配 —— 与切片前 registerPurchaseCalculatorRoutes 的
	// `IsLocalProvider()` 门控一致（该 Service 只在本地分支构造）。
	if usedCarSvc != nil {
		domainRouters = append(domainRouters, used_car.NewRouter(usedCarSvc, sessionAuth, accountGate))
	}
	if newCarFollowSvc != nil {
		domainRouters = append(domainRouters, new_car_follow.NewRouter(newCarFollowSvc, sessionAuth, accountGate))
	}
	if afterSalesSvc != nil {
		domainRouters = append(domainRouters, after_sales.NewRouter(afterSalesSvc, sessionAuth, accountGate))
	}
	if dealInvoiceSvc != nil {
		domainRouters = append(domainRouters, deal_invoice.NewRouter(dealInvoiceSvc, sessionAuth, accountGate))
	}
	if purchaseCalcSvc != nil {
		domainRouters = append(domainRouters, purchase_calculator.NewRouter(purchaseCalcSvc))
	}

	// 批 3 已切片的电商 + 社区 6 域路由。
	// mall / membership / community / short_video 切片前由 router.Setup 里的
	// `opts.Config.Auth.IsLocalProvider()` 门控（仅本地 provider 注册），装配层
	// 保持同一门控：只在本地分支构造了 Service，故此处按 svc != nil 判断即可。
	// transaction / payment 为 businessAuth 门控，本地与 supabase 两种 provider
	// 都会构造 Service。
	if mallSvc != nil {
		domainRouters = append(domainRouters, mall.NewRouter(mallSvc, sessionAuth, accountGate))
	}
	if membershipSvc != nil {
		domainRouters = append(domainRouters, membership.NewRouter(membershipSvc, sessionAuth, accountGate))
	}
	if communitySvc != nil {
		domainRouters = append(domainRouters, community.NewRouter(communitySvc, sessionAuth, accountGate, labSeeds))
	}
	if articleSvc != nil {
		domainRouters = append(domainRouters, article.NewRouter(articleSvc, sessionAuth, accountGate))
	}
	if shortVideoSvc != nil {
		domainRouters = append(domainRouters, short_video.NewRouter(shortVideoSvc, sessionAuth, accountGate))
	}
	if transactionSvc != nil {
		domainRouters = append(domainRouters, transaction.NewRouter(transactionSvc, sessionAuth, accountGate))
	}
	if paymentSvc != nil {
		domainRouters = append(domainRouters, payment.NewRouter(paymentSvc, sessionAuth, accountGate))
	}

	// 内容域路由（音乐 / 我的服务 / 生活服务 / 车友会 / 跟读 Feed / 行政区划）。
	domainRouters = append(domainRouters,
		music.NewRouter(musicSvc, sessionAuth, accountGate),
		mine_service.NewRouter(mineSvc, sessionAuth, accountGate),
		life_service.NewRouter(lifeSvc, sessionAuth, accountGate),
		club.NewRouter(clubSvc, sessionAuth, accountGate),
		transliter.NewRouter(transliterSvc, sessionAuth, accountGate),
		region.NewRouter(regionSvc, sessionAuth, accountGate),
		// 蓝牙设备域：sessionAuth 为 nil（业务认证未启用）时域内跳过注册。
		device.NewRouter(deviceSvc, sessionAuth, accountGate),
	)

	engine := router.Setup(router.Options{
		Log:                log,
		Mode:               cfg.Server.Mode,
		JWTManager:         jwtMgr,
		UserHandler:        userHandler,
		ProfileController:  profileController,
		AddressController:  addressController,
		RealtimeController: realtimeController,
		JPushController:    jpushController,
		ImController:       imController,
		SseController:      sseController,
		CsAgentController:  csAgentController,
		WSHandler:          wsGateway,
		Config:             *cfg,
		Supabase:           cfg.Supabase,
		DeviceSessionUC:    deviceSessionUC,
		AccountGate:        accountGate,
		VerifiedGate:       verifiedGate,
		SessionAuth:        sessionAuth,
		DomainRouters:      domainRouters,
	})
	server := &http.Server{
		Addr:              net.JoinHostPort(cfg.Server.Host, fmt.Sprint(cfg.Server.Port)),
		Handler:           engine,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Info("HTTP 服务启动", zap.Int("port", cfg.Server.Port), zap.String("env", cfg.AppEnv))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal("HTTP 服务异常退出", zap.Error(err))
		}
	}()

	var grpcServer *grpcdelivery.Server
	if cfg.GRPC.Enabled && analyticsUC != nil && deviceSessionUC != nil && businessEnabled {
		var catalogServer *grpcdelivery.CatalogServer
		var orderServer *grpcdelivery.OrderServer
		if mallSvc != nil {
			catalogServer = grpcdelivery.NewCatalogServer(mallSvc, mallRepo, mall.NewReservationRepository(db))
			orderServer = grpcdelivery.NewOrderServer(mallSvc, mallRepo)
		}
		var authenticator *grpcauth.Authenticator
		if cfg.Auth.IsLocalProvider() {
			authenticator = grpcauth.NewLocal(jwtMgr, deviceSessionUC)
		} else if cfg.Supabase.Enabled() {
			authenticator = grpcauth.NewSupabase(cfg.Supabase, deviceSessionUC)
		}
		if authenticator != nil {
			// 内部服务调用放行（catalog/order 互调）：token 为空则不启用。
			authenticator.WithInternalToken(cfg.GRPC.InternalToken)
			gs, err := grpcdelivery.NewServer(grpcdelivery.Options{
				Port:          cfg.GRPC.Port,
				Log:           log,
				Authenticator: authenticator,
				AnalyticsUC:   analyticsUC,
				Catalog:       catalogServer,
				Order:         orderServer,
			})
			if err != nil {
				return fmt.Errorf("初始化 gRPC 失败: %w", err)
			}
			grpcServer = gs
			go func() {
				if err := grpcServer.Serve(); err != nil {
					log.Fatal("gRPC 服务异常退出", zap.Error(err))
				}
			}()
		} else {
			log.Warn("gRPC 已启用但缺少鉴权后端，跳过启动")
		}
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Info("收到关机信号，开始优雅关闭...")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if grpcServer != nil {
		grpcServer.GracefulStop()
		log.Info("gRPC 已关闭")
	}

	if queueClient != nil {
		if err := queueClient.Close(); err != nil {
			log.Warn("关闭 RabbitMQ 客户端失败", zap.Error(err))
		}
	}

	if err := server.Shutdown(ctx); err != nil {
		return fmt.Errorf("优雅关机失败: %w", err)
	}
	log.Info("服务已关闭")
	return nil
}

// buildSSEProvider 按配置装配 StreamProvider；openai_compatible 无 key 时回退 mock 并打日志。
func buildSSEProvider(sseCfg config.SSEConfig, log *zap.Logger) provider.StreamProvider {
	switch sseCfg.ProviderName() {
	case config.SSEProviderOpenAICompatible:
		p := llmrepo.NewOpenAICompatibleProvider(llmrepo.OpenAICompatibleConfig{
			BaseURL: sseCfg.OpenAI.BaseURL,
			APIKey:  sseCfg.OpenAI.APIKey,
			Model:   sseCfg.OpenAI.Model,
			Timeout: sseCfg.RequestTimeout(),
		})
		if strings.TrimSpace(sseCfg.OpenAI.APIKey) == "" {
			log.Warn("sse.provider=openai_compatible 但未配置 SSE_OPENAI_API_KEY，回退 mock（未配置 LLM，回复为内置样例）",
				zap.String("status", "degraded"),
				zap.String("inventory", "docs/placeholder-inventory.md"),
			)
			return llmrepo.NewMockStreamProvider()
		}
		log.Info("SSE Provider=openai_compatible", zap.String("model", sseCfg.OpenAI.Model))
		return p
	default:
		log.Warn("SSE Provider=mock（未配置 LLM，回复为内置样例）",
			zap.String("status", "degraded"),
			zap.String("inventory", "docs/placeholder-inventory.md"),
		)
		return llmrepo.NewMockStreamProvider()
	}
}

// buildCsAgentRAG 装配客服 RAG：本地 KB → 向量化（thunder 聚焦子包优先 / app 原生回落）→
// Elasticsearch 检索 + LLM 生成。任何环节不可用则返回 (nil, nil)，CsAgent 自动回落模板。
// 装配失败不致命：仅关闭 RAG，不影响客服模板路径。
func buildCsAgentRAG(cfg *config.Config, log *zap.Logger) (provider.Retriever, provider.StreamProvider) {
	if !cfg.RAG.EnabledOrDefault() || !cfg.Elasticsearch.Enabled() {
		return nil, nil
	}
	ctx := context.Background()

	// embedding 凭据：RAG 配置优先，回落到 SSE_OPENAI_*（零新增环境变量）。
	embBase := strings.TrimSpace(cfg.RAG.EmbeddingBaseURL)
	if embBase == "" {
		embBase = cfg.SSE.OpenAI.BaseURL
	}
	embKey := strings.TrimSpace(cfg.RAG.EmbeddingAPIKey)
	if embKey == "" {
		embKey = cfg.SSE.OpenAI.APIKey
	}
	embModel := cfg.RAG.EmbeddingModelOrDefault()

	var emb provider.EmbeddingProvider
	te, terr := rag.NewThunderEmbedding(ctx, embBase, embKey, embModel)
	if terr != nil {
		if embKey == "" {
			log.Warn("RAG 未配置 embedding API Key（RAG_EMBEDDING_API_KEY / SSE_OPENAI_API_KEY），RAG 关闭", zap.Error(terr))
			return nil, nil
		}
		log.Warn("RAG thunder embedding 不可用，回退原生 /embeddings 客户端", zap.Error(terr))
		emb = rag.NewNativeEmbedding(embBase, embKey, embModel)
	} else {
		emb = te
	}

	// 向量库（手写 ES dense_vector + kNN）。
	store := rag.NewESVectorStore(cfg.Elasticsearch.BaseURL(), cfg.RAG.IndexNameOrDefault())
	if err := store.EnsureIndex(ctx); err != nil {
		log.Warn("RAG ES 索引创建失败，RAG 关闭", zap.Error(err))
		return nil, nil
	}

	// 生成用 LLM：需 SSE_OPENAI_API_KEY；缺失则仅检索可用、生成回落模板。
	if strings.TrimSpace(cfg.SSE.OpenAI.APIKey) == "" {
		log.Warn("RAG 生成需要 SSE_OPENAI_API_KEY，未配置则 RAG 检索可用但生成回落模板")
		return nil, nil
	}
	llm := llmrepo.NewOpenAICompatibleProvider(llmrepo.OpenAICompatibleConfig{
		BaseURL: cfg.SSE.OpenAI.BaseURL,
		APIKey:  cfg.SSE.OpenAI.APIKey,
		Model:   cfg.SSE.OpenAI.Model,
		Timeout: cfg.SSE.RequestTimeout(),
		SystemPrompt: "你是本 App / 4S 场景的客服助手。请仅依据「知识库」与「用户交易检索」结果，用简洁中文、纯文本回答用户问题；" +
			"知识库未覆盖时礼貌说明无法回答，不要编造。",
	})

	retriever := rag.NewESRetriever(store, emb, cfg.RAG.TopKOrDefault())

	// 启动期同步建索引（best-effort），失败不致命。
	n, ierr := rag.IndexKB(ctx, cfg.RAG.KBDirOrDefault(), emb, store, cfg.RAG.ChunkSizeOrDefault(), cfg.RAG.ChunkOverlapOrDefault())
	if ierr != nil {
		log.Warn("RAG 初始索引失败（运行时检索可能为 0 结果）", zap.Error(ierr))
	} else {
		log.Info("RAG 初始索引完成", zap.Int("chunks", n), zap.String("kb_dir", cfg.RAG.KBDirOrDefault()))
	}

	// 周期重建索引（rag.reindex_interval_seconds > 0 时）。
	if iv := cfg.RAG.ReindexIntervalOrDefault(); iv > 0 {
		go runRAGReindexer(context.Background(), iv, cfg.RAG, emb, store, log)
	}
	return retriever, llm
}

// runRAGReindexer 按固定间隔重建 KB 索引；ctx 取消即退出。
func runRAGReindexer(ctx context.Context, interval time.Duration, ragCfg config.RAGConfig, emb provider.EmbeddingProvider, store repository.VectorRepository, log *zap.Logger) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := rag.IndexKB(ctx, ragCfg.KBDirOrDefault(), emb, store, ragCfg.ChunkSizeOrDefault(), ragCfg.ChunkOverlapOrDefault())
			if err != nil {
				log.Warn("RAG 周期重建索引失败", zap.Error(err))
			} else {
				log.Info("RAG 周期重建索引完成", zap.Int("chunks", n))
			}
		}
	}
}

// seedIfLab 演示种子统一入口：正式环境（APP_ENV=prod/production）跳过，
// 避免启动往真实库写 13400000000 一类假数据（parity-p0-5）。
func seedIfLab(lab bool, log *zap.Logger, label string, fn func() error) {
	if !lab {
		log.Info("跳过演示种子（APP_ENV 非联调环境）", zap.String("seed", label))
		return
	}
	if err := fn(); err != nil {
		log.Warn(label+" 写入失败", zap.Error(err))
		return
	}
	log.Info(label + " 已就绪")
}

// autoMigrate 自动迁移数据库表结构。
func autoMigrate(db *gorm.DB) error {
	var dataType string
	_ = db.Raw(`
		SELECT data_type FROM information_schema.columns
		WHERE table_schema = CURRENT_SCHEMA()
		  AND table_name = 'transactions'
		  AND column_name = 'user_id'
	`).Scan(&dataType).Error
	if dataType == "bigint" || dataType == "integer" {
		if err := db.Exec(`ALTER TABLE transactions RENAME TO transactions_legacy_uint`).Error; err != nil {
			return fmt.Errorf("重命名旧 transactions 失败: %w", err)
		}
	}
	if err := postgres.ConsolidateLocalUsers(db); err != nil {
		return err
	}
	if err := db.AutoMigrate(
		&entity.User{},
		&entity.AuthRefreshToken{},
		&entity.AuthEmailToken{},
		&entity.AuthLoginAudit{},
		&entity.Transaction{},
		&entity.TransactionRecord{},
		&entity.AnalyticsRecord{},
		&entity.WysUserStoreStats{},
		&entity.WysTopic{},
		&entity.WysPost{},
		&entity.WysPostLike{},
		&entity.WysPostComment{},
		&entity.WysUserFollow{},
		&entity.WysShortVideo{},
		&entity.WysShortVideoLike{},
	); err != nil {
		return fmt.Errorf("自动迁移失败: %w", err)
	}
	return nil
}

// communityPushAdapter 把 usecase.RealtimePushUsecase 适配成 community.PushNotifier。
//
// community 域属批 3、realtime 域属批 4。为免过早切片 realtime 引发大爆炸，
// community 侧只声明消费端所需的最小接口（PushRequest / PushNotifier），
// 由本适配器做逐字段拷贝。批 4 切完 realtime 后删除本类型，直接把 realtime
// 域的公开 Service 传进 community.NewService。
//
// 字段名刻意保持与 RealtimePushInput 一致（尤其 Name），避免桥接时错位。
type communityPushAdapter struct {
	uc *usecase.RealtimePushUsecase
}

// Notify 实现 community.PushNotifier。
func (a communityPushAdapter) Notify(ctx context.Context, req community.PushRequest) error {
	_, err := a.uc.PushToUser(ctx, usecase.RealtimePushInput{
		UserID: req.UserID,
		Topic:  req.Topic,
		Title:  req.Title,
		Body:   req.Body,
		Name:   req.Name,
		Extra:  req.Extra,
	})
	return err
}

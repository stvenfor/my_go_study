// assembly.go 依赖装配层：配置 → 各域 Service/Controller → 路由引擎 → gRPC。
//
// 拆分前这些代码全部堆在 main.go 的 run() 里（约 560 行），与进程生命周期
// （监听、信号、优雅关闭）混在一起。现在按阶段拆开，每阶段只做一件事：
//
//	buildIdentity      认证/身份（local / supabase 二选一）、profile、两道 gate
//	buildDomains       业务域 Service（本地分支 + 内容域 + 交易搜索）
//	buildRealtime      WebSocket / 推送 / SSE / 客服 Agent / 社区 + 文章
//	buildNotifications JPush / 融云 IM
//	buildEngine        SessionAuth 链 + 各域 Router + router.Setup
//	buildGRPC          catalog / order / analytics gRPC 服务端
//
// 阶段之间只通过 wiring 字段传递，字段按阶段先后填充，不跨阶段回读。
// 启动顺序与分层见 docs/architecture/overview.md §4
package main

import (
	"fmt"

	"app/internal/delivery/http/controller"
	"app/internal/delivery/http/handler"
	"app/internal/delivery/http/middleware"
	"app/internal/delivery/http/router"
	wshandler "app/internal/delivery/ws"

	"app/internal/access"
	"app/internal/after_sales"
	"app/internal/article"
	"app/internal/bootstrap"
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
	"app/internal/payment"
	"app/internal/points"
	"app/internal/purchase_calculator"
	"app/internal/realtime"
	"app/internal/region"
	"app/internal/schemaboot"
	"app/internal/shared"
	"app/internal/short_video"
	"app/internal/transaction"
	"app/internal/transliter"
	"app/internal/used_car"
	"app/internal/wallet"

	"app/internal/analytics"
	"app/internal/auth"
	grpcdelivery "app/internal/delivery/grpc"
	grpcauth "app/internal/delivery/grpc/interceptor"
	"app/internal/profile"
	"app/internal/repository/postgres"
	redisrepo "app/internal/repository/redis"
	sbrepo "app/internal/repository/supabase"
	"common/config"
	jwtmanager "common/jwt"
	"core/queue"
	pkgsb "core/supabase"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// wiring 装配过程的半成品状态。字段按阶段填充：
// identity → domains → realtime → notifications → engine → grpc。
type wiring struct {
	cfg      *config.Config
	log      *zap.Logger
	db       *gorm.DB
	redis    *redis.Client
	jwt      *jwtmanager.Manager
	labSeeds bool

	businessEnabled bool

	// ---- identity ----
	deviceSessionUC   *auth.DeviceSessionUsecase
	sessionAuthUC     auth.SessionAuth
	phoneOTPUC        auth.PhoneOTPAuth
	wechatLoginUC     auth.WeChatLoginAuth
	huaweiLoginUC     auth.HuaweiLoginAuth
	profileUC         *profile.ProfileUsecase
	profileController *controller.ProfileController
	addressController *controller.AddressController
	sbClient          *pkgsb.Client
	accountGate       gin.HandlerFunc
	verifiedGate      gin.HandlerFunc

	// ---- domains（批 1 通用域）----
	accessSvc *access.Service
	homeSvc   *home.Service
	pointsSvc *points.Service
	walletSvc *wallet.Service

	// ---- domains（批 2 汽车业务域）----
	usedCarSvc      *used_car.Service
	newCarFollowSvc *new_car_follow.Service
	afterSalesSvc   *after_sales.Service
	dealInvoiceSvc  *deal_invoice.Service
	purchaseCalcSvc *purchase_calculator.Service

	// ---- domains（批 3 电商 + 社区域）----
	mallSvc *mall.Service
	// mallRepo 单独持有：catalog gRPC server 的批量 SKU 查询需要直接读仓储。
	mallRepo          mall.Repository
	membershipSvc     *membership.Service
	paymentSvc        *payment.Service
	communitySvc      *community.Service
	articleSvc        *article.Service
	shortVideoSvc     *short_video.Service
	transactionSvc    *transaction.Service
	transactionOutbox bool
	communityRepo     *community.PostgresRepository
	articleRepo       *article.PostgresRepository

	// ---- domains（内容域 + 分析）----
	musicSvc      *music.Service
	mineSvc       *mine_service.Service
	lifeSvc       *life_service.Service
	clubSvc       *club.Service
	transliterSvc *transliter.Service
	regionSvc     *region.Service
	deviceSvc     *device.Service
	analyticsUC   *analytics.AnalyticsUsecase

	// ---- realtime / notifications ----
	hub                *wshandler.Hub
	pushUC             *realtime.PushUsecase
	realtimeController *controller.RealtimeController
	sseController      *controller.SseController
	csAgentController  *controller.CsAgentController
	wsGateway          *wshandler.Handler
	jpushController    *controller.JPushController
	imController       *controller.ImController
	queueClient        *queue.Client

	// stops 装配阶段申请的长期资源清理函数（后台 goroutine 的 cancel），
	// 由 appRuntime.close 逆序执行。
	stops []func()
}

// appRuntime 装配完成后的进程运行体：serve() 负责监听与优雅关闭，
// close() 负责释放装配阶段申请的长期资源。
type appRuntime struct {
	cfg    *config.Config
	log    *zap.Logger
	engine *gin.Engine
	grpc   *grpcdelivery.Server
	queue  *queue.Client
	stops  []func()
}

// close 逆序执行装配阶段注册的清理函数（目前只有 outbox relay 的 cancel）。
func (rt *appRuntime) close() {
	for i := len(rt.stops) - 1; i >= 0; i-- {
		rt.stops[i]()
	}
}

// assemble 按阶段装配整个应用。任一步失败都返回错误，由 main 打印并退出。
func assemble(cfg *config.Config, log *zap.Logger, db *gorm.DB, redisClient *redis.Client, jwtMgr *jwtmanager.Manager) (*appRuntime, error) {
	w := &wiring{
		cfg:      cfg,
		log:      log,
		db:       db,
		redis:    redisClient,
		jwt:      jwtMgr,
		labSeeds: config.IsLabAppEnv(cfg.AppEnv),
		// 演示种子只在联调/开发 APP_ENV 下自动执行（parity-p0-5）：正式环境启动
		// 不得往真实库里写 13400000000 这类假数据。
		deviceSessionUC: auth.NewDeviceSessionUsecase(redisrepo.NewSessionRepository(redisClient), cfg.Auth, cfg.AppEnv),
	}

	if err := w.buildIdentity(); err != nil {
		return nil, err
	}
	w.buildDomains()
	if err := w.buildRealtime(); err != nil {
		return nil, err
	}
	w.buildNotifications()

	engine := w.buildEngine()
	grpcServer, err := w.buildGRPC()
	if err != nil {
		return nil, err
	}

	return &appRuntime{
		cfg:    cfg,
		log:    log,
		engine: engine,
		grpc:   grpcServer,
		queue:  w.queueClient,
		stops:  w.stops,
	}, nil
}

// bootSchema 启动期唯一 DDL 入口（parity-p0-1）：auto_migrate=false 时这里一条 DDL
// 都不跑，只校验 schema_migrations 版本，落后即拒绝启动。
func bootSchema(cfg *config.Config, db *gorm.DB, log *zap.Logger) error {
	return schemaboot.Boot(db, schemaboot.Options{
		AppEnv:        cfg.AppEnv,
		AutoMigrate:   cfg.Database.AutoMigrate,
		VersionCheck:  cfg.Database.SchemaVersionCheck,
		MigrationsDir: cfg.Database.MigrationsDir,
		Required: []schemaboot.Step{
			{Name: "核心建表链（AutoMigrate + 内嵌 SQL）", Fn: func() error { return bootstrap.Migrate(db) }},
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
	}, log)
}

// buildIdentity 组装认证/身份子系统：local 与 supabase 互斥，二者都没有时只留
// 内容域（无需身份）可用。
func (w *wiring) buildIdentity() error {
	w.businessEnabled = w.cfg.Auth.IsLocalProvider() || w.cfg.Supabase.Enabled()
	switch {
	case w.cfg.Auth.IsLocalProvider():
		authStack := buildLocalAuthStack(w.db, w.redis, w.jwt, w.cfg)
		localAuth := authStack.Auth
		w.sessionAuthUC = localAuth
		w.phoneOTPUC = localAuth
		w.wechatLoginUC = auth.NewWeChatAuthUsecase(w.cfg.ThirdParty, localAuth)
		w.huaweiLoginUC = auth.NewHuaweiAuthUsecase(w.cfg.ThirdParty, localAuth)
		w.accountGate = authStack.AccountGate
		w.verifiedGate = authStack.VerifiedGate
		w.profileUC = profile.NewProfileUsecase(
			postgres.NewProfileRepository(w.db),
			postgres.NewStoreStatsRepository(w.db),
		)
		w.profileController = controller.NewProfileController(w.profileUC)
		w.log.Info("Auth provider=local（本机 Postgres Auth + 业务表）")
		if phones := w.cfg.Auth.DevTestPhones(); len(phones) > 0 {
			w.log.Info("测试 OTP 账号已启用（多端 session 豁免）",
				zap.Strings("phones", phones),
				zap.Int("session_whitelist_emails", len(w.cfg.Auth.SessionWhitelistEmails)),
			)
		}
	case w.cfg.Supabase.Enabled():
		sbClient, err := pkgsb.New(w.cfg.Supabase)
		if err != nil {
			return fmt.Errorf("初始化 Supabase 失败: %w", err)
		}
		w.sbClient = sbClient
		w.sessionAuthUC = auth.NewSupabaseAuthUsecase(sbClient)
		w.phoneOTPUC = auth.NewPhoneOTPUsecase(sbClient, w.cfg.Auth, w.cfg.AppEnv)
		w.profileUC = profile.NewProfileUsecase(
			sbrepo.NewProfileRepository(sbClient),
			postgres.NewStoreStatsRepository(w.db),
		)
		w.profileController = controller.NewProfileController(w.profileUC)
		w.log.Info("Auth provider=supabase（认证 + profile + transactions）", zap.String("url", w.cfg.Supabase.URL))
	default:
		w.log.Warn("未启用业务认证：请设置 auth.provider=local，或配置 SUPABASE_URL / SUPABASE_ANON_KEY")
	}
	return nil
}

// buildEngine 组装 HTTP 引擎：业务会话中间件 → 各域 Router → router.Setup。
func (w *wiring) buildEngine() *gin.Engine {
	userHandler := handler.NewUserHandler(w.sessionAuthUC, w.deviceSessionUC, w.phoneOTPUC, w.wechatLoginUC, w.huaweiLoginUC)

	// 业务会话中间件在装配层构造一次，既给 router.Setup 里的遗留路由用，
	// 也给各域 Router 用（域内 sessionAuth 为 nil 时会跳过注册）。
	var sessionAuth gin.HandlerFunc
	if w.businessEnabled && w.deviceSessionUC != nil {
		if w.cfg.Auth.IsLocalProvider() {
			sessionAuth = middleware.LocalSessionAuth(w.jwt, w.deviceSessionUC)
		} else {
			sessionAuth = middleware.SupabaseSessionAuth(w.cfg.Supabase, w.deviceSessionUC)
		}
	}

	return router.Setup(router.Options{
		Log:                w.log,
		Mode:               w.cfg.Server.Mode,
		JWTManager:         w.jwt,
		UserHandler:        userHandler,
		ProfileController:  w.profileController,
		AddressController:  w.addressController,
		RealtimeController: w.realtimeController,
		JPushController:    w.jpushController,
		ImController:       w.imController,
		SseController:      w.sseController,
		CsAgentController:  w.csAgentController,
		WSHandler:          w.wsGateway,
		Config:             *w.cfg,
		Supabase:           w.cfg.Supabase,
		DeviceSessionUC:    w.deviceSessionUC,
		AccountGate:        w.accountGate,
		VerifiedGate:       w.verifiedGate,
		SessionAuth:        sessionAuth,
		DomainRouters:      w.domainRouters(sessionAuth),
	})
}

// domainRouters 收集各域路由模块。sessionAuth 为 nil（业务认证未启用）时域内
// 自行跳过注册，因此这里只需按 Service 是否为 nil 判断。
func (w *wiring) domainRouters(sessionAuth gin.HandlerFunc) []shared.Registrable {
	var routers []shared.Registrable

	// 批 1：通用域。
	if w.accessSvc != nil {
		routers = append(routers, access.NewRouter(w.accessSvc, sessionAuth, w.accountGate))
	}
	if w.homeSvc != nil {
		routers = append(routers, home.NewRouter(w.homeSvc, sessionAuth, w.accountGate))
	}
	if w.pointsSvc != nil {
		routers = append(routers, points.NewRouter(w.pointsSvc, sessionAuth, w.accountGate))
	}
	if w.walletSvc != nil {
		routers = append(routers, wallet.NewRouter(w.walletSvc, sessionAuth, w.accountGate))
	}

	// 批 2：汽车业务域。purchase_calculator 是公开域（无身份、无 SessionAuth），
	// 只在本地 provider 下构造 Service，故此处按 svc != nil 判断即可。
	if w.usedCarSvc != nil {
		routers = append(routers, used_car.NewRouter(w.usedCarSvc, sessionAuth, w.accountGate))
	}
	if w.newCarFollowSvc != nil {
		routers = append(routers, new_car_follow.NewRouter(w.newCarFollowSvc, sessionAuth, w.accountGate))
	}
	if w.afterSalesSvc != nil {
		routers = append(routers, after_sales.NewRouter(w.afterSalesSvc, sessionAuth, w.accountGate))
	}
	if w.dealInvoiceSvc != nil {
		routers = append(routers, deal_invoice.NewRouter(w.dealInvoiceSvc, sessionAuth, w.accountGate))
	}
	if w.purchaseCalcSvc != nil {
		routers = append(routers, purchase_calculator.NewRouter(w.purchaseCalcSvc))
	}

	// 批 3：电商 + 社区域。mall / membership / community / short_video 切片前由
	// router.Setup 里的 IsLocalProvider 门控，装配层保持同一门控（只在本地分支
	// 构造 Service）；transaction / payment 为 businessAuth 门控，两种 provider 都有。
	if w.mallSvc != nil {
		routers = append(routers, mall.NewRouter(w.mallSvc, sessionAuth, w.accountGate))
	}
	if w.membershipSvc != nil {
		routers = append(routers, membership.NewRouter(w.membershipSvc, sessionAuth, w.accountGate))
	}
	if w.communitySvc != nil {
		routers = append(routers, community.NewRouter(w.communitySvc, sessionAuth, w.accountGate, w.labSeeds))
	}
	if w.articleSvc != nil {
		routers = append(routers, article.NewRouter(w.articleSvc, sessionAuth, w.accountGate))
	}
	if w.shortVideoSvc != nil {
		routers = append(routers, short_video.NewRouter(w.shortVideoSvc, sessionAuth, w.accountGate))
	}
	if w.transactionSvc != nil {
		routers = append(routers, transaction.NewRouter(w.transactionSvc, sessionAuth, w.accountGate))
	}
	if w.paymentSvc != nil {
		routers = append(routers, payment.NewRouter(w.paymentSvc, sessionAuth, w.accountGate))
	}

	// 内容域 + 蓝牙设备域：只依赖 DB，sessionAuth 为 nil 时域内跳过注册。
	routers = append(routers,
		music.NewRouter(w.musicSvc, sessionAuth, w.accountGate),
		mine_service.NewRouter(w.mineSvc, sessionAuth, w.accountGate),
		life_service.NewRouter(w.lifeSvc, sessionAuth, w.accountGate),
		club.NewRouter(w.clubSvc, sessionAuth, w.accountGate),
		transliter.NewRouter(w.transliterSvc, sessionAuth, w.accountGate),
		region.NewRouter(w.regionSvc, sessionAuth, w.accountGate),
		device.NewRouter(w.deviceSvc, sessionAuth, w.accountGate),
	)

	return routers
}

// buildGRPC 组装 gRPC 服务端（可选）：只有配置开启、分析用例与鉴权后端都就绪时启动。
func (w *wiring) buildGRPC() (*grpcdelivery.Server, error) {
	if !w.cfg.GRPC.Enabled || w.analyticsUC == nil || w.deviceSessionUC == nil || !w.businessEnabled {
		return nil, nil
	}

	var catalogServer *grpcdelivery.CatalogServer
	var orderServer *grpcdelivery.OrderServer
	if w.mallSvc != nil {
		catalogServer = grpcdelivery.NewCatalogServer(w.mallSvc, w.mallRepo, mall.NewReservationRepository(w.db))
		orderServer = grpcdelivery.NewOrderServer(w.mallSvc, w.mallRepo)
	}

	var authenticator *grpcauth.Authenticator
	if w.cfg.Auth.IsLocalProvider() {
		authenticator = grpcauth.NewLocal(w.jwt, w.deviceSessionUC)
	} else if w.cfg.Supabase.Enabled() {
		authenticator = grpcauth.NewSupabase(w.cfg.Supabase, w.deviceSessionUC)
	}
	if authenticator == nil {
		w.log.Warn("gRPC 已启用但缺少鉴权后端，跳过启动")
		return nil, nil
	}

	// 内部服务调用放行（catalog/order 互调）：token 为空则不启用。
	authenticator.WithInternalToken(w.cfg.GRPC.InternalToken)
	gs, err := grpcdelivery.NewServer(grpcdelivery.Options{
		Port:          w.cfg.GRPC.Port,
		Log:           w.log,
		Authenticator: authenticator,
		AnalyticsUC:   w.analyticsUC,
		Catalog:       catalogServer,
		Order:         orderServer,
	})
	if err != nil {
		return nil, fmt.Errorf("初始化 gRPC 失败: %w", err)
	}
	return gs, nil
}

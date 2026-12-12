// assembly_domains.go 业务域 Service 装配。
//
// 分两段：
//   - 本地分支：access / 商城 / 会员 / 支付 / 社区 / 内容等全部业务域（Supabase 分支
//     只有 profile + transactions，其余域依赖本机 Postgres 业务表）；
//   - 公共段：交易搜索（ES 索引 + outbox relay）与只依赖 DB 的内容域。
package main

import (
	"context"
	"fmt"
	"strings"

	"app/internal/access"
	"app/internal/after_sales"
	"app/internal/analytics"
	"app/internal/article"
	"app/internal/bootstrap"
	catalogclient "app/internal/client/catalog"
	"app/internal/club"
	"app/internal/community"
	"app/internal/deal_invoice"
	"app/internal/delivery/http/controller"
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
	"app/internal/profile"
	"app/internal/purchase_calculator"
	"app/internal/region"
	"app/internal/repository/postgres"
	"app/internal/schemaboot"
	"app/internal/short_video"
	"app/internal/transaction"
	"app/internal/transliter"
	"app/internal/used_car"
	"app/internal/wallet"
	"core/authz"
	"go.uber.org/zap"
)

// buildDomains 组装业务域 Service。
func (w *wiring) buildDomains() {
	if w.cfg.Auth.IsLocalProvider() {
		w.buildLocalDomains()
	} else if w.cfg.Supabase.Enabled() {
		w.transactionSvc = transaction.NewService(transaction.NewSupabaseRepository(w.sbClient))
	}
	w.wireTransactionSearch()
	w.buildContentDomains()
}

// buildLocalDomains 本地 Postgres 业务表上的全部业务域。
func (w *wiring) buildLocalDomains() {
	db, cfg, log := w.db, w.cfg, w.log

	w.accessSvc = access.NewService(access.NewPostgresRepository(db))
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
		w.accessSvc.SetEnforcer(casbinEnforcer)
		log.Info("Casbin Enforcer 已就绪")
	}

	w.pointsSvc = points.NewService(points.NewPostgresRepository(db), points.NewPointsTaskProgress(db))
	w.walletSvc = wallet.NewService(wallet.NewPostgresRepository(db))

	w.mallRepo = mall.NewPostgresRepository(db)
	w.mallSvc = mall.NewService(w.mallRepo, w.accessSvc, w.pointsSvc, w.walletSvc).WithLogger(log)

	membershipRepo := membership.NewPostgresRepository(db)
	// payment 只建一次实例：流水仓储要有 DB，回调核销要回调 mall 做发货。
	// （原先这里与下方各建一次、都无仓储，等于「生成即丢 out_trade_no」。）
	w.paymentSvc = payment.NewService(cfg.ThirdParty, payment.NewPostgresRepository(db)).WithLogger(log).
		// API 也会核销回调：「支付成功」通知与核销同事务落 outbox，由 worker relay 投递。
		WithOutbox(outbox.NewWriter(db))
	w.mallSvc.WithPayment(w.paymentSvc)
	w.wireCatalogSplit()

	huaweiVerifier := membership.NewLiveHuaweiSubscriptionVerifier(cfg.ThirdParty.HuaweiIAP)
	appleVerifier := membership.NewLiveAppleReceiptVerifier(cfg.ThirdParty.AppleIAP)
	w.membershipSvc = membership.NewService(membershipRepo, w.walletSvc, w.paymentSvc, huaweiVerifier, appleVerifier, cfg.AppEnv)

	w.communityRepo = community.NewPostgresRepository(db)
	w.articleRepo = article.NewPostgresRepository(db)

	w.shortVideoSvc = short_video.NewService(short_video.NewPostgresRepository(db), w.accessSvc,
		cfg.ShortVideo.ShortVideoAutoAllowUnreviewed(cfg.AppEnv), cfg.AppEnv)
	bootstrap.SeedIfLab(w.labSeeds, log, "小视频种子（13400000000 / 16 条）", func() error { return short_video.EnsureSeed(db) })

	addressUC := profile.NewAddressUsecase(postgres.NewAddressRepository(db))
	w.addressController = controller.NewAddressController(addressUC)

	w.homeSvc = home.NewService(home.NewPostgresRepository(db), w.accessSvc)
	bootstrap.SeedIfLab(w.labSeeds, log, "首页待办种子（门店1）", func() error {
		return w.homeSvc.EnsureSeed(context.Background(), 1, "")
	})
	bootstrap.SeedIfLab(w.labSeeds, log, "首页待办装箱演示（13400000000 / 1大3中4小）", func() error {
		return home.EnsurePackingDemo(db)
	})

	w.dealInvoiceSvc = deal_invoice.NewService(deal_invoice.NewPostgresRepository(db), w.accessSvc)
	bootstrap.SeedIfLab(w.labSeeds, log, "成交发票种子（13400000000）", func() error { return deal_invoice.EnsureSeed(db) })

	w.usedCarSvc = used_car.NewService(used_car.NewPostgresRepository(db), w.accessSvc)
	bootstrap.SeedIfLab(w.labSeeds, log, "二手车业务单种子（13400000000）", func() error { return used_car.EnsureSeed(db) })

	w.newCarFollowSvc = new_car_follow.NewService(new_car_follow.NewPostgresRepository(db), w.accessSvc)
	bootstrap.SeedIfLab(w.labSeeds, log, "新车跟进档案种子（13400000000）", func() error { return new_car_follow.EnsureSeed(db) })

	w.afterSalesSvc = after_sales.NewService(after_sales.NewPostgresRepository(db), w.accessSvc)

	w.purchaseCalcSvc = purchase_calculator.NewService(purchase_calculator.NewPostgresRepository(db))
	bootstrap.SeedIfLab(w.labSeeds, log, "购车金融产品种子", func() error { return purchase_calculator.EnsureSeed(db) })

	bootstrap.SeedIfLab(w.labSeeds, log, "商城种子商品（门店1 ≥35 条）", func() error { return mall.EnsureSeed(db) })

	// 本地 Postgres 写路径启用事务 outbox（需 search_outbox 表已迁移）。
	w.transactionOutbox = cfg.Elasticsearch.Enabled()
	if w.transactionOutbox && !db.Migrator().HasTable("search_outbox") {
		log.Warn("search_outbox 表不存在（未执行 20261211121000 迁移），交易搜索回退同步 best-effort 写 ES")
		w.transactionOutbox = false
	}
	w.transactionSvc = transaction.NewService(transaction.NewPostgresRepository(db,
		transaction.WithSearchOutbox(w.transactionOutbox)))
}

// wireCatalogSplit 商品读路径切换（P2）：mode != monolith 时走 catalog gRPC。
func (w *wiring) wireCatalogSplit() {
	cfg, log := w.cfg, w.log
	if !cfg.MallSplit.UseRemoteCatalog() {
		return
	}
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
		return
	}
	w.mallSvc.SetRemoteCatalog(catalogClient)
	log.Info("商品读路径已切换 catalog gRPC", zap.String("addr", catalogAddr))
	// full：库存也交给 catalog（预留 → 确认 / 释放），本地不再动 locked_qty。
	// catalog 客户端不可用时不降级到本地库存：双写会比下单失败更糟。
	if cfg.MallSplit.UseRemoteOrder() {
		w.mallSvc.SetRemoteStock(catalogClient, cfg.MallSplit.ReserveTTL())
		log.Info("库存已切换 catalog 三段式（预留/确认/释放）",
			zap.String("reservation_ttl", cfg.MallSplit.ReserveTTL().String()))
	}
}

// wireTransactionSearch 交易搜索：ES 索引就绪 + （本地写路径下）outbox relay。
func (w *wiring) wireTransactionSearch() {
	cfg, log := w.cfg, w.log
	if w.transactionSvc == nil || !cfg.Elasticsearch.Enabled() {
		return
	}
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
	w.transactionSvc.SetSearchStore(txES, log)

	// outbox relay 只在本地 Postgres 写路径下启动（Supabase 仓储仍走同步 best-effort）。
	if w.transactionOutbox {
		relayCtx, relayCancel := context.WithCancel(context.Background())
		w.stops = append(w.stops, relayCancel)
		go transaction.NewOutboxRelay(w.db, txES, log).Run(relayCtx)
		log.Info("搜索 outbox relay 已启动")
	}
}

// buildContentDomains 内容域：音乐 / 我的服务 / 生活服务 / 车友会 / 跟读 Feed /
// 行政区划 / 蓝牙设备，以及 analytics。只依赖 DB；种子仅在非 prod 环境写入。
func (w *wiring) buildContentDomains() {
	db, log := w.db, w.log

	w.musicSvc = music.NewService(music.NewPostgresRepository(db))
	bootstrap.SeedIfLab(w.labSeeds, log, "音乐曲目种子", func() error { return music.EnsureSeed(db) })

	w.mineSvc = mine_service.NewService(mine_service.NewPostgresRepository(db))
	bootstrap.SeedIfLab(w.labSeeds, log, "我的服务内容种子", func() error { return mine_service.EnsureSeed(db) })

	w.lifeSvc = life_service.NewService(life_service.NewPostgresRepository(db))
	bootstrap.SeedIfLab(w.labSeeds, log, "生活服务内容种子", func() error { return life_service.EnsureSeed(db) })

	w.clubSvc = club.NewService(club.NewPostgresRepository(db))
	bootstrap.SeedIfLab(w.labSeeds, log, "车友会种子", func() error { return club.EnsureSeed(db) })

	w.transliterSvc = transliter.NewService(transliter.NewPostgresRepository(db))
	bootstrap.SeedIfLab(w.labSeeds, log, "跟读 Feed 种子", func() error { return transliter.EnsureSeed(db) })

	w.regionSvc = region.NewService(region.NewPostgresRepository(db))
	bootstrap.SeedIfLab(w.labSeeds, log, "行政区划种子", func() error { return region.EnsureSeed(db) })

	// 蓝牙设备域：只依赖 DB（绑定表 + 遥测表由 migrations/ 建，不在启动期建表）。
	w.deviceSvc = device.NewService(device.NewPostgresRepository(db))

	w.analyticsUC = analytics.NewAnalyticsUsecase(postgres.NewAnalyticsRepository(db))
	bootstrap.SeedIfLab(w.labSeeds, log, "analytics 演示数据", func() error {
		return w.analyticsUC.EnsureSeedData(context.Background())
	})
}

// assembly_realtime.go 实时通道与通知域装配。
//
// 实时段（WebSocket / 统一推送 / SSE / 客服 Agent / 社区+文章）只在业务认证
// 启用时装配；通知段（JPush / 融云 IM）同样如此。这些能力互相咬合：
// pushUC 同时被 WS 在线推送、MQ 离线下发、社区互动通知三处使用，所以放在同一
// 段里按依赖顺序构造。
package main

import (
	"context"
	"fmt"

	queueadapter "app/internal/adapter/queue"
	"app/internal/article"
	"app/internal/assistant"
	"app/internal/bootstrap"
	"app/internal/community"
	"app/internal/delivery/http/controller"
	wshandler "app/internal/delivery/ws"
	"app/internal/im"
	"app/internal/push"
	"app/internal/realtime"
	"app/internal/repository/postgres"
	repoqueue "app/internal/repository/queue"
	redisrepo "app/internal/repository/redis"
	"common/metrics"
	"core/jpush"
	"core/queue"
	"core/rongcloud"
	"go.uber.org/zap"
)

// buildRealtime 装配 WS Hub、推送用例、MQ 订阅、SSE 与客服 Agent。
// 队列连接失败返回错误（与其他启动期基础设施一致）；SSE / 客服未启用只是跳过。
func (w *wiring) buildRealtime() error {
	if !w.businessEnabled {
		return nil
	}
	cfg, log := w.cfg, w.log

	w.hub = wshandler.NewHub()
	// SSE / 客服 Agent 共用一个全局在途闸门（各自每用户名额独立计数）。
	streamGate := controller.NewStreamGate(cfg.SSE)
	ticketUC := realtime.NewTicketUsecase(redisrepo.NewWSTicketRepository(w.redis), *cfg)
	syncUC := realtime.NewSyncUsecase(redisrepo.NewRealtimeEventRepository(w.redis), *cfg)
	presenceUC := realtime.NewPresenceUsecase(redisrepo.NewPresenceRepository(w.redis), w.hub)
	w.wsGateway = wshandler.NewHandler(w.hub, ticketUC, presenceUC, log)

	var pushEnqueuer realtime.PushEnqueuer
	if cfg.Queue.Enabled {
		queueClient, qErr := queue.NewClient(*cfg, log)
		if qErr != nil {
			return fmt.Errorf("连接 RabbitMQ 失败: %w", qErr)
		}
		w.queueClient = queueClient
		w.wireQueueMetrics(queueClient)

		pushEnqueuer = queueadapter.NewPushEnqueuer(queueClient)
		fanoutSub := queue.NewFanoutSubscriber(
			w.redis,
			cfg.Queue.PubSubChannel(),
			w.hub.BroadcastToUser,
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

	w.pushUC = realtime.NewPushUsecase(redisrepo.NewRealtimeEventRepository(w.redis), *cfg, w.hub, pushEnqueuer)
	w.realtimeController = controller.NewRealtimeController(ticketUC, syncUC, w.pushUC)

	w.buildCommunityAndArticle()
	w.buildStreaming(streamGate)
	return nil
}

// wireQueueMetrics 暴露 DLQ 与各业务队列堆积深度。
// DLQ 深度只有 API 进程能暴露（Worker 无 /metrics）；采集失败则不出数。
func (w *wiring) wireQueueMetrics(queueClient *queue.Client) {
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
}

// buildCommunityAndArticle 社区与文章域依赖 pushUC（互动通知）与 accessSvc
// （统一评论的 admin 判定、文章权限），因此放在实时段之后。
func (w *wiring) buildCommunityAndArticle() {
	cfg, log := w.cfg, w.log

	if w.communityRepo != nil {
		// community 属批 3、realtime（pushUC）属批 4：本域只声明消费端最小接口
		// PushNotifier，装配处用适配器把 PushRequest 桥到 RealtimePushInput。
		// 批 4 切完 realtime 后删除适配器，直接传 realtime 域的公开 Service。
		w.communitySvc = community.NewService(w.communityRepo, newCommunityPushBridge(w.pushUC), cfg.Community.AskEveryoneInviteUserIDs)
		// 互动通知（点赞/评论/关注）走 MQ 的 notify:fanout：接口只入队，
		// worker 展开成单用户推送（可重试/死信）。队列未启用时为 nil，静默不通知。
		w.communitySvc.WithFanoutNotifier(repoqueue.NewFanoutNotifier(w.queueClient))
		// 统一评论：同一实例实现 CommentStore/CommentLookup/CommentRollout；
		// admin 能力由 access 的 platform_admin 角色派生。A/B/C 时统一 API 返回 503，
		// legacy 读写保持成对；C 仅内部 shadow 核对；D 原子切换后读/写 canonical。
		if w.accessSvc != nil {
			w.communitySvc.WithUnifiedComments(w.communityRepo, w.accessSvc)
		}
		bootstrap.SeedIfLab(w.labSeeds, log, "社区话题/动态种子", func() error { return w.communitySvc.EnsureSeed(context.Background()) })
	}

	if w.articleRepo != nil && w.accessSvc != nil {
		w.articleSvc = article.NewService(w.articleRepo, w.accessSvc)
		// 文章种子：外层 IsLabAppEnv 门 + 包内 WYS_ARTICLE_LAB_SEED / _AUTHOR 双门控；
		// 作者必须是真实 active 账号，缺账号明确报错（不编造作者）。
		bootstrap.SeedIfLab(w.labSeeds, log, "文章联调种子（WYS_ARTICLE_LAB_SEED=1）", func() error {
			report, err := article.EnsureSeed(context.Background(), w.db)
			if err != nil {
				return err
			}
			if report.Skipped {
				log.Info("文章种子跳过", zap.String("reason", report.Reason))
			}
			return nil
		})
	}

	log.Info("Realtime WebSocket 已启用",
		zap.String("ws_path", cfg.Realtime.WsPath),
		zap.String("ws_url", cfg.Realtime.WSURL(cfg.Server.Port)),
	)
}

// buildStreaming SSE 补全与客服 Agent（共用 streamGate 在途闸门）。
func (w *wiring) buildStreaming(streamGate *controller.StreamGate) {
	cfg, log := w.cfg, w.log

	if cfg.SSE.Enabled {
		streamProvider := bootstrap.BuildSSEProvider(cfg.SSE, log)
		convRepo := redisrepo.NewConversationRepository(w.redis)
		limiter := assistant.NewMemoryRateLimiter(cfg.SSE.RateLimitPerUserPerMinute)
		completionUC := assistant.NewCompletionUsecase(streamProvider, convRepo, limiter, cfg.SSE)
		w.sseController = controller.NewSseController(completionUC, cfg.SSE, streamGate)
		log.Info("SSE completions 已启用",
			zap.String("provider", cfg.SSE.ProviderName()),
			zap.Int("conversation_ttl_seconds", cfg.SSE.ConversationTTLSeconds),
			zap.Int("max_turns", cfg.SSE.MaxTurnsOrDefault()),
			zap.Int("max_inflight", cfg.SSE.MaxInflightOrDefault()),
			zap.Int("max_inflight_per_user", cfg.SSE.MaxInflightPerUserOrDefault()),
		)
	}

	if cfg.CsAgent.Enabled {
		csOpts := make([]assistant.CsAgentOption, 0, 2)
		if r, llm := bootstrap.BuildCsAgentRAG(cfg, log); r != nil && llm != nil {
			csOpts = append(csOpts, assistant.WithRetriever(r), assistant.WithLLM(llm))
		}
		csUC := assistant.NewCsAgentUsecase(w.transactionSvc, cfg.CsAgent, csOpts...)
		w.csAgentController = controller.NewCsAgentController(csUC, cfg.CsAgent, streamGate)
		log.Info("客服 Agent 已启用",
			zap.String("provider", cfg.CsAgent.Provider),
			zap.String("model", cfg.CsAgent.ModelName()),
			zap.Bool("rag_enabled", len(csOpts) > 0),
		)
	}
}

// buildNotifications 离线推送（JPush）与 IM（融云）。pushUC 就绪时挂离线兜底。
func (w *wiring) buildNotifications() {
	if !w.businessEnabled {
		return
	}
	cfg, log := w.cfg, w.log

	jpushClient := jpush.NewClient(jpush.Config{
		AppKey:         cfg.ThirdParty.JPushAppKey,
		MasterSecret:   cfg.ThirdParty.JPushMasterSecret,
		APNsProduction: cfg.ThirdParty.JPushAPNsProduction,
	})
	jpushUC := push.NewJPushUsecase(postgres.NewPushDeviceRepository(w.db), jpushClient)
	w.jpushController = controller.NewJPushController(jpushUC)
	if w.pushUC != nil {
		w.pushUC.SetOfflinePusher(jpushUC)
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
	imUserLookup := postgres.NewImUserLookupRepository(w.db)
	imSessionUC := im.NewImSessionUsecase(rcClient, imUserLookup)
	imFriendUC := im.NewImFriendUsecase(postgres.NewImFriendRepository(w.db), imUserLookup)
	imGroupUC := im.NewImGroupUsecase(postgres.NewImGroupRepository(w.db), rcClient)
	imBackupUC := im.NewImBackupUsecase(postgres.NewImBackupRepository(w.db))
	w.imController = controller.NewImController(imSessionUC, imFriendUC, imGroupUC, imBackupUC)
	if w.profileUC != nil {
		w.profileUC.SetStoreGroupSync(imGroupUC)
	}
	if w.accessSvc != nil {
		w.accessSvc.SetStoreGroupSync(imGroupUC)
	}
	if cfg.ThirdParty.RongCloudConfigured() {
		log.Info("融云 IM 服务端已配置")
	} else {
		log.Info("融云 IM 服务端未配置（/im/session 将返回未配置）")
	}
}

// communityPushBridge 把 realtime.PushUsecase 适配成 community.PushNotifier。
//
// community 域只声明消费端最小接口（PushRequest / PushNotifier），realtime 域的
// 公开端口是 PushToUser(PushInput)。两者分属不同域，字段转换放在装配层，
// 避免 realtime 反向依赖 community。字段名与 realtime.PushInput 保持一致
// （尤其 Name），否则桥接时会静默错位。
type communityPushBridge struct {
	uc *realtime.PushUsecase
}

// newCommunityPushBridge 构造跨域推送适配器。uc 为 nil 时返回 nil（调用方按
// 「实时推送未启用」处理，与各域 nil 门控习惯一致）。
func newCommunityPushBridge(uc *realtime.PushUsecase) *communityPushBridge {
	if uc == nil {
		return nil
	}
	return &communityPushBridge{uc: uc}
}

// Notify 实现 community.PushNotifier。
func (b communityPushBridge) Notify(ctx context.Context, req community.PushRequest) error {
	_, err := b.uc.PushToUser(ctx, realtime.PushInput{
		UserID: req.UserID,
		Topic:  req.Topic,
		Title:  req.Title,
		Body:   req.Body,
		Name:   req.Name,
		Extra:  req.Extra,
	})
	return err
}

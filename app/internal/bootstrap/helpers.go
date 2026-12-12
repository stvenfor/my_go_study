// helpers.go 启动期辅助能力：DDL 建表链、演示种子、可选能力（SSE / 客服 Agent /
// RAG）的构造与周期任务，以及跨域推送适配器。
//
// 这些逻辑原先堆在 cmd/api/main.go 尾部（约 195 行），与进程生命周期混在一起。
// 抽到 bootstrap 后 main 只保留「config → 装配 → serve」三段。
package bootstrap

import (
	"context"
	"fmt"
	"strings"
	"time"

	"app/internal/rag"
	llmrepo "app/internal/repository/llm"
	"app/internal/repository/postgres"
	"common/config"
	"go.uber.org/zap"
	"gorm.io/gorm"
	"model/entity"
	"model/provider"
	"model/repository"
)

// BuildSSEProvider 按配置装配 StreamProvider；openai_compatible 无 key 时回退 mock 并打日志。
func BuildSSEProvider(sseCfg config.SSEConfig, log *zap.Logger) provider.StreamProvider {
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

// BuildCsAgentRAG 装配客服 RAG：本地 KB → 向量化（thunder 聚焦子包优先 / app 原生回落）→
// Elasticsearch 检索 + LLM 生成。任何环节不可用则返回 (nil, nil)，CsAgent 自动回落模板。
// 装配失败不致命：仅关闭 RAG，不影响客服模板路径。
func BuildCsAgentRAG(cfg *config.Config, log *zap.Logger) (provider.Retriever, provider.StreamProvider) {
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
		go RunRAGReindexer(context.Background(), iv, cfg.RAG, emb, store, log)
	}
	return retriever, llm
}

// RunRAGReindexer 按固定间隔重建 KB 索引；ctx 取消即退出。
func RunRAGReindexer(ctx context.Context, interval time.Duration, ragCfg config.RAGConfig, emb provider.EmbeddingProvider, store repository.VectorRepository, log *zap.Logger) {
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

// SeedIfLab 演示种子统一入口：正式环境（APP_ENV=prod/production）跳过，
// 避免启动往真实库写 13400000000 一类假数据（parity-p0-5）。
func SeedIfLab(lab bool, log *zap.Logger, label string, fn func() error) {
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

// Migrate 启动期建表链数据库表结构。
func Migrate(db *gorm.DB) error {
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

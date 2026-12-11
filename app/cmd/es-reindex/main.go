// es-reindex — 全量把 transactions 从 Postgres 灌入 Elasticsearch（幂等）。
//
// 用法（仓库根目录）：
//
//	./scripts/reindex_transactions_es.sh
//	# 等价于：./scripts/load-env.sh go -C app run ./cmd/es-reindex
//
// 行为：
//  1. 按 ELASTICSEARCH_URL 连接 ES，确保别名 + 物理索引存在（不动已有 alias 指向）；
//  2. 按主键升序分页读 transactions，500 条一批 _bulk 写入；
//  3. amount 以 amount_fen（分）为准还原成元，保证与 DECIMAL(12,2) / scaled_float 一致。
//
// 幂等：文档按主键覆盖写，可反复执行；删除掉的交易不会自动从索引消失，
// 需要删索引重建（或依赖线上 delete 事件的 outbox）。
package main

import (
	"context"
	"fmt"
	"os"

	"app/internal/transaction"
	"common/config"
	"core/database"
	"model/entity"
)

const batchSize = 500

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "es-reindex 失败: %v\n", err)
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
		return fmt.Errorf("加载配置: %w", err)
	}
	if !cfg.Elasticsearch.Enabled() {
		return fmt.Errorf("elasticsearch.url 未配置（搜索未启用）")
	}

	db, err := database.NewPostgres(cfg.Database)
	if err != nil {
		return fmt.Errorf("连接 Postgres: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("获取 sql.DB: %w", err)
	}
	defer sqlDB.Close()

	ctx := context.Background()
	store := transaction.NewESStore(cfg.Elasticsearch.BaseURL(),
		transaction.WithBasicAuth(cfg.Elasticsearch.Username, cfg.Elasticsearch.Password),
		transaction.WithIndexPrefix(cfg.Elasticsearch.IndexPrefixOrDefault()),
		transaction.WithTimeout(cfg.Elasticsearch.Timeout()),
	)
	if err := store.EnsureIndex(ctx); err != nil {
		return fmt.Errorf("准备索引: %w", err)
	}
	fmt.Printf("索引就绪: alias=%s index=%s\n", store.Alias(), store.IndexName())

	var (
		lastID  int64
		total   int
		batches int
	)
	for {
		var items []entity.Transaction
		err := db.WithContext(ctx).
			Where("id > ?", lastID).
			Order("id ASC").
			Limit(batchSize).
			Find(&items).Error
		if err != nil {
			return fmt.Errorf("读取 transactions（id > %d）: %w", lastID, err)
		}
		if len(items) == 0 {
			break
		}

		actions := make([]transaction.BulkAction, 0, len(items))
		for i := range items {
			// 存储口径以 amount_fen 为准；未回填的库回落到 amount 列。
			if items[i].AmountFen != nil {
				items[i].Amount = entity.YuanFromAmountFen(*items[i].AmountFen)
			}
			actions = append(actions, transaction.BulkAction{
				Op:  transaction.BulkOpIndex,
				ID:  items[i].ID,
				Doc: transaction.SearchDocument(&items[i]),
			})
			lastID = items[i].ID
		}
		if err := store.Bulk(ctx, actions); err != nil {
			return fmt.Errorf("bulk 写入（id 截至 %d）: %w", lastID, err)
		}
		total += len(items)
		batches++
		fmt.Printf("已灌入 %d 条（last_id=%d）\n", total, lastID)
	}

	fmt.Printf("完成: alias=%s 共 %d 条 / %d 批\n", store.Alias(), total, batches)
	return nil
}

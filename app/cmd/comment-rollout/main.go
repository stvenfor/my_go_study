// comment-rollout — 统一评论切换阶段的安全入口。
//
// 用法（仓库根目录）：
//
//	./scripts/load-env.sh go -C app run ./cmd/comment-rollout check
//	./scripts/load-env.sh go -C app run ./cmd/comment-rollout backfill-dry-run
//	./scripts/load-env.sh go -C app run ./cmd/comment-rollout backfill-apply
//	./scripts/load-env.sh go -C app run ./cmd/comment-rollout shadow
//	./scripts/load-env.sh go -C app run ./cmd/comment-rollout cutover
//
// 只操作当前 DATABASE_* 指向的库；不会自动选库、不会跳过阶段守卫。
// 各阶段语义见 docs/ops/unified-comments-backfill-runbook.md 与设计 §9.3。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"app/internal/community"
	"common/config"
	"core/database"
)

func main() {
	if len(os.Args) != 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	if cmd != "check" && cmd != "backfill-dry-run" && cmd != "backfill-apply" && cmd != "shadow" && cmd != "cutover" {
		usage()
		os.Exit(2)
	}

	env := os.Getenv("APP_ENV")
	if env == "" {
		env = "dev"
	}
	cfg, err := config.Load(config.ResolveConfigDir(), env)
	if err != nil {
		fatalf("加载配置失败: %v", err)
	}
	db, err := database.NewPostgres(cfg.Database)
	if err != nil {
		fatalf("连接 Postgres: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		fatalf("获取 sql.DB: %v", err)
	}
	defer sqlDB.Close()

	ctx := context.Background()
	repo := community.NewPostgresRepository(db)

	switch cmd {
	case "check":
		stage, err := repo.CommentStageInfo(ctx)
		if err != nil {
			fatalf("读取阶段失败: %v", err)
		}
		readGate, gateErr := repo.CommentReadGate(ctx)
		printJSON(map[string]any{
			"stage":                  stage,
			"shadow":                 stage.SchemaPresent && stage.Valid && stage.Shadow,
			"ready_for_unified_read": stage.SchemaPresent && stage.Valid && stage.ReadCanonical,
			"canonical_read_gate":    readGate,
			"canonical_gate_error":   errorString(gateErr),
			"ready_for_cutover":      stage.SchemaPresent && stage.Valid && stage.Current == community.CommentStageC,
		})
	case "backfill-dry-run":
		report, err := repo.BackfillUnifiedComments(ctx, community.BackfillOptions{DryRun: true})
		printJSON(report)
		if err != nil {
			fatalf("预演失败（report 见上）: %v", err)
		}
		if !report.OK {
			fatalf("预演不可 apply：Collisions/Uncovered 非空或四桶不闭合，禁止继续")
		}
	case "backfill-apply":
		report, err := repo.BackfillUnifiedComments(ctx, community.BackfillOptions{DryRun: false})
		printJSON(report)
		if err != nil {
			fatalf("apply 失败（已整体回滚，report 见上）: %v", err)
		}
		if !report.OK {
			fatalf("apply 报告不平，禁止推进阶段")
		}
	case "shadow":
		report, err := repo.EnterCommentShadow(ctx)
		printJSON(report)
		if err != nil {
			fatalf("进入 shadow（C）失败（已整体回滚）: %v", err)
		}
	case "cutover":
		report, err := repo.CutoverCommentsToCanonical(ctx)
		printJSON(report)
		if err != nil {
			fatalf("cutover（D）失败（已整体回滚，legacy 仍可写）: %v", err)
		}
	}
}

func printJSON(v any) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fatalf("序列化输出失败: %v", err)
	}
	fmt.Println(string(raw))
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func usage() {
	fmt.Fprintln(os.Stderr, `用法: comment-rollout <check|backfill-dry-run|backfill-apply|shadow|cutover>

  check            只读：打印当前阶段、shadow 是否开启、是否可读 canonical（D+）、是否可 cutover
  backfill-dry-run 只读快照预演（REPEATABLE READ READ ONLY，零写入）
  backfill-apply   围栏内一次性镜像 + 登记阶段 B（失败整体回滚）
  shadow           阶段 B→C：围栏内补差 + 校验 + 登记 C（fail closed）
  cutover          阶段 C→D：补差 + 登记 D + legacy 写入栅栏 trigger

阶段只前进不跳跃；schema 缺失时 check 明确报告，绝不静默降级。`)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

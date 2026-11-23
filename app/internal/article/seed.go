// seed.go 文章联调种子（设计 §9.4 lab 种子；显式双门控，绝不进入生产写路径）。
//
// 门控（三者缺一即跳过/报错，绝不静默降级）：
//  1. 调用方环境判定：S2 接线处必须先按 config.IsLabAppEnv(cfg.AppEnv) 过滤（对齐
//     main.go seedIfLab 的既有模式），生产/production 环境根本不应触达本包；
//  2. 环境 WYS_ARTICLE_LAB_SEED=1（或 true）——只认显式 lab 开关，调用方/部署脚本在 lab 环境打开；
//  3. 环境 WYS_ARTICLE_LAB_SEED_AUTHOR 必须是 users 表里真实存在、未停用、未软删的账号。
//
// 没有真实账号就明确报错并给出可执行动作（建号或改 env），绝不编造作者 ID、绝不回退到
// 「随便挑第一个用户」。三行种子用确定性 ID + source='lab_seed' + ON CONFLICT DO NOTHING，
// 重跑幂等；正文不写任何伪造 URL / 伪造凭证。
package article

import (
	"context"
	"fmt"
	"os"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
)

const (
	// LabSeedGateEnv lab 种子的显式开关（值 "1" 或 "true"）。
	LabSeedGateEnv = "WYS_ARTICLE_LAB_SEED"
	// LabSeedAuthorEnv 种子作者：必须指向真实开发账号的 user_id。
	LabSeedAuthorEnv = "WYS_ARTICLE_LAB_SEED_AUTHOR"
)

var articleSeedNamespace = uuid.NewSHA1(uuid.NameSpaceURL, []byte("wys-article-lab-seed-v1"))

// SeedReport EnsureSeed 的结果报告。Skipped=true 表示 lab 门未开（这不是错误）。
type SeedReport struct {
	Skipped  bool
	Reason   string
	Inserted int64
	Existing int64
}

func labSeedArticleID(n int) uuid.UUID {
	return uuid.NewSHA1(articleSeedNamespace, []byte(fmt.Sprintf("article-lab-seed:%d", n)))
}

// EnsureSeed 写入 3 条 lab 文章。门未开 → Skipped 报告；账号缺失 → 明确可执行的错误。
func EnsureSeed(ctx context.Context, db *gorm.DB) (SeedReport, error) {
	switch os.Getenv(LabSeedGateEnv) {
	case "1", "true":
	default:
		return SeedReport{Skipped: true, Reason: "lab gate off: set " + LabSeedGateEnv + "=1 to enable article lab seed"}, nil
	}
	authorID := os.Getenv(LabSeedAuthorEnv)
	if authorID == "" {
		return SeedReport{}, fmt.Errorf("article lab seed: %s is required (an existing active user_id); create the dev account or set the env to a real user_id — no fabricated author is allowed", LabSeedAuthorEnv)
	}
	var users int64
	if err := db.WithContext(ctx).Model(&entity.User{}).
		Where("user_id = ? AND status = ? AND deleted_at IS NULL", authorID, entity.UserStatusActive).
		Count(&users).Error; err != nil {
		return SeedReport{}, err
	}
	if users == 0 {
		return SeedReport{}, fmt.Errorf("article lab seed: author %q not found (or disabled/deleted) in users table; create the dev account first or set %s to an existing active user_id", authorID, LabSeedAuthorEnv)
	}

	rows := []entity.WysArticle{
		{
			ID: labSeedArticleID(1), AuthorID: authorID, Status: entity.ArticleStatusPublished, Source: entity.ArticleSourceLabSeed,
			Title: "盘友圈社区公约（联调种子）",
			Body:  "这是联调环境的文章种子数据，用于验证文章阅读与统一评论链路。\n\n1. 尊重他人，友善交流；\n2. 不发布广告与违规内容；\n3. 违规内容由管理员隐藏或删除，并保留审计记录。",
		},
		{
			ID: labSeedArticleID(2), AuthorID: authorID, Status: entity.ArticleStatusPublished, Source: entity.ArticleSourceLabSeed,
			Title: "KMP 跨端开发联调笔记（联调种子）",
			Body:  "本篇用于在联调环境验证文章详情与评论分页。\n\nKotlin Multiplatform 让业务逻辑在三端共享；Compose Multiplatform 负责统一 UI。联调时先跑 commonTest，再分别验证 Android / iOS / 鸿蒙壳。",
		},
		{
			ID: labSeedArticleID(3), AuthorID: authorID, Status: entity.ArticleStatusPublished, Source: entity.ArticleSourceLabSeed,
			Title: "待发布草稿（联调种子）",
			Body:  "这条种子用于验证文章可见性谓词：草稿状态对匿名不可见，对作者本人与管理员可见。",
		},
	}
	rows[2].Status = entity.ArticleStatusDraft

	var report SeedReport
	for i := range rows {
		res := db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&rows[i])
		if res.Error != nil {
			return SeedReport{}, fmt.Errorf("article lab seed: %w", res.Error)
		}
		if res.RowsAffected > 0 {
			report.Inserted++
		} else {
			report.Existing++
		}
	}
	return report, nil
}

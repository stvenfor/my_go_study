// article.go 文章目标实体（统一评论的第三类 target）。
// 本轮只声明实体 / 常量，不实现文章发布平台。
package entity

import (
	"time"

	"github.com/google/uuid"
)

// 文章状态。公开可见仅 Published 且 DeletedAt 为空。
const (
	ArticleStatusDraft     int16 = 0
	ArticleStatusPublished int16 = 1
	ArticleStatusHidden    int16 = 2
)

// 文章来源：联调种子固定标记，不伪装真实用户创作。
const ArticleSourceLabSeed = "lab_seed"

// WysArticle 文章目标（设计中的最小真实集成；本轮只建表 / 实体）。
// 复合索引标签与迁移同名同列序；idx_wys_articles_status 为部分索引（WHERE deleted_at IS NULL），
// GORM 无法等价表达，仅由迁移创建。
type WysArticle struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey"`
	AuthorID  string    `gorm:"column:author_id;type:varchar(64);not null;index:idx_wys_articles_author,priority:1"`
	Title     string    `gorm:"type:text;not null"`
	Body      string    `gorm:"type:text;not null"`
	Status    int16     `gorm:"not null;default:0"`
	Source    string    `gorm:"type:varchar(32);not null;default:'user'"`
	DeletedAt *time.Time
	CreatedAt time.Time `gorm:"autoCreateTime;index:idx_wys_articles_author,priority:2,sort:desc"`
	UpdatedAt time.Time `gorm:"autoUpdateTime"`
}

func (WysArticle) TableName() string { return "wys_articles" }

// repository.go 文章目标的只读仓储契约（设计 §9.4 的最小真实集成；本轮无创作/编辑后台）。
//
// 可见性口径：公开 = Published 且未软删；作者本人额外可见自己的草稿/隐藏稿；
// platform_admin 额外可见全部未软删文章。软删（deleted_at 非空）对所有人均不可见。
// 「存在但不可见」与「不存在」一律返回 NotFound，不向匿名调用方泄露存在性。
package article

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"model/entity"
)

var ErrNotFound = errors.New("article: not found")

// Repository 文章只读仓储。
type Repository interface {
	// GetVisible 公开谓词查询：status=Published 且 deleted_at IS NULL。
	GetVisible(ctx context.Context, id uuid.UUID) (*entity.WysArticle, error)
	// ExistsVisible 评论 subject 写路径用：文章目标是否公开可评。
	ExistsVisible(ctx context.Context, id uuid.UUID) (bool, error)
	// GetForViewer 带 viewer 的可见性判定（isAdmin 由已验证的 service 派生后传入，
	// repo 不做权限判定——与 CommentStore 相同的信任边界）。
	GetForViewer(ctx context.Context, id uuid.UUID, viewerID string, isAdmin bool) (*entity.WysArticle, error)
}

// ArticleViewable 纯可见性谓词（repo 与测试共用，便于表驱动验证）。
func ArticleViewable(a *entity.WysArticle, viewerID string, isAdmin bool) bool {
	if a == nil || a.DeletedAt != nil {
		return false
	}
	if isAdmin {
		return true
	}
	if viewerID != "" && viewerID == a.AuthorID {
		return true
	}
	return a.Status == entity.ArticleStatusPublished
}

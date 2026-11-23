// repo_postgres.go 文章只读仓储的真实 GORM 实现。
package article

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"model/entity"
)

type PostgresRepository struct {
	db *gorm.DB
}

func NewPostgresRepository(db *gorm.DB) *PostgresRepository {
	return &PostgresRepository{db: db}
}

var _ Repository = (*PostgresRepository)(nil)

func (r *PostgresRepository) GetVisible(ctx context.Context, id uuid.UUID) (*entity.WysArticle, error) {
	var a entity.WysArticle
	err := r.db.WithContext(ctx).
		Where("id = ? AND status = ? AND deleted_at IS NULL", id, entity.ArticleStatusPublished).
		First(&a).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &a, nil
}

func (r *PostgresRepository) ExistsVisible(ctx context.Context, id uuid.UUID) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&entity.WysArticle{}).
		Where("id = ? AND status = ? AND deleted_at IS NULL", id, entity.ArticleStatusPublished).
		Count(&n).Error
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (r *PostgresRepository) GetForViewer(ctx context.Context, id uuid.UUID, viewerID string, isAdmin bool) (*entity.WysArticle, error) {
	var a entity.WysArticle
	err := r.db.WithContext(ctx).
		Where("id = ? AND deleted_at IS NULL", id).
		First(&a).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !ArticleViewable(&a, viewerID, isAdmin) {
		return nil, ErrNotFound
	}
	return &a, nil
}

// service.go 文章只读服务（设计 §9.4 的最小真实集成；无创作/编辑后台）。
//
// 权限边界与 community 一致：admin 由已验证的 platform_admin 角色派生，
// 绝不从请求参数或客户端声明推断；不存在与不可见统一 404。
package article

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"model/entity"
)

// PlatformAdminChecker 平台管理员判定（由 access.Service 实现）。
type PlatformAdminChecker interface {
	IsPlatformAdmin(ctx context.Context, userID string) (bool, error)
}

// DTO 文章公开读模型。作者昵称/头像不在本 DTO：文章域不跨域查 users，
// 避免为展示引入新的跨域耦合；客户端需要时用 author_id 走既有 profile 接口。
type DTO struct {
	ID        string `json:"id"`
	AuthorID  string `json:"author_id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Status    int16  `json:"status"`
	Source    string `json:"source"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func toDTO(a *entity.WysArticle) *DTO {
	return &DTO{
		ID: a.ID.String(), AuthorID: a.AuthorID, Title: a.Title, Body: a.Body,
		Status: a.Status, Source: a.Source,
		CreatedAt: a.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt: a.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

type Service struct {
	repo   Repository
	admins PlatformAdminChecker
}

func NewService(repo Repository, admins PlatformAdminChecker) *Service {
	return &Service{repo: repo, admins: admins}
}

// Get 带 viewer 的可见性查询；admin/作者可看未发布稿，匿名只看 published。
func (s *Service) Get(ctx context.Context, id string, viewerID string) (*DTO, error) {
	aid, err := uuid.Parse(id)
	if err != nil {
		return nil, ErrNotFound
	}
	isAdmin := false
	if viewerID != "" && s.admins != nil {
		isAdmin, err = s.admins.IsPlatformAdmin(ctx, viewerID)
		if err != nil {
			return nil, err
		}
	}
	a, err := s.repo.GetForViewer(ctx, aid, viewerID, isAdmin)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return toDTO(a), nil
}

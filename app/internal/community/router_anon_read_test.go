// router_anon_read_test.go 社区读接口匿名放行的路由行为回归护栏。
//
// 联调环境（allowAnonRead=true）只放行公开 GET；写接口始终过 SessionAuth。
// 严格环境（allowAnonRead=false）GET 也必须 401，防止匿名读被误带到正式环境。
package community

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"model/entity"
)

// anonReadStubRepo 只满足 Repository 接口；读方法返回空集合，
// 让 handler 走真实的 mapPosts 空列表分支而不触碰任何外部依赖。
type anonReadStubRepo struct{}

func (anonReadStubRepo) ListTopics(context.Context, string, int, int) ([]entity.WysTopic, int64, error) {
	return []entity.WysTopic{}, 0, nil
}
func (anonReadStubRepo) GetTopic(context.Context, uuid.UUID) (*entity.WysTopic, error) {
	return nil, ErrNotFound
}
func (anonReadStubRepo) TopicsByIDs(context.Context, []uuid.UUID) (map[uuid.UUID]entity.WysTopic, error) {
	return map[uuid.UUID]entity.WysTopic{}, nil
}
func (anonReadStubRepo) CreatePost(context.Context, *entity.WysPost) error { return nil }
func (anonReadStubRepo) GetPost(context.Context, uuid.UUID) (*entity.WysPost, error) {
	return nil, ErrNotFound
}
func (anonReadStubRepo) SoftDeletePost(context.Context, uuid.UUID, string) (bool, error) {
	return false, nil
}
func (anonReadStubRepo) ListPosts(context.Context, string, string, int, int) ([]entity.WysPost, int64, error) {
	return []entity.WysPost{}, 0, nil
}
func (anonReadStubRepo) SearchPosts(context.Context, string, int, int) ([]entity.WysPost, int64, error) {
	return []entity.WysPost{}, 0, nil
}
func (anonReadStubRepo) AddLike(context.Context, uuid.UUID, string) (bool, error) { return false, nil }
func (anonReadStubRepo) RemoveLike(context.Context, uuid.UUID, string) (bool, error) {
	return false, nil
}
func (anonReadStubRepo) LikedPostIDs(context.Context, string, []uuid.UUID) (map[uuid.UUID]bool, error) {
	return map[uuid.UUID]bool{}, nil
}
func (anonReadStubRepo) CreateComment(context.Context, *entity.WysPostComment) error { return nil }
func (anonReadStubRepo) ListComments(context.Context, uuid.UUID, int, int) ([]entity.WysPostComment, int64, error) {
	return []entity.WysPostComment{}, 0, nil
}
func (anonReadStubRepo) PreviewComments(context.Context, uuid.UUID, int) ([]entity.WysPostComment, error) {
	return []entity.WysPostComment{}, nil
}
func (anonReadStubRepo) FollowUser(context.Context, string, string) (bool, error) { return false, nil }
func (anonReadStubRepo) UnfollowUser(context.Context, string, string) (bool, error) {
	return false, nil
}
func (anonReadStubRepo) IsFollowing(context.Context, string, string) (bool, error) { return false, nil }
func (anonReadStubRepo) FollowingSet(context.Context, string, []string) (map[string]bool, error) {
	return map[string]bool{}, nil
}
func (anonReadStubRepo) SearchUsers(context.Context, string, int, int) ([]entity.AuthorProfile, int64, error) {
	return []entity.AuthorProfile{}, 0, nil
}
func (anonReadStubRepo) AuthorsByIDs(context.Context, []string) (map[string]entity.AuthorProfile, error) {
	return map[string]entity.AuthorProfile{}, nil
}
func (anonReadStubRepo) EnsureSeed(context.Context) error       { return nil }
func (anonReadStubRepo) BackfillPostHeat(context.Context) error { return nil }

// rejectAnon 模拟 SessionAuth：无有效会话直接 401，绝不 c.Next()。
func rejectAnon(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 10023, "message": "未授权"})
}

func anonReadEngine(t *testing.T, allowAnonRead bool) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	svc := NewService(anonReadStubRepo{}, nil, nil)
	NewRouter(svc, rejectAnon, nil, allowAnonRead).Register(engine)
	return engine
}

func requestStatus(engine *gin.Engine, method, path string) int {
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w.Code
}

// TestCommunityLabAnonReadAllowsGET 联调环境 GET 动态列表应匿名可达（不再 401）。
func TestCommunityLabAnonReadAllowsGET(t *testing.T) {
	engine := anonReadEngine(t, true)
	if got := requestStatus(engine, http.MethodGet, "/api/v1/community/posts"); got != http.StatusOK {
		t.Fatalf("lab allowAnonRead=true: GET /posts 得到 %d，期望 200", got)
	}
	// 其余公开读路由同样放行。
	for _, path := range []string{
		"/api/v1/community/topics",
		"/api/v1/community/topics/search",
		"/api/v1/community/search",
	} {
		if got := requestStatus(engine, http.MethodGet, path); got != http.StatusOK {
			t.Fatalf("lab allowAnonRead=true: GET %s 得到 %d，期望 200", path, got)
		}
	}
}

// TestCommunityLabAnonReadPostStill401 联调环境不能放开写接口：POST 仍须 401。
func TestCommunityLabAnonReadPostStill401(t *testing.T) {
	engine := anonReadEngine(t, true)
	if got := requestStatus(engine, http.MethodPost, "/api/v1/community/posts"); got != http.StatusUnauthorized {
		t.Fatalf("lab allowAnonRead=true: POST /posts 得到 %d，期望 401", got)
	}
	if got := requestStatus(engine, http.MethodPost, "/api/v1/community/posts/00000000-0000-0000-0000-000000000001/like"); got != http.StatusUnauthorized {
		t.Fatalf("lab allowAnonRead=true: POST /like 得到 %d，期望 401", got)
	}
}

// TestCommunityStrictAnonReadProtectedGET 严格环境（false）GET 必须仍受 SessionAuth 保护。
func TestCommunityStrictAnonReadProtectedGET(t *testing.T) {
	engine := anonReadEngine(t, false)
	if got := requestStatus(engine, http.MethodGet, "/api/v1/community/posts"); got != http.StatusUnauthorized {
		t.Fatalf("allowAnonRead=false: GET /posts 得到 %d，期望 401", got)
	}
}

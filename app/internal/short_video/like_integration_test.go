//go:build integration

package short_video

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model/entity"
)

// LIKE_IT_DSN 必须指向专用空库 like_l0_it；测试会创建并删除两张业务同名表。
func openLikeDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("LIKE_IT_DSN")
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "postgres" && u.Scheme != "postgresql" || strings.TrimPrefix(u.Path, "/") != "like_l0_it" {
		t.Fatal("LIKE_IT_DSN 必须是指向专用空库 like_l0_it 的 postgres URL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接 like_l0_it: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(24)
	t.Cleanup(func() { _ = sqlDB.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		t.Fatalf("like_l0_it 不可用: %v", err)
	}
	for _, table := range []any{&entity.WysShortVideo{}, &entity.WysShortVideoLike{}} {
		if db.Migrator().HasTable(table) {
			t.Fatalf("测试库已有 %T 表；必须使用空的专用库", table)
		}
	}
	if err := db.AutoMigrate(&entity.WysShortVideo{}, &entity.WysShortVideoLike{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Migrator().DropTable(&entity.WysShortVideoLike{}, &entity.WysShortVideo{}); err != nil {
			t.Errorf("清理测试表: %v", err)
		}
	})
	return db
}

func TestLikePostgresConcurrent(t *testing.T) {
	db := openLikeDB(t)
	repo := NewPostgresRepository(db)
	id := uuid.New()
	if err := db.Create(&entity.WysShortVideo{
		ID: id, UserID: "author", Title: "like integration", VideoURL: "https://example.test/video",
		CoverURL: "https://example.test/cover", Status: entity.ShortVideoStatusNormal,
	}).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	userID := "viewer"

	run := func(name string, calls int, op func(int) error) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			var wg sync.WaitGroup
			errs := make(chan error, calls)
			start := make(chan struct{})
			for i := 0; i < calls; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					errs <- op(i)
				}(i)
			}
			close(start)
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	check := func(want int64) {
		t.Helper()
		var n int64
		if err := db.Model(&entity.WysShortVideoLike{}).Where("short_video_id = ?", id).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		var video entity.WysShortVideo
		if err := db.First(&video, "id = ?", id).Error; err != nil {
			t.Fatal(err)
		}
		if n != want || int64(video.LikeCount) != n {
			t.Fatalf("明细=%d, like_count=%d, 期望=%d", n, video.LikeCount, want)
		}
	}
	add := func() error { _, err := repo.AddLike(ctx, id, userID); return err }
	remove := func() error { _, err := repo.RemoveLike(ctx, id, userID); return err }
	run("重复点赞", 24, func(int) error { return add() })
	check(1)
	run("重复取消", 24, func(int) error { return remove() })
	check(0)
	run("点赞取消交错", 24, func(int) error {
		if err := add(); err != nil {
			return fmt.Errorf("add: %w", err)
		}
		return remove()
	})
	check(0)
	run("多用户同一热点", 24, func(i int) error {
		_, err := repo.AddLike(ctx, id, fmt.Sprintf("viewer-%d", i))
		return err
	})
	check(24)
}

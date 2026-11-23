//go:build integration

// article_integration_test.go 文章仓储 + lab 种子的隔离库集成测试。
// 自建临时库 article_it_it_<唯一后缀>：users / wys_articles 按真实迁移列口径建最小 fixture，
// 结束 WITH (FORCE) 删除；不触碰任何既有库，不打印口令。
package article

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var articleTestDB *gorm.DB

func TestMain(m *testing.M) {
	src := resolveArticleAdminSource()
	admin, err := gorm.Open(postgres.Open(buildArticleDSN(src, "postgres")), &gorm.Config{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "article_it integration: 连接维护库失败 host=%s:%s（口令不回显）: %v\n", src.host, src.port, err)
		os.Exit(1)
	}
	suffix, err := randomHexArticle(4)
	if err != nil {
		fmt.Fprintln(os.Stderr, "article_it integration:", err)
		os.Exit(1)
	}
	name := "article_it_it_" + fmt.Sprint(time.Now().Unix()) + "_" + suffix
	if err := admin.Exec(fmt.Sprintf(`CREATE DATABASE %q`, name)).Error; err != nil {
		fmt.Fprintf(os.Stderr, "article_it integration: 创建临时库 %s 失败: %v\n", name, err)
		os.Exit(1)
	}
	code := 1
	func() {
		defer func() {
			_ = admin.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, name)).Error
		}()
		db, derr := gorm.Open(postgres.Open(buildArticleDSN(src, name)), &gorm.Config{})
		if derr != nil {
			fmt.Fprintf(os.Stderr, "article_it integration: 连接临时库失败: %v\n", derr)
			return
		}
		for _, ddl := range []string{articleUsersFixtureDDL, articleWysArticlesFixtureDDL} {
			if derr := db.Exec(ddl).Error; derr != nil {
				fmt.Fprintf(os.Stderr, "article_it integration: fixture DDL 失败: %v\n", derr)
				return
			}
		}
		articleTestDB = db
		code = m.Run()
	}()
	os.Exit(code)
}

// articleUsersFixtureDDL 真实 users 表在种子查询路径上的最小口径（user_id/status/deleted_at）。
const articleUsersFixtureDDL = `
CREATE TABLE IF NOT EXISTS users (
	user_id       varchar(64) PRIMARY KEY,
	user_name     varchar(128) NOT NULL,
	email         varchar(255) NOT NULL,
	status        smallint NOT NULL DEFAULT 0,
	created_at    timestamptz NOT NULL DEFAULT now(),
	updated_at    timestamptz NOT NULL DEFAULT now(),
	deleted_at    timestamptz
)`

// articleWysArticlesFixtureDDL 统一评论迁移 20261120120000 的 wys_articles 原样 DDL。
const articleWysArticlesFixtureDDL = `
CREATE TABLE IF NOT EXISTS wys_articles (
	id          uuid PRIMARY KEY,
	author_id   varchar(64) NOT NULL,
	title       text NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 200),
	body        text NOT NULL CHECK (char_length(btrim(body)) BETWEEN 1 AND 20000),
	status      smallint NOT NULL DEFAULT 0 CHECK (status IN (0,1,2)),
	source      varchar(32) NOT NULL DEFAULT 'user',
	deleted_at  timestamptz,
	created_at  timestamptz NOT NULL DEFAULT now(),
	updated_at  timestamptz NOT NULL DEFAULT now()
)`

type articleDBSource struct{ host, port, user, pass, sslmode string }

// resolveArticleAdminSource 与 comment harness 同口径：COMMENT_IT_ADMIN_DSN > 仓库根 .env DATABASE_* > compose 默认。
func resolveArticleAdminSource() articleDBSource {
	if raw := os.Getenv("COMMENT_IT_ADMIN_DSN"); raw != "" {
		if u, err := url.Parse(raw); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") && u.User != nil {
			pass, _ := u.User.Password()
			port := u.Port()
			if port == "" {
				port = "5432"
			}
			ssl := u.Query().Get("sslmode")
			if ssl == "" {
				ssl = "disable"
			}
			return articleDBSource{host: u.Hostname(), port: port, user: u.User.Username(), pass: pass, sslmode: ssl}
		}
	}
	if pass := lookupRepoEnvArticle("DATABASE_PASSWORD"); pass != "" {
		return articleDBSource{
			host: envDefaultArticle(lookupRepoEnvArticle("DATABASE_HOST"), "127.0.0.1"),
			port: envDefaultArticle(lookupRepoEnvArticle("DATABASE_PORT"), "5432"),
			user: envDefaultArticle(lookupRepoEnvArticle("DATABASE_USER"), "postgres"),
			pass: pass,
		}
	}
	return articleDBSource{host: "127.0.0.1", port: "5432", user: "postgres", pass: "postgres", sslmode: "disable"}
}

// lookupRepoEnvArticle 沿目录向上找仓库根 .env 并取键值（与 comment harness 同口径）。
func lookupRepoEnvArticle(key string) string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for i := 0; i < 8; i++ {
		if raw, err := os.ReadFile(filepath.Join(dir, ".env")); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == key {
					return strings.TrimSpace(v)
				}
			}
		}
		if _, err := os.Stat(filepath.Join(dir, "migrations")); err == nil {
			return "" // 已到仓库根
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	return ""
}

func envDefaultArticle(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func buildArticleDSN(s articleDBSource, dbname string) string {
	u := url.URL{Scheme: "postgres", Host: s.host + ":" + s.port, Path: "/" + dbname}
	q := url.Values{}
	q.Set("sslmode", s.sslmode)
	u.RawQuery = q.Encode()
	u.User = url.UserPassword(s.user, s.pass)
	return u.String()
}

func randomHexArticle(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func openArticleDB(t *testing.T) *gorm.DB {
	t.Helper()
	if articleTestDB == nil {
		t.Fatal("临时测试库未初始化（TestMain 未运行）")
	}
	return articleTestDB
}

func insertUser(t *testing.T, db *gorm.DB, userID string, status int16, deleted bool) {
	t.Helper()
	var deletedAt *time.Time
	if deleted {
		d := time.Now().UTC()
		deletedAt = &d
	}
	if err := db.Exec(`INSERT INTO users (user_id, user_name, email, status, deleted_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET user_name = EXCLUDED.user_name, email = EXCLUDED.email,
			status = EXCLUDED.status, deleted_at = EXCLUDED.deleted_at`,
		userID, "user-"+userID, userID+"@example.invalid", status, deletedAt).Error; err != nil {
		t.Fatal(err)
	}
}

func insertArticle(t *testing.T, db *gorm.DB, id uuid.UUID, author string, status int16, deleted bool) {
	t.Helper()
	var deletedAt *time.Time
	if deleted {
		d := time.Now().UTC()
		deletedAt = &d
	}
	if err := db.Exec(`INSERT INTO wys_articles (id, author_id, title, body, status, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		id, author, "article "+id.String()[:8], "body for "+id.String()[:8], status, deletedAt).Error; err != nil {
		t.Fatal(err)
	}
}

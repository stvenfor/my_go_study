//go:build integration

// comment_store_integration_test.go 统一评论仓储隔离库集成测试。
//
// 测试库完全由本文件自建：从仓库本地配置（.env DATABASE_* / COMMENT_IT_ADMIN_DSN / compose 默认）
// 推导管理员连接，CREATE DATABASE comment_it_it_<唯一后缀>，逐条执行真实 up 迁移 SQL，
// 结束后 WITH (FORCE) 删除。全程不触碰 comment_it / my_go_study 等既有库，不打印任何口令。
package community

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model/entity"
)

const (
	upMigrationFile   = "20261120120000_unified_comments.up.sql"
	downMigrationFile = "20261120120000_unified_comments.down.sql"
)

var commentTestDB *gorm.DB

// ---- 隔离库 harness ----

type dbSource struct {
	host, port, user, pass, sslmode string
}

func buildDSN(s dbSource, dbname string) string {
	u := url.URL{Scheme: "postgres", Host: s.host + ":" + s.port, Path: "/" + dbname}
	if s.sslmode != "" {
		q := url.Values{}
		q.Set("sslmode", s.sslmode)
		u.RawQuery = q.Encode()
	}
	u.User = url.UserPassword(s.user, s.pass)
	return u.String()
}

// resolveAdminSource 只返回连接参数，绝不把口令写进日志或错误信息。
// 优先级：COMMENT_IT_ADMIN_DSN > 仓库根 .env DATABASE_* > compose 默认（postgres/postgres@127.0.0.1:5432）。
func resolveAdminSource() (dbSource, error) {
	if raw := os.Getenv("COMMENT_IT_ADMIN_DSN"); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.User == nil {
			return dbSource{}, fmt.Errorf("COMMENT_IT_ADMIN_DSN 必须是 postgres://user:pass@host:port/db 形式")
		}
		pass, _ := u.User.Password()
		port := u.Port()
		if port == "" {
			port = "5432"
		}
		ssl := u.Query().Get("sslmode")
		if ssl == "" {
			ssl = "disable"
		}
		return dbSource{host: u.Hostname(), port: port, user: u.User.Username(), pass: pass, sslmode: ssl}, nil
	}
	if root, err := findRepoRoot(); err == nil {
		if vals := parseEnvFile(filepath.Join(root, ".env")); len(vals) > 0 && vals["DATABASE_PASSWORD"] != "" {
			return dbSource{
				host:    envOr(vals, "DATABASE_HOST", "127.0.0.1"),
				port:    envOr(vals, "DATABASE_PORT", "5432"),
				user:    envOr(vals, "DATABASE_USER", "postgres"),
				pass:    vals["DATABASE_PASSWORD"],
				sslmode: envOr(vals, "DATABASE_SSLMODE", "disable"),
			}, nil
		}
	}
	return dbSource{host: "127.0.0.1", port: "5432", user: "postgres", pass: "postgres", sslmode: "disable"}, nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for i := 0; i < 8; i++ {
		if fileExists(filepath.Join(dir, "migrations", upMigrationFile)) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("向上未找到 migrations/%s", upMigrationFile)
}

func migrationsPath(t *testing.T, name string) string {
	t.Helper()
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "migrations", name)
}

func parseEnvFile(path string) map[string]string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		out[k] = v
	}
	return out
}

func envOr(vals map[string]string, key, def string) string {
	if v := vals[key]; v != "" {
		return v
	}
	return def
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// splitSQLStatements 按 ; 切分 SQL，正确跳过行注释、块注释、单引号串与 dollar-quote 块。
func splitSQLStatements(sql string) []string {
	var stmts []string
	var cur strings.Builder
	const (
		stNormal = iota
		stLineComment
		stBlockComment
		stSingleQuote
		stDollar
	)
	state := stNormal
	var dollarTag string
	i := 0
	for i < len(sql) {
		c := sql[i]
		switch state {
		case stNormal:
			switch {
			case c == '-' && i+1 < len(sql) && sql[i+1] == '-':
				state = stLineComment
				cur.WriteByte(c)
				i++
			case c == '/' && i+1 < len(sql) && sql[i+1] == '*':
				state = stBlockComment
				cur.WriteByte(c)
				i++
			case c == '\'':
				state = stSingleQuote
				cur.WriteByte(c)
				i++
			case c == '$':
				if tag, ok := dollarQuoteAt(sql, i); ok {
					state = stDollar
					dollarTag = tag
					cur.WriteString(tag)
					i += len(tag)
				} else {
					cur.WriteByte(c)
					i++
				}
			case c == ';':
				if strings.TrimSpace(cur.String()) != "" {
					stmts = append(stmts, strings.TrimSpace(cur.String()))
				}
				cur.Reset()
				i++
			default:
				cur.WriteByte(c)
				i++
			}
		case stLineComment:
			cur.WriteByte(c)
			if c == '\n' {
				state = stNormal
			}
			i++
		case stBlockComment:
			cur.WriteByte(c)
			if c == '*' && i+1 < len(sql) && sql[i+1] == '/' {
				cur.WriteByte('/')
				i += 2
				state = stNormal
				continue
			}
			i++
		case stSingleQuote:
			cur.WriteByte(c)
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					cur.WriteByte('\'')
					i += 2
					continue
				}
				state = stNormal
			}
			i++
		case stDollar:
			if strings.HasPrefix(sql[i:], dollarTag) {
				cur.WriteString(dollarTag)
				i += len(dollarTag)
				state = stNormal
				continue
			}
			cur.WriteByte(c)
			i++
		}
	}
	if strings.TrimSpace(cur.String()) != "" {
		stmts = append(stmts, strings.TrimSpace(cur.String()))
	}
	return stmts
}

func dollarQuoteAt(sql string, i int) (string, bool) {
	rest := sql[i:]
	if strings.HasPrefix(rest, "$$") {
		return "$$", true
	}
	j := 1
	for j < len(rest) && (rest[j] == '_' || (rest[j] >= 'a' && rest[j] <= 'z') || (rest[j] >= 'A' && rest[j] <= 'Z') || (rest[j] >= '0' && rest[j] <= '9')) {
		j++
	}
	if j < len(rest) && rest[j] == '$' && j > 1 {
		return rest[:j+1], true
	}
	return "", false
}

// execMigrationSQL 逐条执行迁移文件（扩展协议不允许一次多语句），真实生产 SQL 直接落库。
func execMigrationSQL(db *gorm.DB, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for idx, stmt := range splitSQLStatements(string(raw)) {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("%s 第 %d 条语句失败: %w", filepath.Base(path), idx+1, err)
		}
	}
	return nil
}

func TestMain(m *testing.M) {
	src, err := resolveAdminSource()
	if err != nil {
		fmt.Fprintln(os.Stderr, "comment_it integration:", err)
		os.Exit(1)
	}
	admin, err := gorm.Open(postgres.Open(buildDSN(src, "postgres")), &gorm.Config{})
	if err != nil {
		fmt.Fprintf(os.Stderr, "comment_it integration: 连接维护库失败 host=%s:%s user=%s（口令不回显）: %v\n", src.host, src.port, src.user, err)
		os.Exit(1)
	}
	suffix, err := randomHex(4)
	if err != nil {
		fmt.Fprintln(os.Stderr, "comment_it integration:", err)
		os.Exit(1)
	}
	name := "comment_it_it_" + fmt.Sprint(time.Now().Unix()) + "_" + suffix
	if err := admin.Exec(fmt.Sprintf(`CREATE DATABASE %q`, name)).Error; err != nil {
		fmt.Fprintf(os.Stderr, "comment_it integration: 创建临时库 %s 失败: %v\n", name, err)
		os.Exit(1)
	}
	code := 1
	func() {
		defer func() {
			_ = admin.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %q WITH (FORCE)`, name)).Error
		}()
		db, derr := gorm.Open(postgres.Open(buildDSN(src, name)), &gorm.Config{})
		if derr != nil {
			fmt.Fprintf(os.Stderr, "comment_it integration: 连接临时库 %s 失败: %v\n", name, derr)
			return
		}
		commentTestDB = db
		if uerr := execMigrationSQL(db, migrationsPath(&testing.T{}, upMigrationFile)); uerr != nil {
			fmt.Fprintf(os.Stderr, "comment_it integration: up 迁移失败: %v\n", uerr)
			return
		}
		code = m.Run()
	}()
	os.Exit(code)
}

func openCommentDB(t *testing.T) *gorm.DB {
	t.Helper()
	if commentTestDB == nil {
		t.Fatal("临时测试库未初始化（TestMain 未运行）")
	}
	return commentTestDB
}

// ---- 通用 fixture ----

func newSubject(t *testing.T, db *gorm.DB) (uuid.UUID, uuid.UUID) {
	t.Helper()
	id, targetID := uuid.New(), uuid.New()
	if err := db.Create(&entity.WysCommentSubject{
		ID: id, TargetType: entity.CommentTargetPost, TargetID: targetID, CommentCount: 0, RootCount: 0,
	}).Error; err != nil {
		t.Fatal(err)
	}
	return id, targetID
}

func fetchSubject(t *testing.T, db *gorm.DB, id uuid.UUID) entity.WysCommentSubject {
	t.Helper()
	var s entity.WysCommentSubject
	if err := db.First(&s, "id = ?", id).Error; err != nil {
		t.Fatal(err)
	}
	return s
}

func seedHash() string { return strings.Repeat("h", 64) }

func insertRootRow(t *testing.T, db *gorm.DB, subjectID, id uuid.UUID, createdAt time.Time, likes int64, status int16) {
	t.Helper()
	row := entity.WysComment{
		ID: id, SubjectID: subjectID, AuthorID: "u-seed",
		Content:     "seed root " + id.String()[:8],
		PayloadHash: seedHash(), Status: status,
		LikeCount: likes, Score: entity.CommentScore(likes, 0),
		CreatedAt: createdAt, UpdatedAt: createdAt,
	}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("seed root %s: %v", id, err)
	}
}

func insertReplyRow(t *testing.T, db *gorm.DB, subjectID, rootID, replyToID, id uuid.UUID, createdAt time.Time, likes int64) {
	t.Helper()
	row := entity.WysComment{
		ID: id, SubjectID: subjectID, RootID: &rootID, ReplyToID: &replyToID,
		AuthorID:    "u-seed",
		Content:     "seed reply " + id.String()[:8],
		PayloadHash: seedHash(), Status: entity.CommentStatusVisible,
		LikeCount: likes, Score: 0,
		CreatedAt: createdAt, UpdatedAt: createdAt,
	}
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("seed reply %s: %v", id, err)
	}
}

func expectExecError(t *testing.T, db *gorm.DB, wantSub, sql string, args ...interface{}) {
	t.Helper()
	err := db.Exec(sql, args...).Error
	if err == nil {
		t.Fatalf("期望错误含 %q，实际成功（sql: %s）", wantSub, sql)
	}
	if !strings.Contains(err.Error(), wantSub) {
		t.Fatalf("错误 %q 未包含 %q", err.Error(), wantSub)
	}
}

// ---- 迁移真实性：幂等 + 约束 + down 守卫 ----

func TestCommentStoreIntegration_MigrationUpIdempotent(t *testing.T) {
	db := openCommentDB(t)
	// TestMain 已跑过一次 up；再跑一遍必须无错（IF NOT EXISTS + DO 块 + ON CONFLICT）。
	if err := execMigrationSQL(db, migrationsPath(t, upMigrationFile)); err != nil {
		t.Fatalf("up 迁移重复执行不幂等: %v", err)
	}
}

func TestCommentStoreIntegration_PinCheckRootOnly(t *testing.T) {
	db := openCommentDB(t)
	subjectID, _ := newSubject(t, db)
	rootID := uuid.MustParse("00000000-0000-0000-0000-000000000101")
	replyID := uuid.MustParse("00000000-0000-0000-0000-000000000102")

	// 可见根置顶 OK。
	if err := db.Exec(`INSERT INTO wys_comments (id, subject_id, author_id, content, payload_hash, is_pinned, status, score)
		VALUES (?, ?, 'u-seed', 'pin root', ?, true, 0, 0)`,
		rootID, subjectID, seedHash()).Error; err != nil {
		t.Fatal(err)
	}
	// 非根置顶 → CHECK 拒绝。
	expectExecError(t, db, "ck_comment_pin_root_visible",
		`INSERT INTO wys_comments (id, subject_id, root_id, reply_to_id, author_id, content, payload_hash, is_pinned, status, score)
		 VALUES (?, ?, ?, ?, 'u-seed', 'reply pin', ?, true, 0, 0)`,
		replyID, subjectID, rootID, rootID, seedHash())
	// 隐藏根置顶 → CHECK 拒绝。
	expectExecError(t, db, "ck_comment_pin_root_visible",
		`INSERT INTO wys_comments (id, subject_id, author_id, content, payload_hash, is_pinned, status, score)
		 VALUES (?, ?, 'u-seed', 'hidden pin', ?, true, 1, 0)`,
		uuid.MustParse("00000000-0000-0000-0000-000000000103"), subjectID, seedHash())
	// 同 subject 第二条可见置顶根 → 部分唯一索引拒绝。
	expectExecError(t, db, "uq_comments_pinned",
		`INSERT INTO wys_comments (id, subject_id, author_id, content, payload_hash, is_pinned, status, score)
		 VALUES (?, ?, 'u-seed', 'second pin', ?, true, 0, 0)`,
		uuid.MustParse("00000000-0000-0000-0000-000000000104"), subjectID, seedHash())
}

func TestCommentStoreIntegration_SameSubjectFK(t *testing.T) {
	db := openCommentDB(t)
	subjectA, _ := newSubject(t, db)
	subjectB, _ := newSubject(t, db)
	rootA := uuid.MustParse("00000000-0000-0000-0000-000000000201")
	if err := db.Exec(`INSERT INTO wys_comments (id, subject_id, author_id, content, payload_hash, status, score)
		VALUES (?, ?, 'u-seed', 'root in A', ?, 0, 0)`, rootA, subjectA, seedHash()).Error; err != nil {
		t.Fatal(err)
	}
	// root_id 指向另一 subject → 复合自 FK 拒绝。
	expectExecError(t, db, "fk_comment_root_same_subject",
		`INSERT INTO wys_comments (id, subject_id, root_id, reply_to_id, author_id, content, payload_hash, status, score)
		 VALUES (?, ?, ?, ?, 'u-seed', 'cross root', ?, 0, 0)`,
		uuid.MustParse("00000000-0000-0000-0000-000000000202"), subjectB, rootA, rootA, seedHash())
	// reply_to 指向另一 subject（root_id 在 B 本身合法）→ 复合自 FK 拒绝。
	rootB := uuid.MustParse("00000000-0000-0000-0000-000000000205")
	if err := db.Exec(`INSERT INTO wys_comments (id, subject_id, author_id, content, payload_hash, status, score)
		VALUES (?, ?, 'u-seed', 'root in B', ?, 0, 0)`, rootB, subjectB, seedHash()).Error; err != nil {
		t.Fatal(err)
	}
	expectExecError(t, db, "fk_comment_reply_same_subject",
		`INSERT INTO wys_comments (id, subject_id, root_id, reply_to_id, author_id, content, payload_hash, status, score)
		 VALUES (?, ?, ?, ?, 'u-seed', 'cross reply', ?, 0, 0)`,
		uuid.MustParse("00000000-0000-0000-0000-000000000203"), subjectB, rootB, rootA, seedHash())
}

func TestCommentStoreIntegration_NonRootScoreInvariant(t *testing.T) {
	db := openCommentDB(t)
	subjectID, _ := newSubject(t, db)
	rootID := uuid.MustParse("00000000-0000-0000-0000-000000000301")
	if err := db.Exec(`INSERT INTO wys_comments (id, subject_id, author_id, content, payload_hash, status, like_count, score)
		VALUES (?, ?, 'u-seed', 'root', ?, 0, 1, 2)`, rootID, subjectID, seedHash()).Error; err != nil {
		t.Fatal(err)
	}
	// 根 score ≠ 2*like+reply → 拒绝。
	expectExecError(t, db, "ck_comment_score",
		`INSERT INTO wys_comments (id, subject_id, author_id, content, payload_hash, status, score)
		 VALUES (?, ?, 'u-seed', 'bad root score', ?, 0, 5)`,
		uuid.MustParse("00000000-0000-0000-0000-000000000302"), subjectID, seedHash())
	// 非根 score ≠ 0 → 拒绝。
	expectExecError(t, db, "ck_comment_score",
		`INSERT INTO wys_comments (id, subject_id, root_id, reply_to_id, author_id, content, payload_hash, status, like_count, score)
		 VALUES (?, ?, ?, ?, 'u-seed', 'reply nonzero score', ?, 0, 3, 5)`,
		uuid.MustParse("00000000-0000-0000-0000-000000000303"), subjectID, rootID, rootID, seedHash())
	// 非根 like_count>0 且 score=0 → 合法（回复点赞，修复前会被旧 score CHECK 拒掉）。
	if err := db.Exec(`INSERT INTO wys_comments (id, subject_id, root_id, reply_to_id, author_id, content, payload_hash, status, like_count, score)
		VALUES (?, ?, ?, ?, 'u-seed', 'liked reply', ?, 0, 3, 0)`,
		uuid.MustParse("00000000-0000-0000-0000-000000000304"), subjectID, rootID, rootID, seedHash()).Error; err != nil {
		t.Fatal(err)
	}
}

func TestCommentStoreIntegration_DownGuard(t *testing.T) {
	db := openCommentDB(t)
	if err := db.Exec(`INSERT INTO comment_migration_state (stage, note) VALUES ('D', 'integration guard probe') ON CONFLICT (stage) DO NOTHING`).Error; err != nil {
		t.Fatal(err)
	}
	err := execMigrationSQL(db, migrationsPath(t, downMigrationFile))
	if err == nil || !strings.Contains(err.Error(), "refuse destructive down") {
		t.Fatalf("阶段 D 下 down 必须被守卫拒绝，实际 err=%v", err)
	}
	if err := db.Exec(`DELETE FROM comment_migration_state WHERE stage = 'D'`).Error; err != nil {
		t.Fatal(err)
	}
}

// ---- 行为：最后一条回复往返（已批准可见性口径） ----

// 状态操作尚未实现（S1b），fixture 按 §4.5 增量表手工模拟真实 op 会做的计数变化。
func applyRootHideFixture(t *testing.T, db *gorm.DB, subjectID, rootID uuid.UUID) {
	t.Helper()
	if err := db.Exec(`UPDATE wys_comments SET status = 1 WHERE id = ?`, rootID).Error; err != nil {
		t.Fatal(err)
	}
	// 隐藏根仍有可见后代 → C 不变，root_count 不动；score 按口径不变。
	if err := db.Exec(`UPDATE wys_comment_subjects SET comment_count = comment_count - 1 WHERE id = ?`, subjectID).Error; err != nil {
		t.Fatal(err)
	}
}

func applyReplyHideFixture(t *testing.T, db *gorm.DB, subjectID, rootID, replyID uuid.UUID) {
	t.Helper()
	if err := db.Exec(`UPDATE wys_comments SET status = 1 WHERE id = ?`, replyID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE wys_comments SET reply_count = reply_count - 1, score = score - 1 WHERE id = ?`, rootID).Error; err != nil {
		t.Fatal(err)
	}
	// 失去最后一条可见后代 → C true→false → root_count -1（此处场景已知，差值写死；S1b op 按谓词计算）。
	if err := db.Exec(`UPDATE wys_comment_subjects SET comment_count = comment_count - 1, root_count = root_count - 1 WHERE id = ?`, subjectID).Error; err != nil {
		t.Fatal(err)
	}
}

func applyReplyUnhideFixture(t *testing.T, db *gorm.DB, subjectID, rootID, replyID uuid.UUID) {
	t.Helper()
	if err := db.Exec(`UPDATE wys_comments SET status = 0 WHERE id = ?`, replyID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE wys_comments SET reply_count = reply_count + 1, score = score + 1 WHERE id = ?`, rootID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE wys_comment_subjects SET comment_count = comment_count + 1, root_count = root_count + 1 WHERE id = ?`, subjectID).Error; err != nil {
		t.Fatal(err)
	}
}

func TestCommentStoreIntegration_LastReplyContainerTransitions(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := context.Background()
	subjectID, targetID := newSubject(t, db)

	root, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u1", Content: "root", ClientMsgID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if s := fetchSubject(t, db, subjectID); s.RootCount != 1 || s.CommentCount != 1 {
		t.Fatalf("after root root_count=%d comment_count=%d", s.RootCount, s.CommentCount)
	}
	reply1, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u2", Content: "first visible reply", ClientMsgID: uuid.NewString(),
		RootID: &root.ID, ReplyToID: &root.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 隐藏根（仍有可见后代）：comment_count -1，root_count 保持 1，score 恒等式保持。
	applyRootHideFixture(t, db, subjectID, root.ID)
	if s := fetchSubject(t, db, subjectID); s.RootCount != 1 || s.CommentCount != 1 {
		t.Fatalf("hide root with visible descendant: root_count=%d comment_count=%d", s.RootCount, s.CommentCount)
	}

	// 直接回复隐藏根 → 拒绝（can_reply=false）。
	_, err = repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u3", Content: "reply to hidden root", ClientMsgID: uuid.NewString(),
		RootID: &root.ID, ReplyToID: &root.ID,
	})
	if !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("reply to hidden root must be rejected, got %v", err)
	}

	// 回复隐藏根下的可见后代 → 允许；comment_count +1，根 reply_count/score +1。
	if _, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u3", Content: "reply to visible descendant", ClientMsgID: uuid.NewString(),
		RootID: &root.ID, ReplyToID: &reply1.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if s := fetchSubject(t, db, subjectID); s.CommentCount != 2 || s.RootCount != 1 {
		t.Fatalf("reply under hidden root: comment_count=%d root_count=%d", s.CommentCount, s.RootCount)
	}
	var rootRow entity.WysComment
	if err := db.First(&rootRow, "id = ?", root.ID).Error; err != nil {
		t.Fatal(err)
	}
	if rootRow.ReplyCount != 2 || rootRow.Score != entity.CommentScore(rootRow.LikeCount, rootRow.ReplyCount) {
		t.Fatalf("root reply_count=%d score=%d like=%d", rootRow.ReplyCount, rootRow.Score, rootRow.LikeCount)
	}

	// 隐藏该可见后代：失去最后一条可见后代 → C true→false，root_count 1→0，永不为负。
	applyReplyHideFixture(t, db, subjectID, root.ID, reply1.ID)
	if s := fetchSubject(t, db, subjectID); s.RootCount != 0 || s.CommentCount != 1 {
		t.Fatalf("hide last visible reply: root_count=%d comment_count=%d", s.RootCount, s.CommentCount)
	}

	// 回复已隐藏的后代 → 拒绝。
	_, err = repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u3", Content: "reply to hidden descendant", ClientMsgID: uuid.NewString(),
		RootID: &root.ID, ReplyToID: &reply1.ID,
	})
	if !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("reply to hidden descendant must be rejected, got %v", err)
	}

	// unhide 后代：C false→true，root_count +1；score 恒等式全程保持。
	applyReplyUnhideFixture(t, db, subjectID, root.ID, reply1.ID)
	if s := fetchSubject(t, db, subjectID); s.RootCount != 1 || s.CommentCount != 2 {
		t.Fatalf("unhide reply: root_count=%d comment_count=%d", s.RootCount, s.CommentCount)
	}
}

// ---- 行为：并发创建同 key ----

func TestCommentStoreIntegration_ConcurrentCreateSameKey(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := context.Background()
	subjectID, targetID := newSubject(t, db)

	const workers = 8
	key := "race-" + uuid.NewString()
	input := CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u-race", Content: "same payload", ClientMsgID: key,
	}
	results := make([]*entity.WysComment, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = repo.CreateUnifiedComment(ctx, input)
		}(i)
	}
	wg.Wait()
	ids := map[uuid.UUID]int{}
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("同 key 同载荷并发必须全部幂等成功: worker %d err=%v", i, errs[i])
		}
		ids[results[i].ID]++
	}
	if len(ids) != 1 {
		t.Fatalf("期望单条胜出行，得到 %d 个不同 id", len(ids))
	}
	var n int64
	if err := db.Model(&entity.WysComment{}).
		Where("subject_id = ? AND author_id = ? AND client_msg_id = ?", subjectID, input.AuthorID, key).
		Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("同 key 落库行数=%d want 1", n)
	}
	if s := fetchSubject(t, db, subjectID); s.CommentCount != 1 || s.RootCount != 1 {
		t.Fatalf("计数必须只加一次: comment_count=%d root_count=%d", s.CommentCount, s.RootCount)
	}
}

func TestCommentStoreIntegration_ConcurrentCreateSameKeyDifferentPayload(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := context.Background()
	subjectID, targetID := newSubject(t, db)

	const workers = 8
	key := "race-conflict-" + uuid.NewString()
	payloads := []string{"payload A", "payload B"}
	results := make([]*entity.WysComment, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			in := CommentCreateInput{
				SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
				AuthorID: "u-race", Content: payloads[i%2], ClientMsgID: key,
			}
			results[i], errs[i] = repo.CreateUnifiedComment(ctx, in)
		}(i)
	}
	wg.Wait()

	winners := map[uuid.UUID]int{}
	conflicts := 0
	for i := range errs {
		var conflict *CommentConflictError
		switch {
		case errs[i] == nil:
			winners[results[i].ID]++
		case errors.As(errs[i], &conflict):
			conflicts++
		default:
			t.Fatalf("worker %d 非预期错误: %v", i, errs[i])
		}
	}
	if len(winners) != 1 || conflicts == 0 {
		t.Fatalf("同 key 异载荷：恰一行胜出 + 其余 409，实际 winners=%v conflicts=%d", winners, conflicts)
	}
	// 胜出者拿到的必须就是库中那一行；落败者一律 409。
	var winnerID uuid.UUID
	for id := range winners {
		winnerID = id
	}
	var winnerRow entity.WysComment
	if err := db.First(&winnerRow, "id = ?", winnerID).Error; err != nil {
		t.Fatal(err)
	}
	if winnerRow.ClientMsgID == nil || *winnerRow.ClientMsgID != key {
		t.Fatalf("胜出行 client_msg_id=%v want %s", winnerRow.ClientMsgID, key)
	}
	if s := fetchSubject(t, db, subjectID); s.CommentCount != 1 || s.RootCount != 1 {
		t.Fatalf("计数必须只加一次: comment_count=%d root_count=%d", s.CommentCount, s.RootCount)
	}
}

// ---- 行为：微秒精度分页（同毫秒内不跳不重） ----

type seedRow struct {
	id    uuid.UUID
	offUS int64 // 距 base 的微秒偏移（全部落在同一毫秒内）
	likes int64
}

func seedID(n int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012d", n))
}

func idsOf(rows []seedRow) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.id)
	}
	return out
}

func traverseRoots(t *testing.T, repo *PostgresRepository, subjectID uuid.UUID, sortKind string, limit int) []entity.WysComment {
	t.Helper()
	ctx := context.Background()
	var collected []entity.WysComment
	cursor := ""
	pages := 0
	for {
		page, err := repo.ListUnifiedRoots(ctx, CommentListFilter{SubjectID: subjectID, Sort: sortKind, Cursor: cursor, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		collected = append(collected, page.List...)
		pages++
		if !page.HasMore {
			if page.NextCursor != "" {
				t.Fatalf("末页必须缺省 next 游标，得到 %q", page.NextCursor)
			}
			break
		}
		if page.NextCursor == "" {
			t.Fatal("HasMore=true 时 next 游标不能为空")
		}
		cursor = page.NextCursor
		if pages > 100 {
			t.Fatal("分页未收敛")
		}
	}
	return collected
}

func assertExactSequence(t *testing.T, got []entity.WysComment, want []uuid.UUID) {
	t.Helper()
	seen := map[uuid.UUID]int{}
	for _, r := range got {
		seen[r.ID]++
	}
	for id, n := range seen {
		if n > 1 {
			t.Fatalf("id %s 重复出现 %d 次（重复）", id, n)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("遍历行数=%d want %d（跳行）", len(got), len(want))
	}
	for i := range want {
		if got[i].ID != want[i] {
			t.Fatalf("第 %d 行 id=%s want %s（顺序错）", i, got[i].ID, want[i])
		}
	}
}

// sortSeedRows 独立于生产代码重算期望顺序：latest/hot 为 (键 DESC, created_at DESC, id DESC)。
func sortSeedRows(rows []seedRow, key func(seedRow) int64, desc bool) []seedRow {
	out := append([]seedRow(nil), rows...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if key(a) != key(b) {
			if desc {
				return key(a) > key(b)
			}
			return key(a) < key(b)
		}
		if a.offUS != b.offUS {
			if desc {
				return a.offUS > b.offUS
			}
			return a.offUS < b.offUS
		}
		if desc {
			return a.id.String() > b.id.String()
		}
		return a.id.String() < b.id.String()
	})
	return out
}

func TestCommentStoreIntegration_PaginationSameMillisecond(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	subjectID, _ := newSubject(t, db)
	// 全部行共享同一毫秒：base=.123000s，偏移 ≤990µs。含两处精确同时间戳平局。
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC).Add(123 * time.Microsecond)
	rows := []seedRow{
		{seedID(1), 990, 4},
		{seedID(2), 900, 1},
		{seedID(3), 900, 5}, // 与 id2 精确同时间戳，靠 id DESC 平局
		{seedID(4), 800, 3},
		{seedID(5), 700, 0},
		{seedID(6), 700, 2}, // 与 id5 平局
		{seedID(7), 600, 1},
		{seedID(8), 500, 6},
		{seedID(9), 400, 5},
		{seedID(10), 300, 0},
		{seedID(11), 200, 1},
		{seedID(12), 100, 2},
	}
	// 乱序落库，防止插入顺序掩盖排序问题。
	insertOrder := []int{12, 1, 7, 3, 9, 2, 10, 5, 11, 4, 8, 6}
	for _, n := range insertOrder {
		for _, r := range rows {
			if r.id == seedID(n) {
				insertRootRow(t, db, subjectID, r.id, base.Add(time.Duration(r.offUS)*time.Microsecond), r.likes, entity.CommentStatusVisible)
			}
		}
	}
	if err := db.Model(&entity.WysCommentSubject{}).Where("id = ?", subjectID).
		Updates(map[string]any{"comment_count": int64(12), "root_count": int64(12)}).Error; err != nil {
		t.Fatal(err)
	}

	t.Run("latest", func(t *testing.T) {
		expected := idsOf(sortSeedRows(rows, func(r seedRow) int64 { return 0 }, true))
		got := traverseRoots(t, repo, subjectID, CommentSortLatest, 3)
		assertExactSequence(t, got, expected)
	})

	t.Run("hot", func(t *testing.T) {
		expected := idsOf(sortSeedRows(rows, func(r seedRow) int64 { return entity.CommentScore(r.likes, 0) }, true))
		got := traverseRoots(t, repo, subjectID, CommentSortHot, 3)
		assertExactSequence(t, got, expected)
	})
}

func TestCommentStoreIntegration_PaginationHiddenHighScoreExcluded(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	subjectID, _ := newSubject(t, db)
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC).Add(500 * time.Microsecond)

	visible := []seedRow{
		{seedID(41), 100, 0},
		{seedID(42), 200, 0},
		{seedID(43), 300, 1},
	}
	for _, r := range visible {
		insertRootRow(t, db, subjectID, r.id, base.Add(time.Duration(r.offUS)*time.Microsecond), r.likes, entity.CommentStatusVisible)
	}
	// score 最高（likes=9 → 18）但隐藏且无后代 → 不满足容器谓词，latest/hot 都必须排除。
	insertRootRow(t, db, subjectID, seedID(44), base.Add(900*time.Microsecond), 9, entity.CommentStatusHidden)
	if err := db.Model(&entity.WysCommentSubject{}).Where("id = ?", subjectID).
		Updates(map[string]any{"comment_count": int64(3), "root_count": int64(3)}).Error; err != nil {
		t.Fatal(err)
	}

	expected := idsOf(sortSeedRows(visible, func(r seedRow) int64 { return 0 }, true))
	gotLatest := traverseRoots(t, repo, subjectID, CommentSortLatest, 2)
	assertExactSequence(t, gotLatest, expected)

	expectedHot := idsOf(sortSeedRows(visible, func(r seedRow) int64 { return entity.CommentScore(r.likes, 0) }, true))
	gotHot := traverseRoots(t, repo, subjectID, CommentSortHot, 2)
	assertExactSequence(t, gotHot, expectedHot)
}

func TestCommentStoreIntegration_ReplyPaginationSameMillisecond(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := context.Background()
	subjectID, targetID := newSubject(t, db)
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC).Add(700 * time.Microsecond)

	root, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u1", Content: "root", ClientMsgID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	replies := []seedRow{
		{seedID(21), 100, 0},
		{seedID(22), 200, 1},
		{seedID(23), 300, 0},
		{seedID(24), 300, 0}, // 与 id23 精确同时间戳，ASC 按 id ASC 平局
		{seedID(25), 400, 0},
		{seedID(26), 500, 2},
		{seedID(27), 600, 0},
		{seedID(28), 700, 0},
		{seedID(29), 800, 1},
		{seedID(30), 900, 0},
	}
	// 乱序落库。
	for _, n := range []int{30, 21, 27, 23, 29, 22, 26, 25, 28, 24} {
		for _, r := range replies {
			if r.id == seedID(n) {
				insertReplyRow(t, db, subjectID, root.ID, root.ID, r.id, base.Add(time.Duration(r.offUS)*time.Microsecond), r.likes)
			}
		}
	}
	if err := db.Model(&entity.WysComment{}).Where("id = ?", root.ID).
		Updates(map[string]any{"reply_count": int64(10), "score": int64(10)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.WysCommentSubject{}).Where("id = ?", subjectID).
		Updates(map[string]any{"comment_count": int64(11), "root_count": int64(1)}).Error; err != nil {
		t.Fatal(err)
	}

	expected := idsOf(sortSeedRows(replies, func(r seedRow) int64 { return 0 }, false))

	var collected []entity.WysComment
	cursor := ""
	pages := 0
	for {
		page, err := repo.ListUnifiedReplies(ctx, root.ID, cursor, 3)
		if err != nil {
			t.Fatal(err)
		}
		if pages == 0 && page.TotalVisible != 10 {
			t.Fatalf("后代列表 total_visible=%d want 10", page.TotalVisible)
		}
		collected = append(collected, page.List...)
		pages++
		if !page.HasMore {
			if page.NextCursor != "" {
				t.Fatalf("末页必须缺省 next 游标，得到 %q", page.NextCursor)
			}
			break
		}
		if page.NextCursor == "" {
			t.Fatal("HasMore=true 时 next 游标不能为空")
		}
		cursor = page.NextCursor
		if pages > 100 {
			t.Fatal("分页未收敛")
		}
	}
	assertExactSequence(t, collected, expected)
}

// ---- 行为：列表边界区分 + 点赞可见性 ----

func TestCommentStoreIntegration_ListUnifiedReplies_NotRootOrMissing(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := context.Background()
	subjectID, targetID := newSubject(t, db)

	root, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u1", Content: "root", ClientMsgID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u2", Content: "reply", ClientMsgID: uuid.NewString(),
		RootID: &root.ID, ReplyToID: &root.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := repo.ListUnifiedReplies(ctx, reply.ID, "", 10); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("后代 id 当 root_id 必须报 Invalid，got %v", err)
	}
	if _, err := repo.ListUnifiedReplies(ctx, uuid.New(), "", 10); !errors.Is(err, ErrCommentNotFound) {
		t.Fatalf("不存在的 root_id 必须报 NotFound，got %v", err)
	}
	page, err := repo.ListUnifiedReplies(ctx, root.ID, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if page.TotalVisible != 1 || len(page.List) != 1 || page.List[0].ID != reply.ID {
		t.Fatalf("空根结果应为空页，got total=%d list=%d", page.TotalVisible, len(page.List))
	}
	if page.NextCursor != "" || page.HasMore {
		t.Fatalf("单页结果不应有游标: next=%q hasMore=%v", page.NextCursor, page.HasMore)
	}
}

func TestCommentStoreIntegration_LikeVisibilityAndReplyScore(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := context.Background()
	subjectID, targetID := newSubject(t, db)

	root, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u1", Content: "root", ClientMsgID: uuid.NewString(),
	})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := repo.CreateUnifiedComment(ctx, CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u2", Content: "reply", ClientMsgID: uuid.NewString(),
		RootID: &root.ID, ReplyToID: &root.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 点赞回复（非根）：like_count +1，score 恒 0（旧 score CHECK 下此操作会 500）。
	res, err := repo.LikeUnifiedComment(ctx, reply.ID, "u-liker", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.LikeCount != 1 || !res.IsLiked {
		t.Fatalf("reply like result=%+v", res)
	}
	var replyRow entity.WysComment
	if err := db.First(&replyRow, "id = ?", reply.ID).Error; err != nil {
		t.Fatal(err)
	}
	if replyRow.LikeCount != 1 || replyRow.Score != 0 {
		t.Fatalf("reply like_count=%d score=%d want 1/0", replyRow.LikeCount, replyRow.Score)
	}

	// 点赞根：score = 2*1+1 = 3。
	if _, err := repo.LikeUnifiedComment(ctx, root.ID, "u-liker", true); err != nil {
		t.Fatal(err)
	}
	var rootRow entity.WysComment
	if err := db.First(&rootRow, "id = ?", root.ID).Error; err != nil {
		t.Fatal(err)
	}
	if rootRow.LikeCount != 1 || rootRow.Score != 3 {
		t.Fatalf("root like_count=%d score=%d want 1/3", rootRow.LikeCount, rootRow.Score)
	}

	// 隐藏根后：新增点赞拒绝。
	if err := db.Exec(`UPDATE wys_comments SET status = 1 WHERE id = ?`, root.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LikeUnifiedComment(ctx, root.ID, "u-other", true); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("hidden root like must be rejected, got %v", err)
	}
	// 取消自己的点赞仍允许（移除既存 like，计数反减）。
	if _, err := repo.LikeUnifiedComment(ctx, root.ID, "u-liker", false); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&rootRow, "id = ?", root.ID).Error; err != nil {
		t.Fatal(err)
	}
	if rootRow.LikeCount != 0 || rootRow.Score != 1 {
		t.Fatalf("unlike hidden root: like_count=%d score=%d want 0/1", rootRow.LikeCount, rootRow.Score)
	}

	// 删除态（墓碑）回复：点赞拒绝。
	if err := db.Exec(`UPDATE wys_comments SET status = 2 WHERE id = ?`, reply.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LikeUnifiedComment(ctx, reply.ID, "u-liker2", true); !errors.Is(err, ErrCommentInvalid) {
		t.Fatalf("deleted reply like must be rejected, got %v", err)
	}
}

// ---- 保留：幂等 409 / 孤儿 subject ----

func TestCommentStoreIntegration_IdempotencyAndConflict(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := context.Background()
	subjectID, targetID := newSubject(t, db)
	in := CommentCreateInput{
		SubjectID: subjectID, TargetType: entity.CommentTargetPost, TargetID: targetID,
		AuthorID: "u1", Content: "same", ClientMsgID: "idem-1",
	}
	first, err := repo.CreateUnifiedComment(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.CreateUnifiedComment(ctx, in)
	if err != nil || second.ID != first.ID {
		t.Fatalf("idempotent replay got id=%v err=%v", second, err)
	}
	in.Content = "different"
	_, err = repo.CreateUnifiedComment(ctx, in)
	var conflict *CommentConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("payload conflict err=%v want CommentConflictError", err)
	}
}

func TestCommentStoreIntegration_OrphanSubjectPreserved(t *testing.T) {
	db := openCommentDB(t)
	repo := NewPostgresRepository(db)
	ctx := context.Background()
	subjectID := uuid.New()
	targetID := uuid.New()
	if err := repo.EnsureSubject(ctx, subjectID, entity.CommentTargetArticle, targetID, nil); err != nil {
		t.Fatal(err)
	}
	var s entity.WysCommentSubject
	if err := db.First(&s, "id = ?", subjectID).Error; err != nil {
		t.Fatal(err)
	}
	if s.AuthorID != nil {
		t.Fatalf("orphan author_id must stay NULL, got %v", *s.AuthorID)
	}
}

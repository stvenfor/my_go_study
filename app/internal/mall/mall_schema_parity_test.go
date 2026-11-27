package mall

import (
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm/schema"
	"model/entity"
)

// 两侧真相源：内嵌 SQL（启动建表）与 migrations/（人工迁移）。
// AGENTS.md 的 dual-truth 硬规则要求二者同形，本文件是唯一的自动闸门。
const (
	embeddedSchemaRel = "app/internal/repository/postgres/sql/mall_schema.sql"
	migrationUpRel    = "migrations/20261125110000_mall_aftersales.up.sql"
	migrationDownRel  = "migrations/20261125110000_mall_aftersales.down.sql"
	blockMarker       = "-- 与 migrations/20261125110000_mall_aftersales.up.sql 同形"
)

// readRepoFile 读仓库根相对路径。go test 的 cwd 是包目录（app/internal/mall），
// 所以先按原样试，再退两级目录试。
func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		p := dir + "/" + rel
		if b, err := os.ReadFile(p); err == nil {
			return string(b)
		}
		parent := strings.LastIndex(dir, "/")
		if parent <= 0 {
			break
		}
		dir = dir[:parent]
	}
	t.Fatalf("从 %s 向上六级找不到 %s", mustwd(), rel)
	return ""
}

func mustwd() string {
	w, _ := os.Getwd()
	return w
}

// normalizeSQL 去掉行尾空白与空行，便于逐行比对。
func normalizeSQL(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if t := strings.TrimRight(l, " \t"); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

// TestMallSchemaParity 断言内嵌 SQL 的 ma-2 段落与迁移脚本逐行一致。
//
// 只比段落而不是整文件：内嵌文件另有 base 建表段与历史补列段，
// 那些不在本片改动范围，强求一致会把既有漂移也算成本片失败。
func TestMallSchemaParity(t *testing.T) {
	embedded := readRepoFile(t, embeddedSchemaRel)
	up := readRepoFile(t, migrationUpRel)

	idx := strings.Index(embedded, blockMarker)
	if idx < 0 {
		t.Fatalf("内嵌 schema 里找不到 ma-2 段落标记 %q —— 段落被删或标记被改，闸门失效", blockMarker)
	}
	// 标记行之后还有一行 -- ===== 分隔线，真正的 DDL 从再下一行开始。
	rest := embedded[idx:]
	rest = dropLine(rest)
	rest = dropLine(rest)
	embeddedBlock := normalizeSQL(rest)

	// 迁移脚本前三行是文件头注释，第四行起是 DDL。
	upLines := strings.Split(up, "\n")
	if len(upLines) < 4 {
		t.Fatal("迁移脚本行数异常")
	}
	upBlock := normalizeSQL(strings.Join(upLines[3:], "\n"))

	if len(embeddedBlock) < 2000 || len(upBlock) < 2000 {
		t.Fatalf("段落异常短：embedded=%d up=%d —— 切分逻辑失效", len(embeddedBlock), len(upBlock))
	}
	if embeddedBlock != upBlock {
		e, u := strings.Split(embeddedBlock, "\n"), strings.Split(upBlock, "\n")
		n := len(e)
		if len(u) > n {
			n = len(u)
		}
		for i := 0; i < n; i++ {
			var a, b string
			if i < len(e) {
				a = e[i]
			}
			if i < len(u) {
				b = u[i]
			}
			if a != b {
				t.Fatalf("两侧 DDL 第 %d 行起不一致：\n  内嵌: %s\n  迁移: %s\n（改了一边就要同步另一边）", i+1, a, b)
			}
		}
	}
}

func dropLine(s string) string {
	if i := strings.Index(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return ""
}

// TestMallSchemaDownCoversUp 断言 up 里新建的每张表、每个补列都能在 down 里回退。
func TestMallSchemaDownCoversUp(t *testing.T) {
	up := readRepoFile(t, migrationUpRel)
	down := readRepoFile(t, migrationDownRel)

	for _, m := range regexp.MustCompile(`CREATE TABLE IF NOT EXISTS (wys_mall_\w+)`).FindAllStringSubmatch(up, -1) {
		if !strings.Contains(down, "DROP TABLE IF EXISTS "+m[1]) {
			t.Errorf("up 建表 %s，down 里缺 DROP TABLE", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`ALTER TABLE (wys_mall_\w+) ADD COLUMN IF NOT EXISTS (\w+)`).FindAllStringSubmatch(up, -1) {
		if !strings.Contains(down, "DROP COLUMN IF EXISTS "+m[2]) {
			t.Errorf("up 给 %s 补列 %s，down 里缺 DROP COLUMN", m[1], m[2])
		}
	}
}

var createTableRe = regexp.MustCompile(`(?s)CREATE TABLE IF NOT EXISTS (wys_mall_\w+) \((.*?)\n\)`)

// stripSQLComments 按行剥掉 -- 注释（本仓库 DDL 里没有字符串字面量含 -- 的情况）。
func stripSQLComments(body string) string {
	lines := strings.Split(body, "\n")
	for i, l := range lines {
		if j := strings.Index(l, "--"); j >= 0 {
			lines[i] = l[:j]
		}
	}
	return strings.Join(lines, "\n")
}

// ddlColumns 解析 CREATE TABLE 的列名：按顶层逗号切分，跳过 CONSTRAINT 段。
// 括号深度用于跨行识别（CHECK 约束是多行的）。
func ddlColumns(t *testing.T, sqlText, table string) []string {
	t.Helper()
	for _, m := range createTableRe.FindAllStringSubmatch(sqlText, -1) {
		if m[1] != table {
			continue
		}
		var cols []string
		// 先剥掉行内 -- 注释：注释里出现过逗号与方括号（items_snapshot 的例子），
		// 不剥的话下面的深度/逗号切分会把注释当成列名。
		body := stripSQLComments(m[2])
		depth := 0
		item := strings.Builder{}
		flush := func() {
			s := strings.TrimSpace(item.String())
			item.Reset()
			if s == "" {
				return
			}
			up := strings.ToUpper(s)
			if strings.HasPrefix(up, "CONSTRAINT") || strings.HasPrefix(up, "PRIMARY KEY") {
				return
			}
			cols = append(cols, strings.Fields(s)[0])
		}
		for _, r := range body {
			switch r {
			case '(':
				depth++
				item.WriteRune(r)
			case ')':
				depth--
				item.WriteRune(r)
			case ',':
				if depth == 0 {
					flush()
				} else {
					item.WriteRune(r)
				}
			default:
				item.WriteRune(r)
			}
		}
		flush()
		return cols
	}
	return nil
}

// TestMallAftersalesEntityMatchesDDL 断言新实体的 gorm 列集合与 DDL 列集合一致。
// 列名取自 gorm 自己的 schema.Parse，避免手搓 snake_case 口径不一致。
func TestMallAftersalesEntityMatchesDDL(t *testing.T) {
	sqlText := readRepoFile(t, embeddedSchemaRel)

	cases := []struct {
		table string
		probe any
		// alterCols：不在 CREATE TABLE 里、由本迁移后续 ALTER 补上的列。
		alterCols []string
	}{
		{entity.WysMallShipmentTable, &entity.WysMallShipment{}, nil},
		{entity.WysMallReturnTable, &entity.WysMallReturn{}, nil},
		{entity.WysMallReturnItemTable, &entity.WysMallReturnItem{}, nil},
		{entity.WysMallReturnLogTable, &entity.WysMallReturnLog{}, nil},
		{entity.WysMallReturnPolicyTable, &entity.WysMallReturnPolicy{}, nil},
		{entity.WysMallStockLogTable, &entity.WysMallStockLog{}, nil},
		{entity.WysMallRefundTable, &entity.WysMallRefund{}, []string{
			"out_refund_no", "return_id", "points", "reason", "operator_user_id", "succeeded_at",
		}},
	}

	for _, c := range cases {
		t.Run(c.table, func(t *testing.T) {
			ddl := map[string]bool{}
			for _, col := range append(ddlColumns(t, sqlText, c.table), c.alterCols...) {
				ddl[col] = true
			}
			if len(ddl) == 0 {
				t.Fatalf("内嵌 schema 里解析不到表 %s 的列", c.table)
			}
			st, err := schema.Parse(c.probe, &sync.Map{}, schema.NamingStrategy{})
			if err != nil {
				t.Fatalf("解析实体失败: %v", err)
			}
			if st.Table != c.table {
				t.Fatalf("实体 TableName()=%s，期望 %s", st.Table, c.table)
			}
			for col := range ddl {
				if _, ok := st.FieldsByDBName[col]; !ok {
					t.Errorf("DDL 有列 %s，实体 %s 没映射", col, st.Name)
				}
			}
			for col := range st.FieldsByDBName {
				if !ddl[col] {
					t.Errorf("实体 %s 映射了列 %s，DDL 里没有", st.Name, col)
				}
			}
		})
	}
}

// TestMallPaymentAndOrderItemNewColumns 只看本片补的两个列（既有实体字段多，不全量比）。
func TestMallPaymentAndOrderItemNewColumns(t *testing.T) {
	sqlText := readRepoFile(t, embeddedSchemaRel)
	for _, c := range []struct{ table, col string }{
		{entity.WysMallPaymentTable, "refunded_amount"},
		{entity.WysMallOrderItemTable, "returned_qty"},
	} {
		if !strings.Contains(sqlText, c.col) {
			t.Errorf("内嵌 schema 缺列 %s.%s", c.table, c.col)
		}
	}
	st, err := schema.Parse(&entity.WysMallPayment{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.FieldsByDBName["refunded_amount"]; !ok {
		t.Error("WysMallPayment 未映射 refunded_amount")
	}
	oi, err := schema.Parse(&entity.WysMallOrderItem{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := oi.FieldsByDBName["returned_qty"]; !ok {
		t.Error("WysMallOrderItem 未映射 returned_qty")
	}
}

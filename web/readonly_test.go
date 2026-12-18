package web

import (
	"strings"
	"testing"
)

func TestGuardReadOnlySQL(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want bool // true = 允许
	}{
		{"简单 SELECT", "SELECT 1", true},
		{"带 WHERE 的 SELECT", "SELECT id FROM t WHERE id = 1", true},
		{"VALUES", "VALUES (1), (2)", true},
		{"WITH 只读", "WITH x AS (SELECT 1 AS n) SELECT * FROM x", true},
		{"EXPLAIN 无 ANALYZE", "EXPLAIN SELECT * FROM t", true},
		{"SHOW", "SHOW server_version", true},
		{"多条只读", "SELECT 1; SELECT 2", true},
		{"大小写混合", "select 1", true},

		{"DELETE", "DELETE FROM t", false},
		{"UPDATE", "UPDATE t SET a = 1", false},
		{"INSERT", "INSERT INTO t VALUES (1)", false},
		{"CREATE", "CREATE TABLE x (a int)", false},
		{"DROP", "DROP TABLE t", false},
		{"TRUNCATE", "TRUNCATE t", false},
		{"ANALYZE", "ANALYZE", false},
		{"VACUUM", "VACUUM", false},
		{"COPY", "COPY t FROM STDIN", false},
		{"EXPLAIN ANALYZE DELETE", "EXPLAIN ANALYZE DELETE FROM t", false},
		{"EXPLAIN ANALYZE SELECT", "EXPLAIN ANALYZE SELECT * FROM t", false},
		{"EXPLAIN DELETE", "EXPLAIN DELETE FROM t", false},
		{"多语句夹带 DELETE", "SELECT 1; DELETE FROM t", false},
		{"多语句夹带 INSERT", "SELECT 1; INSERT INTO t VALUES (1)", false},
		{"WITH 后接 DELETE", "WITH x AS (SELECT 1) DELETE FROM t", false},
		{"空语句", "", false},
		{"语法错", "SELEC 1", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := guardReadOnlySQL(tt.sql)
			if tt.want && err != nil {
				t.Errorf("应允许 %q，但被拒：%v", tt.sql, err)
			}
			if !tt.want && err == nil {
				t.Errorf("应拒绝 %q，但放行了", tt.sql)
			}
		})
	}
}

// 前端正则的漏洞要有明确的错误信息，别让 AI 以为只是网络问题。
func TestGuardReadOnlyErrorMessage(t *testing.T) {
	err := guardReadOnlySQL("SELECT 1; DELETE FROM t")
	if err == nil {
		t.Fatal("多语句夹带写操作应被拒")
	}
	if !strings.Contains(err.Error(), "只读查询只允许") {
		t.Errorf("错误信息应说明只读限制，得到：%v", err)
	}
}

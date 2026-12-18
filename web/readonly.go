package web

import (
	"fmt"

	"godb/sql"
)

// guardReadOnlySQL 逐条校验一段 SQL 没有副作用，供 AI 的 query_db 工具走
// /api/query?readOnly 时使用。
//
// 为什么不能只靠前端正则：正则只认开头，挡不住
//   - 「SELECT 1; DELETE FROM t」这种多语句夹带；
//   - 「EXPLAIN ANALYZE DELETE FROM t」——带 ANALYZE 会把内层真的执行一遍。
//
// 这里用 parser 把整段拆成语句，逐条按 AST 类型判定：只有 SELECT / VALUES /
// WITH...SELECT（parser 把它们都归为 *sql.Select）、EXPLAIN(无 ANALYZE) 和
// SHOW 算只读；其余（INSERT/UPDATE/DELETE/DDL/ANALYZE/COPY...）一律拒绝。
func guardReadOnlySQL(input string) error {
	stmts, err := sql.Parse(input)
	if err != nil {
		return fmt.Errorf("只读查询解析失败：%v", err)
	}
	for _, st := range stmts {
		if !isReadOnlyStmt(st) {
			return fmt.Errorf("只读查询只允许 SELECT / VALUES / EXPLAIN（不带 ANALYZE）/ SHOW，收到 %T；写操作请用脚本 + run_http", st)
		}
	}
	return nil
}

// isReadOnlyStmt 判单条语句是否无副作用。EXPLAIN 递归检查内层：不带 ANALYZE
// 的 EXPLAIN DELETE 在 godb 里不执行，但为稳妥起见，AI 只读路径连解释写操作
// 也一并拒绝（AI 没有解释 DELETE 的正当需求）。
func isReadOnlyStmt(st sql.Statement) bool {
	switch v := st.(type) {
	case *sql.Select:
		return true
	case *sql.Explain:
		return !v.Analyze && isReadOnlyStmt(v.Stmt)
	case *sql.Show:
		return true
	default:
		return false
	}
}

package web

import (
	"strings"

	"godb/db"
	"godb/gojs"
	"godb/sql"
)

// 从 SQL 里"看出来"这一行是什么形状。
//
// 为什么要做这件事：注解（`/** @type {GojsSchema["employees"][]} */`）能让编辑器
// 给出列名，但让用户为每一条查询手写一行注解，等于把手动劳动换了个地方。
// 而绝大多数查询是 `select * from employees` 这种 —— 表就在语句里写着，
// 我们没有理由再问一遍。
//
// 边界刻意收得很紧（宁可推不出来，也不推错）：
//   - 只认单表、无 JOIN / GROUP BY / HAVING / UNION / 子查询
//   - 列名只认 `*`、`表.*`、以及裸列名（不带别名、不带函数）
//   - 列名必须在这张表里真的存在
//
// 任何一条不满足就放弃，让用户用注解补 —— 错误的列补全会让人写出
// 运行期 undefined 的代码，比没有补全糟得多。

// rowShape 是"这个变量装的是哪张表的哪些列"。
type rowShape struct {
	Table   string
	Columns []string // nil 表示整张表（SELECT *）
}

// inferRowShapes 扫一遍脚本，对 `const x = db.query("select …")` 推断行形状。
//
// 只处理 query（返回数组）与 one（返回单行，形状相同）。
// 注解优先：调用方先放注解，再用这里的结果补空缺。
func inferRowShapes(d *db.DB, file, src string) map[string]rowShape {
	prog, err := gojs.Parse(file, src)
	if err != nil {
		return nil // 语法错误时没有 AST，交给语法检查去报
	}
	out := map[string]rowShape{}
	for _, st := range prog.Body {
		vd, ok := st.(*gojs.VarDecl)
		if !ok {
			continue
		}
		for i, name := range vd.Names {
			if i >= len(vd.Inits) {
				continue
			}
			sqlText, ok := querySQLText(vd.Inits[i])
			if !ok {
				continue
			}
			if shape, ok := shapeOfSQL(d, sqlText); ok {
				out[name] = shape
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// querySQLText 认出 `db.query("…")` / `db.one("…")`，返回 SQL 原文。
func querySQLText(e gojs.Expr) (string, bool) {
	call, ok := e.(*gojs.Call)
	if !ok || len(call.Args) == 0 {
		return "", false
	}
	m, ok := call.Callee.(*gojs.Member)
	if !ok || m.Prop != "query" && m.Prop != "one" {
		return "", false
	}
	id, ok := m.Obj.(*gojs.Ident)
	if !ok || id.Name != "db" {
		return "", false
	}
	lit, ok := call.Args[0].(*gojs.StringLit)
	if !ok {
		return "", false // 拼接出来的 SQL（"a" + b）静态看不出来
	}
	return lit.Val, true
}

// shapeOfSQL 从一条 SELECT 里推断行形状。
func shapeOfSQL(d *db.DB, sqlText string) (rowShape, bool) {
	if d == nil {
		return rowShape{}, false
	}
	stmts, err := sql.Parse(sqlText)
	if err != nil || len(stmts) != 1 {
		return rowShape{}, false
	}
	sel, ok := stmts[0].(*sql.Select)
	if !ok {
		return rowShape{}, false
	}
	// 这些都会改变"列从哪来"，静态推不准
	if len(sel.GroupBy) > 0 || sel.Having != nil || sel.SetOp != "" || len(sel.CTEs) > 0 || len(sel.Values) > 0 {
		return rowShape{}, false
	}
	if len(sel.From) != 1 {
		return rowShape{}, false
	}
	bt, ok := sel.From[0].(*sql.BaseTable)
	if !ok || bt.Schema != "" || bt.Table == "" {
		return rowShape{}, false // JOIN / 子查询 / 限定名都不推
	}

	// 找这张表的真实结构（大小写不敏感）
	var cols map[string]bool
	realName := ""
	for _, t := range d.Tables() {
		if strings.EqualFold(t.Name, bt.Table) {
			realName = t.Name
			cols = make(map[string]bool, len(t.Columns))
			for _, c := range t.Columns {
				cols[strings.ToLower(c.Name)] = true
			}
			break
		}
	}
	if realName == "" {
		return rowShape{}, false // 表不存在（可能是建表语句写在脚本里），不猜
	}

	// 分析选择列表
	var picked []string
	all := false
	for _, it := range sel.Items {
		if it.Star {
			// `*` 或 `表.*`；写了别的表名说明不是这张表，放弃
			if it.StarTable != "" && !strings.EqualFold(it.StarTable, bt.Table) &&
				!strings.EqualFold(it.StarTable, bt.Alias) {
				return rowShape{}, false
			}
			all = true
			continue
		}
		if it.Alias != "" {
			return rowShape{}, false // 有别名 → 列名是别名，静态给不出类型
		}
		cr, ok := it.Expr.(*sql.ColumnRef)
		if !ok || cr.Name == "" {
			return rowShape{}, false // 函数 / 常量 / 表达式
		}
		if cr.Table != "" && !strings.EqualFold(cr.Table, bt.Table) && !strings.EqualFold(cr.Table, bt.Alias) {
			return rowShape{}, false
		}
		if !cols[strings.ToLower(cr.Name)] {
			return rowShape{}, false // 列不存在（别名函数之类），不猜
		}
		picked = append(picked, cr.Name)
	}
	if all {
		return rowShape{Table: realName}, true // 整表
	}
	if len(picked) == 0 {
		return rowShape{}, false
	}
	return rowShape{Table: realName, Columns: picked}, true
}

// ---- as(...) 的类型标注 ----
//
// 脚本里的写法：
//
//	const Employee = type("employees");      // 或 type({ id: "number" })
//	const rows = as(Employee, db.query("…"));
//
// 编辑器要的就是"rows 是 Employee 那个形状"。所以先扫出所有 type(...) 的名字，
// 再看 as(...) 的第一个参数指到哪个。

// asShape 是 as() 认出来的一条"变量 → 形状"。
type asShape struct {
	Table   string
	Fields  []jsField // 自定义形状（Table 为空时有效）
	Line    int
}

// asShapes 扫一遍脚本，认出 as(...) 标注的类型。
func asShapes(d *db.DB, file, src string) map[string]asShape {
	prog, err := gojs.Parse(file, src)
	if err != nil {
		return nil
	}
	// 第一遍：type(...) 造出来的类型名
	named := map[string]asShape{}
	for _, st := range prog.Body {
		vd, ok := st.(*gojs.VarDecl)
		if !ok {
			continue
		}
		for i, name := range vd.Names {
			if i >= len(vd.Inits) {
				continue
			}
			if shape, ok := typeCallShape(d, vd.Inits[i]); ok {
				named[name] = shape
			}
		}
	}

	// 第二遍：as(类型, 值)
	out := map[string]asShape{}
	for _, st := range prog.Body {
		vd, ok := st.(*gojs.VarDecl)
		if !ok {
			continue
		}
		for i, name := range vd.Names {
			if i >= len(vd.Inits) {
				continue
			}
			call, ok := vd.Inits[i].(*gojs.Call)
			if !ok || len(call.Args) != 2 || calleeName(call.Callee) != "as" {
				continue
			}
			// 第一个参数：类型变量名，或者内联的 type(...)
			if id, ok := call.Args[0].(*gojs.Ident); ok {
				if shape, ok := named[id.Name]; ok {
					out[name] = shape
				}
				continue
			}
			if shape, ok := typeCallShape(d, call.Args[0]); ok {
				out[name] = shape
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// calleeName 取被调用者的名字：`type(...)` / `db.query(...)`。
func calleeName(e gojs.Expr) string {
	if id, ok := e.(*gojs.Ident); ok {
		return id.Name
	}
	return ""
}

// typeCallShape 认 `type("表名")` 与 `type({ ... })`。
func typeCallShape(d *db.DB, e gojs.Expr) (asShape, bool) {
	call, ok := e.(*gojs.Call)
	if !ok || calleeName(call.Callee) != "type" || len(call.Args) != 1 {
		return asShape{}, false
	}
	switch arg := call.Args[0].(type) {
	case *gojs.StringLit:
		// 表名要真实存在，否则不给列（和注解那条路一致）
		if d == nil {
			return asShape{}, false
		}
		for _, t := range d.Tables() {
			if strings.EqualFold(t.Name, arg.Val) {
				return asShape{Table: t.Name}, true
			}
		}
		return asShape{}, false
	case *gojs.ObjectLit:
		var fields []jsField
		for i, k := range arg.Keys {
			if i < len(arg.Computed) && arg.Computed[i] != nil {
				return asShape{}, false // 计算属性名静态看不出来
			}
			spec, ok := fieldSpecOf(arg.Vals[i])
			if !ok {
				return asShape{}, false // 认不出的写法就整条放弃，别给半套列
			}
			spec.Name = k
			fields = append(fields, spec)
		}
		if len(fields) == 0 {
			return asShape{}, false
		}
		return asShape{Fields: fields}, true
	}
	return asShape{}, false
}

// fieldSpecOf 把 `"number?"` / `["string"]` 这类字面量翻成字段描述。
//
// 和运行期那套（parseFieldSpec）保持同一份词表：编辑器和运行期对"类型"的
// 理解不一致，是最难排查的一种矛盾。
func fieldSpecOf(v gojs.Expr) (jsField, bool) {
	switch x := v.(type) {
	case *gojs.StringLit:
		f, err := fieldFromWord(x.Val, x.Val)
		if err != nil {
			return jsField{}, false
		}
		return f, true
	case *gojs.ArrayLit:
		if len(x.Elems) != 1 {
			return jsField{}, false
		}
		elem, ok := fieldSpecOf(x.Elems[0])
		if !ok || elem.Kind == "array" {
			return jsField{}, false
		}
		return jsField{Kind: "array", Elem: elem.Kind}, true
	}
	return jsField{}, false
}

package web

import (
	"fmt"
	"strings"

	"godb/gojs"
	"godb/sql"
)

// ---- lambda 条件（手册 §4.3.2）----
//
// 为什么不在运行时"跑一遍 lambda 再拼 SQL"：跑完只剩 true/false，列名就丢了。
// 所以这里只读语法树（gojs.Function 的 ExprBody），把表达式翻译成 SQL 片段。
//
// 三条约束贯穿全文：
//   1. 列名一律走 resolveColIn 核对（忽略大小写与下划线），值一律走 sqlLiteral，
//      和 db.query 的 `?` 绑定是同一条路径 —— 不开新的注入面。
//   2. 只认白名单：比较、逻辑、`!`、字符串三件套、数组 in。别的一律报错，
//      报错要写清"能写什么"，而不是只说"不支持"。
//   3. 两表时列必须带 lambda 参数前缀（t.id）；不带就报错 —— 因为裸列名在两张
//      表之间的归属是猜出来的，猜错比报错更难查。

// lambdaTable 是条件里可引用的一张表。
type lambdaTable struct {
	name  string   // 库里的真实表名
	alias string   // lambda 参数名，也是 SQL 别名
	cols  []string // 真实列名
	// types 与 cols 平行：库里的类型名（integer / numeric(10,2) / text…）。
	// 条件里的值类型检查靠它 —— 全在翻译期做，不用多查一次库。
	types []string
}

// typeOf 返回某列在库里的类型名（查不到就给空串，表示"不知道"）。
func (t lambdaTable) typeOf(col string) string {
	for i, c := range t.cols {
		if c == col && i < len(t.types) {
			return t.types[i]
		}
	}
	return ""
}

// lambdaCtx 是翻译一个条件时的上下文。
type lambdaCtx struct {
	q      *qb
	in     *gojs.Interp
	fn     *gojs.Function
	params []string
	tables []lambdaTable
}

// newLambdaCtx 检查入参形状并准备好上下文。
//
// tables 与 fn.Params 按位置一一对应：单表一个参数，两表两个参数。
func (q *qb) newLambdaCtx(args []gojs.Value, method string) (*lambdaCtx, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("%s 需要一个条件", method)
	}
	fn, ok := args[0].(*gojs.Function)
	if !ok {
		return nil, fmt.Errorf("%s 的条件写法不认识：给片段（\"id = ?\", 1）、对象（{id: 1}），或者箭头函数（(e) => e.id === 1）", method)
	}
	if fn.Native != nil {
		return nil, fmt.Errorf("%s 的条件要写成箭头函数：(e) => e.id === 1", method)
	}
	if len(fn.Body) > 0 {
		return nil, fmt.Errorf("%s 的条件要写成一个表达式：(e) => e.id === 1；回调体里不要写语句", method)
	}
	if fn.ExprBody == nil {
		return nil, fmt.Errorf("%s 的条件是空的：(e) => e.id === 1", method)
	}
	c := &lambdaCtx{q: q, in: q.interp, fn: fn, params: fn.Params}
	if c.in == nil {
		// 正常情况下宿主一定注入了 interp；走到这里说明调用链漏了参数，
		// 报得直白一点，别让它变成"闭包变量总是 null"。
		return nil, fmt.Errorf("%s 的内部接线缺了求值器（宿主版本不匹配？）", method)
	}
	return c, nil
}

// cond 把表达式翻译成布尔条件。
func (c *lambdaCtx) cond(e gojs.Expr) (string, error) {
	switch x := e.(type) {
	case *gojs.Binary:
		switch x.Op {
		case "&&", "||":
			l, err := c.cond(x.L)
			if err != nil {
				return "", err
			}
			r, err := c.cond(x.R)
			if err != nil {
				return "", err
			}
			op := " and "
			if x.Op == "||" {
				op = " or "
			}
			return "(" + l + op + r + ")", nil
		case "===", "!==", ">", ">=", "<", "<=":
			return c.compare(x)
		default:
			return "", c.errAt(x, "条件里不支持运算符 %q；能写的是 === !== > >= < <= && || !", x.Op)
		}

	case *gojs.Unary:
		if x.Op != "!" {
			return "", c.errAt(x, "条件里不支持一元运算 %q；取反请写 !", x.Op)
		}
		inner, err := c.cond(x.X)
		if err != nil {
			return "", err
		}
		return "not " + inner, nil

	case *gojs.Call:
		return c.callCond(x)

	case *gojs.Member:
		// 布尔列直接当条件：`(e) => e.active`
		col, err := c.column(x)
		if err != nil {
			return "", err
		}
		return "(" + col + ")", nil

	case *gojs.Ident:
		for _, p := range c.params {
			if x.Name == p {
				return "", c.errAt(e, "要写具体的一列，比如 %s.id；整行不能直接当条件", p)
			}
		}
		lit, err := c.literal(e)
		if err != nil {
			return "", err
		}
		return "(" + lit + ")", nil

	case *gojs.NumberLit, *gojs.StringLit, *gojs.BoolLit, *gojs.NullLit:
		// 不是列，就求值当成常量：`(e) => flag`、`(e) => flag && e.id > 1`
		lit, err := c.literal(e)
		if err != nil {
			return "", err
		}
		return "(" + lit + ")", nil

	case *gojs.Cond:
		return "", c.errAt(x, "条件里不要写三元（a ? b : c）；按条件分两段写，在 JS 里用 if 选链条")

	case *gojs.Index:
		return "", c.errAt(x, "条件里不支持下标取值；数组判断请写 [1, 2].includes(e.id)")

	case *gojs.ObjectLit, *gojs.ArrayLit, *gojs.FuncLit, *gojs.Spread, *gojs.Update, *gojs.Assign, *gojs.Seq:
		return "", c.errAt(x, "条件里只支持比较和逻辑运算；这段表达式请先在 lambda 外面算好")
	}
	return "", c.errAt(e, "条件里只支持比较和逻辑运算；这段表达式请先在 lambda 外面算好")
}

// compare 处理比较：`=== !==` 走等值/判空，`> >= < <=` 走大小。
func (c *lambdaCtx) compare(x *gojs.Binary) (string, error) {
	// 判空：`e.note === null` → note is null（SQL 里 = NULL 对任何行都不成立）
	if _, isNull := x.R.(*gojs.NullLit); isNull && (x.Op == "===" || x.Op == "!==") {
		col, err := c.columnOrFail(x.L)
		if err != nil {
			return "", err
		}
		return col + isNullSQL(x.Op), nil
	}
	if _, isNull := x.L.(*gojs.NullLit); isNull && (x.Op == "===" || x.Op == "!==") {
		col, err := c.columnOrFail(x.R)
		if err != nil {
			return "", err
		}
		return col + isNullSQL(x.Op), nil
	}
	// `> null` 之类：SQL 里恒为 unknown（一行都不命中），而 JS 里 `1 > null` 是 true。
	// 两种语义对不上，与其静默返回空结果，不如说清楚"判空只能 === / !=="。
	if _, isNull := x.L.(*gojs.NullLit); isNull {
		return "", c.errAt(x, "条件和 null 比大小没有意义（SQL 里一行都不会命中）；判空请写 === null / !== null")
	}
	if _, isNull := x.R.(*gojs.NullLit); isNull {
		return "", c.errAt(x, "条件和 null 比大小没有意义（SQL 里一行都不会命中）；判空请写 === null / !== null")
	}

	l, lv, lIsCol, err := c.side(x.L, x)
	if err != nil {
		return "", err
	}
	r, rv, rIsCol, err := c.side(x.R, x)
	if err != nil {
		return "", err
	}
	if err := c.checkCompare(x.L, lIsCol, lv, x.R, rIsCol, rv); err != nil {
		return "", err
	}
	op := map[string]string{"===": "=", "!==": "<>"}[x.Op]
	if op == "" {
		op = x.Op
	}
	return "(" + l + " " + op + " " + r + ")", nil
}

// checkCompare 在拼 SQL 之前挡掉"值类型和列类型根本对不上"的写法。
//
// 引擎对这些写法只会回一句 `operator does not exist: boolean = integer`，
// 用户得自己去想是哪个列、该写什么。翻译期知道列类型，就能直接说清楚。
//
// 尺度刻意收窄：只挡**引擎一定报错**的组合（布尔列比数字、文本列比数字…）。
// 数字列比字符串不挡 —— `e.deptId === Request.Query.id` 这种写法很常见，
// 引擎本来就会把文本按列类型转过去。
func (c *lambdaCtx) checkCompare(lExpr gojs.Expr, lIsCol bool, lv gojs.Value, rExpr gojs.Expr, rIsCol bool, rv gojs.Value) error {
	if lIsCol == rIsCol {
		return nil // 两列比两列、两个值比值：这里没有列类型可用
	}
	var colExpr gojs.Expr
	var val gojs.Value
	if lIsCol {
		colExpr, val = lExpr, rv
	} else {
		colExpr, val = rExpr, lv
	}
	idx, prop, ok := c.columnParts(colExpr)
	if !ok || idx >= len(c.tables) {
		return nil
	}
	t := c.tables[idx]
	real, err := resolveColIn(t.name, t.cols, prop)
	if err != nil {
		return nil // 列名本身有问题，交给后面的 column() 报得更准
	}
	switch pgKind(t.typeOf(real)) {
	case "bool":
		if val.Kind() == gojs.KindNumber {
			return c.errAt(colExpr, "%s 是 boolean 列，条件值却写成了数字 %s；布尔请写 true / false", real, gojs.FormatNumber(val.Float()))
		}
	case "num":
		if val.Kind() == gojs.KindBool {
			return c.errAt(colExpr, "%s 是数字列，条件值却写成了 true/false；要写 0 / 1 或者具体的数字", real)
		}
	case "time":
		if val.Kind() == gojs.KindNumber || val.Kind() == gojs.KindBool {
			return c.errAt(colExpr, "%s 是日期时间列，脚本里拿到的是字符串；条件值请写成 \"2026-01-01\" 这种形式", real)
		}
	case "text":
		if val.Kind() == gojs.KindNumber || val.Kind() == gojs.KindBool {
			return c.errAt(colExpr, "%s 是字符串列，条件值要加引号：比如 %s === \"%s\"", real, prop, val.String())
		}
	}
	return nil
}

// pgKind 把库里的类型名归成粗类，只用于条件里的类型检查。
// 认不出来（json / vector / 自定义类型）就返回空串 —— 不知道就别管。
func pgKind(pgType string) string {
	t := strings.ToLower(strings.TrimSpace(pgType))
	if i := strings.IndexByte(t, '('); i > 0 {
		t = strings.TrimSpace(t[:i])
	}
	switch t {
	case "boolean", "bool":
		return "bool"
	case "smallint", "int2", "int", "int4", "integer", "bigint", "int8",
		"serial", "bigserial", "smallserial", "real", "float4",
		"double precision", "float8", "float", "numeric", "decimal":
		return "num"
	case "date", "timestamp", "timestamptz", "time", "timetz", "interval":
		return "time"
	case "text", "varchar", "char", "character", "character varying", "uuid",
		"bytea", "inet", "cidr", "macaddr", "name", "bpchar":
		return "text"
	}
	return ""
}

func isNullSQL(op string) string {
	if op == "===" {
		return " is null"
	}
	return " is not null"
}

// side 翻译比较的一边：是列就按列走，不是列就求值成字面量。
//
// 返回值里的 val 只在不是列时有意义（类型检查要用）；isCol 表示这一边是列。
// 求值只做一次：`min * 2`、`kw.trim()` 这类表达式可能有副作用（取时间、随机数），
// 为了检查再算一遍是不行的。
func (c *lambdaCtx) side(e gojs.Expr, at gojs.Expr) (text string, val gojs.Value, isCol bool, err error) {
	if c.isColumnExpr(e) {
		col, err := c.columnOrFail(e)
		return col, gojs.Null, true, err
	}
	// 引用了参数、又不是"参数.列名"：说明在条件里做运算或调方法了。
	// 这种情况必须报得准 —— 否则会走到"求值失败：e 未定义"，看着像解释器的锅。
	if c.refsParam(e) {
		if call, ok := e.(*gojs.Call); ok {
			return "", gojs.Null, false, c.unsupportedCall(call)
		}
		return "", gojs.Null, false, c.errAt(e, "这里要写一列（比如 e.age）或一个值；条件里不做运算，先在 lambda 外面用 const 算好")
	}
	v, verr := c.evalLiteral(e)
	if verr != nil {
		return "", gojs.Null, false, verr
	}
	lit, lerr := sqlLiteral(v)
	if lerr != nil {
		return "", gojs.Null, false, c.errAt(e, "%v", lerr)
	}
	return lit, v, false, nil
}

// refsParam 判断表达式里有没有引用 lambda 参数（含 e.a.b 这种链）。
func (c *lambdaCtx) refsParam(e gojs.Expr) bool {
	switch x := e.(type) {
	case *gojs.Ident:
		for _, p := range c.params {
			if p == x.Name {
				return true
			}
		}
	case *gojs.Member:
		return c.refsParam(x.Obj)
	case *gojs.Index:
		return c.refsParam(x.Obj) || c.refsParam(x.Key)
	case *gojs.Call:
		if c.refsParam(x.Callee) {
			return true
		}
		for _, a := range x.Args {
			if c.refsParam(a) {
				return true
			}
		}
	case *gojs.Binary:
		return c.refsParam(x.L) || c.refsParam(x.R)
	case *gojs.Unary:
		return c.refsParam(x.X)
	case *gojs.Cond:
		return c.refsParam(x.Test) || c.refsParam(x.Cons) || c.refsParam(x.Alt)
	case *gojs.ArrayLit:
		for _, el := range x.Elems {
			if c.refsParam(el) {
				return true
			}
		}
	case *gojs.ObjectLit:
		for _, v := range x.Vals {
			if c.refsParam(v) {
				return true
			}
		}
	}
	return false
}

// unsupportedCall 针对"拿列去调方法"给出统一报错。
func (c *lambdaCtx) unsupportedCall(x *gojs.Call) error {
	if m, ok := x.Callee.(*gojs.Member); ok {
		switch m.Prop {
		case "includes", "startsWith", "endsWith":
			return c.errAt(x, "%s 只能单独当条件（e.name.%s(\"x\")），不能参与比较", m.Prop, m.Prop)
		}
		return c.errAt(x, "条件里不支持调用 %q；先在 lambda 外面用 const 算好再引用", m.Prop)
	}
	return c.errAt(x, "条件里不支持函数调用；能写的是 e.name.includes(...) / startsWith / endsWith")
}

// callCond 处理白名单里的方法调用。
func (c *lambdaCtx) callCond(x *gojs.Call) (string, error) {
	m, ok := x.Callee.(*gojs.Member)
	if !ok {
		return "", c.errAt(x, "条件里不支持函数调用；能写的是 e.name.includes(...) / startsWith / endsWith")
	}
	switch m.Prop {
	case "includes", "startsWith", "endsWith":
	case "toLowerCase", "toUpperCase", "trim", "substring", "slice", "replace", "split", "length":
		return "", c.errAt(x, "条件里不支持调用 %q；先在 lambda 外面用 const 算好再引用", m.Prop)
	default:
		return "", c.errAt(x, "条件里不支持调用 %q，只支持 includes / startsWith / endsWith 和比较运算", m.Prop)
	}
	if len(x.Args) != 1 {
		return "", c.errAt(x, "%s 需要且只能有一个参数", m.Prop)
	}

	// 数组做主语：`[1, 2].includes(e.id)` → id in (1, 2)
	if arr, ok := m.Obj.(*gojs.ArrayLit); ok {
		if m.Prop != "includes" {
			return "", c.errAt(x, "数组只支持 includes（判断这一列在不在列表里）")
		}
		col, err := c.columnOrFail(x.Args[0])
		if err != nil {
			return "", err
		}
		items, err := c.listLiterals(arr)
		if err != nil {
			return "", err
		}
		if len(items) == 0 {
			// `in ()` 不是合法 SQL；空列表的语义就是"恒假"
			return "1 = 0", nil
		}
		return "(" + col + " in (" + strings.Join(items, ", ") + "))", nil
	}

	// 列做主语：`e.name.includes("张")` → name like '%张%'
	col, err := c.columnOrFail(m.Obj)
	if err != nil {
		return "", err
	}
	v, err := c.value(x.Args[0])
	if err != nil {
		return "", err
	}
	s, ok := v.(gojs.String)
	if !ok {
		return "", c.errAt(x, "%s 的参数要是字符串", m.Prop)
	}
	// 先把用户字符串里的 LIKE 通配符转义，再拼模式。
	// 不转义的话 `includes("50%")` 会变成 '%50%%'——把"含 50%"变成了"以 50 开头"，
	// 结果是**静默多命中**，比报错难查得多。
	pat := likeEscape(string(s))
	switch m.Prop {
	case "includes":
		pat = "%" + pat + "%"
	case "startsWith":
		pat = pat + "%"
	case "endsWith":
		pat = "%" + pat
	}
	return "(" + col + " like " + quoteSQL(pat) + ")", nil
}

// likeEscape 把字符串里对 LIKE 有特殊含义的三个字符转义（引擎认 \ 作转义符）。
//
// 反斜杠必须第一个换，否则会把后面刚加上的转义符再转一次。
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// listLiterals 把数组字面量翻成一串 SQL 字面量（元素允许是闭包变量）。
func (c *lambdaCtx) listLiterals(arr *gojs.ArrayLit) ([]string, error) {
	out := make([]string, 0, len(arr.Elems))
	for _, it := range arr.Elems {
		lit, err := c.literal(it)
		if err != nil {
			return nil, err
		}
		out = append(out, lit)
	}
	return out, nil
}

// literal 把"不是列"的表达式求值，再变成 SQL 字面量。
//
// 这里就是「闭包变量支持任意表达式」的落点：`min * 2`、`kw.trim()` 都在这条路上，
// 因为对它们来说 lambda 参数没参与，整段可以在定义时的作用域里算出来。
func (c *lambdaCtx) literal(e gojs.Expr) (string, error) {
	v, err := c.evalLiteral(e)
	if err != nil {
		return "", err
	}
	lit, err := sqlLiteral(v)
	if err != nil {
		return "", c.errAt(e, "%v", err)
	}
	return lit, nil
}

// evalLiteral 求值"不是列"的表达式；报错要能分出"名字写错了"和"表达式算不出来"。
//
// 单独抽出来是因为比较的两边既要 SQL 文本、又要原值（类型检查用），
// 而求值只能做一次 —— 表达式里可能有 `Date.now()` 这类不能重算的东西。
func (c *lambdaCtx) evalLiteral(e gojs.Expr) (gojs.Value, error) {
	v, err := c.in.EvalIn(c.fn.Env, e)
	if err != nil {
		if id, ok := e.(*gojs.Ident); ok {
			return gojs.Null, c.errAt(e, "%q 既不是外部变量，也不是「参数.列名」（比如 e.id）—— 列名要带参数前缀", id.Name)
		}
		return gojs.Null, c.errAt(e, "条件里的外部表达式求值失败：%v", err)
	}
	return v, nil
}

// value 求值成一个 gojs 值（给 like 的参数用，要拿原字符串拼通配符）。
func (c *lambdaCtx) value(e gojs.Expr) (gojs.Value, error) {
	v, err := c.in.EvalIn(c.fn.Env, e)
	if err != nil {
		return gojs.Null, c.errAt(e, "条件里的外部表达式求值失败：%v", err)
	}
	return v, nil
}

// columnOrFail 翻译一个必须是列的表达式。
func (c *lambdaCtx) columnOrFail(e gojs.Expr) (string, error) {
	if c.isColumnExpr(e) {
		return c.column(e)
	}
	return "", c.errAt(e, "这里要写一列（比如 e.age），不能是常量或计算")
}

// isColumnExpr 判断这段表达式是不是"引用某一列"。
//
// 只有两种形状算：`参数名.列名`，和（两表时）`参数名.列名`。
// 裸参数名 `e` 不算 —— 它代表整行，SQL 里没有这个东西。
func (c *lambdaCtx) isColumnExpr(e gojs.Expr) bool {
	_, _, ok := c.columnParts(e)
	return ok
}

// columnParts 拆出 (表下标, 列名)。
func (c *lambdaCtx) columnParts(e gojs.Expr) (int, string, bool) {
	m, ok := e.(*gojs.Member)
	if !ok {
		return 0, "", false
	}
	id, ok := m.Obj.(*gojs.Ident)
	if !ok {
		return 0, "", false
	}
	for i, p := range c.params {
		if p == id.Name {
			return i, m.Prop, true
		}
	}
	return 0, "", false
}

// column 把 `e.age` 变成 SQL 里的列引用（两表时带别名）。
func (c *lambdaCtx) column(e gojs.Expr) (string, error) {
	idx, prop, ok := c.columnParts(e)
	if !ok {
		if id, isIdent := e.(*gojs.Ident); isIdent {
			for _, p := range c.params {
				if p == id.Name {
					return "", c.errAt(e, "要写具体的一列，比如 %s.id；整行不能直接当条件", p)
				}
			}
		}
		return "", c.errAt(e, "条件里的列要写成 参数名.列名（比如 e.age）")
	}
	if idx >= len(c.tables) {
		return "", c.errAt(e, "这个参数名对不上任何一张表（from 里给了 %d 张表，条件里收到 %d 个参数）", len(c.tables), len(c.params))
	}
	t := c.tables[idx]
	real, err := resolveColIn(t.name, t.cols, prop)
	if err != nil {
		return "", c.errAt(e, "%s", err.Error())
	}
	if len(c.tables) > 1 {
		return t.alias + "." + real, nil
	}
	return real, nil
}

func (c *lambdaCtx) errAt(e gojs.Expr, format string, args ...interface{}) error {
	msg := fmt.Sprintf(format, args...)
	if e != nil {
		if p := e.Pos(); p.Line > 0 {
			return fmt.Errorf("第 %d 行：%s", p.Line, msg)
		}
	}
	return fmt.Errorf("%s", msg)
}

// quoteSQL 把字符串变成 SQL 字面量（单引号加倍）。
func quoteSQL(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// ---- 投影与排序 ----

// translateProjection 处理 `select((e) => ({ id: e.id, dept: e.deptId }))`。
//
// 对象字面量的键就是输出列名，值必须是一列。这样"要哪些列"和"叫什么名字"
// 在一处写，拼错了立刻报 —— 而字符串版 `select("id", "nmae")` 只能到执行时才发现。
func (c *lambdaCtx) translateProjection() ([]string, error) {
	obj, ok := c.fn.ExprBody.(*gojs.ObjectLit)
	if !ok {
		return nil, c.errAt(c.fn.ExprBody, "select 要写成对象：select((e) => ({ id: e.id, name: e.name }))")
	}
	if len(obj.Keys) == 0 {
		return nil, c.errAt(obj, "select 的对象不能是空的")
	}
	out := make([]string, 0, len(obj.Keys))
	for i, k := range obj.Keys {
		col, err := c.columnOrFail(obj.Vals[i])
		if err != nil {
			return nil, err
		}
		name := k
		if name == "..." {
			return nil, c.errAt(obj.Vals[i], "select 里不要用展开（...）；要全部列就别调 select")
		}
		if strings.TrimSpace(name) == "" {
			return nil, c.errAt(obj.Vals[i], "select 的输出列名不能是空的")
		}
		// 键是源码里写的，但会直接拼进 SQL：`{ "my col": e.id }` 不引号就是语法错，
		// 键里带引号更会破坏语句。这一层统一按标识符规则判，不合法就加双引号。
		out = append(out, col+" as "+aliasSQL(name))
	}
	return out, nil
}

// aliasSQL 把一个输出列名写成 SQL 里安全的形式：合法且不是保留字就原样，
// 否则加双引号（引号本身加倍）。输出列名是用户自己起的，不能当代码。
func aliasSQL(name string) string {
	if plainIdent(name) && !sql.IsReserved(name) {
		return name
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// plainIdent 判断是不是一个"不用引号也能当标识符"的名字。
//
// 规则和 checkIdent 一致（字母/数字/下划线，不以数字开头）：`$` 虽然 JS 里合法，
// 但这个库的 SQL 标识符不认它，放行只会换来一条语法错。
func plainIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_':
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// translateOrderBy 处理 `orderBy((e) => e.salary, "desc")`。
func (c *lambdaCtx) translateOrderBy(dir string) (string, error) {
	col, err := c.columnOrFail(c.fn.ExprBody)
	if err != nil {
		return "", err
	}
	return col + " " + dir, nil
}

// lambdaCtxFor 为当前构造器造上下文：单表一个参数，两表两个参数。
func (q *qb) lambdaCtxFor(args []gojs.Value, method string) (*lambdaCtx, error) {
	if q.second != "" {
		return q.twoTableCtx(args, method)
	}
	c, err := q.newLambdaCtx(args, method)
	if err != nil {
		return nil, err
	}
	info, err := q.tableColInfo()
	if err != nil {
		return nil, err
	}
	c.tables = []lambdaTable{{
		name:  q.table,
		alias: q.table,
		cols:  colNames(info),
		types: colTypes(info),
	}}
	if len(c.params) != 1 {
		return nil, fmt.Errorf("%s 的条件只接收一个参数（这一行）：(e) => e.id === 1；现在写了 %d 个", method, len(c.params))
	}
	return c, nil
}

package web

import (
	"fmt"
	"strconv"
	"strings"

	"godb/exec"
	"godb/gojs"
)

// ---- 链式查询（db.from）----
//
// 为什么要这一层：手册 §5.1 的「列表 + 分页」得先拼 where 字符串、再把参数
// 展开进 db.query，同一段条件在 count 那条 SQL 里还要再抄一遍。条件一多就要
// 拼字符串拼到出错，而 db.update/delete 又只认等值条件。
//
// 这一层只做两件事：把条件攒起来、把 SQL 拼出来。**它不是 ORM** —— 不做 join、
// 不做关联、不做延迟加载。值一律先经 sqlLiteral 变成字面量（字符串单引号加倍），
// 和 db.query 的 `?` 绑定是同一条路径，所以没有新的注入面。
//
// 不可变：每个方法都先 clone 再返回新的构造器。这样 `q.count()` 之后还能用
// 同一个 q 去 `q.all()`，不会出现「查过一次条件就被改了」这种暗坑。

// maxJoinTables 是一次 from 允许的最大表数（对应 maxJoinTables-1 次 leftJoin）。
// 教学库里三到四表足够；再多既难读也容易写出爆炸的笛卡尔积，不如直接写 SQL。
const maxJoinTables = 8

// qbFrag 是一个**已经绑定好参数**的条件片段（值已经变成字面量）。
type qbFrag struct {
	sql string
	or  bool // 与前面的片段用 OR 连接（orWhere）
}

// qb 是一个链式构造器。
type qb struct {
	run    func(string) (*exec.Result, error)
	interp *gojs.Interp // 翻译 lambda 条件时要用它求闭包变量（见 jsapp_lambda.go）
	table  string   // 主表（tables[0]），单表路径与 update/delete/exists 直接用它
	tables []string // 全部表：db.from("a") / ("a","b") / ("a","b","c")…

	// 多表时 lambda 参数的别名（t、c、x…）与每次 leftJoin 的 on 条件。
	// 第一次 leftJoin 时按 lambda 参数登记 aliases 并查好每张表的列/类型；
	// 第 k 次 leftJoin 的条件存进 joinConds[k]，挂到第 k+1 张表的 on 上。
	// 没别名就没法把 `e.xxx` 翻成 SQL 列，所以多表必须先 leftJoin 再 where。
	aliases   []string
	joinConds []string
	joinCols  [][]string // 每张表的列（leftJoin 时查一次，后面翻译与拼列都用它）
	joinTypes [][]string // 每张表的列类型（和 joinCols 平行，条件类型检查用）
	selects   []string
	frags     []qbFrag
	// 分组聚合（§4.3.1）：groups 是 group by 的列，having 与 where 同形，
	// aggs 是「聚合表达式 as 输出名」，如 sum(amount) as total。
	groups  []string
	having  []qbFrag
	aggs    []string
	orders  []string
	limitN  int // -1 表示没设
	offsetN int

	// 表结构缓存：select / orderBy / 对象条件都要核对列名，lambda 还要用类型
	// 判断"值写得对不对"。一个构造器只查一次（`select * from t limit 0`），
	// 克隆时共享结果 —— 否则 `.where({a:1}).where({b:2})` 会发两次元数据查询。
	colInfo []exec.Column
	cols    []string
	colsErr error
	colsGot bool
}

// newQuery 造一个指向若干张表的构造器。
// 一张表 = 单表查询；N 张表（N≥2）= 需要 N-1 次 leftJoin 把它们串起来。
func newQuery(run func(string) (*exec.Result, error), tables []string, in *gojs.Interp) *qb {
	q := &qb{run: run, interp: in, limitN: -1, tables: append([]string(nil), tables...)}
	if len(tables) > 0 {
		q.table = tables[0]
	}
	return q
}

// multi 是否多表模式（需要别名 + leftJoin 才能翻译列）。
func (q *qb) multi() bool { return len(q.tables) > 1 }

// clone 复制一份，供链上下一步修改。
func (q *qb) clone() *qb {
	c := *q
	c.tables = append([]string(nil), q.tables...)
	c.aliases = append([]string(nil), q.aliases...)
	c.joinConds = append([]string(nil), q.joinConds...)
	c.joinCols = append([][]string(nil), q.joinCols...)
	c.joinTypes = append([][]string(nil), q.joinTypes...)
	c.selects = append([]string(nil), q.selects...)
	c.frags = append([]qbFrag(nil), q.frags...)
	c.groups = append([]string(nil), q.groups...)
	c.having = append([]qbFrag(nil), q.having...)
	c.aggs = append([]string(nil), q.aggs...)
	c.orders = append([]string(nil), q.orders...)
	return &c
}

// tableColInfo 取一次表结构（列名 + 类型）并缓存。
func (q *qb) tableColInfo() ([]exec.Column, error) {
	if q.colsGot {
		return q.colInfo, q.colsErr
	}
	q.colsGot = true
	q.colInfo, q.colsErr = tableColumnInfo(q.run, q.table)
	if q.colsErr == nil {
		q.cols = colNames(q.colInfo)
	}
	return q.colInfo, q.colsErr
}

// tableCols 取一次表结构并缓存（只要列名的那条路径）。
func (q *qb) tableCols() ([]string, error) {
	if _, err := q.tableColInfo(); err != nil {
		return nil, err
	}
	return q.cols, nil
}

// tableColsAndTypes 一次给出列名与类型（两表 join 用：两张表各要一份）。
func (q *qb) tableColsAndTypes() ([]string, []string, error) {
	info, err := q.tableColInfo()
	if err != nil {
		return nil, nil, err
	}
	return q.cols, colTypes(info), nil
}

// resolveCol 把一个列名（忽略大小写和下划线）换成库里真实的名字。
//
// 必须换而不是原样拼：列名是**直接进 SQL 文本**的（不像值能当参数绑），
// 而 `orderBy(Request.Query.sort)` 这种写法在接口里很常见 —— 不核对就等于
// 把 SQL 拼接的口子开在了一个看起来无害的方法上。
func (q *qb) resolveCol(name string) (string, error) {
	cols, err := q.tableCols()
	if err != nil {
		return "", err
	}
	return resolveColIn(q.table, cols, name)
}

func resolveColIn(table string, cols []string, name string) (string, error) {
	for _, c := range cols {
		if normalizeCol(c) == normalizeCol(name) {
			return c, nil
		}
	}
	// 拼错是这类写法最常见的错（lambda 里尤其）：给个"是不是想写"比列一堆列名有用
	hint := ""
	if guess := suggestCol(cols, name); guess != "" {
		hint = "；是不是想写 " + guess + "？"
	}
	return "", fmt.Errorf("表 %s 没有列 %q（可用的列：%s）%s", table, name, strings.Join(cols, ", "), hint)
}

// suggestCol 找最接近的列名：先看前缀/包含，再看编辑距离 ≤ 2。
// 找不到就返回空串 —— 猜不出来时不要硬给一个"最像的"，那比不提示更误导。
func suggestCol(cols []string, name string) string {
	want := normalizeCol(name)
	best := ""
	bestDist := 3
	for _, c := range cols {
		got := normalizeCol(c)
		if got == want {
			return c
		}
		if strings.HasPrefix(got, want) || strings.HasPrefix(want, got) {
			if d := abs(len(got) - len(want)); d < bestDist {
				best, bestDist = c, d
			}
			continue
		}
		if d := editDistance(got, want); d < bestDist {
			best, bestDist = c, d
		}
	}
	return best
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// editDistance 是标准的 Levenshtein 距离（两行滚动）。
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := 0; j <= len(rb); j++ {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// object 把构造器包成脚本能用的对象。方法都返回**新的**对象（不可变）。
func (q *qb) object() *gojs.Object {
	obj := gojs.NewObject()

	// step 注册一个"改完返回新构造器"的方法。
	step := func(name string, fn func(n *qb, args []gojs.Value) error) {
		obj.Set(name, gojs.NewNative(name, func(args []gojs.Value) (gojs.Value, error) {
			n := q.clone()
			if err := fn(n, args); err != nil {
				return gojs.Null, err
			}
			return n.object(), nil
		}))
	}
	// terminal 注册一个"执行并返回结果"的方法。
	terminal := func(name string, fn func(args []gojs.Value) (gojs.Value, error)) {
		obj.Set(name, gojs.NewNative(name, fn))
	}

	// ---- 拼装 ----

	step("select", func(n *qb, args []gojs.Value) error {
		// 投影：select((e) => ({ id: e.id, dept: e.deptId }))
		if _, ok := args[0].(*gojs.Function); ok {
			c, err := n.lambdaCtxFor(args, "select")
			if err != nil {
				return err
			}
			cols, err := c.translateProjection()
			if err != nil {
				return err
			}
			n.selects = append(n.selects, cols...)
			return nil
		}
		names := expandStringArgs(args)
		if len(names) == 0 {
			return fmt.Errorf("select 需要列名，比如 select(\"id\", \"name\")；要全部列就别调 select")
		}
		for _, whole := range names {
			for _, part := range strings.Split(whole, ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				if part == "*" {
					n.selects = nil
					return nil
				}
				// `count(*) as n` 这种表达式不在这里拼：这个方法的契约是
				// 「列名由我核对」，一旦放行表达式，核对就失效了。
				if strings.ContainsAny(part, "() ") {
					return fmt.Errorf("select 只接受列名（%q 是表达式）—— 要算东西请用 db.query 或 count()", part)
				}
				real, err := n.resolveCol(part)
				if err != nil {
					return err
				}
				n.selects = append(n.selects, real)
			}
		}
		return nil
	})

	step("where", func(n *qb, args []gojs.Value) error {
		sqlText, err := n.fragSQL("where", args)
		if err != nil {
			return err
		}
		n.frags = append(n.frags, qbFrag{sql: sqlText})
		return nil
	})

	step("orWhere", func(n *qb, args []gojs.Value) error {
		sqlText, err := n.fragSQL("orWhere", args)
		if err != nil {
			return err
		}
		if len(n.frags) == 0 {
			// 第一个条件没有「或」可言，按普通条件处理 —— 报错只会让人多写一行
			n.frags = append(n.frags, qbFrag{sql: sqlText})
			return nil
		}
		n.frags = append(n.frags, qbFrag{sql: sqlText, or: true})
		return nil
	})

	// 为什么没有 whereIf：动态筛选用「JS 里选链条」表达就够，而构造器是不可变的，
	// 天然支持这种写法：
	//
	//	let q = db.from("emp");
	//	if (dept > 0) { q = q.where((e) => e.deptId === dept); }
	//
	// 曾经有过 whereIf(cond, ...)，但它等价于上面的 if，却多出一个 API；而
	// 「恒真条件」（where((e) => dept === 0 || e.deptId === dept)）虽然也能写，
	// 代价是流水线里多一层 OR —— 实测会把索引扫退化成全表扫（手册 §4.3.2）。

	step("orderBy", func(n *qb, args []gojs.Value) error {
		if len(args) == 0 {
			return fmt.Errorf("orderBy 需要列名，比如 orderBy(\"id\", \"desc\") 或 orderBy((e) => e.id, \"desc\")")
		}
		dir := "asc"
		if len(args) > 1 && args[1].Kind() == gojs.KindString {
			d := strings.ToLower(strings.TrimSpace(args[1].String()))
			switch d {
			case "", "asc":
			case "desc":
				dir = "desc"
			default:
				return fmt.Errorf("orderBy 的方向只有 \"asc\" 和 \"desc\"，收到 %q", args[1].String())
			}
		}
		// 排序也可以写 lambda：orderBy((e) => e.salary, "desc")
		if _, ok := args[0].(*gojs.Function); ok {
			c, err := n.lambdaCtxFor(args, "orderBy")
			if err != nil {
				return err
			}
			one, err := c.translateOrderBy(dir)
			if err != nil {
				return err
			}
			n.orders = append(n.orders, one)
			return nil
		}
		col, err := n.resolveCol(argText(args, 0))
		if err != nil {
			return err
		}
		n.orders = append(n.orders, col+" "+dir)
		return nil
	})

	// ---- 分组聚合（§4.3.1）----
	//
	// 为什么做成独立方法而不是在 select 里写表达式：select 的契约是「列名由我核对」，
	// 一旦放行 count(*) 这类表达式，列名核对就失效了，SQL 拼接的口子也跟着开。
	// 聚合另开一条受控通道：函数名固定五个，列名走 resolveCol，输出名走 aliasSQL。

	step("groupBy", func(n *qb, args []gojs.Value) error {
		if len(args) == 0 {
			return fmt.Errorf("groupBy 需要列名：groupBy(\"dept_id\") 或 groupBy((e) => e.deptId)")
		}
		// lambda 形式复用 orderBy 的列翻译（同一套列核对与错误口径）
		if _, ok := args[0].(*gojs.Function); ok {
			c, err := n.lambdaCtxFor(args, "groupBy")
			if err != nil {
				return err
			}
			col, err := c.columnOrFail(c.fn.ExprBody)
			if err != nil {
				return err
			}
			n.groups = append(n.groups, col)
			return nil
		}
		// 字符串形式：多个参数、逗号分隔都收，和 select 的列名口径一致
		names := expandStringArgs(args)
		if len(names) == 0 {
			return fmt.Errorf("groupBy 需要列名：groupBy(\"dept_id\") 或 groupBy((e) => e.deptId)")
		}
		for _, whole := range names {
			for _, part := range strings.Split(whole, ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				real, err := n.resolveCol(part)
				if err != nil {
					return err
				}
				n.groups = append(n.groups, real)
			}
		}
		if len(n.groups) == 0 {
			return fmt.Errorf("groupBy 没有拿到列名")
		}
		return nil
	})

	step("having", func(n *qb, args []gojs.Value) error {
		if len(n.groups) == 0 {
			return fmt.Errorf("having 要先写 groupBy：having 是分组之后的过滤，where 才是分组之前的")
		}
		sqlText, err := n.fragSQL("having", args)
		if err != nil {
			return err
		}
		n.having = append(n.having, qbFrag{sql: sqlText})
		return nil
	})

	// 四个「列名 + 输出名」的聚合方法。写成显式的 step 调用而不是循环注册：
	// hintdata_test 靠源码里的字面量双向比对补全表，动态注册会绕过检测。
	aggStep := func(fnName string) func(n *qb, args []gojs.Value) error {
		return func(n *qb, args []gojs.Value) error {
			if len(args) < 2 {
				return fmt.Errorf("%s 需要列名和输出名：%s(\"amount\", \"total\")", fnName, fnName)
			}
			as := argText(args, 1)
			if strings.TrimSpace(as) == "" {
				return fmt.Errorf("%s 的输出名不能是空字符串", fnName)
			}
			col, err := n.resolveCol(argText(args, 0))
			if err != nil {
				return err
			}
			// 输出名直接进 SQL，按标识符规则处理（不合法就加引号，不拒绝中文名）
			n.aggs = append(n.aggs, fnName+"("+col+") as "+aliasSQL(as))
			return nil
		}
	}
	step("sum", aggStep("sum"))
	step("avg", aggStep("avg"))
	step("min", aggStep("min"))
	step("max", aggStep("max"))

	step("limit", func(n *qb, args []gojs.Value) error {
		v, err := nonNegInt("limit", args, 0)
		if err != nil {
			return err
		}
		n.limitN = v
		return nil
	})

	step("offset", func(n *qb, args []gojs.Value) error {
		v, err := nonNegInt("offset", args, 0)
		if err != nil {
			return err
		}
		n.offsetN = v
		return nil
	})

	// ---- 执行 ----

	terminal("sql", func(args []gojs.Value) (gojs.Value, error) {
		return gojs.String(q.selectSQL(q.limitN, q.offsetN)), nil
	})

	terminal("all", func(args []gojs.Value) (gojs.Value, error) {
		return q.all(q.limitN, q.offsetN)
	})

	terminal("one", func(args []gojs.Value) (gojs.Value, error) {
		// one 就是「只要第一行」，limit 由它自己定 —— 外面写的 limit 10 不该
		// 让它返回 10 行
		rows, err := q.all(1, q.offsetN)
		if err != nil {
			return gojs.Null, err
		}
		arr := rows.(*gojs.Array)
		if arr.Len() == 0 {
			return gojs.Null, nil
		}
		return arr.Items[0], nil
	})

	// count 双形态：无参是终端（分组前的总行数，老脚本不变）；
	// count("n") / count("n", "distinct", "dept_id") 是 step，加一列聚合结果。
	// 两种写法在同一个名字上，靠参数个数区分，不用记两个方法名。
	obj.Set("count", gojs.NewNative("count", func(args []gojs.Value) (gojs.Value, error) {
		if len(args) == 0 {
			return q.count()
		}
		n := q.clone()
		as := argText(args, 0)
		if strings.TrimSpace(as) == "" {
			return gojs.Null, fmt.Errorf("count 的输出名不能是空字符串：count(\"n\")")
		}
		if len(args) >= 2 && strings.EqualFold(argText(args, 1), "distinct") {
			if len(args) < 3 {
				return gojs.Null, fmt.Errorf("count(\"n\", \"distinct\") 还要给列名：count(\"n\", \"distinct\", \"dept_id\")")
			}
			col, err := n.resolveCol(argText(args, 2))
			if err != nil {
				return gojs.Null, err
			}
			n.aggs = append(n.aggs, "count(distinct "+col+") as "+aliasSQL(as))
			return n.object(), nil
		}
		n.aggs = append(n.aggs, "count(*) as "+aliasSQL(as))
		return n.object(), nil
	}))

	terminal("exists", func(args []gojs.Value) (gojs.Value, error) {
		res, err := q.run("select 1 as x from " + q.table + q.whereSQL() + " limit 1")
		if err != nil {
			return gojs.Null, err
		}
		return gojs.Bool(res != nil && len(res.Rows) > 0), nil
	})

	// page(p, size)：一次给出「这一页的行 + 总数 + 页数」。
	//
	// 分页永远是 count 加一次取行，两段 SQL 必须用**同一份条件** ——
	// 手写时最容易在这里漂（改了 where 忘了改 count），结果是页码对不上。
	terminal("page", func(args []gojs.Value) (gojs.Value, error) {
		page := 1
		if len(args) > 0 && args[0].Kind() == gojs.KindNumber {
			page = int(args[0].Float())
			if page < 1 {
				page = 1
			}
		}
		size := 20
		if len(args) > 1 && args[1].Kind() == gojs.KindNumber {
			size = int(args[1].Float())
		}
		if size <= 0 {
			size = 20
		}
		if size > 500 {
			return gojs.Null, fmt.Errorf("page 的每页行数最多 500（收到 %d）—— 要更多请自己用 limit/offset", size)
		}
		cnt, err := q.count()
		if err != nil {
			return gojs.Null, err
		}
		total := int(cnt.(gojs.Number))
		rows, err := q.all(size, (page-1)*size)
		if err != nil {
			return gojs.Null, err
		}
		out := gojs.NewObject()
		out.Set("rows", rows)
		out.Set("total", gojs.Number(total))
		out.Set("page", gojs.Number(page))
		out.Set("size", gojs.Number(size))
		pages := 0
		if total > 0 {
			pages = (total + size - 1) / size
		}
		out.Set("pages", gojs.Number(pages))
		return out, nil
	})

	step("leftJoin", func(n *qb, args []gojs.Value) error {
		return n.leftJoinStep(args)
	})

	terminal("toList", func(args []gojs.Value) (gojs.Value, error) {
		return q.toListStep()
	})

	terminal("update", func(args []gojs.Value) (gojs.Value, error) {
		if q.multi() {
			return gojs.Null, fmt.Errorf("多表查询不能 update：条件跨表时改哪一张都是猜的；用 db.exec 写明确的 SQL")
		}
		if len(q.frags) == 0 {
			return gojs.Null, fmt.Errorf("没有条件就不改全表：先用 where(...) 限定，整表更新请写明确的 SQL（db.exec）")
		}
		obj, ok := argValueAt(args, 0).(*gojs.Object)
		if !ok || len(obj.Keys()) == 0 {
			return gojs.Null, fmt.Errorf("update 需要一个带字段的对象，比如 update({active: false})")
		}
		cols, err := q.tableCols()
		if err != nil {
			return gojs.Null, err
		}
		names, vals, err := mapKeys(q.table, obj, cols)
		if err != nil {
			return gojs.Null, err
		}
		sets := make([]string, len(names))
		for i := range names {
			lit, err := sqlLiteral(vals[i])
			if err != nil {
				return gojs.Null, fmt.Errorf("%s: %w", names[i], err)
			}
			sets[i] = names[i] + " = " + lit
		}
		res, err := q.run("update " + q.table + " set " + strings.Join(sets, ", ") + q.whereSQL())
		if err != nil {
			return gojs.Null, err
		}
		if res == nil {
			return gojs.Number(0), nil
		}
		return gojs.Number(res.Affected), nil
	})

	terminal("delete", func(args []gojs.Value) (gojs.Value, error) {
		if q.multi() {
			return gojs.Null, fmt.Errorf("多表查询不能 delete：条件跨表时删哪一张都是猜的；用 db.exec 写明确的 SQL")
		}
		if len(q.frags) == 0 {
			return gojs.Null, fmt.Errorf("没有条件就不删全表：先用 where(...) 限定，整表删除请写明确的 SQL（db.exec）")
		}
		res, err := q.run("delete from " + q.table + q.whereSQL())
		if err != nil {
			return gojs.Null, err
		}
		if res == nil {
			return gojs.Number(0), nil
		}
		return gojs.Number(res.Affected), nil
	})

	return obj
}

// all 取行，limit/offset 由调用方给（page 会覆盖外面的 limit/offset）。
func (q *qb) all(limit, offset int) (gojs.Value, error) {
	res, err := q.run(q.selectSQL(limit, offset))
	if err != nil {
		return gojs.Null, err
	}
	return resultRows(res), nil
}

// count 只数行数，忽略 order by / limit / offset。
func (q *qb) count() (gojs.Value, error) {
	if len(q.groups) > 0 || len(q.aggs) > 0 {
		return gojs.Null, fmt.Errorf("分组后的行数要用 count(\"n\") 作为聚合列再 all()，或者先用 where 过滤后 count()；无参 count() 只数分组前的总行数")
	}
	res, err := q.run("select count(*) as n from " + q.fromSQL() + q.whereSQL())
	if err != nil {
		return gojs.Null, err
	}
	if res == nil || len(res.Rows) == 0 || len(res.Rows[0]) == 0 {
		return gojs.Number(0), nil
	}
	return gojs.FromGo(res.Rows[0][0]), nil
}

// selectSQL 拼出查询语句。
func (q *qb) selectSQL(limit, offset int) string {
	cols := "*"
	if len(q.selects) > 0 {
		cols = strings.Join(q.selects, ", ")
	} else if len(q.groups) > 0 || len(q.aggs) > 0 {
		// 分组时不能 select *：SQL 只允许分组列和聚合列。默认给分组列 +
		// 聚合列，正好是「每组一行」的直觉结果；要别的列自己 select。
		cols = strings.Join(append(append([]string{}, q.groups...), q.aggs...), ", ")
	} else if q.multi() {
		cols = q.joinSelects()
	}
	var b strings.Builder
	b.WriteString("select ")
	b.WriteString(cols)
	b.WriteString(" from ")
	b.WriteString(q.fromSQL())
	b.WriteString(q.whereSQL())
	b.WriteString(q.groupSQL())
	b.WriteString(q.havingSQL())
	if len(q.orders) > 0 {
		b.WriteString(" order by ")
		b.WriteString(strings.Join(q.orders, ", "))
	}
	if limit >= 0 {
		b.WriteString(" limit ")
		b.WriteString(strconv.Itoa(limit))
	}
	if offset > 0 {
		b.WriteString(" offset ")
		b.WriteString(strconv.Itoa(offset))
	}
	return b.String()
}

// groupSQL / havingSQL 把分组条件拼到 where 之后、order by 之前。
func (q *qb) groupSQL() string {
	if len(q.groups) == 0 {
		return ""
	}
	return " group by " + strings.Join(q.groups, ", ")
}

func (q *qb) havingSQL() string {
	if len(q.having) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(" having ")
	for i, f := range q.having {
		if i > 0 {
			b.WriteString(" and ")
		}
		b.WriteString("(")
		b.WriteString(f.sql)
		b.WriteString(")")
	}
	return b.String()
}

// whereSQL 拼出 ` where (..) and (..)`，没有条件时是空串。
//
// 每个片段都套一层括号：片段里可能自带 `or`，不套的话外面的 and 会按优先级
// 把它吃掉（`a and b or c` 变成 `(a and b) or c`），条件就悄悄宽松了。
func (q *qb) whereSQL() string {
	if len(q.frags) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(" where ")
	for i := 0; i < len(q.frags); {
		if i > 0 {
			b.WriteString(" and ")
		}
		// 连续用 or 连接的那些条件算一组：`A or B or C` 整组再套一层括号。
		//
		// 只给每段自己套括号是不够的 —— `(A) or (B) and (C)` 里 and 结合得更紧，
		// 实际算的是 `A or (B and C)`，后面接的 and 条件就被 or 吃掉了。
		// 口语上 `where(A).orWhere(B).where(C)` 想说的是「A 或 B，并且 C」。
		group := q.frags[i : i+1]
		j := i + 1
		for j < len(q.frags) && q.frags[j].or {
			group = q.frags[i : j+1]
			j++
		}
		if len(group) > 1 {
			b.WriteString("(")
		}
		for k, f := range group {
			if k > 0 {
				b.WriteString(" or ")
			}
			b.WriteString("(")
			b.WriteString(f.sql)
			b.WriteString(")")
		}
		if len(group) > 1 {
			b.WriteString(")")
		}
		i = j
	}
	return b.String()
}

// fragSQL 把 where/orWhere 的实参变成一段 SQL。
//
// 三种写法：
//
//	where("dept_id = ? and salary > ?", 1, 3000)   片段 + 参数
//	where({dept_id: 1, salary: {gt: 3000}})        对象 + 操作符
//	where((e) => e.deptId === 1)                   箭头函数（见 jsapp_lambda.go）
func (q *qb) fragSQL(name string, args []gojs.Value) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("%s 需要条件：片段加参数（%s(\"dept_id = ?\", 1)）、对象（%s({id: 1})），或者箭头函数（%s((e) => e.id === 1)）", name, name, name, name)
	}
	// lambda：条件写成一个箭头函数，读 AST 翻译成 SQL（见 jsapp_lambda.go）
	if _, ok := args[0].(*gojs.Function); ok {
		c, err := q.lambdaCtxFor(args, name)
		if err != nil {
			return "", err
		}
		return c.cond(c.fn.ExprBody)
	}
	if obj, ok := args[0].(*gojs.Object); ok && len(args) == 1 {
		return q.condSQL(obj)
	}
	if len(args) > 1 && args[0].Kind() == gojs.KindObject {
		return "", fmt.Errorf("%s 的对象形式和参数不能混用：写 %s({id: 1})，或者用片段 %s(\"id = ?\", 1)", name, name, name)
	}
	// 立刻绑定：顺便把「? 的个数和参数个数不一致」挡在拼装阶段，
	// 而不是等到执行时才冒出来一条难对位的报错
	return bindSQL(args[0].String(), args[1:])
}

// condSQL 把对象条件编译成 SQL：{a: 1, b: {gt: 2}} → `a = 1 and b > 2`。
func (q *qb) condSQL(obj *gojs.Object) (string, error) {
	keys := obj.Keys()
	if len(keys) == 0 {
		return "", fmt.Errorf("条件对象不能为空（整表操作请写明确的 SQL）")
	}
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		col, err := q.resolveCol(k)
		if err != nil {
			return "", err
		}
		one, err := condPart(col, obj.Get(k))
		if err != nil {
			return "", fmt.Errorf("%s: %w", k, err)
		}
		parts = append(parts, one)
	}
	return strings.Join(parts, " and "), nil
}

// condOps 是条件对象里认识的操作符（文档和小报错都要它）。
var condOps = []string{"gt", "gte", "lt", "lte", "ne", "in", "notIn", "like", "is", "between"}

// condPart 编译单个列的条件。值是对象时按操作符解释，否则就是等值。
func condPart(col string, v gojs.Value) (string, error) {
	obj, ok := v.(*gojs.Object)
	if !ok {
		lit, err := sqlLiteral(v)
		if err != nil {
			return "", err
		}
		// {id: null} 绝不可能是 `= NULL`（它对任何行都不成立，等于条件失效）。
		// 判空就按判空来写。
		if lit == "NULL" {
			return col + " is null", nil
		}
		return col + " = " + lit, nil
	}
	ops := obj.Keys()
	if len(ops) == 0 {
		return "", fmt.Errorf("操作符对象不能为空")
	}
	parts := make([]string, 0, len(ops))
	for _, op := range ops {
		one, err := condOp(col, op, obj.Get(op))
		if err != nil {
			return "", err
		}
		parts = append(parts, one)
	}
	return strings.Join(parts, " and "), nil
}

func condOp(col, op string, v gojs.Value) (string, error) {
	switch strings.ToLower(op) {
	case "gt", "gte", "lt", "lte", "ne":
		lit, err := sqlLiteral(v)
		if err != nil {
			return "", err
		}
		if lit == "NULL" {
			return "", fmt.Errorf("%s 不能和 null 比较 —— 判空请用 {is: null}", op)
		}
		sym := map[string]string{"gt": ">", "gte": ">=", "lt": "<", "lte": "<=", "ne": "<>"}[strings.ToLower(op)]
		return col + " " + sym + " " + lit, nil

	case "in", "notin":
		arr, ok := v.(*gojs.Array)
		if !ok {
			return "", fmt.Errorf("%s 的值必须是数组，比如 {id: {in: [1, 2, 3]}}", op)
		}
		lits := make([]string, 0, arr.Len())
		for _, it := range arr.Items {
			lit, err := sqlLiteral(it)
			if err != nil {
				return "", err
			}
			lits = append(lits, lit)
		}
		// 空集合：`in ()` 是语法错，这里直接给恒假/恒真
		if len(lits) == 0 {
			if strings.ToLower(op) == "in" {
				return "1 = 0", nil
			}
			return "1 = 1", nil
		}
		if strings.ToLower(op) == "in" {
			return col + " in (" + strings.Join(lits, ", ") + ")", nil
		}
		return col + " not in (" + strings.Join(lits, ", ") + ")", nil

	case "like":
		if v.Kind() != gojs.KindString {
			return "", fmt.Errorf("like 的值必须是字符串，比如 {name: {like: \"张%%\"}}")
		}
		return col + " like '" + strings.ReplaceAll(v.String(), "'", "''") + "'", nil

	case "is":
		switch v.Kind() {
		case gojs.KindNull:
			return col + " is null", nil
		case gojs.KindBool:
			if v.Truthy() {
				return col + " is true", nil
			}
			return col + " is false", nil
		}
		return "", fmt.Errorf("is 只接受 null / true / false，收到 %s", v.Kind())

	case "between":
		arr, ok := v.(*gojs.Array)
		if !ok || arr.Len() != 2 {
			return "", fmt.Errorf("between 的值必须是两个元素的数组，比如 {id: {between: [10, 20]}}")
		}
		lo, err := sqlLiteral(arr.Items[0])
		if err != nil {
			return "", err
		}
		hi, err := sqlLiteral(arr.Items[1])
		if err != nil {
			return "", err
		}
		return col + " between " + lo + " and " + hi, nil
	}
	return "", fmt.Errorf("不认识的操作符 %q（可用：%s）", op, strings.Join(condOps, ", "))
}

// expandStringArgs 把 select(...) 的实参摊平：字符串、字符串数组都认。
func expandStringArgs(args []gojs.Value) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		switch x := a.(type) {
		case gojs.String:
			out = append(out, string(x))
		case *gojs.Array:
			for _, it := range x.Items {
				if it.Kind() == gojs.KindString {
					out = append(out, it.String())
				}
			}
		}
	}
	return out
}

// nonNegInt 取一个非负整数实参。
func nonNegInt(name string, args []gojs.Value, idx int) (int, error) {
	if idx >= len(args) || args[idx].Kind() != gojs.KindNumber {
		return 0, fmt.Errorf("%s 需要一个数字，比如 %s(20)", name, name)
	}
	f := args[idx].Float()
	if f != f {
		return 0, fmt.Errorf("%s 需要一个数字", name)
	}
	if f < 0 {
		return 0, fmt.Errorf("%s 不能是负数（收到 %s）", name, gojs.FormatNumber(f))
	}
	return int(f), nil
}

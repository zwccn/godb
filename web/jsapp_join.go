package web

import (
	"fmt"
	"strings"

	"godb/gojs"
	"godb/sql"
)

// ---- 两表查询：leftJoin + toList（手册 §4.3.2）----
//
// 边界刻意收窄：
//   - 只有两张表，一次 left join，不支持 inner/right/多表；
//   - 列必须带 lambda 参数前缀（t.id），因为裸列名归哪张表只能猜；
//   - toList 不聚合 —— 一对多就是多行，要聚合请写 SQL。
//
// SQL 侧不需要新能力：引擎本来就支持 left join（hash / index 两条执行路径都在），
// 别名、列别名、空行也都是现成的。这一层只做"翻译 + 拆结果"。

// joinSelects 拼两表时的默认列：`t.id as t__id, ...`。
//
// 为什么要别名：两张表有同名 id，不区分的话结果里只剩一列；
// 用 `别名__列` 命名，toList 再按 `__` 拆回两张表的对象。
func (q *qb) joinSelects() string {
	var parts []string
	for i, t := range []struct {
		alias string
		cols  []string
	}{{q.aliases[0], q.joinCols[0]}, {q.aliases[1], q.joinCols[1]}} {
		_ = i
		for _, c := range t.cols {
			parts = append(parts, t.alias+"."+c+" as "+t.alias+"__"+c)
		}
	}
	return strings.Join(parts, ", ")
}

// fromSQL 拼 `from` 之后那段（单表就是表名）。
func (q *qb) fromSQL() string {
	if q.second == "" {
		return q.table
	}
	return q.table + " " + q.aliases[0] +
		" left join " + q.second + " " + q.aliases[1] +
		" on " + q.joinCond
}

// leftJoinStep 处理 `.leftJoin((t, c) => t.categoryId === c.id)`。
func (q *qb) leftJoinStep(args []gojs.Value) error {
	if q.second == "" {
		return fmt.Errorf("leftJoin 只用于两表：db.from(\"topic\", \"category\").leftJoin((t, c) => t.categoryId === c.id)")
	}
	if q.joinCond != "" {
		return fmt.Errorf("只支持一次 leftJoin（两张表）；三表以上写 SQL 更清楚")
	}
	if len(args) == 0 {
		return fmt.Errorf("leftJoin 需要一个条件：(t, c) => t.categoryId === c.id")
	}
	fn, ok := args[0].(*gojs.Function)
	if !ok || fn.Native != nil {
		return fmt.Errorf("leftJoin 的条件要写成箭头函数：(t, c) => t.categoryId === c.id")
	}
	if len(fn.Params) != 2 {
		return fmt.Errorf("leftJoin 的条件要接收两个参数（两张表的行）：(t, c) => t.categoryId === c.id；现在写了 %d 个", len(fn.Params))
	}
	if len(fn.Body) > 0 {
		return fmt.Errorf("leftJoin 的条件要写成一个表达式；回调体里不要写语句")
	}

	colsA, typesA, err := q.tableColsAndTypes()
	if err != nil {
		return err
	}
	colsB, typesB, err := tableColsAndTypes(q.run, q.second)
	if err != nil {
		return err
	}
	if err := checkJoinParams(fn.Params); err != nil {
		return err
	}
	q.aliases = []string{fn.Params[0], fn.Params[1]}
	q.joinCols = [][]string{colsA, colsB}
	q.joinTypes = [][]string{typesA, typesB}

	c := &lambdaCtx{
		q:      q,
		in:     q.interp,
		fn:     fn,
		params: fn.Params,
		tables: []lambdaTable{
			{name: q.table, alias: fn.Params[0], cols: colsA, types: typesA},
			{name: q.second, alias: fn.Params[1], cols: colsB, types: typesB},
		},
	}
	cond, err := c.cond(fn.ExprBody)
	if err != nil {
		return err
	}
	q.joinCond = cond
	return nil
}

// toListStep 跑查询并按表拆成 `{topic: {...}, category: {...}|null}`。
func (q *qb) toListStep() (gojs.Value, error) {
	if q.second == "" {
		return gojs.Null, fmt.Errorf("toList 只用于两表：db.from(\"topic\", \"category\").leftJoin((t, c) => t.categoryId = c.id)...")
	}
	if q.joinCond == "" {
		return gojs.Null, fmt.Errorf("toList 之前要先写 leftJoin(...)，否则不知道两张表怎么对上")
	}
	res, err := q.run(q.selectSQL(-1, 0))
	if err != nil {
		return gojs.Null, err
	}
	if res == nil {
		return gojs.NewArray(), nil
	}

	out := make([]gojs.Value, 0, len(res.Rows))
	for _, row := range res.Rows {
		left := gojs.NewObject()
		right := gojs.NewObject()
		rightEmpty := true
		for i, cell := range row {
			name := ""
			if i < len(res.Columns) {
				name = res.Columns[i].Name
			}
			alias, col, ok := strings.Cut(name, "__")
			if !ok {
				// 用户自己 select 过：不是 `别名__列` 的形状，按"没分组"处理
				return gojs.Null, fmt.Errorf("toList 用的是自动列（别名__列）；如果你自己写了 select，请改用 all() 拿平铺结果")
			}
			if alias == q.aliases[0] {
				left.Set(col, gojs.FromGo(cell))
			} else {
				if cell != nil {
					rightEmpty = false
				}
				right.Set(col, gojs.FromGo(cell))
			}
		}
		item := gojs.NewObject()
		item.Set(q.table, left)
		// 右表整行为空 = left join 没匹配到。用"整列为空"判断而不是查主键：
		// 这一层只拿得到结果集，拿不到主键元数据；代价是"右表全列都可空且全为
		// null"的行也会被当成没匹配到，这种情况在正常表结构里不会出现（主键非空）。
		if rightEmpty {
			item.Set(q.second, gojs.Null)
		} else {
			item.Set(q.second, right)
		}
		out = append(out, item)
	}
	return &gojs.Array{Items: out}, nil
}

// checkJoinParams 检查两个 lambda 参数名能不能直接当 SQL 别名用。
//
// 参数名是**原样拼进 SQL** 的（`... from employees left left join ...`），
// 所以 left / right / on / order 这类保留字会让整条语句语法错，
// 报出来的是 "syntax error at or near left" —— 用户根本想不到是参数名的问题。
// 重名同理：`(e, e)` 会让 e.id 归哪张表变成猜的。
func checkJoinParams(params []string) error {
	if len(params) == 2 && params[0] == params[1] {
		return fmt.Errorf("leftJoin 的两个参数不能同名（都叫 %s）；它们是两张表各自的别名", params[0])
	}
	for _, p := range params {
		if sql.IsReserved(p) {
			return fmt.Errorf("leftJoin 的参数名 %q 是 SQL 关键字 —— 参数名会直接当表别名用，请换一个（比如 l / r）", p)
		}
	}
	return nil
}

// twoTableCtx 是两表模式下翻译条件用的上下文。
func (q *qb) twoTableCtx(args []gojs.Value, method string) (*lambdaCtx, error) {
	if q.joinCond == "" {
		return nil, fmt.Errorf("两表查询要先写 leftJoin(...) 再写 %s：别名和 on 条件都在那一步定", method)
	}
	c, err := q.newLambdaCtx(args, method)
	if err != nil {
		return nil, err
	}
	// 参数可以是两个（分别对两张表），也可以只写一个 —— 那就只绑定第一张表。
	// 只写一个时想引用第二张表是不可能的，报错里会说清，比"必须写两个"友好。
	if n := len(c.params); n != 1 && n != 2 {
		return nil, fmt.Errorf("%s 的条件接收一个参数（第一张表）或两个（两张表）：(t, c) => t.id = c.id；现在写了 %d 个", method, n)
	}
	c.tables = []lambdaTable{
		{name: q.table, alias: q.aliases[0], cols: q.joinCols[0], types: joinTypesAt(q.joinTypes, 0)},
		{name: q.second, alias: q.aliases[1], cols: q.joinCols[1], types: joinTypesAt(q.joinTypes, 1)},
	}
	return c, nil
}

// joinTypesAt 取第 i 张表的列类型（没取到就是 nil，类型检查会自然跳过）。
func joinTypesAt(all [][]string, i int) []string {
	if i < len(all) {
		return all[i]
	}
	return nil
}

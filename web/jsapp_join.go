package web

import (
	"fmt"
	"strings"

	"godb/gojs"
	"godb/sql"
)

// ---- 多表查询：leftJoin + toList（手册 §4.3.2）----
//
// 写法参照 FreeSql：from 里列出所有表，然后每次 leftJoin((a,b,c)=>...) 给一个 on 条件，
// 第 k 次 leftJoin 的条件挂到第 k+1 张表上。lambda 每次都接收全部参数（a,b,c），
// 但只用其中相关的列写这一个 on。
//
// 边界：
//   - 只支持 left join，不支持 inner/right；
//   - 列必须带 lambda 参数前缀（t.id），裸列名归哪张表只能猜；
//   - 每次条件只写「一张新表怎么和已有表连」，跨表的复杂条件用 db.query。
//
// SQL 侧不需要新能力：引擎本来就支持多表 left join（hash / index 两条执行路径都在）。

// joinSelects 拼多表时的默认列：`t.id as t__id, c.name as c__name, …`。
//
// 为什么要别名：多表有同名 id，不区分的话结果里只剩一列；
// 用 `别名__列` 命名，toList 再按 `__` 拆回每张表的对象。
func (q *qb) joinSelects() string {
	var parts []string
	for t := 0; t < len(q.tables); t++ {
		alias := joinAliasAt(q.aliases, t)
		cols := joinColsAt(q.joinCols, t)
		for _, c := range cols {
			parts = append(parts, alias+"."+c+" as "+alias+"__"+c)
		}
	}
	return strings.Join(parts, ", ")
}

// joinAliasAt / joinColsAt 安全取第 i 张表的元数据（没登记就给空，拼列时自然跳过）。
func joinAliasAt(all []string, i int) string {
	if i < len(all) {
		return all[i]
	}
	return ""
}

// fromSQL 拼 `from` 之后那段（单表就是表名）。
func (q *qb) fromSQL() string {
	if !q.multi() {
		return q.table
	}
	var b strings.Builder
	b.WriteString(q.tables[0])
	b.WriteString(" ")
	b.WriteString(joinAliasAt(q.aliases, 0))
	for j := 1; j < len(q.tables); j++ {
		b.WriteString(" left join ")
		b.WriteString(q.tables[j])
		b.WriteString(" ")
		b.WriteString(joinAliasAt(q.aliases, j))
		b.WriteString(" on ")
		b.WriteString(joinCondAt(q.joinConds, j-1))
	}
	return b.String()
}

// joinCondAt 取第 k 个 on 条件（第 k+1 张表的），越界返回 "1=1" 兜底避免 SQL 语法错。
// 正常情况下 toList/selectSQL 会先挡住"没 join 完"的查询，这里只是防御。
func joinCondAt(all []string, k int) string {
	if k < len(all) && all[k] != "" {
		return all[k]
	}
	return "1=1"
}

// leftJoinStep 处理 `.leftJoin((t, c) => t.categoryId === c.id)`。
//
// 第一次调用登记所有表的别名、列、类型；每次调用翻译一个 on 条件，
// 挂到第 joinCount+1 张表上（joinCount = 已登记的 on 条件数）。
func (q *qb) leftJoinStep(args []gojs.Value) error {
	if !q.multi() {
		return fmt.Errorf("leftJoin 用于多表：db.from(\"topic\", \"category\").leftJoin((t, c) => t.categoryId === c.id)")
	}
	if len(q.joinConds) >= len(q.tables)-1 {
		return fmt.Errorf("leftJoin 次数够了：%d 张表需要 %d 次 leftJoin；多余的 on 条件没有新表可挂", len(q.tables), len(q.tables)-1)
	}
	fn, ok := args0Function(args)
	if ok == false {
		return errJoinFn
	}
	if len(fn.Params) != len(q.tables) {
		return fmt.Errorf("leftJoin 的条件要接收 %d 个参数（和 from 的表数一致）：%s；现在写了 %d 个",
			len(q.tables), joinParamHint(q.tables), len(fn.Params))
	}
	if err := checkJoinParams(fn.Params); err != nil {
		return err
	}

	// 第一次 leftJoin：查所有表的列/类型，登记别名（参数名就是 SQL 别名）。
	if len(q.aliases) == 0 {
		q.aliases = append([]string(nil), fn.Params...)
		q.joinCols = make([][]string, len(q.tables))
		q.joinTypes = make([][]string, len(q.tables))
		for i, name := range q.tables {
			var cols, types []string
			var err error
			if i == 0 {
				cols, types, err = q.tableColsAndTypes()
			} else {
				cols, types, err = tableColsAndTypes(q.run, name)
			}
			if err != nil {
				return err
			}
			q.joinCols[i], q.joinTypes[i] = cols, types
		}
	} else {
		// 后续 leftJoin：参数名必须和第一次一致，否则别名对不上前面登记的列。
		for i, p := range fn.Params {
			if p != q.aliases[i] {
				return fmt.Errorf("leftJoin 的第 %d 个参数叫 %q，但第一次登记的是 %q；每次条件都要用同一组参数名 %s", i+1, p, q.aliases[i], strings.Join(q.aliases, ", "))
			}
		}
	}

	// 这次 on 挂到第 joinCount+1 张表；条件里可以引用全部已登记的表。
	c := q.multiTableCtx(fn)
	cond, err := c.cond(fn.ExprBody)
	if err != nil {
		return err
	}
	q.joinConds = append(q.joinConds, cond)
	return nil
}

// args0Function 取第一个参数里的箭头函数（把重复的形状检查收一处）。
func args0Function(args []gojs.Value) (*gojs.Function, bool) {
	if len(args) == 0 {
		return nil, false
	}
	fn, ok := args[0].(*gojs.Function)
	if !ok || fn.Native != nil || len(fn.Body) > 0 || fn.ExprBody == nil {
		return nil, false
	}
	return fn, true
}

var errJoinFn = fmt.Errorf("leftJoin 的条件要写成单个表达式的箭头函数：(t, c) => t.categoryId === c.id")

// joinParamHint 给一段「(a, b, c)」的示例参数名，报错里指路用。
func joinParamHint(tables []string) string {
	names := make([]string, len(tables))
	for i := range names {
		if i < len(joinSampleParams) {
			names[i] = joinSampleParams[i]
		} else {
			names[i] = fmt.Sprintf("t%d", i+1)
		}
	}
	return "(" + strings.Join(names, ", ") + ") => …"
}

var joinSampleParams = []string{"t", "c", "x", "y", "z", "u", "v", "w"}

// toListStep 跑查询并按表拆成 `{topic: {...}, category: {...}|null, type: {...}|null}`。
func (q *qb) toListStep() (gojs.Value, error) {
	if !q.multi() {
		return gojs.Null, fmt.Errorf("toList 用于多表：db.from(\"topic\", \"category\").leftJoin((t, c) => t.categoryId = c.id)...")
	}
	if len(q.joinConds) < len(q.tables)-1 {
		return gojs.Null, fmt.Errorf("toList 之前要给每张新表写 leftJoin：%d 张表需要 %d 次；现在只有 %d 次", len(q.tables), len(q.tables)-1, len(q.joinConds))
	}
	res, err := q.run(q.selectSQL(-1, 0))
	if err != nil {
		return gojs.Null, err
	}
	if res == nil {
		return gojs.NewArray(), nil
	}

	// 别名 → 表序号（toList 按别名把列归到对应的表对象）。
	aliasIdx := make(map[string]int, len(q.aliases))
	for i, a := range q.aliases {
		aliasIdx[a] = i
	}
	out := make([]gojs.Value, 0, len(res.Rows))
	for _, row := range res.Rows {
		// 每张表一个对象 + "这一整行是否全空"（右表全空 = left join 没匹配到）。
		objs := make([]*gojs.Object, len(q.tables))
		empty := make([]bool, len(q.tables))
		for i := range objs {
			objs[i] = gojs.NewObject()
			empty[i] = true
		}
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
			ti, known := aliasIdx[alias]
			if !known {
				return gojs.Null, fmt.Errorf("结果列 %q 的别名对不上任何一张表（期望 %s）", name, strings.Join(q.aliases, " / "))
			}
			objs[ti].Set(col, gojs.FromGo(cell))
			if cell != nil {
				empty[ti] = false
			}
		}
		item := gojs.NewObject()
		for ti, name := range q.tables {
			// 右表整行为空 = left join 没匹配到。用"整列为空"判断而不是查主键：
			// 这一层只拿得到结果集，拿不到主键元数据；代价是"右表全列都可空且全为
			// null"的行也会被当成没匹配到，这种情况在正常表结构里不会出现（主键非空）。
			if ti > 0 && empty[ti] {
				item.Set(name, gojs.Null)
			} else {
				item.Set(name, objs[ti])
			}
		}
		out = append(out, item)
	}
	return &gojs.Array{Items: out}, nil
}

// checkJoinParams 检查 N 个 lambda 参数名能不能直接当 SQL 别名用。
//
// 参数名是**原样拼进 SQL** 的（`... from employees e left join dept d ...`），
// 所以 left / right / on / order 这类保留字会让整条语句语法错，
// 报出来的是 "syntax error at or near left" —— 用户根本想不到是参数名的问题。
// 重名同理：`(e, e)` 会让 e.id 归哪张表变成猜的。
func checkJoinParams(params []string) error {
	seen := map[string]bool{}
	for _, p := range params {
		if seen[p] {
			return fmt.Errorf("leftJoin 的参数不能同名（都叫 %s）；每个参数是一张表各自的别名", p)
		}
		seen[p] = true
		if sql.IsReserved(p) {
			return fmt.Errorf("leftJoin 的参数名 %q 是 SQL 关键字 —— 参数名会直接当表别名用，请换一个（比如 t / c / x）", p)
		}
	}
	return nil
}

// multiTableCtx 是多表模式下翻译条件用的上下文（where/select/orderBy 等共用）。
func (q *qb) multiTableCtx(fn *gojs.Function) *lambdaCtx {
	c := &lambdaCtx{
		q:      q,
		in:     q.interp,
		fn:     fn,
		params: fn.Params,
		tables: make([]lambdaTable, len(q.tables)),
	}
	for i, name := range q.tables {
		c.tables[i] = lambdaTable{
			name:  name,
			alias: joinAliasAt(q.aliases, i),
			cols:  joinColsAt(q.joinCols, i),
			types: joinTypesAt(q.joinTypes, i),
		}
	}
	return c
}

// twoTableCtx 是多表上下文在 where/select/orderBy 等条件里的一层薄封装：
// 先挡住"没 leftJoin 就写多表条件"，再用传入函数的参数造上下文。
func (q *qb) twoTableCtx(args []gojs.Value, method string) (*lambdaCtx, error) {
	if len(q.joinConds) < len(q.tables)-1 {
		return nil, fmt.Errorf("多表查询要先写 %d 次 leftJoin(...) 再写 %s：别名和 on 条件都在那几步定", len(q.tables)-1, method)
	}
	c, err := q.newLambdaCtx(args, method)
	if err != nil {
		return nil, err
	}
	// 参数可以是全部表（N 个），也可以只写一个（绑定第一张表）——
	// 只写一个时想引用别的表不可能，报错会说清，比"必须写 N 个"友好。
	if n := len(c.params); n != 1 && n != len(q.tables) {
		return nil, fmt.Errorf("%s 的条件接收一个参数（第一张表）或全部 %d 个参数（每张表一个）：%s；现在写了 %d 个",
			method, len(q.tables), joinParamHint(q.tables), n)
	}
	// tables 保留全部：单参数 lambda（如 orderBy((t) => t.id)）虽然只绑定第一张表，
	// 但列仍要带别名，否则两表查询里 `order by id` 会 ambiguous。
	// columnParts 靠 params 匹配参数名，单参数只会命中 idx=0，不会误认别的表。
	return q.multiTableCtx(c.fn), nil
}

// joinColsAt 取第 i 张表的列名（没取到就是 nil）。
func joinColsAt(all [][]string, i int) []string {
	if i < len(all) {
		return all[i]
	}
	return nil
}

// joinTypesAt 取第 i 张表的列类型（没取到就是 nil，类型检查会自然跳过）。
func joinTypesAt(all [][]string, i int) []string {
	if i < len(all) {
		return all[i]
	}
	return nil
}

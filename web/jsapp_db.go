package web

import (
	"fmt"
	"strings"

	"godb/db"
	"godb/exec"
	"godb/gojs"
)

// buildDBObject 造脚本能用的 db 对象，外加一个"收尾"函数。
//
// db 上面除了自己的方法，还挂着两样东西（都指向别的库的句柄）：
//   - db.<别名>     别名来自站点 db.js 的 `db1 = from("shop")`；
//   - db.use("库名") 临时取一个句柄，不写配置也能跨库。
//
// 每个句柄是一个库 + 它自己的会话 + 它自己的事务状态：db.db1.begin() 只锁
// 那个库，跨库提交做不到（各库独立 WAL），这一点不假装支持。
//
// 收尾函数必须由调用方在脚本执行完（无论成功失败）时调用一次：它把所有
// 句柄上忘了关的事务回滚掉。漏掉这一步，表锁会被带进下一个请求。
func (s *Server) buildDBObject(d *db.DB, group *sessionGroup, in *gojs.Interp,
	links map[string]string, lookup func(name string) (*db.DB, *lazySession, error),
	dbNames []string) (*gojs.Object, func() (bool, error)) {

	root := s.newDBLink(d.Name, d, group.member(d), in)
	handles := []*dbLink{root}
	obj := root.obj

	// db.dbs：库名枚举。值是库名字符串，所以能直接喂给 use ——
	//   db.use(db.dbs.shop)
	// 只列"这个站点能用且真实存在"的库：枚举存在的意义是不用背库名，
	// 列进一个打不开的库就又变成陷阱了。
	enums := gojs.NewObject()
	for _, n := range dbNames {
		enums.Set(n, gojs.String(n))
	}
	obj.Set("dbs", enums)

	// 同一个别名只解一次：句柄里带着事务状态，两次拿到不同对象的话
	// `db.shop.begin(); db.shop.commit()` 就会各说各话。
	resolved := map[string]*dbLink{}
	resolve := func(alias, name string) gojs.Value {
		if l, ok := resolved[alias]; ok {
			return l.obj
		}
		dd, ss, err := lookup(name)
		if err != nil {
			// 不抛错（属性访问没有错误通道）：返回一个"所有方法都报这个错"的对象，
			// 让错误在真正用的时候出现，而且带着原因。
			return dbFailObject(err)
		}
		l := s.newDBLink(name, dd, ss, in)
		resolved[alias] = l
		handles = append(handles, l)
		return l.obj
	}

	for alias, target := range links {
		a, t := alias, target
		obj.SetLazy(a, func() gojs.Value { return resolve(a, t) })
	}

	obj.Set("use", gojs.NewNative("use", func(args []gojs.Value) (gojs.Value, error) {
		name := strings.ToLower(strings.TrimSpace(argText(args, 0)))
		if name == "" {
			return gojs.Null, fmt.Errorf("use 需要库名：db.use(\"shop\")")
		}
		if dd, ss, err := lookup(name); err == nil {
			l := s.newDBLink(name, dd, ss, in)
			handles = append(handles, l)
			return l.obj, nil
		} else {
			return gojs.Null, err
		}
	}))

	// finish 在脚本结束时收尾：每个句柄上没关的事务都要回滚。
	finish := func() (rolledBack bool, err error) {
		for _, l := range handles {
			rb, e := l.finish()
			if rb {
				rolledBack = true
			}
			if e != nil && err == nil {
				err = e
			}
		}
		return rolledBack, err
	}
	return obj, finish
}

// dbLink 是一个库句柄：库 + 会话 + 事务状态 + 给脚本的那个对象。
type dbLink struct {
	name   string
	d      *db.DB
	holder *lazySession
	tx     *dbTx
	obj    *gojs.Object
	finish func() (bool, error)
}

// dbFailObject 造一个"每个方法都报错"的假句柄。
//
// 为什么不用 null：`db.shop.query(...)` 报 "不能读取 null 的属性" 完全看不出
// 原因；这里能直接说出"站点不允许访问库 shop"或"库被删了"。
func dbFailObject(cause error) *gojs.Object {
	obj := gojs.NewObject()
	fail := func(args []gojs.Value) (gojs.Value, error) { return gojs.Null, cause }
	for _, name := range append([]string{"use"}, dbMethodNames...) {
		obj.Set(name, gojs.NewNative(name, fail))
	}
	for _, name := range []string{"begin", "tx"} {
		obj.Set(name, gojs.NewNative(name, fail))
	}
	obj.Set("table", gojs.NewObject())
	return obj
}

// newDBLink 造一个库句柄。方法分两拨（手册 §4.3 / §4.4）：
//   - SQL 版：query / one / exec / try —— 写 SQL，参数走 `?` 绑定
//   - 对象版：insert / update / delete —— 列名由对象的键决定，不用拼 SQL
//
// 对象版存在的理由很实在：字段一多，手写 `insert into t (a,b,c) values (?,?,?)`
// 很容易把列名和值的顺序写错，而数据库**不会报错**，只会把值写进错的列。
func (s *Server) newDBLink(name string, d *db.DB, holder *lazySession, in *gojs.Interp) *dbLink {
	obj := gojs.NewObject()
	tx := &dbTx{}

	// name 是给脚本看的"当前连的是哪个库"：多库脚本靠它写日志/回显，
	// 排查"数据写错库"时第一眼看的就是它。
	obj.Set("name", gojs.String(d.Name))

	// run 执行一条 SQL，返回最后一个结果集（没有结果集时返回 nil）。
	run := func(sqlText string) (*exec.Result, error) {
		// 会话在这里才真正建 —— 纯文本脚本不会走到这一步。
		out, err := d.Exec(holder.get(), sqlText)
		if err != nil {
			// 事务里失败一条，整个事务就作废了（PG 语义）：
			// 之后再发什么都只会得到 "current transaction is aborted"。
			// 记下来，好让 tx.commit() 别假装成功。
			if tx.open {
				tx.aborted = true
			}
			return nil, err
		}
		// 多条语句时取最后一个**带列**的结果；全是写操作就取最后一个
		var last *exec.Result
		for i := len(out) - 1; i >= 0; i-- {
			if len(out[i].Columns) > 0 {
				return out[i], nil
			}
			if last == nil {
				last = out[i]
			}
		}
		return last, nil
	}

	// query 把参数拼进 SQL 再执行 —— 绑定是"转义成字面量"，不是字符串拼接，
	// 因为引擎没有参数协议（见 bindSQL 的说明）。
	query := func(sqlText string, args []gojs.Value) (*exec.Result, error) {
		bound, err := bindSQL(sqlText, args)
		if err != nil {
			return nil, err
		}
		// 手写 BEGIN 会把锁带进下一个请求（脚本结束时没人知道有这么个事务），
		// 所以挡在这里，让人走 db.begin()。
		if kw := transactionKeyword(bound); kw != "" {
			return nil, fmt.Errorf("不要手写 %s —— 事务请用 const tx = db.begin() / tx.commit() / tx.rollback()，它们知道自己在管哪个事务", kw)
		}
		return run(bound)
	}

	obj.Set("query", gojs.NewNative("query", func(args []gojs.Value) (gojs.Value, error) {
		res, err := query(argText(args, 0), args[1:])
		if err != nil {
			return gojs.Null, err
		}
		return resultRows(res), nil
	}))

	obj.Set("one", gojs.NewNative("one", func(args []gojs.Value) (gojs.Value, error) {
		res, err := query(argText(args, 0), args[1:])
		if err != nil {
			return gojs.Null, err
		}
		rows := resultRows(res)
		if rows.Len() == 0 {
			return gojs.Null, nil // 查不到就是 null，不报错
		}
		return rows.Items[0], nil
	}))

	obj.Set("exec", gojs.NewNative("exec", func(args []gojs.Value) (gojs.Value, error) {
		res, err := query(argText(args, 0), args[1:])
		if err != nil {
			return gojs.Null, err
		}
		if res == nil {
			return gojs.Number(0), nil
		}
		return gojs.Number(res.Affected), nil
	}))

	// ensure 把"模型即表"的声明对象同步成真实表结构（见 dbensure.go）。
	// 默认只预览；{apply:true} 才执行。执行走同一个 run，会话/事务状态一致。
	// DDL 必须在事务外，这里显式挡一下，避免有人在 begin() 之后调它。
	obj.Set("ensure", gojs.NewNative("ensure", func(args []gojs.Value) (gojs.Value, error) {
		if tx.open {
			return gojs.Null, fmt.Errorf("db.ensure 不能在事务里调用（DDL 不支持事务），请先 commit/rollback")
		}
		return s.runEnsure(d, func(sqlText string) error {
			_, e := run(sqlText)
			return e
		}, args)
	}))

	// try 返回 [结果, 错误]，**不抛异常**。
	//
	// 这是 gojs 没有 try/catch 之后唯一的错误处理形态：写操作失败是业务事件
	// （唯一约束、外键不存在），不是 bug，所以要让脚本自己决定回什么状态码。
	obj.Set("try", gojs.NewNative("try", func(args []gojs.Value) (gojs.Value, error) {
		res, err := query(argText(args, 0), args[1:])
		if err != nil {
			code, msg := db.SQLState(err)
			e := gojs.NewObject()
			e.Set("code", gojs.String(code))
			e.Set("text", gojs.String(msg))
			return gojs.NewArray(gojs.Null, e), nil
		}
		if res != nil && len(res.Columns) > 0 {
			return gojs.NewArray(resultRows(res), gojs.Null), nil
		}
		affected := 0
		if res != nil {
			affected = res.Affected
		}
		return gojs.NewArray(gojs.Number(affected), gojs.Null), nil
	}))

	obj.Set("insert", gojs.NewNative("insert", func(args []gojs.Value) (gojs.Value, error) {
		return dbInsert(run, argText(args, 0), argValueAt(args, 1))
	}))
	// insertMany：批量插入的显式入口（db.insert 传数组也走同一段逻辑），
	// 返回插入行数。单独一个名字是为了让"这里要插很多行"在代码里看得见。
	obj.Set("insertMany", gojs.NewNative("insertMany", func(args []gojs.Value) (gojs.Value, error) {
		table := argText(args, 0)
		if err := checkIdent(table); err != nil {
			return gojs.Null, err
		}
		arr, ok := argValueAt(args, 1).(*gojs.Array)
		if !ok {
			return gojs.Null, fmt.Errorf("db.insertMany 的第二个参数必须是对象数组")
		}
		cols, err := tableColumns(run, table)
		if err != nil {
			return gojs.Null, err
		}
		return dbInsertMany(run, table, arr, cols)
	}))
	obj.Set("update", gojs.NewNative("update", func(args []gojs.Value) (gojs.Value, error) {
		return dbUpdate(run, argText(args, 0), argValueAt(args, 1), argValueAt(args, 2))
	}))
	obj.Set("delete", gojs.NewNative("delete", func(args []gojs.Value) (gojs.Value, error) {
		return dbDelete(run, argText(args, 0), argValueAt(args, 1))
	}))

	// from(table)：链式查询的入口（见 jsapp_query.go）。
	//
	//	db.from("employees").where("dept_id = ?", 1).orderBy("id", "desc").page(2, 20)
	//
	// 存在的理由不是"看起来像 ORM"，而是**动态条件**：没有它就得拼 where 字符串、
	// 再把参数展开进 db.query，count 那条还要把同一段条件再抄一遍。
	obj.Set("from", gojs.NewNative("from", func(args []gojs.Value) (gojs.Value, error) {
		if len(args) == 0 {
			return gojs.Null, fmt.Errorf("from 需要表名：from(\"employees\")，多表写 from(\"topic\", \"category\", \"type\")")
		}
		if len(args) > maxJoinTables {
			return gojs.Null, fmt.Errorf("一次最多 %d 张表（%d 次 leftJoin）；再多请用 db.query 写明确的 SQL", maxJoinTables, maxJoinTables-1)
		}
		tables := make([]string, 0, len(args))
		for i := 0; i < len(args); i++ {
			t := argText(args, i)
			if err := checkIdent(t); err != nil {
				return gojs.Null, err
			}
			tables = append(tables, t)
		}
		return newQuery(run, tables, in).object(), nil
	}))

	// table：把表挂成属性 —— `db.table.employees.where((e) => e.id === 1)`。
	//
	// 解决两件事：
	//   1. 不用记表名字符串（编辑器在 `db.table.` 后面直接列表名）；
	//   2. 表名就在源码里，lambda 的列补全不用再"往前找最近的 db.from"。
	//
	// 用惰性属性而不是一次性 Set：一个请求里脚本通常只碰一两张表，而表可能有几十张；
	// 全量 Set 等于每个请求都建几十个构造器（每个十几条闭包）。SetLazy 让
	// "取到才建"，补全不受影响 —— Keys() 里仍然有这些名字。
	tbl := gojs.NewObject()
	for _, info := range d.Tables() {
		name := info.Name
		if err := checkIdent(name); err != nil {
			continue // 名字本身不合法（理论上建不出来），挂上去只会让人困惑
		}
		tbl.SetLazy(name, func() gojs.Value {
			return newQuery(run, []string{name}, in).object()
		})
	}
	obj.Set("table", tbl)

	// ---- 事务（M3-02）----
	//
	// 为什么不给 db 直接加 commit/rollback：脚本里"忘了提交"和"提交了"在
	// 调用点看起来一样，很容易把 `db.commit()` 写在 if 里面。发一个显式句柄
	// `const tx = db.begin()`，读代码时一眼能看出这段在一个事务里。
	//
	// godb 是**表级 2PL**：BEGIN 就把涉及的表锁住，所以事务能持续多久直接等于
	// "别人要等多久"。这里靠脚本总超时（默认 5 秒）兜底；超时后会话被打断、
	// 事务被回滚，锁跟着释放。
	// beginTx 起一个事务并返回句柄。db.begin() 与 db.tx() 共用它。
	var beginTx func() (gojs.Value, error)
	var commitTx func() error
	var rollbackTx func() error

	beginTx = func() (gojs.Value, error) {
		if tx.open {
			return gojs.Null, fmt.Errorf("已经在事务里了 —— gojs 不支持嵌套事务，先 commit 或 rollback")
		}
		tx.aborted = false
		if _, err := run("BEGIN"); err != nil {
			return gojs.Null, err
		}
		tx.open = true
		// 事务句柄复用 db 上那几个方法（同一份闭包，跑在同一个会话上），
		// 所以 tx.query 和 db.query 除了"是否在事务里"没有任何区别。
		handle := gojs.NewObject()
		for _, name := range dbMethodNames {
			handle.Set(name, obj.Get(name))
		}
		handle.Set("commit", gojs.NewNative("commit", func(args []gojs.Value) (gojs.Value, error) {
			return gojs.Null, commitTx()
		}))
		handle.Set("rollback", gojs.NewNative("rollback", func(args []gojs.Value) (gojs.Value, error) {
			return gojs.Null, rollbackTx()
		}))
		return handle, nil
	}

	commitTx = func() error {
		if !tx.open {
			return fmt.Errorf("没有进行中的事务（已经 commit 或 rollback 过了）")
		}
		// 事务中间有一条语句失败过 → 这个事务在数据库那边已经作废，
		// COMMIT 只会被当成 ROLLBACK。这里如实说出来，不能让人以为存进去了。
		if tx.aborted {
			tx.open = false
			_, _ = run("ROLLBACK")
			return fmt.Errorf("事务里有语句失败了，整个事务已作废并回滚 —— 前面的写入没有生效，请修正后重开事务")
		}
		tx.open = false
		_, err := run("COMMIT")
		return err
	}

	rollbackTx = func() error {
		if !tx.open {
			return fmt.Errorf("没有进行中的事务（已经 commit 或 rollback 过了）")
		}
		tx.open = false
		tx.aborted = false
		_, err := run("ROLLBACK")
		return err
	}

	obj.Set("begin", gojs.NewNative("begin", func(args []gojs.Value) (gojs.Value, error) {
		return beginTx()
	}))

	// tx(fn)：把一段代码包进事务 —— 正常返回就提交，抛错就回滚。
	//
	// 和 db.begin() 的分工：begin 是"手动挡"（忘 commit 会被收尾逻辑抓出来并回滚，
	// 但那种错要到脚本结束才暴露）；tx 是"自动挡"，作用域一眼看得出边界，
	// 也不会漏 commit。两者共用同一套状态，所以不能嵌套。
	obj.Set("tx", gojs.NewNative("tx", func(args []gojs.Value) (gojs.Value, error) {
		fn := argValueAt(args, 0)
		if fn == nil || fn.Kind() != gojs.KindFunction {
			return gojs.Null, fmt.Errorf("tx(fn) 要传一个函数：(t) => { ... }")
		}
		handle, err := beginTx()
		if err != nil {
			return gojs.Null, err
		}
		v, callErr := in.CallFn(fn, []gojs.Value{handle})
		if callErr != nil {
			// 回调里抛错：回滚，然后把**原始错误**往上抛（不要拿回滚结果覆盖它，
			// 否则真正的 bug 会变成一条"回滚失败"）
			_ = rollbackTx()
			return gojs.Null, callErr
		}
		if tx.aborted {
			_ = rollbackTx()
			return gojs.Null, fmt.Errorf("事务里有语句失败了，整个事务已作废并回滚 —— 前面的写入没有生效")
		}
		if err := commitTx(); err != nil {
			return gojs.Null, err
		}
		return v, nil
	}))

	// finish 在脚本结束时收尾：还有没关的事务就回滚。
	//
	// 脚本内的事务必须在同一脚本里闭合（这里的 db.begin()/tx.commit()）。
	// 即使脚本会话是一次性的（请求结束即弃），也要显式回滚 —— 否则会话对象
	// 被丢弃时还持着表锁，别的会话会一直卡在等锁上。症状是"后来所有请求都卡住"。
	finish := func() (rolledBack bool, err error) {
		if !tx.open {
			return false, nil
		}
		tx.open = false
		tx.aborted = false
		_, err = run("ROLLBACK")
		return true, err
	}

	return &dbLink{name: name, d: d, holder: holder, tx: tx, obj: obj, finish: finish}
}

// dbMethodNames 是事务句柄要复用的方法名。
var dbMethodNames = []string{
	"query", "one", "exec", "try", "insert", "insertMany", "update", "delete", "from",
}

// dbTx 记录本次请求里事务的状态。
//
// aborted 是 PG 语义带来的：事务里只要有一条语句报错，整个事务就进入
// "aborted"状态，后续语句一律被拒，COMMIT 被当成 ROLLBACK。
// 不记这一位的话，脚本会以为“提交成功”，而数据其实一行都没写进去。
type dbTx struct {
	open    bool
	aborted bool
}

// transactionKeyword 判断这条 SQL 是不是在手工管事务，返回那个关键字。
//
// 挡它的理由：脚本里的 BEGIN/COMMIT/ROLLBACK 会让 db.begin() 的句柄和真实状态
// 对不上（句柄以为事务还开着，实际已经提交了），收尾时就回滚不掉、或者误报。
func transactionKeyword(sqlText string) string {
	f := strings.Fields(strings.ToUpper(sqlText))
	if len(f) == 0 {
		return ""
	}
	switch f[0] {
	case "BEGIN", "COMMIT", "ROLLBACK", "ABORT", "END":
		return f[0]
	case "START":
		if len(f) > 1 && f[1] == "TRANSACTION" {
			return "START TRANSACTION"
		}
	}
	return ""
}

func argValueAt(args []gojs.Value, i int) gojs.Value {
	if i >= len(args) {
		return gojs.Null
	}
	return args[i]
}

// resultRows 把结果集转成对象数组。
func resultRows(res *exec.Result) *gojs.Array {
	if res == nil || len(res.Rows) == 0 {
		return gojs.NewArray()
	}
	items := make([]gojs.Value, 0, len(res.Rows))
	for _, row := range res.Rows {
		o := gojs.NewObject()
		for i, cell := range row {
			name := fmt.Sprintf("col%d", i)
			if i < len(res.Columns) {
				name = res.Columns[i].Name
			}
			o.Set(name, gojs.FromGo(cell))
		}
		items = append(items, o)
	}
	return &gojs.Array{Items: items}
}

// ---- 参数绑定 ----

// bindSQL 把 `?` 占位符换成安全的字面量。
//
// **这不是字符串拼接**：值不是直接插进 SQL 文本，而是先按类型转成规范的
// 字面量（字符串单引号 + 内部单引号加倍），并且只替换**字符串/标识符之外**的
// `?`。所以 `db.query("... where name = ?", "'; drop table t; --")` 里那串东西
// 只会变成一个普通字符串值。
//
// 为什么不走引擎的参数协议：godb 的执行层（db.Exec）只接受 SQL 文本，PG 协议
// 那边也是在 pgwire 里做同样的替换（见 pgwire/params.go）。要做真绑定得改
// 执行器，那是另一件事。
func bindSQL(query string, args []gojs.Value) (string, error) {
	if !strings.ContainsRune(query, '?') {
		if len(args) > 0 {
			return "", fmt.Errorf("SQL 里没有 ? 占位符，但传了 %d 个参数", len(args))
		}
		return query, nil
	}

	var b strings.Builder
	b.Grow(len(query) + 16*len(args))
	argi := 0
	runes := []rune(query)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		// 单引号字符串：原样复制（'' 是转义的单引号）
		if r == '\'' {
			b.WriteRune(r)
			for i++; i < len(runes); i++ {
				b.WriteRune(runes[i])
				if runes[i] == '\'' {
					if i+1 < len(runes) && runes[i+1] == '\'' {
						i++
						b.WriteRune(runes[i])
						continue
					}
					break
				}
			}
			continue
		}
		// 双引号标识符：同理
		if r == '"' {
			b.WriteRune(r)
			for i++; i < len(runes); i++ {
				b.WriteRune(runes[i])
				if runes[i] == '"' {
					break
				}
			}
			continue
		}
		// 注释：`--` 到行尾、`/* */` 到闭合。不跳过的话，注释里的 ? 会被当成占位符，
		// 参数就会错位（症状是"值绑到了别的字段"，很难看出来）。
		if r == '-' && i+1 < len(runes) && runes[i+1] == '-' {
			for ; i < len(runes) && runes[i] != '\n'; i++ {
				b.WriteRune(runes[i])
			}
			if i < len(runes) {
				b.WriteRune(runes[i])
			}
			continue
		}
		if r == '/' && i+1 < len(runes) && runes[i+1] == '*' {
			b.WriteString("/*")
			i += 2
			for ; i < len(runes); i++ {
				if runes[i] == '*' && i+1 < len(runes) && runes[i+1] == '/' {
					b.WriteString("*/")
					i++
					break
				}
				b.WriteRune(runes[i])
			}
			continue
		}
		if r == '?' {
			if argi >= len(args) {
				return "", fmt.Errorf("SQL 里有 %d 个 ? 占位符，但只传了 %d 个参数", countPlaceholders(query), len(args))
			}
			lit, err := sqlLiteral(args[argi])
			if err != nil {
				return "", fmt.Errorf("第 %d 个参数: %w", argi+1, err)
			}
			b.WriteString(lit)
			argi++
			continue
		}
		b.WriteRune(r)
	}
	if argi < len(args) {
		return "", fmt.Errorf("SQL 里只有 %d 个 ? 占位符，但传了 %d 个参数", argi, len(args))
	}
	return b.String(), nil
}

func countPlaceholders(q string) int {
	n := 0
	inStr := false
	for _, r := range q {
		switch {
		case r == '\'':
			inStr = !inStr
		case r == '?' && !inStr:
			n++
		}
	}
	return n
}

// sqlLiteral 把一个 gojs 值转成 SQL 字面量。
func sqlLiteral(v gojs.Value) (string, error) {
	switch x := v.(type) {
	case gojs.NullT:
		return "NULL", nil
	case gojs.Bool:
		if bool(x) {
			return "TRUE", nil
		}
		return "FALSE", nil
	case gojs.Number:
		f := float64(x)
		if f != f {
			return "", fmt.Errorf("不能把 NaN 当 SQL 参数")
		}
		if f > 1.7976931348623157e308 || f < -1.7976931348623157e308 {
			return "", fmt.Errorf("不能把无穷大当 SQL 参数")
		}
		return gojs.FormatNumber(f), nil
	case gojs.String:
		// 单引号加倍是 PG 的转义规则；这样字符串永远是"一个值"，不会变成 SQL
		return "'" + strings.ReplaceAll(string(x), "'", "''") + "'", nil
	}
	// 数组/对象/函数当参数：拒绝，而不是 stringify。
	// 让人以为"传了个对象进去"比直接报错更危险 —— 会静默写进 "[object Object]"。
	return "", fmt.Errorf("SQL 参数只能是 null / 数字 / 布尔 / 字符串，不能是 %s", v.Kind())
}

// ---- 对象式增删改 ----

// tableColumnInfo 取表的列名与类型（一次 `select * ... limit 0`）。
//
// 为什么连类型一起拿：lambda 条件要拿列类型做检查 —— `e.active === 1`
// 会被引擎拒成 "operator does not exist: boolean = integer"，这里能提前
// 变成一句人话（见 jsapp_lambda.go 的 checkCompare）。反正同一条 SQL 已经
// 发了，类型就多带一份，不必再查一次系统表。
func tableColumnInfo(run func(string) (*exec.Result, error), table string) ([]exec.Column, error) {
	if err := checkIdent(table); err != nil {
		return nil, err
	}
	res, err := run("select * from " + table + " limit 0")
	if err != nil {
		return nil, err
	}
	if res == nil || len(res.Columns) == 0 {
		return nil, fmt.Errorf("表 %s 没有列（或不存在）", table)
	}
	return res.Columns, nil
}

// tableColumns 取表的列名。用 `select * ... limit 0` 而不是查系统表：
// 少一条依赖，而且拿到的是**这个库、这个会话**看到的真实列。
func tableColumns(run func(string) (*exec.Result, error), table string) ([]string, error) {
	info, err := tableColumnInfo(run, table)
	if err != nil {
		return nil, err
	}
	return colNames(info), nil
}

func colNames(cols []exec.Column) []string {
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.Name
	}
	return names
}

func colTypes(cols []exec.Column) []string {
	ts := make([]string, len(cols))
	for i, c := range cols {
		ts[i] = c.Type
	}
	return ts
}

// tableColsAndTypes 一次拿到列名与类型（两表 join 翻译条件时要两份）。
func tableColsAndTypes(run func(string) (*exec.Result, error), table string) ([]string, []string, error) {
	info, err := tableColumnInfo(run, table)
	if err != nil {
		return nil, nil, err
	}
	return colNames(info), colTypes(info), nil
}

// checkIdent 校验表名/列名。
//
// 表名会被拼进 SQL（不能当参数绑），所以必须自己挡：只允许字母开头的
// 标识符。不挡的话 `db.delete("t; drop table x", ...)` 就能删库。
func checkIdent(name string) error {
	if name == "" {
		return fmt.Errorf("表名不能为空")
	}
	for i, r := range name {
		ok := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(i > 0 && r >= '0' && r <= '9')
		if !ok {
			return fmt.Errorf("表名 %q 里有非法字符 %q（只能是字母、数字、下划线，且不能以数字开头）", name, string(r))
		}
	}
	if len(name) > 63 {
		return fmt.Errorf("表名太长")
	}
	return nil
}

// normalizeCol 把两侧的列名归一化后比较：忽略大小写和下划线。
//
// 这样 JS 侧写 `categoryId`、库里叫 `category_id` 也能对上 —— 省掉"记住每个
// 列的下划线在哪"的负担，而这是对象式增删改最容易被抱怨的地方。
func normalizeCol(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '_' {
			continue
		}
		if r >= 'A' && r <= 'Z' {
			r = r - 'A' + 'a'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// mapKeys 把 JS 对象的键映射成真实列名，返回列名与对应的值。
func mapKeys(table string, obj *gojs.Object, cols []string) ([]string, []gojs.Value, error) {
	keys := obj.Keys()
	names := make([]string, 0, len(keys))
	vals := make([]gojs.Value, 0, len(keys))
	for _, k := range keys {
		real := ""
		for _, c := range cols {
			if normalizeCol(c) == normalizeCol(k) {
				real = c
				break
			}
		}
		if real == "" {
			// 不静默忽略：拼错字段名是最常见的错，忽略等于"改了没生效"，
			// 而脚本还会以为自己写成功了。
			return nil, nil, fmt.Errorf("表 %s 没有列 %q（可用的列：%s）", table, k, strings.Join(cols, ", "))
		}
		names = append(names, real)
		vals = append(vals, obj.Get(k))
	}
	return names, vals, nil
}

func dbInsert(run func(string) (*exec.Result, error), table string, val gojs.Value) (gojs.Value, error) {
	if err := checkIdent(table); err != nil {
		return gojs.Null, err
	}
	cols, err := tableColumns(run, table)
	if err != nil {
		return gojs.Null, err
	}

	// 批量：数组里每个元素是一行
	if arr, ok := val.(*gojs.Array); ok {
		return dbInsertMany(run, table, arr, cols)
	}

	obj, ok := val.(*gojs.Object)
	if !ok {
		return gojs.Null, fmt.Errorf("db.insert 的第二个参数必须是对象（或对象数组）")
	}
	names, vals, err := mapKeys(table, obj, cols)
	if err != nil {
		return gojs.Null, err
	}
	if len(names) == 0 {
		return gojs.Null, fmt.Errorf("db.insert 的对象里没有任何字段")
	}
	lits := make([]string, len(vals))
	for i, v := range vals {
		s, err := sqlLiteral(v)
		if err != nil {
			return gojs.Null, fmt.Errorf("%s: %w", names[i], err)
		}
		lits[i] = s
	}
	// returning * 拿回整行：主键叫什么名字由表决定，不能用 `returning id` 硬编码
	sqlText := "insert into " + table + " (" + strings.Join(names, ", ") + ") values (" +
		strings.Join(lits, ", ") + ") returning *"
	res, err := run(sqlText)
	if err != nil {
		return gojs.Null, err
	}
	if res == nil || len(res.Rows) == 0 {
		return gojs.Null, nil
	}
	// 找名为 id 的列（忽略大小写）；找不到就给 null —— 表没有自增主键
	for i, c := range res.Columns {
		if strings.EqualFold(c.Name, "id") {
			return gojs.FromGo(res.Rows[0][i]), nil
		}
	}
	return gojs.Null, nil
}

// dbInsertMany 批量插入（M3-03）。db.insert 传数组时也走这里。
//
// 两条规矩，都是为了"错了能看懂"：
//   - 每一行的字段集合必须和第一行**完全一致**。列顺序按第一行定，
//     某行少一个字段就会被补成"值错位"—— 那种 bug 查起来比报错难十倍，
//     所以这里宁可拒绝，并指出是第几行、差了哪个字段。
//   - 每 200 行发一条 insert。一条 SQL 塞一万行会让解析器和 WAL 都很痛，
//     而且 godb 是表级锁，一次持锁时间越长别人等得越久。
func dbInsertMany(run func(string) (*exec.Result, error), table string, arr *gojs.Array, cols []string) (gojs.Value, error) {
	if arr.Len() == 0 {
		return gojs.Number(0), nil
	}

	first, err := rowObject(arr.Items[0], 1)
	if err != nil {
		return gojs.Null, err
	}
	head, _, err := mapKeys(table, first, cols)
	if err != nil {
		return gojs.Null, err
	}
	if len(head) == 0 {
		return gojs.Null, fmt.Errorf("db.insert 的对象里没有任何字段")
	}

	const chunk = 200
	total := 0
	for start := 0; start < arr.Len(); start += chunk {
		end := start + chunk
		if end > arr.Len() {
			end = arr.Len()
		}
		tuples := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			obj, err := rowObject(arr.Items[i], i+1)
			if err != nil {
				return gojs.Null, err
			}
			names, vals, err := mapKeys(table, obj, cols)
			if err != nil {
				return gojs.Null, fmt.Errorf("第 %d 行：%w", i+1, err)
			}
			byName := make(map[string]gojs.Value, len(names))
			for j, n := range names {
				byName[n] = vals[j]
			}
			lits := make([]string, len(head))
			for j, col := range head {
				v, ok := byName[col]
				if !ok {
					return gojs.Null, fmt.Errorf("第 %d 行缺少字段 %s —— 批量插入要求每行的字段集合与第 1 行一致", i+1, col)
				}
				s, err := sqlLiteral(v)
				if err != nil {
					return gojs.Null, fmt.Errorf("第 %d 行的 %s: %w", i+1, col, err)
				}
				lits[j] = s
			}
			if len(names) != len(head) {
				return gojs.Null, fmt.Errorf("第 %d 行有 %d 个字段，第 1 行有 %d 个 —— 批量插入要求每行的字段集合一致", i+1, len(names), len(head))
			}
			tuples = append(tuples, "("+strings.Join(lits, ", ")+")")
		}

		sqlText := "insert into " + table + " (" + strings.Join(head, ", ") + ") values " +
			strings.Join(tuples, ", ")
		res, err := run(sqlText)
		if err != nil {
			return gojs.Null, err
		}
		if res != nil {
			n := res.Affected
			if n == 0 {
				n = res.RowCount
			}
			total += n
		}
	}
	return gojs.Number(total), nil
}

// rowObject 把数组元素断言成对象，报错里带"第几行"。
func rowObject(v gojs.Value, row int) (*gojs.Object, error) {
	if o, ok := v.(*gojs.Object); ok {
		return o, nil
	}
	return nil, fmt.Errorf("批量插入的第 %d 行不是对象", row)
}

func dbUpdate(run func(string) (*exec.Result, error), table string, val, cond gojs.Value) (gojs.Value, error) {
	if err := checkIdent(table); err != nil {
		return gojs.Null, err
	}
	cols, err := tableColumns(run, table)
	if err != nil {
		return gojs.Null, err
	}
	obj, ok := val.(*gojs.Object)
	if !ok || len(obj.Keys()) == 0 {
		return gojs.Null, fmt.Errorf("db.update 的第二个参数必须是带字段的对象")
	}
	names, vals, err := mapKeys(table, obj, cols)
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
	where, err := whereClause(table, cond, cols)
	if err != nil {
		return gojs.Null, err
	}
	res, err := run("update " + table + " set " + strings.Join(sets, ", ") + where)
	if err != nil {
		return gojs.Null, err
	}
	if res == nil {
		return gojs.Number(0), nil
	}
	return gojs.Number(res.Affected), nil
}

func dbDelete(run func(string) (*exec.Result, error), table string, cond gojs.Value) (gojs.Value, error) {
	if err := checkIdent(table); err != nil {
		return gojs.Null, err
	}
	cols, err := tableColumns(run, table)
	if err != nil {
		return gojs.Null, err
	}
	where, err := whereClause(table, cond, cols)
	if err != nil {
		return gojs.Null, err
	}
	res, err := run("delete from " + table + where)
	if err != nil {
		return gojs.Null, err
	}
	if res == nil {
		return gojs.Number(0), nil
	}
	return gojs.Number(res.Affected), nil
}

// whereClause 用条件对象拼出 where；**空条件一律拒绝**。
//
// `db.delete("t", {})` 的语义是"删整张表"，而它看起来像是"条件没写全"。
// 这种操作必须显式写成 SQL，不能靠一个空对象就完成。
//
// 值可以是标量（等值），也可以是操作符对象 —— 和链式查询那套完全一致
// （condPart 是同一个函数），所以 `{salary: {gt: 3000}}` 在这里也能用。
func whereClause(table string, cond gojs.Value, cols []string) (string, error) {
	obj, ok := cond.(*gojs.Object)
	if !ok || len(obj.Keys()) == 0 {
		return "", fmt.Errorf("条件不能为空：整表更新/删除请写明确的 SQL（db.exec）")
	}
	parts := make([]string, 0, len(obj.Keys()))
	for _, k := range obj.Keys() {
		real, err := resolveColIn(table, cols, k)
		if err != nil {
			return "", err
		}
		one, err := condPart(real, obj.Get(k))
		if err != nil {
			return "", fmt.Errorf("条件 %s: %w", k, err)
		}
		parts = append(parts, one)
	}
	return " where " + strings.Join(parts, " and "), nil
}

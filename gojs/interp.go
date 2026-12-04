package gojs

import (
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// 控制流信号。
//
// 不用 Go 的 error 传 break/continue/return：那不是错误，套上 error 之后
// 每个调用点都要先判断"是不是真的错了"，很容易忘。用一个独立的小结构，
// 类型系统帮不上忙的地方，至少让意图一眼看出来。
type ctrlKind uint8

const (
	ctrlNext ctrlKind = iota
	ctrlBreak
	ctrlContinue
	ctrlReturn
)

type ctrl struct {
	kind ctrlKind
	val  Value
}

func ctrlOf(k ctrlKind) ctrl         { return ctrl{kind: k} }
func returnOf(v Value) ctrl          { return ctrl{kind: ctrlReturn, val: v} }

// maxCallDepth 是调用栈上限。
//
// 树遍历解释器没有尾调用优化，深递归会真的吃掉 Go 的栈。设上限是为了把
// "栈溢出导致进程崩掉"换成"脚本报错、服务继续跑" —— 后者才是容器里该有的行为。
const maxCallDepth = 200

// tickEvery 是超时检查的粒度：每这么多次循环回边/函数调用看一次表。
//
// 每一次都看表太贵（time.Now 约几十纳秒，而一次简单求值也就这个量级），
// 256 次一查在 5 秒的尺度上足够及时。
const tickEvery = 256

// Interp 是解释器。一个脚本一个实例（一请求一运行时），不共享状态。
type Interp struct {
	// globals 是全局对象：内置（Math/JSON/Object/Array/Number/String/console）
	// 和宿主注入的（Request/Response/db）都挂在这里。
	// 宿主拿 Globals() 往里塞东西，脚本按名字就能看到。
	globals *Object

	logf     func(level, msg string, pos Pos)
	deadline time.Time
	limit    time.Duration
	// canceled 是取消检查（HTTP 请求被取消时由宿主提供）。
	// 每 tickEvery 步问一次，和超时检查同一个地方 —— 脚本里没有别的地方
	// 能安全地"停下来"，循环回边和函数调用是仅有的两处。
	canceled func() bool

	steps    int
	depth    int

	// ---- 模块（M2-09~M2-12）----
	//
	// file 是"当前正在执行哪个脚本"，require 的相对路径以它为基准；
	// modules 是模块缓存，键是规范化后的相对路径。
	// 缓存的粒度就是一次运行时 —— 一请求一 Interp，所以两个请求之间
	// 模块里的 let 变量不共享（这正是 M2-11 要的行为）。
	file    string
	loader  func(fromFile, spec string) (file, src string, err error)
	modules map[string]Value

	// fetch 是出网策略，nil 表示没开（M3-01）。
	fetch *FetchPolicy

	// sloppyAssign 允许"没声明就赋值"落到全局对象上。
	// 只有配置文件的执行环境打开（见 SetSloppyAssign）：那里没有变量作用域，
	// 顶层赋值就是"登记一个名字"。脚本一律不打开，避免拼错变量名变成新全局。
	sloppyAssign bool
}

// SetSloppyAssign 打开"未声明赋值 → 全局属性"。
//
// 只给配置文件用（如站点的 db.js：db1 = from("shop")）。脚本里绝不要开：
// 那会让拼错的变量名静默变成新全局，比报错难查得多。
func (in *Interp) SetSloppyAssign(on bool) { in.sloppyAssign = on }

// NewInterp 建一个解释器并装好全部内置对象。
func NewInterp() *Interp {
	in := &Interp{globals: NewObject()}
	installBuiltins(in)
	return in
}

// Globals 返回全局对象，宿主往里注入 Request/Response/db 之类的桥接对象。
func (in *Interp) Globals() *Object { return in.globals }

// SetLogger 设置 console 的输出去处。不设就静默丢弃 —— 语言层不认识 os.Stdout，
// 输出到哪里是宿主的事（Web 服务写服务端日志，CLI 写终端）。
func (in *Interp) SetLogger(f func(level, msg string, pos Pos)) { in.logf = f }

// SetCancel 设置取消检查。返回 true 时脚本会在下一个检查点停下。
//
// 和超时分开是因为语义不同：超时是"跑太久"，取消是"外面不要这个结果了"
// （关页面、点停止）。日志和客户端提示都不一样。
func (in *Interp) SetCancel(f func() bool) { in.canceled = f }

// SetTimeout 设置单次执行的超时。d <= 0 表示不限。
func (in *Interp) SetTimeout(d time.Duration) {
	if d <= 0 {
		in.deadline = time.Time{}
		in.limit = 0
		return
	}
	in.limit = d
	in.deadline = time.Now().Add(d)
}

// Run 执行一个已解析的程序，返回顶层最后一个表达式的值（`-run` 用来显示）。
// Run 执行一个已经解析好的程序。
func (in *Interp) Run(prog *Program) (Value, error) {
	sc := newScope(nil)
	in.bindModuleScope(sc, in.file)
	hoist(sc, prog.Body)

	var last Value = Null
	for _, s := range prog.Body {
		c, err := in.execStmt(s, sc)
		if err != nil {
			// 脚本自己结束了（Response.End / 预检已答）：把手上的响应交出去，
			// 不算失败。
			if errors.Is(err, ErrTerminate) {
				return last, nil
			}
			return Null, err
		}
		switch c.kind {
		case ctrlReturn:
			return c.val, nil
		case ctrlBreak, ctrlContinue:
			return Null, in.errf(s.Pos(), "break / continue 只能出现在循环或 switch 里")
		}
		if _, ok := s.(*ExprStmt); ok {
			// 顶层表达式语句的结果留下来，方便 `-run` 显示表达式的值；
			// 真实脚本不依赖它（手册里没写"最后一行是返回值"这种约定）。
			last = c.val
		}
	}
	return last, nil
}

// RunSource 解析并执行一段源码。
func (in *Interp) RunSource(file, src string) (Value, error) {
	prog, err := Parse(file, src)
	if err != nil {
		return Null, err
	}
	return in.RunProgram(file, prog)
}

// RunProgram 执行一棵已经解析好的语法树（AST 缓存走这条路）。
//
// 语法树在执行期间**只读**：解释器不往节点上写任何东西，所以同一棵树可以被
// 多个请求并发执行（每个请求有自己的 Scope 与 Interp）。
func (in *Interp) RunProgram(file string, prog *Program) (Value, error) {
	prev := in.file
	in.file = file
	defer func() { in.file = prev }()
	return in.Run(prog)
}

// SetModuleLoader 装上模块加载器（宿主提供文件读写与路径安全）。
//
// 解释器不碰文件系统：能读哪些文件是宿主的策略（web/ 之内），
// 语言层只负责"解析 → 执行 → 缓存 → 返回 exports"。
func (in *Interp) SetModuleLoader(fn func(fromFile, spec string) (file, src string, err error)) {
	in.loader = fn
}

// bindModuleScope 为一个脚本/模块的作用域绑上 require 与 module/exports。
//
// 顶层脚本也给 module/exports：Node 里顶层就是这么干的，而且用户把一段代码
// 原样搬进 lib/x.js 当模块用时不会突然多一个"module 未定义"。
func (in *Interp) bindModuleScope(sc *Scope, file string) {
	exports := NewObject()
	mod := NewObject()
	mod.Set("exports", exports)
	sc.define("module", mod, false)
	sc.define("exports", exports, false)
	sc.define("require", in.requireFn(file), false)
}

// requireFn 造一个绑定了"从哪个文件发起"的 require。
//
// 为什么要绑而不是用 in.file：模块执行期间 in.file 会变，闭包必须在创建那一刻
// 就记住自己的基准目录，否则嵌套 require 的相对路径会算到别人头上。
func (in *Interp) requireFn(fromFile string) *Function {
	return NewNative("require", func(args []Value) (Value, error) {
		spec := argString(args, 0)
		if spec == "" {
			return Null, fmt.Errorf("require 需要一个模块路径，比如 require(\"./lib/util\")")
		}
		if in.loader == nil {
			return Null, fmt.Errorf("require 不可用：当前运行环境没有模块加载器（用 -run 跑单文件时不支持）")
		}
		file, src, err := in.loader(fromFile, spec)
		if err != nil {
			return Null, err
		}
		return in.loadModule(file, src)
	})
}

// loadModule 执行一个模块并返回它的 exports。
//
// 循环依赖（M2-12）：exports 对象在**执行之前**就放进缓存，所以 a → b → a
// 时第二次拿到的是半成品（此刻还是空对象），与 Node 的行为一致 —— 不会死循环。
func (in *Interp) loadModule(file, src string) (Value, error) {
	if in.modules == nil {
		in.modules = map[string]Value{}
	}
	if v, ok := in.modules[file]; ok {
		return v, nil
	}

	prog, err := Parse(file, src)
	if err != nil {
		return Null, err
	}

	sc := newScope(nil)
	exports := NewObject()
	mod := NewObject()
	mod.Set("exports", exports)
	sc.define("module", mod, false)
	sc.define("exports", exports, false)
	sc.define("require", in.requireFn(file), false)
	in.modules[file] = exports // 先占坑，环就断在这里
	hoist(sc, prog.Body)

	prev := in.file
	in.file = file
	defer func() { in.file = prev }()

	for _, s := range prog.Body {
		c, err := in.execStmt(s, sc)
		if err != nil {
			return Null, err
		}
		if c.kind != ctrlNext {
			break // 模块顶层的 return/break 没有意义，遇到就停（不报错，免得为了这个改解析器）
		}
	}

	// 允许整体替换：module.exports = { ... }
	out := mod.Get("exports")
	in.modules[file] = out
	return out, nil
}

func (in *Interp) errf(p Pos, format string, args ...interface{}) error {
	return &RuntimeError{Pos: p, Msg: fmt.Sprintf(format, args...)}
}

// tick 做超时检查。循环回边和函数调用处都要走它。
func (in *Interp) tick(p Pos) error {
	in.steps++
	if in.steps%tickEvery != 0 {
		return nil
	}
	if in.canceled != nil && in.canceled() {
		return in.errf(p, "canceling statement due to user request")
	}
	if in.deadline.IsZero() || time.Now().Before(in.deadline) {
		return nil
	}
	// 超时不是脚本写错了，是跑太久 —— 单独的类型，客户端能给出不同的提示
	return &TimeoutError{Limit: in.limit}
}

// ---- 语句 ----

func (in *Interp) execStmt(s Stmt, sc *Scope) (ctrl, error) {
	switch st := s.(type) {
	case *Empty:
		return ctrl{}, nil

	case *ExprStmt:
		// 值带回给调用方（Run 用它显示顶层表达式的结果）。
		// **不能**在 Run 里再求一次值：那会把 console.log 之类执行两遍 ——
		// 这个 bug 之前真实存在过，症状是每行日志打两次。
		v, err := in.eval(st.X, sc)
		return ctrl{kind: ctrlNext, val: v}, err

	case *VarDecl:
		for i, name := range st.Names {
			var v Value = Null
			if st.Inits[i] != nil {
				var err error
				v, err = in.eval(st.Inits[i], sc)
				if err != nil {
					return ctrl{}, err
				}
				// 匿名函数赋给变量时顺手起个名字：报错栈里 "at handler" 比
				// "at anonymous" 有用得多，而且不花钱。
				if fn, ok := v.(*Function); ok && fn.Name == "" && fn.Native == nil {
					fn.Name = name
				}
			}
			if b, ok := sc.vars[name]; ok {
				b.val = v
				b.inited = true
			} else {
				sc.define(name, v, st.Kind == "const")
			}
		}
		return ctrl{}, nil

	case *DestructDecl:
		return ctrl{}, in.execDestruct(st, sc)

	case *Block:
		return in.execBlock(st, sc)

	case *If:
		test, err := in.eval(st.Test, sc)
		if err != nil {
			return ctrl{}, err
		}
		if toBool(test) {
			return in.execStmt(st.Cons, sc)
		}
		if st.Alt != nil {
			return in.execStmt(st.Alt, sc)
		}
		return ctrl{}, nil

	case *While:
		for {
			if err := in.tick(st.Pos()); err != nil {
				return ctrl{}, err
			}
			test, err := in.eval(st.Test, sc)
			if err != nil {
				return ctrl{}, err
			}
			if !toBool(test) {
				return ctrl{}, nil
			}
			c, err := in.execStmt(st.Body, sc)
			if err != nil {
				return ctrl{}, err
			}
			switch c.kind {
			case ctrlBreak:
				return ctrl{}, nil
			case ctrlReturn:
				return c, nil
			}
		}

	case *For:
		return in.execFor(st, sc)

	case *Switch:
		return in.execSwitch(st, sc)

	case *Break:
		return ctrlOf(ctrlBreak), nil
	case *Continue:
		return ctrlOf(ctrlContinue), nil

	case *Return:
		var v Value = Null
		if st.X != nil {
			var err error
			v, err = in.eval(st.X, sc)
			if err != nil {
				return ctrl{}, err
			}
		}
		return returnOf(v), nil
	}
	return ctrl{}, in.errf(s.Pos(), "不支持的语句 %T", s)
}

// execBlock 执行语句块。**每一块一个新的作用域**（块级作用域）。
func (in *Interp) execBlock(b *Block, parent *Scope) (ctrl, error) {
	sc := newScope(parent)
	hoist(sc, b.Body)
	for _, s := range b.Body {
		c, err := in.execStmt(s, sc)
		if err != nil || c.kind != ctrlNext {
			return c, err
		}
	}
	return ctrl{}, nil
}

// execDestruct 执行解构声明。
//
// 绑定是递归的：一个模式对应一个值，模式里的每一项再从值里取下一层。
// 取不到就给 null（不是报错）—— `const [a] = maybeNull` 和
// `const { x } = row`（行里没这个字段）都靠这条：脚本层拿到的永远是
// "值是 null"而不是"程序崩了"，判断留给脚本自己写。
func (in *Interp) execDestruct(d *DestructDecl, sc *Scope) error {
	src, err := in.eval(d.Init, sc)
	if err != nil {
		return err
	}
	isConst := d.Kind == "const"

	// bind 负责"把名字写进当前作用域"：hoist 已经声明过（TDZ 占位），
	// 这里只是把值填进去并把 inited 打开。
	bind := func(name string, v Value) {
		if b, ok := sc.vars[name]; ok {
			b.val = v
			b.inited = true
			b.constant = isConst
			return
		}
		sc.define(name, v, isConst)
	}
	return in.bindPattern(d.Pat, src, sc, bind)
}

// bindPattern 按模式取值并交给 bind。
func (in *Interp) bindPattern(p *Pattern, v Value, sc *Scope, bind func(string, Value)) error {
	switch p.Kind {
	case PatIdent:
		out := v
		if isNullish(out) && p.Default != nil {
			// 默认值只在"取到的是 null"时生效，和 JS 的 ?? 口径一致
			dv, err := in.eval(p.Default, sc)
			if err != nil {
				return err
			}
			out = dv
		}
		bind(p.Name, out)

	case PatArray:
		arr, isArr := v.(*Array)
		for i, el := range p.Elems {
			if el == nil {
				continue // 空位
			}
			var item Value = Null
			if isArr && i < arr.Len() {
				item = arr.Items[i]
			}
			if err := in.bindPattern(el, item, sc, bind); err != nil {
				return err
			}
		}
		if p.Rest != nil {
			rest := NewArray()
			if isArr && len(p.Elems) < arr.Len() {
				rest.Items = append(rest.Items, arr.Items[len(p.Elems):]...)
			}
			bind(p.Rest.Name, rest)
		}

	case PatObject:
		obj, isObj := v.(*Object)
		used := map[string]bool{}
		for i, key := range p.Keys {
			used[key] = true
			var item Value = Null
			if isObj && obj.Has(key) {
				item = obj.Get(key)
			}
			if err := in.bindPattern(p.Vals[i], item, sc, bind); err != nil {
				return err
			}
		}
		if p.Rest != nil {
			rest := NewObject()
			if isObj {
				for _, k := range obj.Keys() {
					if !used[k] {
						rest.Set(k, obj.Get(k))
					}
				}
			}
			bind(p.Rest.Name, rest)
		}
	}
	return nil
}

// execFor 执行 for 循环。
//
// `for (let i = ...)` 的 i 是**每轮一份**（JS 的行为）：这样循环里创建的闭包
// 各自记住自己的 i，而不是最后都指向终止值。做法是每轮把循环变量复制到一个新
// 作用域，跑完再复制回去。
func (in *Interp) execFor(st *For, sc *Scope) (ctrl, error) {
	loop := newScope(sc)

	var names []string
	var constants map[string]bool
	if st.Init != nil {
		switch d := st.Init.(type) {
		case *VarDecl:
			for _, n := range d.Names {
				names = append(names, n)
			}
			constants = map[string]bool{}
			for _, n := range d.Names {
				constants[n] = d.Kind == "const"
			}
		case *DestructDecl:
			names = append(names, d.Pat.Names()...)
		}
		if c, err := in.execStmt(st.Init, loop); err != nil || c.kind != ctrlNext {
			return c, err
		}
	}

	// 没有声明循环变量（`for (i = 0; ...)`）时不需要每轮复制
	perIteration := len(names) > 0

	for {
		if err := in.tick(st.Pos()); err != nil {
			return ctrl{}, err
		}

		iter := loop
		if perIteration {
			iter = newScope(sc)
			for _, n := range names {
				iter.define(n, loop.Get0(n), constants[n])
			}
		}

		if st.Test != nil {
			v, err := in.eval(st.Test, iter)
			if err != nil {
				return ctrl{}, err
			}
			if !toBool(v) {
				return ctrl{}, nil
			}
		}

		c, err := in.execStmt(st.Body, iter)
		if err != nil {
			return ctrl{}, err
		}
		if c.kind == ctrlReturn {
			return c, nil
		}
		if c.kind == ctrlBreak {
			return ctrl{}, nil
		}

		// update 跑在**下一轮的新绑定**上，不是在 iter 上原地改。
		//
		// 这一条是 `for (let i ...)` 里闭包能拿到正确值的关键：直接在 iter 上
		// i++ 的话，这一轮 body 里创建的闭包看到的 i 就已经是加过的值了
		// （实测会得到 1 2 3 而不是 0 1 2）。JS 的语义是"每轮一份，更新发生在新的一份上"。
		next := iter
		if perIteration {
			next = newScope(sc)
			for _, n := range names {
				next.define(n, iter.Get0(n), constants[n])
			}
		}
		if st.Update != nil {
			if _, err := in.eval(st.Update, next); err != nil {
				return ctrl{}, err
			}
		}
		if perIteration {
			// 把这一轮的值写回循环作用域，下一轮再拷出去
			for _, n := range names {
				loop.bind(n, next.Get0(n))
			}
		}
	}
}

// Get0 取本作用域里的值（不在链上找），没有就是 null。仅供 for 循环复制变量用。
func (s *Scope) Get0(name string) Value {
	if b, ok := s.vars[name]; ok && b.inited {
		return b.val
	}
	return Null
}

// execSwitch 执行 switch。语义与 C 一致：不写 break 会贯穿。
func (in *Interp) execSwitch(st *Switch, sc *Scope) (ctrl, error) {
	disc, err := in.eval(st.Disc, sc)
	if err != nil {
		return ctrl{}, err
	}

	// 找第一个匹配的 case；没匹配上就找 default
	start := -1
	def := -1
	for i, c := range st.Cases {
		if c.Test == nil {
			def = i
			continue
		}
		v, err := in.eval(c.Test, sc)
		if err != nil {
			return ctrl{}, err
		}
		if start < 0 && strictEqual(disc, v) {
			start = i
		}
	}
	if start < 0 {
		if def < 0 {
			return ctrl{}, nil
		}
		start = def
	}

	for i := start; i < len(st.Cases); i++ {
		for _, s := range st.Cases[i].Body {
			c, err := in.execStmt(s, sc)
			if err != nil {
				return ctrl{}, err
			}
			switch c.kind {
			case ctrlBreak:
				return ctrl{}, nil // break 只跳出 switch
			case ctrlContinue, ctrlReturn:
				return c, nil
			}
		}
	}
	return ctrl{}, nil
}

// ---- 表达式 ----

func (in *Interp) eval(e Expr, sc *Scope) (Value, error) {
	switch x := e.(type) {
	case *NullLit:
		return Null, nil
	case *BoolLit:
		return Bool(x.Val), nil
	case *NumberLit:
		return Number(x.Val), nil
	case *StringLit:
		return String(x.Val), nil

	case *TemplateLit:
		out := ""
		for _, p := range x.Parts {
			v, err := in.eval(p, sc)
			if err != nil {
				return Null, err
			}
			out += toString(v)
		}
		return String(out), nil

	case *Ident:
		return in.lookupIdent(x, sc)

	case *ArrayLit:
		items := make([]Value, 0, len(x.Elems))
		for _, el := range x.Elems {
			if sp, ok := el.(*Spread); ok {
				v, err := in.eval(sp.X, sc)
				if err != nil {
					return Null, err
				}
				expanded, err := spreadItems(v)
				if err != nil {
					return Null, in.errf(sp.Pos(), "%v", err)
				}
				items = append(items, expanded...)
				continue
			}
			v, err := in.eval(el, sc)
			if err != nil {
				return Null, err
			}
			items = append(items, v)
		}
		return &Array{Items: items}, nil

	case *ObjectLit:
		obj := NewObject()
		for i := range x.Vals {
			key := x.Keys[i]
			if i < len(x.Computed) && x.Computed[i] != nil {
				kv, err := in.eval(x.Computed[i], sc)
				if err != nil {
					return Null, err
				}
				key = toString(kv)
			}
			v, err := in.eval(x.Vals[i], sc)
			if err != nil {
				return Null, err
			}
			obj.Set(key, v)
		}
		return obj, nil

	case *Spread:
		return Null, in.errf(x.Pos(), "... 只能用在数组字面量、函数实参和解构里")

	case *FuncLit:
		return &Function{
			Params:   x.Params,
			Rest:     x.Rest,
			Body:     x.Body,
			ExprBody: x.ExprBody,
			Env:      sc,
		}, nil

	case *Unary:
		v, err := in.eval(x.X, sc)
		if err != nil {
			return Null, err
		}
		// 一元运算符的错误是"脚本写错了"，带上位置
		out, err := unary(x.Op, v)
		if err != nil {
			return Null, in.errf(x.Pos(), "%v", err)
		}
		return out, nil

	case *Update:
		return in.evalUpdate(x, sc)

	case *Binary:
		return in.evalBinary(x, sc)

	case *Cond:
		test, err := in.eval(x.Test, sc)
		if err != nil {
			return Null, err
		}
		if toBool(test) {
			return in.eval(x.Cons, sc)
		}
		return in.eval(x.Alt, sc)

	case *Assign:
		v, err := in.eval(x.Value, sc)
		if err != nil {
			return Null, err
		}
		return in.assign(x.Op, x.Target, v, sc)

	case *Seq:
		var last Value = Null
		for _, e := range x.Exprs {
			v, err := in.eval(e, sc)
			if err != nil {
				return Null, err
			}
			last = v
		}
		return last, nil

	case *Call:
		return in.evalCall(x, sc)

	case *Member, *Index:
		// 走同一条链求值路径：`?.` 的短路要能一路传到最外层，
		// 否则 `a?.b.c` 在 a 为空时会在 .c 上崩掉。
		v, _, err := in.evalChain(e, sc)
		return v, err
	}
	return Null, in.errf(e.Pos(), "不支持的表达式 %T", e)
}

// lookupIdent 按「作用域链 → 全局对象」找名字。
func (in *Interp) lookupIdent(id *Ident, sc *Scope) (Value, error) {
	if b, _, ok := sc.lookup(id.Name); ok {
		if !b.inited {
			return Null, in.errf(id.Pos(),
				"在声明之前使用了 %s（let/const 声明的变量在声明语句之前不可用）", id.Name)
		}
		return b.val, nil
	}
	if in.globals.Has(id.Name) {
		return in.globals.Get(id.Name), nil
	}
	return Null, in.errf(id.Pos(), "%s 未定义", id.Name)
}

func (in *Interp) evalBinary(x *Binary, sc *Scope) (Value, error) {
	// && 和 || 短路，返回值是**操作数本身**而不是布尔 —— JS 的约定，
	// `a || b` 常被拿来给默认值，返回布尔就没用了。
	switch x.Op {
	case "&&":
		l, err := in.eval(x.L, sc)
		if err != nil {
			return Null, err
		}
		if !toBool(l) {
			return l, nil
		}
		return in.eval(x.R, sc)
	case "||":
		l, err := in.eval(x.L, sc)
		if err != nil {
			return Null, err
		}
		if toBool(l) {
			return l, nil
		}
		return in.eval(x.R, sc)
	case "??":
		// 只有 null 才算"没有值"（没有 undefined，所以比 JS 简单）
		l, err := in.eval(x.L, sc)
		if err != nil {
			return Null, err
		}
		if l.Kind() != KindNull {
			return l, nil
		}
		return in.eval(x.R, sc)
	}

	l, err := in.eval(x.L, sc)
	if err != nil {
		return Null, err
	}
	r, err := in.eval(x.R, sc)
	if err != nil {
		return Null, err
	}
	return binary(x.Op, l, r, x.Pos())
}

func (in *Interp) evalUpdate(x *Update, sc *Scope) (Value, error) {
	old, err := in.eval(x.X, sc)
	if err != nil {
		return Null, err
	}
	if old.Kind() != KindNumber {
		// JS 会把字符串转数字再加，但那种"猜得到"的行为容易掩盖 bug。
		// 这里也按 JS 来（保持一致），非数字转成 NaN。
	}
	delta := 1.0
	if x.Op == "--" {
		delta = -1
	}
	nv := Number(toNumber(old) + delta)
	if _, err := in.assign("=", x.X, nv, sc); err != nil {
		return Null, err
	}
	if x.Prefix {
		return nv, nil
	}
	return old, nil
}

// evalChain 求值"属性/调用链"上的一个环节，第二个返回值表示已被 ?. 短路。
//
// 为什么不能只判"接收者是 null 就返回 null"：`a?.b.c` 的语义是 a 为空时**整条链**
// 都不做，连 `.c` 都不碰。短路信号必须一路往外传，直到某个不在这条链上的消费者
// （赋值、实参、返回值）把它当 null。所以链上的节点在这里递归，非链节点回到 eval。
func (in *Interp) evalChain(e Expr, sc *Scope) (Value, bool, error) {
	switch x := e.(type) {
	case *Member:
		obj, skip, err := in.evalChain(x.Obj, sc)
		if err != nil || skip {
			return Null, skip, err
		}
		if x.Opt && isNullish(obj) {
			return Null, true, nil
		}
		v, err := in.member(obj, x.Prop, x.Pos())
		return v, false, err

	case *Index:
		obj, skip, err := in.evalChain(x.Obj, sc)
		if err != nil || skip {
			return Null, skip, err
		}
		if x.Opt && isNullish(obj) {
			return Null, true, nil
		}
		key, err := in.eval(x.Key, sc)
		if err != nil {
			return Null, false, err
		}
		v, err := in.index(obj, key, x.Pos())
		return v, false, err

	case *Call:
		callee, skip, err := in.evalChain(x.Callee, sc)
		if err != nil || skip {
			return Null, skip, err
		}
		if x.Opt && isNullish(callee) {
			return Null, true, nil
		}
		args, err := in.evalArgs(x.Args, sc)
		if err != nil {
			return Null, false, err
		}
		v, err := in.call(callee, args, x.Pos())
		return v, false, err
	}

	v, err := in.eval(e, sc)
	return v, false, err
}

// evalArgs 求值实参表，就地展开 `...x`。
func (in *Interp) evalArgs(list []Expr, sc *Scope) ([]Value, error) {
	args := make([]Value, 0, len(list))
	for _, a := range list {
		if sp, ok := a.(*Spread); ok {
			v, err := in.eval(sp.X, sc)
			if err != nil {
				return nil, err
			}
			expanded, err := spreadItems(v)
			if err != nil {
				return nil, in.errf(sp.Pos(), "%v", err)
			}
			args = append(args, expanded...)
			continue
		}
		v, err := in.eval(a, sc)
		if err != nil {
			return nil, err
		}
		args = append(args, v)
	}
	return args, nil
}

func (in *Interp) evalCall(x *Call, sc *Scope) (Value, error) {
	v, _, err := in.evalChain(x, sc)
	return v, err
}

// spreadItems 把被展开的值取成元素列表。只有数组和字符串能展开。
func spreadItems(v Value) ([]Value, error) {
	switch x := v.(type) {
	case *Array:
		return x.Items, nil
	case String:
		rs := []rune(string(x))
		out := make([]Value, len(rs))
		for i, r := range rs {
			out[i] = String(string(r))
		}
		return out, nil
	}
	return nil, fmt.Errorf("只能展开数组或字符串，这里是 %s", v.Kind())
}

// isNullish 判断"空"：gojs 只有 null 一种空值。
func isNullish(v Value) bool {
	return v == nil || v.Kind() == KindNull
}

// call 调用一个值。
func (in *Interp) call(f Value, args []Value, pos Pos) (Value, error) {
	fn, ok := f.(*Function)
	if !ok || fn == nil {
		return Null, in.errf(pos, "%s 不是函数，不能调用", describeValue(f))
	}

	if fn.Native != nil {
		v, err := fn.Native(args)
		if err != nil {
			// 宿主/内置函数抛的是普通 Go 错误（比如 SQL 报错），没有位置。
			// 在这里补上**调用点**的位置：脚本里看到的是
			// `api/x.js:7:12: relation "t" does not exist`，而不是一句没头没脑的
			// SQL 错误 —— 否则一个 30 行的脚本要人肉去猜是哪一行查的。
			return Null, in.decorate(hostErr(err, pos), frameOf(fn, pos))
		}
		return v, nil
	}

	// 脚本函数：深度检查 + 超时检查
	if in.depth >= maxCallDepth {
		return Null, in.errf(pos, "调用层级过深（超过 %d 层）—— 是不是递归没有出口？", maxCallDepth)
	}
	if err := in.tick(pos); err != nil {
		return Null, err
	}

	in.depth++
	defer func() { in.depth-- }()

	// 参数作用域：参数是"已初始化"的绑定，缺的补 null（没有 undefined）
	fnScope := newScope(fn.Env)
	for i, name := range fn.Params {
		var v Value = Null
		if i < len(args) {
			v = args[i]
		}
		fnScope.define(name, v, false)
	}
	// `...rest` 收下其余实参（可能是空数组，不会是 null）
	if fn.Rest != "" {
		rest := NewArray()
		if len(args) > len(fn.Params) {
			rest.Items = append(rest.Items, args[len(fn.Params):]...)
		}
		fnScope.define(fn.Rest, rest, false)
	}

	var out Value
	var err error
	if fn.ExprBody != nil {
		out, err = in.eval(fn.ExprBody, fnScope)
	} else {
		var c ctrl
		c, err = in.execBlock(&Block{node: node{pos}, Body: fn.Body}, fnScope)
		if err == nil {
			switch c.kind {
			case ctrlReturn:
				out = c.val
			case ctrlBreak, ctrlContinue:
				err = in.errf(pos, "break / continue 只能出现在循环里")
			default:
				out = Null // 没写 return 就是 null
			}
		}
	}
	if err != nil {
		return Null, in.decorate(err, frameOf(fn, pos))
	}
	return out, nil
}

// frameOf 造一帧调用栈。
func frameOf(fn *Function, callPos Pos) Frame {
	name := ""
	if fn != nil {
		name = fn.Name
	}
	return Frame{Func: name, Pos: callPos}
}

// decorate 给运行时错误补一帧调用栈。
//
// 只补 *RuntimeError：语法错误在解析期就报了，超时也不该被塞一堆栈帧
// （那不是调用层级的问题）。
func (in *Interp) decorate(err error, f Frame) error {
	if re, ok := err.(*RuntimeError); ok {
		re.Stack = append(re.Stack, f)
	}
	return err
}

// hostErr 把宿主来的普通错误换成带位置的运行时错误。
//
// 已经是 gojs 的三种错误就原样返回：语法错误不该被塞位置（它有自己的），
// 超时也不是"哪一行"的问题。
func hostErr(err error, pos Pos) error {
	// 终止信号要原样往上抛：它不是"哪一行出错了"，转成 RuntimeError 就会
	// 变成一次失败（客户端看到 500），而且再也不会被当成正常结束。
	if errors.Is(err, ErrTerminate) {
		return err
	}
	switch err.(type) {
	case *RuntimeError, *SyntaxError, *TimeoutError:
		return err
	}
	return &RuntimeError{Pos: pos, Msg: err.Error()}
}

// describeValue 给错误信息用的类型描述。
func describeValue(v Value) string {
	if v == nil {
		return "null"
	}
	if v.Kind() == KindNull {
		return "null"
	}
	return v.Kind().String() + " " + v.String()
}

// ---- 赋值 ----

// assign 把 v 写进目标。op 为 "=" 或复合赋值。
func (in *Interp) assign(op string, target Expr, v Value, sc *Scope) (Value, error) {
	switch t := target.(type) {
	case *Ident:
		b, _, ok := sc.lookup(t.Name)
		if !ok {
			// 没有声明就赋值：JS 非严格模式会创建全局变量，那是 bug 的温床。
			// 这里直接报错，和 C 的"未声明标识符"一致。
			//
			// 唯一的例外是 SetSloppyAssign(true) 的解释器（只有配置文件的
			// 执行环境这么开）：配置里要的是"登记一个名字"，没有变量作用域
			// 可言，写 `db1 = from("shop")` 比强迫人记 let/const 更直白。
			// 内置对象仍然不许被顶掉 —— 那正是拼错名字最容易撞上的地方。
			if in.globals.Has(t.Name) {
				return Null, in.errf(t.Pos(), "%s 是内置对象，不能整体赋值", t.Name)
			}
			if in.sloppyAssign && op == "=" {
				in.globals.Set(t.Name, v)
				return v, nil
			}
			return Null, in.errf(t.Pos(), "%s 未定义，请先用 let 或 const 声明", t.Name)
		}
		if !b.inited {
			return Null, in.errf(t.Pos(), "在声明之前使用了 %s", t.Name)
		}
		if b.constant {
			return Null, in.errf(t.Pos(), "不能给常量 %s 重新赋值（const 声明的变量）", t.Name)
		}
		if op != "=" {
			nv, err := compoundApply(op, b.val, v, t.Pos())
			if err != nil {
				return Null, err
			}
			b.val = nv
			return nv, nil
		}
		b.val = v
		return v, nil

	case *Member:
		obj, err := in.eval(t.Obj, sc)
		if err != nil {
			return Null, err
		}
		// 只有复合赋值才需要旧值。先无条件读一遍的话，`null.x = 1` 会报成
		// 「不能读取 null 的属性」—— 用户明明是在赋值。
		if op == "=" {
			return v, in.setMember(obj, t.Prop, v, t.Pos())
		}
		old, err := in.member(obj, t.Prop, t.Pos())
		if err != nil {
			return Null, err
		}
		nv, err := compoundApply(op, old, v, t.Pos())
		if err != nil {
			return Null, err
		}
		return nv, in.setMember(obj, t.Prop, nv, t.Pos())

	case *Index:
		obj, err := in.eval(t.Obj, sc)
		if err != nil {
			return Null, err
		}
		key, err := in.eval(t.Key, sc)
		if err != nil {
			return Null, err
		}
		if op == "=" {
			return v, in.setIndex(obj, key, v, t.Pos())
		}
		old, err := in.index(obj, key, t.Pos())
		if err != nil {
			return Null, err
		}
		nv, err := compoundApply(op, old, v, t.Pos())
		if err != nil {
			return Null, err
		}
		return nv, in.setIndex(obj, key, nv, t.Pos())
	}
	return Null, in.errf(target.Pos(), "赋值左边必须是变量或字段")
}

// ---- 成员访问（M1-15：没有原型链，只查自有属性） ----

func (in *Interp) member(obj Value, name string, pos Pos) (Value, error) {
	switch v := obj.(type) {
	case NullT:
		return Null, in.errf(pos, "不能读取 null 的属性 %q（对象为空时先判断一下）", name)

	case *Object:
		if v.Has(name) {
			return v.Get(name), nil
		}
		// 内置方法直接挂在对象上（没有原型链）：只有这两个值得有
		switch name {
		case "toString":
			return nativeMethod("toString", func([]Value) (Value, error) {
				return String("[object Object]"), nil
			}), nil
		case "hasOwnProperty":
			return nativeMethod("hasOwnProperty", func(args []Value) (Value, error) {
				return Bool(v.Has(argString(args, 0))), nil
			}), nil
		}
		return Null, nil

	case *Array:
		if name == "length" {
			return Number(v.Len()), nil
		}
		if fn := arrayMethod(in, v, name); fn != nil {
			return fn, nil
		}
		return Null, nil

	case String:
		if name == "length" {
			return Number(utf8.RuneCountInString(string(v))), nil
		}
		if fn := stringMethod(string(v), name); fn != nil {
			return fn, nil
		}
		return Null, nil

	case Number:
		if fn := numberMethod(float64(v), name); fn != nil {
			return fn, nil
		}
		return Null, nil

	case Bool:
		if name == "toString" {
			return nativeMethod("toString", func([]Value) (Value, error) {
				return String(v.String()), nil
			}), nil
		}
		return Null, nil
	}
	return Null, in.errf(pos, "%s 没有属性 %q", obj.Kind(), name)
}

func (in *Interp) setMember(obj Value, name string, v Value, pos Pos) error {
	switch o := obj.(type) {
	case *Object:
		o.Set(name, v)
		return nil
	case *Array:
		// `a.length = n` 截断或补空位，和 JS 一致
		if name == "length" {
			n := int(toNumber(v))
			if n < 0 {
				return in.errf(pos, "数组长度不能是负数")
			}
			for len(o.Items) > n {
				o.Items = o.Items[:n]
			}
			for len(o.Items) < n {
				o.Items = append(o.Items, Null)
			}
			return nil
		}
		return in.errf(pos, "数组只能按下标赋值，不能设属性 %q", name)
	case NullT:
		return in.errf(pos, "不能给 null 设置属性 %q", name)
	}
	return in.errf(pos, "不能给 %s 设置属性 %q", obj.Kind(), name)
}

// index 处理 `a[i]`。
func (in *Interp) index(obj Value, key Value, pos Pos) (Value, error) {
	switch o := obj.(type) {
	case *Array:
		if key.Kind() == KindString && key.String() == "length" {
			return Number(o.Len()), nil
		}
		// 非数字键（"push" 之类）走成员方法
		if key.Kind() != KindNumber {
			if s, ok := key.(String); ok {
				return in.member(obj, string(s), pos)
			}
		}
		i := int(toNumber(key))
		if i < 0 || i >= o.Len() {
			return Null, nil
		}
		return o.Items[i], nil

	case *Object:
		return in.member(obj, key.String(), pos)

	case String:
		rs := []rune(string(o))
		i := int(toNumber(key))
		if i < 0 || i >= len(rs) {
			return Null, nil
		}
		return String(string(rs[i])), nil

	case NullT:
		return Null, in.errf(pos, "不能读取 null 的下标")
	}
	return Null, in.errf(pos, "不能对 %s 取下标", obj.Kind())
}

func (in *Interp) setIndex(obj Value, key Value, v Value, pos Pos) error {
	switch o := obj.(type) {
	case *Array:
		if key.Kind() == KindString && key.String() == "length" {
			return in.setMember(obj, "length", v, pos)
		}
		i := int(toNumber(key))
		if i < 0 {
			return in.errf(pos, "数组下标不能是负数")
		}
		o.Set(i, v)
		return nil
	case *Object:
		o.Set(key.String(), v)
		return nil
	case NullT:
		return in.errf(pos, "不能给 null 设置下标")
	}
	return in.errf(pos, "不能对 %s 写下标", obj.Kind())
}

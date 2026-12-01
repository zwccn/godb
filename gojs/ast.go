package gojs

import (
	"strconv"
	"strings"
)

// Node 是所有语法树节点的公共接口：**每个节点都带位置**。
//
// 这不是为了好看：报错时"哪一行哪一列"只能从节点上取，而语法错误、运行时错误、
// 超时中断三条路径都要用它。所以位置从解析那一刻起就钉在节点上，而不是在解析器
// 内部随手记一个 current —— 后者在递归下降里会被内层调用覆盖掉。
type Node interface{ Pos() Pos }

// node 是公共的位置载体，所有节点都嵌它。
type node struct{ pos Pos }

func (n node) Pos() Pos { return n.pos }

// Expr 是表达式，Stmt 是语句。分开是为了让「这里只能放语句」在编译期就被挡住。
type (
	Expr interface{ Node }
	Stmt interface{ Node }
)

// ---- 字面量 ----

// NullLit 是 null。gojs 没有 undefined，所以"空"只有一种写法。
type NullLit struct{ node }

// BoolLit 是 true / false。
type BoolLit struct {
	node
	Val bool
}

// NumberLit 是数字字面量。gojs 只有一种数字（float64），没有 int/float 之分。
type NumberLit struct {
	node
	Val float64
}

// StringLit 是双引号字符串（内容已解转义）。
type StringLit struct {
	node
	Val string
}

// TemplateLit 是带插值的模板字符串，Parts 里字符串段是 StringLit、插值是任意表达式。
//
// 不带插值的反引号字符串在解析时就退化成 StringLit —— 让解释器少一条分支。
type TemplateLit struct {
	node
	Parts []Expr
}

// Ident 是标识符（变量名）。
type Ident struct {
	node
	Name string
}

// ---- 复合字面量 ----

// ArrayLit 是数组字面量。不允许空位（`[1, , 2]`）—— 空位是稀疏数组的语法，
// 而我们没有稀疏数组。
type ArrayLit struct {
	node
	Elems []Expr
}

// ObjectLit 是对象字面量。KeyPos 与 Keys 一一对应，用于「键重复」这类报错。
//
// 支持 `{ name: expr }`、`{ "名字": expr }`、`{ x }` 简写，以及 M2-08 的
// 计算属性名 `{ [k]: v }` —— 后者 Computed[i] 非 nil，Keys[i] 是空串。
type ObjectLit struct {
	node
	Keys     []string
	KeyPos   []Pos
	Vals     []Expr
	Computed []Expr // 与 Keys 一一对应；非 nil 表示这个键是算出来的
}

// Spread 是展开：数组字面量里的 `...a`、实参里的 `...a`。
//
// 对象展开不做（用 Object.assign），这是设计文档里定死的边界。
type Spread struct {
	node
	X Expr
}

// FuncLit 是箭头函数 —— 这是 gojs 唯一的函数写法。
//
// 两种体：ExprBody 非 nil 是 `(a) => a + 1`，Body 非 nil 是 `(a) => { ... }`。
// 刻意区分而不是统一包一层 Block：单表达式形式要能"直接返回值"，
// 包成 block 就得在解释器里补一条"最后一个表达式是返回值"的规则，
// 那和"没有 return 就返回 null"会打架。
type FuncLit struct {
	node
	Params   []string
	ParamPos []Pos
	Rest     string // 非空表示参数表末尾是 `...rest`
	RestPos  Pos
	Body     []Stmt // 花括号体
	ExprBody Expr   // 单表达式体
}

// ---- 运算符 ----

// Unary 是一元运算：! ~ - +（++/-- 单独一个节点，因为它要写回变量）。
type Unary struct {
	node
	Op string
	X  Expr
}

// Update 是 ++ / --。Prefix 区分 `++i` 和 `i++` —— 两者的**返回值**不同。
type Update struct {
	node
	Op     string // "++" 或 "--"
	X      Expr
	Prefix bool
}

// Binary 是二元运算，包含算术、比较、逻辑、位运算。
//
// 逻辑运算也算 Binary：`&&` / `||` / `??` 的短路由解释器处理，
// 但语法上它们就是二元运算，没必要单独开一个节点类型。
type Binary struct {
	node
	Op   string
	L, R Expr
}

// Cond 是三元 `a ? b : c`。
type Cond struct {
	node
	Test, Cons, Alt Expr
}

// Assign 是赋值。Op 为 "=" 或复合赋值（"+=" 等）。
type Assign struct {
	node
	Op     string
	Target Expr // Ident 或 Member/Index
	Value  Expr
}

// ---- 访问与调用 ----

// Call 是函数调用。Opt 为 true 表示 `f?.()`。
type Call struct {
	node
	Callee Expr
	Args   []Expr
	Opt    bool
}

// Member 是点访问 `a.b`。Opt 为 true 表示 `a?.b`。
type Member struct {
	node
	Obj  Expr
	Prop string
	Opt  bool
}

// Index 是下标访问 `a[b]`。Opt 为 true 表示 `a?.[b]`。
type Index struct {
	node
	Obj Expr
	Key Expr
	Opt bool
}

// Seq 是逗号表达式 `a, b`（只出现在 for 的初始化和步进里）。
type Seq struct {
	node
	Exprs []Expr
}

// ---- 语句 ----

// Empty 是空语句（单独一个 `;`）。
type Empty struct{ node }

// ExprStmt 是表达式语句。
type ExprStmt struct {
	node
	X Expr
}

// VarDecl 是 let / const 声明，支持逗号多声明 `let a = 1, b = 2;`。
//
// Inits 与 Names 一一对应，没有初始化的位置是 nil（`let a;`）。
type VarDecl struct {
	node
	Kind  string // "let" 或 "const"
	Names []string
	Inits []Expr
}

// DestructDecl 是解构声明：`const [a, b] = expr;` / `const { a, b } = expr;`。
//
// 为什么它必须在 M1 而不在 M2：gojs 没有 try/catch，「失败用返回值判断」的
// 主力写法就是 `const [row, err] = db.try(...)`。没有数组解构，这条规则就没法用。
//
// M2 起模式是递归结构（见 Pattern）：rest、默认值、嵌套都能表达，
// 因为这三样是「从一行数据里取出几个字段」的日常形态，只支持一层会逼用户写一堆
// 中间变量。
type DestructDecl struct {
	node
	Kind string // "let" 或 "const"
	Pat  *Pattern
	Init Expr
}

// PatKind 是解构模式的种类。
type PatKind uint8

const (
	PatIdent  PatKind = iota // 一个变量名
	PatArray                 // [a, b]
	PatObject                // { a, b }
)

// Pattern 是解构模式。
//
// 三种节点合一而不是开接口：解构只有三个形态，且**都要在同一处递归**，
// 拆成三个类型反而要在三处写 type switch。
//
//   - PatIdent：用 Name；Default 可选（`a = 1`）
//   - PatArray：Elems（nil 元素表示跳过这一位），Rest 可选（`...rest` 必须在最后）
//   - PatObject：Keys 与 Vals 一一对应，Rest 可选（`...rest` 必须在最后）
type Pattern struct {
	Kind    PatKind
	Name    string
	Elems   []*Pattern // PatArray
	Keys    []string   // PatObject
	Vals    []*Pattern // PatObject
	Rest    *Pattern   // `...rest`，只有 PatIdent
	Default Expr
	Pos     Pos
}

// Names 递归收集这个模式要声明的全部变量名（按出现顺序，跳过空位）。
func (p *Pattern) Names() []string {
	if p == nil {
		return nil
	}
	switch p.Kind {
	case PatIdent:
		return []string{p.Name}
	case PatArray:
		var out []string
		for _, e := range p.Elems {
			if e != nil {
				out = append(out, e.Names()...)
			}
		}
		if p.Rest != nil {
			out = append(out, p.Rest.Names()...)
		}
		return out
	case PatObject:
		var out []string
		for _, v := range p.Vals {
			out = append(out, v.Names()...)
		}
		if p.Rest != nil {
			out = append(out, p.Rest.Names()...)
		}
		return out
	}
	return nil
}

// String 把模式打成 S 表达式里用的形状，和 Sexpr 的其它部分保持一致。
func (p *Pattern) String() string {
	if p == nil {
		return "_"
	}
	var s string
	switch p.Kind {
	case PatIdent:
		s = p.Name
	case PatArray:
		parts := make([]string, 0, len(p.Elems)+1)
		for _, e := range p.Elems {
			if e == nil {
				parts = append(parts, "_")
			} else {
				parts = append(parts, e.String())
			}
		}
		if p.Rest != nil {
			parts = append(parts, "..."+p.Rest.String())
		}
		s = "[" + strings.Join(parts, " ") + "]"
	case PatObject:
		parts := make([]string, 0, len(p.Keys)+1)
		for i, k := range p.Keys {
			v := p.Vals[i]
			if v.Kind == PatIdent && v.Name == k {
				// 简写形态：`{a}`、`{a = 1}`
				item := k
				if v.Default != nil {
					item += "=" + Sexpr(v.Default)
				}
				parts = append(parts, item)
			} else {
				parts = append(parts, k+":"+v.String())
			}
		}
		if p.Rest != nil {
			parts = append(parts, "..."+p.Rest.String())
		}
		s = "{" + strings.Join(parts, " ") + "}"
	}
	if p.Default != nil {
		s += "=" + Sexpr(p.Default)
	}
	return s
}

// Block 是花括号语句块。
type Block struct {
	node
	Body []Stmt
}

// If 是 if/else。Alt 为 nil 表示没有 else 分支。
type If struct {
	node
	Test, Cons, Alt Stmt
}

// While 是 while 循环。
type While struct {
	node
	Test Expr
	Body Stmt
}

// For 是 C 风格的 `for (init; test; update)`。三段都可以省略。
//
// Init 是 Stmt（可能是 VarDecl 也可能是 ExprStmt），Test/Update 是 Expr。
// gojs 不支持 for...of / for...in，所以没有别的形态。
type For struct {
	node
	Init   Stmt
	Test   Expr
	Update Expr
	Body   Stmt
}

// Switch 是 switch 语句。
type Switch struct {
	node
	Disc  Expr
	Cases []*Case
}

// Case 是一个 case 分支；Test 为 nil 表示 default。
//
// Body 不自动收尾：**语义和 C 一致，不写 break 会贯穿到下一段**。
// C 程序员对 break 是肌肉记忆，改成"自动结束"反而要他们重新学。
type Case struct {
	node
	Test Expr
	Body []Stmt
}

// Break 是 break（只用于循环和 switch）。
type Break struct{ node }

// Continue 是 continue（只用于循环）。
type Continue struct{ node }

// Return 是 return。X 为 nil 表示 `return;`。
type Return struct {
	node
	X Expr
}

// Program 是一个脚本的顶层：一串语句。
type Program struct {
	node
	Body []Stmt
}

// ---- 形状打印（测试与 -parse 调试用） ----

// Sexpr 把语法树打成 S 表达式，例如 `1+2*3` → `(+ 1 (* 2 3))`。
//
// 为什么用这个而不是直接比结构体：测试里 `(+ 1 (* 2 3))` 一眼能看出优先级对不对，
// 而 &Binary{Op:"+", L:&NumberLit{1}, R:&Binary{...}} 要读三层才明白说的是什么。
// 语法分析的验收标准本来写的就是「形状正确」。
func Sexpr(n Node) string {
	var b strings.Builder
	writeSexpr(&b, n)
	return b.String()
}

func writeSexpr(b *strings.Builder, n Node) {
	switch x := n.(type) {
	case nil:
		b.WriteString("nil")
	case *Program:
		b.WriteString("(program")
		for _, s := range x.Body {
			b.WriteString(" ")
			writeSexpr(b, s)
		}
		b.WriteString(")")
	case *NullLit:
		b.WriteString("null")
	case *BoolLit:
		if x.Val {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case *NumberLit:
		b.WriteString(FormatNumber(x.Val))
	case *StringLit:
		b.WriteString(strconv.Quote(x.Val))
	case *TemplateLit:
		b.WriteString("(template")
		for _, p := range x.Parts {
			b.WriteString(" ")
			writeSexpr(b, p)
		}
		b.WriteString(")")
	case *Ident:
		b.WriteString(x.Name)
	case *ArrayLit:
		b.WriteString("[")
		for i, e := range x.Elems {
			if i > 0 {
				b.WriteString(" ")
			}
			writeSexpr(b, e)
		}
		b.WriteString("]")
	case *ObjectLit:
		b.WriteString("{")
		for i := range x.Keys {
			if i > 0 {
				b.WriteString(" ")
			}
			if i < len(x.Computed) && x.Computed[i] != nil {
				b.WriteString("[")
				writeSexpr(b, x.Computed[i])
				b.WriteString("]:")
			} else {
				b.WriteString(x.Keys[i])
				b.WriteString(":")
			}
			writeSexpr(b, x.Vals[i])
		}
		b.WriteString("}")
	case *Spread:
		b.WriteString("...")
		writeSexpr(b, x.X)
	case *FuncLit:
		b.WriteString("(fn (")
		b.WriteString(strings.Join(x.Params, " "))
		if x.Rest != "" {
			if len(x.Params) > 0 {
				b.WriteString(" ")
			}
			b.WriteString("..." + x.Rest)
		}
		b.WriteString(") ")
		if x.ExprBody != nil {
			writeSexpr(b, x.ExprBody)
		} else if len(x.Body) == 0 {
			b.WriteString("{}")
		} else {
			b.WriteString("(block")
			for _, s := range x.Body {
				b.WriteString(" ")
				writeSexpr(b, s)
			}
			b.WriteString(")")
		}
		b.WriteString(")")
	case *Unary:
		b.WriteString("(" + x.Op + " ")
		writeSexpr(b, x.X)
		b.WriteString(")")
	case *Update:
		if x.Prefix {
			b.WriteString("(" + x.Op + " ")
			writeSexpr(b, x.X)
			b.WriteString(")")
		} else {
			b.WriteString("(" + x.Op + "_post ")
			writeSexpr(b, x.X)
			b.WriteString(")")
		}
	case *Binary:
		b.WriteString("(" + x.Op + " ")
		writeSexpr(b, x.L)
		b.WriteString(" ")
		writeSexpr(b, x.R)
		b.WriteString(")")
	case *Cond:
		b.WriteString("(?: ")
		writeSexpr(b, x.Test)
		b.WriteString(" ")
		writeSexpr(b, x.Cons)
		b.WriteString(" ")
		writeSexpr(b, x.Alt)
		b.WriteString(")")
	case *Assign:
		b.WriteString("(" + x.Op + " ")
		writeSexpr(b, x.Target)
		b.WriteString(" ")
		writeSexpr(b, x.Value)
		b.WriteString(")")
	case *Call:
		if x.Opt {
			b.WriteString("(?call ")
		} else {
			b.WriteString("(call ")
		}
		writeSexpr(b, x.Callee)
		for _, a := range x.Args {
			b.WriteString(" ")
			writeSexpr(b, a)
		}
		b.WriteString(")")
	case *Member:
		if x.Opt {
			b.WriteString("(?.. ")
		} else {
			b.WriteString("(. ")
		}
		writeSexpr(b, x.Obj)
		b.WriteString(" " + x.Prop + ")")
	case *Index:
		if x.Opt {
			b.WriteString("(?idx ")
		} else {
			b.WriteString("(idx ")
		}
		writeSexpr(b, x.Obj)
		b.WriteString(" ")
		writeSexpr(b, x.Key)
		b.WriteString(")")
	case *Seq:
		b.WriteString("(,")
		for _, e := range x.Exprs {
			b.WriteString(" ")
			writeSexpr(b, e)
		}
		b.WriteString(")")
	case *Empty:
		b.WriteString(";")
	case *ExprStmt:
		writeSexpr(b, x.X)
	case *VarDecl:
		b.WriteString("(" + x.Kind)
		for i, name := range x.Names {
			b.WriteString(" ")
			if x.Inits[i] == nil {
				b.WriteString(name)
				continue
			}
			b.WriteString("(" + name + " ")
			writeSexpr(b, x.Inits[i])
			b.WriteString(")")
		}
		b.WriteString(")")
	case *DestructDecl:
		b.WriteString("(" + x.Kind + " ")
		b.WriteString(x.Pat.String())
		b.WriteString(" ")
		writeSexpr(b, x.Init)
		b.WriteString(")")
	case *Block:
		b.WriteString("(block")
		for _, s := range x.Body {
			b.WriteString(" ")
			writeSexpr(b, s)
		}
		b.WriteString(")")
	case *If:
		b.WriteString("(if ")
		writeSexpr(b, x.Test)
		b.WriteString(" ")
		writeSexpr(b, x.Cons)
		if x.Alt != nil {
			b.WriteString(" ")
			writeSexpr(b, x.Alt)
		}
		b.WriteString(")")
	case *While:
		b.WriteString("(while ")
		writeSexpr(b, x.Test)
		b.WriteString(" ")
		writeSexpr(b, x.Body)
		b.WriteString(")")
	case *For:
		b.WriteString("(for ")
		writeSexpr(b, x.Init)
		b.WriteString(" ")
		writeSexpr(b, x.Test)
		b.WriteString(" ")
		writeSexpr(b, x.Update)
		b.WriteString(" ")
		writeSexpr(b, x.Body)
		b.WriteString(")")
	case *Switch:
		b.WriteString("(switch ")
		writeSexpr(b, x.Disc)
		for _, c := range x.Cases {
			b.WriteString(" (")
			if c.Test == nil {
				b.WriteString("default")
			} else {
				b.WriteString("case ")
				writeSexpr(b, c.Test)
			}
			for _, s := range c.Body {
				b.WriteString(" ")
				writeSexpr(b, s)
			}
			b.WriteString(")")
		}
		b.WriteString(")")
	case *Break:
		b.WriteString("break")
	case *Continue:
		b.WriteString("continue")
	case *Return:
		if x.X == nil {
			b.WriteString("(return)")
		} else {
			b.WriteString("(return ")
			writeSexpr(b, x.X)
			b.WriteString(")")
		}
	default:
		b.WriteString("<?>")
	}
}

// DumpAST 把整段源码解析成语法树并按语句换行打印，给 `godb -parse` 用。
func DumpAST(file, src string) (string, error) {
	prog, err := Parse(file, src)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, s := range prog.Body {
		p := s.Pos()
		b.WriteString(strconv.Itoa(p.Line) + ":" + strconv.Itoa(p.Col) + "  ")
		writeSexpr(&b, s)
		b.WriteString("\n")
	}
	return b.String(), nil
}

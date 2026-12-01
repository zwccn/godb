package gojs

import (
	"errors"
	"strings"
	"testing"
)

// parseSrc 解析源码，返回 S 表达式形状（表达式与语句都能用）。
func parseSrc(t *testing.T, src string) string {
	t.Helper()
	prog, err := Parse("t.js", src)
	if err != nil {
		t.Fatalf("解析失败（%q）: %v", src, err)
	}
	if len(prog.Body) != 1 {
		t.Fatalf("%q 应当解析出 1 条语句，实际 %d 条", src, len(prog.Body))
	}
	return Sexpr(prog.Body[0])
}

// parseErr 断言解析一定失败，返回语法错误。
func parseErr(t *testing.T, src string) *SyntaxError {
	t.Helper()
	_, err := Parse("t.js", src)
	if err == nil {
		t.Fatalf("期望报错，但解析成功（%q）", src)
	}
	var se *SyntaxError
	if !errors.As(err, &se) {
		t.Fatalf("期望 *SyntaxError，实际 %T: %v", err, err)
	}
	return se
}

// ---- 表达式：优先级与结合性（M1-07） ----

func TestParsePrecedence(t *testing.T) {
	cases := []struct{ src, want string }{
		{"1+2*3;", "(+ 1 (* 2 3))"},
		{"(1+2)*3;", "(* (+ 1 2) 3)"},
		{"1-2-3;", "(- (- 1 2) 3)"},          // 左结合
		{"2**3**2;", "(** 2 (** 3 2))"},      // 右结合
		{"1+2-3+4;", "(+ (- (+ 1 2) 3) 4)"},  // 同级左结合
		{"!x && y;", "(&& (! x) y)"},         // 一元紧于 &&
		{"a||b&&c;", "(|| a (&& b c))"},      // && 紧于 ||
		{"a===b||c;", "(|| (=== a b) c)"},    // === 紧于 ||
		{"a<b===c;", "(=== (< a b) c)"},      // 关系紧于判等
		{"a|b&c;", "(| a (& b c))"},          // & 紧于 |
		{"a^b|c;", "(| (^ a b) c)"},
		{"a<<2+1;", "(<< a (+ 2 1))"},        // + 紧于 <<
		{"8>>1>>2;", "(>> (>> 8 1) 2)"},      // 左结合
		{"a&&b&&c;", "(&& (&& a b) c)"},
		{"-a*b;", "(* (- a) b)"},             // 一元紧于 *
		{"a?b:c;", "(?: a b c)"},
		{"a?b:c?d:e;", "(?: a b (?: c d e))"}, // 三元右结合
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}
}

// 常量折叠：-1 直接成为负数，不再是一元运算节点。
//
// 折叠掉的好处是数组下标 -1、负数实参这些常见写法在解释器里不需要特判。
func TestParseUnaryFold(t *testing.T) {
	cases := []struct{ src, want string }{
		{"-1;", "-1"},
		{"+1;", "1"},
		{"- 1.5;", "-1.5"},
		{"-x;", "(- x)"},          // 变量不折
		{"-(1+2);", "(- (+ 1 2))"}, // 非字面量不折
		{"!true;", "(! true)"},
		{"~0;", "(~ 0)"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}
}

func TestParseAssign(t *testing.T) {
	cases := []struct{ src, want string }{
		{"a = 1;", "(= a 1)"},
		{"a = b = 1;", "(= a (= b 1))"},   // 右结合
		{"a += 1;", "(+= a 1)"},
		{"a.b = 1;", "(= (. a b) 1)"},
		{"a[0] = 1;", "(= (idx a 0) 1)"},
		{"a.b.c = 1;", "(= (. (. a b) c) 1)"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}

	// 左边不能是表达式：这类错误在 JS 里报 "Invalid left-hand side"，
	// 我们直接说清楚"左边必须是变量或字段"。
	for _, src := range []string{"1 = 2;", "a + b = 1;", "f() = 1;"} {
		if err := parseErr(t, src); !strings.Contains(err.Msg, "赋值左边必须是变量或字段") {
			t.Errorf("%q 的报错是 %q", src, err.Msg)
		}
	}
}

func TestParseMemberAndCall(t *testing.T) {
	cases := []struct{ src, want string }{
		{"a.b;", "(. a b)"},
		{"a.b.c;", "(. (. a b) c)"},
		{"a[b];", "(idx a b)"},
		{"a[0][1];", "(idx (idx a 0) 1)"},
		{"a.b[c];", "(idx (. a b) c)"},
		{"f();", "(call f)"},
		{"f(1, 2);", "(call f 1 2)"},
		{"f(1,);", "(call f 1)"},          // 尾逗号
		{"a.b[c](d);", "(call (idx (. a b) c) d)"},
		{"f()();", "(call (call f))"},
		{"a.b().c;", "(. (call (. a b)) c)"},
		{"o.default;", "(. o default)"},   // 关键字当属性名是合法的
		{"o.new;", "(. o new)"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}
}

func TestParseLiterals(t *testing.T) {
	cases := []struct{ src, want string }{
		{"null;", "null"},
		{"true;", "true"},
		{"false;", "false"},
		{"0x1f;", "31"},
		{"1e3;", "1000"},
		{`"abc";`, `"abc"`},
		{"[1, 2, 3];", "[1 2 3]"},
		{"[];", "[]"},
		{"[1, 2,];", "[1 2]"},          // 尾逗号
		{"[[1], [2]];", "[[1] [2]]"},
		{"({});", "{}"},
		{`({a: 1});`, "{a:1}"},
		{`({a: 1, "b": 2, 3: 4});`, "{a:1 b:2 3:4}"},
		{`({x});`, "{x:x}"},             // 简写
		{`({x, y});`, "{x:x y:y}"},
		{`({a: {b: 1}});`, "{a:{b:1}}"},
		{`({default: 1});`, "{default:1}"}, // 关键字当键
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}
}

// 箭头函数：gojs 唯一的函数写法，形状要对，各种形态都要认。
func TestParseArrow(t *testing.T) {
	cases := []struct{ src, want string }{
		{"x => x * 2;", "(fn (x) (* x 2))"},
		{"(a, b) => a + b;", "(fn (a b) (+ a b))"},
		{"() => 1;", "(fn () 1)"},
		{"(a) => { return a; };", "(fn (a) (block (return a)))"},
		{"(a, b,) => a;", "(fn (a b) a)"},          // 参数尾逗号
		{"f((a) => a);", "(call f (fn (a) a))"},     // 当实参
		{"x => y => x;", "(fn (x) (fn (y) x))"},     // 柯里化
		{"() => ({a: 1});", "(fn () {a:1})"},        // 返回对象要加括号
		{"(f) => f();", "(fn (f) (call f))"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}

	// 参数位置要记下来：报"参数重复"之类只能靠它
	prog, err := Parse("t.js", "(aaa, bbb) => aaa;")
	if err != nil {
		t.Fatal(err)
	}
	fn := prog.Body[0].(*ExprStmt).X.(*FuncLit)
	if len(fn.ParamPos) != 2 || fn.ParamPos[0].Col != 2 || fn.ParamPos[1].Col != 7 {
		t.Errorf("参数位置 %+v，期望第 2 / 7 列", fn.ParamPos)
	}
}

// 括号里的逗号表达式不能被当成箭头参数、也不能被当成实参。
func TestParseParenVsArrow(t *testing.T) {
	cases := []struct{ src, want string }{
		{"(a, b);", "(, a b)"},           // 逗号表达式
		{"(a);", "a"},                    // 只是括号
		{"f((a, b));", "(call f (, a b))"},
		{"((a) => a)(1);", "(call (fn (a) a) 1)"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}
}

func TestParseTemplate(t *testing.T) {
	cases := []struct{ src, want string }{
		{"`abc`;", `"abc"`},                                  // 无插值 → 退化成字符串
		{"`a${1 + 2}b`;", `(template "a" (+ 1 2) "b")`},
		{"`${x}`;", `(template x)`},
		{"`a${x}`;", `(template "a" x)`},
		{"`${x}b`;", `(template x "b")`},
		{"`${x}${y}`;", `(template x y)`},
		{"`${{a: 1}.a}`;", `(template (. {a:1} a))`},          // 插值里是任意表达式
		{"`${f(1, 2)}`;", `(template (call f 1 2))`},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}

	// 插值里的语法错误要指出来，并带上插值原文
	err := parseErr(t, "`a${1 +}b`;")
	if !strings.Contains(err.Msg, "模板插值") || !strings.Contains(err.Msg, "1 +") {
		t.Errorf("报错是 %q，期望提到模板插值与插值原文", err.Msg)
	}
}

// ---- 语句（M1-08） ----

func TestParseVarDecl(t *testing.T) {
	cases := []struct{ src, want string }{
		{"let a = 1;", "(let (a 1))"},
		{"let a;", "(let a)"},
		{"let a = 1, b = 2;", "(let (a 1) (b 2))"},
		{"let a, b = 2, c;", "(let a (b 2) c)"},
		{"const a = 1;", "(const (a 1))"},
		{"let a = [1];", "(let (a [1]))"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}

	// const 必须给初始值
	if err := parseErr(t, "const a;"); !strings.Contains(err.Msg, "const 声明必须给初始值") {
		t.Errorf("const a; 的报错是 %q", err.Msg)
	}
	if err := parseErr(t, "let 1 = 2;"); !strings.Contains(err.Msg, "一个名字") {
		t.Errorf("let 1 = 2; 的报错是 %q", err.Msg)
	}
}

// 解构：`const [row, err] = db.try(...)` 是 gojs 的错误处理主力写法。
func TestParseDestruct(t *testing.T) {
	cases := []struct{ src, want string }{
		{"const [a, b] = f();", "(const [a b] (call f))"},
		{"const [, b] = f();", "(const [_ b] (call f))"},
		{"const [a] = f();", "(const [a] (call f))"},
		{"const [] = f();", "(const [] (call f))"},
		{"const {id, name} = row;", "(const {id name} row)"},
		{`const {"a-b": v} = row;`, "(const {a-b:v} row)"},
		{"const {id: uid} = row;", "(const {id:uid} row)"},
		{"let [a, b] = f();", "(let [a b] (call f))"},
		// M2-05：rest、默认值、嵌套
		{"const [a, ...rest] = f();", "(const [a ...rest] (call f))"},
		{"const {a, ...rest} = o;", "(const {a ...rest} o)"},
		{"const [a = 1, b = f()] = x;", "(const [a=1 b=(call f)] x)"},
		{"const {a = 1} = o;", "(const {a=1} o)"},
		{"const {a: {b}} = o;", "(const {a:{b}} o)"},
		{"const [[a], {b}] = x;", "(const [[a] {b}] x)"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}

	// rest 必须是最后一项
	for _, src := range []string{"const [...r, a] = f();", "const {...r, a} = o;"} {
		if err := parseErr(t, src); !strings.Contains(err.Msg, "最后一项") {
			t.Errorf("%q 的报错是 %q", src, err.Msg)
		}
	}
	// 没有初始值
	if err := parseErr(t, "const [a];"); !strings.Contains(err.Msg, "必须给初始值") {
		t.Errorf("const [a]; 的报错是 %q", err.Msg)
	}
}

func TestParseIf(t *testing.T) {
	cases := []struct{ src, want string }{
		{"if (a) b();", "(if a (call b))"},
		{"if (a) b(); else c();", "(if a (call b) (call c))"},
		{"if (a) { b(); }", "(if a (block (call b)))"},
		{"if (a) if (b) c(); else d();", "(if a (if b (call c) (call d)))"}, // 悬垂 else 归属内层
		{"if (a) { } else if (b) { }", "(if a (block) (if b (block)))"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}
}

func TestParseLoops(t *testing.T) {
	cases := []struct{ src, want string }{
		{"while (a) b();", "(while a (call b))"},
		{"for (;;) b();", "(for nil nil nil (call b))"},
		{"for (i = 0; i < 3; i++) b();", "(for (= i 0) (< i 3) (++_post i) (call b))"},
		{"for (let i = 0; i < 3; i++) b();", "(for (let (i 0)) (< i 3) (++_post i) (call b))"},
		{"for (const i = 0; ; ) b();", "(for (const (i 0)) nil nil (call b))"},
		{"for (i = 0, j = 9; i < j; i++, j--) { }", "(for (, (= i 0) (= j 9)) (< i j) (, (++_post i) (--_post j)) (block))"},
		{"while (a) { break; }", "(while a (block break))"},
		{"while (a) { continue; }", "(while a (block continue))"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}

	// for...of / for...in：被砍掉的语法，报错要能照做
	for _, src := range []string{
		"for (const x of arr) { }",
		"for (let x of arr) { }",
		"for (x in obj) { }",
	} {
		err := parseErr(t, src)
		if !strings.Contains(err.Msg, "不支持 for...") || !strings.Contains(err.Msg, "下标循环") {
			t.Errorf("%q 的报错是 %q", src, err.Msg)
		}
	}
}

func TestParseSwitch(t *testing.T) {
	got := parseSrc(t, `switch (x) {
	case 1: a(); break;
	case 2:
	case 3: b(); break;
	default: c();
}`)
	want := "(switch x (case 1 (call a) break) (case 2) (case 3 (call b) break) (default (call c)))"
	if got != want {
		t.Errorf("switch → %s\n期望 %s", got, want)
	}

	// case 落在 switch 外面要报清楚
	if err := parseErr(t, "case 1: a();"); !strings.Contains(err.Msg, "只能出现在 switch 里面") {
		t.Errorf("case 在外的报错是 %q", err.Msg)
	}
	if err := parseErr(t, "default: a();"); !strings.Contains(err.Msg, "只能出现在 switch 里面") {
		t.Errorf("default 在外的报错是 %q", err.Msg)
	}
	// switch 里不是 case/default 的内容
	if err := parseErr(t, "switch (x) { a(); }"); !strings.Contains(err.Msg, "case 或 default") {
		t.Errorf("switch 里乱写东西的报错是 %q", err.Msg)
	}
}

func TestParseJump(t *testing.T) {
	cases := []struct{ src, want string }{
		{"return;", "(return)"},
		{"return 1;", "(return 1)"},
		{"return a + b;", "(return (+ a b))"},
		{"break;", "break"},
		{"continue;", "continue"},
		{";", ";"},
		{"{ }", "(block)"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}

	// 不做 ASI，所以 `return` 后换行写值也是同一个语句（与 JS 相反，但更合直觉）
	if got := parseSrc(t, "return\n1;"); got != "(return 1)" {
		t.Errorf("return 换行 → %s，期望 (return 1)", got)
	}

	// 标签不支持
	if err := parseErr(t, "break outer;"); !strings.Contains(err.Msg, "不接标签") {
		t.Errorf("break outer 的报错是 %q", err.Msg)
	}
}

// 强制分号（M1-09）：gojs 不自动补分号，缺了要报在正确的位置。
func TestParseForcedSemicolon(t *testing.T) {
	cases := []string{
		"let a = 1",
		"a()",
		"return 1",
		"a = 1\nb = 2;",
	}
	for _, src := range cases {
		err := parseErr(t, src)
		if !strings.Contains(err.Msg, "缺少分号") {
			t.Errorf("%q 的报错是 %q，期望提到缺少分号", src, err.Msg)
		}
	}

	// 报错位置指向"下一条语句的开头"，也就是让人看到断在哪
	err := parseErr(t, "let a = 1\nlet b = 2;")
	if err.Pos.Line != 2 || err.Pos.Col != 1 {
		t.Errorf("缺少分号报在 %d:%d，期望 2:1", err.Pos.Line, err.Pos.Col)
	}
}

// 被砍掉的关键字：报错必须是「该用什么」，不能是「unexpected」。
func TestParseDisabledKeywords(t *testing.T) {
	cases := []struct{ src, want string }{
		{"var a = 1;", "请用 let 或 const"},
		{"function f() { }", "请写成 const f = (a) => ..."},
		{"a = new Foo();", "没有 new"},
		{"if (this) { }", "没有 this"},
		{"try { }", "不用 try/catch"},
		{"throw 1;", "不用 throw"},
		{"x = typeof y;", "没有 typeof"},
		{"if (a instanceof B) { }", "没有 instanceof"},
		{"x === undefined;", "空值统一用 null"},
		{"class A { }", "没有 class"},
		{"async f();", "不需要 async"},
	}
	for _, c := range cases {
		err := parseErr(t, c.src)
		if !strings.Contains(err.Msg, c.want) {
			t.Errorf("%q 的报错是 %q，期望包含 %q", c.src, err.Msg, c.want)
		}
	}

	// == / != 要指向那个运算符本身，而不是整行
	err := parseErr(t, "if (a == b) { }")
	if !strings.Contains(err.Msg, "请用 ===") {
		t.Errorf("a == b 的报错是 %q", err.Msg)
	}
	if err.Pos.Col != 7 {
		t.Errorf("== 报在 %d 列，期望第 7 列", err.Pos.Col)
	}
}

// 语法错误定位（M1-10）。
func TestParseErrorPosition(t *testing.T) {
	cases := []struct {
		src       string
		line, col int
		msg       string
	}{
		// 递归下降从**最内层**报错：`if (` 里条件还没开始写，所以报的是
		// "期望一个表达式"。位置仍然精确指向输入结束处 —— 那才是用户要看的。
		{"if (", 1, 5, "意外的输入结束，期望 一个表达式"},
		{"if (a {", 1, 7, "期望 \")\""},
		{"let a = ;", 1, 9, "意外的 \";\"，期望 一个表达式"},
		{"f(1, ", 1, 6, "调用没有闭合，缺 )"},
		{"[1, 2", 1, 6, "意外的输入结束，期望 \"]\""},
		{"a.", 1, 3, "意外的输入结束，期望 属性名"},
	}
	for _, c := range cases {
		err := parseErr(t, c.src)
		if err.Pos.Line != c.line || err.Pos.Col != c.col {
			t.Errorf("%q 报在 %d:%d，期望 %d:%d（%s）",
				c.src, err.Pos.Line, err.Pos.Col, c.line, c.col, err.Msg)
		}
		if !strings.Contains(err.Msg, c.msg) {
			t.Errorf("%q 的报错是 %q，期望包含 %q", c.src, err.Msg, c.msg)
		}
	}

	// 条件写完但括号没闭合：这时该说「缺 )」，而不是"缺表达式"
	err := parseErr(t, "if (a { }")
	if !strings.Contains(err.Msg, ")") || strings.Contains(err.Msg, "一个表达式") {
		t.Errorf("if (a { } 的报错是 %q，期望提到缺 )", err.Msg)
	}
}

// M1-06：每个节点都要带位置。
func TestParseNodePositions(t *testing.T) {
	src := `let a = 1;
if (a) { b(); }
for (let i = 0; i < 2; i++) { }
while (a) { }
switch (a) { case 1: break; }
const f = (x) => x + 1;
a = f(2);
return a;`
	prog, err := Parse("t.js", src)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}

	// 逐条语句检查"节点位置 = 该语句的关键 token 位置"
	wants := []struct {
		line, col int
		what      string
	}{
		{1, 1, "let a = 1"},
		{2, 1, "if"},
		{3, 1, "for"},
		{4, 1, "while"},
		{5, 1, "switch"},
		{6, 1, "const f"},
		{7, 1, "a = f(2)"},
		{8, 1, "return"},
	}
	if len(prog.Body) != len(wants) {
		t.Fatalf("解析出 %d 条语句，期望 %d 条", len(prog.Body), len(wants))
	}
	for i, w := range wants {
		p := prog.Body[i].Pos()
		if p.Line != w.line || p.Col != w.col {
			t.Errorf("%s 的位置是 %d:%d，期望 %d:%d", w.what, p.Line, p.Col, w.line, w.col)
		}
		if p.File != "t.js" {
			t.Errorf("%s 的文件名是 %q", w.what, p.File)
		}
	}

	// 子节点的位置：二元运算指向运算符、调用指向左括号、成员指向点
	ifs := prog.Body[1].(*If)
	call := ifs.Cons.(*Block).Body[0].(*ExprStmt).X.(*Call)
	if call.Pos().Col != 11 {
		t.Errorf("调用 b() 的位置是第 %d 列，期望第 11 列（左括号）", call.Pos().Col)
	}
	fn := prog.Body[5].(*VarDecl).Inits[0].(*FuncLit)
	if fn.Pos().Col != 11 {
		t.Errorf("箭头函数的位置是第 %d 列，期望第 11 列", fn.Pos().Col)
	}
	assign := prog.Body[6].(*ExprStmt).X.(*Assign)
	if assign.Pos().Col != 3 {
		t.Errorf("赋值节点指向 %d 列，期望第 3 列（= 的位置）", assign.Pos().Col)
	}
}

// 一段真实脚本要走得通：
// 语法分析最后是要能吃掉手册里那些示例的。
func TestParseRealScript(t *testing.T) {
	src := `// 列表分页
let page = Request.Int("page", 1);
if (page < 1) {
    page = 1;
}

const size = 20;
const offset = (page - 1) * size;

const rows = db.query(
    "select id, name from sys_user order by id limit ? offset ?",
    size, offset
);
const total = db.one("select count(*) as n from sys_user").n;

Response.Json({
    page: page,
    total: total,
    rows: rows
});
`
	prog, err := Parse("api/user.js", src)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(prog.Body) != 7 {
		t.Fatalf("解析出 %d 条语句，期望 7 条", len(prog.Body))
	}
	// 最后一条是 Response.Json({...})，检查对象真的被解出来
	last := prog.Body[6].(*ExprStmt).X.(*Call)
	obj, ok := last.Args[0].(*ObjectLit)
	if !ok {
		t.Fatalf("Response.Json 的实参不是对象字面量: %T", last.Args[0])
	}
	if strings.Join(obj.Keys, ",") != "page,total,rows" {
		t.Errorf("对象键是 %v", obj.Keys)
	}
}

// DumpAST 是 `godb -parse` 的输出，格式要稳定。
func TestDumpAST(t *testing.T) {
	out, err := DumpAST("demo.js", "let a = 1;\nif (a) { b(); }")
	if err != nil {
		t.Fatalf("dump 失败: %v", err)
	}
	want := "1:1  (let (a 1))\n2:1  (if a (block (call b)))\n"
	if out != want {
		t.Errorf("输出是\n%s\n期望\n%s", out, want)
	}

	if _, err := DumpAST("x.js", "let a = ;"); err == nil {
		t.Error("非法源码应当报错")
	}
}

// 解析器不能因为一个错就崩：把它能想到的破输入都喂一遍。
func TestParseNeverPanics(t *testing.T) {
	inputs := []string{
		"", ";", "{", "}", "(", ")", "[", "]", "let", "let a", "if", "if (",
		"for", "for (", "for (;;", "while", "switch", "switch (x) {",
		"case", "return", "=>", "(=>)", "a?", "a ? b", "a ? b :", `"`, "`",
		"1 +", "a =", "const", "const [", "const {", "f(", "a.", "({",
		"({a", "({a:", "({a:1", "`${", "`${}`", "0x", "1e", "let a = [1,",
		"((((((((((", "}}}}}}}}}}",
	}
	for _, src := range inputs {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("解析 %q 时 panic: %v", src, r)
				}
			}()
			_, _ = Parse("t.js", src)
		}()
	}
}

// 括号不配对时不能"吃到天边"：matchParen 找不到就返回 -1，不能越界。
func TestParseUnbalancedParen(t *testing.T) {
	for _, src := range []string{"((a) => 1);", "(((a, b) => a);", "(a, b => c);"} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("解析 %q 时 panic: %v", src, r)
				}
			}()
			if _, err := Parse("t.js", src); err == nil {
				t.Logf("%q 解析成功（可能合法）", src)
			}
		}()
	}
}

// 模板插值的切分：`${}` 里可能包含字符串里的 }、嵌套的花括号、转义引号。
// 这些是 splitInterp 的边界，切错了表现是"插值被截断"或"模板没闭合"。
func TestParseTemplateSplit(t *testing.T) {
	cases := []struct{ src, want string }{
		// 字符串里的 } 不是插值的结尾
		{"`${ \"}\" }`;", `(template "}")`},
		// 转义引号后面的 } 也不算
		{"`${ \"a\\\"}\" }`;", `(template "a\"}")`},
		// 嵌套对象字面量
		{"`${ {a: {b: 1}} }`;", `(template {a:{b:1}})`},
		// 三元 + 对象
		{"`${ a ? 1 : 2 }`;", `(template (?: a 1 2))`},
		// 多个插值夹着文本
		{"`a${1}b${2}c`;", `(template "a" 1 "b" 2 "c")`},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}

	// 模板没闭合（连反引号都没收）
	if err := parseErr(t, "let s = `abc;"); !strings.Contains(err.Msg, "模板字符串没有闭合") {
		t.Errorf("未闭合模板的报错是 %q", err.Msg)
	}
}

// splitInterp 是模板插值的切分器，单独测它的边界：
// 从 Parse 走过去的话，出错路径很难构造（词法层已经配过对了）。
func TestSplitInterp(t *testing.T) {
	cases := []struct {
		raw   string
		start int
		body  string
		end   int
	}{
		{"a}b", 0, "a", 2},                    // 简单的
		{`"}"}`, 0, `"}"`, 4},                 // 字符串里的 } 不算
		{`"a\"}"}`, 0, `"a\"}"`, 7},            // 转义引号后面的 } 也不算
		{"{a:1}}", 0, "{a:1}", 6},             // 嵌套花括号
		{"  x  }tail", 0, "  x  ", 6},         // 前后空白保留
	}
	for _, c := range cases {
		end, body, err := splitInterp(c.raw, c.start)
		if err != nil {
			t.Errorf("splitInterp(%q) 报错: %v", c.raw, err)
			continue
		}
		if body != c.body || end != c.end {
			t.Errorf("splitInterp(%q) = (%d, %q)，期望 (%d, %q)", c.raw, end, body, c.end, c.body)
		}
	}

	// 没有闭合的 } —— 只有词法层切断时才会走到，但必须报错而不是越界
	if _, _, err := splitInterp("abc", 0); err == nil {
		t.Error("没有 } 时应当报错")
	}
}

// 一段脚本里的所有节点都必须有位置：拿不到位置，报错就只能说"某处出错了"。
//
// 这里用反射式遍历代替手写 visitor —— 手写的漏一个类型就悄悄不检查了。
func TestAllNodesHavePos(t *testing.T) {
	src := `let a = 1, b;
a += 2;
if (a > 1) { a = 0; } else { a = 1; }
while (a < 3) { a++; }
for (let i = 0, j = 2; i < j; i++, j--) { if (i) { continue; } else { break; } }
switch (a) { case 1: a = 2; break; default: a = 3; }
const [x, y] = [1, 2];
const { p, q } = { p: 1, q: 2 };
const f = (m, n) => m > n ? m : n;
const g = () => { return [1, {k: 2}, "s", null, true]; };
a = f(1, 2) + g()[0];
a = a ** 2 % 3;
a = !a || ~a & a ^ a | a << 1 >> 1 >>> 1;
a = a === 1 && a !== 2;
a = a ? a : a;
let t = ` + "`v=${a}`" + `;
return t;`

	prog, err := Parse("t.js", src)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	var checked int
	var walk func(n Node)
	walk = func(n Node) {
		if n == nil {
			return
		}
		checked++
		if !n.Pos().Valid() {
			t.Fatalf("节点 %T 没有位置（在 %d 个已检查节点处）", n, checked)
		}
		if n.Pos().File != "t.js" {
			t.Fatalf("节点 %T 的文件名是 %q", n, n.Pos().File)
		}
		switch x := n.(type) {
		case *Program:
			for _, s := range x.Body {
				walk(s)
			}
		case *Block:
			for _, s := range x.Body {
				walk(s)
			}
		case *ExprStmt:
			walk(x.X)
		case *VarDecl:
			for _, e := range x.Inits {
				walk(e)
			}
		case *DestructDecl:
			walk(x.Init)
		case *If:
			walk(x.Test)
			walk(x.Cons)
			walk(x.Alt)
		case *While:
			walk(x.Test)
			walk(x.Body)
		case *For:
			walk(x.Init)
			walk(x.Test)
			walk(x.Update)
			walk(x.Body)
		case *Switch:
			walk(x.Disc)
			for _, c := range x.Cases {
				walk(c)
			}
		case *Case:
			walk(x.Test)
			for _, s := range x.Body {
				walk(s)
			}
		case *Return:
			walk(x.X)
		case *Binary:
			walk(x.L)
			walk(x.R)
		case *Unary:
			walk(x.X)
		case *Update:
			walk(x.X)
		case *Cond:
			walk(x.Test)
			walk(x.Cons)
			walk(x.Alt)
		case *Assign:
			walk(x.Target)
			walk(x.Value)
		case *Call:
			walk(x.Callee)
			for _, a := range x.Args {
				walk(a)
			}
		case *Member:
			walk(x.Obj)
		case *Index:
			walk(x.Obj)
			walk(x.Key)
		case *ArrayLit:
			for _, e := range x.Elems {
				walk(e)
			}
		case *ObjectLit:
			for _, e := range x.Vals {
				walk(e)
			}
		case *FuncLit:
			for _, s := range x.Body {
				walk(s)
			}
			walk(x.ExprBody)
		case *TemplateLit:
			for _, p := range x.Parts {
				walk(p)
			}
		case *Seq:
			for _, e := range x.Exprs {
				walk(e)
			}
		// 叶子节点：没有子节点
		case *NullLit, *BoolLit, *NumberLit, *StringLit, *Ident,
			*Break, *Continue, *Empty:
		default:
			t.Fatalf("walker 没有覆盖 %T —— 补上，否则新节点不会被检查", n)
		}
	}
	walk(prog)

	if checked < 60 {
		t.Errorf("只检查到 %d 个节点，脚本可能没被完整解析", checked)
	}
}

// 同一作用域重复声明要报错（JS 是 SyntaxError），不能静默覆盖。
//
// 静默覆盖的后果：改错个变量名，前面那段代码就悄悄失效了，查的时候毫无头绪。
func TestParseDuplicateDecl(t *testing.T) {
	cases := []string{
		"let a = 1; let a = 2;",
		"const a = 1; let a = 2;",
		"{ let a = 1; let a = 2; }",
		"let a = 1; const [a] = [2];",
		"switch (1) { case 1: let a = 1; case 2: let a = 2; }",
	}
	for _, src := range cases {
		err := parseErr(t, src)
		if !strings.Contains(err.Msg, "已经声明过了") {
			t.Errorf("%q 的报错是 %q，期望提到重复声明", src, err.Msg)
		}
	}

	// 不同块可以同名（块级作用域的意义所在）
	ok := []string{
		"{ let a = 1; } { let a = 2; }",
		"let a = 1; { let a = 2; }",
		"for (let i = 0; i < 1; i++) { let i = 5; }",
		"if (true) { let a = 1; } else { let a = 2; }",
	}
	for _, src := range ok {
		if _, err := Parse("t.js", src); err != nil {
			t.Errorf("%q 不该报错: %v", src, err)
		}
	}

	// 报错要指到**第二处**声明
	err := parseErr(t, "let a = 1;\nlet a = 2;")
	if err.Pos.Line != 2 || err.Pos.Col != 5 {
		t.Errorf("重复声明报在 %d:%d，期望 2:5", err.Pos.Line, err.Pos.Col)
	}
}

// ---- M2：可选链、展开、计算属性名 ----

func TestParseOptionalChain(t *testing.T) {
	cases := []struct{ src, want string }{
		{"a?.b;", "(?.. a b)"},
		{"a?.b.c;", "(. (?.. a b) c)"},   // 只有带 ?. 的那一段可选，外层照常
		{"a?.[k];", "(?idx a k)"},
		{"f?.();", "(?call f)"},
		{"a ?? b;", "(?? a b)"},
		{"a?.b ?? 1;", "(?? (?.. a b) 1)"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}
}

func TestParseSpreadAndComputed(t *testing.T) {
	cases := []struct{ src, want string }{
		{"const a = [...b, 1];", "(const (a [...b 1]))"},
		{"f(...xs);", "(call f ...xs)"},
		{"const a = {[k]: 1};", "(const (a {[k]:1}))"},
		{"const f = (...xs) => xs.length;", "(const (f (fn (...xs) (. xs length))))"},
	}
	for _, c := range cases {
		if got := parseSrc(t, c.src); got != c.want {
			t.Errorf("%q → %s，期望 %s", c.src, got, c.want)
		}
	}
}

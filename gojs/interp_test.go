package gojs

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// runJS 执行脚本并返回顶层最后一个表达式的值。
func runJS(t *testing.T, src string) Value {
	t.Helper()
	in := NewInterp()
	v, err := in.RunSource("t.js", src)
	if err != nil {
		t.Fatalf("执行失败（%s）: %v", oneLine(src), err)
	}
	return v
}

// want 执行脚本，断言最后一次表达式的字符串形式。
func want(t *testing.T, src, expected string) {
	t.Helper()
	got := runJS(t, src).String()
	if got != expected {
		t.Errorf("%s => %q，期望 %q", oneLine(src), got, expected)
	}
}

// runErr 执行脚本，断言一定报错并返回错误。
func runErr(t *testing.T, src string) error {
	t.Helper()
	in := NewInterp()
	_, err := in.RunSource("t.js", src)
	if err == nil {
		t.Fatalf("期望报错，但成功执行（%s）", oneLine(src))
	}
	return err
}

// logs 执行脚本并收集 console 输出。
func logs(t *testing.T, src string) []string {
	t.Helper()
	var out []string
	in := NewInterp()
	in.SetLogger(func(level, msg string, pos Pos) { out = append(out, msg) })
	if _, err := in.RunSource("t.js", src); err != nil {
		t.Fatalf("执行失败（%s）: %v", oneLine(src), err)
	}
	return out
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 60 {
		s = s[:60] + "…"
	}
	return s
}

// 很多用例是「跑一段脚本，看日志」，统一成一个 helper。
func wantLogs(t *testing.T, src string, expected ...string) {
	t.Helper()
	got := logs(t, src)
	if len(got) != len(expected) {
		t.Fatalf("%s 输出 %d 行，期望 %d 行：%v", oneLine(src), len(got), len(expected), got)
	}
	for i := range expected {
		if got[i] != expected[i] {
			t.Errorf("%s 第 %d 行 = %q，期望 %q", oneLine(src), i+1, got[i], expected[i])
		}
	}
}

// ---- M1-14 类型转换与运算 ----

func TestEvalArithmetic(t *testing.T) {
	cases := []struct{ src, want string }{
		{"1 + 2", "3"},
		{"1 - 2", "-1"},
		{"2 * 3", "6"},
		{"7 / 2", "3.5"},        // 没有整数除法，和 C 不同
		{"7 % 3", "1"},
		{"2 ** 10", "1024"},
		{"1 + 2 * 3", "7"},
		{"(1 + 2) * 3", "9"},
		{"-5 + 3", "-2"},
		{"1 / 0", "Infinity"},
		{"-1 / 0", "-Infinity"},
		{"0 / 0", "NaN"},
		{"5 % 0", "NaN"},
	}
	for _, c := range cases {
		want(t, c.src+";", c.want)
	}
}

func TestEvalStringConcat(t *testing.T) {
	cases := []struct{ src, want string }{
		{`1 + "2"`, "12"},
		{`"1" + 2`, "12"},
		{`"a" + null`, "anull"},
		{`"a" + true`, "atrue"},
		{`1 + 2 + "3"`, "33"},      // 从左往右：先 3 再拼
		{`"1" + 2 + 3`, "123"},     // 一旦成了字符串，后面都是拼
		{`[1, 2] + ""`, "1,2"},
		{`({}) + ""`, "[object Object]"},
	}
	for _, c := range cases {
		want(t, c.src+";", c.want)
	}
}

func TestEvalTruthiness(t *testing.T) {
	// 假值只有这几个：0、""、null、NaN（没有 undefined）
	falsy := []string{"0", `""`, "null", "NaN", "-0"}
	for _, src := range falsy {
		want(t, "("+src+") ? \"T\" : \"F\";", "F")
	}
	truthy := []string{"1", `"0"`, "[]", "{}", "() => 1", "-1", "Infinity"}
	for _, src := range truthy {
		want(t, "("+src+") ? \"T\" : \"F\";", "T")
	}
}

func TestEvalStrictEqual(t *testing.T) {
	cases := []struct{ src, want string }{
		{`1 === 1`, "true"},
		{`1 === "1"`, "false"},      // 类型不同就是不等
		{`null === null`, "true"},
		{`null === 0`, "false"},
		{`NaN === NaN`, "false"},    // JS 里唯一自己不等于自己的值
		{`"a" === "a"`, "true"},
		{`[1] === [1]`, "false"},    // 比引用，不比内容
		{`1 !== 2`, "true"},
	}
	for _, c := range cases {
		want(t, c.src+";", c.want)
	}

	// 同一个数组/对象比引用
	want(t, `const a = [1]; const b = a; a === b;`, "true")
	want(t, `const o = {}; const p = {}; o === p;`, "false")
}

func TestEvalCompare(t *testing.T) {
	cases := []struct{ src, want string }{
		{`1 < 2`, "true"},
		{`"10" < "9"`, "true"},   // 字符串按字典序，不是按数字
		{`10 < 9`, "false"},
		{`"abc" < "abd"`, "true"},
		{`null <= 0`, "true"},    // null 转数字是 0
		{`3 >= 3`, "true"},
	}
	for _, c := range cases {
		want(t, c.src+";", c.want)
	}
}

func TestEvalLogicalShortCircuit(t *testing.T) {
	// && / || 返回的是**操作数本身**，不是布尔
	cases := []struct{ src, want string }{
		{`0 || 42`, "42"},
		{`"" || "默认"`, "默认"},
		{`1 && 2`, "2"},
		{`0 && 2`, "0"},
		{`null ?? 42`, "42"},
		{`0 ?? 42`, "0"},        // ?? 只看 null，不看假值
		{`"" ?? "x"`, ""},
		{`!0`, "true"},
	}
	for _, c := range cases {
		want(t, c.src+";", c.want)
	}

	// 短路：右边不该被求值（否则会炸）
	wantLogs(t, `
const f = () => { console.log("不该执行"); return 1; };
const a = false && f();
const b = true || f();
console.log("ok");
`, "ok")
}

func TestEvalBitwise(t *testing.T) {
	cases := []struct{ src, want string }{
		{"6 & 3", "2"},
		{"6 | 3", "7"},
		{"6 ^ 3", "5"},
		{"~0", "-1"},
		{"1 << 4", "16"},
		{"-8 >> 1", "-4"},
		{"-8 >>> 28", "15"},  // 逻辑右移把符号位也移
		{"1.9 | 0", "1"},     // 位运算前先截断成 int32
	}
	for _, c := range cases {
		want(t, c.src+";", c.want)
	}
}

func TestEvalUpdate(t *testing.T) {
	wantLogs(t, `
let i = 1;
const a = i++;
const b = ++i;
console.log(a, i, b);
let j = 5;
j--;
console.log(j);
`, "1 3 3", "4")
}

// ---- M1-11 作用域与闭包 ----

func TestScopeBlock(t *testing.T) {
	// 块里的 let 外面看不见
	err := runErr(t, `{ let x = 1; } x;`)
	if !strings.Contains(err.Error(), "x 未定义") {
		t.Errorf("块外访问的报错是 %q", err)
	}

	// 内层可以遮蔽外层
	want(t, `let x = 1; { let x = 2; } x;`, "1")
	wantLogs(t, `let x = 1; { let x = 2; console.log(x); }`, "2")
}

func TestScopeTDZ(t *testing.T) {
	// 暂时性死区：声明之前读不到，报的是"在声明之前使用"，而不是"未定义"
	err := runErr(t, `console.log(x); const x = 1;`)
	if !strings.Contains(err.Error(), "在声明之前使用了 x") {
		t.Errorf("TDZ 的报错是 %q", err)
	}

	// 自带初始化也算：`let x = x` 的右边读的是还没初始化的 x
	err = runErr(t, `let x = x;`)
	if !strings.Contains(err.Error(), "在声明之前使用了 x") {
		t.Errorf("let x = x 的报错是 %q", err)
	}

	// 函数参数不受影响
	want(t, `const f = (x) => x; f(1);`, "1")
}

func TestScopeConst(t *testing.T) {
	err := runErr(t, `const x = 1; x = 2;`)
	if !strings.Contains(err.Error(), "不能给常量 x 重新赋值") {
		t.Errorf("改 const 的报错是 %q", err)
	}

	// const 约束的是绑定，不是内容
	wantLogs(t, `
const o = { a: 1 };
o.a = 2;
console.log(o.a);
`, "2")
}

func TestScopeUndeclared(t *testing.T) {
	// 先赋值再声明：报错，不静默创建全局
	err := runErr(t, `y = 1;`)
	if !strings.Contains(err.Error(), "y 未定义") {
		t.Errorf("未声明赋值的报错是 %q", err)
	}

	// 内置对象不能被整体覆盖
	err = runErr(t, `Math = 1;`)
	if !strings.Contains(err.Error(), "内置对象") {
		t.Errorf("覆盖内置对象的报错是 %q", err)
	}

	// 但可以覆盖自己的变量名
	want(t, `let Math2 = 1; Math2 = 2; Math2;`, "2")
}

func TestClosure(t *testing.T) {
	wantLogs(t, `
const counter = () => {
    let n = 0;
    return () => {
        n = n + 1;
        return n;
    };
};
const c = counter();
c(); c();
console.log(c());
`, "3")

	// 两个闭包互不干扰
	wantLogs(t, `
const counter = () => { let n = 0; return () => { n = n + 1; return n; }; };
const a = counter();
const b = counter();
a(); a();
console.log(a(), b());
`, "3 1")
}

// for 里的 let 是每轮一份：闭包各自记住自己的 i（不是最后都指向 3）。
func TestForLetPerIteration(t *testing.T) {
	wantLogs(t, `
const fns = [];
for (let i = 0; i < 3; i++) { fns.push(() => i); }
console.log(fns[0](), fns[1](), fns[2]());
`, "0 1 2")
}

// ---- M1-13 控制流与调用栈 ----

func TestControlFlow(t *testing.T) {
	wantLogs(t, `
let s = 0;
for (let i = 0; i < 5; i++) {
    if (i === 2) { continue; }
    if (i === 4) { break; }
    s = s + i;
}
console.log(s);
`, "0 + 1 + 3 = 4"[:0]+"4")

	wantLogs(t, `
let n = 0;
while (true) { n = n + 1; if (n >= 3) { break; } }
console.log(n);
`, "3")

	// for 的三段都可以省
	wantLogs(t, `
let i = 0;
for (;;) { i = i + 1; if (i > 2) { break; } }
console.log(i);
`, "3")
}

func TestSwitchFallthrough(t *testing.T) {
	// 不写 break 会贯穿（和 C 一致）
	wantLogs(t, `
let out = "";
switch (2) {
    case 1: out = out + "1";
    case 2: out = out + "2";
    case 3: out = out + "3";
}
console.log(out);
`, "23")

	// 写 break 就停
	wantLogs(t, `
let out = "";
switch (2) {
    case 2: out = out + "2"; break;
    case 3: out = out + "3"; break;
}
console.log(out);
`, "2")

	// default 的两种位置：匹配不上才走
	wantLogs(t, `
const f = (x) => {
    switch (x) { case 1: return "one"; default: return "other"; }
};
console.log(f(1), f(9));
`, "one other")

	// break 在 switch 里只跳出 switch，不影响外层循环
	wantLogs(t, `
let n = 0;
for (let i = 0; i < 3; i++) {
    switch (i) { case 1: break; }
    n = n + 1;
}
console.log(n);
`, "3")
}

func TestReturnFromNested(t *testing.T) {
	wantLogs(t, `
const f = (x) => {
    for (let i = 0; i < 10; i++) {
        if (i === x) { return i * 10; }
    }
    return -1;
};
console.log(f(3), f(99));
`, "30 -1")

	// 没写 return 就是 null
	want(t, `const f = () => { }; f();`, "null")
}

func TestTopLevelBreakRejected(t *testing.T) {
	err := runErr(t, `break;`)
	if !strings.Contains(err.Error(), "只能出现在循环") {
		t.Errorf("顶层 break 的报错是 %q", err)
	}
}

// 递归深度上限：树遍历解释器没有尾调用优化，必须把"栈溢出崩进程"
// 换成"脚本报错、服务继续跑"。
func TestRecursionLimit(t *testing.T) {
	err := runErr(t, `
const f = (n) => f(n + 1);
f(0);
`)
	if !strings.Contains(err.Error(), "调用层级过深") {
		t.Errorf("深递归的报错是 %q", err)
	}

	// 合理深度要能跑完（100 层留了余量）
	want(t, `
const f = (n) => n === 0 ? 0 : f(n - 1) + 1;
f(100);
`, "100")
}

// ---- M1-15 成员访问 ----

func TestMemberAccess(t *testing.T) {
	cases := []struct{ src, want string }{
		{`({}).toString()`, "[object Object]"},
		{`({a: 1}).a`, "1"},
		{`({a: 1}).b`, "null"},          // 不存在就是 null，不报错
		{`({a: 1}).hasOwnProperty("a")`, "true"},
		{`({a: 1}).hasOwnProperty("b")`, "false"},
		{`[1, 2].length`, "2"},
		{`"abc".length`, "3"},
		{`"中文".length`, "2"},           // 按字符算，不按 UTF-16 单元
		{`"abc"[1]`, "b"},
		{`"中文"[0]`, "中"},
		{`[1, 2][5]`, "null"},
		{`({a: {b: 2}}).a.b`, "2"},
		{`[1, [2, 3]][1][0]`, "2"},
	}
	for _, c := range cases {
		want(t, c.src+";", c.want)
	}

	// 读 null 的属性必须报错（而不是给 null）—— 否则 bug 会一路往下传
	err := runErr(t, `const u = null; u.name;`)
	if !strings.Contains(err.Error(), "不能读取 null 的属性") {
		t.Errorf("读 null 属性的报错是 %q", err)
	}

	// 给 null 设属性也报错
	if err := runErr(t, `const u = null; u.name = 1;`); !strings.Contains(err.Error(), "不能给 null") {
		t.Errorf("写 null 属性的报错是 %q", err)
	}
}

func TestMemberAssign(t *testing.T) {
	wantLogs(t, `
const o = { a: 1 };
o.a = 2;
o.b = 3;
o["c"] = 4;
console.log(o.a, o.b, o.c);
`, "2 3 4")

	// 数组按下标写、按 length 截断
	wantLogs(t, `
const a = [1, 2, 3];
a[0] = 9;
a[3] = 4;
console.log(a.join(","), a.length);
a.length = 2;
console.log(a.join(","), a.length);
`, "9,2,3,4 4", "9,2 2")

	// 复合赋值
	wantLogs(t, `
const o = { n: 1 };
o.n += 5;
const a = [10];
a[0] *= 2;
console.log(o.n, a[0]);
`, "6 20")
}

// ---- M1-17 ~ M1-23 内置对象 ----

func TestBuiltinObject(t *testing.T) {
	wantLogs(t, `
const o = { b: 1, a: 2 };
console.log(Object.keys(o).join(","));     // 插入顺序，不是字典序
console.log(Object.values(o).join(","));
console.log(Object.entries(o)[0].join("="));
const t = {};
Object.assign(t, { x: 1 }, { y: 2 });
console.log(Object.keys(t).join(","));
`, "b,a", "1,2", "b=1", "x,y")

	// 空对象也要能处理
	wantLogs(t, `console.log(Object.keys({}).length);`, "0")
}

func TestBuiltinArray(t *testing.T) {
	wantLogs(t, `
const a = [];
console.log(a.push(1, 2), a.length);
console.log(a.pop(), a.join(","));
console.log(a.unshift(0), a.join(","));
console.log(a.shift(), a.join(","));
const b = [3, 1, 2];
console.log(b.indexOf(2), b.indexOf(9));
console.log(b.slice(1).join(","), b.slice(0, 2).join(","), b.slice(-1).join(","));
console.log(b.concat([4, 5]).join(","), b.length);
console.log(b.join());
console.log(Array.isArray(b), Array.isArray("x"));
`, "2 2", "2 1", "2 0,1", "0 1", "2 -1", "1,2 3,1 2", "3,1,2,4,5 3", "3,1,2", "true false")
}

func TestBuiltinString(t *testing.T) {
	wantLogs(t, `
console.log("abc".charAt(1), "abc".charAt(9));
console.log("hello".indexOf("ll"), "hello".indexOf("z"));
console.log("abcdef".substring(1, 3), "abcdef".substring(3, 1));
console.log("Hello".toUpperCase(), "Hello".toLowerCase());
console.log("[" + "  x  ".trim() + "]");
console.log("中文测试".substring(0, 2));
`, "b ", "2 -1", "bc bc", "HELLO hello", "[x]", "中文")
}

func TestBuiltinMath(t *testing.T) {
	wantLogs(t, `
console.log(Math.round(2.5), Math.round(-2.5), Math.round(1.5), Math.round(-1.5));
console.log(Math.floor(2.9), Math.ceil(2.1));
console.log(Math.abs(-3));
console.log(Math.max(1, 5, 3), Math.min(1, 5, 3));
const r = Math.random();
console.log(r >= 0 && r < 1);
`, "3 -2 2 -1", "2 3", "3", "5 1", "true")

	// .5 是向 +∞ 取整，不是"远离零"—— Go 的 math.Round 是后者，
	// 这个差别只有和 node 对比才看得出来（见 tools/gojs_node_cmp.js）。
	want(t, `Math.round(-0.5);`, "0")
}

func TestBuiltinJSON(t *testing.T) {
	// 序列化：保持键的插入顺序（不排序）
	want(t, `JSON.stringify({b: 1, a: 2});`, `{"b":1,"a":2}`)
	want(t, `JSON.stringify([1, "x", true, null]);`, `[1,"x",true,null]`)
	want(t, `JSON.stringify({});`, `{}`)
	want(t, `JSON.stringify([]);`, `[]`)
	// 转义
	want(t, `JSON.stringify("a\"b\nc");`, `"a\"b\nc"`)
	want(t, `JSON.stringify("中文");`, `"中文"`)
	// NaN / Infinity 在 JSON 里是 null（规范要求）
	want(t, `JSON.stringify(NaN);`, `null`)
	want(t, `JSON.stringify(Infinity);`, `null`)

	// 解析：保持顺序，数字是 number
	wantLogs(t, `
const o = JSON.parse("{\"b\":1,\"a\":[2,3]}");
console.log(Object.keys(o).join(","), o.a[1]);
`, "b,a 3")

	// 失败返回 null（没有 try/catch，这是唯一能用的形态）
	want(t, `JSON.parse("{不是 json");`, "null")
	want(t, `JSON.parse("");`, "null")

	// 循环引用要报错并说清楚
	err := runErr(t, `const o = {}; o.self = o; JSON.stringify(o);`)
	if !strings.Contains(err.Error(), "circular") {
		t.Errorf("循环引用的报错是 %q", err)
	}
}

func TestBuiltinGlobals(t *testing.T) {
	cases := []struct{ src, want string }{
		{`Number("12")`, "12"},
		{`Number("12.5")`, "12.5"},
		{`Number("")`, "0"},
		{`Number("x")`, "NaN"},
		{`Number(null)`, "0"},
		{`Number(true)`, "1"},
		{`String(12)`, "12"},
		{`String(null)`, "null"},
		{`String(true)`, "true"},
		{`Array.isArray([])`, "true"},
		{`Array.isArray({})`, "false"},
		{`NaN`, "NaN"},
		{`Infinity`, "Infinity"},
	}
	for _, c := range cases {
		want(t, c.src+";", c.want)
	}
}

// ---- 错误信息与调用栈 ----

func TestRuntimeErrorHasStack(t *testing.T) {
	in := NewInterp()
	_, err := in.RunSource("t.js", `
const inner = () => {
    return null.x;
};
const outer = () => {
    return inner();
};
outer();
`)
	if err == nil {
		t.Fatal("期望报错")
	}
	var re *RuntimeError
	if !errors.As(err, &re) {
		t.Fatalf("期望 *RuntimeError，实际 %T", err)
	}
	// 报错位置指向出问题的那一行
	if re.Pos.Line != 3 {
		t.Errorf("报错在第 %d 行，期望第 3 行", re.Pos.Line)
	}
	// 调用栈要有 inner 和 outer
	names := []string{}
	for _, f := range re.Stack {
		names = append(names, f.Func)
	}
	if !strings.Contains(strings.Join(names, ","), "inner") ||
		!strings.Contains(strings.Join(names, ","), "outer") {
		t.Errorf("调用栈是 %v，期望包含 inner 和 outer", names)
	}
	// Trace 里要有 "at fn (file:line:col)"
	trace := re.Trace()
	if !strings.Contains(trace, "at inner (t.js:") {
		t.Errorf("Trace 里没有 inner 的帧:\n%s", trace)
	}
}

// 语法错误不会被包成运行时错误（它是解析阶段的事）
func TestSyntaxErrorNotWrapped(t *testing.T) {
	in := NewInterp()
	_, err := in.RunSource("t.js", `let = ;`)
	var se *SyntaxError
	if !errors.As(err, &se) {
		t.Fatalf("期望 *SyntaxError，实际 %T: %v", err, err)
	}
}

// 超时：死循环必须被打断，而不是把进程占死。
func TestTimeout(t *testing.T) {
	in := NewInterp()
	in.SetTimeout(40 * time.Millisecond)
	start := time.Now()
	_, err := in.RunSource("t.js", `while (true) { }`)
	elapsed := time.Since(start)

	var te *TimeoutError
	if !errors.As(err, &te) {
		t.Fatalf("期望 *TimeoutError，实际 %T: %v", err, err)
	}
	if elapsed > 2*time.Second {
		t.Errorf("超时用了 %v，说明检查点没起作用", elapsed)
	}

	// 函数里的死循环（不经过 while）也要能被打断
	in2 := NewInterp()
	in2.SetTimeout(40 * time.Millisecond)
	_, err = in2.RunSource("t.js", `const f = (n) => f(n + 1); f(0);`)
	if err == nil {
		t.Error("无限递归应当报错")
	}

	// 正常脚本不该被误杀
	in3 := NewInterp()
	in3.SetTimeout(2 * time.Second)
	if _, err := in3.RunSource("t.js", `let s = 0; for (let i = 0; i < 1000; i++) { s = s + i; } s;`); err != nil {
		t.Errorf("正常脚本被误判超时: %v", err)
	}
}

// ---- 表达式语句只执行一次 ----
//
// 之前 Run 为了拿"最后一个表达式的值"又求值了一遍，症状是 console.log
// 每行输出两次。这条守着它不再回来。
func TestExprStatementRunsOnce(t *testing.T) {
	wantLogs(t, `console.log("x");`, "x")
	wantLogs(t, `
let n = 0;
const bump = () => { n = n + 1; return n; };
bump();
console.log(n);
`, "1")
}

// ---- 解构的执行（M1-08 的语法 + 这里的求值） ----

func TestDestructExec(t *testing.T) {
	wantLogs(t, `
const [a, b] = [1, 2];
console.log(a, b);
const [x, , z] = [1, 2, 3];
console.log(x, z);
const { name, age } = { name: "张伟", age: 42 };
console.log(name, age);
const { id: uid } = { id: 7 };
console.log(uid);
`, "1 2", "1 3", "张伟 42", "7")

	// 源不是数组/对象时给 null，而不是崩 —— `const [a] = maybeNull` 很常见
	wantLogs(t, `
const [a, b] = null;
console.log(a, b);
const { c } = null;
console.log(c);
`, "null null", "null")

	// 解构还能拿到函数返回的数组（这是 db.try 的用法）
	wantLogs(t, `
const pair = () => [1, "错误"];
const [ok, err] = pair();
console.log(ok, err);
`, "1 错误")

	// 解构出来的 const 也是常量
	err := runErr(t, `const [a] = [1]; a = 2;`)
	if !strings.Contains(err.Error(), "不能给常量 a 重新赋值") {
		t.Errorf("改解构常量 的报错是 %q", err)
	}
}

// ---- 数字方法 ----

func TestNumberMethod(t *testing.T) {
	wantLogs(t, `
console.log((1234.5678).toFixed(2), (1).toFixed(0), (1.005).toFixed(2));
console.log((255).toString());
`, "1234.57 1 1.00", "255")

	// 位数越界要报错，而不是给出奇怪的字符串
	if err := runErr(t, `(1).toFixed(-1);`); !strings.Contains(err.Error(), "toFixed") {
		t.Errorf("toFixed(-1) 的报错是 %q", err)
	}
}

// ---- 宿主注入（Web 会把 Request/Response/db 这样塞进来） ----

func TestHostInjection(t *testing.T) {
	in := NewInterp()
	// 模拟宿主：往全局塞一个对象
	resp := NewObject()
	resp.Set("status", Number(0))
	resp.Set("text", nativeMethod("text", func(args []Value) (Value, error) {
		resp.Set("status", Number(200))
		return Null, nil
	}))
	in.Globals().Set("Response", resp)

	if _, err := in.RunSource("t.js", `Response.text("hi");`); err != nil {
		t.Fatalf("执行失败: %v", err)
	}
	if got := resp.Get("status").String(); got != "200" {
		t.Errorf("宿主对象的字段没被改到: status = %s", got)
	}

	// 宿主对象也能被脚本读
	in.Globals().Set("VERSION", String("0.4.0"))
	if _, err := in.RunSource("t.js", `console.log("");`); err != nil {
		t.Fatal(err)
	}
	v, err := in.RunSource("t.js", `VERSION;`)
	if err != nil || v.String() != "0.4.0" {
		t.Errorf("读宿主常量得到 %v, %v", v, err)
	}
}

// ---- 错误信息的可读性 ----

func TestCallNonFunction(t *testing.T) {
	err := runErr(t, `const x = 1; x();`)
	if !strings.Contains(err.Error(), "不是函数") {
		t.Errorf("调用数字的报错是 %q", err)
	}
	// 报错里要看得出是什么类型
	if !strings.Contains(err.Error(), "number") {
		t.Errorf("报错里没有类型信息: %q", err)
	}

	err = runErr(t, `const o = {}; o.nope();`)
	if !strings.Contains(err.Error(), "不是函数") {
		t.Errorf("调用 null 的报错是 %q", err)
	}
}

// console.log 打印对象时用 JSON，而不是 "[object Object]"——
// 日志是给人看数值的，打一个 [object Object] 等于什么都没打。
func TestConsoleFormatsObjects(t *testing.T) {
	wantLogs(t, `console.log({a: 1, b: [2, 3]});`, `{"a":1,"b":[2,3]}`)
	wantLogs(t, `console.log([1, "x", null]);`, `[1,"x",null]`)
	wantLogs(t, `console.log(null, true, 1.5, "s");`, `null true 1.5 s`)
}

// 下标访问的边角：负下标、越界、用字符串键取数组方法。
func TestIndexEdge(t *testing.T) {
	wantLogs(t, `
const a = [1, 2, 3];
console.log(a[-1], a[99]);
console.log(a["push"](4), a.length);
`, "null null", "4 4")

	// 字符串按字符下标，越界给 null
	wantLogs(t, `
console.log("abc"[0], "abc"[-1], "abc"[9]);
`, "a null null")
}

// 用假的 db/Response 跑一遍手册里「列表分页」那种真实接口。
//
// 这条比单个语法点更有价值：它证明语言层能撑起手册承诺的写法（解构、模板字符串、
// 对象字面量、方法链、JSON 输出），宿主只要把 query 和 Json 接上就行。
func TestManualStyleHandler(t *testing.T) {
	in := NewInterp()

	// 假 db：query 返回两行，one 返回一行
	row := func(id float64, name string) *Object {
		o := NewObject()
		o.Set("id", Number(id))
		o.Set("name", String(name))
		return o
	}
	db := NewObject()
	db.Set("query", nativeMethod("query", func(args []Value) (Value, error) {
		// 断言参数确实按位置传进来了
		if len(args) != 3 {
			return Null, errors.New("query 期望 3 个参数")
		}
		return NewArray(row(1, "张伟"), row(2, "李娜")), nil
	}))
	db.Set("one", nativeMethod("one", func(args []Value) (Value, error) {
		return row(2, "李娜"), nil
	}))
	db.Set("try", nativeMethod("try", func(args []Value) (Value, error) {
		// 模拟"写失败"：返回 [null, 错误对象]
		errObj := NewObject()
		errObj.Set("code", String("23505"))
		errObj.Set("text", String("duplicate key"))
		return NewArray(Null, errObj), nil
	}))
	in.Globals().Set("db", db)

	// 假 Request / Response
	req := NewObject()
	q := NewObject()
	q.Set("page", String("2"))
	req.Set("Query", q)
	// Int(name, def)：先看 Query 里的字符串值，解析不出来就用默认值
	req.Set("Int", nativeMethod("Int", func(args []Value) (Value, error) {
		def := Number(1)
		if len(args) > 1 {
			def = Number(toNumber(args[1]))
		}
		raw := q.Get(argString(args, 0))
		if raw.Kind() != KindString {
			return def, nil
		}
		n := toNumber(raw)
		if n != n { // NaN
			return def, nil
		}
		return Number(n), nil
	}))
	in.Globals().Set("Request", req)

	var out []string
	in.SetLogger(func(level, msg string, pos Pos) { out = append(out, msg) })
	resp := NewObject()
	resp.Set("Status", Number(0))
	resp.Set("Body", Null)
	resp.Set("Fail", nativeMethod("Fail", func(args []Value) (Value, error) {
		resp.Set("Status", Number(toNumber(argValue(args, 0))))
		resp.Set("Body", argValue(args, 1))
		return Null, nil
	}))
	resp.Set("Json", nativeMethod("Json", func(args []Value) (Value, error) {
		resp.Set("Status", Number(200))
		resp.Set("Body", argValue(args, 0))
		return Null, nil
	}))
	in.Globals().Set("Response", resp)

	src := `
const page = Request.Int("page", 1);
const size = 20;

const rows = db.query(
    "select id, name from employees order by id limit ? offset ?",
    size, (page - 1) * size
);

const [wrote, err] = db.try("insert into log (msg) values (?)", ` + "`page=${page}`" + `);
if (err !== null) {
    console.log("写日志失败:", err.code);
}

let names = "";
for (let i = 0; i < rows.length; i++) {
    if (i > 0) { names = names + "、"; }
    names = names + rows[i].name;
}

Response.Json({ page: page, total: rows.length, names: names });
`
	if _, err := in.RunSource("api/list.js", src); err != nil {
		t.Fatalf("执行失败: %v", err)
	}

	if got := resp.Get("Status").String(); got != "200" {
		t.Errorf("状态码 = %s，期望 200", got)
	}
	var b strings.Builder
	if err := encodeJSON(&b, resp.Get("Body"), map[interface{}]bool{}); err != nil {
		t.Fatalf("响应体不能序列化: %v", err)
	}
	want := `{"page":2,"total":2,"names":"张伟、李娜"}`
	if b.String() != want {
		t.Errorf("响应体 = %s，期望 %s", b.String(), want)
	}
	// 写失败那条日志要能拿到 SQLSTATE
	if len(out) != 1 || !strings.Contains(out[0], "23505") {
		t.Errorf("日志是 %v，期望提到 23505", out)
	}
}

// 数组高阶方法（手册里承诺了，所以必须有）：回调是脚本函数。
func TestArrayHigherOrder(t *testing.T) {
	wantLogs(t, `
const a = [1, 2, 3, 4];
console.log(a.map((x) => x * 2).join(","));
console.log(a.filter((x) => x % 2 === 0).join(","));
console.log(a.find((x) => x > 2), a.find((x) => x > 9));
console.log(a.findIndex((x) => x > 2), a.findIndex((x) => x > 9));
console.log(a.some((x) => x > 3), a.every((x) => x > 0));
console.log(a.reduce((s, x) => s + x, 0));
console.log(a.reduce((s, x) => s + x));
console.log(a.sort((x, y) => y - x).join(","));
console.log(a.sort((x, y) => x - y).join(","));
let n = 0;
a.forEach((x, i) => { n = n + x + i; });
console.log(n);
`, "2,4,6,8", "2,4", "3 null", "2 -1", "true true", "10", "10", "4,3,2,1", "1,2,3,4", "16")

	// 空数组：有初始值的 reduce 给初始值本身
	wantLogs(t, `console.log([].map((x) => x).length, [].reduce((s, x) => s + x, 0));`, "0 0")

	// 空数组 + 没有初始值：报错（JS 也是 TypeError），而不是给 null 让人以为求和是 0
	if err := runErr(t, `[].reduce((s, x) => s + x);`); !strings.Contains(err.Error(), "初始值") {
		t.Errorf("空数组 reduce 的报错是 %q", err)
	}
}

// sort 不给比较函数要报错：JS 默认按字符串序，[10, 9] 排出来还是 [10, 9]，
// 这是最经典的坑，宁可报错也不让人写出"看着排了其实没排"的代码。
func TestSortRequiresComparator(t *testing.T) {
	err := runErr(t, `[2, 1].sort();`)
	if !strings.Contains(err.Error(), "比较函数") {
		t.Errorf("sort 无比较函数的报错是 %q", err)
	}
}

// 回调里的错误要能传出来（不能吞掉变成静默的 null）
func TestCallbackErrorPropagates(t *testing.T) {
	err := runErr(t, `[1].map(() => null.x);`)
	if !strings.Contains(err.Error(), "不能读取 null") {
		t.Errorf("回调错误的报错是 %q", err)
	}
}

// ---- M2-05：解构的 rest / 默认值 / 嵌套 ----

func TestDestructAdvanced(t *testing.T) {
	// rest：数组剩下的收进数组，对象剩下的收进新对象
	wantLogs(t, `
const [a, ...rest] = [1, 2, 3, 4];
console.log(a, JSON.stringify(rest));
const { id, ...others } = { id: 7, name: "张三", age: 30 };
console.log(id, JSON.stringify(others));
`, "1 [2,3,4]", `7 {"name":"张三","age":30}`)

	// 默认值：只在取到 null 时生效，0 和 "" 都不算空
	wantLogs(t, `
const [x = 10, y = 20] = [1];
console.log(x, y);
const { p = 1, q = 2 } = { p: 0 };
console.log(p, q);
const [m = 5] = [null];
console.log(m);
`, "1 20", "0 2", "5")

	// 嵌套：两层一起解
	wantLogs(t, `
const { user: { name, tags: [first] } } = { user: { name: "李四", tags: ["vip", "new"] } };
console.log(name, first);
const [[a, b], [c]] = [[1, 2], [3]];
console.log(a, b, c);
`, "李四 vip", "1 2 3")

	// rest 拿到空数组而不是 null
	wantLogs(t, `
const [a, ...rest] = [1];
console.log(rest.length, Array.isArray(rest));
const {...all} = { k: 1 };
console.log(JSON.stringify(all));
`, "0 true", `{"k":1}`)

	// 默认值里可以引用外层变量
	wantLogs(t, `
const def = 99;
const [v = def] = [];
console.log(v);
`, "99")
}

// ---- M2-06：可选链与空值合并 ----

func TestOptionalChain(t *testing.T) {
	wantLogs(t, `
const a = null;
console.log(a?.b);
console.log(a?.b.c.d);
console.log(a?.[0]);
console.log(a?.());
`, "null", "null", "null", "null")

	// 非空时照常取值
	wantLogs(t, `
const o = { user: { name: "张三" } };
console.log(o?.user?.name);
console.log(o?.missing?.name);
console.log(o?.["user"]?.name);
`, "张三", "null", "张三")

	// 函数可选调用：f?.() 在 f 为 null 时不报错
	wantLogs(t, `
let f = null;
console.log(f?.());
f = (x) => x * 2;
console.log(f?.(21));
`, "null", "42")

	// ??：只有 null 才取右边，0 和 "" 都保留
	wantLogs(t, `
console.log(0 ?? 1, "" ?? "x", null ?? "默认值", false ?? true);
`, `0  默认值 false`)

	// 短路后不再求值右边（否则会崩）
	wantLogs(t, `
const o = null;
console.log(o?.f().x);
`, "null")

	// 可选链不能当赋值目标
	err := runErr(t, `const o = null; o?.x = 1;`)
	if !strings.Contains(err.Error(), "可选链") {
		t.Errorf("可选链赋值 的报错是 %q", err)
	}
}

// ---- M2-07：展开运算符 ----

func TestSpread(t *testing.T) {
	wantLogs(t, `
const a = [1, 2];
const b = [...a, 3, ...[4, 5]];
console.log(JSON.stringify(b));
console.log(Math.max(...b));
`, "[1,2,3,4,5]", "5")

	// rest 参数：多出来的实参收成数组
	wantLogs(t, `
const sum = (...xs) => xs.reduce((acc, x) => acc + x, 0);
console.log(sum(1, 2, 3), sum());
const head = (first, ...rest) => first + "/" + rest.join(",");
console.log(head(1, 2, 3));
`, "6 0", "1/2,3")

	// 字符串可展开成字符
	wantLogs(t, `
console.log(JSON.stringify([..."abc"]));
`, `["a","b","c"]`)

	// 不能展开的对象要报错，而不是悄悄变成空
	err := runErr(t, `const x = {...[1]};`)
	if !strings.Contains(err.Error(), "...") {
		t.Errorf("对象展开 的报错是 %q", err)
	}
}

// ---- M2-08：计算属性名 ----

func TestComputedKey(t *testing.T) {
	wantLogs(t, `
const k = "name";
const o = { [k]: "张三", ["a" + "ge"]: 30, static: 1 };
console.log(JSON.stringify(o));
`, `{"name":"张三","age":30,"static":1}`)

	wantLogs(t, `
const i = 2;
console.log(JSON.stringify({ [i]: i * 10 }));
`, `{"2":20}`)
}

// ---- M2-13 / M2-14：数组与字符串方法补齐 ----

func TestArrayMethodsExtra(t *testing.T) {
	// reverse 是就地改
	wantLogs(t, `
const a = [1, 2, 3];
const b = a.reverse();
console.log(JSON.stringify(a), JSON.stringify(b), a === b);
`, "[3,2,1] [3,2,1] true")

	// splice：删 + 插，返回被删的
	wantLogs(t, `
const a = [1, 2, 3, 4, 5];
const gone = a.splice(1, 2, "x", "y", "z");
console.log(JSON.stringify(gone));
console.log(JSON.stringify(a));
const b = [1, 2, 3];
b.splice(-1);
console.log(JSON.stringify(b));
`, `[2,3]`, `[1,"x","y","z",4,5]`, "[1,2]")

	// flat：按深度展开
	wantLogs(t, `
console.log(JSON.stringify([1, [2, [3, [4]]]].flat()));
console.log(JSON.stringify([1, [2, [3, [4]]]].flat(2)));
console.log(JSON.stringify([1, [2, [3, [4]]]].flat(99)));
`, "[1,2,[3,[4]]]", "[1,2,3,[4]]", "[1,2,3,4]")
}

func TestStringMethodsExtra(t *testing.T) {
	wantLogs(t, `
console.log("a-b-c".split("-").join("/"));
console.log(JSON.stringify("".split("-")));
console.log(JSON.stringify("中文".split("")));
`, "a/b/c", `[""]`, `["中","文"]`)

	wantLogs(t, `
console.log("aXbXc".replace("X", "-"));
console.log("aXbXc".replaceAll("X", "-"));
console.log("abc".includes("b"), "abc".startsWith("a"), "abc".endsWith("c"));
`, "a-bXc", "a-b-c", "true true true")

	wantLogs(t, `
console.log("5".padStart(3, "0"), "5".padEnd(3, "-"), "abcdef".padStart(3, "0"));
console.log("ab".repeat(3), "abc".slice(1), "abc".slice(-2), "abc".slice(2, 1));
`, "005 5-- abcdef", "ababab bc bc ")

	// slice 的负下标与 substring 不同：顺序反了给空串，不交换
	wantLogs(t, `
console.log("[" + "abc".substring(2, 1) + "]", "[" + "abc".slice(2, 1) + "]");
`, "[b] []")
}

// includes 与 indexOf 的唯一差别：NaN 算相等（这条会咬人，单独立个用例）
func TestArrayIncludes(t *testing.T) {
	wantLogs(t, `
const a = [1, 2, 3];
console.log(a.includes(2), a.includes(9), [NaN].includes(NaN), [NaN].indexOf(NaN));
console.log(["a", "b"].includes("b", 2), a.includes(3, -1));
`, "true false true -1", "false true")
	wantLogs(t, `console.log([1, 2].toString());`, "1,2")
}

// 终止信号要能穿透函数、循环与回调 —— 否则 Response.End 只对顶层有效
func TestTerminateSignal(t *testing.T) {
	in := NewInterp()
	in.Globals().Set("stop", NewNative("stop", func([]Value) (Value, error) {
		return Null, ErrTerminate
	}))

	// 在回调里调用：map 只处理到第一个元素，整个脚本正常结束
	v, err := in.RunSource("t.js", `
const seen = [];
[1, 2, 3].forEach((x) => {
    seen.push(x);
    if (x === 2) { stop(); }
});
seen.length;
`)
	if err != nil {
		t.Fatalf("终止信号被当成错误了: %v", err)
	}
	if v != Null {
		t.Errorf("脚本应停在 stop() 处（后面的表达式不执行），实际得到 %v", v)
	}

	// 在深层函数里调用：不报错、把已有的响应交出去
	if _, err := in.RunSource("t2.js", `
const deep = (n) => {
    if (n === 0) { stop(); }
    return deep(n - 1);
};
deep(5);
`); err != nil {
		t.Errorf("深递归里终止出错: %v", err)
	}

	// 终止之后 finally 之类不存在（没有 try/catch），但循环要彻底退出
	if _, err := in.RunSource("t3.js", `
for (let i = 0; i < 100000; i++) {
    if (i === 3) { stop(); }
}
`); err != nil {
		t.Errorf("循环里终止出错: %v", err)
	}
}

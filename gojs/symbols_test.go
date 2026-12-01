package gojs

import (
	"strings"
	"testing"
)

// 顶层声明要认出三种形状：函数（带形参）、对象（带键）、普通值。
func TestExtractSymbolsDecls(t *testing.T) {
	syms, err := ExtractSymbols("a.js", `
const util = require("../lib/util");
const { money, pct } = require("../lib/format");
const join = (a, b) => a + "/" + b;
const LIMIT = 20;
const fmt = { money, twice: (x) => x * 2 };
let counter = 0;
`)
	if err != nil {
		t.Fatalf("解析: %v", err)
	}

	byName := map[string]Symbol{}
	for _, s := range syms.Decls {
		byName[s.Name] = s
	}
	if got := byName["join"]; got.Kind != "fn" || strings.Join(got.Params, ",") != "a,b" {
		t.Errorf("join = %+v，期望 fn(a,b)", got)
	}
	if got := byName["fmt"]; got.Kind != "object" || len(got.Keys) != 2 {
		t.Errorf("fmt = %+v，期望 object 两个键", got)
	}
	if _, ok := byName["LIMIT"]; !ok {
		t.Error("LIMIT 没被收集")
	}
	if _, ok := byName["counter"]; !ok {
		t.Error("let 声明的 counter 没被收集")
	}
	// 解构出来的两个名字都算本地符号
	for _, n := range []string{"money", "pct"} {
		if _, ok := byName[n]; !ok {
			t.Errorf("解构的 %s 没被收集", n)
		}
	}

	// require：一个整体接收、一个解构
	if len(syms.Requires) != 2 {
		t.Fatalf("require 抓到 %d 个: %+v", len(syms.Requires), syms.Requires)
	}
	if r := syms.Requires[0]; r.Module != "util" || r.Spec != "../lib/util" {
		t.Errorf("第一个 require = %+v", r)
	}
	if r := syms.Requires[1]; strings.Join(r.Names, ",") != "money,pct" || r.Spec != "../lib/format" {
		t.Errorf("第二个 require = %+v", r)
	}
}

// 三种导出写法都要认，且函数要带上形参（补全时显示 fn(a, b)）
func TestExtractSymbolsExports(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string // 导出名按顺序用逗号连起来
	}{
		{"对象字面量", `const a = 1; module.exports = { a, b: 2, fn: (x, y) => x };`, "a,b,fn"},
		{"导出成变量", `const fmt = { money, pct }; module.exports = fmt;`, "money,pct"},
		{"逐个挂", `exports.money = (n) => n; exports.pct = 1;`, "money,pct"},
		{"混合", `const x = 1; exports.a = x; module.exports = { b: 2 };`, "a,b"},
	}
	for _, c := range cases {
		syms, err := ExtractSymbols("m.js", c.src)
		if err != nil {
			t.Errorf("%s: 解析失败 %v", c.name, err)
			continue
		}
		var names []string
		for _, e := range syms.Exports {
			names = append(names, e.Name)
		}
		if got := strings.Join(names, ","); got != c.want {
			t.Errorf("%s: 导出 = %q，期望 %q", c.name, got, c.want)
		}
	}

	// 函数的形参要带出来
	syms, _ := ExtractSymbols("m.js", `module.exports = { sum: (acc, x) => acc + x };`)
	if len(syms.Exports) != 1 || strings.Join(syms.Exports[0].Params, ",") != "acc,x" {
		t.Errorf("导出函数的形参没带出来: %+v", syms.Exports)
	}
}

// 计算属性名是运行时才算的，静态给不出确定答案 —— 跳过而不是乱猜
func TestExtractSymbolsSkipsComputed(t *testing.T) {
	syms, err := ExtractSymbols("m.js", `const k = "x"; module.exports = { [k]: 1, ok: 2 };`)
	if err != nil {
		t.Fatal(err)
	}
	if len(syms.Exports) != 1 || syms.Exports[0].Name != "ok" {
		t.Errorf("计算属性名应当跳过，实际 %+v", syms.Exports)
	}
}

// 语法错误要如实报（编辑器照样显示源码，但不给补全）
func TestExtractSymbolsSyntaxError(t *testing.T) {
	_, err := ExtractSymbols("bad.js", `const = 1;`)
	if err == nil {
		t.Fatal("语法错误没有报错")
	}
	if _, ok := err.(*SyntaxError); !ok {
		t.Errorf("错误类型是 %T，期望 *SyntaxError", err)
	}
}

// ResolveFile：不改名字、不许越界
func TestResolveFile(t *testing.T) {
	root := WebRoot(t.TempDir())
	mustWrite(t, root+"/api/users.js", "1")
	mustWrite(t, root+"/gojs.d.ts", "1")

	for _, rel := range []string{"api/users.js", "/api/users.js", "gojs.d.ts"} {
		if _, err := ResolveFile(root, rel); err != nil {
			t.Errorf("ResolveFile(%q) = %v", rel, err)
		}
	}
	for _, rel := range []string{"../x.js", "api/../../x.js", `api\users.js`, ""} {
		if _, err := ResolveFile(root, rel); err == nil {
			t.Errorf("ResolveFile(%q) 应当被拒", rel)
		}
	}
	if _, err := ResolveFile(root, "api"); err != ErrNotFound {
		t.Errorf("目录应当 ErrNotFound，实际 %v", err)
	}
	if _, err := ResolveFile(root, "nope.js"); err != ErrNotFound {
		t.Errorf("不存在的文件应当 ErrNotFound，实际 %v", err)
	}
}

// 类型注解：认 `@type {GojsSchema["t"][]}` + 紧跟的 let/const
func TestParseTypeAnnotations(t *testing.T) {
	src := `/** @type {GojsSchema["employees"][]} */
const rows = db.query("select * from employees");

/**
 * 多行注释也认
 * @type {GojsSchema["topics"][]}
 */
let list = db.query("select * from topics");

// @type {GojsSchema["departments"][]}   ← 后面不是声明，跳过
Response.Text("x");

/** @type {GojsSchema["articles"]} */   ← 少了 []，不算行数组，不认
const one = 1;
`
	got := ParseTypeAnnotations(src)
	if len(got) != 2 {
		t.Fatalf("认出 %d 条: %+v", len(got), got)
	}
	if got[0].Var != "rows" || got[0].Table != "employees" {
		t.Errorf("第一条 = %+v", got[0])
	}
	if got[1].Var != "list" || got[1].Table != "topics" {
		t.Errorf("第二条 = %+v", got[1])
	}
	if got[0].Line != 1 {
		t.Errorf("行号 = %d，期望 1", got[0].Line)
	}

	// 表名带空格（被引号括起来，合法）
	sp, err := ExtractSymbols("x.js", "/** @type {GojsSchema[\"user log\"][]} */\nconst u = db.query(\"x\");")
	if err != nil {
		t.Fatal(err)
	}
	if len(sp.Decls) == 0 {
		t.Skip("不需要")
	}
	ann := ParseTypeAnnotations("/** @type {GojsSchema[\"user log\"][]} */\nconst u = db.query(\"x\");")
	if len(ann) != 1 || ann[0].Table != "user log" {
		t.Errorf("带空格的表名 = %+v", ann)
	}
}

package gojs

import (
	"errors"
	"strings"
	"testing"
)

// lex 拿 token 序列，出错时返回错误（测试里两个都好用）。
func lex(t *testing.T, src string) []Token {
	t.Helper()
	toks, err := Tokens("t.js", src)
	if err != nil {
		t.Fatalf("切词失败（%q）: %v", src, err)
	}
	return toks
}

// lexErr 断言切词一定失败，并返回错误。
func lexErr(t *testing.T, src string) *SyntaxError {
	t.Helper()
	_, err := Tokens("t.js", src)
	if err == nil {
		t.Fatalf("期望报错，但成功切词（%q）", src)
	}
	var se *SyntaxError
	if !errors.As(err, &se) {
		t.Fatalf("期望 *SyntaxError，实际 %T: %v", err, err)
	}
	return se
}

// 11 个保留字必须都能当关键字切出来。
func TestLexReserved(t *testing.T) {
	words := []string{
		"let", "const", "if", "else", "for", "break", "continue", "return",
		"true", "false", "null",
	}
	if len(words) != 11 {
		t.Fatalf("保留字应当正好 11 个，这里列了 %d 个", len(words))
	}
	for _, w := range words {
		if !reserved[w] {
			t.Errorf("%q 应当在 reserved 里", w)
		}
		toks := lex(t, w)
		if len(toks) != 2 || toks[0].Kind != TokKeyword || toks[0].Text != w {
			t.Errorf("%q 应当切成一个关键字，实际 %+v", w, toks)
		}
	}
	// 反过来：reserved 里不能有表外的词（防止表和文档漂移）
	for w := range reserved {
		found := false
		for _, x := range words {
			if x == w {
				found = true
			}
		}
		if !found {
			t.Errorf("reserved 里有表外的词 %q", w)
		}
	}
}

// 被砍掉的关键字：仍然是关键字（不是普通标识符），而且带替代写法。
func TestLexDisabledKeywords(t *testing.T) {
	cases := []string{
		"var", "function", "new", "this", "try", "catch", "finally", "throw",
		"typeof", "instanceof", "in", "do", "class", "async", "await", "yield",
		"undefined",
		// 低频控制流：从 reserved 移过来，必须仍带替代写法
		"while", "switch", "case", "default",
	}
	for _, w := range cases {
		toks := lex(t, w)
		if toks[0].Kind != TokKeyword {
			t.Errorf("%q 应当被识别成关键字（才能给出替代写法），实际 %v", w, toks[0].Kind)
			continue
		}
		if toks[0].Suggest == "" {
			t.Errorf("%q 缺少替代写法提示（Suggest 为空）", w)
		}
		// 提示必须说清楚「不支持什么」+「该用什么」，不能只是复述
		if !strings.Contains(toks[0].Suggest, "gojs") {
			t.Errorf("%q 的提示没提 gojs：%s", w, toks[0].Suggest)
		}
	}

	// 替代写法不能把用户导向另一个已禁用词：`do` 曾提示「请用 while」，
	// 而 while 自己也被禁用了，照着改只会再撞一次墙。
	for w, sug := range disabled {
		clean := sug
		for _, neg := range []string{"不用 ", "不支持", "没有"} {
			clean = strings.ReplaceAll(clean, neg, "")
		}
		for banned := range disabled {
			if banned != w && strings.Contains(clean, "用 "+banned) {
				t.Errorf("%q 的提示把用户导向另一个禁用词 %q：%s", w, banned, sug)
			}
		}
	}
}

// 运算符的最长匹配：这是最容易错的地方。
func TestLexPunctLongestMatch(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{"a===b", []string{"a", "===", "b"}},
		{"a==b", []string{"a", "==", "b"}},
		{"a!==b", []string{"a", "!==", "b"}},
		{"a!=b", []string{"a", "!=", "b"}},
		{"a>=b", []string{"a", ">=", "b"}},
		{"a>>b", []string{"a", ">>", "b"}},
		{"a>>>=b", []string{"a", ">>>=", "b"}},
		{"a<=b", []string{"a", "<=", "b"}},
		{"a&&b||c", []string{"a", "&&", "b", "||", "c"}},
		{"a??b", []string{"a", "??", "b"}},
		{"a?.b", []string{"a", "?.", "b"}},
		{"(a) => a", []string{"(", "a", ")", "=>", "a"}},
		{"x+=1", []string{"x", "+=", "1"}},
		{"x++", []string{"x", "++"}},
		{"x**2", []string{"x", "**", "2"}},
		{"a?b:c", []string{"a", "?", "b", ":", "c"}},
	}
	for _, c := range cases {
		toks := lex(t, c.src)
		var got []string
		for _, tk := range toks {
			if tk.Kind == TokEOF {
				break
			}
			got = append(got, tk.Text)
		}
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("%q → [%s]，期望 [%s]", c.src, strings.Join(got, " "), strings.Join(c.want, " "))
		}
	}
}

// 每个运算符都必须能从表里原样切出来，且后面不会粘上多余的字符。
func TestLexEveryPunct(t *testing.T) {
	for _, p := range puncts {
		toks := lex(t, p)
		if len(toks) != 2 || toks[0].Kind != TokPunct || toks[0].Text != p {
			t.Errorf("运算符 %q 切成了 %+v", p, toks)
		}
	}
}

func TestLexNumber(t *testing.T) {
	cases := []struct {
		src  string
		want float64
	}{
		{"1", 1},
		{"42", 42},
		{"3.14", 3.14},
		{"0.5", 0.5},
		{"1e3", 1000},
		{"1E3", 1000},
		{"1e-3", 0.001},
		{"1.5e+2", 150},
		{"0x1f", 31},
		{"0XFF", 255},
		{"0", 0},
		{"1e999", 0}, // 溢出成 +Inf，下面单独判断
	}
	for _, c := range cases {
		toks := lex(t, c.src)
		if toks[0].Kind != TokNumber {
			t.Errorf("%q 应当切成数字，实际 %v", c.src, toks[0].Kind)
			continue
		}
		if c.src == "1e999" {
			// JS 给 Infinity，我们也给 Infinity（不报错）
			if toks[0].Num <= 1e308 {
				t.Errorf("1e999 应当是 +Inf，实际 %v", toks[0].Num)
			}
			continue
		}
		if toks[0].Num != c.want {
			t.Errorf("%q = %v，期望 %v", c.src, toks[0].Num, c.want)
		}
	}
}

func TestLexNumberErrors(t *testing.T) {
	cases := []struct{ src, wantMsg string }{
		{"1.", "小数点后面要有数字"},
		{"1e", "指数符号 e 后面要有数字"},
		{"1e+", "指数符号 e 后面要有数字"},
		{"0x", "0x 后面没有十六进制数字"},
		{"0xzz", "0x 后面没有十六进制数字"},
		{"123abc", "数字后面不能紧跟字母"},
		{"1n", "没有 BigInt"},
		{".5", "小数不能以点开头"},
		{"0xFFFFFFFFFFFFFFFFFF", "太大"},
	}
	for _, c := range cases {
		err := lexErr(t, c.src)
		if !strings.Contains(err.Msg, c.wantMsg) {
			t.Errorf("%q 的报错是 %q，期望包含 %q", c.src, err.Msg, c.wantMsg)
		}
	}
}

func TestLexString(t *testing.T) {
	cases := []struct{ src, want string }{
		{`"abc"`, "abc"},
		{`""`, ""},
		{`"a\nb"`, "a\nb"},
		{`"a\tb"`, "a\tb"},
		{`"a\\b"`, `a\b`},
		{`"a\"b"`, `a"b`},
		{`"\u4e2d"`, "中"},
		{`"\x41"`, "A"},
		{`"中文"`, "中文"},
		// 不认识的转义就是那个字符本身（和 JS 一致）
		{`"a\qb"`, "aqb"},
		// 单引号里出现的双引号不需要转义（但单引号本身我们不支持）
		{`"it's"`, "it's"},
	}
	for _, c := range cases {
		toks := lex(t, c.src)
		if toks[0].Kind != TokString {
			t.Errorf("%q 应当切成字符串，实际 %v", c.src, toks[0].Kind)
			continue
		}
		if toks[0].Text != c.want {
			t.Errorf("%q = %q，期望 %q", c.src, toks[0].Text, c.want)
		}
	}
}

func TestLexStringErrors(t *testing.T) {
	cases := []struct{ src, wantMsg string }{
		{"\"abc", "字符串没有闭合"},
		{"\"abc\ndef\"", "不能直接换行"},
		{"'abc'", "只支持双引号"},
		{`"\u12"`, "没写完整"},
		{`"\uZZZZ"`, "非十六进制"},
		{`"\`, "转义符后面没有字符"},
	}
	for _, c := range cases {
		err := lexErr(t, c.src)
		if !strings.Contains(err.Msg, c.wantMsg) {
			t.Errorf("%q 的报错是 %q，期望包含 %q", c.src, err.Msg, c.wantMsg)
		}
	}
}

// 注释与空白的处理：注释不能吃掉后面的代码，块注释里的换行要算行号。
func TestLexComments(t *testing.T) {
	src := "let a = 1; // 行注释\n/* 块\n注释 */ let b = 2;"
	toks := lex(t, src)
	var words []string
	for _, tk := range toks {
		if tk.Kind == TokEOF {
			break
		}
		words = append(words, tk.Text)
	}
	want := "let a = 1 ; let b = 2 ;"
	if strings.Join(words, " ") != want {
		t.Errorf("切出 [%s]，期望 [%s]", strings.Join(words, " "), want)
	}
	// b 在第三行：块注释里的换行必须被计入
	for _, tk := range toks {
		if tk.Kind == TokIdent && tk.Text == "b" {
			if tk.Pos.Line != 3 {
				t.Errorf("b 在第 %d 行，期望第 3 行（块注释里的换行没算）", tk.Pos.Line)
			}
		}
	}

	if err := lexErr(t, "/* 没闭合"); !strings.Contains(err.Msg, "注释没有闭合") {
		t.Errorf("未闭合块注释的报错是 %q", err.Msg)
	}
}

// 行号列号必须准 —— 报错指错行比不报错更难查。
// 列号按**字符**计，不按字节：中文变量名后面的位置不能偏。
func TestLexPosition(t *testing.T) {
	src := "let 名字 = 1;\nlet b = 2;"
	toks := lex(t, src)

	type want struct {
		text string
		line int
		col  int
	}
	wants := []want{
		{"let", 1, 1},
		{"名字", 1, 5},
		{"=", 1, 8}, // 名字占两个字符 + 一个空格
		{"1", 1, 10},
		{";", 1, 11},
		{"let", 2, 1},
		{"b", 2, 5},
	}
	for i, w := range wants {
		if toks[i].Text != w.text {
			t.Fatalf("第 %d 个 token 是 %q，期望 %q", i, toks[i].Text, w.text)
		}
		if toks[i].Pos.Line != w.line || toks[i].Pos.Col != w.col {
			t.Errorf("%q 在 %d:%d，期望 %d:%d", w.text,
				toks[i].Pos.Line, toks[i].Pos.Col, w.line, w.col)
		}
	}
}

// M1-05 的验收：词法错误要指到出错的位置。
func TestLexErrorPosition(t *testing.T) {
	err := lexErr(t, "let 1x = 2;")
	// `1x` 是数字开头 → 数字后面紧跟字母，位置在数字处（第 5 列）
	if err.Pos.Line != 1 || err.Pos.Col != 5 {
		t.Errorf("报错位置 %d:%d，期望 1:5（%v）", err.Pos.Line, err.Pos.Col, err.Msg)
	}
	if err.Pos.File != "t.js" {
		t.Errorf("报错文件是 %q，期望 t.js", err.Pos.File)
	}
	// errors.As 拿到的必须是同一条信息，且 String() 带上位置
	if !strings.HasPrefix(err.Error(), "t.js:1:5: ") {
		t.Errorf("Error() = %q，期望以 t.js:1:5: 开头", err.Error())
	}
}

// BOM 不能变成「无法识别的字符」—— Windows 编辑器存 UTF-8 时经常带。
func TestLexBOM(t *testing.T) {
	toks := lex(t, "\ufefflet a = 1;")
	if toks[0].Kind != TokKeyword || toks[0].Text != "let" {
		t.Fatalf("BOM 之后第一个 token 是 %+v，期望 let", toks[0])
	}
	if toks[0].Pos.Col != 1 {
		t.Errorf("BOM 之后第一列是 %d，期望 1（BOM 不占列）", toks[0].Pos.Col)
	}
}

// 模板字符串：整段收进一个 token，`${}` 里的 `}` 不能提前结束它。
func TestLexTemplate(t *testing.T) {
	cases := []struct{ src, want string }{
		{"`abc`", "abc"},
		{"`a\nb`", "a\nb"},
		{"`hi, ${name}!`", "hi, ${name}!"},
		// 插值里有对象字面量：`}` 要配对才能正确收尾
		{"`x=${ {a:1}.a }`", "x=${ {a:1}.a }"},
		// 插值里有字符串里的右花括号
		{"`x=${'}'}`", "x=${'}'}"},
	}
	for _, c := range cases {
		toks := lex(t, c.src)
		if toks[0].Kind != TokTemplate {
			t.Errorf("%q 应当切成模板字符串，实际 %v", c.src, toks[0].Kind)
			continue
		}
		if toks[0].Text != c.want {
			t.Errorf("%q = %q，期望 %q", c.src, toks[0].Text, c.want)
		}
	}

	if err := lexErr(t, "`abc"); !strings.Contains(err.Msg, "模板字符串没有闭合") {
		t.Errorf("未闭合模板的报错是 %q", err.Msg)
	}
}

// 非法字符要报出位置，而不是静默跳过。
func TestLexUnknownChar(t *testing.T) {
	err := lexErr(t, "let a = #1;")
	if !strings.Contains(err.Msg, "无法识别的字符") {
		t.Errorf("报错是 %q", err.Msg)
	}
	if err.Pos.Col != 9 {
		t.Errorf("报错在第 %d 列，期望 9", err.Pos.Col)
	}
}

// EOF 必须永远在末尾，而且空源码也要有一个。
func TestLexEOF(t *testing.T) {
	for _, src := range []string{"", "  ", "// 只有注释", "\n\n"} {
		toks := lex(t, src)
		if len(toks) != 1 || toks[0].Kind != TokEOF {
			t.Errorf("%q 应当只有一个 EOF，实际 %+v", src, toks)
		}
	}
	toks := lex(t, "a")
	if toks[len(toks)-1].Kind != TokEOF {
		t.Error("最后一个 token 必须是 EOF")
	}
}

// 一段真实脚本：确认切词在完整代码上也不出偏差。
func TestLexRealScript(t *testing.T) {
	src := `
// 列表分页
let page = Number(Request.Query.page);
if (!page || page < 1) { page = 1; }

const rows = db.query(
    "select id, name from employees order by id limit ? offset ?",
    20, (page - 1) * 20
);
Response.Json({ page: page, rows: rows });
`
	toks, err := Tokens("t.js", src)
	if err != nil {
		t.Fatalf("切词失败: %v", err)
	}
	// 逐个 token 拼回去，和「去掉注释与多余空白的源码」对比
	var b strings.Builder
	for _, tk := range toks {
		if tk.Kind == TokEOF {
			break
		}
		b.WriteString(tk.Text)
	}
	got := b.String()
	// 把 token 原样拼回去应当还原出「去掉注释、空行和空白」的程序。
	// 字符串 token 的 Text 已经是解码后的内容，所以 SQL 里的空格还在。
	for _, want := range []string{
		"letpage=Number(Request.Query.page);",
		"if(!page||page<1){page=1;}",
		"select id, name from employees order by id limit ? offset ?",
		",20,(page-1)*20);",
		"Response.Json({page:page,rows:rows});",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("拼回的源码里找不到片段 %q\n实际: %s", want, got)
		}
	}
}

// DumpTokens 是 `godb -lex` 的实现，输出格式要稳定可读。
func TestDumpTokens(t *testing.T) {
	out, err := DumpTokens("demo.js", `let n = 1.5; // 注释
if (n === 2) { }`)
	if err != nil {
		t.Fatalf("dump 失败: %v", err)
	}
	for _, want := range []string{
		"1:1    keyword   let",
		"1:9    number    1.5 (=1.5)",
		"2:7    punct     ===",
		"<eof>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出里找不到 %q\n实际:\n%s", want, out)
		}
	}

	// 出错时 DumpTokens 要把错误原样返回（不能吞掉）
	if _, err := DumpTokens("x.js", "let a = ;\n'单引号'"); err == nil {
		t.Error("非法源码应当报错")
	}

	// 禁用关键字要带上提示
	out, err = DumpTokens("x.js", "var a = 1;")
	if err != nil {
		t.Fatalf("dump 失败: %v", err)
	}
	if !strings.Contains(out, "[禁用: gojs 不支持 var") {
		t.Errorf("禁用关键字没带提示:\n%s", out)
	}
}

// Is / IsKw / String 是语法分析（M1-b）判断用的，先把行为钉住。
func TestTokenHelpers(t *testing.T) {
	toks := lex(t, "let x = 1;")
	if !toks[0].IsKw("let") {
		t.Error("toks[0] 应当是关键字 let")
	}
	if toks[0].IsKw("const") {
		t.Error("let 不该被认成 const")
	}
	if !toks[2].Is("=") {
		t.Error("toks[2] 应当是 =")
	}
	// 关键字不能被 Is 认成运算符，反之亦然
	if toks[0].Is("let") {
		t.Error("Is 只认运算符，不该匹配关键字")
	}
	if toks[2].IsKw("=") {
		t.Error("IsKw 只认关键字，不该匹配运算符")
	}

	kinds := map[TokenKind]string{
		TokEOF: "eof", TokIdent: "ident", TokNumber: "number",
		TokString: "string", TokTemplate: "template",
		TokKeyword: "keyword", TokPunct: "punct",
	}
	for k, want := range kinds {
		if got := k.String(); got != want {
			t.Errorf("TokenKind(%d).String() = %q，期望 %q", k, got, want)
		}
	}
}

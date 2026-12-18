package gojs

import (
	"fmt"
	"strings"
)

// TokenKind 是词法单元的种类。
//
// 刻意做得很少：只有「标识符 / 数字 / 字符串 / 关键字 / 运算符」五类加 EOF。
// 不为每个运算符和关键字各开一个常量 —— 那会变成几十个常量，而语法分析里
// 真正要判断的是「这个词是 let 还是 const」，直接比 Text 更直观。
type TokenKind uint8

const (
	// TokEOF 表示源码结束。解析器用它判断「还有没有东西」。
	TokEOF TokenKind = iota
	// TokIdent 是标识符（变量名、属性名、函数名）。
	TokIdent
	// TokNumber 是数字字面量。Text 保留原始写法（报错时原样回显），Num 是值。
	TokNumber
	// TokString 是**已解转义**的字符串内容（`"\u4e2d"` 的 Text 是 `中`）。
	TokString
	// TokTemplate 是反引号字符串的原始内容（未解 ${} 插值）。
	TokTemplate
	// TokKeyword 是保留字，或**禁用关键字**（Suggest 非空，说明该怎么改）。
	TokKeyword
	// TokPunct 是运算符和标点。
	TokPunct
)

func (k TokenKind) String() string {
	switch k {
	case TokEOF:
		return "eof"
	case TokIdent:
		return "ident"
	case TokNumber:
		return "number"
	case TokString:
		return "string"
	case TokTemplate:
		return "template"
	case TokKeyword:
		return "keyword"
	case TokPunct:
		return "punct"
	}
	return "?"
}

// Token 是一个词法单元。
type Token struct {
	Kind TokenKind
	// Text 是这个词的文本：标识符名、关键字、运算符；
	// 字符串是**解转义之后**的内容；数字是**原始写法**（`0x1f` 就是 "0x1f"）。
	Text string
	// Num 只在 Kind == TokNumber 时有意义。
	Num float64
	Pos Pos
	// Suggest 非空说明这是个被砍掉的关键字，值是想让用户改成的写法。
	//
	// 为什么不在词法层直接报错：`obj.this` 这种属性名、或者对象里的键
	// `{ throw: 1 }` 都是合法的，只有出现在「语句/表达式开头」才是用法错误。
	// 位置判断要留给语法分析（M1-b），那里知道上下文。
	Suggest string
}

// Is 报告这个 token 是否是某个运算符/标点。
func (t Token) Is(text string) bool { return t.Kind == TokPunct && t.Text == text }

// IsKw 报告这个 token 是否是某个关键字。
func (t Token) IsKw(word string) bool { return t.Kind == TokKeyword && t.Text == word }

// reserved 是 11 个保留字。
//
// 从 JS 的 40+ 砍到 15 个（C89 是 32 个，Go 是 25 个），目标是「学过 C 的人
// 只新学 let 和 null」。又按实际脚本的使用频率砍掉 while/switch 两个：
// 日常 gojs 脚本几乎用不到，留着只会放大语法面、给 AI 多一条写偏的路。
// const 保留——它是 gojs 事实上的默认声明写法（手册和现存脚本大量在用），
// 砍它伤筋动骨，和精简初衷相悖。
//
//	let const                 C 的变量声明
//	if else for break continue return   全是 C 的
//	true false null           true/false 需要 stdbool.h；null 就是 NULL
//
// 被砍掉的写法见 disabled，那里每个都带替代写法（含 while -> for(;test;)、
// switch -> if/else if 链）。
var reserved = map[string]bool{
	"let": true, "const": true,
	"if": true, "else": true,
	"for": true,
	"break": true, "continue": true, "return": true,
	"true": true, "false": true, "null": true,
}

// disabled 是被砍掉的关键字 → 替代写法。
//
// 这些词仍然会被识别成关键字（而不是普通标识符），但带着一条人话提示。
// 目的是：从网上抄来的 JS 代码撞一次墙就知道该怎么改，而不是收到
// `unexpected identifier` 然后自己猜。
//
// 有一个例外要注意：`undefined` 在 JS 里不是关键字，是全局变量。但
// `x === undefined` 太常见了，值得单独拦一次。
var disabled = map[string]string{
	"var":        "gojs 不支持 var，请用 let 或 const",
	"function":   "gojs 不用 function，请写成 const f = (a) => ...",
	"new":        "gojs 没有 new，对象直接用字面量 { }",
	"this":       "gojs 没有 this，把对象当参数传进去",
	"try":        "gojs 不用 try/catch，失败用返回值判断（先看 err 是不是 null）",
	"catch":      "gojs 不用 try/catch，失败用返回值判断（先看 err 是不是 null）",
	"finally":    "gojs 不用 try/catch，失败用返回值判断（先看 err 是不是 null）",
	"throw":      "gojs 不用 throw，函数返回错误值让调用方判断",
	"typeof":     "gojs 没有 typeof，判断数组用 Array.isArray()",
	"instanceof": "gojs 没有 instanceof，判断数组用 Array.isArray()",
	"in":         "gojs 不支持 in，遍历对象键用 Object.keys(obj)",
	"do":         "gojs 不支持 do...while，用 for (;;) { ...; if (!条件) break; } 代替先执行一次再判断",
	"class":      "gojs 没有 class，对象直接用字面量 { }",
	"async":      "gojs 的调用都是同步的，不需要 async",
	"await":      "gojs 的调用都是同步的，不需要 await",
	"yield":      "gojs 没有生成器",
	"undefined":  "gojs 没有 undefined，空值统一用 null",
	// 低频控制流：日常脚本用不到，改用更基础的同义写法。
	"while":   "gojs 没有 while，用 for (; 条件;) { ... }（for 三段都可以省略）",
	"switch":  "gojs 没有 switch，用 if / else if 链；gojs 本来也不支持贯穿",
	"case":    "gojs 没有 switch/case，用 if / else if 链代替分支",
	"default": "gojs 没有 switch/default，用 if / else if 最后的 else 代替",
}

// puncts 是运算符与标点，**按长度从长到短**排列。
//
// 顺序就是最长匹配规则：`>=` 必须先于 `>` 试，`===` 必须先于 `==`，
// 否则 `a === b` 会被切成 `==` + `=`，报出一堆莫名其妙的错。
var puncts = []string{
	// 4 字符
	">>>=",
	// 3 字符
	"===", "!==", "**=", "<<=", ">>=", ">>>", "...",
	// 2 字符
	"=>", "?.", "??", "&&", "||", "==", "!=", "<=", ">=", "++", "--",
	"+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "<<", ">>", "**",
	// 1 字符
	"+", "-", "*", "/", "%", "<", ">", "!", "~", "&", "|", "^",
	"=", "?", ":", ".", ",", ";", "(", ")", "[", "]", "{", "}",
}

// Tokens 把源码切成 token 序列，末尾一定有一个 TokEOF。
//
// 出错时返回 *SyntaxError，位置精确到行列。
func Tokens(file, src string) ([]Token, error) {
	l := &lexer{src: src, file: file, line: 1, col: 1}
	// UTF-8 BOM：Windows 编辑器保存 UTF-8 时很常见，不去掉会报
	// "unexpected character '\\ufeff'"，而用户看不出文件开头有什么。
	if strings.HasPrefix(l.src, "\ufeff") {
		l.pos = len("\ufeff")
	}

	var out []Token
	for {
		t, err := l.next()
		if err != nil {
			return nil, err
		}
		out = append(out, t)
		if t.Kind == TokEOF {
			return out, nil
		}
	}
}

// DumpTokens 把 token 序列排成一行一行，给 `godb -lex file.js` 和测试看。
//
// 格式：`  3:5  ident      foo`。数字额外带上值，字符串带上引号以便和标识符区分。
func DumpTokens(file, src string) (string, error) {
	toks, err := Tokens(file, src)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, t := range toks {
		if t.Kind == TokEOF {
			b.WriteString(fmt.Sprintf("%4d:%-3d  %-9s <eof>\n", t.Pos.Line, t.Pos.Col, t.Kind))
			break
		}
		text := t.Text
		switch t.Kind {
		case TokString, TokTemplate:
			text = fmt.Sprintf("%q", t.Text)
		case TokNumber:
			text = fmt.Sprintf("%s (=%s)", t.Text, FormatNumber(t.Num))
		}
		b.WriteString(fmt.Sprintf("%4d:%-3d  %-9s %s", t.Pos.Line, t.Pos.Col, t.Kind, text))
		if t.Suggest != "" {
			b.WriteString("  [禁用: " + t.Suggest + "]")
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

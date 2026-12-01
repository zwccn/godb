package gojs

import (
	"fmt"
	"strings"
)

// parser 是递归下降解析器。手里拿的是**完整的 token 切片**（不是流），
// 所以箭头函数判型这种需要任意前瞻的地方不用回溯或"试解析再回滚"：
// 直接数括号找到配对位置、看下一个 token 是不是 `=>` 就行。
type parser struct {
	file string
	toks []Token
	i    int

	// scopes 是解析期的名字表栈，只用来查「同一块里重复声明」。
	//
	// 为什么放在解析期而不是运行期：重复声明是**静态**错误（和 C 一样，
	// 同一个块里不能有两个同名变量），在解析时就能指到第二处声明；
	// 放到运行期要等那一行真的执行到，而且报错位置会指到别处。
	scopes []map[string]bool
}

// Parse 把源码解析成语法树。
//
// 词法错误和语法错误都是 *SyntaxError，位置精确到行列。
func Parse(file, src string) (*Program, error) {
	toks, err := Tokens(file, src)
	if err != nil {
		return nil, err
	}
	p := &parser{file: file, toks: toks}
	return p.parseProgram()
}

// parseExprSource 把一小段源码当**单个表达式**解析（不是语句）。
//
// 模板字符串里的 `${...}` 需要它：`${count}` 是一段表达式，按语句解析会要求
// 末尾写分号 —— 用户显然不会在插值里写 `;`。
func parseExprSource(file, src string) (Expr, error) {
	toks, err := Tokens(file, src)
	if err != nil {
		return nil, err
	}
	p := &parser{file: file, toks: toks}
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if !p.isEOF() {
		return nil, p.unexpected(p.cur(), "插值的结尾")
	}
	return e, nil
}

// ---- token 游标 ----

func (p *parser) pushScope() { p.scopes = append(p.scopes, map[string]bool{}) }

func (p *parser) popScope() {
	if len(p.scopes) > 0 {
		p.scopes = p.scopes[:len(p.scopes)-1]
	}
}

// declareName 登记一个声明，同一个块里重复就报错。
//
// JS 在这里报的是 SyntaxError：`let x = 1; let x = 2;` 不许静默覆盖 ——
// 静默覆盖意味着改错个名字就能悄悄让前面那段代码失效，非常难查。
func (p *parser) declareName(name string, pos Pos) error {
	if len(p.scopes) == 0 {
		return nil
	}
	top := p.scopes[len(p.scopes)-1]
	if top[name] {
		return p.errAt(pos, "%s 在这一块里已经声明过了（同一作用域不能重复声明）", name)
	}
	top[name] = true
	return nil
}

func (p *parser) cur() Token {
	if p.i >= len(p.toks) {
		return p.toks[len(p.toks)-1] // 最后一个一定是 EOF
	}
	return p.toks[p.i]
}

// peek 往后再看 n 个 token（不越界，越界返回 EOF）。
func (p *parser) peek(n int) Token {
	j := p.i + n
	if j >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	return p.toks[j]
}

func (p *parser) adv() Token {
	t := p.cur()
	if p.i < len(p.toks)-1 {
		p.i++
	}
	return t
}

// at 报告当前是否是某个运算符/标点。
func (p *parser) at(text string) bool { return p.cur().Is(text) }

// atKw 报告当前是否是某个关键字。
func (p *parser) atKw(word string) bool { return p.cur().IsKw(word) }

// atIdent 报告当前是否是某个标识符（`of` 这类被砍掉的关键字现在是标识符）。
func (p *parser) atIdent(word string) bool {
	return p.cur().Kind == TokIdent && p.cur().Text == word
}

func (p *parser) isEOF() bool { return p.cur().Kind == TokEOF }

// ---- 错误 ----

func (p *parser) errf(t Token, format string, args ...interface{}) error {
	return &SyntaxError{Pos: t.Pos, Msg: fmt.Sprintf(format, args...)}
}

// errAt 按位置报错（手里只有 Pos、没有完整 token 时用）。
func (p *parser) errAt(pos Pos, format string, args ...interface{}) error {
	return &SyntaxError{Pos: pos, Msg: fmt.Sprintf(format, args...)}
}

// describe 把一个 token 说成人话，用于「意外的 X」里的 X。
//
// 直接用 token 的原始文本不行：`1` 到底是没有分号的那个 1、还是少逗号的那个 1，
// 只有带上类别才分得清。
func describe(t Token) string {
	switch t.Kind {
	case TokEOF:
		return "输入结束"
	case TokIdent:
		return "标识符 " + t.Text
	case TokNumber:
		return "数字 " + t.Text
	case TokString:
		return "字符串 " + fmt.Sprintf("%q", t.Text)
	case TokTemplate:
		return "模板字符串"
	case TokKeyword:
		return "关键字 " + t.Text
	case TokPunct:
		return "\"" + t.Text + "\""
	}
	return "?"
}

// unexpected 统一处理「到这里不对」。
//
// 被砍掉的关键字优先报替代写法 —— 用户照着提示改一行就好了，
// 而「意外的关键字 var」只会让他去搜索 gojs 的文档。
func (p *parser) unexpected(t Token, expecting string) error {
	if t.Suggest != "" {
		return p.errf(t, "%s", t.Suggest)
	}
	if t.Kind == TokEOF {
		return p.errf(t, "意外的输入结束，期望 %s", expecting)
	}
	return p.errf(t, "意外的 %s，期望 %s", describe(t), expecting)
}

// want 要求当前是指定符号并消费掉。
func (p *parser) want(text string) (Token, error) {
	if !p.at(text) {
		return Token{}, p.unexpected(p.cur(), "\""+text+"\"")
	}
	return p.adv(), nil
}

// wantIdent 要求当前是标识符并返回名字。
func (p *parser) wantIdent() (string, error) {
	t := p.cur()
	if t.Kind != TokIdent {
		return "", p.unexpected(t, "一个名字")
	}
	p.adv()
	return t.Text, nil
}

// expectSemi 要求语句结束的 `;`。
//
// gojs **不做自动分号插入**（M1-09）：ASI 是 JS 最出名的坑，`return\n1` 会变成
// `return; 1`。C 程序员本来就会写分号，强制要求既符合直觉，又消掉一整类怪事。
func (p *parser) expectSemi() error {
	if p.at(";") {
		p.adv()
		return nil
	}
	t := p.cur()
	if t.Kind == TokEOF {
		return p.errf(t, "语句末尾缺少分号 ;（gojs 不会自动补）")
	}
	return p.errf(t, "语句末尾缺少分号 ;，这里遇到 %s", describe(t))
}

// ---- 程序与语句 ----

func (p *parser) parseProgram() (*Program, error) {
	prog := &Program{node: node{p.cur().Pos}}
	p.pushScope()
	defer p.popScope()
	for !p.isEOF() {
		s, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		prog.Body = append(prog.Body, s)
	}
	return prog, nil
}

func (p *parser) parseStmt() (Stmt, error) {
	t := p.cur()

	if t.Kind == TokKeyword {
		switch t.Text {
		case "let", "const":
			return p.parseVarDecl()
		case "if":
			return p.parseIf()
		case "while":
			return p.parseWhile()
		case "for":
			return p.parseFor()
		case "switch":
			return p.parseSwitch()
		case "break", "continue":
			return p.parseBreakContinue()
		case "return":
			return p.parseReturn()
		case "case", "default":
			return nil, p.errf(t, "%s 只能出现在 switch 里面", t.Text)
		case "else":
			return nil, p.errf(t, "else 前面没有对应的 if")
		case "true", "false", "null":
			// 落到表达式语句
		default:
			if t.Suggest != "" {
				return nil, p.errf(t, "%s", t.Suggest)
			}
		}
	}

	switch {
	case t.Is("{"):
		return p.parseBlock()
	case t.Is(";"):
		p.adv()
		return &Empty{node: node{t.Pos}}, nil
	}

	// 表达式语句
	start := t.Pos
	x, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectSemi(); err != nil {
		return nil, err
	}
	return &ExprStmt{node: node{start}, X: x}, nil
}

func (p *parser) parseBlock() (Stmt, error) {
	open, err := p.want("{")
	if err != nil {
		return nil, err
	}
	b := &Block{node: node{open.Pos}}
	p.pushScope()
	defer p.popScope()
	for !p.at("}") {
		if p.isEOF() {
			return nil, p.errf(p.cur(), "花括号没有闭合，缺 }")
		}
		s, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		b.Body = append(b.Body, s)
	}
	p.adv() // '}'
	return b, nil
}

// parseVarDecl 解析 let / const，支持 `let a = 1, b, c = 3;`。
func (p *parser) parseVarDecl() (Stmt, error) {
	kw := p.adv() // let / const
	// 解构声明：`const [a, b] = ...` / `const { a, b } = ...`
	if p.at("[") || p.at("{") {
		return p.parseDestruct(kw, true)
	}
	decl := &VarDecl{node: node{kw.Pos}, Kind: kw.Text}

	for {
		nameTok := p.cur()
		name, err := p.wantIdent()
		if err != nil {
			return nil, err
		}
		var init Expr
		if p.at("=") {
			p.adv()
			init, err = p.parseAssign()
			if err != nil {
				return nil, err
			}
		} else if kw.Text == "const" {
			// const 必须有初始值：否则它永远是 null，和 let 没区别，
			// 只会在很久以后发现"这个常量怎么是空的"。
			return nil, p.errf(nameTok, "const 声明必须给初始值，比如 const %s = ...", name)
		}
		if err := p.declareName(name, nameTok.Pos); err != nil {
			return nil, err
		}
		decl.Names = append(decl.Names, name)
		decl.Inits = append(decl.Inits, init)
		if !p.at(",") {
			break
		}
		p.adv()
	}
	if err := p.expectSemi(); err != nil {
		return nil, err
	}
	return decl, nil
}

func (p *parser) parseIf() (Stmt, error) {
	kw := p.adv() // if
	if _, err := p.want("("); err != nil {
		return nil, err
	}
	test, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if _, err := p.want(")"); err != nil {
		return nil, err
	}
	cons, err := p.parseStmt()
	if err != nil {
		return nil, err
	}
	node := &If{node: node{kw.Pos}, Test: test, Cons: cons}
	if p.atKw("else") {
		p.adv()
		alt, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		node.Alt = alt
	}
	return node, nil
}

func (p *parser) parseWhile() (Stmt, error) {
	kw := p.adv()
	if _, err := p.want("("); err != nil {
		return nil, err
	}
	test, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if _, err := p.want(")"); err != nil {
		return nil, err
	}
	body, err := p.parseStmt()
	if err != nil {
		return nil, err
	}
	return &While{node: node{kw.Pos}, Test: test, Body: body}, nil
}

// parseFor 解析 C 风格的 `for (init; test; update)`。
//
// gojs 只有这一种 for。`for...of` / `for...in` 都被砍了，这里负责在撞上它们时
// 给出一句能照做的提示 —— 这是从别处抄代码最常见的第二站（第一站是单引号）。
func (p *parser) parseFor() (Stmt, error) {
	kw := p.adv()
	if _, err := p.want("("); err != nil {
		return nil, err
	}

	st := &For{node: node{kw.Pos}}

	// init：空初始化时**不消费分号** —— 那个分号由下面统一消费。
	// 这里踩过：init 分支自己吃掉一个、下面又要求一个，`for (;;)` 就报
	// 「意外的 )，期望一个表达式」。
	if p.at(";") {
		// 什么都不做
	} else if p.atKw("let") || p.atKw("const") {
		decl, err := p.parseVarDeclNoSemi()
		if err != nil {
			return nil, err
		}
		if err := p.forOfGuard(); err != nil {
			return nil, err
		}
		st.Init = decl
	} else {
		start := p.cur().Pos
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.forOfGuard(); err != nil {
			return nil, err
		}
		st.Init = &ExprStmt{node: node{start}, X: x}
	}
	if !p.at(";") {
		return nil, p.unexpected(p.cur(), "\";\"")
	}
	p.adv()

	// test
	if !p.at(";") {
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		st.Test = x
	}
	if _, err := p.want(";"); err != nil {
		return nil, err
	}

	// update
	if !p.at(")") {
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		st.Update = x
	}
	if _, err := p.want(")"); err != nil {
		return nil, err
	}

	body, err := p.parseStmt()
	if err != nil {
		return nil, err
	}
	st.Body = body
	return st, nil
}

// forOfGuard 在 `for (` 的初始化部分后面检查是不是 for...of / for...in。
//
// `of` 不是关键字（早被砍掉，现在就是个标识符），`in` 是禁用关键字，
// 两者都要单独认。不做这一步的话，报错会是「期望 ;」，用户完全猜不到
// 是"这种 for 我们不支持"。
func (p *parser) forOfGuard() error {
	t := p.cur()
	if p.atIdent("of") || t.IsKw("in") {
		return p.errf(t, "gojs 不支持 for...%s，请写成下标循环 for (let i = 0; i < n; i++)", t.Text)
	}
	return nil
}

// parseDestruct 解析解构声明，kw 已被消费。
//
// 模式的形态见 ast.go 的 Pattern：数组允许空位（`const [, err] = pair`）、
// 对象允许改名（`const { id: userId } = row`）、两者都可以嵌套、
// 都可以有默认值、末尾都可以有 `...rest`。
func (p *parser) parseDestruct(kw Token, semi bool) (Stmt, error) {
	pat, err := p.parsePattern()
	if err != nil {
		return nil, err
	}

	// 没有初始值就没什么可解的 —— 与其留一个"全是 null"的变量，
	// 不如在这里说清楚。
	if !p.at("=") {
		return nil, p.errf(p.cur(), "解构声明必须给初始值，比如 %s %s = ...", kw.Text, pat.String())
	}
	p.adv()
	init, err := p.parseAssign()
	if err != nil {
		return nil, err
	}
	for _, name := range pat.Names() {
		// 报错位置指到 let/const 本身：解构的名字没有单独的 token 位置
		if err := p.declareName(name, kw.Pos); err != nil {
			return nil, err
		}
	}
	d := &DestructDecl{node: node{kw.Pos}, Kind: kw.Text, Pat: pat, Init: init}
	if semi {
		if err := p.expectSemi(); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// parsePattern 解析一个解构模式。
func (p *parser) parsePattern() (*Pattern, error) {
	t := p.cur()
	switch {
	case t.Is("["):
		return p.parseArrayPattern()
	case t.Is("{"):
		return p.parseObjectPattern()
	}
	name, err := p.wantIdent()
	if err != nil {
		return nil, err
	}
	return &Pattern{Kind: PatIdent, Name: name, Pos: t.Pos}, nil
}

// parsePatternElem 解析"模式 + 可选默认值"，用于数组元素与对象取值位。
func (p *parser) parsePatternElem() (*Pattern, error) {
	pat, err := p.parsePattern()
	if err != nil {
		return nil, err
	}
	if p.at("=") {
		p.adv()
		def, err := p.parseAssign()
		if err != nil {
			return nil, err
		}
		pat.Default = def
	}
	return pat, nil
}

func (p *parser) parseArrayPattern() (*Pattern, error) {
	open, _ := p.want("[")
	pat := &Pattern{Kind: PatArray, Pos: open.Pos}
	for !p.at("]") {
		if p.isEOF() {
			return nil, p.errf(p.cur(), "解构没有闭合，缺 ]")
		}
		if p.at(",") { // 空位：跳过这一位
			pat.Elems = append(pat.Elems, nil)
			p.adv()
			continue
		}
		if p.at("...") {
			p.adv()
			rt := p.cur()
			name, err := p.wantIdent()
			if err != nil {
				return nil, err
			}
			pat.Rest = &Pattern{Kind: PatIdent, Name: name, Pos: rt.Pos}
			// `...rest` 必须是最后一个：后面只能跟 `]` 或一个尾逗号
			if p.at(",") {
				p.adv()
			}
			if !p.at("]") {
				return nil, p.errf(p.cur(), "...rest 必须是解构里的最后一项")
			}
			break
		}
		el, err := p.parsePatternElem()
		if err != nil {
			return nil, err
		}
		pat.Elems = append(pat.Elems, el)
		if !p.at(",") {
			break
		}
		p.adv()
	}
	if _, err := p.want("]"); err != nil {
		return nil, err
	}
	return pat, nil
}

func (p *parser) parseObjectPattern() (*Pattern, error) {
	open, _ := p.want("{")
	pat := &Pattern{Kind: PatObject, Pos: open.Pos}
	for !p.at("}") {
		if p.isEOF() {
			return nil, p.errf(p.cur(), "解构没有闭合，缺 }")
		}
		if p.at("...") {
			p.adv()
			rt := p.cur()
			name, err := p.wantIdent()
			if err != nil {
				return nil, err
			}
			pat.Rest = &Pattern{Kind: PatIdent, Name: name, Pos: rt.Pos}
			if p.at(",") {
				p.adv()
			}
			if !p.at("}") {
				return nil, p.errf(p.cur(), "...rest 必须是解构里的最后一项")
			}
			break
		}
		kt := p.cur()
		var key string
		switch kt.Kind {
		case TokIdent, TokKeyword, TokString, TokNumber:
			key = kt.Text
		default:
			return nil, p.unexpected(kt, "一个字段名")
		}
		p.adv()
		var val *Pattern
		if p.at(":") {
			p.adv()
			v, err := p.parsePatternElem()
			if err != nil {
				return nil, err
			}
			val = v
		} else {
			// `{ a }` 等价于 `{ a: a }`；`{ a = 1 }` 等价于 `{ a: a = 1 }`
			if kt.Kind != TokIdent && kt.Kind != TokKeyword {
				return nil, p.unexpected(p.cur(), "\":\"")
			}
			val = &Pattern{Kind: PatIdent, Name: key, Pos: kt.Pos}
			if p.at("=") {
				p.adv()
				def, err := p.parseAssign()
				if err != nil {
					return nil, err
				}
				val.Default = def
			}
		}
		pat.Keys = append(pat.Keys, key)
		pat.Vals = append(pat.Vals, val)
		if !p.at(",") {
			break
		}
		p.adv()
	}
	if _, err := p.want("}"); err != nil {
		return nil, err
	}
	return pat, nil
}

// parseVarDeclNoSemi 解析 for 里的声明部分（不要求分号）。
func (p *parser) parseVarDeclNoSemi() (Stmt, error) {
	kw := p.adv()
	if p.at("[") || p.at("{") {
		return p.parseDestruct(kw, false)
	}
	decl := &VarDecl{node: node{kw.Pos}, Kind: kw.Text}
	for {
		nameTok := p.cur()
		name, err := p.wantIdent()
		if err != nil {
			return nil, err
		}
		// 先查 for...of / for...in：`for (const x of arr)` 里 `const x` 没有
		// 初始值，如果先报「const 必须给初始值」，用户就永远看不到真正的原因。
		if err := p.forOfGuard(); err != nil {
			return nil, err
		}
		var init Expr
		if p.at("=") {
			p.adv()
			init, err = p.parseAssign()
			if err != nil {
				return nil, err
			}
		} else if kw.Text == "const" {
			return nil, p.errf(nameTok, "const 声明必须给初始值")
		}
		decl.Names = append(decl.Names, name)
		decl.Inits = append(decl.Inits, init)
		if !p.at(",") {
			break
		}
		p.adv()
	}
	return decl, nil
}

func (p *parser) parseSwitch() (Stmt, error) {
	kw := p.adv()
	if _, err := p.want("("); err != nil {
		return nil, err
	}
	disc, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if _, err := p.want(")"); err != nil {
		return nil, err
	}
	if _, err := p.want("{"); err != nil {
		return nil, err
	}

	st := &Switch{node: node{kw.Pos}, Disc: disc}
	p.pushScope()
	defer p.popScope()
	for !p.at("}") {
		if p.isEOF() {
			return nil, p.errf(p.cur(), "switch 没有闭合，缺 }")
		}
		t := p.cur()
		var c *Case
		switch {
		case t.IsKw("case"):
			p.adv()
			test, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if _, err := p.want(":"); err != nil {
				return nil, err
			}
			c = &Case{node: node{t.Pos}, Test: test}
		case t.IsKw("default"):
			p.adv()
			if _, err := p.want(":"); err != nil {
				return nil, err
			}
			c = &Case{node: node{t.Pos}}
		default:
			return nil, p.unexpected(t, "case 或 default")
		}
		// 分支体一直收到下一个 case/default/} 为止
		for !p.at("}") && !p.atKw("case") && !p.atKw("default") {
			s, err := p.parseStmt()
			if err != nil {
				return nil, err
			}
			c.Body = append(c.Body, s)
		}
		st.Cases = append(st.Cases, c)
	}
	p.adv() // '}'
	return st, nil
}

func (p *parser) parseBreakContinue() (Stmt, error) {
	kw := p.adv()
	// 标签（`outer:` + `break outer`）被砍了：C 里也极少用，
	// 而它要么需要标签栈、要么就得在解释器里做"多层跳出"。
	if p.cur().Is(":") {
		return nil, p.errf(kw, "gojs 不支持标签，跳出多层请拆成函数用 return")
	}
	if p.cur().Kind == TokIdent {
		return nil, p.errf(p.cur(), "gojs 的 %s 后面不接标签，请直接写 %s;", kw.Text, kw.Text)
	}
	if err := p.expectSemi(); err != nil {
		return nil, err
	}
	if kw.Text == "break" {
		return &Break{node: node{kw.Pos}}, nil
	}
	return &Continue{node: node{kw.Pos}}, nil
}

func (p *parser) parseReturn() (Stmt, error) {
	kw := p.adv()
	// 因为不做 ASI，`return` 后面换行写值也是同一个语句 —— 这一点和 JS 不同，
	// 但比 JS 的 `return\n1` 变成 `return; 1` 更符合直觉，也少一个坑。
	if p.at(";") {
		p.adv()
		return &Return{node: node{kw.Pos}}, nil
	}
	x, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expectSemi(); err != nil {
		return nil, err
	}
	return &Return{node: node{kw.Pos}, X: x}, nil
}

// ---- 表达式 ----

// parseExpr 解析表达式，含逗号运算符（`a, b`）。
//
// 逗号只在 for 的初始化和步进里常见（`for (i = 0, j = 9; ...)`）。函数实参、
// 数组元素用的是 parseAssign，所以 `f(a, b)` 不会被当成逗号表达式。
func (p *parser) parseExpr() (Expr, error) {
	start := p.cur().Pos
	first, err := p.parseAssign()
	if err != nil {
		return nil, err
	}
	if !p.at(",") {
		return first, nil
	}
	exprs := []Expr{first}
	for p.at(",") {
		p.adv()
		e, err := p.parseAssign()
		if err != nil {
			return nil, err
		}
		exprs = append(exprs, e)
	}
	return &Seq{node: node{start}, Exprs: exprs}, nil
}

// parseAssign 解析赋值（右结合）。
func (p *parser) parseAssign() (Expr, error) {
	// 箭头函数要先判：`(a, b) => ...` 和 `(a, b)` 从第 0 个 token 看起来一样，
	// 只能靠"数到配对的右括号、看后面是不是 =>"来区分。
	if e, ok, err := p.tryArrow(); ok || err != nil {
		return e, err
	}

	left, err := p.parseCond()
	if err != nil {
		return nil, err
	}

	op := p.cur()
	if op.Kind != TokPunct {
		return left, nil
	}
	switch op.Text {
	case "=", "+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "<<=", ">>=", ">>>=", "**=":
	default:
		return left, nil
	}
	if !assignable(left) {
		if isOptionalChain(left) {
			return nil, p.errf(op, "不能给可选链赋值 —— ?. 左边可能为空，请先判断非空再赋值")
		}
		return nil, p.errf(op, "赋值左边必须是变量或字段，不能是 %s", Sexpr(left))
	}
	p.adv()
	right, err := p.parseAssign() // 右结合：a = b = c
	if err != nil {
		return nil, err
	}
	return &Assign{node: node{op.Pos}, Op: op.Text, Target: left, Value: right}, nil
}

// tryArrow 在当前位置尝试解析箭头函数。
//
// 返回 (nil, false, nil) 表示"这里不是箭头函数"，调用方继续按普通表达式解析。
func (p *parser) tryArrow() (Expr, bool, error) {
	t := p.cur()

	// 单参数不带括号：`x => x * 2`
	if t.Kind == TokIdent && p.peek(1).Is("=>") {
		p.adv() // x
		p.adv() // =>
		e, err := p.finishArrow(t.Pos, []string{t.Text}, []Pos{t.Pos}, "", Pos{})
		return e, true, err
	}

	if !t.Is("(") {
		return nil, false, nil
	}
	// 数到配对的右括号，看后面是不是 `=>`
	end := p.matchParen(p.i)
	if end < 0 || !p.toks[end+1].Is("=>") {
		return nil, false, nil
	}

	p.adv() // '('
	var params []string
	var poss []Pos
	var rest string
	var restPos Pos
	for !p.at(")") {
		if p.at("...") {
			rt := p.adv()
			name, err := p.wantIdent()
			if err != nil {
				return nil, true, err
			}
			rest = name
			restPos = rt.Pos
			if p.at(",") {
				p.adv()
			}
			if !p.at(")") {
				return nil, true, p.errf(p.cur(), "...rest 必须是参数表里的最后一个")
			}
			break
		}
		pt := p.cur()
		name, err := p.wantIdent()
		if err != nil {
			return nil, true, err
		}
		if p.at("=") {
			return nil, true, p.errf(p.cur(), "参数默认值还没实现，请在函数体里判断 null 再赋值")
		}
		params = append(params, name)
		poss = append(poss, pt.Pos)
		if !p.at(",") {
			break
		}
		p.adv()
		// 允许尾逗号 `(a, b,) =>`
	}
	if _, err := p.want(")"); err != nil {
		return nil, true, err
	}
	if _, err := p.want("=>"); err != nil {
		return nil, true, err
	}
	e, err := p.finishArrow(t.Pos, params, poss, rest, restPos)
	return e, true, err
}

// finishArrow 解析箭头后面的函数体（表达式或花括号块）。
func (p *parser) finishArrow(pos Pos, params []string, poss []Pos, rest string, restPos Pos) (Expr, error) {
	fn := &FuncLit{node: node{pos}, Params: params, ParamPos: poss, Rest: rest, RestPos: restPos}
	if p.at("{") {
		open, _ := p.want("{")
		p.pushScope()
		defer p.popScope()
		for !p.at("}") {
			if p.isEOF() {
				return nil, p.errf(p.cur(), "函数体没有闭合，缺 }")
			}
			s, err := p.parseStmt()
			if err != nil {
				return nil, err
			}
			fn.Body = append(fn.Body, s)
		}
		p.adv() // '}'
		_ = open
		return fn, nil
	}
	body, err := p.parseAssign()
	if err != nil {
		return nil, err
	}
	fn.ExprBody = body
	return fn, nil
}

// matchParen 从 open（必须是 `(`）往后找配对的 `)`，返回它的下标；找不到返回 -1。
func (p *parser) matchParen(open int) int {
	depth := 0
	for j := open; j < len(p.toks); j++ {
		switch {
		case p.toks[j].Is("("), p.toks[j].Is("["), p.toks[j].Is("{"):
			depth++
		case p.toks[j].Is(")"), p.toks[j].Is("]"), p.toks[j].Is("}"):
			depth--
			if depth == 0 {
				if p.toks[j].Is(")") {
					return j
				}
				return -1
			}
		case p.toks[j].Kind == TokEOF:
			return -1
		}
	}
	return -1
}

func (p *parser) parseCond() (Expr, error) {
	test, err := p.parseBinary(1)
	if err != nil {
		return nil, err
	}
	if !p.at("?") {
		return test, nil
	}
	q := p.adv()
	cons, err := p.parseAssign()
	if err != nil {
		return nil, err
	}
	if _, err := p.want(":"); err != nil {
		return nil, err
	}
	alt, err := p.parseAssign()
	if err != nil {
		return nil, err
	}
	return &Cond{node: node{q.Pos}, Test: test, Cons: cons, Alt: alt}, nil
}

// binOp 是二元运算符的优先级与结合性。
//
// reject 非空表示这个运算符被砍掉了：仍然进表，是为了在**用到它的那一行**
// 报出替代写法，而不是在别的地方崩一个看不懂的错。
type binOp struct {
	prec   int
	right  bool   // 右结合（只有 **）
	reject string // 非空 = 已砍掉，用它作为报错
}

var binOps = map[string]binOp{
	"||": {prec: 1},
	"??": {prec: 1},
	"&&": {prec: 2},
	"|":  {prec: 3},
	"^":  {prec: 4},
	"&":  {prec: 5},
	"===": {prec: 6}, "!==": {prec: 6},
	"==": {prec: 6, reject: "gojs 不支持 ==，请用 ==="},
	"!=": {prec: 6, reject: "gojs 不支持 !=，请用 !=="},
	"<": {prec: 7}, ">": {prec: 7}, "<=": {prec: 7}, ">=": {prec: 7},
	"<<": {prec: 8}, ">>": {prec: 8}, ">>>": {prec: 8},
	"+": {prec: 9}, "-": {prec: 9},
	"*": {prec: 10}, "/": {prec: 10}, "%": {prec: 10},
	"**": {prec: 11, right: true},
}

// parseBinary 用优先级爬升解析二元运算。
func (p *parser) parseBinary(minPrec int) (Expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.cur()
		if t.Kind != TokPunct {
			return left, nil
		}
		op, ok := binOps[t.Text]
		if !ok || op.prec < minPrec {
			return left, nil
		}
		if op.reject != "" {
			return nil, p.errf(t, "%s", op.reject)
		}
		p.adv()
		nextMin := op.prec + 1
		if op.right {
			nextMin = op.prec
		}
		right, err := p.parseBinary(nextMin)
		if err != nil {
			return nil, err
		}
		left = &Binary{node: node{t.Pos}, Op: t.Text, L: left, R: right}
	}
}

func (p *parser) parseUnary() (Expr, error) {
	t := p.cur()
	if t.Kind == TokPunct {
		switch t.Text {
		case "!", "-", "+", "~":
			p.adv()
			x, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			// 常量折叠：`-1` 这种在字面量上取反的，直接算成负数。
			// 不折的话，数组下标里的负数、`-1` 当参数都得在解释器里多走一层。
			if n, ok := x.(*NumberLit); ok && t.Text == "-" {
				return &NumberLit{node: node{t.Pos}, Val: -n.Val}, nil
			}
			if n, ok := x.(*NumberLit); ok && t.Text == "+" {
				return n, nil
			}
			return &Unary{node: node{t.Pos}, Op: t.Text, X: x}, nil
		case "++", "--":
			p.adv()
			x, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			if !assignable(x) {
				return nil, p.errf(t, "%s 只能用在变量或字段上", t.Text)
			}
			return &Update{node: node{t.Pos}, Op: t.Text, X: x, Prefix: true}, nil
		}
	}
	return p.parsePostfix()
}

func assignable(e Expr) bool {
	switch x := e.(type) {
	case *Ident:
		return true
	case *Member:
		return !x.Opt
	case *Index:
		return !x.Opt
	}
	return false
}

// isOptionalChain 判断表达式链上是否有 ?.（用于把"给可选链赋值"报成一句人话）。
func isOptionalChain(e Expr) bool {
	switch x := e.(type) {
	case *Member:
		return x.Opt || isOptionalChain(x.Obj)
	case *Index:
		return x.Opt || isOptionalChain(x.Obj)
	case *Call:
		return x.Opt || isOptionalChain(x.Callee)
	}
	return false
}

// parsePostfix 解析成员访问、下标、调用、后缀 ++/--。
func (p *parser) parsePostfix() (Expr, error) {
	x, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		t := p.cur()
		switch {
		case t.Is("."):
			p.adv()
			prop := p.cur()
			// 属性名允许是关键字（`obj.default`、`obj.new` 都合法）：
			// 这就是词法层不把禁用关键字直接判死的原因。
			if prop.Kind != TokIdent && prop.Kind != TokKeyword {
				return nil, p.unexpected(prop, "属性名")
			}
			p.adv()
			x = &Member{node: node{t.Pos}, Obj: x, Prop: prop.Text}

		case t.Is("?."):
			// 可选链：三种形态 `a?.b`、`a?.[k]`、`a?.(...)`
			p.adv()
			switch {
			case p.at("("):
				open, _ := p.want("(")
				args, err := p.parseArgs()
				if err != nil {
					return nil, err
				}
				x = &Call{node: node{open.Pos}, Callee: x, Args: args, Opt: true}
			case p.at("["):
				open, _ := p.want("[")
				key, err := p.parseExpr()
				if err != nil {
					return nil, err
				}
				if _, err := p.want("]"); err != nil {
					return nil, err
				}
				x = &Index{node: node{open.Pos}, Obj: x, Key: key, Opt: true}
			default:
				prop := p.cur()
				if prop.Kind != TokIdent && prop.Kind != TokKeyword {
					return nil, p.unexpected(prop, "属性名")
				}
				p.adv()
				x = &Member{node: node{t.Pos}, Obj: x, Prop: prop.Text, Opt: true}
			}

		case t.Is("["):
			p.adv()
			key, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if _, err := p.want("]"); err != nil {
				return nil, err
			}
			x = &Index{node: node{t.Pos}, Obj: x, Key: key}

		case t.Is("("):
			p.adv()
			args, err := p.parseArgs()
			if err != nil {
				return nil, err
			}
			x = &Call{node: node{t.Pos}, Callee: x, Args: args}

		case t.Is("++"), t.Is("--"):
			if !assignable(x) {
				return nil, p.errf(t, "%s 只能用在变量或字段上", t.Text)
			}
			p.adv()
			x = &Update{node: node{t.Pos}, Op: t.Text, X: x}

		default:
			return x, nil
		}
	}
}

// parseArgs 解析调用实参（不含外层括号）。
func (p *parser) parseArgs() ([]Expr, error) {
	var args []Expr
	for !p.at(")") {
		if p.isEOF() {
			return nil, p.errf(p.cur(), "调用没有闭合，缺 )")
		}
		if p.at("...") {
			st := p.adv()
			x, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			args = append(args, &Spread{node: node{st.Pos}, X: x})
		} else {
			a, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			args = append(args, a)
		}
		if !p.at(",") {
			break
		}
		p.adv()
	}
	if _, err := p.want(")"); err != nil {
		return nil, err
	}
	return args, nil
}

func (p *parser) parsePrimary() (Expr, error) {
	t := p.cur()
	switch t.Kind {
	case TokNumber:
		p.adv()
		return &NumberLit{node: node{t.Pos}, Val: t.Num}, nil
	case TokString:
		p.adv()
		return &StringLit{node: node{t.Pos}, Val: t.Text}, nil
	case TokTemplate:
		p.adv()
		return p.buildTemplate(t)
	case TokIdent:
		p.adv()
		return &Ident{node: node{t.Pos}, Name: t.Text}, nil
	case TokKeyword:
		switch t.Text {
		case "null":
			p.adv()
			return &NullLit{node: node{t.Pos}}, nil
		case "true", "false":
			p.adv()
			return &BoolLit{node: node{t.Pos}, Val: t.Text == "true"}, nil
		}
		if t.Suggest != "" {
			return nil, p.errf(t, "%s", t.Suggest)
		}
		return nil, p.errf(t, "关键字 %s 不能出现在表达式里", t.Text)
	}

	switch {
	case t.Is("("):
		p.adv()
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if _, err := p.want(")"); err != nil {
			return nil, err
		}
		return x, nil
	case t.Is("["):
		return p.parseArrayLit()
	case t.Is("{"):
		return p.parseObjectLit()
	}
	return nil, p.unexpected(t, "一个表达式")
}

func (p *parser) parseArrayLit() (Expr, error) {
	open, _ := p.want("[")
	arr := &ArrayLit{node: node{open.Pos}}
	for !p.at("]") {
		if p.isEOF() {
			return nil, p.errf(p.cur(), "数组没有闭合，缺 ]")
		}
		if p.at(",") {
			return nil, p.errf(p.cur(), "数组不支持空位，请写 null")
		}
		if p.at("...") {
			st := p.adv()
			x, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			arr.Elems = append(arr.Elems, &Spread{node: node{st.Pos}, X: x})
		} else {
			e, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			arr.Elems = append(arr.Elems, e)
		}
		if !p.at(",") {
			break
		}
		p.adv()
	}
	if _, err := p.want("]"); err != nil {
		return nil, err
	}
	return arr, nil
}

func (p *parser) parseObjectLit() (Expr, error) {
	open, _ := p.want("{")
	obj := &ObjectLit{node: node{open.Pos}}
	for !p.at("}") {
		if p.isEOF() {
			return nil, p.errf(p.cur(), "对象没有闭合，缺 }")
		}
		kt := p.cur()
		// 计算属性名 `{ [k]: v }`：键在运行时才知道，所以走另一个字段
		if kt.Is("[") {
			p.adv()
			ke, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			if _, err := p.want("]"); err != nil {
				return nil, err
			}
			if _, err := p.want(":"); err != nil {
				return nil, err
			}
			v, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			obj.Keys = append(obj.Keys, "")
			obj.KeyPos = append(obj.KeyPos, kt.Pos)
			obj.Vals = append(obj.Vals, v)
			obj.Computed = append(obj.Computed, ke)
			if !p.at(",") {
				break
			}
			p.adv()
			continue
		}
		var key string
		switch kt.Kind {
		case TokIdent, TokKeyword:
			// 关键字当键是合法的：{ default: 1 }、{ new: 2 }
			key = kt.Text
		case TokString:
			key = kt.Text
		case TokNumber:
			key = kt.Text
		default:
			return nil, p.unexpected(kt, "一个键名")
		}
		p.adv()
		var val Expr
		if p.at(":") {
			p.adv()
			v, err := p.parseAssign()
			if err != nil {
				return nil, err
			}
			val = v
		} else {
			// `{ x }` 简写等价于 `{ x: x }`。
			//
			// 值得支持（而不是像原计划那样推到 M2）：模块导出 `{ money }`、
			// 返回处理函数表 `{ ok, fail }` 都是这种写法，禁掉的话手册里那些
			// 例子全得写成长短不一的重复。
			if kt.Kind != TokIdent && kt.Kind != TokKeyword {
				return nil, p.unexpected(p.cur(), "\":\"")
			}
			val = &Ident{node: node{kt.Pos}, Name: key}
		}
		obj.Keys = append(obj.Keys, key)
		obj.KeyPos = append(obj.KeyPos, kt.Pos)
		obj.Vals = append(obj.Vals, val)
		obj.Computed = append(obj.Computed, nil)
		if !p.at(",") {
			break
		}
		p.adv()
	}
	if _, err := p.want("}"); err != nil {
		return nil, err
	}
	return obj, nil
}

// buildTemplate 把模板字符串拆成「字符串段 + 表达式段」。
//
// 词法层已经把整段反引号内容收进一个 token（包括 `${}` 里的原文），这里再按
// `${` / `}` 切开、把插值部分当**独立的一小段源码**重新 Parse。
//
// 重新 Parse 而不是在词法里就地切：插值里可以是任意表达式（`${a + b}`、
// `${f(x)}`、`${ {a:1}.a }`），复用同一个解析器最省事，也不会漏语法。
func (p *parser) buildTemplate(t Token) (Expr, error) {
	raw := t.Text
	if !strings.Contains(raw, "${") {
		// 没有插值就是普通字符串，直接退化 —— 解释器少一条分支
		return &StringLit{node: node{t.Pos}, Val: raw}, nil
	}

	lit := &TemplateLit{node: node{t.Pos}}
	var seg strings.Builder
	i := 0
	for i < len(raw) {
		if strings.HasPrefix(raw[i:], "${") {
			if seg.Len() > 0 {
				lit.Parts = append(lit.Parts, &StringLit{node: node{t.Pos}, Val: seg.String()})
				seg.Reset()
			}
			// 找配对的 }（要跳过里面的字符串和嵌套花括号）
			end, body, err := splitInterp(raw, i+2)
			if err != nil {
				return nil, p.errf(t, "%s", err.Error())
			}
			e, err := parseExprSource(p.file, body)
			if err != nil {
				// 插值里的错误位置是相对那一小段的（行号从 1 开始），
				// 所以把原文一起带出来，用户照着能定位到是哪个插值。
				return nil, p.errf(t, "模板插值 ${%s} 里有语法错误: %v", body, err)
			}
			lit.Parts = append(lit.Parts, e)
			i = end
			continue
		}
		seg.WriteByte(raw[i])
		i++
	}
	if seg.Len() > 0 {
		lit.Parts = append(lit.Parts, &StringLit{node: node{t.Pos}, Val: seg.String()})
	}
	return lit, nil
}

// splitInterp 从 raw[start:] 开始找插值的结尾 `}`，返回 `}` 之后的下标和插值内容。
//
// 要处理插值里的字符串（`${'}'}` 里那个 } 不是结束）和嵌套花括号。
// 词法层已经做过一次同样的配对，但那边不关心内容，这里要把内容切出来。
func splitInterp(raw string, start int) (int, string, error) {
	depth := 0
	for i := start; i < len(raw); i++ {
		switch raw[i] {
		case '"', '\'', '`':
			q := raw[i]
			i++
			for i < len(raw) {
				if raw[i] == '\\' {
					i += 2
					continue
				}
				if raw[i] == q {
					break
				}
				i++
			}
		case '{':
			depth++
		case '}':
			if depth == 0 {
				return i + 1, raw[start:i], nil
			}
			depth--
		}
	}
	return 0, "", fmt.Errorf("模板插值 ${ 没有闭合")
}

package gojs

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// lexer 是逐字符扫描的状态机。位置（行/列）由 adv 自己维护 —— 让每个扫描
// 函数各自数行号，一定会漏，而「报错指到错误的行」比不报错更难查。
type lexer struct {
	src  string
	file string
	pos  int // 字节偏移
	line int // 从 1 开始
	col  int // 从 1 开始，按**字符**（rune）计，不按字节
}

func (l *lexer) eof() bool { return l.pos >= len(l.src) }

// peek 取当前字符，不前进。EOF 时返回 0。
func (l *lexer) peek() rune {
	if l.eof() {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(l.src[l.pos:])
	return r
}

// peekAt 取从当前字符往后数第 n 个字符。
func (l *lexer) peekAt(n int) rune {
	off := l.pos
	for i := 0; i < n && off < len(l.src); i++ {
		_, size := utf8.DecodeRuneInString(l.src[off:])
		off += size
	}
	if off >= len(l.src) {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(l.src[off:])
	return r
}

// adv 吃掉一个字符并维护行列。
func (l *lexer) adv() rune {
	r, size := utf8.DecodeRuneInString(l.src[l.pos:])
	l.pos += size
	if r == '\n' {
		l.line++
		l.col = 1
	} else {
		l.col++
	}
	return r
}

// here 返回当前位置（还没吃掉当前字符）。
func (l *lexer) here() Pos { return Pos{File: l.file, Line: l.line, Col: l.col} }

func (l *lexer) errorf(p Pos, format string, args ...interface{}) error {
	return &SyntaxError{Pos: p, Msg: fmt.Sprintf(format, args...)}
}

// next 产出下一个 token。
func (l *lexer) next() (Token, error) {
	if err := l.skipSpace(); err != nil {
		return Token{}, err
	}
	start := l.here()
	if l.eof() {
		return Token{Kind: TokEOF, Pos: start}, nil
	}

	switch c := l.peek(); {
	case c == '"':
		return l.lexString(start, '"')
	case c == '\'':
		// 单引号是 JS 里最常见的写法，这里会被人反复撞上，所以要一句人话。
		return Token{}, l.errorf(start, "gojs 只支持双引号字符串，请把 '…' 改成 \"…\"")
	case c == '`':
		return l.lexTemplate(start)
	case c >= '0' && c <= '9':
		return l.lexNumber(start)
	case isIdentStart(c):
		return l.lexIdent(start)
	}
	return l.lexPunct(start)
}

// skipSpace 吃掉空白与注释。
func (l *lexer) skipSpace() error {
	for !l.eof() {
		switch l.peek() {
		case ' ', '\t', '\r', '\n', '\v', '\f':
			l.adv()
		case '/':
			if l.peekAt(1) == '/' {
				for !l.eof() && l.peek() != '\n' {
					l.adv()
				}
			} else if l.peekAt(1) == '*' {
				start := l.here()
				l.adv() // '/'
				l.adv() // '*'
				closed := false
				for !l.eof() {
					if l.peek() == '*' && l.peekAt(1) == '/' {
						l.adv()
						l.adv()
						closed = true
						break
					}
					l.adv()
				}
				if !closed {
					return l.errorf(start, "注释没有闭合，缺 */")
				}
			} else {
				return nil
			}
		default:
			return nil
		}
	}
	return nil
}

// lexString 扫描双引号字符串，返回**已解转义**的内容。
func (l *lexer) lexString(start Pos, quote rune) (Token, error) {
	l.adv() // 开引号
	var b strings.Builder
	for {
		if l.eof() {
			return Token{}, l.errorf(start, "字符串没有闭合，缺 %c", quote)
		}
		c := l.peek()
		if c == '\n' {
			// JS 里字符串不能跨行（模板字符串才可以）。报错指到字符串开头，
			// 比指到行尾更有用 —— 用户一眼知道是哪个字符串忘了收尾。
			return Token{}, l.errorf(start, "字符串里不能直接换行，要换行请用 \\n 或模板字符串")
		}
		if c == quote {
			l.adv()
			return Token{Kind: TokString, Text: b.String(), Pos: start}, nil
		}
		if c != '\\' {
			b.WriteRune(l.adv())
			continue
		}
		// 转义
		esc := l.here()
		l.adv() // '\'
		if l.eof() {
			return Token{}, l.errorf(esc, "转义符后面没有字符")
		}
		e := l.adv()
		switch e {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'v':
			b.WriteByte('\v')
		case '0':
			b.WriteByte(0)
		case '\\', '"', '\'', '`', '/':
			b.WriteRune(e)
		case 'u':
			r, err := l.readHexRune(esc, 4, quote)
			if err != nil {
				return Token{}, err
			}
			b.WriteRune(r)
		case 'x':
			r, err := l.readHexRune(esc, 2, quote)
			if err != nil {
				return Token{}, err
			}
			b.WriteRune(r)
		case '\n':
			// 行接续：反斜杠 + 换行什么都不产出
		default:
			// JS 的行为：不认识的转义就是那个字符本身（"\q" === "q"）。
			// 照抄，免得和浏览器不一致。
			b.WriteRune(e)
		}
	}
}

// readHexRune 读 n 个十六进制数字（\uXXXX 的 XXXX 部分）。
//
// quote 是外层字符串的引号：撞上它说明位数没写够（`"\u12"`），这时要说
// 「没写完整」而不是「非十六进制字符」—— 后者把引号当成了坏字符，用户会
// 以为自己引号打错了。
func (l *lexer) readHexRune(esc Pos, n int, quote rune) (rune, error) {
	var v rune
	for i := 0; i < n; i++ {
		if l.eof() || l.peek() == quote {
			return 0, l.errorf(esc, "\\u 转义没写完整，需要 %d 位十六进制", n)
		}
		c := l.adv()
		d := hexVal(c)
		if d < 0 {
			return 0, l.errorf(esc, "\\u 转义里有非十六进制字符 %q", string(c))
		}
		v = v*16 + rune(d)
	}
	return v, nil
}

// lexTemplate 扫描反引号字符串。
//
// `${...}` 的展开留给语法分析（M2-06）：那里才能拿到一个完整的表达式解析器。
// 词法层只负责把整段反引号内容原样收进一个 token，中间不拆。
//
// 但要正确跳过 `${}` 里的内容：里面可能有反引号嵌套、可能有 `}` 出现在字符串
// 里，简单地找下一个反引号会切错。
func (l *lexer) lexTemplate(start Pos) (Token, error) {
	l.adv() // 开反引号
	var b strings.Builder
	depth := 0 // 处在 ${ ... } 里的花括号层数
	for {
		if l.eof() {
			return Token{}, l.errorf(start, "模板字符串没有闭合，缺 `")
		}
		c := l.peek()
		if c == '\\' {
			// 模板里的转义和解出来的字符串一致（`\n` 也是换行）
			b.WriteRune(l.adv())
			if l.eof() {
				return Token{}, l.errorf(start, "模板字符串没有闭合，缺 `")
			}
			b.WriteRune(l.adv())
			continue
		}
		if depth == 0 && c == '`' {
			l.adv()
			return Token{Kind: TokTemplate, Text: b.String(), Pos: start}, nil
		}
		if c == '$' && l.peekAt(1) == '{' {
			depth++
			b.WriteRune(l.adv()) // '$'
			b.WriteRune(l.adv()) // '{'
			continue
		}
		if depth > 0 {
			if c == '{' {
				depth++
			} else if c == '}' {
				depth--
			}
		}
		b.WriteRune(l.adv())
	}
}

// lexNumber 扫描数字：十进制整数/小数/指数、十六进制。
func (l *lexer) lexNumber(start Pos) (Token, error) {
	begin := l.pos

	// 0x / 0X 十六进制
	if l.peek() == '0' && (l.peekAt(1) == 'x' || l.peekAt(1) == 'X') {
		l.adv()
		l.adv()
		hexStart := l.pos
		for !l.eof() && hexVal(l.peek()) >= 0 {
			l.adv()
		}
		if l.pos == hexStart {
			return Token{}, l.errorf(start, "0x 后面没有十六进制数字")
		}
		raw := l.src[hexStart:l.pos]
		u, err := strconv.ParseUint(raw, 16, 64)
		if err != nil {
			return Token{}, l.errorf(start, "十六进制数 0x%s 太大，超出 64 位整数", raw)
		}
		if err := l.checkNumberTail(start); err != nil {
			return Token{}, err
		}
		return Token{Kind: TokNumber, Text: l.src[begin:l.pos], Num: float64(u), Pos: start}, nil
	}

	for !l.eof() && isDigit(l.peek()) {
		l.adv()
	}
	if l.peek() == '.' {
		l.adv()
		if !isDigit(l.peek()) {
			return Token{}, l.errorf(start, "小数点后面要有数字，比如 1.0")
		}
		for !l.eof() && isDigit(l.peek()) {
			l.adv()
		}
	}
	if c := l.peek(); c == 'e' || c == 'E' {
		// 只有后面确实跟着指数才算指数，否则像 `1e` 这样报一个清楚的错
		l.adv()
		if c := l.peek(); c == '+' || c == '-' {
			l.adv()
		}
		if !isDigit(l.peek()) {
			return Token{}, l.errorf(start, "指数符号 e 后面要有数字，比如 1e3")
		}
		for !l.eof() && isDigit(l.peek()) {
			l.adv()
		}
	}

	raw := l.src[begin:l.pos]
	if err := l.checkNumberTail(start); err != nil {
		return Token{}, err
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		// ParseFloat 只在「超出 float64 范围」时报错，这时 JS 给的是 Infinity。
		// 只有值确实是 ±Inf 才接受（"1e999"），其它错误（不可能出现）照报。
		if ne, ok := err.(*strconv.NumError); !ok || ne.Err != strconv.ErrRange {
			return Token{}, l.errorf(start, "数字 %s 无法解析", raw)
		}
	}
	return Token{Kind: TokNumber, Text: raw, Num: f, Pos: start}, nil
}

// checkNumberTail 挡住 `123abc`、`1n` 这类紧跟字母的写法。
//
// 不做这一步的话，`123abc` 会被切成数字 123 + 标识符 abc，然后在语法分析里
// 报「意外标识符 abc」，用户完全看不出是自己少写了个运算符。
func (l *lexer) checkNumberTail(start Pos) error {
	c := l.peek()
	if c == 0 || !isIdentStart(c) {
		return nil
	}
	if c == 'n' || c == 'N' {
		return l.errorf(start, "gojs 没有 BigInt（数字后面不能跟 n）")
	}
	l.adv()
	return l.errorf(start, "数字后面不能紧跟字母 %q，是不是漏了运算符？", string(c))
}

// lexIdent 扫描标识符，并区分保留字与禁用关键字。
func (l *lexer) lexIdent(start Pos) (Token, error) {
	begin := l.pos
	for !l.eof() && isIdentPart(l.peek()) {
		l.adv()
	}
	word := l.src[begin:l.pos]

	if suggest, ok := disabled[word]; ok {
		return Token{Kind: TokKeyword, Text: word, Pos: start, Suggest: suggest}, nil
	}
	if reserved[word] {
		return Token{Kind: TokKeyword, Text: word, Pos: start}, nil
	}
	return Token{Kind: TokIdent, Text: word, Pos: start}, nil
}

// lexPunct 扫描运算符/标点，按最长匹配。
func (l *lexer) lexPunct(start Pos) (Token, error) {
	rest := l.src[l.pos:]

	// 单独的小数点开头：`.5`。我们要求和 C 一样写 0.5 —— 放开的话
	// `a.5` 到底是成员访问还是数字就没有干净的答案了。
	if strings.HasPrefix(rest, ".") && len(rest) > 1 && isDigit(rune(rest[1])) {
		return Token{}, l.errorf(start, "小数不能以点开头，请写 0.5")
	}

	for _, p := range puncts {
		if strings.HasPrefix(rest, p) {
			for range p {
				l.adv()
			}
			return Token{Kind: TokPunct, Text: p, Pos: start}, nil
		}
	}

	c := l.adv()
	return Token{}, l.errorf(start, "无法识别的字符 %q", string(c))
}

func isDigit(c rune) bool { return c >= '0' && c <= '9' }

// isIdentStart 判断能否作为标识符开头。
//
// 允许多字节字母（中文变量名可以），也允许 `$` 和 `_`（和 JS 一致）。
// 非法 UTF-8 字节会解成 utf8.RuneError，这里当「不是标识符」处理，
// 让它掉到 lexPunct 报「无法识别的字符」—— 比当成变量名开始好得多。
func isIdentStart(c rune) bool {
	if c == '_' || c == '$' {
		return true
	}
	if c == utf8.RuneError {
		return false
	}
	return unicode.IsLetter(c)
}

func isIdentPart(c rune) bool {
	return isIdentStart(c) || isDigit(c)
}

func hexVal(c rune) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

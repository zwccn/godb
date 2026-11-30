package gojs

import (
	"math"
	"strconv"
	"strings"
)

// FormatNumber 按 JavaScript 的规则把数字转成字符串。
//
// 为什么不能直接用 strconv.FormatFloat('g')：Go 的 'g' 会把 1000000 写成 "1e+06"，
// 而 JS 写 "1000000"；指数部分还会补零（"1e-07"），JS 是 "1e-7"。这些差异会让
// console.log 的输出、JSON.stringify 的结果跟用户在浏览器里看到的不一样 ——
// 一个号称「像 JS」的语言，连数字打印都不同，解释起来很麻烦。
//
// JS 的规则（Number::toString，基数 10）：
//   - NaN / ±Infinity 各自有固定写法；-0 打印成 "0"
//   - 数量级在 [1e-6, 1e21) 之间用普通十进制
//   - 以外的用指数形式，指数不补零、正数带 "+"
func FormatNumber(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "Infinity"
	}
	if math.IsInf(f, -1) {
		return "-Infinity"
	}
	if f == 0 {
		// -0 也打印成 "0"（JS 的 String(-0) === "0"）
		return "0"
	}

	abs := math.Abs(f)
	if abs >= 1e-6 && abs < 1e21 {
		// 普通十进制。精度 -1 = 用最短的、能往返的表示，
		// 这正好是 JS 要的：0.1+0.2 得到 "0.30000000000000004"，不是补齐到 17 位。
		return strconv.FormatFloat(f, 'f', -1, 64)
	}

	// 指数形式。Go 输出 "1e-07" / "1.5e+21"，要把指数前导零去掉。
	s := strconv.FormatFloat(f, 'e', -1, 64)
	i := strings.LastIndexByte(s, 'e')
	if i < 0 {
		return s
	}
	mant, exp := s[:i], s[i+1:]
	sign := "+"
	if strings.HasPrefix(exp, "-") {
		sign = "-"
		exp = exp[1:]
	} else if strings.HasPrefix(exp, "+") {
		exp = exp[1:]
	}
	exp = strings.TrimLeft(exp, "0")
	if exp == "" {
		exp = "0"
	}
	return mant + "e" + sign + exp
}

// parseNumber 把字符串转成数字，规则贴近 JS 的 Number(str)：
//   - 前后空白忽略；空串（或只有空白）是 0
//   - 支持 "0x1f" 十六进制
//   - 认不出来的返回 NaN（不是报错）
func parseNumber(s string) float64 {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0
	}
	// 十六进制：strconv.ParseFloat 不认，单独处理
	neg := false
	body := t
	if strings.HasPrefix(body, "-") {
		neg = true
		body = body[1:]
	} else if strings.HasPrefix(body, "+") {
		body = body[1:]
	}
	if len(body) > 2 && (body[0] == '0') && (body[1] == 'x' || body[1] == 'X') {
		if n, err := strconv.ParseUint(body[2:], 16, 64); err == nil {
			f := float64(n)
			if neg {
				return -f
			}
			return f
		}
		return math.NaN()
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

func isNaN(f float64) bool { return math.IsNaN(f) }

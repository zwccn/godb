package gojs

import (
	"fmt"
	"math"
	"strings"
)

// ---- 类型转换（M1-14） ----

// toString 按 JS 的规则转成字符串。
//
// 和 Value.String() 的区别：数组/对象的 String() 已经是 JS 语义（逗号连接、
// [object Object]），这里直接复用，不另写一套。
func toString(v Value) string {
	if v == nil {
		return "null"
	}
	return v.String()
}

// toNumber 按 JS 规则转数字。null → 0，字符串按数字解析（失败 NaN）。
func toNumber(v Value) float64 {
	if v == nil {
		return 0
	}
	return v.Float()
}

// toBool 是条件判断用的真值。
func toBool(v Value) bool {
	if v == nil {
		return false
	}
	return v.Truthy()
}

// strictEqual 是 `===`：类型不同直接 false，不做隐式转换。
//
// 这也是 gojs 砍掉 `==` 之后唯一的判等方式，所以这里必须严格按 JS 的同值语义：
// NaN 和谁都不等（包括自己）、数组和对象比的是"是不是同一个"，不是内容。
func strictEqual(a, b Value) bool {
	if a == nil {
		a = Null
	}
	if b == nil {
		b = Null
	}
	if a.Kind() != b.Kind() {
		return false
	}
	switch x := a.(type) {
	case NullT:
		return true
	case Bool:
		return x == b.(Bool)
	case Number:
		// NaN !== NaN，这是 JS 里唯一一个"自己不等于自己"的值
		y := b.(Number)
		return float64(x) == float64(y)
	case String:
		return string(x) == string(b.(String))
	case *Array:
		// 引用相同才算相等（比内容要用 JSON.stringify 之类）
		return x == b.(*Array)
	case *Object:
		return x == b.(*Object)
	case *Function:
		return x == b.(*Function)
	}
	return false
}

// ---- 二元运算 ----

// binary 计算二元运算。
func binary(op string, a, b Value, pos Pos) (Value, error) {
	switch op {
	case "+":
		// 只要有一边是字符串就是拼接，否则按数字相加。
		// 这是 JS 里唯一一个"看着像算术、其实是字符串"的运算符，手册里已写明。
		if a.Kind() == KindString || b.Kind() == KindString {
			return String(toString(a) + toString(b)), nil
		}
		// 数组/对象参与 + 时按 JS 先转字符串再拼
		if a.Kind() == KindArray || a.Kind() == KindObject ||
			b.Kind() == KindArray || b.Kind() == KindObject {
			return String(toString(a) + toString(b)), nil
		}
		return Number(toNumber(a) + toNumber(b)), nil
	case "-":
		return Number(toNumber(a) - toNumber(b)), nil
	case "*":
		return Number(toNumber(a) * toNumber(b)), nil
	case "/":
		// JS 的除零不报错：x/0 是 ±Infinity，0/0 是 NaN
		return Number(toNumber(a) / toNumber(b)), nil
	case "%":
		return Number(math.Mod(toNumber(a), toNumber(b))), nil
	case "**":
		return Number(math.Pow(toNumber(a), toNumber(b))), nil

	case "===":
		return Bool(strictEqual(a, b)), nil
	case "!==":
		return Bool(!strictEqual(a, b)), nil

	case "<", ">", "<=", ">=":
		return compare(op, a, b)
	}

	// 位运算：JS 先转 int32 再算，结果仍是 number。C 程序员会直接拿来用位标志。
	switch op {
	case "&":
		return Number(float64(toInt32(a) & toInt32(b))), nil
	case "|":
		return Number(float64(toInt32(a) | toInt32(b))), nil
	case "^":
		return Number(float64(toInt32(a) ^ toInt32(b))), nil
	case "<<":
		return Number(float64(toInt32(a) << (toUint32(b) & 31))), nil
	case ">>":
		return Number(float64(toInt32(a) >> (toUint32(b) & 31))), nil
	case ">>>":
		return Number(float64(toUint32(a) >> (toUint32(b) & 31))), nil
	}
	return Null, &RuntimeError{Pos: pos, Msg: fmt.Sprintf("不支持的运算符 %s", op)}
}

// compare 处理 < > <= >=。
//
// JS 的规则：两边都是字符串就按字典序（逐 UTF-16 单元比），否则转数字比。
// 所以 '10' < '9' 是 true，而 10 < 9 是 false —— 这不是 bug，是字符串比较。
func compare(op string, a, b Value) (Value, error) {
	if a.Kind() == KindString && b.Kind() == KindString {
		x, y := string(a.(String)), string(b.(String))
		switch op {
		case "<":
			return Bool(x < y), nil
		case ">":
			return Bool(x > y), nil
		case "<=":
			return Bool(x <= y), nil
		default:
			return Bool(x >= y), nil
		}
	}
	x, y := toNumber(a), toNumber(b)
	switch op {
	case "<":
		return Bool(x < y), nil
	case ">":
		return Bool(x > y), nil
	case "<=":
		return Bool(x <= y), nil
	default:
		return Bool(x >= y), nil
	}
}

// unary 计算一元运算。
func unary(op string, v Value) (Value, error) {
	switch op {
	case "!":
		return Bool(!toBool(v)), nil
	case "-":
		return Number(-toNumber(v)), nil
	case "+":
		return Number(toNumber(v)), nil
	case "~":
		return Number(float64(^toInt32(v))), nil
	}
	return Null, fmt.Errorf("不支持的运算符 %s", op)
}

// toInt32 按 JS 的 ToInt32：先转数字，再对 2^32 取模并折成有符号。
func toInt32(v Value) int32 {
	f := toNumber(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	// 截断小数，取 2^32 模，再折到有符号区间
	u := uint32(int64(f))
	return int32(u)
}

func toUint32(v Value) uint32 {
	f := toNumber(v)
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return uint32(int64(f))
}

// compoundApply 把一个复合赋值（`+=` 等）拆成「读旧值 → 算 → 写回」。
func compoundApply(op string, old, val Value, pos Pos) (Value, error) {
	if op == "=" {
		return val, nil
	}
	base := strings.TrimSuffix(op, "=")
	return binary(base, old, val, pos)
}

// sameValueZero 是 includes 用的相等判断：和 === 一样，但 NaN 等于 NaN。
//
// 为什么要单独一个：`[NaN].includes(NaN)` 是 true，而 `[NaN].indexOf(NaN)` 是 -1。
// 这条差别在实际代码里会咬人（用它判断"结果里有没有 NaN"时），所以不合并成 ===。
func sameValueZero(a, b Value) bool {
	if strictEqual(a, b) {
		return true
	}
	an, aok := a.(Number)
	bn, bok := b.(Number)
	return aok && bok && isNaN(float64(an)) && isNaN(float64(bn))
}

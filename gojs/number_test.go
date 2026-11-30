package gojs

import (
	"math"
	"testing"
)

// 数字转字符串必须和 JS 一模一样 —— 这个库的门面是「像 JS 一样」，如果
// console.log(0.1+0.2) 打出来的不是 0.30000000000000004，那解释起来就没完。
func TestFormatNumberJSCompat(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{1, "1"},
		{0, "0"},
		{-0.0, "0"}, // JS: String(-0) === "0"
		{1.5, "1.5"},
		{-1.5, "-1.5"},
		{1000000, "1000000"}, // Go 的 'g' 会写成 1e+06，JS 不会
		// 注意：直接写 0.1 + 0.2 是不行的 —— Go 会把它当成**无类型常量**做精确运算
		// （常量算术的精度是 256 位），结果精确等于 0.3。必须用变量逼出运行时的
		// float64 加法，才是脚本里真实发生的事。
		{float64Var(0.1) + float64Var(0.2), "0.30000000000000004"},
		{1e-6, "0.000001"},
		{1e-7, "1e-7"}, // 指数不补零
		{-1e-7, "-1e-7"},
		{1e21, "1e+21"},
		{1.5e21, "1.5e+21"},
		{1e20, "100000000000000000000"}, // 恰好小于 1e21，仍是十进制
		{123.456, "123.456"},
	}
	for _, c := range cases {
		if got := FormatNumber(c.in); got != c.want {
			t.Errorf("FormatNumber(%v) = %q，期望 %q", c.in, got, c.want)
		}
	}
}

func TestFormatNumberSpecial(t *testing.T) {
	if got := FormatNumber(math.NaN()); got != "NaN" {
		t.Errorf("NaN → %q", got)
	}
	if got := FormatNumber(math.Inf(1)); got != "Infinity" {
		t.Errorf("+Inf → %q", got)
	}
	if got := FormatNumber(math.Inf(-1)); got != "-Infinity" {
		t.Errorf("-Inf → %q", got)
	}
}

// String() 走的也是这套格式化，顺带验一遍。
func TestNumberString(t *testing.T) {
	if got := Number(7).String(); got != "7" {
		t.Errorf("Number(7).String() = %q", got)
	}
	if got := Number(0.1).String(); got != "0.1" {
		t.Errorf("Number(0.1).String() = %q", got)
	}
}

// float64Var 把一个常量变成运行时的 float64，阻止 Go 的常量折叠。
//
//go:noinline
func float64Var(f float64) float64 { return f }

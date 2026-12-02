package gojs

import (
	"math"
	"strings"
	"testing"
)

// 真值规则要钉死：0、""、null、NaN 为假，空数组和空对象为真。
// 这是从 C 过来的人最容易踩的一处 —— C 里判断"有没有东西"看指针/长度，
// 而 JS 的 [] 和 {} 都是真。
func TestTruthy(t *testing.T) {
	cases := []struct {
		v    Value
		want bool
	}{
		{Null, false},
		{Bool(false), false},
		{Bool(true), true},
		{Number(0), false},
		{Number(-0.0), false},
		{Number(1), true},
		{Number(math.NaN()), false},
		{String(""), false},
		{String("0"), true}, // 字符串 "0" 是真
		{NewArray(), true},  // 空数组也是真
		{NewObject(), true},
	}
	for _, c := range cases {
		if got := c.v.Truthy(); got != c.want {
			t.Errorf("%s(%v).Truthy() = %v，期望 %v", c.v.Kind(), c.v, got, c.want)
		}
	}
}

func TestFloat(t *testing.T) {
	cases := []struct {
		v    Value
		want float64
	}{
		{Null, 0},
		{Bool(true), 1},
		{Bool(false), 0},
		{String(""), 0},
		{String(" 12 "), 12},
		{String("0x1f"), 31},
		{Number(2.5), 2.5},
	}
	for _, c := range cases {
		if got := c.v.Float(); got != c.want {
			t.Errorf("%v.Float() = %v，期望 %v", c.v, got, c.want)
		}
	}
	if got := String("abc").Float(); !math.IsNaN(got) {
		t.Errorf(`"abc".Float() = %v，期望 NaN`, got)
	}
}

// 数组转字符串按 JS 的规则：逗号连接，null 变成空串（不是 "null"）。
func TestArrayString(t *testing.T) {
	a := NewArray(Number(1), Number(2), Number(3))
	if got := a.String(); got != "1,2,3" {
		t.Errorf("= %q，期望 \"1,2,3\"", got)
	}
	if got := NewArray().String(); got != "" {
		t.Errorf("空数组 = %q，期望空串", got)
	}
	if got := NewArray(Number(1), Null, Number(2)).String(); got != "1,,2" {
		t.Errorf("[1,null,2] = %q，期望 \"1,,2\"", got)
	}
}

func TestArrayGetSet(t *testing.T) {
	a := NewArray(Number(1))
	if got := a.Get(5); got.Kind() != KindNull {
		t.Errorf("越界读应该返回 null，实际 %v", got.Kind())
	}
	a.Set(3, String("x"))
	if a.Len() != 4 {
		t.Fatalf("写第 3 个位置后长度 = %d，期望 4（中间补 null）", a.Len())
	}
	if got := a.Get(1); got.Kind() != KindNull {
		t.Errorf("补位应该是 null，实际 %v", got.Kind())
	}
	if got := a.Get(3).String(); got != "x" {
		t.Errorf("a[3] = %q", got)
	}
}

// 对象的键顺序必须稳定 —— Object.keys 的输出顺序会直接影响脚本行为，
// 而 Go 的 map 遍历是随机的，所以 Object 单独维护了一份 keys。
func TestObjectKeyOrder(t *testing.T) {
	o := NewObject()
	o.Set("c", Number(3))
	o.Set("a", Number(1))
	o.Set("b", Number(2))

	keys := o.Keys()
	want := []string{"c", "a", "b"}
	if len(keys) != len(want) {
		t.Fatalf("键数量 = %d，期望 %d", len(keys), len(want))
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("键顺序 = %v，期望 %v", keys, want)
		}
	}

	// 重复写同一个键不能改变顺序
	o.Set("c", Number(30))
	if keys := o.Keys(); keys[0] != "c" || len(keys) != 3 {
		t.Errorf("重写已有键后 Keys = %v", keys)
	}

	// 删掉再插回来要排到末尾
	if !o.Delete("c") {
		t.Fatal("Delete(c) 应该返回 true")
	}
	o.Set("c", Number(3))
	if keys := o.Keys(); keys[len(keys)-1] != "c" {
		t.Errorf("重新插入后应排在末尾，实际 %v", keys)
	}
}

// 不存在的键返回 null，而不是"没有值" —— gojs 里只有一个空值。
func TestObjectGetMissing(t *testing.T) {
	o := NewObject()
	if got := o.Get("nope"); got.Kind() != KindNull {
		t.Errorf("缺失的键应返回 null，实际 %v", got.Kind())
	}
	if o.Has("nope") {
		t.Error("Has 应该返回 false")
	}
	o.Set("x", Null)
	if !o.Has("x") {
		t.Error("显式写入 null 的键，Has 应该返回 true")
	}
}

// SetLazy：登记时不计算，第一次取值才算，之后缓存。
func TestObjectSetLazy(t *testing.T) {
	o := NewObject()
	calls := 0
	o.SetLazy("employees", func() Value {
		calls++
		return String("qb")
	})
	o.Set("plain", String("x"))

	// 登记之后：Keys 里有它（补全要用），Has 认它，但还没计算
	if calls != 0 {
		t.Fatalf("登记时不该计算，calls=%d", calls)
	}
	if !o.Has("employees") {
		t.Error("Has 应当认惰性键")
	}
	keys := strings.Join(o.Keys(), ",")
	if keys != "employees,plain" {
		t.Errorf("Keys = %q", keys)
	}

	if v := o.Get("employees"); v.String() != "qb" || calls != 1 {
		t.Errorf("第一次取值 = %v，calls=%d", v, calls)
	}
	// 缓存：再取一次不重复计算
	if v := o.Get("employees"); v.String() != "qb" || calls != 1 {
		t.Errorf("第二次取值又算了：calls=%d", calls)
	}

	o.Delete("employees")
	if o.Has("employees") {
		t.Error("Delete 之后 Has 应当为 false")
	}
	if o.Get("employees") != Null {
		t.Error("Delete 之后应当取到 Null")
	}
}

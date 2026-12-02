// Package gojs 是一个贴在 godb 里的轻量脚本运行时。
//
// 设计目标是「学过 C 的人半天能上手」：15 个关键字、每种意图只有一种写法、
// 一切同步。完整边界见 docs/gojs 语法与操作手册.md。
//
// 这个包只负责语言本身（值模型、词法、语法、解释器）和宿主对象的 Go 侧实现；
// HTTP 的接入（/app/* 路由、路径安全）在 web 包里，避免语言层依赖 net/http。
package gojs

import (
	"strings"
)

// Kind 是值的类型。gojs 只有这几种：没有 undefined，也没有 Symbol/BigInt。
type Kind uint8

const (
	KindNull Kind = iota
	KindBool
	KindNumber
	KindString
	KindArray
	KindObject
	KindFunction
)

func (k Kind) String() string {
	switch k {
	case KindNull:
		return "null"
	case KindBool:
		return "boolean"
	case KindNumber:
		return "number"
	case KindString:
		return "string"
	case KindArray:
		return "array"
	case KindObject:
		return "object"
	case KindFunction:
		return "function"
	}
	return "unknown"
}

// Value 是 gojs 里的一个值。
//
// 用 interface 而不是 tagged struct：解释器里到处是 type switch，接口形式写起来
// 更直白；数字/字符串这些基础类型在 Go 里本身就能直接装进接口，不做额外装箱。
//
// 注意没有 undefined：所有「没有值」的情况都是 Null（手册里已明确）。
type Value interface {
	Kind() Kind
	// String 按 JS 的规则转成字符串（数字走 FormatNumber，数组逗号连接）。
	String() string
	// Truthy 是条件判断里的真值：0、""、null、NaN 为假，其余为真。
	Truthy() bool
	// Float 转成数字：字符串解析，null 是 0，解析失败是 NaN。
	Float() float64
}

// ---------- null ----------

// NullT 是 null 的类型。用空结构体 + 单例，任何 Null 都相等。
type NullT struct{}

// Null 是唯一的 null 值。
var Null = NullT{}

func (NullT) Kind() Kind     { return KindNull }
func (NullT) String() string { return "null" }
func (NullT) Truthy() bool   { return false }
func (NullT) Float() float64 { return 0 }

// ---------- 布尔 ----------

type Bool bool

func (Bool) Kind() Kind { return KindBool }
func (b Bool) String() string {
	if b {
		return "true"
	}
	return "false"
}
func (b Bool) Truthy() bool { return bool(b) }
func (b Bool) Float() float64 {
	if b {
		return 1
	}
	return 0
}

// ---------- 数字 ----------

type Number float64

func (Number) Kind() Kind            { return KindNumber }
func (n Number) String() string      { return FormatNumber(float64(n)) }
func (n Number) Truthy() bool        { return n != 0 && !isNaN(float64(n)) }
func (n Number) Float() float64      { return float64(n) }

// ---------- 字符串 ----------

type String string

func (String) Kind() Kind       { return KindString }
func (s String) String() string { return string(s) }
func (s String) Truthy() bool   { return s != "" }
func (s String) Float() float64 { return parseNumber(string(s)) }

// ---------- 数组 ----------

// Array 是 JS 的数组：有序、可增长。
type Array struct {
	Items []Value
}

func NewArray(vs ...Value) *Array {
	return &Array{Items: vs}
}

func (*Array) Kind() Kind { return KindArray }

// String 按 JS 的 Array.prototype.toString：逗号连接，null 变成空串。
// 所以 [1, null, 2] 是 "1,,2"，而不是 "1,null,2"。
func (a *Array) String() string {
	if len(a.Items) == 0 {
		return ""
	}
	parts := make([]string, len(a.Items))
	for i, v := range a.Items {
		if v == nil || v.Kind() == KindNull {
			parts[i] = ""
			continue
		}
		parts[i] = v.String()
	}
	return strings.Join(parts, ",")
}

func (a *Array) Truthy() bool   { return true } // 空数组也是真
func (a *Array) Float() float64 { return parseNumber(a.String()) }

// Len 是数组长度。
func (a *Array) Len() int { return len(a.Items) }

// Push 在末尾追加，返回新长度。
func (a *Array) Push(vs ...Value) int {
	a.Items = append(a.Items, vs...)
	return len(a.Items)
}

// Get 取第 i 个元素，越界返回 Null。
func (a *Array) Get(i int) Value {
	if i < 0 || i >= len(a.Items) {
		return Null
	}
	return a.Items[i]
}

// Set 写第 i 个元素，越界时按 JS 规则用空位补齐（补的是 Null，不是 undefined）。
func (a *Array) Set(i int, v Value) {
	if i < 0 {
		return
	}
	for len(a.Items) <= i {
		a.Items = append(a.Items, Null)
	}
	a.Items[i] = v
}

// ---------- 对象 ----------

// Object 是 JS 的对象：键值对，保持插入顺序。
//
// 为什么不用 map 直接当对象：JS 的对象遍历顺序是有规定的（字符串键按插入顺序），
// 而 Go 的 map 遍历是随机的。Object.keys 的输出顺序会直接影响脚本行为，
// 所以另存一份 keys 来维持顺序。
type Object struct {
	keys []string
	vals map[string]Value
	// lazy 是"取的时候才算"的键（宿主用：db.table.<表名> 有几百张表时，
	// 没必要为每张表预先建一个构造器）。
	//
	// 它只影响取值时机，对脚本是透明的：Keys() 里有它、Has() 认它、
	// Get() 第一次访问后就把结果缓存进 vals —— 之后和普通键没区别。
	lazy map[string]func() Value
}

func NewObject() *Object {
	return &Object{vals: make(map[string]Value)}
}

func (*Object) Kind() Kind { return KindObject }

func (o *Object) String() string { return "[object Object]" }
func (o *Object) Truthy() bool   { return true }
func (o *Object) Float() float64 { return parseNumber(o.String()) }

// Get 取键；不存在返回 Null（不是 undefined）。
func (o *Object) Get(k string) Value {
	if o == nil || o.vals == nil {
		return Null
	}
	if v, ok := o.vals[k]; ok && v != nil {
		return v
	}
	if fn, ok := o.lazy[k]; ok {
		v := fn()
		if v == nil {
			v = Null
		}
		// 算一次就缓存：同一个对象上反复取不重复构造
		if o.vals == nil {
			o.vals = make(map[string]Value)
		}
		o.vals[k] = v
		delete(o.lazy, k)
		return v
	}
	return Null
}

// Has 判断键是否存在（区分「值为 null」和「没有这个键」）。
func (o *Object) Has(k string) bool {
	if o == nil || o.vals == nil {
		return false
	}
	if _, ok := o.vals[k]; ok {
		return true
	}
	_, ok := o.lazy[k]
	return ok
}

// Set 写入键，新键追加到顺序末尾。
func (o *Object) Set(k string, v Value) {
	if o.vals == nil {
		o.vals = make(map[string]Value)
	}
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	if v == nil {
		v = Null
	}
	o.vals[k] = v
}

// SetLazy 登记一个"第一次取时才计算"的键。
//
// 用途：db.table.<表名> 这类"数量不定、构造又不便宜"的成员。全量 Set 的话，
// 一个请求要为每张表建一个构造器（几十个闭包 × 表数），而脚本通常只碰一张表。
//
// 注意：取值后会变成普通键（缓存），所以这个函数不该被用来实现"每次取都变"的东西。
func (o *Object) SetLazy(k string, fn func() Value) {
	if o.lazy == nil {
		o.lazy = make(map[string]func() Value)
	}
	if _, ok := o.vals[k]; !ok {
		if _, dup := o.lazy[k]; !dup {
			o.keys = append(o.keys, k)
		}
	}
	o.lazy[k] = fn
}

// Delete 删键，返回是否真的存在过。
func (o *Object) Delete(k string) bool {
	if o == nil || o.vals == nil {
		return false
	}
	if _, ok := o.vals[k]; !ok {
		return false
	}
	delete(o.vals, k)
	delete(o.lazy, k)
	for i, key := range o.keys {
		if key == k {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			break
		}
	}
	return true
}

// Keys 返回键的副本（调用方随便改，不影响对象）。
func (o *Object) Keys() []string {
	if o == nil {
		return nil
	}
	out := make([]string, len(o.keys))
	copy(out, o.keys)
	return out
}

// ---------- 函数 ----------

// Function 是函数值。
//
// 两种形态：宿主/内置函数只有 Native；脚本里写的箭头函数有 Params/Body/Env。
// 用同一个类型而不是两个，是为了让「调用」只有一条路径 —— 脚本里拿到
// Object.keys 和自己写的箭头函数，调法完全一样。
type Function struct {
	Name string
	// Native 是 Go 侧的实现。参数按位置传，返回值和错误都是 gojs 类型。
	Native func(args []Value) (Value, error)

	// 下面四个是脚本函数（箭头函数）的形态。
	Params   []string
	Body     []Stmt // 花括号体
	ExprBody Expr   // 单表达式体
	// Rest 非空表示参数表末尾有 `...rest`：多出来的实参收进一个数组。
	Rest string
	// Env 是定义时的作用域 —— 闭包就是靠它把外层变量带走的。
	Env *Scope
}

func (*Function) Kind() Kind { return KindFunction }

func (f *Function) String() string {
	name := f.Name
	if name == "" {
		name = "anonymous"
	}
	if f.Native != nil {
		return "function " + name + "() { [native code] }"
	}
	return "function " + name + "(" + strings.Join(f.Params, ", ") + ") { ... }"
}
func (f *Function) Truthy() bool   { return true }
func (f *Function) Float() float64 { return parseNumber(f.String()) }

// 注意：没有 Function.Call。调用只走解释器的 Interp.call —— 那里要管超时、
// 递归深度、调用栈补帧，多一个入口就多一条会漏掉这些的路径。

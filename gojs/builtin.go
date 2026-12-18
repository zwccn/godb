package gojs

import (
	"crypto/hmac"
	"crypto/md5"
	crand "crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	matrand "math/rand"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// NewNative 把 Go 函数包装成 gojs 的函数值（宿主注入 db.query 之类要用）。
func NewNative(name string, fn func(args []Value) (Value, error)) *Function {
	return &Function{Name: name, Native: fn}
}

// ParseJSON 解析 JSON，保持键的顺序。宿主用它实现 Request.BodyJSON()。
func ParseJSON(s string) (Value, error) { return decodeJSON(s) }

// nativeMethod 把一个 Go 函数包装成 gojs 的函数值。
//
// 内置方法都走这里：它们拿不到位置信息，出错时由调用点（解释器）补位置。
func nativeMethod(name string, fn func(args []Value) (Value, error)) *Function {
	return &Function{Name: name, Native: fn}
}

// argString 取第 i 个实参的字符串形式，缺了就是 ""。
func argString(args []Value, i int) string {
	if i >= len(args) {
		return ""
	}
	return toString(args[i])
}

// argValue 取第 i 个实参，缺了就是 null。
func argValue(args []Value, i int) Value {
	if i >= len(args) {
		return Null
	}
	return args[i]
}

// argInt 取第 i 个实参的整数值，缺了（或非数字）用 def。
func argInt(args []Value, i int, def int) int {
	if i >= len(args) || args[i].Kind() != KindNumber {
		return def
	}
	return int(args[i].Float())
}

// installBuiltins 装上全部内置对象。
func installBuiltins(in *Interp) {
	g := in.globals

	// ---- 常量 ----
	// NaN / Infinity 是名字不是关键字，脚本里可以直接用（手册的类型表里有 NaN）
	g.Set("NaN", Number(math.NaN()))
	g.Set("Infinity", Number(math.Inf(1)))

	// ---- Number(x) / String(x) ----
	g.Set("Number", nativeMethod("Number", func(args []Value) (Value, error) {
		if len(args) == 0 {
			return Number(0), nil
		}
		return Number(toNumber(args[0])), nil
	}))
	g.Set("String", nativeMethod("String", func(args []Value) (Value, error) {
		if len(args) == 0 {
			return String(""), nil
		}
		return String(toString(args[0])), nil
	}))

	// ---- Object ----
	obj := NewObject()
	obj.Set("keys", nativeMethod("keys", func(args []Value) (Value, error) {
		o, ok := argValue(args, 0).(*Object)
		if !ok {
			return NewArray(), nil // 非对象给空数组，和 JS 一致
		}
		items := make([]Value, 0, len(o.Keys()))
		for _, k := range o.Keys() {
			items = append(items, String(k))
		}
		return &Array{Items: items}, nil
	}))
	obj.Set("values", nativeMethod("values", func(args []Value) (Value, error) {
		o, ok := argValue(args, 0).(*Object)
		if !ok {
			return NewArray(), nil
		}
		items := make([]Value, 0, len(o.Keys()))
		for _, k := range o.Keys() {
			items = append(items, o.Get(k))
		}
		return &Array{Items: items}, nil
	}))
	obj.Set("entries", nativeMethod("entries", func(args []Value) (Value, error) {
		o, ok := argValue(args, 0).(*Object)
		if !ok {
			return NewArray(), nil
		}
		items := make([]Value, 0, len(o.Keys()))
		for _, k := range o.Keys() {
			items = append(items, NewArray(String(k), o.Get(k)))
		}
		return &Array{Items: items}, nil
	}))
	obj.Set("assign", nativeMethod("assign", func(args []Value) (Value, error) {
		target, ok := argValue(args, 0).(*Object)
		if !ok {
			return Null, fmt.Errorf("Object.assign 的第一个参数必须是对象")
		}
		for _, src := range args[1:] {
			so, ok := src.(*Object)
			if !ok {
				continue
			}
			for _, k := range so.Keys() {
				target.Set(k, so.Get(k))
			}
		}
		return target, nil
	}))
	g.Set("Object", obj)

	// ---- Array（不带构造函数，只要 isArray）----
	arr := NewObject()
	arr.Set("isArray", nativeMethod("isArray", func(args []Value) (Value, error) {
		_, ok := argValue(args, 0).(*Array)
		return Bool(ok), nil
	}))
	g.Set("Array", arr)

	// ---- Math ----
	m := NewObject()
	// 注意：**不能用 Go 的 math.Round**。它对 .5 是"远离零"取整
	// （-2.5 → -3），而 JS 的 Math.round 是"向 +∞ 取整"（-2.5 → -2）。
	// 这个差别是对比 node 输出才发现的 —— 这种"看着都对"的地方最容易漏。
	m.Set("round", mathFn("round", jsRound))
	m.Set("floor", mathFn("floor", math.Floor))
	m.Set("ceil", mathFn("ceil", math.Ceil))
	m.Set("abs", mathFn("abs", math.Abs))
	m.Set("max", nativeMethod("max", func(args []Value) (Value, error) {
		if len(args) == 0 {
			return Number(math.Inf(-1)), nil
		}
		out := toNumber(args[0])
		for _, a := range args[1:] {
			if n := toNumber(a); n > out || math.IsNaN(n) {
				out = n
			}
		}
		return Number(out), nil
	}))
	m.Set("min", nativeMethod("min", func(args []Value) (Value, error) {
		if len(args) == 0 {
			return Number(math.Inf(1)), nil
		}
		out := toNumber(args[0])
		for _, a := range args[1:] {
			if n := toNumber(a); n < out || math.IsNaN(n) {
				out = n
			}
		}
		return Number(out), nil
	}))
	m.Set("random", nativeMethod("random", func([]Value) (Value, error) {
		return Number(matrand.Float64()), nil
	}))
	g.Set("Math", m)

	// ---- JSON ----
	j := NewObject()
	j.Set("stringify", nativeMethod("stringify", func(args []Value) (Value, error) {
		v := argValue(args, 0)
		indent := jsonIndentArg(argValue(args, 2)) // 第二参数 replacer 忽略
		var b strings.Builder
		if indent == "" {
			if err := encodeJSON(&b, v, map[interface{}]bool{}); err != nil {
				return Null, err
			}
		} else if err := encodeJSONIndent(&b, v, map[interface{}]bool{}, indent, 0); err != nil {
			return Null, err
		}
		return String(b.String()), nil
	}))
	j.Set("parse", nativeMethod("parse", func(args []Value) (Value, error) {
		v, err := decodeJSON(argString(args, 0))
		if err != nil {
			// 手册里写的：解析失败返回 null，不抛错。
			// 这也是"没有 try/catch"之后唯一能用的形态。
			return Null, nil
		}
		return v, nil
	}))
	g.Set("JSON", j)

	// ---- console ----
	c := NewObject()
	logAt := func(level string) func(args []Value) (Value, error) {
		return func(args []Value) (Value, error) {
			parts := make([]string, 0, len(args))
			for _, a := range args {
				parts = append(parts, consoleText(a))
			}
			if in.logf != nil {
				in.logf(level, strings.Join(parts, " "), Pos{})
			}
			return Null, nil
		}
	}
	c.Set("log", nativeMethod("log", logAt("info")))
	c.Set("warn", nativeMethod("warn", logAt("warn")))
	c.Set("error", nativeMethod("error", logAt("error")))
	g.Set("console", c)

	// ---- Crypto（P0）----
	// 全部走 Go 标准库 crypto/*，纯 Go、零第三方依赖、跨平台一致。
	// 约定：输入/输出都是字符串（hex 或 base64 文本），符合 gojs"字符串进出"的风格；
	// 解析失败不抛错而是返回 null（和 JSON.parse 一致 —— 这里没有 try/catch）。
	g.Set("Crypto", buildCrypto())

	// ---- URI 编解码（P0）----
	// 对齐浏览器同名全局：编码用 QueryEscape/PathEscape，解码失败返回 null。
	g.Set("encodeURIComponent", nativeMethod("encodeURIComponent", func(args []Value) (Value, error) {
		return String(url.QueryEscape(argString(args, 0))), nil
	}))
	g.Set("decodeURIComponent", nativeMethod("decodeURIComponent", func(args []Value) (Value, error) {
		s, err := url.QueryUnescape(argString(args, 0))
		if err != nil {
			return Null, nil // 不合法转义序列 → null，不打断脚本
		}
		return String(s), nil
	}))
}

// buildCrypto 造 Crypto 内置对象。
//
// 方法清单（都返回字符串，除了 timingSafeEqual 返回布尔）：
//
//	md5 / sha1 / sha256 / sha512(s)  → 小写 hex
//	hmacSha256(key, msg)             → 小写 hex（Webhook / API 验签）
//	base64Encode / base64Decode(s)   → base64 文本 / null
//	base64UrlEncode / base64UrlDecode(s) → URL 安全版（去掉 =，+/ 换成 -_）
//	randomBytes(n)                   → n 字节的 hex（密码学安全随机）
//	uuid()                           → UUID v4 字符串
//	timingSafeEqual(a, b)            → 常量时间比较，签名比对用
//
// 刻意**不做** AES 加解密：密钥/IV/模式的管理比算法本身更容易出错，
// 教学级语言里放一把容易误用的枪，不如不放（见方案讨论的原则）。
func buildCrypto() *Object {
	c := NewObject()

	c.Set("md5", nativeMethod("md5", func(args []Value) (Value, error) {
		h := md5.New()
		h.Write([]byte(argString(args, 0)))
		return String(hex.EncodeToString(h.Sum(nil))), nil
	}))
	c.Set("sha1", nativeMethod("sha1", func(args []Value) (Value, error) {
		h := sha1.New()
		h.Write([]byte(argString(args, 0)))
		return String(hex.EncodeToString(h.Sum(nil))), nil
	}))
	c.Set("sha256", nativeMethod("sha256", func(args []Value) (Value, error) {
		h := sha256.New()
		h.Write([]byte(argString(args, 0)))
		return String(hex.EncodeToString(h.Sum(nil))), nil
	}))
	c.Set("sha512", nativeMethod("sha512", func(args []Value) (Value, error) {
		h := sha512.New()
		h.Write([]byte(argString(args, 0)))
		return String(hex.EncodeToString(h.Sum(nil))), nil
	}))
	c.Set("hmacSha256", nativeMethod("hmacSha256", func(args []Value) (Value, error) {
		h := hmac.New(sha256.New, []byte(argString(args, 0)))
		h.Write([]byte(argString(args, 1)))
		return String(hex.EncodeToString(h.Sum(nil))), nil
	}))

	c.Set("base64Encode", nativeMethod("base64Encode", func(args []Value) (Value, error) {
		return String(base64.StdEncoding.EncodeToString([]byte(argString(args, 0)))), nil
	}))
	c.Set("base64Decode", nativeMethod("base64Decode", func(args []Value) (Value, error) {
		b, err := base64.StdEncoding.DecodeString(argString(args, 0))
		if err != nil {
			return Null, nil
		}
		return String(b), nil
	}))
	c.Set("base64UrlEncode", nativeMethod("base64UrlEncode", func(args []Value) (Value, error) {
		return String(base64.RawURLEncoding.EncodeToString([]byte(argString(args, 0)))), nil
	}))
	c.Set("base64UrlDecode", nativeMethod("base64UrlDecode", func(args []Value) (Value, error) {
		b, err := base64.RawURLEncoding.DecodeString(argString(args, 0))
		if err != nil {
			return Null, nil
		}
		return String(b), nil
	}))

	// randomBytes(n)：n 是字节数，夹到 [1, 1024]，避免一次申请过大。
	c.Set("randomBytes", nativeMethod("randomBytes", func(args []Value) (Value, error) {
		n := argInt(args, 0, 16)
		if n < 1 {
			n = 1
		}
		if n > 1024 {
			n = 1024
		}
		buf := make([]byte, n)
		if _, err := crand.Read(buf); err != nil {
			return Null, fmt.Errorf("Crypto.randomBytes 生成随机数失败: %v", err)
		}
		return String(hex.EncodeToString(buf)), nil
	}))

	// uuid()：RFC 4122 v4，版本位=4、variant=10。
	c.Set("uuid", nativeMethod("uuid", func([]Value) (Value, error) {
		b := make([]byte, 16)
		if _, err := crand.Read(b); err != nil {
			return Null, fmt.Errorf("Crypto.uuid 生成随机数失败: %v", err)
		}
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		return String(fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])), nil
	}))

	// timingSafeEqual(a, b)：比较两个字符串的字节，长度不同直接 false。
	c.Set("timingSafeEqual", nativeMethod("timingSafeEqual", func(args []Value) (Value, error) {
		a, b := []byte(argString(args, 0)), []byte(argString(args, 1))
		if len(a) != len(b) {
			return Bool(false), nil
		}
		return Bool(subtle.ConstantTimeCompare(a, b) == 1), nil
	}))

	return c
}

// jsRound 是 JS 的 Math.round：.5 时向 +∞ 取整。
func jsRound(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return f
	}
	return math.Floor(f + 0.5)
}

func mathFn(name string, fn func(float64) float64) *Function {
	return nativeMethod(name, func(args []Value) (Value, error) {
		return Number(fn(toNumber(argValue(args, 0)))), nil
	})
}

// consoleText 决定 console.log 里一个值怎么显示。
//
// 对象和数组用 JSON 而不是 "[object Object]"：日志是给人看数值的，
// 打印一个 [object Object] 等于什么都没打。
func consoleText(v Value) string {
	switch v.Kind() {
	case KindObject, KindArray:
		var b strings.Builder
		if err := encodeJSON(&b, v, map[interface{}]bool{}); err == nil {
			return b.String()
		}
		return v.String()
	}
	return toString(v)
}

// ---- 数组方法（M1-18）----

func arrayMethod(in *Interp, a *Array, name string) *Function {
	switch name {
	case "push":
		return nativeMethod("push", func(args []Value) (Value, error) {
			return Number(a.Push(args...)), nil
		})
	case "pop":
		return nativeMethod("pop", func([]Value) (Value, error) {
			if a.Len() == 0 {
				return Null, nil
			}
			v := a.Items[a.Len()-1]
			a.Items = a.Items[:a.Len()-1]
			return v, nil
		})
	case "shift":
		return nativeMethod("shift", func([]Value) (Value, error) {
			if a.Len() == 0 {
				return Null, nil
			}
			v := a.Items[0]
			a.Items = a.Items[1:]
			return v, nil
		})
	case "unshift":
		return nativeMethod("unshift", func(args []Value) (Value, error) {
			a.Items = append(append([]Value{}, args...), a.Items...)
			return Number(a.Len()), nil
		})
	case "indexOf":
		return nativeMethod("indexOf", func(args []Value) (Value, error) {
			want := argValue(args, 0)
			for i, v := range a.Items {
				if strictEqual(v, want) {
					return Number(i), nil
				}
			}
			return Number(-1), nil
		})
	case "includes":
		return nativeMethod("includes", func(args []Value) (Value, error) {
			// 和 indexOf 的差别只有一处，但很关键：includes 认为 NaN 等于 NaN
			// （[NaN].includes(NaN) 是 true，indexOf 给 -1）。
			want := argValue(args, 0)
			from := 0
			if len(args) > 1 {
				from = argInt(args, 1, 0)
				if from < 0 {
					from += a.Len()
					if from < 0 {
						from = 0
					}
				}
			}
			for i := from; i < a.Len(); i++ {
				if sameValueZero(a.Items[i], want) {
					return Bool(true), nil
				}
			}
			return Bool(false), nil
		})
	case "toString":
		return nativeMethod("toString", func(args []Value) (Value, error) {
			return String(a.String()), nil
		})
	case "join":
		return nativeMethod("join", func(args []Value) (Value, error) {
			sep := ","
			if len(args) > 0 && args[0].Kind() != KindNull {
				sep = toString(args[0])
			}
			parts := make([]string, len(a.Items))
			for i, v := range a.Items {
				if v.Kind() == KindNull {
					parts[i] = ""
				} else {
					parts[i] = toString(v)
				}
			}
			return String(strings.Join(parts, sep)), nil
		})
	case "slice":
		return nativeMethod("slice", func(args []Value) (Value, error) {
			n := a.Len()
			from := clampIndex(argInt(args, 0, 0), n)
			to := n
			if len(args) > 1 && args[1].Kind() != KindNull {
				to = clampIndex(argInt(args, 1, n), n)
			}
			if to < from {
				to = from
			}
			out := make([]Value, to-from)
			copy(out, a.Items[from:to])
			return &Array{Items: out}, nil
		})
	case "concat":
		return nativeMethod("concat", func(args []Value) (Value, error) {
			out := make([]Value, len(a.Items))
			copy(out, a.Items)
			for _, v := range args {
				// 数组会被摊平一层，其它值直接追加 —— 和 JS 一致
				if other, ok := v.(*Array); ok {
					out = append(out, other.Items...)
				} else {
					out = append(out, v)
				}
			}
			return &Array{Items: out}, nil
		})

	// ---- 高阶方法：回调是脚本函数，所以要走解释器调用 ----

	case "forEach":
		return nativeMethod("forEach", func(args []Value) (Value, error) {
			for i, v := range a.Items {
				if _, err := in.callBack(argValue(args, 0), v, i, a); err != nil {
					return Null, err
				}
			}
			return Null, nil
		})
	case "map":
		return nativeMethod("map", func(args []Value) (Value, error) {
			out := make([]Value, len(a.Items))
			for i, v := range a.Items {
				r, err := in.callBack(argValue(args, 0), v, i, a)
				if err != nil {
					return Null, err
				}
				out[i] = r
			}
			return &Array{Items: out}, nil
		})
	case "filter":
		return nativeMethod("filter", func(args []Value) (Value, error) {
			out := []Value{}
			for i, v := range a.Items {
				r, err := in.callBack(argValue(args, 0), v, i, a)
				if err != nil {
					return Null, err
				}
				if toBool(r) {
					out = append(out, v)
				}
			}
			return &Array{Items: out}, nil
		})
	case "find":
		return nativeMethod("find", func(args []Value) (Value, error) {
			for i, v := range a.Items {
				r, err := in.callBack(argValue(args, 0), v, i, a)
				if err != nil {
					return Null, err
				}
				if toBool(r) {
					return v, nil
				}
			}
			return Null, nil // 找不到就是 null（没有 undefined）
		})
	case "findIndex":
		return nativeMethod("findIndex", func(args []Value) (Value, error) {
			for i, v := range a.Items {
				r, err := in.callBack(argValue(args, 0), v, i, a)
				if err != nil {
					return Null, err
				}
				if toBool(r) {
					return Number(i), nil
				}
			}
			return Number(-1), nil
		})
	case "some":
		return nativeMethod("some", func(args []Value) (Value, error) {
			for i, v := range a.Items {
				r, err := in.callBack(argValue(args, 0), v, i, a)
				if err != nil {
					return Null, err
				}
				if toBool(r) {
					return Bool(true), nil
				}
			}
			return Bool(false), nil
		})
	case "every":
		return nativeMethod("every", func(args []Value) (Value, error) {
			for i, v := range a.Items {
				r, err := in.callBack(argValue(args, 0), v, i, a)
				if err != nil {
					return Null, err
				}
				if !toBool(r) {
					return Bool(false), nil
				}
			}
			return Bool(true), nil
		})
	case "reduce":
		return nativeMethod("reduce", func(args []Value) (Value, error) {
			cb := argValue(args, 0)
			var acc Value
			start := 0
			if len(args) > 1 {
				acc = args[1]
			} else {
				if a.Len() == 0 {
					return Null, fmt.Errorf("reduce 对空数组必须给初始值")
				}
				acc = a.Items[0]
				start = 1
			}
			for i := start; i < a.Len(); i++ {
				r, err := in.call(cb, []Value{acc, a.Items[i], Number(i), a}, Pos{})
				if err != nil {
					return Null, err
				}
				acc = r
			}
			return acc, nil
		})
	case "sort":
		return nativeMethod("sort", func(args []Value) (Value, error) {
			// **必须给比较函数**。JS 默认按字符串序排，`[10, 9].sort()` 得到
			// [10, 9]，这是最经典的坑之一 —— 我们宁可在这里报错，也不让人
			// 写出"看着排了其实没排"的代码。
			if len(args) == 0 || args[0].Kind() != KindFunction {
				return Null, fmt.Errorf("sort 必须给比较函数，比如 a.sort((x, y) => x - y)")
			}
			cb := args[0]
			var sortErr error
			// 稳定排序：比较函数拿到的顺序要可预期
			sortSliceStable(a.Items, func(x, y Value) bool {
				if sortErr != nil {
					return false
				}
				v, err := in.call(cb, []Value{x, y}, Pos{})
				if err != nil {
					sortErr = err
					return false
				}
				return toNumber(v) < 0
			})
			if sortErr != nil {
				return Null, sortErr
			}
			return a, nil
		})

	// ---- M2-13 补齐 ----

	case "reverse":
		return nativeMethod("reverse", func([]Value) (Value, error) {
			// 就地反转并返回**同一个**数组（JS 的行为是就地改，不是返回副本）
			for i, j := 0, len(a.Items)-1; i < j; i, j = i+1, j-1 {
				a.Items[i], a.Items[j] = a.Items[j], a.Items[i]
			}
			return a, nil
		})
	case "splice":
		return nativeMethod("splice", func(args []Value) (Value, error) {
			// splice(start, deleteCount, ...items)：就地删除并插入，返回被删的那些。
			// 这是 JS 里最容易记错参数的方法，所以三个参数都按它的规则来：
			// start 可以是负数（从末尾数），deleteCount 省略 = 删到尾。
			n := len(a.Items)
			start := clampIndex(argInt(args, 0, 0), n)
			del := n - start
			if len(args) > 1 {
				del = argInt(args, 1, 0)
				if del < 0 {
					del = 0
				}
				if start+del > n {
					del = n - start
				}
			}
			removed := NewArray()
			removed.Items = append(removed.Items, a.Items[start:start+del]...)

			var ins []Value
			if len(args) > 2 {
				ins = append(ins, args[2:]...)
			}
			out := make([]Value, 0, n-del+len(ins))
			out = append(out, a.Items[:start]...)
			out = append(out, ins...)
			out = append(out, a.Items[start+del:]...)
			a.Items = out
			return removed, nil
		})
	case "flat":
		return nativeMethod("flat", func(args []Value) (Value, error) {
			depth := 1
			if len(args) > 0 && args[0].Kind() != KindNull {
				depth = argInt(args, 0, 1)
			}
			out := NewArray()
			flattenInto(out, a.Items, depth)
			return out, nil
		})
	}
	return nil
}

// flattenInto 把 items 按深度展开进 out。
func flattenInto(out *Array, items []Value, depth int) {
	for _, it := range items {
		if sub, ok := it.(*Array); ok && depth > 0 {
			flattenInto(out, sub.Items, depth-1)
			continue
		}
		out.Items = append(out.Items, it)
	}
}

// callBack 调用一个数组回调（forEach/map/filter 等），参数是 (元素, 下标, 数组)。
func (in *Interp) callBack(cb Value, elem Value, idx int, arr *Array) (Value, error) {
	return in.call(cb, []Value{elem, Number(idx), arr}, Pos{})
}

// sortSliceStable 是 sort.SliceStable 的薄封装，比较函数返回 bool。
func sortSliceStable(items []Value, less func(a, b Value) bool) {
	sort.SliceStable(items, func(i, j int) bool { return less(items[i], items[j]) })
}

// clampIndex 把 slice 的负下标折成正的，并夹到 [0, n]。
func clampIndex(i, n int) int {
	if i < 0 {
		i += n
	}
	if i < 0 {
		return 0
	}
	if i > n {
		return n
	}
	return i
}

// ---- 字符串方法（M1-19）----
//
// 下标一律按**字符**（rune）算，不按 UTF-16 单元。代价是 `"😀".length` 是 1
// 而不是 JS 的 2，好处是 substring 永远不会把中文/emoji 从中间切开 ——
// 对一个要处理中文数据的库，后者重要得多（见实施清单 R2）。

func stringMethod(s string, name string) *Function {
	switch name {
	case "charAt":
		return nativeMethod("charAt", func(args []Value) (Value, error) {
			rs := []rune(s)
			i := argInt(args, 0, 0)
			if i < 0 || i >= len(rs) {
				return String(""), nil
			}
			return String(string(rs[i])), nil
		})
	case "indexOf":
		return nativeMethod("indexOf", func(args []Value) (Value, error) {
			sub := argString(args, 0)
			byteIdx := strings.Index(s, sub)
			if byteIdx < 0 {
				return Number(-1), nil
			}
			// 转成字符下标：脚本里的下标语义是字符
			return Number(utf8.RuneCountInString(s[:byteIdx])), nil
		})
	case "substring":
		return nativeMethod("substring", func(args []Value) (Value, error) {
			rs := []rune(s)
			n := len(rs)
			from := clampIndex(argInt(args, 0, 0), n)
			to := n
			if len(args) > 1 && args[1].Kind() != KindNull {
				to = clampIndex(argInt(args, 1, n), n)
			}
			// JS 的 substring：两个参数顺序反了会自动交换（和 slice 不同）
			if from > to {
				from, to = to, from
			}
			return String(string(rs[from:to])), nil
		})
	case "toUpperCase":
		return nativeMethod("toUpperCase", func([]Value) (Value, error) {
			return String(strings.ToUpper(s)), nil
		})
	case "toLowerCase":
		return nativeMethod("toLowerCase", func([]Value) (Value, error) {
			return String(strings.ToLower(s)), nil
		})
	case "trim":
		return nativeMethod("trim", func([]Value) (Value, error) {
			return String(strings.TrimSpace(s)), nil
		})

	// ---- M2-14 补齐 ----

	case "slice":
		return nativeMethod("slice", func(args []Value) (Value, error) {
			rs := []rune(s)
			n := len(rs)
			from := clampIndex(argInt(args, 0, 0), n)
			to := n
			if len(args) > 1 && args[1].Kind() != KindNull {
				to = clampIndex(argInt(args, 1, n), n)
			}
			// slice 与 substring 的区别：顺序反了**不交换**，直接是空串
			if from > to {
				return String(""), nil
			}
			return String(string(rs[from:to])), nil
		})
	case "split":
		return nativeMethod("split", func(args []Value) (Value, error) {
			sep := argString(args, 0)
			out := NewArray()
			if sep == "" {
				// 空分隔符 = 逐字符（按 rune，不把中文切开）
				for _, r := range s {
					out.Items = append(out.Items, String(string(r)))
				}
				return out, nil
			}
			for _, part := range strings.Split(s, sep) {
				out.Items = append(out.Items, String(part))
			}
			return out, nil
		})
	case "replace":
		return nativeMethod("replace", func(args []Value) (Value, error) {
			// 只支持字符串替换（不做正则），且**只换第一个**，与 JS 一致。
			// 要全换就写 replaceAll。
			if len(args) < 2 {
				return Null, fmt.Errorf("replace 需要两个参数：要找的、换成什么")
			}
			return String(strings.Replace(s, argString(args, 0), argString(args, 1), 1)), nil
		})
	case "replaceAll":
		return nativeMethod("replaceAll", func(args []Value) (Value, error) {
			if len(args) < 2 {
				return Null, fmt.Errorf("replaceAll 需要两个参数：要找的、换成什么")
			}
			return String(strings.ReplaceAll(s, argString(args, 0), argString(args, 1))), nil
		})
	case "includes":
		return nativeMethod("includes", func(args []Value) (Value, error) {
			return Bool(strings.Contains(s, argString(args, 0))), nil
		})
	case "startsWith":
		return nativeMethod("startsWith", func(args []Value) (Value, error) {
			return Bool(strings.HasPrefix(s, argString(args, 0))), nil
		})
	case "endsWith":
		return nativeMethod("endsWith", func(args []Value) (Value, error) {
			return Bool(strings.HasSuffix(s, argString(args, 0))), nil
		})
	case "padStart", "padEnd":
		left := name == "padStart"
		return nativeMethod(name, func(args []Value) (Value, error) {
			width := argInt(args, 0, 0)
			pad := " "
			if len(args) > 1 && args[1].Kind() != KindNull {
				pad = argString(args, 1)
			}
			cur := utf8.RuneCountInString(s)
			if width <= cur || pad == "" {
				return String(s), nil
			}
			need := width - cur
			// 填充串按需截断（"".repeat 语义），不能整段塞进去
			padRunes := []rune(pad)
			var b strings.Builder
			for i := 0; i < need; i++ {
				b.WriteRune(padRunes[i%len(padRunes)])
			}
			if left {
				return String(b.String() + s), nil
			}
			return String(s + b.String()), nil
		})
	case "repeat":
		return nativeMethod("repeat", func(args []Value) (Value, error) {
			n := argInt(args, 0, 0)
			if n < 0 || n > 1_000_000 {
				return Null, fmt.Errorf("repeat 的次数必须在 0 到 1000000 之间")
			}
			return String(strings.Repeat(s, n)), nil
		})
	}
	return nil
}

// ---- 数字方法 ----

func numberMethod(f float64, name string) *Function {
	switch name {
	case "toFixed":
		return nativeMethod("toFixed", func(args []Value) (Value, error) {
			n := argInt(args, 0, 0)
			if n < 0 || n > 20 {
				return Null, fmt.Errorf("toFixed 的位数必须在 0 到 20 之间")
			}
			return String(strconv.FormatFloat(f, 'f', n, 64)), nil
		})
	case "toString":
		return nativeMethod("toString", func([]Value) (Value, error) {
			return String(FormatNumber(f)), nil
		})
	}
	return nil
}

// ---- JSON 编解码（M1-21）----

// encodeJSON 手写序列化而不是用 encoding/json。
//
// 原因有两个：一是我们的 Value 不是 Go 的 map/slice，先转一道反而更绕；
// 二是**顺序**——Object 保持插入顺序，encoding/json 对 map 会按键排序，
// 序列化出来的对象字段顺序会和脚本里写的不一样，日志对不上。
func encodeJSON(b *strings.Builder, v Value, seen map[interface{}]bool) error {
	if v == nil {
		b.WriteString("null")
		return nil
	}
	switch x := v.(type) {
	case NullT:
		b.WriteString("null")
	case Bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case Number:
		f := float64(x)
		// JSON 没有 NaN / Infinity，规范要求写成 null
		if math.IsNaN(f) || math.IsInf(f, 0) {
			b.WriteString("null")
			return nil
		}
		b.WriteString(FormatNumber(f))
	case String:
		b.WriteString(jsonQuote(string(x)))
	case *Array:
		if seen[v] {
			return fmt.Errorf("Converting circular structure to JSON")
		}
		seen[v] = true
		defer delete(seen, v)
		b.WriteByte('[')
		for i, item := range x.Items {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := encodeJSON(b, item, seen); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case *Object:
		if seen[v] {
			return fmt.Errorf("Converting circular structure to JSON")
		}
		seen[v] = true
		defer delete(seen, v)
		b.WriteByte('{')
		for i, k := range x.Keys() {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(jsonQuote(k))
			b.WriteByte(':')
			if err := encodeJSON(b, x.Get(k), seen); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case *Function:
		// JS 里函数在 JSON 里会被丢掉（对象里的键消失）。这里给 null，
		// 因为我们的对象键在序列化时不会消失 —— 少一个键比多个 null 更难解释。
		b.WriteString("null")
	default:
		b.WriteString("null")
	}
	return nil
}

// jsonIndentArg 把 JSON.stringify 的第三参数 space 变成缩进串，对齐 JS 语义：
//
//   - 数字：0~10 个空格（负数当 0，超过 10 夹到 10）
//   - 字符串：直接用它，最多取前 10 个字符
//   - 其它 / 省略：不缩进
//
// JS 里 space 是字符串时只取前 10 个代码单元；这里按 rune 取前 10 个字符，
// 和其它字符串方法一致（中文不会被切一半）。
func jsonIndentArg(v Value) string {
	if v == nil || v.Kind() != KindNumber && v.Kind() != KindString {
		return ""
	}
	switch x := v.(type) {
	case Number:
		n := int(x.Float())
		if n <= 0 {
			return ""
		}
		if n > 10 {
			n = 10
		}
		return strings.Repeat(" ", n)
	case String:
		rs := []rune(string(x))
		if len(rs) > 10 {
			rs = rs[:10]
		}
		return string(rs)
	}
	return ""
}

// encodeJSONIndent 是带缩进的序列化，格式和 JS JSON.stringify(v, null, space) 一致：
//
//	{
//	  "a": 1,
//	  "b": [
//	    2
//	  ]
//	}
//
// 空对象/空数组保持 {} / []，不会撑成多行 —— 这一点最容易和"递归排版"写错。
func encodeJSONIndent(b *strings.Builder, v Value, seen map[interface{}]bool, indent string, depth int) error {
	newline := func() {
		b.WriteByte('\n')
		b.WriteString(strings.Repeat(indent, depth))
	}
	switch x := v.(type) {
	case *Array:
		if seen[v] {
			return fmt.Errorf("Converting circular structure to JSON")
		}
		seen[v] = true
		defer delete(seen, v)
		if len(x.Items) == 0 {
			b.WriteString("[]")
			return nil
		}
		b.WriteByte('[')
		for i, item := range x.Items {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
			b.WriteString(strings.Repeat(indent, depth+1))
			if err := encodeJSONIndent(b, item, seen, indent, depth+1); err != nil {
				return err
			}
		}
		newline()
		b.WriteByte(']')
	case *Object:
		if seen[v] {
			return fmt.Errorf("Converting circular structure to JSON")
		}
		seen[v] = true
		defer delete(seen, v)
		keys := x.Keys()
		if len(keys) == 0 {
			b.WriteString("{}")
			return nil
		}
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
			b.WriteString(strings.Repeat(indent, depth+1))
			b.WriteString(jsonQuote(k))
			b.WriteString(": ")
			if err := encodeJSONIndent(b, x.Get(k), seen, indent, depth+1); err != nil {
				return err
			}
		}
		newline()
		b.WriteByte('}')
	default:
		// 标量直接复用紧凑编码（数字/字符串/布尔/null/函数的规则完全一样）
		return encodeJSON(b, v, seen)
	}
	return nil
}

// jsonQuote 按 JSON 规范转义（不是 Go 的 %q：Go 会写出 \x7f 这种 JSON 不认的转义）。
func jsonQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// decodeJSON 解析 JSON 并保持**键的顺序**。
//
// 用 encoding/json 的 Token 流而不是 Unmarshal：Unmarshal 进 map 会丢顺序，
// 而 gojs 的对象是有序的（Object.keys 的输出顺序会影响脚本行为）。
func decodeJSON(s string) (Value, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	v, err := decodeJSONValue(dec)
	if err != nil {
		return Null, err
	}
	// 后面不能再有多余内容
	if dec.More() {
		return Null, fmt.Errorf("JSON 后面还有多余内容")
	}
	return v, nil
}

func decodeJSONValue(dec *json.Decoder) (Value, error) {
	tok, err := dec.Token()
	if err != nil {
		return Null, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := NewObject()
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return Null, err
				}
				key, _ := kt.(string)
				val, err := decodeJSONValue(dec)
				if err != nil {
					return Null, err
				}
				obj.Set(key, val)
			}
			if _, err := dec.Token(); err != nil { // 吃掉 '}'
				return Null, err
			}
			return obj, nil
		case '[':
			items := []Value{}
			for dec.More() {
				v, err := decodeJSONValue(dec)
				if err != nil {
					return Null, err
				}
				items = append(items, v)
			}
			if _, err := dec.Token(); err != nil { // 吃掉 ']'
				return Null, err
			}
			return &Array{Items: items}, nil
		}
		return Null, fmt.Errorf("意外的 JSON 分隔符 %v", t)
	case string:
		return String(t), nil
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return Null, err
		}
		return Number(f), nil
	case bool:
		return Bool(t), nil
	case nil:
		return Null, nil
	}
	return Null, fmt.Errorf("不支持的 JSON 值 %v", tok)
}

package gojs

import (
	"fmt"
	"strings"
)

// ToJSON 把值序列化成 JSON 文本。宿主写响应体用（Response.Json 背后就是它）。
//
// 和内置 JSON.stringify 走同一个编码器，所以两者的转义、数字格式、键顺序完全一致 ——
// 脚本里 JSON.stringify 出来的字符串和接口真正返回的字节不会有两套规则。
func ToJSON(v Value) (string, error) {
	var b strings.Builder
	if err := encodeJSON(&b, v, map[interface{}]bool{}); err != nil {
		return "", err
	}
	return b.String(), nil
}

// FromGo 把 Go 侧的值转成 gojs 的值。宿主用它把数据库行、请求头之类的数据搬进来。
//
// 只认几种确定的类型，其余一律转成字符串而不是 panic：宿主搬过来的东西
// 五花八门，报错要报在脚本能看懂的地方，而不是让整个请求 500。
func FromGo(v interface{}) Value {
	switch x := v.(type) {
	case nil:
		return Null
	case Value:
		// 已经是 gojs 值（宿主可能直接塞了 NewArray 之类）
		return x
	case bool:
		return Bool(x)
	case string:
		return String(x)
	case []byte:
		return String(string(x))
	case int:
		return Number(float64(x))
	case int8:
		return Number(float64(x))
	case int16:
		return Number(float64(x))
	case int32:
		return Number(float64(x))
	case int64:
		return Number(float64(x))
	case uint:
		return Number(float64(x))
	case uint8:
		return Number(float64(x))
	case uint16:
		return Number(float64(x))
	case uint32:
		return Number(float64(x))
	case uint64:
		return Number(float64(x))
	case float32:
		return Number(float64(x))
	case float64:
		return Number(x)
	case []interface{}:
		items := make([]Value, len(x))
		for i, e := range x {
			items[i] = FromGo(e)
		}
		return &Array{Items: items}
	case []string:
		items := make([]Value, len(x))
		for i, e := range x {
			items[i] = String(e)
		}
		return &Array{Items: items}
	case map[string]interface{}:
		obj := NewObject()
		for k, e := range x {
			obj.Set(k, FromGo(e))
		}
		return obj
	}
	return String(fmt.Sprint(v))
}

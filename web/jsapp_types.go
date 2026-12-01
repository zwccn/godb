package web

import (
	"fmt"
	"sort"
	"strings"

	"godb/db"
	"godb/gojs"
)

// 脚本里的两个类型工具：
//
//	const Employee = type("employees");        // 库表的行类型
//	const ApiUser  = type({ id: "number", name: "string" });
//	const u = as(ApiUser, JSON.parse(Request.Body));   // 不匹配 → null
//
// 为什么做成"类型当值"而不是加一个 `as` 关键字：
//   - 类型是个普通对象，所以能被赋值、传参、从模块导出；
//   - 因为它在运行期真实存在，as() 才能真的检查值，而不只是给编辑器看；
//   - 语法一个字都不用改（gojs 仍然 15 个关键字）。
//
// 两个函数的分工刻意不同：
//   - type() 出错就抛：那是**写错了代码**（表名/类型词拼错），必须当场看见；
//   - as() 失败只返回 null：那是**数据不合预期**，调用方自己决定怎么处理 ——
//     这也符合 gojs"没有 try/catch、靠返回值判断"的一贯写法。

// jsField 是类型里的一个字段。
type jsField struct {
	Name     string
	Kind     string // number / string / boolean / any / array
	Elem     string // Kind == array 时的元素类型
	Nullable bool   // 允许 null
}

// jsTypeWords 是允许出现在 type({...}) 里的类型词。
//
// 刻意只有五个：再多就变成 JSON Schema，和"半天上手"冲突。
var jsTypeWords = map[string]bool{
	"number": true, "string": true, "boolean": true, "any": true,
	"object": true, "array": true,
}

// typeObject 是 type(...) 造出来的那个值。
//
// 用普通对象而不是 Go 结构体：脚本侧要能读它（`Employee.table` 这类），
// 而且模块之间传递类型时不需要任何特殊处理。
func makeTypeObject(table string, fields []jsField) *gojs.Object {
	o := gojs.NewObject()
	o.Set("table", gojs.String(table))
	arr := &gojs.Array{Items: make([]gojs.Value, 0, len(fields))}
	for _, f := range fields {
		fo := gojs.NewObject()
		fo.Set("name", gojs.String(f.Name))
		fo.Set("kind", gojs.String(f.Kind))
		if f.Elem != "" {
			fo.Set("elem", gojs.String(f.Elem))
		}
		fo.Set("nullable", gojs.Bool(f.Nullable))
		arr.Items = append(arr.Items, fo)
	}
	o.Set("fields", arr)
	return o
}

// fieldsOf 从 type(...) 的结果里取字段表；不是类型对象时返回 nil。
func fieldsOf(v gojs.Value) ([]jsField, bool) {
	o, ok := v.(*gojs.Object)
	if !ok {
		return nil, false
	}
	arr, ok := o.Get("fields").(*gojs.Array)
	if !ok {
		return nil, false
	}
	out := make([]jsField, 0, arr.Len())
	for _, item := range arr.Items {
		fo, ok := item.(*gojs.Object)
		if !ok {
			return nil, false
		}
		f := jsField{
			Name:     string(textOf(fo.Get("name"))),
			Kind:     string(textOf(fo.Get("kind"))),
			Elem:     string(textOf(fo.Get("elem"))),
			Nullable: fo.Get("nullable") == gojs.Bool(true),
		}
		out = append(out, f)
	}
	return out, true
}

func textOf(v gojs.Value) gojs.String {
	if s, ok := v.(gojs.String); ok {
		return s
	}
	return ""
}

// pgKindOf 把库里的列类型翻成脚本侧**实际拿到**的 JS 类型。
//
// 和 gojs.d.ts 的映射必须一致（那边是给编辑器的，这边是运行期检查）：
// numeric 在脚本里是字符串，日期时间也是字符串。两边说法不同的话，
// 用户会看到"编辑器说 number、as() 说 string"这种自相矛盾。
func pgKindOf(pgType string, notNull bool) (kind string, nullable bool) {
	base := strings.ToLower(strings.TrimSpace(pgType))
	if i := strings.IndexByte(base, '('); i > 0 {
		base = strings.TrimSpace(base[:i])
	}
	switch base {
	case "smallint", "int2", "int", "int4", "integer", "bigint", "int8",
		"serial", "bigserial", "smallserial",
		"real", "float4", "double precision", "float8", "float":
		kind = "number"
	case "boolean", "bool":
		kind = "boolean"
	case "vector", "json", "jsonb", "array":
		kind = "any"
	case "numeric", "decimal", "date", "timestamp", "timestamptz",
		"time", "timetz", "interval":
		kind = "string"
	case "":
		kind = "any"
	default:
		kind = "string"
	}
	return kind, !notNull
}

// loadTableFields 按表名取字段表（大小写不敏感）。
func loadTableFields(d *db.DB, name string) (string, []jsField, error) {
	if d == nil {
		return "", nil, fmt.Errorf("type(%q)：这个实例没有数据库连接", name)
	}
	infos := d.Tables()
	var names []string
	for _, t := range infos {
		if strings.EqualFold(t.Name, name) {
			fields := make([]jsField, 0, len(t.Columns))
			for _, c := range t.Columns {
				kind, nullable := pgKindOf(c.Type, c.NotNull)
				fields = append(fields, jsField{Name: c.Name, Kind: kind, Nullable: nullable})
			}
			return t.Name, fields, nil
		}
		names = append(names, t.Name)
	}
	// 拼错了要说"你是不是想写 xxx"，否则只有一句"没有这张表"很难查
	sort.Strings(names)
	hint := ""
	if len(names) > 0 {
		hint = "；现有：" + strings.Join(names, ", ")
	}
	return "", nil, fmt.Errorf("type(%q)：库里没有这张表%s", name, hint)
}

// parseFieldSpec 解析 type({...}) 里一个字段的写法。
//
// 支持：`"number"` / `"string"` / `"boolean"` / `"any"` / `"object"` /
// 末尾加 `?` 表示可空（`"string?"`）/ `["string"]` 表示字符串数组。
// 其它写法一律报错并列出允许的写法 —— 猜错的类型比没有类型更糟。
func parseFieldSpec(v gojs.Value) (jsField, error) {
	switch x := v.(type) {
	case gojs.String:
		word := strings.TrimSpace(string(x))
		return fieldFromWord(word, string(x))
	case *gojs.Array:
		if x.Len() != 1 {
			return jsField{}, fmt.Errorf("数组类型要写成 [\"元素类型\"]，比如 [\"string\"]（收到 %d 个元素）", x.Len())
		}
		elem, err := parseFieldSpec(x.Items[0])
		if err != nil {
			return jsField{}, err
		}
		if elem.Kind == "array" {
			return jsField{}, fmt.Errorf("不支持多维数组，最多一层")
		}
		return jsField{Kind: "array", Elem: elem.Kind}, nil
	}
	return jsField{}, fmt.Errorf("不支持的类型写法 %s，可用：\"number\" / \"string\" / \"boolean\" / \"any\" / \"object\"，可空加 ?（\"string?\"），数组写 [\"string\"]", v.String())
}

// fieldFromWord 处理 `"string"` / `"string?"` 这种词。
func fieldFromWord(raw, original string) (jsField, error) {
	word := strings.TrimSpace(raw)
	nullable := false
	if strings.HasSuffix(word, "?") {
		nullable = true
		word = strings.TrimSpace(strings.TrimSuffix(word, "?"))
	}
	if !jsTypeWords[word] {
		return jsField{}, fmt.Errorf("不支持的类型 %q，可用：\"number\" / \"string\" / \"boolean\" / \"any\" / \"object\"", original)
	}
	return jsField{Kind: word, Nullable: nullable}, nil
}

// buildTypeFuncs 造出 type 与 as 两个全局函数。
//
// warn 用来在 as() 失败时留一条日志：返回值是 null（按约定），但如果完全不吭声，
// "为什么这里是 null"会变成最难查的一类问题。
func buildTypeFuncs(d *db.DB, warn func(string)) (gojs.Value, gojs.Value) {
	typeFn := gojs.NewNative("type", func(args []gojs.Value) (gojs.Value, error) {
		if len(args) != 1 {
			return gojs.Null, fmt.Errorf("type 需要且只需要一个参数：表名（type(\"employees\")）或字段表（type({ id: \"number\" })）")
		}
		switch arg := args[0].(type) {
		case gojs.String:
			name, fields, err := loadTableFields(d, string(arg))
			if err != nil {
				return gojs.Null, err
			}
			return makeTypeObject(name, fields), nil
		case *gojs.Object:
			keys := arg.Keys()
			fields := make([]jsField, 0, len(keys))
			for _, k := range keys {
				f, err := parseFieldSpec(arg.Get(k))
				if err != nil {
					return gojs.Null, fmt.Errorf("type(...) 的字段 %s：%w", k, err)
				}
				f.Name = k
				fields = append(fields, f)
			}
			if len(fields) == 0 {
				return gojs.Null, fmt.Errorf("type({}) 至少要写一个字段")
			}
			return makeTypeObject("", fields), nil
		}
		return gojs.Null, fmt.Errorf("type 的参数要么是表名（字符串），要么是字段表（对象），收到 %s", args[0].String())
	})

	asFn := gojs.NewNative("as", func(args []gojs.Value) (gojs.Value, error) {
		if len(args) != 2 {
			return gojs.Null, fmt.Errorf("as 需要两个参数：as(类型, 值)")
		}
		fields, ok := fieldsOf(args[0])
		if !ok {
			return gojs.Null, fmt.Errorf("as 的第一个参数要是 type(...) 的结果，收到 %s", args[0].String())
		}
		v := args[1]
		if v == gojs.Null {
			return gojs.Null, nil // 空就是空，没有"转换"这回事
		}

		// 数组：只看第一行。5 万行逐行验证会把一次请求变成几十毫秒，
		// 而"第一行都不对"已经能说明类型搞错了。
		if arr, ok := v.(*gojs.Array); ok {
			if arr.Len() == 0 {
				return arr, nil
			}
			if err := checkRow(arr.Items[0], fields); err != nil {
				if warn != nil {
					warn("as() 没通过：" + err.Error())
				}
				return gojs.Null, nil
			}
			return arr, nil
		}

		if err := checkRow(v, fields); err != nil {
			if warn != nil {
				warn("as() 没通过：" + err.Error())
			}
			return gojs.Null, nil
		}
		return v, nil
	})

	return typeFn, asFn
}

// checkRow 检查一个值是否符合字段表。
//
// 判定规则是「**结构兼容**」：
//   - 值里出现的每个键，类型里都要有，且类型对得上；
//   - 类型里有、值里没有的键 **不算失败** —— `select id, name` 这种子集是真正常见的，
//     要求必须齐全会让 as() 在列表接口上永远返回 null。
//
// 这样能抓到的错误恰好是最常见的两类：键名拼错/拿错了类型的值、值的类型不对
// （比如把 numeric 当 number 用）。
func checkRow(v gojs.Value, fields []jsField) error {
	obj, ok := v.(*gojs.Object)
	if !ok {
		return fmt.Errorf("期望一个对象，收到 %s", v.String())
	}
	// 建立"小写字段名 → 字段"，大小写不敏感：库里是 dept_id、脚本里写 deptId 也认
	byName := make(map[string]jsField, len(fields))
	for _, f := range fields {
		byName[strings.ToLower(f.Name)] = f
	}
	for _, k := range obj.Keys() {
		f, ok := byName[strings.ToLower(k)]
		if !ok {
			return fmt.Errorf("值里有字段 %q，类型里没有（拼错了？类型的字段是 %s）", k, fieldNames(fields))
		}
		val := obj.Get(k)
		if val == gojs.Null {
			if f.Nullable {
				continue
			}
			return fmt.Errorf("字段 %q 是 null，但类型里它不是可空的（想允许 null 就写 \"%s?\"）", k, f.Kind)
		}
		if err := checkValue(val, f); err != nil {
			return fmt.Errorf("字段 %q：%w", k, err)
		}
	}
	return nil
}

// checkValue 检查单个值的类型。
func checkValue(v gojs.Value, f jsField) error {
	switch f.Kind {
	case "any", "object":
		return nil // object 只要求"是个对象"，字段内部不递归（递归会把成本叠上去）
	case "number":
		if v.Kind() != gojs.KindNumber {
			return fmt.Errorf("期望 number，实际是 %s（库里 numeric/日期时间在脚本里是字符串，想按字符串用就写成 \"string\"）", v.Kind())
		}
	case "string":
		if v.Kind() != gojs.KindString {
			return fmt.Errorf("期望 string，实际是 %s", v.Kind())
		}
	case "boolean":
		if v.Kind() != gojs.KindBool {
			return fmt.Errorf("期望 boolean，实际是 %s", v.Kind())
		}
	case "array":
		arr, ok := v.(*gojs.Array)
		if !ok {
			return fmt.Errorf("期望数组，实际是 %s", v.Kind())
		}
		if arr.Len() == 0 {
			return nil // 空数组没有元素可查
		}
		if err := checkValue(arr.Items[0], jsField{Kind: f.Elem}); err != nil {
			return fmt.Errorf("数组元素：%w", err)
		}
	}
	return nil
}

// fieldNames 拼出字段名列表，只用于报错文案。
func fieldNames(fields []jsField) string {
	names := make([]string, 0, len(fields))
	for _, f := range fields {
		names = append(names, f.Name)
	}
	if len(names) > 12 {
		names = append(names[:12], "…")
	}
	return strings.Join(names, ", ")
}

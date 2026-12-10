package gojs

import (
	"encoding/json"
	"fmt"
	"strings"
)

// TableDecl 是生成类型声明时用的一张表。
//
// 刻意定义成「纯数据」而不是直接吃 catalog.Table：生成器不该关心 ID、外键、
// 索引这些和"这一行长什么样"无关的东西，将来换数据源（比如从 PG 协议取）
// 也不用改生成逻辑。
type TableDecl struct {
	Name    string
	Comment string
	Columns []ColumnDecl
}

// ColumnDecl 是一列。
type ColumnDecl struct {
	Name    string
	PGType  string // 库里的类型名，如 "integer" / "varchar" / "numeric"
	NotNull bool
	Comment string
	Primary bool
}

// tsType 把库里的类型名翻成 JS 侧**实际拿到的东西**。
//
// 这里必须按实测结果写，不能按"看起来应该是什么"写 —— 两个反直觉的地方：
//
//	numeric(10,2)  → string   金额是精确十进制，JS 的 number 装不住，
//	                          所以宿主给的是字符串 "1.50"
//	timestamp/date → string   没有 Date 对象，给的是 "2026-12-01 12:19:47.05932"
//
// 写错这两条的后果是：用户对着 d.ts 写 `row.price + 1`，编辑器认为没问题，
// 跑起来变成 "1.50" + 1 = "1.501"。类型声明说错话比没有更糟。
func tsType(pgType string, notNull bool) string {
	base := strings.ToLower(strings.TrimSpace(pgType))
	// 去掉参数：varchar(20) → varchar，vector(768) → vector
	if i := strings.IndexByte(base, '('); i > 0 {
		base = strings.TrimSpace(base[:i])
	}

	var t string
	switch {
	case base == "":
		t = "any"
	case base == "smallint", base == "int2", base == "int", base == "int4",
		base == "integer", base == "bigint", base == "int8", base == "serial",
		base == "bigserial", base == "smallserial":
		t = "number"
	case base == "real", base == "float4", base == "double precision",
		base == "float8", base == "float":
		t = "number"
	case base == "boolean", base == "bool":
		t = "boolean"
	case base == "numeric", base == "decimal":
		// 精确十进制：宿主给的是字符串（见上面的说明）
		t = "string"
	case base == "date", base == "timestamp", base == "timestamptz",
		base == "time", base == "timetz", base == "interval":
		t = "string"
	case base == "vector", base == "json", base == "jsonb", base == "array":
		// 形状不固定（数组、向量），标 any 比猜错好
		t = "any"
	default:
		// text / varchar / char / uuid / bytea / inet … 一律按字符串给
		t = "string"
	}
	if !notNull && t != "any" {
		// any 已经包含 null，写成 `any | null` 只是噪音（编辑器 tooltip 里很难看）
		t += " | null"
	}
	return t
}

// tsField 决定字段名要不要加引号。
//
// 列名可能是 `user name`、`select`、`2fa` 这种不是合法标识符的东西，
// 不 quote 就生成语法错误的 .d.ts（整个文件失效，比少一条声明糟得多）。
func tsField(name string) string {
	if isTSIdent(name) {
		return name
	}
	b, _ := json.Marshal(name)
	return string(b)
}

func isTSIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_' || r == '$':
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return !tsReserved[s]
}

// tsReserved 是会成为属性名合法标识符但读起来有歧义的关键字。
// 真正的保留字（interface / class / function …）在这里不算问题 —— 作为
// 对象成员名它们是合法的；但 gojs 里 `delete`、`new` 这类对用户有特殊含义，
// 加引号更能表达"这是个列名，不是语法"。
var tsReserved = map[string]bool{
	"delete": true, "new": true, "function": true, "class": true,
	"interface": true, "var": true, "let": true, "const": true,
	"default": true, "import": true, "export": true, "return": true,
}

// identOf 把表名变成可用的 interface 后缀：employees → Employees，
// user log → UserLog。只影响可读性，引用一律走 GojsSchema["原名"]。
func identOf(name string) string {
	var b strings.Builder
	up := true
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
			if up {
				b.WriteRune(r - 32)
				up = false
			} else {
				b.WriteRune(r)
			}
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
			up = false
		default:
			up = true
		}
	}
	if b.Len() == 0 {
		return "T"
	}
	if r := rune(b.String()[0]); r >= '0' && r <= '9' {
		return "T" + b.String()
	}
	return b.String()
}

// tsComment 把注释压成一行，并挡掉会提前结束注释的 `*/`。
//
// 名字不叫 oneLine：interp_test.go 里已经有一个同名辅助函数，
// 同包会重名 —— 那是测试用的，"把多行压平"这件事这里另有语义。
func tsComment(s string) string {
	s = strings.ReplaceAll(s, "*/", "* /")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// SchemaSection 生成"表结构"那一段声明。
//
// 为什么值得生成：`db.query` 返回的 GojsRow 是 `[column: string]: any`，
// 列名全靠记忆。有了 GojsSchema，脚本里写
//
//	/** @type {GojsSchema["employees"][]} */
//	const rows = db.query("select * from employees");
//
// 之后 rows[0]. 就有列名补全，拼错列名编辑器直接标红。
func SchemaSection(tables []TableDecl) string {
	if len(tables) == 0 {
		return ""
	}
	var b strings.Builder

	b.WriteString("\n// ---- 表结构（按当前库自动生成，改表之后重新打开控制台即可刷新）----\n//\n")
	b.WriteString("// 用法：给 db.query 的结果标上类型，列名就有补全与拼写检查。\n//\n")
	b.WriteString("//     /** @type {GojsSchema[\"")
	b.WriteString(firstTableName(tables))
	b.WriteString("\"][]} */\n")
	b.WriteString("//     const rows = db.query(\"select * from ")
	b.WriteString(firstTableName(tables))
	b.WriteString("\");\n//     rows[0].");
	b.WriteString(firstColumnOr(tables, "id"))
	b.WriteString(";   // ← 这里按 Ctrl+Space 有补全\n//\n")
	b.WriteString("// 注意 numeric 与日期时间在脚本里是**字符串**（不是 number、也没有 Date），\n")
	b.WriteString("// 这是宿主真实的返回值，照着标是为了不让人写出 \"1.50\" + 1 这种 bug。\n\n")

	// 先把「表 → interface 名」一次算好，索引 keys 与定义都从这里取 ——
	// 分两处各算一次容易出现"引用的名字和定义的名字不一致"。
	ifaces := make([]string, len(tables))
	taken := map[string]bool{}
	for i, t := range tables {
		name := "GojsTable" + identOf(t.Name)
		for n := 2; taken[name]; n++ {
			name = fmt.Sprintf("GojsTable%s%d", identOf(t.Name), n)
		}
		taken[name] = true
		ifaces[i] = name
	}

	b.WriteString("interface GojsSchema {\n")
	for i, t := range tables {
		if isTSIdent(t.Name) {
			b.WriteString("    " + t.Name + ": " + ifaces[i] + ";\n")
			continue
		}
		q, _ := json.Marshal(t.Name)
		b.WriteString("    " + string(q) + ": " + ifaces[i] + ";\n")
	}
	b.WriteString("}\n\n")

	for i, t := range tables {
		writeTableIface(&b, ifaces[i], t)
	}
	// 单库生成也要给这两个名字一个定义：静态 DTS 的 use / db.<别名> 引用它们。
	// 单库实例没有别的库和别名，给空实现即可（use 走字符串兜底重载）。
	b.WriteString("interface GojsSchemas {}\n\n")
	b.WriteString("interface GojsDBLinks {}\n")
	return b.String()
}

// writeTableIface 生成一张表的 interface（注释 + 字段）。
// SchemaSection 和多库生成共用，避免两处字段/注释规则漂移。
func writeTableIface(b *strings.Builder, iface string, t TableDecl) {
	if c := tsComment(t.Comment); c != "" {
		b.WriteString("/** " + c + " */\n")
	}
	b.WriteString("interface " + iface + " {\n")
	for _, c := range t.Columns {
		var tags []string
		if c.Primary {
			tags = append(tags, "主键")
		}
		if c.PGType != "" {
			tags = append(tags, c.PGType)
		}
		doc := tsComment(c.Comment)
		if doc != "" {
			doc = " " + doc
		}
		if len(tags) > 0 {
			b.WriteString("    /** " + strings.Join(tags, " · ") + doc + " */\n")
		} else if doc != "" {
			b.WriteString("    /**" + doc + " */\n")
		}
		b.WriteString("    " + tsField(c.Name) + ": " + tsType(c.PGType, c.NotNull) + ";\n")
	}
	b.WriteString("}\n\n")
}

// DBSchema 是生成多库声明时一个库的输入。
//
// Name 是库名（进 GojsSchemas 的键，也是 use("...") 的实参）；
// Aliases 是站点 db.js 里登记、指向这个库的别名（进 GojsDBLinks）。
type DBSchema struct {
	Name    string
	Tables  []TableDecl
	Aliases []string
}

// SchemaSectionAll 生成多库的表结构段。
//
// 产出三样东西，都靠 interface 合并追加到 DTS 里的空兜底声明：
//  1. GojsSchema —— 默认库，保持老写法 GojsSchema["表"][] 不变；
//  2. GojsSchemas —— 库名 → 该库的行类型映射，use("库") 拿到它；
//  3. GojsDBLinks —— 别名 → GojsDB<该库映射>，db.<别名> 拿到它。
//
// 每个库各有自己的表 interface（带库名前缀），跨库同名表不会撞。
// defaultName 不在 schemas 里时按第一个库处理；schemas 为空时不产出（
// FullDTS 会用空 schema 兜底）。
func SchemaSectionAll(schemas []DBSchema, defaultName string) string {
	if len(schemas) == 0 {
		return ""
	}

	// 定位默认库：按名字找，找不到就用第一个，保证 GojsSchema 一定有内容。
	defIdx := 0
	for i, sc := range schemas {
		if strings.EqualFold(sc.Name, defaultName) {
			defIdx = i
			break
		}
	}

	var b strings.Builder
	b.WriteString("\n// ---- 表结构（按所有库自动生成，改表之后重新打开控制台即可刷新）----\n//\n")
	b.WriteString("// GojsSchema 是默认库（" + schemas[defIdx].Name + "）的表：老写法 GojsSchema[\"表\"][] 继续可用。\n")
	b.WriteString("// 别的库用 db.use(\"库名\") / db.<别名>，行类型按各自的库给。\n")
	b.WriteString("// numeric 与日期时间在脚本里是字符串，照声明写才不会拼错。\n\n")

	// 每个库一套 interface 名：库名做前缀，跨库同名表不撞。
	// schemaName[i] 是该库的「表 → 行类型」映射接口名。
	type lib struct {
		schema string
		ifaces []string // 这个库每张表的 interface 名
	}
	libs := make([]lib, len(schemas))
	taken := map[string]bool{}
	for i, sc := range schemas {
		base := "GojsLib" + identOf(sc.Name)
		name := base
		for n := 2; taken[name]; n++ {
			name = fmt.Sprintf("%s%d", base, n)
		}
		taken[name] = true
		libs[i].schema = name
		// 默认库的表 interface 用老前缀 GojsTableXxx（兼容既有脚本与测试），
		// 非默认库才加库名前缀，避免跨库同名表撞名。
		tablePrefix := name
		if i == defIdx {
			tablePrefix = "GojsTable"
		}
		libs[i].ifaces = make([]string, len(sc.Tables))
		seen := map[string]bool{}
		for j, t := range sc.Tables {
			tn := tablePrefix + identOf(t.Name)
			for n := 2; seen[tn]; n++ {
				tn = fmt.Sprintf("%s%d", tn, n)
			}
			seen[tn] = true
			libs[i].ifaces[j] = tn
		}
	}

	// 默认库再给一个 GojsSchema 别名层：interface 不能 extends 映射类型，
	// 所以这里直接把表键抄一遍；写法和老的单库生成完全一致。
	b.WriteString("interface GojsSchema {\n")
	for j, t := range schemas[defIdx].Tables {
		b.WriteString("    " + tsField(t.Name) + ": " + libs[defIdx].ifaces[j] + ";\n")
	}
	b.WriteString("}\n\n")

	// 每个库的表 interface + 「表 → 行」映射接口。
	for i, sc := range schemas {
		for j, t := range sc.Tables {
			writeTableIface(&b, libs[i].ifaces[j], t)
		}
		b.WriteString("interface " + libs[i].schema + " {\n")
		for j, t := range sc.Tables {
			b.WriteString("    " + tsField(t.Name) + ": " + libs[i].ifaces[j] + ";\n")
		}
		b.WriteString("}\n\n")
	}

	// 追加到 DTS 里的空 GojsSchemas / GojsDBLinks（interface 合并）。
	b.WriteString("interface GojsSchemas {\n")
	for i, sc := range schemas {
		b.WriteString("    " + jsonKey(sc.Name) + ": " + libs[i].schema + ";\n")
	}
	b.WriteString("}\n\n")

	b.WriteString("interface GojsDBLinks {\n")
	for i, sc := range schemas {
		for _, alias := range sc.Aliases {
			b.WriteString("    " + tsField(alias) + ": GojsDB<" + libs[i].schema + ">;\n")
		}
	}
	b.WriteString("}\n\n")
	return b.String()
}

// jsonKey 把库名变成合法的 interface 键（库名允许字母数字下划线，但保险起见加引号）。
func jsonKey(name string) string {
	b, _ := json.Marshal(name)
	return string(b)
}

func firstTableName(tables []TableDecl) string {
	if len(tables) == 0 {
		return "t"
	}
	return tables[0].Name
}

func firstColumnOr(tables []TableDecl, def string) string {
	if len(tables) == 0 || len(tables[0].Columns) == 0 {
		return def
	}
	return tables[0].Columns[0].Name
}

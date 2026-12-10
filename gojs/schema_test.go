package gojs

import (
	"strings"
	"testing"
)

// 类型映射必须照"JS 侧实际拿到的东西"来：numeric 和日期时间都是字符串。
// 这两条写错的后果是编辑器认可 `row.price + 1`，跑起来变成字符串拼接。
func TestSchemaTypeMapping(t *testing.T) {
	cases := []struct {
		pg      string
		notNull bool
		want    string
	}{
		{"integer", true, "number"},
		{"bigint", true, "number"},
		{"smallint", false, "number | null"},
		{"real", true, "number"},
		{"double precision", true, "number"},
		// 精确十进制：宿主返回 "1.50" 这样的字符串
		{"numeric", true, "string"},
		{"numeric(10,2)", true, "string"},
		{"decimal(8,3)", false, "string | null"},
		{"boolean", true, "boolean"},
		{"text", true, "string"},
		{"varchar(20)", true, "string"},
		{"character varying(20)", true, "string"},
		{"timestamp", false, "string | null"},
		{"timestamp without time zone", true, "string"},
		{"date", true, "string"},
		{"uuid", true, "string"},
		// 形状不固定：标 any，不猜
		{"vector(768)", true, "any"},
		{"jsonb", true, "any"},
		{"", true, "any"},
	}
	for _, c := range cases {
		if got := tsType(c.pg, c.notNull); got != c.want {
			t.Errorf("tsType(%q, %v) = %q，期望 %q", c.pg, c.notNull, got, c.want)
		}
	}
}

// 列名不是合法标识符时必须加引号，否则整个 .d.ts 语法错误、
// 所有补全一起失效（比少一条声明糟得多）。
func TestSchemaFieldQuoting(t *testing.T) {
	cases := []struct{ name, want string }{
		{"id", "id"},
		{"user_name", "user_name"},
		{"$x", "$x"},
		{"user name", `"user name"`},
		{"2fa", `"2fa"`},
		{"select", "select"},   // 属性名合法，不必引号（它不是 JS 关键字）
		{"delete", `"delete"`}, // 属性名合法，但 gojs 里是关键字，加引号更清楚
		{`quo"te`, `"quo\"te"`},
	}
	for _, c := range cases {
		if got := tsField(c.name); got != c.want {
			t.Errorf("tsField(%q) = %q，期望 %q", c.name, got, c.want)
		}
	}
}

func TestSchemaSection(t *testing.T) {
	if got := SchemaSection(nil); got != "" {
		t.Errorf("没有表时应当什么都不生成，实际 %q", got)
	}

	tables := []TableDecl{
		{
			Name:    "employees",
			Comment: "员工",
			Columns: []ColumnDecl{
				{Name: "id", PGType: "integer", NotNull: true, Primary: true},
				{Name: "name", PGType: "varchar(20)", NotNull: true},
				{Name: "salary", PGType: "numeric(10,2)"},
				{Name: "hired_at", PGType: "timestamp"},
			},
		},
	}
	out := SchemaSection(tables)
	for _, want := range []string{
		"interface GojsSchema {",
		"employees: GojsTableEmployees;",
		"/** 员工 */",
		"interface GojsTableEmployees {",
		"/** 主键 · integer */",
		"id: number;",
		"name: string;",
		"salary: string | null;",
		"hired_at: string | null;",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("生成结果里缺少 %q\n---\n%s", want, out)
		}
	}

	// 用法说明要带上真实表名/列名，否则用户不知道该怎么写
	if !strings.Contains(out, `GojsSchema["employees"][]`) {
		t.Errorf("缺少 JSDoc 用法示例:\n%s", out)
	}
}

// 两张表压成同一个 interface 名时必须区分开，否则后一个覆盖前一个
func TestSchemaIdentCollision(t *testing.T) {
	out := SchemaSection([]TableDecl{
		{Name: "user log", Columns: []ColumnDecl{{Name: "a", PGType: "text"}}},
		{Name: "user_log", Columns: []ColumnDecl{{Name: "b", PGType: "text"}}},
		{Name: "123", Columns: []ColumnDecl{{Name: "c", PGType: "text"}}},
	})
	if strings.Count(out, "interface GojsTableUserLog") < 2 {
		t.Errorf("同名的两张表没有区分开:\n%s", out)
	}
	for _, want := range []string{`"user log":`, "user_log:", `"123":`} {
		if !strings.Contains(out, want) {
			t.Errorf("GojsSchema 里缺少 %q:\n%s", want, out)
		}
	}
	// interface 名不能以数字开头
	if strings.Contains(out, "interface GojsTable123") {
		t.Errorf("interface 名以数字开头了:\n%s", out)
	}
}

// 注释里的 */ 会把注释提前结束，必须挡掉
func TestSchemaCommentEscaping(t *testing.T) {
	tables := []TableDecl{{
		Name:    "t",
		Comment: "危险 */ 注释",
		Columns: []ColumnDecl{{Name: "a", PGType: "text", Comment: "多行\n注释 */ 结束"}},
	}}
	out := SchemaSection(tables)
	if strings.Count(out, "*/") != strings.Count(out, "/**") {
		t.Errorf("注释括号不配对（有未被转义的 */）:\n%s", out)
	}
	if strings.Contains(out, "多行\n") {
		t.Errorf("注释里的换行没有压平:\n%s", out)
	}
}

// FullDTS 没表时必须与 DTS 完全一致：测试与"离线文档"都指望这一条
func TestFullDTSNoTables(t *testing.T) {
	out := FullDTS(nil)
	if !strings.HasPrefix(out, DTS) {
		t.Error("没有表时 FullDTS 应当以 DTS 开头（宿主 API 不能少）")
	}
	// 没有表时也必须有 GojsSchema：from / table / type / as 都引用它，
	// 少这一条声明整份 d.ts 会报"找不到 GojsSchema"，所有类型提示一起失效。
	if !strings.Contains(out, "interface GojsSchema") {
		t.Error("没有表时也应当有空的 GojsSchema 兜底声明")
	}
	// 精确匹配 "interface GojsSchema {"：GojsSchemas（多库映射）也含 GojsSchema 子串，
	// 不能用模糊计数，否则会把兜底的那个空接口算进来。
	if strings.Count(out, "interface GojsSchema {") != 1 {
		t.Error("GojsSchema 只能声明一次（重名会覆盖）")
	}
	if !strings.Contains(FullDTS([]TableDecl{{Name: "x"}}), "interface GojsSchema") {
		t.Error("有表时应当追加表结构段")
	}
}

// 多库生成：默认库用老命名，别的库各有自己的映射接口，别名指向对应库。
// 这是 use("库") / db.<别名> 强类型的基础。
func TestSchemaSectionAll(t *testing.T) {
	schemas := []DBSchema{
		{
			Name: "godb",
			Tables: []TableDecl{{
				Name:    "employees",
				Columns: []ColumnDecl{{Name: "id", PGType: "integer", NotNull: true}},
			}},
		},
		{
			Name:    "shop",
			Aliases: []string{"db1", "sales"},
			Tables: []TableDecl{{
				Name:    "employees", // 和默认库同名，不能撞接口名
				Columns: []ColumnDecl{{Name: "id", PGType: "integer", NotNull: true}},
			}},
		},
	}
	out := SchemaSectionAll(schemas, "godb")
	for _, want := range []string{
		"interface GojsSchema {",
		"employees: GojsTableEmployees;",            // 默认库保持老命名
		"interface GojsTableEmployees {",            // 默认库表接口
		"interface GojsLibShopEmployees {",          // 别的库表接口带库前缀，不撞名
		"interface GojsLibGodb {",                   // 默认库映射接口
		"interface GojsLibShop {",                   // shop 库映射接口
		`"godb": GojsLibGodb;`,                     // use("godb")
		`"shop": GojsLibShop;`,                     // use("shop")
		"db1: GojsDB<GojsLibShop>;",                // 别名指向 shop
		"sales: GojsDB<GojsLibShop>;",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("多库声明缺少 %q\n---\n%s", want, out)
		}
	}

	// 三个名字各定义一次（interface 重名会覆盖）
	for _, name := range []string{"GojsSchema", "GojsSchemas", "GojsDBLinks"} {
		if n := strings.Count(out, "interface "+name+" {"); n != 1 {
			t.Errorf("interface %s 定义了 %d 次，期望 1 次", name, n)
		}
	}
}

// 别名名/库名是刁钻标识符时也要能放进 interface 键（加引号）。
func TestSchemaSectionAllQuoting(t *testing.T) {
	out := SchemaSectionAll([]DBSchema{{
		Name:    "user log",
		Aliases: []string{"2fa"},
		Tables:  []TableDecl{{Name: "t", Columns: []ColumnDecl{{Name: "a", PGType: "text"}}}},
	}}, "user log")
	for _, want := range []string{`"user log":`, `"2fa": GojsDB<`} {
		if !strings.Contains(out, want) {
			t.Errorf("多库声明里缺 %q（刁钻名字没加引号）\n---\n%s", want, out)
		}
	}
}

// 默认库名传错时不崩：退回第一个库，GojsSchema 仍有内容。
func TestSchemaSectionAllBadDefault(t *testing.T) {
	out := SchemaSectionAll([]DBSchema{{Name: "only", Tables: []TableDecl{{Name: "t"}}}}, "不存在")
	if !strings.Contains(out, "interface GojsSchema {") {
		t.Error("默认库名传错时 GojsSchema 应当退回第一个库")
	}
}

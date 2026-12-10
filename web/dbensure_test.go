package web

import (
	"strings"
	"testing"

	"godb/db"
	"godb/gojs"
)

// 解析后的模型用 gojs.Object 构造：模拟脚本里 {user:{name:{type:"text"}}} 求值后的值。
func modelObj(tables map[string]map[string]map[string]gojs.Value) *gojs.Object {
	o := gojs.NewObject()
	for tn, cols := range tables {
		to := gojs.NewObject()
		for cn, spec := range cols {
			co := gojs.NewObject()
			for k, v := range spec {
				co.Set(k, v)
			}
			to.Set(cn, co)
		}
		o.Set(tn, to)
	}
	return o
}

func TestEnsureParseBasic(t *testing.T) {
	m := modelObj(map[string]map[string]map[string]gojs.Value{
		"user": {
			"id":   {"type": gojs.String("serial"), "primary": gojs.Bool(true)},
			"name": {"type": gojs.String("text"), "required": gojs.Bool(true)},
			"age":  {"type": gojs.String("int")},
		},
	})
	tables, err := parseEnsureModels(m)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(tables) != 1 || tables[0].Name != "user" || len(tables[0].Columns) != 3 {
		t.Fatalf("解析结果不对: %+v", tables)
	}
	// 列按名字排序（id/name/age → age/id/name）
	cols := map[string]ensureColumn{}
	for _, c := range tables[0].Columns {
		cols[c.Name] = c
	}
	if !cols["id"].Primary || !cols["id"].Serial || cols["id"].TypeName != "serial" {
		t.Errorf("id 解析错: %+v", cols["id"])
	}
	if !cols["name"].NotNull {
		t.Errorf("name 应非空: %+v", cols["name"])
	}
	if cols["age"].NotNull || cols["age"].Primary {
		t.Errorf("age 不应非空/主键: %+v", cols["age"])
	}
}

func TestEnsureParseValidation(t *testing.T) {
	bad := []struct {
		name string
		m    *gojs.Object
		want string
	}{
		{"表名带空格", modelObj(map[string]map[string]map[string]gojs.Value{"bad name": {"a": {"type": gojs.String("int")}}}), "表名"},
		{"缺type", modelObj(map[string]map[string]map[string]gojs.Value{"t": {"a": {"primary": gojs.Bool(true)}}}), "缺少 type"},
		{"类型非法", modelObj(map[string]map[string]map[string]gojs.Value{"t": {"a": {"type": gojs.String("int; drop table x")}}}), "不合法"},
		{"serial非主键", modelObj(map[string]map[string]map[string]gojs.Value{"t": {"a": {"type": gojs.String("serial")}}}), "serial"},
		{"多主键", modelObj(map[string]map[string]map[string]gojs.Value{"t": {
			"a": {"type": gojs.String("int"), "primary": gojs.Bool(true)},
			"b": {"type": gojs.String("int"), "primary": gojs.Bool(true)},
		}}), "多个 primary"},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseEnsureModels(tt.m)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("期望含 %q 的错误，实际 %v", tt.want, err)
			}
		})
	}
}

func TestEnsureDiffCreateAndAdd(t *testing.T) {
	want := []ensureTable{
		{Name: "user", Columns: []ensureColumn{
			{Name: "id", TypeName: "serial", Primary: true, NotNull: true, Serial: true},
			{Name: "name", TypeName: "text", NotNull: true},
		}},
	}
	// 默认（非 sync）：只建表，不动库里别的表。
	plan := ensureDiff(want, []db.TableInfo{{Name: "other", Columns: []db.ColumnInfo{{Name: "x", Type: "int"}}}}, ensureOptions{})
	if len(plan.Actions) != 1 || plan.Actions[0].Kind != "create_table" || plan.Actions[0].Table != "user" {
		t.Fatalf("应只建 user 表: %+v", plan.Actions)
	}
	if !strings.Contains(plan.Actions[0].SQL, `"id" serial PRIMARY KEY`) {
		t.Errorf("建表 SQL 没带 serial 主键: %s", plan.Actions[0].SQL)
	}
}

func TestEnsureDiffAlterAndBlocked(t *testing.T) {
	want := []ensureTable{
		{Name: "user", Columns: []ensureColumn{
			{Name: "id", TypeName: "int", Primary: true, NotNull: true},
			{Name: "age", TypeName: "bigint"},
		}},
	}
	live := []db.TableInfo{{Name: "user", Columns: []db.ColumnInfo{
		{Name: "id", Type: "integer", PrimaryKey: true, NotNull: true},
		{Name: "age", Type: "integer"},
	}}}
	plan := ensureDiff(want, live, ensureOptions{})
	// int == integer 不算变更；age int→bigint 算改类型。
	if len(plan.Actions) != 1 || plan.Actions[0].Kind != "alter_type" || plan.Actions[0].Column != "age" {
		t.Fatalf("应只有 age 改类型: %+v", plan.Actions)
	}

	// 主键变化 → blocked（runEnsure 见到 blocked 会整体拒绝执行）。
	want[0].Columns[0].Primary = false
	plan = ensureDiff(want, live, ensureOptions{})
	if len(plan.Blocked) == 0 || plan.Blocked[0].Kind != "blocked_pk" {
		t.Fatalf("主键变更应被阻断: actions=%+v blocked=%+v", plan.Actions, plan.Blocked)
	}
	if !strings.Contains(plan.Blocked[0].SQL, "DROP TABLE") {
		t.Errorf("blocked 应给重建 SQL: %s", plan.Blocked[0].SQL)
	}
}

func TestEnsureDiffSyncDeletes(t *testing.T) {
	want := []ensureTable{
		{Name: "user", Columns: []ensureColumn{{Name: "id", TypeName: "int", Primary: true, NotNull: true}}},
	}
	live := []db.TableInfo{
		{Name: "user", Columns: []db.ColumnInfo{
			{Name: "id", Type: "integer", PrimaryKey: true, NotNull: true},
			{Name: "old", Type: "text"},
		}},
		{Name: "legacy", Columns: []db.ColumnInfo{{Name: "x", Type: "int"}}},
	}
	// 非 sync：什么都不删。
	plan := ensureDiff(want, live, ensureOptions{})
	if len(plan.Actions) != 0 {
		t.Fatalf("非 sync 不该删东西: %+v", plan.Actions)
	}
	// sync：删 user.old + 删 legacy 表。
	plan = ensureDiff(want, live, ensureOptions{Sync: true})
	kinds := map[string]bool{}
	for _, a := range plan.Actions {
		kinds[a.Kind] = true
	}
	if !kinds["drop_column"] || !kinds["drop_table"] {
		t.Fatalf("sync 应删列+删表: %+v", plan.Actions)
	}
}

// ---- 端到端：脚本里跑 db.ensure ----

func TestEnsureScriptDryRunAndApply(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "ensure.js", `
const model = {
    ensure_u: {
        id: {type: serial, primary: true},
        name: {type: text, required: true},
        age: {type: int}
    }
};
const preview = db.ensure(model);
Response.Json({preview: preview.actions.map((a) => a.kind), applied: preview.applied, count: preview.count});
`)
	// 1) 默认预览：不建表，applied=false。
	rr := runApp(t, s, "GET", "/app/ensure", "", nil)
	m := decodeJSON(t, rr.Body.String())
	if m["applied"] != false || m["count"].(float64) < 1 {
		t.Fatalf("预览结果不对: %s", rr.Body.String())
	}
	kinds, _ := m["preview"].([]interface{})
	if len(kinds) == 0 || kinds[0] != "create_table" {
		t.Fatalf("预览应含 create_table: %s", rr.Body.String())
	}
	if tables := s.DB.Tables(); len(tables) != 0 {
		t.Fatalf("预览不该建表，实际有 %d 张表", len(tables))
	}

	// 2) apply:true 真建表。
	writeScript(t, root, "ensure.js", `
const model = { ensure_u: { id: {type: serial, primary: true}, name: {type: text, required: true}, age: {type: int} } };
const r = db.ensure(model, {apply: true});
const one = db.query("select * from ensure_u");
Response.Json({applied: r.applied, rows: one.length});
`)
	rr = runApp(t, s, "GET", "/app/ensure", "", nil)
	m = decodeJSON(t, rr.Body.String())
	if m["applied"] != true {
		t.Fatalf("apply 没生效: %s", rr.Body.String())
	}
	var found bool
	for _, tb := range s.DB.Tables() {
		if strings.EqualFold(tb.Name, "ensure_u") {
			found = true
			if len(tb.Columns) != 3 {
				t.Errorf("ensure_u 应有 3 列，实际 %d", len(tb.Columns))
			}
		}
	}
	if !found {
		t.Error("apply 后没找到 ensure_u 表")
	}
}

func TestEnsureScriptInTransactionRejected(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "ensuretx.js", `
const tx = db.begin();
const r = db.try("select 1");
Response.Json(db.query("select 1"));
tx.commit();
`)
	// 单独测事务里调 ensure：用 try 包不住 native 抛错，这里直接看响应 500 + 错误文案。
	writeScript(t, root, "ensuretx.js", `
db.begin();
db.ensure({ x: { id: {type: int} } }, {apply: true});
`)
	rr := runApp(t, s, "GET", "/app/ensuretx", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "事务") {
		t.Fatalf("事务里 ensure 应报错，得到 %d %s", rr.Code, rr.Body.String())
	}
}

func TestEnsureBlockedRefusesApply(t *testing.T) {
	s, root := jsAppServer(t)
	// 先建一张有主键的表，再 ensure 一个改了主键的模型 + apply。
	if _, err := s.DB.Exec(s.DB.Session("seed"), `create table blocked_t (id int primary key, name text)`); err != nil {
		t.Fatal(err)
	}
	writeScript(t, root, "ensureblocked.js", `
const r = db.ensure({ blocked_t: { id: {type: int}, name: {type: text} } }, {apply: true});
Response.Json({applied: r.applied});
`)
	rr := runApp(t, s, "GET", "/app/ensureblocked", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "手工处理") {
		t.Fatalf("有 blocked 时应拒绝执行，得到 %d %s", rr.Code, rr.Body.String())
	}
	// 表结构没被动过：id 仍是主键。
	var stillPK bool
	for _, tb := range s.DB.Tables() {
		if strings.EqualFold(tb.Name, "blocked_t") {
			for _, c := range tb.Columns {
				if strings.EqualFold(c.Name, "id") && c.PrimaryKey {
					stillPK = true
				}
			}
		}
	}
	if !stillPK {
		t.Error("被阻断时表结构不该变，id 主键丢了")
	}
}

func TestEnsurePlanJSONShape(t *testing.T) {
	p := ensurePlan{Database: "godb", Applied: true,
		Actions: []ensureAction{{Kind: "create_table", Table: "t", SQL: "CREATE TABLE t (...)"}}}
	v := gojsValueFromPlan(p)
	if v.Get("database").String() != "godb" || v.Get("applied").Truthy() != true {
		t.Errorf("plan 基本字段不对")
	}
	acts, ok := v.Get("actions").(*gojs.Array)
	if !ok || acts.Len() != 1 {
		t.Fatalf("actions 应是数组")
	}
}

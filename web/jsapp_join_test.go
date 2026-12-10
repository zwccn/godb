package web

import (
	"strings"
	"testing"
)

// ---- 两表：leftJoin + toList（手册 §4.3.2）----

// joinServer 造两张有外键关系的表：分类 1 个，主题三条（有分类 / 分类为 null / 指向不存在）。
func joinServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, root := jsAppServer(t)
	writeScript(t, root, "setup.js", `
db.exec("create table jq_cat (id int4 primary key, name text)");
db.exec("create table jq_topic (id int4 primary key, title text, category_id int4)");
db.exec("insert into jq_cat (id, name) values (?, ?)", 1, "技术");
db.exec("insert into jq_topic (id, title, category_id) values (?, ?, ?)", 1, "有分类", 1);
db.exec("insert into jq_topic (id, title, category_id) values (?, ?, ?)", 2, "没分类", null);
db.exec("insert into jq_topic (id, title, category_id) values (?, ?, ?)", 3, "指向不存在", 99);
Response.Text("ok");
`)
	if rr := runApp(t, s, "GET", "/app/setup", "", nil); rr.Code != 200 {
		t.Fatalf("建表失败 %d %q", rr.Code, rr.Body.String())
	}
	return s, root
}

func TestJoinToList(t *testing.T) {
	s, root := joinServer(t)

	got := runJSON(t, s, root, "j1.js", `
const list = db.from("jq_topic", "jq_cat")
    .leftJoin((t, c) => t.categoryId === c.id)
    .orderBy((t) => t.id)
    .toList();
Response.Ok({
    n: list.length,
    firstTopic: list[0].jq_topic.title,
    firstCat: list[0].jq_cat.name,
    missing: list[1].jq_cat === null ? "null" : "obj",
    dangling: list[2].jq_cat === null ? "null" : "obj"
});
`)
	if n, _ := got["n"].(float64); n != 3 {
		t.Fatalf("应当 3 行，得到 %v（响应 %v）", n, got)
	}
	if got["firstTopic"] != "有分类" || got["firstCat"] != "技术" {
		t.Errorf("匹配上的那行不对：%v", got)
	}
	if got["missing"] != "null" || got["dangling"] != "null" {
		t.Errorf("没匹配到的应当给 null：%v", got)
	}
}

// 条件里引用两张表：右表列判空 = "只保留匹配上的"。
func TestJoinWhere(t *testing.T) {
	s, root := joinServer(t)

	got := runJSON(t, s, root, "j2.js", `
const list = db.from("jq_topic", "jq_cat")
    .leftJoin((t, c) => t.categoryId === c.id)
    .where((t, c) => c.id !== null)
    .toList();
const q = db.from("jq_topic", "jq_cat").leftJoin((t, c) => t.categoryId === c.id);
Response.Ok({ n: list.length, total: q.count(), sql: q.sql() });
`)
	if n, _ := got["n"].(float64); n != 1 {
		t.Errorf("只保留匹配上的应当 1 行，得到 %v", n)
	}
	if n, _ := got["total"].(float64); n != 3 {
		t.Errorf("count 也走 join 应当 3 行，得到 %v", n)
	}
	sqlText, _ := got["sql"].(string)
	if !strings.Contains(sqlText, "left join jq_cat") || !strings.Contains(sqlText, "on") {
		t.Errorf("SQL 里没有 join：%s", sqlText)
	}
	if !strings.Contains(sqlText, "c__id") || !strings.Contains(sqlText, "t__id") {
		t.Errorf("两表默认列应当带 别名__列：%s", sqlText)
	}
}

// all() 在两张表时给平铺结果（列名是 别名__列），要分组就用 toList。
func TestJoinAllFlat(t *testing.T) {
	s, root := joinServer(t)
	got := runJSON(t, s, root, "j3.js", `
const rows = db.from("jq_topic", "jq_cat")
    .leftJoin((t, c) => t.categoryId === c.id)
    .orderBy((t) => t.id)
    .all();
const keys = Object.keys(rows[0]);
Response.Ok({ count: rows.length, hasAliasKey: keys.indexOf("t__id") >= 0 });
`)
	if n, _ := got["count"].(float64); n != 3 {
		t.Errorf("平铺应当 3 行，得到 %v", n)
	}
	if got["hasAliasKey"] != true {
		t.Errorf("平铺列名应当是 别名__列：%v", got)
	}
}

func TestJoinErrors(t *testing.T) {
	s, root := joinServer(t)

	cases := []struct {
		name string
		code string
		want string
	}{
		{"单表leftJoin", `db.from("jq_topic").leftJoin((a, b) => a.id === b.id).all();`, "用于多表"},
		{"没join就toList", `db.from("jq_topic", "jq_cat").toList();`, "leftJoin"},
		{"没join就where", `db.from("jq_topic", "jq_cat").where((t, c) => t.id === c.id).count();`, "leftJoin"},
		{"参数个数", `db.from("jq_topic", "jq_cat").leftJoin((t) => t.id === 1).toList();`, "2 个参数"},
		{"两表update", `db.from("jq_topic", "jq_cat").leftJoin((t, c) => t.categoryId === c.id).update({title: "x"});`, "不能 update"},
		{"join次数过多", `db.from("jq_topic", "jq_cat").leftJoin((t, c) => t.categoryId === c.id).leftJoin((t, c) => t.id === c.id).all();`, "次数够了"},
		{"列名拼错", `db.from("jq_topic", "jq_cat").leftJoin((t, c) => t.categoryId === c.nam).toList();`, "没有列"},
	}
	for _, c := range cases {
		code, body := lambdaErr(t, s, root, "je_"+c.name+".js", c.code)
		if code == 200 {
			t.Errorf("%s：应当报错，实际成功（%s）", c.name, body)
			continue
		}
		if !strings.Contains(body, c.want) {
			t.Errorf("%s：报错里没有 %q：%s", c.name, c.want, body)
		}
	}
}

// 两张表的条件里，列名可以忽略大小写与下划线（和单表同一套归一）。
func TestJoinColumnNaming(t *testing.T) {
	s, root := joinServer(t)
	got := runJSON(t, s, root, "j4.js", `
const n = db.from("jq_topic", "jq_cat")
    .leftJoin((t, c) => t.CategoryID === c.ID)
    .where((t, c) => t.category_id !== null)
    .count();
Response.Ok({ n: n });
`)
	if n, _ := got["n"].(float64); n != 2 {
		t.Errorf("大小写/下划线归一后应当 2 行（有分类 + 指向不存在），得到 %v", n)
	}
}

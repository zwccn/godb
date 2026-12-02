package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// ---- lambda 条件（手册 §4.3.2）----
//
// 这一组测试的写法刻意统一：**每一条都与等价的字符串版对照**。
// 翻译器错了不会崩，只会把条件翻宽或翻窄 —— 那种错只能靠"两边结果一样"抓出来。

// lambdaCount 跑一个脚本，返回 count 与生成的 SQL。
func lambdaCount(t *testing.T, s *Server, root, name, script string) (float64, string) {
	t.Helper()
	got := runJSON(t, s, root, name, script)
	n, _ := got["n"].(float64)
	sqlText, _ := got["sql"].(string)
	return n, sqlText
}

// lambdaErr 跑一个期望失败的脚本，返回状态码与响应正文。
func lambdaErr(t *testing.T, s *Server, root, name, script string) (int, string) {
	t.Helper()
	writeScript(t, root, name, script)
	rr := runApp(t, s, "GET", "/app/"+strings.TrimSuffix(name, ".js"), "", nil)
	return rr.Code, rr.Body.String()
}

func TestLambdaWhereBasic(t *testing.T) {
	s, root := qbServer(t)

	cases := []struct {
		name   string
		lambda string
		frag   string
		want   float64
	}{
		{"等值", `(e) => e.deptId === 1`, `dept_id = 1`, 2},
		{"不等", `(e) => e.deptId !== 1`, `dept_id <> 1`, 3},
		{"大小", `(e) => e.salary > 8000`, `salary > 8000`, 2},
		{"大小等于", `(e) => e.salary >= 8000`, `salary >= 8000`, 3},
		{"与", `(e) => e.deptId === 1 && e.salary > 8000`, `dept_id = 1 and salary > 8000`, 1},
		{"或", `(e) => e.deptId === 2 || e.salary > 10000`, `dept_id = 2 or salary > 10000`, 3},
		{"非空", `(e) => e.deptId !== null`, `dept_id is not null`, 5},
		{"取反", `(e) => !e.active`, `not active`, 1},
		{"布尔列", `(e) => e.active`, `active`, 4},
		{"嵌套括号", `(e) => e.deptId === 1 && (e.salary > 9000 || e.name === "张伟")`, `dept_id = 1 and (salary > 9000 or name = '张伟')`, 2},
	}
	for _, c := range cases {
		got, sqlText := lambdaCount(t, s, root, "l_"+c.name+".js", `
const q = db.from("emp").where(`+c.lambda+`);
Response.Ok({ n: q.count(), sql: q.sql() });
`)
		if got != c.want {
			t.Errorf("%s：lambda 得到 %v，期望 %v（sql=%s）", c.name, got, c.want, sqlText)
			continue
		}
		// 同一个条件用字符串写一遍，结果必须一致
		ref, _ := lambdaCount(t, s, root, "l_"+c.name+"_ref.js", `
Response.Ok({ n: db.from("emp").where("`+c.frag+`").count(), sql: "" });
`)
		if ref != got {
			t.Errorf("%s：字符串版 %v ≠ lambda 版 %v", c.name, ref, got)
		}
	}
}

func TestLambdaColumnNaming(t *testing.T) {
	s, root := qbServer(t)
	// 大小写与下划线都忽略：deptId / DeptID / dept_id 都是同一列
	for _, name := range []string{"deptId", "DeptID", "dept_id"} {
		n, sqlText := lambdaCount(t, s, root, "n_"+name+".js", `
Response.Ok({ n: db.from("emp").where((e) => e.`+name+` === 3).count(), sql: "" });
`)
		if n != 1 {
			t.Errorf("e.%s 应当命中 1 行，得到 %v（sql=%s）", name, n, sqlText)
		}
	}
}

func TestLambdaClosureVars(t *testing.T) {
	s, root := qbServer(t)

	// 直接引用外部变量
	n, _ := lambdaCount(t, s, root, "c1.js", `
const min = 9500;
Response.Ok({ n: db.from("emp").where((e) => e.salary >= min).count(), sql: "" });
`)
	if n != 2 {
		t.Errorf(">= min（9500）应当 2 行，得到 %v", n)
	}

	// 任意表达式（定的就是这一条）：外部变量参与运算、调方法都行
	n, _ = lambdaCount(t, s, root, "c2.js", `
const min = 3000;
const kw = " 张 ";
Response.Ok({
    n: db.from("emp").where((e) => e.salary > min * 2 && e.name.startsWith(kw.trim())).count(),
    sql: ""
});
`)
	if n != 1 {
		t.Errorf("min * 2 且 startsWith(kw.trim()) 应当 1 行（张伟 8000 > 6000），得到 %v", n)
	}
}

func TestLambdaStrings(t *testing.T) {
	s, root := qbServer(t)

	cases := []struct {
		name string
		code string
		want float64
	}{
		{"includes", `db.from("emp").where((e) => e.name.includes("张")).count()`, 1},
		{"startsWith", `db.from("emp").where((e) => e.name.startsWith("张")).count()`, 1},
		{"endsWith", `db.from("emp").where((e) => e.name.endsWith("伟")).count()`, 1},
		{"数组in", `db.from("emp").where((e) => [1, 3].includes(e.deptId)).count()`, 3},
		{"空数组", `db.from("emp").where((e) => [].includes(e.deptId)).count()`, 0},
	}
	for _, c := range cases {
		n, sqlText := lambdaCount(t, s, root, "s_"+c.name+".js",
			`Response.Ok({ n: `+c.code+`, sql: "" });`)
		if n != c.want {
			t.Errorf("%s 得到 %v，期望 %v（sql=%s）", c.name, n, c.want, sqlText)
		}
	}
}

// 三种写法混用，or 的分组规则不能因为换了写法就变。
func TestLambdaMixedWithFragments(t *testing.T) {
	s, root := qbServer(t)

	n, sqlText := lambdaCount(t, s, root, "m1.js", `
const q = db.from("emp")
    .where((e) => e.deptId === 1)
    .orWhere("dept_id = 3")
    .where({ active: true })
    .where((e) => e.salary > 4000);
Response.Ok({ n: q.count(), sql: q.sql() });
`)
	// (dept 1 或 dept 3) 且 active 且 salary > 4000 → 张伟、李娜、陈静
	if n != 3 {
		t.Errorf("混用得到 %v，期望 3（sql=%s）", n, sqlText)
	}
	if !strings.Contains(sqlText, ") and (") {
		t.Errorf("or 组没有被括起来：%s", sqlText)
	}
}

func TestLambdaOrderBy(t *testing.T) {
	s, root := qbServer(t)
	got := runJSON(t, s, root, "o1.js", `
const rows = db.from("emp").where((e) => e.deptId === 2).orderBy((e) => e.salary, "desc").all();
Response.Ok({ first: rows[0].name, sql: db.from("emp").orderBy((e) => e.salary, "desc").sql() });
`)
	if got["first"] != "王强" && got["first"] != "刘洋" {
		t.Errorf("按 salary desc 的第一行应当是 dept 2 里 6000 的某人，得到 %v", got["first"])
	}
	if sqlText, _ := got["sql"].(string); !strings.Contains(sqlText, "order by salary desc") {
		t.Errorf("生成的 SQL 不对：%v", sqlText)
	}
}

func TestLambdaProjection(t *testing.T) {
	s, root := qbServer(t)
	got := runJSON(t, s, root, "p1.js", `
const rows = db.from("emp")
    .select((e) => ({ id: e.id, who: e.name, dept: e.deptId }))
    .where((e) => e.deptId === 1)
    .orderBy("id")
    .all();
const keys = Object.keys(rows[0]);
Response.Ok({ keys: keys, first: rows[0].who, sql: db.from("emp").select((e) => ({ id: e.id, who: e.name })).sql() });
`)
	keys, _ := got["keys"].([]interface{})
	if len(keys) != 3 || keys[0] != "id" || keys[1] != "who" || keys[2] != "dept" {
		t.Errorf("投影的列不对：%v", keys)
	}
	if got["first"] != "张伟" {
		t.Errorf("第一行 = %v", got["first"])
	}
	sqlText, _ := got["sql"].(string)
	if !strings.Contains(sqlText, "name as who") {
		t.Errorf("投影没生成别名：%s", sqlText)
	}
}

func TestLambdaErrors(t *testing.T) {
	s, root := qbServer(t)

	cases := []struct {
		name string
		code string
		want string
	}{
		{"拼错列名", `db.from("emp").where((e) => e.salry > 1).count();`, "没有列"},
		{"回调体写语句", `db.from("emp").where((e) => { return true; }).count();`, "不要写语句"},
		{"不支持的方法", `db.from("emp").where((e) => e.name.toUpperCase() === "A").count();`, "不支持调用"},
		{"三元", `db.from("emp").where((e) => (e.deptId === 1 ? true : false)).count();`, "三元"},
		{"参数个数", `db.from("emp").where((a, b) => a.id === b.id).count();`, "只接收一个参数"},
		{"整行当条件", `db.from("emp").where((e) => e).count();`, "整行"},
		{"裸列名", `db.from("emp").where((e) => id === 1).count();`, "列名要带参数前缀"},
	}
	for _, c := range cases {
		code, body := lambdaErr(t, s, root, "e_"+c.name+".js", c.code)
		if code == 200 {
			t.Errorf("%s：应当报错，实际成功（%s）", c.name, body)
			continue
		}
		if !strings.Contains(body, c.want) {
			t.Errorf("%s：报错里没有 %q：%s", c.name, c.want, body)
		}
	}
}

// 条件值的转义：字符串里的单引号必须加倍，不能变成 SQL。
func TestLambdaValueEscaping(t *testing.T) {
	s, root := qbServer(t)
	got := runJSON(t, s, root, "v1.js", `
const evil = "x' or '1'='1";
Response.Ok({ n: db.from("emp").where((e) => e.name === evil).count(), sql: "" });
`)
	if n, _ := got["n"].(float64); n != 0 {
		t.Errorf("注入串命中了 %v 行，说明值被当成 SQL 了", n)
	}
}

// 分页与投影组合：page 内部先数后取，两边用同一份条件。
func TestLambdaPage(t *testing.T) {
	s, root := qbServer(t)
	got := runJSON(t, s, root, "pg.js", `
const p = db.from("emp").where((e) => e.deptId > 0).orderBy((e) => e.id).page(2, 2);
Response.Ok({ total: p.total, pages: p.pages, size: p.size, ids: [p.rows[0].id, p.rows[1].id] });
`)
	if got["total"].(float64) != 5 || got["pages"].(float64) != 3 {
		t.Errorf("分页元信息不对：%v", got)
	}
	ids, _ := got["ids"].([]interface{})
	if len(ids) != 2 || ids[0].(float64) != 3 {
		t.Errorf("第二页应当从 id=3 开始：%v", ids)
	}

	var raw map[string]interface{}
	_ = json.Unmarshal([]byte("{}"), &raw)
}

// db.table.<表名>：等价于 db.from("表名")，表名不用写字符串。
func TestDBTableProperty(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "tb1.js", `
const n = db.table.emp.where((e) => e.deptId === 1).count();
const one = db.table.emp.where("id = ?", 3).one();
const cols = db.table.emp.select((e) => ({ id: e.id, who: e.name })).where((e) => e.id === 1).one();
const names = Object.keys(db.table).length;
Response.Ok({ n: n, name: one.name, who: cols.who, tables: names });
`)
	if n, _ := got["n"].(float64); n != 2 {
		t.Errorf("db.table.emp 的条件查询应当 2 行，得到 %v", n)
	}
	if got["name"] != "王强" || got["who"] != "张伟" {
		t.Errorf("链式方法与投影不对：%v", got)
	}
	if n, _ := got["tables"].(float64); n < 1 {
		t.Errorf("db.table 上应当能列出表名，得到 %v", n)
	}

	// 表不存在：取到 null，随后调用会明确失败（而不是静默返回空结果）
	code, body := lambdaErr(t, s, root, "tb2.js", `db.table.noSuchTable.where("id = 1").count();`)
	if code == 200 || !strings.Contains(body, "null") {
		t.Errorf("不存在的表应当报错：%d %q", code, body)
	}
}

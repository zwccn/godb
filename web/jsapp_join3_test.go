package web

import (
	"strings"
	"testing"
)

// ---- 三表以上：多次 leftJoin + toList（手册 §4.3.2）----
//
// 写法参照 FreeSql：from 列全部表，每次 leftJoin 只用相关的两个参数写一个 on，
// 第 k 次挂到第 k+1 张表。这里造 dept → emp → cert 一条三级链。

// join3Server 造三级关系：研发部(1) 下 Alice(1)/Bob(2)，市场部(2) 下 Carol(3)；
// Alice 有证书 A1，Bob/Carol 没证书（测右表 null）。
func join3Server(t *testing.T) (*Server, string) {
	t.Helper()
	s, root := jsAppServer(t)
	writeScript(t, root, "setup3.js", `
db.exec("create table j3_dept (id int4 primary key, name text)");
db.exec("create table j3_emp (id int4 primary key, name text, dept_id int4, salary numeric(10,2))");
db.exec("create table j3_cert (id int4 primary key, emp_id int4, title text)");
db.exec("insert into j3_dept (id, name) values (?, ?)", 1, "研发");
db.exec("insert into j3_dept (id, name) values (?, ?)", 2, "市场");
db.exec("insert into j3_emp (id, name, dept_id, salary) values (?, ?, ?, ?)", 1, "Alice", 1, 9000);
db.exec("insert into j3_emp (id, name, dept_id, salary) values (?, ?, ?, ?)", 2, "Bob", 1, 8000);
db.exec("insert into j3_emp (id, name, dept_id, salary) values (?, ?, ?, ?)", 3, "Carol", 2, 9500);
db.exec("insert into j3_cert (id, emp_id, title) values (?, ?, ?)", 1, 1, "A1");
Response.Text("ok");
`)
	if rr := runApp(t, s, "GET", "/app/setup3", "", nil); rr.Code != 200 {
		t.Fatalf("建表失败 %d %q", rr.Code, rr.Body.String())
	}
	return s, root
}

func TestJoin3ToList(t *testing.T) {
	s, root := join3Server(t)
	got := runJSON(t, s, root, "j3a.js", `
const list = db.from("j3_emp", "j3_dept", "j3_cert")
    .leftJoin((e, d, c) => e.deptId === d.id)
    .leftJoin((e, d, c) => e.id === c.empId)
    .orderBy((e) => e.id)
    .toList();
Response.Ok({
    n: list.length,
    firstName: list[0].j3_emp.name,
    firstDept: list[0].j3_dept.name,
    firstCert: list[0].j3_cert.title,
    bobCert: list[1].j3_cert === null ? "null" : "obj",
    keys: Object.keys(list[0])
});
`)
	if n, _ := got["n"].(float64); n != 3 {
		t.Fatalf("应当 3 行，得到 %v（响应 %v）", n, got)
	}
	if got["firstName"] != "Alice" || got["firstDept"] != "研发" || got["firstCert"] != "A1" {
		t.Errorf("第一行三级字段不对：%v", got)
	}
	if got["bobCert"] != "null" {
		t.Errorf("Bob 没证书应当给 null：%v", got)
	}
	keys, _ := got["keys"].([]interface{})
	if len(keys) != 3 {
		t.Errorf("toList 应当按三张表分组，得到键 %v", keys)
	}
}

// where 跨表 + count 走 join + sql() 应含两个 left join。
func TestJoin3WhereAndSQL(t *testing.T) {
	s, root := join3Server(t)
	got := runJSON(t, s, root, "j3b.js", `
const q = db.from("j3_emp", "j3_dept", "j3_cert")
    .leftJoin((e, d, c) => e.deptId === d.id)
    .leftJoin((e, d, c) => e.id === c.empId);
const hi = q.where((e, d, c) => d.name === "研发" && e.salary > 8500).toList();
Response.Ok({ n: hi.length, name: hi[0].j3_emp.name, sql: q.sql(), total: q.count() });
`)
	if n, _ := got["n"].(float64); n != 1 {
		t.Errorf("研发部薪资>8500 应当 1 行（Alice），得到 %v（响应 %v）", n, got)
	}
	if got["name"] != "Alice" {
		t.Errorf("过滤结果不对：%v", got)
	}
	if n, _ := got["total"].(float64); n != 3 {
		t.Errorf("count 走三表 join 应当 3 行，得到 %v", n)
	}
	sqlText, _ := got["sql"].(string)
	if strings.Count(sqlText, "left join ") != 2 {
		t.Errorf("SQL 应当有两个 left join：%s", sqlText)
	}
	if !strings.Contains(sqlText, "e__id") || !strings.Contains(sqlText, "d__id") || !strings.Contains(sqlText, "c__emp_id") {
		t.Errorf("三表默认列应当都带 别名__列：%s", sqlText)
	}
}

// all() 给平铺结果，列名是 别名__列。
func TestJoin3AllFlat(t *testing.T) {
	s, root := join3Server(t)
	got := runJSON(t, s, root, "j3c.js", `
const rows = db.from("j3_emp", "j3_dept", "j3_cert")
    .leftJoin((e, d, c) => e.deptId === d.id)
    .leftJoin((e, d, c) => e.id === c.empId)
    .all();
const k = Object.keys(rows[0]);
Response.Ok({ count: rows.length, hasEmp: k.indexOf("e__name") >= 0, hasDept: k.indexOf("d__name") >= 0, hasCert: k.indexOf("c__title") >= 0 });
`)
	if n, _ := got["count"].(float64); n != 3 {
		t.Errorf("平铺应当 3 行，得到 %v", n)
	}
	if got["hasEmp"] != true || got["hasDept"] != true || got["hasCert"] != true {
		t.Errorf("平铺列名应当含三张表的 别名__列：%v", got)
	}
}

// 错误口径：少写一次 join、参数名不一致、参数个数不对。
func TestJoin3Errors(t *testing.T) {
	s, root := join3Server(t)
	cases := []struct {
		name string
		code string
		want string
	}{
		{"少一次join", `db.from("j3_emp", "j3_dept", "j3_cert").leftJoin((e, d, c) => e.deptId === d.id).toList();`, "需要 2 次"},
		{"参数名不一致", `db.from("j3_emp", "j3_dept", "j3_cert").leftJoin((e, d, c) => e.deptId === d.id).leftJoin((x, y, z) => x.id === z.empId).toList();`, "同一组参数名"},
		{"参数个数不对", `db.from("j3_emp", "j3_dept", "j3_cert").leftJoin((e, d) => e.deptId === d.id).toList();`, "3 个参数"},
		{"join过多", `db.from("j3_emp", "j3_dept").leftJoin((e, d) => e.deptId === d.id).leftJoin((e, d) => e.id === d.id).toList();`, "次数够了"},
	}
	for _, c := range cases {
		code, body := lambdaErr(t, s, root, "j3e_"+c.name+".js", c.code)
		if code == 200 {
			t.Errorf("%s：应当报错，实际成功", c.name)
			continue
		}
		if !strings.Contains(body, c.want) {
			t.Errorf("%s：报错里没有 %q：%s", c.name, c.want, body)
		}
	}
}

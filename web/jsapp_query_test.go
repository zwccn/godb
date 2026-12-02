package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// qbServer 造一个有数据的库：5 行员工，salary 有两行相同（排序要稳定验证）。
func qbServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, root := jsAppServer(t)
	sess := s.DB.Session("qb")
	if _, err := s.DB.Exec(sess, `create table emp (
		id serial primary key,
		name varchar(20) not null,
		dept_id integer,
		salary numeric(10,2),
		active boolean
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	if _, err := s.DB.Exec(sess, `insert into emp (name, dept_id, salary, active) values
		('张伟', 1, 8000, true),
		('李娜', 1, 9500, true),
		('王强', 2, 6000, false),
		('刘洋', 2, 6000, true),
		('陈静', 3, 12000, true)`); err != nil {
		t.Fatalf("插数据: %v", err)
	}
	return s, root
}

// runJSON 跑一个脚本并把响应解成 map。
func runJSON(t *testing.T, s *Server, root, rel, script string) map[string]interface{} {
	t.Helper()
	writeScript(t, root, rel, script)
	rr := runApp(t, s, "GET", "/app/"+strings.TrimSuffix(rel, ".js"), "", nil)
	if rr.Code != 200 {
		t.Fatalf("%s 返回 %d：%s", rel, rr.Code, rr.Body.String())
	}
	var got map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("%s 的响应不是 JSON：%s", rel, rr.Body.String())
	}
	return got
}

// runFail 跑一个脚本，要求它报错，并返回错误信息。
func runFail(t *testing.T, s *Server, root, rel, script string) string {
	t.Helper()
	writeScript(t, root, rel, script)
	rr := runApp(t, s, "GET", "/app/"+strings.TrimSuffix(rel, ".js"), "", nil)
	if rr.Code == 200 {
		t.Fatalf("%s 本该报错，却成功了：%s", rel, rr.Body.String())
	}
	var out struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if out.Error.Message == "" {
		return rr.Body.String()
	}
	return out.Error.Message
}

// 基本链：筛选 + 排序 + 选列 + limit。
func TestQueryChainBasics(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "q1.js", `
const rows = db.from("emp")
    .select("id", "name")
    .where("dept_id = ?", 1)
    .orderBy("salary", "desc")
    .limit(2)
    .all();
Response.Ok({ n: rows.length, first: rows[0].name, second: rows[1].name, cols: Object.keys(rows[0]).join(",") });
`)
	if got["n"].(float64) != 2 {
		t.Errorf("行数 = %v，期望 2", got["n"])
	}
	// dept 1 的两行：李娜 9500、张伟 8000
	if got["first"] != "李娜" || got["second"] != "张伟" {
		t.Errorf("排序不对：%v, %v", got["first"], got["second"])
	}
	// select 只取了两列
	if got["cols"] != "id,name" {
		t.Errorf("列 = %v，期望 id,name", got["cols"])
	}
}

// 动态筛选：用 if 在 JS 里选链条（没有 whereIf 这个 API）。
//
// 这么写的两个好处：条件为假时 SQL 里根本没有那段（不拼 1=1），
// 索引该用得上还是用得上 —— 恒真条件会把计划退化成全表扫。
func TestQueryChainConditionalBranches(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "q2.js", `
const dept = Request.Int("dept", 0);
const kw = Request.Query.kw ?? "";
let q = db.from("emp");
if (dept > 0) {
    q = q.where("dept_id = ?", dept);
}
if (kw !== "") {
    q = q.where("name like ?", "%" + kw + "%");
}
Response.Ok({ all: q.count(), sql: q.sql() });
`)
	if got["all"].(float64) != 5 {
		t.Errorf("无条件时应当 5 行，得到 %v（sql=%v）", got["all"], got["sql"])
	}
	if strings.Contains(got["sql"].(string), "where") {
		t.Errorf("条件都为假时不该有 where：%v", got["sql"])
	}

	// 带上 dept=2：两行
	rr := runApp(t, s, "GET", "/app/q2?dept=2", "", nil)
	var got2 map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &got2); err != nil {
		t.Fatalf("响应不是 JSON：%s", rr.Body.String())
	}
	if got2["all"].(float64) != 2 {
		t.Errorf("dept=2 应当 2 行，得到 %v", got2["all"])
	}
	if !strings.Contains(got2["sql"].(string), "dept_id = 2") {
		t.Errorf("sql 里应当带上绑定后的值：%v", got2["sql"])
	}
}

// page：一次给出 rows / total / pages，且两段 SQL 用同一份条件。
func TestQueryChainPage(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "q3.js", `
const p = db.from("emp").orderBy("id").page(2, 2);
Response.Ok({ rows: p.rows.length, total: p.total, page: p.page, size: p.size, pages: p.pages, first: p.rows[0].id });
`)
	want := map[string]float64{"rows": 2, "total": 5, "page": 2, "size": 2, "pages": 3, "first": 3}
	for k, v := range want {
		if got[k].(float64) != v {
			t.Errorf("%s = %v，期望 %v", k, got[k], v)
		}
	}

	// 第 3 页只剩 1 行
	got3 := runJSON(t, s, root, "q3b.js", `
const p = db.from("emp").orderBy("id").page(3, 2);
Response.Ok({ rows: p.rows.length, total: p.total });
`)
	if got3["rows"].(float64) != 1 || got3["total"].(float64) != 5 {
		t.Errorf("第 3 页 = %v 行 / 共 %v，期望 1 / 5", got3["rows"], got3["total"])
	}
}

// 条件操作符：gte/lt/in/like/is。
func TestQueryChainOperators(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "q4.js", `
const a = db.from("emp").where({ salary: { gte: 6000, lt: 10000 } }).count();
const b = db.from("emp").where({ id: { in: [1, 3, 5] } }).count();
const c = db.from("emp").where({ name: { like: "李%" } }).count();
const d = db.from("emp").where({ dept_id: { is: null } }).count();
const e = db.from("emp").where({ active: { is: false } }).count();
const f = db.from("emp").where({ id: { in: [] } }).count();
const g = db.from("emp").where({ salary: { between: [9000, 12000] } }).count();
const h = db.from("emp").where({ active: true, dept_id: 1 }).count();
Response.Ok({ a: a, b: b, c: c, d: d, e: e, f: f, g: g, h: h });
`)
	// 6000~10000 之间：8000、9500、6000、6000 = 4 行
	// h：dept 1 且在职 = 张伟、李娜 2 行
	want := map[string]float64{"a": 4, "b": 3, "c": 1, "d": 0, "e": 1, "f": 0, "g": 2, "h": 2}
	for k, v := range want {
		if got[k].(float64) != v {
			t.Errorf("%s = %v，期望 %v", k, got[k], v)
		}
	}
}

// orWhere：和前面的条件用 OR 连接，且整体仍被括号包住。
func TestQueryChainOrWhere(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "q5.js", `
const q = db.from("emp").where("dept_id = ?", 1).orWhere("dept_id = ?", 3);
Response.Ok({ n: q.count(), sql: q.sql() });
`)
	if got["n"].(float64) != 3 {
		t.Errorf("1 或 3 部门应当 3 人，得到 %v", got["n"])
	}
	if !strings.Contains(got["sql"].(string), " or ") {
		t.Errorf("sql 里应当是 or：%v", got["sql"])
	}
}

// orWhere 之后再接 where：整组 or 要被括号包住。
//
// 只给每段自己套括号是不够的 —— `(A) or (B) and (C)` 里 and 结合更紧，
// 实际算 `A or (B and C)`：「1 或 3 部门」后面那个 and 条件等于白写。
func TestQueryChainOrWhereGrouping(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "q5b.js", `
const q = db.from("emp").where("dept_id = ?", 1).orWhere("dept_id = ?", 3).where("salary > ?", 10000);
Response.Ok({ n: q.count(), sql: q.sql() });
`)
	// (1 或 3 部门) 且 salary > 10000 → 只有陈静
	if n := got["n"].(float64); n != 1 {
		t.Errorf("(1 或 3 部门) 且 salary > 10000 应当 1 人，得到 %v（sql=%v）", n, got["sql"])
	}
	if sqlText, _ := got["sql"].(string); !strings.Contains(sqlText, ") and (") {
		t.Errorf("or 组没有被括号包住：%v", sqlText)
	}

	// 后面不接 and 的那种（纯 or）结果不变
	got = runJSON(t, s, root, "q5c.js", `
Response.Ok({ n: db.from("emp").where("dept_id = ?", 1).orWhere("dept_id = ?", 3).count() });
`)
	if n := got["n"].(float64); n != 3 {
		t.Errorf("1 或 3 部门应当 3 人，得到 %v", n)
	}
}

// 不可变：count() 之后同一个构造器还能查全部（不会被它改掉）。
func TestQueryChainImmutable(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "q6.js", `
const q = db.from("emp");
const total = q.count();
const rows = q.limit(2).all();
const again = q.all();
Response.Ok({ total: total, limited: rows.length, all: again.length });
`)
	if got["total"].(float64) != 5 || got["limited"].(float64) != 2 || got["all"].(float64) != 5 {
		t.Errorf("count=%v limit=%v all=%v，期望 5 / 2 / 5", got["total"], got["limited"], got["all"])
	}
}

// update / delete 用同一套条件；没有条件一律拒绝。
func TestQueryChainWrite(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "q7.js", `
const n1 = db.from("emp").where({ salary: { gt: 9000 } }).update({ active: false });
const after = db.from("emp").where({ active: false }).count();
const n2 = db.from("emp").where("dept_id = ?", 3).delete();
const left = db.from("emp").count();
Response.Ok({ updated: n1, inactive: after, deleted: n2, left: left });
`)
	if got["updated"].(float64) != 2 {
		t.Errorf("薪水 >9000 有 2 人，改了 %v", got["updated"])
	}
	// 原来的王强 + 改掉的李娜、陈静 = 3
	if got["inactive"].(float64) != 3 {
		t.Errorf("停用人数 = %v，期望 3", got["inactive"])
	}
	if got["deleted"].(float64) != 1 || got["left"].(float64) != 4 {
		t.Errorf("删了 %v 行，剩下 %v，期望 1 / 4", got["deleted"], got["left"])
	}

	// 无条件更新：拒绝
	msg := runFail(t, s, root, "q7b.js", `db.from("emp").update({ active: true });`)
	if !strings.Contains(msg, "没有条件") {
		t.Errorf("无条件 update 的报错不对：%s", msg)
	}
	msg = runFail(t, s, root, "q7c.js", `db.from("emp").delete();`)
	if !strings.Contains(msg, "没有条件") {
		t.Errorf("无条件 delete 的报错不对：%s", msg)
	}
}

// 列名核对：orderBy 写了不存在的列要报错（列名是直接进 SQL 的）。
func TestQueryChainRejectsBadColumn(t *testing.T) {
	s, root := qbServer(t)

	msg := runFail(t, s, root, "q8.js", `db.from("emp").orderBy("salary; drop table emp").all();`)
	if !strings.Contains(msg, "没有列") {
		t.Errorf("非法列名的报错不对：%s", msg)
	}
	msg = runFail(t, s, root, "q8b.js", `db.from("emp").select("count(*)").all();`)
	if !strings.Contains(msg, "只接受列名") {
		t.Errorf("表达式应当被拒绝：%s", msg)
	}
}

// 老接口也吃操作符：db.update/db.delete 的条件不再只能等值。
func TestDBUpdateDeleteOperators(t *testing.T) {
	s, root := qbServer(t)

	got := runJSON(t, s, root, "q9.js", `
const n = db.update("emp", { active: false }, { salary: { gte: 9500 } });
const m = db.delete("emp", { dept_id: { in: [3] } });
const left = db.from("emp").count();
Response.Ok({ updated: n, deleted: m, left: left });
`)
	if got["updated"].(float64) != 2 || got["deleted"].(float64) != 1 || got["left"].(float64) != 4 {
		t.Errorf("update=%v delete=%v left=%v，期望 2 / 1 / 4", got["updated"], got["deleted"], got["left"])
	}

	// 空条件仍然拒绝（旧行为不能退）
	msg := runFail(t, s, root, "q9b.js", `db.delete("emp", {});`)
	if !strings.Contains(msg, "条件不能为空") {
		t.Errorf("空条件应当拒绝：%s", msg)
	}
}

package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"godb/config"
	"godb/gojs"
)

// runApp 发一个 /app/* 请求并返回响应。
//
// 直接走 Routes()，不直连 handler：路由本身（前缀匹配、静态资源不抢）也要一起验证。
func runApp(t *testing.T, s *Server, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:5000"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	return rr
}

// ---- Request ----

func TestJSAppRequestObject(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "req.js", `
Response.Json({
    method: Request.Method,
    path: Request.Path,
    page: Request.Query.page,
    pageInt: Request.Int("page", 1),
    missingInt: Request.Int("nope", 7),
    badInt: Request.Int("bad", 9),
    ctype: Request.Headers["content-type"],
    body: Request.Body,
    parsed: Request.BodyJSON().name,
    badJSON: Request.BodyJSON() === null ? "null" : "obj"
});
`)

	rr := runApp(t, s, "POST", "/app/req?page=3&bad=abc",
		`{"name":"张伟"}`,
		map[string]string{"Content-Type": "application/json"})
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	var got map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是 JSON: %q", rr.Body.String())
	}
	want := map[string]interface{}{
		"method":     "POST",
		"path":       "/app/req",
		"page":       "3",   // Query 的值是字符串
		"pageInt":    3.0,   // Int 转成了数字
		"missingInt": 7.0,   // 缺失用默认值
		"badInt":     9.0,   // 非法也用默认值
		"ctype":      "application/json",
		"body":       `{"name":"张伟"}`,
		"parsed":     "张伟",
		"badJSON":    "obj",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v，期望 %v", k, got[k], v)
		}
	}

	// 请求体不是 JSON 时 BodyJSON 返回 null（不抛错）
	writeScript(t, root, "badjson.js", `Response.Text(String(Request.BodyJSON()));`)
	rr = runApp(t, s, "POST", "/app/badjson", `not json`, nil)
	if strings.TrimSpace(rr.Body.String()) != "null" {
		t.Errorf("坏 JSON 的 BodyJSON() = %q，期望 null", rr.Body.String())
	}
}

// ---- Response ----

func TestJSAppResponseObject(t *testing.T) {
	s, root := jsAppServer(t)

	cases := []struct {
		name     string
		script   string
		wantCode int
		wantType string
		wantBody string
	}{
		{"Text", `Response.Text("hi");`, 200, "text/plain; charset=utf-8", "hi"},
		{"Json", `Response.Json({a: 1});`, 200, "application/json; charset=utf-8", `{"a":1}`},
		{"Ok", `Response.Ok({ok: true});`, 200, "application/json; charset=utf-8", `{"ok":true}`},
		{"Fail", `Response.Fail(404, "没找到");`, 404, "application/json; charset=utf-8", `{"error":"没找到"}`},
		{"StatusWrite", `Response.Status(201); Response.Write("made");`, 201, "text/html; charset=utf-8", "made"},
		{"WriteAppend", `Response.Write("a"); Response.Write("b");`, 200, "text/html; charset=utf-8", "ab"},
		{"StatusOnly", `Response.Status(204);`, 204, "text/html; charset=utf-8", ""},
	}
	for _, c := range cases {
		writeScript(t, root, c.name+".js", c.script)
		rr := runApp(t, s, "GET", "/app/"+c.name, "", nil)
		if rr.Code != c.wantCode {
			t.Errorf("%s 状态 %d，期望 %d（body=%q）", c.name, rr.Code, c.wantCode, rr.Body.String())
		}
		if got := rr.Header().Get("Content-Type"); got != c.wantType {
			t.Errorf("%s Content-Type = %q，期望 %q", c.name, got, c.wantType)
		}
		if got := rr.Body.String(); got != c.wantBody {
			t.Errorf("%s body = %q，期望 %q", c.name, got, c.wantBody)
		}
		// 脚本的响应不该被缓存
		if got := rr.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s Cache-Control = %q", c.name, got)
		}
	}

	// 自定义头
	writeScript(t, root, "hdr.js", `Response.Header("X-Test", "1"); Response.Text("x");`)
	rr := runApp(t, s, "GET", "/app/hdr", "", nil)
	if got := rr.Header().Get("X-Test"); got != "1" {
		t.Errorf("自定义头 = %q", got)
	}

	// Fail 的状态码越界要兜到 500，不能把非法状态码发给客户端
	writeScript(t, root, "badfail.js", `Response.Fail(999, "x");`)
	if rr := runApp(t, s, "GET", "/app/badfail", "", nil); rr.Code != 500 {
		t.Errorf("Fail(999) 的状态码 = %d，期望兜到 500", rr.Code)
	}
}

// ---- db ----

func TestJSAppDBQuery(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "init.js", `
const [r1, e1] = db.try("drop table if exists gojs_t");
const [r2, e2] = db.try("create table gojs_t (id int4 primary key, name text, dept_id int4)");
if (e1 !== null || e2 !== null) { Response.Fail(500, "建表失败"); return; }
db.exec("insert into gojs_t (id, name, dept_id) values (?, ?, ?)", 1, "张伟", 10);
db.exec("insert into gojs_t (id, name, dept_id) values (?, ?, ?)", 2, "李娜", 10);
Response.Text("ok");
`)
	if rr := runApp(t, s, "GET", "/app/init", "", nil); rr.Code != 200 {
		t.Fatalf("建表失败: %d %q", rr.Code, rr.Body.String())
	}

	writeScript(t, root, "q.js", `
const all = db.query("select id, name from gojs_t order by id");
const one = db.one("select name from gojs_t where id = ?", 2);
const none = db.one("select * from gojs_t where id = ?", 99);
const filtered = db.query("select name from gojs_t where dept_id = ? order by id", 10);
Response.Json({
    count: all.length,
    first: all[0].name,
    secondId: all[1].id,
    one: one.name,
    none: none,
    filtered: filtered.length
});
`)
	rr := runApp(t, s, "GET", "/app/q", "", nil)
	if rr.Code != 200 {
		t.Fatalf("查询失败: %d %q", rr.Code, rr.Body.String())
	}
	want := `{"count":2,"first":"张伟","secondId":2,"one":"李娜","none":null,"filtered":2}`
	if rr.Body.String() != want {
		t.Errorf("响应 = %s\n期望 %s", rr.Body.String(), want)
	}

	// db.exec 返回影响行数
	writeScript(t, root, "exec.js", `
const n = db.exec("update gojs_t set name = ? where dept_id = ?", "改名", 10);
Response.Text(String(n));
`)
	if rr := runApp(t, s, "GET", "/app/exec", "", nil);
		strings.TrimSpace(rr.Body.String()) != "2" {
		t.Errorf("db.exec 返回 %q，期望 2", rr.Body.String())
	}
}

// db.try：唯一约束冲突要能拿到 SQLSTATE，而不是 500。
func TestJSAppDBTry(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "setup.js", `
db.try("drop table if exists gojs_u");
db.try("create table gojs_u (id int4 primary key, name text)");
Response.Text("ok");
`)
	runApp(t, s, "GET", "/app/setup", "", nil)

	writeScript(t, root, "dup.js", `
const [ok1, err1] = db.try("insert into gojs_u (id, name) values (?, ?)", 1, "a");
const [ok2, err2] = db.try("insert into gojs_u (id, name) values (?, ?)", 1, "b");
Response.Json({
    first: err1 === null ? "ok" : "err",
    second: err2 === null ? "ok" : "err",
    code: err2 === null ? null : err2.code,
    hasText: err2 !== null && err2.text.length > 0
});
`)
	rr := runApp(t, s, "GET", "/app/dup", "", nil)
	if rr.Code != 200 {
		t.Fatalf("db.try 不该让请求失败: %d %q", rr.Code, rr.Body.String())
	}
	var got map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是 JSON: %q", rr.Body.String())
	}
	if got["first"] != "ok" || got["second"] != "err" {
		t.Errorf("两次插入的结果 = %v / %v", got["first"], got["second"])
	}
	if got["code"] != "23505" {
		t.Errorf("唯一冲突的 SQLSTATE = %v，期望 23505", got["code"])
	}
	if got["hasText"] != true {
		t.Error("错误对象应当带 text")
	}
}

// db.query 出错时是**真错误**（500），这点和 db.try 不同：
// 查询写错是 bug，应该暴露出来。
func TestJSAppDBQueryErrorIsFatal(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "bad.js", `db.query("select * from no_such_table");`)
	rr := runApp(t, s, "GET", "/app/bad", "", nil)
	if rr.Code != 500 {
		t.Fatalf("状态 %d，期望 500（body=%q）", rr.Code, rr.Body.String())
	}
	var got map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("错误响应不是 JSON: %q", rr.Body.String())
	}
	if got["error"] != "runtime_error" {
		t.Errorf("error 字段 = %v", got["error"])
	}
	if got["line"] != 1.0 {
		t.Errorf("line = %v，期望 1", got["line"])
	}
}

// 参数绑定：值不会被当成 SQL。
func TestJSAppParamInjection(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "setup.js", `
db.try("drop table if exists gojs_i");
db.try("create table gojs_i (name text)");
Response.Text("ok");
`)
	runApp(t, s, "GET", "/app/setup", "", nil)

	// 恶意参数：如果拼字符串就会 drop 掉表
	writeScript(t, root, "inj.js", `
const evil = "'); drop table gojs_i; --";
db.exec("insert into gojs_i (name) values (?)", evil);
const rows = db.query("select name from gojs_i");
Response.Json({ n: rows.length, name: rows[0].name, same: rows[0].name === evil });
`)
	rr := runApp(t, s, "GET", "/app/inj", "", nil)
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	var got struct {
		N    int    `json:"n"`
		Name string `json:"name"`
		Same bool   `json:"same"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是 JSON: %q", rr.Body.String())
	}
	if got.N != 1 || !got.Same {
		t.Errorf("参数被当成 SQL 了：n=%d same=%v name=%q", got.N, got.Same, got.Name)
	}

	// 表还在（没被 drop）
	writeScript(t, root, "check.js", `Response.Text(String(db.query("select * from gojs_i").length));`)
	if rr := runApp(t, s, "GET", "/app/check", "", nil); strings.TrimSpace(rr.Body.String()) != "1" {
		t.Errorf("表被删掉了或者行数不对: %q", rr.Body.String())
	}
}

// 参数个数对不上要报错，不能默默少绑一个。
func TestJSAppParamCountMismatch(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "m1.js", `db.query("select ? as a, ? as b", 1);`)
	rr := runApp(t, s, "GET", "/app/m1", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "占位符") {
		t.Errorf("少传参数 → %d %q", rr.Code, rr.Body.String())
	}

	writeScript(t, root, "m2.js", `db.query("select 1");`)
	rr = runApp(t, s, "GET", "/app/m2", "", nil)
	if rr.Code != 200 {
		t.Errorf("没有参数的查询不该报错: %d %q", rr.Code, rr.Body.String())
	}
}

// ---- 对象式增删改 ----

func TestJSAppObjectCRUD(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "setup.js", `
db.try("drop table if exists gojs_c");
db.try("create table gojs_c (id int4 primary key, user_name text, dept_id int4)");
Response.Text("ok");
`)
	runApp(t, s, "GET", "/app/setup", "", nil)

	// 键名 camelCase → 列名 snake_case；insert 返回自增/主键值
	writeScript(t, root, "ins.js", `
const id = db.insert("gojs_c", { id: 7, userName: "张伟", deptId: 3 });
const n = db.insert("gojs_c", [
    { id: 8, userName: "李娜", deptId: 3 },
    { id: 9, userName: "王强", deptId: 4 }
]);
Response.Json({ id: id, batch: n });
`)
	rr := runApp(t, s, "GET", "/app/ins", "", nil)
	if rr.Code != 200 {
		t.Fatalf("插入失败: %d %q", rr.Code, rr.Body.String())
	}
	var got map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是 JSON: %q", rr.Body.String())
	}
	if got["id"] != 7.0 {
		t.Errorf("insert 返回 id = %v，期望 7", got["id"])
	}
	if got["batch"] != 2.0 {
		t.Errorf("批量插入返回 %v，期望 2", got["batch"])
	}

	// update / delete：条件也是对象，键名同样归一化
	writeScript(t, root, "upd.js", `
const u = db.update("gojs_c", { userName: "改名" }, { deptId: 3 });
const d = db.delete("gojs_c", { id: 9 });
const left = db.query("select id, user_name from gojs_c order by id");
Response.Json({ updated: u, deleted: d, left: left });
`)
	rr = runApp(t, s, "GET", "/app/upd", "", nil)
	if rr.Code != 200 {
		t.Fatalf("更新失败: %d %q", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"updated":2`) ||
		!strings.Contains(rr.Body.String(), `"deleted":1`) {
		t.Errorf("响应 = %s", rr.Body.String())
	}

	// 拼错列名要报错，不能静默忽略
	writeScript(t, root, "badcol.js", `db.insert("gojs_c", { noSuchColumn: 1 });`)
	rr = runApp(t, s, "GET", "/app/badcol", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "没有列") {
		t.Errorf("拼错列名 → %d %q", rr.Code, rr.Body.String())
	}

	// 空条件拒绝执行（否则就是整表删）
	writeScript(t, root, "nodel.js", `db.delete("gojs_c", {});`)
	rr = runApp(t, s, "GET", "/app/nodel", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "条件不能为空") {
		t.Errorf("空条件 → %d %q", rr.Code, rr.Body.String())
	}

	// 表名里塞 SQL 要挡住
	writeScript(t, root, "badtable.js", `db.delete("gojs_c; drop table gojs_c", { id: 1 });`)
	rr = runApp(t, s, "GET", "/app/badtable", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "非法字符") {
		t.Errorf("坏表名 → %d %q", rr.Code, rr.Body.String())
	}
}

// ---- 错误响应 ----

func TestJSAppErrorResponses(t *testing.T) {
	s, root := jsAppServer(t)

	// 语法错误：带行列，指到出事的那一行
	writeScript(t, root, "syn.js", "let a = 1;\nlet b = ;\n")
	rr := runApp(t, s, "GET", "/app/syn", "", nil)
	if rr.Code != 500 {
		t.Fatalf("语法错误状态 %d", rr.Code)
	}
	var got map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("不是 JSON: %q", rr.Body.String())
	}
	if got["error"] != "syntax_error" {
		t.Errorf("error = %v", got["error"])
	}
	if got["line"] != 2.0 {
		t.Errorf("line = %v，期望 2", got["line"])
	}
	if got["file"] != "syn.js" {
		t.Errorf("file = %v，期望 syn.js", got["file"])
	}

	// 运行时错误：带调用栈
	writeScript(t, root, "run.js", `
const inner = () => null.x;
const outer = () => inner();
outer();
`)
	rr = runApp(t, s, "GET", "/app/run", "", nil)
	if rr.Code != 500 {
		t.Fatalf("运行时错误状态 %d", rr.Code)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("不是 JSON: %q", rr.Body.String())
	}
	if got["error"] != "runtime_error" {
		t.Errorf("error = %v", got["error"])
	}
	stack, _ := got["stack"].([]interface{})
	if len(stack) < 2 {
		t.Fatalf("stack 太短: %v", got["stack"])
	}
	joined := ""
	for _, f := range stack {
		joined += f.(string) + "\n"
	}
	if !strings.Contains(joined, "inner") || !strings.Contains(joined, "outer") {
		t.Errorf("调用栈不完整:\n%s", joined)
	}

	// 超时：504，且 error 是 timeout（和脚本 bug 区分开）
	writeScript(t, root, "loop.js", `while (true) { }`)
	seed := config.Default()
	seed.JS.TimeoutSec = 1 // 别让测试等 5 秒
	store, err := config.Load(t.TempDir(), seed, nil)
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	s.Config = store
	rr = runApp(t, s, "GET", "/app/loop", "", nil)
	if rr.Code != 504 {
		t.Errorf("超时状态 %d，期望 504（body=%q）", rr.Code, rr.Body.String())
	}
}

// ?db= 选库：脚本要能打到指定的库上（手册 §4.5）。
func TestJSAppSelectDBByQuery(t *testing.T) {
	s, mgr, dir := newDBServer(t)
	if err := gojs.EnsureSiteWorkspace(gojs.SiteRoot(dir, "default")); err != nil {
		t.Fatalf("准备脚本目录: %v", err)
	}
	root := gojs.SiteRoot(dir, "default")

	if _, err := mgr.Create("shop"); err != nil {
		t.Fatalf("建库: %v", err)
	}

	writeScript(t, root, "which.js", `
db.try("drop table if exists mark_t");
db.try("create table mark_t (v text)");
db.exec("insert into mark_t (v) values (?)", "hit");
Response.Text(String(db.query("select v from mark_t").length));
`)

	// 默认库写一行
	if rr := runApp(t, s, "GET", "/app/which", "", nil); strings.TrimSpace(rr.Body.String()) != "1" {
		t.Fatalf("默认库: %q", rr.Body.String())
	}

	// shop 库是空的：同样的脚本会在那边**自己建表**，说明确实换了库
	writeScript(t, root, "count.js", `Response.Text(String(db.query("select * from mark_t").length));`)
	if rr := runApp(t, s, "GET", "/app/count", "", nil); strings.TrimSpace(rr.Body.String()) != "1" {
		t.Fatalf("默认库的行数: %q", rr.Body.String())
	}
	// shop 里还没有 mark_t，查询会报错（500）—— 证明确实没打在默认库上
	rr := runApp(t, s, "GET", "/app/count?db=shop", "", nil)
	if rr.Code != 500 {
		t.Errorf("?db=shop 时应当查不到默认库的表，实际 %d %q", rr.Code, rr.Body.String())
	}

	// 不存在的库：回落默认库（不报错），和 cookie 规则一致
	if rr := runApp(t, s, "GET", "/app/count?db=no_such_db", "", nil); rr.Code != 200 {
		t.Errorf("不存在的库应当回落默认库，实际 %d %q", rr.Code, rr.Body.String())
	}
}

// ---- M2-09~M2-12：require 与模块 ----

// 拆模块：相对路径、省略 .js、exports 两种写法、index.js 回落。
func TestJSAppRequire(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "lib/util.js", `
const join = (a, b) => a + "/" + b;
const money = (n) => n.toFixed(2);
module.exports = { join, money };
`)
	writeScript(t, root, "lib/index.js", `
module.exports = { name: "lib", twice: (x) => x * 2 };
`)
	writeScript(t, root, "api/users.js", `
const util = require("../lib/util");
const lib = require("../lib");
Response.Json({ path: util.join("a", "b"), money: util.money(3), libName: lib.name, twice: lib.twice(21) });
`)

	rr := runApp(t, s, "GET", "/app/api/users", "", nil)
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	want := `{"path":"a/b","money":"3.00","libName":"lib","twice":42}`
	if got := strings.TrimSpace(rr.Body.String()); got != want {
		t.Errorf("响应 %s，期望 %s", got, want)
	}
}

// 越界要 403：web/ 之外的任何文件都读不到
func TestJSAppRequireForbidden(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "escape.js", `
const x = require("../../config.json");
`)
	rr := runApp(t, s, "GET", "/app/escape", "", nil)
	if rr.Code != 500 {
		t.Fatalf("状态 %d，期望 500（脚本里报错）", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "越界") {
		t.Errorf("响应 %q 里没有提到越界", rr.Body.String())
	}

	// 不带 ./ 的路径直接拒（没有 node_modules）
	writeScript(t, root, "bare.js", `const x = require("lodash");`)
	rr = runApp(t, s, "GET", "/app/bare", "", nil)
	if !strings.Contains(rr.Body.String(), "只支持相对路径") {
		t.Errorf("裸模块名的响应是 %q", rr.Body.String())
	}
}

// 模块缓存按请求隔离：两个请求之间模块里的 let 不共享
func TestJSAppModuleCachePerRequest(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "lib/counter.js", `
let n = 0;
const bump = () => { n = n + 1; return n; };
module.exports = { bump };
`)
	writeScript(t, root, "twice.js", `
const c = require("./lib/counter");
const a = c.bump();
const b = c.bump();
const again = require("./lib/counter").bump();
Response.Text(a + "," + b + "," + again);
`)

	for i := 0; i < 2; i++ {
		rr := runApp(t, s, "GET", "/app/twice", "", nil)
		if got := strings.TrimSpace(rr.Body.String()); got != "1,2,3" {
			t.Errorf("第 %d 次请求得到 %q，期望 1,2,3（同一次运行内模块只执行一次）", i+1, got)
		}
	}
}

// 循环依赖不死循环：拿到的是半成品 exports
func TestJSAppCircularRequire(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "lib/a.js", `
const b = require("./b");
module.exports = { name: "a", hasB: b !== null, bName: b.name ?? null };
`)
	writeScript(t, root, "lib/b.js", `
const a = require("./a");
module.exports = { name: "b", aName: a.name ?? null };
`)
	writeScript(t, root, "circ.js", `
const a = require("./lib/a");
const b = require("./lib/b");
Response.Json({ aName: a.name, bName: b.name, bSawA: b.aName });
`)

	rr := runApp(t, s, "GET", "/app/circ", "", nil)
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"aName":"a"`) {
		t.Errorf("响应是 %q", rr.Body.String())
	}
}

// ---- M3-01：出网 ----

// withFetch 给测试服务器挂上带出网配置的配置存储。
func withFetch(t *testing.T, s *Server, enabled bool, hosts []string) {
	t.Helper()
	seed := config.Default()
	seed.JS.Fetch = config.JSFetch{
		Enabled:    config.Bool(enabled),
		AllowHosts: hosts,
	}
	cfg, err := config.Load(t.TempDir(), seed, nil)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	s.WithConfig(cfg, nil)
}

// 没开的时候要给出"去哪儿开"，而不是 fetch 未定义
func TestJSAppFetchDisabled(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "f.js", `
const r = fetch("http://127.0.0.1:1/x");
Response.Text("不应该走到这里");
`)
	rr := runApp(t, s, "GET", "/app/f", "", nil)
	if rr.Code != 500 {
		t.Fatalf("状态 %d，期望 500", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "未开启") {
		t.Errorf("报错是 %q，期望提到未开启", rr.Body.String())
	}
}

// 开是开了，但内网地址没白名单 → 拒（SSRF 的第一道门）
func TestJSAppFetchBlocksPrivate(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("secret"))
	}))
	defer up.Close()

	s, root := jsAppServer(t)
	withFetch(t, s, true, nil)
	writeScript(t, root, "f.js", `
const r = fetch("`+up.URL+`/x");
Response.Json({ body: r.body });
`)
	rr := runApp(t, s, "GET", "/app/f", "", nil)
	// 被策略拒绝是"写错了地址"，必须抛出来（500 + 说明），不能变成 r.error 糊过去
	if rr.Code != 500 {
		t.Fatalf("状态 %d，期望 500；body=%q", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if !strings.Contains(body, "内网") {
		t.Errorf("响应 %q 里应该说明被内网策略拒绝", body)
	}
	if strings.Contains(body, "secret") {
		t.Errorf("内网内容泄出去了：%q", body)
	}
}

// 白名单放行后能真的取到数据，方法/头/体都要透传
func TestJSAppFetchWhitelisted(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Echo", "yes")
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, `{"method":%q,"body":%q,"ct":%q}`, r.Method, string(body), r.Header.Get("Content-Type"))
	}))
	defer up.Close()

	s, root := jsAppServer(t)
	withFetch(t, s, true, []string{"127.0.0.1"})
	writeScript(t, root, "f.js", `
const r = fetch("`+up.URL+`/echo", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ a: 1 })
});
const j = r.json();
Response.Json({ ok: r.ok, status: r.status, echo: r.headers["x-echo"], method: j.method, body: j.body, ct: j.ct });
`)
	rr := runApp(t, s, "GET", "/app/f", "", nil)
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	want := `{"ok":true,"status":200,"echo":"yes","method":"POST","body":"{\"a\":1}","ct":"application/json"}`
	if got := strings.TrimSpace(rr.Body.String()); got != want {
		t.Errorf("响应 %s\n期望 %s", got, want)
	}
}

// 响应体超上限要截断并给出标记
func TestJSAppFetchTruncates(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("x"), 4096))
	}))
	defer up.Close()

	s, root := jsAppServer(t)
	seed := config.Default()
	seed.JS.Fetch = config.JSFetch{Enabled: config.Bool(true), AllowHosts: []string{"127.0.0.1"}, MaxKB: 1}
	cfg, err := config.Load(t.TempDir(), seed, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.WithConfig(cfg, nil)

	writeScript(t, root, "f.js", `
const r = fetch("`+up.URL+`/big");
Response.Json({ len: r.body.length, truncated: r.truncated });
`)
	rr := runApp(t, s, "GET", "/app/f", "", nil)
	want := `{"len":1024,"truncated":true}`
	if got := strings.TrimSpace(rr.Body.String()); got != want {
		t.Errorf("响应 %s，期望 %s", got, want)
	}
}

// ---- M3-03：insertMany ----

func TestJSAppInsertMany(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "seed.js", `
const n = db.query("select 1");
Response.Text("ok");
`)
	// 建表 + 批量插 + 读回
	writeScript(t, root, "many.js", `
db.exec("create table bulk (id serial primary key, name varchar(20), n int)");
const rows = [];
for (let i = 0; i < 450; i++) {
    rows.push({ name: "x" + i, n: i });
}
const inserted = db.insertMany("bulk", rows);
const total = db.one("select count(*) as c from bulk").c;
Response.Json({ inserted, total });
`)
	rr := runApp(t, s, "GET", "/app/many", "", nil)
	want := `{"inserted":450,"total":450}`
	if got := strings.TrimSpace(rr.Body.String()); got != want {
		t.Fatalf("响应 %s，期望 %s（状态 %d）", got, want, rr.Code)
	}

	// 字段集合不一致必须拒绝，并指出第几行
	writeScript(t, root, "mixed.js", `
db.exec("create table bulk2 (id serial primary key, a int, b int)");
db.insertMany("bulk2", [{ a: 1, b: 2 }, { a: 3 }]);
`)
	rr = runApp(t, s, "GET", "/app/mixed", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "第 2 行") {
		t.Errorf("状态 %d，响应 %q", rr.Code, rr.Body.String())
	}
}

// ---- M3-04：AST 缓存 ----

// 缓存不能吃掉"改了文件就生效"，也不能把语法错误缓存下来
func TestJSAppASTCacheInvalidates(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "v.js", `Response.Text("v1");`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/v", "", nil).Body.String()); got != "v1" {
		t.Fatalf("第一次得到 %q", got)
	}

	writeScript(t, root, "v.js", `Response.Text("v2 longer");`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/v", "", nil).Body.String()); got != "v2 longer" {
		t.Fatalf("改完文件后得到 %q，期望 v2 longer", got)
	}

	// 语法错误不进缓存：改好之后必须能跑
	writeScript(t, root, "v.js", `Response.Text("oops")`)
	rr := runApp(t, s, "GET", "/app/v", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "syntax_error") {
		t.Fatalf("语法错误应回 500 + syntax_error，实际 %d %q", rr.Code, rr.Body.String())
	}
	writeScript(t, root, "v.js", `Response.Text("fixed");`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/v", "", nil).Body.String()); got != "fixed" {
		t.Errorf("改好之后得到 %q", got)
	}
}

// ---- M3-02：事务 ----

// 提交与回滚：两条路都要能立刻看到结果
func TestJSAppTransaction(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "setup.js", `
db.exec("create table tx_t (id serial primary key, v text)");
Response.Text("ok");
`)
	if rr := runApp(t, s, "GET", "/app/setup", "", nil); rr.Code != 200 {
		t.Fatalf("建表失败 %d %q", rr.Code, rr.Body.String())
	}

	// 提交后可见
	writeScript(t, root, "commit.js", `
const tx = db.begin();
tx.insert("tx_t", { v: "committed" });
tx.commit();
Response.Json({ n: db.one("select count(*) as c from tx_t").c });
`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/commit", "", nil).Body.String()); got != `{"n":1}` {
		t.Errorf("提交后 count = %s，期望 1", got)
	}

	// 回滚后不可见
	writeScript(t, root, "rollback.js", `
const tx = db.begin();
tx.insert("tx_t", { v: "discarded" });
tx.rollback();
Response.Json({ n: db.one("select count(*) as c from tx_t").c });
`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/rollback", "", nil).Body.String()); got != `{"n":1}` {
		t.Errorf("回滚后 count = %s，期望还是 1", got)
	}

	// 忘了 commit：报错 + 自动回滚（不能让写入悄悄生效，也不能把锁带进下一个请求）
	writeScript(t, root, "forget.js", `
const tx = db.begin();
tx.insert("tx_t", { v: "forgotten" });
Response.Json({ n: 1 });
`)
	rr := runApp(t, s, "GET", "/app/forget", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "自动回滚") {
		t.Fatalf("忘提交应回 500 + 自动回滚，实际 %d %q", rr.Code, rr.Body.String())
	}
	writeScript(t, root, "count.js", `Response.Json({ n: db.one("select count(*) as c from tx_t").c });`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/count", "", nil).Body.String()); got != `{"n":1}` {
		t.Errorf("忘提交之后 count = %s，期望 1（那次插入应被回滚）", got)
	}

	// 嵌套事务与重复收尾都要说清楚
	writeScript(t, root, "nested.js", `
const tx = db.begin();
db.begin();
Response.Text("不该到这里");
`)
	rr = runApp(t, s, "GET", "/app/nested", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "不支持嵌套") {
		t.Errorf("嵌套 begin 的响应是 %d %q", rr.Code, rr.Body.String())
	}

	writeScript(t, root, "twice.js", `
const tx = db.begin();
tx.commit();
tx.commit();
`)
	rr = runApp(t, s, "GET", "/app/twice", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "没有进行中的事务") {
		t.Errorf("重复 commit 的响应是 %d %q", rr.Code, rr.Body.String())
	}
}

// 事务里出错（唯一约束）之后，会话必须还能用 —— 不能把连接卡成 aborted 状态
func TestJSAppTransactionErrorRecovers(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "setup2.js", `
db.exec("create table tx_u (id serial primary key, k text unique)");
db.exec("insert into tx_u (k) values ('a')");
Response.Text("ok");
`)
	if rr := runApp(t, s, "GET", "/app/setup2", "", nil); rr.Code != 200 {
		t.Fatalf("建表失败 %d %q", rr.Code, rr.Body.String())
	}

	writeScript(t, root, "dup.js", `
const tx = db.begin();
const [r, err] = tx.try("insert into tx_u (k) values ('a')");
tx.rollback();
Response.Json({ code: err === null ? null : err.code });
`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/dup", "", nil).Body.String()); got != `{"code":"23505"}` {
		t.Errorf("唯一冲突后的事务响应是 %s", got)
	}

	// 下一次请求照常能查
	writeScript(t, root, "after.js", `Response.Json({ n: db.one("select count(*) as c from tx_u").c });`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/after", "", nil).Body.String()); got != `{"n":1}` {
		t.Errorf("冲突回滚之后 count = %s，期望 1", got)
	}
}

// 手写 BEGIN 要被挡下来：那种事务没人收尾，锁会跟着会话跑到下一个请求
func TestJSAppRawBeginRejected(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "raw.js", `db.exec("BEGIN");`)
	rr := runApp(t, s, "GET", "/app/raw", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "db.begin") {
		t.Errorf("手写 BEGIN 的响应是 %d %q", rr.Code, rr.Body.String())
	}
}

// 事务里失败一条 → 整个事务作废，commit 必须如实报错（不能假装成功）
func TestJSAppTransactionAborted(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "setup3.js", `
db.exec("create table tx_a (id serial primary key, v text)");
Response.Text("ok");
`)
	if rr := runApp(t, s, "GET", "/app/setup3", "", nil); rr.Code != 200 {
		t.Fatalf("建表失败 %d %q", rr.Code, rr.Body.String())
	}

	writeScript(t, root, "abort.js", `
const tx = db.begin();
tx.try("insert into tx_a (v) values ('lost')");
tx.try("update no_such_table set x = 1");
tx.commit();
Response.Text("不该到这里");
`)
	rr := runApp(t, s, "GET", "/app/abort", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "作废") {
		t.Fatalf("aborted 事务的 commit 应报错，实际 %d %q", rr.Code, rr.Body.String())
	}

	writeScript(t, root, "count3.js", `Response.Json({ n: db.one("select count(*) as c from tx_a").c });`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/count3", "", nil).Body.String()); got != `{"n":0}` {
		t.Errorf("aborted 事务里的插入不该留下，count = %s", got)
	}
}

// 手写的 COMMIT/ROLLBACK 也要挡：它们会让 tx 句柄和真实状态对不上
func TestJSAppRawCommitRejected(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "raw2.js", `db.exec("commit");`)
	rr := runApp(t, s, "GET", "/app/raw2", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "tx.commit") {
		t.Errorf("手写 COMMIT 的响应是 %d %q", rr.Code, rr.Body.String())
	}
}

// ---- Request.Cookies ----

func TestJSAppCookies(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "ck.js", `
Response.Json({
    session: Request.Cookies.session ?? null,
    theme: Request.Cookies.theme ?? null,
    missing: Request.Cookies.nope ?? "空"
});
`)
	rr := runApp(t, s, "GET", "/app/ck", "", map[string]string{
		"Cookie": "session=abc123; theme=dark",
	})
	want := `{"session":"abc123","theme":"dark","missing":"空"}`
	if got := strings.TrimSpace(rr.Body.String()); got != want {
		t.Errorf("响应 %s，期望 %s", got, want)
	}

	// 没有 cookie 时是空对象，不是 null，脚本可以无条件取
	writeScript(t, root, "ck2.js", `Response.Json({ keys: Object.keys(Request.Cookies).length });`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/ck2", "", nil).Body.String()); got != `{"keys":0}` {
		t.Errorf("无 cookie 时得到 %s", got)
	}
}

// ---- 路径参数 [id].js ----

func TestJSAppPathParams(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "api/users/[id].js", `
Response.Json({ id: Request.Params.id, path: Request.Path });
`)
	rr := runApp(t, s, "GET", "/app/api/users/42", "", nil)
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	want := `{"id":"42","path":"/app/api/users/42"}`
	if got := strings.TrimSpace(rr.Body.String()); got != want {
		t.Errorf("响应 %s，期望 %s", got, want)
	}

	// 精确文件优先于参数文件
	writeScript(t, root, "api/users/me.js", `Response.Text("exact");`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/api/users/me", "", nil).Body.String()); got != "exact" {
		t.Errorf("精确文件被参数文件盖住了：%s", got)
	}

	// 目录里没有 [x].js 时照旧 404
	writeScript(t, root, "api/orders/list.js", `Response.Text("list");`)
	if rr := runApp(t, s, "GET", "/app/api/orders/9", "", nil); rr.Code != 404 {
		t.Errorf("没有参数文件时应 404，实际 %d", rr.Code)
	}

	// 没有参数时是空对象
	writeScript(t, root, "plain.js", `Response.Json({ n: Object.keys(Request.Params).length });`)
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/plain", "", nil).Body.String()); got != `{"n":0}` {
		t.Errorf("无参数时得到 %s", got)
	}
}

// 表单与 cookie：Request.Form / Request.Form 与 Request.Cookie(name)。
//
// 为什么单独测：HTML 表单直接 POST 过来时 Body 是 `a=1&b=2`，没有这两个之前
// 每个脚本都要自己 split + decode（`+` 和 %XX 的转义最容易漏）。
func TestJSAppRequestFormAndCookie(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "form.js", `
Response.Json({
    name: Request.Form.name,
    city: Request.Form["city"],
    id: Request.Int("id", 0),
    missing: Request.Form.nope === null ? "null" : "obj",
    sid: Request.Cookie("sid"),
    noCookie: Request.Cookie("nope") === null ? "null" : "obj"
});
`)

	rr := runApp(t, s, "POST", "/app/form",
		"name=%E5%BC%A0%E4%BC%9F&city=%E6%B7%B1%E5%9C%B3+A&id=7",
		map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
			"Cookie":       "sid=abc123; other=1",
		})
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	var got map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是 JSON：%s", rr.Body.String())
	}
	want := map[string]interface{}{
		"name": "张伟",
		"city": "深圳 A", // `+` 要当空格
		"id":   7.0,      // Int 在查询串里找不到时退到表单
		// 没这个字段时 Form.xxx 是 null（对象里没有键）
		"missing":  "null",
		"sid":      "abc123",
		"noCookie": "null",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v，期望 %v（body=%s）", k, got[k], v, rr.Body.String())
		}
	}

	// multipart：文本字段照收，文件字段跳过
	body := strings.Join([]string{
		"--BOUNDARY",
		`Content-Disposition: form-data; name="title"`,
		"",
		"季度报表",
		"--BOUNDARY",
		`Content-Disposition: form-data; name="upload"; filename="a.txt"`,
		"Content-Type: text/plain",
		"",
		"file-content",
		"--BOUNDARY--",
		"",
	}, "\r\n")
	writeScript(t, root, "mp.js", `Response.Json({ title: Request.Form.title, up: Request.Form.upload === null ? "null" : "obj" });`)
	rr = runApp(t, s, "POST", "/app/mp", body,
		map[string]string{"Content-Type": "multipart/form-data; boundary=BOUNDARY"})
	if rr.Code != 200 {
		t.Fatalf("multipart 状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	got = nil
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("multipart 响应不是 JSON：%s", rr.Body.String())
	}
	if got["title"] != "季度报表" || got["up"] != "null" {
		t.Errorf("multipart 表单字段不对：%v", got)
	}
}

// 试运行：把 /app/* 的结果收进 JSON 回给编辑器。
func TestJSAppRunEndpoint(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "api/echo.js", `
Response.Json({
    method: Request.Method,
    q: Request.Query.q,
    body: Request.Body
});
`)
	run := func(remote, payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/jsapp/run", strings.NewReader(payload))
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		s.Routes().ServeHTTP(rec, req)
		return rec
	}

	rec := run("127.0.0.1:5000", `{"path":"api/echo.js","method":"POST","query":"?q=hi","body":"{\"a\":1}"}`)
	if rec.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rec.Code, rec.Body.String())
	}
	var out struct {
		Status  int               `json:"status"`
		Ms      float64           `json:"ms"`
		Path    string            `json:"path"`
		Method  string            `json:"method"`
		Body    string            `json:"body"`
		Headers map[string]string `json:"headers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON：%s", rec.Body.String())
	}
	if out.Status != 200 || out.Path != "/app/api/echo" || out.Method != "POST" {
		t.Errorf("外壳不对：%+v", out)
	}
	if !strings.Contains(out.Body, `"q":"hi"`) || !strings.Contains(out.Body, `"method":"POST"`) {
		t.Errorf("脚本拿到的请求不对：%s", out.Body)
	}
	if !strings.HasPrefix(out.Headers["Content-Type"], "application/json") {
		t.Errorf("Content-Type 没带回来：%+v", out.Headers)
	}

	// 脚本不存在：HTTP 200，但外壳里的 status 是 404（编辑器要能显示出来）
	rec = run("127.0.0.1:5000", `{"path":"nope.js"}`)
	var miss struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &miss)
	if rec.Code != 200 || miss.Status != 404 {
		t.Errorf("不存在的脚本应当外壳 200 / 内部 404，实际 %d / %d", rec.Code, miss.Status)
	}

	// 远程不许跑
	if rec := run("10.1.2.3:5000", `{"path":"api/echo.js"}`); rec.Code != 403 {
		t.Errorf("远程应当 403，实际 %d", rec.Code)
	}
}

// 试运行的正文类型：编辑器里只有一个正文框，没有选类型的地方，
// 所以没显式给就按正文长相猜。猜错的表现是 Request.Form 恒为空 ——
// 那看起来像脚本写错了，其实只是头没对。
func TestJSAppRunBodyContentType(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "echo.js", `
Response.Json({
    ct: Request.Headers["content-type"],
    kw: Request.Form.kw === null ? null : Request.Form.kw,
    a: Request.BodyJSON() === null ? null : Request.BodyJSON().a,
    raw: Request.Body
});
`)

	run := func(payload string) map[string]interface{} {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/jsapp/run", strings.NewReader(payload))
		req.RemoteAddr = "127.0.0.1:5000"
		// 关键：控制台的 api() 就是这么发的。以前这个头会被 clone 进合成请求，
		// 于是"没有才补 application/json"那句永远不生效。
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.Routes().ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("外壳状态 %d，body=%q", rec.Code, rec.Body.String())
		}
		var out struct {
			Body string `json:"body"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("外壳不是 JSON：%s", rec.Body.String())
		}
		got := map[string]interface{}{}
		if err := json.Unmarshal([]byte(out.Body), &got); err != nil {
			t.Fatalf("脚本响应不是 JSON：%s", out.Body)
		}
		return got
	}

	// 表单：没给类型也要能当表单读
	got := run(`{"path":"echo.js","method":"POST","body":"kw=%E5%BC%A0&dept=2"}`)
	if got["ct"] != "application/x-www-form-urlencoded" {
		t.Errorf("表单正文的 Content-Type = %v", got["ct"])
	}
	if got["kw"] != "张" {
		t.Errorf("Request.Form.kw = %v，期望 张（表单被当成 JSON 了？）", got["kw"])
	}

	// JSON：还是按 JSON 发，BodyJSON 能解
	got = run(`{"path":"echo.js","method":"POST","body":"{\"a\":1}"}`)
	if got["ct"] != "application/json" || got["a"] != 1.0 {
		t.Errorf("JSON 正文：ct=%v a=%v", got["ct"], got["a"])
	}

	// 显式指定优先（以后前端要加下拉框，不用再改后端）
	got = run(`{"path":"echo.js","method":"POST","body":"a=1","contentType":"text/plain"}`)
	if got["ct"] != "text/plain" {
		t.Errorf("显式 Content-Type 被忽略了：%v", got["ct"])
	}

	// 不像 JSON 也不像表单：纯文本，且不被当成表单
	got = run(`{"path":"echo.js","method":"POST","body":"hello world"}`)
	if got["ct"] != "text/plain; charset=utf-8" || got["raw"] != "hello world" {
		t.Errorf("纯文本正文：ct=%v raw=%v", got["ct"], got["raw"])
	}
}

// 脚本全库共用：?db=shop 只切库，不切代码。
//
// 这一条踩过坑：执行用 <库目录>/web、编辑器看 <数据目录>/web，多库时
// "编辑器里能看见、访问 404"。现在两边都走数据目录。
func TestScriptsSharedAcrossDBs(t *testing.T) {
	s, mgr, dir := newDBServer(t)
	if err := gojs.EnsureSiteWorkspace(gojs.SiteRoot(dir, "default")); err != nil {
		t.Fatalf("准备脚本目录: %v", err)
	}
	root := gojs.SiteRoot(dir, "default")
	if _, err := mgr.Create("shop"); err != nil {
		t.Fatalf("建库: %v", err)
	}
	writeScript(t, root, "shared.js", `Response.Ok({ hit: 1 });`)

	for _, q := range []string{"", "?db=shop"} {
		rr := runApp(t, s, "GET", "/app/shared"+q, "", nil)
		if rr.Code != 200 {
			t.Errorf("GET /app/shared%s → %d %q（脚本应当全库共用）", q, rr.Code, rr.Body.String())
		}
	}
}

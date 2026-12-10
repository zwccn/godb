package web

import (
	"encoding/json"
	"regexp"
	"net/url"
	"net/http/httptest"
	"strings"
	"testing"
)

// jsappReq 发一个 /api/jsapp 请求。
func jsappReq(t *testing.T, s *Server, method string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/jsapp", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes()
}

func TestJSAppStatsAPI(t *testing.T) {
	s, root := jsAppServer(t)
	jsStat.reset()

	writeScript(t, root, "api/topics.js", `Response.Text("list");`)
	writeScript(t, root, "api/users/[id].js", `Response.Text(Request.Params.id);`)
	writeScript(t, root, "index.js", `Response.Text("home");`)

	// 先打两次，其中一次失败
	runApp(t, s, "GET", "/app/api/topics", "", nil)
	writeScript(t, root, "boom.js", `null.x;`)
	runApp(t, s, "GET", "/app/boom", "", nil)

	code, body := jsappReq(t, s, "GET")
	if code != 200 {
		t.Fatalf("状态 %d，body=%q", code, body)
	}
	var d struct {
		Enabled  bool `json:"enabled"`
		Scripts  []struct {
			Path string `json:"path"`
			URL  string `json:"url"`
			Size int64  `json:"size"`
		} `json:"scripts"`
		Overview struct {
			Calls   int64 `json:"calls"`
			Errors  int64 `json:"errors"`
			Scripts int   `json:"scripts"`
		} `json:"overview"`
		Recent []struct {
			Path   string `json:"path"`
			Status int    `json:"status"`
			Ms     int64  `json:"ms"`
		} `json:"recent"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatalf("响应不是 JSON: %q", body)
	}

	if !d.Enabled {
		t.Error("enabled 应为 true")
	}
	// 清单：三个脚本都在，参数段的 URL 写成 :id，index 写成 /app
	urls := map[string]string{}
	for _, sc := range d.Scripts {
		urls[sc.Path] = sc.URL
	}
	if urls["api/users/[id].js"] != "/app/api/users/:id" {
		t.Errorf("参数脚本的 URL = %q", urls["api/users/[id].js"])
	}
	if urls["index.js"] != "/app" {
		t.Errorf("index 的 URL = %q", urls["index.js"])
	}
	// 数量只要和清单一致（EnsureWorkspace 还会放一个示例 index.js）
	if d.Overview.Scripts != len(d.Scripts) || d.Overview.Scripts < 3 {
		t.Errorf("脚本数 = %d（清单 %d 条），至少应有 3", d.Overview.Scripts, len(d.Scripts))
	}

	// 统计：两次调用，一次 500
	if d.Overview.Calls != 2 || d.Overview.Errors != 1 {
		t.Errorf("概览 = %+v，期望 2 次调用 1 个错误", d.Overview)
	}
	if len(d.Recent) != 2 {
		t.Fatalf("最近请求 %d 条，期望 2", len(d.Recent))
	}
	// 最新的排前面
	if d.Recent[0].Path != "/app/boom" || d.Recent[0].Status != 500 {
		t.Errorf("最近一条 = %+v", d.Recent[0])
	}
	if d.Recent[1].Path != "/app/api/topics" || d.Recent[1].Status != 200 {
		t.Errorf("第二条 = %+v", d.Recent[1])
	}

	// 清空
	if code, _ := jsappReq(t, s, "POST"); code != 200 {
		t.Fatalf("清空返回 %d", code)
	}
	_, body = jsappReq(t, s, "GET")
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	if d.Overview.Calls != 0 || len(d.Recent) != 0 {
		t.Errorf("清空后仍有 %d 次调用 / %d 条记录", d.Overview.Calls, len(d.Recent))
	}
	if d.Overview.Scripts < 3 || len(d.Scripts) < 3 {
		t.Errorf("清空不该影响脚本清单，实际 %d", d.Overview.Scripts)
	}
}

// 按脚本聚合：哪个脚本错了、最慢多少
func TestJSAppStatsByScript(t *testing.T) {
	s, root := jsAppServer(t)
	jsStat.reset()
	writeScript(t, root, "a.js", `Response.Text("a");`)
	writeScript(t, root, "b.js", `null.x;`)

	runApp(t, s, "GET", "/app/a", "", nil)
	runApp(t, s, "GET", "/app/b", "", nil)

	_, body := jsappReq(t, s, "GET")
	if !strings.Contains(string(body), `"path":"b.js"`) {
		t.Errorf("按脚本聚合里没有 b.js: %s", body)
	}
	// 出错的排前面
	var d struct {
		ByScript []struct {
			Path   string `json:"path"`
			Calls  int64  `json:"calls"`
			Errors int64  `json:"errors"`
		} `json:"byScript"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	if len(d.ByScript) < 2 || d.ByScript[0].Path != "b.js" || d.ByScript[0].Errors != 1 {
		t.Errorf("聚合排序不对: %+v", d.ByScript)
	}
}

// ---- 单个脚本：内容 + 符号 + 依赖模块的导出名 ----

func jsappFileReq(t *testing.T, s *Server, path string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/jsapp/file?path="+url.QueryEscape(path), nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes()
}

func TestJSAppFileAPI(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "lib/format.js", `
const money = (n) => Number(n).toFixed(2);
const pct = (a, b) => b === 0 ? "0.0%" : "x";
module.exports = { money, pct };
`)
	src := `const fmt = require("../lib/format");
const rows = db.query("select 1");
const total = rows.length;
Response.Json({ money: fmt.money(1), total: total });
`
	writeScript(t, root, "api/report.js", src)

	code, body := jsappFileReq(t, s, "api/report.js")
	if code != 200 {
		t.Fatalf("状态 %d，body=%q", code, body)
	}
	var v struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		ETag    string `json:"etag"`
		Symbols *struct {
			Decls []struct {
				Name   string   `json:"name"`
				Kind   string   `json:"kind"`
				Params []string `json:"params"`
			} `json:"decls"`
			Exports []struct{ Name string } `json:"exports"`
		} `json:"symbols"`
		Modules []struct {
			Spec    string `json:"spec"`
			File    string `json:"file"`
			Module  string `json:"module"`
			Exports []struct {
				Name   string   `json:"name"`
				Params []string `json:"params"`
			} `json:"exports"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("响应不是 JSON: %q", body)
	}
	if v.Content != src {
		t.Errorf("返回的内容与磁盘上的不一致")
	}
	if v.ETag == "" {
		t.Error("缺 etag（保存时要用它做冲突检测）")
	}
	if v.Symbols == nil {
		t.Fatal("没有符号")
	}
	// 本地名字：fmt / rows / total
	names := map[string]bool{}
	for _, d := range v.Symbols.Decls {
		names[d.Name] = true
	}
	for _, want := range []string{"fmt", "rows", "total"} {
		if !names[want] {
			t.Errorf("本地符号里缺 %s（现有 %v）", want, names)
		}
	}
	// 依赖的模块被解析到具体文件，并带出导出名
	if len(v.Modules) != 1 {
		t.Fatalf("模块 %d 个，期望 1", len(v.Modules))
	}
	m := v.Modules[0]
	if m.File != "lib/format.js" || m.Module != "fmt" {
		t.Errorf("模块 = %+v，期望 lib/format.js / fmt", m)
	}
	if len(m.Exports) != 2 || m.Exports[0].Name != "money" {
		t.Errorf("导出 = %+v，期望 money/pct", m.Exports)
	}
	if strings.Join(m.Exports[0].Params, ",") != "n" {
		t.Errorf("导出函数的形参 = %v，期望 [n]", m.Exports[0].Params)
	}
}

// 语法错误的文件也要能看到源码（否则用户没法在页面里修它），只是没有符号
func TestJSAppFileSyntaxError(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "bad.js", "const = 1;\nResponse.Text(\"x\");")

	code, body := jsappFileReq(t, s, "bad.js")
	if code != 200 {
		t.Fatalf("状态 %d，期望 200（源码要能看见）", code)
	}
	var v struct {
		Error *struct {
			Line int `json:"line"`
			Col  int `json:"col"`
			Msg  string `json:"message"`
		} `json:"error"`
		Symbols interface{} `json:"symbols"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("响应不是 JSON: %q", body)
	}
	if v.Error == nil || v.Error.Line != 1 {
		t.Errorf("错误信息 = %+v，期望第 1 行", v.Error)
	}
	if v.Symbols != nil {
		t.Error("语法错误时不该给符号")
	}
}

// 路径越界要 403；不存在的要 404
func TestJSAppFileRejectsEscape(t *testing.T) {
	s, _ := jsAppServer(t)

	if code, _ := jsappFileReq(t, s, "../config.json"); code != 403 {
		t.Errorf("越界状态 %d，期望 403", code)
	}
	if code, _ := jsappFileReq(t, s, "nope.js"); code != 404 {
		t.Errorf("不存在状态 %d，期望 404", code)
	}
	if code, _ := jsappFileReq(t, s, ""); code != 400 {
		t.Errorf("缺参数状态 %d，期望 400", code)
	}
}

// 注解 → 行形状：列类型要和真表一致
func TestJSAppFileTypeAnnotations(t *testing.T) {
	s, root := jsAppServer(t)
	sess := s.DB.Session("anno")
	if _, err := s.DB.Exec(sess, `create table anno_emp (id serial primary key, name varchar(20) not null, salary numeric(10,2))`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	writeScript(t, root, "anno.js", `/** @type {GojsSchema["anno_emp"][]} */
const rows = db.query("select * from anno_emp");
rows[0].name;
`)

	_, body := jsappFileReq(t, s, "anno.js")
	var v struct {
		Vars map[string]struct {
			Table   string `json:"table"`
			Source  string `json:"source"`
			Columns []struct {
				Name    string `json:"name"`
				Type    string `json:"type"`
				NotNull bool   `json:"notNull"`
			} `json:"columns"`
		} `json:"vars"`
		Tables []string `json:"tables"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("响应不是 JSON: %q", body)
	}
	got := v.Vars["rows"]
	if got.Source != "annotation" || got.Table != "anno_emp" {
		t.Fatalf("vars[rows] = %+v", got)
	}
	if len(got.Columns) != 3 {
		t.Fatalf("列 %d 个: %+v", len(got.Columns), got.Columns)
	}
	var salary string
	for _, c := range got.Columns {
		if c.Name == "salary" {
			salary = c.Type
		}
	}
	if salary != "numeric(10,2)" {
		t.Errorf("salary 的类型 = %q", salary)
	}
	// 表名列表要带上，注解里补全表名靠它
	found := false
	for _, name := range v.Tables {
		if name == "anno_emp" {
			found = true
		}
	}
	if !found {
		t.Errorf("tables 里没有 anno_emp: %v", v.Tables)
	}
}

// 注解引用了不存在的表：不给假列，宁可没有
func TestJSAppFileAnnotationUnknownTable(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "ghost.js", `/** @type {GojsSchema["no_such_table"][]} */
const rows = db.query("select 1");
`)
	_, body := jsappFileReq(t, s, "ghost.js")
	var v struct {
		Vars map[string]json.RawMessage `json:"vars"`
	}
	_ = json.Unmarshal(body, &v)
	if _, ok := v.Vars["rows"]; ok {
		t.Errorf("不存在的表不该给列: %q", body)
	}
}

// 不写注解也能有列名：表名就写在 SQL 里，没必要再让人写一遍
func TestJSAppFileInferredColumns(t *testing.T) {
	s, root := jsAppServer(t)
	sess := s.DB.Session("infer")
	if _, err := s.DB.Exec(sess, `create table inf_t (id serial primary key, a int, b text)`); err != nil {
		t.Fatalf("建表: %v", err)
	}

	cases := []struct {
		name, src, wantCols string
	}{
		{"select *", `const rows = db.query("select * from inf_t");`, "id,a,b"},
		{"列子集", `const one = db.query("select a, b from inf_t");`, "a,b"},
		// JOIN 推不出（行里混着两张表的列），不给
		{"join 不推", `const j = db.query("select * from inf_t x join inf_t y on x.id = y.id");`, ""},
		// 有别名说明列名不是原列名
		{"别名不推", `const al = db.query("select a as aa from inf_t");`, ""},
		// 函数/聚合不推
		{"聚合不推", `const c = db.query("select count(*) from inf_t");`, ""},
		// 表不存在不推
		{"表不存在不推", `const n = db.query("select * from nope");`, ""},
		// SQL 是拼出来的，静态看不出来
		{"拼接不推", `const p = db.query("select * from inf_t where a = " + 1);`, ""},
	}
	for _, c := range cases {
		// 文件名要把非字母数字换掉：`select *` 里的星号在 Windows 上是非法字符
		file := "inf_" + regexp.MustCompile(`[^A-Za-z0-9]+`).ReplaceAllString(c.name, "_") + ".js"
		writeScript(t, root, file, c.src)
		_, body := jsappFileReq(t, s, file)
		var v struct {
			Vars map[string]struct {
				Source  string `json:"source"`
				Columns []struct {
					Name string `json:"name"`
				} `json:"columns"`
			} `json:"vars"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatalf("%s: 响应不是 JSON: %q", c.name, body)
		}
		var got []string
		for name, vv := range v.Vars {
			_ = name
			if vv.Source != "inferred" {
				continue
			}
			for _, col := range vv.Columns {
				got = append(got, col.Name)
			}
		}
		if got := strings.Join(got, ","); got != c.wantCols {
			t.Errorf("%s: 推断出 %q，期望 %q", c.name, got, c.wantCols)
		}
	}
}

// 注解优先于推断（用户明说了，就不该被我们的推断改掉）
func TestJSAppFileAnnotationWinsOverInference(t *testing.T) {
	s, root := jsAppServer(t)
	sess := s.DB.Session("both")
	if _, err := s.DB.Exec(sess, `create table both_t (id serial primary key, a int, b int)`); err != nil {
		t.Fatal(err)
	}
	writeScript(t, root, "both.js", `/** @type {GojsSchema["both_t"][]} */
const rows = db.query("select a from both_t");
`)
	_, body := jsappFileReq(t, s, "both.js")
	var v struct {
		Vars map[string]struct {
			Source  string `json:"source"`
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
		} `json:"vars"`
	}
	_ = json.Unmarshal(body, &v)
	got := v.Vars["rows"]
	if got.Source != "annotation" {
		t.Errorf("来源 = %q，期望 annotation", got.Source)
	}
	if len(got.Columns) != 3 {
		t.Errorf("注解应给整表 3 列，实际 %d", len(got.Columns))
	}
}

// 语法错误的文件也要能看到源码（否则用户没法在页面里修它），只是没有符号

// as(...) 标注也要能让编辑器拿到列：表类型与自定义形状两种
func TestJSAppFileAsShapes(t *testing.T) {
	s, root := jsAppServer(t)
	sess := s.DB.Session("as")
	if _, err := s.DB.Exec(sess, `create table as_t (id serial primary key, name text not null, sal numeric(10,2))`); err != nil {
		t.Fatalf("建表: %v", err)
	}

	writeScript(t, root, "as_table.js", `
const T = type("as_t");
const rows = as(T, db.query("select * from as_t"));
const inlineRow = as(type("as_t"), db.query("select * from as_t"));
`)
	writeScript(t, root, "as_shape.js", `
const ApiUser = type({ id: "number", name: "string", tags: ["string"], nick: "string?" });
const u = as(ApiUser, JSON.parse("{}"));
`)

	check := func(file, wantVar, wantTable string, wantCols int) {
		t.Helper()
		_, body := jsappFileReq(t, s, file)
		var v struct {
			Vars map[string]struct {
				Table   string `json:"table"`
				Source  string `json:"source"`
				Columns []struct {
					Name    string `json:"name"`
					Type    string `json:"type"`
					NotNull bool   `json:"notNull"`
				} `json:"columns"`
			} `json:"vars"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatalf("%s: 响应不是 JSON: %q", file, body)
		}
		got, ok := v.Vars[wantVar]
		if !ok {
			t.Fatalf("%s: 没有 %s（现有 %v）\n%s", file, wantVar, keysOf(v.Vars), body)
		}
		if got.Source != "as" {
			t.Errorf("%s: 来源 = %q，期望 as", file, got.Source)
		}
		if got.Table != wantTable {
			t.Errorf("%s: 表 = %q，期望 %q", file, got.Table, wantTable)
		}
		if len(got.Columns) != wantCols {
			t.Errorf("%s: 列 %d 个，期望 %d", file, len(got.Columns), wantCols)
		}
	}

	check("as_table.js", "rows", "as_t", 3)
	check("as_table.js", "inlineRow", "as_t", 3)
	check("as_shape.js", "u", "", 4)

	// 自定义形状的列类型来自字面量（数组写成 [string]）
	_, body := jsappFileReq(t, s, "as_shape.js")
	var v struct {
		Vars map[string]struct {
			Columns []struct {
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"columns"`
		} `json:"vars"`
	}
	_ = json.Unmarshal(body, &v)
	types := map[string]string{}
	for _, c := range v.Vars["u"].Columns {
		types[c.Name] = c.Type
	}
	if types["tags"] != "[string]" {
		t.Errorf("tags 类型 = %q，期望 [string]", types["tags"])
	}
	if types["id"] != "number" {
		t.Errorf("id 类型 = %q，期望 number", types["id"])
	}
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// chainTables：变量 → 表名，只认一眼看得出的两种赋值。
func TestChainTables(t *testing.T) {
	got := chainTables(`
const a = db.table.employees;
let b = db.from("topics");
const c = db.from(tblName);      // 表名是变量：不推
const d = 1;
`)
	if got["a"] != "employees" || got["b"] != "topics" {
		t.Errorf("应当认出 a→employees、b→topics，实际 %v", got)
	}
	if _, ok := got["c"]; ok {
		t.Errorf("表名是变量的不该猜：%v", got)
	}
	if len(got) != 2 {
		t.Errorf("只应当有两条：%v", got)
	}
}

// 三表以上：from 里的全部字面量表都按 + 拼接，lambda 第 N 个参数对第 N 张表。
func TestChainTablesMulti(t *testing.T) {
	got := chainTables(`
const q = db.from("employees", "departments", "orders");
const r = db.old.from("topics", "categories", "types");
`)
	if got["q"] != "employees+departments+orders" {
		t.Errorf("三表应当拼成 a+b+c，实际 %v", got["q"])
	}
	if got["r"] != "old:topics+categories+types" {
		t.Errorf("别名库三表应当带 old: 前缀，实际 %v", got["r"])
	}
}

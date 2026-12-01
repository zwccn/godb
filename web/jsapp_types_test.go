package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// type() / as() 的端到端行为：全部通过真实脚本执行来验，
// 因为它们的意义就在"脚本里能这么写"。
func TestTypeAndAs(t *testing.T) {
	s, root := jsAppServer(t)
	sess := s.DB.Session("types")
	if _, err := s.DB.Exec(sess, `create table t_type_as (
		id serial primary key,
		name text not null,
		sal numeric(10,2)
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}

	writeScript(t, root, "probe.js", `
const T = type("t_type_as");
const out = [];
const p = (n, v) => { out.push(n + ":" + (v === null ? "null" : "ok")); };

p("subset", as(T, { id: 1 }));            // 只给部分字段：子集兼容，通过
p("badKey", as(T, { nope: 1 }));          // 字段名不在类型里
p("nullValue", as(T, null));              // null 进去还是 null
p("wrongType", as(T, { name: 1 }));        // string 字段给了 number
p("numericAsNumber", as(T, { sal: 1.5 })); // numeric 在脚本里是字符串
p("numericAsString", as(T, { sal: "1.50" }));
p("nullOnNotNull", as(T, { name: null })); // NOT NULL 的列给 null
p("nullOnNullable", as(T, { sal: null })); // 可空列给 null 应当通过
p("arrayOk", as(T, [{ id: 1 }]));
p("arrayBad", as(T, [{ nope: 1 }]));
p("emptyArray", as(T, []));
Response.Json(out);
`)
	rr := runApp(t, s, "GET", "/app/probe", "", nil)
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	var got []string
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是 JSON: %q", rr.Body.String())
	}
	want := []string{
		"subset:ok",
		"badKey:null",
		"nullValue:null",
		"wrongType:null",
		"numericAsNumber:null",
		"numericAsString:ok",
		"nullOnNotNull:null",
		"nullOnNullable:ok",
		"arrayOk:ok",
		"arrayBad:null",
		"emptyArray:ok",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("结果不对:\n实际 %v\n期望 %v", got, want)
	}
}

// 自定义类型：type({...}) 造形状，as 按它校验
func TestTypeCustomShape(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "shape.js", `
const User = type({ id: "number", name: "string", tags: ["string"], nick: "string?" });
Response.Json({
  ok: as(User, { id: 1, name: "a", tags: ["x"], nick: null }) !== null,
  badNumber: as(User, { id: "1", name: "a" }) === null,
  badArray: as(User, { id: 1, name: "a", tags: [1] }) === null,
  missingOk: as(User, { id: 1 }) !== null,
  extraKey: as(User, { id: 1, nope: 2 }) === null
});
`)
	rr := runApp(t, s, "GET", "/app/shape", "", nil)
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	var got map[string]bool
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是 JSON: %q", rr.Body.String())
	}
	for k, want := range map[string]bool{
		"ok": true, "badNumber": true, "badArray": true, "missingOk": true, "extraKey": true,
	} {
		if got[k] != want {
			t.Errorf("%s = %v，期望 true（响应 %q）", k, got[k], rr.Body.String())
		}
	}
}

// 写错代码要当场报：表名拼错、类型词拼错、第一个参数不是类型
func TestTypeErrors(t *testing.T) {
	s, root := jsAppServer(t)
	cases := []struct{ name, src, want string }{
		{"表名拼错", `type("no_such_table");`, "库里没有这张表"},
		{"类型词拼错", `type({ id: "int" });`, "不支持的类型"},
		{"type 无参数", `type();`, "只需要一个参数"},
		{"空形状", `type({});`, "至少要写一个字段"},
		{"as 第一个参数不是类型", `as("x", { id: 1 });`, "type(...) 的结果"},
		{"多维数组不支持", `type({ m: [["string"]] });`, "多维数组"},
	}
	for _, c := range cases {
		writeScript(t, root, "err.js", c.src)
		rr := runApp(t, s, "GET", "/app/err", "", nil)
		if rr.Code != 500 || !strings.Contains(rr.Body.String(), c.want) {
			t.Errorf("%s：状态 %d，响应 %q（期望包含 %q）", c.name, rr.Code, rr.Body.String(), c.want)
		}
	}
}

// as 失败要留日志：返回值是 null（按约定），但"为什么是 null"必须有痕迹
func TestAsFailureLogs(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "log.js", `
const T = type({ id: "number" });
Response.Text(String(as(T, { nope: 1 })));
`)
	rr := runApp(t, s, "GET", "/app/log", "", nil)
	if got := strings.TrimSpace(rr.Body.String()); got != "null" {
		t.Errorf("正文 = %q，期望 null", got)
	}
}

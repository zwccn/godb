package web

import (
	"strings"
	"testing"
)

// ---- db.tx(fn)：自动事务（正常返回提交，抛错回滚）----

func txServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, root := jsAppServer(t)
	writeScript(t, root, "setup.js", `
db.exec("create table txa_t (id serial primary key, v text)");
Response.Text("ok");
`)
	if rr := runApp(t, s, "GET", "/app/setup", "", nil); rr.Code != 200 {
		t.Fatalf("建表失败 %d %q", rr.Code, rr.Body.String())
	}
	return s, root
}

// 正常返回：提交，并且回调的返回值原样带出来。
func TestDBTxCommit(t *testing.T) {
	s, root := txServer(t)

	got := runJSON(t, s, root, "tc.js", `
const id = db.tx((t) => {
    t.insert("txa_t", { v: "committed" });
    return 42;
});
Response.Ok({ id: id, n: db.one("select count(*) as c from txa_t").c });
`)
	if n, _ := got["n"].(float64); n != 1 {
		t.Errorf("提交后应当 1 行，得到 %v", n)
	}
	if id, _ := got["id"].(float64); id != 42 {
		t.Errorf("回调的返回值应当原样返回，得到 %v", got["id"])
	}
}

// 回调里抛错：回滚，错误原样往上抛（不能被"回滚失败"覆盖）。
func TestDBTxRollbackOnError(t *testing.T) {
	s, root := txServer(t)

	code, body := lambdaErr(t, s, root, "te.js", `
db.tx((t) => {
    t.insert("txa_t", { v: "lost" });
    const boom = null.x;
});
`)
	if code == 200 {
		t.Fatalf("回调抛错时整个请求应当失败，实际成功：%s", body)
	}
	if !strings.Contains(body, "null") {
		t.Errorf("报错里应当是回调里那个错：%s", body)
	}

	got := runJSON(t, s, root, "tc2.js", `Response.Ok({ n: db.one("select count(*) as c from txa_t").c });`)
	if n, _ := got["n"].(float64); n != 0 {
		t.Errorf("回滚后应当 0 行，得到 %v", n)
	}
}

// 回调里有一条语句失败（用 tx.try 吞掉了错误）：事务在数据库那边已作废，
// 不能静默提交。
func TestDBTxAborted(t *testing.T) {
	s, root := txServer(t)

	code, body := lambdaErr(t, s, root, "ta.js", `
db.tx((t) => {
    t.insert("txa_t", { v: "lost" });
    t.try("update no_such_table set x = 1");
});
`)
	if code == 200 || !strings.Contains(body, "作废") {
		t.Fatalf("事务作废时应当报错并说明，实际 %d %q", code, body)
	}

	got := runJSON(t, s, root, "tc3.js", `Response.Ok({ n: db.one("select count(*) as c from txa_t").c });`)
	if n, _ := got["n"].(float64); n != 0 {
		t.Errorf("作废的事务不该留下数据，得到 %v 行", n)
	}
}

// 不能嵌套：tx 里再 tx / 再 begin 都要说清楚。
func TestDBTxNoNesting(t *testing.T) {
	s, root := txServer(t)

	code, body := lambdaErr(t, s, root, "tn.js", `
db.tx((t) => {
    return db.tx((u) => u.query("select 1"));
});
`)
	if code == 200 || !strings.Contains(body, "不支持嵌套") {
		t.Errorf("嵌套 tx：%d %q", code, body)
	}

	code, body = lambdaErr(t, s, root, "tn2.js", `
db.tx((t) => {
    return db.begin();
});
`)
	if code == 200 || !strings.Contains(body, "已经在事务里") {
		t.Errorf("tx 里再 begin：%d %q", code, body)
	}
}

// 参数不是函数要说清楚。
func TestDBTxBadArg(t *testing.T) {
	s, root := txServer(t)
	code, body := lambdaErr(t, s, root, "tb.js", `db.tx(1);`)
	if code == 200 || !strings.Contains(body, "要传一个函数") {
		t.Errorf("非函数参数：%d %q", code, body)
	}
}

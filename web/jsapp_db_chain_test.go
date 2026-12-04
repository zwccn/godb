package web

import (
	"strings"
	"testing"

	"godb/config"
	"godb/gojs"
)

// 链式查询在别名句柄上同样可用：from/table、where/orderBy/limit/select、one/count/page。
// 构造器复用同一份实现（newQuery 绑的是该句柄的 run），这里钉住"真的跑在那个库上"。
func TestJSAppDBLinkChainOps(t *testing.T) {
	s, dir := siteServer(t)
	blogRoot := gojs.SiteRoot(dir, "blog")
	if err := config.SaveSiteDB(blogRoot, config.SiteDBCfg{
		AllowDBs: []string{"blog", "godb"},
		Links:    map[string]string{"old": "godb"},
	}); err != nil {
		t.Fatalf("写 db.js：%v", err)
	}

	writeScript(t, gojs.SiteRoot(dir, "default"), "api/seed.js",
		`db.exec("create table chain (id int, name text)");
		 db.insertMany("chain", [{ id: 1, name: "a" }, { id: 2, name: "b" }, { id: 3, name: "c" }]);
		 db.exec("create table chain2 (id int, chain_id int, tag text)");
		 db.insertMany("chain2", [{ id: 10, chain_id: 1, tag: "x" }, { id: 11, chain_id: 2, tag: "y" }]);
		 Response.Ok(1);`)
	if rr := serveSite(s, "default", "GET", "/app/api/seed"); rr.Code != 200 {
		t.Fatalf("建表失败：%d %q", rr.Code, rr.Body.String())
	}

	writeScript(t, blogRoot, "api/chain.js",
		`const rows = db.old.from("chain").where((r) => r.id > 1).orderBy("id", "desc").limit(1).select("id", "name").all();
		 const byTable = db.old.table.chain.where({ name: "a" }).one();
		 const n = db.old.from("chain").count();
		 const page = db.old.from("chain").page(1, 2);
		 const joined = db.old.from("chain", "chain2").leftJoin((c, d) => c.id === d.chain_id).toList();
		 Response.Ok({ rows: rows, one: byTable, n: n, pages: page.pages, total: page.total, joined: joined.length });`)
	rr := serveSite(s, "blog", "GET", "/app/api/chain")
	if rr.Code != 200 {
		t.Fatalf("别名上的链式查询失败：%d %q", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if !strings.Contains(body, `"id":3`) {
		t.Fatalf("orderBy+limit 结果不对：%q", body)
	}
	if !strings.Contains(body, `"name":"a"`) {
		t.Fatalf("db.old.table.chain.where().one() 不对：%q", body)
	}
	if !strings.Contains(body, `"n":3`) || !strings.Contains(body, `"pages":2`) || !strings.Contains(body, `"total":3`) {
		t.Fatalf("count/page 不对：%q", body)
	}
	// leftJoin 保留左表 3 行（chain2 只有两行能配上）
	if !strings.Contains(body, `"joined":3`) {
		t.Fatalf("两表 leftJoin 结果不对：%q", body)
	}
}

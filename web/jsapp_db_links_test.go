package web

import (
	"strings"
	"testing"

	"godb/config"
	"godb/gojs"
)

// db.<别名> / db.use()：一个脚本里同时用两个库。
//
// 场景按真实用法搭：blog 站点默认连 blog 库，但要把一行结果写到 godb 库
// （历史数据）。别名 db.js 里声明，脚本里用 db.old 访问。
func TestJSAppDBLinksAcrossDatabases(t *testing.T) {
	s, dir := siteServer(t)
	blogRoot := gojs.SiteRoot(dir, "blog")

	// blog 站点允许两个库，别名 old 指向 godb（主库）。
	if err := config.SaveSiteDB(blogRoot, config.SiteDBCfg{
		AllowDBs:  []string{"blog", "godb"},
		DefaultDB: "blog",
		Links:     map[string]string{"old": "godb"},
	}); err != nil {
		t.Fatalf("写 blog 的 db.js：%v", err)
	}

	// 在 godb 库里建一张表并写一行（走主站点的默认库）。
	writeScript(t, gojs.SiteRoot(dir, "default"), "api/setup.js",
		`db.exec("create table legacy (id int, tag text)");
		 db.insert("legacy", { id: 7, tag: "old" });
		 Response.Ok({ ok: true });`)
	if rr := serveSite(s, "default", "GET", "/app/api/setup"); rr.Code != 200 {
		t.Fatalf("建表失败：%d %q", rr.Code, rr.Body.String())
	}

	// 别名读：blog 默认库没有 legacy 表，能查出来就说明真的走了 godb。
	writeScript(t, blogRoot, "api/alias.js",
		`const n = db.old.from("legacy").count();
		 Response.Ok({ n: n, db: db.name });`)
	rr := serveSite(s, "blog", "GET", "/app/api/alias")
	if rr.Code != 200 {
		t.Fatalf("别名跨库查询失败：%d %q", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"n":1`) {
		t.Fatalf("查到的不是 godb 里的数据：%q", rr.Body.String())
	}

	// db.use("godb") 现取，不写配置也能用。
	writeScript(t, blogRoot, "api/use.js",
		`const h = db.use("godb");
		 Response.Ok({ n: h.from("legacy").count() });`)
	if rr := serveSite(s, "blog", "GET", "/app/api/use"); rr.Code != 200 ||
		!strings.Contains(rr.Body.String(), `"n":1`) {
		t.Fatalf("db.use 失败：%d %q", rr.Code, rr.Body.String())
	}

	// 白名单外的库：db.use 要明确拒绝，且说清楚允许哪些。
	writeScript(t, blogRoot, "api/deny.js", `Response.Ok({ n: db.use("nope").query("select 1") });`)
	rr = serveSite(s, "blog", "GET", "/app/api/deny")
	if rr.Code == 200 || !strings.Contains(rr.Body.String(), "不能访问库") {
		t.Fatalf("越权应当被拒：%d %q", rr.Code, rr.Body.String())
	}
}

// 别名的事务只管自己那个库：回滚了就不会留下数据，也不影响默认库。
func TestJSAppDBLinkTxIsolated(t *testing.T) {
	s, dir := siteServer(t)
	blogRoot := gojs.SiteRoot(dir, "blog")
	if err := config.SaveSiteDB(blogRoot, config.SiteDBCfg{
		AllowDBs:  []string{"blog", "godb"},
		DefaultDB: "blog",
		Links:     map[string]string{"old": "godb"},
	}); err != nil {
		t.Fatalf("写 db.js：%v", err)
	}
	writeScript(t, gojs.SiteRoot(dir, "default"), "api/mk.js",
		`db.exec("create table t2 (id int)"); Response.Ok(1);`)
	if rr := serveSite(s, "default", "GET", "/app/api/mk"); rr.Code != 200 {
		t.Fatalf("建表失败：%d %q", rr.Code, rr.Body.String())
	}

	// 手动事务在别名库上：插入后回滚，计数应回到 0。
	writeScript(t, blogRoot, "api/tx.js",
		`const t = db.old.begin();
		 db.old.insert("t2", { id: 1 });
		 t.rollback();
		 Response.Ok({ n: db.old.from("t2").count() });`)
	rr := serveSite(s, "blog", "GET", "/app/api/tx")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"n":0`) {
		t.Fatalf("别名事务回滚后不该有数据：%d %q", rr.Code, rr.Body.String())
	}

	// 忘了 commit 的写入必须被收尾逻辑回滚：下一个请求看不到它。
	writeScript(t, blogRoot, "api/leak.js",
		`db.old.begin(); db.old.insert("t2", { id: 2 }); Response.Ok(1);`)
	if rr := serveSite(s, "blog", "GET", "/app/api/leak"); rr.Code == 200 {
		t.Fatalf("没提交的事务应当让请求失败：%d %q", rr.Code, rr.Body.String())
	}
	writeScript(t, blogRoot, "api/count.js",
		`Response.Ok({ n: db.old.from("t2").count() });`)
	rr = serveSite(s, "blog", "GET", "/app/api/count")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"n":0`) {
		t.Fatalf("没收尾的事务泄漏了数据：%d %q", rr.Code, rr.Body.String())
	}
}

// 别名指向不允许的库：配置直接判坏（fail-closed），不能让脚本偷偷连上。
func TestJSAppDBLinkRejectsOutsideWhitelist(t *testing.T) {
	s, dir := siteServer(t)
	blogRoot := gojs.SiteRoot(dir, "blog")

	path := config.SiteDBFile
	src := "db1 = from(\"godb\");\nmodule.exports = { dbs: [\"blog\"], defaultDB: \"blog\" };\n"
	writeScript(t, blogRoot, path, src)
	rr := serveSite(s, "blog", "GET", "/app/api/who")
	if rr.Code == 200 {
		t.Fatalf("别名越界时不该放行：%d %q", rr.Code, rr.Body.String())
	}
}

// db.dbs：库名枚举。只列"能用且真实存在"的库，值就是库名字符串，可直接喂给 use。
func TestJSAppDBNameEnum(t *testing.T) {
	s, dir := siteServer(t)
	blogRoot := gojs.SiteRoot(dir, "blog")

	// blog 站点只允许 blog 库：枚举里就不该出现 godb。
	if err := config.SaveSiteDB(blogRoot, config.SiteDBCfg{AllowDBs: []string{"blog"}, DefaultDB: "blog"}); err != nil {
		t.Fatalf("写 db.js：%v", err)
	}
	writeScript(t, blogRoot, "api/enum.js",
		`const names = Object.keys(db.dbs);
		 Response.Ok({ names: names, blog: db.dbs.blog, godb: db.dbs.godb, used: db.use(db.dbs.blog).name });`)
	rr := serveSite(s, "blog", "GET", "/app/api/enum")
	if rr.Code != 200 {
		t.Fatalf("db.dbs 不可用：%d %q", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if !strings.Contains(body, `"names":["blog"]`) {
		t.Fatalf("枚举应当只含 blog：%q", body)
	}
	if !strings.Contains(body, `"blog":"blog"`) || !strings.Contains(body, `"godb":null`) {
		t.Fatalf("枚举的键值不对：%q", body)
	}
	if !strings.Contains(body, `"used":"blog"`) {
		t.Fatalf("db.use(db.dbs.blog) 没生效：%q", body)
	}
}

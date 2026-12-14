package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"godb/config"
	"godb/gojs"
)

// ---- 站点：路由隔离、静态隔离、库白名单、迁移 ----

// siteServer 造一个两站点的服务器：default(主) 与 blog。
func siteServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, mgr, dir := newDBServer(t)
	if _, err := mgr.Create("blog"); err != nil {
		t.Fatalf("建库 blog: %v", err)
	}
	for _, name := range []string{"default", "blog"} {
		root := gojs.SiteRoot(dir, name)
		if err := gojs.EnsureSiteWorkspace(root); err != nil {
			t.Fatalf("准备站点 %s: %v", name, err)
		}
		static := filepath.Join(root, "wwwroot")
		if err := os.MkdirAll(static, 0o755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(static, "who.txt"), []byte(name), 0o644)
		writeScript(t, root, "api/who.js", `Response.Ok({ site: "`+name+`" });`)
		// 库白名单现在声明在站点自己的 db.js 里，不再放 config.Site。
		dbcfg := config.SiteDBCfg{}
		if name == "blog" {
			dbcfg = config.SiteDBCfg{AllowDBs: []string{"blog"}, DefaultDB: "blog"}
		}
		if err := config.SaveSiteDB(root, dbcfg); err != nil {
			t.Fatalf("准备 %s 的 db.js: %v", name, err)
		}
	}

	seed := config.Default()
	seed.Sites = []config.Site{
		{Name: "default", Port: 8080},
		{Name: "blog", Port: 8081},
	}
	seed.MainSite = "default"
	store, err := config.Load(t.TempDir(), seed, nil)
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	s.WithConfig(store, nil)
	return s, dir
}

func serveSite(s *Server, site, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rr := httptest.NewRecorder()
	s.HandlerForSite(site).ServeHTTP(rr, req)
	return rr
}

// 每个站点只看到自己的脚本与静态。
func TestSiteIsolation(t *testing.T) {
	s, _ := siteServer(t)

	mainRR := serveSite(s, "default", "GET", "/app/api/who")
	blogRR := serveSite(s, "blog", "GET", "/app/api/who")
	if strings.TrimSpace(mainRR.Body.String()) != `{"site":"default"}` {
		t.Errorf("主站点脚本 = %q", mainRR.Body.String())
	}
	if strings.TrimSpace(blogRR.Body.String()) != `{"site":"blog"}` {
		t.Errorf("blog 站点脚本 = %q", blogRR.Body.String())
	}

	if got := serveSite(s, "default", "GET", "/wwwroot/who.txt").Body.String(); got != "default" {
		t.Errorf("主站点静态 = %q", got)
	}
	if got := serveSite(s, "blog", "GET", "/wwwroot/who.txt").Body.String(); got != "blog" {
		t.Errorf("blog 站点静态 = %q", got)
	}
}

// 控制台只在主站点：副站点的 /api/* 一律 404（不暴露"这里本来有控制台"）。
func TestSiteConsoleOnlyOnMain(t *testing.T) {
	s, _ := siteServer(t)

	if rr := serveSite(s, "default", "GET", "/api/config"); rr.Code != 200 {
		t.Errorf("主站点 /api/config = %d", rr.Code)
	}
	if rr := serveSite(s, "blog", "GET", "/api/config"); rr.Code != 404 {
		t.Errorf("副站点 /api/config 应当 404，实际 %d", rr.Code)
	}
	// 试运行接口更不能有：那等于让服务器执行任意脚本
	if rr := serveSite(s, "blog", "POST", "/api/jsapp/run"); rr.Code != 404 {
		t.Errorf("副站点 /api/jsapp/run 应当 404，实际 %d", rr.Code)
	}
}

// 库白名单：越权 403，且报错里写出允许哪些。
func TestSiteDBAllowList(t *testing.T) {
	s, _ := siteServer(t)

	if rr := serveSite(s, "blog", "GET", "/app/api/who?db=blog"); rr.Code != 200 {
		t.Errorf("允许的库应当能访问，实际 %d %q", rr.Code, rr.Body.String())
	}
	rr := serveSite(s, "blog", "GET", "/app/api/who?db=godb")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("越权访问应当 403，实际 %d %q", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "不能访问库") || !strings.Contains(rr.Body.String(), "blog") {
		t.Errorf("报错没说清楚允许哪些：%q", rr.Body.String())
	}
}

// 副站点首页：有 wwwroot/index.html 就发它，没有就 404。
func TestSiteHome(t *testing.T) {
	s, dir := siteServer(t)
	blogRoot := gojs.SiteRoot(dir, "blog")

	if rr := serveSite(s, "blog", "GET", "/"); rr.Code != 404 {
		t.Errorf("没有 index.html 时首页应当 404，实际 %d", rr.Code)
	}
	os.WriteFile(filepath.Join(blogRoot, "wwwroot", "index.html"), []byte("blog home"), 0o644)
	if rr := serveSite(s, "blog", "GET", "/"); rr.Code != 200 || rr.Body.String() != "blog home" {
		t.Errorf("站点首页 = %d %q", rr.Code, rr.Body.String())
	}
}

// 副站点静态挂在根上：/recursive.html → wwwroot/recursive.html，
// 老的 /wwwroot/* 仍兼容；主站点根仍是控制台，不受影响。
func TestSiteRootStatic(t *testing.T) {
	s, dir := siteServer(t)
	blogRoot := gojs.SiteRoot(dir, "blog")
	writeFile(t, filepath.Join(blogRoot, "wwwroot"), "recursive.html", "<h1>blog page</h1>")

	// 新地址：根路径直接当静态根
	if rr := serveSite(s, "blog", "GET", "/recursive.html"); rr.Code != 200 || rr.Body.String() != "<h1>blog page</h1>" {
		t.Errorf("副站点 /recursive.html = %d %q", rr.Code, rr.Body.String())
	}
	// 站点隔离：同名文件取 blog 自己那份（siteServer 给两个站点都写了 who.txt）
	if rr := serveSite(s, "blog", "GET", "/who.txt"); rr.Body.String() != "blog" {
		t.Errorf("副站点 /who.txt = %q，期望 blog", rr.Body.String())
	}
	// 老地址仍可用
	if rr := serveSite(s, "blog", "GET", "/wwwroot/recursive.html"); rr.Code != 200 || rr.Body.String() != "<h1>blog page</h1>" {
		t.Errorf("副站点 /wwwroot/recursive.html = %d %q", rr.Code, rr.Body.String())
	}
	// 主站点根是控制台，不能被副站点的静态文件顶掉
	if rr := serveSite(s, "default", "GET", "/recursive.html"); rr.Code == 200 && strings.Contains(rr.Body.String(), "blog page") {
		t.Errorf("主站点根不该发出副站点的静态文件")
	}
	// 根兜底不能给控制台接口开后门：/api/* 仍然 404（TestSiteConsoleOnlyOnMain 之外再确认一次）
	if rr := serveSite(s, "blog", "GET", "/api/config"); rr.Code != 404 {
		t.Errorf("副站点 /api/config 应当 404，实际 %d", rr.Code)
	}
	// 首页语义不变：没有 index.html 就 404，不列目录
	if rr := serveSite(s, "blog", "GET", "/"); rr.Code != 404 {
		t.Errorf("副站点 / 没有 index.html 应当 404，实际 %d", rr.Code)
	}
}

// 根静态的越界判断和 /wwwroot/* 走同一套，不能因为换了前缀就松。
func TestSiteRootStaticTraversal(t *testing.T) {
	s, _ := siteServer(t)
	for _, p := range []string{"/../config.json", "/..%2fconfig.json", "/a/../../config.json"} {
		req := httptest.NewRequest("GET", p, nil)
		rr := httptest.NewRecorder()
		s.serveStatic(rr, req, "")
		if rr.Code != http.StatusForbidden && rr.Code != http.StatusNotFound {
			t.Errorf("根静态 %s = %d，期望 403/404（不能读到目录外）", p, rr.Code)
		}
		if strings.Contains(rr.Body.String(), "passwordHash") {
			t.Errorf("根静态 %s 把配置文件泄出去了", p)
		}
	}
}

// 迁移：老布局（web/*.js + wwwroot/）搬进 web/default/，且第二次调用不再动。
func TestEnsureSiteLayout(t *testing.T) {
	dir := t.TempDir()
	webDir := filepath.Join(dir, "web")
	if err := os.MkdirAll(filepath.Join(webDir, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(webDir, "index.js"), []byte(`Response.Text("old");`), 0o644)
	os.WriteFile(filepath.Join(webDir, "api", "x.js"), []byte(`Response.Text("x");`), 0o644)
	os.MkdirAll(filepath.Join(dir, "wwwroot"), 0o755)
	os.WriteFile(filepath.Join(dir, "wwwroot", "a.txt"), []byte("static"), 0o644)

	moved, err := EnsureSiteLayout(dir, "default")
	if err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	if len(moved) == 0 {
		t.Fatal("应当报告搬了什么")
	}

	// 新位置都在，老位置清空
	def := filepath.Join(webDir, "default")
	if b, err := os.ReadFile(filepath.Join(def, "index.js")); err != nil || !strings.Contains(string(b), "old") {
		t.Errorf("index.js 没迁过去：%v", err)
	}
	if _, err := os.Stat(filepath.Join(def, "api", "x.js")); err != nil {
		t.Errorf("api/x.js 没迁过去：%v", err)
	}
	if b, err := os.ReadFile(filepath.Join(def, "wwwroot", "a.txt")); err != nil || string(b) != "static" {
		t.Errorf("静态没迁过去：%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "wwwroot")); !os.IsNotExist(err) {
		t.Errorf("老的 wwwroot 应当已经移走")
	}
	if _, err := os.Stat(filepath.Join(webDir, "index.js")); !os.IsNotExist(err) {
		t.Errorf("老的 index.js 应当已经移走")
	}

	// 幂等：第二次什么都不做
	moved2, err := EnsureSiteLayout(dir, "default")
	if err != nil || len(moved2) != 0 {
		t.Errorf("第二次迁移应当什么都不做：moved=%v err=%v", moved2, err)
	}
}

// 全新目录（什么都没有）不创建站点目录 —— 交给 EnsureSiteWorkspace。
func TestEnsureSiteLayoutFresh(t *testing.T) {
	dir := t.TempDir()
	moved, err := EnsureSiteLayout(dir, "default")
	if err != nil || len(moved) != 0 {
		t.Errorf("空目录不该迁移：moved=%v err=%v", moved, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "web")); !os.IsNotExist(err) {
		t.Errorf("不该凭空建 web/")
	}
}

// 设置页保存站点表：整份替换、目录顺手建好、主站点端口跟 network 走。
func TestConfigSaveSites(t *testing.T) {
	s, cfg, dataDir := newConfigServer(t)
	_, cur := do(t, s, http.MethodGet, "127.0.0.1:5000", "")
	cur["sites"] = []map[string]interface{}{
		{"name": "default", "port": 9099, "dbs": []string{"*"}},
		{"name": "shop", "port": 9098, "dbs": []string{"shop"}, "defaultDB": "shop"},
	}
	cur["mainSite"] = "default"
	body, err := json.Marshal(cur)
	if err != nil {
		t.Fatal(err)
	}
	rec, out := do(t, s, http.MethodPost, "127.0.0.1:5000", string(body))
	if rec.Code != 200 {
		t.Fatalf("保存站点 = %d %s", rec.Code, rec.Body.String())
	}

	got := cfg.Get()
	if len(got.Sites) != 2 {
		t.Fatalf("应当存下 2 个站点：%+v", got.Sites)
	}
	// 主站点的端口以 network 为真身 —— 传 9099 只当它是 network.httpPort 的镜像
	main, _ := got.SiteByName("default")
	wantPort := int(cur["network"].(map[string]interface{})["httpPort"].(float64))
	if main.Port != wantPort {
		t.Errorf("主站点端口应当跟 network 走，得到 %d", main.Port)
	}
	shop, ok := got.SiteByName("shop")
	if !ok || shop.Port != 9098 {
		t.Errorf("shop 站点不对：%+v", shop)
	}
	// dbs/defaultDB 不再写进 config.json，而是在站点的 db.js 里。
	shopDB, err := config.LoadSiteDB(gojs.SiteRoot(dataDir, "shop"))
	if err != nil {
		t.Fatalf("读 shop 的 db.js: %v", err)
	}
	if len(shopDB.AllowDBs) != 1 || shopDB.AllowDBs[0] != "shop" || shopDB.DefaultDB != "shop" {
		t.Errorf("shop 的 db.js 不对：%+v", shopDB)
	}

	// 新站点的目录要顺手建好：否则配了站点、访问 /app/* 一律 404
	if _, err := os.Stat(filepath.Join(gojs.SiteRoot(s.dataRoot(), "shop"), "index.js")); err != nil {
		t.Errorf("应当自动建好 shop 的脚本目录：%v", err)
	}
	if _, err := os.Stat(filepath.Join(gojs.SiteRoot(s.dataRoot(), "shop"), "wwwroot")); err != nil {
		t.Errorf("应当自动建好 shop 的静态目录：%v", err)
	}
	_ = dataDir

	// 端口重复：整次保存被拒（这是配置错误，不该部分成功）。
	// 不能拿主站点撞 —— 它的端口永远跟着 network.httpPort。
	cur["sites"] = []map[string]interface{}{
		{"name": "default", "port": 8080},
		{"name": "shop", "port": 9098},
		{"name": "blog", "port": 9098},
	}
	body, _ = json.Marshal(cur)
	rec, out = do(t, s, http.MethodPost, "127.0.0.1:5000", string(body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("端口重复应当 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	if msg, _ := out["error"].(string); !strings.Contains(msg, "同一个端口") {
		t.Errorf("报错没说清原因：%q", msg)
	}
	if len(cfg.Get().Sites) != 2 || cfg.Get().Sites[1].Port != 9098 {
		t.Error("被拒的保存不该改动已存盘的站点")
	}
}

// 老前端（不传 sites）保存其他设置时，站点表必须原样留着。
func TestConfigSaveKeepsSitesWhenOmitted(t *testing.T) {
	s, cfg, _ := newConfigServer(t)
	_, cur := do(t, s, http.MethodGet, "127.0.0.1:5000", "")
	cur["sites"] = []map[string]interface{}{
		{"name": "default", "port": 8080},
		{"name": "blog", "port": 8081, "dbs": []string{"*"}},
	}
	body, _ := json.Marshal(cur)
	if rec, _ := do(t, s, http.MethodPost, "127.0.0.1:5000", string(body)); rec.Code != 200 {
		t.Fatalf("第一次保存失败：%d %s", rec.Code, rec.Body.String())
	}
	if n := len(cfg.Get().Sites); n != 2 {
		t.Fatalf("应该有 2 个站点，得到 %d", n)
	}

	// 再存一次，这次不带 sites 字段
	body2 := `{"storage":{"checkpointCommits":5},"network":{"httpPort":8080},
		"auth":{"user":"godb"},"jsapp":{},"timeouts":{},"performance":{}}`
	rec, out := do(t, s, http.MethodPost, "127.0.0.1:5000", body2)
	if rec.Code != 200 {
		t.Fatalf("不带 sites 的保存 = %d %s", rec.Code, rec.Body.String())
	}
	_ = out
	if n := len(cfg.Get().Sites); n != 2 {
		t.Errorf("不带 sites 时应当保留原站点，得到 %d 个", n)
	}
}

// 会话 cookie 已移除：会话 id 走前端生成的 X-Godb-Session 头（见 session_api.go），
// 浏览器不会自动带上，脚本/第三方没法借浏览器身份触发跨请求事务。
// 这里验证脚本请求不再下发任何 godb_sid cookie。
//
// 选库 cookie（godb_db）仍按站点分名 —— 浏览器 cookie 不区分端口，两个站点
// 共用 godb_db 会串库；cookieName 的分名逻辑单独断言。
func TestSiteCookieNames(t *testing.T) {
	s, _ := siteServer(t)

	mainRR := serveSite(s, "default", "GET", "/app/api/who")
	blogRR := serveSite(s, "blog", "GET", "/app/api/who")

	hasCookie := func(rr *httptest.ResponseRecorder, name string) bool {
		for _, c := range rr.Header().Values("Set-Cookie") {
			if strings.HasPrefix(c, name+"=") {
				return true
			}
		}
		return false
	}
	if hasCookie(mainRR, "godb_sid") || hasCookie(blogRR, "godb_sid") ||
		hasCookie(blogRR, "godb_sid_blog") {
		t.Errorf("脚本请求不该再下发 godb_sid：main=%v blog=%v",
			mainRR.Header().Values("Set-Cookie"), blogRR.Header().Values("Set-Cookie"))
	}

	// godb_db（选库）仍按站点分名：用 withSite 给请求打标，再查 cookieName。
	cookieOf := func(siteName string) string {
		var got string
		withSite(siteName, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = s.cookieName(r, "godb_db")
		})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
		return got
	}
	if got := cookieOf("default"); got != "godb_db" {
		t.Errorf("主站点 godb_db 应保留原名，得到 %q", got)
	}
	if got := cookieOf("blog"); got != "godb_db_blog" {
		t.Errorf("blog 站点应为 godb_db_blog，得到 %q", got)
	}
}

// 副站点带上别的站点的「当前库」cookie（跨端口共享的），也要过白名单。
func TestSiteDBAllowListOnCookie(t *testing.T) {
	s, _ := siteServer(t)
	req := httptest.NewRequest("GET", "/app/api/who", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	req.AddCookie(&http.Cookie{Name: "godb_db_blog", Value: "godb"}) // blog 不允许 godb 库
	rr := httptest.NewRecorder()
	s.HandlerForSite("blog").ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("cookie 里指向不允许的库应当 403，实际 %d %q", rr.Code, rr.Body.String())
	}
}

// 编辑器的补全表必须按脚本实际运行的库给，不能用主库（s.DB）的表。
// 以前 blog 站点从主站打开文件时，补全会给 default 库的 articles/employees，
// 用户照着写上 `db.table.articles.count()`，运行时 blog 库没有这张表 → null。
func TestJSAppFileTablesFollowSiteDB(t *testing.T) {
	s, _ := siteServer(t)

	// 只在主库建表；blog 库保持空。
	sess := s.DB.Session("site-db-hint")
	if _, err := s.DB.Exec(sess, `create table main_only_hint (id serial primary key, name text)`); err != nil {
		t.Fatalf("建表: %v", err)
	}

	fileReq := func(site, path string) []string {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/jsapp/file?path="+url.QueryEscape(path)+"&site="+site, nil)
		req.RemoteAddr = "127.0.0.1:5000"
		rr := httptest.NewRecorder()
		s.Routes().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("%s 打开文件 %s: %d %q", site, path, rr.Code, rr.Body.String())
		}
		var v struct {
			Tables []string `json:"tables"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &v); err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		return v.Tables
	}

	mainTables := fileReq("default", "api/who.js")
	if !containsStr(mainTables, "main_only_hint") {
		t.Errorf("主站点应看到主库的表，实际 %v", mainTables)
	}
	blogTables := fileReq("blog", "api/who.js")
	if containsStr(blogTables, "main_only_hint") {
		t.Errorf("blog 站点不该看到主库的表（照着写会报 null），实际 %v", blogTables)
	}
}

func containsStr(list []string, want string) bool {
	for _, x := range list {
		if x == want {
			return true
		}
	}
	return false
}

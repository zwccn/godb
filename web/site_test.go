package web

import (
	"net/http"
	"net/http/httptest"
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
	}

	seed := config.Default()
	seed.Sites = []config.Site{
		{Name: "default", Port: 8080},
		{Name: "blog", Port: 8081, DBs: []string{"blog"}, DefaultDB: "blog"},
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

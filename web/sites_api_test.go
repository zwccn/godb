package web

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"godb/config"
	"godb/gojs"
	"godb/netsrv"
)

// 造一个带 Net 的站点服务器：端口用高位随机值，Apply 会真监听但不会冲突。
// 这样站点 API 的完整路径（含 Net.Apply）都能走到。
func siteAPIServer(t *testing.T) (*Server, string) {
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
		if err := config.SaveSiteDB(root, config.SiteDBCfg{}); err != nil {
			t.Fatalf("准备 %s 的 db.js: %v", name, err)
		}
	}
	seed := config.Default()
	seed.Network.PGEnabled = false // 测试不占 PG 端口
	seed.Sites = []config.Site{
		{Name: "default", Port: 28080},
		{Name: "blog", Port: 28081},
	}
	seed.MainSite = "default"
	store, err := config.Load(t.TempDir(), seed, nil)
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	s.WithConfig(store, nil)
	net := netsrv.New(store, nil, s.Handler(), nil, nil)
	s.Net = net
	t.Cleanup(net.Close)
	return s, dir
}

func siteAPICall(s *Server, method, path, body string) map[string]interface{} {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:5000"
	rr := httptest.NewRecorder()
	// 站点 API 只对主站开放：切换主站后用当前主站的 handler 才能访问。
	s.HandlerForSite(s.mainSiteName()).ServeHTTP(rr, req)
	var out map[string]interface{}
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return out
}

// 设为主站：mainSite 切换，network.httpPort 跟随目标站点端口，原主站降级。
func TestSiteChangeMain(t *testing.T) {
	s, dir := siteAPIServer(t)
	_ = dir
	out := siteAPICall(s, "POST", "/api/sites?action=changemain&name=blog", "")
	if out["ok"] != true {
		t.Fatalf("changemain 失败: %v", out)
	}
	conf := s.Config.Get()
	if !strings.EqualFold(conf.MainSite, "blog") {
		t.Errorf("主站没切成 blog: %s", conf.MainSite)
	}
	if conf.Network.HTTPPort != 28081 {
		t.Errorf("httpPort 没跟随新主站端口: %d", conf.Network.HTTPPort)
	}
	// 归一化后主站 port 必须等于 httpPort（否则被覆盖回旧值）
	st, _ := conf.SiteByName("blog")
	if st.Port != conf.Network.HTTPPort {
		t.Errorf("新主站 port=%d 与 httpPort=%d 不一致", st.Port, conf.Network.HTTPPort)
	}
	// 重复切换应被拒
	out2 := siteAPICall(s, "POST", "/api/sites?action=changemain&name=blog", "")
	if out2["error"] == nil {
		t.Errorf("对当前主站重复 changemain 应报错: %v", out2)
	}
}

// 克隆：配置新增一条，端口独立，目录内容复制过去。
func TestSiteClone(t *testing.T) {
	s, dir := siteAPIServer(t)
	// 给源站点放一个标记文件，验证目录复制
	src := gojs.SiteRoot(dir, "blog")
	if err := os.WriteFile(filepath.Join(src, "marker.txt"), []byte("clone-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := siteAPICall(s, "POST", "/api/sites?action=clone&name=blog&to=blog2&port=28082", "")
	if out["ok"] != true {
		t.Fatalf("clone 失败: %v", out)
	}
	conf := s.Config.Get()
	if _, ok := conf.SiteByName("blog2"); !ok {
		t.Fatal("clone 后配置里没有 blog2")
	}
	b, err := os.ReadFile(filepath.Join(gojs.SiteRoot(dir, "blog2"), "marker.txt"))
	if err != nil || string(b) != "clone-me" {
		t.Errorf("目录内容没复制过去: %q err=%v", b, err)
	}
	// 重名克隆应被拒
	out2 := siteAPICall(s, "POST", "/api/sites?action=clone&name=blog&to=blog2&port=28083", "")
	if out2["error"] == nil {
		t.Errorf("重名克隆应报错: %v", out2)
	}
}

// 导出：只含配置字段，不含私钥/脚本内容。
func TestSiteExport(t *testing.T) {
	s, _ := siteAPIServer(t)
	out := siteAPICall(s, "GET", "/api/sites?action=export", "")
	if out["version"] != float64(1) {
		t.Fatalf("导出版本号不对: %v", out["version"])
	}
	sites, ok := out["sites"].([]interface{})
	if !ok || len(sites) < 2 {
		t.Fatalf("导出的站点数不对: %v", out["sites"])
	}
	first := sites[0].(map[string]interface{})
	for _, k := range []string{"name", "port", "allowDbs"} {
		if _, ok := first[k]; !ok {
			t.Errorf("导出缺字段 %s: %v", k, first)
		}
	}
	for _, banned := range []string{"key", "private", "script"} {
		if _, ok := first[banned]; ok {
			t.Errorf("导出不该含 %s", banned)
		}
	}
}

// 导入：新增站点配置；重名/非法端口跳过并回报。
func TestSiteImport(t *testing.T) {
	s, _ := siteAPIServer(t)
	body := `{"sites":[
		{"name":"shop","port":28082,"remote":false,"enabled":true,"allowDbs":["*"]},
		{"name":"blog","port":28083,"remote":false,"enabled":true}
	]}`
	out := siteAPICall(s, "POST", "/api/sites?action=import", body)
	if out["ok"] != true {
		t.Fatalf("import 失败: %v", out)
	}
	results, _ := out["results"].([]interface{})
	if len(results) != 2 {
		t.Fatalf("导入结果数不对: %v", results)
	}
	conf := s.Config.Get()
	if _, ok := conf.SiteByName("shop"); !ok {
		t.Error("import 后没有 shop")
	}
	// blog 重名应跳过
	r1 := results[0].(map[string]interface{})
	r2 := results[1].(map[string]interface{})
	if r1["status"] != "added" || r2["status"] != "skipped" {
		t.Errorf("导入状态不对: %v %v", r1, r2)
	}
	// 导入站点的 db.js 应写在它自己的目录
	if _, err := os.Stat(config.SiteDBPath(gojs.SiteRoot(s.dataRoot(), "shop"))); err != nil {
		t.Errorf("导入站点的 db.js 没建好: %v", err)
	}
}

// 删除清理：cleanFiles=1 时站点目录进回收站；不带则保留。
func TestSiteDeleteCleanFiles(t *testing.T) {
	s, dir := siteAPIServer(t)
	root := gojs.SiteRoot(dir, "blog")
	if _, err := os.Stat(root); err != nil {
		t.Fatal(err)
	}
	out := siteAPICall(s, "POST", "/api/sites?action=delete&name=blog&cleanFiles=1", "")
	if out["ok"] != true {
		t.Fatalf("delete 失败: %v", out)
	}
	if out["trashed"] == "" || !strings.Contains(out["trashed"].(string), ".jsapp-trash") {
		t.Errorf("没返回回收站路径: %v", out)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Error("清理后原站点目录应不存在")
	}
	conf := s.Config.Get()
	if _, ok := conf.SiteByName("blog"); ok {
		t.Error("删除后配置里还有 blog")
	}
}

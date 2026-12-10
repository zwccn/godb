package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"godb/config"
)

// hostSiteServer 造一个带 Host 域名的两站点服务器：default(主, 控制台) 与 blog。
// blog 配了 hosts；default 配了它自己的域名。IP 直连与没匹配的域名都应落主站点。
func hostSiteServer(t *testing.T) *Server {
	t.Helper()
	s, _ := siteServer(t) // 已建好 default/blog 两套脚本与静态
	conf := s.Config.Get()
	for i := range conf.Sites {
		switch conf.Sites[i].Name {
		case "default":
			conf.Sites[i].Hosts = []string{"localhost", "godb.example.com"}
		case "blog":
			conf.Sites[i].Hosts = []string{"blog.example.com"}
		}
	}
	// 通过 Save 走一遍 normalize + validate（hosts 冲突会在这里被拦）。
	if _, err := s.Config.Save(conf); err != nil {
		t.Fatalf("保存带 hosts 的配置: %v", err)
	}
	return s
}

// hostReq 从主站点端口发起一个带 Host 头的请求。
func hostReq(s *Server, host, path string) string {
	req := httptest.NewRequest("GET", path, nil)
	req.Host = host
	req.RemoteAddr = "127.0.0.1:5000"
	rr := httptest.NewRecorder()
	s.HandlerForSite("default").ServeHTTP(rr, req) // 主站点端口入口
	return strings.TrimSpace(rr.Body.String())
}

func TestHostRouteDispatch(t *testing.T) {
	s := hostSiteServer(t)

	// Host 命中 blog：脚本、静态都走 blog。
	if got := hostReq(s, "blog.example.com", "/app/api/who"); got != `{"site":"blog"}` {
		t.Errorf("Host=blog → 脚本 = %q，应为 blog", got)
	}
	if got := hostReq(s, "blog.example.com", "/wwwroot/who.txt"); got != "blog" {
		t.Errorf("Host=blog → 静态 = %q，应为 blog", got)
	}

	// Host 命中主站点自己的域名 → 控制台/主站点脚本。
	if got := hostReq(s, "godb.example.com", "/app/api/who"); got != `{"site":"default"}` {
		t.Errorf("Host=godb → 脚本 = %q，应为 default", got)
	}

	// 没匹配 / IP 直连 / 带端口 → 回落主站点。
	for _, host := range []string{"unknown.example.com", "127.0.0.1:8080", "localhost:8080", ""} {
		if got := hostReq(s, host, "/app/api/who"); got != `{"site":"default"}` {
			t.Errorf("Host=%q 应回落主站点，得到 %q", host, got)
		}
	}

	// 大小写、带端口都要能命中。
	if got := hostReq(s, "BLOG.EXAMPLE.COM:8080", "/app/api/who"); got != `{"site":"blog"}` {
		t.Errorf("Host=大写带端口 → %q，应为 blog", got)
	}
}

// 副站点端口不做分发：即使 Host 写成主站点的域名，也仍是副站点（一端口一站点）。
func TestHostRouteOnlyOnMainPort(t *testing.T) {
	s := hostSiteServer(t)
	req := httptest.NewRequest("GET", "/app/api/who", nil)
	req.Host = "godb.example.com" // 主站点的域名
	req.RemoteAddr = "127.0.0.1:5000"
	rr := httptest.NewRecorder()
	s.HandlerForSite("blog").ServeHTTP(rr, req) // blog 端口入口
	want := `{"site":"blog"}`
	if strings.TrimSpace(rr.Body.String()) != want {
		t.Errorf("副站点端口不应按 Host 分流：%q，应为 %q", rr.Body.String(), want)
	}
}

func TestSplitHost(t *testing.T) {
	cases := map[string]string{
		"blog.example.com":    "blog.example.com",
		"Blog.Example.COM":    "blog.example.com",
		"blog.example.com:80": "blog.example.com",
		"127.0.0.1:8080":      "127.0.0.1",
		"[::1]:8080":          "::1",
		"[::1]":               "::1",
		"":                    "",
	}
	for in, want := range cases {
		if got := splitHost(in); got != want {
			t.Errorf("splitHost(%q) = %q，期望 %q", in, got, want)
		}
	}
}

// 同一 Host 配到两个站点要在保存时被拦住。
func TestHostConflictRejected(t *testing.T) {
	seed := config.Default()
	seed.Sites = []config.Site{
		{Name: "default", Port: 8080, Hosts: []string{"same.example.com"}},
		{Name: "blog", Port: 8081, Hosts: []string{"same.example.com"}},
	}
	seed.MainSite = "default"
	if _, err := config.Load(t.TempDir(), seed, nil); err == nil {
		t.Fatal("同一 Host 配到两个站点应当报错")
	}
}

// 关掉 HTTPS 不应清掉 hosts（分流要用），且证书来源等纯 HTTPS 字段要清。
func TestHostsKeptWhenHTTPSOff(t *testing.T) {
	seed := config.Default()
	seed.Sites = []config.Site{{
		Name: "blog", Port: 8081,
		HTTPSPort: 8443, CertSource: "ca", Hosts: []string{"blog.example.com"},
	}}
	seed.MainSite = "blog"
	store, err := config.Load(t.TempDir(), seed, nil)
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	conf := store.Get()
	conf.Sites[0].HTTPSPort = 0 // 关 HTTPS
	if _, err := store.Save(conf); err != nil {
		t.Fatalf("保存: %v", err)
	}
	got := store.Get().Sites[0]
	if got.OnHTTPS() {
		t.Errorf("HTTPS 应已关闭")
	}
	if len(got.Hosts) != 1 || got.Hosts[0] != "blog.example.com" {
		t.Errorf("关 HTTPS 后 hosts 应保留，得到 %v", got.Hosts)
	}
	if got.CertSource != "" {
		t.Errorf("关 HTTPS 后 certSource 应清空，得到 %q", got.CertSource)
	}
}

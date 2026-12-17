package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"godb/config"
)

// Server 响应头：出厂预填 SmartDev，一次配置全站生效，清空则不写。
// 这里走 HandlerForSite（和 netsrv 给 HTTP/HTTPS listener 的入口一致），
// 所以主站、副站、Host 分发都覆盖得到。

func TestServerHeaderDefaultAllSites(t *testing.T) {
	s, _ := siteServer(t) // default(主) + blog，config 来自 config.Default()
	for _, site := range []string{"default", "blog"} {
		rr := serveSite(s, site, http.MethodGet, "/app/api/who")
		if got := rr.Header().Get("Server"); got != "SmartDev" {
			t.Errorf("站点 %s 的 Server = %q，期望 SmartDev", site, got)
		}
	}
}

func TestServerHeaderCustomAndEmpty(t *testing.T) {
	s, _ := siteServer(t)
	c := s.Config.Get()
	c.Network.ServerName = config.Str("MyServer/1.0")
	if _, err := s.Config.Save(c); err != nil {
		t.Fatalf("应用自定义 ServerName: %v", err)
	}
	if got := serveSite(s, "default", http.MethodGet, "/app/api/who").Header().Get("Server"); got != "MyServer/1.0" {
		t.Errorf("自定义 Server = %q，期望 MyServer/1.0", got)
	}

	// 显式清空（指向空串）表示不写这个头；Normalize 不应该把它填回 SmartDev。
	c = s.Config.Get()
	c.Network.ServerName = config.Str("")
	if _, err := s.Config.Save(c); err != nil { // Save 内部会 Normalize，不能把显式清空填回去
		t.Fatalf("应用清空 ServerName: %v", err)
	}
	rr := httptest.NewRecorder()
	s.HandlerForSite("default").ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/app/api/who", nil))
	if got := rr.Header().Get("Server"); got != "" {
		t.Errorf("清空后 Server = %q，期望空（不写头）", got)
	}
}

func TestServerHeaderFromOldConfigWithoutField(t *testing.T) {
	// 老配置文件里没有 serverName（nil）：Normalize 补 SmartDev。
	c := config.Config{Version: config.Version}
	c.Normalize()
	if got := c.Network.ServerHeader(); got != "SmartDev" {
		t.Errorf("老配置 ServerHeader = %q，期望 SmartDev", got)
	}
}

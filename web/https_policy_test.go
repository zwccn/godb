package web

// HTTPS 策略：HSTS 头 + 可选的 HTTP → HTTPS 301。
//
// 几条容易写错的地方，这里逐个钉住：
//   - 判断"是不是 HTTPS"只看 r.TLS（同一 http.Server 同时 Serve 明文与 TLS listener）；
//   - 301 默认关，只有站点显式 ForceHTTPS 且真开了 HTTPS 端口才跳；
//   - POST/PUT 不跳（301 会把方法和 body 吃掉，写操作悄悄变读操作）；
//   - 跳转保留路径与查询串，换端口时把端口带上（默认 443 不写）。

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

// httpsPolicyServer 造一个两站点服务器，并按需给 default 打开 HTTPS/强制跳转。
func httpsPolicyServer(t *testing.T, httpsPort int, force bool) *Server {
	t.Helper()
	s, _ := siteServer(t)
	conf := s.Config.Get()
	for i := range conf.Sites {
		if conf.Sites[i].Name == "default" {
			conf.Sites[i].HTTPSPort = httpsPort
			conf.Sites[i].ForceHTTPS = force
		}
	}
	if _, err := s.Config.Save(conf); err != nil {
		t.Fatalf("保存配置: %v", err)
	}
	return s
}

func httpsPolicyReq(s *Server, method, target string, onTLS bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = "127.0.0.1:5000"
	if onTLS {
		// 非 nil 的 ConnectionState 就是标准库对"这条连接走了 TLS"的表达方式。
		req.TLS = &tls.ConnectionState{}
	}
	rr := httptest.NewRecorder()
	s.HandlerForSite("default").ServeHTTP(rr, req)
	return rr
}

// TLS 响应必须带 HSTS：浏览器记住之后就不再多走一次明文。
func TestHTTPSPolicyHSTS(t *testing.T) {
	s := httpsPolicyServer(t, 8443, false)

	rr := httpsPolicyReq(s, "GET", "/login", true)
	if rr.Code != http.StatusOK {
		t.Fatalf("TLS 请求 /login = %d，应为 200（body=%q）", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Strict-Transport-Security"); got != "max-age=86400" {
		t.Errorf("TLS 响应缺 HSTS 或值不对：%q", got)
	}

	// 明文响应不加：规范要求浏览器忽略 http 上的 HSTS，加了只会误导人。
	plain := httpsPolicyReq(s, "GET", "/login", false)
	if got := plain.Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("明文响应不该带 HSTS，实际 %q", got)
	}
}

// 开关打开 + HTTPS 端口在 → GET 301，路径与查询串原样带过去。
func TestHTTPSPolicyRedirect(t *testing.T) {
	s := httpsPolicyServer(t, 8443, true)

	rr := httpsPolicyReq(s, "GET", "/login?next=%2Fapp", false)
	if rr.Code != http.StatusMovedPermanently {
		t.Fatalf("强制 HTTPS 时 GET = %d，应为 301", rr.Code)
	}
	if got, want := rr.Header().Get("Location"), "https://example.com:8443/login?next=%2Fapp"; got != want {
		t.Errorf("Location = %q，应为 %q", got, want)
	}

	// HEAD 与 GET 同样处理（预检、书签检查都用它）
	if rr := httpsPolicyReq(s, "HEAD", "/", false); rr.Code != http.StatusMovedPermanently {
		t.Errorf("HEAD = %d，应为 301", rr.Code)
	}
}

// 带 body 的方法不跳：301 会把它改成 GET、丢掉 body。
func TestHTTPSPolicyKeepsWrites(t *testing.T) {
	s := httpsPolicyServer(t, 8443, true)
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		rr := httpsPolicyReq(s, m, "/api/query", false)
		if rr.Code == http.StatusMovedPermanently {
			t.Errorf("%s 被 301 了（方法和 body 会丢），应该原样交给 handler", m)
		}
	}
}

// 三种"不该跳"的情况：开关关、没开 HTTPS 端口、已经走 TLS。
func TestHTTPSPolicyNoRedirect(t *testing.T) {
	cases := []struct {
		name      string
		httpsPort int
		force     bool
		onTLS     bool
	}{
		{"开关关", 8443, false, false},
		{"没开 HTTPS 端口", 0, true, false},
		{"已经是 TLS", 8443, true, true},
	}
	for _, c := range cases {
		s := httpsPolicyServer(t, c.httpsPort, c.force)
		rr := httpsPolicyReq(s, "GET", "/login", c.onTLS)
		if rr.Code == http.StatusMovedPermanently {
			t.Errorf("%s：不该跳转，实际 301 → %s", c.name, rr.Header().Get("Location"))
		}
	}
}

// 端口拼装：默认 443 不写端口，IPv6 加方括号。
func TestJoinHostPort(t *testing.T) {
	cases := map[string]struct {
		host string
		port int
		want string
	}{
		"普通域名":   {"blog.example.com", 8443, "blog.example.com:8443"},
		"默认端口":   {"blog.example.com", 443, "blog.example.com"},
		"IPv4":   {"127.0.0.1", 8443, "127.0.0.1:8443"},
		"IPv6":   {"::1", 8443, "[::1]:8443"},
		"IPv6默认": {"::1", 443, "[::1]"},
	}
	for name, c := range cases {
		if got := joinHostPort(c.host, c.port); got != c.want {
			t.Errorf("%s：joinHostPort(%q,%d) = %q，应为 %q", name, c.host, c.port, got, c.want)
		}
	}
}

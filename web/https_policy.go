package web

import (
	"net"
	"net/http"
	"strconv"
	"strings"

	"godb/config"
)

// HTTPS 强化：HSTS 头 + 可选的 HTTP → HTTPS 301。
//
// 为什么分两半、默认一半关着：
//   - HSTS 只加在**已经走 TLS** 的响应上，代价为零，也不会影响还在用 HTTP 的人。
//   - 301 默认关（config.Site.ForceHTTPS = false）。本地开发常直接用
//     127.0.0.1:8080，自动跳转会变成自签证书的警告页，反而挡路；HSTS 还会被
//     浏览器记住，误开后要手工清。这种"替用户做决定"的事必须显式打开。
//
// 只在站点自己的端口上生效：主站点端口可能做 Host 分发（web/hostroute.go），
// 分发是在 withHostDispatch 里完成的，本层的站点名取自请求上下文，也就是
// **分发之后**的目标站点 —— 所以 blog.example.com 打到 8080 时，用的是 blog
// 站点自己的 httpsPort，不会跳到主站点的端口。

// hstsMaxAge 是 HSTS 有效期，取 24 小时。
//
// 不用一年：这是内网/教学库，用户可能今天开 HTTPS、明天关掉，一年起步等于
// 把人锁死（浏览器之后连"忽略警告继续"都不给）。24 小时覆盖一个工作日，
// 改回来之后一天内自然失效。
const hstsMaxAge = 86400

// defaultTLSPorts 是 https 的默认端口：跳到这些端口时不写端口号。
var defaultTLSPorts = map[int]bool{443: true}

// siteOfRequest 取当前请求的站点名（withSite 打的标记），拿不到就回落到主站点。
func (s *Server) siteOfRequest(r *http.Request) (config.Site, bool) {
	name := s.currentSite(r)
	if s.Config == nil {
		return config.Site{}, false
	}
	conf := s.Config.Get()
	if name == "" {
		return conf.Main(), true
	}
	return conf.SiteByName(name)
}

// withHTTPSPolicy 给某个站点的**纯 handler** 外面套一层 HTTPS 策略。
//
//   - HTTPS 请求：补 Strict-Transport-Security，然后原样往下走。
//   - 明文请求 + 站点开了 ForceHTTPS + GET/HEAD：301 到 https://<host>:<httpsPort><path>。
//   - 其它情况：什么都不做。
//
// 明文请求带 body（POST/PUT/PATCH）**不跳**：301 会把方法改成 GET、把 body 丢掉，
// 让一次写操作悄悄变成读操作，比不跳更危险。真要强制，浏览器第一次进来是页面加载
// 的 GET，那时候已经跳过去了。
func (s *Server) withHTTPSPolicy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			// 只在 TLS 响应上加 HSTS：明文响应带这个头会被浏览器忽略（规范要求），
			// 但更重要的是别在 http 上假装自己"已经安全了"。
			h := w.Header()
			if h.Get("Strict-Transport-Security") == "" {
				h.Set("Strict-Transport-Security", "max-age="+strconv.Itoa(hstsMaxAge))
			}
			next.ServeHTTP(w, r)
			return
		}

		site, ok := s.siteOfRequest(r)
		if !ok || !site.ForceHTTPSOn() {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}

		// 只换 scheme + 端口，路径与查询串原样带过去（保留用户点开的那个页面）。
		host := splitHost(r.Host)
		if host == "" {
			next.ServeHTTP(w, r)
			return
		}
		target := "https://" + joinHostPort(host, site.HTTPSPort) + r.URL.RequestURI()
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	})
}

// joinHostPort 拼「主机名:端口」，默认端口和非默认端口分开处理；IPv6 加方括号。
func joinHostPort(host string, port int) string {
	if defaultTLSPorts[port] {
		if strings.Contains(host, ":") {
			return "[" + host + "]"
		}
		return host
	}
	if strings.Contains(host, ":") {
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	return host + ":" + strconv.Itoa(port)
}

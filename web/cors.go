package web

import (
	"net/http"
	"strconv"
	"strings"
)

// CORS：让别的源（另一个端口、另一个域名）的页面能调这些接口。
//
// 为什么默认关：开了之后，任何网站都能用访客的浏览器打你的接口。本机开发时这
// 不算事，但同一个二进制也可能被放到公网上 —— 和 fetch 出网一样，往外开口子
// 必须是显式决定，不能是"忘了关"。
//
// 覆盖两类请求：接口 /app/* 和静态文件 /wwwroot/*（字体跨域必须带 CORS 头，
// 否则 @font-face 会被浏览器拦掉，而且报错信息很不直观）。

// corsPolicy 是一次请求要用的 CORS 规则。
type corsPolicy struct {
	// allowAll 表示"任意来源"。凭据模式下不能回 `*`，改为回显请求里的 Origin。
	allowAll    bool
	origins     map[string]bool // 全部小写
	credentials bool
	maxAge      int
}

// corsPolicyFrom 把配置翻译成规则；没开返回 nil。
func (s *Server) corsPolicyFrom() *corsPolicy {
	if s.Config == nil {
		return nil
	}
	c := s.Config.Get().JS.CORS
	if !c.EnabledOn() {
		return nil
	}
	p := &corsPolicy{
		allowAll:    len(c.Origins) == 0,
		origins:     map[string]bool{},
		credentials: c.Credentials,
		maxAge:      c.MaxAge(),
	}
	for _, o := range c.Origins {
		o = strings.ToLower(strings.TrimSpace(o))
		if o != "" {
			p.origins[o] = true
		}
	}
	return p
}

// apply 按规则给响应加头；如果这是一次预检并且已经答完，返回 true，调用方直接返回。
//
// 预检必须由宿主答：浏览器发 OPTIONS 时根本没打算执行业务逻辑，跑一遍脚本既浪费
// 又可能因为脚本不认 OPTIONS 而回 405，导致真正的请求永远发不出去。
func (s *Server) applyCORS(w http.ResponseWriter, r *http.Request) bool {
	return s.applyCORSWith(s.corsPolicyFrom(), w, r)
}

// applyCORSWith 用指定规则处理一次请求（全局配置和脚本里的 @cors 声明都走这里）。
func (s *Server) applyCORSWith(p *corsPolicy, w http.ResponseWriter, r *http.Request) bool {
	if p == nil {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		// 同源请求、curl、服务端调用：不需要任何 CORS 头
		return false
	}

	allow := ""
	switch {
	case p.allowAll && !p.credentials:
		allow = "*"
	case p.allowAll:
		// 带凭据时规范禁止回 `*`，只能回显（等价于"任意来源 + 凭据"，风险最高的一档，
		// 设置页对它有明确提示）
		allow = origin
	case p.origins[strings.ToLower(origin)]:
		allow = origin
	}
	if allow == "" {
		// 不在白名单：什么都不加，浏览器自己会拦。不回 403 是有意的 ——
		// 让请求照常走完（同源调用、curl 调试都不受影响），拦不拦是浏览器的判断。
		return false
	}

	h := w.Header()
	h.Set("Access-Control-Allow-Origin", allow)
	// 同一个 URL 对不同 Origin 返回不同的头，缓存必须按 Origin 分开
	h.Add("Vary", "Origin")
	if p.credentials {
		h.Set("Access-Control-Allow-Credentials", "true")
	}

	// 预检：把浏览器问的那几项如实答回去
	if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		reqHeaders := r.Header.Get("Access-Control-Request-Headers")
		if reqHeaders == "" {
			reqHeaders = "Content-Type, Authorization"
		}
		h.Set("Access-Control-Allow-Headers", reqHeaders)
		if p.maxAge > 0 {
			h.Set("Access-Control-Max-Age", strconv.Itoa(p.maxAge))
		}
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	return false
}

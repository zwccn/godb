package web

import (
	"net/http"
	"strings"

	"godb/site"
)

// Host 头分流（多站点共用一个端口）。
//
// 背景：默认每个站点一个端口。前面挂了 nginx 时，其实只想对外开一个端口、
// 按域名把请求转给不同站点 —— 让 nginx 按 server_name 分发也行，但那样每加
// 一个站点都得改 nginx 配置。这里让主站点端口自己按 Host 头分流：
//
//	Host: blog.example.com   → blog 站点
//	Host: shop.example.com   → shop 站点
//	其它 / IP 直连 / 没匹配   → 主站点（控制台）
//
// 规则（和 config.Site.Hosts 一一对应，见 §「复用 hosts 字段」的决策）：
//   - 只在**主站点端口**上生效；副站点端口保持"每端口一站点"的老行为。
//   - 匹配用站点的 hosts 字段（它同时是 HTTPS 证书 SAN，一个字段两用）。
//     Host 头去掉可选端口、转小写；精确匹配一个站点名即可。
//   - 命中副站点后，把站点标记改写成目标站点，再走那个站点的 handler；
//     命中主站点或没匹配到，就走主站点 handler（控制台，行为不变）。
//   - 端口、路径、查询串都不参与分流 —— 只看 Host。

// splitHost 从 Host 头里取纯主机名：去端口、去首尾空白、转小写。
// 支持 IPv6 的 [::1]:8080；没有端口时整串当主机名。
func splitHost(raw string) string {
	h := strings.TrimSpace(raw)
	if h == "" {
		return ""
	}
	// Host 头带端口：IPv6 用 [..]:port，IPv4/域名用 name:port。
	if strings.HasPrefix(h, "[") {
		// IPv6：有 ] 就取括号内；[::1] 无端口、[::1]:8080 带端口都覆盖。
		if j := strings.Index(h, "]"); j > 0 {
			h = h[1:j]
		}
	} else if i := strings.LastIndex(h, ":"); i > 0 && !strings.Contains(h[:i], "]") {
		h = h[:i] // blog.example.com:8080 → blog.example.com（单个冒号=端口）
	}
	return strings.ToLower(strings.TrimSpace(h))
}

// hostRouteTable 是「主机名 → 站点名」的只读映射，按当前配置每次请求现算。
//
// 为什么不缓存：站点数量是个位数，遍历成本可忽略；而配置能在设置页改 hosts，
// 缓存就要处理失效 —— 宁可每次读 s.Config.Get()（它本身是一把读锁）换正确性。
// 只有启用中的站点参与分流，停掉的站点不接管请求。
func (s *Server) hostRouteTable() map[string]string {
	table := map[string]string{}
	if s.Config == nil {
		return table
	}
	conf := s.Config.Get() // EnabledSites 是指针方法，先落到变量上
	for _, st := range conf.EnabledSites() {
		for _, h := range st.Hosts {
			key := splitHost(h)
			if key != "" {
				table[key] = st.Name
			}
		}
	}
	return table
}

// withHostDispatch 给**主站点**的 handler 套一层 Host 分发。
//
// next 是主站点原本的 handler（含 withSite(main) 标记）。命中别的站点时，
// 用目标站点的 handler 处理，并在它的外层重新打站点标记（内层 withSite 会
// 再打一次同名标记，无冲突）；没命中就原样交给 next。
//
// 传 siteHandler 是为了拿目标站点的**纯** handler —— 它必须是未经分发的，
// 否则 Host=blog 打到 blog 站点的 handler 又会触发一次分发而递归。
func (s *Server) withHostDispatch(next http.Handler, siteHandler func(string) http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := splitHost(r.Host)
		if host != "" {
			if target, ok := s.hostRouteTable()[host]; ok && !strings.EqualFold(target, s.mainSiteName()) {
				// 命中另一个站点：打上目标站点标记后交给它的纯 handler。
				siteHandler(target).ServeHTTP(w, r.WithContext(
					site.NewContext(r.Context(), target)))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

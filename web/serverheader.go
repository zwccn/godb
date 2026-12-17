package web

import (
	"net/http"

	"godb/config"
)

// withServerHeader 给所有 HTTP 站点的响应统一写 Server 头。
//
// 挂点：包在 siteHandlerFor 的最外层 —— 主站点（Handler → HandlerForSite →
// siteHandlerFor）、副站点、Host 分发命中的目标站点、HTTPS 301 跳转都经过它，
// 所以「一次配置，全站生效」在这里成立。
//
// 取值每次请求读一遍 Config（和 hostRouteTable 同款取舍：站点/配置都是个位数，
// 一把读锁换「设置页改完立刻生效」值得）。Config 为 nil 的单元测试实例退回
// 出厂默认，保证单测直接 Handler() 也能看到 SmartDev。
//
// 显式清空（ServerHeader() 返回空串）就不写这个头 —— Go 的 net/http 默认不发
// Server，清空即回到「不暴露」状态。
func (s *Server) withServerHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := config.Default().Network.ServerHeader()
		if s.Config != nil {
			name = s.Config.Get().Network.ServerHeader()
		}
		if name != "" {
			w.Header().Set("Server", name)
		}
		next.ServeHTTP(w, r)
	})
}

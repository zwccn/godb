package web

import (
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	"godb/config"
	"godb/db"
	"godb/site"
)

// ---- 站点（见 docs/godb 多站点设计.md）----
//
// 站点只有 HTTP 概念：一个站点 = 一个端口 + 一套脚本（<data>/web/<名>/）+
// 一套静态（站点根下的 wwwroot/）+ 一组能访问的库。
//
// "当前是哪个站点"由监听器在分发时塞进请求上下文（withSite）；没有标记的请求
// （单站点部署、单元测试直接调 Routes()）一律按主站点处理 —— 这样老代码和
// 老测试不用改。

// withSite 给请求打上站点标记（实现在 site 包，netsrv 也要用）。
func withSite(name string, next http.Handler) http.Handler { return site.With(name, next) }

func siteFrom(r *http.Request) string { return site.Of(r) }

// mainSiteName 返回主站点名（控制台所在的那个）。
func (s *Server) mainSiteName() string {
	if s.Config != nil {
		if m := s.Config.Get().MainSite; m != "" {
			return m
		}
	}
	return "default"
}

// currentSite 是请求所属站点；没有标记就算主站点。
func (s *Server) currentSite(r *http.Request) string {
	if name := siteFrom(r); name != "" {
		return name
	}
	return s.mainSiteName()
}

// siteRootOf 按站点名取根目录（测试和运维脚本也用得上）。
func (s *Server) siteRootOf(site string) string {
	dr := s.dataRoot()
	if dr == "" {
		return ""
	}
	// 自定义目录（站点配置里的 dir）优先；没配就用 web/<name>。
	// 配置还没加载时（测试里手搓的 Server）退回默认布局。
	if s.Config != nil {
		cfg := s.Config.Get() // SiteByName 是指针方法，得先落到变量上
		if st, ok := cfg.SiteByName(site); ok {
			return st.Root(dr)
		}
	}
	return config.SiteRoot(dr, site)
}

// SiteStaticDir 返回某个站点的静态目录（`<站点根>/wwwroot`）。
func (s *Server) SiteStaticDir(site string) string {
	root := s.siteRootOf(site)
	if root == "" {
		return ""
	}
	return filepath.Join(root, "wwwroot")
}

// siteRoot 是站点根目录（脚本、jsconfig、d.ts 都在这下面）。
//
// ?site=<名> 允许控制台按站点名读写脚本：副站点没有自己的控制台（8081 的 /
// 只回一句站点名），想编辑它的脚本就只能由主站点的控制台代劳。只认主站点上
// 的请求 —— 控制台本来也只在主站点，副站点即使被直接访问也拿不到这个口子。
func (s *Server) siteRoot(r *http.Request) string {
	return s.siteRootOf(s.siteNameFor(r))
}

// siteNameFor 是「这个请求最终算哪个站点」的唯一答案。
//
// 除 siteRoot 之外还要用它：删除时回收站要落到 <站点> 目录下，如果那里只认
// currentSite（不看 ?site=），从 blog 删掉的文件会进 default 的回收站 ——
// 恢复时在 blog 里找不到，还以为删丢了。
func (s *Server) siteNameFor(r *http.Request) string {
	name := s.currentSite(r)
	if q := strings.TrimSpace(r.URL.Query().Get("site")); q != "" &&
		strings.EqualFold(name, s.mainSiteName()) && s.knownSite(q) {
		name = q
	}
	return name
}

// knownSite 判断这个站点名在配置里存在（同时也是路径穿越的第一道闸：
// 站点名由 siteNameRe 约束，只会是小写字母/数字/下划线）。
func (s *Server) knownSite(name string) bool {
	if s.Config == nil {
		return false
	}
	// SiteByName 是指针方法：先落到变量上再调（Get 返回的是值，直接调用不可寻址）
	conf := s.Config.Get()
	_, ok := conf.SiteByName(name)
	return ok
}

// siteStaticRoot 是站点的静态目录：<站点根>/wwwroot。
func (s *Server) siteStaticRoot(r *http.Request) string { return s.SiteStaticDir(s.currentSite(r)) }

// loadSiteDBCfg 是当前站点库配置的唯一入口：读站点目录下的 db.js。
//
// db.js 写错时返回 bad=true，调用方必须按"不允许任何库"处理 —— 配置坏了却
// 放行全部库，等于白名单被悄悄拆掉，比明确拒绝危险得多。错误写日志，
// 用户从 siteDBList 的报错提示里能看到文件名。
func (s *Server) loadSiteDBCfg(r *http.Request) (dbc config.SiteDBCfg, bad bool) {
	dbc, err := config.LoadSiteDB(s.siteRoot(r))
	if err != nil {
		log.Printf("[site] %s 的 db.js 无效：%v", s.siteNameFor(r), err)
		return config.SiteDBCfg{AllowDBs: []string{"<db.js 配置错误>"}}, true
	}
	return dbc, false
}

// siteConfig 返回当前站点的配置；没有配置存储时返回 false（单站点/测试）。
func (s *Server) siteConfig(r *http.Request) (config SiteConfig, ok bool) {
	if s.Config == nil {
		return SiteConfig{}, false
	}
	c := s.Config.Get()
	site, found := c.SiteByName(s.currentSite(r))
	if !found {
		return SiteConfig{}, false
	}
	dbc, bad := s.loadSiteDBCfg(r)
	if bad {
		return SiteConfig{}, false
	}
	return SiteConfig{Name: site.Name, DefaultDB: dbc.DefaultDB, AllowDBs: dbc.AllowDBs, Allows: dbc.Allows}, true
}

// siteDBChoices 返回"这个站点能用、而且真实存在的库名"，给脚本里的 db.dbs 用。
//
// 只列真实存在的：枚举的意义是"照着写不会错"，把已删除的库列进来就又变成陷阱。
// 顺序固定（默认库在前，其余按名字），补全列表才不会每次刷新都跳。
func (s *Server) siteDBChoices(r *http.Request) []string {
	dbc, bad := s.loadSiteDBCfg(r)
	if bad {
		return nil
	}
	if s.DBs == nil {
		if s.DB != nil {
			return []string{s.DB.Name}
		}
		return nil
	}
	out := make([]string, 0, 4)
	for _, n := range s.DBs.Names() {
		if dbc.Allows(n) {
			out = append(out, n)
		}
	}
	return out
}

// siteDefaultDB 返回站点 db.js 里的默认库（空表示用全局默认库）。
func (s *Server) siteDefaultDB(r *http.Request) string {
	dbc, bad := s.loadSiteDBCfg(r)
	if bad {
		return ""
	}
	return strings.TrimSpace(dbc.DefaultDB)
}

// siteAllowsDB 判断当前站点能否访问某个库（只看 db.js）。
func (s *Server) siteAllowsDB(r *http.Request, name string) bool {
	dbc, bad := s.loadSiteDBCfg(r)
	if bad {
		return false
	}
	return dbc.Allows(name)
}

// siteDBLinks 返回当前站点 db.js 里登记的别名（db1 = from("shop")）。
func (s *Server) siteDBLinks(r *http.Request) map[string]string {
	dbc, bad := s.loadSiteDBCfg(r)
	if bad || len(dbc.Links) == 0 {
		return nil
	}
	return dbc.Links
}

// dbLinkResolver 按库名取"库 + 惰性会话"，给 db.<别名> / db.use() 用。
//
// 会话 id 沿用当前请求的那个（同一个浏览器在各库各有一份会话上下文），
// 所以这里不再下发新 cookie；不写 cookie 也避免了给每个别名都种一遍。
// 用 group.member 而非 d.Session —— 别名句柄只有脚本真的 query 时才建会话。
func (s *Server) dbLinkResolver(r *http.Request, group *sessionGroup) func(string) (*db.DB, *lazySession, error) {
	siteName := s.siteNameFor(r)
	return func(name string) (*db.DB, *lazySession, error) {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			return nil, nil, fmt.Errorf("库名为空")
		}
		if !s.siteAllowsDB(r, name) {
			return nil, nil, fmt.Errorf("站点 %s 不能访问库 %q（允许：%s）", siteName, name, s.siteDBList(r))
		}
		if s.DBs == nil {
			return nil, nil, fmt.Errorf("这个实例只开了一个库，取不到 %q", name)
		}
		d, err := s.DBs.Get(name)
		if err != nil {
			return nil, nil, fmt.Errorf("打不开库 %q：%v", name, err)
		}
		return d, group.member(d), nil
	}
}

// siteDBList 把允许的库拼成给用户看的一段文字。
func (s *Server) siteDBList(r *http.Request) string {
	dbc, bad := s.loadSiteDBCfg(r)
	if bad {
		return "db.js 配置错误（详见控制台日志）"
	}
	if dbc.All() {
		return "全部"
	}
	return strings.Join(dbc.AllowDBs, ", ")
}

// SiteConfig 是"当前站点对库的限制"的最小视图（避免 web 到处 import config 细节）。
type SiteConfig struct {
	Name      string
	DefaultDB string
	AllowDBs  []string
	Allows    func(string) bool
}

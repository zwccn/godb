package web

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"godb/config"
	"godb/gojs"
)

// ---- 站点列表与启停（只在主站点的控制台里可用）----
//
// 语义分两层，别混：
//   - 配置里的 enabled 是"重启后还要不要它跑"（持久化）
//   - 这里的 start/stop 只改**本次进程**的监听状态（不写配置文件）
//
// 为什么不直接改配置：控制台上一个手滑就把站点关了、而且立刻写盘，重启也回不来；
// 分开之后，"临时停一下看看"和"以后都不要了"是两件明确的事。

type siteView struct {
	Name      string `json:"name"`
	Dir       string `json:"dir,omitempty"`
	Root      string `json:"root,omitempty"`
	Addr      string `json:"addr"`
	Port      int    `json:"port"`
	HTTPSAddr string `json:"httpsAddr,omitempty"`
	HTTPSPort int    `json:"httpsPort,omitempty"`
	// CertSource / Hosts 决定这张证书从哪来、覆盖哪些域名。
	CertSource string   `json:"certSource,omitempty"`
	Hosts      []string `json:"hosts,omitempty"`
	// ForceHTTPS 是「HTTP 端口 301 到 HTTPS」的开关（默认关）。
	ForceHTTPS   bool     `json:"forceHttps,omitempty"`
	HTTPSRunning bool     `json:"httpsRunning"`
	HTTPSError   string   `json:"httpsError,omitempty"`
	AllowDBs     []string `json:"allowDbs"`
	DefaultDB    string   `json:"defaultDB,omitempty"`
	Remote       bool     `json:"remote"`
	Running      bool     `json:"running"`
	Enabled      bool     `json:"enabled"`
	Main         bool     `json:"main"`
	// Scripts 是这个站点 web/<name>/ 下的 .js 个数。
	// 放在列表里，是为了让「站点管理」能在不跳转的情况下看出每个站点有多少内容。
	Scripts int `json:"scripts"`
	// Calls/Errors 是本站点累计的脚本调用与错误（进程内计数，重启清零）。
	// 和概览的 KPI 不同：那边是全进程合计，这里拆到每个站点。
	Calls  int64  `json:"calls"`
	Errors int64  `json:"errors"`
	Error  string `json:"error,omitempty"`
}

// checkPortFree 试绑一下目标地址，确认操作系统层面没有别的进程占着。
// Config.Validate 只查「站点之间撞端口」和「跟 PG 撞端口」，查不到另一个 godb
// 实例、nginx 之类；那种情况下配置保存成功、监听却起不来，用户只看到一句 bind 错。
//
// 按端口判断而不是按地址：同一个端口从「仅本机」切到「所有网卡」时，
// 当前监听的就是自己，试绑 0.0.0.0 必然失败，但那不是外部占用。
func checkPortFree(port, currentPort int, remote bool) error {
	if port == currentPort {
		return nil
	}
	addr := (config.Site{Port: port, Remote: remote}).Addr()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("端口 %d 已被占用（%s）：%v", port, addr, err)
	}
	return ln.Close()
}

func (s *Server) handleSites(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "站点的启停只允许在本机操作",
		})
		return
	}
	if s.Config == nil || s.Net == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "这个实例没有配置文件，站点功能不可用",
		})
		return
	}

	if r.Method == http.MethodGet {
		s.writeSiteList(w)
		return
	}

	// POST：启动 / 停止
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 name 参数"})
		return
	}
	conf := s.Config.Get()
	site, ok := conf.SiteByName(name)
	// create 要的是「还不存在的站点」，所以不能在这被 404 挡掉
	if !ok && action != "create" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "没有站点 " + name})
		return
	}
	if action == "stop" && strings.EqualFold(site.Name, conf.MainSite) {
		// 停了主站点，这个请求本身就断了，而且再也起不回来（没有控制台了）
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "不能停主站点：控制台就在它上面，停了之后只能在服务器上改配置重启",
		})
		return
	}
	// create：新增一个站点。
	// 站点名同时是目录名（web/<name>/），建的时候顺手把目录和入口脚本铺好 ——
	// 配了站点却没有目录，访问时 404 是最容易被当成「功能坏了」的一种状态。
	if action == "create" {
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		port, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("port")))
		if err != nil || port < 1 || port > 65535 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "端口要在 1~65535 之间"})
			return
		}
		// 新站点默认只听本机（create 没有 remote 参数，Normalize 也不会改副站点）
		if err := checkPortFree(port, 0, false); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		next := conf
		next.Sites = append([]config.Site(nil), conf.Sites...)
		next.Sites = append(next.Sites, config.Site{
			Name: name,
			Dir:  strings.TrimSpace(r.URL.Query().Get("dir")),
			Port: port,
			// 库配置不写在 config.json，铺目录时另写一份 db.js（默认全部库）。
		})
		next.Normalize()
		if err := next.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		saved, err := s.Config.Save(next)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if s.Net != nil {
			if err := s.Net.Apply(saved.Network); err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error": "站点已保存，但监听没起来：" + err.Error(),
				})
				return
			}
		}
		for _, st := range saved.Sites {
			if strings.EqualFold(st.Name, name) {
				if err := s.ensureSiteDirs(st.Name); err != nil {
					log.Printf("准备站点 %s 的目录失败: %v", st.Name, err)
				}
				// 默认 db.js：空名单 = 全部库。写失败不回滚站点（脚本和目录还在），
				// 下次保存库配置时会补上，行为仍是"不限库"。
				if err := config.SaveSiteDB(st.Root(s.dataRoot()), config.SiteDBCfg{}); err != nil {
					log.Printf("准备站点 %s 的 db.js 失败: %v", st.Name, err)
				}
			}
		}
		s.writeSiteList(w)
		return
	}

	// delete：从配置里移除站点。目录保留 —— 脚本是用户的东西，
	// 删配置顺手删文件是不可逆的，留给用户自己去资源管理器里删。
	if action == "delete" {
		if strings.EqualFold(site.Name, conf.MainSite) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "主站点不能删除：控制台在它上面"})
			return
		}
		next := conf
		next.Sites = make([]config.Site, 0, len(conf.Sites))
		for _, st := range conf.Sites {
			if strings.EqualFold(st.Name, site.Name) {
				continue
			}
			next.Sites = append(next.Sites, st)
		}
		next.Normalize()
		if err := next.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if _, err := s.Config.Save(next); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if s.Net != nil {
			_ = s.Net.Apply(next.Network)
		}
		s.writeSiteList(w)
		return
	}

	// rename：改站点名。站点名同时是目录名，所以脚本目录和回收站目录要一起搬；
	// 只改配置的话，旧站点的内容会"消失"在新站点里 —— 比改名失败更难查。
	if action == "rename" {
		to := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("to")))
		if strings.EqualFold(site.Name, conf.MainSite) {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "主站点不能改名：它同时是控制台的落点，请在配置文件里改 mainSite 与 sites",
			})
			return
		}
		if to == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "新站点名不能为空"})
			return
		}
		if _, exists := conf.SiteByName(to); exists {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "已经有站点 " + to + " 了"})
			return
		}
		next := conf
		next.Sites = append([]config.Site(nil), conf.Sites...)
		for i := range next.Sites {
			if strings.EqualFold(next.Sites[i].Name, site.Name) {
				next.Sites[i].Name = to
			}
		}
		if err := next.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		// 自定义目录跟站点名无关，改名时原样留着；只有默认布局 web/<name> 才搬。
		customDir := strings.TrimSpace(site.Dir) != ""
		var oldRoot, newRoot string
		if !customDir {
			oldRoot, newRoot = s.siteRootOf(site.Name), s.siteRootOf(to)
			if oldRoot == "" || newRoot == "" {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "数据目录没配置，不能改名"})
				return
			}
			if _, err := os.Stat(newRoot); err == nil {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error": "目标目录 web/" + to + " 已经存在，先清掉它再改名",
				})
				return
			}
		}
		trashOld := filepath.Join(s.dataRoot(), ".jsapp-trash", site.Name)
		trashNew := filepath.Join(s.dataRoot(), ".jsapp-trash", to)

		// 停监听：改名前请求可能还在跑旧目录里的脚本
		wasRunning := s.Net.StopSite(site.Name) == nil
		rollback := func() {
			if wasRunning {
				_ = s.Net.StartSite(site.Name)
			}
		}
		if !customDir {
			if _, err := os.Stat(oldRoot); err == nil {
				if err := os.Rename(oldRoot, newRoot); err != nil {
					rollback()
					writeJSON(w, http.StatusConflict, map[string]string{"error": "搬脚本目录失败：" + err.Error()})
					return
				}
			} else if !os.IsNotExist(err) {
				rollback()
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
		}
		// 回收站目录可能不存在（从没删过文件），有就一起搬
		_, trashErr := os.Stat(trashOld)
		if trashErr == nil {
			if err := os.Rename(trashOld, trashNew); err != nil {
				if !customDir {
					_ = os.Rename(newRoot, oldRoot)
				}
				rollback()
				writeJSON(w, http.StatusConflict, map[string]string{"error": "搬回收站失败：" + err.Error()})
				return
			}
		}
		if _, err := s.Config.Save(next); err != nil {
			if !customDir {
				_ = os.Rename(newRoot, oldRoot)
			}
			if trashErr == nil {
				_ = os.Rename(trashNew, trashOld)
			}
			rollback()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if s.Net != nil {
			if err := s.Net.Apply(next.Network); err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error": "站点已改名，但监听没起来：" + err.Error(),
				})
				return
			}
		}
		s.writeSiteList(w)
		return
	}

	// set：改这个站点的端口 / 远程 / 可访问库 / 默认库 / 启用，只动传了的字段。
	//
	// 为什么不复用 /api/config 整份提交：那边每个字段都是「整块替换」，
	// 从站点卡片里只带两三个字段过去，会把网络/存储/超时一起清空。
	if action == "set" {
		if strings.EqualFold(site.Name, conf.MainSite) && r.URL.Query().Has("port") {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "主站点的端口跟「连接」页的控制台端口是同一个，请到那里改",
			})
			return
		}
		next := conf
		next.Sites = append([]config.Site(nil), conf.Sites...)
		var bindPort, oldPort int
		var bindRemote bool
		var bindHTTPSPort int
		var dbChange *config.SiteDBCfg
		for i := range next.Sites {
			st := &next.Sites[i]
			if !strings.EqualFold(st.Name, site.Name) {
				continue
			}
			oldPort = st.Port
			if r.URL.Query().Has("port") {
				port, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("port")))
				if err != nil || port < 1 || port > 65535 {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "端口要在 1~65535 之间"})
					return
				}
				st.Port = port
			}
			if r.URL.Query().Has("remote") {
				st.Remote = r.URL.Query().Get("remote") == "1"
			}
			if r.URL.Query().Has("httpsPort") {
				p, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("httpsPort")))
				if err != nil || p < 0 || p > 65535 {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "HTTPS 端口要在 0~65535 之间（0 = 关闭）"})
					return
				}
				st.HTTPSPort = p
			}
			if r.URL.Query().Has("certSource") {
				st.CertSource = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("certSource")))
			}
			if r.URL.Query().Has("hosts") {
				raw := strings.Split(r.URL.Query().Get("hosts"), ",")
				st.Hosts = make([]string, 0, len(raw))
				for _, h := range raw {
					if h = strings.TrimSpace(h); h != "" {
						st.Hosts = append(st.Hosts, h)
					}
				}
			}
			// 强制 HTTPS：HTTP 端口 301 到 HTTPS 端口。默认关，只有显式传 1 才开；
			// 没开 HTTPS 端口时它不起作用（config.Site.ForceHTTPSOn 会再判一次）。
			if r.URL.Query().Has("forceHttps") {
				st.ForceHTTPS = r.URL.Query().Get("forceHttps") == "1"
			}
			// 库配置写进站点自己的 db.js，不再塞进 config.json。
			// 没传的那个字段保留原值（控制台可能只改其中一个）。
			// 参数名跟着 db.js 的键叫 allowDbs；老的 dbs= 仍然认，免得
			// 已经写好的脚本/书签突然失效。
			hasAllow := r.URL.Query().Has("allowDbs") || r.URL.Query().Has("dbs")
			if hasAllow || r.URL.Query().Has("defdb") {
				cur, err := config.LoadSiteDB(st.Root(s.dataRoot()))
				if err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "db.js 配置错误：" + err.Error()})
					return
				}
				if hasAllow {
					v := r.URL.Query().Get("allowDbs")
					if !r.URL.Query().Has("allowDbs") {
						v = r.URL.Query().Get("dbs")
					}
					raw := strings.Split(v, ",")
					cur.AllowDBs = make([]string, 0, len(raw))
					for _, d := range raw {
						if d = strings.TrimSpace(d); d != "" {
							cur.AllowDBs = append(cur.AllowDBs, d)
						}
					}
				}
				if r.URL.Query().Has("defdb") {
					cur.DefaultDB = strings.TrimSpace(r.URL.Query().Get("defdb"))
				}
				if err := cur.Validate(); err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
					return
				}
				dbChange = &cur
			}
			if r.URL.Query().Has("enabled") {
				on := r.URL.Query().Get("enabled") == "1"
				st.Enabled = &on
			}
			// port 变了要查；remote 变了但端口没变时由 checkPortFree 自己跳过
			if r.URL.Query().Has("port") {
				bindPort, bindRemote = st.Port, st.Remote
			}
			if r.URL.Query().Has("httpsPort") && st.OnHTTPS() {
				bindHTTPSPort = st.HTTPSPort
			}
		}
		// 主站点的地址由「连接」页管，不在这里查；副站点试绑一下再保存。
		if bindPort != 0 && !strings.EqualFold(site.Name, conf.MainSite) {
			if err := checkPortFree(bindPort, oldPort, bindRemote); err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
		}
		if bindHTTPSPort != 0 {
			// HTTPS 端口新旧都可能是自己正在监听的：checkPortFree 里"端口等于当前值就跳过"，
			// 所以先按当前站点的 HTTPS 端口取旧值。
			oldHTTPS, remote := 0, site.Remote
			if old, ok := conf.SiteByName(site.Name); ok {
				oldHTTPS, remote = old.HTTPSPort, old.Remote
			}
			if r.URL.Query().Has("remote") {
				remote = r.URL.Query().Get("remote") == "1"
			}
			if err := checkPortFree(bindHTTPSPort, oldHTTPS, remote); err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
		}
		next.Normalize()
		if err := next.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if _, err := s.Config.Save(next); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if dbChange != nil {
			if err := config.SaveSiteDB(site.Root(s.dataRoot()), *dbChange); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "写 db.js 失败：" + err.Error()})
				return
			}
		}
		if s.Net != nil {
			if err := s.Net.Apply(next.Network); err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error": "已保存，但监听没起来：" + err.Error(),
				})
				return
			}
		}
		s.writeSiteList(w)
		return
	}

	switch action {
	case "start":
		if err := s.Net.StartSite(site.Name); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
	case "stop":
		if err := s.Net.StopSite(site.Name); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "action 只能是 start 或 stop"})
		return
	}
	s.writeSiteList(w)
}

// siteDBView 读一个站点的 db.js，给列表卡片用。坏配置不隐藏 —— 把错误
// 当作文案显示出来，用户才知道要去修那个文件。
func (s *Server) siteDBView(st config.Site) (dbs []string, defDB string) {
	cfg, err := config.LoadSiteDB(st.Root(s.dataRoot()))
	if err != nil {
		return []string{"db.js 配置错误：" + err.Error()}, ""
	}
	if cfg.All() {
		return []string{"*"}, cfg.DefaultDB
	}
	return cfg.AllowDBs, cfg.DefaultDB
}

// writeSiteList 把"配置里想要的"和"实际在跑的"合成一张表。
func (s *Server) writeSiteList(w http.ResponseWriter) {
	conf := s.Config.Get()
	running := map[string]string{}    // 站点名 → 实际 HTTP 地址
	httpsRunning := map[string]bool{} // 站点名 → HTTPS 是否在跑
	httpsAddr := map[string]string{}
	httpsErr := map[string]string{}
	errs := map[string]string{}
	for _, st := range s.Net.Sites() {
		key := strings.ToLower(st.Name)
		if st.Running {
			running[key] = st.Addr
		}
		if st.HTTPSRunning {
			httpsRunning[key] = true
			httpsAddr[key] = st.HTTPSAddr
		}
		if st.HTTPSError != "" {
			httpsErr[key] = st.HTTPSError
		}
		if st.Error != "" {
			errs[key] = st.Error
		}
	}
	out := make([]siteView, 0, len(conf.Sites))
	for _, site := range conf.Sites {
		key := strings.ToLower(site.Name)
		calls, errsCnt := jsStat.siteCounts(site.Name)
		dbs, defDB := s.siteDBView(site)
		v := siteView{
			Name:       site.Name,
			Dir:        site.Dir,
			Root:       site.Root(s.dataRoot()),
			Scripts:    s.countSiteScripts(site.Name),
			Calls:      calls,
			Errors:     errsCnt,
			Addr:       site.Addr(),
			Port:       site.Port,
			HTTPSAddr:  site.HTTPSAddr(),
			HTTPSPort:  site.HTTPSPort,
			CertSource: site.CertSource,
			Hosts:      site.Hosts,
			ForceHTTPS: site.ForceHTTPS,
			AllowDBs:   dbs,
			DefaultDB:  defDB,
			Remote:     site.Remote,
			Enabled:    site.EnabledOn(),
			Main:       strings.EqualFold(site.Name, conf.MainSite),
			Error:      errs[key],
		}
		v.HTTPSRunning = httpsRunning[key]
		v.HTTPSError = httpsErr[key]
		if addr, ok := httpsAddr[key]; ok {
			v.HTTPSAddr = addr
		}
		if addr, ok := running[key]; ok {
			v.Running = true
			v.Addr = addr
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"mainSite": conf.MainSite,
		"sites":    out,
	})
}

// siteStatesView 是给设置页用的运行状态（不能碰 s.Net 的锁之外的东西）。
func (s *Server) siteStatesView() []siteView {
	if s.Config == nil || s.Net == nil {
		return nil
	}
	conf := s.Config.Get()
	running := map[string]string{}
	httpsRunning := map[string]bool{}
	httpsErr := map[string]string{}
	errs := map[string]string{}
	for _, st := range s.Net.Sites() {
		key := strings.ToLower(st.Name)
		if st.Running {
			running[key] = st.Addr
		}
		if st.HTTPSRunning {
			httpsRunning[key] = true
		}
		if st.HTTPSError != "" {
			httpsErr[key] = st.HTTPSError
		}
		if st.Error != "" {
			errs[key] = st.Error
		}
	}
	out := make([]siteView, 0, len(conf.Sites))
	for _, site := range conf.Sites {
		key := strings.ToLower(site.Name)
		// 配置侧的字段也一并填上：只报 running 的话，前端拿到的
		// enabled=false / main=false 是假的（默认值），容易误读。
		calls, errsCnt := jsStat.siteCounts(site.Name)
		dbs, defDB := s.siteDBView(site)
		v := siteView{
			Name:         site.Name,
			Dir:          site.Dir,
			Root:         site.Root(s.dataRoot()),
			Addr:         site.Addr(),
			Calls:        calls,
			Errors:       errsCnt,
			Port:         site.Port,
			HTTPSAddr:    site.HTTPSAddr(),
			HTTPSPort:    site.HTTPSPort,
			CertSource:   site.CertSource,
			Hosts:        site.Hosts,
			ForceHTTPS:   site.ForceHTTPS,
			HTTPSRunning: httpsRunning[key],
			HTTPSError:   httpsErr[key],
			AllowDBs:     dbs,
			DefaultDB:    defDB,
			Remote:       site.Remote,
			Enabled:      site.EnabledOn(),
			Main:         strings.EqualFold(site.Name, conf.MainSite),
			Error:        errs[key],
		}
		if addr, ok := running[key]; ok {
			v.Running = true
			v.Addr = addr
		}
		out = append(out, v)
	}
	return out
}

// EnsureSiteDB 确保站点根目录有一份 db.js：缺失时写默认（不限库），
// 已有的文件绝不覆盖 —— 用户手改过的配置比任何默认值都权威。
//
// 为什么需要它：db.js 之前只在「保存站点配置」时写。旧版本建的站点目录
// （或从老数据迁过来的目录）没有这个文件，启动时不补，文件列表里就永远
// 看不到「数据库配置文件」。启动时过一遍，缺失的补上，幂等。
func EnsureSiteDB(siteRoot string) error {
	if strings.TrimSpace(siteRoot) == "" {
		return nil
	}
	if _, err := os.Stat(config.SiteDBPath(siteRoot)); err == nil {
		return nil
	}
	return config.SaveSiteDB(siteRoot, config.SiteDBCfg{})
}

// ensureSiteDirs 建好站点目录（脚本 + 静态 + 库配置文件）。已存在的目录/文件不受影响。
//
// 为什么在保存配置时做：配了站点却没建目录，访问 /app/* 一律 404，
// 而 404 是"脚本不存在"和"站点目录不存在"共用的一句 —— 最难查的一类。
func (s *Server) ensureSiteDirs(name string) error {
	root := s.siteRootOf(name)
	if root == "" {
		return nil
	}
	if err := gojs.EnsureSiteWorkspace(root); err != nil {
		return err
	}
	if err := EnsureSiteDB(root); err != nil {
		return err
	}
	return EnsureSiteAt(filepath.Join(root, "wwwroot"))
}

// countSiteScripts 数一个站点 web/<name>/ 下的 .js 文件。
// 读目录而不是问 gojs 的缓存：站点没启动时也要能显示「有几个脚本」。
func (s *Server) countSiteScripts(name string) int {
	root := s.siteRootOf(name)
	if root == "" {
		return 0
	}
	n := 0
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			// wwwroot 是静态资源，不算脚本
			if d.Name() == "wwwroot" && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".js") {
			n++
		}
		return nil
	})
	return n
}

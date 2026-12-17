package web

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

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
	// DomainCerts 是 SNI 模式下的「域名 → 证书来源」清单（空 = 整站一张证书的老模式）。
	DomainCerts []config.DomainCert `json:"domainCerts,omitempty"`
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
		if strings.EqualFold(r.URL.Query().Get("action"), "export") {
			s.handleSitesExport(w, r)
			return
		}
		s.writeSiteList(w)
		return
	}

	// POST：启动 / 停止
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	if name == "" && action != "import" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 name 参数"})
		return
	}
	conf := s.Config.Get()
	site, ok := conf.SiteByName(name)
	// create 要的是「还不存在的站点」，import 不带 name，都不能在这被 404 挡掉
	if !ok && action != "create" && action != "import" {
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
		// cleanFiles=1：把站点目录整体挪进回收站（可恢复），不硬删。
		// 只在显式勾选时做；失败不回滚配置（站点已从配置移除，目录留给用户手动处理）。
		trashed := ""
		if r.URL.Query().Get("cleanFiles") == "1" {
			if p, err := s.trashSiteDir(site); err != nil {
				log.Printf("清理站点 %s 目录失败: %v", site.Name, err)
			} else {
				trashed = p
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok": true, "deleted": site.Name,
			"trashed": trashed,
			"hint": func() string {
				if trashed != "" {
					return "站点已删除，内容移入回收站：" + trashed
				}
				return "站点已删除，内容目录保留（未清理）"
			}(),
		})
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
			// SNI 每域名证书：domainCerts 是 JSON 数组 [{host,source},...]。
			// 显式传了就整体替换（传 [] = 关掉 SNI 回到整站一张）。
			if r.URL.Query().Has("domainCerts") {
				var dcs []config.DomainCert
				if err := json.Unmarshal([]byte(r.URL.Query().Get("domainCerts")), &dcs); err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "domainCerts 不是合法的 JSON 数组"})
					return
				}
				st.DomainCerts = dcs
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
				// 主站点（v5 起是专用 console 站点）永远在跑：停了它控制台就没入口了。
				// 前端虽然不渲染它的启用开关，这里仍要挡住直接调 API 的情况。
				if strings.EqualFold(site.Name, conf.MainSite) && r.URL.Query().Get("enabled") != "1" {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "主站点不能停用：控制台就在它上面"})
					return
				}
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

	// changemain：把一个副站点提升为主站（控制台载体），原主站降级为普通站点。
	// 主站的端口/监听范围由 network 派生，所以要把 network 同步成目标站点的端口与 remote；
	// 同时交换两站的 hosts —— 否则降级站若留着 localhost/127.0.0.1 这类域名，
	// 会在新控制台端口上被 Host 分发劫持，导致新控制台打不开（hostRouteTable 命中降级站）。
	if action == "changemain" {
		if strings.EqualFold(site.Name, conf.MainSite) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "它已经是主站点了"})
			return
		}
		oldMain, hadMain := conf.SiteByName(conf.MainSite)
		if !hadMain {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "当前主站点配置缺失，无法切换"})
			return
		}
		next := conf
		next.Sites = append([]config.Site(nil), conf.Sites...)
		next.MainSite = site.Name
		next.Network.HTTPPort = site.Port
		next.Network.HTTPRemote = site.Remote
		// 通用域名跟着控制台走；降级站拿走目标站原来的域名（通常是空的）。
		for i := range next.Sites {
			st := &next.Sites[i]
			switch {
			case strings.EqualFold(st.Name, site.Name):
				st.Hosts = append([]string(nil), oldMain.Hosts...)
			case strings.EqualFold(st.Name, conf.MainSite):
				st.Hosts = append([]string(nil), site.Hosts...)
			}
		}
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
					"error": "主站点已切换，但监听没起来：" + err.Error(),
				})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok": true, "mainSite": saved.MainSite, "port": saved.Network.HTTPPort,
			"hint": "主站点已切换，页面将跳到新控制台地址；若站点启用了 HTTPS，请重新签发证书以匹配新域名。",
		})
		return
	}

	// clone：复制一个站点（配置 + 内容目录 + db.js），新站点用默认布局与建议端口。
	// 不复制 hosts/HTTPS —— 证书和域名分流是逐站点的，复制过去必然冲突。
	if action == "clone" {
		to := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("to")))
		if to == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 to 参数（新站点名）"})
			return
		}
		if _, exists := conf.SiteByName(to); exists {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "已经有站点 " + to + " 了"})
			return
		}
		port, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("port")))
		if err != nil || port < 1 || port > 65535 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "端口要在 1~65535 之间"})
			return
		}
		if err := checkPortFree(port, 0, false); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		next := conf
		next.Sites = append([]config.Site(nil), conf.Sites...)
		next.Sites = append(next.Sites, config.Site{
			Name: to, Port: port, // Dir 留空 = 默认布局，避免与原站点共用目录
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
		// 复制内容：源目录 → 新站点默认目录。db.js 在里面，一起复制过去。
		src := site.Root(s.dataRoot())
		dst := config.SiteRoot(s.dataRoot(), to)
		if src != dst {
			if st, e := os.Stat(src); e == nil && st.IsDir() {
				if e := copyDir(src, dst); e != nil {
					log.Printf("克隆站点 %s → %s 目录复制失败: %v", site.Name, to, e)
				}
			}
		}
		if s.Net != nil {
			if err := s.Net.Apply(saved.Network); err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error": "站点已克隆但监听没起来：" + err.Error(),
				})
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok": true, "cloned": site.Name, "to": to, "port": port,
			"hint": "站点已从 " + site.Name + " 克隆到 " + to + "（域名与 HTTPS 未复制，需单独配置）",
		})
		return
	}

	// import：批量导入站点配置（只导配置，不导脚本文件）。重名跳过。
	if action == "import" {
		s.handleSitesImport(w, r)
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
			Name:        site.Name,
			Dir:         site.Dir,
			Root:        site.Root(s.dataRoot()),
			Scripts:     s.countSiteScripts(site.Name),
			Calls:       calls,
			Errors:      errsCnt,
			Addr:        site.Addr(),
			Port:        site.Port,
			HTTPSAddr:   site.HTTPSAddr(),
			HTTPSPort:   site.HTTPSPort,
			CertSource:  site.CertSource,
			Hosts:       site.Hosts,
			DomainCerts: site.DomainCerts,
			ForceHTTPS:  site.ForceHTTPS,
			AllowDBs:    dbs,
			DefaultDB:   defDB,
			Remote:      site.Remote,
			Enabled:     site.EnabledOn(),
			Main:        strings.EqualFold(site.Name, conf.MainSite),
			Error:       errs[key],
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

// trashSiteDir 把站点内容目录整体挪进回收站，返回相对数据目录的可读路径。
// 只处理默认布局（web/<name>）：自定义目录可能在数据目录任意位置，整体挪走
// 风险太大，那种情况宁可不动，让用户在文件管理器里自己处理。
func (s *Server) trashSiteDir(st config.Site) (string, error) {
	root := s.siteRootOf(st.Name)
	if root == "" {
		return "", fmt.Errorf("数据目录未配置")
	}
	if strings.TrimSpace(st.Dir) != "" {
		return "", fmt.Errorf("自定义内容目录不自动清理，请手动删除")
	}
	stt, err := os.Stat(root)
	if err != nil || !stt.IsDir() {
		return "", fmt.Errorf("站点目录不存在：%s", root)
	}
	dataRoot := s.dataRoot()
	base := filepath.Join(dataRoot, ".jsapp-trash", st.Name)
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", err
	}
	stamp := time.Now().Format("20060102-150405")
	dst := filepath.Join(base, stamp)
	// 同秒重复删同名站点时加后缀，避免覆盖上一次的回收副本
	for i := 2; ; i++ {
		if _, e := os.Stat(dst); e != nil {
			break
		}
		dst = filepath.Join(base, stamp+"-"+strconv.Itoa(i))
	}
	if err := os.Rename(root, dst); err != nil {
		// 跨盘或占用时 Rename 会失败，退回复制+删除
		if e := copyDir(root, dst); e != nil {
			return "", e
		}
		if e := os.RemoveAll(root); e != nil {
			return "", e
		}
	}
	rel, _ := filepath.Rel(dataRoot, dst)
	return filepath.ToSlash(rel), nil
}

// siteExport 是导出的一行：只含可跨机搬运的配置。
// 不含证书私钥（安全）、不含脚本内容（那是用户数据，跨机复制走文件而不是 API）。
type siteExport struct {
	Name       string   `json:"name"`
	Port       int      `json:"port"`
	Remote     bool     `json:"remote"`
	Enabled    bool     `json:"enabled"`
	Hosts      []string `json:"hosts,omitempty"`
	AllowDBs   []string `json:"allowDbs,omitempty"`
	DefaultDB  string   `json:"defaultDB,omitempty"`
	HTTPSPort  int      `json:"httpsPort,omitempty"`
	CertSource string   `json:"certSource,omitempty"`
	ForceHTTPS bool     `json:"forceHttps,omitempty"`
	Main       bool     `json:"main,omitempty"`
}

// handleSitesExport 导出所有站点的配置（GET /api/sites?action=export）。
// 本机限定 —— 配置里含监听地址与域名，不该被远程拉走。
func (s *Server) handleSitesExport(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "站点配置导出只允许本机操作"})
		return
	}
	if s.Config == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "这个实例没有配置文件"})
		return
	}
	conf := s.Config.Get()
	out := make([]siteExport, 0, len(conf.Sites))
	for _, st := range conf.Sites {
		dbs, defDB := s.siteDBView(st)
		out = append(out, siteExport{
			Name: st.Name, Port: st.Port, Remote: st.Remote, Enabled: st.EnabledOn(),
			Hosts: append([]string(nil), st.Hosts...), AllowDBs: dbs, DefaultDB: defDB,
			HTTPSPort: st.HTTPSPort, CertSource: st.CertSource, ForceHTTPS: st.ForceHTTPS,
			Main: strings.EqualFold(st.Name, conf.MainSite),
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"version": 1, "mainSite": conf.MainSite, "sites": out,
		"note": "只含站点配置，不含脚本与证书私钥；导入时按站点名去重、端口冲突的站点会跳过。",
	})
}

// handleSitesImport 批量导入站点配置（POST /api/sites?action=import）。
// 只导配置不导文件；重名跳过、端口冲突跳过，返回逐条结果。主站点的端口/remote
// 由 network 派生，导入时跳过它的这两项，避免把控制台端口改掉。
func (s *Server) handleSitesImport(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "站点配置导入只允许本机操作"})
		return
	}
	if s.Config == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "这个实例没有配置文件"})
		return
	}
	var req struct {
		Sites []siteExport `json:"sites"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "导入数据格式错误：" + err.Error()})
		return
	}
	conf := s.Config.Get()
	next := conf
	next.Sites = append([]config.Site(nil), conf.Sites...)
	type result struct {
		Name   string `json:"name"`
		Status string `json:"status"` // added / skipped
		Why    string `json:"why,omitempty"`
	}
	results := make([]result, 0, len(req.Sites))
	for _, in := range req.Sites {
		name := strings.ToLower(strings.TrimSpace(in.Name))
		if name == "" {
			results = append(results, result{in.Name, "skipped", "站点名为空"})
			continue
		}
		if _, exists := next.SiteByName(name); exists {
			results = append(results, result{name, "skipped", "站点已存在"})
			continue
		}
		if in.Port < 1 || in.Port > 65535 {
			results = append(results, result{name, "skipped", "端口非法"})
			continue
		}
		if err := checkPortFree(in.Port, 0, false); err != nil {
			results = append(results, result{name, "skipped", "端口不可用"})
			continue
		}
		hosts := make([]string, 0, len(in.Hosts))
		for _, h := range in.Hosts {
			if h = strings.TrimSpace(strings.ToLower(h)); h != "" {
				hosts = append(hosts, h)
			}
		}
		st := config.Site{
			Name: name, Port: in.Port, Remote: in.Remote,
			Hosts: hosts, HTTPSPort: in.HTTPSPort, CertSource: in.CertSource, ForceHTTPS: in.ForceHTTPS,
		}
		if in.Enabled {
			on := true
			st.Enabled = &on
		}
		next.Sites = append(next.Sites, st)
		// 试探校验：加了这条之后若整份配置非法，回滚这一条并记原因。
		probe := next
		probe.Sites = append([]config.Site(nil), next.Sites...)
		probe.Normalize()
		if err := probe.Validate(); err != nil {
			next.Sites = next.Sites[:len(next.Sites)-1]
			results = append(results, result{name, "skipped", err.Error()})
			continue
		}
		// db.js：在站点目录建好之前先记下，ensureSiteDirs 会铺默认文件，随后覆盖。
		results = append(results, result{name, "added", ""})
	}
	next.Normalize()
	saved, err := s.Config.Save(next)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "保存失败：" + err.Error()})
		return
	}
	for _, in := range req.Sites {
		name := strings.ToLower(strings.TrimSpace(in.Name))
		for _, r := range results {
			if r.Name == name && r.Status == "added" {
				root := config.SiteRoot(s.dataRoot(), name)
				if err := s.ensureSiteDirs(name); err == nil {
					_ = config.SaveSiteDB(root, config.SiteDBCfg{AllowDBs: in.AllowDBs, DefaultDB: in.DefaultDB})
				}
				break
			}
		}
	}
	if s.Net != nil {
		if err := s.Net.Apply(saved.Network); err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "站点已导入，但监听没起来：" + err.Error(),
			})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok": true, "results": results,
		"hint": "配置已导入；脚本文件与证书需单独复制/签发。",
	})
}

// copyDir 递归复制目录（trashSiteDir 的跨盘兜底）。保留文件权限位。
func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, e := filepath.Rel(src, p)
		if e != nil {
			return e
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		return os.WriteFile(target, b, info.Mode().Perm())
	})
}

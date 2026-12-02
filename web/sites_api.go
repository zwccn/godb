package web

import (
	"net/http"
	"path/filepath"
	"strings"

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
	Name      string   `json:"name"`
	Addr      string   `json:"addr"`
	Port      int      `json:"port"`
	DBs       []string `json:"dbs"`
	DefaultDB string   `json:"defaultDB,omitempty"`
	Remote    bool     `json:"remote"`
	Running   bool     `json:"running"`
	Enabled   bool     `json:"enabled"`
	Main      bool     `json:"main"`
	Error     string   `json:"error,omitempty"`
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
	if !ok {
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

// writeSiteList 把"配置里想要的"和"实际在跑的"合成一张表。
func (s *Server) writeSiteList(w http.ResponseWriter) {
	conf := s.Config.Get()
	running := map[string]string{} // 站点名 → 实际地址
	errs := map[string]string{}
	for _, st := range s.Net.Sites() {
		if st.Running {
			running[strings.ToLower(st.Name)] = st.Addr
		}
		if st.Error != "" {
			errs[strings.ToLower(st.Name)] = st.Error
		}
	}
	out := make([]siteView, 0, len(conf.Sites))
	for _, site := range conf.Sites {
		key := strings.ToLower(site.Name)
		v := siteView{
			Name:      site.Name,
			Addr:      site.Addr(),
			Port:      site.Port,
			DBs:       site.DBs,
			DefaultDB: site.DefaultDB,
			Remote:    site.Remote,
			Enabled:   site.EnabledOn(),
			Main:      strings.EqualFold(site.Name, conf.MainSite),
			Error:     errs[key],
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
	errs := map[string]string{}
	for _, st := range s.Net.Sites() {
		if st.Running {
			running[strings.ToLower(st.Name)] = st.Addr
		}
		if st.Error != "" {
			errs[strings.ToLower(st.Name)] = st.Error
		}
	}
	out := make([]siteView, 0, len(conf.Sites))
	for _, site := range conf.Sites {
		key := strings.ToLower(site.Name)
		// 配置侧的字段也一并填上：只报 running 的话，前端拿到的
		// enabled=false / main=false 是假的（默认值），容易误读。
		v := siteView{
			Name:      site.Name,
			Addr:      site.Addr(),
			Port:      site.Port,
			DBs:       site.DBs,
			DefaultDB: site.DefaultDB,
			Remote:    site.Remote,
			Enabled:   site.EnabledOn(),
			Main:      strings.EqualFold(site.Name, conf.MainSite),
			Error:     errs[key],
		}
		if addr, ok := running[key]; ok {
			v.Running = true
			v.Addr = addr
		}
		out = append(out, v)
	}
	return out
}

// ensureSiteDirs 建好站点目录（脚本 + 静态）。已存在的目录不受影响。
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
	return EnsureSiteAt(filepath.Join(root, "wwwroot"))
}

package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"godb/tlsutil"
)

// handleTLS 是 HTTPS 材料管理接口。本机限定：写的是根 CA 私钥与站点私钥，
// 放开给远程等于把证书体系交出去（和 /api/config 同一个理由）。
//
//	GET  → 根证书状态 + 各站点证书状态 + 页面需要的配置提示
//	POST { action, site, host, hosts, cert, key, confirm }
//	       action = create-ca | rebuild-ca | issue | upload | delete-site
//	                | issue-domain | upload-domain | delete-domain（SNI 按域名）
//	       host 只在 *-domain 动作里用：给同一站点的某个域名单独签发/上传/删除证书。
//
// 重建根证书会作废所有 ca 来源的站点证书，必须带 confirm=true（UI 二次确认）。
func (s *Server) handleTLS(w http.ResponseWriter, r *http.Request) {
	if s.Config == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "当前实例没有启用配置文件（用 godb.exe 启动才会有）",
		})
		return
	}
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "证书管理只允许在本机操作"})
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.tlsStatus())
	case http.MethodPost:
		s.postTLS(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

type tlsStatusResp struct {
	CA    tlsutil.CAInfo              `json:"ca"`
	Sites map[string]tlsutil.SiteInfo `json:"sites"`
	// Domains 是 SNI 模式下每个站点各域名的证书状态：站点名 → 域名 → 状态。
	Domains map[string]map[string]tlsutil.SiteInfo `json:"domains"`
	Config  []tlsSiteCfgView                       `json:"config"`
}

type tlsSiteCfgView struct {
	Name        string   `json:"name"`
	HTTPSPort   int      `json:"httpsPort"`
	CertSource  string   `json:"certSource"`
	Hosts       []string `json:"hosts"`
	SNIOn       bool     `json:"sniOn"`
	DomainCerts []struct {
		Host   string `json:"host"`
		Source string `json:"source"`
	} `json:"domainCerts"`
}

func (s *Server) tlsStatus() tlsStatusResp {
	dataDir := s.dataRoot()
	conf := s.Config.Get()
	resp := tlsStatusResp{
		CA:      tlsutil.CAStatus(dataDir),
		Sites:   map[string]tlsutil.SiteInfo{},
		Domains: map[string]map[string]tlsutil.SiteInfo{},
	}
	for _, st := range conf.Sites {
		resp.Sites[st.Name] = tlsutil.SiteStatus(dataDir, st.Name)
		view := tlsSiteCfgView{
			Name: st.Name, HTTPSPort: st.HTTPSPort,
			CertSource: st.CertSource, Hosts: st.Hosts, SNIOn: st.SNIOn(),
		}
		if st.SNIOn() {
			resp.Domains[st.Name] = map[string]tlsutil.SiteInfo{}
			for _, dc := range st.DomainCerts {
				resp.Domains[st.Name][dc.Host] = tlsutil.DomainStatus(dataDir, st.Name, dc.Host)
				view.DomainCerts = append(view.DomainCerts, struct {
					Host   string `json:"host"`
					Source string `json:"source"`
				}{Host: dc.Host, Source: dc.Source})
			}
		}
		resp.Config = append(resp.Config, view)
	}
	return resp
}

func (s *Server) postTLS(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action  string   `json:"action"`
		Site    string   `json:"site"`
		Host    string   `json:"host"` // SNI 模式：对哪个域名操作
		Hosts   []string `json:"hosts"`
		CertPEM string   `json:"cert"`
		KeyPEM  string   `json:"key"`
		Confirm bool     `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法解析请求体"})
		return
	}
	dataDir := s.dataRoot()
	var err error
	switch req.Action {
	case "create-ca":
		_, err = tlsutil.CreateCA(dataDir, false)
	case "rebuild-ca":
		if !req.Confirm {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "重建根证书需要显式确认"})
			return
		}
		_, err = tlsutil.CreateCA(dataDir, true)
		if err == nil {
			// 重建后所有 ca 来源的证书都要重签，否则浏览器会报"证书由未知颁发者签发"。
			// custom 来源的一律不动（它们不依赖本系统根 CA）。
			c := s.Config.Get()
			for _, st := range c.Sites {
				if !st.OnHTTPS() {
					continue
				}
				var e error
				if st.SNIOn() {
					for _, dc := range st.DomainCerts {
						if dc.Source != "ca" {
							continue
						}
						if e = tlsutil.IssueDomain(dataDir, st.Name, dc.Host); e != nil {
							break
						}
					}
				} else if st.UseCA() {
					e = tlsutil.IssueSite(dataDir, st.Name, st.Hosts)
				}
				if e != nil {
					writeJSON(w, http.StatusOK, map[string]interface{}{
						"ok": true, "warning": fmt.Sprintf("根证书已重建，但站点 %s 的证书重签失败：%v", st.Name, e),
						"status": s.tlsStatus(),
					})
					s.applyTLS()
					return
				}
			}
		}
	case "issue":
		if strings.TrimSpace(req.Site) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 site 参数"})
			return
		}
		// 没在配置里给这个站点开 HTTPS 也允许先签（用户可能先签证书再开端口），
		// 但 SAN 以请求里的为准；请求没给就退回站点配置里的 hosts。
		if len(req.Hosts) == 0 {
			c := s.Config.Get()
			if st, ok := c.SiteByName(req.Site); ok {
				req.Hosts = st.Hosts
			}
		}
		err = tlsutil.IssueSite(dataDir, req.Site, req.Hosts)
	case "issue-domain":
		// SNI 模式：只用根 CA 签这一个域名（SAN 就它自己）。
		if strings.TrimSpace(req.Site) == "" || strings.TrimSpace(req.Host) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 site 或 host 参数"})
			return
		}
		err = tlsutil.IssueDomain(dataDir, req.Site, req.Host)
	case "upload-domain":
		// SNI 模式的 custom 域名：贴进去的 PEM 存到该域名下。
		if strings.TrimSpace(req.Site) == "" || strings.TrimSpace(req.Host) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 site 或 host 参数"})
			return
		}
		if strings.TrimSpace(req.CertPEM) == "" || strings.TrimSpace(req.KeyPEM) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "证书和私钥都要填"})
			return
		}
		err = tlsutil.SaveDomain(dataDir, req.Site, req.Host, []byte(req.CertPEM), []byte(req.KeyPEM))
	case "delete-domain":
		if strings.TrimSpace(req.Site) == "" || strings.TrimSpace(req.Host) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 site 或 host 参数"})
			return
		}
		err = tlsutil.DeleteDomain(dataDir, req.Site, req.Host)
	case "upload":
		if strings.TrimSpace(req.Site) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 site 参数"})
			return
		}
		if strings.TrimSpace(req.CertPEM) == "" || strings.TrimSpace(req.KeyPEM) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "证书和私钥都要填"})
			return
		}
		err = tlsutil.SaveSite(dataDir, req.Site, []byte(req.CertPEM), []byte(req.KeyPEM))
	case "delete-site":
		if strings.TrimSpace(req.Site) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 site 参数"})
			return
		}
		err = tlsutil.DeleteSite(dataDir, req.Site)
	case "download-ca":
		// 下载走 GET ?download=ca，POST 这里只做动作，不留后门。
		err = fmt.Errorf("下载根证书请用 GET /api/tls?download=ca")
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未知操作：" + req.Action})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	s.applyTLS() // 证书变了，让监听层按新指纹重绑
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok": true, "status": s.tlsStatus(),
	})
}

// applyTLS 通知监听层重新评估各站点的证书/端口。失败不阻塞保存 ——
// 证书已经写盘，错误会在 /api/sites 的状态里显示。
func (s *Server) applyTLS() {
	if s.Net != nil {
		_ = s.Net.Apply(s.Config.Get().Network)
	}
}

// 下载根证书走单独的 GET 参数：前端用 location.href 触发浏览器保存，
// 不需要在 JS 里接 base64。
func (s *Server) handleTLSDownload(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) || s.Config == nil {
		http.Error(w, "只允许本机下载", http.StatusForbidden)
		return
	}
	caPath, _ := tlsutil.Paths(s.dataRoot())
	b, err := os.ReadFile(caPath)
	if err != nil {
		http.Error(w, "还没有系统根证书："+err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="godb-root-ca.crt"`)
	_, _ = w.Write(b)
}

package config

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Site 是一个 HTTP 站点：一套脚本 + 一套静态资源 + 一个端口 + 一组能访问的库。
//
// 站点只有 HTTP 概念：PG 协议仍然是一个端口服务所有库（站点不等于安全隔离）。
type Site struct {
	// Name 同时是默认目录名（<数据目录>/web/<name>/），所以规则和库名一样严。
	Name string `json:"name"`
	// Dir 是可选的自定义内容目录（相对数据目录）。
	// 留空 = 默认的 web/<name>/；给了就用这个目录，站点改名时不再跟着搬。
	Dir  string `json:"dir,omitempty"`
	Port int    `json:"port"`
	// HTTPSPort 是这个站点的 HTTPS 监听端口；0 = 不启用（默认）。
	// 和 Port 是**两个独立端口**：HTTP 保持原样，HTTPS 另开一个，
	// 这样老书签不会突然失效，也能两个协议同时服务。
	// 地址沿用站点的 Remote（同一个站点对外/对内应该是一致的）。
	HTTPSPort int `json:"httpsPort,omitempty"`
	// CertSource 决定 HTTPS 用哪张证书：
	//   "" / "ca"     —— 系统根 CA 签发（默认，也是唯一能自动续期的一种）
	//   "custom"      —— 用户上传的证书/私钥，重建 CA 时不会动它
	CertSource string `json:"certSource,omitempty"`
	// Hosts 是签发给本站点证书的 SAN（域名或 IP）。留空时用 localhost + 回环地址，
	// 给局域网 / 公网访问的话必须在这里写上实际域名或 IP，否则浏览器会报证书不匹配。
	Hosts []string `json:"hosts,omitempty"`
	// DomainCerts 启用 SNI：给同一站点的不同域名各自指定一张证书。
	//   - 空（默认）—— 老行为：整站一张证书，hosts 全写进它的 SAN（兼容老配置）。
	//   - 非空      —— 每个域名一张独立证书，TLS 握手按 SNI 的 ServerName 选；
	//                 每项的 Host 必须在 Hosts 里，Source 决定 ca 签发还是 custom 上传。
	// 一个站点可以绑多个域名，而不同域名可能来自不同 CA（如一个自有证书、一个自签），
	// 一张证书装不下不同来源/不同信任链，所以按域名拆开。
	DomainCerts []DomainCert `json:"domainCerts,omitempty"`
	// ForceHTTPS 打开后，这个站点的 HTTP 端口会把 GET/HEAD 301 到 HTTPS 端口，
	// 并让 HTTPS 响应带 HSTS 头。**默认关**，原因有两个：
	//   - 本地开发常直接用 127.0.0.1:8080，一跳就变成自签证书页面，反而麻烦；
	//   - HSTS 会被浏览器记住，误开后想回 HTTP 要手工清，不能替用户做这个决定。
	// 只有 HTTPSPort > 0 时才有效（没开 HTTPS 就没什么可跳的）。
	ForceHTTPS bool `json:"forceHttps,omitempty"`
	// Remote 与 Network.HTTPRemote 同义：false 只听回环，true 听 0.0.0.0。
	Remote bool `json:"remote"`
	// Enabled 为空表示启用。指针对齐其他开关（JS.Enabled）的写法：
	// 文件里写没写、写了什么，能一眼看出来。
	Enabled *bool `json:"enabled,omitempty"`
	// DBs / DefaultDB 已废弃（v5 起库配置搬到各站点的 db.js）。
	// 保留字段只为读旧 config.json：Load 里迁完就清空，Save 不再写回。
	// 运行时一律以 db.js 为准，别在别处读这两个字段。
	DBs []string `json:"dbs,omitempty"`
	// DefaultDB 同上，迁移后恒为空。
	DefaultDB string `json:"defaultDB,omitempty"`
}

// DomainCert 是 SNI 模式下某一个域名的证书来源。
type DomainCert struct {
	Host   string `json:"host"`   // 域名或 IP，必须在站点的 Hosts 里
	Source string `json:"source"` // "ca"（系统根证书签发）| "custom"（自有证书上传）
}

// siteNameRe 和库名同一套规则：小写字母/数字/下划线，首字符不能是数字。
// 直接当目录名用，所以不能有别的字符（也挡住了 ../ 这类路径穿越）。
var siteNameRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// DefaultSiteName 是迁移后默认站点的名字。
const DefaultSiteName = "default"

// ConsoleSiteName 是承载控制台的专用站点名。v5 起控制台从 default 里拆出来，
// 它跟 network.httpPort 走（默认 18000），站点管理 UI 里不显示 —— 用户看到的
// 站点从 18001 起排。它不能删、不能停、不能改名，default 也不能再被设为主站。
const ConsoleSiteName = "console"

// EnabledOn 表示这个站点是否该在跑。
func (s Site) EnabledOn() bool { return s.Enabled == nil || *s.Enabled }

// Addr 返回 HTTP 监听地址。
func (s Site) Addr() string { return listenAddr(s.Port, s.Remote) }

// HTTPSAddr 返回 HTTPS 监听地址；没配端口时返回空串。
func (s Site) HTTPSAddr() string {
	if s.HTTPSPort <= 0 {
		return ""
	}
	return listenAddr(s.HTTPSPort, s.Remote)
}

// OnHTTPS 报告这个站点是否启用了 HTTPS。
func (s Site) OnHTTPS() bool { return s.HTTPSPort > 0 }

// ForceHTTPSOn 报告是否要把 HTTP 请求跳去 HTTPS：既得打开开关，也得真开着 HTTPS 端口。
func (s Site) ForceHTTPSOn() bool { return s.ForceHTTPS && s.OnHTTPS() }

// UseCA 报告证书是否由系统根 CA 签发（空值按 CA 处理）。
func (s Site) UseCA() bool { return s.CertSource == "" || s.CertSource == "ca" }

// SNIOn 报告这个站点是否启用"每域名一张证书"（TLS 按 ServerName 选证书）。
// 空 DomainCerts = 老行为：整站一张证书。
func (s Site) SNIOn() bool { return len(s.DomainCerts) > 0 }

// Root 返回这个站点的内容根目录（脚本 + wwwroot 都在这里面）。
// 自定义目录只能是数据目录下面的相对路径，校验在 validateSites 里做。
func (s Site) Root(dataDir string) string {
	if d := strings.TrimSpace(strings.ReplaceAll(s.Dir, "\\", "/")); d != "" && d != "." {
		return filepath.Join(dataDir, filepath.FromSlash(d))
	}
	return SiteRoot(dataDir, s.Name)
}

// SiteRoot 是默认布局：<数据目录>/web/<站点名>/。
// 留在 config 包里，web 和 gojs 都能用同一份定义，不各写一遍。
func SiteRoot(dataDir, site string) string {
	if site == "" {
		site = DefaultSiteName
	}
	return filepath.Join(dataDir, "web", site)
}

// AllowsDB 判断这个站点能不能访问某个库（大小写不敏感）。
func (s Site) AllowsDB(name string) bool {
	if len(s.DBs) == 0 {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(name))
	for _, d := range s.DBs {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "*" || d == low {
			return true
		}
	}
	return false
}

// AllDBs 表示不限库。
func (s Site) AllDBs() bool {
	if len(s.DBs) == 0 {
		return true
	}
	for _, d := range s.DBs {
		if strings.TrimSpace(d) == "*" {
			return true
		}
	}
	return false
}

// Main 返回主站点（控制台所在的那个）。
//
// 主站点名找不到时退回第一个 —— 配置写错的情况下，服务仍然要能起来，
// 只是控制台开在一个意料之外的站点上（Validate 会先把这种配置拦住）。
func (c *Config) Main() Site {
	if s, ok := c.SiteByName(c.MainSite); ok {
		return s
	}
	if len(c.Sites) > 0 {
		return c.Sites[0]
	}
	return Site{Name: DefaultSiteName, Port: c.Network.HTTPPort, Remote: c.Network.HTTPRemote}
}

// SiteByName 按名字找站点（大小写不敏感）。
func (c *Config) SiteByName(name string) (Site, bool) {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, s := range c.Sites {
		if strings.ToLower(s.Name) == low {
			return s, true
		}
	}
	return Site{}, false
}

// EnabledSites 返回需要监听的站点，按名字排序（启动顺序稳定，日志好读）。
func (c *Config) EnabledSites() []Site {
	out := make([]Site, 0, len(c.Sites))
	for _, s := range c.Sites {
		if s.EnabledOn() {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// normalizeSites 把"没有 sites 的旧配置"派生成单站点，并补齐默认值。
//
// 老配置文件里只有 network.httpPort / httpRemote —— 直接派生成名为 default 的
// 一个站点，升级后行为完全不变（端口、监听范围都一样）。
func (c *Config) normalizeSites() {
	if len(c.Sites) == 0 {
		c.Sites = []Site{{
			Name:   DefaultSiteName,
			Port:   c.Network.HTTPPort,
			Remote: c.Network.HTTPRemote,
		}}
	}
	for i := range c.Sites {
		s := &c.Sites[i]
		s.Name = strings.ToLower(strings.TrimSpace(s.Name))
		if s.Enabled == nil {
			s.Enabled = Bool(true)
		}
		// 证书来源空 = 系统根 CA：让配置文件里能看到实际生效的值，
		// 免得 "没写" 和 "写了 ca" 在文件里长得一样、却要猜语义。
		if s.OnHTTPS() {
			s.CertSource = strings.ToLower(strings.TrimSpace(s.CertSource))
			if s.CertSource == "" {
				s.CertSource = "ca"
			}
		} else {
			// 关掉 HTTPS 时把纯 HTTPS 字段清掉：留着就是"配置里开着、实际不生效"
			// 的死配置，下次重新开启还会拿旧证书 surprises 用户。
			// **Hosts 不清** —— 它现在一字段两用：既是证书 SAN，也是
			// 主站点端口上按 Host 头分流的依据（不开 HTTPS 也要能分流）。
			s.HTTPSPort = 0
			s.CertSource = ""
			s.DomainCerts = nil // SNI 证书是纯 HTTPS 字段，跟着一起清
		}
		// hosts 去空白、去重、转小写，和 HTTPS 开关无关（分流也要用）。
		// 签发证书时这份名单当 SAN，Host 分流时当匹配键，两边口径必须一致。
		hosts := make([]string, 0, len(s.Hosts))
		seen := map[string]bool{}
		for _, h := range s.Hosts {
			h = strings.ToLower(strings.TrimSpace(h))
			if h == "" || seen[h] {
				continue
			}
			seen[h] = true
			hosts = append(hosts, h)
		}
		s.Hosts = hosts
		// DomainCerts 同样归一化：小写、去重、source 空按 ca。
		// host 不在 Hosts 里的条目丢弃（它的证书没地方挂，留着是死配置）。
		if len(s.DomainCerts) > 0 {
			dcs := make([]DomainCert, 0, len(s.DomainCerts))
			dcSeen := map[string]bool{}
			hostSet := map[string]bool{}
			for _, h := range hosts {
				hostSet[h] = true
			}
			for _, dc := range s.DomainCerts {
				h := strings.ToLower(strings.TrimSpace(dc.Host))
				if h == "" || dcSeen[h] || !hostSet[h] {
					continue
				}
				src := strings.ToLower(strings.TrimSpace(dc.Source))
				if src == "" {
					src = "ca"
				}
				dcSeen[h] = true
				dcs = append(dcs, DomainCert{Host: h, Source: src})
			}
			s.DomainCerts = dcs
		}
	}
	if strings.TrimSpace(c.MainSite) == "" {
		c.MainSite = DefaultSiteName
		if _, ok := c.SiteByName(DefaultSiteName); !ok {
			c.MainSite = c.Sites[0].Name
		}
	}
	c.MainSite = strings.ToLower(strings.TrimSpace(c.MainSite))

	// 主站点的端口/监听范围仍然以 network 为准：设置页、命令行 -http、
	// 老配置文件动的都是那两个字段。sites 里主站点这两个值由它派生，
	// 副站点才真正"自己带端口"。
	for i := range c.Sites {
		if strings.EqualFold(c.Sites[i].Name, c.MainSite) {
			c.Sites[i].Port = c.Network.HTTPPort
			c.Sites[i].Remote = c.Network.HTTPRemote
		}
	}
}

// validateSites 检查站点配置。错误信息都写成"给用户看的一句话"。
func (c *Config) validateSites() error {
	if len(c.Sites) == 0 {
		// 没归一化过的配置（老文件、测试里手搓的）不做站点校验：
		// Normalize 会派生默认站点，Validate 不该替它做这件事。
		return nil
	}
	byPort := map[int]string{}
	byName := map[string]bool{}
	byDir := map[string]string{}
	// host 分流：同一个 Host 配到两个站点就没法判归谁，直接拦住。
	byHost := map[string]string{}
	// HTTPS 端口单独占一套：HTTP 和 HTTPS 是两个 listener，端口已经很少，
	// 撞上之后先绑的那个赢，另一个静默失败最难排查。
	byHTTPSPort := map[int]string{}
	for _, s := range c.Sites {
		if !siteNameRe.MatchString(s.Name) {
			return fmt.Errorf("站点名只能用小写字母、数字、下划线，且不能以数字开头：%q", s.Name)
		}
		if byName[s.Name] {
			return fmt.Errorf("站点名重复：%s", s.Name)
		}
		byName[s.Name] = true

		// hosts 现在一字段两用（证书 SAN + Host 分流），合法性校验不挂在 HTTPS 开关下。
		hostSet := map[string]bool{}
		for _, h := range s.Hosts {
			if strings.ContainsAny(h, " \t\r\n/\\") {
				return fmt.Errorf("站点 %s 的域名 %q 不合法（不能含空白或路径分隔符）", s.Name, h)
			}
			if other, dup := byHost[h]; dup {
				return fmt.Errorf("域名 %s 同时配在站点 %s 和 %s 上：一个 Host 只能归一个站点", h, other, s.Name)
			}
			byHost[h] = s.Name
			hostSet[h] = true
		}
		// SNI 域名证书：host 必须在本站点的 hosts 里，source 只能是 ca/custom。
		domainSeen := map[string]bool{}
		for _, dc := range s.DomainCerts {
			if !hostSet[dc.Host] {
				return fmt.Errorf("站点 %s 的域名证书 %q 不在它的域名列表里", s.Name, dc.Host)
			}
			if domainSeen[dc.Host] {
				return fmt.Errorf("站点 %s 的域名 %q 配了多张证书", s.Name, dc.Host)
			}
			domainSeen[dc.Host] = true
			if dc.Source != "ca" && dc.Source != "custom" {
				return fmt.Errorf("站点 %s 的域名 %s 证书来源只能是 ca 或 custom，当前是 %q",
					s.Name, dc.Host, dc.Source)
			}
		}

		if err := checkSiteDir(s.Dir); err != nil {
			return fmt.Errorf("站点 %s 的内容目录：%w", s.Name, err)
		}
		dk := siteDirKey(s.Name, s.Dir)
		if other, dup := byDir[dk]; dup {
			return fmt.Errorf("站点 %s 和 %s 用了同一个内容目录 %s", other, s.Name, dk)
		}
		byDir[dk] = s.Name

		if err := checkPort("站点 "+s.Name+" 的端口", s.Port); err != nil {
			return err
		}
		if other, dup := byPort[s.Port]; dup {
			return fmt.Errorf("站点 %s 和 %s 用了同一个端口 %d", other, s.Name, s.Port)
		}
		byPort[s.Port] = s.Name

		if c.Network.PGEnabled && c.Network.PGPort == s.Port {
			// 主站点沿用老说法：老用户看到的报错不该因为这次改动而变。
			if strings.EqualFold(s.Name, c.MainSite) {
				return fmt.Errorf("PostgreSQL 端口不能和 HTTP 端口相同（都是 %d）", s.Port)
			}
			return fmt.Errorf("站点 %s 的端口不能和 PostgreSQL 端口相同（都是 %d）", s.Name, s.Port)
		}

		if s.OnHTTPS() {
			p := s.HTTPSPort
			if err := checkPort("站点 "+s.Name+" 的 HTTPS 端口", p); err != nil {
				return err
			}
			if p == s.Port {
				return fmt.Errorf("站点 %s 的 HTTPS 端口 %d 和它自己的 HTTP 端口相同", s.Name, p)
			}
			if other, dup := byHTTPSPort[p]; dup {
				return fmt.Errorf("站点 %s 和 %s 用了同一个 HTTPS 端口 %d", other, s.Name, p)
			}
			byHTTPSPort[p] = s.Name
			if c.Network.PGEnabled && c.Network.PGPort == p {
				return fmt.Errorf("站点 %s 的 HTTPS 端口不能和 PostgreSQL 端口相同（都是 %d）", s.Name, p)
			}
			if s.CertSource != "ca" && s.CertSource != "custom" {
				return fmt.Errorf("站点 %s 的证书来源只能是 ca（系统根证书签发）或 custom（自有证书），当前是 %q",
					s.Name, s.CertSource)
			}
		}
		// 库配置（dbs/defaultDB）已从 config.json 搬到各站点的 db.js，
		// 校验由 SiteDBCfg.Validate 在迁移/加载时做，这里不再看老字段。
		// 对外监听必须先有密码：副站点没有控制台，但它照样能跑脚本，
		// 一个 /app/* 接口就够读写整个库了。
		if s.Remote && !c.Auth.RequirePassword {
			return fmt.Errorf("站点 %s 要对外监听，先设置控制台密码（否则局域网里任何人都能访问它的接口）", s.Name)
		}
	}
	// HTTPS 端口和任意站点的 HTTP 端口也不能撞（两个站点交叉占位的情况、
	// 以及"后面的站点 HTTP 端口 = 前面站点的 HTTPS 端口"都得拦住）。
	for p, name := range byHTTPSPort {
		if other, dup := byPort[p]; dup {
			return fmt.Errorf("HTTPS 端口 %d（站点 %s）和 HTTP 端口冲突（站点 %s）", p, name, other)
		}
	}
	if _, ok := c.SiteByName(c.MainSite); !ok {
		return fmt.Errorf("mainSite %q 不在 sites 里", c.MainSite)
	}
	return nil
}

// checkSiteDir 只收数据目录内的相对路径：绝对路径和 .. 都不许，
// 否则一个站点设置页就能让服务读写数据目录之外的文件。
func checkSiteDir(dir string) error {
	d := strings.TrimSpace(strings.ReplaceAll(dir, "\\", "/"))
	if d == "" || d == "." {
		return nil
	}
	if strings.HasPrefix(d, "/") || (len(d) >= 2 && d[1] == ':') {
		return fmt.Errorf("要写相对数据目录的路径（如 sites/blog），不能是绝对路径")
	}
	clean := filepath.ToSlash(filepath.Clean(d))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("不能跳出数据目录（..）")
	}
	return nil
}

// siteDirKey 用于查重：空目录归一到默认布局 web/<name>。
func siteDirKey(name, dir string) string {
	d := strings.TrimSpace(strings.ReplaceAll(dir, "\\", "/"))
	if d == "" || d == "." {
		return "web/" + name
	}
	return strings.TrimSuffix(filepath.ToSlash(filepath.Clean(d)), "/")
}

// dbNameOK 与 db 包里的库名规则一致（这里单独写一份，免得 config 依赖 db）。
func dbNameOK(name string) bool {
	if name == "" || len(name) > 63 {
		return false
	}
	if name[0] >= '0' && name[0] <= '9' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		return false
	}
	return true
}

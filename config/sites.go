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
	// Remote 与 Network.HTTPRemote 同义：false 只听回环，true 听 0.0.0.0。
	Remote bool `json:"remote"`
	// Enabled 为空表示启用。指针对齐其他开关（JS.Enabled）的写法：
	// 文件里写没写、写了什么，能一眼看出来。
	Enabled *bool `json:"enabled,omitempty"`
	// DBs 是允许访问的库；空或 ["*"] 表示全部。
	DBs []string `json:"dbs,omitempty"`
	// DefaultDB 是没带 ?db= 时用的库；空表示全局默认库。
	DefaultDB string `json:"defaultDB,omitempty"`
}

// siteNameRe 和库名同一套规则：小写字母/数字/下划线，首字符不能是数字。
// 直接当目录名用，所以不能有别的字符（也挡住了 ../ 这类路径穿越）。
var siteNameRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// DefaultSiteName 是迁移后默认站点的名字。
const DefaultSiteName = "default"

// EnabledOn 表示这个站点是否该在跑。
func (s Site) EnabledOn() bool { return s.Enabled == nil || *s.Enabled }

// Addr 返回监听地址。
func (s Site) Addr() string { return listenAddr(s.Port, s.Remote) }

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
		if len(s.DBs) == 0 {
			s.DBs = []string{"*"}
		}
		if s.Enabled == nil {
			s.Enabled = Bool(true)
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
	for _, s := range c.Sites {
		if !siteNameRe.MatchString(s.Name) {
			return fmt.Errorf("站点名只能用小写字母、数字、下划线，且不能以数字开头：%q", s.Name)
		}
		if byName[s.Name] {
			return fmt.Errorf("站点名重复：%s", s.Name)
		}
		byName[s.Name] = true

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
		for _, d := range s.DBs {
			d = strings.ToLower(strings.TrimSpace(d))
			if d == "" {
				return fmt.Errorf("站点 %s 的 dbs 里有空名字", s.Name)
			}
			if d != "*" && !dbNameOK(d) {
				return fmt.Errorf("站点 %s 的 dbs 里有非法库名：%q", s.Name, d)
			}
		}
		if s.DefaultDB != "" && !s.AllowsDB(s.DefaultDB) {
			return fmt.Errorf("站点 %s 的 defaultDB %q 不在允许列表 %v 里", s.Name, s.DefaultDB, s.DBs)
		}
		// 对外监听必须先有密码：副站点没有控制台，但它照样能跑脚本，
		// 一个 /app/* 接口就够读写整个库了。
		if s.Remote && !c.Auth.RequirePassword {
			return fmt.Errorf("站点 %s 要对外监听，先设置控制台密码（否则局域网里任何人都能访问它的接口）", s.Name)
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

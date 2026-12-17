package config

import (
	"strings"
	"testing"
)

// 老配置（没有 sites）要派生成单个 default 站点，端口与监听范围不变。
func TestNormalizeSitesFromLegacy(t *testing.T) {
	c := Default()
	c.Sites = nil
	c.MainSite = ""
	c.Network.HTTPPort = 9099
	c.Network.HTTPRemote = true
	c.Auth.RequirePassword = true // 对外监听要求有密码（既有规则）
	h, err := HashPassword("pw")
	if err != nil {
		t.Fatal(err)
	}
	c.Auth.PasswordHash = h
	c.Normalize()

	if len(c.Sites) != 1 {
		t.Fatalf("应当派生出 1 个站点，得到 %d", len(c.Sites))
	}
	s := c.Sites[0]
	if s.Name != DefaultSiteName || s.Port != 9099 || !s.Remote {
		t.Errorf("派生结果不对：%+v", s)
	}
	if c.MainSite != DefaultSiteName {
		t.Errorf("mainSite = %q", c.MainSite)
	}
	if !s.EnabledOn() || !s.AllowsDB("anything") {
		t.Errorf("默认站点应当启用且不限库：%+v", s)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("默认配置应当合法：%v", err)
	}
}

func TestSitesValidation(t *testing.T) {
	base := func() Config {
		c := Default()
		c.Sites = []Site{
			{Name: "default", Port: 8080},
			{Name: "blog", Port: 8081, DBs: []string{"blog"}, DefaultDB: "blog"},
		}
		c.MainSite = "default"
		return c
	}

	cases := []struct {
		name string
		edit func(*Config)
		want string
	}{
		{"端口重复", func(c *Config) { c.Sites[1].Port = 8080 }, "同一个端口"},
		{"站点名非法", func(c *Config) { c.Sites[1].Name = "Blog-1" }, "站点名只能用"},
		{"站点名重复", func(c *Config) { c.Sites[1].Name = "default" }, "站点名重复"},
		{"和 PG 端口冲突", func(c *Config) { c.Sites[1].Port = c.Network.PGPort }, "PostgreSQL 端口"},
		// dbs/defaultDB 的校验已随配置搬到 db.js（见 sitedb_test.go），
		// 这里不再拿 Site 的老字段测 Config.Validate。
		{"mainSite 不存在", func(c *Config) { c.MainSite = "nope" }, "不在 sites 里"},
	}
	for _, c := range cases {
		cfg := base()
		c.edit(&cfg)
		err := cfg.Validate()
		if err == nil {
			t.Errorf("%s：应当报错", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：报错里没有 %q：%v", c.name, c.want, err)
		}
	}
}

// 允许列表：* / 空 / 具体名单；大小写不敏感。
func TestSiteAllowsDB(t *testing.T) {
	all := Site{Name: "a"}
	if !all.AllowsDB("anything") || !all.AllDBs() {
		t.Error("空列表应当表示全部库")
	}
	star := Site{DBs: []string{"*"}}
	if !star.AllowsDB("x") || !star.AllDBs() {
		t.Error("* 应当表示全部库")
	}
	one := Site{DBs: []string{"Blog"}}
	if !one.AllowsDB("blog") || one.AllowsDB("shop") {
		t.Errorf("名单匹配不对：%+v", one)
	}
}

// SNI：归一化清洗 + 校验。
func TestDomainCertsNormalizeValidate(t *testing.T) {
	c := Default()
	c.Sites = []Site{{
		Name: "default", Port: 18001, HTTPSPort: 18443,
		Hosts: []string{"A.Example.com", "b.example.com", " a.example.com "},
		DomainCerts: []DomainCert{
			{Host: "A.EXAMPLE.COM", Source: ""},
			{Host: "b.example.com", Source: "custom"},
			{Host: "not-in-hosts.example.com", Source: "ca"}, // 不在 hosts：应丢弃
		},
	}}
	c.MainSite = "console"
	c.Sites = append(c.Sites, Site{Name: "console", Port: c.Network.HTTPPort})
	c.Normalize()

	s, _ := c.SiteByName("default")
	if len(s.DomainCerts) != 2 {
		t.Fatalf("应保留 2 条域名证书（不在 hosts 的丢掉），得到 %+v", s.DomainCerts)
	}
	if s.DomainCerts[0].Host != "a.example.com" || s.DomainCerts[0].Source != "ca" {
		t.Errorf("第一条归一化不对：%+v", s.DomainCerts[0])
	}
	if s.DomainCerts[1].Source != "custom" {
		t.Errorf("第二条来源不对：%+v", s.DomainCerts[1])
	}
	if !s.SNIOn() {
		t.Error("有域名证书时 SNIOn 应为真")
	}
	if err := c.Validate(); err != nil {
		t.Errorf("合法 SNI 配置应通过校验：%v", err)
	}

	// 非法来源要被拦
	c2 := c
	c2.Sites = append([]Site(nil), c.Sites...)
	c2.Sites[0].DomainCerts = []DomainCert{{Host: "a.example.com", Source: "bogus"}}
	if err := c2.Validate(); err == nil || !strings.Contains(err.Error(), "ca 或 custom") {
		t.Errorf("非法证书来源应报错：%v", err)
	}
	// host 不在 hosts 要被拦（直接构造、不归一化）
	c3 := c
	c3.Sites = append([]Site(nil), c.Sites...)
	c3.Sites[0].DomainCerts = []DomainCert{{Host: "ghost.example.com", Source: "ca"}}
	if err := c3.Validate(); err == nil || !strings.Contains(err.Error(), "不在它的域名列表") {
		t.Errorf("域名不在列表应报错：%v", err)
	}
	// 关掉 HTTPS 时 DomainCerts 要清空
	c4 := c
	c4.Sites = append([]Site(nil), c.Sites...)
	c4.Sites[0].HTTPSPort = 0
	c4.Normalize()
	s4, _ := c4.SiteByName("default")
	if len(s4.DomainCerts) != 0 {
		t.Errorf("关 HTTPS 应清掉域名证书：%+v", s4.DomainCerts)
	}
}

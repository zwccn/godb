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
		{"defaultDB 越界", func(c *Config) { c.Sites[1].DefaultDB = "shop" }, "不在允许列表"},
		{"库名非法", func(c *Config) { c.Sites[1].DBs = []string{"Bad Name"} }, "非法库名"},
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

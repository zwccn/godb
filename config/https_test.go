package config

import "testing"

func TestHTTPSValidation(t *testing.T) {
	newCfg := func() Config {
		c := Default()
		c.Sites = []Site{
			{Name: "default", Port: 8080},
			{Name: "blog", Port: 8081},
		}
		c.MainSite = "default"
		return c
	}
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{
			name: "正常启用 HTTPS",
			mutate: func(c *Config) {
				c.Sites[0].HTTPSPort = 8443
				c.Sites[0].Hosts = []string{"localhost", "127.0.0.1"}
			},
		},
		{
			name: "HTTPS 端口和自己的 HTTP 相同",
			mutate: func(c *Config) { c.Sites[0].HTTPSPort = 8080 },
			wantErr: true,
		},
		{
			name: "HTTPS 端口和别的站点 HTTP 相同",
			mutate: func(c *Config) { c.Sites[0].HTTPSPort = 8081 },
			wantErr: true,
		},
		{
			name: "HTTPS 端口和 PG 相同",
			mutate: func(c *Config) { c.Sites[0].HTTPSPort = c.Network.PGPort },
			wantErr: true,
		},
		{
			name: "两个站点 HTTPS 端口相同",
			mutate: func(c *Config) {
				c.Sites[0].HTTPSPort = 8443
				c.Sites[1].HTTPSPort = 8443
			},
			wantErr: true,
		},
		{
			name: "后面站点的 HTTP 撞前面站点的 HTTPS",
			mutate: func(c *Config) {
				c.Sites[0].HTTPSPort = 8082
				c.Sites[1].Port = 8082
			},
			wantErr: true,
		},
		{
			name: "非法证书来源",
			mutate: func(c *Config) {
				c.Sites[0].HTTPSPort = 8443
				c.Sites[0].CertSource = "magic"
			},
			wantErr: true,
		},
		{
			name: "hosts 带路径分隔符",
			mutate: func(c *Config) {
				c.Sites[0].HTTPSPort = 8443
				c.Sites[0].Hosts = []string{"a/b"}
			},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newCfg()
			tc.mutate(&c)
			c.Normalize()
			err := c.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() = %v，wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestHTTPSNormalize(t *testing.T) {
	c := Default()
	c.Normalize() // 老配置没有 sites，Normalize 会派生默认站点
	c.Sites[0].HTTPSPort = 8443
	c.Sites[0].Hosts = []string{" A.COM ", "a.com", "", "127.0.0.1"}
	c.Normalize()
	s := c.Sites[0]
	if s.CertSource != "ca" {
		t.Errorf("默认证书来源应为 ca，实际 %q", s.CertSource)
	}
	if len(s.Hosts) != 2 || s.Hosts[0] != "a.com" || s.Hosts[1] != "127.0.0.1" {
		t.Errorf("hosts 去重/小写失败：%#v", s.Hosts)
	}
	if s.HTTPSAddr() == "" || !s.OnHTTPS() || !s.UseCA() {
		t.Errorf("HTTPS 辅助方法不对：%+v", s)
	}

	// 关掉 HTTPS 后，纯 HTTPS 字段要清干净；Hosts 一字段两用（证书 SAN + Host
	// 分流），关 HTTPS 也要保留，否则不开 HTTPS 的站点就没法按域名分流了。
	c.Sites[0].HTTPSPort = 0
	c.Normalize()
	if c.Sites[0].CertSource != "" {
		t.Errorf("关闭 HTTPS 后 certSource 应清空：%+v", c.Sites[0])
	}
	if len(c.Sites[0].Hosts) != 2 || c.Sites[0].Hosts[0] != "a.com" {
		t.Errorf("关闭 HTTPS 后 Hosts 应保留（Host 分流要用）：%+v", c.Sites[0].Hosts)
	}
}

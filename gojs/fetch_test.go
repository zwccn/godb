package gojs

import (
	"net"
	"testing"
	"time"
)

// SSRF 的第一道门：内网地址默认必须拒。漏掉任何一类都等于没挡。
func TestFetchPolicyAllowIP(t *testing.T) {
	p := NewFetchPolicy(nil, 0, 0)

	deny := []string{
		"127.0.0.1",       // 回环
		"127.1.2.3",       // 整个 127/8 都是回环
		"::1",             // IPv6 回环
		"10.1.2.3",        // 私有
		"172.16.0.1",      // 私有
		"172.31.255.255",  // 私有上界
		"192.168.1.1",     // 私有
		"169.254.169.254", // 链路本地（云上的 metadata 服务就在这）
		"0.0.0.0",         // 未指定
		"100.64.0.1",      // 运营商级 NAT
		"224.0.0.1",       // 组播
		"fc00::1",         // IPv6 唯一本地
		"fe80::1",         // IPv6 链路本地
	}
	for _, s := range deny {
		ip := net.ParseIP(s)
		if ip == nil {
			t.Fatalf("%s 不是合法地址", s)
		}
		if p.allowIP(ip) {
			t.Errorf("%s 应该被拒", s)
		}
	}

	allow := []string{"1.1.1.1", "8.8.8.8", "172.32.0.1", "11.0.0.1", "2606:4700::1111"}
	for _, s := range allow {
		if !p.allowIP(net.ParseIP(s)) {
			t.Errorf("%s 是公网地址，应该放行", s)
		}
	}
}

// 白名单三种写法都要生效：单个 IP、CIDR、主机名
func TestFetchPolicyWhitelist(t *testing.T) {
	p := NewFetchPolicy([]string{"10.0.0.5", "192.168.1.0/24", "API.Internal"}, 0, 0)

	if !p.allowIP(net.ParseIP("10.0.0.5")) {
		t.Error("白名单里的单个 IP 应该放行")
	}
	if p.allowIP(net.ParseIP("10.0.0.6")) {
		t.Error("同网段但没点名的地址不该放行")
	}
	if !p.allowIP(net.ParseIP("192.168.1.77")) {
		t.Error("CIDR 内的地址应该放行")
	}
	if !p.allowHost("api.internal") {
		t.Error("白名单主机名应该整条放行（大小写不敏感）")
	}
	if p.allowHost("api.internal.evil.com") {
		t.Error("主机名是精确匹配，不能被后缀骗过")
	}

	// 写错的条目不能悄悄吞掉：要能被宿主报给用户
	bad := NewFetchPolicy([]string{"192.168.0.0/33", "has space"}, 0, 0)
	if len(bad.Bad()) != 2 {
		t.Errorf("解析失败的条目应被记录，实际 %v", bad.Bad())
	}
}

func TestFetchPolicyDefaults(t *testing.T) {
	p := NewFetchPolicy(nil, 0, 0)
	if p.MaxBytes != 1<<20 {
		t.Errorf("默认响应上限应为 1MB，实际 %d", p.MaxBytes)
	}
	if p.Timeout != 3*time.Second {
		t.Errorf("默认超时应为 3s，实际 %v", p.Timeout)
	}
}

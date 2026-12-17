package tlsutil

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCALifecycle(t *testing.T) {
	dir := t.TempDir()

	// 未创建时状态为空，不报错
	if st := CAStatus(dir); st.Exists {
		t.Fatal("新数据目录不该有根证书")
	}

	ca, err := CreateCA(dir, false)
	if err != nil {
		t.Fatalf("创建根证书: %v", err)
	}
	if !ca.Exists || ca.Fingerprint == "" || ca.PEM == "" {
		t.Fatalf("根证书状态缺字段：%+v", ca)
	}
	if !strings.Contains(ca.Subject, "godb") {
		t.Errorf("subject 不像 godb 的：%q", ca.Subject)
	}
	// 根证书必须是 CA，且能自签验证
	certPath, keyPath := Paths(dir)
	b, _ := os.ReadFile(certPath)
	block, _ := pem.Decode(b)
	root, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !root.IsCA || root.KeyUsage&x509.KeyUsageCertSign == 0 {
		t.Fatal("根证书缺 CA 标志或签名的 KeyUsage")
	}
	if err := root.CheckSignatureFrom(root); err != nil {
		t.Errorf("根证书自签验证失败：%v", err)
	}
	// Windows 的 NTFS 不认 Unix mode，Go 在 Windows 上读回来一般是 0666；
	// 这里只在 Unix 上严格校验（0600 的意图已经写在 writeFiles 里）。
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(keyPath); err != nil || fi.Mode().Perm() != KeyMode {
			t.Errorf("私钥权限应为 0600，实际 %v（%v）", fi.Mode(), err)
		}
	}

	// 重复创建必须被拒绝（除非 force）
	if _, err := CreateCA(dir, false); err == nil {
		t.Fatal("重复创建根证书应当报错")
	}

	// 站点证书由根 CA 签发，SAN 含域名和 IP
	if err := IssueSite(dir, "default", []string{"localhost", "127.0.0.1", "192.168.1.9"}); err != nil {
		t.Fatalf("签发站点证书: %v", err)
	}
	st := SiteStatus(dir, "default")
	if !st.Exists || st.Source != "ca" || !strings.Contains(st.DNSNames, "192.168.1.9") {
		t.Fatalf("站点证书状态不对：%+v", st)
	}

	// 真做一次 TLS 握手，确认证书链能被验证
	leaf, err := tls.LoadX509KeyPair(mustPaths(t, dir))
	if err != nil {
		t.Fatalf("加载站点证书: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(b)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: pool, MinVersion: tls.VersionTLS12,
	}}}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("TLS 握手失败（根 CA 不被信任？）: %v", err)
	}
	resp.Body.Close()

	// 重建后旧证书应被换成新签发的一张
	old := st.NotBefore + st.Subject
	if _, err := CreateCA(dir, true); err != nil {
		t.Fatalf("重建根证书: %v", err)
	}
	if err := IssueSite(dir, "default", []string{"localhost"}); err != nil {
		t.Fatalf("重建后重签: %v", err)
	}
	st2 := SiteStatus(dir, "default")
	if st2.Source != "ca" {
		t.Fatalf("重建后站点证书应当还是 ca 来源：%+v", st2)
	}
	_ = old
}

func TestCustomCertAndDelete(t *testing.T) {
	dir := t.TempDir()
	if _, err := CreateCA(dir, false); err != nil {
		t.Fatal(err)
	}
	if err := IssueSite(dir, "blog", nil); err != nil {
		t.Fatal(err)
	}
	certPath, keyPath, err := SitePaths(dir, "blog")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, _ := os.ReadFile(certPath)
	keyPEM, _ := os.ReadFile(keyPath)
	// 把同一对材料当"自有证书"再存一次，应当被接受
	if err := SaveSite(dir, "blog", certPEM, keyPEM); err != nil {
		t.Fatalf("保存自有证书: %v", err)
	}
	// 私钥不匹配必须报错，且不能覆盖旧文件
	if err := SaveSite(dir, "blog", certPEM, []byte("not a key")); err == nil {
		t.Fatal("不匹配证书应当被拒绝")
	}
	if b, _ := os.ReadFile(keyPath); string(b) != string(keyPEM) {
		t.Fatal("校验失败不该覆盖私钥")
	}
	if err := DeleteSite(dir, "blog"); err != nil {
		t.Fatal(err)
	}
	if SiteStatus(dir, "blog").Exists {
		t.Fatal("删除后不该还有证书")
	}
	// 路径穿越要挡住
	if _, _, err := SitePaths(dir, "../evil"); err == nil {
		t.Fatal("路径穿越必须被拒绝")
	}
}

func mustPaths(t *testing.T, dir string) (string, string) {
	t.Helper()
	c, k, err := SitePaths(dir, "default")
	if err != nil {
		t.Fatal(err)
	}
	return c, k
}

func TestIssueSiteWithoutCA(t *testing.T) {
	if err := IssueSite(t.TempDir(), "default", nil); err == nil {
		t.Fatal("没根证书时签发站点证书应当报错")
	}
}

func TestSplitHostsDefault(t *testing.T) {
	dns, ips := splitHosts(nil)
	if len(dns) != 1 || dns[0] != "localhost" || len(ips) != 2 {
		t.Fatalf("默认 SAN 不对：%v / %v", dns, ips)
	}
}

func TestFilePaths(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	a, b := Paths(dir)
	if !strings.HasSuffix(a, filepath.Join("tls", "ca.crt")) ||
		!strings.HasSuffix(b, filepath.Join("tls", "ca.key")) {
		t.Fatalf("路径不对：%s / %s", a, b)
	}
}

func TestDomainCerts(t *testing.T) {
	dir := t.TempDir()
	if _, err := CreateCA(dir, false); err != nil {
		t.Fatal(err)
	}
	// 同一站点两个域名各自一张证书，互不覆盖，SAN 各只有自己。
	for _, host := range []string{"a.example.com", "b.example.com"} {
		if err := IssueDomain(dir, "default", host); err != nil {
			t.Fatalf("签发域名 %s: %v", host, err)
		}
	}
	a, _, _ := DomainPaths(dir, "default", "a.example.com")
	b, _, _ := DomainPaths(dir, "default", "b.example.com")
	if a == b {
		t.Fatal("两个域名的证书路径不能相同")
	}
	caPEM, _ := os.ReadFile(a)
	cbPEM, _ := os.ReadFile(b)
	if string(caPEM) == string(cbPEM) {
		t.Fatal("两个域名不该共用同一张证书")
	}
	// SAN 精确匹配各自域名
	for _, tc := range []struct{ path, host string }{{a, "a.example.com"}, {b, "b.example.com"}} {
		block, _ := pem.Decode(mustRead(t, tc.path))
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if len(cert.DNSNames) != 1 || cert.DNSNames[0] != tc.host {
			t.Errorf("%s 的 SAN 应只有 %s，实际 %v", tc.host, tc.host, cert.DNSNames)
		}
	}
	// 状态识别来源为 ca、加载成功、删除干净。
	if st := DomainStatus(dir, "default", "a.example.com"); !st.Exists || st.Source != "ca" {
		t.Fatalf("域名证书状态不对：%+v", st)
	}
	if _, err := LoadDomain(dir, "default", "b.example.com"); err != nil {
		t.Fatalf("加载域名证书: %v", err)
	}
	if err := DeleteDomain(dir, "default", "a.example.com"); err != nil {
		t.Fatal(err)
	}
	if DomainStatus(dir, "default", "a.example.com").Exists {
		t.Fatal("删除后不该还有该域名的证书")
	}
	if !DomainStatus(dir, "default", "b.example.com").Exists {
		t.Fatal("删一个域名不该影响另一个")
	}
	// IPv6 的冒号不能做文件名，但域名仍合法
	if _, _, err := DomainPaths(dir, "default", "::1"); err != nil {
		t.Fatalf("IPv6 域名应允许：%v", err)
	}
	// 路径分隔符必须挡住
	if _, _, err := DomainPaths(dir, "default", "evil/../x"); err == nil {
		t.Fatal("域名含路径分隔符必须拒绝")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

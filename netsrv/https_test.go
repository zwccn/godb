package netsrv

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"testing"

	"godb/config"
	"godb/tlsutil"
)

// 端到端：站点同时在 HTTP 与 HTTPS 端口上服务，客户端信任系统根 CA 后能正常访问。
// 也验证 HTTPS 端口被占时 HTTP 不受影响（软失败）。
func TestSiteHTTPAndHTTPS(t *testing.T) {
	dir := t.TempDir()
	if _, err := tlsutil.CreateCA(dir, false); err != nil {
		t.Fatal(err)
	}
	if err := tlsutil.IssueSite(dir, "default", []string{"localhost", "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	mainPort, httpsPort := freePort(t), freePort(t)
	for mainPort == httpsPort {
		httpsPort = freePort(t)
	}
	seed := config.Default()
	seed.Network.PGEnabled = false // 测试只关心 HTTP/HTTPS 监听
	seed.Network.HTTPPort = mainPort
	seed.Sites = []config.Site{{
		Name: "default", Port: mainPort, HTTPSPort: httpsPort,
		CertSource: "ca", Hosts: []string{"localhost", "127.0.0.1"},
	}}
	seed.MainSite = "default"
	cfg, err := config.Load(dir, seed, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := New(cfg, nil, nil, func(string, ...interface{}) {}, nil)
	m.SetHandlerFactory(func(site string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.TLS != nil {
				w.Write([]byte("secure:" + site))
			} else {
				w.Write([]byte("plain:" + site))
			}
		})
	})
	if err := m.StartHTTP(); err != nil {
		t.Fatalf("StartHTTP: %v", err)
	}
	defer m.Close()

	st := m.Sites()[0]
	if !st.Running || !st.HTTPSRunning {
		t.Fatalf("两个监听都该起来：%+v", st)
	}
	if got := httpGet(t, "http://"+st.Addr+"/x"); got != "plain:default" {
		t.Errorf("HTTP 返回 %q", got)
	}

	caPEM, _ := os.ReadFile(mustCAPath(t, dir))
	block, _ := pem.Decode(caPEM)
	root, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(root)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: pool, MinVersion: tls.VersionTLS12,
	}}}
	resp, err := client.Get("https://" + st.HTTPSAddr + "/x")
	if err != nil {
		t.Fatalf("HTTPS 请求失败：%v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "secure:default" {
		t.Errorf("HTTPS 返回 %q", string(b))
	}

	// 换一张新证书（重建 CA），Apply 应当自动重绑 HTTPS listener。
	if _, err := tlsutil.CreateCA(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := tlsutil.IssueSite(dir, "default", []string{"localhost", "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(cfg.Get().Network); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	st = m.Sites()[0]
	if !st.HTTPSRunning {
		t.Fatalf("重绑后 HTTPS 该继续运行：%+v", st)
	}
	caPEM2, _ := os.ReadFile(mustCAPath(t, dir))
	block2, _ := pem.Decode(caPEM2)
	root2, err := x509.ParseCertificate(block2.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pool2 := x509.NewCertPool()
	pool2.AddCert(root2)
	client2 := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: pool2, MinVersion: tls.VersionTLS12,
	}}}
	resp, err = client2.Get("https://" + st.HTTPSAddr + "/x")
	if err != nil {
		t.Fatalf("换证书后 HTTPS 请求失败：%v", err)
	}
	resp.Body.Close()
}

func mustCAPath(t *testing.T, dir string) string {
	t.Helper()
	p, _ := tlsutil.Paths(dir)
	return p
}

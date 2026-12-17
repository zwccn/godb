package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"godb/config"
)

func tlsReq(t *testing.T, s *Server, method, body, remote string) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, "/api/tls", nil)
	} else {
		r = httptest.NewRequest(method, "/api/tls", strings.NewReader(body))
	}
	r.RemoteAddr = remote
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, r)
	var out map[string]interface{}
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec, out
}

func TestTLSAPI(t *testing.T) {
	s, _, _ := newConfigServer(t)

	// 初始：没有根证书
	rec, out := tlsReq(t, s, http.MethodGet, "", "127.0.0.1:1")
	if rec.Code != 200 || out["ca"].(map[string]interface{})["exists"] != false {
		t.Fatalf("初始状态不对：%d %s", rec.Code, rec.Body.String())
	}

	// 远程不能碰证书
	if rec, _ := tlsReq(t, s, http.MethodGet, "", "192.168.1.5:1"); rec.Code != http.StatusForbidden {
		t.Errorf("远程读证书应被拒，实际 %d", rec.Code)
	}
	if rec, _ := tlsReq(t, s, http.MethodPost, `{"action":"create-ca"}`, "192.168.1.5:1"); rec.Code != http.StatusForbidden {
		t.Errorf("远程建证书应被拒，实际 %d", rec.Code)
	}

	// 创建
	if rec, out := tlsReq(t, s, http.MethodPost, `{"action":"create-ca"}`, "127.0.0.1:1"); rec.Code != 200 || out["ok"] != true {
		t.Fatalf("创建根证书失败：%d %s", rec.Code, rec.Body.String())
	}
	// 重建必须确认
	if rec, _ := tlsReq(t, s, http.MethodPost, `{"action":"rebuild-ca"}`, "127.0.0.1:1"); rec.Code != http.StatusBadRequest {
		t.Errorf("没确认就重建应当被拒，实际 %d", rec.Code)
	}
	// 签发站点证书（私钥不回显）
	body := `{"action":"issue","site":"default","hosts":["localhost","127.0.0.1"]}`
	if rec, out := tlsReq(t, s, http.MethodPost, body, "127.0.0.1:1"); rec.Code != 200 || out["ok"] != true {
		t.Fatalf("签发证书失败：%d %s", rec.Code, rec.Body.String())
	}
	for _, bad := range []string{"PRIVATE KEY", "ca.key"} {
		if strings.Contains(rec.Body.String(), bad) {
			t.Errorf("响应里不该出现 %s", bad)
		}
	}
	// 状态里能看到站点证书
	_, out = tlsReq(t, s, http.MethodGet, "", "127.0.0.1:1")
	sites := out["sites"].(map[string]interface{})
	st := sites["default"].(map[string]interface{})
	if st["exists"] != true || st["source"] != "ca" {
		t.Fatalf("站点证书状态不对：%+v", st)
	}
	// 重建（带确认）
	if rec, out := tlsReq(t, s, http.MethodPost, `{"action":"rebuild-ca","confirm":true}`, "127.0.0.1:1"); rec.Code != 200 || out["ok"] != true {
		t.Fatalf("重建失败：%d %s", rec.Code, rec.Body.String())
	}
	// 缺参数 / 不认识的动作
	for _, bad := range []string{`{"action":"issue"}`, `{"action":"upload","site":"default"}`, `{"action":"wat"}`} {
		if rec, _ := tlsReq(t, s, http.MethodPost, bad, "127.0.0.1:1"); rec.Code != http.StatusBadRequest {
			t.Errorf("坏请求 %s 应被拒，实际 %d", bad, rec.Code)
		}
	}
}

// SNI：按域名签发上传后，状态接口能在 domains 里看到各域名的证书。
func TestTLSDomainAPI(t *testing.T) {
	s, store, _ := newConfigServer(t)
	if rec, out := tlsReq(t, s, http.MethodPost, `{"action":"create-ca"}`, "127.0.0.1:1"); rec.Code != 200 || out["ok"] != true {
		t.Fatal("建根证书失败")
	}
	// 给 default 配两个域名证书来源，再存进 store，状态接口才会列 domains
	c := store.Get()
	c.Sites[0].HTTPSPort = 18443
	c.Sites[0].Hosts = []string{"a.example.com", "b.example.com"}
	c.Sites[0].DomainCerts = []config.DomainCert{
		{Host: "a.example.com", Source: "ca"},
		{Host: "b.example.com", Source: "custom"},
	}
	if _, err := store.Save(c); err != nil {
		t.Fatal(err)
	}
	// 签发域名 a（ca 来源）
	if rec, out := tlsReq(t, s, http.MethodPost,
		`{"action":"issue-domain","site":"default","host":"a.example.com"}`, "127.0.0.1:1"); rec.Code != 200 || out["ok"] != true {
		t.Fatalf("签发域名失败：%d %s", rec.Code, rec.Body.String())
	}
	// 缺 host 要被拒
	if rec, _ := tlsReq(t, s, http.MethodPost, `{"action":"issue-domain","site":"default"}`, "127.0.0.1:1"); rec.Code != http.StatusBadRequest {
		t.Errorf("缺 host 应被拒，实际 %d", rec.Code)
	}
	// 状态里 domains.default 应能看到 a（已签发 ca）、b（未签发）
	_, out := tlsReq(t, s, http.MethodGet, "", "127.0.0.1:1")
	domains, ok := out["domains"].(map[string]interface{})
	if !ok {
		t.Fatalf("状态里没有 domains：%v", out)
	}
	dm := domains["default"].(map[string]interface{})
	a := dm["a.example.com"].(map[string]interface{})
	if a["exists"] != true || a["source"] != "ca" {
		t.Errorf("域名 a 状态不对：%+v", a)
	}
	b := dm["b.example.com"].(map[string]interface{})
	if b["exists"] != false {
		t.Errorf("域名 b 不该有证书：%+v", b)
	}
	// config 视图里 sniOn 与 domainCerts 都在
	cfgv := out["config"].([]interface{})[0].(map[string]interface{})
	if cfgv["sniOn"] != true || len(cfgv["domainCerts"].([]interface{})) != 2 {
		t.Errorf("config 视图 SNI 字段不对：%+v", cfgv)
	}
	// 删除域名证书
	if rec, out := tlsReq(t, s, http.MethodPost,
		`{"action":"delete-domain","site":"default","host":"a.example.com"}`, "127.0.0.1:1"); rec.Code != 200 || out["ok"] != true {
		t.Fatalf("删除域名证书失败：%d %s", rec.Code, rec.Body.String())
	}
}

func TestTLSDownload(t *testing.T) {
	s, _, _ := newConfigServer(t)
	// 没证书时 404
	r := httptest.NewRequest(http.MethodGet, "/api/tls/ca.crt", nil)
	r.RemoteAddr = "127.0.0.1:1"
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("没证书时应 404，实际 %d", rec.Code)
	}
	if _, out := tlsReq(t, s, http.MethodPost, `{"action":"create-ca"}`, "127.0.0.1:1"); out["ok"] != true {
		t.Fatal("创建失败")
	}
	r = httptest.NewRequest(http.MethodGet, "/api/tls/ca.crt", nil)
	r.RemoteAddr = "127.0.0.1:1"
	rec = httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, r)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "BEGIN CERTIFICATE") {
		t.Fatalf("下载根证书失败：%d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "PRIVATE KEY") {
		t.Fatal("下载内容不该含私钥")
	}
}

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 截图接口的边界：只本机、只 POST、只 wwwroot 下 .html、文件必须存在。
// 渲染本身依赖本机 Chrome，不在这里断言（没有浏览器的环境会走降级分支）。
func TestJSAppShotGuards(t *testing.T) {
	s, root := jsAppServer(t)
	if err := os.MkdirAll(filepath.Join(root, "wwwroot"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "wwwroot", "p.html"), []byte("<h1>x</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	post := func(remote, body string) (int, map[string]interface{}) {
		req := httptest.NewRequest("POST", "/api/jsapp/shot", strings.NewReader(body))
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		s.Routes().ServeHTTP(rr, req)
		var out map[string]interface{}
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	// 远程拒绝
	if code, _ := post("10.1.2.3:999", `{"path":"wwwroot/p.html"}`); code != http.StatusForbidden {
		t.Errorf("远程应 403，得到 %d", code)
	}
	// 非 html 路径拒绝
	if code, out := post("127.0.0.1:1", `{"path":"api/x.js"}`); code != http.StatusBadRequest {
		t.Errorf("非 wwwroot html 应 400，得到 %d %v", code, out)
	}
	// 不存在
	if code, _ := post("127.0.0.1:1", `{"path":"wwwroot/missing.html"}`); code != http.StatusNotFound {
		t.Errorf("不存在应 404，得到 %d", code)
	}
	// GET 方法拒绝
	req := httptest.NewRequest("GET", "/api/jsapp/shot", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET 应 405，得到 %d", rr.Code)
	}
	// 合法请求：有 Chrome 时 ok=true；没有时 OK=false + reason=no-chrome（都算正常返回 200）
	code, out := post("127.0.0.1:1", `{"path":"wwwroot/p.html","w":400,"h":300}`)
	if code != http.StatusOK {
		t.Fatalf("合法请求应 200，得到 %d %v", code, out)
	}
	if ok, _ := out["ok"].(bool); !ok {
		if reason, _ := out["reason"].(string); reason != "no-chrome" && reason != "render-failed" && reason != "no-port" {
			t.Errorf("非 ok 时应有可识别原因，得到 %v", out)
		}
	}
}

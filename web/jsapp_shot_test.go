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
	// .. 路径穿越拒绝（前缀/后缀都合法，但会跳出站点目录）
	for _, bad := range []string{
		`wwwroot/../../evil.html`,
		`wwwroot/../secret.html`,
		`wwwroot/sub/../../evil.htm`,
		`wwwroot/./../../evil.html`,
	} {
		body, _ := json.Marshal(map[string]string{"path": bad})
		if code, out := post("127.0.0.1:1", string(body)); code != http.StatusBadRequest {
			t.Errorf("穿越路径 %q 应 400，得到 %d %v", bad, code, out)
		}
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

// 并发闸：占满名额后，合法请求应回 busy（而不是再起一个 Chrome）。
func TestJSAppShotConcurrencyGate(t *testing.T) {
	s, root := jsAppServer(t)
	if err := os.MkdirAll(filepath.Join(root, "wwwroot"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "wwwroot", "p.html"), []byte("<h1>x</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 占满两个名额，测完释放（避免污染同包其它测试）
	for i := 0; i < cap(shotSem); i++ {
		select {
		case shotSem <- struct{}{}:
		default:
			t.Fatal("信号量已满，无法准备测试")
		}
	}
	defer func() {
		for i := 0; i < cap(shotSem); i++ {
			<-shotSem
		}
	}()

	req := httptest.NewRequest("POST", "/api/jsapp/shot", strings.NewReader(`{"path":"wwwroot/p.html"}`))
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	var out jsappShotResp
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusOK || out.Reason != "busy" {
		t.Errorf("名额占满应回 busy/200，得到 %d / %+v", rr.Code, out)
	}
	if out.Hint == "" {
		t.Error("busy 应给降级提示")
	}
}

// 等待预算钳制：默认/过小/正常/过大。
func TestShotBudget(t *testing.T) {
	cases := []struct{ in, want int }{
		{0, 3500}, {-5, 3500}, {100, 500}, {500, 500}, {6000, 6000}, {999999, 20000},
	}
	for _, c := range cases {
		if got := shotBudget(c.in); got != c.want {
			t.Errorf("shotBudget(%d)=%d，期望 %d", c.in, got, c.want)
		}
	}
}

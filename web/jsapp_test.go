package web

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"godb/config"
	"godb/gojs"
)

// jsAppServer 准备一个带脚本目录的服务器，返回 Server 和脚本根目录。
func jsAppServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, _, dir := newDBServer(t)
	if err := gojs.EnsureSiteWorkspace(gojs.SiteRoot(dir, "default")); err != nil {
		t.Fatalf("准备脚本目录: %v", err)
	}
	return s, gojs.SiteRoot(dir, "default")
}

func writeScript(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// /app/* 的门面：路由找对文件、脚本真的被执行、状态码对。
func TestJSAppRoutesToScript(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "index.js", `Response.Text("hello");`)
	writeScript(t, root, "api/users.js", `Response.Text("users");`)

	h := s.Routes()

	// 响应体就是脚本写下的内容 —— 不再是 M0 阶段的占位文本
	cases := []struct {
		path     string
		wantCode int
		wantBody string
	}{
		{"/app/index", 200, "hello"},
		{"/app/index.js", 200, "hello"},
		{"/app/api/users", 200, "users"},
		{"/app/nothing", 404, "404"},
		{"/app/api", 404, "404"}, // 目录不是脚本
	}
	for _, c := range cases {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest("GET", c.path, nil)
		req.RemoteAddr = "127.0.0.1:5000"
		h.ServeHTTP(rr, req)
		if rr.Code != c.wantCode {
			t.Errorf("%s → %d，期望 %d（body=%q）", c.path, rr.Code, c.wantCode, rr.Body.String())
			continue
		}
		if !strings.Contains(rr.Body.String(), c.wantBody) {
			t.Errorf("%s 的响应里没有 %q: %q", c.path, c.wantBody, rr.Body.String())
		}
	}
}

// /app 本身（不带斜杠）应当等价于 /app/，也就是跑 index。
func TestJSAppBarePrefix(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "index.js", `Response.Text("hi");`)

	rr := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/app", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	s.Routes().ServeHTTP(rr, req)

	// ServeMux 可能 301 到 /app/，也可能直接命中注册的 "/app"；
	// 只要不是 404/500、且最终能看到 index 就行。
	if rr.Code == 404 || rr.Code == 500 {
		t.Fatalf("/app → %d，body=%q", rr.Code, rr.Body.String())
	}
}

// 越界必须 403。这里**直接调 handler**：http.ServeMux 在路由前会把
// "/app/../x" 清理成 "/x"，那样根本到不了 handleJSApp，测不出这层防护。
// 保留这个测试是为了守住 handler 自身的假设 —— 如果将来换成别的路由框架，
// 或者有人直接调用 handler，这一层必须还在。
func TestJSAppRejectsTraversal(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "index.js", "")

	for _, p := range []string{
		"/app/../config.json",
		"/app/api/../../config.json",
		"/app/..\\config.json",
	} {
		rr := httptest.NewRecorder()
		req := httptest.NewRequest("GET", p, nil)
		req.RemoteAddr = "127.0.0.1:5000"
		s.handleJSApp(rr, req)
		if rr.Code != 403 {
			t.Errorf("直接调用 handler，%q → %d，期望 403（body=%q）", p, rr.Code, rr.Body.String())
		}
	}
}

// 经过完整路由时，越界请求被 ServeMux 清理后落到静态资源，绝不能读到
// 数据目录里的敏感文件。
func TestJSAppTraversalViaRouterDoesNotLeak(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "index.js", "")

	// 造一个"万一泄露就能看出"的文件
	if err := os.WriteFile(filepath.Join(filepath.Dir(root), "config.json"), []byte(`{"secret":"yes"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/app/../config.json", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	s.Routes().ServeHTTP(rr, req)

	if strings.Contains(rr.Body.String(), "secret") {
		t.Fatalf("越界读到了数据目录的文件: %q", rr.Body.String())
	}
}

// 关掉之后 /app/* 必须整体消失（404），而不是 403 —— 403 等于告诉外面
// 「这里本来有个脚本引擎，只是关了」。
func TestJSAppDisabledByConfig(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "index.js", `Response.Text("hi");`)

	seed := config.Default()
	off := false
	seed.JS.Enabled = &off
	store, err := config.Load(t.TempDir(), seed, nil)
	if err != nil {
		t.Fatalf("加载配置: %v", err)
	}
	s.Config = store

	rr := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/app/index", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	s.Routes().ServeHTTP(rr, req)

	if rr.Code != 404 {
		t.Fatalf("关闭后 /app/index → %d，期望 404（body=%q）", rr.Code, rr.Body.String())
	}
}

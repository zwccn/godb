package web

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func saveReq(t *testing.T, s *Server, rel, content, ifMatch, remote string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest("PUT", "/api/jsapp/file?path="+rel, strings.NewReader(content))
	if remote != "" {
		req.RemoteAddr = remote
	} else {
		req.RemoteAddr = "127.0.0.1:5000"
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes()
}

func fileInfo(t *testing.T, s *Server, rel string) (code int, etag string, content string) {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/jsapp/file?path="+rel, nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	var v struct {
		Content string `json:"content"`
		ETag    string `json:"etag"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &v)
	return rr.Code, v.ETag, v.Content
}

// 保存 → 立刻生效（下一次 /app 请求就跑新代码），旧内容进备份
func TestJSAppSave(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "hi.js", `Response.Text("v1");`)

	code, etag, _ := fileInfo(t, s, "hi.js")
	if code != 200 || etag == "" {
		t.Fatalf("读文件 %d etag=%q", code, etag)
	}

	code, body := saveReq(t, s, "hi.js", `Response.Text("v2");`, etag, "")
	if code != 200 {
		t.Fatalf("保存 %d %q", code, body)
	}
	var v struct {
		ETag string `json:"etag"`
	}
	_ = json.Unmarshal(body, &v)
	if v.ETag == etag {
		t.Error("保存后 etag 没变（下次保存会被自己判成冲突）")
	}

	// 磁盘上是新内容
	b, _ := os.ReadFile(filepath.Join(root, "hi.js"))
	if string(b) != `Response.Text("v2");` {
		t.Errorf("磁盘内容 = %q", string(b))
	}
	// 备份里是旧内容
	backup := filepath.Join(s.dataRoot(), ".jsapp-backup", "default", "hi.js")
	bb, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("备份没生成: %v", err)
	}
	if string(bb) != `Response.Text("v1");` {
		t.Errorf("备份内容是 %q，期望旧版本", string(bb))
	}
	// 备份目录不该出现在脚本清单里（它在 web/ 之外）
	scripts, _ := listScripts(root)
	for _, sc := range scripts {
		if strings.Contains(sc.Path, "backup") {
			t.Errorf("备份出现在脚本清单里了: %s", sc.Path)
		}
	}

	// 真跑一次：保存后立刻生效
	if got := strings.TrimSpace(runApp(t, s, "GET", "/app/hi", "", nil).Body.String()); got != "v2" {
		t.Errorf("保存后 /app/hi 返回 %q，期望 v2", got)
	}
}

// 版本对不上就 409，且不覆盖
func TestJSAppSaveConflict(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "c.js", `Response.Text("mine");`)

	code, body := saveReq(t, s, "c.js", `Response.Text("stale");`, "1-1", "")
	if code != 409 {
		t.Fatalf("状态 %d，期望 409：%q", code, body)
	}
	b, _ := os.ReadFile(filepath.Join(root, "c.js"))
	if string(b) != `Response.Text("mine");` {
		t.Errorf("冲突时不该写入，实际 %q", string(b))
	}
	// 409 里要带当前 etag，前端才能提示"重新加载"
	if !strings.Contains(string(body), "etag") {
		t.Errorf("409 响应里没有当前 etag：%q", body)
	}
}

// 远程只读：读可以，写不行
func TestJSAppSaveRemoteForbidden(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "r.js", `Response.Text("x");`)

	code, body := saveReq(t, s, "r.js", `Response.Text("y");`, "", "10.1.2.3:5000")
	if code != 403 {
		t.Fatalf("远程保存状态 %d，期望 403：%q", code, body)
	}
	if !strings.Contains(string(body), "本机") {
		t.Errorf("403 应当说明只允许本机：%q", body)
	}

	// 但读得到，只是 canEdit=false
	req := httptest.NewRequest("GET", "/api/jsapp/file?path=r.js", nil)
	req.RemoteAddr = "10.1.2.3:5000"
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("远程读 %d", rr.Code)
	}
	var v struct {
		CanEdit bool `json:"canEdit"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &v)
	if v.CanEdit {
		t.Error("远程会话的 canEdit 应为 false")
	}
}

// 越界、超大、缺参数
func TestJSAppSaveRejects(t *testing.T) {
	s, _ := jsAppServer(t)

	if code, _ := saveReq(t, s, "../x.js", "1", "", ""); code != 403 {
		t.Errorf("越界状态 %d", code)
	}
	if code, _ := saveReq(t, s, "nope.js", "1", "", ""); code != 404 {
		t.Errorf("不存在状态 %d", code)
	}
	big := strings.Repeat("a", maxScriptBytes+1)
	if code, _ := saveReq(t, s, "index.js", big, "", ""); code != 413 {
		t.Errorf("超大状态 %d，期望 413", code)
	}
}

// 实时检查：只解析，不执行、不落盘
func TestJSAppCheck(t *testing.T) {
	s, root := jsAppServer(t)
	path := filepath.Join(root, "check.js")
	if err := os.WriteFile(path, []byte(`Response.Text("file");`), 0o644); err != nil {
		t.Fatal(err)
	}

	check := func(content string) (int, map[string]interface{}) {
		body, _ := json.Marshal(map[string]string{"path": "check.js", "content": content})
		req := httptest.NewRequest("POST", "/api/jsapp/check", strings.NewReader(string(body)))
		req.RemoteAddr = "127.0.0.1:5000"
		rr := httptest.NewRecorder()
		s.Routes().ServeHTTP(rr, req)
		var out map[string]interface{}
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	code, out := check("const a = 1;\nResponse.Json(a);")
	if code != 200 || out["ok"] != true {
		t.Fatalf("合法代码: %d %v", code, out)
	}

	code, out = check("const a = 1;\nconst = 2;")
	if code != 200 || out["ok"] != false {
		t.Fatalf("非法代码: %d %v", code, out)
	}
	e, _ := out["error"].(map[string]interface{})
	if e == nil {
		t.Fatalf("没有 error: %v", out)
	}
	if line, _ := e["line"].(float64); int(line) != 2 {
		t.Errorf("报错行 = %v，期望 2", e["line"])
	}

	// 非 .js（html/css）跳过 gojs 解析，直接 ok，避免误报语法错误
	body, _ := json.Marshal(map[string]string{"path": "wwwroot/index.html", "content": "<!doctype html><h1>hi</h1>"})
	req := httptest.NewRequest("POST", "/api/jsapp/check", strings.NewReader(string(body)))
	req.RemoteAddr = "127.0.0.1:5000"
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	var hout map[string]interface{}
	_ = json.Unmarshal(rr.Body.Bytes(), &hout)
	if rr.Code != 200 || hout["ok"] != true || hout["skipped"] != true {
		t.Errorf("html 应跳过校验: %d %v", rr.Code, hout)
	}

	// 检查不该执行副作用，也不该改磁盘
	if b, _ := os.ReadFile(path); string(b) != `Response.Text("file");` {
		t.Errorf("检查把文件改了：%q", string(b))
	}
}

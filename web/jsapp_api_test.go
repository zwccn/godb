package web

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// jsappReq 发一个 /api/jsapp 请求。
func jsappReq(t *testing.T, s *Server, method string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/jsapp", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes()
}

func TestJSAppStatsAPI(t *testing.T) {
	s, root := jsAppServer(t)
	jsStat.reset()

	writeScript(t, root, "api/topics.js", `Response.Text("list");`)
	writeScript(t, root, "api/users/[id].js", `Response.Text(Request.Params.id);`)
	writeScript(t, root, "index.js", `Response.Text("home");`)

	// 先打两次，其中一次失败
	runApp(t, s, "GET", "/app/api/topics", "", nil)
	writeScript(t, root, "boom.js", `null.x;`)
	runApp(t, s, "GET", "/app/boom", "", nil)

	code, body := jsappReq(t, s, "GET")
	if code != 200 {
		t.Fatalf("状态 %d，body=%q", code, body)
	}
	var d struct {
		Enabled  bool `json:"enabled"`
		Scripts  []struct {
			Path string `json:"path"`
			URL  string `json:"url"`
			Size int64  `json:"size"`
		} `json:"scripts"`
		Overview struct {
			Calls   int64 `json:"calls"`
			Errors  int64 `json:"errors"`
			Scripts int   `json:"scripts"`
		} `json:"overview"`
		Recent []struct {
			Path   string `json:"path"`
			Status int    `json:"status"`
			Ms     int64  `json:"ms"`
		} `json:"recent"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatalf("响应不是 JSON: %q", body)
	}

	if !d.Enabled {
		t.Error("enabled 应为 true")
	}
	// 清单：三个脚本都在，参数段的 URL 写成 :id，index 写成 /app
	urls := map[string]string{}
	for _, sc := range d.Scripts {
		urls[sc.Path] = sc.URL
	}
	if urls["api/users/[id].js"] != "/app/api/users/:id" {
		t.Errorf("参数脚本的 URL = %q", urls["api/users/[id].js"])
	}
	if urls["index.js"] != "/app" {
		t.Errorf("index 的 URL = %q", urls["index.js"])
	}
	// 数量只要和清单一致（EnsureWorkspace 还会放一个示例 index.js）
	if d.Overview.Scripts != len(d.Scripts) || d.Overview.Scripts < 3 {
		t.Errorf("脚本数 = %d（清单 %d 条），至少应有 3", d.Overview.Scripts, len(d.Scripts))
	}

	// 统计：两次调用，一次 500
	if d.Overview.Calls != 2 || d.Overview.Errors != 1 {
		t.Errorf("概览 = %+v，期望 2 次调用 1 个错误", d.Overview)
	}
	if len(d.Recent) != 2 {
		t.Fatalf("最近请求 %d 条，期望 2", len(d.Recent))
	}
	// 最新的排前面
	if d.Recent[0].Path != "/app/boom" || d.Recent[0].Status != 500 {
		t.Errorf("最近一条 = %+v", d.Recent[0])
	}
	if d.Recent[1].Path != "/app/api/topics" || d.Recent[1].Status != 200 {
		t.Errorf("第二条 = %+v", d.Recent[1])
	}

	// 清空
	if code, _ := jsappReq(t, s, "POST"); code != 200 {
		t.Fatalf("清空返回 %d", code)
	}
	_, body = jsappReq(t, s, "GET")
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	if d.Overview.Calls != 0 || len(d.Recent) != 0 {
		t.Errorf("清空后仍有 %d 次调用 / %d 条记录", d.Overview.Calls, len(d.Recent))
	}
	if d.Overview.Scripts < 3 || len(d.Scripts) < 3 {
		t.Errorf("清空不该影响脚本清单，实际 %d", d.Overview.Scripts)
	}
}

// 按脚本聚合：哪个脚本错了、最慢多少
func TestJSAppStatsByScript(t *testing.T) {
	s, root := jsAppServer(t)
	jsStat.reset()
	writeScript(t, root, "a.js", `Response.Text("a");`)
	writeScript(t, root, "b.js", `null.x;`)

	runApp(t, s, "GET", "/app/a", "", nil)
	runApp(t, s, "GET", "/app/b", "", nil)

	_, body := jsappReq(t, s, "GET")
	if !strings.Contains(string(body), `"path":"b.js"`) {
		t.Errorf("按脚本聚合里没有 b.js: %s", body)
	}
	// 出错的排前面
	var d struct {
		ByScript []struct {
			Path   string `json:"path"`
			Calls  int64  `json:"calls"`
			Errors int64  `json:"errors"`
		} `json:"byScript"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	if len(d.ByScript) < 2 || d.ByScript[0].Path != "b.js" || d.ByScript[0].Errors != 1 {
		t.Errorf("聚合排序不对: %+v", d.ByScript)
	}
}

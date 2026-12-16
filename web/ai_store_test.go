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

func aiStoreReq(t *testing.T, s *Server, method, remote, site, body string) (int, map[string]any) {
	t.Helper()
	url := "/api/ai/store"
	if site != "" {
		url += "?site=" + site
	}
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.RemoteAddr = remote
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out
}

// 写入后读回：历史与档案原样保存，updatedAt 有值。
func TestAIStoreRoundTrip(t *testing.T) {
	s, _, _ := newDBServer(t)
	body := `{"history":[{"role":"user","content":"你好"}],"tasks":[{"status":"done","goal":"写个接口"}]}`
	if code, out := aiStoreReq(t, s, "POST", "127.0.0.1:1", "default", body); code != http.StatusOK || out["ok"] != true {
		t.Fatalf("写: %d %v", code, out)
	}
	code, out := aiStoreReq(t, s, "GET", "127.0.0.1:1", "default", "")
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("读: %d %v", code, out)
	}
	hist, _ := out["history"].([]any)
	if len(hist) != 1 {
		t.Fatalf("history 应 1 条，实际 %v", out["history"])
	}
	if out["updatedAt"] == nil {
		t.Fatalf("应有 updatedAt: %v", out)
	}
	// 真的落到数据目录了（备份能带走）
	dr := s.dataRoot()
	if _, err := os.Stat(filepath.Join(dr, "ai", "default.json")); err != nil {
		t.Fatalf("数据文件未落盘: %v", err)
	}
}

// 空存档返回 empty，不报错。
func TestAIStoreEmpty(t *testing.T) {
	s, _, _ := newDBServer(t)
	code, out := aiStoreReq(t, s, "GET", "127.0.0.1:1", "default", "")
	if code != http.StatusOK || out["empty"] != true {
		t.Fatalf("空存档: %d %v", code, out)
	}
}

// 远程拒、未知站点拒、非法方法拒。
func TestAIStoreGuards(t *testing.T) {
	s, _, _ := newDBServer(t)
	if code, _ := aiStoreReq(t, s, "GET", "8.8.8.8:1", "default", ""); code != http.StatusForbidden {
		t.Fatalf("远程应拒: %d", code)
	}
	if code, _ := aiStoreReq(t, s, "GET", "127.0.0.1:1", "../evil", ""); code != http.StatusBadRequest {
		t.Fatalf("穿越站点名应拒: %d", code)
	}
	if code, _ := aiStoreReq(t, s, "DELETE", "127.0.0.1:1", "default", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE 应拒: %d", code)
	}
}

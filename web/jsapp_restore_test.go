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

func restoreReq(t *testing.T, s *Server, rel, remote string) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(jsRestoreReq{Path: rel})
	req := httptest.NewRequest("POST", "/api/jsapp/restore", strings.NewReader(string(body)))
	if remote == "" {
		remote = "127.0.0.1:5000"
	}
	req.RemoteAddr = remote
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	var v map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &v)
	return rr.Code, v
}

// 覆盖保存后，restore 把旧版写回；只留一代备份。
func TestJSAppRestoreVersion(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "api/users.js", `Response.Text("v1");`)

	_, etag, _ := fileInfo(t, s, "api/users.js")
	code, _ := saveReq(t, s, "api/users.js", `Response.Text("v2");`, etag, "")
	if code != http.StatusOK {
		t.Fatalf("保存 v2: %d", code)
	}
	_, _, after := fileInfo(t, s, "api/users.js")
	if !strings.Contains(after, "v2") {
		t.Fatalf("保存后内容=%q", after)
	}

	code, v := restoreReq(t, s, "api/users.js", "")
	if code != http.StatusOK || v["ok"] != true {
		t.Fatalf("恢复: %d %v", code, v)
	}
	_, _, back := fileInfo(t, s, "api/users.js")
	if !strings.Contains(back, "v1") {
		t.Fatalf("恢复后应是 v1，实际 %q", back)
	}
}

// 新建文件没有覆盖前版本：返回 no-backup，让前端改走回收站删除。
func TestJSAppRestoreNoBackup(t *testing.T) {
	s, _ := jsAppServer(t)
	code, v := restoreReq(t, s, "api/brand-new.js", "")
	if code != http.StatusOK || v["reason"] != "no-backup" {
		t.Fatalf("新建文件恢复: %d %v", code, v)
	}
}

// 远程拒、db.js 拒、路径越界拒。
func TestJSAppRestoreGuards(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "api/users.js", `Response.Text("v1");`)
	_, etag, _ := fileInfo(t, s, "api/users.js")
	_, _ = saveReq(t, s, "api/users.js", `Response.Text("v2");`, etag, "")

	if code, v := restoreReq(t, s, "api/users.js", "8.8.8.8:1234"); code != http.StatusForbidden {
		t.Fatalf("远程应拒: %d %v", code, v)
	}
	if code, v := restoreReq(t, s, "db.js", ""); code != http.StatusForbidden {
		t.Fatalf("db.js 应拒: %d %v", code, v)
	}
	if code, v := restoreReq(t, s, "../secret.js", ""); code == http.StatusOK && v["ok"] == true {
		t.Fatalf("越界路径不应恢复成功: %d %v", code, v)
	}
}

// 备份文件名拍平和写入侧一致（含子目录）。
func TestBackupNameRoundTrip(t *testing.T) {
	if got := backupName("api/users.js"); got != "api__users.js" {
		t.Fatalf("backupName=%q", got)
	}
	if got := backupName(`api\users\a.js`); got != "api__users__a.js" {
		t.Fatalf("backslash backupName=%q", got)
	}
	// 确认恢复侧用的就是写入侧那个文件：手工写一个备份再恢复。
	s, root := jsAppServer(t)
	writeScript(t, root, "api/users.js", `Response.Text("current");`)
	site := s.currentSite(httptest.NewRequest("POST", "/api/jsapp/restore", nil))
	bp := filepath.Join(s.dataRoot(), ".jsapp-backup", site, backupName("api/users.js"))
	if err := os.MkdirAll(filepath.Dir(bp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bp, []byte(`Response.Text("old");`), 0o644); err != nil {
		t.Fatal(err)
	}
	code, v := restoreReq(t, s, "api/users.js", "")
	if code != http.StatusOK || v["ok"] != true {
		t.Fatalf("恢复: %d %v", code, v)
	}
	_, _, content := fileInfo(t, s, "api/users.js")
	if !strings.Contains(content, "old") {
		t.Fatalf("恢复后内容=%q", content)
	}
}

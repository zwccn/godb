package web

import (
	"os"
	"path/filepath"
	"testing"
)

// v5 防重复迁移：mainSite 换成 console 后，web/ 下已经有 default 站点目录，
// EnsureSiteLayout 不能把 default/ 整个搬进 web/console/。踩过一次：升级后
// 第一次启动把 web/default/ 搬成了 web/console/default/，编辑器文件树里
// 凭空多出一层 default/，ui_check 的「文件与同级目录缩进一致」当场变红。
func TestEnsureSiteLayoutKeepsExistingSites(t *testing.T) {
	root := t.TempDir()
	webDir := filepath.Join(root, "web")
	defDir := filepath.Join(webDir, "default")
	if err := os.MkdirAll(defDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 一个已建好的站点：db.js 是站点标志，index.js 是内容。
	for name, body := range map[string]string{
		"db.js":    "// db.js",
		"index.js": "// index.js",
	} {
		if err := os.WriteFile(filepath.Join(defDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	moved, err := EnsureSiteLayout(root, "console")
	if err != nil {
		t.Fatalf("EnsureSiteLayout 报错: %v", err)
	}
	if len(moved) != 0 {
		t.Errorf("把已有站点当成老布局搬走了: %v", moved)
	}
	// default/ 必须还在原位，且不能出现 web/console/default/。
	if _, err := os.Stat(filepath.Join(defDir, "index.js")); err != nil {
		t.Errorf("原站点文件不见了: %v", err)
	}
	if _, err := os.Stat(filepath.Join(webDir, "console", "default")); err == nil {
		t.Error("出现了误搬的 web/console/default/")
	}
}

// 老布局仍要照常迁移：web/ 下是裸脚本（没有站点目录）时必须搬进 mainSite。
func TestEnsureSiteLayoutStillMigratesLegacy(t *testing.T) {
	root := t.TempDir()
	webDir := filepath.Join(root, "web")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(webDir, "index.js"), []byte("// legacy"), 0o644); err != nil {
		t.Fatal(err)
	}

	moved, err := EnsureSiteLayout(root, "console")
	if err != nil {
		t.Fatalf("EnsureSiteLayout 报错: %v", err)
	}
	if len(moved) == 0 {
		t.Fatal("老布局没被迁移")
	}
	if _, err := os.Stat(filepath.Join(webDir, "console", "index.js")); err != nil {
		t.Errorf("老脚本没搬进 console/: %v", err)
	}
}

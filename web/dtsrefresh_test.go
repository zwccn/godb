package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"godb/gojs"
)

// 建表之后刷新：文件里要出现该表与列，且类型按 JS 侧真实形态给。
func TestRefreshDTSWithSchema(t *testing.T) {
	s, root := jsAppServer(t)

	sess := s.DB.Session("test-dts")
	if _, err := s.DB.Exec(sess, `create table dts_emp (
		id serial primary key,
		name varchar(20) not null,
		salary numeric(10,2),
		hired_at timestamp
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	if _, err := s.DB.Exec(sess, `comment on table dts_emp is '测试表'`); err != nil {
		t.Logf("comment 失败（不影响断言）: %v", err)
	}

	s.RefreshDTS()

	b, err := os.ReadFile(filepath.Join(root, "gojs.d.ts"))
	if err != nil {
		t.Fatalf("读声明文件: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		"interface GojsSchema {",
		"dts_emp: GojsTableDtsEmp;",
		"interface GojsTableDtsEmp {",
		"id: number;",
		"name: string;",
		// numeric 与 timestamp 在脚本里是字符串，不是 number / Date
		"salary: string | null;",
		"hired_at: string | null;",
		"测试表",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("声明里缺少 %q", want)
		}
	}

	// 内容没变时不该重写文件（外部编辑器会白白重新索引）
	st1, err := os.Stat(filepath.Join(root, "gojs.d.ts"))
	if err != nil {
		t.Fatal(err)
	}
	s.RefreshDTS()
	st2, err := os.Stat(filepath.Join(root, "gojs.d.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if !st1.ModTime().Equal(st2.ModTime()) {
		t.Error("表结构没变却重写了 gojs.d.ts")
	}
}

// 用户自己写的 gojs.d.ts 不能被刷掉
func TestRefreshDTSKeepsUserFile(t *testing.T) {
	s, root := jsAppServer(t)
	path := filepath.Join(root, "gojs.d.ts")
	if err := os.WriteFile(path, []byte("// 我自己的声明\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	s.RefreshDTS()

	b, _ := os.ReadFile(path)
	if string(b) != "// 我自己的声明\n" {
		t.Errorf("用户的声明被覆盖成 %q", string(b))
	}
}

// jsconfig.json 也要生成 —— 没有它编辑器不会去找 gojs.d.ts
func TestEnsureWorkspaceWritesJSConfig(t *testing.T) {
	dir := t.TempDir()
	if err := gojs.EnsureSiteWorkspace(gojs.SiteRoot(dir, "default")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(gojs.SiteRoot(dir, "default"), "jsconfig.json"))
	if err != nil {
		t.Fatalf("jsconfig.json 没生成: %v", err)
	}
	for _, want := range []string{"checkJs", "gojs.d.ts"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("jsconfig 里缺少 %q", want)
		}
	}

	// 用户改过的版本不覆盖
	path := filepath.Join(gojs.SiteRoot(dir, "default"), "jsconfig.json")
	if err := os.WriteFile(path, []byte(`{"compilerOptions":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := gojs.EnsureSiteWorkspace(gojs.SiteRoot(dir, "default")); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if string(b) != `{"compilerOptions":{}}` {
		t.Errorf("用户的 jsconfig 被覆盖成 %q", string(b))
	}
}

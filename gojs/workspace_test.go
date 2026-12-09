package gojs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 路径解析是 JS 应用的安全边界：脚本能读到哪个文件，完全由这里决定。
func TestResolveScript(t *testing.T) {
	// root 是 <数据目录>/web，不是数据目录本身 —— 期望值里带 web/ 才对得上
	root := filepath.Join(t.TempDir(), "web")
	mustWrite(t, filepath.Join(root, "index.js"), "Response.Text(\"hi\");")
	mustWrite(t, filepath.Join(root, "api", "users.js"), "")
	mustWrite(t, filepath.Join(root, "api", "user.js"), "")
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	ok := []struct{ in, want string }{
		{"", "web/index.js"},              // /app/ → index
		{"index", "web/index.js"},         // 省略后缀
		{"index.js", "web/index.js"},      // 带后缀
		{"api/users", "web/api/users.js"}, // 子目录
		{"api/users.js", "web/api/users.js"},
		{"api//users", "web/api/users.js"}, // 重复斜杠
		{"./api/users", "web/api/users.js"},
	}
	for _, c := range ok {
		got, err := ResolveScript(root, c.in)
		if err != nil {
			t.Errorf("ResolveScript(%q) 意外报错: %v", c.in, err)
			continue
		}
		if !strings.HasSuffix(filepath.ToSlash(got), c.want) {
			t.Errorf("ResolveScript(%q) = %q，期望以 %q 结尾", c.in, got, c.want)
		}
	}

	// 越界一律 403。注意 path.Clean 会把 "../x" 变成 "/x"（看起来合法），
	// 所以必须在规范化**之前**检查原始路径。
	forbidden := []string{
		"../config.json",
		"../web/index",
		"api/../../config.json",
		"a/../../b",
		"..\\config.json", // 反斜杠：Windows 上会被当成目录分隔符
	}
	for _, c := range forbidden {
		if _, err := ResolveScript(root, c); err != ErrForbidden {
			t.Errorf("ResolveScript(%q) = %v，期望 ErrForbidden", c, err)
		}
	}

	notFound := []string{"nope", "api/missing", "empty"}
	for _, c := range notFound {
		if _, err := ResolveScript(root, c); err != ErrNotFound {
			t.Errorf("ResolveScript(%q) = %v，期望 ErrNotFound", c, err)
		}
	}
}

// 符号链接指向 web/ 外面时必须拒绝 —— 前两层检查（原始路径、拼接结果）
// 都拦不住这种情况，只有解析真实路径后比对才行。
func TestResolveScriptRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.js")
	mustWrite(t, secret, "// 不该被读到")

	link := filepath.Join(root, "escape.js")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("当前环境不支持创建符号链接（Windows 需要权限）: %v", err)
	}

	if _, err := ResolveScript(root, "escape"); err != ErrForbidden {
		t.Fatalf("符号链接逃逸应返回 ErrForbidden，实际 %v", err)
	}
}

func TestEnsureWorkspace(t *testing.T) {
	dir := t.TempDir()
	if err := EnsureWorkspace(dir); err != nil {
		t.Fatalf("EnsureWorkspace: %v", err)
	}

	index := filepath.Join(dir, "web", "index.js")
	b, err := os.ReadFile(index)
	if err != nil {
		t.Fatalf("示例脚本没生成: %v", err)
	}
	if !strings.Contains(string(b), "Response.Text") {
		t.Errorf("示例脚本内容不对: %s", b)
	}

	// 已经有了就不能覆盖 —— 用户改过的脚本被启动流程冲掉是灾难
	mustWrite(t, index, "// 我自己的脚本")
	if err := EnsureWorkspace(dir); err != nil {
		t.Fatalf("第二次 EnsureWorkspace: %v", err)
	}
	b, _ = os.ReadFile(index)
	if string(b) != "// 我自己的脚本" {
		t.Errorf("已有脚本被覆盖了: %s", b)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ---- M2-09 / M2-10：require 的路径解析 ----

func TestResolveModule(t *testing.T) {
	dir := t.TempDir()
	root := WebRoot(dir)
	mustWrite(t, filepath.Join(root, "lib", "util.js"), "module.exports = {};")
	mustWrite(t, filepath.Join(root, "lib", "index.js"), "module.exports = {};")
	mustWrite(t, filepath.Join(root, "api", "users.js"), "")
	mustWrite(t, filepath.Join(root, "index.js"), "")

	cases := []struct{ from, spec, wantRel string }{
		{"api/users.js", "../lib/util", "lib/util.js"},
		{"api/users.js", "../lib/util.js", "lib/util.js"},
		{"api/users.js", "../lib", "lib/index.js"},
		{"index.js", "./lib/util", "lib/util.js"},
		{"api/users.js", "./users.js", "api/users.js"},
	}
	for _, c := range cases {
		_, rel, err := ResolveModule(root, c.from, c.spec)
		if err != nil {
			t.Errorf("%s require %q 失败: %v", c.from, c.spec, err)
			continue
		}
		if rel != c.wantRel {
			t.Errorf("%s require %q → %s，期望 %s", c.from, c.spec, rel, c.wantRel)
		}
	}

	// 越界：根目录再往上就没有了
	for _, c := range []struct{ from, spec string }{
		{"index.js", "../x.js"},
		{"index.js", "../../etc/passwd"},
		{"api/users.js", "../../../x.js"},
	} {
		if _, _, err := ResolveModule(root, c.from, c.spec); !errors.Is(err, ErrForbidden) {
			t.Errorf("%s require %q 的错误是 %v，期望 ErrForbidden", c.from, c.spec, err)
		}
	}

	// 裸模块名与反斜杠一律拒
	if _, _, err := ResolveModule(root, "index.js", "lodash"); err == nil {
		t.Error("裸模块名应该被拒")
	}
	if _, _, err := ResolveModule(root, "index.js", "./a\\b"); !errors.Is(err, ErrForbidden) {
		t.Error("反斜杠应该被判越界")
	}

	// 找不到
	if _, _, err := ResolveModule(root, "index.js", "./nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("不存在的模块错误是 %v，期望 ErrNotFound", err)
	}
}

// ---- M3-05：类型声明 ----

func TestWriteDTS(t *testing.T) {
	dir := t.TempDir()
	root := WebRoot(dir)
	if err := EnsureWorkspace(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "gojs.d.ts")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("声明文件没生成: %v", err)
	}
	// 声明里写的东西必须是真的实现了的（抽查几个）
	for _, want := range []string{"declare const db", "begin(): GojsTx", "declare function fetch", "insertMany"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("声明里缺少 %q", want)
		}
	}

	// 用户的改动不能被冲掉
	mustWrite(t, path, "// 我自己的声明")
	if err := EnsureWorkspace(dir); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if string(b) != "// 我自己的声明" {
		t.Errorf("用户改过的声明被覆盖了: %s", b)
	}

	// 我们的旧版本要被刷新（跟着版本走）
	mustWrite(t, path, dtsMarker+"\n// 旧内容")
	if err := EnsureWorkspace(dir); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if string(b) != FullDTS(nil) {
		t.Error("带标记的旧声明应被刷新成当前版本")
	}
}

// 绝对路径不能当成「站点内的相对名字」：`/etc/passwd` 以前会被 Clean 掉前导
// 斜杠，变成站点根下的 etc/passwd 并被真的建出来 —— 用户填错了盘符路径，
// 却在站点里多出一个莫名其妙的目录。
func TestResolveNewFileRejectsAbsPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "web")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/etc/passwd", "/index.js", "C:/x.js", "c://x.js", "D:y.js"} {
		if _, err := ResolveNewFile(root, p); !errors.Is(err, ErrAbsPath) {
			t.Errorf("%q 应报 ErrAbsPath，实际 %v", p, err)
		}
	}
	// 反斜杠走既有的越界判定，同样是拒绝（提示语不同而已）
	if _, err := ResolveNewFile(root, `a\b.js`); !errors.Is(err, ErrForbidden) {
		t.Errorf(`反斜杠应报 ErrForbidden，实际 %v`, err)
	}
	// 正常相对路径不受影响
	if _, err := ResolveNewFile(root, "api/users.js"); err != nil {
		t.Errorf("正常的相对路径被拒了：%v", err)
	}
}

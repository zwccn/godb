package gojs

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// 脚本目录与路由的约定：
//
//	<数据目录>/web/index.js        →  /app/index
//	<数据目录>/web/api/users.js    →  /app/api/users
//
// 脚本目录跟着数据目录走，不像控制台前端那样打进二进制 —— 脚本是用户的东西，
// 备份、迁移、git 管理都该跟着数据走。

var (
	// ErrForbidden 表示路径越界（含 ".."、反斜杠、符号链接逃逸）。
	// 单独一个错误是为了让 HTTP 层回 403 而不是 404：越界是"你试图访问不该
	// 访问的地方"，和"文件不存在"性质不同，混在一起会掩盖攻击尝试。
	ErrForbidden = errors.New("gojs: 路径越界")
	// ErrNotFound 表示脚本文件不存在。
	ErrNotFound = errors.New("gojs: 脚本不存在")
)

// WebRoot 返回脚本根目录。
func WebRoot(dataDir string) string {
	return filepath.Join(dataDir, "web")
}

// sampleScript 是首次启动时放的示例。
//
// 内容刻意只有一行：让用户第一次访问 /app/index 就能看到「我改这个文件就行」。
const sampleScript = `// gojs 示例脚本：访问 http://127.0.0.1:8080/app/index 就能看到下面这行字。
// 改完保存，下次请求即生效，不用重启。
Response.Text("hello from gojs");
`

// EnsureWorkspace 建好 web/ 目录，并在里面没有脚本时放一个示例。
//
// 只在目录为空（或 index.js 不存在）时写示例，绝不覆盖用户已有的文件。
func EnsureWorkspace(dataDir string) error {
	root := WebRoot(dataDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	index := filepath.Join(root, "index.js")
	if _, err := os.Stat(index); err == nil {
		return nil // 已有 index.js，什么都不做
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(index, []byte(sampleScript), 0o644)
}

// ResolveScript 把 URL 路径映射到磁盘上的脚本文件。
//
// urlPath 是**已经去掉 /app/ 前缀**的部分（可能是空串，表示 /app/ 本身）。
// 返回绝对路径；越界返回 ErrForbidden，不存在返回 ErrNotFound。
//
// 这里是整个 JS 应用的安全边界：脚本能读什么，完全由这个函数决定。所以判断
// 分三层，任何一层没过就拒绝 —— 只靠 path.Clean 是不够的：
//
//	1. 原始路径里出现 ".." / "\" / NUL 直接拒（Clean 会把 "../x" 变成 "/x"，
//	   看着合法，但那是一次越界尝试，应该报出来而不是悄悄纠正）
//	2. 拼接后再确认结果仍在 webRoot 之下（防止 Join 的边界行为）
//	3. 解析符号链接后**再确认一次**（web/link → /etc 这种绕过）
func ResolveScript(webRoot, urlPath string) (string, error) {
	if err := checkRawPath(urlPath); err != nil {
		return "", err
	}

	// 规范化：补前导 /、消掉重复斜杠和 "." 段
	clean := path.Clean("/" + urlPath)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || clean == "." {
		clean = "index"
	}
	if !strings.HasSuffix(clean, ".js") {
		clean += ".js"
	}

	root, err := filepath.Abs(webRoot)
	if err != nil {
		return "", err
	}
	full := filepath.Join(root, filepath.FromSlash(clean))

	if !within(root, full) {
		return "", ErrForbidden
	}

	st, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", err
	}
	if st.IsDir() {
		// /app/subdir 不该把目录跑起来
		return "", ErrNotFound
	}

	// 符号链接：解析真实路径后再比一次。
	// web/link.js → /etc/passwd 这种，前两层都拦不住。
	realRoot, errRoot := filepath.EvalSymlinks(root)
	realFull, errFull := filepath.EvalSymlinks(full)
	if errRoot == nil && errFull == nil && !within(realRoot, realFull) {
		return "", ErrForbidden
	}

	return full, nil
}

// checkRawPath 检查未规范化的路径串。
func checkRawPath(p string) error {
	if strings.ContainsRune(p, 0) {
		return ErrForbidden
	}
	// URL 路径里不该出现反斜杠：在 Windows 上它会被当成目录分隔符，
	// 而 "/app/..\config.json" 在 Unix 规则下看起来只是一段普通文件名。
	if strings.ContainsRune(p, '\\') {
		return ErrForbidden
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return ErrForbidden
		}
	}
	return nil
}

// within 判断 child 是否在 root 之内（root 自身也算）。
func within(root, child string) bool {
	rel, err := filepath.Rel(root, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	// .. 开头说明跑到外面去了；Windows 下 Rel 可能返回带卷符的绝对路径
	if strings.HasPrefix(rel, "..") {
		return false
	}
	return !filepath.IsAbs(rel)
}

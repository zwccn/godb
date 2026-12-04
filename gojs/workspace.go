package gojs

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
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
	// ErrAbsPath 表示给了绝对路径。`/etc/passwd` 这种在 URL 语境里是「站点根下的
	// etc/passwd」，但作为「新建文件」的路径就是用户把磁盘路径填错了 —— 静默
	// 归一化会在站点里凭空建出一个 etc 目录，所以单独报错，好给一句人话。
	ErrAbsPath = errors.New("gojs: 路径不能是绝对的")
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

// jsconfigMarker 是 jsconfig.json 的标记行，规则与 d.ts 一致：带标记才覆盖。
const jsconfigMarker = "// jsconfig.json —— 由 godb 自动生成，请勿手工修改（改了会在下次启动时被覆盖）"

// jsconfig 让编辑器把 web/ 当一个 JS 工程来看。
//
// 没有它，VS Code 打开单个 .js 文件时不会主动读同目录的 gojs.d.ts，
// 补全和类型检查都用不上 —— 生成了声明文件却不给编辑器指路，等于白生成。
const jsconfig = jsconfigMarker + `
{
  // 脚本是 .js，类型来自同目录的 gojs.d.ts。
  // checkJs 打开后，拼错的列名、用错的参数会在编辑器里直接标红。
  "compilerOptions": {
    "target": "es2020",
    "module": "none",
    "checkJs": true,
    "allowJs": true,
    "noEmit": true,
    "strict": false
  },
  "include": ["**/*.js", "gojs.d.ts"]
}
`

// WriteJSConfig 写 jsconfig.json（规则与 WriteDTS 相同：用户的文件一个字节都不碰）。
func WriteJSConfig(webRoot string) error {
	path := filepath.Join(webRoot, "jsconfig.json")
	b, err := os.ReadFile(path)
	if err == nil {
		if !strings.HasPrefix(string(b), jsconfigMarker) {
			return nil // 用户自己的配置
		}
		if string(b) == jsconfig {
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(path, []byte(jsconfig), 0o644)
}

// EnsureWorkspace 建好 web/ 目录，并在里面没有脚本时放一个示例。
//
// 只在目录为空（或 index.js 不存在）时写示例，绝不覆盖用户已有的文件。
// 类型声明 gojs.d.ts 每次启动都会对齐（它有我们的标记时才会被刷新）。
func EnsureWorkspace(dataDir string) error {
	root := WebRoot(dataDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	// 声明文件先写：即使 web/ 里已经有用户脚本，也要保证编辑器能补全
	if err := WriteDTS(root); err != nil {
		return err
	}
	if err := WriteJSConfig(root); err != nil {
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

// isAbsPath 认「/ 开头」「\ 开头」和 Windows 盘符。
//
// 不用 filepath.IsAbs：在 Windows 上它对 `/etc/passwd` 返回 false（没有盘符），
// 而这正是最容易被误填进来的一种。
func isAbsPath(p string) bool {
	if p == "" {
		return false
	}
	if p[0] == '/' || p[0] == '\\' {
		return true
	}
	if len(p) >= 2 && p[1] == ':' {
		c := p[0]
		return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	return false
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

// ResolveModule 把 require 的实参解析成磁盘文件（M2-09 / M2-10）。
//
// fromRel 是**发起 require 的那个脚本**相对 web/ 的路径（"api/users.js"），
// spec 是实参原文（"./util"、"../lib/db.js"）。返回绝对路径与规范化后的相对名
// （相对名用于报错定位和模块缓存键，也保证 /app 与 require 看到的是同一套名字）。
//
// 和 ResolveScript 的差别只有一条：这里允许 ".."，因为 web/api/x.js 引用
// web/lib/y.js 只能这么写。但"落在 web/ 之内"这条底线一样守 —— 所以不用
// path.Clean 一把梭（它会把 "../../etc/passwd" 悄悄夹回根目录，看着合法），
// 而是逐段走，越界就报 403。
func ResolveModule(webRoot, fromRel, spec string) (string, string, error) {
	if strings.ContainsRune(spec, 0) || strings.ContainsRune(spec, '\\') {
		return "", "", ErrForbidden
	}
	if !strings.HasPrefix(spec, "./") && !strings.HasPrefix(spec, "../") {
		return "", "", fmt.Errorf(
			"gojs: require 只支持相对路径（./x 或 ../x），不支持 %q —— 没有 node_modules", spec)
	}

	// 逐段消解 ".."，越界立刻拒
	segments := append([]string{}, splitSegs(path.Dir(path.Clean("/"+fromRel)))...)
	for _, seg := range splitSegs(spec) {
		switch seg {
		case "", ".":
		case "..":
			if len(segments) == 0 {
				return "", "", ErrForbidden
			}
			segments = segments[:len(segments)-1]
		default:
			segments = append(segments, seg)
		}
	}
	if len(segments) == 0 {
		return "", "", ErrNotFound
	}
	clean := strings.Join(segments, "/")

	root, err := filepath.Abs(webRoot)
	if err != nil {
		return "", "", err
	}

	// 省略扩展名与目录回落，和 Node 的最小一致：./x → x.js → x/index.js
	candidates := []string{clean}
	if !strings.HasSuffix(clean, ".js") {
		candidates = []string{clean + ".js", clean + "/index.js"}
	}
	for _, c := range candidates {
		full := filepath.Join(root, filepath.FromSlash(c))
		if !within(root, full) {
			return "", "", ErrForbidden
		}
		st, err := os.Stat(full)
		if err != nil || st.IsDir() {
			continue
		}
		realRoot, errRoot := filepath.EvalSymlinks(root)
		realFull, errFull := filepath.EvalSymlinks(full)
		if errRoot == nil && errFull == nil && !within(realRoot, realFull) {
			return "", "", ErrForbidden
		}
		return full, c, nil
	}
	return "", "", ErrNotFound
}

func splitSegs(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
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

// paramFilePattern 匹配路径参数文件名：`[id].js`。
//
// 为什么用文件名而不是"在脚本里写路由表"：gojs 的模型是"文件即路由"，
// 加一张路由表就变成了两套规则（文件一套、路由表一套），谁先谁后要解释半天。
// `[id].js` 一眼能看出"这一段是变量"。
var paramFilePattern = regexp.MustCompile(`^\[([A-Za-z_][A-Za-z0-9_]*)\]\.js$`)

// ResolveRoute 解析 URL 路径，返回脚本文件与路径参数。
//
// 查找顺序只有两条，且是"先精确、后模板"：
//
//	/app/api/users/42  →  web/api/users/42.js        （精确文件）
//	                   →  web/api/users/[id].js      （参数文件，id = "42"）
//
// 只支持**最后一段**作为参数：`/app/api/users/42/posts` 这种要参数在中间的，
// 得往上再套目录（web/api/users/[id]/posts.js），真到那一步就该考虑改成
// 查询串传参了（`?userId=42`），不必让路由规则长成框架。

// isModulePath 判断这条请求路径落在模块目录里。
// 只认根下的 lib/：api/lib/x.js 仍然可以是接口（那是"这个接口的私有实现"）。
func isModulePath(urlPath string) bool {
	clean := strings.TrimPrefix(path.Clean("/"+urlPath), "/")
	return clean == "lib" || strings.HasPrefix(clean, "lib/")
}

func ResolveRoute(webRoot, urlPath string) (string, map[string]string, error) {
	// lib/ 是模块目录：里面的文件给 require 用，不挂路由。
	// 不排除的话 /app/lib/reply 能直接访问到内部工具函数 —— 既是暴露面，
	// 也让脚本列表里多出一堆"看着像接口其实不是"的行。
	// require 走的是 ResolveModule，和这里不是一条路，所以照常可用。
	if isModulePath(urlPath) {
		return "", nil, ErrNotFound
	}
	file, err := ResolveScript(webRoot, urlPath)
	if err == nil {
		return file, nil, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return "", nil, err
	}

	// 规范化后切段：路径安全已经由 checkRawPath 在 ResolveScript 里查过一遍，
	// 这里只用来定位"父目录 + 最后一段"。
	clean := path.Clean("/" + urlPath)
	segs := splitSegs(clean)
	if len(segs) == 0 {
		return "", nil, ErrNotFound
	}
	dir := strings.Join(segs[:len(segs)-1], "/")
	last := segs[len(segs)-1]

	// 父目录本身也可能不存在（比如 /app/a/b/c 但只有 a/），ReadDir 报错就是没匹配
	entries, err := os.ReadDir(filepath.Join(webRoot, filepath.FromSlash(dir)))
	if err != nil {
		return "", nil, ErrNotFound
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := paramFilePattern.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		// 用拼出来的相对路径再走一遍 ResolveScript：三层安全检查（含符号链接）
		// 原样复用，不在这里重写一份。
		full, err := ResolveScript(webRoot, path.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		return full, map[string]string{m[1]: last}, nil
	}
	return "", nil, ErrNotFound
}

// SiteRoot 返回某个站点的脚本根：<数据目录>/web/<站点>/
//
// 站点只有 HTTP 概念（见 docs/godb 多站点设计.md）：每个站点一套脚本 + 一套
// 静态资源（站点根下的 wwwroot/）。老布局（脚本直接放在 <数据目录>/web/）会在
// 启动时被迁进 web/default/。
func SiteRoot(dataDir, site string) string {
	if site == "" {
		site = "default"
	}
	return filepath.Join(dataDir, "web", site)
}

// EnsureSiteWorkspace 建好某个站点的目录，并按需放示例脚本与声明文件。
//
// 和 EnsureWorkspace 的区别只有"根在哪"：这里根是站点目录，所以 d.ts、jsconfig、
// 示例脚本都落在站点里 —— 不同站点的脚本互不可见。
func EnsureSiteWorkspace(siteRoot string) error {
	if err := os.MkdirAll(siteRoot, 0o755); err != nil {
		return err
	}
	if err := WriteDTS(siteRoot); err != nil {
		return err
	}
	if err := WriteJSConfig(siteRoot); err != nil {
		return err
	}
	index := filepath.Join(siteRoot, "index.js")
	if _, err := os.Stat(index); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(index, []byte(sampleScript), 0o644)
}

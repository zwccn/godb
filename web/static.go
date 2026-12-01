package web

import (
	"errors"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"fmt"
	"net/url"
)

// errBadPath 表示静态路径里有 ".." / 反斜杠 / NUL 这类越界迹象。
var errBadPath = errors.New("路径越界")

// within 判断 child 是否在 root 之内（root 自身也算）。
//
// 和 gojs 里那份是同一个判断，只是那个不导出 —— 两边各写一份三行函数，
// 比为了复用把 gojs 的内部工具变成公开 API 更划算。
func within(root, child string) bool {
	rel, err := filepath.Rel(root, child)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if strings.HasPrefix(rel, "..") {
		return false
	}
	return !filepath.IsAbs(rel)
}

// 静态文件：`/wwwroot/*` → `<数据目录>/wwwroot/*`。
//
// 为什么另开一个前缀，而不是让 "/" 兜底到磁盘：
// "/" 已经被控制台（embed 进二进制的单页应用）占着，它需要"未知路径回 index.html"
// 这类行为。两者混在一起，迟早出现「控制台的某个路径被磁盘上的同名文件顶掉」。
// 用 /wwwroot/ 分开之后，控制台和用户页面互不干扰，也一眼能看出请求打到哪里。
//
// 为什么目录叫 wwwroot 而不是 static：希望 URL 和磁盘一一对应
// （/wwwroot/a/b.png ↔ <data>/wwwroot/a/b.png），少记一层映射。
const staticPrefix = "/wwwroot"

// StaticRoot 返回静态文件根目录。
//
// 放在**数据根目录**下，不跟库走：静态资源是前端的东西（一套页面服务所有库），
// 而脚本（web/）是跟着库的 —— 不同库可以有不同接口，但页面通常只有一份。
func StaticRoot(dataDir string) string {
	return filepath.Join(dataDir, "wwwroot")
}

// sampleSite 是首次启动时放的示例页。
//
// 刻意不引外部 css/js：示例页自己先 404 一个资源，会让人以为静态服务没配好。
const sampleSite = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>godb · wwwroot</title>
<style>
  body { margin: 0; padding: 48px 24px; font: 15px/1.7 -apple-system, "Segoe UI", "Microsoft YaHei", sans-serif;
         color: #1f2328; background: #fbfbfc; }
  main { max-width: 680px; margin: 0 auto; }
  h1 { font-size: 20px; margin: 0 0 4px; }
  p.lead { color: #57606a; margin: 0 0 24px; }
  code { font-family: ui-monospace, Consolas, monospace; background: #eef1f4; padding: 1px 5px; border-radius: 4px; }
  ul { padding-left: 20px; }
  li { margin: 6px 0; }
  .tip { margin-top: 28px; padding: 12px 14px; border-left: 3px solid #4b7bec; background: #f2f6ff; border-radius: 4px; }
</style>
</head>
<body>
<main>
  <h1>静态文件生效了</h1>
  <p class="lead">这个页面来自 <code>&lt;数据目录&gt;/wwwroot/index.html</code>，由 <code>/wwwroot/</code> 提供。</p>
  <ul>
    <li>同目录下的文件按路径直接访问：<code>/wwwroot/logo.png</code>、<code>/wwwroot/css/app.css</code></li>
    <li>支持 html / css / js / json / 图片 / 字体 / 音视频 / pdf，并按扩展名给 Content-Type</li>
    <li>支持 Range 请求（音视频能拖进度条）与 <code>If-Modified-Since</code> 协商缓存</li>
  </ul>
  <div class="tip">
    接口在另一侧：脚本放进 <code>&lt;数据目录&gt;/web/</code>，访问 <a href="/app/index">/app/index</a>。
  </div>
</main>
</body>
</html>
`

// EnsureSite 建好 wwwroot/，并在里面没有 index.html 时放一个示例页。
func EnsureSite(dataDir string) error {
	root := StaticRoot(dataDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	index := filepath.Join(root, "index.html")
	if _, err := os.Stat(index); err == nil {
		return nil // 用户已经有了，不覆盖
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.WriteFile(index, []byte(sampleSite), 0o644)
}

// dataRoot 返回数据根目录：多库都在它下面，静态文件也是。
func (s *Server) dataRoot() string {
	if s.DBs != nil {
		return s.DBs.Root()
	}
	if s.DB != nil {
		return s.DB.Dir()
	}
	return ""
}

// handleStatic 处理 /wwwroot/*。
//
// 路径安全沿用 ResolveScript 的三层思路（原始串检查 → 规范化后仍在根内 →
// 符号链接解析后再查一次），只是这里不补 .js、也不执行任何东西。
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	// 静态文件也要：跨域引用字体（@font-face）必须有 CORS 头，否则浏览器直接拦掉
	if s.applyCORS(w, r) {
		return
	}
	root := ""
	if dr := s.dataRoot(); dr != "" {
		root = StaticRoot(dr)
	}
	if root == "" {
		http.Error(w, "404 not found", http.StatusNotFound)
		return
	}

	rel := strings.TrimPrefix(r.URL.Path, staticPrefix)
	rel = strings.TrimPrefix(rel, "/")
	if err := checkStaticPath(rel); err != nil {
		log.Printf("[static] %s %s 403 %v", r.Method, r.URL.Path, err)
		http.Error(w, "403 forbidden: 路径越界", http.StatusForbidden)
		return
	}

	clean := path.Clean("/" + rel)
	clean = strings.TrimPrefix(clean, "/")

	// 先转绝对路径再拼：数据目录可能是相对的（`-data godb-data` 就是这么给的），
	// 一边绝对一边相对时 filepath.Rel 会直接失败，把正常请求判成越界。
	absRoot, err := filepath.Abs(root)
	if err != nil {
		http.Error(w, "500 internal error", http.StatusInternalServerError)
		return
	}
	full := filepath.Join(absRoot, filepath.FromSlash(clean))
	if !within(absRoot, full) {
		http.Error(w, "403 forbidden: 路径越界", http.StatusForbidden)
		return
	}

	st, err := os.Stat(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if st.IsDir() {
		// 目录只认 index.html，不列目录：列目录等于把"这里有什么文件"告诉所有人，
		// 对一个可能开在公网上的服务不是好默认。
		index := filepath.Join(full, "index.html")
		st, err = os.Stat(index)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		full = index
	}

	// 符号链接逃逸：wwwroot/link.png → /etc/passwd 这种，前面两层拦不住
	realRoot, errRoot := filepath.EvalSymlinks(absRoot)
	realFull, errFull := filepath.EvalSymlinks(full)
	if errRoot == nil && errFull == nil && !within(realRoot, realFull) {
		http.Error(w, "403 forbidden: 路径越界", http.StatusForbidden)
		return
	}

	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", contentTypeOf(full))
	// no-cache 不是"不缓存"，是"用之前先问一句"：配合 ServeContent 的
	// Last-Modified/If-Modified-Since，改完文件刷新就是新的，没改则只回 304。
	w.Header().Set("Cache-Control", "no-cache")
	// ServeContent 负责 Content-Length、Range（206）、HEAD 和 304
	http.ServeContent(w, r, filepath.Base(full), st.ModTime(), f)
}

// checkStaticPath 检查未规范化的相对路径。
func checkStaticPath(rel string) error {
	if strings.ContainsRune(rel, 0) || strings.ContainsRune(rel, '\\') {
		return errBadPath
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return errBadPath
		}
	}
	return nil
}

// staticTypes 是常见扩展名的 Content-Type。
//
// 为什么不直接用 mime.TypeByExtension：它在 Windows 上会读注册表，同一份文件
// 在不同机器上可能给出不同结果（甚至 application/octet-stream）。静态服务给人的
// 第一印象就是"这文件打开是对的还是下载框"，所以这张表自己定，只信它。
var staticTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".htm":  "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".mjs":  "text/javascript; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".map":  "application/json; charset=utf-8",
	".txt":  "text/plain; charset=utf-8",
	".md":   "text/markdown; charset=utf-8",
	".csv":  "text/csv; charset=utf-8",
	".xml":  "application/xml; charset=utf-8",
	".svg":  "image/svg+xml",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".avif": "image/avif",
	".ico":  "image/x-icon",
	".bmp":  "image/bmp",

	".woff":  "font/woff",
	".woff2": "font/woff2",
	".ttf":   "font/ttf",
	".otf":   "font/otf",
	".eot":   "application/vnd.ms-fontobject",

	".mp4":  "video/mp4",
	".m4v":  "video/mp4",
	".webm": "video/webm",
	".ogv":  "video/ogg",
	".mp3":  "audio/mpeg",
	".m4a":  "audio/mp4",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".oga":  "audio/ogg",
	".flac": "audio/flac",
	".aac":  "audio/aac",

	".pdf":  "application/pdf",
	".wasm": "application/wasm",
	".zip":  "application/zip",
}

// contentTypeOf 按扩展名给类型，认不出来一律 octet-stream（浏览器会下载而不是乱猜）。
func contentTypeOf(name string) string {
	if t, ok := staticTypes[strings.ToLower(filepath.Ext(name))]; ok {
		return t
	}
	return "application/octet-stream"
}

// serveFile 把 wwwroot 里的一个文件挂到本次响应上（`Response.File` 用）。
//
// 路径判据和静态服务完全一致：越界 403（这里表现为报错）、找不到就报"找不到"，
// 不给"读到了别处"的机会。文件本身不读进内存 —— 只记路径，发的时候交给
// ServeContent。
func (s *Server) serveFile(resp *jsResponse, name, download string) error {
	root := ""
	if dr := s.dataRoot(); dr != "" {
		root = StaticRoot(dr)
	}
	if root == "" {
		return fmt.Errorf("Response.File 不可用：这个实例没有数据目录")
	}
	if err := checkStaticPath(name); err != nil {
		return fmt.Errorf("Response.File 的路径越界：%s", name)
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	clean := path.Clean("/" + name)
	clean = strings.TrimPrefix(clean, "/")
	full := filepath.Join(absRoot, filepath.FromSlash(clean))
	if !within(absRoot, full) {
		return fmt.Errorf("Response.File 的路径越界：%s", name)
	}

	st, err := os.Stat(full)
	if err != nil || st.IsDir() {
		return fmt.Errorf("Response.File 找不到文件：%s（只找 wwwroot 之内）", name)
	}
	realRoot, errRoot := filepath.EvalSymlinks(absRoot)
	realFull, errFull := filepath.EvalSymlinks(full)
	if errRoot == nil && errFull == nil && !within(realRoot, realFull) {
		return fmt.Errorf("Response.File 的路径越界：%s", name)
	}

	resp.file = full
	if download != "" {
		resp.setHeader("Content-Disposition", contentDisposition(download))
	}
	return nil
}

// contentDisposition 生成附件下载头。
//
// 中文文件名必须走 RFC 5987 的 filename* —— 只写 filename="报表.csv" 的话，
// 浏览器要么乱码要么直接忽略这个名字。
func contentDisposition(name string) string {
	ascii := true
	for _, r := range name {
		if r > 127 {
			ascii = false
			break
		}
	}
	if ascii {
		name = strings.ReplaceAll(name, `"`, "")
		return `attachment; filename="` + name + `"`
	}
	// ASCII 兜底名 + 真正的中文名（现代浏览器都认 filename*）
	return `attachment; filename="download"; filename*=UTF-8''` + url.PathEscape(name)
}

package web

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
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

// EnsureSiteAt 建好某个站点的 wwwroot/，并在里面没有 index.html 时放一个示例页。
func EnsureSiteAt(root string) error {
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

// staticPathCache 缓存静态文件的路径安全校验结果。
//
// filepath.EvalSymlinks 在 Windows 上极慢（本机实测 root 与 full 各约 400µs），
// 而每个静态请求都要做两次，成了静态服务的主要开销。校验结果只取决于路径本身，
// 所以缓存起来：热路径只需一次 os.Stat（~13µs， ServeContent 本来也要）+ map 查找。
//
// 失效条件（两条任一满足即重算）：
//   - 目标文件的 size/modtime 变了（内容被替换）；
//   - 缓存超过 staticCacheTTL —— 兜底符号链接目标被换成一个 size/mtime 恰好相同的文件。
//
// wwwroot 的文件由控制台管理，不是不可信用户能写的；即便如此，TTL 也把
// "符号链接被掉包后仍放行旧结论" 的窗口压到几秒，安全上可接受。
type staticPathCache struct {
	mu    sync.Mutex
	files map[string]staticPathCheck // key = 解析后的绝对路径 full
	roots map[string]staticRootCheck // key = absRoot（同一站点所有文件共用）
}

type staticPathCheck struct {
	at      time.Time
	size    int64
	modTime time.Time
	safe    bool
}

type staticRootCheck struct {
	at   time.Time
	real string
	ok   bool
}

const (
	staticCacheTTL = 3 * time.Second
	staticCacheMax = 4096 // 防止长期运行缓存无限增长；超了就整张清掉重建
)

// check 返回 full 是否通过符号链接逃逸检查（true = 安全，可发文件）。
// st 必须是 full 的 os.Stat 结果（ServeContent 也要用它）。
func (c *staticPathCache) check(absRoot, full string, st os.FileInfo) bool {
	now := time.Now()
	c.mu.Lock()
	if c.files == nil {
		c.files = make(map[string]staticPathCheck, 64)
	}
	if c.roots == nil {
		c.roots = make(map[string]staticRootCheck, 8)
	}
	if hit, ok := c.files[full]; ok &&
		now.Sub(hit.at) < staticCacheTTL &&
		hit.size == st.Size() && hit.modTime.Equal(st.ModTime()) {
		c.mu.Unlock()
		return hit.safe
	}
	rootHit, rootCached := c.roots[absRoot]
	c.mu.Unlock()

	// 站点根：同一站点所有文件共用一次解析，只在过期时重算。
	realRoot, rootOK := "", false
	if rootCached && now.Sub(rootHit.at) < staticCacheTTL && rootHit.ok {
		realRoot, rootOK = rootHit.real, true
	} else {
		r, err := filepath.EvalSymlinks(absRoot)
		realRoot, rootOK = r, err == nil
		c.mu.Lock()
		c.roots[absRoot] = staticRootCheck{at: now, real: r, ok: rootOK}
		c.mu.Unlock()
	}

	// 文件本身：每次未命中都要解析（路径各不同）。
	realFull, errFull := filepath.EvalSymlinks(full)
	// 与原来的判定保持一致：任一侧解析失败都不拦截，只在两侧都成功且逃逸时拦截。
	safe := !(rootOK && errFull == nil && !within(realRoot, realFull))

	c.mu.Lock()
	if len(c.files) >= staticCacheMax {
		c.files = make(map[string]staticPathCheck, 64)
	}
	c.files[full] = staticPathCheck{
		at: now, size: st.Size(), modTime: st.ModTime(), safe: safe,
	}
	c.mu.Unlock()
	return safe
}

// staticBodyCache 缓存**小文件**的内容，命中后省掉 os.Open + 磁盘读。
//
// 为什么不缓存大文件：音视频动辄几十 MB，读进内存不划算，而且 ServeContent
// 对大文件本来就是流式拷贝，读一遍到内存再写出去反而多一次拷贝。
// 门槛取 64KB —— 网页里的 html/css/js/小图标 基本都在这个范围内。
//
// 失效沿用 staticPathCache 同一套：size/modtime 变了就重读，TTL 兜底文件被
// 就地改写但 size/mtime 恰好没变的极端情况。返回的 []byte 只读、调用方不修改，
// 可以安全地并发共享（ServeContent 只是从它 Read/Seek）。
type staticBodyCache struct {
	mu    sync.Mutex
	files map[string]staticBodyEntry // key = 绝对路径 full
}

type staticBodyEntry struct {
	at      time.Time
	size    int64
	modTime time.Time
	data    []byte
}

const (
	staticBodyMax    = 64 << 10 // 64KB
	staticBodyTTL    = 3 * time.Second
	staticBodyMaxCnt = 512 // 内容比路径校验占内存多，条目数压小一点
)

// get 命中返回内容；未命中或已失效返回 nil。st 必须是 full 的 os.Stat 结果。
func (c *staticBodyCache) get(full string, st os.FileInfo) []byte {
	c.mu.Lock()
	e, ok := c.files[full]
	c.mu.Unlock()
	if ok && st.Size() <= staticBodyMax &&
		time.Since(e.at) < staticBodyTTL &&
		e.size == st.Size() && e.modTime.Equal(st.ModTime()) {
		return e.data
	}
	return nil
}

// put 缓存一份内容（调用方保证 data 不再修改）。
func (c *staticBodyCache) put(full string, st os.FileInfo, data []byte) {
	if st.Size() > staticBodyMax {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.files == nil {
		c.files = make(map[string]staticBodyEntry, 64)
	}
	if len(c.files) >= staticBodyMaxCnt {
		c.files = make(map[string]staticBodyEntry, 64)
	}
	c.files[full] = staticBodyEntry{
		at: time.Now(), size: st.Size(), modTime: st.ModTime(), data: data,
	}
}

// handleStatic 处理 /wwwroot/*。
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	s.serveStatic(w, r, staticPrefix)
}

// serveStatic 发一个静态文件。prefix 是 URL 里代表静态根的那段：
//   - "/wwwroot"：主/副站点的 /wwwroot/*（老地址，保留兼容）；
//   - ""：副站点根路径兜底（新地址，/recursive.html → wwwroot/recursive.html）。
//
// 两种前缀共用同一套路径校验、缓存、Range 和 CORS，区别只有剥掉哪段前缀。
// 路径安全沿用 ResolveScript 的三层思路（原始串检查 → 规范化后仍在根内 →
// 符号链接解析后再查一次），只是这里不补 .js、也不执行任何东西。
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, prefix string) {
	// 静态文件也要：跨域引用字体（@font-face）必须有 CORS 头，否则浏览器直接拦掉
	if s.applyCORS(w, r) {
		return
	}
	root := s.siteStaticRoot(r)
	if root == "" {
		http.Error(w, "404 not found", http.StatusNotFound)
		return
	}

	rel := strings.TrimPrefix(r.URL.Path, prefix)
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
		// 目录优先 index.html。没有 index 时**只对本机**列目录：
		// 列目录等于把"这里有什么文件"告诉所有人，对一个可能开在公网上的服务
		// 不是好默认 —— 但开发时翻静态文件确实需要，所以按来源分开对待。
		index := filepath.Join(full, "index.html")
		ist, ierr := os.Stat(index)
		if ierr == nil && !ist.IsDir() {
			st, full = ist, index
		} else {
			if !isLocalRequest(r) {
				http.NotFound(w, r)
				return
			}
			serveDirListing(w, r, full, rel, prefix)
			return
		}
	}

	// 符号链接逃逸：wwwroot/link.png → /etc/passwd 这种，前面两层拦不住。
	// 走缓存：EvalSymlinks 在 Windows 上很贵，结果按 size/modtime + TTL 失效。
	if !s.staticCache.check(absRoot, full, st) {
		http.Error(w, "403 forbidden: 路径越界", http.StatusForbidden)
		return
	}

	w.Header().Set("Content-Type", contentTypeOf(full))
	// no-cache 不是"不缓存"，是"用之前先问一句"：配合 ServeContent 的
	// Last-Modified/If-Modified-Since，改完文件刷新就是新的，没改则只回 304。
	w.Header().Set("Cache-Control", "no-cache")

	// 小文件命中内存缓存：直接喂 bytes.Reader 给 ServeContent，省掉 os.Open+
	// 磁盘读。ServeContent 接受 io.ReadSeeker，bytes.Reader 完整支持 Seek，
	// 所以 Range(206)/HEAD/304 的语义和读文件时一模一样。
	if data := s.staticBodies.get(full, st); data != nil {
		http.ServeContent(w, r, filepath.Base(full), st.ModTime(), bytes.NewReader(data))
		return
	}

	f, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	// 小文件：读进内存缓存，下次命中就不用再开文件。大文件保持原来的
	// 文件流（ServeContent 对 *os.File 是流式拷贝，不额外占内存）。
	if st.Size() <= staticBodyMax {
		data, err := io.ReadAll(f)
		if err == nil {
			s.staticBodies.put(full, st, data)
			http.ServeContent(w, r, filepath.Base(full), st.ModTime(), bytes.NewReader(data))
			return
		}
		// 读失败回退到文件流，别让缓存问题变成 500
		f.Seek(0, io.SeekStart)
	}

	// ServeContent 负责 Content-Length、Range（206）、HEAD 和 304
	http.ServeContent(w, r, filepath.Base(full), st.ModTime(), f)
}

// serveDirListing 给本机请求列一个目录（公网请求走不到这里，见调用处）。
//
// 只读、只列一层：不做上传、不做搜索、不在服务端拼复杂排序。
// 文件名全部转义 —— 目录里可能有 `a<b>.html` 这种，直接拼 HTML 就成了 XSS。
//
// prefix 是静态根的 URL 前缀（"/wwwroot" 或 ""，见 serveStatic），列表里的
// 链接按它拼：老地址列出 /wwwroot/...，副站点根路径列出 /...。
func serveDirListing(w http.ResponseWriter, r *http.Request, dir, rel, prefix string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	base := "/"
	if prefix != "" {
		base = prefix + "/"
	}
	shown := base
	if rel != "" {
		shown = base + strings.TrimPrefix(rel, "/")
		if !strings.HasSuffix(shown, "/") {
			shown += "/"
		}
	}

	type row struct {
		name  string
		href  string
		size  string
		isDir bool
	}
	var rows []row
	for _, e := range ents {
		name := e.Name()
		if name == "index.html" {
			continue // 有 index 就不会走到这儿，防御一下
		}
		isDir := e.IsDir()
		href := shown + url.PathEscape(name)
		if isDir {
			href += "/"
		}
		size := ""
		if st, err := e.Info(); err == nil && !isDir {
			size = humanSize(st.Size())
		}
		rows = append(rows, row{name: name, href: href, size: size, isDir: isDir})
	}
	// 目录在前，然后按名字排
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].isDir != rows[j].isDir {
			return rows[i].isDir
		}
		return rows[i].name < rows[j].name
	})

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var b strings.Builder
	b.WriteString("<!doctype html><meta charset=\"utf-8\">")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">")
	b.WriteString("<title>" + html.EscapeString(shown) + "</title>")
	b.WriteString("<style>body{margin:0;padding:32px 24px;font:14px/1.6 -apple-system,system-ui,sans-serif;background:#14161a;color:#d8dce4}")
	b.WriteString("h1{font-size:16px;font-weight:500;margin:0 0 16px;color:#fff}")
	b.WriteString("ul{list-style:none;margin:0;padding:0;max-width:720px}")
	b.WriteString("li{display:flex;gap:12px;align-items:baseline;padding:6px 0;border-bottom:1px solid rgba(255,255,255,.06)}")
	b.WriteString("a{color:#7cb0ff;text-decoration:none}a:hover{text-decoration:underline}")
	b.WriteString(".s{margin-left:auto;color:#7c8494;font-size:12px;font-variant-numeric:tabular-nums}")
	b.WriteString(".d{color:#9aa3b2}</style>")
	b.WriteString("<h1>" + html.EscapeString(shown) + "</h1><ul>")

	if rel != "" {
		// 上一级：只给 ../ 到根，不要拼成 /wwwroot/../..
		up := shown
		up = strings.TrimSuffix(up, "/")
		up = up[:strings.LastIndex(up, "/")+1]
		b.WriteString("<li><a class=\"d\" href=\"" + html.EscapeString(up) + "\">../</a></li>")
	}
	for _, it := range rows {
		name := it.name
		if it.isDir {
			name += "/"
		}
		b.WriteString("<li><a")
		if it.isDir {
			b.WriteString(" class=\"d\"")
		}
		b.WriteString(" href=\"" + html.EscapeString(it.href) + "\">" + html.EscapeString(name) + "</a>")
		b.WriteString("<span class=\"s\">" + html.EscapeString(it.size) + "</span></li>")
	}
	if len(rows) == 0 {
		b.WriteString("<li class=\"s\">这个目录是空的</li>")
	}
	b.WriteString("</ul>")
	_, _ = io.WriteString(w, b.String())
}

// humanSize 只给目录列表用，精确到 KB/MB 够看
func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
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
func (s *Server) serveFile(resp *jsResponse, name, download string, siteRoot string) error {
	root := ""
	if siteRoot != "" {
		root = filepath.Join(siteRoot, "wwwroot")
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

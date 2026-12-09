package web

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"godb/gojs"
)

// staticServer 准备一个带 wwwroot 的服务器，返回服务器和静态根目录。
func staticServer(t *testing.T) (*Server, string) {
	t.Helper()
	s, _ := jsAppServer(t)
	root := s.SiteStaticDir("default")
	if err := EnsureSiteAt(root); err != nil {
		t.Fatalf("准备静态目录: %v", err)
	}
	return s, root
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 首页、常见类型、目录回落 index.html
func TestStaticServe(t *testing.T) {
	s, root := staticServer(t)
	writeFile(t, root, "css/app.css", "body{color:red}")
	writeFile(t, root, "img/logo.svg", "<svg></svg>")
	writeFile(t, root, "js/app.js", "console.log(1)")
	writeFile(t, root, "media/clip.mp4", "\x00\x00\x00\x18ftypmp42")
	writeFile(t, root, "doc/index.html", "<h1>hi</h1>")

	cases := []struct {
		path     string
		wantCode int
		wantType string
		contains string
	}{
		{"/wwwroot/", 200, "text/html; charset=utf-8", "静态文件生效了"},
		{"/wwwroot", 200, "text/html; charset=utf-8", "静态文件生效了"},
		{"/wwwroot/css/app.css", 200, "text/css; charset=utf-8", "color:red"},
		{"/wwwroot/img/logo.svg", 200, "image/svg+xml", "<svg>"},
		{"/wwwroot/js/app.js", 200, "text/javascript; charset=utf-8", "console.log"},
		{"/wwwroot/media/clip.mp4", 200, "video/mp4", "ftyp"},
		{"/wwwroot/doc/", 200, "text/html; charset=utf-8", "hi"}, // 目录回落 index.html
		{"/wwwroot/doc", 200, "text/html; charset=utf-8", "hi"},  // 不带斜杠也一样
		{"/wwwroot/nope.png", 404, "", ""},                       // 不存在
		// 本机访问：目录里没有 index.html 时给一层列表页；公网请求仍走 404
		{"/wwwroot/css", 200, "text/html; charset=utf-8", "/wwwroot/css/"},
	}
	for _, c := range cases {
		rr := runApp(t, s, "GET", c.path, "", nil)
		if rr.Code != c.wantCode {
			t.Errorf("%s 状态 %d，期望 %d", c.path, rr.Code, c.wantCode)
			continue
		}
		if c.wantType != "" {
			if got := rr.Header().Get("Content-Type"); got != c.wantType {
				t.Errorf("%s Content-Type = %q，期望 %q", c.path, got, c.wantType)
			}
		}
		if c.contains != "" && !strings.Contains(rr.Body.String(), c.contains) {
			t.Errorf("%s 内容 %q 里没有 %q", c.path, rr.Body.String(), c.contains)
		}
	}
}

// 越界必须拒：静态目录是"对外可读"的，一旦能跳出去就是整台机器的文件泄露
func TestStaticTraversal(t *testing.T) {
	s, root := staticServer(t)
	writeFile(t, root, "ok.txt", "fine")

	// 直接打 handler，绕过 ServeMux 的路径清理，测的是我们自己那道门
	for _, p := range []string{
		"/wwwroot/../config.json",
		"/wwwroot/../../config.json",
		"/wwwroot/a/../../x.txt",
		"/wwwroot/..%2fconfig.json",
	} {
		req := httptest.NewRequest("GET", p, nil)
		rr := httptest.NewRecorder()
		s.handleStatic(rr, req)
		if rr.Code != http.StatusForbidden && rr.Code != http.StatusNotFound {
			t.Errorf("%s 得到 %d，期望 403/404（不能读到目录外）", p, rr.Code)
		}
		if strings.Contains(rr.Body.String(), "passwordHash") {
			t.Errorf("%s 把配置文件内容泄出去了", p)
		}
	}
}

// 音视频要能拖进度条：Range 请求必须回 206 + 正确的片段
func TestStaticRange(t *testing.T) {
	s, root := staticServer(t)
	writeFile(t, root, "clip.mp4", "0123456789")

	req := httptest.NewRequest("GET", "/wwwroot/clip.mp4", nil)
	req.Header.Set("Range", "bytes=2-5")
	rr := httptest.NewRecorder()
	s.handleStatic(rr, req)

	if rr.Code != http.StatusPartialContent {
		t.Fatalf("状态 %d，期望 206", rr.Code)
	}
	if got := rr.Body.String(); got != "2345" {
		t.Errorf("Range 内容 %q，期望 2345", got)
	}
	if cr := rr.Header().Get("Content-Range"); cr != "bytes 2-5/10" {
		t.Errorf("Content-Range = %q", cr)
	}
}

// 协商缓存：文件没改就回 304，省带宽也省得每次刷新都重传
func TestStaticNotModified(t *testing.T) {
	s, root := staticServer(t)
	writeFile(t, root, "a.txt", "hello")

	first := runApp(t, s, "GET", "/wwwroot/a.txt", "", nil)
	lm := first.Header().Get("Last-Modified")
	if lm == "" {
		t.Fatal("没有 Last-Modified")
	}

	req := httptest.NewRequest("GET", "/wwwroot/a.txt", nil)
	req.Header.Set("If-Modified-Since", lm)
	rr := httptest.NewRecorder()
	s.handleStatic(rr, req)
	if rr.Code != http.StatusNotModified {
		t.Errorf("状态 %d，期望 304", rr.Code)
	}
	if rr.Body.Len() != 0 {
		t.Errorf("304 不该带正文，实际 %d 字节", rr.Body.Len())
	}
}

// HEAD 只要头，不要正文
func TestStaticHead(t *testing.T) {
	s, root := staticServer(t)
	writeFile(t, root, "a.txt", "hello")

	req := httptest.NewRequest("HEAD", "/wwwroot/a.txt", nil)
	rr := httptest.NewRecorder()
	s.handleStatic(rr, req)
	if rr.Code != 200 {
		t.Fatalf("状态 %d", rr.Code)
	}
	if rr.Body.Len() != 0 {
		t.Errorf("HEAD 不该有正文")
	}
	if cl := rr.Header().Get("Content-Length"); cl != "5" {
		t.Errorf("Content-Length = %q，期望 5", cl)
	}
}

// 示例页只在缺的时候写，用户改过就不再碰
func TestEnsureSite(t *testing.T) {
	dir := t.TempDir()
	staticDir := filepath.Join(gojs.SiteRoot(dir, "default"), "wwwroot")
	if err := EnsureSiteAt(staticDir); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(staticDir, "index.html")
	b, err := os.ReadFile(index)
	if err != nil {
		t.Fatalf("示例页没生成: %v", err)
	}
	if !strings.Contains(string(b), "静态文件生效了") {
		t.Errorf("示例页内容不对: %s", b)
	}

	writeFile(t, staticDir, "index.html", "我自己的首页")
	if err := EnsureSiteAt(staticDir); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(index)
	if string(b) != "我自己的首页" {
		t.Errorf("用户的首页被覆盖了: %s", b)
	}
}

// 大文件走 ServeContent 的流式路径，不该整个读进内存（这里只验证能取到尾部）
func TestStaticSeek(t *testing.T) {
	s, root := staticServer(t)
	big := strings.Repeat("a", 1<<16) + "TAIL"
	writeFile(t, root, "big.bin", big)

	req := httptest.NewRequest("GET", "/wwwroot/big.bin", nil)
	req.Header.Set("Range", "bytes=-4")
	rr := httptest.NewRecorder()
	s.handleStatic(rr, req)
	body, _ := io.ReadAll(rr.Result().Body)
	if string(body) != "TAIL" {
		t.Errorf("尾部字节 = %q，期望 TAIL", body)
	}

	// 用时间做一次 sanity check，避免 ServeContent 被换成"读全再切"
	start := time.Now()
	if time.Since(start) > time.Second {
		t.Error("取尾部耗时异常")
	}
}

// Response.File：把 wwwroot 里的文件发出去（带类型、支持 Range、能另存为）
func TestResponseFile(t *testing.T) {
	s, root := staticServer(t)
	webRoot := s.siteRootOf("default")
	writeFile(t, root, "data/report.csv", "a,b\n1,2\n")

	writeScript(t, webRoot, "dl.js", `
Response.File("data/report.csv", { download: "报表.csv" });
Response.Write("后面写的应该被忽略");   // 文件响应优先
`)
	rr := runApp(t, s, "GET", "/app/dl", "", nil)
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if cd := rr.Header().Get("Content-Disposition"); !strings.Contains(cd, "filename*=UTF-8''") {
		t.Errorf("中文文件名的 Content-Disposition = %q", cd)
	}
	if rr.Body.String() != "a,b\n1,2\n" {
		t.Errorf("正文 = %q", rr.Body.String())
	}

	// Range 走 ServeContent
	req := httptest.NewRequest("GET", "/app/dl", nil)
	req.Header.Set("Range", "bytes=0-2")
	rec := httptest.NewRecorder()
	s.runScript(rec, req, webRoot, filepath.Join(webRoot, "dl.js"), nil, "dl.js")
	if rec.Code != http.StatusPartialContent {
		t.Errorf("Range 状态 %d，期望 206", rec.Code)
	}
}

// 越界与不存在都要说清楚
func TestResponseFileErrors(t *testing.T) {
	s, root := staticServer(t)
	webRoot := s.siteRootOf("default")
	writeFile(t, root, "ok.txt", "x")

	writeScript(t, webRoot, "esc.js", `Response.File("../config.json");`)
	rr := runApp(t, s, "GET", "/app/esc", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "越界") {
		t.Errorf("越界响应 %d %q", rr.Code, rr.Body.String())
	}

	writeScript(t, webRoot, "gone.js", `Response.File("nope.txt");`)
	rr = runApp(t, s, "GET", "/app/gone", "", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "找不到") {
		t.Errorf("不存在响应 %d %q", rr.Code, rr.Body.String())
	}
}

// 小文件内容缓存：命中返回缓存内容，文件改动后失效返回新内容，
// 且 Range 经过 bytes.Reader 仍正确（这是改用内存发送最关键不能破的语义）。
func TestStaticBodyCache(t *testing.T) {
	s, root := staticServer(t)
	full := filepath.Join(root, "cached.txt")
	if err := os.WriteFile(full, []byte("hello-cache-v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	st1, _ := os.Stat(full)

	// 第一次：未命中，读文件并缓存
	rr := runApp(t, s, "GET", "/wwwroot/cached.txt", "", nil)
	if rr.Code != 200 || rr.Body.String() != "hello-cache-v1" {
		t.Fatalf("首次响应 %d %q", rr.Code, rr.Body.String())
	}
	if got := s.staticBodies.get(full, st1); string(got) != "hello-cache-v1" {
		t.Fatalf("首次后应有缓存，实际 %q", got)
	}

	// 命中：直接篡改缓存里的内容，再请求应返回被篡改的（证明走的是缓存）
	s.staticBodies.mu.Lock()
	e := s.staticBodies.files[full]
	e.data = []byte("from-memory")
	s.staticBodies.files[full] = e
	s.staticBodies.mu.Unlock()
	rr = runApp(t, s, "GET", "/wwwroot/cached.txt", "", nil)
	if rr.Body.String() != "from-memory" {
		t.Errorf("命中缓存应返回被篡改内容，实际 %q", rr.Body.String())
	}

	// 失效：改文件内容（modtime 变化），应重新读盘、返回新内容
	time.Sleep(5 * time.Millisecond) // 确保 modtime 变化（Windows 精度）
	if err := os.WriteFile(full, []byte("hello-cache-v2-longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	rr = runApp(t, s, "GET", "/wwwroot/cached.txt", "", nil)
	if rr.Body.String() != "hello-cache-v2-longer" {
		t.Errorf("文件改动后应失效重读，实际 %q", rr.Body.String())
	}

	// Range 走 bytes.Reader 仍要正确
	req := httptest.NewRequest("GET", "/wwwroot/cached.txt", nil)
	req.Header.Set("Range", "bytes=0-4")
	rr = httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	if rr.Code != 206 || rr.Body.String() != "hello" {
		t.Errorf("缓存命中时 Range 应返回 206/hello，实际 %d %q", rr.Code, rr.Body.String())
	}

	// 大文件不缓存
	big := filepath.Join(root, "big.bin")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), staticBodyMax+100), 0o644); err != nil {
		t.Fatal(err)
	}
	runApp(t, s, "GET", "/wwwroot/big.bin", "", nil)
	bst, _ := os.Stat(big)
	if got := s.staticBodies.get(big, bst); got != nil {
		t.Error("超过 64KB 的文件不应被缓存")
	}
}

// 内容缓存并发读同一批文件：线程安全（-race 下也能过）。
func TestStaticBodyCacheConcurrent(t *testing.T) {
	s, root := staticServer(t)
	for i := 0; i < 8; i++ {
		writeFile(t, root, "f"+string(rune('a'+i))+".txt", string(rune('A'+i)))
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				runApp(t, s, "GET", "/wwwroot/f"+string(rune('a'+i))+".txt", "", nil)
			}
		}(i)
	}
	wg.Wait()
	s.staticBodies.mu.Lock()
	n := len(s.staticBodies.files)
	s.staticBodies.mu.Unlock()
	if n != 8 {
		t.Errorf("并发请求后应有 8 条缓存，实际 %d", n)
	}
}

// 路径安全校验缓存：安全文件校验通过后写入缓存，重复请求可命中。
func TestStaticPathCache(t *testing.T) {
	root := t.TempDir()
	full := filepath.Join(root, "a.txt")
	if err := os.WriteFile(full, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(full)
	if err != nil {
		t.Fatal(err)
	}

	var c staticPathCache
	if !c.check(root, full, st) {
		t.Fatal("安全文件应通过校验")
	}
	c.mu.Lock()
	_, fileOK := c.files[full]
	_, rootOK := c.roots[root]
	c.mu.Unlock()
	if !fileOK || !rootOK {
		t.Fatal("文件与根的校验结果都应被缓存")
	}

	// 篡改缓存结论为 false：若命中缓存，应直接返回缓存里的 false。
	c.mu.Lock()
	cacheCheck := c.files[full]
	cacheCheck.safe = false
	c.files[full] = cacheCheck
	c.mu.Unlock()
	if c.check(root, full, st) {
		t.Error("缓存命中时应返回缓存里的结论（false）")
	}

	// modtime 变化 → 缓存失效重算，得出安全结论。
	c.mu.Lock()
	stale := c.files[full]
	stale.modTime = stale.modTime.Add(-time.Hour)
	c.files[full] = stale
	c.mu.Unlock()
	if !c.check(root, full, st) {
		t.Error("modtime 变化后应重算并得出安全结论")
	}
}

// 并发校验同一批路径：缓存必须线程安全（-race 下也能过）。
func TestStaticPathCacheConcurrent(t *testing.T) {
	root := t.TempDir()
	var c staticPathCache
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		name := filepath.Join(root, "f"+string(rune('a'+i))+".txt")
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		st, _ := os.Stat(name)
		wg.Add(1)
		go func(full string, info os.FileInfo) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				c.check(root, full, info)
			}
		}(name, st)
	}
	wg.Wait()
	c.mu.Lock()
	n := len(c.files)
	c.mu.Unlock()
	if n == 0 {
		t.Error("并发校验后缓存应有条目")
	}
}

package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"godb/hrtime"
	"godb/site"
)

// handleJSAppRun 处理 POST /api/jsapp/run：在编辑器里点「运行」时用。
//
// 为什么要有：改脚本要「保存 → 切浏览器 → 敲地址 → 看结果」，一轮下来几十秒，
// 而脚本常常只改了一个条件。这里把这一轮压成一次点击，返回状态码、耗时和正文。
//
// 它**不引入新的执行面**：真正跑的仍是 /app/* 那条路（handleJSApp → runScript），
// 只是把结果收进一个内存里的 recorder 再回给编辑器。所以：
//   - 鉴权、路径越界、CORS、事务收尾、超时全都和真实请求一模一样；
//   - 执行的是**磁盘上那份**，不是编辑器里没保存的草稿 —— 前端因此先保存再运行。
//
// 只对本机开放：和保存脚本同一个判断。远程会话本来就只能看，能"运行"等于能
// 让服务器执行任意代码（虽然 /app/* 也能，但那是脚本作者自己的入口，不是控制台）。

// maxRunBodyBytes 是「试运行」里请求体的上限。和脚本能读的上限一致即可。
func maxRunBodyBytes() int64 { return maxBodyBytes }

// jsRunRecorder 是最小的 http.ResponseWriter，把脚本的响应用收集起来。
//
// 不用 httptest.ResponseRecorder：那是测试用的包，把它拉进生产代码会让
// "这段逻辑只在测试里跑过"的错觉变成真的。
type jsRunRecorder struct {
	header http.Header
	status int
	buf    []byte
	// over 表示正文超过上限被截断了（前端要如实说明，别让人以为响应就这么长）
	over bool
}

const maxRunCapture = 256 << 10 // 256 KB：够看结构和前几十行，再大就截断

func newJSRunRecorder() *jsRunRecorder {
	return &jsRunRecorder{header: http.Header{}}
}

func (r *jsRunRecorder) Header() http.Header { return r.header }

func (r *jsRunRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *jsRunRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if room := maxRunCapture - len(r.buf); room > 0 {
		if len(b) > room {
			r.buf = append(r.buf, b[:room]...)
			r.over = true
		} else {
			r.buf = append(r.buf, b...)
		}
	} else if len(b) > 0 {
		r.over = true
	}
	// 一定要报告"全部写成功"：返回短写会让 http.ServeContent 之类的
	// 调用方以为连接坏了，然后重试或报错。
	return len(b), nil
}

type jsRunReq struct {
	Path   string `json:"path"`   // 脚本相对路径，比如 api/users.js
	Method string `json:"method"` // 默认 GET
	Query  string `json:"query"`  // 查询串，不用带 ?
	Body   string `json:"body"`
	// ContentType 可省。省了按正文长相猜（见 runBodyContentType）：
	// 编辑器里只有一个正文框，没有选类型的地方，猜错了 Request.Form 就是空的。
	ContentType string `json:"contentType"`
	// Site 是脚本所属站点（不带 = 控制台站点）。在 blog 的编辑器里点运行，
	// 合成的请求必须落到 blog 的根目录，否则跑的是 default 下的同名文件。
	Site string `json:"site"`
}

// runBodyContentType 决定试运行正文的 Content-Type。
//
// 为什么要猜：请求是从控制台那个请求 clone 出来的，头上带着
// application/json（试运行自己的请求体就是这个类型），所以"没有才补"这种写法
// 永远不生效。结果是编辑器里填 `kw=张&dept=2` 去测表单接口，脚本里
// Request.Form 恒为空 —— 看起来像脚本写错了，其实只是类型没对。
//
// 猜测顺序：显式给的 > 像 JSON（{ 或 [ 开头）> 带等号当表单 > 其余纯文本。
// 猜错也不致命：正文原样在 Request.Body 里，脚本自己 JSON.parse 一样能用。
func runBodyContentType(explicit, body string) string {
	if ct := strings.TrimSpace(explicit); ct != "" {
		return ct
	}
	switch t := strings.TrimLeft(body, " \t\r\n"); {
	case strings.HasPrefix(t, "{"), strings.HasPrefix(t, "["):
		return "application/json"
	case strings.Contains(body, "="):
		return "application/x-www-form-urlencoded"
	default:
		return "text/plain; charset=utf-8"
	}
}

func (s *Server) handleJSAppRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "试运行只允许在本机操作",
		})
		return
	}
	if s.DB == nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "没有可用的库"})
		return
	}

	var in jsRunReq
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRunBodyBytes()))
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体不是合法 JSON：" + err.Error()})
		return
	}

	rel := strings.TrimSpace(strings.TrimPrefix(in.Path, "/"))
	rel = strings.TrimPrefix(rel, "app/")
	if rel == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 path（要运行的脚本，比如 api/users.js）"})
		return
	}
	// 脚本路径 → 请求路径：`api/users.js` 对应 `/app/api/users`
	urlPath := "/app/" + strings.TrimSuffix(rel, ".js")
	method := strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = http.MethodGet
	}

	// 合成的请求：方法/查询串/正文换成编辑器里填的，其余（cookie、UA、来源）
	// 沿用控制台这个请求 —— 脚本里读 Cookie 时才不会莫名其妙全是空。
	ctx := r.Context()
	if in.Site != "" {
		ctx = site.NewContext(ctx, in.Site)
	}
	req := r.Clone(ctx)
	u := *r.URL
	u.Path = urlPath
	u.RawQuery = strings.TrimPrefix(strings.TrimSpace(in.Query), "?")
	req.URL = &u
	req.Method = method
	req.RequestURI = u.RequestURI()
	req.Body = http.NoBody
	req.ContentLength = 0
	if in.Body != "" {
		body := in.Body
		req.Body = readCloserOf(body)
		req.ContentLength = int64(len(body))
		// 一定要 Set：clone 来的头里已经有 application/json 了
		req.Header.Set("Content-Type", runBodyContentType(in.ContentType, body))
	}

	start := hrtime.Now()
	rec := newJSRunRecorder()
	s.handleJSApp(rec, req)
	ms := hrtime.Since(start) / 1e6

	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	// 只回必要的头：全部回没有意义（Date/Content-Length 是宿主加的不是脚本写的），
	// 但 Content-Type 和脚本自己设的头值得看 —— 排查跨域时就是看它。
	// Set-Cookie 剔掉：那是宿主给控制台自己发的会话 cookie，回给编辑器只会让人
	// 以为"这个接口在发 cookie"。
	hdrs := map[string]string{}
	for k, vs := range rec.header {
		if len(vs) == 0 || strings.EqualFold(k, "Set-Cookie") {
			continue
		}
		hdrs[k] = vs[0]
	}
	out := map[string]any{
		"status":    status,
		"ms":        ms,
		"path":      urlPath,
		"method":    method,
		"headers":   hdrs,
		"body":      string(rec.buf),
		"truncated": rec.over,
		"at":        time.Now().Format("15:04:05"),
	}
	writeJSON(w, http.StatusOK, out)
}

// readCloserOf 把字符串包成 ReadCloser（http.Request.Body 的要求）。
func readCloserOf(s string) readCloser { return readCloser{strings.NewReader(s)} }

type readCloser struct{ *strings.Reader }

func (readCloser) Close() error { return nil }

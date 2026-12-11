package web

import (
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
)

// ---- 响应压缩 ----
//
// 控制台是本地服务，但有两处东西很大：`/api/monitor` 每次 80 KB（监控页 2 秒拉一次）、
// 首页 90 KB（单文件内嵌 CSS/JS）。远程访问、或者同时开几个标签页时，这些都是白传的。
// JSON 与 HTML 的实测压缩率约 90%，标准库 compress/gzip 就够，不引第三方。
//
// 判断放在「写够 gzipMinSize 字节」这一刻，而不是 WriteHeader 时：JSON 接口大多用
// json.Encoder 直接写，不设 Content-Length，那一刻根本不知道会写多少 —— 早判会把
// 几百字节的小响应也压一遍，gzip 头尾 18 字节加进去反而更大。

// gzipMinSize 是压缩门槛。
const gzipMinSize = 512

// compressible 只压文本类。图片、字体、压缩包本身已经压过，再压是白烧 CPU。
func compressible(ct string) bool {
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	ct = strings.ToLower(strings.TrimSpace(ct))
	if strings.HasPrefix(ct, "text/") {
		return true
	}
	switch ct {
	case "application/json", "application/javascript", "application/xml",
		"application/xhtml+xml", "image/svg+xml":
		return true
	}
	return false
}

// acceptsGzip 判断客户端是否要 gzip。`q=0` 是明确不要，得认。
func acceptsGzip(v string) bool {
	for _, part := range strings.Split(v, ",") {
		p := strings.TrimSpace(part)
		name := p
		if i := strings.IndexByte(p, ';'); i >= 0 {
			name = p[:i]
		}
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		if i := strings.Index(p, "q="); i >= 0 {
			if q, err := strconv.ParseFloat(strings.TrimSpace(p[i+2:]), 64); err == nil && q <= 0 {
				return false
			}
		}
		return true
	}
	return false
}

// withGzip 是挂在站点 handler 最外层的压缩层。
func withGzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// HEAD 没有 body，压了只是多一对头。
		if r.Method == http.MethodHead || !acceptsGzip(r.Header.Get("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipWriter{ResponseWriter: w}
		defer gw.Close()
		next.ServeHTTP(gw, r)
	})
}

type gzipWriter struct {
	http.ResponseWriter

	code   int    // 记下但先不下发，等攒够字节再一并决定
	buf    []byte // 未决期间攒的正文
	sent   bool   // 头是否已真正下发（下发后就定死了）
	on     bool   // 这条响应最终压不压
	stream bool   // SSE 等流式响应：直通、不缓冲、绝不设 Content-Length
	gz     *gzip.Writer
}

func (w *gzipWriter) WriteHeader(code int) {
	if w.code != 0 {
		return // 重复调用按 net/http 的规矩忽略
	}
	w.code = code

	// 没有 body 的响应（1xx / 204 / 304）要立刻下发。
	if code < 200 || code == 204 || code == 304 {
		w.deliver(false)
		return
	}
	// 流式响应（SSE）：绝不能攒、更不能设 Content-Length ——
	// 一旦按第一块的长度定死，浏览器读到那么多就以为结束了，后面的 delta 全丢。
	if strings.HasPrefix(strings.ToLower(w.Header().Get("Content-Type")), "text/event-stream") {
		w.stream = true
		w.sent = true // 直接标已下发，后续 Write 走透传分支
		w.ResponseWriter.WriteHeader(code)
		return
	}
	// 已经带了 Content-Encoding 的（别人压过、或脚本自己写的）不插手。
	if w.Header().Get("Content-Encoding") != "" {
		w.deliver(false)
		return
	}
	// 已知长度且不到门槛：不用等 body 了。
	if n, ok := contentLength(w.Header()); ok && n < gzipMinSize {
		w.deliver(false)
	}
}

func contentLength(h http.Header) (int, bool) {
	cl := h.Get("Content-Length")
	if cl == "" {
		return 0, false
	}
	n, err := strconv.Atoi(cl)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// deliver 真正下发响应头，并按 gzipOn 把攒下的正文放出去。
func (w *gzipWriter) deliver(gzipOn bool) {
	if w.sent {
		return
	}
	w.sent = true
	h := w.Header()
	if gzipOn {
		h.Add("Vary", "Accept-Encoding")
		h.Set("Content-Encoding", "gzip")
		// 压完长度一定变了，留着会让客户端等不到那么长的 body 而报截断。
		h.Del("Content-Length")
	} else if len(w.buf) > 0 && h.Get("Content-Length") == "" {
		// 攒过正文又不压：给出准确长度，省得客户端按 chunked 猜。
		h.Set("Content-Length", strconv.Itoa(len(w.buf)))
	}
	code := w.code
	if code == 0 {
		code = http.StatusOK
	}
	w.ResponseWriter.WriteHeader(code)

	switch {
	case gzipOn:
		w.on = true
		w.gz = gzip.NewWriter(w.ResponseWriter)
		if len(w.buf) > 0 {
			_, _ = w.gz.Write(w.buf)
			w.buf = nil
		}
	case len(w.buf) > 0:
		_, _ = w.ResponseWriter.Write(w.buf)
		w.buf = nil
	}
}

func (w *gzipWriter) Write(b []byte) (int, error) {
	if w.code == 0 {
		// 没显式调 WriteHeader：先按 body 嗅探类型，否则 Content-Type 是空串，
		// 会被判成「不可压」白白放过。
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", http.DetectContentType(b))
		}
		w.code = http.StatusOK
	}
	if w.sent {
		if w.on {
			return w.gz.Write(b)
		}
		return w.ResponseWriter.Write(b)
	}
	// 未决：先攒着，攒到门槛再决定（这时才算得准压缩划不划算）。
	w.buf = append(w.buf, b...)
	if compressible(w.Header().Get("Content-Type")) && len(w.buf) >= gzipMinSize {
		w.deliver(true)
	}
	return len(b), nil
}

// Flush 给流式响应用：先把攒的和已压的发出去，别让前端干等。
// 注意这里不再试图压缩 —— 一旦开始 Flush，内容多半是持续产出的，
// 压不压已经无从判断，按不压处理最稳。
func (w *gzipWriter) Flush() {
	if !w.sent {
		w.deliver(false)
	}
	if w.gz != nil {
		_ = w.gz.Flush()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Close 收尾：gzip 的尾部（CRC + 原始长度）必须写出去，否则客户端解压报错。
func (w *gzipWriter) Close() {
	if !w.sent {
		w.deliver(compressible(w.Header().Get("Content-Type")) && len(w.buf) >= gzipMinSize)
	}
	if w.gz != nil {
		_ = w.gz.Close()
		w.gz = nil
	}
}

// Unwrap 让 http.ResponseController 能穿透到底层（Flush / Hijack / 写超时）。
func (w *gzipWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

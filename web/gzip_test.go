package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// serveGzip 用中间件包一个假 handler 跑一遍，返回响应与解压后的正文。
func serveGzip(t *testing.T, accept, ctype string, code int, body []byte) (*http.Response, string) {
	t.Helper()
	h := withGzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ctype != "" {
			w.Header().Set("Content-Type", ctype)
		}
		w.WriteHeader(code)
		_, _ = w.Write(body)
	}))
	req := httptest.NewRequest("GET", "/api/x", nil)
	if accept != "" {
		req.Header.Set("Accept-Encoding", accept)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	res := rr.Result()
	var got []byte
	if res.Header.Get("Content-Encoding") == "gzip" {
		zr, err := gzip.NewReader(res.Body)
		if err != nil {
			t.Fatalf("Content-Encoding 说是 gzip，但解不开：%v", err)
		}
		got, _ = io.ReadAll(zr)
		_ = zr.Close()
	} else {
		got, _ = io.ReadAll(res.Body)
	}
	return res, string(got)
}

func TestGzipCompressesBigJSON(t *testing.T) {
	body := []byte(`{"items":[` + strings.Repeat(`{"id":1,"name":"example"},`, 200) + `{}]}`)
	res, got := serveGzip(t, "gzip, deflate, br", "application/json", 200, body)
	if res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("大 JSON 没被压缩，Content-Encoding=%q", res.Header.Get("Content-Encoding"))
	}
	if got != string(body) {
		t.Fatalf("解压后内容不一致：%d / %d 字节", len(got), len(body))
	}
	if v := res.Header.Get("Vary"); !strings.Contains(v, "Accept-Encoding") {
		t.Fatalf("压缩响应必须带 Vary: Accept-Encoding，实际 %q", v)
	}
	if res.Header.Get("Content-Length") != "" {
		t.Fatalf("压缩后必须删掉原始的 Content-Length，否则客户端会截断")
	}
}

func TestGzipSkipsSmallBody(t *testing.T) {
	res, _ := serveGzip(t, "gzip", "application/json", 200, []byte(`{"ok":true}`))
	if res.Header.Get("Content-Encoding") == "gzip" {
		t.Fatalf("小于 %d 字节的响应不该压（压完更大）", gzipMinSize)
	}
}

func TestGzipSkipsBinary(t *testing.T) {
	body := bytes.Repeat([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a}, 400)
	res, _ := serveGzip(t, "gzip", "image/png", 200, body)
	if res.Header.Get("Content-Encoding") == "gzip" {
		t.Fatalf("图片已经是压过的格式，不该再压")
	}
}

func TestGzipSkipsWithoutAccept(t *testing.T) {
	body := []byte(strings.Repeat("x", 4000))
	res, got := serveGzip(t, "", "text/plain", 200, body)
	if res.Header.Get("Content-Encoding") == "gzip" {
		t.Fatalf("客户端没要 gzip 就不该压")
	}
	if got != string(body) {
		t.Fatalf("没压的响应正文被改了")
	}
}

func TestGzipHonoursQZero(t *testing.T) {
	body := []byte(strings.Repeat("y", 4000))
	res, _ := serveGzip(t, "gzip;q=0", "text/plain", 200, body)
	if res.Header.Get("Content-Encoding") == "gzip" {
		t.Fatalf("gzip;q=0 表示明确不要，不该压")
	}
}

func TestGzipSkipsBodylessCodes(t *testing.T) {
	for _, code := range []int{204, 304} {
		res, _ := serveGzip(t, "gzip", "text/plain", code, nil)
		if res.Header.Get("Content-Encoding") == "gzip" {
			t.Fatalf("%d 没有 body，不该挂 Content-Encoding", code)
		}
	}
}

// 静态文件走 http.ServeContent 时会先写 Content-Length：压缩必须把它删掉，
// 否则浏览器的 body 长度对不上，表现为「页面加载一半就断」。
func TestGzipDropsContentLength(t *testing.T) {
	body := []byte(strings.Repeat("z", 3000))
	h := withGzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("Content-Length", "3000")
		w.WriteHeader(200)
		_, _ = w.Write(body)
	}))
	req := httptest.NewRequest("GET", "/assets/x.css", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("text/css 该被压缩")
	}
	if cl := rr.Header().Get("Content-Length"); cl != "" && cl != "3000" {
		t.Fatalf("Content-Length 被改成了 %q（应删除或保持原值让 Go 重算）", cl)
	}
}

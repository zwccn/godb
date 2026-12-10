package web

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"godb/gojs"
)

// maxBodyBytes 是脚本能看到的请求体上限。
//
// 脚本里 `Request.Body` 是一整个字符串，10MB 的 body 会原样进内存再进 JS 字符串。
// 上限和 /api/query 的处理方式一致：超过就报 413，而不是让它撑爆内存。
const maxBodyBytes = 4 << 20

// jsResponse 收集脚本写下的响应，脚本跑完再一次性发出去。
//
// 为什么先攒着：脚本可能在最后一步才 Response.Fail(...)，而前面的
// Response.Write 已经写了内容。直接往 ResponseWriter 上写就没法改状态码了 ——
// 攒着才能做到"最后写的那个说了算"。
type jsResponse struct {
	status  int
	header  http.Header
	body    bytes.Buffer
	ctype   string
	written bool

	// file 非空表示"这次要发一个文件"（Response.File）。
	// 存绝对路径而不是内容：大文件不读进内存，交给 http.ServeContent 流式发。
	file string
}

func newJSResponse() *jsResponse {
	return &jsResponse{header: http.Header{}}
}

func (r *jsResponse) setStatus(code int) {
	r.status = code
}

func (r *jsResponse) setHeader(k, v string) {
	r.header.Set(k, v)
}

// writeAppend 追加内容。ctype 只在还没设过时生效（先设的说了算，
// 和 HTTP 头一样：重复设置只会覆盖同名的那个）。
func (r *jsResponse) writeAppend(s, ctype string) {
	if r.ctype == "" && ctype != "" {
		r.ctype = ctype
	}
	r.body.WriteString(s)
	r.written = true
}

// flush 真正写回客户端。
func (r *jsResponse) flush(w http.ResponseWriter, req *http.Request) {
	status := r.status
	if status == 0 {
		status = http.StatusOK
	}
	for k, vs := range r.header {
		for _, v := range vs {
			// 用 Set 而不是 Add：脚本写的头**覆盖**宿主先设的同名头。
			//
			// 最典型的场景是跨域：宿主按全局配置设了 Access-Control-Allow-Origin，
			// 某个接口想在代码里收紧/放宽成自己的值 —— Add 会让响应里出现两个
			// 同名头，浏览器按规范直接拒绝（报"包含多个值"），比不设还糟。
			// 脚本本来也没法靠 Set 表达多值（setHeader 用的就是 Set），
			// 所以这里不会丢信息。
			w.Header().Set(k, v)
		}
	}
	// Response.File：走 ServeContent —— Range（音视频拖进度条）、HEAD、
	// If-Modified-Since 全都现成，而且不会把整个文件读进内存。
	if r.file != "" && (status == http.StatusOK || status == 0) {
		f, err := os.Open(r.file)
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("404 文件读不到"))
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || st.IsDir() {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("404 文件读不到"))
			return
		}
		// 只有脚本没自己设过类型时才按扩展名给（r.header 是脚本设的那份，
		// w.Header 这时候已经带着下面那段默认值了，不能拿它判断）
		if r.header.Get("Content-Type") == "" {
			w.Header().Set("Content-Type", contentTypeOf(r.file))
		}
		http.ServeContent(w, req, filepath.Base(r.file), st.ModTime(), f)
		return
	}

	w.WriteHeader(status)
	// 脚本没指定 Content-Type 时给默认值。
	// 默认 text/html 而不是 application/json：这更像一个网页应用（手册 §4.2）。
	if r.header.Get("Content-Type") == "" {
		if r.ctype != "" {
			w.Header().Set("Content-Type", r.ctype)
		} else {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
	}
	// 脚本的响应按"每次都可能是新的"处理：接口返回旧数据比返回慢更糟
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	if r.body.Len() > 0 {
		_, _ = w.Write(r.body.Bytes())
	}
}

// buildRequest 把 HTTP 请求包成脚本能用的 Request 对象。
//
// params 是路径参数（来自 `web/api/users/[id].js` 这种文件名），没有就是 nil。
func buildRequest(r *http.Request, body []byte, params map[string]string, files map[string][]*jsUpload, dataDir string) *gojs.Object {
	obj := gojs.NewObject()
	obj.Set("Method", gojs.String(r.Method))
	obj.Set("Path", gojs.String(r.URL.Path))

	// Query：值一律是字符串（手册里写明了）。同名参数只取第一个 ——
	// 我们要的是"简单可预期"，多值请用 db 或自己解析 Body。
	q := gojs.NewObject()
	for k, vs := range r.URL.Query() {
		if len(vs) > 0 {
			q.Set(k, gojs.String(vs[0]))
		}
	}
	obj.Set("Query", q)

	// Headers：键统一小写（HTTP 头本来就不区分大小写，混着写会让人猜）
	h := gojs.NewObject()
	for k, vs := range r.Header {
		if len(vs) > 0 {
			h.Set(strings.ToLower(k), gojs.String(vs[0]))
		}
	}
	obj.Set("Headers", h)

	// Cookies：解析好的对象，省得每个脚本自己 split 那串 "a=1; b=2"。
	// 同名 cookie 取第一个（浏览器不该发重名的）。
	ck := gojs.NewObject()
	for _, c := range r.Cookies() {
		if _, exists := ck.Get(c.Name).(gojs.String); !exists {
			ck.Set(c.Name, gojs.String(c.Value))
		}
	}
	obj.Set("Cookies", ck)

	// Cookie(name)：取一个，没有就是 null。
	//
	// Cookies 对象已经在了，但脚本里 `Request.Cookies.sid ?? ""` 这种写法一多就
	// 没人愿意读 —— 给个名字版，和 Request.Int 一个风格。
	obj.Set("Cookie", gojs.NewNative("Cookie", func(args []gojs.Value) (gojs.Value, error) {
		name := argText(args, 0)
		if name == "" {
			return gojs.Null, nil
		}
		if v, ok := ck.Get(name).(gojs.String); ok {
			return v, nil
		}
		return gojs.Null, nil
	}))

	// Form：表单字段（application/x-www-form-urlencoded 与 multipart 的文本部分）。
	//
	// 为什么要有：HTML 表单直接 POST 过来时 Body 是 `a=1&b=2`，每个脚本都得自己
	// split 再 decode；而 urlencoded 的转义规则（+、%XX）自己写很容易漏。
	// 文件上传不在这里处理 —— 那要的是流，不是"字段"。
	form := formFields(r, body)
	fm := gojs.NewObject()
	for k, v := range form {
		fm.Set(k, gojs.String(v))
	}
	obj.Set("Form", fm)

	// Files：字段名 → 第一个文件（老语义）；File(name) 同样取第一个，没有就是 null。
	// 同名字段传了多个文件时，用 FilesOf(name) 拿全部（返回数组，没有返回空数组）。
	// 上传的东西不自动公开（见 jsapp_upload.go 的说明），存哪儿由脚本决定。
	obj.Set("Files", buildFilesObject(files, dataDir))
	obj.Set("File", gojs.NewNative("File", func(args []gojs.Value) (gojs.Value, error) {
		name := argText(args, 0)
		f := firstUpload(files, name)
		if f == nil {
			return gojs.Null, nil
		}
		return uploadObject(f, dataDir), nil
	}))
	obj.Set("FilesOf", gojs.NewNative("FilesOf", func(args []gojs.Value) (gojs.Value, error) {
		return buildFilesOfObject(files, argText(args, 0), dataDir), nil
	}))

	// Params：路径参数。没有就是空对象（不是 null）—— 脚本里可以无条件写
	// `Request.Params.id ?? "0"`，不用先判空。
	pm := gojs.NewObject()
	for k, v := range params {
		pm.Set(k, gojs.String(v))
	}
	obj.Set("Params", pm)

	obj.Set("Body", gojs.String(string(body)))

	// BodyJSON()：解析失败返回 null（没有 try/catch，这是唯一的失败形态）
	obj.Set("BodyJSON", gojs.NewNative("BodyJSON", func(args []gojs.Value) (gojs.Value, error) {
		v, err := gojs.ParseJSON(string(body))
		if err != nil {
			return gojs.Null, nil
		}
		return v, nil
	}))

	// Int(name, def)：Query 里的值转整数，缺失/非法就用默认值。
	//
	// 参数一律是字符串，所以这里必须自己转 —— 让每个脚本都写
	// Number(Request.Query.page) 再判 NaN 太啰嗦，而且很容易漏掉 NaN 那一支。
	//
	// 查询串找不到时再看表单字段：GET 和表单 POST 是同一件事的两种入口，
	// 让 `Request.Int("id")` 对两者都成立，脚本里就不用按方法分叉。
	obj.Set("Int", gojs.NewNative("Int", func(args []gojs.Value) (gojs.Value, error) {
		if len(args) == 0 {
			return gojs.Number(0), nil
		}
		def := gojs.Number(0)
		if len(args) > 1 && args[1].Kind() == gojs.KindNumber {
			def = args[1].(gojs.Number)
		}
		raw := q.Get(args[0].String())
		if raw.Kind() != gojs.KindString {
			if fv, ok := form[args[0].String()]; ok {
				raw = gojs.String(fv)
			}
		}
		if raw.Kind() != gojs.KindString {
			return def, nil
		}
		n := raw.Float()
		if n != n { // NaN：不是数字就退默认值
			return def, nil
		}
		return gojs.Number(n), nil
	}))

	return obj
}

// formFields 解析表单字段：urlencoded 与 multipart 的**文本部分**。
//
// 只认这两种 Content-Type，别的（JSON 等）返回空 —— 沉默地"猜"一个解析器
// 只会让人以为表单没生效。文件部分跳过：它是内容不是字段。
func formFields(r *http.Request, body []byte) map[string]string {
	out := map[string]string{}
	mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return out
	}
	switch mt {
	case "application/x-www-form-urlencoded":
		vs, err := url.ParseQuery(string(body))
		if err != nil {
			return out
		}
		for k, v := range vs {
			if len(v) > 0 {
				out[k] = v[0]
			}
		}
	case "multipart/form-data":
		boundary := params["boundary"]
		if boundary == "" {
			return out
		}
		mr := multipart.NewReader(bytes.NewReader(body), boundary)
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			// 文件字段（带文件名）不在这里收：脚本要的是"字段"
			if p.FileName() != "" {
				_ = p.Close()
				continue
			}
			b, err := io.ReadAll(io.LimitReader(p, maxBodyBytes))
			_ = p.Close()
			if err != nil {
				break
			}
			if _, exists := out[p.FormName()]; !exists {
				out[p.FormName()] = string(b)
			}
		}
	}
	return out
}

// buildResponse 把收集器包成脚本能用的 Response 对象。
func buildResponse(resp *jsResponse, r *http.Request, s *Server) *gojs.Object {
	obj := gojs.NewObject()

	// Status(code)：只改状态码，内容还要自己写
	// End()：脚本到此为止。
	//
	// 写法和 `return` 的差别：`return` 只退出当前函数，深在循环/回调里时还得
	// 一层层往外传；End() 是引擎级的终止，任何位置调用都立刻收场，
	// 后面一行都不会执行。响应就是已经写好的那些内容。
	obj.Set("End", gojs.NewNative("End", func(args []gojs.Value) (gojs.Value, error) {
		return gojs.Null, gojs.ErrTerminate
	}))

	// Cors(...)：跨域 + 自动结束预检。
	//
	//	Response.Cors("https://partner.example.com")
	//	Response.Cors("https://a.example.com", "https://b.example.com")
	//	Response.Cors(row.allowed_origin, { credentials: true })
	//
	// 遇到浏览器预检（OPTIONS）时：把 204 和三层头写好，然后**终止脚本**，
	// 所以不需要 `if (...) return;`。普通请求只挂头，业务照常往下跑。
	obj.Set("Cors", gojs.NewNative("Cors", func(args []gojs.Value) (gojs.Value, error) {
		return responseCors(resp, r, args)
	}))

	// File(path)：把这个文件发出去（只认 wwwroot 之内）。
	//
	//	Response.File("logo.png")
	//	Response.File("report.csv", { download: "报表.csv" })
	//
	// 为什么只认 wwwroot：那是给"对外可读的文件"准备的地方，web/ 是代码。
	// 让脚本能读代码目录，等于给了它一条读自己源码的路（配合别的漏洞更危险）。
	obj.Set("File", gojs.NewNative("File", func(args []gojs.Value) (gojs.Value, error) {
		name := argText(args, 0)
		if name == "" {
			return gojs.Null, fmt.Errorf("Response.File 需要文件路径，比如 Response.File(\"logo.png\")")
		}
		// 第二参数可以是 { download: "文件另存为名" }
		download := ""
		if o, ok := argValueAt(args, 1).(*gojs.Object); ok {
			if v := o.Get("download"); v != nil && v.Kind() == gojs.KindString {
				download = v.String()
			}
		}
		return gojs.Null, s.serveFile(resp, name, download, s.siteRoot(r))
	}))

	obj.Set("Status", gojs.NewNative("Status", func(args []gojs.Value) (gojs.Value, error) {
		resp.setStatus(int(toInt(args, 0, 200)))
		return obj, nil // 返回自己，可以链式
	}))

	obj.Set("Header", gojs.NewNative("Header", func(args []gojs.Value) (gojs.Value, error) {
		resp.setHeader(argText(args, 0), argText(args, 1))
		return obj, nil
	}))

	obj.Set("Write", gojs.NewNative("Write", func(args []gojs.Value) (gojs.Value, error) {
		resp.writeAppend(argText(args, 0), "")
		return obj, nil
	}))

	obj.Set("Text", gojs.NewNative("Text", func(args []gojs.Value) (gojs.Value, error) {
		resp.writeAppend(argText(args, 0), "text/plain; charset=utf-8")
		return obj, nil
	}))

	obj.Set("Json", gojs.NewNative("Json", func(args []gojs.Value) (gojs.Value, error) {
		return writeJSONBody(resp, obj, args)
	}))

	// Ok(v)：200 + JSON。省掉一堆 `Response.Status(200); Response.Json(x);`
	obj.Set("Ok", gojs.NewNative("Ok", func(args []gojs.Value) (gojs.Value, error) {
		if resp.status == 0 {
			resp.setStatus(http.StatusOK)
		}
		return writeJSONBody(resp, obj, args)
	}))

	// Fail(code, msg)：状态码 + {"error": msg}。错误响应的形状固定下来，
	// 前端就不用为每个接口写一套解析。
	obj.Set("Fail", gojs.NewNative("Fail", func(args []gojs.Value) (gojs.Value, error) {
		code := int(toInt(args, 0, 500))
		if code < 100 || code > 599 {
			code = 500
		}
		resp.setStatus(code)
		msg := gojs.NewObject()
		msg.Set("error", gojs.String(argText(args, 1)))
		return writeJSONBody(resp, obj, []gojs.Value{msg})
	}))

	return obj
}

// writeJSONBody 写 JSON 体并返回 Response 自己（支持链式）。
func writeJSONBody(resp *jsResponse, self gojs.Value, args []gojs.Value) (gojs.Value, error) {
	var v gojs.Value = gojs.Null
	if len(args) > 0 {
		v = args[0]
	}
	s, err := gojs.ToJSON(v)
	if err != nil {
		return gojs.Null, err
	}
	if resp.status == 0 {
		resp.setStatus(http.StatusOK)
	}
	resp.writeAppend(s, "application/json; charset=utf-8")
	return self, nil
}

// toInt 取实参里的整数，非数字用 def。
func toInt(args []gojs.Value, i int, def float64) float64 {
	if i >= len(args) {
		return def
	}
	n := args[i].Float()
	if n != n {
		return def
	}
	return n
}

// argText 取实参的字符串形式，缺了就是空串。
func argText(args []gojs.Value, i int) string {
	if i >= len(args) {
		return ""
	}
	return args[i].String()
}

// readBody 读请求体，带大小上限。
func readBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	return io.ReadAll(io.LimitReader(r.Body, bodyLimit(r)+1))
}

// responseCors 实现 Response.Cors(...)：设跨域头；遇到预检就答完并终止脚本。
//
// 参数：字符串都是允许的来源，最后一个对象是选项（credentials / methods / maxAge）。
// 来源可以是运行时算出来的（比如租户表里存着），这也是它比 web/cors.json 灵活的地方。
func responseCors(resp *jsResponse, r *http.Request, args []gojs.Value) (gojs.Value, error) {
	origins := make([]string, 0, len(args))
	var opts *gojs.Object
	for _, a := range args {
		if o, ok := a.(*gojs.Object); ok {
			opts = o
			continue
		}
		if a.Kind() == gojs.KindString {
			origins = append(origins, string(a.(gojs.String)))
		}
	}
	if len(origins) == 0 {
		return gojs.Null, fmt.Errorf("Response.Cors 需要至少一个来源，例如 Response.Cors(\"https://a.example.com\")")
	}

	credentials := false
	maxAge := 600
	if opts != nil {
		if v := opts.Get("credentials"); v.Kind() == gojs.KindBool {
			credentials = bool(v.(gojs.Bool))
		}
		if v := opts.Get("maxAge"); v.Kind() == gojs.KindNumber {
			maxAge = int(float64(v.(gojs.Number)))
		}
	}

	allowAll := false
	want := map[string]bool{}
	for _, o := range origins {
		if o == "*" {
			allowAll = true
			continue
		}
		want[strings.ToLower(strings.TrimSpace(o))] = true
	}

	origin := r.Header.Get("Origin")
	preflight := r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""
	if origin == "" {
		// 同源 / curl：不需要任何 CORS 头。预检仍然要收场，否则会跑一遍业务。
		if preflight {
			resp.setStatus(http.StatusNoContent)
			return gojs.Null, gojs.ErrTerminate
		}
		return gojs.Null, nil
	}

	hit := ""
	switch {
	case allowAll && credentials:
		hit = origin // 带凭据时规范禁止回 `*`，只能回显
	case allowAll:
		hit = "*"
	case want[strings.ToLower(origin)]:
		hit = origin
	}
	if hit != "" {
		resp.setHeader("Access-Control-Allow-Origin", hit)
		resp.setHeader("Vary", "Origin")
		if credentials {
			resp.setHeader("Access-Control-Allow-Credentials", "true")
		}
	}

	if !preflight {
		return gojs.Null, nil // 普通请求：头挂好了，业务继续
	}

	// 预检：不管来源是否命中都要收场（命中才带 Allow-Origin，浏览器据此放行）
	resp.setHeader("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	ask := r.Header.Get("Access-Control-Request-Headers")
	if ask == "" {
		ask = "Content-Type, Authorization"
	}
	resp.setHeader("Access-Control-Allow-Headers", ask)
	resp.setHeader("Access-Control-Max-Age", strconv.Itoa(maxAge))
	resp.setStatus(http.StatusNoContent)
	return gojs.Null, gojs.ErrTerminate
}

package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"godb/config"
	"godb/db"
	"godb/gojs"
	"godb/hrtime"
)

// maxScriptBytes 是单个脚本的大小上限。
//
// 脚本是"人手写的接口"，正常几 KB。设上限是为了挡住误放进去的大文件（比如有人
// 把打包产物丢进 web/），读进内存再解析会白白吃掉几十 MB。
const maxScriptBytes = 1 << 20

// handleJSApp 处理 /app/* —— 把 URL 映射到 <data>/web/ 下的脚本并执行。
//
// 为什么挂在 ServeMux 的 "/app/" 上而不是加进静态资源目录：控制台前端是 embed
// 进二进制的只读资源，脚本是数据目录里可改的文件，两者生命周期完全不同。
// 用前缀分开之后，静态资源那条路径（"/"）完全不受影响。
//
// 注意 http.ServeMux 按最长前缀匹配，"/app/" 比 "/" 长，所以不会被静态资源吃掉。
func (s *Server) handleJSApp(w http.ResponseWriter, r *http.Request) {
	// 跨域要在最前面处理：预检直接答完不执行脚本，正式请求先把头挂上
	// （错误响应也要挂 —— 否则浏览器只会看到"跨域被拦"，看不到真正的报错）。
	if s.applyCORS(w, r) {
		return
	}
	if s.DB == nil {
		http.Error(w, "500: 没有可用的库", http.StatusInternalServerError)
		return
	}
	// 关掉时按 404 处理，而不是 403：这个功能整体不存在，不该让外部知道
	// 「这里本来有个脚本引擎，只是被关了」。单元测试里 Config 是 nil（没挂
	// 配置文件），当作启用。
	if s.Config != nil && !s.Config.Get().JS.EnabledOn() {
		http.Error(w, "404 not found", http.StatusNotFound)
		return
	}

	// 取绝对路径：ResolveScript 内部会把 root 转成绝对路径再拼，如果这里留着
	// 相对路径（-data 参数原样给的就是相对的），后面 filepath.Rel 会因为
	// 「一个相对一个绝对」直接失败，脚本名就退化成整条绝对路径。
	// 脚本根和数据目录走，**不跟库走**：和编辑器（/api/jsapp/file）、静态文件
	// （<数据目录>/wwwroot）保持同一个口径。
	//
	// 之前这里用的是 s.DB.Dir()：默认库恰好等于数据目录，看着没问题；但多库时
	// 编辑器列出的是 <数据目录>/web 的脚本，执行却去 <数据目录>/db/shop/web 找，
	// 同一个功能里两套根 —— 表现是「编辑器里能看见、访问 404」。
	// 一套接口服务多个库（?db=shop 只切库、不切代码）也才是更常见的用法。
	webRoot := s.siteRoot(r)
	if abs, err := filepath.Abs(webRoot); err == nil {
		webRoot = abs
	}
	// 先去 "/app"，再去前导斜杠：这样 "/app" 和 "/app/" 都会得到空串（跑 index），
	// "/app/api/x" 得到 "api/x"。只 TrimPrefix "/app/" 的话，请求 "/app" 会剩下
	// "/app"，最后去找 app.js —— 明明是这个前缀的根，却报 404。
	urlPath := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/app"), "/")

	script, params, err := gojs.ResolveRoute(webRoot, urlPath)
	if err != nil {
		switch {
		case errors.Is(err, gojs.ErrForbidden):
			// 403 而不是 404：越界是"试图访问不该访问的地方"，
			// 和"文件不存在"性质不同，混成 404 会把攻击尝试伪装成打字错误。
			log.Printf("[app] %s %s 403 %v", r.Method, r.URL.Path, err)
			http.Error(w, "403 forbidden: 路径越界", http.StatusForbidden)
		case errors.Is(err, gojs.ErrNotFound):
			http.Error(w, "404 not found: 没有这个脚本", http.StatusNotFound)
		default:
			log.Printf("[app] %s %s 500 %v", r.Method, r.URL.Path, err)
			http.Error(w, "500 internal error", http.StatusInternalServerError)
		}
		return
	}

	rel, relErr := filepath.Rel(webRoot, script)
	if relErr != nil {
		rel = script
	}
	rel = filepath.ToSlash(rel)

	// 路由级跨域（web/cors.json）：只给某些接口开跨域时用，脚本文件不用改。
	// 和全局配置一样，预检在这里直接答完，不执行脚本。
	if pol := s.corsForRoute(webRoot, rel); pol != nil {
		if s.applyCORSWith(pol, w, r) {
			log.Printf("[app] %s %s 204 预检（cors.json）", r.Method, rel)
			return
		}
	}

	s.runScript(w, r, webRoot, script, params, rel)
}

// runScript 执行一次脚本，把 Response 写下的内容发给客户端。
//
// 一请求一运行时（每次 NewInterp）：脚本之间不共享任何变量，所以不用担心
// 上一个请求的全局变量污染下一个请求。代价是每次都要重新解析 —— 脚本几 KB，
// 解析是微秒级，换来的是"绝对不会有状态串台"。
func (s *Server) runScript(w http.ResponseWriter, r *http.Request, webRoot, script string, params map[string]string, rel string) {
	start := hrtime.Now()
	// 统计在**所有出口**都要记一笔（包括 4xx/5xx 和预检），
	// 所以用 defer + 两个局部变量，而不是在每个 return 前面重复一遍。
	var (
		finalStatus int
		finalErr    string
	)
	defer func() {
		jsStat.record(jsRecord{
			At:     time.Now(),
			Method: r.Method,
			Path:   r.URL.Path,
			Script: rel,
			Site:   s.currentSite(r),
			Status: finalStatus,
			Ms:     hrtime.Since(start) / 1e6,
			Err:    finalErr,
		})
	}()

	src, st, err := readScript(script)
	if err != nil {
		finalStatus, finalErr = 500, "读取脚本失败: "+err.Error()
		log.Printf("[app] %s %s 500 读取脚本失败: %v", r.Method, r.URL.Path, err)
		http.Error(w, "500 internal error: 读取脚本失败", http.StatusInternalServerError)
		return
	}

	body, err := readBody(r)
	if err != nil {
		finalStatus, finalErr = 400, "读取请求体失败"
		http.Error(w, "400 读取请求体失败", http.StatusBadRequest)
		return
	}
	if int64(len(body)) > bodyLimit(r) {
		finalStatus, finalErr = 413, "请求体太大"
		http.Error(w, "413 请求体太大", http.StatusRequestEntityTooLarge)
		return
	}
	// 上传：文件留在内存里，由脚本决定存哪儿（不自动进 wwwroot）
	files, fileTooBig := parseUploads(r, body)
	if fileTooBig {
		finalStatus, finalErr = 413, "单个文件太大"
		http.Error(w, "413 单个文件太大（上限 16MB）", http.StatusRequestEntityTooLarge)
		return
	}

	// 脚本顶部的 `// @cors ...` 声明：由宿主在**执行之前**处理完。
	// 预检直接答 204 返回，正式请求则先把响应头挂上再跑脚本 ——
	// 脚本里因此一行跨域代码都不用写。
	if d := parseCORSDirective(src); d.found {
		if len(d.origins) == 0 {
			log.Printf("[app] %s 的 @cors 声明没写来源，已忽略", rel)
			http.Error(w, "500: // @cors 后面要写允许的来源，例如 // @cors https://a.example.com", http.StatusInternalServerError)
			return
		}
		if s.applyCORSWith(d.policy(), w, r) {
			finalStatus = 204
			log.Printf("[app] %s %s 204 预检（脚本声明）", r.Method, rel)
			return
		}
	}

	d, dbErr := s.dbForRequest(r)
	if dbErr != nil {
		// 站点不允许访问这个库：这是配置错误，说清楚允许哪些，别让人猜
		finalStatus, finalErr = 403, dbErr.Error()
		http.Error(w, "403 "+dbErr.Error(), http.StatusForbidden)
		return
	}
	// 会话惰性建：脚本只有在真正调用 db.*（会用 run → d.Exec）时才建会话。
	// 只输出文本的脚本不建会话，压测时不会在 d.sessions 里堆对象。
	group := s.newSessionGroup(w, r)
	defer group.cleanup()

	// 客户端断开（关页面、点停止、网络断）时：让 SQL 停下来（会话级取消，
	// 否则表级 2PL 会把整张表堵住），同时让脚本在下一个检查点退出。
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-r.Context().Done():
			group.cancel()
		case <-stop:
		}
	}()

	in := gojs.NewInterp()
	timeout := 5 * time.Second
	if s.Config != nil {
		timeout = s.Config.Get().JS.Timeout()
	}
	in.SetTimeout(timeout)
	in.SetCancel(func() bool { return r.Context().Err() != nil })

	// require 的边界在这里定死：能读的只有 web/ 之内的文件，别的都不给。
	// 解释器本身不碰文件系统 —— 语言层不该知道磁盘长什么样。
	in.SetModuleLoader(func(fromFile, spec string) (string, string, error) {
		abs, relName, err := gojs.ResolveModule(webRoot, fromFile, spec)
		if err != nil {
			switch {
			case errors.Is(err, gojs.ErrNotFound):
				return "", "", fmt.Errorf("找不到模块 %q（已按 ./x.js 与 ./x/index.js 找过）", spec)
			case errors.Is(err, gojs.ErrForbidden):
				return "", "", fmt.Errorf("模块路径越界：%q 超出了 web/ 目录", spec)
			}
			return "", "", err
		}
		src, _, err := readScript(abs)
		if err != nil {
			return "", "", err
		}
		return relName, string(src), nil
	})

	resp := newJSResponse()
	in.Globals().Set("Request", buildRequest(r, body, params, files, s.siteRoot(r)))
	in.Globals().Set("Response", buildResponse(resp, r, s))
	dbObj, finishTx := s.buildDBObject(d, group, in, s.siteDBLinks(r), s.dbLinkResolver(r, group), s.siteDBChoices(r))
	in.Globals().Set("db", dbObj)
	// type() / as()：类型当值。as 失败返回 null，按约定不抛错，
	// 但要留一条日志 —— 否则"为什么这里是 null"会变成最难查的问题。
	typeFn, asFn := buildTypeFuncs(d, func(msg string) {
		log.Printf("[app] %s %s", rel, msg)
	})
	in.Globals().Set("type", typeFn)
	in.Globals().Set("as", asFn)
	// 类型常量：让 db.ensure 里能写 {type: text} 而非非得 {type: "text"}。
	// 值是字符串本身，parseEnsureModels 只认字符串，两条路汇到一处。
	// 只注入引擎认得的类型名；带参数的（varchar(64)）仍写字符串。
	for _, tn := range ensureTypeConstants {
		in.Globals().Set(tn, gojs.String(tn))
	}
	in.SetFetch(s.fetchPolicy())

	// console 输出进服务端日志，带脚本名和行号 —— 不回给客户端，
	// 免得把内部结构（表名、SQL）漏到响应里。
	reqID := shortID()
	in.SetLogger(func(level, msg string, pos gojs.Pos) {
		where := rel
		if p := pos.String(); p != "" {
			where = rel + ":" + strconv.Itoa(pos.Line)
		}
		log.Printf("[app:%s] %s %s %s", reqID, level, where, msg)
	})

	// 语法树有缓存就不重复解析；缓存按 mtime+size 失效，改完保存即生效（M3-04）
	prog, parseErr := scriptAST.get(script, st, src, rel)
	if parseErr != nil {
		code, payload := scriptError(rel, parseErr)
		finalStatus, finalErr = code, parseErr.Error()
		writeJSON(w, code, payload)
		log.Printf("[app:%s] %s %s %d 语法错误 %v", reqID, r.Method, rel, code, parseErr)
		return
	}

	_, runErr := in.RunProgram(rel, prog)
	// 事务收尾要在写响应之前：脚本忘了 commit 的话，得让调用方知道"写没生效"，
	// 而不是回一个 200 让人以为存进去了。
	if rolledBack, txErr := finishTx(); runErr == nil {
		if rolledBack {
			runErr = fmt.Errorf("脚本结束时事务还没 commit 或 rollback —— 已自动回滚，未提交的写入全部丢弃")
		} else if txErr != nil {
			runErr = txErr
		}
	}
	tookMs := hrtime.Since(start) / 1e6 // 纳秒 → 毫秒

	if runErr != nil {
		// 客户端已经走了：写什么都没人收，省掉这次序列化
		if r.Context().Err() != nil {
			finalStatus = 499
			log.Printf("[app:%s] %s %s 499 已取消 %s", reqID, r.Method, rel, rel)
			return
		}
		code, payload := scriptError(rel, runErr)
		finalStatus, finalErr = code, runErr.Error()
		writeJSON(w, code, payload)
		log.Printf("[app:%s] %s %s %d %dms %v", reqID, r.Method, rel, code, tookMs, runErr)
		return
	}

	resp.flush(w, r)
	status := resp.status
	if status == 0 {
		status = http.StatusOK
	}
	finalStatus = status
	log.Printf("[app:%s] %s %s %d %dms", reqID, r.Method, rel, status, tookMs)
}

// fetchPolicy 按当前配置造出网策略；没开就返回 nil（fetch 一调就报"未开启"）。
//
// 每次请求重新解析白名单：条目通常只有个位数，解析成本远低于一次 SQL；
// 换来的是"设置页改完立刻生效"，不用重启也不用缓存失效逻辑。
func (s *Server) fetchPolicy() *gojs.FetchPolicy {
	var f config.JSFetch
	if s.Config != nil {
		f = s.Config.Get().JS.Fetch
	}
	if !f.EnabledOn() {
		return nil
	}
	p := gojs.NewFetchPolicy(f.AllowHosts, f.MaxBytes(), f.Timeout())
	if bad := p.Bad(); len(bad) > 0 {
		// 白名单写错等于没写，必须说出来 —— 否则用户以为放行了，实际一直被拒
		log.Printf("[app] 出网白名单有 %d 项无法解析，已忽略：%v", len(bad), bad)
	}
	return p
}

// dbForRequest 决定这次脚本打在哪个库上。
//
// 优先 `?db=名字`（手册 §4.5），其次 cookie `godb_db`（和控制台一致）。
// 脚本指定了库但库不存在时不静默回落 —— 那会让脚本读到另一份数据，
// 症状是"接口返回了不相干的行"，极难查。
func (s *Server) dbForRequest(r *http.Request) (*db.DB, error) {
	// db.js 写错时直接拒绝，不能静默回落到全局默认库 —— 那会让脚本在用户
	// 以为"白名单还生效"的情况下读到另一份数据，是最难查的那种错。
	if _, bad := s.loadSiteDBCfg(r); bad {
		return nil, fmt.Errorf("站点 %s 的 db.js 配置错误，已拒绝执行脚本（详见控制台日志）", s.currentSite(r))
	}
	if name := r.URL.Query().Get("db"); name != "" && s.DBs != nil {
		// 站点白名单先于"库存不存在"：越权访问不该因为库名拼对就放过去
		if !s.siteAllowsDB(r, name) {
			return nil, fmt.Errorf("站点 %s 不能访问库 %s（允许：%s）",
				s.currentSite(r), name, s.siteDBList(r))
		}
		if d, err := s.DBs.Get(name); err == nil {
			return d, nil
		}
	}
	// 其次看 cookie 里记住的「当前库」。cookie 名按站点分开，所以不会串站；
	// 但白名单仍然要过一遍 —— 站点配置可能后来收窄了，那时该明确报错，
	// 而不是默默把人带到别的库上。
	if s.DBs != nil {
		if name := s.cookieDBName(r); name != "" {
			if !s.siteAllowsDB(r, name) {
				return nil, fmt.Errorf("站点 %s 不能访问库 %s（允许：%s）",
					s.currentSite(r), name, s.siteDBList(r))
			}
			if d, err := s.DBs.Get(name); err == nil {
				return d, nil
			}
		}
	}
	// 再其次用站点自己配的默认库 —— 副站点通常只服务一个库，
	// 不该让脚本每次都在 URL 上带 ?db=。
	if name := s.siteDefaultDB(r); name != "" && s.DBs != nil {
		if d, err := s.DBs.Get(name); err == nil {
			return d, nil
		}
	}
	return s.currentDB(r), nil
}

// scriptError 把脚本错误转成（状态码, 响应体）。
//
// 响应体形状固定成 {error, message, file, line, col, stack?}：前端和日志
// 都能直接读，不用为每种错误写一套解析。
func scriptError(file string, err error) (int, map[string]interface{}) {
	out := map[string]interface{}{
		"error":   "runtime_error",
		"message": err.Error(),
		"file":    file,
	}

	var se *gojs.SyntaxError
	var te *gojs.TimeoutError
	var re *gojs.RuntimeError

	switch {
	case errors.As(err, &se):
		out["error"] = "syntax_error"
		out["message"] = se.Msg
		out["line"], out["col"] = se.Pos.Line, se.Pos.Col
		return http.StatusInternalServerError, out

	case errors.As(err, &te):
		// 超时不是脚本写错了，是跑太久。给 504 让调用方能区分
		// （脚本 bug 改代码，超时要改查询或调配置）。
		out["error"] = "timeout"
		out["message"] = te.Error()
		return http.StatusGatewayTimeout, out

	case errors.As(err, &re):
		out["message"] = re.Msg
		if re.Pos.Valid() {
			out["line"], out["col"] = re.Pos.Line, re.Pos.Col
			out["file"] = re.Pos.File
		}
		// 调用栈：调试时最值钱的信息，格式和第 7 章一致
		frames := make([]string, 0, len(re.Stack))
		for _, f := range re.Stack {
			name := f.Func
			if name == "" {
				name = "anonymous"
			}
			if p := f.Pos.String(); p != "" {
				frames = append(frames, name+" ("+p+")")
			} else {
				frames = append(frames, name)
			}
		}
		if len(frames) > 0 {
			out["stack"] = frames
		}
		return http.StatusInternalServerError, out
	}

	// 宿主自己报的错（比如 db 参数类型不对）：500，但别把内部细节藏起来
	return http.StatusInternalServerError, out
}

// shortID 给一次请求生成短标识，用来把同一请求的多行日志串起来。
func shortID() string {
	id := newID()
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// readScript 读脚本源码，带大小上限。顺带把 FileInfo 返回给 AST 缓存做失效判据。
func readScript(path string) ([]byte, os.FileInfo, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if st.Size() > maxScriptBytes {
		return nil, nil, fmt.Errorf("脚本 %d 字节，超过上限 %d", st.Size(), maxScriptBytes)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	return b, st, nil
}

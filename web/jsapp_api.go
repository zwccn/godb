package web

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"godb/db"
	"godb/gojs"
	"godb/site"
)

// 「JS 应用」页的后端：脚本清单 + 运行统计。
//
// 做这个页面的理由很实际：脚本是"放个文件就生效"，所以没人知道一共有多少个接口、
// 哪些在报错、哪个慢。接口返回的这些东西正好是"抬头看一眼"的量。

// jsappScript 是清单里的一行。
type jsappScript struct {
	// Module 表示这是 lib/ 下的模块（给 require 用，不挂路由）。
	// 前端据此标一行「模块」，免得有人照着 URL 去访问它。
	Module bool   `json:"module,omitempty"`
	Path   string `json:"path"`  // 相对 web/：api/partner.js
	URL    string `json:"url"`   // 访问路径：/app/api/partner（参数段写成 :id）
	Size   int64  `json:"size"`  // 字节
	MTime  string `json:"mtime"` // 便于看出"哪个是刚改的"
	// Summary 是文件开头那行 `// 说明`。概览页的卡片靠它说清"这个接口干什么" ——
	// 光看路径猜不出来，而脚本里本来就有这行注释。
	Summary string `json:"summary,omitempty"`
}

// jsappOverview 是顶部那排数字。
type jsappOverview struct {
	Calls    int64 `json:"calls"`
	Errors   int64 `json:"errors"`
	Timeouts int64 `json:"timeouts"`
	AvgMs    int64 `json:"avgMs"`
	MaxMs    int64 `json:"maxMs"`
	// P95Ms 比平均值更能看出"偶尔卡一下"，也不像最大值那样被一次冷启动带偏
	P95Ms      int64 `json:"p95Ms"`
	Scripts    int   `json:"scripts"`
	TimeoutSec int   `json:"timeoutSec"`
}

type jsappView struct {
	Enabled bool          `json:"enabled"`
	WebRoot string        `json:"webRoot"`
	Scripts []jsappScript `json:"scripts"`
	// Statics 是 wwwroot/ 下的静态文件（原样发给浏览器）。它们不参与脚本路由，
	// 但内容管理要能看能改 —— 否则建了静态站点却只能去磁盘上改 HTML。
	Statics  []jsappScript  `json:"statics"`
	Overview jsappOverview  `json:"overview"`
	Recent   []jsRecord     `json:"recent"`
	ByScript []jsScriptStat `json:"byScript"`
	CanOpen  bool           `json:"canOpen"` // 目录能不能列（不能时前端提示"目录不存在"）
	// Trend 是最近 60 分钟每分钟的调用量（空桶也下发，前端不用补零）
	Trend []jsTrendPoint `json:"trend"`
	// Dirs 是所有子目录（相对 web/，含空目录）—— 资源管理器的树靠它
	// 才能显示"刚建好还没放文件"的目录
	Dirs []string `json:"dirs"`
}

// handleJSAppStats 提供 /api/jsapp。
func (s *Server) handleJSAppStats(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		// 只有一个动作：清空统计
		jsStat.reset()
		writeJSON(w, http.StatusOK, map[string]string{"ok": "1"})
		return
	}

	root := s.siteRoot(r)
	view := jsappView{
		Enabled: s.Config == nil || s.Config.Get().JS.EnabledOn(),
		WebRoot: root,
		CanOpen: root != "",
	}
	if s.Config != nil {
		view.Overview.TimeoutSec = int(s.Config.Get().JS.Timeout().Seconds())
	}

	writeJSON(w, http.StatusOK, s.fillJSAppView(view))
}

// fillJSAppView 把清单与统计填进去（拆出来是为了测试里能直接调）。
func (s *Server) fillJSAppView(v jsappView) jsappView {
	if v.CanOpen {
		v.Scripts, v.Dirs = listScripts(v.WebRoot)
		v.Statics = listStatics(v.WebRoot)
	}
	v.Overview.Scripts = len(v.Scripts)

	recent, byScript, calls, errs, timeouts, totalMs := jsStat.snapshot()
	v.Recent = recent
	v.ByScript = byScript
	v.Overview.Calls = calls
	v.Overview.Errors = errs
	v.Overview.Timeouts = timeouts
	if calls > 0 {
		v.Overview.AvgMs = totalMs / calls
	}
	v.Overview.P95Ms = p95Of(recent)
	v.Trend = jsStat.trendSince(time.Now())
	for _, st := range byScript {
		if st.MaxMs > v.Overview.MaxMs {
			v.Overview.MaxMs = st.MaxMs
		}
	}
	if v.Recent == nil {
		v.Recent = []jsRecord{}
	}
	if v.ByScript == nil {
		v.ByScript = []jsScriptStat{}
	}
	if v.Scripts == nil {
		v.Scripts = []jsappScript{}
	}
	if v.Dirs == nil {
		v.Dirs = []string{}
	}
	return v
}

// listScripts 列出 web/ 下所有 .js 与所有目录。
//
// 只收 .js（d.ts、json、css 都在 wwwroot 那边，列出来只是噪音）；
// 不递归进隐藏目录（.git 之类）。两份结果都按路径排序，
// 保证刷新两次看到的顺序一致 —— 树的顺序跳来跳去比不显示还烦。

// listStatics 列出 wwwroot/ 下的文件：HTML、CSS、前端 JS、图片……
//
// 和 listScripts 是两回事：那边是"服务端执行"的接口，这边是"原样发给浏览器"
// 的资源。分开放，内容管理里才好说清楚某一行点开是干嘛的。
func listStatics(root string) []jsappScript {
	if root == "" {
		return nil
	}
	dir := filepath.Join(root, "wwwroot")
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil
	}
	var out []jsappScript
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") && p != dir {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		st, err := d.Info()
		if err != nil {
			return nil
		}
		// 浏览器看到的地址。注意静态文件挂在 /wwwroot/ 下，**不是**根 ——
		// 根只做一件事：有 index.html 就拿它当首页（SPA 回退）。
		// 写错成 "/" + 去掉前缀，界面上给的地址会 404。
		urlPath := "/" + rel
		out = append(out, jsappScript{
			Path:  rel,
			URL:   urlPath,
			Size:  st.Size(),
			MTime: st.ModTime().Format(time.RFC3339),
		})
		return nil
	})
	return out
}

func listScripts(root string) ([]jsappScript, []string) {
	var out []jsappScript
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 读不动的跳过，不影响整体清单
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") && path != root {
				return filepath.SkipDir
			}
			// wwwroot 是静态资源目录，不是接口目录：里面的 .js 是给浏览器加载的，
			// 列进"脚本清单"会让人以为 /app/wwwroot/x.js 是个接口。
			//
			// 注意这里不能写 path == root：那是"根本身"，永远比不过子目录，
			// 条件写成那样等于没写（踩过一次，树里还是冒出 wwwroot/css/img）。
			if name == "wwwroot" {
				return filepath.SkipDir
			}
			if path != root {
				if rel, err := filepath.Rel(root, path); err == nil {
					dirs = append(dirs, filepath.ToSlash(rel))
				}
			}
			return nil
		}
		if !strings.HasSuffix(name, ".js") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		st, err := d.Info()
		if err != nil {
			return nil
		}
		out = append(out, jsappScript{
			Path:    rel,
			URL:     scriptURL(rel),
			Size:    st.Size(),
			MTime:   st.ModTime().Format(time.RFC3339),
			Summary: scriptSummary(path),
			// lib/ 下的是模块：不挂路由，界面上标出来
			Module: rel == "lib" || strings.HasPrefix(rel, "lib/"),
		})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	sort.Strings(dirs)
	return out, dirs
}

// scriptSummary 取文件开头那行 `// 说明`。
//
// 只读前 2KB：注释都在前面，整文件读进来在脚本变多时是白费 I/O。
// 找不到就返回空串 —— 卡片上少一行字，比编一句"这是一个接口"好。
func scriptSummary(full string) string {
	f, err := os.Open(full)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf := make([]byte, 2048)
	n, _ := f.Read(buf)
	for _, line := range strings.Split(string(buf[:n]), "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if !strings.HasPrefix(t, "//") {
			// 第一行不是注释就放弃：可能是 shebang 或直接就是代码
			continue
		}
		t = strings.TrimSpace(strings.TrimPrefix(t, "//"))
		if t == "" {
			continue
		}
		r := []rune(t)
		if len(r) > 60 {
			t = string(r[:60]) + "…"
		}
		return t
	}
	return ""
}

// scriptURL 把脚本路径翻成访问路径：`api/users/[id].js` → `/app/api/users/:id`。
//
// 用 `:id` 而不是原始方括号：页面上是给人看的，`:id` 一眼就知道"这一段是参数"。
func scriptURL(rel string) string {
	rel = strings.TrimSuffix(rel, ".js")
	if strings.HasSuffix(rel, "/index") {
		rel = strings.TrimSuffix(rel, "/index")
	}
	if rel == "index" {
		return "/app"
	}
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, "[") && strings.HasSuffix(p, "]") {
			parts[i] = ":" + strings.Trim(p, "[]")
		}
	}
	return "/app/" + strings.Join(parts, "/")
}

// ---- 单个脚本：内容 + 符号 ----
//
// 编辑器要三样东西：源码、这份源码里的名字、它 require 进来的模块导出了什么。
// 全在这一条响应里给出，前端不用为补全再发一轮请求。

type jsappFileView struct {
	Path    string            `json:"path"`
	Content string            `json:"content"`
	Size    int64             `json:"size"`
	ETag    string            `json:"etag"`
	MTime   string            `json:"mtime"`
	Symbols *gojs.FileSymbols `json:"symbols,omitempty"`
	Modules []jsappModule     `json:"modules"`
	Error   *jsappSyntaxError `json:"error,omitempty"`
	// CanEdit 告诉前端"能不能改"：远程会话只读（写脚本等于让服务器执行代码）
	CanEdit bool `json:"canEdit"`
	// Vars 是"哪个变量装的是哪张表的哪些列"。
	//
	// 两个来源：源码里的 `@type` 注解（准，用户明说了），以及从 SQL 里看出来的
	// 形状（`select * from employees` 这种，表名就写在语句里，没必要再让用户写一遍）。
	// 合并成一张表下发，前端不用关心是从哪来的。
	Vars map[string]jsappVar `json:"vars,omitempty"`
	// Tables 是本库所有表名，供"注解里补全表名"用。
	Tables []string `json:"tables,omitempty"`
	// Schemas 是这个文件里 `db.from("表")` 提到的那几张表的列。
	// 补全用：写 `.where((e) => e.` 时要知道 e 是哪张表、有哪些列 —— 这份数据
	// 从源码里的表名现查，不猜。只带文件里出现的表，不整库下发。
	Schemas map[string][]jsappColumn `json:"schemas,omitempty"`
	// Chains 是"变量 → 表名"：`const q = db.table.employees` 或 `= db.from("x")`。
	//
	// 补全用：脚本常把构造器先赋给变量再链式（`q.where((e) => e.`），
	// 这时源码里最近的位置没有 db.table/db.from，只能靠这张表把变量认回来。
	// 走别名库的写成 "别名:表名"，前端按这个键去 LinkSchemas 里找列。
	Chains map[string]string `json:"chains,omitempty"`
	// Links 是 db.js 登记的别名（db1 = from("shop")）：`db.` 之后列出来，
	// `db.db1.` 走和 `db.` 同一份方法表。
	Links map[string]string `json:"links,omitempty"`
	// LinkTables 是每个别名那个库的表名（只给名字，`db.db1.table.` 和
	// `db.db1.from("` 之后补全用）。
	LinkTables map[string][]string `json:"linkTables,omitempty"`
	// LinkSchemas 是别名库的列：别名 → 表 → 列。
	// 只为"这个文件里出现过的别名"下发，免得一个文件背上所有库的表结构。
	LinkSchemas map[string]map[string][]jsappColumn `json:"linkSchemas,omitempty"`
	// Hint 是补全用的内置名字表。跟着文件一起下发，前端打开一个文件就
	// 拿到了画龙点睛的那份数据，不用再发一轮请求。
	Hint *jsHintView `json:"hint,omitempty"`
}

// jsappModule 是一次 require 解析后的结果。
type jsappModule struct {
	Spec    string        `json:"spec"`
	File    string        `json:"file"`             // 相对 web/；解析失败时为空
	Module  string        `json:"module,omitempty"` // 整体接收时的变量名
	Names   []string      `json:"names,omitempty"`  // 解构出来的本地名
	Exports []gojs.Symbol `json:"exports"`
	Error   string        `json:"error,omitempty"`
}

// jsappSyntaxError 与脚本运行期的报错同形状（行列 + 人话），
// 编辑器在行号槽上标红时直接用。
type jsappSyntaxError struct {
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	Message string `json:"message"`
}

// handleJSAppFile 提供 /api/jsapp/file?path=api/users.js。
func (s *Server) handleJSAppFile(w http.ResponseWriter, r *http.Request) {
	// PUT 走保存（那条路有自己的"只允许本机"判断）
	if r.Method == http.MethodPut {
		s.handleJSAppSave(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	root := s.siteRoot(r)
	if root == "" {
		writeJSON(w, http.StatusOK, map[string]string{"error": "这个实例没有数据目录"})
		return
	}
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	if rel == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 path 参数"})
		return
	}

	full, err := gojs.ResolveFile(root, rel)
	if err != nil {
		code := http.StatusNotFound
		if err == gojs.ErrForbidden {
			code = http.StatusForbidden
		}
		writeJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	st, err := os.Stat(full)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "文件读不到"})
		return
	}
	if st.Size() > maxScriptBytes {
		writeJSON(w, http.StatusOK, map[string]string{
			"error": "这个文件超过 " + strconv.FormatInt(maxScriptBytes, 10) + " 字节，不在页面里打开",
		})
		return
	}
	src, err := os.ReadFile(full)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读取失败：" + err.Error()})
		return
	}

	view := jsappFileView{
		Path:    filepath.ToSlash(rel),
		Content: string(src),
		Size:    st.Size(),
		ETag:    etagOf(st),
		MTime:   st.ModTime().Format(time.RFC3339),
		Modules: []jsappModule{},
		Hint:    &jsHintView{Globals: jsHintGlobals, Keywords: jsHintKeywords, QueryMembers: jsHintQueryMembers, Links: s.siteDBLinks(r), DBs: s.siteDBChoices(r)},
		CanEdit: isLocalRequest(r),
	}

	// 注解在语法错误时也要解析：用户常常先写注解和声明、再补函数体，
	// 这时候没有列名补全等于没法往下写。
	view.Vars, view.Tables, view.Schemas = s.buildVars(r, view.Path, view.Content)
	view.Links, view.LinkTables, view.LinkSchemas = s.buildLinkHints(r, view.Content)
	view.Chains = chainTables(view.Content)

	syms, perr := gojs.ExtractSymbols(view.Path, view.Content)
	if perr != nil {
		// 语法错误时照样把源码给出去 —— 用户要能看见并改它，只是没有补全
		if e, ok := perr.(*gojs.SyntaxError); ok {
			view.Error = &jsappSyntaxError{Line: e.Pos.Line, Col: e.Pos.Col, Message: e.Msg}
		} else {
			view.Error = &jsappSyntaxError{Line: 1, Col: 1, Message: perr.Error()}
		}
	} else {
		view.Symbols = syms
		view.Modules = resolveRequires(root, view.Path, syms.Requires)
	}
	writeJSON(w, http.StatusOK, view)
}

// resolveRequires 把每个 require 落到具体文件，并带出它的导出名。
//
// 只解一层：a.js → b.js → c.js 这种链，补全 c 的名字对写 a 的人没意义
// （a 里根本没引 c）。少一层递归，少一堆"循环依赖怎么办"的问题。
func resolveRequires(root, fromRel string, reqs []gojs.RequireRef) []jsappModule {
	out := make([]jsappModule, 0, len(reqs))
	for _, rq := range reqs {
		m := jsappModule{Spec: rq.Spec, Module: rq.Module, Names: rq.Names, Exports: []gojs.Symbol{}}
		full, relName, err := gojs.ResolveModule(root, fromRel, rq.Spec)
		if err != nil {
			m.Error = err.Error()
			out = append(out, m)
			continue
		}
		m.File = relName
		src, err := os.ReadFile(full)
		if err != nil {
			m.Error = "读不到模块文件"
			out = append(out, m)
			continue
		}
		syms, err := gojs.ExtractSymbols(relName, string(src))
		if err != nil {
			m.Error = "模块里有语法错误，暂时取不到导出名"
			out = append(out, m)
			continue
		}
		if syms.Exports != nil {
			m.Exports = syms.Exports
		}
		out = append(out, m)
	}
	return out
}

// etagOf 用「修改时间 + 大小」当版本号：保存时前端拿它做冲突检测。
//
// 不用哈希：这个值要能随文件内容变，而 mtime 已经把"别人改过"这件事表达了；
// 大小兜住"同一秒内被改且长度不变"这种极小概率的情况。
func etagOf(st os.FileInfo) string {
	return strconv.FormatInt(st.ModTime().UnixNano(), 10) + "-" + strconv.FormatInt(st.Size(), 10)
}

// jsappColumn 是补全/悬停需要的一列。
type jsappColumn struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// 不加 omitempty：false 也要显式下发，前端用它决定提示里写不写"可空"。
	// 省掉 false 会让前端拿不到字段、只能靠 undefined 判断，容易写成"看起来都对"的错。
	NotNull bool `json:"notNull"`
}

// jsappVar 描述一个变量指向的行形状。
type jsappVar struct {
	Table   string        `json:"table"`
	Source  string        `json:"source"` // "annotation"（用户写的）/ "inferred"（从 SQL 看出来）
	Columns []jsappColumn `json:"columns"`
}

// buildVars 汇总"变量 → 行形状"：先放注解，再补 SQL 推断出来的空缺。
//
// 注解优先：用户写了注解就是明说了，不该被我们的推断覆盖（哪怕推断看起来更细）。
//
// 库必须按**这次请求**解析，不能用 s.DB（主库）：副站点脚本跑在自己配的默认库上，
// 而编辑器是从主站点打开的。以前拿主库的表下发，blog 站点会看到 default 的
// articles、employees，照着补全写完运行就报「不能读取 null 的属性」——
// 补全给了实际不存在的东西，比不给更坏。dbForRequest 和脚本运行走的是同一套
// （?db= / cookie / 站点默认库），两边看到的表就一致了。
func (s *Server) buildVars(r *http.Request, file, content string) (map[string]jsappVar, []string, map[string][]jsappColumn) {
	// 编辑器从主站点打开副站点的文件靠 ?site= 指路（站点 context 只在实际站点路由上才有）。
	// 补上这层标记，dbForRequest 才会走副站点自己的默认库，和脚本运行一致。
	r = r.WithContext(site.NewContext(r.Context(), s.siteNameFor(r)))
	d, err := s.dbForRequest(r)
	if err != nil || d == nil {
		// 站点指定的库打不开：明确不给补全，而不是拿主库的表凑数骗人。
		return nil, nil, nil
	}
	infos := d.Tables()
	byName := make(map[string]db.TableInfo, len(infos))
	names := make([]string, 0, len(infos))
	for _, t := range infos {
		byName[strings.ToLower(t.Name)] = t
		names = append(names, t.Name)
	}
	sort.Strings(names)

	out := map[string]jsappVar{}
	colsOf := func(t db.TableInfo, only []string) []jsappColumn {
		if len(only) == 0 {
			cols := make([]jsappColumn, 0, len(t.Columns))
			for _, c := range t.Columns {
				cols = append(cols, jsappColumn{Name: c.Name, Type: c.Type, NotNull: c.NotNull})
			}
			return cols
		}
		// 只取 select 里点到的列，顺序照 select 写
		byCol := make(map[string]jsappColumn, len(t.Columns))
		for _, c := range t.Columns {
			byCol[strings.ToLower(c.Name)] = jsappColumn{Name: c.Name, Type: c.Type, NotNull: c.NotNull}
		}
		cols := make([]jsappColumn, 0, len(only))
		for _, n := range only {
			if c, ok := byCol[strings.ToLower(n)]; ok {
				cols = append(cols, c)
			}
		}
		return cols
	}

	for _, a := range gojs.ParseTypeAnnotations(content) {
		t, ok := byName[strings.ToLower(a.Table)]
		if !ok {
			continue // 表不存在：不给假列（编辑器里会显示"没有可补全的列"）
		}
		out[a.Var] = jsappVar{Table: t.Name, Source: "annotation", Columns: colsOf(t, nil)}
	}

	// as(...) 的标注排在注解之后、推断之前：它是用户明确写的，比我们猜的可靠
	for name, shape := range asShapes(d, file, content) {
		if _, done := out[name]; done {
			continue
		}
		if shape.Table != "" {
			t, ok := byName[strings.ToLower(shape.Table)]
			if !ok {
				continue
			}
			out[name] = jsappVar{Table: t.Name, Source: "as", Columns: colsOf(t, nil)}
			continue
		}
		cols := make([]jsappColumn, 0, len(shape.Fields))
		for _, f := range shape.Fields {
			typ := f.Kind
			if f.Kind == "array" {
				typ = "[" + f.Elem + "]"
			}
			cols = append(cols, jsappColumn{Name: f.Name, Type: typ, NotNull: !f.Nullable})
		}
		out[name] = jsappVar{Source: "as", Columns: cols}
	}

	for name, shape := range inferRowShapes(d, file, content) {
		if _, done := out[name]; done {
			continue // 注解优先
		}
		t, ok := byName[strings.ToLower(shape.Table)]
		if !ok {
			continue
		}
		out[name] = jsappVar{Table: t.Name, Source: "inferred", Columns: colsOf(t, shape.Columns)}
	}
	if len(out) == 0 {
		out = nil
	}

	// 表结构随文件一起下发：写 `db.table.employees.where((e) => e.` 时，前端要立刻
	// 知道这张表有哪些列 —— 这是 lambda 写法好不好用的关键（写错列名在编辑期就能发现）。
	//
	// 为什么发**全库**而不是"文件里出现过的表"：补全发生在打字过程中，那时文本还没
	// 保存，服务端手里的旧内容自然不含刚写的表名。少发就等于"刚写的补不出来"。
	// 上限 200 张表兜底：真到那个量级，一次全发会明显拖慢打开文件。
	schemas := map[string][]jsappColumn{}
	for _, t := range infos {
		if len(schemas) >= 200 {
			break
		}
		schemas[t.Name] = colsOf(t, nil)
	}
	if len(schemas) == 0 {
		schemas = nil
	}
	return out, names, schemas
}

// chainTables 找出"变量 → 表名"：`const q = db.table.emp`、`let q = db.from("emp")`。
//
// 只认这两种一眼看得出的赋值。`q = db.from(tblName)` 这种表名是变量的情况不推 ——
// 猜错了补全会给别的表的列，比不补更糟。
//
// 多表写成 "a+b+c"：补全按 + 拆开，lambda 的第 N 个参数对第 N 张表。
// 走别名库的（`const q = db.old.from("emp")`）值再加 "old:" 前缀：补全时按这个键
// 去 LinkSchemas[old][emp] 拿列，和默认库的同名表区分开。
func chainTables(content string) map[string]string {
	// 先找赋值左值 + `db[.alias].table.X` 或 `db[.alias].from(...)` 的开头。
	head := regexp.MustCompile(`(?:const|let)\s+([A-Za-z_$][\w$]*)\s*=\s*db\s*\.\s*(?:([A-Za-z_$][\w$]*)\s*\.\s*)?(table\s*\.\s*[A-Za-z_]\w*|from\s*\()`)
	// 再从 from( 之后取连续的字符串字面量表名（三表以上也认）。
	quoted := regexp.MustCompile(`"([A-Za-z_]\w*)"`)
	out := map[string]string{}
	for _, m := range head.FindAllStringSubmatchIndex(content, -1) {
		name := content[m[2]:m[3]]
		alias := ""
		if m[4] >= 0 {
			alias = content[m[4]:m[5]] // 可选的别名库前缀（db.old.from）
		}
		rest := content[m[6]:m[7]]
		var tables []string
		if strings.HasPrefix(rest, "table") {
			// `table.emp` —— 直接取那个标识符
			tn := regexp.MustCompile(`table\s*\.\s*([A-Za-z_]\w*)`).FindStringSubmatch(rest)
			if len(tn) == 2 {
				tables = []string{tn[1]}
			}
		} else {
			// `from(` —— 从它后面取连续字面量，遇到非逗号字面量就停
			inside := content[m[7]:]
			for _, q := range quoted.FindAllStringSubmatchIndex(inside, -1) {
				// 允许逗号+空白间隔；第一个字面量前也只允许空白
				gap := inside[:q[0]]
				if strings.TrimSpace(gap) != "" && !strings.HasSuffix(strings.TrimSpace(gap), ",") {
					break
				}
				if len(tables) > 0 && !strings.HasSuffix(strings.TrimSpace(gap), ",") {
					break
				}
				tables = append(tables, inside[q[2]:q[3]])
			}
		}
		if len(tables) == 0 {
			continue
		}
		key := strings.Join(tables, "+")
		if alias != "" {
			key = alias + ":" + key
		}
		out[name] = key
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// buildLinkHints 给"别名库"准备补全数据：表名，以及文件里用到的那些别名的列。
//
// 别名来自站点 db.js（db1 = from("shop")）。库打不开或不在白名单时直接跳过：
// 补全宁可没有，也不能拿别的库的表结构凑数。
func (s *Server) buildLinkHints(r *http.Request, content string) (links map[string]string, linkTables map[string][]string, linkSchemas map[string]map[string][]jsappColumn) {
	links = s.siteDBLinks(r)
	if len(links) == 0 || s.DBs == nil {
		return links, nil, nil
	}
	// 和 buildVars 一样：控制台打开副站点的文件靠 ?site= 指路。
	r = r.WithContext(site.NewContext(r.Context(), s.siteNameFor(r)))
	linkTables = map[string][]string{}
	for alias, name := range links {
		if !s.siteAllowsDB(r, name) {
			continue
		}
		d, err := s.DBs.Get(name)
		if err != nil {
			continue
		}
		infos := d.Tables()
		names := make([]string, 0, len(infos))
		for _, t := range infos {
			names = append(names, t.Name)
		}
		sort.Strings(names)
		linkTables[alias] = names

		// 列只给"文件里真的提到了这个别名"的库：一个文件挂上所有库的
		// 全部表结构，打开就会慢，而且大部分用不上。
		if !regexp.MustCompile(`\bdb\s*\.\s*` + regexp.QuoteMeta(alias) + `\b`).MatchString(content) {
			continue
		}
		if linkSchemas == nil {
			linkSchemas = map[string]map[string][]jsappColumn{}
		}
		cols := map[string][]jsappColumn{}
		for i, t := range infos {
			if i >= 200 { // 和默认库同一个上限：真到那量级全发会拖慢打开文件
				break
			}
			list := make([]jsappColumn, 0, len(t.Columns))
			for _, c := range t.Columns {
				list = append(list, jsappColumn{Name: c.Name, Type: c.Type, NotNull: c.NotNull})
			}
			cols[t.Name] = list
		}
		linkSchemas[alias] = cols
	}
	if len(linkTables) == 0 {
		linkTables = nil
	}
	return links, linkTables, linkSchemas
}

// resolveRequires 把每个 require 落到具体文件，并带出它的导出名。
//
// 只解一层：a.js → b.js → c.js 这种链，补全 c 的名字对写 a 的人没意义
// （a 里根本没引 c）。少一层递归，少一堆"循环依赖怎么办"的问题。

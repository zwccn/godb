package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"godb/config"
	"godb/gojs"
)

// 工作区的文件增删改：新建、改名、删除。
//
// 三条边界，和"改脚本"同一套理由（见 jsapp_edit.go）：
//
//  1. **只有本机能写**。这几个操作等于在服务器上动文件，比改内容更狠
//     （能删、能把 api/ 整个改名）。远程会话可以看，不能动。
//  2. **删除不真删**。一律挪进 `<data>/.jsapp-trash/<站点>/<时间戳>/`，
//     手滑删掉的东西还能捞回来，而且回收站不在站点目录里 —— 不会变成接口。
//  3. **路径不许跑出站点目录**。规则和 ResolveFile 完全一样（不认反斜杠、
//     不认 `..`），只是目标可以还不存在。

// maxTrashKeep 是回收站保留的天数：超过就顺手清掉。
// 不做定时任务 —— 有人来删东西时顺手清一次，够用且没有后台 goroutine。
const maxTrashKeep = 7 * 24 * time.Hour

// isSiteDBFile 判断相对路径是不是站点的库配置文件。只认根目录的 db.js ——
// 子目录里同名的文件是普通模块，不该拦。
func isSiteDBFile(rel string) bool {
	return filepath.ToSlash(filepath.Clean(rel)) == config.SiteDBFile
}

const dbFileLocked = "db.js 是站点的库配置文件：可以在文件列表里打开它编辑内容，但不能在这里新建、改名或删除它（删掉会静默变成不限库）"

type jsFileOpReq struct {
	Path string `json:"path"` // 新建/删除的目标
	To   string `json:"to"`   // 改名的目标
	Dir  bool   `json:"dir"`  // 新建的是目录
}

// handleJSAppNew 新建文件或目录。POST /api/jsapp/new
func (s *Server) handleJSAppNew(w http.ResponseWriter, r *http.Request) {
	root, req, ok := s.jsFileOpPrelude(w, r)
	if !ok {
		return
	}
	full, err := gojs.ResolveNewFile(root, req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": jsPathError(err)})
		return
	}
	if isSiteDBFile(req.Path) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": dbFileLocked})
		return
	}
	if _, err := os.Stat(full); err == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "已经有一个同名文件或目录了"})
		return
	}
	if req.Dir {
		if err := os.MkdirAll(full, 0o755); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "建目录失败：" + err.Error()})
			return
		}
	} else {
		// 父目录一起建：想新建 api/v2/x.js 时不该先让人手工建两层目录
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "建目录失败：" + err.Error()})
			return
		}
		if err := os.WriteFile(full, []byte(newScriptTemplate(req.Path)), 0o644); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "建文件失败：" + err.Error()})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "path": filepath.ToSlash(req.Path)})
}

// handleJSAppRename 改名 / 移动。POST /api/jsapp/rename
func (s *Server) handleJSAppRename(w http.ResponseWriter, r *http.Request) {
	root, req, ok := s.jsFileOpPrelude(w, r)
	if !ok {
		return
	}
	req.To = strings.TrimSpace(req.To)
	if req.To == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 to 参数（新名字）"})
		return
	}
	// from 允许是目录（改名整条 api/ 是常见需求），所以同样走 ResolveNewFile + 自己 stat
	from, err := gojs.ResolveNewFile(root, req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": jsPathError(err)})
		return
	}
	if _, err := os.Stat(from); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "要改名的文件或目录不在了"})
		return
	}
	to, err := gojs.ResolveNewFile(root, req.To)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": jsPathError(err)})
		return
	}
	if isSiteDBFile(req.Path) || isSiteDBFile(req.To) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": dbFileLocked})
		return
	}
	if _, err := os.Stat(to); err == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "目标已经有同名文件或目录了"})
		return
	}
	// 目录不能挪进自己里面（`a` → `a/b` 会把它弄丢）
	if to == from || strings.HasPrefix(to, from+string(filepath.Separator)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能把一个目录移动到它自己里面"})
		return
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "建目录失败：" + err.Error()})
		return
	}
	if err := os.Rename(from, to); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "改名失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "path": filepath.ToSlash(req.To)})
}

// handleJSAppDelete 删除（挪进回收站）。POST /api/jsapp/delete
func (s *Server) handleJSAppDelete(w http.ResponseWriter, r *http.Request) {
	root, req, ok := s.jsFileOpPrelude(w, r)
	if !ok {
		return
	}
	full, err := gojs.ResolveNewFile(root, req.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": jsPathError(err)})
		return
	}
	if filepath.Clean(full) == filepath.Clean(mustAbs(root)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "不能删站点根目录"})
		return
	}
	if isSiteDBFile(req.Path) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": dbFileLocked})
		return
	}
	if _, err := os.Stat(full); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "这个文件或目录不在了"})
		return
	}

	rel, err := relToRoot(root, full)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": jsPathError(err)})
		return
	}
	trashDir := filepath.Join(s.dataRoot(), ".jsapp-trash", s.siteNameFor(r),
		time.Now().Format("20060102-150405"))
	into := filepath.Join(trashDir, rel)
	if err := os.MkdirAll(filepath.Dir(into), 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "准备回收站失败：" + err.Error()})
		return
	}
	// 同盘 rename 最快；跨盘（数据目录和站点目录不在一个卷，理论上不会有）退回复制
	if err := os.Rename(full, into); err != nil {
		if err2 := copyTree(full, into); err2 != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{
				"error": "移进回收站失败：" + err2.Error(),
			})
			return
		}
		if err2 := os.RemoveAll(full); err2 != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{
				"error": "已复制到回收站，但删不掉原文件：" + err2.Error(),
			})
			return
		}
	}
	pruneTrash(filepath.Join(s.dataRoot(), ".jsapp-trash"), maxTrashKeep)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":    true,
		"trash": filepath.ToSlash(filepath.Join(".jsapp-trash", s.siteNameFor(r), filepath.Base(trashDir), rel)),
	})
}

// jsFileOpPrelude 是三个写操作共用的闸门：只允许本机、要有站点目录、解析请求体。
func (s *Server) jsFileOpPrelude(w http.ResponseWriter, r *http.Request) (string, jsFileOpReq, bool) {
	var req jsFileOpReq
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return "", req, false
	}
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "改文件只允许在本机操作（远程可以看，改请在服务器上做）",
		})
		return "", req, false
	}
	root := s.siteRoot(r)
	if root == "" {
		writeJSON(w, http.StatusOK, map[string]string{"error": "这个实例没有数据目录"})
		return "", req, false
	}
	// 请求体很小（两个路径），给个上限防止被灌
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法解析请求体"})
		return "", req, false
	}
	req.Path = strings.TrimSpace(req.Path)
	if req.Path == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 path 参数"})
		return "", req, false
	}
	return root, req, true
}

// relToRoot 算"相对站点根"的路径。
//
// 必须先把两边都变成绝对路径：站点根可能是相对的（`-data godb-data` 就是这种
// 跑法），而 ResolveNewFile 出来的一定是绝对路径 —— 直接 filepath.Rel 会报
// "can't make ... relative to ..."，删除永远失败（这个 bug 踩过一次）。
func relToRoot(root, full string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.Rel(abs, full)
}

func mustAbs(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// jsPathError 把路径错误说成人话。
func jsPathError(err error) string {
	switch err {
	case gojs.ErrForbidden:
		return "路径不合法（不能带 ..、反斜杠，也不能跑出站点目录）"
	case gojs.ErrAbsPath:
		return "路径要相对站点目录，不能是绝对路径（别以 / 或盘符开头）"
	case gojs.ErrNotFound:
		return "路径是空的"
	}
	return err.Error()
}

// newScriptTemplate 是新文件的初始内容。
//
// 不写成空文件：空文件点开是一屏白，人还得想"这里该写什么"。
// 三行注释 + 一句能跑的响应，改起来有落点。
func newScriptTemplate(rel string) string {
	rel = filepath.ToSlash(strings.TrimPrefix(rel, "/"))
	lower := strings.ToLower(rel)

	if lower == "wwwroot/index.html" || lower == "wwwroot/index.htm" {
		// 首页模板单独一份：它会被 / 直接回退到，写清这点省得每次查
		return "<!doctype html>\n" +
			"<html lang=\"zh-CN\">\n" +
			"<head>\n" +
			"<meta charset=\"utf-8\">\n" +
			"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n" +
			"<title>首页</title>\n" +
			"</head>\n" +
			"<body>\n" +
			"<h1>站点已经起来了</h1>\n" +
			"<!-- 这个文件在 wwwroot/ 下：访问 / 或 /wwwroot/index.html 都会看到它 -->\n" +
			"</body>\n" +
			"</html>\n"
	}

	switch {
	case strings.HasSuffix(lower, ".html"), strings.HasSuffix(lower, ".htm"):
		// 静态页：给骨架，不然点开是一屏白，还得自己想 doctype 怎么写
		return "<!doctype html>\n" +
			"<html lang=\"zh-CN\">\n" +
			"<head>\n" +
			"<meta charset=\"utf-8\">\n" +
			"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n" +
			"<title>新页面</title>\n" +
			"</head>\n" +
			"<body>\n" +
			"\n" +
			"</body>\n" +
			"</html>\n"
	case strings.HasSuffix(lower, ".css"):
		return "/* /" + rel + " */\n\n"
	case strings.HasSuffix(lower, ".json"):
		return "{}\n"
	}

	if !strings.HasSuffix(lower, ".js") {
		return ""
	}
	url := "/app/" + strings.TrimSuffix(rel, ".js")
	return "// " + url + "\n" +
		"//\n" +
		"// 保存即生效，不用重启、不用注册。\n" +
		"// Request / Response / db 都是现成的，敲一半就有补全。\n" +
		"\n" +
		"Response.Ok({ ok: true });\n"
}

// 跨盘删除的退路用 sitemigrate.go 里已有的 copyTree（同一套语义，别再写一份）。

// pruneTrash 清掉回收站里过期的目录。
//
// 只删 `<站点>/<时间戳>/` 这一层，认不出时间戳的目录一律不动 ——
// 回收站里删错东西比留着一堆旧文件更糟。
func pruneTrash(root string, keep time.Duration) {
	sites, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-keep)
	for _, site := range sites {
		if !site.IsDir() {
			continue
		}
		siteDir := filepath.Join(root, site.Name())
		dirs, err := os.ReadDir(siteDir)
		if err != nil {
			continue
		}
		names := make([]string, 0, len(dirs))
		for _, d := range dirs {
			if d.IsDir() {
				names = append(names, d.Name())
			}
		}
		sort.Strings(names)
		for _, name := range names {
			t, err := time.ParseInLocation("20060102-150405", name, time.Local)
			if err != nil {
				continue
			}
			if t.Before(cutoff) {
				_ = os.RemoveAll(filepath.Join(siteDir, name))
			}
		}
	}
}

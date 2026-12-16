package web

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"godb/gojs"
)

// 脚本的写入与语法检查。
//
// 两条边界，先写清楚：
//
//  1. **只有本机能写**。改一个脚本等于让服务器执行任意 JS（能读 wwwroot、
//     能查库、能出网），这个权限不能顺着"控制台能连上"就送出去。读是允许的
//     （远程登录后能看到自己写的代码），写不行 —— 和"配置只能本机改"同一个理由。
//
//  2. **写入前先备份一份**。用户手滑清空整个文件、或者写坏了语法，至少还能
//     从备份里捞回来。备份只留一代就够：需要更早的版本该用 git。

// maxCheckBytes 是实时校验能接受的最大脚本。和 maxScriptBytes 一致 ——
// 能存进去的就能检查，检查不了的也存不进去。
func maxCheckBytes() int64 { return maxScriptBytes }

// handleJSAppSave 处理 PUT /api/jsapp/file?path=...
//
// 请求体就是新内容（不做 JSON 包装：脚本本身就是文本，多包一层只是多一次转义）。
// 版本用 If-Match 头传，不匹配就 409 —— 防止"页面上开着一小时前的版本，
// 一保存把别人的改动覆盖掉"。
func (s *Server) handleJSAppSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// 写入是"让服务器执行我的代码"，只对本机开放
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "改脚本只允许在本机操作（远程可以查看，改请在服务器上用编辑器）",
		})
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

	// 冲突检测：页面上的版本和磁盘上的对不上，就别覆盖
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))
	if ifMatch != "" && ifMatch != "*" && ifMatch != etagOf(st) {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "文件在磁盘上被改过了（可能是你的编辑器、也可能是别的窗口）。请重新打开再改，免得覆盖掉别人的改动",
			"etag":  etagOf(st),
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxCheckBytes()+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "读取请求体失败"})
		return
	}
	if int64(len(body)) > maxCheckBytes() {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
			"error": "脚本超过 " + strconv.FormatInt(maxScriptBytes, 10) + " 字节，控制台里改不了（用外部编辑器）",
		})
		return
	}

	// 写前备份。放在 <data>/.jsapp-backup/，不在 web/ 里面 ——
	// 放进 web/ 的话它就会出现在脚本列表里、还能被 /app/xxx 当接口访问，
	// 一个"备份"不该有 URL。
	if err := backupScript(s.dataRoot(), s.currentSite(r), rel, full); err != nil {
		// 备份失败就不写：宁可这次改不成，也不能在没有退路的情况下覆盖
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": "备份当前版本失败，为安全起见没有保存：" + err.Error(),
		})
		return
	}

	if err := os.WriteFile(full, body, st.Mode().Perm()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "写入失败：" + err.Error()})
		return
	}

	// 写完再把新状态回给前端（etag 要更新，否则下一次保存会被自己判成冲突）
	st2, err := os.Stat(full)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "写完读不到文件"})
		return
	}
	view := jsappFileView{
		Path:    filepath.ToSlash(rel),
		Content: string(body),
		Size:    st2.Size(),
		ETag:    etagOf(st2),
		MTime:   st2.ModTime().Format(time.RFC3339),
		Modules: []jsappModule{},
		// 走到这里说明这次请求是本机的（上面已判过），所以前端保存完
		// 仍然是可编辑状态。不回这一位的话，前端下一次保存会以为变只读了。
		CanEdit: true,
		Hint:    &jsHintView{Globals: jsHintGlobals, Keywords: jsHintKeywords, QueryMembers: jsHintQueryMembers, Links: s.siteDBLinks(r), DBs: s.siteDBChoices(r)},
	}
	view.Vars, view.Tables, view.Schemas = s.buildVars(r, view.Path, view.Content)
	view.Links, view.LinkTables, view.LinkSchemas = s.buildLinkHints(r, view.Content)
	view.Chains = chainTables(view.Content)
	if syms, perr := gojs.ExtractSymbols(view.Path, view.Content); perr == nil {
		view.Symbols = syms
		view.Modules = resolveRequires(root, view.Path, syms.Requires)
	}
	writeJSON(w, http.StatusOK, view)
}

// handleJSAppCheck 处理 POST /api/jsapp/check：只解析，不执行、不落盘。
//
// 请求体是 JSON：{"path": "api/x.js", "content": "..."}。带上 path 是为了
// 报错里能写出文件名 —— 编辑器显示的行列位置和文件名要能对上。
func (s *Server) handleJSAppCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// 正文是 JSON 里的一段字符串，转义后可能比源码长几倍 —— 上限留 4 倍余量
	r.Body = http.MaxBytesReader(w, r.Body, maxCheckBytes()*4)
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法解析请求体"})
		return
	}
	file := req.Path
	if file == "" {
		file = "script.js"
	}
	// 只校验脚本：html/css/静态资源不是 JS，拿去走 gojs 解析只会报一堆假错误。
	if !strings.HasSuffix(strings.ToLower(file), ".js") {
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "skipped": true})
		return
	}

	if err := gojs.Check(file, req.Content); err != nil {
		if e, ok := err.(*gojs.SyntaxError); ok {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"ok":    false,
				"error": jsappSyntaxError{Line: e.Pos.Line, Col: e.Pos.Col, Message: e.Msg},
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok":    false,
			"error": jsappSyntaxError{Line: 1, Col: 1, Message: err.Error()},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

// backupScript 把当前内容复制到 <data>/.jsapp-backup/。
//
// 文件名把路径拍平（`api/users/[id].js` → `api__users__[id].js`）：备份目录
// 是给人翻的，不该还需要照着目录结构找。每个脚本只留一代 —— 想要历史请用 git。
func backupScript(dataDir, site, rel, full string) error {
	src, err := os.ReadFile(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // 新文件，没有"上一版"可备份
		}
		return err
	}
	// 备份按站点分目录：两个站点可能各有一个 api/users.js，混在一层会互相覆盖。
	dir := filepath.Join(dataDir, ".jsapp-backup", site)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, backupName(rel)), src, 0o644)
}

// backupName 把脚本相对路径拍平成备份文件名，供写入备份和恢复共用。
// 拍平是不可逆的（api__users.js 可能是 api/users.js 也可能是 api__users.js），
// 所以恢复时由调用方给出原始 rel，用这个函数算出备份文件路径。
func backupName(rel string) string {
	return strings.NewReplacer("/", "__", "\\", "__").Replace(filepath.ToSlash(rel))
}

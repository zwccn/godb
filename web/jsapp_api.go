package web

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"godb/gojs"
)

// 「JS 应用」页的后端：脚本清单 + 运行统计。
//
// 做这个页面的理由很实际：脚本是"放个文件就生效"，所以没人知道一共有多少个接口、
// 哪些在报错、哪个慢。接口返回的这些东西正好是"抬头看一眼"的量。

// jsappScript 是清单里的一行。
type jsappScript struct {
	Path  string `json:"path"`  // 相对 web/：api/partner.js
	URL   string `json:"url"`   // 访问路径：/app/api/partner（参数段写成 :id）
	Size  int64  `json:"size"`  // 字节
	MTime string `json:"mtime"` // 便于看出"哪个是刚改的"
}

// jsappOverview 是顶部那排数字。
type jsappOverview struct {
	Calls      int64 `json:"calls"`
	Errors     int64 `json:"errors"`
	Timeouts   int64 `json:"timeouts"`
	AvgMs      int64 `json:"avgMs"`
	MaxMs      int64 `json:"maxMs"`
	Scripts    int   `json:"scripts"`
	TimeoutSec int   `json:"timeoutSec"`
}

type jsappView struct {
	Enabled  bool           `json:"enabled"`
	WebRoot  string         `json:"webRoot"`
	Scripts  []jsappScript  `json:"scripts"`
	Overview jsappOverview  `json:"overview"`
	Recent   []jsRecord     `json:"recent"`
	ByScript []jsScriptStat `json:"byScript"`
	CanOpen  bool           `json:"canOpen"` // 目录能不能列（不能时前端提示"目录不存在"）
}

// handleJSAppStats 提供 /api/jsapp。
func (s *Server) handleJSAppStats(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		// 只有一个动作：清空统计
		jsStat.reset()
		writeJSON(w, http.StatusOK, map[string]string{"ok": "1"})
		return
	}

	root := ""
	if dr := s.dataRoot(); dr != "" {
		root = gojs.WebRoot(dr)
	}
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
		v.Scripts = listScripts(v.WebRoot)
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
	return v
}

// listScripts 列出 web/ 下所有 .js。
//
// 跳过 gojs.d.ts 之外的非 .js 文件；不递归进隐藏目录（.git 之类）。
// 按路径排序，保证刷新两次看到的顺序一致。
func listScripts(root string) []jsappScript {
	var out []jsappScript
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil // 读不动的跳过，不影响整体清单
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") && path != root {
				return filepath.SkipDir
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
			Path:  rel,
			URL:   scriptURL(rel),
			Size:  st.Size(),
			MTime: st.ModTime().Format(time.RFC3339),
		})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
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

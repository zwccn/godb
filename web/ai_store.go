package web

// AI 对话历史与任务档案的后端持久化。
//
// 为什么要有：之前这两份数据只存浏览器 localStorage —— 清缓存/换浏览器就没了，
// 备份也带不走。这里按站点写进 <data>/ai/<站点>.json，跟着数据目录一起备份。
//
// 浏览器侧仍保留 localStorage 作为首屏快取与离线兜底：启动时先渲染本地缓存，
// 再异步拉后端覆盖；每次保存双写（本地即时 + 后端异步）。后端不可用时前端照常工作。
//
// 只允许本机读写 —— 和 AI 面板其它接口同一边界。

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type aiStoreData struct {
	History   []json.RawMessage `json:"history,omitempty"`
	Tasks     []json.RawMessage `json:"tasks,omitempty"`
	UpdatedAt int64             `json:"updatedAt,omitempty"`
}

// aiStoreMu 串行化写请求，避免两个 tag 页同时写同一份文件时互相截断。
var aiStoreMu sync.Mutex

func (s *Server) handleAIStore(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "AI 数据存储只允许本机"})
		return
	}
	dr := s.dataRoot()
	if dr == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "这个实例没有数据目录"})
		return
	}
	// 站点名走白名单：只认配置里已有的站点名（或 default），挡住 ../ 之类穿越。
	site := strings.TrimSpace(r.URL.Query().Get("site"))
	if site == "" {
		site = s.currentSite(r)
	}
	if site != "default" && !s.knownSite(site) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未知站点：" + site})
		return
	}
	dir := filepath.Join(dr, "ai")
	p := filepath.Join(dir, site+".json")

	switch r.Method {
	case http.MethodGet:
		aiStoreMu.Lock()
		b, err := os.ReadFile(p)
		aiStoreMu.Unlock()
		if err != nil {
			if os.IsNotExist(err) {
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "empty": true})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读取失败：" + err.Error()})
			return
		}
		var d aiStoreData
		if err := json.Unmarshal(b, &d); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "数据文件损坏，忽略"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "history": d.History, "tasks": d.Tasks, "updatedAt": d.UpdatedAt,
		})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20) // 2MB：历史+档案不该这么大，超了就是异常
		var req struct {
			History []json.RawMessage `json:"history"`
			Tasks   []json.RawMessage `json:"tasks"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体不是合法 JSON"})
			return
		}
		d := aiStoreData{History: req.History, Tasks: req.Tasks, UpdatedAt: time.Now().UnixMilli()}
		b, err := json.Marshal(d)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "编码失败"})
			return
		}
		aiStoreMu.Lock()
		err = os.MkdirAll(dir, 0o755)
		if err == nil {
			// 先写临时文件再改名：中途崩溃不会留下半截 JSON。
			tmp := p + ".tmp"
			if werr := os.WriteFile(tmp, b, 0o600); werr == nil {
				err = os.Rename(tmp, p)
			} else {
				err = werr
			}
		}
		aiStoreMu.Unlock()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "写入失败：" + err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updatedAt": d.UpdatedAt})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

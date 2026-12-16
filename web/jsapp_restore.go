package web

// 任务撤销的「恢复旧版」：把 PUT 前自动留的那份备份写回原路径。
//
// 和回收站的区别：回收站 restore 是「删掉的文件放回去」（os.Rename，原位置必须空）；
// 这里 restore 是「被覆盖的文件退回覆盖前内容」（原位置有文件，直接覆盖写回）。
// 两个场景不同，所以单开一个接口，别硬塞进 /api/jsapp/trash。
//
// 备份只有一代（见 backupScript）：一次任务若把同一文件改了多次，备份里是
// 最后一次覆盖前的版本，不是任务开始前的原始版。这是备份机制的固有限制，
// 前端在确认框里如实说明，别让用户以为是完整的历史版本回退。

import (
	"encoding/json"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type jsRestoreReq struct {
	Path string `json:"path"` // 相对站点根的脚本/静态文件路径
}

func (s *Server) handleJSAppRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "版本恢复只允许在本机操作"})
		return
	}
	var req jsRestoreReq
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体不是合法 JSON"})
		return
	}
	rel := strings.TrimSpace(req.Path)
	if rel == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少 path"})
		return
	}
	if strings.EqualFold(rel, "db.js") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "db.js 是配置，禁止覆盖"})
		return
	}
	root := s.siteRoot(r)
	if root == "" {
		writeJSON(w, http.StatusOK, map[string]string{"error": "这个实例没有数据目录"})
		return
	}
	// 路径校验只用「归一化 + within」，不要求目标当前存在 —— 新建文件被删后
	// 也要能走到 no-backup 分支让前端兜底。挡住 .. 越界、NUL、绝对路径。
	if strings.ContainsRune(rel, 0) || strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "路径不合法"})
		return
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "站点目录不合法"})
		return
	}
	full := filepath.Join(absRoot, filepath.FromSlash(strings.TrimPrefix(path.Clean("/"+rel), "/")))
	if !within(absRoot, full) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "路径超出了站点目录"})
		return
	}
	// 备份按 currentSite 分目录，与 backupScript 写入时同一口径（见 site.go）。
	site := s.currentSite(r)
	backupPath := filepath.Join(s.dataRoot(), ".jsapp-backup", site, backupName(rel))
	old, err := os.ReadFile(backupPath)
	if err != nil {
		if os.IsNotExist(err) {
			// 新建的文件没有"覆盖前版本"可退 —— 交给前端改走回收站删除。
			writeJSON(w, http.StatusOK, map[string]any{
				"ok": false, "reason": "no-backup", "error": "没有覆盖前的版本（这个文件是新建的）",
			})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读备份失败：" + err.Error()})
		return
	}
	st, statErr := os.Stat(full)
	mode := os.FileMode(0o644)
	if statErr == nil {
		mode = st.Mode().Perm()
	} else if !os.IsNotExist(statErr) {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "读目标文件失败：" + statErr.Error()})
		return
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "准备目录失败：" + err.Error()})
		return
	}
	if err := os.WriteFile(full, old, mode); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "写回旧版失败：" + err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "restored": rel, "bytes": len(old),
	})
}

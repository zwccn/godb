// 回收站：删除的文件去哪了、怎么捞回来。
//
// 删除一律挪进 <数据目录>/.jsapp-trash/<站点>/<时间戳>/<原相对路径>，
// 不在站点目录里 —— 所以它不会变成接口，也不会被静态服务发出去。
// 这里给它一个界面：列出来、放回去、彻底清掉。
//
// 三个动作共用 /api/jsapp/trash：
//
//	GET                       列表
//	POST {"action":"restore"} 放回原处
//	POST {"action":"purge"}   彻底删除（单条或整个时间戳目录）
package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// jsTrashItem 是回收站里的一条记录。
// Id = <站点>/<时间戳>/<相对路径>，恢复和清除都靠它定位，前端不用自己拼。
type jsTrashItem struct {
	Id   string `json:"id"`
	Site string `json:"site"`
	At   string `json:"at"`   // 20261203-213151
	Path string `json:"path"` // wwwroot/index.html
	Size int64  `json:"size"`
	// Dir 表示这条本身是个目录（删除目录时整棵都在这一个时间戳下）
	Dir bool `json:"dir"`
}

// jsTrashReq 是 POST 的请求体。
type jsTrashReq struct {
	Action string `json:"action"` // restore / purge
	Id     string `json:"id"`
}

func (s *Server) handleJSAppTrash(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "回收站只允许在本机操作",
		})
		return
	}
	if s.dataRoot() == "" {
		writeJSON(w, http.StatusOK, map[string]string{"error": "这个实例没有数据目录"})
		return
	}

	if r.Method == http.MethodGet {
		site := strings.TrimSpace(r.URL.Query().Get("site"))
		items, err := listTrash(s.dataRoot(), site)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req jsTrashReq
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体不是合法 JSON"})
		return
	}
	full, site, rel, err := trashPath(s.dataRoot(), req.Id)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if _, err := os.Stat(full); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "这条记录不在了（可能已经恢复或清掉了）"})
		return
	}

	switch req.Action {
	case "restore":
		root := s.siteRootOf(site)
		if root == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "站点 " + site + " 不在配置里了，先建回站点再恢复"})
			return
		}
		dst := filepath.Join(root, filepath.FromSlash(rel))
		if _, err := os.Stat(dst); err == nil {
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": "原位置已经有同名文件了（" + rel + "），先改名或删掉它再恢复",
			})
			return
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "准备目录失败：" + err.Error()})
			return
		}
		if err := os.Rename(full, dst); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "恢复失败：" + err.Error()})
			return
		}
		pruneEmptyTrashDirs(filepath.Join(s.dataRoot(), ".jsapp-trash", site))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": rel})
	case "purge":
		if err := os.RemoveAll(full); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "彻底删除失败：" + err.Error()})
			return
		}
		pruneEmptyTrashDirs(filepath.Join(s.dataRoot(), ".jsapp-trash", site))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "action 只能是 restore 或 purge"})
	}
}

// listTrash 扫 <data>/.jsapp-trash/<站点>/<时间戳>/ 下的文件，新的在前。
// site 为空表示全部站点（概览用）。
func listTrash(dataRoot, only string) ([]jsTrashItem, error) {
	base := filepath.Join(dataRoot, ".jsapp-trash")
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []jsTrashItem
	for _, se := range entries {
		if !se.IsDir() || strings.HasPrefix(se.Name(), ".") {
			continue
		}
		site := se.Name()
		if only != "" && site != only {
			continue
		}
		batches, err := os.ReadDir(filepath.Join(base, site))
		if err != nil {
			continue
		}
		for _, be := range batches {
			if !be.IsDir() {
				continue
			}
			at := be.Name()
			root := filepath.Join(base, site, at)
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				rel, rerr := filepath.Rel(root, p)
				if rerr != nil {
					return nil
				}
				rel = filepath.ToSlash(rel)
				if rel == "." {
					return nil
				}
				// 只列文件。目录在回收站里是"原路径的父目录"（删 api/x.js 会留下
				// api/ 这个空壳），不是"被删的目录"—— 把它当一条记录列出来，
				// 里面的文件反而被 SkipDir 挡掉了，看着像丢了。
				if d.IsDir() {
					return nil
				}
				st, ierr := d.Info()
				var size int64
				if ierr == nil {
					size = st.Size()
				}
				out = append(out, jsTrashItem{
					Id: site + "/" + at + "/" + rel, Site: site, At: at, Path: rel, Size: size,
				})
				return nil
			})
		}
	}
	// 新的在前：时间戳字段本身可排序（20261203-213151）
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].At == out[j].At {
			return out[i].Path < out[j].Path
		}
		return out[i].At > out[j].At
	})
	return out, nil
}

// trashPath 把 Id 翻成磁盘路径，同时挡掉路径穿越。
func trashPath(dataRoot, id string) (full, site, rel string, err error) {
	base := filepath.Join(dataRoot, ".jsapp-trash")
	clean := strings.TrimPrefix(filepath.ToSlash(id), "/")
	if clean == "" || strings.Contains(clean, "..") {
		return "", "", "", errBadTrashId
	}
	parts := strings.SplitN(clean, "/", 3)
	if len(parts) < 3 {
		return "", "", "", errBadTrashId
	}
	site, at, rel := parts[0], parts[1], parts[2]
	if strings.HasPrefix(site, ".") || strings.HasPrefix(at, ".") {
		return "", "", "", errBadTrashId
	}
	full = filepath.Join(base, site, at, filepath.FromSlash(rel))
	absBase, _ := filepath.Abs(base)
	absFull, _ := filepath.Abs(full)
	if !strings.HasPrefix(absFull, absBase+string(os.PathSeparator)) {
		return "", "", "", errBadTrashId
	}
	return full, site, rel, nil
}

type trashError string

func (e trashError) Error() string { return string(e) }

const errBadTrashId = trashError("回收站记录标识不对")

// pruneEmptyTrashDirs 清掉空的时间戳目录 / 空站点目录：捞完东西别留一堆空壳。
func pruneEmptyTrashDirs(siteDir string) {
	batches, err := os.ReadDir(siteDir)
	if err != nil {
		return
	}
	for _, b := range batches {
		if b.IsDir() {
			p := filepath.Join(siteDir, b.Name())
			if ents, e := os.ReadDir(p); e == nil && len(ents) == 0 {
				_ = os.Remove(p)
			}
		}
	}
	if ents, e := os.ReadDir(siteDir); e == nil && len(ents) == 0 {
		_ = os.Remove(siteDir)
	}
}

// 时间戳目录名 -> 可读时间，前端自己格式化，这里只保证格式统一。
var _ = time.RFC3339

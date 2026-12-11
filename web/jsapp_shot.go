package web

// 静态页面截图：给 AI 任务模式做"视觉验收"用。
//
// 为什么必须在服务端截：控制台里的预览是 iframe 指向站点真实地址，
// 跨源读不到内容（同源策略），前端 canvas 截不出来。所以只能后端起一个
// headless 浏览器，按真实地址渲染后抓图。
//
// 实现上不引第三方：直接 exec 本机 Chrome / Edge（Chromium 内核）的
// --headless=new --screenshot。找不到浏览器时明确返回原因，让上层降级，
// 不静默失败。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type jsappShotReq struct {
	Path string `json:"path"` // 相对站点根：wwwroot/x.html
	W    int    `json:"w"`
	H    int    `json:"h"`
}

type jsappShotResp struct {
	OK      bool   `json:"ok"`
	DataURL string `json:"dataUrl,omitempty"` // data:image/png;base64,...
	W       int    `json:"w,omitempty"`
	H       int    `json:"h,omitempty"`
	Ms      int64  `json:"ms,omitempty"`
	Reason  string `json:"reason,omitempty"` // no-chrome / bad-path / render-failed
	Hint    string `json:"hint,omitempty"`   // 给人看的下一步建议
	Error   string `json:"error,omitempty"`
}

// maxShotBytes 限制返回图片大小，避免把超大截图塞进模型请求。
const maxShotBytes = 3 << 20

func (s *Server) handleJSAppShot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// 截图会拉起本机浏览器进程，只允许本机触发。
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, jsappShotResp{Reason: "local-only", Error: "截图只允许本机操作"})
		return
	}
	var req jsappShotReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, jsappShotResp{Error: "请求体无法解析"})
		return
	}
	rel := strings.TrimSpace(req.Path)
	if rel == "" {
		writeJSON(w, http.StatusBadRequest, jsappShotResp{Error: "缺少 path"})
		return
	}
	// 只允许截图 wwwroot 下的 html：脚本不是给人看的页面，也没意义。
	slash := strings.TrimPrefix(filepath.ToSlash(rel), "/")
	if !strings.HasPrefix(strings.ToLower(slash), "wwwroot/") || !strings.HasSuffix(strings.ToLower(slash), ".html") && !strings.HasSuffix(strings.ToLower(slash), ".htm") {
		writeJSON(w, http.StatusBadRequest, jsappShotResp{
			Reason: "bad-path", Error: "只能截图 wwwroot 下的 .html 文件",
		})
		return
	}
	site := s.siteNameFor(r)
	root := s.siteRootOf(site)
	if root == "" {
		writeJSON(w, http.StatusOK, jsappShotResp{Reason: "no-data-dir", Error: "这个实例没有数据目录"})
		return
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(slash))); err != nil {
		writeJSON(w, http.StatusNotFound, jsappShotResp{Reason: "not-found", Error: "页面文件不存在"})
		return
	}

	chrome := findChromium()
	if chrome == "" {
		writeJSON(w, http.StatusOK, jsappShotResp{
			Reason: "no-chrome",
			Hint:   "本机没有找到 Chrome/Edge。装一个 Chrome 后即可用视觉验收；暂时会降级为 HTML 关键字检查。",
		})
		return
	}

	port := s.sitePort(site)
	if port <= 0 {
		writeJSON(w, http.StatusOK, jsappShotResp{Reason: "no-port", Hint: "这个站点没有 HTTP 端口，无法渲染"})
		return
	}
	// 用 127.0.0.1 而不是站点对外地址：截图只在本机做，走回环最稳。
	url := fmt.Sprintf("http://127.0.0.1:%d/%s", port, slash)

	wd, wh := req.W, req.H
	if wd <= 0 || wd > 3000 {
		wd = 1280
	}
	if wh <= 0 || wh > 2400 {
		wh = 900
	}

	tmpDir, err := os.MkdirTemp("", "godb-shot-")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, jsappShotResp{Error: "建临时目录失败"})
		return
	}
	defer os.RemoveAll(tmpDir)
	out := filepath.Join(tmpDir, "shot.png")
	prof := filepath.Join(tmpDir, "profile")

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(ctx, chrome,
		"--headless=new",
		"--disable-gpu",
		"--hide-scrollbars",
		"--no-first-run",
		"--no-default-browser-check",
		"--user-data-dir="+prof,
		fmt.Sprintf("--window-size=%d,%d", wd, wh),
		"--virtual-time-budget=3500", // 等一会儿让 CSS/JS 渲染完再抓
		"--screenshot="+out,
		url,
	)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	data, readErr := os.ReadFile(out)
	if readErr != nil || len(data) == 0 {
		msg := "渲染失败"
		if runErr != nil {
			msg = "渲染失败：" + trimForClient(runErr.Error(), 200)
		}
		writeJSON(w, http.StatusOK, jsappShotResp{
			Reason: "render-failed",
			Error:  msg,
			Hint:   "页面可能加载超时；也可能是浏览器启动参数不兼容。详情：" + trimForClient(stderr.String(), 300),
		})
		return
	}
	if len(data) > maxShotBytes {
		writeJSON(w, http.StatusOK, jsappShotResp{
			Reason: "too-large", Error: "截图太大（超过 3MB），请缩小窗口尺寸或简化页面",
		})
		return
	}
	writeJSON(w, http.StatusOK, jsappShotResp{
		OK:      true,
		DataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(data),
		W:       wd, H: wh,
		Ms: time.Since(start).Milliseconds(),
	})
}

// sitePort 找站点对外 HTTP 端口：副站点用自己的 Port，主站点用全局 HTTPPort。
func (s *Server) sitePort(site string) int {
	if s.Config != nil {
		cfg := s.Config.Get()
		if strings.EqualFold(site, s.mainSiteName()) || site == "" {
			return cfg.Network.HTTPPort
		}
		if st, ok := cfg.SiteByName(site); ok {
			return st.Port
		}
	}
	return 0
}

// findChromium 依次找 Chrome、Edge，返回可执行文件路径；都没有返回空串。
//
// 顺序：PATH 上的 chrome / msedge → Windows 常见安装路径。
// 不读环境变量做配置（用户偏好单一来源），要换浏览器就改这里或后续加 config 项。
func findChromium() string {
	if p, err := exec.LookPath("chrome"); err == nil {
		return p
	}
	if p, err := exec.LookPath("msedge"); err == nil {
		return p
	}
	candidates := []string{}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		candidates = append(candidates,
			filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
		)
	}
	if pf := os.Getenv("ProgramFiles(x86)"); pf != "" {
		candidates = append(candidates,
			filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
		)
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		candidates = append(candidates,
			filepath.Join(la, "Google", "Chrome", "Application", "chrome.exe"),
		)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

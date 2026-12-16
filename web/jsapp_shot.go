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
	Path    string `json:"path"`   // 相对站点根：wwwroot/x.html
	W       int    `json:"w"`
	H       int    `json:"h"`
	Delay   int    `json:"delay"`  // 渲染等待毫秒数（映射到 virtual-time-budget），0=默认
	WaitFor string `json:"waitFor"` // 选择器提示：CLI 截图无法真正等选择器，转成延时 + 说明
}

type jsappShotResp struct {
	OK       bool   `json:"ok"`
	DataURL  string `json:"dataUrl,omitempty"` // data:image/png;base64,...
	W        int    `json:"w,omitempty"`
	H        int    `json:"h,omitempty"`
	Ms       int64  `json:"ms,omitempty"`
	BudgetMs int    `json:"budgetMs,omitempty"` // 实际用的渲染预算，便于 AI 判断图是否够稳
	WaitNote string `json:"waitNote,omitempty"` // 等待降级说明（waitFor 给了时）
	Reason   string `json:"reason,omitempty"`   // no-chrome / bad-path / render-failed
	Hint     string `json:"hint,omitempty"`     // 给人看的下一步建议
	Error    string `json:"error,omitempty"`
}

// shotBudget 把 AI 给的等待毫秒数钳到合理区间。
// headless --screenshot 没有"等某个选择器出现"的能力（那是 CDP 才有的），
// 只能用 virtual-time-budget 让页面多跑一会儿。上限防止 AI 传个 600000 把进程拖死。
func shotBudget(delay int) int {
	if delay <= 0 {
		return 3500 // 和原默认值一致，够 CSS/简单 JS 渲染
	}
	if delay < 500 {
		return 500
	}
	if delay > 20000 {
		return 20000
	}
	return delay
}

// maxShotBytes 限制返回图片大小，避免把超大截图塞进模型请求。
const maxShotBytes = 3 << 20

// shotSem 限制同时进行的截图数：每次截图要起一个 Chrome 进程、吃几百 MB 内存，
// 工具循环里可能连着调，不设闸会把机器拖垮。满了就回 busy 让上层降级，不排队。
var shotSem = make(chan struct{}, 2)

// tryAcquireShot 非阻塞拿一个截图名额，拿到返回 true，调用方负责 defer release。
func tryAcquireShot() bool {
	select {
	case shotSem <- struct{}{}:
		return true
	default:
		return false
	}
}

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
	if !validShotPath(slash) {
		writeJSON(w, http.StatusBadRequest, jsappShotResp{
			Reason: "bad-path", Error: "只能截图 wwwroot 下的 .html 文件（不能带 .. 跳出站点目录）",
		})
		return
	}
	site := s.siteNameFor(r)
	root := s.siteRootOf(site)
	if root == "" {
		writeJSON(w, http.StatusOK, jsappShotResp{Reason: "no-data-dir", Error: "这个实例没有数据目录"})
		return
	}
	// 二次防线：即使 validShotPath 漏了某种编码，也要确认目标路径仍在站点根下。
	target, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(slash)))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, jsappShotResp{Reason: "bad-path", Error: "路径不合法"})
		return
	}
	base, err := filepath.Abs(root)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, jsappShotResp{Reason: "bad-path", Error: "站点目录不合法"})
		return
	}
	if !within(base, target) {
		writeJSON(w, http.StatusBadRequest, jsappShotResp{Reason: "bad-path", Error: "路径超出了站点目录"})
		return
	}
	if _, err := os.Stat(target); err != nil {
		writeJSON(w, http.StatusNotFound, jsappShotResp{Reason: "not-found", Error: "页面文件不存在"})
		return
	}

	// 并发闸：满了直接回 busy，让 AI 换成源码检查降级，别无限排队。
	if !tryAcquireShot() {
		writeJSON(w, http.StatusOK, jsappShotResp{
			Reason: "busy",
			Hint:   "同时截图任务已满（最多 2 个）。请稍后重试，或改用读 HTML 源码检查关键元素来验收。",
		})
		return
	}
	defer func() { <-shotSem }()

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
	budget := shotBudget(req.Delay)
	waitNote := ""
	if strings.TrimSpace(req.WaitFor) != "" {
		waitNote = "已按 " + fmt.Sprintf("%d", budget) + "ms 固定延时渲染（CLI 截图无法真正等到选择器 " +
			trimForClient(req.WaitFor, 80) + " 出现）；若图里元素还没出来，请用 delay 加大等待再截。"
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
		fmt.Sprintf("--virtual-time-budget=%d", budget), // 等一会儿让 CSS/JS 渲染完再抓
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
		OK:       true,
		DataURL:  "data:image/png;base64," + base64.StdEncoding.EncodeToString(data),
		W:        wd, H: wh,
		Ms:       time.Since(start).Milliseconds(),
		BudgetMs: budget,
		WaitNote: waitNote,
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

// validShotPath 校验截图相对路径：必须是 wwwroot/ 下的 .html/.htm，
// 且每一段都不能是 ".."（否则 filepath.Join 会跟着 .. 跳出站点目录）。
// 分隔符统一按 ToSlash 后的 "/" 处理，反斜杠已被 ToSlash 归一化，这里挡不住
// 的就交给调用方的 within() 二次防线。
func validShotPath(slash string) bool {
	lower := strings.ToLower(slash)
	if !strings.HasPrefix(lower, "wwwroot/") {
		return false
	}
	if !strings.HasSuffix(lower, ".html") && !strings.HasSuffix(lower, ".htm") {
		return false
	}
	for _, seg := range strings.Split(slash, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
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

package web

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// HTTP 站点压测：并发打一个站点的某个路径，给出 QPS / 延迟分位 / 状态码分布。
//
// 和 bench.go 的区别：bench 测的是数据库引擎（灌表、CRUD、向量），这里测的是
// "一个站点能扛多少 HTTP 请求"——接口（/app/*）和静态文件（/wwwroot/*）都能压。
// 两者共用 start/status/cancel 这套异步框架，但不共用数据与运行器。
//
// 安全约定（决定了这条接口不能被当成 SSRF 跳板）：
//  1. 只允许本机调用（isLocalRequest）。
//  2. 目标主机由**服务端**按站点名查配置拼出来，客户端只给一个相对路径；
//     绝不接收 host / 完整 URL，否则这台机器就能被用来打内网任意地址。
//  3. 只发 GET，不构造任何请求体——压测不该触发写库脚本。
//  4. 路径必须落在 /app/ 或 /wwwroot/（或站点根 "/"），且不含 ".."。
//  5. HTTPS 用 InsecureSkipVerify：压的是本机自签证书，跳过校验是**预期行为**，
//     这里没有任何需要保密的通道，跳过只是为了让自签站点也能压。

const (
	siteBenchMaxConcurrency = 200
	siteBenchMaxDuration    = 120 // 秒
	siteBenchDefaultConc    = 10
	siteBenchDefaultSecs    = 10
)

// siteBenchCfg 是 /start 的入参。
type siteBenchCfg struct {
	Site        string `json:"site"`
	Scheme      string `json:"scheme"` // http | https
	Path        string `json:"path"`   // /app/api/crud、/wwwroot/index.html、/
	Concurrency int    `json:"concurrency"`
	DurationSec int    `json:"durationSec"`
}

// siteBenchSample 是单次请求的结果。
type siteBenchSample struct {
	code  int
	bytes int64
	ms    float64
	err   bool
}

// siteBenchResult 是给前端的结果（JSON 字段名固定，前端按它画表）。
type siteBenchResult struct {
	StartedAt    string         `json:"startedAt"`
	Finished     bool           `json:"finished"`
	Site         string         `json:"site"`
	Scheme       string         `json:"scheme"`
	Path         string         `json:"path"`
	URL          string         `json:"url"`
	Concurrency  int            `json:"concurrency"`
	DurationSec  int            `json:"durationSec"`
	Total        int            `json:"total"`
	Errors       int            `json:"errors"`
	StatusCodes  map[string]int `json:"statusCodes"`
	QPS          float64        `json:"qps"`
	AvgMs        float64        `json:"avgMs"`
	P50Ms        float64        `json:"p50Ms"`
	P95Ms        float64        `json:"p95Ms"`
	P99Ms        float64        `json:"p99Ms"`
	MaxMs        float64        `json:"maxMs"`
	BytesTotal   int64          `json:"bytesTotal"`
	MBps         float64        `json:"mbps"`
	ElapsedMs    int64          `json:"elapsedMs"`
	Canceled     bool           `json:"canceled,omitempty"`
	Error        string         `json:"error,omitempty"`
}

// siteBenchState 是一次压测的运行时状态。
type siteBenchState struct {
	mu        sync.Mutex
	running   bool
	cancelReq bool // 用户点了取消（和"到时间自然结束"区分开）
	cfg       siteBenchCfg
	baseURL   string
	startedAt time.Time
	done      int64 // 已完成请求数（原子读写，status 不必等锁）
	cancelFn  context.CancelFunc // run 起来后挂上，cancel handler 调它真正停下 worker
	result    *siteBenchResult
	err       string
}

// siteBenchRunner 由 Server 持有：同一时刻只跑一个压测。
type siteBenchRunner struct {
	mu  sync.Mutex
	cur *siteBenchState
}

func (r *siteBenchRunner) start(cfg siteBenchCfg, baseURL string) (*siteBenchState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil && r.cur.running {
		return r.cur, false
	}
	st := &siteBenchState{
		running:   true,
		cfg:       cfg,
		baseURL:   baseURL,
		startedAt: time.Now(),
		result:    &siteBenchResult{StartedAt: time.Now().Format("2006-01-02 15:04:05")},
	}
	r.cur = st
	return st, true
}

func (r *siteBenchRunner) status() *siteBenchState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur
}

// siteBenchPathOK 判断路径是否是允许压测的本站相对路径。
//
// 放行：/app/*（脚本）、/wwwroot/*（老静态地址）、站点根 "/"，以及副站点的
// 根静态路径（如 /recursive.html → wwwroot/recursive.html，见 handleSiteRoot）。
// 拦住：控制台/登录接口（/api、/login、/logout）—— 这些压了也没意义，而且
// 副站点对它们是 404，只会污染统计。
func siteBenchPathOK(p string) bool {
	if p == "" || !strings.HasPrefix(p, "/") {
		return false
	}
	if strings.HasPrefix(p, "//") || strings.Contains(p, "://") ||
		strings.ContainsAny(p, "\\\x00\r\n\t ") || strings.Contains(p, "..") {
		return false
	}
	for _, reserved := range []string{"/api", "/login", "/logout"} {
		if p == reserved || strings.HasPrefix(p, reserved+"/") {
			return false
		}
	}
	return true
}

// validateSiteBench 校验入参，返回拼好的 baseURL（不带路径）。
// 所有"这个目标能不能打"的判断都在这里，runSiteBench 只管照着打。
func (s *Server) validateSiteBench(cfg *siteBenchCfg) (string, error) {
	if s.Config == nil || s.Net == nil {
		return "", fmt.Errorf("压测只在带配置文件启动的服务里可用")
	}
	name := strings.ToLower(strings.TrimSpace(cfg.Site))
	if name == "" {
		return "", fmt.Errorf("请指定站点")
	}
	conf := s.Config.Get()
	st, ok := conf.SiteByName(name)
	if !ok {
		return "", fmt.Errorf("没有这个站点：%s", name)
	}
	cfg.Site = name

	// 只压本机：host 固定回环，端口来自配置，客户端碰不到。
	var port int
	var scheme string
	switch strings.ToLower(strings.TrimSpace(cfg.Scheme)) {
	case "", "http":
		scheme, port = "http", st.Port
	case "https":
		if !st.OnHTTPS() {
			return "", fmt.Errorf("站点 %s 没有启用 HTTPS（httpsPort=0）", name)
		}
		scheme, port = "https", st.HTTPSPort
	default:
		return "", fmt.Errorf("scheme 只能是 http 或 https")
	}
	cfg.Scheme = scheme

	// 必须真的在监听：端口没起来时压测只会得到一堆连接拒绝，没有意义。
	var listening bool
	for _, one := range s.Net.Sites() {
		if !strings.EqualFold(one.Name, name) {
			continue
		}
		if scheme == "https" {
			listening = one.HTTPSRunning
		} else {
			listening = one.Running
		}
		break
	}
	if !listening {
		return "", fmt.Errorf("站点 %s 的 %s 端口没在监听，请先启动站点", name, scheme)
	}

	p := strings.TrimSpace(cfg.Path)
	if !siteBenchPathOK(p) {
		return "", fmt.Errorf("path 只能是以 / 开头的本站路径（如 /app/index、/index.html），不接受完整网址或 ..")
	}

	conc := cfg.Concurrency
	if conc == 0 {
		conc = siteBenchDefaultConc
	}
	if conc < 1 || conc > siteBenchMaxConcurrency {
		return "", fmt.Errorf("并发数要在 1..%d 之间", siteBenchMaxConcurrency)
	}
	secs := cfg.DurationSec
	if secs == 0 {
		secs = siteBenchDefaultSecs
	}
	if secs < 1 || secs > siteBenchMaxDuration {
		return "", fmt.Errorf("时长要在 1..%d 秒之间", siteBenchMaxDuration)
	}
	cfg.Concurrency, cfg.DurationSec = conc, secs

	return fmt.Sprintf("%s://127.0.0.1:%d", scheme, port), nil
}

// runSiteBench 跑完一整轮：起 concurrency 个 worker，跑 durationSec 秒后取消，
// 收齐样本算分位，写回 st.result。
func (s *Server) runSiteBench(st *siteBenchState) {
	defer func() {
		st.mu.Lock()
		st.running = false
		st.result.Finished = true
		if st.err != "" {
			st.result.Error = st.err
		}
		st.mu.Unlock()
	}()

	cfg := st.cfg
	url := st.baseURL + cfg.Path

	// DisableCompression：压测要的是真实传输字节数，gzip 会把吞吐数字变好看，
	// 但那不是站点本身的能力。MaxConnsPerHost 放开，否则默认 2 连接会把并发卡死。
	tr := &http.Transport{
		MaxIdleConnsPerHost: cfg.Concurrency + 4,
		MaxConnsPerHost:     cfg.Concurrency + 4,
		DisableCompression:  true,
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true}, // 本机自签，预期跳过
	}
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// 挂到 state 上，让 cancel handler 能真正停下 worker（用户点取消不用等满时长）。
	st.mu.Lock()
	st.cancelFn = cancel
	st.mu.Unlock()
	// 到时间就停：用一个独立的计时 goroutine 触发 cancel。
	timer := time.NewTimer(time.Duration(cfg.DurationSec) * time.Second)
	defer timer.Stop()
	go func() {
		select {
		case <-timer.C:
			cancel()
		case <-ctx.Done():
		}
	}()

	var (
		mu      sync.Mutex
		samples []siteBenchSample
	)
	var wg sync.WaitGroup
	for i := 0; i < cfg.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]siteBenchSample, 0, 256)
			for {
				select {
				case <-ctx.Done():
					mu.Lock()
					samples = append(samples, local...)
					mu.Unlock()
					return
				default:
				}
				t0 := time.Now()
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
				if err != nil {
					local = append(local, siteBenchSample{err: true})
					continue
				}
				resp, err := client.Do(req)
				if err != nil {
					// 取消导致的错误不算样本——那是收尾，不是站点的失败。
					if ctx.Err() != nil {
						continue
					}
					local = append(local, siteBenchSample{err: true})
					continue
				}
				n, _ := io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				ms := float64(time.Since(t0)) / float64(time.Millisecond)
				local = append(local, siteBenchSample{code: resp.StatusCode, bytes: n, ms: ms})
				atomic.AddInt64(&st.done, 1)
			}
		}()
	}
	wg.Wait()

	elapsed := time.Since(st.startedAt)
	mu.Lock()
	all := samples
	mu.Unlock()

	finishSiteBenchResult(st, all, elapsed, tr)
}

// finishSiteBenchResult 把样本汇总成结果；tr 只用来 CloseIdleConnections。
//
// 并发要点：status handler 会并发序列化 st.result（含 StatusCodes 这张 map）。
// 所以这里全部写进局部 res，算完后在锁内一次性整体替换 st.result —— 绝不能
// 边算边改 st.result.StatusCodes，否则 JSON 编码遍历 map 时会撞上写入，触发
// 无法 recover 的 "concurrent map iteration and map write"，整个进程闪退。
func finishSiteBenchResult(st *siteBenchState, samples []siteBenchSample, elapsed time.Duration, tr *http.Transport) {
	tr.CloseIdleConnections()
	res := &siteBenchResult{
		StartedAt:   st.result.StartedAt,
		ElapsedMs:   elapsed.Milliseconds(),
		DurationSec: st.cfg.DurationSec,
		Concurrency: st.cfg.Concurrency,
		Path:        st.cfg.Path,
		Scheme:      st.cfg.Scheme,
		Site:        st.cfg.Site,
		URL:         st.baseURL + st.cfg.Path,
		StatusCodes: map[string]int{},
	}

	var totalBytes int64
	var sumMs float64
	lat := make([]float64, 0, len(samples))
	for _, sm := range samples {
		if sm.err {
			res.Errors++
			res.StatusCodes["ERR"]++
			continue
		}
		res.Total++
		res.StatusCodes[fmt.Sprintf("%d", sm.code)]++
		totalBytes += sm.bytes
		sumMs += sm.ms
		lat = append(lat, sm.ms)
	}
	res.BytesTotal = totalBytes
	if secs := elapsed.Seconds(); secs > 0 {
		res.QPS = math.Round(float64(res.Total)/secs*10) / 10
		res.MBps = math.Round(float64(totalBytes)/secs/1024/1024*100) / 100
	}
	if len(lat) > 0 {
		sort.Float64s(lat)
		res.AvgMs = math.Round(sumMs/float64(len(lat))*100) / 100
		res.P50Ms = math.Round(siteBenchPct(lat, 0.50)*100) / 100
		res.P95Ms = math.Round(siteBenchPct(lat, 0.95)*100) / 100
		res.P99Ms = math.Round(siteBenchPct(lat, 0.99)*100) / 100
		res.MaxMs = math.Round(lat[len(lat)-1]*100) / 100
	}
	st.mu.Lock()
	// 用户在到时间前点了取消：结果里标一下，免得把半截数据当完整一轮。
	res.Canceled = st.cancelReq
	// 整体替换：status 要么看到旧结果，要么看到完整新结果，不会读到半成品。
	st.result = res
	st.mu.Unlock()
}

// siteBenchPct 返回已排序切片的第 p 分位（p 取 0..1）。
func siteBenchPct(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

/* ---------------- HTTP handlers ---------------- */

// handleSiteBenchTargets 返回某个站点的脚本 / 静态文件路径，给前端目标下拉用。
// 清单来自该站点自己的内容目录（不是控制台所在站点），所以副站点也能压。
func (s *Server) handleSiteBenchTargets(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "只允许本机调用"})
		return
	}
	if s.Config == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "压测只在带配置文件启动的服务里可用"})
		return
	}
	name := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("site")))
	conf := s.Config.Get()
	st, ok := conf.SiteByName(name)
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没有这个站点"})
		return
	}
	type target struct {
		URL  string `json:"url"`
		Path string `json:"path"`
	}
	scripts, _ := listScripts(st.Root(s.dataRoot()))
	statics := listStatics(st.Root(s.dataRoot()))
	sc := make([]target, 0, len(scripts))
	for _, x := range scripts {
		if x.Module { // lib/ 是模块，不是可访问路由
			continue
		}
		sc = append(sc, target{URL: x.URL, Path: x.Path})
	}
	stt := make([]target, 0, len(statics))
	for _, x := range statics {
		stt = append(stt, target{URL: x.URL, Path: x.Path})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"scripts": sc, "statics": stt})
}

// handleSiteBenchStart 启动一次压测，秒回。已在跑时返回 409。
func (s *Server) handleSiteBenchStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "压测只允许本机调用"})
		return
	}
	var cfg siteBenchCfg
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "参数不是合法 JSON"})
		return
	}
	// validateSiteBench 会原地填好 scheme / site 标准化值与并发、时长默认值。
	baseURL, err := s.validateSiteBench(&cfg)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	st, ok := s.siteBench.start(cfg, baseURL)
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "已有压测在跑，等它结束"})
		return
	}
	go s.runSiteBench(st)
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"started": true, "concurrency": cfg.Concurrency, "durationSec": cfg.DurationSec,
	})
}

// handleSiteBenchStatus 返回进度与（跑完后的）结果。
func (s *Server) handleSiteBenchStatus(w http.ResponseWriter, r *http.Request) {
	st := s.siteBench.status()
	if st == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{"running": false, "result": nil})
		return
	}
	st.mu.Lock()
	pct := 0.0
	if st.cfg.DurationSec > 0 {
		pct = float64(time.Since(st.startedAt)) / float64(time.Duration(st.cfg.DurationSec)*time.Second) * 100
		if pct > 100 {
			pct = 100
		}
	}
	// result 必须深拷贝后在锁外序列化：它含 StatusCodes map，而压测收尾goroutine
	// 会写这张 map。若直接把 st.result 指针交给 writeJSON（锁已释放），JSON 遍历
	// map 时就会和写入并发 → fatal error: concurrent map iteration and map write。
	var result *siteBenchResult
	if st.result != nil {
		cp := *st.result
		cp.StatusCodes = make(map[string]int, len(st.result.StatusCodes))
		for k, v := range st.result.StatusCodes {
			cp.StatusCodes[k] = v
		}
		result = &cp
	}
	resp := map[string]interface{}{
		"running":   st.running,
		"percent":   math.Round(pct*10) / 10,
		"done":      atomic.LoadInt64(&st.done),
		"elapsedMs": time.Since(st.startedAt).Milliseconds(),
		"result":    result,
	}
	if st.err != "" {
		resp["error"] = st.err
	}
	st.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

// handleSiteBenchCancel 请求取消当前压测。协作式：worker 在下一个请求前退出。
func (s *Server) handleSiteBenchCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "压测只允许本机调用"})
		return
	}
	st := s.siteBench.status()
	if st != nil {
		st.mu.Lock()
		if st.running {
			st.cancelReq = true
			if st.cancelFn != nil {
				st.cancelFn() // 真正停下 worker，不用等满时长
			}
		}
		st.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

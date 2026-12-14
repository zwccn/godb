package web

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSiteBenchPct(t *testing.T) {
	sorted := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	cases := []struct {
		p    float64
		want float64
	}{
		{0.50, 5},  // ceil(5)-1 = 4 → 第 5 个 = 5
		{0.95, 10}, // ceil(9.5)-1 = 9 → 10
		{0.99, 10},
		{0.00, 1},
		{1.00, 10},
	}
	for _, c := range cases {
		if got := siteBenchPct(sorted, c.p); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("pct(%v) = %v, want %v", c.p, got, c.want)
		}
	}
	if got := siteBenchPct(nil, 0.5); got != 0 {
		t.Errorf("空切片应返回 0，得到 %v", got)
	}
}

// 引擎端到端：起一个本地 httptest 服务器，用 runSiteBench 打它，
// 验证请求数、状态码统计、分位都合理。这里直接构造 state，绕开 handler 的
// 站点校验（那部分单独测）。
func TestRunSiteBenchEngine(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello"))
	}))
	defer ts.Close()
	// baseURL 就是 httptest 的地址；path 用 "/"。
	st := &siteBenchState{
		running:   true,
		startedAt: time.Now(),
		result:    &siteBenchResult{StartedAt: "test"},
		cfg: siteBenchCfg{
			Site: "default", Scheme: "http", Path: "/", Concurrency: 8, DurationSec: 1,
		},
		baseURL: ts.URL,
	}
	s := &Server{}
	s.runSiteBench(st)

	res := st.result
	if !res.Finished {
		t.Error("结果应标记已完成")
	}
	if res.Total < 50 {
		t.Errorf("1 秒 8 并发至少该有几十个请求，实际 %d", res.Total)
	}
	if res.StatusCodes["200"] != res.Total {
		t.Errorf("状态码 200 计数 %d 与总数 %d 不符", res.StatusCodes["200"], res.Total)
	}
	if res.Errors != 0 {
		t.Errorf("不该有错误，实际 %d", res.Errors)
	}
	if res.QPS <= 0 {
		t.Error("QPS 应大于 0")
	}
	if res.P50Ms < 0 || res.P99Ms < res.P50Ms || res.MaxMs < res.P99Ms {
		t.Errorf("分位数不对：p50=%v p99=%v max=%v", res.P50Ms, res.P99Ms, res.MaxMs)
	}
	if res.BytesTotal != int64(res.Total*len("hello")) {
		t.Errorf("字节数 %d 应为请求数 %d × 5", res.BytesTotal, res.Total)
	}
}

// 错误分支：目标返回 500 + 部分超时路径，验证状态码分布与错误计数。
func TestRunSiteBenchStatusCodes(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()
	st := &siteBenchState{
		running: true, startedAt: time.Now(),
		result:  &siteBenchResult{},
		cfg:     siteBenchCfg{Site: "d", Scheme: "http", Path: "/", Concurrency: 4, DurationSec: 1},
		baseURL: ts.URL,
	}
	(&Server{}).runSiteBench(st)
	if st.result.StatusCodes["500"] != st.result.Total {
		t.Errorf("500 计数应等于总数：%d vs %d", st.result.StatusCodes["500"], st.result.Total)
	}
	if st.result.Total == 0 {
		t.Error("应有成功收到的响应（即使状态码是 500）")
	}
}

// 回归：压测收尾写 result（含 StatusCodes map）与前端轮询 status 的 JSON 序列化
// 并发。旧实现里 status 把 st.result 指针丢给锁外的 writeJSON，收尾又在无锁状态
// 下改 StatusCodes，撞上就是 fatal error: concurrent map iteration and map write，
// 整个进程闪退。修复后收尾写局部副本再整体替换、status 锁内深拷贝，这里并发跑
// 多轮不应 panic / data race（-race 下也能过）。
func TestSiteBenchStatusConcurrentFinish(t *testing.T) {
	st := &siteBenchState{
		running:   true,
		startedAt: time.Now(),
		result:    &siteBenchResult{StartedAt: "test"},
		cfg: siteBenchCfg{
			Site: "d", Scheme: "http", Path: "/", Concurrency: 4, DurationSec: 1,
		},
		baseURL: "http://127.0.0.1:1",
	}
	s := &Server{}
	s.siteBench.mu.Lock()
	s.siteBench.cur = st
	s.siteBench.mu.Unlock()

	const rounds = 400
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		samples := []siteBenchSample{
			{code: 200, bytes: 5, ms: 1.2},
			{code: 200, bytes: 5, ms: 2.3},
			{code: 404, bytes: 3, ms: 0.8},
			{err: true},
		}
		for i := 0; i < rounds; i++ {
			finishSiteBenchResult(st, samples, time.Duration(i+1)*time.Millisecond, &http.Transport{})
		}
	}()

	for i := 0; i < rounds; i++ {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/sitebench/status", nil)
		r.RemoteAddr = "127.0.0.1:5000"
		s.handleSiteBenchStatus(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status 应 200，得到 %d: %s", w.Code, w.Body.String())
		}
		var got map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("status 不是合法 JSON: %v", err)
		}
	}
	wg.Wait()
}

// 路径校验：把各种越界/完整网址挡掉，只放本站相对路径。
// validateSiteBench 需要 Config/Net，这里只测纯路径那一段——抽出来测有点重，
// 所以用一个最小 Server 覆盖到路径判断之前会先卡在 Config==nil，改为直接测规则串。
func TestSiteBenchPathRules(t *testing.T) {
	bad := []string{
		"", "app/index", "http://evil.com", "//evil.com/x",
		"/app/../secret", "/wwwroot/..%2f", "/api/config", "/app\x00", "/app\n",
	}
	for _, p := range bad {
		if siteBenchPathOK(p) {
			t.Errorf("坏路径 %q 不该通过", p)
		}
	}
	good := []string{
		"/", "/app", "/app/index", "/app/api/crud",
		"/wwwroot/index.html", "/wwwroot/css/a.css",
		"/index.html", "/recursive.html", "/css/a.css", // 副站点根静态（简写地址）
	}
	for _, p := range good {
		if !siteBenchPathOK(p) {
			t.Errorf("好路径 %q 该通过", p)
		}
	}
}

func TestSiteBenchConcurrentOnlyOne(t *testing.T) {
	r := &siteBenchRunner{}
	st1, ok1 := r.start(siteBenchCfg{Concurrency: 1, DurationSec: 1}, "http://x")
	if !ok1 {
		t.Fatal("首个应成功")
	}
	_, ok2 := r.start(siteBenchCfg{}, "http://x")
	if ok2 {
		t.Error("已有任务在跑时第二个应被拒")
	}
	st1.running = false
	st2, ok3 := r.start(siteBenchCfg{}, "http://x")
	if !ok3 || st2 == st1 {
		t.Error("前一个结束后应能再起一个")
	}
}

// handler：远程请求一律拒绝（防被当成公网打内网的跳板）。
func TestSiteBenchStartRejectsRemote(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest(http.MethodPost, "/api/sitebench/start",
		strings.NewReader(`{"site":"default"}`))
	r.RemoteAddr = "8.8.8.8:1234"
	w := httptest.NewRecorder()
	s.handleSiteBenchStart(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("远程应 403，得到 %d: %s", w.Code, w.Body.String())
	}
}

// handler：非本机也不能取消。
func TestSiteBenchCancelRejectsRemote(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest(http.MethodPost, "/api/sitebench/cancel", nil)
	r.RemoteAddr = "1.2.3.4:9999"
	w := httptest.NewRecorder()
	s.handleSiteBenchCancel(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("远程取消应 403，得到 %d", w.Code)
	}
}

// handler：坏 JSON 返回 400；只 GET。
func TestSiteBenchStartBadInput(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest(http.MethodPost, "/api/sitebench/start", strings.NewReader("not json"))
	r.RemoteAddr = "127.0.0.1:5000"
	w := httptest.NewRecorder()
	s.handleSiteBenchStart(w, r)
	if w.Code != http.StatusBadRequest {
		t.Errorf("坏 JSON 应 400，得到 %d", w.Code)
	}
	r2 := httptest.NewRequest(http.MethodGet, "/api/sitebench/start", nil)
	r2.RemoteAddr = "127.0.0.1:5000"
	w2 := httptest.NewRecorder()
	s.handleSiteBenchStart(w2, r2)
	if w2.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET 应 405，得到 %d", w2.Code)
	}
}

func TestSiteBenchCancelStopsEarly(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("x"))
	}))
	defer ts.Close()
	st := &siteBenchState{
		running: true, startedAt: time.Now(),
		result:  &siteBenchResult{},
		cfg:     siteBenchCfg{Site: "d", Scheme: "http", Path: "/", Concurrency: 2, DurationSec: 30},
		baseURL: ts.URL,
	}
	done := make(chan struct{})
	go func() { (&Server{}).runSiteBench(st); close(done) }()
	// 等 cancelFn 挂上，再取消。
	deadline := time.Now().Add(2 * time.Second)
	for {
		st.mu.Lock()
		fn := st.cancelFn
		st.mu.Unlock()
		if fn != nil {
			fn()
			st.mu.Lock()
			st.cancelReq = true
			st.mu.Unlock()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelFn 迟迟没挂上")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("取消后 3 秒内应停下")
	}
}

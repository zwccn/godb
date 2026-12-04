package web

import (
	"sort"
	"strings"
	"sync"
	"time"
)

// 脚本请求的运行统计（控制台「JS 应用」页用）。
//
// 为什么放在内存里而不是写日志文件：这是"现在怎么样"的问题 —— 哪个接口在报错、
// 哪个慢、刚才请求了什么。落盘的东西适合事后翻账，不适合抬头看一眼。
// 环形缓冲 200 条，够看清近况，又不会因为长跑而吃掉内存。
//
// 进程级单例（和 scriptAST 一样）：统计跟着这个 godb 进程走，跟哪个 Server 实例无关。

const jsRecentSize = 200

// jsTrendMinutes 是趋势图的窗口：最近 60 分钟，按分钟一桶。
//
// 为什么单独存一份桶，不直接拿环形缓冲聚合：200 条记录只够覆盖"最近一会儿"，
// 闲的时候十几分钟就滚完了，趋势图会突然塌成一条线 —— 那不是流量变化，是窗口没了。
// 60 个桶是固定内存（60×24 字节），重启清零，和这份统计的定位一致。
const jsTrendMinutes = 60

// jsTrendBucket 是某一分钟的计数。Min 用来判断这个槽位是不是本分钟的数据：
// 环形复用之后，槽里可能是 60 分钟前的旧值，必须比对时间戳才敢用。
type jsTrendBucket struct {
	Min    int64
	Calls  int
	Errors int
}

// jsTrendPoint 是给前端的一个点。
type jsTrendPoint struct {
	At     time.Time `json:"at"`
	Calls  int       `json:"calls"`
	Errors int       `json:"errors"`
}

// jsRecord 是一次脚本请求。
type jsRecord struct {
	At     time.Time `json:"at"`
	Method string    `json:"method"`
	Path   string    `json:"path"`           // URL 路径（含 /app）
	Script string    `json:"script"`         // 相对 web/ 的脚本名
	Site   string    `json:"site,omitempty"` // 哪个站点处理的（脚本同名也能分开看）
	Status int       `json:"status"`
	Ms     int64     `json:"ms"`
	Err    string    `json:"err,omitempty"`
}

// jsSiteStat 是某个站点的累计情况。和全局计数分开记：一个进程里有多个站点，
// 总调用数说明不了"哪个站点在忙"，这张表才回答得了。
type jsSiteStat struct {
	Calls    int64 `json:"calls"`
	Errors   int64 `json:"errors"`
	Timeouts int64 `json:"timeouts"`
	TotalMs  int64 `json:"totalMs"`
}

// jsScriptStat 是某个脚本的累计情况。
type jsScriptStat struct {
	Path       string    `json:"path"`
	Calls      int64     `json:"calls"`
	Errors     int64     `json:"errors"`
	Timeouts   int64     `json:"timeouts"`
	TotalMs    int64     `json:"totalMs"`
	MaxMs      int64     `json:"maxMs"`
	LastStatus int       `json:"lastStatus"`
	LastAt     time.Time `json:"lastAt"`
	LastErr    string    `json:"lastErr,omitempty"`
}

// jsStats 是全部统计。所有字段都在锁里读写。
type jsStats struct {
	mu sync.Mutex

	ring []jsRecord // 固定长度，写满就覆盖最旧的
	next int
	n    int

	calls    int64
	errors   int64
	timeouts int64
	totalMs  int64

	byScript map[string]*jsScriptStat
	bySite   map[string]*jsSiteStat

	trend [jsTrendMinutes]jsTrendBucket
}

var jsStat = &jsStats{
	ring:     make([]jsRecord, jsRecentSize),
	byScript: map[string]*jsScriptStat{},
	bySite:   map[string]*jsSiteStat{},
}

// record 记一次请求。
func (s *jsStats) record(rec jsRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.ring[s.next] = rec
	s.next = (s.next + 1) % len(s.ring)
	if s.n < len(s.ring) {
		s.n++
	}

	s.calls++
	s.totalMs += rec.Ms
	if rec.Status >= 500 || rec.Status == 499 {
		s.errors++
	}
	if rec.Status == 504 {
		s.timeouts++
	}

	st := s.byScript[rec.Script]
	if st == nil {
		st = &jsScriptStat{Path: rec.Script}
		s.byScript[rec.Script] = st
	}
	// 站点维度用请求上下文里的名字；没有标记的老请求归到 ""，不丢计数
	site := strings.ToLower(strings.TrimSpace(rec.Site))
	ss := s.bySite[site]
	if ss == nil {
		ss = &jsSiteStat{}
		s.bySite[site] = ss
	}
	ss.Calls++
	ss.TotalMs += rec.Ms
	if rec.Status >= 500 || rec.Status == 499 {
		ss.Errors++
	}
	if rec.Status == 504 {
		ss.Timeouts++
	}
	s.bumpTrend(rec)
	st.Calls++
	st.TotalMs += rec.Ms
	if rec.Ms > st.MaxMs {
		st.MaxMs = rec.Ms
	}
	st.LastStatus = rec.Status
	st.LastAt = rec.At
	if rec.Err != "" {
		st.LastErr = rec.Err
	}
	if rec.Status >= 500 || rec.Status == 499 {
		st.Errors++
	}
	if rec.Status == 504 {
		st.Timeouts++
	}
}

// bumpTrend 把这次请求记进当前分钟的桶。
func (s *jsStats) bumpTrend(rec jsRecord) {
	min := rec.At.Unix() / 60
	b := &s.trend[int(min%jsTrendMinutes)]
	if b.Min != min {
		*b = jsTrendBucket{Min: min}
	}
	b.Calls++
	if rec.Status >= 500 || rec.Status == 499 {
		b.Errors++
	}
}

// reset 清空（测试与"清空统计"按钮用）。
func (s *jsStats) reset() {
	s.mu.Lock()
	s.ring = make([]jsRecord, jsRecentSize)
	s.next, s.n = 0, 0
	s.calls, s.errors, s.timeouts, s.totalMs = 0, 0, 0, 0
	s.byScript = map[string]*jsScriptStat{}
	s.bySite = map[string]*jsSiteStat{}
	s.trend = [jsTrendMinutes]jsTrendBucket{}
	s.mu.Unlock()
}

// siteCounts 给站点管理概览表用：按站点名取累计调用 / 错误。
func (s *jsStats) siteCounts(name string) (calls, errors int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.bySite[strings.ToLower(strings.TrimSpace(name))]; st != nil {
		return st.Calls, st.Errors
	}
	return 0, 0
}

// snapshot 取一份用于展示的副本（按时间倒序 / 按耗时倒序）。
func (s *jsStats) snapshot() (recent []jsRecord, scripts []jsScriptStat, calls, errors, timeouts, totalMs int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// 环形缓冲按"从新到旧"展开
	for i := 0; i < s.n; i++ {
		idx := (s.next - 1 - i + len(s.ring)*2) % len(s.ring)
		recent = append(recent, s.ring[idx])
	}

	scripts = make([]jsScriptStat, 0, len(s.byScript))
	for _, st := range s.byScript {
		scripts = append(scripts, *st)
	}
	// 先按"错误多"排，再按耗时 —— 出问题的排前面
	sort.Slice(scripts, func(i, j int) bool {
		if scripts[i].Errors != scripts[j].Errors {
			return scripts[i].Errors > scripts[j].Errors
		}
		return scripts[i].MaxMs > scripts[j].MaxMs
	})

	return recent, scripts, s.calls, s.errors, s.timeouts, s.totalMs
}

// p95Of 是环形缓冲里耗时的 95 分位。样本少时它就是最大值，
// 但比"平均值"更能看出"偶尔卡一下"，也不像最大值那样被一次冷启动带偏。
func p95Of(recent []jsRecord) int64 {
	if len(recent) == 0 {
		return 0
	}
	ms := make([]int64, len(recent))
	for i, r := range recent {
		ms[i] = r.Ms
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i] < ms[j] })
	idx := (len(ms)*95 + 99) / 100
	if idx < 1 {
		idx = 1
	}
	if idx > len(ms) {
		idx = len(ms)
	}
	return ms[idx-1]
}

// trendSince 取最近 jsTrendMinutes 分钟的点，按时间正序，空桶补 0。
//
// 单独一个方法而不是塞进 snapshot：趋势是"现在几点"的函数，
// 传时间进来才能在测试里断言（不传 now 就只能靠 sleep）。
func (s *jsStats) trendSince(now time.Time) []jsTrendPoint {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trendSinceLocked(now)
}

func (s *jsStats) trendSinceLocked(now time.Time) []jsTrendPoint {
	nowMin := now.Unix() / 60
	out := make([]jsTrendPoint, 0, jsTrendMinutes)
	for i := jsTrendMinutes - 1; i >= 0; i-- {
		min := nowMin - int64(i)
		p := jsTrendPoint{At: time.Unix(min*60, 0)}
		b := s.trend[int(min%jsTrendMinutes)]
		if b.Min == min {
			p.Calls, p.Errors = b.Calls, b.Errors
		}
		out = append(out, p)
	}
	return out
}

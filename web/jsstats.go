package web

import (
	"sort"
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

// jsRecord 是一次脚本请求。
type jsRecord struct {
	At     time.Time `json:"at"`
	Method string    `json:"method"`
	Path   string    `json:"path"`   // URL 路径（含 /app）
	Script string    `json:"script"` // 相对 web/ 的脚本名
	Status int       `json:"status"`
	Ms     int64     `json:"ms"`
	Err    string    `json:"err,omitempty"`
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
}

var jsStat = &jsStats{ring: make([]jsRecord, jsRecentSize), byScript: map[string]*jsScriptStat{}}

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

// reset 清空（测试与"清空统计"按钮用）。
func (s *jsStats) reset() {
	s.mu.Lock()
	s.ring = make([]jsRecord, jsRecentSize)
	s.next, s.n = 0, 0
	s.calls, s.errors, s.timeouts, s.totalMs = 0, 0, 0, 0
	s.byScript = map[string]*jsScriptStat{}
	s.mu.Unlock()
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

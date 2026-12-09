package web

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"godb/db"
	"godb/txn"
)

// Web 控制台的会话策略（2026-12 改版）：
//
// 以前 godb_sid cookie 让每个浏览器长期持有一个服务端会话，且 /api/*
// 请求一遍遍复用它 —— 好处是"事务能跨请求"，代价是浏览器一打开就堆一个
// 永不回收的会话对象，还给 CSRF 留了口子（cookie 会被浏览器自动带上）。
//
// 现在反过来：默认**每次请求都是一次性会话**，用完即弃；只有用户在控制台
// 显式打开「保持事务」开关后，前端才生成一个会话 id 放在请求头里，服务端
// 才跨请求复用会话。会话 id 走 header 而不是 cookie —— header 不会被浏览器
// 自动带上，脚本/第三方站点没法借浏览器身份触发跨请求事务。
//
// 两个头：
//   - X-Godb-Session: 前端生成的会话 id（页面加载时生成，sessionStorage 保存）
//   - X-Godb-Keep: 值为 "1" 时表示本次会话要跨请求保持（开关打开时才带）
//
// 不带头的裸 API 客户端（压测 / curl）每次 newID、请求结束即弃；带 Session
// 但不带 Keep 的客户端能定位"正在执行的会话"（监控 Kill self 用），但会话
// 依然是一次性的。
const (
	sessionHeader = "X-Godb-Session"
	keepHeader    = "X-Godb-Keep"

	maxSessionIDLen = 64

	// 保持会话空闲多久回收。用户忘了关开关时，事务锁不该永远占着表。
	// db 层 sweepSessions 的 3 分钟遗弃回滚是最后兜底，这里先一步把对象清掉。
	heldIdleTTL = 5 * time.Minute
	heldSweepInterval = 30 * time.Second
)

// validSessionID 做基本格式校验：只允许 1..64 个 [A-Za-z0-9_-]。
// 拒绝超长和控制字符，避免有人拿 header 当内存放大器；不做签名（会话 id
// 本身是前端随机生成的 128 位值，猜不到；真正的鉴权在登录层）。
func validSessionID(id string) bool {
	if id == "" || len(id) > maxSessionIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// headerSessionID 读合法的请求头 id；没有或不合法返回空串。
func headerSessionID(r *http.Request) string {
	id := strings.TrimSpace(r.Header.Get(sessionHeader))
	if !validSessionID(id) {
		return ""
	}
	return id
}

// apiSessionScope 管一次 API 请求的会话生命周期。
type apiSessionScope struct {
	d    *db.DB
	sid  string
	kept bool
	sess *txn.Session
	done bool
}

// apiSession 为一次 /api/* 请求取会话。
//
// 带合法 X-Godb-Session 时用该 id；带 X-Godb-Keep: 1 时登记为保持会话。
// 其余情况一律生成一次性 id。注意 sid 来自 header 但没带 Keep 时依然是
// 一次性会话 —— 前端所有请求都带 Session 头（为了让 Kill self 能定位），
// 但只有开关打开才带 Keep。
func (s *Server) apiSession(r *http.Request, d *db.DB) *apiSessionScope {
	sid := headerSessionID(r)
	kept := false
	if sid != "" {
		kept = strings.TrimSpace(r.Header.Get(keepHeader)) == "1"
	} else {
		sid = newID()
	}
	sc := &apiSessionScope{d: d, sid: sid, kept: kept, sess: d.Session(sid)}
	if kept {
		sc.sess.Touch() // 让 db 层的遗弃巡检看到活动
		s.held.touch(sid, d)
	}
	return sc
}

// finish 在写完响应之前调用（defer 里再调一次做兜底，幂等）。
// 一次性会话：未提交事务强制回滚并返回提示，然后从会话表删掉。
// 保持会话：什么都不做，留给下一次请求或空闲回收。
func (sc *apiSessionScope) finish() string {
	if sc.done {
		return ""
	}
	sc.done = true
	if sc.kept {
		return ""
	}
	var notice string
	if sc.sess.InTx() {
		sc.sess.ForceRollback()
		notice = "事务未提交，请求结束已自动回滚（每次请求独立，不会跨请求保留）。需要跨请求保持事务时，请打开编辑器上方的「保持事务」开关。"
	}
	sc.d.DropSession(sc.sid)
	return notice
}

// heldEntry 是一条保持会话的登记记录。同一个 id 可能在多个库上各有一个
// 会话（控制台切库后 id 不变），所以记 db 集合。
type heldEntry struct {
	dbs  map[*db.DB]bool
	last time.Time
}

// heldRegistry 登记所有"保持事务"会话，负责空闲回收与显式释放。
// 不依赖 Server 生命周期：第一次登记时惰性启动巡检 goroutine，随进程退出。
type heldRegistry struct {
	mu      sync.Mutex
	entries map[string]*heldEntry
	started bool
}

func (r *heldRegistry) touch(sid string, d *db.DB) {
	r.mu.Lock()
	if r.entries == nil {
		r.entries = make(map[string]*heldEntry)
	}
	e := r.entries[sid]
	if e == nil {
		e = &heldEntry{dbs: make(map[*db.DB]bool)}
		r.entries[sid] = e
	}
	e.dbs[d] = true
	e.last = time.Now()
	if !r.started {
		r.started = true
		go r.sweepLoop()
	}
	r.mu.Unlock()
}

// release 释放一个保持会话：所有库上同 id 的会话都删掉（控制台切库后 id 不变）。
func (r *heldRegistry) release(sid string) {
	r.mu.Lock()
	e := r.entries[sid]
	delete(r.entries, sid)
	r.mu.Unlock()
	if e == nil {
		return
	}
	for d := range e.dbs {
		d.DropSession(sid)
	}
}

func (r *heldRegistry) sweepLoop() {
	t := time.NewTicker(heldSweepInterval)
	defer t.Stop()
	for range t.C {
		r.sweep()
	}
}

func (r *heldRegistry) sweep() {
	r.mu.Lock()
	now := time.Now()
	var expired []string
	for sid, e := range r.entries {
		if now.Sub(e.last) > heldIdleTTL {
			expired = append(expired, sid)
		}
	}
	r.mu.Unlock()
	for _, sid := range expired {
		r.release(sid)
	}
}

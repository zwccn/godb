package web

import (
	"net/http"
	"sync"
	"sync/atomic"

	"godb/db"
	"godb/txn"
)

// sessionGroup 管一次脚本请求里所有库的会话。
//
// 为什么要这一层：以前 runScript 一进门就 `d.Session(sid)` —— 哪怕脚本只是
// `Response.Text("hi")`，也会往 d.sessions 里塞一个会话对象，而且全项目没有
// 任何删除（sweepSessions 只回滚带事务的，从不删）。压测打几万次纯文本接口，
// 就堆几万个永不回收的会话。
//
// 现在改成惰性：会话只在第一次真正执行 SQL 时建，且**请求结束一律即弃**。
// 脚本里禁止手写 BEGIN/COMMIT，事务必须用 db.begin()/tx.commit() 在同一脚本内
// 闭合（见 jsapp_db.go），所以脚本会话没有跨请求复用的必要。sid 只在一次请求
// 内把多个库别名串起来，用 newID() 现生成，不读 cookie、也不看 X-Godb-Session
// —— 站点脚本/压测没法借浏览器的会话身份触发跨请求事务。
type sessionGroup struct {
	sid      string
	mu       sync.Mutex
	members  []*lazySession
	canceled bool
}

// lazySession 是某个库上的会话句柄：首次 get() 才真正 d.Session(sid)。
type lazySession struct {
	group   *sessionGroup
	d       *db.DB
	once    sync.Once
	created atomic.Bool
	sess    *txn.Session
}

// newSessionGroup 为一次脚本请求造一个新的会话组（不建会话）。
// sid 请求内唯一即可，请求结束 cleanup 会删掉；不读 cookie、不看 header。
func (s *Server) newSessionGroup(w http.ResponseWriter, r *http.Request) *sessionGroup {
	return &sessionGroup{sid: newID()}
}

// member 给一个库登记惰性句柄。别名 / db.use() 每解析出一个库就调一次。
func (g *sessionGroup) member(d *db.DB) *lazySession {
	h := &lazySession{group: g, d: d}
	g.mu.Lock()
	g.members = append(g.members, h)
	g.mu.Unlock()
	return h
}

// get 首次调用时建会话；之后直接返回同一个（同一库同一 sid 会话唯一）。
func (h *lazySession) get() *txn.Session {
	h.once.Do(func() {
		h.sess = h.d.Session(h.group.sid)
		h.created.Store(true)
		if h.group.isCanceled() {
			h.sess.Cancel()
		}
	})
	return h.sess
}

// sessionIfCreated 只在会话已经建出来时返回它，用于取消与清理时不"顺手建一个"。
func (h *lazySession) sessionIfCreated() *txn.Session {
	if !h.created.Load() {
		return nil
	}
	return h.sess
}

func (g *sessionGroup) isCanceled() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.canceled
}

// cancel 客户端断开时调用：取消所有已建的会话，并让之后才建的会话立即取消。
func (g *sessionGroup) cancel() {
	g.mu.Lock()
	g.canceled = true
	members := append([]*lazySession(nil), g.members...)
	g.mu.Unlock()
	for _, h := range members {
		if s := h.sessionIfCreated(); s != nil {
			s.Cancel()
		}
	}
}

// cleanup 请求结束时调用：会话一律即弃，从 d.sessions 删除，
// 监控活动记录一并清掉。
func (g *sessionGroup) cleanup() {
	g.mu.Lock()
	members := append([]*lazySession(nil), g.members...)
	g.mu.Unlock()
	seen := map[*db.DB]bool{}
	for _, h := range members {
		if !h.created.Load() || seen[h.d] {
			continue
		}
		seen[h.d] = true
		h.d.DropSession(g.sid)
	}
}

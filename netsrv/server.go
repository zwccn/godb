// Package netsrv 管理 godb 的两个网络监听：内嵌 Web 控制台（HTTP）
// 和 PostgreSQL 协议端口，并支持在运行中热切换地址。
//
// 热切换的语义：先关旧 listener（正在处理的请求不受影响，只拒绝新连接），
// 再绑定新地址。绑定失败时自动回滚到旧地址并把错误返回给调用方 ——
// 所以「保存配置」失败不会让服务失去监听。
package netsrv

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"godb/config"
	"godb/db"
	"godb/netio"
	"godb/pgwire"
	"godb/site"
)

// State 是当前的监听状态（实际生效的地址，不是配置里写的期望值）。
type State struct {
	HTTPAddr  string `json:"httpAddr"`
	PGAddr    string `json:"pgAddr"`
	PGEnabled bool   `json:"pgEnabled"`
}

// PartialError 表示「配置已经生效，但有站点没起来」。
//
// 单独一个类型是因为调用方要区别对待：站点端口被占不该让整次配置保存失败
// （控制台还得能用），但要如实告诉用户哪个站点没起来。PG 端口那种失败
// 仍然返回普通 error —— 它只有一个端口，失败就是全失败。
type PartialError struct {
	Msgs []string
}

func (e *PartialError) Error() string { return strings.Join(e.Msgs, "；") }

// SiteState 是一个站点的运行状态（给设置页显示"到底跑没跑起来"）。
type SiteState struct {
	Name    string `json:"name"`
	Addr    string `json:"addr"`
	Running bool   `json:"running"`
	// Error 是最近一次启动失败的原因；空表示正常。
	Error string `json:"error,omitempty"`
}

// siteListener 是一个站点正在跑的那套东西。
type siteListener struct {
	addr string
	srv  *http.Server
	lns  []net.Listener
}

// Manager 持有所有站点的 HTTP listener 与一个 PG listener 的生命周期。
type Manager struct {
	cfg      *config.Store
	db       *db.DB      // 默认库（兜底）
	dbs      *db.Manager // 多库：PG 连接按 database 参数选库
	handler  http.Handler
	// handlers 按站点名造 handler；为 nil 时所有站点共用 handler（单站点/测试）。
	handlers func(site string) http.Handler
	logf     func(format string, args ...interface{})
	queryLog io.Writer

	mu       sync.Mutex
	sites    map[string]*siteListener
	siteErrs map[string]string // 站点名 → 最近一次启动失败原因
	httpAddr string            // 主站点地址（兼容旧字段与日志）
	pgSrv    *pgwire.Server
	pgLns    []net.Listener
	pgAddr   string
	// tlsCert 是当前 PG 监听用的证书；nil 表示不加密
	tlsCert *tls.Certificate
}

// New 创建监听管理器。handler 是 Web 控制台的路由，queryLog 可为 nil。
//
// dbs 允许先传 nil（启动页阶段：数据库还在 WAL 重放），
// 等就绪后调 SetDBs 再起 PG 监听。HTTP 监听不依赖数据库，可以立刻开始。
func New(cfg *config.Store, dbs *db.Manager, handler http.Handler,
	logf func(string, ...interface{}), queryLog io.Writer) *Manager {
	if logf == nil {
		logf = func(string, ...interface{}) {}
	}
	m := &Manager{
		cfg: cfg, dbs: dbs, handler: handler, logf: logf, queryLog: queryLog,
		sites:    map[string]*siteListener{},
		siteErrs: map[string]string{},
	}
	if dbs != nil {
		m.db = dbs.Default()
	}
	return m
}

// SetHandlerFactory 设置"按站点名造 handler"的工厂。
//
// 不放在 New 里是因为 main 要先建 Server（handler 依赖它），而 Server 又要
// 先拿到配置；用 setter 打断这个循环，也顺便让单站点/测试不必提供工厂。
func (m *Manager) SetHandlerFactory(f func(site string) http.Handler) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handlers = f
}

// SetDBs 在数据库就绪后注入（启动页阶段 New 时 dbs 可能是 nil）。
// 起 PG 监听之前必须调过它。
func (m *Manager) SetDBs(dbs *db.Manager) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dbs = dbs
	if dbs != nil {
		m.db = dbs.Default()
	}
}

// Start 按当前配置启动两个监听。HTTP 失败会返回错误（控制台是必需品），
// PG 失败只记日志（不该因为 PG 端口被占就整个服务起不来）。
func (m *Manager) Start() error {
	if err := m.StartHTTP(); err != nil {
		return err
	}
	return m.StartPG()
}

// StartHTTP 启动所有启用的站点（数据库还没就绪时也能先用）。
func (m *Manager) StartHTTP() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applySitesLocked(m.cfg.Get())
}

// StartPG 只启动 PostgreSQL 协议监听。需要先 SetDBs。
func (m *Manager) StartPG() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.db == nil && m.dbs == nil {
		return fmt.Errorf("PostgreSQL 协议监听需要先注入数据库（SetDBs）")
	}
	n := m.cfg.Get().Network
	if err := m.rebindPG(n.PGAddr()); err != nil {
		m.logf("PostgreSQL 协议监听失败（%s）: %v —— 其余功能正常，可在设置页改端口", n.PGAddr(), err)
	}
	return nil
}

// Apply 让新的网络配置生效。
//
// HTTP 部分按**站点**逐个体检：新的起、改过的重绑、删掉的关掉、禁用的停掉。
// 一个站点起不来不影响其它站点（运维上更常见的是"8081 被别的程序占了"，
// 这时控制台不该跟着起不来），但失败的站点会记在 State()/Sites() 里，
// 调用方据此提示用户，而不是假装保存成功。
//
// PG 部分仍然是"失败回滚到旧地址"：它只有一个端口，回滚是确定的。
func (m *Manager) Apply(n config.Network) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	// 证书变了要重绑 PG 监听（地址没变也一样），否则开关 SSL 不生效
	cert, err := loadTLS(n)
	if err != nil {
		return err
	}
	tlsChanged := (cert == nil) != (m.tlsCert == nil)
	m.tlsCert = cert

	siteErr := m.applySitesLocked(m.cfg.Get())

	wantPG, oldPG := n.PGAddr(), m.pgAddr
	if wantPG != oldPG || tlsChanged {
		if err := m.rebindPG(wantPG); err != nil {
			if oldPG != "" {
				if err2 := m.rebindPG(oldPG); err2 != nil {
					m.logf("回滚 PG 监听到 %s 也失败了: %v", oldPG, err2)
				}
			}
			return fmt.Errorf("PostgreSQL 端口 %s 无法监听: %w（已回滚到 %s）", wantPG, err, oldPG)
		}
	}
	return siteErr
}

// applySitesLocked 按配置调账：起新的、重绑改过的、关掉不需要的。
func (m *Manager) applySitesLocked(c config.Config) error {
	want := map[string]config.Site{}
	for _, s := range c.Sites {
		if s.EnabledOn() {
			want[strings.ToLower(s.Name)] = s
		}
	}
	// 先关：不在"想要"列表里的（被删了或禁用）
	for name := range m.sites {
		if _, ok := want[name]; !ok {
			m.stopSiteLocked(name)
		}
	}
	var errs []string
	for name, s := range want {
		addr := s.Addr()
		if cur, ok := m.sites[name]; ok {
			if cur.addr == addr {
				continue // 地址没变，什么都不用做
			}
			m.stopSiteLocked(name) // 端口变了：先关旧的再开新的
		}
		if err := m.startSiteLocked(name, addr); err != nil {
			delete(m.sites, name)
			m.siteErrs[name] = fmt.Sprintf("端口 %s 无法监听：%v", addr, err)
			errs = append(errs, fmt.Sprintf("站点 %s 的%s", name, m.siteErrs[name]))
			continue
		}
		delete(m.siteErrs, name)
	}
	m.httpAddr = m.mainAddrLocked()
	if len(errs) > 0 {
		return &PartialError{Msgs: errs}
	}
	return nil
}

// startSiteLocked 在 addr 上起一个站点。调用方需持有 m.mu。
func (m *Manager) startSiteLocked(name, addr string) error {
	lns, err := listenLoopback(addr)
	if err != nil {
		return err
	}
	h := m.handler
	if m.handlers != nil {
		h = m.handlers(name)
	}
	// 站点标记必须在**监听层**打上：启动页阶段还没有 Server，gate 只能靠
	// 请求上下文知道自己替哪个站点服务。
	h = site.With(name, h)
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	sl := &siteListener{addr: addr, srv: srv, lns: lns}
	m.sites[name] = sl
	for _, ln := range lns {
		ln := ln
		go func() {
			if err := srv.Serve(ln); err != nil &&
				!errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
				m.logf("站点 %s 的 HTTP 服务结束: %v", name, err)
			}
		}()
	}
	return nil
}

// stopSiteLocked 关掉一个站点的新连接（不动正在处理的请求）。调用方需持有 m.mu。
func (m *Manager) stopSiteLocked(name string) {
	if sl, ok := m.sites[name]; ok {
		closeAll(sl.lns)
		delete(m.sites, name)
	}
	m.httpAddr = m.mainAddrLocked()
}

// mainAddrLocked 取主站点的地址（没有主站点就取任意一个在跑的），给日志与 State 用。
func (m *Manager) mainAddrLocked() string {
	c := m.cfg.Get()
	main := strings.ToLower(c.MainSite)
	if sl, ok := m.sites[main]; ok {
		return sl.addr
	}
	for _, sl := range m.sites {
		return sl.addr
	}
	return ""
}

// StartSite 在运行中启动一个站点（不写配置文件）。
//
// 和"把 enabled 改成 true 再保存"的区别：这个只在本次进程内生效，重启后
// 按配置文件走 —— 面板上的"临时启动"用它，正式开关应该改配置。
func (m *Manager) StartSite(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.cfg.Get()
	s, ok := c.SiteByName(name)
	if !ok {
		return fmt.Errorf("没有站点 %q", name)
	}
	key := strings.ToLower(s.Name)
	if _, running := m.sites[key]; running {
		return nil // 已经在跑
	}
	if err := m.startSiteLocked(key, s.Addr()); err != nil {
		m.siteErrs[key] = fmt.Sprintf("端口 %s 无法监听：%v", s.Addr(), err)
		return fmt.Errorf("站点 %s 的端口 %s 无法监听: %w", s.Name, s.Addr(), err)
	}
	delete(m.siteErrs, key)
	m.httpAddr = m.mainAddrLocked()
	return nil
}

// StopSite 在运行中停掉一个站点（不写配置文件，重启后按配置恢复）。
func (m *Manager) StopSite(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := strings.ToLower(strings.TrimSpace(name))
	if _, ok := m.sites[key]; !ok {
		return fmt.Errorf("站点 %q 没有在运行", name)
	}
	m.stopSiteLocked(key)
	return nil
}

// Sites 返回所有站点的运行状态（含配置里禁用/起不来的）。
func (m *Manager) Sites() []SiteState {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.cfg.Get()
	out := make([]SiteState, 0, len(c.Sites))
	for _, s := range c.Sites {
		key := strings.ToLower(s.Name)
		st := SiteState{Name: s.Name, Addr: s.Addr(), Error: m.siteErrs[key]}
		if sl, ok := m.sites[key]; ok {
			st.Running = true
			st.Addr = sl.addr
		}
		out = append(out, st)
	}
	return out
}

// State 返回实际生效的监听地址。
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return State{HTTPAddr: m.httpAddr, PGAddr: m.pgAddr, PGEnabled: m.pgAddr != ""}
}

// Close 关掉所有站点与 PG 监听（进程退出时用）。
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, sl := range m.sites {
		closeAll(sl.lns)
		delete(m.sites, name)
	}
	m.httpAddr = ""
	closeAll(m.pgLns)
	m.pgLns = nil
}

func closeAll(lns []net.Listener) {
	for _, ln := range lns {
		ln.Close()
	}
}

// ---------- 内部 ----------

// listenLoopback 在 addr 上监听；如果 addr 是本机回环地址，就把 IPv4 和
// IPv6 两个回环都占上。
//
// 为什么必须双栈：客户端（Navicat、psql -h localhost）会把 localhost 解析成
// ::1 先试。只监听 127.0.0.1 时，这次尝试会先失败再回落到 IPv4 —— 在 Windows
// 上要等约 2 秒。客户端每个操作都新开连接，于是「每个操作都慢 2~3 秒」，
// 而服务端日志里每条 SQL 都只有 1~5 毫秒，根本看不出问题。
func listenLoopback(addr string) ([]net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		// 端口写成纯数字之类，交给 net.Listen 自己报错
		ln, lerr := net.Listen("tcp", addr)
		if lerr != nil {
			return nil, lerr
		}
		return []net.Listener{ln}, nil
	}

	primary, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	lns := []net.Listener{primary}

	if !isLoopbackHost(host) {
		return lns, nil
	}

	// 补上另一族回环；失败不影响主监听（有些机器关了 IPv6）
	other := "::1"
	if strings.Contains(host, ":") {
		other = "127.0.0.1"
	}
	if second, serr := net.Listen("tcp", net.JoinHostPort(other, port)); serr == nil {
		lns = append(lns, second)
	}
	return lns, nil
}

// isLoopbackHost 判断监听地址是不是「本机回环」。
//
// 空主机（":8080" / "0.0.0.0"）表示所有网卡，Go 的 tcp 监听本身就是双栈的，
// 不需要也不应该再补一个。
func isLoopbackHost(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return strings.HasPrefix(host, "127.")
}

// rebindPG 关闭旧 PG listener 并在 addr 上重建；addr 为空表示关闭 PG 协议。
func (m *Manager) rebindPG(addr string) error {
	closeAll(m.pgLns)
	m.pgLns = nil
	m.pgAddr = ""
	if addr == "" {
		return nil
	}
	lns, err := listenLoopback(addr)
	if err != nil {
		return err
	}
	// 只包 PG，不包 HTTP：控制台自己每两秒轮询一次 /api/monitor，
	// 算进「数据库带宽」就成了一个恒定底噪。
	// 包在 listener 层 = 在 TLS 之外：加密连接记的是上线缆的字节数。
	for i := range lns {
		lns[i] = netio.Wrap(lns[i], &netio.PG)
	}
	srv := &pgwire.Server{
		DB:       m.db,
		DBs:      m.dbs,
		Addr:     addr,
		Logf:     m.logf,
		QueryLog: m.queryLog,
		// 连接上限是「并发数 + 排队上限」的推导值，用函数取：改这两个数字
		// 不需要重建 listener，但上限必须当场跟着变（和 AuthRequired 同理）。
		MaxConns: func() int { return m.cfg.Get().Performance.MaxConns() },
		// 认证开关走配置，改完立即生效（不需要重建 listener）
		AuthRequired: func() bool { return m.cfg.Get().Auth.RequirePassword },
		TLSCert:      m.tlsCert,
		AuthScram: func(user string) (string, bool) {
			c := m.cfg.Get()
			if !c.Auth.RequirePassword {
				return "", false
			}
			if c.Auth.User != "" && user != c.Auth.User {
				return "", false
			}
			return c.Auth.ScramVerifier, c.Auth.ScramVerifier != ""
		},
		AuthMD5: func(user string) (string, bool) {
			c := m.cfg.Get()
			if !c.Auth.RequirePassword {
				return "", false
			}
			if c.Auth.User != "" && user != c.Auth.User {
				return "", false
			}
			return c.Auth.PasswordMD5, c.Auth.PasswordMD5 != ""
		},
		AuthVerify: func(user, password string) bool {
			c := m.cfg.Get()
			if !c.Auth.RequirePassword {
				return true
			}
			if c.Auth.User != "" && user != c.Auth.User {
				return false
			}
			return config.VerifyPassword(c.Auth.PasswordHash, password)
		},
	}
	m.pgSrv, m.pgLns, m.pgAddr = srv, lns, addr
	for _, ln := range lns {
		ln := ln
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, net.ErrClosed) {
				m.logf("PostgreSQL 协议服务结束: %v", err)
			}
		}()
	}
	return nil
}

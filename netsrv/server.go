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
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"godb/config"
	"godb/db"
	"godb/netio"
	"godb/pgwire"
	"godb/site"
	"godb/tlsutil"
)

// State 是当前的监听状态（实际生效的地址，不是配置里写的期望值）。
type State struct {
	HTTPAddr  string `json:"httpAddr"`
	HTTPSAddr string `json:"httpsAddr,omitempty"`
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
	// HTTPSAddr/HTTPSRunning 是 HTTPS 端口的实际状态（没配就是空串/false）。
	// 两个 listener 彼此独立：HTTP 端口被占不影响 HTTPS 起来，反过来也一样。
	HTTPSAddr    string `json:"httpsAddr,omitempty"`
	HTTPSRunning bool   `json:"httpsRunning"`
	HTTPSError   string `json:"httpsError,omitempty"`
	Error        string `json:"error,omitempty"`
}

// siteListener 是一个站点正在跑的那套东西。
type siteListener struct {
	addr      string
	httpsAddr string
	srv       *http.Server
	lns       []net.Listener // HTTP（可能双栈回环）
	httpsLns  []net.Listener // HTTPS（同一套 handler）
	// sig 是"这套监听是按什么配置/证书起的"，变了就重绑。
	sig string
}

// Manager 持有所有站点的 HTTP listener 与一个 PG listener 的生命周期。
type Manager struct {
	cfg     *config.Store
	db      *db.DB      // 默认库（兜底）
	dbs     *db.Manager // 多库：PG 连接按 database 参数选库
	handler http.Handler
	// handlers 按站点名造 handler；为 nil 时所有站点共用 handler（单站点/测试）。
	handlers func(site string) http.Handler
	logf     func(format string, args ...interface{})
	queryLog io.Writer

	mu        sync.Mutex
	sites     map[string]*siteListener
	siteErrs  map[string]string // 站点名 → 最近一次 HTTP 监听失败原因
	httpsErrs map[string]string // 站点名 → 最近一次 HTTPS 监听失败原因（HTTP 不受影响）
	httpAddr  string            // 主站点 HTTP 地址（兼容旧字段与日志）
	httpsAddr string            // 主站点 HTTPS 地址（同样只给日志/状态用）
	pgSrv     *pgwire.Server
	pgLns     []net.Listener
	pgAddr    string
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
		sites:     map[string]*siteListener{},
		siteErrs:  map[string]string{},
		httpsErrs: map[string]string{},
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
		// 主站角色也算进指纹：主站 handler 带控制台+Host 分发，副站只有接口。
		// 切换主站后两个端口的 handler 要互换，光看地址/证书会发现"没变"而跳过重绑。
		sig := m.siteSig(s) + "|main=" + strconv.FormatBool(strings.EqualFold(name, c.MainSite))
		if cur, ok := m.sites[name]; ok {
			if cur.sig == sig {
				continue // 地址与证书都没变，什么都不用做
			}
			m.stopSiteLocked(name) // 端口/证书变了：先关旧的再开新的
		}
		httpErr, httpsErr := m.startSiteLocked(name, s, sig)
		if httpErr != nil {
			delete(m.sites, name)
			m.siteErrs[name] = fmt.Sprintf("端口 %s 无法监听：%v", s.Addr(), httpErr)
			errs = append(errs, fmt.Sprintf("站点 %s 的%s", name, m.siteErrs[name]))
			continue
		}
		delete(m.siteErrs, name)
		if httpsErr != nil {
			m.httpsErrs[name] = httpsErr.Error()
			errs = append(errs, fmt.Sprintf("站点 %s 的 HTTPS 没起来：%s", name, httpsErr))
		} else {
			delete(m.httpsErrs, name)
		}
	}
	m.httpAddr = m.mainAddrLocked()
	m.httpsAddr = m.mainHTTPSAddrLocked()
	if len(errs) > 0 {
		return &PartialError{Msgs: errs}
	}
	return nil
}

// siteSig 是"这套监听按什么起"的指纹：HTTP 地址、HTTPS 地址、证书来源与 SAN、
// 以及证书文件是否可读，都算进去。证书签发/上传/重建后 sig 变化 → 自动重绑，
// 不必让用户手动重启服务。
func (m *Manager) siteSig(s config.Site) string {
	parts := []string{s.Addr(), s.HTTPSAddr(), s.CertSource}
	parts = append(parts, s.Hosts...)
	if s.OnHTTPS() {
		paths := [][2]string{}
		if s.SNIOn() {
			// SNI 模式：把每个域名的证书与来源都算进指纹。
			for _, dc := range s.DomainCerts {
				parts = append(parts, "dc="+dc.Host+":"+dc.Source)
				cert, key, err := tlsutil.DomainPaths(m.dataDir(), s.Name, dc.Host)
				if err == nil {
					paths = append(paths, [2]string{cert, key})
				}
			}
		} else {
			cert, key, err := tlsutil.SitePaths(m.dataDir(), s.Name)
			if err == nil {
				paths = append(paths, [2]string{cert, key})
			}
		}
		for _, pair := range paths {
			for _, p := range pair {
				if st, err := os.Stat(p); err == nil {
					parts = append(parts, fmt.Sprintf("%s:%d:%d", p, st.Size(), st.ModTime().UnixNano()))
				} else {
					parts = append(parts, p+":missing")
				}
			}
		}
	}
	return strings.Join(parts, "|")
}

// dataDir 从配置文件路径推出数据目录（配置存储一定由 config.Load 创建）。
func (m *Manager) dataDir() string {
	if m.cfg == nil || m.cfg.Path() == "" {
		return ""
	}
	return filepath.Dir(m.cfg.Path())
}

// buildTLSConfig 为一个站点造 tls.Config。
//   - 老模式（DomainCerts 空）：整站一张证书，静态 Certificates。
//   - SNI 模式：每个域名一张，GetCertificate 按 ClientHello 的 ServerName 选；
//     没配/没匹配到就退回第一张能加载的（IP 直连、curl 不带 SNI 的情况）。
//     某张域名证书坏了只是那张选不到，不影响其它域名和 HTTP 端口（软失败）。
func (m *Manager) buildTLSConfig(s config.Site) (*tls.Config, error) {
	if !s.SNIOn() {
		cert, err := tlsutil.LoadSite(m.dataDir(), s.Name)
		if err != nil {
			return nil, err
		}
		return &tls.Config{Certificates: []tls.Certificate{*cert}, MinVersion: tls.VersionTLS12}, nil
	}
	certs := make(map[string]*tls.Certificate, len(s.DomainCerts))
	var first *tls.Certificate
	var loadErrs []string
	for _, dc := range s.DomainCerts {
		cert, err := tlsutil.LoadDomain(m.dataDir(), s.Name, dc.Host)
		if err != nil {
			loadErrs = append(loadErrs, err.Error())
			continue
		}
		certs[strings.ToLower(dc.Host)] = cert
		if first == nil {
			first = cert
		}
	}
	if first == nil {
		return nil, fmt.Errorf("SNI 证书都不可用：%s", strings.Join(loadErrs, "；"))
	}
	fallback := first
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if c, ok := certs[strings.ToLower(strings.TrimSpace(hello.ServerName))]; ok {
				return c, nil
			}
			return fallback, nil
		},
	}, nil
}

// startSiteLocked 起一个站点的 HTTP（+可选 HTTPS）监听。调用方需持有 m.mu。
//
// 返回两个错误：HTTP 失败是硬失败（站点整体没起来），HTTPS 失败是软失败 ——
// 证书还没签、私钥坏了不该让 HTTP 端口跟着一起关掉。
func (m *Manager) startSiteLocked(name string, s config.Site, sig string) (error, error) {
	lns, err := listenLoopback(s.Addr())
	if err != nil {
		return err, nil
	}
	h := m.handler
	if m.handlers != nil {
		h = m.handlers(name)
	}
	// 站点标记必须在**监听层**打上：启动页阶段还没有 Server，gate 只能靠
	// 请求上下文知道自己替哪个站点服务。
	h = site.With(name, h)
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	sl := &siteListener{addr: s.Addr(), httpsAddr: s.HTTPSAddr(), srv: srv, lns: lns, sig: sig}
	m.sites[name] = sl

	var httpsErr error
	if s.OnHTTPS() {
		cfg, err := m.buildTLSConfig(s)
		if err != nil {
			httpsErr = err
		} else {
			httpsLns, err := listenLoopback(s.HTTPSAddr())
			if err != nil {
				httpsErr = fmt.Errorf("HTTPS 端口 %s 无法监听：%w", s.HTTPSAddr(), err)
			} else {
				for i, ln := range httpsLns {
					httpsLns[i] = tls.NewListener(ln, cfg)
				}
				sl.httpsLns = httpsLns
				for _, ln := range httpsLns {
					ln := ln
					go func() {
						if err := srv.Serve(ln); err != nil &&
							!errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
							m.logf("站点 %s 的 HTTPS 服务结束: %v", name, err)
						}
					}()
				}
			}
		}
	}

	for _, ln := range lns {
		ln := ln
		go func() {
			if err := srv.Serve(ln); err != nil &&
				!errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
				m.logf("站点 %s 的 HTTP 服务结束: %v", name, err)
			}
		}()
	}
	return nil, httpsErr
}

// stopSiteLocked 关掉一个站点的新连接（不动正在处理的请求）。调用方需持有 m.mu。
func (m *Manager) stopSiteLocked(name string) {
	if sl, ok := m.sites[name]; ok {
		closeAll(sl.lns)
		closeAll(sl.httpsLns)
		delete(m.sites, name)
	}
	delete(m.httpsErrs, name)
	m.httpAddr = m.mainAddrLocked()
	m.httpsAddr = m.mainHTTPSAddrLocked()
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

// mainHTTPSAddrLocked 同上，但只取在跑的 HTTPS 端口（没开就是空串）。
func (m *Manager) mainHTTPSAddrLocked() string {
	c := m.cfg.Get()
	main := strings.ToLower(c.MainSite)
	if sl, ok := m.sites[main]; ok {
		return sl.httpsAddr
	}
	for _, sl := range m.sites {
		if sl.httpsAddr != "" {
			return sl.httpsAddr
		}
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
	sig := m.siteSig(s) + "|main=" + strconv.FormatBool(strings.EqualFold(key, c.MainSite))
	httpErr, httpsErr := m.startSiteLocked(key, s, sig)
	if httpErr != nil {
		m.siteErrs[key] = fmt.Sprintf("端口 %s 无法监听：%v", s.Addr(), httpErr)
		return fmt.Errorf("站点 %s 的端口 %s 无法监听: %w", s.Name, s.Addr(), httpErr)
	}
	delete(m.siteErrs, key)
	if httpsErr != nil {
		m.httpsErrs[key] = httpsErr.Error()
	}
	m.httpAddr = m.mainAddrLocked()
	m.httpsAddr = m.mainHTTPSAddrLocked()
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
		st := SiteState{
			Name: s.Name, Addr: s.Addr(), Error: m.siteErrs[key],
			HTTPSAddr: s.HTTPSAddr(), HTTPSError: m.httpsErrs[key],
		}
		if sl, ok := m.sites[key]; ok {
			st.Running = true
			st.Addr = sl.addr
			st.HTTPSAddr = sl.httpsAddr
			st.HTTPSRunning = sl.httpsAddr != "" && len(sl.httpsLns) > 0
		}
		out = append(out, st)
	}
	return out
}

// State 返回实际生效的监听地址。
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return State{HTTPAddr: m.httpAddr, HTTPSAddr: m.httpsAddr, PGAddr: m.pgAddr, PGEnabled: m.pgAddr != ""}
}

// Close 关掉所有站点与 PG 监听（进程退出时用）。
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, sl := range m.sites {
		closeAll(sl.lns)
		closeAll(sl.httpsLns)
		delete(m.sites, name)
	}
	m.httpAddr = ""
	m.httpsAddr = ""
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

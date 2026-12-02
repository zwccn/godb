package netsrv

import (
	"io"
	"net"
	"net/http"
	"strconv"
	"testing"

	"godb/config"
)

// 客户端把 localhost 解析成 ::1 时，如果只监听 127.0.0.1，Windows 上要等
// 约 2 秒才回落到 IPv4 —— Navicat 每个操作新开连接，于是处处慢 2~3 秒。
// 这里锁住「本机回环地址要同时占 IPv4 和 IPv6」这个行为。
func TestListenLoopbackCoversBothFamilies(t *testing.T) {
	// 拿一个空闲端口：先绑 127.0.0.1:0，读出端口后立刻释放，再交给被测函数
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("拿空闲端口失败: %v", err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	probe.Close()

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	lns, err := listenLoopback(addr)
	if err != nil {
		t.Fatalf("listenLoopback(%s): %v", addr, err)
	}
	defer closeAll(lns)

	if len(lns) < 2 {
		t.Skipf("这台机器没有 IPv6 回环，跳过（拿到 %d 个 listener）", len(lns))
	}

	// 两个族都要能连上：客户端先试 ::1 时必须直接成功，而不是等超时
	for _, target := range []string{"127.0.0.1", "::1"} {
		c, err := net.Dial("tcp", net.JoinHostPort(target, strconv.Itoa(port)))
		if err != nil {
			t.Fatalf("连 %s 失败: %v", target, err)
		}
		c.Close()
	}
}

// 通配地址（0.0.0.0 / 空主机）不该被当成回环再加一个 listener：
// Go 的 tcp 监听本身已经是双栈的，重复绑定会失败。
func TestListenLoopbackWildcardSingle(t *testing.T) {
	if isLoopbackHost("") || isLoopbackHost("0.0.0.0") || isLoopbackHost("192.168.1.5") {
		t.Fatal("通配/普通地址不该被判成回环")
	}
	for _, h := range []string{"127.0.0.1", "localhost", "::1", "127.0.0.2"} {
		if !isLoopbackHost(h) {
			t.Fatalf("%s 应该判成回环", h)
		}
	}
}

// 多站点：两个站点各起一个端口，互不影响；停掉一个另一个照常。
func TestSitesStartStop(t *testing.T) {
	dir := t.TempDir()
	seed := config.Default()
	// 测试不去抢 8080/8081：先要两个空闲端口，再写进配置。
	// 注意主站点的端口以 network.httpPort 为准（设置页/-http 动的就是它），
	// 所以这里两处都要设。
	mainPort, blogPort := freePort(t), freePort(t)
	seed.Network.HTTPPort = mainPort
	seed.Sites = []config.Site{
		{Name: "default", Port: mainPort},
		{Name: "blog", Port: blogPort},
	}
	seed.MainSite = "default"
	cfg, err := config.Load(dir, seed, nil)
	if err != nil {
		t.Fatal(err)
	}

	called := []string{}
	m := New(cfg, nil, nil, func(string, ...interface{}) {}, nil)
	m.SetHandlerFactory(func(site string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = append(called, site)
			w.Write([]byte(site))
		})
	})
	if err := m.StartHTTP(); err != nil {
		t.Fatalf("启动站点: %v", err)
	}
	defer m.Close()

	sites := m.Sites()
	if len(sites) != 2 || !sites[0].Running || !sites[1].Running {
		t.Fatalf("两个站点都该在跑：%+v", sites)
	}
	for _, st := range sites {
		body := httpGet(t, "http://"+st.Addr+"/x")
		if body != st.Name {
			t.Errorf("%s 返回 %q，期望站点自己的名字", st.Addr, body)
		}
	}

	// 停掉 blog：它的端口应该拒绝连接，default 不受影响
	cur := cfg.Get()
	blogConfig, ok := cur.SiteByName("blog")
	if !ok {
		t.Fatal("找不到 blog 站点配置")
	}
	if err := m.StopSite("blog"); err != nil {
		t.Fatalf("停站点: %v", err)
	}
	// 关 listener 只拒绝**新连接**：已经建立的 keep-alive 连接会照常结束
	// （这正是我们要的语义 —— 停站点不该掐断正在处理的请求）。
	// 所以先清掉连接池里的空闲连接，再验证新连接被拒。
	http.DefaultClient.CloseIdleConnections()
	if _, err := http.Get("http://" + blogConfig.Addr() + "/x"); err == nil {
		t.Error("停掉之后不该还能连上")
	}
	if body := httpGet(t, "http://"+m.Sites()[0].Addr+"/x"); body == "" {
		t.Error("默认站点不该受影响")
	}

	// 再启动回来
	if err := m.StartSite("blog"); err != nil {
		t.Fatalf("重新启动: %v", err)
	}
	if body := httpGet(t, "http://"+blogConfig.Addr()+"/x"); body != "blog" {
		t.Errorf("重启后 blog 返回 %q", body)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func httpGet(t *testing.T, u string) string {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

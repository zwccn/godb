// Package config 保存 godb 的运行时配置。
//
// 配置的**唯一来源**是数据目录下的 config.json：Web 设置页读写它，
// 命令行参数只在文件第一次生成时作为种子，之后不再参与 —— 这样就不会
// 出现「命令行改了却没生效」这种困惑（启动时会明确打印一行提示）。
//
// 例外：每站点能访问哪些库放在该站点目录下的 db.js（见 sitedb.go），
// 因为它属于站点的一部分，站点目录搬走/备份时该跟着走。加载时把老
// config.json 里的 dbs/defaultDB 迁进 db.js 后清空，两处不会同时生效。
//
// 不在配置里的东西：数据目录本身（必须在打开数据库之前确定）、
// 隔离级别与锁参数（改它们等价于换一套并发语义，属于启动期决定）。
package config

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 当前配置文件的版本号。将来字段语义变化时用它做迁移。
//
// v2：排队超时从 performance.waitTimeoutMs 挪到 timeouts.queueWaitSec，
// 并把锁等待超时也收进 timeouts（监控面板要能开关全部四个超时）。
//
// v3：等锁 / 排队的出厂默认从 3 秒改成「不限」（0）。监控面板上四个超时
// 现在出厂全是「不限」——它们都是「主动回滚或放弃用户请求」的保护，
// 默认打开等于替用户做决定。
//
// v4：缓冲池默认从 1024 页（8MB）提到 4096 页（32MB）。
//
// v5：控制台从 default 站点里拆出来，独占一个专用站点（console）；
// default 降为普通网站站点，端口从 18000 让到 18001。这样 18000 只服务
// 控制台，站点管理里的站点从 18001 起排，用户看到的 default 就是个网站。
const Version = 5

// Storage 控制 checkpoint（落盘）的触发策略。
//
// 注意这里配的是 **checkpoint 频率**，不是 fsync。提交时的 WAL fsync
// 永远是同步做的（组提交只是把并发事务的 fsync 合并），关掉它就等于
// 放弃「COMMIT 成功即持久」，所以不提供开关。
type Storage struct {
	// CheckpointCommits：每多少次提交触发一次，0 表示关闭这条。
	CheckpointCommits int `json:"checkpointCommits"`
	// CheckpointSeconds：每隔多少秒触发一次（有改动才真的写），0 表示关闭。
	CheckpointSeconds int `json:"checkpointSeconds"`
	// CheckpointWALMB：WAL 增长到多少 MB 触发，0 表示关闭。
	CheckpointWALMB int `json:"checkpointWalMB"`
	// BufferPoolPages 是**全库共享**的缓冲池页数（8KB/页，所有表加在一起）。
	//
	// 它决定「同时能有多少个热页留在内存里」：池子满了以后，最近没被
	// 碰过的页会被淘汰、对应的行从内存里放掉，下次访问再从页文件读回来。
	// 所以它约等于「能从磁盘省掉的页命中预算」，不是某一张表的配额 ——
	// 一张很大的表可以把整个池子占满。
	//
	// 0 表示用默认值（4096 页 = 32MB）。**改完要重启才生效**（缓冲池在
	// 表第一次打开时创建），不像落盘节奏那样能热改。
	BufferPoolPages int `json:"bufferPoolPages"`
}

// Network 控制两个监听端口。
//
// Remote 为 false 时绑定 127.0.0.1（只有本机能连），为 true 时绑定
// 0.0.0.0（其它计算机都能连）。默认都是 false。
type Network struct {
	HTTPPort   int  `json:"httpPort"`
	HTTPRemote bool `json:"httpRemote"`
	// ServerName 是所有 HTTP 站点（控制台 + 各网站）响应头里 Server 的值。
	// 出厂预填 SmartDev；Normalize 只给「老配置里没这个字段」补默认，
	// 不会覆盖显式清空 —— 清空（指向空串）就表示不写这个头。
	ServerName *string `json:"serverName,omitempty"`
	PGEnabled  bool    `json:"pgEnabled"`
	PGPort     int     `json:"pgPort"`
	PGRemote   bool    `json:"pgRemote"`

	// SSLEnabled 打开 PostgreSQL 协议的 TLS。证书留空时用数据目录里
	// 自签的那张（首次启动自动生成）。
	SSLEnabled  bool   `json:"sslEnabled"`
	SSLCertFile string `json:"sslCertFile,omitempty"`
	SSLKeyFile  string `json:"sslKeyFile,omitempty"`
}

// Auth 控制 PostgreSQL 协议的密码认证。
//
// 只保护 PG 协议：Web 控制台不登录（它是本机管理界面，且配置的写操作
// 本身也只接受来自 127.0.0.1 的请求）。
type Auth struct {
	RequirePassword bool   `json:"requirePassword"`
	User            string `json:"user"`
	// PasswordHash 是 PBKDF2 编码串，永不出现在任何 API 响应里。
	PasswordHash string `json:"passwordHash,omitempty"`
	// PasswordMD5 是 md5(md5(password+user))，供 md5 挑战应答使用（同样是秘密）。
	PasswordMD5 string `json:"passwordMd5,omitempty"`
	// ScramVerifier 是 SCRAM-SHA-256 的验证串（salt / StoredKey / ServerKey）。
	ScramVerifier string `json:"scramVerifier,omitempty"`
}

// Performance 控制执行并发。
type Performance struct {
	// MaxConcurrent：同时执行 SQL 的最大并发数，超出的排队等。
	// 0 表示不限制。防止大量并发大查询把内存吃光（godb 全内存驻留）。
	MaxConcurrent int `json:"maxConcurrent"`
	// MaxQueued：排队上限，超过就快速失败（背压）。
	// 0 = 不限排队（只靠 WaitTimeout 兜底）。
	MaxQueued int `json:"maxQueued"`

	// WaitTimeoutMs 已废弃（v2 起由 Timeouts.QueueWaitSec 承担）。
	// 保留字段只为读得懂 v1 的配置文件，Normalize 会把它搬走后清零。
	WaitTimeoutMs int `json:"waitTimeoutMs,omitempty"`

	// HighResTimer 用 CPU 的 TSC（时间戳计数器）计时，默认开。
	//
	// 为什么需要它：Windows 的 time.Now 走 QPC，在虚拟机里可能只有几百微秒的
	// 步进 —— 几十微秒的操作会读成 0，探测里「每一步花了多少」就成了一排 0。
	// TSC 的刻度是 0.5ns 级。
	//
	// 用指针是为了区分「配置文件里没这个字段」（= 开）和「明确关掉」。
	// 平台不支持、CPU 没有恒定 TSC、标定失败时一律自动降级回 time.Now，
	// 所以默认开着是安全的 —— 挂了也是慢一点，不是错。
	HighResTimer *bool `json:"highResTimer,omitempty"`
}

// HighResTimerOn 报告是否启用高精度计时（没配过 = 开）。
func (p Performance) HighResTimerOn() bool {
	return p.HighResTimer == nil || *p.HighResTimer
}

// MaxConns 是**推导值**，不是配置项：同时可建立的 TCP 连接数上限，
// 等于最大并发数 + 排队上限。
//
// 为什么它必须是推导出来的，而不是让用户单独填一个数字：
// 一个连接在同一时刻最多占用一个执行槽位（pgwire 的 c.loop 是「读一条、
// 执行一条」，客户端用 pipeline 连发也只能排队串行，实测两条慢查询耗时
// 是单条的 1.7 倍）。所以第 (并发数 + 排队上限 + 1) 个连接，连上来必然
// 既拿不到执行槽、又排不进队 —— 它只会立刻被 53300 拒掉，不如在 accept
// 之后就拒，省一个 goroutine 和两块 16KB 缓冲。
//
// 反过来，如果连接上限让用户单独填，就会出现「排队 10000、连接只有 100」
// 这种配法 —— 那 10000 里的一大截永远用不到，是一条死配置（以前正是如此：
// max_connections 对外报 100，而服务端其实完全不限）。
//
// 任何一个为 0（不限）就整体返回 0（不限）：既然允许无限排队，
// 就不该在连接层先卡住。
func (p Performance) MaxConns() int {
	if p.MaxConcurrent <= 0 || p.MaxQueued <= 0 {
		return 0
	}
	return p.MaxConcurrent + p.MaxQueued
}

// Bool 返回 v 的指针，给「可选布尔」字段用。
func Bool(v bool) *bool { return &v }

// Str 返回 v 的指针，给「可选字符串」字段用（当前只有 Network.ServerName）。
func Str(v string) *string { return &v }

// ServerHeader 返回要写进 HTTP Server 响应头的值；空串表示不写这个头。
// 指针nil（老配置缺字段）由 Normalize 补成 SmartDev，这里只做兜底。
func (n Network) ServerHeader() string {
	if n.ServerName == nil {
		return "SmartDev"
	}
	return strings.TrimSpace(*n.ServerName)
}

// Timeouts 是监控面板底部的四个超时保护。
//
// 全部 0 = 不限：不限制并发、不主动回滚，让用户看着面板上的时长分布
// 自己决定开哪一个、设多少。它们都是「保护」而不是「限制」，默认不开。
//
// 语义区分（这块最容易搞混）：
//   - SlowSQLSec：单条语句（整批）执行超过它就回滚所在事务。引擎没有语句级
//     中断点，所以是「跑完再回滚」，不打断正在消耗 CPU 的那条语句。
//   - SlowTxIdleSec：事务空闲（距最后一条 SQL）超过它就回滚 —— 兜住
//     「SQL 都快、但事务不提交」的情况，和 SlowSQLSec 不是一回事。
//   - LockWaitSec：等表锁的最长时间，超过则放弃整个事务。
//   - QueueWaitSec：排队等执行槽位的最长时间，超过则快速失败（背压）。
type Timeouts struct {
	SlowSQLSec    int `json:"slowSqlSec"`
	SlowTxIdleSec int `json:"slowTxIdleSec"`
	LockWaitSec   int `json:"lockWaitSec"`
	QueueWaitSec  int `json:"queueWaitSec"`
}

// Config 是完整的配置文件内容。
// JSFetch 是脚本出网（fetch）的配置。
//
// 默认**关闭**，和脚本本身的开关方向相反：
// 脚本默认是开的（本地写文件就能跑），出网默认必须是关的 ——
// 一个是往磁盘写，一个是往外伸手，风险不对等。
type JSFetch struct {
	// Enabled 控制脚本能不能出网。没配过 = 关。
	Enabled *bool `json:"enabled,omitempty"`

	// AllowHosts 是内网白名单：CIDR（`192.168.1.0/24`）、单个 IP
	// （`10.0.0.5`）或主机名（`api.internal`）。
	//
	// 默认情况下公网地址放行、内网地址一律拒 —— 这一条挡的是 SSRF：
	// 脚本能出网之后，`fetch("http://127.0.0.1:6432")` 就是在打自己的 PG 端口。
	// 真要打内网（公司里的接口、局域网设备），在这里显式列出。
	AllowHosts []string `json:"allowHosts,omitempty"`

	// MaxKB 是单次响应体上限（KB）。0 = 默认 1024（1MB）。
	MaxKB int `json:"maxKB,omitempty"`

	// TimeoutMs 是单次 fetch 的超时（毫秒）。0 = 默认 3000。
	// 它还会被脚本总超时兜一层：fetch 不可能跑得比整段脚本更久。
	TimeoutMs int `json:"timeoutMs,omitempty"`
}

// EnabledOn 报告脚本是否能出网（没配过 = 关）。
func (f JSFetch) EnabledOn() bool { return f.Enabled != nil && *f.Enabled }

// MaxBytes 返回响应体上限（字节）。
func (f JSFetch) MaxBytes() int64 {
	kb := f.MaxKB
	if kb <= 0 {
		kb = 1024
	}
	if kb > 8192 {
		kb = 8192 // 8MB 封顶：再大就不是"接口返回"，是"下文件"
	}
	return int64(kb) * 1024
}

// Timeout 返回单次 fetch 超时。
func (f JSFetch) Timeout() time.Duration {
	ms := f.TimeoutMs
	if ms <= 0 {
		ms = 3000
	}
	if ms > 60000 {
		ms = 60000
	}
	return time.Duration(ms) * time.Millisecond
}

// JSApp 是 gojs 脚本运行时（/app/*）的配置。
type JSApp struct {
	// Enabled 控制 /app/* 是否可用。
	//
	// 用可选布尔而不是 bool：老配置文件里没有这一段，JSON 解码得到的是 false，
	// 会让升级后的 /app/* 悄悄变成 404。nil 表示「没配过」，按开启处理 ——
	// 只有显式写 false 才关。
	Enabled *bool `json:"enabled,omitempty"`

	// TimeoutSec 是单次脚本执行的时间上限（秒）。
	//
	// 故意**不提供 0 = 不限**：脚本里的死循环会一直占着 CPU，配合表级 2PL
	// 还会把整张表锁死。上限 300 秒也是同理 —— 再大就等于没设。
	TimeoutSec int `json:"timeoutSec"`

	// Fetch 是出网配置（默认关）。
	Fetch JSFetch `json:"fetch,omitempty"`

	// CORS 是跨域配置（默认关）。
	CORS JSCORS `json:"cors,omitempty"`
}

// AI 是"AI 自动编程"的模型中继配置（OpenAI 兼容的 chat/completions 接口）。
//
// 默认关闭：BaseURL 或 Model 为空就认为没配，AI 接口返回 501。
// 只支持用户自带 API Key —— Key 存在配置里，回显时脱敏（见 web.aiView）。
// 配置唯一来源是 <data>/config.json，不从环境变量读。
type AI struct {
	BaseURL string `json:"baseUrl,omitempty"` // 如 https://api.openai.com/v1（末尾斜杠无所谓）
	APIKey  string `json:"apiKey,omitempty"`  // 明文存盘；回显脱敏，写时不回显老值
	Model   string `json:"model,omitempty"`   // 如 gpt-4o-mini / qwen-plus
	// TimeoutSec 是调用模型的超时（秒）。0 用默认值；上限 120，避免一次 AI 请求挂死。
	TimeoutSec int `json:"timeoutSec,omitempty"`
}

// Configured 表示 AI 是否已经可用（装了地址和模型）。
// Key 允许为空：本地模型/代理可能不需要 key。
func (a AI) Configured() bool {
	return strings.TrimSpace(a.BaseURL) != "" && strings.TrimSpace(a.Model) != ""
}

// Timeout 返回调用超时，带默认值和上限。
func (a AI) Timeout() time.Duration {
	sec := a.TimeoutSec
	if sec <= 0 {
		sec = 30
	}
	if sec > 120 {
		sec = 120
	}
	return time.Duration(sec) * time.Second
}

// JSCORS 是跨域配置。
//
// 默认关：开了之后任何网站的页面都能用访客浏览器打这些接口。本机开发时无所谓，
// 但同一个二进制可能被放到公网上 —— 和 fetch 一样，往外开口子必须是显式决定。
type JSCORS struct {
	// Enabled 控制是否回 CORS 头。没配过 = 关。
	Enabled *bool `json:"enabled,omitempty"`

	// Origins 是允许的来源（协议+主机+端口，如 `http://localhost:3000`）。
	// 留空表示允许任意来源 —— 方便本机联调，但等于"谁都能调"。
	Origins []string `json:"origins,omitempty"`

	// Credentials 允许跨域请求带上 cookie。
	//
	// 打开后响应头里 `Access-Control-Allow-Origin` 不能再是 `*`（浏览器规范），
	// 这里会回显请求里的 Origin。这一档风险最高：等于"任意网站都能以访客身份操作"。
	Credentials bool `json:"credentials,omitempty"`

	// MaxAgeSec 是预检结果的缓存秒数。0 = 默认 600。
	MaxAgeSec int `json:"maxAgeSec,omitempty"`
}

// EnabledOn 报告是否开启跨域（没配过 = 关）。
func (c JSCORS) EnabledOn() bool { return c.Enabled != nil && *c.Enabled }

// MaxAge 返回预检缓存秒数。
func (c JSCORS) MaxAge() int {
	n := c.MaxAgeSec
	if n <= 0 {
		n = 600
	}
	if n > 86400 {
		n = 86400 // 一天封顶：改了白名单要能尽快生效
	}
	return n
}

// EnabledOn 报告用户是否启用脚本运行时（没配过 = 开）。
func (j JSApp) EnabledOn() bool { return j.Enabled == nil || *j.Enabled }

// Timeout 返回单次执行的超时。未配置时给 5 秒。
func (j JSApp) Timeout() time.Duration {
	sec := j.TimeoutSec
	if sec <= 0 {
		sec = 5
	}
	return time.Duration(sec) * time.Second
}

type Config struct {
	Version     int         `json:"version"`
	Storage     Storage     `json:"storage"`
	Network     Network     `json:"network"`
	Auth        Auth        `json:"auth"`
	Performance Performance `json:"performance"`
	Timeouts    Timeouts    `json:"timeouts"`
	JS          JSApp       `json:"jsapp"`
	AI          AI          `json:"ai,omitempty"`

	// Sites 是 HTTP 站点：每个站点一个端口、一套脚本与静态资源、一组能访问的库。
	// 老配置里没有这一段，Normalize 会用 network 派生出单个 default 站点。
	Sites []Site `json:"sites,omitempty"`
	// MainSite 是控制台所在的站点（只有它挂 /api/*）。
	MainSite string `json:"mainSite,omitempty"`
}

// Default 返回出厂默认值。
func Default() Config {
	return Config{
		Version: Version,
		Storage: Storage{
			CheckpointCommits: 128,
			CheckpointSeconds: 60,
			CheckpointWALMB:   64,
			BufferPoolPages:   4096,
		},
		Network: Network{
			HTTPPort:   8080,
			HTTPRemote: false,
			ServerName: Str("SmartDev"),
			PGEnabled:  true,
			PGPort:     6432,
			PGRemote:   false,
		},
		Auth: Auth{
			RequirePassword: false,
			User:            "godb",
		},
		Performance: Performance{
			MaxConcurrent: 32,
			// 排队上限给到 1 万：这一层的作用是**削峰**，不是「防止有人排队」。
			// 256 在高并发入口（几百个客户端同时打）下等于没有缓冲 —— 稍微一抖就
			// 开始返 53300。真正防雪崩的是排队超时（Timeouts.QueueWaitSec）和
			// 「0 = 不限」两档，上限只负责挡住明显的异常流量。
			MaxQueued:    10000,
			HighResTimer: Bool(true),
		},
		JS: JSApp{
			Enabled:    Bool(true),
			TimeoutSec: 5,
			// 出网出厂关闭：要开是显式决定（设置页勾选），不是"忘关了"。
			Fetch: JSFetch{Enabled: Bool(false)},
		},
		Timeouts: Timeouts{
			// 四个超时出厂全部「不限」：它们都是「主动回滚别人事务」或
			// 「直接拒绝请求」的开关，出厂就打开容易误伤长事务、批量导入
			// 和首次建索引这类慢但是正常的操作。
			// 卡住的时候面板上能直接看到谁在等、等了多久，再按需开。
			SlowSQLSec:    0,
			SlowTxIdleSec: 0,
			// 等锁 / 排队也默认不限：死锁检测（等待图找环）仍然在跑，
			// 互相等待的环会立刻打散，不需要靠超时兜底。
			LockWaitSec:  0,
			QueueWaitSec: 0,
		},
	}
}

// HTTPAddr 返回 HTTP 监听地址。
func (n Network) HTTPAddr() string { return listenAddr(n.HTTPPort, n.HTTPRemote) }

// PGAddr 返回 PG 协议监听地址（未启用时为空串）。
func (n Network) PGAddr() string {
	if !n.PGEnabled {
		return ""
	}
	return listenAddr(n.PGPort, n.PGRemote)
}

func listenAddr(port int, remote bool) string {
	host := "127.0.0.1"
	if remote {
		host = "0.0.0.0"
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// Validate 检查配置是否可用。返回的错误会直接显示在设置页上。
func (c *Config) Validate() error {
	if c.Storage.CheckpointCommits < 0 {
		return fmt.Errorf("「每多少次提交落盘」不能为负数")
	}
	if c.Storage.CheckpointCommits > 1000000 {
		return fmt.Errorf("「每多少次提交落盘」不能超过 1000000")
	}
	if c.Storage.CheckpointSeconds < 0 || c.Storage.CheckpointSeconds > 86400 {
		return fmt.Errorf("「每隔多少秒落盘」必须在 0 到 86400 之间")
	}
	if c.Storage.CheckpointWALMB < 0 || c.Storage.CheckpointWALMB > 65536 {
		return fmt.Errorf("「WAL 超过多少 MB 落盘」必须在 0 到 65536 之间")
	}

	// 脚本超时：0 允许（Normalize 会补成 5），但不能为负，也不能大到等于没设。
	if c.JS.TimeoutSec < 0 || c.JS.TimeoutSec > 300 {
		return fmt.Errorf("「脚本执行超时」必须在 0 到 300 秒之间（0 = 用默认 5 秒）")
	}

	if c.Performance.MaxConcurrent < 0 || c.Performance.MaxConcurrent > 10000 {
		return fmt.Errorf("「最大并发数」必须在 0 到 10000 之间（0 = 不限）")
	}
	if c.Performance.MaxQueued < 0 || c.Performance.MaxQueued > 100000 {
		return fmt.Errorf("「排队上限」必须在 0 到 100000 之间（0 = 不限）")
	}
	// 四个超时：0 = 不限，上限 24 小时（再大的值等于没设，但不必禁止）。
	for _, f := range []struct {
		name string
		v    int
	}{
		{"慢 SQL 超时", c.Timeouts.SlowSQLSec},
		{"慢事务超时", c.Timeouts.SlowTxIdleSec},
		{"等锁超时", c.Timeouts.LockWaitSec},
		{"排队超时", c.Timeouts.QueueWaitSec},
	} {
		if f.v < 0 || f.v > 86400 {
			return fmt.Errorf("「%s」必须在 0 到 86400 秒之间（0 = 不限）", f.name)
		}
	}

	if err := checkPort("HTTP 端口", c.Network.HTTPPort); err != nil {
		return err
	}
	if err := c.validateSites(); err != nil {
		return err
	}
	if c.Network.PGEnabled {
		if err := checkPort("PostgreSQL 端口", c.Network.PGPort); err != nil {
			return err
		}
		if c.Network.PGPort == c.Network.HTTPPort {
			return fmt.Errorf("PostgreSQL 端口不能和 HTTP 端口相同（都是 %d）", c.Network.HTTPPort)
		}
	}

	// 远程控制台 = 把「执行任意 SQL」的能力放到局域网上。没有密码就等于没锁门，
	// 而以前的文案是「控制台本身不登录」，很多人会以为设了 PG 密码就都安全了。
	// 这条不允许绕过：要么本机用，要么先设密码。
	if c.Network.HTTPRemote && !c.Auth.RequirePassword {
		return fmt.Errorf("开启「控制台远程」前必须先设置控制台密码（否则局域网里任何人都能执行任意 SQL）")
	}

	c.Auth.User = strings.TrimSpace(c.Auth.User)
	if c.Auth.RequirePassword {
		if c.Auth.User == "" {
			return fmt.Errorf("启用密码认证时必须填写用户名")
		}
		if c.Auth.PasswordHash == "" {
			return fmt.Errorf("启用密码认证时必须设置密码")
		}
		if !LooksHashed(c.Auth.PasswordHash) {
			return fmt.Errorf("密码哈希格式不对，请通过设置页重新设置密码")
		}
	}
	c.Normalize()
	return nil
}

func checkPort(label string, p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("%s %d 不合法（必须在 1-65535 之间）", label, p)
	}
	return nil
}

// Normalize 补齐零值字段并去掉空白。
func (c *Config) Normalize() {
	// 脚本运行时：老配置文件里没有这一段，补成显式的「启用 + 5 秒」。
	//
	// 为什么要把 nil 写成 true 而不是留着 nil：nil 在 /api/config 的 JSON 里
	// 会被 omitempty 跳过，设置页拿不到这个字段，用户看配置文件也看不出
	// /app/* 到底开没开。显式化之后「文件里写了什么 = 实际在跑什么」。
	c.normalizeSites()
	// 老配置文件里没有 serverName（nil）：补成出厂默认 SmartDev，让升级后
	// 默认值和用户显式写进文件的行为一致。显式清空（指向空串）不覆盖 ——
	// 那是用户主动选择不写 Server 头。
	if c.Network.ServerName == nil {
		c.Network.ServerName = Str("SmartDev")
	}
	if c.JS.Enabled == nil {
		c.JS.Enabled = Bool(true)
	}
	if c.JS.TimeoutSec <= 0 {
		c.JS.TimeoutSec = 5
	}

	if c.Version <= 0 {
		c.Version = 1 // 没有版本号的都是 v1，走下面的迁移
	}
	if c.Version < 2 {
		// v1 → v2：把「旧版的实际行为」固化成显式配置，别让升级悄悄放宽保护。
		//
		// 1) 排队超时：v1 存在 performance.waitTimeoutMs，缺失时为 0；
		//    而旧代码在 <= 0 时会兜底 3 秒 —— 所以 0 要迁成 3，不是「不限」。
		if c.Timeouts.QueueWaitSec == 0 {
			sec := (c.Performance.WaitTimeoutMs + 500) / 1000
			if sec < 1 {
				sec = 3
			}
			c.Timeouts.QueueWaitSec = sec
		}
		// 2) 等锁超时：v1 里来自命令行 -lock-timeout，默认 3 秒。
		if c.Timeouts.LockWaitSec == 0 {
			c.Timeouts.LockWaitSec = 3
		}
		// 3) 并发上限：早期版本的配置文件里根本没有 performance 段，
		//    读出来是 0（= 不限）。这里补成出厂默认 32/256 ——
		//    「不限并发」不是当初的意图，只是字段还没被写进文件。
		if c.Performance.MaxConcurrent == 0 && c.Performance.MaxQueued == 0 {
			def := Default().Performance
			c.Performance = def
		}
		c.Performance.WaitTimeoutMs = 0
		c.Version = 2
	}
	if c.Version < 3 {
		// v2 → v3：等锁 / 排队的出厂默认从 3 秒改成「不限」。
		//
		// v2 的 Default() 会把 3 原样写进每一个配置文件，于是「没动过」和
		// 「手设 3 秒」在文件里长得一模一样。这里把恰好等于 3 的当成没动过
		// 迁成 0，其它值（2、5、30…）原样保留 —— 那是用户真的选了。
		//
		// 想恢复 3 秒：到监控面板底部把数字填回去即可，会写进 config.json。
		if c.Timeouts.LockWaitSec == 3 {
			c.Timeouts.LockWaitSec = 0
		}
		if c.Timeouts.QueueWaitSec == 3 {
			c.Timeouts.QueueWaitSec = 0
		}
		c.Version = 3
	}
	if c.Version < 4 {
		// v3 → v4：缓冲池默认从 1024 页（8MB）提到 4096 页（32MB）。
		//
		// 和 v3 一样的问题：v3 的 Default() 把 1024 写进了每个配置文件，
		// 「没动过」和「特意设成 8MB」在文件里看不出区别。恰好等于 1024
		// 的当没动过迁到新默认，其它值（含 0 = 用默认）原样保留。
		// 只影响下次启动 —— 缓冲池在表第一次打开时创建，不热改。
		if c.Storage.BufferPoolPages == 1024 {
			c.Storage.BufferPoolPages = 4096
		}
		c.Version = 4
	}
	if c.Version < 5 {
		// v4 → v5：把控制台从 default 站点里拆出来，让两个身份各占一个端口。
		//
		// 老配置里 default 身兼两职：它既是网站站点，又是控制台（/ 是控制台
		// 首页，网站静态只能挂在 /wwwroot/ 下）。用户在站点管理里点"打开"
		// 看到的还是控制台，跟标注的 wwwroot/index.html 对不上，很困惑。
		//
		// 现在控制台独占一个专用站点 console（跟 network.httpPort 走，前端
		// 站点管理里不显示它），default 降级成普通网站站点，端口让到 18001
		// —— 它的 / 直接就是网站首页，"打开站点"看到的就是网站内容。
		//
		// 和 v3/v4 一样只认"看起来没动过"的形状：单站点、mainSite=default、
		// 主站端口是 18000。已经加过站点或改过端口的，一行都不碰。
		if len(c.Sites) == 1 &&
			strings.EqualFold(c.MainSite, DefaultSiteName) &&
			c.Network.HTTPPort == 18000 && c.Sites[0].Port == 18000 {
			old := c.Sites[0]
			// console 接手 18000、HTTPS 端口和通用域名：Host 分流与证书 SAN
			// 都要跟着控制台走。mainSite 必须指到它 —— normalizeSites 会把
			// 主站端口覆盖成 network 的，降级后 default 自己带的 18001 才会
			// 被保留。
			// HTTPS 不跟着搬：证书文件名按站点名走（tls/sites/<name>.crt），
			// console 是新名字，没有它的证书，继承 httpsPort 会让启动时
			// 证书加载失败、整个服务起不来。想给控制台上 HTTPS 的话，
			// 在站点管理里单独开一次，会自动签发 console 的证书。
			// Hosts 要跟着控制台（Host 分流与证书 SAN 都归它）；同一个域名
			// 不能配到两个站点，所以 default 的交出去。
			console := Site{
				Name:    ConsoleSiteName,
				Port:    c.Network.HTTPPort,
				Remote:  c.Network.HTTPRemote,
				Hosts:   append([]string(nil), old.Hosts...), // 复制，别和老切片共底
				Enabled: Bool(true),
			}
			c.Sites[0].Port = 18001
			c.Sites[0].HTTPSPort = 0
			c.Sites[0].CertSource = ""
			c.Sites[0].Hosts = nil
			c.Sites = append(c.Sites, console)
			c.MainSite = ConsoleSiteName
		}
		c.Version = 5
	}
	c.Auth.User = strings.TrimSpace(c.Auth.User)
	// 老配置文件里没有这个字段（nil）：补成「开」。不能补成 false ——
	// 那会让升级后的用户悄悄丢掉高精度计时，还以为是新功能坏了。
	if c.Performance.HighResTimer == nil {
		c.Performance.HighResTimer = Bool(true)
	}
}

// StorageWarnings 返回「能跑但可能不是你想要的」提示。
func (c *Config) StorageWarnings() []string {
	var out []string
	if c.Storage.CheckpointCommits == 0 && c.Storage.CheckpointSeconds == 0 && c.Storage.CheckpointWALMB == 0 {
		out = append(out, "三条落盘条件全部关闭：只有执行 CHECKPOINT 或正常退出时才会写快照，WAL 会一直增长。")
	}
	if c.Storage.CheckpointSeconds > 0 && c.Storage.CheckpointSeconds < 5 {
		out = append(out, "落盘间隔短于 5 秒时，checkpoint 会频繁重写有改动的表。")
	}
	return out
}

// Seed 用启动参数构造「第一次生成配置文件」时使用的初始值。
//
// httpAddr / pgAddr 是命令行传进来的 host:port，仅用于推导初始端口与
// 远程开关；文件存在之后它们就被忽略。
func Seed(httpAddr, pgAddr string, lockWaitSec int) Config {
	c := Default()
	if lockWaitSec >= 0 {
		c.Timeouts.LockWaitSec = lockWaitSec
	}
	if p, remote, ok := parseAddr(httpAddr); ok {
		c.Network.HTTPPort, c.Network.HTTPRemote = p, remote
	}
	if strings.TrimSpace(pgAddr) == "" {
		c.Network.PGEnabled = false
	} else if p, remote, ok := parseAddr(pgAddr); ok {
		c.Network.PGPort, c.Network.PGRemote = p, remote
	}
	return c
}

// parseAddr 把 "127.0.0.1:8080" / ":8080" / "0.0.0.0:8080" 拆成端口与远程开关。
func parseAddr(addr string) (port int, remote bool, ok bool) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return 0, false, false
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, false, false
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return 0, false, false
	}
	host, _, _ := net.SplitHostPort(addr)
	switch host {
	case "", "127.0.0.1", "localhost", "::1", "[::1]":
		return p, false, true
	default:
		return p, true, true
	}
}

// SortedKeys 供测试与诊断使用。
func SortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

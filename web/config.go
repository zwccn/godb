package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"godb/config"
	"godb/db"
	"godb/hrtime"
	"godb/netsrv"
	"godb/storage"
	"godb/syscat"
)

// authView 是给前端看的认证状态：只有「有没有密码」，没有密码本身，
// 也没有哈希。前端无法读回密码，只能重设。
type authView struct {
	RequirePassword bool   `json:"requirePassword"`
	User            string `json:"user"`
	HasPassword     bool   `json:"hasPassword"`
}

// aiView 是给前端看的 AI 配置：API Key 不回显明文，只给"有没有"和末四位，
// 免得设置页把密钥透出去。前端留空表示"不修改"。
type aiView struct {
	BaseURL    string `json:"baseUrl"`
	Model      string `json:"model"`
	TimeoutSec int    `json:"timeoutSec"`
	HasKey     bool   `json:"hasKey"`
	KeyTail    string `json:"keyTail"`
	Configured bool   `json:"configured"`
}

// aiReq 是保存请求里的 AI 段。apiKey 留空且 !ClearKey = 沿用旧 key；
// ClearKey=true 才显式清空（前端没有"删 key"的其他办法）。
type aiReq struct {
	BaseURL   string `json:"baseUrl"`
	APIKey    string `json:"apiKey"`
	Model     string `json:"model"`
	TimeoutSec int   `json:"timeoutSec"`
	ClearKey  bool   `json:"clearKey"`
}

func toAIView(a config.AI) aiView {
	tail := ""
	if len(a.APIKey) > 4 {
		tail = a.APIKey[len(a.APIKey)-4:]
	}
	return aiView{
		BaseURL:    a.BaseURL,
		Model:      a.Model,
		TimeoutSec: a.TimeoutSec,
		HasKey:     a.APIKey != "",
		KeyTail:    tail,
		Configured: a.Configured(),
	}
}

// checkpointView 是落盘状态的展示视图。
type checkpointView struct {
	Commits      int    `json:"commits"`
	Seconds      int    `json:"seconds"`
	WALMB        int    `json:"walMB"`
	CommitsSince int64  `json:"commitsSince"`
	Runs         int64  `json:"runs"`
	LastAt       string `json:"lastAt"`
	SecondsAgo   int64  `json:"secondsAgo"`
	WALBytes     int64  `json:"walBytes"`
	// BytesWritten 是上一次落盘实际写入的字节数，BytesTotal 是本进程累计写入。
	// 两者对比 dataBytes（文件总大小）能看出「改一行重写整表」到底放大了多少。
	BytesWritten int64 `json:"bytesWritten"`
	BytesTotal   int64 `json:"bytesTotal"`
}

type runtimeView struct {
	HTTPAddr   string         `json:"httpAddr"`
	PGAddr     string         `json:"pgAddr"`
	PGEnabled  bool           `json:"pgEnabled"`
	ClientIP   string         `json:"clientIp"`
	CanEdit    bool           `json:"canEdit"`
	Checkpoint checkpointView `json:"checkpoint"`
	Databases  int            `json:"databases"`
	Tables     int            `json:"tables"`
	Rows       int            `json:"rows"`
	Loaded     int            `json:"loaded"`
	DataBytes  int64          `json:"dataBytes"`
	WALBytes   int64          `json:"walBytes"`
	WALSyncs   int64          `json:"walSyncs"`

	// MaxConns 是推导出来的连接上限（并发 + 排队），只读。
	// 它不是一个配置项 —— 前端只拿来显示，让人知道「排队上限」
	// 在这台机器上到底有多少个槽真的能用。
	MaxConns int `json:"maxConns"`
}

type configResp struct {
	Path        string             `json:"path"`
	Storage     config.Storage     `json:"storage"`
	Network     config.Network     `json:"network"`
	Auth        authView           `json:"auth"`
	Performance config.Performance `json:"performance"`
	Timeouts    config.Timeouts    `json:"timeouts"`
	JS          config.JSApp      `json:"jsapp"`
	AI          aiView             `json:"ai"`
	Runtime     runtimeView        `json:"runtime"`
	Warnings    []string           `json:"warnings"`
	// Timer 是计时源的实际状态：开关写着「开」不代表真的在用 TSC ——
	// 平台不支持、CPU 没有恒定 TSC、标定还没跑完，都是「开但没生效」。
	// 设置页要如实显示，否则用户以为开了就变准了。
	Timer hrtime.Status `json:"timer"`
	// Sites 是站点配置（存盘的那份），MainSite 是控制台所在的站点。
	Sites    []config.Site `json:"sites"`
	MainSite string        `json:"mainSite"`
	// SiteStates 是每个站点"实际在不在跑"，和 Sites 按名字对应。
	// 配置里 enabled=true 不代表起来了（端口可能被占），设置页要如实显示。
	SiteStates []siteView `json:"siteStates"`
	// SiteWarning 是"配置存下来了，但有的站点没起来"的说明（空表示都正常）。
	SiteWarning string `json:"siteWarning,omitempty"`
}

// configReq 是保存请求。密码单独用明文传入（不回显），
// ClearPassword 用来显式清掉已有密码。
type configReq struct {
	Storage     config.Storage     `json:"storage"`
	Network     config.Network     `json:"network"`
	Performance config.Performance `json:"performance"`
	Timeouts    config.Timeouts    `json:"timeouts"`
	JS          config.JSApp      `json:"jsapp"`
	// AI 用指针：nil = 这次不改（老前端没这个字段），非 nil = 整段替换。
	// apiKey 留空表示"沿用旧 key"（前端不回显 key，留空不能当成清空）。
	AI          *aiReq `json:"ai"`
	Auth        struct {
		RequirePassword bool   `json:"requirePassword"`
		User            string `json:"user"`
		Password        string `json:"password"`
		ClearPassword   bool   `json:"clearPassword"`
	} `json:"auth"`
	// Sites 是整份站点表（整体替换，不是增量）。缺省（nil）表示"这次不改站点"，
	// 因为老版本前端根本不知道这个字段 —— 传空数组才是"把站点删光"。
	Sites    []config.Site `json:"sites"`
	MainSite string        `json:"mainSite"`
}

// handleConfig 提供设置页的读写接口。
//
// 写操作只接受来自本机的请求：Web 控制台本身不登录，如果放开远程写，
// 任何能访问控制台的人都可以把 PG 密码关掉。
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if s.Config == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "当前实例没有启用配置文件（用 godb.exe 启动才会有）",
		})
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.configView(r))
	case http.MethodPost:
		s.saveConfig(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// saveConfig 保存 + 热应用配置。
//
// 顺序：校验 → 写文件 → 应用监听 → 应用落盘策略。
// 监听应用失败时把文件回滚成旧配置，保证「页面报错 = 什么都没变」。
func (s *Server) saveConfig(w http.ResponseWriter, r *http.Request) {
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": config.ErrReadOnly.Error()})
		return
	}
	var req configReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法解析请求体"})
		return
	}

	cur := s.Config.Get()
	next := cur
	// 站点：整份替换。nil（老前端没这个字段）表示不动，空数组才是"删光"。
	if req.Sites != nil {
		next.Sites = req.Sites
	}
	if m := strings.TrimSpace(req.MainSite); m != "" {
		next.MainSite = m
	}
	next.Storage = req.Storage
	next.Network = req.Network
	next.Performance = req.Performance
	next.Timeouts = req.Timeouts
	next.JS = req.JS
	// AI：整段替换，但 key 单独处理 —— 前端不回显，留空就是沿用旧值。
	if req.AI != nil {
		next.AI.BaseURL = strings.TrimRight(strings.TrimSpace(req.AI.BaseURL), "/")
		next.AI.Model = strings.TrimSpace(req.AI.Model)
		next.AI.TimeoutSec = req.AI.TimeoutSec
		if req.AI.ClearKey {
			next.AI.APIKey = ""
		} else if k := strings.TrimSpace(req.AI.APIKey); k != "" {
			next.AI.APIKey = k
		}
	}
	// 缓冲池页数：0 = 用默认值，负数没意义，上限给个「别把内存吃光」的边界。
	// 注意它**不是热配置**（缓冲池在表第一次打开时创建），改完要重启。
	if next.Storage.BufferPoolPages < 0 {
		next.Storage.BufferPoolPages = 0
	}
	if next.Storage.BufferPoolPages > 1048576 {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "缓冲池页数（全库共享）最多 1048576 页（8GB）",
		})
		return
	}
	next.Auth.RequirePassword = req.Auth.RequirePassword
	next.Auth.User = req.Auth.User
	if req.Auth.ClearPassword {
		next.Auth.PasswordHash = ""
		next.Auth.PasswordMD5 = ""
		next.Auth.ScramVerifier = ""
	}
	if pw := req.Auth.Password; pw != "" {
		h, err := config.HashPassword(pw)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法生成密码哈希: " + err.Error()})
			return
		}
		next.Auth.PasswordHash = h
		// md5 与 SCRAM 的客户端认证需要各自的派生值，改密码时一起重算。
		// 都从同一个明文算出，任何一项失败都当作设置失败。
		user := next.Auth.User
		if user == "" {
			user = "godb"
		}
		next.Auth.PasswordMD5 = config.MD5Verifier(user, pw)
		sv, err := config.ScramVerifier(pw)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "无法生成 SCRAM 验证串: " + err.Error()})
			return
		}
		next.Auth.ScramVerifier = sv
	}
	// 先归一化再校验：新站点的 dbs/enabled 缺省值、主站点的端口都在这步补齐。
	// 顺序反了会拿"还没填默认值的站点"去过校验（主站点端口是 0 就会被拒）。
	next.Normalize()
	if err := next.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	saved, err := s.Config.Save(next)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	// 监听是唯一可能失败的一步（端口被占、权限不足），失败要整体回滚。
	//
	// 但"某个副站点没起来"不算整次失败：控制台还在主站点上，为了一个 8081
	// 被占就把 8080 的改动一起回滚，只会让人更懵。那种情况按部分成功返回，
	// 把失败原因放进 warning 里让页面显示。
	warn := ""
	if s.Net != nil {
		if err := s.Net.Apply(saved.Network); err != nil {
			var pe *netsrv.PartialError
			if errors.As(err, &pe) {
				warn = pe.Error()
			} else {
				if _, err2 := s.Config.Save(cur); err2 != nil {
					s.lastRollbackErr = err2.Error()
				}
				_ = s.Net.Apply(cur.Network)
				writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
		}
	}
	// 新站点的目录顺手建好：配了站点却因为"没有 web/<名字>/"而 404 是最容易
	// 让人以为功能坏掉的一种空目录。已存在的目录什么都不做。
	for _, site := range saved.Sites {
		if err := s.ensureSiteDirs(site.Name); err != nil {
			log.Printf("准备站点 %s 的目录失败: %v", site.Name, err)
		}
	}

	// 计时源是热配置：立刻按新开关切换（标定在后台跑，不阻塞这个请求）。
	hrtime.SetEnabled(saved.Performance.HighResTimerOn())
	s.DB.Store.SetCheckpointPolicy(toPolicy(saved.Storage))
	s.DB.SetMaxConcurrent(saved.Performance.MaxConcurrent, saved.Performance.MaxQueued, 0)
	// pg_settings 的 max_connections 跟着变：它是「并发 + 排队」的推导值，
	// 改完配置不重建 listener 也要立刻生效（客户端可能马上就来读）。
	syscat.SetMaxConns(saved.Performance.MaxConns())
	s.DB.SetTimeouts(db.TimeoutStatus{
		SlowSQLSec:    saved.Timeouts.SlowSQLSec,
		SlowTxIdleSec: saved.Timeouts.SlowTxIdleSec,
		LockWaitSec:   saved.Timeouts.LockWaitSec,
		QueueWaitSec:  saved.Timeouts.QueueWaitSec,
	})
	resp := s.configView(r)
	resp.SiteWarning = warn
	writeJSON(w, http.StatusOK, resp)
}

// configView 组装「配置 + 实际运行状态」。
func (s *Server) configView(r *http.Request) configResp {
	c := s.Config.Get()
	resp := configResp{
		Path:        s.Config.Path(),
		Storage:     c.Storage,
		Network:     c.Network,
		Performance: c.Performance,
		Timeouts:    c.Timeouts,
		JS:          c.JS,
		AI:          toAIView(c.AI),
		Auth: authView{
			RequirePassword: c.Auth.RequirePassword,
			User:            c.Auth.User,
			HasPassword:     c.Auth.PasswordHash != "",
		},
		Warnings: nonNil(c.StorageWarnings()),
	}

	// 单元测试里可能没有监听管理器，这时用配置里的期望值兜底。
	st := netsrv.State{HTTPAddr: c.Network.HTTPAddr(), PGAddr: c.Network.PGAddr(), PGEnabled: c.Network.PGEnabled}
	if s.Net != nil {
		st = s.Net.State()
	}
	resp.Timer = hrtime.StatusOf()
	// 站点：配置 + 实际运行状态（enabled 写了 true 也可能因为端口被占没起来）
	resp.Sites = c.Sites
	resp.MainSite = c.MainSite
	if s.Net != nil {
		resp.SiteStates = s.siteStatesView()
	}
	resp.Runtime = runtimeView{
		HTTPAddr:  st.HTTPAddr,
		PGAddr:    st.PGAddr,
		PGEnabled: st.PGEnabled,
		ClientIP:  clientIP(r),
		CanEdit:   isLocalRequest(r),
		MaxConns:  c.Performance.MaxConns(),
	}

	cp := s.DB.Store.CheckpointStatsNow()
	resp.Runtime.Checkpoint = checkpointView{
		Commits:      cp.Policy.Commits,
		Seconds:      cp.Policy.Seconds,
		WALMB:        int(cp.Policy.WALBytes / (1 << 20)),
		CommitsSince: cp.CommitsSince,
		Runs:         cp.Runs,
		WALBytes:     cp.WALBytes,
	}
	if !cp.LastAt.IsZero() {
		resp.Runtime.Checkpoint.LastAt = cp.LastAt.Format("2006-01-02 15:04:05")
		resp.Runtime.Checkpoint.SecondsAgo = int64(time.Since(cp.LastAt).Seconds())
	}

	// 多库：表数/行数/占用按**所有库**合计，只显示默认库会让人以为数据丢了
	info := s.DB.Store.Info()
	resp.Runtime.Loaded = info.Loaded
	if s.DBs != nil {
		st := s.DBs.Stats()
		resp.Runtime.Databases = st.Databases
		resp.Runtime.Tables = st.Tables
		resp.Runtime.Rows = st.Rows
		resp.Runtime.DataBytes = st.Bytes
		resp.Runtime.WALBytes = st.WALBytes
	} else {
		resp.Runtime.Databases = 1
		resp.Runtime.Tables = info.Tables
		resp.Runtime.Rows = info.Rows
		resp.Runtime.DataBytes = info.Bytes
		resp.Runtime.WALBytes = info.WALBytes
	}
	resp.Runtime.Checkpoint.BytesWritten = info.Written
	resp.Runtime.Checkpoint.BytesTotal = info.WrittenTotal
	resp.Runtime.WALSyncs = info.WALSyncs
	return resp
}

// nonNil 让空切片序列化成 [] 而不是 null，前端就不用额外判空。
func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func toPolicy(s config.Storage) storage.CheckpointPolicy {
	return storage.CheckpointPolicy{
		Commits:  s.CheckpointCommits,
		Seconds:  s.CheckpointSeconds,
		WALBytes: int64(s.CheckpointWALMB) << 20,
	}
}

// clientIP 取出对端 IP（去掉端口）。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// isLocalRequest 判断请求是否来自本机回环地址。
func isLocalRequest(r *http.Request) bool {
	ip := net.ParseIP(clientIP(r))
	return ip != nil && ip.IsLoopback()
}

// DescribeNetwork 给启动日志用的一句话说明。
func DescribeNetwork(c config.Network) string {
	var b strings.Builder
	fmt.Fprintf(&b, "控制台 %s", c.HTTPAddr())
	if c.PGAddr() == "" {
		b.WriteString("；PG 协议未启用")
	} else {
		fmt.Fprintf(&b, "；PG 协议 %s", c.PGAddr())
	}
	return b.String()
}

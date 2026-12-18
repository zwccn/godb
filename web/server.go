package web

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"godb/config"
	"godb/db"
	"godb/exec"
	"godb/hrtime"
	"godb/lock"
	"godb/netsrv"
	"godb/sql"
	"godb/storage"
)

// Server 提供 HTTP API 与内嵌前端。
type Server struct {
	// DB 是默认库（配置页、落盘统计这类全局东西用它）。
	// DBs 非空时，业务请求按 cookie godb_db 选库。
	DB  *db.DB
	DBs *db.Manager

	// routeCORS 缓存 <data>/web/cors.json 的解析结果（路由级跨域）。
	routeCORS *routeCORSCache

	// staticCache 缓存静态文件的路径安全校验（EvalSymlinks 在 Windows 上很贵）。
	// 零值可用（惰性初始化），手搓的 &Server{} 测试实例也能直接跑。
	staticCache staticPathCache

	// staticBodies 缓存小静态文件的内容（<64KB），命中后连 os.Open 都省掉。
	// 用 size/modtime + TTL 失效，和 staticCache 同一套判定；零值可用。
	staticBodies staticBodyCache

	// Config 与 Net 只在「带配置文件启动」时非 nil；
	// 单元测试里直接 New(d) 即可，设置页会返回 501。
	Config *config.Store
	Net    *netsrv.Manager

	// lastRollbackErr 记录配置回滚失败（正常情况下永远是空）。
	lastRollbackErr string

	// bench 是数据库基准的运行器，同一时刻只跑一个。
	bench benchRunner
	// siteBench 是 HTTP 站点压测的运行器，与数据库基准互不干扰。
	siteBench siteBenchRunner

	// held 登记控制台显式"保持事务"的会话（前端 header 带 X-Godb-Keep: 1）。
	// 默认请求一律一次性会话，用完即弃；只有这里是跨请求复用的例外。
	held heldRegistry
}

// New 创建服务器。
func New(d *db.DB) *Server { return &Server{DB: d, routeCORS: &routeCORSCache{}} }

// WithConfig 挂上配置存储与监听管理器，启用设置页。
func (s *Server) WithConfig(cfg *config.Store, net *netsrv.Manager) *Server {
	s.Config = cfg
	s.Net = net
	return s
}

type apiError struct {
	Message    string `json:"message"`
	Line       int    `json:"line,omitempty"`
	Col        int    `json:"col,omitempty"`
	Stmt       int    `json:"stmt"`
	Kind       string `json:"kind,omitempty"`       // lock_timeout | deadlock | sql
	RolledBack bool   `json:"rolledBack,omitempty"` // 事务是否已因锁冲突自动回滚
}

type queryResp struct {
	Results     []*exec.Result `json:"results"`
	Error       *apiError      `json:"error,omitempty"`
	Tx          db.TxState     `json:"tx"`
	ElapsedNs   int64          `json:"elapsedNs"`
	ClockGranNs int64          `json:"clockGranNs"`
	Statements  int            `json:"statements"`
	// Notice 是一次性会话上未提交事务被自动回滚时的提示，不是错误。
	Notice string `json:"notice,omitempty"`
}

type schemaResp struct {
	Tables      []db.TableInfo `json:"tables"`
	Tx          db.TxState     `json:"tx"`
	ClockGranNs int64          `json:"clockGranNs"`
	// DB 是当前库名（AI 面板拼上下文要用，知道生成的是哪个库的脚本）。空=默认库。
	DB string `json:"db,omitempty"`
}

// noStoreAssets 给前端资源加 no-store。
//
// 这是个把 web/assets 用 go:embed 打进二进制的单页应用：改前端必须重新编译 + 重启，
// 而浏览器缓存住旧的 app.js 会表现成「改了没生效」，排查起来极费时间（本地服务，
// 几十 KB 的东西重复下载没有代价，不值得省）。
func noStoreAssets(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/" || strings.HasSuffix(p, ".html") || strings.HasSuffix(p, ".js") ||
			strings.HasSuffix(p, ".css") {
			w.Header().Set("Cache-Control", "no-store, must-revalidate")
		}
		h.ServeHTTP(w, r)
	})
}

// Routes 注册所有路由。
// Routes 是**主站点**的路由（控制台 + /app + /wwwroot）。
//
// 保留这个名字是因为测试和单站点部署都在用它；多站点时用 HandlerForSite。
func (s *Server) Routes() *http.ServeMux { return s.mainRoutes() }

// mainRoutes 是主站点：控制台、全部 /api、/app、/wwwroot 都在这里。
func (s *Server) mainRoutes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/", noStoreAssets(http.FileServer(http.FS(Assets()))))
	// JS 应用：/app/* 执行数据目录 web/ 下的脚本。
	// 注册两个是因为 ServeMux 的 "/app/" 只管子树，精确的 "/app" 要单独挂；
	// 前缀比 "/" 长，所以不会被静态资源兜底吃掉。
	mux.HandleFunc("/app/", s.handleJSApp)
	mux.HandleFunc("/app", s.handleJSApp)
	// 静态文件：/wwwroot/* → <数据目录>/wwwroot/*。
	// 同样要注册两条，" /wwwroot" 本身落到目录 → index.html。
	mux.HandleFunc("/wwwroot/", s.handleStatic)
	mux.HandleFunc("/wwwroot", s.handleStatic)

	mux.HandleFunc("/api/query", s.handleQuery)
	mux.HandleFunc("/api/schema", s.handleSchema)
	mux.HandleFunc("/api/diagram", s.handleDiagram)

	// 模型：独立于库（存在数据根目录的 models/ 下），所以不按库分路由。
	mux.HandleFunc("/api/models", s.handleModels)
	mux.HandleFunc("/api/models/", s.handleModel)
	mux.HandleFunc("/api/tx", s.handleTx)
	// 释放"保持事务"会话：前端关掉开关时调用（只删 header 指定的那个会话）。
	mux.HandleFunc("/api/session", s.handleSession)
	mux.HandleFunc("/api/reset", s.handleReset)
	mux.HandleFunc("/api/sample", s.handleSample)
	mux.HandleFunc("/api/locks", s.handleLocks)
	mux.HandleFunc("/api/monitor", s.handleMonitor)
	mux.HandleFunc("/api/space", s.handleSpace)
	mux.HandleFunc("/api/pages", s.handlePages)
	mux.HandleFunc("/api/page", s.handlePage)
	mux.HandleFunc("/api/rid", s.handleRID)
	mux.HandleFunc("/api/monitor/detail", s.handleMonitorDetail)
	mux.HandleFunc("/api/monitor/kill", s.handleMonitorKill)
	mux.HandleFunc("/api/monitor/timeouts", s.handleMonitorTimeouts)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/dbs", s.handleDBs)
	// AI 自动编程：对话中继到用户配置的模型（只允许本机）
	mux.HandleFunc("/api/ai/chat", s.handleAIChat)
	// 能力契约文本（只读、本机）：优先读数据目录，免编译改契约
	mux.HandleFunc("/api/ai/prompt", s.handleAIPrompt)
	// AI 对话历史与任务档案的后端持久化（GET 读 / POST 写，按站点隔离）
	mux.HandleFunc("/api/ai/store", s.handleAIStore)
	// JS 应用页：脚本清单 + 运行统计（只读，POST 只用来清空统计）
	mux.HandleFunc("/api/jsapp", s.handleJSAppStats)
	// 单个脚本：GET 取内容 + 符号；PUT 保存（只允许本机）
	// 同一个模式只能注册一次，所以按方法在 handler 里分发。
	mux.HandleFunc("/api/jsapp/file", s.handleJSAppFile)
	// 只解析不执行：编辑器边打字边校验
	mux.HandleFunc("/api/jsapp/check", s.handleJSAppCheck)
	// 试运行：编辑器里点「运行」，走的就是 /app/* 那条路（只允许本机）
	mux.HandleFunc("/api/jsapp/run", s.handleJSAppRun)
	// 工作区的文件增删改（只允许本机；删除是挪进回收站，不是真删）
	mux.HandleFunc("/api/jsapp/new", s.handleJSAppNew)
	// 静态页面截图（AI 视觉验收用；只本机、只 wwwroot/*.html）
	mux.HandleFunc("/api/jsapp/shot", s.handleJSAppShot)
	mux.HandleFunc("/api/jsapp/rename", s.handleJSAppRename)
	mux.HandleFunc("/api/jsapp/delete", s.handleJSAppDelete)
	mux.HandleFunc("/api/jsapp/trash", s.handleJSAppTrash)
	// 任务撤销：把 PUT 前的旧版备份写回原路径（与回收站 restore 是两个场景）
	mux.HandleFunc("/api/jsapp/restore", s.handleJSAppRestore)
	// 备份导出（恢复走 /api/query，不单开接口）
	mux.HandleFunc("/api/backup", s.handleBackup)
	// 站点列表与启停：GET 看状态，POST ?action=start|stop&name=xxx（只允许本机）
	mux.HandleFunc("/api/sites", s.handleSites)
	// HTTPS 材料：根证书 + 站点证书（私钥不回显；只允许本机）
	mux.HandleFunc("/api/tls", s.handleTLS)
	mux.HandleFunc("/api/tls/ca.crt", s.handleTLSDownload)

	// 基准测试：跑一次要几十秒到几分钟，异步执行（start 秒回任务、status 轮询）。
	mux.HandleFunc("/api/bench/start", s.handleBenchStart)
	mux.HandleFunc("/api/bench/status", s.handleBenchStatus)
	mux.HandleFunc("/api/bench/cancel", s.handleBenchCancel)
	mux.HandleFunc("/api/bench/history", s.handleBenchHistory)

	// 站点 HTTP 压测：并发打 /app/* 或 /wwwroot/*，异步跑、轮询进度（只允许本机）。
	mux.HandleFunc("/api/sitebench/targets", s.handleSiteBenchTargets)
	mux.HandleFunc("/api/sitebench/start", s.handleSiteBenchStart)
	mux.HandleFunc("/api/sitebench/status", s.handleSiteBenchStatus)
	mux.HandleFunc("/api/sitebench/cancel", s.handleSiteBenchCancel)

	// 登录相关：本机访问根本走不到这里（withAuth 直接放行），远程才用得上。
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.handleLogout)
	mux.HandleFunc("/api/login", s.handleAPILogin)
	mux.HandleFunc("/api/logout", s.handleLogout)
	return mux
}

// siteRoutes 是**副站点**的路由：只有脚本、静态和站点首页。
//
// 为什么整段不挂 /api/*（而不是逐个判断）：/api/jsapp/run 这类接口等于
// "让服务器执行任意脚本"，挂在副站点就是提权口子；少挂一段比逐个放行安全。
// 404 而不是 403：不暴露"这里本来有个控制台"。
func (s *Server) siteRoutes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/app/", s.handleJSApp)
	mux.HandleFunc("/app", s.handleJSApp)
	mux.HandleFunc("/wwwroot/", s.handleStatic)
	mux.HandleFunc("/wwwroot", s.handleStatic)
	mux.HandleFunc("/", s.handleSiteRoot)
	// 登录页与登录接口：远程访问副站点时 withAuth 会跳到 /login，
	// 不挂这两条就是死路（用户只能跑去主站点登录，还得知道主站点的端口）。
	// 暴露登录页本身没有额外风险 —— 它只认密码，不含任何配置。
	mux.HandleFunc("/login", s.handleLogin)
	mux.HandleFunc("/logout", s.handleLogout)
	mux.HandleFunc("/api/login", s.handleAPILogin)
	mux.HandleFunc("/api/logout", s.handleLogout)
	return mux
}

// handleSiteRoot 是副站点 "/" 的兜底路由：静态文件挂在站点根上。
//
// 副站点没有控制台（没有 "/" 单页应用），所以可以直接把根当静态目录：
// /recursive.html → <站点>/wwwroot/recursive.html，地址不用再带 /wwwroot。
// 老的 /wwwroot/* 仍由 siteRoutes 里那条更精确的规则处理，保持兼容。
//
// 但 /api/* 例外：副站点刻意不挂控制台接口（404，不暴露"这里本来有个控制台"）。
// 根兜底不能把这些路径变成"去 wwwroot 找同名文件"——那等于给 /api/jsapp/run
// 之类的口子开了个后门。先挡掉再走静态。
func (s *Server) handleSiteRoot(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api") {
		http.NotFound(w, r)
		return
	}
	root := s.siteStaticRoot(r)
	if root == "" {
		http.NotFound(w, r)
		return
	}
	// 首页保持原语义：没有 index.html 就 404，不列目录。
	if r.URL.Path == "/" {
		if st, err := os.Stat(filepath.Join(root, "index.html")); err != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
	}
	s.serveStatic(w, r, "")
}

// Handler 是主站点挂到监听上的入口：路由外面套一层登录检查，并打上站点标记。
//
// 单独留一个 Routes() 是给测试用的 —— 那些用例关心的是接口行为，
// 不想每条都去伪造 cookie；登录本身在 login_test.go 里单独测。
func (s *Server) Handler() http.Handler {
	return s.HandlerForSite(s.mainSiteName())
}

// HandlerForSite 返回某个站点该用的 handler（主站点带控制台，其余只有接口与静态）。
//
//   - 主站点：额外套一层 Host 分发 —— 多个站点共用一个端口时，按 Host 头把
//     请求转给目标站点（没匹配/IP 直连仍走主站点控制台）。这是"主站点端口兼作
//     入口"的落点；副站点端口仍是一端口一站点，不做分发。
//   - 副站点：siteHandlerFor 的纯 handler，不做分发（避免 Host 命中后再递归）。
func (s *Server) HandlerForSite(site string) http.Handler {
	if site == "" {
		site = s.mainSiteName()
	}
	pure := s.siteHandlerFor(site)
	if !strings.EqualFold(site, s.mainSiteName()) {
		return pure
	}
	// 主站点入口：Host 命中别的站点时转给它；siteHandlerFor 是纯 handler，不会递归。
	return s.withHostDispatch(pure, s.siteHandlerFor)
}

// siteHandlerFor 构造某个站点的纯 handler（不含 Host 分发），给分发器转调用方用。
func (s *Server) siteHandlerFor(site string) http.Handler {
	var h http.Handler
	if strings.EqualFold(site, s.mainSiteName()) {
		h = s.withAuth(s.mainRoutes())
	} else {
		h = s.withAuth(s.siteRoutes())
	}
	// Server 响应头在最外层：主站/副站/Host 分发目标/HTTPS 跳转全经过这里。
	// 压缩次之：路由、鉴权、静态文件都受益，且不需要各自关心。
	// HTTPS 策略在 withSite 之内：它要靠站点标记判断"这个请求属于哪个站点"
	// （Host 分发之后的目标站点，端口与 ForceHTTPS 都取它自己的）。
	return s.withServerHeader(withGzip(withSite(site, s.withHTTPSPolicy(h))))
}

func newID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "fallback-session"
	}
	return hex.EncodeToString(b)
}

// cookieName 给基础名加上站点后缀（主站点保持原样）。
//
// 为什么必须这么做：浏览器的 cookie **不区分端口** —— localhost:8080 和
// localhost:8081 共用同一份。两个站点都用 godb_db 的话，
// "在 A 站点切了库，B 站点跟着变"。会话不走 cookie（见 session_api.go），
// 是前端生成的 X-Godb-Session 头，天然不跨站点携带。
//
// 主站点保留原名：老 cookie（godb_db）继续有效，现有测试与文档不用跟着改。
func (s *Server) cookieName(r *http.Request, base string) string {
	site := s.currentSite(r)
	if site == "" || strings.EqualFold(site, s.mainSiteName()) {
		return base
	}
	return base + "_" + site
}

// cookieDBName 读「当前库」cookie 的值（按站点分名）。没有就返回空串。
func (s *Server) cookieDBName(r *http.Request) string {
	if c, err := r.Cookie(s.cookieName(r, "godb_db")); err == nil {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

// currentDB 选本次请求要操作的库：cookie godb_db 优先，取不到就用默认库。
//
// 用 cookie 而不是每个接口都加 ?db= 参数：前端切库只写一次 cookie，
// 之后所有既有接口（查询/表结构/事务/导出）都不用改 URL。
func (s *Server) currentDB(r *http.Request) *db.DB {
	if s.DBs == nil {
		return s.DB
	}
	name := ""
	if c, err := r.Cookie(s.cookieName(r, "godb_db")); err == nil {
		name = c.Value
	}
	if name == "" {
		return s.DBs.Default()
	}
	d, err := s.DBs.Get(name)
	if err != nil {
		return s.DBs.Default() // 库被删掉了：默默回落到默认库，不打断操作
	}
	return d
}

// 会话策略见 session_api.go：默认每次请求一次性会话，用完即弃；
// 只有控制台显式打开「保持事务」（X-Godb-Keep: 1）时才跨请求复用。
// godb_sid cookie 已移除 —— 会话 id 走前端生成的 X-Godb-Session 头。

// handleDBs 是库列表与库管理接口。
//
//	GET  → { current, default, dbs: [{name, default, tables, rows, bytes, walBytes}] }
//	POST { action: "switch", db }   切换当前库（写 cookie）
//	POST { action: "create", name } 新建空库
//	POST { action: "drop",  name }  删除（默认库和当前库会被拒）
//
// 不写 action 且带 db 的旧请求按 switch 处理，避免前端缓存版本对不上。
func (s *Server) handleDBs(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.postDBs(w, r)
		return
	}
	if s.DBs == nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"current": s.DB.Name,
			"default": s.DB.Name,
			"dbs": []map[string]interface{}{{
				"name": s.DB.Name, "default": true,
			}},
		})
		return
	}
	cur := s.currentDB(r)
	stats := s.DBs.List()
	dbs := make([]map[string]interface{}, 0, len(stats))
	for _, st := range stats {
		dbs = append(dbs, map[string]interface{}{
			"name":     st.Name,
			"default":  st.Default,
			"current":  st.Name == cur.Name,
			"tables":   st.Tables,
			"rows":     st.Rows,
			"bytes":    st.Bytes,
			"walBytes": st.WALBytes,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"current": cur.Name,
		"default": s.DBs.Default().Name,
		"dbs":     dbs,
	})
}

func (s *Server) postDBs(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
		DB     string `json:"db"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法解析请求体"})
		return
	}
	if s.DBs == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "当前是单库模式，不支持多库操作"})
		return
	}
	// 库管理会建目录、删目录，只允许本机操作 —— 和控制台改配置同一个理由：
	// 放开给远程等于把「删库」这个按钮摆到公网上。
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "多库管理只允许在本机操作"})
		return
	}
	switch req.Action {
	case "", "switch":
		d, err := s.DBs.Get(req.DB)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name: s.cookieName(r, "godb_db"), Value: d.Name, Path: "/",
			SameSite: http.SameSiteLaxMode,
		})
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "current": d.Name})
	case "create":
		d, err := s.DBs.Create(req.Name)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "name": d.Name})
	case "drop":
		cur := s.currentDB(r)
		name := strings.ToLower(strings.TrimSpace(req.Name))
		// 先判默认库：它同时也是当前库时，「默认库不能删」这个理由是更准确的那个。
		if name == strings.ToLower(s.DBs.Default().Name) {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "默认库不能删除（它就是数据目录根上的那一套，删了服务下次起不来）",
			})
			return
		}
		if name == cur.Name {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "不能删除当前正在使用的库，请先切换到别的库",
			})
			return
		}
		if err := s.DBs.Drop(req.Name); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未知操作：" + req.Action})
	}
}

func (s *Server) handleQuery(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SQL      string `json:"sql"`
		ReadOnly bool   `json:"readOnly"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法解析请求体"})
		return
	}
	// AI 的 query_db 走 readOnly：前端正则只认开头，挡不住「SELECT 1; DELETE ...」
	// 与 EXPLAIN ANALYZE（带 ANALYZE 真的执行）。这里用 parser 逐条验语句类型，
	// 只放行 SELECT / VALUES / EXPLAIN(无 ANALYZE) / SET / SHOW 这类无副作用语句。
	// 普通 SQL 编辑器不传 readOnly，行为完全不变。
	if req.ReadOnly {
		if err := guardReadOnlySQL(req.SQL); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	d := s.currentDB(r)
	// 一次性会话：请求结束即弃；只有控制台显式开「保持事务」才跨请求复用。
	// defer 兜底：下面的提前 return 分支也不会把会话留在表里。
	sc := s.apiSession(r, d)
	defer sc.finish()
	sess := sc.sess
	if strings.TrimSpace(req.SQL) == "" {
		writeJSON(w, http.StatusOK, queryResp{Results: []*exec.Result{}, Tx: d.TxState(sess)})
		return
	}

	// 浏览器关标签页、前端 AbortController 取消、网络断开时，请求的 ctx 会被取消。
	// 把它接成**会话级取消**：存储层的游标每 1024 行问一次 interrupt，长查询才会
	// 真的停下来并把表锁还回去 —— 否则它会一直跑到自然结束，而表级 2PL 意味着
	// 这期间整张表的读写全堵着（客户端能做的只有等）。
	//
	// 取消只针对「这一次执行」：Exec 开头会 ClearCancel，不会把会话变成永久废人。
	// goroutine 在本 handler 返回时通过 stop 退出，不会泄漏。
	if done := r.Context().Done(); done != nil {
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case <-done:
				sess.Cancel()
			case <-stop:
			}
		}()
	}

	start := hrtime.Now()
	results, err := d.Exec(sess, req.SQL)
	resp := queryResp{
		Results:     results,
		ElapsedNs:   hrtime.Since(start),
		ClockGranNs: int64(hrtime.Granularity()),
		Tx:          d.TxState(sess),
		Statements:  len(results),
	}
	if resp.Results == nil {
		resp.Results = []*exec.Result{}
	}
	if err != nil {
		resp.Error = classifyError(err, len(results))
	}
	// finish 要在读 TxState 之前：一次性会话若还开着事务，这里强制回滚，
	// 回给前端的 tx 状态才和实际一致（不是"看起来还在事务里"）。
	resp.Notice = sc.finish()
	resp.Tx = d.TxState(sess)
	writeJSON(w, http.StatusOK, resp)
}

// classifyError 把错误分成 SQL 错误与锁冲突，方便前端区别展示。
func classifyError(err error, stmt int) *apiError {
	e := &apiError{Message: err.Error(), Stmt: stmt, Kind: "sql"}
	var te *lock.TimeoutError
	var de *lock.DeadlockError
	var pe *sql.Error
	switch {
	case errors.As(err, &te):
		e.Kind = "lock_timeout"
		e.RolledBack = true
	case errors.As(err, &de):
		e.Kind = "deadlock"
		e.RolledBack = true
	case errors.Is(err, db.ErrCanceled):
		// 客户端主动取消（关页面 / 点停止 / 面板 Kill）：不是 SQL 写错了，
		// 前端别把它渲染成「语法错误」那种样式。
		e.Kind = "canceled"
		e.RolledBack = true
	}
	if errors.As(err, &pe) {
		e.Line = pe.Line
		e.Col = pe.Col
	}
	return e
}

func (s *Server) handleLocks(w http.ResponseWriter, r *http.Request) {
	snap := s.currentDB(r).LockSnapshot()
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleSchema(w http.ResponseWriter, r *http.Request) {
	// 顺带刷一次类型声明：刚建完表就切去编辑器是最常见的路径，
	// 不该要求用户重启才看到新表（内容没变时只读一次文件，不写）。
	s.RefreshDTS()
	d := s.currentDB(r)
	sc := s.apiSession(r, d)
	defer sc.finish()
	sess := sc.sess
	writeJSON(w, http.StatusOK, schemaResp{Tables: d.Tables(), Tx: d.TxState(sess), ClockGranNs: d.ClockGranNs, DB: d.Name})
}

func (s *Server) handleTx(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法解析请求体"})
		return
	}
	var stmt string
	switch strings.ToLower(req.Action) {
	case "begin":
		stmt = "BEGIN"
	case "commit":
		stmt = "COMMIT"
	case "rollback":
		stmt = "ROLLBACK"
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未知事务动作"})
		return
	}
	d := s.currentDB(r)
	sc := s.apiSession(r, d)
	defer sc.finish()
	sess := sc.sess
	start := hrtime.Now()
	results, err := d.Exec(sess, stmt)
	resp := queryResp{Results: results, ElapsedNs: hrtime.Since(start), ClockGranNs: d.ClockGranNs}
	if resp.Results == nil {
		resp.Results = []*exec.Result{}
	}
	if err != nil {
		resp.Error = classifyError(err, len(results))
	}
	// 和 handleQuery 同样的顺序：先 finish（默认模式会把未提交的 BEGIN
	// 回滚并给出提示），再读 tx 状态，前端看到的状态才是真实的。
	resp.Notice = sc.finish()
	resp.Tx = d.TxState(sess)
	writeJSON(w, http.StatusOK, resp)
}

// handleSession 释放控制台的"保持事务"会话（POST {action:"release"}）。
// 前端关掉开关时调用 —— 不调也没关系（空闲 5 分钟会被回收），但主动释放
// 能让事务锁立刻还回去。只接受 header 指定的会话 id，不让客户端传 id 去删别人。
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法解析请求体"})
		return
	}
	if !strings.EqualFold(req.Action, "release") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未知操作：" + req.Action})
		return
	}
	sid := headerSessionID(r)
	if sid == "" {
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "released": false})
		return
	}
	s.held.release(sid)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "released": true})
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d := s.currentDB(r)
	sc := s.apiSession(r, d)
	defer sc.finish()
	sess := sc.sess
	if sess.InTx() {
		sess.ForceRollback()
	}
	if err := d.DropAll(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "tables": d.Tables(), "trash": newestTrash(d)})
}

func (s *Server) handleSample(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	d := s.currentDB(r)
	sc := s.apiSession(r, d)
	defer sc.finish()
	sess := sc.sess
	if sess.InTx() {
		sess.ForceRollback()
	}
	if err := d.LoadSample(sess); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "tables": d.Tables(), "trash": newestTrash(d)})
}

// newestTrash 返回最近一次回收站备份的目录名（没有备份时返回空串）。
// 两个「一键清库」接口都把它带回去，调用方至少知道东西被备份到哪儿了。
func newestTrash(d *db.DB) string {
	ents, err := storage.TrashEntries(d.Dir())
	if err != nil || len(ents) == 0 {
		return ""
	}
	return ents[0]
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

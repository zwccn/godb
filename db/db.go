// Package db 把各层装配起来，对外暴露“执行一段 SQL”的能力。
package db

import (
	"errors"
	"fmt"
	"math"
	"os"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"godb/catalog"
	"godb/exec"
	"godb/hrtime"
	"godb/lock"
	"godb/sql"
	"godb/storage"
	"godb/syscat"
	"godb/txn"
	"godb/types"
)

// Options 是数据库的并发控制配置。
type Options struct {
	Isolation txn.Isolation
	Lock      lock.Options
	// Name 是库名。空表示默认库（godb）。多库模式下由 Manager 逐个设。
	Name string
	// Progress 是启动阶段回调（「载入快照」「WAL 重放」…），可为 nil。
	// 启动页用它显示恢复进度；单库测试里留空即可。
	Progress func(msg string)
	// BufferPoolPages 是「全库共享」的缓冲池页数（0 = 默认 4096 页 = 32MB，
	// 所有表的页框加在一起）。
	// 它决定全库同时能留多少热页在内存里，不是单表配额。
	// 测试把它压到个位数，用来逼出「换出 → 再从页里换回来」这条路径。
	BufferPoolPages int
}

// execVacuum 处理 VACUUM [FULL] [table]。
//
// 两种档位：
//   - `VACUUM`：页内整理 + 摘文件尾部的空页，**不动 RID**（索引里存的就是槽位号）。
//   - `VACUUM FULL`：整份重写表数据（新堆页 + 新大字段文件，原子换上去）。
//     大字段是追加写的，UPDATE 留下的旧正文只能靠它回收。
//
// 和 PostgreSQL 一样不能在事务块里跑：它改的是磁盘上的文件，回滚不了。
func (d *DB) execVacuum(sess *txn.Session, v *sql.Vacuum) (*exec.Result, error) {
	if sess.InTx() {
		return nil, fmt.Errorf("VACUUM cannot run inside a transaction block")
	}
	start := hrtime.Now()
	if v.Full {
		return d.execVacuumFull(v)
	}
	reps, err := d.Store.Vacuum(v.Table)
	if err != nil {
		return nil, err
	}
	res := &exec.Result{
		Command: "VACUUM",
		Tag:     "VACUUM",
		Columns: []exec.Column{
			{Name: "table", Type: "text"},
			{Name: "pages_compacted", Type: "bigint"},
			{Name: "pages_reclaimed", Type: "bigint"},
			{Name: "pages", Type: "bigint"},
			{Name: "bytes", Type: "bigint"},
			{Name: "lob_bytes", Type: "bigint"},
			{Name: "lob_live", Type: "bigint"},
		},
		TookNs: hrtime.Since(start),
	}
	for _, r := range reps {
		res.Rows = append(res.Rows, []interface{}{
			r.Table, int64(r.Compacted), int64(r.Reclaimed), int64(r.Pages), r.Bytes,
			r.LobBytes, r.LobLive,
		})
	}
	res.RowCount = len(res.Rows)
	if len(res.Rows) == 0 {
		res.Message = "没有需要整理的表（都没落过盘）"
	}
	return res, nil
}

// execVacuumAll 处理不带表名的 VACUUM：拆成「一次一张表」依次跑。
//
// 为什么不交给 Store 一次扫完：它整段都在 CommitMu 里，一张大表整理三秒，
// 这三秒全库的写都得排队。拆开之后每张表各自进出一次 CommitMu，中间别的表
// 照常读写 —— 把一次长停顿换成 N 次短停顿，代价是结果要在这里拼起来。
func (d *DB) execVacuumAll(sess *txn.Session, v *sql.Vacuum, pre map[string]lock.Mode) (*exec.Result, error) {
	var merged *exec.Result
	for _, t := range d.Store.Cat.Tables {
		res, err := d.execOne(sess, &sql.Vacuum{Full: v.Full, Table: t.Name}, pre)
		if err != nil {
			return merged, err
		}
		merged = mergeVacuumResult(merged, res)
	}
	if merged == nil {
		return &exec.Result{Command: "VACUUM", Tag: "VACUUM", Message: "没有可整理的表"}, nil
	}
	return merged, nil
}

// mergeVacuumResult 把逐表的结果拼成一条 VACUUM 的返回（列结构一样，行追加）。
func mergeVacuumResult(dst, src *exec.Result) *exec.Result {
	if src == nil {
		return dst
	}
	if dst == nil {
		return src
	}
	dst.Rows = append(dst.Rows, src.Rows...)
	dst.RowCount = len(dst.Rows)
	dst.TookNs += src.TookNs
	dst.Message = ""
	return dst
}

// execVacuumFull 处理 VACUUM FULL：整份重写表数据。
func (d *DB) execVacuumFull(v *sql.Vacuum) (*exec.Result, error) {
	start := hrtime.Now()
	var targets []*catalog.Table
	if v.Table == "" {
		targets = append(targets, d.Store.Cat.Tables...)
	} else {
		t, ok := d.Store.Cat.Get(v.Table)
		if !ok {
			return nil, fmt.Errorf("relation %q does not exist", v.Table)
		}
		targets = append(targets, t)
	}
	res := &exec.Result{
		Command: "VACUUM",
		Tag:     "VACUUM",
		Columns: []exec.Column{
			{Name: "table", Type: "text"},
			{Name: "rows", Type: "bigint"},
			{Name: "pages_before", Type: "bigint"},
			{Name: "pages_after", Type: "bigint"},
			{Name: "bytes_before", Type: "bigint"},
			{Name: "bytes_after", Type: "bigint"},
			{Name: "lob_before", Type: "bigint"},
			{Name: "lob_after", Type: "bigint"},
		},
		TookNs: hrtime.Since(start),
	}
	for _, t := range targets {
		rep, err := d.Store.FullVacuum(t)
		if err != nil {
			return nil, err
		}
		res.Rows = append(res.Rows, []interface{}{
			rep.Table, int64(rep.Rows),
			int64(rep.PagesBefore), int64(rep.PagesAfter),
			rep.BytesBefore, rep.BytesAfter, rep.LobBefore, rep.LobAfter,
		})
	}
	res.RowCount = len(res.Rows)
	if len(res.Rows) == 0 {
		res.Message = "没有可重写的表"
	}
	return res, nil
}

// execCheckpoint 处理 CHECKPOINT / FLUSH 语句：把 WAL 刷盘并写一份全量快照。
func (d *DB) execCheckpoint(sess *txn.Session) (*exec.Result, error) {
	if sess.InTx() {
		return nil, fmt.Errorf("CHECKPOINT cannot run inside a transaction block")
	}
	before := d.Store.Info()
	start := hrtime.Now()
	if err := d.Store.Flush(); err != nil {
		return nil, err
	}
	took := hrtime.Since(start)
	after := d.Store.Info()
	res := &exec.Result{
		Command:  "CHECKPOINT",
		Tag:      "CHECKPOINT",
		Columns:  []exec.Column{{Name: "item", Type: "text"}, {Name: "value", Type: "text"}},
		TookNs:   took,
		RowCount: 4,
	}
	res.Rows = [][]interface{}{
		{"snapshot_generation", fmt.Sprintf("%d", after.Generation)},
		{"next_wal_generation", fmt.Sprintf("%d", after.NextGeneration)},
		{"tables", fmt.Sprintf("%d", after.Tables)},
		{"tables_in_memory", fmt.Sprintf("%d", after.Loaded)},
		{"rows", fmt.Sprintf("%d", after.Rows)},
		{"data_bytes", fmt.Sprintf("%d", after.Bytes)},
		// 这一次实际写了多少（和 data_bytes 不是一回事：后者是表文件总大小）
		{"bytes_written", fmt.Sprintf("%d", after.Written)},
		{"bytes_written_total", fmt.Sprintf("%d", after.WrittenTotal)},
		{"wal_bytes_before", fmt.Sprintf("%d", before.WALBytes)},
		{"wal_fsyncs", fmt.Sprintf("%d", after.WALSyncs)},
	}
	res.RowCount = len(res.Rows)
	return res, nil
}

// ErrAborted 表示事务已中止。
var ErrAborted = errors.New("current transaction is aborted, commands ignored until end of transaction block")

// DB 是一个数据库实例。
type DB struct {
	dir    string
	Name   string // 库名，默认库是 "godb"
	Cat    *catalog.Catalog
	Store  *storage.Store
	Engine *exec.Engine
	Mgr    *txn.Manager
	Locks  *lock.Manager
	Iso    txn.Isolation

	// ClockGranNs 是**启动时**测得的时钟步进（纳秒）。
	// 运行期可能变（设置里开/关高精度计时），要实时值请调 hrtime.Granularity()。
	ClockGranNs int64

	// SlowThreshold 大于 0 时，整批语句耗时超过它就调用 SlowLog。
	// 慢日志是诊断开关，只在命令行开，不进配置文件。
	SlowThreshold time.Duration
	// SlowLog 收到慢语句的原文与耗时；nil 表示不记录。
	SlowLog func(sqlText string, took time.Duration, stmts int)

	// execSem 是并发执行信号量：同时执行 SQL 的 goroutine 上限。
	// 超出的在 Exec 入口排队等（不占表锁、不扫表、不占内存）。
	// nil 表示不限制。
	execSem chan struct{}
	// execWaiters 是当前排队等待信号量的 goroutine 数（背压用）。
	execWaiters atomic.Int64
	// execQueueMax 是排队上限：超过就快速失败（背压），0 = 不限。
	execQueueMax int
	// execWaitTimeout 是排队最长等待时间：超过就快速失败。
	execWaitTimeout time.Duration

	// act 是监控面板的数据源（会话活动状态机 + 时长样本 + 慢 SQL 记录）。
	act *recorder
	// stmtTotal 是累计执行成功的语句数（不含 BEGIN/COMMIT 这类事务控制语句，
	// 口径和 sess.NoteStmt 一致）。监控面板的 QPS 靠它两次采样求差。
	stmtTotal atomic.Int64
	// proc 是进程/存储资源的秒级采样器（第一档：全标准库，零 cgo）。
	proc *procSampler
	// timeouts 是面板底部的四个超时开关，热更新（0 = 不限）。
	timeouts atomic.Pointer[TimeoutStatus]

	lockOpts lock.Options

	mu       sync.Mutex
	sessions map[string]*txn.Session

	// stop 让会话巡检 goroutine 在 Close 时退出。多库模式下每库一个巡检，
	// 库被 DROP 掉还不退出的话 goroutine 会一直堆积。
	stop      chan struct{}
	closeOnce sync.Once

	// closed 在 Close 之后为 true。库被 DROP 掉时，还挂在旧对象上的连接
	// 后续请求会拿到明确的错误，而不是撞上一个已经关掉的 Store。
	closed atomic.Bool

	// mgr 指向管理这个库的 Manager（单库模式下为 nil）。
	// 只有 CREATE/DROP DATABASE 需要它 —— 那是跨库操作，得由 Manager 做。
	mgr *Manager
}

// ColumnInfo 是前端展示用的列信息。
type ColumnInfo struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	NotNull    bool   `json:"notNull"`
	PrimaryKey bool   `json:"primaryKey"`
	Unique     bool   `json:"unique"`
	Serial     bool   `json:"serial"`
	Default    string `json:"default,omitempty"`
	// Comment 是 COMMENT ON COLUMN 写的说明。带出去是为了让侧栏的
	// 字段提示能说清「这一列是干嘛的」—— 注释本来就存在 catalog 里
	// （还落到 pg_description），只是以前没往控制台传。
	Comment string `json:"comment,omitempty"`
}

// FKInfo 是前端展示用的外键信息（关系图的连线就是它）。
type FKInfo struct {
	Name       string   `json:"name,omitempty"`
	Columns    []string `json:"columns"`
	RefTable   string   `json:"refTable"`
	RefColumns []string `json:"refColumns"`
	OnDelete   string   `json:"onDelete,omitempty"`
	OnUpdate   string   `json:"onUpdate,omitempty"`
}

// TableInfo 是前端展示用的表信息。
type TableInfo struct {
	Name    string       `json:"name"`
	Rows    int          `json:"rows"`
	Columns []ColumnInfo `json:"columns"`
	// ID 是建表时分配的稳定编号。关系图要记住「哪张表摆在哪个位置」，
	// 用名字做键的话 RENAME 一次布局就散了；ID 不随改名变化，只增不复用。
	ID int64 `json:"id,omitempty"`
	// Comment 是 COMMENT ON TABLE 写的一句话说明，侧栏会在表名下面显示。
	Comment string `json:"comment,omitempty"`
	// ForeignKeys 是出边（本表引用别人）。模型图靠它连线和分组。
	ForeignKeys []FKInfo `json:"foreignKeys,omitempty"`
	// UniqueKeys 是「哪些列组合能唯一确定一行」：主键、列上的 UNIQUE、
	// 用户建的唯一索引，三处折算成列名组合一起带出去。
	//
	// 模型图要靠它区分 1-1 和 1-N：子表的外键列如果本身唯一，一个父行
	// 最多对应一个子行。关联表的两条外键列合起来唯一，那是 M-N。
	// 少带一处就会把「有唯一索引的 1-1」误判成 1-N。
	UniqueKeys [][]string `json:"uniqueKeys,omitempty"`
}

// Open 打开（或初始化）数据目录。
func Open(dir string, o Options) (*DB, error) {
	cat, err := catalog.Load(dir)
	if err != nil {
		return nil, err
	}
	st, err := storage.OpenWith(dir, cat, o.Progress, o.BufferPoolPages)
	if err != nil {
		return nil, err
	}
	// 只有「没设置」（0）才用默认 3 秒；-1 是调用方明确的「不限」。
	//
	// 注意：应用层（main.go）永远显式传值，配置文件里的 0 在这里被翻译成 -1，
	// 所以「出厂不限」不会被这条兜底改回 3 秒。这个 3 秒只留给内嵌/测试调用，
	// 免得它们什么都不传时永久挂住。
	if o.Lock.Timeout == 0 {
		o.Lock = lock.DefaultOptions()
	}
	name := strings.ToLower(strings.TrimSpace(o.Name))
	if name == "" {
		name = syscat.DefaultDatabaseName
	}
	d := &DB{
		dir:      dir,
		Name:     name,
		Cat:      cat,
		Store:    st,
		Mgr:      txn.NewManager(),
		Locks:    lock.New(),
		Iso:      o.Isolation,
		lockOpts: o.Lock,
		sessions: map[string]*txn.Session{},
		stop:     make(chan struct{}),
		act:      newRecorder(),
		proc:     newProcSampler(),
	}
	// Info.Name 是库名；All 由 Manager 在打开后注入（它才知道一共有哪些库）。
	d.Engine = &exec.Engine{Dir: dir, Cat: cat, Store: st,
		Info: &exec.DBInfo{Name: name}}
	d.ClockGranNs = int64(hrtime.Granularity())
	go d.sweepSessions()
	// 资源采样独立于面板：面板关着也要有曲线，否则打开时看到的永远是空历史。
	go d.proc.run(d, d.stop)
	return d, nil
}

// Close 落盘并关闭。
// Close 落盘并关闭。可以重复调用（Manager 退出和 DROP DATABASE 都会碰它）。
func (d *DB) Close() error {
	var err error
	d.closeOnce.Do(func() {
		d.closed.Store(true)
		if d.stop != nil {
			close(d.stop)
		}
		// 先停后台落盘定时器，再拿 schema 写锁 —— 顺序反了会死锁：
		// tickCheckpoint 每轮都要 SchemaMu.RLock，它只要在「Close 已持写锁」
		// 的这段时间里醒一次，就会一直等写锁；而 Store.Close 里的
		// StopAutoCheckpoint 正等着这个 goroutine 退出，两边互等到超时。
		// 库越大、Flush 越慢，这个窗口越宽（测试里 10 万行就必现）。
		d.Store.StopAutoCheckpoint()
		d.Store.SchemaMu.Lock()
		defer d.Store.SchemaMu.Unlock()
		// 先等 WAL 落盘，再写快照：任何已确认的提交都不会丢
		if e := d.Store.Flush(); e != nil {
			err = e
			return
		}
		err = d.Store.Close()
	})
	return err
}

// Dir 返回数据目录。
func (d *DB) Dir() string { return d.dir }

// SetMaxConcurrent 设置并发执行上限（0 = 不限）。
// 配置热更新时调用。已在执行的不受影响，新的按新值排。
func (d *DB) SetMaxConcurrent(n, queueMax int, waitTimeout time.Duration) {
	if n <= 0 {
		d.execSem = nil
		d.execQueueMax = 0
		return
	}
	d.execSem = make(chan struct{}, n)
	d.execQueueMax = queueMax
	d.execWaitTimeout = waitTimeout
}

// TooManyQueuedError 表示排队队列已满（背压快速失败）。
// SQLSTATE 53300 (too_many_connections)，客户端可识别为「暂时不可用」并重试。
type TooManyQueuedError struct {
	Queued int
}

func (e *TooManyQueuedError) Error() string {
	return fmt.Sprintf("too many queued requests (%d), try again later", e.Queued)
}

// QueueTimeoutError 表示排队等待超时（背压快速失败）。
// SQLSTATE 55P03 (lock_not_available)，客户端可识别为「锁不可用」并重试。
type QueueTimeoutError struct {
	Timeout time.Duration
}

func (e *QueueTimeoutError) Error() string {
	return fmt.Sprintf("timed out waiting for execution slot (%s)", e.Timeout)
}

// acquireExec 取一个执行令牌。带背压：
//   - 队列满 → 立即返回错误（快速失败，客户端能感知）
//   - 等待超时 → 立即返回错误
//   - 队列被取消（面板 Kill / 客户端断开）→ 立即返回
//   - 0 = 不限并发时直接放行
//
// 返回 release 函数。error 非 nil 时不需要调 release。
func (d *DB) acquireExec(sess *txn.Session) (release func(), err error) {
	sem := d.execSem
	if sem == nil {
		return func() {}, nil
	}
	// 背压：排队太长直接拒绝
	if d.execQueueMax > 0 && d.execWaiters.Load() >= int64(d.execQueueMax) {
		return nil, &TooManyQueuedError{Queued: d.execQueueMax}
	}
	d.execWaiters.Add(1)
	defer d.execWaiters.Add(-1)

	// 快速尝试
	select {
	case sem <- struct{}{}:
		d.act.set(sess.ID, ActRunning, nil, false)
		return func() { <-sem }, nil
	default:
	}

	// 排队等（带超时与取消）
	d.act.set(sess.ID, ActQueued, nil, false)
	start := hrtime.Now()
	timeout := d.execWaitTimeout
	var timer *time.Timer
	var expire <-chan time.Time
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
		expire = timer.C
	}
	select {
	case sem <- struct{}{}:
		d.act.noteQueueWait(hrtime.Since(start))
		d.act.set(sess.ID, ActRunning, nil, false)
		return func() { <-sem }, nil
	case <-expire:
		return nil, &QueueTimeoutError{Timeout: timeout}
	case <-sess.CancelCh():
		return nil, ErrCanceled
	}
}

// ErrCanceled 表示操作被用户取消（面板 Kill / HTTP 请求被取消）。
//
// 直接复用 txn 的那个值：执行中被打断的中断来自 slot 层的 interrupt（txn.ErrCanceled），
// 排队阶段被打断的来自这里。两处各定义一个 errors.New 长得一样、Is 却不成立的错误，
// 上层（web 的错误分类、测试）就永远判不出来。
var ErrCanceled = txn.ErrCanceled

// Session 取出（或创建）一个会话。
func (d *DB) Session(id string) *txn.Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	s, ok := d.sessions[id]
	if !ok {
		s = txn.NewSession(id, d.Store, d.Mgr, d.Locks, d.Iso, d.lockOpts)
		// 注入信号量获取函数：session 在事务结束时调用 releaseAll 释放。
		s.SetExecToken(func() (func(), error) { return d.acquireExec(s) })
		// 注入观测钩子：txn 层只负责报告「等锁 / 执行 / 空闲」，
		// 剩下的（SQL 文本、耗时样本）由 db 层自己记。
		s.SetObserve(func(state string, tables []string) {
			switch state {
			case txn.ObsTxBegin:
				// 事务一开始就把 inTx / 开始时刻记下来。一个请求里连写多条语句时，
				// 批次中间没有别的地方会同步这两个值 —— 少了这一步，COMMIT 触发
				// ObsTxEnd 时 db 层还以为「不在事务里」，整批事务都进不了统计。
				now := time.Now()
				d.act.setTx(s.ID, true, now, 0, now)
				return
			case txn.ObsTxEnd:
				// 事务结束要顺带把「还在事务里」的标记清掉，否则 Kill/回滚之后
				// 这条会话会一直挂在慢事务列表里（inTx 没人再改它）。
				d.act.setTx(s.ID, false, time.Time{}, 0, time.Now())
				d.act.set(s.ID, ActIdle, nil, false)
				return
			}
			d.act.set(s.ID, state, tables, false)
		})
		d.sessions[id] = s
	}
	return s
}

// DropSession 丢弃一个会话：从会话表移除，并清掉它的监控活动记录。
//
// 给"匿名请求用完即弃"用（Web 脚本的无 cookie 请求）。这类会话每次请求都是
// 新 id，如果不删，d.sessions 会随请求数无限增长 —— 全项目以前没有任何
// 删除路径，sweepSessions 只回滚带事务的会话，从不移除对象本身。
//
// 调用方要保证此刻没有别的 goroutine 正在用这个会话（匿名 id 只有本请求知道，
// 请求结束时满足）。会话若还持有事务则强制回滚，避免把表锁留在库里；TryLock
// 拿不到（理论上不该发生）时只标记取消，不阻塞调用方。
func (d *DB) DropSession(id string) {
	d.mu.Lock()
	s, ok := d.sessions[id]
	if ok {
		delete(d.sessions, id)
	}
	d.mu.Unlock()
	if ok && s.TryLock() {
		s.ForceRollback()
		s.Unlock()
	}
	d.act.dropOne(id)
}

// Exec 执行一段 SQL（可含多条语句），返回每条语句的结果。
// 出错时返回已成功语句的结果 + 错误。
//
// panic 一律在这里兜住并转成普通错误：执行过程中已经拿到的表锁、已经开好的
// 事务必须回滚掉，否则一个 bug 会让整个库的服务被一把锁吊死。上层（PG 协议的
// 消息循环）只需要把错误回给客户端，连接和进程都还能继续用。
func (d *DB) Exec(sess *txn.Session, text string) (out []*exec.Result, err error) {
	if d.closed.Load() {
		return nil, fmt.Errorf("database %q has been dropped", d.Name)
	}
	// 上一次 Kill 的取消标志如果还挂着，说明那条语句已经跑完并收过尾了。
	// 这里清掉再放行 —— 取消只针对「那一次动作」，不能让它把会话变成永久废人。
	if sess.Canceled() {
		sess.ClearCancel()
	}
	// 监控：SQL 文本先记下来，排队阶段面板也能看见「谁在等、等的是什么」。
	d.act.setUser(sess.ID, sess.User)
	d.act.setSQL(sess.ID, text, nil, false)

	// 并发上限：信号量按事务持有（不是按单条 SQL），避免锁×信号量交叉死锁。
	// 带背压：队列满/超时快速失败，客户端能感知并降级。
	if aerr := sess.AcquireExecToken(); aerr != nil {
		d.act.set(sess.ID, ActIdle, nil, false)
		return nil, aerr
	}
	// 兜底：如果 Exec 提前返回（解析错误等）且不在显式事务里，释放信号量。
	// 正常路径由 Stmt.End/releaseAll 释放，这里只兜异常出口。
	defer func() {
		if !sess.InTx() && sess.ExecTokenHeld() {
			sess.ForceRollback()
		}
	}()

	start := hrtime.Now()
	stmts, err := sql.Parse(text)
	if err != nil {
		d.act.set(sess.ID, ActIdle, nil, false)
		return nil, err
	}
	// 预扫描整批语句的表意图：显式事务一开就把锁全部拿到（保守 2PL）。
	// 这样既不会中途升级 S→X，也不会出现「事务之间交叉加锁」的死锁。
	pre := map[string]lock.Mode{}
	for _, st := range stmts {
		in, err := exec.TableIntents(st)
		if err != nil {
			d.act.set(sess.ID, ActIdle, nil, false)
			return nil, err
		}
		exec.MergeIntents(pre, in)
	}

	sess.Lock()
	defer sess.Unlock()
	sess.ResetLastWait()

	// 监控收尾：必须在持着 sess 锁时跑（要能安全回滚事务），
	// 又必须在 sess.Unlock 之前跑，所以注册在它之后（defer 是后进先出）。
	var totalTook int64
	defer func() {
		d.finishExec(sess, totalTook)
	}()

	defer func() {
		if r := recover(); r != nil {
			if os.Getenv("GODB_DEBUG_STACK") != "" {
				debug.PrintStack()
			}
			if sess.InTx() {
				sess.ForceRollback()
			}
			out = nil
			err = fmt.Errorf("internal error: %v", r)
		}
	}()

	for _, st := range stmts {
		var res *exec.Result
		var err error
		// 单条语句的表名/读写意图（比整批的 pre 精确，面板上看得准）。
		tables, write := stmtIntents(st)
		d.act.setSQL(sess.ID, text, tables, write)
		switch s := st.(type) {
		case *sql.CreateDatabase:
			res, err = d.createDatabase(sess, s)
		case *sql.DropDatabase:
			res, err = d.dropDatabase(sess, s)
		case *sql.Vacuum:
			// 不带表名的 VACUUM 拆成「一次一张表」：见 execVacuumAll 的注释。
			if s.Table == "" {
				res, err = d.execVacuumAll(sess, s, pre)
				break
			}
			res, err = d.execOne(sess, st, pre)
		default:
			res, err = d.execOne(sess, st, pre)
		}
		// TookNs 可能是 0（比本机时钟步进 0.2ms 还快）：照样要记，
		// 否则「执行次数」会把高频短语句漏掉一大半。见 stmtPool.add。
		if res != nil {
			totalTook += res.TookNs
			d.act.noteExec(sess.ID, text, len(stmts) == 1, tables, write, res)
		}
		if err != nil {
			return out, err
		}
		// 事务控制语句不计入「已执行语句数」：面板上那个数字要回答
		// 「这个事务干了几件事」，BEGIN/COMMIT 本身不算事。
		// stmtTotal 是 QPS 的数据源，同一口径：口径分叉的话，
		// 面板上的 QPS 会和会话详情里的语句数对不上。
		if _, isTxCtl := st.(*sql.TxStmt); !isTxCtl {
			sess.NoteStmt()
			d.stmtTotal.Add(1)
		}
		out = append(out, res)
	}
	d.noteSlow(text, start, len(stmts))
	return out, nil
}

// formatTimeout 把时长写回用户能读的形式：30s / 1min / 2h / 500ms。
//
// 不直接用 Duration.String()：它会给 "1m0s"、"1h0m0s" 这种带零尾巴的写法，
// 用户设的是 1min，回显却变成 1m0s，会怀疑自己设错了。
func formatTimeout(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", int64(d/time.Hour))
	case d%time.Minute == 0:
		return fmt.Sprintf("%dmin", int64(d/time.Minute))
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", int64(d/time.Second))
	case d%time.Millisecond == 0:
		return fmt.Sprintf("%dms", int64(d/time.Millisecond))
	}
	return d.String()
}

// showStatementTimeout 回显当前会话的语句超时。
//
// 单位跟进 SQL 的写法走（`30s` / `0`）：显示成 "30s" 比 "30000000000" 好读，
// 也能让用户一眼看出「我刚才设的到底是不是 30 秒」。
func showStatementTimeout(sess *txn.Session) *exec.Result {
	v := sess.StatementTimeout()
	text := "0"
	if v > 0 {
		text = formatTimeout(v)
	}
	return &exec.Result{
		Command:  "SHOW",
		Tag:      "SHOW",
		Columns:  []exec.Column{{Name: "statement_timeout", Type: "text"}},
		Rows:     [][]interface{}{{text}},
		RowCount: 1,
	}
}

// execSet 处理 SET。目前真的会生效的只有 statement_timeout，
// 其余参数（client_encoding、TimeZone…）照旧只回一个确认。
func (d *DB) execSet(sess *txn.Session, st *sql.SetStmt) (*exec.Result, error) {
	if st.Name == "statement_timeout" {
		limit, err := parseStatementTimeout(st.Value)
		if err != nil {
			return nil, err
		}
		sess.SetStatementTimeout(limit)
	}
	return exec.SetResult(), nil
}

// resetSessionParams 处理 RESET / DISCARD 里「真的要恢复默认」的参数。
func (d *DB) resetSessionParams(sess *txn.Session, sc *sql.SessionCleanup) {
	switch sc.Command {
	case "RESET":
		if sc.Arg == "" || sc.Arg == "ALL" || sc.Arg == "STATEMENT_TIMEOUT" {
			sess.SetStatementTimeout(0)
		}
	case "DISCARD":
		if sc.Arg == "ALL" {
			sess.SetStatementTimeout(0)
		}
	}
}

// parseStatementTimeout 解析 SET statement_timeout 的值。
//
// 认这些写法：30s / 500ms / 1min / 2h / 1d，以及**裸数字按秒**（30 = 30 秒）。
//
// 裸数字按秒是我们和 PostgreSQL 唯一的不一致：PG 里裸数字是**毫秒**。
// 选秒是因为这个库的使用场景是「人手在控制台里敲」，写 30 的意思就是 30 秒。
// 客户端库要毫秒就走带单位写法（30000ms）。这条差异写进了帮助文档。
//
// 0 表示不限（与 PG 同义）。
func parseStatementTimeout(v string) (time.Duration, error) {
	bad := func() (time.Duration, error) {
		return 0, fmt.Errorf(`invalid value for parameter "statement_timeout": %q`+
			` (use 30s, 500ms, 1min, 0 for unlimited)`, v)
	}
	s := strings.TrimSpace(v)
	s = strings.Trim(s, `'"`) // '30s' → 30s
	if s == "" {
		return bad()
	}
	// 数字前缀 + 单位后缀。不直接用 time.ParseDuration：它不认 min / day，
	// 而且我们要对「裸数字」给出和 PG 不同的解释（秒，不是毫秒）。
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		i++
	}
	if i == 0 {
		return bad()
	}
	num, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || num < 0 || math.IsNaN(num) || math.IsInf(num, 0) {
		return bad()
	}
	var unit time.Duration
	switch strings.ToLower(strings.TrimSpace(s[i:])) {
	case "": // 裸数字 = 秒
		unit = time.Second
	case "ms", "msec", "millisecond", "milliseconds":
		unit = time.Millisecond
	case "s", "sec", "secs", "second", "seconds":
		unit = time.Second
	case "m", "min", "mins", "minute", "minutes":
		unit = time.Minute
	case "h", "hour", "hours":
		unit = time.Hour
	case "d", "day", "days":
		unit = 24 * time.Hour
	default:
		return bad()
	}
	dur := time.Duration(num * float64(unit))
	// 上限一年：再大等于没设，而 time.Duration 是 int64 纳秒，会溢出成负数。
	if dur > 365*24*time.Hour {
		return 0, fmt.Errorf(`invalid value for parameter "statement_timeout": %q (too large)`, v)
	}
	return dur, nil
}

// finishExec 是一次 Exec 结束后的监控收尾：同步事务元信息、处理取消与慢 SQL 超时。
// 调用方必须持着会话锁。
func (d *DB) finishExec(sess *txn.Session, totalTook int64) {
	t := d.Timeouts()

	// 取消（面板 Kill）：执行中的语句没法打断，约定是「跑完就回滚」。
	if sess.Canceled() {
		if sess.InTx() {
			sess.ForceRollback()
		}
		sess.ClearCancel()
		d.act.countKill()
	}

	// 慢 SQL 超时：同样只能在语句结束后判定。整批耗时超阈值就回滚所在事务，
	// 让「一条 SQL 挂住整个事务」不至于一直持锁。
	if t.SlowSQLSec > 0 && sess.InTx() && totalTook > int64(t.SlowSQLSec)*int64(time.Second) {
		sess.ForceRollback()
		d.act.countSlowSQL()
	}

	inTx, txStart, stmts, _ := sess.TxInfo()
	d.act.setTx(sess.ID, inTx, txStart, stmts, time.Time{})
	d.act.set(sess.ID, ActIdle, nil, false)
}

// stmtIntents 取单条语句的表名与读写标记（供监控显示）。
func stmtIntents(st sql.Statement) ([]string, bool) {
	in, err := exec.TableIntents(st)
	if err != nil || len(in) == 0 {
		return nil, false
	}
	names := make([]string, 0, len(in))
	write := false
	for name, mode := range in {
		names = append(names, name)
		if mode == lock.Exclusive {
			write = true
		}
	}
	sort.Strings(names)
	return names, write
}

// noteSlow 在整批语句耗时超过阈值时回调慢日志。
// 按「一次 Exec」而不是按单条语句计时：定位问题时看到的是一整条请求，
// 而且语句耗时各自记过（Result.TookNs），这里关心的是端到端。
func (d *DB) noteSlow(text string, start hrtime.Stamp, stmts int) {
	if d.SlowThreshold <= 0 || d.SlowLog == nil {
		return
	}
	took := time.Duration(hrtime.Since(start))
	if took < d.SlowThreshold {
		return
	}
	d.SlowLog(text, took, stmts)
}

func (d *DB) execOne(sess *txn.Session, st sql.Statement, pre map[string]lock.Mode) (*exec.Result, error) {
	// 语句边界：算截止时刻，跑完清掉。
	//
	// 为什么必须在每条语句上都重算：一个 Exec 里可能有多条语句（多语句批次），
	// 每条各自计时才符合「statement」的语义；也只有这样「SET statement_timeout」
	// 之后的下一条才会拿到新值（SET 自己按旧值跑，和 PG 一致）。
	sess.BeginStatementDeadline()
	defer sess.ClearStatementDeadline()
	start := hrtime.Now()
	res, err := d.execOneInner(sess, st, pre)
	if res != nil {
		res.TookNs = hrtime.Since(start)
	}
	return res, err
}

func (d *DB) execOneInner(sess *txn.Session, st sql.Statement, pre map[string]lock.Mode) (*exec.Result, error) {
	if ts, ok := st.(*sql.TxStmt); ok {
		return d.execTxControl(sess, ts, pre)
	}

	if _, ok := st.(*sql.Checkpoint); ok {
		return d.execCheckpoint(sess)
	}
	if v, ok := st.(*sql.Vacuum); ok {
		return d.execVacuum(sess, v)
	}
	// ANALYZE：收集简单统计（行数、列基数），写进 syscat 供 pg_stats / pg_stat 使用。
	if an, ok := st.(*sql.Analyze); ok {
		return d.execAnalyze(sess, an)
	}

	// SHOW / SET 是会话参数，不碰表、不需要锁，也不受中毒事务影响
	// （真 PG 里 SET 在 aborted 事务里也能执行）。
	if sh, ok := st.(*sql.Show); ok {
		// statement_timeout 是唯一真正保存在会话里的参数，得能回显 ——
		// 否则用户设完没法确认到底生效没有（「SET 了但没效果」是最难受的状态）。
		if strings.EqualFold(strings.TrimSpace(sh.Name), "statement_timeout") {
			return showStatementTimeout(sess), nil
		}
		return exec.ShowResult(sh.Name), nil
	}
	if ss, ok := st.(*sql.SetStmt); ok {
		return d.execSet(sess, ss)
	}
	// DISCARD / RESET / DEALLOCATE：同样是会话级清理，不碰表、不需要锁。
	// 放在中毒事务检查之前，跟 SHOW / SET 一个待遇（客户端断开或还池时会发）。
	if sc, ok := st.(*sql.SessionCleanup); ok {
		// 唯一「真的会清掉东西」的一条：把语句超时恢复成不限。
		// RESET ALL 和 DISCARD ALL 都算 —— 后者是连接回池前的标准动作，
		// 不重置的话一个客户端设的超时会跟着连接传染给下一个使用者。
		d.resetSessionParams(sess, sc)
		return exec.CleanupResult(sc), nil
	}

	// SAVEPOINT 系列也要放在中毒检查之前：ROLLBACK TO 本来就是用来把事务
	// 从中毒状态里救回来的（ORM 的嵌套事务/TransactionScope 全靠这个）。
	if sp, ok := st.(*sql.SavepointStmt); ok {
		return d.execSavepoint(sess, sp)
	}

	if sess.InTx() && sess.Aborted() {
		return nil, ErrAborted
	}
	if sess.InTx() && isDDL(st) {
		return nil, fmt.Errorf("cannot run DDL inside a transaction block (this implementation limitation)")
	}

	intents, err := exec.TableIntents(st)
	if err != nil {
		return nil, err
	}
	// 数据文件丢了 / 页坏了的表：先在这儿挡住，别让它以「0 行」的样子往下走。
	// 一旦写入再落盘，新的空页就把原来那份文件盖掉了 —— 那才是真没救。
	// 检查放在加载之前：加载会把这类表当作空表装进内存，越早拦越干净。
	if !brokenAllowed(st) {
		for name := range intents {
			if e := d.Store.TableBroken(name); e != nil {
				return nil, fmt.Errorf("%w（DROP / TRUNCATE 之后可以重新建表）", e)
			}
		}
	}
	// 按需加载：把这条语句要碰的表先读进内存。
	// 必须放在拿 SchemaMu 之前 —— 加载是磁盘 IO，不能持着锁做。
	//
	// 这一段要单独计时：它是「服务端 19ms、探测每一步却 0.5ms」的答案。
	// 表不在内存时，这里会把整个页文件读进缓冲池 —— 还没轮到任何算子执行，
	// 所以算子树里一分钱都不会显示。再拆一层「读盘占多少」，是因为剩下那部分
	// 是装载自己的开销（建页框、扫元组、打开索引），和磁盘无关。
	var ph exec.Phases
	if len(intents) > 0 {
		names := make([]string, 0, len(intents))
		for n := range intents {
			names = append(names, n)
		}
		// 只有真的要装载才计时：表已经在内存时 LoadTables 是空操作，
		// 而空操作一旦跨核（TSC 各核有偏移）会被量成几百微秒的假装载。
		if d.Store.NeedsLoad(names) {
			io0, pages0, _ := storage.IOSnapshot()
			t0 := hrtime.Now()
			d.Store.LoadTables(names)
			ph.LoadNs = hrtime.Since(t0)
			io1, pages1, _ := storage.IOSnapshot()
			ph.LoadIONs = io1 - io0
			ph.LoadPages = pages1 - pages0
		} else {
			d.Store.LoadTables(names)
		}
	}

	// 1) 先拿表锁（可能长时间等待，此时不持 schema 锁，避免 DDL 被连带阻塞）
	t0 := hrtime.Now()
	stmt, err := sess.BeginStatement(intents)
	ph.LockNs = hrtime.Since(t0)
	if err != nil {
		return nil, err
	}

	// 2) 再执行（DDL 独占 schema，普通语句持读锁）
	//
	// 解锁必须用 defer：引擎里任何一处 panic（曾被「无参函数取 vals[0]」踩到）
	// 都会跳过 Unlock，SchemaMu 被永久占住 —— 之后所有语句、甚至 Close 都会
	// 卡死，整个库看起来像挂了。panic 由 Exec 的 recover 兜住并转成错误，
	// 但锁不能再靠调用顺序保证。
	t0 = hrtime.Now()
	res, execErr := d.execLocked(stmt, st)
	ph.ExecNs = hrtime.Since(t0)
	// 扫描量：从事务计数器取走（取走即清零，所以显式事务里多条语句各算各的）。
	// 放在 End 之前 —— 自动提交会在 End 里把 tx 置空。
	if res != nil {
		if tx := stmt.Tx(); tx != nil {
			res.Scanned = tx.TakeScanRows()
		}
	}
	// lastval() 是会话级的：把本事务最后一次分配的序列值带回会话。
	if v, ok := stmt.Tx().LastSeqValue(); ok {
		sess.SetLastSeq(v)
	}

	// 3) 收尾：语句级回滚 + 自动提交
	t0 = hrtime.Now()
	endErr := stmt.End(execErr)
	ph.EndNs = hrtime.Since(t0)
	// 事务计数（pg_stat_database 的 xact_commit / xact_rollback）
	if execErr != nil {
		syscat.NoteXact(false)
	} else if stmt.Auto() {
		syscat.NoteXact(endErr == nil)
	}
	if endErr != nil {
		return nil, endErr
	}
	if res != nil {
		// 分段交给前端：它按「装载 / 等锁 / 执行 / 收尾」画一条时间去向，
		// 让「服务端 19ms」和「探测每一步 0.5ms」在同一张卡上对上账。
		res.Phases = &ph
	}
	return res, nil
}

func (d *DB) execTxControl(sess *txn.Session, ts *sql.TxStmt, pre map[string]lock.Mode) (*exec.Result, error) {
	switch ts.Kind {
	case "begin":
		if err := sess.Begin(pre); err != nil {
			return nil, err
		}
		// 客户端请求的事务模式只是记下来：godb 恒为 SERIALIZABLE（表级 S/X
		// 两阶段封锁），不降级。回显一下让客户端知道实际生效的级别。
		msg := ""
		if ts.Isolation != "" && ts.Isolation != "serializable" {
			msg = fmt.Sprintf("requested %s isolation, godb always runs SERIALIZABLE", ts.Isolation)
		}
		return &exec.Result{Command: "BEGIN", Tag: "BEGIN", Message: msg}, nil

	case "commit":
		if !sess.InTx() {
			return &exec.Result{Command: "COMMIT", Tag: "COMMIT", Message: "no transaction in progress"}, nil
		}
		// PG 语义：事务已中毒时 COMMIT 等价于 ROLLBACK
		if sess.Aborted() {
			_ = sess.Rollback()
			syscat.NoteXact(false)
			return &exec.Result{Command: "ROLLBACK", Tag: "ROLLBACK", Message: "事务已中止，已回滚"}, nil
		}
		d.Store.SchemaMu.RLock()
		err := sess.Commit()
		d.Store.SchemaMu.RUnlock()
		syscat.NoteXact(err == nil)
		if err != nil {
			return nil, err
		}
		return &exec.Result{Command: "COMMIT", Tag: "COMMIT"}, nil

	case "rollback":
		if !sess.InTx() {
			return &exec.Result{Command: "ROLLBACK", Tag: "ROLLBACK", Message: "no transaction in progress"}, nil
		}
		if err := sess.Rollback(); err != nil {
			return nil, err
		}
		syscat.NoteXact(false)
		return &exec.Result{Command: "ROLLBACK", Tag: "ROLLBACK"}, nil
	}
	return nil, fmt.Errorf("unsupported transaction command")
}

// execLocked 在 schema 锁保护下执行一条语句。DDL 独占，普通语句共享读锁；
// 解锁走 defer，保证 panic 时锁也一定会放开。
func (d *DB) execLocked(stmt *txn.Stmt, st sql.Statement) (*exec.Result, error) {
	if isDDL(st) {
		d.Store.SchemaMu.Lock()
		defer d.Store.SchemaMu.Unlock()
	} else {
		d.Store.SchemaMu.RLock()
		defer d.Store.SchemaMu.RUnlock()
	}
	return d.Engine.ExecStmt(stmt.Tx(), st)
}

// execSavepoint 实现 SAVEPOINT / RELEASE / ROLLBACK TO。
//
// 存储层本来就有语句级快照（Mark/RestoreTo），保存点就是在此基础上再压一层，
// 所以 ROLLBACK TO 能把事务从「中毒」状态里救回来继续用 —— ORM 的嵌套事务
// （Npgsql 的 TransactionScope）依赖这个语义。
func (d *DB) execSavepoint(sess *txn.Session, sp *sql.SavepointStmt) (*exec.Result, error) {
	switch sp.Kind {
	case "savepoint":
		if err := sess.Savepoint(sp.Name); err != nil {
			return nil, err
		}
		return &exec.Result{Command: "SAVEPOINT", Tag: "SAVEPOINT"}, nil
	case "release":
		if err := sess.ReleaseSavepoint(sp.Name); err != nil {
			return nil, err
		}
		return &exec.Result{Command: "RELEASE", Tag: "RELEASE"}, nil
	case "rollback_to":
		if err := sess.RollbackToSavepoint(sp.Name); err != nil {
			return nil, err
		}
		return &exec.Result{Command: "ROLLBACK", Tag: "ROLLBACK"}, nil
	}
	return nil, fmt.Errorf("unsupported savepoint command %q", sp.Kind)
}

func isDDL(st sql.Statement) bool {
	switch st.(type) {
	case *sql.CreateTable, *sql.DropTable, *sql.AlterTable, *sql.CommentOn:
		return true
	}
	return false
}

// brokenAllowed 判断一条语句能不能碰「数据读不出来」的表。
//
// 只有收拾残局的语句放行：DROP 掉它、清空它、改它的结构。其余一律报错 ——
// 因为把一张读不出来的表当成空表来查/写，是最危险的一种「看起来正常」。
func brokenAllowed(st sql.Statement) bool {
	if isDDL(st) {
		return true
	}
	_, trunc := st.(*sql.Truncate)
	return trunc
}

// execAnalyze 扫一遍用户表，收集行数与列基数（distinct 上限 1024 个值）。
func (d *DB) execAnalyze(sess *txn.Session, _ *sql.Analyze) (*exec.Result, error) {
	stmt, err := sess.BeginStatement(nil)
	if err != nil {
		return nil, err
	}
	defer stmt.End(nil)
	tx := stmt.Tx()
	nTables := 0
	for _, t := range d.Cat.Tables {
		if strings.HasPrefix(strings.ToLower(t.Name), "pg_") ||
			strings.HasPrefix(strings.ToLower(t.Name), "information_schema") {
			continue
		}
		cols := make(map[string]syscat.ColStats, len(t.Columns))
		seen := make([]map[string]bool, len(t.Columns))
		for i := range seen {
			seen[i] = map[string]bool{}
		}
		var rows int64
		err := tx.Scan(t.Name, func(_ storage.Ref, row types.Row) error {
			rows++
			for i := range t.Columns {
				if i >= len(row) || row[i].IsNull() {
					continue
				}
				c := t.Columns[i]
				cs := cols[strings.ToLower(c.Name)]
				cs.NotNull++
				// 向量列不统计基数：值里只有 .vec 槽位号，数出来的是「槽位数」而不是
				// 「不同向量的个数」，写进 pg_stats 只会让规划器拿着假数据做决定。
				if len(seen[i]) < 1024 && types.Kind(c.Kind) != types.KVector {
					k, kerr := types.Key([]types.Value{row[i]})
					if kerr != nil {
						return kerr
					}
					seen[i][k] = true
					cs.Distinct = int64(len(seen[i]))
				}
				cols[strings.ToLower(c.Name)] = cs
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		syscat.RecordAnalyze(t.Name, rows, cols)
		nTables++
	}
	return &exec.Result{Command: "ANALYZE", Tag: "ANALYZE",
		Message: fmt.Sprintf("analyzed %d tables", nTables)}, nil
}

// TxState 是会话的事务状态（给前端显示用）。
type TxState struct {
	Active  bool     `json:"active"`
	Aborted bool     `json:"aborted"`
	Changes int      `json:"changes"`
	Held    []string `json:"held,omitempty"`
	WaitNs  int64    `json:"waitNs,omitempty"`
}

// TxState 读取会话当前事务状态。
func (d *DB) TxState(s *txn.Session) TxState {
	s.Lock()
	defer s.Unlock()
	st := TxState{Active: s.InTx(), Aborted: s.Aborted()}
	if tx := s.Current(); tx != nil {
		st.Changes = tx.Changes()
	}
	for name, mode := range s.HeldLocks() {
		st.Held = append(st.Held, name+":"+mode.String())
	}
	if w := s.LastWaitNs(); w > 0 {
		st.WaitNs = w
	}
	return st
}

// Tables 返回所有表结构与行数。
func (d *DB) Tables() []TableInfo {
	d.Store.SchemaMu.RLock()
	defer d.Store.SchemaMu.RUnlock()
	out := make([]TableInfo, 0, len(d.Cat.Tables))
	for _, t := range d.Cat.Tables {
		ti := TableInfo{Name: t.Name, ID: t.ID, Rows: d.Store.RowCount(t.Name), Comment: t.Comment}
		for _, c := range t.Columns {
			ti.Columns = append(ti.Columns, ColumnInfo{
				Name:       c.Name,
				Type:       c.Type().String(),
				NotNull:    c.NotNull,
				PrimaryKey: c.PrimaryKey,
				Unique:     c.Unique,
				Serial:     c.Serial,
				Default:    c.Default,
				Comment:    c.Comment,
			})
		}
		// 外键整条带出去：关系图要画连线和分组，没有它就只能看一堆孤立卡片。
		// 只带出边（本表引用了谁），入边由前端从各表的出边汇总 —— 同一份事实
		// 只在一处表达，少一处不一致的机会。
		for _, fk := range t.ForeignKeys {
			ti.ForeignKeys = append(ti.ForeignKeys, FKInfo{
				Name:       fk.Name,
				Columns:    fk.Columns,
				RefTable:   fk.RefTable,
				RefColumns: fk.RefColumns,
				OnDelete:   fk.OnDelete,
				OnUpdate:   fk.OnUpdate,
			})
		}
		ti.UniqueKeys = uniqueKeysOf(t)
		out = append(out, ti)
	}
	return out
}

// uniqueKeysOf 收集表上的全部唯一键，按列名组合给出。
//
// 顺序不重要（前端按集合比较），但去重重要：单列主键往往同时带着
// PrimaryKey 和 Unique 两个标记，不去重就会让同一件事出现两遍。
func uniqueKeysOf(t *catalog.Table) [][]string {
	var out [][]string
	var pk []string
	for _, c := range t.Columns {
		if c.PrimaryKey {
			pk = append(pk, c.Name)
		}
	}
	if len(pk) > 0 {
		out = append(out, pk)
	}
	for _, c := range t.Columns {
		if c.Unique && !c.PrimaryKey {
			out = append(out, []string{c.Name})
		}
	}
	for _, ix := range t.Indexes {
		if ix.Unique && len(ix.Columns) > 0 {
			out = append(out, ix.Columns)
		}
	}
	return out
}

// LockSnapshot 返回当前锁状态。
func (d *DB) LockSnapshot() lock.Snapshot {
	return d.Locks.Snapshot()
}

// DropAll 删除所有表（用于重置演示库 / 重建示例数据）。
//
// 删之前先把全部表 + 当时的 catalog 复制到 <data>/.trash/：这两个入口
// （POST /api/reset、POST /api/sample）都是一键操作，点错了没有任何补救机会。
// 备份失败就不删 —— 调用方拿到错误比拿到一个空库好。
func (d *DB) DropAll() error {
	d.Store.SchemaMu.Lock()
	defer d.Store.SchemaMu.Unlock()
	if _, err := d.Store.TrashTables(storage.TrashReasonDropAll, nil); err != nil {
		return fmt.Errorf("备份到回收站失败，已取消清空: %w", err)
	}
	names := d.Cat.Names()
	for _, n := range names {
		if err := d.Cat.Drop(n); err != nil {
			return err
		}
		d.Store.DropTable(n)
	}
	if err := d.Cat.Save(d.dir); err != nil {
		return err
	}
	return d.Store.Checkpoint()
}

// sweepSessions 定期回收长期空闲且持有事务的会话，防止锁被永久占用。
// 前端在事务打开期间会定时发心跳请求（刷新活动时间），因此只有真正被遗弃的事务会被回收。
//
// 两档阈值：
//   - 面板上的「慢事务超时」（默认不限）：事务空闲超过它就回滚 —— 这是给用户的保护开关；
//   - 3 分钟遗弃回收：与配置无关的安全网，PG 客户端异常断开时锁不会永久被占。
//
// 5 秒一轮而不是 30 秒：用户把慢事务阈值设成 10 秒时，30 秒的巡检精度等于没设。
func (d *DB) sweepSessions() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-d.stop:
			return
		case <-t.C:
		}
		d.mu.Lock()
		list := make([]*txn.Session, 0, len(d.sessions))
		for _, s := range d.sessions {
			list = append(list, s)
		}
		d.mu.Unlock()
		limit := time.Duration(d.Timeouts().SlowTxIdleSec) * time.Second
		for _, s := range list {
			// 先拿会话锁再读状态：InTx() 读的是裸指针 s.tx，而执行线程会在
			// 持这把锁的情况下改写它。TryLock 成功就说明没人正在执行，此时
			// 读到的状态是一致的；失败则说明这个会话正在跑语句，跳过即可
			// —— 它马上会自己收尾，硬抢锁会把执行打乱。
			if !s.TryLock() {
				continue
			}
			if !s.InTx() {
				s.Unlock()
				continue
			}
			idle := s.Idle()
			slow := limit > 0 && idle > limit
			abandoned := idle > 3*time.Minute
			if !slow && !abandoned {
				s.Unlock()
				continue
			}
			s.ForceRollback()
			s.Unlock()
			if slow {
				d.act.countSlowTx()
			}
		}
		// 空闲超过 10 分钟且没有事务的会话记录没必要留着（会话对象本身也一并在
		// 这里清掉：Web 每开一个浏览器就建一个，长期不清理会慢慢涨）。
		d.act.drop(10 * time.Minute)
	}
}

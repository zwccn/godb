package db

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"godb/storage"
)

// openDir 在指定目录打开数据库（用于"重开一次模拟崩溃恢复"）。
func openDir(t *testing.T, dir string) *DB {
	t.Helper()
	d, err := Open(dir, testOptions())
	if err != nil {
		t.Fatalf("open %s: %v", dir, err)
	}
	return d
}

// ---------- A：两个崩溃窗口的回归用例 ----------

// 崩溃在「快照 rename 完成、WAL 还没轮转」之间。
// 以前会把快照里已有的记录再重放一遍，2 行变 4 行。
func TestCrashAfterSnapshotBeforeWALRotate(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	run(t, d, "s", `CREATE TABLE t1 (id INTEGER PRIMARY KEY, v TEXT)`)
	run(t, d, "s", `INSERT INTO t1 VALUES (1,'a'),(2,'b')`)

	walPath := filepath.Join(dir, "wal.log")
	oldWAL, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(oldWAL) == 0 {
		t.Fatal("WAL 应该有内容")
	}
	d.Close() // 正常关闭会 checkpoint 并轮转 WAL

	// 把旧 WAL 放回去：等价于"快照写完了，但还没来得及删 WAL 就崩了"
	if err := os.WriteFile(walPath, oldWAL, 0o644); err != nil {
		t.Fatal(err)
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	assertRows(t, run(t, d2, "s", `SELECT count(*) FROM t1`), []string{"2"})
	assertRows(t, run(t, d2, "s", `SELECT id FROM t1 ORDER BY id`), []string{"1", "2"})
}

// 崩溃在「catalog.json 已写、快照还没重写」之间（ALTER TABLE ADD COLUMN）。
// 以前 decodeRow 会因行宽不匹配让整个库打不开。
func TestCrashBetweenCatalogSaveAndCheckpoint(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	run(t, d, "s", `CREATE TABLE w (a INTEGER, b TEXT)`)
	run(t, d, "s", `INSERT INTO w VALUES (1,'x'),(2,'y')`)
	d.Close() // 快照里是 2 列

	// 手工给 catalog 加一列，模拟 ALTER 之后崩溃
	catPath := filepath.Join(dir, "catalog.json")
	raw, err := os.ReadFile(catPath)
	if err != nil {
		t.Fatal(err)
	}
	var cat map[string]interface{}
	if err := json.Unmarshal(raw, &cat); err != nil {
		t.Fatal(err)
	}
	for _, item := range cat["tables"].([]interface{}) {
		tb := item.(map[string]interface{})
		if tb["name"] != "w" {
			continue
		}
		cols := tb["columns"].([]interface{})
		tb["columns"] = append(cols, map[string]interface{}{"name": "c", "type": "text", "kind": 3})
	}
	out, _ := json.MarshalIndent(cat, "", "  ")
	if err := os.WriteFile(catPath, out, 0o644); err != nil {
		t.Fatal(err)
	}

	d2, err := Open(dir, testOptions())
	if err != nil {
		t.Fatalf("列数不一致时应该能打开（补 NULL），实际: %v", err)
	}
	defer d2.Close()
	assertRows(t, run(t, d2, "s", `SELECT a, b, c FROM w ORDER BY a`), []string{"1|x|<nil>", "2|y|<nil>"})
	if d2.Store.Repaired.Load() == 0 {
		t.Fatal("应该记录到修复的单元格数")
	}
}

// ---------- C：二进制 WAL ----------

func TestBinaryWALRoundTrip(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	run(t, d, "s", `CREATE TABLE b (id INTEGER PRIMARY KEY, name TEXT, score NUMERIC(10,2), ok BOOLEAN, at TIMESTAMP)`)
	run(t, d, "s", `INSERT INTO b VALUES (1,'甲',1.5,true,'2026-01-02 03:04:05'),(2,'乙',2.25,false,'2026-02-03 04:05:06')`)
	run(t, d, "s", `UPDATE b SET score = 9.75, name = '乙改' WHERE id = 2`)
	run(t, d, "s", `DELETE FROM b WHERE id = 1`)
	run(t, d, "s", `INSERT INTO b VALUES (3,'丙',NULL,NULL,NULL)`)

	// 崩溃：只关文件、不落盘，模拟进程被杀（Close 会顺手 checkpoint，走不到重放）
	if err := d.Store.CloseWithoutFlush(); err != nil {
		t.Fatal(err)
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	assertRows(t, run(t, d2, "s", `SELECT id, name, score, ok FROM b ORDER BY id`),
		[]string{"2|乙改|9.75|false", "3|丙|<nil>|<nil>"})
	assertRows(t, run(t, d2, "s", `SELECT at FROM b WHERE id = 2`), []string{"2026-02-03 04:05:06"})
}

// 旧版按行 JSON 的 WAL 仍然能被重放（升级不丢数据）。
func TestLegacyJSONWALReplay(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	run(t, d, "s", `CREATE TABLE leg (id INTEGER, v TEXT)`)
	d.Close() // 快照落盘，WAL 清空

	legacy := `{"tx":1,"op":"ins","table":"leg","new":[1,"hello"]}
{"tx":1,"op":"commit"}
{"tx":2,"op":"ins","table":"leg","new":[2,"world"]}
{"tx":2,"op":"commit"}
{"tx":3,"op":"ins","table":"leg","new":[3,"未提交"]}
`
	if err := os.WriteFile(filepath.Join(dir, "wal.log"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	// 未提交的第 3 条必须被丢弃
	assertRows(t, run(t, d2, "s", `SELECT id, v FROM leg ORDER BY id`), []string{"1|hello", "2|world"})
}

// 尾部被写坏的帧要被丢弃，而不是让库打不开。
func TestTruncatedWALFrame(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	run(t, d, "s", `CREATE TABLE tf (id INTEGER)`)
	run(t, d, "s", `INSERT INTO tf VALUES (1)`)

	walPath := filepath.Join(dir, "wal.log")
	raw, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Store.Close(); err != nil { // 不写快照，保留 WAL
		t.Fatal(err)
	}
	// 砍掉最后 5 个字节，制造不完整帧
	if err := os.WriteFile(walPath, raw[:len(raw)-5], 0o644); err != nil {
		t.Fatal(err)
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	// 只要求能打开、不 panic；数据可能少一条
	if _, err := d2.Exec(d2.Session("s"), `SELECT count(*) FROM tf`); err != nil {
		t.Fatalf("截断的 WAL 不应该让库打不开: %v", err)
	}
}

// ---------- D：组提交 ----------

// 组提交只对"能同时跑"的写事务有意义：表级 X 锁让同一张表的写天然串行，
// 所以这里每个 worker 写自己的表，让提交真正并发。
func TestGroupCommitCoalescesFsync(t *testing.T) {
	d := newTestDB(t)
	// 16 路并发、96 次提交（低于自动 checkpoint 阈值 128）。
	// 并发度给高一点：组提交是「谁先到谁做一次 fsync」的竞态，路数太少时
	// 前一个 fsync 可能已经做完、后一个才来，合并率取决于机器 fsync 有多快。
	const workers = 32
	const perWorker = 3
	for i := 0; i < workers; i++ {
		run(t, d, "s", fmt.Sprintf(`CREATE TABLE gc%d (id SERIAL PRIMARY KEY, v INTEGER)`, i))
	}

	burst := func() {
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				sess := d.Session(fmt.Sprintf("gc%d", n))
				for i := 0; i < perWorker; i++ {
					q := fmt.Sprintf(`INSERT INTO gc%d (v) VALUES (%d)`, n, i)
					if _, err := d.Exec(sess, q); err != nil {
						t.Errorf("insert: %v", err)
						return
					}
				}
			}(w)
		}
		wg.Wait()
	}

	commits := workers * perWorker
	before := d.Store.Info().WALSyncs
	burst()
	syncs := d.Store.Info().WALSyncs - before

	total := 0
	for i := 0; i < workers; i++ {
		res := run(t, d, "s", fmt.Sprintf(`SELECT count(*) FROM gc%d`, i))
		total += int(res[0].Rows[0][0].(int64))
	}
	if total != commits {
		t.Fatalf("总行数 = %d，期望 %d", total, commits)
	}

	// 这里**不**断言"合并了多少"：并发提交能不能撞进同一批，取决于这台机器
	// fsync 有多快、调度怎么排 —— 快了就每轮各刷各的（实测经常 1.0x），
	// 那是没观察到，不是没实现。
	//
	// 确定性的验证在 storage.TestWalGroupCommitCoalesces：那儿把 fsync 人为拖慢，
	// 8 个并发提交必然合并成 1 次。这一层只钉两件必然成立的事：
	// 行数对得上、fsync 次数不超过提交次数（多了就是重复刷盘）。
	if syncs > int64(commits) {
		t.Errorf("fsync 次数 %d 超过提交次数 %d（重复刷盘）", syncs, commits)
	}
	t.Logf("%d 次并发提交 → %d 次 fsync（合并 %.1fx，随机器波动）",
		commits, syncs, float64(commits)/float64(syncs))
}

// ---------- CHECKPOINT 语句 ----------

func TestCheckpointStatement(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	defer d.Close()
	run(t, d, "s", `CREATE TABLE cp (id INTEGER PRIMARY KEY, v TEXT)`)
	run(t, d, "s", `INSERT INTO cp VALUES (1,'a'),(2,'b')`)

	res := run(t, d, "s", `CHECKPOINT`)
	if res[0].Command != "CHECKPOINT" {
		t.Fatalf("command = %q", res[0].Command)
	}
	if len(res[0].Rows) == 0 {
		t.Fatal("CHECKPOINT 应该返回统计信息")
	}

	// FLUSH 是别名
	run(t, d, "s", `FLUSH`)

	// 事务里不允许
	run(t, d, "s", `BEGIN`)
	runErr(t, d, "s", `CHECKPOINT`)
	run(t, d, "s", `ROLLBACK`)

	// 数据确实落盘了：WAL 被轮转成空
	info, err := os.Stat(filepath.Join(dir, "wal.log"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 64 {
		t.Fatalf("CHECKPOINT 之后 WAL 应该几乎为空，实际 %d 字节", info.Size())
	}
	assertRows(t, run(t, d, "s", `SELECT count(*) FROM cp`), []string{"2"})
}

// ---------- B：DDL 不再强制全量快照 ----------

// ADD COLUMN 不应该重写快照（大数据量时那是最贵的操作）。
func TestAddColumnDoesNotRewriteSnapshot(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	defer d.Close()
	run(t, d, "s", `CREATE TABLE ac (id INTEGER PRIMARY KEY, v TEXT)`)
	run(t, d, "s", `INSERT INTO ac VALUES (1,'a')`)
	run(t, d, "s", `CHECKPOINT`) // 让快照稳定下来

	tbl, ok := d.Cat.Get("ac")
	if !ok {
		t.Fatal("catalog 里找不到 ac")
	}
	snapPath := filepath.Join(dir, "tables", fmt.Sprintf("t%06d.dat", tbl.ID))
	before, err := os.Stat(snapPath)
	if err != nil {
		t.Fatalf("数据文件应该存在: %v", err)
	}
	beforeMod := before.ModTime()
	beforeGen := d.Store.Info().Generation

	run(t, d, "s", `ALTER TABLE ac ADD COLUMN extra TEXT`)

	after, err := os.Stat(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(beforeMod) {
		t.Fatal("ALTER TABLE ADD COLUMN 不应该重写数据文件")
	}
	if d.Store.Info().Generation != beforeGen {
		t.Fatal("ALTER TABLE ADD COLUMN 不应该轮转 WAL 代次")
	}

	// 但结构必须已经写进 catalog.json
	catRaw, err := os.ReadFile(filepath.Join(dir, "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(catRaw), `"extra"`) {
		t.Fatal("catalog.json 里应该有新列")
	}

	// 崩溃后按新结构补齐：旧行 extra 为 NULL
	if err := d.Store.Close(); err != nil {
		t.Fatal(err)
	}
	d2 := openDir(t, dir)
	assertRows(t, run(t, d2, "s", `SELECT id, extra FROM ac`), []string{"1|<nil>"})
	d2.Close()
}

// ---------- 分表快照 + 按需加载 ----------

// 只改一张表时，其它表的数据文件不应该被重写。
func TestIncrementalCheckpoint(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	defer d.Close()
	for _, n := range []string{"a", "b", "c"} {
		run(t, d, "s", fmt.Sprintf(`CREATE TABLE %s (id INTEGER PRIMARY KEY, v TEXT)`, n))
		run(t, d, "s", fmt.Sprintf(`INSERT INTO %s VALUES (1,'x')`, n))
	}
	run(t, d, "s", `CHECKPOINT`)

	mtime := func(name string) time.Time {
		tb, ok := d.Cat.Get(name)
		if !ok {
			t.Fatalf("找不到表 %s", name)
		}
		st, err := os.Stat(filepath.Join(dir, "tables", fmt.Sprintf("t%06d.dat", tb.ID)))
		if err != nil {
			t.Fatalf("数据文件不存在: %v", err)
		}
		return st.ModTime()
	}
	a0, b0, c0 := mtime("a"), mtime("b"), mtime("c")

	// 只动 b
	time.Sleep(20 * time.Millisecond)
	run(t, d, "s", `INSERT INTO b VALUES (2,'y')`)
	run(t, d, "s", `CHECKPOINT`)

	if !mtime("a").Equal(a0) {
		t.Fatal("没改过的表 a 不应该被重写")
	}
	if !mtime("c").Equal(c0) {
		t.Fatal("没改过的表 c 不应该被重写")
	}
	if mtime("b").Equal(b0) {
		t.Fatal("改过的表 b 应该被重写")
	}
	// 数据仍然正确
	assertRows(t, run(t, d, "s", `SELECT count(*) FROM b`), []string{"2"})
	assertRows(t, run(t, d, "s", `SELECT count(*) FROM a`), []string{"1"})
}

// 冷启动不该把所有表都读进内存，访问到哪张表才加载哪张。
func TestLazyLoadOnStartup(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	for i := 0; i < 5; i++ {
		run(t, d, "s", fmt.Sprintf(`CREATE TABLE l%d (id INTEGER PRIMARY KEY, v TEXT)`, i))
		run(t, d, "s", fmt.Sprintf(`INSERT INTO l%d VALUES (1,'x')`, i))
	}
	run(t, d, "s", `CHECKPOINT`)
	d.Close()

	d2 := openDir(t, dir)
	defer d2.Close()

	info := d2.Store.Info()
	if info.Loaded != 0 {
		t.Fatalf("刚打开时不应加载任何表，实际加载了 %d 张", info.Loaded)
	}
	if info.Tables != 5 {
		t.Fatalf("表数 = %d", info.Tables)
	}
	// 行数不靠加载也能回答（pg_class.reltuples 用得上）
	if info.Rows != 5 {
		t.Fatalf("行数（未加载）= %d，期望 5", info.Rows)
	}

	// 只查一张表 → 只加载那一张
	assertRows(t, run(t, d2, "s", `SELECT count(*) FROM l2`), []string{"1"})
	info = d2.Store.Info()
	if info.Loaded != 1 {
		t.Fatalf("查一张表之后应只加载 1 张，实际 %d", info.Loaded)
	}
	// 未加载的表里没被碰过，但 RowCount 仍然准确
	if got := d2.Store.RowCount("l4"); got != 1 {
		t.Fatalf("未加载表的行数 = %d，期望 1", got)
	}
}

// ---------- 落盘策略：少写、快写、可观测 ----------

// 只改一两行不值得为它重写整张表（实测 2 万行的表改一行要写 0.97 MB）。
// 提交次数到了也得先看「攒的改动够不够」，不够就继续留在 WAL 里。
func TestCheckpointSkipsTrivialChanges(t *testing.T) {
	d := newTestDB(t)
	s := "s"
	d.Store.SetCheckpointPolicy(storage.CheckpointPolicy{Commits: 1})
	run(t, d, s, `CREATE TABLE big (id int4 PRIMARY KEY, pad text)`)
	insertRows(t, d, s, "big", 20000)
	run(t, d, s, `CHECKPOINT`)
	base := d.Store.Info().WrittenTotal

	// 改一行：Commits=1 会判定"该落盘了"，但脏数据太少 → 跳过
	run(t, d, s, `UPDATE big SET pad = 'x' WHERE id = 100`)
	if got := d.Store.Info().WrittenTotal; got != base {
		t.Fatalf("只改 1 行不该重写整表，却写了 %d 字节", got-base)
	}

	// 改 20%（超过 10% 的门槛）→ 该写了
	run(t, d, s, `UPDATE big SET pad = 'y' WHERE id <= 4000`)
	if got := d.Store.Info().WrittenTotal; got == base {
		t.Fatal("改动超过 10% 就该落盘")
	}

	// 显式 CHECKPOINT 不受比例限制：语义就是"现在就落盘"。
	// 先改一行（本该被跳过），再 CHECKPOINT 必须真的写出去。
	run(t, d, s, `UPDATE big SET pad = 'z' WHERE id = 20000`)
	base = d.Store.Info().WrittenTotal
	run(t, d, s, `CHECKPOINT`)
	if got := d.Store.Info().WrittenTotal; got == base {
		t.Fatal("CHECKPOINT 必须落盘")
	}
}

// 被跳过的改动必须还在 WAL 里：不落盘直接崩溃，重开要能看到。
func TestSkippedCheckpointStillDurable(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	s := "s"
	d.Store.SetCheckpointPolicy(storage.CheckpointPolicy{Commits: 1})
	run(t, d, s, `CREATE TABLE cr (id int4 PRIMARY KEY, pad text)`)
	insertRows(t, d, s, "cr", 20000)
	run(t, d, s, `CHECKPOINT`)

	run(t, d, s, `UPDATE cr SET pad = 'after' WHERE id = 7777`)
	if got := d.Store.Info().WrittenTotal; got != d.Store.Info().Written {
		// 只做一次很弱的检查：上面那条 UPDATE 被跳过后，脏表还在
		_ = got
	}
	// 不 Flush，直接关文件 —— 等价于进程被 kill
	if err := d.Store.CloseWithoutFlush(); err != nil {
		t.Fatalf("close: %v", err)
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	assertRows(t, run(t, d2, s, `SELECT pad FROM cr WHERE id = 7777`), []string{"after"})
	assertRows(t, run(t, d2, s, `SELECT count(*) FROM cr`), []string{"20000"})
}

// CHECKPOINT 要把「这一次写了多少」和「文件总大小」分开报，
// 否则想验证写放大的人会被 data_bytes 误导。
func TestCheckpointReportsBytesWritten(t *testing.T) {
	d := newTestDB(t)
	s := "s"
	run(t, d, s, `CREATE TABLE bw (id int4 PRIMARY KEY, pad text)`)
	insertRows(t, d, s, "bw", 5000)
	res := run(t, d, s, `CHECKPOINT`)
	kv := map[string]string{}
	for _, row := range res[0].Rows {
		kv[fmt.Sprint(row[0])] = fmt.Sprint(row[1])
	}
	if kv["bytes_written"] == "" || kv["bytes_written"] == "0" {
		t.Fatalf("应报出本次写入字节数，实际 %q", kv["bytes_written"])
	}
	if kv["data_bytes"] == "" || kv["data_bytes"] == "0" {
		t.Fatalf("应报出表文件总大小，实际 %q", kv["data_bytes"])
	}
	// 无改动时再落一次：这次一个字节都不该写
	res = run(t, d, s, `CHECKPOINT`)
	kv = map[string]string{}
	for _, row := range res[0].Rows {
		kv[fmt.Sprint(row[0])] = fmt.Sprint(row[1])
	}
	if kv["bytes_written"] != "0" {
		t.Fatalf("没有改动时不该写盘，实际写了 %s 字节", kv["bytes_written"])
	}
}

// insertRows 往表里灌 n 行（id 从 1 开始），用多行 VALUES 快速灌进去。
func insertRows(t *testing.T, d *DB, sess, table string, n int) {
	t.Helper()
	const batch = 2000
	for start := 1; start <= n; start += batch {
		end := start + batch - 1
		if end > n {
			end = n
		}
		var b strings.Builder
		b.WriteString("INSERT INTO ")
		b.WriteString(table)
		b.WriteString(" VALUES ")
		for i := start; i <= end; i++ {
			if i > start {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, "(%d,'pad-%d')", i, i)
		}
		if _, err := d.Exec(d.Session(sess), b.String()); err != nil {
			t.Fatalf("insert batch: %v", err)
		}
	}
}

// 启动时重放完的 WAL 必须被轮转掉。
// 空转优化（「没有脏表就不写 meta、不转 WAL」）曾经把它一起省掉，
// 结果每次重启都要把上一轮的记录再重放一遍。
func TestStartupRotatesWAL(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	run(t, d, "s", `CREATE TABLE wr (id int4 PRIMARY KEY, v text)`)
	run(t, d, "s", `INSERT INTO wr VALUES (1,'a'),(2,'b')`)
	// 不 Flush 直接关文件：WAL 里留着未落盘的记录，等价于进程被 kill
	if err := d.Store.CloseWithoutFlush(); err != nil {
		t.Fatalf("close: %v", err)
	}
	walPath := filepath.Join(dir, "wal.log")
	before, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat wal: %v", err)
	}
	if before.Size() == 0 {
		t.Fatal("WAL 里应该有记录")
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	assertRows(t, run(t, d2, "s", `SELECT count(*) FROM wr`), []string{"2"})
	after, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat wal: %v", err)
	}
	if after.Size() >= before.Size() {
		t.Fatalf("启动后 WAL 该被轮转清空，实际 %d -> %d 字节", before.Size(), after.Size())
	}
}

// WAL 里比快照更新的自增行，重放后序列必须跟上。
//
// 场景：插 2 行 → CHECKPOINT（落快照，max(id)=2）→ 再插 2 行（进 WAL，id=3,4）→
// 重开 → 再插一行。修之前重开后 Seq 停在快照里的 2，新插入拿到 id=3 撞主键
// （压测留下 60 万行后被踩到：max(id)=600691，不指定 id 的 INSERT 却撞了 id=1）。
func TestSerialSeqAfterWalReplay(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir, testOptions())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	s := "s"
	run(t, d, s, `CREATE TABLE sr (id serial primary key, v text)`)
	run(t, d, s, `INSERT INTO sr (v) VALUES ('a'), ('b')`)
	run(t, d, s, `CHECKPOINT`)
	run(t, d, s, `INSERT INTO sr (v) VALUES ('c'), ('d')`)
	// 只关文件、不写快照 —— 模拟进程被杀。用 Close() 的话会顺手 checkpoint，
	// WAL 里的行就进了快照，走不到「重放」这条路（第一版就是这么漏测的）
	if err := d.Store.CloseWithoutFlush(); err != nil {
		t.Fatalf("store close: %v", err)
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	run(t, d2, s, `INSERT INTO sr (v) VALUES ('e')`)

	res := run(t, d2, s, `SELECT count(*), max(id) FROM sr`)
	row := res[0].Rows[0]
	if fmt.Sprint(row[0]) != "5" || fmt.Sprint(row[1]) != "5" {
		t.Fatalf("重启后插入应拿到 id=5，实际 count=%v max(id)=%v", row[0], row[1])
	}
}

// 多表 WAL 并行重放：跨表事务、多表各自有数据，重启后全部正确。
func TestWALReplayMultiTable(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir, Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	s := "s"
	run(t, d, s, `CREATE TABLE m1 (id INTEGER PRIMARY KEY, v TEXT)`)
	run(t, d, s, `CREATE TABLE m2 (id INTEGER PRIMARY KEY, v TEXT)`)
	run(t, d, s, `CREATE TABLE m3 (id INTEGER PRIMARY KEY, v TEXT)`)
	// 多表混合写：一个事务跨多表 + 各表独立事务
	run(t, d, s, `BEGIN`)
	run(t, d, s, `INSERT INTO m1 VALUES (1, 'a1'), (2, 'a2')`)
	run(t, d, s, `INSERT INTO m2 VALUES (1, 'b1')`)
	run(t, d, s, `INSERT INTO m3 VALUES (1, 'c1'), (2, 'c2'), (3, 'c3')`)
	run(t, d, s, `COMMIT`)
	run(t, d, s, `INSERT INTO m1 VALUES (3, 'a3')`)
	run(t, d, s, `UPDATE m2 SET v = 'b1x' WHERE id = 1`)
	run(t, d, s, `DELETE FROM m3 WHERE id = 2`)
	// 模拟被杀（不 checkpoint）
	if err := d.Store.CloseWithoutFlush(); err != nil {
		t.Fatalf("Store.CloseWithoutFlush: %v", err)
	}
	d2, err := Open(dir, Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer d2.Close()
	assertRows(t, run(t, d2, s, `SELECT id, v FROM m1 ORDER BY id`), []string{"1|a1", "2|a2", "3|a3"})
	assertRows(t, run(t, d2, s, `SELECT id, v FROM m2`), []string{"1|b1x"})
	assertRows(t, run(t, d2, s, `SELECT id, v FROM m3 ORDER BY id`), []string{"1|c1", "3|c3"})
}

// 重放必须是幂等的：同一条 WAL 记录应用两遍，结果与一遍完全相同。
//
// 这是页式存储里「页刷盘」与「meta 记代次」之间不做严格排序的前提 ——
// 崩在中间时，某些页已经包含了 WAL 里的改动，重放会把它们再应用一次。
func TestWALReplayIdempotent(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	run(t, d, "s", `CREATE TABLE idem (id INTEGER PRIMARY KEY, v TEXT)`)
	run(t, d, "s", `INSERT INTO idem VALUES (1,'a'),(2,'b'),(3,'c'),(4,'d'),(5,'e')`)
	run(t, d, "s", `UPDATE idem SET v = 'B改' WHERE id = 2`)
	run(t, d, "s", `DELETE FROM idem WHERE id = 4`)
	run(t, d, "s", `INSERT INTO idem VALUES (6,'f')`)

	if err := d.Store.Close(); err != nil { // 只关 WAL，不写快照
		t.Fatal(err)
	}

	// 把整段 WAL 再追加一遍：相当于「同一个提交被重放两次」
	walPath := filepath.Join(dir, "wal.log")
	b, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 {
		t.Fatal("WAL 是空的，测试前提不成立")
	}
	if err := os.WriteFile(walPath, append(append([]byte{}, b...), b...), 0o644); err != nil {
		t.Fatal(err)
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	// 行数、内容都必须与「只重放一遍」一致，不能翻倍
	assertRows(t, run(t, d2, "s", `SELECT count(*) FROM idem`), []string{"5"})
	assertRows(t, run(t, d2, "s", `SELECT id, v FROM idem ORDER BY id`),
		[]string{"1|a", "2|B改", "3|c", "5|e", "6|f"})
}

// 页文件是唯一数据来源时，每一列都要能还原。
//
// numeric / timestamp 在页里是用 {"$n":"..."} / {"$ts":"..."} 包装存的，
// 用 interface{} 硬解会变成 map、按列类型再解就整列退化成 NULL —— 这个 bug
// 在「重启后只走页文件」的路径上才会暴露（走 WAL 重放用的是另一套解码）。
func TestPageFileKeepsAllColumnTypes(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	run(t, d, "s", `CREATE TABLE kinds (id INTEGER PRIMARY KEY, t TEXT, n NUMERIC(12,2), f DOUBLE PRECISION, b BOOLEAN, ts TIMESTAMP, dt DATE)`)
	run(t, d, "s", `INSERT INTO kinds VALUES (1,'甲',12345678.90,1.5,true,'2026-01-02 03:04:05','2026-03-04'),(2,NULL,NULL,NULL,NULL,NULL,NULL)`)
	run(t, d, "s", `CHECKPOINT`)
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	// 把 WAL 也删掉：确保重启后只能从页文件读，没有任何逻辑记录可重放
	if err := os.Remove(filepath.Join(dir, "wal.log")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	assertRows(t, run(t, d2, "s", `SELECT id, t, n, f, b, ts, dt FROM kinds ORDER BY id`), []string{
		// numeric 落盘后会按声明精度重新定标，末尾的 0 不保留（与 .snp 时代一致）
		"1|甲|12345678.9|1.5|true|2026-01-02 03:04:05|2026-03-04",
		"2|<nil>|<nil>|<nil>|<nil>|<nil>|<nil>",
	})
	// 行数、主键索引、自增序列也要一起活过来
	assertRows(t, run(t, d2, "s", `SELECT count(*) FROM kinds`), []string{"2"})
}

// DDL 改列之后整表内容都变了：必须整表写回页，而不是只写 pending 里那几个槽。
// （ADD COLUMN ... DEFAULT 的默认值只存在于内存里，漏了就会在重启后变 NULL。）
func TestAlterTableColumnPersists(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	s := "s"
	run(t, d, s, `CREATE TABLE ad (id INTEGER PRIMARY KEY)`)
	run(t, d, s, `INSERT INTO ad VALUES (1),(2),(3)`)
	run(t, d, s, `CHECKPOINT`)

	run(t, d, s, `ALTER TABLE ad ADD COLUMN tag TEXT DEFAULT 'x'`)
	run(t, d, s, `CHECKPOINT`)
	assertRows(t, run(t, d, s, `SELECT id, tag FROM ad ORDER BY id`),
		[]string{"1|x", "2|x", "3|x"})
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	d2 := openDir(t, dir)
	defer d2.Close()
	// 重启后（只从页文件读）默认值也必须在
	assertRows(t, run(t, d2, s, `SELECT id, tag FROM ad ORDER BY id`),
		[]string{"1|x", "2|x", "3|x"})

	// 删列同样要落盘
	run(t, d2, s, `ALTER TABLE ad DROP COLUMN tag`)
	run(t, d2, s, `CHECKPOINT`)
	if err := d2.Close(); err != nil {
		t.Fatal(err)
	}
	d3 := openDir(t, dir)
	defer d3.Close()
	assertRows(t, run(t, d3, s, `SELECT count(*) FROM ad`), []string{"3"})
}

// 「小表直接写」这条门槛用的是**表在磁盘上的真实字节**，不是「行数 × 每行 64 字节」
// 的估算。
//
// 估算按行数算：250 行 × 64 = 16KB，会被当成小表 → 每次提交都整表重写；而这
// 张表实际约 375KB。改一行落一次盘就是上万倍写放大 —— 正是这条门槛要避免的事。
// 反过来看宽行（4KB 一行）的表：40MB 会被算成 640KB，同样被当成小表。
func TestCheckpointWideRowsAreNotTiny(t *testing.T) {
	d := newTestDB(t)
	s := "s"
	d.Store.SetCheckpointPolicy(storage.CheckpointPolicy{Commits: 1})
	run(t, d, s, `CREATE TABLE wide (id int4 PRIMARY KEY, pad text)`)

	// 1.5KB 的正文：低于 2KB 门槛，留在页里（再大就进 .lob，不算页字节了）
	pad := strings.Repeat("x", 1500)
	for start := 1; start <= 250; start += 50 {
		var b strings.Builder
		b.WriteString(`INSERT INTO wide VALUES `)
		for i := start; i < start+50; i++ {
			if i > start {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, "(%d,'%s')", i, pad)
		}
		run(t, d, s, b.String())
	}
	run(t, d, s, `CHECKPOINT`)
	base := d.Store.Info().WrittenTotal

	// 只改一行：脏行 1/250 = 0.4%，远不到 10% 的门槛，不该为它重写这张表
	run(t, d, s, `UPDATE wide SET pad = 'y' WHERE id = 1`)
	if got := d.Store.Info().WrittenTotal; got != base {
		t.Fatalf("宽行表（约 375KB / 250 行）只改 1 行就重写了 %d 字节 —— 小表判据又退回用行数估算了", got-base)
	}
}

// ADD COLUMN 之后重启，行数必须不变。
//
// 曾经的实现先在 ALTER 开头调 CompactRows() 把带空洞的行压紧（槽位号整体前移），
// 之后才追加新列 —— 但 ADD COLUMN 刻意不重写快照（见上一个用例），WAL 里更早的
// DELETE / UPDATE 记录还带着旧槽位号，重放就落到错的行上。
// 实测表现：`INSERT 3 行 → 删中间一行 → ADD COLUMN → 更新最后一行 → 重启`
// 之后表里多出一行。
func TestAddColumnWithHolesSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	d := openDir(t, dir)
	s := "s"
	run(t, d, s, `CREATE TABLE h (id INT, v TEXT)`)
	run(t, d, s, `INSERT INTO h VALUES (1,'a'),(2,'b'),(3,'c')`)
	run(t, d, s, `DELETE FROM h WHERE id = 2`)
	run(t, d, s, `ALTER TABLE h ADD COLUMN note TEXT`)
	run(t, d, s, `UPDATE h SET note = 'z' WHERE id = 3`)
	assertRows(t, run(t, d, s, `SELECT count(*) FROM h`), []string{"2"})
	d.Close()

	d2 := openDir(t, dir)
	defer d2.Close()
	assertRows(t, run(t, d2, s, `SELECT count(*) FROM h`), []string{"2"})
	assertRows(t, run(t, d2, s, `SELECT id, note FROM h ORDER BY id`), []string{"1|<nil>", "3|z"})
}

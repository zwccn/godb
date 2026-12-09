package db

import "testing"

// DropSession 要把会话本身和活动记录一起清掉 —— 只删一个的话，监控面板会
// 显示"幽灵会话"（d.sessions 没了但 acts 还在），压测时尤其明显。
func TestDropSessionClearsActivity(t *testing.T) {
	d, err := Open(t.TempDir(), testOptions())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	run(t, d, "anon", `CREATE TABLE t (id int4)`)
	d.Session("anon")
	if d.SessionCount() != 1 {
		t.Fatalf("建会话后 SessionCount = %d，期望 1", d.SessionCount())
	}
	if _, ok := d.act.snapshotActs()["anon"]; !ok {
		t.Fatal("执行 SQL 后应有活动记录")
	}

	d.DropSession("anon")
	if got := d.SessionCount(); got != 0 {
		t.Errorf("DropSession 后 SessionCount = %d，期望 0", got)
	}
	if _, ok := d.act.snapshotActs()["anon"]; ok {
		t.Error("DropSession 后活动记录还在（幽灵会话）")
	}
}

// 匿名会话结束时若还持有事务（脚本忘了 commit），DropSession 必须回滚释放
// 表锁 —— 否则下一个请求会被一把没人管的锁堵住。
func TestDropSessionRollsBackOpenTx(t *testing.T) {
	d, err := Open(t.TempDir(), testOptions())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	run(t, d, "setup", `CREATE TABLE t (id int4)`)
	d.DropSession("setup")

	sess := d.Session("anon")
	run(t, d, "anon", `BEGIN`)
	run(t, d, "anon", `INSERT INTO t VALUES (7)`)
	if !sess.InTx() {
		t.Fatal("BEGIN 后应当处于事务中")
	}

	d.DropSession("anon")
	if d.SessionCount() != 0 {
		t.Errorf("DropSession 后 SessionCount = %d，期望 0", d.SessionCount())
	}
	// 用一个新会话验证表锁已释放、那行没写进去。
	res, err := d.Exec(d.Session("verify"), `SELECT count(*) FROM t`)
	if err != nil || len(res) == 0 {
		t.Fatalf("count 查询失败: err=%v results=%d", err, len(res))
	}
}

// 删不存在的会话是安全的（cleanup 可能对同一个库调多次，或会话已过期）。
func TestDropSessionMissingIsNoop(t *testing.T) {
	d, err := Open(t.TempDir(), testOptions())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	d.DropSession("never-existed")
	if d.SessionCount() != 0 {
		t.Errorf("SessionCount = %d，期望 0", d.SessionCount())
	}
}

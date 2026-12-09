package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TestLazySession_TextScriptNoSession 是这次优化的核心验收：
// 只输出文本的脚本跑多少次都不该在 d.sessions 里留下东西。
func TestLazySession_TextScriptNoSession(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "hello.js", `Response.Text("hello");`)

	before := s.DB.SessionCount()
	for i := 0; i < 30; i++ {
		rr := runApp(t, s, "GET", "/app/hello", "", nil)
		if rr.Code != 200 || strings.TrimSpace(rr.Body.String()) != "hello" {
			t.Fatalf("第 %d 次请求: 状态 %d body=%q", i, rr.Code, rr.Body.String())
		}
	}
	if got := s.DB.SessionCount(); got != before {
		t.Errorf("纯文本脚本跑了 30 次，会话数 %d → %d，期望不变", before, got)
	}
}

// TestLazySession_SQLBuildsThenDrops 验证：真执行 SQL 才建会话，且匿名请求
// （压测/API 客户端不带 cookie）在请求结束就把会话删掉。
func TestLazySession_SQLBuildsThenDrops(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "q.js", `Response.Json({ n: db.query("select 1 as n").length });`)

	before := s.DB.SessionCount()
	for i := 0; i < 10; i++ {
		rr := runApp(t, s, "GET", "/app/q", "", nil)
		if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"n":1`) {
			t.Fatalf("第 %d 次请求: 状态 %d body=%q", i, rr.Code, rr.Body.String())
		}
		if got := s.DB.SessionCount(); got != before {
			t.Errorf("第 %d 次请求结束后会话数 %d，期望回到 %d（匿名会话应即弃）", i, got, before)
		}
	}
}

// TestScriptSessionsAlwaysEphemeral 验证 /app/* 脚本路径：即使请求带了
// X-Godb-Session 头，脚本会话也一律即弃 —— 站点脚本不能借浏览器会话身份
// 触发跨请求事务。脚本内事务必须在同一脚本内闭合（jsapp_db.go 强制）。
func TestScriptSessionsAlwaysEphemeral(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "q.js", `Response.Text(String(db.query("select 1 as n").length));`)

	before := s.DB.SessionCount()
	headers := map[string]string{sessionHeader: "scriptsid1234", keepHeader: "1"}
	for i := 0; i < 5; i++ {
		rr := runApp(t, s, "GET", "/app/q", "", headers)
		if rr.Code != 200 {
			t.Fatalf("第 %d 次请求 %d: %s", i, rr.Code, rr.Body.String())
		}
		if got := s.DB.SessionCount(); got != before {
			t.Errorf("第 %d 次脚本请求后会话数 %d，期望 %d（脚本会话一律即弃）", i, got, before)
		}
	}
}

// TestSessionGroup_CancelBuildsNothing 验证 cancel 在会话还没建时不会"顺手建一个"。
func TestSessionGroup_CancelBuildsNothing(t *testing.T) {
	s, _ := jsAppServer(t)
	g := s.newSessionGroup(httptest.NewRecorder(), httptest.NewRequest("GET", "/app/x", nil))
	h := g.member(s.DB)

	before := s.DB.SessionCount()
	g.cancel()
	if h.sessionIfCreated() != nil {
		t.Error("cancel 不应创建会话")
	}
	if got := s.DB.SessionCount(); got != before {
		t.Errorf("cancel 后会话数 %d，期望 %d", got, before)
	}
}

// TestLazySession_ChainQueryBuildsSession 验证链式查询也触发惰性会话
// （链式最终走 run → holder.get，不该绕过）。
func TestLazySession_ChainQueryBuildsSession(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "chain.js", `
Response.Text(String(db.query("create table if not exists t_chain (id int primary key)")  , db.query("insert into t_chain values (1)")));
const rows = db.from("t_chain").where("id = 1").all();
Response.Text(String(rows.length));
`)
	before := s.DB.SessionCount()
	rr := runApp(t, s, "GET", "/app/chain", "", nil)
	if rr.Code != 200 {
		t.Fatalf("%d: %s", rr.Code, rr.Body.String())
	}
	if got := s.DB.SessionCount(); got != before {
		t.Errorf("有 SQL 的链式请求后会话数 %d，期望 %d（匿名即弃）", got, before)
	}
}

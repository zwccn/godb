package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 新会话策略的核心验收：
//   - 默认（无 keep 头）：每次请求一次性会话，结束即弃，会话数不涨；
//   - 显式 keep：会话跨请求复用，BEGIN 留得到下一条 SQL；
//   - 默认模式下 BEGIN 不 COMMIT：请求结束自动回滚 + 回 notice；
//   - release：关闭开关时立刻释放会话。

func apiReq(t *testing.T, h http.Handler, sid, body string, keep bool) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/query", strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:5000"
	if sid != "" {
		r.Header.Set(sessionHeader, sid)
	}
	if keep {
		r.Header.Set(keepHeader, "1")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func doAPI(t *testing.T, h http.Handler, path, sid, body string, keep bool) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:5000"
	if sid != "" {
		r.Header.Set(sessionHeader, sid)
	}
	if keep {
		r.Header.Set(keepHeader, "1")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// TestAPISessionDefaultEphemeral：默认模式反复查询，会话数不涨。
func TestAPISessionDefaultEphemeral(t *testing.T) {
	s, _, _ := newDBServer(t)
	h := s.Routes()
	before := s.DB.SessionCount()
	for i := 0; i < 20; i++ {
		rec := apiReq(t, h, "ephemeral-sid", `{"sql":"SELECT 1"}`, false)
		if rec.Code != 200 {
			t.Fatalf("第 %d 次 %d: %s", i, rec.Code, rec.Body.String())
		}
		if got := s.DB.SessionCount(); got != before {
			t.Fatalf("第 %d 次请求后会话数 %d，期望 %d（一次性会话应即弃）", i, got, before)
		}
	}
}

// TestAPISessionKeepReuse：keep 模式下 BEGIN 留到下一条查询，COMMIT 后仍复用同一会话。
func TestAPISessionKeepReuse(t *testing.T) {
	s, _, _ := newDBServer(t)
	h := s.Routes()
	sid := "keep-reuse-sid"
	defer doAPI(t, h, "/api/session", sid, `{"action":"release"}`, true)

	before := s.DB.SessionCount()
	// 建表 + BEGIN
	rec := apiReq(t, h, sid, `{"sql":"CREATE TABLE IF NOT EXISTS t_keep (id int primary key); BEGIN; INSERT INTO t_keep VALUES (1)"}`, true)
	if rec.Code != 200 {
		t.Fatalf("begin = %d %s", rec.Code, rec.Body.String())
	}
	var q queryResp
	_ = json.Unmarshal(rec.Body.Bytes(), &q)
	if q.Error != nil {
		t.Fatalf("begin 报错: %s", q.Error.Message)
	}
	if !q.Tx.Active {
		t.Fatalf("keep 模式下 BEGIN 后应仍在事务里: %+v", q.Tx)
	}
	if got := s.DB.SessionCount(); got != before+1 {
		t.Fatalf("keep 会话数 %d，期望 %d", got, before+1)
	}

	// 下一条查询：复用同一个会话，还能看到未提交的行
	rec = apiReq(t, h, sid, `{"sql":"SELECT count(*) AS n FROM t_keep"}`, true)
	q = queryResp{}
	_ = json.Unmarshal(rec.Body.Bytes(), &q)
	if q.Error != nil {
		t.Fatalf("第二条查询报错: %s", q.Error.Message)
	}
	if !q.Tx.Active {
		t.Error("keep 模式下第二条查询应仍在事务里")
	}
	if got := s.DB.SessionCount(); got != before+1 {
		t.Errorf("复用后会话数 %d，期望 %d（不该再建）", got, before+1)
	}

	// COMMIT
	rec = doAPI(t, h, "/api/tx", sid, `{"action":"commit"}`, true)
	if rec.Code != 200 {
		t.Fatalf("commit = %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &q)
	if q.Tx.Active {
		t.Error("COMMIT 后不该还在事务里")
	}
}

// TestAPISessionDefaultRollsBackUncommitted：默认模式 BEGIN 不 COMMIT → 自动回滚 + notice。
func TestAPISessionDefaultRollsBackUncommitted(t *testing.T) {
	s, _, _ := newDBServer(t)
	h := s.Routes()
	sid := "rollback-sid"
	before := s.DB.SessionCount()

	rec := apiReq(t, h, sid, `{"sql":"BEGIN; SELECT 1"}`, false)
	if rec.Code != 200 {
		t.Fatalf("query = %d %s", rec.Code, rec.Body.String())
	}
	var q queryResp
	_ = json.Unmarshal(rec.Body.Bytes(), &q)
	if q.Notice == "" || !strings.Contains(q.Notice, "自动回滚") {
		t.Errorf("默认模式未提交应有回滚提示，得到 %q", q.Notice)
	}
	if q.Tx.Active {
		t.Error("自动回滚后 tx.active 应为 false")
	}
	if got := s.DB.SessionCount(); got != before {
		t.Errorf("一次性会话请求结束应即弃，会话数 %d 期望 %d", got, before)
	}
}

// TestAPISessionRelease：release 接口释放保持会话，之后再查就是新会话。
func TestAPISessionRelease(t *testing.T) {
	s, _, _ := newDBServer(t)
	h := s.Routes()
	sid := "release-sid"
	before := s.DB.SessionCount()

	// 建一个 keep 会话
	rec := apiReq(t, h, sid, `{"sql":"SELECT 1"}`, true)
	if rec.Code != 200 {
		t.Fatalf("query = %d %s", rec.Code, rec.Body.String())
	}
	if got := s.DB.SessionCount(); got != before+1 {
		t.Fatalf("keep 后会话数 %d 期望 %d", got, before+1)
	}

	// 释放
	rec = doAPI(t, h, "/api/session", sid, `{"action":"release"}`, true)
	if rec.Code != 200 {
		t.Fatalf("release = %d %s", rec.Code, rec.Body.String())
	}
	if got := s.DB.SessionCount(); got != before {
		t.Errorf("release 后会话数 %d 期望 %d", got, before)
	}

	// 再次请求（keep）会重建
	rec = apiReq(t, h, sid, `{"sql":"SELECT 1"}`, true)
	if rec.Code != 200 {
		t.Fatalf("release 后 query = %d %s", rec.Code, rec.Body.String())
	}
	if got := s.DB.SessionCount(); got != before+1 {
		t.Errorf("重建后会话数 %d 期望 %d", got, before+1)
	}
	_ = doAPI(t, h, "/api/session", sid, `{"action":"release"}`, true) // 收尾
}

// TestValidSessionID：header id 的格式校验（防注入 / 防内存放大）。
func TestValidSessionID(t *testing.T) {
	cases := map[string]bool{
		"abc123":            true,
		"a-b_C-9":           true,
		strings.Repeat("x", 64): true,
		"":                  false,
		strings.Repeat("x", 65): false,
		"has space":         false,
		"bad/slash":         false,
		"bad..dots":         false,
	}
	for id, want := range cases {
		if got := validSessionID(id); got != want {
			t.Errorf("validSessionID(%q) = %v，期望 %v", id, got, want)
		}
	}
}

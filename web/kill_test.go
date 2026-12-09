package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 杀会话（/api/monitor/kill）：监控页「活动」列表里那个「停止」按钮。
//
// 这条以前完全没测。它会回滚事务、打断等锁的语句 —— 弄错了轻则杀不掉，
// 重则把整个库卡死（WakeAll 没唤醒，等锁的 goroutine 会一直睡着）。
func TestMonitorKillContract(t *testing.T) {
	s, _, _ := newDBServer(t)
	h := s.Routes()
	local := "127.0.0.1:5000"

	// 只收 POST
	if rec := call(t, h, http.MethodGet, "/api/monitor/kill", local, "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 应 405，实际 %d", rec.Code)
	}
	// 没给会话 ID
	rec := call(t, h, http.MethodPost, "/api/monitor/kill", local, `{}`, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "会话 ID") {
		t.Fatalf("缺 session 应 400 且点名，实际 %d %s", rec.Code, rec.Body.String())
	}
	// 不存在的会话 → 404（不能 500）
	rec = call(t, h, http.MethodPost, "/api/monitor/kill", local, `{"session":"nope"}`, nil)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "不存在") {
		t.Fatalf("不存在的会话应 404，实际 %d %s", rec.Code, rec.Body.String())
	}
	// "self" 但没有 X-Godb-Session 头 → 400，而不是把空 id 丢给数据库
	rec = call(t, h, http.MethodPost, "/api/monitor/kill", local, `{"session":"self"}`, nil)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "没有会话") {
		t.Fatalf("self 无会话头应 400，实际 %d %s", rec.Code, rec.Body.String())
	}
}

// callSID 和 call 一样，但带上前端那套会话头（X-Godb-Session）。
// 会话 id 现在由前端生成、走 header，不再靠 godb_sid cookie。
// keep=true 时额外带 X-Godb-Keep: 1，让服务端跨请求保留会话。
func callSID(t *testing.T, h http.Handler, method, path, sid, body string, keep bool) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set(sessionHeader, sid)
	if keep {
		r.Header.Set(keepHeader, "1")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// 真跑一遍：带一个会话 id 发查询，再 kill self，确认计数器记一笔。
//
// 用 keep 模式：默认模式下查询结束会话即弃，kill self 自然找不到 —— 真实的
// "停止"发生在 SQL 执行中（会话还在），这里保持会话来模拟这个前提。
func TestMonitorKillSelfKeepsWorking(t *testing.T) {
	s, _, _ := newDBServer(t)
	h := s.Routes()
	sid := "killselftest1234"

	// 1) 保持模式下发一条查询（会话会留到下一次请求）
	rec := callSID(t, h, http.MethodPost, "/api/query", sid, `{"sql":"SELECT 1"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("query = %d %s", rec.Code, rec.Body.String())
	}

	// 2) 杀这个会话
	rec = callSID(t, h, http.MethodPost, "/api/monitor/kill", sid, `{"session":"self"}`, true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("kill self = %d %s", rec.Code, rec.Body.String())
	}

	// 3) 计数器要记一笔（监控页的「累计 Kill」读的就是它）
	rec = callSID(t, h, http.MethodGet, "/api/monitor", sid, "", true)
	var mon map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &mon); err != nil {
		t.Fatalf("monitor 解析失败: %v", err)
	}
	kills := 0.0
	if c, ok := mon["counters"].(map[string]interface{}); ok {
		if v, ok := c["kills"].(float64); ok {
			kills = v
		}
	}
	if kills < 1 {
		t.Fatalf("counters.kills 应 ≥1，实际 %v（%s）", kills, head(rec.Body.String(), 200))
	}

	// 4) 清理：释放保持会话，避免影响同包其他测试
	rec = callSID(t, h, http.MethodPost, "/api/session", sid, `{"action":"release"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("release = %d %s", rec.Code, rec.Body.String())
	}
}

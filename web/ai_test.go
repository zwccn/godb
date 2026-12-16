package web

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"godb/config"
)

// postAI 发一个 /api/ai/chat 请求。
func postAI(t *testing.T, s *Server, remote, body string) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/ai/chat", strings.NewReader(body))
	r.RemoteAddr = remote
	rec := httptest.NewRecorder()
	s.Routes().ServeHTTP(rec, r)
	var out map[string]interface{}
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
	}
	return rec, out
}

// 没配 AI 时返回 501，不尝试出网。
func TestAIChatNotConfigured(t *testing.T) {
	s, _, _ := newConfigServer(t)
	rec, out := postAI(t, s, "127.0.0.1:1234", `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("未配置应 501，得到 %d: %v", rec.Code, out)
	}
	if !strings.Contains(str(out["error"]), "未配置") {
		t.Errorf("错误应说明未配置: %v", out)
	}
}

// 完整链路：请求被转发到假模型，system 注入、model 名、Authorization 都正确，回复回传。
func TestAIChatForwardsAndInjectsSystem(t *testing.T) {
	var gotModel, gotAuth, gotSystem, gotUser string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("路径不对: %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(b, &req)
		gotModel = req.Model
		if len(req.Messages) >= 2 {
			gotSystem = req.Messages[0].Content
			gotUser = req.Messages[1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"const x = 1;"}}]}`)
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL + "/v1/", APIKey: "sk-secret", Model: "test-model", TimeoutSec: 5}
	if _, err := store.Save(c); err != nil {
		t.Fatalf("save: %v", err)
	}

	rec, out := postAI(t, s, "127.0.0.1:1234",
		`{"system":"SYS-PROMPT","messages":[{"role":"user","content":"写个脚本"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200，得到 %d: %v", rec.Code, out)
	}
	if out["reply"] != "const x = 1;" || out["model"] != "test-model" {
		t.Errorf("回复不对: %v", out)
	}
	if gotModel != "test-model" || gotAuth != "Bearer sk-secret" {
		t.Errorf("转发参数不对: model=%q auth=%q", gotModel, gotAuth)
	}
	if gotSystem != "SYS-PROMPT" || gotUser != "写个脚本" {
		t.Errorf("消息注入不对: system=%q user=%q", gotSystem, gotUser)
	}
}

// system 留空时用内置兜底，不让 AI 裸奔。
func TestAIChatFallbackSystem(t *testing.T) {
	var gotSystem string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(b, &req)
		if len(req.Messages) > 0 {
			gotSystem = req.Messages[0].Content
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL, Model: "m"}
	_, _ = store.Save(c)

	rec, _ := postAI(t, s, "127.0.0.1:1234", `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200，得到 %d", rec.Code)
	}
	if !strings.Contains(gotSystem, "gojs") || !strings.Contains(gotSystem, "禁止") {
		t.Errorf("兜底 system 应含 gojs 禁令: %q", gotSystem)
	}
}

// 上游非 2xx 要透传成 502，不回显密钥。
func TestAIChatUpstreamError(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"bad key sk-secret"}}`)
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL, APIKey: "sk-secret", Model: "m"}
	_, _ = store.Save(c)

	rec, out := postAI(t, s, "127.0.0.1:1234", `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("应 502，得到 %d: %v", rec.Code, out)
	}
	if !strings.Contains(str(out["error"]), "401") {
		t.Errorf("错误应含上游状态码: %v", out)
	}
}

// 远程调用被拒（密钥不能借出去）。
func TestAIChatRemoteRejected(t *testing.T) {
	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: "http://127.0.0.1:1", Model: "m"}
	_, _ = store.Save(c)
	rec, out := postAI(t, s, "8.8.8.8:1234", `{"messages":[{"role":"user","content":"hi"}]}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("远程应 403，得到 %d: %v", rec.Code, out)
	}
}

// 非法 role / 空 messages 直接 400。
func TestAIChatBadRequest(t *testing.T) {
	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: "http://127.0.0.1:1", Model: "m"}
	_, _ = store.Save(c)

	for _, body := range []string{
		`{"messages":[]}`,
		`{"messages":[{"role":"system","content":"x"}]}`,
	} {
		rec, _ := postAI(t, s, "127.0.0.1:1234", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("应 400，得到 %d（body=%s）", rec.Code, body)
		}
	}
}

// 错误回灌：check 的结构化错误拼成给 AI 的消息，含文件/行列/重发要求。
func TestAIFeedbackFromCheck(t *testing.T) {
	msg := aiFeedbackFromCheck("api/employees.js", jsappSyntaxError{Line: 12, Col: 9, Message: "缺少分号"})
	for _, want := range []string{"api/employees.js", "第 12 行", "第 9 列", "缺少分号", "```js:api/employees.js"} {
		if !strings.Contains(msg, want) {
			t.Errorf("回灌消息缺 %q: %s", want, msg)
		}
	}
	// 空路径也要能生成可用消息，不崩。
	if got := aiFeedbackFromCheck("", jsappSyntaxError{Line: 1, Message: "x"}); !strings.Contains(got, "未指定文件") {
		t.Errorf("空路径兜底不对: %s", got)
	}
}

// 流式：上游 SSE 被解析成 {"delta"} 事件，末尾给 {"done":true}。
func TestAIChatStream(t *testing.T) {
	var gotStream bool
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req struct {
			Stream bool `json:"stream"`
		}
		_ = json.Unmarshal(b, &req)
		gotStream = req.Stream
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w,
			"data: {\"choices\":[{\"delta\":{\"content\":\"const \"}}]}\n\n"+
				"data: {\"choices\":[{\"delta\":{\"content\":\"x = 1;\"}}]}\n\n"+
				"data: [DONE]\n\n")
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL + "/v1", Model: "m", TimeoutSec: 5}
	_, _ = store.Save(c)

	rec, _ := postAI(t, s, "127.0.0.1:1234",
		`{"stream":true,"messages":[{"role":"user","content":"写"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200，得到 %d", rec.Code)
	}
	if !gotStream {
		t.Error("上游应收到 stream:true")
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"delta":"const "`) || !strings.Contains(body, `"delta":"x = 1;"`) {
		t.Errorf("缺 delta 事件: %s", body)
	}
	if !strings.Contains(body, `"done":true`) {
		t.Errorf("缺 done 事件: %s", body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Errorf("Content-Type 应为 event-stream，得到 %q", ct)
	}
}

// 上游发了半截 delta 就关连接（没 [DONE]）：必须回 error 事件，绝不能当成功 emit done。
// 这正是"生成到一半停了却没报错"的形态；前端靠这条 error 提示用户重试。
func TestAIChatStreamTruncatedWithoutDone(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w,
			"data: {\"choices\":[{\"delta\":{\"content\":\"写了一半\"}}]}\n\n")
		// 不写 [DONE]，直接结束响应
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL + "/v1", Model: "m", TimeoutSec: 5}
	_, _ = store.Save(c)

	rec, _ := postAI(t, s, "127.0.0.1:1234",
		`{"stream":true,"messages":[{"role":"user","content":"写"}]}`)
	body := rec.Body.String()
	if !strings.Contains(body, `"error"`) || !strings.Contains(body, "中断") {
		t.Errorf("截流应回中文 error 事件，得到: %s", body)
	}
	if strings.Contains(body, `"done":true`) {
		t.Errorf("截流不能当成功 emit done: %s", body)
	}
}

// 空闲守护：上游发一段后就卡住不发，超过空闲阈值应中断并回中文错误（不是无限挂、也不是假 done）。
// 把阈值/巡检间隔临时压到毫秒级，避免测试真等 60 秒。
func TestAIChatStreamIdleGuard(t *testing.T) {
	oldIdle, oldTick := aiStreamIdle, aiStreamWatchTick
	aiStreamIdle, aiStreamWatchTick = 300*time.Millisecond, 50*time.Millisecond
	defer func() { aiStreamIdle, aiStreamWatchTick = oldIdle, oldTick }()

	blocked := make(chan struct{})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"开头\"}}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done() // 等客户端（守护 cancel）断开
		close(blocked)
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL + "/v1", Model: "m", TimeoutSec: 5}
	_, _ = store.Save(c)

	rec, _ := postAI(t, s, "127.0.0.1:1234",
		`{"stream":true,"messages":[{"role":"user","content":"写"}]}`)
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("空闲守护没有掐断上游请求")
	}
	body := rec.Body.String()
	if !strings.Contains(body, "没有输出") || !strings.Contains(body, `"error"`) {
		t.Errorf("应回中文空闲超时错误，得到: %s", body)
	}
	if strings.Contains(body, `"done":true`) {
		t.Errorf("卡死不能当成功 emit done: %s", body)
	}
}

// FC：tools 透传到上游；tool 角色被接受；流式 tool_calls 按 index 拼回。
func TestAIChatToolCalls(t *testing.T) {
	var gotTools bool
	var gotToolRole bool
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req struct {
			Tools    json.RawMessage `json:"tools"`
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(b, &req)
		gotTools = len(req.Tools) > 0
		for _, m := range req.Messages {
			if m.Role == "tool" {
				gotToolRole = true
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		// 把一个 tool_call 拆成两段 arguments 发，验证拼接
		_, _ = io.WriteString(w,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"api/"}}]}}]}`+"\n\n"+
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"x.js\"}"}}]}}]}`+"\n\n"+
				"data: [DONE]\n\n")
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL + "/v1", Model: "m", TimeoutSec: 5}
	_, _ = store.Save(c)

	body := `{"stream":true,"tools":[{"type":"function","function":{"name":"read_file"}}],` +
		`"messages":[{"role":"user","content":"读文件"},{"role":"tool","tool_call_id":"c1","content":"x"}]}`
	rec, _ := postAI(t, s, "127.0.0.1:1234", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200，得到 %d", rec.Code)
	}
	if !gotTools {
		t.Error("tools 未透传到上游")
	}
	if !gotToolRole {
		t.Error("tool 角色未透传")
	}
	out := rec.Body.String()
	if !strings.Contains(out, `"tool_calls"`) || !strings.Contains(out, `read_file`) {
		t.Errorf("done 事件缺 tool_calls: %s", out)
	}
	// 拼接后的 arguments 应完整（"{\"path\":\"api/x.js\"}"）
	if !strings.Contains(out, `api/x.js`) {
		t.Errorf("tool_call arguments 未拼完整: %s", out)
	}
}

// 流式 usage：上游在最后一块带 usage，done 事件要转给前端（省钱展示的真实值）。
func TestAIChatStreamUsage(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w,
			`data: {"choices":[{"delta":{"content":"ok"}}]}`+"\n\n"+
				`data: {"choices":[],"usage":{"prompt_tokens":123,"completion_tokens":45,"total_tokens":168}}`+"\n\n"+
				"data: [DONE]\n\n")
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL + "/v1", Model: "m", TimeoutSec: 5}
	_, _ = store.Save(c)

	rec, _ := postAI(t, s, "127.0.0.1:1234",
		`{"stream":true,"messages":[{"role":"user","content":"写"}]}`)
	body := rec.Body.String()
	if !strings.Contains(body, `"usage"`) ||
		!strings.Contains(body, `"prompt_tokens":123`) ||
		!strings.Contains(body, `"completion_tokens":45`) {
		t.Errorf("done 事件应带真实 usage: %s", body)
	}
}

// 流式 tool_calls.index 异常（负数 / 超大）不得 panic、不得撑爆内存，正常调用仍要拼回。
func TestAIChatStreamBadToolIndex(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":-1,"id":"bad1","function":{"name":"x"}}]}}]}`+"\n\n"+
				`data: {"choices":[{"delta":{"tool_calls":[{"index":999999,"id":"bad2","function":{"name":"x"}}]}}]}`+"\n\n"+
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"good","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.js\"}"}}]}}]}`+"\n\n"+
				"data: [DONE]\n\n")
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL + "/v1", Model: "m", TimeoutSec: 5}
	_, _ = store.Save(c)

	rec, _ := postAI(t, s, "127.0.0.1:1234",
		`{"stream":true,"messages":[{"role":"user","content":"读"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200，得到 %d", rec.Code)
	}
	out := rec.Body.String()
	if !strings.Contains(out, `"done":true`) {
		t.Errorf("异常 index 被跳过后应正常收尾: %s", out)
	}
	if !strings.Contains(out, `"good"`) || strings.Contains(out, `"bad1"`) || strings.Contains(out, `"bad2"`) {
		t.Errorf("只应保留合法下标的 tool_call: %s", out)
	}
}

// 心跳/注释行不算内容：上游只发 `: ping` 时，空闲守护仍要按时掐断，不能被心跳无限续命。
func TestAIChatStreamHeartbeatDoesNotResetIdle(t *testing.T) {
	oldIdle, oldTick := aiStreamIdle, aiStreamWatchTick
	aiStreamIdle, aiStreamWatchTick = 300*time.Millisecond, 50*time.Millisecond
	defer func() { aiStreamIdle, aiStreamWatchTick = oldIdle, oldTick }()

	blocked := make(chan struct{})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		// 每 100ms 发一次心跳，持续 2s（远超 300ms 空闲阈值）——旧实现会被续命永不超时。
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-tk.C:
				_, _ = io.WriteString(w, ": ping\n\n")
				if f, ok := w.(http.Flusher); ok { f.Flush() }
			case <-r.Context().Done():
				close(blocked)
				return
			}
		}
	}))
	defer fake.Close()

	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: fake.URL + "/v1", Model: "m", TimeoutSec: 5}
	_, _ = store.Save(c)

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec, _ := postAI(t, s, "127.0.0.1:1234",
			`{"stream":true,"messages":[{"role":"user","content":"写"}]}`)
		done <- rec
	}()
	select {
	case rec := <-done:
		body := rec.Body.String()
		if !strings.Contains(body, "没有输出") || !strings.Contains(body, `"error"`) {
			t.Errorf("心跳不应阻止空闲超时，得到: %s", body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("心跳把空闲守护续命了，请求挂死")
	}
	select {
	case <-blocked:
	case <-time.After(2 * time.Second):
		t.Error("上游请求未被掐断")
	}
}

// 两份 AI 契约（embed 用的 assets/ai-prompt.md 与文档 docs/gojs-ai-prompt.md）
// 内容必须逐字一致：改了一份忘另一份，用户读文档和模型实际拿到的规则就会打架。
func TestAIPromptSourcesIdentical(t *testing.T) {
	embed, err := fs.ReadFile(Assets(), "ai-prompt.md")
	if err != nil {
		t.Fatalf("读 embed 契约失败: %v", err)
	}
	disk, err := os.ReadFile(filepath.Join("..", "docs", "gojs-ai-prompt.md"))
	if err != nil {
		t.Fatalf("读文档契约失败: %v", err)
	}
	if string(embed) != string(disk) {
		t.Errorf("两份 AI 契约不一致：assets/ai-prompt.md 与 docs/gojs-ai-prompt.md 必须逐字相同")
	}
}

// 契约只读接口：默认回退到内置 embed；只允许本机。
func TestAIPromptEmbedFallback(t *testing.T) {
	s, _, _ := newConfigServer(t)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/ai/prompt", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	s.Routes().ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("应 200，得到 %d", rec.Code)
	}
	var out struct {
		Text   string `json:"text"`
		Source string `json:"source"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Source != "embed" || len(out.Text) < 500 {
		t.Errorf("应从 embed 回退且内容不为空: source=%q len=%d", out.Source, len(out.Text))
	}
}

// 契约只读接口：远程拒绝。
func TestAIPromptRemoteRejected(t *testing.T) {
	s, _, _ := newConfigServer(t)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/ai/prompt", nil)
	r.RemoteAddr = "10.0.0.9:5555"
	s.Routes().ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("远程应 403，得到 %d", rec.Code)
	}
}

// AI 配置脱敏：明文 key 不回显，只给末四位和 hasKey。
func TestAIConfigRedacted(t *testing.T) {
	s, store, _ := newConfigServer(t)
	c := store.Get()
	c.AI = config.AI{BaseURL: "https://api.example.com/v1", APIKey: "sk-abcdefgh", Model: "m"}
	_, _ = store.Save(c)

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	s.Routes().ServeHTTP(rec, r)
	var out configResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.AI.HasKey != true || out.AI.KeyTail != "efgh" || out.AI.Configured != true {
		t.Errorf("脱敏视图不对: %+v", out.AI)
	}
	if strings.Contains(rec.Body.String(), "sk-abcdefgh") {
		t.Error("明文 key 泄漏到响应")
	}
}

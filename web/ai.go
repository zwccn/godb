package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// aiStreamIdle 是流式生成的「内容空闲」超时：连续这么久没收到有效 data 行就判卡死。
// 注意这不是「整条流的总时长」—— 模型持续输出时再久也不打断，只在真安静下来时才生效。
// 傍晚上游排队、网络抖动时 silence 会变长，60s 足够宽容，又不会让真卡死无限挂着。
//
// 坑：SSE 心跳/注释行（`: ping`）不算有效内容。若它也刷新计时，上游一直发心跳却
// 永远不吐数据/不收尾，空闲守护就永不触发、请求无限挂起。所以计时只在 data: 行刷新。
// 即便如此，再加一道 aiStreamMaxTotal 硬上限兜底，防止「挤牙膏式输出」长期占着连接。
// 三个值做成变量是为了测试能压到毫秒级，生产路径不会改。
var (
	aiStreamIdle      = 60 * time.Second
	aiStreamWatchTick = 2 * time.Second
	aiStreamMaxTotal  = 10 * time.Minute
)

// AI 自动编程的模型中继：把对话转发到用户配置的 OpenAI 兼容 chat/completions 接口。
//
// 设计要点：
//   - 只做转发，不存对话、不碰数据库、不碰文件 —— AI 生成的代码怎么落地是下一层（API 工具化）的事。
//   - Key 只从 config.json 读（唯一来源），不回显、不进日志。
//   - 只允许本机调用：Key 在这台机器上，面板也在本机；远程能调就等于把 Key 借出去。
//   - system prompt 由调用方传（前端读能力契约文件拼好），为空时用内置兜底，保证这层能独立验证。

// aiFallbackSystem 是没传 system 时的最低限度约束，避免 AI 完全自由发挥。
// 完整契约在 docs/gojs-ai-prompt.md（约 4K tokens），由前端读取后传进来。
const aiFallbackSystem = `你在为 SmartDev 的 gojs（JavaScript 精简子集）写脚本。硬性规则：只用 const/let、箭头函数、===、null（无 undefined）、每行分号；禁止 var/class/new/this/try-catch/==/for-of/async/import/Date。数据库用 db.query(sql, ?参数)/db.one/db.exec/db.try；返回用 Response.Ok(v)/Fail(code,msg)。不要臆造不存在的 API。`

type aiChatReq struct {
	// Messages 是对话历史：[{role:"user"|"assistant"|"tool", content:"..."}]。
	Messages []aiMessage `json:"messages"`
	// System 是系统提示词（能力契约）。留空用 aiFallbackSystem。
	System string `json:"system"`
	// Stream 为 true 时走 SSE 流式（边生成边推），false 时一次性返回。
	Stream bool `json:"stream"`
	// Tools / ToolChoice 只在 function calling 模式用；nil 表示不启用工具（文本协议）。
	Tools      json.RawMessage `json:"tools,omitempty"`
	ToolChoice json.RawMessage `json:"toolChoice,omitempty"`
}

type aiMessage struct {
	Role string `json:"role"`
	// Content 可以是字符串，也可以是 OpenAI 多模态数组（[{type:"text"}, {type:"image_url"}]）。
	Content any `json:"content"`
	// ToolCalls 仅 assistant 消息在 function calling 时可能有：模型要求调用的工具。
	ToolCalls []aiToolCall `json:"tool_calls,omitempty"`
	// ToolCallID 仅 tool 消息用：对应哪一条 assistant 的 tool_call 的结果。
	ToolCallID string `json:"tool_call_id,omitempty"`
	// Name 仅 tool 消息用：工具名（OpenAI 里可省，但部分厂商要）。
	Name string `json:"name,omitempty"`
}

// aiToolCall 是 OpenAI 形态的工具调用：id + function{name, arguments(JSON 串)}。
type aiToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type aiChatResp struct {
	Reply     string       `json:"reply"`
	Model     string       `json:"model"`
	ToolCalls []aiToolCall `json:"tool_calls,omitempty"` // 文本为空但模型要调工具时带回来
	Usage     *aiUsage     `json:"usage,omitempty"`       // 上游真实 token 用量（有则前端优先显示）
}

// aiUsage 是 OpenAI 兼容接口在最后一块（stream 时）或一次性响应里给的用量。
type aiUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// openAI 兼容的请求/响应结构（只取需要的字段，忽略其余）。
type openAIChatRequest struct {
	Model         string          `json:"model"`
	Messages      []openAIMessage `json:"messages"`
	Stream        bool            `json:"stream"`
	Tools         json.RawMessage `json:"tools,omitempty"`
	ToolChoice    json.RawMessage `json:"tool_choice,omitempty"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"` // 让上游在最后一块带 usage；仅流式用
}

type openAIMessage struct {
	Role       string       `json:"role"`
	Content    any          `json:"content"`
	ToolCalls  []aiToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	Name       string       `json:"name,omitempty"`
}

type openAIChatResponse struct {
	Choices []struct {
		Message struct {
			Content   string       `json:"content"`
			ToolCalls []aiToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *aiUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// handleAIChat 转发一次对话到模型。POST /api/ai/chat
func (s *Server) handleAIChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "AI 接口只允许本机调用（密钥在本机）"})
		return
	}
	if s.Config == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "当前实例没有配置文件，无法读取 AI 配置"})
		return
	}
	ai := s.Config.Get().AI
	if !ai.Configured() {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "AI 未配置：请在设置的 AI 一栏填写接口地址(baseUrl)和模型名(model)",
		})
		return
	}

	var req aiChatReq
	// 整体上限要和单条多模态上限（8MB，见下方）配套：以前整体只给 1MB，
	// 导致单条 8MB 分支永远不可达，用户贴张稍大的图就在解析阶段莫名 400。
	// 留一点余量给 JSON 封装和其余消息，取 10MB。
	if err := json.NewDecoder(io.LimitReader(r.Body, 10<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "无法解析请求体"})
		return
	}
	if len(req.Messages) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "messages 不能为空"})
		return
	}
	// 接受 user/assistant/tool 三种角色（tool 是 function calling 的工具结果），
	// content 限长，避免有人把这里当任意转发器。
	msgs := make([]openAIMessage, 0, len(req.Messages)+1)
	for _, m := range req.Messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role != "user" && role != "assistant" && role != "tool" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role 只能是 user、assistant 或 tool"})
			return
		}
		// 文本走 256KB 上限；多模态（含图片 data URL）放宽到 8MB 且按序列化后体积算。
		if s, ok := m.Content.(string); ok {
			if len(s) > 256*1024 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "单条消息太长（上限 256KB）"})
				return
			}
		} else if m.Content != nil {
			b, err := json.Marshal(m.Content)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "消息内容无法序列化"})
				return
			}
			if len(b) > 8<<20 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "单条消息（含图片）太大（上限 8MB）"})
				return
			}
		}
		// tool 消息必须带 tool_call_id；assistant 消息要如实带回 tool_calls。
		if role == "tool" && strings.TrimSpace(m.ToolCallID) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tool 消息缺少 tool_call_id"})
			return
		}
		msgs = append(msgs, openAIMessage{
			Role: role, Content: m.Content,
			ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID, Name: m.Name,
		})
	}
	system := req.System
	if strings.TrimSpace(system) == "" {
		system = aiFallbackSystem
	}
	if len(system) > 256*1024 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "system 太长（上限 256KB）"})
		return
	}
	// system 放最前，OpenAI 兼容接口都认这个约定。
	payload := openAIChatRequest{
		Model:    ai.Model,
		Stream:   req.Stream, // 按调用方要求：true 走 SSE，false 一次性返回
		Messages: append([]openAIMessage{{Role: "system", Content: system}}, msgs...),
	}
	if req.Stream {
		// 请求上游在最后一块 SSE 里带 usage。部分兼容接口不认这个字段会忽略/报错，
		// 因此只加字段、不强制校验 usage 存在；没有就退回前端粗估。
		payload.StreamOptions = &struct {
			IncludeUsage bool `json:"include_usage"`
		}{IncludeUsage: true}
	}
	if len(req.Tools) > 0 {
		payload.Tools = req.Tools
		if len(req.ToolChoice) > 0 {
			payload.ToolChoice = req.ToolChoice
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "构造请求失败"})
		return
	}

	// 超时策略：流式和非流式必须分开。
	// 非流式是一次性响应，ai.Timeout() 掐总时长没问题。
	// 流式不能用总超时 —— http.Client.Timeout / context.WithTimeout 会把「读完整条流」
	// 也算进去，模型写长脚本常常超过 30s，傍晚上游排队更慢，于是生成到一半被硬掐。
	// 流式改为：连接/收响应头用 ai.Timeout()，之后交空闲守护（见 streamUpstream），
	// 只要持续有 chunk 就不限时，连续 aiStreamIdle（60s）没输出才判为卡死。
	streaming := req.Stream
	var ctx context.Context
	var cancel context.CancelFunc
	if streaming {
		ctx, cancel = context.WithCancel(r.Context()) // 客户端断开仍会自动取消
	} else {
		ctx, cancel = context.WithTimeout(r.Context(), ai.Timeout())
	}
	defer cancel()
	endpoint := strings.TrimRight(ai.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "接口地址不合法：" + err.Error()})
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if ai.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+ai.APIKey)
	}

	var client *http.Client
	if streaming {
		// 不设 Client.Timeout：它会计入读 body 的时间，把长流掐断。
		// ResponseHeaderTimeout 只覆盖「发出请求 → 收到响应头」，等于等待模型开始输出。
		client = &http.Client{Transport: &http.Transport{
			ResponseHeaderTimeout: ai.Timeout(),
			DialContext:           (&net.Dialer{Timeout: ai.Timeout()}).DialContext,
		}}
	} else {
		client = &http.Client{Timeout: ai.Timeout()}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "调用模型失败：" + safeUpstreamErr(err)})
		return
	}
	defer resp.Body.Close()

	// 流式：上游 SSE 逐块转给前端（自己解析成 delta，前端不用懂 OpenAI 的 chunk 格式）
	if streaming && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		s.streamUpstream(w, resp, ai.Model, cancel)
		return
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "读取模型响应失败：" + err.Error()})
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": fmt.Sprintf("模型返回 HTTP %d：%s", resp.StatusCode, trimForClient(string(raw), 500)),
		})
		return
	}

	var out openAIChatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "模型响应不是合法 JSON"})
		return
	}
	if out.Error != nil && out.Error.Message != "" {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "模型报错：" + trimForClient(out.Error.Message, 500)})
		return
	}
	if len(out.Choices) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "模型没有返回内容"})
		return
	}
	tcs := out.Choices[0].Message.ToolCalls
	// 内容和工具调用都为空才算失败；要调工具时 content 常为空，是正常的。
	if out.Choices[0].Message.Content == "" && len(tcs) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "模型没有返回内容"})
		return
	}
	writeJSON(w, http.StatusOK, aiChatResp{
		Reply: out.Choices[0].Message.Content, Model: ai.Model, ToolCalls: tcs, Usage: out.Usage,
	})
}

// handleAIPrompt 返回能力契约文本（GET /api/ai/prompt）。
//
// 目的是让「改契约」不必重新编译：优先读数据目录里的 ai-prompt.md（用户可直接改），
// 没有就回退到内置（embed 的 assets/ai-prompt.md）。两者内容同源，前端也能在接口
// 不可用时直接 fetch /ai-prompt.md 兜底。只读，本机限定（没人需要远程读契约）。
func (s *Server) handleAIPrompt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isLocalRequest(r) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "只允许本机读取"})
		return
	}
	// 1) 数据目录优先（用户可改，热生效）
	if dr := s.dataRoot(); dr != "" {
		p := filepath.Join(dr, "ai-prompt.md")
		if b, err := os.ReadFile(p); err == nil && len(bytes.TrimSpace(b)) > 0 {
			writeJSON(w, http.StatusOK, map[string]string{"text": string(b), "source": "data"})
			return
		}
	}
	// 2) 内置兜底
	if b, err := fs.ReadFile(Assets(), "ai-prompt.md"); err == nil {
		writeJSON(w, http.StatusOK, map[string]string{"text": string(b), "source": "embed"})
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "找不到能力契约文件"})
}

// streamUpstream 把上游的 OpenAI 兼容 SSE 解析成简单的 JSON 事件推给前端。
//
// 前端只需认三种事件（都以 `data: {...}\n\n` 形式一条行内 JSON）：
//
//	{"delta":"增量文本"}     每收到一段增量
//	{"done":true,"model":...} 结束
//	{"error":"...","status":N} 上游报错（已写出 HTTP 头，只能走事件告知）
//
// 为什么不直接把上游的 chunk 原样透传：不同厂商的 chunk 结构细节不一
// （有的带 usage、有的 reasoning_content），统一在这层削平，前端只处理
// 一种形状。reconcile 失败时也不能改 HTTP 状态码了（头已发），所以用 error 事件。
func (s *Server) streamUpstream(w http.ResponseWriter, resp *http.Response, model string, cancel context.CancelFunc) {
	// SSE 的头：禁缓冲、长连接。http.Flusher 由 gzip 中间件透传（它有 Flush）。
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no") // 反向代理别攒（nginx 常见坑）
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	emit := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = w.Write([]byte("data: "))
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}

	// 空闲守护：lastChunk 只在收到「有效 data 行」时刷新，心跳/注释行不算（见下方扫描循环）。
	// 另加一道总时长硬上限：即便上游一直在挤牙膏式输出，也不会无限占着连接和 goroutine。
	// 两种超时都 cancel 整个请求 ctx —— 阻塞中的 sc.Scan() 会因此返回错误并退出。
	startedAt := time.Now()
	var lastChunk atomic.Int64
	lastChunk.Store(startedAt.UnixNano())
	var idleFired atomic.Bool
	var totalFired atomic.Bool
	watchStop := make(chan struct{})
	defer close(watchStop)
	go func() {
		tk := time.NewTicker(aiStreamWatchTick)
		defer tk.Stop()
		for {
			select {
			case <-watchStop:
				return
			case <-tk.C:
				if time.Since(startedAt) >= aiStreamMaxTotal {
					totalFired.Store(true)
					cancel()
					return
				}
				if time.Since(time.Unix(0, lastChunk.Load())) >= aiStreamIdle {
					idleFired.Store(true)
					cancel() // 掐断上游请求，让 sc.Scan() 醒来
					return
				}
			}
		}
	}()

	// 逐行读上游 SSE：`data: {json}` 或 `data: [DONE]`
	var calls []aiToolCall // 流式累积的工具调用（按 index）
	var usage *aiUsage     // 上游真实用量：常在最后一块（choices 为空）里出现
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20) // 单行上限 4MB，防超长 chunk
	sawDone := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue // 注释/心跳行（: ping）不算内容，不刷新空闲计时
		}
		lastChunk.Store(time.Now().UnixNano()) // 收到有效 data 行才算「还活着」
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			sawDone = true
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
		} `json:"choices"`
		Usage *aiUsage `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue // 跳过坏块，别让偶发的非 JSON 行中断整条流
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			emit(map[string]string{"error": trimForClient(chunk.Error.Message, 300)})
			return
		}
		// usage 块没有 choices，别在这里 continue 掉 —— 记下来随 done 一起回给前端。
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		d := chunk.Choices[0].Delta
		if d.Content != "" {
			emit(map[string]string{"delta": d.Content})
		}
		// 工具调用按 index 累积：上游把一次调用的 id/name/arguments 拆成多个 chunk 发，
		// 这里拼回完整调用，等 done 时一次性给前端。
		for _, tc := range d.ToolCalls {
			// 上游 tool_calls.index 必须钳制：负数会 calls[-1] 直接 panic，
			// 超大值（如 1e6）会追加百万空对象把内存撑爆。异常值直接跳过该 chunk。
			if tc.Index < 0 || tc.Index >= 64 {
				continue
			}
			for len(calls) <= tc.Index {
				calls = append(calls, aiToolCall{})
			}
			c := &calls[tc.Index]
			if tc.ID != "" {
				c.ID = tc.ID
			}
			if tc.Type != "" {
				c.Type = tc.Type
			}
			if tc.Function.Name != "" {
				c.Function.Name = tc.Function.Name
			}
			c.Function.Arguments += tc.Function.Arguments
		}
	}
	if err := sc.Err(); err != nil {
		if totalFired.Load() {
			emit(map[string]string{"error": fmt.Sprintf("本次生成已持续超过 %.0f 分钟，为保护服务已中断，请重试或精简需求", aiStreamMaxTotal.Minutes())})
		} else if idleFired.Load() {
			// 提示只说事实：aiStreamIdle 是内置的 60s，设置里的「调用超时」管不到流式空闲，
			// 别再误导用户去调那个值。
			emit(map[string]string{"error": fmt.Sprintf("模型超过 %.0f 秒没有输出，已中断（上游抖动或排队所致，请重试）", aiStreamIdle.Seconds())})
		} else if errors.Is(err, context.Canceled) {
			emit(map[string]string{"error": "生成已中断（连接断开），请重试"})
		} else {
			emit(map[string]string{"error": "读取模型流失败：" + trimForClient(err.Error(), 200)})
		}
		return
	}
	// 上游提前关连接（EOF）却没发 [DONE]：这是"生成到一半停了"的典型形态，
	// 绝不能当成功 emit done —— 必须让前端知道回复不完整。
	if !sawDone {
		emit(map[string]string{"error": "模型连接中断，回复可能不完整，请重试"})
		return
	}
	done := map[string]any{"done": true, "model": model}
	if len(calls) > 0 {
		done["tool_calls"] = calls
	}
	if usage != nil {
		done["usage"] = usage
	}
	emit(done)
}

// safeUpstreamErr 去掉 URL 里的敏感信息（有些客户端库会把完整 URL 带进错误）。
func safeUpstreamErr(err error) string {
	s := err.Error()
	// 超时/连不上这类信息里可能带 query（key 一般不在 URL，但保险起见）。
	if i := strings.IndexAny(s, "?"); i >= 0 {
		s = s[:i] + "…"
	}
	return trimForClient(s, 300)
}

func trimForClient(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// aiFeedbackFromCheck 把 /api/jsapp/check 的结构化错误转成"回灌给 AI"的消息文本。
//
// check 返回 {ok:false, error:{line,col,message}}；面板把它交给 AI 时，
// 用这个函数生成一条明确的 user 消息，让 AI 知道是哪个文件哪一行错了、要重发什么。
// 抽成纯函数是为了能单测，且前端/后端共用同一套文案。
func aiFeedbackFromCheck(path string, e jsappSyntaxError) string {
	if path == "" {
		path = "(未指定文件)"
	}
	return fmt.Sprintf(
		"你生成的文件 %s 在第 %d 行第 %d 列有错误：%s。请只重发这一个文件的完整修正版代码（用 ```js:%s 代码块），不要包含解释。",
		path, e.Line, e.Col, e.Message, path,
	)
}

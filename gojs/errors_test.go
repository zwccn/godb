package gojs

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// Pos 的输出会被拼进日志和 500 响应，格式要稳定。
func TestPosString(t *testing.T) {
	cases := []struct {
		p    Pos
		want string
	}{
		{Pos{File: "a.js", Line: 3, Col: 7}, "a.js:3:7"},
		{Pos{Line: 3, Col: 7}, "3:7"},        // 没有文件名（宿主内部错误）
		{Pos{File: "a.js"}, "a.js"},          // 没有位置（整个文件相关）
		{Pos{}, ""},                          // 什么都没有
	}
	for _, c := range cases {
		if got := c.p.String(); got != c.want {
			t.Errorf("%+v.String() = %q，期望 %q", c.p, got, c.want)
		}
	}

	if (Pos{}).Valid() {
		t.Error("空位置不该算有效")
	}
	if !(Pos{Line: 1}).Valid() {
		t.Error("有行号就算有效")
	}
}

// 语法错误必须带位置，并且能 errors.As 出来（上层要靠它区分"脚本写错了"
// 和"脚本跑炸了"）。
func TestSyntaxErrorFormat(t *testing.T) {
	e := &SyntaxError{Pos: Pos{File: "api/x.js", Line: 5, Col: 12}, Msg: "缺少分号"}
	if got := e.Error(); got != "api/x.js:5:12: 缺少分号" {
		t.Errorf("Error() = %q", got)
	}

	// 没有位置时也要能输出，不能变成 ": 缺少分号"
	e2 := &SyntaxError{Msg: "缺少分号"}
	if got := e2.Error(); got != "syntax error: 缺少分号" {
		t.Errorf("无位置时 Error() = %q", got)
	}

	var target *SyntaxError
	if !errors.As(error(e), &target) {
		t.Error("errors.As 应当能取到 *SyntaxError")
	}
}

// 运行时错误的调用栈是排查的主要依据，格式按 V8 的 "at ..." 来。
func TestRuntimeErrorTrace(t *testing.T) {
	e := &RuntimeError{
		Pos: Pos{File: "api/x.js", Line: 3, Col: 5},
		Msg: "obj is null",
		Stack: []Frame{
			{Func: "handler", Pos: Pos{File: "api/x.js", Line: 3, Col: 5}},
			{Func: "", Pos: Pos{File: "api/x.js", Line: 10, Col: 1}},   // 匿名
			{Func: "<top>", Pos: Pos{}},                                 // 宿主入口，无位置
		},
	}
	trace := e.Trace()
	for _, want := range []string{
		"api/x.js:3:5: obj is null",
		"at handler (api/x.js:3:5)",
		"at anonymous (api/x.js:10:1)", // 空函数名要有占位
		"at <top>",                     // 没位置就只写名字，不输出空括号
	} {
		if !strings.Contains(trace, want) {
			t.Errorf("Trace 里找不到 %q\n实际:\n%s", want, trace)
		}
	}
	if strings.Contains(trace, "()") {
		t.Errorf("没有位置时不该输出空括号:\n%s", trace)
	}

	// 没有位置时 Error() 只给消息
	e2 := &RuntimeError{Msg: "boom"}
	if got := e2.Error(); got != "boom" {
		t.Errorf("Error() = %q", got)
	}

	// throwAt 是解释器里的构造入口
	e3 := throwAt(Pos{Line: 2, Col: 3}, "%s 不能为 %d", "参数", 0)
	if e3.Msg != "参数 不能为 0" || e3.Pos.Line != 2 {
		t.Errorf("throwAt 得到 %+v", e3)
	}
}

// 超时是唯一和"代码没错"有关的错误，文案要能让人知道该调什么。
func TestTimeoutErrorFormat(t *testing.T) {
	e := &TimeoutError{Limit: 5 * time.Second}
	if got := e.Error(); got != "script exceeded 5000ms" {
		t.Errorf("Error() = %q", got)
	}
	// 小于 1ms 的限值要换到微秒，不能显示成 "0ms"（那看着像没设超时）
	e2 := &TimeoutError{Limit: 500 * time.Microsecond}
	if got := e2.Error(); got != "script exceeded 500us" {
		t.Errorf("亚毫秒限值的文案是 %q，期望 script exceeded 500us", got)
	}

	var target *TimeoutError
	if !errors.As(error(e), &target) {
		t.Error("errors.As 应当能取到 *TimeoutError")
	}
}

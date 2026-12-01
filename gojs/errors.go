package gojs

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Pos 是源码位置。列号从 1 开始，和编辑器一致。
type Pos struct {
	File string
	Line int
	Col  int
}

// String 输出 "file:line:col"。文件名为空时只给行列（宿主内部错误会这样）。
func (p Pos) String() string {
	switch {
	case p.File == "" && p.Line == 0:
		return ""
	case p.File == "":
		return fmt.Sprintf("%d:%d", p.Line, p.Col)
	case p.Line == 0:
		return p.File
	}
	return fmt.Sprintf("%s:%d:%d", p.File, p.Line, p.Col)
}

// Valid 报告位置是否有意义（宿主内部错误没有行号）。
func (p Pos) Valid() bool { return p.Line > 0 }

// Frame 是调用栈的一帧。
type Frame struct {
	Func string // "<top>" 表示脚本顶层；空表示匿名函数
	Pos  Pos
}

// SyntaxError 是解析阶段的错误。
//
// 单独一个类型（而不是笼统的"script error"）：语法错误和运行时错误在排查上完全
// 不同 —— 前者是「这行字写错了」，后者是「这行代码执行到一半炸了」。客户端和日志
// 都需要区分。
type SyntaxError struct {
	Pos Pos
	Msg string
}

func (e *SyntaxError) Error() string {
	if s := e.Pos.String(); s != "" {
		return s + ": " + e.Msg
	}
	return "syntax error: " + e.Msg
}

// RuntimeError 是执行阶段的错误，带调用栈。
type RuntimeError struct {
	Pos   Pos
	Msg   string
	Stack []Frame
}

func (e *RuntimeError) Error() string {
	if s := e.Pos.String(); s != "" {
		return s + ": " + e.Msg
	}
	return e.Msg
}

// Trace 把调用栈排成多行，给控制台日志用（模拟 V8 的 "at ..." 格式）。
//
// 最内层在前。Frame 的位置为空时（宿主函数）只写函数名。
func (e *RuntimeError) Trace() string {
	var b strings.Builder
	b.WriteString("  ")
	b.WriteString(e.Error())
	for _, f := range e.Stack {
		name := f.Func
		if name == "" {
			name = "anonymous"
		}
		b.WriteString("\n    at ")
		b.WriteString(name)
		if p := f.Pos.String(); p != "" {
			b.WriteString(" (")
			b.WriteString(p)
			b.WriteString(")")
		}
	}
	return b.String()
}

// TimeoutError 表示脚本执行超时。
//
// 这是**唯一一种和用户代码无关**的运行时错误：代码没错，只是跑太久。单独一个类型
// 是为了让客户端能和"脚本 bug"区分开（前者调大超时或改查询，后者要改代码）。
type TimeoutError struct {
	Limit time.Duration
}

func (e *TimeoutError) Error() string {
	// 亚毫秒的限值（测试里会设）不能显示成 "0ms" —— 那看着像没设超时。
	// 整数除法 / 1000 会把它抹成 0，所以小于 1ms 就换单位。
	if e.Limit >= time.Millisecond {
		return fmt.Sprintf("script exceeded %dms", e.Limit.Milliseconds())
	}
	return fmt.Sprintf("script exceeded %dus", e.Limit.Microseconds())
}

// throwAt 构造一个带位置的运行时错误。解释器内部用。
func throwAt(p Pos, format string, args ...interface{}) *RuntimeError {
	return &RuntimeError{Pos: p, Msg: fmt.Sprintf(format, args...)}
}

// ErrTerminate 是"脚本主动结束"的信号。
//
// 宿主函数（`Response.End()`、自动答完预检的 `Response.Cors()`）返回它，
// 解释器一路往上抛，直到 Run 把它当成正常结束 —— 于是**中间任何一层都不用
// 判断"要不要继续"**：循环会退、函数会退、回调也会退。
//
// 为什么要这个机制：浏览器发预检时，脚本必须"答完就停"。没有它，写法就只能是
// `if (cors.support(...)) return;`，并且这个 return 只能放在脚本顶层 ——
// 一旦写在函数里或者循环里就不管用了。有了终止信号，"停下"由引擎负责，
// 和写在哪儿无关。
//
// 它不是错误：不打印、不算失败、不影响状态码。
var ErrTerminate = errors.New("gojs: 脚本已结束")

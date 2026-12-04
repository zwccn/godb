package gojs

import (
	"strings"
	"testing"
)

// 未声明就赋值：默认报错，只有显式开了 SetSloppyAssign 才落到全局。
//
// 这个开关只给配置文件用（db.js 里的 db1 = from("shop")）。脚本一律不开：
// 那会让拼错的变量名静默变成新全局，比报错难查得多。
func TestSloppyAssignOptIn(t *testing.T) {
	in := NewInterp()
	if _, err := in.RunSource("x.js", `y = 1;`); err == nil ||
		!strings.Contains(err.Error(), "未定义") {
		t.Fatalf("默认应当拒绝未声明赋值，得到 %v", err)
	}

	in2 := NewInterp()
	in2.SetSloppyAssign(true)
	if _, err := in2.RunSource("db.js", `y = 1;`); err != nil {
		t.Fatalf("开了 sloppy 还报错：%v", err)
	}
	if v := in2.Globals().Get("y"); v.Kind() != KindNumber {
		t.Fatalf("没落到全局：%v", v)
	}

	// 内置对象仍然不许整体覆盖：这是"配置里拼错名字"最容易撞上的坑
	in3 := NewInterp()
	in3.SetSloppyAssign(true)
	if _, err := in3.RunSource("db.js", `JSON = 1;`); err == nil {
		t.Fatal("内置对象不该被整体赋值覆盖")
	}
}

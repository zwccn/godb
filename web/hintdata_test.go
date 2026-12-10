package web

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// 补全表必须和宿主真正注入的名字一致。
//
// 这张表的用处是"在编辑器里给出候选"，所以**多一个名字**比少一个更坏：
// 用户照着补全写了 `Response.Foo()`，跑起来说没有这个方法 —— 编辑器成了
// 骗人的东西。这里直接读宿主源码里的 `obj.Set("...")`，双向比对。
func TestHintDataMatchesHost(t *testing.T) {
	host := mustRead(t, "jsapp_host.go")
	dbSrc := mustRead(t, "jsapp_db.go")

	cases := []struct {
		global string
		src    string
		fn     string
		recv   string // 往哪个对象上 Set
		extra  string // 另外还要看的一段（db 的 use 挂在 buildDBObject 上）
	}{
		{"Request", host, "func buildRequest(", "obj.Set(\"", ""},
		{"Response", host, "func buildResponse(", "obj.Set(\"", ""},
		// db 的成员分两处注册：句柄方法在 newDBLink（每个库一份），
		// use 在 buildDBObject（它要按库名跨库解析）。两段合起来才是完整名单。
		{"db", dbSrc, "func (s *Server) newDBLink(", "obj.Set(\"", "func (s *Server) buildDBObject("},
	}

	table := map[string]hintGlobal{}
	for _, g := range jsHintGlobals {
		table[g.Name] = g
	}

	for _, c := range cases {
		body := funcBody(t, c.src, c.fn)
		if c.extra != "" {
			body += funcBody(t, c.src, c.extra)
		}
		got := setOf(regexp.MustCompile(regexp.QuoteMeta(c.recv)+`(\w+)"`).FindAllStringSubmatch(body, -1), 1)

		g, ok := table[c.global]
		if !ok {
			t.Errorf("补全表里没有 %s", c.global)
			continue
		}
		want := map[string]bool{}
		for _, m := range g.Members {
			want[m.Name] = true
		}
		diff(t, c.global, want, got)
	}
}

// 事务句柄的方法 = db 上可复用的那几个 + commit/rollback。
func TestHintDataTxMembers(t *testing.T) {
	dbSrc := mustRead(t, "jsapp_db.go")

	// dbMethodNames 列表（源码里的字面量）
	listBlock := funcBody(t, dbSrc, "var dbMethodNames = []string{")
	names := regexp.MustCompile(`"(\w+)"`).FindAllStringSubmatch(listBlock, -1)
	want := map[string]bool{"commit": true, "rollback": true}
	for _, m := range names {
		want[m[1]] = true
	}

	var tx hintGlobal
	for _, g := range jsHintGlobals {
		if g.Name == "tx" {
			tx = g
		}
	}
	if len(tx.Members) == 0 {
		t.Fatal("补全表里没有 tx")
	}
	got := map[string]bool{}
	for _, m := range tx.Members {
		got[m.Name] = true
	}
	diff(t, "tx", want, got)
}

// 链式构造器的方法表必须和宿主 obj.Set 的一致。
// `db.table.表名.` 之后就靠这张表补全，多一个名字就等于骗用户去调不存在的方法。
func TestHintQueryMembersMatchHost(t *testing.T) {
	src := mustRead(t, "jsapp_query.go")
	// step("xxx" / terminal("xxx" 都是 obj.Set(name, ...) 的封装；双形态方法
	// （如 count）直接 obj.Set("count", ...) 注册，也要认。
	got := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?:step|terminal)\("(\w+)"|obj\.Set\("(\w+)"`).FindAllStringSubmatch(src, -1) {
		name := m[1]
		if name == "" {
			name = m[2]
		}
		got[name] = true
	}
	if len(got) == 0 {
		t.Fatal("没在 jsapp_query.go 里找到 step/terminal/obj.Set 注册的方法")
	}
	want := map[string]bool{}
	for _, m := range jsHintQueryMembers {
		want[m.Name] = true
	}
	diff(t, "链式构造器方法", want, got)
}

// 关键字表要和 gojs 的 reserved 一致：多列一个"能补但不合法"的词，
// 用户写出来就是语法错误。
func TestHintKeywordsMatchToken(t *testing.T) {
	src := mustRead(t, "../gojs/token.go")
	body := funcBody(t, src, "reserved = map[string]bool{")

	if got := regexp.MustCompile(`"(\w+)":\s*true`).FindAllStringSubmatch(body, -1); len(got) == 0 {
		t.Fatalf("没在 token.go 里找到 reserved 表：\n%s", body)
	}

	want := map[string]bool{}
	for _, m := range regexp.MustCompile(`"(\w+)":\s*true`).FindAllStringSubmatch(body, -1) {
		want[m[1]] = true
	}
	got := map[string]bool{}
	for _, k := range jsHintKeywords {
		got[k] = true
	}
	diff(t, "keywords", want, got)
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读 %s: %v", path, err)
	}
	return string(b)
}

// funcBody 取从 header 开始到下一个顶层 `func`/`var` 之前的那段。
//
// 够用就行：这几个函数都是包内顶层声明，不嵌套在别的东西里。
func funcBody(t *testing.T, src, header string) string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("源码里找不到 %q", header)
	}
	rest := src[i+len(header):]
	// 取最早出现的"下一个顶层声明"作为结尾。列 "\n}" 是为了兜住
	// var / 函数体的结束；不列它，`var dbMethodNames = []string{...}`
	// 会把后面整段代码都算进来（tx 的比对里就冒出 aborted 这种不相干的词）。
	end := len(rest)
	for _, marker := range []string{"\nfunc ", "\nvar ", "\ntype ", "\n// ----", "\n}"} {
		if j := strings.Index(rest, marker); j >= 0 && j < end {
			end = j
		}
	}
	return rest[:end]
}

func setOf(ms [][]string, idx int) map[string]bool {
	out := map[string]bool{}
	for _, m := range ms {
		if idx < len(m) {
			out[m[idx]] = true
		}
	}
	return out
}

// diff 双向比对：缺了什么、多了什么。
func diff(t *testing.T, what string, want, got map[string]bool) {
	t.Helper()
	var missing, extra []string
	for k := range want {
		if !got[k] {
			missing = append(missing, k)
		}
	}
	for k := range got {
		if !want[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("%s 的补全缺了: %v（宿主要有却在补全里没有，用户根本不知道能用）", what, missing)
	}
	if len(extra) > 0 {
		t.Errorf("%s 的补全多了: %v（补全里有但不存在，写出来就跑错）", what, extra)
	}
}

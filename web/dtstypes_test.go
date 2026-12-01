package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 声明说的类型，必须和脚本里真正拿到的值一致。
//
// 这是这份 .d.ts 唯一的立身之本：它写 `number` 而实际给的是字符串，
// 用户就会写出 `row.price + 1` → "1.501" 这种 bug，而且编译期没有任何提示。
// 所以这里不看生成函数的实现，只看**产物**：逐个列比对 d.ts 的声明与
// 脚本 JSON 里值的实际形态。
func TestDeclaredTypesMatchRuntime(t *testing.T) {
	s, root := jsAppServer(t)

	sess := s.DB.Session("test-types")
	if _, err := s.DB.Exec(sess, `create table t_types (
		i integer,
		bi bigint,
		n numeric(10,2),
		f double precision,
		b boolean,
		tx text,
		vc varchar(10),
		ts timestamp,
		d date,
		vec vector(3)
	)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	if _, err := s.DB.Exec(sess, `insert into t_types
		values (7, 9, 3.50, 1.25, true, 'txt', 'vc', '2026-01-02 03:04:05', '2026-01-02', '[1,2,3]')`); err != nil {
		t.Fatalf("插入: %v", err)
	}
	s.RefreshDTS()

	declared := parseDeclaredTypes(t, filepath.Join(root, "gojs.d.ts"), "t_types")
	if len(declared) == 0 {
		t.Fatalf("d.ts 里没找到 t_types 的声明")
	}

	// 通过真实的脚本跑一遍，拿到 JS 侧看到的形状
	writeScript(t, root, "types.js", `Response.Json(db.query("select * from t_types"));`)
	rr := runApp(t, s, "GET", "/app/types", "", nil)
	if rr.Code != 200 {
		t.Fatalf("脚本 %d %q", rr.Code, rr.Body.String())
	}
	var rows []map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &rows); err != nil {
		t.Fatalf("响应不是 JSON: %q", rr.Body.String())
	}
	if len(rows) != 1 {
		t.Fatalf("拿到 %d 行", len(rows))
	}

	// 逐列比对：声明里允许的类型集合要包含实际形态
	for col, decl := range declared {
		v, ok := rows[0][col]
		if !ok {
			t.Errorf("列 %s 在响应里不存在（声明里有）", col)
			continue
		}
		actual := jsonKind(v)
		if !typeAllows(decl, actual) {
			t.Errorf("列 %s 声明为 %q，但脚本实际拿到 %s（值 %v）", col, decl, actual, v)
		}
	}
	for col := range rows[0] {
		if _, ok := declared[col]; !ok {
			t.Errorf("列 %s 出现在结果里但 d.ts 没有声明", col)
		}
	}

	// 可空列必须带 | null（这里只查"带上了"，NOT NULL 的判据在下一个用例）
	if !strings.Contains(declared["tx"], "null") {
		t.Errorf("可空的 tx 应当带 | null，实际 %q", declared["tx"])
	}
}

// 空值必须是 null，且声明里要允许 null（否则用户按 non-null 写会崩）
func TestDeclaredNullableMatchesNull(t *testing.T) {
	s, root := jsAppServer(t)
	sess := s.DB.Session("test-null")
	if _, err := s.DB.Exec(sess, `create table t_null (a integer, b text not null)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	if _, err := s.DB.Exec(sess, `insert into t_null (b) values ('x')`); err != nil {
		t.Fatalf("插入: %v", err)
	}
	s.RefreshDTS()

	declared := parseDeclaredTypes(t, filepath.Join(root, "gojs.d.ts"), "t_null")
	if !strings.Contains(declared["a"], "null") {
		t.Errorf("可空列 a 声明为 %q，缺 null", declared["a"])
	}
	if strings.Contains(declared["b"], "null") {
		t.Errorf("NOT NULL 列 b 声明为 %q，不该带 null", declared["b"])
	}

	writeScript(t, root, "nulls.js", `Response.Json(db.query("select * from t_null"));`)
	rr := runApp(t, s, "GET", "/app/nulls", "", nil)
	var rows []map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &rows); err != nil {
		t.Fatalf("响应不是 JSON: %q", rr.Body.String())
	}
	if v, ok := rows[0]["a"]; !ok || v != nil {
		t.Errorf("a 应当返回 null，实际 %v（存在=%v）", v, ok)
	}
}

// 整个文件的结构自检（没有 TS 编译器时，这是能自动化到的最强保证）：
// 括号配对、注释不早闭合、interface 名唯一、每一行都长得像声明。
func TestGeneratedDTSSyntaxShape(t *testing.T) {
	s, root := jsAppServer(t)
	sess := s.DB.Session("test-shape")
	// 故意用刁钻的名字：带空格、以数字开头、是 JS 关键字
	if _, err := s.DB.Exec(sess, `create table "user log" ("user name" text, "2fa" boolean, "delete" integer)`); err != nil {
		t.Fatalf("建表: %v", err)
	}
	s.RefreshDTS()

	b, err := os.ReadFile(filepath.Join(root, "gojs.d.ts"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)

	// 1) 花括号配对
	if strings.Count(src, "{") != strings.Count(src, "}") {
		t.Errorf("花括号不配对：{ %d 个，} %d 个", strings.Count(src, "{"), strings.Count(src, "}"))
	}

	// 2) 注释配对。必须按词法扫，不能只数 "/*" 和 "*/" 的次数 ——
	//    行注释里出现 "/*" 是合法的（本文件就有一句「/app/* 里可用」），
	//    按次数数会把它当成块注释开头，报一堆假错。
	if err := checkComments(src); err != nil {
		t.Error(err)
	}

	// 3) interface 名唯一（重名会让后一个覆盖前一个，补全悄悄错）
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^interface\s+(\w+)\s*\{`).FindAllStringSubmatch(src, -1) {
		if seen[m[1]] {
			t.Errorf("interface %s 重复定义", m[1])
		}
		seen[m[1]] = true
	}

	// 4) 刁钻列名必须加引号，且能原样对上
	declared := parseDeclaredTypes(t, filepath.Join(root, "gojs.d.ts"), "user log")
	for _, col := range []string{"user name", "2fa", "delete"} {
		if _, ok := declared[col]; !ok {
			t.Errorf("刁钻列名 %q 没被正确声明（现有：%v）", col, declared)
		}
	}

	// 5) 每一行非注释内容都得是「声明/键值/花括号」这几种形态，
	//    防止某天生成器拼出半截语句而没人发现
	for i, line := range strings.Split(src, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" || strings.HasPrefix(tr, "//") || strings.HasPrefix(tr, "/*") ||
			strings.HasPrefix(tr, "*") || tr == "}" || strings.HasPrefix(tr, "///") {
			continue
		}
		ok := strings.HasSuffix(tr, ";") || strings.HasSuffix(tr, "{") ||
			strings.HasPrefix(tr, "interface ") || strings.HasPrefix(tr, "declare ") ||
			strings.HasPrefix(tr, "type ")
		if !ok {
			t.Errorf("第 %d 行不像声明：%q", i+1, tr)
		}
	}
}

// checkComments 扫一遍注释配对：块注释有没有闭合、有没有多余的 */。
//
// 只关心注释本身：字符串里的 "//" 不会出现在这份文件里（声明文件没有字符串
// 字面量），所以不必为了它写一个完整的 JS 词法分析器。
func checkComments(src string) error {
	for i := 0; i+1 < len(src); i++ {
		switch {
		case src[i] == '/' && src[i+1] == '/':
			// 行注释：跳到行尾
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case src[i] == '/' && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return fmt.Errorf("位置 %d 的块注释没有闭合", i)
			}
			i += 2 + end + 1
		}
	}
	// 多余的 */ 单独查：块注释已经成对吃掉，剩下的才是野的
	rest := src
	for {
		k := strings.Index(rest, "*/")
		if k < 0 {
			return nil
		}
		before := rest[:k]
		if strings.LastIndex(before, "/*") < 0 {
			return fmt.Errorf("位置 %d 出现多余的 */", len(src)-len(rest)+k)
		}
		rest = rest[k+2:]
	}
}

// parseDeclaredTypes 从生成的 d.ts 里读出一张表的「列 → 声明类型」。
//
// 故意做成"读产物"而不是调用生成函数：测试要证明的是用户编辑器看到的那个
// 文件对不对，而不是我的函数返回值对不对。
func parseDeclaredTypes(t *testing.T, dtsPath, table string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(dtsPath)
	if err != nil {
		t.Fatalf("读 %s: %v", dtsPath, err)
	}
	src := string(b)

	// GojsSchema 里找到这张表对应的 interface 名
	key := regexp.QuoteMeta(table)
	if !isPlainIdent(table) {
		key = `"` + key + `"`
	}
	re := regexp.MustCompile(`(?m)^\s+` + key + `:\s*(\w+);`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		return nil
	}
	iface := m[1]

	// 取出 interface 块
	start := strings.Index(src, "interface "+iface+" {")
	if start < 0 {
		return nil
	}
	body := src[start:]
	if end := strings.Index(body, "\n}"); end > 0 {
		body = body[:end]
	}

	out := map[string]string{}
	field := regexp.MustCompile(`(?m)^\s+(?:"((?:[^"\\]|\\.)*)"|(\w+)):\s*(.+);$`)
	for _, fm := range field.FindAllStringSubmatch(body, -1) {
		name := fm[1]
		if name == "" {
			name = fm[2]
		} else {
			var unq string
			if err := json.Unmarshal([]byte(`"`+name+`"`), &unq); err == nil {
				name = unq
			}
		}
		out[name] = strings.TrimSpace(fm[3])
	}
	return out
}

func isPlainIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_' || r == '$':
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// jsonKind 是 JSON 解码后的值的类型名，用 JS 那边的说法。
func jsonKind(v interface{}) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	default:
		// 数组 / 对象：声明成 any 才算对得上
		return "any"
	}
}

// typeAllows 判断「声明类型」能否容纳「实际类型」。
func typeAllows(decl, actual string) bool {
	for _, part := range strings.Split(decl, "|") {
		switch p := strings.TrimSpace(part); {
		case p == "any", p == actual:
			return true
		}
	}
	return false
}

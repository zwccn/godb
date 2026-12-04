package gojs

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// Symbol 是一个能被补全的名字。
//
// Kind 只区分「补全时要显示成什么形状」，不追求完整类型系统：
//
//	fn      箭头函数，Params 是形参名（补全时显示成 fn(a, b)）
//	object  对象字面量，Keys 是它的键（`const fmt = { money, pct }`）
//	value   其它值（数字、字符串、数组、调用结果……）
type Symbol struct {
	Name   string   `json:"name"`
	Kind   string   `json:"kind"`
	Params []string `json:"params,omitempty"`
	Keys   []string `json:"keys,omitempty"`
	Line   int      `json:"line"`
}

// RequireRef 是一次 require：谁引了哪个模块、引进来叫什么名字。
//
// Module 非空表示"整个模块赋给了一个变量"（`const fmt = require("../lib/format")`），
// Names 非空表示解构（`const { money, pct } = require(...)`）。
type RequireRef struct {
	Spec   string   `json:"spec"`
	Module string   `json:"module,omitempty"`
	Names  []string `json:"names,omitempty"`
	Line   int      `json:"line"`
}

// FileSymbols 是一个脚本文件对编辑器有意义的三样东西。
type FileSymbols struct {
	// Decls 是文件顶层的 let/const 名字 —— 用户自己的变量、函数、模块导入。
	Decls []Symbol `json:"decls"`
	// Exports 是这个文件导出的名字（module.exports / exports.x）。
	Exports []Symbol `json:"exports"`
	// Requires 是文件里出现的 require，用来把别的模块的导出名接进来。
	Requires []RequireRef `json:"requires"`
}

// ExtractSymbols 从源码里抽符号。
//
// 为什么不用正则：`module.exports = fmt` 这种"导出的是个变量"必须回到声明处
// 才能知道导出了什么，正则看不懂。既然 parser 就在同一个包里，直接用 AST。
// 语法错误时返回错误 —— 调用方（编辑器）照样能显示源码，只是没有补全。
func ExtractSymbols(file, src string) (*FileSymbols, error) {
	prog, err := Parse(file, src)
	if err != nil {
		return nil, err
	}

	out := &FileSymbols{}
	// 本地声明表：`module.exports = { money }` 这种简写要回到 money 的声明
	// 才知道它是函数、有几个形参 —— 不建这张表，补全只能显示"它是某个值"。
	decls := map[string]Symbol{}

	// 两遍：先把声明收齐，再处理导出。导出语句常常写在文件末尾，
	// 但简写形式引用的名字可能声明在它前面任意位置（也有写在后面的）。
	for _, st := range prog.Body {
		switch s := st.(type) {
		case *VarDecl:
			for i, name := range s.Names {
				var init Expr
				if i < len(s.Inits) {
					init = s.Inits[i]
				}
				sym := symbolOf(name, init)
				out.Decls = append(out.Decls, sym)
				decls[name] = sym
				if spec, ok := requireSpec(init); ok {
					out.Requires = append(out.Requires, RequireRef{
						Spec: spec, Module: name, Line: sym.Line,
					})
				}
			}

		case *DestructDecl:
			names := s.Pat.Names()
			if spec, ok := requireSpec(s.Init); ok {
				out.Requires = append(out.Requires, RequireRef{
					Spec: spec, Names: names, Line: s.Pos().Line,
				})
			}
			for _, name := range names {
				sym := Symbol{Name: name, Kind: "value", Line: s.Pos().Line}
				out.Decls = append(out.Decls, sym)
				decls[name] = sym
			}
		}
	}

	for _, st := range prog.Body {
		if es, ok := st.(*ExprStmt); ok {
			out.Exports = append(out.Exports, exportsOf(es.X, decls)...)
		}
	}
	return out, nil
}

// exportsOf 认出三种写法：
//
//	module.exports = { a, b: 1 }    整体替换
//	module.exports = fmt            整体替换成一个变量
//	exports.a = ...                 逐个挂
func exportsOf(e Expr, decls map[string]Symbol) []Symbol {
	as, ok := e.(*Assign)
	if !ok {
		return nil
	}
	m, ok := as.Target.(*Member)
	if !ok {
		return nil
	}
	objIdent, ok := m.Obj.(*Ident)
	if !ok {
		return nil
	}

	switch {
	case objIdent.Name == "module" && m.Prop == "exports":
		switch v := as.Value.(type) {
		case *ObjectLit:
			return objectSymbols(v, decls)
		case *Ident:
			// `module.exports = fmt`：整份导出就是 fmt 的内容
			if d, ok := decls[v.Name]; ok && d.Kind == "object" {
				out := make([]Symbol, 0, len(d.Keys))
				for _, k := range d.Keys {
					out = append(out, Symbol{Name: k, Kind: "value", Line: as.Pos().Line})
				}
				return out
			}
			// 导出的不是对象而是一个函数/值：直接报这个名字
			return []Symbol{{Name: v.Name, Kind: declKind(decls, v.Name), Line: as.Pos().Line}}
		}
	case objIdent.Name == "exports" && m.Prop != "":
		return []Symbol{{Name: m.Prop, Kind: "value", Line: as.Pos().Line}}
	}
	return nil
}

// objectSymbols 把对象字面量的键翻成符号。计算属性名 `{[k]: v}` 跳过 ——
// 键是运行时才算出来的，静态补全给不出确定答案
func objectSymbols(o *ObjectLit, decls map[string]Symbol) []Symbol {
	out := make([]Symbol, 0, len(o.Keys))
	for i, k := range o.Keys {
		if i < len(o.Computed) && o.Computed[i] != nil {
			continue
		}
		sym := Symbol{Name: k, Kind: "value", Line: o.KeyPos[i].Line}
		switch v := o.Vals[i].(type) {
		case *FuncLit:
			sym.Kind = "fn"
			sym.Params = v.Params
		case *Ident:
			// 简写 `{ money }`：形状照搬声明（函数就带上形参，补全才有的看）
			if d, ok := decls[v.Name]; ok && v.Name == k {
				sym.Kind = d.Kind
				sym.Params = d.Params
			}
		}
		out = append(out, sym)
	}
	return out
}

// declKind 查一个名字在本地声明里是什么形状，查不到就当普通值。
func declKind(decls map[string]Symbol, name string) string {
	if d, ok := decls[name]; ok {
		return d.Kind
	}
	return "value"
}

// symbolOf 判断一个声明该显示成什么形状。
func symbolOf(name string, init Expr) Symbol {
	sym := Symbol{Name: name, Kind: "value"}
	switch v := init.(type) {
	case *FuncLit:
		sym.Kind = "fn"
		sym.Params = v.Params
	case *ObjectLit:
		sym.Kind = "object"
		for i, k := range v.Keys {
			if i < len(v.Computed) && v.Computed[i] != nil {
				continue
			}
			sym.Keys = append(sym.Keys, k)
		}
	}
	return sym
}

// requireSpec 认 `require("...")`，返回实参原文。
func requireSpec(e Expr) (string, bool) {
	call, ok := e.(*Call)
	if !ok {
		return "", false
	}
	id, ok := call.Callee.(*Ident)
	if !ok || id.Name != "require" || len(call.Args) != 1 {
		return "", false
	}
	lit, ok := call.Args[0].(*StringLit)
	if !ok {
		return "", false
	}
	return lit.Val, true
}

// ResolveFile 把「相对 web/ 的文件名」解析成磁盘路径（允许任意扩展名）。
//
// 和 ResolveScript 的区别：那个是给 URL 用的（会补 .js、以 index 兜底），
// 这里是给"已知文件"用的（浏览/编辑脚本、看 gojs.d.ts），绝不改名字。
// 安全判据完全一致：不许反向斜杠、不许 ".."、不许符号链接逃出 web/。
func ResolveFile(webRoot, rel string) (string, error) {
	if err := checkRawPath(rel); err != nil {
		return "", err
	}
	clean := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if clean == "" || clean == "." {
		return "", ErrNotFound
	}

	root, err := filepath.Abs(webRoot)
	if err != nil {
		return "", err
	}
	full := filepath.Join(root, filepath.FromSlash(clean))
	if !within(root, full) {
		return "", ErrForbidden
	}

	st, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", err
	}
	if st.IsDir() {
		return "", ErrNotFound
	}

	// 符号链接逃逸：web/link.js → /etc/passwd，前面两层拦不住
	realRoot, errRoot := filepath.EvalSymlinks(root)
	realFull, errFull := filepath.EvalSymlinks(full)
	if errRoot == nil && errFull == nil && !within(realRoot, realFull) {
		return "", ErrForbidden
	}
	return full, nil
}

// Check 只做语法检查，不执行。
//
// 编辑器边打字边调它（防抖 300ms 左右）。和 ExtractSymbols 分开是为了让
// "只想校验"的调用方不用顺带建一堆符号 —— 而且将来加了更严的检查（比如
// 未定义变量）也能挂在这条路上，不影响符号抽取。
func Check(file, src string) error {
	_, err := Parse(file, src)
	return err
}

// TypeAnnotation 是一条 JSDoc 上的类型标注：哪个变量装的是哪张表的行数组。
//
//	/** @type {GojsSchema["employees"][]} */
//	const rows = db.query("select * from employees");
//
// 为什么要支持这么一行注解：gojs 没有类型标注语法，靠推断又猜不准
// （`db.query` 的返回值是"某张表的行"，只有写的人知道是哪张表）。
// 一行注解把这件事说清楚，编辑器就能给出列名 —— 而且同一行注解在 VS Code 里
// 也照样生效（那边靠 TypeScript 语言服务读 .d.ts），两边语义一致。
type TypeAnnotation struct {
	Var   string `json:"var"`
	Table string `json:"table"`
	Line  int    `json:"line"`
}

// typeAnnoRe 抓 `@type {GojsSchema["表名"][]}` 这一段。
//
// 只认这一种形状，不解析任意 JSDoc：形状固定才能保证"我们认的"和
// "TypeScript 认的"是同一件事。其它写法（`GojsSchema["x"]`、`Array<...>`）
// 一律不认，宁可没有补全，也不要猜错。
var typeAnnoRe = regexp.MustCompile(`@type\s*\{\s*GojsSchema\s*\[\s*"([^"]*)"\s*\]\s*\[\s*\]\s*\}`)

// declAfterRe 是在注释结束后找声明的形状。
var declAfterRe = regexp.MustCompile(`^(?:\s|\r|\n)*(?:const|let)\s+([A-Za-z_$][\w$]*)`)

// ParseTypeAnnotations 从源码里抽出「变量 → 表」的标注。
//
// 用文本扫描而不是走 AST：gojs 的 lexer 丢掉注释（注释对执行没有意义），
// 为了读注解去改词法层、给每个 token 带上注释，代价远大于收益。
// 注解的形状是固定的，扫文本足够可靠 —— 唯一认不出的情况是"注释被写在
// 字符串里"，那种代码本来也没打算生效。
func ParseTypeAnnotations(src string) []TypeAnnotation {
	var out []TypeAnnotation
	for _, loc := range typeAnnoRe.FindAllStringSubmatchIndex(src, -1) {
		table := src[loc[2]:loc[3]]
		if table == "" {
			continue
		}
		line := strings.Count(src[:loc[0]], "\n") + 1

		// 从注释结尾往后找声明：先跳到这个块注释的 */ 之后
		rest := src[loc[1]:]
		end := strings.Index(rest, "*/")
		if end < 0 {
			continue // 注释没闭合，源码本身就有问题，交给语法检查报
		}
		m := declAfterRe.FindStringSubmatch(rest[end+2:])
		if m == nil {
			continue // 注解后面不是 let/const 声明（可能标在了函数参数上），跳过
		}
		out = append(out, TypeAnnotation{Var: m[1], Table: table, Line: line})
	}
	return out
}

// ResolveNewFile 把"相对站点根"的路径翻成绝对路径，**不要求目标已存在**。
//
// 和 ResolveFile 的区别只有一点：那个是"读一个已有文件"，这个是"将要写一个
// 新东西"（新建、改名、删除的目标都可能还不存在）。安全规则完全一样 ——
// 不认反斜杠、不认 `..`、不许跑出站点目录。
//
// 这里不查符号链接：目标还不存在，没有可查的链接。已有的上级目录由
// within 兜住；真要防"上级是个指向外面的软链"，得在写完后再 EvalSymlinks 复核，
// 那是另一件事（当前站点目录由服务自己创建，不给人塞软链的机会）。
func ResolveNewFile(webRoot, rel string) (string, error) {
	if err := checkRawPath(rel); err != nil {
		return "", err
	}
	// 绝对路径在这里一定是填错了：前端传的是「相对站点根」的名字。
	// 不拦的话 `path.Clean("/"+rel)` 会把前导斜杠吃掉，`/etc/passwd` 变成
	// 站点根下的 `etc/passwd` 并被真的创建出来。
	if isAbsPath(rel) {
		return "", ErrAbsPath
	}
	clean := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if clean == "" || clean == "." {
		return "", ErrNotFound
	}
	// 这些目录是服务自己的地盘（备份、回收站），脚本不该往里写
	first := strings.SplitN(clean, "/", 2)[0]
	if strings.HasPrefix(first, ".jsapp-") || strings.HasPrefix(first, ".") {
		return "", ErrForbidden
	}

	root, err := filepath.Abs(webRoot)
	if err != nil {
		return "", err
	}
	full := filepath.Join(root, filepath.FromSlash(clean))
	if !within(root, full) {
		return "", ErrForbidden
	}
	return full, nil
}

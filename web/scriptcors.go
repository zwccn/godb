package web

import (
	"strings"
)

// 脚本级的跨域声明：写在脚本**顶部**的一行注释里。
//
//	// @cors https://partner.example.com, https://ops.example.com
//	// @cors *
//	// @cors-credentials
//
// 为什么用注释而不是让脚本调函数：
//
//	预检（浏览器发的 OPTIONS）必须在**执行脚本之前**就答完。如果写成
//	`cors.support(...)`，那句调用得等脚本跑起来才生效，于是每个脚本都不得不写
//	`if (cors.support(...)) return;` —— 一个纯粹的框架细节漏进了业务代码里。
//	声明式的写法把这件事挪到宿主：读文件时就知道这个接口允许谁跨域，
//	预检直接答，正式请求先把头挂上再跑脚本。脚本里没有任何一行是为跨域服务的。
//
// 动态来源（比如从数据库里读合作方名单）做不到声明式，那种情况仍然能用
// `lib/cors.js` 的 `cors.support(...)`。

// corsDirective 是解析出来的声明。
type corsDirective struct {
	found       bool
	origins     []string // 空 + found 表示"声明了但没写来源"，视为写错
	credentials bool
}

// maxDirectiveLines 只扫开头这么多行。
//
// 声明必须在文件顶部（注释块里），扫到第一行代码就停 —— 否则文件中间某个
// `// @cors` 会莫名其妙地生效，那种"藏在第 200 行的配置"最难查。
const maxDirectiveLines = 20

// parseCORSDirective 从源码里读声明。
func parseCORSDirective(src []byte) corsDirective {
	var d corsDirective
	lines := strings.Split(string(src), "\n")
	if len(lines) > maxDirectiveLines {
		lines = lines[:maxDirectiveLines]
	}
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "//") {
			break // 第一行代码，声明区结束
		}
		body := strings.TrimSpace(strings.TrimPrefix(line, "//"))
		switch {
		case strings.HasPrefix(body, "@cors-credentials"):
			d.credentials = true
			d.found = true
		case strings.HasPrefix(body, "@cors") && !strings.HasPrefix(body, "@cors-"):
			rest := strings.TrimSpace(strings.TrimPrefix(body, "@cors"))
			d.found = true
			for _, o := range strings.FieldsFunc(rest, func(r rune) bool {
				return r == ',' || r == ' ' || r == '\t'
			}) {
				if o != "" {
					d.origins = append(d.origins, o)
				}
			}
		}
	}
	return d
}

// policy 把声明转成跨域规则。
func (d corsDirective) policy() *corsPolicy {
	p := &corsPolicy{
		origins:     map[string]bool{},
		credentials: d.credentials,
		maxAge:      600,
	}
	for _, o := range d.origins {
		if o == "*" {
			p.allowAll = true
			continue
		}
		p.origins[strings.ToLower(o)] = true
	}
	return p
}

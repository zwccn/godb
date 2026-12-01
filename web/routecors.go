package web

import (
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync"
	"time"
)

// 路由级跨域配置：`<数据目录>/web/cors.json`。
//
// 为什么要有它：预检（OPTIONS）必须在**执行脚本之前**回答，而"允许谁"这个信息
// 总得有个出处。已有的三种出处各有代价：
//
//	设置页全局配置  → 一刀切，没法只给某一个接口开
//	脚本顶部注释    → 脚本文件里多一行（有人就是不想在业务文件里看到它）
//	cors.support()  → 脚本里多一句 if ... return，最重的负担
//
// 这个文件是第四种：**集中的、路由粒度的配置**。脚本文件一个字都不用改，
// 也不用开全局。放在 web/ 里跟着脚本走（换库/换部署目录一起带走）。
//
//	{
//	  "rules": [
//	    { "path": "api/partner", "origins": ["https://partner.example.com"] },
//	    { "path": "api/*", "origins": ["*"] },
//	    { "path": "api/me", "origins": ["https://a.example.com"], "credentials": true }
//	  ]
//	}
//
// 匹配规则：path 写的是 **URL 里 /app 之后的部分**，不带 .js。
// 结尾的 `*` 表示前缀匹配（任意深度），否则是精确匹配。
// 多条命中时**最具体的那条赢**（精确 > 更长的前缀），不按文件里的先后顺序。

const routeCORSFile = "cors.json"

// routeCORS 是解析后的整份配置。
type routeCORS struct {
	Rules []struct {
		Path        string   `json:"path"`
		Origins     []string `json:"origins"`
		Credentials bool     `json:"credentials"`
	} `json:"rules"`
}

// routeCORSCache 按 "路径 + mtime + size" 缓存解析结果。
//
// 配置文件很小（几条规则），本来每次解析也无所谓；这里缓存是因为它在一个请求的
// **最前面**（早于任何业务），每次请求都 stat+解析会白花几十微秒，而且改动后
// mtime 变了就自动失效，没有额外的失效逻辑。
type routeCORSCache struct {
	mu    sync.Mutex
	path  string
	mod   time.Time
	size  int64
	rules []routeRule
	bad   string // 解析失败的原因，只记第一次，避免刷日志
}

type routeRule struct {
	prefix  string // 前缀匹配（不含结尾 *）；精确匹配时为空
	exact   string // 精确匹配的路径
	policy  *corsPolicy
}

func newRouteRule(path string, origins []string, credentials bool) routeRule {
	p := &corsPolicy{
		origins:     map[string]bool{},
		credentials: credentials,
		maxAge:      600,
	}
	for _, o := range origins {
		o = strings.TrimSpace(o)
		if o == "*" {
			p.allowAll = true
			continue
		}
		if o != "" {
			p.origins[strings.ToLower(o)] = true
		}
	}
	r := routeRule{policy: p}
	if strings.HasSuffix(path, "*") {
		r.prefix = strings.TrimSuffix(path, "*")
	} else {
		r.exact = path
	}
	return r
}

// match 判断这条规则是否命中；返回"具体程度"，越大越具体，0 表示不命中。
func (r routeRule) match(rel string) int {
	if r.exact != "" {
		if rel == r.exact {
			return 1 << 20 // 精确匹配永远赢
		}
		return 0
	}
	if strings.HasPrefix(rel, r.prefix) {
		return len(r.prefix)
	}
	return 0
}

// corsForRoute 返回这个脚本该用的跨域规则；没有规则命中返回 nil。
//
// rel 是相对 web/ 的路径（"api/partner.js"）—— 规则里写的是不带 .js 的形式，
// 因为用户看的、写的都是 URL（`/app/api/partner`）。
func (s *Server) corsForRoute(root, rel string) *corsPolicy {
	if s.routeCORS == nil {
		return nil
	}
	rules := s.routeCORS.load(root)
	if len(rules) == 0 {
		return nil
	}

	want := strings.TrimSuffix(rel, ".js")
	best, bestScore := routeRule{}, 0
	for _, r := range rules {
		if sc := r.match(want); sc > bestScore {
			best, bestScore = r, sc
		}
	}
	if bestScore == 0 {
		return nil
	}
	return best.policy
}

// load 读并缓存规则。文件不存在、解析失败都返回 nil（等于没配）。
func (c *routeCORSCache) load(root string) []routeRule {
	path := root + string(os.PathSeparator) + routeCORSFile
	st, err := os.Stat(path)
	if err != nil {
		c.mu.Lock()
		c.path, c.rules, c.bad = path, nil, ""
		c.mu.Unlock()
		return nil
	}

	c.mu.Lock()
	if c.path == path && c.size == st.Size() && c.mod.Equal(st.ModTime()) {
		rules := c.rules
		c.mu.Unlock()
		return rules
	}
	c.mu.Unlock()

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var file routeCORS
	if err := json.Unmarshal(raw, &file); err != nil {
		c.mu.Lock()
		// 解析失败只在变了之后记一次：这个文件在最前面，每次请求都刷日志会盖住别的
		if c.bad != err.Error() {
			log.Printf("[app] %s 解析失败，已忽略（跨域按全局配置走）: %v", routeCORSFile, err)
			c.bad = err.Error()
		}
		c.path, c.mod, c.size, c.rules = path, st.ModTime(), st.Size(), nil
		c.mu.Unlock()
		return nil
	}

	rules := make([]routeRule, 0, len(file.Rules))
	for _, r := range file.Rules {
		if strings.TrimSpace(r.Path) == "" || len(r.Origins) == 0 {
			continue // 写不全的规则直接跳过（对应接口退回全局配置）
		}
		rules = append(rules, newRouteRule(r.Path, r.Origins, r.Credentials))
	}

	c.mu.Lock()
	c.path, c.mod, c.size, c.rules, c.bad = path, st.ModTime(), st.Size(), rules, ""
	c.mu.Unlock()
	return rules
}

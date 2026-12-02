package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"net/http/httptest"
	"strings"
	"testing"

	"godb/config"
)

// corsServer 起一个挂好 CORS 配置的服务器。
func corsServer(t *testing.T, cfg config.JSCORS) (*Server, string) {
	t.Helper()
	s, root := jsAppServer(t)
	seed := config.Default()
	seed.JS.CORS = cfg
	store, err := config.Load(t.TempDir(), seed, nil)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	s.WithConfig(store, nil)
	writeScript(t, root, "api/x.js", `Response.Json({ ok: 1 });`)
	writeScript(t, root, "boom.js", `null.x;`)
	return s, root
}

func corsReq(t *testing.T, s *Server, method, path, origin string, extra map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	s.Routes().ServeHTTP(rr, req)
	return rr
}

// 默认关：一个 CORS 头都不该出现（不改变任何既有行为）
func TestCORSDisabledByDefault(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "api/x.js", `Response.Json({ ok: 1 });`)
	rr := corsReq(t, s, "GET", "/app/api/x", "http://localhost:3000", nil)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("没开跨域却回了 ACAO=%q", got)
	}
}

// 允许任意来源：简单请求直接带 `*`
func TestCORSAllowAll(t *testing.T) {
	s, _ := corsServer(t, config.JSCORS{Enabled: config.Bool(true)})
	rr := corsReq(t, s, "GET", "/app/api/x", "http://localhost:3000", nil)
	if rr.Code != 200 {
		t.Fatalf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("ACAO = %q，期望 *", got)
	}
	if !strings.Contains(strings.Join(rr.Header().Values("Vary"), ","), "Origin") {
		t.Errorf("缺 Vary: Origin，代理会缓存错")
	}
}

// 预检：204 + 方法/头，并且**不执行脚本**
func TestCORSPreflight(t *testing.T) {
	s, root := corsServer(t, config.JSCORS{Enabled: config.Bool(true), Origins: []string{"http://localhost:3000"}})
	// 脚本里放一个会报错的语句：预检如果真去执行，就会 500
	writeScript(t, root, "api/x.js", `null.x; Response.Json({ ok: 1 });`)

	rr := corsReq(t, s, "OPTIONS", "/app/api/x", "http://localhost:3000", map[string]string{
		"Access-Control-Request-Method":  "POST",
		"Access-Control-Request-Headers": "content-type, authorization",
	})
	if rr.Code != http.StatusNoContent {
		t.Fatalf("预检状态 %d，期望 204（body=%q）", rr.Code, rr.Body.String())
	}
	h := rr.Header()
	if got := h.Get("Access-Control-Allow-Origin"); got != "http://localhost:3000" {
		t.Errorf("ACAO = %q", got)
	}
	if got := h.Get("Access-Control-Allow-Methods"); !strings.Contains(got, "POST") {
		t.Errorf("Allow-Methods = %q", got)
	}
	if got := h.Get("Access-Control-Allow-Headers"); got != "content-type, authorization" {
		t.Errorf("Allow-Headers = %q（应当回显浏览器问的那些）", got)
	}
	if got := h.Get("Access-Control-Max-Age"); got != "600" {
		t.Errorf("Max-Age = %q，期望 600", got)
	}
}

// 白名单：命中的回显，不命中的不回（且请求照常能走完）
func TestCORSOriginList(t *testing.T) {
	s, _ := corsServer(t, config.JSCORS{
		Enabled: config.Bool(true),
		Origins: []string{"http://localhost:3000", "HTTP://Example.COM"},
	})

	ok := corsReq(t, s, "GET", "/app/api/x", "http://localhost:3000", nil)
	if got := ok.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:3000" {
		t.Errorf("命中白名单没回显：%q", got)
	}
	// 大小写不敏感
	up := corsReq(t, s, "GET", "/app/api/x", "http://example.com", nil)
	if got := up.Header().Get("Access-Control-Allow-Origin"); got != "http://example.com" {
		t.Errorf("白名单大小写没忽略：%q", got)
	}
	// 不在名单里：不加头，但请求本身不拒（curl / 同源照常用）
	bad := corsReq(t, s, "GET", "/app/api/x", "http://evil.com", nil)
	if got := bad.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("不在白名单却回了 ACAO=%q", got)
	}
	if bad.Code != 200 {
		t.Errorf("非白名单来源的请求状态 %d，期望不被服务端拒绝", bad.Code)
	}
}

// 带 cookie：回显来源 + Allow-Credentials
func TestCORSCredentials(t *testing.T) {
	s, _ := corsServer(t, config.JSCORS{Enabled: config.Bool(true), Credentials: true})
	rr := corsReq(t, s, "GET", "/app/api/x", "http://localhost:3000", nil)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:3000" {
		t.Errorf("带凭据时必须回显来源，实际 %q", got)
	}
	if got := rr.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Errorf("Allow-Credentials = %q", got)
	}
}

// 出错的响应也要带 CORS 头，否则浏览器只报"跨域被拦"，把真正的错藏起来
func TestCORSErrorResponse(t *testing.T) {
	s, _ := corsServer(t, config.JSCORS{Enabled: config.Bool(true)})
	rr := corsReq(t, s, "GET", "/app/boom", "http://localhost:3000", nil)
	if rr.Code != 500 {
		t.Fatalf("状态 %d", rr.Code)
	}
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("错误响应缺 CORS 头（ACAO=%q）", got)
	}
}

// 静态文件同样要带（跨域引用字体必须有）
func TestCORSStatic(t *testing.T) {
	s, root := corsServer(t, config.JSCORS{Enabled: config.Bool(true)})
	writeFile(t, s.SiteStaticDir("default"), "font.woff2", "xx")
	rr := corsReq(t, s, "GET", "/wwwroot/font.woff2", "http://localhost:3000", nil)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("静态文件的 ACAO = %q", got)
	}
	if got := rr.Header().Get("Content-Type"); got != "font/woff2" {
		t.Errorf("Content-Type = %q", got)
	}
	_ = root
}

// 配置接口能存能读（设置页要能改）
func TestCORSConfigRoundTrip(t *testing.T) {
	s, _, _ := newConfigServer(t)
	// 拿当前完整配置再改：后端是整体替换语义，只发一半会被当成"其余全清零"
	_, cur := do(t, s, "GET", "127.0.0.1:1", "")
	js, _ := cur["jsapp"].(map[string]interface{})
	js["cors"] = map[string]interface{}{
		"enabled": true, "origins": []string{"http://localhost:3000"},
		"credentials": false, "maxAgeSec": 120,
	}
	raw, _ := json.Marshal(cur)
	rr, _ := do(t, s, "POST", "127.0.0.1:1", string(raw))
	if rr.Code != 200 {
		t.Fatalf("保存失败 %d %s", rr.Code, rr.Body.String())
	}
	got := s.Config.Get().JS.CORS
	if !got.EnabledOn() || len(got.Origins) != 1 || got.MaxAge() != 120 {
		t.Errorf("存回来的配置不对: %+v", got)
	}
}

// 代码级跨域：全局配置关掉，脚本自己写头也能成（预检同样由脚本答）
func TestCORSScriptLevel(t *testing.T) {
	s, root := jsAppServer(t) // Config 为 nil，等于全局没开
	writeScript(t, root, "partner.js", `
const origin = Request.Headers.origin ?? "";
if (origin === "https://partner.example.com") {
    Response.Header("Access-Control-Allow-Origin", origin);
    Response.Header("Vary", "Origin");
    if (Request.Method === "OPTIONS") {
        Response.Header("Access-Control-Allow-Methods", "GET, POST, OPTIONS");
        Response.Header("Access-Control-Allow-Headers", "content-type");
        Response.Status(204);
        return;
    }
}
Response.Json({ from: origin });
`)
	// 预检：脚本答 204 + 三个头
	pre := corsReq(t, s, "OPTIONS", "/app/partner", "https://partner.example.com", map[string]string{
		"Access-Control-Request-Method": "POST",
	})
	if pre.Code != http.StatusNoContent {
		t.Fatalf("预检状态 %d，期望 204", pre.Code)
	}
	if got := pre.Header().Get("Access-Control-Allow-Origin"); got != "https://partner.example.com" {
		t.Errorf("ACAO = %q", got)
	}
	if got := pre.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "POST") {
		t.Errorf("Allow-Methods = %q", got)
	}

	// 正式请求：头挂上，业务照常
	ok := corsReq(t, s, "GET", "/app/partner", "https://partner.example.com", nil)
	if ok.Code != 200 || ok.Header().Get("Access-Control-Allow-Origin") != "https://partner.example.com" {
		t.Errorf("正式请求 %d，ACAO=%q", ok.Code, ok.Header().Get("Access-Control-Allow-Origin"))
	}

	// 别的来源：脚本不加头
	bad := corsReq(t, s, "GET", "/app/partner", "https://evil.com", nil)
	if bad.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("非合作方拿到了 ACAO")
	}
}

// 全局开着的时候，脚本写的同名头要**覆盖**而不是追加 ——
// 两个同名 ACAO 会被浏览器整条拒掉，比不设还糟
func TestCORSScriptOverridesHost(t *testing.T) {
	s, root := corsServer(t, config.JSCORS{Enabled: config.Bool(true)}) // 全局：任意来源 *
	writeScript(t, root, "strict.js", `
Response.Header("Access-Control-Allow-Origin", "https://only.example.com");
Response.Json({ ok: 1 });
`)
	rr := corsReq(t, s, "GET", "/app/strict", "https://any.example.com", nil)
	vals := rr.Header().Values("Access-Control-Allow-Origin")
	if len(vals) != 1 {
		t.Fatalf("ACAO 有 %d 个值 %v，浏览器会整条拒掉", len(vals), vals)
	}
	if vals[0] != "https://only.example.com" {
		t.Errorf("脚本写的头没生效，实际 %q", vals[0])
	}
}

// ---- 声明式跨域：脚本顶部一行注释，宿主负责预检与响应头 ----

func TestCORSDirective(t *testing.T) {
	s, root := jsAppServer(t) // 全局配置没开
	// 脚本里放一个必然报错的语句：预检如果真去执行，就会 500
	writeScript(t, root, "api/p.js", `// @cors https://partner.example.com, https://ops.example.com
null.x;
Response.Json({ ok: 1 });
`)

	pre := corsReq(t, s, "OPTIONS", "/app/api/p", "https://ops.example.com", map[string]string{
		"Access-Control-Request-Method": "POST",
	})
	if pre.Code != http.StatusNoContent {
		t.Fatalf("预检 %d，期望 204（没执行脚本）", pre.Code)
	}
	if got := pre.Header().Get("Access-Control-Allow-Origin"); got != "https://ops.example.com" {
		t.Errorf("ACAO = %q", got)
	}

	// 正式请求：头在，脚本照常执行（这里会 500，但头必须还在）
	rr := corsReq(t, s, "GET", "/app/api/p", "https://partner.example.com", nil)
	if rr.Code != 500 {
		t.Fatalf("正式请求 %d，期望 500（脚本自己报错）", rr.Code)
	}
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "https://partner.example.com" {
		t.Errorf("错误响应缺 CORS 头（ACAO=%q）", got)
	}

	// 不在名单的来源：不带头
	bad := corsReq(t, s, "GET", "/app/api/p", "https://evil.com", nil)
	if bad.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("非名单来源拿到了 ACAO")
	}
}

func TestCORSDirectiveWildcard(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "w.js", `// @cors *
// @cors-credentials
Response.Text("ok");
`)
	rr := corsReq(t, s, "GET", "/app/w", "https://any.example.com", nil)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "https://any.example.com" {
		t.Errorf("带凭据时应回显来源，实际 %q", got)
	}
	if got := rr.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Errorf("Allow-Credentials = %q", got)
	}
}

// 声明必须在文件顶部；藏在代码后面的不该生效
func TestCORSDirectiveMustBeAtTop(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "late.js", `const a = 1;
// @cors https://partner.example.com
Response.Text("ok");
`)
	rr := corsReq(t, s, "GET", "/app/late", "https://partner.example.com", nil)
	if rr.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("代码之后的 @cors 不该生效")
	}
}

// 写了 @cors 却没写来源：明确报错，而不是静默不生效
func TestCORSDirectiveEmpty(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "empty.js", `// @cors
Response.Text("ok");
`)
	rr := corsReq(t, s, "GET", "/app/empty", "https://partner.example.com", nil)
	if rr.Code != 500 || !strings.Contains(rr.Body.String(), "@cors") {
		t.Errorf("状态 %d，body=%q", rr.Code, rr.Body.String())
	}
}

// ---- 路由级跨域：web/cors.json（脚本文件一个字都不用改）----

func writeCORSJSON(t *testing.T, root, body string) {
	t.Helper()
	path := filepath.Join(root, "cors.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCORSRouteFile(t *testing.T) {
	s, root := jsAppServer(t) // 全局配置没开
	writeScript(t, root, "api/partner.js", `null.x;`) // 执行就会 500，用来证明预检没跑脚本
	writeScript(t, root, "api/orders/list.js", `Response.Text("list");`)
	writeScript(t, root, "api/open.js", `Response.Text("open");`)
	writeCORSJSON(t, root, `{
  "rules": [
    { "path": "api/partner", "origins": ["https://partner.example.com"] },
    { "path": "api/*", "origins": ["*"] }
  ]
}`)

	// 精确规则命中 + 预检不执行脚本
	pre := corsReq(t, s, "OPTIONS", "/app/api/partner", "https://partner.example.com", map[string]string{
		"Access-Control-Request-Method": "POST",
	})
	if pre.Code != http.StatusNoContent {
		t.Fatalf("预检 %d，期望 204", pre.Code)
	}
	if got := pre.Header().Get("Access-Control-Allow-Origin"); got != "https://partner.example.com" {
		t.Errorf("ACAO = %q", got)
	}

	// 精确规则不命中（别的来源）→ 退到前缀规则 `api/*`
	any := corsReq(t, s, "GET", "/app/api/open", "https://any.example.com", nil)
	if got := any.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("前缀规则没生效，ACAO = %q", got)
	}

	// 深层路径也吃 `api/*`
	deep := corsReq(t, s, "GET", "/app/api/orders/list", "https://any.example.com", nil)
	if got := deep.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("深层路径 ACAO = %q", got)
	}

	// 精确规则优先于前缀规则：partner 的来源在该规则里，前缀规则不该盖掉它
	// （这里用不在精确名单里的来源验证"精确规则优先但不放行别人"）
	stolen := corsReq(t, s, "GET", "/app/api/partner", "https://any.example.com", nil)
	if got := stolen.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("精确规则被前缀规则覆盖了，ACAO = %q", got)
	}
}

// 没有规则命中 / 文件不存在 → 回到全局配置（这里是关，所以没有任何头）
func TestCORSRouteFileFallback(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "plain.js", `Response.Text("ok");`)

	// 文件不存在
	if rr := corsReq(t, s, "GET", "/app/plain", "https://x.example.com", nil); rr.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("没有 cors.json 却加上了 CORS 头")
	}

	// 规则不匹配
	writeCORSJSON(t, root, `{"rules":[{"path":"api/partner","origins":["*"]}]}`)
	if rr := corsReq(t, s, "GET", "/app/plain", "https://x.example.com", nil); rr.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("规则没命中却加上了 CORS 头")
	}

	// 改文件立刻生效（mtime 变了就要重读）
	writeCORSJSON(t, root, `{"rules":[{"path":"plain","origins":["https://x.example.com"]}]}`)
	rr := corsReq(t, s, "GET", "/app/plain", "https://x.example.com", nil)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "https://x.example.com" {
		t.Errorf("改完 cors.json 没立刻生效，ACAO = %q", got)
	}
}

// 写坏的 JSON 只是不生效，不能让所有接口 500
func TestCORSRouteFileBroken(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "plain.js", `Response.Text("ok");`)
	writeCORSJSON(t, root, `{ not json`)
	rr := corsReq(t, s, "GET", "/app/plain", "https://x.example.com", nil)
	if rr.Code != 200 || rr.Body.String() != "ok" {
		t.Errorf("坏配置影响到了业务：%d %q", rr.Code, rr.Body.String())
	}
}

// ---- Response.End / Response.Cors：脚本里不用写 if ... return ----

func TestResponseEnd(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "end.js", `
Response.Write("A");
const f = () => {
    Response.Write("B");
    Response.End();          // 从函数里调用也能停住整个脚本
    Response.Write("C");
};
f();
Response.Write("D");          // 这一行不会执行
`)
	rr := runApp(t, s, "GET", "/app/end", "", nil)
	if got := rr.Body.String(); got != "AB" {
		t.Errorf("正文 %q，期望 AB（End 之后的一律不执行）", got)
	}
	if rr.Code != 200 {
		t.Errorf("状态 %d，End 不该算失败", rr.Code)
	}
}

// End 在循环里也立刻收场，不需要 break 一层层往外传
func TestResponseEndInLoop(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "loop.js", `
for (let i = 0; i < 10; i++) {
    Response.Write(String(i));
    if (i === 2) {
        Response.End();
    }
}
Response.Write("X");
`)
	if got := runApp(t, s, "GET", "/app/loop", "", nil).Body.String(); got != "012" {
		t.Errorf("正文 %q，期望 012", got)
	}
}

// Response.Cors：预检自动收场（脚本不往下跑），普通请求只挂头
func TestResponseCors(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "c.js", `
Response.Cors("https://partner.example.com");
Response.Write("business");     // 普通请求会跑到这里；预检不会
`)

	pre := corsReq(t, s, "OPTIONS", "/app/c", "https://partner.example.com", map[string]string{
		"Access-Control-Request-Method": "POST",
	})
	if pre.Code != http.StatusNoContent {
		t.Fatalf("预检 %d，期望 204（body=%q）", pre.Code, pre.Body.String())
	}
	if pre.Body.Len() != 0 {
		t.Errorf("预检不该有正文，实际 %q", pre.Body.String())
	}
	if ck := pre.Header().Values("Set-Cookie"); len(ck) != 0 {
		t.Errorf("预检不该种 cookie，实际 %v", ck)
	}
	if got := pre.Header().Get("Access-Control-Allow-Origin"); got != "https://partner.example.com" {
		t.Errorf("ACAO = %q", got)
	}
	if got := pre.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "POST") {
		t.Errorf("Allow-Methods = %q", got)
	}

	// 普通请求：头挂上，业务照跑
	ok := corsReq(t, s, "GET", "/app/c", "https://partner.example.com", nil)
	if ok.Body.String() != "business" {
		t.Errorf("正文 %q，期望 business", ok.Body.String())
	}
	if got := ok.Header().Get("Access-Control-Allow-Origin"); got != "https://partner.example.com" {
		t.Errorf("普通请求 ACAO = %q", got)
	}

	// 别的来源：不加头，业务照跑
	bad := corsReq(t, s, "GET", "/app/c", "https://evil.com", nil)
	if bad.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("非名单来源拿到了 ACAO")
	}
	if bad.Body.String() != "business" {
		t.Errorf("非名单来源的正文 %q", bad.Body.String())
	}
}

// 来源可以是运行时算出来的（这是它比 cors.json 强的地方）
func TestResponseCorsDynamicOrigin(t *testing.T) {
	s, root := jsAppServer(t)
	writeScript(t, root, "dyn.js", `
const allowed = db.one("select 'https://tenant.example.com' as origin").origin;
Response.Cors(allowed);
Response.Text("ok");
`)
	rr := corsReq(t, s, "GET", "/app/dyn", "https://tenant.example.com", nil)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "https://tenant.example.com" {
		t.Errorf("ACAO = %q（运行时来源没生效）", got)
	}
}

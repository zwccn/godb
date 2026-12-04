package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"godb/gojs"
)

// ---- 工作区的文件增删改 ----

// fileOp 发一个 /api/jsapp/<op> 请求。
func fileOp(t *testing.T, s *Server, site, op, remote, body string) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/jsapp/"+op, strings.NewReader(body))
	req.RemoteAddr = remote
	rr := httptest.NewRecorder()
	s.HandlerForSite(site).ServeHTTP(rr, req)
	var out map[string]interface{}
	if rr.Body.Len() > 0 {
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
	}
	return rr, out
}

func TestJSAppNewFile(t *testing.T) {
	s, dir := siteServer(t)
	root := gojs.SiteRoot(dir, "default")

	rr, out := fileOp(t, s, "default", "new", "127.0.0.1:5000", `{"path":"api/v2/orders.js"}`)
	if rr.Code != 200 {
		t.Fatalf("新建 = %d %q", rr.Code, rr.Body.String())
	}
	if out["path"] != "api/v2/orders.js" {
		t.Errorf("返回路径 = %v", out["path"])
	}
	b, err := os.ReadFile(filepath.Join(root, "api", "v2", "orders.js"))
	if err != nil {
		t.Fatalf("文件没建出来：%v", err)
	}
	// 模板要指出访问路径：新建出来的文件不该是一屏白
	if !strings.Contains(string(b), "/app/api/v2/orders") {
		t.Errorf("模板里没有访问路径：%q", string(b))
	}
	if !strings.Contains(string(b), "Response.Ok") {
		t.Errorf("模板里没有能跑的一句：%q", string(b))
	}

	// 同名再来一次：409（不覆盖别人的内容）
	if rr, _ := fileOp(t, s, "default", "new", "127.0.0.1:5000", `{"path":"api/v2/orders.js"}`); rr.Code != http.StatusConflict {
		t.Errorf("重名应当 409，实际 %d", rr.Code)
	}

	// 目录
	if rr, _ := fileOp(t, s, "default", "new", "127.0.0.1:5000", `{"path":"api/empty","dir":true}`); rr.Code != 200 {
		t.Errorf("建目录 = %d", rr.Code)
	}
	if st, err := os.Stat(filepath.Join(root, "api", "empty")); err != nil || !st.IsDir() {
		t.Errorf("目录没建出来：%v", err)
	}

	// 清单里要能看到空目录（资源管理器靠它显示"还没放文件"的目录）
	scripts, dirs := listScripts(root)
	if !contains(dirs, "api/empty") {
		t.Errorf("空目录没进清单：%v（脚本 %d 个）", dirs, len(scripts))
	}
}

// db.js 是库配置，不是接口脚本，但它要出现在文件清单里让人能打开编辑；
// 「运行」置灰是前端的事（jswIsConfig），后端清单不该再把它藏起来。
func TestJSAppListShowsDBConfig(t *testing.T) {
	s, _ := siteServer(t)
	root := gojs.SiteRoot(s.dataRoot(), "default")
	scripts, _ := listScripts(root)
	found := false
	for _, sc := range scripts {
		if sc.Path == "db.js" {
			found = true
		}
	}
	if !found {
		t.Errorf("db.js 没出现在文件清单里: %+v", scripts)
	}
	if n := s.countSiteScripts("default"); n < 1 {
		t.Errorf("db.js 没算进脚本数: %d", n)
	}
}

func TestJSAppNewPathGuards(t *testing.T) {
	s, _ := siteServer(t)
	cases := []struct {
		name string
		body string
		want int
	}{
		{"越界", `{"path":"../evil.js"}`, 400},
		{"反斜杠", `{"path":"api\\evil.js"}`, 400},
		{"空路径", `{"path":"  "}`, 400},
		{"站点根的上一级", `{"path":"a/../../x.js"}`, 400},
	}
	for _, c := range cases {
		rr, _ := fileOp(t, s, "default", "new", "127.0.0.1:5000", c.body)
		if rr.Code != c.want {
			t.Errorf("%s：想要 %d，实际 %d %q", c.name, c.want, rr.Code, rr.Body.String())
		}
	}
	// 远程不许动文件
	if rr, _ := fileOp(t, s, "default", "new", "10.0.0.9:5000", `{"path":"api/x.js"}`); rr.Code != http.StatusForbidden {
		t.Errorf("远程新建应当 403，实际 %d", rr.Code)
	}
}

func TestJSAppRename(t *testing.T) {
	s, dir := siteServer(t)
	root := gojs.SiteRoot(dir, "default")
	writeScript(t, root, "api/a.js", `Response.Text("a");`)

	if rr, _ := fileOp(t, s, "default", "rename", "127.0.0.1:5000", `{"path":"api/a.js","to":"api/b.js"}`); rr.Code != 200 {
		t.Fatalf("改名 = %d %q", rr.Code, rr.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "api", "b.js")); err != nil {
		t.Error("新名字不存在")
	}
	if _, err := os.Stat(filepath.Join(root, "api", "a.js")); !os.IsNotExist(err) {
		t.Error("旧名字还在")
	}

	// 目标已存在：409
	writeScript(t, root, "api/c.js", `Response.Text("c");`)
	if rr, _ := fileOp(t, s, "default", "rename", "127.0.0.1:5000", `{"path":"api/b.js","to":"api/c.js"}`); rr.Code != http.StatusConflict {
		t.Errorf("改名到已存在的文件应当 409，实际 %d", rr.Code)
	}

	// 目录挪进自己：400（不做这个校验会把目录弄丢）
	if rr, _ := fileOp(t, s, "default", "rename", "127.0.0.1:5000", `{"path":"api","to":"api/inner"}`); rr.Code != 400 {
		t.Errorf("目录挪进自己应当 400，实际 %d", rr.Code)
	}

	// 源不存在：404
	if rr, _ := fileOp(t, s, "default", "rename", "127.0.0.1:5000", `{"path":"api/nope.js","to":"api/z.js"}`); rr.Code != http.StatusNotFound {
		t.Errorf("源不存在应当 404，实际 %d", rr.Code)
	}
}

func TestJSAppDeleteGoesToTrash(t *testing.T) {
	s, dir := siteServer(t)
	root := gojs.SiteRoot(dir, "default")
	writeScript(t, root, "api/gone.js", `Response.Text("bye");`)

	rr, out := fileOp(t, s, "default", "delete", "127.0.0.1:5000", `{"path":"api/gone.js"}`)
	if rr.Code != 200 {
		t.Fatalf("删除 = %d %q", rr.Code, rr.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "api", "gone.js")); !os.IsNotExist(err) {
		t.Error("文件还在站点目录里")
	}
	// 回收站里要有，而且路径要回给前端（"去哪捞"这件事得说清楚）
	trash, _ := out["trash"].(string)
	if trash == "" {
		t.Fatalf("没有返回回收站路径：%v", out)
	}
	b, err := os.ReadFile(filepath.Join(s.dataRoot(), filepath.FromSlash(trash)))
	if err != nil {
		t.Fatalf("回收站里找不到：%v", err)
	}
	if !strings.Contains(string(b), "bye") {
		t.Errorf("回收站里的内容不对：%q", string(b))
	}
	// 回收站不在站点目录里 —— 否则它会变成一堆能访问的接口
	if _, err := os.Stat(filepath.Join(root, ".jsapp-trash")); !os.IsNotExist(err) {
		t.Error("回收站不该建在站点目录里")
	}

	// 删不存在的东西：404
	if rr, _ := fileOp(t, s, "default", "delete", "127.0.0.1:5000", `{"path":"api/gone.js"}`); rr.Code != http.StatusNotFound {
		t.Errorf("删不存在的文件应当 404，实际 %d", rr.Code)
	}
}

func TestJSAppDeleteDir(t *testing.T) {
	s, dir := siteServer(t)
	root := gojs.SiteRoot(dir, "default")
	writeScript(t, root, "api/v2/x.js", `Response.Text("x");`)
	writeScript(t, root, "api/v2/y.js", `Response.Text("y");`)

	if rr, _ := fileOp(t, s, "default", "delete", "127.0.0.1:5000", `{"path":"api/v2"}`); rr.Code != 200 {
		t.Fatalf("删目录 = %d %q", rr.Code, rr.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "api", "v2")); !os.IsNotExist(err) {
		t.Error("目录还在")
	}
}

// ---- 趋势：最近 60 分钟每分钟一桶 ----

func TestJSTrendBuckets(t *testing.T) {
	jsStat.reset()
	defer jsStat.reset()

	now := time.Now()
	base := now.Truncate(time.Minute)

	jsStat.record(jsRecord{At: base.Add(5 * time.Second), Script: "a.js", Status: 200, Ms: 3})
	jsStat.record(jsRecord{At: base.Add(20 * time.Second), Script: "a.js", Status: 200, Ms: 4})
	jsStat.record(jsRecord{At: base.Add(30 * time.Second), Script: "a.js", Status: 500, Ms: 9})
	// 10 分钟前的一桶
	older := base.Add(-10 * time.Minute).Add(10 * time.Second)
	jsStat.record(jsRecord{At: older, Script: "b.js", Status: 200, Ms: 2})

	pts := jsStat.trendSince(now)
	if len(pts) != jsTrendMinutes {
		t.Fatalf("应当有 %d 个点，得到 %d", jsTrendMinutes, len(pts))
	}
	// 最后一个点是本分钟
	last := pts[len(pts)-1]
	if last.Calls != 3 || last.Errors != 1 {
		t.Errorf("本分钟应当 3 次调用 1 次错误，得到 %d/%d", last.Calls, last.Errors)
	}
	// 往前数第 10 个（含本分钟共 11 个）是刚才那桶
	got := pts[len(pts)-11]
	if got.Calls != 1 || got.Errors != 0 {
		t.Errorf("10 分钟前应当 1 次调用，得到 %d", got.Calls)
	}
	// 中间空桶要补 0（不补的话前端画出来是一段断线）
	if pts[len(pts)-5].Calls != 0 {
		t.Errorf("5 分钟前应当是空的，得到 %d", pts[len(pts)-5].Calls)
	}
	// 时间正序：每个点相差一分钟
	for i := 1; i < len(pts); i++ {
		if pts[i].At.Sub(pts[i-1].At) != time.Minute {
			t.Fatalf("第 %d 个点的时间不连续：%v → %v", i, pts[i-1].At, pts[i].At)
		}
	}
}

// 槽位复用：60 分钟前那一格被新的一分钟覆盖后，不该再被算进来。
func TestJSTrendSlotReuse(t *testing.T) {
	jsStat.reset()
	defer jsStat.reset()

	now := time.Now().Truncate(time.Minute)
	// 同一槽位（相差正好 60 分钟）写两次，后一次应当把前一次顶掉
	jsStat.record(jsRecord{At: now.Add(-60 * time.Minute), Script: "old.js", Status: 200, Ms: 1})
	jsStat.record(jsRecord{At: now, Script: "new.js", Status: 200, Ms: 1})

	pts := jsStat.trendSince(now)
	if pts[len(pts)-1].Calls != 1 {
		t.Errorf("本分钟应当 1 次，得到 %d", pts[len(pts)-1].Calls)
	}
	// 60 分钟前已经滚出窗口，但即便在窗口边界也不该带上旧值
	total := 0
	for _, p := range pts {
		total += p.Calls
	}
	if total != 1 {
		t.Errorf("窗口内总调用应当 1，得到 %d —— 槽位复用把旧值算进来了", total)
	}
}

// p95：样本少时等于最大值；样本多时排除极端值。
func TestJSP95(t *testing.T) {
	if p95Of(nil) != 0 {
		t.Error("空样本应当是 0")
	}
	one := []jsRecord{{Ms: 7}}
	if p95Of(one) != 7 {
		t.Errorf("单样本应当是 7，得到 %d", p95Of(one))
	}
	// 100 个样本，1..100 ms：95 分位应当落在 95 附近（不是最大值 100）
	var many []jsRecord
	for i := 1; i <= 100; i++ {
		many = append(many, jsRecord{Ms: int64(i)})
	}
	got := p95Of(many)
	if got < 94 || got > 96 {
		t.Errorf("100 个样本的 p95 应当在 95 附近，得到 %d", got)
	}
}

// 概览接口要把新字段带出去：摘要、趋势、p95、目录。
func TestJSAppViewHasDashboardFields(t *testing.T) {
	s, dir := siteServer(t)
	root := gojs.SiteRoot(dir, "default")
	writeScript(t, root, "api/sum.js", "// 一句话说明\n\nResponse.Ok({ ok: true });\n")
	if err := os.MkdirAll(filepath.Join(root, "api", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	d := runJSON(t, s, root, "x.js", `Response.Ok({ ok: true });`)
	_ = d
	rr := serveSite(s, "default", "GET", "/api/jsapp")
	if rr.Code != 200 {
		t.Fatalf("/api/jsapp = %d", rr.Code)
	}
	var view struct {
		Scripts []struct {
			Path    string `json:"path"`
			Summary string `json:"summary"`
		} `json:"scripts"`
		Dirs  []string `json:"dirs"`
		Trend []struct {
			Calls int `json:"calls"`
		} `json:"trend"`
		Overview struct {
			P95Ms int64 `json:"p95Ms"`
		} `json:"overview"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil {
		t.Fatalf("响应不是 JSON：%v", err)
	}
	var sum string
	for _, sc := range view.Scripts {
		if sc.Path == "api/sum.js" {
			sum = sc.Summary
		}
	}
	if sum != "一句话说明" {
		t.Errorf("摘要没取到首行注释：%q", sum)
	}
	if !contains(view.Dirs, "api/empty") {
		t.Errorf("空目录没下发：%v", view.Dirs)
	}
	// wwwroot 是静态资源，不是接口目录：它和它的子目录都不该出现在脚本树里
	for _, d := range view.Dirs {
		if d == "wwwroot" || strings.HasPrefix(d, "wwwroot/") {
			t.Errorf("wwwroot 不该进脚本树：%v", view.Dirs)
		}
	}
	if len(view.Trend) != jsTrendMinutes {
		t.Errorf("趋势点数 = %d", len(view.Trend))
	}
}

func contains(list []string, want string) bool {
	for _, x := range list {
		if x == want {
			return true
		}
	}
	return false
}

// 站点根是相对路径时的删除：`-data godb-data` 就是这种跑法。
//
// 这条踩过坑：ResolveNewFile 返回绝对路径，站点根是相对的，
// filepath.Rel 直接报 "can't make ... relative to ..."，删除永远失败。
func TestRelToRootWithRelativeRoot(t *testing.T) {
	dir := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(old)

	relRoot := filepath.Join("data", "web", "default")
	if err := os.MkdirAll(filepath.Join(relRoot, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	full, err := gojs.ResolveNewFile(relRoot, "api/x.js")
	if err != nil {
		t.Fatal(err)
	}
	got, err := relToRoot(relRoot, full)
	if err != nil {
		t.Fatalf("相对站点根算相对路径失败：%v", err)
	}
	if filepath.ToSlash(got) != "api/x.js" {
		t.Errorf("relToRoot = %q，期望 api/x.js", got)
	}
}

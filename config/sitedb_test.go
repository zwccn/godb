package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSiteDBCfgValidate(t *testing.T) {
	cases := []struct {
		name string
		cfg  SiteDBCfg
		want string
	}{
		{"空配置合法", SiteDBCfg{}, ""},
		{"通配合法", SiteDBCfg{AllowDBs: []string{"*"}}, ""},
		{"具体名单合法", SiteDBCfg{AllowDBs: []string{"blog", "shop"}, DefaultDB: "blog"}, ""},
		{"空库名", SiteDBCfg{AllowDBs: []string{"blog", ""}}, "空库名"},
		{"库名非法", SiteDBCfg{AllowDBs: []string{"Bad Name"}}, "非法库名"},
		{"defaultDB 越界", SiteDBCfg{AllowDBs: []string{"blog"}, DefaultDB: "shop"}, "不在 allowDbs"},
		{"defaultDB 非法", SiteDBCfg{DefaultDB: "Bad Name"}, "defaultDB 非法"},
	}
	for _, c := range cases {
		err := c.cfg.Validate()
		if c.want == "" {
			if err != nil {
				t.Errorf("%s：不该报错，实际 %v", c.name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s：应当报错", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：报错里没有 %q：%v", c.name, c.want, err)
		}
	}
}

func TestSiteDBLoadMissingIsAll(t *testing.T) {
	root := t.TempDir()
	cfg, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("没有 db.js 不该报错：%v", err)
	}
	if !cfg.All() || len(cfg.AllowDBs) != 0 || cfg.DefaultDB != "" {
		t.Fatalf("没有 db.js 应当是空配置（不限库），实际 %+v", cfg)
	}
}

func TestSiteDBSaveLoadRoundTrip(t *testing.T) {
	root := t.TempDir()
	want := SiteDBCfg{AllowDBs: []string{"blog", "shop"}, DefaultDB: "blog"}
	if err := SaveSiteDB(root, want); err != nil {
		t.Fatalf("写 db.js：%v", err)
	}
	b, err := os.ReadFile(SiteDBPath(root))
	if err != nil {
		t.Fatalf("读文件：%v", err)
	}
	if !strings.Contains(string(b), "module.exports = {") || !strings.Contains(string(b), `"blog"`) {
		t.Fatalf("写出来的不是 module.exports 配置：%s", b)
	}
	got, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("读 db.js：%v", err)
	}
	if len(got.AllowDBs) != 2 || got.AllowDBs[0] != "blog" || got.AllowDBs[1] != "shop" || got.DefaultDB != "blog" {
		t.Fatalf("往返不一致：want %+v got %+v", want, got)
	}
}

// 手改 db.js 后下一次读必须看到新值（缓存按 mtime+size 失效）。
func TestSiteDBCacheInvalidatesOnEdit(t *testing.T) {
	root := t.TempDir()
	path := SiteDBPath(root)
	if err := SaveSiteDB(root, SiteDBCfg{AllowDBs: []string{"blog"}, DefaultDB: "blog"}); err != nil {
		t.Fatal(err)
	}
	first, err := LoadSiteDB(root)
	if err != nil || len(first.AllowDBs) != 1 {
		t.Fatalf("首次加载：%+v %v", first, err)
	}
	// 同一秒写完 mtime 可能不变；size 变了（多一个库名）也应触发重读。
	// gojs 只支持双引号字符串（和项目里的脚本一样）。
	if err := os.WriteFile(path, []byte(`module.exports = { dbs: ["blog","shop"], defaultDB: "shop" };`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("手改后加载：%v", err)
	}
	if len(second.AllowDBs) != 2 || second.DefaultDB != "shop" {
		t.Fatalf("手改没生效（缓存没失效）：%+v", second)
	}
	// mtime 变了但 size 恰好相同的情况也要覆盖。
	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(path, []byte(`module.exports = { dbs: ["a"], defaultDB: "a" };`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	third, err := LoadSiteDB(root)
	if err != nil || len(third.AllowDBs) != 1 || third.AllowDBs[0] != "a" {
		t.Fatalf("同尺寸改写没生效：%+v %v", third, err)
	}
}

func TestSiteDBAcceptsJSStyle(t *testing.T) {
	root := t.TempDir()
	src := "// 允许两个库\nconst dbs = [\"blog\", \"shop\"];\nmodule.exports = { dbs: dbs, defaultDB: \"blog\" };\n"
	if err := os.WriteFile(SiteDBPath(root), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("JS 写法解析失败：%v", err)
	}
	if len(cfg.AllowDBs) != 2 || cfg.DefaultDB != "blog" {
		t.Fatalf("JS 写法解析结果不对：%+v", cfg)
	}
}

func TestSiteDBBadConfigFailsClosed(t *testing.T) {
	root := t.TempDir()
	for _, src := range []string{
		"module.exports = { dbs: ['Bad Name'] };",
		"module.exports = { dbs: ['blog'], defaultDB: 'shop' };",
		"this is not javascript ???",
	} {
		if err := os.WriteFile(SiteDBPath(root), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSiteDB(root); err == nil {
			t.Errorf("坏配置不该静默放行：%s", src)
		}
	}
}

func TestMigrateSiteDBs(t *testing.T) {
	data := t.TempDir()
	if err := os.MkdirAll(filepath.Join(data, "web", "blog"), 0o755); err != nil {
		t.Fatal(err)
	}
	sites := []Site{
		{Name: "default", Port: 8080, DBs: []string{"*"}},
		{Name: "blog", Port: 8081, DBs: []string{"blog", "shop"}, DefaultDB: "blog"},
	}
	changed, err := MigrateSiteDBs(data, sites)
	if err != nil {
		t.Fatalf("迁移失败：%v", err)
	}
	if !changed {
		t.Fatal("有老字段却说没迁移")
	}
	for _, s := range sites {
		if s.DBs != nil || s.DefaultDB != "" {
			t.Errorf("迁移后老字段没清：%+v", s)
		}
		cfg, err := LoadSiteDB(s.Root(data))
		if err != nil {
			t.Fatalf("读迁移后的 db.js：%v", err)
		}
		if s.Name == "default" && !cfg.All() {
			t.Errorf("default 站点应当是全部库：%+v", cfg)
		}
		if s.Name == "blog" && (len(cfg.AllowDBs) != 2 || cfg.DefaultDB != "blog") {
			t.Errorf("blog 站点迁移内容不对：%+v", cfg)
		}
	}

	// 已存在的 db.js 不能被第二次迁移覆盖（用户手改过的更权威）。
	root := sites[1].Root(data)
	if err := os.WriteFile(SiteDBPath(root), []byte(`module.exports = { dbs: ["custom"] };`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	again := []Site{{Name: "blog", Port: 8081, DBs: []string{"old"}, DefaultDB: "old"}}
	if _, err := MigrateSiteDBs(data, again); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSiteDB(root)
	if err != nil || len(cfg.AllowDBs) != 1 || cfg.AllowDBs[0] != "custom" {
		t.Fatalf("已有的 db.js 被覆盖了：%+v %v", cfg, err)
	}
}

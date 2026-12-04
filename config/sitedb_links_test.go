package config

import (
	"os"
	"strings"
	"testing"
)

// 别名：db1 = from("shop") 这种字面量写法要能解析出来。
func TestSiteDBLinksFromLiteral(t *testing.T) {
	root := t.TempDir()
	src := "db1 = from(\"shop\");\n" +
		"db2 = from(\"blog\");\n" +
		"module.exports = { dbs: [\"shop\", \"blog\"], defaultDB: \"shop\" };\n"
	if err := os.WriteFile(SiteDBPath(root), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if len(cfg.Links) != 2 || cfg.Links["db1"] != "shop" || cfg.Links["db2"] != "blog" {
		t.Fatalf("别名没解出来：%+v", cfg.Links)
	}
}

func TestSiteDBLinksValidate(t *testing.T) {
	cases := []struct {
		name string
		cfg  SiteDBCfg
		want string
	}{
		{"别名合法", SiteDBCfg{AllowDBs: []string{"shop", "blog"}, Links: map[string]string{"db1": "shop"}}, ""},
		{"目标不在 dbs", SiteDBCfg{AllowDBs: []string{"blog"}, Links: map[string]string{"db1": "shop"}}, "先把它加进 allowDbs"},
		{"别名不是标识符", SiteDBCfg{AllowDBs: []string{"blog"}, Links: map[string]string{"db 1": "blog"}}, "不是合法的变量名"},
		{"别名撞内置", SiteDBCfg{AllowDBs: []string{"blog"}, Links: map[string]string{"table": "blog"}}, "冲突"},
		{"目标非法", SiteDBCfg{AllowDBs: []string{"*"}, Links: map[string]string{"db1": "Bad Name"}}, "非法库名"},
	}
	for _, c := range cases {
		err := c.cfg.Validate()
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s：不该报错，得到 %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s：想要包含 %q，得到 %v", c.name, c.want, err)
		}
	}
}

// 控制台保存（只改 dbs/defaultDB）不能把别名擦掉，写回去还得是字面量写法。
func TestSiteDBLinksRoundTrip(t *testing.T) {
	root := t.TempDir()
	want := SiteDBCfg{
		AllowDBs:  []string{"blog", "shop"},
		DefaultDB: "blog",
		Links:     map[string]string{"db1": "shop", "db2": "blog"},
	}
	if err := SaveSiteDB(root, want); err != nil {
		t.Fatalf("写 db.js：%v", err)
	}
	b, _ := os.ReadFile(SiteDBPath(root))
	if !strings.Contains(string(b), `db1 = from("shop");`) {
		t.Fatalf("写出来的不是字面量别名：\n%s", b)
	}
	got, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if len(got.Links) != 2 || got.Links["db1"] != "shop" || got.Links["db2"] != "blog" {
		t.Fatalf("别名往返丢失：%+v", got.Links)
	}
}

// 写成字符串的"别名"不算别名：拼错了不该静默变成"连了库"。
func TestSiteDBLinksIgnoredWhenNotFrom(t *testing.T) {
	root := t.TempDir()
	src := "db1 = \"shop\";\nmodule.exports = { dbs: [\"shop\"] };\n"
	if err := os.WriteFile(SiteDBPath(root), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	if len(cfg.Links) != 0 {
		t.Fatalf("字符串不该被当成别名：%+v", cfg.Links)
	}
}

// "不限库"要显式写成 ["*"]：文件里留 [] 会被误读成"一个库都不让用"。
func TestSiteDBSaveWritesStarForAll(t *testing.T) {
	root := t.TempDir()
	if err := SaveSiteDB(root, SiteDBCfg{}); err != nil {
		t.Fatalf("写 db.js：%v", err)
	}
	b, _ := os.ReadFile(SiteDBPath(root))
	if !strings.Contains(string(b), `allowDbs: ["*"]`) {
		t.Fatalf("空名单应当写成 [\"*\"]：\n%s", b)
	}
	cfg, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if !cfg.All() || !cfg.Allows("随便一个库") {
		t.Fatalf("[] 语义应当是不限库：%+v", cfg)
	}
}

// 老写法 dbs: 还要能读（已经写在别人站点目录里的文件不能一夜失效），
// 但写回去要变成 allowDbs。
func TestSiteDBAcceptsLegacyDbsKey(t *testing.T) {
	root := t.TempDir()
	src := `module.exports = { dbs: ["blog", "shop"], defaultDB: "blog" };` + "\n"
	if err := os.WriteFile(SiteDBPath(root), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("老键名应当能读：%v", err)
	}
	if len(cfg.AllowDBs) != 2 || cfg.AllowDBs[0] != "blog" {
		t.Fatalf("老键名解析不对：%+v", cfg.AllowDBs)
	}
	if err := SaveSiteDB(root, cfg); err != nil {
		t.Fatalf("写回失败：%v", err)
	}
	b, _ := os.ReadFile(SiteDBPath(root))
	if !strings.Contains(string(b), "allowDbs:") || strings.Contains(string(b), "  dbs:") {
		t.Fatalf("写回应当只剩 allowDbs：\n%s", b)
	}
}

// 空的 defaultDB 不写进文件：留空就是全局默认库，多一行只会让人问"这行干嘛的"。
func TestSiteDBOmitsEmptyDefaultDB(t *testing.T) {
	root := t.TempDir()
	if err := SaveSiteDB(root, SiteDBCfg{AllowDBs: []string{"*"}}); err != nil {
		t.Fatalf("写 db.js：%v", err)
	}
	b, _ := os.ReadFile(SiteDBPath(root))
	if strings.Contains(string(b), "  defaultDB:") {
		t.Fatalf("空 defaultDB 不该写出来：\n%s", b)
	}
	cfg, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if cfg.DefaultDB != "" || !cfg.All() {
		t.Fatalf("往返结果不对：%+v", cfg)
	}

	// 有值时照常写，而且能和 allowDbs 一起被解析
	if err := SaveSiteDB(root, SiteDBCfg{AllowDBs: []string{"blog"}, DefaultDB: "blog"}); err != nil {
		t.Fatalf("写 db.js：%v", err)
	}
	b, _ = os.ReadFile(SiteDBPath(root))
	if !strings.Contains(string(b), `defaultDB: "blog"`) {
		t.Fatalf("有值时应当写出来：\n%s", b)
	}
}

// 新站点的 db.js 里带一段注释示例：别名是唯一"不翻文档就不知道怎么写"的配置，
// 但示例必须是注释 —— 写活了会指向可能不存在的库，一调就报错。
func TestSiteDBTemplateHasCommentedAliasSample(t *testing.T) {
	root := t.TempDir()
	if err := SaveSiteDB(root, SiteDBCfg{AllowDBs: []string{"*"}}); err != nil {
		t.Fatalf("写 db.js：%v", err)
	}
	b, _ := os.ReadFile(SiteDBPath(root))
	s := string(b)
	if !strings.Contains(s, `//   db1 = from("shop");`) {
		t.Fatalf("模板里应当有注释的别名示例：\n%s", s)
	}
	cfg, err := LoadSiteDB(root)
	if err != nil {
		t.Fatalf("带注释示例的模板必须能正常解析：%v", err)
	}
	if len(cfg.Links) != 0 {
		t.Fatalf("注释掉的示例不该被当成别名：%+v", cfg.Links)
	}
}

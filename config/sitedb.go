package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"godb/gojs"
)

// 每个站点能访问哪些库，声明在站点自己的 db.js 里，和脚本放在一起。
//
// 为什么不放 config.json：库配置是"站点的一部分"，站点目录一搬/一备份就该跟着走；
// 放在全局配置里，复制站点目录后库限制就丢了。而且 db.js 用项目自带的 JS 解释器执行，
// 可以写注释和简单的表达式，比 JSON 数组更好维护。
//
// 唯一来源：不再有"db.js 和 config.json 两处都能改"这种情况。老配置里的 dbs /
// defaultDB 在 Load 时迁进 db.js 后即从 config.json 清掉（见 MigrateSiteDBs）。
const SiteDBFile = "db.js"

const siteDBMarker = "// db.js —— 本站点的数据库白名单（由控制台维护，也可以直接改，保存后即时生效）"

// SiteDBCfg 是 db.js 的 module.exports 形状。
type SiteDBCfg struct {
	// AllowDBs 是允许访问的库（白名单）；空或 ["*"] 表示全部。
	// JSON 键叫 allowDbs —— 老文件里的 dbs 仍然认（见 UnmarshalJSON）。
	AllowDBs  []string `json:"allowDbs"`
	DefaultDB string   `json:"defaultDB"`
	// Links 是"脚本里的别名 → 库名"，来自配置顶层的 db1 = from("shop")。
	//
	// 别名不改变白名单：目标库必须同时在 allowDbs 里，否则 Validate 直接报错 ——
	// "允许访问哪些库"只能有一处定义（见 Sites 设计文档 §4.5）。
	// 读取时由 parseSiteDB 从解释器的全局变量里收集，写回时按字面量重写。
	Links map[string]string `json:"links,omitempty"`
}

// siteDBLinkKey 是 from() 返回值上的标记键：只有带这个键的对象才算"库别名"。
// 用对象而不是裸字符串，是为了区分 `db1 = "shop"`（写错了）和 `db1 = from("shop")`。
const siteDBLinkKey = "__godb_db"

// from 在配置文件里的签名：from("库名") → 别名占位对象。
const siteDBLinkMax = 32

// UnmarshalJSON 让老的 `dbs:` 写法继续可用。
//
// 键名改成 allowDbs 是为了说清"这是白名单"（dbs 太像"数据库清单"），但已经
// 写在别人站点目录里的文件不能一夜失效：读的时候两个键都认，写的时候只写 allowDbs。
// 两个键同时出现时以 allowDbs 为准 —— 新写法更明确，避免旧键覆盖新值。
func (c *SiteDBCfg) UnmarshalJSON(b []byte) error {
	var aux struct {
		AllowDBs  []string          `json:"allowDbs"`
		DBs       []string          `json:"dbs"`
		DefaultDB string            `json:"defaultDB"`
		Links     map[string]string `json:"links"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	if aux.AllowDBs != nil {
		c.AllowDBs = aux.AllowDBs
	} else {
		c.AllowDBs = aux.DBs
	}
	c.DefaultDB = aux.DefaultDB
	c.Links = aux.Links
	return nil
}

// Allows 判断这个站点能不能访问某个库（大小写不敏感）。
// 空列表等价于 ["*"]：没配就是不限，和老行为的 len(DBs)==0 一致。
func (c SiteDBCfg) Allows(name string) bool {
	if len(c.AllowDBs) == 0 {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(name))
	for _, d := range c.AllowDBs {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "*" || d == low {
			return true
		}
	}
	return false
}

// All 表示不限库。
func (c SiteDBCfg) All() bool {
	if len(c.AllowDBs) == 0 {
		return true
	}
	for _, d := range c.AllowDBs {
		if strings.TrimSpace(d) == "*" {
			return true
		}
	}
	return false
}

// Validate 校验 db.js 导出的内容。错误文本都带 "db.js"，方便用户直接定位文件。
func (c SiteDBCfg) Validate() error {
	for _, d := range c.AllowDBs {
		s := strings.ToLower(strings.TrimSpace(d))
		if s == "" {
			return fmt.Errorf("db.js 的 allowDbs 里有空库名")
		}
		if s == "*" {
			continue
		}
		if !dbNameOK(s) {
			return fmt.Errorf("db.js 的 allowDbs 里有非法库名：%q", d)
		}
	}
	if def := strings.TrimSpace(c.DefaultDB); def != "" {
		if !dbNameOK(def) {
			return fmt.Errorf("db.js 的 defaultDB 非法：%q", c.DefaultDB)
		}
		if !c.Allows(def) {
			return fmt.Errorf("db.js 的 defaultDB %q 不在 allowDbs 允许列表里", c.DefaultDB)
		}
	}
	if len(c.Links) > siteDBLinkMax {
		return fmt.Errorf("db.js 里的别名太多了（%d 个，上限 %d）", len(c.Links), siteDBLinkMax)
	}
	for alias, target := range c.Links {
		if !jsIdentOK(alias) {
			return fmt.Errorf("db.js 的别名 %q 不是合法的变量名（字母、数字、下划线、$，不能以数字开头）", alias)
		}
		switch alias {
		case "db", "from", "module", "exports", "require",
			// db 对象自己的成员：同名会被方法挡住，写了也用不上（静默失效比报错更糟）
			"table", "query", "one", "exec", "try", "insert", "insertMany",
			"update", "delete", "begin", "tx", "use":
			return fmt.Errorf("db.js 的别名 %q 会和内置名字冲突，换一个", alias)
		}
		t := strings.ToLower(strings.TrimSpace(target))
		if !dbNameOK(t) {
			return fmt.Errorf("db.js 的别名 %s 指向了非法库名：%q", alias, target)
		}
		// 白名单只认 dbs 一处：别名不能绕开它，否则"这个站点能用哪些库"
		// 就有两个答案了。
		if !c.Allows(t) {
			return fmt.Errorf("db.js 的别名 %s 指向 %q，但 allowDbs 里没有它 —— 先把它加进 allowDbs", alias, target)
		}
	}
	return nil
}

// jsIdentOK 判断能不能当 JS 变量名（别名要写在配置顶层，必须是标识符）。
func jsIdentOK(s string) bool {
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

// SiteDBPath 返回站点根目录下的 db.js 路径。
func SiteDBPath(siteRoot string) string {
	return filepath.Join(siteRoot, SiteDBFile)
}

// siteDBCache 按文件路径 + mtime + size 缓存解析结果。
//
// dbForRequest 每个 HTTP 请求都会问一次库配置，每次都起一遍解释器太贵；
// 但直接改 db.js 又要马上生效，所以用文件时间戳做失效键 —— 手改文件下一次请求
// 就能读到，不用重启，也不用等谁点"保存"。
type siteDBCacheEntry struct {
	modTime time.Time
	size    int64
	cfg     SiteDBCfg
	err     error
}

var siteDBCache sync.Map

// LoadSiteDB 读取站点根目录下的 db.js。
//
// 文件不存在返回空配置（= 不限库），这是新站点和老目录的默认行为；
// 文件存在但写错了返回错误，调用方必须 fail-closed —— 配置写错却"放行所有库"
// 等于把白名单偷偷拆掉，比明确报错危险得多。
func LoadSiteDB(siteRoot string) (SiteDBCfg, error) {
	if strings.TrimSpace(siteRoot) == "" {
		return SiteDBCfg{}, nil
	}
	path := SiteDBPath(siteRoot)
	st, err := os.Stat(path)
	if os.IsNotExist(err) {
		siteDBCache.Delete(path)
		return SiteDBCfg{}, nil
	}
	if err != nil {
		return SiteDBCfg{}, fmt.Errorf("读 %s 失败：%w", SiteDBFile, err)
	}
	if st.IsDir() {
		return SiteDBCfg{}, fmt.Errorf("%s 是目录，应该是文件", SiteDBFile)
	}
	if v, ok := siteDBCache.Load(path); ok {
		e := v.(siteDBCacheEntry)
		if e.modTime.Equal(st.ModTime()) && e.size == st.Size() {
			return e.cfg, e.err
		}
	}

	b, err := os.ReadFile(path)
	if err != nil {
		return SiteDBCfg{}, fmt.Errorf("读 %s 失败：%w", SiteDBFile, err)
	}
	cfg, perr := parseSiteDB(path, string(b))
	siteDBCache.Store(path, siteDBCacheEntry{modTime: st.ModTime(), size: st.Size(), cfg: cfg, err: perr})
	return cfg, perr
}

// parseSiteDB 用项目自带的 JS 解释器执行 db.js，取 module.exports。
//
// 只给 module/exports、from 和（被禁用的）require，不注入 db / Request 这些脚本全局：
// 配置文件不该能查库，否则"配库"和"用库"就搅在一起了。
//
// 顶层可以写 db1 = from("shop") 登记别名（解释器为此开了 sloppy 赋值）：
// 这是**唯一**允许"未声明就赋值"的地方 —— 配置里没有作用域可言，
// 强迫写 let/const 反而让名字读不出来（脚本作用域里的变量跑完就没了）。
func parseSiteDB(path, src string) (SiteDBCfg, error) {
	in := gojs.NewInterp()
	in.SetTimeout(2 * time.Second) // 配置里写死循环不能把请求卡住
	in.SetSloppyAssign(true)
	in.Globals().Set("from", gojs.NewNative("from", func(args []gojs.Value) (gojs.Value, error) {
		if len(args) != 1 {
			return gojs.Null, fmt.Errorf("from(库名)：只接受一个库名，比如 from(\"shop\")")
		}
		s, ok := args[0].(gojs.String)
		if !ok {
			return gojs.Null, fmt.Errorf("from(库名) 的参数要是字符串：from(\"shop\")")
		}
		name := strings.ToLower(strings.TrimSpace(string(s)))
		if !dbNameOK(name) {
			return gojs.Null, fmt.Errorf("库名非法：%q（只能是小写字母、数字、下划线，且不能以数字开头）", string(s))
		}
		o := gojs.NewObject()
		o.Set(siteDBLinkKey, gojs.String(name))
		return o, nil
	}))

	v, err := in.RunSource(path, src+"\n;module.exports;")
	if err != nil {
		return SiteDBCfg{}, fmt.Errorf("db.js 执行失败：%w", err)
	}
	s, err := gojs.ToJSON(v)
	if err != nil {
		return SiteDBCfg{}, fmt.Errorf("db.js 的 module.exports 无法序列化：%w", err)
	}
	var cfg SiteDBCfg
	if err := json.Unmarshal([]byte(s), &cfg); err != nil {
		return SiteDBCfg{}, fmt.Errorf("db.js 要导出 { allowDbs: [...], defaultDB: \"...\" }：%w", err)
	}
	cfg.Links = collectSiteDBLinks(in)
	if err := cfg.Validate(); err != nil {
		return SiteDBCfg{}, err
	}
	return cfg, nil
}

// collectSiteDBLinks 从解释器的全局里把 db1 = from("shop") 这类登记捞出来。
//
// 只认带 from() 标记的对象：`db1 = "shop"` 这种手滑写成字符串的不算别名，
// 免得一个拼写错误变成"看似生效其实没连库"的配置。
func collectSiteDBLinks(in *gojs.Interp) map[string]string {
	g := in.Globals()
	out := map[string]string{}
	for _, k := range g.Keys() {
		if k == "from" || k == "module" || k == "exports" {
			continue
		}
		obj, ok := g.Get(k).(*gojs.Object)
		if !ok {
			continue
		}
		if name, ok := obj.Get(siteDBLinkKey).(gojs.String); ok {
			out[k] = string(name)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SaveSiteDB 把库配置写回 db.js（原子写 + 立即刷新缓存）。
func SaveSiteDB(siteRoot string, c SiteDBCfg) error {
	// "不限库"统一写成 ["*"]：空列表和通配行为一样，但文件里留个 [] 会让人
	// 以为"一个库都不让用"，而实际是全开 —— 显式写出来少一层误解。
	if c.All() {
		c.AllowDBs = []string{"*"}
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(siteRoot) == "" {
		return fmt.Errorf("站点根目录为空，写不了 db.js")
	}
	path := SiteDBPath(siteRoot)
	var b strings.Builder
	b.WriteString(siteDBMarker + "\n")
	b.WriteString("// allowDbs 填 [\"*\"] 或留空 = 所有库（默认）；列出来就只允许这些。\n")
	b.WriteString("// defaultDB 是没带 ?db= 时用的库，留空 = 全局默认库。\n")
	if len(c.Links) == 0 {
		// 没登记别名时留一段注释示例：这是唯一需要"看一眼才知道怎么写"的配置，
		// 写活了反而会坏 —— from("shop") 要那个库真的存在，否则 db.db1 一调就报错。
		b.WriteString("//\n")
		b.WriteString("// 一个脚本要同时用两个库时，按下面的格式登记（去掉行首的 // 即可）：\n")
		b.WriteString("//   db1 = from(\"shop\");\n")
		b.WriteString("//   db2 = from(\"blog\");\n")
		b.WriteString("// 脚本里就能用 db.db1 / db.db2 访问；目标库必须在 allowDbs 里。\n")
	} else {
		b.WriteString("// 别名：脚本里用 db.<别名> 访问指定的库（目标库必须在 allowDbs 里）。\n")
		aliases := make([]string, 0, len(c.Links))
		for a := range c.Links {
			aliases = append(aliases, a)
		}
		sort.Strings(aliases) // 固定顺序：同样的配置写出来字节一致，diff 才干净
		for _, a := range aliases {
			b.WriteString(a + " = from(" + strconv.Quote(c.Links[a]) + ");\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("module.exports = {\n")
	// defaultDB 只在真有值时写：留空（= 全局默认库）是绝大多数站点的状态，
	// 每次都写一个 defaultDB: "" 只会让人问"这行是干嘛的、能不能删"。
	lines := []string{"  allowDbs: " + jsStringArray(c.AllowDBs)}
	if db := strings.TrimSpace(c.DefaultDB); db != "" {
		lines = append(lines, "  defaultDB: "+strconv.Quote(db))
	}
	b.WriteString(strings.Join(lines, ",\n") + "\n};\n")
	// 迁移时站点目录可能还没建（配置先于目录存在），顺手建好。
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("建 %s 的目录失败：%w", SiteDBFile, err)
	}
	if err := writeFileAtomic(path, []byte(b.String())); err != nil {
		return fmt.Errorf("写 %s 失败：%w", SiteDBFile, err)
	}
	if st, err := os.Stat(path); err == nil {
		siteDBCache.Store(path, siteDBCacheEntry{modTime: st.ModTime(), size: st.Size(), cfg: c})
	}
	return nil
}

func jsStringArray(xs []string) string {
	if len(xs) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(xs))
	for _, x := range xs {
		parts = append(parts, strconv.Quote(x))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// writeFileAtomic 和 store.go 的 writeAtomic 同一套语义（tmp + fsync + rename），
// 只是目标是任意文件而不是整份 Config。
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// MigrateSiteDBs 把老 config.json 里的 dbs/defaultDB 迁到各站点的 db.js，
// 并从 sites 里清掉这两个字段。返回是否动过字段（调用方据此决定是否写回 config.json）。
//
// 已经在的 db.js 一律不动 —— 用户手改过的配置比全局配置更权威。
// 老字段写不进 db.js（比如库名非法、defaultDB 不在列表里）时直接报错：
// 静默丢掉限制等于把白名单拆了，不如让用户先修好配置。
func MigrateSiteDBs(dataDir string, sites []Site) (bool, error) {
	changed := false
	for i := range sites {
		s := &sites[i]
		legacy := SiteDBCfg{AllowDBs: s.DBs, DefaultDB: s.DefaultDB}
		hadLegacy := len(s.DBs) > 0 || strings.TrimSpace(s.DefaultDB) != ""

		if _, err := os.Stat(SiteDBPath(s.Root(dataDir))); err == nil {
			// db.js 已存在：以它为准，只把老字段从内存/文件里清掉。
			if hadLegacy {
				changed = true
			}
		} else if hadLegacy {
			// ["*"] 是老 Normalize 补的默认，写成空列表（语义相同、更干净）。
			if legacy.All() && len(legacy.AllowDBs) > 0 {
				legacy.AllowDBs = nil
			}
			if err := SaveSiteDB(s.Root(dataDir), legacy); err != nil {
				return changed, fmt.Errorf("迁移站点 %s 的库配置：%w", s.Name, err)
			}
			changed = true
		}
		s.DBs = nil
		s.DefaultDB = ""
	}
	return changed, nil
}

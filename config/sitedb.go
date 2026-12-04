package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	DBs       []string `json:"dbs"`
	DefaultDB string   `json:"defaultDB"`
}

// Allows 判断这个站点能不能访问某个库（大小写不敏感）。
// 空列表等价于 ["*"]：没配就是不限，和老行为的 len(DBs)==0 一致。
func (c SiteDBCfg) Allows(name string) bool {
	if len(c.DBs) == 0 {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(name))
	for _, d := range c.DBs {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "*" || d == low {
			return true
		}
	}
	return false
}

// All 表示不限库。
func (c SiteDBCfg) All() bool {
	if len(c.DBs) == 0 {
		return true
	}
	for _, d := range c.DBs {
		if strings.TrimSpace(d) == "*" {
			return true
		}
	}
	return false
}

// Validate 校验 db.js 导出的内容。错误文本都带 "db.js"，方便用户直接定位文件。
func (c SiteDBCfg) Validate() error {
	for _, d := range c.DBs {
		s := strings.ToLower(strings.TrimSpace(d))
		if s == "" {
			return fmt.Errorf("db.js 的 dbs 里有空库名")
		}
		if s == "*" {
			continue
		}
		if !dbNameOK(s) {
			return fmt.Errorf("db.js 的 dbs 里有非法库名：%q", d)
		}
	}
	if def := strings.TrimSpace(c.DefaultDB); def != "" {
		if !dbNameOK(def) {
			return fmt.Errorf("db.js 的 defaultDB 非法：%q", c.DefaultDB)
		}
		if !c.Allows(def) {
			return fmt.Errorf("db.js 的 defaultDB %q 不在 dbs 允许列表里", c.DefaultDB)
		}
	}
	return nil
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
// 只给 module/exports（以及被禁用的 require），不注入 db / Request 这些脚本全局：
// 配置文件不该能查库，否则"配库"和"用库"就搅在一起了。
func parseSiteDB(path, src string) (SiteDBCfg, error) {
	in := gojs.NewInterp()
	in.SetTimeout(2 * time.Second) // 配置里写死循环不能把请求卡住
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
		return SiteDBCfg{}, fmt.Errorf("db.js 要导出 { dbs: [...], defaultDB: \"...\" }：%w", err)
	}
	if err := cfg.Validate(); err != nil {
		return SiteDBCfg{}, err
	}
	return cfg, nil
}

// SaveSiteDB 把库配置写回 db.js（原子写 + 立即刷新缓存）。
func SaveSiteDB(siteRoot string, c SiteDBCfg) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(siteRoot) == "" {
		return fmt.Errorf("站点根目录为空，写不了 db.js")
	}
	path := SiteDBPath(siteRoot)
	var b strings.Builder
	b.WriteString(siteDBMarker + "\n")
	b.WriteString("// dbs 留空或填 [\"*\"] 表示所有库；defaultDB 是没带 ?db= 时用的库。\n")
	b.WriteString("module.exports = {\n")
	b.WriteString("  dbs: " + jsStringArray(c.DBs) + ",\n")
	b.WriteString("  defaultDB: " + strconv.Quote(c.DefaultDB) + "\n")
	b.WriteString("};\n")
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
		legacy := SiteDBCfg{DBs: s.DBs, DefaultDB: s.DefaultDB}
		hadLegacy := len(s.DBs) > 0 || strings.TrimSpace(s.DefaultDB) != ""

		if _, err := os.Stat(SiteDBPath(s.Root(dataDir))); err == nil {
			// db.js 已存在：以它为准，只把老字段从内存/文件里清掉。
			if hadLegacy {
				changed = true
			}
		} else if hadLegacy {
			// ["*"] 是老 Normalize 补的默认，写成空列表（语义相同、更干净）。
			if legacy.All() && len(legacy.DBs) > 0 {
				legacy.DBs = nil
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

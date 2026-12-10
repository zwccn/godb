package web

import (
	"log"

	"godb/config"
	"godb/db"
	"godb/gojs"
)

// DTSTables 把库里的表结构翻成声明生成器要的形状。
//
// 只挑"这一行长什么样"需要的东西：列名、类型、是否可空、是否主键。
// 外键、索引、行数都与类型无关，带进去只会让生成器变复杂。
func DTSTables(d *db.DB) []gojs.TableDecl {
	if d == nil {
		return nil
	}
	infos := d.Tables()
	out := make([]gojs.TableDecl, 0, len(infos))
	for _, t := range infos {
		td := gojs.TableDecl{Name: t.Name, Comment: t.Comment}
		for _, c := range t.Columns {
			td.Columns = append(td.Columns, gojs.ColumnDecl{
				Name:    c.Name,
				PGType:  c.Type,
				NotNull: c.NotNull,
				Comment: c.Comment,
				Primary: c.PrimaryKey,
			})
		}
		out = append(out, td)
	}
	return out
}

// RefreshDTS 按当前库重写 web/gojs.d.ts 里的表结构段。
//
// 什么时候调：启动后一次；控制台读表结构（/api/schema）时再校验一次 ——
// 后者覆盖"刚建了表就切去编辑器"这条最常见的路径，不必重启。
//
// 失败不报给用户：类型声明只是编辑器的辅助，写不出来不该挡住任何业务。
func (s *Server) RefreshDTS() {
	dr := s.dataRoot()
	if dr == "" {
		return
	}
	root := gojs.SiteRoot(dr, s.mainSiteName())

	// 收集所有库的表结构，让 use("库") / db.<别名> 在编辑器里也有行类型。
	// 单库实例（s.DBs == nil）退回老的单库生成，行为完全不变。
	if s.DBs == nil {
		changed, err := gojs.WriteDTSWithSchema(root, DTSTables(s.DB))
		if err != nil {
			log.Printf("注意: 刷新 gojs.d.ts 失败（编辑器补全会用旧表结构）: %v", err)
			return
		}
		if changed {
			log.Printf("已刷新 gojs.d.ts（%d 张表）", len(s.DB.Tables()))
		}
		return
	}

	// 别名来自主站点 db.js：别名 → 库名，反查成 库名 → 别名列表。
	aliasesOf := map[string][]string{}
	if dbc, err := config.LoadSiteDB(root); err == nil {
		for alias, target := range dbc.Links {
			aliasesOf[target] = append(aliasesOf[target], alias)
		}
	}

	schemas := make([]gojs.DBSchema, 0, len(s.DBs.Names()))
	for _, name := range s.DBs.Names() {
		d, err := s.DBs.Get(name)
		if err != nil || d == nil {
			continue
		}
		schemas = append(schemas, gojs.DBSchema{
			Name:    name,
			Tables:  DTSTables(d),
			Aliases: aliasesOf[name],
		})
	}
	defaultName := ""
	if s.DB != nil {
		defaultName = s.DB.Name
	}

	changed, err := gojs.WriteDTSAll(root, schemas, defaultName)
	if err != nil {
		log.Printf("注意: 刷新 gojs.d.ts 失败（编辑器补全会用旧表结构）: %v", err)
		return
	}
	if changed {
		log.Printf("已刷新 gojs.d.ts（%d 个库）", len(schemas))
	}
}

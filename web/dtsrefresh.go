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

	// v5 起控制台独占一个专用站点（console），default 只是普通网站站点。
	// 类型声明必须写进**每个**站点目录：用户是在自己的站点里写脚本，
	// 只写主站会让 default 的编辑器拿到空 d.ts、补全失效。这里拿所有配置
	// 站点的根（新站点还没建目录也无妨，WriteDTS 会按需创建）。
	var roots []string
	if s.Config != nil {
		for _, st := range s.Config.Get().Sites {
			roots = append(roots, st.Root(dr))
		}
	}
	if len(roots) == 0 {
		// 没归一化过配置的老路径（测试里手搓的 Server）：退回主站点。
		roots = []string{gojs.SiteRoot(dr, s.mainSiteName())}
	}

	changedAny := false
	// 收集所有库的表结构，让 use("库") / db.<别名> 在编辑器里也有行类型。
	// 单库实例（s.DBs == nil）退回老的单库生成，行为完全不变。
	if s.DBs == nil {
		tables := DTSTables(s.DB)
		for _, root := range roots {
			changed, err := gojs.WriteDTSWithSchema(root, tables)
			if err != nil {
				log.Printf("注意: 刷新 gojs.d.ts 失败（编辑器补全会用旧表结构）: %v", err)
				continue
			}
			changedAny = changedAny || changed
		}
		if changedAny && s.DB != nil {
			log.Printf("已刷新 gojs.d.ts（%d 张表）", len(s.DB.Tables()))
		}
		return
	}

	defaultName := ""
	if s.DB != nil {
		defaultName = s.DB.Name
	}
	// 别名来自各站点自己的 db.js：别名 → 库名，反查成 库名 → 别名列表。
	// 每个站点的别名可能不同，所以逐站点算 schemas。
	for _, root := range roots {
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

		changed, err := gojs.WriteDTSAll(root, schemas, defaultName)
		if err != nil {
			log.Printf("注意: 刷新 gojs.d.ts 失败（编辑器补全会用旧表结构）: %v", err)
			continue
		}
		changedAny = changedAny || changed
	}
	if changedAny {
		log.Printf("已刷新 gojs.d.ts（%d 个库）", len(s.DBs.Names()))
	}
}

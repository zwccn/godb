package web

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"godb/db"
	"godb/gojs"
)

// db.ensure —— 模型即表。
//
// 脚本里写一份"表名 → 列定义"的对象，ensure 把它和库里的实际结构比对，
// 产出一份可预览的变更计划；apply:true 才真正执行。
//
//	db.ensure({
//	    user: { name: {type: text, required: true}, age: {type: int} }
//	});                              // 只预览，返回 plan
//	db.ensure(models, {apply: true});   // 执行
//
// 设计取舍（改动前务必读）：
//   - 默认"只管声明的东西"：建表、加列、改类型。库里别的表不碰，声明里没有的列/表也不删。
//     因为 db.ensure({user:...}) 是一次单表调用，若按整库全量对齐，一次调用就会删光其他表。
//   - sync:true 才做删列/删表，且只删"声明过的表"里多出来的列 + 声明里没提到的表。
//   - 主键 / UNIQUE / CHECK 变了不自动做（引擎 ALTER 不支持补加）：报一条 blocked，
//     附手工重建 DDL，让人确认数据迁移后再动手。
//   - 类型名贴引擎现有名字：int/text/varchar(64)/... 带括号的写字符串 "varchar(64)"。
//   - dryRun（默认）绝不写库；只有 apply:true 才执行，且逐条执行、出错即停。

// ensureColumn 是脚本里一列的声明，解析后的内部形态。
type ensureColumn struct {
	Name     string
	TypeName string // 引擎类型名，可能带参数，如 varchar(64)
	Primary  bool
	NotNull  bool
	Serial   bool // 类型是 serial/bigserial：主键自增的写法
}

// ensureTable 是一张表的声明。
type ensureTable struct {
	Name    string
	Columns []ensureColumn // 保持脚本里的声明顺序
}

// ensureAction 是计划里的一条动作，回给脚本看（kind/table/sql）。
type ensureAction struct {
	Kind    string `json:"kind"`
	Table   string `json:"table"`
	Column  string `json:"column,omitempty"`
	SQL     string `json:"sql"`
	Message string `json:"message,omitempty"`
}

// ensurePlan 是一次 ensure 的结果。
type ensurePlan struct {
	Database string          `json:"database"`
	Applied  bool            `json:"applied"`
	Actions  []ensureAction  `json:"actions"`
	Blocked  []ensureAction  `json:"blocked,omitempty"`
}

// 安全的类型名：字母数字下划线 + 可选的一对括号参数（varchar(64)/numeric(10,2)）。
// 参数只允许数字和逗号，杜绝把任意 SQL 塞进类型位。
var reEnsureType = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\(\d+(,\d+)?\))?$`)

// parseEnsureModels 把脚本传进来的 gojs 对象解析成表声明。
//
// 入参形状：{ 表名: { 列名: {type: "text", primary: true, required: true}, ... }, ... }
// 类型值既支持字符串（"varchar(64)"），也支持脚本里的类型常量裸写（text/int —— 它们在
// 解释器里就是字符串值），因此这里只认字符串一种 Kind。
func parseEnsureModels(v gojs.Value) ([]ensureTable, error) {
	obj, ok := v.(*gojs.Object)
	if !ok || obj == nil {
		return nil, fmt.Errorf("db.ensure 需要一个对象：{ 表名: { 列名: {type:...} } }")
	}
	names := obj.Keys()
	if len(names) == 0 {
		return nil, fmt.Errorf("db.ensure 的对象是空的，至少要声明一张表")
	}
	sort.Strings(names) // 稳定的执行顺序，便于预览对比和测试

	tables := make([]ensureTable, 0, len(names))
	for _, tname := range names {
		tn := strings.ToLower(strings.TrimSpace(tname))
		if !reEnsureIdent.MatchString(tn) {
			return nil, fmt.Errorf("表名 %q 不合法（只用字母、数字、下划线，且不以数字开头）", tname)
		}
		tv, _ := obj.Get(tname).(*gojs.Object)
		if tv == nil {
			return nil, fmt.Errorf("表 %s 的声明必须是对象：{ 列名: {type:...} }", tname)
		}
		cols := tv.Keys()
		if len(cols) == 0 {
			return nil, fmt.Errorf("表 %s 没有任何列，至少声明一列", tname)
		}
		sort.Strings(cols)

		t := ensureTable{Name: tn}
		seen := map[string]bool{}
		for _, cname := range cols {
			cn := strings.ToLower(strings.TrimSpace(cname))
			if !reEnsureIdent.MatchString(cn) {
				return nil, fmt.Errorf("表 %s 的列名 %q 不合法", tname, cname)
			}
			if seen[cn] {
				return nil, fmt.Errorf("表 %s 里列名 %s 重复（大小写不敏感）", tname, cn)
			}
			seen[cn] = true

			cv, _ := tv.Get(cname).(*gojs.Object)
			if cv == nil {
				return nil, fmt.Errorf("表 %s 的列 %s 声明必须是对象：{type: ...}", tname, cn)
			}
			tvType := cv.Get("type")
			if tvType.Kind() != gojs.KindString || strings.TrimSpace(tvType.String()) == "" {
				return nil, fmt.Errorf("表 %s 的列 %s 缺少 type（类型名，如 text / int / \"varchar(64)\"）", tname, cn)
			}
			typeName := strings.ToLower(strings.TrimSpace(tvType.String()))
			if !reEnsureType.MatchString(typeName) {
				return nil, fmt.Errorf("表 %s 的列 %s 的类型 %q 不合法（示例：text、int、varchar(64)）", tname, cn, typeName)
			}
			col := ensureColumn{
				Name:     cn,
				TypeName: typeName,
				Primary:  boolField(cv, "primary"),
				NotNull:  boolField(cv, "required"),
				Serial:   typeName == "serial" || typeName == "bigserial",
			}
			if col.Primary {
				col.NotNull = true
			}
			if col.Serial && !col.Primary {
				return nil, fmt.Errorf("表 %s 的列 %s 是 serial 但没标 primary（自增键请写 {type: serial, primary: true}）", tname, cn)
			}
			t.Columns = append(t.Columns, col)
		}
		// 自增键必须是主键，且一张表最多一个主键列。
		primaries := 0
		for _, c := range t.Columns {
			if c.Primary {
				primaries++
			}
		}
		if primaries > 1 {
			return nil, fmt.Errorf("表 %s 有多个 primary 列，目前只支持单列主键", tname)
		}
		tables = append(tables, t)
	}
	return tables, nil
}

var reEnsureIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func boolField(o *gojs.Object, key string) bool {
	v := o.Get(key)
	return v.Kind() == gojs.KindBool && v.Truthy()
}

// ensureSQLIdent 把标识符安全地带引号。表名/列名都过了 reEnsureIdent，
// 这里仍统一加双引号，避免和保留字撞名（如 "user"、"order"）。
func ensureSQLIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// ensureColumnSQL 生成一列在 CREATE TABLE / ADD COLUMN 里的定义。
func ensureColumnSQL(c ensureColumn) string {
	typ := c.TypeName
	if c.Serial {
		// serial 是"自增整数主键"的语法糖，引擎认 serial 这个名字。
		typ = c.TypeName
	}
	s := ensureSQLIdent(c.Name) + " " + typ
	if c.Primary {
		s += " PRIMARY KEY"
	}
	if c.NotNull && !c.Primary {
		s += " NOT NULL"
	}
	return s
}

// ensureDiff 比对声明与库里现状，产出动作。
//
// opts.sync=false（默认）：只建表 + 加列 + 改类型；不删列、不删表。
// opts.sync=true：额外删"已声明表"里多出来的列，并删掉库里不在声明中的表。
func ensureDiff(declared []ensureTable, live []db.TableInfo, opts ensureOptions) ensurePlan {
	plan := ensurePlan{Actions: []ensureAction{}, Blocked: []ensureAction{}}
	liveByName := map[string]db.TableInfo{}
	for _, t := range live {
		liveByName[strings.ToLower(t.Name)] = t
	}
	declByName := map[string]ensureTable{}
	for _, t := range declared {
		declByName[t.Name] = t
	}

	// 1) 声明里的表：新建或比对列。
	for _, want := range declared {
		cur, exists := liveByName[want.Name]
		if !exists {
			cols := make([]string, 0, len(want.Columns))
			for _, c := range want.Columns {
				cols = append(cols, ensureColumnSQL(c))
			}
			plan.Actions = append(plan.Actions, ensureAction{
				Kind:  "create_table",
				Table: want.Name,
				SQL:   "CREATE TABLE " + ensureSQLIdent(want.Name) + " (" + strings.Join(cols, ", ") + ")",
			})
			continue
		}

		curCols := map[string]db.ColumnInfo{}
		for _, c := range cur.Columns {
			curCols[strings.ToLower(c.Name)] = c
		}

		for _, c := range want.Columns {
			have, ok := curCols[c.Name]
			if !ok {
				plan.Actions = append(plan.Actions, ensureAction{
					Kind:   "add_column",
					Table:  want.Name,
					Column: c.Name,
					SQL:    "ALTER TABLE " + ensureSQLIdent(want.Name) + " ADD COLUMN " + ensureColumnSQL(c),
				})
				continue
			}
			// 主键变化 / serial 变化：引擎不能 ALTER，给重建 SQL 让人手工迁移。
			if have.PrimaryKey != c.Primary || have.Serial != c.Serial {
				plan.Blocked = append(plan.Blocked, ensureAction{
					Kind:    "blocked_pk",
					Table:   want.Name,
					Column:  c.Name,
					Message: fmt.Sprintf("列 %s 的主键/自增属性与声明不一致（引擎不支持 ALTER 修改），请按重建 SQL 手工迁移数据后再 ensure", c.Name),
					SQL:     ensureRebuildSQL(want),
				})
				continue
			}
			// 类型变化：允许 ALTER COLUMN TYPE（serial 已在上面挡掉）。
			if !c.Serial && !ensureTypeEqual(have.Type, c.TypeName) {
				plan.Actions = append(plan.Actions, ensureAction{
					Kind:   "alter_type",
					Table:  want.Name,
					Column: c.Name,
					SQL:    "ALTER TABLE " + ensureSQLIdent(want.Name) + " ALTER COLUMN " + ensureSQLIdent(c.Name) + " TYPE " + c.TypeName,
				})
			}
		}

		// 删列只针对"已声明的表"，且仅 sync:true。
		if opts.Sync {
			for name := range curCols {
				found := false
				for _, c := range want.Columns {
					if c.Name == name {
						found = true
						break
					}
				}
				if !found {
					plan.Actions = append(plan.Actions, ensureAction{
						Kind:   "drop_column",
						Table:  want.Name,
						Column: name,
						SQL:    "ALTER TABLE " + ensureSQLIdent(want.Name) + " DROP COLUMN " + ensureSQLIdent(name),
					})
				}
			}
		}
	}

	// 2) 库里多出来的表：只有 sync:true 才删。
	if opts.Sync {
		names := make([]string, 0, len(liveByName))
		for n := range liveByName {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if _, ok := declByName[n]; !ok {
				plan.Actions = append(plan.Actions, ensureAction{
					Kind:  "drop_table",
					Table: n,
					SQL:   "DROP TABLE " + ensureSQLIdent(n),
				})
			}
		}
	}

	// 稳定的动作顺序：建表 → 加列 → 改类型 → 删列 → 删表。
	order := map[string]int{
		"create_table": 0, "add_column": 1, "alter_type": 2, "drop_column": 3, "drop_table": 4,
	}
	sort.SliceStable(plan.Actions, func(i, j int) bool {
		oi, oj := order[plan.Actions[i].Kind], order[plan.Actions[j].Kind]
		if oi != oj {
			return oi < oj
		}
		if plan.Actions[i].Table != plan.Actions[j].Table {
			return plan.Actions[i].Table < plan.Actions[j].Table
		}
		return plan.Actions[i].Column < plan.Actions[j].Column
	})
	return plan
}

// ensureTypeEqual 比较类型名是否一致。引擎会把 int 归一成 integer、
// varchar 归一成 character varying 等，这里做一层常见的等价映射，避免
// 每次 ensure 都误报"类型变了"。
func ensureTypeEqual(live, want string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		// 去掉参数只比基类：varchar(64) 与 character varying(64) 视为同类，
		// 长度变化仍会落到"基类相同"而漏掉——这是有意的保守：不轻易 ALTER 类型。
		if i := strings.IndexByte(s, '('); i >= 0 {
			s = strings.TrimSpace(s[:i])
		}
		switch s {
		case "int", "int4", "integer":
			return "int"
		case "int8", "bigint":
			return "bigint"
		case "int2", "smallint":
			return "smallint"
		case "bool", "boolean":
			return "bool"
		case "float8", "double precision":
			return "float8"
		case "float4", "real":
			return "float4"
		case "varchar", "character varying":
			return "varchar"
		case "char", "character", "bpchar":
			return "char"
		case "decimal":
			return "numeric"
		}
		return s
	}
	return norm(live) == norm(want)
}

// ensureRebuildSQL 给一张表生成"删了重建"的 SQL（含注释提示），供 blocked 时手工执行。
func ensureRebuildSQL(t ensureTable) string {
	cols := make([]string, 0, len(t.Columns))
	for _, c := range t.Columns {
		cols = append(cols, ensureColumnSQL(c))
	}
	return "-- 先备份数据，再执行；执行后需自行把数据导回：\n" +
		"DROP TABLE " + ensureSQLIdent(t.Name) + ";\n" +
		"CREATE TABLE " + ensureSQLIdent(t.Name) + " (" + strings.Join(cols, ", ") + ");"
}

// ensureTypeConstants 是注入到脚本全局的类型名常量，让 {type: text} 可以不加引号。
// 只包含"无参数"的常用类型；varchar(64)/numeric(10,2) 这类带参数的写字符串。
var ensureTypeConstants = []string{
	"int", "integer", "bigint", "smallint", "serial", "bigserial",
	"text", "bool", "boolean", "real", "double", "numeric", "decimal",
	"timestamp", "date", "time", "uuid", "json", "jsonb", "bytea",
}

// ensureOptions 是 db.ensure 的第二个参数。
type ensureOptions struct {
	Apply bool
	Sync  bool
}

// parseEnsureOptions 解析可选的第二参。不传=只预览且不删；传对象则读 apply/sync。
func parseEnsureOptions(v gojs.Value) (ensureOptions, error) {
	var o ensureOptions
	if v == nil || v.Kind() == gojs.KindNull {
		return o, nil
	}
	obj, ok := v.(*gojs.Object)
	if !ok {
		return o, fmt.Errorf("db.ensure 的第二个参数必须是对象：{apply:true, sync:true}")
	}
	o.Apply = boolField(obj, "apply")
	o.Sync = boolField(obj, "sync")
	return o, nil
}

// runEnsure 是挂到 db 句柄上的实现：解析 → 比对 → （可选）执行。
func (s *Server) runEnsure(d *db.DB, execSQL func(string) error, args []gojs.Value) (gojs.Value, error) {
	if len(args) == 0 {
		return gojs.Null, fmt.Errorf("db.ensure 需要一张表的声明对象")
	}
	tables, err := parseEnsureModels(args[0])
	if err != nil {
		return gojs.Null, err
	}
	var opts ensureOptions
	if len(args) >= 2 {
		opts, err = parseEnsureOptions(args[1])
		if err != nil {
			return gojs.Null, err
		}
	}
	plan := ensureDiff(tables, d.Tables(), opts)

	// 有阻断项时一律不执行：否则一部分 ALTER 落地、主键却没改，库停在中间态，
	// 比不执行更难收拾。让人先按 blocked 里的重建 SQL 处理完再 ensure。
	if opts.Apply && len(plan.Blocked) > 0 {
		return gojsValueFromPlan(plan), fmt.Errorf("db.ensure 有 %d 项需要手工处理（见 blocked 里的重建 SQL），本次未执行任何变更", len(plan.Blocked))
	}

	if opts.Apply {
		for _, a := range plan.Actions {
			if err := execSQL(a.SQL); err != nil {
				return gojs.Null, fmt.Errorf("执行 %s 失败：%w", a.SQL, err)
			}
		}
		plan.Applied = true
	}
	return gojsValueFromPlan(plan), nil
}

// gojsValueFromPlan 把计划转成脚本能读的对象（数组用 gojs.Array）。
func gojsValueFromPlan(p ensurePlan) *gojs.Object {
	o := gojs.NewObject()
	o.Set("database", gojs.String(p.Database))
	o.Set("applied", gojs.Bool(p.Applied))
	arr := gojs.NewArray()
	for _, a := range p.Actions {
		arr.Push(actionObject(a))
	}
	o.Set("actions", arr)
	barr := gojs.NewArray()
	for _, a := range p.Blocked {
		barr.Push(actionObject(a))
	}
	o.Set("blocked", barr)
	// plan.length 这一层很常用，给个直接读法，省得每次都 .actions.length。
	o.Set("count", gojs.Number(len(p.Actions)))
	return o
}

func actionObject(a ensureAction) *gojs.Object {
	o := gojs.NewObject()
	o.Set("kind", gojs.String(a.Kind))
	o.Set("table", gojs.String(a.Table))
	o.Set("column", gojs.String(a.Column))
	o.Set("sql", gojs.String(a.SQL))
	o.Set("message", gojs.String(a.Message))
	return o
}

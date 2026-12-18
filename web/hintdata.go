package web

// 编辑器补全用的「内置名字表」。
//
// 为什么放在 Go 侧、随 /api/jsapp/file 一起下发，而不是写在前端 js 里：
// 这张表必须和宿主真正注入的东西一致。放在前端就等于在 JS 里再抄一遍
// gojs.d.ts，两边迟早会漂（改了 `Response.File` 却忘了改补全，补全里就
// 多出一个不存在的名字 —— 比没有补全更坏）。放这里至少只有一处要改，
// 而且有 hintdata_test.go 拿源码里的 obj.Set(...) 比对。
//
// 注意：这里**只列真的实现了的**，和 dts.go 的原则一致。

// hintMember 是对象上的一个成员。
type hintMember struct {
	Name string `json:"name"`
	// Sig 是简短签名，补全时显示在名字右边（没有就不显示）
	Sig string `json:"sig,omitempty"`
	// Type 是这个成员的值类型（"string" / "number" / "object"）。
	// 前端拿它做一层链式推导：Request.Path. 之后能点什么，取决于 Path 是 string。
	// 留空表示"不知道"，前端就不给第二段补全 —— 宁缺勿错。
	Type string `json:"type,omitempty"`
}

// hintGlobal 是全局对象/函数。
type hintGlobal struct {
	Name    string       `json:"name"`
	Kind    string       `json:"kind"` // "object" | "fn" | "value"
	Sig     string       `json:"sig,omitempty"`
	Members []hintMember `json:"members,omitempty"`
}

// jsHintQueryMembers 是链式构造器的方法表，用在 `db.table.表名.` 和
// `db.from("表名").` 之后。和上面那些全局一样，只列真的 obj.Set 过的方法；
// 多列一个会让人照着写出不存在的调用。
//
// 为什么不复用 GojsQuery 的 dts：那份是给 TypeScript 的完整签名（带泛型），
// 这里要的是"插入后用户接着写"的短签名（如 where(cond, ...params)），
// 两边用途不同，靠 hintdata_test 拿 jsapp_query.go 的源码双向比对防漂。
var jsHintQueryMembers = []hintMember{
	{Name: "select", Sig: "(...cols) / (e => ({...}))"},
	{Name: "where", Sig: "(cond, ...params)"},
	{Name: "orWhere", Sig: "(cond, ...params)"},
	{Name: "groupBy", Sig: "(col / e => e.col)"},
	{Name: "having", Sig: "(cond, ...params) · 分组后过滤"},
	{Name: "sum", Sig: "(col, as)"},
	{Name: "avg", Sig: "(col, as)"},
	{Name: "min", Sig: "(col, as)"},
	{Name: "max", Sig: "(col, as)"},
	{Name: "orderBy", Sig: "(col, dir?)"},
	{Name: "limit", Sig: "(n)"},
	{Name: "offset", Sig: "(n)"},
	{Name: "all", Sig: "() → 行[]"},
	{Name: "one", Sig: "() → 行 | null"},
	{Name: "count", Sig: "() → 数字 / (\"n\") → 聚合列"},
	{Name: "exists", Sig: "() → 布尔"},
	{Name: "page", Sig: "(page?, size?)"},
	{Name: "update", Sig: "(values) → 影响行数"},
	{Name: "delete", Sig: "() → 影响行数"},
	{Name: "sql", Sig: "() → 调试用 SQL"},
	// 两表专用：只在 leftJoin 之后才有意义，但列出来无妨 —— 前端不猜，
	// 用户写错时宿主会给明确报错（「只用于两表」）。
	{Name: "leftJoin", Sig: "((a, b) => 条件)"},
	{Name: "toList", Sig: "() → [{表: 行}]"},
}

var jsHintGlobals = []hintGlobal{
	{
		Name: "db", Kind: "object",
		Members: []hintMember{
			{Name: "name", Sig: "当前库名", Type: "string"},
			{Name: "dbs", Sig: "库名枚举 · db.dbs.blog", Type: "object"},
			{Name: "use", Sig: "(库名) → db", Type: "object"},
			{Name: "query", Sig: "(sql, ...params)"},
			{Name: "one", Sig: "(sql, ...params)"},
			{Name: "exec", Sig: "(sql, ...params)"},
			{Name: "ensure", Sig: "(model, {apply,sync}) · 模型即表"},
			{Name: "try", Sig: "(sql, ...params)"},
			{Name: "insert", Sig: "(table, row)"},
			{Name: "insertMany", Sig: "(table, rows)"},
			{Name: "update", Sig: "(table, values, cond)"},
			{Name: "delete", Sig: "(table, cond)"},
			{Name: "from", Sig: "(table)"},
			{Name: "table", Sig: "表名直接当属性"},
			{Name: "begin", Sig: "()"},
			{Name: "tx", Sig: "(fn)"},
		},
	},
	{
		// 事务句柄（db.begin() 的返回值）和 db 只差"在不在事务里"，
		// 这里列出来是为了 tx. 之后也有补全 —— 变量名不可知，按"任何
		// 名字后跟点"时都参与候选会太吵，所以只在前端按名字猜（tx/t）。
		Name: "tx", Kind: "object",
		Members: []hintMember{
			{Name: "query", Sig: "(sql, ...params)"},
			{Name: "one", Sig: "(sql, ...params)"},
			{Name: "exec", Sig: "(sql, ...params)"},
			{Name: "try", Sig: "(sql, ...params)"},
			{Name: "insert", Sig: "(table, row)"},
			{Name: "insertMany", Sig: "(table, rows)"},
			{Name: "update", Sig: "(table, values, cond)"},
			{Name: "delete", Sig: "(table, cond)"},
			{Name: "from", Sig: "(table)"},
			{Name: "commit", Sig: "()"},
			{Name: "rollback", Sig: "()"},
		},
	},
	{
		Name: "Response", Kind: "object",
		Members: []hintMember{
			{Name: "Json", Sig: "(v)"},
			{Name: "Text", Sig: "(s)"},
			{Name: "Ok", Sig: "(v)"},
			{Name: "Fail", Sig: "(code, msg)"},
			{Name: "Status", Sig: "(code)"},
			{Name: "Header", Sig: "(k, v)"},
			{Name: "Write", Sig: "(s)"},
			{Name: "File", Sig: "(path, opts)"},
			{Name: "End", Sig: "()"},
			{Name: "Cors", Sig: "(...origins)"},
		},
	},
	{
		Name: "Request", Kind: "object",
		Members: []hintMember{
			{Name: "Method", Type: "string"},
			{Name: "Path", Type: "string"},
			{Name: "Query"},
			{Name: "Headers"},
			{Name: "Cookies"},
			{Name: "Cookie", Sig: "(name)"},
			{Name: "Form"},
			{Name: "Params"},
			{Name: "Body", Type: "string"},
			{Name: "BodyJSON", Sig: "()"},
			{Name: "Int", Sig: "(name, def)"},
			{Name: "Cookie", Sig: "(name)"},
			{Name: "Form", Sig: ""},
			{Name: "File", Sig: "(name)"},
			{Name: "Files", Sig: ""},
			{Name: "FilesOf", Sig: "(name) → 文件[]"},
		},
	},
	{
		Name: "console", Kind: "object",
		Members: []hintMember{
			{Name: "log", Sig: "(...args)"},
			{Name: "warn", Sig: "(...args)"},
			{Name: "error", Sig: "(...args)"},
		},
	},
	{
		Name: "Math", Kind: "object",
		Members: []hintMember{
			{Name: "round", Sig: "(x)"},
			{Name: "floor", Sig: "(x)"},
			{Name: "ceil", Sig: "(x)"},
			{Name: "abs", Sig: "(x)"},
			{Name: "max", Sig: "(...xs)"},
			{Name: "min", Sig: "(...xs)"},
			{Name: "random", Sig: "()"},
		},
	},
	{
		Name: "JSON", Kind: "object",
		Members: []hintMember{
			{Name: "stringify", Sig: "(v, null, space) · space=数字/缩进串"},
			{Name: "parse", Sig: "(s)"},
		},
	},
	{
		Name: "Crypto", Kind: "object",
		Members: []hintMember{
			{Name: "md5", Sig: "(s) → hex"},
			{Name: "sha1", Sig: "(s) → hex"},
			{Name: "sha256", Sig: "(s) → hex"},
			{Name: "sha512", Sig: "(s) → hex"},
			{Name: "hmacSha256", Sig: "(key, msg) → hex"},
			{Name: "base64Encode", Sig: "(s)"},
			{Name: "base64Decode", Sig: "(s) → 字符串 | null"},
			{Name: "base64UrlEncode", Sig: "(s)"},
			{Name: "base64UrlDecode", Sig: "(s) → 字符串 | null"},
			{Name: "randomBytes", Sig: "(n?) → hex"},
			{Name: "uuid", Sig: "() → UUID v4"},
			{Name: "timingSafeEqual", Sig: "(a, b) → 布尔"},
		},
	},
	{
		Name: "Number", Kind: "fn", Sig: "(v)",
		Members: []hintMember{
			{Name: "isInteger", Sig: "(x)"},
			{Name: "isNaN", Sig: "(x)"},
		},
	},
	{
		Name: "Array", Kind: "object",
		Members: []hintMember{{Name: "isArray", Sig: "(v)"}},
	},
	{
		Name: "Object", Kind: "object",
		Members: []hintMember{
			{Name: "keys", Sig: "(o)"},
			{Name: "values", Sig: "(o)"},
			{Name: "entries", Sig: "(o)"},
			{Name: "assign", Sig: "(target, ...sources)"},
		},
	},
	{Name: "String", Kind: "fn", Sig: "(v)"},
	{Name: "encodeURIComponent", Kind: "fn", Sig: "(s) → 编码串"},
	{Name: "decodeURIComponent", Kind: "fn", Sig: "(s) → 字符串 | null"},
	{Name: "fetch", Kind: "fn", Sig: "(url, opts)"},
	{Name: "require", Kind: "fn", Sig: "(path)"},
	{Name: "type", Kind: "fn", Sig: "(table | shape)"},
	{Name: "as", Kind: "fn", Sig: "(type, value)"},
	{Name: "module", Kind: "object", Members: []hintMember{{Name: "exports"}}},
	{Name: "exports", Kind: "object"},
}

// jsHintKeywords 是 gojs 的全部关键字（11 个，见 token.go 的 reserved）。
//
// 写死在这里而不是从 Go 那边导出：关键字表在 gojs 包里是未导出的 map，
// 为它开个导出接口只为了让前端显示，代价大于收益。数量少、变动几乎为零，
// 但 hintdata_test.go 会拿 token.go 的源码比对，改了忘了同步会报错。
var jsHintKeywords = []string{
	"let", "const", "if", "else", "for", "break", "continue", "return",
	"true", "false", "null",
}

// jsHintView 是下发前端的补全数据。
type jsHintView struct {
	Globals      []hintGlobal `json:"globals"`
	Keywords     []string     `json:"keywords"`
	QueryMembers []hintMember `json:"queryMembers,omitempty"`
	// Links 是 db.js 里登记的别名（db1 = from("shop")），供 `db.` 之后列出别名，
	// 以及 `db.db1.` 走和 `db.` 同一份方法表。
	Links map[string]string `json:"links,omitempty"`
	// DBs 是当前站点能用的库名（真实存在的），供 `db.dbs.` 之后列出候选。
	// 和脚本里 db.dbs 的键同源，避免"补全里有、运行时没有"。
	DBs []string `json:"dbs,omitempty"`
}

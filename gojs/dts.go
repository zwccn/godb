package gojs

import (
	"os"
	"path/filepath"
	"strings"
)

// dtsMarker 是我们自己生成的文件的第一行。
//
// 只有带这行的文件才会被覆盖 —— 用户如果加了自定义声明，改动不能被启动流程冲掉。
const dtsMarker = "// gojs.d.ts —— 由 godb 自动生成，请勿手工修改（改了会在下次启动时被覆盖）"

// dtsName 是声明文件名，放在 web/ 根目录，和脚本同级。
const dtsName = "gojs.d.ts"

// DTS 是给编辑器看的类型声明（M3-05）。
//
// 为什么值得写：gojs 脚本是 `.js`，编辑器默认什么都不知道 —— 没有补全、没有
// 参数提示、拼错的 `Response.Json` 也不会报警。一份 .d.ts 就能把这些补上，
// 成本只是一次性的几百行声明。
//
// 声明里**只有真的实现了的东西**：写一条不存在的 API，等于给用户挖一个
// "编辑器说有、跑起来说没有"的坑。
const DTS = dtsMarker + `

/// <reference lib="es2020" />

// ---- 宿主注入的全局对象（/app/* 里可用）----

/** 一行查询结果：键是列名（或别名）。 */
interface GojsRow {
    [column: string]: any;
}

// 注：GojsSchemas（库名 → 行类型映射）与 GojsDBLinks（别名 → 句柄）
// 由表结构生成段定义，单库/空库也会给空定义 —— use / db.<别名> 引用它们，
// 少了整份 d.ts 会报"找不到名字"。定义只在生成段出现一次（interface 重名会覆盖）。

interface GojsRequest {
    /** 请求方法："GET" / "POST" … */
    readonly Method: string;
    /** 请求路径，含 /app 前缀，例如 "/app/api/employees" */
    readonly Path: string;
    /** 查询串，**值都是字符串**（数字要自己转） */
    readonly Query: { [name: string]: string };
    /** 请求头，键统一是小写 */
    readonly Headers: { [name: string]: string };
    /** 解析好的 cookie（没有就是空对象，不是 null） */
    readonly Cookies: { [name: string]: string };
    /** 路径参数，来自 web/api/users/[id].js 这种文件名；没有就是空对象 */
    readonly Params: { [name: string]: string };
    /** 原始请求体 */
    readonly Body: string;
    /** 把 Body 当 JSON 解析；不合法时返回 null（不抛错） */
    BodyJSON(): any;
    /** 取整数查询参数；缺失或非法时返回 def */
    Int(name: string, def?: number): number;
    /** 表单字段（urlencoded 与 multipart 的文本部分）；没有就是空对象 */
    readonly Form: { [name: string]: string };
    /** 取一个 cookie；没有返回 null */
    Cookie(name: string): string | null;
    /** 上传的文件：字段名 → **第一个**文件对象；没有就是空对象。同名字段多个时用 FilesOf */
    readonly Files: { [name: string]: GojsUpload };
    /** 取一个字段的第一个上传文件；没有返回 null（多个请用 FilesOf） */
    File(name: string): GojsUpload | null;
    /**
     * 取一个字段的**全部**上传文件（同名字段传多个时），按上传顺序；没有返回空数组。
     *
     *     const photos = Request.FilesOf("photos");
     *     photos.forEach((f) => f.save("wwwroot/uploads/" + f.filename));
     */
    FilesOf(name: string): GojsUpload[];
}

/**
 * 一个上传的文件（内存里，请求结束就没了）。
 *
 * 它**不会**自动落到公开目录：存哪儿由你调 save 决定 ——
 * 写 wwwroot/... 才是公开的，写 files/... 是私有的。
 */
interface GojsUpload {
    /** 表单字段名 */
    readonly field: string;
    /** 客户端给的文件名（不可信，只用来展示或拼默认名） */
    readonly filename: string;
    /** 字节数 */
    readonly size: number;
    /** multipart 里声明的类型（客户端说了算，别拿它当安全依据） */
    readonly type: string;
    /**
     * 写到数据目录下的相对路径，返回可用路径：
     * 落在 wwwroot 下给 URL（/wwwroot/uploads/a.png），否则给相对路径。
     * 不能是绝对路径、不能带 ..、不能写 db/ 与 config.json。
     */
    save(relPath: string): string;
}

interface GojsResponse {
    /** 返回 JSON，自动设置 Content-Type */
    Json(v: any): void;
    /** 返回纯文本 */
    Text(s: string): void;
    /** 等价于 Json(v)，状态 200 */
    Ok(v: any): void;
    /** 设状态码 + {"error": msg} */
    Fail(code: number, msg: string): void;
    /** 只设状态码 */
    Status(code: number): void;
    /** 设置响应头 */
    Header(k: string, v: string): void;
    /** 追加原始内容 */
    Write(s: string): void;
    /**
     * 发送 wwwroot/ 里的文件（支持 Range，音视频能拖进度条）。
     * 路径只相对 wwwroot，../ 会被拒。
     *
     *     Response.File("report.csv");
     *     Response.File("report.csv", { download: "报表.csv" });
     */
    File(path: string, opts?: GojsFileOptions): void;
    /**
     * 结束脚本：调用之后一行都不会执行，已经写好的内容就是响应。
     *
     * 和 return 的差别：return 只退出当前函数，深在循环/回调里时还得一层层往外传；
     * End() 是引擎级终止，任何位置调用都立刻收场。
     */
    End(): void;
    /**
     * 设跨域响应头。浏览器发的预检（OPTIONS）会由它答完并结束脚本，
     * 所以不需要 if (...) return; 普通请求只挂头，业务照常往下跑。
     *
     *     Response.Cors("https://partner.example.com");
     *     Response.Cors("https://a.example.com", "https://b.example.com", { credentials: true });
     *     Response.Cors(row.allowed_origin);   来源可以是运行时算出来的
     */
    Cors(...origins: (string | GojsCorsOptions)[]): void;
}

interface GojsFileOptions {
    /** 另存为的文件名（会设 Content-Disposition: attachment） */
    download?: string;
}

interface GojsCorsOptions {
    /** 允许跨域带 cookie（这时不再回 *，而是回显来源） */
    credentials?: boolean;
    /** 预检缓存秒数，默认 600 */
    maxAge?: number;
}

/** db.try 拿到的错误对象。 */
interface GojsDBError {
    /** SQLSTATE，例如 "23505"（唯一约束冲突） */
    code: string;
    /** 人话版的错误说明 */
    text: string;
}

/**
 * 一次事务的句柄（db.begin() 的返回值）。
 *
 * 句柄上的方法与 db 上的同名方法行为一致，只是都跑在这个事务里。
 * 脚本结束时还没 commit/rollback 的事务会被自动回滚，并且本次请求返回 500。
 */
/**
 * 事务句柄。S 是当前库的「表名 → 行类型」映射（见 GojsSchema）。
 *
 * 泛型只是为了在脚本里明确写出别的库时用对行类型；平时 db.begin() 拿到的
 * 就是默认值 GojsSchema（当前库），写法完全不变。
 */
interface GojsTx<S = GojsSchema> {
    /** SQL 结果的类型推不出来（SQL 是字符串）：需要列补全时显式给行类型 */
    query<T = GojsRow>(sql: string, ...params: any[]): T[];
    one<T = GojsRow>(sql: string, ...params: any[]): T | null;
    exec(sql: string, ...params: any[]): number;
    try(sql: string, ...params: any[]): [any, GojsDBError | null];
    insert(table: string, row: object | object[]): number | null;
    insertMany(table: string, rows: object[]): number;
    update(table: string, values: object, cond: object): number;
    delete(table: string, cond: object): number;
    /** 链式查询，和 db.from 一样，只是跑在这个事务里；表名给得出来就带行类型 */
    from<K extends keyof S>(table: K): GojsQuery<S[K]>;
    from<A extends Extract<keyof S, string>, B extends Extract<keyof S, string>>(a: A, b: B): GojsJoinQuery<S[A], S[B], A, B>;
    from<A extends Extract<keyof S, string>, B extends Extract<keyof S, string>, C extends Extract<keyof S, string>>(a: A, b: B, c: C): GojsJoinQuery3<S[A], S[B], S[C], A, B, C>;
    from(table: string, second: string, third: string, ...rest: string[]): GojsJoinQueryN;
    from(table: string, second: string, third: string): GojsJoinQuery3;
    from(table: string, second: string): GojsJoinQuery;
    from(table: string): GojsQuery;
    /** 提交。没有进行中的事务会报错。 */
    commit(): void;
    /** 回滚。没有进行中的事务会报错。 */
    rollback(): void;
}

/**
 * 库句柄。S 是「表名 → 行类型」映射：默认 GojsSchema（当前库），
 * 换库时 use("别的库") / db.<别名> 会给出那个库的 S，行类型跟着变。
 */
/**
 * db.ensure 的"模型即表"声明：表名 → 列定义。
 * type 用下面的类型常量（text/int/...）或字符串（带参数的 "varchar(64)"）；
 * primary 标主键（隐含非空），required 标非空。
 */
interface GojsEnsureModel {
    [table: string]: {
        [column: string]: {
            type: GojsEnsureType | string;
            primary?: boolean;
            required?: boolean;
        };
    };
}
/** db.ensure 返回的执行计划：先预览、确认后 apply */
interface GojsEnsurePlan {
    /** 当前库名 */
    database: string;
    /** 是否已执行（apply:true） */
    applied: boolean;
    /** 动作条数 */
    count: number;
    /** 变更动作；每项含 kind(table/add_column/alter_type/drop_column/drop_table)、table、column、sql */
    actions: Array<{ kind: string; table: string; column: string; sql: string; message: string }>;
    /** 需要手工处理的阻断项（如主键变更），含重建 SQL */
    blocked: Array<{ kind: string; table: string; column: string; sql: string; message: string }>;
}

interface GojsDB<S = GojsSchema> {
    /**
     * 模型即表：把"表名 → 列定义"的对象同步成真实表结构。
     *
     *     const model = {
     *       user: { id: {type: int, primary: true}, name: {type: text, required: true} }
     *     };
     *     db.ensure(model);                        // 只预览，返回计划
     *     db.ensure(model, {apply: true});         // 执行建表/加列/改类型
     *     db.ensure(model, {apply: true, sync: true}); // 额外删多余的列和表（谨慎）
     *
     * 默认只建表/加列/改类型，不动没声明的列和表；主键变更会在 blocked 里
     * 给出手工重建 SQL，不会自动执行。不能在事务里调用。
     */
    ensure(model: GojsEnsureModel, opts?: { apply?: boolean; sync?: boolean }): GojsEnsurePlan;
    /**
     * SQL 结果的类型推不出来（SQL 是字符串字面量，编辑器不会解析）：
     * 要列补全就显式给行类型 —— db.query<GojsSchema["employees"]>("...")。
     * 链式查询（db.from）不需要，表名就能定行类型，优先用它。
     */
    query<T = GojsRow>(sql: string, ...params: any[]): T[];
    /** 只要第一行；查不到返回 null。类型标注同 query */
    one<T = GojsRow>(sql: string, ...params: any[]): T | null;
    /** 写操作，返回影响行数 */
    exec(sql: string, ...params: any[]): number;
    /** 不抛错的版本：[结果, 错误] */
    try(sql: string, ...params: any[]): [any, GojsDBError | null];
    /** 插一行（返回新 id）或一批（返回行数） */
    insert(table: string, row: object | object[]): number | null;
    /** 批量插入，返回行数；每行字段集合必须与第一行一致 */
    insertMany(table: string, rows: object[]): number;
    /** 按条件更新，返回影响行数 */
    update(table: string, values: object, cond: object): number;
    /** 按条件删除，返回影响行数（条件不能是空对象） */
    delete(table: string, cond: object): number;
    /**
     * 链式查询。表名给得出来，行类型就自动带上（写 e. 就有列名补全）；
     * 多表时返回 GojsJoinQuery / GojsJoinQuery3 / GojsJoinQueryN，
     * 配 leftJoin + toList 用，每张表的行类型各自独立（四表以上宽松）。
     */
    from<K extends keyof S>(table: K): GojsQuery<S[K]>;
    from<A extends Extract<keyof S, string>, B extends Extract<keyof S, string>>(a: A, b: B): GojsJoinQuery<S[A], S[B], A, B>;
    from<A extends Extract<keyof S, string>, B extends Extract<keyof S, string>, C extends Extract<keyof S, string>>(a: A, b: B, c: C): GojsJoinQuery3<S[A], S[B], S[C], A, B, C>;
    from(table: string, second: string, third: string, ...rest: string[]): GojsJoinQueryN;
    from(table: string, second: string, third: string): GojsJoinQuery3;
    from(table: string, second: string): GojsJoinQuery;
    from(table: string): GojsQuery;
    /**
     * 表名直接当属性，省掉字符串：db.table.articles.where((e) => e.id === 1).one()。
     * 每张表给对应的 GojsQuery<行类型>，写 e. 就有这一列的补全。
     * 和 from 的区别只在写法，能力完全一样。
     */
    table: { [K in keyof S]: GojsQuery<S[K]> };
    /** 开事务（不支持嵌套）；记得 commit/rollback，忘了会在脚本结束时自动回滚并报错 */
    begin(): GojsTx<S>;
    /**
     * 把一段代码包进事务：正常返回就提交，抛错就回滚。
     *
     *     const id = db.tx((t) => t.insert("topic", { title: "x" }));
     *
     * 回调的返回值会原样返回；和 begin() 不能嵌套（同一份事务状态）。
     */
    tx<T>(fn: (t: GojsTx<S>) => T): T;
    /**
     * 当前连的是哪个库（默认库的名字）。
     *
     * 多库脚本靠它写日志：排查"数据写错库"时第一眼看的就是这个。
     */
    name: string;
    /**
     * 库名枚举：值是库名字符串，只包含这个站点能用且真实存在的库。
     *
     *     db.use(db.dbs.blog)
     *
     * 好处是不用背库名、也不会拼错；编辑器里 db.dbs. 之后会列出候选。
     * 想遍历：Object.keys(db.dbs)。
     */
    dbs: Record<string, string>;
    /**
     * 按库名取一个句柄，能力和 db 完全一样（含 begin/tx）。
     *
     *     const old = db.use("shop");
     *     old.from("orders").all();      // 查的是 shop 库
     *
     * 库必须在本站点 db.js 的 dbs 白名单里，否则抛错。
     * 每个句柄有自己的事务：**不能跨库原子提交**（各库独立 WAL），
     * 要么各自 commit，要么各自回滚。
     *
     * 固定别名写在 db.js 里（db1 = from("shop")），脚本里用 db.db1 即可，
     * 不必每次都写库名字符串。
     */
    /**
     * 库名是字面量且在白名单里时，返回那个库的句柄，行类型跟着换库。
     * 变量库名 / 没生成进声明的库走下面的兜底（仍是当前库的类型，运行时会按名字切换）。
     */
    use<K extends keyof GojsSchemas>(name: K): GojsDB<GojsSchemas[K]>;
    use(name: string): GojsDB;
}

/**
 * 链式查询构造器（db.from 的返回值）。
 *
 * 每个方法都返回**新的**构造器（不可变），所以 q.count() 之后还能用同一个
 * q 去 q.all()，不会互相影响。
 */
interface GojsQuery<T = GojsRow> {
    /** 只取这些列（不调就是 *）。只接受列名，表达式请用 db.query */
    select(...cols: (string | string[])[]): GojsQuery<T>;
    /**
     * 投影：对象字面量的键就是输出列名，值必须是某一列 —— select((e) => ({ id: e.id }))。
     * 泛型把投影形状带回结果行：rows[0]. 会按这里写的键补全，拼错键直接标红。
     */
    select<R extends object>(fn: (row: T) => R): GojsQuery<R>;
    /**
     * 条件，三种写法都行：
     *   where("dept_id = ?", 1)      片段 + 参数
     *   where({ deptId: 1 })         条件对象（键名忽略大小写和下划线）
     *   where((e) => e.deptId === 1) 箭头函数（列名由表结构核对）
     */
    where(cond: string | object | ((row: T) => boolean), ...params: any[]): GojsQuery<T>;
    /** 和前面的条件用 OR 连接；连续几个 orWhere 会整组括起来 */
    orWhere(cond: string | object | ((row: T) => boolean), ...params: any[]): GojsQuery<T>;
    /** 分组：列名或 lambda 指列。之后可用 having / sum / avg / min / max / count(name) */
    groupBy(col: string | ((row: T) => any)): GojsGroupQuery<T>;
    /** 分组后的过滤：片段 / 对象 / lambda 都行；聚合条件写片段，如 having("count(*) > ?", 5) */
    having(cond: string | object | ((row: T) => boolean), ...params: any[]): GojsGroupQuery<T>;
    /** 聚合列：sum("amount", "total")。列名由表结构核对，输出名自己起 */
    sum(col: string, as: string): GojsGroupQuery<T>;
    avg(col: string, as: string): GojsGroupQuery<T>;
    min(col: string, as: string): GojsGroupQuery<T>;
    max(col: string, as: string): GojsGroupQuery<T>;
    orderBy(col: (string | ((row: T) => any)), dir?: "asc" | "desc"): GojsQuery<T>;
    limit(n: number): GojsQuery<T>;
    offset(n: number): GojsQuery<T>;
    /** 查全部（受 limit/offset 影响） */
    all(): T[];
    /** 只要第一行；查不到返回 null */
    one(): T | null;
    /** 行数（忽略 order by / limit）；带输出名时是聚合列：count("n") */
    count(): number;
    count(as: string): GojsGroupQuery<T>;
    count(as: string, distinct: "distinct", col: string): GojsGroupQuery<T>;
    /** 有没有行 */
    exists(): boolean;
    /** 一页：rows + total + pages，两段 SQL 用同一份条件 */
    page(page?: number, size?: number): GojsPage<T>;
    /** 按当前条件更新，返回影响行数（没有条件会报错） */
    update(values: object): number;
    /** 按当前条件删除，返回影响行数（没有条件会报错） */
    delete(): number;
    /** 生成的 SQL（值已绑定，调试用） */
    sql(): string;
}

/**
 * 分组构造器（GojsQuery.groupBy 的返回值）。
 *
 * 聚合结果是「每组一行」，列名是分组列 + 自己起的聚合输出名 —— 类型层面
 * 推不出这些键，所以 all() 返回 GojsRow[]，要用就自己取值：
 *   const g = db.from("orders").groupBy("dept_id").sum("amount", "total").all();
 *   g[0].total
 */
interface GojsGroupQuery<T = GojsRow> {
    where(cond: string | object | ((row: T) => boolean), ...params: any[]): GojsGroupQuery<T>;
    orWhere(cond: string | object | ((row: T) => boolean), ...params: any[]): GojsGroupQuery<T>;
    /** 分组后的过滤：having("count(*) > ?", 5) / having((e) => e.deptId === 1) */
    having(cond: string | object | ((row: T) => boolean), ...params: any[]): GojsGroupQuery<T>;
    sum(col: string, as: string): GojsGroupQuery<T>;
    avg(col: string, as: string): GojsGroupQuery<T>;
    min(col: string, as: string): GojsGroupQuery<T>;
    max(col: string, as: string): GojsGroupQuery<T>;
    count(as: string): GojsGroupQuery<T>;
    count(as: string, distinct: "distinct", col: string): GojsGroupQuery<T>;
    orderBy(col: (string | ((row: T) => any)), dir?: "asc" | "desc"): GojsGroupQuery<T>;
    limit(n: number): GojsGroupQuery<T>;
    offset(n: number): GojsGroupQuery<T>;
    /** 每组一行：键是分组列 + 聚合输出名。要知道组数就取 all().length */
    all(): GojsRow[];
    one(): GojsRow | null;
    sql(): string;
}

/**
 * 两表构造器（db.from("a", "b") 的返回值）。
 *
 * 只支持两张表 + 一次 left join；条件里的列必须带参数前缀（t.id），
 * 因为裸列名归哪张表只能猜。
 */
/**
 * 两表构造器。
 *
 * A/B 是两张表的行类型；NA/NB 是两张表的名字（字符串字面量，默认 string 兼容
 * 老写法），只有 from("a","b") 给了字面量表名时 toList() 才知道按哪两个键分组。
 */
interface GojsJoinQuery<A = GojsRow, B = GojsRow, NA extends string = string, NB extends string = string> {
    /** 两张表怎么对上：leftJoin((t, c) => t.categoryId === c.id) */
    leftJoin(on: ((a: A, b: B) => boolean)): GojsJoinQuery<A, B, NA, NB>;
    /** 条件可以只写一个参数（第一张表），也可以写两个 */
    where(cond: ((a: A, b: B) => boolean) | string | object, ...params: any[]): GojsJoinQuery<A, B, NA, NB>;
    orWhere(cond: ((a: A, b: B) => boolean) | string | object, ...params: any[]): GojsJoinQuery<A, B, NA, NB>;
    orderBy(col: string | ((a: A, b: B) => any) | ((a: A) => any), dir?: "asc" | "desc"): GojsJoinQuery<A, B, NA, NB>;
    /**
     * 投影：键是输出列名，值必须是某一张表的一列。
     * 投影之后 all() 是平铺结果（列名就是你起的键），toList() 不再适用。
     * 投影形状会带回结果行：rows[0]. 按这里写的键补全。
     */
    select<R extends object>(fn: (a: A, b: B) => R): GojsJoinQuery<R, GojsRow, NA, NB>;
    limit(n: number): GojsJoinQuery<A, B, NA, NB>;
    offset(n: number): GojsJoinQuery<A, B, NA, NB>;
    /** 平铺结果：列名是「别名__列」（t__id）。别名是 lambda 参数名，推不出来，仍是 GojsRow */
    all(): GojsRow[];
    one(): GojsRow | null;
    count(): number;
    exists(): boolean;
    /** 一页：rows 是平铺结果（列名「别名__列」），total/pages 同单表分页 */
    page(page?: number, size?: number): GojsPage<GojsRow>;
    /**
     * 按表名分组：[{ [NA]: A行, [NB]: B行 | null }]。
     * 右表没匹配上时是 null；两张表同名时会合并成一个键（取 B）。
     */
    toList(): Array<Record<NA, A> & Record<NB, B | null>>;
    sql(): string;
}

/**
 * 三表构造器（db.from("a", "b", "c") 的返回值）。
 *
 * 写法和两表一致：每次 leftJoin 传全部三个参数，只写这一个 on 条件，
 * 第 k 次挂到第 k+1 张表。A/B/C 是三张表的行类型，NA/NB/NC 是表名字面量，
 * 只有 from 给了字面量表名时 toList() 才知道按哪三个键分组。
 */
interface GojsJoinQuery3<A = GojsRow, B = GojsRow, C = GojsRow,
    NA extends string = string, NB extends string = string, NC extends string = string> {
    /** 每次给一个新表的 on 条件；最多两次（三张表需要两次 leftJoin） */
    leftJoin(on: (a: A, b: B, c: C) => boolean): GojsJoinQuery3<A, B, C, NA, NB, NC>;
    /** 条件：一个参数（第一张表）或全部三个 */
    where(cond: ((a: A, b: B, c: C) => boolean) | string | object, ...params: any[]): GojsJoinQuery3<A, B, C, NA, NB, NC>;
    orWhere(cond: ((a: A, b: B, c: C) => boolean) | string | object, ...params: any[]): GojsJoinQuery3<A, B, C, NA, NB, NC>;
    orderBy(col: string | ((a: A, b: B, c: C) => any), dir?: "asc" | "desc"): GojsJoinQuery3<A, B, C, NA, NB, NC>;
    select<R extends object>(fn: (a: A, b: B, c: C) => R): GojsJoinQuery3<R, GojsRow, GojsRow, NA, NB, NC>;
    limit(n: number): GojsJoinQuery3<A, B, C, NA, NB, NC>;
    offset(n: number): GojsJoinQuery3<A, B, C, NA, NB, NC>;
    all(): GojsRow[];
    one(): GojsRow | null;
    count(): number;
    exists(): boolean;
    page(page?: number, size?: number): GojsPage<GojsRow>;
    /** 按表名分组：[{ [NA]: A行, [NB]: B行|null, [NC]: C行|null }] */
    toList(): Array<Record<NA, A> & Record<NB, B | null> & Record<NC, C | null>>;
    sql(): string;
}

/**
 * 四表及以上的宽松构造器：where/select 的 lambda 按第一张表补全，
 * toList() 退化为 GojsJoined（表数可变，类型上不逐列猜）。能跑，类型少一点。
 */
interface GojsJoinQueryN<T = GojsRow> {
    leftJoin(on: (...rows: any[]) => boolean): GojsJoinQueryN<T>;
    where(cond: string | object | ((row: T) => boolean) | ((...rows: any[]) => boolean), ...params: any[]): GojsJoinQueryN<T>;
    orWhere(cond: string | object | ((row: T) => boolean) | ((...rows: any[]) => boolean), ...params: any[]): GojsJoinQueryN<T>;
    orderBy(col: string | ((row: T) => any) | ((...rows: any[]) => any), dir?: "asc" | "desc"): GojsJoinQueryN<T>;
    select<R extends object>(fn: (...rows: any[]) => R): GojsJoinQueryN<R>;
    limit(n: number): GojsJoinQueryN<T>;
    offset(n: number): GojsJoinQueryN<T>;
    all(): GojsRow[];
    one(): GojsRow | null;
    count(): number;
    exists(): boolean;
    page(page?: number, size?: number): GojsPage<GojsRow>;
    toList(): GojsJoined[];
    sql(): string;
}

/**
 * 兜底的两表分组结果：表名是变量（不是字面量）时用这个。
 * from(tableVar, otherVar) 的 toList() 落到它，键名靠运行时，类型上不猜。
 */
interface GojsJoined {
    [table: string]: any;
}

interface GojsPage<T = GojsRow> {
    rows: T[];
    total: number;
    page: number;
    size: number;
    pages: number;
}

interface GojsFetchOptions {
    method?: string;
    headers?: { [name: string]: string };
    body?: string;
    /** 单次请求超时（毫秒），默认 3000 */
    timeoutMs?: number;
}

interface GojsFetchResult {
    /** HTTP 状态码；连不上时是 0 */
    status: number;
    /** status 在 200~299 之间 */
    ok: boolean;
    /** 响应头，键小写 */
    headers: { [name: string]: string };
    /** 响应正文 */
    body: string;
    /** 把 body 当 JSON 解析，失败返回 null */
    json(): any;
    /** null，或者连不上/超时的说明（连不上不抛错） */
    error: string | null;
    /** 响应超过上限被截断时为 true */
    truncated: boolean;
}

/**
 * 一个"类型值"：type(...) 的结果。运行期就是个普通对象。
 *
 * 它是值的形态，不是编译器的概念 —— 所以能被赋值、传参、从模块导出，
 * 也所以 as() 能在运行期真的检查。
 */
interface GojsType<T extends keyof GojsSchema = keyof GojsSchema> {
    /** 表名；type({...}) 造的自定义类型是空串 */
    readonly table: T | "";
    readonly fields: GojsTypeField[];
}

interface GojsTypeField {
    name: string;
    /** number / string / boolean / any / object / array */
    kind: string;
    /** kind 为 array 时的元素类型 */
    elem?: string;
    nullable: boolean;
}

/**
 * 声明一个类型。两种用法：
 *
 *     const Employee = type("employees");                  // 库表的行类型
 *     const ApiUser  = type({ id: "number", name: "string" });   // 自定义形状
 *
 * 表名写错、类型词写错都会**当场抛错**（那是代码错误，必须立刻看见）。
 * 类型词只有：number / string / boolean / any / object，末尾加 ? 表示可空，
 * 数组写成 ["string"]。
 */
declare function type<T extends keyof GojsSchema>(table: T): GojsType<T>;
declare function type(spec: object): GojsType;

/**
 * 用类型标注（并检查）一个值。
 *
 *     const rows = as(type("employees"), db.query("select * from employees"));
 *     const u = as(ApiUser, JSON.parse(Request.Body));
 *
 * 匹配就返回原值本身；**不匹配返回 null**（不抛错）—— 符合 gojs
 * "没有 try/catch，靠返回值判断"的写法，调用方自己决定怎么办。
 * 数组只看第一行；类型里有、值里没有的字段不算失败（select 子集是正常的）。
 */
declare function as<T extends keyof GojsSchema>(t: GojsType<T>, v: any): GojsSchema[T][] | null;
declare function as(t: GojsType, v: any): any;

declare const Request: GojsRequest;
declare const Response: GojsResponse;
/** db.ensure 的类型常量（无参数类型）；带参数的写字符串，如 "varchar(64)" */
type GojsEnsureType = "int" | "integer" | "bigint" | "smallint" | "serial" | "bigserial" | "text" | "bool" | "boolean" | "real" | "double" | "numeric" | "decimal" | "timestamp" | "date" | "time" | "uuid" | "json" | "jsonb" | "bytea";
/** 这些常量在运行时是值为自身名字的字符串，供 {type: text} 这种裸写 */
declare const int: "int";
declare const integer: "integer";
declare const bigint: "bigint";
declare const smallint: "smallint";
declare const serial: "serial";
declare const bigserial: "bigserial";
declare const text: "text";
declare const bool: "bool";
declare const boolean: "boolean";
declare const real: "real";
declare const double: "double";
declare const numeric: "numeric";
declare const decimal: "decimal";
declare const timestamp: "timestamp";
declare const date: "date";
declare const time: "time";
declare const uuid: "uuid";
declare const json: "json";
declare const jsonb: "jsonb";
declare const bytea: "bytea";

/**
 * 当前库的句柄。db.js 里登记过的别名也能直接点出来：
 *
 *     // db.js：db1 = from("shop");
 *     db.db1.from("orders").all();   // db1 固定连 shop 库
 *
 * 生成声明时会按站点 db.js 的别名产出 GojsDBLinks（别名 → 对应库的句柄），
 * 所以 db.db1 的行类型是按 shop 库给的。
 *
 * 这里刻意不再用 Record<string, any> 兜底：any 会把具名别名的类型整个吞掉，
 * 等于别名强类型白做。没登记进 db.js 的属性本来就访问不到（运行时按白名单拒绝），
 * 编辑器标红和行为是一致的。
 */
declare const db: GojsDB & GojsDBLinks;

/**
 * 出网请求（同步）。默认关闭，需在设置页开启。
 * 私网地址默认拒绝，除非在白名单里。
 */
declare function fetch(url: string, opts?: GojsFetchOptions): GojsFetchResult;

// ---- 运行时内置（gojs 只实现了这些，别写不存在的）----

interface GojsConsole {
    log(...args: any[]): void;
    warn(...args: any[]): void;
    error(...args: any[]): void;
}
declare const console: GojsConsole;

interface GojsMath {
    round(x: number): number;
    floor(x: number): number;
    ceil(x: number): number;
    abs(x: number): number;
    max(...xs: number[]): number;
    min(...xs: number[]): number;
    random(): number;
}
declare const Math: GojsMath;

interface GojsNumberConstructor {
    (v: any): number;
    isInteger(x: number): boolean;
    isNaN(x: number): boolean;
}
declare const Number: GojsNumberConstructor;

interface GojsJSON {
    /** space 为数字(0~10 空格)或字符串(缩进串,最多 10 字符)；replacer 暂忽略 */
    stringify(v: any, replacer?: null, space?: number | string): string;
    parse(s: string): any;
}
declare const JSON: GojsJSON;

/**
 * 哈希与编码工具。全部基于 Go 标准库，纯字符串进出、跨平台一致。
 *
 *     Crypto.sha256("abc");              // 小写 hex
 *     Crypto.hmacSha256(secret, body);   // Webhook / API 验签
 *     Crypto.base64Encode(s);            // base64 文本
 *     Crypto.randomBytes(16);            // 16 字节的 hex（密码学安全）
 *     Crypto.uuid();                     // UUID v4
 */
interface GojsCrypto {
    md5(s: string): string;
    sha1(s: string): string;
    sha256(s: string): string;
    sha512(s: string): string;
    /** HMAC-SHA256，返回小写 hex。key 是密钥，msg 是待签消息 */
    hmacSha256(key: string, msg: string): string;
    base64Encode(s: string): string;
    /** 解码失败返回 null，不抛错 */
    base64Decode(s: string): string | null;
    /** URL 安全版（无 =，+/ 换成 -_） */
    base64UrlEncode(s: string): string;
    base64UrlDecode(s: string): string | null;
    /** n 字节的 hex，n 夹到 [1,1024]，默认 16 */
    randomBytes(n?: number): string;
    /** UUID v4 字符串 */
    uuid(): string;
    /** 常量时间比较，验签比对用，防时序攻击 */
    timingSafeEqual(a: string, b: string): boolean;
}
declare const Crypto: GojsCrypto;

interface GojsArrayConstructor {
    isArray(v: any): v is any[];
}
declare const Array: GojsArrayConstructor;

interface GojsObjectConstructor {
    keys(o: object): string[];
    values(o: object): any[];
    entries(o: object): [string, any][];
    assign(target: any, ...sources: any[]): any;
}
declare const Object: GojsObjectConstructor;

declare function String(v: any): string;

/** URL 编码（对齐浏览器同名全局）。解码失败返回 null，不抛错。 */
declare function encodeURIComponent(s: string): string;
declare function decodeURIComponent(s: string): string | null;

// ---- 语言边界（写给编辑器的提醒，也写给读代码的人）----
//
// 不支持：var / function / new / this / class / try…catch / == / != /
//         for…of / for…in / do…while / 正则字面量 / 对象展开 ...
// 因此不是所有 lib.dom / es2020 的类型都适用：以本文件为准。
`

// FullDTS 拼出完整的声明文件：宿主 API（静态）+ 表结构（按库生成）。
//
// 库为空时也要给一个**空的 GojsSchema**：from / table / type / as 都引用了它，
// 没有这个名字，整份文件在编辑器里会报"找不到 GojsSchema"，所有类型提示一起失效。
// 空库和"有库"必须二选一 —— 同名 interface 会让结构自检判定为重名覆盖。
func FullDTS(tables []TableDecl) string {
	if len(tables) == 0 {
		return DTS + "\n" + emptySchemaSection
	}
	return DTS + "\n" + SchemaSection(tables)
}

// FullDTSAll 是多库版本的 FullDTS：一次生成所有库的表结构 + 别名句柄。
// schemas 为空时退回单库的空兜底声明。
func FullDTSAll(schemas []DBSchema, defaultName string) string {
	section := SchemaSectionAll(schemas, defaultName)
	if section == "" {
		return DTS + "\n" + emptySchemaSection
	}
	return DTS + "\n" + section
}

// emptySchemaSection 是"当前库还没有表"时的表结构段。
const emptySchemaSection = `// ---- 表结构（当前库还没有表）----
//
// 空声明也要留着：from / table / type / as 都引用 GojsSchema，
// 少了它整份声明文件会报"找不到 GojsSchema"。
interface GojsSchema {}
interface GojsSchemas {}
interface GojsDBLinks {}
`

// WriteDTS 把声明文件写进 web/（不含表结构）。
//
// 规则：不存在就写；存在且第一行是我们的标记就刷新（让它跟着版本走）；
// 用户自己写过东西（没有标记）就一个字节都不动。
func WriteDTS(webRoot string) error {
	_, err := WriteDTSWithSchema(webRoot, nil)
	return err
}

// WriteDTSWithSchema 写带表结构的声明文件，返回内容是否真的变了。
//
// 返回值给调用方做日志用：表结构没变就不该反复刷文件（外部编辑器会以为文件被改，
// 白白触发一次重新索引）。
func WriteDTSWithSchema(webRoot string, tables []TableDecl) (bool, error) {
	return writeDTSContent(webRoot, FullDTS(tables))
}

// WriteDTSAll 是多库版本的写入：按所有库 + 别名刷新声明文件。
// 返回内容是否真的变了（没变就不写，避免编辑器反复重新索引）。
func WriteDTSAll(webRoot string, schemas []DBSchema, defaultName string) (bool, error) {
	return writeDTSContent(webRoot, FullDTSAll(schemas, defaultName))
}

// writeDTSContent 是两种写入共用的落盘逻辑。
// 只有带我们标记的文件才覆盖 —— 用户自己写的声明一个字节不动。
func writeDTSContent(webRoot, want string) (bool, error) {
	path := filepath.Join(webRoot, dtsName)
	b, err := os.ReadFile(path)
	if err == nil && !strings.HasPrefix(string(b), dtsMarker) {
		return false, nil // 用户的文件，不覆盖
	}
	if err == nil && string(b) == want {
		return false, nil // 内容没变，不制造无谓的写
	}
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

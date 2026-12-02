# gojs lambda 链式查询（实施方案）

> **状态：已实现（2026-12-02，S1~S4 全完成）。** 后续决定：**`whereIf` 已移除** ——
> 动态筛改用「在 JS 里 `if` 选链条」（构造器不可变），比多一个 API 更省事，而且
> 恒真条件会让执行计划退化成全表扫（实测见手册 §4.3.2）。下面提到 `whereIf` 的地方
> 属当时的计划，保留原文以便追溯。
> 手册 §4.3.2 是使用说明，
> 实现见 `web/jsapp_lambda.go`、`web/jsapp_join.go`、`gojs/eval_export.go`。
> 实际代码量比下表估计略少（编辑器侧省在复用已有的 shape 机制上），测试 30 例。
>
> 目标：把条件从「SQL 片段 / 条件对象」升级成**箭头函数**，形态对齐 FreeSQL 的
> `Where(a => a.Age > 100)`，但**只保留查询构建**。远期背景见
> [gojs 链式查询设计（远期）](./gojs%20链式查询设计（远期）.md)。

## 一、目标形态

```js
// 单表
const p = db.from("employees")
    .where((e) => e.deptId === 1 && e.salary > 3000)
    .orderBy((e) => e.salary, "desc")
    .page(2, 20);                       // 与现有 page() 同形

// 投影
const rows = db.from("employees")
    .select((e) => ({ id: e.id, name: e.name, dept: e.deptId }))
    .where((e) => e.active === true)
    .all();

// 两表（P3，可砍）
const list = db.from("topic", "category")
    .leftJoin((t, c) => t.categoryId === c.id)
    .where((t, c) => c.id !== null)
    .orderBy((t) => t.id, "desc")
    .toList();                          // [{topic:{…}, category:{…}|null}]
```

**与现有 `db.from` 是同一个构造器**：`where("片段", 参数)` / `where({对象})` 照旧可用，
lambda 只是第三种入参形态。不替换、不破坏现有脚本。

## 二、范围：抄什么、去掉什么

| FreeSQL 的能力 | 这里 | 理由 |
|---|---|---|
| `Where` / `WhereIf` / `WhereOr` | ✅ 做 | 核心价值 |
| `OrderBy` / `Skip` / `Take` / `Count` / `Any` / `First` | ✅ 做 | 已有同名方法，只是多认一种入参 |
| `Select` 对象投影 | ✅ 做（P2） | 少写列名字符串，且拼错立刻报错 |
| `LeftJoin` + `ToList` 分组 | ⚠️ 只在 P3，可砍 | 收益集中在"两表一起出"，代价在空行判定 |
| `GroupBy` / `Having` / 子查询 / `Union` | ❌ 不做 | 边界一旦放开就是半个 ORM；写 SQL 更清楚 |
| 导航属性 `Include` / 延迟加载 | ❌ 不做 | 需要实体关系元数据，这里没有 |
| `Insert/Update/Delete` 的链式 | ❌ 不做 | **同质的已有**：`db.insert/update/delete` 对象式（手册 §4.4） |
| 仓储 / 分表 / 读写分离 / AOP / 缓存 / 异步 / 多库方言 | ❌ 不做 | 与「教学级、零依赖」冲突 |

## 三、翻译规则

宿主拿到的是 `gojs.Function`，**不执行**，只读 AST（`Params` + `ExprBody` / `Body`）。
语法树节点本来就有（`Binary/Unary/Member/Ident/NumberLit/StringLit/BoolLit/NullLit/ArrayLit/Call/ObjectLit`），
不需要改词法或语法分析。

| JS 写法 | SQL |
|---|---|
| `e.age` | 列 `age`（经列名归一与 catalog 校验） |
| `e.age > 100` | `age > 100`（值转义后内联，沿用现有 `bindSQL` 口径） |
| `e.a && e.b` / `e.a \|\| e.b` | `a and b` / `a or b`（**外层整组加括号**） |
| `!e.active` | `not active` |
| `e.name === "张"` | `name = '张'` |
| `e.age !== null` / `=== null` | `age is not null` / `is null` |
| `e.active === true` | `active = true` |
| `e.id === 1 \|\| e.id === 2` | `(id = 1 or id = 2)` —— 同列等值自动并成 `id in (1, 2)`（可选优化） |
| `min`（闭包变量） | 求值后当字面量 |
| `[1, 2].includes(e.id)` 或 `in(e.id, 1, 2)` | `id in (1, 2)` |
| `e.name.includes("张")` | `name like '%张%'`（P2） |
| `e.name.startsWith("张")` / `endsWith` | `like '张%'` / `like '%张'`（P2） |
| `e.salary > min ? 1 : 0` | ❌ 报错：条件里不要写三元，请拆成两段 |

**三值逻辑**：条件里的 `&&`/`||` 直接映射成 `and`/`or`（SQL 语义），
不模拟 JS 的 falsy 短路。手册里一句话写死，避免"以为 null 会被当 false"。

## 四、模块拆解与行数

| 块 | 文件 | 内容 | 代码行 |
|---|---|---|---|
| **P0 编辑器** | `gojs/dts.go` | `db.from<T>(...).where(fn: (t: T) => boolean)` 等泛型声明 | ~60 |
| | `web/assets/gojs-hint.js` | lambda 参数 `e` → 表形状映射，`e.` 出列名 | ~120 |
| | `web/hintdata.go` | 同步新增的内置名（有双向比对测试兜着） | ~10 |
| **P1 单表** | `web/jsapp_lambda.go`（新） | 表达式 → SQL：比较/逻辑/一元/成员/字面量/数组/括号 | ~420 |
| | 同上 | 列解析（复用 `resolveCol`）+ 列类型缓存（`select * limit 0` 已有 `Column.Type`） | ~90 |
| | `web/jsapp_query.go` | `where/whereIf/orWhere/orderBy/select` 分派 lambda；与字符串片段混用时保持 or 分组语义 | ~110 |
| | `gojs/eval_export.go`（新） | 导出 `EvalIn(env, expr)`，宿主才能取闭包变量的值（`Scope.lookup` 现在是私有的） | ~45 |
| **P2 语法糖** | `web/jsapp_lambda.go` | `Call` 白名单：`includes/startsWith/endsWith`、`ArrayLit` 的 `in` | ~130 |
| | 同上 | `select(e => ({…}))` 对象投影 → `id as id, name as name` | ~120 |
| **P3 两表** | `web/jsapp_lambda.go` | 两参数 lambda、表别名 `a/b`、列前缀、join 校验（只能引用已 join 的表） | ~180 |
| | `web/jsapp_query.go` | `leftJoin`、`toList` 按表名分组、空行按主键判 `null` | ~200 |
| | 同上 | 两表版 where 的列消歧（`c.id` vs `t.id`） | ~60 |
| **测试** | `web/jsapp_lambda_test.go` | P1 ~350、P2 ~150、P3 ~250 | ~750 |

**合计**：代码 ~1545 行（其中 190 是编辑器侧），测试 ~750 行。
砍掉 P3 则是 **代码 ~1100 / 测试 ~500**。

对照：远期文档估 ~1650 行（含测试 400）。**差额是靠已有地基省下来的** ——
列名归一（`resolveColIn`）、catalog 列类型、`qb` 的不可变构造器、`bindSQL`
转义、AST 节点与箭头函数语法都已在位，不用重建。

## 五、四个硬骨头

1. **闭包求值**：`where((e) => e.age > min)` 里的 `min` 在 `Function.Env` 里，
   但 `Scope.lookup` 是私有的。要么导出 `EvalIn`（推荐，支持任意表达式），
   要么只认标识符（省 30 行，但 `min + 1` 就要报错）。**影响 P1 的 API 面**。
2. **三值逻辑**：`u.age != null` 与 `u.age !== null` 在 JS 里等价、在 SQL 里对应
   `is not null`；而 `!u.active` 在 active 为 null 时 JS 给 true、SQL 给 unknown。
   定死一条：**条件按 SQL 语义**，文档明写，不做 JS 模拟。
3. **列名判定**：`e.deptId` 是列，`min` 是值。规则沿用文档 §四①：lambda 参数成员 =
   列，其余标识符 = 闭包变量求值。两表时按**位置**对应（第 N 个 join = 第 N+1 张表），
   不做推断。
4. **JOIN 空行**：`left join` 未命中时该表全列为 null，要返回 `category: null`
   而不是 `{id: null, …}` —— 判据是该表**主键是否空**，catalog 已有主键信息。

## 六、分期与验收

| 期 | 交付 | 验收（跑得出来的东西） |
|---|---|---|
| **P0** | 编辑器认得 lambda 参数 | 写 `.where((e) => e.` 时出列名；`gojs.d.ts` 里 `where` 有泛型签名；`hintdata` 双向测试绿 |
| **P1** | 单表 lambda 条件 | `where/whereIf/orWhere/orderBy` 四个方法各 3 条用例，结果与等价字符串写法**逐行相等**；混用（lambda + 片段 + 对象）时 or 分组仍正确 |
| **P2** | 语法糖 + 投影 | `includes/startsWith/endsWith`、`in` 数组、`select(e => ({}))` 生成列别名 |
| **P3** | 两表 leftJoin + toList | 有匹配 / 无匹配 / 只查一方 三种结果形状；列名歧义报错 |

**建议先只做 P0+P1**（约 850 行含测试）：这覆盖了日常 80% 的手写 where，
且不改结果形状、不引入 JOIN 的边界。P2 看使用反馈，P3 单独评估。

## 七、测试矩阵（P1 最小集）

| 类别 | 用例 |
|---|---|
| 比较 | `>` `>=` `<` `<=` `===` `!==` |
| 空值 | `=== null` `!== null` `e.note === null && e.amount > 0` |
| 逻辑 | `&&` `\|\|` `!`、嵌套括号、`a && (b \|\| c)` |
| 列名 | 大小写 / 下划线归一（`deptId` ↔ `dept_id`）、拼错列报可用列、表达式里没有列 |
| 值 | 字符串含引号、中文、数字小数、布尔、`null`、闭包变量 |
| 混用 | 片段 + lambda + 对象条件并存；`whereIf` 假时整段跳过 |
| 错误 | 传普通函数值、lambda 带语句体、白名单外的方法调用、引用不存在的闭包变量 |
| 一致性 | 每条用例都与字符串版对照，结果集序列化后 `===` |

## 八、要拍板的五个问题

1. **P3 要不要**（两表 join + toList）？不做可以省 ~440 行代码、~250 行测试。
2. **闭包变量**只认标识符，还是支持任意表达式（`min + 1`）？后者导出 `EvalIn`，多 ~45 行。
3. **空值语义**：接受"条件按 SQL 三值逻辑"吗？（推荐接受，文档明写）
4. **`select` 投影**现在做还是以后？（P2 的 120 行）
5. **旧的字符串形态**保留吗？（推荐保留，兼容现有脚本与示例）

## 九、风险

- **写法变多**：三种条件形态（片段 / 对象 / lambda）并存，新用户要先知道"选哪个"。
  缓解：手册里给一张"什么时候用哪个"的对照表，示例工程各写一个。
- **报错质量决定体感**：lambda 版的好坏八成在错误信息 ——
  「`e.salry` → 表 employees 没有列 salry，可用列：…，是不是 salary？」这类提示必须做。
- **编辑器没跟上就等于没做**：lambda 里 `e.` 不出列名的话，用户写错列名要到运行期才知道，
  比字符串版还差。所以 P0 不是可选项。
- **测试量大于代码量**：翻译器的正确性只能靠对照测试（与字符串版逐条对齐）。

---

## 十、定稿（2026-12-02）

### 10.1 五条决策

| # | 问题 | 决定 | 影响 |
|---|---|---|---|
| 1 | P3 两表 leftJoin + toList | **做** | 多 ~440 行代码 / 250 行测试；引擎已支持（见 10.2） |
| 2 | 闭包变量 | **支持任意表达式** | 多导出 `(*Interp).EvalIn`，翻译器遇到非列标识符就求值 |
| 3 | 空值语义 | **按 SQL 三值逻辑** | 文档写死：`&&`/`\|\|` 就是 `and`/`or`，不模拟 JS falsy |
| 4 | `select` 投影 | **现在做** | 与 P2 合并进 P1 之后立即做 |
| 5 | 字符串形态 | **保留** | lambda 是第三种入参形态；现有脚本与示例零改动 |

### 10.2 可行性已在真实库上验过

`LEFT JOIN` 引擎本来就支持（`sql.JoinLeft`，执行侧有 hash join 与 index join 两条路），
表别名、列别名、空行返回 `null` 都成立。实测（临时表，验完已删）：

```sql
select t.id as t__id, t.title as t__title, c.id as c__id, c.name as c__name
  from jp_topic t left join jp_cat c on t.category_id = c.id order by t.id
```

| t__id | t__title | c__id | c__name |
|---|---|---|---|
| 1 | 有分类 | 1 | 技术 |
| 2 | 没分类 | null | null |  ← `category_id` 为 null |
| 3 | 指向不存在 | null | null |  ← 外键悬空 |

所以 P3 只剩「翻译 + 分组」这一层，SQL 能力不缺。

### 10.3 文件级改动清单

**新增**

| 文件 | 内容 | 行 |
|---|---|---|
| `gojs/eval_export.go` | `func (in *Interp) EvalIn(sc *Scope, e Expr) (Value, error)` —— 在函数定义时的作用域里求值；超时/取消沿用 `interp.tick` | 45 |
| `web/jsapp_lambda.go` | 翻译器：`translateCond(fn *gojs.Function, alias string, tbl *qbTable) (string, error)`；`translateOrderBy` / `translateProjection` / `translateJoin` | 700 |
| `web/jsapp_lambda_test.go` | 对照测试（lambda 结果 `===` 字符串版结果） | 750 |

**修改**

| 文件 | 改什么 |
|---|---|
| `web/jsapp_db.go` | `buildDBObject(d, sess)` → `buildDBObject(d, sess, in *gojs.Interp)`；`hintdata_test.go` 里的签名断言同步 |
| `web/jsapp_query.go` | `where/whereIf/orWhere/orderBy/select` 增加 `args[0].Kind() == gojs.KindFunction` 分支；`qb` 增加 `joins []qbJoin` 与 `alias`；`selectSQL/whereSQL` 支持列前缀；新增 `leftJoin` 与 `toList` 方法 |
| `gojs/dts.go` | `GojsQuery<T>` 泛型；`from<K extends keyof GojsSchema>(t: K): GojsQuery<GojsSchema[K]>`；两表版 `GojsJoinQuery<A, B>`；`toList(): GojsJoined[]` |
| `web/assets/gojs-hint.js` | `shapeOf` 增加"lambda 参数名 → 表"的映射：`.where((e) => e.` 时把 `e` 认成 `from` 那张表 |
| `docs/gojs 语法与操作手册.md` | §4.3.2 新增「lambda 条件」；§4.3.1 表格标注三种入参 |
| `docs/gojs 示例工程/` | `api/topics-lambda.js`（单表 + 投影）、`api/topics-join.js`（两表 + toList） |

### 10.4 报错口径（原文写进实现，测试逐条断言）

| 情况 | 报错 |
|---|---|
| 传了普通函数（脚本里定义的、带语句体） | `where 的条件要写成一个表达式：(e) => e.age > 100；回调体里不要写语句` |
| 拼错列名 | `表 employees 没有列 "salry"（可用的列：id, name, salary, ...）；是不是想写 salary？` |
| 两表时列名有歧义 | `列 "id" 在 topic 和 category 里都有，请写成 t.id 或 c.id` |
| 引用了不存在的表别名 | `条件里用了 c，但 from 里只声明了 topic、category（别名：t、c）` |
| 白名单外的调用 | `条件里不支持调用 "toUpperCase"，只支持 includes / startsWith / endsWith 和比较运算` |
| 三元表达式 | `条件里不要写三元，拆成两段 whereIf(...)` |
| 闭包求值失败 | `条件里的 "min * 2" 求值失败：...`（带上子表达式原文） |
| 两表 lambda 参数个数不对 | `leftJoin 的条件要接收两个参数：(t, c) => t.categoryId === c.id` |

### 10.5 开工顺序

1. **S1**：`EvalIn` + 翻译器（比较/逻辑/一元/字面量/闭包/列解析）+ 接入 `where/orWhere/whereIf`
2. **S2**：`orderBy` / `select` 投影 + `includes/startsWith/endsWith`
3. **S3**：`leftJoin` + `toList`（分组按左表主键，右表全列为空 → `null`）
4. **S4**：`d.ts` 泛型 + 编辑器 lambda 补全 + 手册/示例

每步都要过：`go test ./...` 全绿 + 与字符串版结果对照。

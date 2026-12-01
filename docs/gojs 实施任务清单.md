# gojs 实施任务清单

> 配套文档：[gojs 微型 JS 引擎设计文档](./gojs微型JS引擎设计文档.md)
> 版本：v5（2026-12-01 M2 完成、M3 全部完成：出网 / insertMany / AST 缓存 / 事务 / .d.ts + 示例工程）

## 〇、已确认的决策

| 项 | 结论 | 影响 |
|---|---|---|
| 引擎来源 | 纯 Go 手写（Lexer + 递归下降 Parser + 树遍历解释器），零第三方依赖 | 削减后总量约 4000~5000 行，语言细节会反复返工 |
| 路由映射 | `/app/user/list` → `<data>/web/user/list.js` | 与 `/`（控制台静态资源）、`/api/*` 零冲突 |
| SQL 参数 | `db.query(sql, ...params)`，`?` 占位符走绑定 | 注入风险归零；`query(sql)` 不带参数时按无参处理 |
| 死循环兜底 | 循环回边 + 函数调用处检查已用时间，默认 5 秒 | 超时抛异常 → HTTP 500，不会永久占 CPU |
| `/app/*` 鉴权 | **宿主不拦截**，由脚本自己判断 | 暴露面即设计意图；文档与 README 必须写明这一条 |
| 网络请求 | 推迟到 M3 | M1/M2 的脚本拿不到任何出网能力 |
| 语法范围 | 每种意图只留一种写法，**砍掉 16 项**（见 §0.5），关键字 15 个 | 实现量减约 2200 行；从 JS 抄的代码基本要改 |

## 〇·五、语法削减：每种意图只留一种写法

借鉴 Go 的"少概念"：能删的语法形式就删，删掉后由报错直接告知替代写法。

判据只有一条：**这个写法在合法 JS 里是否还有别的用途？** 没有就删（删了不会误伤现有代码），
有就保留（删了会拒绝合法代码）。

| # | 砍掉 | 估算省下的量 | 替代写法 | 从 C 的视角 |
|---|---|---|---|---|
| 1 | `var`（含变量提升） | ~200 行 | `let` / `const` | C 只有一种声明，加上 `const` 刚好两种 |
| 2 | `==` / `!=`（隐式转换表） | ~300 行 | `===` / `!==` | C 的类型转换规则简单，JS 的是噩梦 |
| 3 | `new` + `prototype` + 原型链 | ~500 行 | 对象字面量 | C 没有继承，对象就是 struct |
| 4 | `this` + 方法简写 `{ f() {} }` | ~250 行 | 函数接受对象作参数 | C 没有 this，struct 只放数据 |
| 5 | `function` 关键字 | ~120 行 | 箭头函数 `(a) => ...` | 一种函数写法 |
| 6 | 自动分号（ASI） | ~100 行 | **强制分号** | C 本来就要分号，顺带消掉 `return\n` 的坑 |
| 7 | `undefined` | ~80 行 | 统一用 `null`（`undefined` 识别成禁用关键字，报「空值统一用 null」） | C 只有 `NULL` |
| 8 | `try` / `catch` / `finally` / `throw` | ~120 行 | `db.try()` 返回 `[结果, 错误]`；读用 `query`、写用 `try` | C 靠返回值判断错误 |
| 9 | `typeof` / `instanceof` / `in` | ~90 行 | `Array.isArray()` 等 | C 有 sizeof 但没有运行时类型检查 |
| 10 | `for...in` | ~100 行 | `Object.keys()` | 顺序规则复杂，还会遍历原型 |
| 11 | `get` / `set` 访问器 | ~150 行 | 普通函数 | C 没有属性访问器 |
| 12 | `label:` + `break label` | ~80 行 | 拆函数 + 提前 `return` | 极少用 |
| 13 | `do...while` | ~40 行 | `while` | 用得少 |
| 14 | `arguments` 对象 | ~60 行 | `...rest` | C 用可变参数 |
| 15 | 单引号字符串 | ~20 行 | 双引号 + 模板字符串 | C 就只有双引号 |
| 16 | `for...of` | ~100 行 | `for (let i = 0; i < a.length; i++)` | C 就是下标循环，不用学新词 `of` |

**合计约 2200 行**（各项独立估算，实现上互有重叠，实际不会线性相加）。
不砍的话 M1 是 3000+；砍完落在 **1500~1800 行**：Lexer 500 + Parser 800 + 解释器 400 + 内置与宿主 400。

**明确保留**（因为 C 里就有，学习成本为零）：`if/else`、`for(;;)`、`while`、`switch/case/default`、
三元 `?:`、`break`/`continue`/`return`、`//` 与 `/* */` 注释、`const`。

**报错必须直说**：

```
SyntaxError: gojs 不支持 ==，请用 ===
  at web/api/x.js:5:12
```

而不是 `unexpected token`。所以 `var` / `function` / `new` / `==` 这些要**词法识别成"禁用关键字"**，
在语法分析阶段报出带替代建议的错误，而不是当成普通标识符。

削减后的关键字表 —— **15 个**（C89 是 32 个，Go 是 25 个）：

```
let const if else for while return break continue switch case default true false null
```

新学的只有两个：`let`（C 的变量声明）、`null`（就是 `NULL`）。其余的全是 C 里就有的。

## 一、阶段划分

| 阶段 | 目标 | 交付物 | 规模 | 进度 |
|---|---|---|---|---|
| **M0** | 骨架与契约 | 包结构、Value 模型、错误类型、路由接入（脚本先返回固定文本） | ~300 行 | ✅ 8/8 |
| **M1** | 语言核心 + 宿主闭环 | 能写「查表 → 过滤 → 返回 JSON」的真实接口 | ~1600 行 | ✅ 全部完成（语言层 + Request/Response/db + 错误响应 + 请求日志） |
| **M2** | 语法糖 + 模块化 | 能写正常业务脚本（解构进阶、`?.`、展开、`require`） | ~1500 行 | ✅ 10/10（正则按设计不做） |
| **M3** | 网络与进阶 | 出网、事务、性能优化、编辑器提示 | ~800 行 | ✅ 5/5 |

状态图例：✅ 完成（代码进仓库 + 有测试）· ◐ 部分 · ⬜ 未开始。

进度按「代码进仓库 + 测试覆盖」算，不按「写了一半」。M1 的词法与语法部分可在
`godb -lex <file.js>` / `godb -parse <file.js>` 上直接验证，不需要解释器就位。

---

## 二、M0：骨架与契约

> 这一阶段不写语言实现，只把"壳"和"契约"定死。定错了后面全要改。

| 编号 | 任务 | 验收标准 | 状态 |
|---|---|---|---|
| M0-01 | 包结构：`gojs/`（`token.go` `lexer.go` `ast.go` `parser.go` `scope.go` `interp.go` `ops.go` `builtin.go` `value.go` `errors.go` `workspace.go`）、`web/jsapp.go`（HTTP 编排） | `go build ./...` 通过，无循环依赖 | ✅ |
| M0-02 | Value 模型：`Null` / `Bool` / `Number(float64)` / `String` / `Array` / `Object` / `Function`（**没有 Undefined**，空值统一 null） | 单测覆盖每种类型的构造与相等判断 | ✅ |
| M0-03 | 数字表示与格式化：内部 `float64`，输出时按 JS 规则（`1` 而非 `1.000000`，`0.1+0.2` 输出 `0.30000000000000004`） | 单测：`1`、`1.5`、`1e21`、`-0`、`Infinity`、`NaN` 的字符串化 | ✅ |
| M0-04 | 错误类型：`SyntaxError{File,Line,Col,Msg}`、`RuntimeError{File,Line,Col,Stack,Msg}`、`TimeoutError` | 三种错误都能被 `errors.As` 区分 | ✅ |
| M0-05 | 配置：`<data>/web/` 目录、启用开关、超时秒数（默认 5） | 设置页能显示，改完不重启生效 | ✅ |
| M0-06 | 路由接入：`Routes()` 注册 `/app/` 前缀，脚本文件存在则执行、不存在回 404 | `curl /app/x` 返回脚本写的内容；`/app/nothing` 返回 404 | ✅ |
| M0-07 | 路径安全：解析后必须落在 `web/` 内，`../` 一律 403 | 单测：`/app/../../config.json` → 403；符号链接逃逸 → 403 | ✅ |
| M0-08 | 脚本目录初始化：首次启动建 `web/` 并放一个 `index.js` 示例 | 新数据目录启动后 `web/index.js` 存在 | ✅ |

**M0 结束标志**：`/app/index` 能返回一段由 Go 硬编码的文本，路径安全与配置链路全通。

---

## 三、M1：语言核心 + 宿主闭环

### 3.1 词法

> 编号有跳号的地方，是被 §0.5 砍掉的条目（保留原编号，方便既有引用不变）。

| 编号 | 任务 | 验收标准 | 状态 |
|---|---|---|---|
| M1-01 | Token 定义：**15 个保留字**（见 §0.5），外加 **16 个禁用关键字**（`var` `function` `new` `this` `try` `catch` `finally` `throw` `typeof` `instanceof` `in` `do` `class` `async` `await` `yield`，再加 `undefined` —— 它在 JS 里不是关键字，但 `x === undefined` 太常见，值得单独拦一次） | 保留字不能当标识符；`var a = 1` 报 `gojs 不支持 var，请用 let/const`；`function f(){}` 报 `请写成 const f = () => {}`，都不是 `unexpected token` | ✅ |
| M1-02 | 标识符、数字（整数/小数/指数/十六进制）、字符串（**只认双引号** + 转义 `\n \t \\ \r \b \f \v \0 \uXXXX \xXX`）、模板字符串（整段收入一个 token，`${}` 的展开留到 M2-06） | 单测：`"\u4e2d"`→`中`、`0x1f`→31、`1e-3`、`"a\qb"`→`aqb`（和 JS 一致）、`'abc'` 报「只支持双引号」、未闭合与换行各自有专门报错 | ✅ |
| M1-03 | 运算符表（含 `===` `!==` `**` `&&` `||` `?` `:` `.` `[]` `()` `,` `++` `--` `+=` 等复合赋值）；`==` `!=` 照常切词，但只用于给出友好报错 | 最长匹配正确：`>=` 不被切成 `>` `=`；`a == b` 报 `gojs 不支持 ==，请用 ===` | ✅ |
| M1-04 | 注释（`//` 与 `/* */`）、空白与换行（换行只用于错误定位，不做自动补分号） | 单测：行号列号准确 | ✅ |
| M1-05 | 词法错误定位 | `let 1x = 2` → `line 1, col 5: unexpected number` | ✅ |

### 3.2 语法

| 编号 | 任务 | 验收标准 | 状态 |
|---|---|---|---|
| M1-06 | AST 节点定义，每个节点带 `Line`/`Col` | 遍历时能取到任意节点的位置 | ✅ |
| M1-07 | 表达式解析：优先级爬升（`||` → `&&` → `===`/`!==` → 关系 → `+ -` → `* / %` → 一元 → 后缀 → 调用/成员），外加**箭头函数** `(a) => expr` 与 `(a) => { ... }` | 单测：`1+2*3`、`a.b[c](d)`、`!x && y`、`(a, b) => a + b`、`x => x * 2` 的形状正确 | ✅ |
| M1-08 | 语句解析：`let`/`const`（含逗号多声明）、**解构声明** `const [a, b] = ...` / `const { a, b } = ...`、表达式语句、块、`if/else`、`for(;;)`、`while`、`switch/case/default`、`break`、`continue`、`return` | 单测覆盖嵌套（`for` 里 `if` 里 `return`）；`switch` 语义与 C 一致，不写 `break` 会贯穿；`for (const x of arr)` 报 `gojs 不支持 for...of，请用下标循环` | ✅ |
| M1-09 | **强制分号**：语句结束必须写 `;`，缺了报错并指出行号（不实现 ASI） | `let a = 1`（无分号）→ `line 1: 语句缺少分号` | ✅ |
| M1-10 | 语法错误定位 | `if (` → `1:5: 意外的输入结束，期望 一个表达式`；`if (a {` → `1:7: 意外的 "{"，期望 ")"`。递归下降从**最内层**报错，位置仍然准（都指向输入结束/出问题的那个 token） | ✅ |

### 3.3 执行

| 编号 | 任务 | 验收标准 | 状态 |
|---|---|---|---|
| M1-11 | 环境与作用域链：函数作用域 + **块级作用域** + 暂时性死区（只有 `let`/`const`，无 `var`） | 闭包捕获外层变量；`{ let x = 1 }` 外面看不见；`console.log(x); const x = 1` → `ReferenceError` | ✅ |
| M1-13 | 调用栈与 `return`/`break`/`continue` 的信号传递 | 深递归 1000 层不崩（设递归深度上限并给出清晰报错） | ✅ |
| M1-14 | 类型转换：`+` 的数字/字符串分派、真值判断（`0` `''` `null` `undefined` `NaN` 为假）、`===` 的同值语义 | 单测：`1 + '2'` → `'12'`、`null` 为假、`NaN === NaN` 为 false | ✅ |
| M1-15 | 成员访问（**不实现原型链**）：只查自有属性，内置方法直接挂在对象或内置构造上 | `({}).toString()` 可调用；`a.__proto__` 为 `undefined` | ✅ |

### 3.4 内置对象

| 编号 | 任务 | 验收标准 | 状态 |
|---|---|---|---|
| M1-17 | `Object`（`keys` `values` `entries` `assign`） | 单测 | ✅ |
| M1-18 | `Array` 基础（`length` `push` `pop` `shift` `unshift` `indexOf` `join` `slice` `concat`） | 单测；`length` 赋值要能截断 | ✅ |
| M1-19 | `String` 基础（`length` `charAt` `indexOf` `substring` `toUpperCase` `toLowerCase` `trim`） | 单测，含中文（按 UTF-16 或 rune？→ **定 rune**，见风险 R2） | ✅ |
| M1-20 | `Math`（`round` `floor` `ceil` `abs` `max` `min` `random`） | `Math.random()` 落在 `[0,1)` | ✅ |
| M1-21 | `JSON.parse` / `JSON.stringify`（含 `undefined` 与循环引用的处理） | 循环引用抛 `TypeError: Converting circular structure to JSON` | ✅ |
| M1-22 | `console.log/error/warn`，输出到服务端日志并带请求 id + 文件:行 | 日志里能定位到脚本行 | ✅ |
| M1-23 | 全局函数：`Number()` / `String()` / `Array.isArray()` / `Object.keys()` | 单测：`Number("12")` → 12、`Number("x")` → NaN、`Array.isArray([])` → true | ✅ |

### 3.5 宿主桥接

| 编号 | 任务 | 验收标准 | 状态 |
|---|---|---|---|
| M1-24 | `Request`：`Method` `Path` `Query`（对象）`Headers` `Body`（字符串）`BodyJSON()` `Int(name, def)` | 端到端：POST JSON 能取到；`Request.Int("page", 1)` 参数缺失时返回 1 | ✅ |
| M1-25 | `Response`：`Json(v)` `Text(s)` `Ok(v)` `Fail(code, msg)` `Status(code)` `Header(k,v)` `Write(s)` | 端到端：`Fail(404, "x")` 返回 404 + `{"error":"x"}`；`Json` 自动设 `Content-Type` | ✅ |
| M1-26 | `Response` 默认值：`200`、`text/html; charset=utf-8` | 不调 `Status`/`Header` 也能正常返回 | ✅ |
| M1-27 | `db.query` / `db.one` / `db.exec`：参数绑定走 `?`；`db.one` 无结果返回 `null` | 端到端：`db.query("select * from t where id = ?", 1)`；`db.one` 查不到返回 `null` 而不是报错 | ✅ |
| M1-28 | `db.try(sql, ...params)`：返回 `[结果, 错误]`，错误对象带 `text` 与 `code`（SQLSTATE），**不抛异常** | 端到端：唯一约束冲突时 `err.code === "23505"`，脚本继续往下走并返回 409 | ✅ |
| M1-29 | 多库选择：`?db=` 或 cookie `godb_db`，默认 `godb` | 端到端：切库后 `db.query` 打到另一个库 | ✅ |
| M1-30 | 执行超时检查点（循环回边 + 函数调用），超时抛 `TimeoutError` | 端到端：`while(true){}` 5 秒后返回 500，进程不卡死 | ✅ |
| M1-34 | 对象式增删改：`db.insert(表, 对象或数组)` / `db.update(表, 新值, 条件)` / `db.delete(表, 条件)`；键名按「去下划线 + 忽略大小写」匹配列；条件只支持等值 | 端到端：`db.insert("departments", { name: "测试部" })` 返回新 id；键名对不上任何列时报错；`db.delete("departments", {})` 拒绝执行 | ✅ |

### 3.6 错误与可观测

| 编号 | 任务 | 验收标准 | 状态 |
|---|---|---|---|
| M1-31 | HTTP 500 响应体（JSON：`{error, message, file, line, col}`） | 端到端断言字段齐全 | ✅ |
| M1-32 | 控制台堆栈（模拟 V8 格式：`at func (file:line:col)`） | 嵌套调用时能看到完整调用链 | ✅ |
| M1-33 | 请求级日志：方法、路径、耗时、状态码、脚本文件 | 每条 `/app/*` 请求一行 | ✅ |

**M1 结束标志**：能写出并跑通下面这段真实脚本，且错误能定位到行号。

```js
const rows = db.query('select id, name from employees where dept_id = ?', Number(Request.Query.dept));
if (rows.length === 0) {
  Response.Status(404);
  Response.Write('no employee');
} else {
  Response.Header('Content-Type', 'application/json; charset=utf-8');
  Response.Write(JSON.stringify(rows));
}
```

---

## 四、M2：语法糖 + 模块化

> 空号说明：M2-01 / M2-02（块级作用域、TDZ）已并入 M1-11；M2-03（箭头函数）
> 已并入 M1-07 —— 它现在是**唯一的函数写法**，必须在 M1 就有；M2-04（模板插值）
> 也在 M1-07 完成。
>
> 提前的原因都一样：**手册里的示例代码要用到它们**。文档说 `const [row, err] = db.try(...)`
> 是错误处理的主力写法，语法层却不认识解构，就是把用户往墙上带。

| 编号 | 任务 | 验收标准 | 状态 |
|---|---|---|---|
| ~~M2-04~~ | 模板字符串 + `${}` 插值 —— **已并入 M1-07**：多行、`${a+b}`、嵌套模板（`` `${ `x${1}` }` ``）都能解析 | 单测覆盖 8 种 | ✅ |
| M2-05 | 解构的**进阶形态**：rest（`[a, ...rest]`）、默认值（`{a = 1}`）、嵌套（`{a: {b}}`）。（一层解构已并入 M1-08） | 单测 6 种形态 | ✅ |
| M2-06 | 可选链 `?.` 与空值合并 `??` | 端到端：`a?.b?.c` 在 `a` 为 null 时短路；`0 ?? 1` → `0`；`?.` 不能当赋值目标 | ✅ |
| M2-07 | 展开运算符 `...`：函数实参与数组字面量（**对象展开不做**，用 `Object.assign`） | `Math.max(...[1, 2])` → 2；`[...a, 99]` 能拼数组 | ✅ |
| M2-08 | 计算属性名 `{ [k]: v }`。（`{ x }` 简写已并入 M1-07；**方法简写不做**，函数一律用箭头函数） | 单测 | ✅ |
| M2-09 | `require(path)` + `module.exports` | 端到端：相对路径、省略 `.js`、`index.js` 回落；`module.exports` 可整体替换 | ✅ |
| M2-10 | 模块解析限制：不能跳出 `web/`、不支持 `node_modules` | 解析层返回 `ErrForbidden`（脚本里报「模块路径越界」）；裸模块名也拒 | ✅ |
| M2-11 | 模块缓存策略：**按请求隔离**（每个请求重新执行模块） | 端到端：同一请求内 `require` 两次只执行一次；两个请求之间 `let counter` 不共享 | ✅ |
| M2-12 | 循环依赖处理（返回半成品 exports，与 Node 一致） | 端到端：`a.js` ↔ `b.js` 不崩溃，后拿到的一方看到半成品 exports | ✅ |
| M2-13 | 数组方法补齐：`reverse` `splice` `flat`（`map`/`filter`/`reduce`/`forEach`/`find`/`findIndex`/`some`/`every`/`sort` 已并入 M1-18 —— 手册里已经承诺，不实现就写不出真实接口） | 单测；`sort` 已在 M1 落地：**必须传比较函数**，不传直接报错 | ✅ |
| M2-14 | 字符串方法补齐：`split` `replace`（仅字符串，不含正则） `slice` `padStart` `padEnd` `includes` `startsWith` `endsWith` `repeat` | 单测 | ✅ |
| M2-15 | 正则字面量：**不做**（设计文档已明确「不处理复杂的正则字面量」） | — | — |

**M2 结束标志**：能用 `require` 拆模块，写一个含列表 + 详情 + 新增三个接口的小应用。

> 已达成（2026-12-01）：`web/jsapp_run_test.go` 里 `TestJSAppRequire` 走通了
> 「脚本 → 相对路径 require → 模块 exports → 响应 JSON」整条链；
> 拆分方式见手册 §5.5。

---

## 五、M3：网络与进阶

| 编号 | 任务 | 说明 | 状态 |
|---|---|---|---|
| M3-01 | `fetch(url, opts)` 同步版 | 已实现：默认关；公网放行、内网（回环/私有/链路本地/组播/CGNAT）一律拒，白名单按 IP/CIDR/主机名放行；校验在拨号那一刻（防 DNS rebinding）；上限与超时可配 | ✅ |
| M3-02 | 事务 API：`db.begin()` / `tx.commit()` / `tx.rollback()` | 已实现：句柄复用 db 的方法；忘 commit / 报错 / 超时都会自动回滚并如实报错；事务内失败后 commit 直接报"已作废"（PG abort 语义）；手写 BEGIN/COMMIT 被拒 | ✅ |
| M3-03 | 批量插入辅助：`db.insertMany(table, rows)` | 已实现：`insertMany` 与 `db.insert(表, 数组)` 同一条路径；每行字段集合必须一致（否则报"第 N 行缺少字段 x"）；每 200 行一条 SQL | ✅ |
| M3-04 | AST 缓存优化（`mtime+size` 命中直接复用） | 已实现：`mtime+size` 命中直接复用；语法错误不缓存；进程级 512 条封顶 | ✅ |
| M3-05 | `.d.ts` 声明文件 + 示例工程 | 已实现：启动时生成 `<data>/web/gojs.d.ts`（带标记才刷新，用户改过就不碰）；`docs/gojs 示例工程/` 含 jsconfig + 三个接口 + 拆模块 + 事务 | ✅ |

---

## 六、横切关注点

| 类别 | 要求 |
|---|---|
| **安全** | 路径穿越防护（M0-07）、`require` 越界防护（M2-10）、SQL 只走绑定（M1-27）、无出网能力（M3 之前）、脚本无文件系统访问 |
| **资源** | 执行超时（M1-30）、递归深度上限、单请求响应体上限、脚本文件大小上限 |
| **可靠性** | 脚本 panic 不能打死进程（`recover` 包在 `Run` 外层）；一个脚本超时不影响其他请求 |
| **可观测** | 每条请求一行日志；错误带 文件:行:列；超时单独计数（监控页可看） |
| **测试** | 每个 M1/M2 条目配单测；M1 与 M2 结束时各有一组端到端脚本测试。**语义对照**：`tools/gojs_node_cmp.js` 同时跑 node 和 gojs 再 diff —— 纯靠读代码发现不了 `Math.round(-2.5)`（Go 是 -3、JS 是 -2）这类差别 |
| **文档** | README 新增「JS 应用」章节；`web/` 目录内附 `README.md` 与 3 个示例 |

---

## 七、风险清单

| 编号 | 风险 | 应对 |
|---|---|---|
| R1 | **语言细节返工**：`+` 的类型分派、`/` 的浮点语义、`sort` 的比较函数、数字格式化、强制分号的行号定位 | M1 一开始就把这些写成表驱动单测，先钉住再实现 |
| R2 | **字符串的"长度"是 UTF-16 还是 rune**：JS 里 `'😀'.length === 2` | 若按 rune 实现，`length` 与 `substring` 会和 JS 不一致。建议：`length` 按 UTF-16、`substring` 按 rune（牺牲一致性换可用性），并在文档写明 |
| R3 | **每请求新运行时的开销**：脚本复杂时解析成本累积 | AST 缓存（M3-04）+ 尽早压测 |
| R4 | **与表级 2PL 的冲突**：慢脚本持有表锁会阻塞全表 | 超出 M1 范畴，但要在 README 的「已知限制」里写明；配合 `maxConcurrent` 与监控页的等锁视图 |
| R5 | **纯手写的规模**：6000~9000 行，中途易失控 | 严格按 M1/M2 验收标准推进，每个里程碑可运行、可回滚 |
| R6 | **`/app/*` 无鉴权的暴露面** | 默认只监听 `127.0.0.1`（现有行为）；远程开启时在设置页给出显式警告 |

---

---

## 八、附录：远期候选（不在 M0~M3 范围）

| 想法 | 文档 | 为什么现在不做 |
|---|---|---|
| 链式查询（`db.from("t").where(u => u.age > 100)`）、lambda 条件、LEFT JOIN | [gojs 链式查询设计（远期）](./gojs%20链式查询设计（远期）.md) | 约 1650 行（两表版），属 ORM 范畴；边界一旦放开就是 `groupBy`/子查询；与「学过 C 的人半天上手」的定位有张力 |
| 多表 JOIN 超过两张 | 同上 | 字段怎么对应，看 SQL 比数 lambda 参数清楚 |
| 在线编辑器 | — | 控制台只做只读的「JS 应用」页，编辑在外部编辑器 |

链式查询里**已经落地的那一半**是「对象式增删改」（M1-34）：它不需要 AST 翻译，
只做「对象键 → 列名」的映射，解决了拼 SQL 时列名与值错位的问题，实现成本约 150 行。

## 九、建议的推进顺序

1. **M0 全做**（一天量级），先让 `/app/index` 能跑通，路径安全钉死。
2. **M1 按 3.1 → 3.2 → 3.3 → 3.4 → 3.5 → 3.6 顺序**，每完成一小节就跑一次单测 + 一个示例脚本。
3. **M1 结束做一次端到端验收**（跑上面那段真实脚本），通过后再进 M2。
4. M2 内部没有强依赖，可随时按需插入。

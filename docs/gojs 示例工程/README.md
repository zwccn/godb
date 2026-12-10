# gojs 示例工程

三个接口 + 一个共用模块，演示 gojs 里**一整套**日常写法：查表、分页、详情、
写入事务、错误码、拆模块。代码本身就是要抄走的东西，注释写的是"为什么这么写"。

```
jsconfig.json          编辑器配置（找 gojs.d.ts，开 checkJs）
cors.json              路由级跨域规则（脚本零改动，见下）
lib/reply.js           统一响应：ok / fail / fromDBError
api/topics.js          列表 + 分页 + 搜索   GET  /app/api/topics
api/topics-page.js     同上，改用 db.from   GET  /app/api/topics-page
api/employees-lambda.js  列表（lambda 条件 + 投影）  GET /app/api/employees-lambda
api/topics-join.js     两表 leftJoin + toList      GET /app/api/topics-join
api/topics-join3.js    三表 leftJoin + toList      GET /app/api/topics-join3
api/topics-group.js    分组统计（groupBy/having）  GET /app/api/topics-group
api/topic.js           详情                 GET  /app/api/topic?id=3
api/topic-create.js    新增（含事务）       POST /app/api/topic-create
```

## 列表接口的两种写法（`topics.js` vs `topics-page.js`）

两个文件是**同一个接口**，故意用两种写法，方便对照着挑：

| | `topics.js`（手拼 where） | `topics-page.js`（`db.from`） |
|---|---|---|
| 条件写在哪 | 字符串拼接，`let where = ""` 再往后加 | 一串联式调用，条件攒在构造器里 |
| count 与取数 | 两段 SQL 各写一遍 where，容易改了一处忘另一处 | `page()` 内部用**同一份**条件先数后取 |
| 参数 | `...args` 展开两次 | 跟着 `?` 就地给 |
| 条件要不要拼 | 判断"前面有没有条件"再决定加不加 | 在 JS 里 `if` 选链条（构造器不可变） |
| 「A 或 B」再 且 C | 手动加括号，少一层就错 | `where(A).orWhere(B).where(C)`，or 组自动括起来 |

值仍然走 `?` 绑定，两种写法的注入面一样。挑顺手的即可 —— 简单查询 `db.query`
一句话就够，条件三五个再上 `db.from`。

## 怎么用

1. 把本目录**里面的内容**复制到 `<数据目录>/web/default/`（主站点的脚本根；
   副站点就换成 `web/<站点名>/`，见手册 §4.13）：

   ```
   <data>/web/default/jsconfig.json
   <data>/web/default/lib/reply.js
   <data>/web/default/api/topics.js
   <data>/web/default/api/topics-page.js
   <data>/web/default/api/employees-lambda.js
   <data>/web/default/api/topics-join.js
   <data>/web/default/api/topics-join3.js
   <data>/web/default/api/topics-group.js
   <data>/web/default/api/topic.js
   <data>/web/default/api/topic-create.js
   ```

2. `gojs.d.ts` 不用单独拷 —— godb 启动时已经写在 `<data>/web/default/gojs.d.ts`
   （示例里的 `jsconfig.json` 就是指向它）。用 VS Code 打开 `web/default/` 目录，
   `Response.`、`db.` 敲一半就有补全，参数写错会标红。

3. 建表（在控制台的 SQL 编辑器里执行一次）：

   ```sql
   create table topics (
       id serial primary key,
       title varchar(200) not null,
       body text,
       created_at timestamp default now()
   );
   ```

4. 试：

   ```
   curl http://127.0.0.1:8080/app/api/topics?page=1&size=5
   curl -X POST http://127.0.0.1:8080/app/api/topic-create -d '{"title":"第一篇","body":"..."}'
   curl http://127.0.0.1:8080/app/api/topic?id=1
   ```

## 跨域：写在 cors.json，不碰脚本

只给某些接口开跨域，最省事的做法是 `cors.json`（示例里的那份）：

```json
{
  "rules": [
    { "path": "api/partner", "origins": ["https://partner.example.com"] },
    { "path": "api/*", "origins": ["*"] }
  ]
}
```

- `path` 是 URL 里 `/app` 之后的部分，**不带 `.js`**
- 结尾 `*` = 前缀匹配（任意深度），否则精确匹配
- 多条命中时**最具体的那条赢**：可以用 `api/*: ["*"]` 放开整目录，再用
  `api/admin: ["https://a.com"]` 把其中一个收紧
- 改完保存即生效；写坏了只影响这段配置，业务照跑

脚本文件里**一个字都不用写**，预检由宿主在跑脚本之前答完。

## 另一种写法：路径参数

`api/topic.js?id=3` 是"查询串传参"。如果你更喜欢 REST 风格的 `/app/api/topics/3`，
把文件名写成一个方括号占位即可：

```
web/api/topics/[id].js        →  /app/api/topics/3   （Request.Params.id === "3"）
```

规则只有两条：**精确文件优先**（有 `topics/3.js` 就走它），**参数只吃最后一段**
（`/topics/3/comments` 做不到，用 `?topicId=3`）。两种写法没有对错，
代码里统一一种就行 —— 混着写会让前端猜不出 URL 该长什么样。

## 这几个文件在教什么

| 写法 | 出现在哪 | 为什么 |
|---|---|---|
| `Request.Int("page", 1)` | topics.js | 查询参数都是字符串，直接算会得到 `"1" + 1 = "11"` |
| `Math.min(50, ...)` | topics.js | 不夹上限，`?size=100000` 就是一次全表拉取 |
| `q ?? ""` | topics.js | 没传参数时是 `null`，`trim()` 会崩 |
| `?...` 与 `??` | topics.js | 处理"这一层可能没有"的字段，比一串 if 短 |
| `db.try` + `err.code` | topic-create.js | 没有 try/catch，唯一约束冲突要靠返回值判断 |
| `tx.rollback()` | topic-create.js | 事务里出错必须显式回滚，否则错误会串成两条 |
| `module.exports` | lib/reply.js | 状态码和形状只写一遍 |
| `// @cors https://a.com` | 任意脚本顶部 | 只给这一个接口开跨域：一行注释，脚本里零代码 |
| `Response.Cors(...)` | 任意脚本 | 名单要运行时才算得出来时用它；预检自动收场，不用 if/return |
| `db.from(...).page(p, size)` | topics-page.js | 计数和取数用同一份条件，页码不会和总条数对不上 |
| `if (cond) { q = q.where(...) }` | topics-page.js | 动态筛选：条件为假时那段 SQL 根本不存在，索引照用 |
| `orWhere(...)` | topics-page.js | 「标题命中 或 正文命中」—— 连着写的 or 会整组括起来，前面的过滤条件不被吃掉 |
| `.where((e) => e.deptId === dept)` | employees-lambda.js | 条件写成表达式：列名核对、外部变量直接用、编辑器有补全 |
| `.select((e) => ({ id: e.id }))` | employees-lambda.js | 投影：键就是输出列名，拼错列名立刻报 |
| `.leftJoin((t, c) => t.categoryId === c.id)` | topics-join.js | 两表；列必须带参数前缀，toList 按表名分组、没匹配给 null |
| `.leftJoin((t,c,a)=>…).leftJoin((t,c,a)=>…)` | topics-join3.js | 三表；from 列全部表，每次全参 lambda 只写一个 on；toList 按三张表名分组 |
| `.groupBy("created_at").count("n")` | topics-group.js | 分组统计：默认列是分组列 + 聚合列；having 在分组后过滤 |

## 别踩的坑

- **事务要短**：godb 是表级 2PL，`db.begin()` 之后整张表被锁住，
  直到 `commit()`/`rollback()`（或脚本超时 5 秒）。别在事务里做网络请求。
- **忘写 commit**：脚本结束时还有未结束的事务，会**自动回滚并返回 500** ——
  不会"悄悄存了一半"。
- **`/app/*` 不鉴权**：这几个接口默认谁能访问 8080 谁就能调。要鉴权就在
  `lib/reply.js` 里加一个 `checkAuth(Request)`，别在每个脚本里重复。

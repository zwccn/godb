# gojs 链式查询设计（远期）

> **本文已归档，是设计存档，不是待办清单。**
> 这里描述的形态**已经实现并在用**：lambda 条件 `where(u => u.age > 100)`、两表
> `leftJoin` + `toList()` 分组，代码和测试都已落地。本文保留当初的取舍推导，
> 方便以后想知道「为什么是这个 API 形状」时查得到。
> 现在的写法见 [操作手册](./gojs%20语法与操作手册.md) §4.3；本文下方「如果
> 要做的 API / 翻译规则 / 难点」都是当时的设计稿，读的时候要当成历史记录。

> **现状（2026-12 更新）**：链式查询已完整落地：
>
> - 单表 `db.from`（手册 §4.3.1）：SQL 片段、条件对象、lambda 三种条件写法；
>   列名由 catalog 核对、值一律 `?` 绑定；
> - lambda 条件（§4.3.2）：读 AST 翻译成 SQL，实现在 `web/jsapp_lambda.go`；
> - 两表 `db.from("a", "b")` + `leftJoin` + `toList()` 分组（§4.3.2），
>   实现在 `web/jsapp_join.go`；
> - 构造器主体在 `web/jsapp_query.go`，测试在 `web/jsapp_{lambda,join}_test.go`。
>
> 和本文当初设计的差异：**没有做 `groupBy`**（两表 `toList` 只分组不聚合，
> 一对多会得到多行），其余 API 形状基本一致。当时估的工作量
> （净代码约 1100 行不含 JOIN / 1545 行含 JOIN）见
> [gojs lambda 链式查询（实施方案）](./gojs%20lambda%20链式查询（实施方案）.md)，
> 实际落地的三个文件合计约 1430 行。

## 一、为什么降级

| 理由 | 说明 |
|---|---|
| 工作量大 | 单表链式 ~1300 行 + 多表 JOIN ~1250 行，比整个语言核心（M1 1600 行）还大 |
| 边界会扩散 | 一旦支持 JOIN，紧跟着就是 `groupBy`、子查询、`union`、`having`，最后变成半个 ORM |
| 与定位有张力 | 目标是「学过 C 的人半天上手」。`from(a, b).leftJoin((a, b) => ...)` 已经要数参数对第几张表 |
| `db.query` 已经够用 | 复杂查询写 SQL 本来就比链式清楚，字段对应关系一眼能看出来 |

**决定**：增删改用「对象式」（已在手册 §4.4 落地，不需要 AST）；查询保持 `db.query` 写 SQL。

## 二、如果要做，API 长这样

```js
// 单表
db.from("users")
  .where((u) => u.age > 100 && u.active === true)
  .orderBy((u) => u.salary, "desc")
  .limit(20)
  .all();

// 两表
db.from("topic", "category")
  .leftJoin((a, b) => a.categoryId === b.id)
  .where((a, b) => b.id > 0)
  .toList();
```

生成的 SQL：

```sql
select a.id as a__id, a.title as a__title,
       b.id as b__id, b.name as b__name
  from topic a
  left join category b on a.category_id = b.id
 where b.id > ?
 order by a.salary desc
 limit 20
```

`toList()` 不传 lambda，直接按表名分组：

```js
[
  {
    topic:    { id: 1, title: "问答" },
    category: { id: 5, name: "技术" },   // LEFT JOIN 没匹配到 → null
  }
]
```

## 三、翻译规则

`where` / `leftJoin` 收到的是箭头函数对象。它**不执行**，只读 AST。

| JS 表达式 | SQL |
|---|---|
| `u.age` | 列 `age` |
| `u.age > 100` | `age > ?`（100 进参数） |
| `u.a && u.b` | `a AND b` |
| `u.a \|\| u.b` | `a OR b` |
| `!u.active` | `NOT active` |
| `u.name === "张"` | `name = ?` |
| `u.age !== null` | `age IS NOT NULL` |
| 闭包变量 `min` | 调用时求值，绑成参数 |

**列 vs 值的判定**：lambda 参数后面跟的成员 = 列；其它标识符 = 闭包变量，求值后当参数。

## 四、三个实现难点

**① 列名归一化匹配**

JS 写 `a.categoryId`，库里是 `category_id`。规则：两边都「去掉下划线 + 转小写」再比对
（`categoryid` == `categoryid`）。唯一命中用真实列名，多个命中报「列名有歧义」，零命中报
「topic 没有这个列，你是不是想写 xxx」。

**② LEFT JOIN 的空行判定**

没匹配到时，`b.*` 全列都是 null。要返回 `category: null` 而不是 `{ id: null, name: null }`。
判定：**看这张表的主键是否为空**。需要从 catalog 取主键信息。

**③ JOIN 的目标表对应**

第 N 个 `leftJoin` 就是 `from` 里的第 N+1 张表，不靠条件推断。
条件里不能引用尚未 join 的表 —— 构建时校验，报错。

## 五、必须守住的边界

- **最多两表**。三表以上回去写 SQL（字段怎么对应，看 SQL 比数参数清楚）
- **表达式白名单**：只支持比较、逻辑、字面量、闭包变量。函数调用、正则、`in` 之外的一切
  都报「where 里只支持比较和逻辑运算，复杂的请用 db.query」
- **只生成参数化 SQL**，任何值都不拼进字符串
- **不提供 `groupBy` / `having` / 子查询**

## 六、工作量

| 部分 | 估计 |
|---|---|
| 表达式 AST → SQL 翻译器 | ~500 行 |
| catalog 元数据接入（列名、类型、主键） | ~200 行 |
| 链式 API 宿主对象 | ~300 行 |
| 结果分组（按别名拆列 + 空行判定） | ~250 行 |
| 测试 | ~400 行 |
| **合计** | **~1650 行** |

（两表版；若放开任意表数，再加 ~900 行）

## 七、做之前要回答的问题

1. 用户真的会用吗？写 `db.query("select ... join ...")` 已经很直观，链式省下的是「字符串拼错」，
   但 `db.from(...).leftJoin(...)` 的学习成本也不低。
2. 只做单表（不带 JOIN）够不够？单表链式的价值主要是「字段有校验 + 不注入」，这部分
   `db.insert/update/delete` 那套对象映射已经覆盖了大半。
3. 如果做，是不是应该先做 `.d.ts`（让编辑器能补全列名），再考虑链式语法？

**结论：先做 M1~M3，这份文档搁置。**

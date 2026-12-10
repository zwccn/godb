// 分组统计：GET /app/api/topics-group
//
// 按创建日期分组，统计每天发了多少篇。topics 表只有一个数值列 id，
// 这里用 count 就够；换成有金额列的表，再加 sum("amount", "total") 即可。
//
// 几个点：
//   1. groupBy 用列名字符串（会核对），也可以写 groupBy((t) => t.createdAt)
//   2. 不调 select 时，默认列是「分组列 + 聚合列」，正好一组一行
//   3. having 是分组**之后**的过滤；想先滤行用 where（看下面注释掉的那行）
//   4. 分组后无参 count() 会报错 —— 每组行数要写 count("n")

const reply = require("../lib/reply");

const rows = db.from("topics")
    // .where("id > ?", 0)                  // 分组之前滤行
    .groupBy("created_at")
    .count("n")
    .having("count(*) > ?", 0)
    .orderBy("created_at", "desc")
    .all();

reply.ok({ groups: rows.length, rows: rows });

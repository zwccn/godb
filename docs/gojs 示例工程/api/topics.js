// 列表 + 分页：GET /app/api/topics?page=2&size=10&q=入门
//
// 三个要点：
//   1. 查询参数都是字符串，数字要用 Request.Int / Number 转
//   2. 分页的两个数字要先夹到合理范围，否则 size=100000 会一次拉全表
//   3. 计数与取数用同一个 where，否则"共 53 条"和列表对不上

const reply = require("../lib/reply");

const page = Math.max(1, Request.Int("page", 1));
const size = Math.min(50, Math.max(1, Request.Int("size", 10)));
const q = (Request.Query.q ?? "").trim();

// 搜索条件：有 q 才加 like，没有就查全部。
// 注意这里是"拼 SQL 片段"的少数正当场景 —— 片段是我们自己写的常量，
// 值仍然走 ? 绑定，用户输入永远进不了 SQL 文本。
const where = q === "" ? "" : " where title like ?";
const args = q === "" ? [] : ["%" + q + "%"];

const total = db.one("select count(*) as n from topics" + where, ...args).n;
const rows = db.query(
    "select id, title, created_at from topics" + where + " order by id desc limit ? offset ?",
    ...args, size, (page - 1) * size
);

reply.ok({
    total: total,
    page: page,
    size: size,
    pages: Math.ceil(total / size),
    rows: rows
});

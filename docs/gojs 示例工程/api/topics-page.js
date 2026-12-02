// 列表 + 分页 + 搜索：GET /app/api/topics-page?page=2&size=10&q=入门&body=1
//
// 和 api/topics.js 是同一个接口的另一种写法：那边手拼 where 字符串、再把参数
// 展开两遍（count 一次、取数一次），条件一多就容易漂。这里换成 db.from：
//
//   1. 条件攒在一处，count 与取数**共用同一份**（page() 内部先数后取）
//   2. 值仍然走 ? 绑定，用户输入进不了 SQL 文本
//   3. 「标题命中 或 正文命中」用 orWhere：连着写的 or 会整组括起来，
//      前面那条 `body = 1` 的过滤仍然是「并且」，不会被 or 吃掉

const reply = require("../lib/reply");

const page = Math.max(1, Request.Int("page", 1));
const size = Math.min(50, Math.max(1, Request.Int("size", 10)));
const kw = (Request.Query.q ?? "").trim();
const onlyWithBody = Request.Int("body", 0) === 1;

let q = db.from("topics")
    .select("id", "title", "created_at")
    .orderBy("id", "desc");
if (onlyWithBody) {
    q = q.where("body is not null");
}

// 没有关键字就整段跳过，所以不用写 `let where = ""` 再判空
const withSearch = kw === ""
    ? q
    : q.where("title like ?", "%" + kw + "%")
       .orWhere("body like ?", "%" + kw + "%");

const p = withSearch.page(page, size);   // { rows, total, page, size, pages }

reply.ok({
    total: p.total,
    page: p.page,
    size: p.size,
    pages: p.pages,
    rows: p.rows
});

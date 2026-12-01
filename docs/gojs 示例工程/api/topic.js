// 详情：GET /app/api/topic?id=3
//
// 要点：查不到要回 404 而不是"200 + null" —— 前者让前端能区分
// "没有这条"和"接口出错了"，后者会让人在页面上渲染一片空白还不知道为什么。

const reply = require("../lib/reply");

const id = Request.Int("id", 0);
if (id <= 0) {
    reply.fail(400, "缺少 id，或者 id 不是数字");
    return;
}

const row = db.one("select id, title, body, created_at from topics where id = ?", id);
if (row === null) {
    reply.fail(404, "没有 id 为 " + id + " 的条目");
    return;
}

reply.ok(row);

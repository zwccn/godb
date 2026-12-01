// 新增：POST /app/api/topic-create  {"title":"...","body":"..."}
//
// 演示事务：插一条 + 更新计数必须一起成功。
// 这里的事务很短（两条语句就 commit），锁只持续几毫秒 ——
// godb 是表级锁，事务写长了就是在堵别人。

const reply = require("../lib/reply");

const body = Request.BodyJSON();
if (body === null) {
    reply.fail(400, "请求体不是合法 JSON");
    return;
}

const title = (body.title ?? "").trim();
if (title === "") {
    reply.fail(400, "title 不能为空");
    return;
}

const tx = db.begin();

// try 的结果形状取决于语句有没有返回列：
//   - 带 returning → **行数组**（哪怕只有一行，也是数组）
//   - 不带 returning → 影响行数（数字）
// 这里要拿新 id，所以用 returning，然后取 rows[0]。
const [rows, err] = tx.try(
    "insert into topics (title, body) values (?, ?) returning id",
    title, body.body ?? ""
);
if (err !== null) {
    // 出错必须显式回滚：否则这条事务一直开着，脚本结束时会被自动回滚，
    // 响应里就会同时出现"插入失败"和"事务未提交"两条错误，把真正的原因盖住。
    tx.rollback();
    reply.fromDBError(err);
    return;
}

tx.commit();

// 计数表：**提交之后**再做。
//
// 这里踩过一个坑：一开始把它写在 tx 里，还用 try 兜着"表不存在就忽略"。
// 结果整个事务作废 —— 事务里任何一条语句失败，PG（以及 godb）都会把整个
// 事务标记成 aborted，后续语句全部被拒，COMMIT 被当成 ROLLBACK。
// 所以：**事务里不要有"允许失败"的语句**；而且 db.begin() 之后所有 db.xxx
// 都在这条事务里（同一个会话），想"跳到事务外"只能等 commit 之后。
db.try("update topic_stats set total = total + 1 where name = 'topics'");

reply.ok({ id: rows[0].id, title: title });

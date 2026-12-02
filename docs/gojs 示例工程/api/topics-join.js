// 两表查询：GET /app/api/topics-join?only=1
//
//   GET /app/api/topics-join          → 全部主题，没分类的 category 为 null
//   GET /app/api/topics-join?only=1   → 只要匹配上分类的（右表列判空）
//
// 边界（刻意收窄，见手册 §4.3.2）：
//   - 只有两张表、一次 left join；三表以上写 SQL
//   - 列必须带参数前缀（t.title），裸列名归哪张表只能猜
//   - toList 不聚合：一对多就是多行

const only = Request.Int("only", 0) === 1;

let q = db.from("topics", "categories")
    .leftJoin((t, c) => t.categoryId === c.id);
if (only) {
    q = q.where((t, c) => c.id !== null);
}
const list = q.orderBy((t) => t.id, "desc").toList();

Response.Ok({ count: list.length, rows: list });

// 需要的数据结构（控制台里执行一次）：
//   create table categories (id serial primary key, name varchar(50));
//   create table topics (id serial primary key, title varchar(200),
//                        body text, category_id int4);
//   insert into categories (name) values ('技术'), ('闲聊');
//   insert into topics (title, category_id) values
//       ('如何入门', 1), ('随便聊聊', 2), ('还没归类', null);

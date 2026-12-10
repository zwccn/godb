// 三表查询：GET /app/api/topics-join3
//
//   from 里列全部表，写两次 leftJoin —— 每次都传全部三个参数、只写一个 on：
//   第 1 次挂到第 2 张表（categories），第 2 次挂到第 3 张表（authors）。
//   toList() 按真实表名分组，没匹配到的表整组给 null。
//
// 规则和边界见手册 §4.3.2。一次最多 8 张表，再多请写 db.query。

const list = db.from("topics", "categories", "authors")
    .leftJoin((t, c, a) => t.categoryId === c.id)   // topics ↔ categories
    .leftJoin((t, c, a) => t.authorId === a.id)     // topics ↔ authors
    .orderBy((t) => t.id, "desc")
    .toList();

Response.Ok({
    count: list.length,
    rows: list.map((r) => ({
        title: r.topics.title,
        category: r.categories === null ? null : r.categories.name,
        author: r.authors === null ? null : r.authors.name
    }))
});

// 需要的数据结构（控制台里执行一次，含两表查询示例里的 categories / topics）：
//   create table categories (id serial primary key, name varchar(50));
//   create table authors   (id serial primary key, name varchar(50));
//   create table topics (id serial primary key, title varchar(200),
//                        body text, category_id int4, author_id int4);
//   insert into categories (name) values ('技术'), ('闲聊');
//   insert into authors (name) values ('张三'), ('李四');
//   insert into topics (title, category_id, author_id) values
//       ('如何入门', 1, 1), ('随便聊聊', 2, 2), ('还没归类', null, null);

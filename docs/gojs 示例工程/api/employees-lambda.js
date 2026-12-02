// 列表 + 分页 + 搜索（lambda 写法）：GET /app/api/employees-lambda?page=2&dept=1&q=张
//
// 和 api/topics.js 是同一类接口，但条件写成箭头函数：
//   - 列名由表结构核对，写错当场报错（还带"是不是想写 xxx"）
//   - 外部变量可以直接用，`floor` 在外面算一次就行
//   - whereIf 第一个参数仍是普通 JS 条件，为假时整段跳过
//   - gojs 没有 undefined，空值统一用 null
//
// 需要示例数据：控制台里执行
//   create table employees (id serial primary key, name varchar(20) not null,
//                           dept_id int4, salary numeric(10,2), active boolean);

const page = Math.max(1, Request.Int("page", 1));
const size = Math.min(50, Math.max(1, Request.Int("size", 20)));
const dept = Request.Int("dept", 0);
const kw = (Request.Query.q ?? "").trim();
const floor = 3000;          // 底线薪资：外部变量，lambda 里可以直接比

const q = db.from("employees")
    .select((e) => ({ id: e.id, name: e.name, dept: e.deptId, salary: e.salary }))
    .whereIf(dept > 0, (e) => e.deptId === dept)
    .whereIf(kw !== "", (e) => e.name.includes(kw))
    .where((e) => e.salary >= floor && e.active === true)
    .orderBy((e) => e.salary, "desc");

const p = q.page(page, size);

Response.Ok({
    total: p.total,
    page: p.page,
    size: p.size,
    pages: p.pages,
    rows: p.rows,
    // 排查用：filters/debug 时打开就能看到真正执行的 SQL（值已绑定）
    sql: Request.Int("debug", 0) === 1 ? q.sql() : null
});

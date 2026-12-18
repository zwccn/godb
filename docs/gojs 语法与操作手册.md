# gojs 语法与操作手册

> **状态：已实现（v1.34，2026-12-11）** —— 手册里写的 API 全部可运行，M0~M8 已完成。
> 逐条进度与"砍掉了什么"看 [gojs 实施任务清单](./gojs%20实施任务清单.md)；
> 能跑通的完整例子在 [gojs 示例工程](./gojs%20示例工程/)。
> 每次改了什么见文末「附录 A · 改动记录」。

## 一、gojs 是什么

贴在 godb 里的脚本运行时。你把 `.js` 文件放进某个站点目录（`web/<站点>/`）里，它就是一个 HTTP 接口。

**给写过 C 的人看的**：变量、`if`、`for`、函数、返回值 —— 形状几乎一样。没有指针、没有内存管理、没有头文件。
**给写过 JS 的人看的**：是一门精简过的 JS。**只有一种写法能做一件事**，所以不用纠结"用哪种风格"。

三条铁律：

1. **一切同步**：`db.query(...)` 直接返回结果数组，不需要回调或等待。
2. **一个请求一个运行时**：请求之间不共享任何变量。
3. **每种意图只有一种写法**：一种变量声明、一种函数、一种判等。

## 二、快速开始

### 2.1 目录

```
<数据目录>/
  web/
    default/               ← 站点目录（每个站点一套；见 §4.13）
      index.js             ← /app/index
      api/
        employees.js       ← /app/api/employees
        users/[id].js      ← /app/api/users/42（[id] 是路径参数）
      lib/
        util.js            ← 不给 URL，只给 require 用
      wwwroot/             ← 这个站点的静态文件
        index.html         ← /
        css/app.css
      db.js                ← 库白名单 / 默认库 / 别名（见 §4.5）
      gojs.d.ts            ← 编辑器补全（启动时自动生成）
      jsconfig.json        ← 让编辑器把站点目录当 JS 工程
    blog/                  ← 另一个站点，同结构，跑在它自己的端口上
  db/<库名>/               ← 非默认库的数据目录（默认库直接放在 <数据目录> 根下）
```

`web/<站点>/` 是接口，`web/<站点>/wwwroot/` 是页面与资源：
前者会被**执行**，后者只会被**原样发出去**。

### 2.2 路由

下表省略站点目录：实际文件都在 `web/<站点>/` 下（主站点是 `web/default/`，见 §4.13）。

| URL | 执行的文件 |
|---|---|
| `/app/index` | `web/<站点>/index.js` |
| `/app/api/employees` | `web/<站点>/api/employees.js` |
| `/app/api/employees.js` | 同上（多写后缀也行） |
| `/app/api/users/42` | `web/<站点>/api/users/[id].js`（`Request.Params.id === "42"`） |
| `/app/../config.json` | **403**（不许跳出站点目录） |
| `/app/nothing` | 404 |
| `/wwwroot/logo.png` | `web/<站点>/wwwroot/logo.png`（原样返回，不执行） |

`/app/*` 只执行脚本；静态文件在 `/wwwroot/*`（见 §4.10）。

精确文件优先于参数文件：同时有 `users/42.js` 和 `users/[id].js` 时，
`/app/api/users/42` 走前者。

参数只支持**最后一段**（一个 `[...].js` 只吃一段）。参数在中间的情况
（`/users/42/posts`）现在做不到 —— 改用查询串写 `/app/api/posts?userId=42`，
SQL 一样能走索引，路由也不用学新规则。

### 2.3 第一个脚本

`web/<站点>/index.js`（下文示例都省略站点目录，路径相对站点根）：

```js
Response.Text("hello from gojs");
```

访问 `http://127.0.0.1:8080/app/index` 就能看到。改完保存，下次请求即生效，不用重启。

## 三、语言

### 3.1 变量

两种声明：`const`（不再重新赋值）和 `let`（可以改）。**每行以分号结尾**。

```js
let count = 0;
const name = "张伟";

count = count + 1;      // 可以
name = "李四";           // 报错：const 不能重新赋值
```

`const` 约束的是"这个名字不再指向别处"，对象内容仍可修改：

```js
const user = { name: "张伟" };
user.name = "李四";      // 可以
user = {};               // 报错
```

变量都是块级作用域，在声明之前使用会报错：

```js
if (true) {
    const inside = 1;
}
console.log(inside);     // 报错：inside 没有定义
```

### 3.2 类型

只有以下几种：

| 类型 | 例子 | 说明 |
|---|---|---|
| 空 | `null` | 只有这一个"空" |
| 布尔 | `true` `false` | |
| 数字 | `1` `1.5` `-0` `NaN` | 统一是双精度浮点 |
| 字符串 | `"abc"` `` `共 ${n} 条` `` | 双引号或反引号 |
| 数组 | `[1, 2, 3]` | |
| 对象 | `{ id: 1 }` | |
| 函数 | `(a) => a + 1` | |

**没有 `undefined`**。所有"没有值"的情况都是 `null`：访问对象不存在的字段、函数没写 `return`、
`db.one` 查不到行，取到的都是 `null`。

判断要写 `===`：

```js
if (user.name === null) {
    user.name = "未命名";
}
```

数字和字符串：

```js
let s = "abc";                    // 双引号
let t = `共 ${count} 条`;          // 模板字符串，${} 里可以是表达式
let n = Number("12");             // 字符串转数字
let s2 = String(12);              // 数字转字符串
```

### 3.3 运算符

| 类别 | 运算符 |
|---|---|
| 算术 | `+` `-` `*` `/` `%` `**` |
| 比较 | `===` `!==` `<` `>` `<=` `>=` |
| 逻辑 | `&&` `\|\|` `!` |
| 位运算 | `&` `\|` `^` `~` `<<` `>>` `>>>` |
| 赋值 | `=` `+=` `-=` `*=` `/=` `%=` `&=` `\|=` `^=` |
| 自增 | `++` `--` |
| 条件 | `a ? b : c` |

位运算和 C 的优先级一样（`&` 比 `===` 松、比 `&&` 紧），`**` 是右结合。

判等**只有 `===` 和 `!==`**（没有 `==`）：类型不同就是不等，不做隐式转换。

```js
1 === "1";     // false
null === null; // true
NaN === NaN;   // false（NaN 和谁都不等）
```

`+` 遇到字符串就是拼接，遇到数字就是相加：

```js
1 + 2;        // 3
1 + "2";      // "12"
```

**可选链 `?.` 与空值合并 `??`** —— 处理"可能没有这一层"的数据，比一串 `if` 短：

```js
const name = row.user?.profile?.name;   // 任意一层是 null 就是 null，不报错
const page = Request.Query.page ?? "1"; // 只有 null 才取右边（0 和 "" 都保留）
```

`?.` 一旦短路，**整条链都不做**：`a?.b.c.d` 在 `a` 是 null 时得到 null，
不会因为后面那几个点而崩。它不能当赋值目标（`a?.b = 1` 会报错）。

### 3.4 控制流

和 C 一样，**花括号必写**：

```js
if (count > 10) {
    console.log("多");
} else if (count > 0) {
    console.log("少");
} else {
    console.log("没有");
}

for (let i = 0; i < rows.length; i++) {
    console.log(rows[i].name);
}

// while 和 switch 不在关键字表里，写出来会提示替代写法：
for (; count > 0;) {          // while (count > 0)
    count--;
}

if (Request.Method === "GET") {       // switch / case
    console.log("读");
} else if (Request.Method === "POST") {
    console.log("写");
} else {                              // default
    console.log("其他");
}
```

`while` 用 `for (; 条件;)` 代替（三段都可以省略），`switch/case/default` 用
`if / else if / else` 链代替。gojs 的 `switch` 本来就不支持贯穿，换成 if 链不丢能力。


### 3.5 函数

**唯一的函数写法是箭头函数**：

```js
const add = (a, b) => a + b;                    // 单个表达式，直接是返回值
const area = (w, h) => w * h;

const handle = (req) => {                        // 多行逻辑用花括号 + return
    let total = 0;
    for (let i = 0; i < req.rows.length; i++) {
        total = total + req.rows[i].salary;
    }
    return total;
};
```

没有 `function` 关键字，没有 `this`，没有函数提升（**先定义，后调用**）。

因为不需要 `this`，函数从对象里取出来单独调用也不会出问题：

```js
const handlers = {
    list: () => db.query("select id, name from employees"),
    count: () => db.one("select count(*) as n from employees").n
};

const rows = handlers.list();     // 正常
const f = handlers.count;         // 取出来
const n = f();                    // 也正常
```

可变参数用 `...`：

```js
const sum = (first, ...rest) => { ... };   // rest 是剩下的参数，一个数组
sum(1, 2, 3);                              // first=1, rest=[2,3]
```

### 3.6 数组

```js
let a = [1, 2, 3];

a.length;          // 3
a[0];               // 1
a.push(4);          // 末尾追加，返回新长度
a.pop();            // 弹出末尾
a.indexOf(2);       // 1（找不到返回 -1）
a.join(",");        // "1,2,3"
a.slice(1, 3);      // [2, 3]（不修改原数组）

a.map((x) => x * 2);              // 每个元素变换
a.filter((x) => x > 1);           // 过滤
a.find((x) => x === 2);           // 找第一个，找不到返回 null
a.reduce((sum, x) => sum + x, 0); // 累计
a.sort((x, y) => x - y);          // 排序，必须给比较函数
a.reverse();                      // 就地反转（返回同一个数组）
a.concat([4, 5]);                 // 拼接，返回新数组
a.splice(1, 2, "x");              // 从下标 1 起删 2 个，插入 "x"，返回被删的
[1, [2, [3]]].flat();             // 展开一层；flat(2) 展两层
a.includes(2);                    // 有没有；注意 [NaN].includes(NaN) 是 true
a.toString();                     // "1,2,3"
```

字符串常用方法（下标按**字符**算，中文不会被切开）：

```js
s.length;                  // 字符数
s.indexOf("b");            // 位置，找不到返回 -1
s.substring(0, 10);        // 取一段（顺序反了会自动交换）
s.slice(0, 10);            // 取一段（顺序反了给空串，和 substring 不同）
s.split("-");              // 切成数组；split("") 逐字符
s.replace("a", "b");       // 只换第一个；全换用 replaceAll
s.includes("x");           // 是否包含
s.startsWith("a") / s.endsWith("z");
s.trim();                  // 去首尾空白
s.toUpperCase() / s.toLowerCase();
"5".padStart(3, "0");      // "005"；padEnd 补在右边
"ab".repeat(3);            // "ababab"
```

数组拼接用 `...`：

```js
const all = [...a, ...b];      // 两个数组接起来
const more = [...a, 99];       // 拷一份再追加
```

遍历用 3.4 里的 `for (let i = 0; i < a.length; i++)`。

### 3.7 对象

对象就是 C 的 struct：一堆键值，取用点号。

```js
const user = {
    id: 1,
    name: "张伟",
    salary: 42000,
    tags: ["后端", "架构"]
};

user.name;          // "张伟"
user.tags[0];       // "后端"
user.email;         // null（不存在就是 null，不报错）

user.title = "架构师";   // 新增字段
```

对象里也可以放函数，当"命名空间"用（见 3.5）。

解构取字段，可以改名、可以套多层、可以给默认值、可以收剩下的：

```js
const { id, name } = user;
const { id: userId } = user;                       // 改名
const { user: { profile: { name } } } = row;       // 嵌套
const { page = 1, size = 20 } = Request.Query;     // 取不到（null）时用默认值
const [first, ...others] = rows;                   // rest：剩下的收进数组
const { id: uid, ...rest } = row;                  // rest：剩下的收进新对象
const [rows, err] = db.try("insert into x (a) values (?)", 1);   // 数组，见 4.3
```

默认值只在**取到 null** 时生效：`0`、`""`、`false` 都算有值，不会被替换。

键名在运行时才知道时，用计算属性名：

```js
const field = "salary";
const sort = { [field]: "desc" };      // { salary: "desc" }
```

对象字面量可以用简写 —— `{ x }` 等价于 `{ x: x }`：

```js
const money = (n) => Number(n).toFixed(2);
module.exports = { money };              // 等价于 { money: money }

const ok = (d) => Response.Ok(d);
const fail = (c, m) => Response.Fail(c, m);
const handlers = { ok, fail };           // 一组函数当"命名空间"
```

（方法简写 `{ f() {} }` 不支持，函数一律写成箭头函数。）

### 3.8 内置

| 名称 | 用途 |
|---|---|
| `console.log(x, y)` | 打印到服务端日志 |
| `JSON.stringify(obj, null, space)` | 对象转字符串；`space` 可给缩进（数字 0~10 或字符串，最多 10 字符），省略则紧凑输出 |
| `JSON.parse(str)` | 字符串转对象，失败返回 `null` |
| `Math.round/floor/ceil/abs/max/min/random` | 数学 |
| `Number(x)` / `String(x)` | 类型转换 |
| `Array.isArray(x)` | 判断是不是数组 |
| `Object.keys/values/entries(obj)` | 取键 / 值 / 键值对，返回数组 |
| `encodeURIComponent(s)` / `decodeURIComponent(s)` | URL 编解码（对齐浏览器同名全局）；解码失败返回 `null` |
| `Crypto.*` | 哈希与编码工具，见下表 |

日期没有专门类型：SQL 的 `timestamp` 取回来就是字符串，取日期部分用 `substring(0, 10)`。

### 3.8.1 `Crypto`：哈希与编码

全部基于 Go 标准库，**纯字符串进出、跨平台一致、无第三方依赖**。所有返回字符串（hex 或 base64）的失败路径不抛错——解析失败返回 `null`。

| 方法 | 用途 |
|---|---|
| `Crypto.md5(s)` / `sha1(s)` / `sha256(s)` / `sha512(s)` | 哈希，返回小写 hex。校验和、ETag、幂等键 |
| `Crypto.hmacSha256(key, msg)` | HMAC-SHA256，返回小写 hex。**Webhook / 支付回调 / API 验签** |
| `Crypto.base64Encode(s)` / `base64Decode(s)` | base64 编解码；解码失败返回 `null` |
| `Crypto.base64UrlEncode(s)` / `base64UrlDecode(s)` | URL 安全版（去掉 `=`，`+`/`/` 换成 `-`/`_`） |
| `Crypto.randomBytes(n)` | `n` 字节的 hex（密码学安全随机），`n` 夹到 1~1024，默认 16 |
| `Crypto.uuid()` | UUID v4 字符串 |
| `Crypto.timingSafeEqual(a, b)` | 常量时间比较，验签比对用，防时序攻击 |

```js
// 验一个 Webhook 签名（签名值是对方用同样 key+body 算出来的 hex）
const expect = Crypto.hmacSha256("my-secret", Request.Body);
const got = Request.Headers["x-signature"] || "";
if (!Crypto.timingSafeEqual(expect, got)) {
  Response.Fail(401, "签名不对");
}

// 生成会话令牌 / 幂等键
const token = Crypto.randomBytes(32);
const id = Crypto.uuid();
```

**没有 AES 加解密**：密钥、IV、模式的管理比算法本身更容易出错，教学级语言里放一把容易误用的枪，不如不放。需要对称加密时，用标准库写一个独立服务再让脚本通过 `fetch` 调用。

## 四、宿主 API

### 4.1 `Request`

| 成员 | 类型 | 示例 |
|---|---|---|
| `Method` | 字符串 | `"GET"` / `"POST"` |
| `Path` | 字符串 | `"/app/api/employees"` |
| `Query` | 对象 | `{ page: "2" }`，**值都是字符串** |
| `Headers` | 对象 | `{ "content-type": "application/json" }`，键是小写 |
| `Cookies` | 对象 | `{ session: "abc" }`，解析好的，没有就是空对象 |
| `Cookie(name)` | 函数 | 取一个 cookie，没有返回 `null` |
| `Form` | 对象 | 表单字段（urlencoded / multipart 的文本部分），没有就是空对象 |
| `Params` | 对象 | `{ id: "42" }`，来自 `[id].js` 文件名，没有就是空对象 |
| `Body` | 字符串 | 原始请求体 |
| `BodyJSON()` | 函数 | 解析 JSON，失败返回 `null` |
| `Int(name, def)` | 函数 | 取整数参数（先查 `Query` 再查 `Form`），缺失或非法返回 `def` |
| `Files` | 对象 | 上传的文件：字段名 → **第一个**文件对象，没有就是空对象 |
| `File(name)` | 函数 | 取一个字段的**第一个**文件，没有返回 `null` |
| `FilesOf(name)` | 函数 | 取一个字段的**全部**文件（数组，顺序即上传顺序），没有返回 `[]` |

```js
const page = Request.Int("page", 1);
const body = Request.BodyJSON();
if (body === null) {
    Response.Fail(400, "body 不是合法 JSON");
    return;
}
```

#### 4.1.1 上传文件

`multipart/form-data` 里带文件名的部分进 `Request.Files`，其余文本照旧进 `Form`：

```js
const f = Request.File("doc");        // 没有就是 null
if (f === null) {
    Response.Fail(400, "没选文件");
    return;
}

const priv = f.save("files/receipts/" + f.filename);   // → "files/receipts/a.pdf"
const pub  = f.save("wwwroot/uploads/" + f.filename);  // → "/wwwroot/uploads/a.pdf"（公开）

Response.Ok({ name: f.filename, size: f.size, type: f.type, path: priv });
```

**它不会自动公开** —— 这条路是刻意选的：传上来的东西不一定该被访问，写进
`wwwroot/` 等于立刻给一个公开 URL（传个 `.html` 上去就是存储型 XSS）。
存哪儿由你调 `save(路径)` 决定，路径**相对于数据目录**：

| 写哪 | 结果 |
|---|---|
| `wwwroot/uploads/a.png` | 公开，返回 `/wwwroot/uploads/a.png` |
| `files/a.png` | 私有（任何 URL 都访问不到），返回相对路径 |
| `../x`、`/abs/x`、`db/x`、`config.json` | 拒绝：跑出数据目录 / 动了数据库的地盘 |

其他几条：

- 单个文件上限 **16MB**，整包也是 16MB（普通 JSON 请求仍是 4MB）；超了直接 413。
- `f.type` 是客户端声明的 MIME，**不能当安全依据**；要校验就自己看扩展名/内容。
- 同名文件直接覆盖；要保留旧的，自己加时间戳前缀。
- **同名字段传多个文件**：`File(name)` / `Files[name]` 仍只给第一个（老脚本不变），
  `FilesOf(name)` 给全部。HTML 里 `<input type="file" name="photos" multiple>` 就能一次传多个：

  ```js
  const photos = Request.FilesOf("photos");   // 数组，按上传顺序；没有是 []
  Response.Ok(photos.map((f) => f.save("wwwroot/uploads/" + f.filename)));
  ```

- `f.size` 是字节数；文件内容在内存里，请求结束就没了 —— 要留下必须 `save`。

### 4.2 `Response`

| 方法 | 说明 |
|---|---|
| `Json(v)` | 返回 JSON，`Content-Type` 自动设好 |
| `Text(s)` | 返回纯文本 |
| `Ok(v)` | 等价 `Json(v)`，状态 200 |
| `Fail(code, msg)` | 状态码 + `{ "error": msg }` |
| `Status(code)` | 只设状态码 |
| `Header(k, v)` | 设响应头 |
| `Write(s)` | 追加原始内容 |
| `File(path, opts)` | 发送 `wwwroot/` 里的文件（支持 Range）；`{ download: "名字" }` 变成附件下载 |
| `End()` | 结束脚本：之后一行都不执行（已写的内容就是响应） |
| `Cors(...来源)` | 设跨域头；遇到预检自动答完并结束脚本（见 §4.11） |

```js
Response.Ok({ rows: rows });           // 200 + JSON
Response.Fail(404, "not found");       // 404 + {"error":"not found"}
Response.Status(201);                  // 只改状态码，内容还要自己写
```

**发文件**用 `Response.File`：路径相对 `wwwroot/`（只认那个目录，`../` 会被拒），
类型按扩展名给，支持 Range（音视频能拖进度条）：

```js
Response.File("report.csv");                       // 直接显示/下载
Response.File("report.csv", { download: "报表.csv" });   // 浏览器另存为这个名字
```

生成的内容想当附件下载，不用 `File` —— 设个头就够了：

```js
Response.Header("Content-Type", "text/csv; charset=utf-8");
Response.Header("Content-Disposition", 'attachment; filename="export.csv"');
Response.Write("id,name\n1,张三\n");
```

### 4.3 `db`

| 方法 / 属性 | 返回 | 说明 |
|---|---|---|
| `db.query(sql, ...params)` | 对象数组 | 查询，占位符是 `?` |
| `db.one(sql, ...params)` | 对象或 `null` | 只要第一行 |
| `db.exec(sql, ...params)` | 数字 | 写操作，返回影响行数 |
| `db.try(sql, ...params)` | `[结果, 错误]` | 不抛错，用返回值判断 |
| `db.from(table)` | 构造器 | 链式查询，见 §4.3.1；条件也可以写成 lambda，见 §4.3.2（已实现） |
| `db.table.表名` | 构造器 | 和 `db.from` 等价，只是表名直接当属性（见 §4.3.1） |
| `db.ensure(model, opts)` | 计划对象 | **模型即表**：把「表名 → 列定义」对象同步成真实表，见 §4.3.3 |
| `db.name` | 字符串 | 当前连的是哪个库（多库脚本写日志/回显用） |
| `db.dbs` | 对象 | 库名枚举（`db.dbs.blog` → `"blog"`），见 §4.5 |
| `db.use(库名)` | db 句柄 | 临时取另一个库的句柄，见 §4.5 |
| `db.begin()` / `db.tx(fn)` | 事务句柄 | 显式事务，见 §4.8 |

**读用 `query`，写用 `try`**：查询出错通常是 SQL 写错了（bug，该 500 暴露出来），
写入出错通常是数据冲突（业务，该返回 409 让人重试）。

**不需要 try/catch** —— 所有可预期的失败都有返回值版本：

| 失败场景 | 怎么拿到 |
|---|---|
| SQL 失败（唯一约束、外键不存在、语法错误） | `const [r, err] = db.try(...)`，`err.code` 是 SQLSTATE |
| 查不到行 | `db.one` 返回 `null` |
| 请求体不是合法 JSON | `Request.BodyJSON()` 返回 `null` |
| 字符串解析失败 | `JSON.parse(str)` 返回 `null` |
| 数字转换失败 | `Number(x)` 返回 `NaN` |

```js
const rows = db.query("select id, name from employees where dept_id = ?", 1);
const one = db.one("select * from employees where id = ?", 5);
const n = db.exec("update employees set active = ? where id = ?", false, 5);

const [res, err] = db.try("insert into departments (name) values (?)", "研发部");
if (err !== null) {
    Response.Fail(409, err.text);
    return;
}
```

`err` 是 `null` 或者一个对象，有两个字段：

- `err.text`：错误说明
- `err.code`：SQLSTATE，比如 `"23505"`（唯一约束冲突）

### 4.3.1 链式查询（`db.from`）

条件一多，手拼 where 就变成「拼字符串 + 展开参数」，而 `count` 那条还得把同一段
条件再抄一遍。`db.from` 把这些攒在一处：

```js
const q = db.from("employees")
    .select("id", "name", "salary")
    .where("dept_id = ?", 1)
    .where("name like ?", "%" + kw + "%")
    .orderBy("salary", "desc");

const page = q.page(2, 20);   // { rows, total, page, size, pages }
```

`page` 的 `total` 和 `rows` 用的是**同一份条件** —— 手写时最容易在这里漂（改了
where 忘了改 count），结果是页码对不上。

**表可以直接挂在 `db.table` 上**，和 `db.from("employees")` 完全等价，但表名不用写成字符串：

```js
db.table.employees.where((e) => e.deptId === 1).orderBy((e) => e.id).page(1, 20);
```

好处有两个：编辑器在 `db.table.` 后面**直接列表名**（拼错根本打不出来），
而表名就在源码里，lambda 的列补全也不必再去"往前找最近的 `db.from`"。
多表查询仍然写 `db.from("topic", "category", "type")` —— 那一步要一次声明全部表。

| 方法 | 说明 |
|---|---|
| `select(...列)` | 只取这些列（不调就是 `*`）。只认列名，`count(*)` 这类表达式请用 `db.query` |
| `where(片段, ...参数)` | 条件片段，`?` 绑定，规则和 `db.query` 完全一样 |
| `where({...})` | 对象条件，列名忽略大小写和下划线：`{categoryId: 5}` |
| `orWhere(...)` | 和前面的条件用 OR 连接。连续几个 `orWhere` 会**整组括起来**，所以后面再接 `where` 时是「(A 或 B) 且 C」，不会变成 `A 或 (B 且 C)` |
| `groupBy(列)` | 分组，列名或 lambda 指列：`groupBy("dept_id")` / `groupBy((e) => e.deptId)`。可多次调用追加分组列 |
| `having(片段, ...参数)` | 分组后的过滤，三种入参（片段/对象/lambda）同 `where`；聚合条件写片段：`having("count(*) > ?", 5)` |
| `sum(列, 输出名)` / `avg` / `min` / `max` | 聚合列，列名由表结构核对，输出名自己起（中文也行）：`sum("salary", "total")` |
| `count("n")` | 聚合列：每组行数。`count("n", "distinct", "dept_id")` 去重计数。`count()`（无参）仍是分组前的总行数 |
| `orderBy(列, "asc"/"desc")` | 列名会核对，排序方向只认这两个词 |
| `limit(n)` / `offset(n)` | 取多少行 / 跳过多少行 |
| `all()` / `one()` | 结果集 / 第一行（查不到是 `null`） |
| `count()` / `exists()` | 行数 / 有没有行（都忽略 order by 与 limit）。**分组后用 `count("n")`** |
| `page(p, size)` | 一页：`{ rows, total, page, size, pages }`，`size` 默认 20、上限 500 |
| `update({...})` / `delete()` | 用同一套条件改 / 删，**没有条件会直接报错** |
| `sql()` | 打出生成的 SQL（值已绑定），排查时看它 |

每个方法都返回**新的**构造器，所以 `q.count()` 之后还能用同一个 `q` 去 `q.all()`，
两者互不影响。

**分组统计**（`groupBy` + 聚合方法）：不调 `select` 时，默认列是「分组列 + 聚合列」，
正好一组一行。聚合条件的列名核对、输出名规则都和 `select` 一致：

```js
const rows = db.from("employees")
    .where("active = ?", true)               // 分组之前过滤行
    .groupBy((e) => e.deptId)
    .sum("salary", "total")
    .count("n")
    .having("count(*) > ?", 1)               // 分组之后过滤组
    .orderBy("dept_id")
    .all();
// [{ dept_id: 1, total: 17500, n: 2 }, ...]
```

几个边界要知道：

- `having` 之前必须先 `groupBy`，否则报错（那是给分组用的，不是 `where` 的别名）；
- 聚合条件（如 `count(*) > 1`）**只能写片段或对象**，lambda 里的 `e.xxx` 是列引用，
  翻不出聚合；想引用聚合输出名，用 `having("total > ?", 10000)`；
- 分组后无参 `count()` 会报错，因为它数的是分组前的行数，和分组语义对不上 ——
  要每组的行数用 `count("n")`；要知道组数就 `all().length`；
- `page()` / `update()` / `delete()` 不参与分组，分组链上写会报错。

条件对象里的操作符：

| 写法 | 等价于 |
|---|---|
| `{id: 5}` | `id = 5` |
| `{id: null}` | `id is null`（`= NULL` 对任何行都不成立，所以按判空来理解） |
| `{salary: {gt: 3000, lte: 9000}}` | `salary > 3000 and salary <= 9000` |
| `{id: {in: [1, 2, 3]}}` | `id in (1, 2, 3)`；空数组给恒假，`notIn` 空数组给恒真 |
| `{name: {like: "张%"}}` | `name like '张%'` |
| `{note: {is: null}}`、`{active: {is: false}}` | `note is null`、`active is false` |
| `{id: {between: [10, 20]}}` | `id between 10 and 20` |

同一套操作符在 `db.update` / `db.delete` 的第三个参数里也能用：

```js
db.update("emp", { active: false }, { salary: { gte: 9500 } });
```

**它不是 ORM**：不做 join、不做关联、不做延迟加载，也不替你写 DDL。复杂的查询
照样写 SQL —— `db.query` 一直都在。

完整可跑的对照示例见 `docs/gojs 示例工程/api/topics-page.js` —— 和同目录
`topics.js` 是同一个列表接口，一个用链式、一个手拼 where，注释写了两边的差别。

### 4.3.2 lambda 条件

> 已实现（v1.15）。条件写成箭头函数，列名由表结构核对 —— 写错当场报错，
> 不用等到执行。三种写法（片段 / 对象 / lambda）并存，见下面的对照表。
> 与 FreeSQL 的取舍见 [实施方案](./gojs%20lambda%20链式查询（实施方案）.md)（历史设计稿：其中"不做三表"的边界已在 v1.22 放开，以本手册为准）。

条件可以写成一个箭头函数，参数就是这一行：

```js
const p = db.from("employees")
    .where((e) => e.deptId === 1 && e.salary >= 3000)
    .orderBy((e) => e.salary, "desc")
    .page(2, 20);      // { rows, total, page, size, pages }
```

`e.deptId` 会去表结构里核对（下划线、大小写都忽略），写错当场报错，
不会等到执行才冒出来：

```
表 employees 没有列 "salry"（可用的列：id, name, title, salary, dept_id, active）；
是不是想写 salary？
```

三种写法并存，按场景挑：

| 写法 | 长这样 | 什么时候用 |
|---|---|---|
| 片段 | `.where("dept_id = ?", 1)` | 老代码；需要 `exists(...)`、函数、`or` 嵌套等 SQL 原样表达 |
| 对象 | `.where({ deptId: 1, salary: { gte: 3000 } })` | 等值 / IN / 区间这类结构化条件，键名自动归一 |
| **lambda** | `.where((e) => e.deptId === 1)` | 条件里要引用外部变量、要写 `&&` `\|\|`、想让编辑器补列名 |

**动态筛选：在 JS 里选链条**（没有 `whereIf` 这种 API）。构造器不可变，所以
"这一支要不要"就是一次重新赋值：

```js
const dept = Request.Int("dept", 0);
const kw = (Request.Query.q ?? "").trim();

let q = db.from("employees");
if (dept > 0) {
    q = q.where((e) => e.deptId === dept);
}
if (kw !== "") {
    q = q.where((e) => e.name.includes(kw));
}
const p = q.page(1, 20);
```

条件为假时那段 SQL **根本不存在**，不用拼 `1 = 1`。

也可以写成「恒真条件」：`.where((e) => dept === 0 || e.deptId === dept)`。结果一样，
但**执行计划不一样**（实测）：

```
where dept_id = 1                         → Index Scan
where (false) or (dept_id = 1)            → Seq Scan     ← 传了参数也退化
```

优化器不折叠那个恒假分支，所以索引扫变成全表扫。**只在"真的要么 A 要么 B"时用 `||`**，
"没传参数就不筛"用上面的 `if`。

`orWhere` 同样，连着写会整组括起来（规则和 §4.3.1 一样）：

```js
db.from("employees")
    .where((e) => e.deptId === 1)
    .orWhere((e) => e.deptId === 2)
    .where((e) => e.salary > 4000);
// → where ((dept_id = 1) or (dept_id = 2)) and (salary > 4000)
```

**外部变量照写**，它会在翻译时被算成值（`min * 2`、`kw.trim()` 都可以）：

```js
const min = 3000;
const kw = "张";

db.from("employees")
    .where((e) => e.salary > min * 2 && e.name.includes(kw));
```

**字符串方法有糖**：

| 写法 | SQL |
|---|---|
| `e.name.includes("张")` | `name like '%张%'` |
| `e.name.startsWith("张")` | `name like '张%'` |
| `e.name.endsWith("张")` | `name like '%张'` |
| `[1, 2].includes(e.id)` | `id in (1, 2)` |

> 参数里的 `%`、`_`、`\` 都是**字面量**，不是通配符：`e.name.includes("50%")` 查的是
> "名字里含 `50%`"，不会被当成"以 50 开头"。要自己写通配符请用对象条件的
> `{name: {like: "50%"}}`（§4.3.1）。

**投影**：`select` 也收箭头函数，返回对象就是"要哪些列、叫什么名"：

```js
const rows = db.from("employees")
    .select((e) => ({ id: e.id, name: e.name, dept: e.deptId }))
    .where((e) => e.active === true)
    .all();
// → select id as id, name as name, dept_id as dept from employees where active = true
```

**多表**（两表及以上，写法对齐 FreeSql）：`from` 里一次列出所有表，然后写 N−1 次
`leftJoin`，每次都传**全部参数**、只写一个 on 条件——第 k 次的条件挂到第 k+1 张表上：

```js
// 两表：一张新表 → 一次 leftJoin
const list = db.from("topic", "category")
    .leftJoin((t, c) => t.categoryId === c.id)
    .where((t, c) => c.id !== null)
    .orderBy((t) => t.id, "desc")
    .toList();

// 三表：两张新表 → 两次 leftJoin，每次只用相关的两个参数写 on
const rows = db.from("emp", "dept", "cert")
    .leftJoin((e, d, c) => e.deptId === d.id)   // 第 1 次：emp ↔ dept
    .leftJoin((e, d, c) => e.id === c.empId)    // 第 2 次：emp ↔ cert
    .toList();
```

一次最多 8 张表（7 次 `leftJoin`）；再多请写 `db.query` 的明确 SQL。

`toList()` 按**真实表名**分组，没匹配到的表整组给 `null`：

```js
// 两表
[
  { topic: { id: 1, title: "问答" }, category: { id: 5, name: "技术" } },
  { topic: { id: 2, title: "闲聊" }, category: null }   // ← 没匹配到
]
// 三表：键是三张表名，右表各自可能为 null
[
  { emp: {…}, dept: {…}, cert: { id: 1, … } },
  { emp: {…}, dept: {…}, cert: null }
]
```

- 别名按**位置**：`from` 的第 1/2/3 张表依次是 lambda 的第 1/2/3 个参数；每次 `leftJoin` 都要用**同一组参数名**（换名会报"要用同一组参数名"）
- 多表时列**必须带参数前缀**（`e.id`），裸列名归哪张表只能猜 —— 猜错比报错更难查
- 条件只写一个参数时，它**只绑定第一张表**（如 `orderBy((e) => e.id)`）；要引用别的表就写全部参数
- 每次 `leftJoin` 只需写"这张新表怎么和已有表连"；复杂的跨表条件请写 `db.query`
- 默认列名是「别名__列」（`e__id`），`all()` 拿到这种平铺结果
- `toList()` **不聚合**：一对多会得到多条，不会自动合并成数组
- 表"没匹配到"的判定：该表所有列都是 null → 整组给 `null`

**空值按 SQL 语义**（不模拟 JS 的 falsy）：

| JS 写法 | SQL | 注意 |
|---|---|---|
| `e.note === null` | `note is null` | |
| `e.note !== null` | `note is not null` | |
| `e.a && e.b` | `a and b` | NULL 时结果是 unknown，不等于 false |
| `!e.active` | `not active` | active 为 NULL 时**不会**命中（JS 里 `!null` 是 true） |

**生成了什么，`sql()` 一眼看到**（和片段版输出同一套格式）：

```js
db.from("employees")
    .where((e) => e.deptId === 1 && e.salary > 3000)
    .sql();
// select * from employees where (dept_id = 1 and salary > 3000)
```

**会报错的情况**（都有原文，不用猜）：

| 情况 | 报错 |
|---|---|
| 回调体里写了语句 | `where 的条件要写成一个表达式：(e) => e.id === 1；回调体里不要写语句` |
| 拼错列名 | `表 employees 没有列 "salry"（可用的列：id, name, salary, …）；是不是想写 salary？` |
| 调了不支持的方法 | `条件里不支持调用 "toUpperCase"；先在 lambda 外面用 const 算好再引用` |
| 列参与运算 | `这里要写一列（比如 e.age）或一个值；条件里不做运算，先在 lambda 外面用 const 算好` |
| 写了三元 | `条件里不要写三元（a ? b : c）；按条件分两段写，在 JS 里用 if 选链条` |
| 整行当条件 | `要写具体的一列，比如 e.id；整行不能直接当条件` |
| 裸列名（漏了 `e.`） | `"id" 既不是外部变量，也不是「参数.列名」（比如 e.id）—— 列名要带参数前缀` |
| 单表写了两个参数 | `where 的条件只接收一个参数（这一行）：(e) => e.id === 1；现在写了 2 个` |
| 多表参数个数不对 | `leftJoin 的条件要接收 3 个参数（和 from 的表数一致）：(t, c, x) => …；现在写了 2 个` |
| 多表没写完 leftJoin | `toList 之前要给每张新表写 leftJoin：3 张表需要 2 次；现在只有 1 次` |
| 后续 leftJoin 换了参数名 | `leftJoin 的第 2 个参数叫 "d2"，但第一次登记的是 "d"；每次条件都要用同一组参数名 e, d, c` |
| 多表 update/delete | `多表查询不能 update：条件跨表时改哪一张都是猜的；用 db.exec 写明确的 SQL` |
| 值的类型和列对不上 | `active 是 boolean 列，条件值却写成了数字 1；布尔请写 true / false`（文本列比数字会提示加引号，日期列提示写成字符串） |
| 和 null 比大小 | `条件和 null 比大小没有意义（SQL 里一行都不会命中）；判空请写 === null / !== null` |
| 参数名是 SQL 关键字 | `leftJoin 的参数名 "left" 是 SQL 关键字 —— 参数名会直接当表别名用，请换一个（比如 t / c / x）` |
| 参数重名 | `leftJoin 的参数不能同名（都叫 e）；每个参数是一张表各自的别名` |

**一个完整接口**（`web/api/employees-lambda.js`）：

```js
// 列表 + 分页 + 搜索：GET /app/api/employees-lambda?page=2&dept=1&q=张
const page = Math.max(1, Request.Int("page", 1));
const size = Math.min(50, Math.max(1, Request.Int("size", 20)));
const dept = Request.Int("dept", 0);
const kw = (Request.Query.q ?? "").trim();

let q = db.from("employees")
    .select((e) => ({ id: e.id, name: e.name, salary: e.salary }));
if (dept > 0) {
    q = q.where((e) => e.deptId === dept);
}
if (kw !== "") {
    q = q.where((e) => e.name.includes(kw));
}
const p = q.orderBy((e) => e.id).page(page, size);

Response.Ok(p);   // { rows, total, page, size, pages }
```

**编辑器里**：写 `.where((e) => e.` 就把前面最近的 `db.from("…")` 那张表的列列出来
（带类型、是否可空），悬停 `e` 显示「lambda 参数 · 表 employees（N 列）」，
悬停 `e.salary` 显示列类型。

判定依据只有两条，都在源码里：**最近的表来源**（`db.table.<名>` 或往前 20 行内的
`db.from("…")`），和它之后最近的箭头函数参数表。所以：

- `db.table.employees.where((e) => e.` → 能补（表名就在旁边）
- `const q = db.from("employees")` 与 `q.where((e) => e.` 离得近 → 能补
- 中间隔了二十几行，或者中间又出现别的 `db.from` → 就不补了（宁缺勿错）

写错列名是运行期报错，带「是不是想写 xxx？」。补全与悬停的逻辑有
`tools/hint_check.js` 这份 node 回归（`node tools/hint_check.js`）。

**和 FreeSQL 比，这里只抄查询构建**：`Where / WhereOr / OrderBy / Skip / Take /
Count / Any / First / Select / LeftJoin / ToList` 有（没有 `WhereIf`，用 `if` 选链条）；
`GroupBy / Having / 子查询 / Union /
Include 导航属性 / 仓储 / 分表 / 读写分离` 都没有 —— 那些写 SQL 更清楚。
增删改继续用 §4.4 的对象式，不另做链式。

### 4.3.3 模型即表：`db.ensure`

不用写 `CREATE TABLE`，直接在脚本里描述"表名 → 列"，让 godb 帮你把库对齐。
这适合新项目起步、或每次部署要保证表结构存在 —— 幂等，重复执行没有副作用。

```js
// 一个表就是一个对象：键是列名，值是 {type, primary?, required?}。
const model = {
    user: {
        id:   {type: serial, primary: true},       // serial = 自增主键
        name: {type: text, required: true},        // required = NOT NULL
        age:  {type: int}
    },
    dept: {
        id:   {type: serial, primary: true},
        name: {type: "varchar(64)", required: true} // 带参数的类型写成字符串
    }
};

const plan = db.ensure(model);        // 默认「只预览」，不改库
Response.Json(plan.actions);          // [{kind:"create_table", table:"user", sql:"..."}, ...]

db.ensure(model, {apply: true});      // 确认无误后，真正执行
```

**先预览、后执行**是默认行为：不传第二参就只返回计划（`plan.applied === false`），
绝不写库。`plan.actions` 每项有 `kind`（`create_table` / `add_column` / `alter_type` /
`drop_column` / `drop_table`）、`table`、`column`、`sql`，看清楚再 `apply: true`。

**类型名**贴引擎现有写法，下面是常用的无参类型（可以直接裸写，它们是全局常量）：

| 裸写 | 含义 | 裸写 | 含义 |
|---|---|---|---|
| `int` / `integer` | 整数 | `text` | 变长文本 |
| `bigint` / `smallint` | 大/小整数 | `bool` / `boolean` | 布尔 |
| `serial` / `bigserial` | 自增整数（必须配 `primary: true`） | `numeric` / `decimal` | 精确小数 |
| `real` / `double` | 浮点 | `timestamp` / `date` / `time` | 时间 |
| `uuid` / `json` / `jsonb` / `bytea` | 其他 | | |

带参数的类型（`"varchar(64)"`、`"numeric(10,2)"`）用字符串写。

**同步边界（重要）**，避免一次调用删掉不该删的东西：

| 选项 | 建表 | 加列 | 改类型 | 删列 | 删未声明的表 |
|---|---|---|---|---|---|
| 默认 | ✅ | ✅ | ✅ | ❌ | ❌ |
| `{sync: true}` | ✅ | ✅ | ✅ | ✅（只删声明过的表里多出的列） | ✅（删库里没声明的表） |

默认只管"声明里写出来的东西"：库里没提到的表和列**一律不动**。因为你通常是
`db.ensure({user:...})` 一次只管一张表，若按整库对齐就会把其余表删光 —— 所以要删必须显式 `sync:true`。
即使 `sync:true`，删表也会进 `.trash` 备份目录，可恢复。

**主键 / 自增不能改**：引擎不支持用 `ALTER` 修改主键。如果声明里把某列的主键属性和
库里现状对不上，`plan.blocked` 会给出一条带重建 DDL 的说明，此时**任何变更都不执行**
（包括本来能执行的加列），免得库停在半更新状态。按提示备份数据、手工重建后再 `ensure`。

`db.ensure` 不能在事务里调用（DDL 不支持事务）：先 `commit`/`rollback` 再执行。

### 4.4 对象式增删改

字段多了之后，拼 SQL 容易把列名和值的顺序写错 —— 而且**它不报错**，只是把值写进了错的列。
所以增删改可以直接给对象，列名由你写的键名决定：

```js
// 插入：返回新行的 id（表有自增主键时），没有则返回 null
const id = db.insert("topic", {
    title: "如何入门",
    categoryId: 5,
    content: "……"
});

// 批量插入：返回插入的行数（和 db.insert 传数组等价，名字更直白）
const inserted = db.insertMany("topic", [
    { title: "第一篇", categoryId: 5 },
    { title: "第二篇", categoryId: 5 }
]);

// 更新：返回影响的行数
const updated = db.update("topic", { title: "改过的标题" }, { id: 5 });

// 删除：返回影响的行数
const deleted = db.delete("topic", { id: 5 });

// 注意三个变量名不同：同一作用域不能重复声明（`const n` 写三次会报错，
// 这和 JS 一致 —— 静默覆盖会让前面那段代码悄悄失效）。
```

规则：

| 项 | 说明 |
|---|---|
| 键名匹配列 | 忽略下划线和大小写：`categoryId` 匹配 `category_id`，`CategoryID` 也可以 |
| 键名对不上任何列 | **报错**，不会静默忽略（否则拼错字段会悄悄不生效） |
| 每行字段集合 | 批量插入要求**每行一致**：少了字段会报"第 N 行缺少字段 x"。不一致就补 `null`，别指望它猜 |
| 单条 SQL 的行数 | 每 200 行一条（一万行一条会把解析和持锁时间都拉长） |
| 第三个参数（条件） | 等值或操作符对象（`{gt: 3}`、`{in: [...]}`，见 §4.3.1），多个键用 AND 连接 |
| 条件为空对象 | **拒绝执行**，防止误把整张表删掉 |
| 更复杂的条件 | 用链式查询（§4.3.1），或者直接 `db.exec("update topic set ... where ...", ...)` |

返回值：单条 `insert` 给新行的 id（表没有自增主键时给 `null`），批量 `insert`、`update`、`delete`
给影响的行数。

需要拿回完整的新行时，用 `db.query("insert ... returning *", ...)` —— 那条会返回整行对象。

### 4.5 多库

默认用当前库。要指定其他库，在 URL 上带 `?db=库名`，或者用控制台切库（写 cookie）。

| 东西 | 位置 | 多库时 |
|---|---|---|
| 脚本 | `<数据目录>/web/<站点>/` | 每个站点一套（见 §4.13） |
| 静态文件 | `<数据目录>/web/<站点>/wwwroot/` | 每个站点一套 |
| 库白名单 | `<数据目录>/web/<站点>/db.js` | 每个站点一套（见下） |
| 数据、模型、索引、WAL | `<数据目录>/`（默认库）/ `<数据目录>/db/<库名>/` | 各库独立 |

**库和站点是两个维度**：站点决定「用哪套代码」，库决定「读写哪份数据」。
同一个站点可以服务多个库（`?db=` 切），不同站点可以指向同一个库。

**限制某个站点能用哪些库**，写在站点自己的 `db.js` 里。比如实际有 3 个库，
这个站点只让脚本碰其中 2 个：

```js
// <数据目录>/web/blog/db.js
module.exports = {
  allowDbs: ["blog", "shop"],   // 白名单；留空、["*"] 或写 * = 全部库（默认）
  defaultDB: "blog"             // 可省略：不写 = 全局默认库
};
```

`defaultDB` 只在"没带 `?db=`、浏览器也没切过库"时起作用（优先级：`?db=` →
cookie → `defaultDB` → 全局默认库）。它和全局默认库一致时**不用写**，
控制台保存也会自动省略空值。

名单外的库即使物理存在，`?db=库名` 也会返回 400（报错里会写出允许哪些）。
控制台「站点管理 → 访问控制」的两个输入框就是读写这个文件；也可以直接在编辑器里
打开站点根目录的 `db.js` 编辑保存（内容管理文件树分两段：**后端文件**是服务端 gojs、对外 `/app/*`，**前端文件**是 `/wwwroot/*` 原样发给浏览器；`db.js` 置顶在「后端文件」第一位、目录之前都能找到，但「运行」按钮是置灰的——它不是接口脚本），
下一次请求就生效，不用重启。字符串要用双引号（和脚本同一套限制）。
配置写错时站点会拒绝执行脚本并写日志，不会退回"不限库"。

> 键名从 `dbs` 改成了 `allowDbs`（说清这是白名单）。老文件里的 `dbs` 仍然能读，
> 保存时（控制台或 `SaveSiteDB`）会重写成 `allowDbs`，所以不用手改存量配置。

写库相关的东西记得显式带上库：`db.table.employees` 查的是**当前请求选的库**。

**一个脚本里同时用几个库**：在 `db.js` 顶层用 `from(库名)` 登记别名，
脚本里就是 `db.<别名>`：

```js
// <数据目录>/web/blog/db.js
db1 = from("shop");          // 固定连 shop 库
db2 = from("blog");          // 固定连 blog 库

module.exports = {
  allowDbs: ["blog", "shop"],     // 别名指向的库必须在这里（白名单只有这一处）
  defaultDB: "blog"
};
```

```js
// api/report.js —— 一个接口里读两个库
// 前提：站点 db.js 里登记过别名（allowDbs 里也要有这个库）
//   old = from("godb");
const old = db.old;                                  // 固定连 godb 的句柄

// 1) 链式：条件 + 排序 + 取前 N + 投影
const latest = old.from("orders").where((o) => o.paid === true)
                  .orderBy("id", "desc").limit(5).select("id", "amount").all();

// 2) 表名直接当属性
const one = old.table.orders.where({ id: 1 }).one();

// 3) 分页：计数和取数用同一份条件（page 返回 rows/total/page/size/pages）
const p = old.from("orders").where((o) => o.paid === false).page(1, 20);

// 4) 两表 join 也行 —— 但两张表都必须在 old 这个库里
const joined = old.from("orders", "order_items")
                   .leftJoin((o, i) => o.id === i.orderId).toList();

// 5) 事务只作用于这个库
const updated = old.tx((t) => t.update("orders", { paid: true }, { id: 1 }));

// 6) 当前库（默认库）照常用 db.*
const local = db.from("articles").count();

// 7) 也可以临时按库名取，不用写配置：
const t = db.use("shop");

// 8) 库名记不住就查枚举：值是库名字符串，可直接喂给 use
const h = db.use(db.dbs.shop);
Response.Ok({ latest, one, page: p, joined: joined.length, updated, local,
              current: db.name, names: Object.keys(db.dbs) });
```

| 想做的事 | 支持吗 |
|---|---|
| 别名上的链式（`where` / `orWhere` / `orderBy` / `limit` / `select` / `page` / `count` / `exists`） | ✅ 和 `db` 完全一样 |
| 别名上的 `table.表名`、`query` / `one` / `exec` / `try`、`insert` / `insertMany` / `update` / `delete` | ✅ |
| 别名上的 `leftJoin` + `toList` | ✅ 但**两张表必须在同一个库**里 |
| 别名上的事务 `begin()` / `tx(fn)` | ✅ 只锁那个库；不能与另一个库的句柄组成一个原子事务 |
| 跨库 join（一张表在 A 库、一张在 B 库） | ❌ 分两次查，在脚本里拼 |
| 跨库原子提交 | ❌ 各库独立 WAL，只能各自 commit / 各自回滚 |

别名写错或目标库不在 `allowDbs` 里时：`db.js` 校验就报错（站点 fail-closed）；
如果库后来被删了，调用 `db.old.xxx()` 会报
`打不开库 "godb"：database "godb" does not exist`，不会静默回落到默认库。

> 上面例子里的表名（`orders` / `order_items` / `articles`）按你自己的库改。

要点：

- `db.dbs` 是**库名枚举**（`db.dbs.blog` 的值就是 `"blog"`），只列这个站点
  `allowDbs` 允许、且磁盘上真实存在的库；编辑器里 `db.dbs.` 之后会列出候选，
  所以不用背库名，也不会拼错。要遍历用 `Object.keys(db.dbs)`。
- 别名句柄和 `db` 是同一类对象（`query/one/exec/try/insert/insertMany/update/delete/from/table/begin/tx`）。
- **别名直接写赋值，别加 `const`/`let`**：配置里没有作用域，加了就读不到这个名字。
  新站点的 `db.js` 模板里带了一段注释示例（`//   db1 = from("shop");`），
  去掉行首的 `//` 就是能用的配置。
- 别名目标必须已经在 `allowDbs` 里，否则 `db.js` 校验直接报错（fail-closed）。
- 事务各归各的库：`db.db1.begin()` 只锁 shop，**不能跨库原子提交**（各库独立 WAL），
  要么各自 commit，要么各自回滚。忘了提交的写入在脚本结束时会被回滚。
- 每个库一个会话（同一个浏览器的会话 id 一致），互不串。
- 别名在类型层面也是强类型：`gojs.d.ts` 按所有库生成表结构，`db.db1` 直接指向
  shop 库的句柄，`db.db1.from("orders").one()!.amount` 有列补全与拼错标红。
  编辑器里 `db.db1.from("` / `db.db1.table.` 同样按**那个库**补全。见 §4.9「类型覆盖」。

**同一个库不要开"一读一写两个连接"**：godb 每个库同时只允许一个写事务（库级写锁），
表锁又是表级 S/X 严格 2PL —— 写事务持着 X 锁时，另一个连接读同一张表只会等到超时。
`db.use("同一个库")` 拿到的仍是同一个会话，也不是新连接。事务里要读写混用，
用一个句柄就够（读得到自己未提交的写入）。

> 历史包袱：早期执行侧按 `<库目录>/web` 找脚本，而编辑器看的是 `<数据目录>/web`，
> 多库时会「编辑器里能看见、访问 404」。现在两边都走站点目录；老布局
> （`<数据目录>/web/*.js` + `<数据目录>/wwwroot/`）在启动时会被自动迁进
> `web/default/`，不用手工搬。

### 4.6 `require`

```js
const util = require("./lib/util");     // 等同于 ./lib/util.js
const lib = require("./lib");           // 找 ./lib/index.js
```

```js
// web/lib/util.js
const money = (n) => Number(n).toFixed(2);

module.exports = { money };
```

只能引用 `web/` 内部的相对路径，`../` 出去会被拒绝（报"模块路径越界"）；
不带 `./` 的裸名字（`require("lodash")`）也拒绝 —— gojs 没有 `node_modules`。
模块在每个请求里重新执行，请求之间不共享。

模块里的 `require` 以**模块自己所在目录**为基准，所以 `web/lib/a.js` 里写
`require("./b")` 指的是 `web/lib/b.js`。同一个请求里重复 `require` 同一个文件
只会执行一次（拿到的是同一份 `exports`）；互相 require 也不会死循环，
后拿到的一方看到的是"还没填满的 exports"，与 Node 一致。

`module.exports` 可以整体替换，也可以逐个挂：

```js
module.exports = { money, join };     // 整体替换（推荐，一眼看清导出了什么）
```

### 4.7 `fetch`（出网，默认关）

**默认是关的**，要在设置页「性能 → 脚本 → 允许出网」勾上（或配置文件
`jsapp.fetch.enabled = true`）。没开就调用会直接报"脚本出网未开启"。

`fetch` 是同步的，直接返回响应对象：

```js
const r = fetch("https://api.example.com/rates?date=2026-12-01");

if (r.error !== null) {
    Response.Fail(502, "上游不可用：" + r.error);
    return;
}
const data = r.json();          // 解析失败返回 null
Response.Ok({ status: r.status, rates: data });
```

| 字段 | 说明 |
|---|---|
| `status` | HTTP 状态码；连不上时是 `0` |
| `ok` | `status` 在 200~299 之间 |
| `headers` | 响应头对象，键小写 |
| `body` | 响应正文（字符串） |
| `json()` | 把 `body` 当 JSON 解析，失败返回 `null` |
| `error` | `null`，或者连不上/超时的说明（**连不上不抛错**） |
| `truncated` | 响应超过上限被截断时为 `true` |

第二个参数是选项：

```js
const r = fetch("https://api.example.com/orders", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id: 1 }),
    timeoutMs: 2000
});
```

**哪些地址能访问**：公网放行，内网一律拒 —— 回环（`127.0.0.1`、`::1`）、私有段
（`10.` `172.16-31.` `192.168.`）、链路本地（`169.254.`，云上的 metadata 服务就在这）、
组播、`0.0.0.0` 都在拒绝之列。挡的是 SSRF：脚本能出网之后，
`fetch("http://127.0.0.1:6432")` 就是在打自己的 PG 端口。

真要访问内网（公司里的接口、局域网设备），把地址写进白名单，一行一个：

```
10.0.0.5
192.168.1.0/24
api.internal
```

三种写法分别是单个 IP、CIDR、主机名（精确匹配，不支持通配）。
白名单里的地址**不再做内网判断**；写错的条目会被忽略，并在服务端日志里报出来。
另外，「地址检查」发生在真正拨号的那一刻 —— 域名解析完拿到 IP 才判断、连接的也是判断过的那个 IP，
所以 DNS rebinding 换不了地址。

> 为什么策略错误会抛错、连不上不抛：地址被拒是"你写了不该写的东西"（配置/代码问题，
> 必须当场看见）；连不上是"对方的事"（网络问题，脚本自己决定要不要降级）。

### 4.8 事务

**自动挡**（推荐）：`db.tx(fn)` 把一段代码包进事务 —— 正常返回就提交，抛错就回滚。

```js
const id = db.tx((t) => {
    const newId = t.insert("topics", { title: title });
    t.insert("topic_tags", { topic_id: newId, tag: tag });
    return newId;                 // 回调的返回值会原样返回
});
```

边界一眼看得出，也不会漏 `commit`。事务里有语句失败（哪怕用 `tx.try` 吞掉了错误）
同样会回滚并报错 —— 那时的写入在数据库那边已经作废，不能静默提交。

**手动挡**：需要"中途根据结果决定提交还是回滚"时用 `db.begin()`。

```js
const tx = db.begin();          // 开事务（不支持嵌套）

const [rows, err] = tx.try(
    "insert into topics (title) values (?) returning id", title
);
if (err !== null) {
    tx.rollback();              // 出错先回滚，再决定回什么状态码
    Response.Fail(409, err.text);
    return;
}
tx.commit();                    // 提交，写入才真的生效
```

事务句柄上有和 `db` 一样的查询方法（`query` / `one` / `exec` / `try` /
`insert` / `insertMany` / `update` / `delete` / `from`），另外加 `commit()` 和 `rollback()`。

`db.tx` 和 `db.begin` 共用同一份事务状态，**不能嵌套**：`tx` 回调里再 `db.begin()`
或再 `db.tx()` 都会直接报错。

**三条必须知道的规矩**：

1. **`db.begin()` 之后，`db.xxx` 也在这条事务里** —— 它们跑在同一个会话上。
   想"跳到事务外"只能等 `commit()` 之后。
2. **事务里不要放"允许失败"的语句**。任何一条语句报错，整个事务立刻作废
   （PG 语义：后续语句都被拒，`COMMIT` 被当成 `ROLLBACK`）。
   这时 `tx.commit()` 会**直接报错**告诉你"前面的写入没有生效"，不会假装成功。
   需要"失败了也无所谓"的写入（比如更新一张统计表），放到 `commit()` 之后。
3. **忘了 commit 会被自动回滚**，并且本次请求返回 500
   （`脚本结束时事务还没 commit 或 rollback —— 已自动回滚`）。
   同理，脚本中途报错、超时、客户端取消，事务都会被回滚掉，锁不会留给下一个请求。

**别手写 `BEGIN` / `COMMIT`**：`db.exec("begin")` 会被拒绝。
手写的事务没有句柄，脚本结束时没人知道它还开着，表锁就会跟着会话跑进下一个请求。

**事务要短**。godb 是**表级锁**：`BEGIN` 就把涉及的表锁住，直到 `commit()` /
`rollback()`。脚本总超时（默认 5 秒）是最后一道闸 —— 超时会打断会话并回滚，
但那 5 秒里别人对这张表的读写都在排队。所以：事务里不要做网络请求、不要循环查大表。

### 4.9 编辑器补全（`gojs.d.ts`）

godb 会在每个站点目录（`<数据目录>/web/<站点>/`）下生成两份文件：

| 文件 | 内容 |
|---|---|
| `gojs.d.ts` | `Request` / `Response` / `db` / `fetch` / `console` / `Math` / `JSON` 的声明，**加上当前库里每张表的列与类型** |
| `jsconfig.json` | 让编辑器把 `web/` 当 JS 工程看（`checkJs: true`）。没有它，编辑器不会主动去找上面那份声明 |

两个文件都带"自动生成"标记，跟着 godb 版本和表结构走；用户改过（删掉标记）就不再覆盖。

### 表结构也在里面，列名可以补全

生成的声明里有一个 `GojsSchema`，它的键是表名、值是这张表的行形状。给查询结果
标上类型，列名就有补全和拼写检查：

```js
/** @type {GojsSchema["employees"][]} */
const rows = db.query("select * from employees");

Response.Json(rows[0].salary);   // 写错列名，编辑器当场标红
```

| 库里 | 声明里 | 为什么 |
|---|---|---|
| `integer` / `bigint` / `real` / `double` | `number` | 宿主给的就是 JS 数字 |
| **`numeric(10,2)`** | **`string`** | 精确十进制，JS 的 number 装不住；脚本拿到的是 `"1.50"` |
| **`timestamp` / `date`** | **`string`** | 没有 Date 对象，给的是 `"2026-12-01 12:19:47.05932"` |
| `boolean` | `boolean` | — |
| `text` / `varchar` / `uuid` | `string` | — |
| `vector(n)` / `jsonb` | `any` | 形状不固定，不猜 |
| 可空的列 | 末尾加 null 联合 | `NOT NULL` 的不加 |

> 前两行是**实测结果**，不是"看起来应该是什么"。所以金额别直接和数字相加：
> `row.salary + 1` 在脚本里是 `"1.50" + 1 = "1.501"`。要算就先 `Number(row.salary)`。

表变了怎么办：启动时刷新；控制台每次读表结构（打开页面、25 秒一次的心跳）也会
校验一遍，所以**建完表回编辑器就能看到新列**，不用重启。

### 多库时的补全

补全数据随文件一起下发（`/api/jsapp/file` 的 `hint` / `links` / `linkTables` /
`linkSchemas`），所以别名和多库不用额外配置：

| 你写到 | 出来的候选 |
|---|---|
| `db.` | 方法 + `db.name` / `db.dbs` / `db.use` + `db.js` 里登记的别名（标「库 shop」） |
| `db.dbs.` | 这个站点能用的库名 |
| `db.db1.` | 和 `db.` 同一份方法表（别名句柄和 db 同类型） |
| `db.db1.table.` / `db.db1.from("` | **db1 那个库**的表名（不是默认库的） |
| `db.db1.from("legacy").where((r) => r.` | db1 那个库里这张表的列 |

同一个表名在两个库都有时按来源分开取列：别名的链记成 `别名:表名`，
不会拿默认库的列去补别名库的行。

### 强类型链式（TS / JSDoc）

`gojs.d.ts` 里的 `db.from` / `db.table` 是**带泛型**的：表名给得出来，行类型就自动
带出来。`jsconfig.json` 里 `checkJs: true`，所以普通 `.js` 也能吃到（不用写 TS）：

```js
// 1) lambda 参数自带类型：o 就是 orders 这一行，写错列名当场标红
const paid = db.from("orders")
    .where((o) => o.paid === true)
    .orderBy("id", "desc")
    .limit(10)
    .all();                       // GojsSchema["orders"][]

// 2) 表名当属性：同样带类型，还省一个字符串
const one = db.table.orders.where({ id: 1 }).one();   // GojsSchema["orders"] | null

// 3) 分页有泛型：p.rows 是行数组
const p = db.from("orders").where((o) => o.paid === false).page(1, 20);

// 4) 联表：两个参数各带各的行类型
const rows = db.from("orders", "order_items")
    .leftJoin((o, i) => o.id === i.orderId)
    .where((o, i) => i.qty > 1)   // o、i 分别来自两张表
    .all();

// 5) 事务里的链式也带类型（t.from 同样是泛型）
const n = db.tx((t) => t.from("orders").where((o) => o.paid === true).count());

// 6) 手写 SQL：SQL 是字符串，编辑期不会解析，显式给行类型（二选一）
const raw = db.query<GojsSchema["orders"]>("select * from orders where paid = ?", true);
/** @type {GojsSchema["orders"][]} */
const raw2 = db.query("select * from orders where paid = ?", true);

// 7) 投影：结果行的键就是对象字面量里写的键，拼错标红
const mini = db.from("orders").select((o) => ({ id: o.id, total: o.amount })).all();
mini[0].total;

// 8) 两表 toList：按真实表名分组，没匹配上的右表是 null
const pair = db.from("orders", "order_items")
    .leftJoin((o, i) => o.id === i.orderId).toList();
pair[0].orders.id;        // 左表
pair[0].order_items?.id;  // 右表可能 null

// 9) 换库 / 别名：行类型按目标库给
const shop = db.use("shop");        // shop 库的表结构
shop.from("orders").one();
db.db1.from("orders").one();        // db.js 里 db1 = from("shop")
```

类型覆盖到哪一层，这张表说清楚（避免"以为有其实是 any"）：

| 写法 | 类型 |
|---|---|
| `db.from("表")` / `db.table.表` / `t.from("表")` | ✅ 精确（当前库的 `GojsSchema`） |
| `db.from("表1", "表2")` / `t.from("表1", "表2")` | ✅ 两个参数各带各的行类型（`GojsJoinQuery`） |
| `db.from("表1", "表2", "表3")` | ✅ 三张表各带各的行类型（`GojsJoinQuery3`） |
| 四表及以上 `db.from("a","b","c","d",…)` | ⚠️ 能跑，lambda 按第一张表补全，`toList()` 退化为 `GojsJoined`（`GojsJoinQueryN`，宽松） |
| `.where((o) => …)` 的 lambda 参数 | ✅ 精确 |
| `.groupBy(...).all()` | ⚠️ `GojsRow[]`，键是分组列 + 自己起的聚合输出名（类型推不出） |
| `.page()` | ✅ `GojsPage<行类型>` |
| `.all()` / `.one()` | ✅ 行数组 / 行或 `null` |
| `.select((o) => ({ dept: o.deptId, n: o.name }))` 投影 | ✅ 按投影形状推导：结果行的键就是 `dept` / `n`，拼错标红 |
| `leftJoin(...).toList()` | ✅ 按各表的**表名**分组：两表 `{ topics: 行, category: 行 \| null }[]`、三表 `{ emp: 行, dept: 行\|null, cert: 行\|null }[]`（右表没匹配是 `null`；表重名时合成一个键）；四表以上退化为 `GojsJoined[]` |
| `leftJoin(...).page()` / `.select(...)` | `page()` 的 rows 是 `GojsRow[]`（平铺列是「别名__列」，别名是运行时 lambda 参数名，推不出）；`select` 投影 ✅ 推导，之后 `toList()` 不再适用 |
| `db.query("…")` | ⚠️ SQL 是字符串，编辑期不解析；用泛型给行类型：`db.query<GojsSchema["orders"]>("…")`，或继续 `@type` |
| `db.别名.xxx` | ✅ 按别名指向的库给行类型（声明里按 db.js 的别名生成）；未登记的别名访问不到（运行时也拒绝） |
| `db.use("别的库")` | ✅ 库名是字面量时按那个库给行类型（两库表结构不同不会误报）；变量库名走兜底，仍是当前库类型 |

> 列名的写法有一条要知道：**运行时**忽略大小写和下划线（`e.deptId` 就是 `dept_id`），
> 但 `d.ts` 里只有库里的真实列名。所以在 VS Code 里 `e.deptId` 会被 `checkJs` 标红 ——
> 这是故意的：同一个 `GojsSchema` 也用来标 `db.query` 的结果，而结果行的键是真实列名，
> 给驼峰别名会让 `row.deptId` 看起来能用、跑起来是 `undefined`。写蛇形最稳。

### 4.9.1 控制台里的「JS 应用」：概览 + 工作区

「更多 → JS 应用」（或 `#jsapp`）是两页：**概览**看"现在怎么样"，**工作区**改代码。
分开是因为两件事的版式冲突：仪表盘要宽、编辑器要高，挤在一页里两边都不好用。

#### 概览（宽屏仪表盘）

| 块 | 说明 |
|---|---|
| 6 张大数字 | 脚本数 / 累计调用 / 错误（带失败率）/ 超时 / 平均耗时（带 P95）/ 最慢一次 |
| 调用趋势 | 最近 60 分钟，一分钟一格。空桶也画（浅色柱），鼠标停上去有那一分钟的次数与错误数 |
| 最慢的 5 个 | 横向条形，一眼看出谁拖后腿 |
| 最近请求 | 200 条环形缓冲：时间 / 方法 / 路径 / 状态 / 耗时 / 脚本 / 错误 |

**这一页不列接口清单** —— 那是工作区资源管理器的事。统计页只回答"现在怎么样"，
把接口列上也只会把仪表盘挤成一张目录表。

统计只在内存里，**重启清零**；右上「清空统计」不影响脚本本身。

#### 工作区（树 + 多标签 + 底部面板）

```
┌──────────┬──────────────────────────────────┐
│ 资源管理器 │ 标签：topics.js ● ｜ index.js ×   │
│  api/     ├──────────────────────────────────┤
│    topics │  1  const reply = require(...)   │
│    ...    │  2  ...                          │
│  lib/     ├──────────────────────────────────┤
│  index.js │  问题 1 ｜ 输出 ｜ 试运行         │
└──────────┴──────────────────────────────────┘
```

从概览点「内容管理」直接进编辑页，不再弹确认（点这个入口本身就是明确要编辑）；
保存即生效的提醒常驻在工作区里。

| 能力 | 说明 |
|---|---|
| 当前站点徽标 | 编辑页左上角常驻一个只读徽标，显示**当前在改哪个站点**（站点名，悬停看地址）。主站控制台代管别的站点时也显示被代管的站点名，不会把 default 端口下的文件误认成 default 站点 |
| 资源管理器 | 按目录树列出本站点脚本；目录可折叠。**右键**：新建文件 / 新建目录 / 重命名移动 / 删除（侧栏底部有一行提示，右键是隐藏入口，不写等于没有） |
| 删除与标签 | 删除文件（手动右键或 AI `delete_file`）后进回收站，**对应标签自动关闭、不询问**（文件已不在磁盘上，留着只会读到不存在）；删目录则把它下面开着的标签一起关 |
| 多标签 | 同时开多个文件，切走再切回**内容与光标都还在**（每个标签一个编辑器实例，不是重新拉一遍） |
| 未保存标记 | 标签上一个小圆点，树里同名的文件也有一个 |
| 语法高亮 | 自写的 `gojs` 模式：只有 11 个关键字，不会把 `var` / `function` / `while` / `switch` 染成关键字（用 JS 模式会，那等于告诉用户"这么写是对的"） |
| 补全 | `Ctrl+Space`：内置全局（`db` / `Response` / `Request`…）、本文件的名字、**`require` 进来的模块导出**；打在点后面自动弹 |
| 静态前端文件 | `wwwroot/` 下的 `.html/.css/.js` 按各自标准模式高亮，补全都用本地 vendor 的 CodeMirror 5 模式 + 常用标准候选（HTML 标签/属性、CSS 属性/取值/选择器、ES 内置/DOM API，外加本文件声明与 `id/class`）。HTML 里的内嵌 `<script>` / `<style>` 跟随所在区域给 JS / CSS 补全，不会拿标签候选去补 JS；只做标准提示，不推断类型、不建跨文件索引；gojs 脚本仍走原来的模式与补全 |
| 实时检查 | 停手 300ms 后调后端解析（只解析，不执行），出错那行标红，**底部「问题」页签**里写「文件 行:列 + 人话」；点一条直接跳到那一行 |
| 保存 | `Ctrl+S` 或右上「保存」：写盘 → **下次请求即生效**，不用重启。多个文件都改过时出现「全部保存」 |
| 试运行 | 底部「试运行」页签：选方法、填查询串与请求体（`{…}` 当 JSON、`a=1&b=2` 当表单），`Ctrl+Enter` 运行；结果自动切到「输出」页签 |
| 关闭标签 | 标签上的 `×` 或 `Ctrl+W`；有未保存改动会先问一句 |
| 专注模式 | 右上「专注」：藏起顶栏、资源管理器与底部面板，编辑器占满窗口（实测 590px → 826px）。`Esc` 或再点一次退出 |

**文件增删改**（`POST /api/jsapp/new|rename|delete`，只允许本机）：

- 新建文件按路径自动建父目录，初始内容带三行注释 + 一句 `Response.Ok`（空文件点开是一屏白）
- 删除**不真删**：挪进 `<数据目录>/.jsapp-trash/<站点>/<时间戳>/`，保留 7 天，顺手清理过期的
- 删掉或改名一个开着的文件，标签会跟着关掉/改名 —— 否则下一次保存会写回旧路径

**只回滚一代**：每次保存前把旧内容备份到 `<数据目录>/.jsapp-backup/<站点>/`（不在
站点目录里，所以不会被当成接口访问）。

**试运行不是仿真**：它把请求转给 `/app/*` 同一条执行路径（鉴权、路径越界、超时、
事务收尾、`console` 日志全都一样），只是把响应收回来显示在底部「输出」里。所以看到的
状态码和返回体，就是浏览器直接访问那个地址会拿到的。

一个必须知道的点：**它跑的是磁盘上那份脚本**。有未保存改动时会先保存再运行 ——
否则你看到的会是旧代码的结果，「改了没生效」是最难查的一类错觉。

**正文按长相定类型**：正文框只有一个，没有选类型的地方，所以省了 Content-Type 时
按内容猜 —— `{` / `[` 开头当 JSON，含 `=` 当表单（`a=1&b=2`），其余当纯文本。
这样可以放心地填 `kw=张&dept=2` 去测表单接口（`Request.Form` 会有值），
填 `{"a":1}` 去测 JSON 接口（`Request.BodyJSON()` 能解）。接口里也可以显式给
`"contentType": "..."` 覆盖猜测结果。

**列名补全**：`db.query` 的返回值是哪张表的行，编辑器**自己看得懂** ——
表名就写在你的 SQL 里，不用额外声明：

```js
const rows = db.query("select id, name, salary from employees");

rows[0].        // ← 打这个点：id / name / salary（只有 select 里点的这几列）
```

推断的边界很紧，**推不出来就不推**（宁可没补全，也不给错列）：

| 写法 | 能不能推 |
|---|---|
| `select * from t` | ✅ 整表的列 |
| `select a, b from t` | ✅ 只有 a、b |
| 带 JOIN / GROUP BY / HAVING / UNION / 子查询 | ❌ |
| 列有别名（`a as aa`）、函数或聚合（`count(*)`） | ❌ |
| 表不存在（比如脚本里现建的） | ❌ |
| SQL 是拼出来的（`"… where a = " + x`） | ❌ |

推不出来时（或者你想收窄/校正），写一行注解：

```js
/** @type {GojsSchema["employees"][]} */
const rows = db.query("select id, name from employees join departments d on d.id = employees.dept_id");
```

注解**优先于推断**。行里的 `employees` 也有补全：打到 `GojsSchema["` 时按 `Ctrl+Space`
会列出本库所有表名。

这一行注解在 VS Code 里同样生效 —— 两边认的是 `gojs.d.ts` 里的 `GojsSchema`，语义不会分叉。

**悬停**：鼠标停在名字上会说明它是什么 ——

| 停在哪 | 看到 |
|---|---|
| `db` | `db  对象` |
| `db.query` | `query  (sql, ...params)` |
| `rows`（注解过的） | `rows  行数组 · 表 employees` |
| `rows[0].salary` | `salary  numeric(10,2)  列 · 表 employees` |
| `reply.ok` | `ok  (data)  来自 lib/reply.js` |
| 字符串 / 注释 / 关键字 | 不弹 |

三条边界：

1. **只有本机能改、能运行**。改脚本等于让服务器执行任意 JS（能读 wwwroot、能查库、
   能出网），所以远程会话可以**看**，但保存与试运行都是灰的 —— 和"配置只能本机改"同一个理由。
2. **冲突不覆盖**。打开时会记下文件的版本号，保存时带回去；磁盘上的版本变了就报
   「文件在磁盘上被改过了」，让你重新打开 —— 免得把外部编辑器的改动顶掉。
3. **有语法错误要你确认**。检查出错仍允许保存（可能你正改到一半），但会先问一句，
   因为保存后这个接口就会一直 500。

### 4.10 静态文件（`/wwwroot/*`）

把页面、样式、图片、音视频放进站点的 `web/<站点>/wwwroot/`，就能按路径直接访问 ——
**不执行、原样发出去**（每个站点的静态文件跟着站点走，见 §4.13）：

```
web/default/wwwroot/index.html   →  /wwwroot/
web/default/wwwroot/css/app.css  →  /wwwroot/css/app.css
web/default/wwwroot/img/logo.png →  /wwwroot/img/logo.png
web/default/wwwroot/video/a.mp4  →  /wwwroot/video/a.mp4
```

**副站点的简写地址**：副站点没有控制台（根 `/` 不是单页应用），所以静态文件
可以直接挂在站点根上，地址省掉 `/wwwroot`：

```
web/test/wwwroot/recursive.html  →  /recursive.html   （也可 /wwwroot/recursive.html）
web/test/wwwroot/css/app.css     →  /css/app.css
```

两种写法指向同一份文件、同一套规则（类型/Range/缓存/越界 403 全都一样）；
`/wwwroot/*` 保留是为了兼容老地址。**主站点不支持简写** —— 它的 `/` 是控制台，
给了静态就会把控制台路由顶掉；主站点只能用 `/wwwroot/*`。

| 行为 | 说明 |
|---|---|
| 目录 | 访问目录只找 `index.html`，**不列目录**（不把"这里有什么文件"告诉所有人） |
| 类型 | 按扩展名给 `Content-Type`：html/css/js/json/txt/svg/png/jpg/gif/webp/ico、woff2/ttf、mp4/webm、mp3/wav/ogg、pdf、wasm…认不出的一律 `application/octet-stream`（下载而不是乱猜） |
| 拖进度条 | 支持 `Range`（206）—— 音视频不加这条就没法 seek，Safari 干脆不播 |
| 缓存 | `Cache-Control: no-cache` + `Last-Modified`：文件没改回 304，改了刷新就是新的 |
| 大文件 | 流式发送，不读进内存 |
| 越界 | `..`、反斜杠、符号链接逃逸一律 **403**（和 `/app/*` 同一套判据） |

和 `web/` 的区别一句话：**`web/` 是代码（会被执行），`wwwroot/` 是文件（只发出去）**。
所以别把 `.js` 放进 `wwwroot/` 当接口 —— 那只会被当静态文件下载下来。

首次启动会放一个示例 `index.html` 进去，改它或删掉都行（不会覆盖你已有的）。

### 4.11 跨域（CORS）

页面和接口不在同一个源（端口不同也算不同源）时，浏览器会拦下请求。开启跨域后
`/app/*` 与 `/wwwroot/*` 都会带上 CORS 头。

先回答一个绕不开的问题：**为什么不能"默认全放行、什么都不用配"？**
因为浏览器会先发一个预检（`OPTIONS`），这一发里**没有任何业务内容** —— 后端只能靠
"我事先知道谁被允许"来回答。没有这个出处，唯一的选项就是一律放行，等于任何网站
都能用访客的浏览器打你的接口（跨站写请求会真的执行）。所以策略必须有个地方写，
区别只在于写在哪儿、要不要碰脚本。

四种方式，按"对脚本的侵入"从小到大排：

| 方式 | 写在哪 | 适合 |
|---|---|---|
| **`web/cors.json`** | 一个配置文件 | 给某些接口开跨域，**脚本一个字都不改**（推荐） |
| 设置页全局 | 设置页 / `config.json` | 整站都要开 |
| `Response.Cors(...)` | 脚本里一句（放业务之前） | 允许谁要**运行时**才算得出来 |
| `// @cors` 注释 | 脚本顶部一行 | 想连预检都不触碰任何代码 |

四者可以共存，优先级是：**脚本里设的（注释 / `Response.Cors`）> `cors.json` > 全局配置**
（越具体的越优先；同一个接口建议只用一种，见文末第 3 条）。

`Response.End()` 是这四者共用的小工具：它让脚本**立刻收场**，之后的代码一行都不执行
（引擎级终止，写在函数里、循环里都有效）。`Response.Cors` 答预检时用的就是它。

#### 方式一：`web/cors.json`（脚本零改动）

把规则集中写在 `<数据目录>/web/<站点>/cors.json`，脚本文件里一个字都不用动：

```json
{
  "rules": [
    { "path": "api/partner", "origins": ["https://partner.example.com", "https://ops.example.com"] },
    { "path": "api/*", "origins": ["*"] },
    { "path": "api/me", "origins": ["https://a.example.com"], "credentials": true }
  ]
}
```

| 字段 | 说明 |
|---|---|
| `path` | **URL 里 `/app` 之后的部分，不带 `.js`**：`api/topics` 对应 `web/api/topics.js` |
| `origins` | 允许的来源，写全（协议+主机+端口）；`["*"]` 表示任意来源 |
| `credentials` | 允许跨域带 cookie |

- 结尾带 `*` 是**前缀匹配**（任意深度）：`api/*` 管住 `api/` 下面所有接口
- 不带 `*` 是**精确匹配**
- 多条命中时**最具体的那条赢**（精确 > 更长的前缀），不按文件里的先后顺序。
  所以可以写一条 `api/*: ["*"]` 放开整个目录，再用 `api/admin: ["https://a.com"]`
  把其中一个收紧 —— 精确规则**能收紧，不会被前缀盖掉**
- 改完保存即生效（按 mtime 重读），不用重启
- 文件坏了（JSON 写错）只是这段配置不生效，业务照常跑，服务端日志会报一次

这一档最适合"我不想在业务文件里看到任何跨域相关的东西"。

#### 方式二：整站（设置页 / `config.json`）


```json
"jsapp": {
  "cors": {
    "enabled": true,
    "origins": ["http://localhost:3000", "http://127.0.0.1:5173"],
    "credentials": false,
    "maxAgeSec": 600
  }
}
```

| 字段 | 说明 |
|---|---|
| `enabled` | 总开关。默认关：开了等于任何（或名单内的）网站都能用访客浏览器打这些接口 |
| `origins` | 允许的来源，**写全**：协议 + 主机 + 端口，末尾不带斜杠。**留空 = 任意来源** |
| `credentials` | 允许跨域带上 cookie。打开后 `Allow-Origin` 不再是 `*`，而是回显来源 |
| `maxAgeSec` | 预检结果缓存多久，默认 600 秒（预检本身不执行脚本，只回头） |

**前端这样调**（示例：跳板页在 `http://localhost:3000`，接口在 `http://127.0.0.1:8080`）：

```js
// 普通请求：不带 cookie
const res = await fetch("http://127.0.0.1:8080/app/api/topics?size=10");
const body = await res.json();

// 带 cookie（脚本里自己 Set-Cookie 的那种会话）：两边都要开
const res2 = await fetch("http://127.0.0.1:8080/app/api/me", {
    credentials: "include"          // ← 前端这侧
});
```

带凭据时，服务端要同时配 `credentials: true`，并且 `origins` 不能留空：

```json
"cors": { "enabled": true, "credentials": true,
          "origins": ["http://localhost:3000"] }
```

脚本这边不用做任何事 —— 头是宿主加的。如果要给某个接口单独加自定义响应头，
照常 `Response.Header(...)`，两者不冲突：

```js
Response.Header("X-Request-Id", "abc123");
Response.Json({ ok: true });
```

**验证预检**（真出问题时先看这条，浏览器控制台只会说"被 CORS 拦了"）：

```bash
curl -i -X OPTIONS http://127.0.0.1:8080/app/api/topics \
  -H "Origin: http://localhost:3000" \
  -H "Access-Control-Request-Method: POST" \
  -H "Access-Control-Request-Headers: content-type"
```

应当看到 `204`，外加：

```
Access-Control-Allow-Origin: http://localhost:3000
Access-Control-Allow-Methods: GET, POST, PUT, PATCH, DELETE, OPTIONS
Access-Control-Allow-Headers: content-type
Access-Control-Max-Age: 600
Vary: Origin
```

四个容易踩的点：

1. **`Origin` 要一字不差**。`http://localhost:3000` 和 `http://127.0.0.1:3000`
   是两个来源；多一个尾部斜杠也不匹配。
2. **`*` 不能和 cookie 一起用**。浏览器规范禁止，所以带凭据时服务端回显具体来源，
   名单必须写实。
3. **错误响应也带 CORS 头**（这是宿主做的）。否则接口 500 时浏览器只会报跨域失败，
   真正的报错被藏起来 —— 那是最难查的一类问题。
4. **不在名单里的来源不会被拒**，只是不回头（浏览器自己拦）。这样同源调用、
   `curl` 调试都不受影响。

#### 方式三：脚本顶部一行声明（`// @cors`）

全局配置是"一刀切"。如果只有一两个接口要对特定合作方开放，不用动全局配置，
在脚本**最上面**写一行注释就行：

```js
// @cors https://partner.example.com, https://ops.example.com

// 下面全是业务，没有一行是为跨域服务的
const rows = db.query("select id, name from topics");
Response.Json({ rows: rows });
```

就这样。允许谁来跨域写在注释里，**预检和响应头都由宿主处理** ——
浏览器先发的 `OPTIONS` 在脚本执行之前就被答完了，脚本里不需要 `if ... return`，
也不需要认识 CORS。

三种写法：

```js
// @cors https://a.example.com, https://b.example.com    名单（逗号或空格分隔都行）
// @cors *                                              任意来源
// @cors-credentials                                     允许跨域带 cookie（配合上面那条）
```

| 声明 | 效果 |
|---|---|
| `// @cors` + 来源 | 这些来源的跨域请求放行；其它来源不加头（浏览器自己拦） |
| `// @cors *` | 任意来源放行 |
| `// @cors-credentials` | 额外回 `Allow-Credentials: true`，并把 `*` 改成回显来源 |
| 写错了（`// @cors` 后面没来源） | 该接口直接 500 并说明正确写法，不静默失效 |

规则细节：

- **必须在文件顶部**（最多看前 20 行）。扫到第一行代码就停 ——
  藏在第 200 行的 `@cors` 不会生效，那种"配置在哪"的问题最难查。
- 宿主已经在 `handleJSApp` 里处理完了，所以 **404 / 500 的响应也带 CORS 头**，
  浏览器能看到真正的错误，而不是一句"被 CORS 拦了"。
- 和全局配置同时存在时，**脚本声明优先**（后设置的头覆盖先设置的）。
  但别指望这样"叠加"：全局名单命中时，预检由全局答，脚本声明根本轮不到。
  一个接口只挑一种方式。

#### 方式四：脚本里 `Response.Cors(...)`（应答即收场）

来源如果要在运行时才算（比如合作方白名单存在租户表里），配置和注释都写不了。
这时用 `Response.Cors(...)` —— 它在脚本里，但**依然不需要 `if ... return`**：

```js
const tenant = db.one("select cors_origin from tenants where id = ?", Request.Int("tenant", 0));
Response.Cors(tenant.cors_origin);

// 下面照常写业务：普通请求一定会执行到这里
const rows = db.query("select id, name from topics limit 20");
Response.Json({ rows: rows });
```

`Response.Cors(...)` 的参数和 `cors.json` 的 `origins` 一样（字符串并列写，
`"*"` 表示任意来源），最后可以跟一个选项对象：

```js
Response.Cors("https://a.example.com", { credentials: true, maxAge: 1800 });
```

它什么时候"停"：

| 请求 | 行为 |
|---|---|
| 预检 `OPTIONS` | 设好 204 + 三个头，**终止脚本** —— 后面的业务一行都不跑 |
| 普通请求，来源命中 | 设好响应头，**继续**往下执行 |
| 普通请求，来源不命中 | 不设头，**继续**（浏览器自己拦，服务端不拒） |
| 没有 `Origin`（同源/curl） | 什么都不设，**继续** |

"终止"是引擎级的（`Response.End()` 用的也是它）：不管 `Response.Cors` 写在顶层、
函数里还是循环里，之后的代码都不会执行。所以唯一要遵守的规矩是
**把它放在业务语句之前** —— 否则预检会先跑到那些语句上去。

想手动结束脚本（比如"参数不对，已经回错了，别往下走"）用同一个机制：

```js
if (id <= 0) {
    Response.Fail(400, "id 不合法");
    Response.End();      // 后面不用再写 return
}
```

> 一句话选择：**名单固定 → 写 `web/cors.json`（脚本零改动）；名单要运行时才算 →
> `Response.Cors(...)`（脚本里一句，不用 if/return）。**

### 4.12 类型标注：`type()` 与 `as()`

gojs 没有类型语法，但"这是一个什么形状的值"经常需要在代码里说清楚 —— 尤其是
`db.query` 和 `JSON.parse` 的结果。两件小工具解决它：

```js
const Employee = type("employees");                              // 库表的行类型
const ApiUser  = type({ id: "number", name: "string",
                        tags: ["string"], nick: "string?" });    // 自定义形状

const rows = as(Employee, db.query("select id, name from employees"));
const u = as(ApiUser, JSON.parse(Request.Body));
if (u === null) {
    Response.Fail(400, "请求体格式不对");
    return;
}
```

`type(...)` **造**类型，`as(...)` **用**类型标注（并检查）一个值。

| 行为 | 说明 |
|---|---|
| 匹配 | 原样返回那个值（不复制、不改写） |
| **不匹配** | 返回 **`null`**，不抛错 —— 用 `if (x === null)` 判断，和 `db.try` 一个路子 |
| 数组 | 只看**第一行**（5 万行逐行验会把请求拖慢几十毫秒）；空数组直接通过 |
| 结构兼容 | 值里出现的键必须在类型里；**类型里有、值里没有不算失败**（`select id, name` 这种子集是正常的） |
| 字段名 | 大小写不敏感（库里 `dept_id`，脚本里写 `deptId` 也认） |
| 可空 | 类型里写 `"string?"`；`NOT NULL` 的列给 `null` 会判定失败 |

`type(...)` 写错是**代码错误，当场抛**：

```
type("employes") → 库里没有这张表；现有：articles, big_demo, departments, employees, topics
type({ id: "int" }) → 不支持的类型 "int"，可用："number" / "string" / "boolean" / "any" / "object"
```

类型词只有这些，多的不做（再多就变成 JSON Schema）：

| 写法 | 期望的 JS 类型 |
|---|---|
| `"number"` | 数字 |
| `"string"` | 字符串（**`numeric` 和日期时间也是这个** —— 和实际拿到的一致） |
| `"boolean"` | true / false |
| `"any"` / `"object"` | 不检查 |
| `"xxx?"` | 同上，且允许 `null` |
| `["string"]` | 字符串数组（只看第一个元素；不支持多维） |

> 为什么要 `as` 而不是 `as` 关键字：类型在这里是个**普通对象**，所以能赋值、传参、
> 从模块导出；也正因为它在运行期真实存在，`as` 才能真的检查值，而不只是给编辑器看。

**编辑器里也认**：`const rows = as(Employee, …)` 之后，`rows[0].` 有列名补全
（库表类型给整表列；自定义形状给 `type({...})` 里写的字段，悬停会标"自定义类型"）。

### 4.13 多站点

一个进程可以同时跑多个 HTTP 站点：**每个站点一个端口、一套脚本、一套静态资源、
一组能访问的库**。控制台只在主站点上，其余站点只有 `/app/*` 与 `/wwwroot/*`。

```
<数据目录>/
  config.json
  web/
    default/            ← 主站点（控制台）
      index.js  api/  lib/  jsconfig.json  gojs.d.ts
      wwwroot/          ← 这个站点的静态文件，对外是 /wwwroot/*
    blog/               ← 第二个站点
      api/who.js
      wwwroot/index.html
```

URL 与目录的对应关系：

| 请求 | 落在哪 |
|---|---|
| `:8080/app/api/users` | `web/default/api/users.js` |
| `:8081/app/api/who` | `web/blog/api/who.js` |
| `:8081/wwwroot/logo.png` | `web/blog/wwwroot/logo.png` |

两个端口上是**两套互不相干的脚本树**：同一个 `api/who.js` 可以各写一份，互不覆盖。

#### 配置

```json
{
  "mainSite": "default",
  "sites": [
    { "name": "default", "port": 8080 },
    { "name": "blog", "port": 8081 }
  ]
}
```

每站点能访问哪些库在 `web/<名字>/db.js` 里（见 §4.5），不在这份 JSON 里。

| 字段 | 说明 |
|---|---|
| `name` | 同时是目录名（`web/<name>/`），只能用 `[a-z0-9_]`、不能以数字开头；**建好之后不能改名** |
| `port` | 该站点的端口。主站点的这个值跟着 `network.httpPort` 走（设置页「连接」里的控制台端口） |
| `remote` | 是否对外监听（同 `network.httpRemote`，主站点也跟它走） |
| `enabled` | 默认 `true`；`false` 表示启动时不监听 |
| `hosts` | 这个站点的域名（多个用数组）。一字段两用：HTTPS 证书 SAN + 主站点端口上的 Host 分流，详见下方 |
| `httpsPort` | 该站点的 HTTPS 端口，`0`（默认）= 不开。和 `port` 是两个独立端口，两个协议可同时服务 |
| `certSource` | `ca`（默认，系统根证书签发）/ `custom`（自有证书）。整站一张证书时用 |
| `domainCerts` | SNI 用：`[{host,source},...]`，给同一站点的不同域名各自指定证书来源。空 = 整站共用一张（老行为）；详见下方 |
| `forceHttps` | 默认 `false`。`true` 时 `port` 上的 GET/HEAD 会 301 到 `httpsPort`，并让 HTTPS 响应带 HSTS。需要 `httpsPort > 0` 才生效 |

#### 全局 Server 响应头

`config.json` 的 `network.serverName` 是所有 HTTP 站点（控制台 + 各网站，HTTP 与
HTTPS 都一样）响应头 `Server` 的值，出厂预填 `SmartDev`：

```json
{ "network": { "serverName": "SmartDev", "httpPort": 18000, "..." : "..." } }
```

设置页「连接 → 端口 → 服务器名称」可以改，**改完立即生效、不用重启**；留空就
不发这个头（回到 Go 默认的不暴露状态）。老配置文件里没有这个字段时启动时自动
补成 `SmartDev`；显式清空（写成 `""`）不会被覆盖。

#### 每域名独立证书（SNI）

一个站点可以绑多个域名，而不同域名可能用不同来源的证书（例如一个自签、一个是
外部 CA 签的），一张证书装不下不同的信任链。`domainCerts` 让每个域名各自一张，
TLS 握手时按客户端发来的域名（SNI）选对应证书：

```json
{
  "name": "default", "httpsPort": 18443,
  "hosts": ["a.example.com", "b.example.com"],
  "domainCerts": [
    { "host": "a.example.com", "source": "ca" },
    { "host": "b.example.com", "source": "custom" }
  ]
}
```

- `source=ca`：用系统根证书给这个域名单独签一张（SAN 只有它自己）；`source=custom`：
  上传自有证书/私钥。
- `domainCerts` 为空（默认）时**完全走老行为**：整站一张证书，`hosts` 全写进它的
  SAN，不影响任何现存配置。
- 证书文件存在 `tls/sites/<站点名>/<域名>.crt|key`（私钥 0600），改任一域名证书
  都会自动重绑 HTTPS 监听，不用重启。
- IP 直连或客户端不带 SNI 时退回第一张能加载的证书（浏览器可能提示域名不匹配，
  属正常）。
- 控制台「JS 应用 → 站点 → HTTPS」卡片勾选「每个域名独立证书」后，逐域名选来源、
  签发或上传；状态直接显示每个域名证书的到期日。
- 重建根证书时，只重签 `ca` 来源的域名证书，`custom` 的不动。

老配置里写在 JSON 中的 `dbs` / `defaultDB` 会在启动时自动迁进对应站点的 `db.js`，
并从 `config.json` 清掉 —— 之后只有 `db.js` 一处生效。

`docs/godb 多站点设计.md` 是这份配置的设计记录（为什么这么切、放弃了什么）。

#### 强制 HTTPS（`forceHttps`）

站点同时开着 `port` 与 `httpsPort` 时，可以选一个方向：**两个端口各管各的**（默认），
或者**明文全部跳去 HTTPS**。后者打开 `forceHttps`：

```json
{ "name": "blog", "port": 8081, "httpsPort": 8443, "forceHttps": true,
  "hosts": ["blog.example.com"] }
```

打开后：

| 请求 | 行为 |
|---|---|
| `GET` / `HEAD` 打到 8081 | **301** 到 `https://<Host>:8443<原路径与查询串>` |
| `POST` / `PUT` / `PATCH` / `DELETE` 打到 8081 | **不跳**，照原样处理 |
| 任何请求打到 8443 | 正常处理，响应带 `Strict-Transport-Security: max-age=86400` |

几条刻意的取舍：

- **默认关**。本地开发常直接用 `127.0.0.1:8080`，自动跳转会变成自签证书的警告页；
  HSTS 还会被浏览器记住，误开后要手工清 —— 这个决定留给用户自己开。
- **带 body 的请求不跳**：301 会把方法改成 GET 并把 body 丢掉，一次写操作悄悄变成读操作，
  比不跳更危险。真要强制，用户第一次进来是页面加载的 GET，那时已经跳过去了。
- **HSTS 只给 24 小时**（不是一年）：内网/教学库，用户可能要临时关掉 HTTPS 排查问题；
  一年起步会让人连"忽略警告继续"都不给。
- **只换 scheme + 端口**，路径与查询串原样带过去，书签不会掉页。
- 控制台里在「JS 应用 → 站点 → HTTPS」卡片上有「强制 HTTPS」勾选框；
  没填 HTTPS 端口时它是禁用的（没有跳转目标）。

#### 一个端口 + Host 分流（前面挂 nginx 时）

默认的"每站点一个端口"很直观，但前面挂了 nginx / 网关时，往往只想对外开**一个**端口，
按域名把请求转给不同站点。这时给站点配上 `hosts`，**只在主站点端口**上按 Host 头分流：

```json
{
  "mainSite": "default",
  "sites": [
    { "name": "default", "port": 8080, "hosts": ["godb.example.com"] },
    { "name": "blog", "port": 8081, "hosts": ["blog.example.com"] }
  ]
}
```

nginx 把所有域名都转发到 `127.0.0.1:8080`（`proxy_set_header Host $host` 保留域名），
godb 自己按 Host 把请求送进对应站点：

| Host 头 | 落在哪 |
|---|---|
| `blog.example.com` | `web/blog/`（脚本、静态都按 blog 走） |
| `godb.example.com` | 主站点（控制台） |
| 其它域名 / IP 直连 / 没配 hosts | 主站点 |

规则和边界：

- **只看 Host**，不看路径和查询串；Host 里的端口会去掉、大小写不敏感。
- `hosts` 和 HTTPS 证书域名是**同一份配置**：不开 HTTPS 也能用它分流（关 HTTPS 不会清掉 hosts）。
- 同一个域名不能配给两个站点，保存配置时会报错。
- **只在主站点端口分流**；副站点自己的端口（如 `:8081`）仍是一端口一站点，不受 Host 影响。
- 命中副站点后，那个站点的 `db.js` 白名单、脚本树、cookie 全部按目标站点走 —— 和直接访问
  它的端口等价。副站点没有控制台，`/api/*` 仍是 404。

#### 控制台里管：设置 → 站点

| 能做的 | 说明 |
|---|---|
| 看每个站点的端口、运行状态 | 「运行中 127.0.0.1:8081」和「未启动：端口被占」是两种不同的红/绿徽标 |
| 改「可访问的库 / 默认库」 | 写进该站点的 `web/<名字>/db.js`，下一次请求就生效；直接改文件也一样 |
| 新增 / 删除站点 | 保存后立即生效，新站点的 `web/<名字>/`、`wwwroot/` 和 `db.js` 会自动建好 |
| 临时**停止 / 启动** | 只改本次进程的监听，**不写配置** —— 重启后按「启用」走 |
| 改「启用」 | 这个会存盘，走底部的「保存并应用」 |

主站点不能停用、也不能停止：控制台就在它上面，停了之后只能在服务器上改配置重启。

#### 两条必须知道的

**1. 站点不是安全边界。** PG 端口仍然是一个端口服务所有库；副站点能跑的脚本照样
读写它被允许的库。`allowDbs` 只是「这个站点的脚本能碰哪些库」，不是授权体系。

**2. 选库 cookie 按站点分名。** 浏览器**不区分端口** —— `localhost:8080` 和
`localhost:8081` 共用同一份 cookie。所以「当前库」按站点记名
（`godb_db_blog`），主站点保持原名 `godb_db`。不这么做的话，「在 A 站点切了库，
B 站点跟着变」。会话不存 cookie —— 走前端生成的 `X-Godb-Session` 头，
天然不跨站点携带（见 README「会话与事务保持」）。

#### 一个端口被占时

保存配置不会整次失败：**起不来的那个站点单独标记**，控制台与其它站点照常。
设置页会弹一条「设置已保存；站点 blog 的端口 8081 无法监听：…」——
那句话说明的是「这个站点没起来」，不是「配置没存」。

## 五、完整示例

数据目录里自带 **7 个脚本**，每个只讲一件事 —— 打开控制台「JS 应用」看到的就是这些，
不是一堆需要逐个读懂的样例：

| 文件 | 讲什么 | 地址 |
|---|---|---|
| `index.js` | 最小接口（3 行） | `/app` |
| `api/topics.js` | 列表 + 分页 + 搜索（手写 SQL） | `/app/api/topics?page=1&size=5&q=入门` |
| `api/topic.js` | 取一条 + 404 处理 | `/app/api/topic?id=3` |
| `api/topic-create.js` | 新增（`db.tx` 事务） | `POST /app/api/topic-create` |
| `api/employees-lambda.js` | 链式查询 + 投影 + 动态筛选 | `/app/api/employees-lambda?size=5` |
| `api/users/[id].js` | 路径参数 | `/app/api/users/42` |
| `lib/reply.js` | 拆模块（`require` / `module.exports`） | 被上面三个 `require` |

> `topics` 系列要先有 `topics` 表（建表 SQL 在 `docs/gojs 示例工程/README.md`，
> 控制台 SQL 区执行一次即可）；`employees-lambda` 用的是内置示例数据
> （控制台「载入示例数据」一点就有）。**其余教学示例**（CORS、两表 join、更多分页写法）
> 都在 `docs/gojs 示例工程/`，需要时整目录拷进站点 —— 不占着平时的列表。

下面 §5.1~5.4 是把这套东西拆开讲的**讲解版**：用的是内置示例数据（`employees` /
`departments`），出现的 `web/api/employees.js`、`employee-create.js`、`departments.js`
都是**你自己新建文件时随意的起名**，不是自带的文件 —— 路由跟文件名走，叫什么都能跑。
想直接看现成的，用上表那 7 个。

### 5.1 列表 + 分页

`web/api/employees.js`

```js
const page = Request.Int("page", 1);
const size = Request.Int("size", 20);
const dept = Request.Int("dept", 0);

const q = db.from("employees")
    .select("id", "name", "title", "salary", "active")
    .orderBy("id");
if (dept > 0) {
    q = q.where("dept_id = ?", dept);
}

const p = q.page(page, size);   // { rows, total, page, size, pages }

Response.Ok(p);
```

```
GET /app/api/employees?page=2&size=5&dept=1
```

### 5.2 详情

`web/api/employee.js`

```js
const id = Request.Int("id", 0);
if (id === 0) {
    Response.Fail(400, "id required");
    return;
}

const row = db.one(
    `select e.id, e.name, e.title, e.salary, d.name as dept_name
       from employees e
       left join departments d on d.id = e.dept_id
      where e.id = ?`,
    id
);

if (row === null) {
    Response.Fail(404, "not found");
    return;
}
Response.Ok(row);
```

### 5.3 新增

`web/api/employee-create.js`

```js
if (Request.Method !== "POST") {
    Response.Fail(405, "method not allowed");
    return;
}

const body = Request.BodyJSON();
if (body === null || body.name === null) {
    Response.Fail(422, "name required");
    return;
}

const [row, err] = db.try(
    `insert into employees (name, dept_id, title, salary, active)
     values (?, ?, ?, ?, ?) returning id`,
    body.name,
    body.dept_id,
    body.title,
    body.salary,
    true
);

if (err !== null) {
    Response.Fail(500, err.text);
    return;
}

Response.Status(201);
Response.Ok({ id: row.id });
```

### 5.4 分组统计

`web/api/stats.js`

```js
const rows = db.query(`
    select d.name as dept,
           count(e.id) as headcount,
           coalesce(sum(e.salary), 0) as total_salary
      from departments d
      left join employees e on e.dept_id = d.id and e.active = true
     group by d.id, d.name
     order by total_salary desc
`);

const out = rows.map((r) => {
    const n = Number(r.headcount);
    const sum = Number(r.total_salary);
    return {
        dept: r.dept,
        headcount: n,
        totalSalary: sum,
        avgSalary: n > 0 ? Math.round(sum / n) : 0
    };
});

Response.Ok(out);
```

### 5.5 拆模块

`web/lib/reply.js`

```js
const ok = (data) => {
    Response.Ok(data);
};

const fail = (code, msg) => {
    Response.Fail(code, msg);
};

module.exports = { ok, fail };
```

`web/api/departments.js`

```js
const reply = require("../lib/reply");

const rows = db.query("select id, name, budget, city from departments order by id");
reply.ok({ count: rows.length, rows: rows });
```

## 六、从 C 过来

| C | gojs |
|---|---|
| `int x = 1;` | `let x = 1;` |
| `const int N = 10;` | `const N = 10;` |
| `char *s = "abc";` | `let s = "abc";` |
| `int a[3] = {1,2,3};` | `let a = [1, 2, 3];` |
| `struct { int id; } p;` | `let p = { id: 1 };` |
| `p->id` | `p.id`（`->` 和 `.` 合并成一个 `.`） |
| `printf("%d\n", x);` | `console.log(x);` |
| `if (p == NULL)` | `if (p === null)` |
| `if (x > 0 && y > 0)` | 一样 |
| `x ? a : b` | 一样 |
| `for (int i = 0; i < n; i++)` | `for (let i = 0; i < n; i++)` |
| `while (x > 0)` | `for (; x > 0;)`（没有 while，写出来会提示替代写法） |
| `switch / case / break` | `if / else if / else` 链（没有 switch；gojs 本来也不支持贯穿） |
| `#include "x.h"` | `require("./x")` |
| `malloc` / `free` | 不需要，自动回收 |
| 指针 / 取地址 | 没有 |
| `sizeof` | 没有 |
| `int` / `float` 区分 | 没有，只有一种数字 |

三个容易踩的地方：

1. **数字只有一种**。`1 / 2` 是 `0.5`，不是 `0`。要整除写 `Math.floor(a / b)`。
2. **判等用 `===`**。写 `==` 会直接报错，并提示改成 `===`。
3. **每行要分号**。不写会在那一行报错（不会自动补）。

## 七、错误与排查

脚本报错意味着**代码有 bug**（访问了 `null`、变量名拼错、SQL 写错）。这类错误不该被吞掉，
它直接变成 500 + 完整堆栈，让问题暴露出来。业务上的"预期失败"用第四章的返回值判断处理。

### 7.1 脚本报错的返回

```json
{
  "error": "RuntimeError",
  "message": "Cannot read property 'length' of null",
  "file": "web/api/employees.js",
  "line": 12,
  "column": 9
}
```

状态码 500。服务端日志同时打出调用栈：

```
[app] a1b2c3 /app/api/employees 500 3.2ms
  RuntimeError: Cannot read property 'length' of null
    at handle (web/api/employees.js:12:9)
    at <top> (web/api/employees.js:1:1)
```

### 7.2 超时

单次请求默认 5 秒，超时返回 500：

```json
{ "error": "TimeoutError", "message": "script exceeded 5000ms" }
```

### 7.3 常见错误

| 现象 | 原因 |
|---|---|
| `x 未定义` | 变量没声明，或 `const`/`let` 写在下面（先声明后使用） |
| `Cannot read property "x" of null` | 上一行的查询或取值返回了 `null`，忘了判空 |
| `SyntaxError` 带行列 | 括号/引号没闭合，或者这一行少了分号 |
| `gojs 不支持 ==` | 改成 `===` |
| `gojs 不支持 function` | 改成 `const f = () => {}` |
| 查到空数组 | 参数传错类型（字符串传给了数字列） |
| 字段取到 `null` | 字段名拼错，注意用的是 SQL 里的别名 |

## 八、限制

| 限制 | 后果 | 规避 |
|---|---|---|
| 一切同步 | 一个请求只能串行等数据库 | 要并发就拆成多个请求，由前端并发 |
| 5 秒超时 | 大报表跑不完 | 分批查，或者把计算压到 SQL 聚合里 |
| **慢脚本会占表锁** | godb 是表级锁，脚本里开了事务不提交，整张表被堵 | 尽量单语句完成；必须开事务就尽快提交 |
| 模块按请求重跑 | 每个请求都会执行模块顶层代码 | 模块顶层只放函数定义 |
| 路径参数只吃最后一段 | `/users/42/posts` 这种做不到 | 用查询串 `?userId=42` |
| 静态文件没有压缩/合并 | 每个文件一个请求，大站点首屏慢 | 前端自己打包；或者在大站点外面套 nginx |
| 出网是同步阻塞 | `fetch` 期间整个请求卡住 | 一次请求只调一个上游；批量拉取放到上游合并 |
| `/app/*` 不做鉴权 | 谁能访问 8080 谁就能调你的接口 | 脚本里自己判断 `Request.Headers`；远程暴露时务必想清楚 |

## 九、怎么访问

脚本不需要注册、不需要重启：把 `.js` 放进站点目录（`<数据目录>/web/<站点>/`），**保存即生效**。

| 请求 | 跑哪个文件 |
|---|---|
| `GET /app` | `web/<站点>/index.js` |
| `GET /app/api/employees` | `web/<站点>/api/employees.js` |
| `POST /app/api/employees` | 同上（方法由脚本自己判断） |

`<站点>` 是请求落在哪个端口（默认站点 `default`，见 §4.13）。

回答几个常问的：

- **改完要重启吗**：不用。每次请求都重新读文件、重新解析（脚本几 KB，解析是微秒级）。
- **怎么换库**：`/app/api/x?db=shop`，或沿用控制台的 cookie（按站点记名：`godb_db_<站点>`）。
- **日志在哪**：服务端日志，每行带脚本名和行号：`[app:1a2b3c4d] info api/x.js:7 共 12 行`。
- **出错了看什么**：响应是 JSON，`{error, message, file, line, col, stack}`；
  服务端日志里有同一份信息。

> 控制台左侧「更多 → JS 应用」里有脚本树、每个脚本的请求次数与最近错误，
> 点开脚本还能直接改、保存、试运行（§4.9.1）。不用记 URL —— 那只是排查时更快的手段。

---

## 附录 A · 改动记录

每次改了什么，按版本倒序。正文里只留结论，过程都在这里。

| 版本 | 日期 | 改了什么 |
|---|---|---|
| v1.35 | 2026-12-16 | **AI 编程：任务记忆与批量**：① `list_files` 工具（动手前先看站点有哪些脚本/静态页，不用猜路径）② **任务档案**（每次收尾记一条：需求/结局/改动文件/自测/轮数/成本/耗时/失败原因；localStorage 按站点隔离上限 30），「任务记录」浮窗可回看、清空 ③ **断点续跑**（重试注入上次已改文件与失败原因，接着做不从头）④ **批量队列**（每行一需求、≤20、串行、进度条、可取消，完成一个提示一个）⑤ **任务级撤销**（把该任务文件批量移进回收站，可恢复；是移走不是恢复旧版本）⑥ **验收分级**（程序断言 > 截图验收，visual 不覆盖 assert，完成卡标"仅视觉通过，逻辑未验证"；成本汇总到完成卡）。方案 §12，`ui_check.js` +3 条断言 |
| v1.34 | 2026-12-11 | 修两个任务模式缺陷 + 加任务状态条：① `expect` **不再假通过** —— status 允许字符串但会归一为数字，且**至少要有一条可判定条件**，否则明确返回"无可判定条件"不算通过（此前空对象/字符串 status 会被判通过）；② 历史裁剪**不再把任务目标挤掉** —— 本轮用户消息作为"锚点"钉在历史最前，避免 24 条窗口装满 assistant/tool 后模型忘了要做什么（此前还会被一路 shift 到空，触发 `messages 不能为空`）；③ 新增**常驻任务状态条**：进行中显示「第 N/M 步 · 已改 X 个文件 · 自测 Y 次 · 用时 · 当前动作」，每秒走表；结束变终态（完成/未验证/已停止）；试运行过但从未通过断言也标"未验证"。E2E 8/8（假通过、长历史 18 轮、状态条实时与终态）|
| v1.33 | 2026-12-11 | **AI 任务模式（自主开发+自测）**：默认开、按复杂度自适应（简单直接做，复杂才多步）。新增工具 `run_http`（可带 `expect` 由**程序**判定通过/失败）、`screenshot`（服务端 Chrome headless 截 `wwwroot/*.html`，图回灌模型做视觉验收，无 Chrome 时明确降级提示）、`done`（必须调用才算完成）。完成卡按「程序断言 / 截图验收」标注结果；改过文件却没自测 → 标红「未验证」，不假装成功。新增 `POST /api/jsapp/shot`（本机限定、只 wwwroot 下 .html，25s 超时，3MB 上限）。验证：假模型 E2E 7/7 + 质量闸门 3/3 + 页面视觉 4/4；`TestJSAppShotGuards` 绿；真实 DeepSeek 跑通 `write_file → run_http(断言) → done` |
| v1.32 | 2026-12-11 | AI 七项扩展：① **网页预览** —— AI 可用 ` ```html:wwwroot/x.html ``` ` / ` ```css:...``` ` 生成静态页面，落盘后自动打开 iframe 预览（先写完所有文件再预览，css 才齐）；check 对非 .js 跳过 gojs 解析（`{ok:true,skipped:true}`）。② **截图→界面** —— AI 面板支持贴图/粘贴图片，多模态数组发给模型（后端 content 兼容字符串与数组，限 8MB）。③ **AI 审查脚本** —— 工坊「AI 审查」按钮读当前脚本全文发给模型，指出 bug/边界/可简化处；只读不落地。④ **自然语言→SQL** —— SQL 编辑器「AI 生成」弹窗，只填编辑器不执行（剥 ```sql 围栏）。⑤ **对话单条编辑/删除** —— user 消息 hover 出现编辑/删除，按对象引用定位。⑥ **失败差异补丁** —— 校验失败只回灌出错行附近片段（带行号），并把历史里整份旧文件压成占位，降 token。⑦ **成本估算** —— 耗时行带 token 估算与 ¥ 粗估。E2E：页面 5/5、贴图 6/6、SQL 4/4、补丁+单条 8/8、审查 5/5 全绿；真实 DeepSeek 按新契约输出 html 块 |
| v1.31 | 2026-12-11 | AI 四项进阶能力：① **生成前预确认开关**（设置页，默认关；开启后每个文件落盘前弹 diff confirm，可取消跳过）② **多轮上下文压缩**（混合：历史 >40K 字符先调模型摘要老轮次，仍超阈值再硬裁；摘要带「此前对话摘要」标记，失败退化保留最近一半）③ **function calling 后端**（`/api/ai/chat` 透传 `tools`、放开 `tool` 角色、流式按 index 拼接 `tool_calls` delta、非流式回传 tool_calls；新增 `TestAIChatToolCalls`）④ **FC 前端 + read_file**（设置页「工具调用模式」+「自动任务模式」开关，任务模式默认开 = 默认走工具协议，两者都关才回文本协议；注册 read_file/write_file/delete_file 等工具，AI 可主动读现有脚本原文再改，工具循环上限 8 轮）。真实 DeepSeek flash 实测返回 tool_calls 正常。E2E：FC 6/6 + 预确认 3/3 + 压缩 4/4 全绿 |
| v1.30 | 2026-12-11 | AI 面板十项完善：① 写入后刷新已打开标签（`jswReloadTab`，防旧内容覆盖新版；有未保存改动时不动并提示）② 历史裁剪（≤24 条，从 user 起头）③ 停止生成（AbortController + 停止按钮）④ schema 带站点/库上下文（`schemaResp.DB` 取 `DB.Name`）⑤ 试运行方法适配（GET 405 → 自动换 POST，区分「脚本不存在」）⑥ 对话历史按站点持久化 localStorage ⑦ 重试按钮（重发上一条 user）⑧ `GET /api/ai/prompt` 只读契约接口（数据目录优先，免编译改契约）⑨ 每轮显示耗时与字符数 ⑩ 多文件部分失败时明确提示已落盘文件。新增 `TestAIPromptEmbedFallback/RemoteRejected`，E2E 10/10 + 标签/停止 6/6 + 历史裁剪 3/3 全绿 |
| v1.29 | 2026-12-11 | AI 面板三项体验优化：① **流式输出** —— `/api/ai/chat` 支持 `stream:true`，后端把上游 SSE 削平成 `{"delta"}`/`{"done"}`/`{"error"}` 三种事件逐块推，前端 fetch+reader 边收边渲染。**关键修复**：gzip 中间件原本在首次 Flush 时按已攒字节设 `Content-Length`，导致浏览器读完第一块就断流——现对 `text/event-stream` 直通、不缓冲、不设长度（Transfer-Encoding: chunked）。② **diff 预览** —— 覆盖已有文件时结果卡展示行级 `+/-` 对比（只展示不阻塞，朴素 LCS、超 400 行退化摘要）。③ **删除阈值 UI** —— 设置页 AI 分组加「删除确认阈值」输入框（1–500，默认 50），存 localStorage（纯前端偏好，随保存成功落）。CDP+假模型 E2E：流式 7/7、阈值保存 3/3，真实 DeepSeek 流式返回 chunked + delta 正常，全量 go test 绿 |
| v1.28 | 2026-12-11 | AI 助手面板第二步（落地编排）：解析回复里的 ` ```js:路径 ` / ` ```del:路径 ` 块 → check 校验 → 写入文件 → GET 方式 run 试运行 → 结果卡展示。写入用「GET 探测（判 content）→ 不存在先 POST new → PUT + If-Match 防覆盖」，全部带 `?site=` 走当前站点；run 站点单独走 body.site。校验/试运行错误自动回灌给 AI 修正，最多 3 轮，超了停下展示；本回合删除累计 >50 弹确认（新消息归零，底层进回收站）。能力契约 §9.1 加输出协议（js/del 块），`ai.js` 暴露 `aiPanel` 调试接口。模型配 DeepSeek `deepseek-flash`。假模型 E2E：落地 8/8（写入+试运行返回 count=12）、回灌 5/5（坏→修两轮覆盖写入），全量 go test 绿 |
| v1.27 | 2026-12-11 | 新增「AI 助手面板」（第一步：骨架）：设置页第六个分组「AI」配置 OpenAI 兼容模型（baseUrl / apiKey / model / timeoutSec，密钥脱敏回显末四位、勾选清空）；gojs 工作区右侧新增可拖拽/可收起的 AI 栏，输入需求 → 组装 system（能力契约 `/ai-prompt.md` + `/api/schema` 表结构）→ `POST /api/ai/chat` → 消息区展示回复（`js:路径` 代码块只读渲染）。未配置给可操作提示并一键跳设置。后端中继 `web/ai.go` + 脱敏 `web/config.go`（上一版已提交 `6268ed6`）。**本步只展示不落地**：代码块写入 / 错误回灌循环 / 批量删除护栏留下一步。新增 `web/assets/ai.js` + `ai-prompt.md`，CDP 专项 11/11 + 假模型 E2E 8/8 通过 |
| v1.26 | 2026-12-10 | §4.13 新增「强制 HTTPS」：站点字段 `forceHttps`（默认关），打开后 `port` 上的 GET/HEAD 301 到 `httpsPort`（路径与查询串原样带过去），带 body 的方法不跳；HTTPS 响应加 `Strict-Transport-Security: max-age=86400`（只给 24 小时，避免把临时关 HTTPS 的人锁死）。字段表补 `httpsPort` / `certSource` / `forceHttps`。控制台「JS 应用 → 站点 → HTTPS」卡片加勾选框，未填端口时禁用。`web/https_policy.go` + 5 个单测 |
| v1.25 | 2026-12-10 | §4.3.3 新增「模型即表」`db.ensure(model, opts)`：在脚本里写「表名 → 列定义」对象（`{type, primary, required}`）自动建表/加列/改类型，默认只预览不写库、`{apply:true}` 执行；`{sync:true}` 才删多余的列/表（删表进 `.trash`）。主键/自增变更不自动做，给重建 SQL 且整体拒绝执行。注入类型常量让 `{type: text}` 可裸写；d.ts 加 `GojsEnsureModel`/`GojsEnsurePlan` 与类型常量、补全表同步，含单测与端到端验证 |
| v1.24 | 2026-12-10 | §4.13 新增「一个端口 + Host 分流」：多个站点共用一个端口时，主站点端口按 Host 头把请求转给目标站点，没匹配/IP 直连回落主站点；复用 `hosts` 字段（一字段两用：证书 SAN + 分流），同一域名不许配给两个站点；只在主站点端口分流，副站点端口不变。配套：设置页「域名 / Host 分流」输入框、`Request.FilesOf` 前的上传多文件支持见 v1.23 |
| v1.23 | 2026-12-10 | §4.1 / §4.1.1 新增 `Request.FilesOf(name)`：同名字段传多个文件时返回全部文件数组（顺序即上传顺序，没有是 `[]`）；`File(name)` / `Files[name]` 仍取第一个，老脚本零改动。d.ts、补全表同步 |
| v1.22 | 2026-12-10 | §4.3.2 放开三表以上 JOIN：写法对齐 FreeSql——`from` 列全部表、N−1 次 `leftJoin((a,b,c)=>…)` 每次给一个 on；`toList()` 按真实表名分组、右表整行空给 `null`；最多 8 张表。两表写法完全兼容。构造器 `qb` 由「table+second」泛化为表数组、on 条件与别名/列/类型都按表存；lambda 上下文扩到全参。§4.9 类型覆盖补三表 `GojsJoinQuery3`（toList 按三表名字面量分组）与四表以上宽松 `GojsJoinQueryN`；d.ts 的 `from` 加三表重载、`GojsDB`/`GojsTx` 同步；补全的 lambda 参数表与 `db.from("a","b","c")` 表名提取扩到 N 个，后端 `chainTables` 同步 |
| v1.21 | 2026-12-10 | §4.9 强类型补齐四处退化：`select` 投影按对象形状推导、`toList` 按表名分组带两表行类型、`db.别名` 按别名指向的库给行类型、`db.use("库")` 按库名字面量换库类型；`query` / `one` 加泛型参数 `<行类型>` 代替手写 `@type`；d.ts 生成改为按所有库产出 `GojsSchemas` / `GojsDBLinks`（默认库保持 `GojsSchema` 老命名），两处仍推不出并在表里注明：SQL 字符串不解析、join `all()` 的「别名__列」平铺列名 |
| v1.20 | 2026-12-10 | §4.3.1 新增分组统计：`groupBy`（列名/lambda）、`having`（三种入参）、`sum/avg/min/max(列, 输出名)`、`count("n")` 聚合列（含 `distinct`）；`count()` 双形态与分组防呆；§4.9 类型覆盖表补 `GojsRow[]` 退化说明；d.ts 加 `GojsGroupQuery`，补全与 hint 同步 |
| v1.19 | 2026-12-09 | §4.3.2 补三条强类型口径：`includes/startsWith/endsWith` 的参数按字面量转义（`%` `_` 不再当通配符）、条件的值类型和列类型对不上时翻译期就报（`boolean` 比数字、文本比数字、日期比数字）、`>`/`<` 和 `null` 比直接报错；两表 `leftJoin` 的参数名挡 SQL 关键字与重名；投影的输出列名不合法时自动加引号；§4.9 类型覆盖表补两表 `t.from` / join `page()` / join `select()`，并说明"驼峰列名在 VS Code 里会被标红"的原因 |
| v1.18 | 2026-12-04 | §4.5 多库重写：库配置落站点的 `db.js`（`allowDbs`，老 `dbs` 兼容）、`db1 = from("库名")` 别名、`db.use` / `db.name` / `db.dbs` 库名枚举；补别名上的完整链式示例（where/orderBy/limit/select/page/leftJoin/tx）与「支持/不支持」对照；§4.3 方法表补 `name/dbs/use/table/begin`；§4.9 新增「多库时的补全」与「强类型链式」（含类型覆盖到哪层的对照表）；`GojsTx.from` 补泛型 |
| v1.17 | 2026-12-03 | §4.9.1 重写：控制台 JS 应用拆成「概览（宽屏仪表盘）」与「工作区（树 + 多标签 + 问题/输出/试运行）」，补文件增删改与回收站 |
| v1.16 | 2026-12-02 | 新增 §4.13 多站点（每站点独立端口与脚本树、配置字段、控制台里管、cookie 按站点分名）；§4.5 改写：脚本与静态改为「每站点一套」 |
| v1.15 | 2026-12-02 | §4.3.2 lambda 条件**已实现**：`where/orWhere/orderBy/select` 收箭头函数、外部变量支持任意表达式、两表 `leftJoin` + `toList`、编辑器按 `db.from` 补列名；报错口径与实现对齐 |
| v1.14 | 2026-12-02 | §4.3.1 链式查询（`db.from`）入手册；先出 §4.3.2 设计稿定写法与报错口径 |
| v1.13 | 2026-12-01 | 新增 §4.12：`type()` 声明类型、`as()` 标注并校验（不匹配返回 null） |
| v1.12 | 2026-11-30 | §4.9.1 列名补全改为「优先从 SQL 推断」，注解只在推不出来时用；注解里可补全表名 |
| v1.11 | 2026-11-28 | §4.9.1 补「列名补全」（`@type` 注解）与「悬停」（签名 / 列类型 / 模块来源） |
| v1.10 | 2026-11-27 | §4.9.1 改为可编辑：Ctrl+S 保存、实时语法检查、版本冲突不覆盖、写前备份；远程会话只读 |
| v1.9 | 2026-11-26 | §4.9.1 新增「在控制台里看脚本」：点开即看、gojs 高亮、Ctrl+Space 补全（含 require 到的模块导出） |
| v1.8 | 2026-11-25 | §4.9 重写：`gojs.d.ts` 按库生成表结构（`GojsSchema`），自动生成 `jsconfig.json`；补「库类型 → 声明类型」对照表 |
| v1.7 | — | 新增 `Response.End()`（引擎级终止）与 `Response.Cors(...)`（预检自动收场，不用 if/return） |
| v1.6 | — | §4.11 增加 `web/cors.json` 路由级配置（脚本零改动），给出四种方式的优先级与选择 |
| v1.5 | — | §4.11 新增 `// @cors` 声明式写法：脚本里零代码、宿主负责预检 |
| v1.4 | — | `cors.support("a", "b")` 支持来源并列写（不必再拼数组），选项作为最后一个对象参数 |
| v1.3 | — | §4.11 补「代码里控制跨域」（`lib/cors.js`）与覆盖规则；数组方法补 `includes` / `toString` |
| v1.2 | — | §4.11 跨域（CORS）：配置项、前端调用示例、预检排查、四个坑 |
| v1.1 | — | §2.1 目录（新增 `wwwroot/`）、§2.2 路径参数、§4.1 `Cookies`/`Params`、§4.10 静态文件 |
| v1.0 | — | §3.3 可选链与空值合并、§3.6 数组/字符串方法补齐、§3.7 解构进阶与计算属性名、§4.4 `insertMany`、§4.7 出网、§4.8 事务、§4.9 编辑器补全 |

> v1.0~v1.7 的准确日期没留档，只记了内容。

// 统一响应格式：三个接口都从这里出，前端只需要认一种形状。
//
// 之所以单独一个文件：状态码和字段名散在三个脚本里，改一次要改三处，
// 而且很容易有一个漏掉（表现为"这一个接口出错时返回的形状不一样"）。

const ok = (data) => Response.Json({ ok: true, data: data });

const fail = (code, msg) => {
    Response.Status(code);
    Response.Json({ ok: false, error: msg });
};

// 把 SQL 错误翻成状态码：唯一约束 = 409（能重试），其他 = 500（改代码）
const fromDBError = (err) => {
    if (err === null) {
        return;
    }
    if (err.code === "23505") {
        fail(409, "已经存在同名记录：" + err.text);
        return;
    }
    fail(500, err.text);
};

module.exports = { ok, fail, fromDBError };

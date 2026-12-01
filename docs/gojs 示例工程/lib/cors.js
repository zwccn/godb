// 单个接口自己管跨域（不用全局配置）。
//
// 什么时候用它，什么时候用设置页：
//   - 整站都要跨域 → 设置页「允许跨域 CORS」。宿主会处理预检，脚本一行都不用写
//   - 只有一两个接口对特定合作方开放 → 用这里，口径写在这个脚本里，看得见
//
// 用法（放在脚本最前面，早于任何业务逻辑）：
//
//   const cors = require("../lib/cors");
//   if (cors.handle(["https://partner.example.com"])) {
//       return;              // 预检已经答完，别再往下跑
//   }
//
// 注意：预检是浏览器先发的一个 OPTIONS，**它不带你的业务逻辑**。
// 这里把 OPTIONS 一并答掉（204 + 三个头），所以调用方一定要在拿到 true 时 return。

const handle = (origins, opts) => {
    const o = opts ?? {};
    const reqOrigin = Request.Headers.origin ?? "";
    if (reqOrigin === "") {
        return false; // 同源请求 / curl / 服务端调用：不需要任何 CORS 头
    }

    const list = origins ?? [];
    const allowAll = list.includes("*");
    // 带凭据时规范禁止回 `*`，只能回显具体来源
    const hit = allowAll
        ? (o.credentials === true ? reqOrigin : "*")
        : (list.includes(reqOrigin) ? reqOrigin : "");
    if (hit === "") {
        return false; // 不在名单：什么都不加，浏览器自己会拦
    }

    Response.Header("Access-Control-Allow-Origin", hit);
    // 同一个 URL 对不同来源回不同的头，缓存必须按来源分开
    Response.Header("Vary", "Origin");
    if (o.credentials === true) {
        Response.Header("Access-Control-Allow-Credentials", "true");
    }

    if (Request.Method !== "OPTIONS") {
        return false; // 正常请求：头挂上就够了，业务照常走
    }

    // 预检：把浏览器问的那几项如实答回去
    Response.Header("Access-Control-Allow-Methods",
        o.methods ?? "GET, POST, PUT, PATCH, DELETE, OPTIONS");
    const ask = Request.Headers["access-control-request-headers"];
    Response.Header("Access-Control-Allow-Headers",
        ask === null || ask === "" ? "Content-Type, Authorization" : ask);
    Response.Header("Access-Control-Max-Age", String(o.maxAge ?? 600));
    Response.Status(204);
    return true;
};

module.exports = { handle };

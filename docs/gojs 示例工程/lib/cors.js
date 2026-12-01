// 单个接口自己管跨域（不用改全局配置）。
//
// 什么时候用它，什么时候用设置页：
//   - 整站都要跨域 → 设置页「允许跨域 CORS」。宿主会处理预检，脚本一行都不用写
//   - 只有一两个接口对特定合作方开放 → 用这里，口径写在这个脚本里，看得见
//
// 用法（放在脚本最前面，早于任何业务逻辑）：
//
//   const cors = require("../lib/cors");
//   if (cors.support("https://partner.example.com")) {
//       return;              // 这次是预检，已经答完，别再往下跑
//   }
//
// 来源可以写多个，直接并列；最后一个对象是选项（很少用）：
//
//   cors.support("https://a.example.com", "https://b.example.com");
//   cors.support("*");                                    // 任意来源
//   cors.support("https://a.example.com", { credentials: true, maxAge: 1800 });

const isText = (v) => v === String(v);

// 把参数拆成"来源列表 + 选项"：字符串都是来源，对象是选项。
const split = (args) => {
    const origins = [];
    let opts = {};
    for (let i = 0; i < args.length; i++) {
        if (isText(args[i])) {
            origins.push(args[i]);
        } else if (args[i] !== null) {
            opts = args[i];
        }
    }
    return { origins: origins, opts: opts };
};

const support = (...args) => {
    const parts = split(args);
    const origins = parts.origins;
    const opts = parts.opts;

    // 没写来源就调用，等于"忘了参数"—— 说清楚，别静默不生效
    if (origins.length === 0) {
        Response.Fail(500, "cors.support 需要至少一个来源，例如 cors.support(\"https://a.example.com\")");
        return true; // 已经回了错误，让调用方停下
    }

    const reqOrigin = Request.Headers.origin ?? "";
    if (reqOrigin === "") {
        return false; // 同源请求 / curl / 服务端调用：不需要任何 CORS 头
    }

    const allowAll = origins.includes("*");
    // 带凭据时规范禁止回 `*`，只能回显具体来源
    const hit = allowAll
        ? (opts.credentials === true ? reqOrigin : "*")
        : (origins.includes(reqOrigin) ? reqOrigin : "");
    if (hit === "") {
        return false; // 不在名单：什么都不加，浏览器自己会拦
    }

    Response.Header("Access-Control-Allow-Origin", hit);
    // 同一个 URL 对不同来源回不同的头，缓存必须按来源分开
    Response.Header("Vary", "Origin");
    if (opts.credentials === true) {
        Response.Header("Access-Control-Allow-Credentials", "true");
    }

    if (Request.Method !== "OPTIONS") {
        return false; // 正常请求：头挂上就够了，业务照常走
    }

    // 预检：把浏览器问的那几项如实答回去
    Response.Header("Access-Control-Allow-Methods",
        opts.methods ?? "GET, POST, PUT, PATCH, DELETE, OPTIONS");
    const ask = Request.Headers["access-control-request-headers"];
    Response.Header("Access-Control-Allow-Headers",
        ask === null || ask === "" ? "Content-Type, Authorization" : ask);
    Response.Header("Access-Control-Max-Age", String(opts.maxAge ?? 600));
    Response.Status(204);
    return true;
};

module.exports = { support };

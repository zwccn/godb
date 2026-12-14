# godb 多站点设计（待确认后实现）

> 目标：**一个进程、多个站点、每个站点一个端口、各自一套脚本与静态资源、各自绑定数据库**。
> v5 起控制台独占一个专用站点（`console`，默认 18000，站点管理里不显示）；其余站点是
> 纯网站站点，从 18001 起排，它们的 `/` 就是 `wwwroot/index.html`。PG 协议不参与站点
> 划分（仍是一个端口服务所有库）。

## 一、目录布局

```
<数据目录>/
  config.json                 全局配置（含 sites[]）
  catalog.json  tables/  wal.log …    默认库 godb（**保持不变**，不搬进 db/）
  db/<库名>/                          其它库（不变）
  web/
    console/                  控制台专用站点（mainSite，默认 18000，不在站点管理显示）
    default/                  第一个网站站点（默认 18001）
      jsconfig.json  gojs.d.ts
      index.js  api/  lib/
      wwwroot/                该站点的静态资源，/ 直接指向这里的 index.html
    blog/                     用户新建的站点（同样结构）
      api/  wwwroot/
```

站点根 = `<数据目录>/web/<站点名>/`；静态 = `<站点根>/wwwroot/`；
上传 `f.save("wwwroot/a.png")` / `f.save("files/a.png")` 都相对**站点根**。

**一次性迁移**（启动时自动，幂等）：

- 若 `<data>/web/default/` 不存在，且 `<data>/web/` 下有脚本或 `jsconfig.json`：
  建 `default/`，把脚本、`api/`、`lib/`、`jsconfig.json`、`gojs.d.ts` 移进去；
  再把 `<data>/wwwroot/` 整体移到 `<data>/web/default/wwwroot/`。
- 迁移前打一行日志说明搬了什么；搬失败就**停止启动**（半搬的状态比不搬更糟）。
- 已经是新布局则什么都不做。

## 二、配置

```json
{
  "network": { "httpPort": 18000, "httpRemote": false, "pgPort": 6432, ... },
  "sites": [
    { "name": "default", "port": 18001, "remote": false },
    { "name": "blog",    "port": 18002, "remote": true },
    { "name": "console", "port": 18000 }
  ],
  "mainSite": "console"
}
```

> v5 迁移：v4 的「单站点 default 占 18000 且身兼控制台」配置，启动时自动拆成上面
> 的结构（脚本与静态仍留在 `web/default/`）。只在出厂形状上迁移；已改过端口或
> 加过站点的配置不动。控制台站点不继承 httpsPort（新站点没证书），要 HTTPS 单独开。

| 字段 | 规则 |
|---|---|
| `name` | 目录名规则（小写字母/数字/下划线，首字符非数字，≤63），唯一 |
| `port` | 1~65535，站点间唯一，且不能等于 `pgPort` |
| `remote` | 与现有 `httpRemote` 同义：false 只监听回环，true 监听 `0.0.0.0` |

**站点能访问哪些库不写在这里**，而是声明在该站点目录下的 `db.js`：

```js
// <数据目录>/web/blog/db.js
module.exports = {
  allowDbs: ["blog", "shop"],   // 白名单；留空、["*"] 或写 * = 全部库（默认，新站点即如此）
  defaultDB: "blog"        // 没带 ?db= 时用的库；空 = 全局默认库
};
```

`allowDbs` 是白名单：物理上有 3 个库、这里只列 2 个，第三个库对这个站点的脚本就不可见。
不填、填 `["*"]` 或控制台里写 `*` 都等于**全开**（默认就是全开）；控制台保存时统一写成
`["*"]`，免得文件里留一个 `[]` 被误读成"一个库都不让用"。
`db.js` 由控制台「访问控制」卡片维护，也可以直接改文件 —— 手改后下一次请求就生效
（按文件时间戳失效缓存，不用重启）。它也会出现在编辑器的文件树里，可以打开、编辑、保存，
但「运行」是置灰的：它不是接口脚本，`/app/db` 这个地址并不存在。字符串必须用双引号，
因为用的是项目自带的 JS 解释器（和普通脚本同一套限制）。

`db.js` 写错时是 **fail-closed**：站点拒绝执行脚本并写日志，绝不退回"不限库"——
配置坏了却放行全部库，等于白名单被悄悄拆掉。老 `config.json` 里的 `dbs`/`defaultDB`
在启动时会自动迁进各站点的 `db.js` 并从 `config.json` 清掉，所以两处不会同时生效。

**多库别名**：同一个脚本要用两个库时，在 `db.js` 顶层登记（脚本里就是 `db.db1`）：

```js
db1 = from("shop");     // 不能用 const/let：配置里没有作用域，靠顶层赋值登记
db2 = from("blog");

module.exports = { allowDbs: ["blog", "shop"], defaultDB: "blog" };
```

```js
// api/report.js
const n = db.db1.from("orders").count();   // shop 库
db.use("blog");                            // 也可以按库名临时取，不写配置也行
db.name;                                   // 当前库名
```

| 点 | 规则 |
|---|---|
| 白名单 | 别名目标必须已在 `allowDbs` 里，否则 `db.js` 校验报错（白名单只有一处定义） |
| 解析 | `web.Server.buildDBObject` 每个库造一个句柄（库 + 会话 + 事务状态），别名惰性解析、只解一次 |
| 会话 | 脚本路径每次请求一次性会话（用完即弃），一次脚本内各库各一份会话上下文；不认 `X-Godb-Session` 头 |
| 事务 | 每库各自独立，**不能跨库原子提交**（独立 WAL + 表级 2PL）；收尾时逐个回滚忘了关的 |
| 解析失败 | 返回"每个方法都报这个错"的假句柄，错误在调用点出现并带原因，不是 `null 属性` |
| 补全 | `hint.links` 下发别名、`hint.dbs` 下发可用库名（`db.dbs.` 的候选）、`linkTables` 下发各库表名、`linkSchemas` 下发文件用到的列；`chains` 走别名库的值是 `别名:表名` |
| 库名枚举 | 脚本里 `db.dbs` 是"库名 → 库名"的对象（只含 `allowDbs` 允许且真实存在的库），`db.use(db.dbs.blog)` 直接用，不用背库名 |

**兼容**：没有 `sites` 配置时，自动派生出单站点 `default`（端口/remote 取 `network` 的老字段），
所以旧 `config.json` 不用改也能起来。

## 三、路由与控制台

| 站点类型 | 挂载 |
|---|---|
| 主站点（`mainSite`） | 全部：控制台 SPA、`/api/*`、`/app/*`、`/wwwroot/*`、`/` |
| 其它站点 | `/app/*`、`/wwwroot/*`，且 `/` 兜底到静态：任意路径按 `wwwroot/<路径>` 解析（简写地址 `/recursive.html`）；首页没有 index.html 就 404 |

副站点的静态可以用简写 `/xxx.html`（等价 `/wwwroot/xxx.html`，两种都指向
`wwwroot/xxx.html`、同一套静态规则）；主站点的 `/` 是控制台 SPA，不支持简写，
只能用 `/wwwroot/*`。

非主站点访问 `/api/*` → **404**（不是 403）：不暴露“这里本来有个控制台”。
根兜底不会绕过这条 —— `handleSiteRoot` 先挡 `/api` 再走静态。

## 三·补、站点管理操作（控制台工坊）

站点管理只在主站点的工坊里（`Web 站点`），后端都在 `web/sites_api.go`，仅本机、只对主站开放：

| action | 作用 | 关键点 |
|---|---|---|
| `create` / `delete` | 增删站点 | delete 默认只删配置保目录；加 `cleanFiles=1` 才把 `web/<名>/` 移入 `.jsapp-trash/<名>/<时间戳>/`（可恢复，自定义目录不自动清） |
| `rename` | 改名 | 默认布局连目录和回收站一起搬；自定义目录不搬 |
| `set` | 改端口/远程/启用/HTTPS/域名/库白名单 | 一次只动一组字段；主站端口跟「连接」页走，不在这里改 |
| `start` / `stop` | 临时启停（只本次进程） | 主站不能停；与持久化的 `enabled` 分开 |
| `changemain` | 把副站提升为主站 | 控制台随之迁移：`network.httpPort` 跟随新主站端口、两站 hosts 对调（防降级站域名在新控制台端口劫持 Host 分发）；前端跳到新端口。切换后 HTTPS 证书要重签以匹配新域名 |
| `clone` | 克隆站点 | 复制配置 + 内容目录 + db.js，新站用默认布局与指定端口；不复制域名/HTTPS（避免冲突） |
| `export` / `import` | 站点配置整体导出/导入 | 只搬配置（端口/hosts/库白名单/HTTPS 开关），**不含脚本与证书私钥**；导入按名去重、端口冲突跳过，逐条回报 |

主站切换要触发监听层重绑：`netsrv.siteSig` 把「是否主站」计入指纹，否则地址/证书没变时
`Apply` 会误判"无需重绑"，两端口的 handler 角色（控制台 vs 纯站点）不会互换。

## 四、库绑定

`currentDB(r)` 的取值顺序改成：

1. `?db=` —— 必须在站点 `db.js` 的 `allowDbs` 允许列表内，否则 **400**：`站点 blog 不能访问库 shop（允许：blog）`
2. cookie `godb_db_<站点名>` —— 只在主站点生效（副站点没有控制台，不认它）
3. 站点 `db.js` 里的 `defaultDB`
4. 全局默认库

**选库 cookie 必须按站点改名**：浏览器 cookie 不区分端口，`godb_db` 在两个站点
之间会串。改名后主站点仍可用老名字读取，副站点只用新名字。会话不再用 cookie ——
前端生成的 `X-Godb-Session` 头天然不跨站点携带。

## 五、改动清单（文件级）

| 文件 | 改什么 | 量 |
|---|---|---|
| `config/config.go` | 新增 `Site`、`Sites []Site`、`MainSite`；`Validate` 加端口唯一/目录名校验（库配置的校验后来随 `db.js` 迁走）；`Default()` 给单站点；`Normalize()` 把老 `network` 派生为单站点 | ~200 |
| `config/sites.go`（新） | `SiteByName`、`Main()`、`AllowedDBs()`、端口冲突检查 | ~90 |
| `web/site.go`（新） | `siteOf(r)`（从 context 取，缺省主站点）、`siteRoot(r)`、`siteStaticRoot(r)` | ~80 |
| `web/server.go` | `Routes()` 拆成 `mainRoutes()` / `siteRoutes(site)`；`Handler()` 用主站点；`currentDB` 走站点允许列表 | ~120 |
| `web/jsapp.go` 等 10 处 | `s.dataRoot()` → `s.siteRoot(r)`；上传/静态/脚本根全部按站点 | ~60（机械） |
| `netsrv/server.go` | `httpSrv` → `httpSrvs map[string]*http.Server`、`httpLns map[string][]net.Listener`；`Apply` 逐站点 rebind，**部分成功要报告** | ~300 |
| `main.go` | 启动时为每个站点建 handler；启动页与日志按站点打印端口 | ~80 |
| `web/config.go` | 保存配置时 `sites` 一起校验；Apply 失败按站点回滚 | ~80 |
| 前端 `app.js` / `index.html` | 设置页「站点」分组：名字/端口/remote/允许库（主站点可改，副站点无控制台） | ~350 |
| `docs/*` | 手册新增「多站点」一节；README 目录说明 | ~120 |
| 测试 | 配置校验、迁移、路由隔离、库越权、静态隔离、多端口启动 | ~400 |

**合计**：Go ~1000 行 + 前端 ~350 + 测试 ~400。

## 六、错误口径（原文进实现，测试逐条断言）

| 情况 | 报错 |
|---|---|
| 站点目录不存在 | `站点 blog 的目录不存在：<数据目录>/web/blog（放一个 index.js 即可）` |
| 端口重复 | `站点 a 和 b 用了同一个端口 8081` |
| 端口被占 | `站点 blog 的端口 8081 已被占用：listen tcp 127.0.0.1:8081: bind: ...` |
| `defaultDB` 不在 `allowDbs` | `db.js 的 defaultDB "shop" 不在 allowDbs 允许列表里` |
| 访问未授权库 | `站点 blog 不能访问库 shop（允许：blog）` |
| 站点名非法 | `站点名只能用小写字母、数字、下划线，且不能以数字开头：Blog-1` |
| 非主站点访问控制台 API | 404（日志记一条 `[site:blog] /api/... 403→404`） |

## 七、测试矩阵

| 类 | 用例 |
|---|---|
| 配置 | 老配置无 `sites` → 派生单站点；端口重复/等于 pgPort → 拒绝；老 `dbs`/`defaultDB` 迁进 `db.js` 后从 JSON 清掉；`db.js` 里 `defaultDB` 越界 → 拒绝且 fail-closed |
| 迁移 | 老布局 `web/index.js` + `wwwroot/` → 自动进 `web/default/`；再启动一次不重复搬 |
| 路由 | 主站点 `/api/config` 200；副站点 `/api/config` **404**；副站点 `/app/x`、`/wwwroot/a.png` 正常；副站点 `/a.png` = `/wwwroot/a.png`（简写） |
| 隔离 | 两个站点各有 `api/x.js`，返回各自内容；静态各取各自 `wwwroot` |
| 库 | 副站点 `?db=blog` 200；`?db=shop` 400；cookie 切库在副站点无效 |
| 监听 | 两站点各起一个端口；B 端口被占时 A 仍可用，`State()` 里 B 标记失败 |
| 热改 | 改 B 端口 → 旧端口关、新端口开；新端口占用 → B 回滚旧端口 |

## 七·五、实现记录（P1/P2 已落地）

| 项 | 落地方式 |
|---|---|
| 主站点端口真身 | 仍在 `network.httpPort`（设置页、`-http` 动的是它）；`sites[main].port` 由它派生 |
| 配置缺 `sites` | Normalize 派生成单个 `default` 站点，旧配置零改动 |
| 站点监听 | `netsrv` 用 `map[站点]*http.Server`；一个站点起不来不影响其它站点，失败原因进 `Sites()` |
| 启动顺序 | 监听在 DB 就绪**之前**就起（启动页）；就绪后 `gate.SetReadyFor(按站点分发)`，不重绑端口 |
| 站点上下文 | 独立包 `godb/site`（`With`/`Of`）—— netsrv 写、web 读，避免循环依赖 |
| 启停 | `POST /api/sites?action=start|stop&name=x`（只允许本机）；**不写配置文件**，重启按配置走；主站点不能停 |
| 备份目录 | `.jsapp-backup/<站点>/`，两个站点可以有同名脚本 |
| 设置页 | 「站点」分组：每站点一张卡片（端口/库/默认库/远程/启用 + 运行状态），可增删；**启停按钮只改本次进程**，`enabled` 才存盘 |
| 新站点目录 | 保存配置时自动建 `web/<名字>/` 与 `wwwroot/`（配了站点却没目录 → /app/* 一律 404，最难查） |
| 端口冲突 | 只让那个站点起不来，配置照样保存；`PartialError` 走 `siteWarning` 提示，不回滚整次保存 |
| cookie | `godb_db_<站点>`；主站点保持原名。会话用 `X-Godb-Session` 头（不用 cookie） |
| 副站点登录 | `/login`、`/api/login`、`/api/logout` 也挂在副站点 —— 远程访问副站点时不能是个 404 死路 |
| 强制 HTTPS | `config.Site.ForceHTTPS`（`forceHttps`，默认关，纯增量字段不升 config 版本）。中间件 `web/https_policy.go` 必须挂在 `withSite` **之内**：Host 分流之后才拿得到目标站点，端口与开关都得取它自己的。明文 + GET/HEAD → 301 到 `https://<host>:<httpsPort><原路径+查询串>`；**POST/PUT/PATCH/DELETE 不跳**（301 会把方法改成 GET 并丢掉 body，写操作悄悄变读操作更糟）；TLS 响应加 `Strict-Transport-Security: max-age=86400`（24 小时不是一年，内网误开要能自然失效）。判断「是不是 HTTPS」只看 `r.TLS` —— netsrv 用一个 `http.Server` 同时 Serve 明文与 TLS listener，标准库会填好这个字段 |

## 八、分期

| 期 | 内容 | 可否独立上线 |
|---|---|---|
| **P1** | 目录布局 + 迁移 + 配置（含校验）+ 路由隔离 + 库绑定（单端口也能跑，先用 `sites[0]`） | 可 |
| **P2** | `netsrv` 多监听器 + 启动/热改/部分成功 | 可（P1 之后） |
| **P3** | 设置页「站点」分组 + 站点列表展示 | 可（纯前端） |

## 九、风险

1. **cookie 串站**（最高）：不区分端口 → 必须按站点改名；改名前后的兼容要想清楚。
2. **迁移是破坏性的**：搬目录一旦中途失败，脚本就散在两处。方案：先复制到 `default/` 并校验，再删原文件；失败保留原样并拒绝启动。
3. **部分成功**：B 站点起不来时进程仍然服务 A，但用户可能以为“保存成功了”。设置页必须显示每个站点的实际状态。
4. **控制台攻击面**：副站点绝不能挂 `/api/*`，包括 `/api/jsapp/run`（那等于执行任意代码）。
5. **PG 不参与**：一个 PG 端口仍能看到所有库，`?db=` 的限制只作用于 HTTP 脚本；文档要写明，否则会以为“站点=隔离”。

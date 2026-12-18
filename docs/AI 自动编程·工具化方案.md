# AI 自动编程 · 工具化落地方案

> 状态：**两步全部实现**（2026-12-11，v1.28）。形态=IDE 内置 AI 面板；安全边界=高信任+批量删除护栏；
> 能力契约=`docs/gojs-ai-prompt.md`（含 §9.1 输出协议）；模型接入=`POST /api/ai/chat`；
> 设置页 AI 配置 UI；工作区右侧 AI 栏；契约 `web/assets/ai-prompt.md` 走 embed + 前端 fetch。
> **落地编排已实现**：解析 `js:路径`/`del:路径` 块 → check 校验 → 写入（GET 探测/new/PUT+If-Match）→ run 试运行 →
> 错误回灌（≤3 轮）→ 删除计数护栏（>50 确认）。全部复用现有文件 API，零新后端接口。
> 模型已配 DeepSeek `deepseek-flash`（baseUrl=https://api.deepseek.com，见 config.json）。
>
> 核心决策：**复用现有文件 API，不加新后端接口**；删除护栏放**前端计数**；AI 输出的代码由前端解析后调这些接口落地。

---

## 1. 目标与非目标

**目标**：用户在 AI 面板说一句话 → AI 生成 gojs 脚本 → 前端调现有 API 写入/校验/试运行 → 结果回灌给 AI 修正。

**非目标**（这轮不做）：
- 不改任何现有文件 API（CRUD/check/run 保持原样）。
- 不做服务端会话式编排（不搞"后端记住整个对话替你写文件"）——编排在浏览器侧。
- ~~不做流式输出~~ → **v1.29 已做**：`/api/ai/chat` 支持 `stream:true`，SSE 逐块推送，前端边收边渲染。

---

## 2. 复用的现有 API（AI 工具映射表）

内置面板在浏览器侧，**天然满足"只允许本机"**（控制台本身就是本机页面）。所以现有 API 原样可用。

| AI 想做的事 | 现成接口 | 入参 | 返回 |
|---|---|---|---|
| 看有哪些脚本 | `GET /api/jsapp` | — | 脚本清单+统计 |
| 读一个脚本 | `GET /api/jsapp/file?path=api/x.js` | query `path` | `{content, symbols}` |
| **写入/新建脚本** | `PUT /api/jsapp/file?path=api/x.js` | query `path` + body=源码 | `{ok}`（只本机） |
| 校验语法（不落盘） | `POST /api/jsapp/check` | JSON `{path, content}` | `{ok} \| {ok:false, error:{line,col,message}}` |
| 试运行 | `POST /api/jsapp/run?path=...` | query `path` | 运行结果或结构化错误 |
| 新建文件/目录 | `POST /api/jsapp/new` | JSON `{path, dir}` | `{ok,path}` |
| 改名/移动 | `POST /api/jsapp/rename` | JSON `{path, to}` | `{ok,path}` |
| 删除（进回收站） | `POST /api/jsapp/delete` | JSON `{path}` | `{ok}` |
| 看库表结构 | `GET /api/schema` | — | 表/列（拼上下文给 AI） |
| 调模型 | `POST /api/ai/chat` | JSON `{system, messages}` | `{reply, model}` |

站点与库的定位沿用控制台现有机制：`siteRoot(r)` 按站点名（cookie/host）走，`godb_db` cookie 选库——AI 面板不必显式传站点/库。

---

## 3. 一次对话的完整流程（编排在前端）

```
用户在面板输入需求
   │
   ├─① 组装上下文：读 gojs-ai-prompt.md 能力契约 + 当前库表结构(/api/schema) + 目标脚本内容
   │     → 作为 system + 首条 user 发给 POST /api/ai/chat
   │
   ├─② AI 回复：约定 AI 用代码块标注文件名，如
   │     ```js:api/employees.js
   │     const rows = db.query(...); Response.Ok({rows});
   │     ```
   │
   ├─③ 前端解析回复里的文件块 → 对每个文件：
   │     a. POST /api/jsapp/check 校验语法（结构化错误 line/col/message）
   │     b. 有错 → 把错误回灌给 AI（追加一条 user 消息），回到 ②，最多 N 轮
   │     c. 无错 → PUT /api/jsapp/file 直接写入（用户已选"直接写入"）
   │
   ├─④ 试运行：POST /api/jsapp/run → 运行时错误同样回灌给 AI 修
   │
   └─⑤ 结果展示：写入了哪些文件、校验/试运行是否通过、最终回复
```

**错误回灌格式**（把 check 的结构化错误变成给 AI 的消息）：
```
你生成的文件 api/employees.js 第 12 行第 9 列有语法错误：SyntaxError: 缺少分号。请只重发这一个文件的完整内容。
```

**防死循环**：纠错轮数上限 3 轮；超了就停下来把错误原样展示给用户，不再自动重试。

---

## 4. AI 输出协议（前端解析约定）

AI 的回复用带文件名的代码块标识要写哪个文件：

````
```js:api/employees.js
<完整脚本内容>
```
````

- 文件名相对站点根（和 `/api/jsapp/file?path=` 一致）。
- 一个回复可含多个代码块 → 多个文件。
- 没有代码块只有文字 → 当作纯回答展示，不写文件。
- 纯回答走安全 markdown 子集：标题 / 列表 / 表格 / 加粗 / 行内代码 / 普通围栏。表格只认「表头 + 合法分隔行」，数据行列数必须一致，否则按普通段落显示；全程 DOM 拼装，不用 `innerHTML`，不引第三方库。
- 前端解析失败（代码块没闭合）→ 不当错误崩掉，提示用户重来即可。

> 这层协议是前端和 AI 之间的约定，写进能力契约（TODO 3 那份）的"生成守则"里，让 AI 照着输出。

---

## 5. 安全护栏：批量删除 >50 需确认（前端计数）

用户决策：**删改允许，但一个回合里累计删除超过约 50 个文件时弹确认**。

实现方式（全在前端面板，不动后端）：
- 面板维护本回合的 `deleteCount` 计数器。
- AI 的回复里若解析出删除意图（或面板提供了删除动作），前端**先累加计数**再调 `/api/jsapp/delete`。
- 当 `deleteCount` 将超过阈值（默认 50，面板可配）时：**暂停执行、弹确认框**，列出待删文件清单；用户确认才继续，取消则丢弃剩余删除。
- 计数在"用户发送新消息"时归零（一个回合一个预算）。
- 底层 `/api/jsapp/delete` 本来就进回收站（`<data>/.jsapp-trash/`），这是第二层兜底——确认框是防"AI 一句话删光"，回收站是防"真删错了能捞回"。

**为什么放前端**：现有删除 API 是通用的（人工在文件树删也走它），在后端加 AI 专用计数会把"AI 会话"概念渗进文件层。前端是 AI 编排的所在地，护栏放这里最自然、改动最小。

---

## 6. 已知边界与取舍

- **AI 直接写入 + diff 只展示不阻塞**（v1.29 调整）：仍直接写入（流畅优先），但覆盖已有文件时在结果卡展示行级 `+/-` 对比供事后核对，不弹确认拦截。误生成仍靠回收站 + 编辑器撤销兜底。
- **完全可试运行**（用户已选）：AI 写完可跑含写操作的脚本。这意味着 AI 生成的 `INSERT/UPDATE/DDL` 会真改库——用户已接受此风险；控制台本身是本机工具。
- **出网跟随站点配置**：AI 生成脚本里的 `fetch` 走现有 `fetchPolicy`，不另开特权（内网默认拒，防 SSRF）。
- **流式**（v1.29 已做）：`/api/ai/chat` 支持 `stream:true`，后端削平上游 SSE 为 `delta/done/error` 事件，前端边收边渲染。注意：后端响应绝不能走 gzip 的定长路径（首次 Flush 若设 Content-Length 会让浏览器读第一块就断流），`text/event-stream` 在 gzip 层直通。
- **上下文长度**：能力契约 ~4K tokens + 表结构 + 脚本内容，长脚本可能撑爆上下文；面板要截断（只发相关脚本，不发全库）。

---

## 7. 落地清单（等做面板时）

| 步骤 | 做什么 | 状态 |
|---|---|---|
| 1 | 前端面板：对话 UI + 调用 `/api/ai/chat` | ✅ 已实现（v1.27，设置页 AI 分组 + 工作区右侧 AI 栏） |
| 2 | 前端：读 `gojs-ai-prompt.md` 拼 system | ✅ 已实现（v1.27，复制到 `web/assets/ai-prompt.md` 走 embed、前端 fetch；选了"复制进 assets"方案） |
| 3 | 前端：解析 AI 回复的文件块 → 调 check/run/file API 落地 | ✅ 已实现（v1.28，`js:路径`/`del:路径` 块；GET 探测→new→PUT+If-Match→run；`?site=` 站点感知；结果卡展示） |
| 4 | 前端：错误回灌循环（上限 3 轮）+ 删除计数护栏（阈值 50） | ✅ 已实现（v1.28，check/run 错误回灌≤3 轮；本回合删除计数>50 弹确认、新消息归零；底层进回收站） |
| 5 | 端到端验证：一句话 → 生成 → 校验 → 写入 → 试运行 → 查库确认 | ✅ v1.28 假模型 E2E：落地 8/8（写入+试运行返回 count=12）、回灌 5/5（坏→修两轮覆盖写入）；全量 go test 绿 |

> 步骤 2 已定案：契约复制到 `web/assets/ai-prompt.md` 走 embed。改契约要随前端一起 rebuild。
> **v1.30 补充**：新增 `GET /api/ai/prompt`（只读、本机）：优先读 `<数据目录>/ai-prompt.md`（可直接改、热生效、免编译），
> 没有就回退 embed。前端优先走接口、失败回退 `/ai-prompt.md`。要改契约不必再 rebuild，把文件放数据目录即可。

## 8. 第二轮完善（v1.30）

| # | 项 | 要点 |
|---|---|---|
| 1 | 写入后刷新已打开标签 | `jswReloadTab(path, force)`；有未保存改动时不硬覆盖，提示用户 |
| 2 | 历史裁剪 | `MAX_HISTORY_MSGS=24`，超了丢最旧且从 user 起头 |
| 3 | 停止生成 | `AbortController` + 停止按钮；中断显示「已停止」 |
| 4 | schema 带站点/库 | `schemaResp.DB = d.Name`；system 头部「站点：X；库：Y」 |
| 5 | 试运行方法适配 | GET 得 405（非「没有这个脚本」）→ 换 POST 重跑，避免 POST 接口误判 |
| 6 | 历史持久化 | `localStorage['jsw.aiHistory:<站点>']`，按站点隔离 |
| 7 | 重试 | 砍掉最后一条 user 之后的记录并重发 |
| 8 | 契约只读接口 | `GET /api/ai/prompt`（数据目录优先、embed 兜底） |
| 9 | 耗时/用量 | 每轮流式结束显示「用时 Ns · 回复约 N 字符」 |
| 10 | 多文件事务性提示 | 部分失败时明确列出已落盘文件（无回滚，走回收站/撤销） |

## 9. 第三轮：四项进阶能力（v1.31）

用户决策（v1.32 定稿）：FC **并存**，**默认工具协议**（自动任务模式默认开 = 走 tools；两个协议开关都关才切回文本协议）—— 早期写的是"默认文本"，2026-12-11 按实际代码口径改定；压缩 **混合**（摘要→硬裁）；预确认 **开关默认关**；读原文 **走 tool 按需 read**。

| # | 项 | 要点 |
|---|---|---|
| 1 | 生成前预确认 | 设置页开关 `jsw.aiConfirmWrite`（默认关）；开启后每个文件落盘前弹 diff confirm，取消则跳过该文件 |
| 2 | 上下文压缩 | `COMPRESS_CHARS=40000`：超阈值调模型摘要老轮次（保留最近 `KEEP_RECENT=6` 条原文），摘要失败退化保留一半，仍超硬裁；摘要标记「此前对话摘要」 |
| 3 | FC 后端 | `aiChatReq.Tools/ToolChoice` 透传；放开 `tool` 角色（须带 tool_call_id）；流式按 index 拼 `tool_calls` delta，done 事件带 `tool_calls`；非流式回传 |
| 4 | FC 前端 | 设置页 `jsw.aiToolsMode`（默认关）+ `jsw.aiTaskMode`（默认开）；**`useTools = taskMode() \|\| toolsMode()` → 默认工具协议**，两者都关才走文本协议。tools 模式注册 `read_file`/`write_file`/`delete_file`/`screenshot`/`run_http`/`done`，工具结果作为 `role:tool` 消息回灌，循环上限 `MAX_TOOL_ROUNDS=8`（任务模式 `MAX_TASK_STEPS=20`） |

> **注意**：`read_file` 只在 tools 模式可用——文本协议下模型无法主动索取文件内容（这是"并存 + tool 按需读"的必然结果）。
> 后端 `messages` 角色从 user/assistant 放宽为 user/assistant/tool，仅影响 ai 转发层。
> 真实 DeepSeek flash 支持 tool calls（实测返回 tool_calls 正常）。

## 10. 第四轮：七项扩展（v1.32）

| # | 项 | 要点 |
|---|---|---|
| 1 | 网页预览 | `parseBlocks` 认 `html:`/`css:` 块（扩展名须匹配）；非 .js 跳过 gojs 校验（后端 `{ok:true,skipped:true}`）；本轮所有文件写完后统一打开 `wwwroot/*.html` 预览（先预览后写 css 会丢样式） |
| 2 | 截图→界面 | AI 面板「贴图」按钮 + 粘贴图片；`content` 支持多模态数组；后端 `aiMessage.Content any`（文本 256KB / 数组 8MB 上限）；图片 base64 不进 localStorage（存 `[图片]` 占位） |
| 3 | AI 审查脚本 | 工坊「AI 审查」→ 读当前标签全文发给模型；只读不落地（不调 landReply），历史只存短句、源码不进 history |
| 4 | 自然语言→SQL | SQL 编辑器「AI 生成」弹窗；结果剥 ```sql 围栏后只填编辑器，绝不自动执行 |
| 5 | 对话单条编辑/删除 | user 消息 hover 出按钮；按**消息对象引用**定位（索引会因历史裁剪错位） |
| 6 | 失败差异补丁 | 校验失败只回灌出错行附近片段（带 `>>` 标记与行号）；把历史里整份旧文件压成占位，避免每轮重发 |
| 7 | 成本估算 | `estTokens`（中文≈1 字 1 token、英文≈4 字符 1 token）；按 flash 空闲价粗估 ¥ |
>
> 落地实现踩过的坑（v1.28）：`api()` 对 404 返回 `{error}` 不抛异常，GET 探测文件存在性要判 `content` 字段而非靠 catch；
> `run` 的站点从 JSON body 的 `site` 读（其它接口走 `?site=`），必须单独带；PUT 保存只收已存在文件，新文件要先 `new`。

## 11. 第五轮：任务模式（自主开发 + 自测 + 验收，v1.33）

定位：**单机、单开发者**，不做多用户/权限；完成通知只用**页面内提示**（toast + 完成卡），不接邮件/IM。

| # | 项 | 要点 |
|---|---|---|
| 1 | 自适应深度 | 默认开；步数上限 20 但**不强制走满**，AI 按复杂度自己停（`done`） |
| 2 | 程序断言 | `run_http` 支持 `expect{status, bodyHas, bodyNotHas}`，由前端程序判定，不靠模型自说自话 |
| 3 | 视觉验收 | `POST /api/jsapp/shot`：服务端 exec 本机 Chrome/Edge `--headless=new --screenshot`，按站点真实地址渲染；图片以**多模态 user 消息**回灌（OpenAI 里 tool 消息只能放文本） |
| 4 | 无 Chrome 降级 | 返回 `reason:no-chrome` + 明确提示，AI 改用源码关键字检查，并在 summary 说明未做视觉验证 |
| 5 | 质量闸门 | 改过文件却没自测就 `done` → 完成卡标红「未验证」，不假装成功 |
| 6 | 安全 | 截图限本机、限 `wwwroot/*.html`；窗口尺寸上限 3000x2400；25s 超时；3MB 上限；临时目录用后即删 |

为什么要服务端截图：控制台预览是 iframe 指向站点真实地址，跨源读不到内容，前端截不了图。

> 后续可做（非本轮）：批量任务队列、任务历史记录、失败原因归档。—— **v1.35 已全部落地，见 §12。**

## 12. 第六轮：任务记忆与批量（v1.35）

定位不变：单机单开发者，通知只在页面内。本轮补齐"任务做完之后"的记忆与回退能力。

| # | 项 | 要点 |
|---|---|---|
| 1 | `list_files` 工具 | AI 动手前先列站点脚本/静态页（复用 `/api/jsapp` 的 `scripts`/`statics`，带 `summary`），不用猜路径；改现有文件前 `list_files` → `read_file` |
| 2 | 任务档案 | 每次任务收尾存一条（localStorage、按站点隔离、上限 30）：需求原文、结局(done/unverified/failed/stopped)、改动文件、自测结论、轮数、token/金额、耗时、失败原因。所有收尾路径统一归档。面板「任务记录」可回看、清空 |
| 3 | 断点续跑 | 重试时从档案里找"同需求且未完成"的最近一条，把已改文件/失败原因/自测结论作为续跑提示注入本轮，**接着做不从头重来** |
| 4 | 批量队列 | 「批量」弹窗每行一个需求（≤20），串行逐个执行，前一个结束才进下一个；面板队列条显示进度，可取消；完成一个 toast 一个 |
| 5 | 任务级撤销 | 任务记录卡上「撤销这些文件」：把该任务改过的文件批量移进回收站（可恢复）。**是移走不是恢复旧版**——覆盖前的旧内容仍在回收站 |
| 6 | 验收分级 | 程序断言 > 截图验收；`markVerified` 统一记，visual 不覆盖 assert；完成卡明确标"仅视觉通过，逻辑未用断言验证"；成本汇总到完成卡 |

**刻意没做**（记下来避免反复讨论）：多工具并行执行（写/删/截图有副作用和顺序依赖，串行更可靠）；schema 按需注入（当前 6 张表全量很小，按需要多一轮交互，表多了再做）。

调试接口：`window.aiPanel.toolNames/archiveTask/loadTasks/runQueue`、`window.aiTasks.resumeHint`，`tools/ui_check.js` 新增 3 条断言覆盖。

## 13. 第七轮：看得见 + 判得准 + 存得住（v1.36）

用户确认按第一档→第三档顺序推进。定位不变：单机单开发者，通知只在页面内。

| # | 项 | 要点 |
|---|---|---|
| 1 | 步骤轨迹 | `jswAITrace`：任务执行中逐条记录工具名与结果摘要（首行带 ✓/✗ 上色），可收起；状态条只给粗粒度，轨迹给细粒度 |
| 2 | 中途补充指示 | `jswAISteerBar` 任务运行中显示；用户排一句，send 每轮开头以 `【用户中途补充】` user 消息注入历史，不必停止重来 |
| 3 | 程序断言加硬 | 抽出通用 `evalExpect`，支持 `status/bodyHas/bodyNotHas/headers/maxMs/json`（点分路径、`$exists`）；空 expect 不算通过 |
| 4 | 查库断言 | 新增 `query_db` 工具：只读 SELECT（挡住非 SELECT），按列名把 rows 转对象数组，`expect.rowCount/json` 由程序判定；都靠 `markVerified('assert')` |
| 5 | 撤销恢复旧版 | 新增 `POST /api/jsapp/restore`：把 PUT 前的单代备份写回原路径（区别于回收站的 rename restore）；新建文件无备份则退回回收站删除。备份只留一代，确认框如实说明 |
| 6 | 截图等待条件 | screenshot 加 `delay`(500~20000ms) 与 `waitFor`（选择器提示）；CLI `--headless --screenshot` 无法真正等选择器（那是 CDP 能力），转成固定延时 + `waitNote` 明确告知降级，诚实不误导 |
| 7 | schema 按需注入 | 工具模式 system 只给「表名(列数)」，新增 `describe_table` 工具按需取列定义；纯文本协议无工具，仍给全量列定义（否则写不出正确 SQL） |
| 8 | 只读工具并行 | `list_files/read_file/describe_table/query_db` 连续调用 `Promise.all` 并行；有副作用（写/删/截图/done）仍串行；结果按原 toolCalls 顺序回灌，保证 tool_call_id 配对 |
| 9 | 后端存档 | `GET/POST /api/ai/store`：history/tasks 按站点写 `<data>/ai/<站点>.json`（本机、临时文件+改名、互斥锁）；前端 localStorage 首屏快取 + 防抖双写 + 启动异步拉取覆盖，后端不可用静默降级 |

**新增后端接口**：`/api/jsapp/restore`、`/api/ai/store`（均本机限定）。
**新增前端工具**：`describe_table`、`query_db`（工具清单现 9 个：list_files/describe_table/read_file/write_file/delete_file/run_http/query_db/screenshot/done）。
**单测**：`jsapp_restore_test.go`、`ai_store_test.go`、`TestShotBudget`；`tools/ui_check.js` 新增 4 条浏览器断言（断言引擎/schema 摘要/新能力 UI/存档往返）。

刻意没做（延续）：多工具并行写（有副作用与顺序依赖）、服务端编排/定时跑、多用户权限、邮件/IM 通知。

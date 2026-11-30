# GodScript 微型 JS 引擎设计文档

## 一、项目定位与设计哲学

GodScript 是一个专为 `godb` 打造的、复杂度对标经典 ASP 的轻量级 JavaScript 引擎。

- **设计哲学**：**克制与同步**。摒弃复杂的异步事件循环与模块化系统，利用 Go 的 Goroutine 实现"底层高并发，上层纯同步"的极简执行模型。
- **核心目标**：将 `godb` 从单纯的数据库，升级为"自带应用服务器的轻量级全栈容器"。

## 二、语言特性支持边界

为了保持引擎的轻量与高效，GodScript 严格限定支持的 ECMAScript 特性：

- **基线支持 (ES5.1)**：完整支持 `var`、基础控制流、函数与闭包、以及核心内置对象（`Object`、`Array`、`JSON`、`Math` 等）。
- **现代语法糖 (精选 ES6+)**：支持 `let/const`（块级作用域）、箭头函数、模板字符串、解构赋值、可选链 (`?.`) 和空值合并 (`??`)。
- **坚决砍掉的特性**：不支持 `Promise`、`async/await`、原生 `import/export`、`class` 语法糖以及 `Proxy/Reflect` 等元编程特性。

## 三、核心架构设计

系统采用经典的编译原理三步走架构，纯 Go 实现，零外部依赖：

1. **词法分析器 (Lexer)**：将 JS 源码打碎为 Token 流，不处理复杂的正则字面量。
2. **语法分析器 (Parser)**：采用递归下降解析算法，将 Token 流转换为抽象语法树 (AST)。
3. **树遍历解释器 (Interpreter)**：直接遍历 AST 执行，维护简单的全局与函数作用域链，采用同步阻塞执行模型。

## 四、并发模型

- **一请求一协程 (Goroutine-per-request)**：每个 HTTP 请求到达时，Go 宿主层启动一个全新的 Goroutine，并实例化一个全新的 GodScript 运行时。
- **同步阻塞 I/O**：JS 代码中的数据库查询或网络请求均为同步调用。当遇到 I/O 阻塞时，Go 调度器自动挂起当前 Goroutine 并调度其他任务，I/O 完成后唤醒继续执行。对 JS 开发者完全透明。

## 五、宿主 API 与模块化

GodScript 采用类 ASP 的全局对象注入机制，并通过 CommonJS 规范实现模块化：

- **全局对象注入**：
  - `Request`：只读，包含 `Method`、`Path`、`Query`、`Body` 等 HTTP 请求信息。
  - `Response`：写入，提供 `Status()`、`Header()`、`Write()` 等方法控制 HTTP 响应。
  - `db`：绑定 `godb` 实例，提供同步的 `query(sql)` 方法，直接返回 PG 查询结果数组。
- **模块化机制 (CommonJS)**：
  - 通过 Go 宿主注入全局 `require(path)` 函数，实现同步模块加载。
  - 模块内部通过 `module.exports` 导出接口，完美兼容主流编辑器的智能提示（配合 `.d.ts` 声明文件）。

## 六、错误处理与调试

- **精准定位**：解释器在遇到语法错误或运行时异常时，必须抛出包含文件名、行号、列号的详细错误信息。
- **HTTP 500 响应**：Go 宿主层捕获 JS 异常后，中断脚本执行，向客户端返回 HTTP 500 状态码，并在服务端控制台打印类似 V8 引擎的错误堆栈。

## 七、开发路线图 (MVP)

- **Phase 1**：实现基础 Lexer 与 Parser，支持 `var`、四则运算、`if/else`、`for` 循环。
- **Phase 2**：实现函数声明、参数传递、作用域链及 `return` 语句。
- **Phase 3**：实现 Go 宿主桥接，注入 `console.log`、`JSON` 及 `db.query` 等同步函数。
- **Phase 4**：封装 `net/http`，实现 `Request/Response` 对象及 `require` 模块加载，完成类 ASP 闭环。

/* ================= AI 助手面板（gojs 工作区右侧栏）=================
   输入一句话 → 组装 system(能力契约 + 表结构) → POST /api/ai/chat →
   解析回复里的文件块 → check 校验 → 写入文件 → run 试运行 → 结果回灌。

   依赖 app.js 已定义的全局：el / api / toast；jsapp.js 的 jsaUrl / jswSite /
   jswRefresh（本文件在其后加载）。对话历史只在内存里，切站点/刷新即丢。

   安全：
   - AI 文本一律用 textContent 进 DOM，绝不 innerHTML。
   - 文件写入 / check / run / delete 全走现有本机 API，带 ?site= 走当前站点。
   - 校验错误回灌最多 3 轮；删除超阈值弹确认；底层删除进回收站兜底。 */
(function () {
  const $ = id => document.getElementById(id);
  const bar = $('jswAI');
  const msgsBox = $('jswAIMsgs');
  const input = $('jswAIInput');
  const sendBtn = $('btnJswAISend');
  const clearBtn = $('btnJswAIClear');
  const retryBtn = $('btnJswAIRetry');
  const stopBtn = $('btnJswAIStop');
  const toggleBtn = $('btnJswAI');
  const closeBtn = $('btnJswAIClose');
  const stateEl = $('jswAIState');
  const cfgHint = $('jswAIConfigHint');
  if (!bar || !msgsBox || !input || !sendBtn) return; // 面板没在页面上（老 HTML），安静退出

  const OPEN_KEY = 'jsw.aiOpen';
  const DEL_LIMIT_KEY = 'jsw.aiDelLimit'; // 删除护栏阈值（每回合累计），默认 50
  const MAX_FIX_ROUNDS = 3;               // 校验/运行错误回灌上限
  const MAX_HISTORY_MSGS = 24;            // 对话历史上限（条）；超了丢最旧的，防撑爆上下文
  const MAX_TOOL_ROUNDS = 8;              // tools 模式工具调用循环上限（读/写/删可能多轮）
  const AKEY_OPEN = '1', AKEY_CLOSED = '0';
  let history = [];      // [{role:'user'|'assistant', content}]
  let contract = '';     // 能力契约文本（优先 /api/ai/prompt，回退 /ai-prompt.md）
  let busy = false;
  let deleteCount = 0;   // 本回合累计删除数（用户发新消息时归零）
  let stopCtl = null;    // 当前流式的 AbortController（点「停止」时 abort）

  // 对话历史按站点隔离持久化：切站点/刷新能接着看，不同站点互不串。
  function histKey() {
    let site = '';
    try { site = (typeof jswSite !== 'undefined' && jswSite) ? jswSite : ''; } catch (e) {}
    return 'jsw.aiHistory:' + (site || 'default');
  }
  function loadHistory() {
    try {
      const s = localStorage.getItem(histKey());
      const arr = s ? JSON.parse(s) : [];
      if (Array.isArray(arr)) history = arr.filter(m => m && m.role && typeof m.content === 'string');
    } catch (e) { history = []; }
  }
  function saveHistory() {
    try { localStorage.setItem(histKey(), JSON.stringify(history)); } catch (e) {}
  }
  // 裁剪：保留最近 N 条，且尽量从 user 消息起头（别让第一条是孤立的 assistant）
  function trimHistory() {
    if (history.length <= MAX_HISTORY_MSGS) return;
    history = history.slice(history.length - MAX_HISTORY_MSGS);
    while (history.length && history[0].role !== 'user') history.shift();
  }

  /* ---- 上下文压缩（混合策略）----
     历史总字符超阈值时：先把"较老的轮次"交给模型摘要成一段要点，
     只保留最近 KEEP_RECENT 条原文；摘要后若仍超阈值就再硬裁。
     目的：长会话省钱、不撑爆上下文，又不至于突然"失忆"。 */
  const COMPRESS_CHARS = 40000;  // 触发摘要的字符阈值（约 15–25K token，普通会话远达不到）
  const KEEP_RECENT = 6;         // 摘要时保留的最近原文条数
  let lastSummary = '';          // 最近一次摘要文本（持久化用）

  function histChars(list) {
    let n = 0;
    for (const m of list) n += (m.content || '').length;
    return n;
  }

  // 把一批旧消息拼成摘要输入
  function digestOld(oldMsgs) {
    const lines = oldMsgs.map(m => (m.role === 'user' ? '用户：' : 'AI：') + m.content);
    return '以下是之前的对话片段，请压缩成不超过 400 字的要点，保留：用户要做什么、已生成/修改了哪些文件、还有哪些没解决。只输出要点，不要客套。\n\n'
      + lines.join('\n\n');
  }

  // 返回压缩后的历史数组（不直接改 history，便于失败时降级）
  async function compressHistory(list) {
    if (histChars(list) <= COMPRESS_CHARS) return list;
    const oldMsgs = list.slice(0, Math.max(0, list.length - KEEP_RECENT));
    const recent = list.slice(Math.max(0, list.length - KEEP_RECENT));
    if (!oldMsgs.length) return list;
    let summary = '';
    try {
      // 非流式、短回复；未配置/失败会抛，走下面的硬裁兜底
      const r = await api('/api/ai/chat', {
        system: '你是对话摘要器，只输出紧凑要点。',
        messages: [{ role: 'user', content: digestOld(oldMsgs) }],
      });
      if (r && r.reply && r.reply.trim()) summary = r.reply.trim();
    } catch (e) { summary = ''; }
    let merged;
    if (summary) {
      lastSummary = (lastSummary ? '（更早的摘要）' + lastSummary + '\n\n' : '') + summary;
      merged = [{ role: 'user', content: '【此前对话摘要】\n' + lastSummary }].concat(recent);
    } else {
      // 摘要失败：退化。别丢上下文太多，就保留最近一半。
      merged = list.slice(Math.max(0, list.length - Math.ceil(list.length / 2)));
    }
    // 摘要后仍超阈值：继续硬裁最近若干条（摘要本身很短，一般不会走到这）
    let guard = 0;
    while (histChars(merged) > COMPRESS_CHARS && merged.length > 2 && guard++ < 20) {
      merged = merged.slice(Math.max(0, merged.length - Math.ceil(merged.length * 0.6)));
      while (merged.length && merged[0].role !== 'user') merged.shift();
    }
    return merged;
  }

  /* ---- 展开/收起 ---- */
  function setOpen(open, remember) {
    document.documentElement.setAttribute('data-jsw-ai', open ? '1' : '0');
    if (toggleBtn) toggleBtn.classList.toggle('on', open);
    if (remember !== false) localStorage.setItem(OPEN_KEY, open ? '1' : '0');
    if (open && msgsBox) { try { msgsBox.scrollTop = msgsBox.scrollHeight; } catch (e) {} }
  }
  function isOpen() { return document.documentElement.getAttribute('data-jsw-ai') === '1'; }
  const remembered = localStorage.getItem(OPEN_KEY);
  setOpen(remembered ? remembered === AKEY_OPEN : window.innerWidth >= 1100, false);
  if (toggleBtn) toggleBtn.addEventListener('click', () => setOpen(!isOpen()));
  if (closeBtn) closeBtn.addEventListener('click', () => setOpen(false));

  /* ---- 站点感知的 URL ----
     jsaUrl 是 jsapp.js 顶层函数（非模块，挂全局），会给 /api/jsapp/* 补 ?site=。
     ai.js 在其后加载，直接复用；万一将来被拆成模块，这里兜底原样返回。 */
  function jurl(u) {
    try { return (typeof jsaUrl === 'function') ? jsaUrl(u) : u; } catch (e) { return u; }
  }

  /* ---- 配置状态提示 ---- */
  async function refreshState() {
    if (stateEl) stateEl.textContent = '检查配置中…';
    try {
      const d = await api('/api/config');
      const ai = d && d.ai || {};
      if (stateEl) stateEl.textContent = ai.configured ? '已连接 · ' + (ai.model || '') : '未配置';
      if (ai.configured) {
        cfgHint.classList.add('hidden');
        cfgHint.textContent = '';
      } else {
        cfgHint.classList.remove('hidden');
        cfgHint.textContent = '';
        cfgHint.appendChild(document.createTextNode(
          'AI 还没配置。到 设置 → AI 填接口地址和模型名后即可使用。'));
        const link = el('a', '', '去设置');
        link.href = '#';
        link.addEventListener('click', ev => {
          ev.preventDefault();
          if (typeof openSettings === 'function') openSettings('ai');
          else if (typeof window.openSettings === 'function') window.openSettings('ai');
        });
        cfgHint.appendChild(document.createTextNode('  '));
        cfgHint.appendChild(link);
      }
    } catch (e) {
      if (stateEl) stateEl.textContent = '配置读取失败';
    }
  }

  /* ---- 消息渲染 ----
     AI 回复里的 ```js:路径 / ```del:路径 代码块用 <pre><code> 展示。
     文本部分 textContent 填入，绝不用 innerHTML。 */
  function renderBubbleText(container, text) {
    const re = /```(js|del):([^\n`]+)\n([\s\S]*?)```/g;
    let last = 0, m;
    const pushText = s => {
      if (!s) return;
      const code = el('span', '', s);
      code.style.whiteSpace = 'pre-wrap';
      container.appendChild(code);
    };
    while ((m = re.exec(text)) !== null) {
      pushText(text.slice(last, m.index));
      const label = el('div', '', (m[1] === 'del' ? '删除 ' : '文件 ') + m[2].trim());
      label.style.cssText = 'font-size:calc(10px * var(--fs));color:var(--text-3);margin-top:6px;';
      container.appendChild(label);
      if (m[1] === 'js') {
        const pre = document.createElement('pre');
        const code = document.createElement('code');
        code.textContent = m[3].replace(/\n$/, '');
        pre.appendChild(code);
        container.appendChild(pre);
      }
      last = re.lastIndex;
    }
    pushText(text.slice(last));
    if (!text) container.appendChild(document.createTextNode('（空回复）'));
  }

  function addMessage(role, text, isErr) {
    const empty = msgsBox.querySelector('.jsw-ai-empty');
    if (empty) empty.remove();
    const wrap = el('div', 'jsw-ai-msg ' + (isErr ? 'err' : role));
    wrap.appendChild(el('div', 'who', role === 'user' ? '你' : (isErr ? '提示' : 'AI')));
    const bubble = el('div', 'bubble');
    if (role === 'user' || isErr) bubble.textContent = text;
    else renderBubbleText(bubble, text);
    wrap.appendChild(bubble);
    msgsBox.appendChild(wrap);
    msgsBox.scrollTop = msgsBox.scrollHeight;
    return wrap;
  }

  /* ---- 流式气泡：边收边显示，结束时再解析代码块 ----
     流式期间用纯文本（白空格保留），避免半截代码块被反复解析闪烁；
     收完调 finish() 换成最终渲染。返回 {update, finish}。 */
  function startStreamBubble() {
    const empty = msgsBox.querySelector('.jsw-ai-empty');
    if (empty) empty.remove();
    const wrap = el('div', 'jsw-ai-msg assistant');
    wrap.appendChild(el('div', 'who', 'AI'));
    const bubble = el('div', 'bubble');
    const live = el('span', '', '');
    live.style.whiteSpace = 'pre-wrap';
    bubble.appendChild(live);
    wrap.appendChild(bubble);
    msgsBox.appendChild(wrap);
    msgsBox.scrollTop = msgsBox.scrollHeight;
    return {
      update: t => { live.textContent = t; msgsBox.scrollTop = msgsBox.scrollHeight; },
      finish: t => {
        bubble.textContent = '';
        renderBubbleText(bubble, t || '（空回复）');
        msgsBox.scrollTop = msgsBox.scrollHeight;
      },
    };
  }

  /* ---- 落地结果卡（写入/校验/试运行的状态，纯 DOM 构造）---- */
  function addResultCard(lines, ok) {
    const empty = msgsBox.querySelector('.jsw-ai-empty');
    if (empty) empty.remove();
    const wrap = el('div', 'jsw-ai-msg result' + (ok ? '' : ' err'));
    wrap.appendChild(el('div', 'who', '落地'));
    const bubble = el('div', 'bubble');
    for (const line of lines) {
      const row = el('div', '', line.text);
      let css = 'white-space:pre-wrap;margin:2px 0;';
      if (line.bad) css += 'color:var(--danger);';
      else if (line.diff === 'add') css += 'color:var(--ok);font-family:var(--mono);font-size:calc(11px * var(--fs));';
      else if (line.diff === 'del') css += 'color:var(--danger);font-family:var(--mono);font-size:calc(11px * var(--fs));';
      else if (line.head) css += 'color:var(--text-2);font-weight:600;';
      row.style.cssText = css;
      bubble.appendChild(row);
    }
    wrap.appendChild(bubble);
    msgsBox.appendChild(wrap);
    msgsBox.scrollTop = msgsBox.scrollHeight;
  }

  function showEmpty() {
    msgsBox.innerHTML = '';
    const e = el('div', 'jsw-ai-empty',
      '说一句需求，AI 会生成 gojs 脚本并自动校验、写入、试运行。\n'
      + '生成的文件会直接写进当前站点；删除超过 50 个会先问你。');
    e.style.whiteSpace = 'pre-line';
    msgsBox.appendChild(e);
  }

  /* ---- system 组装：能力契约 + 当前库表结构 ---- */
  // 能力契约：优先走后端只读接口（读磁盘 docs 文件，改契约不用重编译），
  // 回退到静态 /ai-prompt.md（embed 内置）。两者内容一致，后者保证离线可用。
  async function loadContract() {
    if (contract) return contract;
    try {
      const r = await fetch('/api/ai/prompt', { cache: 'no-store' });
      if (r.ok) {
        const j = await r.json();
        if (j && typeof j.text === 'string' && j.text.trim()) {
          contract = j.text;
          return contract;
        }
      }
    } catch (e) { /* 接口不可用时回退 */ }
    const res = await fetch('/ai-prompt.md', { cache: 'no-store' });
    if (!res.ok) throw new Error('读不到能力契约（/api/ai/prompt 与 /ai-prompt.md 都失败）');
    contract = await res.text();
    return contract;
  }

  // 表结构带上当前站点与库名（AI 才知道自己写的是哪个站点/库，避免张冠李戴）；
  // 走 jurl 让 ?site= 跟当前工作区一致。
  async function buildSchemaText() {
    let site = '';
    try { site = (typeof jswSite !== 'undefined' && jswSite) ? jswSite : ''; } catch (e) {}
    try {
      const d = await api(jurl('/api/schema'));
      const tables = (d && d.tables) || [];
      const dbName = (d && d.db) || dbLabelFromPage();
      const head = '站点：' + (site || 'default') + '；库：' + (dbName || '未知');
      if (!tables.length) return head + '\n（当前库没有表）';
      return head + '\n' + tables.map(t => {
        const cols = (t.columns || []).map(c =>
          c.name + ' ' + c.type + (c.primaryKey ? ' PK' : '') + (c.notNull ? ' NOT NULL' : ''));
        return t.name + '(' + cols.join(', ') + ')';
      }).join('\n');
    } catch (e) {
      return '（读取表结构失败：' + e.message + '）';
    }
  }

  // 页面上通常有当前库名的显示（顶部/状态区），拿不到就留空。
  function dbLabelFromPage() {
    try {
      const e = document.querySelector('.db-name, #dbName, [data-db-name]');
      return e ? (e.getAttribute('data-db-name') || e.textContent || '').trim() : '';
    } catch (e) { return ''; }
  }

  /* ---- 解析 AI 回复里的文件块 / 删除块 ---- */
  function parseBlocks(text) {
    const re = /```(js|del):([^\n`]+)\n([\s\S]*?)```/g;
    const files = [], dels = [];
    let m;
    while ((m = re.exec(text)) !== null) {
      const path = m[2].trim();
      if (m[1] === 'del') {
        if (path) dels.push(path);
      } else {
        if (path && /\.js$/i.test(path)) files.push({ path: path, content: m[3].replace(/\n$/, '') });
      }
    }
    return { files: files, dels: dels };
  }

  /* ---- 校验错误回灌文案（对齐后端 aiFeedbackFromCheck）---- */
  function feedbackFromCheck(path, e) {
    const p = path || '(未指定文件)';
    return '你生成的文件 ' + p + ' 在第 ' + (e.line || 1) + ' 行第 ' + (e.col || 1)
      + ' 列有错误：' + (e.message || '语法错误')
      + '。请只重发这一个文件的完整修正版代码（用 ```js:' + p + ' 代码块），不要包含解释。';
  }
  function feedbackFromRun(path, res) {
    const p = path || '(未指定文件)';
    return '你生成的文件 ' + p + ' 试运行返回 HTTP ' + (res.status || 0)
      + '，响应：' + String(res.body || '').slice(0, 500)
      + '。请只重发这一个文件的完整修正版代码（用 ```js:' + p + ' 代码块），不要包含解释。';
  }

  /* ---- 写文件：先 GET 探测存在性 → 存在则 PUT(带 If-Match)，不存在则先 new 再 PUT ---- */
  async function putFile(path, content) {
    let etag = '', exists = false, oldContent = '';
    // api() 对 404 不抛异常，直接返回 {error:"gojs: 脚本不存在"}。
    // 所以只要 GET 没拿到 content，就当"不存在"→ 先 new 再 PUT。
    // 真正的权限/配置错误会在 new 或 PUT 阶段冒出来，这里不必提前拦。
    try {
      const cur = await api(jurl('/api/jsapp/file?path=' + encodeURIComponent(path)));
      if (cur && cur.content !== undefined && !cur.error) {
        etag = cur.etag || '';
        exists = true;
        oldContent = cur.content;
      }
    } catch (e) {
      exists = false; // 网络/解析异常也当不存在，让后续 new/PUT 给出更准确的错误
    }
    if (!exists) {
      const made = await api(jurl('/api/jsapp/new'), { path: path, dir: false });
      if (made && made.error) throw new Error(made.error);
    }
    // PUT 走 fetch 原生：api() 只封装 GET/POST，且这里 body 是纯文本不是 JSON
    const headers = { 'Content-Type': 'text/plain; charset=utf-8' };
    if (etag) headers['If-Match'] = etag;
    const res = await fetch(jurl('/api/jsapp/file?path=' + encodeURIComponent(path)), {
      method: 'PUT', headers: headers, body: content,
    });
    const text = await res.text();
    let data = {};
    try { data = JSON.parse(text); } catch (e) { data = { error: text.slice(0, 200) }; }
    if (res.status === 409) throw new Error('文件在磁盘上被改过了，未覆盖（请重开编辑器再试）');
    if (!res.ok || data.error) throw new Error(data.error || ('写入失败 HTTP ' + res.status));
    return { data: data, existed: exists, oldContent: oldContent };
  }

  // reloadOpenTab 把 AI 刚写入的文件同步进已打开的编辑器标签（若有）。
  // 返回一句提示文案（null 表示无需提示）：手上有未保存改动时不动，提示用户。
  async function reloadOpenTab(path) {
    if (typeof jswReloadTab !== 'function') return null;
    try {
      const r = await jswReloadTab(path, false);
      if (r && r.dirty) return path + ' 编辑器里有未保存改动，未自动刷新（保存会覆盖 AI 版本，请先看再决定）';
    } catch (e) { /* 刷新失败不影响落地结果 */ }
    return null;
  }

  async function checkFile(path, content) {
    const d = await api(jurl('/api/jsapp/check'), { path: path, content: content });
    if (d && d.error && !('ok' in d)) throw new Error(d.error);
    return d; // {ok:true} | {ok:false, error:{line,col,message}}
  }

  // runFile 先按 GET 冒烟试跑；若脚本明确拒绝 GET（405，典型是只处理 POST 的接口），
  // 换 POST 再试一次 —— 否则一个正常的 POST 接口会被一直判成「有错」而反复回灌。
  // 注意 run 的站点从 JSON body 的 site 读（其它接口走 ?site=），必须带上。
  async function runFile(path) {
    let site = '';
    try { site = (typeof jswSite !== 'undefined' && jswSite) ? jswSite : ''; } catch (e) {}
    const body = { path: path, method: 'GET', site: site };
    let run = await api(jurl('/api/jsapp/run'), body);
    // 「没有这个脚本」是真错误（路径没匹配到），不重试；405 才是方法不符，值得换 POST。
    const notFound = run && (run.status === 404 || /没有这个脚本/.test(String(run.error || run.body || '')));
    if (!notFound && run && (run.status === 405 || /method not allowed/i.test(String(run.body || '')))) {
      run = await api(jurl('/api/jsapp/run'), { path: path, method: 'POST', site: site });
      if (run && typeof run === 'object') run._method = 'POST';
    }
    return run;
  }

  /* ---- function calling 工具定义与执行 ----
     仅 tools 模式用；文本协议模式下不注册这些工具。
     read_file 让 AI 按需读现有脚本原文（这是文本协议拿不到的能力）。 */
  const TOOL_DEFS = [
    {
      type: 'function',
      function: {
        name: 'read_file',
        description: '读取当前站点某个脚本文件的完整源码。改现有脚本前先用它看原文，避免重复造轮子或漏掉已有逻辑。',
        parameters: {
          type: 'object',
          properties: { path: { type: 'string', description: '脚本相对路径，如 api/employees.js' } },
          required: ['path'],
        },
      },
    },
    {
      type: 'function',
      function: {
        name: 'write_file',
        description: '把完整脚本源码写入/覆盖某个文件（会先做语法校验，通过后再试运行）。新建或改脚本都用它。',
        parameters: {
          type: 'object',
          properties: {
            path: { type: 'string', description: '脚本相对路径，如 api/employees.js（不要带前导斜杠）' },
            content: { type: 'string', description: '完整脚本源码（整份，不是片段）' },
          },
          required: ['path', 'content'],
        },
      },
    },
    {
      type: 'function',
      function: {
        name: 'delete_file',
        description: '删除某个脚本文件（移进回收站，可恢复）。删除前确认确实不再需要。',
        parameters: {
          type: 'object',
          properties: { path: { type: 'string', description: '脚本相对路径' } },
          required: ['path'],
        },
      },
    },
  ];

  function toolsMode() { return localStorage.getItem('jsw.aiToolsMode') === '1'; }

  // 执行一次工具调用，返回给模型的 tool 消息内容（字符串）。
  async function execToolCall(call) {
    const name = call.function && call.function.name;
    let args = {};
    try { args = JSON.parse((call.function && call.function.arguments) || '{}'); } catch (e) {}
    try {
      if (name === 'read_file') {
        const p = String(args.path || '').trim();
        if (!p) return '错误：缺少 path';
        const d = await api(jurl('/api/jsapp/file?path=' + encodeURIComponent(p)));
        if (!d || (d.error && d.content === undefined)) return '读取失败：' + ((d && d.error) || '文件不存在');
        return String(d.content || '');
      }
      if (name === 'write_file') {
        const p = String(args.path || '').trim();
        const content = String(args.content == null ? '' : args.content);
        if (!p) return '错误：缺少 path';
        if (p === 'db.js') return '错误：db.js 是配置，禁止 AI 修改';
        const chk = await checkFile(p, content);
        if (chk && chk.ok === false && chk.error) {
          return '语法错误：第 ' + chk.error.line + ' 行第 ' + chk.error.col + ' 列 ' + chk.error.message + '。请修改后重新 write_file。';
        }
        const put = await putFile(p, content);
        const note = await reloadOpenTab(p);
        let out = (put.existed ? '已覆盖 ' : '已新建 ') + p + '（校验通过' ;
        // 试运行
        const run = await runFile(p);
        if (run && run.status >= 400) out += '，但试运行 HTTP ' + run.status + '：' + String(run.body || '').slice(0, 200);
        else out += '，试运行 HTTP ' + ((run && run.status) || 200);
        out += '）' + (note ? '；' + note : '');
        return out;
      }
      if (name === 'delete_file') {
        const p = String(args.path || '').trim();
        if (!p) return '错误：缺少 path';
        if (!(await confirmDeletes([p]))) return '用户取消了删除 ' + p;
        await deleteFile(p);
        return '已删除 ' + p + '（进回收站）';
      }
      return '未知工具：' + name;
    } catch (e) {
      return '工具执行失败：' + e.message;
    }
  }

  /* ---- 流式对话：SSE 边收边渲染 ----
     后端把上游 chunk 削平成 {"delta"} / {"done"} / {"error"} 三种事件。
     用原生 fetch + reader 读，onDelta 每段增量回给调用方去刷新气泡。
     返回完整回复文本；上游报错抛异常（交给 send 的 catch）。 */
  // tools 传了就带 tools 字段；返回 {reply, toolCalls}（toolCalls 来自 done 事件）。
  async function chatStream(system, messages, onDelta, signal, tools) {
    const body = { system: system, messages: messages, stream: true };
    if (tools && tools.length) body.tools = tools;
    const res = await fetch('/api/ai/chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      signal: signal,
    });
    // 未配置/参数错等非 200：后端此时回的是普通 JSON，不是 SSE
    if (!res.ok) {
      let msg = 'HTTP ' + res.status;
      try {
        const j = await res.json();
        if (j && j.error) msg = j.error;
      } catch (e) {}
      throw new Error(msg);
    }
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    let buf = '', full = '';
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      buf += decoder.decode(value, { stream: true });
      // SSE 以空行分隔事件；逐条取出 `data:` 后的 JSON
      let idx;
      while ((idx = buf.indexOf('\n\n')) >= 0) {
        const rawEvent = buf.slice(0, idx);
        buf = buf.slice(idx + 2);
        const line = rawEvent.split('\n').find(l => l.startsWith('data:'));
        if (!line) continue;
        const payload = line.slice(5).trim();
        let ev;
        try { ev = JSON.parse(payload); } catch (e) { continue; }
        if (ev.error) throw new Error(ev.error);
        if (ev.delta) { full += ev.delta; onDelta(full); }
        if (ev.done) return { reply: full, toolCalls: ev.tool_calls || [] };
      }
    }
    return { reply: full, toolCalls: [] };
  }

  /* ---- 行级 diff（给结果卡展示，不阻塞）----
     朴素 LCS，两段都不大（脚本级）。超过阈值就只报行数，别把 DOM 撑爆。 */
  function diffLines(oldText, newText) {
    const a = oldText.replace(/\n$/, '').split('\n');
    const b = newText.replace(/\n$/, '').split('\n');
    const CAP = 400; // 任一侧超 400 行就退化为摘要，避免 O(n*m) 和巨型 DOM
    if (a.length > CAP || b.length > CAP) {
      return [{ type: 'summary', text: '原 ' + a.length + ' 行 → 新 ' + b.length + ' 行（太长，省略逐行对比）' }];
    }
    const n = a.length, m = b.length;
    // dp[i][j] = a[i:] 与 b[j:] 的 LCS 长度
    const dp = Array.from({ length: n + 1 }, () => new Int32Array(m + 1));
    for (let i = n - 1; i >= 0; i--) {
      for (let j = m - 1; j >= 0; j--) {
        dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
      }
    }
    const out = [];
    let i = 0, j = 0;
    while (i < n && j < m) {
      if (a[i] === b[j]) { out.push({ type: 'ctx', text: a[i] }); i++; j++; }
      else if (dp[i + 1][j] >= dp[i][j + 1]) { out.push({ type: 'del', text: a[i] }); i++; }
      else { out.push({ type: 'add', text: b[j] }); j++; }
    }
    while (i < n) { out.push({ type: 'del', text: a[i++] }); }
    while (j < m) { out.push({ type: 'add', text: b[j++] }); }
    return out;
  }

  // 写入前确认开关（默认关）。开了就在每个文件落盘前弹一次 diff 确认。
  function confirmWrite() { return localStorage.getItem('jsw.aiConfirmWrite') === '1'; }

  // 弹一个简单的 confirm 让用户看 diff 后决定。旧内容现场拉（新建文件则说明是新建）。
  async function confirmWriteDiff(path, content) {
    let old = '', exists = false;
    try {
      const cur = await api(jurl('/api/jsapp/file?path=' + encodeURIComponent(path)));
      if (cur && cur.content !== undefined && !cur.error) { old = cur.content; exists = true; }
    } catch (e) { /* 不存在当新建 */ }
    let head = exists ? ('覆盖已有文件 ' + path + '？') : ('新建文件 ' + path + '？');
    let body = '';
    if (exists) {
      const dl = diffLines(old, content);
      const adds = dl.filter(d => d.type === 'add').length;
      const dels = dl.filter(d => d.type === 'del').length;
      const shown = dl.filter(d => d.type !== 'ctx').slice(0, 30)
        .map(d => (d.type === 'add' ? '+ ' : '- ') + d.text).join('\n');
      body = '\n改动 +' + adds + ' / -' + dels + '\n\n' + shown
        + (dl.filter(d => d.type !== 'ctx').length > 30 ? '\n…' : '');
    }
    return window.confirm(head + body);
  }

  function delLimit() {
    const n = Number(localStorage.getItem(DEL_LIMIT_KEY));
    return Number.isFinite(n) && n > 0 ? Math.floor(n) : 50;
  }

  async function confirmDeletes(paths) {
    if (!paths.length) return true;
    const limit = delLimit();
    if (deleteCount + paths.length <= limit) {
      deleteCount += paths.length;
      return true;
    }
    // 超阈值：列出清单，用户确认才继续
    const list = paths.map((p, i) => (i + 1) + '. ' + p).join('\n');
    const ok = window.confirm(
      'AI 这个回合要删除 ' + paths.length + ' 个文件（本回合已删 ' + deleteCount
      + ' 个，阈值 ' + limit + '）：\n\n' + list
      + '\n\n确认继续？删除会先进回收站，仍可恢复。');
    if (ok) deleteCount += paths.length;
    return ok;
  }

  async function deleteFile(path) {
    const d = await api(jurl('/api/jsapp/delete'), { path: path });
    if (d && d.error) throw new Error(d.error);
    return d;
  }

  /* ---- 执行一轮：把 AI 回复里的文件块落地 ----
     返回 {errs:[...]}：需要回灌的错误（校验/运行），交给上层决定重试。 */
  async function landReply(reply) {
    const blocks = parseBlocks(reply);
    const lines = [];
    const errs = [];
    const fixed = []; // 本轮已通过校验并写入的（回灌时要重发给 AI 的修正文件）

    // 1) 删除块（先确认护栏）
    if (blocks.dels.length) {
      if (await confirmDeletes(blocks.dels)) {
        for (const p of blocks.dels) {
          try { await deleteFile(p); lines.push({ text: '已删除 ' + p + '（进回收站）' }); }
          catch (e) { lines.push({ text: '删除 ' + p + ' 失败：' + e.message, bad: true }); }
        }
      } else {
        lines.push({ text: '已取消删除 ' + blocks.dels.length + ' 个文件', bad: true });
      }
    }

    // 2) 文件块：校验 → 写入 → 试运行
    for (const f of blocks.files) {
      if (f.path === 'db.js') {
        lines.push({ text: '跳过 ' + f.path + '（配置禁止 AI 修改）', bad: true });
        continue;
      }
      let chk;
      try { chk = await checkFile(f.path, f.content); }
      catch (e) { lines.push({ text: f.path + ' 校验请求失败：' + e.message, bad: true }); continue; }
      if (chk && chk.ok === false && chk.error) {
        lines.push({ text: f.path + ' 第 ' + chk.error.line + ' 行有语法错误，已让 AI 修正', bad: true });
        errs.push({ kind: 'check', path: f.path, error: chk.error });
        continue;
      }
      // 写入前确认（默认关）：开了就在每个文件落盘前弹 diff 让用户点确认。
      if (confirmWrite()) {
        const ok = await confirmWriteDiff(f.path, f.content);
        if (!ok) { lines.push({ text: '已跳过 ' + f.path + '（你取消了写入）', bad: true }); continue; }
      }
      let put;
      try { put = await putFile(f.path, f.content); }
      catch (e) { lines.push({ text: '写入 ' + f.path + ' 失败：' + e.message, bad: true }); continue; }
      // 覆盖已有文件时，结果卡里给一段 diff 展示（只展示、不阻塞；新建文件无需对比）
      if (put.existed) {
        lines.push({ text: '已覆盖 ' + f.path + '（对比见下）' });
        const dl = diffLines(put.oldContent || '', f.content);
        const adds = dl.filter(d => d.type === 'add').length;
        const dels = dl.filter(d => d.type === 'del').length;
        lines.push({ text: '  改动 +' + adds + ' / -' + dels, head: true });
        let shown = 0;
        for (const d of dl) {
          if (d.type === 'ctx') continue; // 只列变动行，上下文省掉，避免噪音
          lines.push({ text: (d.type === 'add' ? '+ ' : d.type === 'del' ? '- ' : '  ') + d.text, diff: d.type });
          if (++shown >= 120) { lines.push({ text: '  …（更多改动省略）' }); break; }
        }
      } else {
        lines.push({ text: '已新建 ' + f.path });
      }
      fixed.push(f);
      // 若这个文件正开在编辑器里，把新内容灌进去（防旧内容再保存覆盖新版）
      const note = await reloadOpenTab(f.path);
      if (note) lines.push({ text: note, bad: true });

      // 试运行：HTTP >= 400 视为需要修，回灌给 AI
      let run;
      try { run = await runFile(f.path); }
      catch (e) { lines.push({ text: f.path + ' 试运行请求失败：' + e.message, bad: true }); continue; }
      if (run && run.error) {
        lines.push({ text: f.path + ' 试运行失败：' + run.error, bad: true });
        errs.push({ kind: 'runError', path: f.path, error: run });
      } else if (run && run.status >= 400) {
        lines.push({ text: f.path + ' 试运行 HTTP ' + run.status + '，已让 AI 修正', bad: true });
        errs.push({ kind: 'run', path: f.path, error: run });
      } else {
        const ms = typeof run.ms === 'number' ? ' · ' + Math.round(run.ms) + 'ms' : '';
        lines.push({ text: '试运行 ' + f.path + ' → HTTP ' + (run && run.status || 200) + ms });
      }
    }

    // 3) 刷文件树：写入可能新增了文件，让左侧树立刻可见
    if (blocks.files.length || blocks.dels.length) {
      try { if (typeof jswRefresh === 'function') await jswRefresh(false); } catch (e) {}
    }
    // 4) 多文件事务性提示：部分失败时明确告诉用户"哪些已经落盘了"，避免以为整体失败
    const attempted = blocks.files.filter(f => f.path !== 'db.js');
    if (attempted.length > 1 && errs.length > 0 && fixed.length > 0) {
      lines.push({
        text: '注意：本次 ' + attempted.length + ' 个文件中已成功写入/覆盖 '
          + fixed.length + ' 个（' + fixed.map(f => f.path).join('、')
          + '），其余有问题的见上。已写入的不含回滚 —— 需要还原可到回收站或编辑器撤销。',
        bad: true,
      });
    }
    if (lines.length) addResultCard(lines, errs.length === 0);
    return { errs: errs, blocks: blocks };
  }

  let aborted = false; // 本轮是否被「停止」中断

  function setBusy(on) {
    busy = on;
    sendBtn.disabled = on;
    input.disabled = on;
    if (stopBtn) stopBtn.classList.toggle('hidden', !on);
    if (retryBtn) retryBtn.disabled = on;
  }

  /* ---- 发送：一次需求可能经历多轮回灌 ---- */
  async function send() {
    if (busy) return;
    const text = input.value.trim();
    if (!text) return;
    setBusy(true);
    deleteCount = 0; // 新回合，删除预算归零
    aborted = false;
    addMessage('user', text);
    input.value = '';
    history.push({ role: 'user', content: text });
    trimHistory();
    saveHistory();

    try {
      const [prompt, schema] = await Promise.all([loadContract(), buildSchemaText()]);
      const system = prompt + '\n\n--- 当前数据库表结构 ---\n' + schema;
      // 上下文压缩：超阈值先把老轮次摘要掉（每回合开头压一次，回灌轮次沿用压缩结果）
      history = await compressHistory(history);
      trimHistory();
      saveHistory();
      const useTools = toolsMode();
      const tools = useTools ? TOOL_DEFS : null;
      const maxRounds = useTools ? MAX_TOOL_ROUNDS : MAX_FIX_ROUNDS;

      for (let round = 0; round <= maxRounds; round++) {
        const stream = startStreamBubble();
        let res = { reply: '', toolCalls: [] };
        stopCtl = new AbortController();
        const t0 = (window.performance && performance.now) ? performance.now() : Date.now();
        try {
          res = await chatStream(system, history.slice(), t => stream.update(t), stopCtl.signal, tools);
        } catch (e) {
          if (e && (e.name === 'AbortError' || /aborted|abort/i.test(e.message || ''))) {
            stream.finish('（已停止生成）');
            addMessage('assistant', '已停止。需要的话点「重试」重新发送上一条需求。', true);
            return;
          }
          stream.finish('请求失败：' + e.message);
          if (/未配置|配置|HTTP 501/.test(e.message)) refreshState();
          return;
        } finally {
          stopCtl = null;
        }
        let reply = res.reply || '';
        const toolCalls = res.toolCalls || [];
        stream.finish(reply || (toolCalls.length ? '（模型要调用工具）' : '（模型没有返回内容）'));
        const dt = ((window.performance && performance.now) ? performance.now() : Date.now()) - t0;
        addMessage('assistant', '用时 ' + (dt / 1000).toFixed(1) + 's · 回复约 ' + reply.length + ' 字符', true);

        // ---- tools 模式：模型返回的是工具调用，执行后把结果回灌，再让它继续 ----
        if (useTools && toolCalls.length) {
          const asstMsg = { role: 'assistant', content: reply, tool_calls: toolCalls };
          history.push(asstMsg);
          const lines = [];
          for (const call of toolCalls) {
            const nm = (call.function && call.function.name) || '?';
            const out = await execToolCall(call);
            lines.push({ text: '工具 ' + nm + ' → ' + out.split('\n')[0].slice(0, 100) });
            history.push({ role: 'tool', tool_call_id: call.id, name: nm, content: out });
          }
          trimHistory();
          saveHistory();
          // 刷新文件树（write/delete 可能改了文件）
          try { if (typeof jswRefresh === 'function') await jswRefresh(false); } catch (e) {}
          addResultCard(lines, true);
          if (round >= maxRounds) {
            addMessage('assistant', '工具调用轮数已达上限（' + maxRounds + '），停止。请检查结果。', true);
            return;
          }
          continue; // 回到流式，让模型看到工具结果后继续
        }

        // ---- 文本协议（默认）：解析回复里的 js:/del: 代码块落地 ----
        reply = reply || '（模型没有返回内容）';
        history.push({ role: 'assistant', content: reply });
        trimHistory();
        saveHistory();

        const out = await landReply(reply);
        if (!out.errs.length) return; // 全部通过
        if (round >= MAX_FIX_ROUNDS) {
          addMessage('assistant', '已修正 ' + MAX_FIX_ROUNDS + ' 轮仍有错误，停止自动重试。请手动检查上面列出的问题。', true);
          return;
        }
        const first = out.errs[0];
        const fb = first.kind === 'check' ? feedbackFromCheck(first.path, first.error)
          : feedbackFromRun(first.path, first.error);
        addMessage('assistant', '校验/试运行未通过，正在让 AI 修正（第 ' + (round + 1) + '/' + MAX_FIX_ROUNDS + ' 轮）…', true);
        history.push({ role: 'user', content: fb });
        trimHistory();
        saveHistory();
      }
    } catch (e) {
      addMessage('assistant', '请求失败：' + e.message, true);
    } finally {
      stopCtl = null;
      setBusy(false);
      try { input.focus(); } catch (e) {}
    }
  }

  sendBtn.addEventListener('click', send);
  if (stopBtn) stopBtn.addEventListener('click', () => {
    if (stopCtl) { try { stopCtl.abort(); } catch (e) {} }
  });
  // 第 7 项：重试 —— 去掉最后一条 assistant（失败/中断的回复），重发最后一条 user
  if (retryBtn) retryBtn.addEventListener('click', () => {
    if (busy) return;
    // 找最后一条 user
    let lastUser = null;
    for (let i = history.length - 1; i >= 0; i--) { if (history[i].role === 'user') { lastUser = history[i]; break; } }
    if (!lastUser) { toast('没有可重试的需求'); return; }
    // 砍掉它之后的所有内容（含失败的 assistant 与回灌），把它放回输入框重发
    const idx = history.lastIndexOf(lastUser);
    history = history.slice(0, idx);
    saveHistory();
    input.value = lastUser.content;
    send();
  });
  // 编辑上一条：把最后一条 user 放回输入框（不立即发），便于改一改再发
  clearBtn.addEventListener('click', () => {
    if (busy) return;
    history = [];
    deleteCount = 0;
    saveHistory();
    showEmpty();
  });
  input.addEventListener('keydown', ev => {
    if (ev.key === 'Enter' && !ev.shiftKey) { ev.preventDefault(); send(); }
  });

  window.addEventListener('jsw:workspace-open', refreshState);
  document.addEventListener('click', ev => {
    if (ev.target === toggleBtn && isOpen()) refreshState();
  });

  // 启动：恢复本站点历史并渲染出来；没有就显示空态
  loadHistory();
  if (history.length) {
    for (const m of history) {
      if (m.role === 'user') addMessage('user', m.content);
      else addMessage('assistant', m.content);
    }
    addMessage('assistant', '（以上是上次的对话，已恢复；可直接接着问）', true);
  } else {
    showEmpty();
  }
  refreshState();
  window.aiPanel = { setOpen, isOpen, refreshState, parseBlocks, feedbackFromCheck,
    getHistory: () => history.slice(), getDeleteCount: () => deleteCount,
    getContract: () => contract }; // 供 ui_check / 手动调试
})();

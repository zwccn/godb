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
  const toggleBtn = $('btnJswAI');
  const closeBtn = $('btnJswAIClose');
  const stateEl = $('jswAIState');
  const cfgHint = $('jswAIConfigHint');
  if (!bar || !msgsBox || !input || !sendBtn) return; // 面板没在页面上（老 HTML），安静退出

  const OPEN_KEY = 'jsw.aiOpen';
  const DEL_LIMIT_KEY = 'jsw.aiDelLimit'; // 删除护栏阈值（每回合累计），默认 50
  const MAX_FIX_ROUNDS = 3;               // 校验/运行错误回灌上限
  const AKEY_OPEN = '1', AKEY_CLOSED = '0';
  let history = [];      // [{role:'user'|'assistant', content}]
  let contract = '';     // 能力契约文本（/ai-prompt.md），首次发送时加载
  let busy = false;
  let deleteCount = 0;   // 本回合累计删除数（用户发新消息时归零）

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
  async function loadContract() {
    if (contract) return contract;
    const res = await fetch('/ai-prompt.md', { cache: 'no-store' });
    if (!res.ok) throw new Error('读不到能力契约文件（/ai-prompt.md）');
    contract = await res.text();
    return contract;
  }

  async function buildSchemaText() {
    try {
      const d = await api('/api/schema');
      const tables = (d && d.tables) || [];
      if (!tables.length) return '（当前库没有表）';
      return tables.map(t => {
        const cols = (t.columns || []).map(c =>
          c.name + ' ' + c.type + (c.primaryKey ? ' PK' : '') + (c.notNull ? ' NOT NULL' : ''));
        return t.name + '(' + cols.join(', ') + ')';
      }).join('\n');
    } catch (e) {
      return '（读取表结构失败：' + e.message + '）';
    }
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

  async function checkFile(path, content) {
    const d = await api(jurl('/api/jsapp/check'), { path: path, content: content });
    if (d && d.error && !('ok' in d)) throw new Error(d.error);
    return d; // {ok:true} | {ok:false, error:{line,col,message}}
  }

  async function runFile(path) {
    // method GET：AI 生成的接口先做只读冒烟；写操作让用户在输出面板自己点运行。
    // 注意 run 的站点是从 JSON body 的 site 读的（其它接口走 ?site=），必须带上。
    let site = '';
    try { site = (typeof jswSite !== 'undefined' && jswSite) ? jswSite : ''; } catch (e) {}
    return await api(jurl('/api/jsapp/run'), { path: path, method: 'GET', site: site });
  }

  /* ---- 流式对话：SSE 边收边渲染 ----
     后端把上游 chunk 削平成 {"delta"} / {"done"} / {"error"} 三种事件。
     用原生 fetch + reader 读，onDelta 每段增量回给调用方去刷新气泡。
     返回完整回复文本；上游报错抛异常（交给 send 的 catch）。 */
  async function chatStream(system, messages, onDelta) {
    const res = await fetch('/api/ai/chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ system: system, messages: messages, stream: true }),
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
        if (ev.done) return full;
      }
    }
    return full;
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
    if (lines.length) addResultCard(lines, errs.length === 0);
    return { errs: errs, blocks: blocks };
  }

  /* ---- 发送：一次需求可能经历多轮回灌 ---- */
  async function send() {
    if (busy) return;
    const text = input.value.trim();
    if (!text) return;
    busy = true;
    sendBtn.disabled = true;
    input.disabled = true;
    deleteCount = 0; // 新回合，删除预算归零
    addMessage('user', text);
    input.value = '';
    history.push({ role: 'user', content: text });

    try {
      const [prompt, schema] = await Promise.all([loadContract(), buildSchemaText()]);
      const system = prompt + '\n\n--- 当前数据库表结构 ---\n' + schema;
      for (let round = 0; round <= MAX_FIX_ROUNDS; round++) {
        const stream = startStreamBubble();
        let reply = '';
        try {
          reply = await chatStream(system, history.slice(), t => stream.update(t));
        } catch (e) {
          stream.finish('请求失败：' + e.message);
          if (/未配置|配置|HTTP 501/.test(e.message)) refreshState();
          return;
        }
        reply = reply || '（模型没有返回内容）';
        stream.finish(reply);
        history.push({ role: 'assistant', content: reply });

        const out = await landReply(reply);
        if (!out.errs.length) return; // 全部通过
        if (round >= MAX_FIX_ROUNDS) {
          addMessage('assistant', '已修正 ' + MAX_FIX_ROUNDS + ' 轮仍有错误，停止自动重试。请手动检查上面列出的问题。', true);
          return;
        }
        // 回灌：只反馈第一条错误，避免多错互相干扰；带上历史让 AI 知道上下文
        const first = out.errs[0];
        const fb = first.kind === 'check' ? feedbackFromCheck(first.path, first.error)
          : first.kind === 'run' ? feedbackFromRun(first.path, first.error)
          : feedbackFromRun(first.path, first.error);
        addMessage('assistant', '校验/试运行未通过，正在让 AI 修正（第 ' + (round + 1) + '/' + MAX_FIX_ROUNDS + ' 轮）…', true);
        history.push({ role: 'user', content: fb });
      }
    } catch (e) {
      addMessage('assistant', '请求失败：' + e.message, true);
    } finally {
      busy = false;
      sendBtn.disabled = false;
      input.disabled = false;
      try { input.focus(); } catch (e) {}
    }
  }

  sendBtn.addEventListener('click', send);
  clearBtn.addEventListener('click', () => {
    if (busy) return;
    history = [];
    deleteCount = 0;
    showEmpty();
  });
  input.addEventListener('keydown', ev => {
    if (ev.key === 'Enter' && !ev.shiftKey) { ev.preventDefault(); send(); }
  });

  window.addEventListener('jsw:workspace-open', refreshState);
  document.addEventListener('click', ev => {
    if (ev.target === toggleBtn && isOpen()) refreshState();
  });

  showEmpty();
  refreshState();
  window.aiPanel = { setOpen, isOpen, refreshState, parseBlocks, feedbackFromCheck,
    getHistory: () => history.slice(), getDeleteCount: () => deleteCount }; // 供 ui_check / 手动调试
})();

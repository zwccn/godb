/* ================= AI 助手面板（gojs 工作区右侧栏）=================
   输入一句话 → 组装 system(能力契约 + 表结构) → POST /api/ai/chat →
   解析回复里的文件块 → check 校验 → 写入文件 → run 试运行 → 结果回灌。

   依赖 app.js 已定义的全局：el / api / toast；jsapp.js 的 jsaUrl / jswSite /
   jswRefresh（本文件在其后加载）。对话历史按站点持久化在 localStorage（图片不存），
   切站点会写回旧 key 再载新 key（见 switchSiteHistory）；同站点刷新能接着聊。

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
  const imageBtn = $('btnJswAIImage');
  const imageInput = $('jswAIImageInput');
  const imageBar = $('jswAIImageBar');
  let pendingImages = []; // [{dataUrl, name}] 当前待发送的图片（内存，不持久化）
  let taskAnchor = null;  // 本轮任务的原始需求消息（历史裁剪时钉住，别把目标丢了）
  const taskBar = $('jswAITaskBar');
  let taskBarTimer = null;   // 进行中每秒刷新"用时"
  let taskBarInfo = null;    // {step, max, cur, t0}
  const toggleBtn = $('btnJswAI');
  const closeBtn = $('btnJswAIClose');
  const stateEl = $('jswAIState');
  const cfgHint = $('jswAIConfigHint');
  if (!bar || !msgsBox || !input || !sendBtn) return; // 面板没在页面上（老 HTML），安静退出

  const OPEN_KEY = 'jsw.aiOpen';
  const DEL_LIMIT_KEY = 'jsw.aiDelLimit'; // 删除护栏阈值（每回合累计），默认 50
  const PRICE_IN_KEY = 'jsw.aiPriceIn';   // 输入单价（元/百万 tokens），本机偏好，留空不估金额
  const PRICE_OUT_KEY = 'jsw.aiPriceOut'; // 输出单价（元/百万 tokens）
  const MAX_FIX_ROUNDS = 3;               // 校验/运行错误回灌上限
  const MAX_HISTORY_MSGS = 24;            // 对话历史上限（条）；超了丢最旧的，防撑爆上下文
  const MAX_TOOL_ROUNDS = 8;              // tools 模式工具调用循环上限（读/写/删可能多轮）
  const MAX_TASK_STEPS = 20;              // 任务模式步数上限：不要求走满，AI 按复杂度自己停（done）
  const AKEY_OPEN = '1', AKEY_CLOSED = '0';
  let history = [];      // [{role:'user'|'assistant', content}]
  let contract = '';     // 能力契约文本（优先 /api/ai/prompt，回退 /ai-prompt.md）
  let busy = false;
  let deleteCount = 0;   // 本回合累计删除数（用户发新消息时归零）
  let stopCtl = null;    // 当前流式的 AbortController（点「停止」时 abort）
  let toolCtl = null;    // 整轮工具执行的 AbortController（工具阶段点「停止」也要能掐断）
  let toolRepeat = new Map(); // 工具签名 → 连续调用次数（原地打转检测，跨轮次累积）

  // 对话历史按站点隔离持久化：切站点/刷新能接着看，不同站点互不串。
  // 关键：记录 history 当前属于哪个站点（historySite），不要每次 save 都读 jswSite ——
  // 切站点时 jswSite 先变、loadHistory 后跑，中间若有 saveHistory 会把 A 的历史写进 B 的 key。
  let historySite = '';
  function currentSite() {
    try { return (typeof jswSite !== 'undefined' && jswSite) ? jswSite : ''; } catch (e) { return ''; }
  }
  function histKey(site) {
    return 'jsw.aiHistory:' + (site || 'default');
  }
  function loadHistory() {
    historySite = currentSite();
    try {
      const s = localStorage.getItem(histKey(historySite));
      const arr = s ? JSON.parse(s) : [];
      // 兼容旧数据：以前把 tool / tool_calls 原样存了下来，刷新后发给后端会 400。
      history = Array.isArray(arr) ? sanitizeForAPI(arr) : [];
    } catch (e) { history = []; }
  }
  // 切站点：先把当前内存历史写回「它真正属于的」key，再载新站点的历史。
  function switchSiteHistory() {
    const now = currentSite();
    if (now === historySite) return false; // 同站点事件（如刷新状态），不动历史
    try {
      const slim = sanitizeForAPI(history).map(m => ({ role: m.role, content: contentToText(m.content) }));
      localStorage.setItem(histKey(historySite), JSON.stringify(slim));
    } catch (e) {}
    loadHistory();
    // 站点级会话状态一并重置：摘要、任务锚点、任务进度、删除预算都不跨站点。
    lastSummary = '';
    taskAnchor = null;
    taskState = null;
    deleteCount = 0;
    rerenderMessages();
    return true;
  }
  function saveHistory() {
    try {
      // 图片 base64 太大不进 localStorage：只存文本（图片仅本次会话内存里有）。
      // 同时把 tool / tool_calls 降级，别让"半成品对话"进持久化（见 sanitizeForAPI）。
      const slim = sanitizeForAPI(history).map(m => ({ role: m.role, content: contentToText(m.content) }));
      // 写到 history 归属的站点 key，而不是此刻的 jswSite（切站点瞬间可能不一致）。
      const target = historySite || currentSite();
      const str = JSON.stringify(slim);
      // 字节预算：localStorage 通常 5MB，历史最多给 2MB；超了丢最旧的消息再存。
      if (str.length > 2 * 1024 * 1024 && slim.length > 2) {
        let cut = slim.slice(-Math.max(2, Math.floor(slim.length / 2)));
        localStorage.setItem(histKey(target), JSON.stringify(cut));
        history = history.slice(history.length - cut.length);
        toast('对话历史较大，已丢弃较旧部分以节省本地空间');
      } else {
        localStorage.setItem(histKey(target), str);
      }
    } catch (e) {
      // QuotaExceeded 等：让用户知道历史没存上，别静默丢。
      try { toast('保存对话历史失败（本地空间不足？），刷新后可能丢失', true); } catch (e2) {}
    }
  }
  // 裁剪：保留最近 N 条，且尽量从 user 消息起头（别让第一条是孤立的 assistant）
  function trimHistory() {
    if (history.length <= MAX_HISTORY_MSGS) return;
    // 任务目标（本轮那条 user）必须永远留在历史里：任务模式每轮压入 assistant+tool，
    // 24 条窗口很快就会把它挤掉 —— 模型忘了要做什么，就会反复瞎试或假装完成。
    const anchor = (taskAnchor && history.indexOf(taskAnchor) >= 0) ? taskAnchor : null;
    const keep = anchor ? MAX_HISTORY_MSGS - 1 : MAX_HISTORY_MSGS;
    let cut = history.slice(history.length - keep);
    // 锚点若已在 cut 里就别再 unshift，否则会给模型重复发同一条 user 消息。
    if (anchor && cut.indexOf(anchor) < 0) cut.unshift(anchor);
    // 没锚点时尽量从 user 起头；但**绝不能删到空**（空数组会被后端 400 拒掉）。
    if (!anchor) {
      const start = cut.findIndex(m => m.role === 'user');
      if (start > 0) cut = cut.slice(start);
    }
    if (cut.length) history = cut;
  }

  /* ---- 上下文压缩（混合策略）----
     历史总字符超阈值时：先把"较老的轮次"交给模型摘要成一段要点，
     只保留最近 KEEP_RECENT 条原文；摘要后若仍超阈值就再硬裁。
     目的：长会话省钱、不撑爆上下文，又不至于突然"失忆"。 */
  const COMPRESS_CHARS = 40000;  // 触发摘要的字符阈值（约 15–25K token，普通会话远达不到）
  const KEEP_RECENT = 6;         // 摘要时保留的最近原文条数
  let lastSummary = '';          // 最近一次摘要文本（持久化用）

  // content 可能是纯文本，也可能是多模态数组（[{type:"text"},{type:"image_url"}]）。
  // 统一取文本，图片用占位 —— 摘要、计数、持久化都只认文本。
  function contentToText(c) {
    if (typeof c === 'string') return c;
    if (Array.isArray(c)) {
      return c.map(p => (p && p.type === 'text') ? p.text
        : (p && p.type === 'image_url') ? '[图片]' : '').join(' ').trim();
    }
    return '';
  }

  /* 发给模型 / 落持久化之前的历史净化。
     tool 消息和 assistant.tool_calls 必须成对才合法：一旦经过刷新（localStorage
     丢字段）、裁剪（trimHistory 按条切）或摘要（compressHistory 按窗口切），就可能
     出现孤立的 tool 消息 —— 后端 ai.go 会回 "tool 消息缺少 tool_call_id" 400。
     注意不能无脑丢光：工具循环里"本轮刚产生的 assistant(tool_calls)+tool 结果"
     必须原样带回给模型，否则上一轮工具白做了。所以按对处理：
       - 一对完整（assistant.tool_calls 的每个 id 都有对应 tool 消息）→ 原样保留；
       - 不成对（缺 tool_call_id / 被裁剪切断）→ assistant 降级成纯文本、tool 丢弃。
     这样刷新恢复、历史裁剪、以及工具循环中途都能安全调用。 */
  // 判断一条消息是不是「截图附带的用户消息」：工具循环里 screenshot 后会在 tool
  // 消息之后插一条 user（文字+图片），它属于同一轮工具结果，配对扫描时要能穿过去。
  function isShotFollowup(m) {
    if (!m || m.role !== 'user' || !Array.isArray(m.content)) return false;
    return m.content.some(p => p && p.type === 'image_url');
  }
  function sanitizeForAPI(list) {
    const out = [];
    const src = list || [];
    for (let i = 0; i < src.length; i++) {
      const m = src[i];
      if (!m || !m.role) continue;
      if (m.role === 'tool') continue; // 没有前置 assistant 的 tool 消息 = 孤立，丢
      if (m.role === 'assistant' && Array.isArray(m.tool_calls) && m.tool_calls.length) {
        const want = new Set(m.tool_calls.map(c => c && c.id).filter(Boolean));
        const tools = [];
        const extras = []; // 夹在 tool 之间的截图 user 消息，配对完整时一并保留
        let j = i + 1;
        while (j < src.length && src[j]) {
          if (src[j].role === 'tool') { tools.push(src[j]); j++; continue; }
          // 只有「截图附带消息」允许穿过配对扫描；其它 user/assistant 都算下一轮，停下。
          if (isShotFollowup(src[j])) { extras.push(src[j]); j++; continue; }
          break;
        }
        const got = new Set(tools.map(t => t && t.tool_call_id).filter(Boolean));
        // want ⊆ got（每个 tool_call 都有回执）且 got ⊆ want（没有幻觉/多余的 id）。
        const complete = want.size > 0
          && Array.from(want).every(id => got.has(id))
          && Array.from(got).every(id => want.has(id));
        if (complete) {
          out.push(m);                              // 完整的一对：原样带回
          for (const t of tools) out.push(t);
          for (const e of extras) out.push(e);      // 截图消息紧跟其后，别弄丢
        } else {
          // 降级：工具对不完整，assistant 变纯文本；tools 和截图消息都丢掉，
          // 避免把孤立 tool（或多于的 id）发给后端触发 400。
          out.push({ role: 'assistant', content: contentToText(m.content) });
        }
        i = j - 1; // 跳过已处理的 tool / 截图消息
        continue;
      }
      out.push({ role: m.role, content: m.content });
    }
    return out;
  }

  // 粗略估算 token：中文约 1 字≈1 token，英文约 4 字符≈1 token。只做数量级提示。
  function estTokens(text) {
    const s = String(text || '');
    const chars = Array.from(s); // 按码点数，别用 s.length（emoji 等增补平面会多算）
    let cjk = 0;
    for (const ch of chars) { const c = ch.codePointAt(0); if (c > 0x2e80) cjk++; }
    const other = chars.length - cjk;
    return Math.round(cjk + other / 4);
  }
  // 金额按本机填的单价估（元/百万 tokens，设置页 AI 段），随模型自己改。
  // 没填就只报 tokens，不再硬编码某家模型的价 —— 换模型后那数字必然是错的。
  function unitPrice(key) {
    const v = Number(localStorage.getItem(key));
    return Number.isFinite(v) && v > 0 ? v : 0;
  }
  // usage 是上游真实用量（{prompt_tokens, completion_tokens}），有就用它；
  // 没有（老接口/不带 usage）才退回文本粗估。金额同理，单价缺一端就只报 tokens。
  function usageLine(inText, outText, usage) {
    let tin, tout, real = false;
    if (usage && Number.isFinite(usage.prompt_tokens) && Number.isFinite(usage.completion_tokens)) {
      tin = usage.prompt_tokens; tout = usage.completion_tokens; real = true;
    } else {
      tin = estTokens(inText); tout = estTokens(outText);
    }
    const base = (real ? '输入 ' + tin + ' / 输出 ' + tout + ' tokens'
      : '输入约 ' + tin + ' / 输出约 ' + tout + ' tokens');
    const pin = unitPrice(PRICE_IN_KEY), pout = unitPrice(PRICE_OUT_KEY);
    if (!pin || !pout) return base + '（未设单价，不估金额）';
    const cost = tin / 1e6 * pin + tout / 1e6 * pout;
    const costStr = cost >= 0.01 ? cost.toFixed(3) : cost.toFixed(4);
    return base + ' · 约 ¥' + costStr + '（按 ¥' + pin + '/' + pout + ' 每百万 tokens' + (real ? '' : ' 估') + '）';
  }

  function histChars(list) {
    let n = 0;
    for (const m of list) n += contentToText(m.content).length;
    return n;
  }

  // 把一批旧消息拼成摘要输入
  function digestOld(oldMsgs) {
    const lines = oldMsgs.map(m => (m.role === 'user' ? '用户：' : 'AI：') + contentToText(m.content));
    return '以下是之前的对话片段，请压缩成不超过 400 字的要点，保留：用户要做什么、已生成/修改了哪些文件、还有哪些没解决。只输出要点，不要客套。\n\n'
      + lines.join('\n\n');
  }

  // 返回压缩后的历史数组（不直接改 history，便于失败时降级）
  async function compressHistory(list) {
    if (histChars(list) <= COMPRESS_CHARS) return list;
    const oldMsgs = list.slice(0, Math.max(0, list.length - KEEP_RECENT));
    const recent = list.slice(Math.max(0, list.length - KEEP_RECENT));
    if (!oldMsgs.length) return list;
    // 任务锚点（本轮原始需求）绝不能被摘要掉：模型忘了目标就会瞎试/假装完成。
    // 若它在被摘要的老消息里，摘要后原样钉回最前；若已在 recent 里则不动，别重复插。
    const anchorKept = taskAnchor && recent.indexOf(taskAnchor) < 0 && oldMsgs.indexOf(taskAnchor) >= 0
      ? taskAnchor : null;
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
    // 锚点被摘要/硬裁挤出去了 → 钉回最前；trimHistory 还会再保护它一次。
    if (anchorKept && merged.indexOf(anchorKept) < 0) merged.unshift(anchorKept);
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
     AI 回复里的 ```js:/html:/css:路径 / ```del:路径 代码块用 <pre><code> 展示，
     带一个「复制」按钮。文本一律 textContent 进 DOM，绝不用 innerHTML。 */
  function renderBubbleText(container, text) {
    const re = /```(js|html|css|del):([^\n`]+)\n([\s\S]*?)```/g;
    let last = 0, m;
    const pushText = s => {
      if (!s) return;
      const code = el('span', '', s);
      code.style.whiteSpace = 'pre-wrap';
      container.appendChild(code);
    };
    while ((m = re.exec(text)) !== null) {
      pushText(text.slice(last, m.index));
      const kind = m[1];
      const label = el('div', '', (kind === 'del' ? '删除 ' : '文件 ') + m[2].trim());
      label.style.cssText = 'font-size:calc(10px * var(--fs));color:var(--text-3);margin-top:6px;';
      container.appendChild(label);
      if (kind !== 'del') {
        const body = m[3].replace(/\n$/, '');
        const pre = document.createElement('pre');
        const code = document.createElement('code');
        code.textContent = body;
        pre.appendChild(code);
        container.appendChild(pre);
        // 复制按钮：用 DOM 构造，点击时把原文写进剪贴板。
        const copy = el('button', 'btn btn-sm', '复制');
        copy.type = 'button';
        copy.style.cssText = 'font-size:calc(10px * var(--fs));margin:2px 0 6px;';
        copy.addEventListener('click', async () => {
          try {
            if (navigator.clipboard && navigator.clipboard.writeText) await navigator.clipboard.writeText(body);
            else {
              const ta = document.createElement('textarea');
              ta.value = body; document.body.appendChild(ta); ta.select();
              document.execCommand('copy'); document.body.removeChild(ta);
            }
            toast('已复制 ' + m[2].trim());
          } catch (e) { toast('复制失败，请手动选中', true); }
        });
        container.appendChild(copy);
      }
      last = re.lastIndex;
    }
    pushText(text.slice(last));
    if (!text) container.appendChild(document.createTextNode('（空回复）'));
  }

  // 元信息行（耗时/token/成本）：不是错误，别用红色 .err 样式，走低调的 meta 样式。
  function addMetaLine(text) {
    const empty = msgsBox.querySelector('.jsw-ai-empty');
    if (empty) empty.remove();
    const wrap = el('div', 'jsw-ai-msg meta');
    const bubble = el('div', 'bubble', text);
    wrap.appendChild(bubble);
    msgsBox.appendChild(wrap);
    msgsBox.scrollTop = msgsBox.scrollHeight;
  }

  function addMessage(role, text, isErr, histMsg) {
    const empty = msgsBox.querySelector('.jsw-ai-empty');
    if (empty) empty.remove();
    const wrap = el('div', 'jsw-ai-msg ' + (isErr ? 'err' : role));
    wrap.appendChild(el('div', 'who', role === 'user' ? '你' : (isErr ? '提示' : 'AI')));
    const bubble = el('div', 'bubble');
    if (role === 'user' || isErr) bubble.textContent = text;
    else renderBubbleText(bubble, text);
    wrap.appendChild(bubble);
    // user 消息带"编辑/删除"（只对真实历史条目加；内部提示/回灌不加）
    if (role === 'user' && histMsg) {
      const ops = el('div', 'jsw-ai-msgops');
      const ed = el('button', '', '编辑');
      ed.title = '把这条放回输入框改一改再发';
      ed.addEventListener('click', () => editHistoryOf(histMsg));
      const del = el('button', '', '删除');
      del.title = '删掉这一条及之后的所有对话';
      del.addEventListener('click', () => deleteHistoryOf(histMsg));
      ops.appendChild(ed); ops.appendChild(del);
      wrap.appendChild(ops);
    }
    msgsBox.appendChild(wrap);
    msgsBox.scrollTop = msgsBox.scrollHeight;
    return wrap;
  }

  // 编辑某条 user：把它之后的内容砍掉，内容放回输入框
  function editHistoryOf(msg) {
    if (busy) return;
    const idx = history.indexOf(msg);
    if (idx < 0 || msg.role !== 'user') return;
    history = history.slice(0, idx);
    saveHistory();
    rerenderMessages();
    input.value = contentToText(msg.content);
    try { input.focus(); } catch (e) {}
  }

  // 删除某条 user 及其之后的所有对话
  function deleteHistoryOf(msg) {
    if (busy) return;
    const idx = history.indexOf(msg);
    if (idx < 0) return;
    if (!window.confirm('删除这条及其之后的全部对话？')) return;
    history = history.slice(0, idx);
    saveHistory();
    rerenderMessages();
  }

  // 按 history 重画消息区（编辑/删除后用）
  function rerenderMessages() {
    msgsBox.innerHTML = '';
    if (!history.length) { showEmpty(); return; }
    for (const m of history) {
      const txt = contentToText(m.content);
      if (m.role === 'user') addMessage('user', txt, false, m);
      else addMessage('assistant', txt);
    }
  }

  /* ---- 贴图（vision）：图片以 data URL 随消息发送 ---- */
  function renderImageBar() {
    if (!imageBar) return;
    imageBar.innerHTML = '';
    if (!pendingImages.length) { imageBar.classList.add('hidden'); return; }
    imageBar.classList.remove('hidden');
    pendingImages.forEach((im, i) => {
      const box = el('div', 'jsw-ai-thumb');
      const img = el('img');
      img.src = im.dataUrl;
      img.alt = im.name || ('图' + (i + 1));
      box.appendChild(img);
      const x = el('button', '', '×');
      x.title = '移除这张图';
      x.addEventListener('click', () => { pendingImages.splice(i, 1); renderImageBar(); });
      box.appendChild(x);
      imageBar.appendChild(box);
    });
  }

  // 读文件为 data URL；限制单张大小，避免把请求撑爆
  function readImage(file) {
    return new Promise((resolve, reject) => {
      if (!/^image\//.test(file.type)) { reject(new Error('不是图片文件')); return; }
      if (file.size > 4 * 1024 * 1024) { reject(new Error('图片太大（上限 4MB）')); return; }
      const fr = new FileReader();
      fr.onload = () => resolve({ dataUrl: String(fr.result), name: file.name });
      fr.onerror = () => reject(new Error('读取图片失败'));
      fr.readAsDataURL(file);
    });
  }

  // 把"文本 + 若干图"组装成 OpenAI 多模态 content；没有图就返回纯文本
  function buildUserContent(text, images) {
    if (!images || !images.length) return text;
    const parts = [];
    if (text) parts.push({ type: 'text', text: text });
    for (const im of images) parts.push({ type: 'image_url', image_url: { url: im.dataUrl } });
    return parts;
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
    // 增量渲染：update 拿到的是累积全文，只追加新增的那段，别每次都把全文重新
    // 赋给 textContent（长回复下 O(n²) 卡顿）。滚动用 rAF 节流，一帧最多滚一次。
    let shownLen = 0;
    let scrollQueued = false;
    const queueScroll = () => {
      if (scrollQueued) return;
      scrollQueued = true;
      requestAnimationFrame(() => { scrollQueued = false; msgsBox.scrollTop = msgsBox.scrollHeight; });
    };
    return {
      update: t => {
        if (t.length > shownLen) {
          live.appendChild(document.createTextNode(t.slice(shownLen)));
          shownLen = t.length;
          queueScroll();
        }
      },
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

  /* ---- 任务状态条：随时可见"在不在干活、做了多少" ---- */
  function taskBarElapsed() {
    if (!taskBarInfo) return 0;
    return Math.round(((window.performance && performance.now) ? performance.now() : Date.now()) - taskBarInfo.t0);
  }

  function renderTaskBar(state) {
    if (!taskBar || !taskBarInfo) return;
    const st = taskState || { files: [], verified: false, tried: 0, shots: 0 };
    const nFiles = Array.from(new Set(st.files)).length;
    const secs = (taskBarElapsed() / 1000).toFixed(taskBarElapsed() > 10000 ? 0 : 1);
    let head = '';
    if (state === 'run') head = '⏳ 进行中';
    else if (state === 'done') head = '✅ 完成';
    else if (state === 'warn') head = '⚠ 未验证';
    else if (state === 'stop') head = '⏹ 已停止';
    else head = '⏳ 进行中';
    const parts = [head];
    if (taskBarInfo.max) parts.push('第 ' + Math.min(taskBarInfo.step, taskBarInfo.max) + '/' + taskBarInfo.max + ' 步');
    if (nFiles) parts.push('已改 ' + nFiles + ' 个文件');
    if (st.tried || st.shots) parts.push('自测 ' + (st.tried + st.shots) + ' 次' + (st.verified ? '（通过）' : ''));
    parts.push('用时 ' + secs + 's');
    taskBar.className = 'jsw-ai-taskbar ' + (state === 'run' ? '' : state);
    taskBar.innerHTML = '<span class="tb-spin"></span><span class="tb-text">' + parts.join(' · ')
      + (taskBarInfo.cur ? ' · <span class="tb-cur">' + escHtml(taskBarInfo.cur) + '</span>' : '') + '</span>';
  }

  function escHtml(s) {
    return String(s == null ? '' : s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
  }

  function startTaskBar(max) {
    if (!taskBar) return;
    taskBarInfo = { step: 0, max: max || 0, cur: '', t0: (window.performance && performance.now) ? performance.now() : Date.now() };
    renderTaskBar('run');
    if (taskBarTimer) clearInterval(taskBarTimer);
    taskBarTimer = setInterval(() => renderTaskBar('run'), 1000); // 每秒走"用时"，让人看出没卡住
  }

  function updateTaskBar(patch) {
    if (!taskBarInfo) return;
    Object.assign(taskBarInfo, patch || {});
    renderTaskBar('run');
  }

  function endTaskBar(state) {
    if (taskBarTimer) { clearInterval(taskBarTimer); taskBarTimer = null; }
    if (!taskBarInfo) return;
    taskBarInfo.cur = '';
    taskBarInfo.ended = true;
    renderTaskBar(state);
  }

  function hideTaskBar() {
    if (taskBarTimer) { clearInterval(taskBarTimer); taskBarTimer = null; }
    taskBarInfo = null;
    if (taskBar) taskBar.classList.add('hidden');
  }

  /* ---- 任务完成收尾：完成卡 + 页面内提示 ----
     判定口径：改过文件就必须有成功的自测（脚本 run_http 断言 / 页面截图）；
     只回答不动文件的任务直接算完成。不通过也不假装成功，标红说明。 */
  function finishTask(doneOut) {
    const summary = String(doneOut || '').replace(/^DONE:/, '').trim() || '已完成';
    const st = taskState || { files: [], verified: false, tried: 0, shots: 0 };
    const uniq = Array.from(new Set(st.files)); // 同一个文件改几次只列一次
    const changed = uniq.length > 0;
    const verified = st.verified;
    const lines = [{ text: '✅ 任务完成', head: true }, { text: summary }];
    if (changed) {
      lines.push({ text: '改动文件（' + uniq.length + '）：' + uniq.join('、') });
      if (verified) {
        const kind = (st.verifyKind === 'visual') ? '截图验收' : '程序断言';
        lines.push({ text: '自测：✓ 已通过 · ' + kind });
      } else if (st.tried > 0) {
        lines.push({ text: '⚠ 未通过自测（试运行 ' + st.tried + ' 次都没达标）', bad: true });
      } else {
        lines.push({ text: '⚠ 改了文件但没跑自测，结果不可信', bad: true });
      }
      if (!verified && st.tried > 0) {
        lines.push({ text: '⚠ 试运行 ' + st.tried + ' 次但没有一次通过断言', bad: true });
      }
    } else {
      lines.push({ text: '（本次未改动文件）' });
      if (!verified && st.tried > 0) {
        lines.push({ text: '⚠ 试运行 ' + st.tried + ' 次但没有一次通过断言', bad: true });
      }
    }
    // 只要动过文件、或跑过自测却没通过，都不算"顺利完成"
    const notOk = !verified && (changed || st.tried > 0 || st.shots > 0);
    addResultCard(lines, !notOk);
    endTaskBar(notOk ? 'warn' : 'done');
    // 页面内提示（不弹系统通知）
    if (changed && !verified) toast('任务结束，但未通过自测', true);
    else toast('任务完成');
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
    const re = /```(js|del|html|css):([^\n`]+)\n([\s\S]*?)```/g;
    const files = [], dels = [];
    let m;
    while ((m = re.exec(text)) !== null) {
      const kind = m[1];
      const path = m[2].trim();
      if (kind === 'del') {
        if (path) dels.push(path);
        continue;
      }
      if (!path) continue;
      // 扩展名必须与块类型一致，避免把 HTML 写进 .js 路径
      const ok = kind === 'js' ? /\.js$/i.test(path)
        : kind === 'html' ? /\.html?$/i.test(path)
        : /\.css$/i.test(path);
      if (!ok) continue;
      files.push({ path: path, content: m[3].replace(/\n$/, ''), kind: kind });
    }
    return { files: files, dels: dels };
  }

  /* ---- 校验错误回灌文案（对齐后端 aiFeedbackFromCheck）---- */
  // 取错误行附近的片段（带行号），只回灌这一小段而不是整份文件 —— 省 token。
  function snippetAround(content, line, span) {
    const lines = String(content || '').split('\n');
    const n = lines.length;
    const L = Math.max(1, Math.min(n, line || 1));
    const s = Math.max(1, L - (span || 4));
    const e = Math.min(n, L + (span || 4));
    const out = [];
    for (let i = s; i <= e; i++) {
      out.push((i === L ? '>> ' : '   ') + i + ' | ' + lines[i - 1]);
    }
    return out.join('\n');
  }

  function feedbackFromCheck(path, e, content) {
    const p = path || '(未指定文件)';
    const snip = content ? ('\n\n出错行附近（>> 标记处，带行号）：\n' + snippetAround(content, e.line, 4)) : '';
    return '你生成的文件 ' + p + ' 在第 ' + (e.line || 1) + ' 行第 ' + (e.col || 1)
      + ' 列有错误：' + (e.message || '语法错误') + '。' + snip
      + '\n\n请只修这一处，然后重发**整份修正后的文件**（用 ```js:' + p + ' 代码块，不要只给片段、不要解释）。';
  }
  function feedbackFromRun(path, res) {
    const p = path || '(未指定文件)';
    return '你生成的文件 ' + p + ' 试运行返回 HTTP ' + (res.status || 0)
      + '，响应：' + String(res.body || '').slice(0, 500)
      + '。请只重发这一个文件的完整修正版代码（用 ```js:' + p + ' 代码块），不要包含解释。';
  }

  /* ---- 写文件：先 GET 探测存在性 → 存在则 PUT(带 If-Match)，不存在则先 new 再 PUT ---- */
  async function putFile(path, content, signal) {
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
      method: 'PUT', headers: headers, body: content, signal: signal,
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

  async function checkFile(path, content, signal) {
    const d = await api(jurl('/api/jsapp/check'), { path: path, content: content }, signal);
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
        description: '把完整内容写入/覆盖某个文件。写脚本（.js，会先语法校验再试运行）或写静态页面（wwwroot/x.html、wwwroot/x.css）都用它。',
        parameters: {
          type: 'object',
          properties: {
            path: { type: 'string', description: '相对站点根的路径，如 api/employees.js 或 wwwroot/index.html（不要带前导斜杠）' },
            content: { type: 'string', description: '完整文件内容（整份，不是片段）' },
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
    {
      type: 'function',
      function: {
        name: 'run_http',
        description: '试运行某个脚本并检查结果。写完脚本必须用它自测；给 expect 时由程序判定通过与否。',
        parameters: {
          type: 'object',
          properties: {
            path: { type: 'string', description: '脚本相对路径，如 api/employees.js' },
            method: { type: 'string', description: 'GET/POST/PUT/DELETE，默认 GET' },
            query: { type: 'string', description: '查询串（不带 ?），如 dept=2&kw=张' },
            body: { type: 'string', description: '请求正文（JSON 或表单串）' },
            expect: {
              type: 'object',
              description: '期望结果，给了就由程序判定：status=期望状态码；bodyHas/bodyNotHas=响应里必须/不得包含的文本',
              properties: {
                status: { type: 'number' },
                bodyHas: { type: 'string' },
                bodyNotHas: { type: 'string' },
              },
            },
          },
          required: ['path'],
        },
      },
    },
    {
      type: 'function',
      function: {
        name: 'screenshot',
        description: '给静态页面截图（服务端渲染真实地址），用来视觉验收写好的页面。只能截 wwwroot 下的 .html。',
        parameters: {
          type: 'object',
          properties: {
            path: { type: 'string', description: '页面相对路径，如 wwwroot/index.html' },
            w: { type: 'number', description: '窗口宽，默认 1280' },
            h: { type: 'number', description: '窗口高，默认 900' },
          },
          required: ['path'],
        },
      },
    },
    {
      type: 'function',
      function: {
        name: 'done',
        description: '任务完成时调用，报告做了什么。改过文件却没自测就调用会被标记为「未验证」。',
        parameters: {
          type: 'object',
          properties: {
            summary: { type: 'string', description: '一句话说明这次做了什么' },
            files: { type: 'array', items: { type: 'string' }, description: '本次涉及的文件路径' },
          },
          required: ['summary'],
        },
      },
    },
  ];

  // 任务模式附加指令：交给模型自己判断深浅，但把"必须自测后才能 done"讲死。
  const TASK_HINT = '\n\n--- 任务模式 ---\n'
    + '你有工具：read_file / write_file / delete_file / run_http / screenshot / done。\n'
    + '1) 先判断任务复杂度：简单的（改一个地方、写一个小接口）直接做，别过度计划。\n'
    + '2) 写/改脚本后，必须用 run_http 自测，并给 expect（status / bodyHas），由程序判定通过与否；'
    + '不通过就修，直到通过。\n'
    + '3) 写/改静态页面后，用 screenshot 看实际效果（若环境没有截图能力，会明确告诉你，按提示降级）。\n'
    + '4) 全部确认无误后，调用 done 报告 summary 与 files。没调 done 不算完成。\n'
    + '5) 改不动或需要用户决定的事，直接说明，不要假装完成。\n';

  function toolsMode() { return localStorage.getItem('jsw.aiToolsMode') === '1'; }

  // 任务模式：默认开（未设置也算开），AI 按复杂度自己决定深浅。
  // 它同时是协议开关：useTools = taskMode() || toolsMode()，任务模式默认开 = 默认工具协议；
  // 只有它和 toolsMode 都关掉才退回文本协议（见 send()）。
  function taskMode() { return localStorage.getItem('jsw.aiTaskMode') !== '0'; }

  // 一次任务的临时状态：改了哪些文件、是否自测通过过。done 时据此判定"完成质量"。
  let taskState = null;
  function resetTaskState() {
    taskState = { files: [], verified: false, verifyKind: '', tried: 0, shots: 0, lastShot: null };
  }

  // 执行一次工具调用，返回给模型的 tool 消息内容（字符串）。
  async function execToolCall(call, signal) {
    const name = call.function && call.function.name;
    let args = {};
    try { args = JSON.parse((call.function && call.function.arguments) || '{}'); } catch (e) {}
    try {
      if (name === 'read_file') {
        const p = String(args.path || '').trim();
        if (!p) return '错误：缺少 path';
        const d = await api(jurl('/api/jsapp/file?path=' + encodeURIComponent(p)), undefined, signal);
        if (!d || (d.error && d.content === undefined)) return '读取失败：' + ((d && d.error) || '文件不存在');
        return String(d.content || '');
      }
      if (name === 'write_file') {
        const p = String(args.path || '').trim();
        const content = String(args.content == null ? '' : args.content);
        if (!p) return '错误：缺少 path';
        if (p === 'db.js') return '错误：db.js 是配置，禁止 AI 修改';
        const isJS = /\.js$/i.test(p);
        if (isJS) {
          const chk = await checkFile(p, content, signal);
          if (chk && chk.ok === false && chk.error) {
            return '语法错误：第 ' + chk.error.line + ' 行第 ' + chk.error.col + ' 列 ' + chk.error.message + '。请修改后重新 write_file。';
          }
        }
        const put = await putFile(p, content, signal);
        const note = await reloadOpenTab(p);
        if (taskState) taskState.files.push(p);
        let out = (put.existed ? '已覆盖 ' : '已新建 ') + p + (isJS ? '（语法校验通过' : '');
        if (!isJS) {
          out += '）';
        } else {
          const run = await runFile(p);
          if (run && run.status >= 400) out += '，但试运行 HTTP ' + run.status + '：' + String(run.body || '').slice(0, 200);
          else out += '，试运行 HTTP ' + ((run && run.status) || 200);
          out += '）';
        }
        out += (note ? '；' + note : '');
        if (/^wwwroot\/.+\.html?$/i.test(p) && typeof jswOpen === 'function') {
          try { await jswOpen(p); out += '；已打开预览'; } catch (e) {}
        }
        return out;
      }
      if (name === 'delete_file') {
        const p = String(args.path || '').trim();
        if (!p) return '错误：缺少 path';
        if (!(await confirmDeletes([p]))) return '用户取消了删除 ' + p;
        await deleteFile(p, signal);
        if (taskState) taskState.files.push(p);
        return '已删除 ' + p + '（进回收站）';
      }
      if (name === 'run_http') {
        const p = String(args.path || '').trim();
        if (!p) return '错误：缺少 path';
        const method = String(args.method || 'GET').toUpperCase();
        let site = '';
        try { site = (typeof jswSite !== 'undefined' && jswSite) ? jswSite : ''; } catch (e) {}
        const run = await api(jurl('/api/jsapp/run'), {
          path: p, method: method, query: String(args.query || ''),
          body: String(args.body || ''), site: site,
        }, signal);
        if (taskState) { taskState.tried++; }
        if (!run || run.error) return '试运行失败：' + ((run && run.error) || '无响应');
        const status = run.status || 0;
        const body = String(run.body || '');
        const exp = args.expect || null;
        if (!exp) {
          return 'HTTP ' + status + '，响应前 400 字：\n' + body.slice(0, 400)
            + '\n（未给 expect，仅返回结果；请据此自行判断是否符合需求）';
        }
        const problems = [];
        let checks = 0; // 真正执行了几条判定 —— 0 条绝不能算通过
        // status 允许多种写法（数字/字符串），统一归一；写了但转不成数字视为无效条件
        const hasStatusKey = exp.status !== undefined && exp.status !== null && String(exp.status).trim() !== '';
        const expStatus = hasStatusKey ? Number(exp.status) : NaN;
        if (hasStatusKey && Number.isFinite(expStatus)) {
          checks++;
          if (status !== expStatus) problems.push('期望 status=' + expStatus + '，实际 ' + status);
        } else if (hasStatusKey) {
          problems.push('expect.status 不是有效数字（收到 ' + JSON.stringify(exp.status) + '）');
          checks++;
        }
        if (exp.bodyHas) {
          checks++;
          if (body.indexOf(exp.bodyHas) < 0) problems.push('响应里缺少「' + exp.bodyHas + '」');
        }
        if (exp.bodyNotHas) {
          checks++;
          if (body.indexOf(exp.bodyNotHas) >= 0) problems.push('响应里不该出现「' + exp.bodyNotHas + '」');
        }
        // 关键闸门：没给任何可判定条件（空对象 / 全是无效字段）→ 明确告知，不算通过
        if (checks === 0) {
          return '⚠ expect 没有任何可判定的条件（需要 status 数字、bodyHas 或 bodyNotHas 之一）。'
            + ' 本次 HTTP ' + status + '，响应前 300 字：' + body.slice(0, 300)
            + '\n请给一个具体断言后重跑 run_http —— 例如 expect:{"status":200,"bodyHas":"ok"}。';
        }
        if (problems.length) {
          return '✗ 自测未通过：' + problems.join('；') + '\n实际响应前 300 字：' + body.slice(0, 300)
            + '\n请修好后重新 run_http。';
        }
        if (taskState) { taskState.verified = true; taskState.verifyKind = 'assert'; }
        return '✓ 自测通过（HTTP ' + status + '，' + checks + ' 条断言全过）';
      }
      if (name === 'screenshot') {
        const p = String(args.path || '').trim();
        if (!p) return '错误：缺少 path';
        const r = await api(jurl('/api/jsapp/shot'), {
          path: p, w: Number(args.w) || 1280, h: Number(args.h) || 900,
        }, signal);
        if (!r) return '截图失败：无响应';
        if (r.ok && r.dataUrl) {
          if (taskState) { taskState.shots++; taskState.lastShot = r.dataUrl; taskState.verified = true; taskState.verifyKind = 'visual'; }
          return '已截图 ' + (r.w || 1280) + 'x' + (r.h || 900) + '（' + (r.ms || 0) + 'ms）。图已附在下一条消息里，请据此判断页面是否符合需求。';
        }
        // 降级说明：把原因和下一步建议都说清楚，AI 好换路子
        if (r.reason === 'no-chrome') {
          return '无法截图：本机未安装 Chrome/Edge。' + (r.hint || '')
            + ' 请改用「读 HTML 源码检查关键元素/文案是否存在」来验收，并在 done 的 summary 里说明"未做视觉验证"。';
        }
        if (r.reason === 'bad-path') return '截图失败：' + (r.error || '只能截 wwwroot 下的 .html');
        if (r.reason === 'busy') return '截图暂时排队已满（同时最多 2 个）。' + (r.hint || '')
          + ' 请稍后重试，或改用读 HTML 源码检查关键元素/文案来验收。';
        return '截图失败：' + (r.error || r.hint || '未知原因') + '（可继续用源码检查降级验收）';
      }
      if (name === 'done') {
        return 'DONE:' + String(args.summary || '已完成');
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
      // SSE 以空行分隔事件：兼容 \n\n 与 \r\n\r\n（代理可能注入 CRLF）。
      let idx, sep = 2;
      while ((idx = buf.indexOf('\n\n')) >= 0 || (idx = buf.indexOf('\r\n\r\n')) >= 0) {
        sep = buf.slice(idx, idx + 2) === '\r\n' ? 4 : 2;
        const rawEvent = buf.slice(0, idx);
        buf = buf.slice(idx + sep);
        // 多行 data: 按规范要用 \n 拼起来（后端目前是单行紧凑 JSON，这里顺手兼容）。
        const lines = rawEvent.split(/\r?\n/).filter(l => l.startsWith('data:'));
        if (!lines.length) continue;
        const payload = lines.map(l => l.slice(5).trim()).join('\n');
        let ev;
        try { ev = JSON.parse(payload); } catch (e) { continue; }
        if (ev.error) throw new Error(ev.error);
        if (ev.delta) { full += ev.delta; onDelta(full); }
        if (ev.done) return { reply: full, toolCalls: ev.tool_calls || [], usage: ev.usage || null };
      }
    }
    buf += decoder.decode(); // flush 残留的多字节字符，别丢最后一个字
    // 能走到这里说明流结束了却没收到 done —— 上游提前断流/被掐。
    // 别把半截文本当成功返回，否则会拿着不完整的脚本去 check/write，用户还以为生成完了。
    // 明确抛错让 send 提示重试。（ev.done 分支已 return，所以这里必然是没 done。）
    throw new Error(full
      ? '连接中断，回复可能不完整（已收到 ' + full.length + ' 字），请点「重试」'
      : '连接中断，模型未返回内容，请点「重试」');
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

  async function deleteFile(path, signal) {
    const d = await api(jurl('/api/jsapp/delete'), { path: path }, signal);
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

    let previewTarget = ''; // 本轮要预览的静态页面（写完所有文件后再打开）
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
      // 只有 .js 走 gojs 语法校验；html/css 不是 JS，拿去解析必报错，直接跳过
      const isJS = /\.js$/i.test(f.path);
      if (isJS) {
        let chk;
        try { chk = await checkFile(f.path, f.content); }
        catch (e) { lines.push({ text: f.path + ' 校验请求失败：' + e.message, bad: true }); continue; }
        if (chk && chk.ok === false && chk.error) {
          lines.push({ text: f.path + ' 第 ' + chk.error.line + ' 行有语法错误，已让 AI 修正', bad: true });
          errs.push({ kind: 'check', path: f.path, error: chk.error, content: f.content });
          continue;
        }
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

      // 静态页面：先记下来，等本轮所有文件都写完后统一预览（否则 css 还没落盘，预览样式缺失）
      if (/^wwwroot\/.+\.html?$/i.test(f.path)) {
        previewTarget = f.path;
      } else if (isJS) {
        // 试运行：只对脚本有意义；HTTP >= 400 视为需要修，回灌给 AI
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
    }

    // 3) 刷文件树：写入可能新增了文件，让左侧树立刻可见
    if (blocks.files.length || blocks.dels.length) {
      try { if (typeof jswRefresh === 'function') await jswRefresh(false); } catch (e) {}
    }
    // 3.5) 统一预览：所有文件（含 css/js）都落盘后再打开 html，样式才齐
    if (previewTarget && typeof jswOpen === 'function') {
      try { await jswOpen(previewTarget); lines.push({ text: '已打开预览 ' + previewTarget }); }
      catch (e) { /* 预览失败不影响落盘 */ }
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
    // 文本协议下也算一次"自测"：.js 都试运行且无错（或只有 html/css 落盘）视为已验证
    if (taskState && fixed.length) {
      taskState.files = taskState.files.concat(fixed.map(f => f.path));
      const jsFailed = errs.some(e => e.kind === 'run' || e.kind === 'runError');
      if (!jsFailed) taskState.verified = true;
    }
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

  /* ---- AI 审查：读当前脚本 → 让模型挑问题（只读，不落地）---- */
  async function reviewScript(path, content) {
    if (busy) return;
    if (!path) { toast('先打开一个脚本'); return; }
    setOpen(true, false);
    setBusy(true);
    const short = '请审查 ' + path;
    const userMsg = { role: 'user', content: short };
    addMessage('user', short, false, userMsg);
    history.push(userMsg);
    trimHistory();
    saveHistory();
    const stream = startStreamBubble();
    stopCtl = new AbortController();
    try {
      const [prompt, schema] = await Promise.all([loadContract(), buildSchemaText()]);
      const system = prompt + '\n\n--- 当前数据库表结构 ---\n' + schema;
      // 发给模型的那条带完整源码；history 里只留短句，免得把整份文件存进历史
      const withSource = { role: 'user', content: short + '\n\n```js:' + path + '\n' + content + '\n```\n\n'
        + '请指出：潜在 bug、边界/异常情况、可简化处、与库表结构不符的地方。给出具体修改建议；不要整份重写。' };
      const msgs = sanitizeForAPI(history.slice(0, -1)).concat([withSource]);
      const res = await chatStream(system, msgs, t => stream.update(t), stopCtl.signal, null);
      const reply = res.reply || '（模型没有返回内容）';
      stream.finish(reply);
      history.push({ role: 'assistant', content: reply });
      trimHistory();
      saveHistory();
      addResultCard([{ text: '审查完成（未修改任何文件）' }], true);
    } catch (e) {
      if (e && (e.name === 'AbortError' || /abort/i.test(e.message || ''))) stream.finish('（已停止）');
      else stream.finish('审查失败：' + e.message);
    } finally {
      stopCtl = null;
      setBusy(false);
    }
  }

  /* ---- 发送：一次需求可能经历多轮回灌 ---- */
  async function send() {
    if (busy) return;
    const text = input.value.trim();
    const imgs = pendingImages.slice();
    if (!text && !imgs.length) return; // 纯图也能发（"照着这个画"）
    setBusy(true);
    deleteCount = 0; // 新回合，删除预算归零
    toolRepeat = new Map(); // 新回合，工具原地打转计数归零
    aborted = false;
    toolCtl = new AbortController(); // 覆盖整轮（含所有工具调用），点「停止」时一并掐断
    // 历史里存多模态 content；图片 base64 很大，持久化时会被剥成占位（见 saveHistory）
    const userMsg = { role: 'user', content: buildUserContent(text, imgs) };
    addMessage('user', text || '（见图片）', false, userMsg);
    input.value = '';
    taskAnchor = userMsg; // 钉住本轮目标
    history.push(userMsg);
    pendingImages = [];
    renderImageBar();
    trimHistory();
    saveHistory();

    try {
      const [prompt, schema] = await Promise.all([loadContract(), buildSchemaText()]);
      let system = prompt + '\n\n--- 当前数据库表结构 ---\n' + schema;
      if (taskMode()) system += TASK_HINT;
      // 上下文压缩：超阈值先把老轮次摘要掉（每回合开头压一次，回灌轮次沿用压缩结果）
      history = await compressHistory(history);
      trimHistory();
      saveHistory();
      const useTask = taskMode();
      const useTools = useTask || toolsMode();
      const tools = useTools ? TOOL_DEFS : null;
      // 任务模式给足步数（不强制走满，AI 调 done 即结束）；只勾工具模式则沿用较短上限
      const maxRounds = useTask ? MAX_TASK_STEPS : (useTools ? MAX_TOOL_ROUNDS : MAX_FIX_ROUNDS);
      resetTaskState();
      startTaskBar(maxRounds + 1);

      for (let round = 0; round <= maxRounds; round++) {
        if (aborted) { // 上一轮工具阶段或加载契约时点了停止，不再发下一轮
          endTaskBar('stop');
          addMessage('assistant', '已停止。点「重试」可继续上次需求。', true);
          return;
        }
        updateTaskBar({ step: round + 1, cur: '等待模型回复' });
        const stream = startStreamBubble();
        let res = { reply: '', toolCalls: [], usage: null };
        stopCtl = new AbortController();
        const t0 = (window.performance && performance.now) ? performance.now() : Date.now();
        try {
          res = await chatStream(system, sanitizeForAPI(history), t => stream.update(t), stopCtl.signal, tools);
        } catch (e) {
          if (e && (e.name === 'AbortError' || /aborted|abort/i.test(e.message || ''))) {
            stream.finish('（已停止生成）');
            endTaskBar('stop');
            addMessage('assistant', '已停止。需要的话点「重试」重新发送上一条需求。', true);
            return;
          }
          stream.finish('请求失败：' + e.message);
          endTaskBar('warn');
          if (/未配置|配置|HTTP 501/.test(e.message)) refreshState();
          return;
        } finally {
          stopCtl = null;
        }
        let reply = res.reply || '';
        const toolCalls = res.toolCalls || [];
        // 调试用：出问题时能看出这一轮到底拿没拿到工具调用（不影响正常流程）
        try {
          window.__aiLastRound = {
            useTools: useTools, nCalls: toolCalls.length, names: toolCalls.map(c => (c.function && c.function.name) || '?'),
            replyLen: (reply || '').length, round: round,
          };
        } catch (e) {}
        stream.finish(reply || (toolCalls.length ? '（模型要调用工具）' : '（模型没有返回内容）'));
        const dt = ((window.performance && performance.now) ? performance.now() : Date.now()) - t0;
        // 输入估算 = system + 已发历史；输出 = 本轮回复
        const inText = system + '\n' + history.map(m => contentToText(m.content)).join('\n');
        addMetaLine('用时 ' + (dt / 1000).toFixed(1) + 's · ' + usageLine(inText, reply, res.usage));

        // ---- tools 模式：模型返回的是工具调用，执行后把结果回灌，再让它继续 ----
        if (useTools && toolCalls.length) {
          const asstMsg = { role: 'assistant', content: reply, tool_calls: toolCalls };
          history.push(asstMsg);
          const lines = [];
          let doneCall = null;
          // 原地打转检测：同一工具 + 同一参数连续重复 ≥3 次就回灌提醒，避免模型反复
          // read_file(同一路径) 把步数烧光。签名跨轮次累积（放 send 级，见 toolRepeat）。
          for (const call of toolCalls) {
            if (aborted) break; // 工具阶段点了停止：不再启动后续工具
            const nm = (call.function && call.function.name) || '?';
            if (nm === 'done') {
              // done 一到就停：同一批里排在 done 后面的工具不再执行（以前会照跑不误）。
              const doneOut = await execToolCall(call, toolCtl && toolCtl.signal);
              doneCall = { out: doneOut, args: call };
              lines.push({ text: '工具 done → ' + doneOut.split('\n')[0].slice(0, 100) });
              history.push({ role: 'tool', tool_call_id: call.id, name: nm, content: doneOut });
              break;
            }
            const sig = nm + '|' + String((call.function && call.function.arguments) || '');
            toolRepeat.set(sig, (toolRepeat.get(sig) || 0) + 1);
            if (toolRepeat.get(sig) >= 3) {
              const hint = '你已连续 ' + toolRepeat.get(sig) + ' 次用完全相同的参数调用 ' + nm
                + '。请在下一条回复里换一种做法，或直接用 done(summary) 说明卡在哪里——不要再用相同参数重试。';
              history.push({ role: 'tool', tool_call_id: call.id, name: nm, content: hint });
              lines.push({ text: '工具 ' + nm + ' → ⚠ 检测到原地打转，已提醒 AI 换思路' });
              toolRepeat.set(sig, 0); // 提醒过就清零，给模型一次改过的机会
              continue;
            }
            updateTaskBar({ cur: '执行 ' + nm });
            const out = await execToolCall(call, toolCtl && toolCtl.signal);
            if (aborted) break; // 工具执行中点了停止：结果不回灌，直接收尾
            lines.push({ text: '工具 ' + nm + ' → ' + out.split('\n')[0].slice(0, 100) });
            history.push({ role: 'tool', tool_call_id: call.id, name: nm, content: out });
            // 截图结果：工具消息只能放文本，图片得另发一条 user 消息才看得到
            if (nm === 'screenshot' && taskState && taskState.lastShot) {
              const shot = taskState.lastShot;
              taskState.lastShot = null;
              history.push({
                role: 'user',
                content: [
                  { type: 'text', text: '这是刚截的页面截图，请对照需求判断是否符合（布局/文案/样式），不符合就说清哪里不对并继续修。' },
                  { type: 'image_url', image_url: { url: shot } },
                ],
              });
            }
          }
          trimHistory();
          saveHistory(); // 已用 sanitizeForAPI 净化：中断留下的半对工具消息不会污染持久化
          if (aborted) {
            endTaskBar('stop');
            if (lines.length) addResultCard(lines, true); // 已执行的工具结果仍给用户看
            addMessage('assistant', '已停止。已完成的工具结果见上方，点「重试」可继续。', true);
            return;
          }
          // 刷新文件树（write/delete 可能改了文件）
          try { if (typeof jswRefresh === 'function') await jswRefresh(false); } catch (e) {}
          addResultCard(lines, true);

          // 任务完成：给完成卡（含"是否自测过"的质量判定），然后收尾
          if (doneCall) {
            finishTask(doneCall.out);
            return;
          }
          if (round >= maxRounds) {
            addMessage('assistant', '已到步数上限（' + maxRounds + '）仍未完成。当前进展见上方记录，可点「重试」继续。', true);
            // 到上限也算一次收尾：如有改动，标出未验证
            if (taskState && taskState.files.length && !taskState.verified) {
              addResultCard([{ text: '⚠ 有文件改动但未通过自测（达到步数上限）', bad: true }], true);
            }
            endTaskBar('warn');
            return;
          }
          continue; // 回到流式，让模型看到工具结果后继续
        }

        // ---- 文本协议（两个协议开关都关时才走）：解析回复里的 js:/del: 代码块落地 ----
        reply = reply || '（模型没有返回内容）';
        history.push({ role: 'assistant', content: reply });
        trimHistory();
        saveHistory();

        const out = await landReply(reply);
        if (!out.errs.length) {
          // 任务模式下补一张统一的完成卡（含自测结论），与工具模式口径一致
          if (useTask) finishTask('DONE:已完成');
          return; // 全部通过
        }
        if (round >= MAX_FIX_ROUNDS) {
          addMessage('assistant', '已修正 ' + MAX_FIX_ROUNDS + ' 轮仍有错误，停止自动重试。请手动检查上面列出的问题。', true);
          endTaskBar('warn');
          return;
        }
        const first = out.errs[0];
        const fb = first.kind === 'check' ? feedbackFromCheck(first.path, first.error, first.content)
          : feedbackFromRun(first.path, first.error);
        // 省 token：把历史里那份"上一版整文件"换成一句占位（错误行片段已在上面的 fb 里），
        // 否则每一轮修正都要把整份旧文件重发一遍。
        for (let i = history.length - 1; i >= 0; i--) {
          const m = history[i];
          if (m.role === 'assistant' && typeof m.content === 'string' && m.content.length > 800) {
            history[i] = { role: 'assistant', content: '（上一版已提交，因校验未过未采用；原文已省略，修正依据见下一条消息的出错片段）' };
            break;
          }
        }
        addMessage('assistant', '校验/试运行未通过，正在让 AI 修正（第 ' + (round + 1) + '/' + MAX_FIX_ROUNDS + ' 轮）…', true);
        history.push({ role: 'user', content: fb });
        trimHistory();
        saveHistory();
      }
    } catch (e) {
      addMessage('assistant', '请求失败：' + e.message, true);
    } finally {
      stopCtl = null;
      toolCtl = null;
      // 没走到完成/停止分支（如请求失败、中途异常）也要给状态条一个终态，别一直转圈
      if (taskBarInfo && !taskBarInfo.ended) endTaskBar('warn');
      taskAnchor = null;
      setBusy(false);
      try { input.focus(); } catch (e) {}
    }
  }

  sendBtn.addEventListener('click', send);
  if (imageBtn && imageInput) {
    imageBtn.addEventListener('click', () => { if (!busy) imageInput.click(); });
    imageInput.addEventListener('change', async () => {
      const files = Array.from(imageInput.files || []);
      for (const f of files) {
        try {
          const im = await readImage(f);
          if (pendingImages.length >= 4) { toast('最多 4 张图'); break; }
          pendingImages.push(im);
        } catch (e) { toast(e.message, true); }
      }
      imageInput.value = '';
      renderImageBar();
    });
    // 粘贴图片（截图直接 Ctrl+V）
    input.addEventListener('paste', async (ev) => {
      const items = (ev.clipboardData && ev.clipboardData.items) || [];
      let handled = false;
      for (const it of items) {
        if (it.type && it.type.indexOf('image/') === 0) {
          const f = it.getAsFile();
          if (f) {
            try {
              const im = await readImage(f);
              if (pendingImages.length < 4) { pendingImages.push(im); renderImageBar(); }
              handled = true;
            } catch (e) { toast(e.message, true); }
          }
        }
      }
      if (handled) ev.preventDefault();
    });
  }
  if (stopBtn) stopBtn.addEventListener('click', () => {
    // aborted 贯穿整轮：工具执行阶段 stopCtl 是 null，光 abort 它没用。
    // 置标志让工具循环停下，再掐断当前流式请求与工具阶段的所有 HTTP（截图/run_http）。
    aborted = true;
    if (stopCtl) { try { stopCtl.abort(); } catch (e) {} }
    if (toolCtl) { try { toolCtl.abort(); } catch (e) {} }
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
    hideTaskBar();
    input.value = contentToText(lastUser.content);
    // 图片不能从历史还原（持久化只存文本）：明确告知，别让用户以为重试还带着图。
    if (Array.isArray(lastUser.content) && lastUser.content.some(p => p && p.type === 'image_url')) {
      toast('这条消息原有的图片不会随重试带回，请重新贴图', true);
    }
    send();
  });
  // 编辑上一条：把最后一条 user 放回输入框（不立即发），便于改一改再发
  clearBtn.addEventListener('click', () => {
    if (busy) return;
    if (history.length && !window.confirm('清空当前站点的全部对话历史？此操作不可撤销。')) return;
    hideTaskBar();
    history = [];
    deleteCount = 0;
    saveHistory();
    showEmpty();
  });
  input.addEventListener('keydown', ev => {
    if (ev.key === 'Enter' && !ev.shiftKey) { ev.preventDefault(); send(); }
  });

  window.addEventListener('jsw:workspace-open', () => {
    // 切站点先切历史（写回旧 key、载新 key、重画），再刷新配置状态。
    // 以前只 refreshState：内存里还是 A 的对话，发一条就把 A 写进 B 的 key —— 串味。
    switchSiteHistory();
    refreshState();
  });
  document.addEventListener('click', ev => {
    if (ev.target === toggleBtn && isOpen()) refreshState();
  });

  // 启动：恢复本站点历史并渲染出来；没有就显示空态
  loadHistory();
  if (history.length) {
    for (const m of history) {
      const txt = contentToText(m.content);
      if (m.role === 'user') addMessage('user', txt, false, m);
      else addMessage('assistant', txt);
    }
    addMessage('assistant', '（以上是上次的对话，已恢复；可直接接着问）', true);
  } else {
    showEmpty();
  }
  refreshState();
  // 工坊「AI 审查」按钮：取当前打开脚本的路径与编辑器内容
  const reviewBtn = $('btnJSFileReview');
  if (reviewBtn) {
    reviewBtn.addEventListener('click', () => {
      if (busy) return;
      let path = '', content = '';
      try {
        if (typeof jsw !== 'undefined' && jsw.active) {
          path = jsw.active;
          const tab = (typeof jswTab === 'function') ? jswTab(path) : null;
          content = tab && tab.cm ? tab.cm.getValue() : '';
        }
      } catch (e) {}
      if (!path) { toast('先打开一个脚本再审查'); return; }
      reviewScript(path, content);
    });
  }

  window.aiPanel = { setOpen, isOpen, refreshState, parseBlocks, feedbackFromCheck,
    getHistory: () => history.slice(), getDeleteCount: () => deleteCount,
    getHistorySite: () => historySite, switchSiteHistory: switchSiteHistory,
    getContract: () => contract, reviewScript: reviewScript,
    sanitizeForAPI: sanitizeForAPI, usageLine: usageLine,
    chatStream: chatStream }; // 供 ui_check / 手动调试
})();

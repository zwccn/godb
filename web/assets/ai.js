/* ================= AI 助手面板（gojs 工作区右侧栏）=================
   第一步：跑通骨架 —— 输入一句话 → 组装 system(能力契约 + 表结构) →
   POST /api/ai/chat → 消息区展示回复。只读展示，不写入文件、不回灌、不删除。

   依赖 app.js 已定义的全局：el / api / toast；本文件在其后加载。
   对话历史只在内存里，切站点/刷新即丢（无后端会话，符合"一次性"原则）。

   安全：AI 文本一律用 textContent 进 DOM，绝不 innerHTML —— 否则 AI（或
   被污染的 upstream）返回值里塞 <img onerror> 就能在控制台里执行脚本。 */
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
  const AKEY_OPEN = '1', AKEY_CLOSED = '0';
  let history = [];      // [{role:'user'|'assistant', content}]
  let contract = '';     // 能力契约文本（/ai-prompt.md），首次发送时加载
  let busy = false;

  /* ---- 展开/收起 ---- */
  function setOpen(open, remember) {
    document.documentElement.setAttribute('data-jsw-ai', open ? '1' : '0');
    if (toggleBtn) toggleBtn.classList.toggle('on', open);
    if (remember !== false) localStorage.setItem(OPEN_KEY, open ? AKEY_OPEN : AKEY_CLOSED);
    if (open && msgsBox) { try { msgsBox.scrollTop = msgsBox.scrollHeight; } catch (e) {} }
  }
  function isOpen() { return document.documentElement.getAttribute('data-jsw-ai') === '1'; }
  // 初始值：记忆优先；没记过就按宽度（窄屏默认收起，别一进编辑页就挤没了代码区）
  const remembered = localStorage.getItem(OPEN_KEY);
  setOpen(remembered ? remembered === AKEY_OPEN : window.innerWidth >= 1100, false);
  if (toggleBtn) toggleBtn.addEventListener('click', () => setOpen(!isOpen()));
  if (closeBtn) closeBtn.addEventListener('click', () => setOpen(false));

  /* ---- 配置状态提示 ----
     只读 /api/config 的 ai 段（脱敏视图），不会拿到明文 key。
     没配好就在输入区上方放一条提示，点「去设置」打开设置页的 AI 分组。 */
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
          // openSettings 是 app.js 的顶层函数声明（浏览器里即 window.openSettings）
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
     AI 回复里的 ```js:路径 代码块用 <pre><code> 展示（本轮只读，不落地）。
     用正则切块，文本部分 textContent 填入，绝不用 innerHTML。 */
  function renderBubbleText(container, text) {
    const re = /```js:([^\n`]+)\n([\s\S]*?)```/g;
    let last = 0, m;
    const pushText = s => {
      if (!s) return;
      const code = el('span', '', s);
      code.style.whiteSpace = 'pre-wrap';
      container.appendChild(code);
    };
    while ((m = re.exec(text)) !== null) {
      pushText(text.slice(last, m.index));
      const label = el('div', '', '文件 ' + m[1].trim());
      label.style.cssText = 'font-size:calc(10px * var(--fs));color:var(--text-3);margin-top:6px;';
      container.appendChild(label);
      const pre = document.createElement('pre');
      const code = document.createElement('code');
      code.textContent = m[2].replace(/\n$/, '');
      pre.appendChild(code);
      container.appendChild(pre);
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
  }

  function showEmpty() {
    msgsBox.innerHTML = '';
    const e = el('div', 'jsw-ai-empty',
      '说一句需求，AI 会生成 gojs 脚本。\n生成的代码只在这里展示，确认后再手动放进文件。');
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

  async function send() {
    if (busy) return;
    const text = input.value.trim();
    if (!text) return;
    busy = true;
    sendBtn.disabled = true;
    input.disabled = true;
    addMessage('user', text);
    input.value = '';
    history.push({ role: 'user', content: text });

    try {
      // 并行取契约和表结构，拼成 system 的前缀（能力契约优先，表结构附后）
      const [prompt, schema] = await Promise.all([loadContract(), buildSchemaText()]);
      const system = prompt + '\n\n--- 当前数据库表结构 ---\n' + schema;
      const res = await api('/api/ai/chat', { system, messages: history.slice() });
      if (res && res.error) {
        // 501 未配置 / 其它配置错误：给可操作的提示，不塞进对话历史
        addMessage('assistant', res.error, true);
        if (/未配置|配置/.test(res.error)) refreshState();
        return;
      }
      const reply = (res && res.reply) || '（模型没有返回内容）';
      addMessage('assistant', reply);
      history.push({ role: 'assistant', content: reply });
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
    showEmpty();
  });
  input.addEventListener('keydown', ev => {
    // Enter 发送；Shift+Enter 换行；Ctrl/Cmd+Enter 也发送
    if (ev.key === 'Enter' && !ev.shiftKey) {
      ev.preventDefault();
      send();
    }
  });

  // 工作区打开时刷新一次配置状态（openWorkspace 会显示 jsfilePanel）
  window.addEventListener('jsw:workspace-open', refreshState);
  // 面板首次展开也刷一次（可能是设置页保存后回来）
  document.addEventListener('click', ev => {
    if (ev.target === toggleBtn && isOpen()) refreshState();
  });

  showEmpty();
  refreshState();
  window.aiPanel = { setOpen, isOpen, refreshState }; // 供 ui_check / 手动调试
})();

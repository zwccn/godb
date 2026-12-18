/* JS 应用：概览（仪表盘）+ 工作区（资源管理器 / 多标签 / 问题·输出·试运行）
 *
 * 为什么拆成两个视图：
 *   概览回答"现在怎么样"——多少接口、谁在报错、谁慢、刚发生了什么。
 *   工作区回答"怎么改"——找文件、改文件、当场看结果。
 * 两件事混在一页里，结果就是两边都不好用：仪表盘被表格挤窄，编辑器被统计挤矮。
 *
 * 本文件依赖 app.js 的全局：el / api / toast / fmtBytes / showCtxMenu /
 * hideCtxMenu / syncTopNav / toggleMonitor / closeSettings / settingsPanel，
 * 以及 CodeMirror、GojsHint、GojsMode（前者 vendor，后两者自写）。
 */

/* ───────────── 悬停提示 ─────────────
   CodeMirror 5 没有内置 hover，自己挂 mousemove + coordsChar。
   只回答一个问题：「光标下这个名字是什么」——给出签名/类型就够，
   不弹重载列表、不画长文档，否则鼠标划过代码时一直在闪。 */

let jsvHoverEl = null;
let jsvHoverTimer = 0;
let jsvHoverKey = '';

const JS_KEYWORDS = {
  let: 1, const: 1, if: 1, else: 1, for: 1, while: 1, return: 1,
  break: 1, continue: 1, switch: 1, case: 1, default: 1,
  true: 1, false: 1, null: 1,
};

function ensureHoverEl() {
  if (jsvHoverEl) return jsvHoverEl;
  jsvHoverEl = document.createElement('div');
  jsvHoverEl.className = 'jsf-hover hidden';
  document.body.appendChild(jsvHoverEl);
  return jsvHoverEl;
}

function hideHover() {
  clearTimeout(jsvHoverTimer);
  jsvHoverKey = '';
  if (jsvHoverEl) jsvHoverEl.classList.add('hidden');
}

// 取词用 getTokenAt(pos)（不带 precise）：带 precise 时 token 会在光标处截断，
// `db` 可能只给 "d"，后面所有判断都失效 —— 这个坑踩过一次。
function hoverInfo(cm, pos) {
  if (cm.jswFrontendKind) return null; // 前端文件没有 gojs 语义，别弹错说明
  const tok = cm.getTokenAt(pos);
  const type = (tok && tok.type) || '';
  if (type.indexOf('string') >= 0 || type.indexOf('comment') >= 0) return null;

  const line = cm.getLine(pos.line) || '';
  let word = '';
  let head = '';
  if (tok && /^[A-Za-z_$][\w$]*$/.test(tok.string || '')) {
    word = tok.string;
    head = line.slice(0, tok.start);
  } else {
    const before = line.slice(0, pos.ch);
    const m = /[A-Za-z_$][\w$]*$/.exec(before);
    if (!m) return null;
    word = m[0];
    head = before.slice(0, before.length - word.length);
  }
  if (!word || JS_KEYWORDS[word] || !window.GojsHint) return null;

  // rows[0].name —— 注解过的行数组，给出列类型
  let m = /([A-Za-z_$][\w$]*)\s*\[[^\]]*\]\s*\.\s*$/.exec(head);
  if (m) {
    const col = window.GojsHint.lookupColumn(m[1], word);
    if (!col) return null;
    return {
      title: col.name,
      sig: col.type,
      note: '列 · 表 ' + col.table + (col.notNull ? '' : ' · 可空'),
    };
  }

  // describe 返回 {name, sig, note}，渲染要的是 {title, sig, note}
  const asInfo = (d) => (d ? { title: d.name, sig: d.sig || '', note: d.note || '' } : null);

  m = /([A-Za-z_$][\w$]*)\s*\.\s*$/.exec(head);
  if (m) {
    // e.salary —— lambda 参数后面跟的成员；describe 不认识 e，就交给 lambdaInfo
    return asInfo(window.GojsHint.describe(m[1], word)
      || window.GojsHint.lambdaInfo(cm, pos, m[1], word));
  }

  return asInfo(window.GojsHint.describe(word, '')
    || (window.GojsHint.lambdaInfo ? window.GojsHint.lambdaInfo(cm, pos, word, '') : null));
}

function showHoverAt(cm, ev) {
  const pos = cm.coordsChar({ left: ev.clientX, top: ev.clientY }, 'window');
  const info = hoverInfo(cm, pos);
  if (!info) {
    hideHover();
    return;
  }
  const key = pos.line + ':' + info.title;
  const box = ensureHoverEl();
  if (jsvHoverKey !== key) {
    jsvHoverKey = key;
    box.textContent = '';
    const name = document.createElement('b');
    name.textContent = info.title;
    box.appendChild(name);
    if (info.sig) {
      const sig = document.createElement('span');
      sig.className = 'jsf-sig';
      sig.textContent = info.sig;
      box.appendChild(sig);
    }
    if (info.note) {
      const note = document.createElement('span');
      note.className = 'jsf-note';
      note.textContent = info.note;
      box.appendChild(note);
    }
  }
  box.classList.remove('hidden');

  const pad = 14;
  const r = box.getBoundingClientRect();
  let left = ev.clientX + pad;
  let top = ev.clientY + pad;
  if (left + r.width > window.innerWidth - 8) left = ev.clientX - r.width - pad;
  if (top + r.height > window.innerHeight - 8) top = ev.clientY - r.height - pad;
  box.style.left = Math.max(8, left) + 'px';
  box.style.top = Math.max(8, top) + 'px';
}

function attachHover(cm) {
  const wrap = cm.getWrapperElement();
  wrap.addEventListener('mousemove', (ev) => {
    clearTimeout(jsvHoverTimer);
    // 140ms：划过时不弹，停一下才算"在看这个名字"
    jsvHoverTimer = setTimeout(() => showHoverAt(cm, ev), 140);
  });
  wrap.addEventListener('mouseleave', hideHover);
  cm.on('scroll', hideHover);
  cm.on('change', hideHover);
}

/* ───────────── 概览 ───────────── */

let jsappData = null;

async function openJSApp() {
  if (window.closeOtherViews && !window.closeOtherViews('jsapp')) return;
  // 每次进来重画：不清的话旧的 KPI 和趋势图会留在上面，又叠一层
  document.getElementById('jsappBody').textContent = '';
  window.__jsaStatsNodes = null;
  if (!settingsPanel.classList.contains('hidden')) closeSettings(true);
  jsappPanel.classList.remove('hidden');
  jsfilePanel.classList.add('hidden');
  syncTopNav();
  // 标题栏删了，这几处可能为空，别让它把整个渲染带崩
  jsappBody.innerHTML = '';
  jsappBody.appendChild(el('div', 'set-hint', '加载中…'));
  try {
    const d = await jsaApi('/api/jsapp');
    jsappData = d;
    jsappBody.innerHTML = '';
    if (d.error) {
      jsappBody.appendChild(el('div', 'set-warn', d.error));
      return;
    }
    renderJSApp(d);
  } catch (e) {
    jsappBody.innerHTML = '';
    jsappBody.appendChild(el('div', 'set-warn', '读取失败：' + e.message));
  }
}

function closeJSApp() {
  // 编辑页可能还压在上面（Web 站点 → 内容 → 编辑页）。一起收掉，
  // 否则只藏了外层，编辑页还盖着整屏，看起来像"点了没反应"。
  if (!jswEl.panel.classList.contains('hidden')) {
    closeWorkspace();               // 有未保存改动时它自己会问一句
    if (!jswEl.panel.classList.contains('hidden')) return; // 用户选了「不关」
  }
  jsappPanel.classList.add('hidden');
  syncTopNav();
}

// closeJSAppIfOpen 给顶栏/左树用：Web 站点是整页覆盖层，切去工作台/总览/监控之前
// 必须先把它收掉，否则点什么都盖在它底下。返回 true 表示"可以继续切"。
// 早退不能只看 jsappPanel：从「内容管理」进编辑页后，站点概览已经 hidden，
// 只剩 jsfilePanel 盖在整屏。这时点「数据库管理 → 概览」，概览是开了，
// 却被编辑页盖住 —— 表现就是"点了没反应"（监控、模型图同理）。
// 所以两个面板都收了才算干净：编辑页可见时照常走 closeJSApp（它会连编辑页
// 带站点概览一起关，并且尊重"有未保存改动时用户选不关"）。
function closeJSAppIfOpen() {
  if (jsappPanel.classList.contains('hidden') && jswEl.panel.classList.contains('hidden')) return true;
  closeJSApp();
  return jsappPanel.classList.contains('hidden') && jswEl.panel.classList.contains('hidden');
}

// kpi 是概览顶部那张大数字卡：数字大、标签小，一眼看到"哪个不对"
function kpi(label, value, note, bad) {
  const box = el('div', 'jsa-kpi' + (bad ? ' bad' : ''));
  box.appendChild(el('div', 'jsa-kpi-cap', label));
  box.appendChild(el('div', 'jsa-kpi-num', String(value)));
  if (note) box.appendChild(el('div', 'jsa-kpi-note', note));
  return box;
}

// ms 是整数毫秒，真实的"很快"会被截成 0。写成 <1 比 0 诚实
// （0 ms 看起来像"没跑"，<1 ms 才是"跑了但很快"）。
function msText(ms, calls) {
  if (!ms) return calls ? '<1 ms' : '—';
  return ms + ' ms';
}

function hhmm(iso) {
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '';
  return String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
}

// trendChart 画最近 60 分钟的调用量。用 CSS 柱而不是 canvas：
// 60 根柱子的信息量用不着画布，而 DIV 能直接带 title 提示、跟着主题换色。
function trendChart(trend) {
  const pts = trend || [];
  const total = pts.reduce((a, p) => a + (p.calls || 0), 0);
  const wrap = el('div', 'jsa-trend-wrap' + (total ? '' : ' empty'));
  const errs = pts.reduce((a, p) => a + (p.errors || 0), 0);
  const peak = Math.max(0, ...pts.map((p) => p.calls || 0));

  const head = el('div', 'jsa-trend-head');
  head.appendChild(el('span', 'jsa-trend-title', '最近 60 分钟'));
  // 一句里不能既写"0 次调用"又写"峰值 1"：没数据就直说没数据
  if (total) {
    head.appendChild(el('span', 'jsa-trend-sum',
      total + ' 次调用' + (errs ? ' · ' + errs + ' 次错误' : '') + ' · 峰值 ' + peak + ' 次/分'));
  } else {
    // 空图谱单独一句在中间说，这里就不再重复一遍
    head.appendChild(el('span', 'jsa-trend-sum', '每分钟一格，60 格 = 一小时'));
  }
  wrap.appendChild(head);

  const body = el('div', 'jsa-trend-body');
  // 纵轴只标一个数：最高那一分钟的次数。多标反而要多画网格线，而这张图只想看"什么时候忙"
  body.appendChild(el('span', 'jsa-trend-max', peak ? String(peak) : ''));
  const box = el('div', 'jsa-trend');
  if (!total) {
    // 全零时柱子会矮成一条线，看起来像图坏了 —— 明确写一句，别让人猜
    box.appendChild(el('div', 'jsa-trend-empty', '这 60 分钟没有请求'));
  }
  for (const p of pts) {
    const bar = el('div', 'jsa-bar' + (p.errors ? ' bad' : '') + (p.calls ? '' : ' zero'));
    const h = p.calls ? Math.max(6, Math.round((p.calls / peak) * 100)) : 1;
    bar.style.height = h + '%';
    bar.title = hhmm(p.at) + ' · ' + (p.calls || 0) + ' 次' + (p.errors ? ' · ' + p.errors + ' 错' : '');
    box.appendChild(bar);
  }
  body.appendChild(box);
  wrap.appendChild(body);

  const axis = el('div', 'jsa-trend-axis');
  axis.appendChild(el('span', '', pts.length ? hhmm(pts[0].at) : ''));
  axis.appendChild(el('span', '', '现在'));
  wrap.appendChild(axis);
  return wrap;
}

function slowBars(list, calls) {
  const wrap = el('div', 'jsa-slow');
  if (!list.length) {
    // 区分两种情况：一次都没调，和"调了但每次都不足 1 毫秒"——
    // 后者的文案写成"还没有调用记录"是在骗人（上面明明写着 N 次调用）。
    wrap.appendChild(el('div', 'jsa-empty', calls
      ? '有调用，但每次都不足 1 毫秒 —— 没有值得看的慢请求。'
      : '还没有调用记录 —— 访问一次 /app/* 就会出现在这里。'));
    return wrap;
  }
  const max = Math.max(1, ...list.map((x) => x.maxMs || 0));
  for (const x of list) {
    const row = el('div', 'jsa-slow-row');
    row.appendChild(el('span', 'jsa-slow-name', x.path));
    const track = el('div', 'jsa-slow-track');
    const fill = el('div', 'jsa-slow-fill' + (x.errors ? ' bad' : ''));
    fill.style.width = Math.max(3, Math.round(((x.maxMs || 0) / max) * 100)) + '%';
    track.appendChild(fill);
    row.appendChild(track);
    row.appendChild(el('span', 'jsa-slow-val', (x.maxMs || 0) + ' ms'));
    wrap.appendChild(row);
  }
  return wrap;
}

function recentTable(recent) {
  if (!recent || !recent.length) {
    return el('div', 'jsa-empty', '最近没有请求。打开一个接口或用工作区的「试运行」。');
  }
  const wrap = el('div', 'jsa-tablewrap');
  const table = document.createElement('table');
  table.className = 'jsa-table';
  const thead = document.createElement('thead');
  const htr = document.createElement('tr');
  for (const [h, cls] of [['时间', ''], ['方法', ''], ['路径', ''], ['状态', 'num'], ['耗时', 'num'], ['脚本', ''], ['错误', '']]) {
    const th = document.createElement('th');
    th.textContent = h;
    if (cls) th.className = cls;
    htr.appendChild(th);
  }
  thead.appendChild(htr);
  table.appendChild(thead);
  const tbody = document.createElement('tbody');
  for (const r of recent) {
    const tr = document.createElement('tr');
    const cells = [
      [hhmm(r.at) + ':' + String(new Date(r.at).getSeconds()).padStart(2, '0'), 'jsa-dim'],
      [r.method, 'jsa-mono'],
      [r.path, ''],
      [String(r.status), r.status >= 500 ? 'num jsa-s5' : (r.status >= 400 ? 'num jsa-s4' : 'num')],
      [r.ms + ' ms', 'num'],
      [r.script, 'jsa-mono'],
      [r.err || '', 'jsa-err'],
    ];
    for (const [text, cls] of cells) {
      const td = document.createElement('td');
      if (cls) td.className = cls;
      td.textContent = text;
      tr.appendChild(td);
    }
    tbody.appendChild(tr);
  }
  table.appendChild(tbody);
  wrap.appendChild(table);
  return wrap;
}

/* 站点管理是「左边选、右边看」：点站点只切换右边的视图，不跳转。
   跳转会离开当前控制台（每个端口一套会话），看两个站点的端口就得来回切页面 ——
   要真的去到那个站点，用右边的「打开站点」按钮，那是显式的动作。 */
let jsaSites = [];
let jsaSel = '';
let jsaData = null;
let jsaBenchTimer = 0; // 站点压测 status 轮询句柄；切站点/重渲染时清掉

// v5 起控制台独占一个专用站点（console），它跟 network.httpPort 走，
// 不是用户管理的网站。站点管理里一律不显示它：用户看到的站点从 18001 起排，
// default 就是个普通网站站点，点「打开」看到的是网站首页而不是控制台。
// 所有 jsaSites 赋值都走 jsaSetSites，别在别处直接塞原始数据。
function jsaVisibleSites(raw) {
  return (raw || []).filter(s => !s.main);
}
function jsaSetSites(raw) {
  jsaSites = jsaVisibleSites(raw);
}

// 站点总览的视图：卡片（默认，信息密度低、一眼看清每个站点）/ 表格（紧凑、便于横向比对）。
// 选择记在本地，下次打开还是上次那种；键名带 jsa 前缀，别和编辑器的 jsw.* 混。
const JSA_VIEW_KEY = 'jsa.siteView';
function jsaSiteView() {
  try { return localStorage.getItem(JSA_VIEW_KEY) === 'table' ? 'table' : 'card'; }
  catch (e) { return 'card'; }
}
function jsaSetSiteView(v) {
  try { localStorage.setItem(JSA_VIEW_KEY, v); } catch (e) { /* 隐私模式不让存，本次仍生效 */ }
  jsaPaint();
}

function jsaSelSite() {
  // 空 = 站点管理总览。以前这里兜底到第一个站点，所以「没选中」和
  // 「选了 default」分不出来 —— 汇总页就无处安放。
  return jsaSites.find(x => x.name === jsaSel) || {};
}

// 重新拉站点表并重画（选中保持不变）
async function jsaReloadSites() {
  try {
    const sd = await api('/api/sites');
    if (sd && sd.sites) { jsaSetSites(sd.sites); jsaPaint(); }
  } catch (e) { /* 拉不到就保持现状 */ }
}

// 只重画左栏 + 右侧主页，统计区留着不动（它跟选中的站点无关）
function jsaPaint() {
  const body = document.getElementById('jsappBody');
  if (!body || !jsaData) return;
  body.querySelectorAll('.jsa-home').forEach(n => n.remove());

  /* 运行统计是**进程级**的（累计调用 / 错误 / 超时 / 趋势都来自这个进程的计数），
     没有「blog 站点的调用次数」这种口径。所以切到别的站点时不能拿当前的数字
     冒充它 —— 那比不显示更糟。这里换成一句说明 + 它自己的脚本数。 */
  const cur = jsaSelSite();
  // 工作台：左栏站点列表 + 右边该站点的内容；概览：全宽，不带左栏
  const navEl = document.getElementById('jsaNav');
  if (navEl) navEl.classList.toggle('off', !cur.name);
  const stat = body.querySelector('.jsa-stats');
  if (stat) {
    // 统计是所有站点合计的：只在「全部站点」这一层显示。
    // 进了某个站点就收起来 —— 挂在那儿一定会被读成「这个站点的调用数」。
    const showStats = !cur.name;
    stat.hidden = !showStats;
    stat.textContent = '';
    if (showStats && window.__jsaStatsNodes) {
      stat.appendChild(window.__jsaStatsNodes.kpis);
      stat.appendChild(window.__jsaStatsNodes.trend);
    }
  }
  renderJSAppNav(jsaData, jsaSites);
  renderSiteHome(body, jsaData);
}

/* ---- 左栏：站点树（IIS 式）----
   站点 → 文件，两段。站点的「切换」其实是换端口：每个站点有自己的会话和
   当前库，所以在同一页里换数据源会串味，点别的站点直接跳过去。 */
function renderJSAppNav(d, sites) {
  const box = document.getElementById('jsaNav');
  if (!box) return;
  box.innerHTML = '';

  const cur = jsaSelSite() || {};

  box.appendChild(el('div', 'jsa-nav-sec', '站点'));
  for (const st of sites) {
    const on = st.name === cur.name;
    const row = el('div', 'jsa-site' + (on ? ' on' : ''));
    row.appendChild(el('i', 'jsa-site-curl' + (st.running ? ' on' : '')));
    row.appendChild(el('span', 'jsa-site-nm', st.name + (st.main ? ' · 控制台' : '')));
    row.appendChild(el('span', 'jsa-site-pt', String(st.port)));
    row.title = on ? '当前站点'
      : (st.running ? '打开 http://' + st.addr + '/#jsapp' : (st.error || '这个站点没在运行'));
    if (!on) {
      // 只切右边的内容，不离开当前控制台
      row.addEventListener('click', () => {
        jsaSel = st.name;
        jsaPaint();
      });
    }
    box.appendChild(row);
  }

  // 新增站点属于这个子系统自己，不再跳去设置页（那边是整份配置表单，
  // 从「加一个站点」进去要滚过网络/存储/超时才能找到站点那一段，不合理）
  const add = el('button', 'jsa-site-foot', '+ 新增站点');
  add.type = 'button';
  add.addEventListener('click', () => openSiteAddModal());
  box.appendChild(add);
}

// suggestSitePort 给新站点的建议端口：现有最大端口 + 1（不碰用户已填的值）。
// 基准取实际站点的最大端口，不写死 18000 —— 老配置端口都小于它时会平白跳号。
// 只有完全没有站点时才用 18000 兜底。用户随时可改。
function suggestSitePort(sites) {
  let max = 0;
  for (const s of (sites || [])) {
    const p = parseInt(s.port, 10);
    if (p > max && p < 65535) max = p;
  }
  if (max === 0) max = 18000; // 空站点表：给个 sane 的起点
  return max + 1;
}

/* 新增站点弹窗：三个字段摊开在居中卡片里，不再是左栏里挤成一列的小表单。
   和 askText 同一套 modal 骨架，但这里字段多，单独一个 modal 不复用它。 */
function openSiteAddModal() {
  const modal = document.getElementById('siteAddModal');
  const ni = document.getElementById('siteAddName');
  const pi = document.getElementById('siteAddPort');
  const di = document.getElementById('siteAddDir');
  const hint = document.getElementById('siteAddHint');
  const ok = document.getElementById('btnSiteAddOk');
  if (!modal) return;
  ni.value = ''; pi.value = String(suggestSitePort(jsaSites)); di.value = '';
  hint.textContent = ''; hint.className = 'modal-hint';
  ok.disabled = false;
  modal.classList.remove('hidden');
  setTimeout(() => ni.focus(), 30);

  const close = () => {
    modal.classList.add('hidden');
    document.getElementById('btnSiteAddOk').onclick = null;
    document.getElementById('btnSiteAddCancel').onclick = null;
    document.getElementById('btnSiteAddClose').onclick = null;
    ni.onkeydown = null; pi.onkeydown = null; di.onkeydown = null;
  };
  const submit = async () => {
    const name = ni.value.trim();
    const port = parseInt(pi.value, 10);
    if (!/^[a-z_][a-z0-9_]{0,62}$/.test(name)) {
      hint.textContent = '站点名只能是小写字母、数字、下划线，且不能以数字开头';
      hint.className = 'modal-hint err';
      ni.focus();
      return;
    }
    if (!port || port < 1 || port > 65535) {
      hint.textContent = '端口要在 1~65535 之间';
      hint.className = 'modal-hint err';
      pi.focus();
      return;
    }
    ok.disabled = true;
    try {
      const res = await fetch('/api/sites?action=create&name=' + encodeURIComponent(name)
        + '&port=' + port + '&dir=' + encodeURIComponent(di.value.trim()), { method: 'POST' });
      const dd = await res.json().catch(() => ({}));
      if (dd.error) { hint.textContent = dd.error; hint.className = 'modal-hint err'; ok.disabled = false; return; }
      close();
      toast('站点 ' + name + ' 已创建（默认一个 hello 脚本）');
      jsaSel = name;
      await jsaReloadSites();
    } catch (e) { hint.textContent = '创建失败：' + e.message; hint.className = 'modal-hint err'; ok.disabled = false; }
  };
  ok.onclick = submit;
  document.getElementById('btnSiteAddCancel').onclick = close;
  document.getElementById('btnSiteAddClose').onclick = close;
  const enter = ev => {
    if (ev.key === 'Enter') { ev.preventDefault(); submit(); }
    if (ev.key === 'Escape') { ev.preventDefault(); close(); }
  };
  ni.onkeydown = enter; pi.onkeydown = enter; di.onkeydown = enter;
}

/* ---- 右侧：站点主页（IIS 那种「点站点 → 出来一堆功能」） ----
   端口、HTTPS、域名、库白名单都能在这里改（走 /api/sites?action=set，一次只动一组字段）。
   HTTPS 是站点独立端口 + 独立证书（系统根证书签发或自有证书），跟 PG 的 SSL 是两套。 */
/* renderScriptsFor 是站点主页的主体：进来一个站点，最该看见的是
   「有哪些接口、怎么调」，而不是端口和 SSL 那些一年改一次的东西。
   当前站点直接用已加载的数据；别的站点要单独拉一次（?site=）。 */
function renderScriptsFor(cur, isHome) {
  const wrap = el('div', 'jsa-scripts');

  const head = el('div', 'jsa-scripts-head');
  const title = el('div', 'jsa-scripts-title', '脚本');
  const n = el('span', 'jsa-scripts-n', '');
  title.appendChild(n);
  head.appendChild(title);

  const go = el('button', 'btn btn-sm', '进入编辑 →');
  go.type = 'button';
  go.title = '左边文件列表，右边编辑器';
  go.addEventListener('click', () => openWorkspace('', isHome ? '' : cur.name));
  head.appendChild(go);
  wrap.appendChild(head);

  const list = el('div', 'jsa-scripts-body');
  wrap.appendChild(list);

  function draw(scripts) {
    n.textContent = ' · ' + scripts.length + ' 个';
    list.textContent = '';
    if (!scripts.length) {
      list.appendChild(el('div', 'jsa-empty',
        '这个站点还没有脚本。点「进入编辑 →」新建一个，文件名就是访问路径。'));
      return;
    }

    const table = el('div', 'jsa-stable');
    const hd = el('div', 'jsa-srow jsa-shead');
    hd.appendChild(el('div', 'c-name', '名称'));
    hd.appendChild(el('div', 'c-url', '访问路径'));
    hd.appendChild(el('div', 'c-size', '大小'));
    hd.appendChild(el('div', 'c-time', '修改'));
    table.appendChild(hd);

    for (const sc of scripts) {
      const row = el('div', 'jsa-srow');
      row.tabIndex = 0;
      row.title = (sc.summary || '') + (sc.summary ? '\n' : '') + '点击编辑 ' + sc.path;
      row.appendChild(el('div', 'c-name', sc.path.replace(/\.js$/, '')));
      row.appendChild(el('div', 'c-url', sc.url || ''));
      row.appendChild(el('div', 'c-size', sizeText(sc.size)));
      row.appendChild(el('div', 'c-time', dateText(sc.mtime)));

      const open = () => openWorkspace(sc.path, isHome ? '' : cur.name);
      row.addEventListener('click', open);
      row.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); open(); }
      });
      table.appendChild(row);
    }
    list.appendChild(table);
  }

  if (isHome && jsaData && jsaData.scripts) {
    draw(jsaData.scripts);
  } else {
    list.appendChild(el('div', 'jsa-empty', '读取中…'));
    api('/api/jsapp?site=' + encodeURIComponent(cur.name)).then((dd) => {
      draw((dd && dd.scripts) || []);
    }).catch(() => {
      list.textContent = '';
      list.appendChild(el('div', 'jsa-empty', '读取失败：站点可能没有在运行'));
    });
  }
  return wrap;
}

// sizeText / dateText 只在这个页面用，就地定义，不往公共区塞
function sizeText(n) {
  if (!n) return '';
  if (n < 1024) return n + ' B';
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + 'K';
  return (n / 1024 / 1024).toFixed(1) + 'M';
}

function dateText(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '';
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  return mm + '-' + dd + ' ' + String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
}

/* jsaSiteCard 把表格里一行的信息摊开成一张卡：站点名、地址、脚本数、
   调用数、库白名单、运行状态、内容管理入口。表格适合比数字，卡适合"看一眼
   这是什么站点"，所以默认给卡，表格留给想对齐数字的时候。 */
function jsaSiteCard(site) {
  const card = el('div', 'jsa-site-card');
  card.tabIndex = 0;
  card.setAttribute('role', 'button');
  card.title = '切到 ' + site.name + '（看它的脚本与配置）';

  const head = el('div', 'jsc-head');
  const nm = el('div', 'jsc-name', site.name);
  nm.appendChild(el('span', 'jsc-tag', site.main ? '控制台' : '站点'));
  head.appendChild(nm);
  const status = el('div', 'jsc-status' + (site.running ? ' on' : ''));
  status.appendChild(el('i', 'jsa-site-curl' + (site.running ? ' on' : '')));
  status.appendChild(document.createTextNode(site.running ? '运行中' : '未运行'));
  head.appendChild(status);
  card.appendChild(head);

  const addr = el('div', 'jsc-addr', site.addr || '未监听');
  card.appendChild(addr);

  const facts = el('div', 'jsc-facts');
  const fact = (k, v, cls) => {
    const box = el('div', 'jsc-fact' + (cls ? ' ' + cls : ''));
    box.appendChild(el('div', 'jsc-fact-k', k));
    box.appendChild(el('div', 'jsc-fact-v', String(v)));
    return box;
  };
  facts.appendChild(fact('脚本', site.scripts || 0));
  const calls = fact('调用', (site.calls || 0) + (site.errors ? ' · ' + site.errors + ' 错' : ''),
    site.errors ? 'bad' : '');
  calls.title = '本站点累计调用 ' + (site.calls || 0) + ' 次，错误 ' + (site.errors || 0)
    + ' 次（进程内计数，重启清零）';
  facts.appendChild(calls);
  // 库白名单是站点的关键配置，摆到卡片正面：不用点进去才知道这个站点能碰哪些库
  const dbText = (site.allowDbs || []).length
    ? (site.allowDbs.length === 1 && site.allowDbs[0] === '*' ? '全部' : site.allowDbs.join('、'))
    : '全部';
  const dbFact = fact('可访问的库', dbText);
  dbFact.title = '默认库：' + (site.defaultDB || '全局默认');
  facts.appendChild(dbFact);
  card.appendChild(facts);

  const foot = el('div', 'jsc-foot');
  const edit = el('button', 'btn btn-sm jsc-edit', '内容管理');
  edit.type = 'button';
  edit.title = '改 ' + site.name + ' 的脚本与静态文件';
  edit.addEventListener('click', (ev) => {
    ev.stopPropagation();
    openWorkspace('', site.main ? '' : site.name);
  });
  foot.appendChild(edit);
  card.appendChild(foot);

  const activate = () => { jsaSel = site.name; jsaPaint(); };
  card.addEventListener('click', activate);
  card.addEventListener('keydown', (ev) => {
    if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); activate(); }
  });
  return card;
}

// exportSitesConfig 把站点配置导出成 JSON 文件下载。只含配置，不含脚本/证书私钥。
async function exportSitesConfig() {
  try {
    const res = await fetch('/api/sites?action=export');
    const data = await res.json();
    if (data.error) { toast(data.error, true); return; }
    const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = 'godb-sites-' + new Date().toISOString().slice(0, 10) + '.json';
    document.body.appendChild(a); a.click(); a.remove();
    URL.revokeObjectURL(a.href);
    toast('站点配置已导出（' + (data.sites || []).length + ' 个站点）');
  } catch (e) { toast('导出失败：' + e.message, true); }
}

// importSitesConfig 选一个 JSON 文件导入站点配置。重名/端口冲突由后端跳过并回报。
function importSitesConfig() {
  const inp = document.createElement('input');
  inp.type = 'file'; inp.accept = '.json,application/json';
  inp.addEventListener('change', async () => {
    const f = inp.files && inp.files[0];
    if (!f) return;
    let payload;
    try {
      payload = JSON.parse(await f.text());
    } catch (e) { toast('不是合法的 JSON：' + e.message, true); return; }
    if (!payload || !Array.isArray(payload.sites)) { toast('缺少 sites 数组（请用导出的文件）', true); return; }
    if (!window.confirm('从 ' + f.name + ' 导入 ' + payload.sites.length + ' 个站点配置？\n\n'
      + '· 重名或端口冲突的会跳过，不影响现有站点\n'
      + '· 只导配置，脚本与证书要单独复制/签发')) return;
    try {
      const res = await fetch('/api/sites?action=import', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sites: payload.sites }),
      });
      const dd = await res.json().catch(() => ({}));
      if (dd.error) { toast(dd.error, true); return; }
      const added = (dd.results || []).filter((x) => x.status === 'added').length;
      const skipped = (dd.results || []).length - added;
      toast('导入完成：新增 ' + added + ' 个，跳过 ' + skipped + ' 个');
      await jsaReloadSites();
    } catch (e) { toast('导入失败：' + e.message, true); }
  });
  inp.click();
}

/* renderSitesOverview 是「站点管理」自己的主页：所有站点一张表。
   运行统计（调用 / 错误 / 趋势）是全进程合计、跨所有站点的，放它下面才说得通；
   放在某个站点页里，看的人会以为那是这个站点的数字。 */
function renderSitesOverview(body) {
  body.querySelectorAll('.jsa-home').forEach((n) => n.remove());

  const box = el('div', 'jsa-home');

  // 不再放大标题：「站点 · N 个」已经在下面表头里，再写一遍只是占一行。
  // 「统计是所有站点合计」这句改挂在统计区上方（原来那句还写反了上下位置）。

  const wrap = el('div', 'jsa-scripts');
  const hd = el('div', 'jsa-scripts-head');
  const title = el('div', 'jsa-scripts-title', '站点');
  title.appendChild(el('span', 'jsa-scripts-n', ' · ' + jsaSites.length + ' 个'));
  hd.appendChild(title);

  // 卡片 / 表格切换：卡片更像"站点一览"，表格便于横向比对数字。
  // 用一组小按钮直给当前视图；默认卡片，选择记在 jsa.siteView。
  const view = jsaSiteView();
  const seg = el('div', 'jsa-view-seg');
  for (const [mode, label, tip] of [['card', '▦', '卡片视图'], ['table', '☰', '表格视图']]) {
    const b = el('button', 'jsa-view-btn' + (view === mode ? ' on' : ''), label);
    b.type = 'button';
    b.title = tip;
    b.setAttribute('aria-label', tip);
    b.setAttribute('aria-pressed', view === mode ? 'true' : 'false');
    b.addEventListener('click', () => { if (view !== mode) jsaSetSiteView(mode); });
    seg.appendChild(b);
  }
  hd.appendChild(seg);

  // 统计的重置入口跟着统计走（原来在页面标题栏里）
  const clear = el('button', 'btn btn-sm', '清空统计');
  clear.type = 'button';
  clear.title = '清空运行统计（不影响脚本）';
  clear.addEventListener('click', () => resetJsStats());
  hd.appendChild(clear);

  // 站点配置导出/导入：只搬配置，不搬脚本与证书私钥。
  const exp = el('button', 'btn btn-sm', '导出配置');
  exp.type = 'button';
  exp.title = '把所有站点的配置导出成 JSON（不含脚本和证书私钥）';
  exp.addEventListener('click', exportSitesConfig);
  hd.appendChild(exp);

  const imp = el('button', 'btn btn-sm', '导入配置');
  imp.type = 'button';
  imp.title = '从 JSON 导入站点配置；重名与端口冲突的站点会跳过';
  imp.addEventListener('click', importSitesConfig);
  hd.appendChild(imp);

  wrap.appendChild(hd);

  const list = el('div', 'jsa-scripts-body');
  if (view === 'card') {
    const grid = el('div', 'jsa-site-cards');
    for (const site of jsaSites) grid.appendChild(jsaSiteCard(site));
    list.appendChild(grid);
    wrap.appendChild(list);
    box.appendChild(wrap);
    body.insertBefore(box, body.firstChild);
    return;
  }

  const table = el('div', 'jsa-stable jsa-stable-sites');
  const th = el('div', 'jsa-srow jsa-shead');
  th.appendChild(el('div', 'c-name', '站点'));
  th.appendChild(el('div', 'c-url', '地址'));
  th.appendChild(el('div', 'c-size', '脚本'));
  th.appendChild(el('div', 'c-num', '调用'));
  th.appendChild(el('div', 'c-time', '状态'));
  th.appendChild(el('div', 'c-ops', ''));
  table.appendChild(th);

  for (const site of jsaSites) {
    const row = el('div', 'jsa-srow');
    row.appendChild(el('div', 'c-name', site.name + (site.main ? ' · 控制台' : '')));
    row.appendChild(el('div', 'c-url', site.addr || ''));
    row.appendChild(el('div', 'c-size', String(site.scripts || 0)));
    // 每个站点自己的调用数 / 错误数。和上面的全进程 KPI 口径不同，
    // 表头写「调用」并在 title 里说明，免得有人拿它对账 KPI 对不上。
    const num = el('div', 'c-num', String(site.calls || 0)
      + (site.errors ? ' · ' + site.errors + ' 错' : ''));
    num.title = '本站点累计调用 ' + (site.calls || 0) + ' 次，错误 ' + (site.errors || 0)
      + ' 次（进程内计数，重启清零）';
    if (site.errors) num.classList.add('has-error');
    row.appendChild(num);
    const status = el('div', 'c-time');
    status.appendChild(el('i', 'jsa-site-curl' + (site.running ? ' on' : '')));
    status.appendChild(document.createTextNode(site.running ? '运行中' : '未运行'));
    row.appendChild(status);
    // 直达内容管理：概览页看着像"只能看"，其实最常做的事是去改这个站点的文件。
    // stopPropagation 是必须的 —— 行本身的点击是"切到这个站点"。
    const ops = el('div', 'c-ops');
    const edit = el('button', 'set-linkbtn', '内容管理');
    edit.type = 'button';
    edit.title = '改 ' + site.name + ' 的脚本与静态文件';
    edit.addEventListener('click', (ev) => {
      ev.stopPropagation();
      openWorkspace('', site.main ? '' : site.name);
    });
    ops.appendChild(edit);
    row.appendChild(ops);
    row.addEventListener('click', () => {
      jsaSel = site.name;
      jsaPaint();
    });
    table.appendChild(row);
  }
  list.appendChild(table);
  wrap.appendChild(list);
  box.appendChild(wrap);

  body.insertBefore(box, body.firstChild);
}

/* ---- 站点 HTTP 压测卡片 ----
   选中站点后并发打它的 /app/*（接口）或 /wwwroot/*（静态文件），看 QPS 与延迟分位。
   目标下拉按站点名现拉清单（listScripts/listStatics 的服务端口径），也允许手填。
   引擎在服务端（Go 起并发），这里只负责配置、轮询 status、画结果。 */
function buildBenchCard(cur) {
  const card = el('div', 'jsa-card jsa-card-wide jsa-bench');
  card.appendChild(el('div', 'jsa-card-k', '压测（HTTP）'));
  card.appendChild(el('div', 'jsa-card-sub',
    '并发请求本站点的接口或静态文件，测吞吐与延迟。只发 GET、只允许本机发起。'));

  // 用模块级句柄：切站点重渲染时能统一清掉，避免两个卡片同时轮询。
  const targetsIn = document.createElement('select');
  targetsIn.className = 'jsa-add-in';
  const customOpt = document.createElement('option');
  customOpt.value = ''; customOpt.textContent = '手填路径…'; targetsIn.appendChild(customOpt);
  const pathIn = document.createElement('input');
  pathIn.type = 'text'; pathIn.className = 'jsa-add-in';
  pathIn.value = '/'; pathIn.placeholder = '/app/index 或 /wwwroot/index.html';

  const schemeIn = document.createElement('select');
  schemeIn.className = 'jsa-add-in';
  for (const [v, t] of [['http', 'HTTP'], ['https', 'HTTPS']]) {
    const o = document.createElement('option'); o.value = v; o.textContent = t; schemeIn.appendChild(o);
  }
  if (!cur.httpsPort) { schemeIn.disabled = true; schemeIn.title = '该站点未启用 HTTPS'; }
  const concIn = document.createElement('input');
  concIn.type = 'number'; concIn.min = '1'; concIn.max = '200'; concIn.value = '10';
  concIn.className = 'jsa-port';
  const durIn = document.createElement('input');
  durIn.type = 'number'; durIn.min = '1'; durIn.max = '120'; durIn.value = '10';
  durIn.className = 'jsa-port';

  const fTarget = el('label', 'jsa-field jsa-field-stacked');
  fTarget.appendChild(el('span', 'jsa-field-k', '目标路径'));
  fTarget.appendChild(targetsIn); fTarget.appendChild(pathIn);
  const fScheme = el('label', 'jsa-field jsa-field-stacked');
  fScheme.appendChild(el('span', 'jsa-field-k', '协议')); fScheme.appendChild(schemeIn);
  const fConc = el('label', 'jsa-field jsa-field-stacked');
  fConc.appendChild(el('span', 'jsa-field-k', '并发数')); fConc.appendChild(concIn);
  const fDur = el('label', 'jsa-field jsa-field-stacked');
  fDur.appendChild(el('span', 'jsa-field-k', '时长（秒）')); fDur.appendChild(durIn);
  const fields = el('div', 'jsa-fields');
  fields.appendChild(fTarget); fields.appendChild(fScheme); fields.appendChild(fConc); fields.appendChild(fDur);
  card.appendChild(fields);

  targetsIn.addEventListener('change', () => {
    if (targetsIn.value) pathIn.value = targetsIn.value;
  });

  // 按站点名拉清单填下拉。
  api('/api/sitebench/targets?site=' + encodeURIComponent(cur.name)).then(td => {
    if (!td) return;
    const add = (arr, label) => {
      if (!arr || !arr.length) return;
      const g = document.createElement('optgroup'); g.label = label;
      for (const x of arr) {
        const o = document.createElement('option'); o.value = x.url;
        o.textContent = x.url + (x.path ? '  ·  ' + x.path : ''); g.appendChild(o);
      }
      targetsIn.appendChild(g);
    };
    add(td.scripts, '接口脚本 /app/'); add(td.statics, '静态文件 /wwwroot/');
  }).catch(() => {});

  const runBtn = el('button', 'btn btn-sm', '开始压测');
  runBtn.type = 'button';
  const cancelBtn = el('button', 'btn btn-sm', '停止');
  cancelBtn.type = 'button'; cancelBtn.disabled = true;
  const progress = el('div', 'jsa-bench-progress'); progress.style.display = 'none';
  const result = el('div', 'jsa-bench-result');
  const ops = el('div', 'jsa-acc-actions');
  ops.appendChild(runBtn); ops.appendChild(cancelBtn);
  card.appendChild(ops);
  card.appendChild(progress);
  card.appendChild(result);

  const paintResult = (r) => {
    result.textContent = '';
    if (!r || r.finished === false) return;
    const cells = [
      ['请求数', String(r.total || 0)],
      ['QPS', String(r.qps || 0)],
      ['平均', (r.avgMs || 0) + ' ms'],
      ['P50', (r.p50Ms || 0) + ' ms'],
      ['P95', (r.p95Ms || 0) + ' ms'],
      ['P99', (r.p99Ms || 0) + ' ms'],
      ['最慢', (r.maxMs || 0) + ' ms'],
      ['吞吐', (r.mbps || 0) + ' MB/s'],
      ['错误', String(r.errors || 0)],
    ];
    const grid = el('div', 'jsa-bench-grid');
    for (const [k, v] of cells) {
      const c = el('div', 'jsa-bench-cell');
      c.appendChild(el('div', 'jsa-bench-k', k));
      c.appendChild(el('div', 'jsa-bench-v', v));
      grid.appendChild(c);
    }
    result.appendChild(grid);
    const codes = Object.keys(r.statusCodes || {}).sort().map(k => k + ':' + r.statusCodes[k]).join(' · ');
    result.appendChild(el('div', 'jsa-note', '状态码 ' + (codes || '—')
      + ' · ' + (r.url || '') + ' · ' + (r.concurrency || 0) + ' 并发 / ' + (r.durationSec || 0) + ' 秒'
      + (r.canceled ? ' · 已提前停止' : '')));
  };

  const poll = async () => {
    try {
      const st = await api('/api/sitebench/status');
      if (!st) return;
      if (st.running) {
        progress.style.display = '';
        progress.textContent = '压测中… ' + (st.percent || 0) + '%（已完成 ' + (st.done || 0) + ' 次请求）';
        return;
      }
      clearInterval(jsaBenchTimer); jsaBenchTimer = 0;
      progress.style.display = 'none';
      runBtn.disabled = false; cancelBtn.disabled = true;
      if (st.result) paintResult(st.result);
    } catch (e) {
      clearInterval(jsaBenchTimer); jsaBenchTimer = 0;
      progress.style.display = 'none'; runBtn.disabled = false; cancelBtn.disabled = true;
    }
  };

  runBtn.addEventListener('click', async () => {
    const path = (pathIn.value || '').trim();
    if (!path.startsWith('/')) { toast('目标路径要以 / 开头', true); return; }
    runBtn.disabled = true; cancelBtn.disabled = false;
    progress.style.display = ''; progress.textContent = '正在启动…';
    try {
      const res = await fetch('/api/sitebench/start', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ site: cur.name, scheme: schemeIn.value, path,
          concurrency: parseInt(concIn.value, 10) || 10, durationSec: parseInt(durIn.value, 10) || 10 }),
      });
      const dd = await res.json().catch(() => ({}));
      if (dd.error) { toast(dd.error, true); runBtn.disabled = false; cancelBtn.disabled = true; progress.style.display = 'none'; return; }
      clearInterval(jsaBenchTimer);
      jsaBenchTimer = setInterval(poll, 500);
    } catch (e) {
      toast('启动失败：' + e.message, true);
      runBtn.disabled = false; cancelBtn.disabled = true; progress.style.display = 'none';
    }
  });

  cancelBtn.addEventListener('click', async () => {
    cancelBtn.disabled = true;
    try { await fetch('/api/sitebench/cancel', { method: 'POST' }); }
    catch (e) { /* 取消失败也就等自然结束 */ }
  });

  return card;
}

function renderSiteHome(body, d) {
  if (!body) return;
  const cur = jsaSelSite();
  // 左栏（站点列表）只有站点视图要；概览自己就是一张站点表。
  // 首次渲染不走 jsaPaint，所以这里也得管一次。
  const navEl0 = document.getElementById('jsaNav');
  if (navEl0) navEl0.classList.toggle('off', !cur.name);
  if (!cur.name) { renderSitesOverview(body); return; }

  // 改完端口 / 启停之后重新拉一次站点表，保留左边的选中，不整页刷新
  const refresh = async () => {
    try {
      const sd = await api('/api/sites');
      if (sd && sd.sites) { jsaSetSites(sd.sites); jsaPaint(); }
    } catch (e) { /* 拉不到就保持现状 */ }
  };

  /* 先清掉上一份：这个函数会被三条路径调用（打开页面、点左树切站点、
     改完端口刷新），清理只写在 jsaPaint 里就会漏 —— 打开页面后再点一下
     站点，屏幕上就并排出现两个同名站点。放这儿是幂等的，谁调都不会重复。 */
  body.querySelectorAll('.jsa-home').forEach((n) => n.remove());
  // 重渲染会换掉压测卡片的 DOM，旧卡片的轮询句柄必须一起清掉，否则
  // 两个 setInterval 同时跑、结果互相覆盖。
  if (jsaBenchTimer) { clearInterval(jsaBenchTimer); jsaBenchTimer = 0; }

  const box = el('div', 'jsa-home');

  const head = el('div', 'jsa-home-head');
  head.appendChild(el('i', 'jsa-site-curl' + (cur.running ? ' on' : '')));
  const t = el('div', 'jsa-home-title');
  t.appendChild(el('div', 'jsa-home-name', cur.name + (cur.main ? ' · 控制台' : '')));
  t.appendChild(el('div', 'jsa-home-addr',
    (cur.addr || '') + ' · ' + (cur.running ? '运行中'
      : (cur.error ? '未运行：' + cur.error : '未运行'))));
  head.appendChild(t);

  // 只有「当前页面所在端口的站点」才能读写它自己的脚本
  const isHome = String(cur.port) === String(location.port);

  const ops = el('div', 'jsa-home-ops');
  // 「打开站点」是显式动作：换端口意味着换一套会话与当前库，
  // 所以点左边只切视图，真要去那个站点得按这个按钮
  // 内容管理：进编辑器改脚本。以前是个光秃秃的铅笔小图标，小到没人注意 ——
  // 而这恰恰是这个页面最主要的去处，得用带文字的按钮。
  const editBtn = el('button', 'btn btn-sm jsa-editbtn');
  editBtn.type = 'button';
  editBtn.title = '内容管理：左边文件列表，右边编辑器';
  editBtn.setAttribute('aria-label', '内容管理');
  editBtn.innerHTML = '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><path d="M4 20h4l10-10a2.5 2.5 0 0 0-3.5-3.5L4.5 16.5 4 20z"></path><path d="M13.5 6.5l4 4"></path></svg><span>内容管理</span>';
  editBtn.addEventListener('click', () => openWorkspace('', isHome ? '' : cur.name));
  ops.appendChild(editBtn);

  if (!cur.main) {
    const ren = el('button', 'btn btn-sm', '重命名');
    ren.type = 'button';
    ren.title = '改名会一起搬脚本目录和回收站；端口不变';
    ren.addEventListener('click', async () => {
      const to = window.prompt('新站点名（小写字母 / 数字 / 下划线）', cur.name);
      if (!to || to === cur.name) return;
      ren.disabled = true;
      try {
        const res = await fetch('/api/sites?action=rename&name=' + encodeURIComponent(cur.name)
          + '&to=' + encodeURIComponent(to), { method: 'POST' });
        const dd = await res.json().catch(() => ({}));
        if (dd.error) { toast(dd.error, true); ren.disabled = false; return; }
        toast('站点已改名为 ' + to);
        jsaSel = to;
        await jsaReloadSites();
      } catch (e) { toast('改名失败：' + e.message, true); ren.disabled = false; }
    });
    ops.appendChild(ren);

    // v5 起控制台固定在专用站点（18000），不再提供「设为主站」：把网站站点
    // 提升为控制台会让端口语义倒退回「站点即控制台」，但 API 层仍保留
    // changemain 供配置文件/高级场景使用，UI 这里不再暴露。

    const clone = el('button', 'btn btn-sm', '克隆');
    clone.type = 'button';
    clone.title = '复制这个站点的配置和内容目录，建一个新站点';
    clone.addEventListener('click', async () => {
      const to = window.prompt('新站点名（小写字母 / 数字 / 下划线）', cur.name + '_copy');
      if (!to) return;
      const port = window.prompt('新端口', String(suggestSitePort(jsaSites)));
      if (!port) return;
      clone.disabled = true;
      try {
        const res = await fetch('/api/sites?action=clone&name=' + encodeURIComponent(cur.name)
          + '&to=' + encodeURIComponent(to) + '&port=' + encodeURIComponent(port), { method: 'POST' });
        const dd = await res.json().catch(() => ({}));
        if (dd.error) { toast(dd.error, true); clone.disabled = false; return; }
        toast(dd.hint || ('已克隆到 ' + to));
        await jsaReloadSites();
      } catch (e) { toast('克隆失败：' + e.message, true); clone.disabled = false; }
    });
    ops.appendChild(clone);
  }

  if (cur.running && String(cur.port) !== String(location.port)) {
    const open = el('button', 'btn btn-sm', '打开站点');
    open.type = 'button';
    open.title = '在浏览器里打开 http://' + cur.addr + '/';
    open.addEventListener('click', () => window.open('http://' + cur.addr + '/#jsapp', '_blank'));
    ops.appendChild(open);
  }
  if (!cur.main && cur.running !== undefined) {
    const b = el('button', 'btn btn-sm', cur.running ? '停止' : '启动');
    b.type = 'button';
    b.addEventListener('click', async () => {
      b.disabled = true;
      try {
        const res = await fetch('/api/sites?action=' + (cur.running ? 'stop' : 'start')
          + '&name=' + encodeURIComponent(cur.name), { method: 'POST' });
        const dd = await res.json().catch(() => ({}));
        if (dd.error) { toast(dd.error, true); b.disabled = false; return; }
        toast('站点 ' + cur.name + (cur.running ? ' 已停止' : ' 已启动'));
        await refresh();
      } catch (e) { toast('操作失败：' + e.message, true); b.disabled = false; }
    });
    ops.appendChild(b);
  }
  head.appendChild(ops);
  box.appendChild(head);


  /* 访问入口：一个端口底下住着两套东西，页面只写个地址的话，
     改 html 的人会以为自己在改接口，反之亦然。这里把两条路摊开写：
       /        静态首页（wwwroot/index.html，浏览器直接渲染）
       /app/... 服务端脚本（goja 执行） */
  const base = location.protocol + '//' + (cur.addr || '');
  const hasIndexHtml = (d.statics || []).some((x) => /(^|\/)wwwroot\/index\.html?$/i.test(x.path));
  const hasIndexJs = (d.scripts || []).some((x) => x.path === 'index.js');
  const entry = el('div', 'jsa-card jsa-entry');
  entry.appendChild(el('div', 'jsa-card-k', '访问入口'));
  const entryRow = (tag, href, hint) => {
    const row = el('div', 'jsa-entry-row');
    row.title = tag + '：' + hint;
    row.appendChild(el('span', 'jsa-entry-tag', tag));
    const a = document.createElement('a');
    a.href = href;
    a.target = '_blank';
    a.rel = 'noopener';
    a.className = 'jsa-entry-link';
    a.textContent = href.replace(/^https?:\/\//, '');
    row.appendChild(a);
    row.appendChild(el('span', 'jsa-entry-hint', hint));
    entry.appendChild(row);
  };
  if (hasIndexHtml) {
    entryRow('首页', base + '/', '静态 · wwwroot/index.html（浏览器渲染）');
  }
  if (hasIndexJs) {
    entryRow('脚本', base + '/app/index', '服务端 · index.js（goja 执行）');
  }
  if (!hasIndexHtml && !hasIndexJs) {
    entry.appendChild(el('div', 'jsa-card-sub', '还没有入口文件：新建 wwwroot/index.html（静态页）或 index.js（脚本）'));
  }

  const grid = el('div', 'jsa-home-grid');
  grid.appendChild(entry);

  // 端口（窄卡，和内容目录并排；内容目录是长路径，给它更宽的那格）
  const cPort = el('div', 'jsa-card jsa-card-port');
  cPort.appendChild(el('div', 'jsa-card-k', '端口'));
  if (cur.main) {
    cPort.appendChild(el('div', 'jsa-card-v', String(cur.port)));
    cPort.appendChild(el('div', 'jsa-card-sub', '跟「连接」页的控制台端口是同一个'));
  } else {
    const inp = document.createElement('input');
    inp.type = 'number';
    inp.min = '1';
    inp.max = '65535';
    inp.className = 'jsa-port';
    inp.value = String(cur.port || '');
    const save = el('button', 'btn btn-sm', '保存');
    save.type = 'button';
    save.addEventListener('click', async () => {
      const port = parseInt(inp.value, 10);
      if (!port || port < 1 || port > 65535) { toast('端口要在 1~65535 之间', true); return; }
      save.disabled = true;
      try {
        const res = await fetch('/api/sites?action=set&name=' + encodeURIComponent(cur.name)
          + '&port=' + port + '&remote=' + (cur.remote ? '1' : '0'), { method: 'POST' });
        const dd = await res.json().catch(() => ({}));
        if (dd.error) { toast(dd.error, true); save.disabled = false; return; }
        toast('已改到端口 ' + port);
        await refresh();
      } catch (e) { toast('保存失败：' + e.message, true); save.disabled = false; }
    });
    const row = el('div', 'jsa-card-edit');
    row.appendChild(inp);
    row.appendChild(save);
    cPort.appendChild(row);
    cPort.appendChild(el('div', 'jsa-card-sub', '改完立刻重开监听 · 主站点端口不在这里改'));
  }
  grid.appendChild(cPort);

  // 内容目录：新建站点时可以指定。这里显示真实路径，免得去 web/<名>/ 找了半天
  const cDir = el('div', 'jsa-card jsa-card-dir');
  cDir.appendChild(el('div', 'jsa-card-k', '内容目录'));
  const dirV = el('div', 'jsa-card-v jsa-card-path', cur.root || '');
  dirV.title = cur.root || '';
  cDir.appendChild(dirV);
  cDir.appendChild(el('div', 'jsa-card-sub', cur.dir
    ? '自定义目录（新建时指定；改名不跟着搬）'
    : '默认布局 · 脚本与 wwwroot 都在 web/' + cur.name + '/'));
  grid.appendChild(cDir);

  // 访问控制：可访问的库 / 默认库 / 远程 / 启用。
  // 这些原来是设置页「站点」页签里的字段 —— 站点既然是 JS 应用这个子系统的
  // 组成部分，配置就该跟着站点走，而不是散在整份全局配置表单里。
  const cAcc = el('div', 'jsa-card jsa-card-wide');
  cAcc.appendChild(el('div', 'jsa-card-k', '访问控制'));
  const mkField = (label, value, ph) => {
    const w = el('label', 'jsa-field');
    w.appendChild(el('span', 'jsa-field-k', label));
    const i = document.createElement('input');
    i.type = 'text';
    i.className = 'jsa-add-in';
    i.value = value;
    if (ph) i.placeholder = ph;
    w.appendChild(i);
    return { w, i };
  };
  const fDbs = mkField('可访问的库', (cur.allowDbs || []).join(', '), '* = 全部库（默认）；也可以写 blog, shop');
  const fDef = mkField('默认库', cur.defaultDB || '', '留空 = 全局默认库');
  // 两个字段铺开：整行均分，不再挤在左半边。标签在上、输入框在下 ——
  // 横排时标签 88px + 短输入框看着局促，竖排一来对齐、二来输入框能自然撑开。
  const fields = el('div', 'jsa-fields');
  fDbs.w.classList.add('jsa-field-stacked');
  fDef.w.classList.add('jsa-field-stacked');
  fDbs.i.classList.add('jsa-field-wide');
  fDef.i.classList.add('jsa-field-wide');
  fields.appendChild(fDbs.w);
  fields.appendChild(fDef.w);
  cAcc.appendChild(fields);
  // 告诉用户配置存哪：想直接改文件时不用猜，也不用担心两处改了互相覆盖。
  cAcc.appendChild(el('div', 'jsa-card-sub',
    '保存在站点目录的 db.js，直接改文件也即时生效。'));

  // 开关单独一行，和字段之间留分隔，别跟在输入框后面挤成一团
  const swRow = el('div', 'jsa-field-row');
  const rLab = el('label', 'jsa-check');
  const rIn = document.createElement('input');
  rIn.type = 'checkbox';
  rIn.checked = !!cur.remote;
  rLab.appendChild(rIn);
  rLab.appendChild(el('span', '', '远程访问（0.0.0.0）'));
  swRow.appendChild(rLab);
  let eIn = null;
  if (!cur.main) {
    const eLab = el('label', 'jsa-check');
    eIn = document.createElement('input');
    eIn.type = 'checkbox';
    eIn.checked = cur.enabled !== false;
    eLab.appendChild(eIn);
    eLab.appendChild(el('span', '', '启用'));
    swRow.appendChild(eLab);
  }
  cAcc.appendChild(swRow);
  // 「访问范围」原来另有一张卡，和这个复选框说的是同一件事（remote=true 就是
  // 0.0.0.0）。两处显示、一处能改，改完还得猜另一处跟没跟着变 —— 直接并到开关下面，
  // 监听地址就是开关的实时注脚。
  cAcc.appendChild(el('div', 'jsa-field-note',
    cur.remote ? '监听 0.0.0.0 —— 局域网可访问' : '监听 127.0.0.1 —— 只有本机能连'));

  const saveAcc = el('button', 'btn btn-sm', '保存访问控制');
  saveAcc.type = 'button';
  saveAcc.addEventListener('click', async () => {
    let q = '/api/sites?action=set&name=' + encodeURIComponent(cur.name)
      + '&allowDbs=' + encodeURIComponent(fDbs.i.value.replace(/[，、]/g, ','))
      + '&defdb=' + encodeURIComponent(fDef.i.value.trim())
      + '&remote=' + (rIn.checked ? '1' : '0');
    if (eIn) q += '&enabled=' + (eIn.checked ? '1' : '0');
    saveAcc.disabled = true;
    try {
      const res = await fetch(q, { method: 'POST' });
      const dd = await res.json().catch(() => ({}));
      if (dd.error) { toast(dd.error, true); saveAcc.disabled = false; return; }
      toast('访问控制已保存');
      await jsaReloadSites();
    } catch (e) { toast('保存失败：' + e.message, true); saveAcc.disabled = false; }
  });
  // 保存按钮右对齐：配置读起来是「从上到下填」，动作单独靠右成一行，
  // 不再和注脚堆在左边。删站点仍在这张卡的最底部（见下方 danger）。
  const accActions = el('div', 'jsa-acc-actions');
  accActions.appendChild(saveAcc);
  cAcc.appendChild(accActions);

  grid.appendChild(cAcc);

  // HTTPS：独立端口 + 证书管理。HTTP 端口照旧，关掉 HTTPS 不会让老书签失效。
  const cHttps = el('div', 'jsa-card jsa-card-wide jsa-https');
  cHttps.appendChild(el('div', 'jsa-card-k', 'HTTPS'));
  const hpIn = document.createElement('input');
  hpIn.type = 'number'; hpIn.min = '0'; hpIn.max = '65535';
  hpIn.className = 'jsa-port'; hpIn.value = String(cur.httpsPort || 0);
  const srcIn = document.createElement('select');
  srcIn.className = 'jsa-add-in';
  for (const [v, t] of [['ca', '系统根证书签发'], ['custom', '自有证书（上传）']]) {
    const o = document.createElement('option'); o.value = v; o.textContent = t; srcIn.appendChild(o);
  }
  srcIn.value = cur.certSource || 'ca';
  const hostIn = document.createElement('input');
  hostIn.type = 'text'; hostIn.className = 'jsa-add-in';
  hostIn.value = (cur.hosts || []).join(', ');
  hostIn.placeholder = 'localhost, 127.0.0.1, mysite.example.com';
  const fPort = el('label', 'jsa-field jsa-field-stacked');
  fPort.appendChild(el('span', 'jsa-field-k', 'HTTPS 端口（0 = 关闭）')); fPort.appendChild(hpIn);
  const fSrc = el('label', 'jsa-field jsa-field-stacked');
  fSrc.appendChild(el('span', 'jsa-field-k', '证书来源')); fSrc.appendChild(srcIn);
  const fHost = el('label', 'jsa-field jsa-field-stacked');
  fHost.appendChild(el('span', 'jsa-field-k', '域名 / Host 分流')); fHost.appendChild(hostIn);
  hostIn.title = '这个站点的域名，一字段两用：既是 HTTPS 证书 SAN，也是主站点端口按 Host 头分流的依据'
    + '（例如填 blog.example.com，访问该域名就进这个站点）。多个用逗号隔开；留空则不参与分流。';
  hostIn.classList.add('jsa-field-wide');
  const httpsFields = el('div', 'jsa-fields');
  httpsFields.appendChild(fPort); httpsFields.appendChild(fSrc); httpsFields.appendChild(fHost);
  cHttps.appendChild(httpsFields);

  /* SNI：一个站点绑多个域名时，每个域名可以各自一张证书（ca 签发 / custom 上传）。
     sniCfg 是「域名 → 来源」的可编辑副本，保存域名时序列化进 domainCerts。 */
  const sniCfg = {};
  for (const dc of (cur.domainCerts || [])) sniCfg[dc.host] = dc.source || 'ca';
  const sniOn = el('div', 'jsa-field-row');
  const sniLab = el('label', 'jsa-check');
  const sniIn = document.createElement('input');
  sniIn.type = 'checkbox';
  sniIn.checked = (cur.domainCerts || []).length > 0;
  sniIn.addEventListener('change', () => renderSNIRows());
  sniLab.appendChild(sniIn);
  sniLab.appendChild(el('span', '', '每个域名独立证书（SNI）'));
  sniOn.appendChild(sniLab);
  cHttps.appendChild(sniOn);
  cHttps.appendChild(el('div', 'jsa-field-note',
    '关闭时整站共用一张证书（上面的证书来源/域名即它的 SAN）。打开后，下面每个域名各自选来源、单独签发或上传。'));
  const sniList = el('div', 'jsa-sni-list');
  cHttps.appendChild(sniList);

  /* 强制 HTTPS：默认关。打开后 HTTP 端口上的 GET/HEAD 会 301 到 HTTPS 端口，
     带 body 的请求不动（301 会把方法和 body 吃掉）。
     没开 HTTPS 端口时它不生效 —— 后端会再判一次，这里直接禁用，免得留个假开关。 */
  const forceRow = el('div', 'jsa-field-row');
  const fLab = el('label', 'jsa-check');
  const fIn = document.createElement('input');
  fIn.type = 'checkbox';
  fIn.checked = !!cur.forceHttps;
  /* 端口一改就重算禁用状态：从 0 改成有效值时应立刻能勾，不必先保存一轮再回来
     （否则要点「保存」→ 卡片重绘 → 才能勾选 → 再保存一次）。改成 0 时把勾去掉，
     免得留一个勾着却用不了的框。 */
  const syncForceEnable = () => {
    const p = parseInt(hpIn.value, 10);
    const ok = !isNaN(p) && p > 0 && p <= 65535;
    fIn.disabled = !ok;
    fIn.title = ok ? '' : '要先填一个 HTTPS 端口，否则没有可跳转的目标';
    if (!ok) fIn.checked = false;
  };
  syncForceEnable();
  hpIn.addEventListener('input', syncForceEnable);
  fLab.appendChild(fIn);
  fLab.appendChild(el('span', '', '强制 HTTPS（HTTP 请求跳转到 HTTPS）'));
  forceRow.appendChild(fLab);
  cHttps.appendChild(forceRow);
  cHttps.appendChild(el('div', 'jsa-field-note',
    cur.forceHttps
      ? 'HTTP 端口上的页面访问会 301 到 HTTPS，并让浏览器记住（HSTS，24 小时）'
      : 'HTTP 与 HTTPS 两个端口各自可用，互不干扰'));

  const saveHttps = el('button', 'btn btn-sm', '保存域名 / HTTPS');
  saveHttps.type = 'button';
  saveHttps.addEventListener('click', async () => {
    const p = parseInt(hpIn.value, 10);
    if (isNaN(p) || p < 0 || p > 65535) { toast('HTTPS 端口要在 0~65535 之间', true); return; }
    const hosts = hostIn.value.replace(/[，、]/g, ',').split(',').map(x => x.trim()).filter(Boolean);
    // 把界面上每行的来源写回 sniCfg，再序列化成 domainCerts。
    sniList.querySelectorAll('[data-sni-host]').forEach(row => {
      const sel = row.querySelector('select');
      if (sel) sniCfg[row.getAttribute('data-sni-host')] = sel.value;
    });
    const domainCerts = sniIn.checked
      ? hosts.map(h => ({ host: h, source: sniCfg[h] || 'ca' }))
      : [];
    saveHttps.disabled = true;
    try {
      const res = await fetch('/api/sites?action=set&name=' + encodeURIComponent(cur.name)
        + '&httpsPort=' + p + '&certSource=' + encodeURIComponent(srcIn.value)
        + '&forceHttps=' + (fIn.checked && p > 0 ? '1' : '0')
        + '&hosts=' + encodeURIComponent(hosts.join(','))
        + '&domainCerts=' + encodeURIComponent(JSON.stringify(domainCerts)));
      const dd = await res.json().catch(() => ({}));
      if (dd.error) { toast(dd.error, true); saveHttps.disabled = false; return; }
      toast('域名与 HTTPS 设置已保存' + (p ? '（HTTPS 端口 ' + p + '）' : '（HTTPS 关闭）'));
      await refresh();
    } catch (e) { toast('保存失败：' + e.message, true); saveHttps.disabled = false; }
  });
  const issueBtn = el('button', 'btn btn-sm', '签发 / 更新证书');
  issueBtn.type = 'button';
  issueBtn.addEventListener('click', async () => {
    if (sniIn.checked) {
      toast('SNI 已开启：请用下面每个域名行里的「签发」按钮', true);
      return;
    }
    issueBtn.disabled = true;
    try {
      const res = await fetch('/api/tls', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: 'issue', site: cur.name,
          hosts: hostIn.value.split(',').map(x => x.trim()).filter(Boolean) }),
      });
      const dd = await res.json().catch(() => ({}));
      if (dd.error) { toast(dd.error, true); issueBtn.disabled = false; return; }
      toast('站点证书已签发');
      await refresh();
    } catch (e) { toast('签发失败：' + e.message, true); issueBtn.disabled = false; }
  });
  const httpsOps = el('div', 'jsa-acc-actions');
  httpsOps.appendChild(saveHttps); httpsOps.appendChild(issueBtn);
  cHttps.appendChild(httpsOps);

  // 自有证书：两个 textarea 贴 PEM，走 upload（私钥不回显，别指望这里能读回来）。
  // SNI 模式下改用每个域名行里的上传，不显示整站上传区。
  if (!sniIn.checked && (cur.certSource || 'ca') === 'custom') {
    const upCert = document.createElement('textarea');
    upCert.className = 'set-textarea'; upCert.rows = 3; upCert.placeholder = '-----BEGIN CERTIFICATE-----';
    const upKey = document.createElement('textarea');
    upKey.className = 'set-textarea'; upKey.rows = 3; upKey.placeholder = '-----BEGIN PRIVATE KEY-----';
    const fCert = el('label', 'jsa-field jsa-field-stacked');
    fCert.appendChild(el('span', 'jsa-field-k', '证书 PEM')); fCert.appendChild(upCert);
    const fKey = el('label', 'jsa-field jsa-field-stacked');
    fKey.appendChild(el('span', 'jsa-field-k', '私钥 PEM')); fKey.appendChild(upKey);
    const upRow = el('div', 'jsa-fields'); upRow.appendChild(fCert); upRow.appendChild(fKey);
    cHttps.appendChild(upRow);
    const upBtn = el('button', 'btn btn-sm', '上传自有证书');
    upBtn.type = 'button';
    upBtn.addEventListener('click', async () => {
      upBtn.disabled = true;
      try {
        const res = await fetch('/api/tls', {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ action: 'upload', site: cur.name, cert: upCert.value, key: upKey.value }),
        });
        const dd = await res.json().catch(() => ({}));
        if (dd.error) { toast(dd.error, true); upBtn.disabled = false; return; }
        toast('证书已保存'); await refresh();
      } catch (e) { toast('上传失败：' + e.message, true); upBtn.disabled = false; }
    });
    const upOps = el('div', 'jsa-acc-actions'); upOps.appendChild(upBtn); cHttps.appendChild(upOps);
  }

  // SNI 每行：域名 + 来源 + 证书状态 + 签发/上传按钮。行按已保存的域名生成；
  // 状态从 /api/tls 读（证书是材料、不在 /api/sites 里）。
  const renderSNIRows = () => {
    sniList.innerHTML = '';
    if (!sniIn.checked) {
      sniList.appendChild(el('div', 'jsa-field-note', '（SNI 关闭）'));
      return;
    }
    const hosts = (cur.domainCerts && cur.domainCerts.length)
      ? cur.domainCerts.map(d => d.host)
      : (cur.hosts || []);
    if (!hosts.length) {
      sniList.appendChild(el('div', 'jsa-field-note', '（先在上面填域名并保存，再为每个域名配证书）'));
      return;
    }
    for (const host of hosts) {
      const row = el('div', 'jsa-sni-row');
      row.setAttribute('data-sni-host', host);
      row.appendChild(el('span', 'jsa-sni-host', host));
      const sel = document.createElement('select');
      sel.className = 'jsa-add-in';
      for (const [v, t] of [['ca', '根 CA 签发'], ['custom', '自有证书']]) {
        const o = document.createElement('option'); o.value = v; o.textContent = t; sel.appendChild(o);
      }
      sel.value = sniCfg[host] || 'ca';
      row.appendChild(sel);
      const st = el('span', 'jsa-sni-status', '读取中…');
      row.appendChild(st);
      const act = el('button', 'btn btn-sm', '签发');
      act.type = 'button';
      act.addEventListener('click', async () => {
        const source = sel.value;
        act.disabled = true;
        try {
          if (source === 'custom') {
            // 展开该行的 PEM 输入（贴进去，私钥不回显）
            if (row.querySelector('.jsa-sni-pem')) { row.querySelector('.jsa-sni-pem').remove(); return; }
            const pem = el('div', 'jsa-sni-pem');
            const c = document.createElement('textarea'); c.className = 'set-textarea'; c.rows = 3;
            c.placeholder = '-----BEGIN CERTIFICATE-----';
            const k = document.createElement('textarea'); k.className = 'set-textarea'; k.rows = 3;
            k.placeholder = '-----BEGIN PRIVATE KEY-----';
            const up = el('button', 'btn btn-sm', '上传'); up.type = 'button';
            up.addEventListener('click', async () => {
              up.disabled = true;
              try {
                const res = await fetch('/api/tls', {
                  method: 'POST', headers: { 'Content-Type': 'application/json' },
                  body: JSON.stringify({ action: 'upload-domain', site: cur.name, host, cert: c.value, key: k.value }),
                });
                const dd = await res.json().catch(() => ({}));
                if (dd.error) { toast(dd.error, true); up.disabled = false; return; }
                toast('域名 ' + host + ' 的自有证书已保存'); await refresh();
              } catch (e) { toast('上传失败：' + e.message, true); up.disabled = false; }
            });
            pem.appendChild(c); pem.appendChild(k); pem.appendChild(up);
            row.parentNode.insertBefore(pem, row.nextSibling);
            act.disabled = false;
            return;
          }
          const res = await fetch('/api/tls', {
            method: 'POST', headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ action: 'issue-domain', site: cur.name, host }),
          });
          const dd = await res.json().catch(() => ({}));
          if (dd.error) { toast(dd.error, true); act.disabled = false; return; }
          toast('域名 ' + host + ' 的证书已签发'); await refresh();
        } catch (e) { toast('操作失败：' + e.message, true); act.disabled = false; }
      });
      row.appendChild(act);
      sniList.appendChild(row);
    }
    // 异步填状态
    fetch('/api/tls').then(r => r.json()).then(d => {
      const dom = (d.domains && d.domains[cur.name]) || {};
      sniList.querySelectorAll('[data-sni-host]').forEach(r => {
        const h = r.getAttribute('data-sni-host');
        const info = dom[h] || {};
        const span = r.querySelector('.jsa-sni-status');
        if (info.exists) span.textContent = (info.source === 'ca' ? '已签发' : '自有证书') + ' · 至 ' + info.notAfter;
        else if (info.error) span.textContent = '错误：' + info.error;
        else span.textContent = '未签发';
      });
    }).catch(() => {
      sniList.querySelectorAll('.jsa-sni-status').forEach(s => { s.textContent = '状态读取失败'; });
    });
  };
  renderSNIRows();

  const httpsNote = el('div', 'jsa-note');
  httpsNote.textContent = cur.httpsRunning
    ? 'HTTPS 正在监听 ' + (cur.httpsAddr || ('0.0.0.0:' + cur.httpsPort))
    : (cur.httpsError ? 'HTTPS 未启动：' + cur.httpsError
      : 'HTTPS 状态：' + (cur.httpsPort ? '已配置端口，等待证书就绪' : '未开启（独立端口，不影响 HTTP）'));
  cHttps.appendChild(httpsNote);
  grid.appendChild(cHttps);

  /* 站点信息铺开：入口 / 端口 / 内容目录 / 访问控制 / HTTPS。 */
  box.appendChild(grid);

  // 压测独占一整张通栏卡：字段多、结果表格宽，塞进 grid 会挤成一团。
  if (cur.running !== false) box.appendChild(buildBenchCard(cur));

  // 删除是危险动作：贴着访问控制卡底部用分隔线隔开。
  // 只从配置里移除，web/<name>/ 的脚本不动 —— 顺手删文件是不可逆的。
  if (!cur.main) {
    const danger = el('div', 'jsa-danger');
    const del = el('button', 'set-linkbtn', '删除这个站点…');
    del.type = 'button';
    del.title = '只从配置里移除；web/' + cur.name + '/ 里的脚本不会删';
    del.addEventListener('click', async () => {
      if (!window.confirm('从配置里删除站点 ' + cur.name + '？\n\n默认只删配置、保留脚本目录。')) return;
      // 可选清理：明确问一次，勾不勾由用户决定 —— 不默认删文件。
      const clean = window.confirm('要同时清理内容目录 web/' + cur.name + '/ 吗？\n\n'
        + '· 确定 = 目录移进回收站（可恢复），配置一并删除\n'
        + '· 取消 = 只删配置，文件原地保留');
      try {
        const res = await fetch('/api/sites?action=delete&name=' + encodeURIComponent(cur.name)
          + (clean ? '&cleanFiles=1' : ''), { method: 'POST' });
        const dd = await res.json().catch(() => ({}));
        if (dd.error) { toast(dd.error, true); return; }
        toast(dd.hint || ('站点 ' + cur.name + ' 已删除'));
        jsaSel = '';
        await jsaReloadSites();
      } catch (e) { toast('删除失败：' + e.message, true); }
    });
    danger.appendChild(del);
    // 放在访问控制卡的最下面，通栏、左对齐：危险操作和上面的「保存」动作
    // 分处两端（保存靠右、删除靠左），一眼能分清哪个是常规、哪个是不可逆。
    cAcc.appendChild(danger);
  }

  body.insertBefore(box, body.firstChild);
}

function renderJSApp(d) {
  // 带上「当前站点 · 地址」：脚本目录是 <数据目录>/web/<站点>/，只写路径看不出
  // 用的是哪个站点、跑在哪个端口 —— 这两件事恰恰是最常要确认的。
  const rootEl = document.getElementById('jsappRoot');
  if (rootEl) rootEl.textContent = '脚本目录：' + (d.webRoot || '未知');
  api('/api/sites').then(sd => {
    // 控制台专用站点不进站点管理：port 匹配不到它，cur 落到 {}（总览）。
    const sites = jsaVisibleSites(sd && sd.sites);
    const port = String(location.port || (location.protocol === 'https:' ? '443' : '80'));
    const cur = sites.find(x => String(x.port) === port) || {};
    // 站点名与端口在右边抬头里已经有了，副标题只留脚本目录 ——
    // 那是这行唯一别处看不到的信息（文件到底躺在哪个磁盘目录）。
    jsaSetSites(sites);
    jsaData = d;
    // 进来先落在「全部站点」：统计是所有站点合计的，放某站点下面会误导。
    if (jsaSel && !sites.some(x => x.name === jsaSel)) jsaSel = '';
    renderJSAppNav(d, sites);
    renderSiteHome(document.getElementById('jsappBody'), d);
  }).catch(() => renderJSAppNav(d, []));
  const o = d.overview || {};

  // ---- 顶部大数字 ----
  const errRate = o.calls ? (o.errors / o.calls) * 100 : 0;
  const kpis = el('div', 'jsa-kpis');
  // 「脚本」这张卡不进全局统计：后端给的是当前站点的脚本数，混在一排
  // 全局数字里会被读成「所有站点一共这么多脚本」。站点表里已有逐站数量。

  kpis.appendChild(kpi('累计调用', o.calls || 0, '本次启动以来'));
  kpis.appendChild(kpi('错误', o.errors || 0,
    o.calls ? (Math.round(errRate * 10) / 10) + '% 的请求失败' : '还没有请求', (o.errors || 0) > 0));
  kpis.appendChild(kpi('超时', o.timeouts || 0, '超过 ' + (o.timeoutSec || 5) + ' 秒被中断', (o.timeouts || 0) > 0));
  kpis.appendChild(kpi('平均耗时', msText(o.avgMs, o.calls),
    'P95 ' + msText(o.p95Ms, o.calls)));
  kpis.appendChild(kpi('最慢一次', msText(o.maxMs, o.calls), '单个请求'));
  const stat = el('div', 'jsa-stats');
  const trendEl = trendChart(d.trend);
  // 这块数字是进程级的（所有站点合计），站点页里它是隐藏的。
  // 原来靠上面的页面副标题交待口径，副标题去掉后挂在这里，离数字最近。
  stat.appendChild(el('div', 'jsa-stats-cap', '运行统计 · 所有站点合计'));
  stat.appendChild(kpis);
  stat.appendChild(trendEl);
  // 切到别的站点再切回来时要能复原这两块（节点被移走但没销毁）
  window.__jsaStatsNodes = { kpis: kpis, trend: trendEl };
  jsappBody.appendChild(stat);

  // 概览只回答"现在怎么样"：谁在报错、谁慢、刚才发生了什么。
  // 接口清单不在这里列 —— 那是工作区资源管理器的事，列在统计页会把
  // 仪表盘挤成一张目录表（也正是最初"页面看着很满"的原因之一）。
  const scripts = d.scripts || [];
  if (!scripts.length) {
    jsappBody.appendChild(el('div', 'jsa-empty',
      '还没有脚本。点右上「工作区」新建一个，或直接放一个 .js 进 ' + (d.webRoot || 'web/') + '。'));
  }

}

/* ───────────── 工作区 ───────────── */

const jswEl = {
  panel: document.getElementById('jsfilePanel'),
  tree: document.getElementById('jswTree'),
  tabs: document.getElementById('jswTabs'),
  editors: document.getElementById('jswEditors'),
  probCount: document.getElementById('jswProbCount'),
  probPop: document.getElementById('jswProbPop'),
  trashPop: document.getElementById('jswTrashPop'),
  sideFoot: document.getElementById('jswSideFoot'),
  path: document.getElementById('jsfilePath'),
  meta: document.getElementById('jsfileMeta'),
};

// jsfileCM 是"当前活动标签的编辑器"。旧代码与 tools/ui_check.js 都按这个名字取，
// 所以它始终指向活动标签 —— 换标签就换指向，不留第二份。
let jsfileCM = null;

const jsw = {
  tabs: [],            // [{path, cm, etag, dirty, error, view, size, mtime, canEdit, timer}]
  active: '',
  scripts: [],         // 清单（含 summary/size/mtime）
  dirs: [],
  canEdit: true,
  collapsed: {},       // 目录折叠状态
  runOut: null,        // 最近一次结果（两类标签共用；新窗口按钮用它）
  host: '',            // 站点根，显示用
};

// 两类结果标签（伪路径，不会和真实脚本撞名），各自全局复用一个：
//  · API 结果：脚本/接口返回的 JSON / 文本，带请求栏（方法/查询串/正文）。
//  · 界面预览：静态网页（wwwroot/*.html）的真实页面，iframe，不带请求栏。
// 分开设的原因：二者长在同一条状态栏里会互相覆盖，且「状态说 index.js、
// 页面却是首页」对不上号。现在各看各的，也能并存对照。
const JSW_RESULT_PATH = '__run_result__';   // API 结果（沿用旧路径，减少兼容改动）
const JSW_VIEW_PATH = '__web_preview__';    // 界面预览

function jswTab(path) {
  return jsw.tabs.find((t) => t.path === path) || null;
}

// 站点根目录的 db.js 是库配置：它出现在文件树里、能打开能编辑能保存，
// 但不是接口脚本（/app/db 不存在），所以「运行」这条路要堵死。
// 只认根目录 —— 子目录里同名的 db.js 是普通模块，照常能跑。
function jswIsConfig(path) {
  return (path || '') === 'db.js';
}

// 「运行」按钮当前该作用到哪个文件。
//
// 打开静态首页（wwwroot/index.html）会自动预览，并把只读的「运行结果」标签
// 激活（canEdit=false）。若直接拿 jsw.active 判断，运行按钮就会被误置灰，
// 点了还只会提示"切回脚本文件"——用户明明选的是 index.html，只是预览顺手
// 占了前台标签而已。结果标签本身没有"再运行一次"的意义，但它对应一次真实
// 运行：这时运行按钮的语义是"重跑产生这份结果的文件"，回退到 runOut.path。
function jswRunSource() {
  const t = jswTab(jsw.active);
  if (t && t.isResult) {
    // 两类结果标签都记着自己那次运行的源文件；没记到才退回全局最近一次。
    const last = (t.sourcePath || (jsw.runOut && jsw.runOut.path));
    return (last && !jswIsConfig(last)) ? last : '';
  }
  return t ? t.path : '';
}

// wwwroot 下是浏览器直接吃的静态文件，按扩展名走前端模式 + 前端标准提示；
// 其他 .js 仍是 gojs 脚本，保持原来的 db / Response 那套补全。
function jswFrontendKind(path) {
  const p = String(path || '').toLowerCase();
  if (!/^wwwroot\//.test(p)) return '';
  if (/\.html?$/.test(p)) return 'html';
  if (/\.css$/.test(p)) return 'css';
  if (/\.js$/.test(p)) return 'javascript';
  return '';
}
function jswEditorMode(path) {
  const kind = jswFrontendKind(path);
  if (kind === 'html') return 'text/html';
  if (kind === 'css') return 'text/css';
  if (kind === 'javascript') return 'javascript';
  return 'gojs';
}
function jsHintOptions(path) {
  const kind = jswFrontendKind(path);
  return {
    hint: (cm) => kind
      ? (window.FrontendHint ? window.FrontendHint.complete(cm, kind) : null)
      : (window.GojsHint ? window.GojsHint.complete(cm) : null),
    completeSingle: false,
    completeOnSingleClick: true,
  };
}

// askConfirm 是一个轻量确认框（不要求手打名字）。
// 危险操作走 confirmDanger（删表/清库那套），这里只用于"知道一下"。
function askConfirm(opt) {
  const modal = document.getElementById('askModal');
  if (!modal.classList.contains('hidden')) return Promise.resolve(false); // 别重复弹
  document.getElementById('askTitle').textContent = opt.title || '确认';
  const desc = document.getElementById('askDesc');
  desc.textContent = opt.desc || '';
  desc.style.whiteSpace = 'pre-wrap'; // 长 diff / 文件清单能正常换行
  const list = document.getElementById('askList');
  list.innerHTML = '';
  for (const line of (opt.lines || [])) {
    const li = document.createElement('li');
    li.textContent = line;
    list.appendChild(li);
  }
  list.classList.toggle('hidden', !(opt.lines || []).length);
  const ok = document.getElementById('askOk');
  const cancel = document.getElementById('askCancel');
  ok.textContent = opt.okText || '继续';
  ok.classList.toggle('btn-danger', opt.danger !== false);
  ok.classList.toggle('btn-primary', opt.danger === false);
  cancel.textContent = opt.cancelText || '取消';
  modal.classList.remove('hidden');
  ok.focus();

  return new Promise((resolve) => {
    let done = false;
    const finish = (v) => {
      if (done) return;
      done = true;
      document.removeEventListener('keydown', onKey, true);
      modal.removeEventListener('click', onMask);
      modal.classList.add('hidden');
      ok.removeEventListener('click', onOk);
      cancel.removeEventListener('click', onCancel);
      document.getElementById('askClose').removeEventListener('click', onCancel);
      resolve(v);
    };
    const onOk = () => finish(true);
    const onCancel = () => finish(false);
    const onKey = e => {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); finish(false); }
      else if (e.key === 'Enter') { e.preventDefault(); e.stopPropagation(); finish(true); }
    };
    const onMask = e => { if (e.target === modal) finish(false); }; // 点遮罩算取消
    document.addEventListener('keydown', onKey, true);
    modal.addEventListener('click', onMask);
    ok.addEventListener('click', onOk);
    cancel.addEventListener('click', onCancel);
    document.getElementById('askClose').addEventListener('click', onCancel);
  });
}

/* ---- 编辑页的「当前站点」 ----
   副站点没有自己的控制台（8081 的 / 只回一句站点名），所以它的脚本由主站点
   的控制台代劳：请求带 ?site=<名>，后端按名取目录。jswSite 为空表示
   「就是当前端口这个站点」，普通请求不用带参数。 */
let jswSite = '';

// jsaUrl 只负责拼查询串（给 fetch 用）；jsaApi 是「带站点的 api()」。
function jsaUrl(u) {
  if (!jswSite) return u;
  return u + (u.indexOf('?') >= 0 ? '&' : '?') + 'site=' + encodeURIComponent(jswSite);
}

function jsaApi(u, body, signal) {
  return api(jsaUrl(u), body, signal);
}

// 编辑页左上的只读「当前站点」徽标。要回答的是「我在改哪个站点的脚本」：
// 代管站点（jswSite 非空）直接用它的名字；本站按当前端口从站点表反查。
// 地址一起显示，避免主站代管时 default 端口却改着别的站点还看不出来。
function jswUpdateSiteBadge() {
  const nameEl = document.getElementById('jswHeadSiteName');
  const boxEl = document.getElementById('jswHeadSite');
  if (!nameEl || !boxEl) return;
  let site = null;
  if (jswSite) {
    site = jsaSites.find(x => x.name === jswSite);
  } else {
    const port = String(location.port || (location.protocol === 'https:' ? '443' : '80'));
    site = jsaSites.find(x => String(x.port) === port);
  }
  // 控制台站点（main）被 jsaVisibleSites 过滤，端口反查不到它；
  // 退回从脚本目录 web/<站点>/ 的末段取真实站点名，绝不笼统显示「本站」。
  let dirName = '';
  if (jsw.host) {
    const m = String(jsw.host).replace(/\\/g, '/').replace(/\/+$/, '').split('/');
    dirName = m[m.length - 1] || '';
  }
  const name = (site && site.name) || jswSite || dirName || '本站';
  const addr = (site && site.addr) || '';
  nameEl.textContent = name;
  boxEl.title = '当前内容管理：' + name + (addr ? '（' + addr + '）' : '');
}

// openWorkspace 是「进编辑页」的统一入口：可选带一个要打开的文件。
//
// 原来这里先弹一句「进入工作区」确认。入口收敛成站点主页的「内容」卡之后，
// 点它就是明确的「我要改脚本」，再确认一次是重复劳动；文案还叫「工作区」，
// 只会让人以为还有另一个工作区。提醒的价值（保存即生效）留在编辑页里，
// 不用每次拦一道。
async function openWorkspace(path, site) {
  // site 为空 = 当前端口那个站点；带名字 = 由主站点代管别的站点
  jswSite = site || '';
  jswUpdateSiteBadge();
  toggleMonitor(false);
  if (!settingsPanel.classList.contains('hidden')) closeSettings(true);
  jsappPanel.classList.add('hidden');
  jswEl.panel.classList.remove('hidden');
  syncTopNav();

  await jswRefresh(false);
  // refresh 后 jsw.host 才是本次站点的 webRoot：控制台站点端口反查不到，
  // 靠它把徽标兜底成真实站点名（如 console）。
  jswUpdateSiteBadge();
  if (path) {
    await jswOpen(path);
  } else if (jsw.active) {
    jswActivate(jsw.active);
  } else {
    jswRenderTabs();
    jswRenderEditorEmpty();
  }
  jswRefreshProblems();
  // AI 面板据此刷新模型配置状态（本文件不直接依赖 ai.js，松耦合）
  window.dispatchEvent(new Event('jsw:workspace-open'));
}

// 专注模式：藏起顶栏、资源管理器与底部面板，编辑器占满窗口。
// 只动一个 html 属性，CSS 一条规则收放 —— 这样切回来时布局与滚动位置都不用重算。
function jswZen() {
  return document.documentElement.dataset.jswZen === '1';
}

function jswSetZen(on) {
  if (on) document.documentElement.dataset.jswZen = '1';
  else delete document.documentElement.dataset.jswZen;
  const btn = document.getElementById('btnJSFileZen');
  if (btn) {
    btn.textContent = on ? '退出专注' : '专注';
    btn.classList.toggle('on', on);
  }
  // 尺寸变了，CodeMirror 得重量一次（否则可见行数算错、光标错位）
  requestAnimationFrame(() => {
    for (const t of jsw.tabs) if (t.cm) t.cm.refresh();
  });
}

function closeWorkspace() {
  const dirty = jsw.tabs.filter((t) => t.dirty);
  if (dirty.length && !confirm('还有 ' + dirty.length + ' 个文件没保存，确定关闭？')) return;
  jswSetZen(false);
  jswEl.panel.classList.add('hidden');
  // 退出编辑页就把「代管站点」清掉，否则下次从 default 进来还会带着
  // 上一个站点的 ?site=，看到的是别人的脚本。
  jswSite = '';
  syncTopNav();
  // 回概览：脚本可能改过，统计也可能变了
  openJSApp();
}

// jswRefresh 重新拉清单（树与"上次改动时间"都靠它）。
// 不重建已打开的标签 —— 那会把没保存的内容冲掉。
async function jswRefresh(rerender = true) {
  let d;
  try {
    d = await jsaApi('/api/jsapp');
  } catch (e) {
    toast('读取脚本清单失败：' + e.message, true);
    return;
  }
  if (d.error) {
    toast(d.error, true);
    return;
  }
  jsw.scripts = d.scripts || [];
  jsw.statics = d.statics || [];
  jsw.dirs = d.dirs || [];
  jsw.host = d.webRoot || '';
  jsw.canEdit = true;
  if (rerender) {
    jswRenderTree();
    jswRenderTabs();
    jswSyncHead();
  } else {
    jswRenderTree();
  }
}

/* ---- 文件树 ---- */

function buildTree(files, dirs) {
  const root = { name: 'web', path: '', kids: [], files: [] };
  const byPath = { '': root };
  for (const dir of (dirs || [])) {
    const parent = dir.indexOf('/') >= 0 ? dir.slice(0, dir.lastIndexOf('/')) : '';
    const node = { name: dir.slice(dir.lastIndexOf('/') + 1), path: dir, kids: [], files: [] };
    (byPath[parent] || root).kids.push(node);
    byPath[dir] = node;
  }
  for (const sc of (files || [])) {
    const parent = sc.path.indexOf('/') >= 0 ? sc.path.slice(0, sc.path.lastIndexOf('/')) : '';
    (byPath[parent] || root).files.push(sc);
  }
  return root;
}

// 静态文件的目录清单从路径里现推（后端只给文件，不给目录）
function staticDirs(files) {
  const set = new Set();
  for (const f of files) {
    const parts = f.path.split('/');
    for (let i = 1; i < parts.length; i++) set.add(parts.slice(0, i).join('/'));
  }
  return [...set].sort();
}

function jswRenderTree() {
  const box = jswEl.tree;
  box.innerHTML = '';

  /* 两类文件在同一个编辑器里，但跑的地方不一样：
       后端文件 —— 服务端 gojs 执行，访问 /app/<路径>
       前端文件 —— 原样发给浏览器，访问 /<路径>
     标题用「后端/前端」讲清跑在哪边，? 里再写准具体路径与例外：
     db.js 是库配置、lib/ 是模块，都不是接口；wwwroot/ 里也不只有代码，
     图片等资源同样在这里。以前叫「脚本/静态文件」，有人把 wwwroot 下的
     JS 当后端脚本改，补全跑偏就是这个误解引起的。 */
  /* 每段 = 标题 + 自己的滚动区；两段各占一半高度。
     helpOnly：说明收到「?」后面，默认不占地方（静态段的那句太长，
     常驻会把整个树往下推）。点一下展开，再点收起，hover 也有原生提示。 */
  const section = (title, hint, helpOnly) => {
    const group = el('div', 'jsw-group');
    const sec = el('div', 'jsw-sec');
    const row = el('div', 'jsw-sec-row');
    row.appendChild(el('div', 'jsw-sec-title', title));

    const hintEl = el('div', 'jsw-sec-hint' + (helpOnly ? ' hidden' : ''), hint);
    if (helpOnly) {
      const help = el('button', 'jsw-help', '?');
      help.type = 'button';
      help.title = hint;
      help.setAttribute('aria-label', hint);
      help.setAttribute('aria-expanded', 'false');
      help.addEventListener('click', (e) => {
        e.stopPropagation();
        const open = hintEl.classList.contains('hidden');
        hintEl.classList.toggle('hidden', !open);
        help.setAttribute('aria-expanded', open ? 'true' : 'false');
      });
      row.appendChild(help);
    }
    sec.appendChild(row);
    if (hint) sec.appendChild(hintEl);
    group.appendChild(sec);

    const list = el('div', 'jsw-group-list');
    group.appendChild(list);
    box.appendChild(group);
    return list;
  };

  const walk = (node, depth, target, pinConfig) => {
    const host = target || box;
    const pad = 8 + depth * 12;

    // 文件行抽成函数：db.js 要提到整棵树最前（连目录之前），
    // 后面正常遍历时就得跳过它，不然会画两遍。
    const renderFile = (f) => {
      const tab = jswTab(f.path);
      const row = el('div', 'jsw-node jsw-file' + (jsw.active === f.path ? ' on' : ''));
      // 缩进和目录行用同一个 pad：文件与子目录都是这个节点的子项，必须同列。
      // 这里原来写的是 pad + 12 —— 于是「api 下的 js」比「api 下的 users 目录」
      // 低一整级，看上去像那些文件被塞进了某个看不见的子目录里。
      row.style.paddingLeft = pad + 'px';
      row.appendChild(el('span', 'jsw-caret', ''));
      const fname = f.path.slice(f.path.lastIndexOf('/') + 1);
      row.appendChild(el('span', 'jsw-name', fname));
      // 文件名里的 [xxx] 是动态路由（[id].js → /app/api/users/[id]）。
      // 光看 [id].js 像误建的文件名，旁边标一个 :id 就明白是路径参数了。
      const dyn = fname.match(/^\[(.+)\]\.js$/);
      if (dyn) {
        row.appendChild(el('span', 'jsw-param', ':' + dyn[1]));
        row.title = f.url + '\n文件名里的 [' + dyn[1] + '] 是路径参数'
          + (f.summary ? '\n' + f.summary : '');
      } else {
        row.title = f.url + (f.summary ? '\n' + f.summary : '');
      }
      // lib/ 下的是模块：不挂路由，别照着 URL 去访问
      if (f.module) {
        row.appendChild(el('span', 'jsw-mod', '模块'));
        row.title = f.path + '\n模块文件：给 require 用，不挂路由（/app/lib/... 会 404）'
          + (f.summary ? '\n' + f.summary : '');
      }
      // db.js 是站点库配置：列在文件树里让人能改，但标出来它不是接口脚本，
      // 免得悬停看到 /app/db 这个不存在的地址还以为能访问。
      if (jswIsConfig(f.path)) {
        row.appendChild(el('span', 'jsw-mod', '配置'));
        row.title = f.path + '\n库配置：编辑保存后下一次请求就生效（不是接口脚本，不能运行）';
      }
      if (tab && tab.dirty) row.appendChild(el('span', 'jsw-dot', '●'));
      row.addEventListener('click', () => jswOpen(f.path));
      row.addEventListener('contextmenu', (ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        jswNodeMenu(ev, f.path, false);
      });
      host.appendChild(row);
    };

    // db.js 决定本站能访问哪些库，比任何脚本都该先看到：提到后端文件段顶端，
    // 排在 api/、lib/ 这些目录之前。只有根层的真配置享受这个待遇 ——
    // 子目录里的同名文件是普通模块（见 jswIsConfig），静态段也不参与。
    const pinned = pinConfig && depth === 0
      ? node.files.filter((f) => jswIsConfig(f.path)) : [];
    for (const f of pinned) renderFile(f);

    for (const kid of node.kids) {
      const row = el('div', 'jsw-node jsw-dir');
      row.style.paddingLeft = pad + 'px';
      const open = !jsw.collapsed[kid.path];
      row.appendChild(el('span', 'jsw-caret', open ? '▾' : '▸'));
      row.appendChild(el('span', 'jsw-name', kid.name));
      row.addEventListener('click', () => {
        jsw.collapsed[kid.path] = open;
        jswRenderTree();
      });
      row.addEventListener('contextmenu', (ev) => {
        // 必须 stopPropagation：app.js 在 document 上挂了"非编辑器区域右键一律
        // preventDefault + 关菜单"，冒上去会把刚弹出来的菜单立刻收掉（踩过一次，
        // 表现就是"右键没反应"）。
        ev.preventDefault();
        ev.stopPropagation();
        jswNodeMenu(ev, kid.path, true);
      });
      host.appendChild(row);
      if (open) walk(kid, depth + 1, host);
    }
    for (const f of node.files) {
      if (pinned.indexOf(f) >= 0) continue; // 已经画在树顶了
      renderFile(f);
    }
  };

  const scriptList = section('后端文件',
    '服务端 gojs 脚本，访问 /app/ 下的路径；db.js 是库配置、lib/ 是模块，都不算接口', true);
  walk(buildTree(jsw.scripts, jsw.dirs), 0, scriptList, true);
  if (!jsw.scripts.length && !jsw.dirs.length) {
    scriptList.appendChild(el('div', 'jsa-empty', '还没有后端文件。右上角 + 新建一个。'));
  }

  const statics = jsw.statics || [];
  const staticList = section('前端文件',
    '原样发给浏览器，访问 /wwwroot/ 下的路径（含图片等资源；/ 默认给 index.html）', true);
  if (statics.length) {
    walk(buildTree(statics, staticDirs(statics)), 0, staticList);
  } else {
    staticList.appendChild(el('div', 'jsa-empty', '还没有前端文件（放一个 index.html 就是站点首页）。'));
  }
  // 侧栏只有 232px：字写长了会折成两行，反而看不清
  jswEl.sideFoot.textContent = jsw.scripts.length + ' 后端文件'
    + (jsw.dirs.length ? ' · ' + jsw.dirs.length + ' 目录' : '')
    + ' · 右键操作';
  jswEl.sideFoot.title = '右键文件或目录：新建 / 重命名 / 移动 / 删除';
}

/* ---- 标签页 ---- */

function jswRenderTabs() {
  const box = jswEl.tabs;
  box.innerHTML = '';
  for (const t of jsw.tabs) {
    const tab = el('div', 'jsw-tab' + (t.path === jsw.active ? ' on' : ''));
    tab.classList.toggle('jsw-tab-result', !!t.isResult);
    const viewTab = t.path === JSW_VIEW_PATH;
    const name = viewTab ? '界面预览'
      : (t.isResult ? '运行结果' : t.path.slice(t.path.lastIndexOf('/') + 1));
    tab.appendChild(el('span', 'jsw-tab-name', name));
    if (t.dirty) tab.appendChild(el('span', 'jsw-tab-dot', '●'));
    const x = el('button', 'jsw-tab-x', '×');
    x.type = 'button';
    x.title = '关闭（Ctrl+W）';
    x.addEventListener('click', (ev) => {
      ev.stopPropagation();
      jswCloseTab(t.path);
    });
    tab.appendChild(x);
    tab.addEventListener('click', () => jswActivate(t.path));
    // 右键 tab：关闭当前 / 关闭其他 / 关闭全部（批量确认合并成一次）
    tab.addEventListener('contextmenu', (ev) => {
      ev.preventDefault();
      ev.stopPropagation();
      if (jsw.active !== t.path) jswActivate(t.path);
      showCtxMenu(ev.clientX, ev.clientY, jswTabMenuItems(t.path));
    });
    tab.title = t.isResult
      ? (viewTab ? '界面预览（静态网页真实页面，关闭即丢弃）' : '运行结果（关闭即丢弃，不改变脚本）')
      : t.path;
    box.appendChild(tab);
  }
  if (!jsw.tabs.length) {
    box.appendChild(el('div', 'jsw-tab-empty', '没有打开的文件'));
  }
  // 栏尾按钮：一键「关闭其他 / 关闭全部」，不必逐个点 ×
  const closeBtn = el('button', 'jsw-tabs-close', '关闭');
  closeBtn.type = 'button';
  closeBtn.title = '关闭其他标签 / 关闭全部（也可在标签上右键）';
  closeBtn.disabled = jsw.tabs.length === 0;
  closeBtn.addEventListener('click', (ev) => {
    ev.stopPropagation();
    const r = closeBtn.getBoundingClientRect();
    showCtxMenu(r.left, r.bottom + 2, jswTabMenuItems(jsw.active));
  });
  box.appendChild(closeBtn);
}

// tab 右键 / 栏尾按钮共用的菜单项
function jswTabMenuItems(path) {
  const others = jsw.tabs.length > 1;
  return [
    { label: '关闭', hint: 'Ctrl+W', run: () => jswCloseTab(path) },
    { label: '关闭其他', disabled: !others, run: () => jswCloseTabs(path) },
    { sep: true },
    { label: '关闭全部', danger: true, disabled: jsw.tabs.length === 0, run: () => jswCloseTabs(null) },
  ];
}

function jswRenderEditorEmpty() {
  const old = jswEl.editors.querySelector('.jsw-welcome');
  if (old) old.remove();
  // 空状态只说三件事：点哪个、怎么存、右键能做什么。
  // 原来还印了完整磁盘路径，一行占半屏，没人需要看。
  const box = el('div', 'jsw-welcome');
  box.appendChild(el('div', 'jsw-welcome-title', '工作区'));
  box.appendChild(el('div', 'jsw-welcome-body',
    '从左边点开一个文件 · Ctrl+S 保存 · 右键可新建 / 改名 / 删除'));
  jswEl.editors.appendChild(box);
}

/* ---- 编辑器：一个标签一个 CodeMirror 实例 ---- */

function jswCreateEditor(tab) {
  const pane = document.createElement('div');
  pane.className = 'jsw-ed';
  pane.dataset.path = tab.path;
  const ta = document.createElement('textarea');
  ta.spellcheck = false;
  ta.setAttribute('autocapitalize', 'off');
  ta.setAttribute('autocomplete', 'off');
  pane.appendChild(ta);
  jswEl.editors.appendChild(pane);

  const cm = CodeMirror.fromTextArea(ta, {
    mode: jswEditorMode(tab.path),
    theme: 'godb',
    lineNumbers: true,
    lineWrapping: false,
    indentUnit: 2,
    tabSize: 2,
    readOnly: !tab.canEdit,
    placeholder: '（空文件）',
    hintOptions: jsHintOptions(tab.path),
    extraKeys: {
      'Ctrl-Space': 'autocomplete',
      'Ctrl-S': () => { jswSave(tab.path); return false; },
      'Cmd-S': () => { jswSave(tab.path); return false; },
      'Ctrl-Enter': () => { jswRun(tab.path); return false; },
      'Cmd-Enter': () => { jswRun(tab.path); return false; },
      'Ctrl-W': () => { jswCloseTab(tab.path); return false; },
      'Cmd-W': () => { jswCloseTab(tab.path); return false; },
      // 跳到定义的历史：覆盖 CM 默认的 Ctrl+←/→（按词移动）。Ctrl+单击跳定义在
      // JumpNav.attach 里挂；这两个键走同一份 back/forward 栈，跨文件也能退回。
      'Ctrl-Left': () => { if (window.JumpNav) JumpNav.back(); return true; },
      'Ctrl-Right': () => { if (window.JumpNav) JumpNav.forward(); return true; },
      'Cmd-Left': () => { if (window.JumpNav) JumpNav.back(); return true; },
      'Cmd-Right': () => { if (window.JumpNav) JumpNav.forward(); return true; },
    },
  });
  // 悬停说明只服务 gojs；前端文件里别拿 db/Response 的语义去解释 CSS/HTML。
  cm.jswFrontendKind = jswFrontendKind(tab.path);

  // 打字就弹补全：前端文件认 < : . - 和字母（标签/属性/取值/选择器）；
  // gojs 仍是正在写的词、刚打完的点号、注解里的引号。空格/逗号/括号之后不弹 ——
  // 那会儿弹出来只会挡住下一行代码。
  cm.on('inputRead', (c, ch) => {
    if (c.state.completionActive) return;
    const typed = (ch.text || []).join('');
    const last = typed.slice(-1);
    if (cm.jswFrontendKind) {
      if (!/[A-Za-z_<:.-]/.test(last)) return;
      c.showHint(jsHintOptions(tab.path));
      return;
    }
    if (!/[A-Za-z_$."]/.test(last)) return;
    const cur = c.getCursor();
    const before = c.getLine(cur.line).slice(0, cur.ch);
    if (!/GojsSchema\s*\[\s*"[^"]*$/.test(before)) {
      if (last === '.') {
        if (!/[A-Za-z0-9_$)\]}"']$/.test(before.slice(0, -1))) return;
      } else if (!/(^|[^\w$"])[A-Za-z_$][\w$]*$/.test(before)) {
        return;
      }
    }
    c.showHint(jsHintOptions(tab.path));
  });
  attachHover(cm);
  if (window.JumpNav) window.JumpNav.attach(cm, tab); // Ctrl+单击跳到定义

  // 右键菜单必须绑在**这个**实例的 wrapper 上并 stopPropagation：
  // app.js 在 document 上挂了「目标是 .CodeMirror 就弹 SQL 编辑器菜单」，
  // 而这里的编辑器也是 .CodeMirror —— 不拦就会出现「在 JS 里右键，弹出
  // 插入建表模板 / 清空 SQL」，点一下清空还会把主编辑区的 SQL 抹掉。
  cm.getWrapperElement().addEventListener('contextmenu', (ev) => {
    ev.preventDefault();
    ev.stopPropagation();
    jswEditorMenu(cm, tab, ev);
  });

  cm.on('change', () => {
    if (!tab.canEdit || tab.loading) return;
    if (!tab.dirty) {
      tab.dirty = true;
      jswRenderTabs();
      jswRenderTree();
      jswSyncHead();
    }
    // 300ms 防抖：边打字边验，但不至于每敲一个键发一次请求。
    // 静态文件（html/css）不跑脚本检查 —— 拿 JS 的规矩去校验 HTML 只会报一堆假错。
    clearTimeout(tab.timer);
    if (/\.js$/.test(tab.path)) tab.timer = setTimeout(() => jswCheck(tab.path), 300);
  });

  tab.cm = cm;
  tab.pane = pane;
  return cm;
}

async function jswOpen(path) {
  if (path === jsw.active) return;
  let tab = jswTab(path);
  if (tab) {
    jswActivate(path);
    return;
  }

  jswEl.panel.classList.remove('hidden');
  let d;
  try {
    d = await jsaApi('/api/jsapp/file?path=' + encodeURIComponent(path));
  } catch (e) {
    toast('读取失败：' + e.message, true);
    return;
  }
  if (d && d.error && d.content === undefined) {
    toast(d.error, true);
    return;
  }

  const welcome = jswEl.editors.querySelector('.jsw-welcome');
  if (welcome) welcome.remove();

  tab = {
    path: d.path || path,
    etag: d.etag || '',
    dirty: false,
    // 只有 .js 会有语法错误：后端对 HTML 也尝试解析，那份 error 存进来
    // 会让「问题 N」一直亮着，点开却什么都没有
    error: /\.js$/i.test(d.path || path) ? (d.error || null) : null,
    view: d,
    size: d.size || 0,
    mtime: d.mtime || '',
    canEdit: !!d.canEdit,
    loading: true,
    timer: 0,
  };
  jsw.tabs.push(tab);
  const cm = jswCreateEditor(tab);
  cm.setValue(d.content || '');
  cm.clearHistory();
  cm.setCursor({ line: 0, ch: 0 });
  tab.loading = false;

  jswActivate(tab.path);
  // 只有 .js 才有"语法错误"这回事：后端对 HTML/CSS 也会尝试按 JS 解析，
  // 报出来的 "意外的 <" 是假错，别摆到问题面板上吓人。
  if (d.error && /\.js$/.test(tab.path)) {
    jswMarkError(tab, d.error.line);
    jswRefreshProblems();
  }
  const broken = (d.modules || []).filter((m) => m.error);
  if (broken.length) {
    toast(broken.map((m) => 'require("' + m.spec + '")：' + m.error).join('；'), true);
  }
  if (tab.canEdit) cm.focus();
  // 静态网页打开就预览：改 html 的人要的是"长什么样"，不是源码。
  // 保存后还会再刷一次（见 jswSave），所以改一个字就能看到效果。
  if (/^wwwroot\/.+\.html?$/i.test(tab.path)) {
    jswPreviewStatic(tab);
  }
}

/* jswPreviewStatic 把静态网页塞进「界面预览」标签的 iframe。
   走的是真实地址（<站点>/wwwroot/x.html），所以 css、图片、相对链接都对。 */
function jswPreviewStatic(tab) {
  // 带个时间戳：浏览器会缓存同一地址，改完保存还看到旧样子
  const view = {
    path: tab.path, sourcePath: tab.path, preview: true,
    ok: true, url: jsaRunUrl(tab.path) + '?t=' + Date.now(),
    body: tab.cm ? tab.cm.getValue() : ((tab.view && tab.view.content) || ''),
  };
  jsw.runOut = view;
  jswShowView(view);
}

function jswActivate(path) {
  const tab = jswTab(path);
  if (!tab) return;
  jsw.active = path;
  for (const t of jsw.tabs) {
    if (t.pane) t.pane.classList.toggle('on', t.path === path);
  }
  jswRenderTabs();
  jswRenderTree();
  jswSyncHead();

  jsfileCM = tab.cm;
  // 补全/悬停用的是"当前文件"的符号与表结构：切标签就得换一份，
  // 否则在 A 文件里会补出 B 文件的变量。
  if (window.GojsHint && tab.view) {
    window.GojsHint.configure(tab.view.hint);
    window.GojsHint.setFile(tab.view);
  }
  // 面板从 hidden 变可见后必须 refresh，否则宽度按 0 算（不换行、光标错位）
  requestAnimationFrame(() => { if (tab.cm) tab.cm.refresh(); });
  if (tab.canEdit && tab.cm) tab.cm.focus();
}

function jswCloseTab(path, force) {
  const idx = jsw.tabs.findIndex((t) => t.path === path);
  if (idx < 0) return;
  const tab = jsw.tabs[idx];
  if (tab.dirty && !force && !confirm('「' + path + '」还有未保存的改动，确定关闭？')) return;
  clearTimeout(tab.timer);
  if (tab.pane) tab.pane.remove();
  jsw.tabs.splice(idx, 1);
  if (jsw.active === path) {
    jsw.active = '';
    jsfileCM = null;
    const next = jsw.tabs[idx] || jsw.tabs[idx - 1];
    if (next) {
      jswActivate(next.path);
    } else {
      jswRenderTabs();
      jswSyncHead();
      jswRenderEditorEmpty();
    }
  } else {
    jswRenderTabs();
    jswRenderTree();
  }
  jswRefreshProblems();
}

/* 批量关闭：把多个文件的「未保存」确认合并成一次，别逐个弹窗烦人。
   keep 为要保留的 path（关闭「其他」时传当前 tab）；不传就是关闭全部。 */
function jswCloseTabs(keep) {
  const targets = jsw.tabs.filter(t => t.path !== keep);
  if (!targets.length) return;
  const dirty = targets.filter(t => t.dirty);
  if (dirty.length && !confirm('还有 ' + dirty.length + ' 个文件未保存：\n'
    + dirty.map(t => t.path).join('\n') + '\n\n确定关闭？')) return;
  // force：确认已经在上面统一做过，这里不再逐个弹
  for (const t of targets.slice()) jswCloseTab(t.path, true);
}

// 标题栏：当前文件 + 大小/时间/未保存
function jswSyncHead() {
  const tab = jswTab(jsw.active);
  if (!tab) {
    if (jswEl.path) jswEl.path.textContent = '未打开文件';
    if (jswEl.meta) jswEl.meta.textContent = '';
  } else if (tab.isResult) {
    // 结果标签：没有文件大小/时间，也不让保存/运行
    if (jswEl.path) jswEl.path.textContent = tab.path === JSW_VIEW_PATH ? '界面预览' : '运行结果';
    if (jswEl.meta) jswEl.meta.textContent = '只读 · 关闭即丢弃，不改变脚本';
  } else {
    if (jswEl.path) jswEl.path.textContent = tab.path;
    const bits = [];
    bits.push((tab.size / 1024).toFixed(tab.size < 1024 ? 2 : 1) + ' KB');
    if (tab.mtime) bits.push(tab.mtime.slice(5, 19).replace('T', ' '));
    if (tab.dirty) bits.push('未保存');
    if (jswIsConfig(tab.path)) bits.push('库配置（可编辑，不可运行）');
    if (!tab.canEdit) bits.push('只读（远程会话不能改脚本）');
    if (jswEl.meta) {
      jswEl.meta.textContent = bits.join(' · ');
      jswEl.meta.classList.toggle('jsf-dirty', !!tab.dirty);
    }
  }
  const saveBtn = document.getElementById('btnJSFileSave');
  const runBtn = document.getElementById('btnJSFileRun');
  const runBtn2 = document.getElementById('btnJSFileRun2');
  // 运行按钮看的是「运行目标」而不是当前活动标签：结果标签只读，但它对应的
  // 源文件（index.html / index.js / api js）照样能重跑。db.js 仍然不行。
  const srcPath = jswRunSource();
  const srcTab = jswTab(srcPath);
  const noRun = !!srcTab && jswIsConfig(srcTab.path);
  const runDisabled = !srcTab || !srcTab.canEdit || noRun;
  const runTitle = noRun
    ? 'db.js 是站点的库配置，不能运行（可以编辑并保存）'
    : (tab && tab.isResult && srcPath)
      ? '重新运行「' + srcPath + '」（当前是只读的运行结果标签）'
      : '保存并运行（Ctrl+Enter）';
  const anyDirty = jsw.tabs.filter((t) => t.dirty).length;
  if (saveBtn) saveBtn.disabled = !tab || !tab.canEdit;
  if (runBtn) { runBtn.disabled = runDisabled; runBtn.title = runTitle; }
  if (runBtn2) { runBtn2.disabled = runDisabled; runBtn2.title = runTitle; }
  const maybe = document.getElementById('btnJSFileMaybe');
  if (maybe) {
    maybe.classList.toggle('hidden', anyDirty < 2);
    // 纯图标按钮：未保存文件数走角标，别用 textContent 冲掉里面的 SVG
    let badge = maybe.querySelector('.jsw-head-badge');
    if (!badge) {
      badge = el('span', 'jsw-head-badge');
      badge.id = 'btnJSFileMaybeCount';
      maybe.appendChild(badge);
    }
    badge.textContent = anyDirty;
  }
}

/* ---- 保存 / 检查 / 运行 ---- */

function jswMarkError(tab, line) {
  if (!tab.cm) return;
  if (tab.marked != null) tab.cm.removeLineClass(tab.marked, 'background', 'cm-errline');
  tab.marked = null;
  if (!line) return;
  const idx = Math.max(0, line - 1);
  tab.cm.addLineClass(idx, 'background', 'cm-errline');
  tab.marked = idx;
}

async function jswCheck(path) {
  const tab = jswTab(path);
  if (!tab || !tab.cm || !tab.canEdit || tab.loading) return;
  if (!/\.js$/.test(tab.path)) return; // 静态文件不跑脚本检查
  let r;
  try {
    r = await jsaApi('/api/jsapp/check', { path: tab.path, content: tab.cm.getValue() });
  } catch (e) {
    return; // 检查失败不该打断写代码
  }
  if (r && r.ok) {
    if (tab.error) {
      tab.error = null;
      jswMarkError(tab, 0);
      jswRefreshProblems();
    }
    return;
  }
  const e = (r && r.error) || {};
  tab.error = { line: e.line || 1, col: e.col || 1, message: e.message || '语法检查失败' };
  jswMarkError(tab, tab.error.line);
  jswRefreshProblems();
}

// jswReloadTab 把磁盘上的最新内容重新灌进"已经打开的那一个标签"。
//
// 用途：AI 面板覆盖了某个文件后，如果用户正开着它，编辑器里还是旧内容，
// 这时再点保存就会拿旧内容把 AI 写的新版覆盖掉。AI 落盘后调用这里同步。
// 只重载"已打开且没有未保存改动"的标签 —— 用户手上有改动时不硬覆盖，
// 交给调用方提示（返回 {ok:false, dirty:true}）。
async function jswReloadTab(path, force) {
  const tab = jswTab(path);
  if (!tab || !tab.cm) return { ok: false, notOpen: true };
  if (tab.dirty && !force) return { ok: false, dirty: true };
  let d;
  try {
    d = await jsaApi('/api/jsapp/file?path=' + encodeURIComponent(path));
  } catch (e) {
    return { ok: false, err: e.message };
  }
  if (!d || (d.error && d.content === undefined)) return { ok: false, err: (d && d.error) || '读取失败' };
  tab.etag = d.etag || '';
  tab.view = d;
  tab.size = d.size || 0;
  tab.mtime = d.mtime || '';
  tab.error = /\.js$/i.test(d.path || path) ? (d.error || null) : null;
  tab.dirty = false;
  tab.cm.setValue(d.content || '');
  tab.cm.clearHistory();
  if (jsw.active === tab.path && window.GojsHint) {
    window.GojsHint.configure(d.hint);
    window.GojsHint.setFile(d);
  }
  jswMarkError(tab, 0);
  jswRenderTabs();
  jswRenderTree();
  jswSyncHead();
  jswRefreshProblems();
  return { ok: true };
}

async function jswSave(path, silent) {
  const tab = jswTab(path);
  if (!tab || !tab.canEdit) return false;
  clearTimeout(tab.timer);
  await jswCheck(path);
  if (tab.error && !silent
    && !confirm('这个脚本现在有语法错误（第 ' + tab.error.line + ' 行），保存后对应接口会一直报错。仍要保存？')) {
    return false;
  }

  let res;
  try {
    res = await fetch(jsaUrl('/api/jsapp/file?path=' + encodeURIComponent(tab.path)), {
      method: 'PUT',
      headers: {
        'Content-Type': 'text/plain; charset=utf-8',
        // 用打开/上次保存时的版本号：磁盘上被别人改过就不覆盖
        'If-Match': tab.etag,
      },
      body: tab.cm.getValue(),
    });
  } catch (e) {
    toast('保存失败：' + e.message, true);
    return false;
  }
  let data = {};
  try { data = await res.json(); } catch (e) { /* 允许空响应 */ }

  if (res.status === 409) {
    toast(data.error || '文件在磁盘上被改过了，请重新打开再改', true);
    return false;
  }
  if (!res.ok) {
    toast(data.error || ('保存失败：HTTP ' + res.status), true);
    return false;
  }

  tab.etag = data.etag || '';
  tab.dirty = false;
  tab.error = null;
  tab.view = data;
  tab.size = data.size || tab.size;
  tab.mtime = data.mtime || tab.mtime;
  // 保存后把新的补全数据推给编辑器。
  // linkSchemas 只给"文件内容里真的出现过 db.<别名>"的库下发，所以第一次写
  // `db.db2.table.x` 时，打开文件那一刻还没有这个库的列；保存后这里补一次，
  // 否则得关掉标签重开，`(x) => x.` 才能补出列名。
  if (jsw.active === tab.path && window.GojsHint) {
    window.GojsHint.configure(tab.view.hint);
    window.GojsHint.setFile(tab.view);
  }
  jswMarkError(tab, 0);
  jswRenderTabs();
  jswRenderTree();
  jswSyncHead();
  jswRefreshProblems();
  if (!silent) toast('已保存 —— 下次请求即生效（不用重启）');
  // 静态网页保存完立刻重载预览：改一个字的往返成本应该是一次按键
  if (/^wwwroot\/.+\.html?$/i.test(tab.path) && jswTab(JSW_VIEW_PATH)) jswPreviewStatic(tab);
  return true;
}

async function jswSaveAll() {
  for (const t of jsw.tabs.filter((x) => x.dirty)) {
    await jswSave(t.path, true);
  }
  toast('已保存全部改动');
}

/* ---- 问题角标 + 回收站浮层 ----
   底部面板删掉后，语法问题收进文件树头部的角标，回收站收进侧栏浮层。
   两者都不在热路径上：平时只刷一个数字，点开才渲染/请求。 */

// 问题数一直跟着标签走：切文件、保存、报错都要更新角标。
function jswRefreshProblems() {
  const problems = jsw.tabs.filter((t) => t.error);
  jswEl.probCount.textContent = problems.length;
  jswEl.probCount.title = problems.length ? problems.length + ' 个语法问题' : '没有语法问题';
  jswEl.probCount.classList.toggle('has-prob', problems.length > 0);
  // 浮层开着就同步重画，避免角标说 2、列表还是旧的 1
  if (jswEl.probPop && !jswEl.probPop.classList.contains('hidden')) jswRenderProbPop();
}

function jswClosePops(except) {
  if (except !== 'prob' && jswEl.probPop) jswEl.probPop.classList.add('hidden');
  if (except !== 'trash' && jswEl.trashPop) jswEl.trashPop.classList.add('hidden');
}

// 浮层定位：贴在按钮下方，贴边时往回收（复用 showCtxMenu 的夹取思路）。
function jswPlacePop(pop, btn) {
  pop.classList.remove('hidden');
  const r = btn.getBoundingClientRect();
  const sr = jswEl.panel.getBoundingClientRect();
  pop.style.left = Math.max(6, r.left - sr.left) + 'px';
  pop.style.top = (r.bottom - sr.top + 4) + 'px';
}

function jswRenderProbPop() {
  const box = jswEl.probPop;
  if (!box) return;
  box.innerHTML = '';
  const head = el('div', 'jsw-pop-head', '语法问题');
  box.appendChild(head);
  const problems = jsw.tabs.filter((t) => t.error);
  if (!problems.length) {
    box.appendChild(el('div', 'jsa-empty', '没有语法问题'));
    return;
  }
  for (const t of problems) {
    const row = el('button', 'jsw-pop-row');
    row.type = 'button';
    row.appendChild(el('span', 'jsw-prob-file', t.path));
    row.appendChild(el('span', 'jsw-prob-pos', t.error.line + ':' + t.error.col));
    row.appendChild(el('span', 'jsw-prob-msg', t.error.message));
    row.addEventListener('click', () => {
      jswClosePops();
      jswActivate(t.path);
      if (t.cm) {
        t.cm.setCursor({ line: Math.max(0, t.error.line - 1), ch: Math.max(0, t.error.col - 1) });
        t.cm.focus();
      }
    });
    box.appendChild(row);
  }
}

function jswToggleProbPop() {
  const box = jswEl.probPop;
  const btn = document.getElementById('btnJswProblems');
  if (!box || !btn) return;
  const wasOpen = !box.classList.contains('hidden');
  jswClosePops();
  if (wasOpen) return;
  jswRenderProbPop();
  jswPlacePop(box, btn);
}

/* jswRenderTrashPop 列当前站点的回收站：删掉的文件都在这儿，能放回去。 */
async function jswRenderTrashPop() {
  const box = jswEl.trashPop;
  if (!box) return;
  box.innerHTML = '';
  box.appendChild(el('div', 'jsw-pop-head', '回收站'));
  let items = [];
  try {
    const d = await jsaApi('/api/jsapp/trash?site=' + encodeURIComponent(jswSite || ''));
    items = (d && d.items) || [];
  } catch (e) {
    box.appendChild(el('div', 'jsa-empty', '读不到回收站：' + e.message));
    return;
  }
  if (!items.length) {
    box.appendChild(el('div', 'jsa-empty', '回收站是空的（删除的文件会先进这里，不会真删）'));
    return;
  }
  for (const it of items) {
    const row = el('div', 'jsw-trash-row');
    // 20261203-213151 → 12-03 21:31
    const m = /^(\d{4})(\d{2})(\d{2})-(\d{2})(\d{2})/.exec(it.at || '');
    const when = m ? (m[2] + '-' + m[3] + ' ' + m[4] + ':' + m[5]) : it.at;
    row.appendChild(el('span', 'jsw-trash-when', when));
    row.appendChild(el('span', 'jsw-trash-path', it.path));
    const back = el('button', 'set-linkbtn', '恢复');
    back.type = 'button';
    back.addEventListener('click', async () => {
      try {
        const r = await fetch(jsaUrl('/api/jsapp/trash'), {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ action: 'restore', id: it.id }),
        });
        const dd = await r.json().catch(() => ({}));
        if (dd.error) { toast(dd.error, true); return; }
        toast('已恢复到 ' + (dd.path || it.path));
        await jswRefresh(false);
        jswRenderTree();
        jswRenderTrashPop();
      } catch (e) { toast('恢复失败：' + e.message, true); }
    });
    row.appendChild(back);
    box.appendChild(row);
  }
  box.appendChild(el('div', 'jsa-empty', '恢复会放回原路径；原位置已有同名文件时会拒绝，不会覆盖。'));
}

function jswToggleTrashPop(ev) {
  const box = jswEl.trashPop;
  if (!box) return;
  const wasOpen = !box.classList.contains('hidden');
  jswClosePops();
  if (wasOpen) return;
  jswRenderTrashPop();
  // 右键菜单项没有按钮元素可贴：直接用鼠标坐标，转成编辑页里的相对位置
  const sr = jswEl.panel.getBoundingClientRect();
  box.classList.remove('hidden');
  const x = ev && ev.clientX ? ev.clientX - sr.left : 24;
  const y = ev && ev.clientY ? ev.clientY - sr.top : 44;
  box.style.left = Math.max(6, x) + 'px';
  box.style.top = Math.max(6, y) + 'px';
}

/* jsaRunUrl 把脚本路径翻成「浏览器能直接打开的地址」：
   api/users.js → <站点>/app/api/users；wwwroot/index.html → <站点>/wwwroot/index.html */
function jsaRunUrl(path) {
  const site = jsaSites.find((x) => x.name === jswSite)
    || jsaSites.find((x) => String(x.port) === String(location.port)) || jsaSites[0] || {};
  const base = site.addr ? location.protocol + '//' + site.addr : '';
  if (/^wwwroot\//i.test(path)) {
    // index.html 走站点根 —— `/` 默认就给它，相对 css/img 的路径才和线上一致。
    if (/^wwwroot\/index\.html?$/i.test(path)) return base + '/';
    return base + '/' + path;
  }
  return base + '/app/' + path.replace(/\.js$/i, '');
}

// 站点网页首页（<站点>/，即 wwwroot/index.html）。「运行默认走首页」用的就是它。
function jsaHomeUrl() {
  return jsaSiteBase() + '/';
}

// 站点绝对根，给新窗口结果页的 <base> 用：相对 CSS / 图片才有着落。
function jsaSiteBase() {
  const site = jsaSites.find((x) => x.name === jswSite)
    || jsaSites.find((x) => String(x.port) === String(location.port)) || jsaSites[0] || {};
  return site.addr ? location.protocol + '//' + site.addr : location.origin;
}

async function jswRun(path) {
  let tab = jswTab(path);
  // 兜底：调用方若把只读结果标签传进来（快捷键/外部直调），回退到产生它的
  // 源文件 —— 和顶部/底部按钮走的是同一套 jswRunSource 语义。
  if (tab && tab.isResult) {
    const src = jsw.runOut && jsw.runOut.path;
    if (!src || jswIsConfig(src)) {
      toast('这是运行结果标签，切回脚本文件再运行', true);
      return;
    }
    path = src;
    tab = jswTab(src);
  }
  if (!tab) {
    toast('先打开一个文件', true);
    return;
  }
  // db.js 是库配置，不是接口脚本。即便用户从快捷键 / 右键菜单绕开置灰的
  // 按钮，也在这里兜住 —— 真去请求 /app/db 只会得到莫名其妙的 404。
  if (jswIsConfig(tab.path)) {
    toast('db.js 是站点的库配置文件，只能编辑，不能运行', true);
    return;
  }
  // 静态文件没有「服务端执行」这回事：它只是被原样发给浏览器。
  // 真去请求 /app/wwwroot/x.html 只会得到「404 没有这个脚本」—— 对用户来说
  // 那是句莫名其妙的报错。这里直接按地址预览。
  if (/^wwwroot\//i.test(tab.path)) {
    jswPreviewStatic(tab);
    return;
  }
  if (!tab.canEdit) {
    toast('远程会话不能运行脚本（改与运行都只允许本机）', true);
    return;
  }
  // 跑的是**磁盘上那份**，所以有未保存改动时先保存 ——
  // 否则点了「运行」看到的是旧代码的结果，比不能运行更让人困惑
  if (tab.dirty) {
    const saved = await jswSave(tab.path, true);
    if (!saved) return;
  }

  // 请求参数来自 API 结果标签里的请求栏（方法/查询串/请求体/状态）。
  // 首次运行前先建好标签 —— 这样请求栏一直在，用户填完参数点运行即可。
  // 注意：静态网页（wwwroot/*）在上面已分流到界面预览标签，走不到这儿。
  const rt = jswEnsureResultTab();
  const method = rt.method.value;
  const query = rt.query.value.trim();
  const withBody = method === 'POST' || method === 'PUT';
  const body = withBody ? rt.body.value : '';
  const meta = rt.meta;
  const btn = rt.runBtn;

  btn.disabled = true;
  meta.textContent = '运行中…';
  meta.className = 'jsw-result-meta';
  try {
    // 带上站点：在 blog 的编辑器里点运行，要跑 blog 的脚本（不带就是控制台站点）
    const d = await jsaApi('/api/jsapp/run',
      { path: tab.path, method, query, body, site: jswSite || '' });
    if (d && d.error) {
      // 出错也开结果标签，让人在代码区就看到原因
      jswShowResult({ method, path: tab.path, status: 0, ms: 0,
        ok: false, isHtml: false, body: d.error, error: d.error });
      return;
    }
    const ok = d.status >= 200 && d.status < 400;
    const raw = String(d.body == null ? '' : d.body);
    const ctype = String(d.contentType || '');
    // 判定是不是网页：后端给了类型就以类型为准，没给就看正文长相
    const isHtml = /text\/html/i.test(ctype) || (!ctype && /^\s*<(!doctype|html|body|div|p|h\d|script)/i.test(raw));
    // 运行什么就显示什么：index.js 显示它自己的返回，不再偷偷跳到站点首页。
    // 想看整站首页，运行 index.html（进「界面预览」标签）。接口脚本照常显示 JSON。
    jsw.runOut = {
      path: tab.path, sourcePath: tab.path, method: method, status: d.status, ms: d.ms,
      body: raw, ok: ok, truncated: d.truncated, isHtml: !!isHtml,
      url: isHtml && method === 'GET' && !body ? jsaRunUrl(tab.path) : '',
    };
    // 状态和结果由 jswShowResult 统一写进结果标签（含 iframe / 源码 / meta）
    jswShowResult(jsw.runOut);
  } catch (e) {
    jswShowResult({ method, path: tab.path, status: 0, ms: 0,
      ok: false, isHtml: false, body: '运行失败：' + e.message });
  } finally {
    btn.disabled = false;
  }
}

/* 右键「运行该文件」：先确保文件已打开（jswRun 要的是已加载的 tab），
   再切到输出面板跑它。api 脚本走 jswRun 原逻辑 —— 看 JSON 返回。 */
async function jswRunFile(path) {
  await jswOpen(path);
  const t = jswTab(path);
  if (!t) return;
  await jswRun(path);
}

function prettyRunBody(s) {
  if (!s) return '（空响应体）';
  const t = s.trim();
  if (t[0] !== '{' && t[0] !== '[') return s;
  try {
    return JSON.stringify(JSON.parse(t), null, 2);
  } catch (e) {
    return s;
  }
}

/* ---- 编辑区里的两类结果标签 ----
   底部输出面板删掉后，结果占满编辑区。现在分两类、各全局复用一个：
     · API 结果（__run_result__）：脚本/接口返回，带请求栏 + JSON/文本/HTML。
     · 界面预览（__web_preview__）：静态网页真实页面，纯 iframe + 状态。
   都没有 CodeMirror、不参与保存/脏检查/语法检查 —— 见各遍历点的 isResult。 */
function jswMakeResultPane(path) {
  const pane = el('div', 'jsw-ed jsw-result');
  pane.dataset.path = path;
  jswEl.editors.appendChild(pane);
  return pane;
}

function jswEnsureResultTab() {
  let t = jswTab(JSW_RESULT_PATH);
  if (t) return t;
  const pane = jswMakeResultPane(JSW_RESULT_PATH);

  // 顶部条 = 请求栏 + 状态 + 视图切换 + 新窗口
  const bar = el('div', 'jsw-result-bar');
  bar.id = 'jsfileRunBar';

  const method = document.createElement('select');
  method.id = 'jsfileRunMethod';
  method.className = 'jsf-run-method';
  method.title = '请求方法';
  for (const m of ['GET', 'POST', 'PUT', 'DELETE']) {
    const o = document.createElement('option');
    o.textContent = m;
    method.appendChild(o);
  }
  bar.appendChild(method);

  const query = document.createElement('input');
  query.id = 'jsfileRunQuery';
  query.className = 'jsf-run-input';
  query.spellcheck = false;
  query.placeholder = '查询串，如 page=2&dept=1';
  bar.appendChild(query);

  const bodyIn = document.createElement('input');
  bodyIn.id = 'jsfileRunBody';
  bodyIn.className = 'jsf-run-input jsf-run-body';
  bodyIn.spellcheck = false;
  bodyIn.placeholder = '请求体（POST/PUT）；{…} 当 JSON，a=1&b=2 当表单';
  bar.appendChild(bodyIn);

  const runBtn = document.createElement('button');
  runBtn.id = 'btnJSFileRun2';
  runBtn.type = 'button';
  runBtn.className = 'btn btn-sm';
  runBtn.textContent = '运行';
  runBtn.title = '按上面的参数重跑产生这份结果的文件';
  runBtn.addEventListener('click', () => {
    const src = jswRunSource() || jsw.active;
    if (src && !jswIsConfig(src)) jswRun(src);
    else toast('先打开一个可运行的脚本文件', true);
  });
  bar.appendChild(runBtn);

  const meta = el('span', 'jsw-result-meta', '');
  meta.id = 'jsfileRunMeta';
  bar.appendChild(meta);

  const grow = el('span', 'grow');
  const viewBtn = el('button', 'jsw-result-view', '源码');
  viewBtn.type = 'button';
  viewBtn.id = 'jswResultView';
  viewBtn.title = '在预览和源码之间切换';
  const popBtn = el('button', 'jsw-result-view', '新窗口');
  popBtn.type = 'button';
  popBtn.id = 'jswResultPop';
  popBtn.title = '在独立标签页里打开（GET 网页开真实地址，其余开快照页）';
  popBtn.addEventListener('click', (ev) => { ev.stopPropagation(); jswOpenResultWindow(); });
  bar.appendChild(grow);
  bar.appendChild(viewBtn);
  bar.appendChild(popBtn);
  pane.appendChild(bar);

  const frame = document.createElement('iframe');
  frame.id = 'jswResultFrame';
  frame.className = 'jsw-result-frame';
  frame.title = '运行结果预览';
  frame.setAttribute('sandbox', 'allow-same-origin allow-scripts allow-forms allow-popups');
  const out = document.createElement('pre');
  out.id = 'jswResultOut';
  out.className = 'jsw-result-out';
  pane.appendChild(frame);
  pane.appendChild(out);

  t = {
    path: JSW_RESULT_PATH,
    isResult: true,
    canEdit: false,
    dirty: false,
    error: null,
    pane: pane,
    sourcePath: '',      // 产生这份结果的源文件，给运行按钮回退用
    resultView: 'source',
    reqBar: bar,
    method: method,
    query: query,
    body: bodyIn,
    runBtn: runBtn,
    meta: meta,
    frame: frame,
    out: out,
    viewBtn: viewBtn,
  };
  viewBtn.addEventListener('click', (ev) => {
    ev.stopPropagation();
    jswResultView(t.resultView === 'source' ? 'preview' : 'source');
  });
  for (const inp of [query, bodyIn]) {
    inp.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        const src = jswRunSource() || jsw.active;
        if (src && !jswIsConfig(src)) jswRun(src);
      }
    });
  }
  jsw.tabs.push(t);
  return t;
}

/* 界面预览标签：静态网页专用，没有请求栏、没有源码切换（源码就在它自己
   的文件标签里），只有真实地址的 iframe + 状态 + 新窗口。 */
function jswEnsureViewTab() {
  let t = jswTab(JSW_VIEW_PATH);
  if (t) return t;
  const pane = jswMakeResultPane(JSW_VIEW_PATH);

  const bar = el('div', 'jsw-result-bar');
  bar.id = 'jsfileViewBar';
  const meta = el('span', 'jsw-result-meta', '');
  meta.id = 'jsfileViewMeta';
  bar.appendChild(meta);
  bar.appendChild(el('span', 'grow'));
  const popBtn = el('button', 'jsw-result-view', '新窗口');
  popBtn.type = 'button';
  popBtn.id = 'jsfileViewPop';
  popBtn.title = '在独立标签页里打开这个页面';
  popBtn.addEventListener('click', (ev) => { ev.stopPropagation(); jswOpenResultWindow(); });
  bar.appendChild(popBtn);
  pane.appendChild(bar);

  const frame = document.createElement('iframe');
  frame.id = 'jswViewFrame';
  frame.className = 'jsw-result-frame';
  frame.title = '界面预览';
  frame.setAttribute('sandbox', 'allow-same-origin allow-scripts allow-forms allow-popups');
  pane.appendChild(frame);

  t = {
    path: JSW_VIEW_PATH,
    isResult: true,
    canEdit: false,
    dirty: false,
    error: null,
    pane: pane,
    sourcePath: '',
    meta: meta,
    frame: frame,
  };
  jsw.tabs.push(t);
  return t;
}

function jswResultView(which) {
  const t = jswTab(JSW_RESULT_PATH);
  if (!t) return;
  // 只有 HTML 结果才有「预览」这一面；JSON / 文本切过去还是同一段源码，
  // 按钮会让人以为坏了 —— 非 HTML 直接锁在源码视图。
  const canPreview = !!(jsw.runOut && jsw.runOut.isHtml && !jsw.runOut.preview);
  const preview = which === 'preview' && canPreview;
  t.resultView = preview ? 'preview' : 'source';
  t.frame.classList.toggle('hidden', !preview);
  t.out.classList.toggle('hidden', preview);
  t.viewBtn.textContent = preview ? '源码' : '浏览器';
  t.viewBtn.classList.toggle('hidden', !canPreview);
}

/* 把 API 运行结果 r 写进 API 标签并激活。
   r.url 非空 → iframe 指向真实地址；r.isHtml 但无 url → srcdoc；否则 pre 显示文本。 */
function jswShowResult(r) {
  if (!r) return;
  const t = jswEnsureResultTab();
  t.sourcePath = r.path || '';
  t.result = r;
  const status = r.status;
  const ok = r.ok != null ? r.ok : (status >= 200 && status < 400);
  t.meta.textContent = (r.method || 'GET') + ' ' + (r.path || '')
    + ' · ' + status + ' · ' + (r.ms < 1 ? '<1' : Math.round(r.ms)) + ' ms'
    + (r.truncated ? ' · 已截断' : '');
  t.meta.className = 'jsw-result-meta ' + (ok ? 'ok' : 'bad');

  const raw = String(r.body == null ? '' : r.body);
  t.out.textContent = prettyRunBody(raw);
  if (r.url) {
    t.frame.removeAttribute('srcdoc');
    t.frame.src = r.url;
  } else if (r.isHtml) {
    t.frame.removeAttribute('src');
    t.frame.srcdoc = raw;
  } else {
    t.frame.removeAttribute('src');
    t.frame.removeAttribute('srcdoc');
  }
  jswResultView(r.isHtml ? 'preview' : 'source');
  jswActivate(JSW_RESULT_PATH);
}

/* 把静态网页预览 r 写进界面预览标签并激活：走真实地址，状态只说「预览」。 */
function jswShowView(r) {
  if (!r) return;
  const t = jswEnsureViewTab();
  t.sourcePath = r.path || '';
  t.result = r;
  t.meta.textContent = '预览 ' + (r.path || '');
  t.meta.className = 'jsw-result-meta ok';
  t.frame.removeAttribute('srcdoc');
  t.frame.src = r.url || (jsaRunUrl(r.path) + '?t=' + Date.now());
  jswActivate(JSW_VIEW_PATH);
}

/* ---- 新窗口呈现运行结果 ----
   底部面板太矮，看长页面/长 JSON 费劲。「在新窗口打开」把上一次运行的结果
   送进独立标签页，两种走法：
     · 有真实 URL（GET 无正文的网页/静态文件）→ 直接开真实地址，CSS/图片/
       相对链接全正常，刷新也还是那个页面 —— 体验最好。
     · 其余（POST / 带正文 / JSON / 文本）→ 没有可复现的地址（结果是一次性
       执行出来的），用 Blob 造一张自包含页面：HTML 用 srcdoc + <base> 指回
       站点根，非 HTML 用 <pre> 转义显示。顶部带一条状态栏说明来龙去脉。
   注意 Blob 页是「快照」：刷新不会重跑脚本，要重跑回编辑器点「运行」。 */
async function jswOpenResultWindow() {
  // 从哪个结果标签点，就开那个标签的结果；否则退回最近一次。
  const activeTab = jswTab(jsw.active);
  let r = (activeTab && activeTab.isResult && activeTab.result) || jsw.runOut;
  if (!r) {
    // 还没运行过：别弹「先运行一次」那种让用户自己去点的提示 —— 直接帮他跑。
    // 当前打开的就是要运行的文件；结果标签/db.js 没有「运行」这回事，才明确提示。
    const t = jswTab(jsw.active);
    if (!t || t.isResult || jswIsConfig(t.path)) {
      toast('先打开一个可运行的脚本文件，再点新窗口', true);
      return;
    }
    await jswRun(t.path);
    r = jsw.runOut;
    if (!r) return; // 运行失败时 jswRun 已经把错误放进结果标签
  }

  // 情况一：有真实地址，开它 —— 资源与刷新都正常。
  if (r.url) { window.open(r.url, '_blank'); return; }

  // 情况二：一次性结果，造自包含页面。
  const esc = (s) => String(s == null ? '' : s).replace(/[&<>"']/g, (c) =>
    ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const siteBase = jsaSiteBase();
  const dt = new Date().toLocaleString('zh-CN', { hour12: false });
  const statusCls = r.ok ? 'ok' : 'bad';
  let bodyHtml;
  if (r.isHtml) {
    // 注入 <base>，让 srcdoc 里的相对资源（css/img）按站点根解析。
    const baseTag = '<base href="' + esc(siteBase) + '/">';
    const html = /<head[^>]*>/i.test(r.body)
      ? r.body.replace(/<head([^>]*)>/i, (m) => m + baseTag)
      : baseTag + r.body;
    bodyHtml = '<iframe class="r-iframe" sandbox="allow-same-origin allow-scripts allow-forms" '
      + 'srcdoc="' + esc(html) + '"></iframe>';
  } else {
    bodyHtml = '<pre class="r-pre">' + esc(r.body || '') + '</pre>';
  }
  const doc = '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">'
    + '<meta name="viewport" content="width=device-width,initial-scale=1">'
    + '<title>运行结果 · ' + esc(r.path) + '</title><style>'
    + '*{box-sizing:border-box}html,body{margin:0;height:100%}'
    + 'body{font:13px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif;'
    + 'background:var(--bg,#fff);color:var(--text,#222)}'
    + '.r-bar{display:flex;gap:12px;align-items:center;flex-wrap:wrap;'
    + 'padding:8px 12px;border-bottom:1px solid var(--border,#ddd);'
    + 'background:var(--bg-2,#f4f4f4);font-size:12px}'
    + '.r-bar b{font-weight:600}.r-bar .ok{color:var(--accent,#0a7)}'
    + '.r-bar .bad{color:var(--danger,#c33)}'
    + '.r-bar .muted{color:var(--text-3,#888)}'
    + '.r-bar .grow{flex:1}'
    + '.r-bar button{border:1px solid var(--border,#ccc);background:var(--bg-1,#fff);'
    + 'color:var(--text-2,#555);border-radius:4px;padding:3px 10px;cursor:pointer;font-size:12px}'
    + '.r-bar button:hover{color:var(--text);border-color:var(--text-3,#999)}'
    + '.r-body{height:calc(100% - 41px)}'
    + '.r-iframe{display:block;width:100%;height:100%;border:0;background:#fff}'
    + '.r-pre{margin:0;padding:16px;white-space:pre-wrap;word-break:break-word;'
    + 'font:13px/1.6 ui-monospace,Consolas,monospace}'
    + '</style></head><body>'
    + '<div class="r-bar"><b>' + esc(r.method) + '</b> '
    + '<span class="muted">' + esc(r.path) + '</span>'
    + '<span class="' + statusCls + '">' + r.status + '</span>'
    + '<span class="muted">' + (r.ms < 1 ? '<1' : Math.round(r.ms)) + ' ms</span>'
    + (r.truncated ? '<span class="bad">响应已截断</span>' : '')
    + '<span class="grow"></span><span class="muted">' + esc(dt) + '</span>'
    + '<button type="button" onclick="location.reload()">刷新快照</button></div>'
    + '<div class="r-body">' + bodyHtml + '</div></body></html>';

  const url = URL.createObjectURL(new Blob([doc], { type: 'text/html;charset=utf-8' }));
  const w = window.open(url, '_blank');
  // 页面加载起来之后再回收 Blob URL，太早 revoke 会让新标签拿到空页。
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
  if (!w) toast('新窗口被浏览器拦截了，请允许本站弹出窗口', true);
}

/* ---- 文件增删改 ---- */

async function jswFileOp(op, payload) {
  let r;
  try {
    r = await jsaApi('/api/jsapp/' + op, payload);
  } catch (e) {
    toast('操作失败：' + e.message, true);
    return null;
  }
  if (r && r.error) {
    toast(r.error, true);
    return null;
  }
  return r;
}

async function jswNewFile(dirPath) {
  const hint = dirPath
    ? (dirPath === 'wwwroot' ? 'wwwroot/index.html' : dirPath + '/name.js')
    : 'api/name.js';
  const path = prompt(
    '新文件的路径（相对站点目录）\n'
    + '· .js → 服务端脚本，访问 /app/<路径>\n'
    + '· wwwroot/ 下 → 静态文件，访问 /<路径>', hint);
  if (!path) return;
  const r = await jswFileOp('new', { path: path.trim() });
  if (!r) return;
  await jswRefresh(false);
  jswRenderTree();
  // 静态文件也能直接打开编辑（以前只认 .js，新建 html 后还得自己再点一次）
  await jswOpen(r.path);
  toast('已新建 ' + r.path);
}

async function jswNewDir(dirPath) {
  const hint = dirPath ? dirPath + '/sub' : 'api/v2';
  const path = prompt('新目录的路径（相对站点目录）', hint);
  if (!path) return;
  const r = await jswFileOp('new', { path: path.trim(), dir: true });
  if (!r) return;
  delete jsw.collapsed[path.trim()];
  await jswRefresh(false);
  jswRenderTree();
  toast('已新建目录 ' + r.path);
}

async function jswRename(path) {
  const to = prompt('改名 / 移动（相对站点目录）', path);
  if (!to || to.trim() === path) return;
  const r = await jswFileOp('rename', { path: path, to: to.trim() });
  if (!r) return;

  // 打开着的标签跟着改名，否则下一次保存会写到旧路径上
  const tab = jswTab(path);
  if (tab) {
    tab.path = r.path;
    if (tab.pane) tab.pane.dataset.path = r.path;
    if (jsw.active === path) jsw.active = r.path;
    jswSyncHead();
  }
  await jswRefresh(false);
  jswRenderTree();
  jswRenderTabs();
  toast('已改名为 ' + r.path);
}

/* 删除文件/目录后，把还开着的对应标签关掉——手动删和 AI 删都走这里。
   不询问：文件已经不在磁盘上，留着标签点开只会读到不存在的文件。
   目录删除用前缀匹配，把目录里所有开着的标签一起关。
   复用 jswCloseTab(path, true) 的 force 分支：跳过 dirty 确认、走完整的
   激活切换 / 渲染 / jswRefreshProblems 收尾，别在两处各写一遍。 */
function jswCloseDeletedTabs(path) {
  const p = String(path || '').replace(/\/+$/, '');
  if (!p) return;
  for (const t of jsw.tabs.slice()) {
    if (t.path === p || t.path.startsWith(p + '/')) {
      jswCloseTab(t.path, true);
    }
  }
}

async function jswDelete(path) {
  const isDir = jsw.dirs.indexOf(path) >= 0;
  const hint = isDir
    ? '会连同目录里的文件一起进回收站（不再出现在接口列表里）。'
    : '会从接口列表里消失，文件进回收站。';
  if (!confirm('删除 ' + path + '？\n' + hint + '\n（回收站在数据目录的 .jsapp-trash 下，能捞回来）')) return;
  const r = await jswFileOp('delete', { path: path });
  if (!r) return;

  jswCloseDeletedTabs(path); // 被删的东西如果开着，标签直接关（不询问）
  await jswRefresh(false);
  jswRenderTree();
  jswRenderTabs();
  if (!jsw.active) {
    jswSyncHead();
    jswRenderEditorEmpty();
  }
  toast('已删除，回收站：' + (r.trash || ''));
}

// 编辑器右键菜单：只做**编辑**这件事，不含 SQL 的模板 / 历史 / 清空。
// 保存和运行给在这里是因为它们最常被想起来，而 Ctrl+S / Ctrl+Enter 不一定记得住。
function jswEditorMenu(cm, tab, ev) {
  const sel = cm.getSelection();
  const ro = cm.getOption('readOnly');
  const canEdit = !ro && !!tab.canEdit;
  const items = [
    { label: '剪切', hint: 'Ctrl+X', disabled: !sel || !canEdit, run: () => jswClip(cm, true) },
    { label: '复制', hint: 'Ctrl+C', disabled: !sel, run: () => jswClip(cm, false) },
    { label: '粘贴', hint: 'Ctrl+V', disabled: !canEdit, run: () => jswPaste(cm) },
    { sep: true },
    { label: '全选', hint: 'Ctrl+A', run: () => cm.execCommand('selectAll') },
    { sep: true },
    { label: '保存', hint: 'Ctrl+S', disabled: !canEdit || !tab.dirty, run: () => jswSave(tab.path) },
    { label: '运行', hint: 'Ctrl+Enter', disabled: jswIsConfig(tab.path),
      run: () => jswRun(tab.path) },
    { sep: true },
    { label: '关闭标签', hint: 'Ctrl+W', run: () => jswCloseTab(tab.path) },
  ];
  showCtxMenu(ev.clientX, ev.clientY, items);
}

function jswClip(cm, cut) {
  const sel = cm.getSelection();
  if (!sel) return;
  navigator.clipboard.writeText(sel).then(() => {
    if (!cut) return;
    cm.replaceSelection('');
    cm.focus();
  }).catch(() => {
    // 非 https / 非 localhost 时脚本写剪贴板会被拒 —— 别静默失败
    toast('浏览器不允许脚本写剪贴板，请用 Ctrl+C / Ctrl+X', true);
  });
}

async function jswPaste(cm) {
  let text = '';
  try {
    text = await navigator.clipboard.readText();
  } catch (e) {
    toast('浏览器不允许脚本读剪贴板，请用 Ctrl+V', true);
    return;
  }
  if (!text) return;
  cm.replaceSelection(text);
  cm.focus();
}

// 右键菜单：文件与目录各一套（目录多一项"在这里新建"）
function jswNodeMenu(ev, path, isDir) {
  const items = [];
  if (isDir) {
    items.push({ label: '在此新建文件…', run: () => jswNewFile(path) });
    items.push({ label: '在此新建目录…', run: () => jswNewDir(path) });
    items.push({ sep: true });
  } else {
    items.push({ label: '打开', run: () => jswOpen(path) });
    // api 下的脚本是接口：右键直接跑它看返回，不必先打开再找运行按钮。
    if (/^api\/.*\.js$/i.test(path)) {
      items.push({ label: '运行该文件', hint: '看接口返回', run: () => jswRunFile(path) });
    }
    items.push({ sep: true });
  }
  items.push({ label: '重命名 / 移动…', hint: '改路径就是移动', run: () => jswRename(path) });
  items.push({ label: '删除', hint: '进回收站', danger: true, run: () => jswDelete(path) });
  // 回收站从底部面板挪到右键：删错了就地恢复，不用去另一处找
  items.push({ sep: true });
  items.push({ label: '回收站…', hint: '恢复删除的文件', run: () => jswToggleTrashPop(ev) });
  showCtxMenu(ev.clientX, ev.clientY, items);
}

/* ---- 按钮接线 ---- */

document.getElementById('btnJSApp').addEventListener('click', openJSApp);
// 标题栏连同关闭按钮一起去掉了（Esc 仍可关闭）。这里原来那行直接
// getElementById(...).addEventListener，元素一删就抛错 —— 而且是文件末尾，
// 后面的深链调用跟着一起没了，表现是 #jsapp 打开后停在上一页。
// 返回：直接关工作区（原来靠「模拟点一下 ×」，那个按钮已经删了）
document.getElementById('btnJSFileBack').addEventListener('click', closeWorkspace);
// 清空统计：原来在标题栏，现在挂在「全部站点」的站点表头上
async function resetJsStats() {
  if (!confirm('清空运行统计？脚本本身不受影响。')) return;
  await jsaApi('/api/jsapp', { action: 'reset' });
  openJSApp();
}
window.resetJsStats = resetJsStats;

// 标题栏的 × 去掉了：「返回」和 Esc 都能出去，再留一个关闭只会让人多犹豫
document.getElementById('btnJSFileSave').addEventListener('click', () => {
  if (jsw.active) jswSave(jsw.active);
});
document.getElementById('btnJSFileRun').addEventListener('click', () => {
  const src = jswRunSource();
  if (!src) { toast('先打开一个可运行的文件', true); return; }
  jswRun(src);
});
document.getElementById('btnJSFileMaybe').addEventListener('click', jswSaveAll);
// 顶部「新窗口」：把上次运行结果送进独立标签页（未运行过会给提示）。
document.getElementById('btnJSFilePop').addEventListener('click', jswOpenResultWindow);
// 专注按钮去掉了，「专注」这套 CSS 开关还留着（Esc 路径仍能用，也不占地方）

// 专注模式下 Esc 先退专注（捕获阶段抢在 app.js 的全局 Esc 之前）
document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape' || !jswZen()) return;
  if (!document.getElementById('askModal').classList.contains('hidden')) return;
  jswSetZen(false);
  e.stopPropagation();
}, true);

/* F5 = 执行 SQL 是 app.js 定的（在 document 的捕获阶段，且注册早于本文件），
   所以在 JS 编辑器里按 F5 会去跑主编辑区的 SQL。要从 window 的捕获阶段抢 ——
   那是唯一比 document 更早的一站。这里把 F5 映射成「运行当前脚本」，
   和 Ctrl+Enter 一致；带修饰键的（Ctrl+F5 硬刷新）原样放行。 */
window.addEventListener('keydown', (e) => {
  if (e.key !== 'F5' || e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return;
  const t = e.target;
  if (!(t instanceof Element) || !t.closest('.jsw-ed')) return;
  if (document.querySelector('.modal:not(.hidden)')) return;
  e.preventDefault();
  e.stopPropagation();
  if (!jsw.active) { toast('先打开一个文件', true); return; }
  jswRun(jsw.active);
}, true);

document.getElementById('btnJswNewFile').addEventListener('click', () => jswNewFile(''));
document.getElementById('btnJswNewDir').addEventListener('click', () => jswNewDir(''));
document.getElementById('btnJswRefresh').addEventListener('click', async () => {
  await jswRefresh(false);
  jswRenderTree();
  toast('已刷新');
});
// 文件树头部的问题角标：点开是语法问题列表，点条目跳到出错行
document.getElementById('btnJswProblems').addEventListener('click', (ev) => {
  ev.stopPropagation();
  jswToggleProbPop();
});
// 文件树空白处右键：即使删光了文件也能进回收站
jswEl.tree.addEventListener('contextmenu', (ev) => {
  if (ev.target.closest('.jsw-node')) return; // 节点上由 jswNodeMenu 处理
  ev.preventDefault();
  showCtxMenu(ev.clientX, ev.clientY, [
    { label: '新建文件…', run: () => jswNewFile('') },
    { label: '新建目录…', run: () => jswNewDir('') },
    { sep: true },
    { label: '回收站…', hint: '恢复删除的文件', run: () => jswToggleTrashPop(ev) },
  ]);
});
// 点页面别处收起两个浮层（和上下文菜单同一套习惯）
document.addEventListener('click', (ev) => {
  if (ev.target.closest('#btnJswProblems') || ev.target.closest('#jswProbPop')
    || ev.target.closest('#jswTrashPop') || ev.target.closest('#ctxMenu')) return;
  jswClosePops();
});

// 供 app.js / ui_check.js 用
window.openJSApp = openJSApp;
// 左树点站点：打开 Web 站点并直接落到那个站点
window.openJSAppSite = async (name) => {
  await openJSApp();
  if (name && jsaSites.some((x) => x.name === name)) {
    jsaSel = name;
    jsaPaint();
  }
};
window.jsappSite = () => jsaSel || '';
// 左树点「站点管理」：回到全部站点（不落在某个站点上）
window.openJSAppOverview = async () => {
  jsaSel = '';
  await openJSApp();
};
// 工作台：左栏列出所有网站站点（控制台专用站点不在这里），右边先给当前端口
// 对应的那个站点；从控制台端口进来时匹配不到，落到第一个网站站点（default）。
window.openJSAppWork = async () => {
  const port = String(location.port || '80');
  const first = jsaSites.find(x => String(x.port) === port) || jsaSites[0];
  jsaSel = first ? first.name : '';
  await openJSApp();
};
// 概览数据挂到 window 上：回归脚本要拿它核对"卡片数 = 脚本数"，
// 而顶层 const/let 不进 window。
Object.defineProperty(window, 'jsappData', { get: () => jsappData });
window.closeJSApp = closeJSApp;
window.closeJSAppIfOpen = closeJSAppIfOpen;
window.openWorkspace = openWorkspace;
window.closeWorkspace = closeWorkspace;
window.openScriptFile = openWorkspace; // 旧名字：等号同义（打开工作区并定位到该文件）
window.jswOpen = jswOpen;
window.jswNewFile = jswNewFile;
window.jswNewDir = jswNewDir;
window.jswDelete = jswDelete;
window.jswCloseDeletedTabs = jswCloseDeletedTabs;
window.jswRename = jswRename;
window.jswSave = jswSave;
window.jswRun = jswRun;
window.jswRunSource = jswRunSource;
window.jswRunFile = jswRunFile;
window.jswEnsureResultTab = jswEnsureResultTab;
window.jswEnsureViewTab = jswEnsureViewTab;
window.jswShowView = jswShowView;
window.jswOpenResultWindow = jswOpenResultWindow;
window.jswNodeMenu = jswNodeMenu;
window.jswReloadTab = jswReloadTab;
window.jswToggleProbPop = jswToggleProbPop;
window.jswToggleTrashPop = jswToggleTrashPop;
window.jswRefreshProblems = jswRefreshProblems;

/* ───────────── 面板拖拽 ─────────────
   竖条改左侧文件树宽度，横条改底部输出面板高度。
   和 app.js 的 editor-resize 同一套：pointer 事件 + setPointerCapture，
   夹在上下限之间，双击回默认，尺寸写 localStorage（刷新后还在）。
   宽度/高度走 CSS 变量，所以窄屏默认（170px）和预览加高都不冲突。 */
(function initJswSplits() {
  const body = document.querySelector('.jsw-body');
  const side = document.querySelector('.jsw-side');
  const vGrip = document.getElementById('jswSideSplit');
  const aiBar = document.getElementById('jswAI');
  const aiGrip = document.getElementById('jswAISplit');
  if (!body || !side || !vGrip) return;

  const SKEY = 'jsw.sideW', AKEY = 'jsw.aiW';
  // 存过才写 inline 变量；没存过就留空，让 CSS 默认值生效
  const stored = k => { const n = Number(localStorage.getItem(k)); return Number.isFinite(n) && n > 0 ? n : 0; };
  const refreshCM = () => { for (const t of jsw.tabs) if (t.cm) t.cm.refresh(); };

  let sideW = stored(SKEY), aiW = stored(AKEY);
  if (sideW) side.style.setProperty('--jsw-side-w', sideW + 'px');
  if (aiW && aiBar) aiBar.style.setProperty('--jsw-ai-w', aiW + 'px');

  // 编辑区至少留 420px 宽，别把代码区挤没
  const clampSide = w => Math.max(140, Math.min(w, Math.max(180, body.clientWidth - 420)));
  // 右栏：往左拖变宽（vr = 反向 v）；给编辑区+文件树至少留 480px。
  // 下限 320 对齐 CSS min-width —— 再窄底部图标按钮就该挤爆了。
  const clampAI = w => Math.max(320, Math.min(w, Math.max(340, body.clientWidth - 480)));

  // 通用拖拽：axis=v 用 X 位移(往右变宽)，vr 用 X 反向(往左变宽)
  function bind(grip, axis, cls, getStart, clamp, apply, save, reset) {
    grip.addEventListener('pointerdown', ev => {
      if (ev.button !== 0) return;
      ev.preventDefault();
      const startPos = (axis === 'v' || axis === 'vr') ? ev.clientX : ev.clientY;
      const startSize = getStart();
      let cur = startSize;
      document.body.classList.add('jsw-resizing', cls);
      try { grip.setPointerCapture(ev.pointerId); } catch (e) {}

      const move = e => {
        const pos = (axis === 'v' || axis === 'vr') ? e.clientX : e.clientY;
        const delta = axis === 'v' ? pos - startPos
          : axis === 'vr' ? startPos - pos : startPos - pos;
        cur = clamp(startSize + delta);
        apply(cur);
      };
      const end = () => {
        document.body.classList.remove('jsw-resizing', cls);
        grip.removeEventListener('pointermove', move);
        grip.removeEventListener('pointerup', end);
        grip.removeEventListener('pointercancel', end);
        try { grip.releasePointerCapture(ev.pointerId); } catch (e) {}
        save(cur);
      };
      grip.addEventListener('pointermove', move);
      grip.addEventListener('pointerup', end);
      grip.addEventListener('pointercancel', end);
    });
    // 双击回默认：清 inline 变量 + 清记忆，CSS 默认值立刻接管
    grip.addEventListener('dblclick', ev => { ev.preventDefault(); reset(); });
  }

  bind(vGrip, 'v', 'jsw-resizing-v',
    () => side.getBoundingClientRect().width,
    clampSide,
    w => { sideW = w; side.style.setProperty('--jsw-side-w', w + 'px'); refreshCM(); },
    w => localStorage.setItem(SKEY, String(Math.round(w))),
    () => { sideW = 0; side.style.removeProperty('--jsw-side-w'); localStorage.removeItem(SKEY); refreshCM(); });

  if (aiBar && aiGrip) {
    bind(aiGrip, 'vr', 'jsw-resizing-v',
      () => aiBar.getBoundingClientRect().width,
      clampAI,
      w => { aiW = w; aiBar.style.setProperty('--jsw-ai-w', w + 'px'); refreshCM(); },
      w => localStorage.setItem(AKEY, String(Math.round(w))),
      () => { aiW = 0; aiBar.style.removeProperty('--jsw-ai-w'); localStorage.removeItem(AKEY); refreshCM(); });
  }

  // 窗口缩小后把记住的尺寸夹回来，别让面板顶到编辑器
  window.addEventListener('resize', () => {
    if (sideW) {
      const w = clampSide(sideW);
      if (w !== sideW) { sideW = w; side.style.setProperty('--jsw-side-w', w + 'px'); refreshCM(); }
    }
    if (aiW && aiBar) {
      const w = clampAI(aiW);
      if (w !== aiW) { aiW = w; aiBar.style.setProperty('--jsw-ai-w', w + 'px'); refreshCM(); }
    }
  });
})();

// 深链：本文件全部定义完之后再打开，不依赖 app.js 的定时器
// （外部脚本 fetch 期间定时器可能先跑，那时这里还没定义）。
if (location.hash === '#jsapp') openJSApp();
// #edit：从别的站点的「内容」卡跳过来，落地直接进编辑页
if (location.hash === '#edit') {
  openJSApp().then(() => openWorkspace('')).catch(() => {});
}

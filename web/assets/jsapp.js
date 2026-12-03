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
  toggleMonitor(false);
  if (!settingsPanel.classList.contains('hidden')) closeSettings(true);
  jsappPanel.classList.remove('hidden');
  jsfilePanel.classList.add('hidden');
  syncTopNav();
  document.getElementById('jsappDB').textContent =
    (document.getElementById('dbSelect') || {}).value || 'godb';
  jsappBody.innerHTML = '';
  jsappBody.appendChild(el('div', 'set-hint', '加载中…'));
  try {
    const d = await api('/api/jsapp');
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
  jsappPanel.classList.add('hidden');
  syncTopNav();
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

function renderJSApp(d) {
  document.getElementById('jsappRoot').textContent = '脚本目录：' + (d.webRoot || '未知');
  const o = d.overview || {};

  // ---- 顶部大数字 ----
  const errRate = o.calls ? (o.errors / o.calls) * 100 : 0;
  const kpis = el('div', 'jsa-kpis');
  kpis.appendChild(kpi('脚本', o.scripts || 0, 'web/ 下的 .js'));
  kpis.appendChild(kpi('累计调用', o.calls || 0, '本次启动以来'));
  kpis.appendChild(kpi('错误', o.errors || 0,
    o.calls ? (Math.round(errRate * 10) / 10) + '% 的请求失败' : '还没有请求', (o.errors || 0) > 0));
  kpis.appendChild(kpi('超时', o.timeouts || 0, '超过 ' + (o.timeoutSec || 5) + ' 秒被中断', (o.timeouts || 0) > 0));
  kpis.appendChild(kpi('平均耗时', msText(o.avgMs, o.calls),
    'P95 ' + msText(o.p95Ms, o.calls)));
  kpis.appendChild(kpi('最慢一次', msText(o.maxMs, o.calls), '单个请求'));
  jsappBody.appendChild(kpis);

  jsappBody.appendChild(trendChart(d.trend));

  // 概览只回答"现在怎么样"：谁在报错、谁慢、刚才发生了什么。
  // 接口清单不在这里列 —— 那是工作区资源管理器的事，列在统计页会把
  // 仪表盘挤成一张目录表（也正是最初"页面看着很满"的原因之一）。
  const scripts = d.scripts || [];
  if (!scripts.length) {
    jsappBody.appendChild(el('div', 'jsa-empty',
      '还没有脚本。点右上「工作区」新建一个，或直接放一个 .js 进 ' + (d.webRoot || 'web/') + '。'));
  }

  // ---- 慢接口 + 最近请求：并排 ----
  // 一个占左、一个占右。分两行的话，慢接口那栏常常只有两三行，
  // 右半边会留一大片空白 —— 仪表盘最忌讳"看着像没加载完"。
  const cols = el('div', 'jsa-cols');

  const left = el('div', 'jsa-col');
  left.appendChild(el('div', 'jsa-sec-title', '最慢的 5 个'));
  const slow = (d.byScript || []).slice().filter((x) => x.maxMs > 0)
    .sort((a, b) => b.maxMs - a.maxMs).slice(0, 5);
  left.appendChild(slowBars(slow, o.calls || 0));
  cols.appendChild(left);

  const right = el('div', 'jsa-col');
  right.appendChild(el('div', 'jsa-sec-title', '最近请求'));
  right.appendChild(recentTable(d.recent));
  cols.appendChild(right);

  jsappBody.appendChild(cols);
}

/* ───────────── 工作区 ───────────── */

const jswEl = {
  panel: document.getElementById('jsfilePanel'),
  tree: document.getElementById('jswTree'),
  tabs: document.getElementById('jswTabs'),
  editors: document.getElementById('jswEditors'),
  panelBody: document.getElementById('jswPanelBody'),
  probCount: document.getElementById('jswProbCount'),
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
  panel: 'problems',   // problems | output | run
  runOut: null,        // 上一次试运行结果
  host: '',            // 站点根，显示用
};

function jswTab(path) {
  return jsw.tabs.find((t) => t.path === path) || null;
}

function jsHintOptions() {
  return {
    hint: (cm) => (window.GojsHint ? window.GojsHint.complete(cm) : null),
    completeSingle: false,
    completeOnSingleClick: true,
  };
}

// askConfirm 是一个轻量确认框（不要求手打名字）。
// 危险操作走 confirmDanger（删表/清库那套），这里只用于"知道一下"。
function askConfirm(opt) {
  const modal = document.getElementById('askModal');
  document.getElementById('askTitle').textContent = opt.title || '确认';
  document.getElementById('askDesc').textContent = opt.desc || '';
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
  cancel.textContent = opt.cancelText || '取消';
  modal.classList.remove('hidden');
  ok.focus();

  return new Promise((resolve) => {
    let done = false;
    const finish = (v) => {
      if (done) return;
      done = true;
      modal.classList.add('hidden');
      ok.removeEventListener('click', onOk);
      cancel.removeEventListener('click', onCancel);
      document.getElementById('askClose').removeEventListener('click', onCancel);
      resolve(v);
    };
    const onOk = () => finish(true);
    const onCancel = () => finish(false);
    ok.addEventListener('click', onOk);
    cancel.addEventListener('click', onCancel);
    document.getElementById('askClose').addEventListener('click', onCancel);
  });
}

// openWorkspace 是"进工作区"的统一入口：可选带一个要打开的文件。
//
// 从概览进来时先确认一句：工作区里改的是**线上正在跑的代码**，保存就生效。
// 只在这一层拦（工作区内部切文件不再问）—— 每次开文件都弹一遍就成噪音了。
async function openWorkspace(path) {
  if (jswEl.panel.classList.contains('hidden')) {
    const ok = await askConfirm({
      title: '进入工作区',
      desc: '这里改的是正在运行的脚本。',
      lines: [
        '保存后立即生效，正在服务的接口下一个请求就用新代码，不用重启。',
        '保存前会自动备份上一版（.jsapp-backup）；删除会进回收站（.jsapp-trash），能捞回来。',
      ],
      okText: '进入工作区',
      cancelText: '先不进',
    });
    if (!ok) return;
  }
  toggleMonitor(false);
  if (!settingsPanel.classList.contains('hidden')) closeSettings(true);
  jsappPanel.classList.add('hidden');
  jswEl.panel.classList.remove('hidden');
  syncTopNav();

  await jswRefresh(false);
  if (path) {
    await jswOpen(path);
  } else if (jsw.active) {
    jswActivate(jsw.active);
  } else {
    jswRenderTabs();
    jswRenderEditorEmpty();
  }
  jswRenderPanel();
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
  syncTopNav();
  // 回概览：脚本可能改过，统计也可能变了
  openJSApp();
}

// jswRefresh 重新拉清单（树与"上次改动时间"都靠它）。
// 不重建已打开的标签 —— 那会把没保存的内容冲掉。
async function jswRefresh(rerender = true) {
  let d;
  try {
    d = await api('/api/jsapp');
  } catch (e) {
    toast('读取脚本清单失败：' + e.message, true);
    return;
  }
  if (d.error) {
    toast(d.error, true);
    return;
  }
  jsw.scripts = d.scripts || [];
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

function buildTree() {
  const root = { name: 'web', path: '', kids: [], files: [] };
  const byPath = { '': root };
  for (const dir of jsw.dirs) {
    const parent = dir.indexOf('/') >= 0 ? dir.slice(0, dir.lastIndexOf('/')) : '';
    const node = { name: dir.slice(dir.lastIndexOf('/') + 1), path: dir, kids: [], files: [] };
    (byPath[parent] || root).kids.push(node);
    byPath[dir] = node;
  }
  for (const sc of jsw.scripts) {
    const parent = sc.path.indexOf('/') >= 0 ? sc.path.slice(0, sc.path.lastIndexOf('/')) : '';
    (byPath[parent] || root).files.push(sc);
  }
  return root;
}

function jswRenderTree() {
  const box = jswEl.tree;
  box.innerHTML = '';
  const root = buildTree();

  const walk = (node, depth) => {
    const pad = 8 + depth * 12;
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
      box.appendChild(row);
      if (open) walk(kid, depth + 1);
    }
    for (const f of node.files) {
      const tab = jswTab(f.path);
      const row = el('div', 'jsw-node jsw-file' + (jsw.active === f.path ? ' on' : ''));
      row.style.paddingLeft = (pad + 12) + 'px';
      row.appendChild(el('span', 'jsw-caret', ''));
      row.appendChild(el('span', 'jsw-name', f.path.slice(f.path.lastIndexOf('/') + 1)));
      if (tab && tab.dirty) row.appendChild(el('span', 'jsw-dot', '●'));
      row.title = f.url + (f.summary ? '\n' + f.summary : '');
      row.addEventListener('click', () => jswOpen(f.path));
      row.addEventListener('contextmenu', (ev) => {
        ev.preventDefault();
        ev.stopPropagation();
        jswNodeMenu(ev, f.path, false);
      });
      box.appendChild(row);
    }
  };
  walk(root, 0);

  if (!jsw.scripts.length && !jsw.dirs.length) {
    box.appendChild(el('div', 'jsa-empty', '这里还没有文件。右上角 + 新建一个。'));
  }
  // 侧栏只有 232px：字写长了会折成两行，反而看不清
  jswEl.sideFoot.textContent = jsw.scripts.length + ' 脚本'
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
    const name = t.path.slice(t.path.lastIndexOf('/') + 1);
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
    tab.title = t.path;
    box.appendChild(tab);
  }
  if (!jsw.tabs.length) {
    box.appendChild(el('div', 'jsw-tab-empty', '没有打开的文件 —— 从左边点一个'));
  }
}

function jswRenderEditorEmpty() {
  const old = jswEl.editors.querySelector('.jsw-welcome');
  if (old) old.remove();
  const box = el('div', 'jsw-welcome');
  box.appendChild(el('div', 'jsw-welcome-title', '工作区'));
  box.appendChild(el('div', 'jsw-welcome-body',
    '左边是站点目录（' + (jsw.host || 'web/') + '），点文件打开，改完 Ctrl+S 保存。\n'
    + '右键文件可以新建、改名、删除（删除会进回收站，能捞回来）。'));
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
    mode: 'gojs',
    theme: 'godb',
    lineNumbers: true,
    lineWrapping: false,
    indentUnit: 2,
    tabSize: 2,
    readOnly: !tab.canEdit,
    placeholder: '（空文件）',
    hintOptions: jsHintOptions(),
    extraKeys: {
      'Ctrl-Space': 'autocomplete',
      'Ctrl-S': () => { jswSave(tab.path); return false; },
      'Cmd-S': () => { jswSave(tab.path); return false; },
      'Ctrl-Enter': () => { jswRun(tab.path); return false; },
      'Cmd-Enter': () => { jswRun(tab.path); return false; },
      'Ctrl-W': () => { jswCloseTab(tab.path); return false; },
      'Cmd-W': () => { jswCloseTab(tab.path); return false; },
    },
  });

  // 打字就弹补全：正在写一个词（re）、刚打完点号（Response.）、
  // 刚开了注解里的引号（GojsSchema["…）。空格/逗号/括号之后不弹 ——
  // 那会儿弹出来只会挡住下一行代码。
  cm.on('inputRead', (c, ch) => {
    if (c.state.completionActive) return;
    const typed = (ch.text || []).join('');
    const last = typed.slice(-1);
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
    c.showHint(jsHintOptions());
  });
  attachHover(cm);

  cm.on('change', () => {
    if (!tab.canEdit || tab.loading) return;
    if (!tab.dirty) {
      tab.dirty = true;
      jswRenderTabs();
      jswRenderTree();
      jswSyncHead();
    }
    // 300ms 防抖：边打字边验，但不至于每敲一个键发一次请求
    clearTimeout(tab.timer);
    tab.timer = setTimeout(() => jswCheck(tab.path), 300);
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
    d = await api('/api/jsapp/file?path=' + encodeURIComponent(path));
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
    error: d.error || null,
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
  if (d.error) {
    jswMarkError(tab, d.error.line);
    jswSetPanel('problems');
  }
  const broken = (d.modules || []).filter((m) => m.error);
  if (broken.length) {
    toast(broken.map((m) => 'require("' + m.spec + '")：' + m.error).join('；'), true);
  }
  if (tab.canEdit) cm.focus();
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

function jswCloseTab(path) {
  const idx = jsw.tabs.findIndex((t) => t.path === path);
  if (idx < 0) return;
  const tab = jsw.tabs[idx];
  if (tab.dirty && !confirm('「' + path + '」还有未保存的改动，确定关闭？')) return;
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
  jswRenderPanel();
}

// 标题栏：当前文件 + 大小/时间/未保存
function jswSyncHead() {
  const tab = jswTab(jsw.active);
  if (!tab) {
    jswEl.path.textContent = '未打开文件';
    jswEl.meta.textContent = '';
  } else {
    jswEl.path.textContent = tab.path;
    const bits = [];
    bits.push((tab.size / 1024).toFixed(tab.size < 1024 ? 2 : 1) + ' KB');
    if (tab.mtime) bits.push(tab.mtime.slice(5, 19).replace('T', ' '));
    if (tab.dirty) bits.push('未保存');
    if (!tab.canEdit) bits.push('只读（远程会话不能改脚本）');
    jswEl.meta.textContent = bits.join(' · ');
    jswEl.meta.classList.toggle('jsf-dirty', !!tab.dirty);
  }
  const saveBtn = document.getElementById('btnJSFileSave');
  const runBtn = document.getElementById('btnJSFileRun');
  const anyDirty = jsw.tabs.filter((t) => t.dirty).length;
  if (saveBtn) saveBtn.disabled = !tab || !tab.canEdit;
  if (runBtn) runBtn.disabled = !tab || !tab.canEdit;
  const maybe = document.getElementById('btnJSFileMaybe');
  if (maybe) {
    maybe.classList.toggle('hidden', anyDirty < 2);
    maybe.textContent = '全部保存（' + anyDirty + '）';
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
  let r;
  try {
    r = await api('/api/jsapp/check', { path: tab.path, content: tab.cm.getValue() });
  } catch (e) {
    return; // 检查失败不该打断写代码
  }
  if (r && r.ok) {
    if (tab.error) {
      tab.error = null;
      jswMarkError(tab, 0);
      jswRenderPanel();
    }
    return;
  }
  const e = (r && r.error) || {};
  tab.error = { line: e.line || 1, col: e.col || 1, message: e.message || '语法检查失败' };
  jswMarkError(tab, tab.error.line);
  jswRenderPanel();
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
    res = await fetch('/api/jsapp/file?path=' + encodeURIComponent(tab.path), {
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
  jswMarkError(tab, 0);
  jswRenderTabs();
  jswRenderTree();
  jswSyncHead();
  jswRenderPanel();
  if (!silent) toast('已保存 —— 下次请求即生效（不用重启）');
  return true;
}

async function jswSaveAll() {
  for (const t of jsw.tabs.filter((x) => x.dirty)) {
    await jswSave(t.path, true);
  }
  toast('已保存全部改动');
}

/* ---- 底部面板：问题 / 输出 / 试运行 ---- */

function jswSetPanel(name) {
  jsw.panel = name;
  for (const b of document.querySelectorAll('.jsw-ptab')) {
    b.classList.toggle('on', b.dataset.p === name);
  }
  jswRenderPanel();
}

let jswBoxes = null;

// 三个面板容器只建一次：切页签只是切显隐。
// 不这么做的话，从「试运行」切走再切回来，输入框里填的查询串就没了 —— 而且
// tools/ui_check.js 也要按 id 取这些东西，元素必须一直在 DOM 里。
function jswEnsureBoxes() {
  if (jswBoxes) return jswBoxes;
  const mk = () => {
    const d = el('div', 'jsw-pbox hidden');
    jswEl.panelBody.appendChild(d);
    return d;
  };
  const runBox = mk();
  runBox.appendChild(jswRunForm());
  jswBoxes = { problems: mk(), output: mk(), run: runBox };
  return jswBoxes;
}

function jswRenderPanel() {
  const boxes = jswEnsureBoxes();
  for (const k of ['problems', 'output', 'run']) {
    boxes[k].classList.toggle('hidden', jsw.panel !== k);
  }

  // 问题数一直显示：切到别的页签也知道有没有错
  const problems = jsw.tabs.filter((t) => t.error);
  jswEl.probCount.textContent = problems.length;
  jswEl.probCount.className = 'jsw-pcount' + (problems.length ? ' bad' : '');

  // 问题列表
  const pbox = boxes.problems;
  pbox.innerHTML = '';
  if (!problems.length) {
    pbox.appendChild(el('div', 'jsa-empty', '没有语法问题。改完停手 300ms 自动检查。'));
  } else {
    for (const t of problems) {
      const row = el('div', 'jsw-prob');
      row.appendChild(el('span', 'jsw-prob-file', t.path));
      row.appendChild(el('span', 'jsw-prob-pos', t.error.line + ':' + t.error.col));
      row.appendChild(el('span', 'jsw-prob-msg', t.error.message));
      row.addEventListener('click', () => {
        jswActivate(t.path);
        if (t.cm) {
          t.cm.setCursor({ line: Math.max(0, t.error.line - 1), ch: Math.max(0, t.error.col - 1) });
          t.cm.focus();
        }
      });
      pbox.appendChild(row);
    }
  }

  // 输出：上一次试运行的结果
  const obox = boxes.output;
  obox.innerHTML = '';
  const out = jsw.runOut;
  if (!out) {
    obox.appendChild(el('div', 'jsa-empty', '还没有运行记录。切到「试运行」跑一次。'));
  } else {
    obox.appendChild(el('div', 'jsw-out-meta' + (out.ok ? ' ok' : ' bad'),
      out.method + ' ' + out.path + ' → ' + out.status + ' · ' + out.ms + ' ms'
      + (out.truncated ? ' · 响应已截断' : '')));
    const pre = document.createElement('pre');
    pre.className = 'jsw-out-body';
    pre.textContent = out.body;
    obox.appendChild(pre);
  }
}

let jswRunFormEl = null;

function jswRunForm() {
  if (jswRunFormEl) return jswRunFormEl;
  const box = el('div', 'jsf-run');
  box.id = 'jsfileRunBar';

  const method = document.createElement('select');
  method.id = 'jsfileRunMethod';
  method.className = 'jsf-run-method';
  method.title = '请求方法';
  for (const m of ['GET', 'POST', 'PUT', 'DELETE']) {
    const o = document.createElement('option');
    o.textContent = m;
    method.appendChild(o);
  }
  box.appendChild(method);

  const query = document.createElement('input');
  query.id = 'jsfileRunQuery';
  query.className = 'jsf-run-input';
  query.spellcheck = false;
  query.placeholder = '查询串，如 page=2&dept=1';
  box.appendChild(query);

  const bodyIn = document.createElement('input');
  bodyIn.id = 'jsfileRunBody';
  bodyIn.className = 'jsf-run-input jsf-run-body';
  bodyIn.spellcheck = false;
  bodyIn.placeholder = '请求体（POST/PUT）；{…} 当 JSON，a=1&b=2 当表单';
  box.appendChild(bodyIn);

  const run = document.createElement('button');
  run.id = 'btnJSFileRun2';
  run.type = 'button';
  run.className = 'btn btn-sm';
  run.textContent = '运行';
  run.title = '保存并运行（Ctrl+Enter）';
  run.addEventListener('click', () => jswRun(jsw.active));
  box.appendChild(run);

  const meta = document.createElement('span');
  meta.id = 'jsfileRunMeta';
  meta.className = 'jsf-run-meta';
  box.appendChild(meta);

  const out = document.createElement('pre');
  out.id = 'jsfileRunOut';
  out.className = 'jsf-run-out hidden';
  box.appendChild(out);

  // 回车直接跑：查询串/请求体里敲回车就是「试一下」
  for (const inp of [query, bodyIn]) {
    inp.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        jswRun(jsw.active);
      }
    });
  }
  jswRunFormEl = box;
  return box;
}

async function jswRun(path) {
  const tab = jswTab(path);
  if (!tab) {
    toast('先打开一个文件', true);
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

  const form = jswRunForm();
  const method = form.querySelector('#jsfileRunMethod').value;
  const query = form.querySelector('#jsfileRunQuery').value.trim();
  const withBody = method === 'POST' || method === 'PUT';
  const body = withBody ? form.querySelector('#jsfileRunBody').value : '';
  const meta = form.querySelector('#jsfileRunMeta');
  const out = form.querySelector('#jsfileRunOut');
  const btn = form.querySelector('#btnJSFileRun2');

  btn.disabled = true;
  meta.textContent = '运行中…';
  meta.className = 'jsf-run-meta';
  try {
    const d = await api('/api/jsapp/run', { path: tab.path, method, query, body });
    if (d && d.error) {
      meta.textContent = d.error;
      meta.className = 'jsf-run-meta bad';
      out.textContent = '';
      out.classList.add('hidden');
      return;
    }
    const ok = d.status >= 200 && d.status < 400;
    meta.textContent = d.status + ' · ' + (d.ms < 1 ? '<1' : Math.round(d.ms)) + ' ms'
      + (d.truncated ? ' · 响应已截断' : '');
    meta.className = 'jsf-run-meta ' + (ok ? 'ok' : 'bad');
    const text = prettyRunBody(d.body);
    out.textContent = text;
    out.classList.remove('hidden');
    jsw.runOut = { path: tab.path, method: method, status: d.status, ms: d.ms, body: text, ok: ok, truncated: d.truncated };
    // 跑完顺手切到「输出」：结果就是这一下的重点
    jswSetPanel('output');
  } catch (e) {
    meta.textContent = '运行失败：' + e.message;
    meta.className = 'jsf-run-meta bad';
  } finally {
    btn.disabled = false;
  }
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

/* ---- 文件增删改 ---- */

async function jswFileOp(op, payload) {
  let r;
  try {
    r = await api('/api/jsapp/' + op, payload);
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
  const hint = dirPath ? dirPath + '/name.js' : 'api/name.js';
  const path = prompt('新文件的路径（相对站点目录，写 .js 才会成为接口）', hint);
  if (!path) return;
  const r = await jswFileOp('new', { path: path.trim() });
  if (!r) return;
  await jswRefresh(false);
  jswRenderTree();
  // 等打开完成再提示：不等的话紧接着读编辑器会拿到上一个文件的内容
  if (/\.js$/i.test(r.path || '')) await jswOpen(r.path);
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

async function jswDelete(path) {
  const isDir = jsw.dirs.indexOf(path) >= 0;
  const hint = isDir
    ? '会连同目录里的文件一起进回收站（不再出现在接口列表里）。'
    : '会从接口列表里消失，文件进回收站。';
  if (!confirm('删除 ' + path + '？\n' + hint + '\n（回收站在数据目录的 .jsapp-trash 下，能捞回来）')) return;
  const r = await jswFileOp('delete', { path: path });
  if (!r) return;

  // 被删的东西如果开着，把相关标签一起关掉（不询问：文件已经不在磁盘上了）
  for (const t of jsw.tabs.slice()) {
    if (t.path === path || t.path.startsWith(path + '/')) {
      const idx = jsw.tabs.indexOf(t);
      clearTimeout(t.timer);
      if (t.pane) t.pane.remove();
      jsw.tabs.splice(idx, 1);
      if (jsw.active === t.path) {
        jsw.active = '';
        jsfileCM = null;
      }
    }
  }
  await jswRefresh(false);
  jswRenderTree();
  jswRenderTabs();
  if (!jsw.active) {
    jswSyncHead();
    jswRenderEditorEmpty();
  }
  toast('已删除，回收站：' + (r.trash || ''));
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
    items.push({ sep: true });
  }
  items.push({ label: '重命名 / 移动…', hint: '改路径就是移动', run: () => jswRename(path) });
  items.push({ label: '删除', hint: '进回收站', danger: true, run: () => jswDelete(path) });
  showCtxMenu(ev.clientX, ev.clientY, items);
}

/* ---- 按钮接线 ---- */

document.getElementById('btnJSApp').addEventListener('click', openJSApp);
document.getElementById('btnJSAppClose').addEventListener('click', closeJSApp);
document.getElementById('btnJSAppWorkspace').addEventListener('click', () => openWorkspace(''));
document.getElementById('btnJSAppClear').addEventListener('click', async () => {
  if (!confirm('清空运行统计？脚本本身不受影响。')) return;
  await api('/api/jsapp', { action: 'reset' });
  openJSApp();
});

document.getElementById('btnJSFileClose').addEventListener('click', closeWorkspace);
document.getElementById('btnJSFileSave').addEventListener('click', () => {
  if (jsw.active) jswSave(jsw.active);
});
document.getElementById('btnJSFileRun').addEventListener('click', () => {
  if (!jsw.active) { toast('先打开一个文件', true); return; }
  jswSetPanel('run');
  jswRun(jsw.active);
});
document.getElementById('btnJSFileMaybe').addEventListener('click', jswSaveAll);
document.getElementById('btnJSFileZen').addEventListener('click', () => jswSetZen(!jswZen()));

// 专注模式下 Esc 先退专注（捕获阶段抢在 app.js 的全局 Esc 之前）
document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape' || !jswZen()) return;
  if (!document.getElementById('askModal').classList.contains('hidden')) return;
  jswSetZen(false);
  e.stopPropagation();
}, true);

document.getElementById('btnJswNewFile').addEventListener('click', () => jswNewFile(''));
document.getElementById('btnJswNewDir').addEventListener('click', () => jswNewDir(''));
document.getElementById('btnJswRefresh').addEventListener('click', async () => {
  await jswRefresh(false);
  jswRenderTree();
  toast('已刷新');
});

for (const b of document.querySelectorAll('.jsw-ptab')) {
  b.addEventListener('click', () => jswSetPanel(b.dataset.p));
}

// 供 app.js / ui_check.js 用
window.openJSApp = openJSApp;
// 概览数据挂到 window 上：回归脚本要拿它核对"卡片数 = 脚本数"，
// 而顶层 const/let 不进 window。
Object.defineProperty(window, 'jsappData', { get: () => jsappData });
window.closeJSApp = closeJSApp;
window.openWorkspace = openWorkspace;
window.closeWorkspace = closeWorkspace;
window.openScriptFile = openWorkspace; // 旧名字：等号同义（打开工作区并定位到该文件）
window.jswOpen = jswOpen;
window.jswNewFile = jswNewFile;
window.jswNewDir = jswNewDir;
window.jswDelete = jswDelete;
window.jswRename = jswRename;
window.jswSave = jswSave;

// 深链：本文件全部定义完之后再打开，不依赖 app.js 的定时器
// （外部脚本 fetch 期间定时器可能先跑，那时这里还没定义）。
if (location.hash === '#jsapp') openJSApp();

'use strict';

// ---------------- 编辑器 ----------------
//
// 用 CodeMirror 5（vendor 里，不走 CDN）做 SQL 高亮 + 智能提示。它把 textarea
// 藏起来换成自己的 DOM，所以这里包一层 `editor` 适配器：上层代码继续写
// `editor.value` / `editor.focus()`，底下走 CodeMirror 还是原生 textarea 由
// cm 是否为 null 决定 —— 万一 vendor 脚本没加载起来，编辑区照样能用。
const editorEl = document.getElementById('editor');
let cm = null; // CodeMirror 实例；null 表示退回原生 textarea

const editor = {
  get value() { return cm ? cm.getValue() : editorEl.value; },
  set value(v) {
    const text = v == null ? '' : String(v);
    if (cm) {
      cm.setValue(text);
      cm.setCursor({ line: cm.lineCount() - 1, ch: 0 });
    } else {
      editorEl.value = text;
    }
    autoSize();
  },
  // append 把一段 SQL 接到末尾（不覆盖正在写的内容）。走 replaceRange 而不是 setValue，
  // 否则一次 Ctrl+Z 都回不去。
  append(sql) {
    if (cm) {
      const line = cm.lineCount() - 1;
      const tail = cm.getLine(line);
      cm.replaceRange((tail.trim() ? '\n' : '') + sql, { line, ch: tail.length });
      cm.setCursor({ line: cm.lineCount() - 1, ch: 0 });
      cm.focus();
      autoSize();
      return;
    }
    const cur = editorEl.value;
    editorEl.value = (cur.trim() ? cur.replace(/\s+$/, '') + '\n' : '') + sql;
    autoSize();
    editorEl.focus();
  },
  focus() { if (cm) cm.focus(); else editorEl.focus(); },
  getBoundingClientRect() {
    return (cm ? cm.getWrapperElement() : editorEl).getBoundingClientRect();
  },
};
const treeEl = document.getElementById('schemaTree');
const txBar = document.getElementById('txBar');
const txText = document.getElementById('txText');
const txPill = document.getElementById('txPill');

// ---------- 皮肤 ----------
// 颜色全在 CSS 变量里，这里只负责切 html[data-theme]，并把选择记在本机。
const THEME_KEY = 'godb.theme';
// 第一次打开用哪套皮肤。深色是 CSS 里的 :root（不加属性），所以「默认」和
// 「无属性」不是一回事：选深色会主动清掉属性，首次访问则要先写上 data-theme="steel"。
const DEFAULT_THEME = 'steel';
// 顺序即设置页里的展示顺序；默认的那套排第一。
// 深色系三套在前（科技灰 / 深色 / 极光），浅色系三套在后，色点那排看过去是
// 从暗到亮的一条渐变，比按加入时间乱排好找。
const THEME_LIST = [
  { id: 'steel', name: '科技灰' },
  { id: 'dark', name: '深色' },
  { id: 'aurora', name: '极光' },
  { id: 'sky', name: '淡蓝' },
  { id: 'taro', name: '芋紫' },
  { id: 'mint', name: '薄荷绿' },
];
const THEMES = THEME_LIST.map(t => t.id);

function applyTheme(name, save) {
  if (!THEMES.includes(name)) name = DEFAULT_THEME;
  // 深色是默认值，挂在 :root 上，所以不加属性即可
  if (name === 'dark') {
    document.documentElement.removeAttribute('data-theme');
  } else {
    document.documentElement.setAttribute('data-theme', name);
  }
  // 皮肤按钮现在渲染在设置页里，每次都是新建的元素，所以这里按当前 DOM 查
  for (const pick of document.querySelectorAll('.theme-pick')) {
    pick.setAttribute('aria-pressed', String(pick.dataset.theme === name));
  }
  syncSkinDot();
  // 只有用户点按钮时才记为偏好；链接参数（?theme=）只是当次预览
  if (save) {
    try { localStorage.setItem(THEME_KEY, name); } catch (e) {}
  }
}

/* 顶栏那个皮肤圆点：左半是皮肤底色、右半是主色（CSS 里 `.theme-dot-*` 的斜切），
   点开是一排六套的圆点。为什么不把六个点直接摊在顶栏：顶栏本来就挤，
   而换皮肤是低频操作 —— 收一层，不占地方，也不用为了看一眼颜色跑进设置页。 */
function currentTheme() {
  return document.documentElement.getAttribute('data-theme') || 'dark';
}

// syncSkinDot 让顶栏那颗圆点跟着当前皮肤走。这里用 id 查而不是模块级常量：
// applyTheme 在文件顶部就会被调用一次，那时 const 还在 TDZ 里，取不到就抛。
function syncSkinDot() {
  const dot = document.getElementById('skinDot');
  const btn = document.getElementById('btnSkin');
  const cur = currentTheme();
  if (dot) dot.className = 'theme-dot theme-dot-' + cur;
  if (btn) {
    const t = THEME_LIST.find(x => x.id === cur);
    btn.title = '切换皮肤（当前：' + (t ? t.name : cur) + '）';
  }
  // 菜单若已经渲染过，选中环也要跟着换
  const menu = document.getElementById('skinMenu');
  if (menu && !menu.classList.contains('hidden')) renderSkinMenu();
}

function renderSkinMenu() {
  const menu = document.getElementById('skinMenu');
  if (!menu) return;
  const cur = currentTheme();
  menu.innerHTML = '';
  for (const t of THEME_LIST) {
    const b = el('button', 'skin-item');
    b.type = 'button';
    b.dataset.theme = t.id;
    b.title = t.name;
    b.setAttribute('role', 'menuitemradio');
    b.setAttribute('aria-checked', String(t.id === cur));
    b.setAttribute('aria-label', t.name + (t.id === cur ? '（当前）' : ''));
    b.appendChild(el('span', 'theme-dot theme-dot-' + t.id));
    menu.appendChild(b);
  }
}

/* 顶栏两个下拉（皮肤 / 更多）共用一套开合：点按钮切、点外面关、Esc 关、
   aria-expanded 同步，而且**同一时刻只开一个** —— 两套各写一遍最容易出现
   「开了一个，另一个还挂在那儿」。 */
const POP_MENUS = [
  { btn: 'btnSkin', menu: 'skinMenu', render: renderSkinMenu },
  { btn: 'btnMore', menu: 'moreMenu', render: null },
];
function openPop(menuId, open) {
  const p = POP_MENUS.find(x => x.menu === menuId);
  if (!p) return;
  const menu = document.getElementById(p.menu);
  const btn = document.getElementById(p.btn);
  if (!menu || !btn) return;
  const want = open === undefined ? menu.classList.contains('hidden') : !!open;
  if (want) {
    for (const q of POP_MENUS) if (q.menu !== p.menu) openPop(q.menu, false);
    if (p.render) p.render();
  }
  menu.classList.toggle('hidden', !want);
  btn.setAttribute('aria-expanded', String(want));
}

// openSkinMenu 不传参数就是「开/关切换」（老名字留着，别处还在用）。
function openSkinMenu(open) { openPop('skinMenu', open); }

document.getElementById('btnSkin').addEventListener('click', ev => {
  ev.stopPropagation();       // 别让下面那条「点外面就关」立刻又把它关上
  openPop('skinMenu');
});
document.getElementById('btnMore').addEventListener('click', ev => {
  ev.stopPropagation();
  openPop('moreMenu');
});

// 用事件委托：设置页每次打开都会重建皮肤按钮，逐个绑会绑到已经销毁的节点上
document.addEventListener('click', ev => {
  const target = ev.target;
  const pick = target.closest && target.closest('.theme-pick');
  if (pick) applyTheme(pick.dataset.theme, true);
  const skin = target.closest && target.closest('.skin-item');
  if (skin) {
    applyTheme(skin.dataset.theme, true);
    openPop('skinMenu', false);
    return;
  }
  // 「更多」里的两项就是原来那两个按钮，它们自己的 click 负责跳转，这里只收菜单
  const mi = target.closest && target.closest('.more-item');
  if (mi) openPop('moreMenu', false);
  // 点在这套控件之外的任何地方都收起（下拉菜单的通行做法）
  if (!target.closest || !target.closest('#skinPick')) openPop('skinMenu', false);
  if (!target.closest || !target.closest('#morePick')) openPop('moreMenu', false);
});

document.addEventListener('keydown', ev => {
  if (ev.key !== 'Escape') return;
  const any = POP_MENUS.some(p => {
    const m = document.getElementById(p.menu);
    return m && !m.classList.contains('hidden');
  });
  if (any) {
    for (const p of POP_MENUS) openPop(p.menu, false);
    ev.stopPropagation();
  }
});
// 进入页面时按上次的选择点亮按钮（属性已经由 head 里的内联脚本设好了）。
// 兜底是 'dark' 而不是 DEFAULT_THEME：属性缺省等于深色（:root 就是那套变量），
// 首次访问的 'steel' 由内联脚本写上去。
applyTheme(document.documentElement.getAttribute('data-theme') || 'dark', false);

// ---------- 字号 ----------
// CSS 里所有 font-size 都是 calc(基准px * var(--fs))，所以这里只改一个变量。
const FS_KEY = 'godb.fs';
const FS_DEFAULT = 120;
const FS_MIN = 85;
const FS_MAX = 165;
const FS_STEP = 5;

function clampFs(pct) {
  if (!Number.isFinite(pct)) return FS_DEFAULT;
  // 对齐到 5% 的档位，避免链接参数带进奇怪的数字
  const snapped = Math.round(pct / FS_STEP) * FS_STEP;
  return Math.min(FS_MAX, Math.max(FS_MIN, snapped));
}

function applyFontScale(pct, save) {
  const v = clampFs(pct);
  document.documentElement.style.setProperty('--fs', (v / 100).toFixed(2));
  // 字号控件在设置页里是动态渲染的，用类名查而不是缓存的引用
  for (const node of document.querySelectorAll('.fs-value')) node.textContent = v + '%';
  for (const btn of document.querySelectorAll('.fs-btn')) {
    const step = Number(btn.dataset.fsStep);
    btn.disabled = step < 0 ? v <= FS_MIN : v >= FS_MAX;
  }
  if (save) {
    try { localStorage.setItem(FS_KEY, String(v)); } catch (e) {}
  }
  return v;
}

// 同样走委托（设置页重建后不需要重新绑定）
document.addEventListener('click', ev => {
  const btn = ev.target.closest && ev.target.closest('.fs-btn');
  if (!btn || btn.disabled) return;
  applyFontScale(clampFs(currentFsPct()) + Number(btn.dataset.fsStep) * FS_STEP, true);
});

// 当前生效的百分比（从 --fs 反推，这样链接参数 ?fs= 也算在内）
function currentFsPct() {
  const raw = getComputedStyle(document.documentElement).getPropertyValue('--fs');
  const n = parseFloat(raw);
  return Number.isFinite(n) ? Math.round(n * 100) : FS_DEFAULT;
}

applyFontScale(currentFsPct(), false);

// 最近一次 /api/schema 的结果，右键菜单和表设计器都从这里取，避免每次再请求。
let schemaCache = [];
// 当前会话是否有未提交的事务（DDL 不能在事务里执行）。
let txActive = false;
// 顶栏圆点要同时反映「系统健康」和「事务状态」，两边都会更新它，
// 所以把最近一次的事务状态记下来，谁先到都能拼出正确的提示文字。
let lastTx = { active: false, aborted: false, changes: 0 };
let stopRequested = false;   // 用户点了「停止」：AbortError 不当错误报
let runAbort = null;         // 当前这次执行的 AbortController
// 展开了字段的表名。表树默认只显示到表级（和 Navicat 一样），
// 展开状态自己记着，否则每次刷新/轮询都会把用户展开的字段收回去。
const expandedTables = new Set();

// 最近一次查询的完整响应与结果数组：翻页、改每页行数时重渲染用，
// 不重新查库（结果已经在浏览器里了）。
let lastData = null;
let lastResults = [];
// 每个结果块的翻页状态，key 是它在 results 里的下标。
const pageState = new Map();

const EXAMPLES = {
  select: `SELECT * FROM employees ORDER BY id LIMIT 100;`,
  group: `SELECT d.name        AS 部门,
       count(e.id)   AS 人数,
       sum(e.salary) AS 薪资总额,
       round(avg(e.salary), 2) AS 平均薪资
FROM departments d
LEFT JOIN employees e ON e.dept_id = d.id
GROUP BY d.name
ORDER BY 平均薪资 DESC NULLS LAST;`,
  join: `-- LEFT JOIN：没有部门的员工也会出现（部门列为 NULL）
SELECT e.name  AS 员工,
       e.title AS 职位,
       d.name  AS 部门,
       d.city  AS 城市
FROM employees e
LEFT JOIN departments d ON e.dept_id = d.id
ORDER BY e.id
LIMIT 50;`,
  tx: `-- 事务演示：改完先看效果，再决定提交还是回滚
BEGIN;
UPDATE employees SET salary = salary + 1000 WHERE dept_id = 1;
SELECT name, salary FROM employees WHERE dept_id = 1;
-- 满意就执行 COMMIT; 后悔就执行 ROLLBACK;
-- 想整体还原示例数据：设置 → 数据 → 载入示例数据`,
  ddl: `DROP TABLE IF EXISTS projects;
CREATE TABLE projects (
  id       SERIAL PRIMARY KEY,
  name     TEXT NOT NULL UNIQUE,
  owner_id INTEGER,
  started  TIMESTAMP DEFAULT now()
);
INSERT INTO projects (name, owner_id) VALUES
  ('jsFPGA', 1), ('iceIDE', 2), ('考试系统', 4);
SELECT * FROM projects;`,
  explain: `EXPLAIN
SELECT d.name, count(*) AS 人数
FROM employees e
JOIN departments d ON e.dept_id = d.id
WHERE e.salary > 20000
GROUP BY d.name
HAVING count(*) > 1
ORDER BY 人数 DESC;`,
  alter: `DROP TABLE IF EXISTS demo_alter;
CREATE TABLE demo_alter (id INTEGER, note TEXT);
INSERT INTO demo_alter VALUES (1, 'before');

ALTER TABLE demo_alter ADD COLUMN level INTEGER DEFAULT 1;
SELECT * FROM demo_alter;          -- 新列按 DEFAULT 回填

ALTER TABLE demo_alter DROP COLUMN level;
SELECT * FROM demo_alter;`,
  funcs: `-- 常用函数与 interval（不依赖示例表，可反复执行）
SELECT random()                         AS r,
       lpad('1', 6, '0')                AS code,
       now() - INTERVAL '1 day'         AS 昨天此时,
       DATE '2024-01-02' - INTERVAL '1 day' AS 前一天,
       TIMESTAMP '2024-01-01 10:00:00' + INTERVAL '02:30:00' AS 加两个半小时;

SELECT unnest(array[10, 20, 30]) AS n;   -- 数组展开成多行

SELECT pg_size_pretty(pg_database_size(current_database())) AS 库大小;`,
};

/* ---------------- 工具 ---------------- */

function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined) n.textContent = text;
  return n;
}

// 本机时钟步进（纳秒），由服务端启动时探测；小于它的耗时只能显示成 "<步进"。
let clockGranNs = 0;

// CLOCK_ROUGH_NS 是「时钟粗到会把一次操作读成 0」的门槛（1 µs）。
//
// 为什么需要这个门槛：本机时钟步进可能只有 1 ns（TSC），也可能 219 µs（QPC）。
// 只有后者才会出现「整条查询不到一个刻度」的情况；1 ns 的刻度下再说
// 「这条查询短于时钟步进」就是胡话 —— 没有任何查询能短于一纳秒。
// 所以凡是「测不出来」这类解释，都只在 clockGranNs 达到这个门槛时才出现。
const CLOCK_ROUGH_NS = 1000;

// 把纳秒格式化成好读的时长
function fmtDur(ns) {
  if (ns === undefined || ns === null) return '';
  if (ns < 0) ns = 0;
  if (ns < 1000) return Math.round(ns) + ' ns';
  if (ns < 1000000) {
    const us = ns / 1000;
    return (us < 10 ? us.toFixed(1) : Math.round(us)) + ' µs';
  }
  if (ns < 1000000000) {
    const ms = ns / 1000000;
    return (ms < 10 ? ms.toFixed(2) : ms.toFixed(1)) + ' ms';
  }
  return (ns / 1000000000).toFixed(2) + ' s';
}

// 服务端耗时：测量值小于时钟步进时，说明这台机器的时钟分辨不出，显示上界
function fmtTook(ns) {
  if (ns === undefined || ns === null) return '';
  if (clockGranNs >= CLOCK_ROUGH_NS && ns < clockGranNs) return '<' + fmtDur(clockGranNs);
  return fmtDur(ns);
}

// ---------------- 编辑器高度 ----------------
//
// 两种模式：
//   自动（默认）—— 跟着内容长高，到「和结果区 1:2」为止，之后自己滚；
//   手动（拖过底边）—— 固定高度，存在 localStorage，下次打开还是这么高。
// 双击拖手回到自动模式。

const EDITOR_MIN = 180;               // 桌面：约 8 行，也是 CSS 的 min-height
const EDITOR_MIN_NARROW = 104;        // 窄屏：约 4 行
const EDITOR_RESULT_ROOM = 320;       // 拖动时至少给下面的结果区留这么多
const EDITOR_H_KEY = 'godb.editorH';
// 编辑区 : 结果区 = 1 : 2。改这一处，两个区域的高度跟着走。
// 为什么不做黄金比例：0.382 只把结果区从 62% 抬到 62%（等于 1:1.62），
// 而结果表一行 26px，1:2 能多显示三四行 —— 对「看数据」这件事更值。
const EDITOR_SPLIT = 3;               // 编辑 1 份 + 结果 2 份

let editorManualH = 0; // 0 表示自动

// 手机上一行 SQL 配 180px 的编辑器会吃掉半屏（390×844 里编辑器占了 1/3），
// 所以窄屏把「最低高度」降到 4 行左右，其余照样跟着内容长。
function editorMinH() {
  return window.innerWidth <= 720 ? EDITOR_MIN_NARROW : EDITOR_MIN;
}

// mainAvailH 是「编辑器 + 结果区」能分的总高度。
//
// 用 .main 的实际高度而不是 window.innerHeight：顶栏、事务条、外边距都在里面，
// 拿视口算会把比例算偏（900px 视口下编辑器会多出 40px，结果区少 40px）。
function mainAvailH() {
  const main = document.querySelector('.main');
  const h = main ? main.clientHeight : 0;
  return h > 200 ? h : window.innerHeight - 120;
}

function editorBarH() {
  const bar = document.querySelector('.editor-bar');
  return bar && bar.offsetHeight ? bar.offsetHeight : 40;
}

// 自动模式的上限：编辑区只占可用高度的 1/3，剩下 2/3 全给结果区。
function editorAutoMaxH() {
  const avail = mainAvailH() - editorBarH();
  return Math.max(editorMinH(), Math.floor(avail / EDITOR_SPLIT));
}

// 拖动时可以比默认更宽：用户自己拖的，只保证结果区还剩 EDITOR_RESULT_ROOM。
function editorDragMaxH() {
  return Math.max(editorMinH(), window.innerHeight - EDITOR_RESULT_ROOM);
}

function setEditorHeight(h) {
  const px = Math.round(h);
  if (cm) {
    // CodeMirror 的官方接口：直接定 wrapper 高度，内部自己滚
    cm.setSize(null, px + 'px');
    return;
  }
  editorEl.style.height = px + 'px';
}

function autoSize() {
  if (editorManualH) {
    // 手动定过高度就别再跟着内容跳了，否则刚拖好的框一打字又变回去
    setEditorHeight(Math.min(editorManualH, editorDragMaxH()));
    return;
  }
  // 内容高度 + 最低 180px：一行 SQL 时不该塌成一条缝
  //
  // CodeMirror 不用 getScrollInfo().height —— 它对没渲染的行是估算值，
  // 刚 setValue 完往往还是旧的，表现为「贴了 40 行进来，高度却不涨」。
  // 行数 × 单行高 + 上下内边距（CSS 里 .CodeMirror-lines 是 10px）更可靠。
  let content;
  if (cm) {
    content = cm.lineCount() * cm.defaultTextHeight() + 20;
  } else {
    editorEl.style.height = 'auto';
    content = editorEl.scrollHeight + 2;
  }
  // 上限是「和结果区 1:2」，不是视口的一个百分比 —— 见 editorAutoMaxH。
  const h = Math.max(editorMinH(), Math.min(content, editorAutoMaxH()));
  setEditorHeight(h);
}

function loadEditorHeight() {
  const n = parseInt(localStorage.getItem(EDITOR_H_KEY), 10);
  if (n > 0) editorManualH = Math.max(editorMinH(), n);
}

// initCodeMirror 把 textarea 换成 CodeMirror（本地 vendor），并接上补全。
// vendor 没加载起来就静默保持 textarea —— 宁可少个高亮，也不能让编辑区不可用。
function initCodeMirror() {
  if (!window.CodeMirror || !window.GodbHint) return;
  cm = CodeMirror.fromTextArea(editorEl, {
    mode: 'text/x-pgsql', // 用 PostgreSQL 方言做高亮
    theme: 'godb',
    lineWrapping: true,
    indentUnit: 2,
    tabSize: 2,
    lineNumbers: true,
    // 占位符不再写成 `-- 在这里写 SQL…`：带 -- 就像一条真注释，还占着行号「1」，
    // 看着像编辑器里已经有内容了。短一句就够，快捷键在按钮 title 和帮助里。
    placeholder: '在此输入 SQL',
    hintOptions: {
      hint: window.GodbHint.complete,
      // 渲染函数挂在每条候选上（show-hint 是逐条 render），这里不配全局 render
      completeSingle: false,     // 只有一个候选时不要自动吞掉，让人自己按 Tab/Enter
      completeOnSingleClick: true, // 默认要双击才插入，太反直觉：点一下就该补上
    },
    extraKeys: {
      'Ctrl-Enter': () => run(),
      'Cmd-Enter': () => run(),
      'Shift-Ctrl-F': () => formatSQL(),
      'Shift-Cmd-F': () => formatSQL(),
      'Ctrl-Space': 'autocomplete',
      Tab: c => c.replaceSelection('  ', 'end'),
    },
  });
  cm.on('change', onEditorChange);

  /* ---------- 编辑器里的两处标记：出错行、当前语句 ----------
     行号常驻（写了行号才能在报错时对上 (line N, column M)）；
     出错那行的行号会额外染红。 */
  cm.on('change', () => { if (errLine >= 0) clearSqlError(); });
  cm.on('change', scheduleStmt);
  cm.on('cursorActivity', scheduleStmt);
  cm.on('cursorActivity', syncRunLabel);

  // 输入法：网页**没法**替用户切换操作系统的中英文状态（老 IE 的 ime-mode 早在
  // Chrome/Firefox 里被移除了），能做的只有这两件小事：
  //   1. inputmode=latin：手机上弹英文键盘，不用每次先切一下；
  //   2. 关掉自动大写/自动纠错/拼写检查：否则手机常把 select 悄悄改成 Select，
  //      输错还会被"纠正"成别的词。
  // 桌面端仍然要自己按 Shift 切英文 —— 这是浏览器安全模型决定的，绕不过去。
  const inputField = cm.getInputField && cm.getInputField();
  if (inputField) {
    inputField.setAttribute('inputmode', 'latin');
    inputField.setAttribute('autocapitalize', 'off');
    inputField.setAttribute('autocorrect', 'off');
    inputField.setAttribute('autocomplete', 'off');
    inputField.setAttribute('spellcheck', 'false');
    inputField.setAttribute('lang', 'en');
  }

  // 打字时自动弹补全：只在「正在写一个词」或刚打完点号时弹，
  // 空格、逗号、括号后不弹（那会儿弹出来只会挡住下一句 SQL）。
  cm.on('inputRead', (c, change) => {
    if (c.state.completionActive) return;
    const typed = (change.text || []).join('');
    if (!/[A-Za-z_.]/.test(typed.slice(-1))) return;
    const cur = c.getCursor();
    const before = c.getLine(cur.line).slice(0, cur.ch);
    if (!/(^|[^\w$])[A-Za-z_][\w$]*$/.test(before) && !/\.$/.test(before)) return;
    c.showHint();
  });

  // 补全要用当前库的真实表结构：每次现取，切库/建表后立刻生效
  window.GodbHint.setSchemaProvider(() => schemaCache);
}

(function initEditorResize() {
  const grip = document.getElementById('editorResize');
  if (!grip) return;

  grip.addEventListener('pointerdown', ev => {
    if (ev.button !== 0) return;
    ev.preventDefault();
    const startY = ev.clientY;
    const startH = editor.getBoundingClientRect().height;
    document.body.classList.add('editor-resizing');
    try { grip.setPointerCapture(ev.pointerId); } catch (e) {}

    const move = e => {
      const h = Math.max(editorMinH(), Math.min(startH + (e.clientY - startY), editorDragMaxH()));
      editorManualH = h;
      setEditorHeight(h);
    };
    const up = () => {
      document.body.classList.remove('editor-resizing');
      grip.removeEventListener('pointermove', move);
      grip.removeEventListener('pointerup', up);
      grip.removeEventListener('pointercancel', up);
      try { grip.releasePointerCapture(ev.pointerId); } catch (e) {}
      if (editorManualH) localStorage.setItem(EDITOR_H_KEY, String(Math.round(editorManualH)));
    };
    grip.addEventListener('pointermove', move);
    grip.addEventListener('pointerup', up);
    grip.addEventListener('pointercancel', up);
  });

  // 双击：回到自动高度（顺便清掉记忆，否则刷新又回来了）
  grip.addEventListener('dblclick', () => {
    editorManualH = 0;
    localStorage.removeItem(EDITOR_H_KEY);
    autoSize();
  });
})();

// 窗口变矮时把编辑器夹回来，别把结果区挤成 0
window.addEventListener('resize', () => {
  if (editorManualH > editorDragMaxH()) {
    editorManualH = editorDragMaxH();
    setEditorHeight(editorManualH);
  } else if (!editorManualH) {
    autoSize();
  }
});

/* ---------------- 请求 ---------------- */

async function api(path, body, signal) {
  const opts = { method: body === undefined ? 'GET' : 'POST', headers: {} };
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  if (signal) opts.signal = signal;
  const res = await fetch(path, opts);
  const text = await res.text();
  try {
    return JSON.parse(text);
  } catch (e) {
    throw new Error('服务端返回了非 JSON 响应：' + text.slice(0, 200));
  }
}

/* ---------------- 弹窗的关闭规则 ---------------- */

// 所有弹窗（设置 / 数据库 / 表设计器 / 输入 / 历史）**点遮罩不关闭**。
// 理由：这些弹窗里都有正在填的内容（表名、字段、库名、SQL 历史），误点一下空白
// 就丢掉输入是最容易招骂的交互。关它只有三条路：× 按钮、取消/关闭按钮、Esc。
//
// 以前设置/数据库/历史三个弹窗各自挂了「点遮罩关闭」，删掉时一并集中到这里说明，
// 免得后加的弹窗又照着旧代码抄回去。抽屉（锁状态）本来就不吃遮罩点击，无需处理。

/* ---------------- 弹窗：拖动与缩放 ---------------- */

// 所有弹窗都能拖着走、拽右下角改大小，双击标题栏回居中。
//
// 实现上有个前提：卡片平时靠 `.modal { place-items:center }` 居中，没有任何
// left/top。第一次拖动/缩放时才把当前视觉位置「冻结」成显式的 left/top
// （frameCard），之后才动得起来 —— 否则 transform/居中会一直覆盖位移。
//
// 不用 CSS 的 resize:both：原生把手在深色皮肤下看不清，而且会撞上
// max-height: calc(100vh - 80px)，拽到一半尺寸不动，手感像卡住。

const WIN_MIN_W = 320;  // 再窄表头和按钮就挤成一团了
const WIN_MIN_H = 180;
const WIN_EDGE = 56;    // 最多允许拖出屏幕，但要留这么多在屏幕内，免得拽丢
const WIN_MARGIN = 8;   // 缩放时与视口边缘的间隙

function winClamp(v, lo, hi) { return Math.max(lo, Math.min(hi, v)); }

// frameCard 把「居中」换成绝对坐标。只做一次（dataset.framed 标记）。
function frameCard(card) {
  if (card.dataset.framed === '1') return;
  const r = card.getBoundingClientRect();
  card.style.transform = 'none';
  card.style.margin = '0';
  card.style.width = r.width + 'px';
  // 不清掉 max-*：拖出去以后卡片可能比视口还高，得让它在屏幕内能滚
  card.style.left = winClamp(r.left, -(r.width - WIN_EDGE), window.innerWidth - WIN_EDGE) + 'px';
  card.style.top = winClamp(r.top, 0, Math.max(0, window.innerHeight - WIN_EDGE)) + 'px';
  card.dataset.framed = '1';
  card.classList.add('framed');
}

// resetCard 双击标题栏：回到默认居中、默认尺寸。
function resetCard(card) {
  for (const p of ['left', 'top', 'width', 'height', 'transform', 'margin', 'maxWidth', 'maxHeight']) {
    card.style.removeProperty(p);
  }
  card.dataset.framed = '0';
  delete card.dataset.userSize;
  card.classList.remove('framed', 'dragging', 'resizing');
}

// startDrag 抓标题栏拖动。用 pointer 事件 + setPointerCapture：
// 鼠标移到卡片外面也照样跟随，不会「甩掉」。
function startDrag(card, ev) {
  if (ev.button !== 0) return;
  // 标题栏里的按钮（×）和输入框不该触发拖动
  if (ev.target.closest('button, input, select, textarea, a')) return;
  ev.preventDefault();
  frameCard(card);
  const r = card.getBoundingClientRect();
  const offX = ev.clientX - r.left;
  const offY = ev.clientY - r.top;
  const head = ev.currentTarget;
  card.classList.add('dragging');
  try { head.setPointerCapture(ev.pointerId); } catch (e) {}

  const move = e => {
    const left = winClamp(e.clientX - offX, -(r.width - WIN_EDGE), window.innerWidth - WIN_EDGE);
    const top = winClamp(e.clientY - offY, 0, Math.max(0, window.innerHeight - WIN_EDGE));
    card.style.left = left + 'px';
    card.style.top = top + 'px';
  };
  const up = () => {
    card.classList.remove('dragging');
    head.removeEventListener('pointermove', move);
    head.removeEventListener('pointerup', up);
    head.removeEventListener('pointercancel', up);
    try { head.releasePointerCapture(ev.pointerId); } catch (e) {}
  };
  head.addEventListener('pointermove', move);
  head.addEventListener('pointerup', up);
  head.addEventListener('pointercancel', up);
}

// startResize 拽右下角改大小。左上角固定，符合「抓角落」的直觉。
function startResize(card, ev) {
  if (ev.button !== 0) return;
  ev.preventDefault();
  ev.stopPropagation();
  frameCard(card);
  const r = card.getBoundingClientRect();
  // 一旦手动改尺寸，就必须放掉 CSS 的 max-width/max-height，
  // 否则拽到上限后尺寸不动、只有鼠标在动。
  card.style.width = r.width + 'px';
  card.style.height = r.height + 'px';
  card.style.maxWidth = 'none';
  card.style.maxHeight = 'none';
  // 手动改过尺寸：以后打开这个弹窗就保持这个大小，不再按内容重算
  card.dataset.userSize = '1';
  const grip = ev.currentTarget;
  card.classList.add('resizing');
  try { grip.setPointerCapture(ev.pointerId); } catch (e) {}

  const move = e => {
    const maxW = Math.max(WIN_MIN_W, window.innerWidth - r.left - WIN_MARGIN);
    const maxH = Math.max(WIN_MIN_H, window.innerHeight - r.top - WIN_MARGIN);
    card.style.width = winClamp(e.clientX - r.left, WIN_MIN_W, maxW) + 'px';
    card.style.height = winClamp(e.clientY - r.top, WIN_MIN_H, maxH) + 'px';
  };
  const up = () => {
    card.classList.remove('resizing');
    grip.removeEventListener('pointermove', move);
    grip.removeEventListener('pointerup', up);
    grip.removeEventListener('pointercancel', up);
    try { grip.releasePointerCapture(ev.pointerId); } catch (e) {}
  };
  grip.addEventListener('pointermove', move);
  grip.addEventListener('pointerup', up);
  grip.addEventListener('pointercancel', up);
}

function initWindow(modal) {
  const card = modal.querySelector('.modal-card');
  if (!card || card.dataset.win === '1') return;
  card.dataset.win = '1';

  const head = card.querySelector('.modal-head');
  if (head) {
    head.addEventListener('pointerdown', ev => startDrag(card, ev));
    head.addEventListener('dblclick', ev => {
      if (ev.target.closest('button')) return; // 双击 × 不该复位
      resetCard(card);
    });
  }
  const grip = document.createElement('div');
  grip.className = 'win-grip';
  grip.title = '拖动调整大小（双击标题栏复位）';
  grip.addEventListener('pointerdown', ev => startResize(card, ev));
  card.appendChild(grip);
}

document.querySelectorAll('.modal').forEach(initWindow);

// 视口变小（换显示器、缩小窗口）时把窗口夹回可见范围，别让它飘到屏幕外找不回来
window.addEventListener('resize', () => {
  document.querySelectorAll('.modal-card[data-framed="1"]').forEach(card => {
    const r = card.getBoundingClientRect();
    card.style.left = winClamp(r.left, -(r.width - WIN_EDGE), window.innerWidth - WIN_EDGE) + 'px';
    card.style.top = winClamp(r.top, 0, Math.max(0, window.innerHeight - WIN_EDGE)) + 'px';
    // 尺寸也别超出新视口
    if (card.style.width) {
      card.style.width = Math.min(r.width, window.innerWidth - r.left - WIN_MARGIN) + 'px';
    }
    if (card.style.height) {
      card.style.height = Math.min(r.height, window.innerHeight - r.top - WIN_MARGIN) + 'px';
    }
  });
});

/* ---------------- 执行 ---------------- */

let busy = false;

// 按分号切语句，但跳过字符串、引号标识符和注释里的分号。
// 之前直接用 split(';')，`SELECT 'a;b'` 会被切成两条，后面加 EXPLAIN 全乱套。
function splitStatements(sql) {
  const out = [];
  let buf = '';
  let quote = null; // 当前在 '...' 还是 "..." 里
  let i = 0;
  const n = sql.length;
  while (i < n) {
    const c = sql[i];
    const next = sql[i + 1];
    if (quote) {
      buf += c;
      if (c === quote) {
        if (next === quote) { buf += next; i += 2; continue; } // '' 是转义
        quote = null;
      }
      i++;
      continue;
    }
    if (c === "'" || c === '"') { quote = c; buf += c; i++; continue; }
    if (c === '-' && next === '-') {
      while (i < n && sql[i] !== '\n') buf += sql[i++];
      continue;
    }
    if (c === '/' && next === '*') {
      buf += '/*';
      i += 2;
      while (i < n && !(sql[i] === '*' && sql[i + 1] === '/')) buf += sql[i++];
      if (i < n) { buf += '*/'; i += 2; }
      continue;
    }
    if (c === ';') { out.push(buf); buf = ''; i++; continue; }
    buf += c;
    i++;
  }
  if (buf.trim()) out.push(buf);
  return out.map(s => s.trim()).filter(Boolean);
}

// 跳过空白和注释，取第一个词的小写形式（判断这条语句是什么类型）
function leadingKeyword(text) {
  let i = 0;
  const n = text.length;
  while (i < n) {
    const c = text[i];
    if (/\s/.test(c)) { i++; continue; }
    if (c === '-' && text[i + 1] === '-') {
      while (i < n && text[i] !== '\n') i++;
      continue;
    }
    if (c === '/' && text[i + 1] === '*') {
      i += 2;
      while (i < n && !(text[i] === '*' && text[i + 1] === '/')) i++;
      i += 2;
      continue;
    }
    const m = /^[A-Za-z_]+/.exec(text.slice(i));
    return m ? m[0].toLowerCase() : '';
  }
  return '';
}

// 「执行计划」要解释哪些语句：只给查询加 EXPLAIN。
// 两个坑都踩过：
//   1. 编辑器里已经写了 EXPLAIN（比如从帮助示例填进来）→ 会变成 EXPLAIN EXPLAIN；
//   2. 事务演示那种 BEGIN / UPDATE 被硬加上 EXPLAIN → 服务端报 only supports SELECT。
// withExplain 给每条查询加前缀。执行计划和执行探测都走这里：
// 前者只出「打算怎么做」，后者真跑一遍出「每一步实际花了多少」。
function withExplain(raw, prefix) {
  const head = prefix || 'EXPLAIN ';
  const keep = [];
  const skipped = [];
  for (const part of splitStatements(raw)) {
    const kw = leadingKeyword(part);
    if (!kw) continue;
    if (kw === 'explain') {
      // 编辑器里已经写着 EXPLAIN：点「执行计划」就原样用；
      // 但「执行探测」必须把它升级成 ANALYZE —— 否则发出去的是「只规划不执行」的
      // 普通 EXPLAIN，后端根本不会跑查询，探测卡上每一步的行数和耗时都是 0。
      if (/analyze/i.test(head)) {
        keep.push(part.replace(/^\s*explain\s+(analyze\s+)?(verbose\s+)?/i, head) + ';');
      } else {
        keep.push(part + ';');
      }
      continue;
    }
    if (kw === 'select' || kw === 'with' || kw === 'values') {
      keep.push(head + part + ';');
      continue;
    }
    skipped.push(kw.toUpperCase());
  }
  return { sql: keep.join('\n'), skipped };
}

async function run(prefix) {
  if (busy) return;
  // 有选区就只跑选区：改一条语句再试，不用把整段删掉重写。
  // 选中的是空白时退回全文 —— 手滑选了个空格就什么都不跑，很难解释。
  const sel = editorSelection().trim();
  let sql = (sel || editor.value).trim();
  if (!sql) return;
  // 只执行选区时，后端报的行号是「选区内的第几行」，要加上选区在编辑器里的起始行
  let selBase = 0;
  if (sel && cm) {
    const r = cm.listSelections()[0];
    if (r) selBase = Math.min(r.anchor.line, r.head.line);
  }
  let skipped = [];
  const probe = prefix === 'probe';
  if (prefix === 'explain' || probe) {
    const ex = withExplain(sql, probe ? 'EXPLAIN ANALYZE ' : 'EXPLAIN ');
    skipped = ex.skipped;
    if (!ex.sql) {
      // 一条能解释的都没有：别把请求发出去换个看不懂的报错回来
      showPaneError({
        title: probe ? '无法探测' : '无法生成执行计划',
        message: skipped.length
          ? `「${probe ? '执行探测' : '执行计划'}」只能${probe ? '探测' : '解释'}查询语句（SELECT / WITH / VALUES）。当前这批是 ${skipped.join('、')}，想直接跑它们请点「执行」。`
          : '编辑器里还没有可解释的语句。',
      });
      return;
    }
    sql = ex.sql;
  }
  busy = true;
  stopRequested = false;
  runAbort = new AbortController();
  setRunning(true);
  lastSubmittedSQL = sql;
  const t0 = performance.now();
  try {
    const data = await api('/api/query', { sql }, runAbort.signal);
    data.roundTripMs = performance.now() - t0;
    // 探测有自己的视图：一份「每步花了多少」的账，而不是 EXPLAIN 的文本表格
    data.probeView = probe;
    renderResults(data);
    // 报错文本里带 (line N, column M) 就标到编辑器上；没带也不硬猜
    if (data.error) markSqlError(data.error, selBase);
    else clearSqlError();
    updateTx(data.tx);
    pushHistory(sql);
    if (skipped.length) {
      toast('已' + (probe ? '探测' : '解释') + '查询，跳过 ' + skipped.join('、')
        + '（EXPLAIN 只处理 SELECT / WITH / VALUES）');
    }
    // DDL 之后刷新表结构
    const ddl = /(create|drop|alter)\s+table/i.test(sql);
    if (ddl || (data.error && /table/i.test(data.error.message))) {
      await loadSchema();
    }
    // 在编辑器里建/删库也要刷新库列表（否则下拉里看到的还是旧的）
    const touchedDB = (data.results || []).some(r =>
      /^(CREATE|DROP) DATABASE$/.test(r.tag || r.command || '')) ||
      /^(create|drop)\s+database/i.test(sql);
    if (touchedDB) await loadDBs();
  } catch (e) {
    if (stopRequested || e.name === 'AbortError') {
      // 主动停的：别把 AbortError 当报错糊一脸，说清楚「已经请求取消、但语句会跑完」
      showPaneError({
        title: '已停止',
        message: '已向服务端请求取消这条语句。正在执行的语句没法中途打断 —— 它会跑完，'
          + '但结果不采用；如果它开了事务，结束后会自动回滚。',
      });
      return;
    }
    showPaneError({ message: String(e.message || e) });
    markSqlError(e.message || e, selBase);
  } finally {
    busy = false;
    stopRequested = false;
    runAbort = null;
    setRunning(false);
  }
}

/* ---------- 执行秒表 ----------
   慢查询时界面上只有「停止」两个字，人不知道已经跑了几秒 —— 是 0.8 秒还是 40 秒，
   决定的是「再等等」还是「点停止」。所以按钮旁边挂一个计秒。
   只在执行期间存在，跑完就收（结果栏本来就有「往返 xx ms」，那里才是精确值）。 */
let runT0 = 0;
let runTick = 0;

/* 数字和单位不留空格：等宽字体里一个空格就有半格宽，"3.3  s" 看着像两个字段。
   超过一分钟换成 1m05s —— 这个位置只有 40px，中文的「分/秒」会把格子撑开。 */
function fmtElapsed(ms) {
  const sec = ms / 1000;
  if (sec < 60) return sec.toFixed(1) + 's';
  const m = Math.floor(sec / 60);
  const r = Math.floor(sec - m * 60);
  return m + 'm' + String(r).padStart(2, '0') + 's';
}

function startRunTimer() {
  stopRunTimer();
  const box = document.getElementById('runTimer');
  if (!box) return;
  runT0 = performance.now();
  box.textContent = '0.0s';
  box.classList.remove('hidden', 'slow');
  // 100ms 一刷：0.1 秒的精度足够回答「现在几秒了」，再密只是白烧 CPU。
  // setInterval 而不是 rAF：这个数字跟画面刷新率无关，掉帧时也不该跟着停。
  runTick = setInterval(() => {
    const ms = performance.now() - runT0;
    box.textContent = fmtElapsed(ms);
    box.classList.toggle('slow', ms >= 3000);
  }, 100);
}

function stopRunTimer() {
  if (runTick) {
    clearInterval(runTick);
    runTick = 0;
  }
  const box = document.getElementById('runTimer');
  if (box) box.classList.add('hidden');
}

function setRunning(on) {
  const btn = document.getElementById('btnRun');
  const label = document.getElementById('btnRunText');
  btn.classList.toggle('is-running', on);
  // 执行中**不禁用**：这时候点它是「停止」。禁用 + 转圈的意思是「只能等」，但这里能停。
  btn.disabled = false;
  if (label) label.textContent = on ? '停止' : runLabel();
  lastRunLabel = label ? label.textContent : '';
  btn.title = on
    ? '停止执行（已提交的语句会跑完，结果不采用）'
    : '执行 SQL · Ctrl+Enter 或 F5';
  // 结果区顶边那条走动线（见 .results.is-running）。只标「这里正在变」，
  // 秒数仍然只在工具栏那个秒表上 —— 两处各报一个时间只会互相打架。
  const pane = document.getElementById('results');
  if (pane) {
    pane.classList.toggle('is-running', on);
    pane.setAttribute('aria-busy', on ? 'true' : 'false');
  }
  if (on) startRunTimer();
  else stopRunTimer();
}

// 有选区时按钮写「执行选中」—— 只跑一段这件事必须在按下去之前就能看出来
let lastRunLabel = '';
function runLabel() {
  return editorSelection().trim() ? '执行选中' : '执行';
}
function syncRunLabel() {
  if (busy) return;
  const t = runLabel();
  if (t === lastRunLabel) return;
  lastRunLabel = t;
  const el2 = document.getElementById('btnRunText');
  if (el2) el2.textContent = t;
}

// stopRun：先掐掉前端的等待（立刻能继续干活），再让服务端取消这次动作。
// 顺序不能反：kill 接口本身可能要等一会儿，先 abort 才不会让界面卡在「执行中」。
async function stopRun() {
  if (!busy || stopRequested) return;
  stopRequested = true;
  const label = document.getElementById('btnRunText');
  if (label) label.textContent = '正在停止…';
  if (runAbort) runAbort.abort();
  try {
    const r = await api('/api/monitor/kill', { session: 'self' });
    if (r && r.error) toast(r.error, true);
  } catch (e) {
    // 前端已经放行了，停止请求失败不该再把界面卡回去
  }
}

/* ---------- 编辑器标记 ---------- */

let errLine = -1;        // 当前标着「出错」的行（-1 = 没有）
let stmtLines = [];      // 当前语句标到的行（LineHandle；编辑时行号会整体挪位）
let stmtTimer = 0;

function clearSqlError() {
  if (!cm || errLine < 0) return;
  cm.removeLineClass(errLine, 'background', 'cm-errline');
  cm.removeLineClass(errLine, 'gutter', 'cm-errline-gutter');
  errLine = -1;
}

/* markSqlError 把「第几行第几列」标到编辑器上。
   err 可以是后端的 error 对象（带结构化的 line/col），也可以是纯文本 ——
   结构化的优先，正则只是兜底（别去解析人读的错误文案，那玩意随时会变）。
   baseLine 是提交的 SQL 在编辑器里的起始行：只执行选区时，后端说的 line 1
   其实是编辑器里的第 N 行，不减这个偏移会标错地方。 */
function markSqlError(err, baseLine) {
  if (!cm) return null;
  let line = 0, col = 0;
  if (err && typeof err === 'object' && Number(err.line) > 0) {
    line = (baseLine || 0) + Number(err.line) - 1;
    col = Math.max(0, Number(err.col || 1) - 1);
  } else {
    const m = /\(line (\d+), column (\d+)\)/.exec(String(err || ''));
    if (!m) return null;
    line = (baseLine || 0) + Number(m[1]) - 1;
    col = Number(m[2]) - 1;
  }
  if (line < 0 || line >= cm.lineCount()) return null;
  clearSqlError();
  errLine = line;
  cm.addLineClass(line, 'background', 'cm-errline');
  cm.addLineClass(line, 'gutter', 'cm-errline-gutter');
  const ch = Math.max(0, Math.min(col, cm.getLine(line).length));
  cm.setCursor({ line, ch });
  cm.scrollIntoView({ line, ch }, 140);
  return { line: line + 1, col: ch + 1 };
}

/* stmtBounds 找光标所在那条语句的 [起, 止) 字符区间。
   要跳过字符串和注释里的分号 —— 否则 `SELECT ';'` 会把语句从引号中间劈开。 */
function stmtBounds(text, pos) {
  let start = 0;
  let end = text.length;
  let inS = false, inD = false, inLineC = false, inBlockC = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    const n = text[i + 1];
    if (inLineC) { if (c === '\n') inLineC = false; continue; }
    if (inBlockC) { if (c === '*' && n === '/') { inBlockC = false; i++; } continue; }
    if (inS) {
      if (c === "'") { if (n === "'") i++; else inS = false; }
      continue;
    }
    if (inD) {
      if (c === '"') { if (n === '"') i++; else inD = false; }
      continue;
    }
    if (c === '-' && n === '-') { inLineC = true; i++; continue; }
    if (c === '/' && n === '*') { inBlockC = true; i++; continue; }
    if (c === "'") { inS = true; continue; }
    if (c === '"') { inD = true; continue; }
    if (c === ';') {
      if (i < pos) start = i + 1;
      else { end = i + 1; break; }
    }
  }
  return [start, end];
}

/* 光标所在语句的「行范围」，标在行号列里（一条竖线）。
   以前用 markText 铺整行淡底：多语句脚本里一屏好几块色，太吵；
   而这条竖线只要说清「这一段是一句」，信息量一样，又不抢代码的注意力。 */
function highlightStatement() {
  if (!cm) return;
  clearStmtLines();
  const text = cm.getValue();
  // 超长脚本不值得每次移动光标都扫一遍，收益也小
  if (text.length > 200000) return;
  const [a, b] = stmtBounds(text, cm.indexFromPos(cm.getCursor()));
  if (b <= a) return;
  // 掐掉首尾空白的边界（分号后面那个换行、缩进），别把语句后面的空行也标上
  let a2 = a, b2 = b;
  while (a2 < b2 && /\s/.test(text[a2])) a2++;
  while (b2 > a2 && /\s/.test(text[b2 - 1])) b2--;
  if (b2 <= a2) return;
  const from = cm.posFromIndex(a2).line;
  const to = cm.posFromIndex(b2 - 1).line; // 用 b2-1：语句末尾那个换行不算进范围
  for (let ln = from; ln <= to; ln++) {
    stmtLines.push(cm.addLineClass(ln, 'gutter', 'cm-stmt-line'));
  }
}

// 清掉上一批行标记。存 LineHandle 而不是行号：插入/删除行之后行号就对不上了。
function clearStmtLines() {
  if (!cm) return;
  for (const h of stmtLines) cm.removeLineClass(h, 'gutter', 'cm-stmt-line');
  stmtLines.length = 0;
}

// 光标动一下就重算会很吵，80ms 防抖；addLineClass 走的是 changeLine → changes，
// 不触发 change，所以不会把这条链再绕回来。
function scheduleStmt() {
  clearTimeout(stmtTimer);
  stmtTimer = setTimeout(highlightStatement, 80);
}

/* 美化 SQL：有选中就只美化选中那段，没选中整段。
   排版规则在 sql-format.js 里（本地实现，零依赖）；它宁可返回 null
   也不吐半截 SQL，所以这里拿不到结果就原样保留 + 提示。 */
function formatSQL() {
  const fmt = window.GodbFormat && window.GodbFormat.format;
  if (!fmt) { toast('美化模块没加载起来，刷新一下页面', true); return; }

  const all = editor.value;
  if (!all.trim()) { toast('编辑器是空的'); return; }

  const apply = (src) => {
    const out = fmt(src);
    if (out == null) {
      toast('括号或引号没配对，先补全再美化（内容没动）', true);
      return null;
    }
    if (out === src) { toast('已经是规整的写法了'); return null; }
    return out;
  };

  if (cm) {
    const sel = cm.getSelection();
    const out = apply(sel && sel.trim() ? sel : all);
    if (out == null) return;
    if (sel && sel.trim()) {
      cm.replaceSelection(out, 'around');
    } else {
      // 整篇替换走 replaceRange（一次 undo 就能回退），别用 setValue —— 那个会清掉撤销栈
      cm.operation(() => {
        cm.replaceRange(out, { line: 0, ch: 0 }, cm.posFromIndex(all.length));
      });
    }
    onEditorChange();
    toast(sel && sel.trim() ? '已美化选中的 SQL' : '已美化 SQL');
    cm.focus();
    return;
  }

  // 退回原生 textarea：execCommand 替换能保住撤销栈
  const start = editorEl.selectionStart;
  const end = editorEl.selectionEnd;
  const hasSel = end > start;
  const out = apply(hasSel ? all.slice(start, end) : all);
  if (out == null) return;
  editorEl.focus();
  editorEl.setSelectionRange(start, end);
  let done = false;
  try { done = document.execCommand('insertText', false, out); } catch (e) { done = false; }
  if (!done) editorEl.setRangeText(out, start, end, 'end');
  onEditorChange();
  toast(hasSel ? '已美化选中的 SQL' : '已美化 SQL');
}

/* ---------------- 渲染结果 ---------------- */

/* ---------------- 渲染结果 ----------------
   结构：#results > [tab 栏] + [pane]。
   pane 里只放「当前 tab」的内容：信息栏是一串文本，结果 tab 是一张表。
   同一时刻只有一处滚动（.info-body 或 .grid-wrap），不会再出现两条滚动条。 */

let resultTab = 0;          // 0 = 信息；1.. = 第 n 个「有行」的结果
let lastSubmittedSQL = '';  // 信息栏按语句回显 SQL 用
const WELCOME_HTML = (() => {
  const pane = document.getElementById('resultPane');
  return pane ? pane.innerHTML : '';
})();

// 清空结果区（切库、清库时用）：回到欢迎页或一句提示
function clearResults(text) {
  lastData = null;
  lastResults = [];
  resultTab = 0;
  const tabs = document.getElementById('resultTabs');
  if (tabs) { tabs.innerHTML = ''; tabs.classList.add('hidden'); }
  const pane = document.getElementById('resultPane');
  if (!pane) return;
  pane.innerHTML = text ? '' : WELCOME_HTML;
  if (text) pane.appendChild(el('div', 'results-empty', text));
}

// 错误不进结果 tab：写进信息栏，默认就停在信息栏
function showPaneError(err) {
  lastSubmittedSQL = '';
  renderResults({ results: [], error: err }, false);
}

// 只有真返回了行的语句才配一个「结果 N」tab；UPDATE / DDL 没有表可看，信息栏里说清楚即可
//
// 执行探测例外：它的结果是一棵算子树，不是可以翻页的表。硬摊成「结果 1」的
// 表格反而把 QUERY PLAN 那列文本当数据看，所以单独一种视图，不列结果 tab。
function resultTabModels(data) {
  if (data && data.probeView) return [{ kind: 'probe' }];
  const list = (data && data.results) || [];
  const models = [{ kind: 'info' }];
  list.forEach((r, i) => {
    if (hiddenResults.has(i)) return; // 手动关掉的
    // 0 行的 SELECT 也建结果页：表头（列名 + 类型）是服务端真给了的，
    // 而 `WHERE …` 打到空集时，人第一个想知道的就是「列对不对」。
    // 原来只认 rows.length > 0，于是这种查询只剩一个「信息」tab，看着像没反应。
    const emptySelect = r.command === 'SELECT' && !r.error
      && Array.isArray(r.columns) && r.columns.length > 0;
    if ((r.rows && r.rows.length) || emptySelect) models.push({ kind: 'res', r: r, idx: i });
  });
  return models;
}

// hiddenResults 记「用户手动关掉的第几个结果」。
// 新一次执行就清空（renderResults 里），所以关掉只是当前这份结果的视图操作，
// 不影响数据本身 —— CSV/JSON 导出读的还是完整 rows。
const hiddenResults = new Set();

function renderResults(data, keepTab) {
  if (!data) return;
  hiddenResults.clear();
  // 换了结果集（重新执行 / 切库）：排序、翻页、列宽都从头来过。
  // 同一个 data 对象再进来是**内部重画**（点表头、翻页、改每页行数），那时要保住视图。
  // 不区分的话：上一条结果按第 1 列降序、停在第 2 页，新查询打开就是那个样子 ——
  // 数据整个换了，排序键和页码却还是上一句的。
  if (data !== lastData) pageState.clear();
  lastData = data;
  // 服务端在没有行时**不返回 rows 字段**（json omitempty），不是返回空数组。
  // 以前只有 rows.length > 0 的结果才会被画成表格，所以没人踩到；0 行的 SELECT
  // 也要画表头之后，下游到处 `r.rows.length` 就会 TypeError —— 而且它是在 run 的
  // try 里抛的，会被当成「执行失败」。统一在这里补成空数组，下游一律按数组处理。
  for (const r of (data.results || [])) if (!r.rows) r.rows = [];
  lastResults = (data.results || []).slice();
  if (data.clockGranNs) clockGranNs = data.clockGranNs;
  const models = resultTabModels(data);
  // 默认落点：正常拿到结果表就停「结果 1」，没有表（错误 / DDL / 空结果）就停信息栏
  if (!keepTab) resultTab = models.length > 1 ? 1 : 0;
  if (resultTab > models.length - 1) resultTab = 0;
  renderResultTabs(data);
  renderResultPane(data);
}

function renderResultTabs(data) {
  const tabs = document.getElementById('resultTabs');
  if (!tabs) return;
  const models = resultTabModels(data);
  const stmts = splitStatements(lastSubmittedSQL || '');
  tabs.innerHTML = '';

  if (resultTab > models.length - 1) resultTab = 0;

  const addTab = (label, idx, extra, tip, closeFor) => {
    // 文字单独放一层 span：tab 上还挂着关闭键「×」，textContent 会把 × 一起算进去，
    // 断言/读屏都只该看到「结果 1」。
    const b = el('button', 'result-tab' + (resultTab === idx ? ' on' : '') + (extra ? ' ' + extra : ''));
    b.appendChild(el('span', 'tab-label', label));
    b.type = 'button';
    b.setAttribute('role', 'tab');
    b.setAttribute('aria-selected', resultTab === idx ? 'true' : 'false');
    if (tip) b.title = tip;
    b.addEventListener('click', () => {
      resultTab = idx;
      renderResultTabs(data);
      renderResultPane(data);
    });
    if (closeFor !== undefined) {
      // 按钮里不能再放 button，用一个 span 当关闭键（点它不切 tab）
      const x = el('span', 'tab-x', '×');
      // 读屏时不要把「×」读进 tab 名字里（名字还是「结果 1」）
      x.setAttribute('aria-hidden', 'true');
      x.title = '关掉这个结果（只影响当前视图，数据没删）';
      x.addEventListener('click', ev => {
        ev.stopPropagation();
        closeResultTab(data, closeFor);
      });
      b.appendChild(x);
    }
    tabs.appendChild(b);
  };

  // closeResultTab 把某个结果从当前视图里摘掉；关的是当前 tab 就回到「信息」。
  const closeResultTab = (data, origIdx) => {
    const before = resultTabModels(data);
    const cur = before[resultTab];
    hiddenResults.add(origIdx);
    if (cur && cur.kind === 'res' && cur.idx === origIdx) resultTab = 0;
    renderResultTabs(data);
    renderResultPane(data);
  };

  addTab(data.probeView ? '探测结果' : '信息', 0, data.error ? 'has-err' : '',
    data.probeView
      ? '每一步输出多少行、从堆里读了多少行、跑了几轮、独占多少时间'
      : '往返时间、每条语句的耗时与报错');

  let n = 0;
  for (let i = 1; i < models.length; i++) {
    n++;
    const r = models[i].r;
    const stmt = (stmts[models[i].idx] || '').trim();
    addTab('结果 ' + n, i, '',
      (r.tag || r.command || '') + (stmt ? ' · ' + stmt.split('\n')[0].slice(0, 80) : ''),
      models.length > 2 ? models[i].idx : undefined);
  }

  const sum = [];
  const cnt = (data.results || []).length;
  if (cnt > 1) sum.push('共 ' + cnt + ' 条语句');
  if (data.roundTripMs !== undefined) sum.push('往返 ' + data.roundTripMs.toFixed(2) + ' ms');
  if (sum.length) tabs.appendChild(el('span', 'result-tabs-meta', sum.join(' · ')));

  tabs.classList.remove('hidden');
}

function renderResultPane(data) {
  const pane = document.getElementById('resultPane');
  if (!pane) return;
  // 上一次的探测卡如果在全屏里，这里先收回来：pane.innerHTML 清不掉已经搬走的节点，
  // 不收回的话覆盖层会一直挂着一份「上一次的」结果。
  closeProbeFull();
  const models = resultTabModels(data);
  const cur = models[resultTab] || models[0];
  pane.innerHTML = '';
  if (!cur || cur.kind === 'info') pane.appendChild(infoPanel(data));
  else if (cur.kind === 'probe') pane.appendChild(probePanel(data));
  else pane.appendChild(resultCard(cur.r, cur.idx));
}

// 信息栏：一行总览（往返 / 合计 / 等锁）+ 每条语句的 SQL 与状态
function infoPanel(data) {
  const box = el('div', 'info-body');
  const list = data.results || [];
  const stmts = splitStatements(lastSubmittedSQL || '');

  const sum = [];
  if (data.roundTripMs !== undefined) {
    sum.push('浏览器往返 ' + data.roundTripMs.toFixed(2) + ' ms（含网络与 JSON 编码，浏览器时钟精度）');
  }
  if (list.length > 1 && data.elapsedNs !== undefined) sum.push('服务端合计 ' + fmtTook(data.elapsedNs));
  const waitNs = data.tx && data.tx.waitNs ? data.tx.waitNs : 0;
  if (waitNs > 0) sum.push('本次执行等待表锁 ' + fmtTook(waitNs));
  if (sum.length) box.appendChild(el('div', 'info-sum', sum.join(' · ')));

  if (!list.length && !data.error) box.appendChild(el('div', 'results-empty', '没有返回结果'));

  list.forEach((r, i) => {
    const item = el('div', 'info-item');
    const head = el('div', 'info-head');
    head.appendChild(el('span', 'info-no', String(i + 1)));
    const sql = (stmts[i] || '').trim() || '（未记录 SQL）';
    const sqlEl = el('span', 'info-sql', sql);
    sqlEl.title = sql;
    head.appendChild(sqlEl);
    item.appendChild(head);
    item.appendChild(el('div', 'info-status', infoStatus(r)));
    // 计划放这儿而不是结果表头：它是「这次执行留下了什么」，和上面的状态同类。
    // 表头上那三个位置留给「对结果做点什么」（导出），两种用途别混在一起。
    if (r.plan && r.plan.length && r.command !== 'EXPLAIN') item.appendChild(planFold(r.plan));
    box.appendChild(item);
  });

  if (data.error) {
    // 出错那条也要看得见 SQL：results 里没有它，就从语句列表里补一条
    const failIdx = (typeof data.error.stmt === 'number' && data.error.stmt >= 0)
      ? data.error.stmt : list.length;
    const failSQL = (stmts[failIdx] || '').trim();
    if (failSQL) {
      const item = el('div', 'info-item');
      const head = el('div', 'info-head');
      head.appendChild(el('span', 'info-no', String(failIdx + 1)));
      const sqlEl = el('span', 'info-sql', failSQL);
      sqlEl.title = failSQL;
      head.appendChild(sqlEl);
      item.appendChild(head);
      item.appendChild(el('div', 'info-status err', failLabel(data.error.title)));
      box.appendChild(item);
    }
    const err = errorCard(data.error);
    err.classList.add('info-error');
    box.appendChild(err);
  }
  return box;
}

// planFold 把一条语句的计划折成「按钮 + pre」，默认收起。
// 默认收起是因为一条计划动不动十来行，铺开会把信息栏后面的语句全推下去。
// 按钮上只写「计划」：它和工具栏的「执行计划」（重新发一次 EXPLAIN）不是一回事，
// 这里展开的是**这次执行已经拿到**的文本，不重跑；每步耗时只在「执行探测」里有。
function planFold(lines) {
  const wrap = el('div', 'info-plan');
  const btn = el('button', 'plan-btn', '计划');
  btn.title = '这条语句执行时用的计划，不用重跑。要看每一步花了多少时间，点工具栏的「执行探测」';
  const pre = el('pre', 'plan');
  for (const raw of lines) {
    // 服务端把决策说明接在算子名同一行后面（renderPlan 里 label += "  | " + …）。
    // 最长的那条七十多个字符：整行铺进 <pre> 会把算子名推到看不见的地方，还逼
    // 出一条横向滚动条 —— 而那半句恰恰是「为什么走这个索引」。拆成两行：算子名
    // 保留原缩进单占一行，说明淡色、多缩进一级，长句可以自己折行。
    // 只改展示：服务端返回的文本一个字没动，探测卡的「原始文本」仍是原样。
    const cut = raw.indexOf('  | ');
    if (cut < 0) {
      pre.appendChild(el('div', 'plan-op', raw));
      continue;
    }
    pre.appendChild(el('div', 'plan-op', raw.slice(0, cut)));
    pre.appendChild(el('div', 'plan-note', /^\s*/.exec(raw)[0] + '  ' + raw.slice(cut + 4)));
  }
  btn.addEventListener('click', () => {
    pre.classList.toggle('show');
    btn.classList.toggle('on');
  });
  wrap.appendChild(btn);
  wrap.appendChild(pre);
  return wrap;
}

/* ---------------- 执行探测 ----------------
   一张「每一步花了多少」的账。

   为什么不是再画一遍执行计划：计划只回答「打算怎么做」，而这里要回答的是
   「时间到底花在哪」。所以每行画的是**独占时间**（自己的总时长减掉所有子节点），
   柱子按它占整条查询的比例给长度 —— 只看总时长的话，父节点永远最大，
   因为父的数字里含着子节点，越往上数字越大，等于什么都没说。

   三个诚实前提直接写在卡片头上，不藏在帮助里：
     · 这是真执行（EXPLAIN ANALYZE 的语义），只是把结果丢掉；
     · 总耗时含探测自己的开销（每吐一行读一次时钟）；
     · 比本机时钟步进还短的耗时只能显示成 <步进，那是测不出来，不是真的 0。 */

function probePanel(data) {
  const box = el('div', 'probe-body');
  const results = data.results || [];
  const cards = results.filter(r => r.planTree);
  if (!cards.length) {
    if (data.error) box.appendChild(errorCard(data.error));
    else box.appendChild(el('div', 'results-empty', '没有拿到执行计划'));
    return box;
  }
  const stmts = splitStatements(lastSubmittedSQL || '');
  // 执行顺序是**整块探测**的读法，不是某条语句的属性 —— 放在最前面说一次。
  // 以前每张卡都印一遍，三条语句就是三遍一模一样的话。
  // （「这轮读没读盘」不同，那是每条各自的实情，仍留在各自的卡里。）
  box.appendChild(el('div', 'probe-order',
    '执行从最内层开始，同一层的左分支跑完才轮到右分支；最上面那行最后出结果。'
    + '左边的数字就是执行顺序，1 最先跑。'));
  cards.forEach((r, i) => box.appendChild(probeCard(r, i, stmts, cards.length)));
  return box;
}

// 服务端耗时去哪了：装载表 / 等锁 / 执行 / 收尾。
//
// 这一段是为了解释一桩悬案：探测里每一步都不到 1 ms，服务端却说 19 ms。
// 那 19 ms 里有 18 ms 花在「把表从页文件装进内存」—— 它发生在任何算子开始之前，
// 所以算子树里一分钱都看不到。不把这四段拆开，看的人只能猜「是不是磁盘慢」。
function probePhaseBar(r) {
  const ph = r.phases;
  if (!ph) return null;
  // execNs 是「规划 + 跑算子 + 整理输出」的总和。不拆开就会出现
  // 「执行 204 µs，可每一步加起来才 26 µs」—— 那 178 µs 全在规划和渲染里，
  // 而这两件事的优化方向和「跑得慢」完全不同。
  const execAll = ph.execNs || 0;
  const planNs = r.planNs || 0;
  // 「执行」直接用算子树的合计：这样条上的执行段与下面每一行严格对得上
  // （否则又会出现「执行 204 µs，各行加起来 26 µs」的对不上账）。
  const runNs = (r.planTree && r.planTree.totalNs) || 0;
  // 剩下的是「整理输出」：渲染 EXPLAIN 文本、建统计树 —— 探测自身的开销。
  const tailNs = Math.max(0, execAll - planNs - runNs);
  const segs = [
    { cls: 'ph-load', label: '装载表', ns: ph.loadNs || 0 },
    { cls: 'ph-lock', label: '等锁', ns: ph.lockNs || 0 },
    { cls: 'ph-plan', label: '规划', ns: planNs },
    { cls: 'ph-exec', label: '执行', ns: runNs },
    { cls: 'ph-explain', label: '整理输出', ns: tailNs },
    { cls: 'ph-end', label: '收尾', ns: ph.endNs || 0 },
  ].filter(s => s.ns > 0);
  const total = segs.reduce((a, s) => a + s.ns, 0);
  if (!total) return null;

  const box = el('div', 'probe-phases');

  // 条：按「各段占整条语句」画，不用独占口径 —— 这四段本来就是相加关系
  const bar = el('div', 'probe-phase-bar');
  for (const s of segs) {
    const i = el('i', s.cls);
    i.style.width = (s.ns * 100 / total) + '%';
    i.title = s.label + ' ' + fmtDur(s.ns);
    bar.appendChild(i);
  }
  box.appendChild(bar);

  const legend = el('div', 'probe-phase-legend');
  for (const s of segs) {
    const item = el('span', 'probe-phase-item');
    item.appendChild(el('span', 'probe-phase-dot ' + s.cls));
    let text = s.label + ' ' + fmtDur(s.ns);
    if (s.cls === 'ph-load' && ph.loadPages > 0) {
      text += '（读页 ' + fmtDur(ph.loadIoNs || 0) + ' / ' + fmtCount(ph.loadPages) + ' 页）';
    }
    item.appendChild(el('span', null, text));
    legend.appendChild(item);
  }
  box.appendChild(legend);

  // 规划占执行阶段的大头时点一句。这是最容易被误读的一段：
  // 看着「执行 204 µs」以为查询慢，其实算子在跑的时间只有几十微秒。
  if (planNs > 0 && execAll > 0 && planNs >= 20000 && planNs * 100 / execAll >= 40) {
    const pct = Math.round(planNs * 100 / execAll);
    box.appendChild(el('div', 'probe-phase-hint',
      '这一条的时间大头在「规划」（' + fmtDur(planNs) + '，占执行阶段的 ' + pct
      + '%）：挑索引、编译条件、把算子树搭起来，这些都发生在第一个算子开始跑之前。'
      + (runNs > 0 ? '真正跑算子只用了 ' + fmtDur(runNs) + '。' : '')
      + '两者要分开看：规划贵通常是表/索引多、条件复杂；执行贵才是数据量或索引没走对。'));
  }

  if (ph.loadNs > 0) {
    const io = ph.loadIoNs || 0;
    const other = Math.max(0, ph.loadNs - io);
    let hint = '这一次是首次访问这张表：' + fmtDur(ph.loadNs)
      + ' 花在把它装进内存，那时候还没有任何算子开始跑 —— 算子树里只剩执行的那点时间。'
      + '再执行一次就没有这一段了。';
    if (io > 0) {
      hint += '装载里读盘占 ' + Math.round(io * 100 / ph.loadNs) + '%（' + fmtDur(io)
        + '），其余 ' + fmtDur(other) + ' 是装载本身的开销（建页框、扫页内元组、打开索引），不是磁盘慢。';
    } else {
      hint += '这一次没有读页文件：页已经在缓冲池里。';
    }
    box.appendChild(el('div', 'probe-phase-hint', hint));
  }
  return box;
}

/* ---- 探测结果全屏 ---- */

// 做法是**把整张卡搬进覆盖层**，不是 clone：卡里有「原始文本」「? 说明」这些
// 展开状态，clone 出来是另一份节点，展开的东西全丢。搬过去再搬回来，
// 事件、状态、滚动位置都是原装的。
const probeFullEl = document.getElementById('probeFull');
const probeFullBody = document.getElementById('probeFullBody');
let probeFullCard = null;
let probeFullHome = null;

function openProbeFull(card) {
  if (probeFullCard) closeProbeFull();
  probeFullHome = { parent: card.parentNode, next: card.nextSibling };
  probeFullCard = card;
  card.classList.add('full');
  probeFullBody.appendChild(card);
  probeFullEl.classList.remove('hidden');
}

function closeProbeFull() {
  if (!probeFullCard) return;
  const card = probeFullCard;
  const home = probeFullHome;
  probeFullCard = null;
  probeFullHome = null;
  card.classList.remove('full');
  // 结果区如果已经被下一次执行重画过，原来的位置就没了 —— 那就别再搬回去，
  // 让它跟着旧节点一起丢掉（节点已经不在文档里，搬回去也是幽灵）。
  if (home && home.parent && home.parent.isConnected) {
    const next = home.next && home.next.parentNode === home.parent ? home.next : null;
    home.parent.insertBefore(card, next);
  }
  probeFullEl.classList.add('hidden');
}

// 关按钮 + Esc。Esc 用**捕获**阶段：模型图/设置那些面板也在 document 上听 Esc，
// 全屏开着的时候按 Esc 应该先退全屏，而不是把底下的面板一起关掉。
document.addEventListener('keydown', ev => {
  if (ev.key !== 'Escape' || !probeFullCard) return;
  ev.stopPropagation();
  ev.preventDefault();
  const btn = probeFullCard.querySelector('.probe-expand');
  if (btn) setProbeFullBtn(btn, false);
  closeProbeFull();
}, true);
document.getElementById('probeFullClose').addEventListener('click', () => {
  const btn = probeFullCard && probeFullCard.querySelector('.probe-expand');
  if (btn) setProbeFullBtn(btn, false);
  closeProbeFull();
});

function setProbeFullBtn(btn, on) {
  btn.textContent = on ? '⤡' : '⛶';
  btn.classList.toggle('on', on);
  btn.setAttribute('aria-pressed', String(on));
}

function probeCard(r, idx, stmts, count) {
  const card = el('div', 'probe-card');
  const head = el('div', 'probe-head');
  // 多语句时先标「第几条 / 共几条」：三张卡的标签、读法、结构全都一样，
  // 光靠 SQL 片段区分不够 —— 它还会被截断。
  if (count > 1) head.appendChild(el('span', 'probe-idx', (idx + 1) + ' / ' + count));
  head.appendChild(el('span', 'result-tag probe-tag', '执行探测'));

  const meta = [];
  if (r.tookNs !== undefined) meta.push('服务端 ' + fmtTook(r.tookNs));
  head.appendChild(el('span', 'result-meta', meta.join(' · ')));

  const sql = (stmts[idx] || '').trim();
  if (sql) {
    // 探测的 SQL 是加过前缀的，展示时把 EXPLAIN ANALYZE 去掉，看的是原来那句。
    // 100 字符：70 的时候 `… GROUP BY …` 之后的 ORDER BY / LIMIT 正好看不见，
    // 而那半句往往才是这条查询的关键。
    const shown = sql.replace(/^explain\s+(analyze\s+)?/i, '');
    const s = el('span', 'probe-sql', shown.split('\n')[0].slice(0, 100));
    s.title = sql;
    head.appendChild(s);
  }
  head.appendChild(el('span', 'spacer'));

  // 原始文本留着：有人就是习惯看树形文本，而且它是「没加工过」的那一份
  const txtBtn = el('button', 'plan-btn', '原始文本');
  txtBtn.type = 'button';
  const pre = el('pre', 'plan probe-raw', (r.plan || []).join('\n'));
  txtBtn.addEventListener('click', () => {
    pre.classList.toggle('show');
    txtBtn.classList.toggle('on');
  });
  head.appendChild(txtBtn);

  // 说明收进「?」：这几句每次执行都一样，常驻会把卡片撑高三行。
  // 展开时仍然在卡片内部（不是浮层）—— 浮层在窄屏上容易盖住结果。
  const helpBtn = el('button', 'probe-help', '?');
  helpBtn.type = 'button';
  helpBtn.title = '探测说明：它做了什么、数字怎么读';
  helpBtn.setAttribute('aria-expanded', 'false');
  const helpBox = el('div', 'probe-note hidden');
  helpBtn.addEventListener('click', () => {
    const nowHidden = helpBox.classList.toggle('hidden');
    helpBtn.classList.toggle('on', !nowHidden);
    helpBtn.setAttribute('aria-expanded', String(!nowHidden));
  });
  head.appendChild(helpBtn);

  // 全屏：算子多的时候这半屏高不够看（实测十几行 + 三段数字就顶到边了）
  const fullBtn = el('button', 'plan-btn probe-expand', '⛶');
  fullBtn.type = 'button';
  fullBtn.title = '全屏查看（Esc 退出）';
  fullBtn.setAttribute('aria-pressed', 'false');
  fullBtn.addEventListener('click', () => {
    if (probeFullCard === card) { setProbeFullBtn(fullBtn, false); closeProbeFull(); }
    else { openProbeFull(card); setProbeFullBtn(fullBtn, true); }
  });
  head.appendChild(fullBtn);

  card.appendChild(head);
  card.appendChild(pre);
  card.appendChild(helpBox);

  // 时间去向排在算子树之前：先回答「服务端那 19ms 在哪」，
  // 再看「每一步怎么花的」。顺序反了，读者会先被一排 0 搞糊涂。
  const phBar = probePhaseBar(r);
  if (phBar) card.appendChild(phBar);

  const tree = r.planTree;
  // 后端只在真执行（EXPLAIN ANALYZE）时才给统计树。没有树 = 这次只做了规划，
  // 一个数都采不到 —— 与其画一排 0 ns 让人以为计时坏了，不如直说。
  if (!tree || !tree.name) {
    card.appendChild(el('div', 'probe-empty',
      '这次没有拿到算子统计：语句只做了规划、没有真正执行（通常是发成了普通 EXPLAIN）。'
      + '点「执行探测」重跑一次即可。'));
    return card;
  }
  // 渲染顺序按树（前序），序号按**执行顺序**编（后序：子先父后，同级左先右）。
  // 两个顺序本来就不是一回事：列表要让人看出层级，编号要回答「谁先跑」。
  // 按显示顺序 1..N 编号会直接把 Project 说成第一步，正好反了。
  // 编号只反映各算子 Open() 的先后（实证见 exec/join.go 里先 left 后 right），
  // 带 ×N 轮的节点会被执行多次，一个数字表达不了，那种情况看旁边的标签。
  const seqOf = new Map();
  (function number(n) {
    (n.children || []).forEach(number);
    seqOf.set(n, seqOf.size + 1);
  })(tree);

  const nodes = [];
  (function walk(n, depth) {
    nodes.push({ n: n, depth: depth, seq: seqOf.get(n) });
    (n.children || []).forEach(c => walk(c, depth + 1));
  })(tree, 0);

  // 有树但一个数都没有：同一件事的另一种表现（老后端会返回一棵全 0 的树）。
  // 「服务端 197 µs，每一步却 0 ns」这种自相矛盾的画面就是这么来的。
  if (!nodes.some(it => (it.n.rows || 0) > 0 || (it.n.totalNs || 0) > 0)) {
    card.appendChild(el('div', 'probe-empty',
      '这次每一步的行数和耗时都是 0，说明查询没有真正被执行（发成了普通 EXPLAIN？）。'
      + '点「执行探测」重跑一次即可。'));
    return card;
  }

  // 根节点的 totalNs 偶尔会采成 0（探测开头那一瞬正好跨了计时源切换，
  // 或者整棵树的耗时被一次读数合并掉了）。别急着下「测不出来」的结论：
  // 先拿子节点里最大的那个当分母 —— 柱子有正确的比例，也不必蹦出一句
  // 「整条查询短于 1 ns」这种人话里不会有的说法。
  let total = tree.totalNs || 0;
  if (total <= 0) {
    for (const it of nodes) if ((it.n.totalNs || 0) > total) total = it.n.totalNs;
  }
  // 只有「粗到会吞掉一次操作」的时钟才需要解释测不出来（见 CLOCK_ROUGH_NS）。
  const roughClock = clockGranNs >= CLOCK_ROUGH_NS;
  let worst = nodes[0];
  for (const it of nodes) if (it.n.selfNs > worst.n.selfNs) worst = it;

  // 顺序有讲究：「真的跑了一遍」必须排第一 —— 它决定用户要不要用这个功能
  // （慢查询会真的再跑一次）。轮次和时间口径是读表细节，排在后面。
  const notes = [
    '真的跑了一遍，结果丢弃 —— 所以慢查询也要等它跑完。',
    '带 ×N 轮的算子会被执行 N 次：嵌套循环的外表每来一行，内表就重来一遍。',
    '行里显示的是独占时间（自己那份，已扣掉子节点）。鼠标停在算子上看含子节点的累计 —— 上面几行数字大，是因为它们把下面全部的活都算进去了。',
    '总耗时含探测开销（每吐一行读一次时钟），比正常执行略高。',
  ];
  if (roughClock) {
    notes.push('本机时钟步进 ' + fmtDur(clockGranNs) + '，比它短的会显示成 <'
      + fmtDur(clockGranNs) + '，那是测不出来，不是零成本。');
  }
  if (total <= 0 && roughClock) {
    notes.push('整条查询短于本机时钟步进，探测分辨不出哪个算子更贵。'
      + '想定位热点，换一条接近真实数据量的查询再探测。');
  }
  for (const n of notes) helpBox.appendChild(el('div', null, n));

  // 时钟够细的时候（TSC：刻度 1 ns）根本不会出现「测不出来」，
  // 这条提示也就不该出现 —— 出现过一次「短于本机时钟步进（1 ns）」，纯属噪音。
  if (total <= 0 && roughClock) {
    const gran = fmtDur(clockGranNs);
    card.appendChild(el('div', 'probe-empty',
      '整条查询短于本机时钟步进（' + gran + '），看不出哪个算子更贵 —— 点右上角 ? 看说明。'));
  }

  // 这轮到底读没读盘。
  //
  // 页数本来就有（时间去向的「装载表」+ 各行的 I/O 标签），但**没读盘的时候界面
  // 上什么都不说**，于是「扫描 12 行」很容易被当成「从磁盘读了 12 行」——
  // 真被这么问过。所以这里只在信息缺失的两种情况下补一句：
  //   · 完全没读盘 —— 界面上一片安静，最需要说明；
  //   · 装载表为 0 却有页读 —— 那是执行中换进来的，时间去向里没有对应段落。
  // 装载表 > 0 时不说话：那一段自己写着「读页 6.16 ms / 449 页」，再说一遍是重复。
  //
  // 求和只用 selfIo*（独占），父节点的 ioPages 含着子节点的，直接加会重复计数；
  // 装载表那一段发生在任何算子之前，单独加，不重不漏。纯前端求和，没有新增采集。
  const disk = { pages: (r.phases && r.phases.loadPages) || 0, ns: (r.phases && r.phases.loadIoNs) || 0 };
  for (const it of nodes) {
    disk.pages += it.n.selfIoPages || 0;
    disk.ns += it.n.selfIoNs || 0;
  }
  const loaded = (r.phases && r.phases.loadPages) || 0;
  if (disk.pages === 0) {
    card.appendChild(el('div', 'probe-order io',
      '本轮没有磁盘读 —— 数据全在缓冲池里，「扫描 N 行」只是在内存里遍历，没碰盘。'));
  } else if (loaded === 0) {
    card.appendChild(el('div', 'probe-order io',
      '本轮执行中从磁盘读了 ' + fmtCount(disk.pages) + ' 页，等盘 ' + fmtDur(disk.ns)
      + '（数据当时不在缓冲池里）。上面的「扫描 N 行」是扫过的逻辑行数，和读盘页数不是一回事。'));
  }

  const list = el('div', 'probe-list');
  for (const it of nodes) {
    list.appendChild(probeRow(it.n, it.depth, it.seq, total, total > 0 ? worst.n : null));
  }
  card.appendChild(list);

  if (total > 0 && worst.n.selfNs > 0) {
    const pct = Math.round(worst.n.selfNs * 100 / total);
    const line = el('div', 'probe-verdict');
    line.appendChild(el('span', 'probe-verdict-key', '最贵一步'));
    const bits = [worst.n.name];
    bits.push('独占 ' + fmtTook(worst.n.selfNs) + '，占 ' + pct + '%');
    if (worst.n.rows) bits.push('输出 ' + fmtCount(worst.n.rows) + ' 行');
    if (worst.n.scanned && worst.n.scanned !== worst.n.rows) {
      bits.push('扫描 ' + fmtCount(worst.n.scanned) + ' 行');
    }
    if (worst.n.loops) bits.push('跑了 ' + fmtCount(worst.n.loops) + ' 轮');
    // 求值占了大头就点出来：这句是「为什么这一步贵」的答案，藏在 tooltip 里太深。
    if (worst.n.evalNs > 0 && worst.n.evalNs * 2 >= worst.n.selfNs) {
      bits.push('其中求值 ' + fmtDur(worst.n.evalNs) + '（算表达式，含距离）');
    }
    line.appendChild(el('span', 'probe-verdict-text', bits.join(' · ')));
    card.appendChild(line);
  }
  return card;
}

// 内存标签的显示下限。低于这个量级不占标签位：`SELECT count(*)` 这种只有一个
// 分组的聚合也会报 56 B，满屏小数字会把真正危险的那个（几十 MB 的排序）淹掉。
const MEM_CHIP_MIN_BYTES = 256 << 10;

// 一行 = 一个算子。缩进表示树里的层级，但**不做折叠**：
// 一棵执行计划通常不到 10 行，折叠省不了多少地方，却要多一次点击。
function probeRow(n, depth, seq, total, worst) {
  const row = el('div', 'probe-row' + (n === worst ? ' is-worst' : ''));
  // 序号是执行顺序（后序算出来的），固定在最左边不随层级移动 —— 一列扫下来
  // 就是真实的先后：同级的两个 Seq Scan 谁是 1 谁是 2，一眼能看出来。
  // 缩进因此从整行挪到内容上（下面的 paddingLeft），否则序号会跟着一起右移。
  row.appendChild(el('span', 'probe-seq', String(seq)));

  const name = el('span', 'probe-name', n.name);
  name.title = n.name + (total > 0 ? '\n累计（含子节点）' + fmtTook(n.totalNs) : '');

  // 名字和说明竖着排。横向抢同一行时谁都不够宽：名字被截在 "on big…"，
  // 说明被截在「选索引连接：内表 big_demo 的 bi…」—— 两处都正好截在
  // 最该看的地方。竖排之后名字独占一行，说明在下面吃满整行宽度。
  // detail 的第一条当副标题。扫描算子那条「已扫描 N 行」不在这儿重复 ——
  // 右边的计数标签已经写了「扫描 N 行」，同一件事说两遍只会把行挤满。
  const main = el('div', 'probe-main');
  main.style.paddingLeft = (depth * 16) + 'px'; // 缩进只作用在内容上，序号列保持对齐
  main.appendChild(name);
  // 所有说明都铺出来，不只第一条：连接会写三条（决策理由、估算、实际），
  // 只显示第一条的话「估 50000 / 实际 19」这种关键对照根本看不到，
  // 而这正是「为什么顺序可能选错」的答案。
  const detail = (n.detail || []).filter(t => !/^已扫描/.test(t));
  if (detail.length) {
    const d = el('span', 'probe-detail', detail.join(' · '));
    d.title = n.detail.join('\n');
    main.appendChild(d);
  }
  row.appendChild(main);

  const tags = el('span', 'probe-tags');
  if (n.scanned) {
    // 扫描节点：真正值得看的是「扫过多少」，它才是代价的来源；
    // 输出行数对 Seq Scan 来说和它几乎一样，没必要并排写两个数字。
    //
    // 叫「扫描」不叫「读取」：这个数字**包含被上层过滤掉的行**，而且是逻辑
    // 行数 —— 数据在页池里时一行盘都不用读。叫「读取」会让人以为在跟磁盘打交道
    // （还真被这么问过：「读取 12 行是从磁盘读的吗」）。
    const c = el('span', 'probe-chip scan', '扫描 ' + fmtCount(n.scanned) + ' 行');
    c.title = '从堆表扫过多少行（含被上层过滤掉的）。这是逻辑行数，不是磁盘 I/O：'
      + '数据在页缓冲池里时一次盘都不用读。要判断有没有真读盘，看旁边的 I/O 标签，'
      + '或者柱子里的黄色段。';
    tags.appendChild(c);
  } else if (n.rows) {
    tags.appendChild(el('span', 'probe-chip', fmtCount(n.rows) + ' 行'));
  }
  if (n.loops) {
    const c = el('span', 'probe-chip loops', '×' + fmtCount(n.loops) + ' 轮');
    c.title = '子节点被重新启动的次数（嵌套循环跑了几轮）';
    tags.appendChild(c);
  }
  if (n.selfIoNs > 0) {
    let txt = 'I/O ' + fmtDur(n.selfIoNs);
    if (n.selfIOPages > 0) txt += ' / ' + fmtCount(n.selfIOPages) + ' 页';
    // 大字段不进页池，所以只有字节数、没有页数（见 storage/lob.go 开头）
    else if (n.selfIOBytes > 0) txt += ' / ' + fmtBytes(n.selfIOBytes) + ' 大字段';
    const c = el('span', 'probe-chip io', txt);
    c.title = '这一步自己等页文件等了多久（不含子节点）';
    tags.appendChild(c);
  }
  // 内存里攒了多少。只有物化算子有值（排序 / 去重 / 哈希聚合 / 连接）——
  // 这几块不受页池预算约束，是「进程内存为什么涨」最可能的答案。
  // 一定要说「约」：服务端算的是下限（只算行本身），真实占用只会更高。
  //
  // 低于 256KB 不给标签：`SELECT count(*)` 这种只有一个分组的聚合也会报 56 B，
  // 满屏的小数字会把真正危险的那个（几十 MB 的排序）淹掉。
  if (n.memBytes >= MEM_CHIP_MIN_BYTES) {
    const c = el('span', 'probe-chip mem', '约 ' + fmtBytes(n.memBytes));
    c.title = '这一步在内存里攒着 ' + fmtCount(n.memRows) + ' 行，按每行 24 + 32×列 折算的下限。'
      + '不含排序键、哈希桶、map 的桶数组，真实占用更高。这部分内存不受页池预算约束。';
    tags.appendChild(c);
  }
  // 表达式求值：`ORDER BY v <=> q` 的时间几乎全算在这里，而它记在排序算子的
  // 「独占」时间里。不单独标出来，读者只会看到「Top-N Sort 392µs」以为是排序慢。
  if (n.evalNs > 0) {
    const c = el('span', 'probe-chip eval', '求值 ' + fmtDur(n.evalNs));
    c.title = '这一步自己在算表达式（排序键 / 投影列 / 过滤条件）上花的时间，含在「独占」里。'
      + '向量距离算子（<-> <=> <#>）就是在这里算的 —— 所以向量 Top-K 慢在求值，不在排序。';
    tags.appendChild(c);
  }
  row.appendChild(tags);

  const pct = total > 0 ? Math.min(100, n.selfNs * 100 / total) : 0;
  const bar = el('span', 'probe-bar');
  // 有耗时但不到 2% 时也给一格，否则「花了一点时间」和「没花时间」看起来一样
  const shown = pct > 0 ? Math.max(2, pct) : 0;
  // 柱子分两段：等页文件的那截标黄。只有真读盘时才分得出来 ——
  // 默认配置下数据都在内存里，两段合一，和以前一样。
  const ioShare = (n.selfNs > 0 && n.selfIoNs > 0) ? Math.min(1, n.selfIoNs / n.selfNs) : 0;
  const rest = el('i', 'rest');
  rest.style.width = (shown * (1 - ioShare)) + '%';
  bar.appendChild(rest);
  if (ioShare > 0) {
    const ioBar = el('i', 'io');
    ioBar.style.width = (shown * ioShare) + '%';
    ioBar.title = '其中等页文件 ' + fmtDur(n.selfIoNs);
    bar.appendChild(ioBar);
  }
  row.appendChild(bar);

  // 时间列写的是**独占**时间（和柱子同口径）。独占为 0 的节点（Limit、Project
  // 这种纯透传）不打「<步进」—— 那会让人以为「很快」，其实它根本没有自己的活。
  let timeCell, timeTitle;
  if (total <= 0) {
    timeCell = fmtTook(n.totalNs);
    timeTitle = '';
  } else if (n.selfNs > 0) {
    timeCell = fmtTook(n.selfNs);
    timeTitle = '独占 ' + fmtTook(n.selfNs) + '（累计 ' + fmtTook(n.totalNs) + '）';
  } else {
    timeCell = '—';
    timeTitle = '没有自己的开销，时间都在子节点（累计 ' + fmtTook(n.totalNs) + '）';
  }
  const t = el('span', 'probe-time', timeCell);
  if (timeTitle) t.title = timeTitle;
  row.appendChild(t);

  row.appendChild(el('span', 'probe-pct', pct > 0 ? Math.round(pct) + '%' : ''));
  return row;
}

// 状态行的失败文案。标题的兜底值本身就叫「执行失败」，直接拼就成了
// 「失败 · 执行失败」—— 一句话说两遍。只有标题真的带来新信息时才接在后面
// （例如「语法错误」「权限不足」）。
function failLabel(title) {
  const t = String(title || '').trim();
  return !t || t === '失败' || t === '执行失败' ? '失败' : '失败 · ' + t;
}

function infoStatus(r) {
  const bits = [];
  if (typeof r.rowCount === 'number' && r.command === 'SELECT') bits.push(r.rowCount + ' 行');
  if (typeof r.affected === 'number' && r.affected > 0 && r.command !== 'SELECT') bits.push('影响 ' + r.affected + ' 行');
  if (r.tookNs !== undefined) bits.push('服务端 ' + fmtTook(r.tookNs));
  if (r.message) bits.push(r.message);
  return 'OK' + (bits.length ? ' · ' + bits.join(' · ') : '');
}

// 结果 tab 的内容：头（命令 / 行数 / 导出）+ 表体 + 分页条
// cmdLabel 把 PG 的命令标签压成「动词」。
//
// 标签原文带行数（SELECT 5 / INSERT 0 5 / UPDATE 3），右边 meta 又写着
// 「5 行」或「影响 3 行」—— 两处并排就成了「SELECT 5  5 行」，第一眼容易
// 读成「SELECT 5」是一条语句。所以徽标只留动词，行数交给 meta。
// 带空格的命令（CREATE TABLE / ALTER TABLE…）原样保留。
function cmdLabel(r) {
  const raw = r.tag || r.command || 'OK';
  const m = /^([A-Z]+)(\s+\d+)+$/.exec(raw);
  return m ? m[1] : raw;
}

function resultCard(r, idx) {
  const card = el('div', 'result-card');
  const head = el('div', 'result-head');
  head.appendChild(el('span', 'result-tag', cmdLabel(r)));
  const metaBits = [];
  if (typeof r.rowCount === 'number' && r.command === 'SELECT') metaBits.push(r.rowCount + ' 行');
  if (typeof r.affected === 'number' && r.affected > 0 && r.command !== 'SELECT') metaBits.push('影响 ' + r.affected + ' 行');
  if (r.tookNs !== undefined) metaBits.push(fmtTook(r.tookNs));
  const metaEl = el('span', 'result-meta', metaBits.join(' · '));
  if (r.tookNs !== undefined) {
    let tip = `服务端执行 ${r.tookNs} ns（含等待锁，不含 SQL 解析）`;
    if (clockGranNs >= CLOCK_ROUGH_NS) tip += `；本机时钟步进 ${fmtDur(clockGranNs)}`;
    metaEl.title = tip;
  }
  head.appendChild(metaEl);
  head.appendChild(el('span', 'spacer'));

  // 导出按钮：只有真的返回了行才有意义
  const acts = el('div', 'result-actions');
  acts.appendChild(exportBtn('CSV', () => {
    downloadText('query-' + stamp() + '.csv', '\ufeff' + csvOf(r), 'text/csv');
  }));
  acts.appendChild(exportBtn('JSON', () => {
    downloadText('query-' + stamp() + '.json', jsonOf(r), 'application/json');
  }));
  head.appendChild(acts);
  card.appendChild(head);
  card.appendChild(gridBlock(r, idx));
  return card;
}

// gridBlock 渲染结果表格 + 分页条。分页状态按「第几个结果」记在 pageState 里，
// 翻页时整体重渲染（结果集已经在内存里，不重新查库）。
// 结果表里长文本只显示预览。
//
// 大字段（LOB）现在能存 1MB，而单元格原来是 `white-space: pre-wrap` 全文展开：
// 实测 1200 字就能把一行撑到 411px，1MB 的值会把页面卡死（整段文本进 DOM + 反复排版）。
// 所以单元格里只放前 CELL_PREVIEW_CHARS 个字符（CSS 再夹三行），点开才看全文；
// 查看器自己也有渲染上限，但「复制全文」始终是完整内容。
const CELL_PREVIEW_CHARS = 160;
const CELL_VIEW_CHARS = 200000;

function cellIsLong(s) {
  if (s.length > CELL_PREVIEW_CHARS) return true;
  // 短字符串里换行太多也会把行撑高（≤160 字符，数一遍很便宜）
  let nl = 0;
  for (let i = 0; i < s.length; i++) {
    if (s.charCodeAt(i) === 10 && ++nl > 2) return true;
  }
  return false;
}

function openCellViewer(colName, text) {
  const modal = document.getElementById('cellModal');
  document.getElementById('cellTitle').textContent = colName ? colName + ' · 全文' : '单元格内容';
  const pre = document.getElementById('cellText');
  const cut = text.length > CELL_VIEW_CHARS;
  pre.textContent = cut ? text.slice(0, CELL_VIEW_CHARS) : text;
  pre.scrollTop = 0;
  const note = document.getElementById('cellNote');
  note.classList.toggle('hidden', !cut);
  note.textContent = cut
    ? `内容太长，这里只渲染前 ${CELL_VIEW_CHARS.toLocaleString()} 字符（共 ${text.length.toLocaleString()} 字符）；要完整内容点「复制全文」。`
    : '';
  const lines = text.split('\n').length;
  document.getElementById('cellMeta').textContent =
    `${text.length.toLocaleString()} 字符 · ${lines.toLocaleString()} 行`;
  document.getElementById('cellCopy').onclick = () => {
    copyText(text).then(ok => {
      const btn = document.getElementById('cellCopy');
      btn.textContent = ok ? '已复制' : '复制失败';
      setTimeout(() => { btn.textContent = '复制全文'; }, 1200);
    });
  };
  modal.classList.remove('hidden');
}

function closeCellViewer() {
  document.getElementById('cellModal').classList.add('hidden');
  // 正文可能有 20 万字符，关掉就放掉，别留着占内存
  document.getElementById('cellText').textContent = '';
}

// copyText 优先走剪贴板 API；非 https / 无权限时退回 textarea + execCommand。
function copyText(text) {
  if (navigator.clipboard && window.isSecureContext !== false) {
    return navigator.clipboard.writeText(text).then(() => true, () => legacyCopy(text));
  }
  return Promise.resolve(legacyCopy(text));
}

function legacyCopy(text) {
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch (e) { ok = false; }
  ta.remove();
  return ok;
}

// sortOrder 返回「第 i 行实际该显示 rows 里的哪一行」的下标表；不排序时返回 null。
//
// 排序在浏览器里对已拿到的行做（服务端已经按 LIMIT 返回），所以它是「看这份结果」
// 的视图操作，不会重新执行 SQL。相等值保持原顺序（下标兜底），不会来回跳。
function sortOrder(rows, st) {
  if (st.sortCol < 0) return null;
  const ci = st.sortCol;
  const dir = st.sortDir;
  const idx = Array.from({ length: rows.length }, (_, i) => i);
  idx.sort((a, b) => {
    const r = cmpCell(rows[a][ci], rows[b][ci]);
    return r !== 0 ? r * dir : a - b;
  });
  return idx;
}

// cmpCell 比较两个单元格的值。
// NULL 永远排最后（不管正序倒序）—— 「空值挡在最前面」比空值散在中间更难扫。
function cmpCell(a, b) {
  const an = a === null || a === undefined;
  const bn = b === null || b === undefined;
  if (an || bn) return an && bn ? 0 : an ? 1 : -1;
  if (typeof a === 'number' && typeof b === 'number') return a - b;
  if (typeof a === 'boolean' && typeof b === 'boolean') return (a ? 1 : 0) - (b ? 1 : 0);
  // numeric: true 让 "v2" 排在 "v10" 前面（编号列几乎是这种形态）
  return String(a).localeCompare(String(b), 'zh-Hans-CN', { numeric: true });
}

// colGrip 是表头右边缘那条拖拽手柄：拖动改列宽，双击恢复自适应。
function colGrip(th, ci, st) {
  const g = el('span', 'col-grip');
  g.addEventListener('pointerdown', ev => {
    ev.preventDefault();
    ev.stopPropagation();
    const startX = ev.clientX;
    const startW = th.getBoundingClientRect().width;
    try { g.setPointerCapture(ev.pointerId); } catch (e) {}
    const move = e => {
      th.style.minWidth = Math.max(48, Math.round(startW + (e.clientX - startX))) + 'px';
    };
    const up = () => {
      st.widths = st.widths || {};
      st.widths[ci] = Math.max(48, Math.round(th.getBoundingClientRect().width));
      g.removeEventListener('pointermove', move);
      g.removeEventListener('pointerup', up);
      g.removeEventListener('pointercancel', up);
    };
    g.addEventListener('pointermove', move);
    g.addEventListener('pointerup', up);
    g.addEventListener('pointercancel', up);
  });
  g.addEventListener('dblclick', ev => {
    ev.stopPropagation();
    th.style.minWidth = '';
    if (st.widths) delete st.widths[ci];
  });
  return g;
}

// 一根列能不能右对齐，看的是**列声明的类型**，不是值的 JS 类型。
// 服务端为了不丢精度，把 numeric 序列化成字符串（"42000" 而不是 42000），
// 于是只看 typeof 的结果是：同一张表里 id 右对齐、salary 左对齐，颜色也差一层。
// 也不能反过来「像数字的字符串就当数字」—— "007"、金额字符串里的 "1,000" 会被误判。
const NUMERIC_COL_RE = /^(int2|int4|int8|serial|bigserial|serial4|serial8|smallint|integer|bigint|float4|float8|real|double precision|numeric|decimal|money|oid)$/;
function isNumericCol(col) {
  if (!col || !col.type) return false;
  const base = String(col.type).toLowerCase().replace(/\(.*\)/, '').replace(/\s+/g, ' ').trim();
  return NUMERIC_COL_RE.test(base);
}

function gridBlock(r, idx) {
  const box = document.createDocumentFragment();
  const total = r.rows.length;
  let st = pageState.get(idx);
  if (!st) {
    // sortCol < 0 = 按服务端返回的顺序；widths 是拖过列宽之后的固定值
    st = { page: 0, size: 100, sortCol: -1, sortDir: 1, widths: {} };
    pageState.set(idx, st);
  }
  const pages = Math.max(1, Math.ceil(total / st.size));
  if (st.page > pages - 1) st.page = pages - 1;
  const from = st.page * st.size;
  const to = Math.min(from + st.size, total);

  const cols = r.columns || [];
  // 结果换了（重新执行、切库）之后列数可能变少，旧的下标就失效了
  if (st.sortCol >= cols.length) st.sortCol = -1;
  const order = sortOrder(r.rows, st);

  // 大结果集：表格只画当前页（见下面的分页），但**数据是全量传到浏览器的** ——
  // 几十万行时卡的是 JSON 解析和内存，不是 DOM。用户不知道为什么会卡，所以明说一句。
  if (total > 2000) {
    box.appendChild(el('div', 'grid-warn',
      `这个结果集有 ${total.toLocaleString()} 行，已经全部载入浏览器（表格只画当前页）。`
      + '只想看几行的话，在 SQL 里加 LIMIT 会快很多。'));
  }

  const wrap = el('div', 'grid-wrap');
  const table = el('table', 'grid');
  const thead = el('thead');
  const tr = el('tr');
  for (let ci = 0; ci < cols.length; ci++) {
    const c = cols[ci];
    const th = el('th');
    th.appendChild(el('span', 'cname', c.name));
    if (c.type) th.appendChild(el('span', 'ctype', c.type));
    if (st.sortCol === ci) {
      th.appendChild(el('span', 'sort-ind', st.sortDir > 0 ? '▲' : '▼'));
    }
    th.title = '点一下按这一列排序；拖右边缘调列宽（双击恢复）';
    if (st.widths && st.widths[ci]) th.style.minWidth = st.widths[ci] + 'px';
    th.addEventListener('click', ev => {
      if (ev.target.closest('.col-grip')) return; // 拖列宽不是点排序
      if (st.sortCol === ci) {
        st.sortDir = -st.sortDir;
      } else {
        st.sortCol = ci;
        st.sortDir = 1;
      }
      st.page = 0;
      renderResults(lastData, true);
    });
    th.appendChild(colGrip(th, ci, st));
    tr.appendChild(th);
  }
  thead.appendChild(tr);
  table.appendChild(thead);

  const tbody = el('tbody');
  for (let i = from; i < to; i++) {
    const row = r.rows[order ? order[i] : i];
    const tr2 = el('tr');
    for (let j = 0; j < row.length; j++) {
      const v = row[j];
      let td;
      if (v === null || v === undefined) {
        td = el('td', 'null', 'NULL');
      } else if (typeof v === 'boolean') {
        td = el('td', 'bool', v ? 'true' : 'false');
      } else if (typeof v === 'number' || isNumericCol(cols[j])) {
        td = el('td', 'num', String(v));
      } else {
        const s = String(v);
        if (cellIsLong(s)) {
          // 长文本：只放预览（多一行 div 是为了 CSS 夹行，td 上没法可靠夹高度）
          td = el('td', 'long');
          td.appendChild(el('div', 'cell-clip', s.slice(0, CELL_PREVIEW_CHARS)));
          td.title = `点击看全文（${s.length.toLocaleString()} 字符）`;
          td.addEventListener('click', () => openCellViewer(cols[j] && cols[j].name, s));
        } else {
          td = el('td', '', s);
        }
      }
      tr2.appendChild(td);
    }
    tbody.appendChild(tr2);
  }
  // 0 行：表头照画，下面补一行说明。只有表头没有字的话，
  // 分不清是「查了但没数据」还是「表格没画出来」。
  if (total === 0) {
    const trE = el('tr', 'grid-empty-row');
    const tdE = el('td', 'grid-empty-cell', '没有匹配的行');
    tdE.colSpan = Math.max(1, cols.length);
    trE.appendChild(tdE);
    tbody.appendChild(trE);
  }
  table.appendChild(tbody);
  wrap.appendChild(table);
  box.appendChild(wrap);

  const foot = el('div', 'grid-foot');
  foot.appendChild(el('span', 'grid-range',
    total === 0 ? '共 0 行' : `第 ${from + 1}–${to} 行 / 共 ${total} 行`));
  foot.appendChild(el('span', 'spacer'));

  if (total > 50) {
    const sizeSel = document.createElement('select');
    sizeSel.className = 'pg-size';
    for (const n of [50, 100, 200, 500]) {
      const o = document.createElement('option');
      o.value = String(n);
      o.textContent = n + ' 行/页';
      sizeSel.appendChild(o);
    }
    sizeSel.value = String(st.size);
    sizeSel.addEventListener('change', () => {
      st.size = parseInt(sizeSel.value, 10) || 100;
      st.page = 0;
      renderResults(lastData, true);
    });
    foot.appendChild(sizeSel);
    foot.appendChild(el('span', 'grid-range', `${st.page + 1}/${pages} 页`));

    const prev = el('button', 'pg-btn', '‹ 上一页');
    prev.disabled = st.page <= 0;
    prev.addEventListener('click', () => {
      if (st.page > 0) { st.page--; renderResults(lastData, true); }
    });
    foot.appendChild(prev);

    const next = el('button', 'pg-btn', '下一页 ›');
    next.disabled = st.page >= pages - 1;
    next.addEventListener('click', () => {
      if (st.page < pages - 1) { st.page++; renderResults(lastData, true); }
    });
    foot.appendChild(next);
  }

  box.appendChild(foot);
  return box;
}

function exportBtn(label, run) {
  const b = el('button', 'exp-btn', label);
  b.title = '导出为 ' + label;
  b.addEventListener('click', run);
  return b;
}

function stamp() {
  const d = new Date();
  const p = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}${p(d.getMonth() + 1)}${p(d.getDate())}-${p(d.getHours())}${p(d.getMinutes())}${p(d.getSeconds())}`;
}

function downloadText(name, text, mime) {
  const blob = new Blob([text], { type: mime + ';charset=utf-8' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  setTimeout(() => URL.revokeObjectURL(url), 2000);
}

function csvCell(v) {
  if (v === null || v === undefined) return '';
  const s = String(v);
  return /[",\r\n]/.test(s) ? '"' + s.replace(/"/g, '""') + '"' : s;
}

function csvOf(r) {
  const cols = (r.columns || []).map(c => c.name);
  const lines = [cols.map(csvCell).join(',')];
  for (const row of r.rows) lines.push(row.map(csvCell).join(','));
  return lines.join('\r\n');
}

function jsonOf(r) {
  const cols = (r.columns || []).map(c => c.name);
  const arr = r.rows.map(row => {
    const o = {};
    cols.forEach((c, i) => { o[c] = row[i] === undefined ? null : row[i]; });
    return o;
  });
  return JSON.stringify(arr, null, 2);
}

function errorCard(err) {
  const card = el('div', 'error-card');
  let title = err.title || '执行失败';
  if (!err.title && err.kind === 'lock_timeout') title = '锁冲突 · 等待超时';
  if (!err.title && err.kind === 'deadlock') title = '检测到死锁 · 已回滚';
  const head = el('div', 'error-head', title);
  const body = el('div', 'error-body', err.message || '未知错误');
  card.appendChild(head);
  card.appendChild(body);
  if (err.rolledBack) {
    card.appendChild(el('div', 'error-body error-pos', '整个事务已自动回滚并释放锁，修正后可直接重试。'));
  }
  if (err.line) {
    card.appendChild(el('div', 'error-body error-pos', `位置：第 ${err.line} 行，第 ${err.col} 列`));
  }
  if (typeof err.stmt === 'number' && err.stmt > 0) {
    card.appendChild(el('div', 'error-body error-pos', `第 ${err.stmt + 1} 条语句失败，之前的语句已生效`));
  }
  return card;
}

/* ---------------- 表结构 ---------------- */

async function loadSchema() {
  try {
    const data = await api('/api/schema');
    schemaCache = data.tables || [];
    renderSchema(schemaCache);
    updateTx(data.tx);
  } catch (e) {
    treeEl.innerHTML = '';
    treeEl.appendChild(el('div', 'empty-hint', '读取表结构失败：' + e.message));
  }
}

// schemaQuery 是侧栏的过滤词（小写）。表一多的时候纯靠滚找表太慢，
// 这里按表名做子串匹配，匹配不到给一句明确的空态，而不是「暂无表」那种误导。
let schemaQuery = '';
// 最近一次拿到的完整表列表：过滤只改显示，不清数据源（刷新时还要用它重画）
let lastSchemaTables = [];

function renderSchema(tables) {
  treeEl.innerHTML = '';
  lastSchemaTables = tables;
  if (!tables.length) {
    treeEl.appendChild(el('div', 'empty-hint', '暂无表，试试「载入示例数据」'));
    return;
  }
  const q = schemaQuery.trim().toLowerCase();
  const shown = q ? tables.filter(t => t.name.toLowerCase().includes(q)) : tables;
  if (!shown.length) {
    treeEl.appendChild(el('div', 'empty-hint', `没有匹配「${schemaQuery.trim()}」的表`));
    return;
  }
  for (const t of shown) {
    const node = el('div', 'table-node' + (expandedTables.has(t.name) ? ' open' : ''));
    const row = el('div', 'table-row');
    // 表注释进 tooltip：鼠标停一下就能知道「这张表是干嘛的」，
    // 又不用在侧栏里挤第二行（注释长的会把整个树撑变形）。
    row.title = `${t.name} · ${t.rows} 行 · ${t.columns.length} 个字段`
      + (t.comment ? `\n${t.comment}` : '')
      + '（点 ▶ 展开字段，右键有表操作）';
    const caret = el('span', 'caret', '▶');
    caret.addEventListener('click', ev => {
      ev.stopPropagation();
      const open = node.classList.toggle('open');
      if (open) expandedTables.add(t.name);
      else expandedTables.delete(t.name);
    });
    row.appendChild(caret);
    row.appendChild(el('span', 'tname', t.name));
    row.appendChild(el('span', 'tcount', String(t.rows)));
    row.addEventListener('click', () => openTable(t.name));
    row.addEventListener('contextmenu', ev => {
      ev.preventDefault();
      ev.stopPropagation();
      showCtxMenu(ev.clientX, ev.clientY, tableMenuItems(t));
    });
    node.appendChild(row);
    // 有注释才占一行：示例库里 articles 这种「需要一句话说明」的表
    // 直接在树里写清楚，否则用户只能靠名字猜。
    if (t.comment) {
      const note = el('div', 'table-note', t.comment);
      note.title = t.comment;
      node.appendChild(note);
    }

    const cols = el('div', 'cols');
    for (const c of t.columns) {
      const cr = el('div', 'col-row');
      cr.appendChild(el('span', '', c.name));
      if (c.primaryKey) cr.appendChild(el('span', 'pk', 'PK'));
      cr.appendChild(el('span', 'ctype', c.type));
      cr.title = `${c.name} ${c.type}${c.notNull ? ' NOT NULL' : ''}${c.default ? ' DEFAULT ' + c.default : ''}`
        + (c.comment ? `\n${c.comment}` : '');
      cr.addEventListener('click', ev => {
        ev.stopPropagation();
        lastTableName = t.name;
        editor.value = `SELECT ${qi(c.name)} FROM ${qi(t.name)} LIMIT 100;`;
        autoSize();
        run();
      });
      cols.appendChild(cr);
    }
    node.appendChild(cols);
    treeEl.appendChild(node);
  }
}

/* ---------------- 监控面板 ---------------- */

// 数据全部来自 /api/monitor（一次请求拿齐四块），轮询 2 秒。
// 设计原则对应后端：每个数字都能连到一个动作（Kill / EXPLAIN / 开超时），
// 连不上的就不放。

const monPanel = document.getElementById('monPanel');
const monEls = {
  verdict: document.getElementById('monVerdict'),
  verdictHead: document.getElementById('monVerdictHead'),
  verdictFoot: document.getElementById('monVerdictFoot'),
  layers: document.getElementById('monLayers'),
  lockBody: document.getElementById('monLockBody'),
  lockOk: document.getElementById('monLockOk'),
  sqlOk: document.getElementById('monSqlOk'),
  txOk: document.getElementById('monTxOk'),
  diagSub: document.getElementById('monDiagSub'),
  sort: document.getElementById('monSort'),
  tabs: document.getElementById('monTabs'),
  tabN: {
    lock: document.getElementById('monTabLockN'),
    sql: document.getElementById('monTabSqlN'),
    tx: document.getElementById('monTabTxN'),
  },
  nav: document.getElementById('monNav'),
  body: document.getElementById('monBody'),
  ioSum: document.getElementById('monIOSum'),
  spaceSub: document.getElementById('spaceSub'),
  mapBack: document.getElementById('mapBack'),
  mapCrumbs: document.getElementById('mapCrumbs'),
  mapGroup: document.getElementById('mapGroup'),
  mapJump: document.getElementById('mapJump'),
  mapRefresh: document.getElementById('mapRefresh'),
  mapFiles: document.getElementById('mapFiles'),
  mapBody: document.getElementById('mapBody'),
  mapCanvas: document.getElementById('mapCanvas'),
  mapTree: document.getElementById('mapTree'),
  mapRail: document.getElementById('mapRail'),
  mapGrip: document.getElementById('mapGrip'),
  mapNote: document.getElementById('mapNote'),
  mapZoom: document.getElementById('mapZoom'),
  mapZoomVal: document.getElementById('mapZoomVal'),
  mapZoomIn: document.getElementById('mapZoomIn'),
  mapZoomOut: document.getElementById('mapZoomOut'),
  mapZoomReset: document.getElementById('mapZoomReset'),
  pmGrid: document.getElementById('pmGrid'),
  pmLegend: document.getElementById('pmLegend'),
  pmSide: document.getElementById('pmSide'),
  pmVac: document.getElementById('pmVac'),
  pmMore: document.getElementById('pmMore'),
  spaceBar: document.getElementById('spaceBar'),
  spaceLegend: document.getElementById('spaceLegend'),
  spaceBody: document.getElementById('spaceBody'),
  spaceDetail: document.getElementById('spaceDetail'),
  spaceOk: document.getElementById('spaceOk'),
  setPop: document.getElementById('monSetPop'),
  setBtn: document.getElementById('btnMonSettings'),
  rates: document.getElementById('monRate'),
  proc: document.getElementById('monProc'),
  io: document.getElementById('monIO'),
  slowSql: document.getElementById('monSlowSQL'),
  slowTx: document.getElementById('monSlowTx'),
  pager: {
    lock: document.getElementById('monLockPager'),
    sql: document.getElementById('monSqlPager'),
    tx: document.getElementById('monTxPager'),
  },
  timeouts: document.getElementById('monTimeouts'),
  timeoutHint: document.getElementById('monTimeoutHint'),
  db: document.getElementById('monDB'),
  updated: document.getElementById('monUpdated'),
  dot: document.getElementById('monDot'),
  badge: document.getElementById('monBadge'),
  btn: document.getElementById('btnMonitor'),
};

let monOpen = false;

/* 基准页的状态提前声明：toggleMonitor(false) 会调 stopBenchPoll()，而它读这几个量。
   它们原来放在基准页那一段（文件靠后），页面加载时 openSettings()/openJSApp()
   会先调 toggleMonitor —— 那时这几个 let 还在 TDZ 里，一碰就抛
   ReferenceError，表现为"#settings / #jsapp 直达打不开面板"。
   现在提到这里，与 monOpen 同区。 */
let benchTimer = 0;      // 停在基准页时：1 秒一次，进度走得细
let benchBadgeTimer = 0; // 不在基准页时：3 秒一次，只为顶栏那个百分比
let benchRunning = false;
let benchHistory = null; // 上一次完整跑完的结果
let benchStatus = null;  // 最近一次 /api/bench/status 的顶层响应
let monData = null;
let monExpanded = {}; // key = 表名|会话 → 展开详情
let monTimeoutBuilt = false;
let monSavingTimeouts = false;

// 诊断区的 Tab。'' 表示「还没选过」——第一次打开时自动落到有内容的那个，
// 之后尊重用户的选择（每 2 秒轮询不能把人家正在看的 Tab 抢走）。
let monTab = '';
let monTabAuto = true;

// 顺序 = 页面上的顺序。锁明细放最后：它是「出事才看」的，平时先看慢SQL/慢事务。
const MON_TABS = ['sql', 'tx', 'lock'];

// 慢SQL/慢事务的排序口径。两个榜单后端都算好了（slowSql / slowSqlMax），
// 切换时不发请求、不等下一轮轮询。
//   total = 累计耗时：谁最费这台机器（高频小语句会冒头）
//   max   = 单次最慢：谁偶发卡了一下（偶发慢查询会冒头）
// 两种都要，因为它们是两个不同的问题：前者要优化，后者要排查。
let monSortBy = 'total';

function monStmtRows(m) {
  return monSortBy === 'max' ? (m.slowSqlMax || []) : (m.slowSql || []);
}
function monTxRows(m) {
  return monSortBy === 'max' ? (m.slowTxMax || []) : (m.slowTx || []);
}

// 锁明细没有「累计/单次」之分，切到锁 Tab 时把切换器藏起来。
function syncSortToggle() {
  if (!monEls.sort) return;
  monEls.sort.classList.toggle('hidden', monTab === 'lock' || monTab === 'space');
  for (const b of monEls.sort.querySelectorAll('button')) {
    b.classList.toggle('on', b.dataset.sort === monSortBy);
  }
}

if (monEls.sort) {
  monEls.sort.addEventListener('click', e => {
    const b = e.target.closest('button[data-sort]');
    if (!b) return;
    monSortBy = b.dataset.sort;
    syncSortToggle();
    if (monData) {
      monPage.sql = 0;
      monPage.tx = 0;
      renderSlowSQL(monData);
      renderSlowTx(monData);
      updateDiagSub();
    }
  });
}

// 顶栏三个入口反映「当前在哪」：在编辑器亮「首页」，看监控亮「监控」，开设置亮「设置」。
// 和页面级 Tab 用的是同一个选中底色，不另造一套视觉语言。
// 基准从顶栏挪进监控第 5 页后，这里就没有它的事了 —— 它靠「监控」按钮上的百分比 badge 露头。
// 关系图面板是否打开。声明在这里而不是文件末尾的「关系图」一节里：
// syncTopNav 在启动阶段就会被调到，那时末尾的 let 还在 TDZ 里，读到就抛错。
let erOpen = false;

// 总览是否打开。同样是为了 TDZ：syncTopNav 启动时就读它。
// 初始 true，和 index.html 里 #homePanel 默认可见保持一致 —— 两边不一致的话，
// 用 #console 落地时 closeHome() 会因为 homeOpen 已是 false 而什么都不做，
// 总览留在那儿盖住编辑器，看着像编辑器坏了。
let homeOpen = true;

function syncTopNav() {
  const ov = document.getElementById('btnOverview');
  const home = document.getElementById('btnHome');
  const mon = document.getElementById('btnMonitor');
  const er = document.getElementById('btnEr');
  const set = document.getElementById('btnSettings');
  const setOpen = !settingsPanel.classList.contains('hidden');
  const jsOpen = !jsappPanel.classList.contains('hidden');
  // 看单个脚本时算在「JS 应用」这一支里：顶栏只该亮一个地方，
  // 而它确实是 JS 应用页的下一层。
  const jsFileOpen = !jsfilePanel.classList.contains('hidden');
  // 总览和工作台是「二选一」的两页：总览亮着的时候工作台不亮。
  // 监控 / 模型图 / 设置是覆盖层，开着时这两页都不亮（它们盖在上面）。
  if (ov) ov.classList.toggle('on', homeOpen && !monOpen && !setOpen && !erOpen && !jsOpen && !jsFileOpen);
  if (home) home.classList.toggle('on', !homeOpen && !monOpen && !setOpen && !erOpen && !jsOpen && !jsFileOpen);
  if (mon) mon.classList.toggle('on', monOpen);
  if (er) er.classList.toggle('on', erOpen);
  if (set) set.classList.toggle('on', setOpen);
  // 设置 / 模型图收在「更多」里之后，光让菜单项亮是不够的 —— 菜单关着的时候
  // 顶栏三个主项全灭，人不知道自己在哪一页。所以「更多」跟着一起亮。
  const more = document.getElementById('btnMore');
  if (more) more.classList.toggle('on', erOpen || setOpen || jsOpen || jsFileOpen);

  // 顶栏左上角那两件（☰ 侧栏开关、库 ▾ 管理）只属于工作台 —— 只有那一页
  // 有侧栏，也只有那一页「当前库」是个真上下文。其它页左上角只留品牌。
  // 状态挂在 <html> 上，CSS 一条规则收放，不用逐个元素去 hide。
  const view = monOpen ? 'monitor' : setOpen ? 'settings' : erOpen ? 'model'
    : (jsOpen || jsFileOpen) ? 'jsapp'
    : (homeOpen ? 'overview' : 'work');
  const root = document.documentElement;
  if (root.dataset.view !== view) root.dataset.view = view;
}

function toggleMonitor(force) {
  const want = force === undefined ? !monOpen : force;
  // 设置和监控是同级页面，不能叠在一起（两层都是 fixed 覆盖全屏）。
  // 有未保存改动时 closeSettings 会问一句，用户选「不关」就放弃这次切换。
  if (want && !settingsPanel.classList.contains('hidden')) {
    closeSettings();
    if (!settingsPanel.classList.contains('hidden')) return;
  }
  monOpen = want;
  monPanel.classList.toggle('hidden', !monOpen);
  document.body.classList.toggle('mon-open', monOpen);
  if (monOpen) {
    pollMonitor();
    // 上次停在基准页：重开面板要接着看进度，把它的轮询拉起来
    if (monPageTab === 'bench') openBenchPage();
  } else {
    setMonSettings(false);
    stopBenchPoll(); // 面板关了，基准页的 1 秒轮询也停（任务还在跑就换慢轮询）
  }
  syncTopNav();
}

/* ---- 页面级 Tab：概览 / 诊断 / 存储 / 空间地图 ----
   按「回答什么问题」分：概览看健康与走势，诊断看谁在捣乱，存储看数字（够不够、
   该不该整理），空间地图看「东西在哪、长什么样」。
   诊断卡内部还有一层小 Tab（慢SQL/慢事务/锁），那是同一个问题的三种切面。 */
// Tab 顺序 = 使用顺序：先看健康（概览）、马上要排障就看谁在捣乱（诊断）、
// 确认是磁盘问题才去存储、然后是图形勘探（空间地图），基准放最后 ——
// 前面四个都是「此刻什么样」，基准是「性能基线」，量级不同的东西不插在中间。
// DOM 里的顺序要和这里一致。
const MON_PAGES = ['overview', 'diag', 'storage', 'map', 'bench'];
let monPageTab = 'overview';
// 基准页不该出现「暂停刷新 / 立即刷新 / 规则配置」：它跑的是自己那条几分钟的任务，
// 不跟每秒水位轮询，摆在那儿点不动只会让人以为坏了。
const MON_PAGES_NO_POLL = ['bench'];

function setMonPage(name) {
  if (MON_PAGES.indexOf(name) < 0) name = MON_PAGES[0];
  monPageTab = name;
  if (monEls.nav) {
    for (const b of monEls.nav.querySelectorAll('.mon-nav-tab')) {
      const on = b.dataset.page === name;
      b.classList.toggle('on', on);
      b.setAttribute('aria-selected', on ? 'true' : 'false');
    }
  }
  for (const p of monPanel.querySelectorAll('.mon-page')) {
    p.classList.toggle('hidden', p.dataset.page !== name);
  }
  // 空间地图是「画布吃满剩余高度」的：这一页不整页滚，否则画布高度算不出来。
  // 其余几页该多高就多高，靠 .mon-body 滚。
  if (monEls.body) {
    monEls.body.scrollTop = 0;
    monEls.body.classList.toggle('map-mode', name === 'map');
  }
  const noPoll = MON_PAGES_NO_POLL.indexOf(name) >= 0;
  for (const id of ['btnMonSettings', 'btnMonPause', 'btnMonRefresh']) {
    const b = document.getElementById(id);
    if (b) b.classList.toggle('hidden', noPoll);
  }
  if (monEls.updated) monEls.updated.classList.toggle('hidden', noPoll);
  // 空间是「点开才算」的：要 stat 每张表，下钻还要逐页读，不跟着轮询跑。
  if (name === 'storage' && !spaceData) loadSpace();
  if (name === 'map') {
    applyRailWidth();
    if (!spaceData) loadSpace();
    else renderMap();
  }
  // 基准同理：切到这一页才去问一次进度；离开这一页就把它的轮询停掉
  // （任务在跑时顶栏 badge 还有一条更慢的轮询兜着，见 syncBenchBadge）。
  if (name === 'bench') openBenchPage();
  else stopBenchPoll();
}

if (monEls.nav) {
  monEls.nav.addEventListener('click', e => {
    const b = e.target.closest('.mon-nav-tab');
    if (b) setMonPage(b.dataset.page);
  });
}

const btnGoStorage = document.getElementById('btnGoStorage');
if (btnGoStorage) btnGoStorage.addEventListener('click', () => setMonPage('storage'));

// 把诊断区切到某个 Tab。manual=true 表示用户点的，记下来不再自动改。
function setMonTab(name, manual) {
  if (MON_TABS.indexOf(name) < 0) name = MON_TABS[0];
  if (manual) monTabAuto = false;
  monTab = name;
  for (const b of monEls.tabs.querySelectorAll('.mon-tab')) {
    const on = b.dataset.tab === name;
    b.classList.toggle('active', on);
    b.setAttribute('aria-selected', on ? 'true' : 'false');
  }
  for (const p of monPanel.querySelectorAll('.mon-panel')) {
    p.classList.toggle('hidden', p.dataset.panel !== name);
  }
  syncSortToggle();
  updateDiagSub();
}

function monCounts() {
  const m = monData || {};
  return {
    lock: (m.locks || []).length,
    // 慢SQL/慢事务给的是「后端跟踪了多少个结构」（stmtLive/txLive），
    // 不是这次返回的行数 —— 榜单只给前 100 条，用行数会写成「跟踪 100 个」。
    sql: m.stmtLive || 0,
    tx: m.txLive || 0,
  };
}

// Tab 右侧的说明文字 + 锁明细上的条数。
// 只有锁明细带数字：「3 把锁」是个量，看得出规模；慢SQL/慢事务是「跟踪了多少
// 个结构」，不是「有几个问题」，数字挂在 Tab 上容易被误读，只写在右侧说明里。
function updateDiagSub() {
  const n = monCounts();
  const waiting = (monData && monData.locks || []).some(r => (r.waiters || []).length);
  const by = monSortBy === 'max' ? '单次最慢' : '累计耗时';
  const byTx = monSortBy === 'max' ? '单次最长' : '累计时长';
  const sub = {
    lock: n.lock ? `${n.lock} 把锁 · 按持有时长降序 · 点行展开事务详情` : '当前没有表锁',
    sql: n.sql ? `跟踪 ${n.sql} 个结构 · 按${by} · 点行看明细` : '还没有执行记录',
    tx: n.tx ? `跟踪 ${n.tx} 个结构 · 按${byTx} · 点行看明细` : '还没有结束的事务',
  };
  for (const k of MON_TABS) {
    const b = monEls.tabN[k];
    if (!b) continue;
    b.textContent = k === 'lock' && n.lock ? String(n.lock) : '';
    b.classList.toggle('alert', k === 'lock' && waiting);
  }
  if (monEls.diagSub) monEls.diagSub.textContent = sub[monTab] || '';
}

// 空表不画表格：一行居中提示，占位高度和一页 10 行差不多（见 .mon-panel 的
// min-height），免得切 Tab 时卡片忽高忽低。
function setPanelEmpty(panel, ok, empty, text) {
  panel.classList.toggle('is-empty', empty);
  ok.classList.toggle('hidden', !empty);
  if (empty && text) ok.textContent = text;
}

/* ---- 诊断区表格分页 ----
   三张表都按 10 行一页：慢SQL 环最多 256 条，全平铺会把面板拉成一屏半，而真正
   要看的永远是前几条。页码按 Tab 各存一份 —— 切走再切回来还在原来那页。 */
const MON_PAGE_SIZE = 10;
const monPage = { sql: 0, tx: 0, lock: 0 };

// 取当前页的行。rows 是后端给的完整列表，这里只切片、不重新请求。
// 页码越界（数据变少 / 翻到最后一页后记录被挤掉）时收到最后一页，不留空页。
function monPageRows(kind, rows) {
  const pages = Math.max(1, Math.ceil(rows.length / MON_PAGE_SIZE));
  if (monPage[kind] > pages - 1) monPage[kind] = pages - 1;
  if (monPage[kind] < 0) monPage[kind] = 0;
  const start = monPage[kind] * MON_PAGE_SIZE;
  return { slice: rows.slice(start, start + MON_PAGE_SIZE), start, pages, total: rows.length };
}

// 分页条。只要有一行数据就显示，一页装得下时两个按钮都禁用 —— 这样「表格区」
// 的高度是恒定的（表头 + 10 行 + 这一条），数据从 3 条变 15 条、切 Tab、翻页
// 都不会让卡片长高或缩水。空态才藏起来（那时整块由 .mon-ok 占位）。
function renderPager(kind, pages, total) {
  const box = monEls.pager[kind];
  if (!box) return;
  box.innerHTML = '';
  if (!total) {
    box.classList.add('hidden');
    return;
  }
  box.classList.remove('hidden');
  box.appendChild(el('span', 'pg-info',
    `第 ${monPage[kind] + 1}/${pages} 页 · 共 ${total} 条`));

  const go = delta => {
    monPage[kind] += delta;
    // 只重画这一张表：翻页跟其它卡片无关，没必要整块重渲染（那还会让
    // 正在展开的锁详情、其它表格的滚动位置一起闪一下）。
    const draw = { lock: renderLocks, sql: renderSlowSQL, tx: renderSlowTx }[kind];
    if (draw && monData) draw(monData);
  };
  const mk = (label, disabled, delta) => {
    const b = el('button', 'pg-btn', label);
    b.type = 'button';
    b.disabled = disabled;
    b.addEventListener('click', () => go(delta));
    box.appendChild(b);
  };
  mk('‹ 上一页', monPage[kind] <= 0, -1);
  mk('下一页 ›', monPage[kind] >= pages - 1, +1);
}

/* 规则配置浮层：超时开关是全局安全配置，不是监控数据，
   常年铺在页面最底部只会让人在告警时往下滚。收进右上角齿轮。 */
function monSettingsOpen() {
  return !!(monEls.setPop && !monEls.setPop.classList.contains('hidden'));
}

function setMonSettings(open) {
  if (!monEls.setPop) return;
  monEls.setPop.classList.toggle('hidden', !open);
  if (monEls.setBtn) monEls.setBtn.classList.toggle('on', open);
  if (open) {
    const first = monEls.timeouts.querySelector('input');
    if (first) first.focus();
  }
}

// 把毫秒渲染成人话。锁明细里的时长是面板的核心指标，不能只显示 0。
function fmtMs(ms) {
  if (ms === undefined || ms === null) return '—';
  if (ms < 0) ms = 0;
  if (ms < 1) return '<1ms';
  if (ms < 1000) return Math.round(ms) + ' ms';
  if (ms < 60000) return (ms / 1000).toFixed(ms < 10000 ? 2 : 1) + ' s';
  if (ms < 3600000) return Math.floor(ms / 60000) + 'm' + Math.round((ms % 60000) / 1000) + 's';
  return (ms / 3600000).toFixed(1) + 'h';
}

// 纳秒（后端样本）→ 毫秒文案；小于时钟步进的显示成 "<0.20ms"，不然一片 0.00 很吓人。
function fmtNs(ns) {
  if (!ns || ns <= 0) return '—';
  if (clockGranNs >= CLOCK_ROUGH_NS && ns < clockGranNs) {
    return '<' + (clockGranNs / 1e6).toFixed(2) + 'ms';
  }
  return fmtMs(ns / 1e6);
}

// monPaused：暂停轮询。截图取证、对比两条 SQL 前后的水位时，画面每秒在跳没法看。
// 暂停只停「取数据」，已经画出来的内容原样留着；点一下继续会立刻拉一次。
let monPaused = false;

function setMonPaused(on) {
  monPaused = on;
  const b = document.getElementById('btnMonPause');
  b.textContent = on ? '▶' : 'Ⅱ';
  b.setAttribute('aria-pressed', on ? 'true' : 'false');
  b.title = on ? '继续刷新' : '暂停刷新';
  b.classList.toggle('on', on);
  if (on) {
    monEls.updated.textContent = '已暂停';
  } else {
    pollMonitor();
  }
}

async function pollMonitor() {
  if (monPaused) return;
  let m;
  try {
    m = await api('/api/monitor');
  } catch (e) {
    return; // 轮询失败不打断操作
  }
  if (!m || m.water === undefined) return;
  monData = m;
  renderMonBadge(m);
  if (monOpen) renderMonitor(m);
  // 总览和监控共用这一趟请求：同一份快照画两页，数字必然一致，
  // 而且任一页开着都只有一路轮询。
  if (homeOpen) renderHome(m);
}

// 顶栏的小圆点 + 待处理计数：面板关着也要能看出「现在不对劲」。
function renderMonBadge(m) {
  const w = m.water || {};
  const lvl = w.level || 'green';
  monEls.dot.className = 'mon-dot ' + lvl;
  syncTopDot();
  const n = (w.wait || 0) + (w.queue || 0);
  if (n > 0) {
    monEls.badge.textContent = String(n);
    monEls.badge.classList.remove('hidden');
  } else {
    monEls.badge.classList.add('hidden');
  }
}

// 圆点 hover 的文字：健康状态 + 事务状态一起给。
// 原来顶栏单独挂一个「空闲」药丸，可「空闲」正是默认状态、说了等于没说；
// 颜色本来就一眼能看出没问题，文字放到 tooltip 里，省下顶栏宽度。
function syncTopDot() {
  if (!monEls.dot) return;
  const lvl = monEls.dot.className.indexOf('yellow') >= 0 ? 'yellow'
    : (monEls.dot.className.indexOf('red') >= 0 ? 'red' : 'green');
  const health = lvl === 'green' ? '健康'
    : (lvl === 'yellow' ? '有排队或槽位已满' : '排队触顶或锁成瓶颈');
  let st = '空闲';
  if (lastTx.active) {
    st = lastTx.aborted ? '事务已中止' : ('事务中 · ' + lastTx.changes + ' 行未提交');
  }
  const tip = health + ' · ' + st;
  monEls.dot.title = tip;
  // 圆点只有 10px，hover 命中区太小；按钮整体也带上同一句，鼠标落在文字上也能看到。
  if (monEls.btn) monEls.btn.title = '监控 · ' + tip;
}

function renderMonitor(m) {
  monEls.db.textContent = m.water.db || '';
  monEls.updated.textContent = new Date(m.nowMs || Date.now()).toLocaleTimeString('zh-CN', { hour12: false });
  renderVerdict(m);
  renderLayers(m.layers || {}, m.water || {});
  renderRates(m);
  renderProc(m);
  renderIO(m);
  renderIOSummary(m);
  renderLocks(m);
  renderSlowSQL(m);
  renderSlowTx(m);
  renderTimeouts(m.timeouts || {});
  if (!monTab) {
    // 第一次打开：有锁就直接看锁明细（它最先出事），否则落在第一个 Tab。
    const n = monCounts();
    setMonTab(n.lock ? 'lock' : 'sql', false);
  } else {
    updateDiagSub();
  }
}

/* ---- 0. 结论卡 ----
   概览页原来一上来就是「水位 / 执行槽位 0/32 / 等锁 0 / P95 …」，全是数字。
   看得懂的人当然看得懂，但第一次打开的人要自己判断「这算正常吗」。
   这一块只回答三个问题：有没有事、现在多忙、要不要动手。 */

function renderVerdict(m) {
  const box = monEls.verdict;
  if (!box) return;
  const w = m.water || {};
  const slowN = (m.slowSql || []).reduce((s, x) => s + (x.n || 0), 0);

  // 结论只跟健康灯走：yellow = 有排队/等锁，red = 已经顶到上限。
  const lvl = w.level === 'red' ? 'red' : (w.level === 'yellow' ? 'yellow' : 'green');
  const title = lvl === 'red' ? '有点撑不住了' : (lvl === 'yellow' ? '有点忙' : '运行正常');
  const sub = lvl === 'green'
    ? '没人排队、没人在等锁，下面这些数字可以不用管'
    : '先看「诊断」——那里能回答「谁在挡谁」';

  // 头（有没有事）和尾（要不要动手）各自填自己那块容器：
  // 中间那排数字由 renderLayers 写进 #monLayers，三者同在一张卡里。
  const head = monEls.verdictHead;
  const foot = monEls.verdictFoot;
  if (!head || !foot) return;

  head.innerHTML = '';
  head.appendChild(el('span', 'vd-dot ' + lvl));
  const ht = el('div', 'vd-headtext');
  ht.appendChild(el('div', 'vd-title', title));
  ht.appendChild(el('div', 'vd-sub', sub));
  head.appendChild(ht);
  foot.innerHTML = '';

  // 建议动作：最多两条，没有就不出现 —— 正常的时候不该有按钮在勾人去点
  const advice = [];
  if ((w.queue || 0) > 0) {
    advice.push({ text: `有 ${w.queue} 条在排队等执行槽位`, tab: 'lock', btn: '看锁明细' });
  } else if ((w.wait || 0) > 0) {
    advice.push({ text: `有 ${w.wait} 个事务在等锁`, tab: 'lock', btn: '看锁明细' });
  }
  if (slowN >= 3) {
    advice.push({ text: `记录了 ${slowN} 条慢查询，可以看看是哪几条`, tab: 'sql', btn: '看慢 SQL' });
  }
  if (advice.length) {
    const wrap = el('div', 'vd-advice');
    for (const a of advice.slice(0, 2)) {
      const row = el('div', 'vd-adv');
      row.appendChild(el('span', 'vd-advtext', a.text));
      const b = el('button', 'space-rescan', a.btn);
      b.type = 'button';
      b.addEventListener('click', () => {
        setMonPage('diag');
        setMonTab(a.tab, true);
      });
      row.appendChild(b);
      wrap.appendChild(row);
    }
    foot.appendChild(wrap);
  }

  // 累计次数原来只在水位条上。它是「自启动以来」的背景值，跟结论放一起，
  // 比夹在两张卡中间合适（也顺手让这个数只剩一处）。
  const c = m.counters || {};
  foot.appendChild(el('div', 'vd-counts',
    `Kill ${c.kills || 0} · 慢SQL回滚 ${c.slowSqlAborts || 0} · 慢事务回滚 ${c.slowTxAborts || 0}`));

  box.dataset.level = lvl;
}

/* ---- 2. 三层状态 ---- */

function renderLayers(layers, water) {
  monEls.layers.innerHTML = '';
  const w = water || {};
  // 顺序与一个请求怎么才跑得起来一致：排队（等槽位）→ 等锁 → 执行。
  // max 是「这一层的并发上限」，只有排队和执行有；等锁没有上限，由锁自己决定。
  const cards = [
    {
      key: 'queued', name: '排队', lv: 'lv-queue', max: w.queueMax > 0 ? w.queueMax : 0,
      tip: '等执行槽位的请求数；触顶会被快速拒绝（背压）',
      bad: w.queueMax > 0 && (w.queue || 0) >= w.queueMax, warn: (w.queue || 0) > 0,
      none: '没有',
    },
    {
      key: 'waiting', name: '等锁', lv: 'lv-wait', max: 0,
      tip: '正在等表锁的事务数；多于执行数说明瓶颈在锁，不在算力',
      bad: (w.exec || 0) > 0 && (w.wait || 0) > (w.exec || 0), warn: false,
      none: '没有',
    },
    {
      key: 'running', name: '执行', lv: 'lv-run', max: w.execMax > 0 ? w.execMax : 0,
      tip: '并发执行槽位：事务持有（空闲事务也占位），不是「正在跑 SQL 的条数」',
      bad: false, warn: false,
      // 这条和上面「max 113 ms」并不矛盾：max 是窗口内的历史样本，
      // 这一行说的是「此刻」。所以措辞要带上「此刻」，别写成「没有」。
      none: '此刻没有在跑的语句',
    },
  ];
  for (const c of cards) {
    const d = layers[c.key] || {};
    const box = el('div', 'mon-layer');
    box.title = c.tip;
    if (c.bad) box.classList.add('is-bad');
    else if (c.warn) box.classList.add('is-warn');

    const head = el('div', 'lv-head');
    head.appendChild(el('i', 'lv-dot ' + c.lv));
    head.appendChild(el('span', 'lv-name', c.name));
    const num = el('b', 'lv-count', String(d.count || 0));
    if (c.max) num.appendChild(el('i', 'lv-cap', '/' + c.max));
    head.appendChild(num);
    box.appendChild(head);

    const stat = el('div', 'lv-stat');
    stat.appendChild(el('span', '', 'p50 ' + fmtNs(d.p50Ns)));
    stat.appendChild(el('span', '', 'p95 ' + fmtNs(d.p95Ns)));
    stat.appendChild(el('span', '', 'max ' + fmtNs(d.maxNs)));
    box.appendChild(stat);

    const lg = d.longest;
    const lastRow = el('div', 'lv-longest');
    if (lg) {
      lastRow.appendChild(el('span', 'lv-sess', sessionShort(lg.session)));
      lastRow.appendChild(el('span', 'lv-held', '已 ' + fmtMs(lg.stateMs)));
      const what = (lg.tables && lg.tables.length ? lg.tables.join(',') + ' · ' : '') + (lg.sql || '');
      const prev = el('span', 'lv-sql', what || '—');
      prev.title = lg.sql || '';
      lastRow.appendChild(prev);
    } else {
      lastRow.appendChild(el('span', 'lv-none', c.none));
    }
    box.appendChild(lastRow);
    monEls.layers.appendChild(box);
  }
}

/* ---- 3. 吞吐与连接：QPS / TPS / 连接数 ---- */

// 三个数回答「库有多忙」，和上面三层的「卡在哪」是不同的问题：
// 三层是瞬时的、告诉你现在哪里堵着；这里是走势、告诉你刚才忙成什么样。
// 排障时最有用的组合是「等锁数一直不为 0 + QPS 掉到地板」——
// 那不是没人来，是全被锁住了。
// 吞吐/资源曲线的时间窗口（秒）。只影响「画多久」，采样节奏与 5 秒均值口径都不变。
// 服务端最多留 5 分钟，所以不给 15 分钟这种画出来一半是空的选项。
const MON_WIN_KEY = 'godb.monWin';
let monWinSec = (() => {
  const n = parseInt(localStorage.getItem(MON_WIN_KEY) || '', 10);
  return n === 60 || n === 300 ? n : 300;
})();

// winSlice 按 atMs 截出窗口内的点；点太少（刚启动）就原样返回，别画出空图。
function winSlice(pts) {
  if (!pts || pts.length < 2) return pts || [];
  const cut = Date.now() - monWinSec * 1000;
  const out = pts.filter(pt => (pt.atMs || 0) >= cut);
  return out.length >= 2 ? out : pts.slice(-2);
}

function winLabel() {
  return monWinSec === 60 ? '1 分钟' : '5 分钟';
}

function syncWinHint() {
  const a = document.getElementById('monRateSub');
  if (a) a.textContent = `每秒采样 · 最近 ${winLabel()} · 当前值为 5 秒平均`;
  const b = document.getElementById('monProcSub');
  if (b) b.textContent = `每秒采样 · 最近 ${winLabel()}`;
  const box = document.getElementById('monWin');
  if (box) {
    for (const btn of box.querySelectorAll('button')) {
      const on = String(monWinSec) === btn.dataset.win;
      btn.classList.toggle('on', on);
      btn.setAttribute('aria-pressed', on ? 'true' : 'false');
    }
  }
}

document.getElementById('monWin').addEventListener('click', ev => {
  const btn = ev.target.closest('button[data-win]');
  if (!btn) return;
  const n = parseInt(btn.dataset.win, 10);
  if (n === monWinSec) return;
  monWinSec = n;
  try { localStorage.setItem(MON_WIN_KEY, String(n)); } catch (e) {}
  syncWinHint();
  if (monData) renderMonitor(monData);
});

function renderRates(m) {
  syncWinHint(); // 文案与按钮激活态跟着窗口走（每秒一次的几个 DOM 查询，可以忽略）
  const r = m.rates || {};
  const box = monEls.rates;
  if (!box) return;
  box.innerHTML = '';
  const pts = winSlice(r.series || []);

  const grid = el('div', 'proc-grid');
  grid.appendChild(statCell(
    'QPS',
    r.sampled ? String(r.qps) : '—',
    `峰值 ${r.peakQps || 0} · 语句/秒`,
    '每秒成功执行的语句数，不含 BEGIN/COMMIT —— 和会话详情里的「语句数」同口径'));
  grid.appendChild(statCell(
    'TPS',
    r.sampled ? String(r.tps) : '—',
    `峰值 ${r.peakTps || 0} · 事务/秒`,
    '每秒结束的事务数（提交 + 回滚）。QPS 高 TPS 低 = 每条语句一个自动提交事务；QPS 低 TPS 高 = 空事务多'));
  grid.appendChild(statCell(
    '连接',
    String(r.conns || 0),
    `峰值 ${r.peakConns || 0} · 会话数`,
    '当前会话数（控制台 HTTP + PG 连接）。只涨不降要怀疑连接泄漏'));
  box.appendChild(grid);

  if (pts.length < 2) {
    box.appendChild(el('div', 'mon-none', '曲线需要至少两个采样点（一秒一个）。'));
    return;
  }

  box.appendChild(sparkLines(pts, [
    { get: pt => pt.qps, color: 'var(--accent)', width: 1.4, label: 'QPS', fmt: v => String(v) },
    // TPS 用虚线：自动提交时 QPS 和 TPS 完全相等，两条实线会重叠成一条，
    // 看着像「TPS 没画出来」。虚线叠在实线上，两条都在。
    { get: pt => pt.tps, color: 'var(--ok)', width: 1.2, opacity: 0.9, dash: '5 3', label: 'TPS', fmt: v => String(v) },
  ], {
    mode: 'zero',
    key: 'rate-qps',
    legend: '<span class="spark-row"><i class="spark-k cpu"></i>QPS<i class="spark-k mem"></i>TPS（虚线）</span>',
    tip: '两条线共用纵轴：都是「每秒次数」，量级天生可比。QPS 远高于 TPS 说明基本是自动提交',
  }));

  box.appendChild(sparkLines(pts, [
    { get: pt => pt.conns, color: 'var(--warn)', width: 1.2, label: '连接数', fmt: v => String(v) },
  ], {
    mode: 'range',
    key: 'rate-conn',
    legend: '<span class="spark-row"><i class="spark-k conn"></i>连接数</span>',
    tip: '纵轴取这段区间的上下界：连接数平时几乎不动，从 0 起画就只是一条贴顶直线',
  }));
}

/* ---- 曲线通用件：刻度 + 悬浮读数 ---- */

// 时刻只到秒：采样本来就是秒级的，毫秒既没意义又占宽度。
function fmtClock(ms) {
  if (!ms) return '';
  const d = new Date(ms);
  const p = x => (x < 10 ? '0' : '') + x;
  return p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
}

// 刻度数字。左边沟槽只有 40px，位数必须克制：小于 1 的留两位（0.25 核），
// 其余最多一位小数，上千就取整。
function fmtAxis(v) {
  const a = Math.abs(v);
  if (a >= 1000) return String(Math.round(v));
  if (a < 1) return String(Math.round(v * 100) / 100);
  return String(Math.round(v * 10) / 10);
}

// 三档刻度：顶 / 中 / 底。取整后和相邻档撞车就把这一档丢掉，
// 免得沟槽里出现两个一模一样的数（连接数 12~13 这种窄区间很容易撞）。
function axisTicks(lo, hi, yPct, fmt) {
  const cand = [[hi, yPct(hi)], [(lo + hi) / 2, yPct((lo + hi) / 2)], [lo, yPct(lo)]];
  const out = [];
  for (const [v, pct] of cand) {
    const text = fmt(v);
    if (out.length && out[out.length - 1].text === text) continue;
    out.push({ text: text, pct: pct });
  }
  return out;
}

// 覆盖层：刻度文字 + 竖线 + 跟随点 + 读数卡片。
// 全部是 HTML 绝对定位，一个字都不放进 SVG —— 图是 preserveAspectRatio="none"
// 横向拉伸铺满卡片的，画在里面的 <text> 会跟着被拉扁，字读不出来。
function sparkOverlay(ticks, lines) {
  let h = '';
  for (const t of ticks) {
    h += `<span class="spark-y" style="top:${t.pct.toFixed(1)}%">${t.text}</span>`;
  }
  h += '<i class="spark-cursor"></i>';
  for (const l of lines) h += `<i class="spark-dot" style="background:${l.color}"></i>`;
  h += '<div class="spark-hover"></div>';
  return h;
}

// 横轴只标起点 / 中点 / 终点：一分钟就是 60 个采样点，全标出来是一团黑。
// 点少的时候中点和起点常常落在同一秒，那就留空占位 —— 空着也比重复两次强，
// 两端对齐也不会跑。
function sparkAxisX(points) {
  const n = points.length;
  const a = fmtClock(points[0].atMs);
  const mid = fmtClock(points[Math.floor((n - 1) / 2)].atMs);
  const b = fmtClock(points[n - 1].atMs);
  return '<div class="spark-x">' +
    `<span>${a}</span>` +
    `<span>${mid === a || mid === b ? '' : mid}</span>` +
    `<span>${b}</span>` +
    '</div>';
}

// 曲线悬停状态。监控每秒刷一次、每秒重建整块卡片，卡片上的读数也会跟着没掉 ——
// 鼠标不动却看见卡片闪一下，是比「弹得慢」更难受的毛病。所以把位置记在外面，
// 重建后按同一个比例放回去。
let sparkHover = null; // { key, xr, yr }

// 指针此刻落在哪儿（视口坐标）。为什么要单独记一份：这些图每秒重建一次，
// pointerleave 有时会派给那个**已经被摘掉**的旧节点 —— 只看事件会两头错：
// 伪 leave 把读数牌清掉（鼠标没动却闪一下），真离开又漏掉（牌子赖着不走）。
// 所以让位置来做裁判。capture + passive：谁 stopPropagation 都拦不住它。
let ptrLast = null;
addEventListener('pointermove', ev => { ptrLast = { x: ev.clientX, y: ev.clientY }; },
  { capture: true, passive: true });
addEventListener('pointerleave', () => { ptrLast = null; }, { capture: true, passive: true });

// 指针还在不在任意一张走势图上。用它代替「plot.isConnected」判断真假 leave：
// 节点被替换的那一瞬间，指针明明还停在图上，旧节点的 isConnected 却已经是 false。
function ptrOverSpark() {
  if (!ptrLast) return false;
  for (const p of document.querySelectorAll('.spark-plot')) {
    const r = p.getBoundingClientRect();
    if (r.width && ptrLast.x >= r.left - 1 && ptrLast.x <= r.right + 1 &&
        ptrLast.y >= r.top - 1 && ptrLast.y <= r.bottom + 1) return true;
  }
  return false;
}

// 悬浮读数：pointermove 里按 x 反算最近的采样点，直接改 DOM。
// 为什么不用原生 title —— 那是系统级提示，鼠标停住后要等 0.7~1 秒才弹，
// 内容也只能是一句固定说明，「这一刻到底是多少」它答不了。
function attachSparkHover(plot, points, lines, key) {
  const n = points.length;
  const cursor = plot.querySelector('.spark-cursor');
  const card = plot.querySelector('.spark-hover');
  const dots = plot.querySelectorAll('.spark-dot');
  const hide = () => {
    cursor.style.opacity = 0;
    card.style.opacity = 0;
    for (const d of dots) d.style.opacity = 0;
  };

  // 按比例定位（0~1 横向 / 0~1 纵向）。重放也走这里，所以「鼠标没动，
  // 卡片就不该动」在数据刷新之后依然成立。
  const place = (xr, yr) => {
    const w = plot.clientWidth;
    const h = plot.clientHeight;
    if (n < 2 || !w) return;
    const i = Math.round(xr * (n - 1));
    const px = (i / (n - 1)) * w;
    const pt = points[i];
    cursor.style.left = px + 'px';
    cursor.style.opacity = 1;
    let html = `<span class="spark-row spark-when">${fmtClock(pt.atMs)}</span>`;
    for (let k = 0; k < dots.length; k++) {
      const l = lines[k];
      dots[k].style.left = px + 'px';
      dots[k].style.top = l.yPct(pt) + '%';
      dots[k].style.opacity = 1;
      html += `<span class="spark-row"><i class="spark-k" style="background:${l.color}"></i>` +
        `${l.label} <b>${l.fmt(l.get(pt) || 0)}</b></span>`;
    }
    card.innerHTML = html;
    card.style.left = px + 'px';
    // 横向：靠右半边时翻到竖线左侧，否则会被绘图区边缘切掉。
    // 纵向：跟着指针走并夹紧在绘图区内，固定贴顶会挡住顶部那条峰值虚线。
    const ch = card.offsetHeight || 40;
    const cy = Math.min(Math.max(yr * h, ch / 2), Math.max(ch / 2, h - ch / 2));
    card.style.top = cy + 'px';
    card.style.transform = px > w * 0.55
      ? 'translate(calc(-100% - 10px), -50%)'
      : 'translate(10px, -50%)';
    card.style.opacity = 1;
  };

  plot.addEventListener('pointermove', ev => {
    const w = plot.clientWidth;
    const h = plot.clientHeight;
    if (n < 2 || !w) return;
    const rect = plot.getBoundingClientRect();
    const xr = Math.min(1, Math.max(0, (ev.clientX - rect.left) / w));
    const yr = Math.min(1, Math.max(0, (ev.clientY - rect.top) / h));
    sparkHover = { key: key, xr: xr, yr: yr };
    place(xr, yr);
  });
  const leave = () => {
    // 这张图可能刚被重建、已经摘掉，而浏览器把 leave 派给了它 —— 指针其实还
    // 停在图上（新节点在同一位置）。位置说还在，就当这次 leave 没发生：
    // 清掉 sparkHover 会让紧接着的重建不再把牌子画回来（表现是「闪一下」）。
    if (ptrOverSpark()) return;
    sparkHover = null;
    if (plot.isConnected) hide();
  };
  plot.addEventListener('pointerleave', leave);
  plot.addEventListener('pointercancel', leave);

  // 这张图是刷新后重建的，而上一次悬停就在它上面：原样放回去。
  // 必须等一帧 —— 此刻它还没被 appendChild 进文档，clientWidth 是 0，
  // 直接 place 会算出 0 宽度然后什么也不画（踩过：卡片每次刷新都消失）。
  //
  // 但**不能只挂一次 rAF**：主线程一忙（几十个定时器、JSON 解析、基准任务）
  // 那一帧就可能被推迟到一秒之后，卡片在这段时间里就是空的 —— 表现为「鼠标
  // 不动，读数牌偶尔闪掉」。所以再挂一个 setTimeout 兜底；place 是幂等的，
  // 重复画同一个位置没有副作用。
  if (sparkHover && sparkHover.key === key) {
    const restore = () => {
      if (!plot.isConnected || !sparkHover || sparkHover.key !== key) return;
      // 指针其实已经走了，只是那次 leave 没送到我们手上（派给了旧节点）。
      // 这时再画回来就成了「牌子赖着不走」，所以先按位置复核一遍。
      if (!ptrOverSpark()) { sparkHover = null; return; }
      if (!plot.clientWidth) { requestAnimationFrame(restore); return; }
      place(sparkHover.xr, sparkHover.yr);
    };
    requestAnimationFrame(restore);
    setTimeout(restore, 60);
  }
}

// 折线图。两条归一化策略：
//   mode='zero'  —— 从 0 起，上限按峰值自适应。适合「0 本身有意义」的量（QPS/TPS、CPU 核数）。
//   mode='range' —— 取区间上下界。适合「平时几乎不动」的量（连接数、堆大小），
//                   否则一条贴顶直线，涨 20% 都看不出来。
// 波动小于 2% 判为持平，把上下界人为撑开，避免把噪声画成锯齿。
function sparkLines(points, lines, opt) {
  const H = (opt && opt.height) || 56;
  const W = 640, padT = 8, padB = 6;
  const n = points.length;
  let lo = 0, hi = 1;

  if (opt.mode === 'zero') {
    let peak = 0;
    for (const l of lines) for (const pt of points) peak = Math.max(peak, l.get(pt) || 0);
    hi = Math.max(1, Math.ceil(peak * 1.15));
  } else {
    let vlo = Infinity, vhi = 0;
    for (const pt of points) {
      const v = lines[0].get(pt) || 0;
      if (v < vlo) vlo = v;
      if (v > vhi) vhi = v;
    }
    if (!isFinite(vlo)) vlo = 0;
    if (vhi - vlo <= Math.max(1, vhi * 0.02)) {
      lo = Math.max(0, vhi - 1);
      hi = vhi + 1;
    } else {
      const pad = (vhi - vlo) * 0.15;
      lo = Math.max(0, vlo - pad);
      hi = vhi + pad;
    }
  }

  const X = i => (n === 1 ? 0 : (i / (n - 1)) * W);
  const Y = v => H - padB - Math.min(1, Math.max(0, (v - lo) / (hi - lo || 1))) * (H - padT - padB);
  const yPct = v => (Y(v) / H) * 100;
  // 悬浮层要按点算纵坐标，挂在每条线上比再传一份归一化参数省事
  for (const l of lines) l.yPct = pt => yPct(l.get(pt) || 0);

  let paths = '';
  for (const l of lines) {
    let d = '';
    for (let i = 0; i < n; i++) {
      d += (i ? 'L' : 'M') + X(i).toFixed(1) + ' ' + Y(l.get(points[i]) || 0).toFixed(1);
    }
    paths += `<path d="${d}" fill="none" stroke="${l.color}" stroke-width="${l.width || 1.3}"` +
      ` stroke-opacity="${l.opacity || 1}" stroke-linejoin="round" stroke-linecap="round"` +
      (l.dash ? ` stroke-dasharray="${l.dash}"` : '') +
      ` vector-effect="non-scaling-stroke"/>`;
  }

  const wrap = el('div', 'mon-spark');
  const plot = el('div', 'spark-plot');
  plot.innerHTML =
    `<svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" aria-hidden="true">${paths}</svg>` +
    sparkOverlay(axisTicks(lo, hi, yPct, fmtAxis), lines);
  const box = el('div', 'spark-wrap');
  box.appendChild(plot);
  box.insertAdjacentHTML('beforeend', sparkAxisX(points));
  wrap.appendChild(box);

  const legend = el('span', 'spark-tip');
  legend.innerHTML = opt.legend || '';
  // 说明挂图例上而不是整块图上：鼠标在图上时用户要的是读数，
  // 停在图例上才需要「这张图怎么看」。原生 title 慢在这里无所谓。
  if (opt.tip) legend.title = opt.tip;
  wrap.appendChild(legend);
  attachSparkHover(plot, points, lines, opt.key || 'rate');
  return wrap;
}

/* ---- 4. 资源：进程自身 + 存储 IO ---- */

// 全站唯一的字节格式化（监控、设置、探测的内存标签都用它）。
// 小数位按量级变：几百 KB 需要一位小数，几十 MB 就不需要了。
function fmtBytes(n) {
  if (!n || n < 0) return '0 B';
  if (n < 1024) return n + ' B';
  if (n < 1048576) return (n / 1024).toFixed(n < 10240 ? 1 : 0) + ' KB';
  if (n < 1073741824) return (n / 1048576).toFixed(n < 10485760 ? 1 : 0) + ' MB';
  return (n / 1073741824).toFixed(2) + ' GB';
}

// 一格大数字：主值 + 一行说明。三格并排比一列长文本好扫。
function statCell(name, value, sub, tip) {
  const box = el('div', 'proc-cell');
  if (tip) box.title = tip;
  box.appendChild(el('div', 'pc-name', name));
  box.appendChild(el('div', 'pc-value', value));
  if (sub) box.appendChild(el('div', 'pc-sub', sub));
  return box;
}

function renderProc(m) {
  const p = m.proc || {};
  const box = monEls.proc;
  box.innerHTML = '';
  if (!p.numCpu) {
    box.appendChild(el('div', 'mon-none', '这个平台没有采到进程数据。'));
    return;
  }

  const grid = el('div', 'proc-grid');
  grid.appendChild(statCell(
    'CPU',
    p.sampled ? p.cpuCore.toFixed(2) + ' 核' : '—',
    p.sampled
      ? `用户 ${p.cpuUserCore.toFixed(2)} · 内核 ${p.cpuKernelCore.toFixed(2)}`
      : '刚启动，一秒后才有值',
    p.sampled
      ? `占 ${p.numCpu} 核的 ${p.cpuPercent.toFixed(1)}%。用户态高说明在算 SQL，内核态高说明在等 IO 或系统调用`
      : ''));

  grid.appendChild(statCell(
    '内存',
    fmtBytes(p.heapObjects),
    `进程 ${fmtBytes(p.totalBytes)} · 已还 ${fmtBytes(p.released)}`,
    '主值是活对象（真正在存数据）。进程值含预留与尚未归还的部分；下次 GC 目标 ' + fmtBytes(p.gcGoal)));

  grid.appendChild(statCell(
    '协程',
    String(p.goroutines || 0),
    `GC ${p.gcCycles || 0} 次 · 暂停 p95 ${fmtNs(p.gcPauseP95Ns)}`,
    'goroutine 数持续上涨要怀疑连接泄漏；GC 暂停 p95 是「查询莫名多花几十毫秒」的常见来源'));
  box.appendChild(grid);

  const series = winSlice(p.series || []);
  if (series.length > 1) {
    box.appendChild(sparkline(series, p.numCpu));
  } else {
    box.appendChild(el('div', 'mon-none', '曲线需要至少两个采样点。'));
  }
}

// CPU + 内存曲线。两条线各自归一化，绝不共用一个纵轴：
// 「几核」和「几 MB」量级差好几个数量级，共轴的话内存会把 CPU 压成一条贴底直线。
// CPU 轴从 0 起（0 核是有意义的），按峰值自适应（下限 0.5 核）：固定用核数当上限的话，
// 48 核机器上 0.1 核的曲线会完全贴底，什么形状都看不出；上限写在提示文字里，尺度不丢。
// 内存轴取「这段区间的上下界」而不是从 0 起：堆基本是平的，从 0 起就只有一条贴顶的线，
// 泄漏那种缓慢爬升反而看不出来。
function sparkline(points, maxCore) {
  const W = 640, H = 76, padT = 8, padB = 6;
  let peak = 0, memLo = Infinity, memHi = 0;
  for (const pt of points) {
    peak = Math.max(peak, pt.cpuCore || 0);
    const h = pt.heapBytes || 0;
    memLo = Math.min(memLo, h);
    memHi = Math.max(memHi, h);
  }
  if (!isFinite(memLo)) memLo = 0;
  const max = Math.max(0.5, Math.ceil(peak * 1.15 * 10) / 10);
  // 波动小于 2% 就当平的：不然噪声被放大成锯齿，看着像内存过山车
  const flat = memHi - memLo < Math.max(memHi * 0.02, 64 * 1024);
  const memSpan = flat ? 0 : (memHi - memLo);
  const n = points.length;
  const x = i => (n === 1 ? 0 : (i / (n - 1)) * W);
  const inner = H - padT - padB;
  const y = v => H - padB - Math.min(1, Math.max(0, v / max)) * inner;
  const yMem = v => flat || !memSpan
    ? padT + inner / 2
    : H - padB - ((v - memLo) / memSpan) * inner;

  let dCpu = '', dMem = '';
  for (let i = 0; i < n; i++) {
    dCpu += (i ? 'L' : 'M') + x(i).toFixed(1) + ' ' + y(points[i].cpuCore || 0).toFixed(1);
    dMem += (i ? 'L' : 'M') + x(i).toFixed(1) + ' ' + yMem(points[i].heapBytes || 0).toFixed(1);
  }
  const last = points[n - 1] || {};
  const cpuNow = last.cpuCore || 0;
  const memNow = last.heapBytes || 0;

  // 沟槽里只画 CPU 轴：两条线各自归一化，一个刻度管不了两条 ——
  // 内存轴的范围写在下面图例里，悬浮读数才是两条线的真值。
  const yPctCpu = v => (y(v) / H) * 100;
  const lines = [
    {
      get: pt => pt.heapBytes, color: 'var(--ok)', label: '内存', fmt: fmtBytes,
      yPct: pt => (yMem(pt.heapBytes || 0) / H) * 100,
    },
    {
      get: pt => pt.cpuCore, color: 'var(--accent)', label: 'CPU',
      fmt: v => v.toFixed(2) + ' 核', yPct: pt => yPctCpu(pt.cpuCore || 0),
    },
  ];

  const wrap = el('div', 'proc-spark');
  const plot = el('div', 'spark-plot');
  plot.innerHTML =
    `<svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" aria-hidden="true">` +
    `<line x1="0" y1="${y(max).toFixed(1)}" x2="${W}" y2="${y(max).toFixed(1)}" ` +
    `stroke="var(--border-soft)" stroke-width="0.5" stroke-dasharray="3 3"/>` +
    `<path d="${dMem}" fill="none" stroke="var(--ok)" stroke-opacity="0.7" stroke-width="1" ` +
    `stroke-linejoin="round" stroke-dasharray="${flat ? '2 3' : '0'}" ` +
    `vector-effect="non-scaling-stroke"/>` +
    `<path d="${dCpu}" fill="none" stroke="var(--accent)" stroke-width="1.4" ` +
    `stroke-linejoin="round" stroke-linecap="round" vector-effect="non-scaling-stroke"/>` +
    `</svg>` +
    sparkOverlay(axisTicks(0, max, yPctCpu, fmtAxis), lines);
  const box = el('div', 'spark-wrap');
  box.appendChild(plot);
  box.insertAdjacentHTML('beforeend', sparkAxisX(points));
  wrap.appendChild(box);

  const legend = el('span', 'spark-tip');
  legend.innerHTML =
    `<span class="spark-row"><i class="spark-k cpu"></i>CPU 峰值 ${peak.toFixed(2)} · 现在 ${cpuNow.toFixed(2)} 核` +
    `（纵轴 0~${max}）</span>` +
    `<span class="spark-row"><i class="spark-k mem"></i>内存 峰值 ${fmtBytes(memHi)} · 现在 ${fmtBytes(memNow)}` +
    (flat ? '（波动小于 2%，按持平画）' : `（纵轴 ${fmtBytes(memLo)}~${fmtBytes(memHi)}）`) +
    `</span>`;
  legend.title = `最近 ${n} 个秒级采样点（约 ${n} 秒）。CPU 纵轴 0~${max} 核；`
    + `内存纵轴 ${flat ? '持平' : fmtBytes(memLo) + '~' + fmtBytes(memHi)}。`
    + '两条线各自归一化，只比形状不比高低。';
  wrap.appendChild(legend);
  attachSparkHover(plot, points, lines, 'proc');
  return wrap;
}

const CP_REASON_TEXT = {
  commits: '提交次数攒够',
  seconds: '定时到点',
  walMB: 'WAL 达阈值',
  manual: '手动 CHECKPOINT',
  flush: '手动落盘 / 退出前',
  ddl: 'DDL 强制',
};

// 一行「标签 + 值 + 说明」：存储卡与概览里的存储摘要共用，
// 两处口径必须一样，抄一份迟早会走偏。
function ioRow(name, main, sub, tip, cls) {
  const r = el('div', 'io-row' + (cls ? ' ' + cls : ''));
  if (tip) r.title = tip;
  r.appendChild(el('span', 'io-k', name));
  r.appendChild(el('span', 'io-v', main));
  if (sub) r.appendChild(el('span', 'io-sub', sub));
  return r;
}

function renderIO(m) {
  const io = m.io || {};
  const f = io.fsync || {};
  const cp = io.checkpoint || {};
  const rt = io.rates || {};
  const box = monEls.io;
  box.innerHTML = '';
  const row = ioRow;

  // p95 超过 10ms 就算值得注意：这已经超过一次内存读的三个数量级
  const fsyncHot = (f.p95Ns || 0) >= 10e6;
  box.appendChild(row('fsync',
    f.runs ? `${fmtNs(f.p50Ns)} / ${fmtNs(f.p95Ns)} / ${fmtNs(f.maxNs)}` : '—',
    f.runs
      ? `p50 / p95 / max · ${rt.fsyncPerSec || 0} 次/s 服务 ${rt.commitsPerSec || 0} 提交/s（5 秒均值）`
      : '还没有写过盘',
    'fsync 延迟就是提交的实际等待。组提交让 fsync 次数少于提交次数，两个数一比就是合并效果',
    fsyncHot ? 'bad' : ''));

  box.appendChild(row('WAL',
    fmtBytes(f.liveBytes),
    `累计写 ${fmtBytes(f.bytes)} · ${fmtBytes(rt.walBytesPerSec || 0)}/s`,
    'WAL 涨到策略阈值会触发一次快照（默认 64 MB）'));

  // 用 lastReason 判断「有没有真正写过」：lastNs=0 表示启动时空库那一轮，
  // 它一张表都没写，不该显示成「0.00ms」。
  box.appendChild(row('快照',
    cp.lastReason ? `${fmtNs(cp.lastNs)} · ${fmtBytes(cp.lastBytes)}` : '—',
    cp.lastReason
      ? `原因 ${CP_REASON_TEXT[cp.lastReason] || cp.lastReason} · 累计 ${cp.runs} 次 · p95 ${fmtNs(cp.p95Ns)}`
      : '还没写过快照',
    '快照是整表重写，占磁盘带宽；fsync 突然变慢常常正好撞上它在写',
    (cp.lastNs || 0) >= 200e6 ? 'warn' : ''));

  // 缓冲池：页存储之后「内存够不够」全看这一行。
  // 命中率 = 页就在池里，不用读盘；超预算 > 0 说明预算已经不够用了。
  const pool = io.pool || {};
  const poolLook = (pool.hits || 0) + (pool.misses || 0);
  const hitRate = poolLook > 0 ? (pool.hits / poolLook) * 100 : 0;
  const poolSub = poolLook > 0
    ? `脏页 ${pool.dirty || 0} · 淘汰 ${pool.evicts || 0} · 预取 ${pool.prefetched || 0}` +
      (pool.overflow ? ` · 超预算 ${pool.overflow}` : '')
    : '还没有页被读过';
  box.appendChild(row('缓冲池',
    poolLook > 0
      ? `${hitRate.toFixed(1)}% · ${pool.resident || 0}/${pool.budget || 0} 页`
      : '—',
    poolSub,
    '命中率高 = 页都在内存里，不用读盘。命中率低说明预算太小或访问太随机；出现「超预算」就该把缓冲池页数调大',
    poolLook > 0 && hitRate < 80 ? 'warn' : ''));

  // 页密度：页里真放着行数据的比例 —— 掉下来基本就是「删了不少、还没 VACUUM」。
  const sp = io.space || {};
  const tableList = io.tables || [];
  const fillOk = (sp.fillPages || 0) > 0;
  const sparse = tableList
    .filter(t => t.fillKnown && (t.pages || 0) >= 8)
    .sort((a, b) => (a.fill || 0) - (b.fill || 0))[0];
  const sparseLow = !!sparse && (sparse.fill || 0) < 0.6;
  box.appendChild(row('页密度',
    fillOk ? `${((sp.fill || 0) * 100).toFixed(0)}% · ${sp.pages} 页` : '—',
    !fillOk
      ? ((sp.pages || 0) > 0
        ? '表都还小（不足 8 页），小表的最后一页天然不满，统计了反而误导'
        : '还没有表落过盘')
      : (sparseLow
        ? `最稀疏：${sparse.name} ${((sparse.fill || 0) * 100).toFixed(0)}%` +
          `（${Math.round(sparse.rows / Math.max(1, sparse.pages))} 行/页）`
        : '各表都还算紧凑'),
    '页密度 = 1 - 页里空闲字节 / 页容量。掉下来通常是删了很多行还没整理：'
      + 'VACUUM 收页内的洞，VACUUM FULL 才能真的把页数降下来（整份重写，期间占着表锁）。'
      + '注意「洞」不算空闲，所以刚删完还没 VACUUM 时这个数不会降，要配合「行/页」看',
    fillOk && (sp.fill || 0) < 0.5 ? 'warn' : ''));

  // 索引：不进缓冲池，大小只能靠 stat；「重建次数」是一个本该为 0 的数。
  const ix = io.index || {};
  const ixRebuilt = (ix.rebuilds || 0) > 0;
  box.appendChild(row('索引',
    ix.indexes ? `${ix.indexes} 个 · ${fmtBytes(ix.bytes || 0)}` : '还没有索引',
    ix.indexes
      ? `${ix.pages || 0} 页` + (ixRebuilt ? ` · 重建 ${ix.rebuilds} 次（索引与表不同步）` : ' · 重建 0 次')
      : '建一个索引后这里会显示它的磁盘占用',
    '索引不写 WAL，靠 meta.json 里的代次和堆对齐：正常重启代次相等、叶子链校验通过，重建 0 次；'
      + '涨了说明索引文件过期或被判定损坏，那次启动白重建了一整棵树',
    ixRebuilt ? 'warn' : ''));

  const tables = tableList;
  const top = tables.slice(0, 3).map(t => `${t.name} ${fmtBytes(t.bytes)}`).join(' · ');
  // 标签写「数据页」而不是「数据」：同一页下面的「空间」卡里合计是 2.7 MB，
  // 这里是 1.7 MB，差的正是索引那 1.0 MB。两个都叫「数据」时，第一眼会以为
  // 其中一个算错了 —— 其实一个只数 .dat，一个含索引。
  box.appendChild(row('数据页',
    `${tables.length} 表 / ${fmtBytes(io.totalBytes)}`,
    (top || '还没有表')
      + (sp.lobBytes ? ` · 大字段 ${fmtBytes(sp.lobBytes)}` : '')
      // 向量必须单独报：它不写进 .dat，不加这一句「总占用」会漏掉整块，
      // 一张纯向量表在 top 里还会显示成 0 B。
      + (sp.vecBytes ? ` · 向量 ${fmtBytes(sp.vecBytes)}` : ''),
    '各表数据页文件（tables/tXXXXXX.dat）的大小，不含索引 —— 索引在上一行单独算。'
    + '行内超过 2KB 的文本另存进 .lob、'
    + '向量列另存进 .vec，这两块都不在 .dat 里，单独列出来'));
}

// 概览页的存储摘要：一行三个数（fsync / 缓冲池 / 页密度）。
// 完整的那张卡在「存储」页；这里放摘要，是因为「提交变慢」是最高频的排障入口，
// 不该让人先切页才能看到 fsync。做成一行而不是三行，是为了让概览一屏放得下 ——
// 摘要要滚一下才能看见就白放了。
function renderIOSummary(m) {
  const box = monEls.ioSum;
  if (!box) return;
  const io = m.io || {};
  const f = io.fsync || {};
  const pool = io.pool || {};
  const sp = io.space || {};
  const rt = io.rates || {};
  box.innerHTML = '';

  const item = (label, value, sub, tip, cls) => {
    const it = el('span', 'sum-item' + (cls ? ' ' + cls : ''));
    it.title = tip;
    it.appendChild(el('span', 'sum-k', label));
    it.appendChild(el('b', 'sum-v', value));
    if (sub) it.appendChild(el('span', 'sum-sub', sub));
    return it;
  };

  box.appendChild(item('fsync',
    f.runs ? fmtNs(f.p95Ns) : '—',
    f.runs ? `p95 · ${rt.fsyncPerSec || 0} 次/s` : '还没写过盘',
    'fsync 延迟就是提交的实际等待；WAL / 快照 / 缓冲池的完整数字在「存储」页',
    (f.p95Ns || 0) >= 10e6 ? 'bad' : ''));

  const look = (pool.hits || 0) + (pool.misses || 0);
  box.appendChild(item('缓冲池',
    look > 0 ? `${((pool.hits / look) * 100).toFixed(1)}%` : '—',
    look > 0 ? `${pool.resident || 0}/${pool.budget || 0} 页` : '还没读过页',
    '命中率高 = 页都在内存里；出现「超预算」说明 bufferPoolPages 该调大了',
    look > 0 && pool.hits / look < 0.8 ? 'warn' : ''));

  const fillOk = (sp.fillPages || 0) > 0;
  box.appendChild(item('页密度',
    fillOk ? `${((sp.fill || 0) * 100).toFixed(0)}%` : '—',
    fillOk ? `${sp.pages || 0} 页` : '表都还小',
    '页密度 = 1 - 页里可复用空闲 / 页容量；掉下来通常是删了很多行还没整理',
    fillOk && (sp.fill || 0) < 0.5 ? 'warn' : ''));
}

/* ---- 4. 锁明细 ---- */

function renderLocks(m) {
  const rows = m.locks || [];
  const body = monEls.lockBody;
  const panel = document.getElementById('monTabLock');
  body.innerHTML = '';

  const pg = monPageRows('lock', rows);
  renderPager('lock', pg.pages, pg.total);

  if (!rows.length) {
    setPanelEmpty(panel, monEls.lockOk, true,
      '当前没有表锁，所有会话都空闲（有事务或等锁时会自动展开）');
    updateDiagSub();
    return;
  }
  setPanelEmpty(panel, monEls.lockOk, false);
  updateDiagSub();

  pg.slice.forEach((r, i) => {
    const key = r.table + '|' + r.session;
    const tr = el('tr', 'mon-lock-row');
    if (monExpanded[key]) tr.classList.add('open');

    // 表名 + 锁类型
    const tdTable = el('td', 'c-table');
    tdTable.appendChild(el('span', 'mon-table', r.table));
    tr.appendChild(tdTable);

    const tdMode = el('td', 'c-mode');
    tdMode.appendChild(el('span', 'lk ' + (r.mode === 'S' ? 'lk-s' : 'lk-x'), r.mode));
    tr.appendChild(tdMode);

    const tdSess = el('td', 'c-sess mono');
    tdSess.textContent = sessionShort(r.session);
    tdSess.title = r.session;
    tr.appendChild(tdSess);

    // 已持有时长：核心指标，久了变黄/红，一眼扫出来
    const tdHeld = el('td', 'c-held mono');
    const heldCls = r.heldMs >= 30000 ? 'held bad' : (r.heldMs >= 5000 ? 'held warn' : 'held');
    tdHeld.appendChild(el('span', heldCls, fmtMs(r.heldMs)));
    tr.appendChild(tdHeld);

    const tdState = el('td', 'c-state');
    const running = r.txState === 'running';
    tdState.appendChild(el('span', 'tx-state ' + (running ? 'st-run' : 'st-idle'),
      running ? '执行中' : (r.txState ? '空闲' : '—')));
    tr.appendChild(tdState);

    const tdSql = el('td', 'c-sql mono');
    const preview = (r.lastSql || '').slice(0, 70);
    tdSql.textContent = preview || '—';
    tdSql.title = r.lastSql || '';
    tr.appendChild(tdSql);

    const tdWait = el('td', 'c-wait');
    if ((r.waiters || []).length) {
      for (const w of r.waiters) {
        const chip = el('button', 'wait-chip', `${sessionShort(w.session)}(${w.mode}, 等${fmtMs(w.waitedMs)})`);
        chip.type = 'button';
        chip.title = `会话 ${w.session} 在等 ${r.table} 的锁`;
        chip.addEventListener('click', ev => {
          ev.stopPropagation();
          const other = body.querySelector(`tr[data-sess="${w.session}"]`);
          if (other) {
            other.classList.add('flash');
            other.scrollIntoView({ block: 'center' });
            setTimeout(() => other.classList.remove('flash'), 1200);
          } else {
            toast(`会话 ${sessionShort(w.session)} 只在等锁，没有持有任何锁`);
          }
        });
        tdWait.appendChild(chip);
      }
    } else {
      tdWait.appendChild(el('span', 'muted', '—'));
    }
    tr.appendChild(tdWait);

    const tdAct = el('td', 'c-act');
    const bKill = el('button', 'btn btn-sm btn-warn', 'Kill');
    bKill.type = 'button';
    bKill.title = r.txState === 'running'
      ? '正在执行，无法立刻打断：标记取消，语句结束后自动回滚'
      : '立刻回滚这个事务并释放锁';
    bKill.addEventListener('click', ev => { ev.stopPropagation(); killSession(r.session, r); });
    tdAct.appendChild(bKill);

    const bExp = el('button', 'btn btn-sm btn-ghost', 'EXPLAIN');
    bExp.type = 'button';
    bExp.title = '把这条 SQL 放进编辑器并查看执行计划';
    bExp.addEventListener('click', ev => { ev.stopPropagation(); explainSQL(r.lastSql); });
    tdAct.appendChild(bExp);
    tr.appendChild(tdAct);

    tr.dataset.sess = r.session;
    tr.addEventListener('click', () => {
      monExpanded[key] = !monExpanded[key];
      renderMonitor(monData);
    });
    body.appendChild(tr);

    if (monExpanded[key]) {
      const det = el('tr', 'mon-detail-row');
      const td = el('td');
      td.colSpan = 8;
      const box = el('div', 'mon-detail');
      const act = (m.activities || []).find(a => a.session === r.session) || {};
      const line = (k, v) => {
        const p = el('span', 'd-item');
        p.appendChild(el('span', 'd-k', k));
        p.appendChild(el('span', 'd-v', v));
        box.appendChild(p);
      };
      line('会话', r.session);
      line('事务已持续', fmtMs(act.txAgeMs));
      line('空闲时长', fmtMs(act.txIdleMs) + '（距最后一条 SQL）');
      line('已执行语句', act.txStmts === undefined ? '—' : String(act.txStmts));
      line('涉及表', (act.tables || []).join(', ') || '—');
      const sqlBox = el('div', 'd-sql mono', r.lastSql || '—');
      box.appendChild(sqlBox);
      td.appendChild(box);
      det.appendChild(td);
      body.appendChild(det);
    }
  });
}

async function killSession(id, row) {
  const running = row && row.txState === 'running';
  const msg = running
    ? `会话 ${sessionShort(id)} 正在执行语句，引擎无法中途打断。\n会标记取消，等这条语句跑完后自动回滚事务。继续？`
    : `回滚会话 ${sessionShort(id)} 的事务并释放它持有的锁？未提交的改动会丢掉。`;
  if (!confirm(msg)) return;
  try {
    const r = await api('/api/monitor/kill', { session: id });
    if (r && r.error) {
      toast(r.error, true);
      return;
    }
    toast(running ? '已标记取消，语句结束后回滚' : '已回滚并释放锁');
    pollMonitor();
  } catch (e) {
    toast('Kill 失败：' + e.message, true);
  }
}

function explainSQL(sqlText) {
  if (!sqlText) {
    toast('这个会话没有可用的 SQL', true);
    return;
  }
  editor.value = sqlText;
  toggleMonitor(false);
  run('explain');
}

/* ---- 5. 慢SQL / 慢事务 ---- */

// 行数文案：百万以内给精确值（带千分位）—— 「2万」会把 19980 和 20001 抹平，
// 而判断「扫了多少」差一点就差很多。百万以上才换单位。
function fmtCount(n) {
  if (n === undefined || n === null) return '—';
  n = Number(n);
  if (!isFinite(n)) return '—';
  if (n < 1e6) return n.toLocaleString('en-US');
  if (n < 1e8) return (n / 1e4).toFixed(1).replace(/\.0$/, '') + '万';
  return (n / 1e8).toFixed(1).replace(/\.0$/, '') + '亿';
}

// 一行一个样本。表格只放「扫一眼够用」的四列，其余全在详情里。
function renderSlowSQL(m) {
  const box = monEls.slowSql;
  const panel = document.getElementById('monTabSql');
  box.innerHTML = '';
  const rows = monStmtRows(m);

  const pg = monPageRows('sql', rows);
  renderPager('sql', pg.pages, pg.total);

  if (!rows.length) {
    setPanelEmpty(panel, monEls.sqlOk, true, '还没有执行记录（跑几条 SQL 就会出现）');
    updateDiagSub();
    return;
  }
  setPanelEmpty(panel, monEls.sqlOk, false);
  updateDiagSub();
  pg.slice.forEach(r => {
    const tr = el('tr');
    if (r.running) tr.classList.add('running');
    tr.title = r.running ? '正在执行，还没结束' : '点击查看这组语句的执行明细';
    tr.appendChild(el('td', 'c-num', r.running ? '执行中' : fmtCount(r.n)));
    tr.appendChild(el('td', 'c-num', fmtNs(r.totalNs)));
    tr.appendChild(el('td', 'c-num', r.running ? '—' : fmtNs(r.avgNs)));
    tr.appendChild(el('td', 'c-num', fmtNs(r.maxNs)));
    tr.appendChild(el('td', 'c-sql', r.sql || '—'));
    // 正在执行的那条不属于任何结构，点开也没有明细可看
    if (!r.running) tr.addEventListener('click', () => openSlowDetail('sql', r));
    box.appendChild(tr);
  });
}

function renderSlowTx(m) {
  const box = monEls.slowTx;
  const panel = document.getElementById('monTabTx');
  box.innerHTML = '';
  const rows = monTxRows(m);

  const pg = monPageRows('tx', rows);
  renderPager('tx', pg.pages, pg.total);

  if (!rows.length) {
    setPanelEmpty(panel, monEls.txOk, true, '还没有结束的事务（BEGIN … COMMIT 之后记一条）');
    updateDiagSub();
    return;
  }
  setPanelEmpty(panel, monEls.txOk, false);
  updateDiagSub();
  pg.slice.forEach(r => {
    const tr = el('tr');
    tr.title = '点击查看这类事务的明细';
    tr.appendChild(el('td', 'c-num', fmtCount(r.n)));
    tr.appendChild(el('td', 'c-num', fmtMs(r.totalMs)));
    tr.appendChild(el('td', 'c-num', fmtMs(r.avgMs)));
    tr.appendChild(el('td', 'c-num', fmtMs(r.maxMs)));
    const label = (r.write ? '写 · ' : '读 · ') + ((r.tables || []).join(', ') || '(无表)');
    tr.appendChild(el('td', 'c-sql', label));
    tr.addEventListener('click', () => openSlowDetail('tx', r));
    box.appendChild(tr);
  });
}

/* ---- 5. 空间：四块占比 + 逐表明细（点一行下钻到页级构成） ----
   后端两档代价差一个量级：
   - GET /api/space          只 stat 文件 + 读 meta，毫秒级；
   - GET /api/space?table=x  逐页扫（8KB×页数），点开某张表才算。
   所以这里不跟轮询，只在切到本 Tab / 点「重新扫描」时取。 */
let spaceData = null;   // { space, tables }
let spaceOpenName = ''; // 当前展开的表名（点击同一行=收起）

async function loadSpace() {
  try {
    spaceData = await api('/api/space');
  } catch (e) {
    spaceData = { space: {}, tables: [] };
    if (monEls.spaceLegend) monEls.spaceLegend.textContent = '扫描失败：' + e.message;
    return;
  }
  renderSpace();
  updateDiagSub();
  // 空间地图的数据源就是这个接口：树图的面积、按文件的块数全靠它，扫完要重铺
  if (monPageTab === 'map') renderMap();
}

// 时间戳 → 「多久以前」。注意和文件后面的 fmtAgo(时长) 不是一回事：
// 那个收的是「差了多久（ms）」，这个收的是「某个时刻（Unix ms）」。同名会被后来的盖掉
// —— 踩过一次：刚 VACUUM 过的表显示「498171 小时前」。
function fmtSince(ts) {
  if (!ts) return '从未';
  const d = Date.now() - ts;
  if (d < 90e3) return '刚刚';
  if (d < 3600e3) return `${Math.round(d / 60e3)} 分钟前`;
  if (d < 86400e3) return `${Math.round(d / 3600e3)} 小时前`;
  if (d < 30 * 86400e3) return `${Math.round(d / 86400e3)} 天前`;
  return `${Math.round(d / (30 * 86400e3))} 个月前`;
}

function spaceLegendItem(cls, label, bytes, total) {
  const item = el('span', 'space-item');
  item.appendChild(el('span', 'space-dot s-' + cls));
  item.appendChild(el('span', null, label));
  const b = el('b', null, fmtBytes(bytes));
  item.appendChild(b);
  if (total > 0) item.appendChild(el('span', null, `${((bytes / total) * 100).toFixed(0)}%`));
  return item;
}

function renderSpace() {
  if (!spaceData || !monEls.spaceBody) return;
  const sp = spaceData.space || {};
  const tables = spaceData.tables || [];
  const total = (sp.dataBytes || 0) + (sp.indexBytes || 0) + (sp.lobBytes || 0)
    + (sp.vecBytes || 0) + (sp.walBytes || 0);

  // 占比条：五块按字节比例分宽度；总和为 0 时留一条空槽。
  // 顺序是「索引 → 数据 → 大字段 → 向量 → WAL」：这个库里索引经常比数据还大
  // （主键 + 每张二级索引各一份），先看索引才容易发现「六成空间是索引」这种事。
  // 向量单列一格：它不进堆页，也不算页池预算，混进「数据」里会让两边的账都对不上。
  monEls.spaceBar.innerHTML = '';
  monEls.spaceLegend.innerHTML = '';
  const parts = [
    ['index', '索引', sp.indexBytes || 0],
    ['data', '数据页', sp.dataBytes || 0],
    ['lob', '大字段', sp.lobBytes || 0],
    ['vec', '向量', sp.vecBytes || 0],
    ['wal', 'WAL', sp.walBytes || 0],
  ];
  for (const [cls, label, bytes] of parts) {
    const seg = el('div', 'space-seg s-' + cls);
    seg.style.flex = total > 0 ? String(bytes) : '0';
    seg.title = `${label} ${fmtBytes(bytes)}` + (total > 0 ? ` · ${((bytes / total) * 100).toFixed(1)}%` : '');
    monEls.spaceBar.appendChild(seg);
    monEls.spaceLegend.appendChild(spaceLegendItem(cls, label, bytes, total));
  }

  monEls.spaceBody.innerHTML = '';
  const empty = tables.length === 0;
  monEls.spaceOk.classList.toggle('hidden', !empty);
  if (empty) {
    monEls.spaceOk.textContent = '还没有表';
    return;
  }
  for (const t of tables) {
    const tr = el('tr');
    if (t.name === spaceOpenName) tr.classList.add('on');
    tr.title = '点击逐页统计这张表的「已用 / 空闲 / 洞」';
    tr.appendChild(el('td', 'c-table', t.name));
    // 列顺序和卡片顶部的占比条保持一致：索引在前、数据在后
    tr.appendChild(el('td', 'c-num', fmtBytes(t.indexBytes || 0)));
    tr.appendChild(el('td', 'c-num', fmtBytes(t.bytes || 0)));
    tr.appendChild(el('td', 'c-num', fmtBytes(t.lobBytes || 0)));
    // 向量列要带列数提示：一个 128 维的向量列和 4 个 4 维的，字节数可能一样，
    // 但「这张表到底靠什么占地方」是两回事。
    const vecCell = el('td', 'c-num', fmtBytes(t.vecBytes || 0));
    if (t.vecBytes > 0) {
      vecCell.title = `${t.vecCols || 1} 个向量列文件（t<表ID>.c<列>.vec）`
        + '\n向量不进堆页、不占页池预算，也不在这张表的「数据」里';
    }
    tr.appendChild(vecCell);
    tr.appendChild(el('td', 'c-num', fmtCount(t.rows || 0)));
    tr.appendChild(el('td', 'c-num', String(t.pages || 0)));
    // 太小的表（<8 页）不显示密度：最后一页天然不满，1 页的表永远是 4% 这种数，
    // 只会误导。和全库那个百分比的阈值保持一致。
    const fillText = t.fillKnown && (t.pages || 0) >= 8
      ? `${((t.fill || 0) * 100).toFixed(0)}%` : '—';
    tr.appendChild(el('td', 'c-num', fillText));
    // 密度只说「现在多空」；配上「多久没整理」才是可执行的信息
    const vacCell = el('td', 'c-num', fmtSince(t.vacuumAt));
    vacCell.title = `上次整理：${fmtSince(t.vacuumAt)}`
      + `\n上次整份重写：${fmtSince(t.rewriteAt)}（VACUUM FULL 才更新）`
      + '\n整理 = VACUUM 或 VACUUM FULL；前者只收页内的洞，后者才降页数';
    tr.appendChild(vacCell);
    tr.addEventListener('click', () => toggleSpaceDetail(t.name));
    monEls.spaceBody.appendChild(tr);
  }
  if (monEls.spaceSub) {
    monEls.spaceSub.textContent = `${tables.length} 张表 · 合计 ${fmtBytes(total)} · 点表名逐页看构成`;
  }
}

async function toggleSpaceDetail(name) {
  const box = monEls.spaceDetail;
  if (!box) return;
  if (spaceOpenName === name) { // 再点一次收起
    spaceOpenName = '';
    box.classList.add('hidden');
    box.innerHTML = '';
    renderSpace();
    return;
  }
  spaceOpenName = name;
  renderSpace();
  box.classList.remove('hidden');
  box.innerHTML = '';
  box.appendChild(el('div', 'space-note', '正在逐页统计…'));
  try {
    const d = await api('/api/space?table=' + encodeURIComponent(name));
    if (spaceOpenName !== name) return; // 期间又点了别的表
    renderSpaceDetail(d);
  } catch (e) {
    box.innerHTML = '';
    box.appendChild(el('div', 'space-note', '统计失败：' + e.message));
  }
}

// 页级构成：把 页数×8KB 拆成 已用 / 空闲 / 洞。三者回收手段不同，所以分开画。
function renderSpaceDetail(d) {
  const box = monEls.spaceDetail;
  if (!box) return;
  box.innerHTML = '';
  const cap = d.capacity || 0;
  const used = d.liveBytes || 0;
  const free = d.freeBytes || 0;
  const hole = d.holeBytes || 0;
  const mine = Math.max(1, used + free + hole); // 剩余的是页头+槽位目录

  const head = el('div', 'space-dhead');
  head.appendChild(el('span', 'space-dname', d.table));
  head.appendChild(el('span', 'space-dmeta',
    `${d.pages} 页 · 容量 ${fmtBytes(cap)} · ${fmtCount(d.liveRows)} 行`
    + (d.deadSlots ? ` · ${fmtCount(d.deadSlots)} 个空槽` : '')));
  box.appendChild(head);

  const bar = el('div', 'space-dbar');
  for (const [cls, bytes] of [['used', used], ['free', free], ['hole', hole]]) {
    const seg = el('div', 'space-dseg s-' + cls);
    seg.style.flex = String(Math.max(0, bytes));
    bar.appendChild(seg);
  }
  box.appendChild(bar);

  const legend = el('div', 'space-legend');
  legend.appendChild(spaceLegendItem('used', '已用', used, mine));
  legend.appendChild(spaceLegendItem('free', '空闲', free, mine));
  legend.appendChild(spaceLegendItem('hole', '洞', hole, mine));
  box.appendChild(legend);

  const note = el('div', 'space-note');
  if (hole > 0) {
    // 表名来自库里的对象，一律 textContent，不拼 HTML
    note.textContent = '「洞」是被删掉的行留下的字节：插入用不上它，只有 VACUUM 能把它变成空闲。'
      + `跑一次 VACUUM ${d.table} 就能收回；页数要降下来还得 VACUUM FULL（整份重写，期间占表锁）。`;
  } else if (free > 0) {
    note.textContent = '没有洞：空闲字节是整理过的，插入可以直接复用。'
      + '要让页数真的降下来（扫描少读页）才需要 VACUUM FULL。';
  } else {
    note.textContent = '这一页数据很满，没什么可回收的。';
  }
  box.appendChild(note);

  // 这一块只给「有几个洞、多少空闲」；要看洞长在哪一页，去空间地图
  const go = el('button', 'space-rescan', '在空间地图里看这些页 ›');
  go.type = 'button';
  go.style.marginTop = '8px';
  go.addEventListener('click', ev => { ev.stopPropagation(); gotoMap(d.table); });
  box.appendChild(go);
}

if (document.getElementById('spaceRescan')) {
  document.getElementById('spaceRescan').addEventListener('click', () => {
    spaceOpenName = '';
    if (monEls.spaceDetail) {
      monEls.spaceDetail.classList.add('hidden');
      monEls.spaceDetail.innerHTML = '';
    }
    loadSpace();
  });
}

/* ---- 5.2 空间地图：库视图（矩形树图）→ 表视图（页网格）→ 页/行 ----
   一个 Tab 两级画布，右边永远是「当前选中对象的详情」：
   - 库视图：面积正比于字节的矩形树图，一格一个对象，点一格进表；
   - 表视图：一格一页，铺满画布（20 万行的表 1450 页能一屏看完，卡片里铺不下）；
   - 右栏：L1 是表详情 + 索引清单，L2 是页头 / 槽位 / 结构 / 文本 / 十六进制 / 关联。
   后端只读文件、不进缓冲池，所以随便点都不会影响数据库；代价是看到的是磁盘上的样子。 */
const MAP_RAIL_DEFAULT = 460;
const MAP_RAIL_MIN = 360;
const MAP_RAIL_MAX = 760;
const MAP_MAX_CELLS = 20;        // 树图最多铺多少块，多出来的合并成「其它」
let treeCells = [];              // 树图当前复用的 DOM（缩放只摆位置，不重建）
let treeKey = '';                // 树图结构签名：块构成没变就不重建
let mapLevel = 'db';             // db | table
let mapGroup = 'table';          // 树图分组：table（一张表一块）| file（数据 / 每棵索引 / 大字段）
let mapSelTable = '';            // L1 选中的表（右栏详情 + 面包屑）
let mapRailW = Number(localStorage.getItem('godb.mapRailW')) || MAP_RAIL_DEFAULT;
let mapZoom = 1;                  // 视图缩放：1 = 铺满画布；只放大「当前这块区域」，不换页
const MAP_ZOOM_MAX = 20;
let tvPan = { x: 0, y: 0 };       // 树图的平移量（屏幕像素，恒为负或 0）
let pmMap = null;                // 当前文件的页地图快照
let pmSel = { table: '', kind: 'data', index: '' };
// pmWin：要哪一段。{0,0} = 自适应（小表逐页 / 大表按块）；limit>0 = 已钻进某一块。
let pmWin = { from: 0, limit: 0 };
// 块视图里有几块建议 VACUUM、能收多少 —— 底部那句话和按钮显隐都读它。
let pmVacStat = { count: 0, bytes: 0 };
// 调试用：?pmblock=N 强制按块返回（每格 N 页）。用来在小表上验证「块 → 页」下钻，
// 不必真的造一张二十万页的表；正常打开时是 0，不生效。
const PM_BLOCK_OVERRIDE = (() => {
  const n = Number(new URLSearchParams(location.search).get('pmblock'));
  return Number.isFinite(n) && n > 1 ? Math.floor(n) : 0;
})();
let pmOpen = -1;                 // 当前打开的页号
let pmDetail = null;             // 当前页的详情（重渲染用）
let pmLink = null;               // 「索引项 → 堆页 → 大字段」定位结果
let pmTab = 'struct';            // struct | text | hex
const pmCache = new Map();       // 页地图按「表|类型|索引」缓存：切回来不重读（1450 页 ≈ 11 MB）

/* ---- 5.2.1 矩形树图（squarified treemap） ---- */

// squarify 把一组 {value} 铺进矩形，尽量让每块接近正方形 ——
// 直接按比例切长条（slice-and-dice）会切出一堆细缝，名字根本放不下。
function squarify(items, x, y, w, h) {
  const out = [];
  const total = items.reduce((a, b) => a + b.value, 0);
  if (!total || w <= 0 || h <= 0) return out;
  const scale = (w * h) / total;
  let rest = items.map(it => Object.assign({}, it, { area: it.value * scale }));
  let rx = x, ry = y, rw = w, rh = h;

  const worst = (row, short) => {
    const s = row.reduce((a, b) => a + b.area, 0);
    let mx = 0, mn = Infinity;
    for (const it of row) {
      if (it.area > mx) mx = it.area;
      if (it.area < mn) mn = it.area;
    }
    const s2 = s * s, w2 = short * short;
    return Math.max((w2 * mx) / s2, s2 / (w2 * mn));
  };

  while (rest.length) {
    const short = Math.min(rw, rh);
    let row = [rest[0]];
    let best = worst(row, short);
    let i = 1;
    while (i < rest.length) {
      const next = row.concat([rest[i]]);
      const wr = worst(next, short);
      if (wr > best) break;
      row = next; best = wr; i++;
    }
    const sum = row.reduce((a, b) => a + b.area, 0);
    if (rw >= rh) {
      const colW = sum / rh;
      let cy = ry;
      for (const it of row) {
        const ih = it.area / colW;
        out.push({ item: it, x: rx, y: cy, w: colW, h: ih });
        cy += ih;
      }
      rx += colW; rw -= colW;
    } else {
      const rowH = sum / rw;
      let cx = rx;
      for (const it of row) {
        const iw = it.area / rowH;
        out.push({ item: it, x: cx, y: ry, w: iw, h: rowH });
        cx += iw;
      }
      ry += rowH; rh -= rowH;
    }
    rest = rest.slice(row.length);
  }
  return out;
}

function mapTableOf(name) {
  return ((spaceData && spaceData.tables) || []).find(t => t.name === name) || null;
}

// 树图的一块：value 是字节（面积就按它分），parts 是内部构成（底部那条色带）。
function treemapItems() {
  const tables = ((spaceData && spaceData.tables) || []).slice();
  const out = [];
  if (mapGroup === 'file') {
    for (const t of tables) {
      if (t.bytes > 0) {
        out.push({ name: t.name, value: t.bytes, parts: { data: t.bytes }, kind: 'data',
          table: t.name, target: { kind: 'data', index: '' } });
      }
      for (const ix of t.indexes || []) {
        if (ix.bytes > 0) {
          out.push({ name: `${t.name}.${ix.name}`, value: ix.bytes, parts: { index: ix.bytes },
            kind: 'index', table: t.name, target: { kind: 'index', index: ix.name } });
        }
      }
      if (t.lobBytes > 0) {
        out.push({ name: `${t.name} · 大字段`, value: t.lobBytes, parts: { lob: t.lobBytes },
          kind: 'lob', table: t.name, target: null });
      }
    }
  } else {
    for (const t of tables) {
      // 向量也算进面积：一张纯向量表的 .dat 是 0 字节，不加上它在这张图上
      // 根本没有位置 —— 而它恰恰是占盘最多的那个。
      const value = (t.bytes || 0) + (t.indexBytes || 0) + (t.lobBytes || 0) + (t.vecBytes || 0);
      if (value <= 0) continue;      // 还没落过盘的表在树图上没有位置，底栏会说明
      out.push({
        name: t.name, value,
        parts: { data: t.bytes, index: t.indexBytes, lob: t.lobBytes, vec: t.vecBytes },
        kind: 'table', table: t.name, target: { kind: 'data', index: '' },
      });
    }
  }
  // WAL 也占地方，不给它一块的话「各块之和 ≠ 全库占用」，看的人会怀疑数字错了
  const wal = (spaceData && spaceData.space && spaceData.space.walBytes) || 0;
  if (wal > 0) {
    out.push({ name: 'WAL', value: wal, parts: { wal }, kind: 'wal', table: '', target: null });
  }
  out.sort((a, b) => b.value - a.value);
  return out;
}

// 块太小就合并：硬画出来大家都只剩几个像素，标签全糊在一起。
//
// 两条判据取更严的那条：
// 1) 块数超过 MAP_MAX_CELLS —— 布局和 DOM 都受不了；
// 2) 单块面积放不下标签（54×22 是 placeTreeCell 里显隐标签的阈值）。
//    320 B 对 2.7 MB 是 1/8000，在整块画布上算出来 0.02px 高 —— 不是「小」，
//    是**不存在**：看不见、hover 不到、点不到，连「这里有一张表」都不知道。
// 合进「其它 N 块」之后单击它，右栏会把每一块列出来（showOtherBlocks）。
function mergeSmall(items, W, H) {
  const total = items.reduce((a, x) => a + x.value, 0);
  const scale = (W > 0 && H > 0 && total > 0) ? (W * H) / total : 0;
  const labelFloor = scale ? (54 * 22) / scale : 0;
  let keep = items, tail = [];
  if (items.length > MAP_MAX_CELLS) {
    keep = items.slice(0, MAP_MAX_CELLS - 1);
    tail = items.slice(MAP_MAX_CELLS - 1);
  } else if (labelFloor > 0) {
    const cut = items.findIndex(it => it.value < labelFloor);
    if (cut > 0) { keep = items.slice(0, cut); tail = items.slice(cut); }
  }
  if (!tail.length) return { list: keep, tail: [] };
  const otherValue = tail.reduce((a, x) => a + x.value, 0);
  // 面积**不拔高**。试过给它一个「最小可见面积」，结果是 7 B 的 WAL 画得比
  // 8 KB 的表还大 —— 图上唯一要读的就是「谁占得多」，为可见性牺牲它等于把图废了。
  // 小表的入口交给右栏的逐表清单（长度与面积无关），图上就诚实留一条细线。
  keep = keep.concat([{
    name: `其它 ${tail.length} 块`,
    value: otherValue,
    parts: {}, kind: 'other', table: '', target: null, tail,
  }]);
  return { list: keep, tail };
}

function treeTip(it) {
  if (it.kind === 'other') {
    const sum = it.tail.reduce((a, x) => a + x.value, 0);
    return `其它 ${it.tail.length} 块 · 合计 ${fmtBytes(sum)}`
      + `\n${it.tail.slice(0, 6).map(x => `${x.name} ${fmtBytes(x.value)}`).join('、')}`
      + (it.tail.length > 6 ? ' …' : '')
      + '\n这些块单独画不足一个标签宽，合并了；单击看全部清单';
  }
  if (it.kind === 'wal') return `WAL（预写日志）${fmtBytes(it.value)} · 顺序日志，没有「页」可以下钻`;
  const p = it.parts || {};
  const bits = [];
  if (p.data) bits.push(`数据 ${fmtBytes(p.data)}`);
  if (p.index) bits.push(`索引 ${fmtBytes(p.index)}`);
  if (p.lob) bits.push(`大字段 ${fmtBytes(p.lob)}`);
  if (p.vec) bits.push(`向量 ${fmtBytes(p.vec)}`);
  return `${it.name} · ${fmtBytes(it.value)}` + (bits.length ? `（${bits.join(' / ')}）` : '')
    + '\n单击看详情，双击进页地图';
}

function renderTreemap() {
  const box = monEls.mapTree;
  if (!box) return;
  box.title = '滚轮缩放 · 放大后按住拖动平移 · 双击进页地图';
  const items = treemapItems();
  if (!items.length) {
    if (!box.querySelector('.map-empty')) {
      box.innerHTML = '';
      box.appendChild(el('div', 'map-empty', '还没有落过盘的表 —— 先 CHECKPOINT 一次，页才会写到磁盘上'));
    }
    treeCells = [];
    treeKey = '';
    return;
  }
  const W = box.clientWidth, H = box.clientHeight;
  if (W < 40 || H < 40) return;  // 页面还没显示出来（宽高为 0），切回来会重画
  clampTreePan(W, H);
  const k = mapZoom;
  // 合并判据按**不缩放的**画布算。按 W*k 算的话，滚轮一放大，小块的面积跟着变大、
  // 不再满足合并条件 —— 块数会在缩放中途变化，DOM 重建、格子闪，缩放也不再是
  // 「同一张图放大」。稳定的块数比「放大后能看见小表」重要，小表的入口在右栏清单里。
  const { list } = mergeSmall(items, W, H);
  // 结构（有哪些块、各占多少）没变就复用 DOM：缩放时每帧重建 20 个带监听器的 div，
  // 鼠标底下的 :hover 会一帧一闪，看着像画面在抖。
  const sig = mapGroup + '|' + list.map(it => `${it.name}:${it.value}`).join(',');
  if (sig !== treeKey || treeCells.length !== list.length) {
    box.innerHTML = '';
    treeKey = sig;
    treeCells = list.map(it => makeTreeCell(box, it));
  }
  // 缩放不用 CSS transform，而是在「W×k / H×k 的虚拟画布」上重新排版：
  // 面积比例不变（还是正比于字节），但每个格子是实打实的屏幕像素 ——
  // 文字不会被拉伸，放大后小格子够大了，名字自然就出来了。
  let i = 0;
  for (const c of squarify(list, 0, 0, W * k, H * k)) placeTreeCell(treeCells[i++], c);
  renderZoomHud();
}

// 平移量夹紧：虚拟画布比视口大多少，就最多能拖多少，不能把图拖出画面。
function clampTreePan(W, H) {
  const k = mapZoom;
  if (k <= 1) {
    tvPan.x = 0; tvPan.y = 0;
    return;
  }
  tvPan.x = Math.min(0, Math.max(W - W * k, tvPan.x));
  tvPan.y = Math.min(0, Math.max(H - H * k, tvPan.y));
}

// 拖动时只挪位置、不重排：每帧重建 20 个格子会闪。
function applyTreePan() {
  const box = monEls.mapTree;
  if (!box) return;
  for (const d of box.children) {
    const bx = d.dataset.bx, by = d.dataset.by;
    if (bx === undefined) continue;
    d.style.left = `${Number(bx) + tvPan.x}px`;
    d.style.top = `${Number(by) + tvPan.y}px`;
  }
}

/* 缩放用「目标值 + 每帧逼近」，滚一格不是瞬间跳到位，而是滑过去（地图那种手感）。
   实测重排成本：树图 0.17ms/帧（块数上限 20）、页网格 5.5ms（785 格）——
   所以树图每帧真重排（文字全程清晰），网格降帧，格子太多时干脆一档一跳。 */
let zoomTarget = 1;        // 目标倍数（滚轮在它上面累乘）
let zoomAnchor = null;     // 动画期间锁定的锚点（屏幕坐标）；null = 画布中心
let zoomRaf = 0;
const ZOOM_EASE = 0.3;     // 每帧逼近 30%，约 250ms 收敛
const REDUCED_MOTION = !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);

/* 滚轮输入整形。鼠标滚轮一格 deltaY=100，触控板会拆成一串小 delta，
   而且一次手势的尾巴常带几个反向的小值 —— 直接对每个事件取指数，
   就成了「放大着放大着又缩一下、像在抖」。所以三件事：
   噪声丢掉、反向短尾丢掉、单次幅度封顶。 */
const WHEEL_GAIN = 0.0012;      // 每像素 delta 的对数增量（原 0.0018 一格 1.20×，太冲）
const WHEEL_STEP_MAX = 0.22;    // 单次事件最多 1.25×，手指一抖不会冲出去
const WHEEL_NOISE = 2;          // |delta| 小于它当噪声
const WHEEL_TAIL_MS = 240;      // 反向、紧跟上一拍、幅度又小的 —— 判为手势尾巴
const WHEEL_TAIL_MAX = 24;
let wheelDir = 0, wheelAt = 0;

// 返回 false = 这个事件被当噪声丢了；调用方仍要 preventDefault，否则页面会跟着滚。
function wheelZoom(e) {
  const d = e.deltaMode === 1 ? e.deltaY * 16 : (e.deltaMode === 2 ? e.deltaY * 400 : e.deltaY);
  const mag = Math.abs(d);
  if (mag < WHEEL_NOISE) return false;
  const t = performance.now();
  const dir = d > 0 ? 1 : -1;
  if (dir !== wheelDir && t - wheelAt < WHEEL_TAIL_MS && mag < WHEEL_TAIL_MAX) return false;
  wheelDir = dir;
  wheelAt = t;
  const step = Math.max(-WHEEL_STEP_MAX, Math.min(WHEEL_STEP_MAX, -d * WHEEL_GAIN));
  stopInertia();
  requestZoom(Math.exp(step), { x: e.clientX, y: e.clientY });
  return true;
}

function clampZoom(k) {
  return Math.max(1, Math.min(MAP_ZOOM_MAX, k));
}

// applyZoomStep 把缩放推到 kNew：先按锚点修正平移/滚动，再重排。
function applyZoomStep(kNew) {
  const old = mapZoom;
  if (Math.abs(kNew - old) < 1e-6) {
    renderZoomHud();
    return;
  }
  if (mapLevel === 'table') {
    const g = monEls.pmGrid;
    if (g) {
      const r = g.getBoundingClientRect();
      const ax = zoomAnchor ? zoomAnchor.x - r.left : g.clientWidth / 2;
      const ay = zoomAnchor ? zoomAnchor.y - r.top : g.clientHeight / 2;
      const fx = (g.scrollLeft + ax) / Math.max(1, g.scrollWidth);
      const fy = (g.scrollTop + ay) / Math.max(1, g.scrollHeight);
      mapZoom = kNew;
      renderPageMap();
      // 取整：半像素的 scrollLeft 会被浏览器各自舍入，逐帧累积成一眼可见的漂移
      g.scrollLeft = Math.round(fx * g.scrollWidth - ax);
      g.scrollTop = Math.round(fy * g.scrollHeight - ay);
    } else {
      mapZoom = kNew;
    }
  } else {
    const box = monEls.mapTree;
    if (box && box.clientWidth > 40) {
      const r = box.getBoundingClientRect();
      const ax = zoomAnchor ? zoomAnchor.x - r.left : box.clientWidth / 2;
      const ay = zoomAnchor ? zoomAnchor.y - r.top : box.clientHeight / 2;
      tvPan.x = ax - (ax - tvPan.x) * (kNew / old);
      tvPan.y = ay - (ay - tvPan.y) * (kNew / old);
    }
    mapZoom = kNew;
    renderTreemap();
  }
  renderZoomHud();
}

function stopZoomAnim() {
  if (zoomRaf) cancelAnimationFrame(zoomRaf);
  zoomRaf = 0;
  zoomAnchor = null;
}

function runZoomAnim() {
  if (zoomRaf) return;
  const tick = () => {
    zoomRaf = 0;
    const diff = zoomTarget - mapZoom;
    if (Math.abs(diff) <= 0.0015 * Math.max(1, mapZoom)) {
      applyZoomStep(zoomTarget);
      zoomAnchor = null;
      return;
    }
    // 格子太多时每帧重排要 20ms+，与其一卡一卡地动，不如一档跳到目标（跳跃比掉帧好看）。
    // 其余档位一律按帧跑：不重建 DOM 之后，每帧只剩「改一个 CSS 变量 + 一次 layout」。
    if (mapLevel === 'table' && ((monEls.pmGrid && monEls.pmGrid.children.length) || 0) >= 2500) {
      applyZoomStep(zoomTarget);
      zoomAnchor = null;
      return;
    }
    applyZoomStep(mapZoom + diff * ZOOM_EASE);
    zoomRaf = requestAnimationFrame(tick);
  };
  zoomRaf = requestAnimationFrame(tick);
}

// setMapZoom 直接指定倍数（按钮 / 外层调用）；滚轮走 requestZoom，在目标上累乘，
// 连续滚几格不会各自为政。
function setMapZoom(next, anchor, instant) {
  stopInertia();     // 缩放是新的动作，别让还在滑的平移把画面推走
  const k = clampZoom(next);
  if (instant || REDUCED_MOTION) {
    zoomTarget = k;
    stopZoomAnim();
    applyZoomStep(k);
    return;
  }
  zoomTarget = k;
  zoomAnchor = anchor || null;
  runZoomAnim();
}

function requestZoom(factor, anchor) {
  zoomTarget = clampZoom(zoomTarget * factor);
  // 动画在飞时不换锚点：滚轮时手抖那几像素会把画面带着横跳
  if (anchor && !zoomRaf) zoomAnchor = anchor;
  if (REDUCED_MOTION) {
    stopZoomAnim();
    applyZoomStep(zoomTarget);
    return;
  }
  runZoomAnim();
}

function resetMapZoom() {
  stopInertia();
  zoomTarget = 1;
  stopZoomAnim();
  mapZoom = 1;
  tvPan.x = 0;
  tvPan.y = 0;
  wheelDir = 0;      // 换了视图/层级，上一手势的方向别带过来
  renderZoomHud();
}

function renderZoomHud() {
  const hud = monEls.mapZoom;
  if (!hud) return;
  hud.classList.toggle('hidden', monPageTab !== 'map');
  if (monEls.mapZoomVal) {
    monEls.mapZoomVal.textContent = mapZoom < 9.95 ? mapZoom.toFixed(1) + '×' : Math.round(mapZoom) + '×';
  }
  if (monEls.mapTree) monEls.mapTree.classList.toggle('can-pan', mapLevel === 'db' && mapZoom > 1);
}

// 树图的块只建一次（结构变才重建），之后每帧只摆位置 —— 见 renderTreemap。
function makeTreeCell(box, it) {
  const d = el('div', 'tv-cell' + (it.kind === 'other' ? ' other' : ''));
  d.title = treeTip(it);
  const p = it.parts || {};
  const segs = [['data', p.data], ['index', p.index], ['lob', p.lob], ['vec', p.vec], ['wal', p.wal]]
    .filter(x => x[1] > 0);
  if (segs.length) {
    // 主导类别决定整块淡色底：面积大的块一眼能看出「主要是索引」还是「主要是数据」
    const top = segs.slice().sort((a, b) => b[1] - a[1])[0][0];
    d.dataset.tint = top;
  }
  const name = el('span', 'tv-name', it.name);
  const size = el('span', 'tv-size', fmtBytes(it.value));
  d.appendChild(name);
  d.appendChild(size);
  let bar = null;
  if (segs.length) {
    bar = el('div', 'tv-parts');
    for (const [cls, v] of segs) {
      const seg = el('i', 'p-' + cls);
      seg.style.flex = String(v);
      bar.appendChild(seg);
    }
    d.appendChild(bar);
  }
  if (it.kind === 'other') {
    d.addEventListener('click', () => showOtherBlocks(it.tail));
  } else if (it.kind === 'wal') {
    d.addEventListener('click', () => showWalBlock());
  } else {
    d.addEventListener('click', () => {
      mapSelTable = it.table;
      renderTreemap();
      renderRailDb();
      renderCrumbs();
    });
    d.addEventListener('dblclick', () => enterTable(it.table, it.target && it.target.kind, it.target && it.target.index));
  }
  box.appendChild(d);
  return { it, d, name, size, bar };
}

function placeTreeCell(cell, c) {
  const { it, d, name, size, bar } = cell;
  const w = Math.max(2, c.w - 1), h = Math.max(2, c.h - 1);
  d.dataset.bx = String(c.x);
  d.dataset.by = String(c.y);
  d.style.left = `${c.x + tvPan.x}px`;
  d.style.top = `${c.y + tvPan.y}px`;
  d.style.width = `${w}px`;
  d.style.height = `${h}px`;
  // 细高的条（宽 54、高几千）横着排只能塞下四个字，名字得竖着写 ——
  // 这正是「数据多时某些块太小」最难受的形态，放大之后要靠它才读得出来。
  const vlabel = h >= 120 && w < 92;
  d.classList.toggle('vlabel', vlabel);
  d.classList.toggle('on', mapLevel === 'db' && !!mapSelTable && it.table === mapSelTable);
  // 标签只切显隐，不增删节点：缩放时这几行每秒要跑几十遍
  name.classList.toggle('hidden', !(w >= 54 && h >= 22));
  size.classList.toggle('hidden', vlabel || !(w >= 54 && h >= 40));
  if (bar) bar.classList.toggle('hidden', h < 8);
}

function showOtherBlocks(tail) {
  const side = monEls.pmSide;
  side.innerHTML = '';
  side.appendChild(el('div', 'pm-head', `其它 ${tail.length} 块`));
  side.appendChild(el('div', 'pm-hint',
    '这些都很小，画成格子只剩几个像素、标签也放不下，所以合并了。'));
  for (const it of tail) {
    const row = el('div', 'pm-row');
    row.appendChild(el('span', 'pm-val', `${it.name} · ${fmtBytes(it.value)}`));
    side.appendChild(row);
  }
}

function showWalBlock() {
  const side = monEls.pmSide;
  side.innerHTML = '';
  const sp = (spaceData && spaceData.space) || {};
  side.appendChild(el('div', 'pm-head', 'WAL（预写日志）'));
  side.appendChild(el('div', 'pm-hint',
    `现在 ${fmtBytes(sp.walBytes || 0)}。WAL 是顺序追加的日志，没有「页」和「槽位」可以下钻 ——`
    + '它由 checkpoint 轮转回收，不是 VACUUM。'));
}

/* ---- 5.2.2 面包屑与右栏 ---- */

function renderCrumbs() {
  const box = monEls.mapCrumbs;
  if (!box) return;
  box.innerHTML = '';
  const root = el('button', 'map-crumb' + (mapLevel === 'db' ? ' here' : ''), '库');
  root.type = 'button';
  if (mapLevel !== 'db') root.addEventListener('click', backToDb);
  box.appendChild(root);

  if (mapLevel === 'db') {
    if (mapSelTable) {
      box.appendChild(el('span', 'map-crumb-sep', '›'));
      box.appendChild(el('span', 'map-crumb here', mapSelTable));
    }
    return;
  }
  box.appendChild(el('span', 'map-crumb-sep', '›'));
  const t = el('button', 'map-crumb', pmSel.table);
  t.type = 'button';
  t.title = '回到库视图（Esc）';
  t.addEventListener('click', backToDb);
  box.appendChild(t);
  box.appendChild(el('span', 'map-crumb-sep', '›'));
  const kindText = pmSel.kind === 'index' ? `索引 ${pmSel.index}` : '数据页';
  if (inBlock()) {
    // 钻到块里了：中间多一级「数据页」，点它回块视图
    const up = el('button', 'map-crumb', kindText);
    up.type = 'button';
    up.title = '回到块视图（Esc）';
    up.addEventListener('click', backToBlocks);
    box.appendChild(up);
    box.appendChild(el('span', 'map-crumb-sep', '›'));
    const last = pmMap && pmMap.pages && pmMap.pages.length
      ? pmMap.pages[pmMap.pages.length - 1].no
      : pmWin.from + pmWin.limit - 1;
    box.appendChild(el('span', 'map-crumb here', `第 ${pmWin.from}–${last} 页`));
    return;
  }
  const here = pmMap && pmMap.step > 1 ? `${kindText}（每格 ${pmMap.step} 页）` : kindText;
  box.appendChild(el('span', 'map-crumb here', here));
}

// 右栏在库视图：没选中就是全库汇总，选中了就是那张表的详情。
function renderRailDb() {
  const side = monEls.pmSide;
  if (!side) return;
  side.innerHTML = '';
  if (mapSelTable && mapTableOf(mapSelTable)) {
    drawTableCard(side, mapTableOf(mapSelTable));
    return;
  }
  const sp = (spaceData && spaceData.space) || {};
  const tables = (spaceData && spaceData.tables) || [];
  side.appendChild(el('div', 'pm-head', '全库'));
  const kv = el('div', 'pm-kv');
  const add = (k, v) => {
    kv.appendChild(el('span', null, k));
    kv.appendChild(el('b', null, v));
  };
  add('数据', fmtBytes(sp.dataBytes || 0));
  add('索引', fmtBytes(sp.indexBytes || 0));
  add('大字段', fmtBytes(sp.lobBytes || 0));
  add('向量', fmtBytes(sp.vecBytes || 0) + (sp.vecCols ? ` · ${sp.vecCols} 列` : ''));
  add('WAL', fmtBytes(sp.walBytes || 0));
  add('表数', `${tables.length}`);
  add('页数', `${sp.pages || 0}`);
  side.appendChild(kv);
  side.appendChild(el('div', 'pm-hint',
    '面积正比于字节 —— 一块大不代表行多，只代表它占盘多（索引经常比数据本身还大）。\n'
    + '单击看这张表，双击直接进它的页地图；切「按文件」能把每棵索引单独铺出来。'));

  // 逐表清单：树图按面积分地，一张 320 B 的表在 2.7 MB 的库上只占 1/8000，
  // 画出来不到 1px —— 看不见、hover 不到、点不中，等于这张表在图上不存在。
  // 「库里有哪几张表、各占多少」是这张图必须回答的问题，所以另给一份清单，
  // 长度与面积无关。想深入看小表，从这里点进去就行。
  if (tables.length > 1) {
    const rows = tables.slice().sort((a, b) =>
      ((b.bytes || 0) + (b.indexBytes || 0) + (b.lobBytes || 0) + (b.vecBytes || 0))
      - ((a.bytes || 0) + (a.indexBytes || 0) + (a.lobBytes || 0) + (a.vecBytes || 0)));
    side.appendChild(el('div', 'pm-hint', `逐表 ${tables.length} 张（按占用排序，点一行进它的页地图）：`));
    for (const t of rows) {
      const total = (t.bytes || 0) + (t.indexBytes || 0) + (t.lobBytes || 0) + (t.vecBytes || 0);
      const row = el('div', 'pm-row linkable');
      row.appendChild(el('span', 'pm-val', `${t.name} · ${fmtBytes(total)}`));
      row.title = '点一下：打开这张表的页地图';
      row.addEventListener('click', () => enterTable(t.name, 'data', ''));
      side.appendChild(row);
    }
  }
}

function drawTableCard(side, t) {
  side.appendChild(el('div', 'pm-head', t.name));
  const kv = el('div', 'pm-kv');
  const add = (k, v) => {
    kv.appendChild(el('span', null, k));
    kv.appendChild(el('b', null, v));
  };
  add('数据', `${fmtBytes(t.bytes || 0)} · ${t.pages || 0} 页`);
  add('索引', `${fmtBytes(t.indexBytes || 0)} · ${(t.indexes || []).length} 棵`);
  if (t.lobBytes) add('大字段', fmtBytes(t.lobBytes));
  if (t.vecBytes) add('向量', `${fmtBytes(t.vecBytes)} · ${t.vecCols || 1} 列`);
  add('行数', fmtCount(t.rows || 0));
  const fillOk = t.fillKnown && (t.pages || 0) >= 8;
  add('页密度', fillOk ? `${((t.fill || 0) * 100).toFixed(0)}%` : `${t.pages || 0} 页太小，密度没意义`);
  add('上次整理', fmtSince(t.vacuumAt));
  side.appendChild(kv);

  if ((t.indexes || []).length) {
    side.appendChild(el('div', 'pm-hint', '索引（点一棵直接看它的页）：'));
    for (const ix of t.indexes) {
      const row = el('div', 'pm-row linkable');
      row.appendChild(el('span', 'pm-val', `${ix.name} · ${fmtBytes(ix.bytes)} · ${ix.pages} 页`));
      row.title = '点一下：打开这棵索引的页地图';
      row.addEventListener('click', () => enterTable(t.name, 'index', ix.name));
      side.appendChild(row);
    }
  }
  const go = el('button', 'space-rescan', '打开页地图 ›');
  go.type = 'button';
  go.style.marginTop = '10px';
  go.addEventListener('click', () => enterTable(t.name, 'data', ''));
  side.appendChild(go);
}

/* ---- 5.2.3 表视图：页网格 ---- */

function railHint(text) {
  const side = monEls.pmSide;
  if (!side) return;
  side.innerHTML = '';
  side.appendChild(el('div', 'pm-hint', text));
}

function enterTable(table, kind, index) {
  if (!table) return;
  mapLevel = 'table';
  mapSelTable = table;
  pmSel = { table, kind: kind || 'data', index: index || '' };
  pmWin = { from: 0, limit: 0 };
  pmMap = null;
  pmIdxPath = [];
  pmOpen = -1; pmDetail = null; pmLink = null;
  resetMapZoom();
  renderMap();
  railHint('点左边任意一格，看这一页的结构、文本和字节。');
  loadPageMap(false);
}

function backToDb() {
  if (mapLevel !== 'table') return;
  mapLevel = 'db';
  pmWin = { from: 0, limit: 0 };
  pmOpen = -1; pmDetail = null; pmLink = null;
  resetMapZoom();
  renderMap();
}

function selectTarget(table, kind, index) {
  if (pmSel.table === table && pmSel.kind === kind && (pmSel.index || '') === (index || '')) return;
  pmSel = { table, kind, index: index || '' };
  pmWin = { from: 0, limit: 0 };
  pmMap = null;
  pmIdxPath = [];
  pmOpen = -1; pmDetail = null; pmLink = null;
  renderFileBar();
  renderCrumbs();
  railHint('点左边任意一格，看这一页的结构、文本和字节。');
  return loadPageMap(false);
}

function renderFileBar() {
  const box = monEls.mapFiles;
  if (!box) return;
  box.innerHTML = '';
  const t = mapTableOf(pmSel.table);
  const add = (label, kind, index, tip) => {
    const on = pmSel.kind === kind && (pmSel.index || '') === (index || '');
    const b = el('button', 'map-file' + (on ? ' on' : ''), label);
    b.type = 'button';
    if (tip) b.title = tip;
    b.addEventListener('click', () => selectTarget(pmSel.table, kind, index));
    box.appendChild(b);
  };
  add('数据页', 'data', '', `${t ? t.pages : 0} 页`);
  for (const ix of (t && t.indexes) || []) add(ix.name, 'index', ix.name, `${ix.pages} 页 · ${fmtBytes(ix.bytes)}`);
  if (!(t && (t.indexes || []).length)) box.appendChild(el('span', 'map-note', '这张表没有二级索引'));
}

/* 格子大小随画布与页数自适应：目标是「尽量一屏铺完」，而不是固定 12px。
   缩放时格子尺寸 = 基准 × 倍数，**基准绝不能按当帧的 clientWidth 重算** ——
   放大到刚冒出滚动条那一刻会形成正反馈：滚动条吃掉 15px → 基准变小 → 内容收敛
   → 滚动条消失 → 基准又变大 → 再溢出 …… 卡在临界点上左右横跳，
   看上去就是「放大着放大着又缩回去了」。基准只在页数/容器真的变了时才算。 */
let pmBase = { cell: 12, gap: 4, cols: 8, w: 0, h: 0 };
let pmSig = '';       // 当前网格 DOM 对应的结构签名（表|类型|页数），没变就别重建

function pmBaseSize(box, count) {
  const W = box.clientWidth, H = box.clientHeight;
  if (!W || !H) return;
  const gap = count > 2500 ? 2 : (count > 800 ? 3 : 4);
  let cell = Math.floor(Math.sqrt((W * H) / Math.max(1, count)) - gap);
  // 上限给到 72：页少的表就该画成大方块，卡在 30 会让一张 1 页的表缩在左上角像坏了。
  cell = Math.max(5, Math.min(72, cell));
  let cols = Math.max(1, Math.floor((W + gap) / (cell + gap)));
  // 再按「行数×行高」验一遍：grid 的列宽是整数，差 1px 就冒出滚动条，
  // 而滚动条一出现又压缩可用宽度 —— 干脆缩到放得下为止。
  for (; cell > 5; cell--) {
    cols = Math.max(1, Math.floor((W + gap) / (cell + gap)));
    const rows = Math.ceil(count / cols);
    if (rows * (cell + gap) - gap <= H) break;
  }
  // offsetWidth 是边框盒，滚动条出现与否都不变 —— 拿它当「容器有没有变」的判据才稳。
  // cols 只在这里算一次：缩放时列数不变、格子等比变大，整张图才是「放大」而不是「重排」。
  pmBase = { cell, gap, cols, w: box.offsetWidth, h: box.offsetHeight };
}

function applyGridSizing(box, count) {
  if (!pmBase.cell || box.offsetWidth !== pmBase.w || box.offsetHeight !== pmBase.h) {
    pmBaseSize(box, count);
  }
  // 320 上限：够看清一格里的十六进制，又不至于把滚动区撑到上千万像素
  const z = mapZoom > 1
    ? Math.max(5, Math.min(320, Math.round(pmBase.cell * mapZoom)))
    : pmBase.cell;
  box.style.setProperty('--pm-cell', `${z}px`);
  box.style.setProperty('--pm-gap', `${pmBase.gap}px`);
  box.style.setProperty('--pm-cols', String(pmBase.cols));
  // 铺不满一半就居中，不然一两个格子孤零零贴在左上角
  const used = count * (pmBase.cell + pmBase.gap) * (pmBase.cell + pmBase.gap);
  box.classList.toggle('center', mapZoom <= 1 && used < box.clientWidth * box.clientHeight * 0.5);
}

function pmMapMatches() {
  return !!pmMap && pmMap.table === pmSel.table && pmMap.kind === pmSel.kind
    && (pmMap.index || '') === (pmSel.index || '');
}

// 表名拼进 SQL 前先判断要不要加引号：只有「小写字母/下划线开头、只含小写字母数字下划线」
// 才能裸写，其余一律双引号（内部的双引号翻倍）。不然名字里带大写或中文就是语法错。
function quoteIdent(name) {
  const t = String(name || '');
  return /^[a-z_][a-z0-9_]*$/.test(t) ? t : '"' + t.replace(/"/g, '""') + '"';
}

// pmWin 决定「要哪一段」：from/limit 都是 0 表示自适应（小表逐页、大表按块），
// limit>0 表示已经钻进了某一块，只要这 limit 页。
function pmKey() {
  return `${pmSel.table}|${pmSel.kind}|${pmSel.index || ''}|${pmWin.from}|${pmWin.limit}`;
}

async function loadPageMap(append) {
  const table = pmSel.table;
  if (!table) return;
  const key = pmKey();
  if (!append) {
    const hit = pmCache.get(key);
    if (hit) { pmMap = hit; renderPageMap(); return; }
    pmMap = null;
    if (monEls.mapNote) {
      monEls.mapNote.textContent = pmWin.limit > 0
        ? `正在读第 ${pmWin.from} 页起的 ${pmWin.limit} 页…`
        : '正在扫页头（只读目录，不进缓冲池）…';
    }
  }
  const q = `table=${encodeURIComponent(table)}&kind=${pmSel.kind}`
    + (pmSel.index ? `&index=${encodeURIComponent(pmSel.index)}` : '');
  let url;
  if (pmWin.limit > 0) {
    const from = append && pmMap && pmMap.next ? pmMap.next : pmWin.from;
    url = `/api/pages?${q}&from=${from}&limit=${pmWin.limit}`;
  } else if (PM_BLOCK_OVERRIDE > 1) {
    url = `/api/pages?${q}&step=${PM_BLOCK_OVERRIDE}`;
  } else {
    // step=auto：页数在上限内就逐页，超了后端自己切块 —— 前端不用先探一次总数
    url = `/api/pages?${q}&step=auto`;
  }
  let res;
  try {
    res = await api(url);
  } catch (e) {
    if (monEls.pmGrid) monEls.pmGrid.innerHTML = '';
    if (monEls.mapNote) monEls.mapNote.textContent = `扫描失败：${e.message}`;
    return;
  }
  if (key !== pmKey()) return;  // 期间切走了
  if (append && pmMap) {
    pmMap.pages = (pmMap.pages || []).concat(res.pages || []);
    pmMap.next = res.next || 0;
    pmMap.bytes = (pmMap.bytes || 0) + (res.bytes || 0);
  } else {
    pmMap = res;
  }
  pmCache.set(key, pmMap);
  renderPageMap();
}

function renderPageMapError(msg) {
  if (monEls.pmGrid) monEls.pmGrid.innerHTML = '';
  if (monEls.mapNote) monEls.mapNote.textContent = `扫描失败：${msg}`;
}

// 一格 = 一页。颜色按「这一页有多满」分档；有洞的页优先标橙（那才是能整理的地方）。
function pmCellClass(p) {
  if (p.bad) return 'bad';
  if (pmSel.kind === 'index') {
    if (p.role === 'header') return 'hdr';
    if (p.role === 'inner') return 'inner';
    return p.live > 0 ? 'idx' : 'idx-empty';
  }
  if (p.hole > 0) return 'hole';
  if (!p.used) return 'empty';
  const ratio = p.used / 8192;
  if (ratio >= 0.75) return 'full';
  if (ratio >= 0.35) return 'mid';
  return 'sparse';
}

// 网格的两块状态：有没有溢出（能不能拖）、还能不能再扫。重建和缩放两条路都要刷新。
function syncGridFit(box) {
  box.classList.toggle('can-pan',
    box.scrollWidth > box.clientWidth + 1 || box.scrollHeight > box.clientHeight + 1);
}

function updateGridFoot(shown) {
  if (!pmMap) return;
  const kindText = pmSel.kind === 'index' ? `索引 ${pmSel.index}` : '数据页';
  const cost = ` · 读了 ${fmtBytes(pmMap.bytes || 0)}`;
  if (monEls.mapNote) {
    if (pmMap.step > 1) {
      const vac = pmVacStat.count ? ` · ${pmVacStat.count} 块待整理` : '';
      monEls.mapNote.textContent = `${pmSel.table} · ${kindText} · 共 ${fmtCount(pmMap.total)} 页`
        + ` · ${shown} 块（每块 ${pmMap.step} 页）${cost}${vac} · 单击一块看逐页`;
    } else if (pmWin.limit > 0) {
      monEls.mapNote.textContent = `${pmSel.table} · ${kindText}`
        + ` · 第 ${pmWin.from}–${pmWin.from + shown - 1} 页（共 ${fmtCount(pmMap.total)} 页）${cost}`;
    } else {
      const more = shown < pmMap.total
        ? ` · 已画 ${shown} 页（${fmtBytes(pmMap.bytes || 0)}）`
        : ` · 读了 ${fmtBytes(pmMap.bytes || 0)}`;
      monEls.mapNote.textContent = `${pmSel.table} · ${kindText} · 共 ${pmMap.total} 页${more}`;
    }
  }
  if (monEls.pmVac) {
    const on = pmMap.step > 1 && pmVacStat.count > 0;
    monEls.pmVac.classList.toggle('hidden', !on);
    if (on) {
      monEls.pmVac.title = `${pmVacStat.count} 块有大量空洞，合计 ${fmtBytes(pmVacStat.bytes)}。`
        + `VACUUM 是整表动作（不会只整理一块），只把语句填进编辑器，不替你执行。`;
    }
  }
  if (monEls.pmMore) {
    // 「继续扫描」只在逐页视图里有意义：块视图一次给完，块内也已经只取了那一块
    const showMore = !!pmMap.next && pmMap.step <= 1 && !(pmWin.limit > 0);
    monEls.pmMore.classList.toggle('hidden', !showMore);
    monEls.pmMore.textContent = `继续扫描（已画 ${shown} / ${pmMap.total} 页）`;
  }
}

function renderPmLegend(blockMode) {
  if (!monEls.pmLegend) return;
  monEls.pmLegend.innerHTML = '';
  let parts;
  if (blockMode) {
    parts = pmSel.kind === 'index'
      ? [['hdr', '含头页'], ['leaf', '大部分是叶子'], ['inner', '大部分是内部节点'], ['idx-empty', '空块']]
      : [['full', '大部分满'], ['mid', '中等'], ['sparse', '偏空'], ['empty', '整块空'], ['hole', '含洞页']];
  } else {
    parts = pmSel.kind === 'index'
      ? [['hdr', '头页'], ['leaf', '叶子'], ['inner', '内部节点'], ['idx-empty', '空叶']]
      : [['full', '接近满'], ['mid', '中等'], ['sparse', '稀疏'], ['empty', '整页空'], ['hole', '有洞']];
  }
  parts.push(['bad', '坏页']);
  for (const [cls, label] of parts) {
    const item = el('span', 'space-item');
    const dot = el('span', 'pm-c ' + (cls === 'leaf' ? 'idx' : cls));
    dot.style.cursor = 'default';
    item.appendChild(dot);
    item.appendChild(el('span', null, label));
    monEls.pmLegend.appendChild(item);
  }
}

// 块的颜色只看「这一块里有没有问题」，不看平均占用：一块 256 页里混着满页和空页，
// 平均值会把「这里有一堆空页可以回收」这个信号抹平。
function blockClass(b) {
  if (b.bad) return 'bad';
  if (b.holes) return 'hole';
  if (b.fill >= 70) return 'full';
  if (b.fill >= 30) return 'mid';
  if (b.fill > 0) return 'sparse';
  return 'empty';
}

function renderBlockMap() {
  const box = monEls.pmGrid;
  if (!box) return;
  const blocks = pmMap.blocks || [];
  box.title = `一格 ${pmMap.step} 页 · 滚轮缩放 · 按住拖动 · 单击进入这一块`;
  const sig = `blk|${pmSel.table}|${pmSel.kind}|${pmSel.index || ''}|${blocks.length}|${pmMap.step}`;
  if (sig === pmSig && box.childElementCount) {
    applyGridSizing(box, blocks.length);
    syncGridFit(box);
    updateGridFoot(blocks.length);
    return;
  }
  pmSig = sig;
  pmBase.w = 0;
  applyGridSizing(box, blocks.length);
  box.innerHTML = '';
  const frag = document.createDocumentFragment();
  pmVacStat = { count: 0, bytes: 0 };
  for (const b of blocks) {
    if (b.advice === 'vacuum') {
      pmVacStat.count++;
      pmVacStat.bytes += b.holeBytes || 0;
    }
    const c = el('div', `pm-c ${blockClass(b)}`);
    c.dataset.from = String(b.from);
    c.title = `第 ${b.from}–${b.to - 1} 页（${b.pages} 页）· 平均占用 ${b.fill}%`
      + `\n空闲 ${fmtBytes(b.free)} · 存活 ${fmtCount(b.live)}`
      + (b.holes ? `\n${b.holes} 页有洞（可回收 ${fmtBytes(b.holeBytes)}）` : '')
      + (b.empty ? ` · ${b.empty} 页整页空` : '')
      + (b.bad ? ` · ${b.bad} 页页头异常` : '')
      + (b.head ? ' · 索引头页在这一块' : '')
      + (b.advice === 'vacuum'
        ? `\n建议整理：洞共 ${fmtBytes(b.holeBytes)}，超过这一块容量的 1/${pmMap.vacuumThreshold || 4}`
        : '')
      + '\n单击进入这一块';
    c.addEventListener('click', () => enterBlock(b));
    frag.appendChild(c);
  }
  box.appendChild(frag);
  renderPmLegend(true);
  syncGridFit(box);
  updateGridFoot(blocks.length);
  renderCrumbs();   // 面包屑要显示「每格 256 页」，得等 step 回来才知道
}

function renderPageMap() {
  const box = monEls.pmGrid;
  if (!box || !pmMap) return;
  if (pmMap.step > 1) return renderBlockMap();
  box.title = '滚轮缩放 · 按住拖动平移 · 滚动条也能翻页 · 单击看这一页';
  const pages = pmMap.pages || [];
  const count = pages.length || pmMap.total || 1;
  const sig = `${pmSel.table}|${pmSel.kind}|${pmSel.index || ''}|${pmWin.from}|${pmWin.limit}|${pages.length}|${pmMap.total}`;
  // 缩放动画每帧都会走到这里。785 个格子重建一遍不光是白烧 CPU：
  // 清空那一刻滚动宽度塌成 0，浏览器会把 scrollLeft 夹回去，下一帧再设 —— 看着就是抖。
  if (sig === pmSig && box.childElementCount) {
    applyGridSizing(box, count);
    syncGridFit(box);
    updateGridFoot(pages.length);
    return;
  }
  pmSig = sig;
  pmBase.w = 0;                  // 换了表 / 页数变了，基准尺寸要按新页数重算
  applyGridSizing(box, count);
  box.innerHTML = '';
  const frag = document.createDocumentFragment();
  for (const p of pages) {
    const c = el('div', `pm-c ${pmCellClass(p)}`);
    c.dataset.no = String(p.no);
    if (p.no === pmOpen) c.classList.add('on');
    c.title = `第 ${p.no} 页 · ${p.live} 条`
      + (pmSel.kind === 'index' ? '' : ` · 已用 ${fmtBytes(p.used)} · 空闲 ${fmtBytes(p.free)}`)
      + (p.hole ? ` · 洞 ${fmtBytes(p.hole)}` : '')
      + (p.bad ? ' · 页头损坏' : '');
    c.addEventListener('click', () => openPage(p.no));
    frag.appendChild(c);
  }
  box.appendChild(frag);

  renderPmLegend(false);
  syncGridFit(box);
  updateGridFoot(pages.length);
  renderCrumbs();
}

// enterBlock 钻进一块：只要这 b.Pages 页（256 页 = 2 MB，一次拿完）。
function enterBlock(b) {
  pmWin = { from: Number(b.from), limit: b.pages };
  pmOpen = -1; pmDetail = null; pmLink = null;
  resetMapZoom();
  renderCrumbs();
  railHint('这一块里点任意一格，看这一页的结构、文本和字节。');
  loadPageMap(false);
}

// backToBlocks 回到块视图（块级数据在缓存里，不会重新扫）。
function backToBlocks() {
  pmWin = { from: 0, limit: 0 };
  pmOpen = -1; pmDetail = null; pmLink = null;
  resetMapZoom();
  renderCrumbs();
  renderMap();
  loadPageMap(false);
}

function inBlock() {
  return pmWin.limit > 0;
}

/* 索引页的下钻路径。B+Tree 在磁盘上是「头页 → 根 → 内部节点 → 叶子」，
   一路点下去之后没有这条路径，就不知道自己在树的第几层、是从哪儿来的。
   nav：'child' 顺着子页指针往下、'root' 从头页跳到根、'keep' 点路径条退回某一层、
   不给 = 直接点网格里的一格（新的起点）。 */
let pmIdxPath = [];

async function openPage(no, nav) {
  pmOpen = no;
  if (pmSel.kind === 'index') {
    if (nav === 'child') pmIdxPath.push({ no, kind: '' });
    else if (nav === 'root') pmIdxPath = [{ no: 0, kind: '头页' }, { no, kind: '' }];
    else if (nav !== 'keep') pmIdxPath = [{ no, kind: '' }];
  }
  for (const c of monEls.pmGrid.querySelectorAll('.pm-c.on')) c.classList.remove('on');
  const cell = monEls.pmGrid.querySelector(`.pm-c[data-no="${no}"]`);
  if (cell) {
    cell.classList.add('on');
    cell.scrollIntoView({ block: 'nearest' });
  }
  const side = monEls.pmSide;
  side.innerHTML = '';
  side.appendChild(el('div', 'pm-hint', `正在读第 ${no} 页…`));
  const q = `table=${encodeURIComponent(pmSel.table)}&kind=${pmSel.kind}`
    + (pmSel.index ? `&index=${encodeURIComponent(pmSel.index)}` : '') + `&no=${no}`;
  try {
    const d = await api('/api/page?' + q);
    if (pmOpen !== no) return;
    pmDetail = d;
    // 这一页到底是头页/内部/叶子，得等内容回来才知道 —— 路径上的标签在这补
    const last = pmIdxPath[pmIdxPath.length - 1];
    if (last && last.no === no) {
      last.kind = d.indexHeader ? '头页'
        : (d.indexPage ? (d.indexPage.leaf ? '叶子' : '内部') : '');
    }
    renderPageDetail(d);
  } catch (e) {
    side.innerHTML = '';
    side.appendChild(el('div', 'pm-hint', '读取失败：' + e.message));
  }
}

// pmIdxBar 是索引页顶部的下钻路径：头页 › 内部 › 叶子，点上面任意一层就退回去。
function pmIdxBar(d) {
  const bar = el('div', 'pm-path');
  pmIdxPath.forEach((p, i) => {
    if (i) bar.appendChild(el('span', 'pm-path-sep', '›'));
    const here = p.no === d.no;
    const label = `${p.kind || '页'} ${p.no}`;
    if (here) {
      bar.appendChild(el('span', 'pm-path-i here', label));
      return;
    }
    const b = el('button', 'pm-path-i', label);
    b.type = 'button';
    b.title = '回到这一层';
    b.addEventListener('click', () => {
      pmIdxPath = pmIdxPath.slice(0, i + 1);
      openPage(p.no, 'keep');
    });
    bar.appendChild(b);
  });
  return bar;
}

function renderPageDetail(d) {
  const side = monEls.pmSide;
  side.innerHTML = '';
  const head = el('div', 'pm-head',
    `第 ${d.no} 页 · ${d.kind === 'index' ? '索引 ' + d.index : '数据页'}`
    + (d.crc === 'ok' ? '' : ` · ${d.crc === 'zero' ? '空页' : '页头异常'}`));
  side.appendChild(head);
  if (pmSel.kind === 'index' && pmIdxPath.length) side.appendChild(pmIdxBar(d));

  const kv = el('div', 'pm-kv');
  const addKV = (k, v) => {
    kv.appendChild(el('span', null, k));
    kv.appendChild(el('b', null, v));
  };
  if (d.indexHeader) {
    addKV('根页', `${d.indexHeader.root}`);
    addKV('高度', `${d.indexHeader.height}`);
    addKV('条目', `${fmtCount(d.indexHeader.count)}`);
    addKV('代次', `${d.indexHeader.gen}`);
    if (d.indexHeader.ident) addKV('身份', d.indexHeader.ident);
  } else if (d.data) {
    addKV('槽位', `${d.data.slots}`);
    addKV('空闲', `${d.data.freeHi - d.data.freeLo} B`);
    addKV('LSN', `0x${(d.data.lsn >>> 0).toString(16)}`);
  } else if (d.indexPage) {
    addKV('类型', d.indexPage.leaf ? '叶子' : '内部节点');
    addKV('条目', `${d.indexPage.count}`);
    addKV('左右页', `${d.indexPage.prev} / ${d.indexPage.next}`);
  }
  side.appendChild(kv);

  const tabs = el('div', 'pm-tabs');
  for (const [k, label] of [['struct', '结构'], ['text', '文本'], ['hex', '十六进制']]) {
    const b = el('button', 'pm-tab' + (pmTab === k ? ' on' : ''), label);
    b.type = 'button';
    b.addEventListener('click', () => { pmTab = k; renderPageDetail(d); });
    tabs.appendChild(b);
  }
  side.appendChild(tabs);

  if (pmLink) side.appendChild(pmLinkBox(pmLink));

  const body = el('div', 'pm-tabbody');
  if (pmTab === 'struct') body.appendChild(pmStructView(d));
  else if (pmTab === 'text') body.appendChild(pmTextView(d));
  else body.appendChild(pmHexView(d));
  side.appendChild(body);
}

// 关联链：索引叶子里的 RID → 堆页那一行 → 行内大字段。点 RID 就走这一条。
// 后端 LocateRID 只扫槽位目录、命中即停，同样不进缓冲池。
async function locateRID(rid) {
  const table = pmSel.table;
  let d;
  try {
    d = await api(`/api/rid?table=${encodeURIComponent(table)}&rid=${rid}`);
  } catch (e) {
    pmLink = null;
    if (monEls.pmSide) monEls.pmSide.appendChild(el('div', 'pm-hint', '定位失败：' + e.message));
    return;
  }
  // 从索引视图点过来时，先切到「数据页」并等它扫完，再打开那一页 ——
  // 否则页面还停在索引的网格上，高亮会落空。
  // 注意：selectTarget 会清 pmLink（换目标就不该留着上一页的关联），所以它之后再放回来。
  if (pmSel.kind !== 'data') await selectTarget(table, 'data', '');
  pmLink = d;
  if (pmOpen === d.page && pmDetail) renderPageDetail(pmDetail);
  else await openPage(d.page);
}

// pmLinkBox 是检查器顶上那块「这一项指到哪」。
function pmLinkBox(d) {
  const box = el('div', 'pm-link');
  const head = el('div', 'pm-link-head');
  head.appendChild(el('span', 'pm-link-tag', '关联'));
  head.appendChild(el('span', null,
    `RID ${d.rid} → 堆页 ${d.page} 槽 ${d.slot}` + (d.live ? '' : '（空槽：这一行已被删）')));
  box.appendChild(head);

  if ((d.cols || []).length) box.appendChild(el('div', 'pm-link-row', '列值：' + d.cols.join(' | ')));
  const lobs = d.lobs || [];
  if (!lobs.length) {
    box.appendChild(el('div', 'pm-link-row', '这一行没有大字段'));
  } else {
    for (const l of lobs) {
      const okText = l.headerOk ? '头校验通过' : '头对不上（偏移可能错了）';
      box.appendChild(el('div', 'pm-link-row' + (l.headerOk ? '' : ' bad'),
        `列 ${l.col + 1} · 大字段 ${fmtBytes(l.len)} @${l.off} · ${okText}`
        + (l.preview ? ` · 预览「${l.preview}」` : '')));
    }
    box.appendChild(el('div', 'pm-link-row',
      `.lob 文件共 ${fmtBytes(d.lobFileBytes || 0)}，这一行引用 `
      + `${fmtBytes(lobs.reduce((a, x) => a + x.len, 0))}；`
      + '其余是别的行 —— UPDATE 留下的旧正文也只在这里，只有 VACUUM FULL 能回收'));
  }
  return box;
}

function pmStructView(d) {
  const box = el('div', null);
  if (d.indexHeader) {
    const h = d.indexHeader;
    for (const [k, v] of [['格式版本', h.version], ['根页', h.root], ['高度', h.height],
      ['条目总数', fmtCount(h.count)], ['代次', h.gen], ['身份', h.ident || '—']]) {
      const row = el('div', 'pm-row');
      row.appendChild(el('span', 'pm-no', ''));
      row.appendChild(el('span', 'pm-val', `${k}：${v}`));
      // 头页是这棵树的入口：从这儿顺着根一路点下去，才是「看一棵 B+Tree」的走法
      if (k === '根页' && h.root > 0) {
        row.classList.add('linkable');
        row.title = `跳到根页第 ${h.root} 页，一路往下钻`;
        row.addEventListener('click', () => openPage(h.root, 'root'));
      }
      box.appendChild(row);
    }
    return box;
  }
  if (d.data) {
    for (const e of d.data.entries || []) {
      const row = el('div', 'pm-row' + (e.live ? '' : ' dead'));
      if (pmLink && pmLink.rid === e.gid) row.classList.add('on');
      row.appendChild(el('span', 'pm-no', `#${e.no}`));
      const val = el('span', 'pm-val',
        (e.live ? `RID ${e.gid} · ${e.len} B · ` : '空槽 · ')
        + ((e.cols || []).join(' | ') || (e.note || '')));
      row.appendChild(val);
      if (e.live) {
        row.title = `偏移 ${e.off} · 长度 ${e.len} · RID ${e.gid} · 点一下看大字段`;
        row.addEventListener('click', () => locateRID(e.gid));
      }
      box.appendChild(row);
    }
  } else if (d.indexPage) {
    for (const e of d.indexPage.entries || []) {
      const row = el('div', 'pm-row');
      row.appendChild(el('span', 'pm-no', `#${e.i}`));
      const label = e.vals && e.vals.length ? e.vals.join(' | ') : e.key;
      const tail = d.indexPage.leaf ? `RID ${e.val}` : `子页 ${e.val}`;
      const val = el('span', 'pm-val', label + ' → ' + tail);
      row.appendChild(val);
      if (d.indexPage.leaf) {
        row.title = '点一下：跳到这一行在堆页里的位置（并看它挂的大字段）';
        row.classList.add('linkable');
        row.addEventListener('click', () => locateRID(e.val));
      } else {
        // 内部节点的一项 = 一个子页指针：点下去就是下一层
        row.title = `键 ${e.len} 字节 · 点一下下钻到子页 ${e.val}`;
        row.classList.add('linkable');
        row.addEventListener('click', () => openPage(e.val, 'child'));
      }
      box.appendChild(row);
    }
  }
  if (!box.children.length) box.appendChild(el('div', 'pm-hint', '这一页里没有条目'));
  return box;
}

function pmTextView(d) {
  const box = el('div', null);
  const runs = d.texts || [];
  if (!runs.length) box.appendChild(el('div', 'pm-hint', '这一页里没找到看起来像文本的片段'));
  for (const t of runs) {
    const row = el('div', 'pm-text');
    row.appendChild(el('span', 'off', '0x' + t.off.toString(16).padStart(4, '0')));
    row.appendChild(el('span', 's', t.text));
    box.appendChild(row);
  }
  return box;
}

// 十六进制：一页 8KB = 512 行，整页渲染（一行 16 字节），命中文本片段的行高亮。
function pmHexView(d) {
  const wrap = el('div', 'pm-hex');
  let bytes;
  try {
    const bin = atob(d.raw || '');
    bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  } catch (e) {
    wrap.textContent = '原始字节解析失败：' + e.message;
    return wrap;
  }
  const runs = (d.texts || []).map(t => [t.off, t.off + t.len]);
  const hex = '0123456789abcdef';
  const lines = [];
  for (let off = 0; off < bytes.length; off += 16) {
    let hx = '';
    let ascii = '';
    for (let i = 0; i < 16; i++) {
      const b = bytes[off + i];
      hx += b === undefined ? '   ' : hex[b >> 4] + hex[b & 15] + ' ';
      ascii += b === undefined ? ' ' : (b >= 32 && b < 127 ? String.fromCharCode(b) : '·');
    }
    lines.push(`${off.toString(16).padStart(4, '0')}  ${hx} |${ascii}|`);
  }
  const frag = document.createDocumentFragment();
  for (let i = 0; i < lines.length; i++) {
    const off = i * 16;
    const hl = runs.some(([a, b]) => off < b && off + 16 > a);
    frag.appendChild(el('div', 'ln' + (hl ? ' hl' : ''), lines[i]));
  }
  wrap.appendChild(frag);
  return wrap;
}

/* ---- 5.2.4 空间地图的整体切换与控件 ---- */

function applyRailWidth() {
  if (!monEls.mapRail) return;
  const w = Math.max(MAP_RAIL_MIN, Math.min(MAP_RAIL_MAX, mapRailW || MAP_RAIL_DEFAULT));
  monEls.mapRail.style.width = `${w}px`;
}

function renderMap() {
  if (!monEls.mapTree || monPageTab !== 'map') return;
  const l2 = mapLevel === 'table';
  monEls.mapBack.classList.toggle('hidden', !l2);
  monEls.mapGroup.classList.toggle('hidden', l2);
  monEls.mapJump.classList.toggle('hidden', !l2);
  monEls.mapFiles.classList.toggle('hidden', !l2 || !pmSel.table);
  monEls.mapTree.classList.toggle('hidden', l2);
  monEls.pmGrid.classList.toggle('hidden', !l2);
  renderZoomHud();
  renderCrumbs();

  if (!l2) {
    if (monEls.mapFiles) monEls.mapFiles.innerHTML = '';
    if (monEls.pmMore) monEls.pmMore.classList.add('hidden');
    renderTreemap();
    renderRailDb();
    renderMapLegend();
    const sp = (spaceData && spaceData.space) || {};
    const total = (sp.dataBytes || 0) + (sp.indexBytes || 0) + (sp.lobBytes || 0) + (sp.walBytes || 0);
    const n = ((spaceData && spaceData.tables) || []).length;
    const noSnap = ((spaceData && spaceData.tables) || []).filter(t => !(t.bytes > 0)).length;
    if (monEls.mapNote) {
      monEls.mapNote.textContent = `${n} 张表 · 合计 ${fmtBytes(total)}`
        + (noSnap ? ` · ${noSnap} 张还没落过盘（不在图上）` : '')
        + ' · 面积 = 字节 · 滚轮缩放 · 拖动平移';
    }
    return;
  }

  renderFileBar();
  if (pmMapMatches()) {
    renderPageMap();
  } else {
    monEls.pmGrid.innerHTML = '';
    if (monEls.pmLegend) monEls.pmLegend.innerHTML = '';
    if (monEls.pmMore) monEls.pmMore.classList.add('hidden');
    if (monEls.mapNote) monEls.mapNote.textContent = '正在扫页头…';
  }
}

function renderMapLegend() {
  if (!monEls.pmLegend) return;
  monEls.pmLegend.innerHTML = '';
  const walOnly = mapGroup === 'file';
  const parts = walOnly
    ? [['s-data', '数据'], ['s-index', '索引'], ['s-lob', '大字段']]
    : [['s-data', '数据'], ['s-index', '索引'], ['s-lob', '大字段']];
  for (const [cls, label] of parts) {
    const item = el('span', 'space-item');
    item.appendChild(el('span', `space-dot ${cls}`));
    item.appendChild(el('span', null, label));
    monEls.pmLegend.appendChild(item);
  }
  const wal = el('span', 'space-item');
  wal.appendChild(el('span', 'space-dot s-wal'));
  wal.appendChild(el('span', null, 'WAL'));
  monEls.pmLegend.appendChild(wal);
}

// 从「存储」页的空间表点过来：直接进那张表的页地图。
function gotoMap(table) {
  mapLevel = 'table';
  mapSelTable = table || '';
  pmSel = { table: table || '', kind: 'data', index: '' };
  pmWin = { from: 0, limit: 0 };
  pmMap = null;
  pmOpen = -1; pmDetail = null; pmLink = null;
  setMonPage('map');
  if (pmSel.table) {
    railHint('点左边任意一格，看这一页的结构、文本和字节。');
    loadPageMap(false);
  }
}

async function refreshMap() {
  pmCache.clear();
  resetMapZoom();
  await loadSpace();
  if (mapLevel === 'table') await loadPageMap(false);
  else renderMap();
}

if (monEls.mapBack) monEls.mapBack.addEventListener('click', backToDb);
if (monEls.mapRefresh) monEls.mapRefresh.addEventListener('click', refreshMap);
if (monEls.pmMore) monEls.pmMore.addEventListener('click', () => loadPageMap(true));
if (monEls.pmVac) {
  monEls.pmVac.addEventListener('click', () => {
    if (!pmSel.table) return;
    // 只填语句、不执行：VACUUM 是运维动作（会锁表、写脏页、fsync），该由人按下执行
    editor.append(`VACUUM ${quoteIdent(pmSel.table)};`);
    toggleMonitor(false);
    toast('已填入编辑器，确认后再点执行（VACUUM 整理整张表，不重排 RID）', false, 6000);
  });
}
if (monEls.mapGroup) {
  monEls.mapGroup.addEventListener('click', e => {
    const b = e.target.closest('button[data-group]');
    if (!b) return;
    mapGroup = b.dataset.group;
    for (const x of monEls.mapGroup.querySelectorAll('button')) {
      x.classList.toggle('on', x.dataset.group === mapGroup);
    }
    resetMapZoom();     // 换了分组就是另一张图，缩放没有意义
    renderTreemap();
    renderMapLegend();
  });
}
if (monEls.mapJump) {
  monEls.mapJump.addEventListener('keydown', e => {
    if (e.key !== 'Enter') return;
    const n = parseInt(e.target.value, 10);
    if (!Number.isFinite(n) || n < 0) return;
    e.target.value = '';
    const total = (pmMap && pmMap.total) || 0;
    if (total && n >= total) {
      if (monEls.mapNote) monEls.mapNote.textContent = `这个文件只有 ${total} 页（0 ~ ${total - 1}）`;
      return;
    }
    if (monEls.pmGrid && monEls.pmGrid.querySelector(`.pm-c[data-no="${n}"]`)) openPage(n);
    else if (monEls.mapNote) monEls.mapNote.textContent = `第 ${n} 页还没画出来（点「继续扫描」）`;
  });
}

/* ---- 交互：滚轮缩放（滑过去）+ 拖动平移（松手带惯性）+ 按钮 ---- */

let inertiaRaf = 0;
let inertiaActive = false;
let inertiaGen = 0;

function stopInertia() {
  inertiaGen++;
  if (inertiaRaf) cancelAnimationFrame(inertiaRaf);
  inertiaRaf = 0;
  inertiaActive = false;
}

// 松手后的滑行：速度指数衰减；位置顶到边界就提前收工，别空转。
function runInertia(vx, vy, applyDelta) {
  if (REDUCED_MOTION) return;
  if (Math.abs(vx) < 0.05 && Math.abs(vy) < 0.05) return;
  stopInertia();
  inertiaActive = true;
  const gen = inertiaGen;
  let last = performance.now();
  const step = now => {
    if (gen !== inertiaGen) return;
    const dt = Math.min(32, Math.max(1, now - last));
    last = now;
    const decay = Math.pow(0.9, dt / 16);
    vx *= decay;
    vy *= decay;
    if (Math.abs(vx) < 0.03 && Math.abs(vy) < 0.03) {
      inertiaRaf = 0;
      inertiaActive = false;
      return;
    }
    applyDelta(vx * dt, vy * dt);
    if (gen === inertiaGen) inertiaRaf = requestAnimationFrame(step);
  };
  inertiaRaf = requestAnimationFrame(step);
}

// 速度采样：取最近几次移动的平均速度，单帧抖动不会把图甩飞。
function makeTracker() {
  let pts = [];
  return {
    reset(x, y) { pts = [{ x, y, t: performance.now() }]; },
    add(x, y) {
      pts.push({ x, y, t: performance.now() });
      if (pts.length > 5) pts.shift();
    },
    velocity() {
      if (pts.length < 2) return { vx: 0, vy: 0 };
      const a = pts[0], b = pts[pts.length - 1];
      const dt = b.t - a.t;
      if (dt <= 0) return { vx: 0, vy: 0 };
      const cap = 3;   // px/ms：甩得再猛也就这么多
      return {
        vx: Math.max(-cap, Math.min(cap, (b.x - a.x) / dt)),
        vy: Math.max(-cap, Math.min(cap, (b.y - a.y) / dt)),
      };
    },
  };
}

let treeSuppressClick = false;
if (monEls.mapTree) {
  const box = monEls.mapTree;
  const track = makeTracker();

  box.addEventListener('wheel', e => {
    if (monPageTab !== 'map' || mapLevel !== 'db') return;
    e.preventDefault();
    wheelZoom(e);
  }, { passive: false });

  let drag = null;
  box.addEventListener('pointerdown', e => {
    if (mapLevel !== 'db' || e.button !== 0) return;
    // 滑行中按一下：先让图停住，并且吞掉这次点击（地图就是这么处理的），
    // 否则惯性还没停，顺手一点就选中/进了别的块。
    if (inertiaActive) {
      stopInertia();
      treeSuppressClick = true;
      // 别用 setTimeout(0)：click 是独立任务，0ms 的定时器可能先跑掉，
      // 标记被清了，这一下就变成「顺手选中了一块」（实测复现）。留 400ms 的窗口。
      setTimeout(() => { treeSuppressClick = false; }, 400);
      return;
    }
    if (mapZoom <= 1) return;
    drag = { sx: e.clientX, sy: e.clientY, px: tvPan.x, py: tvPan.y, moved: false };
    track.reset(e.clientX, e.clientY);
    try { box.setPointerCapture(e.pointerId); } catch (_) { /* 老浏览器 */ }
  });
  box.addEventListener('pointermove', e => {
    if (!drag) return;
    const dx = e.clientX - drag.sx, dy = e.clientY - drag.sy;
    if (!drag.moved && Math.abs(dx) + Math.abs(dy) < 5) return;
    if (!drag.moved) {
      drag.moved = true;
      box.classList.add('panning');
    }
    track.add(e.clientX, e.clientY);
    tvPan.x = drag.px + dx;
    tvPan.y = drag.py + dy;
    clampTreePan(box.clientWidth, box.clientHeight);
    applyTreePan();
  });
  const endDrag = () => {
    if (!drag) return;
    const moved = drag.moved;
    const v = track.velocity();
    drag = null;
    box.classList.remove('panning');
    if (!moved) return;
    // 拖完浏览器还会补一个 click：别让它顺手选中或双击进表
    treeSuppressClick = true;
    setTimeout(() => { treeSuppressClick = false; }, 400);
    runInertia(v.vx, v.vy, (dx, dy) => {
      const bx = tvPan.x, by = tvPan.y;
      tvPan.x += dx;
      tvPan.y += dy;
      clampTreePan(box.clientWidth, box.clientHeight);
      applyTreePan();
      if (tvPan.x === bx && tvPan.y === by) stopInertia();  // 顶到边界就别空转
    });
  };
  box.addEventListener('pointerup', endDrag);
  box.addEventListener('pointercancel', endDrag);
  // 捕获阶段拦：格子自己的 click 在冒泡阶段
  box.addEventListener('click', e => {
    if (treeSuppressClick) {
      treeSuppressClick = false;   // 只吞这一下
      e.stopPropagation();
      e.preventDefault();
    }
  }, true);
}

let gridSuppressClick = false;
if (monEls.pmGrid) {
  const g = monEls.pmGrid;
  const track = makeTracker();

  g.addEventListener('wheel', e => {
    if (monPageTab !== 'map' || mapLevel !== 'table') return;
    e.preventDefault();   // 一格一页的网格里没有「滚轮翻页」，翻页靠拖动和滚动条
    wheelZoom(e);
  }, { passive: false });

  let gdrag = null;
  g.addEventListener('pointerdown', e => {
    if (mapLevel !== 'table' || e.button !== 0) return;
    if (inertiaActive) {
      stopInertia();
      gridSuppressClick = true;
      setTimeout(() => { gridSuppressClick = false; }, 400);
      return;
    }
    gdrag = { sx: e.clientX, sy: e.clientY, sl: g.scrollLeft, st: g.scrollTop, moved: false };
    track.reset(e.clientX, e.clientY);
  });
  g.addEventListener('pointermove', e => {
    if (!gdrag) return;
    const dx = e.clientX - gdrag.sx, dy = e.clientY - gdrag.sy;
    if (!gdrag.moved && Math.abs(dx) + Math.abs(dy) < 5) return;
    if (!gdrag.moved) {
      gdrag.moved = true;
      g.classList.add('panning');
    }
    track.add(e.clientX, e.clientY);
    g.scrollLeft = gdrag.sl - dx;
    g.scrollTop = gdrag.st - dy;
  });
  const endGridDrag = () => {
    if (!gdrag) return;
    const moved = gdrag.moved;
    const v = track.velocity();
    gdrag = null;
    g.classList.remove('panning');
    if (!moved) return;
    gridSuppressClick = true;
    setTimeout(() => { gridSuppressClick = false; }, 400);
    // 内容位移与指针位移反向，所以速度取负
    runInertia(-v.vx, -v.vy, (dx, dy) => {
      const sl = g.scrollLeft, st = g.scrollTop;
      g.scrollLeft = sl + dx;
      g.scrollTop = st + dy;
      if (g.scrollLeft === sl && g.scrollTop === st) stopInertia();
    });
  };
  g.addEventListener('pointerup', endGridDrag);
  g.addEventListener('pointercancel', endGridDrag);
  g.addEventListener('click', e => {
    if (gridSuppressClick) {
      gridSuppressClick = false;   // 只吞这一下
      e.stopPropagation();
      e.preventDefault();
    }
  }, true);
}

if (monEls.mapZoomIn) monEls.mapZoomIn.addEventListener('click', () => setMapZoom(zoomTarget * 1.5, null));
if (monEls.mapZoomOut) monEls.mapZoomOut.addEventListener('click', () => setMapZoom(zoomTarget / 1.5, null));
if (monEls.mapZoomReset) {
  monEls.mapZoomReset.addEventListener('click', () => {
    resetMapZoom();
    if (mapLevel === 'table') renderPageMap();
    else renderTreemap();
  });
}

// 右栏拖宽：认在 localStorage，重开面板还是这个宽度。
(function initRailDrag() {
  const grip = monEls.mapGrip, rail = monEls.mapRail, body = monEls.mapBody;
  if (!grip || !rail || !body) return;
  let startX = 0, startW = 0, dragging = false;
  grip.addEventListener('pointerdown', e => {
    dragging = true;
    startX = e.clientX;
    startW = rail.getBoundingClientRect().width;
    grip.classList.add('drag');
    grip.setPointerCapture(e.pointerId);
    e.preventDefault();
  });
  grip.addEventListener('pointermove', e => {
    if (!dragging) return;
    const limit = Math.max(MAP_RAIL_MIN, Math.min(MAP_RAIL_MAX, body.clientWidth - 320));
    const w = Math.max(MAP_RAIL_MIN, Math.min(limit, startW - (e.clientX - startX)));
    rail.style.width = `${w}px`;
    mapRailW = w;
  });
  const stop = () => {
    if (!dragging) return;
    dragging = false;
    grip.classList.remove('drag');
    try { localStorage.setItem('godb.mapRailW', String(Math.round(mapRailW))); } catch (_) { /* 隐私模式 */ }
    if (mapLevel === 'table') renderPageMap();
    else renderTreemap();
  };
  grip.addEventListener('pointerup', stop);
  grip.addEventListener('pointercancel', stop);
})();

// 窗口尺寸变了要重铺：格子大小和树图面积都是按画布算的。
let mapResizeTimer = 0;
window.addEventListener('resize', () => {
  if (monPageTab !== 'map') return;
  clearTimeout(mapResizeTimer);
  mapResizeTimer = setTimeout(() => {
    if (mapLevel === 'table') renderPageMap();
    else renderTreemap();
  }, 150);
});

/* ---- 5.1 详情：点一行看「到底慢在哪」 ---- */

let slowDetail = null; // { kind: 'sql'|'tx', row, at }

function statCard(k, v, cls, wide) {
  const card = el('div', 'sm-stat' + (wide ? ' wide' : ''));
  card.appendChild(el('div', 'sm-stat-k', k));
  card.appendChild(el('div', 'sm-stat-v' + (cls ? ' ' + cls : ''), v));
  return card;
}

// 只有查询能 EXPLAIN（godb 的限制）：写语句给了按钮点了也是报错，不如不给。
function explainableSQL(s) {
  const t = String(s || '').trim().replace(/^\(+/, '').toUpperCase();
  return t.startsWith('SELECT') || t.startsWith('WITH') || t.startsWith('VALUES');
}

function openSlowDetail(kind, r) {
  if (!r) return;
  const m = monData;
  slowDetail = { kind, row: r, at: m && m.nowMs ? m.nowMs : Date.now() };

  const stats = document.getElementById('smStats');
  const sqlBox = document.getElementById('smSQL');
  const sqlHint = document.getElementById('smSQLHint');
  const sampleWrap = document.getElementById('smSampleWrap');
  const sampleBox = document.getElementById('smSample');
  const planWrap = document.getElementById('smPlanWrap');
  const planBox = document.getElementById('smPlan');
  const planHint = document.getElementById('smPlanHint');
  const hint = document.getElementById('smHint');
  stats.innerHTML = '';
  sqlBox.textContent = '';
  sampleBox.textContent = '';
  planBox.textContent = '';
  planHint.textContent = '';
  hint.textContent = '';
  document.getElementById('smDetHead').innerHTML = '';
  document.getElementById('smDetBody').innerHTML = '';
  document.getElementById('smDetPager').innerHTML = '';
  document.getElementById('smDetailHint').textContent = '';

  // 「多久以前」按快照时刻算，不用 Date.now()：前后端时钟可能差几秒，
  // 混用会出现「3 秒前发生的，显示成 2 秒前」。
  const agoMs = v => (slowDetail.at && v ? Math.max(0, slowDetail.at - v) : 0);

  if (kind === 'sql') {
    document.getElementById('smTitle').textContent = '慢 SQL 详情';
    sqlHint.textContent = ' 参数已换成 ?，同结构的执行合并成这一行';
    sqlBox.textContent = r.sql || '—';
    const sample = r.sample || '';
    sampleWrap.classList.toggle('hidden', !sample || sample === r.sql);
    sampleBox.textContent = sample;

    stats.appendChild(statCard('执行次数', r.running ? '执行中' : fmtCount(r.n)));
    stats.appendChild(statCard('累计耗时', fmtNs(r.totalNs)));
    stats.appendChild(statCard('平均', r.running ? '—' : fmtNs(r.avgNs)));
    stats.appendChild(statCard('最慢一次', fmtNs(r.maxNs), r.maxNs / 1e6 >= 200 ? 'warn' : ''));
    if (!r.running) {
      stats.appendChild(statCard('最快一次', fmtNs(r.minNs)));
      stats.appendChild(statCard('首次执行', fmtAgo(agoMs(r.firstMs))));
      stats.appendChild(statCard('最近执行', fmtAgo(agoMs(r.lastMs))));
    }
    stats.appendChild(statCard('涉及表', (r.tables || []).join(', ') || '—'));
    stats.appendChild(statCard('读写', r.write ? '写' : '读'));

    // EXPLAIN 得用原文：归一化后的 ? 直接拿去跑是语法错误
    const canExplain = !r.write && !r.running && explainableSQL(sample || r.sql);
    document.getElementById('btnSlowExplain').classList.toggle('hidden', !canExplain);
    hint.textContent = r.running
      ? '这条还在执行，明细要等它结束之后才有。'
      : '同一个结构只占一行统计，执行明细在下面 —— 看「时刻」能分辨是偶发还是持续。';
  } else {
    document.getElementById('smTitle').textContent = '慢事务详情';
    document.getElementById('btnSlowExplain').classList.add('hidden');
    sqlHint.textContent = ' 事务按「涉及的表集合 + 读写」分组';
    sqlBox.textContent = (r.write ? '写事务' : '只读事务') + ' · ' +
      ((r.tables || []).join(', ') || '(没有碰表)');
    sampleWrap.classList.add('hidden');

    stats.appendChild(statCard('提交次数', fmtCount(r.n)));
    stats.appendChild(statCard('累计时长', fmtMs(r.totalMs)));
    stats.appendChild(statCard('平均', fmtMs(r.avgMs)));
    stats.appendChild(statCard('最长一次', fmtMs(r.maxMs), r.maxMs >= 3000 ? 'warn' : ''));
    stats.appendChild(statCard('最短一次', fmtMs(r.minMs)));
    stats.appendChild(statCard('首次出现', fmtAgo(agoMs(r.firstMs))));
    stats.appendChild(statCard('最近一次', fmtAgo(agoMs(r.lastMs))));
    hint.textContent = '时长是从 BEGIN 到 COMMIT/ROLLBACK 的总时间，含等锁和空闲 —— ' +
      '「挂起不提交」也会记在这里。';
  }

  document.getElementById('slowModal').classList.remove('hidden');
  loadSlowDetail(kind, kind === 'sql' ? r.sql : r.key);
}

/* ---- 5.2 明细：点开之后才去拿 ---- */
const SM_PAGE = 10;
let smDetail = null; // { kind, key, rows, page }

async function loadSlowDetail(kind, key) {
  const hint = document.getElementById('smDetailHint');
  smDetail = { kind, key, rows: [], page: 0 };
  hint.textContent = ' 加载中…';

  let data = null;
  try {
    const res = await fetch('/api/monitor/detail', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ kind, key }),
    });
    data = await res.json();
    if (!res.ok) {
      hint.textContent = ' ' + ((data && data.error) || '拿不到明细');
      return;
    }
  } catch (e) {
    hint.textContent = ' 拿不到明细（连接断开）';
    return;
  }
  // 拉的过程中用户可能已经点了别的一行
  if (!smDetail || smDetail.key !== key) return;

  smDetail.rows = data.details || [];
  // 计划只留最近一次慢于 5ms 的那份，比列表里每次执行都存计划省得多
  if (data.plan && data.plan.length) {
    document.getElementById('smPlan').textContent = data.plan.join('\n');
    document.getElementById('smPlanHint').textContent = '（最近一次慢于 5ms 的执行的计划）';
    document.getElementById('smPlanWrap').classList.remove('hidden');
  }
  document.getElementById('smDetCap').textContent = String(smDetail.rows.length);
  hint.textContent = smDetail.rows.length ? ' 按耗时降序' : ' 还没有明细';
  renderSmDetail();
}

function renderSmDetail() {
  if (!smDetail) return;
  const head = document.getElementById('smDetHead');
  const body = document.getElementById('smDetBody');
  const pager = document.getElementById('smDetPager');
  head.innerHTML = '';
  body.innerHTML = '';
  pager.innerHTML = '';

  const isSQL = smDetail.kind === 'sql';
  const cols = isSQL
    ? [['c-num', '耗时'], ['c-num', '扫描'], ['c-num', '返回'], ['c-sess', '会话'], ['c-num', '时刻']]
    : [['c-num', '时长'], ['c-num', '语句数'], ['c-sess', '会话'], ['c-num', '时刻']];
  for (const pair of cols) head.appendChild(el('th', pair[0], pair[1]));

  const rows = smDetail.rows;
  const pages = Math.max(1, Math.ceil(rows.length / SM_PAGE));
  if (smDetail.page > pages - 1) smDetail.page = pages - 1;
  if (smDetail.page < 0) smDetail.page = 0;
  const start = smDetail.page * SM_PAGE;
  const at = slowDetail ? slowDetail.at : Date.now();

  rows.slice(start, start + SM_PAGE).forEach(d => {
    const tr = el('tr');
    if (isSQL) {
      tr.appendChild(el('td', 'c-num', fmtNs(d.tookNs)));
      tr.appendChild(el('td', 'c-num', d.scanned > 0 ? fmtCount(d.scanned) : '—'));
      const out = d.rows > 0 ? d.rows : (d.affected > 0 ? -d.affected : 0);
      tr.appendChild(el('td', 'c-num', out === 0 ? '—' : fmtCount(Math.abs(out))));
    } else {
      tr.appendChild(el('td', 'c-num', fmtMs(d.durMs)));
      tr.appendChild(el('td', 'c-num', fmtCount(d.stmts || 0)));
    }
    tr.appendChild(el('td', 'c-sess mono', sessionShort(d.session)));
    tr.appendChild(el('td', 'c-num', d.atMs ? fmtAgo(Math.max(0, at - d.atMs)) : '—'));
    body.appendChild(tr);
  });

  if (rows.length > SM_PAGE) {
    pager.appendChild(el('span', 'pg-info',
      `第 ${smDetail.page + 1}/${pages} 页 · 共 ${rows.length} 次`));
    const mk = (label, disabled, delta) => {
      const b = el('button', 'pg-btn', label);
      b.type = 'button';
      b.disabled = disabled;
      b.addEventListener('click', () => {
        smDetail.page += delta;
        renderSmDetail();
      });
      pager.appendChild(b);
    };
    mk('‹ 上一页', smDetail.page <= 0, -1);
    mk('下一页 ›', smDetail.page >= pages - 1, +1);
  }
}

function closeSlowDetail() {
  document.getElementById('slowModal').classList.add('hidden');
  smDetail = null;
}

// 「3 分钟前」这类相对时间：详情里比绝对时间更好读。
// 每行耗时：小到 0.001ms 时改报微秒 —— 一律 toFixed(2) 会全变成 0.00，
// 而「每行 0.8µs」和「每行 0.05µs」是可以拿来对比的。
function fmtPerRow(tookMs, rows) {
  const per = tookMs / rows;
  if (per >= 1) return per.toFixed(1) + ' ms';
  if (per >= 0.01) return per.toFixed(2) + ' ms';
  if (per >= 0.00001) return (per * 1000).toFixed(1) + ' µs';
  return '<0.01 µs';
}

function fmtAgo(ms) {
  if (ms < 1000) return '刚刚';
  if (ms < 60000) return Math.round(ms / 1000) + ' 秒前';
  if (ms < 3600000) return Math.round(ms / 60000) + ' 分钟前';
  return Math.round(ms / 3600000) + ' 小时前';
}

function slowDetailSQL() {
  if (!slowDetail) return '';
  const r = slowDetail.row;
  return r.sample || r.sql || '';
}

document.getElementById('btnSlowDone').addEventListener('click', closeSlowDetail);
document.getElementById('btnSlowClose').addEventListener('click', closeSlowDetail);
document.getElementById('btnSlowEditor').addEventListener('click', () => {
  const sql = slowDetailSQL();
  if (!sql) return;
  editor.value = sql;
  closeSlowDetail();
  toggleMonitor(false);
});
document.getElementById('btnSlowExplain').addEventListener('click', () => {
  const sql = slowDetailSQL();
  if (!sql) return;
  closeSlowDetail();
  explainSQL(sql);
});

/* ---- 6. 超时开关 ---- */

const TIMEOUT_FIELDS = [
  { key: 'slowSqlSec', name: '慢 SQL 超时', tip: '单条语句跑超过它就回滚所在事务（引擎不支持中途打断，是跑完再回滚）' },
  { key: 'slowTxIdleSec', name: '慢事务超时', tip: '事务空闲（距最后一条 SQL）超过它就回滚，兜住「SQL 都快但不提交」' },
  { key: 'lockWaitSec', name: '等锁超时', tip: '等表锁超过它放弃整个事务；不限时只靠死锁检测兜底' },
  { key: 'queueWaitSec', name: '排队超时', tip: '排队等执行槽位超过它就快速失败（背压）' },
];

function renderTimeouts(t) {
  // 只在第一次构建结构，之后只refresh 状态文字：每 2 秒重建输入框会把
  // 正在输入的数字和光标一起冲掉。
  if (!monTimeoutBuilt) {
    monEls.timeouts.innerHTML = '';
    for (const f of TIMEOUT_FIELDS) {
      const row = el('div', 'to-row');
      row.appendChild(el('span', 'to-name', f.name)).title = f.tip;

      const inp = el('input', 'to-input');
      inp.type = 'number';
      inp.min = '0';
      inp.max = '86400';
      inp.step = '1';
      inp.placeholder = '不限';
      inp.id = 'to-' + f.key;
      inp.setAttribute('aria-label', f.name + '（秒）');
      inp.addEventListener('input', () => { monEls.timeoutHint.textContent = ''; });
      row.appendChild(inp);

      row.appendChild(el('span', 'to-unit', '秒'));
      row.appendChild(el('span', 'to-state', ''));
      monEls.timeouts.appendChild(row);
    }
    monTimeoutBuilt = true;
  }
  if (monSavingTimeouts) return; // 保存中不要覆盖用户刚输入的值
  for (const f of TIMEOUT_FIELDS) {
    const inp = document.getElementById('to-' + f.key);
    if (!inp) continue;
    const v = t[f.key] || 0;
    // 用户正在改这一项时不要抢他的输入
    if (document.activeElement !== inp) inp.value = v > 0 ? String(v) : '';
    const row = inp.parentNode;
    const st = row.querySelector('.to-state');
    st.textContent = v > 0 ? '已开启' : '⚠ 不限';
    st.className = 'to-state ' + (v > 0 ? 'on' : 'off');
  }
}

async function saveTimeouts() {
  if (monSavingTimeouts) return;
  const body = {};
  for (const f of TIMEOUT_FIELDS) {
    const inp = document.getElementById('to-' + f.key);
    const raw = inp ? parseInt(inp.value, 10) : 0;
    const v = isNaN(raw) || raw < 0 ? 0 : Math.min(raw, 86400);
    body[f.key] = v;
  }
  monSavingTimeouts = true;
  monEls.timeoutHint.textContent = '保存中…';
  try {
    const r = await api('/api/monitor/timeouts', body);
    if (r && r.error) {
      monEls.timeoutHint.textContent = r.error;
      return;
    }
    monEls.timeoutHint.textContent = r && r.persisted
      ? '已保存到 config.json 并立即生效'
      : '已生效（本次运行有效，没有配置文件可写）';
    if (monData) monData.timeouts = body;
    renderTimeouts(body);
    toast('超时设置已应用');
  } catch (e) {
    monEls.timeoutHint.textContent = '保存失败：' + e.message;
  } finally {
    monSavingTimeouts = false;
  }
}

function sessionShort(id) {
  if (!id) return '?';
  return id.length > 6 ? id.slice(0, 6) : id;
}

/* ---------------- 事务状态 ---------------- */

let heartbeat = null;

function updateTx(tx) {
  if (!tx) return;
  txActive = !!tx.active;
  if (tx.active) {
    // 事务打开期间定时心跳，避免被服务端当作“遗弃事务”回收
    if (!heartbeat) {
      heartbeat = setInterval(() => { api('/api/schema').catch(() => {}); }, 25000);
    }
  } else if (heartbeat) {
    clearInterval(heartbeat);
    heartbeat = null;
  }
  if (tx.active) {
    txBar.classList.remove('hidden');
    if (tx.aborted) {
      txBar.classList.add('aborted');
      txText.textContent = '事务已中止（语句出错），只能回滚';
      txPill.textContent = '事务已中止';
      txPill.className = 'pill pill-aborted';
      document.getElementById('btnCommit').classList.add('hidden');
    } else {
      txBar.classList.remove('aborted');
      const held = (tx.held || []).join('、');
      txText.textContent = `事务进行中 · 已修改 ${tx.changes} 行（未提交）` + (held ? ` · 持锁 ${held}` : '');
      txPill.textContent = '事务中 · ' + tx.changes + ' 行';
      txPill.className = 'pill pill-active';
      document.getElementById('btnCommit').classList.remove('hidden');
    }
    // 事务打开是「有事发生」，药丸必须露出来（它挂着持锁数、未提交行数）
    txPill.classList.remove('hidden');
  } else {
    txBar.classList.add('hidden');
    // 「空闲」是默认状态，顶栏圆点绿色就等于说完了，留着只是占地方。
    // 药丸只在真的有事（事务中 / 已中止）时才出现。
    txPill.textContent = '空闲';
    txPill.className = 'pill pill-idle';
    txPill.classList.add('hidden');
  }
  lastTx = { active: !!tx.active, aborted: !!tx.aborted, changes: tx.changes || 0 };
  syncTopDot();
}

async function txAction(action) {
  const data = await api('/api/tx', { action });
  renderResults(data);
  updateTx(data.tx);
  await loadSchema();
}

/* ---------------- 事件绑定 ---------------- */

document.getElementById('btnRun').addEventListener('click', () => {
  if (busy) { stopRun(); return; }
  run();
});
// 清空编辑器。CodeMirror 接管之后直接改 textarea.value 是没用的 ——
// CM 会把自己的内容同步回去，看着像「点了没反应」。必须走 cm.setValue。
function clearEditor() {
  if (cm) cm.setValue('');
  else editor.value = '';
  localStorage.removeItem('godb.sql');
  autoSize();
  if (cm) cm.focus(); else editor.focus();
}

document.getElementById('btnExplain').addEventListener('click', () => run('explain'));
document.getElementById('btnProbe').addEventListener('click', () => run('probe'));
// 搜索表名：图标按钮展开输入框，边打边过滤；Esc 收起并清空。
document.getElementById('btnTableSearch').addEventListener('click', () => {
  const sidebar = document.querySelector('.sidebar');
  const wrap = document.getElementById('sbSearchWrap');
  const on = !sidebar.classList.contains('searching');
  sidebar.classList.toggle('searching', on);
  wrap.classList.toggle('hidden', !on);
  if (on) {
    document.getElementById('sbSearch').focus();
    document.getElementById('sbSearch').select();
  } else {
    setSchemaQuery('');
  }
});

function setSchemaQuery(q) {
  schemaQuery = q;
  document.getElementById('sbSearch').value = q;
  const sb = document.querySelector('.sidebar');
  if (!q) {
    sb.classList.remove('searching');
    document.getElementById('sbSearchWrap').classList.add('hidden');
  }
  renderSchema(lastSchemaTables);
}

document.getElementById('sbSearch').addEventListener('input', ev => {
  schemaQuery = ev.target.value;
  renderSchema(lastSchemaTables);
});
document.getElementById('sbSearch').addEventListener('keydown', ev => {
  if (ev.key === 'Escape') {
    ev.stopPropagation();
    setSchemaQuery('');
  }
});
document.getElementById('sbSearchClear').addEventListener('click', () => {
  setSchemaQuery('');
  document.getElementById('sbSearch').focus();
});

document.getElementById('btnRefresh').addEventListener('click', loadSchema);
document.getElementById('btnMonitor').addEventListener('click', () => {
  const wasOpen = monOpen;
  toggleMonitor();
  // 顶栏 badge 在跳 = 有基准在跑。这时点「监控」多半就是想看它跑到哪了，
  // 直接落到基准页，省得进去再找一个 Tab。
  if (!wasOpen && monOpen && benchRunning) setMonPage('bench');
});
// 回工作台 = 回到编辑器：监控面板和设置弹窗一起收，焦点还给编辑器。
// 设置里有没保存的改动时交给 closeSettings 自己拦（它会弹确认），别抢焦点。
// （「首页」是总览大屏，见下面的 goOverview；这个函数只管工作台那页的按钮。）
function goWork() {
  // 先问设置页（有未保存改动时它可能拒绝关闭），确认真关了再动别的 ——
  // 原来是先关监控再问，用户选「不关」就会留下「监控关了、设置还开着」的中间态。
  if (!settingsPanel.classList.contains('hidden')) {
    closeSettings();
    if (!settingsPanel.classList.contains('hidden')) return;
  }
  closeHome();
  toggleMonitor(false);
  toggleER(false);
  editor.focus();
}
document.getElementById('btnHome').addEventListener('click', goWork);

// 回**首页**（总览大屏）：顶栏「总览」和左上角 LOGO / GoDB 字标共用这一个动作。
// 不能直接调 openHome()：监控和模型图是 fixed 覆盖层，它们盖着的时候 homeOpen
// 还是 true，openHome 开头的 `if (homeOpen) return` 会把它挡掉，表现就是「点了
// 没反应、监控还开着」——「总览」按钮有时点不动就是这个原因（从总览点进监控，
// homeOpen 仍是 true）。所以这里统一按「先收掉覆盖层，再确保首页在最前」来写。
function goOverview() {
  if (!settingsPanel.classList.contains('hidden')) {
    closeSettings();
    if (!settingsPanel.classList.contains('hidden')) return; // 用户选了「不关」
  }
  if (!homeOpen) { openHome(); return; } // openHome 自己会收监控 / 模型图
  if (monOpen) toggleMonitor(false);
  if (erOpen) toggleER(false);
  syncTopNav();
}
document.getElementById('btnOverview').addEventListener('click', goOverview);
document.getElementById('btnHomeToMonitor').addEventListener('click', () => {
  closeHome();
  toggleMonitor(true);
});

/* ---------------- 总览（大屏） ----------------
   数据库大部分时间是安稳的，这一页只回答一个问题：现在能不能走开。
   所以只有四层 —— 状态条、三个数字、四张走势、一句话结论。证据（锁明细、
   慢 SQL、页地图、逐表空间）全在监控里，点右下角过去。

   数据复用 pollMonitor 那一路：全局 2 秒一次 /api/monitor，这里只负责画。
   不另开定时器 —— 两路轮询不只是多一份开销，数字还会差半个周期，
   同一块屏上两个地方显示同一个 QPS 却对不上，是最难解释的那种 bug。 */

const homeEls = {
  panel: document.getElementById('homePanel'),
  dot: document.getElementById('homeDot'),
  db: document.getElementById('homeDB'),
  ver: document.getElementById('homeVer'),
  state: document.getElementById('homeState'),
  score: document.getElementById('homeScore'),
  scoreVal: document.getElementById('homeScoreVal'),
  scoreArc: document.getElementById('homeScoreArc'),
  scoreGrade: document.getElementById('homeScoreGrade'),
  scoreTip: document.getElementById('homeScoreTip'),
  scoreHist: document.getElementById('homeScoreHist'),
  histLine: document.getElementById('hsHistLine'),
  histDot: document.getElementById('hsHistDot'),
  histArea: document.getElementById('hsHistArea'),

  histRef: document.getElementById('hsHistRef'),
  uptime: document.getElementById('homeUptime'),
  clock: document.getElementById('homeClock'),
  kpis: document.getElementById('homeKpis'),
  chartRate: document.getElementById('homeChartRate'),
  chartIO: document.getElementById('homeChartIO'),
  chartMem: document.getElementById('homeChartMem'),
  chartCPU: document.getElementById('homeChartCPU'),
  // 一句话结论（左）/ 健康球 / 累计数（右）在同一行 —— 原来这三样是
  // 「球单独一行 + 结论条贴在页面底部」，球两侧空一大片，底部白占 46px。
  hero: document.getElementById('homeHero'),
  heroTitle: document.getElementById('heroTitle'),
  heroSub: document.getElementById('heroSub'),
  heroMeta: document.getElementById('heroMeta'),
};

// 三个数字：只有「请求卡在流水线哪一段」这一段。
//
// 原来还有 QPS / 内存 / 带宽三格，但**下面的走势里本来就有**
// （请求图 QPS + 连接、存储 I/O 图 带宽 + 读 + 写、还有 CPU 和内存各一张）——
// 同一份数据在屏幕上下各说一遍，
// 上面那一排反而把「现在堵在哪」这个唯一要秒读的东西稀释了。
// 走势回答「趋势」，这三格回答「此刻」，分工清楚。
//
// 顺序按**一个请求的行走路线**排：排队（等执行槽位）→ 等待锁 → 执行中。
// 执行中是流水线的**末端**，放在最前面会把因果读反（看起来像「先执行、再排队」）。
//
// level 只在异常时返回非空 —— 正常时三个数字是同一种白。监控面板满屏彩色
// 是因为它专门用来看异常；总览反过来，它要的是「没事的时候看起来很安静」。
const HOME_KPIS = [
  {
    id: 'queue', name: '排队',
    value: m => ({ n: (m.water || {}).queue || 0 }),
    hint: m => {
      const w = m.water || {};
      return w.queueMax ? '上限 ' + w.queueMax : '不限';
    },
    level: m => (((m.water || {}).queue || 0) > 0 ? 'warn' : ''),
    // 阈值口径和健康分那六项一致：排队 8 条扣光
    cap: m => (m.water || {}).queueMax || 8,
  },
  {
    id: 'wait', name: '等待锁',
    value: m => ({ n: (m.water || {}).wait || 0 }),
    hint: m => '锁结构 ' + ((m.locks || []).length),
    level: m => (((m.water || {}).wait || 0) > 0 ? 'warn' : ''),
    // 等锁没有「上限」这个配置，用健康分里的阈值（4 条扣光），两处说法才对得上
    cap: () => 4,
  },
  {
    id: 'exec', name: '执行中',
    value: m => {
      const w = m.water || {};
      return { n: w.exec || 0, u: w.execMax ? '/ ' + w.execMax : '' };
    },
    hint: m => {
      const w = m.water || {};
      return w.execMax ? '上限 ' + w.execMax : '不限并发';
    },
    level: m => {
      const w = m.water || {};
      return (w.execMax && w.exec >= w.execMax) ? 'warn' : '';
    },
    cap: m => (m.water || {}).execMax || 32,
  },
];

/* ---------------- 健康分 ----------------

   一个 0~100 的数，回答「现在好不好」。下面已经有三个数字（堵在哪）和四张
   走势（怎么变的），但它们都要**读**；健康分是给「扫一眼」用的 —— 环的缺口
   和颜色在余光里就能判断，不用去比数字。

   分数是六项加权平均。权重不是平均分的，按「这一项坏了，正在等的人立刻
   有没有感觉」定：

   | 项 | 权重 | 为什么这么定 |
   |---|---|---|
   | 排队 | 30 | 连执行槽位都没拿到，是真的在等 |
   | 等锁 | 25 | 拿到了槽位却被锁挡住，比排队更接近「卡死」 |
   | 延迟 | 20 | 没排队也没等锁，但每条语句都慢 —— 慢也是病 |
   | 执行占用 | 10 | 只是「忙」。满负荷本身不算病，只有贴着上限才扣 |
   | CPU | 10 | 同上；把核吃满会拖慢一切 |
   | 内存 | 5 | 堆大不一定难受（Go 自己会 GC），只当提示 |

   几个刻意的选择：

   - **排队 / 等锁数绝对个数**，不用 queue/queueMax：那个上限是 10000，
     队里躺 3 个请求时比值才 0.03%，可体感已经是「塞住了」。
   - **延迟用 p95，不用 max**：一条偶发慢查询就能把 max 顶到几秒，分数会
     毫无理由地砸下去；p95 才代表「大多数人现在的体感」。
   - **执行 / CPU 给「忙」留了余地**：触顶时这一项还剩 40 分而不是 0 ——
     并发打满但队列是空的，那是有人干活，不是有病。
   - **平滑是单向的**：坏消息立刻反映，好消息慢慢涨回来。反过来的话，
     每 2 秒一次的采样里 p95 一抖，分数就横跳，那种表没人信。
*/
const HOME_HEALTH = [
  {
    name: '排队', w: 30,
    // 8 个排队就扣光：再多也只是「全堵住了」，不用区分 8 个还是 80 个
    score: m => 100 * (1 - Math.min(1, ((m.water || {}).queue || 0) / 8)),
  },
  {
    name: '等锁', w: 25,
    score: m => 100 * (1 - Math.min(1, ((m.water || {}).wait || 0) / 4)),
  },
  {
    name: '延迟', w: 20,
    // p95 每差 10 倍扣 30 分：1ms 满分，10ms → 70，100ms → 40，1s → 10
    score: m => {
      const ms = (((m.layers || {}).running || {}).p95Ns || 0) / 1e6;
      return ms <= 1 ? 100 : Math.max(0, 100 - 30 * Math.log10(ms));
    },
  },
  {
    name: '执行占用', w: 10,
    score: m => {
      const w = m.water || {};
      if (!w.execMax) return 100;                      // 不限并发，没有上限可比
      const util = Math.min(1, (w.exec || 0) / w.execMax);
      return util <= .85 ? 100 : 100 - ((util - .85) / .15) * 60;
    },
  },
  {
    name: 'CPU', w: 10,
    score: m => {
      const p = m.proc || {};
      if (!p.numCpu) return 100;
      return 100 * (1 - Math.min(1, (p.cpuCore || 0) / p.numCpu / .9));
    },
  },
  {
    name: '内存', w: 5,
    // 128 MB 以内满分，之后每翻一倍扣 25 分（2 GB 扣光）
    score: m => {
      const mb = ((m.proc || {}).heapBytes || 0) / 1048576;
      return mb <= 128 ? 100 : Math.max(0, 100 - 25 * Math.log2(mb / 128));
    },
  },
];

// 环的周长：r = 18（写死在 SVG 里）。改半径要同步改这三个地方。
const HS_CIRC = 2 * Math.PI * 18;

// 健康分历史：只有总览打开时才有采样（pollMonitor 每 2 秒一次快照 → renderHome），
// 所以这是一条「有洞」的流。两次之间断了 8 秒（切走面板、暂停轮询、标签页休眠）
// 就整条清空重来 —— 把两段不相接的数据接成一条连续曲线，比不画更骗人。
const HS_HIST_MAX = 150;          // 150 × 2s ≈ 5 分钟
const HS_HIST_GAP = 8000;
let hsHist = [];                  // [{ atMs, v }]，v 是**平滑后**的显示值

// 把历史画成一条 150×26 的折线：纵轴固定 0~100（换算到 2~24 的绘图区）。
// 不随窗口自适应：90 → 95 的抖动会被放大成过山车，那不是「趋势」。
// 横轴按**时间**铺 —— 刚打开时只有几个点，它们就该挤在右端慢慢往左长，
// 而不是几个点铺满整条（那会让「刚刚开始采集」看起来像「已经跑满 5 分钟」）。
function drawHsHist() {
  const els = homeEls;
  if (!els.scoreHist) return;
  const n = hsHist.length;
  if (!n) { els.scoreHist.dataset.empty = '1'; return; }

  const W = 190, TOP = 6, BOT = 29;
  // 横轴按**点数**等分，不按时间：按时间铺的话，刚打开总览那十几秒只有几个点，
  // 全挤在右边一条缝里，看着像「没画出来」。等点数攒到 150，两者是一回事。
  // 代价是窗口长度是浮动的，所以明细里的说法用**实际跨度**，不硬写 5 分钟。
  // 左边从 0 起、右边留 5px（给末端点）：这块是圆角长条，线贴到右边缘会被圆角
  // 切掉，点也会挂到圆角外面。
  const PADR = 5;

  // 纵轴只画**这段数据**真正用到的区间：上界固定 100，下界取「最低分再往下两分、
  // 向下取整到 5」，并且不低于 94。为什么不是固定 0~100：健康分绝大多数时候
  // 都在 85 以上，固定量程会把所有变化压成一条贴顶的直线 —— 那条线一点信息量
  // 都没有。为什么下界要兜到 94：满分时若把量程压到 99~100，一个采样抖动就能
  // 画成过山车。宁可如实画成一条直线，也别放大噪声。
  const lo = Math.min(94, Math.floor((hsHist.reduce((a, p) => Math.min(a, p.v), 100) - 2) / 5) * 5);
  const y = v => BOT - ((Math.max(lo, Math.min(100, v)) - lo) / (100 - lo)) * (BOT - TOP);

  // 只有一次采样也要先亮出来：原来少于两点整块 opacity:0，而第二次采样要等
  // 下一个 2 秒轮询 —— 页面刚打开那块要空两秒多，看着像「这里坏了」。
  // 一个点没有「走势」可言，所以画一小段从右往左的短线 + 末端点，
  // 读起来是「刚开始，还没攒出形状」。
  els.scoreHist.dataset.empty = '0';
  if (n === 1) {
    const cy = y(hsHist[0].v).toFixed(1);
    const cx = (W - PADR).toFixed(1);
    els.histLine.setAttribute('d',
      'M' + (W - PADR - 12) + ' ' + cy + 'L' + cx + ' ' + cy);
    if (els.histArea) els.histArea.setAttribute('d', '');
    els.histDot.setAttribute('cx', cx);
    els.histDot.setAttribute('cy', cy);
    if (els.histRef) els.histRef.style.display = 'none';
    return;
  }

  const x = i => (i / (n - 1)) * (W - PADR);

  let d = '';
  for (let i = 0; i < n; i++) {
    d += (i ? 'L' : 'M') + x(i).toFixed(1) + ' ' + y(hsHist[i].v).toFixed(1);
  }
  els.histLine.setAttribute('d', d);
  // 填充薄到「只是有体积」：.09 起、到底归零。太厚会变成压在底下的一块蒙版
  // （.2 就脏了），完全没有又只剩一根线、图的中段全空。
  if (els.histArea) {
    // 面积铺到两头（0 与 W），由 .hs-hist 的 clip-path 裁成圆角。
    // 右上角先水平延到 W 再往下 —— 否则面积是「上边窄、下边宽」的梯形，
    // 圆角一裁就成了两个斜切角（踩过）。
    els.histArea.setAttribute('d',
      d + 'L' + W + ' ' + y(hsHist[n - 1].v).toFixed(1) + 'L' + W + ' ' + BOT + 'L0 ' + BOT + 'Z');
  }
  els.histDot.setAttribute('cx', (W - PADR).toFixed(1));
  els.histDot.setAttribute('cy', y(hsHist[n - 1].v).toFixed(1));
  // 90 分的参考虚线只在「90 落在当前量程里」时才画：满分时量程是 94~100，
  // 这条线在框外，硬画会跑到图外面去。
  if (els.histRef) {
    if (lo < 90) {
      const y90 = y(90).toFixed(1);
      els.histRef.setAttribute('y1', y90);
      els.histRef.setAttribute('y2', y90);
      els.histRef.style.display = '';
    } else {
      els.histRef.style.display = 'none';
    }
  }
}

// 平滑后的显示值。-1 = 还没采到第一个点。
let homeScoreShown = -1;

function homeGrade(v) {
  if (v >= 90) return { id: 'ok', word: '优秀' };
  if (v >= 75) return { id: 'good', word: '良好' };
  if (v >= 55) return { id: 'warn', word: '注意' };
  return { id: 'bad', word: '危险' };
}

function renderHomeScore(m) {
  const els = homeEls;
  if (!els.score) return;
  const parts = HOME_HEALTH.map(h => ({
    name: h.name,
    w: h.w,
    v: Math.round(Math.max(0, Math.min(100, h.score(m)))),
  }));
  const sumW = parts.reduce((a, b) => a + b.w, 0);
  const target = parts.reduce((a, b) => a + b.w * b.v, 0) / sumW;

  if (homeScoreShown < 0) homeScoreShown = target;
  else {
    // 掉分走 55%（一眼能看到出事了），回分走 18%（别因为一次采样就弹回满分）
    const k = target < homeScoreShown ? .55 : .18;
    homeScoreShown += (target - homeScoreShown) * k;
  }
  const val = Math.round(homeScoreShown);
  const g = homeGrade(val);

  if (els.scoreVal.textContent !== String(val)) els.scoreVal.textContent = String(val);
  if (els.scoreGrade.textContent !== g.word) els.scoreGrade.textContent = g.word;
  if (els.score.getAttribute('data-grade') !== g.id) els.score.setAttribute('data-grade', g.id);
  els.scoreArc.style.strokeDashoffset = (HS_CIRC * (1 - val / 100)).toFixed(1);

  // 历史：断档就整条重来（切走总览那几分钟没有采样，接上去是假连续）
  const atMs = Date.now();
  const prev = hsHist[hsHist.length - 1];
  if (prev && atMs - prev.atMs > HS_HIST_GAP) hsHist = [];
  // 400ms 内的第二次采样（openHome 会立刻拉一次，和 2 秒那趟可能撞在一起）
  // 覆盖上一个点而不是再追加一个：两个点挤在同一列像素上，会画出一段竖线，
  // 「覆盖时长」也会显示成一个假的 0 秒。
  if (prev && hsHist.length && atMs - prev.atMs < 400) {
    hsHist[hsHist.length - 1] = { atMs: atMs, v: val };
  } else {
    hsHist.push({ atMs: atMs, v: val });
  }
  if (hsHist.length > HS_HIST_MAX) hsHist.splice(0, hsHist.length - HS_HIST_MAX);
  drawHsHist();
  const minV = hsHist.reduce((a, p) => Math.min(a, p.v), val);
  // 这条曲线实际覆盖多久，就写多久：刚打开总览时只有十几秒的数据，
  // 硬写「近 5 分钟」是骗人（窗口是浮动的，见 drawHsHist 的注释）。
  const spanS = hsHist.length >= 2
    ? Math.max(1, Math.round((hsHist[hsHist.length - 1].atMs - hsHist[0].atMs) / 1000))
    : 0;
  const spanTxt = spanS >= 90 ? Math.round(spanS / 60) + ' 分钟' : spanS + ' 秒';
  // 读屏念分数的时候顺手带上这段窗口的最低值 —— 曲线对看不见的人等于不存在
  els.score.setAttribute('aria-label', '健康分 ' + val + '，' + g.word
    + (spanS ? '，最近 ' + spanTxt + '最低 ' + minV : ''));

  // 明细：每项一条。分数只是结论，扣在哪才是能动手的地方。
  // 每 2 秒重建一次（六行 DOM，很轻），省掉「哪些值变了」的比对逻辑。
  const worst = parts.slice().sort((a, b) => a.v - b.v)[0];
  let html = '<div class="hs-tip-h">健康分<b>' + val + '</b>' + g.word;
  if (spanS >= 5) {
    html += '<span class="hs-tip-hmin">最近 ' + spanTxt + '最低 ' + minV + '</span>';
  }
  html += '</div>';
  for (const p of parts) {
    const lv = p.v >= 90 ? 'ok' : (p.v >= 60 ? 'mid' : 'low');
    html += '<div class="hs-row" data-lv="' + lv + '">'
      + '<span class="hs-k">' + p.name + '</span>'
      + '<span class="hs-bar"><i style="width:' + p.v + '%"></i></span>'
      + '<b>' + p.v + '</b></div>';
  }
  if (worst && worst.v < 100) {
    html += '<div class="hs-tip-f">扣分最多：' + worst.name + '（' + worst.v
      + '）· 权重 ' + worst.w + '%</div>';
  } else {
    html += '<div class="hs-tip-f">各项满分 · 可以走开</div>';
  }
  els.scoreTip.innerHTML = html;
}

// fmtBytes 返回的是 "156 MB" 这种连单位的一整串。大屏里数字和单位要分开排版
// （数字大、单位小一号灰一档），所以在最后一个空格处劈开。
function homeBytes(n) {
  if (n == null) return { n: '—' };
  const s = fmtBytes(n);
  const i = s.lastIndexOf(' ');
  return i < 0 ? { n: s } : { n: s.slice(0, i), u: s.slice(i + 1) };
}

// 带宽是「每秒多少」，单位后面要带 /s。fmtBytes 只认总量，
// 所以在它劈好的单位上再接一节 —— 数字仍按 KB / MB 换档。
function homeRate(n) {
  const v = homeBytes(n);
  return v.u ? { n: v.n, u: v.u + '/s' } : v;
}

// 一行文字里用的速率（图例、副标题），不分大小号，直接拼一串。
function fmtRate(n) {
  return fmtBytes(n) + '/s';
}

function ensureHomeKpis() {
  if (!homeEls.kpis || homeEls.kpis.childElementCount) return;
  for (const k of HOME_KPIS) {
    const cell = el('div', 'home-kpi');
    cell.dataset.kpi = k.id;
    const val = el('div', 'home-kpi-val');
    val.appendChild(el('span', 'n', '—'));
    val.appendChild(el('span', 'u', ''));
    cell.appendChild(val);
    cell.appendChild(el('div', 'home-kpi-name', k.name));
    cell.appendChild(el('div', 'home-kpi-sub', ''));
    // 底部一条「离阈值还有多远」的进度条。卡片有 460px 宽却只放一个数字，
    // 右边一大片白；这条槽把横向空间用起来，而且比「上限 8」那句更直接 ——
    // 条快满了就该紧张，不用读数字去比。
    const bar = el('div', 'home-kpi-bar');
    bar.appendChild(el('i'));
    cell.appendChild(bar);
    homeEls.kpis.appendChild(cell);
  }
}

function openHome() {
  if (homeOpen) return;
  homeOpen = true;
  // 三层页面都是 fixed 覆盖全屏，叠着只会互相遮挡，不能同时开。
  if (monOpen) toggleMonitor(false);
  if (erOpen) toggleER(false);
  if (!settingsPanel.classList.contains('hidden')) closeSettings();
  homeEls.panel.classList.remove('hidden');
  document.body.classList.add('home-open');
  ensureHomeKpis();
  tickHomeClock();
  pollMonitor(); // 立刻拉一次，别让第一屏空等一个周期
  syncTopNav();
}

function closeHome() {
  if (!homeOpen) return;
  homeOpen = false;
  homeEls.panel.classList.add('hidden');
  document.body.classList.remove('home-open');
  syncTopNav();
}

// 时钟单独 1 秒一跳：轮询是 2 秒，拿它驱动的话秒数会一次跳两格，很怪。
function tickHomeClock() {
  if (!homeEls.clock) return;
  const d = new Date();
  homeEls.clock.textContent = [d.getHours(), d.getMinutes(), d.getSeconds()]
    .map(n => String(n).padStart(2, '0')).join(':');
}
setInterval(tickHomeClock, 1000);

// 运行时长只到分钟：秒位在动反而会让人盯着看，而这个数字的意义是「多久没重启了」。
function fmtUptime(ms) {
  const s = Math.max(0, Math.floor(ms / 1000));
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  if (d > 0) return d + ' 天 ' + h + ' 小时';
  if (h > 0) return h + ' 小时 ' + m + ' 分';
  return m + ' 分钟';
}

function renderHome(m) {
  if (!homeOpen || !homeEls.panel) return;
  ensureHomeKpis();
  const w = m.water || {};
  const lvl = w.level === 'red' ? 'red' : (w.level === 'yellow' ? 'yellow' : 'green');
  homeEls.dot.className = 'home-dot ' + lvl;
  if (w.db && homeEls.db.textContent !== w.db) homeEls.db.textContent = w.db;
  if (m.version && homeEls.ver.textContent !== 'v' + m.version) {
    homeEls.ver.textContent = 'v' + m.version;
  }
  if (m.startedAtMs) {
    const up = '已运行 ' + fmtUptime(Date.now() - m.startedAtMs);
    if (homeEls.uptime.textContent !== up) homeEls.uptime.textContent = up;
  }
  // 顶栏那格只说状态，结论和建议放底部一条 —— 两处都写「运行正常」等于占两次地方。
  //
  // 正常时**不写**「健康」：旁边那个健康分已经说了（而且分可能因为延迟低而
  // 只有 60 分，这时一个「健康」会和环上的「注意」打架）。只有真出事
  // （有排队 / 已触顶）才冒出来 —— 那正是需要一句话说明原因的时候。
  const stateText = lvl === 'red' ? '已触顶' : (lvl === 'yellow' ? '有排队' : '');
  if (homeEls.state.textContent !== stateText) homeEls.state.textContent = stateText;
  homeEls.state.classList.toggle('hidden', !stateText);

  for (const k of HOME_KPIS) {
    const cell = homeEls.kpis.querySelector('[data-kpi="' + k.id + '"]');
    if (!cell) continue;
    const v = k.value(m) || {};
    const nEl = cell.querySelector('.home-kpi-val .n');
    const uEl = cell.querySelector('.home-kpi-val .u');
    const nText = v.n == null ? '—' : String(v.n);
    // 只在变了才写：每 2 秒给六个格子写同样的字符串，浏览器还是会走一遍
    // 文本节点的替换，光标和选中状态会受影响（虽然这里没有输入框，但没必要）。
    if (nEl.textContent !== nText) nEl.textContent = nText;
    if (uEl.textContent !== (v.u || '')) uEl.textContent = v.u || '';
    const sub = k.hint(m);
    const subEl = cell.querySelector('.home-kpi-sub');
    if (subEl.textContent !== sub) subEl.textContent = sub;
    cell.dataset.level = (k.level && k.level(m)) || '';
    // 进度条 = 当前值 / 阈值。阈值的口径和健康分那六项一致（排队 8、等锁 4），
    // 这样「条快满了」和「健康分开始掉」是同一件事，不会两套说法。
    const cap = k.cap ? (k.cap(m) || 0) : 0;
    const barEl = cell.querySelector('.home-kpi-bar i');
    if (barEl) {
      const pct = cap > 0 ? Math.min(100, ((v.n || 0) / cap) * 100) : 0;
      barEl.style.width = pct + '%';
    }
  }

  renderHomeScore(m);

  const title = lvl === 'red' ? '撑不住了' : (lvl === 'yellow' ? '有点忙' : '没事，可以走开');
  const sub = lvl === 'green'
    ? '没人排队、没人在等锁，这几个数字可以不用管'
    : '点「详细监控」看是谁在挡谁';
  homeEls.hero.dataset.level = lvl;
  // 只在变了才写：这段每 2 秒跑一次，写同样的字符串也会走一遍文本替换
  if (homeEls.heroTitle.textContent !== title) homeEls.heroTitle.textContent = title;
  if (homeEls.heroSub.textContent !== sub) homeEls.heroSub.textContent = sub;
  const slowN = (m.slowSql || []).reduce((s, x) => s + (x.n || 0), 0);
  // 「累计」两个字不能省：这个数是自启动以来的总和，不标的话会被人当成
  // 「现在有 700 条慢 SQL」—— 而左边的结论正说着「没事」。
  // 分两行：上行是「自启动以来」，下行是「此刻」——两个时间尺度不该混在一句里，
  // 也顺手把左两行 / 右一行的不平衡补上。
  const meta = '累计慢 SQL ' + slowN + '\n连接 ' + ((m.rates || {}).conns || 0)
    + ' · Kill ' + ((m.counters || {}).kills || 0);
  if (homeEls.heroMeta.textContent !== meta) homeEls.heroMeta.textContent = meta;

  renderHomeCharts(m);
}

function renderHomeCharts(m) {
  const r = m.rates || {};
  // 四张图按量纲分：
  //   请求 —— QPS（次/秒，左轴）+ 连接（个，右轴）
  //   I/O  —— 带宽 + 磁盘读 + 磁盘写，全是字节/秒，共用一根轴
  //   内存 —— 堆字节
  //   CPU  —— 核数
  // 每张图里的线都必须能量纲一致，或者明确分左右轴；三条不同单位的线塞进
  // 一张图各自归一化，画出来的高低就没有意义了（以前就是这样）。
  homeChart(homeEls.chartRate, r.series, [
    {
      label: 'QPS', color: 'var(--hm-accent)', minSpan: 4,
      get: p => p.qps || 0, fmt: v => String(Math.round(v)),
    },
    {
      label: '连接', color: 'var(--hm-dim)', width: 1.4, minSpan: 2, axis: 'r',
      get: p => p.conns || 0, fmt: v => String(Math.round(v)),
    },
  ], {
    // 左轴是「每秒多少条」，右轴是「几个连接」—— 刻度各标各的，不共用一个数
    axisL: v => String(Math.round(v)),
    axisR: v => String(Math.round(v)),
  });

  homeChart(homeEls.chartIO, r.series, [
    {
      // 收 + 发合成一条：分两条画几乎重合，看不清。要拆开看就去监控页。
      label: '带宽', color: 'var(--hm-alt)', minSpan: 64 * 1024,
      get: p => (p.netIn || 0) + (p.netOut || 0), fmt: fmtRate,
    },
    {
      label: '磁盘读', color: 'var(--hm-ok)', width: 1.5, minSpan: 64 * 1024,
      get: p => p.diskRead || 0, fmt: fmtRate,
    },
    {
      label: '磁盘写', color: 'var(--hm-warn)', width: 1.5, minSpan: 64 * 1024,
      get: p => p.diskWrite || 0, fmt: fmtRate,
    },
  ], { axisL: v => fmtRate(v) });

  const p = m.proc || {};

  // CPU 单独一张卡（内存 / CPU 之间没有「一起看形状」的关系，双轴画在一个框里
  // 两条线的交叉会被读成有因果）。两张卡各占半行，高度一致。
  // 顺序跟 DOM 一致：CPU 在左（「吃满核」比「堆涨了」更常见也更急）。
  homeChart(homeEls.chartCPU, p.series, [
    {
      label: 'CPU', color: 'var(--hm-warn)', width: 1.8, minSpan: 0.4,
      get: x => x.cpuCore || 0, fmt: v => v.toFixed(2) + ' 核',
    },
  ], { axisL: v => v.toFixed(1) + ' 核' });

  homeChart(homeEls.chartMem, p.series, [
    {
      label: '内存', color: 'var(--hm-ok)', minSpan: 32 * 1024 * 1024,
      get: x => x.heapBytes || 0, fmt: fmtBytes,
    },
  ], { axisL: v => fmtBytes(v) });
}

// 大屏的折线。配色走 --hm-*，不带悬浮读数 —— 总览是"远看"的页面。
//
// 两条硬规矩（2026-11 重做时定下的）：
//
// 1. **同一根轴上的线共用一个量程**。以前每条线各自归一化到 0..1，三条不同
//    量纲的线画在同一块画布上，QPS 300 和连接 3 一样高 —— 那是假的高低。
// 2. **量纲不同就分左右轴**，并且各自标刻度。只有一个共同量程时，读者才知道
//    「这条线在上面」意味着数值更大。
//
// 刻度用 HTML 覆盖在画布上，不放进 SVG：SVG 是 preserveAspectRatio="none"
// 拉伸到容器宽度的，文字放进去会被横向拉变形。
function homeChart(host, pts, lines, opts) {
  if (!host) return;
  if (!pts || pts.length < 2) {
    host.innerHTML = '';
    host.appendChild(el('div', 'home-empty', '正在采样…'));
    return;
  }
  opts = opts || {};
  const W = 600, H = 120, padT = 10, padB = 8;
  const inner = H - padT - padB;

  // 每条线先按自己的 minSpan 撑开量程，再**按轴合并**成一个共同量程。
  // 变化幅度小于 minSpan 时撑开：内存本来只在几 MB 内浮动，逐像素归一化会把
  // 噪声放大成过山车，看着像要炸了。
  const axisOf = l => (l.axis === 'r' ? 'r' : 'l');
  const own = new Map();
  for (const l of lines) {
    let lo = Infinity, hi = -Infinity;
    for (const p of pts) {
      const v = l.get(p) || 0;
      lo = Math.min(lo, v);
      hi = Math.max(hi, v);
    }
    if (!isFinite(lo)) { lo = 0; hi = 1; }
    const span = l.minSpan || 0;
    if (hi - lo < span) {
      const mid = (hi + lo) / 2;
      lo = mid - span / 2;
      hi = mid + span / 2;
    }
    // 这些都是「多少个 / 多少字节 / 几个核」，没有负数。撑开量程时下界会被压到
    // 0 以下（CPU 0.4 的跨度、中心是 0 时就是 -0.2），刻度上出现「-0.2 核」
    // 只会让人怀疑读数坏了 —— 钳回 0。
    if (lo < 0) lo = 0;
    if (hi <= lo) hi = lo + 1;
    own.set(l, { lo, hi });
  }
  const rangeOf = axis => {
    let lo = Infinity, hi = -Infinity;
    for (const l of lines) {
      if (axisOf(l) !== axis) continue;
      const r = own.get(l);
      lo = Math.min(lo, r.lo);
      hi = Math.max(hi, r.hi);
    }
    return isFinite(lo) ? { lo, hi } : null;
  };
  const rangeL = rangeOf('l');
  const rangeR = rangeOf('r');

  const x = i => (i / (pts.length - 1)) * W;
  const yOf = (v, r) => H - padB - Math.max(0, Math.min(1, (v - r.lo) / (r.hi - r.lo))) * inner;

  let svg = '<svg viewBox="0 0 ' + W + ' ' + H + '" preserveAspectRatio="none" aria-hidden="true">';
  // 三条极淡的横线：给眼睛一个高度参照，否则线悬在空里，看不出「现在算高还是低」
  for (let i = 0; i <= 2; i++) {
    const yy = (padT + (inner / 2) * i).toFixed(1);
    svg += '<line x1="0" y1="' + yy + '" x2="' + W + '" y2="' + yy
      + '" stroke="var(--hm-line)" stroke-width="1" vector-effect="non-scaling-stroke"/>';
  }
  for (const l of lines) {
    const r = axisOf(l) === 'r' ? (rangeR || rangeL) : rangeL;
    if (!r) continue;
    let d = '';
    for (let i = 0; i < pts.length; i++) {
      d += (i ? 'L' : 'M') + x(i).toFixed(1) + ' ' + yOf(l.get(pts[i]) || 0, r).toFixed(1);
    }
    // 默认 2.0（原 1.6）：浅色底上 1.5px 的曲线远看像铅笔印，
    // 而这张卡唯一的内容就是那条线。次要线各自用 l.width 压细，层次还在。
    svg += '<path d="' + d + '" fill="none" stroke="' + l.color + '" stroke-width="' + (l.width || 2.0)
      + '" stroke-linejoin="round" stroke-linecap="round" vector-effect="non-scaling-stroke"/>';
  }
  svg += '</svg>';

  host.innerHTML = '';
  // 结构：[左栏刻度] [画布] [右栏刻度]，时间轴在最下面（缩进到画布宽度）。
  //
  // 刻度**放在画布外面**而不是叠在曲线上：一屏要塞四张图，每张只有七八十像素高，
  // 叠上去的话底下那个「0」正好压在曲线和「-21s」上，调间距怎么调都糊。
  // 分栏之后文字和曲线永不相交，底档也自然和画布下沿对齐。
  const plot = el('div', 'home-plot' + (rangeR ? ' dual' : ''));
  const row = el('div', 'hp-row');
  const sideL = el('div', 'hp-side l');
  const canvas = el('div', 'hp-canvas');
  canvas.innerHTML = svg;
  row.appendChild(sideL);
  row.appendChild(canvas);
  const sideR = rangeR ? el('div', 'hp-side r') : null;
  if (sideR) row.appendChild(sideR);
  plot.appendChild(row);

  // x 轴：只标两端（起点多久以前、现在）。中间刻度在这么矮的图里放不下，
  // 而且曲线是均分采样的，中间刻度也不带更多信息。
  //
  // 左端一律**按分钟**说：窗口本来就一分钟上下，写「-53s」既难读又像报错
  // （负号 + 秒数，看着像某个指标变成了负数）。不足一分钟也写「1 分钟前」——
  // 这张图没有中间刻度，差十几秒读不出来，也没人需要读出来。
  const xRow = el('div', 'hp-x');
  {
    const span = Math.max(0, (pts[pts.length - 1].atMs || 0) - (pts[0].atMs || 0));
    const mins = Math.max(1, Math.round(span / 60000));
    xRow.appendChild(el('span', '', mins + ' 分钟前'));
    // 补一格中点：三个标签一摆，这根轴才像「坐标」而不是「开始 / 结束」两个注脚。
    // 中点是**实际中点**，半点就写「1.5 分钟前」—— 四舍五入成 1 或 2 都会指错位置。
    if (mins >= 2) {
      const half = mins / 2;
      xRow.appendChild(el('span', '', (Number.isInteger(half) ? half : half.toFixed(1)) + ' 分钟前'));
    }
    xRow.appendChild(el('span', '', '现在'));
    plot.appendChild(xRow);
  }
  // 先挂上去再量：脱离文档的节点 clientHeight 是 0，刻度会永远只剩两端。
  // 此时 plot 已经是完整结构（row + x 轴），量到的画布高度就是最终高度。
  host.appendChild(plot);

  // 全 0 的图和「坏了」在视觉上没法区分：一条贴着底的平线，没有任何起伏 ——
  // 尤其存储 I/O 那张，空闲时整块是空的。这不是错，是「真的没动」，那就直说。
  // 判据取「窗口内每条线都恒为 0」，有任何一个尖峰就不提示（曲线自己会说明）。
  if (pts.length >= 2 && lines.every(l => pts.every(p => !(l.get(p) || 0)))) {
    canvas.appendChild(el('div', 'hp-silent', '暂无活动'));
  }


  // 刻度：颜色跟这条轴上的线走（双轴时一眼对得上）。
  //
  // 档数按**画布高度**定，不写死：一屏四张卡里，请求 / 存储 是整行高，只标两端时
  // 中间空一大片，读不出「这条线是 9 还是 4.5」；而 CPU / 内存 是半行高，三档会挤。
  // 72px 是量出来的：三个标签各 12px，中间留 18px 空隙就不打架。
  //
  // 量的必须是 `.hp-canvas`，不是 host（.hc-body）—— host 里还含底部那行图例，
  // 用它算会多出二十来像素，画布只剩 48px 的矮卡会被误判成「够高」，三个标签
  // 挤成一坨。面板还藏着时高度是 0，会退回两端 —— 下一次轮询（2s）重画就正常。
  const autoLevels = (canvas.clientHeight || 0) >= 72 ? 3 : 2;
  const levelCount = opts.levels == null ? autoLevels : opts.levels;
  const fillSide = (side, range, fmt, color) => {
    if (!side || !range || typeof fmt !== 'function') return;
    if (color) side.style.color = color;
    const vs = (levelCount === 2)
      ? [range.hi, range.lo]
      : [range.hi, (range.lo + range.hi) / 2, range.lo];
    const seen = new Set();
    for (const v of vs) {
      const text = fmt(v);
      if (seen.has(text)) continue;
      seen.add(text);
      side.appendChild(el('span', '', text));
    }
  };
  const colorOf = axis => {
    const l = lines.find(z => axisOf(z) === axis);
    return l ? l.color : '';
  };
  fillSide(sideL, rangeL, opts.axisL, colorOf('l'));
  fillSide(sideR, rangeR, opts.axisR, colorOf('r'));

  /* ---- 悬停读数（十字光标）----
   *
   * 图只有一百多像素高，靠图例只能看到「最新值」。想知道「二十秒前那个尖峰是
   * 多少」，得把鼠标放上去。
   *
   * 竖线**吸附到最近的采样点**：1 秒一个点，不吸附的话读数落在两个点中间，
   * 显示出来的数值其实不存在。横线不吸附，就是鼠标位置 —— 双轴图里「某个高度」
   * 没有共同含义，硬吸到某条线上反而误导。
   *
   * 所有位置都按 svg 的实际渲染尺寸现算（图是 preserveAspectRatio=none 拉伸的，
   * 逻辑坐标 600×120 和像素不是一回事），所以卡片变宽、窗口缩放都不用重建。
   */
  const svgEl = canvas.querySelector('svg');
  const cross = el('div', 'hp-cross');
  const vline = el('i', 'hp-v');
  const hline = el('i', 'hp-h');
  cross.appendChild(vline);
  cross.appendChild(hline);
  const dots = lines.map(l => {
    const d = el('i', 'hp-dot');
    d.style.background = l.color;
    cross.appendChild(d);
    return d;
  });
  const tip = el('div', 'hp-tip');
  canvas.appendChild(cross);
  canvas.appendChild(tip);

  // 悬停状态挂在 host 上：renderHome 每 2 秒重画一遍图，宿主节点是静态的，
  // 状态只有存在它身上才能跨重画活着 —— 否则鼠标不动，读数牌每两秒闪掉一下。
  const hp = host._hp || (host._hp = { on: false, ratio: 0, yFrac: 0.5 });

  const place = (ratio, yFrac) => {
    const sr = svgEl.getBoundingClientRect();
    const pr = canvas.getBoundingClientRect();
    if (!sr.width || !sr.height || !pr.width) return;
    hp.on = true;
    // 存的是**鼠标**的相对位置（不是采样点的），重画后十字线还在鼠标底下
    hp.ratio = ratio;
    hp.yFrac = yFrac;

    const idx = Math.max(0, Math.min(pts.length - 1, Math.round(ratio * (pts.length - 1))));
    const p = pts[idx] || {};

    const x0 = sr.left - pr.left, y0 = sr.top - pr.top;
    // 竖线画在**那个采样点**上，不是鼠标位置：读数报的是它，线也得指着它。
    // 采样点密的时候差不到 1px，可数据只有几个点时能差半格 —— 那时「点在曲线上」
    // 却读着另一个数，一眼就看出对不上。
    const snap = pts.length > 1 ? idx / (pts.length - 1) : 0;
    const cx = x0 + snap * sr.width;
    const cy = y0 + yFrac * sr.height;
    vline.style.left = cx + 'px';
    vline.style.top = y0 + 'px';
    vline.style.height = sr.height + 'px';
    hline.style.top = cy + 'px';
    hline.style.left = x0 + 'px';
    hline.style.width = sr.width + 'px';
    cross.classList.add('on');

    const lastAt = pts[pts.length - 1].atMs || 0;
    const offMs = Math.max(0, lastAt - (p.atMs || 0));

    lines.forEach((l, i) => {
      const r = axisOf(l) === 'r' ? (rangeR || rangeL) : rangeL;
      const d = dots[i];
      if (!r) { d.style.display = 'none'; return; }
      d.style.display = '';
      d.style.left = cx + 'px';
      d.style.top = (y0 + (yOf(l.get(p) || 0, r) / H) * sr.height) + 'px';
    });

    tip.innerHTML = '';
    // 读数牌上的时间也用「N 秒前 / N 分钟前」：和 x 轴同一套说法，
    // 但这里保留秒级 —— 牌子就是拿来看「那一下到底多少」的，需要精确。
    tip.appendChild(el('div', 'hp-tip-h', offMs < 1000 ? '现在' : fmtAgo(offMs)));
    for (const l of lines) {
      const row = el('div', 'hp-tip-row');
      const sw = el('i');
      sw.style.background = l.color;
      row.appendChild(sw);
      row.appendChild(el('span', '', l.label));
      row.appendChild(el('b', '', l.fmt(l.get(p) || 0)));
      tip.appendChild(row);
    }
    tip.classList.add('on');
    // 读数牌跟着竖线走：靠右放不下就翻到左边，上下夹在画布里（卡片 overflow:hidden）
    const tw = tip.offsetWidth, th = tip.offsetHeight;
    let left = cx + 10;
    if (left + tw > pr.width - 4) left = cx - 10 - tw;
    left = Math.max(4, Math.min(Math.max(4, pr.width - tw - 4), left));
    let top = cy - th - 12;
    if (top < 4) top = cy + 14;
    top = Math.max(4, Math.min(Math.max(4, pr.height - th - 4), top));
    tip.style.left = left + 'px';
    tip.style.top = top + 'px';
  };

  const clearHp = () => {
    hp.on = false;
    cross.classList.remove('on');
    tip.classList.remove('on');
  };

  canvas.addEventListener('pointermove', ev => {
    const sr = svgEl.getBoundingClientRect();
    if (!sr.width) return;
    place(
      Math.max(0, Math.min(1, (ev.clientX - sr.left) / sr.width)),
      Math.max(0, Math.min(1, (ev.clientY - sr.top) / sr.height)),
    );
  });
  canvas.addEventListener('pointerleave', clearHp);
  // 重画之后把上一次的悬停位置接回来（见 hp 的注释）
  if (hp.on) place(hp.ratio, hp.yFrac);

  const legend = el('div', 'home-legend');
  const last = pts[pts.length - 1] || {};
  for (const l of lines) {
    const item = el('span', 'home-lg');
    const sw = el('i');
    sw.style.background = l.color;
    item.appendChild(sw);
    item.appendChild(el('span', '', l.label));
    item.appendChild(el('b', '', l.fmt(l.get(last) || 0)));
    legend.appendChild(item);
  }
  // 图例搬到**卡头右侧**，不再压在卡片底部：底部那一行要 20px，四张卡里有三张
  // 占整行，一屏就是 60px —— 顶栏挂上 114px 的健康环之后，这 60px 就是画布从
  // 48 涨到 96 的全部来源。信息一点没少，只是从「图下面」挪到「标题右边」。
  // 卡头里要先清掉上一次的：它已经不在 host 里了，host.innerHTML 清不到。
  const head = host.parentElement && host.parentElement.querySelector('.hc-head');
  if (head) {
    head.querySelectorAll('.home-legend').forEach(n => n.remove());
    legend.classList.add('in-head');
    const rangeEl = head.querySelector('.hc-range');
    if (rangeEl) head.insertBefore(legend, rangeEl);
    else head.appendChild(legend);
  } else {
    host.appendChild(legend);
  }
}

// 左上角的 logo + 字标回首页（总览大屏，和顶栏「总览」同一个动作 goOverview）。
// 做成 role=button 的 div 是因为里面装着 h1 字标（button 里放块级元素是非法嵌套），
// 所以键盘那两个键要自己接。
const btnBrand = document.getElementById('btnBrand');
if (btnBrand) {
  btnBrand.addEventListener('click', goOverview);
  btnBrand.addEventListener('keydown', ev => {
    if (ev.key !== 'Enter' && ev.key !== ' ') return;
    ev.preventDefault(); // 空格默认会滚页面
    goOverview();
  });
}
document.getElementById('btnMonClose').addEventListener('click', () => toggleMonitor(false));
document.getElementById('btnMonRefresh').addEventListener('click', () => {
  if (monPaused) setMonPaused(false); // 手动刷新 = 隐含继续
  else pollMonitor();
});
document.getElementById('btnMonPause').addEventListener('click', () => setMonPaused(!monPaused));
document.getElementById('btnMonSaveTimeouts').addEventListener('click', saveTimeouts);

// 齿轮：点开 / 再点收起；点浮层外面也收起（点到输入框里不算外面）
document.getElementById('btnMonSettings').addEventListener('click', (ev) => {
  ev.stopPropagation();
  setMonSettings(!monSettingsOpen());
});
document.getElementById('btnMonSetClose').addEventListener('click', () => setMonSettings(false));
monPanel.addEventListener('click', (ev) => {
  if (!monSettingsOpen()) return;
  if (monEls.setPop.contains(ev.target) || monEls.setBtn.contains(ev.target)) return;
  setMonSettings(false);
});

// 诊断区 Tab
monEls.tabs.addEventListener('click', (ev) => {
  const b = ev.target.closest('.mon-tab');
  if (b) setMonTab(b.dataset.tab, true);
});
document.getElementById('btnCommit').addEventListener('click', () => txAction('commit'));
document.getElementById('btnRollback').addEventListener('click', () => txAction('rollback'));

/* ---------------- 危险操作确认（手打库名） ---------------- */

// 当前库名：徽标上的文本就是服务端 /api/dbs 返回的 current。
function currentDBName() {
  return ((document.getElementById('dbBadge') || {}).textContent || '').trim();
}

// 两次 confirm() 在「手快、误双击、赶时间改配置」的时候基本等于没拦 ——
// 而且它是浏览器原生弹框，视觉上和别的东西没区别（2026-10-28 那次就是这么丢的表）。
// 手打库名要眼睛看着键盘一个个敲，几乎不可能顺手完成，这是 GitHub 删仓库那套。
//
//   confirmDanger({ title, desc, items:[{name, meta}], word, okText }) -> Promise<boolean>
// 确认框里那段 .trash 说明的**出厂原文**（含 <code>）。「删表」会把这段替成空白，
// 下一次「清库」得能恢复回去 —— 直接 remove('hidden') 只会露出一个空 div。
const CF_NOTE_HTML = (document.getElementById('cfNote') || {}).innerHTML || '';

function confirmDanger(opt) {
  const modal = document.getElementById('confirmModal');
  const input = document.getElementById('cfInput');
  const okBtn = document.getElementById('cfOk');
  const hint = document.getElementById('cfHint');

  document.getElementById('cfTitle').textContent = opt.title || '危险操作';
  document.getElementById('cfDesc').textContent = opt.desc || '';
  document.getElementById('cfWord').textContent = opt.word;
  okBtn.textContent = opt.okText || '确认';
  // 「请输入库名」和 .trash 那段说明只有清库才适用：删一张表既不用输库名，
  // 也不走整库备份。所以两处都可配 —— 默认保持原来的措辞，别的调用不用改。
  document.getElementById('cfLabel').textContent = opt.label || '请输入库名';
  const noteEl = document.getElementById('cfNote');
  if (opt.note === undefined) {
    // 恢复原文（含 <code>）：上一次可能是「删表」，把这段替成空白了
    if (noteEl.innerHTML !== CF_NOTE_HTML) noteEl.innerHTML = CF_NOTE_HTML;
    noteEl.classList.remove('hidden');
  } else {
    noteEl.textContent = opt.note;
    noteEl.classList.toggle('hidden', !opt.note);
  }

  const list = document.getElementById('cfList');
  list.innerHTML = '';
  const items = opt.items || [];
  for (const it of items) {
    const row = el('div', 'cf-item');
    row.appendChild(el('span', 'cf-name', it.name));
    row.appendChild(el('span', 'cf-meta', it.meta || ''));
    list.appendChild(row);
  }
  list.classList.toggle('hidden', items.length === 0);

  input.value = '';
  input.placeholder = opt.word;
  input.classList.remove('ok');
  hint.textContent = '';
  hint.className = 'modal-hint';
  okBtn.disabled = true;

  modal.classList.remove('hidden');
  input.focus();

  return new Promise(resolve => {
    let done = false;
    const finish = v => {
      if (done) return;
      done = true;
      modal.classList.add('hidden');
      resolve(v);
    };
    const sync = () => {
      const hit = input.value.trim() === opt.word;
      okBtn.disabled = !hit;
      input.classList.toggle('ok', hit);
      if (hit) hint.textContent = '';
    };
    input.oninput = sync;
    input.onkeydown = e => {
      if (e.key === 'Enter') {
        e.preventDefault();
        e.stopPropagation();
        if (!okBtn.disabled) finish(true);
      } else if (e.key === 'Escape') {
        e.preventDefault();
        // 别让全局 Esc 处理器顺手把底下的设置页也关掉
        e.stopPropagation();
        finish(false);
      }
    };
    okBtn.onclick = () => { if (!okBtn.disabled) finish(true); };
    document.getElementById('cfCancel').onclick = () => finish(false);
    document.getElementById('cfClose').onclick = () => finish(false);
    // 点遮罩也算取消：手滑点到外面不该有任何后果
    modal.onclick = e => { if (e.target === modal) finish(false); };
  });
}

// 把当前库的表整理成确认框里的清单（行数取自 schemaCache）
function schemaItems() {
  return schemaCache.map(t => ({ name: t.name, meta: (t.rows || 0) + ' 行' }));
}

// 这两个原来是顶栏按钮，现在收在设置页里（低频 + 一个会清库），实现不变
async function loadSample() {
  const word = currentDBName() || 'godb';
  const n = schemaCache.length;
  const ok = await confirmDanger({
    title: '载入示例数据',
    desc: n
      ? `当前库「${word}」里的 ${n} 张表会被删除，然后重建 departments / employees 并灌入示例数据。`
      : `当前库「${word}」是空的，将创建 departments / employees 并灌入示例数据。`,
    items: schemaItems(),
    word,
    okText: '清空并重建',
  });
  if (!ok) return;
  try {
    await api('/api/sample', {});
    await loadSchema();
    editor.value = EXAMPLES.select;
    autoSize();
    run();
    closeSettings();
  } catch (e) {
    alert('载入失败：' + e.message);
  }
}

async function resetDatabase() {
  const cur = currentDBName() || 'godb';
  const n = schemaCache.length;
  const ok = await confirmDanger({
    title: '清空当前库',
    desc: n
      ? `「${cur}」里的 ${n} 张表会被全部删除。表结构和数据先进回收站，可以用命令行找回。`
      : `「${cur}」里现在没有任何表。`,
    items: schemaItems(),
    word: cur,
    okText: '清空',
  });
  if (!ok) return;
  try {
    await api('/api/reset', {});
    await loadSchema();
    clearResults('数据库已清空');
    updateTx({ active: false });
    closeSettings();
  } catch (e) {
    alert('清空失败：' + e.message);
  }
}

/* ---------------- 帮助（示例查询 / 支持的语法 / 快捷键） ---------------- */

const helpModal = document.getElementById('helpModal');
const helpExamples = document.getElementById('helpExamples');

// 示例的标题和一句说明。SQL 本体仍然只在 EXAMPLES 里存一份，别抄两遍。
const EXAMPLE_META = [
  ['select', '全部员工', '最简单的 SELECT，先看清表里有什么'],
  ['group', '部门统计', 'GROUP BY + 聚合，LEFT JOIN 把没有人的部门也带上'],
  ['join', '左连接', '没有部门的员工也会出现（部门列为 NULL）'],
  ['tx', '事务演示', 'BEGIN 后改数据，先看效果再决定提交还是回滚'],
  ['ddl', '新建表', 'SERIAL 主键、UNIQUE、DEFAULT now() 一次看全'],
  ['explain', '看执行计划', 'EXPLAIN 看优化器走索引还是全表扫'],
  ['alter', '改表结构', '加列再删列，DDL 立即生效'],
  ['funcs', '函数与 interval', 'random / lpad / unnest / 时间加减 / 库大小，不依赖示例表'],
];

function renderHelpExamples() {
  helpExamples.innerHTML = '';
  for (const [key, name, note] of EXAMPLE_META) {
    const b = el('button', 'help-ex-item');
    b.type = 'button';
    b.dataset.ex = key;
    b.appendChild(el('span', 'help-ex-name', name));
    b.appendChild(el('span', 'help-ex-note', note));
    helpExamples.appendChild(b);
  }
}

const helpDataHint = document.getElementById('helpDataHint');
const btnHelpSample = document.getElementById('btnHelpSample');

// 手册里「读」的示例要求当前库有示例表。别人打开时库可能是空的（新建的库、
// 或刚清空过），那时示例会全报 relation "employees" does not exist —— 与其让人猜，
// 不如在页脚直接说清当前状态，并把「补齐」的按钮放在手边。
function updateHelpDataHint() {
  const names = new Set(schemaCache.map(t => t.name));
  const ok = names.has('departments') && names.has('employees');
  helpDataHint.textContent = ok
    ? '示例数据已就绪（departments / employees）· 补全按当前库的真实表和列提示'
    : '当前库没有示例表，上面「读」的示例会报 relation does not exist';
  btnHelpSample.classList.toggle('hidden', ok);
}

async function openHelp() {
  renderHelpExamples();
  updateHelpDataHint();          // 先按缓存给个即时反馈
  helpModal.classList.remove('hidden');
  // #help 深链一进页面就打开帮助时，schemaCache 还没加载完，直接判「没有示例表」
  // 会误报（实测截图两张完全一样就是踩在这个时机上）。补拉一次再校正。
  try { await loadSchema(); } catch (e) {}
  updateHelpDataHint();
}

// 在帮助里当场补齐示例数据。这里不复用 loadSample()：那个会顺手把示例 SQL
// 填进编辑器并执行，而用户此刻只是想看手册。
//
// 注意这个按钮在「缺示例表」时就会露出来，库里可能有自己的表 —— 那种情况下
// /api/sample 会把它们全清掉，所以必须走手打库名那一套。
btnHelpSample.addEventListener('click', async () => {
  const word = currentDBName() || 'godb';
  const n = schemaCache.length;
  if (n > 0) {
    const ok = await confirmDanger({
      title: '补齐示例数据',
      desc: `当前库「${word}」里有 ${n} 张表，补齐示例会先全部删除，再重建 departments / employees。`,
      items: schemaItems(),
      word,
      okText: '清空并重建',
    });
    if (!ok) return;
  } else if (!confirm(`将在空的「${word}」里创建示例表 departments / employees，继续？`)) {
    return;
  }
  try {
    await api('/api/sample', {});
    await loadSchema();
    updateHelpDataHint();
  } catch (e) {
    alert('载入失败：' + e.message);
  }
});

function closeHelp() {
  helpModal.classList.add('hidden');
}

document.getElementById('btnHelp').addEventListener('click', openHelp);
document.getElementById('btnHelpClose').addEventListener('click', closeHelp);
document.getElementById('btnHelpDone').addEventListener('click', closeHelp);
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && !helpModal.classList.contains('hidden')) closeHelp();
});

// 帮助手册的目录跳转。手册按由浅入深分了 10 级 + 不支持，篇幅较长，
// 光靠滚轮找很累。用事件委托（内容虽然当前是静态的，但保持和别的弹窗一致）。
// scrollIntoView 会自己找最近的滚动祖先 —— 这里就是 modal-body。
document.addEventListener('click', ev => {
  const go = ev.target.closest('[data-goto]');
  if (!go) return;
  const target = document.getElementById(go.dataset.goto);
  if (target && target.scrollIntoView) target.scrollIntoView({ block: 'start' });
});

// 点示例只填进编辑器、不自动执行：避免手一滑就把库改了
helpExamples.addEventListener('click', ev => {
  const item = ev.target.closest('.help-ex-item');
  if (!item) return;
  editor.value = EXAMPLES[item.dataset.ex] || '';
  autoSize();
  closeHelp();
  editor.focus();
});

// 编辑器变更后：跟随内容长高 + 记到本机（关掉浏览器再开还在）
function onEditorChange() {
  autoSize();
  localStorage.setItem('godb.sql', editor.value);
}

// 原生 textarea 的兜底快捷键（CodeMirror 没起来时才用得上）
editorEl.addEventListener('keydown', ev => {
  if ((ev.ctrlKey || ev.metaKey) && ev.key === 'Enter') {
    ev.preventDefault();
    run();
    return;
  }
  // Ctrl+Shift+F：美化。注意 Shift 会让 ev.key 变成 'F'
  if ((ev.ctrlKey || ev.metaKey) && ev.shiftKey && (ev.key === 'F' || ev.key === 'f')) {
    ev.preventDefault();
    formatSQL();
    return;
  }
  if (ev.key === 'Tab') {
    ev.preventDefault();
    const start = editorEl.selectionStart;
    const end = editorEl.selectionEnd;
    editorEl.value = editorEl.value.slice(0, start) + '  ' + editorEl.value.slice(end);
    editorEl.selectionStart = editorEl.selectionEnd = start + 2;
    onEditorChange();
  }
});
editorEl.addEventListener('input', onEditorChange);


/* ---------------- 设置（落盘节奏 / 端口 / 密码） ---------------- */

const settingsPanel = document.getElementById('settingsPanel');
// JS 应用页的面板：syncTopNav 等函数会用到，声明放在和其它面板一起的位置，
// 避免"函数在声明前被调用"时踩 TDZ。
const jsappPanel = document.getElementById('jsappPanel');
const jsappBody = document.getElementById('jsappBody');
// 单个脚本的查看面板（只读）。同样提前声明：syncTopNav 会读它的显隐。
const jsfilePanel = document.getElementById('jsfilePanel');
const jsfileNotice = document.getElementById('jsfileNotice');
const jsfileEditorEl = document.getElementById('jsfileEditor');
const settingsBody = document.getElementById('settingsBody');
const settingsHint = document.getElementById('settingsHint');
let settingsData = null;

function setHint(msg, kind) {
  settingsHint.textContent = msg || '';
  settingsHint.className = 'modal-hint' + (kind ? ' ' + kind : '');
}

async function openSettings() {
  // 设置和监控是同级页面：开一个就收另一个，别让两层 fixed 叠着。
  // 顺序有讲究 —— 先收监控（它没有未保存状态），再显示设置。
  toggleMonitor(false);
  settingsPanel.classList.remove('hidden');
  const dbTag = document.getElementById('settingsDB');
  const sel = document.getElementById('dbSelect');
  if (dbTag && sel && sel.value) dbTag.textContent = sel.value;
  syncTopNav();
  settingsBody.innerHTML = '';
  setHint('加载中…', '');
  try {
    const d = await api('/api/config');
    if (d.error) {
      settingsBody.appendChild(el('div', 'set-warn', d.error));
      setHint('');
      return;
    }
    settingsData = d;
    renderSettings();
    setHint('');
  } catch (e) {
    settingsBody.appendChild(el('div', 'set-warn', '读取配置失败：' + e.message));
  }
}

function closeSettings(force) {
  // 有未保存的改动就拦一下：这些输入框在五个分组里，随手点 × 就丢得没痕迹。
  // 保存成功走的是 closeSettings(true)，不该被自己拦。
  if (!force) {
    const n = dirtyIds().length + (setClearPw ? 1 : 0);
    if (n && !confirm('有 ' + n + ' 处改动还没保存，确定关闭？')) return;
  }
  settingsPanel.classList.add('hidden');
  syncTopNav();
}

function setRow(labelText, input, unit) {
  const row = el('div', 'set-row');
  const lab = el('label', '', labelText);
  if (input.id) lab.htmlFor = input.id;
  row.appendChild(lab);
  row.appendChild(input);
  if (unit) row.appendChild(el('span', 'unit', unit));
  return row;
}

function numInput(id, val, min, max) {
  const i = document.createElement('input');
  i.type = 'number';
  i.id = id;
  i.value = String(val);
  if (min !== undefined) i.min = String(min);
  if (max !== undefined) i.max = String(max);
  return i;
}

function textInput(id, val, placeholder, type) {
  const i = document.createElement('input');
  i.type = type || 'text';
  i.id = id;
  i.value = val || '';
  if (placeholder) i.placeholder = placeholder;
  return i;
}

function checkInput(id, checked) {
  const i = document.createElement('input');
  i.type = 'checkbox';
  i.id = id;
  i.checked = !!checked;
  return i;
}

/* ---- 设置：五个分组 ----
   分组只解决「找得到」，保存仍然是一次整体提交。切组不重新渲染 DOM，
   否则在「连接」里改了一半再去看「性能」，回来改动就丢了。 */
const SET_PANES = [
  { id: 'conn', name: '连接', render: renderConnPane },
  { id: 'site', name: '站点', render: renderSitePane },
  { id: 'sec', name: '安全', render: renderSecPane },
  { id: 'perf', name: '性能', render: renderPerfPane },
  { id: 'look', name: '外观', render: renderLookPane },
  { id: 'data', name: '数据', render: renderDataPane },
];

const settingsTabs = document.getElementById('settingsTabs');
const settingsDirty = document.getElementById('settingsDirty');
let setPane = 'conn';
let setClearPw = false; // 点了「清除」：保存时把已有密码清掉

function buildSettingsTabs() {
  settingsTabs.innerHTML = '';
  for (const p of SET_PANES) {
    const b = el('button', 'set-tab');
    b.type = 'button';
    b.dataset.pane = p.id;
    b.setAttribute('role', 'tab');
    b.textContent = p.name;
    b.addEventListener('click', () => setSettingsPane(p.id));
    settingsTabs.appendChild(b);
  }
}

function setSettingsPane(id) {
  if (!SET_PANES.some(p => p.id === id)) id = 'conn';
  setPane = id;
  for (const b of settingsTabs.children) {
    const on = b.dataset.pane === id;
    b.classList.toggle('on', on);
    b.setAttribute('aria-selected', String(on));
  }
  for (const box of settingsBody.querySelectorAll('.set-pane')) {
    box.classList.toggle('hidden', box.dataset.pane !== id);
  }
  settingsBody.scrollTop = 0;
  refreshFooter();
}

// dirtyIds 返回「和打开时不一样」的输入框数量依据。
// 只比 value/checked，不比 disabled —— PG 端口灰着的时候值仍然要能提交。
function dirtyIds() {
  const out = [];
  for (const n of settingsBody.querySelectorAll('input')) {
    if (n.dataset.init === undefined) continue;
    const cur = n.type === 'checkbox' ? String(n.checked) : n.value;
    if (cur !== n.dataset.init) out.push(n.id || n.name || 'input');
  }
  return out;
}

// invalidInputs 把超出 min/max 的输入框标红并返回，用来挡住「端口填了 70000 再点保存」。
function invalidInputs() {
  const bad = [];
  for (const n of settingsBody.querySelectorAll('input[type="number"]')) {
    if (n.disabled) {
      n.classList.remove('bad');
      continue;
    }
    const v = n.value.trim();
    const num = Number(v);
    const ok = v !== '' && Number.isFinite(num) &&
      (n.min === '' || num >= Number(n.min)) &&
      (n.max === '' || num <= Number(n.max));
    n.classList.toggle('bad', !ok);
    if (!ok) bad.push(n);
  }
  return bad;
}

function refreshDirty() {
  const bad = invalidInputs();
  const n = dirtyIds().length + (setClearPw ? 1 : 0);
  if (bad.length) {
    settingsDirty.textContent = bad.length + ' 处输入不合法';
    settingsDirty.className = 'modal-hint err';
  } else if (n) {
    settingsDirty.textContent = n + ' 处未保存';
    settingsDirty.className = 'modal-hint dirty';
  } else {
    settingsDirty.textContent = '';
    settingsDirty.className = 'modal-hint';
  }
  const btn = document.getElementById('btnSettingsSave');
  btn.disabled = bad.length > 0 || !settingsData || !settingsData.runtime.canEdit;
  refreshFooter();
}

// 「外观」是浏览器本地偏好、不进保存，所以这一页没有改动时底部按钮就是「关闭」；
// 如果还压着别处的改动，按钮仍然是「保存并应用」，别让人以为没处可存。
function refreshFooter() {
  const btn = document.getElementById('btnSettingsSave');
  const dirty = dirtyIds().length + (setClearPw ? 1 : 0);
  if (setPane === 'look' && dirty === 0 && settingsData && settingsData.runtime.canEdit) {
    btn.textContent = '关闭';
    btn.dataset.mode = 'close';
  } else {
    btn.textContent = '保存并应用';
    btn.dataset.mode = 'save';
  }
}

function statLine(k, v) {
  const s = el('span', '', k + ' ');
  s.appendChild(el('b', '', v));
  return s;
}

/* ---- 连接：账号、端口、监听 ---- */
function renderConnPane(box, d, rt) {
  box.appendChild(el('div', 'set-lead',
    '账号和端口都属于「怎么连进来」，改完立即生效。'));

  box.appendChild(setRow('用户名', textInput('setAuthUser', d.auth.user, 'godb')));

  const pwWrap = el('div', 'pw-wrap');
  const pw = textInput('setAuthPassword', '', d.auth.hasPassword ? '已设置，留空则不修改' : '设置密码', 'password');
  pwWrap.appendChild(pw);
  if (d.auth.hasPassword) {
    pwWrap.appendChild(el('span', 'set-badge ok', '已设置'));
    const clearBtn = el('button', 'set-linkbtn', '清除');
    clearBtn.type = 'button';
    clearBtn.title = '保存时清掉已有密码';
    clearBtn.addEventListener('click', () => {
      setClearPw = !setClearPw;
      clearBtn.textContent = setClearPw ? '取消清除' : '清除';
      clearBtn.classList.toggle('on', setClearPw);
      pw.disabled = setClearPw;
      pw.value = '';
      refreshDirty();
    });
    pwWrap.appendChild(clearBtn);
  }
  box.appendChild(setRow('密码', pwWrap));
  box.appendChild(el('div', 'set-hint',
    '密码以 PBKDF2-SHA256 哈希存在配置文件里，接口不会回显；留空表示保持不变。'));

  box.appendChild(el('div', 'set-sec', '端口'));
  box.appendChild(setRow('控制台端口', numInput('setHTTPPort', d.network.httpPort, 1, 65535),
    '当前 ' + (rt.httpAddr || '—')));
  box.appendChild(setRow('PostgreSQL', checkInput('setPGEnabled', d.network.pgEnabled), '启用 PG 协议端口'));
  const pgPort = numInput('setPGPort', d.network.pgPort, 1, 65535);
  pgPort.disabled = !d.network.pgEnabled;
  box.appendChild(setRow('PG 端口', pgPort, '当前 ' + (rt.pgAddr || '未启用')));
  box.appendChild(el('div', 'set-hint',
    '改控制台端口后要用新地址重新打开页面；改 PG 端口会断开现有客户端，重连即可。'));

  const pgEnabled = box.querySelector('#setPGEnabled');
  pgEnabled.addEventListener('change', () => {
    pgPort.disabled = !pgEnabled.checked;
    refreshDirty();
  });
}


/* ---- 站点：一个端口一套脚本 ----
   两件事分得很清，页面上也必须分开写：
   - 「启用」是存盘的（重启后还这样），走保存按钮；
   - 「停止 / 启动」只改本次进程的监听，不写配置 —— 临时停一下看看用这个。
   所以这里的启停按钮是直接打 /api/sites，不碰未保存的其他改动。 */

// siteRuntimes 记住每个站点的实际运行状态（名字 → {running, addr, error}）。
// 单独存一份是因为「配置」和「在跑」不是一回事：enabled 写了 true，
// 端口被占时照样起不来，那种情况必须显示出来。
let siteRuntimes = {};

function renderSitePane(box, d, rt) {
  box.appendChild(el('div', 'set-lead',
    '每个站点一个端口、一套脚本（web/<站点名>/）和一套静态资源。控制台只在主站点上，' +
    '其余站点只有 /app/* 与 /wwwroot/*。'));

  const sites = (d.sites && d.sites.length) ? d.sites
    : [{ name: 'default', port: d.network.httpPort, remote: d.network.httpRemote, dbs: ['*'] }];

  // 运行状态可能和这份 data 是同一批拿的（configView 里带过来了）
  siteRuntimes = {};
  for (const st of (d.siteStates || [])) siteRuntimes[st.name.toLowerCase()] = st;

  const list = el('div', 'set-sites');
  for (const site of sites) list.appendChild(siteCard(site, d, rt));
  box.appendChild(list);

  const add = el('button', 'btn btn-sm', '+ 新增站点');
  add.type = 'button';
  add.addEventListener('click', () => {
    const card = siteCard({ name: '', port: '', dbs: [], enabled: true, isNew: true }, d, rt);
    list.appendChild(card);
    // 新行的初值也要记下来，否则「几处未保存」数不准
    for (const n of card.querySelectorAll('input')) {
      n.dataset.init = n.type === 'checkbox' ? String(n.checked) : n.value;
    }
    card.querySelector('[data-f="name"]').focus();
    refreshDirty();
  });
  box.appendChild(add);

  box.appendChild(el('div', 'set-hint',
    '站点名同时是目录名：web/<站点名>/。名称只能用 [a-z0-9_]，建好之后不能再改（要改名就新建一个、把脚本搬过去）。' +
    '「可访问的库」留空或填 * 表示不限。'));
  box.appendChild(el('div', 'set-warn',
    '浏览器的 cookie 不区分端口：两个站点之间会话与「当前库」按站点分开记，但同一个站点内的切换会互相影响。' +
    '站点不是安全边界 —— PG 端口仍然是一个端口服务所有库。'));
}

// siteCard 画一个站点。主站点的端口与远程开关是只读的（它们跟「连接」「安全」两页走）。
function siteCard(site, d, rt) {
  const main = String(site.name).toLowerCase() === String(d.mainSite || 'default').toLowerCase();
  const isNew = !!site.isNew;
  const card = el('div', 'set-site');
  if (!isNew) card.dataset.name = site.name;

  const head = el('div', 'set-site-head');
  if (isNew) {
    const ni = document.createElement('input');
    ni.type = 'text';
    ni.placeholder = '站点名，比如 blog';
    ni.dataset.f = 'name';
    ni.className = 'set-site-name';
    head.appendChild(ni);
  } else {
    const nm = el('span', 'set-site-name', site.name);
    head.appendChild(nm);
    if (main) head.appendChild(el('span', 'set-badge ok', '主站点 · 控制台'));
  }

  // 状态徽标：没起来要说清楚为什么
  const runtime = siteRuntimes[String(site.name).toLowerCase()];
  const badge = el('span', 'set-badge set-site-badge');
  if (isNew) {
    badge.textContent = '未保存';
    badge.className = 'set-badge set-site-badge';
  } else if (runtime && runtime.running) {
    badge.textContent = '运行中 ' + runtime.addr;
    badge.className = 'set-badge set-site-badge ok';
  } else if (runtime && runtime.error) {
    badge.textContent = '未启动：' + runtime.error;
    badge.className = 'set-badge set-site-badge err';
    badge.title = runtime.error;
  } else {
    badge.textContent = '未运行';
    badge.className = 'set-badge set-site-badge';
  }
  head.appendChild(badge);

  const ops = el('div', 'set-site-ops');
  if (!isNew && runtime) {
    const running = !!runtime.running;
    if (main) {
      // 主站点停了就再也起不回来（控制台在它上面），后端也会拒，这里干脆不给按钮
      const s = el('span', 'set-hint', '主站点常驻');
      ops.appendChild(s);
    } else {
      const b = el('button', 'btn btn-sm', running ? '停止' : '启动');
      b.type = 'button';
      b.title = '只改本次进程的监听，不写配置文件（重启后按「启用」走）';
      b.addEventListener('click', async () => {
        b.disabled = true;
        try {
          const res = await fetch('/api/sites?action=' + (running ? 'stop' : 'start') +
            '&name=' + encodeURIComponent(site.name), { method: 'POST' });
          const data = await res.json().catch(() => ({}));
          if (data.error) {
            setHint(data.error, 'err');
          } else {
            setHint('');
            toast('站点 ' + site.name + (running ? ' 已停止' : ' 已启动'));
          }
        } catch (e) {
          setHint('操作失败：' + e.message, 'err');
        }
        await refreshSiteRuntimes();
        b.disabled = false;
      });
      ops.appendChild(b);
    }
    if (!main) {
      const del = el('button', 'set-linkbtn', '删除');
      del.type = 'button';
      del.title = '从配置里移除这个站点（保存后生效；目录不会删）';
      del.addEventListener('click', () => {
        card.remove();
        refreshDirty();
      });
      ops.appendChild(del);
    }
  } else if (isNew) {
    const del = el('button', 'set-linkbtn', '删除');
    del.type = 'button';
    del.addEventListener('click', () => { card.remove(); refreshDirty(); });
    ops.appendChild(del);
  }
  head.appendChild(ops);
  card.appendChild(head);

  const grid = el('div', 'set-site-grid');

  // 端口
  const portWrap = el('label', 'set-site-field');
  portWrap.appendChild(el('span', '', '端口'));
  if (main) {
    // 只读：真正的主人还是「连接」页的控制台端口（-http 也改它）
    const t = el('span', 'set-site-ro', String(d.network.httpPort) + '（跟「连接」页的控制台端口走）');
    portWrap.appendChild(t);
  } else {
    const pi = document.createElement('input');
    pi.type = 'number';
    pi.min = '1';
    pi.max = '65535';
    pi.value = site.port ? String(site.port) : '';
    pi.placeholder = '8081';
    pi.dataset.f = 'port';
    portWrap.appendChild(pi);
  }
  grid.appendChild(portWrap);

  // 可访问的库
  const dbWrap = el('label', 'set-site-field');
  dbWrap.appendChild(el('span', '', '可访问的库'));
  const di = document.createElement('input');
  di.type = 'text';
  di.dataset.f = 'dbs';
  di.value = (site.dbs && site.dbs.length) ? site.dbs.join(', ') : '*';
  di.placeholder = '* 或 blog, shop';
  dbWrap.appendChild(di);
  grid.appendChild(dbWrap);

  // 默认库
  const defWrap = el('label', 'set-site-field');
  defWrap.appendChild(el('span', '', '默认库'));
  const dfi = document.createElement('input');
  dfi.type = 'text';
  dfi.dataset.f = 'defdb';
  dfi.value = site.defaultDB || '';
  dfi.placeholder = '留空 = 全局默认库';
  defWrap.appendChild(dfi);
  grid.appendChild(defWrap);

  // 远程 / 启用
  const swWrap = el('label', 'set-site-field');
  swWrap.appendChild(el('span', '', '远程 / 启用'));
  const sw = el('span', 'set-site-switches');
  const rWrap = el('label', 'set-site-check');
  const remote = document.createElement('input');
  remote.type = 'checkbox';
  remote.dataset.f = 'remote';
  remote.checked = !!site.remote;
  if (main) {
    // 主站点的监听范围由「安全」页决定
    remote.disabled = true;
    remote.checked = !!d.network.httpRemote;
    remote.title = '主站点是否对外监听跟「安全」页走';
  }
  rWrap.appendChild(remote);
  rWrap.appendChild(el('span', '', '对外'));
  sw.appendChild(rWrap);

  const eWrap = el('label', 'set-site-check');
  const enabled = document.createElement('input');
  enabled.type = 'checkbox';
  enabled.dataset.f = 'enabled';
  enabled.checked = site.enabled !== false;
  if (main) {
    enabled.disabled = true;
    enabled.checked = true;
    enabled.title = '主站点不能停用（控制台在它上面）';
  }
  eWrap.appendChild(enabled);
  eWrap.appendChild(el('span', '', '启用'));
  sw.appendChild(eWrap);
  swWrap.appendChild(sw);
  grid.appendChild(swWrap);

  card.appendChild(grid);
  return card;
}

// collectSites 从 DOM 读回整份站点表（整体替换，不是增量）。
function collectSites() {
  const out = [];
  for (const card of settingsBody.querySelectorAll('.set-site')) {
    const nameEl = card.querySelector('[data-f="name"]');
    const name = String(card.dataset.name || (nameEl ? nameEl.value : '')).trim().toLowerCase();
    const portEl = card.querySelector('[data-f="port"]');
    const dbsEl = card.querySelector('[data-f="dbs"]');
    const defEl = card.querySelector('[data-f="defdb"]');
    const remoteEl = card.querySelector('[data-f="remote"]');
    const enabledEl = card.querySelector('[data-f="enabled"]');
    const site = {
      name: name,
      port: portEl ? Number(portEl.value) || 0 : 0,
      dbs: (dbsEl ? dbsEl.value : '').split(/[,，\s]+/).map((x) => x.trim().toLowerCase()).filter(Boolean),
      defaultDB: (defEl ? defEl.value : '').trim().toLowerCase(),
      remote: !!(remoteEl && remoteEl.checked),
      enabled: !(enabledEl && !enabledEl.checked),
    };
    if (!site.dbs.length) site.dbs = ['*'];
    out.push(site);
  }
  // 主站点的端口与监听范围以 network 为真身：这里如实带上，后端也会以 network 覆盖。
  const mainName = String((settingsData && settingsData.mainSite) || 'default').toLowerCase();
  for (const site of out) {
    if (site.name === mainName) {
      site.port = Number(document.getElementById('setHTTPPort').value) || 0;
      site.remote = document.getElementById('setHTTPRemote').checked;
      site.enabled = true;
    }
  }
  return out;
}

// refreshSiteRuntimes 只刷新状态徽标与启停按钮，不重建输入框
// （重建会把用户没保存的改动顺手抹掉）。
async function refreshSiteRuntimes() {
  let data;
  try {
    data = await api('/api/sites');
  } catch (e) {
    return;
  }
  if (!data || data.error || !data.sites) return;
  siteRuntimes = {};
  for (const st of data.sites) siteRuntimes[st.name.toLowerCase()] = st;
  const mainName = String((settingsData && settingsData.mainSite) || 'default').toLowerCase();
  for (const card of settingsBody.querySelectorAll('.set-site')) {
    const name = card.dataset.name;
    if (!name) continue;
    const st = siteRuntimes[name.toLowerCase()];
    if (!st) continue;
    const badge = card.querySelector('.set-site-badge');
    if (!badge) continue;
    if (st.running) {
      badge.textContent = '运行中 ' + st.addr;
      badge.className = 'set-badge set-site-badge ok';
      badge.title = '';
    } else if (st.error) {
      badge.textContent = '未启动：' + st.error;
      badge.className = 'set-badge set-site-badge err';
      badge.title = st.error;
    } else {
      badge.textContent = '未运行';
      badge.className = 'set-badge set-site-badge';
      badge.title = '';
    }
    const btn = card.querySelector('.set-site-ops button.btn');
    if (btn) btn.textContent = st.running ? '停止' : '启动';
  }
}

/* ---- 安全：暴露面都放这一组 ---- */
function renderSecPane(box, d, rt) {
  box.appendChild(el('div', 'set-lead', '这里的开关决定「谁能连进来」，改完立即生效。'));

  box.appendChild(setRow('必须密码', checkInput('setRequirePw', d.auth.requirePassword),
    'PG 连接与远程控制台都用它'));
  box.appendChild(setRow('控制台远程', checkInput('setHTTPRemote', d.network.httpRemote),
    '允许其它计算机访问网页控制台（需要上面的密码）'));
  box.appendChild(setRow('PG 远程', checkInput('setPGRemote', d.network.pgRemote),
    '允许其它计算机连接 PG 端口'));
  box.appendChild(el('div', 'set-hint',
    '当前监听：控制台 ' + (rt.httpAddr || '—') + '，PG ' + (rt.pgAddr || '未启用') +
    '。关掉远程时只绑定 127.0.0.1。'));

  /* 远程 = 把「执行任意 SQL」放到局域网上：
     - 没密码时后端直接拒绝保存（Validate 里那条），这里先给个提示，别等人点了保存才知道；
     - 本机访问永远不用登录，所以这个密码只对「别的机器」生效。 */
  const remoteBox = box.querySelector('#setHTTPRemote');
  const remoteHint = el('div', 'set-warn');
  const syncRemoteHint = () => {
    // 这一页只认「服务器上已有密码，且这次没勾清除」；在「连接」页刚敲进输入框、
    // 还没保存的密码这里看不到，所以提示里让用户先保存再回来开远程。
    const hasPw = d.auth.hasPassword && !setClearPw;
    const pendingClear = setClearPw;
    if (!remoteBox.checked) {
      remoteHint.classList.add('hidden');
      return;
    }
    remoteHint.classList.remove('hidden');
    if (pendingClear || !hasPw) {
      remoteHint.textContent = '要开远程，先在「连接」页设置控制台密码 —— 否则局域网里任何人都能执行任意 SQL。'
        + '（没有密码时保存会被拒绝。）';
    } else {
      remoteHint.textContent = '远程访问需要登录：用「连接」页的用户名 + 密码登录。'
        + '本机（127.0.0.1）打开仍然免登录。';
    }
  };
  remoteBox.addEventListener('change', syncRemoteHint);
  box.appendChild(remoteHint);
  syncRemoteHint();

  box.appendChild(el('div', 'set-warn',
    '网页控制台从远程访问时必须登录（本机免登录）；PG 协议是明文传输（没有 TLS），' +
    '跨公网请自行套隧道。配置的修改只接受本机请求，远程登录后也只能查数据、改不了设置。'));

  // 远程登录进来的人需要一个出口，否则只能清 cookie
  if (rt.canEdit === false) {
    const out = el('button', 'btn btn-sm', '退出登录');
    out.type = 'button';
    out.addEventListener('click', async () => {
      try { await fetch('/api/logout', { method: 'POST' }); } catch (e) { /* 跳走就行 */ }
      location.replace('/login');
    });
    box.appendChild(setRow('登录状态', out, '当前从远程访问，已登录'));
  }
}

/* ---- 性能：并发、内存、落盘 ---- */
function renderPerfPane(box, d, rt) {
  box.appendChild(el('div', 'set-lead', '并发 / 内存 / 落盘 / 计时：改完立即生效（缓冲池除外）。'));

  box.appendChild(el('div', 'set-sec', '并发'));
  const pf = d.performance || {};
  box.appendChild(setRow('最大并发数', numInput('setPerfMaxConc', pf.maxConcurrent ?? 32, 0, 10000)));
  box.appendChild(setRow('排队上限', numInput('setPerfMaxQueued', pf.maxQueued ?? 10000, 0, 100000)));
  box.appendChild(el('div', 'set-hint',
    '同时执行 SQL 的上限（0 = 不限），超出的排队；排队超过上限快速失败（SQLSTATE 53300）。' +
    '这一层是削峰用的；真正防雪崩的是排队超时（在「监控」面板设）。'));
  // 连接上限是**推导值**，不给输入框：它等于并发数 + 排队上限。
  // 为什么不让人单独填：一个连接同一时刻只执行一条 SQL（客户端 pipeline 连发
  // 也只能串行），所以第 (并发 + 排队 + 1) 个连接必然既拿不到执行槽、又排不进队，
  // 连上来只会立刻被 53300 拒掉。单独给一个数就必然出现「排队 1 万、连接只有 100」
  // 这种配法 —— 那 1 万里的一大截永远用不到。
  const connMax = (rt && rt.maxConns != null) ? rt.maxConns
    : ((pf.maxConcurrent ?? 32) > 0 && (pf.maxQueued ?? 10000) > 0
      ? (pf.maxConcurrent ?? 32) + (pf.maxQueued ?? 10000) : 0);
  box.appendChild(el('div', 'set-hint',
    '连接上限 = 并发数 + 排队上限 = ' + (connMax > 0 ? connMax : '不限')
    + '（自动推导，不用单独设）。再多连一个也排不上队，连上来就会被拒（53300 too many clients）。'));

  box.appendChild(el('div', 'set-sec', '计时'));
  box.appendChild(setRow('高精度计时（TSC）', checkInput('setHighRes', pf.highResTimer !== false)));
  box.appendChild(el('div', 'set-hint',
    '用 CPU 的时间戳计数器计时，刻度约 0.5ns；关掉就用系统时钟。'
    + '平台不支持、CPU 没有恒定 TSC、或标定失败时会自动退回系统时钟 —— 只是变粗，不会出错。'));
  // 开关写着「开」不代表真的在用：标定要 1.5 秒，平台也可能不支持。
  // 所以把「此刻实际用的是哪个时钟」如实写出来。
  box.appendChild(el('div', 'set-note', '当前：' + timerLine(d.timer)));

  box.appendChild(el('div', 'set-sec', '内存'));
  box.appendChild(setRow('缓冲池页数', numInput('setPoolPages', d.storage.bufferPoolPages, 0, 1048576), '页'));
  box.appendChild(el('div', 'set-hint',
    '一页 8KB，全库共享（不是每张表各一份）。池满后久未访问的页会被淘汰。' +
    '默认 4096 页 = 32MB；改完要重启才生效。'));

  box.appendChild(el('div', 'set-sec', '落盘节奏'));
  box.appendChild(setRow('每多少次提交', numInput('setCpCommits', d.storage.checkpointCommits, 0, 1000000), '次'));
  box.appendChild(setRow('每隔多少秒', numInput('setCpSeconds', d.storage.checkpointSeconds, 0, 86400), '秒'));
  box.appendChild(setRow('WAL 超过', numInput('setCpWALMB', d.storage.checkpointWalMB, 0, 65536), 'MB'));
  box.appendChild(el('div', 'set-hint',
    '三条任一满足就落盘（刷脏页 + 轮转 WAL），填 0 关闭该条。提交时的 fsync 始终同步执行。'));  /* ---- 脚本（gojs）----
     /app/* 执行数据目录 web/ 下的 .js 脚本。这里只放开关和超时：
     脚本内容是用户自己的文件，控制台不提供在线编辑（改了保存即生效）。 */
  box.appendChild(el('div', 'set-sec', '脚本'));
  const js = d.jsapp || {};
  box.appendChild(setRow('启用 /app/*', checkInput('setJSEnabled', js.enabled !== false),
    'data 目录 web/ 下的 .js 作为接口对外服务'));
  box.appendChild(setRow('执行超时', numInput('setJSTimeout', js.timeoutSec || 5, 1, 300), '秒'));
  box.appendChild(el('div', 'set-hint',
    '脚本里的一切是同步的：db.query 直接返回结果。超时到点会中断执行并返回 500 ——'
    + ' 死循环不会一直占着 CPU 和表锁。'
    + ' 注意 /app/* 不做登录校验，远程开放时由脚本自己判断。'));

  /* 出网（fetch）：默认关。开了之后脚本能"往外伸手"，所以内网要白名单。
     白名单写错等于没写，所以下面这行小字必须说清三种写法。 */
  const fe = js.fetch || {};
  box.appendChild(setRow('允许出网 fetch', checkInput('setJSFetch', !!fe.enabled),
    '默认只放行公网地址'));
  const hosts = (fe.allowHosts || []).join('\n');
  const ta = document.createElement('textarea');
  ta.id = 'setJSFetchHosts';
  ta.className = 'set-textarea';
  ta.rows = 3;
  ta.placeholder = '10.0.0.5\n192.168.1.0/24\napi.internal';
  ta.value = hosts;
  box.appendChild(setRow('内网白名单', ta, '一行一个'));
  box.appendChild(setRow('响应上限', numInput('setJSFetchMaxKB', fe.maxKB || 1024, 1, 8192), 'KB'));
  box.appendChild(setRow('单次超时', numInput('setJSFetchTimeout', fe.timeoutMs || 3000, 100, 60000), '毫秒'));
  box.appendChild(el('div', 'set-hint',
    '回环、私有段、链路本地、组播默认一律拒绝 —— 挡的是"脚本去访问数据库自己的端口"。'
    + ' 要连内网接口就把地址写进白名单：单个 IP、CIDR（192.168.1.0/24）或主机名都行。'
    + ' 出网失败（连不上、超时）不抛错，回应对象里的 error 由脚本自己判断。'));

  /* 跨域：别的端口/域名上的页面要调这里，就需要这几个头。
     默认关 —— 开了等于任何网站都能用访客浏览器打你的接口。 */
  const co = js.cors || {};
  box.appendChild(setRow('允许跨域 CORS', checkInput('setJSCors', !!co.enabled),
    '给 /app/* 与 /wwwroot/* 加 CORS 头'));
  const coTa = document.createElement('textarea');
  coTa.id = 'setJSCorsOrigins';
  coTa.className = 'set-textarea';
  coTa.rows = 3;
  coTa.placeholder = 'http://localhost:3000\nhttp://127.0.0.1:5173';
  coTa.value = (co.origins || []).join('\n');
  box.appendChild(setRow('允许的来源', coTa, '一行一个，留空=任意'));
  box.appendChild(setRow('允许携带 cookie', checkInput('setJSCorsCreds', !!co.credentials),
    '这一档风险最高'));
  box.appendChild(setRow('预检缓存', numInput('setJSCorsMaxAge', co.maxAgeSec || 600, 0, 86400), '秒'));
  box.appendChild(el('div', 'set-hint',
    '预检（浏览器发的 OPTIONS）由服务端直接答，不执行脚本。来源要写全：'
    + '协议 + 主机 + 端口（http://localhost:3000），末尾不要带斜杠。'
    + ' 允许携带 cookie 之后，来源不能再是"任意"，实际上等于任何网站都能以访客身份操作这里。'));


}

// timerLine 把后端返回的计时状态说成一句人话。
function timerLine(tm) {
  if (!tm) return '未知';
  const gran = tm.granNs > 0 ? fmtDur(tm.granNs) : '—';
  if (tm.active) {
    return 'TSC 已启用 · ' + (tm.freqHz / 1e9).toFixed(2) + ' GHz · 刻度 ' + gran;
  }
  if (!tm.enabled) return '系统时钟（已关闭高精度计时）· 刻度 ' + gran;
  if (!tm.supported) return '系统时钟 · ' + (tm.reason || '此平台不需要 TSC') + ' · 刻度 ' + gran;
  return '系统时钟 · ' + (tm.reason || '未启用') + ' · 刻度 ' + gran;
}

/* ---- 外观：浏览器本地偏好 ---- */
function renderLookPane(box) {
  box.appendChild(el('div', 'set-lead',
    '皮肤和字号改完立刻生效，只存在这台浏览器，不用保存。'));

  const curTheme = document.documentElement.getAttribute('data-theme') || 'dark';
  const picks = el('div', 'theme-picks');
  for (const t of THEME_LIST) {
    const btn = el('button', 'theme-pick');
    btn.type = 'button';
    btn.dataset.theme = t.id;
    btn.setAttribute('aria-pressed', String(t.id === curTheme));
    btn.appendChild(el('span', 'theme-dot theme-dot-' + t.id));
    btn.appendChild(el('span', '', t.name));
    picks.appendChild(btn);
  }
  box.appendChild(picks);

  const fsCtl = el('div', 'fs-ctl');
  fsCtl.setAttribute('role', 'group');
  fsCtl.setAttribute('aria-label', '字号');
  const fsMinus = el('button', 'fs-btn', 'A−');
  fsMinus.type = 'button';
  fsMinus.dataset.fsStep = '-1';
  fsMinus.title = '缩小字号';
  const fsVal = el('span', 'fs-value', currentFsPct() + '%');
  fsVal.title = '当前字号';
  const fsPlus = el('button', 'fs-btn', 'A+');
  fsPlus.type = 'button';
  fsPlus.dataset.fsStep = '1';
  fsPlus.title = '放大字号';
  fsCtl.appendChild(fsMinus);
  fsCtl.appendChild(fsVal);
  fsCtl.appendChild(fsPlus);
  box.appendChild(setRow('字号', fsCtl));
  box.appendChild(el('div', 'set-hint',
    '这一页没有「保存」这回事：改了就生效，底部按钮会变成「关闭」。'));
}

/* ---- 数据：危险操作 + 现状 ---- */
function renderDataPane(box, d, rt) {
  /* ---- 备份 / 恢复 ----
     备份走服务端导出（/api/backup 直接下载 .sql）；恢复不新开接口 ——
     「导入一份 SQL」本来就是这个库最擅长的事，直接把文件内容当 SQL 执行。
     两个都比「清空当前库」低一档风险，所以单独一组，不和危险操作混在一起。 */
  box.appendChild(el('div', 'set-sec', '备份与恢复'));

  const bkActs = el('div', 'set-actions');
  const bkBtn = el('button', 'btn btn-ghost btn-sm', '下载备份 (.sql)');
  bkBtn.type = 'button';
  bkBtn.title = '导出当前库的表结构、数据与索引';
  bkBtn.addEventListener('click', () => {
    const name = currentDBName() || 'godb';
    location.href = '/api/backup?name=' + encodeURIComponent(name);
  });
  const rsBtn = el('button', 'btn btn-ghost btn-sm', '从备份恢复…');
  rsBtn.type = 'button';
  rsBtn.title = '选一个 .sql 文件，在当前库里执行';
  rsBtn.addEventListener('click', () => restoreFile.click());
  const restoreFile = document.createElement('input');
  restoreFile.type = 'file';
  restoreFile.accept = '.sql,text/plain';
  restoreFile.className = 'hidden';
  bkActs.appendChild(bkBtn);
  bkActs.appendChild(rsBtn);
  box.appendChild(setRow('数据', bkActs));
  box.appendChild(restoreFile);
  box.appendChild(el('div', 'set-hint',
    '备份是整个库的 SQL 文本（表结构 + 数据 + 索引 + 自增序列对齐），可以直接当 SQL 执行，' +
    '也可以只挑其中一张表恢复。恢复是**逐条执行**：遇到「表已存在」就会停下，' +
    '所以恢复到空库最稳。'));

  restoreFile.addEventListener('change', async () => {
    const f = restoreFile.files && restoreFile.files[0];
    restoreFile.value = '';   // 允许连续选同一个文件
    if (!f) return;
    let text = '';
    try {
      text = await f.text();
    } catch (e) {
      toast('读不了这个文件：' + (e && e.message ? e.message : e), true);
      return;
    }
    if (!text.trim()) {
      toast('这个文件是空的', true);
      return;
    }
    const cur = currentDBName() || 'godb';
    const ok = await confirmDanger({
      title: '从备份恢复',
      desc: `把「${f.name}」（${fmtBytes(f.size)}）当作 SQL 在「${cur}」里跑一遍。` +
        '同名表已存在会报错并停下，建议恢复到空库。',
      items: [],
      word: cur,
      okText: '执行导入',
    });
    if (!ok) return;

    const hint = document.getElementById('settingsHint');
    if (hint) hint.textContent = '正在导入…';
    let r;
    try {
      r = await api('/api/query', { sql: text });
    } catch (e) {
      if (hint) hint.textContent = '';
      toast('导入失败：' + (e && e.message ? e.message : e), true);
      return;
    }
    const n = (r.results || []).length;
    if (r.error) {
      if (hint) hint.textContent = '导入中断：' + (r.error.message || r.error);
      showPaneError(r.error);
      toast('导入中断：' + (r.error.message || r.error), true, 8000);
      await loadSchema();
      return;
    }
    if (hint) hint.textContent = `导入完成：${n} 条语句`;
    toast(`导入完成：执行了 ${n} 条语句`, false, 5000);
    await loadSchema();
  });

  const danger = el('div', 'set-danger');
  danger.appendChild(el('div', 'set-sec', '危险操作'));
  const acts = el('div', 'set-actions');
  const sampleBtn = el('button', 'btn btn-ghost btn-sm', '载入示例数据');
  sampleBtn.type = 'button';
  sampleBtn.title = '清空当前库并重建 departments / employees';
  sampleBtn.addEventListener('click', loadSample);
  const resetBtn = el('button', 'btn btn-ghost btn-sm btn-danger-text', '清空当前库');
  resetBtn.type = 'button';
  resetBtn.title = '删除当前库里的所有表（不可撤销）';
  resetBtn.addEventListener('click', resetDatabase);
  acts.appendChild(sampleBtn);
  acts.appendChild(resetBtn);
  danger.appendChild(setRow('维护', acts));
  danger.appendChild(el('div', 'set-hint',
    '两条都要手打库名才能确认（防手滑），且只作用于当前库（' +
    ((document.getElementById('dbBadge') || {}).textContent || '当前库') +
    '）。删掉的东西会先进回收站，停服后可用 -restore-trash 找回。'));
  box.appendChild(danger);

  box.appendChild(el('div', 'set-sec', '当前状态'));
  const cp = rt.checkpoint || {};
  const stats = el('div', 'set-stats');
  stats.appendChild(statLine('累计落盘', (cp.runs || 0) + ' 次'));
  stats.appendChild(statLine('上次落盘', cp.lastAt ? (cp.secondsAgo || 0) + ' 秒前' : '尚未'));
  stats.appendChild(statLine('之后已提交', (cp.commitsSince || 0) + ' 次'));
  stats.appendChild(statLine('上次写入', fmtBytes(cp.bytesWritten || 0)));
  stats.appendChild(statLine('累计写入', fmtBytes(cp.bytesTotal || 0)));
  stats.appendChild(statLine('当前 WAL', fmtBytes(cp.walBytes || 0)));
  const dbN = rt.databases || 1;
  stats.appendChild(statLine('库数', dbN + ' 个'));
  stats.appendChild(statLine('数据文件', fmtBytes(rt.dataBytes || 0)));
  // 多库时这些是全部库的合计，得写清楚，否则会以为「数据丢了 / 变多了」
  stats.appendChild(statLine('表 / 行数', (rt.tables || 0) + ' / ' + (rt.rows || 0) + (dbN > 1 ? '（全部库合计）' : '')));
  box.appendChild(stats);
  if (dbN > 1) {
    box.appendChild(el('div', 'set-hint',
      '以上表数、行数、数据文件都是 ' + dbN + ' 个库的合计。各库的明细在「表结构」标题旁的库名里。'));
  }
}

function renderSettings() {
  const d = settingsData;
  const rt = d.runtime || {};
  settingsBody.innerHTML = '';
  settingsTabs.innerHTML = '';
  setClearPw = false;

  if (!rt.canEdit) {
    settingsBody.appendChild(el('div', 'set-readonly',
      '当前连接来自 ' + (rt.clientIp || '远程序') + '，只能查看。配置的写操作只接受本机（127.0.0.1）请求。'));
  }
  // 告警是「你选的组合有坑」，不属于某一组，放在最上面始终可见
  for (const w of (d.warnings || [])) settingsBody.appendChild(el('div', 'set-warn', w));

  buildSettingsTabs();
  for (const p of SET_PANES) {
    const box = el('div', 'set-pane');
    box.dataset.pane = p.id;
    p.render(box, d, rt);
    settingsBody.appendChild(box);
  }

  // 记住初值：底部「N 处未保存」和关窗确认都靠它
  for (const n of settingsBody.querySelectorAll('input')) {
    n.dataset.init = n.type === 'checkbox' ? String(n.checked) : n.value;
    n.addEventListener('input', refreshDirty);
    n.addEventListener('change', refreshDirty);
  }

  if (!rt.canEdit) {
    // 远程只能查看：输入框全灰。外观是本地偏好，仍然可以点。
    for (const n of settingsBody.querySelectorAll('input')) n.disabled = true;
    for (const n of settingsBody.querySelectorAll('.set-pane:not([data-pane="look"]) button')) n.disabled = true;
  }

  if (!SET_PANES.some(p => p.id === setPane)) setPane = 'conn';
  setSettingsPane(setPane);
  // 刚建出来的按钮需要拿到当前档位的 disabled 状态
  applyFontScale(currentFsPct(), false);
  refreshDirty();
}

async function saveSettings() {
  if (!settingsData || !settingsData.runtime.canEdit) return;
  if (invalidInputs().length) {
    setHint('有输入不合法，先改好再保存', 'err');
    return;
  }
  const val = id => {
    const n = document.getElementById(id);
    const v = parseInt(n.value, 10);
    return isNaN(v) ? 0 : v;
  };
  const beforeAddr = settingsData.runtime.httpAddr;
  const body = {
    storage: {
      checkpointCommits: val('setCpCommits'),
      checkpointSeconds: val('setCpSeconds'),
      checkpointWalMB: val('setCpWALMB'),
      bufferPoolPages: val('setPoolPages'),
    },
    network: {
      httpPort: val('setHTTPPort'),
      httpRemote: document.getElementById('setHTTPRemote').checked,
      pgEnabled: document.getElementById('setPGEnabled').checked,
      pgPort: val('setPGPort'),
      pgRemote: document.getElementById('setPGRemote').checked,
    },
    auth: {
      requirePassword: document.getElementById('setRequirePw').checked,
      user: document.getElementById('setAuthUser').value.trim(),
      password: document.getElementById('setAuthPassword').value,
      clearPassword: setClearPw,
    },
    performance: {
      maxConcurrent: val('setPerfMaxConc'),
      maxQueued: val('setPerfMaxQueued'),
      highResTimer: document.getElementById('setHighRes').checked,
    },
    jsapp: {
      enabled: document.getElementById('setJSEnabled').checked,
      timeoutSec: val('setJSTimeout'),
      cors: {
        enabled: document.getElementById('setJSCors').checked,
        origins: document.getElementById('setJSCorsOrigins').value
          .split('\n').map((s) => s.trim()).filter((s) => s !== ''),
        credentials: document.getElementById('setJSCorsCreds').checked,
        maxAgeSec: val('setJSCorsMaxAge'),
      },
      fetch: {
        enabled: document.getElementById('setJSFetch').checked,
        // 一行一个；顺手去掉空行，免得"多敲了一个回车"变成一条解析失败的白名单
        allowHosts: document.getElementById('setJSFetchHosts').value
          .split('\n').map((s) => s.trim()).filter((s) => s !== ''),
        maxKB: val('setJSFetchMaxKB'),
        timeoutMs: val('setJSFetchTimeout'),
      },
    },
    // 站点：整份带回去（后端也是整体替换）。漏了这一段，保存一次就把所有站点删光。
    sites: collectSites(),
    mainSite: (settingsData && settingsData.mainSite) || 'default',
    // 超时开关不在这页改（在「监控」面板），但后端是按整体替换的，
    // 不原样带回去就会把用户已开的超时清成 0。
    timeouts: settingsData.timeouts || {},
  };
  setHint('保存中…', '');
  try {
    const res = await api('/api/config', body);
    if (res.error) {
      setHint(res.error, 'err');
      return;
    }
    settingsData = res;
    const afterAddr = res.runtime.httpAddr;
    const moved = beforeAddr && afterAddr && beforeAddr !== afterAddr;
    // 存成功就把弹窗收掉：结果交给 toast，用户接着干活，不用再点一次 ×
    // （改监听地址是唯一要「停一下」的情况，toast 多留几秒把它读完）
    // 失败/被拒仍然留在弹窗里 —— 那句错误得贴着出错的输入框看。
    setClearPw = false;
    closeSettings(true); // 已落盘，别再弹「有改动没保存」
    setHint('');
    if (moved) {
      toast('已保存，控制台换到了 ' + afterAddr + '，请用新地址打开页面', false, 9000);
    } else {
      // 高精度计时是「先标定再启用」，1.5 秒内还在用系统时钟 —— 别让人以为没生效
      const tm = res.timer || {};
      if (tm.enabled && !tm.active) {
        toast('设置已保存；高精度计时正在标定，约 2 秒后生效');
      } else if (res.siteWarning) {
        // 配置存下来了，但有站点没起来（端口被占之类）：这不算保存失败，但必须说
        toast('设置已保存；' + res.siteWarning, false, 9000);
      } else {
        toast('设置已保存并生效');
      }
    }
    // 端口/库名相关的东西会变，表结构跟着刷新一次
    loadSchema();
  } catch (e) {
    setHint('保存失败：' + e.message, 'err');
  }
}

/* ---- JS 应用页 ----
   脚本是"放个文件就生效"，所以没人清楚一共有多少接口、哪个在报错。
   这一页只做两件事：列出 web/ 下有什么、以及刚才发生了什么。
   只读 —— 编辑在外部编辑器里做（改完保存，下次请求即生效）。 */
async function openJSApp() {
  toggleMonitor(false);
  if (!settingsPanel.classList.contains('hidden')) closeSettings(true);
  jsappPanel.classList.remove('hidden');
  syncTopNav();
  document.getElementById('jsappDB').textContent =
    (document.getElementById('dbSelect') || {}).value || 'godb';
  jsappBody.innerHTML = '';
  jsappBody.appendChild(el('div', 'set-hint', '加载中…'));
  try {
    const d = await api('/api/jsapp');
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

/* ---- 查看单个脚本 ----
   复用同一个 CodeMirror 实例：换文件只是 setValue，不重建 DOM
   （重建会让滚动位置、撤销历史、光标全部丢掉）。

   高亮用自写的 `gojs` 模式，不用 CM 自带的 javascript 模式 ——
   gojs 没有 var/function/class，用 JS 模式会把 var 染成关键字，
   等于告诉用户"这么写是对的"。 */

let jsfileCM = null;

// 当前打开的脚本状态。dirty 只看"改过没"，etag 用来防覆盖。
const jsfile = {
  path: '', etag: '', meta: '',
  dirty: false,      // 有未保存改动
  canEdit: false,    // 远程会话只能看
  hasError: false,   // 最近一次检查报错（保存前要确认）
  loading: false,    // setValue 期间屏蔽 change
  timer: 0,          // 防抖
};
function jsHintOptions() {
  return {
    hint: (cm) => (window.GojsHint ? window.GojsHint.complete(cm) : null),
    completeSingle: false,       // 只有一个候选时不要替人决定
    completeOnSingleClick: true, // 点一下就该补上（默认要双击，太反直觉）
  };
}

/* ---- 悬停提示（hover）----
   CodeMirror 5 没有内置 hover，自己挂 mousemove + coordsChar。
   只回答一个问题：「光标下这个名字是什么」。给出签名/类型就够，
   不弹重载列表、不画长文档 —— 那会让鼠标划过代码时一直在闪。 */
let jsfHoverEl = null;
let jsfHoverTimer = 0;
let jsfHoverKey = '';

function ensureHoverEl() {
  if (jsfHoverEl) return jsfHoverEl;
  jsfHoverEl = document.createElement('div');
  jsfHoverEl.className = 'jsf-hover hidden';
  document.body.appendChild(jsfHoverEl);
  return jsfHoverEl;
}

function hideHover() {
  clearTimeout(jsfHoverTimer);
  jsfHoverKey = '';
  if (jsfHoverEl) jsfHoverEl.classList.add('hidden');
}

// hoverInfo 决定"这个词值不值得提示"。返回 null 就是什么都不弹。
//
// 取词用 getTokenAt(pos)（不带 precise）：带 precise 时返回的 token 会在光标处
// 截断，`db` 可能只给 "d"，后面所有判断都失效 —— 这个坑踩过一次。
const JS_KEYWORDS = {
  let: 1, const: 1, if: 1, else: 1, for: 1, while: 1, return: 1,
  break: 1, continue: 1, switch: 1, case: 1, default: 1,
  true: 1, false: 1, null: 1,
};

function hoverInfo(cm, pos) {
  const tok = cm.getTokenAt(pos);
  const type = (tok && tok.type) || '';
  // 字符串、注释里不提示（和补全一致）
  if (type.indexOf('string') >= 0 || type.indexOf('comment') >= 0) return null;

  const line = cm.getLine(pos.line) || '';
  let word = '';
  let head = '';
  if (tok && /^[A-Za-z_$][\w$]*$/.test(tok.string || '')) {
    word = tok.string;
    head = line.slice(0, tok.start);
  } else {
    // 回退：光标正好停在词尾（CM 把词和后面的标点算成一个 token）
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

  // describe 返回的是 {name, sig, note}，渲染要的是 {title, sig, note} ——
  // 名字对不上会让提示框只剩签名、标题空白。在这一处统一转换。
  const asInfo = (d) => (d ? { title: d.name, sig: d.sig || '', note: d.note || '' } : null);

  // db.query / fmt.money —— 成员
  m = /([A-Za-z_$][\w$]*)\s*\.\s*$/.exec(head);
  if (m) {
    // e.salary —— lambda 参数后面跟的成员；describe 不认识 e，就交给 lambdaInfo
    return asInfo(window.GojsHint.describe(m[1], word)
      || window.GojsHint.lambdaInfo(cm, pos, m[1], word));
  }

  // 全局（db / Response / …）或被注解过的行数组变量；都没有就看看是不是 lambda 参数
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
  if (jsfHoverKey !== key) {
    jsfHoverKey = key;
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

  // 跟着鼠标右下角；贴边时翻到另一侧，别跑出窗口
  const pad = 14;
  const r = box.getBoundingClientRect();
  let left = ev.clientX + pad;
  let top = ev.clientY + pad;
  if (left + r.width > window.innerWidth - 8) left = ev.clientX - r.width - pad;
  if (top + r.height > window.innerHeight - 8) top = ev.clientY - r.height - pad;
  box.style.left = Math.max(8, left) + 'px';
  box.style.top = Math.max(8, top) + 'px';
}

function attachJSFileHover(cm) {
  const wrap = cm.getWrapperElement();
  wrap.addEventListener('mousemove', (ev) => {
    clearTimeout(jsfHoverTimer);
    // 140ms：划过时不该弹，停一下才算"在看这个名字"
    jsfHoverTimer = setTimeout(() => showHoverAt(cm, ev), 140);
  });
  wrap.addEventListener('mouseleave', hideHover);
  // 滚动/改动之后光标位置与坐标的对应关系变了，旧提示立刻作废
  cm.on('scroll', hideHover);
  cm.on('change', hideHover);
}

function ensureJSFileEditor() {
  if (jsfileCM) return jsfileCM;
  jsfileCM = CodeMirror.fromTextArea(jsfileEditorEl, {
    mode: 'gojs',
    theme: 'godb',
    lineNumbers: true,
    lineWrapping: false,
    indentUnit: 2,
    tabSize: 2,
    // 只读与否在打开文件时按 canEdit 设（远程会话只读）
    readOnly: true,
    placeholder: '（空文件）',
    hintOptions: jsHintOptions(),
    extraKeys: {
      'Ctrl-Space': 'autocomplete',
      'Ctrl-S': () => { saveScriptFile(); return false; },
      'Cmd-S': () => { saveScriptFile(); return false; },
      'Ctrl-Enter': () => { runScriptFile(); return false; },
      'Cmd-Enter': () => { runScriptFile(); return false; },
    },
  });
  // 打字就弹补全：条件和 SQL 编辑器那套一致 —— 正在写一个词（`re`）、
  // 刚打完点号（`Response.`）、刚开了注解里的引号（GojsSchema["…）。
  //
  // 原来只认点号，于是输入 `re` 一个候选都不弹，而 require / Response / Request
  // 恰好是最常敲的几个名字 —— 补全写了却等不到，等于没有。
  // 空格、逗号、括号、引号之后不弹：那会儿弹出来只会挡住下一行代码；
  // 字符串/注释里的过滤交给 GojsHint.complete（它自己看 token 类型）。
  jsfileCM.on('inputRead', (cm, ch) => {
    if (cm.state.completionActive) return;
    const typed = (ch.text || []).join('');
    const last = typed.slice(-1);
    if (!/[A-Za-z_$."]/.test(last)) return;
    const cur = cm.getCursor();
    const before = cm.getLine(cur.line).slice(0, cur.ch);
    // 注解里的表名：`{GojsSchema["top` 处在字符串里，单独放行
    if (!/GojsSchema\s*\[\s*"[^"]*$/.test(before)) {
      if (last === '.') {
        // 小数不弹：`1.` 后面不可能有成员
        if (!/[A-Za-z0-9_$)\]}"']$/.test(before.slice(0, -1))) return;
      } else if (!/(^|[^\w$"])[A-Za-z_$][\w$]*$/.test(before)) {
        return;
      }
    }
    cm.showHint(jsHintOptions());
  });
  attachJSFileHover(jsfileCM);

  // 改动 → 标脏 + 防抖校验（300ms：边打字边验，但不至于每敲一个键发一次请求）
  jsfileCM.on('change', () => {
    if (!jsfile.canEdit || jsfile.loading) return;
    if (!jsfile.dirty) {
      jsfile.dirty = true;
      renderJSFileMeta();
    }
    clearTimeout(jsfile.timer);
    jsfile.timer = setTimeout(() => checkScriptFile(), 300);
  });
  return jsfileCM;
}

// 上一次的报错行标记：换文件时要清掉，否则红行会跟着跑到别的文件里
let jsfileMarks = [];

function clearJSFileMarks() {
  if (!jsfileCM) return;
  jsfileMarks.forEach((m) => jsfileCM.removeLineClass(m, 'background', 'cm-errline'));
  jsfileMarks = [];
}

function markJSFileError(lineNo) {
  if (!jsfileCM || !lineNo) return;
  const idx = Math.max(0, lineNo - 1);
  jsfileCM.addLineClass(idx, 'background', 'cm-errline');
  jsfileMarks.push(idx);
}

async function openScriptFile(path) {
  // 换文件前先问一句：未保存的改动不能悄悄丢掉
  if (jsfile.dirty && !confirm('「' + jsfile.path + '」还有未保存的改动，确定离开？')) return;

  toggleMonitor(false);
  if (!settingsPanel.classList.contains('hidden')) closeSettings(true);
  jsfilePanel.classList.remove('hidden');
  syncTopNav();

  document.getElementById('jsfilePath').textContent = path;
  document.getElementById('jsfileMeta').textContent = '加载中…';
  hideJSFileNotice();
  clearJSFileRun();

  let d;
  try {
    d = await api('/api/jsapp/file?path=' + encodeURIComponent(path));
  } catch (e) {
    showJSFileNotice('读取失败：' + e.message);
    document.getElementById('jsfileMeta').textContent = '';
    return;
  }
  if (d && d.error && d.content === undefined) {
    showJSFileNotice(d.error);
    document.getElementById('jsfileMeta').textContent = '';
    return;
  }

  // 补全数据随文件一起到：内置名字表 + 这份文件的符号 + require 到的模块
  if (window.GojsHint) {
    window.GojsHint.configure(d.hint);
    window.GojsHint.setFile(d);
  }

  const cm = ensureJSFileEditor();
  clearTimeout(jsfile.timer);
  clearJSFileMarks();
  jsfile.path = d.path;
  jsfile.etag = d.etag || '';
  jsfile.canEdit = !!d.canEdit;
  jsfile.dirty = false;
  jsfile.hasError = !!d.error;
  jsfile.meta = (d.size / 1024).toFixed(d.size < 1024 ? 2 : 1) + ' KB · '
    + (d.mtime || '').slice(5, 19).replace('T', ' ')
    + (jsfile.canEdit ? '' : ' · 只读（远程会话不能改脚本）');

  // setValue 也会触发 change —— 用 loading 挡住，否则一打开就标脏
  jsfile.loading = true;
  cm.setOption('readOnly', !jsfile.canEdit);
  cm.setValue(d.content || '');
  jsfile.loading = false;
  cm.clearHistory();
  cm.setCursor({ line: 0, ch: 0 });
  // 面板从 hidden 变可见后必须 refresh，否则宽度按 0 算（表现为不换行、光标错位）
  cm.refresh();
  renderJSFileMeta();
  // 远程会话不能改：按钮置灰比点了没反应好
  const saveBtn = document.getElementById('btnJSFileSave');
  saveBtn.disabled = !jsfile.canEdit;
  saveBtn.title = jsfile.canEdit ? '保存（Ctrl+S）' : '只读：改脚本只允许在本机操作';

  if (d.error) {
    markJSFileError(d.error.line);
    showJSFileNotice('第 ' + d.error.line + ' 行第 ' + d.error.col + ' 列：' + d.error.message);
    return;
  }
  const broken = (d.modules || []).filter((m) => m.error);
  if (broken.length) {
    showJSFileNotice(broken.map((m) => 'require("' + m.spec + '")：' + m.error).join('；'));
    return;
  }
  if (jsfile.canEdit) cm.focus();
}

// 标题右侧那行：大小 · 时间 · [未保存]
function renderJSFileMeta() {
  const el2 = document.getElementById('jsfileMeta');
  if (!el2) return;
  el2.textContent = (jsfile.meta || '') + (jsfile.dirty ? ' · 未保存' : '');
  el2.classList.toggle('jsf-dirty', !!jsfile.dirty);
}

// 提示条出现/消失会改变编辑器的高度，CodeMirror 不会自己知道，
// 得让它重新量一次（否则可见行数算错、滚动到不了最后一行）。
// 放在 rAF 里：等这一帧的布局落定再量。
function refreshJSFileEditor() {
  if (!jsfileCM) return;
  requestAnimationFrame(() => {
    if (jsfileCM) jsfileCM.refresh();
  });
}

function showJSFileNotice(msg, kind) {
  const wasHidden = jsfileNotice.classList.contains('hidden');
  jsfileNotice.textContent = msg;
  jsfileNotice.classList.remove('hidden');
  jsfileNotice.classList.toggle('jsf-ok', kind === 'ok');
  if (wasHidden) refreshJSFileEditor();
}

function hideJSFileNotice() {
  if (jsfileNotice.classList.contains('hidden')) return;
  jsfileNotice.classList.add('hidden');
  jsfileNotice.classList.remove('jsf-ok');
  refreshJSFileEditor();
}

// 语法检查：只解析不执行。300ms 防抖后调用，用来边写边看红行。
async function checkScriptFile() {
  if (!jsfileCM || !jsfile.canEdit || jsfile.loading) return;
  let r;
  try {
    r = await api('/api/jsapp/check', { path: jsfile.path, content: jsfileCM.getValue() });
  } catch (e) {
    return; // 检查失败不该打断写代码，静默即可
  }
  clearJSFileMarks();
  if (r && r.ok) {
    jsfile.hasError = false;
    // 之前是报错、现在好了：把提示条收掉，别一直挂着旧错误
    if (jsfileNotice.textContent.indexOf('行') >= 0) hideJSFileNotice();
    return;
  }
  const e = (r && r.error) || {};
  jsfile.hasError = true;
  if (e.line) {
    markJSFileError(e.line);
    showJSFileNotice('第 ' + e.line + ' 行第 ' + e.col + ' 列：' + e.message);
  } else {
    showJSFileNotice('语法检查失败');
  }
}

// 保存：先检查（有错要用户确认），PUT 带上 etag 防覆盖
async function saveScriptFile() {
  if (!jsfileCM || !jsfile.canEdit || !jsfile.path) return false;
  clearTimeout(jsfile.timer);
  await checkScriptFile();
  if (jsfile.hasError && !confirm('这个脚本现在有语法错误，保存后对应接口会一直报错。仍要保存？')) {
    return false;
  }

  let res;
  try {
    res = await fetch('/api/jsapp/file?path=' + encodeURIComponent(jsfile.path), {
      method: 'PUT',
      headers: {
        'Content-Type': 'text/plain; charset=utf-8',
        // 用打开/上次保存时的版本号：磁盘上被别人改过就不覆盖
        'If-Match': jsfile.etag,
      },
      body: jsfileCM.getValue(),
    });
  } catch (e) {
    showJSFileNotice('保存失败：' + e.message);
    return false;
  }
  let data = {};
  try { data = await res.json(); } catch (e) { /* 允许空响应 */ }

  if (res.status === 409) {
    showJSFileNotice(data.error || '文件在磁盘上被改过了，请重新打开再改');
    return false;
  }
  if (!res.ok) {
    showJSFileNotice(data.error || ('保存失败：HTTP ' + res.status));
    return false;
  }

  // 保存成功：更新版本号与状态（不更新 etag 的话，下一次保存会被自己判成冲突）
  jsfile.etag = data.etag || '';
  jsfile.dirty = false;
  jsfile.hasError = false;
  hideJSFileNotice();
  renderJSFileMeta();
  showJSFileNotice('已保存 —— 下次请求即生效（不用重启）', 'ok');
  if (data.hint && window.GojsHint) {
    window.GojsHint.configure(data.hint);
    window.GojsHint.setFile(data);
  }
  return true;
}

// 清掉上一次的试运行结果（换脚本时要清，否则上一个脚本的返回会看着像这次的）
function clearJSFileRun() {
  const out = document.getElementById('jsfileRunOut');
  const meta = document.getElementById('jsfileRunMeta');
  if (out) {
    out.textContent = '';
    out.classList.add('hidden');
  }
  if (meta) {
    meta.textContent = '';
    meta.className = 'jsf-run-meta';
  }
}

// ---- 试运行 ----
//
// 跑的是**磁盘上那份**脚本（后端就是把请求转给 /app/* 同一条路），所以有
// 未保存改动时先保存：否则点了「运行」看到的是旧代码的结果，比不能运行更
// 让人困惑 —— 那种"改了没生效"的错觉最难查。
async function runScriptFile() {
  if (!jsfile.path) return;
  if (!jsfile.canEdit) {
    showJSFileNotice('远程会话不能运行脚本（改与运行都只允许本机）');
    return;
  }
  const btn = document.getElementById('btnJSFileRun');
  const meta = document.getElementById('jsfileRunMeta');
  const out = document.getElementById('jsfileRunOut');

  if (jsfile.dirty) {
    const saved = await saveScriptFile();
    if (!saved) return;
  }

  const method = document.getElementById('jsfileRunMethod').value;
  const query = document.getElementById('jsfileRunQuery').value.trim();
  const withBody = method === 'POST' || method === 'PUT';
  const body = withBody ? document.getElementById('jsfileRunBody').value : '';

  btn.disabled = true;
  meta.textContent = '运行中…';
  meta.className = 'jsf-run-meta';
  try {
    const d = await api('/api/jsapp/run', { path: jsfile.path, method, query, body });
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
    out.textContent = prettyRunBody(d.body);
    out.classList.remove('hidden');
    refreshJSFileEditor();
  } catch (e) {
    meta.textContent = '运行失败：' + e.message;
    meta.className = 'jsf-run-meta bad';
  } finally {
    btn.disabled = false;
  }
}

// 是 JSON 就缩进，不是就原样 —— HTML/纯文本缩进一遍只会更难读。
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

function closeScriptFile() {
  if (jsfile.dirty && !confirm('还有未保存的改动，确定关闭？')) return;
  jsfilePanel.classList.add('hidden');
  jsfile.dirty = false;
  syncTopNav();
}

// 数字卡片：一行五格
function jsaStat(label, value) {
  const box = el('div', 'jsa-card');
  box.appendChild(el('div', 'jsa-num', String(value)));
  box.appendChild(el('div', 'jsa-cap', label));
  return box;
}

function jsaCell(text, cls) {
  const td = document.createElement('td');
  if (cls) td.className = cls;
  td.textContent = text;
  return td;
}

// onRow 可选：点某一行时回调（脚本清单用它打开源码）。
// 有回调时行加 hover 指针 —— 不然没人知道能点。
function jsaTable(headers, rows, emptyText, onRow) {
  if (!rows.length) return el('div', 'jsa-empty', emptyText);
  const wrap = el('div', 'jsa-tablewrap');
  const table = document.createElement('table');
  table.className = 'jsa-table';
  const thead = document.createElement('thead');
  const htr = document.createElement('tr');
  headers.forEach((h) => {
    const th = document.createElement('th');
    th.textContent = h;
    if (h === '调用' || h === '错误' || h === '最慢' || h === '状态' || h === '耗时') th.className = 'num';
    htr.appendChild(th);
  });
  thead.appendChild(htr);
  table.appendChild(thead);
  const tbody = document.createElement('tbody');
  rows.forEach((tr, i) => {
    const r = document.createElement('tr');
    tr.forEach(([text, cls]) => r.appendChild(jsaCell(text, cls)));
    if (onRow) {
      r.className = 'jsa-clickable';
      r.title = '点击查看源码';
      r.addEventListener('click', () => onRow(i));
    }
    tbody.appendChild(r);
  });
  table.appendChild(tbody);
  wrap.appendChild(table);
  return wrap;
}

function jsaStatusClass(code) {
  if (code >= 500) return 'num jsa-s5';
  if (code >= 400) return 'num jsa-s4';
  if (code === 204) return 'num jsa-s0';
  return 'num';
}

function renderJSApp(d) {
  document.getElementById('jsappRoot').textContent = '脚本目录：' + (d.webRoot || '未知');

  const o = d.overview || {};
  const stats = el('div', 'jsa-stats');
  stats.appendChild(jsaStat('累计调用', o.calls || 0));
  stats.appendChild(jsaStat('错误', o.errors || 0));
  stats.appendChild(jsaStat('超时', o.timeouts || 0));
  stats.appendChild(jsaStat('平均耗时', (o.avgMs || 0) + ' ms'));
  stats.appendChild(jsaStat('最慢一次', (o.maxMs || 0) + ' ms'));
  jsappBody.appendChild(stats);

  if (d.overview && d.overview.timeoutSec) {
    jsappBody.appendChild(el('div', 'set-hint',
      '脚本超时 ' + d.overview.timeoutSec + ' 秒；超过就中断并返回 504。'
      + ' 当前 ' + (o.scripts || 0) + ' 个脚本。'));
  }

  // 脚本清单：把统计并进去，一眼看出"哪个接口有问题"
  const byPath = {};
  (d.byScript || []).forEach((x) => { byPath[x.path] = x; });
  jsappBody.appendChild(el('div', 'set-sec', '脚本（web/ 下共 ' + (d.scripts || []).length + ' 个）'));
  const rows = (d.scripts || []).map((sc) => {
    const st = byPath[sc.path] || {};
    return [
      [sc.url],
      [sc.path, 'jsa-mono'],
      [fmtBytes(sc.size), 'num'],
      [sc.mtime ? sc.mtime.slice(5, 19).replace('T', ' ') : '', 'jsa-dim'],
      [String(st.calls || 0), 'num'],
      [String(st.errors || 0), (st.errors ? 'num jsa-s5' : 'num')],
      [st.maxMs ? st.maxMs + ' ms' : '—', 'num'],
    ];
  });
  jsappBody.appendChild(jsaTable(
    ['访问路径', '文件', '大小', '修改时间', '调用', '错误', '最慢'],
    rows,
    d.canOpen ? 'web/ 里还没有脚本 —— 放一个 .js 进去它就是一个接口。'
              : '这个实例没有数据目录，取不到脚本清单。',
    (i) => openScriptFile(d.scripts[i].path)
  ));

  // 最近请求
  jsappBody.appendChild(el('div', 'set-sec', '最近请求'));
  const recent = (d.recent || []).map((r) => {
    let t = '';
    try { t = new Date(r.at).toLocaleTimeString(); } catch (e) { t = ''; }
    return [
      [t, 'jsa-dim'],
      [r.method],
      [r.path],
      [String(r.status), jsaStatusClass(r.status)],
      [r.ms + ' ms', 'num'],
      [r.err ? r.err.slice(0, 80) : '', r.err ? 'jsa-err' : 'jsa-dim'],
    ];
  });
  jsappBody.appendChild(jsaTable(
    ['时间', '方法', '路径', '状态', '耗时', '错误'],
    recent,
    '还没有请求。访问任意 /app/xxx 之后这里就会出现记录（只保留最近 200 条）。'
  ));
}

document.getElementById('btnSettings').addEventListener('click', openSettings);
document.getElementById('btnJSApp').addEventListener('click', openJSApp);
document.getElementById('btnJSAppClose').addEventListener('click', closeJSApp);
document.getElementById('btnJSFileClose').addEventListener('click', closeScriptFile);
document.getElementById('btnJSFileSave').addEventListener('click', saveScriptFile);
document.getElementById('btnJSFileRun').addEventListener('click', runScriptFile);
// 回车直接跑：查询串/请求体里敲回车就是「试一下」，不该还要去点按钮
for (const id of ['jsfileRunQuery', 'jsfileRunBody']) {
  document.getElementById(id).addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      runScriptFile();
    }
  });
}
document.getElementById('btnJSAppClear').addEventListener('click', async () => {
  if (!confirm('清空运行统计？脚本本身不受影响。')) return;
  await api('/api/jsapp', { action: 'reset' });
  openJSApp();
});
document.getElementById('btnSettingsClose').addEventListener('click', closeSettings);
document.getElementById('btnSettingsCancel').addEventListener('click', () => closeSettings());
document.getElementById('btnSettingsSave').addEventListener('click', () => {
  // 「外观」组没有可保存的东西，那一页的按钮就是关闭（有别的改动时仍显示「保存并应用」）
  if (document.getElementById('btnSettingsSave').dataset.mode === 'close') {
    closeSettings();
    return;
  }
  saveSettings();
});
document.addEventListener('keydown', e => {
  // 确认框开着的时候 Esc 只该关它自己，别顺手把底下的设置页也关掉
  // （设置页里的两个按钮都会弹这个确认框，叠在一起）。
  const cfOpen = !document.getElementById('confirmModal').classList.contains('hidden');
  if (e.key === 'Escape' && !cfOpen && !settingsPanel.classList.contains('hidden')) closeSettings();
  if (e.key === 'Escape' && !cfOpen && !jsappPanel.classList.contains('hidden')) closeJSApp();
  // 焦点在代码编辑器里时，Esc 归 CodeMirror（关补全弹窗），不关面板 ——
  // 否则"按 Esc 取消补全"会顺手把整个面板关掉。
  if (e.key === 'Escape' && !cfOpen && !jsfilePanel.classList.contains('hidden')
      && !document.activeElement.closest('.CodeMirror')) closeScriptFile();
  // Esc 先收浮层，再关面板（一层一层退，别一下全关掉）
  if (e.key === 'Escape' && monSettingsOpen()) { setMonSettings(false); return; }
  // 空间地图里 Esc 先退一级（表视图 → 库视图），再按一次才关整个面板 ——
  // 一层一层退，别一下把面板关了让人从头点回来。
  if (e.key === 'Escape' && monOpen && monPageTab === 'map' && mapLevel === 'table') {
    // 一级一级退：块内 → 块视图 → 库视图。一次跳到底会让人丢掉刚才看的位置。
    if (inBlock()) backToBlocks();
    else backToDb();
    return;
  }
  if (e.key === 'Escape' && monOpen) toggleMonitor(false);
  // 关系图是独立页面，Esc 直接退回编辑器。它没有下级浮层，不用分层退。
  // 弹窗先关：Esc 一层一层退
  if (e.key === 'Escape' && !erRevsModal.classList.contains('hidden')) {
    erRevsModal.classList.add('hidden');
    return;
  }
  if (e.key === 'Escape' && !erModelsModal.classList.contains('hidden')) {
    erModelsModal.classList.add('hidden');
    return;
  }
  if (e.key === 'Escape' && erOpen) toggleER(false);
});

/* ---------- 编辑器右键菜单 ---------- */
/* 非菜单区域的右键不弹浏览器菜单 —— 那张灰白菜单和整套深色视觉是两张皮。
   SQL 编辑器是唯一需要「剪切/复制/粘贴」的地方，所以给它画一个自己的菜单
   （项和快捷键见 openEditorMenu）；普通输入框仍放行原生菜单，拼写检查还要用它。
   **Shift + 右键** 永远放行：调试时要「检查元素」，这个逃生口是故意留的。 */
const ctxMenu = document.getElementById('ctxMenu');

// 菜单最近一次打开的时刻。见下面 window 的 scroll 监听 —— 右键这一下
// 自己会让编辑器滚一次，那道闸门靠这个时间戳区分「点击自己滚的」和「用户滚的」。
let ctxOpenedAt = 0;

// 编辑器的当前选区（没有 CodeMirror 时退回 textarea 的 selectionStart/End）
function editorSelection() {
  if (cm) return cm.getSelection();
  const a = editorEl.selectionStart, b = editorEl.selectionEnd;
  return a == null || b == null ? '' : editorEl.value.slice(a, b);
}

function closeEditorMenu() {
  if (ctxMenu) ctxMenu.classList.add('hidden');
  closeTemplateMenu();
}

async function ctxCopy(cut) {
  const sel = editorSelection();
  if (!sel) return;
  try {
    await navigator.clipboard.writeText(sel);
  } catch (e) {
    // 非 https / 非 localhost 访问时剪贴板 API 会被拒 —— 别静默失败，告诉人用快捷键
    toast('浏览器不允许脚本写剪贴板，请用 Ctrl+C / Ctrl+X', true);
    return;
  }
  if (!cut) return;
  if (cm) cm.replaceSelection('');
  else {
    const a = editorEl.selectionStart, b = editorEl.selectionEnd;
    editorEl.value = editorEl.value.slice(0, a) + editorEl.value.slice(b);
    editorEl.selectionStart = editorEl.selectionEnd = a;
  }
}

async function ctxPaste() {
  let text = '';
  try {
    text = await navigator.clipboard.readText();
  } catch (e) {
    toast('浏览器不允许脚本读剪贴板，请用 Ctrl+V', true);
    return;
  }
  if (!text) return;
  if (cm) cm.replaceSelection(text);
  else {
    const a = editorEl.selectionStart, b = editorEl.selectionEnd;
    editorEl.value = editorEl.value.slice(0, a) + text + editorEl.value.slice(b);
    editorEl.selectionStart = editorEl.selectionEnd = a + text.length;
  }
}

/* ---------- SQL 模板 ----------
   右键菜单里的「插入 SQL 模板」。目的是**直接上手**：空编辑器里点两下就得到一段能跑的骨架，
   不用先记住这个库支持哪些写法。

   占位符写成 {{名字}}，插入后会**选中第一个还没填的** —— 直接敲字就替换，不用自己找。
   如果刚在侧栏点过某张表（lastTableName），{{表名}} 自动填好，多数模板这时就能直接跑。 */

let lastTableName = '';   // 侧栏最近一次打开/点过的表，用来预填模板里的表名

const SQL_TEMPLATES = [
  {
    group: '建表',
    items: [
      {
        label: '新建表', hint: 'CREATE TABLE',
        tip: '主键 + 非空文本 + 带默认值的金额 + 创建时间',
        text: 'CREATE TABLE {{表名}} (\n'
          + '  id INTEGER PRIMARY KEY,\n'
          + '  name TEXT NOT NULL,\n'
          + '  amount NUMERIC(12, 2) DEFAULT 0,\n'
          + '  created_at TIMESTAMP DEFAULT now()\n'
          + ');',
      },
      {
        label: '建索引', hint: 'CREATE INDEX',
        tip: '普通索引；建完写索引列上的查询会自动走它',
        text: 'CREATE INDEX {{索引名}} ON {{表名}} ({{列名}});',
      },
    ],
  },
  {
    group: '修改表',
    items: [
      {
        label: '加字段', hint: 'ADD COLUMN',
        tip: '已有行会补这个列的默认值（没有 DEFAULT 就是 NULL）',
        text: 'ALTER TABLE {{表名}} ADD COLUMN {{列名}} TEXT;',
      },
      {
        label: '改字段类型', hint: 'SET DATA TYPE',
        tip: '按现有数据转换；转不了会报错，原数据不动',
        text: 'ALTER TABLE {{表名}} ALTER COLUMN {{列名}} TYPE TEXT;',
      },
      {
        label: '删字段', hint: 'DROP COLUMN',
        tip: '列和它的数据一起删，不可撤销',
        text: 'ALTER TABLE {{表名}} DROP COLUMN {{列名}};',
      },
      {
        label: '重命名表', hint: 'RENAME TO',
        tip: '数据、索引、外键跟着走',
        text: 'ALTER TABLE {{表名}} RENAME TO {{新表名}};',
      },
    ],
  },
  {
    group: '查询',
    items: [
      {
        label: '单表查询', hint: 'LIMIT 100',
        tip: '先看 100 行，别一上来就全表拉',
        text: 'SELECT *\nFROM {{表名}}\nLIMIT 100;',
      },
      {
        label: '条件 + 排序 + 分页', hint: 'WHERE · ORDER BY',
        tip: '最常见的三段：过滤、排序、翻页',
        text: 'SELECT *\nFROM {{表名}}\nWHERE {{条件}}\nORDER BY {{排序列}} DESC\nLIMIT 50 OFFSET 0;',
      },
      {
        label: '分组统计', hint: 'GROUP BY · HAVING',
        tip: '按一列分组，数条数、求和，再按结果排序',
        text: 'SELECT {{分组列}}, count(*) AS n, sum({{数值列}}) AS total\n'
          + 'FROM {{表名}}\n'
          + 'GROUP BY {{分组列}}\n'
          + 'HAVING count(*) > 1\n'
          + 'ORDER BY n DESC;',
      },
      {
        label: '多表连接', hint: 'JOIN … ON',
        tip: '两张表按外键连起来；两个别名 a / b 在 WHERE 里也能用（注意加前缀，别写裸 id）',
        text: 'SELECT a.{{列名}}, b.{{列名}}\n'
          + 'FROM {{表名}} a\n'
          + 'JOIN {{另一张表}} b ON b.{{外键列}} = a.id\n'
          + 'LIMIT 100;',
      },
      {
        label: '子查询 EXISTS', hint: 'WHERE EXISTS',
        tip: '「另一张表里有它才留下」——比 IN 更直观，也不怕 NULL',
        text: 'SELECT *\n'
          + 'FROM {{表名}} t\n'
          + 'WHERE EXISTS (\n'
          + '  SELECT 1 FROM {{另一张表}} x WHERE x.{{外键列}} = t.id\n'
          + ');',
      },
    ],
  },
  {
    group: '更新与删除',
    items: [
      {
        label: '单表更新', hint: 'UPDATE … WHERE',
        tip: 'WHERE 不写就是改全表 —— 先拿 SELECT 试一遍条件',
        text: 'UPDATE {{表名}} SET {{列名}} = {{值}} WHERE {{条件}};',
      },
      {
        label: '多表更新', hint: 'UPDATE … FROM',
        tip: '拿另一张表的值来改这张表（按 id 对上）',
        text: 'UPDATE {{表名}} t\n'
          + 'SET {{列名}} = s.{{列名}}\n'
          + 'FROM {{另一张表}} s\n'
          + 'WHERE s.id = t.{{外键列}};',
      },
      {
        label: '删除', hint: 'DELETE … WHERE',
        tip: '同样：先 SELECT 看看会删掉哪些',
        text: 'DELETE FROM {{表名}} WHERE {{条件}};',
      },
      {
        label: '多表删除', hint: 'DELETE … USING',
        tip: '按另一张表的条件删这张表',
        text: 'DELETE FROM {{表名}} t\n'
          + 'USING {{另一张表}} s\n'
          + 'WHERE s.id = t.{{外键列}};',
      },
    ],
  },
];

/* applyTemplate 把 {{x}} 换成文本，并记下每段在结果串里的位置，
   好让插入后能把第一个「还没填」的占位符选中。 */
function applyTemplate(tpl) {
  const parts = [];
  const slots = [];
  const re = /\{\{([^}]+)\}\}/g;
  let last = 0, len = 0, m;
  while ((m = re.exec(tpl))) {
    const seg = tpl.slice(last, m.index);
    parts.push(seg);
    len += seg.length;
    // 表名能填就填：填好之后一段模板基本可以直接跑，「直接上手」靠的就是这一步
    const prefill = m[1] === '表名' && lastTableName;
    const val = prefill ? qi(lastTableName) : m[1];
    parts.push(val);
    slots.push({ key: m[1], a: len, b: len + val.length, filled: !!prefill });
    len += val.length;
    last = m.index + m[0].length;
  }
  parts.push(tpl.slice(last));
  return { text: parts.join(''), slots: slots };
}

function insertTemplate(tpl) {
  const { text, slots } = applyTemplate(tpl);
  if (!cm) {
    editor.append(text);
    return;
  }
  cm.replaceSelection(text);
  const base = cm.indexFromPos(cm.getCursor()) - text.length;
  /* 同一个占位符在一段 SQL 里可能出现两次（分组列既在 SELECT 也在 GROUP BY、
     列名在 JOIN 的 select 列表里出现两次）。把**同名且未填的**一起选中，
     敲一次字全部替换 —— 只选第一个的话，剩下的会留下「列名」这种中文字面量，
     模板插进去就直接是语法错。 */
  const pending = slots.filter(x => !x.filled);
  const first = pending[0];
  if (first) {
    const same = pending.filter(x => x.key === first.key);
    cm.setSelections(same.map(x => ({
      anchor: cm.posFromIndex(base + x.a),
      head: cm.posFromIndex(base + x.b),
    })));
    cm.scrollIntoView(cm.posFromIndex(base + first.a), 80);
  } else {
    cm.setCursor(cm.posFromIndex(base + text.length));
  }
  cm.focus();
  autoSize();
  syncRunLabel();
}

const ctxSub = document.getElementById('ctxSub');    // 第二级：分类
const ctxSub2 = document.getElementById('ctxSub2');  // 第三级：某个分类下的语句

/* placeFlyout 把一个飞出面板摆在 ref 右边；右边放不下翻到左边，上下再夹一次别出屏。
   ref 传上一级面板的 rect —— 贴**面板**的边而不是贴某一项的边：项比面板窄
   （面板有 4px padding），贴项的话会压住面板右边框，看起来像叠在一起。 */
function placeFlyout(box, ref, anchorTop) {
  box.style.left = '-9999px';
  box.style.top = '0px';
  box.classList.remove('hidden');
  const r = box.getBoundingClientRect();
  let left = ref.right + 2;
  if (left + r.width > window.innerWidth - 8) left = ref.left - r.width - 2;
  let top = anchorTop - 5;
  if (top + r.height > window.innerHeight - 8) top = window.innerHeight - r.height - 8;
  box.style.left = `${Math.max(8, left)}px`;
  box.style.top = `${Math.max(8, top)}px`;
}

function closeTemplateMenu() {
  if (ctxSub) ctxSub.classList.add('hidden');
  if (ctxSub2) ctxSub2.classList.add('hidden');
  for (const box of [ctxMenu, ctxSub]) {
    if (!box) continue;
    for (const b of box.querySelectorAll('.ctx-item.open')) b.classList.remove('open');
  }
}

/* 第二级：只列分类（建表 / 修改表 / 查询 / 更新与删除）。
   15 条摊平要 577px，一屏菜单太长了；分成两层之后每层最多 5 行。 */
function openTemplateMenu(anchor) {
  if (!ctxSub) return;
  for (const b of ctxMenu.querySelectorAll('.ctx-item.open')) b.classList.remove('open');
  anchor.classList.add('open');
  ctxSub.innerHTML = '';
  for (const g of SQL_TEMPLATES) {
    const b = el('button', 'ctx-item has-sub', g.group);
    b.type = 'button';
    b.setAttribute('aria-haspopup', 'menu');
    b.title = g.items.map(x => x.label).join('、');
    b.appendChild(el('kbd', null, `${g.items.length} 条`));
    b.appendChild(el('span', 'ctx-arrow', '›'));
    // hover 就往下一层展开；只有 click 的话还得再点一下，只有 hover 的话触控板进不去
    b.addEventListener('mouseenter', () => openTemplateGroup(g, b));
    b.addEventListener('click', () => openTemplateGroup(g, b));
    ctxSub.appendChild(b);
  }
  placeFlyout(ctxSub, ctxMenu.getBoundingClientRect(), anchor.getBoundingClientRect().top);
}

/* 第三级：某个分类下的语句，点一条就插进编辑器。 */
function openTemplateGroup(g, anchor) {
  if (!ctxSub2) return;
  for (const b of ctxSub.querySelectorAll('.ctx-item.open')) b.classList.remove('open');
  anchor.classList.add('open');
  ctxSub2.innerHTML = '';
  for (const it of g.items) {
    const b = el('button', 'ctx-item', it.label);
    b.type = 'button';
    b.title = it.tip;
    b.appendChild(el('kbd', null, it.hint));
    b.addEventListener('click', () => { closeEditorMenu(); insertTemplate(it.text); });
    ctxSub2.appendChild(b);
  }
  placeFlyout(ctxSub2, ctxSub.getBoundingClientRect(), anchor.getBoundingClientRect().top);
}

function openEditorMenu(x, y) {
  if (!ctxMenu) return;
  closeTemplateMenu();
  ctxMenu.innerHTML = '';
  const hasSel = !!editorSelection();
  const add = (label, key, fn, disabled) => {
    const b = el('button', 'ctx-item', label);
    b.type = 'button';
    b.disabled = !!disabled;
    if (key) b.appendChild(el('kbd', null, key));
    b.addEventListener('click', () => { closeEditorMenu(); fn(); });
    ctxMenu.appendChild(b);
  };
  const sep = () => ctxMenu.appendChild(el('div', 'ctx-sep'));
  add('剪切', 'Ctrl+X', () => ctxCopy(true), !hasSel);
  add('复制', 'Ctrl+C', () => ctxCopy(false), !hasSel);
  add('粘贴', 'Ctrl+V', ctxPaste, false);
  sep();
  add('全选', 'Ctrl+A', () => { if (cm) cm.execCommand('selectAll'); else editorEl.select(); });
  add('美化 SQL', 'Shift+Ctrl+F', () => formatSQL());
  sep();
  /* 模板：hover 和点击都能展开。只有 click 的话，鼠标移到这儿还得再点一下；
     只有 hover 的话，触控板和键盘用户进不去。两个都接。 */
  const tplItem = el('button', 'ctx-item has-sub', '插入 SQL 模板');
  tplItem.type = 'button';
  tplItem.setAttribute('aria-haspopup', 'menu');
  tplItem.title = lastTableName
    ? `建表 / 改表 / 查询 / 多表更新 的骨架 —— 表名会自动填成 ${lastTableName}`
    : '建表 / 改表 / 查询 / 多表更新 的骨架（先点一下侧栏的表，表名会自动填好）';
  tplItem.appendChild(el('span', 'ctx-arrow', '›'));
  tplItem.addEventListener('mouseenter', () => openTemplateMenu(tplItem));
  tplItem.addEventListener('click', () => openTemplateMenu(tplItem));
  ctxMenu.appendChild(tplItem);
  sep();
  // 美化 / 历史 / 清空 从工具栏挪到这儿：低频动作不该天天占着工具栏。
  // 清空放最后第二个 —— 它会造成「刚才那段没了」，不该紧挨着脸熟的位置。
  add('历史', null, () => openHistoryPanel());
  add('清空', null, () => clearEditor());
  // 先挪到屏幕外量尺寸再摆位，避免在鼠标处闪一下
  ctxMenu.style.left = '-9999px';
  ctxMenu.style.top = '0px';
  ctxMenu.classList.remove('hidden');
  const r = ctxMenu.getBoundingClientRect();
  const left = Math.min(x, window.innerWidth - r.width - 8);
  const top = Math.min(y, window.innerHeight - r.height - 8);
  ctxMenu.style.left = `${Math.max(8, left)}px`;
  ctxMenu.style.top = `${Math.max(8, top)}px`;
  ctxOpenedAt = performance.now();
}

document.addEventListener('contextmenu', e => {
  if (e.shiftKey) { closeEditorMenu(); return; }
  const t = e.target;
  if (t instanceof Element && t.closest('.CodeMirror')) {
    e.preventDefault();
    openEditorMenu(e.clientX, e.clientY);
    return;
  }
  if (t instanceof Element &&
    t.closest('input, textarea, select, [contenteditable="true"], [contenteditable=""]')) {
    return;
  }
  e.preventDefault();
  closeEditorMenu();
});

// 捕获阶段关菜单：要抢在已有的 keydown / pointerdown 处理之前，否则按 Esc
// 会先把整个监控面板关掉，菜单还留在屏幕上。
document.addEventListener('keydown', e => {
  if (e.key !== 'Escape' || !ctxMenu || ctxMenu.classList.contains('hidden')) return;
  closeEditorMenu();
  e.stopPropagation();
}, true);

/* F5 = 执行。浏览器的默认动作是刷新，而这儿本来就是单页控制台 —— 刷新一次要重新
   加载全部静态资源、丢掉当前结果，按错的代价比「没反应」大得多。
   两个例外：**Ctrl+F5 / Shift+F5 放行**（真要硬刷新前端时用），
   以及**弹窗打开时不动**（在设置里按 F5 跑一条 SQL，只会吓人一跳）。 */
document.addEventListener('keydown', e => {
  if (e.key !== 'F5' || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
  e.preventDefault();
  if (document.querySelector('.modal:not(.hidden)')) return;
  if (busy) stopRun();
  else run();
}, true);
document.addEventListener('pointerdown', e => {
  if (!ctxMenu || ctxMenu.classList.contains('hidden')) return;
  // 飞出面板是独立元素，点它们不算「点到外面」
  if (ctxSub && ctxSub.contains(e.target)) return;
  if (ctxSub2 && ctxSub2.contains(e.target)) return;
  if (!ctxMenu.contains(e.target)) closeEditorMenu();
}, true);

/* 鼠标移到别的项上就把子菜单收掉 —— 否则它会一直挂在屏幕右边，
   看起来像「菜单卡住了」。只挂在 ctxMenu 上，子菜单内部不触发。 */
if (ctxMenu) {
  ctxMenu.addEventListener('mouseover', e => {
    const it = e.target instanceof Element ? e.target.closest('.ctx-item') : null;
    if (it && !it.classList.contains('has-sub')) closeTemplateMenu();
  });
  // 在分类面板里移到「非分类」的东西上（现在没有，留着防以后加项）就把第三级收掉
  if (ctxSub) {
    ctxSub.addEventListener('mouseover', e => {
      const it = e.target instanceof Element ? e.target.closest('.ctx-item') : null;
      if (it && !it.classList.contains('has-sub') && ctxSub2) ctxSub2.classList.add('hidden');
    });
  }
}
window.addEventListener('blur', closeEditorMenu);

/* 滚动就关菜单 —— 菜单是按屏幕坐标摆的，内容一滚它就不对着原来那行了。
   但**右键这一下本身会滚**：CodeMirror 的 mousedown 要把光标挪到点击处，
   顺手做一次 scrollIntoView；文档刚美化过（行数、行高都变了）时尤其明显。
   那个 scroll 事件是异步派发的，落在菜单画出来之后 —— 不加闸门的话，菜单
   打开几毫秒就被自己关掉，表现成「第一次右键没反应，要点第二次」。
   200ms 足够覆盖这次补偿；这段时间里用户真去滚轮的概率可以忽略。 */
window.addEventListener('scroll', () => {
  if (performance.now() - ctxOpenedAt < 200) return;
  closeEditorMenu();
}, true);

/* ---------------- 窄屏：表结构抽屉 ---------------- */

// 手机上侧栏默认收起（布局见 CSS 的 max-width:720px 段），这里只管状态与交互。
const sidebarToggle = document.getElementById('btnSidebar');
const sidebarScrim = document.getElementById('sidebarScrim');
const sidebarFold = document.getElementById('btnSidebarFold');
const narrowMQ = window.matchMedia('(max-width: 720px)');

function setSidebarOpen(open) {
  document.body.classList.toggle('sidebar-open', !!open);
  sidebarToggle.setAttribute('aria-expanded', String(!!open));
}

/* ---------------- 宽屏：侧栏折叠 ---------------- */

// 收起来是把 268px 让给编辑器（写长 SQL、看宽表时很值），状态记在本机。
// 和上面的抽屉是两件事：窄屏宽度归 0 会把抽屉也弄没，所以 CSS 里窄屏那段
// 专门把折叠样式覆盖回去了。
const SIDEBAR_FOLD_KEY = 'godb.sidebarFold';

function setSidebarCollapsed(on) {
  document.body.classList.toggle('sidebar-collapsed', !!on);
  if (!narrowMQ.matches) sidebarToggle.setAttribute('aria-expanded', String(!on));
  try { localStorage.setItem(SIDEBAR_FOLD_KEY, on ? '1' : '0'); } catch (e) { /* 隐私模式 */ }
  // 侧栏宽度变了，但窗口没 resize —— CodeMirror 量不到新宽度，得手动刷一次。
  // 过渡 160ms，等它走完再量一次，否则量到的是动画中间态。
  const refresh = () => { if (typeof cm !== 'undefined' && cm) cm.refresh(); };
  refresh();
  setTimeout(refresh, 220);
}

sidebarToggle.addEventListener('click', () => {
  // 窄屏：☰ 开抽屉；宽屏：☰ 收/展侧栏
  if (narrowMQ.matches) {
    setSidebarOpen(!document.body.classList.contains('sidebar-open'));
    return;
  }
  setSidebarCollapsed(!document.body.classList.contains('sidebar-collapsed'));
});
sidebarFold.addEventListener('click', () => setSidebarCollapsed(true));
sidebarScrim.addEventListener('click', () => setSidebarOpen(false));

// 点表就把抽屉收起来：手机上紧接着要看的是查询结果，不是继续挑表
treeEl.addEventListener('click', ev => {
  if (narrowMQ.matches && ev.target.closest('.table-row')) setSidebarOpen(false);
});

// 转回宽屏时清掉抽屉状态，否则 body 上还挂着 class、☰ 的 aria-expanded 也对不上；
// 同时把宽屏自己的折叠偏好恢复回来。
narrowMQ.addEventListener('change', e => {
  if (!e.matches) {
    setSidebarOpen(false);
    let fold = false;
    try { fold = localStorage.getItem(SIDEBAR_FOLD_KEY) === '1'; } catch (err) { /* 隐私模式 */ }
    setSidebarCollapsed(fold);
  } else {
    // 转窄屏：抽屉语义接管，折叠类要先摘掉，否则侧栏宽度会被压成 0
    document.body.classList.remove('sidebar-collapsed');
  }
});

document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && document.body.classList.contains('sidebar-open')) setSidebarOpen(false);
});

/* ---------------- 启动 ---------------- */

(function init() {
  // 侧栏折叠状态先恢复：放在建编辑器之前，避免先按展开宽度量一遍再跳一下
  try {
    if (localStorage.getItem(SIDEBAR_FOLD_KEY) === '1') {
      document.body.classList.add('sidebar-collapsed');
      sidebarToggle.setAttribute('aria-expanded', 'false');
    }
  } catch (e) { /* 隐私模式 */ }

  const saved = localStorage.getItem('godb.sql');
  if (saved) {
    editor.value = saved;
  } else {
    editor.value = EXAMPLES.select;
  }
  initCodeMirror();
  loadEditorHeight();
  autoSize();
  loadSchema();
  pollMonitor();
  setInterval(pollMonitor, 2000);
  // 支持 #locks / #settings / #help 直接打开对应面板
  if (location.hash === '#monitor' || location.hash === '#locks') toggleMonitor(true);
  if (location.hash === '#settings') openSettings();
  if (location.hash === '#jsapp') openJSApp();
  if (location.hash === '#help') openHelp();
})();

/* ---------------- 表管理：标识符 / 类型 / 提示 ---------------- */

// PG 保留字里会被当成别名的那些，生成 SQL 时给它们加引号。
const RESERVED_IDENT = new Set(`select from where group by having order limit offset as distinct all
join inner outer left right full cross on using natural and or not null is in between like ilike
case when then else end insert into values update set delete create table drop alter add column
rename to truncate begin commit rollback primary key unique default check references foreign constraint
user current_user order`.split(/\s+/).filter(Boolean));

// 设计器下拉里的类型，按 PG 的写法。
const TYPE_LIST = ['int2', 'int4', 'int8', 'serial', 'bigserial', 'numeric', 'float4', 'float8',
  'varchar', 'char', 'text', 'boolean', 'date', 'time', 'timestamp', 'timestamptz',
  'interval', 'json', 'jsonb', 'uuid', 'bytea'];

// 默认值输入框里的提示，按类型给例子。
// 原来所有列都写「如 now()」：timestamp 上是对的，但 id serial / name text /
// active boolean 填 now() 全是错的 —— 提示本意是帮人写对，写错就是反效果。
// 只写这个库真认的（now() / current_date / current_time 都在 exec/eval.go 里），
// 认不出的类型就老实说「可选」，不硬编一个可能不存在的函数。
function defPlaceholder(ty) {
  switch (ty) {
    case 'int2': case 'int4': case 'int8': return '如 0';
    // serial 自带序列，默认值填不填都行，但别让人以为这里非填不可
    case 'serial': case 'bigserial': return '自增，可不填';
    case 'numeric': return '如 0.00';
    case 'float4': case 'float8': return '如 0.0';
    case 'boolean': return '如 TRUE';
    case 'date': return '如 current_date';
    case 'time': return '如 current_time';
    case 'timestamp': case 'timestamptz': return '如 now()';
    case 'interval': return "如 '1 day'";
    case 'json': case 'jsonb': return "如 '{}'";
    case 'uuid': return "如 'a0eebc99-…'";
    case 'varchar': case 'char': case 'text': return "如 'unknown'";
    default: return '默认值（可选）';
  }
}

// 用户建表时可能写全名/别名，统一收敛到 PG 内部名，方便回填下拉。
const TYPE_ALIAS = {
  smallint: 'int2', integer: 'int4', int: 'int4', int4: 'int4', serial4: 'serial',
  bigint: 'int8', int8: 'int8', bigserial: 'bigserial', serial8: 'bigserial',
  real: 'float4', 'double precision': 'float8', double: 'float8', float8: 'float8',
  decimal: 'numeric', numeric: 'numeric', bool: 'boolean', boolean: 'boolean',
  'character varying': 'varchar', varchar: 'varchar', character: 'char', char: 'char', bpchar: 'char',
  text: 'text', date: 'date', time: 'time', 'time without time zone': 'time',
  timetz: 'time', 'time with time zone': 'time',
  timestamp: 'timestamp', 'timestamp without time zone': 'timestamp', datetime: 'timestamp',
  timestamptz: 'timestamptz', 'timestamp with time zone': 'timestamptz',
  interval: 'interval', json: 'json', jsonb: 'jsonb', uuid: 'uuid', bytea: 'bytea',
};

function qi(name) {
  const s = String(name || '').trim();
  if (/^[A-Za-z_][A-Za-z0-9_$]*$/.test(s) && !RESERVED_IDENT.has(s.toLowerCase())) return s;
  return '"' + s.replace(/"/g, '""') + '"';
}

// 把 "numeric(12,2)" / "varchar(255)" / "integer" 拆成基名 + 长度 + 小数位。
function parseType(text) {
  let raw = String(text || '').trim().toLowerCase();
  let args = [];
  const m = raw.match(/\(([^)]*)\)/);
  if (m) {
    args = m[1].split(',').map(x => parseInt(x.trim(), 10)).filter(n => !isNaN(n));
    raw = raw.slice(0, m.index).trim();
  }
  const base = TYPE_ALIAS[raw] || (TYPE_LIST.includes(raw) ? raw : 'text');
  let len = args[0] || 0;
  let scale = base === 'numeric' ? (args[1] || 0) : 0;
  return { base, len, scale };
}

// 反向：把设计器里的一行拼成 SQL 类型写法。
function typeSql(r) {
  if (r.type === 'varchar' || r.type === 'char') return r.len > 0 ? `${r.type}(${r.len})` : r.type;
  if (r.type === 'numeric') return r.len > 0 ? `numeric(${r.len},${r.scale || 0})` : 'numeric';
  return r.type;
}

let toastTimer = null;
// holdMs：停留时长（毫秒）。默认错误 7s、普通 2.6s；需要用户读一段地址之类的
// 信息时由调用方传更长的值。
function toast(msg, isErr, holdMs) {
  const t = document.getElementById('toast');
  if (!t) return;
  t.textContent = msg;
  t.className = 'toast' + (isErr ? ' err' : '');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.className = 'toast hidden'; }, holdMs || (isErr ? 7000 : 2600));
}

// DDL 不允许在显式事务里执行（引擎的硬性限制），先拦一下给个明确提示。
function ensureNoTx() {
  if (!txActive) return true;
  toast('当前事务还没结束，DDL 不能在事务里执行，请先提交或回滚', true);
  return false;
}

/* ---------------- 右键菜单 ---------------- */

function ctxMenuEl() { return document.getElementById('ctxMenu'); }

function hideCtxMenu() {
  const m = ctxMenuEl();
  if (!m) return;
  m.classList.add('hidden');
  m.innerHTML = '';
}

function showCtxMenu(x, y, items) {
  const m = ctxMenuEl();
  if (!m) return;
  m.innerHTML = '';
  for (const it of items) {
    if (!it) continue;
    if (it.sep) { m.appendChild(el('div', 'ctx-sep')); continue; }
    const b = el('button', 'ctx-item' + (it.danger ? ' danger' : ''), it.label);
    if (it.hint) b.appendChild(el('span', 'ctx-hint', it.hint));
    if (it.disabled) {
      b.disabled = true;
    } else {
      b.addEventListener('click', () => { hideCtxMenu(); it.run(); });
    }
    m.appendChild(b);
  }
  m.classList.remove('hidden');
  m.style.left = x + 'px';
  m.style.top = y + 'px';
  // 贴边时往回收，别跑出视口
  const r = m.getBoundingClientRect();
  if (r.right > window.innerWidth - 6) m.style.left = Math.max(6, window.innerWidth - r.width - 6) + 'px';
  if (r.bottom > window.innerHeight - 6) m.style.top = Math.max(6, window.innerHeight - r.height - 6) + 'px';
}

function tableMenuItems(t) {
  return [
    { label: '打开表', hint: 'SELECT *', run: () => openTable(t.name) },
    // 「打开表」是直接跑一条 SELECT；写复杂查询时更需要的是「把名字/骨架插到光标处」，
    // 所以这里再给两个**不执行**的：插进去自己接着写。
    { label: '插入 SELECT', hint: '不执行', run: () => insertSql(`SELECT * FROM ${qi(t.name)}\nWHERE `) },
    { label: '插入表名', hint: t.name, run: () => insertSql(qi(t.name)) },
    { label: '设计表', hint: 'ALTER', run: () => openDesigner(t.name) },
    { sep: true },
    { label: '新建表…', run: () => openDesigner(null) },
    { label: '重命名…', run: () => renameTable(t.name) },
    { label: '复制表结构…', run: () => copyTableStructure(t) },
    { sep: true },
    { label: '清空数据', hint: 'TRUNCATE', danger: true, run: () => truncateTable(t) },
    { label: '删除表', hint: 'DROP', danger: true, run: () => dropTable(t) },
    { sep: true },
    { label: '刷新列表', run: loadSchema },
  ];
}

function blankMenuItems() {
  return [
    { label: '新建表…', run: () => openDesigner(null) },
    { label: '刷新列表', run: loadSchema },
  ];
}

/* ---------------- 表级动作 ---------------- */

// insertSql 把一段 SQL 插到光标处（有选区就替换选区），不执行
function insertSql(text) {
  if (cm) {
    cm.replaceSelection(text);
    cm.focus();
  } else {
    editor.append(text);
  }
  autoSize();
  syncRunLabel();
}

function openTable(name) {
  lastTableName = name;      // 模板里 {{表名}} 会自动填成它
  editor.value = `SELECT * FROM ${qi(name)} LIMIT 100;`;
  autoSize();
  run();
}

async function runDdl(sql, okMsg) {
  if (!ensureNoTx()) return false;
  try {
    const data = await api('/api/query', { sql });
    updateTx(data.tx);
    renderResults(data);
    await loadSchema();
    if (data.error) {
      toast(data.error.message || '执行失败', true);
      return false;
    }
    if (okMsg) toast(okMsg);
    return true;
  } catch (e) {
    toast('执行失败：' + e.message, true);
    return false;
  }
}

// 通用输入弹窗：返回 Promise<string|null>
function askText({ title, label, value, hint, okText }) {
  return new Promise(resolve => {
    const modal = document.getElementById('promptModal');
    const input = document.getElementById('promptInput');
    const errEl = document.getElementById('promptHint');
    document.getElementById('promptTitle').textContent = title || '输入';
    document.getElementById('promptLabel').textContent = label || '名称';
    document.getElementById('promptHintText').textContent = hint || '';
    document.getElementById('btnPromptOk').textContent = okText || '确定';
    input.value = value || '';
    errEl.textContent = '';
    errEl.className = 'modal-hint';
    modal.classList.remove('hidden');
    setTimeout(() => { input.focus(); input.select(); }, 30);

    const done = v => {
      modal.classList.add('hidden');
      document.getElementById('btnPromptOk').onclick = null;
      document.getElementById('btnPromptCancel').onclick = null;
      document.getElementById('btnPromptClose').onclick = null;
      input.onkeydown = null;
      resolve(v);
    };
    const submit = () => {
      const v = input.value.trim();
      if (!v) { errEl.textContent = '不能为空'; errEl.className = 'modal-hint err'; return; }
      done(v);
    };
    document.getElementById('btnPromptOk').onclick = submit;
    document.getElementById('btnPromptCancel').onclick = () => done(null);
    document.getElementById('btnPromptClose').onclick = () => done(null);
    input.onkeydown = ev => {
      if (ev.key === 'Enter') { ev.preventDefault(); submit(); }
      if (ev.key === 'Escape') { ev.preventDefault(); done(null); }
    };
  });
}

async function renameTable(oldName) {
  const name = await askText({
    title: '重命名表', label: '新表名', value: oldName,
    hint: '会执行 ALTER TABLE ... RENAME TO ...', okText: '重命名',
  });
  if (!name || name === oldName) return;
  await runDdl(`ALTER TABLE ${qi(oldName)} RENAME TO ${qi(name)};`, `表已重命名为 ${name}`);
}

async function copyTableStructure(t) {
  const name = await askText({
    title: '复制表结构', label: '新表名', value: t.name + '_copy',
    hint: '只复制结构（字段/类型/主键），不复制数据 —— 引擎不支持 INSERT ... SELECT',
    okText: '创建',
  });
  if (!name) return;
  const cols = t.columns.map(c => {
    const p = parseType(c.type);
    let s = '  ' + qi(c.name) + ' ' + typeSql({ type: p.base, len: p.len, scale: p.scale });
    if (c.primaryKey) s += ' PRIMARY KEY';
    else {
      if (c.notNull) s += ' NOT NULL';
      if (c.unique) s += ' UNIQUE';
      if (c.default) s += ' DEFAULT ' + c.default;
    }
    return s;
  });
  const sql = `CREATE TABLE ${qi(name)} (\n${cols.join(',\n')}\n);`;
  await runDdl(sql, `已复制表结构到 ${name}`);
}

// 删表 / 清空数据：和其它危险动作一样走**应用内**确认框，而且要手输表名。
// 原来这两个用的是原生 confirm()：样式和别处不一致（系统弹窗）、在无头浏览器里
// 还会把页面卡住（CDP 不处理就永远不返回），也没法断言。
async function truncateTable(t) {
  const rows = typeof t.rows === 'number' ? `（${t.rows} 行）` : '';
  const ok = await confirmDanger({
    title: '清空表数据',
    desc: `「${t.name}」里的数据会被全部删除${rows}，表结构保留。这个操作不可撤销。`,
    items: [{ name: t.name, meta: typeof t.rows === 'number' ? t.rows + ' 行' : '' }],
    label: '请输入表名',
    note: '',
    word: t.name,
    okText: '清空',
  });
  if (!ok) return;
  await runDdl(`TRUNCATE TABLE ${qi(t.name)};`, `已清空 ${t.name}`);
}

async function dropTable(t) {
  const ok = await confirmDanger({
    title: '删除表',
    desc: `「${t.name}」的表结构和全部数据都会被删除，不可撤销。`,
    items: [{ name: t.name, meta: typeof t.rows === 'number' ? t.rows + ' 行' : '' }],
    label: '请输入表名',
    note: '',
    word: t.name,
    okText: '删除表',
  });
  if (!ok) return;
  await runDdl(`DROP TABLE ${qi(t.name)};`, `已删除 ${t.name}`);
}

/* ---------------- 表设计器 ---------------- */

let designer = null;

function designerModalEl() { return document.getElementById('designerModal'); }

function newDesignerRow() {
  return {
    orig: null, name: '', type: 'int4', len: 0, scale: 0, notNull: false, pk: false, uniq: false, def: '',
    // ref 是 "表.列"，空串表示没有外键；origRef 是打开设计器时的值，
    // 两者不同才生成 ALTER ... DROP/ADD CONSTRAINT。
    ref: '', origRef: '', origFk: '',
  };
}

// fkTargets 列出可以做外键目标的「表.列」。
//
// 只收有唯一约束的列：外键要求「至多一行」，被引用列没有主键/唯一约束时
// 引擎会直接拒（there is no unique constraint matching given keys）。
// 把它们放进下拉里只会在保存时才报错，等于让用户白填一遍。
function fkTargets() {
  const out = [];
  for (const t of schemaCache) {
    for (const c of t.columns) {
      if (!c.primaryKey && !c.unique) continue;
      if (/^vector/i.test(c.type || '')) continue;
      out.push({ key: t.name + '.' + c.name, table: t.name, col: c.name, type: c.type });
    }
  }
  return out;
}

// typeGroup 把类型归成「能互相做外键」的几类，用于在下拉里提示类型不一致。
// 引擎按 Kind 比较（int2/4/8 都是 KInt，text/varchar/char 都是 KText），
// 这里的分组和它对齐；只用来提示，真正的判定仍由引擎做。
function typeGroup(t) {
  const b = String(t || '').toLowerCase().replace(/\(.*$/, '');
  if (b === 'serial' || b === 'bigserial' || b === 'smallserial') return 'int';
  if (/^(int|int2|int4|int8|integer|bigint|smallint)$/.test(b)) return 'int';
  if (/^(text|varchar|char|character|bpchar)$/.test(b)) return 'text';
  if (/^(numeric|decimal)$/.test(b)) return 'num';
  if (/^(float4|float8|real|double)/.test(b)) return 'float';
  if (/^(bool|boolean)$/.test(b)) return 'bool';
  if (/^(timestamp|timestamptz|date|time)/.test(b)) return 'time';
  return b;
}

// openModelDesigner 用**同一张网格**编辑模型里的表结构。
//
// 为什么复用设计器的界面而不是另做一个：字段名的重复校验、类型 + 长度/精度、
// 主键单选、默认值这些输入规则，两处一模一样；做两个界面迟早会长出两种行为。
// 差别只在**保存写哪儿**：这里写回模型，不执行任何 DDL。
//
// focusCol：从某个字段行双击进来时，直接把那一行选中并把光标放进去 ——
// 用户点的是「departments.budget」，弹出来却停在第一行，还得自己再找一遍。
function openModelDesigner(tableId, focusCol) {
  const mt = erModelDoc && (erModelDoc.tables || []).find(t => t.id === tableId);
  if (!mt) return;
  designer = {
    mode: 'model', modelId: tableId, origName: mt.name, sel: -1, compositeFks: [],
    rows: (mt.columns || []).map(c => {
      const p = parseType(c.type);
      return {
        orig: c.name, name: c.name, type: p.base, len: p.len, scale: p.scale,
        notNull: !!c.notNull, pk: !!c.pk, uniq: !!c.uniq, def: c.def || '',
        ref: '', origRef: '', origFk: '',
      };
    }),
  };
  if (!designer.rows.length) designer.rows = [newDesignerRow()];
  if (focusCol) {
    const want = String(focusCol).toLowerCase();
    const idx = designer.rows.findIndex(r => String(r.name).toLowerCase() === want);
    if (idx >= 0) designer.sel = idx;
  }

  document.getElementById('designerTitle').textContent = '表结构 · ' + mt.name;
  document.getElementById('designerTableName').value = mt.name;
  document.getElementById('designerMeta').textContent = '只改模型，不动数据库';
  const hint = document.getElementById('designerHint');
  hint.textContent = '';
  hint.className = 'modal-hint';
  document.getElementById('btnSqlPreview').disabled = true;
  document.getElementById('btnDelTable').classList.remove('hidden');
  designerModalEl().classList.add('model-mode');
  designerModalEl().classList.remove('hidden');
  setSqlPreviewOpen(false);
  renderDesigner();
  setTimeout(() => {
    const rows = document.getElementById('designerRows').querySelectorAll('tr');
    const row = designer.sel >= 0 ? rows[designer.sel] : null;
    const target = (row && row.querySelector('input')) || document.querySelector('#designerRows input');
    if (target) {
      target.focus();
      target.select && target.select();
    }
  }, 30);
}

function openDesigner(name) {
  const t = name ? schemaCache.find(x => x.name === name) : null;
  if (name && !t) { toast('找不到表 ' + name, true); return; }
  designer = { mode: t ? 'edit' : 'new', origName: t ? t.name : '', origCols: [], rows: [], sel: -1 };

  if (t) {
    designer.origCols = t.columns.map(c => ({
      name: c.name, type: c.type, notNull: !!c.notNull, def: c.default || '',
      pk: !!c.primaryKey, uniq: !!c.unique,
    }));
    // 单列外键才能在「一行一个引用」的界面上编辑；复合外键记下来，
    // 保存时给一句说明，别让人以为设计器把它们弄丢了。
    const fkByCol = {};
    designer.compositeFks = [];
    for (const fk of (t.foreignKeys || [])) {
      const cols = fk.columns || [];
      if (cols.length !== 1) { designer.compositeFks.push(fk.name || '?'); continue; }
      const rc = (fk.refColumns && fk.refColumns[0]) || '';
      fkByCol[cols[0].toLowerCase()] = {
        ref: rc ? fk.refTable + '.' + rc : '',
        name: fk.name || '',
      };
    }
    designer.rows = t.columns.map(c => {
      const p = parseType(c.type);
      // serial 列在 catalog 里存的是 integer + Serial 标记，这里还原成 serial，
      // 否则设计器会显示成 int4，改动别处保存时看不出它是自增列。
      const base = c.serial ? 'serial' : p.base;
      const fk = fkByCol[c.name.toLowerCase()] || null;
      return {
        orig: c.name, name: c.name, type: base, len: p.len, scale: p.scale,
        notNull: !!c.notNull, pk: !!c.primaryKey, uniq: !!c.unique, def: c.default || '',
        origType: typeSql({ type: base, len: p.len, scale: p.scale }),
        ref: fk ? fk.ref : '', origRef: fk ? fk.ref : '', origFk: fk ? fk.name : '',
      };
    });
  } else {
    designer.compositeFks = [];
    designer.rows = [newDesignerRow()];
  }

  document.getElementById('designerTitle').textContent = t ? '表设计器 · ' + t.name : '新建表';
  document.getElementById('btnDelTable').classList.add('hidden');   // 库里的表不走模型这套
  document.getElementById('designerTableName').value = t ? t.name : '';
  document.getElementById('designerMeta').textContent = t
    ? `${t.rows} 行 · ${t.columns.length} 列`
    : '填写表名和字段，保存即执行 CREATE TABLE';
  const hint = document.getElementById('designerHint');
  hint.textContent = '';
  hint.className = 'modal-hint';
  designerModalEl().classList.remove('hidden');
  setSqlPreviewOpen(false);
  renderDesigner();
  refreshDesignerSql();
  setTimeout(() => {
    const input = document.getElementById('designerTableName');
    if (!t) input.focus();
    else document.getElementById('designerRows').querySelector('input')?.focus();
  }, 30);
}

function closeDesigner() {
  designerModalEl().classList.add('hidden');
  designerModalEl().classList.remove('model-mode');
  document.getElementById('btnSqlPreview').disabled = false;
  document.getElementById('btnDelTable').classList.add('hidden');
  designer = null;
}

function numInputEl(value, onInput) {
  const i = document.createElement('input');
  i.type = 'number';
  i.min = '0';
  i.value = value ? String(value) : '';
  i.addEventListener('input', () => {
    const v = parseInt(i.value, 10);
    onInput(isNaN(v) ? 0 : v);
  });
  return i;
}

function checkEl(checked, onChange) {
  const c = document.createElement('input');
  c.type = 'checkbox';
  c.checked = !!checked;
  c.addEventListener('change', () => onChange(c.checked));
  return c;
}

function renderDesigner() {
  const tb = document.getElementById('designerRows');
  tb.innerHTML = '';
  designer.rows.forEach((r, i) => {
    const tr = el('tr');
    if (i === designer.sel) tr.classList.add('sel');
    tr.addEventListener('mousedown', () => {
      designer.sel = i;
      for (const node of tb.children) node.classList.remove('sel');
      tr.classList.add('sel');
    });
    tr.appendChild(el('td', 'c-idx', String(i + 1)));

    const tdName = el('td', 'c-name');
    const nameIn = document.createElement('input');
    nameIn.type = 'text';
    nameIn.spellcheck = false;
    nameIn.placeholder = '字段名';
    nameIn.value = r.name;
    nameIn.addEventListener('input', () => { r.name = nameIn.value; refreshDesignerSql(); });
    tdName.appendChild(nameIn);
    tr.appendChild(tdName);

    const tdType = el('td', 'c-type');
    const sel = document.createElement('select');
    for (const ty of TYPE_LIST) {
      const o = document.createElement('option');
      o.value = ty;
      o.textContent = ty;
      sel.appendChild(o);
    }
    if (!TYPE_LIST.includes(r.type)) {
      // 模型里的类型是自由字符串（NUMERIC(12,2) 之类），解析出来的基础类型
      // 可能不在这个下拉里。补一个临时项，否则下拉会显示成空白，
      // 用户一保存就把类型改没了。
      const o = document.createElement('option');
      o.value = r.type;
      o.textContent = r.type;
      sel.appendChild(o);
    }
    sel.value = r.type;
    tdType.appendChild(sel);
    tr.appendChild(tdType);

    const tdLen = el('td', 'c-len');
    const lenIn = numInputEl(r.len, v => { r.len = v; refreshDesignerSql(); });
    tdLen.appendChild(lenIn);
    tr.appendChild(tdLen);

    const tdScale = el('td', 'c-len');
    const scaleIn = numInputEl(r.scale, v => { r.scale = v; refreshDesignerSql(); });
    tdScale.appendChild(scaleIn);
    tr.appendChild(tdScale);

    const syncLen = () => {
      const needLen = r.type === 'varchar' || r.type === 'char' || r.type === 'numeric';
      lenIn.disabled = !needLen;
      scaleIn.disabled = r.type !== 'numeric';
      lenIn.placeholder = needLen ? (r.type === 'numeric' ? '精度' : '长度') : '';
    };
    sel.addEventListener('change', () => { r.type = sel.value; syncLen(); refreshDesignerSql(); });
    syncLen();

    const tdNotNull = el('td', 'c-flag');
    tdNotNull.appendChild(checkEl(r.notNull, v => { r.notNull = v; refreshDesignerSql(); }));
    tr.appendChild(tdNotNull);

    const tdPk = el('td', 'c-flag');
    const pkIn = checkEl(r.pk, v => {
      r.pk = v;
      if (v) {
        // 主键只留一个（引擎是单列主键）
        designer.rows.forEach(o => { if (o !== r) o.pk = false; });
        renderDesigner();
      }
      refreshDesignerSql();
    });
    tdPk.appendChild(pkIn);
    tr.appendChild(tdPk);

    const tdUniq = el('td', 'c-flag');
    tdUniq.appendChild(checkEl(r.uniq, v => { r.uniq = v; refreshDesignerSql(); }));
    tr.appendChild(tdUniq);

    if (designer.mode === 'model') {
      // 引用列在模型模式下整列隐藏（CSS），这里只放一个空单元格占位。
      tr.appendChild(el('td', 'c-ref'));
    } else {
    const tdRef = el('td', 'c-ref');
    const refSel = document.createElement('select');
    const mkOpt = (val, text) => {
      const o = document.createElement('option');
      o.value = val;
      o.textContent = text;
      return o;
    };
    refSel.appendChild(mkOpt('', '—'));
    const targets = fkTargets();
    // 当前值不在候选里（目标列后来没了唯一约束）也要能显示出来，
    // 否则下拉会默默跳到「—」，一保存就把外键删了。
    const cur = r.ref || '';
    if (cur && !targets.some(x => x.key === cur)) {
      const parts = cur.split('.');
      targets.push({ key: cur, table: parts[0], col: parts[1], type: '' });
    }
    const byTable = new Map();
    for (const x of targets) {
      if (!byTable.has(x.table)) byTable.set(x.table, []);
      byTable.get(x.table).push(x);
    }
    for (const [tbl, list] of byTable) {
      const g = document.createElement('optgroup');
      g.label = tbl;
      for (const x of list) {
        // 显示「表.列」而不是只有列名：下拉收起时只显示选中项的文字，
        // 只写「id · integer」的话，一列到底指向哪张表的 id 就看不出来了。
        g.appendChild(mkOpt(x.key, x.key));
      }
      refSel.appendChild(g);
    }
    refSel.value = cur;
    refSel.title = '外键：这一列引用哪张表的哪一列（只列主键 / 唯一列）';
    // 类型不一致时只提示、不拦：引擎会给出确定的报错，这里提前让人看见。
    const syncRefHint = () => {
      const hit = targets.find(x => x.key === refSel.value);
      const bad = !!hit && !!hit.type && typeGroup(hit.type) !== typeGroup(r.type);
      refSel.classList.toggle('warn', bad);
      refSel.title = bad
        ? `类型不一致：这一列是 ${r.type}，${hit.key} 是 ${hit.type}，保存时会被拒`
        : '外键：这一列引用哪张表的哪一列（只列主键 / 唯一列）';
    };
    sel.addEventListener('change', syncRefHint);
    refSel.addEventListener('change', () => {
      r.ref = refSel.value;
      syncRefHint();
      refreshDesignerSql();
    });
    syncRefHint();
    tdRef.appendChild(refSel);
    tr.appendChild(tdRef);
    }

    const tdDef = el('td', 'c-def');
    const defIn = document.createElement('input');
    defIn.type = 'text';
    defIn.spellcheck = false;
    defIn.value = r.def || '';
    defIn.addEventListener('input', () => { r.def = defIn.value; refreshDesignerSql(); });
    // 类型一改，提示跟着换 —— 从 int4 改成 timestamp 后还挂着「如 0」就误导了
    const syncDef = () => { defIn.placeholder = defPlaceholder(r.type); };
    sel.addEventListener('change', syncDef);
    syncDef();
    tdDef.appendChild(defIn);
    tr.appendChild(tdDef);

    const tdDel = el('td', 'c-del');
    const del = el('button', 'row-del', '×');
    del.title = '删除该字段';
    del.addEventListener('click', ev => {
      ev.stopPropagation();
      designer.rows.splice(i, 1);
      if (designer.sel >= designer.rows.length) designer.sel = designer.rows.length - 1;
      renderDesigner();
      refreshDesignerSql();
    });
    tdDel.appendChild(del);
    tr.appendChild(tdDel);

    tb.appendChild(tr);
  });
}

// 按「原结构 vs 当前编辑」的差异生成语句。引擎的 ALTER 只支持
// 加列/删列/改列名/改类型，NOT NULL 和默认值改不了，这里给注释提示。
function buildDesignerSql() {
  const nameInput = document.getElementById('designerTableName');
  const name = (nameInput ? nameInput.value : '').trim();
  if (!name) return { error: '表名不能为空', stmts: [], sql: '' };

  const rows = designer.rows.filter(r => (r.name || '').trim());
  if (!rows.length) return { error: '至少要有一个字段', stmts: [], sql: '' };

  const seen = new Set();
  for (const r of rows) {
    const k = r.name.trim().toLowerCase();
    if (seen.has(k)) return { error: '字段名重复：' + r.name.trim(), stmts: [], sql: '' };
    seen.add(k);
  }

  const stmts = [];
  const warns = [];

  if (designer.mode === 'new') {
    const lines = rows.map(r => {
      let s = '  ' + qi(r.name.trim()) + ' ' + typeSql(r);
      if (r.pk) s += ' PRIMARY KEY';
      else {
        if (r.notNull) s += ' NOT NULL';
        if (r.uniq) s += ' UNIQUE';
      }
      if (r.def.trim()) s += ' DEFAULT ' + r.def.trim();
      return s;
    });
    // 外键写成表级约束：列级 REFERENCES 也行，但表级能一眼看全哪几列在引谁，
    // 而且复合外键以后要支持时不用换写法。
    for (const r of rows) {
      if (!r.ref) continue;
      const parts = r.ref.split('.');
      lines.push(`  FOREIGN KEY (${qi(r.name.trim())}) REFERENCES ${qi(parts[0])} (${qi(parts[1])})`);
    }
    stmts.push(`CREATE TABLE ${qi(name)} (\n${lines.join(',\n')}\n);`);
  } else {
    const old = designer.origName;
    if (name.toLowerCase() !== old.toLowerCase()) {
      stmts.push(`ALTER TABLE ${qi(old)} RENAME TO ${qi(name)};`);
    }
    const tbl = qi(name);

    // 1) 改列名（后面的语句都用新名字）
    for (const r of rows) {
      if (r.orig && r.orig.toLowerCase() !== r.name.trim().toLowerCase()) {
        stmts.push(`ALTER TABLE ${tbl} RENAME COLUMN ${qi(r.orig)} TO ${qi(r.name.trim())};`);
      }
    }
    // 2) 改类型
    for (const r of rows) {
      if (!r.orig) continue;
      const now = typeSql(r);
      if (r.origType && now !== r.origType) {
        stmts.push(`ALTER TABLE ${tbl} ALTER COLUMN ${qi(r.name.trim())} TYPE ${now};`);
      }
    }
    // 3) 加列
    for (const r of rows) {
      if (r.orig) continue;
      let s = `ALTER TABLE ${tbl} ADD COLUMN ${qi(r.name.trim())} ${typeSql(r)}`;
      if (r.notNull) s += ' NOT NULL';
      if (r.uniq) s += ' UNIQUE';
      if (r.def.trim()) s += ' DEFAULT ' + r.def.trim();
      stmts.push(s + ';');
    }
    // 3.5) 外键的增删改。放在加列之后：新建的列要先存在才能挂约束。
    //      不给约束起名，让引擎按「表_列_fkey」自动命名 —— 自己拼名字要处理
    //      重名，而且和 CREATE TABLE 那条路径的命名规则容易走岔。
    for (const r of rows) {
      const now = r.ref || '';
      const before = r.origRef || '';
      if (now === before) continue;
      if (before && r.origFk) {
        stmts.push(`ALTER TABLE ${tbl} DROP CONSTRAINT ${qi(r.origFk)};`);
      }
      if (now) {
        const parts = now.split('.');
        stmts.push(`ALTER TABLE ${tbl} ADD FOREIGN KEY (${qi(r.name.trim())}) ` +
          `REFERENCES ${qi(parts[0])} (${qi(parts[1])});`);
      }
    }
    // 4) 删列（原来有、现在列表里没有）
    const kept = new Set(rows.filter(r => r.orig).map(r => r.orig.toLowerCase()));
    for (const o of designer.origCols) {
      if (!kept.has(o.name.toLowerCase())) {
        stmts.push(`ALTER TABLE ${tbl} DROP COLUMN ${qi(o.name)};`);
      }
    }
    // 5) 不支持的改动，只在预览里提示
    for (const r of rows) {
      if (!r.orig) continue;
      const o = designer.origCols.find(x => x.name === r.orig);
      if (!o) continue;
      if (!!o.notNull !== !!r.notNull) warns.push(`${r.name}: 引擎不支持修改已有列的 NOT NULL，已忽略`);
      if ((o.def || '') !== (r.def || '').trim()) warns.push(`${r.name}: 引擎不支持修改已有列的默认值，已忽略`);
      if (!!o.uniq !== !!r.uniq) warns.push(`${r.name}: 引擎不支持给已有列加/去 UNIQUE，已忽略`);
      if (!!o.pk !== !!r.pk && !r.pk) warns.push(`${r.name}: 引擎不支持取消已有列的主键，已忽略`);
      if (!!o.pk !== !!r.pk && r.pk) warns.push(`${r.name}: 引擎不支持给已有表新增主键，已忽略`);
    }
    // 外键类型不一致：引擎会拒，提前说清楚是哪两列不一致
    for (const r of rows) {
      if (!r.ref) continue;
      const hit = fkTargets().find(x => x.key === r.ref);
      if (hit && hit.type && typeGroup(hit.type) !== typeGroup(r.type)) {
        warns.push(`${r.name}: 引用的 ${r.ref} 是 ${hit.type}，这一列是 ${r.type}，类型不一致会被拒`);
      }
    }
    if (designer.compositeFks && designer.compositeFks.length) {
      warns.push(`复合外键（${designer.compositeFks.join(', ')}）不在设计器里编辑，会保持原样`);
    }
  }

  let sql = stmts.join('\n');
  if (warns.length) sql = warns.map(w => '-- ' + w).join('\n') + '\n' + sql;
  return { stmts, warns, sql };
}

function refreshDesignerSql() {
  if (!designer) return;
  const pre = document.getElementById('designerSql');
  if (designer.mode === 'model') {
    pre.textContent = '-- 这是模型里的表：改的是模型，不执行 DDL。落地请用「差异 SQL」。';
    return null;
  }
  const built = buildDesignerSql();
  if (!pre.classList.contains('hidden')) {
    pre.textContent = built.error ? '-- ' + built.error : (built.stmts.length ? built.sql : '-- 没有修改');
  }
  return built;
}

function setSqlPreviewOpen(open) {
  const pre = document.getElementById('designerSql');
  const btn = document.getElementById('btnSqlPreview');
  pre.classList.toggle('hidden', !open);
  btn.classList.toggle('on', open);
  if (open) {
    const built = buildDesignerSql();
    pre.textContent = built.error ? '-- ' + built.error : (built.stmts.length ? built.sql : '-- 没有修改');
  }
}

// saveModelTable 把网格里的内容写回模型（不碰库）。
function saveModelTable() {
  const hint = document.getElementById('designerHint');
  const name = document.getElementById('designerTableName').value.trim();
  const mt = erModelDoc && (erModelDoc.tables || []).find(t => t.id === designer.modelId);
  if (!mt) return;

  if (!name) {
    hint.textContent = '表名不能为空';
    hint.className = 'modal-hint err';
    return;
  }
  const lower = name.toLowerCase();
  const clash = (erModelDoc.tables || []).find(t => t.id !== mt.id && t.name.toLowerCase() === lower);
  if (clash) {
    hint.textContent = `模型里已经有叫「${name}」的表了`;
    hint.className = 'modal-hint err';
    return;
  }
  const rows = designer.rows.filter(r => (r.name || '').trim());
  if (!rows.length) {
    hint.textContent = '至少要有一个字段';
    hint.className = 'modal-hint err';
    return;
  }
  const seen = new Set();
  for (const r of rows) {
    const k = r.name.trim().toLowerCase();
    if (seen.has(k)) {
      hint.textContent = '字段名重复：' + r.name.trim();
      hint.className = 'modal-hint err';
      return;
    }
    seen.add(k);
  }

  mt.name = name;
  mt.columns = rows.map(r => ({
    name: r.name.trim(),
    type: typeSql({ type: r.type, len: r.len, scale: r.scale }),
    pk: !!r.pk,
    notNull: !!(r.notNull || r.pk),
    uniq: !!r.uniq,
    def: (r.def || '').trim(),
  }));
  erSchema = erCardsOf(erModelDoc);
  closeDesigner();
  erRender();
  erSave();
  toast('表结构已保存到模型');
}

async function saveDesigner() {
  if (!designer) return;
  if (designer.mode === 'model') { saveModelTable(); return; }
  const hint = document.getElementById('designerHint');
  const built = buildDesignerSql();
  if (built.error) {
    hint.textContent = built.error;
    hint.className = 'modal-hint err';
    return;
  }
  if (!built.stmts.length) {
    hint.textContent = '没有需要保存的修改';
    hint.className = 'modal-hint';
    return;
  }
  if (!ensureNoTx()) return;
  const btn = document.getElementById('btnDesignerSave');
  const isNew = designer.mode === 'new';
  btn.disabled = true;
  hint.textContent = '执行中…';
  hint.className = 'modal-hint';
  try {
    const data = await api('/api/query', { sql: built.sql });
    updateTx(data.tx);
    renderResults(data);
    if (data.error) {
      hint.textContent = data.error.message || '保存失败';
      hint.className = 'modal-hint err';
      await loadSchema();
      return;
    }
    if (isNew) {
      // 新建完直接展开，省得再点一次
      const created = document.getElementById('designerTableName').value.trim();
      if (created) expandedTables.add(created);
    }
    closeDesigner();
    await loadSchema();
    toast(isNew ? '表已创建' : '表结构已更新');
  } catch (e) {
    hint.textContent = '保存失败：' + e.message;
    hint.className = 'modal-hint err';
  } finally {
    btn.disabled = false;
  }
}

/* ---------------- 绑定 ---------------- */

document.getElementById('btnNewTable').addEventListener('click', () => openDesigner(null));

treeEl.addEventListener('contextmenu', ev => {
  if (ev.target.closest('.table-row')) return; // 表节点自己处理
  ev.preventDefault();
  showCtxMenu(ev.clientX, ev.clientY, blankMenuItems());
});

document.addEventListener('mousedown', ev => {
  const m = ctxMenuEl();
  if (m && !m.classList.contains('hidden') && !ev.target.closest('.ctx-menu')) hideCtxMenu();
});
window.addEventListener('resize', hideCtxMenu);

document.getElementById('btnDesignerClose').addEventListener('click', closeDesigner);
document.getElementById('btnDesignerCancel').addEventListener('click', closeDesigner);
document.getElementById('btnDesignerSave').addEventListener('click', saveDesigner);

// 从模型里删表：入口只在表设计页（模型模式）。菜单里那条挪过来的原因是
// 卡片菜单只留卡片摆放相关的事，而「删掉这张表」属于改结构，跟着结构页走更好找。
document.getElementById('btnDelTable').addEventListener('click', () => {
  if (!designer || designer.mode !== 'model' || !erModelDoc) return;
  const mt = (erModelDoc.tables || []).find(t => t.id === designer.modelId);
  if (!mt) return;
  if (!confirm(`从模型里删除表「${mt.name}」？\n\n只删模型里的这张表，库里的不受影响。`)) return;
  closeDesigner();
  erDropModelTable(mt.id);
  toast('已从模型里删除「' + mt.name + '」');
});
document.getElementById('btnSqlPreview').addEventListener('click', () => {
  const pre = document.getElementById('designerSql');
  setSqlPreviewOpen(pre.classList.contains('hidden'));
});
document.getElementById('btnAddCol').addEventListener('click', () => {
  if (!designer) return;
  designer.rows.push(newDesignerRow());
  designer.sel = designer.rows.length - 1;
  renderDesigner();
  refreshDesignerSql();
  // 新行在网格最下面，行一多就看不见了 —— 滚过去并把光标放进名字格，
  // 否则点「＋ 添加字段」像是没反应（要自己往下滚才知道加了一行）。
  const rows = document.querySelectorAll('#designerRows tr');
  const fresh = rows[designer.sel];
  if (fresh) {
    fresh.scrollIntoView({ block: 'nearest' });
    const input = fresh.querySelector('.c-name input');
    if (input) { input.focus(); input.select && input.select(); }
  }
});
document.getElementById('btnDelCol').addEventListener('click', () => {
  if (!designer) return;
  if (designer.sel < 0 || designer.sel >= designer.rows.length) {
    toast('先在网格里点一行，再删除', true);
    return;
  }
  designer.rows.splice(designer.sel, 1);
  if (designer.sel >= designer.rows.length) designer.sel = designer.rows.length - 1;
  renderDesigner();
  refreshDesignerSql();
});
document.getElementById('btnSetPk').addEventListener('click', () => {
  if (!designer) return;
  const r = designer.rows[designer.sel];
  if (!r) { toast('先选一行', true); return; }
  const next = !r.pk;
  designer.rows.forEach(o => { o.pk = false; });
  r.pk = next;
  renderDesigner();
  refreshDesignerSql();
});
document.getElementById('designerTableName').addEventListener('input', () => {
  refreshDesignerSql();
  // 模型模式下标题跟着表名走：这个弹窗可能就是为这张表打开的，标题停在旧名字会上人以为没改名。
  if (designer && designer.mode === 'model') {
    const v = document.getElementById('designerTableName').value.trim();
    document.getElementById('designerTitle').textContent = '表结构 · ' + (v || '新建表');
  }
});

designerModalEl().addEventListener('keydown', ev => {
  if (ev.key === 'Escape') closeDesigner();
  if ((ev.ctrlKey || ev.metaKey) && ev.key === 'Enter') { ev.preventDefault(); saveDesigner(); }
});

document.addEventListener('keydown', ev => {
  if (ev.key !== 'Escape') return;
  const m = ctxMenuEl();
  if (m && !m.classList.contains('hidden')) hideCtxMenu();
  if (designer && !designerModalEl().classList.contains('hidden')) closeDesigner();
});

/* ---------------- SQL 历史（localStorage，最近 30 条） ---------------- */

const HISTORY_KEY = 'godb.history';
const HISTORY_MAX = 30;

function loadHistory() {
  try {
    const list = JSON.parse(localStorage.getItem(HISTORY_KEY) || '[]');
    return Array.isArray(list) ? list.filter(x => x && typeof x.sql === 'string') : [];
  } catch (e) {
    return [];
  }
}

// 欢迎页的快捷示例：点一下把 EXAMPLES 里的 SQL 填进编辑器（不自动执行，
// 免得在别人的库上误跑一条 UPDATE）。
document.addEventListener('click', ev => {
  const chip = ev.target.closest('.quick-chip');
  if (!chip) return;
  const sql = EXAMPLES[chip.dataset.ex];
  if (!sql) return;
  editor.value = sql;
  autoSize();
  editor.focus();
  // 光标放到末尾，接着就能按执行
  try { if (cm) cm.setCursor({ line: cm.lineCount() - 1, ch: 0 }); } catch (e) {}
});

function pushHistory(sql) {
  const text = String(sql || '').trim();
  if (!text) return;
  const list = loadHistory();
  // 连着执行同一条不重复记
  if (list.length && list[0].sql === text) return;
  list.unshift({ sql: text, at: Date.now() });
  try {
    localStorage.setItem(HISTORY_KEY, JSON.stringify(list.slice(0, HISTORY_MAX)));
  } catch (e) {
    /* 存储满了就算了，历史不是关键功能 */
  }
}

function fmtWhen(ms) {
  const d = new Date(ms || Date.now());
  const p = n => String(n).padStart(2, '0');
  const today = new Date();
  const sameDay = d.toDateString() === today.toDateString();
  const hm = `${p(d.getHours())}:${p(d.getMinutes())}`;
  return sameDay ? hm : `${d.getMonth() + 1}/${d.getDate()} ${hm}`;
}

// 时间列只有 74px，塞不下年份；但历史是本机 localStorage、跨年也留着，
// 去年 11/2 和今年 11/2 在列表里长得一模一样。完整时刻挂在时间列自己的
// title 上：鼠标停在时间上就看得到年份，停在其他地方仍是「点击填入编辑器」。
function fmtWhenFull(ms) {
  const d = new Date(ms || Date.now());
  const p = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} `
    + `${p(d.getHours())}:${p(d.getMinutes())}`;
}

// histQuery 是历史弹窗的过滤词（打开弹窗时清空，输入时实时过滤）
let histQuery = '';

function openHistory() {
  const modal = document.getElementById('historyModal');
  const body = document.getElementById('historyBody');
  const hint = document.getElementById('historyHint');
  const input = document.getElementById('histSearch');
  if (input.value !== histQuery) input.value = histQuery;

  const all = loadHistory();
  const q = histQuery.trim().toLowerCase();
  const list = q ? all.filter(x => x.sql.toLowerCase().includes(q)) : all;

  body.innerHTML = '';
  const bits = [`共 ${all.length} 条`];
  if (q) bits.push(`匹配 ${list.length} 条`);
  bits.push('本机保存');
  hint.textContent = all.length ? bits.join(' · ') : '';

  if (!all.length) {
    body.appendChild(el('div', 'hist-empty', '还没有执行过 SQL。'));
  } else if (!list.length) {
    body.appendChild(el('div', 'hist-empty', `没有匹配「${histQuery.trim()}」的 SQL`));
  }
  for (const item of list) {
    const b = el('button', 'hist-item');
    const when = el('span', 'hist-when', fmtWhen(item.at));
    when.title = fmtWhenFull(item.at);
    b.appendChild(when);
    b.appendChild(el('span', 'hist-sql', item.sql));
    b.title = '点击填入编辑器';
    b.addEventListener('click', () => {
      editor.value = item.sql;
      autoSize();
      editor.focus();
      closeHistory();
    });
    // 单条删除：按 (sql, at) 定位（同一条 SQL 可能在不同时间出现过），
    // 删完就地重画 —— 不用整份清空，也不用刷新页面。
    const x = el('span', 'hist-x', '×');
    x.title = '从历史里删掉这一条';
    x.addEventListener('click', ev => {
      ev.stopPropagation();
      const rest = loadHistory().filter(it => !(it.sql === item.sql && it.at === item.at));
      try { localStorage.setItem(HISTORY_KEY, JSON.stringify(rest)); } catch (e) {}
      openHistory();
    });
    b.appendChild(x);
    body.appendChild(b);
  }
  modal.classList.remove('hidden');
}

function closeHistory() {
  document.getElementById('historyModal').classList.add('hidden');
}

// 从右键菜单打开历史：先把搜索条件清掉，否则上次的关键字还留着，
// 打开看着像「只剩几条记录」。
function openHistoryPanel() {
  histQuery = '';
  const box = document.getElementById('histSearch');
  if (box) box.value = '';
  openHistory();
}
document.getElementById('histSearch').addEventListener('input', ev => {
  histQuery = ev.target.value;
  openHistory();
  document.getElementById('histSearch').focus();
});
document.getElementById('histSearch').addEventListener('keydown', ev => {
  if (ev.key === 'Escape') {
    ev.stopPropagation(); // 别把弹窗一起关了
    histQuery = '';
    ev.target.value = '';
    openHistory();
  }
});
document.getElementById('histSearchClear').addEventListener('click', () => {
  histQuery = '';
  document.getElementById('histSearch').value = '';
  openHistory();
  document.getElementById('histSearch').focus();
});
document.getElementById('btnHistoryClose').addEventListener('click', closeHistory);
document.getElementById('btnHistoryCancel').addEventListener('click', closeHistory);
document.getElementById('btnHistoryClear').addEventListener('click', () => {
  if (!confirm('清空本机保存的 SQL 历史？')) return;
  localStorage.removeItem(HISTORY_KEY);
  openHistory();
});
document.addEventListener('keydown', ev => {
  if (ev.key !== 'Escape') return;
  const m = document.getElementById('historyModal');
  if (m && !m.classList.contains('hidden')) closeHistory();
});

/* ---------------- 数据库 ---------------- */

// 库列表与当前库都存在服务端（cookie godb_db），前端只负责展示与切换。
// 所有既有接口都不用改 URL —— cookie 自动带上。
let dbData = null;

async function loadDBs() {
  const sel = document.getElementById('dbSelect');
  let data;
  try {
    data = await api('/api/dbs');
  } catch (e) {
    if (sel) sel.innerHTML = '';
    return;
  }
  dbData = data;
  const badge = document.getElementById('dbBadge');
  if (badge) badge.textContent = data.current || '';
  if (sel) {
    sel.innerHTML = '';
    for (const d of data.dbs || []) {
      const opt = document.createElement('option');
      opt.value = d.name;
      opt.textContent = d.name;
      if (d.name === data.current) opt.selected = true;
      sel.appendChild(opt);
    }
    sel.title = '当前数据库：' + (data.current || '');
  }
  const modal = document.getElementById('dbModal');
  if (modal && !modal.classList.contains('hidden')) renderDBList(data);
}

function dbHint(msg, kind) {
  const n = document.getElementById('dbHint');
  n.textContent = msg || '';
  n.className = 'modal-hint' + (kind ? ' ' + kind : '');
}

function renderDBList(data) {
  const body = document.getElementById('dbList');
  body.innerHTML = '';
  const dbs = data.dbs || [];
  if (!dbs.length) {
    const tr = el('tr');
    const td = el('td', 'dbt-empty', '没有任何库');
    td.colSpan = 5;
    tr.appendChild(td);
    body.appendChild(tr);
    return;
  }
  for (const d of dbs) {
    const tr = el('tr');
    if (d.name === data.current) tr.className = 'cur';

    const nameCell = el('td', 'c-name');
    nameCell.appendChild(el('span', 'db-name', d.name));
    if (d.default) nameCell.appendChild(el('span', 'db-tag', '默认'));
    if (d.name === data.current) nameCell.appendChild(el('span', 'db-tag db-tag-cur', '当前'));
    tr.appendChild(nameCell);

    tr.appendChild(el('td', 'c-num', String(d.tables || 0)));
    tr.appendChild(el('td', 'c-num', (d.rows || 0).toLocaleString()));
    // 占用 = 快照文件 + WAL。只显示快照会让人看到「有 3 行但 0 B」——
    // 数据还在 WAL 里没 checkpoint 而已。
    const used = (d.bytes || 0) + (d.walBytes || 0);
    const usedCell = el('td', 'c-num', fmtBytes(used));
    usedCell.title = `数据 ${fmtBytes(d.bytes || 0)} + WAL ${fmtBytes(d.walBytes || 0)}`;
    tr.appendChild(usedCell);

    const act = el('td', 'c-act');
    if (d.name !== data.current) {
      const sw = el('button', 'btn btn-ghost btn-sm', '切换');
      sw.type = 'button';
      sw.addEventListener('click', () => switchDB(d.name));
      act.appendChild(sw);
    }
    if (!d.default && d.name !== data.current) {
      const del = el('button', 'btn btn-ghost btn-sm btn-danger-text', '删除');
      del.type = 'button';
      del.title = `删除数据库 ${d.name}（连带全部数据）`;
      del.addEventListener('click', () => dropDB(d.name, d.tables || 0));
      act.appendChild(del);
    }
    tr.appendChild(act);
    body.appendChild(tr);
  }
}

async function switchDB(name) {
  try {
    const r = await api('/api/dbs', { action: 'switch', db: name });
    if (r.error) throw new Error(r.error);
  } catch (e) {
    dbHint('切换失败：' + e.message, 'err');
    return;
  }
  // 换了库：结果区清掉，表结构重新拉。**事务状态交给 loadSchema 同步** ——
  // 会话是按库分开的，目标库里这个会话可能正开着事务，不能想当然置成空闲。
  clearResults();
  await loadDBs();
  await loadSchema();
  dbHint('已切换到 ' + name, 'ok');
  // 切库不动编辑器（内容不该被吞掉），但必须提醒一句 —— 否则在 A 库写的
  // `SELECT * FROM users` 会在 B 库里跑出另一张表，甚至报「表不存在」。
  if (editor.value.trim()) {
    toast('已切到库 ' + name + '：编辑器里的 SQL 保留了，注意它可能是按原来的库写的', false, 6000);
  }
  const ed = document.getElementById('editor');
  if (ed) ed.placeholder = `当前库：${name}，在此输入 SQL`;
}

async function createDB() {
  const input = document.getElementById('dbNewName');
  const name = input.value.trim();
  if (!name) {
    dbHint('请先填库名', 'err');
    return;
  }
  const btn = document.getElementById('btnDBCreate');
  btn.disabled = true;
  try {
    const r = await api('/api/dbs', { action: 'create', name });
    if (r.error) throw new Error(r.error);
    input.value = '';
    dbHint('已创建空库 ' + r.name, 'ok');
    await loadDBs();
  } catch (e) {
    dbHint('新建失败：' + e.message, 'err');
  } finally {
    btn.disabled = false;
  }
}

async function dropDB(name, tables) {
  const extra = tables > 0 ? `\n该库有 ${tables} 张表，数据会被一起删除。` : '';
  if (!confirm(`删除数据库 ${name}？${extra}\n\n此操作不可撤销。`)) return;
  try {
    const r = await api('/api/dbs', { action: 'drop', name });
    if (r.error) throw new Error(r.error);
    dbHint('已删除 ' + name, 'ok');
    await loadDBs();
  } catch (e) {
    dbHint('删除失败：' + e.message, 'err');
  }
}

function openDBModal() {
  const modal = document.getElementById('dbModal');
  modal.classList.remove('hidden');
  dbHint('');
  document.getElementById('dbNewName').value = '';
  if (dbData) renderDBList(dbData);
  loadDBs().then(() => document.getElementById('dbNewName').focus());
}

function closeDBModal() {
  document.getElementById('dbModal').classList.add('hidden');
}

document.getElementById('dbSelect').addEventListener('change', ev => switchDB(ev.target.value));
document.getElementById('btnDBs').addEventListener('click', openDBModal);
document.getElementById('dbBadge').addEventListener('click', openDBModal);
document.getElementById('btnDBClose').addEventListener('click', closeDBModal);
document.getElementById('btnDBDone').addEventListener('click', closeDBModal);
document.getElementById('btnDBCreate').addEventListener('click', createDB);
document.getElementById('dbNewName').addEventListener('keydown', e => {
  if (e.key === 'Enter') createDB();
});
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && !document.getElementById('dbModal').classList.contains('hidden')) closeDBModal();
});

document.getElementById('cellClose').addEventListener('click', closeCellViewer);
document.getElementById('cellDone').addEventListener('click', closeCellViewer);
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && !document.getElementById('cellModal').classList.contains('hidden')) closeCellViewer();
});

loadDBs().then(() => {
  // #dbs 深链：直接打开库管理（分享链接或者刷新后停在同一个面板）
  if (location.hash === '#dbs') openDBModal();
});

/* ---------- 基准测试 ---------- */
// 一次跑一分钟上下（灌 10 万行 + 9 个场景各 3 轮），所以是异步任务：
// start 秒回，status 轮询进度。结果存 data/bench-history.json 供「本次 vs 上次」对比。
// 它现在是监控面板的第 5 页 —— 不再单占一个全屏页，「打开」就是切 Tab。
// 但异步任务的进度必须能跨页看见，所以顶栏「监控」按钮上挂了个百分比 badge：
// 人在编辑器干活时它每 3 秒慢慢跳，点它就落到基准页。

const benchEls = {
  db: document.getElementById('benchDB'),
  scale: document.getElementById('benchScale'),
  start: document.getElementById('btnBenchStart'),
  cancel: document.getElementById('btnBenchCancel'),
  progress: document.getElementById('benchProgress'),
  result: document.getElementById('benchResult'),
  cmp: document.getElementById('benchCmp'),
  rows: document.getElementById('benchRows'),
  batch: document.getElementById('benchBatch'),
  // 进度块（跑起来才显示）
  run: document.getElementById('benchRun'),
  step: document.getElementById('benchStep'),
  detail: document.getElementById('benchDetail'),
  pct: document.getElementById('benchPct'),
  bar: document.getElementById('benchBar'),
  elapsed: document.getElementById('benchElapsed'),
  eta: document.getElementById('benchEta'),
};


// 进入基准页：对齐库名、补历史、起快速轮询。
function openBenchPage() {
  const sel = document.getElementById('dbSelect');
  if (benchEls.db && sel && sel.value) benchEls.db.textContent = sel.value;
  if (!benchHistory) {
    api('/api/bench/history').then(d => {
      benchHistory = d && d.history ? d.history : null;
    }).catch(() => { benchHistory = null; });
  }
  syncBenchBadge(benchStatus); // 先按已知状态铺一次，别让进度空着等一秒
  renderBenchRun(benchStatus);
  if (!benchTimer) benchTimer = setInterval(pollBench, 1000);
  pollBench();
}

// 顶栏百分比：只有「正在跑」才出现。跑完就收起，不留个 100% 挂在顶栏上。
// 百分比用服务端的 percent（含当前场景内部的进度），不是 done/total ——
// 后者在一个三分钟的场景里是冻住的。
function syncBenchBadge(st) {
  const b = document.getElementById('benchBadge');
  if (!b) return;
  const running = !!(st && st.running);
  b.classList.toggle('hidden', !running);
  if (!running) { stopBenchBadgePoll(); return; }
  // 优先用服务端的 percent（含当前场景内部的进度）；老格式只有 done/total 时兜底。
  const pct = typeof st.percent === 'number'
    ? st.percent
    : (st.total > 0 ? (st.done || 0) * 100 / st.total : null);
  // 封顶 99：跑完的那一下归零收掉，出现 100% 只会让人以为卡住了
  b.textContent = pct === null ? '…' : Math.min(99, Math.floor(pct)) + '%';
  b.title = ['基准进行中', st.step, st.detail].filter(Boolean).join(' · ') + ' · 点击查看';
}

// 把毫秒说成人话：45 秒 / 1:20 / 12:05
//
// 名字里必须带 Ms。原来这里也叫 fmtDur，和上面那个「纳秒 → ns/µs/ms」的同名 ——
// 函数声明会提升、后声明的覆盖先声明的，于是整个文件（包括探测卡）都改用这个
// 秒级版本：`等锁 12 000 ns` 被当成 12 000 毫秒 → 显示成「12 秒」，
// 服务端 115 µs 显示成「1:55」。所有耗时被放大了 1000 倍且完全看不出来。
// 现在拆成两个名字：fmtDur(ns) 管测量，fmtDurMs(ms) 管基准页的「已用/预计」。
function fmtDurMs(ms) {
  const s = Math.max(0, Math.round((ms || 0) / 1000));
  if (s < 60) return s + ' 秒';
  return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0');
}

// 进度块。四件事缺一不可：哪一步、这一步内部到哪、整体几成、已经花了多久。
// 只写「正在跑 批量删除」的话，用户没法区分「在跑」和「卡死」。
function renderBenchRun(d) {
  if (!benchEls.run) return;
  if (!d || !d.running) {
    benchEls.run.classList.add('hidden');
    return;
  }
  // 按钮状态也在这里管：刷新页面时是「先看到任务在跑」，startBench 根本没执行过，
  // 不在这儿置位的话 → 开始按钮还能点、停止按钮不出现，跑着的任务停不下来。
  benchEls.start.disabled = true;
  benchEls.cancel.classList.remove('hidden');
  benchEls.result.classList.add('hidden');
  benchEls.run.classList.remove('hidden');
  benchEls.step.textContent = d.step || '准备中';
  benchEls.detail.textContent = d.detail || '';
  const pct = Math.max(0, Math.min(99.9, d.percent || 0));
  benchEls.pct.textContent = pct > 0 && pct < 1 ? pct.toFixed(1) + '%' : Math.round(pct) + '%';
  // 只要有进展就先给 1%：宽度从 0 起步看着像「压根没开始」
  benchEls.bar.style.width = Math.max(1, pct) + '%';
  benchEls.elapsed.textContent = '已用 ' + fmtDurMs(d.elapsedMs);
  benchEls.eta.textContent = d.etaMs > 0 ? '预计还需 ' + fmtDurMs(d.etaMs) : '';
}

// 不在基准页时的慢轮询：任务要跑几分钟，切走以后进度不能就此消失。
function startBenchBadgePoll() {
  if (benchBadgeTimer) return;
  benchBadgeTimer = setInterval(async () => {
    try {
      const d = await api('/api/bench/status');
      benchStatus = d || null;
      syncBenchBadge(benchStatus);
    } catch (e) { /* 网络抖一下不算失败，下一轮再说 */ }
  }, 3000);
}
function stopBenchBadgePoll() {
  if (benchBadgeTimer) { clearInterval(benchBadgeTimer); benchBadgeTimer = 0; }
}

function stopBenchPoll() {
  if (benchTimer) { clearInterval(benchTimer); benchTimer = 0; }
  // 离开基准页：快速轮询停掉，但任务还在跑的话换成慢速的，badge 继续跳。
  if (benchRunning) startBenchBadgePoll();
}

async function startBench() {
  if (benchRunning) return;
  benchEls.start.disabled = true;
  benchEls.cancel.classList.remove('hidden');
  benchEls.result.classList.add('hidden');
  benchEls.progress.textContent = '准备中…';
  try {
    const r = await api('/api/bench/start', {});
    if (r.error) { benchEls.progress.textContent = r.error; }
    benchRunning = true;
  } catch (e) {
    benchEls.progress.textContent = '启动失败：' + e.message;
    benchEls.start.disabled = false;
    benchEls.cancel.classList.add('hidden');
    return;
  }
  benchEls.progress.textContent = '';
  // 一开始就把进度块和 badge 露出来：任务要跑几分钟，人很可能点完就切回编辑器了
  const seed = { running: true, step: '准备数据', detail: '建表中…', percent: 0, elapsedMs: 0 };
  renderBenchRun(seed);
  syncBenchBadge(seed);
  if (benchTimer) clearInterval(benchTimer);
  benchTimer = setInterval(pollBench, 1000);
}

async function cancelBench() {
  try { await api('/api/bench/cancel', {}); } catch (e) { /* 取消失败不打断 */ }
}

async function pollBench() {
  let d;
  try { d = await api('/api/bench/status'); } catch (e) {
    benchEls.progress.textContent = '读取进度失败：' + e.message;
    return;
  }
  benchStatus = d || null;
  syncBenchBadge(benchStatus);
  // 以服务端为准：刷新页面后任务还在后台跑，本地这个标志一开始是 false，
  // 不跟着改的话「切走以后要不要起慢轮询」就判错了。
  if (d) benchRunning = !!d.running;
  if (!d || !d.result) {
    // 没有任务在跑：清进度、恢复按钮
    benchRunning = false;
    stopBenchPoll();
    benchEls.start.disabled = false;
    benchEls.cancel.classList.add('hidden');
    benchEls.progress.textContent = '';
    renderBenchRun(null);
    return;
  }
  renderBenchRun(d);
  if (d.error) benchEls.progress.textContent = '出错了：' + d.error;

  if (!d.running && d.result && d.result.finished) {
    // 跑完了
    benchRunning = false;
    stopBenchPoll();
    benchEls.start.disabled = false;
    benchEls.cancel.classList.add('hidden');
    benchEls.progress.textContent = '';
    renderBenchRun(null);
    renderBenchResult(d.result);
  }
}

function fmtPerSec(v) {
  if (!v || v <= 0) return '—';
  if (v >= 10000) return (v / 10000).toFixed(1) + ' 万/秒';
  if (v >= 1000) return (v / 1000).toFixed(1) + ' k/秒';
  return v.toFixed(0) + '/秒';
}

function fmtRows(n) {
  if (n >= 1000000) return (n / 1000000).toFixed(1) + 'M';
  if (n >= 1000) return (n / 1000).toFixed(0) + 'k';
  return String(n);
}

// 基线能不能直接对比：同一规模 + 每个场景的处理行数一致，缺一不可。
//
// 以前只按场景名找上一次的值就硬算百分比，于是拿「scale 100 万」的老结果跟「10 万」
// 的新结果比，还赶上聚合从「20 次查询」改成「2000 万行扫描」，屏幕上出现
// ▲86219526% 这种数字 —— 不是变快了，是两个数根本不在量一个东西。宁可写「不比」，
// 也不能给个看着像性能暴涨的假数。
function benchBaseline(res) {
  const h = benchHistory;
  if (!h || !Array.isArray(h.scenarios) || !h.scenarios.length) return { map: null, why: '' };
  if (res && res.scale && h.scale && res.scale !== h.scale) {
    return { map: null, why: `上次是 ${fmtRows(h.scale)} 行规模、本次 ${fmtRows(res.scale)} 行，规模不同不比` };
  }
  const map = new Map();
  for (const s of h.scenarios) map.set(s.name, s);
  return { map, why: '' };
}

function renderBenchResult(res) {
  benchEls.result.classList.remove('hidden');

  const base = benchBaseline(res);
  if (res.error) {
    benchEls.cmp.textContent = res.error;
  } else if (benchHistory && benchHistory.startedAt) {
    const scale = benchHistory.scale ? ` · ${fmtRows(benchHistory.scale)} 行规模` : '';
    benchEls.cmp.textContent = `上次 ${benchHistory.startedAt}（v${benchHistory.version || '?'}${scale}）`
      + (base.why ? ` · ${base.why}` : '');
  } else {
    benchEls.cmp.textContent = '还没有历史记录 —— 这是第一次跑';
  }

  benchEls.rows.innerHTML = '';
  for (const s of res.scenarios || []) {
    const tr = el('tr');
    tr.appendChild(el('td', '', s.error ? (s.name + '（出错）') : s.name));
    tr.appendChild(el('td', 'dim', s.commit || ''));
    tr.appendChild(el('td', 'num', s.error ? '—' : fmtRows(s.rows)));
    tr.appendChild(el('td', 'num strong', s.error ? '—' : fmtPerSec(s.perSec)));
    // 对比列
    let cmpTd;
    const last = base.map ? base.map.get(s.name) : null;
    if (s.error || !last || !last.perSec) {
      cmpTd = el('td', 'dim', '—');
      if (last) cmpTd.title = '上次这个场景没跑出数';
    } else if (s.rows && last.rows && s.rows !== last.rows) {
      // 同名不同活：行数对不上就说明工作量变了（规模、次数、口径任一处改动都会这样）
      cmpTd = el('td', 'dim', '—');
      cmpTd.title = `上次处理 ${fmtRows(last.rows)} 行、本次 ${fmtRows(s.rows)} 行 —— 工作量和上次不一样，不比`;
    } else {
      const delta = ((s.perSec - last.perSec) / last.perSec) * 100;
      const txt = (delta >= 0 ? '▲ ' : '▼ ') + Math.abs(delta).toFixed(0) + '%';
      cmpTd = el('td', delta >= 0 ? 'up' : 'down', txt);
      cmpTd.title = `上次 ${fmtPerSec(last.perSec)}`;
    }
    tr.appendChild(cmpTd);
    benchEls.rows.appendChild(tr);
  }

  // 批量插入的「批大小 → 吞吐」曲线
  if (res.batches && res.batches.length) {
    benchEls.batch.innerHTML = '';
    const head = el('div', 'bench-batch-title', '批量插入：批大小 → 吞吐');
    benchEls.batch.appendChild(head);
    const list = el('div', 'bench-batch-list');
    const max = Math.max(...res.batches.map(b => b.perSec));
    for (const b of res.batches) {
      const row = el('div', 'bench-batch-row');
      row.appendChild(el('span', 'bb-size', b.size + ' 行/批'));
      const bar = el('div', 'bb-track');
      const fill = el('div', 'bb-fill');
      fill.style.width = max > 0 ? ((b.perSec / max) * 100).toFixed(1) + '%' : '0%';
      bar.appendChild(fill);
      row.appendChild(bar);
      row.appendChild(el('span', 'bb-val', fmtPerSec(b.perSec)));
      list.appendChild(row);
    }
    benchEls.batch.appendChild(list);
  }
}

document.getElementById('btnBenchStart').addEventListener('click', startBench);
document.getElementById('btnBenchCancel').addEventListener('click', cancelBench);

// 刷新页面后发现后台还有基准在跑：把 badge 点起来。
// 这条只在启动时探一次，之后交给 pollBench / badge 轮询自己维持。
api('/api/bench/status').then(d => {
  benchStatus = d || null;
  if (benchStatus && benchStatus.running) {
    benchRunning = true;
    syncBenchBadge(benchStatus);
    startBenchBadgePoll();
  }
}).catch(() => {});

/* ---------------- 模型图 ---------------- */

// 模型图是**逻辑模型**，不是库的镜像。
//
// 一张表归哪个域、哪两个字段之间是 1-1 / 1-N / M-N，全部由人定；图上没有
// 「库里有约束 / 没有约束」这层区分，因为逻辑层不宣称任何约束。库里的外键
// 在这张图上不出现 —— 把它变成物理图是第二阶段的事。
//
// 这条界线不是为了省事：一旦图上的线能从库自动长出来，用户删掉一条，下次
// 打开它又回来了，那这张图谁也不敢改。模型层必须先能被自由否认。

// 布局常量集中在一处：卡片宽高决定连线锚点，字段行高决定「线接在哪一行上」。
const ER = {
  cardW: 236,          // 卡片宽：刚好放下「employee_benefits」+「NUMERIC(12,2)」
  headH: 28,           // 标题栏高
  rowH: 20,            // 每行字段高
  cardPad: 8,          // 卡片底部留白
  // 卡片之间的间距。26 太挤（两张表像连成一张），再大又会让一组占满屏；
  // 48 时「两张表之间」的空当比卡片内边距厚一倍，一眼能分开又不散。
  gap: 48,
  groupPad: 18,        // 组框内边距
  groupHead: 30,       // 组标题色带高
  // 组与组之间要比组内松：跨组的线要从这条缝里穿过去，还得能看出「这是两组」。
  groupGap: 84,
  maxRows: 14,         // 卡片最多显示多少行字段，多了折成「还有 N 列」
  colGap: 96,          // 列间距：两侧对接的线在这里竖着走，通道要够宽才不挤成一束
  chanW: 44,           // 组框左侧的走线通道：往左出线的卡片要留出这段
  stub: 20,            // 连线离开字段行后先横着走这么一段，再拐弯
  laneGap: 12,         // 同一侧多条线之间的通道间距
  corner: 7,           // 折角圆角半径
};

// 分组色板的大小。色号 0..ER_TONES-1，-1 表示「按顺序取」。
// 和 style.css 里的 .g0…g15 一一对应，改一处必须改另一处。
const ER_TONES = 16;

// 视图状态（缩放 / 平移），和面板开合分开存：关了再开，
// 除非手动缩放否则每次都重新适应画布。
let erView = { zoom: 1, panX: 0, panY: 0 };
let erModel = null;      // 当前渲染出来的表 / 分组 / 边 / 画布尺寸
let erPan = null;        // 拖动画布的临时状态
let erDrag = null;       // 拖动某张卡片的临时状态
let erGroupDrag = null;  // 拖动某一整组的临时状态
let erLinkDrag = null;   // 从字段行拉关系的临时状态

// erDoc 是「模型元数据」：分组、卡片归属与坐标、表在不在图上、字段之间的关系。
// 存在服务端的 <数据目录>/diagram.json 里，键一律是**表 ID**（字符串化），
// 因为 RENAME 之后归属和位置要跟着那张表走，用表名做键的话改个名就散了。
let erDoc = null;        // null = 还没从服务端拉过
let erSaveTimer = 0;     // 保存的防抖句柄
let erHotGroup = '';     // 最近操作过的那一组，画在最上层
let erSelTable = '';     // 当前选中的卡片（只是选中，不等于打开这张表）
let erModelDoc = null;   // 当前模型的完整文档（表结构 + 布局都在这里）
let erModelList = [];    // 模型列表摘要（列表弹窗用）
let erSchema = [];       // 当前模型的表，转成画布用的卡片形状
let erMenuEl = null;     // 当前打开的浮层菜单

function erTKey(t) { return String(t.id || 0); }

function erValidCard(v) { return v === '11' || v === '1N' || v === 'NM'; }

function erTableByName(name) {
  for (const t of erSchema) {
    if (t.name === name) return t;
  }
  return null;
}

function erSameCols(a, b) {
  if (!a || !b || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (String(a[i]).toLowerCase() !== String(b[i]).toLowerCase()) return false;
  }
  return true;
}

function erCleanEndpoint(e) {
  if (!e) return null;
  // 表引用统一成字符串：模型里的表 id 是 "t1" 这种，老的 diagram.json 是数字，
  // 进内存后都按字符串比，省得到处 String() 一下。
  const t = typeof e.table === 'string' ? e.table.trim()
    : (Number.isFinite(e.table) && e.table > 0 ? String(e.table) : '');
  if (!t) return null;
  if (!Array.isArray(e.columns) || !e.columns.length) return null;
  const cols = e.columns.map(c => String(c).trim());
  if (cols.some(c => !c)) return null;
  return { table: t, columns: cols };
}

// erNormalizeDoc 把服务端/本地缓存来的东西整成可用的形状。
// 服务端已经清洗过一遍，这里再洗一遍是因为 erDoc 也会被本地的交互改写，
// 与其在十几处调用点各写一遍校验，不如进出口各洗一次。
function erNormalizeDoc(d) {
  const out = { version: 3, groups: [], defaultGroup: { name: '', color: -1 }, tables: {}, links: [] };
  if (!d) return out;

  // 默认分组（未分组）的外观：没有它也能跑，有就洗一遍
  if (d.defaultGroup && typeof d.defaultGroup === 'object') {
    const dg = d.defaultGroup;
    let c = Number.isFinite(dg.color) ? dg.color : -1;
    if (c < 0 || c > ER_TONES - 1) c = -1;
    out.defaultGroup = { name: String(dg.name || '').slice(0, 40), color: c };
  }

  if (Array.isArray(d.groups)) {
    const seen = new Set();
    for (const g of d.groups) {
      if (!g || !g.id) continue;
      const id = String(g.id);
      if (seen.has(id)) continue;
      seen.add(id);
      let color = Number.isFinite(g.color) ? g.color : -1;
      if (color < -1 || color > ER_TONES - 1) color = -1;
      // 组坐标只对空组有意义：有成员的组，框由卡片包围盒算。
      const hasPos = Number.isFinite(g.x) && Number.isFinite(g.y);
      out.groups.push({
        id, name: String(g.name || '').slice(0, 40), color,
        x: hasPos ? g.x : null, y: hasPos ? g.y : null,
      });
    }
  }

  const gids = new Set(out.groups.map(g => g.id));
  if (d.tables && typeof d.tables === 'object') {
    for (const k in d.tables) {
      const c = d.tables[k];
      if (!c || typeof c !== 'object') continue;
      // 坐标可以是 null：表被移进某个分组但还没被拖过，这时有归属没位置。
      const hasPos = Number.isFinite(c.x) && Number.isFinite(c.y);
      // 表自己的色号：-1 = 跟随所属分组（没设过也是它）
      let tcolor = Number.isFinite(c.color) ? c.color : -1;
      if (tcolor < 0 || tcolor > ER_TONES - 1) tcolor = -1;
      out.tables[k] = {
        group: gids.has(c.group) ? c.group : '',
        x: hasPos ? c.x : null,
        y: hasPos ? c.y : null,
        hidden: c.hidden === true,
        color: tcolor,
      };
    }
  }

  if (Array.isArray(d.links)) {
    const seen = new Set();
    for (const ln of d.links) {
      if (!ln || !ln.id) continue;
      const id = String(ln.id);
      if (seen.has(id)) continue;
      const from = erCleanEndpoint(ln.from);
      const to = erCleanEndpoint(ln.to);
      if (!from || !to) continue;
      // 一列对两列不是一条关系，是两条被写进了一条。
      if (from.columns.length !== to.columns.length) continue;
      // 同表同列自连什么也表达不了；同表不同列是合法的（上级编号）。
      if (from.table === to.table && erSameCols(from.columns, to.columns)) continue;
      seen.add(id);
      out.links.push({
        id,
        from, to,
        card: erValidCard(ln.card) ? ln.card : '1N',
      });
    }
  }
  return out;
}

// erCardRec 拿到一张表在图上的记录，没有就现建一个。
//
// 不要用「取出来、改、整个换掉」的写法：那会把 hidden 一起丢掉，
// 表现成「拖动过一次，收起的表又冒出来了」。
// erGroupRec 拿到一个组在侧车里的记录（未分组没有记录，返回 null）。
//
// 组的位置存这里：**有成员时框由卡片算，这份坐标不参与**；只在组里一张表都
// 没有的时候用它 —— 否则空组没有任何可依附的东西，拖完一渲染就弹回自动布局。
function erGroupRec(g) {
  if (!erDoc || !g || !g.gid) return null;
  let rec = erDoc.groups.find(x => x.id === g.gid);
  if (!rec) {
    rec = { id: g.gid, name: g.name || '', color: -1, x: null, y: null };
    erDoc.groups.push(rec);
  }
  return rec;
}

function erCardRec(t) {
  if (!erDoc) erDoc = erNormalizeDoc(null);
  const k = erTKey(t);
  let c = erDoc.tables[k];
  if (!c) {
    c = { group: '', x: null, y: null, hidden: false, color: -1 };
    erDoc.tables[k] = c;
  }
  if (typeof c.hidden !== 'boolean') c.hidden = false;
  if (!Number.isFinite(c.color)) c.color = -1;
  return c;
}

// erSave 落盘。防抖 300ms：拖一张卡片松手只写一次，连着拖几张也只写一次。
// 失败不弹提示 —— 布局存不下来不影响用库，弹个红条反而打断看图。
function erSave() {
  if (erSaveTimer) clearTimeout(erSaveTimer);
  // 记下这次改的是哪个模型：防抖 300ms 里可能已经切到别的模型了，
  // 那时再写就会把 A 的布局灌进 B（踩过：切模型/删模型之后，残留的定时器
  // 把上一个模型的分组写进了当前模型的文件）。
  const mid = erModelDoc ? erModelDoc.id : '';
  erSaveTimer = setTimeout(() => {
    erSaveTimer = 0;
    if (!erModelDoc || erModelDoc.id !== mid) return;
    erSaveNow();
  }, 300);
}

// erSaveNow 立刻落盘（定版/回滚前必须先调它：定版的对象是「已存下来的那份」）。
function erSaveNow() {
  if (erSaveTimer) { clearTimeout(erSaveTimer); erSaveTimer = 0; }
  if (!erModelDoc || !erDoc) return Promise.resolve(null);
  const body = erDocToModel(erDoc, erModelDoc);
  return api('/api/models/' + encodeURIComponent(erModelDoc.id), body)
    .then(m => { if (m && m.id) { erModelDoc.updatedAt = m.updatedAt; } return m; })
    .catch(() => null);
}

const erPanel = document.getElementById('erPanel');
const erStage = document.getElementById('erStage');
const erCanvas = document.getElementById('erCanvas');
const erNote = document.getElementById('erNote');
const erLegend = document.getElementById('erLegend');

// 「显示详略」：卡片上画多少东西。
//
// 这是**看图的粒度**，不是「哪些表在图上」（那是收起）。表多的时候先只看表名
// 认结构，要看字段再切回来 —— 比一张张收起省事，也不会改任何数据。
const ER_DETAIL_KEY = 'godb.erDetail';
const ER_DETAILS = ['name', 'field', 'fk'];
let erDetail = (() => {
  let v = '';
  try { v = localStorage.getItem(ER_DETAIL_KEY) || ''; } catch (e) { /* 隐私模式 */ }
  return ER_DETAILS.indexOf(v) >= 0 ? v : 'field';
})();

// erFkCols 收集这张表里**参与关系**的列（小写）。
//
// 用户说的「外键」在图上是「有连线连着的字段」：连线是手画的，库里的
// REFERENCES 不上图 —— 所以这里只读 erDoc.links，不看 catalog。
function erFkCols(t) {
  const id = erTKey(t);
  const set = new Set();
  const links = (erDoc && erDoc.links) || [];
  for (const ln of links) {
    if (String(ln.from.table) === id) for (const c of ln.from.columns) set.add(String(c).toLowerCase());
    if (String(ln.to.table) === id) for (const c of ln.to.columns) set.add(String(c).toLowerCase());
  }
  return set;
}

// erColVisible 是卡片上真正画出来的列。索引必须和 erColY 对齐 ——
// 连线的落点按「第几行」算，两个地方各算一次就会错行。
const ER_TYPE_ALIAS = {
  // PG 的内部名 → SQL 标准写法。同一张图上两张卡片一个写 int4、一个写 integer，
  // 不是因为类型不同，而是两个来源一个给 typname、一个给 format_type。
  int2: 'smallint', int4: 'integer', int8: 'bigint',
  bool: 'boolean', float4: 'real', float8: 'double precision',
  bpchar: 'char', timestamptz: 'timestamp with time zone', timetz: 'time with time zone',
};
// 卡片上的类型名只当记号用，写法得统一：库里读回来的是小写内部名，手写的可能是
// 大写 INTEGER，混在一列里像两个人做的。只统一**显示**，不动模型里存的那个字符串
// —— 设计器打开还是用户写什么就是什么，改这里不会悄悄改数据。
function erTypeLabel(type) {
  const s = String(type || '').trim();
  if (!s) return '';
  const m = /^([^(]+?)\s*(\(.*\))?$/.exec(s);
  const base = (m ? m[1] : s).toLowerCase().replace(/\s+/g, ' ');
  const args = m && m[2] ? m[2].replace(/\s+/g, '') : '';
  return (ER_TYPE_ALIAS[base] || base) + args;
}

function erColVisible(t) {
  if (erDetail === 'name') return [];
  let cols = t.columns;
  if (erDetail === 'fk') {
    const fk = erFkCols(t);
    cols = cols.filter(c => fk.has(String(c.name).toLowerCase()));
  }
  return cols.slice(0, ER.maxRows);
}

function erRowsOf(t) {
  return erColVisible(t).length;
}

function erCardHeight(t) {
  const rows = erRowsOf(t);
  // 还有没画出来的列时补一行提示；一列都不画（只显示表名）就不提示了，
  // 那时卡片本来就是一条，提示行反而成了唯一内容。
  const extra = rows && t.columns.length > rows ? 1 : 0;
  return ER.headH + (rows + extra) * ER.rowH + ER.cardPad;
}

function erColIndex(t, name) {
  const want = String(name || '').toLowerCase();
  for (let i = 0; i < t.columns.length; i++) {
    if (t.columns[i].name.toLowerCase() === want) return i;
  }
  return -1;
}

// erColRow 是这一列**画在第几行**（-1 = 这一列现在没画出来）。
function erColRow(t, name) {
  const want = String(name || '').toLowerCase();
  const cols = erColVisible(t);
  for (let i = 0; i < cols.length; i++) {
    if (String(cols[i].name).toLowerCase() === want) return i;
  }
  return -1;
}

// erColY 是某一列在图上的中心 y —— 连线就是接在这个高度上。
//
// 只按**画出来的行**算：某一列在当前详略下没画出来（比如「只显示表名」），
// 线就落在卡片中心，而不是凭空指着一个不存在的位置。
//
// 找不到那一列时返回卡片**中心**而不是第一行：宁可线落在卡片中间，
// 也不要落在第一行上，那是在骗人说「接的就是这一列」。
function erColY(card, t, name) {
  let i = erColRow(t, name);
  if (i < 0) return card.y + card.h / 2;
  if (i >= ER.maxRows) i = ER.maxRows - 1;
  return card.y + ER.headH + i * ER.rowH + ER.rowH / 2;
}

// erBuildModel 把「表 + 用户画的关系」整理成「分组 + 边」。
//
// 这里没有任何推导：边就是 erDoc.links 原样搬过来，一条不多一条不少。
// 库里写着 REFERENCES 也不会凭空多出一条线 —— 那是物理图的事。
function erBuildModel(tables) {
  if (!erDoc) erDoc = erNormalizeDoc(null);

  // 收起的表不上图：表还在库里，只是这张画布不看它。
  const shown = tables.filter(t => {
    const c = erDoc.tables[erTKey(t)];
    return !(c && c.hidden);
  });
  const shownIds = new Set(shown.map(t => erTKey(t)));
  const byId = new Map();
  for (const t of shown) byId.set(erTKey(t), t);

  const edges = [];
  for (const ln of erDoc.links) {
    const from = byId.get(String(ln.from.table));
    const to = byId.get(String(ln.to.table));
    // 一端被收起时整条线不画：半条线没有意义，端点也不在画布上。
    if (!from || !to) continue;
    if (!shownIds.has(erTKey(from)) || !shownIds.has(erTKey(to))) continue;
    if (erColIndex(from, ln.from.columns[0]) < 0) continue;
    if (erColIndex(to, ln.to.columns[0]) < 0) continue;
    edges.push({
      id: ln.id,
      link: ln,
      from, to,
      fromCol: ln.from.columns[0],
      toCol: ln.to.columns[0],
      card: ln.card,
    });
  }

  const groups = erBuckets(shown);
  for (const g of groups) erOrderGroup(g, edges);

  erPlaceModel(groups);
  erRelayoutBoxes(groups);

  // 组框要把**组内的线**也包进去：卡片右侧出线后要竖着走一段（stub + 通道偏移），
  // 绕行时还会在卡片下方横着走 —— 这些都在卡片包围盒外面。先量一遍差多少，
  // 再带着这个余量重摆一次：组内连线的形状只跟卡片相对位置有关，平移不影响，
  // 所以量一次就够，不会越量越大。
  const extra = erMeasureEdgeOverhang(groups, edges);
  if (extra.size) {
    for (const g of groups) {
      const e = extra.get(erGroupKey(g));
      g._padR = e ? e.r : 0;
      g._padB = e ? e.b : 0;
    }
    erPlaceModel(groups);
    erRelayoutBoxes(groups);
  }

  return {
    tables: shown,
    groups, edges,
    hidden: tables.length - shown.length,
    w: erModelW(groups), h: erModelH(groups),
  };
}

// erMeasureEdgeOverhang 量出「组内的线比卡片包围盒多出去多少」。
//
// 只算两端在同一组里的线：跨组的线走组与组之间的通道，那条通道谁都不属于，
// 算进任何一边都会把两个框挤到一起。返回 Map<组 key, {r, b}>（右 / 下 的额外量）。
function erMeasureEdgeOverhang(groups, edges) {
  const rects = [];
  const groupOf = new Map();
  for (const g of groups) {
    for (const t of g.tables) {
      if (!t._er) continue;
      rects.push(t._er);
      groupOf.set(t, g);
    }
  }
  // 通道号必须和画线时一致，否则量的是另一条线
  erAssignLanes(edges);

  const box = new Map();   // 组 key → {minX,minY,maxX,maxY}
  for (const e of edges) {
    const a = e.from._er, b = e.to._er;
    if (!a || !b) continue;
    const g = groupOf.get(e.from);
    if (!g || g !== groupOf.get(e.to)) continue;
    const ay = erColY(a, e.from, e.fromCol);
    const by = erColY(b, e.to, e.toCol);
    const geom = erEdgeGeom(a, b, ay, by, e.lane, rects.filter(r => r !== a && r !== b));
    const key = erGroupKey(g);
    let cur = box.get(key);
    if (!cur) { cur = { minX: Infinity, minY: Infinity, maxX: -Infinity, maxY: -Infinity }; box.set(key, cur); }
    for (const p of geom.pts) {
      if (p.x < cur.minX) cur.minX = p.x;
      if (p.y < cur.minY) cur.minY = p.y;
      if (p.x > cur.maxX) cur.maxX = p.x;
      if (p.y > cur.maxY) cur.maxY = p.y;
    }
    // 爪子 / 一横画在卡片外 10px 左右，再留一点气口
    cur.maxX += 12;
    cur.maxY += 6;
  }

  const over = new Map();
  for (const g of groups) {
    const cur = box.get(erGroupKey(g));
    if (!cur) continue;
    let right = -Infinity, bottom = -Infinity;
    for (const t of g.tables) {
      if (!t._er) continue;
      right = Math.max(right, t._er.x + t._er.w);
      bottom = Math.max(bottom, t._er.y + t._er.h);
    }
    if (right === -Infinity) continue;
    const r = Math.max(0, Math.round(cur.maxX - right));
    const b = Math.max(0, Math.round(cur.maxY - bottom));
    if (!r && !b) continue;
    over.set(erGroupKey(g), { r, b });
  }
  return over;
}

// erBuckets 按用户划的分组放表，不猜。
//
// 早先的版本按外键连通分量自动分组：A 引用 B 就把它们并成一组。看起来聪明，
// 但「订单引用客户」不代表它们属于同一个业务域 —— 那种自动分组错得理直气壮，
// 用户还改不了（成员是推导出来的）。现在分组是用户建的一等对象，
// 没建组就全部进「未分组」，宁可一开始散着，也不要猜错。
function erBuckets(tables) {
  const groups = [];
  const byId = new Map();
  for (const g of erDoc.groups) {
    const ng = { gid: g.id, name: g.name, color: g.color, tables: [], loose: false, empty: false };
    groups.push(ng);
    byId.set(g.id, ng);
  }

  // 「默认分组」：没归组的表都在这儿。它不是 groups 里的记录，但用户可以给它
  // 改名、挑色（存在 erDoc.defaultGroup）—— 于是它也能像真组一样被操作，
  // 只是不能删（删了这些表就没地方呆了）。
  const dg = (erDoc && erDoc.defaultGroup) || {};
  const loose = {
    gid: '', name: dg.name || '', color: Number.isFinite(dg.color) ? dg.color : -1,
    tables: [], loose: true, empty: false,
  };
  for (const t of tables) {
    const c = erDoc.tables[erTKey(t)];
    const g = c && c.group ? byId.get(c.group) : null;
    if (g) g.tables.push(t); else loose.tables.push(t);
  }

  // 空组留着：用户刚建的组还没放表，删掉会让「新建分组」看起来毫无反应。
  for (const g of groups) if (!g.tables.length) g.empty = true;

  const out = groups.slice();
  if (loose.tables.length) out.push(loose);
  out.forEach((g, i) => {
    g.idx = i;
    // tone = -1 表示「没挑过色」，渲染成皮肤的默认色（.gd）。
    // 以前没挑过就按序号轮流取马卡龙色，一组一个颜色 —— 组一多满屏花花绿绿，
    // 而且「默认长什么样」变成碰运气。
    g.tone = g.color >= 0 ? g.color : -1;
  });
  return out;
}

// erOrderGroup 决定组内上下顺序：一对一/一对多里「一」的那端在上，多的一端在下。
//
// 用「松弛」而不是拓扑排序：关系成环（a 连着 b、b 又连着 a）在真实模型里
// 很常见，拓扑排序会直接失败，松弛只要给个上限就能收敛到「尽量分层」。
function erOrderGroup(g, edges) {
  if (g.tables.length < 2) return;
  const names = new Set(g.tables.map(t => t.name));

  // 邻接表：组内的边才算，跨组的边不参与「谁挨着谁」（那两张表根本不在一个框里）
  const adj = new Map(g.tables.map(t => [t.name, []]));
  for (const e of edges) {
    if (e.from.name === e.to.name) continue;
    if (!names.has(e.from.name) || !names.has(e.to.name)) continue;
    adj.get(e.from.name).push(e.to.name);
    adj.get(e.to.name).push(e.from.name);
  }
  const hasEdge = [...adj.values()].some(list => list.length);

  // 没有任何关系：按名字 —— 至少是稳定、可预期的顺序
  if (!hasEdge) {
    g.tables.sort((a, b) => a.name.localeCompare(b.name));
    return;
  }

  // 从「度数最大」的表开始走 BFS。hub 先出场，它的邻居紧跟着排，
  // 网格填充时就会落在它旁边 —— 这比按名字排更能让相连接的表挨在一起。
  const start = [...g.tables].sort((a, b) =>
    (adj.get(b.name).length - adj.get(a.name).length) || a.name.localeCompare(b.name))[0];
  const seen = new Set([start.name]);
  const order = [];
  const queue = [start.name];
  while (queue.length) {
    const cur = queue.shift();
    order.push(cur);
    const next = adj.get(cur).slice().sort();
    for (const nb of next) {
      if (seen.has(nb)) continue;
      seen.add(nb);
      queue.push(nb);
    }
  }
  // 断开的孤岛接在后面（它们本来就没关系，放哪都一样）
  for (const t of g.tables) if (!seen.has(t.name)) order.push(t.name);

  const pos = new Map(order.map((n, i) => [n, i]));

  // 重心法收敛几轮：每张表排到「它邻居们的平均位置」上去。
  //
  // 这是画图算法的老套路（Sugiyama 的层内排序）。直觉很简单 —— 一条边的两端
  // 在顺序上靠得越近，落到网格里越可能在同一行/相邻行，线就越短、越不容易交叉。
  // 只排 3 轮：再排下去收益很小，还可能出现「加一张表整组大洗牌」。
  for (let round = 0; round < 3; round++) {
    const key = new Map();
    for (const t of order) {
      const nb = adj.get(t);
      if (!nb.length) { key.set(t, pos.get(t)); continue; }
      let sum = 0;
      for (const m of nb) sum += pos.get(m);
      key.set(t, sum / nb.length);
    }
    order.sort((a, b) => (key.get(a) - key.get(b)) || (pos.get(a) - pos.get(b)));
    order.forEach((n, i) => pos.set(n, i));
  }

  g.tables.sort((a, b) => pos.get(a.name) - pos.get(b.name));
}

// erSquareScore 是「这个宽高比有多不像方形」的代价：0 = 正方。
// 取对数再平方，2:1 和 1:2 罚得一样重 —— 竖着一条和横着一条都难读。
function erSquareScore(w, h) {
  if (!w || !h) return 0;
  const r = Math.log(w / h);
  return r * r;
}

// erGroupPlan 把组内成员分成若干列，并算出这一组的净宽净高。
//
// 列数不是「总高 / 定值」，而是**枚举一遍挑最像方形的那个**：
// 一张表的组当然是一列；十张表的组排成一条竖线或者一条横排都很难读，
// 摊成 3×3 才一眼看得全。列高也不按张数硬分（卡片高度能差一倍），
// 而是「下一张放进当前最矮的那一列」，把列高压平。
function erGroupPlan(g) {
  const n = g.tables.length;
  if (!n) return { cols: [[]], w: 0, h: g.empty ? 24 : 0 };

  const hs = new Map(g.tables.map(t => [t, erCardHeight(t)]));
  const tryCols = c => {
    const cols = Array.from({ length: c }, () => []);
    const hts = new Array(c).fill(0);
    for (const t of g.tables) {
      let k = 0;
      for (let i = 1; i < c; i++) if (hts[i] < hts[k]) k = i;
      cols[k].push(t);
      hts[k] += hs.get(t) + ER.gap;
    }
    const h = Math.max(...hts.map(x => Math.max(0, x - ER.gap)));
    return { cols, w: c * ER.cardW + (c - 1) * ER.colGap, h };
  };

  let best = tryCols(1);
  let bestScore = erSquareScore(best.w, best.h);
  for (let c = 2; c <= n; c++) {
    const p = tryCols(c);
    const score = erSquareScore(p.w, p.h);
    // 0.02 的阈值：2% 以内的改善不值得换列数，免得 6 张表在 2/3 列之间来回横跳
    if (score < bestScore - 0.02) { best = p; bestScore = score; }
  }
  return best;
}

// erPickGroupCols 决定「一行摆几个组」。
//
// 组也是一个一个的块：组少的时候一排铺开会很宽，组多的时候又排成一条竖线。
// 和组内一样，枚举每行几个，挑整张图最接近方形的那个。
function erPickGroupCols(sizes) {
  const n = sizes.length;
  if (n < 2) return Math.max(1, n);
  let best = n, bestScore = Infinity;
  for (let k = 1; k <= n; k++) {
    let totalW = 0, totalH = 0, rowW = 0, rowH = 0, cnt = 0;
    for (let i = 0; i < n; i++) {
      rowW += (cnt ? ER.groupGap : 0) + sizes[i].w;
      rowH = Math.max(rowH, sizes[i].h);
      if (++cnt === k || i === n - 1) {
        totalW = Math.max(totalW, rowW);
        totalH += (totalH ? ER.groupGap : 0) + rowH;
        rowW = 0; rowH = 0; cnt = 0;
      }
    }
    const score = erSquareScore(totalW, totalH);
    if (score < bestScore - 0.02) { bestScore = score; best = k; }
  }
  return best;
}

// erAutoPlace 只摆卡片和组框的外接尺寸，不动用户的坐标。
function erAutoPlace(groups) {
  const plans = new Map();
  const sizes = groups.map(g => {
    const plan = erGroupPlan(g);
    plans.set(g, plan);
    // 组内的线在卡片右侧还要竖着走一段，占的宽度由 erMeasureEdgeOverhang 量出来。
    // 这里把它算进占位，下一个组才会让开 —— 否则框是大了，却和旁边的组叠在一起。
    const padR = g._padR || 0;
    // 空组的框由 erRelayoutBoxes 定死成「一张卡片的宽 + 内边距」（没有 chanW，
    // 也没有卡片可包），这里必须用同一个尺寸占位，不然预留的和画出来的对不上。
    const w = (g.empty ? ER.cardW + ER.groupPad * 2
      : ER.groupPad * 2 + ER.chanW + plan.w) + padR;
    const h = (g.empty ? ER.groupHead + ER.groupPad * 2 + 24
      : ER.groupHead + ER.groupPad * 2 + plan.h) + (g._padB || 0);
    return { w, h };
  });

  // 每行几个组由整张图的宽高比定；换行之后行高按本行最高的那一组算。
  const perRow = erPickGroupCols(sizes);
  let rowX = 0, rowY = 0, rowH = 0, inRow = 0;
  for (let i = 0; i < groups.length; i++) {
    const g = groups[i];
    const { w: boxW, h: boxH } = sizes[i];
    if (inRow === perRow) {
      rowX = 0;
      rowY += rowH + ER.groupGap;
      rowH = 0;
      inRow = 0;
    }
    const plan = plans.get(g);
    let x = rowX + ER.groupPad + ER.chanW;
    const y0 = rowY + ER.groupHead + ER.groupPad;
    for (const col of plan.cols) {
      let y = y0;
      for (const t of col) {
        const h = erCardHeight(t);
        t._er = { x, y, w: ER.cardW, h };
        y += h + ER.gap;
      }
      x += ER.cardW + ER.colGap;
    }
    g.box = { x: rowX, y: rowY, w: boxW, h: boxH };
    // 空组被拖到过某处就待在那儿。仍然照常推进 rowX —— 自动布局不能因为
    // 某个组被挪走就整体重排，那会让「拖一个组，别的组跟着动」以另一种方式回来。
    if (!g.tables.length) {
      const rec = erGroupRec(g);
      if (rec && rec.x !== null && rec.y !== null) {
        g.box.x = rec.x;
        g.box.y = rec.y;
      }
    }
    rowX += boxW + ER.groupGap;
    rowH = Math.max(rowH, boxH);
    inRow++;
  }
}

// erPlaceModel 先自动摆，再用手工坐标覆盖。
//
// 只要有一张卡片被拖过，整份坐标就已经存下来了（erSnapshotCards 存全量），
// 所以「有坐标 = 用户摆过」。这时新出现的表（刚建、刚移组、刚从清单放回来）
// 没有坐标，留在自动位置多半会压在别人身上 —— 用户看到的是「新表不见了」。
function erPlaceModel(groups) {
  erAutoPlace(groups);

  let anyPos = false;
  let minX = Infinity, maxBottom = -Infinity;
  for (const g of groups) {
    for (const t of g.tables) {
      const c = erDoc.tables[erTKey(t)];
      if (!c || c.x === null || c.y === null) continue;
      anyPos = true;
      t._er.x = c.x;
      t._er.y = c.y;
      if (c.x < minX) minX = c.x;
      if (c.y + t._er.h > maxBottom) maxBottom = c.y + t._er.h;
    }
  }
  if (!anyPos) return;

  for (const g of groups) {
    const miss = [];
    let anchorX = null, anchorBottom = -Infinity;
    for (const t of g.tables) {
      const c = erDoc.tables[erTKey(t)];
      if (c && c.x !== null) {
        if (anchorX === null || c.x < anchorX) anchorX = c.x;
        if (c.y + t._er.h > anchorBottom) anchorBottom = c.y + t._er.h;
      } else {
        miss.push(t);
      }
    }
    if (!miss.length) continue;
    // 组里一张都没摆过 → 看这个组自己有没有落脚点（曾经是空组、被拖到过某处），
    // 有就把第一张表放进那个框里；没有才接在全图下面。
    let x = anchorX, y = anchorBottom + 40;
    if (anchorX === null) {
      const rec = erGroupRec(g);
      if (rec && rec.x !== null && rec.y !== null) {
        x = rec.x + ER.groupPad + ER.chanW;
        y = rec.y + ER.groupHead + ER.groupPad;
      } else {
        x = minX;
        y = maxBottom + 40;
      }
    }
    for (const t of miss) {
      t._er.x = x;
      t._er.y = y;
      x += t._er.w + ER.gap;
    }
  }
}

// erRelayoutBoxes 把组框包到成员卡片的包围盒。
//
// 不再做「只包抱团那一簇」的判断：分组现在是用户明确划的，一张表拖远了
// 它也还是这组的，框跟着张开是对的。以前那个判断是为了绕开「自动分组
// 把无关的表塞进一组」的问题，分组本身正确之后就不成立了。
function erRelayoutBoxes(groups) {
  for (const g of groups) {
    const members = g.tables.filter(t => t._er);
    if (!members.length) {
      if (!g.box) g.box = { x: 0, y: 0, w: 0, h: 0 };
      g.box.w = ER.cardW + ER.groupPad * 2;
      g.box.h = ER.groupHead + ER.groupPad * 2 + 24;
      continue;
    }
    let minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
    for (const t of members) {
      const r = t._er;
      if (r.x < minX) minX = r.x;
      if (r.y < minY) minY = r.y;
      if (r.x + r.w > maxX) maxX = r.x + r.w;
      if (r.y + r.h > maxY) maxY = r.y + r.h;
    }
    g.box = {
      x: minX - ER.groupPad - ER.chanW,
      y: minY - ER.groupHead - ER.groupPad,
      // 右边只留内边距：chanW 是**左侧**的走线通道（往左出线的卡片要那段）。
      // 以前两边都加 chanW，框比自动布局预留的宽出一个 chanW（44px），
      // 组间距 46 被吃掉只剩 2px —— 看起来就是「组和组挨在一起/重叠」。
      // _padR 是组内连线伸出去的那一段（见 erMeasureEdgeOverhang）。
      w: maxX - minX + ER.groupPad * 2 + ER.chanW + (g._padR || 0),
      h: maxY - minY + ER.groupHead + ER.groupPad * 2 + (g._padB || 0),
    };
  }
}

function erModelW(groups) {
  let maxX = 0;
  for (const g of groups) if (g.box && g.box.x + g.box.w > maxX) maxX = g.box.x + g.box.w;
  return maxX + 40;
}

function erModelH(groups) {
  let maxY = 0;
  for (const g of groups) if (g.box && g.box.y + g.box.h > maxY) maxY = g.box.y + g.box.h;
  return maxY + 40;
}

function erGroupKey(g) { return g.loose ? 'loose' : g.gid; }

// 色号 → 类名。tone < 0 是「没挑过色」，走皮肤的默认色 .gd；
// 以前这种情况按序号给一个马卡龙色，现在统一由皮肤决定。
function erToneCls(tone) { return tone >= 0 ? 'g' + tone : 'gd'; }

// DOM 顺序就是层级：后画的压在上面。卡片拖到别的组旁边时，如果它还沉在
// 下面，会被别人的卡片盖住 —— 明明是自己正在摆的那张，却看不见。
function erDrawOrder(groups) {
  if (!erHotGroup) return groups;
  const rest = groups.filter(g => erGroupKey(g) !== erHotGroup);
  const hot = groups.filter(g => erGroupKey(g) === erHotGroup);
  return rest.concat(hot);
}

function erGroupTitle(g) {
  if (g.name) return g.name;
  if (g.loose) return `未分组 · ${g.tables.length} 张表`;
  return '未命名分组';
}

// 默认分组的名字/颜色存在 erDoc.defaultGroup 里：它不是 groups 的成员，
// 但和真组一样要能改名换色。
function erDefaultGroupRec() {
  if (!erDoc) erDoc = erNormalizeDoc(null);
  if (!erDoc.defaultGroup) erDoc.defaultGroup = { name: '', color: -1 };
  return erDoc.defaultGroup;
}

const SVGNS = 'http://www.w3.org/2000/svg';

function erSvg(tag, attrs) {
  const n = document.createElementNS(SVGNS, tag);
  for (const k in attrs) n.setAttribute(k, attrs[k]);
  return n;
}

// erPolyPath 把一串轴对齐的点连成带圆角的折线。
//
// 用直角折线而不是曲线：两条线交叉时，曲线看不出谁在上面，折线还能读出
// 走向（先横、再竖、再横）；而且字段级的线经常是「同一侧出一堆平行竖段」，
// 折线才是整齐的，曲线会糊成一团。
function erPolyPath(pts, r) {
  const p = [];
  for (const q of pts) {
    const last = p[p.length - 1];
    if (!last || Math.abs(last.x - q.x) > 0.5 || Math.abs(last.y - q.y) > 0.5) p.push(q);
  }
  if (p.length < 2) return '';
  let d = `M ${p[0].x} ${p[0].y}`;
  for (let i = 1; i < p.length - 1; i++) {
    const a = p[i - 1], b = p[i], c = p[i + 1];
    const l1 = Math.hypot(b.x - a.x, b.y - a.y);
    const l2 = Math.hypot(c.x - b.x, c.y - b.y);
    if (l1 < 0.5 || l2 < 0.5) { d += ` L ${b.x} ${b.y}`; continue; }
    const rr = Math.min(r, l1 / 2, l2 / 2);
    d += ` L ${b.x - (b.x - a.x) / l1 * rr} ${b.y - (b.y - a.y) / l1 * rr}`;
    d += ` Q ${b.x} ${b.y} ${b.x + (c.x - b.x) / l2 * rr} ${b.y + (c.y - b.y) / l2 * rr}`;
  }
  const last = p[p.length - 1];
  return d + ` L ${last.x} ${last.y}`;
}

// erBlocksInRun 判断一条横线（x1..x2，高度 y）有没有压在某张卡片上。
//
// 用 4px 容差：线正好贴着卡片边缘走是正常的（出线段就贴着），只有真的**穿进**
// 卡片里才算挡路，否则每一条线都会被判定成被挡，通道选择全乱。
function erBlocksInRun(avoid, x1, x2, y) {
  const lo = Math.min(x1, x2), hi = Math.max(x1, x2);
  for (const r of avoid) {
    if (r.x + r.w < lo - 4 || r.x > hi + 4) continue;
    if (y < r.y - 4 || y > r.y + r.h + 4) continue;
    return true;
  }
  return false;
}

function erBlocksInCol(avoid, y1, y2, x) {
  const lo = Math.min(y1, y2), hi = Math.max(y1, y2);
  for (const r of avoid) {
    if (x < r.x - 5 || x > r.x + r.w + 5) continue;
    if (r.y + r.h < lo - 5 || r.y > hi + 5) continue;
    return true;
  }
  return false;
}

// erFreeRunX / erFreeRunY 找一条不压卡片的通道。
//
// 为什么需要它：左边一组连右边一组，中间那组就挡在路中间，原来「取两端中线」
// 的做法会把竖线直接穿进中间那组的卡片里 —— 卡片画在连线上面，看起来就是
// 「线进了这张表又从另一边出来」，而且如果它正好压在某个字段行上（实测过：
// 两端都是第 0 行时），还会被误读成「那条线接的是这一列」。
//
// 候选值只取卡片边缘外 `stub + 11` 处的两条线：绕行的最优解一定贴着某张卡片的边，
// 在中间随便取点没有意义。
//
// 为什么是 stub + 11 而不是 11：卡片自己的出线段就占掉「边缘往外 20px」这一条带，
// 通道贴着边缘的话会和别的线的出线段**共线重叠**，两段线叠成一段，看起来就像
// 那条线接在这个字段上（实测撞过：两端都是第 0 行时最容易）。
function erFreeRunX(avoid, y1, y2, want, lo, hi) {
  if (!erBlocksInCol(avoid, y1, y2, want)) return want;
  const gap = ER.stub + 11;
  let best = want, bestD = Infinity;
  for (const r of avoid) {
    for (const x of [r.x - gap, r.x + r.w + gap]) {
      if (x < lo || x > hi) continue;
      if (erBlocksInCol(avoid, y1, y2, x)) continue;
      const d = Math.abs(x - want);
      if (d < bestD) { bestD = d; best = x; }
    }
  }
  return best;
}

function erFreeRunY(avoid, x1, x2, want) {
  if (!erBlocksInRun(avoid, x1, x2, want)) return want;
  let best = want, bestD = Infinity;
  for (const r of avoid) {
    for (const y of [r.y - 8, r.y + r.h + 8]) {
      if (y < 0) continue;
      if (erBlocksInRun(avoid, x1, x2, y)) continue;
      const d = Math.abs(y - want);
      if (d < bestD) { bestD = d; best = y; }
    }
  }
  return best;
}

// erEdgeGeom 算一条字段到字段的线怎么走。
//
// 端点落在**字段行的左右边缘**上，不是卡片边缘 —— 这就是「线指到字段」：
// 同一个字段进出的几条线起点完全相同，一个字段的多条关系自然聚成一束。
//
// erEdgeSides 定两端从卡片的哪一侧出线：+1 = 右，-1 = 左。
// 单独抽出来是因为「分配通道」和「画线」两处都要用同一个判断，
// 各算一遍迟早会算出两种结果，线就会从一边出、往另一边绕。
function erEdgeSides(a, b) {
  const aMid = a.x + a.w / 2, bMid = b.x + b.w / 2;
  const stacked = a.x < b.x + b.w && b.x < a.x + a.w;
  if (stacked) return [1, 1];
  if (aMid < bMid) return [1, -1];
  return [-1, 1];
}

// 出线侧按两张卡片的相对位置定：左右分开就对着出，上下排列都从右侧走通道。
//
// lane 是同侧通道里的序号：一列卡片右侧往往同时有好几条线，全挤在同一个
// x 上会合成一根粗线，看不出哪条接哪行。每条错开 laneGap 像素，
// 平行下去就和盘线的走法一样，一眼能数清有几条。
//
// avoid 是「除两端之外的所有卡片」：绕行只躲别人，不躲自己 —— 躲自己的话
// 出线段（就贴在卡片边上）会被判定成挡路，通道永远选不出来。
function erEdgeGeom(a, b, ay, by, lane, avoid) {
  const [aSide, bSide] = erEdgeSides(a, b);
  const solid = avoid || [];

  const ax = aSide > 0 ? a.x + a.w : a.x;
  const bx = bSide > 0 ? b.x + b.w : b.x;
  const off = ER.stub + (lane || 0) * ER.laneGap;
  const p0 = { x: ax, y: ay };
  const p1 = { x: ax + aSide * off, y: ay };
  const p2 = { x: bx + bSide * ER.stub, y: by };
  const p3 = { x: bx, y: by };

  // 中间那段竖线该走哪一列：两侧对接时走两卡之间的缝，否则绕到外侧。
  const twoSidedOk = aSide > 0 ? p2.x > p1.x : p2.x < p1.x;
  let pts;
  if (aSide === bSide || !twoSidedOk) {
    // 同侧出（上下排列），或者两卡贴得太近、中间没有缝：绕到最外侧那条通道。
    const mx = aSide > 0
      ? Math.max(p1.x, p2.x, a.x + a.w)
      : Math.min(p1.x, p2.x, a.x);
    pts = [p0, p1, { x: mx, y: ay }, { x: mx, y: by }, { x: p2.x, y: by }, p3];
  } else {
    // 两侧对接：竖线走缝里的通道，两条横线各自挑一个不压卡片的高度。
    //
    // 竖线该落哪一列：**优先贴着出线那端的卡片**（p1.x，里面已经含 lane 偏移），
    // 不要取「两端的中点」。取中点的话，同一个缝里的几条线各算各的中点，
    // 最后会挤在同一两个 x 上（实测出现过两条线完全重合）—— 看着就是一束。
    // 贴着出线端走，每条线各自在自己的通道上竖下去，间距正好是 laneGap。
    const lo = Math.min(p1.x, p2.x), hi = Math.max(p1.x, p2.x);
    let mx = erFreeRunX(solid, ay, by, p1.x, lo, hi);
    let ya = erFreeRunY(solid, p1.x, mx, ay);
    let yb = erFreeRunY(solid, mx, p2.x, by);
    // 绕行之后竖线变长，可能又压上别的卡片，按新的两端再校一轮。
    mx = erFreeRunX(solid, ya, yb, mx, lo, hi);
    ya = erFreeRunY(solid, p1.x, mx, ay);
    yb = erFreeRunY(solid, mx, p2.x, by);

    // 绕得太远就别绕了：跨过整张图的长横线比「从卡片背后穿过去」更难看，
    // 也更容易看错。220px 大致是「两张卡片高」。
    const wild = Math.abs(ya - ay) > 220 || Math.abs(yb - by) > 220;
    if (wild || (ya === ay && yb === by)) {
      pts = [p0, p1, { x: mx, y: ay }, { x: mx, y: by }, { x: p2.x, y: by }, p3];
    } else {
      pts = [p0, p1, { x: p1.x, y: ya }, { x: mx, y: ya },
             { x: mx, y: yb }, { x: p2.x, y: yb }, p3];
    }
  }

  return {
    d: erPolyPath(pts, ER.corner),
    // 折线点也带出去：飞线要按方向重拼一条路径（反着画才是从主键流向外部）。
    pts,
    a: { x: ax, y: ay, dir: aSide > 0 ? 'right' : 'left' },
    b: { x: bx, y: by, dir: bSide > 0 ? 'right' : 'left' },
  };
}

// erMark 画端点基数符号：一道短横 = 一，三条发散的线 = 多。
//
// 线从卡片侧面出，所以「一」要垂直于线；鸦爪的根在线上、脚落在卡片边缘，
// 看着像爪子扒住这一行。反过来画（脚在外、根贴卡片）会变成一个悬空的「人」字。
//
// 画在卡片外面 3px：连线层在卡片下面，画进卡片里会被盖掉（实测过）。
// erMarkGeom 只算端点符号长什么样，不碰 DOM —— 拖动时每帧都要重算，
// 节点由调用方复用（见 erDrawEdges 里的 take）。
function erMarkGeom(x, y, dir, kind) {
  const n = { left: [-1, 0], right: [1, 0], up: [0, -1], down: [0, 1] }[dir] || [-1, 0];
  const px = x + n[0] * 3, py = y + n[1] * 3;
  const t = { x: -n[1], y: n[0] };    // 线的法向

  if (kind === 'one') {
    return {
      cls: 'er-tick',
      d: `M ${px - t.x * 5.5} ${py - t.y * 5.5} L ${px + t.x * 5.5} ${py + t.y * 5.5}`,
    };
  }
  const root = { x: px + n[0] * 10, y: py + n[1] * 10 };
  return {
    cls: 'er-crow',
    d: `M ${root.x} ${root.y} L ${px} ${py} `
      + `M ${root.x} ${root.y} L ${px + t.x * 4.5} ${py + t.y * 4.5} `
      + `M ${root.x} ${root.y} L ${px - t.x * 4.5} ${py - t.y * 4.5}`,
  };
}

function erRender() {
  // 表来自**模型**，不是库：库里有没有这张表与这张图无关。
  const tables = erSchema;
  const model = erBuildModel(tables);
  erModel = model;

  erCanvas.innerHTML = '';
  erCloseMenus();
  erCanvas.style.width = model.w + 'px';
  erCanvas.style.height = model.h + 'px';

  const stats = document.getElementById('erStats');
  if (stats) {
    // 未分组不算「组」—— 它是没有归属时的收容所，不是用户划的域。
    // 把它算进去，「1 组」会让人以为已经分过类了。
    const named = model.groups.filter(g => !g.loose).length;
    let s = `${model.tables.length} 张表`;
    if (named) s += ` · ${named} 组`;
    s += ` · ${model.edges.length} 条关系`;
    stats.textContent = s;
    // 收起的表在画布上没有位置，点不到也找不回 —— 入口只能挂在状态栏上。
    if (model.hidden) stats.appendChild(erHiddenChip(model.hidden));
  }

  if (!tables.length) {
    erNote.textContent = '这个模型还没有表。点「+ 表」新建一张，或者用「表」把库里的表复制进来。';
    erNote.classList.remove('hidden');
    document.getElementById('btnErFit').disabled = true;
    erLegend.classList.add('hidden');
    return;
  }
  erLegend.classList.remove('hidden');
  document.getElementById('btnErFit').disabled = false;

  if (!model.tables.length) {
    erNote.textContent = '所有表都收起来了。点状态栏的「已收起」把它们放回图上。';
    erNote.classList.remove('hidden');
  } else if (!model.edges.length) {
    // 没有关系是这张图的常态起点：关系全靠人画，库里有外键也不会自动出现。
    // 不给这句话，用户会以为功能坏了。
    erNote.textContent = '还没有关系。把鼠标移到字段行右侧的小圆点上，按住拖到另一张表的字段上。';
    erNote.classList.remove('hidden');
  } else {
    erNote.classList.add('hidden');
  }

  const frag = document.createDocumentFragment();
  const order = erDrawOrder(model.groups);

  // 组框在最底层：它只是「这块是一组」的视觉容器，不该盖住任何东西。
  for (const g of order) frag.appendChild(erGroupEl(g));

  // 连线层夹在组框和卡片之间：线不能压住卡片（压住会看不清字段名），
  // 但要在组框底色之上（否则浅色皮肤下白线看不见）。
  const svg = erSvg('svg', {
    class: 'er-edges',
    width: model.w,
    height: model.h,
    viewBox: `0 0 ${model.w} ${model.h}`,
  });
  erDrawEdges(svg, model);
  frag.appendChild(svg);

  // 卡片最后放：DOM 顺序就是层级顺序，卡片永远压在线上面。
  for (const g of order) {
    for (const t of g.tables) frag.appendChild(erCardEl(t, g));
  }

  // 例外：**刚才动过的空组**压到最上层。
  // 空组没有卡片可依附，框就是它全部的存在感；被别的组的卡片盖住之后只剩
  // 一个框边，标题条都点不到（拖整组只认标题条）。有成员的组不能这么干 ——
  // 它是卡片的背景，压上去会把字段名盖掉。
  const top = order.find(g => !g.tables.length && erGroupKey(g) === erHotGroup);
  if (top && top._box) frag.appendChild(top._box);

  erCanvas.appendChild(frag);
}

// erIsPKCol 判断这条边的一端是不是落在主键上。
function erIsPKCol(t, colName) {
  const want = String(colName || '').toLowerCase();
  for (const c of (t && t.columns) || []) {
    if (String(c.name).toLowerCase() === want) return !!c.primaryKey;
  }
  return false;
}

// erFlowDir 决定飞线往哪边流：1 = from→to，-1 = to→from，0 = 没有方向。
//
// 规则只有一条「从主键流向外键」：一端是主键、另一端不是，就朝不是的那一端流。
// 两端都是主键（一对一自连接之类）或都不是，就没有方向 —— 那就不画飞线，
// 只保留原来的高亮。
function erFlowDir(e) {
  const fpk = erIsPKCol(e.from, e.fromCol);
  const tpk = erIsPKCol(e.to, e.toCol);
  if (fpk === tpk) return 0;
  return fpk ? 1 : -1;
}

// erAssignLanes 给每条线分一个「通道号」：同一列、同一侧的线按顺序错开。
// 不这么做的话，一列卡片右侧的三条线会完全重合，看着像一根粗线 —— 那这张图就没法读了。
//
// 布局阶段量组框也要用它：量的时候用的是另一套通道号，量出来的就是另一条线。
function erAssignLanes(edges) {
  // 先按「从哪张卡片的哪一侧出线」分组，再在组内排序。
  //
  // 排序很关键：lane 0 离卡片最近，lane n 最外。按边出现的顺序分配时，
  // 一条几乎水平的直连也可能被推到最外圈，绕着别的线拐两个弯；反过来让
  // **越直的线走越靠里**，内圈是顺畅的直线，外圈才是需要绕的，一眼能看出
  // 谁连谁（不这么排，几条竖段会挤成一束，读者只能顺着线一根根找）。
  const groups = new Map();
  for (const e of edges) {
    const a = e.from._er, b = e.to._er;
    if (!a || !b) continue;
    const [side] = erEdgeSides(a, b);
    const key = (side > 0 ? 'R' : 'L') + Math.round(side > 0 ? a.x + a.w : a.x);
    const ay = erColY(a, e.from, e.fromCol);
    const by = erColY(b, e.to, e.toCol);
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key).push({ e, dy: Math.abs(ay - by) });
  }
  for (const list of groups.values()) {
    list.sort((p, q) => p.dy - q.dy);
    for (let i = 0; i < list.length; i++) list[i].e.lane = i;
  }
}

function erDrawEdges(svg, model, reuse) {
  erAssignLanes(model.edges);

  // take 取一个可以复用的节点：几何每帧都在变，但**节点本身不该重建**。
  // 拖动时每帧新建几百个 <path> 是主要开销，而改一个 d 属性几乎免费。
  //
  // reuse 里的东西被「认领」就从 map 里删掉；调用结束后还留在里面的，
  // 就是这一帧不再需要的东西（边被删了、飞线没方向了），由调用方统一删。
  // class 变了（1:1 的「一横」变成 1:N 的「鸦爪」）也不复用 —— 宁可新建一个。
  const take = (key, cls, d) => {
    const n = reuse && reuse.get(key);
    if (n && n.getAttribute('class') === cls) {
      reuse.delete(key);
      if (n.getAttribute('d') !== d) n.setAttribute('d', d);
      return { n, fresh: false };
    }
    const el = erSvg('path', { class: cls, d });
    el.dataset.k = key;          // 下次重绘靠它认领这一块
    return { n: el, fresh: true };
  };

  const rects = model.tables.map(t => t._er).filter(Boolean);
  let flowSeq = 0;   // 飞线的相位序号，见下面 animationDelay

  for (const e of model.edges) {
    const a = e.from._er, b = e.to._er;
    if (!a || !b) continue;
    const ay = erColY(a, e.from, e.fromCol);
    const by = erColY(b, e.to, e.toCol);
    // 绕行对象是「除两端之外的所有卡片」：两端自己的卡片不算挡路，
    // 否则贴着边出线的那一段永远被判成撞上了。
    const avoid = rects.filter(r => r !== a && r !== b);
    const g = erEdgeGeom(a, b, ay, by, e.lane, avoid);
    if (!g.d) continue;

    const pe = take(e.id + ':edge', 'er-edge', g.d);
    const path = pe.n;
    if (pe.fresh) {
      // 字段级标识（表名.列名）给悬停高亮用：卡片级的只能点亮「这张表参与
      // 的线」，落到某一列才知道「到底哪几条接着这一列」。
      path.dataset.edge = e.id;
      path.dataset.from = e.from.name + '.' + e.fromCol;
      path.dataset.to = e.to.name + '.' + e.toCol;
      path.dataset.ft = e.from.name;
      path.dataset.tt = e.to.name;
      svg.appendChild(path);
    }

    // 热区：连线本身 pointer-events:none，点不中。单独铺一条宽的透明路径
    // 接点击 —— 基数得能改，不能只靠「双击没人找得到的地方」。
    const he = take(e.id + ':hit', 'er-hit', g.d);
    const hit = he.n;
    if (he.fresh) {
      hit.dataset.edge = e.id;
      svg.appendChild(hit);
    }

    // 飞线：鼠标压在线上时，从**主键那一端**流向另一端。
    // 路径点按方向重排 —— dashoffset 往负走就是沿路径正向流，所以方向对了
    // 只需要把折线反过来画。两端都不是主键（或都是主键）就没有方向，不画。
    const dir = erFlowDir(e);
    if (dir) {
      const fe = take(e.id + ':flow', 'er-flow',
        erPolyPath(dir > 0 ? g.pts : g.pts.slice().reverse(), ER.corner));
      const flow = fe.n;
      const dirName = dir > 0 ? 'from' : 'to';
      // 方向是**数据**，复用的节点也得跟着改：主键列一改，箭头方向就反了
      if (flow.dataset.dir !== dirName) flow.dataset.dir = dirName;
      if (fe.fresh) {
        flow.dataset.edge = e.id;
        // 错开相位：一张卡片几条线同时点亮时，全都从 0 开始就成了「一起闪」，
        // 错开之后看着像几股数据各走各的。负延迟 = 直接从动画中段起步。
        flow.style.animationDelay = (-(flowSeq++ % 9) * 0.13).toFixed(2) + 's';
        // 必须紧跟在热区后面：悬停在线上是靠 `.er-hit:hover + .er-flow`
        // 这条相邻选择器点亮的，插到别处就不亮了。
        svg.insertBefore(flow, hit.nextSibling);
      }
    }

    // 基数按 From → To 标，不按屏幕左右：一条「1:N」翻个面还是「1:N」，
    // 可它两端谁是一、谁是多是固定的，符号得跟着端点走。
    //
    // 起点符号跟着通道错开：同一个字段拉出两条线时（员工既关联部门又关联
    // 上级），两个符号叠在卡片边缘上会糊成一个看不懂的记号。
    const laneOff = (e.lane || 0) * ER.laneGap;
    const aSign = g.a.dir === 'right' ? 1 : -1;
    const marks = [
      ['a', erMarkGeom(g.a.x + aSign * laneOff, g.a.y, g.a.dir,
        e.card === 'NM' ? 'many' : 'one')],
      ['b', erMarkGeom(g.b.x, g.b.y, g.b.dir, e.card === '11' ? 'one' : 'many')],
    ];
    for (const [k, mk] of marks) {
      const me = take(e.id + ':m' + k, mk.cls, mk.d);
      if (me.fresh) {
        me.n.dataset.edge = e.id;
        svg.appendChild(me.n);
      }
    }
  }

  // 监听只挂一次：拖动时复用的是同一个 svg，重复挂会一次点击开好几个菜单。
  if (!svg.dataset.wired) {
    svg.dataset.wired = '1';
    svg.addEventListener('pointerdown', ev => {
      // 点在线上时不要开始平移画布。erStage 的 pointerdown 会 setPointerCapture，
      // 一旦捕获，后续的 click 目标就变成 stage，连线菜单永远打不开 —— 表现成
      // 「点线没反应」，而且因为捕获了指针，连拖动都变得诡异。
      if (ev.target.closest && ev.target.closest('.er-hit')) ev.stopPropagation();
    });
    svg.addEventListener('click', ev => {
      const hit = ev.target.closest && ev.target.closest('.er-hit');
      if (!hit) return;
      erOpenEdgeMenu(hit.dataset.edge, ev);
    });
  }
}

function erGroupEl(g) {
  // `loose` 这个类名是**语义标记**，不是样式（CSS 里没有它）：右键菜单要据此
  // 判断「这是未分组，没有组操作」，以前只有 JS 对象里那个 loose 字段，DOM 上
  // 没留痕，于是右键未分组也弹出「重命名 / 换个颜色 / 删除分组」——
  // 而这三条对未分组都提前 return，表现成「菜单点了没反应」。
  const box = el('div', 'er-group ' + erToneCls(g.tone) + (g.loose ? ' loose' : ''));
  box.style.left = g.box.x + 'px';
  box.style.top = g.box.y + 'px';
  box.style.width = g.box.w + 'px';
  box.style.height = g.box.h + 'px';

  const label = el('div', 'er-group-label');
  // 默认分组（未分组）也能改色改名 —— 它只是「没归组的表待的地方」，
  // 不代表不能用来看图。以前它没有色点和 ⋯，用户想改都点不到。
  const dot = el('span', 'er-group-dot');
  dot.title = '点击选颜色';
  dot.setAttribute('role', 'button');
  // 色点是「点一下就完事」的按钮，不参与整组拖动：一旦让组框拿到指针捕获，
  // 这一下就成了拖动的开始，改色反而要看运气。
  dot.addEventListener('pointerdown', ev => ev.stopPropagation());
  dot.addEventListener('click', ev => {
    ev.stopPropagation();
    erOpenGroupColor(g, dot);
  });
  label.appendChild(dot);

  const nameEl = el('span', 'er-group-name', erGroupTitle(g));
  nameEl.title = '拖动移动整组，双击改名';
  nameEl.addEventListener('dblclick', ev => {
    ev.stopPropagation();
    erRenameGroup(g, nameEl);
  });
  label.appendChild(nameEl);

  const more = el('button', 'er-group-more', '⋯');
  more.type = 'button';
  more.title = '分组操作';
  more.addEventListener('pointerdown', ev => ev.stopPropagation());
  more.addEventListener('click', ev => {
    ev.stopPropagation();
    erOpenGroupMenu(g, more);
  });
  label.appendChild(more);

  box.appendChild(label);
  if (g.empty) {
    box.appendChild(el('div', 'er-group-empty', '还没有表'));
  }

  g._box = box;
  g._nameEl = nameEl;

  // 整组拖动：**只有标题条**是抓手，按住它把这组连同成员卡片一起挪走。
  //
  // 组框不能是 pointer-events:none —— 那样组里的空白会把 pointerdown 漏给
  // erStage，走的是平移画布，表现成「拖一个分组，其他分组一起动」。
  // 也不能整块都能拖 —— 拖空白拖出整组位移同样不是人想要的。
  // 所以：标题条 → 拖整组；组里别的地方 → 吃掉左键，什么都不做。
  box.addEventListener('pointerdown', ev => {
    if (ev.button !== 0) return;      // 中键留给画布平移
    if (ev.target.closest('.er-card, .er-group-input, .er-group-more')) return;
    if (!ev.target.closest('.er-group-label')) {
      ev.stopPropagation();           // 组里的空白：别漏到画布上去平移
      return;
    }
    erStartGroupDrag(g, box, ev);
  });
  return box;
}

// erStartGroupDrag 记下这一组每张卡片的起点，拖动时整体平移。
//
// 空组也能拖：它没有卡片可挪，挪的是框自己 —— 位置写回组的记录（`erGroupRec`），
// 否则框没有任何可依附的东西，松手一渲染就弹回自动布局，表现成「拖不动」。
// 未分组没有记录，但它总有卡片（没卡片就不显示），走的是卡片那条路。
function erStartGroupDrag(g, box, ev) {
  if (!g.box) return;
  ev.stopPropagation();          // 别让画布跟着平移
  erCloseMenus();
  erGroupDrag = {
    g, box, id: ev.pointerId,
    sx: ev.clientX, sy: ev.clientY,
    cards: g.tables.filter(t => t._er && t._el).map(t => ({ t, x: t._er.x, y: t._er.y })),
    bx: g.box.x, by: g.box.y,
    moved: false,
  };
  erStage.classList.add('er-group-dragging');
}

function erGroupDragMove(ev) {
  const d = erGroupDrag;
  if (!d || d.id !== ev.pointerId) return;
  // 没有指针捕获，鼠标在窗口外松开时收不到 pointerup —— 这一下就别再跟手了，
  // 否则「松手之后鼠标还在拖着组跑」。
  if (!(ev.buttons & 1)) { erEndGroupDrag(ev); return; }
  const sdx = ev.clientX - d.sx, sdy = ev.clientY - d.sy;
  if (!d.moved) {
    // 和拖卡片同一个 4px 阈值：按住标题只为点一下色点 / 打开菜单时，
    // 手抖不该把整组挪走。
    if (Math.abs(sdx) < 4 && Math.abs(sdy) < 4) return;
    d.moved = true;
    d.box.classList.add('dragging');
    erCanvas.classList.add('er-dragging');
  }
  // 画布是 transform: scale 出来的，屏幕位移要折回模型坐标
  const dx = sdx / erView.zoom, dy = sdy / erView.zoom;
  for (const c of d.cards) {
    c.t._er.x = c.x + dx;
    c.t._er.y = c.y + dy;
    c.t._el.style.left = c.t._er.x + 'px';
    c.t._el.style.top = c.t._er.y + 'px';
  }
  d.g.box.x = d.bx + dx;
  d.g.box.y = d.by + dy;
  d.box.style.left = d.g.box.x + 'px';
  d.box.style.top = d.g.box.y + 'px';
  erQueueEdgeRedraw();       // 整组一起挪，组里每张表的线都得跟着
  ev.preventDefault();
}

function erEndGroupDrag(ev) {
  const d = erGroupDrag;
  erGroupDrag = null;
  if (!d) return;
  erStage.classList.remove('er-group-dragging');
  d.box.classList.remove('dragging');
  erCanvas.classList.remove('er-dragging');
  if (!d.moved) return;
  // 组框的位置写回组记录：空组靠它落位；有成员的组以卡片为准，这条只是
  // 「组清空之后回到最后待过的地方」的备忘。
  const rec = erGroupRec(d.g);
  if (rec) {
    rec.x = Math.round(d.g.box.x);
    rec.y = Math.round(d.g.box.y);
  }
  erHotGroup = erGroupKey(d.g);
  if (d.cards.length) erSnapshotCards();   // 存全量坐标：组内卡片一起动了
  erRender();
  erSave();
}

function erCardEl(t, g) {
  const r = t._er;
  // 色号：只认这张表自己挑的颜色，没挑过就是皮肤默认色。
  //
  // 以前没挑过就跟随所在分组 —— 于是「给组换个颜色」会把组里每张表一起染了，
  // 那不是用户要的：分组色是**框**的颜色，表是自己的颜色。
  const own = erCardRec(t).color;
  const card = el('div', 'er-card ' + erToneCls(own));
  card.style.left = r.x + 'px';
  card.style.top = r.y + 'px';
  card.style.width = r.w + 'px';
  card.style.height = r.h + 'px';
  card.dataset.table = t.name;
  t._el = card;   // 整组拖动时按这张卡片的 DOM 一起挪（重绘后重建）
  if (t.name === erSelTable) card.classList.add('sel');
  card.setAttribute('role', 'button');
  card.tabIndex = 0;
  card.title = `${t.name} · ${t.columns.length} 列`
    + (t.comment ? `\n${t.comment}` : '')
    + '\n单击选中，双击看表结构；拖动可以摆位置';

  const head = el('div', 'er-card-head');
  head.appendChild(el('span', 'er-card-name', t.name));
  head.appendChild(el('span', 'er-card-rows', String(t.rows)));

  const more = el('button', 'er-card-more', '⋯');
  more.type = 'button';
  more.title = '颜色与分组';
  more.addEventListener('pointerdown', ev => ev.stopPropagation());
  more.addEventListener('click', ev => {
    ev.stopPropagation();
    erOpenCardMenu(t, card);
  });
  head.appendChild(more);
  card.appendChild(head);

  const cols = el('div', 'er-card-cols');
  // 画哪几列由「显示详略」决定（见 erColVisible）：只表名 → 一列都不画；
  // 只表名 + 外键 → 只画连着线的那些列。行序必须和 erColY 算的一致。
  const visible = erColVisible(t);
  for (const c of visible) {
    const row = el('div', 'er-col');
    row.dataset.col = c.name;

    const mark = el('span', 'er-mark' + (c.primaryKey ? ' pk' : ''));
    mark.title = c.primaryKey ? '主键' : '';
    row.appendChild(mark);
    row.appendChild(el('span', 'er-col-name', c.name));
    row.appendChild(el('span', 'er-col-type', erTypeLabel(c.type)));

    // 连接点：从这一行长出一条关系。默认很淡，鼠标到行上才亮 ——
    // 一直显示会把每张卡片变成一排小按钮，看着像表单。
    const dot = el('span', 'er-col-dot');
    dot.title = '拖到另一张表的字段上，画一条关系';
    row.appendChild(dot);

    row.title = `${c.name} ${erTypeLabel(c.type)}${c.notNull ? ' NOT NULL' : ''}`
      + (c.primaryKey ? ' · 主键' : '');
    row.addEventListener('pointerenter', () => erHighlight(t.name, c.name, true));
    row.addEventListener('pointerleave', () => erHighlight(t.name, c.name, false));
    row.addEventListener('pointerdown', ev => {
      if (ev.button !== 0) return;
      if (!ev.target.closest('.er-col-dot')) return;
      ev.stopPropagation();
      ev.preventDefault();
      erStartLinkDrag(t, c.name, ev);
    });
    cols.appendChild(row);
  }
  if (visible.length && t.columns.length > visible.length) {
    cols.appendChild(el('div', 'er-col er-more', `还有 ${t.columns.length - visible.length} 列`));
  }
  // 「只显示表名」时不要那个空盒子：它有上下 padding，会撑出一条空行
  if (visible.length) card.appendChild(cols);

  // 悬停高亮：把「这张表参与的连线」和「另一端的卡片」一起点亮。
  // 表一多，光靠颜色找一条线比找一根针还难。
  card.addEventListener('mouseenter', () => erHighlight(t.name, '', true));
  card.addEventListener('mouseleave', () => erHighlight(t.name, '', false));

  // 拖动摆位 + 单击打开表共用一个 pointer 序列。
  //
  // 为什么不用 click 开表：拖动结束时浏览器照样会补一个 click，两个行为
  // 抢同一个事件只能靠「刚才拖过没有」这种标记来区分，很容易漏复位 —
  // 表现成「拖完一张表，下一次点别的表没反应」。在 pointerup 里按位移
  // 直接分流最干净。
  card.addEventListener('pointerdown', ev => {
    if (ev.button !== 0) return;
    ev.stopPropagation();          // 别让画布开始平移
    erDrag = {
      t, card, id: ev.pointerId,
      sx: ev.clientX, sy: ev.clientY,
      ox: r.x, oy: r.y,
      moved: false,
    };
    card.setPointerCapture(ev.pointerId);
  });
  card.addEventListener('pointermove', ev => {
    if (!erDrag || erDrag.id !== ev.pointerId) return;
    const dx = ev.clientX - erDrag.sx;
    const dy = ev.clientY - erDrag.sy;
    if (!erDrag.moved) {
      // 4px 阈值：按住不动时的细微抖动不该把「点一下」变成「拖了一下」。
      if (Math.abs(dx) < 4 && Math.abs(dy) < 4) return;
      erDrag.moved = true;
      card.classList.add('dragging');
      erCanvas.classList.add('er-dragging');
    }
    // 位移要除以缩放：画布是 transform: scale 出来的，屏幕上的 100px
    // 在模型坐标里不是 100px。
    erDrag.t._er.x = erDrag.ox + dx / erView.zoom;
    erDrag.t._er.y = erDrag.oy + dy / erView.zoom;
    card.style.left = erDrag.t._er.x + 'px';
    card.style.top = erDrag.t._er.y + 'px';
    erSyncBoxStyles();
    erQueueEdgeRedraw();     // 连线跟着这一张走（见 erRedrawEdges 的注释）
    ev.preventDefault();
  });
  card.addEventListener('pointerup', ev => {
    if (!erDrag || erDrag.id !== ev.pointerId) return;
    const moved = erDrag.moved;
    erEndDrag(ev);
    // 单击只选中。以前这一下会关掉模型图、把 SQL 换成这张表 —— 图是用来
    // 读结构的，看一眼就进编辑太容易误触，正在写的东西也跟着没了。
    if (!moved) erSelectCard(t);
  });
  // 双击卡片 = 看这张表的结构。以前是「进编辑器」—— 但模型图里主要在想结构，
  // 双击一张表却跳去写 SQL，还得再切回来；要看数据走卡片菜单里的那一项。
  //
  // 「双击的是哪一列」只能在**卡片这一层**判断，字段行自己挂 dblclick 收不到：
  // pointerdown 里调了 setPointerCapture，后续的 click / dblclick 都会被重定向到
  // 这张卡片上（实测 ev.target 永远是 card）。所以这里按坐标问一次 DOM。
  card.addEventListener('dblclick', ev => {
    ev.stopPropagation();
    const under = document.elementFromPoint(ev.clientX, ev.clientY);
    const row = under && under.closest ? under.closest('.er-col[data-col]') : null;
    const col = row && card.contains(row) ? row.dataset.col : '';
    openModelDesigner(t.id, col);
  });
  card.addEventListener('pointercancel', ev => {
    if (erDrag && erDrag.id === ev.pointerId) erEndDrag(ev);
  });
  card.addEventListener('keydown', ev => {
    if (ev.key === 'Enter' || ev.key === ' ') {
      ev.preventDefault();
      openModelDesigner(t.id);   // 和双击同一个动作
    }
  });
  return card;
}

// erSelectCard 只标记「点中了哪张卡片」，不切面板、不动 SQL。
//
// 为什么要有这一步：单击总得有点反馈，否则用户点一下以为卡了。但它不能是
// 「打开这张表」—— 那会把正在看/正在写的东西换掉。
function erSelectCard(t) {
  erSelTable = t.name;
  for (const el of erCanvas.querySelectorAll('.er-card.sel')) {
    if (el !== t._el) el.classList.remove('sel');
  }
  if (t._el) t._el.classList.add('sel');
}

function erClearSel() {
  erSelTable = '';
  for (const el of erCanvas.querySelectorAll('.er-card.sel')) el.classList.remove('sel');
}

// erOpenTable 从模型图进编辑这张表：双击卡片、卡片菜单、键盘 Enter 都走这里。
function erOpenTable(t) {
  erClearSel();
  toggleER(false);
  openTable(t.name);
}

// erEndDrag 收尾：松手时才落盘 + 重绘。
//
// 拖动过程中只改卡片的 left/top 和组框的尺寸，连线保持上一帧的样子
// （由 .er-dragging 淡掉）—— 每帧重建整张图会让 pointer capture 丢掉，
// 手一快就变成「拖到一半卡片卡住」。
function erEndDrag(ev) {
  const dr = erDrag;
  erDrag = null;
  if (!dr) return;
  if (dr.card.hasPointerCapture && dr.card.hasPointerCapture(ev.pointerId)) {
    dr.card.releasePointerCapture(ev.pointerId);
  }
  dr.card.classList.remove('dragging');
  erCanvas.classList.remove('er-dragging');
  if (!dr.moved) return;
  for (const g of erModel.groups) {
    if (g.tables.includes(dr.t)) { erHotGroup = erGroupKey(g); break; }
  }
  erSnapshotCards();
  erRender();
  erSave();
}

// erSnapshotCards 把**所有**卡片的位置存下来，不是只存被拖的那一张。
//
// 布局是相对的：拖走一张，旁边那张的位置才有意义。只记被拖的那张，
// 剩下的下次打开会按自动布局重排，相当于「拖了个寂寞」。
function erSnapshotCards() {
  for (const g of erModel.groups) {
    for (const t of g.tables) {
      if (!t.id) continue;
      const rec = erCardRec(t);
      rec.x = Math.round(t._er.x);
      rec.y = Math.round(t._er.y);
    }
  }
}

// erSyncBoxStyles 在拖动过程中把组框收缩到成员卡片的包围盒。
// 只改 style，不动 DOM 结构。
// erRedrawEdges 只重画**连线层**，卡片一个都不碰。
//
// 拖卡片时连线必须跟手。整张 erRender 做不到：它会把卡片 DOM 全部重建，
// 拖到一半拖拽的那个节点就没了，手势直接断。
//
// 也不整块换掉 <svg>：那样每帧都要新建几百个 path，拖动会发涩。这里复用
// 同一个 svg 和里面的节点，只改 d 属性（见 erDrawEdges 的 take）——
// 顺带的好处是节点的状态不会丢：悬停高亮、飞线相位、动画进度都还在。
function erRedrawEdges() {
  if (!erModel || !erOpen) return;
  const w = erModel.w, h = erModel.h;
  let svg = erCanvas.querySelector('svg.er-edges');
  if (!svg) {
    svg = erSvg('svg', { class: 'er-edges', width: w, height: h, viewBox: `0 0 ${w} ${h}` });
    erCanvas.appendChild(svg);
    erDrawEdges(svg, erModel);
    return;
  }
  if (+svg.getAttribute('width') !== w || +svg.getAttribute('height') !== h) {
    svg.setAttribute('width', w);
    svg.setAttribute('height', h);
    svg.setAttribute('viewBox', `0 0 ${w} ${h}`);
  }
  const reuse = new Map();
  for (const el of Array.from(svg.children)) {
    if (el.dataset && el.dataset.k) reuse.set(el.dataset.k, el);
  }
  erDrawEdges(svg, erModel, reuse);
  // 没被认领的：这条边没了、或者飞线不再有方向。留着就是一条画不动的幽灵。
  for (const el of reuse.values()) el.remove();
}

// 按帧合并：一次拖动会来几十个 pointermove，一帧画一次就够，画多了只是白烧 CPU。
let erEdgeRaf = 0;
function erQueueEdgeRedraw() {
  if (erEdgeRaf) return;
  erEdgeRaf = requestAnimationFrame(() => {
    erEdgeRaf = 0;
    erRedrawEdges();
  });
}

function erSyncBoxStyles() {
  if (!erModel) return;
  erRelayoutBoxes(erModel.groups);
  for (const g of erModel.groups) {
    const box = g._box;
    if (!box) continue;
    box.style.left = g.box.x + 'px';
    box.style.top = g.box.y + 'px';
    box.style.width = g.box.w + 'px';
    box.style.height = g.box.h + 'px';
  }
}

/* ---- 字段到字段拉关系 ---- */

// 拖拽建关系。为什么不做成「点字段 → 点另一个字段」：两步点击中间没有任何
// 反馈，用户不知道自己在建什么；拖着一条线走，松手前就能看出会连到哪里。
function erStartLinkDrag(t, colName, ev) {
  const anchor = erLinkAnchor(t.name, colName);
  if (!anchor) return;
  erCloseMenus();

  const layer = erSvg('svg', { class: 'er-link-layer' });
  erStage.appendChild(layer);
  const ghost = erSvg('path', { class: 'er-link-ghost', d: '' });
  layer.appendChild(ghost);

  erLinkDrag = { t, colName, id: ev.pointerId, anchor, layer, ghost, target: null, hitRow: null };
  erStage.classList.add('er-linking');
  erLinkDragMove(ev);
}

function erLinkAnchor(tableName, colName) {
  const card = erCanvas.querySelector(`.er-card[data-table="${CSS.escape(tableName)}"]`);
  const row = card && card.querySelector(`.er-col[data-col="${CSS.escape(colName)}"]`);
  if (!row) return null;
  const r = row.getBoundingClientRect();
  const sr = erStage.getBoundingClientRect();
  return { x: r.right - sr.left, y: r.top - sr.top + r.height / 2 };
}

function erLinkDragMove(ev) {
  const d = erLinkDrag;
  if (!d || d.id !== ev.pointerId) return;
  const sr = erStage.getBoundingClientRect();
  const gx = ev.clientX - sr.left;
  const gy = ev.clientY - sr.top;

  // 落点用「鼠标底下是谁」判断，而不是自己算坐标：画布可能被缩放，
  // DOM 命中测试得到的答案永远和用户眼睛看到的一致。
  //
  // 但只认「正好压在字段行上」太苛刻：行只有 20px 高，缩小之后更难瞄。
  // 所以**整张卡片都算落点**，没压到行就取纵向最近的那一行 —— 由行高亮
  // 告诉用户会连到哪一列，标记仍然是精确的，只是不用瞄准。
  const under = document.elementFromPoint(ev.clientX, ev.clientY);
  const el = under && under.closest ? under : null;
  const card = el ? el.closest('.er-card') : null;
  let row = el && el.closest('.er-col');
  if (!row && card && card.dataset.table !== d.t.name) {
    row = erNearestColRow(card, ev.clientY);
  }
  let hit = null;
  if (row && card && row.dataset.col && card.dataset.table !== d.t.name) {
    const tt = erTableByName(card.dataset.table);
    if (tt && erColIndex(tt, row.dataset.col) >= 0) {
      hit = { t: tt, colName: row.dataset.col, row };
    }
  }
  if (d.hitRow && (!hit || d.hitRow !== hit.row)) d.hitRow.classList.remove('link-target');
  d.hitRow = hit ? hit.row : null;
  if (hit) hit.row.classList.add('link-target');
  d.target = hit;

  // 从起点到光标的折线，形状和最终连线一致：松手前就知道它会怎么绕。
  const sx = d.anchor.x, sy = d.anchor.y;
  let pts;
  if (Math.abs(gy - sy) < 12) {
    pts = [{ x: sx, y: sy }, { x: gx, y: gy }];
  } else if (gx >= sx) {
    const mx = sx + ER.stub;
    pts = [{ x: sx, y: sy }, { x: mx, y: sy }, { x: mx, y: gy }, { x: gx, y: gy }];
  } else {
    const mx = sx - ER.stub;
    pts = [{ x: sx, y: sy }, { x: mx, y: sy }, { x: mx, y: gy }, { x: gx, y: gy }];
  }
  d.ghost.setAttribute('d', erPolyPath(pts, ER.corner));
}

// erNearestColRow 鼠标在卡片上、但没正对某一行时，取纵向最近的那一行。
// 只看有 data-col 的行（「还有 N 列」那行不是字段）。
function erNearestColRow(card, y) {
  let best = null, bestD = Infinity;
  for (const row of card.querySelectorAll('.er-col[data-col]')) {
    const r = row.getBoundingClientRect();
    const d = Math.abs((r.top + r.bottom) / 2 - y);
    if (d < bestD) { bestD = d; best = row; }
  }
  return best;
}

function erLinkDragEnd(ev) {
  const d = erLinkDrag;
  if (!d || d.id !== ev.pointerId) return;
  // 松手前再算一次落点：手快的时候最后一个 pointermove 可能还在路上，
  // 用它来判断「松在哪一行上」才不会漏掉最后一格。
  erLinkDragMove(ev);
  erLinkDrag = null;
  erStage.classList.remove('er-linking');
  if (d.layer) d.layer.remove();
  if (d.hitRow) d.hitRow.classList.remove('link-target');

  const hit = d.target;
  if (!hit) return;
  if (hit.t === d.t && hit.colName === d.colName) return;

  // 默认就建 1 : 1，不再弹「四选一」。
  //
  // 以前松手要选基数：多一步、还容易点错（1:N 和 M:N 在业务上不是一回事）。
  // 但绝大多数连线是「这两列有关系」这件事本身，基数多半是回头细看才定。
  // 现在先按最保守的 1 : 1 建出来，要改点一下线 —— 菜单里三个基数都在。
  const made = erAddLink(d.t, d.colName, hit.t, hit.colName, '11');
  if (made) toast('已建 1 : 1 关系 · 点这条线可以改基数');
}

/* ---- 关系的增删改 ---- */

function erLinkCovers(ln, aT, aCol, bT, bCol) {
  const eq = (x, y) => String(x).toLowerCase() === String(y).toLowerCase();
  const fwd = ln.from.table === aT.id && eq(ln.from.columns[0], aCol)
    && ln.to.table === bT.id && eq(ln.to.columns[0], bCol);
  const rev = ln.from.table === bT.id && eq(ln.from.columns[0], bCol)
    && ln.to.table === aT.id && eq(ln.to.columns[0], aCol);
  return fwd || rev;
}

function erAddLink(fromT, fromCol, toT, toCol, card = '11') {
  if (!erDoc) erDoc = erNormalizeDoc(null);
  // 同一对字段只能有一条关系。允许重复的话，图上会出现两条完全重合的线，
  // 点其中一条改基数，另一条还留在原样 —— 用户没法判断哪条才算数。
  if (erDoc.links.some(ln => erLinkCovers(ln, fromT, fromCol, toT, toCol))) {
    toast('这两列之间已经有一条关系了，点那条线可以改基数');
    return false;
  }
  erDoc.links.push({
    id: 'm' + Date.now().toString(36) + Math.random().toString(36).slice(2, 5),
    from: { table: fromT.id, columns: [fromCol] },
    to: { table: toT.id, columns: [toCol] },
    card,
  });
  erRender();
  erSave();
  return true;
}

function erSetCard(edge, card) {
  const ln = erDoc.links.find(x => x.id === edge.link.id);
  if (!ln) return;
  ln.card = card;
  erRender();
  erSave();
}

// erFlipLink 交换两端。「一个订单对应多个明细」和「多个明细属于一个订单」
// 是同一件事，但方向要留得住 —— 将来生成外键时，谁是子表由方向决定。
function erFlipLink(edge) {
  const ln = erDoc.links.find(x => x.id === edge.link.id);
  if (!ln) return;
  const f = ln.from;
  ln.from = ln.to;
  ln.to = f;
  erRender();
  erSave();
}

function erDeleteLink(edge) {
  erDoc.links = erDoc.links.filter(x => x.id !== edge.link.id);
  erRender();
  erSave();
}

/* ---- 哪些表在图上 ---- */

// 表来自库，但上不上这张画布是用户的决定。默认全在 —— 第一次打开就是
// 一张空白画布的话，用户不知道该从哪开始。
function erSetShown(t, on) {
  const rec = erCardRec(t);
  rec.hidden = !on;
  if (on) {
    // 放回来时清掉坐标，按自动布局落位：留着旧坐标会直接压在现在别人身上。
    rec.x = null;
    rec.y = null;
  }
  erRender();
  erSave();
}

const erTablesModal = document.getElementById('erTablesModal');
const erTablesList = document.getElementById('erTablesList');
const erTablesSearch = document.getElementById('erTablesSearch');
const erTablesHint = document.getElementById('erTablesHint');

function erOpenTablePicker() {
  if (!erDoc) erDoc = erNormalizeDoc(null);
  erTablesSearch.value = '';
  erRenderTablePicker();
  erTablesModal.classList.remove('hidden');
  erTablesSearch.focus();
}

function erCloseTablePicker() {
  erTablesModal.classList.add('hidden');
}

function erRenderTablePicker() {
  const tables = erSchema;
  const q = erTablesSearch.value.trim().toLowerCase();
  erTablesList.innerHTML = '';
  let shownN = 0;
  for (const t of tables) {
    const c = erDoc.tables[erTKey(t)];
    const on = !(c && c.hidden);
    if (on) shownN++;
    if (q && t.name.toLowerCase().indexOf(q) < 0) continue;

    const row = el('label', 'er-tables-row');
    const cb = document.createElement('input');
    cb.type = 'checkbox';
    cb.checked = on;
    cb.addEventListener('change', () => {
      erSetShown(t, cb.checked);
      erRenderTablePicker();
    });
    row.appendChild(cb);
    row.appendChild(el('span', 'er-tables-name', t.name));
    row.appendChild(el('span', 'er-tables-meta', `${t.columns.length} 列`));
    // 收起之后跟它有关的关系就不画了 —— 在这里说清楚，别让人以为关系被删了。
    if (!on) {
      const k = erDoc.links.filter(ln =>
        ln.from.table === t.id || ln.to.table === t.id).length;
      if (k) row.appendChild(el('span', 'er-tables-off', `${k} 条关系不显示`));
    }
    erTablesList.appendChild(row);
  }
  // 库里还有、模型里没有的表：点一下就按库结构加进模型。
  // 没有这一段，空白模型就没法长出第一张表 —— 「新建模型」等于死路。
  const inModel = new Set(erSchema.map(t => t.name.toLowerCase()));
  const extra = (schemaCache || []).filter(t => !inModel.has(t.name.toLowerCase()));
  if (extra.length) {
    erTablesList.appendChild(el('div', 'er-tables-sep', '从当前库加进模型'));
    for (const t of extra) {
      if (q && t.name.toLowerCase().indexOf(q) < 0) continue;
      const btn = el('button', 'er-tables-add');
      btn.type = 'button';
      btn.title = '按库里这张表的结构，复制一份进模型';
      btn.appendChild(el('span', 'er-tables-name', t.name));
      btn.appendChild(el('span', 'er-tables-meta', `${t.columns.length} 列`));
      btn.addEventListener('click', () => erAddTableFromDB(t));
      erTablesList.appendChild(btn);
    }
  }
  if (!erTablesList.children.length) {
    erTablesList.appendChild(el('div', 'er-tables-none', q ? '没有匹配的表' : '这个模型还没有表'));
  }
  erTablesHint.textContent = `${shownN} / ${tables.length} 张在模型里`;
}

// erNewModelTable 在模型里新建一张空表：一个 id 主键列，然后直接打开设计器。
//
// 名字先给「新建表N」再让人改 —— 表名可以后改（关系按表 id 引用，不会散），
// 但一进来就是无名表反而让人先愣一下。
function erNewModelTable() {
  if (!erModelDoc) return;
  const used = new Set((erModelDoc.tables || []).map(t => t.name.toLowerCase()));
  let n = 1;
  while (used.has(('新建表' + n).toLowerCase())) n++;
  const id = 't' + Date.now().toString(36) + Math.random().toString(36).slice(2, 5);
  erModelDoc.tables.push({
    id, name: '新建表' + n, comment: '', x: null, y: null, group: '',
    columns: [{ name: 'id', type: 'INTEGER', pk: true, notNull: true }],
  });
  erSchema = erCardsOf(erModelDoc);
  erDoc.tables[id] = { group: '', x: null, y: null, hidden: false };
  erRender();
  erSave();
  openModelDesigner(id);
}

// erCopyName 给复制出来的表挑个名字：原名 + `_copy`，撞了就往 `_copy2`、`_copy3` 走。
//
// 不做成「原名副本」那种中文后缀：模型最终要生成 DDL，表名跟着走成中文标识符
// 会逼着人到处加双引号。`_copy` 一眼能看出是从哪张复制来的，改起来也快。
function erCopyName(base) {
  const used = new Set((erModelDoc.tables || []).map(t => t.name.toLowerCase()));
  let name = base + '_copy';
  let n = 1;
  while (used.has(name.toLowerCase())) {
    n++;
    name = base + '_copy' + n;
  }
  return name;
}

// erFreeSpot 从 (x0, y0) 往下找一块不压别人的地方。
//
// 复制品必须挨着原表才看得出「复制了」；但原表右边往往就是同一组的下一张卡片，
// 直接放会盖上去。所以按 ER.gap 的间距往下试，撞了就再下一格。
function erFreeSpot(x0, y0, w, h) {
  const boxes = erSchema.map(t => t._er).filter(Boolean);
  const hits = (x, y) => boxes.some(b =>
    x < b.x + b.w + ER.gap && b.x < x + w + ER.gap &&
    y < b.y + b.h + ER.gap && b.y < y + h + ER.gap);
  let x = x0, y = y0;
  for (let i = 0; i < 20 && hits(x, y); i++) y += h + ER.gap;
  return { x, y };
}

// erEnsureVisible 把一张卡片滚进视野（不在视野里才动，否则画布会突然跳一下）。
function erEnsureVisible(t) {
  const c = t && t._er;
  if (!c || !erStage) return;
  const vw = erStage.clientWidth, vh = erStage.clientHeight;
  const sx = c.x * erView.zoom + erView.panX;
  const sy = c.y * erView.zoom + erView.panY;
  if (sx >= 0 && sy >= 0 && sx + c.w * erView.zoom <= vw && sy + c.h * erView.zoom <= vh) return;
  erView.panX = vw / 2 - (c.x + c.w / 2) * erView.zoom;
  erView.panY = vh / 2 - (c.y + c.h / 2) * erView.zoom;
  erApplyView();
}

// erCopyTable 复制一张表：结构和**它参与的连线**一起带走。
//
// 模型里的表就是一段 JSON（id / 名字 / 列 / 坐标 / 分组 / 色号），复制等于把这段
// 深拷贝一遍、换个 id 和名字再塞回去 —— 不碰库，也不生成任何 DDL。
//
// 连线跟着复制，否则复制一张挂着 5 条关系的表得手画 5 次。自连接（一端指向自己）
// 复制后**两端都换成新表**，得到新表自己的自连接；只换一端会变成「新表指着原表」，
// 那是另一条关系了。新表挂在同一个分组、同一个色号，但不会复制成隐藏状态。
//
// 不自动打开表设计器：结构已经完整，弹窗只会打断。选中新卡片，位置不够就滚过来，
// 名字不满意双击就能改。
function erCopyTable(t) {
  if (!erModelDoc || !t) return null;
  const src = t._model || (erModelDoc.tables || []).find(x => x.id === t.id);
  if (!src) return null;

  const id = 't' + Date.now().toString(36) + Math.random().toString(36).slice(2, 5);
  const name = erCopyName(src.name);

  // 坐标：原表摆过就贴着它右边放（撞了往下让），没摆过就交给自动布局 ——
  // 给一张没摆过的表写死坐标会把整组的自动布局带偏。
  const rec = erDoc.tables[erTKey(src)] || {};
  let x = null, y = null;
  if (typeof rec.x === 'number' && typeof rec.y === 'number') {
    const box = t._er || { w: ER.cardW, h: 0 };
    const p = erFreeSpot(rec.x + box.w + ER.gap, rec.y, box.w, box.h || 60);
    x = p.x;
    y = p.y;
  }

  erModelDoc.tables.push({
    id,
    name,
    comment: src.comment || '',
    group: src.group || '',
    color: Number.isFinite(src.color) ? src.color : undefined,
    // 位置不写在这里：坐标的唯一真相是 erDoc.tables，保存时 erDocToModel
    // 会把这份的值盖上去。两处都写等于留一个永远对不上的影子。
    // 列逐个展开成新对象：直接 {...src.columns} 还是共享同一批引用，
    // 之后改新表的列会把原表的也改掉。
    columns: (src.columns || []).map(c => ({ ...c })),
  });

  // 连线要写进 erDoc.links，不是 erModelDoc.links：保存时 erDocToModel 是从
  // erDoc 合成整份文件的，另一份只在加载时当过原始副本 —— 推给它等于白推，
  // 界面上多了两条线，存下去的还是原来那些。
  //
  // 先收集再追加：边遍历边 push 同一个数组会一直往后长，永不结束。
  const t0 = Date.now().toString(36);
  const addLinks = [];
  if (!erDoc.links) erDoc.links = [];
  erDoc.links.forEach((ln, i) => {
    const f = String(ln.from.table) === String(src.id);
    const o = String(ln.to.table) === String(src.id);
    if (!f && !o) return;
    addLinks.push({
      id: 'm' + t0 + i.toString(36) + Math.random().toString(36).slice(2, 4),
      from: { table: f ? id : String(ln.from.table), columns: ln.from.columns.slice() },
      to: { table: o ? id : String(ln.to.table), columns: ln.to.columns.slice() },
      card: ln.card,
    });
  });
  for (const ln of addLinks) erDoc.links.push(ln);

  erSchema = erCardsOf(erModelDoc);
  erDoc.tables[id] = {
    group: src.group || '',
    x, y,
    hidden: false,
    color: Number.isFinite(src.color) ? src.color : -1,
  };
  erRender();
  erSave();

  const fresh = erSchema.find(s => s.id === id);
  if (fresh) {
    erSelectCard(fresh);
    erEnsureVisible(fresh);
  }
  toast(`已复制出 ${name}`);
  return fresh;
}

// erNewGroup 新建一个空组，并把视野挪到它身上。
//
// 顶栏的三个按钮（表 / +表 / +分组）撤掉之后，这是画布右键「新建 / 导入 ▸」
// 里的那一条 —— 逻辑只留这一份，菜单和别处都调它。
function erNewGroup() {
  if (!erDoc) erDoc = erNormalizeDoc(null);
  const id = erAddGroup();
  erHotGroup = id;
  erRender();
  // 落在别人框里的（自动布局时包围盒会变），挪到图下面再画一次
  const fresh = erModel.groups.find(x => x.gid === id);
  if (fresh && erPlaceNewGroup(fresh)) erRender();
  // 新组在末尾，画面可能已经滚过去了 —— 直接把它送到视野中间，
  // 否则点完「新建分组」什么都没发生。
  const g = erModel.groups.find(x => x.gid === id);
  if (g) {
    erView.panX = erStage.clientWidth / 2 - (g.box.x + g.box.w / 2) * erView.zoom;
    erView.panY = erStage.clientHeight / 2 - (g.box.y + g.box.h / 2) * erView.zoom;
    erApplyView();
  }
  erSave();
}

// erAutoLayout 只清坐标，分组名、颜色、关系全留着 —— 那些是设计信息，不是布局。
function erAutoLayout() {
  if (!erDoc) return;
  for (const k in erDoc.tables) {
    erDoc.tables[k].x = null;
    erDoc.tables[k].y = null;
  }
  // **空组的落脚点也要清**：空组没有卡片，位置只存在组记录里。不清的话，
  // 它留在拖动后的原地，新布局排过来正好压在它身上 —— 表现为「组和组重叠」。
  for (const g of erDoc.groups) {
    g.x = null;
    g.y = null;
  }
  erHotGroup = '';
  erRender();
  erFit();
  erSave();
}

function erDeleteModelTable(t) {
  if (!erModelDoc || !t) return;
  if (!confirm(`从模型里删除表「${t.name}」？\n\n只删模型里的这张表，库里的不受影响。`)) return;
  erDropModelTable(t.id);
}

// erDropModelTable 是真正动手的那一半（不带确认）：表设计页已经问过一次了。
function erDropModelTable(id) {
  if (!erModelDoc || !id) return;
  erModelDoc.tables = (erModelDoc.tables || []).filter(x => x.id !== id);
  delete erDoc.tables[id];
  erDoc.links = erDoc.links.filter(l => l.from.table !== id && l.to.table !== id);
  erSchema = erCardsOf(erModelDoc);
  erRender();
  erSave();
}

// erAddTableFromDB 按库里这张表的结构，复制一份进模型。
//
// 复制而不是「引用」：模型是独立的设计，之后你在库里改这张表，模型不该跟着变。
// 要同步是两个方向各自的动作（模型 → 库是差异 SQL，库 → 模型以后再说）。
function erAddTableFromDB(src) {
  if (!erModelDoc || !src) return;
  const lower = src.name.toLowerCase();
  if (erModelDoc.tables.some(t => t.name.toLowerCase() === lower)) return;
  const id = 't' + Date.now().toString(36) + Math.random().toString(36).slice(2, 5);
  erModelDoc.tables.push({
    id, name: src.name, comment: src.comment || '',
    columns: (src.columns || []).map(c => ({
      name: c.name, type: c.type, pk: !!c.primaryKey, notNull: !!c.notNull,
      uniq: !!c.unique, def: c.default || '', comment: c.comment || '',
    })),
  });
  erSchema = erCardsOf(erModelDoc);
  erDoc.tables[id] = { group: '', x: null, y: null, hidden: false };
  erRender();
  erSave();
  erRenderTablePicker();
}

// 收起的入口只有状态栏一处：那些表在画布上没有位置，点不到。
function erHiddenChip(n) {
  const b = el('button', 'er-hidden-chip', `已收起 ${n} 张`);
  b.type = 'button';
  b.title = '点开选择要显示哪些表';
  b.addEventListener('click', ev => {
    ev.stopPropagation();
    erOpenTablePicker();
  });
  return b;
}

/* ---- 分组编辑 ---- */

function erGroupOf(t) {
  const c = erDoc.tables[erTKey(t)];
  return c && c.group ? c.group : '';
}

function erMoveToGroup(t, gid) {
  const rec = erCardRec(t);
  // 清掉坐标：留着的话这张表会停在旧位置，把新组的框撑到别处去。
  // 让它按新组的自动布局落位，用户再拖就是他的事。
  rec.group = gid || '';
  rec.x = null;
  rec.y = null;
  erHotGroup = gid || 'loose';
  erRender();
  erSave();
}

function erAddGroup() {
  if (!erDoc) erDoc = erNormalizeDoc(null);
  const id = 'g' + Date.now().toString(36) + Math.random().toString(36).slice(2, 5);
  erDoc.groups.push({ id, name: '', color: -1, x: null, y: null });
  return id;
}

// erPlaceNewGroup 给刚建的空组找个不压人的位置。
//
// 自动布局按行排，算的是「上一组预留的宽度」，可组的实际框是卡片包围盒 ——
// 一旦有人拖过卡片，包围盒会变得比预留大很多，新组就落到别人的框（和卡片）里。
// 空组没有卡片，被盖住之后连标题条都点不到，所以这里兜一次：真压上了就挪到
// 整张图下面（那里一定是空的）。
function erPlaceNewGroup(g) {
  if (!g || !g.box) return false;
  const rects = [];
  for (const gg of erModel.groups) {
    if (gg === g) continue;
    rects.push(gg.box);
    for (const t of gg.tables) if (t._er) rects.push(t._er);
  }
  const hit = rects.some(r => g.box.x < r.x + r.w && r.x < g.box.x + g.box.w
    && g.box.y < r.y + r.h && r.y < g.box.y + g.box.h);
  if (!hit) return false;
  const rec = erGroupRec(g);
  if (!rec) return false;
  let minX = Infinity, bottom = 0;
  for (const r of rects) {
    if (r.x < minX) minX = r.x;
    if (r.y + r.h > bottom) bottom = r.y + r.h;
  }
  rec.x = Math.round(minX === Infinity ? g.box.x : minX);
  rec.y = Math.round(bottom + 40);
  return true;
}

function erDeleteGroup(g) {
  erDoc.groups = erDoc.groups.filter(x => x.id !== g.gid);
  for (const k in erDoc.tables) {
    if (erDoc.tables[k].group === g.gid) erDoc.tables[k].group = '';
  }
  if (erHotGroup === g.gid) erHotGroup = '';
  erRender();
  erSave();
}

// 色板：16 个马卡龙色块，点一下就定，不再「点一下换下一个」。
//
// 循环切换的问题：想要的颜色在第 11 个，就得连点 11 下，而且顺序固定、记不住。
// 组和卡片共用这一块，所以把「当前色号」和「选中后干什么」都交出去，
// 免得同一份色板写两遍、改一处漏一处。
function erColorGrid(tone, pick) {
  const wrap = el('div', 'er-palette');
  for (let i = 0; i < ER_TONES; i++) {
    const b = el('button', 'er-swatch g' + i + (tone === i ? ' on' : ''));
    b.type = 'button';
    b.title = '用这个颜色';
    b.setAttribute('aria-label', '颜色 ' + (i + 1));
    b.addEventListener('click', ev => {
      ev.stopPropagation();
      pick(i);
    });
    wrap.appendChild(b);
  }
  return wrap;
}

function erOpenGroupColor(g, anchorEl) {
  if (!anchorEl) return;
  const r = anchorEl.getBoundingClientRect();
  const sr = erStage.getBoundingClientRect();
  const items = [
    { head: '分组颜色' },
    { node: erColorGrid(g.tone, i => erSetGroupColor(g, i)) },
  ];
  if (g.color >= 0) {
    items.push({ sep: true });
    items.push({ label: '恢复默认色', run: () => erSetGroupColor(g, -1) });
  }
  erShowMenu(r.left - sr.left, r.bottom - sr.top + 6, items);
}

// 卡片自己挑色。默认跟随分组（-1），挑过之后单独生效；
// 菜单里留一条「跟随分组颜色」把这张表还回组色，否则挑错一次就没回头路。
function erOpenTableColor(t, anchorEl) {
  if (!anchorEl) return;
  const rec = erCardRec(t);
  const r = anchorEl.getBoundingClientRect();
  const sr = erStage.getBoundingClientRect();
  const items = [
    { head: '这张卡片的颜色' },
    { node: erColorGrid(rec.color, i => erSetTableColor(t, i)) },
  ];
  if (rec.color >= 0) {
    items.push({ sep: true });
    items.push({ label: '恢复默认色', run: () => erSetTableColor(t, -1) });
  }
  // 和卡片菜单同一处弹出（卡片右侧对齐），免得「点颜色 → 菜单跳到别处」
  erShowMenu(r.right - sr.left + 6, r.top - sr.top, items);
}

function erSetTableColor(t, tone) {
  if (!erDoc || !t) return;
  const rec = erCardRec(t);
  rec.color = tone < 0 ? -1 : ((tone % ER_TONES) + ER_TONES) % ER_TONES;
  erCloseMenus();
  erRender();
  erSave();
}

function erSetGroupColor(g, tone) {
  if (!erDoc) return;
  const rec = g.loose ? erDefaultGroupRec() : erDoc.groups.find(x => x.id === g.gid);
  if (!rec) return;
  rec.color = tone < 0 ? -1 : ((tone % ER_TONES) + ER_TONES) % ER_TONES;
  erHotGroup = g.loose ? 'loose' : g.gid;   // 被操作的组留在上层，改完不跳动
  erCloseMenus();
  erRender();
  erSave();
}

// erRenameGroup 把组标题换成输入框就地改名。
// 不用 prompt：原生弹窗在某些内嵌浏览器里会被拦掉，而且拿不到「回车提交」。
function erRenameGroup(g, nameEl) {
  if (nameEl.querySelector('input')) return;
  const old = g.name || '';
  const inp = el('input', 'er-group-input');
  inp.type = 'text';
  inp.value = old;
  inp.maxLength = 40;
  inp.spellcheck = false;
  nameEl.textContent = '';
  nameEl.appendChild(inp);
  inp.focus();
  inp.select();

  let done = false;
  const commit = keep => {
    if (done) return;
    done = true;
    const val = keep ? inp.value.trim() : old;
    if (val === old) {
      nameEl.textContent = erGroupTitle(g);
      return;
    }
    const rec = g.loose ? erDefaultGroupRec() : erDoc.groups.find(x => x.id === g.gid);
    if (rec) rec.name = val;
    erHotGroup = g.loose ? 'loose' : g.gid;
    erRender();
    erSave();
  };
  inp.addEventListener('keydown', ev => {
    // 必须拦住冒泡：Esc 在 document 上是「关掉模型图」，改名时按 Esc
    // 只该取消改名。
    ev.stopPropagation();
    if (ev.key === 'Enter') { ev.preventDefault(); commit(true); }
    else if (ev.key === 'Escape') { ev.preventDefault(); commit(false); }
  });
  inp.addEventListener('blur', () => commit(true));
  inp.addEventListener('pointerdown', ev => ev.stopPropagation());
  inp.addEventListener('dblclick', ev => ev.stopPropagation());
}

/* ---- 浮层菜单 ---- */

function erCloseMenus() {
  if (erMenuEl) {
    erMenuEl.remove();
    erMenuEl = null;
  }
}

// erBuildMenu 只负责拼菜单，不负责摆位置 —— 二级菜单要复用同一套拼装，
// 但它挂在父项里（绝对定位），不参与顶层那套「贴边翻转」。
function erBuildMenu(items) {
  const m = el('div', 'er-menu');
  for (const it of items) {
    if (it.sep) { m.appendChild(el('div', 'er-menu-sep')); continue; }
    if (it.head) { m.appendChild(el('div', 'er-menu-head', it.head)); continue; }
    // 自定义内容（颜色板这种放不进「一行一个按钮」的东西）
    if (it.node) { m.appendChild(it.node); continue; }
    // 二级菜单：展开交给 CSS 的 :hover（键盘/触屏用点击切 .open），JS 只负责
    // **别收得太急**。
    //
    // 缝隙有 CSS 的透明桥顶着，但鼠标斜着从父项往子菜单走时，会先离开父项、
    // 又还没到子菜单（下方可能是父菜单里的别的项）—— :hover 一断就 display:none，
    // 等鼠标到了，菜单已经不在了。所以离开后给 150ms 宽限，中途回到父项或
    // 落进子菜单就取消。
    if (it.sub) {
      const wrap = el('div', 'er-menu-sub');
      const b = el('button', 'er-menu-item has-sub', it.label);
      b.type = 'button';
      b.setAttribute('aria-haspopup', 'true');
      b.appendChild(el('span', 'er-menu-arrow', '›'));
      b.addEventListener('click', ev => {
        ev.stopPropagation();
        wrap.classList.toggle('open');
      });
      wrap.appendChild(b);
      const subEl = erBuildMenu(it.sub);
      wrap.appendChild(subEl);

      let closeTimer = 0;
      const keep = () => {
        if (closeTimer) { clearTimeout(closeTimer); closeTimer = 0; }
        wrap.classList.add('open');
      };
      const release = () => {
        if (closeTimer) clearTimeout(closeTimer);
        closeTimer = setTimeout(() => { closeTimer = 0; wrap.classList.remove('open'); }, 150);
      };
      // wrap 的 leave 在「离开父项但还没进子菜单」时就触发；进到子菜单要单独兜一下：
      // 子菜单是 wrap 的后代，几何上已经在外面，event 不一定再补一次 enter。
      wrap.addEventListener('pointerenter', keep);
      wrap.addEventListener('pointerleave', release);
      subEl.addEventListener('pointerenter', keep);
      m.appendChild(wrap);
      continue;
    }
    const b = el('button', 'er-menu-item' + (it.on ? ' on' : '') + (it.danger ? ' danger' : ''), it.label);
    b.type = 'button';
    b.addEventListener('click', ev => {
      ev.stopPropagation();
      erCloseMenus();
      it.run();
    });
    m.appendChild(b);
  }
  return m;
}

function erShowMenu(x, y, items) {
  erCloseMenus();
  const m = erBuildMenu(items);
  m.addEventListener('pointerdown', ev => ev.stopPropagation());
  erStage.appendChild(m);

  // 贴边时翻到另一侧，别让菜单挂在屏幕外
  const r = m.getBoundingClientRect();
  const sr = erStage.getBoundingClientRect();
  let left = x, top = y;
  if (left + r.width > sr.width - 8) left = Math.max(8, sr.width - r.width - 8);
  if (top + r.height > sr.height - 8) top = Math.max(8, sr.height - r.height - 8);
  m.style.left = Math.max(8, left) + 'px';
  m.style.top = Math.max(8, top) + 'px';
  // 右边放不下二级菜单就整棵往左开（CSS 里 .er-menu.flip 一套规则）
  if (left + r.width + 200 > sr.width - 8) m.classList.add('flip');
  erMenuEl = m;
  return m;
}

// 卡片菜单只留「拿这张表能做的事」：复制一份、自己挑色、从组里拿出去、换到别的组。
//
// 复制放在最上面：它造的是**另一张表**，和后面三项「调这张卡片的样子」不是一类事，
// 排在中间容易顺手点到。它也不改这张表本身，最安全的一项放最前没有代价。
//
// 表结构（双击卡片）、进编辑器（侧栏点表名）、收起（画布右键的显示/隐藏）、
// 删表（表设计页里那个按钮）都有各自更顺手的入口，摊在这份菜单里只会
// 让「我只是想挪个组」多扫四行无关的东西。
function erOpenCardMenu(t, cardEl, ev) {
  const r = cardEl.getBoundingClientRect();
  const sr = erStage.getBoundingClientRect();
  const cur = erGroupOf(t);
  const items = [
    { label: '复制这张表', run: () => erCopyTable(t) },
    { sep: true },
    { label: '改变颜色', run: () => erOpenTableColor(t, cardEl) },
  ];
  // 不在组里就没有「移除」可言。宁可少一行，也不要放一条点了没反应的项。
  if (cur) items.push({ label: '移除分组', run: () => erMoveToGroup(t, '') });

  const sub = [];
  for (const g of erDoc.groups) {
    sub.push({
      label: g.name || '未命名分组',
      on: cur === g.id,
      run: () => erMoveToGroup(t, g.id),
    });
  }
  if (sub.length) sub.push({ sep: true });
  sub.push({ label: '+ 新建分组并移入', run: () => erMoveToGroup(t, erAddGroup()) });
  items.push({ label: '移到分组', sub });

  // 右键时按指针位置弹，和系统菜单的习惯一致；点 ⋯ 仍贴着卡片右上角。
  if (ev) erShowMenu(ev.clientX - sr.left + 2, ev.clientY - sr.top + 2, items);
  else erShowMenu(r.right - sr.left + 6, r.top - sr.top, items);
}

// 空白处右键：这里只放「对着整张图做的事」。
//
// 「显示详略」是三档：只表名 / 表名 + 字段 / 表名 + 外键。表一多，先只看表名
// 认结构，需要时再切回字段 —— 比逐张收起省事，也不改任何数据。
// （「表名 + 外键」里的外键 = 图上有连线连着的字段，只认 erDoc.links，
//   库里的 REFERENCES 不上图。）
//
// 「收起某些表」不在这里：那是往表清单里勾的事，菜单里再摊一份等于两套开关。
function erDetailItems() {
  return [
    ['name', '只显示表名'],
    ['field', '表名 + 字段'],
    ['fk', '表名 + 外键'],
  ].map(([k, label]) => ({
    label,
    on: erDetail === k,
    run: () => erSetDetail(k),
  }));
}

// erSetDetail 换详略：卡片高度、组框、连线全要重算，所以直接重画一次。
// 记在 localStorage 里 —— 这是「我喜欢怎么看图」，不属于某个模型。
function erSetDetail(k) {
  if (ER_DETAILS.indexOf(k) < 0 || erDetail === k) return;
  erDetail = k;
  try { localStorage.setItem(ER_DETAIL_KEY, k); } catch (e) { /* 隐私模式 */ }
  erRender();
}

function erOpenCanvasMenu(ev) {
  const sr = erStage.getBoundingClientRect();
  const x = ev.clientX - sr.left + 2, y = ev.clientY - sr.top + 2;
  erShowMenu(x, y, [
    { head: '整张图' },
    { label: '显示详略', sub: erDetailItems() },
    {
      label: '新建 / 导入',
      sub: [
        { label: '创建分组', run: erNewGroup },
        { label: '创建新表', run: erNewModelTable },
      ],
    },
    // 「收起某几张表」和「从库里挑表进来」是同一个弹窗（图上的表 + 从当前库加进模型），
    // 收成一条入口，别再分两份。收起之后卡片不在画布上，这个入口是把它找回来的路。
    { label: '表清单 / 从库导入…', run: erOpenTablePicker },
    { sep: true },
    { label: '自动排列', run: erAutoLayout },
    { label: '适应画布', run: erFit },
  ]);
}

function erOpenGroupMenu(g, anchorEl) {
  if (!g) return;
  const r = anchorEl.getBoundingClientRect();
  const sr = erStage.getBoundingClientRect();
  const items = [
    {
      label: '重命名',
      // 名字那个 span 以当场这一份 DOM 为准：菜单是异步点开的，中途要是重渲染过，
      // 记在 g 上的 _nameEl 可能已经不在文档里 —— 在游离节点上插输入框＝没反应。
      run: () => {
        const nameEl = (g._box && g._box.querySelector('.er-group-name')) || g._nameEl;
        if (nameEl && nameEl.isConnected) erRenameGroup(g, nameEl);
      },
    },
    { label: '换个颜色', run: () => erOpenGroupColor(g, anchorEl) },
  ];
  // 默认分组不能删：删了这些表就没地方待了（它们本来就是「没有归属」）
  if (!g.loose) {
    items.push({ sep: true });
    items.push({
      label: g.tables.length ? `删除分组（${g.tables.length} 张表回到未分组）` : '删除分组',
      danger: true,
      run: () => erDeleteGroup(g),
    });
  }
  erShowMenu(r.left - sr.left, r.bottom - sr.top + 4, items);
}

function erOpenEdgeMenu(edgeId, ev) {
  const sr = erStage.getBoundingClientRect();
  const x = ev.clientX - sr.left;
  const y = ev.clientY - sr.top;

  let edge = null;
  for (const e of erModel.edges) {
    if (e.id === edgeId) { edge = e; break; }
  }
  if (!edge) return;

  const label = { '11': '1 : 1', '1N': '1 : N', 'NM': 'M : N' };
  const items = [
    { head: `${edge.from.name}.${edge.fromCol} → ${edge.to.name}.${edge.toCol}` },
    { head: `当前：${label[edge.card]}` },
  ];
  for (const k of ['11', '1N', 'NM']) {
    if (k === edge.card) continue;
    items.push({ label: `改成 ${label[k]}`, run: () => erSetCard(edge, k) });
  }
  if (edge.card === '1N') {
    items.push({ sep: true });
    items.push({
      label: `反过来（${edge.to.name} 是「一」侧）`,
      run: () => erFlipLink(edge),
    });
  }
  items.push({ sep: true });
  items.push({
    label: '删除这条关系',
    danger: true,
    run: () => erDeleteLink(edge),
  });
  erShowMenu(x + 6, y + 6, items);
}

/* ---- 视图 ---- */

// 悬停高亮分两级：鼠标在卡片上是「这张表的所有关系」，落在某一列上是
// 「进出这一列的线」。后者才是字段级连线的意义 —— 一个字段连着两张表，
// 光看卡片是分不出来的。
function erHighlight(table, col, on) {
  const edges = erCanvas.querySelectorAll('.er-edge');
  const hits = new Set();
  for (const p of edges) {
    const hit = col
      ? (p.dataset.from === table + '.' + col || p.dataset.to === table + '.' + col)
      : (p.dataset.ft === table || p.dataset.tt === table);
    if (hit) hits.add(p.dataset.edge);
  }
  if (!hits.size) return;

  const touched = new Set();
  for (const p of edges) {
    if (!hits.has(p.dataset.edge)) continue;
    p.classList.toggle('hot', on);
    touched.add(p.dataset.ft);
    touched.add(p.dataset.tt);
  }
  // 端点符号是独立的 path，不跟着线变色的话，线亮了、鸦爪还是灰的。
  for (const p of erCanvas.querySelectorAll('.er-tick, .er-crow')) {
    if (hits.has(p.dataset.edge)) p.classList.toggle('hot', on);
  }
  // 飞线一起点亮：鼠标移到卡片上就能看出「这些线是往外流还是往里流」，
  // 不用一条一条去碰。悬停单条线那条路（CSS 相邻选择器）照旧，两条互不干扰。
  for (const p of erCanvas.querySelectorAll('.er-flow')) {
    if (hits.has(p.dataset.edge)) p.classList.toggle('hot', on);
  }
  if (col) return;
  for (const nm of touched) {
    if (!nm) continue;
    const card = erCanvas.querySelector(`.er-card[data-table="${CSS.escape(nm)}"]`);
    if (card) card.classList.toggle('hot', on);
  }
}

function erApplyView() {
  erCanvas.style.transform = `translate(${erView.panX}px, ${erView.panY}px) scale(${erView.zoom})`;
  const val = document.getElementById('btnErZoom');
  if (val) val.textContent = Math.round(erView.zoom * 100) + '%';
}

// erFit 把整张图缩到刚好放下。
//
// 上限设成 1.15 而不是 1：表少的时候放得很大反而显得空，
// 但小屏上不放大又看不清字段，所以只允许轻微超出 100%。
function erFit() {
  if (!erModel || !erModel.w) return;
  // 提示条浮在画布底部，占掉约 56px。不减掉它，图一高就会被提示条压住最后一张卡片
  // —— 用户看到的是「卡片缺了一条边」，而不是「下面还有内容」。
  const noteH = erNote.classList.contains('hidden') ? 0 : 56;
  const sw = erStage.clientWidth - 56;
  const sh = erStage.clientHeight - 56 - noteH;
  if (sw <= 0 || sh <= 0) return;
  const z = Math.min(1.15, sw / erModel.w, sh / erModel.h);
  erView.zoom = Math.max(0.2, Math.round(z * 100) / 100);
  erView.panX = Math.round((erStage.clientWidth - erModel.w * erView.zoom) / 2);
  erView.panY = Math.max(20, Math.round((erStage.clientHeight - noteH - erModel.h * erView.zoom) / 2));
  erApplyView();
}

function erZoomAt(factor, cx, cy) {
  const z = Math.min(2.5, Math.max(0.15, erView.zoom * factor));
  const k = z / erView.zoom;
  erView.panX = cx - (cx - erView.panX) * k;
  erView.panY = cy - (cy - erView.panY) * k;
  erView.zoom = z;
  erApplyView();
}

/* ---- 模型（独立于库的设计） ----

   模型自带表、列、类型、关系；库只是它能去对齐的对象。画布仍然按 erDoc 那套
   布局数据来画（分组、坐标、收起、关系），加载时由模型生成、保存时合并回去 ——
   拖拽 / 分组 / 连线这些交互一行都不用改。

   为什么不把 erDoc 整个换掉：它已经被十几年交互用熟了（pointer 分流、快照、
   兜底布局都读它）。模型是「结构层」，erDoc 是「布局层」，两层的边界就在
   erDocFromModel / erDocToModel 这两个函数上，其它地方不感知。 */

function erCardsOf(m) {
  return (m.tables || []).map(t => ({
    id: t.id,
    name: t.name,
    comment: t.comment || '',
    // 卡片右上角显示**列数**：模型没有行数，库里有多少行跟这张图无关。
    rows: (t.columns || []).length,
    columns: (t.columns || []).map(c => ({
      name: c.name, type: c.type, primaryKey: !!c.pk, notNull: !!c.notNull,
    })),
    _model: t,
  }));
}

function erDocFromModel(m) {
  const out = { version: 3, groups: [], defaultGroup: { name: '', color: -1 }, tables: {}, links: [] };
  if (m.defaultGroup) {
    out.defaultGroup = {
      name: m.defaultGroup.name || '',
      color: Number.isFinite(m.defaultGroup.color) ? m.defaultGroup.color : -1,
    };
  }
  for (const g of (m.groups || [])) {
    out.groups.push({
      id: g.id, name: g.name || '', color: g.color,
      x: g.x == null ? null : g.x, y: g.y == null ? null : g.y,
    });
  }
  for (const t of (m.tables || [])) {
    out.tables[t.id] = {
      group: t.group || '', x: t.x == null ? null : t.x,
      y: t.y == null ? null : t.y, hidden: !!t.hidden,
      color: Number.isFinite(t.color) ? t.color : -1,
    };
  }
  for (const l of (m.links || [])) {
    out.links.push({
      id: l.id,
      from: { table: String(l.from.table), columns: l.from.columns.slice() },
      to: { table: String(l.to.table), columns: l.to.columns.slice() },
      card: l.card,
    });
  }
  return erNormalizeDoc(out);
}

// erDocToModel 只回填**布局**，表结构原样带回去（模型里改了列，这里不碰）。
function erDocToModel(doc, m) {
  const out = JSON.parse(JSON.stringify({
    version: m.version || 1, id: m.id, name: m.name,
    createdAt: m.createdAt || '', updatedAt: m.updatedAt || '',
    groups: [], tables: m.tables || [], links: [],
  }));
  for (const g of doc.groups) {
    out.groups.push({ id: g.id, name: g.name, color: g.color, x: g.x, y: g.y });
  }
  // 默认分组只存外观；没改过就不写，别在文件里留空壳
  const dg = doc.defaultGroup;
  if (dg && (dg.name || dg.color >= 0)) {
    out.defaultGroup = { name: dg.name || '', color: dg.color >= 0 ? dg.color : undefined };
    if (out.defaultGroup.color === undefined) delete out.defaultGroup.color;
  } else {
    delete out.defaultGroup;
  }
  for (const t of out.tables) {
    const rec = doc.tables[t.id];
    if (!rec) continue;
    t.x = rec.x;
    t.y = rec.y;
    t.group = rec.group || '';
    t.hidden = !!rec.hidden;
    // -1 表示跟随分组：这时把字段删掉，模型文件里不留一条 "color": -1 的噪音
    if (rec.color >= 0) t.color = rec.color;
    else delete t.color;
  }
  for (const l of doc.links) {
    out.links.push({
      id: l.id,
      from: { table: l.from.table, columns: l.from.columns },
      to: { table: l.to.table, columns: l.to.columns },
      card: l.card,
    });
  }
  if (!out.links.length) delete out.links;
  if (!out.groups.length) delete out.groups;
  return out;
}

function erSyncModelName() {
  const el = document.getElementById('erModelName');
  if (el) el.textContent = erModelDoc ? erModelDoc.name : '—';
  const t = document.getElementById('erRevsTitle');
  if (t && erModelDoc) t.textContent = `版本历史 · ${erModelDoc.name}`;
}

function erTimeText(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '';
  const p = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

async function erLoadModelList() {
  const r = await api('/api/models');
  erModelList = (r && r.models) || [];
  return erModelList;
}

// erOpenModel 打开一个模型：结构进 erSchema，布局进 erDoc，然后重画。
async function erOpenModel(id) {
  // 切模型之前先把上一个模型没落盘的改动写掉，并清掉它的防抖定时器。
  if (erModelDoc && erModelDoc.id !== id && erSaveTimer) {
    await erSaveNow();
  }
  const m = await api('/api/models/' + encodeURIComponent(id));
  if (!m || !m.id) throw new Error('模型不存在');
  erModelDoc = m;
  erSchema = erCardsOf(m);
  erDoc = erDocFromModel(m);
  erSelTable = '';
  erHotGroup = '';
  try { localStorage.setItem('godb.model', id); } catch (e) { /* 隐私模式下写不了，无所谓 */ }
  erSyncModelName();
  if (!erOpen) return;
  erRender();
  requestAnimationFrame(erFit);
}

/* ---- 模型列表 ---- */

const erModelsModal = document.getElementById('erModelsModal');
const erModelsList = document.getElementById('erModelsList');
const erModelNameInput = document.getElementById('erModelNameInput');

function erOpenModelList() {
  erRenderModelList();
  erModelsModal.classList.remove('hidden');
  erLoadModelList().then(erRenderModelList).catch(() => {});
  erModelNameInput.focus();
}

function erActionBtn(label, run, cls) {
  const b = el('button', 'btn btn-sm' + (cls === 'danger' ? ' btn-danger' : ' btn-ghost'), label);
  b.type = 'button';
  b.addEventListener('click', ev => {
    ev.stopPropagation();
    run();
  });
  return b;
}

function erRenderModelList() {
  erModelsList.innerHTML = '';
  if (!erModelList.length) {
    erModelsList.appendChild(el('div', 'er-list-empty',
      '还没有模型。可以在上面新建一个空白模型，或者按当前库的表结构导入一个。'));
    return;
  }
  for (const m of erModelList) {
    const row = el('div', 'er-models-row' + (erModelDoc && erModelDoc.id === m.id ? ' on' : ''));
    const main = el('div', 'er-models-main');
    main.appendChild(el('div', 'er-models-name', m.name));
    const bits = [`${m.tables} 表`, `${m.columns} 列`, `${m.links} 关系`];
    if (m.revisions) bits.push(`${m.revisions} 个版本`);
    if (m.updatedAt) bits.push('改于 ' + erTimeText(m.updatedAt));
    main.appendChild(el('div', 'er-models-meta', bits.join(' · ')));
    row.appendChild(main);

    const acts = el('div', 'er-models-acts');
    acts.appendChild(erActionBtn('打开', () => erPickModel(m.id)));
    acts.appendChild(erActionBtn('版本', () => erPickModel(m.id, true)));
    acts.appendChild(erActionBtn('删除', () => erDeleteModel(m), 'danger'));
    row.appendChild(acts);
    erModelsList.appendChild(row);
  }
}

async function erPickModel(id, thenRevs) {
  try {
    await erOpenModel(id);
    erModelsModal.classList.add('hidden');
    if (thenRevs) erOpenRevs();
  } catch (e) {
    erModelsList.appendChild(el('div', 'er-list-empty', '打开失败：' + (e.message || e)));
  }
}

async function erCreateModel(fromDB) {
  const name = erModelNameInput.value.trim();
  const btn = document.getElementById(fromDB ? 'erModelImport' : 'erModelNew');
  btn.disabled = true;
  try {
    const m = await api('/api/models', { name, fromDB: !!fromDB });
    erModelNameInput.value = '';
    await erLoadModelList();
    erRenderModelList();
    await erPickModel(m.id);
  } catch (e) {
    erModelsList.appendChild(el('div', 'er-list-empty', '新建失败：' + (e.message || e)));
  } finally {
    btn.disabled = false;
  }
}

async function erDeleteModel(m) {
  if (!confirm(`删除模型「${m.name}」？

它的历史版本也会一起删掉，而且不能撤销。`)) return;
  try {
    await fetch('/api/models/' + encodeURIComponent(m.id), { method: 'DELETE' });
  } catch (e) { /* 网络失败就照旧列着，下次刷新还在 */ }
  if (erModelDoc && erModelDoc.id === m.id) {
    erModelDoc = null;
    erSchema = [];
    erDoc = erNormalizeDoc(null);
    erRender();
    erSyncModelName();
  }
  await erLoadModelList();
  erRenderModelList();
}

/* ---- 版本历史 ---- */

const erRevsModal = document.getElementById('erRevsModal');
const erRevsList = document.getElementById('erRevsList');
const erRevNote = document.getElementById('erRevNote');

function erOpenRevs() {
  if (!erModelDoc) return;
  erSyncModelName();
  erRevsList.innerHTML = '';
  erRevsModal.classList.remove('hidden');
  erLoadRevs();
  erRevNote.focus();
}

async function erLoadRevs() {
  if (!erModelDoc) return;
  try {
    const r = await api('/api/models/' + encodeURIComponent(erModelDoc.id) + '/revisions');
    erRenderRevs((r && r.revisions) || []);
  } catch (e) {
    erRevsList.innerHTML = '';
    erRevsList.appendChild(el('div', 'er-list-empty', '版本列表读不出来：' + (e.message || e)));
  }
}

function erRenderRevs(revs) {
  erRevsList.innerHTML = '';
  if (!revs.length) {
    erRevsList.appendChild(el('div', 'er-list-empty',
      '还没有定版。改完之后在上面点「定版」，当前模型会整份存成一个快照。'));
    return;
  }
  for (const r of revs) {
    const row = el('div', 'er-rev-row');
    row.appendChild(el('div', 'er-rev-seq', 'v' + r.seq));
    const main = el('div', 'er-rev-main');
    main.appendChild(el('div', 'er-rev-meta',
      `${r.tables} 表 · ${r.links} 关系 · ${erTimeText(r.at) || '时间未知'}`));
    if (r.note) main.appendChild(el('div', 'er-rev-note', r.note));
    row.appendChild(main);
    const acts = el('div', 'er-rev-acts');
    acts.appendChild(erActionBtn('回滚', () => erRestoreRev(r)));
    acts.appendChild(erActionBtn('删除', () => erDeleteRev(r), 'danger'));
    row.appendChild(acts);
    erRevsList.appendChild(row);
  }
}

// erMakeRev 定版。先把还没落盘的改动写下去 —— 定版的对象必须是「存下来的那份」，
// 否则用户看到的画布和存进快照的内容会差一次防抖。
async function erMakeRev() {
  if (!erModelDoc) return;
  const btn = document.getElementById('erRevMake');
  btn.disabled = true;
  try {
    await erSaveNow();
    await api('/api/models/' + encodeURIComponent(erModelDoc.id) + '/revisions',
      { note: erRevNote.value.trim() });
    erRevNote.value = '';
    await erLoadRevs();
    await erLoadModelList();
  } catch (e) {
    erRevsList.appendChild(el('div', 'er-list-empty', '定版失败：' + (e.message || e)));
  } finally {
    btn.disabled = false;
  }
}

async function erRestoreRev(r) {
  if (!erModelDoc) return;
  if (!confirm(`回滚到 v${r.seq}？

当前工作副本会被这一版覆盖。历史版本都还在，回滚本身也可以再改回来。`)) return;
  try {
    await api('/api/models/' + encodeURIComponent(erModelDoc.id) + '/revisions/' + r.seq + '/restore', {});
    await erOpenModel(erModelDoc.id);
    erRevsModal.classList.add('hidden');
  } catch (e) {
    erRevsList.appendChild(el('div', 'er-list-empty', '回滚失败：' + (e.message || e)));
  }
}

async function erDeleteRev(r) {
  if (!erModelDoc) return;
  if (!confirm(`删除 v${r.seq}？

只删这一个快照，别的版本和当前模型都不受影响。`)) return;
  try {
    await fetch('/api/models/' + encodeURIComponent(erModelDoc.id) + '/revisions/' + r.seq,
      { method: 'DELETE' });
    await erLoadRevs();
    await erLoadModelList();
  } catch (e) {
    erRevsList.appendChild(el('div', 'er-list-empty', '删除失败：' + (e.message || e)));
  }
}

function toggleER(force) {
  const want = force === undefined ? !erOpen : force;
  if (want === erOpen) return;
  // 三个页面级视图互斥：叠在一起时后开的那个会盖住前一个，看着像卡住了。
  if (want) {
    if (!settingsPanel.classList.contains('hidden')) {
      closeSettings();
      if (!settingsPanel.classList.contains('hidden')) return;
    }
    if (monOpen) toggleMonitor(false);
  }
  erOpen = want;
  erPanel.classList.toggle('hidden', !erOpen);
  if (erOpen) {
    // 每次打开都重拉一次：别的标签页里可能刚拖过，或者刚 DROP 了表。
    // 本地接口几毫秒的事，比「打开还是上次的位置」划算。
    erLoadThenRender();
  }
  syncTopNav();
}

// erLoadThenRender 先拉模型再画。
//
// 不等接口就画的话，第一次打开会先闪一下自动布局再跳成手工布局 ——
// 看起来像「图在抖」。接口失败也要能画：拿不到布局就按自动布局来。
async function erLoadThenRender() {
  try { await erLoadModelList(); } catch (e) { erModelList = []; }
  if (!erOpen) return;      // 拉的这会儿用户可能已经关掉了

  // 打开上次那个模型；没有记录就挑列表第一个。
  let want = '';
  try { want = localStorage.getItem('godb.model') || ''; } catch (e) { /* 隐私模式 */ }
  const pick = erModelList.find(x => x.id === want) || erModelList[0] || null;
  if (pick) {
    try { await erOpenModel(pick.id); return; } catch (e) { /* 读不出来就走下面的空画布 */ }
  }

  // 一个模型都没有：空画布 + 直接把列表摆出来（新建/导入都在那儿）
  erModelDoc = null;
  erSchema = [];
  erDoc = erNormalizeDoc(null);
  erSyncModelName();
  erRender();
  requestAnimationFrame(erFit);
  erOpenModelList();
  return;
}

document.getElementById('btnEr').addEventListener('click', () => toggleER());
document.getElementById('btnErClose').addEventListener('click', () => toggleER(false));

// 模型：列表 / 新建 / 版本
document.getElementById('btnErModels').addEventListener('click', erOpenModelList);
document.getElementById('btnErRev').addEventListener('click', erOpenRevs);
document.getElementById('erModelsClose').addEventListener('click', () => erModelsModal.classList.add('hidden'));
document.getElementById('erModelNew').addEventListener('click', () => erCreateModel(false));
document.getElementById('erModelImport').addEventListener('click', () => erCreateModel(true));
document.getElementById('erRevsClose').addEventListener('click', () => erRevsModal.classList.add('hidden'));
document.getElementById('erRevMake').addEventListener('click', erMakeRev);
document.getElementById('erRevNote').addEventListener('keydown', ev => {
  // Esc 在这里是「关掉版本弹窗」，不能冒到 document 上去关整个面板
  ev.stopPropagation();
  if (ev.key === 'Enter') { ev.preventDefault(); erMakeRev(); }
});
document.getElementById('btnErFit').addEventListener('click', erFit);


document.getElementById('btnErTablesClose').addEventListener('click', erCloseTablePicker);
document.getElementById('btnErTablesDone').addEventListener('click', erCloseTablePicker);
erTablesSearch.addEventListener('input', erRenderTablePicker);
document.getElementById('btnErTablesAll').addEventListener('click', () => {
  for (const t of erSchema) {
    const rec = erCardRec(t);
    rec.hidden = false;
  }
  erRender();
  erSave();
  erRenderTablePicker();
});
document.getElementById('btnErTablesNone').addEventListener('click', () => {
  for (const t of erSchema) erCardRec(t).hidden = true;
  erRender();
  erSave();
  erRenderTablePicker();
});

// 自动排列：顶栏按钮和画布右键的「自动排列」调的是同一个 erAutoLayout。
document.getElementById('btnErAuto').addEventListener('click', erAutoLayout);

document.getElementById('btnErIn').addEventListener('click', () => {
  erZoomAt(1.2, erStage.clientWidth / 2, erStage.clientHeight / 2);
});
document.getElementById('btnErOut').addEventListener('click', () => {
  erZoomAt(1 / 1.2, erStage.clientWidth / 2, erStage.clientHeight / 2);
});
document.getElementById('btnErZoom').addEventListener('click', () => {
  erView.zoom = 1;
  erView.panX = 24;
  erView.panY = 24;
  erApplyView();
});

// 滚轮缩放：以光标为锚点，这样「放大看这个角落」才跟手。
erStage.addEventListener('wheel', ev => {
  if (!erOpen) return;
  ev.preventDefault();
  const r = erStage.getBoundingClientRect();
  const k = Math.exp(-ev.deltaY * 0.0015);
  erZoomAt(k, ev.clientX - r.left, ev.clientY - r.top);
}, { passive: false });

// 空白处拖动平移。卡片和组框自己接 pointerdown（拖动摆位 / 拖整组 + 单击打开），
// 事件在它们那里就 stopPropagation 了，走不到这一层。
//
// 组框整块都能拖整组之后，留给「空白」的只剩组与组之间那条缝 —— 所以补一条
// 中键拖动：按在哪儿都平移，压在任何卡片或组框上也照样好使。
erStage.addEventListener('pointerdown', ev => {
  if (!erOpen) return;
  if (ev.button !== 0 && ev.button !== 1) return;
  if (erMenuEl && !ev.target.closest('.er-menu')) erCloseMenus();
  if (ev.button === 0 && ev.target.closest('.er-card, .er-group-label, .er-menu, .er-legend')) return;
  if (ev.button === 1) ev.preventDefault();   // 中键别唤出浏览器的自动滚动
  erClearSel();                               // 点空白 = 取消选中
  erPan = { x: ev.clientX, y: ev.clientY, px: erView.panX, py: erView.panY };
  erStage.setPointerCapture(ev.pointerId);
  erStage.classList.add('panning');
});
erStage.addEventListener('pointermove', ev => {
  if (!erPan) return;
  erView.panX = erPan.px + (ev.clientX - erPan.x);
  erView.panY = erPan.py + (ev.clientY - erPan.y);
  erApplyView();
});
function erEndPan(ev) {
  if (!erPan) return;
  erPan = null;
  erStage.classList.remove('panning');
  if (ev && erStage.hasPointerCapture(ev.pointerId)) erStage.releasePointerCapture(ev.pointerId);
}
erStage.addEventListener('pointerup', erEndPan);
erStage.addEventListener('pointercancel', erEndPan);

// 拉关系 / 拖整组的收尾都挂在 document 上：松手点可能在画布外，也可能落在
// 别的卡片上，而卡片自己会吞掉 pointerup。
//
// 拖整组**不调 setPointerCapture**：捕获会把后续的鼠标事件重定向到组框上，
// 双击标题改名（dblclick 监听挂在名字那个 span 上）就再也收不到 —— 表现成
// 「双击改名坏了」。组框本来就不小，靠 document 这一层接后续事件已经够用。
document.addEventListener('pointermove', ev => {
  if (erLinkDrag) erLinkDragMove(ev);
  if (erGroupDrag) erGroupDragMove(ev);
});
document.addEventListener('pointerup', ev => {
  if (erLinkDrag) erLinkDragEnd(ev);
  if (erGroupDrag) erEndGroupDrag(ev);
});
document.addEventListener('pointercancel', ev => {
  if (erLinkDrag) erLinkDragEnd(ev);
  if (erGroupDrag) erEndGroupDrag(ev);
});

// 右键：点哪儿就弹哪儿的菜单 —— 卡片是这张表的事，组标题是这一组的事，
// 空白处是整张图的事。以前只有「空白处 = 打开表清单」一条路，卡片和组上
// 右键只能出系统菜单，等于三个层级只有一层能操作。
erStage.addEventListener('contextmenu', ev => {
  if (!erOpen) return;
  if (ev.target.closest('.er-menu')) return;   // 菜单自己身上右键别叠加
  ev.preventDefault();

  const cardEl = ev.target.closest('.er-card');
  if (cardEl) {
    const t = erTableByName(cardEl.dataset.table);
    if (t) { erOpenCardMenu(t, cardEl, ev); return; }
  }
  const groupEl = ev.target.closest('.er-group');
  if (groupEl && erModel) {
    // 以模型对象上的 loose 为准，DOM 类名只作辅助 —— 判错一次就是「菜单弹了但
    // 每条都点不动」，比不弹更让人困惑。
    const g = erModel.groups.find(x => x._box === groupEl);
    // 默认分组也有组菜单（改名 / 换色），只是没有「删除分组」
    if (g) { erOpenGroupMenu(g, groupEl.querySelector('.er-group-label') || groupEl); return; }
  }
  erOpenCanvasMenu(ev);
});

erApplyView();

/* 落地页：默认进总览。
   带 #console 的深链仍然直接进工作台 —— 那是给「存了书签、打开就想写 SQL」用的，
   也是前端回归的入口（四百多条断言都假设编辑器在前台）。
   **hash 保持 #console 不改**：界面上这一格已经叫「工作台」了，但地址里这个片段
   是内部标识，改了会让已存的链接和整套回归一起失效；要改名得同时认 #query。 */
if (location.hash === '#console') {
  closeHome();
} else {
  // 不走 openHome()：homeOpen 初始就是 true（和 HTML 默认可见对齐），
  // 那个函数会 early return。这里直接做它该做的几件事。
  ensureHomeKpis();
  tickHomeClock();
  pollMonitor();
  syncTopNav();
}

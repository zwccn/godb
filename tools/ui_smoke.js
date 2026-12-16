// 快速冒烟：只验「这次改动的那一块」，日常用这个；提交前再跑全量 ui_check.js。
//
//   node tools/ui_smoke.js            # 默认跑 all（约 20 秒）
//   node tools/ui_smoke.js jsapp      # 只跑 JS 应用段（约 6 秒）
//   node tools/ui_smoke.js overview,settings
//
// 为什么不给 ui_check.js 加 --only：那个脚本是 7000 行线性流程，几百个变量
// 跨段共用（cdp / home / results …），把某段包进函数会立刻打破作用域；
// 靠「跳过时让原语空转」又会被大量 `const x = await cdp.eval(...)` 的返回值
// 引爆。与其动大手术，不如单独一条短路径 —— 它的职责就是快。
const { spawn } = require('child_process');
const fs = require('fs');
const http = require('http');
const os = require('os');
const path = require('path');

const CHROME = 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const PORT = 9477;
// 被测服务端口：默认 18000（v5 控制台专用站点），GODB_PORT 可覆盖。
const APP_PORT = process.env.GODB_PORT || '18000';
const BASE = `http://127.0.0.1:${APP_PORT}/?theme=steel`;

const sleep = ms => new Promise(r => setTimeout(r, ms));

function get(path) {
  return new Promise((res, rej) => {
    http.get({ host: '127.0.0.1', port: PORT, path }, r => {
      let b = '';
      r.on('data', d => (b += d));
      r.on('end', () => res(JSON.parse(b)));
    }).on('error', rej);
  });
}

async function waitPort() {
  for (let i = 0; i < 60; i++) {
    try { return await get('/json/version'); } catch (e) { await sleep(200); }
  }
  throw new Error('Chrome 没起来（端口 ' + PORT + '）');
}

async function connect(wsUrl) {
  return new Promise((res, rej) => {
    const ws = new WebSocket(wsUrl);
    let id = 0;
    const waiters = new Map();
    ws.onmessage = ev => {
      const m = JSON.parse(ev.data);
      const w = waiters.get(m.id);
      if (!w) return;
      waiters.delete(m.id);
      m.error ? w.rej(new Error(m.error.message)) : w.res(m.result);
    };
    ws.onopen = () => {
      const send = (method, params) => new Promise((r, j) => {
        const i = ++id;
        waiters.set(i, { res: r, rej: j });
        ws.send(JSON.stringify({ id: i, method, params: params || {} }));
      });
      const evalJs = async expr => {
        const r = await send('Runtime.evaluate', {
          expression: expr, awaitPromise: true, returnByValue: true,
        });
        if (r.exceptionDetails) {
          throw new Error((r.exceptionDetails.exception || {}).description || r.exceptionDetails.text || 'eval 抛错');
        }
        return r.result && r.result.value;
      };
      res({ send, eval: evalJs, close: () => ws.close() });
    };
    ws.onerror = () => rej(new Error('WebSocket 连接失败'));
  });
}

let pass = 0, fail = 0;
const fails = [];
function check(name, cond, detail) {
  if (cond) { pass++; console.log('  PASS  ' + name + (detail ? '  ' + detail : '')); }
  else { fail++; fails.push(name); console.log('  FAIL  ' + name + '  ' + (detail || '')); }
}

async function waitFor(cdp, cond, label, timeout = 6000) {
  const deadline = Date.now() + timeout;
  for (;;) {
    let v = null;
    try { v = await cdp.eval(cond); } catch (e) { v = null; }
    if (v) return v;
    if (Date.now() >= deadline) { console.log('      （等不到「' + label + '」）'); return null; }
    await sleep(50);
  }
}

async function go(cdp, hash) {
  // 只改 #hash 浏览器不会重新加载，页面里「按 hash 打开某视图」就不会触发 ——
  // 加一个随机查询串，保证每次都是真加载。
  await cdp.send('Page.navigate', { url: BASE + '&_=' + Date.now() + hash });
  await sleep(300);
  await waitFor(cdp, `document.readyState === 'complete'`, '页面加载');
}

/* ---------- 各段 ---------- */

async function segOverview(cdp) {
  console.log('\n[总览]');
  await go(cdp, '');
  await waitFor(cdp, `document.querySelectorAll('.home-chart').length >= 2`, '两张走势图');
  const d = await cdp.eval(`(() => {
    const charts = [...document.querySelectorAll('.home-chart')];
    const score = document.querySelector('.home-score');
    const gauge = score && score.querySelector('.hs-gauge');
    return {
      charts: charts.length,
      inCard: !!(score && score.closest('.home-chart')),
      gaugeW: gauge ? Math.round(gauge.getBoundingClientRect().width) : 0,
      kpis: document.querySelectorAll('.home-kpi').length,
      heroMid: document.querySelectorAll('.hero-mid').length,
    };
  })()`);
  check('总览：两张走势图（健康分 + 请求）', d.charts === 2, d.charts + ' 张');
  check('总览：健康球在健康分卡里（不是单独一块）', d.inCard === true);
  check('总览：健康球 ≈140px', d.gaugeW >= 130 && d.gaugeW <= 160, d.gaugeW + 'px');
  check('总览：三个 KPI 在', d.kpis === 3, d.kpis + ' 个');
  check('总览：hero 中间那列已撤', d.heroMid === 0);

  // 全局左树：一条树看穿所有功能，总览时让位（满宽）
  const nav = await cdp.eval(`(() => {
    const items = [...document.querySelectorAll('#snTree .sn-item')].map(x => x.textContent.trim());
    const navEl = document.getElementById('shellNav');
    const shown = navEl && getComputedStyle(navEl).display !== 'none';
    return { items, shown, pad: getComputedStyle(document.querySelector('.layout')).paddingLeft };
  })()`);
  check('左树：概览 / 数据库管理（工作台·监控·模型图）/ 站点管理 / 设置',
    ['概览', '数据库管理', '工作台', '监控', '模型图', '站点管理', '设置'].every(k => nav.items.includes(k)),
    nav.items.join(' / ').slice(0, 80));
  check('左树：监控不展开子项（避免十个节点）', !nav.items.includes('空间地图'), nav.items.join(' / ').slice(0, 80));
  check('左树：总览时也常驻', nav.shown === true && nav.pad === '196px',
    'display=' + (nav.shown ? '可见' : '隐藏') + ' · padding=' + nav.pad);

  // 概览 → 监控 → 概览：第二轮点概览必须真的回到总览。
  // 原来 toggleMonitor 只把总览盖住（homeOpen 还是 true），再点概览被早退挡掉。
  const snClick = (name) => `[...document.querySelectorAll('#snTree .sn-item')]
    .find(x => x.textContent.trim() === '${name}').click()`;
  await cdp.eval(snClick('监控'));
  await sleep(500);
  await cdp.eval(snClick('概览'));
  await sleep(600);
  const backHome = await cdp.eval(`({
    home: !document.getElementById('homePanel').classList.contains('hidden'),
    mon: !document.getElementById('monPanel').classList.contains('hidden'),
  })`);
  check('左树：概览 → 监控 → 概览 能回来（按钮不哑）',
    backHome.home === true && backHome.mon === false, JSON.stringify(backHome));

  // 模型图 → 监控：两个都是全屏覆盖层，模型图开着时开监控不能被它盖住
  await cdp.eval(snClick('模型图'));
  await sleep(800);
  await cdp.eval(snClick('监控'));
  await sleep(700);
  const erToMon = await cdp.eval(`({
    mon: !document.getElementById('monPanel').classList.contains('hidden'),
    er: !document.getElementById('erPanel').classList.contains('hidden'),
  })`);
  check('左树：模型图 → 监控 能切过去（不被模型图盖住）',
    erToMon.mon === true && erToMon.er === false, JSON.stringify(erToMon));
}

async function segJsapp(cdp) {
  console.log('\n[JS 应用]');
  await go(cdp, '#jsapp');
  await waitFor(cdp, `document.querySelectorAll('#jsaNav .jsa-site').length >= 1`, '左栏站点');
  const d = await cdp.eval(`(() => {
    const nav = document.getElementById('jsaNav');
    const cards = [...document.querySelectorAll('.jsa-home .jsa-card')];
    const card = k => cards.find(c => (c.querySelector('.jsa-card-k') || {}).textContent === k) || {};
    return {
      sites: [...nav.querySelectorAll('.jsa-site .jsa-site-nm')].map(x => x.textContent.trim()),
      filesInNav: nav.querySelectorAll('.jsa-file').length,
      cards: cards.map(c => (c.querySelector('.jsa-card-k') || {}).textContent || ''),
      contentLink: !!card('内容').classList && card('内容').classList.contains('jsa-card-link'),
      hasTable: !!document.querySelector('.jsa-ctable'),
      srows: document.querySelectorAll('.jsa-srow').length,
      iconEdit: !!document.querySelector('.jsa-editbtn[aria-label="内容管理"]'),
      iconSet: !!document.querySelector('.jsa-ico[aria-label="站点设置"]'),
      workspaceBtn: !!document.getElementById('btnJSAppWorkspace'),
      siteBtn: !!document.getElementById('btnJSAppSites'),
    };
  })()`);
  check('JS 应用：左栏列出站点', d.sites.length >= 1, d.sites.join(' / '));
  check('JS 应用：左栏不再挂文件', d.filesInNav === 0, d.filesInNav + ' 个');
  check('JS 应用：顶部没有「工作区」「站点」按钮', !d.workspaceBtn && !d.siteBtn);

  // 进来先落在「全部站点」：统计是所有站点合计的，不该挂在某个站点下面。
  // 视图默认是卡片，表格要手动切 —— 两条都验，免得改了默认就把表格弄丢。
  //
  // 站点数跟着 /api/sites 走 —— 写死 >=2 会让单站点环境天天假红。
  // v5 起控制台独占一个专用站点（main=true），站点管理 UI 里不显示它，
  // 所以这里只数「非控制台」站点，口径必须和前端 jsaVisibleSites 一致。
  const siteCount = await cdp.eval(
    `fetch('/api/sites').then(r => r.json()).then(d => Math.max(1, (d.sites || []).filter(s => !s.main).length))`) || 1;
  const siteOv = await cdp.eval(`(() => ({
    title: (document.querySelector('.jsa-scripts-title') || {}).textContent || '',
    pageHead: document.querySelectorAll('.jsa-home-name').length,
    statsCap: (document.querySelector('.jsa-stats-cap') || {}).textContent || '',
    cards: document.querySelectorAll('.jsa-site-cards .jsa-site-card').length,
    cardNames: [...document.querySelectorAll('.jsa-site-card .jsc-name')].map(x => x.textContent),
    cardFacts: [...document.querySelectorAll('.jsa-site-card .jsc-fact-k')].map(x => x.textContent),
    viewOn: [...document.querySelectorAll('.jsa-view-btn.on')].map(x => x.getAttribute('aria-label')),
    stats: (() => { const s = document.querySelector('.jsa-stats'); return !!s && !s.hidden; })(),
    kpis: document.querySelectorAll('.jsa-kpi').length,
  }))()`);
  check('站点管理：默认落在全部站点，卡片视图列出所有站点',
    /站点/.test(siteOv.title) && siteOv.cards >= siteCount && /default/.test(siteOv.cardNames.join(' ')),
    `${siteOv.title} · ${siteOv.cards} 卡 · 视图 ${siteOv.viewOn.join('/')}`);
  check('站点管理：总览不再有重复的页面大标题，统计口径挂在统计区',
    siteOv.pageHead === 0 && /所有站点合计/.test(siteOv.statsCap),
    `${siteOv.pageHead} 个标题 · 「${siteOv.statsCap}」`);
  check('站点管理：默认就是卡片视图，卡片上有脚本/调用/库',
    siteOv.viewOn.includes('卡片视图')
      && ['脚本', '调用', '可访问的库'].every(k => siteOv.cardFacts.includes(k)),
    siteOv.viewOn.join('/') + ' | ' + siteOv.cardFacts.join('/'));
  check('站点管理：统计在总览层（所有站点合计），5 张 KPI',
    siteOv.stats === true && siteOv.kpis === 5, `${siteOv.kpis} 张 · 统计${siteOv.stats ? '显示' : '隐藏'}`);

  // 切到表格视图：原来的按站点分列调用数还在
  await cdp.eval(`[...document.querySelectorAll('.jsa-view-btn')].find(b => b.title === '表格视图').click()`);
  await sleep(350);
  const siteTbl = await cdp.eval(`(() => ({
    on: [...document.querySelectorAll('.jsa-view-btn.on')].map(x => x.getAttribute('aria-label')),
    cards: document.querySelectorAll('.jsa-site-cards .jsa-site-card').length,
    rows: document.querySelectorAll('.jsa-stable-sites .jsa-srow:not(.jsa-shead)').length,
    numCols: [...document.querySelectorAll('.jsa-stable-sites .jsa-shead .c-num')].map(x => x.textContent),
    numCells: document.querySelectorAll('.jsa-stable-sites .jsa-srow:not(.jsa-shead) .c-num').length,
  }))()`);
  check('站点管理：切表格后按站点分列调用数，卡片收起',
    siteTbl.on.includes('表格视图') && siteTbl.cards === 0 && siteTbl.rows >= siteCount
      && siteTbl.numCols.includes('调用') && siteTbl.numCells >= siteCount,
    siteTbl.on.join('/') + ' · ' + siteTbl.rows + ' 行 · ' + siteTbl.numCells + ' 格');
  // 切回卡片并记住：下面的点站点仍从卡片进入
  await cdp.eval(`[...document.querySelectorAll('.jsa-view-btn')].find(b => b.title === '卡片视图').click()`);
  await sleep(350);
  check('站点管理：能切回卡片视图',
    await cdp.eval(`document.querySelectorAll('.jsa-site-cards .jsa-site-card').length >= ${siteCount}`));

  // 点卡片 → 该站点的配置页（这里不该再出现全局统计）
  await cdp.eval(`document.querySelector('.jsa-site-card').click()`);
  await sleep(500);
  const d2 = await cdp.eval(`(() => {
    const cards = [...document.querySelectorAll('.jsa-home .jsa-card')];
    const stat = document.querySelector('.jsa-stats');
    return {
      name: (document.querySelector('.jsa-home-name') || {}).textContent || '',
      cards: cards.map(c => (c.querySelector('.jsa-card-k') || {}).textContent || ''),
      bindNote: (document.querySelector('.jsa-field-note') || {}).textContent || '',
      httpsNote: (document.querySelector('.jsa-note') || {}).textContent || '',
      dirPath: (document.querySelector('.jsa-card-path') || {}).textContent || '',
      iconEdit: !!document.querySelector('.jsa-editbtn[aria-label="内容管理"]'),
      renameBtn: [...document.querySelectorAll('.jsa-home-ops .btn')].some(b => b.textContent === '重命名'),
      srows: document.querySelectorAll('.jsa-home .jsa-srow').length,
      statsHidden: !stat || stat.hidden,
    };
  })()`);
  // 访问范围并进「远程访问」开关注脚，SSL 缩成一行说明：都不再单独占卡
  check('站点页：端口/访问控制卡 + 监听注脚 + HTTPS 说明',
    ['端口', '访问控制'].every(k => d2.cards.includes(k))
      && d2.bindNote.includes('监听') && d2.httpsNote.includes('HTTPS')
      && !d2.cards.includes('访问范围') && !d2.cards.includes('SSL / HTTPS'),
    d2.cards.join(' · ') + ' | ' + d2.bindNote + ' | ' + d2.httpsNote);
  check('站点页：不铺脚本表、头部有内容管理按钮', d2.srows === 0 && d2.iconEdit === true, d2.srows + ' 行');
  // v5：default 已是普通网站站点，重命名/克隆等站点操作对它开放；
  // 控制台专用站点不在 UI 里出现，所以这里看到的重命名按钮是正确行为。
  check('站点页：default 是普通站点，可重命名', d2.renameBtn === true);
  check('站点页：显示内容目录的真实路径',
    d2.cards.includes('内容目录') && d2.dirPath.length > 0, d2.dirPath);
  check('站点页：不显示全局统计（避免误读成这个站点的调用数）', d2.statsHidden === true);

  // 工作台：左栏站点列表 + 右边站点内容
  const siteWk = await cdp.eval(`({
    navShown: (() => { const n = document.getElementById('jsaNav'); return !!n && !n.classList.contains('off'); })(),
    navSites: document.querySelectorAll('#jsaNav .jsa-site').length,
    content: (document.querySelector('.jsa-home-name') || {}).textContent || '',
  })`);
  check('站点管理工作台：左边站点列表 + 右边站点内容',
    siteWk.navShown === true && siteWk.navSites >= siteCount && /default/.test(siteWk.content), JSON.stringify(siteWk));

  // 点铅笔 → 编辑页
  await cdp.eval(`document.querySelector('.jsa-editbtn[aria-label="内容管理"]').click()`);
  const opened = await waitFor(cdp,
    `!document.getElementById('jsfilePanel').classList.contains('hidden')`, '编辑页', 6000);
  await waitFor(cdp, `document.getElementById('jswTree') && document.getElementById('jswTree').children.length >= 1`,
    '文件树', 5000);
  const ed = await cdp.eval(`(() => ({
    tree: document.getElementById('jswTree') ? document.getElementById('jswTree').children.length : 0,
    tabs: document.querySelectorAll('.jsw-tab').length,
    title: (document.querySelector('#jsfilePanel .mon-title') || {}).textContent || '',
    back: !!document.getElementById('btnJSFileBack'),
  }))()`);
  check('站点主页：点内容管理进入编辑页', !!opened);
  check('JS 应用：编辑页左侧有文件', ed.tree >= 1, ed.tree + ' 项');
  check('编辑页：有「返回」按钮', ed.back === true);

  // 文件树分成两段：脚本（服务端执行）/ 静态文件（发给浏览器）
  const secs = await cdp.eval(`(() => ({
    titles: [...document.querySelectorAll('.jsw-sec-title')].map(x => x.textContent),
    hints: [...document.querySelectorAll('.jsw-sec-hint')].map(x => x.textContent),
  }))()`);
  check('编辑页：文件树分「脚本 / 静态文件」两段并说明谁执行',
    secs.titles.includes('脚本') && secs.titles.includes('静态文件')
    && /服务端执行/.test(secs.hints.join(' ')) && /发给浏览器/.test(secs.hints.join(' ')),
    secs.titles.join(' / '));

  // db.js 是库配置：列在文件树里、能打开能编辑，但「运行」置灰（不是接口脚本）
  const dbNode = await cdp.eval(`[...document.querySelectorAll('#jswTree .jsw-node.jsw-file')]
    .some(e => e.textContent.includes('db.js'))`);
  check('db.js：出现在编辑器文件树里', dbNode === true);
  // db.js 是站点级开关（allowDbs / 别名），放在脚本段最顶：连目录也在它后面。
  const dbFirst = await cdp.eval(`(() => {
    const sec = document.querySelectorAll('#jswTree .jsw-group-list')[0];
    const first = sec && sec.querySelector('.jsw-node');
    return { name: first ? first.textContent.trim() : '', file: !!(first && first.classList.contains('jsw-file')) };
  })()`);
  check('db.js：置顶在脚本段第一位（目录之前）',
    dbFirst.file && dbFirst.name.indexOf('db.js') >= 0, dbFirst.name);
  await cdp.eval(`jswOpen('db.js')`);
  await waitFor(cdp, `jsw.active === 'db.js'`, '打开 db.js', 5000);
  const dbState = await cdp.eval(`(() => ({
    src: (jswTab('db.js') && jswTab('db.js').cm ? jswTab('db.js').cm.getValue() : ''),
    head: document.getElementById('btnJSFileRun').disabled,
    meta: (document.querySelector('#jsfilePanel .jsw-meta') || {}).textContent || '',
  }))()`);
  // 第二个「运行」按钮现在在「运行结果」标签里（底部面板已移除），先建标签再取状态
  await cdp.eval(`jswEnsureResultTab()`);
  const dbRun2 = await cdp.eval(`(() => {
    const b = document.getElementById('btnJSFileRun2');
    return !b || b.disabled;
  })()`);
  check('db.js：可打开编辑，且两个「运行」按钮都置灰',
    /module\.exports/.test(dbState.src) && dbState.head === true && dbRun2 === true,
    'src=' + dbState.src.slice(0, 30) + ' head=' + dbState.head + ' run2=' + dbRun2);
  await cdp.eval(`jswCloseTab('db.js')`);

  // （链式补全的 UI 验证要真的打开一个文件，openScriptFile 在编辑页已打开时会卡住，
  //   这里不测；逻辑由 gojs-hint 的正则单测 + 手工确认覆盖。）
  // 这一段专门验「副站点」：只有两个及以上站点才有意义。作者本机有 blog，
  // 别人的机器可能只有 default —— 硬跑会在 find(...) 上抛 undefined.click()
  // 把后面的段落全带停，所以单站点时整段跳过。
  if (siteCount >= 2) {
    // 切到 blog：右侧要换成 blog 的数据，点「内容」进去也该是 blog 的文件
    await cdp.eval(`[...document.querySelectorAll('#jsaNav .jsa-site')].find(r => /blog/.test(r.textContent)).click()`);
    await sleep(400);
    const bd = await cdp.eval(`(() => ({
      name: (document.querySelector('.jsa-home-name') || {}).textContent || '',
      statsHidden: (() => { const el = document.querySelector('.jsa-stats'); return !el || el.hidden; })(),
      renameBtn: [...document.querySelectorAll('.jsa-home-ops .btn')].some(b => b.textContent === '重命名'),
    }))()`);
    check('站点页：副站点提供重命名按钮', bd.renameBtn === true);
    check('站点页：切到 blog 后不显示全局统计',
      /blog/.test(bd.name) && bd.statsHidden === true, bd.name + ' · 统计' + (bd.statsHidden ? '隐藏' : '仍在'));

    await cdp.eval(`document.querySelector('.jsa-editbtn[aria-label="内容管理"]').click()`);
    await waitFor(cdp, `!document.getElementById('jsfilePanel').classList.contains('hidden')`, '编辑页', 6000);
    await waitFor(cdp,
      `document.getElementById('jswTree') && document.getElementById('jswTree').textContent.indexOf('who') >= 0`,
      'blog 的文件树', 6000);
    const btree = await cdp.eval(`document.getElementById('jswTree') ? document.getElementById('jswTree').textContent : ''`);
    check('站点主页：点 blog 的内容管理进的是 blog 的文件（带 ?site=）',
      /who\.js/.test(btree) && !/topics/.test(btree),
      btree.replace(/\s+/g, ' ').trim().slice(0, 70));
    await cdp.eval(`document.getElementById('btnJSFileBack').click()`);
  }
  // 顶栏切换：Web 站点是全屏覆盖层，点总览 / 工作台必须能切走
  // （之前 goWork/goOverview 没管它，点了像没反应）
  await cdp.eval(`document.getElementById('btnOverview').click()`);
  await sleep(400);
  const ov = await cdp.eval(`document.getElementById('jsappPanel').classList.contains('hidden')`);
  check('顶栏：Web 站点里点「总览」能切走', ov === true, ov ? '已收起' : '还盖着');

  await go(cdp, '#jsapp');
  await waitFor(cdp, `!document.getElementById('jsappPanel').classList.contains('hidden')`, 'Web 站点');
  await cdp.eval(`document.getElementById('btnHome').click()`);
  await sleep(400);
  const wk = await cdp.eval(`document.getElementById('jsappPanel').classList.contains('hidden')`);
  check('顶栏：Web 站点里点「工作台」能切走', wk === true, wk ? '已收起' : '还盖着');

  // 站点概览 → 数据库概览：两个「概览」分属不同分组，互切不能哑
  await cdp.eval(`document.querySelector('#snTree [data-id="jsite"]').click()`);
  await sleep(800);
  await cdp.eval(`document.querySelector('#snTree [data-id="home"]').click()`);
  await sleep(700);
  const crossOv = await cdp.eval(`({
    home: !document.getElementById('homePanel').classList.contains('hidden'),
    jsapp: !document.getElementById('jsappPanel').classList.contains('hidden'),
  })`);
  check('左树：站点概览 → 数据库概览 能切过去',
    crossOv.home === true && crossOv.jsapp === false, JSON.stringify(crossOv));
}

async function segMonitor(cdp) {
  console.log('\n[监控]');
  await go(cdp, '#monitor');
  await waitFor(cdp, `!document.getElementById('monPanel').classList.contains('hidden')`, '监控页');
  const d = await cdp.eval(`(() => ({
    tabs: [...document.querySelectorAll('.mon-tab')].map(t => t.textContent.trim()),
    overflow: getComputedStyle(document.getElementById('monBody')).overflow,
    h: Math.round(document.getElementById('monBody').getBoundingClientRect().height),
  }))()`);
  check('监控：诊断页签在（慢 SQL / 慢事务 / 锁明细）',
    d.tabs.length >= 3 && d.tabs.some(t => /慢 SQL/.test(t)), d.tabs.join(' / '));
  check('监控：正文容器有高度（不是塌成 0）', d.h > 200, d.h + 'px');
}

async function segSettings(cdp) {
  console.log('\n[设置]');
  await go(cdp, '#settings');
  await waitFor(cdp, `document.querySelectorAll('.set-tab').length >= 1`, '设置页');
  const d = await cdp.eval(`(() => ({
    tabs: [...document.querySelectorAll('.set-tab')].map(t => t.textContent.trim()),
    panes: document.querySelectorAll('.set-pane').length,
  }))()`);
  check('设置：六组页签（连接/安全/性能/AI/外观/数据）',
    d.tabs.join('/') === '连接/安全/性能/AI/外观/数据', d.tabs.join('/'));
  check('设置：站点页签已移出', !d.tabs.includes('站点'));
}

/* ---------- 主流程 ---------- */

(async () => {
  const only = (process.argv[2] || 'all').split(',').map(s => s.trim()).filter(Boolean);
  const want = seg => only.includes('all') || only.includes(seg);

  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'godb-smoke-'));
  const chrome = spawn(CHROME, [
    '--headless=new', '--disable-gpu', '--hide-scrollbars',
    '--window-size=1500,950',
    '--remote-debugging-port=' + PORT,
    '--user-data-dir=' + dir,
    'about:blank',
  ], { stdio: 'ignore' });

  const t0 = Date.now();
  try {
    await waitPort();
    const tabs = await get('/json/list');
    const page = tabs.find(t => t.type === 'page');
    const cdp = await connect(page.webSocketDebuggerUrl);
    await cdp.send('Page.enable');
    await cdp.send('Runtime.enable');

    if (want('overview')) await segOverview(cdp);
    if (want('jsapp')) await segJsapp(cdp);
    if (want('monitor')) await segMonitor(cdp);
    if (want('settings')) await segSettings(cdp);

    cdp.close();
  } catch (e) {
    console.log('\n脚本出错: ' + e.message);
    fail++;
  } finally {
    try { chrome.kill(); } catch (e) { /* 忽略 */ }
    try { fs.rmSync(dir, { recursive: true, force: true }); } catch (e) { /* 忽略 */ }
  }

  const sec = ((Date.now() - t0) / 1000).toFixed(1);
  console.log('\n' + pass + '/' + (pass + fail) + ' 通过 · ' + sec + 's' + (only.includes('all') ? '' : ' · segments: ' + only.join(',')));
  if (fail) { console.log('失败: ' + fails.join(' | ')); process.exitCode = 1; }
})();

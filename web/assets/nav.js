/* 全局左树：IIS「连接」树形态 —— 一条树看穿所有功能。
   和面板之间是「路由 + 高亮」的关系，它不碰任何业务：
   点节点只调现有的 open 函数；高亮靠定期看哪个面板可见。
   不用点击事件同步，是因为顶栏按钮、深链、Esc 都能切视图，
   一处漏了就不同步；轮询 250ms 的开销可以忽略。 */
(function () {
  const NAV = document.getElementById('shellNav');
  const TREE = document.getElementById('snTree');
  if (!NAV || !TREE) return;

  let sites = [];

  function item(label, opts) {
    const d = document.createElement('div');
    d.className = 'sn-item' + (opts.group ? ' sn-group' : '') + (opts.add ? ' sn-add' : '');
    d.textContent = label;
    d.dataset.id = opts.id || '';
    if (opts.title) d.title = opts.title;
    d.addEventListener('click', opts.run);
    return d;
  }

  function build(list) {
    sites = list;
    TREE.textContent = '';
    TREE.appendChild(item('概览', { id: 'home', run: () => window.openHome && window.openHome() }));
    TREE.appendChild(item('工作台', { id: 'work', run: () => window.goWork && window.goWork() }));
    TREE.appendChild(item('监控', {
      id: 'mon', group: true,
      run: () => window.openMonitorPage ? window.openMonitorPage('overview')
        : (window.toggleMonitor && window.toggleMonitor(true)),
    }));

    const monList = [
      ['概览', 'overview'],
      ['诊断', 'diag'],
      ['存储', 'storage'],
      ['空间地图', 'map'],
      ['基准', 'bench'],
    ];
    const monSub = document.createElement('div');
    monSub.className = 'sn-sub';
    for (const [label, page] of monList) {
      monSub.appendChild(item(label, {
        id: 'mon:' + page,
        run: () => window.openMonitorPage && window.openMonitorPage(page),
      }));
    }
    TREE.appendChild(monSub);

    TREE.appendChild(item('模型图', { id: 'er', run: () => window.toggleER && window.toggleER(true) }));

    TREE.appendChild(item('Web 站点', {
      id: 'jsapp', group: true,
      run: () => window.openJSApp && window.openJSApp(),
    }));

    const sub = document.createElement('div');
    sub.className = 'sn-sub';
    if (!list.length) {
      sub.appendChild(item('（没有站点）', { add: true, run: () => {} }));
    }
    for (const s of list) {
      sub.appendChild(item(s.name, {
        id: 'site:' + s.name,
        title: (s.addr || '') + (s.running ? '' : ' · 未运行') + (s.main ? ' · 主站点' : ''),
        run: () => {
          if (window.openJSAppSite) window.openJSAppSite(s.name);
          else if (window.openJSApp) window.openJSApp();
        },
      }));
    }
    TREE.appendChild(sub);

    TREE.appendChild(item('设置', { id: 'settings', run: () => window.openSettings && window.openSettings() }));
    sync();
  }

  function loadSites() {
    fetch('/api/sites')
      .then((r) => r.json())
      .then((d) => build((d && d.sites) || []))
      .catch(() => build([]));
  }

  const vis = (id) => {
    const el = document.getElementById(id);
    return !!el && !el.classList.contains('hidden');
  };

  // 当前监控页：看哪个 .mon-nav-tab 是 on，比另存一份状态可靠
  function monCurrentPage() {
    const b = document.querySelector('#monNav .mon-nav-tab.on');
    return b ? b.dataset.page : '';
  }

  // 覆盖层优先：监控 / 模型图 / 设置 / Web 站点 打开时，总览可能还亮着
  // （它是落地页，没被显式关掉），按「home 优先」判断会一直报 home。
  function currentId() {
    if (vis('jsfilePanel')) return 'jsfile';
    if (vis('monPanel')) return 'mon';
    if (vis('erPanel')) return 'er';
    if (vis('settingsPanel')) return 'settings';
    if (vis('jsappPanel')) return 'jsapp';
    if (vis('homePanel')) return 'home';
    return 'work';
  }

  function sync() {
    const cur = currentId();
    // 总览（大屏）、模型图（画布）、编辑页都要满宽：树占 196px，
    // 模型图上屏幕就是画布，少这 196 会挤掉右侧列，坐标也全得重算。
    const show = cur !== 'home' && cur !== 'er' && !vis('jsfilePanel');
    const want = show ? 'on' : 'off';
    if (document.body.dataset.nav !== want) document.body.dataset.nav = want;

    const site = window.jsappSite && window.jsappSite();
    const monPage = cur === 'mon' ? monCurrentPage() : '';
    for (const el of TREE.querySelectorAll('.sn-item')) {
      const id = el.dataset.id || '';
      let on = id === cur;
      if (cur === 'jsapp' && site && id === 'site:' + site) on = true;
      if (cur === 'mon' && monPage && id === 'mon:' + monPage) on = true;
      el.classList.toggle('on', on);
    }
    // 父节点在有子项选中时也保持「亮」，否则看不出自己在哪一支
    const monGroup = TREE.querySelector('[data-id="mon"]');
    if (monGroup) monGroup.classList.toggle('on', cur === 'mon');
    const jsGroup = TREE.querySelector('[data-id="jsapp"]');
    if (jsGroup) jsGroup.classList.toggle('on', cur === 'jsapp');
  }

  setInterval(sync, 250);
  sync();
  loadSites();

  // 站点增删后刷新树（sites_api 那边改完就 dispatch 一下）
  window.addEventListener('godb:sites-changed', loadSites);
  window.shellNavReload = loadSites;
})();

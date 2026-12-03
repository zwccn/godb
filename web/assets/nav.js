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
    TREE.appendChild(item('监控', { id: 'mon', run: () => window.toggleMonitor && window.toggleMonitor(true) }));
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

  function currentId() {
    if (vis('homePanel')) return 'home';
    if (vis('monPanel')) return 'mon';
    if (vis('erPanel')) return 'er';
    if (vis('settingsPanel')) return 'settings';
    if (vis('jsappPanel')) return 'jsapp';
    return 'work';
  }

  function sync() {
    const cur = currentId();
    // 总览和编辑页要满宽：总览是大屏，编辑页要留出编辑器宽度
    const show = cur !== 'home' && !vis('jsfilePanel');
    const want = show ? 'on' : 'off';
    if (document.body.dataset.nav !== want) document.body.dataset.nav = want;

    const site = window.jsappSite && window.jsappSite();
    for (const el of TREE.querySelectorAll('.sn-item')) {
      const id = el.dataset.id || '';
      let on = id === cur;
      if (cur === 'jsapp' && site && id === 'site:' + site) on = true;
      el.classList.toggle('on', on);
    }
  }

  setInterval(sync, 250);
  sync();
  loadSites();

  // 站点增删后刷新树（sites_api 那边改完就 dispatch 一下）
  window.addEventListener('godb:sites-changed', loadSites);
  window.shellNavReload = loadSites;
})();

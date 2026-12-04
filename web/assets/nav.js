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

  /* 折叠状态存在 localStorage 里：树是每次进页面重建的，不记的话刷新一下
     就全展开，用户刚收起来的那组又弹回来。 */
  const COLLAPSE_KEY = 'godb-nav-collapsed';
  let collapsed = {};
  try { collapsed = JSON.parse(localStorage.getItem(COLLAPSE_KEY) || '{}') || {}; } catch (e) { collapsed = {}; }
  const saveCollapse = () => {
    try { localStorage.setItem(COLLAPSE_KEY, JSON.stringify(collapsed)); } catch (e) { /* 无痕模式写不了，忽略 */ }
  };

  // 折起来 / 展开：分组标题的下一个兄弟就是它的 .sn-sub
  function toggleGroup(head, id) {
    const sub = head.nextElementSibling;
    if (!sub || !sub.classList.contains('sn-sub')) return;
    const want = !sub.classList.contains('sn-hidden');
    sub.classList.toggle('sn-hidden', want);
    head.classList.toggle('sn-collapsed', want);
    head.setAttribute('aria-expanded', want ? 'false' : 'true');
    if (id) { collapsed[id] = want; saveCollapse(); }
  }

  function item(label, opts) {
    const d = document.createElement('div');
    d.className = 'sn-item' + (opts.group ? ' sn-group' : '') + (opts.add ? ' sn-add' : '');
    d.textContent = label;
    d.dataset.id = opts.id || '';
    if (opts.title) d.title = opts.title;
    if (opts.run) d.addEventListener('click', opts.run);
    else if (opts.group) {
      // 分组头现在可点：点了收/展开它下面那串。箭头由 CSS 画。
      d.classList.add('sn-toggle');
      d.setAttribute('role', 'button');
      d.tabIndex = 0;
      d.setAttribute('aria-expanded', collapsed[opts.id] ? 'false' : 'true');
      if (collapsed[opts.id]) d.classList.add('sn-collapsed');
      d.addEventListener('click', () => toggleGroup(d, opts.id));
      d.addEventListener('keydown', (ev) => {
        if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); toggleGroup(d, opts.id); }
      });
    }
    return d;
  }

  function build(list) {
    sites = list;
    TREE.textContent = '';

    /* 数据库管理：概览 / 工作台 / 监控 / 模型图。
       概览放在这儿而不是顶级：它那一屏讲的全是库的事（排队、锁、QPS、存储），
       和「站点管理」并列在顶级反而像另一类东西。
       监控不展开子项 —— 页内已有五个页签，树里再列一遍等于两套导航。 */
    TREE.appendChild(item('数据库管理', {
      id: 'db', group: true,
      title: '概览 · 工作台 · 监控 · 模型图',
    }));
    const dbSub = document.createElement('div');
    dbSub.className = 'sn-sub';
    dbSub.appendChild(item('概览', { id: 'home', run: () => window.openHome && window.openHome() }));
    dbSub.appendChild(item('工作台', { id: 'work', run: () => window.goWork && window.goWork() }));
    dbSub.appendChild(item('监控', {
      id: 'mon',
      run: () => window.openMonitorPage ? window.openMonitorPage('overview')
        : (window.toggleMonitor && window.toggleMonitor(true)),
    }));
    dbSub.appendChild(item('模型图', { id: 'er', run: () => window.toggleER && window.toggleER(true) }));
    TREE.appendChild(dbSub);

    /* 站点管理：展开就是站点列表（站点是要频繁切的对象，多一层反而好找） */
    TREE.appendChild(item('站点管理', {
      id: 'jsapp', group: true,
      title: '站点、脚本与编辑',
    }));
    const sub = document.createElement('div');
    sub.className = 'sn-sub';
    sub.appendChild(item('概览', {
      id: 'jsite',
      title: '全部站点与运行统计',
      run: () => window.openJSAppOverview && window.openJSAppOverview(),
    }));
    sub.appendChild(item('工作台', {
      id: 'jswork',
      title: '左边站点列表，右边该站点的内容',
      run: () => window.openJSAppWork && window.openJSAppWork(),
    }));
    /* 站点名不再列在树上：它们已经由「工作台」左栏负责（那一栏还带「新增站点」）。
       树里再列一遍就是同一份清单出现两次，而且站点一多，树会长得没法看。 */
    TREE.appendChild(sub);

    TREE.appendChild(item('设置', { id: 'settings', run: () => window.openSettings && window.openSettings() }));

    // 恢复上次的折叠状态：两组的 sub 现在都挂上了
    for (const head of TREE.querySelectorAll('.sn-group.sn-toggle')) {
      if (!collapsed[head.dataset.id]) continue;
      const sib = head.nextElementSibling;
      if (sib && sib.classList.contains('sn-sub')) sib.classList.add('sn-hidden');
    }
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
    // 树全程常驻：连编辑页也不收。从树点进站点、再到内容，树一消失就
    // 回不去（只能先关编辑页），用户会以为导航坏了。
    const show = true;
    const want = show ? 'on' : 'off';
    if (document.body.dataset.nav !== want) document.body.dataset.nav = want;

    const site = window.jsappSite && window.jsappSite();
    // 编辑页也算「站点管理」这一支：否则进到编辑页，树上一个都不亮，
    // 看不出自己在哪个站点里。
    const inJs = cur === 'jsapp' || cur === 'jsfile';
    for (const el of TREE.querySelectorAll('.sn-item')) {
      const id = el.dataset.id || '';
      let on = id === cur;
      // 站点管理底下只有两项：概览（没选中站点时）和工作台（选中了站点）。
      // 站点名已经不列在树上了，所以不再按 site:<名字> 找节点。
      if (inJs && site && id === 'jswork') on = true;
      if (cur === 'jsapp' && !site && id === 'jsite') on = true;
      el.classList.toggle('on', on);
    }
    // 分组：只要落在它这一支里就标主色（不加底色，真正位置交给子项背景）
    const dbGroup = TREE.querySelector('[data-id="db"]');
    if (dbGroup) dbGroup.classList.toggle('on',
      cur === 'home' || cur === 'work' || cur === 'mon' || cur === 'er');
    const jsGroup = TREE.querySelector('[data-id="jsapp"]');
    if (jsGroup) jsGroup.classList.toggle('on', inJs);
  }

  setInterval(sync, 250);
  sync();
  loadSites();

  // 站点增删后刷新树（sites_api 那边改完就 dispatch 一下）
  window.addEventListener('godb:sites-changed', loadSites);
  window.shellNavReload = loadSites;
})();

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
    // 分组只是分类标题，不绑事件也不给手型 —— 点了没反应比能点更明确
    if (opts.run) d.addEventListener('click', opts.run);
    else if (opts.group) d.classList.add('sn-static');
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
    if (!list.length) {
      sub.appendChild(item('（没有站点）', { add: true, run: () => {} }));
    }
    for (const st of list) {
      sub.appendChild(item(st.name, {
        id: 'site:' + st.name,
        title: (st.addr || '') + (st.running ? '' : ' · 未运行') + (st.main ? ' · 主站点' : ''),
        run: () => {
          if (window.openJSAppSite) window.openJSAppSite(st.name);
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
      if (inJs && site && id === 'site:' + site) on = true;
      // 站点管理底下的「概览」：打开它但没选中具体站点时亮它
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

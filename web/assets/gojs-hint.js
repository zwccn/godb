// gojs 的补全。
//
// 数据来源分三块，全部由后端给（`GET /api/jsapp/file` 的 `hint` 与 `symbols`）：
//
//   1. 内置全局与它们的成员  → hint.globals（和后端源码一起测，防漂）
//   2. 关键字                → hint.keywords
//   3. 当前文件的名字        → symbols.decls（let/const 声明、解构出来的名字）
//   4. require 到的模块导出  → modules[].exports（打在 `fmt.` 后面才有意义）
//
// 刻意不做的事：猜类型、跨三层模块解析、把 `.` 后面算成别的东西。
// 补全给错名字比不给更糟 —— 用户照着写，运行时报"没有这个方法"。
(function () {
  'use strict';

  const state = {
    globals: [],        // [{name, kind, sig, members:[{name,sig}]}]
    keywords: [],
    byName: new Map(),  // name -> hintGlobal
    decls: [],          // 当前文件顶层符号
    modules: [],        // require 解析结果
    vars: {},           // 变量名 → {table, source, columns:[{name,type,notNull}]}
    tables: [],         // 本库所有表名（注解里补全用）
    schemas: {},        // 表名 → 列（lambda 参数补全用）
    chains: {},         // 变量名 → 表名（const q = db.table.emp / db.from("emp")）
    queryMembers: [],   // 链式构造器的方法（db.table.表名. 之后补什么）
    // 多库：db.js 里 db1 = from("shop") 登记的别名。
    // db.db1 是另一个库的句柄，表和列都要按那个库给，不能拿默认库的凑数。
    links: {},          // 别名 → 库名（db. 之后列出来）
    linkTables: {},     // 别名 → 该库的表名（db.db1.table. / db.db1.from(" 之后）
    linkSchemas: {},    // 别名 → 表 → 列（lambda 参数补全用）
    dbNames: [],        // 这个站点能用的库名（db.dbs. 之后列出来）
  };

  const KIND_NOTE = { fn: '函数', object: '对象', value: '变量' };

  function configure(payload) {
    if (!payload) return;
    state.globals = payload.globals || [];
    state.keywords = payload.keywords || [];
    state.queryMembers = payload.queryMembers || [];
    state.dbNames = payload.dbs || [];
    state.byName = new Map();
    state.globals.forEach((g) => state.byName.set(g.name, g));
  }

  // setFile 换一份文件：清掉上一个文件的符号，避免补全给出"别的文件里的名字"
  function setFile(view) {
    state.decls = (view && view.symbols && view.symbols.decls) || [];
    state.modules = (view && view.modules) || [];
    state.vars = (view && view.vars) || {};
    state.tables = (view && view.tables) || [];
    state.schemas = (view && view.schemas) || {};
    state.chains = (view && view.chains) || {};
    state.links = (view && view.links) || {};
    state.linkTables = (view && view.linkTables) || {};
    state.linkSchemas = (view && view.linkSchemas) || {};
  }

  // ---- 多库（别名句柄）----
  //
  // 别名的表/列和默认库分开存：两个库里可能有同名表，列还不一样，
  // 混在一起补出来就是错的。
  function tablesOf(alias) {
    return alias ? (state.linkTables[alias] || []) : state.tables;
  }

  // schemaFor 按"链条键"取列：默认库是 "表名"，别名库是 "别名:表名"。
  function schemaFor(key) {
    if (!key) return null;
    const s = String(key);
    const at = s.indexOf(':');
    if (at < 0) return state.schemas[s] || null;
    const alias = s.slice(0, at);
    const table = s.slice(at + 1);
    const m = state.linkSchemas[alias];
    return (m && m[table]) || null;
  }

  // chainKeys 把 chains 里的值拆成"每个 lambda 参数对应的 schema 键"。
  // 值的形状：`表` / `别名:表` / `表1+表2` / `别名:表1+表2`。
  // 两表必须拆开：第一个参数对第一张表，第二个对第二张，混着给会补出别人的列。
  function chainKeys(key) {
    if (!key) return [];
    const s = String(key);
    const at = s.indexOf(':');
    const alias = at < 0 ? '' : s.slice(0, at);
    const rest = at < 0 ? s : s.slice(at + 1);
    return rest.split('+').map((t) => (alias ? alias + ':' + t : t));
  }

  // CHAIN_METHODS 是链式构造器上会接 lambda 的方法（也带上终端方法，
  // 这样 `q.where(...).one()` 之后也能认出这条链是哪张表）。
  const CHAIN_METHODS = 'where|orWhere|groupBy|having|sum|avg|min|max|select|orderBy|leftJoin|page|all|one|count|exists';
  const CHAIN_CALL_RE = new RegExp('([A-Za-z_$][\\w$]*)\\.(?:' + CHAIN_METHODS + ')\\s*\\(', 'g');

  // lastChainCall 找出 text 里最后一个「变量.方法(」——变量必须是 chains 里登记过的。
  // 为什么不匹配整段参数：`where((e) => e.` 的参数里本身就有括号，用 `[^()]*`
  // 收尾会把最常见的写法整条漏掉。这里只认调用点，参数怎么嵌套都不影响。
  function lastChainCall(text) {
    const re = CHAIN_CALL_RE;
    re.lastIndex = 0;
    let m;
    let last = null;
    while ((m = re.exec(text))) {
      if (state.chains[m[1]]) {
        last = { idx: m.index, key: state.chains[m[1]], after: text.slice(m.index + m[0].length) };
      }
    }
    return last;
  }

  // shapeOf 返回"这个变量装的是哪张表的哪些列"。
  //
  // 来源有两个：用户写的 @type 注解，或者后端从 SQL 里看出来的形状。
  // 前端不区分 —— 两者都是"这是一个行数组"。
  function shapeOf(name) {
    if (!name) return null;
    return state.vars[name] || null;
  }

  // columnItems 把这个变量的列变成补全项。note 里带类型（含是否可空），
  // 因为"这列是 numeric 所以拿到的是字符串"这件事在写代码时最需要被提醒。
  function columnItems(varName) {
    const shape = shapeOf(varName);
    if (!shape || !shape.columns) return null;
    return shape.columns.map((c) => makeItem(c.name, c.type + (c.notNull ? '' : ' · 可空'), 'value'));
  }

  // describe 给悬停用：描述一个全局或它的成员。
  // 返回 null 表示"不认识"，调用方就不弹提示 —— 宁可没有，也别编。
  function describe(owner, member) {
    if (!owner) return null;
    const g = state.byName.get(owner);
    if (!g) {
      // 行数组：悬停变量本身时说明它是什么、以及这个形状是怎么来的
      const shape = shapeOf(owner);
      if (shape && !member) {
        let note = '行数组 · ';
        if (!shape.table) {
          note += '自定义类型（as 标注）';
        } else {
          note += '表 ' + shape.table;
          if (shape.source === 'inferred') note += '（从 SQL 看出来）';
          else if (shape.source === 'as') note += '（as 标注）';
          else note += '（注解）';
        }
        return { name: owner, sig: '', note: note };
      }
      // 模块变量：`fmt.money` 这种
      const mod = state.modules.find((m) => m.module === owner);
      if (!mod) return null;
      if (!member) {
        return { name: owner, sig: '', note: '模块 ' + (mod.file || mod.spec) };
      }
      const e = (mod.exports || []).find((x) => x.name === member);
      if (!e) return null;
      const sig = e.params && e.params.length ? '(' + e.params.join(', ') + ')' : '';
      return { name: member, sig: sig, note: '来自 ' + (mod.file || mod.spec) };
    }
    if (!member) {
      return { name: g.name, sig: g.sig || '', note: KIND_NOTE[g.kind] || '' };
    }
    const m = (g.members || []).find((x) => x.name === member);
    if (!m) return null;
    return { name: m.name, sig: m.sig || '', note: g.name + '.' + m.name };
  }

  // lookupColumn 给悬停用：这个变量的某一列是什么类型。
  function lookupColumn(varName, colName) {
    const shape = shapeOf(varName);
    if (!shape || !shape.columns) return null;
    const c = shape.columns.find((x) => x.name.toLowerCase() === (colName || '').toLowerCase());
    if (!c) return null;
    return { name: c.name, type: c.type, notNull: c.notNull, table: shape.table };
  }

  function wordAt(cm, cur) {
    const line = cm.getLine(cur.line) || '';
    const before = line.slice(0, cur.ch);
    const m = /[A-Za-z_$][\w$]*$/.exec(before);
    return m ? m[0] : '';
  }

  // lambdaColumns 处理 `.where((e) => e.` 这种：e 是哪张表？
  //
  // 依据只有两条，都在源码里写着：前面最近的 `db.from("表"[, "表2"])`，
  // 以及它后面最近的箭头函数参数表。按位置对应 —— 第一个参数是第一张表，
  // 第二个是第二张表。不做跨变量追踪（不认 `const q = db.from(...)` 之后再 `q.where`），
  // 那种情况补不出来就不补，宁缺勿错。
  // arrowParams 从一段源码里找**最后一个**箭头函数的参数表。
  // 三种写法都要认：`(e) =>`、`(a, b, c) =>`、以及单参数省略括号的 `e =>`
  // （源码里常写成 `select(x=>x.title)`，带括号的正则会整个漏掉）。
  // 参数按位置对应表：第 1 个参数 → 第 1 张表，依次类推（支持三表以上的全参 lambda）。
  function arrowParams(seg) {
    const ident = '[A-Za-z_$][\\w$]*';
    // 带括号：`(a, b, c) =>`，捕获整串参数名，后面统一拆
    const reParen = new RegExp('\\(\\s*(' + ident + '(?:\\s*,\\s*' + ident + ')*)\\s*\\)\\s*=>', 'g');
    let m;
    let last = null;
    while ((m = reParen.exec(seg))) last = m;
    if (last) return last[1].split(',').map((s) => s.trim()).filter(Boolean);
    // 不带括号的单参数：`e =>`
    const reBare = new RegExp('(' + ident + ')\\s*=>', 'g');
    let b;
    let lastBare = null;
    while ((b = reBare.exec(seg))) lastBare = b;
    return lastBare ? [lastBare[1]] : null;
  }

  // lambdaTableOf 回答"这个名字是哪个 lambda 的参数、它绑到哪张表"。
  // 候选来源有三个，全部来自源码：变量链（chains）、`db.table.X`、`db.from(...)`。
  // 取**离光标最近**的那个 —— 一个文件里有多条链/多张表时，只按"前面最近的
  // db.from"猜会把别人的表认成自己的，补出来的列看着对、其实是错的。
  function lambdaTableOf(cm, cur, owner) {
    if (!owner) return null;
    const text = cm.getRange({ line: Math.max(0, cur.line - 20), ch: 0 }, cur);

    const cands = [];
    // 1) 变量链：`const q = db.table.emp; q.where((e) => e.`
    //    变量 → 表的映射由后端给（chains），这里只看光标所在的那个方法调用。
    const call = lastChainCall(text);
    if (call) cands.push({ idx: call.idx, keys: chainKeys(call.key), after: call.after });

    // 2) `db.table.employees.where((e) => e.` —— 表名就在源码里，最可靠
    const reTbl = /db\s*\.\s*(?:([A-Za-z_$][\w$]*)\s*\.\s*)?table\s*\.\s*([A-Za-z_$][\w$]*)/g;
    let m;
    while ((m = reTbl.exec(text))) {
      const key = m[1] ? m[1] + ':' + m[2] : m[2];
      cands.push({ idx: m.index, keys: [key], after: text.slice(m.index + m[0].length) });
    }

    // 3) `db.from("employees").where((e) => e.` —— 退而求其次；多表时按位置取全部表
    const reFrom = /db\s*\.\s*(?:([A-Za-z_$][\w$]*)\s*\.\s*)?from\s*\(/g;
    let f;
    while ((f = reFrom.exec(text))) {
      // 从 from( 之后把连续的字符串字面量取出来（"a", "b", "c"…，支持三表以上）
      const inside = text.slice(f.index + f[0].length);
      const names = [];
      // 表名后允许：逗号（继续下一个）、右括号（from 结束）、行尾
      const reItem = /^\s*"([^"]+)"\s*(,|\)|$)/;
      let rest = inside;
      let item;
      while ((item = reItem.exec(rest))) {
        names.push(item[1]);
        if (item[2] !== ',') break;
        rest = rest.slice(item[0].length); // 吃掉 "名字" 和逗号，继续下一个
      }
      if (!names.length) continue;
      const keys = names.map((t) => (f[1] ? f[1] + ':' + t : t));
      cands.push({ idx: f.index, keys: keys, after: text.slice(f.index + f[0].length) });
    }

    let best = null;
    cands.forEach((c) => { if (!best || c.idx >= best.idx) best = c; });
    if (!best) return null;
    const params = arrowParams(best.after);
    if (!params) return null;
    const idx = params.indexOf(owner);
    if (idx < 0) return null;
    const key = best.keys[idx] || best.keys[0];
    const cols = schemaFor(key);
    if (!cols || !cols.length) return null;
    return { table: String(key).split(':').pop(), columns: cols };
  }

  function lambdaColumns(cm, cur, owner) {
    const hit = lambdaTableOf(cm, cur, owner);
    if (!hit) return null;
    return hit.columns.map((c) => makeItem(c.name, c.type + (c.notNull ? '' : ' · 可空'), 'value'));
  }

  // tableColumnsIn 从一段源码里认出"这条链查的是哪张表"，返回那一行的列补全项。
  // 和 lambda 参数同一套判据，取离光标最近的：变量链（chains）> db.table.X > db.from("X")。
  // 两表 join 不猜（toList() 返回 [{表: 行}]，字段是哪张表要看键名）。
  function tableColumnsIn(text) {
    let best = null;
    // 变量链优先的写法：`const q = db.from("emp"); ... q.where(...).one()`。
    // 只按"有没有 db.from"认，会把同一个文件里另一条链的表算成自己的。
    const call = lastChainCall(text);
    if (call) best = { idx: call.idx, key: chainKeys(call.key)[0] };

    const reTbl = /db\s*\.\s*(?:([A-Za-z_$][\w$]*)\s*\.\s*)?table\s*\.\s*([A-Za-z_$][\w$]*)/g;
    let m;
    while ((m = reTbl.exec(text))) {
      if (!best || m.index > best.idx) {
        best = { idx: m.index, key: m[1] ? m[1] + ':' + m[2] : m[2] };
      }
    }
    const reFrom = /db\s*\.\s*(?:([A-Za-z_$][\w$]*)\s*\.\s*)?from\s*\(\s*"([^"]+)"/g;
    let f;
    while ((f = reFrom.exec(text))) {
      if (!best || f.index > best.idx) {
        best = { idx: f.index, key: f[1] ? f[1] + ':' + f[2] : f[2] };
      }
    }
    // 链写在变量上，这段里没有 db.table/db.from —— 靠变量 → 表认回来。
    if (!best) {
      const reVar = /([A-Za-z_$][\w$]*)\s*\.\s*one\s*\(\s*\)/g;
      let lastVar = null;
      while ((m = reVar.exec(text))) lastVar = m;
      const key = lastVar && state.chains[lastVar[1]];
      if (!key) return null;
      const cols = schemaFor(chainKeys(key)[0]);
      return cols && cols.length ? cols.map(colItem) : null;
    }
    const cols = schemaFor(best.key);
    if (!cols || !cols.length) return null;
    return cols.map(colItem);
  }

  function colItem(c) {
    return makeItem(c.name, c.type + (c.notNull ? '' : ' · 可空'), 'value');
  }

  // rowColumnsOf 处理 `.one().` 之后补列：one() 是终端方法，返回某张表的一行
  // （或 null），不是构造器。认不出表就返回 null —— 弹一串全局名字只会插错东西。
  function rowColumnsOf(cm, cur) {
    return tableColumnsIn(cm.getRange({ line: Math.max(0, cur.line - 20), ch: 0 }, cur));
  }

  // rowColumnsForOwner 处理 `const row = db.table.emp.one(); row.` 这种：
  // 变量接的是 one() 的结果，而不是构造器本身（chains 那套管不到）。
  // 只认赋值表达式里确实写了 one() 且能看出表的情况，别的赋值一律不猜。
  function rowColumnsForOwner(cm, cur, owner) {
    const esc = owner.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const text = cm.getRange({ line: Math.max(0, cur.line - 20), ch: 0 }, cur);
    const re = new RegExp('(?:const|let|var)\\s+' + esc + '\\s*=\\s*([^;\\n]*\\.one\\s*\\(\\s*\\))', 'g');
    let m;
    let last = null;
    while ((m = re.exec(text))) last = m;
    return last ? tableColumnsIn(last[1]) : null;
  }

  // lambdaInfo 给悬停用：e 本身说明它是哪个参数；e.salary 说明是哪张表的哪一列。
  function lambdaInfo(cm, cur, owner, member) {
    const hit = lambdaTableOf(cm, cur, owner);
    if (!hit) return null;
    if (!member) {
      return {
        name: owner,
        sig: '',
        note: 'lambda 参数 · 表 ' + hit.table + '（' + hit.columns.length + ' 列）',
      };
    }
    const want = String(member).toLowerCase();
    const c = hit.columns.find((x) => x.name.toLowerCase() === want);
    if (!c) return null;
    return { name: c.name, sig: c.type, note: '列 · 表 ' + hit.table + (c.notNull ? '' : ' · 可空') };
  }

  // ownerOfDot 认出 `obj.` 或 `obj.pre` 里的 obj
  function ownerOfDot(cm, cur) {
    const line = cm.getLine(cur.line) || '';
    const before = line.slice(0, cur.ch);
    const m = /([A-Za-z_$][\w$]*)\s*\.\s*(?:[A-Za-z_$][\w$]*)?$/.exec(before);
    return m ? m[1] : '';
  }

  /* ---- 链式补全：Request.Path. 之后点什么 ----
     补全数据原来只有「名字 + 签名」，没有类型，所以 `Request.` 能列出字段、
     `Path.` 之后就断了。这里做一层最朴素的推导：成员标了 type，就按它给方法；
     没标就不猜（给一串全局名字只会插错地方）。 */
  const STRING_METHODS = [
    ['length', '长度'],
    ['slice(start, end?)', '截取一段'],
    ['substring(start, end?)', '截取一段（不认负数）'],
    ['indexOf(s)', '-1 表示没有'],
    ['includes(s)', '包含吗'],
    ['startsWith(s)', '前缀'],
    ['endsWith(s)', '后缀'],
    ['split(sep)', '切成数组'],
    ['trim()', '去首尾空白'],
    ['toLowerCase()', '转小写'],
    ['toUpperCase()', '转大写'],
    ['replace(a, b)', '替换第一处'],
    ['replaceAll(a, b)', '替换全部'],
    ['charAt(i)', '第 i 个字符'],
    ['padStart(n, p)', '左补齐'],
    ['repeat(n)', '重复 n 次'],
  ];
  const NUMBER_METHODS = [
    ['toFixed(n)', '保留 n 位小数'],
    ['toString()', '转成字符串'],
  ];

  function memberTypeOf(ownerName, memberName) {
    const g = state.byName.get(ownerName);
    if (!g || !g.members) return '';
    const m = g.members.find((x) => x.name === memberName);
    return (m && m.type) || '';
  }

  function noteOf(item) {
    if (item.sig) return item.sig;
    return item.note || '';
  }

  function makeItem(text, note, kind) {
    return { text: text, displayText: text, note: note || '', kind: kind || 'value' };
  }

  // 成员的补全项：`db.` 之后只给成员名，插入时不会再带上 db.
  function memberItems(owner) {
    const g = state.byName.get(owner);
    if (g && g.members) {
      const items = g.members.map((m) => makeItem(m.name, m.sig || '', 'fn'));
      // `db.` 之后除了方法，还列出 db.js 里登记的别名（db1 → 库 shop）。
      // 别名插在方法后面：它们是"库"，和方法不是一个层级，但都得能看见。
      if (owner === 'db') {
        Object.keys(state.links).sort().forEach((a) => {
          items.push(makeItem(a, '库 ' + state.links[a], 'object'));
        });
      }
      return items;
    }
    // 模块变量：`const fmt = require("../lib/format")` → `fmt.` 给它的导出名
    const mod = state.modules.find((m) => m.module === owner && m.exports && m.exports.length);
    if (mod) {
      return mod.exports.map((e) => {
        const sig = e.params && e.params.length ? '(' + e.params.join(', ') + ')' : '';
        return makeItem(e.name, sig, e.kind);
      });
    }
    return null;
  }

  function scopeItems() {
    const out = [];
    state.globals.forEach((g) => {
      out.push(makeItem(g.name, g.sig || KIND_NOTE[g.kind] || '', g.kind));
    });
    state.decls.forEach((d) => {
      const sig = d.params && d.params.length ? '(' + d.params.join(', ') + ')' : '';
      out.push(makeItem(d.name, sig || KIND_NOTE[d.kind] || '变量', d.kind));
    });
    state.keywords.forEach((k) => out.push(makeItem(k, '关键字', 'keyword')));
    return out;
  }

  // filter 按前缀收窄：前缀命中的排前面，包含命中的排后面。
  // 不排序的话，`re` 会先出 Math.round 再出 require，用起来很别扭。
  function filter(items, word) {
    const w = (word || '').toLowerCase();
    if (!w) return items;
    const starts = [];
    const contains = [];
    items.forEach((it) => {
      const name = it.text.toLowerCase();
      if (name.startsWith(w)) starts.push(it);
      else if (name.indexOf(w) >= 0) contains.push(it);
    });
    return starts.concat(contains);
  }

  function build(items, word, from, cur) {
    const list = filter(items, word);
    if (!list.length) return null;
    const render = makeRender(word);
    list.forEach((it) => { it.render = render; });
    return { list: list.slice(0, 80), from: from, to: cur };
  }

  // 渲染和 SQL 编辑器一致：左边候选名、右边签名/说明，命中片段高亮。
  function makeRender(word) {
    return function (el, _data, cur) {
      el.textContent = '';
      const left = document.createElement('span');
      appendLabel(left, cur.displayText || cur.text, word);
      el.appendChild(left);
      const note = noteOf(cur);
      if (note) {
        const right = document.createElement('span');
        right.className = 'cm-hint-note';
        right.textContent = note;
        el.appendChild(right);
      }
    };
  }

  function appendLabel(box, label, word) {
    const w = (word || '').toLowerCase();
    const at = w ? label.toLowerCase().indexOf(w) : -1;
    if (at < 0) {
      box.textContent = label;
      return;
    }
    if (at > 0) box.appendChild(document.createTextNode(label.slice(0, at)));
    const hit = document.createElement('span');
    hit.className = 'cm-hint-hit';
    hit.textContent = label.slice(at, at + w.length);
    box.appendChild(hit);
    box.appendChild(document.createTextNode(label.slice(at + w.length)));
  }

  // inStringOrComment 判断光标是否在字符串/注释里。
  //
  // 在字符串里给人一堆 db/Response 候选是纯噪音：他正在写 SQL 或日志文案，
  // 补一个 dw 进去只会让文本更难读。CM 的 getTokenAt 已经把当前 token 的类型
  // 算好了（string / comment / string-2 …），直接用它，比自己扫引号可靠。
  function inStringOrComment(cm, cur) {
    if (typeof cm.getTokenAt !== 'function') return false;
    const tok = cm.getTokenAt(cur);
    const type = (tok && tok.type) || '';
    return type.indexOf('string') >= 0 || type.indexOf('comment') >= 0;
  }

  function complete(cm) {
    const cur = cm.getCursor();

    // 先看是不是在写 `@type {GojsSchema["…` —— 这里要给表名。
    // 必须放在下面的"注释里不补"之前：注解本身就是注释。
    const curLine = cm.getLine(cur.line) || '';
    const anno = /GojsSchema\s*\[\s*"([^"]*)$/.exec(curLine.slice(0, cur.ch));
    if (anno && state.tables.length) {
      const from = { line: cur.line, ch: cur.ch - anno[1].length };
      const items = state.tables.map((t) => makeItem(t, '表', 'value'));
      return build(items, anno[1], from, cur);
    }

    // `db.from("` / `db.old.from("` —— 正在写表名，给这个库的表。
    // 必须放在"字符串里不补"之前：这里本来就在字符串里。
    const fromStr = /db\s*\.\s*(?:([A-Za-z_$][\w$]*)\s*\.\s*)?from\s*\(\s*"([^"]*)$/.exec(curLine.slice(0, cur.ch));
    if (fromStr) {
      const alias = fromStr[1] || '';
      if (!alias || state.links[alias]) {
        const list = tablesOf(alias);
        if (list.length) {
          const at = { line: cur.line, ch: cur.ch - fromStr[2].length };
          const items = list.map((t) => makeItem(t, alias ? '表 · 库 ' + state.links[alias] : '表', 'value'));
          return build(items, fromStr[2], at, cur);
        }
      }
    }

    // 字符串与注释里不补全（唯一的例外是算了也没用，不如干脆不弹）
    if (inStringOrComment(cm, cur)) return null;
    const word = wordAt(cm, cur);
    const from = { line: cur.line, ch: cur.ch - word.length };

    // `rows[0].` → 按注解给这张表的列。
    // 这是最常用的一种：gojs 没有 for...of，写法基本是 rows[0] / rows[i]。
    const line = cm.getLine(cur.line) || '';
    const before = line.slice(0, cur.ch);
    const elem = /([A-Za-z_$][\w$]*)\s*\[[^\]]*\]\s*\.\s*(?:[A-Za-z_$][\w$]*)?$/.exec(before);
    if (elem) {
      const cols = columnItems(elem[1]);
      if (cols) return build(cols, word, from, cur);
      return null; // 没注解就不猜是"行"还是别的数组
    }

    // `db.table.` → 列表名（表名不用记，也不用写字符串）
    // 链式：Request.Path. → 第一个字段的类型决定第二段能点什么
    // 末尾那段可为空：刚敲完 `Request.Path.`、一个字母都还没输入时也要能提示
    const chain = /([A-Za-z_$][\w$]*)\s*\.\s*([A-Za-z_$][\w$]*)\s*\.\s*(?:[A-Za-z_$][\w$]*)?$/.exec(before);
    if (chain) {
      const ty = memberTypeOf(chain[1], chain[2]);
      const methods = ty === 'string' ? STRING_METHODS : (ty === 'number' ? NUMBER_METHODS : null);
      if (methods) {
        return build(methods.map((x) => makeItem(x[0], x[1], 'fn')), word, from, cur);
      }
    }

    // `db.dbs.` → 这个站点能用的库名（填进去就是库名字符串，可直接喂给 use）
    const dbEnum = /db\s*\.\s*dbs\s*\.\s*[A-Za-z_$]*$/.exec(before);
    if (dbEnum && state.dbNames.length) {
      return build(state.dbNames.map((n) => makeItem(n, '库', 'value')), word, from, cur);
    }

    // `db.old.table.` → 那个库的表名（别名的表和默认库分开给）
    const aliasTbl = /db\s*\.\s*([A-Za-z_$][\w$]*)\s*\.\s*table\s*\.\s*[A-Za-z_$]*$/.exec(before);
    if (aliasTbl && state.links[aliasTbl[1]]) {
      const list = tablesOf(aliasTbl[1]);
      if (list.length) {
        const note = '表 · 库 ' + state.links[aliasTbl[1]];
        return build(list.map((t) => makeItem(t, note, 'value')), word, from, cur);
      }
    }
    // `db.old.` → 和 `db.` 同一份方法表：别名句柄和 db 是同一种对象
    const aliasDot = /db\s*\.\s*([A-Za-z_$][\w$]*)\s*\.\s*[A-Za-z_$]*$/.exec(before);
    if (aliasDot && state.links[aliasDot[1]]) {
      const items = memberItems('db');
      if (items) return build(items, word, from, cur);
    }

    const owner = ownerOfDot(cm, cur);
    if (owner === 'table' && /db\.table\.[A-Za-z_$]*$/.test(before) && state.tables.length) {
      const items = state.tables.map((t) => makeItem(t, '表', 'value'));
      return build(items, word, from, cur);
    }
    // `db.table.articles.` / `db.db2.table.articles.` → 链式构造器的方法。
    // 表名这一层鼠标能补出来，但再点一下就断在通用 owner 逻辑里了
    // （owner=articles 会被当普通变量，查不到成员 → 返回 null）。
    // 这里认的是"db[.别名].table. + 表名 + 点"这一段，给出后端下发的方法表；
    // 表名必须在对应库的表里：默认库用 state.tables，别名用 tablesOf(别名)，
    // 避免把 `foo.bar.baz.` 也当成链式查询。
    const tblDot = /db\s*\.\s*(?:([A-Za-z_$][\w$]*)\s*\.\s*)?table\s*\.\s*([A-Za-z_$][\w$]*)\s*\.\s*(?:[A-Za-z_$][\w$]*)?$/.exec(before);
    if (tblDot && state.queryMembers.length) {
      const alias = tblDot[1] || '', table = tblDot[2];
      const inDb = alias ? (state.links[alias] && tablesOf(alias).indexOf(table) >= 0)
                         : state.tables.indexOf(table) >= 0;
      if (inDb) {
        const items = state.queryMembers.map((m) => makeItem(m.name, m.sig || '', 'fn'));
        return build(items, word, from, cur);
      }
    }
    // `db.from("articles").` / `db.db2.from("articles").` → 同一份方法表。
    const fromDot = /db\s*\.\s*(?:([A-Za-z_$][\w$]*)\s*\.\s*)?from\s*\(\s*"[^"]+"\s*\)\s*\.\s*(?:[A-Za-z_$][\w$]*)?$/.exec(before);
    if (fromDot && state.queryMembers.length) {
      const alias = fromDot[1] || '';
      if (!alias || state.links[alias]) {
        const items = state.queryMembers.map((m) => makeItem(m.name, m.sig || '', 'fn'));
        return build(items, word, from, cur);
      }
    }
    // `db.table.articles.one().` / `db.from("x").one().` → one() 返回这一行，
    // 补这一行的列。前面的 elem（`rows[0].`）只认带注解的变量，接不住链式。
    // 认不出表就明确返回 null，别掉到下面的 scopeItems() 弹全局关键字。
    const oneDot = /\.\s*one\s*\(\s*\)\s*\.\s*(?:[A-Za-z_$][\w$]*)?$/.exec(before);
    if (oneDot) {
      const cols = rowColumnsOf(cm, cur);
      return cols ? build(cols, word, from, cur) : null;
    }
    if (owner) {
      const members = memberItems(owner);
      if (members) return build(members, word, from, cur);
      // lambda 参数：`.where((e) => e.` —— e 是哪张表由前面最近的 db.from 决定
      const lambda = lambdaColumns(cm, cur, owner);
      if (lambda) return build(lambda, word, from, cur);
      // 变量接的是 one() 的结果：`const row = db.table.emp.one(); row.`
      const row = rowColumnsForOwner(cm, cur, owner);
      if (row) return build(row, word, from, cur);
      // 不认识的 owner：不猜。给一串全局名字只会插错地方
      return null;
    }

    return build(scopeItems(), word, from, cur);
  }

  window.GojsHint = {
    configure: configure,
    setFile: setFile,
    complete: complete,
    describe: describe,
    lookupColumn: lookupColumn,
    lambdaInfo: lambdaInfo,
  };
})();

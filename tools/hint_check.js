// gojs-hint.js 的最小回归测试（node 里跑，不需要浏览器）。
//
// 为什么要有：补全和悬停都只在浏览器里才"看得见"，而它们最容易在重构时悄悄坏掉 ——
// 坏掉的表现是"有时候不弹"，没人会为此开 issue。这里用假的 CodeMirror 把
// 三个纯逻辑分支钉住：lambda 参数补全、单表/两表绑定、悬停给出的表名。
//
// 跑法：node tools/hint_check.js

const fs = require('fs');
const path = require('path');
const vm = require('vm');

const src = fs.readFileSync(path.join(__dirname, '..', 'web', 'assets', 'gojs-hint.js'), 'utf8');

// 最小 DOM 桩：补全项的渲染函数在这里不会被调用（build() 只把它挂上去）
const sandbox = {
  window: {},
  document: {
    createElement: () => ({ appendChild() {}, set textContent(v) {}, className: '' }),
    createTextNode: (t) => ({ text: t }),
  },
  console,
};
sandbox.window = sandbox;
vm.createContext(sandbox);
vm.runInContext(src, sandbox);
const Hint = sandbox.window.GojsHint;

// fakeCM 造一个只实现"取文本、取光标"的 CodeMirror。
function fakeCM(text, line, ch) {
  const lines = text.split('\n');
  return {
    getLine: (n) => lines[n] || '',
    getCursor: () => ({ line: line, ch: ch }),
    getRange: (a, b) => {
      if (a.line === b.line) return (lines[a.line] || '').slice(a.ch, b.ch);
      const out = [(lines[a.line] || '').slice(a.ch)];
      for (let i = a.line + 1; i < b.line; i++) out.push(lines[i] || '');
      out.push((lines[b.line] || '').slice(0, b.ch));
      return out.join('\n');
    },
    getTokenAt: () => ({ type: '', string: '' }),
  };
}

let failed = 0;
function check(name, got, want) {
  const ok = JSON.stringify(got) === JSON.stringify(want);
  if (!ok) {
    failed++;
    console.log('FAIL ' + name + '\n  got  ' + JSON.stringify(got) + '\n  want ' + JSON.stringify(want));
  } else {
    console.log('ok   ' + name);
  }
}

const baseFile = {
  symbols: { decls: [] },
  modules: [],
  vars: {},
  tables: ['employees', 'categories', 'topics'],
  schemas: {
    employees: [
      { name: 'id', type: 'int4', notNull: true },
      { name: 'name', type: 'text', notNull: true },
      { name: 'salary', type: 'numeric', notNull: false },
    ],
    topics: [
      { name: 'id', type: 'int4', notNull: true },
      { name: 'title', type: 'text', notNull: false },
      { name: 'category_id', type: 'int4', notNull: false },
    ],
    categories: [
      { name: 'id', type: 'int4', notNull: true },
      { name: 'name', type: 'text', notNull: false },
    ],
  },
};

Hint.configure({ globals: [], keywords: [] });
Hint.setFile(baseFile);

// 1. 单表 lambda：`e.` 出 employees 的列
{
  const text = 'const q = db.from("employees").where((e) => e.';
  const cm = fakeCM(text, 0, text.length);
  const out = Hint.complete(cm);
  check('单表 lambda 参数补全', (out ? out.list.map((i) => i.text) : null),
    ['id', 'name', 'salary']);
}

// 2. 两表：第一个参数→第一张表，第二个→第二张表
{
  const t1 = 'db.from("topics", "categories").leftJoin((t, c) => t.';
  const cm1 = fakeCM(t1, 0, t1.length);
  check('两表 lambda 第一个参数', (Hint.complete(cm1) || { list: [] }).list.map((i) => i.text),
    ['id', 'title', 'category_id']);

  const t2 = 'db.from("topics", "categories").leftJoin((t, c) => c.';
  const cm2 = fakeCM(t2, 0, t2.length);
  check('两表 lambda 第二个参数', (Hint.complete(cm2) || { list: [] }).list.map((i) => i.text),
    ['id', 'name']);
}

// 2.5 db.table.<表名>：表名就在源码里，补全最可靠
{
  const t = 'db.table.employees.where((e) => e.';
  const cm = fakeCM(t, 0, t.length);
  check('db.table 的 lambda 补全', (Hint.complete(cm) || { list: [] }).list.map((i) => i.text),
    ['id', 'name', 'salary']);
}

// 2.6 db.table. 之后列表名
{
  const t = 'const q = db.table.';
  const cm = fakeCM(t, 0, t.length);
  const out = Hint.complete(cm);
  check('db.table. 列表名', (out ? out.list.map((i) => i.text) : null),
    ['employees', 'categories', 'topics']);
}

// 2.7 变量后再链式：const q = db.table.emp; q.where((e) => e.
{
  Hint.setFile(Object.assign({}, baseFile, {
    tables: ['employees'],
    schemas: { employees: baseFile.schemas.employees },
    chains: { q: 'employees' },
  }));
  const t = 'const q = db.table.employees;\nq.where((e) => e.';
  const cm = fakeCM(t, 1, 'q.where((e) => e.'.length);
  check('变量后再链式也能补', (Hint.complete(cm) || { list: [] }).list.map((i) => i.text),
    ['id', 'name', 'salary']);
  Hint.setFile(baseFile);
}

// 2.8 one() 返回一行：`.one().` 之后补这一行的列（不是全局关键字）
{
  const cases = [
    ['db.table.employees.one().', 0],
    ['db.from("employees").one().', 0],
    ['db.table.employees.where((e) => e.id > 1).one().', 0],
    ['const e = db.table.employees.one();\ne.', 1],
  ];
  for (const [t, ln] of cases) {
    const cm = fakeCM(t, ln, (t.split('\n')[ln] || '').length);
    check('one() 后补列 · ' + t.slice(0, 34), (Hint.complete(cm) || { list: [] }).list.map((i) => i.text),
      ['id', 'name', 'salary']);
  }
  // 补到一半：光标在列名中间时按已输入的前缀收窄
  const half = 'db.table.employees.one().sa';
  const cmHalf = fakeCM(half, 0, half.length);
  check('one().sa 前缀收窄', (Hint.complete(cmHalf) || { list: [] }).list.map((i) => i.text),
    ['salary']);
}

// 2.9 one() 认不出表：明确不补，别弹全局关键字
{
  const t = 'const e = 1; e.one().';
  const cm = fakeCM(t, 0, t.length);
  check('one() 认不出表就不补', Hint.complete(cm), null);
}

// 2.10 箭头函数单参数省略括号：`select(x=>x.` 也要补列（截图里的写法）。
//      带括号的 `(x)=>` 是老写法，一起钉住防止改正则时回退。
{
  const cases = [
    'db.table.topics.select((x)=>x.',   // 带括号（老）
    'db.table.topics.select(x=>x.',     // 无括号（新，截图第二行）
    'db.table.topics.select(x => x.',   // 无括号带空格
    'db.from("topics").select(x=>x.',   // from() 写法
  ];
  for (const t of cases) {
    const cm = fakeCM(t, 0, t.length);
    check('箭头单参数 · ' + t, (Hint.complete(cm) || { list: [] }).list.map((i) => i.text),
      ['id', 'title', 'category_id']);
  }
  // 两表无括号不合法（JS 语法要求多参数带括号），带括号的老路径保持：
  const t2 = 'db.from("topics", "categories").leftJoin((t, c) => c.';
  const cm2 = fakeCM(t2, 0, t2.length);
  check('两表带括号 lambda 不回退', (Hint.complete(cm2) || { list: [] }).list.map((i) => i.text),
    ['id', 'name']);
}

// 3. 没有 db.from：不猜
{
  const text = 'const e = 1; e.';
  const cm = fakeCM(text, 0, text.length);
  check('没有 db.from 就不补', Hint.complete(cm), null);
}

// 4. 跨变量的链：能补，但只在"往前 20 行内还看得到 db.from"时
{
  const text = 'const q = db.from("employees");\nq.where((e) => e.';
  const cm = fakeCM(text, 1, 'q.where((e) => e.'.length);
  const out = Hint.complete(cm);
  check('跨变量但在窗口内 → 能补', out ? out.list.map((i) => i.text) : null,
    ['id', 'name', 'salary']);

  // 中间隔了 25 行：超出 20 行窗口，就不猜了（宁缺勿错）
  let far = 'const q = db.from("employees");\n';
  for (let i = 0; i < 25; i++) far += '// pad ' + i + '\n';
  far += 'q.where((e) => e.';
  const cm2 = fakeCM(far, 26, 'q.where((e) => e.'.length);
  check('超出 20 行窗口就不补', Hint.complete(cm2), null);
}

// 5. 悬停：e 本身 / e.salary / 拼错的列
{
  const text = 'db.from("employees").where((e) => e.salary)';
  const cm = fakeCM(text, 0, text.indexOf('e.salary') + 1);
  check('悬停 lambda 参数', Hint.lambdaInfo(cm, cm.getCursor(), 'e', '').note,
    'lambda 参数 · 表 employees（3 列）');
  check('悬停 lambda 参数上的列', Hint.lambdaInfo(cm, cm.getCursor(), 'e', 'salary').note,
    '列 · 表 employees · 可空');
  check('拼错的列不给提示', Hint.lambdaInfo(cm, cm.getCursor(), 'e', 'salry'), null);
}

if (failed) {
  console.log('\n失败 ' + failed + ' 项');
  process.exit(1);
}
console.log('\n全部通过');

/* JumpNav：内容管理编辑器的「跳到定义」+ 前进/后退。
 *
 * 为什么自己写而不上 CodeMirror 的 addon：
 *   这个项目 vendor 里没有 search addon，而且"定义"在本产品里不只是正则匹配——
 *   gojs 文件有后端下发的符号表（带行号）和 require 解析结果（带目标文件），
 *   前端文件则要在 HTML / CSS / JS 之间互跳。两种口径放在一个文件里最清楚。
 *
 * 依赖（都是 jsapp.js 的顶层绑定，本文件在它之前加载、调用发生在它之后）：
 *   jsw / jswTab / jswOpen / jswActivate / jsaApi / jsw.active
 */
(function () {
  'use strict';

  const ID = /^[A-Za-z_$][\w$]*$/;
  const KEYWORDS = {
    let: 1, const: 1, var: 1, if: 1, else: 1, for: 1, while: 1,
    function: 1, return: 1, break: 1, continue: 1, switch: 1,
    case: 1, default: 1, class: 1, new: 1, this: 1,
    true: 1, false: 1, null: 1, undefined: 1, import: 1, from: 1, export: 1,
  };
  const MAX_FILES = 40;          // 跨文件搜索最多翻多少个文件，别把页面拖死
  const srcCache = new Map();    // path -> 源码文本（打开中的标签直接用 cm.getValue）
  const backStack = [];
  const fwdStack = [];

  function fileKind(path) {
    const p = String(path || '').toLowerCase();
    if (!/^wwwroot\//.test(p)) return '';
    if (/\.html?$/.test(p)) return 'html';
    if (/\.css$/.test(p)) return 'css';
    if (/\.js$/.test(p)) return 'javascript';
    return '';
  }

  function esc(w) {
    return String(w).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  }

  function lineOf(src, re) {
    const lines = String(src || '').split(/\r?\n/);
    for (let i = 0; i < lines.length; i++) {
      const m = re.exec(lines[i]);
      if (m) return { line: i, ch: Math.max(0, m.index) };
    }
    return null;
  }

  // 定义匹配：按语言给不同正则。宁可少跳，也不要把引用的词误认成定义。
  function matchSource(src, kind, word, mode) {
    if (!src || !word) return null;
    const w = esc(word);
    if (kind === 'javascript' || kind === 'gojs') {
      const re = new RegExp('\\b(?:function|class)\\s+' + w + '\\b'
        + '|\\b(?:const|let|var)\\s+' + w + '\\b'
        + '|\\b' + w + '\\s*[:=]\\s*(?:function|async\\s*function|\\()', 'i');
      return lineOf(src, re);
    }
    if (kind === 'css') {
      // mode=class / id 时只要对应选择器；不指定就都收
      const prefix = mode === 'class' ? '[.]' : mode === 'id' ? '[#]' : '[.#]?';
      return lineOf(src, new RegExp('(^|[}\\s,])' + prefix + w + '\\s*(?=[,{:])', 'm'));
    }
    if (kind === 'html') {
      if (mode === 'class') {
        return lineOf(src, new RegExp('\\bclass\\s*=\\s*["\'][^"\']*\\b' + w + '\\b', 'i'));
      }
      if (mode === 'id') {
        return lineOf(src, new RegExp('\\bid\\s*=\\s*["\']' + w + '["\']', 'i'));
      }
      return lineOf(src, new RegExp('\\b(?:id|name)\\s*=\\s*["\']' + w + '["\']|\\b' + w + '\\s*=', 'i'));
    }
    return null;
  }

  // gojs 的同文件符号：后端 ExtractSymbols 的 line 是 1 基，CodeMirror 是 0 基。
  function inSymbols(view, word) {
    const syms = view && view.symbols;
    if (!syms) return null;
    const decl = (syms.decls || []).find((s) => s.name === word);
    if (decl && decl.line) return { line: decl.line - 1, ch: 0, via: 'decl' };
    const exp = (syms.exports || []).find((s) => s.name === word);
    if (exp && exp.line) return { line: exp.line - 1, ch: 0, via: 'export' };
    return null;
  }

  // gojs 的 require：mod.module 是整体变量名，mod.names 是解构出来的本地名。
  function inModules(view, owner, member) {
    const mods = (view && view.modules) || [];
    for (const m of mods) {
      if (!m.file) continue;
      if (owner && m.module === owner) {
        const ex = (m.exports || []).find((x) => x.name === member);
        return { path: m.file, line: ex && ex.line ? ex.line - 1 : 0, ch: 0, via: 'require' };
      }
      if (member && (m.names || []).indexOf(member) >= 0) {
        const ex = (m.exports || []).find((x) => x.name === member);
        return { path: m.file, line: ex && ex.line ? ex.line - 1 : 0, ch: 0, via: 'require' };
      }
    }
    return null;
  }

  function allFiles() {
    const out = [];
    const push = (p) => { if (p && out.indexOf(p) < 0) out.push(p); };
    (typeof jsw !== 'undefined' && jsw.scripts || []).forEach((f) => push(f.path));
    (typeof jsw !== 'undefined' && jsw.statics || []).forEach((f) => push(f.path));
    if (!out.length && typeof jsw !== 'undefined') {
      (jsw.tabs || []).forEach((t) => push(t.path)); // 清单还没加载时退回已打开的标签
    }
    return out;
  }

  async function readSrc(path) {
    const t = (typeof jswTab === 'function') ? jswTab(path) : null;
    if (t && t.cm) return t.cm.getValue();
    if (srcCache.has(path)) return srcCache.get(path);
    try {
      const d = await jsaApi('/api/jsapp/file?path=' + encodeURIComponent(path));
      const s = (d && !d.error && typeof d.content === 'string') ? d.content : '';
      srcCache.set(path, s);
      return s;
    } catch (e) {
      return '';
    }
  }

  async function findInFiles(word, kind, from, mode) {
    const files = allFiles().filter((p) => p !== from);
    let tried = 0;
    // 同目录优先，跳转更符合直觉
    const dir = String(from || '').split('/').slice(0, -1).join('/');
    files.sort((a, b) => {
      const ad = a.split('/').slice(0, -1).join('/') === dir ? 0 : 1;
      const bd = b.split('/').slice(0, -1).join('/') === dir ? 0 : 1;
      return ad - bd;
    });
    for (const p of files) {
      if (tried >= MAX_FILES) break;
      if (kind && fileKind(p) !== kind) { if (fileKind(p)) continue; }
      tried++;
      const hit = matchSource(await readSrc(p), kind || fileKind(p), word, mode);
      if (hit) return { path: p, line: hit.line, ch: hit.ch, via: 'cross' };
    }
    return null;
  }

  // 路径引用（<script src> / <link href> / require / import / url()）只在点击落在
  // 引号里的那段时才解析，否则点 import 关键字也会跳到别的文件。
  function specAt(line, ch) {
    const pats = [
      /(?:require|import)\s*\(?\s*["']([^"']+)["']/,
      /\bfrom\s+["']([^"']+)["']/,
      /\b(?:src|href)\s*=\s*["']([^"']+)["']/,
      /@import\s+(?:url\()?\s*["']([^"']+)["']/,
      /url\(\s*["']?([^"')]+)["']?\s*\)/,
    ];
    for (const re of pats) {
      const m = re.exec(line);
      if (!m) continue;
      const q = m[0].lastIndexOf(m[1]);
      const a = m.index + q - 1;
      const b = m.index + m[0].length;
      if (ch >= a && ch <= b) return m[1];
    }
    return null;
  }

  async function resolvePath(from, spec) {
    if (/^(?:[a-z]+:)?\/\//i.test(spec) || /^data:/i.test(spec)) return null;
    const base = String(from || '').split('/').slice(0, -1);
    for (const part of spec.split('/')) {
      if (!part || part === '.') continue;
      if (part === '..') base.pop(); else base.push(part);
    }
    const p = base.join('/');
    const cands = [p, p + '.js', p + '/index.js', p + '.html', p + '.css', p.replace(/^wwwroot\//, '')];
    const files = allFiles();
    for (const c of cands) if (files.indexOf(c) >= 0) return c;
    for (const f of files) if (cands.some((c) => f === c || f.endsWith('/' + c))) return f;
    return null;
  }

  function wordAt(cm, pos) {
    const tok = cm.getTokenAt(pos); // 不带 precise：带 precise 会在光标处截断词
    let word = '';
    let start = tok && tok.start;
    if (tok && ID.test(tok.string || '')) {
      word = tok.string;
    } else {
      const line = cm.getLine(pos.line) || '';
      const m = /[A-Za-z_$][\w$]*$/.exec(line.slice(0, pos.ch));
      if (m) { word = m[0]; start = pos.ch - word.length; }
    }
    if (!word) return null;
    const lineText = cm.getLine(pos.line) || '';
    const at = (start == null) ? lineText.indexOf(word) : start;
    const head = lineText.slice(0, Math.max(0, at));
    const tail = lineText.slice(Math.max(0, at) + word.length);
    const owner = /([A-Za-z_$][\w$]*)\s*\.\s*$/.exec(head);
    const member = /^\s*\.\s*([A-Za-z_$][\w$]*)/.exec(tail);
    return {
      word: word, head: head, tail: tail, lineText: lineText,
      owner: owner && owner[1], member: member && member[1],
    };
  }

  // 核心解析：w = {word, head, tail, lineText, owner, member}
  async function resolveCore(src, path, w, view, ch) {
    const spec = specAt(w.lineText, ch == null ? w.lineText.indexOf(w.word) : ch);
    if (spec) {
      const target = await resolvePath(path, spec);
      if (target) return { path: target, line: 0, ch: 0, via: 'path' };
    }
    if (KEYWORDS[w.word]) return null;

    const kind = fileKind(path);
    if (!kind) { // 后端脚本：符号表优先，其次源码，最后跨文件
      if (w.owner) {
        const d = inModules(view, w.owner, w.word);
        if (d) return d;
      }
      if (w.member) {
        const d = inModules(view, w.word, w.member);
        if (d) return d;
      }
      const s = inSymbols(view, w.word);
      if (s) return Object.assign({ path: path }, s);
      const local = matchSource(src, 'gojs', w.word);
      if (local) return Object.assign({ path: path, via: 'source' }, local);
      return findInFiles(w.word, 'gojs', path);
    }

    const local = matchSource(src, kind, w.word);
    if (local) return Object.assign({ path: path, via: 'source' }, local);

    if (kind === 'html') {
      const isClass = /\bclass\s*=\s*["'][^"']*$/.test(w.head)
        || new RegExp('\\bclass\\s*=\\s*["\'][^"\']*\\b' + esc(w.word) + '\\b', 'i').test(w.lineText);
      if (isClass) {
        const css = await findInFiles(w.word, 'css', path, 'class');
        if (css) return css;
      }
      const html = await findInFiles(w.word, 'html', path, 'id');
      if (html) return html;
      return findInFiles(w.word, 'css', path);
    }
    if (kind === 'css') {
      const html = await findInFiles(w.word, 'html', path, 'class');
      if (html) return html;
      return findInFiles(w.word, 'html', path, 'id');
    }
    // 前端 JS
    const byId = /getElementById\(\s*["']([^"']+)["']/.exec(w.lineText);
    if (byId && byId[1] === w.word) {
      const h = await findInFiles(w.word, 'html', path, 'id');
      if (h) return h;
    }
    const sel = /querySelector\(\s*["']([.#])([^"']+)["']/.exec(w.lineText);
    if (sel && sel[2] === w.word) {
      const f = await findInFiles(w.word, sel[1] === '.' ? 'css' : 'html', path,
        sel[1] === '.' ? 'class' : 'id');
      if (f) return f;
    }
    return findInFiles(w.word, 'javascript', path);
  }

  async function resolve(cm, pos) {
    const tab = (typeof jswTab === 'function') ? jswTab(cm.jswPath) : null;
    if (!tab) return null;
    const w = wordAt(cm, pos);
    if (!w) return null;
    return resolveCore(cm.getValue(), tab.path, w, tab.view, pos.ch);
  }

  function currentPos() {
    if (typeof jsw !== 'undefined') {
      const t = jswTab(jsw.active);
      if (t && t.cm) {
        const p = t.cm.getCursor();
        return { path: t.path, line: p.line, ch: p.ch };
      }
    }
    return null;
  }

  // record=true 时把"出发地"压栈（Ctrl+click）；前进/后退时不能再记，否则栈会滚雪球。
  async function place(path, line, ch, record) {
    const from = currentPos();
    let tab = (typeof jswTab === 'function') ? jswTab(path) : null;
    if (!tab) {
      await jswOpen(path);
      tab = jswTab(path);
    } else if (typeof jsw !== 'undefined' && jsw.active !== path) {
      jswActivate(path);
      tab = jswTab(path);
    }
    if (!tab || !tab.cm) return false;
    const cm = tab.cm;
    const L = Math.max(0, Math.min(Number(line) || 0, Math.max(0, cm.lineCount() - 1)));
    const C = Math.max(0, Number(ch) || 0);
    cm.setCursor({ line: L, ch: C });
    cm.scrollIntoView({ line: L, ch: C }, 100);
    if (tab.canEdit) cm.focus();
    if (record && from && (from.path !== path || from.line !== L || from.ch !== C)) {
      backStack.push(from);
      if (backStack.length > 100) backStack.shift();
      fwdStack.length = 0;
    }
    return true;
  }

  async function back() {
    if (!backStack.length) return false;
    const to = backStack.pop();
    const here = currentPos();
    if (here) fwdStack.push(here);
    return place(to.path, to.line, to.ch, false);
  }

  async function forward() {
    if (!fwdStack.length) return false;
    const to = fwdStack.pop();
    const here = currentPos();
    if (here) backStack.push(here);
    return place(to.path, to.line, to.ch, false);
  }

  function attach(cm, tab) {
    cm.jswPath = tab.path;
    const wrap = cm.getWrapperElement();
    wrap.addEventListener('mousedown', async (ev) => {
      if (!(ev.ctrlKey || ev.metaKey) || ev.button !== 0) return;
      ev.preventDefault(); // 别让 Ctrl+单击把光标挪走
      const pos = cm.coordsChar({ left: ev.clientX, top: ev.clientY }, 'window');
      const def = await resolve(cm, pos);
      if (def) await place(def.path, def.line, def.ch, true);
      else { cm.setCursor(pos); cm.focus(); }
    });
    cm.on('change', () => { srcCache.delete(tab.path); });
  }

  // 给 ui_check 用：不用真实鼠标也能验证解析规则。
  async function probe(src, path, word, view, lineText) {
    const text = lineText || String(src || '').split(/\r?\n/).find((l) => l.indexOf(word) >= 0) || word;
    const at = text.indexOf(word);
    const head = text.slice(0, Math.max(0, at));
    const tail = text.slice(Math.max(0, at) + word.length);
    const owner = /([A-Za-z_$][\w$]*)\s*\.\s*$/.exec(head);
    const member = /^\s*\.\s*([A-Za-z_$][\w$]*)/.exec(tail);
    const w = {
      word: word, head: head, tail: tail, lineText: text,
      owner: owner && owner[1], member: member && member[1],
    };
    return resolveCore(src, path, w, view, at);
  }

  window.JumpNav = {
    attach: attach, resolve: resolve, probe: probe,
    back: back, forward: forward, goto: place,
    navState: function () {
      return { back: backStack.slice(), forward: fwdStack.slice() };
    },
    resetHistory: function () { backStack.length = 0; fwdStack.length = 0; },
    invalidate: function (path) { srcCache.delete(path); },
  };
})();

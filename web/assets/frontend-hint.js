// 静态前端文件的补全（wwwroot 下的 html/css/js）。
// 只给主流标准候选 + 当前文件里出现的 id/class/声明名，零依赖、纯 DOM 拼装，
// 不用 innerHTML。刻意不做类型推断和跨文件项目索引 —— 猜错的补全比不给更糟。
(function () {
  'use strict';

  function item(text, note, kind) {
    return { text: text, displayText: text, note: note || '', kind: kind || 'value' };
  }

  const HTML_TAGS = [
    'html', 'head', 'body', 'title', 'meta', 'link', 'style', 'script',
    'div', 'span', 'p', 'br', 'hr', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6',
    'a', 'img', 'ul', 'ol', 'li', 'dl', 'dt', 'dd',
    'table', 'thead', 'tbody', 'tfoot', 'tr', 'th', 'td',
    'form', 'input', 'button', 'select', 'option', 'textarea', 'label', 'fieldset',
    'header', 'footer', 'main', 'nav', 'aside', 'section', 'article', 'figure', 'figcaption',
    'strong', 'em', 'b', 'i', 'small', 'code', 'pre', 'blockquote', 'q',
    'canvas', 'svg', 'audio', 'video', 'source', 'iframe', 'template',
  ];
  const HTML_ATTRS = [
    'id', 'class', 'style', 'title', 'lang', 'dir', 'hidden', 'tabindex',
    'href', 'target', 'rel', 'download', 'src', 'srcset', 'alt', 'width', 'height',
    'type', 'name', 'value', 'placeholder', 'checked', 'disabled', 'readonly', 'required',
    'min', 'max', 'step', 'maxlength', 'autocomplete', 'autofocus',
    'action', 'method', 'enctype', 'for', 'multiple', 'selected',
    'colspan', 'rowspan', 'scope', 'role', 'data-', 'aria-label',
  ];
  const HTML_EVENTS = [
    'onclick', 'ondblclick', 'onchange', 'oninput', 'onsubmit', 'onreset',
    'onload', 'onerror', 'onfocus', 'onblur', 'onkeydown', 'onkeyup', 'onkeypress',
    'onmousedown', 'onmouseup', 'onmousemove', 'onmouseover', 'onmouseout',
    'onscroll', 'onresize', 'oncontextmenu', 'ontouchstart', 'ontouchend',
  ];

  const CSS_PROPS = [
    'color', 'background', 'background-color', 'background-image', 'background-size', 'background-position',
    'border', 'border-color', 'border-width', 'border-style', 'border-radius', 'border-collapse',
    'margin', 'margin-top', 'margin-right', 'margin-bottom', 'margin-left',
    'padding', 'padding-top', 'padding-right', 'padding-bottom', 'padding-left',
    'width', 'height', 'min-width', 'min-height', 'max-width', 'max-height',
    'display', 'position', 'top', 'right', 'bottom', 'left', 'z-index', 'float', 'clear',
    'font', 'font-family', 'font-size', 'font-weight', 'font-style', 'line-height', 'letter-spacing',
    'text-align', 'text-decoration', 'text-indent', 'text-transform', 'white-space', 'word-break',
    'flex', 'flex-direction', 'flex-wrap', 'flex-grow', 'flex-shrink', 'justify-content',
    'align-items', 'align-content', 'align-self', 'order',
    'grid', 'grid-template-columns', 'grid-template-rows', 'grid-gap', 'gap',
    'box-sizing', 'box-shadow', 'overflow', 'overflow-x', 'overflow-y', 'opacity', 'visibility',
    'cursor', 'pointer-events', 'resize', 'outline',
    'transform', 'transform-origin', 'transition', 'animation', 'filter',
    'list-style', 'vertical-align', 'table-layout', 'object-fit',
  ];
  const CSS_VALUES = [
    'none', 'auto', 'initial', 'inherit', 'unset', 'normal', 'transparent', 'currentColor',
    'block', 'inline', 'inline-block', 'flex', 'grid', 'inline-flex', 'table', 'list-item',
    'absolute', 'relative', 'fixed', 'sticky', 'static',
    'center', 'left', 'right', 'justify', 'top', 'bottom', 'middle',
    'bold', 'bolder', 'lighter', 'italic', 'underline', 'overline', 'line-through',
    'solid', 'dashed', 'dotted', 'double', 'hidden',
    'pointer', 'default', 'move', 'not-allowed', 'text',
    'visible', 'collapse', 'wrap', 'nowrap', 'pre-wrap', 'pre-line',
    '100%', '50%', '0', '1em', '1rem', '1px', 'calc(', 'var(',
  ];
  const CSS_AT = ['@media', '@keyframes', '@import', '@font-face', '@supports', '@charset'];
  const CSS_PSEUDO = [
    ':hover', ':focus', ':active', ':visited', ':disabled', ':checked',
    ':first-child', ':last-child', ':nth-child(', ':not(', ':root',
    '::before', '::after', '::placeholder', '::selection',
  ];

  const JS_GLOBALS = [
    'window', 'document', 'console', 'location', 'navigator', 'history',
    'localStorage', 'sessionStorage', 'fetch', 'alert', 'confirm', 'prompt',
    'setTimeout', 'clearTimeout', 'setInterval', 'clearInterval',
    'requestAnimationFrame', 'cancelAnimationFrame',
    'JSON', 'Math', 'Date', 'Array', 'Object', 'String', 'Number', 'Boolean',
    'Promise', 'Map', 'Set', 'WeakMap', 'WeakSet', 'RegExp', 'Error',
    'URL', 'URLSearchParams', 'AbortController', 'Event', 'CustomEvent',
    'parseInt', 'parseFloat', 'isNaN', 'isFinite',
    'encodeURIComponent', 'decodeURIComponent', 'encodeURI', 'decodeURI',
  ];
  const JS_KEYWORDS = [
    'const', 'let', 'var', 'function', 'return', 'if', 'else', 'for', 'while', 'do',
    'switch', 'case', 'default', 'break', 'continue', 'new', 'class', 'extends', 'super',
    'this', 'try', 'catch', 'finally', 'throw', 'typeof', 'instanceof', 'in', 'of',
    'async', 'await', 'yield', 'import', 'export', 'from', 'as', 'delete', 'void',
    'true', 'false', 'null', 'undefined', 'NaN',
  ];
  const JS_MEMBERS = {
    console: ['log()', 'info()', 'warn()', 'error()', 'debug()', 'table()', 'time()', 'timeEnd()'],
    document: [
      'getElementById()', 'getElementsByClassName()', 'querySelector()', 'querySelectorAll()',
      'createElement()', 'createTextNode()', 'addEventListener()', 'removeEventListener()',
      'body', 'head', 'title', 'cookie', 'readyState',
    ],
    window: [
      'addEventListener()', 'removeEventListener()', 'alert()', 'confirm()', 'prompt()',
      'setTimeout()', 'clearTimeout()', 'setInterval()', 'clearInterval()',
      'requestAnimationFrame()', 'open()', 'close()', 'location', 'innerWidth', 'innerHeight',
    ],
    Math: ['abs()', 'ceil()', 'floor()', 'round()', 'max()', 'min()', 'pow()', 'sqrt()', 'random()', 'PI'],
    JSON: ['parse()', 'stringify()'],
    localStorage: ['getItem()', 'setItem()', 'removeItem()', 'clear()', 'key()', 'length'],
    sessionStorage: ['getItem()', 'setItem()', 'removeItem()', 'clear()', 'key()', 'length'],
    location: ['href', 'pathname', 'search', 'hash', 'host', 'reload()', 'assign()', 'replace()'],
    Promise: ['then()', 'catch()', 'finally()', 'all()', 'race()', 'resolve()', 'reject()'],
  };

  const HTML_TAG_ITEMS = HTML_TAGS.map((t) => item(t, '标签', 'value'));
  const HTML_ATTR_ITEMS = HTML_ATTRS.map((a) => item(a, '属性', 'value'))
    .concat(HTML_EVENTS.map((a) => item(a, '事件属性', 'fn')));
  const CSS_PROP_ITEMS = CSS_PROPS.map((p) => item(p, '属性', 'value'));
  const CSS_VALUE_ITEMS = CSS_VALUES.map((v) => item(v, '取值', 'value'));
  const CSS_AT_ITEMS = CSS_AT.map((a) => item(a, '@ 规则', 'keyword'));
  const CSS_PSEUDO_ITEMS = CSS_PSEUDO.map((p) => item(p, '伪类/伪元素', 'value'));
  const JS_GLOBAL_ITEMS = JS_GLOBALS.map((g) => item(g, '标准全局', 'value'))
    .concat(JS_KEYWORDS.map((k) => item(k, '关键字', 'keyword')));
  const JS_MEMBER_ITEMS = {};
  Object.keys(JS_MEMBERS).forEach((k) => {
    JS_MEMBER_ITEMS[k] = JS_MEMBERS[k].map((m) => item(m, k + ' 成员', m.indexOf('(') >= 0 ? 'fn' : 'value'));
  });

  function makeRender(word) {
    return function (el, _data, cur) {
      el.textContent = '';
      const left = document.createElement('span');
      appendLabel(left, cur.displayText || cur.text, word);
      el.appendChild(left);
      if (cur.note) {
        const right = document.createElement('span');
        right.className = 'cm-hint-note';
        right.textContent = cur.note;
        el.appendChild(right);
      }
    };
  }

  function appendLabel(box, label, word) {
    const w = (word || '').toLowerCase();
    const at = w ? label.toLowerCase().indexOf(w) : -1;
    if (at < 0) { box.textContent = label; return; }
    if (at > 0) box.appendChild(document.createTextNode(label.slice(0, at)));
    const hit = document.createElement('span');
    hit.className = 'cm-hint-hit';
    hit.textContent = label.slice(at, at + w.length);
    box.appendChild(hit);
    box.appendChild(document.createTextNode(label.slice(at + w.length)));
  }

  function build(items, word, from, cur) {
    const w = (word || '').toLowerCase();
    const starts = [];
    const contains = [];
    items.forEach((it) => {
      const n = it.text.toLowerCase();
      if (!w || n.indexOf(w) === 0) starts.push(it);
      else if (n.indexOf(w) >= 0) contains.push(it);
    });
    const list = starts.concat(contains);
    if (!list.length) return null;
    const render = makeRender(word);
    list.forEach((it) => { it.render = render; });
    return { list: list.slice(0, 80), from: from, to: cur };
  }

  function inStringOrComment(cm, cur) {
    if (typeof cm.getTokenAt !== 'function') return false;
    const tok = cm.getTokenAt(cur);
    const type = (tok && tok.type) || '';
    return type.indexOf('string') >= 0 || type.indexOf('comment') >= 0;
  }

  // collectAttrs 只扫当前文件：给 HTML 属性值和 CSS 选择器用。
  // 不跨文件、不缓存 —— 静态页一般很小，边写边改也能立刻看到。
  function collectAttrs(cm) {
    const text = cm.getValue();
    const ids = [];
    const classes = [];
    const push = (arr, raw) => {
      raw.split(/\s+/).forEach((x) => { if (x && arr.indexOf(x) < 0) arr.push(x); });
    };
    let m;
    let re = /\bid\s*=\s*"([^"]*)"/gi;
    while ((m = re.exec(text))) push(ids, m[1]);
    re = /\bid\s*=\s*'([^']*)'/gi;
    while ((m = re.exec(text))) push(ids, m[1]);
    re = /\bclass\s*=\s*"([^"]*)"/gi;
    while ((m = re.exec(text))) push(classes, m[1]);
    re = /\bclass\s*=\s*'([^']*)'/gi;
    while ((m = re.exec(text))) push(classes, m[1]);
    return { ids: ids, classes: classes };
  }

  function attrItems(cm, which) {
    const attrs = collectAttrs(cm);
    const names = which === 'id' ? attrs.ids : attrs.classes;
    return names.map((n) => item(n, '本文件 ' + which, 'value'));
  }

  function localSymbols(cm) {
    const text = cm.getValue();
    const out = [];
    const seen = {};
    const add = (name, note) => {
      if (!name || seen[name]) return;
      seen[name] = true;
      out.push(item(name, note, 'value'));
    };
    let m;
    let re = /\bfunction\s+([A-Za-z_$][\w$]*)/g;
    while ((m = re.exec(text))) add(m[1], '本文件函数');
    re = /\b(?:const|let|var|class)\s+([A-Za-z_$][\w$]*)/g;
    while ((m = re.exec(text))) add(m[1], '本文件声明');
    return out;
  }

  function completeHtml(cm) {
    const cur = cm.getCursor();
    const line = cm.getLine(cur.line) || '';
    const before = line.slice(0, cur.ch);
    const lt = before.lastIndexOf('<');
    const gt = before.lastIndexOf('>');
    if (lt < 0 || gt > lt) return null;
    const seg = before.slice(lt + 1);
    const quotes = (seg.match(/"/g) || []).length + (seg.match(/'/g) || []).length;
    if (quotes % 2 === 1) {
      const m = /([\w-]+)\s*=\s*["'][^"']*$/.exec(seg);
      if (!m) return null;
      const attr = m[1].toLowerCase();
      if (attr === 'id' || attr === 'for') return build(attrItems(cm, 'id'), '', { line: cur.line, ch: cur.ch }, cur);
      if (attr === 'class') return build(attrItems(cm, 'class'), '', { line: cur.line, ch: cur.ch }, cur);
      return null;
    }
    const tag = /^([A-Za-z][\w-]*)$/.exec(seg);
    if (tag) return build(HTML_TAG_ITEMS, tag[1], { line: cur.line, ch: lt + 1 }, cur);
    const attr = /^([A-Za-z][\w-]*)\s+([A-Za-z-]*)$/.exec(seg);
    if (attr) {
      const w = attr[2];
      return build(HTML_ATTR_ITEMS, w, { line: cur.line, ch: cur.ch - w.length }, cur);
    }
    return null;
  }

  function inCssRule(cm, cur) {
    const text = cm.getRange({ line: 0, ch: 0 }, cur);
    return (text.match(/{/g) || []).length > (text.match(/}/g) || []).length;
  }

  function completeCss(cm) {
    const cur = cm.getCursor();
    const line = cm.getLine(cur.line) || '';
    const before = line.slice(0, cur.ch);
    const word = /[\w-]*$/.exec(before)[0];
    const from = { line: cur.line, ch: cur.ch - word.length };
    const at = /@[\w-]*$/.exec(before);
    if (at) return build(CSS_AT_ITEMS, at[0], { line: cur.line, ch: cur.ch - at[0].length }, cur);
    // 冒号之后是取值：只看本行，冒号后不能再出现 {
    const colon = before.lastIndexOf(':');
    if (colon >= 0 && before.indexOf('{', colon) < 0) {
      return build(CSS_VALUE_ITEMS, word, from, cur);
    }
    if (inCssRule(cm, cur)) return build(CSS_PROP_ITEMS, word, from, cur);
    const selectors = HTML_TAG_ITEMS.slice()
      .concat(attrItems(cm, 'class').map((x) => item('.' + x.text, x.note, 'value')))
      .concat(attrItems(cm, 'id').map((x) => item('#' + x.text, x.note, 'value')))
      .concat(CSS_PSEUDO_ITEMS);
    return build(selectors, word, from, cur);
  }

  function completeJs(cm) {
    const cur = cm.getCursor();
    if (inStringOrComment(cm, cur)) return null;
    const line = cm.getLine(cur.line) || '';
    const before = line.slice(0, cur.ch);
    const m = /[A-Za-z_$][\w$]*$/.exec(before);
    const word = m ? m[0] : '';
    const from = { line: cur.line, ch: cur.ch - word.length };
    const owner = /([A-Za-z_$][\w$]*)\s*\.\s*(?:[A-Za-z_$][\w$]*)?$/.exec(before);
    if (owner) {
      const members = JS_MEMBER_ITEMS[owner[1]];
      return members ? build(members, word, from, cur) : null;
    }
    return build(JS_GLOBAL_ITEMS.concat(localSymbols(cm)), word, from, cur);
  }

  // 一个 HTML 文件里可以有内嵌 <script>/<style>：光标落在里面时，
  // 应该给 JS/CSS 补全，而不是拿 HTML 标签/属性那套去问。
  // CodeMirror 的 htmlmixed 已经做了语法高亮的分流，补全这里对齐同样的语义。
  function htmlRegionAt(cm, cur) {
    const text = cm.getRange({ line: 0, ch: 0 }, cur);
    let region = '';
    const re = /<\s*(\/?)\s*(script|style)\b[^>]*>/gi;
    let m;
    while ((m = re.exec(text))) {
      const tag = m[2].toLowerCase();
      if (m[1]) {
        if (region === tag) region = '';
      } else if (!region) {
        // 自闭合（<script ... />）不算进入内嵌区域
        if (!/\/\s*>$/.test(m[0])) region = tag;
      }
    }
    return region;
  }

  function complete(cm, kind) {
    if (!cm) return null;
    if (kind === 'html') {
      const region = htmlRegionAt(cm, cm.getCursor());
      if (region === 'script') return completeJs(cm);
      if (region === 'style') return completeCss(cm);
      return completeHtml(cm);
    }
    if (kind === 'css') return completeCss(cm);
    if (kind === 'javascript') return completeJs(cm);
    return null;
  }

  window.FrontendHint = { complete: complete };
})();

// gojs 的 CodeMirror 模式。
//
// 为什么自己写而不 vendor 一个 javascript 模式：gojs 只认 11 个关键字，
// 没有 var / function / class / this / new / try，也没有 while/switch；
// 用 JS 模式的高亮会把
// `var x = 1` 里的 var 染成关键字 —— 那等于告诉用户"这么写是对的"。
// 自己写一份 150 行的模式，反而更准。
//
// 词法边界以 docs/gojs 语法与操作手册.md 为准。
(function () {
  'use strict';

  // 和 gojs/token.go 的 reserved 一致（hintdata_test.go 会比对）
  // while/switch/case/default 已禁用，和 var/function 一样不染成关键字色。
  const KEYWORDS = {
    let: 1, const: 1, if: 1, else: 1, for: 1, return: 1,
    break: 1, continue: 1,
  };
  const ATOMS = { true: 1, false: 1, null: 1 };

  // 宿主注入的名字：给它们一个区别于普通变量的颜色，一眼能看出"这是环境给的"
  const GLOBALS = {
    db: 1, Request: 1, Response: 1, console: 1,
    Math: 1, JSON: 1, Crypto: 1, Number: 1, String: 1, Array: 1, Object: 1,
    encodeURIComponent: 1, decodeURIComponent: 1,
    fetch: 1, require: 1, module: 1, exports: 1,
  };

  CodeMirror.defineMode('gojs', function () {
    return {
      startState: function () {
        return { inBlockComment: false, inTemplate: false };
      },

      token: function (stream, state) {
        // 块注释与模板字符串会跨行，必须在“进入”之后一直吃到结束标记
        if (state.inBlockComment) {
          if (stream.skipTo('*/')) {
            stream.match('*/');
            state.inBlockComment = false;
          } else {
            stream.skipToEnd();
          }
          return 'comment';
        }
        if (state.inTemplate) {
          if (!stream.skipTo('`')) {
            stream.skipToEnd();
            return 'string';
          }
          stream.next();
          state.inTemplate = false;
          return 'string';
        }

        if (stream.eatSpace()) return null;

        if (stream.match('//')) {
          stream.skipToEnd();
          return 'comment';
        }
        if (stream.match('/*')) {
          if (!stream.skipTo('*/')) {
            state.inBlockComment = true;
            stream.skipToEnd();
          } else {
            stream.match('*/');
          }
          return 'comment';
        }

        // 模板字符串：整段当一个 string 染色。${} 里其实是代码，
        // 但为了这一处去做子状态机不划算 —— 高亮只要不误导就行。
        if (stream.match('`')) {
          if (!stream.skipTo('`')) {
            state.inTemplate = true;
            stream.skipToEnd();
            return 'string';
          }
          stream.next();
          return 'string';
        }

        // 双引号字符串（gojs 只有这一种）
        if (stream.match(/^"(?:[^"\\]|\\.)*"?/)) return 'string';

        // 单引号：gojs 不支持。染成 error 而不是 string —— 否则用户会以为能用
        if (stream.match(/^'(?:[^'\\]|\\.)*'?/)) return 'error';

        if (stream.match(/^\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/)) return 'number';

        if (stream.match(/^[A-Za-z_$][\w$]*/)) {
          const w = stream.current();
          if (KEYWORDS[w]) return 'keyword';
          if (ATOMS[w]) return 'atom';
          if (GLOBALS[w]) return 'builtin';
          return 'variable';
        }

        if (stream.match(/^(?:=>|\.\.\.|===|!==|==|!=|<=|>=|&&|\|\||\?\?|\?\.)/)) {
          return 'operator';
        }
        if (stream.match(/^[+\-*/%<>=!?:]/)) return 'operator';
        if (stream.match(/^[{}()[\];,.]/)) return 'operator';

        stream.next();
        return null;
      },

      lineComment: '//',
      blockCommentStart: '/*',
      blockCommentEnd: '*/',
      electricChars: '}',
    };
  });

  // MIME 别名：CodeMirror 按 mode 名找，两边都登记一份更省心
  CodeMirror.defineMIME('text/x-gojs', 'gojs');
})();

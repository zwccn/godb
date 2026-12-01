// gojs 与 Node 的语义对照脚本。
//
// 用法：
//   node tools/gojs_node_cmp.js > /tmp/node.txt
//   ./godb.exe -run tools/gojs_node_cmp.js 2>&1 | sed 's/^\[info\] //' > /tmp/gojs.txt
//   diff /tmp/node.txt /tmp/gojs.txt
//
// 两边都只打印基础类型（对象走 JSON.stringify），因为对象/数组的默认打印格式不同。
// 唯一的**有意差异**是 undefined：gojs 没有它，所以这类对比项要提前去掉。
//
// 这个脚本抓到过：Math.round(-2.5)（Go 是 -3，JS 是 -2）、for-let 闭包、
// 逗号连接、JSON 数字格式等。新写内置方法时先往这里加几行，比肉眼看代码靠谱。

// 用同一份脚本在 node 和 gojs 里各跑一遍，比对输出。
// 注意：只打印基础类型（对象用 JSON.stringify），因为两边的对象打印格式不同。
console.log(1 + 2, 1 + "2", "1" + 2, 1 + 2 + "3", "1" + 2 + 3);
console.log(7 / 2, 7 % 3, 2 ** 10, -7 % 3, 1 / 0, -1 / 0, 0 / 0);
console.log(0.1 + 0.2, 0.1 + 0.2 === 0.3);
console.log(null + 1, true + 1, false + 1, "" + null);
console.log(1 === 1, 1 === "1", null === null, NaN === NaN);
console.log(1 < 2, "10" < "9", 10 < 9, "abc" < "abd");
console.log(true ? 1 : 2, null ? 1 : 2, "" ? 1 : 2, 0 ? 1 : 2);
console.log(0 || 42, "" || "d", 1 && 2, 0 && 2);
console.log(!0, !1, !"", !"a", !null, !NaN);
console.log(6 & 3, 6 | 3, 6 ^ 3, ~0, 1 << 4, -8 >> 1, -8 >>> 28);
console.log(1.9 | 0, -1.9 | 0, "3" | 0);
console.log("abc".length, "abc".charAt(1), "abc".charAt(9));
console.log("hello".indexOf("ll"), "hello".indexOf("z"));
console.log("abcdef".substring(1, 3), "abcdef".substring(3, 1));
console.log("Hello".toUpperCase(), "Hello".toLowerCase(), "  x  ".trim());
console.log([1, 2, 3].length, [1, 2, 3].indexOf(2), [1, 2, 3].join("-"));
console.log([1, 2, 3].slice(1).join(","), [1, 2, 3].slice(-1).join(","));
console.log([1, 2].concat([3, 4]).join(","));
console.log(Math.round(2.5), Math.round(-2.5), Math.round(1.5));
console.log(Math.floor(2.9), Math.ceil(2.1), Math.abs(-3));
console.log(Math.max(1, 5, 3), Math.min(1, 5, 3));
console.log(Number("12"), Number("12.5"), Number(""), Number("x"), Number(null), Number(true));
console.log(String(12), String(null), String(true), String([1, 2]));
console.log(JSON.stringify({ b: 1, a: 2 }));
console.log(JSON.stringify([1, "x", true, null]));
console.log(JSON.stringify("a\"b\nc"));
console.log(JSON.stringify(JSON.parse("{\"b\":1,\"a\":[2,3]}")));
console.log((1234.5678).toFixed(2), (1).toFixed(0), (1.005).toFixed(2));
console.log((255).toString());
console.log(Array.isArray([]), Array.isArray({}), Array.isArray("x"));

// 作用域与闭包
const counter = () => { let n = 0; return () => { n = n + 1; return n; }; };
const c1 = counter(); c1(); c1();
console.log(c1());
const c2 = counter();
console.log(c1(), c2());

// for + let 每轮一份
const fns = [];
for (let i = 0; i < 3; i++) { fns.push(() => i); }
console.log(fns[0](), fns[1](), fns[2]());

// 控制流
const grade = (n) => {
    switch (n) { case 1: return "one"; case 2: return "two"; default: return "many"; }
};
console.log(grade(1), grade(2), grade(9));

let s = 0;
for (let i = 0; i < 10; i++) {
    if (i % 2 === 0) { continue; }
    if (i > 7) { break; }
    s = s + i;
}
console.log(s);

// 模板字符串
const who = "世界";
console.log(`hi ${who} ${1 + 1} ${[1, 2].length}`);

// 解构
const [a1, b1] = [1, 2];
const { x1, y1 } = { x1: 3, y1: 4 };
console.log(a1, b1, x1, y1);

// 数组长度截断
const arr = [1, 2, 3];
arr.length = 2;
console.log(arr.join(","), arr.length);

// 递归
const fib = (n) => (n < 2 ? n : fib(n - 1) + fib(n - 2));
console.log(fib(10));

// 字符串拼接循环
let acc = "";
for (let i = 0; i < 3; i++) { acc = acc + i; }
console.log(acc);

// 数组高阶方法（M2-13 提前做了：手册里已承诺）
const nums = [5, 3, 8, 1];
console.log(nums.map((x) => x * 10).join(","));
console.log(nums.filter((x) => x > 3).join(","));
// 找不到时 JS 给 undefined、gojs 给 null —— 这是**有意差异**，所以这里只比找到的情况
console.log(nums.find((x) => x > 4));
console.log(nums.findIndex((x) => x > 4));
console.log(nums.some((x) => x > 7), nums.every((x) => x > 0));
console.log(nums.reduce((s, x) => s + x, 0));
console.log(nums.slice().sort((x, y) => x - y).join(","));
console.log(nums.slice().sort((x, y) => y - x).join(","));
console.log([].reduce((s, x) => s + x, 7));
let sum = 0;
nums.forEach((x, i) => { sum = sum + x * i; });
console.log(sum);

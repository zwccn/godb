package gojs

import (
	"strings"
	"testing"
)

// ---- Crypto（P0）----
//
// 哈希值用标准答案（和 Node/OpenSSL 一致），不自己算一遍期望值 ——
// 否则"实现错了、期望也照着错的实现写"就自证清白了。
// gojs 不自动补分号，所以每条表达式都以 ; 结尾。

func TestCryptoHash(t *testing.T) {
	cases := []struct{ src, want string }{
		{`Crypto.md5("abc");`, "900150983cd24fb0d6963f7d28e17f72"},
		{`Crypto.sha1("abc");`, "a9993e364706816aba3e25717850c26c9cd0d89d"},
		{`Crypto.sha256("abc");`, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{`Crypto.sha512("abc");`, "ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a" +
			"2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f"},
		{`Crypto.md5("");`, "d41d8cd98f00b204e9800998ecf8427e"},
	}
	for _, c := range cases {
		want(t, c.src, c.want)
	}
}

func TestCryptoHmac(t *testing.T) {
	want(t, `Crypto.hmacSha256("key", "The quick brown fox jumps over the lazy dog");`,
		"f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8")
	want(t, `Crypto.hmacSha256("k", "m").length;`, "64")
}

func TestCryptoBase64(t *testing.T) {
	cases := []struct{ src, want string }{
		{`Crypto.base64Encode("hello");`, "aGVsbG8="},
		{`Crypto.base64Decode("aGVsbG8=");`, "hello"},
		{`Crypto.base64Encode("中文");`, "5Lit5paH"},
		{`Crypto.base64Decode("5Lit5paH");`, "中文"},
		{`Crypto.base64UrlEncode("??");`, "Pz8"}, // 无 = 填充，/ 变 _
		{`Crypto.base64UrlDecode("Pz8");`, "??"},
		{`Crypto.base64Decode("!!!");`, "null"}, // 失败返回 null，不抛错
		{`Crypto.base64UrlDecode("!!!");`, "null"},
	}
	for _, c := range cases {
		want(t, c.src, c.want)
	}
}

func TestCryptoRandom(t *testing.T) {
	// randomBytes：长度 = 2n 的 hex，且两次结果不同（真随机，不是固定种子）。
	r1 := runJS(t, `Crypto.randomBytes(8);`).String()
	r2 := runJS(t, `Crypto.randomBytes(8);`).String()
	if len(r1) != 16 || len(r2) != 16 {
		t.Errorf("randomBytes(8) 应是 16 位 hex，得到 %q / %q", r1, r2)
	}
	if r1 == r2 {
		t.Errorf("两次 randomBytes(8) 一样（%q），不像随机", r1)
	}
	if strings.Trim(r1, "0123456789abcdef") != "" {
		t.Errorf("randomBytes 含非 hex 字符: %q", r1)
	}
	// 夹取：0 → 至少 2 位，2000 → 最多 2048 位。
	if n := len(runJS(t, `Crypto.randomBytes(0);`).String()); n < 2 {
		t.Errorf("randomBytes(0) 应至少 2 位，得到 %d", n)
	}
	if n := len(runJS(t, `Crypto.randomBytes(2000);`).String()); n > 2048 {
		t.Errorf("randomBytes(2000) 应夹到 2048 位，得到 %d", n)
	}

	// uuid：标准 8-4-4-4-12 形状，版本位 4、variant 位 8/9/a/b。
	u := runJS(t, `Crypto.uuid();`).String()
	parts := strings.Split(u, "-")
	if len(parts) != 5 || len(parts[0]) != 8 || len(parts[1]) != 4 ||
		len(parts[2]) != 4 || len(parts[3]) != 4 || len(parts[4]) != 12 {
		t.Errorf("uuid 形状不对: %q", u)
	}
	if len(parts) > 2 && parts[2][0] != '4' {
		t.Errorf("uuid 版本位不是 4: %q", u)
	}
}

func TestCryptoTimingSafeEqual(t *testing.T) {
	cases := []struct{ src, want string }{
		{`Crypto.timingSafeEqual("abc", "abc");`, "true"},
		{`Crypto.timingSafeEqual("abc", "abd");`, "false"},
		{`Crypto.timingSafeEqual("abc", "abcd");`, "false"}, // 长度不同
		{`Crypto.timingSafeEqual("", "");`, "true"},
	}
	for _, c := range cases {
		want(t, c.src, c.want)
	}
}

// ---- URI 编解码（P0）----

func TestURIEncodeDecode(t *testing.T) {
	cases := []struct{ src, want string }{
		{`encodeURIComponent("a b&c");`, "a+b%26c"},
		{`decodeURIComponent("a+b%26c");`, "a b&c"},
		{`encodeURIComponent("中文");`, "%E4%B8%AD%E6%96%87"},
		{`decodeURIComponent("%E4%B8%AD%E6%96%87");`, "中文"},
		{`decodeURIComponent("%ZZ");`, "null"}, // 非法转义 → null
		// 往返
		{`decodeURIComponent(encodeURIComponent("a/b?c=1&名"));`, "a/b?c=1&名"},
	}
	for _, c := range cases {
		want(t, c.src, c.want)
	}
}

// ---- JSON.stringify 缩进（P1）----

func TestJSONStringifyIndent(t *testing.T) {
	// 数字 space：每行 2 空格嵌套；空对象/空数组不撑行。
	want(t, `JSON.stringify({a:1,b:[2,3]}, null, 2);`,
		"{\n"+
			"  \"a\": 1,\n"+
			"  \"b\": [\n"+
			"    2,\n"+
			"    3\n"+
			"  ]\n"+
			"}")
	want(t, `JSON.stringify({a:1,b:[2,3]});`, `{"a":1,"b":[2,3]}`) // 无 space 保持紧凑
	want(t, `JSON.stringify({}, null, 2);`, "{}")
	want(t, `JSON.stringify([], null, 2);`, "[]")

	// 字符串 space：用给定串缩进。
	want(t, `JSON.stringify([1,2], null, "--");`, "[\n--1,\n--2\n]")

	// 夹取：负数/大于 10 的数字，超长字符串只取前 10。
	want(t, `JSON.stringify([1], null, -3);`, "[1]")
	want(t, `JSON.stringify([1], null, 99);`, "[\n"+strings.Repeat(" ", 10)+"1\n]")
	want(t, `JSON.stringify([1], null, "abcdefghijk");`, "[\nabcdefghij1\n]")
}

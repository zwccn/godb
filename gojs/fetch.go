package gojs

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// FetchPolicy 是脚本出网的策略。宿主按配置构造它，解释器只负责照办。
//
// 为什么策略在语言层之外算：脚本能访问哪些地址是**部署决定**（这台机器在哪个网里、
// 要不要连内网接口），不是语言特性。放进来是因为校验必须发生在真正发请求的那一刻 ——
// 只有解释器知道脚本调了几次 fetch。
type FetchPolicy struct {
	MaxBytes int64
	Timeout  time.Duration

	nets  []*net.IPNet // 白名单里的 CIDR
	ips   []net.IP     // 白名单里的单个 IP
	names []string     // 白名单里的主机名（小写，精确匹配）

	// bad 记录白名单里解析失败的条目，构造时上报给调用方（不静默丢）
	bad []string
}

// NewFetchPolicy 解析白名单。
//
// 每一项可以是：CIDR（`192.168.1.0/24`）、单个 IP（`10.0.0.5`）、
// 或主机名（`api.internal`，精确匹配，不做通配 —— 通配一开就没人知道自己开了什么）。
// 解析不出来的条目不生效，但会出现在 Bad() 里，宿主要把它显示给用户。
func NewFetchPolicy(hosts []string, maxBytes int64, timeout time.Duration) *FetchPolicy {
	p := &FetchPolicy{MaxBytes: maxBytes, Timeout: timeout}
	if p.MaxBytes <= 0 {
		p.MaxBytes = 1 << 20
	}
	if p.Timeout <= 0 {
		p.Timeout = 3 * time.Second
	}
	for _, raw := range hosts {
		h := strings.TrimSpace(raw)
		if h == "" {
			continue
		}
		if strings.Contains(h, "/") {
			if _, n, err := net.ParseCIDR(h); err == nil {
				p.nets = append(p.nets, n)
				continue
			}
			p.bad = append(p.bad, raw)
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			p.ips = append(p.ips, ip)
			continue
		}
		if strings.ContainsAny(h, " \t") {
			p.bad = append(p.bad, raw)
			continue
		}
		p.names = append(p.names, strings.ToLower(h))
	}
	return p
}

// Bad 返回白名单里解析失败的条目。
func (p *FetchPolicy) Bad() []string { return p.bad }

// allowHost 判断主机名是否整条被放行（白名单里点名的主机不再看 IP）。
func (p *FetchPolicy) allowHost(host string) bool {
	h := strings.ToLower(strings.Trim(host, "[]"))
	for _, n := range p.names {
		if n == h {
			return true
		}
	}
	return false
}

// allowIP 判断一个具体地址能不能连。
//
// 规则一句话：**公网放行，内网要白名单**。内网包含回环、私有段、链路本地、
// 组播、未指定地址和 IPv6 唯一本地地址 —— 漏掉任何一类都等于给 SSRF 留门。
func (p *FetchPolicy) allowIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	for _, n := range p.nets {
		if n.Contains(ip) {
			return true
		}
	}
	for _, want := range p.ips {
		if want.Equal(ip) {
			return true
		}
	}
	return !isPrivateIP(ip)
}

// isPrivateIP 判断"不该默认访问"的地址。
func isPrivateIP(ip net.IP) bool {
	switch {
	case ip.IsLoopback(), ip.IsPrivate(), ip.IsUnspecified(),
		ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(),
		ip.IsInterfaceLocalMulticast(), ip.IsMulticast():
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		// 0.0.0.0/8、100.64/10（运营商级 NAT，云上常被当内网用）、
		// 192.0.0.0/24（协议保留）
		if v4[0] == 0 {
			return true
		}
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
		if v4[0] == 192 && v4[1] == 0 && v4[2] == 0 {
			return true
		}
		return false
	}
	// IPv6：fc00::/7 唯一本地地址
	if len(ip) == net.IPv6len && ip[0]&0xfe == 0xfc {
		return true
	}
	return false
}

// SetFetch 装上出网策略并注册全局 fetch。
//
// 传 nil 表示"没开"：仍然注册 fetch，但一调就报一句能看懂的话 ——
// 让脚本拿到「未开启出网」而不是「fetch 未定义」，后者会让人以为写错了名字。
func (in *Interp) SetFetch(p *FetchPolicy) {
	in.fetch = p
	in.globals.Set("fetch", NewNative("fetch", in.fetchCall))
}

// FetchEnabled 报告当前运行时是否允许出网。
func (in *Interp) FetchEnabled() bool { return in.fetch != nil }

// fetchJSON 是返回给脚本的响应对象形状：
//
//	r.status / r.ok / r.headers / r.body / r.json()
//	r.error 非 null 表示没连上（超时、DNS 失败、连接被拒）
//
// 为什么用 error 字段而不是像 db.try 那样返回 [res, err]：fetch 的结果几乎总是
// 先看状态码再看体，元组会让人写成 `const [r, e] = fetch(...)` 然后忘掉 e。
// 而"地址被策略拒绝"是另一类事（写错了代码或被配置挡住），那个**直接抛错**，
// 不能让人用 if (r.error) 糊过去。
func (in *Interp) fetchCall(args []Value) (Value, error) {
	if in.fetch == nil {
		return Null, fmt.Errorf("脚本出网未开启：在设置页「性能 → 脚本」勾选「允许出网」，或配置文件改 jsapp.fetch.enabled")
	}
	urlStr := argString(args, 0)
	if urlStr == "" {
		return Null, fmt.Errorf("fetch 需要第一个参数是网址，比如 fetch(\"https://api.example.com/x\")")
	}

	var opts *Object
	if len(args) > 1 {
		if o, ok := args[1].(*Object); ok {
			opts = o
		}
	}

	method := "GET"
	headers := map[string]string{}
	body := ""
	timeout := in.fetch.Timeout
	if opts != nil {
		if v := opts.Get("method"); !isNullish(v) {
			method = strings.ToUpper(toString(v))
		}
		if h, ok := opts.Get("headers").(*Object); ok {
			for _, k := range h.Keys() {
				headers[k] = toString(h.Get(k))
			}
		}
		if v := opts.Get("body"); !isNullish(v) {
			body = toString(v)
		}
		if v := opts.Get("timeoutMs"); !isNullish(v) && toNumber(v) > 0 {
			timeout = time.Duration(toNumber(v)) * time.Millisecond
		}
	}
	// 脚本总超时兜底：fetch 不能比整段脚本活得更久
	if d := in.Remaining(); d > 0 && d < timeout {
		timeout = d
	}

	req, err := http.NewRequest(method, urlStr, strings.NewReader(body))
	if err != nil {
		return Null, fmt.Errorf("fetch 的网址不合法：%v", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{
		Timeout:   timeout,
		Transport: in.fetchTransport(),
		// 不跟随环境代理：代理一设，前面那套地址校验就形同虚设了
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("重定向超过 3 次")
			}
			return nil
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		// 被策略拒了要抛：那是"你写了不该写的地址"，不能让人用 if (r.error) 糊过去。
		// 连不上（超时、DNS、对方拒绝）不抛：那是网络问题，脚本自己决定要不要降级。
		var blocked *fetchBlocked
		if errors.As(err, &blocked) {
			return Null, blocked
		}
		return in.newFetchResult(0, nil, "", err.Error(), false), nil
	}
	defer resp.Body.Close()

	// 多读 1 字节用来判断"是不是被截断了"，比读完再量省一次分配
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, in.fetch.MaxBytes+1))
	truncated := int64(len(raw)) > in.fetch.MaxBytes
	if truncated {
		raw = raw[:in.fetch.MaxBytes]
	}

	hs := NewObject()
	for k, vs := range resp.Header {
		hs.Set(strings.ToLower(k), String(strings.Join(vs, ", ")))
	}
	msg := ""
	if readErr != nil {
		msg = readErr.Error()
	}
	return in.newFetchResult(resp.StatusCode, hs, string(raw), msg, truncated), nil
}

// fetchTransport 造一个"每跳都校验地址"的 Transport。
//
// 关键在 DialContext：域名解析与地址检查放在这里，**拨号用的是检查过的那个 IP**。
// 先 LookupIP 再让 http 自己解析会留下 DNS rebinding 的窗口（两次解析结果可以不同）。
func (in *Interp) fetchTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if !in.fetch.allowHost(host) {
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, fmt.Errorf("解析 %s 失败：%v", host, err)
				}
				var ok net.IP
				for _, ipa := range ips {
					if in.fetch.allowIP(ipa.IP) {
						ok = ipa.IP
						break
					}
				}
				if ok == nil {
					return nil, &fetchBlocked{msg: fmt.Sprintf(
						"地址 %s 指向内网（%s），被出网策略拒绝 —— 要访问就在设置页的内网白名单里加上它",
						host, firstIP(ips))}
				}
				host = ok.String()
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
		},
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 5 * time.Second,
		DisableKeepAlives:   true, // 一请求一运行时，连接池留着也没人复用
		MaxIdleConns:        0,
	}
}

// newFetchResult 造响应对象。
func (in *Interp) newFetchResult(status int, headers *Object, body, errMsg string, truncated bool) *Object {
	o := NewObject()
	o.Set("status", Number(status))
	o.Set("ok", Bool(status >= 200 && status < 300))
	if headers == nil {
		headers = NewObject()
	}
	o.Set("headers", headers)
	o.Set("body", String(body))
	o.Set("error", orNull(errMsg))
	o.Set("json", nativeMethod("json", func([]Value) (Value, error) {
		if body == "" {
			return Null, nil
		}
		v, err := ParseJSON(body)
		if err != nil {
			return Null, nil // 解析不了就是 null，别让"对方返回了 HTML"把脚本打断
		}
		return v, nil
	}))
	// 被上限截断时给出标记：让人知道"拿到的不是全部"，而不是以为对方就返回这么多
	o.Set("truncated", Bool(truncated))
	return o
}

// fetchBlocked 是"被策略拒绝"的标记错误，用来和普通网络错误区分开。
type fetchBlocked struct{ msg string }

func (e *fetchBlocked) Error() string { return e.msg }

// firstIP 只用于报错文案。
func firstIP(list []net.IPAddr) string {
	if len(list) == 0 {
		return "无解析结果"
	}
	return list[0].IP.String()
}

func orNull(s string) Value {
	if s == "" {
		return Null
	}
	return String(s)
}

// Remaining 返回脚本剩余的可用时间。没设超时返回 0。
func (in *Interp) Remaining() time.Duration {
	if in.deadline.IsZero() {
		return 0
	}
	d := time.Until(in.deadline)
	if d < 0 {
		return 0
	}
	return d
}

// Package site 把"这个请求属于哪个站点"放进请求上下文。
//
// 单独成包是为了不制造循环依赖：netsrv（监听器知道站点）写它，web（路由与
// 根目录）读它，两边都不能 import 对方。
package site

import (
	"context"
	"net/http"
)

type key struct{}

// With 给请求打上站点标记。
func With(name string, next http.Handler) http.Handler {
	if name == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), key{}, name)))
	})
}

// Of 取请求所属站点；没有标记返回空串（调用方自己决定默认值）。
func Of(r *http.Request) string {
	if r == nil {
		return ""
	}
	if v, ok := r.Context().Value(key{}).(string); ok {
		return v
	}
	return ""
}

// NewContext 给请求上下文单独打上站点标记。
//
// 试运行（/api/jsapp/run）要跑「某个站点」的脚本，而它复用控制台这条请求：
// 上下文里带的是控制台自己的站点，不改的话在 blog 里点运行，跑的是 default
// 下的同名文件（不存在或还是旧版），看着像"改了没生效"。
func NewContext(ctx context.Context, name string) context.Context {
	if name == "" {
		return ctx
	}
	return context.WithValue(ctx, key{}, name)
}

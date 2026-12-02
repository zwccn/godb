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

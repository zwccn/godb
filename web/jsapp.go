package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"godb/gojs"
)

// maxScriptBytes 是单个脚本的大小上限。
//
// 脚本是"人手写的接口"，正常几 KB。设上限是为了挡住误放进去的大文件（比如有人
// 把打包产物丢进 web/），读进内存再解析会白白吃掉几十 MB。
const maxScriptBytes = 1 << 20

// handleJSApp 处理 /app/* —— 把 URL 映射到 <data>/web/ 下的脚本并执行。
//
// 为什么挂在 ServeMux 的 "/app/" 上而不是加进静态资源目录：控制台前端是 embed
// 进二进制的只读资源，脚本是数据目录里可改的文件，两者生命周期完全不同。
// 用前缀分开之后，静态资源那条路径（"/"）完全不受影响。
//
// 注意 http.ServeMux 按最长前缀匹配，"/app/" 比 "/" 长，所以不会被静态资源吃掉。
func (s *Server) handleJSApp(w http.ResponseWriter, r *http.Request) {
	if s.DB == nil {
		http.Error(w, "500: 没有可用的库", http.StatusInternalServerError)
		return
	}
	// 关掉时按 404 处理，而不是 403：这个功能整体不存在，不该让外部知道
	// 「这里本来有个脚本引擎，只是被关了」。单元测试里 Config 是 nil（没挂
	// 配置文件），当作启用。
	if s.Config != nil && !s.Config.Get().JS.EnabledOn() {
		http.Error(w, "404 not found", http.StatusNotFound)
		return
	}

	// 取绝对路径：ResolveScript 内部会把 root 转成绝对路径再拼，如果这里留着
	// 相对路径（-data 参数原样给的就是相对的），后面 filepath.Rel 会因为
	// 「一个相对一个绝对」直接失败，脚本名就退化成整条绝对路径。
	webRoot := gojs.WebRoot(s.DB.Dir())
	if abs, err := filepath.Abs(webRoot); err == nil {
		webRoot = abs
	}
	// 先去 "/app"，再去前导斜杠：这样 "/app" 和 "/app/" 都会得到空串（跑 index），
	// "/app/api/x" 得到 "api/x"。只 TrimPrefix "/app/" 的话，请求 "/app" 会剩下
	// "/app"，最后去找 app.js —— 明明是这个前缀的根，却报 404。
	urlPath := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/app"), "/")

	script, err := gojs.ResolveScript(webRoot, urlPath)
	if err != nil {
		switch {
		case errors.Is(err, gojs.ErrForbidden):
			// 403 而不是 404：越界是"试图访问不该访问的地方"，
			// 和"文件不存在"性质不同，混成 404 会把攻击尝试伪装成打字错误。
			log.Printf("[app] %s %s 403 %v", r.Method, r.URL.Path, err)
			http.Error(w, "403 forbidden: 路径越界", http.StatusForbidden)
		case errors.Is(err, gojs.ErrNotFound):
			http.Error(w, "404 not found: 没有这个脚本", http.StatusNotFound)
		default:
			log.Printf("[app] %s %s 500 %v", r.Method, r.URL.Path, err)
			http.Error(w, "500 internal error", http.StatusInternalServerError)
		}
		return
	}

	s.runScript(w, r, webRoot, script)
}

// runScript 执行一次脚本。
//
// M0 阶段只验证链路：URL → 文件 → 能读到内容。解释器接进来之后，这里会变成
//
//	rt := gojs.NewRuntime(...)      // 一次性运行时
//	rt.SetGlobal("Request", ...)    // 注入宿主对象
//	err := rt.Run(src, filename)    // 执行
//	// 把 rt 写下的响应真正发出去
//
// 现在返回的这段占位内容刻意带上脚本名和文件大小，方便肉眼确认"路由找对了"。
func (s *Server) runScript(w http.ResponseWriter, r *http.Request, webRoot, script string) {
	src, err := readScript(script)
	if err != nil {
		log.Printf("[app] %s %s 500 读取脚本失败: %v", r.Method, r.URL.Path, err)
		http.Error(w, "500 internal error: 读取脚本失败", http.StatusInternalServerError)
		return
	}

	rel, relErr := filepath.Rel(webRoot, script)
	if relErr != nil {
		rel = script
	}
	rel = filepath.ToSlash(rel)

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	// 占位响应：M1 接上解释器后整段替换掉。
	msg := "gojs 骨架已就位\n\n" +
		"脚本: web/" + rel + "\n" +
		"大小: " + strconv.Itoa(len(src)) + " 字节\n" +
		"请求: " + r.Method + " " + r.URL.Path + "\n\n" +
		"路由、路径解析、文件查找都通了。接上解释器就能真正执行脚本。\n"
	_, _ = w.Write([]byte(msg))
}

// readScript 读脚本源码，带大小上限。
func readScript(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size() > maxScriptBytes {
		return nil, fmt.Errorf("脚本 %d 字节，超过上限 %d", st.Size(), maxScriptBytes)
	}
	return os.ReadFile(path)
}

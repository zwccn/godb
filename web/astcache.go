package web

import (
	"os"
	"sync"
	"time"

	"godb/gojs"
)

// astCache 缓存脚本解析出来的语法树（M3-04）。
//
// 一请求一运行时意味着每次都要 Parse 一遍：脚本几 KB 时是几十微秒，
// 但它和"SQL 执行"是同一笔账上的成本，脚本一复杂（上百行 + require 几个模块）
// 就会变成几百微秒 —— 而这部分是纯重复劳动，完全可以省掉。
//
// 失效判据用 mtime + size，不读内容比对：文件是用户用编辑器改的，
// 保存几乎必然改变 mtime；而"mtime 没变但内容变了"只可能发生在人为改系统时钟，
// 那时宁可多跑一次 Parse 也不会出错（最坏是缓存不命中，不是用错树）。
type astCache struct {
	mu sync.Mutex
	m  map[string]*astEntry
}

type astEntry struct {
	mod  time.Time
	size int64
	prog *gojs.Program
}

// scriptAST 是进程级缓存：键是脚本的绝对路径。
//
// 不用挂在 Server 上：Server 可能因配置热切换重建，而语法树跟数据目录走，
// 与"哪个 Server 实例"无关。多个测试用不同的临时目录，键天然不冲突。
var scriptAST = &astCache{m: map[string]*astEntry{}}

// get 取（或解析）一个脚本的语法树。
//
// 语法错误**不缓存**：报错时要让人看到的是"这次读到的文件"的问题，
// 缓存住错误反而会在用户改好之后仍然报旧错（mtime 变了确实会失效，
// 但缓存错误没有收益，不如省掉这条分支）。
func (c *astCache) get(path string, st os.FileInfo, src []byte, name string) (*gojs.Program, error) {
	mod, size := st.ModTime(), st.Size()

	c.mu.Lock()
	if e := c.m[path]; e != nil && e.size == size && e.mod.Equal(mod) {
		prog := e.prog
		c.mu.Unlock()
		return prog, nil
	}
	c.mu.Unlock()

	prog, err := gojs.Parse(name, string(src))
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if len(c.m) >= 512 {
		// 脚本数量超过 512 说明这个目录被程序化生成过；整体丢弃比维护 LRU 简单，
		// 代价只是接下来每个脚本多解析一次。
		c.m = make(map[string]*astEntry, 512)
	}
	c.m[path] = &astEntry{mod: mod, size: size, prog: prog}
	c.mu.Unlock()
	return prog, nil
}

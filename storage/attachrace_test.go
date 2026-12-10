package storage

// attachPages 会在「首次写某张表」和「VACUUM FULL 换完文件」时，把 td.pages /
// td.tbl 这一组字段整体换掉。这几个字段**时刻有人读**：
//
//   - 取行（rowAt）—— 每次点查/扫描
//   - 后台整理巡检（tablesNeedingVacuum）—— 每 60 秒
//   - 监控（TableSizes / PageCount）—— 面板轮询
//
// 以前读侧只持 loadMu（或干脆无锁），CI 的 -race 报的正是
// 「attachPages 写 vs tablesNeedingVacuum 读」。窗口很窄，后果却不轻：
// 后台整理线程拿到半挂载的页表去碰页文件指针 → 后台 goroutine panic →
// 整个进程退出（不是"读个脏值"那么轻）。
//
// 修法：写侧自持 pageMu（attachPages），已持锁的调用方（rewrite.go 在
// lockPages() 之后换文件）走 attachPagesLocked；读侧读 pages 一律先拿锁。
//
// 本机没装 gcc 跑不了 -race，这条只能靠 CI 钉住。这个测试同时守两件事：
// ① 竞争数据被 -race 看见；② 两条加锁路径不会互相锁死。

import (
	"testing"
	"time"
)

func TestAttachPagesWhileInspecting(t *testing.T) {
	s, dir := newSizesStore(t, "tpa")
	defer s.Close()
	insertRows(t, s, "tpa", 1, 5)

	key := cleanName("tpa")
	td := s.Data[key]
	if td == nil || td.pages == nil {
		t.Fatal("表没挂上页文件")
	}
	tbl, ok := s.Cat.Get("tpa")
	if !ok {
		t.Fatal("catalog 里没有 tpa")
	}

	// 写侧：反复「关掉 → 挂回」，把 attachPages 的写路径跑 200 遍。
	// 真正的首次挂载只发生一次（窗口太窄抓不住），这样循环能把竞争放大。
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			select {
			case <-stop:
				return
			default:
			}
			td.lockPages()
			td.closePages()
			err := td.attachPagesLocked(dir, td.id, tbl, s.Budget, s.idxGen[key])
			td.unlockPages()
			if err != nil {
				t.Errorf("第 %d 轮 attachPagesLocked：%v", i, err)
				return
			}
		}
	}()

	deadline := time.After(30 * time.Second)
	for {
		select {
		case <-done:
			// 收尾：挂回来之后读侧应能给出正常值
			if _, idx := s.PageCount("tpa"); idx < 0 {
				t.Fatalf("索引页数为负：%d", idx)
			}
			return
		case <-deadline:
			close(stop)
			t.Fatal("读侧 30 秒没等到写侧结束：attachPages 与巡检可能互相锁死")
		default:
		}
		// 三个读侧轮着来，和线上节奏一致
		for _, ts := range s.TableSizes() {
			if ts.Pages < 0 || ts.Rows < 0 {
				t.Fatalf("%s 读到撕裂值：rows=%d pages=%d", ts.Name, ts.Rows, ts.Pages)
			}
		}
		s.PageCount("tpa")
		_ = s.tablesNeedingVacuum()
	}
}

// 同一张表在「已挂载」状态下反复 attachPages（幂等路径）也不能和读打架：
// 这条路径会先读 td.pages 判空，正是竞争点之一。
func TestAttachPagesIdempotentWhileInspecting(t *testing.T) {
	s, dir := newSizesStore(t, "tpb")
	defer s.Close()
	insertRows(t, s, "tpb", 1, 3)

	key := cleanName("tpb")
	td := s.Data[key]
	tbl, _ := s.Cat.Get("tpb")

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 500; i++ {
			if err := td.attachPages(dir, td.id, tbl, s.Budget, s.idxGen[key]); err != nil {
				t.Errorf("第 %d 轮 attachPages：%v", i, err)
				return
			}
		}
	}()

	deadline := time.After(30 * time.Second)
	for {
		select {
		case <-done:
			if _, _ = s.PageCount("tpb"); td.pages == nil {
				t.Fatal("幂等调用把页文件弄丢了")
			}
			return
		case <-deadline:
			t.Fatal("幂等 attachPages 与读侧可能互相锁死")
		default:
		}
		_ = s.TableSizes()
		s.PageCount("tpb")
		_ = s.tablesNeedingVacuum()
	}
}

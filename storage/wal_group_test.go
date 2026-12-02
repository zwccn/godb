package storage

import (
	"sync"
	"testing"
	"time"
)

// 组提交：N 个并发提交只应该触发很少的几次 fsync。
//
// 为什么要专门测 WAL 这一层：db 层那个并发测试（TestGroupCommitCoalescesFsync）
// 是**统计性**的 —— 机器 fsync 很快、调度又刚好错开时，每轮都可能观察不到合并，
// 于是那个断言时不时红一次。这里用 testSyncDelay 把 leader 的 fsync 拖慢，
// 让其他提交必然排进同一批，结果是确定的。
func TestWalGroupCommitCoalesces(t *testing.T) {
	w, err := openWAL(t.TempDir(), 1)
	if err != nil {
		t.Fatalf("openWAL: %v", err)
	}
	defer w.Close()

	// 让 leader 在 fsync 里卡 40ms：这个窗口内到的提交都会被合并
	old := testSyncDelay
	testSyncDelay = 40 * time.Millisecond
	defer func() { testSyncDelay = old }()

	const n = 8
	seqs := make([]int64, n)
	for i := 0; i < n; i++ {
		seq, err := w.Append([]walRec{{Tx: int64(i + 1), Gen: 1, Op: opCommit}})
		if err != nil {
			t.Fatalf("Append: %v", err)
		}
		seqs[i] = seq
	}

	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = w.SyncTo(seqs[i])
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("第 %d 个 SyncTo: %v", i, err)
		}
	}

	runs := w.SyncProfile().Runs
	// leader 在 40ms 里最多多刷一两轮（等待期间又有新写入时会接着刷），
	// 但绝不该接近 n —— 那就是没合并。
	if runs > 2 {
		t.Errorf("%d 个并发提交触发了 %d 次 fsync，组提交没生效", n, runs)
	}
	t.Logf("%d 个并发提交 → %d 次 fsync", n, runs)
}

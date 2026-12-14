package config

import (
	"strings"
	"testing"
)

// v1 配置文件（早期版本生成）升级到最新版时：并发上限要补齐成出厂默认
// （比的是 Default()，不是写死的数字 —— 默认值调过一次，钉死会让这条测试变成
// 「改默认值就要改测试」的负担），但等锁 / 排队超时不能再被固化回 3 秒
// —— v3 起出厂默认是「不限」。
func TestMigrateV1ToLatest(t *testing.T) {
	// 这是真实生产文件的形状：有 version=1、没有 performance、没有 timeouts。
	c := Config{
		Version: 1,
		Storage: Storage{CheckpointCommits: 128, CheckpointSeconds: 60, CheckpointWALMB: 64},
		Network: Network{HTTPPort: 8080, PGEnabled: true, PGPort: 6432},
		Auth:    Auth{User: "godb"},
	}
	c.Normalize()

	if c.Version != Version {
		t.Errorf("版本 = %d，期望 %d", c.Version, Version)
	}
	if c.Timeouts.LockWaitSec != 0 {
		t.Errorf("等锁超时 = %d，期望 0（v3 起默认不限）", c.Timeouts.LockWaitSec)
	}
	if c.Timeouts.QueueWaitSec != 0 {
		t.Errorf("排队超时 = %d，期望 0（v3 起默认不限）", c.Timeouts.QueueWaitSec)
	}
	if def := Default().Performance; c.Performance.MaxConcurrent != def.MaxConcurrent ||
		c.Performance.MaxQueued != def.MaxQueued {
		t.Errorf("并发上限 = %d/%d，期望跟出厂默认一致（%d/%d）",
			c.Performance.MaxConcurrent, c.Performance.MaxQueued,
			def.MaxConcurrent, def.MaxQueued)
	}
	// 慢 SQL / 慢事务是新增的保护，默认不限
	if c.Timeouts.SlowSQLSec != 0 || c.Timeouts.SlowTxIdleSec != 0 {
		t.Errorf("慢SQL/慢事务超时应默认为 0，实际 %d/%d",
			c.Timeouts.SlowSQLSec, c.Timeouts.SlowTxIdleSec)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("迁移后的配置不合法: %v", err)
	}
}

// 已经写过 performance 的 v1 文件（waitTimeoutMs=5000）要按毫秒换算成秒。
func TestMigrateV1WaitTimeout(t *testing.T) {
	c := Config{
		Version:     1,
		Performance: Performance{MaxConcurrent: 8, MaxQueued: 64, WaitTimeoutMs: 5000},
	}
	c.Normalize()
	if c.Timeouts.QueueWaitSec != 5 {
		t.Errorf("排队超时 = %d，期望 5", c.Timeouts.QueueWaitSec)
	}
	if c.Performance.MaxConcurrent != 8 || c.Performance.MaxQueued != 64 {
		t.Errorf("不该覆盖用户已设的并发上限：%+v", c.Performance)
	}
	if c.Performance.WaitTimeoutMs != 0 {
		t.Errorf("废弃字段应清零，实际 %d", c.Performance.WaitTimeoutMs)
	}
}

// v2 → v3：v2 的出厂默认 3 秒会原样写进文件，和「用户手设 3 秒」分不开。
// 约定是：恰好等于 3 的视为没动过，迁成「不限」；其它值保留。
func TestMigrateV2Timeouts(t *testing.T) {
	c := Config{
		Version:     2,
		Performance: Performance{MaxConcurrent: 32, MaxQueued: 256},
		Timeouts:    Timeouts{LockWaitSec: 3, QueueWaitSec: 3},
	}
	c.Normalize()
	if c.Version != Version {
		t.Errorf("版本 = %d，期望 %d", c.Version, Version)
	}
	if c.Timeouts.LockWaitSec != 0 || c.Timeouts.QueueWaitSec != 0 {
		t.Errorf("v2 的出厂 3 秒应迁成不限，实际 %d/%d",
			c.Timeouts.LockWaitSec, c.Timeouts.QueueWaitSec)
	}

	// 用户自己设的值不能被这次迁移抹掉。
	c = Config{
		Version:     2,
		Performance: Performance{MaxConcurrent: 32, MaxQueued: 256},
		Timeouts:    Timeouts{LockWaitSec: 30, QueueWaitSec: 5},
	}
	c.Normalize()
	if c.Timeouts.LockWaitSec != 30 || c.Timeouts.QueueWaitSec != 5 {
		t.Errorf("用户显式设置的值被改写了：%+v", c.Timeouts)
	}
}

// v3 → v4：缓冲池默认从 1024 页提到 4096 页，做法和 v3 的超时迁移一样
// —— 恰好等于旧默认的视为没动过，其它值（含 0 = 用默认）原样保留。
func TestMigrateV3BufferPool(t *testing.T) {
	c := Config{Version: 3, Storage: Storage{BufferPoolPages: 1024}}
	c.Normalize()
	if c.Storage.BufferPoolPages != 4096 {
		t.Errorf("旧默认 1024 页应迁成 4096，实际 %d", c.Storage.BufferPoolPages)
	}
	if c.Version != Version {
		t.Errorf("版本 = %d，期望 %d", c.Version, Version)
	}

	// 用户自己调过的值不能被这次迁移抹掉。
	c = Config{Version: 3, Storage: Storage{BufferPoolPages: 2048}}
	c.Normalize()
	if c.Storage.BufferPoolPages != 2048 {
		t.Errorf("用户显式设置的页数被改写了：%d", c.Storage.BufferPoolPages)
	}
}

// v4 → v5：控制台从 default 里拆出来独占 18000，default 降为 18001 的
// 普通站点。只认"看起来没动过"的形状，用户加过站点/改过端口的一行不碰。
func TestMigrateV4SplitConsoleSite(t *testing.T) {
	c := Config{
		Version: 4,
		Network: Network{HTTPPort: 18000},
		MainSite: DefaultSiteName,
		Sites: []Site{{
			Name: DefaultSiteName, Port: 18000, HTTPSPort: 18443,
			CertSource: "ca", Hosts: []string{"localhost", "127.0.0.1"},
		}},
	}
	c.Normalize()
	if c.Version != Version {
		t.Errorf("版本 = %d，期望 %d", c.Version, Version)
	}
	if !strings.EqualFold(c.MainSite, ConsoleSiteName) {
		t.Errorf("mainSite = %q，期望 %q", c.MainSite, ConsoleSiteName)
	}
	if len(c.Sites) != 2 {
		t.Fatalf("应有 console + default 两个站点，实际 %d", len(c.Sites))
	}
	var def, con *Site
	for i := range c.Sites {
		switch {
		case c.Sites[i].Name == DefaultSiteName:
			def = &c.Sites[i]
		case c.Sites[i].Name == ConsoleSiteName:
			con = &c.Sites[i]
		}
	}
	if def == nil || con == nil {
		t.Fatalf("console/default 站点缺失: %+v", c.Sites)
	}
	if def.Port != 18001 {
		t.Errorf("default 端口 = %d，期望 18001", def.Port)
	}
	if def.HTTPSPort != 0 || len(def.Hosts) != 0 {
		t.Errorf("default 应交出 HTTPS/hosts，实际 https=%d hosts=%v", def.HTTPSPort, def.Hosts)
	}
	if con.Port != 18000 {
		t.Errorf("console 端口 = %d，期望 18000", con.Port)
	}
	if con.HTTPSPort != 0 {
		t.Errorf("console 不该继承 HTTPS（新站点没有证书），实际 %d", con.HTTPSPort)
	}
	if len(con.Hosts) != 2 {
		t.Errorf("console 应继承通用域名，实际 %v", con.Hosts)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("迁移后的配置不合法: %v", err)
	}
}

// 用户已经加过站点或改过端口：形状不匹配，v5 迁移不能动它。
func TestMigrateV4SkipsCustomizedSites(t *testing.T) {
	c := Config{
		Version: 4,
		Network: Network{HTTPPort: 9000},
		MainSite: DefaultSiteName,
		Sites: []Site{
			{Name: DefaultSiteName, Port: 9000},
			{Name: "blog", Port: 9001},
		},
	}
	c.Normalize()
	if len(c.Sites) != 2 {
		t.Fatalf("自定义站点被改动: %+v", c.Sites)
	}
	if !strings.EqualFold(c.MainSite, DefaultSiteName) {
		t.Errorf("mainSite 不应被改: %q", c.MainSite)
	}
	for _, s := range c.Sites {
		if s.Name == ConsoleSiteName {
			t.Errorf("不该凭空插入 console 站点: %+v", c.Sites)
		}
	}
}

// 已经是最新版的配置不能再被迁移逻辑改写：用户把超时显式设成 0（不限）
// 是一个合法选择，重启后必须还是 0。
func TestLatestConfigKeepsExplicitZero(t *testing.T) {
	c := Config{
		Version:     Version,
		Performance: Performance{MaxConcurrent: 16, MaxQueued: 32},
		Timeouts:    Timeouts{SlowSQLSec: 0, SlowTxIdleSec: 0, LockWaitSec: 0, QueueWaitSec: 0},
	}
	c.Normalize()
	if c.Timeouts.LockWaitSec != 0 || c.Timeouts.QueueWaitSec != 0 {
		t.Errorf("最新版的「不限」被改写了：%+v", c.Timeouts)
	}
	if c.Performance.MaxConcurrent != 16 {
		t.Errorf("最新版的并发上限被改写了: %d", c.Performance.MaxConcurrent)
	}
}

// 四个超时的取值域：0 = 不限，超过 24 小时必须报错。
func TestTimeoutsValidate(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatalf("默认配置不合法: %v", err)
	}
	c.Timeouts.SlowTxIdleSec = -1
	if err := c.Validate(); err == nil {
		t.Error("负值应该报错")
	}
	c = Default()
	c.Timeouts.QueueWaitSec = 86401
	if err := c.Validate(); err == nil {
		t.Error("超过 86400 秒应该报错")
	}
}

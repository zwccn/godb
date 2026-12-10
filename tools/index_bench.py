#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""big_demo 索引基准：证明「有索引 / 没索引」差在哪，数字可复跑。

用法（服务要在跑，默认库得有 big_demo）：

    python tools/index_bench.py              # 只读：看执行计划 + 计时
    python tools/index_bench.py --drop       # 额外做一次「删掉 v 索引」的对比（会重建）

**--drop 是有写操作的**：它会 DROP INDEX big_ix_v、测完再 CREATE INDEX 回来。
5 万行的表重建索引大约几百毫秒，但如果它正在被别人用着，这几百毫秒里
`where v = ...` 会退化成全表扫。演示库里可以跑，生产库别跑。

背景（为什么这张表适合演示）：
  big_demo 是 (id integer, v text)，5 万行，v 是唯一的（user_1 .. user_50000）。
  id 上有主键索引、v 上有二级索引 big_ix_v。等值查 v 走 Index Scan，
  前缀 like 只能 Seq Scan —— 两条路的耗时差就是索引的价值。

读数的口径：
  - 先热身 2 次（第一次要建连、加载表、暖页池，跑进去会污染统计）
  - 再跑 N 次，报**中位数**与**最小值**
  - 最小值更接近引擎本身的速度；中位数含 HTTP 建连与 GC 抖动
  - 想看纯引擎耗时就用 SQL 客户端直连 PG 端口，别走 HTTP
"""

import argparse
import json
import statistics
import time
import urllib.request

BASE = "http://127.0.0.1:8080/api/query"
DB = "godb"          # big_demo 在默认库；库名靠 cookie 选，不是 ?db=
COOKIE = "godb_db=" + DB
ROUNDS = 9
WARMUP = 2


def q(sql):
    body = json.dumps({"sql": sql}).encode("utf-8")
    req = urllib.request.Request(BASE, data=body, method="POST")
    req.add_header("Content-Type", "application/json")
    req.add_header("Cookie", COOKIE)
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    t = time.perf_counter()
    with opener.open(req, timeout=300) as r:
        d = json.loads(r.read().decode("utf-8"))
    ms = (time.perf_counter() - t) * 1000
    if "error" in d:
        raise RuntimeError(d["error"].get("message") or d["error"])
    res = d["results"][0]
    return ms, (res.get("rows") or [])


def plan(sql):
    _, rows = q("explain " + sql)
    lines = [str(r[0]) for r in rows]
    kind = "索引"
    joined = " ".join(lines)
    if "Seq Scan" in joined:
        kind = "全表扫"
    elif "Index Scan" in joined:
        kind = "索引"
    return kind, lines


def bench(name, sql):
    for _ in range(WARMUP):
        q(sql)
    ts, n = [], 0
    for _ in range(ROUNDS):
        ms, rows = q(sql)
        ts.append(ms)
        n = len(rows)
    kind, _ = plan(sql)
    print("  %-30s %-6s 中位 %7.1f ms  最快 %7.1f ms  返回 %d 行"
          % (name, kind, statistics.median(ts), min(ts), n))
    return statistics.median(ts), min(ts)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--drop", action="store_true", help="额外做一次删索引对比（有写操作）")
    ap.add_argument("--db", default=DB)
    args = ap.parse_args()
    global COOKIE
    COOKIE = "godb_db=" + args.db

    _, rows = q("select count(1) as n from big_demo")
    print("big_demo 行数：%s" % (rows[0][0] if rows else "?"))

    print("\n[1] 执行计划（一眼看出走哪条路）")
    for sql in [
        "select * from big_demo where v = 'user_49999'",
        "select * from big_demo where id = 49999",
        "select * from big_demo where v like 'user_499%'",
    ]:
        kind, lines = plan(sql)
        print("  %-42s → %s" % (sql, kind))
        for ln in lines:
            print("      " + ln.strip())

    print("\n[2] 计时（热身 %d 次，取 %d 次）" % (WARMUP, ROUNDS))
    base = {}
    base["eq_idx"] = bench("等值 v（二级索引）", "select * from big_demo where v = 'user_49999'")
    base["eq_pk"] = bench("等值 id（主键）", "select * from big_demo where id = 49999")
    base["prefix"] = bench("前缀 like（全表扫）", "select * from big_demo where v like 'user_499%'")
    base["suffix"] = bench("后缀 like（全表扫）", "select * from big_demo where v like '%9999'")

    if base["eq_idx"][1] > 0 and base["prefix"][1] > 0:
        print("\n  等值走索引 vs 前缀全表扫（按最快一次算）：%.1f 倍"
              % (base["prefix"][1] / max(base["eq_idx"][1], 0.001)))

    if not args.drop:
        print("\n（想看「删掉索引之后」的对比，加 --drop；会重建索引）")
        return

    print("\n[3] 删掉 big_ix_v 再测一次（测完重建）")
    try:
        q("drop index big_ix_v")
        none = bench("等值 v（无索引）", "select * from big_demo where v = 'user_49999'")
        if none[1] > 0 and base["eq_idx"][1] > 0:
            print("\n  索引带来的提速（按最快一次算）：%.1f 倍" % (none[1] / base["eq_idx"][1]))
    finally:
        # 无论上面怎么炸，索引都要建回来 —— 少了它后面所有 v 查询都会退化
        t0 = time.perf_counter()
        q("create index big_ix_v on big_demo (v)")
        print("  已重建 big_ix_v（%.0f ms）" % ((time.perf_counter() - t0) * 1000))


if __name__ == "__main__":
    main()

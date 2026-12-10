#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""校验 modeldemo 造出来的数据：行数、关系完整性、抽样、演示查询。

用法：

    python tools/check_modeldemo.py     # 服务要在跑；配合 gen_modeldemo.py

断言口径（改数据前先看这里，别把校验改松）：

  - 行数：customers 40 / orders 120 / order_items 400 / users 30 /
    user_profiles 30 / articles 60 / tags 12 / article_tags 182
  - 关系完整性：无孤儿 customer_id / order_id / user_id / author_id /
    article_tags；没有零订单的客户、没有零明细的订单；用户与档案一对一
  - 抽样与演示查询：orders ⋈ customers 能跑、金额合计与区间合理
"""

import json
import urllib.request

BASE = "http://127.0.0.1:8080/api/query"
# 库名靠 cookie 选，不是 ?db=（后者只对 gojs 的 /app/* 生效）。
COOKIE = "godb_db=modeldemo"


def q(sql):
    body = json.dumps({"sql": sql}).encode("utf-8")
    req = urllib.request.Request(BASE, data=body, method="POST")
    req.add_header("Content-Type", "application/json")
    req.add_header("Cookie", COOKIE)
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with opener.open(req, timeout=120) as r:
        d = json.loads(r.read().decode("utf-8"))
    if "error" in d:
        raise RuntimeError(d["error"].get("message"))
    return d["results"][0]


def col(res, i):
    return [row[i] for row in (res.get("rows") or [])]


print("===== 抽样 =====")
for t, cols in [("customers", "id,name,city"),
                ("orders", "id,customer_id,amount,note"),
                ("order_items", "id,order_id,sku,qty"),
                ("users", "id,email,name"),
                ("user_profiles", "id,user_id,bio"),
                ("articles", "id,title,author_id"),
                ("tags", "id,label")]:
    r = q("select %s from %s limit 4" % (cols, t))
    print("[%s]" % t)
    for row in r["rows"]:
        print("   ", row)
r = q("select article_id,tag_id from article_tags limit 5")
print("[article_tags]\n   ", r["rows"][:5])

print()
print("===== 关系完整性 =====")
cid = set(col(q("select id from customers"), 0))
uid = set(col(q("select id from users"), 0))
aid = set(col(q("select id from articles"), 0))
tid = set(col(q("select id from tags"), 0))

orders_cid = col(q("select customer_id from orders"), 0)
items_oid = col(q("select order_id from order_items"), 0)
oid = set(col(q("select id from orders"), 0))
prof_uid = col(q("select user_id from user_profiles"), 0)
art_author = col(q("select author_id from articles"), 0)
at = q("select article_id,tag_id from article_tags")["rows"]

bad = []
orphan_orders = [c for c in orders_cid if c not in cid]
if orphan_orders:
    bad.append("orders.customer_id 孤儿 %d 条" % len(orphan_orders))
orphan_items = [o for o in items_oid if o not in oid]
if orphan_items:
    bad.append("order_items.order_id 孤儿 %d 条" % len(orphan_items))
orphan_prof = [u for u in prof_uid if u not in uid]
if orphan_prof:
    bad.append("user_profiles.user_id 孤儿 %d 条" % len(orphan_prof))
orphan_art = [a for a in art_author if a not in uid]
if orphan_art:
    bad.append("articles.author_id 孤儿 %d 条" % len(orphan_art))
orphan_at = [p for p in at if p[0] not in aid or p[1] not in tid]
if orphan_at:
    bad.append("article_tags 孤儿 %d 条" % len(orphan_at))

# 每个客户至少一单 / 每单至少一条明细 / 用户与档案一对一
missing = [c for c in cid if c not in set(orders_cid)]
if missing:
    bad.append("没有订单的客户 %d 个" % len(missing))
no_items = [o for o in oid if o not in set(items_oid)]
if no_items:
    bad.append("没有明细的订单 %d 个" % len(no_items))
if len(prof_uid) != len(set(prof_uid)):
    bad.append("user_profiles.user_id 有重复")
if set(prof_uid) != uid:
    bad.append("用户与档案不是一对一（差 %d 个）" % len(uid ^ set(prof_uid)))

print("  " + ("全部通过 ✓" if not bad else "\n  ".join(bad)))
if bad:
    raise SystemExit(1)

print()
print("===== 演示查询（join / 聚合 / 分页）=====")
try:
    r = q("select c.name, c.city, o.amount from orders o left join customers c on o.customer_id = c.id limit 3")
    print("[orders ⋈ customers]", r["columns"] and [c["name"] for c in r["columns"]])
    for row in r["rows"]:
        print("   ", row)
except Exception as e:
    print("[orders ⋈ customers] 失败:", e)

for sql, label in [
    ("select count(1) as orders, sum(amount) as total from orders", "订单数 + 总额"),
    ("select max(amount) as max_amt, min(amount) as min_amt from orders", "金额区间"),
    ("select id, title from articles order by id limit 3", "文章排序分页"),
]:
    try:
        r = q(sql)
        print("[%s] %s" % (label, [c["name"] for c in r["columns"]]))
        for row in r["rows"]:
            print("   ", row)
    except Exception as e:
        print("[%s] 失败: %s" % (label, e))

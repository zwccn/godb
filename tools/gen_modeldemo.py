#!/usr/bin/env python
# -*- coding: utf-8 -*-
"""给 modeldemo 造随机演示数据 v2：清空重灌，文案通顺、关系自洽。

用法（服务要已经跑起来，脚本走 HTTP 接口写库，不直接碰数据文件）：

    python tools/gen_modeldemo.py                # 造数（会先 truncate 八张表）
    python tools/check_modeldemo.py              # 校验行数、关系完整性、抽样

两个前提，踩过坑的：

  1. **库名靠 cookie `godb_db=<库名>` 选**，不是 `?db=`（`?db=` 只对 gojs 的
     `/app/*` 生效）。所以本脚本每个请求都带 `Cookie: godb_db=modeldemo`；
     不带就会写进默认库 godb —— 那是另一套表，会直接报「表不存在」。
  2. **字符串只认单引号**。`insert ... values ("a")` 会被当成标识符，
     报 `column "a" does not exist`。

固定 seed（20261210），重跑得到同一份数据；改 seed 就是另一份。
清空重来：`truncate table` 那八张表即可（脚本自己也会先 truncate）。

改动（相比 v1）：
- 公司名前缀与 city 列一致，不再出现「杭州…公司 / 城市武汉」
- 文章标题改成「话题 + 后缀」的任意组合都通顺（v1 拼出了「…的边界在哪里」）
- email 用姓名的拼音，不再是 user001@example.com
- 金额分三档，更接近真实订单分布
- bio / 正文用多句组合，30 人 60 篇基本不重复
"""
import json
import random
import sys
import urllib.request

BASE = "http://127.0.0.1:8080/api/query"
COOKIE = "godb_db=modeldemo"
SEED = 20261210

random.seed(SEED)

SURNAME = {"张": "zhang", "李": "li", "王": "wang", "刘": "liu", "陈": "chen",
           "杨": "yang", "黄": "huang", "赵": "zhao", "周": "zhou", "吴": "wu",
           "徐": "xu", "孙": "sun", "马": "ma", "朱": "zhu", "胡": "hu",
           "郭": "guo", "何": "he", "林": "lin", "罗": "luo", "高": "gao",
           "梁": "liang", "宋": "song", "郑": "zheng", "谢": "xie", "韩": "han",
           "唐": "tang", "冯": "feng", "于": "yu", "董": "dong", "萧": "xiao"}
GIVEN = {"伟": "wei", "娜": "na", "强": "qiang", "洋": "yang", "静": "jing",
         "磊": "lei", "敏": "min", "军": "jun", "丽": "li", "涛": "tao",
         "芳": "fang", "杰": "jie", "明": "ming", "霞": "xia", "超": "chao",
         "建国": "jianguo", "慧": "hui", "鹏": "peng", "燕": "yan", "波": "bo",
         "娟": "juan", "刚": "gang", "玲": "ling", "晨": "chen", "宇": "yu",
         "欣": "xin", "浩": "hao", "雪": "xue", "斌": "bin", "婷": "ting"}

CITIES = ["深圳", "上海", "北京", "广州", "杭州", "成都", "武汉", "西安", "南京", "苏州"]
CO_PRE = ["蓝海", "恒信", "中科", "远景", "星河", "锐思", "宏图", "康泰", "新元",
          "天工", "云图", "亿联", "普天", "博远", "金石", "启明", "长风", "泰和"]
CO_SUF = ["科技有限公司", "网络技术有限公司", "信息技术有限公司",
          "数据服务有限公司", "智能制造有限公司"]

CATS = ["NB", "DT", "MN", "AC", "KB", "HP"]
NOTE_POOL = [None, None, None, None, "加急", "含运费", "月结", "首单折扣", "客户自提", "分两批发货"]

TAG_LABELS = ["技术", "产品", "运营", "数据", "前端", "后端",
              "数据库", "性能", "安全", "设计", "管理", "复盘"]

TITLE_TOPIC = ["向量索引", "慢查询", "两阶段封锁", "读放大与写放大", "深分页", "索引选择性",
               "WAL 与组提交", "锁等待", "长事务", "B 树与 LSM", "统计信息", "Join 写法",
               "隐式类型转换", "空值与三值逻辑", "时间戳的时区", "序列与并发插入",
               "分库分表", "只读副本的延迟", "缓存一致性", "唯一索引与重复写",
               "事务隔离级别", "索引失效", "存储引擎选型", "查询计划", "连接池", "备份与恢复"]
TITLE_SUFFIX = ["：一次真实复盘", "（实践笔记）", "的三个坑", "：半年后的回看", "：我们的做法",
                "：数据与结论", "的一次误判", "到底难在哪", "该怎么选", "的取舍"]

BODY_OPEN = ["这件事说起来简单，做起来全是细节。",
             "先说结论：能用简单的方案就别上复杂的。",
             "我们把两种做法都在线上跑了两周。",
             "问题的根因往往不在数据库本身，而在使用方式。",
             "写这篇是为了少一个人走同样的弯路。",
             "这篇只讲我们这边的场景，换一套数据结论可能不一样。",
             "先说背景：单表八千万行，日增两百万。",
             "团队里为这事争论了整整一周。"]
BODY_MID = ["上线后 P99 从 180ms 涨到 2.3s，查了三天才发现是统计信息没更新。",
            "参数调优的收益是线性的，改结构是指数级的。",
            "把随机 IO 换成顺序 IO 之后，吞吐直接翻倍。",
            "同样的 SQL，在不同的数据量下执行计划完全不同。",
            "我们最后选了最笨的办法：加一个联合索引，然后什么都不做。",
            "这次改动的成本是两天，收益是每月机器账单降了三成。",
            "压测环境和线上差得太远，很多结论在真实流量下不成立。",
            "监控里最先变化的是锁等待时间，不是 QPS。",
            "真正的问题是有个定时任务每分钟扫了一遍全表。",
            "把条件从 OR 改成两次查询再合并，耗时从 4s 降到 90ms。",
            "缓存命中率看着很高，但穿透的那部分正好是最贵的那批。",
            "把大事务拆成小批提交之后，长事务告警再没出现过。"]
BODY_END = ["结论只对当前的数据分布成立，换个场景要重测。",
            "监控先到位，再谈优化。",
            "细节放在文末的附录里。",
            "下次遇到类似的慢查询，建议先看执行计划再看 SQL。",
            "至少在我们这套系统里，简单方案赢了。",
            "如果有更好的做法，欢迎来讨论。",
            "这套方案我们还在用，暂时没有换掉的打算。",
            "文中的数字都做了脱敏处理。"]

BIO_OPEN = ["做后端十年，", "前端出身，", "在数据平台组，", "负责交付与项目管理，",
            "刚转岗到数据组，", "写过五年 C++，", "从运维转开发，", "一直在做基础设施，",
            "做过两年产品，", "算法背景，"]
BIO_TAIL = ["喜欢把复杂问题拆成几个简单的。", "坚信不能量化的东西不能优化。",
            "主要和离线任务打交道。", "偶尔写点脚本。", "还在补基础。",
            "喜欢简单直接的方案。", "对性能问题特别敏感。", "更在意可维护性。",
            "习惯先写测试再改代码。", "业余喜欢跑步和做饭。"]


def q(s):
    if s is None:
        return "NULL"
    return "'" + str(s).replace("'", "''") + "'"


def post(sql):
    body = json.dumps({"sql": sql}).encode("utf-8")
    req = urllib.request.Request(BASE, data=body, method="POST")
    req.add_header("Content-Type", "application/json")
    req.add_header("Cookie", COOKIE)
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    with opener.open(req, timeout=180) as r:
        return json.loads(r.read().decode("utf-8"))


def run(table, cols, rows, chunk=400):
    head = "insert into " + table + " (" + ", ".join(cols) + ") values "
    total = 0
    for i in range(0, len(rows), chunk):
        part = rows[i:i + chunk]
        sql = head + ", ".join("(" + ", ".join(r) + ")" for r in part)
        res = post(sql)
        if "error" in res:
            print("  !! %s 失败：%s" % (table, res["error"].get("message")))
            print("     %s" % sql[:300])
            sys.exit(1)
        total += sum(x.get("affected", 0) for x in res.get("results") or [])
    print("  %-14s %d 行" % (table, total))


def person():
    s = random.choice(list(SURNAME))
    g = random.choice(list(GIVEN))
    return s, g


# ---------- 清空 ----------
print("清空 modeldemo 8 张表……")
for t in ["article_tags", "articles", "tags", "user_profiles", "users",
          "order_items", "orders", "customers"]:
    res = post("truncate table " + t)
    if "error" in res:
        print("  !! truncate %s 失败：%s" % (t, res["error"].get("message")))
        sys.exit(1)
print("  已清空")

# ---------- 造数 ----------
# customers 40：公司名前缀与 city 列保持一致，且同城不重名
customers = []
used_names = set()
for i in range(1, 41):
    city = CITIES[(i - 1) % len(CITIES)]
    name = city + random.choice(CO_PRE) + random.choice(CO_SUF)
    tries = 0
    while name in used_names and tries < 200:
        name = city + random.choice(CO_PRE) + random.choice(CO_SUF)
        tries += 1
    used_names.add(name)
    customers.append([str(i), q(name), q(city)])

# orders 120：每个客户至少 1 单
order_cust = list(range(1, 41)) + [random.randint(1, 40) for _ in range(80)]
random.shuffle(order_cust)
orders = []
for i, cid in enumerate(order_cust, start=1):
    r = random.random()
    if r < 0.70:
        amount = round(random.uniform(180, 5200), 2)
    elif r < 0.95:
        amount = round(random.uniform(5200, 32000), 2)
    else:
        amount = round(random.uniform(32000, 82000), 2)
    orders.append([str(i), str(cid), str(amount), q(random.choice(NOTE_POOL))])

# order_items 400：每单至少 1 条
order_ids = list(range(1, 121)) + [random.randint(1, 120) for _ in range(280)]
random.shuffle(order_ids)
items = []
for i, oid in enumerate(order_ids, start=1):
    sku = "%s-%04d" % (random.choice(CATS), random.randint(1000, 9999))
    items.append([str(i), str(oid), q(sku), str(random.randint(1, 20))])

# users 30 / user_profiles 30
users, profiles = [], []
used = set()
for i in range(1, 31):
    s, g = person()
    email = SURNAME[s] + GIVEN[g] + "@example.com"
    if email in used:
        email = SURNAME[s] + GIVEN[g] + str(i) + "@example.com"
    used.add(email)
    users.append([str(i), q(email), q(s + g)])
    bio = random.choice(BIO_OPEN) + random.choice(BIO_TAIL)
    profiles.append([str(i), str(i), q(bio if random.random() < 0.85 else None)])

# articles 60
articles, titles = [], set()
for i in range(1, 61):
    title = random.choice(TITLE_TOPIC) + random.choice(TITLE_SUFFIX)
    while title in titles:
        title = random.choice(TITLE_TOPIC) + random.choice(TITLE_SUFFIX)
    titles.add(title)
    body = random.choice(BODY_OPEN) + random.choice(BODY_MID) + random.choice(BODY_END)
    articles.append([str(i), q(title), q(body), str(random.randint(1, 30))])

tags = [[str(i), q(lb)] for i, lb in enumerate(TAG_LABELS, start=1)]

pairs = set()
for aid in range(1, 61):
    for tid in random.sample(range(1, len(TAG_LABELS) + 1), random.randint(2, 4)):
        pairs.add((aid, tid))
article_tags = [[str(a), str(t)] for a, t in sorted(pairs)]

print("写入 modeldemo（seed=%d）……" % SEED)
run("customers", ["id", "name", "city"], customers)
run("orders", ["id", "customer_id", "amount", "note"], orders)
run("order_items", ["id", "order_id", "sku", "qty"], items)
run("users", ["id", "email", "name"], users)
run("user_profiles", ["id", "user_id", "bio"], profiles)
run("articles", ["id", "title", "body", "author_id"], articles)
run("tags", ["id", "label"], tags)
run("article_tags", ["article_id", "tag_id"], article_tags)
print("完成")

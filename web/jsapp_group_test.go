package web

import (
	"fmt"
	"strings"
	"testing"
)

// 分组聚合（§4.3.1）：groupBy / having / sum / avg / min / max / count(name)。
// 底层 SQL 引擎早就有 GROUP BY，这里测的是 gojs 翻译层：列名核对、输出名、
// where 与 having 的位置、count 双形态、以及分组后的防呆。

func TestGroupByBasic(t *testing.T) {
	s, root := qbServer(t)

	// 列名字符串 + 默认列（分组列 + 聚合列）+ where 在 group by 之前
	got := runJSON(t, s, root, "g1.js", `
const rows = db.from("emp")
    .where("dept_id is not null")
    .groupBy("dept_id")
    .count("n")
    .all();
Response.Ok({ data: rows });
`)
	r, ok := got["data"].([]interface{})
	if !ok || len(r) != 3 {
		t.Fatalf("分组行数 = %v，期望 3 组：%v", got["data"], got)
	}
	// 默认列顺序是分组列 + 聚合列；dept 1 有 2 人
	first := r[0].(map[string]interface{})
	if first["n"].(float64) != 2 {
		t.Errorf("第一组人数 = %v，期望 2", first["n"])
	}

	// lambda 分组 + 五种聚合
	got2 := runJSON(t, s, root, "g2.js", `
const rows = db.from("emp")
    .groupBy((e) => e.deptId)
    .sum("salary", "total")
    .avg("salary", "mean")
    .min("salary", "lo")
    .max("salary", "hi")
    .count("n")
    .all();
Response.Ok({ data: rows });
`)
	r2 := got2["data"].([]interface{})
	row := r2[0].(map[string]interface{})
	// numeric 列在 gojs 里映射成字符串（保精度），不是 float64
	num := func(v interface{}) float64 {
		switch x := v.(type) {
		case float64:
			return x
		case string:
			var f float64
			_, _ = fmt.Sscan(x, &f)
			return f
		}
		return -1
	}
	if row["n"].(float64) != 2 || num(row["total"]) != 17500 {
		t.Errorf("dept 1 聚合错：%v", row)
	}
	if num(row["lo"]) != 8000 || num(row["hi"]) != 9500 {
		t.Errorf("min/max 错：%v", row)
	}
	if num(row["mean"]) <= 0 {
		t.Errorf("avg 为空：%v", row)
	}
}

func TestGroupByHaving(t *testing.T) {
	s, root := qbServer(t)

	// having 的片段写法（聚合条件只能走片段）
	got := runJSON(t, s, root, "g3.js", `
const rows = db.from("emp")
    .groupBy("dept_id")
    .count("n")
    .having("count(*) > ?", 1)
    .all();
Response.Ok({ data: rows });
`)
	r := got["data"].([]interface{})
	if len(r) != 2 {
		t.Errorf("having 后组数 = %d，期望 2（dept 1 和 2）：%v", len(r), r)
	}

	// having 的对象/裸片段：不带参数也行
	got2 := runJSON(t, s, root, "g4.js", `
const rows = db.from("emp").groupBy("dept_id").having("dept_id = 3").all();
Response.Ok({ data: rows });
`)
	if n := len(got2["data"].([]interface{})); n != 1 {
		t.Errorf("having 等值组数 = %d，期望 1", n)
	}

	// having 必须在 groupBy 之后
	msg := runFail(t, s, root, "g5.js", `
db.from("emp").having("count(*) > 1").all();
`)
	if !strings.Contains(msg, "groupBy") {
		t.Errorf("having 缺 groupBy 的报错不含提示：%s", msg)
	}
}

func TestGroupByCountForms(t *testing.T) {
	s, root := qbServer(t)

	// 无参 count() 保持老语义（分组前的总行数）
	got := runJSON(t, s, root, "g6.js", `
const n = db.from("emp").where("active = ?", true).count();
Response.Ok({ n: n });
`)
	if got["n"].(float64) != 4 {
		t.Errorf("count() = %v，期望 4", got["n"])
	}

	// count(name) 是聚合列；count(name, "distinct", col) 去重计数
	got2 := runJSON(t, s, root, "g7.js", `
const rows = db.from("emp")
    .groupBy("dept_id")
    .count("n")
    .count("dept_n", "distinct", "dept_id")
    .all();
Response.Ok({ data: rows });
`)
	_ = got2

	// 分组后无参 count() 明确报错
	msg := runFail(t, s, root, "g8.js", `
const g = db.from("emp").groupBy("dept_id");
g.count();
`)
	if !strings.Contains(msg, "分组后") || !strings.Contains(msg, "count") {
		t.Errorf("分组后 count() 报错没给替代写法：%s", msg)
	}
}

func TestGroupByGuards(t *testing.T) {
	s, root := qbServer(t)

	// 聚合列名要核对，不存在的列名带"是不是想写"
	msg := runFail(t, s, root, "g9.js", `
db.from("emp").groupBy("deptid").sum("salry", "total").all();
`)
	if !strings.Contains(msg, "emp") {
		t.Errorf("分组列名拼错的报错没带表名：%s", msg)
	}

	// groupBy 没参数
	msg = runFail(t, s, root, "g10.js", `
db.from("emp").groupBy().all();
`)
	if !strings.Contains(msg, "列名") {
		t.Errorf("groupBy 空参报错不含列名提示：%s", msg)
	}

	// lambda 分组参数的列拼错
	msg = runFail(t, s, root, "g11.js", `
db.from("emp").groupBy((e) => e.salry).all();
`)
	if !strings.Contains(msg, "salary") {
		t.Errorf("lambda 分组列名拼错没给建议：%s", msg)
	}

	// 聚合输出名带空格：走 aliasSQL 加引号，不报错
	got := runJSON(t, s, root, "g12.js", `
const rows = db.from("emp").groupBy("dept_id").count("人数").all();
Response.Ok({ data: rows });
`)
	r := got["data"].([]interface{})
	if len(r) != 3 || r[0].(map[string]interface{})["人数"] == nil {
		t.Errorf("中文输出名没生效：%v", r)
	}
}

func TestGroupBySQL(t *testing.T) {
	s, root := qbServer(t)
	got := runJSON(t, s, root, "g13.js", `
const q = db.from("emp").groupBy("dept_id").sum("salary", "total").having("count(*) > ?", 1);
Response.Ok({ sql: q.sql() });
`)
	sqlText := got["sql"].(string)
	for _, want := range []string{"group by dept_id", "having (count(*) > 1)", "sum(salary) as total"} {
		if !strings.Contains(sqlText, want) {
			t.Errorf("SQL 缺 %q：%s", want, sqlText)
		}
	}
}

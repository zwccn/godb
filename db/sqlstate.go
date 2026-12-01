package db

import (
	"errors"
	"strings"

	"godb/txn"
)

// SQLState 把执行错误映射成 PostgreSQL 的 SQLSTATE 与消息。
//
// 为什么放在 db 而不是留在 pgwire：现在有**两条**对外通道要这个映射 ——
// PG 协议（客户端按 SQLSTATE 判断能不能重试）和 gojs 的 db.try（脚本里
// err.code 就是它）。复制一份必然漂移，所以留在能同时被两边引用的地方。
func SQLState(err error) (string, string) {
	msg := err.Error()
	// 语句超时 / 被 Kill：PG 用 57014（query_canceled）。
	// 客户端认这个码 —— psql 显示成「canceling statement due to statement timeout」，
	// JDBC 抛 SQLTimeoutException；落到 42000 的话只能当普通语法错处理。
	var ste *txn.StatementTimeoutError
	if errors.As(err, &ste) {
		return "57014", msg
	}
	if errors.Is(err, txn.ErrCanceled) || errors.Is(err, ErrCanceled) {
		return "57014", msg
	}
	// 背压错误：用标准 SQLSTATE，客户端能识别为「暂时不可用」并重试
	var tq *TooManyQueuedError
	var qt *QueueTimeoutError
	if errors.As(err, &tq) {
		return "53300", msg // too_many_connections
	}
	if errors.As(err, &qt) {
		return "55P03", msg // lock_not_available
	}
	switch {
	case strings.Contains(msg, "syntax error") || strings.Contains(msg, "unexpected"):
		return "42601", msg
	case strings.Contains(msg, "relation") && strings.Contains(msg, "does not exist"):
		return "42P01", msg
	case strings.Contains(msg, "column") && strings.Contains(msg, "does not exist"):
		return "42703", msg
	case strings.Contains(msg, "duplicate key value"):
		return "23505", msg
	case strings.Contains(msg, "not-null constraint"):
		return "23502", msg
	case strings.Contains(msg, "死锁") || strings.Contains(msg, "后进让先进"):
		return "40P01", msg // 事务冲突回滚
	case strings.Contains(msg, "等待锁超时"):
		return "55P03", msg // 锁等待超时
	case strings.Contains(msg, "等待锁冲突"):
		return "40P01", msg // 互等让位（DeadlockError）
	case strings.Contains(msg, "out of range"):
		return "22003", msg // numeric_value_out_of_range
	case strings.Contains(msg, "aborted"):
		return "25P02", msg
	case strings.Contains(msg, "cannot run DDL inside"):
		return "25001", msg
	}
	return "42000", msg
}

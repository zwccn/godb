package gojs

// EvalIn 在指定作用域里求值一个表达式。
//
// 为什么需要它：宿主（web 的 db.from）拿到脚本传进来的箭头函数后，要在**翻译阶段**
// 把闭包变量算成值 —— `where((e) => e.salary > min * 2)` 里的 `min * 2` 不是列，
// 得先算出它的值才能拼进 SQL。没有这个入口，宿主只能拿到 Function.Env 却读不了里面的变量。
//
// 只用于"求一个表达式的值"，不要拿它去执行函数体：那等于把 lambda 跑一遍，
// 而条件翻译恰恰是**不执行**才安全（执行了就只能拿布尔结果，拿不到列名）。
//
// 超时与取消走解释器自己的检查点（tick），所以 `where((e) => e.id === (() => { while(true){} })())`
// 这种也会被掐断，不会绕过时间预算。
func (in *Interp) EvalIn(sc *Scope, e Expr) (Value, error) {
	if sc == nil {
		// 没有环境说明这个函数不是在脚本里定义的（内置/宿主函数），
		// 它本来就不该出现在条件里。给个准确的错，别让它变成空指针。
		return Null, errfStatic("这个函数不是在脚本里定义的，不能取它的外部变量")
	}
	if err := in.tick(e.Pos()); err != nil {
		return Null, err
	}
	return in.eval(e, sc)
}

// errfStatic 造一个没有位置信息的错误（用于宿主侧的参数检查）。
func errfStatic(msg string) error { return &RuntimeError{Msg: msg} }

// CallFn 在解释器里调用一个脚本函数，并返回它的返回值。
//
// 为什么需要它：`db.tx((t) => { ... })` 是宿主发起的一次调用 —— 回调在脚本里，
// 但"什么时候调、调完干什么"由宿主决定。调用仍然只走 interp.call，
// 所以超时、取消、递归深度、调用栈补帧这些一个都不少。
func (in *Interp) CallFn(fn Value, args []Value) (Value, error) {
	if fn == nil || fn.Kind() != KindFunction {
		return Null, errfStatic("要传一个函数")
	}
	return in.call(fn, args, Pos{})
}

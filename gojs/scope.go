package gojs

// binding 是一个变量。
//
// inited 用来实现**暂时性死区**（TDZ）：进入块时把 `let`/`const` 的名字先登记进去，
// 但标成未初始化，读它就是 ReferenceError。这样「先用了再声明」会立刻报错，而不是
// 拿到 null —— 后者会让拼错变量名变成"值为空"，查起来非常费劲。
type binding struct {
	val      Value
	inited   bool
	constant bool
}

// Scope 是作用域。一条链往上找，根是全局（内置对象 + 宿主塞进来的 Request/db）。
type Scope struct {
	parent *Scope
	vars   map[string]*binding
}

func newScope(parent *Scope) *Scope {
	return &Scope{parent: parent, vars: make(map[string]*binding)}
}

// declare 登记一个名字，标成未初始化（TDZ）。
func (s *Scope) declare(name string, constant bool) {
	s.vars[name] = &binding{constant: constant}
}

// define 登记并立刻初始化（参数、内置名字用这个）。
func (s *Scope) define(name string, v Value, constant bool) {
	s.vars[name] = &binding{val: v, inited: true, constant: constant}
}

// bind 初始化一个已经登记过的名字；没登记过就顺手登记（防御）。
func (s *Scope) bind(name string, v Value) {
	if b, ok := s.vars[name]; ok {
		b.val = v
		b.inited = true
		return
	}
	s.define(name, v, false)
}

// lookup 沿作用域链找名字，返回绑定和它所在的作用域。
func (s *Scope) lookup(name string) (*binding, *Scope, bool) {
	for sc := s; sc != nil; sc = sc.parent {
		if b, ok := sc.vars[name]; ok {
			return b, sc, true
		}
	}
	return nil, nil, false
}

// hoist 把块里顶层的 let/const 名字先登记成 TDZ。
//
// 只扫**当前块这一层**：嵌套块里的声明在各自进入时再登记。不扫的话，
// `{ a(); let b = 1; }` 里 a() 看不到 b 的声明，就会变成"b 未定义"而不是
// "在声明前使用 b"—— 后者才说得清问题。
func hoist(sc *Scope, body []Stmt) {
	for _, s := range body {
		switch d := s.(type) {
		case *VarDecl:
			for _, name := range d.Names {
				sc.declare(name, d.Kind == "const")
			}
		case *DestructDecl:
			for _, name := range d.Names {
				if name != "" {
					sc.declare(name, d.Kind == "const")
				}
			}
		}
	}
}

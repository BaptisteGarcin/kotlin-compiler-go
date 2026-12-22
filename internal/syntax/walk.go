package syntax

// Inspect calls f for node, a statement or an expression, and, while f
// returns true, for the statements and expressions in it, depth first. It
// sees the code as written and as the checker rewrites it: a compound
// assignment's Stmts as well as its target and value.
func Inspect(node any, f func(any) bool) {
	switch n := node.(type) {
	case nil:
		return
	case *Block:
		if n == nil || !f(n) {
			return
		}
		for _, s := range n.Stmts {
			Inspect(s, f)
		}
		return
	// A typed nil expression, as isNil has it, named by its types: a case
	// of the interface would look the node's type up each time.
	case *Ident:
		if n == nil {
			return
		}
	case *Lambda:
		if n == nil {
			return
		}
	case *Call:
		if n == nil {
			return
		}
	}
	if !f(node) {
		return
	}
	switch n := node.(type) {
	case *ExprStmt:
		Inspect(n.X, f)
	case *VarStmt:
		inspectExpr(n.Init, f)
		inspectExpr(n.Delegate, f)
	case *Destructure:
		inspectExpr(n.Init, f)
		for _, s := range n.Stmts {
			Inspect(s, f)
		}
	case *Assign:
		inspectExpr(n.Target, f)
		inspectExpr(n.Value, f)
		for _, s := range n.Stmts {
			Inspect(s, f)
		}
	case *While:
		inspectExpr(n.Cond, f)
		Inspect(n.Body, f)
	case *For:
		if n.IterVar != nil {
			Inspect(n.IterVar, f) // holds Range's iterator()
			inspectExpr(n.HasNextX, f)
			inspectExpr(n.NextX, f)
		} else {
			inspectExpr(n.Range, f)
		}
		Inspect(n.Body, f)
	case *LocalFun:
		for _, p := range n.Decl.Params {
			inspectExpr(p.Default, f)
		}
		Inspect(n.Decl.Body, f)
		inspectExpr(n.Decl.ExprBody, f)
	case *Super:
		if n.Outer != nil {
			Inspect(n.Outer, f)
		}
	case *StringLit:
		for _, p := range n.Parts {
			inspectExpr(p.X, f)
		}
	case *Unary:
		inspectExpr(n.X, f)
		for _, s := range n.Stmts {
			Inspect(s, f)
		}
	case *Binary:
		inspectExpr(n.X, f)
		inspectExpr(n.Y, f)
	case *ClassLit:
		inspectExpr(n.X, f)
	case *Checked:
		inspectExpr(n.X, f)
	case *Member:
		inspectExpr(n.X, f)
	case *Index:
		inspectExpr(n.X, f)
		for _, a := range n.Args {
			inspectExpr(a, f)
		}
	case *Call:
		if n.Stmts != nil {
			// r?.(f)(b), rewritten: its parts are in Stmts.
			for _, s := range n.Stmts {
				Inspect(s, f)
			}
			return
		}
		inspectExpr(n.Fun, f)
		for _, a := range n.Ctx {
			inspectExpr(a, f)
		}
		for _, a := range n.Args {
			inspectExpr(a, f)
		}
	case *Lambda:
		if n.Ref != nil {
			inspectExpr(n.Ref.X, f)
			inspectExpr(n.Ref.BoundExpr, f)
		}
		Inspect(n.Body, f)
	case *NotNull:
		inspectExpr(n.X, f)
	case *Spread:
		inspectExpr(n.X, f)
	case *If:
		inspectExpr(n.Cond, f)
		Inspect(n.Then, f)
		Inspect(n.Else, f)
	case *When:
		inspectExpr(n.Subject, f)
		for _, b := range n.Branches {
			for _, c := range b.Conds {
				inspectExpr(c.X, f)
			}
			inspectExpr(b.Guard, f)
			Inspect(b.Body, f)
		}
	case *Is:
		inspectExpr(n.X, f)
	case *As:
		inspectExpr(n.X, f)
	case *Try:
		Inspect(n.Body, f)
		for _, c := range n.Catches {
			Inspect(c.Body, f)
		}
		Inspect(n.Finally, f)
	case *Jump:
		inspectExpr(n.X, f)
	}
}

func inspectExpr(x Expr, f func(any) bool) {
	if x != nil {
		Inspect(x, f)
	}
}

// isNil reports whether x is a typed nil pointer.
func isNil(x Expr) bool {
	switch n := x.(type) {
	case *Ident:
		return n == nil
	case *Lambda:
		return n == nil
	case *Call:
		return n == nil
	}
	return false
}

// InspectClass inspects the code of class d, which Inspect
// doesn't enter: its supertypes' constructor calls and delegates, and its
// members' bodies and initializers.
func InspectClass(d *ClassDecl, f func(any) bool) {
	for _, st := range d.Supers {
		if st.Call != nil {
			Inspect(st.Call, f)
		}
		if st.Delegate != nil {
			Inspect(st.Delegate, f)
		}
	}
	fun := func(fd *FunDecl) {
		if fd == nil {
			return
		}
		if fd.Body != nil {
			Inspect(fd.Body, f)
		}
		if fd.ExprBody != nil {
			Inspect(fd.ExprBody, f)
		}
	}
	for _, m := range d.Members {
		switch m := m.(type) {
		case *FunDecl:
			fun(m)
		case *PropDecl:
			if m.Init != nil {
				Inspect(m.Init, f)
			}
			fun(m.Getter)
			fun(m.Setter)
		case *InitBlock:
			Inspect(m.Body, f)
		case *SecondaryCtor:
			if m.Delegation != nil {
				Inspect(m.Delegation, f)
			}
			if m.Body != nil {
				Inspect(m.Body, f)
			}
		case *ClassDecl:
			InspectClass(m, f)
		}
	}
}

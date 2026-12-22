package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Smart casts of var locals.
//
// As in Kotlin, a local var can be smart cast while it isn't assigned: a
// check narrows it, as it does a val, and an assignment narrows it to the
// type of the value assigned. Lambdas, local functions and object
// expressions that assign a var may run at any time after they are
// created, so:
//   - in one of them, a var declared outside it is stable unless code
//     outside it assigns the var after it is created: later in the
//     enclosing code, or in a loop around it, or in other nested code;
//   - in the code that declares the var, a smart cast holds where every
//     value nested code has assigned to it so far has the narrowed type:
//     after { x = "a" } a String? x != null is a String, as kotlinc has
//     it, and after { x = null } it isn't.
//
// Narrowing follows the code's flow:
//   - after an if or a when, a var that a branch assigns has the join of
//     its types at the ends of the branches that don't jump;
//   - in a loop, the vars it assigns lose their narrowing at its start,
//     and after it;
//   - after a try, so do the vars it assigns, and in its catch and
//     finally blocks the vars its body assigns;
//   - x!! narrows x to its non-null type for the code after it.
//
// The members of stable values are stable too, when they are final val
// properties of the program with a field: a.b narrows after a.b != null.

// varSite is where a local var is declared: statement i of block b.
type varSite struct {
	b *syntax.Block
	i int
}

// varFrame is a local var read in the frame of a lambda, a local
// function or an object expression that it is declared outside of.
type varFrame struct {
	v     *types.VarSym
	frame *syntax.Lambda
}

// isVar reports whether v is a local var, whose smart casts follow the
// flow, or a local val declared without a value, which the flow assigns:
// a branch that assigns it and checks it for null narrows it after the
// if, when the other branches jump.
func isVar(v *types.VarSym) bool {
	return (v.Mutable || v.Deferred) && v.Kind == types.Local && v.Delegate == nil
}

// varStable reports whether a smart cast of local var v to t holds where
// the code is (see above). An invalid t asks whether a check can narrow
// v: in the code that declares v, the read decides.
func (c *Checker) varStable(v *types.VarSym, t types.Type) bool {
	if !v.Mutable {
		return true // a val, which nested code can't assign
	}
	if c.argAssigned[v] > 0 && t.K != types.Invalid {
		return false
	}
	found, depth := c.scope.find(v.Name)
	if found != v {
		return false
	}
	if t.K != types.Invalid && !c.frameAllows(v, t, depth) {
		return false
	}
	depth = c.pastInPlace(depth, v.Name)
	if depth == c.scope.depth {
		if t.K == types.Invalid {
			return true
		}
		for _, at := range c.nestedAssigns[v] {
			if !c.subtype(at, t) {
				return false
			}
		}
		return true
	}
	if depth >= len(c.lambdas) {
		return false
	}
	key := varFrame{v, c.lambdas[depth]}
	if t.K != types.Invalid {
		// The frame may run while it runs too: what it assigns may
		// come between a check and a read.
		for _, at := range c.frameAssigns[key] {
			if !c.subtype(at, t) {
				return false
			}
		}
		// A class's members, which may run in any order, may assign it
		// before the code checked so far does.
		if !t.N && c.classAssignsNull(key) {
			return false
		}
	}
	if d := c.classFrames[key.frame]; d != nil && d.Anonymous && depth+1 == c.scope.depth && t.K != types.Invalid && c.fn == nil {
		// An object expression's initializers, which run where it is
		// constructed, as K2 has them: what the code after it assigns
		// doesn't come between, only what the object's code does (see
		// frameAllows).
		return true
	}
	site, ok := c.varSites[v]
	if ok && t.K != types.Invalid {
		// As in K2, of a smart cast to t, an assignment that may run
		// while the frame does keeps it if it has been checked already
		// and assigns a value of type t: x = "" before a lambda in a loop
		// keeps x a String in it. ++ and -- aren't assignments here.
		for _, a := range c.outsideAssigns(site.b.Stmts[site.i+1:], v, key.frame) {
			if at, ok := c.assignTypes[a]; !ok || !c.subtype(at, t) {
				return false
			}
		}
		return true
	}
	if assigned, ok := c.concurrent[key]; ok {
		return !assigned
	}
	assigned := !ok || assignedOutside(site.b.Stmts[site.i+1:], v.Name, key.frame)
	c.concurrent[key] = assigned
	return !assigned
}

// classAssignsNull reports whether frame key.frame is an object
// expression's or a local class's whose code, any of its members,
// assigns null to var key.v.
func (c *Checker) classAssignsNull(key varFrame) bool {
	d := c.classFrames[key.frame]
	if d == nil {
		return false
	}
	if found, ok := c.nullFrames[key]; ok {
		return found
	}
	found := false
	var code []any
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.InitBlock:
			code = append(code, m.Body)
		case *syntax.FunDecl:
			code = append(code, funCode(m)...)
		case *syntax.PropDecl:
			code = append(code, m.Init)
			for _, f := range []*syntax.FunDecl{m.Getter, m.Setter} {
				if f != nil {
					code = append(code, funCode(f)...)
				}
			}
		}
	}
	for _, n := range code {
		if found = nullAssigned(n, key.v.Name); found {
			break
		}
	}
	if c.nullFrames == nil {
		c.nullFrames = map[varFrame]bool{}
	}
	c.nullFrames[key] = found
	return found
}

// funCode returns the code of function d: its body, or its expression
// body, and its parameters' default values.
func funCode(d *syntax.FunDecl) []any {
	var code []any
	for _, p := range d.Params {
		if p.Default != nil {
			code = append(code, p.Default)
		}
	}
	if d.Body != nil {
		code = append(code, d.Body)
	}
	if d.ExprBody != nil {
		code = append(code, d.ExprBody)
	}
	return code
}

// nullAssigned reports whether node assigns null to the local named
// name, also in code nested in it, where no local declared in it shadows
// name.
func nullAssigned(node any, name string) bool {
	found := false
	inspect(node, func(n any) bool {
		if found {
			return false
		}
		if b, ok := n.(*syntax.Block); ok && b != nil && n != node {
			for _, st := range b.Stmts {
				if found = nullAssigned(st, name); found || slices.Contains(declaredNames(st), name) {
					break
				}
			}
			return false
		}
		if a, ok := n.(*syntax.Assign); ok && a.Op == syntax.ASSIGN {
			if id, ok := a.Target.(*syntax.Ident); ok && id.Name == name {
				_, found = a.Value.(*syntax.NullLit)
			}
		}
		return !found
	})
	return found
}

// pastInPlace returns depth, the depth of the scope of a local, past the
// lambdas around the code that run in place, where the local's smart
// casts are as at the call: the inlined lambdas, but those of noinline
// and crossinline parameters, and those of callsInPlace contracts. As
// for kotlinc, a var read in run { } isn't assigned while it runs. A
// lambda that another lambda argument of its call assigns local name in
// doesn't count: they may run in any order.
func (c *Checker) pastInPlace(depth int, name string) int {
	for depth < c.scope.depth && depth < len(c.lambdas) {
		if l := c.lambdas[depth]; !l.InPlace && (!l.Inline || l.Crossinline) || c.siblingAssigns[l][name] {
			break
		}
		depth++
	}
	return depth
}

// assignedOutside reports whether stmts assign a local named name where
// it may run while frame, a lambda, a local function's or an object
// expression's, does: after frame's start, in a loop around it, or in
// other nested code.
func assignedOutside(stmts []syntax.Stmt, name string, frame *syntax.Lambda) bool {
	found := false
	for _, s := range stmts {
		found = found || assignedOutside1(s, name, frame)
	}
	return found
}

func assignedOutside1(node any, name string, frame *syntax.Lambda) bool {
	found := false
	inspect(node, func(n any) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *syntax.Block:
			if n == nil || n == node {
				break
			}
			// A var name in the block shadows name after it.
			for _, st := range n.Stmts {
				if found = assignedOutside1(st, name, frame); found || slices.Contains(declaredNames(st), name) {
					break
				}
			}
			return false
		case *syntax.Lambda:
			found = n != frame && assignedNames(n)[name]
			return false
		case *syntax.LocalFun:
			found = n.Frame != frame && assignedNames(n)[name]
			return false
		case *syntax.ObjectExpr:
			found = n.Decl.P != frame.P && assignedNames(n)[name]
			return false
		case *syntax.While:
			found = hasFrame(n, frame) && assignedNames(n)[name]
		case *syntax.For:
			found = hasFrame(n, frame) && assignedNames(n)[name]
		}
		if a, ok := assignedName(n); ok && a == name {
			var p syntax.Pos
			switch n := n.(type) {
			case *syntax.Assign:
				p = n.P
			case *syntax.Unary:
				p = n.P
			}
			found = p.Line > frame.P.Line || p.Line == frame.P.Line && p.Col > frame.P.Col
		}
		return !found
	})
	return found
}

// outsideAssigns returns the assignments of local var v in stmts that may
// run while frame does, as assignedOutside finds them: after frame's
// start, in a loop around it, its own included, or in other nested code.
// Unlike assignedOutside, it leaves out x++ and x--, which K2's
// FirLocalVariableAssignmentAnalyzer doesn't record.
func (c *Checker) outsideAssigns(stmts []syntax.Stmt, v *types.VarSym, frame *syntax.Lambda) []*syntax.Assign {
	key := varFrame{v, frame}
	if as, ok := c.outsideMemo[key]; ok {
		return as
	}
	var as []*syntax.Assign
	var walk func(node any)
	walk = func(node any) {
		inspect(node, func(n any) bool {
			switch n := n.(type) {
			case *syntax.Block:
				if n == nil || n == node {
					break
				}
				// A var of the name in the block shadows v after it.
				for _, st := range n.Stmts {
					walk(st)
					if slices.Contains(declaredNames(st), v.Name) {
						break
					}
				}
				return false
			case *syntax.Lambda:
				if n != frame {
					as = append(as, c.assignsIn(n, v.Name)...)
				}
				return false
			case *syntax.LocalFun:
				if n.Frame != frame {
					as = append(as, c.assignsIn(n, v.Name)...)
				}
				return false
			case *syntax.ObjectExpr:
				if n.Decl.P != frame.P {
					as = append(as, c.assignsIn(n, v.Name)...)
				}
				return false
			case *syntax.While, *syntax.For:
				if hasFrame(n, frame) {
					as = append(as, c.assignsIn(n, v.Name)...)
					return false
				}
			case *syntax.Assign:
				if id, ok := n.Target.(*syntax.Ident); ok && id.Name == v.Name && (n.P.Line > frame.P.Line || n.P.Line == frame.P.Line && n.P.Col > frame.P.Col) {
					as = append(as, n)
				}
			}
			return true
		})
	}
	for _, s := range stmts {
		walk(s)
	}
	if c.outsideMemo == nil {
		c.outsideMemo = map[varFrame][]*syntax.Assign{}
	}
	c.outsideMemo[key] = slices.Compact(as)
	return c.outsideMemo[key]
}

// hasFrame reports whether node has the lambda, the local function or
// the object expression whose frame is frame.
func hasFrame(node any, frame *syntax.Lambda) bool {
	found := false
	inspect(node, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Lambda:
			found = found || n == frame
		case *syntax.LocalFun:
			found = found || n.Frame == frame
		case *syntax.ObjectExpr:
			found = found || n.Decl.P == frame.P
		}
		return !found
	})
	return found
}

// assignedNested records that code nested in the code declaring local
// var v assigns it a value of type t, and that the outermost frame that
// doesn't run in place does.
func (c *Checker) assignedNested(v *types.VarSym, t types.Type) {
	_, depth := c.scope.find(v.Name)
	depth = c.pastInPlace(depth, v.Name)
	if c.objectInit(depth) {
		// An object expression's initializer, which runs in place, as in
		// K2: the code after the object sees what it assigns (see
		// objectInitAssigns), and only the object's members may run
		// while it runs.
		key := varFrame{v, c.lambdas[depth]}
		c.frameAssigns[key] = append(c.frameAssigns[key], t)
		return
	}
	if depth < c.scope.depth {
		c.nestedAssigns[v] = append(c.nestedAssigns[v], t)
	} else {
		delete(c.aliasVars, v) // see bindValue for a new alias
	}
	if depth < len(c.lambdas) && depth < c.scope.depth {
		key := varFrame{v, c.lambdas[depth]}
		c.frameAssigns[key] = append(c.frameAssigns[key], t)
	}
}

// objectInit reports whether the frame at depth is the innermost one and
// an object expression's, whose initializer code, not a member's, runs.
func (c *Checker) objectInit(depth int) bool {
	if depth != len(c.lambdas)-1 || depth >= c.scope.depth || c.fn != nil {
		return false
	}
	d := c.classFrames[c.lambdas[depth]]
	return d != nil && d.Anonymous
}

// objectInitAssigns narrows the locals around object expression d that
// its initializers assign, which run in place, as in K2: to the value of
// the last assignment, a statement of an init block, if the
// initializers assign it nowhere else, else to its declared type.
func (c *Checker) objectInitAssigns(d *syntax.ClassDecl) {
	last := map[*types.VarSym]*syntax.Assign{}
	top := map[*types.VarSym]int{}
	for _, m := range d.Members {
		b, ok := m.(*syntax.InitBlock)
		if !ok || b.Body == nil {
			continue
		}
		for _, st := range b.Body.Stmts {
			if a, ok := st.(*syntax.Assign); ok && a.Op == syntax.ASSIGN {
				if id, ok := a.Target.(*syntax.Ident); ok && id.Sym != nil {
					last[id.Sym] = a
					top[id.Sym]++
				}
			}
		}
	}
	var order []*types.VarSym
	all := map[*types.VarSym]int{}
	count := func(n any) {
		inspect(n, func(n any) bool {
			switch n := n.(type) {
			case *syntax.Lambda, *syntax.LocalFun, *syntax.LocalClass, *syntax.ObjectExpr:
				return false
			case *syntax.Assign:
				if id, ok := n.Target.(*syntax.Ident); ok && id.Sym != nil {
					if all[id.Sym] == 0 {
						order = append(order, id.Sym)
					}
					all[id.Sym]++
				}
			}
			return true
		})
	}
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.InitBlock:
			if m.Body != nil {
				count(m.Body)
			}
		case *syntax.PropDecl:
			if m.Init != nil {
				count(m.Init)
			}
		}
	}
	for _, v := range order {
		if found, _ := c.scope.find(v.Name); found != v || !v.Mutable || v.Kind != types.Local {
			continue // declared in the object
		}
		if a := last[v]; a != nil && all[v] == top[v] && a.Value != nil {
			c.assignedVar(v, a.Value.Type(), true)
		} else {
			c.assignedVar(v, v.Type, false)
		}
	}
}

// assignedNames returns the names of the locals that node assigns, also
// in code nested in it.
func assignedNames(node any) map[string]bool {
	names := map[string]bool{}
	inspect(node, func(n any) bool {
		if b, ok := n.(*syntax.Block); ok && n != node && b != nil {
			for name := range assignedNames(b) {
				names[name] = true
			}
			return false
		}
		if b, ok := n.(*syntax.Block); ok && b != nil {
			// A block's var x shadows the outer x after it.
			shadowed := map[string]bool{}
			for _, st := range b.Stmts {
				for name := range assignedNames(st) {
					if !shadowed[name] {
						names[name] = true
					}
				}
				for _, name := range declaredNames(st) {
					shadowed[name] = true
				}
			}
			return false
		}
		if name, ok := assignedName(n); ok {
			names[name] = true
		}
		return true
	})
	return names
}

// declaredNames returns the names of the locals that statement st
// declares.
func declaredNames(st syntax.Stmt) []string {
	switch st := st.(type) {
	case *syntax.VarStmt:
		return []string{st.Name}
	case *syntax.Destructure:
		return st.Names
	}
	return nil
}

// assignedName returns the name of the local that node assigns, if it is
// an assignment or an increment of a name.
func assignedName(node any) (string, bool) {
	switch n := node.(type) {
	case *syntax.Assign:
		if id, ok := n.Target.(*syntax.Ident); ok {
			return id.Name, true
		}
	case *syntax.Unary:
		if id, ok := n.X.(*syntax.Ident); ok && (n.Op == syntax.INC || n.Op == syntax.DEC) {
			return id.Name, true
		}
	}
	return "", false
}

// assigns returns the names that node assigns, as assignedNames, but
// memoized for the blocks and statements nested in each other that
// watchedVars asks about, so that each node is walked once.
func (c *Checker) assigns(node any) []string {
	if names, ok := c.assignsMemo[node]; ok {
		return names
	}
	var names []string
	add := func(name string) {
		for _, n := range names {
			if n == name {
				return
			}
		}
		names = append(names, name)
	}
	if b, ok := node.(*syntax.Block); ok && b != nil {
		// A block's own var x shadows the x outside it: its assignments
		// after the declaration aren't of the outer x.
		var shadowed []string
		for _, st := range b.Stmts {
			own := c.assigns(st)
			if name, ok := assignedName(st); ok {
				own = append([]string{name}, own...)
			}
			for _, name := range own {
				if !slices.Contains(shadowed, name) {
					add(name)
				}
			}
			shadowed = append(shadowed, declaredNames(st)...)
		}
		c.assignsMemo[node] = names
		return names
	}
	syntax.Inspect(node, func(n any) bool {
		if n == node {
			return true
		}
		switch n.(type) {
		case *syntax.Block, *syntax.If, *syntax.When, *syntax.While, *syntax.For, *syntax.Try, *syntax.Lambda:
			for _, name := range c.assigns(n) {
				add(name)
			}
			return false
		case *syntax.ObjectExpr:
			for name := range assignedNames(n) {
				add(name)
			}
			return false
		}
		if name, ok := assignedName(n); ok {
			add(name)
		}
		return true
	})
	c.assignsMemo[node] = names
	return names
}

// inspect is syntax.Inspect that also visits the members of object
// expressions.
func inspect(node any, f func(any) bool) {
	syntax.Inspect(node, func(n any) bool {
		if !f(n) {
			return false
		}
		if o, ok := n.(*syntax.ObjectExpr); ok {
			for _, m := range o.Decl.Members {
				switch m := m.(type) {
				case *syntax.FunDecl:
					inspect(m.Body, f)
					if m.ExprBody != nil {
						inspect(m.ExprBody, f)
					}
				case *syntax.PropDecl:
					if m.Init != nil {
						inspect(m.Init, f)
					}
					if m.Getter != nil {
						inspect(m.Getter.Body, f)
						if m.Getter.ExprBody != nil {
							inspect(m.Getter.ExprBody, f)
						}
					}
				case *syntax.InitBlock:
					inspect(m.Body, f)
				}
			}
		}
		return true
	})
}

// watchedVars returns the stable local vars in scope that the nodes
// assign, whose narrowing a branch or a loop changes.
func (c *Checker) watchedVars(nodes ...any) []*types.VarSym {
	if !c.hasVars() {
		return nil // most bodies: nothing to walk
	}
	var out []*types.VarSym
	for _, n := range nodes {
		if b, ok := n.(*syntax.Block); n == nil || ok && b == nil {
			continue
		}
		for _, name := range c.assigns(n) {
			if v, _ := c.scope.find(name); v != nil && isVar(v) && (narrowable(v.Type) || c.hasDependents(v)) && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

// hasDependents reports whether smart casts other than its own depend on
// the value of var v: those of its properties, and of the values it is
// an alias of (see alias) or implies (see bindValue).
func (c *Checker) hasDependents(v *types.VarSym) bool {
	for sc := c.scope; sc != nil; sc = sc.parent {
		for _, n := range sc.narrows {
			if n.recv == v {
				return true
			}
		}
	}
	of := func(n narrow) bool { return n.recv == v || n.recv == nil && n.sym == v }
	for k, ns := range c.sameAs {
		if k.recv == v || k.recv == nil && k.sym == v || slices.ContainsFunc(ns, of) {
			return true
		}
	}
	for _, ns := range c.implied {
		if slices.ContainsFunc(ns, of) {
			return true
		}
	}
	return false
}

// loopVars returns the vars of watchedVars(nodes...) whose narrowing a
// loop over nodes drops, those of them whose aliases it keeps at its
// start (see resetEntry), and a function to call after the loop. It keeps
// those smart cast to a non-null number, Char or String that the nodes
// only increment, decrement or assign with op=, as K2 does, whose loops
// drop the smart casts of the locals they assign with = only. The
// results, which assign checks, must keep the type.
func (c *Checker) loopVars(nodes ...any) ([]*types.VarSym, []*types.VarSym, func()) {
	vars := c.watchedVars(nodes...)
	out := vars[:0:0]
	var aliased []*types.VarSym
	var kept []*types.VarSym
	var old []types.Type
	var had []bool
	for _, v := range vars {
		incDec := onlyIncDec(v.Name, nodes, false)
		if incDec {
			aliased = append(aliased, v)
		} else {
			c.unalias(v)
		}
		if t := c.scope.narrowed(v); t == v.Type || t.N || t.P || !t.IsNumeric() && t.K != types.Char && t != types.StringType || !incDec {
			out = append(out, v)
		} else {
			if c.loopKept == nil {
				c.loopKept = map[*types.VarSym]types.Type{}
			}
			kept = append(kept, v)
			prev, ok := c.loopKept[v]
			old, had = append(old, prev), append(had, ok)
			c.loopKept[v] = t
		}
	}
	return out, aliased, func() {
		for i, v := range kept {
			if had[i] {
				c.loopKept[v] = old[i]
			} else {
				delete(c.loopKept, v)
			}
		}
	}
}

// onlyIncDec reports whether every assignment of the local name in nodes
// is a ++, a -- or, unless strict, an op=, outside lambdas, local
// functions and classes, and object expressions.
func onlyIncDec(name string, nodes []any, strict bool) bool {
	ok := true
	for _, node := range nodes {
		if b, isBlock := node.(*syntax.Block); node == nil || isBlock && b == nil {
			continue
		}
		inspect(node, func(n any) bool {
			switch n := n.(type) {
			case *syntax.Lambda, *syntax.ObjectExpr, *syntax.LocalFun, *syntax.LocalClass:
				if assignedNames(n)[name] {
					ok = false
				}
				return false
			case *syntax.Assign:
				if id, isID := n.Target.(*syntax.Ident); isID && id.Name == name && (n.Op == syntax.ASSIGN || strict) {
					ok = false
				}
			}
			return ok
		})
	}
	return ok
}

// hasVars reports whether a local var whose type can be narrowed is in
// scope.
func (c *Checker) hasVars() bool {
	for sc := c.scope; sc != nil; sc = sc.parent {
		for _, v := range sc.vars {
			if isVar(v) && narrowable(v.Type) {
				return true
			}
		}
	}
	// Or smart casts that depend on a var (see hasDependents).
	if len(c.sameAs) > 0 || len(c.implied) > 0 {
		return true
	}
	for sc := c.scope; sc != nil; sc = sc.parent {
		for _, n := range sc.narrows {
			if n.recv != nil && isVar(n.recv) {
				return true
			}
		}
	}
	return false
}

// narrowable reports whether a check or an assignment can narrow a var of
// type t: unless it is a non-null value of a built-in type or a final
// class, whose subtypes are itself.
func narrowable(t types.Type) bool {
	switch {
	case t.N || t.P || t.K == types.Invalid:
		return true
	case t.IsPrimitive() || t.K == types.String || t.K == types.Unit:
		return false
	case t.K == types.Class:
		t.C.Ensure()
		return !t.C.Final || t.C.Array && t.A.Len() > 0
	}
	return true
}

// reset drops the narrowing of vars for the rest of the current scope,
// keeping an unstable smart cast (see narrow.unstable) as it is.
func (c *Checker) reset(vars []*types.VarSym) {
	for _, v := range vars {
		c.scope.narrows = append(c.scope.narrows, narrow{sym: v, t: v.Type, unstable: c.scope.narrowedUnstable(v)})
		c.dropMembers(v)
		c.unalias(v)
	}
}

// resetUnstable is reset of the vars a call's argument's lambdas assign,
// for its later arguments, which K2 resolves before the lambdas, or that
// a lambda that may run at any time assigns: their smart casts of was,
// the types they had before, are unstable there, not gone (see
// narrow.unstable).
func (c *Checker) resetUnstable(vars []*types.VarSym, was map[*types.VarSym]types.Type) {
	for _, v := range vars {
		n := narrow{sym: v, t: v.Type, unstable: c.scope.narrowedUnstable(v)}
		if t, ok := was[v]; ok && t != v.Type {
			n.unstable = t
		}
		c.scope.narrows = append(c.scope.narrows, n)
		c.dropMembers(v)
		c.unalias(v)
	}
}

// smartCasts returns the smart casts of vars where they are: their
// narrowed types, or their unstable smart casts.
func (c *Checker) smartCasts(vars []*types.VarSym) map[*types.VarSym]types.Type {
	was := map[*types.VarSym]types.Type{}
	for _, v := range vars {
		if t := c.scope.narrowed(v); t != v.Type {
			was[v] = t
		} else if t := c.scope.narrowedUnstable(v); t.K != types.Invalid {
			was[v] = t
		}
	}
	return was
}

// escapingAssigns returns the names that only code nested in node that
// may run at any time assigns, a lambda that isn't called in place, a
// local function or an object's, not node's own code or an in-place
// lambda's.
func escapingAssigns(node any) []string {
	var direct, escaping []string
	var walk func(node any, esc bool)
	walk = func(node any, esc bool) {
		syntax.Inspect(node, func(n any) bool {
			if n == node {
				return true
			}
			switch y := n.(type) {
			case *syntax.Lambda:
				walk(y.Body, esc || !y.InPlace && (!y.Inline || y.Crossinline))
				return false
			case *syntax.LocalFun, *syntax.LocalClass, *syntax.ObjectExpr:
				for name := range assignedNames(y) {
					escaping = append(escaping, name)
				}
				return false
			}
			if name, ok := assignedName(n); ok {
				if esc {
					escaping = append(escaping, name)
				} else {
					direct = append(direct, name)
				}
			}
			return true
		})
	}
	walk(node, false)
	return slices.DeleteFunc(escaping, func(name string) bool { return slices.Contains(direct, name) })
}

// stableConds returns the smart casts of a Boolean val's condition (see
// condVal) that hold where it is read: not those of a local var that code
// nested here may assign.
func (c *Checker) stableConds(ns []narrow) []narrow {
	if !slices.ContainsFunc(ns, func(n narrow) bool { return n.recv == nil && isVar(n.sym) }) {
		return ns
	}
	return slices.DeleteFunc(slices.Clone(ns), func(n narrow) bool {
		return n.recv == nil && isVar(n.sym) && !c.varStable(n.sym, types.Type{})
	})
}

// resetEntry is reset at the start of a loop, but keeps the aliases of
// the vars of aliased, which the loop only increments, decrements or
// assigns with op=: K2's loops drop those of the locals they assign with
// = only, so y += "" in the loop doesn't end y = x at its start.
func (c *Checker) resetEntry(vars, aliased []*types.VarSym) {
	for _, v := range vars {
		c.scope.narrows = append(c.scope.narrows, narrow{sym: v, t: v.Type})
		c.dropMembers(v)
		if !slices.Contains(aliased, v) {
			c.unalias(v)
		}
	}
}

// impliedBy returns the smart casts that smart cast k implies: of the
// values that hold the same value as k's (see alias), to k's type, and,
// if k says it isn't null, those that implies (see bindValue).
func (c *Checker) impliedBy(k narrow) []narrow {
	var out []narrow
	if !types.MayBeNull(k.t) {
		out = append(out, c.implied[c.localKey(k)]...)
	}
	for _, p := range c.sameAs[flowKey{k.recv, k.sym}] {
		cur := c.scope.narrowedMember(p.recv, p.sym, p.t)
		out = append(out, narrow{recv: p.recv, sym: p.sym, t: c.isNarrowed(cur, k.t)})
		if p.recv == nil {
			continue
		}
		// And the same property of the locals that hold the value of
		// its receiver: c.x after val d = c; val x = d.x; x != null.
		for _, q := range c.sameAs[flowKey{sym: p.recv}] {
			if q.recv == nil && q.sym != p.recv && (k.recv != nil || q.sym != k.sym) {
				cur := c.scope.narrowedMember(q.sym, p.sym, p.t)
				out = append(out, narrow{recv: q.sym, sym: p.sym, t: c.isNarrowed(cur, k.t)})
			}
		}
	}
	if k.recv != nil {
		// The same property of a local that holds the same value as k's
		// receiver, as K2's aliases go through properties: after val b =
		// x, b.value is String smart casts x.value.
		for _, p := range c.sameAs[flowKey{sym: k.recv}] {
			if p.recv == nil && p.sym != k.recv {
				out = append(out, narrow{recv: p.sym, sym: k.sym, t: k.t, not: k.not, onlyNot: k.onlyNot})
			}
		}
	}
	return out
}

// aliasable reports whether smart cast k is of a value that a local can
// be an alias of: a stable one, or a local var, or a stable property of
// one, that no code nested in the function assigns, which may run while
// its alias is checked.
func (c *Checker) aliasable(k narrow) bool {
	base := k.sym
	if k.recv != nil {
		base = k.recv
	}
	if !base.Mutable {
		return true
	}
	return isVar(base) && c.varUntouched(base)
}

// varUntouched reports whether no code that may run while the code here
// does assigns local v, a val or a var: as K2 has it, of a var that a
// lambda assigns, whatever the type, the code knows nothing but its
// positive smart casts (see varStable), not the values it isn't, nor the
// smart casts of its properties.
func (c *Checker) varUntouched(v *types.VarSym) bool {
	return !isVar(v) || len(c.nestedAssigns[v]) == 0 && c.varStable(v, types.Type{}) && !c.frameAssignsVar(v)
}

// frameAssignsVar reports whether the outermost frame entered since local
// var v's declaration that doesn't run in place assigns v, before the
// code here or after it: the frame may run while it runs, as K2 has it,
// so in myRunUnknown { when (x) { … }; x = E.A } the when knows nothing
// of the values x isn't.
func (c *Checker) frameAssignsVar(v *types.VarSym) bool {
	found, depth := c.scope.find(v.Name)
	if found != v {
		return false
	}
	depth = c.pastInPlace(depth, v.Name)
	if depth >= c.scope.depth || depth >= len(c.lambdas) {
		return false
	}
	f := c.lambdas[depth]
	var node any = f
	if f.Body == nil {
		if d, ok := c.classFrames[f]; ok {
			node = d
		} else if node = c.frameNodes[f]; node == nil {
			return false
		}
	}
	return len(c.assignsIn(node, v.Name)) > 0
}

// alias records that local v holds the value of k, as after val v = x,
// and so do the values that hold k's: until any of them is assigned (see
// unalias), a smart cast of one is a smart cast of the others, as with
// kotlinc's aliases of local variables.
func (c *Checker) alias(v *types.VarSym, k narrow) {
	if c.sameAs == nil {
		c.sameAs = map[flowKey][]narrow{}
	}
	if c.aliasVars == nil {
		c.aliasVars = map[*types.VarSym]bool{}
	}
	c.aliasVars[v] = true
	declared := k.t
	if k.recv == nil {
		declared = k.sym.Type
	}
	vk := flowKey{sym: v}
	for _, p := range append([]narrow{{recv: k.recv, sym: k.sym, t: declared}}, c.sameAs[flowKey{k.recv, k.sym}]...) {
		if p.recv == nil && p.sym == v {
			continue
		}
		pk := flowKey{p.recv, p.sym}
		c.sameAs[vk] = append(c.sameAs[vk], p)
		c.sameAs[pk] = append(c.sameAs[pk], narrow{sym: v, t: v.Type})
	}
}

// unalias forgets what local v and its properties share with other
// values, which assigning v ends.
func (c *Checker) unalias(v *types.VarSym) {
	of := func(recv, sym *types.VarSym) bool { return recv == v || recv == nil && sym == v }
	for k, ns := range c.sameAs {
		if of(k.recv, k.sym) {
			delete(c.sameAs, k)
			continue
		}
		c.sameAs[k] = slices.DeleteFunc(ns, func(n narrow) bool { return of(n.recv, n.sym) })
	}
	delete(c.implied, v)
	for u, ns := range c.implied {
		c.implied[u] = slices.DeleteFunc(slices.Clone(ns), func(n narrow) bool { return of(n.recv, n.sym) })
	}
	// A Boolean val's condition on v (see condVal) no longer holds.
	for u, ns := range c.conds {
		if slices.ContainsFunc(ns[0], func(n narrow) bool { return of(n.recv, n.sym) }) || slices.ContainsFunc(ns[1], func(n narrow) bool { return of(n.recv, n.sym) }) {
			delete(c.conds, u)
		}
	}
}

// dropMembers undoes the smart casts of the properties of var v, which
// another value of v doesn't have: y.x of if (y.x != null) { y = My(null)
// } is an Int? again.
func (c *Checker) dropMembers(v *types.VarSym) {
	var keys []flowKey
	for sc := c.scope; sc != nil; sc = sc.parent {
		for _, n := range sc.narrows {
			// And of the paths through them, y.x.x and y.x of y?.x?.x.
			k := flowKey{n.recv, n.sym}
			if (n.recv == v || n.recv != nil && c.pathOf(n.recv, v) || n.recv == nil && c.pathOf(n.sym, v)) && !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
	}
	for _, k := range keys {
		c.scope.narrows = append(c.scope.narrows, narrow{recv: k.recv, sym: k.sym, t: k.sym.Type})
	}
}

// pathOf reports whether p is the path of a property through v, v.a or
// v.a.b, as narrowSym makes them.
func (c *Checker) pathOf(p, v *types.VarSym) bool {
	for k, q := range c.paths {
		if q == p {
			return k[0] == v || c.pathOf(k[0], v)
		}
	}
	return false
}

// flowKey is a value that smart casts narrow: a variable, or a property
// of a stable value recv.
type flowKey struct{ recv, sym *types.VarSym }

// flowState is the smart casts where the code is: the narrowed type of
// each value that the scopes around it narrow.
type flowState map[flowKey]types.Type

// flowState returns the smart casts in the current scope.
func (c *Checker) flowState() flowState {
	st := flowState{}
	for sc := c.scope; sc != nil; sc = sc.parent {
		for i := len(sc.narrows) - 1; i >= 0; i-- {
			n := sc.narrows[i]
			k := flowKey{n.recv, n.sym}
			if n.onlyNot {
				continue // no smart cast
			}
			if _, ok := st[k]; !ok {
				st[k] = n.t
			}
		}
	}
	return st
}

// joinFlows returns the smart casts that hold where the code paths that
// end in states meet, as the narrowings to add to the current scope, the
// one before the paths split, or one whose smart casts are those of
// every path: a value narrowed on every path has the join of its types,
// and a var that one assigns has its declared type if they don't join.
func (c *Checker) joinFlows(states []flowState) []narrow {
	if len(states) == 0 {
		return nil
	}
	var out []narrow
	for k, t := range states[0] {
		if k.sym == nil {
			continue
		}
		v := k.recv == nil && isVar(k.sym)
		// A property of a var that a path assigns may be wider after
		// the paths than before them.
		w := k.recv != nil && isVar(k.recv)
		for _, s := range states[1:] {
			u, ok := s[k]
			if !ok {
				if !v {
					t = types.InvalidType
					break
				}
				u = k.sym.Type
			}
			if t == u {
				continue
			}
			j, ok := c.join(t, u)
			if !ok {
				j = types.InvalidType
			}
			t = j
			if t.K == types.Invalid && !v {
				break
			}
		}
		if decl := k.sym.Type; decl.P && t.K != types.Invalid && t == decl.Nullable() {
			// A platform value null on one path and not on another is of
			// its platform type again, not a nullable one.
			t = decl
		}
		cur := c.scope.narrowedMember(k.recv, k.sym, types.InvalidType)
		switch {
		case v && (t.K == types.Invalid || !c.subtype(t, k.sym.Type)):
			t = k.sym.Type
		case t.K == types.Invalid:
			continue
		case !v && !w && cur.K != types.Invalid && !c.subtype(t, cur):
			continue // only narrower than it is before the paths
		}
		if t != cur {
			out = append(out, narrow{recv: k.recv, sym: k.sym, t: t})
		}
	}
	// The map's order: sort for the same narrowing each time.
	slices.SortFunc(out, func(a, b narrow) int {
		return cmpNarrow(a, b)
	})
	return out
}

// cmpNarrow orders narrowings of different values by name.
func cmpNarrow(a, b narrow) int {
	name := func(n narrow) string {
		if n.recv != nil {
			return n.recv.Name + "." + n.sym.Name
		}
		return n.sym.Name
	}
	an, bn := name(a), name(b)
	switch {
	case an < bn:
		return -1
	case an > bn:
		return 1
	}
	return 0
}

// branchExit records the smart casts where a branch ends.
type branchExit struct {
	state  flowState
	jumped bool // the branch doesn't end normally: its smart casts don't count
	// aliases has the locals the branch makes aliases (see branchAlias),
	// with the values each holds the value of where it ends.
	aliases map[*types.VarSym][]narrow
}

// watchExit makes the next block checked record its smart casts at its
// end in the returned exit.
func (c *Checker) watchExit(vars []*types.VarSym) *branchExit {
	e := &branchExit{}
	c.exitWatch = e
	return e
}

// record records the smart casts in the current scope, at the end of a
// block whose type is t.
func (e *branchExit) record(c *Checker, t types.Type) {
	if t.K == types.Nothing {
		e.jumped = true
		return
	}
	e.state = c.flowState()
	for sc := c.scope; sc != nil && sc.depth == c.scope.depth; sc = sc.parent {
		for _, v := range sc.aliased {
			if ns := c.sameAs[flowKey{sym: v}]; len(ns) > 0 {
				if e.aliases == nil {
					e.aliases = map[*types.VarSym][]narrow{}
				}
				e.aliases[v] = slices.Clone(ns)
			}
		}
	}
}

// branchAlias reports whether an assignment to local v, a var or a val
// declared without a value, in a branch of the function that declares
// it or a lambda in it, can make v an alias of the value assigned: the
// scope records it, and undoes the alias at its end (see pop), unless
// every branch that goes on makes v the same alias (see merge), as in
// K2, where aliases are part of the flow: after if (b) x = a else x = a,
// a smart cast of a is one of x.
func (c *Checker) branchAlias(v *types.VarSym) bool {
	if found, _ := c.scope.find(v.Name); found != v {
		return false
	}
	if !slices.Contains(c.scope.aliased, v) {
		c.scope.aliased = append(c.scope.aliased, v)
	}
	return true
}

// sameAliases reports whether two lists of the values a local holds the
// value of are of the same values.
func sameAliases(a, b []narrow) bool {
	if len(a) != len(b) {
		return false
	}
	for _, n := range a {
		if !slices.ContainsFunc(b, func(m narrow) bool { return m.recv == n.recv && m.sym == n.sym }) {
			return false
		}
	}
	return true
}

// startExit returns an exit with the smart casts of the current scope
// and ns: the path past an if without else, or a when without a
// matching branch.
func (c *Checker) startExit(vars []*types.VarSym, ns []narrow) *branchExit {
	c.push()
	c.scope.narrows = ns
	e := &branchExit{}
	e.record(c, types.UnitType)
	c.pop()
	return e
}

// merge adds the smart casts that hold after the exits that don't jump,
// where they meet, for the rest of the current scope.
func (c *Checker) merge(vars []*types.VarSym, exits []*branchExit) {
	var states []flowState
	for _, e := range exits {
		if e == nil || e.jumped || e.state == nil {
			continue
		}
		states = append(states, e.state)
	}
	if len(states) == 0 {
		return // every branch jumps: the code after is unreachable
	}
	c.scope.narrows = append(c.scope.narrows, c.joinFlows(states)...)
	c.mergeAliases(exits)
}

// mergeAliases keeps the aliases that every exit that doesn't jump ends
// with, which the ends of their branches undid (see branchAlias).
func (c *Checker) mergeAliases(exits []*branchExit) {
	var live []*branchExit
	for _, e := range exits {
		if e != nil && !e.jumped && e.state != nil {
			live = append(live, e)
		}
	}
	var vars []*types.VarSym
	for v := range live[0].aliases {
		vars = append(vars, v)
	}
	slices.SortFunc(vars, func(a, b *types.VarSym) int { return strings.Compare(a.Name, b.Name) })
next:
	for _, v := range vars {
		ns := live[0].aliases[v]
		for _, e := range live[1:] {
			if !sameAliases(ns, e.aliases[v]) {
				continue next
			}
		}
		if len(c.sameAs[flowKey{sym: v}]) > 0 || !c.branchAlias(v) {
			continue
		}
		c.alias(v, ns[0])
	}
}

// loopFlow has the smart casts where a loop's breaks and continues jump.
type loopFlow struct {
	breaks, continues []flowState
	// lost is set when a jump's smart casts are unknown: it is in a
	// lambda.
	lost bool
}

// finallyCtx is a finally block around the code being checked: a break
// or a continue out of it runs it, which may assign vars.
type finallyCtx struct {
	loops int // len(c.loops) where the try is
	vars  []*types.VarSym
}

// loopJump records the smart casts where a break or a continue jumps
// out of the loop at index i of c.loops.
func (c *Checker) loopJump(i int, brk bool) {
	loop := c.loops[i]
	if len(c.lambdas) != loop.lambdas {
		loop.flow.lost = true
		return
	}
	st := c.flowState()
	for _, f := range c.finallies {
		if f.loops > i {
			for _, v := range f.vars {
				st[flowKey{sym: v}] = v.Type
			}
		}
	}
	if brk {
		loop.flow.breaks = append(loop.flow.breaks, st)
	} else {
		loop.flow.continues = append(loop.flow.continues, st)
	}
}

// assignedVar narrows local var v to the type vt of the value assigned to
// it, for the rest of the current scope. A value that is always null
// narrows it to Nothing? only if null is set: assigned, as K2, which
// doesn't so narrow var x: T? = null.
func (c *Checker) assignedVar(v *types.VarSym, vt types.Type, null bool) {
	t := v.Type
	switch {
	case vt.K == types.Null && null && !v.Type.P && types.MayBeNull(v.Type):
		t = types.NullType
	case vt.K != types.Invalid && vt.K != types.Null && vt.K != types.Nothing && c.subtype(vt, v.Type):
		t = vt
	}
	c.scope.narrows = append(c.scope.narrows, narrow{sym: v, t: t})
	c.dropMembers(v)
	c.unalias(v)
}

// mayNotRun undoes the smart casts that code that may not run, as the
// right side of ?:, added to the scope's narrows from index n on: casts
// are dropped, unless other, those that hold where it doesn't run, has
// them too, as x ?: x!!, and the values it assigns lose theirs.
func (c *Checker) mayNotRun(n int, other []narrow) {
	ns := c.scope.narrows
	if n >= len(ns) {
		return
	}
	added := slices.Clone(ns[n:])
	c.scope.narrows = ns[:n]
	for _, k := range added {
		if k.onlyNot {
			continue
		}
		k.not = nil // values it isn't may not hold either
		prev := c.scope.narrowedMember(k.recv, k.sym, k.sym.Type)
		if k.t == prev || c.subtype(k.t, prev) {
			// Both ways, the wider of the two.
			if o, ok := findNarrow(other, k); ok && (c.subtype(k.t, o) || c.subtype(o, k.t)) {
				if c.subtype(k.t, o) {
					k.t = o
				}
				c.scope.narrows = append(c.scope.narrows, k)
			}
			continue
		}
		k.t = k.sym.Type
		c.scope.narrows = append(c.scope.narrows, k)
	}
}

// superArgNarrows returns the smart casts of the x!! and the casts in the
// arguments of an object expression's superclass constructor call, which
// run where it is: after object : A(o!!) {}, o isn't null.
func (c *Checker) superArgNarrows(x *syntax.ObjectExpr) []narrow {
	var out []narrow
	for _, st := range x.Decl.Supers {
		if st.Call == nil {
			continue
		}
		for _, a := range st.Call.Args {
			if _, ok := a.(*syntax.Lambda); ok {
				continue
			}
			out = append(out, c.ranNarrows(a)...)
		}
	}
	// And of those in its initializers, which also run where it is.
	for _, m := range x.Decl.Members {
		switch m := m.(type) {
		case *syntax.PropDecl:
			if m.Init != nil {
				out = append(out, c.ranNarrows(m.Init)...)
			}
		case *syntax.InitBlock:
			for _, st := range m.Body.Stmts {
				if es, ok := st.(*syntax.ExprStmt); ok {
					out = append(out, c.ranNarrows(es.X)...)
				}
			}
		}
	}
	return out
}

// ranNarrows returns the smart casts of the x!! and the casts that
// evaluating x always runs.
func (c *Checker) ranNarrows(x syntax.Expr) []narrow {
	out := c.asserted(x)
	alwaysCasts(x, func(as *syntax.As) {
		if k, ok := c.castNarrow(as); ok {
			out = append(out, k)
		}
	})
	return out
}

// shadowKey keys Checker.shadowSyms: a property, getter or field read
// through a stable variable, or nil for this.
type shadowKey struct {
	recv *types.VarSym
	prop any
}

// shadowKeyOf returns, for x, a read of a property that isn't stable, a.p
// or p of an implicit receiver, a narrowing of a variable that stands for
// it, which only reports read: K2 records the smart casts of such a
// property but doesn't apply them, and reports SMARTCAST_IMPOSSIBLE
// where one would have made the code valid. Lookups of the program's
// variables never find the variable, so it changes no type.
func (c *Checker) shadowKeyOf(x syntax.Expr) (narrow, bool) {
	return c.shadowKeyOf1(x, false)
}

// shadowKeyOf1 is shadowKeyOf, also of a?.p, as a.p, if safe is set.
func (c *Checker) shadowKeyOf1(x syntax.Expr, safe bool) (narrow, bool) {
	m, ok := x.(*syntax.Member)
	implicit := false
	if !ok {
		id, isID := x.(*syntax.Ident)
		if isID && id.Member == nil && id.Sym != nil && (id.Sym.Kind == types.Prop || id.Sym.Kind == types.Global || id.Sym.Delegate != nil) && !c.stable(id.Sym) {
			// A property of this, a top-level or a local delegated one,
			// read by its name: keyed as this.p is.
			return c.shadowNarrow(shadowKey{nil, id.Sym}, id.Name, x.Type())
		}
		if isID && id.Member == nil && id.Sym != nil && c.capturedUnstable(id.Sym) {
			// A var of the code around a lambda that the code after
			// the lambda assigns, smart cast in it: K2's
			// SMARTCAST_IMPOSSIBLE where only the cast takes a use.
			k, ok := c.shadowNarrow(shadowKey{nil, id.Sym}, id.Name, x.Type())
			c.closureShadow(k, ok)
			return k, ok
		}
		if isID && id.Member == nil && id.Sym == nil && id.Getter != nil {
			// A library class's property inherited, read through this by
			// its name: keyed as this.p is.
			return c.shadowNarrow(shadowKey{nil, id.Getter}, id.Name, x.Type())
		}
		if !isID || id.Member == nil {
			return narrow{}, false
		}
		m, implicit = id.Member, true
	}
	if m.Safe && !safe {
		return narrow{}, false
	}
	var prop any
	switch {
	case m.Prop != nil:
		prop = m.Prop
	case m.Getter != nil:
		prop = m.Getter
	case m.Field != nil:
		prop = m.Field
	default:
		return narrow{}, false
	}
	var recv *types.VarSym
	if this, isThis := m.X.(*syntax.This); !implicit && m.Field == nil && (!isThis || this.Recv != nil) {
		if recv = c.narrowSym(m.X); recv == nil {
			// A property of one that isn't stable either, keyed by its
			// variable: pair.second.x of a library's Pair.
			rk, ok := c.shadowKeyOf(m.X)
			if !ok {
				return narrow{}, false
			}
			recv = rk.sym
			if c.closureShadows[recv] {
				k, ok := c.shadowNarrow(shadowKey{recv, prop}, m.Name, x.Type())
				c.closureShadow(k, ok)
				return k, ok
			}
		}
	} else if implicit && isThis && this.Recv != nil && m.Field == nil {
		// Keyed as this.p is, by the receiver's variable.
		recv = c.narrowSym(m.X)
	}
	return c.shadowNarrow(shadowKey{recv, prop}, m.Name, x.Type())
}

// shadowNarrow returns the narrowing of k's variable, named name, of
// type declared (see shadowKeyOf).
func (c *Checker) shadowNarrow(k shadowKey, name string, declared types.Type) (narrow, bool) {
	if declared.K == types.Invalid {
		return narrow{}, false
	}
	sym := c.shadowSyms[k]
	if sym == nil {
		if c.shadowSyms == nil {
			c.shadowSyms = map[shadowKey]*types.VarSym{}
		}
		sym = &types.VarSym{Name: name, Type: declared, Kind: types.Local, Resolved: true}
		c.shadowSyms[k] = sym
	}
	return narrow{sym: sym, t: c.scope.narrowed(sym)}, true
}

// capturedUnstable reports whether v is a local var of the code around
// the lambda being checked, which it can't smart cast: code that may run
// while the lambda does assigns it.
func (c *Checker) capturedUnstable(v *types.VarSym) bool {
	if !isVar(v) || v.Delegate != nil || c.stable(v) {
		return false
	}
	_, depth := c.scope.find(v.Name)
	return depth < c.scope.depth && len(c.lambdas) > 0
}

// closureShadow records k, if ok, as one of closureShadows.
func (c *Checker) closureShadow(k narrow, ok bool) {
	if !ok {
		return
	}
	if c.closureShadows == nil {
		c.closureShadows = map[*types.VarSym]bool{}
	}
	c.closureShadows[k.sym] = true
}

// unstableWhy returns why the smart cast of shadow variable sym isn't
// stable, as K2 words it.
func (c *Checker) unstableWhy(sym *types.VarSym) string {
	if c.closureShadows[sym] {
		return "a local variable that is mutated in a capturing closure"
	}
	return "a property that can change"
}

// shadowImpossible reports SMARTCAST_IMPOSSIBLE for x, a read of a
// property that isn't stable, if its smart casts (see shadowKeyOf) make it
// non-null where the code needs it so.
func (c *Checker) shadowImpossible(x syntax.Expr) bool {
	k, ok := c.shadowKeyOf(x)
	if !ok || types.MayBeNull(k.t) || k.t.K == types.Invalid {
		return false
	}
	c.errorf(syntax.StartPos(x), "SMARTCAST_IMPOSSIBLE", "smart cast to '%s' is impossible, because '%s' is %s", k.t, k.sym.Name, c.unstableWhy(k.sym))
	return true
}

// unstableFits reports SMARTCAST_IMPOSSIBLE, as K2 does, for x of type
// from, which a want doesn't take, if x is a variable whose smart cast
// isn't stable and that smart cast's type is a want: a local var a
// closure's assignment rules out (see smartcastImpossible), or a read of
// a property that isn't stable (see shadowKeyOf), expectString(b.item)
// after b.item != null of a var item. It reports whether it did.
func (c *Checker) unstableFits(x syntax.Expr, from, want types.Type) bool {
	if want.K == types.Invalid || from.K == types.Invalid || want.HasVars() || c.subtype(from, want) {
		return false
	}
	if id, ok := x.(*syntax.Ident); ok {
		if w, ok := c.unstableCasts[id]; ok && w.K != types.Invalid && c.subtype(w, want) {
			c.errorf(id.P, "SMARTCAST_IMPOSSIBLE", "smart cast to '%s' is impossible, because '%s' is a local variable that is mutated in a capturing closure", w, id.Name)
			return true
		}
	}
	k, ok := c.shadowKeyOf(x)
	if !ok || k.t.K == types.Invalid || k.t == from || !c.subtype(k.t, want) {
		return false
	}
	c.errorf(syntax.StartPos(x), "SMARTCAST_IMPOSSIBLE", "smart cast to '%s' is impossible, because '%s' is %s", k.t, k.sym.Name, c.unstableWhy(k.sym))
	return true
}

// unsafeInvoke reports the call of f, of nullable function type t, as an
// invoke without ?.: K2's SMARTCAST_IMPOSSIBLE_ON_IMPLICIT_INVOKE_RECEIVER
// if f is a variable whose smart cast to non-null isn't stable (see
// unstableFits), func() after func != null of a var property func, else
// UNSAFE_IMPLICIT_INVOKE_CALL.
func (c *Checker) unsafeInvoke(f syntax.Expr, t types.Type) {
	w, ok, name, why := types.Type{}, false, "", "a local variable that is mutated in a capturing closure"
	if id, isID := f.(*syntax.Ident); isID {
		w, ok = c.unstableCasts[id]
		name = id.Name
	}
	if !ok {
		var k narrow
		if k, ok = c.shadowKeyOf(f); ok {
			w, name, why = k.t, k.sym.Name, c.unstableWhy(k.sym)
		}
	}
	if ok && w.K != types.Invalid && !types.MayBeNull(w) {
		c.errorf(f.Pos(), "SMARTCAST_IMPOSSIBLE_ON_IMPLICIT_INVOKE_RECEIVER", "smart cast to '%s' is impossible, because '%s' is %s. Use explicit '?.invoke' to make a function-like call instead", w, name, why)
		return
	}
	c.errorf(f.Pos(), "UNSAFE_IMPLICIT_INVOKE_CALL", "reference has a nullable type '%s', use explicit '?.invoke()' to make a function-like call instead", t)
}

// shadowMember checks x.Name, which x.X's type doesn't take, on the type
// a smart cast of x.X gives it if x.X is a property that isn't stable
// (see shadowKeyOf), if that type takes it: K2's SMARTCAST_IMPOSSIBLE.
func (c *Checker) shadowMember(x *syntax.Member) (types.Type, bool) {
	if x.Safe {
		return types.Type{}, false
	}
	k, ok := c.shadowKeyOf(x.X)
	if !ok || k.t.K == types.Invalid || k.t == x.X.Type() || types.MayBeNull(k.t) {
		return types.Type{}, false
	}
	orig, n := x.X, len(c.errs)
	x.X = checked(orig, k.t)
	t := c.memberOn(x, k.t)
	if len(c.errs) > n && c.errs[n].Name == "UNRESOLVED_REFERENCE" && c.errs[n].Pos == x.P || libraryExt(x.Getter) {
		c.errs, x.X = c.errs[:n], orig
		return types.Type{}, false
	}
	errs := slices.Clone(c.errs[n:])
	c.errs = c.errs[:n]
	c.errorf(syntax.StartPos(orig), "SMARTCAST_IMPOSSIBLE", "smart cast to '%s' is impossible, because '%s' is %s", k.t, k.sym.Name, c.unstableWhy(k.sym))
	c.errs = append(c.errs, errs...)
	return t, true
}

// chainKeyOf is narrowKeyOf that also takes a?.b, as a.b, which a?.b
// != null smart casts.
func (c *Checker) chainKeyOf(x syntax.Expr) (narrow, bool) {
	if m, ok := x.(*syntax.Member); ok && m.Safe {
		if k, ok := c.memberKey(m, m.Type()); ok {
			return k, true
		}
		return c.shadowKeyOf1(m, true)
	}
	if k, ok := c.narrowKeyOf(x); ok {
		return k, true
	}
	return c.shadowKeyOf(x)
}

// notNullOf returns the smart cast of stable value x to its type without
// null, which holds where it isn't null.
func (c *Checker) notNullOf(x syntax.Expr) []narrow {
	k, ok := c.narrowKeyOf(x)
	if !ok {
		k, ok = c.shadowKeyOf(x)
	}
	if ok {
		if k.t.K == types.Invalid {
			// An error type smart-cast to non-null, whose members K2
			// reports unresolved (see reportedError).
			k.t = errorNotNull
		} else {
			k.t = k.t.NonNull()
		}
		return []narrow{k}
	}
	return nil
}

// errorNotNull is an error type whose members are reported unresolved
// (see reportedError): K2's ConeErrorType & Any of an error type
// smart-cast to non-null, or an error type of another diagnostic than an
// unresolved name's, as that of Outer.Inner() without an outer instance
// or of a written type that doesn't resolve.
var errorNotNull = types.Type{K: types.Invalid, D: true}

// dynamicType is the type of Kotlin/JS's dynamic, which kotlinc parses on
// the JVM too, to report it: an error type as errorNotNull, which E tells
// apart, that some checks read as K2's flexible Nothing..Any? (see
// isDynamic).
var dynamicType = types.Type{K: types.Invalid, D: true, E: true}

// isDynamic reports whether t is the type of a written dynamic.
func isDynamic(t types.Type) bool { return t.K == types.Invalid && t.D && t.E }

// placeholderType is the error type of a placeholder, _ of (Int) -> _,
// which is reported (see resolveType): an errorNotNull that K2's checks
// of what has the type tell apart from others.
var placeholderType = types.Type{K: types.Invalid, D: true, F: true}

// declUnresolvedParam is a placeholderType (isPlaceholder holds) of an
// unresolved parameter type of a function type written in a declaration,
// A of fun bar(f: (A) -> Unit): the untyped parameter of a lambda passed
// for it is K2's UNRESOLVED_REFERENCE, of the type it takes, rather than
// CANNOT_INFER_VALUE_PARAMETER_TYPE, as for a call's type argument,
// foo<(A) -> Float> { x -> } (cannotInferParameterTypeWithInference.kt,
// kt49438.kt).
var declUnresolvedParam = types.Type{K: types.Invalid, D: true, F: true, Q: true}

// uninferredType is the error type of a variable that wasn't inferred,
// as T of emptyList() in id { emptyList() }: an error type as another,
// which Q tells apart, as K2 tells its uninferred variables' error types
// from others' (see uninferredResultLambdas).
var uninferredType = types.Type{K: types.Invalid, Q: true}

// isUninferred reports whether t is uninferredType.
func isUninferred(t types.Type) bool { return t.K == types.Invalid && !t.D && t.Q }

// isPlaceholder reports whether t is placeholderType or declUnresolvedParam.
func isPlaceholder(t types.Type) bool { return t.K == types.Invalid && t.D && t.F }

// dynamicTypeArgs reports call x of f, whose result is of a type
// parameter that system s, through sub, infers from expected type want
// alone, where that is dynamic, as of parse(data) returned from a
// function declared to return dynamic: kotlinc's
// FirDynamicUnsupportedChecker reports a type argument it infers as
// dynamic, which only Kotlin/JS has. kc's inference doesn't take an
// error type as the expected type, so this tells it by the variable
// having no lower bounds.
func (c *Checker) dynamicTypeArgs(x *syntax.Call, f *types.FunSym, want types.Type, sub types.Subst, s *system) {
	if !isDynamic(want) || !f.Ret.IsParam() || f.NoInferRet {
		return
	}
	if tv := s.varOf(sub.Apply(f.Ret)); tv != nil && len(tv.lower) == 0 && len(tv.lits) == 0 {
		c.errorf(calleePos(x), "UNSUPPORTED", "unsupported [Dynamic type is only supported in Kotlin JS.]")
	}
}

// reportedError reports whether t is an error type whose members are
// reported unresolved, as K2 reports them on a receiver that isn't the
// error type of a name it couldn't resolve (ErrorNodeDiagnosticCollector-
// Component's cannotBeResolved): an error type smart-cast to non-null,
// xmlText.value for a val xmlText = unresolved() after xmlText == null
// is false, or the value of an inner class's constructor called without
// an outer instance.
func reportedError(t types.Type) bool { return t.K == types.Invalid && t.D }

// assignedVal narrows a val property that an initializer block or a
// constructor assigns, x = v, to v's type, as assignedVar a local var.
func (c *Checker) assignedVal(target syntax.Expr, vt types.Type) {
	if k, ok := c.shadowKeyOf(target); ok {
		// A property that isn't stable: an assignment ends the smart
		// casts K2 records for it (see shadowKeyOf), and records none
		// of its value's type: this.item = null ends that of item !=
		// null, and m.p = "" leaves m.p a String?.
		k.t = k.sym.Type
		c.scope.narrows = append(c.scope.narrows, k)
		return
	}
	if vt.K == types.Invalid || vt.K == types.Null || vt.K == types.Nothing {
		return
	}
	k, ok := c.narrowKeyOf(target)
	if !ok || k.sym.Kind != types.Prop || k.sym.Mutable || !c.subtype(vt, k.sym.Type) {
		return
	}
	k.t = vt
	c.scope.narrows = append(c.scope.narrows, k)
}

// narrowKeyOf returns the narrowing of a stable value x, with its current
// type: a stable variable, this, or a final val property of the program
// read through either.
func (c *Checker) narrowKeyOf(x syntax.Expr) (narrow, bool) {
	if m, ok := x.(*syntax.Member); ok {
		if m.Safe {
			return narrow{}, false
		}
		if m.Field != nil {
			// A Java class's static field: J.f, stable if final and of
			// the program's Java sources.
			if !c.stable(m.Field) {
				return narrow{}, false
			}
			return narrow{sym: m.Field, t: c.scope.narrowed(m.Field)}, true
		}
		return c.memberKey(m, m.T)
	}
	if id, ok := x.(*syntax.Ident); ok && id.Member != nil && !id.Member.Safe {
		// A property of an implicit receiver, read as this.p.
		return c.memberKey(id.Member, id.Member.T)
	}
	sym := c.narrowSym(x)
	if sym == nil {
		return narrow{}, false
	}
	return narrow{sym: sym, t: c.scope.narrowed(sym), stale: isVar(sym) && len(c.nestedAssigns[sym]) > 0 && c.aliasVars[sym]}, true
}

// memberSym returns the stable property that m reads, or nil.
func (c *Checker) memberSym(m *syntax.Member) *types.VarSym {
	if m.Prop == nil {
		if m.Getter != nil && m.Getter.Owner != nil {
			// A friend path's class's stable property.
			if kp := m.Getter.Owner.KProps[m.Name]; kp != nil && kp.Getter == m.Getter {
				return kp.Stable
			}
		}
		return nil
	}
	if !c.stableOn(m.Prop, m.X.Type()) {
		return nil
	}
	return m.Prop
}

// memberKey returns the narrowing of a.p, where p is a stable property
// of a stable value a, and the type of a.p is t.
func (c *Checker) memberKey(m *syntax.Member, t types.Type) (narrow, bool) {
	if p := m.Prop; p != nil && p.Kind == types.Global && c.stable(p) && c.packageRef(m.X) != nil {
		// a.b.x, a top-level property by its qualified name, is x.
		return narrow{sym: p, t: c.scope.narrowedMember(nil, p, t)}, true
	}
	sym := c.memberSym(m)
	if sym == nil {
		return narrow{}, false
	}
	if this, ok := m.X.(*syntax.This); ok && this.Recv == nil {
		// this.p is p, as this@C.p in class C.
		return narrow{sym: sym, t: c.scope.narrowedMember(nil, sym, t)}, true
	}
	recv := c.narrowSym(m.X)
	if recv == nil || !c.varUntouched(recv) {
		return narrow{}, false
	}
	return narrow{recv: recv, sym: sym, t: c.scope.narrowedMember(recv, sym, t)}, true
}

// stableMember reports whether reading property p through a stable value
// always gives the same value: a final val of the program with a field,
// or an override of one in a final class other than an enum class, whose
// entries may override it.
func (c *Checker) stableMember(p *types.VarSym) bool {
	return c.stableOn(p, types.InvalidType)
}

// stableOn is stableMember for p read through a value of type recv: an
// open val is stable too if recv's class is final and inherits it, as
// x.p for an x: B, where B doesn't override A's open val p. So, as in
// K2, an open or abstract val read through a type parameter's value with
// a final class among its bounds, as this is T for T : Final?, or an
// intersection's, as String & C, of which there is no value.
func (c *Checker) stableOn(p *types.VarSym, recv types.Type) bool {
	if p.Kind == types.Prop && !p.Mutable && p.Owner != nil && p.Owner.JavaFields[p.Name] == p {
		return true // a final Java field, as kotlinc has it
	}
	if p.Kind != types.Prop || p.Mutable || p.Getter != nil || p.Owner == nil || p.Owner.External {
		return false
	}
	r := recv.NonNull()
	if r.IsParam() && (p.HasField() || p.Abstract) && finalSmartCastBound(r, 0) {
		return true
	}
	if !p.HasField() {
		return false
	}
	if p.Final || p.Owner.Final && p.Owner.Entries == nil {
		return true
	}
	if r.K != types.Class || r.C == nil {
		return false
	}
	r.C.Ensure()
	return r.C.Final && r.C.Entries == nil && !r.C.Interface && r.C.IsSubclassOf(p.Owner) && c.memberProp(r.C, p.Name) == p
}

// finalSmartCastBound reports whether type parameter or intersection t has a
// final class among its bounds, other than an enum class, whose entries
// may override its members.
func finalSmartCastBound(t types.Type, depth int) bool {
	if depth > 8 {
		return false
	}
	return slices.ContainsFunc(t.Param().Bounds, func(b types.Type) bool {
		b = b.NonNull()
		switch {
		case b.IsParam():
			return finalSmartCastBound(b, depth+1)
		case b.K >= types.Bool && b.K <= types.String:
			return true
		case b.K == types.Class && b.C != nil:
			b.C.Ensure()
			return b.C.Final && b.C.Entries == nil && !b.C.Interface
		}
		return false
	})
}

// thisType returns the type of this where the code is, or InvalidType.
func (c *Checker) thisType() types.Type {
	if c.this == nil {
		return types.InvalidType
	}
	return c.this.Type
}

// isNull reports whether x is null: the literal, or a value of type
// Nothing?, whose only value it is.
// neverFalse reports whether checked condition cond is always true:
// true, or a value whose type isn't nullable compared with null by != or
// !==, which kotlinc warns is senseless.
func neverFalse(cond syntax.Expr) bool {
	switch x := unchecked(cond).(type) {
	case *syntax.BoolLit:
		return x.Val
	case *syntax.Binary:
		if x.Op != syntax.NE && x.Op != syntax.NOT_EQ_EQ {
			return false
		}
		if _, ok := unchecked(x.Y).(*syntax.NullLit); ok {
			return definitelyNonNull(x.X.Type())
		}
		if _, ok := unchecked(x.X).(*syntax.NullLit); ok {
			return definitelyNonNull(x.Y.Type())
		}
	}
	return false
}

func isNull(x syntax.Expr) bool {
	if _, ok := x.(*syntax.NullLit); ok {
		return true
	}
	t := x.Type()
	return t.K == types.Null || t.K == types.Nothing && t.N
}

// boolEquality returns the smart casts of c == true and the like: those
// of c, or of !c, when one side is a Boolean literal and the other a
// condition. A Boolean? condition, as a?.f() or a call of a function
// that returns one, equal to true is true, so not null, and equal to
// false is false: a?.returnsTrue(s) == true tells what returnsTrue's
// contract says of s. Not equal, it may be null, and tells nothing.
func (c *Checker) boolEquality(x *syntax.Binary) (whenTrue, whenFalse []narrow, ok bool) {
	lit, cond := x.X, x.Y
	l, isLit := lit.(*syntax.BoolLit)
	if !isLit {
		lit, cond = x.Y, x.X
		if l, isLit = lit.(*syntax.BoolLit); !isLit {
			return nil, nil, false
		}
	}
	ct := cond.Type().Flex()
	if ct.NonNull() != types.BoolType {
		return nil, nil, false
	}
	eq := x.Op == syntax.EQ || x.Op == syntax.EQ_EQ_EQ
	whenTrue, whenFalse = c.narrowing(cond)
	if ct.N {
		if !l.Val {
			whenTrue = whenFalse
		}
		whenTrue, whenFalse = append(whenTrue[:len(whenTrue):len(whenTrue)], c.equalNonNull(cond, true)...), nil
		if !eq {
			whenTrue, whenFalse = whenFalse, whenTrue
		}
		return whenTrue, whenFalse, true
	}
	if l.Val != eq {
		whenTrue, whenFalse = whenFalse, whenTrue
	}
	return whenTrue, whenFalse, true
}

// loopEntry returns the smart casts before a loop that assigns vars, for
// loopHead, or nil if there are no vars.
func (c *Checker) loopEntry(vars []*types.VarSym) flowState {
	if len(vars) == 0 {
		return nil
	}
	return c.flowState()
}

// loopHead returns the smart casts of the vars a loop assigns where its
// condition cond is checked, for the path out of it when cond is false:
// as with kotlinc, which checks the loop once, its body sees them with
// their declared types, but the paths to its condition, from before the
// loop (pre) and from the end of its body (end) and its continues, join
// as the branches of an if do. After
//
//	if (x != null) while (b()) { x = x.swap() }
//
// x is an Int if each swap() gives one. A var the condition assigns
// keeps its declared type.
func (c *Checker) loopHead(vars []*types.VarSym, cond syntax.Expr, pre flowState, end *branchExit, loop *loopCtx) []narrow {
	if pre == nil || loop.flow.lost {
		return nil
	}
	states := []flowState{pre}
	if !end.jumped && end.state != nil {
		states = append(states, end.state)
	}
	states = append(states, loop.flow.continues...)
	var inCond []string
	if cond != nil {
		inCond = c.assigns(cond)
	}
	var out []narrow
	for _, n := range c.joinFlows(states) {
		if n.recv == nil && slices.Contains(vars, n.sym) && !slices.Contains(inCond, n.sym.Name) {
			out = append(out, n)
		}
	}
	return out
}

// eitherNarrows returns the smart casts that hold when either of two
// conditions' smart casts do: those of a || b being true, a's when it is
// true (first) or b's when a is false and b true (ctx, the smart casts of
// a being false, and second). A value narrowed on both paths has the join
// of its types, as after a is B || a is C, where a has their common
// supertype. a && b being false is the same with the sides' negations.
func (c *Checker) eitherNarrows(first, ctx, second []narrow) []narrow {
	var out []narrow
	for _, n := range first {
		if n.onlyNot {
			other := findNot(second, n)
			if other == nil {
				other = findNot(ctx, n)
			}
			if not := bothCover(n.not, other); not != nil {
				out = append(out, narrow{recv: n.recv, sym: n.sym, t: n.t, not: not, onlyNot: true})
			}
			continue
		}
		other := second
		u, ok := findNarrow(second, n)
		if !ok {
			if u, ok = findNarrow(ctx, n); !ok {
				continue
			}
			other = ctx
		}
		// The values it isn't on both paths: C after a is A || a is B,
		// for a sealed class of A, B and C.
		not := bothCover(n.not, findNot(other, n))
		t, typed := n.t, true
		if u != t {
			j, ok := c.join(t, u)
			// x is A || x is B doesn't smart cast x to their common
			// supertype where it can't be seen: a private interface of
			// another file, a package-private Java interface of another
			// package (smartCasts/smartcastToInvisibleType_java.kt).
			if !ok || j.K == types.Invalid || c.invisibleSmartCast(j) {
				typed = false
			}
			t = j
		}
		cur := c.scope.narrowedMember(n.recv, n.sym, n.sym.Type)
		if n.recv != nil {
			cur = c.scope.narrowedMember(n.recv, n.sym, types.InvalidType)
		}
		if !typed || t == cur || cur.K != types.Invalid && !c.subtype(t, cur) {
			if not == nil || cur.K == types.Invalid {
				continue
			}
			out = append(out, narrow{recv: n.recv, sym: n.sym, t: cur, not: not, onlyNot: true})
			continue
		}
		out = append(out, narrow{recv: n.recv, sym: n.sym, t: t, not: not})
	}
	return out
}

// invisibleSmartCast reports whether t, the common supertype of the
// types a value is smart cast to on two paths, is of a class the code
// can't see, which K2 doesn't smart cast to: a private interface of
// another file, a package-private Java interface of another package
// (smartCasts/smartcastToInvisibleType_java.kt).
func (c *Checker) invisibleSmartCast(t types.Type) bool {
	if t.K == types.TypeParam {
		// A type parameter of such a bound, or an intersection of one.
		return slices.ContainsFunc(t.Param().Bounds, c.invisibleSmartCast)
	}
	return t.K == types.Class && t.C != nil && (!c.classVisible(t.C) || c.invisibleLibraryClass(t.C))
}

// findNot returns the values that the last smart cast in ns of the value
// n narrows says it isn't, or nil.
func findNot(ns []narrow, n narrow) *coverage {
	for i := len(ns) - 1; i >= 0; i-- {
		if ns[i].sym == n.sym && ns[i].recv == n.recv {
			return ns[i].not
		}
	}
	return nil
}

// bothCover returns what both a and b cover, or nil if that is nothing.
func bothCover(a, b *coverage) *coverage {
	if a == nil || b == nil {
		return nil
	}
	out := &coverage{null: a.null && b.null, isTrue: a.isTrue && b.isTrue, isFalse: a.isFalse && b.isFalse}
	for e := range a.entries {
		if b.entries[e] {
			out.entry(e)
		}
	}
	for _, k := range a.classes {
		if slices.Contains(b.classes, k) {
			out.classes = append(out.classes, k)
		}
	}
	if out.empty() {
		return nil
	}
	return out
}

// findNarrow returns the last smart cast in ns of the value n narrows.
func findNarrow(ns []narrow, n narrow) (types.Type, bool) {
	for i := len(ns) - 1; i >= 0; i-- {
		if ns[i].sym == n.sym && ns[i].recv == n.recv && !ns[i].onlyNot {
			return ns[i].t, true
		}
	}
	return types.Type{}, false
}

// excluding returns ns with the values in out added to those that the
// value k keys is known not to be: on its last smart cast in ns, or on one
// of its own of its type here, k.t.
func (c *Checker) excluding(ns []narrow, k narrow, out *coverage) []narrow {
	not := &coverage{}
	if prior := c.scope.excluded(k.recv, k.sym); prior != nil {
		not.merge(prior)
	}
	not.merge(out)
	ns = slices.Clone(ns)
	for i := len(ns) - 1; i >= 0; i-- {
		if ns[i].sym == k.sym && ns[i].recv == k.recv {
			if ns[i].not != nil {
				not.merge(ns[i].not)
			}
			ns[i].not = not
			return ns
		}
	}
	k.not, k.onlyNot = not, true
	return append(ns, k)
}

// equalExclusions adds to the smart casts of a == b (or ===, != and !==)
// what it tells about the values a stable value on one side isn't, when
// the other is a constant a when can compare it with (true, an enum entry,
// an object): where they differ, the constant, and where a Boolean equals
// true or false, the other one and null. A when over the value needn't
// cover those, as after if (e == E.A) return.
func (c *Checker) equalExclusions(x *syntax.Binary, whenTrue, whenFalse []narrow) ([]narrow, []narrow) {
	for _, side := range [2][2]syntax.Expr{{x.X, x.Y}, {x.Y, x.X}} {
		var lit coverage
		lit.add(side[1])
		lit.null = false // x != null is a smart cast already
		if lit.empty() {
			continue
		}
		k, ok := c.narrowKeyOf(side[0])
		if !ok {
			continue
		}
		equal, differ := &whenTrue, &whenFalse
		if x.Op == syntax.NE || x.Op == syntax.NOT_EQ_EQ {
			equal, differ = differ, equal
		}
		*differ = c.excluding(*differ, k, &lit)
		*equal = c.excluding(*equal, k, otherValues(k.t, &lit))
		break
	}
	return whenTrue, whenFalse
}

// otherValues returns the values of type t, Boolean, an enum or a sealed
// class, that a value equal to the constant lit covers isn't: null, the
// other Boolean, the other entries, or the subclasses its class isn't.
func otherValues(t types.Type, lit *coverage) *coverage {
	out := &coverage{null: true}
	t = t.NonNull()
	switch {
	case lit.isTrue != lit.isFalse:
		out.isTrue, out.isFalse = lit.isFalse, lit.isTrue
	case t.K != types.Class:
	case len(lit.entries) == 1:
		t.C.Ensure()
		for _, e := range t.C.Entries {
			if !lit.entries[e] {
				out.entry(e)
			}
		}
	case len(lit.classes) == 1:
		otherSubclasses(t.C, lit.classes[0], out)
	}
	return out
}

// otherSubclasses adds to out the subclasses of sealed class cls that an
// instance of k isn't.
func otherSubclasses(cls, k *types.ClassSym, out *coverage) {
	if !cls.Sealed || cls.IsSubclassOf(k) {
		return
	}
	for _, s := range cls.Subclasses {
		switch {
		case s.IsSubclassOf(k):
		case k.IsSubclassOf(s):
			otherSubclasses(s, k, out)
		default:
			out.classes = append(out.classes, s)
		}
	}
}

// notNullCast returns the smart cast of (a as T)!! or (a as? T)!!, x
// being the cast: a is a T and not null for the code after it. Of
// a?.b!! and a?.f()!!, it returns those of a and a.b not being null.
func (c *Checker) notNullCast(x syntax.Expr) []narrow {
	as, ok := x.(*syntax.As)
	if !ok {
		out := c.safeReceivers(x)
		if m, ok := x.(*syntax.Member); ok && m.Safe {
			if k, ok := c.memberKey(m, m.Type()); ok && types.MayBeNull(k.t) {
				k.t = k.t.NonNull()
				out = append(out, k)
			}
		}
		return out
	}
	k, ok := c.castNarrow(as)
	if !ok {
		if k, ok = c.narrowKeyOf(as.X); !ok {
			return nil
		}
	}
	k.t = k.t.NonNull()
	return []narrow{k}
}

// safeArgCasts returns the smart casts of the casts and the x!! in the
// arguments of a safe call x, a?.f(b as T), which run if it isn't null:
// after a?.f(b as T) != null, b is a T.
func (c *Checker) safeArgCasts(x syntax.Expr) []narrow {
	call, ok := x.(*syntax.Call)
	if !ok {
		return nil
	}
	var out []narrow
	for _, a := range call.Args {
		if _, ok := a.(*syntax.Lambda); ok {
			continue
		}
		alwaysCasts(a, func(as *syntax.As) {
			if k, ok := c.castNarrow(as); ok {
				out = append(out, k)
			}
		})
		out = append(out, c.asserted(a)...)
	}
	return out
}

// tryAssigned returns the smart casts of vars, which blocks of a try
// assign, in its catch and finally blocks, which may run after any of
// those assignments: as with kotlinc, a var has the join of its type
// before the try and the types of the values assigned to it, String
// after s = "" before and in the try. It is the declared type when the
// blocks assign it other than with =, or in nested code.
func (c *Checker) tryAssigned(vars []*types.VarSym, blocks ...*syntax.Block) []narrow {
	var out []narrow
	for _, v := range vars {
		t := c.scope.narrowed(v)
		ok := true
		for _, b := range blocks {
			if b == nil || !ok {
				continue
			}
			inspect(b, func(n any) bool {
				if !ok {
					return false
				}
				switch n := n.(type) {
				case *syntax.Lambda, *syntax.LocalFun, *syntax.ObjectExpr, *syntax.LocalClass:
					if assignedNames(n)[v.Name] {
						ok = false
					}
					return false
				case *syntax.Unary:
					if name, is := assignedName(n); is && name == v.Name {
						ok = false
					}
				case *syntax.Assign:
					id, is := n.Target.(*syntax.Ident)
					if !is || id.Name != v.Name || id.Sym != nil && id.Sym != v {
						break
					}
					vt := n.Value.Type()
					if n.Op != syntax.ASSIGN || vt.K == types.Invalid || vt.K == types.Nothing || !c.subtype(vt, v.Type) {
						ok = false
						break
					}
					if vt.K == types.Null {
						vt = v.Type // assignedVar's
					}
					j, joined := c.join(t, vt)
					if !joined || j.K == types.Invalid {
						ok = false
						break
					}
					t = j
				}
				return ok
			})
		}
		if ok && t != v.Type && c.subtype(t, v.Type) {
			out = append(out, narrow{sym: v, t: t})
		}
	}
	return out
}

// onlyVars returns the smart casts in ns of the vars in vars.
func onlyVars(ns []narrow, vars []*types.VarSym) []narrow {
	var out []narrow
	for _, n := range ns {
		if n.recv == nil && slices.Contains(vars, n.sym) {
			out = append(out, n)
		}
	}
	return out
}

// elvisNarrowing returns the smart casts of x ?: false being true, and of
// x ?: true being false: x is then the value, so it isn't null, nor are
// its safe calls' receivers, and its own condition's smart casts hold.
func (c *Checker) elvisNarrowing(x *syntax.Binary) (whenTrue, whenFalse []narrow) {
	b, ok := x.Y.(*syntax.BoolLit)
	if !ok {
		return nil, nil
	}
	t, f := c.narrowing(x.X)
	n := c.equalNonNull(x.X, true)
	if b.Val {
		return nil, append(f[:len(f):len(f)], n...)
	}
	return append(t[:len(t):len(t)], n...), nil
}

// frameName is a frame's node and the name of a local var it assigns.
type frameName struct {
	node any
	name string
}

// assignChecked records that assignment a of a local var, checked,
// assigns it a value of type t.
func (c *Checker) assignChecked(a *syntax.Assign, t types.Type) {
	if c.assignTypes == nil {
		c.assignTypes = map[*syntax.Assign]types.Type{}
	}
	c.assignTypes[a] = t
}

// frameAllows reports whether a smart cast to t of local var v, declared
// at scope depth depth, holds in the frames entered since, as K2's
// FirLocalVariableAssignmentAnalyzer has it. Of the outermost one,
// unless it is the only one and runs in place, every assignment of v,
// nested ones included, may come between the check and the read: a
// frame that doesn't run in place may run while it runs, and the lambdas
// of a call aren't checked in order. So each must have been checked
// already and assign v a value of type t: as in K2, a later one, whose
// type the code doesn't know yet, is unstable whatever it assigns.
// x++ isn't an assignment here, as in K2.
func (c *Checker) frameAllows(v *types.VarSym, t types.Type, depth int) bool {
	n := c.scope.depth - depth
	if n <= 0 || depth >= len(c.lambdas) {
		return true
	}
	f := c.lambdas[depth]
	if n == 1 && (f.InPlace || f.Inline && !f.Crossinline) {
		return true
	}
	var node any = f
	if f.Body == nil {
		if d, ok := c.classFrames[f]; ok {
			node = d
		} else if node = c.frameNodes[f]; node == nil {
			return true
		}
	}
	for _, a := range c.assignsIn(node, v.Name) {
		at, ok := c.assignTypes[a]
		if !ok || !c.subtype(at, t) {
			return false
		}
	}
	return true
}

// assignsIn returns the assignments of local name in node, a frame's
// lambda, local function or class, but in the blocks after a
// declaration of another local of the name, which shadows it.
func (c *Checker) assignsIn(node any, name string) []*syntax.Assign {
	key := frameName{node, name}
	if as, ok := c.frameMemo[key]; ok {
		return as
	}
	var as []*syntax.Assign
	var walk func(node any)
	walk = func(node any) {
		inspect(node, func(n any) bool {
			if b, ok := n.(*syntax.Block); ok && b != nil && n != node {
				for _, st := range b.Stmts {
					walk(st)
					if slices.Contains(declaredNames(st), name) {
						break
					}
				}
				return false
			}
			if a, ok := n.(*syntax.Assign); ok {
				if id, ok := a.Target.(*syntax.Ident); ok && id.Name == name {
					as = append(as, a)
				}
			}
			return true
		})
	}
	walk(node)
	if c.frameMemo == nil {
		c.frameMemo = map[frameName][]*syntax.Assign{}
	}
	c.frameMemo[key] = as
	return as
}

// smartcastImpossible reports kotlinc's SMARTCAST_IMPOSSIBLE when x, the
// receiver of a member name that its type doesn't take, is a local var
// whose smart-cast type would take it, but a closure may assign it. It
// returns that type, on which kotlinc goes on resolving.
func (c *Checker) smartcastImpossible(x syntax.Expr, name string, nullable bool) (types.Type, bool) {
	id, ok := x.(*syntax.Ident)
	if !ok {
		return types.Type{}, false
	}
	w, ok := c.unstableCasts[id]
	if !ok || types.MayBeNull(w) || !c.namedOnNonNull(w, name) || !nullable && !c.unstableTakes(w, name) {
		return types.Type{}, false
	}
	c.errorf(id.P, "SMARTCAST_IMPOSSIBLE", "smart cast to '%s' is impossible, because '%s' is a local variable that is mutated in a capturing closure", w, id.Name)
	return w, true
}

// unstableNarrowing returns the smart cast of var sym that a closure's
// assignment makes unstable here, which kotlinc reports as
// SMARTCAST_IMPOSSIBLE where only it takes a use of sym.
func (c *Checker) unstableNarrowing(sym *types.VarSym) (types.Type, bool) {
	t := c.scope.narrowed(sym)
	if t == sym.Type || !isVar(sym) || c.varStable(sym, t) || c.scope.narrowedStale(sym) {
		return types.Type{}, false
	}
	return t, true
}

// unstableCompound reports, as K2 does, x op= v on a var x of type tt
// whose operator only the smart cast a closure's assignment rules out
// takes as SMARTCAST_IMPOSSIBLE: x += "" of an Any? x smart cast to
// String outside a lambda without a contract. It reports whether it did.
func (c *Checker) unstableCompound(s *syntax.Assign, v *types.VarSym, tt types.Type) bool {
	assignName, opName := opNames[s.Op], opNames[arithOf(s.Op)]
	w, ok := c.unstableNarrowing(v)
	if !ok || c.scope.narrowedDepth(v) >= len(c.lambdas) {
		// Not one made in the lambda it is in: y += "" after
		// require(y is String) in the lambda that assigns y stays
		// unresolved, as in K2.
		return false
	}
	if types.MayBeNull(w) || c.namedOnNonNull(tt, assignName) || c.namedOnNonNull(tt, opName) ||
		!c.builtinNamed(w, assignName) && !c.builtinNamed(w, opName) {
		return false
	}
	c.errorf(s.Target.Pos(), "SMARTCAST_IMPOSSIBLE", "smart cast to '%s' is impossible, because '%s' is a local variable that is mutated in a capturing closure", w, v.Name)
	c.unresolvedArg(s.Value)
	// As in K2, the call resolves on w all the same, and v holds its
	// result after: x.length after x += "" for an x smart cast to String.
	if vt := s.Value.Type(); s.Op == syntax.PLUS_EQ && w == types.StringType || w.IsNumeric() && vt == w {
		c.assignedVar(v, w, false)
		c.assignChecked(s, w)
	}
	return true
}

// unstableMember checks x.Name, which x.X's type doesn't take, on the
// smart-cast type a closure's assignment rules out, if x.X is such a local
// var and that type takes it: kotlinc's SMARTCAST_IMPOSSIBLE.
func (c *Checker) unstableMember(x *syntax.Member) (types.Type, bool) {
	id, ok := x.X.(*syntax.Ident)
	if !ok || x.Safe {
		return types.Type{}, false
	}
	w, ok := c.unstableCasts[id]
	if !ok || types.MayBeNull(w) {
		return types.Type{}, false
	}
	n := len(c.errs)
	x.X = checked(id, w)
	t := c.memberOn(x, w)
	if len(c.errs) > n && c.errs[n].Name == "UNRESOLVED_REFERENCE" && c.errs[n].Pos == x.P || libraryExt(x.Getter) {
		c.errs, x.X = c.errs[:n], id
		return types.Type{}, false
	}
	errs := slices.Clone(c.errs[n:])
	c.errs = c.errs[:n]
	c.errorf(id.P, "SMARTCAST_IMPOSSIBLE", "smart cast to '%s' is impossible, because '%s' is a local variable that is mutated in a capturing closure", w, id.Name)
	c.errs = append(c.errs, errs...)
	return t, true
}

// unstableTakes reports whether kotlinc resolves name on w, the type of an
// unstable smart cast of a receiver whose own type doesn't take it: a
// member of w does, or an extension of the program's, not one of the
// libraries': of an Any y smart cast to String, y.length, not y.indices.
func (c *Checker) unstableTakes(w types.Type, name string) bool {
	if w == types.StringType {
		switch name {
		case "length", "get", "plus", "subSequence", "compareTo":
			return true
		}
	} else if cls := c.classOf(w); cls != nil {
		cls.Ensure()
		if len(c.javaMethods(cls, name)) > 0 || c.hasProp(cls, name) {
			return true
		}
	}
	if slices.ContainsFunc(c.extCallees(name, w), func(e callee) bool { return e.f.Decl != nil }) {
		return true
	}
	n := len(c.errs)
	m := &syntax.Member{Name: name}
	_, found := c.extProp(m, w)
	c.errs = c.errs[:n]
	return found && !libraryExt(m.Getter)
}

// libraryExt reports whether f is a top-level extension function read
// from a class file.
func libraryExt(f *types.FunSym) bool {
	return f != nil && f.Owner == nil && f.Recv.K != types.Invalid && f.Decl == nil
}

// flowMark is what markFlow records of the assignments nested code and
// frames make, for resetFlow to drop those a speculative check adds.
type flowMark struct {
	nested map[*types.VarSym]int
	frame  map[varFrame]int
}

// markFlow records the assignments nestedAssigns and frameAssigns hold.
func (c *Checker) markFlow() flowMark {
	m := flowMark{nested: make(map[*types.VarSym]int, len(c.nestedAssigns)), frame: make(map[varFrame]int, len(c.frameAssigns))}
	for v, as := range c.nestedAssigns {
		m.nested[v] = len(as)
	}
	for f, as := range c.frameAssigns {
		m.frame[f] = len(as)
	}
	return m
}

// resetFlow drops the assignments recorded since mark m: a probe of a
// collection literal against a candidate type, whose lambdas assign
// vars, doesn't make the vars' smart casts after it unstable, as
// x = null in a lambda of a literal kc tried as a Y and then a Z.
func (c *Checker) resetFlow(m flowMark) {
	for v, as := range c.nestedAssigns {
		if n, ok := m.nested[v]; !ok {
			delete(c.nestedAssigns, v)
		} else if len(as) > n {
			c.nestedAssigns[v] = as[:n:n]
		}
	}
	for f, as := range c.frameAssigns {
		if n, ok := m.frame[f]; !ok {
			delete(c.frameAssigns, f)
		} else if len(as) > n {
			c.frameAssigns[f] = as[:n:n]
		}
	}
}

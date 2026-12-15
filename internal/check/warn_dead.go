package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// This file reports, with -Wextra, the code after a statement that always
// jumps, as kotlinc's extra UnreachableCodeChecker does: UNREACHABLE_CODE
// at each statement that can't run, and at one that jumps before it
// completes, as val s = todo(), whose declaration never happens. It
// follows how kotlinc marks the code, which reports the condition and
// branch statements of an if or a when that can't run, but only the
// start of a loop, a try, a lambda or a local declaration, and the start
// of each property delegate in it. A class whose superclass constructor
// call jumps, class C : B(todo()), has its initializers reported.

// deadCode reports the code of the file's checked code that can't run, as
// kotlinc's extra UnreachableCodeChecker does: with -Wextra, as
// UNREACHABLE_CODE, and with Options.DeadCode, to a DeadCodeRecorder.
func (c *Checker) deadCode() {
	// Before the walk, so that unreachableWarnings skips the blocks
	// reported here.
	done := map[*syntax.ClassDecl]bool{}
	for _, d := range c.classes {
		c.classDeadCode(d, done)
	}
	for _, d := range exprBodies(c.file.Decls) {
		c.deadExprBody(d)
	}
	walkCode(c.file.Decls, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Binary:
			c.deadLogicOperand(n)
		case *syntax.Lambda:
			if n.Ref != nil && n.Body != nil {
				c.markBlockDead(n.Body) // not written: unreachableWarnings skips it
			}
		case *syntax.LocalFun:
			c.deadExprBody(n.Decl)
		case *syntax.ObjectExpr:
			c.classDeadCode(n.Decl, done)
			if n.Decl != nil {
				for _, d := range exprBodies(n.Decl.Members) {
					c.deadExprBody(d)
				}
			}
		case *syntax.LocalClass:
			c.classDeadCode(n.Decl, done)
			if n.Decl != nil {
				for _, d := range exprBodies(n.Decl.Members) {
					c.deadExprBody(d)
				}
			}
		case *syntax.Block:
			c.unreachableWarnings(n)
		case *syntax.Call:
			c.deadSelector(n)
		case *syntax.Member:
			c.deadSelector(n)
		case *syntax.While:
			if n.Do {
				c.deadDoWhileCond(n)
			} else {
				c.deadWhileBody(n)
			}
		}
		return true
	})
}

// exprBodies returns the functions and accessors with expression bodies
// among decls and the members of the classes among them, nested ones
// too, but not those in local classes or object expressions.
func exprBodies(decls []syntax.Decl) []*syntax.FunDecl {
	var out []*syntax.FunDecl
	fun := func(d *syntax.FunDecl) {
		if d != nil && !d.Generated && d.ExprBody != nil {
			out = append(out, d)
		}
	}
	var visit func(decls []syntax.Decl)
	visit = func(decls []syntax.Decl) {
		for _, d := range decls {
			switch d := d.(type) {
			case *syntax.FunDecl:
				fun(d)
			case *syntax.PropDecl:
				if !d.Generated {
					fun(d.Getter)
					fun(d.Setter)
				}
			case *syntax.ClassDecl:
				if !d.Generated && !d.Synthetic {
					visit(d.Members)
				}
			}
		}
	}
	visit(decls)
	return out
}

// deadExprBody reports the part of function d's expression body that
// can't run, if the body always jumps, as of a statement: kotlinc leaves
// the body's implicit return out of its graph's unreachable code, and
// reports what it returns, as x?.let { throw it } ?: fail().
func (c *Checker) deadExprBody(d *syntax.FunDecl) {
	if d == nil || d.Generated || d.ExprBody == nil {
		return
	}
	expected := d.Ret != nil && (d.Sym == nil || d.Sym.Ret.K != types.Nothing)
	if c.cfgJumps(d.ExprBody, expected) {
		c.partlyDead(&syntax.ExprStmt{X: d.ExprBody})
	}
}

// noteJump records that statement jump of block b always jumps, or, if it
// is -1, that none does: b's check may be repeated.
func (c *Checker) noteJump(b *syntax.Block, jump int) {
	if jump < 0 {
		delete(c.blockJumps, b)
		return
	}
	if c.blockJumps == nil {
		c.blockJumps = map[*syntax.Block]int{}
	}
	c.blockJumps[b] = jump
}

// unreachableWarnings reports the unreachable code of block b, which
// isn't in code reported already.
func (c *Checker) unreachableWarnings(b *syntax.Block) {
	if c.deadBlocks[b] {
		return
	}
	i := c.jumpingStmt(b)
	if i < 0 {
		return
	}
	c.partlyDead(b.Stmts[i])
	for _, s := range b.Stmts[i+1:] {
		c.deadStmt(s)
	}
}

// jumpingStmt returns the index of the statement of block b that always
// jumps in kotlinc's graph, by kc's judgment (stmtJumps) or not: x::f of
// an x that jumps, an object expression whose superclass's constructor
// call jumps. A loop is one only if kc found it never ends. It returns -1
// if there is none. Past the statement kc found jumps, it looks on only
// if that one doesn't in kotlinc's graph: val v = try { f() } catch (e:
// E) { return } is of type Nothing where f() is ambiguous, but only
// reading v jumps there.
func (c *Checker) jumpingStmt(b *syntax.Block) int {
	n, j := len(b.Stmts), -1
	if k, ok := c.blockJumps[b]; ok && c.stmtCFGJumps(b.Stmts[k]) {
		n, j = k+1, k
	} else if ok {
		j = k
	}
	return slices.IndexFunc(b.Stmts[:n], func(s syntax.Stmt) bool {
		_, loop := s.(*syntax.While)
		return (!loop || j >= 0 && s == b.Stmts[j]) && c.stmtCFGJumps(s)
	})
}

// deadDoWhileCond reports the condition of do-while loop s if its body
// always jumps, but not by a continue of s, which goes to the condition.
func (c *Checker) deadDoWhileCond(s *syntax.While) {
	if c.deadBlocks[s.Body] || c.jumpingStmt(s.Body) < 0 {
		return
	}
	cont := false
	syntax.Inspect(s.Body, func(n any) bool {
		if j, ok := n.(*syntax.Jump); ok && j.Kind == syntax.CONTINUE && j.Loop == s {
			cont = true
		}
		return !cont
	})
	if !cont {
		c.unreachable(s.Cond, syntax.StartPos(s.Cond))
		c.markDead(s.Cond)
	}
}

// partlyDead reports the part of statement s, which always jumps, that
// can't run.
func (c *Checker) partlyDead(s syntax.Stmt) {
	report := false
	switch s := s.(type) {
	case *syntax.ExprStmt:
		switch x := s.X.(type) {
		case *syntax.If:
			if c.cfgJumps(x.Cond, false) {
				c.deadOperation(x.Cond)
				c.deadBlock(x.Then)
				c.deadBlock(x.Else)
			}
			return
		case *syntax.When:
			if c.cfgJumps(x.Subject, false) {
				c.deadOperation(x.Subject)
				c.deadBranches(x)
			}
			return
		case *syntax.Jump:
			// return todo(), but not return null!!, whose null!! takes
			// the function's return type, if it isn't Unit.
			report = c.cfgJumps(x.X, true)
		default:
			report = c.operandJumps(s.X)
			if !report && c.elvisJumps(s.X) {
				// An elvis that never completes: kotlinc's command line
				// reports only the code after it, the Analysis API's
				// directDiagnostics the elvis too.
				if r, ok := c.recorder().(DeadCodeRecorder); ok {
					r.DeadCode(s)
				}
			}
		}
	case *syntax.While:
		report = !s.Do && c.cfgJumps(s.Cond, false) // not one that never ends
	default:
		report = c.stmtCFGJumps(s)
	}
	if report {
		p := syntax.StmtPos(s)
		if es, ok := s.(*syntax.ExprStmt); ok {
			if l, ok := es.X.(*syntax.Lambda); ok && l.Ref != nil && l.Ref.X != nil {
				p = syntax.StartPos(l.Ref.X) // x::f, which starts at x
			} else {
				p = c.deadFrom(es.X)
			}
		}
		c.markSelectors(s)
		c.unreachable(s, p)
	}
}

// deadOperation reports e, an if's condition or a when's subject that
// always jumps, if it jumps through an operand, after which the rest of
// it can't run, as kotlinc does: x == 2 of an x of type Nothing, at the
// ==, but not x itself, nor the && of true && break.
func (c *Checker) deadOperation(e syntax.Expr) {
	if b, ok := unchecked(e).(*syntax.Binary); ok && (b.Op == syntax.AND || b.Op == syntax.OR || b.Op == syntax.ELVIS) {
		return
	}
	if c.operandJumps(e) {
		c.markSelectors(e)
		c.unreachable(e, c.deadFrom(e))
	}
}

// deadFrom returns where the part of expression e that can't run starts,
// as kotlinc reports it: at the operator of a binary expression whose
// left operand jumps as a whole, inside that operand if only its own
// operand does, likewise at the dot of a member access or call, and
// otherwise at e's start.
func (c *Checker) deadFrom(e syntax.Expr) syntax.Pos {
	if b, ok := unchecked(e).(*syntax.Binary); ok && b.Op != syntax.AND && b.Op != syntax.OR && b.Op != syntax.ELVIS && b.X != nil && b.P.Line > 0 {
		if c.cfgJumps(b.X, false) && c.operandJumps(b.X) {
			return c.deadFrom(b.X)
		}
		return b.P
	}
	var m *syntax.Member
	switch x := unchecked(e).(type) {
	case *syntax.Call:
		if !x.Invoke {
			m, _ = x.Fun.(*syntax.Member)
		}
	case *syntax.Member:
		m = x
	}
	if m != nil && m.X != nil && m.Dot.Line > 0 && !m.Safe {
		// At the dot of x.f(todo()) or todo().f(), after x, which runs,
		// or inside x if only its own operand jumps.
		if c.cfgJumps(m.X, false) && c.operandJumps(m.X) {
			return c.deadFrom(m.X)
		}
		return m.Dot
	}
	return syntax.StartPos(e)
}

// stmtCFGJumps reports whether statement s, which kc found always jumps,
// does so in kotlinc's control flow graph too (see cfgJumps). A loop kc
// found never ends is trusted.
func (c *Checker) stmtCFGJumps(s syntax.Stmt) bool {
	switch s := s.(type) {
	case *syntax.ExprStmt:
		return c.cfgJumps(s.X, false)
	case *syntax.VarStmt:
		return s.Delegate == nil && c.cfgJumps(s.Init, declaredNotNothing(s))
	case *syntax.Destructure:
		return c.cfgJumps(s.Init, false)
	case *syntax.Assign:
		return c.assignJumps(s)
	case *syntax.For:
		return c.cfgJumps(s.Range, false)
	case *syntax.While:
		return true
	}
	return false
}

// assignJumps reports whether assignment s always jumps before it
// assigns. Its value has the target's type as expected type.
func (c *Checker) assignJumps(s *syntax.Assign) bool {
	switch t := s.Target.(type) {
	case *syntax.Member:
		if c.cfgJumps(t.X, false) {
			return true
		}
	case *syntax.Index:
		if c.cfgJumps(t.X, false) || !hasSafeCall(t.X) && c.anyCFGJumps(t.Args) {
			return true
		}
	}
	return c.cfgJumps(s.Value, true)
}

// cfgJumps reports whether evaluating e always jumps as kotlinc's control
// flow graph has it, which jumps differs from: there, x as Nothing doesn't
// jump, nor does x!! where an expected type, as of val y: Int = null!!,
// gives it that type instead of Nothing. expected is set when e has one.
func (c *Checker) cfgJumps(e syntax.Expr, expected bool) bool {
	if e == nil {
		return false
	}
	switch e := e.(type) {
	case *syntax.As:
		return c.cfgJumps(e.X, false)
	case *syntax.NotNull:
		if expected {
			return c.cfgJumps(e.X, false)
		}
	case *syntax.If:
		// Its branches don't get its expected type.
		return c.cfgJumps(e.Cond, false) ||
			e.Else != nil && c.blockCFGJumps(e.Then) && c.blockCFGJumps(e.Else)
	case *syntax.When:
		if c.cfgJumps(e.Subject, false) {
			return true
		}
		exhaustive := c.coveredWhens[e]
		for _, br := range e.Branches {
			exhaustive = exhaustive || br.Else && br.Guard == nil
			if !c.blockCFGJumps(br.Body) {
				return false
			}
		}
		return exhaustive
	case *syntax.Try:
		if c.blockCFGJumps(e.Finally) {
			return true
		}
		if !c.blockCFGJumps(e.Body) {
			return false
		}
		for _, ct := range e.Catches {
			if !c.blockCFGJumps(ct.Body) {
				return false
			}
		}
		return true
	case *syntax.Checked:
		return c.cfgJumps(e.X, expected)
	case *syntax.Binary:
		if e.Op == syntax.ELVIS && e.X != nil && e.Y != nil {
			// Not by its type: x?.also { throw it }?.hashCode() ?: fail()
			// never completes, (if (b) null else fail()) ?: fail() does.
			return c.cfgJumps(e.X, false) || c.elvisJumps(e)
		}
		if t := e.Type(); t.K == types.Nothing && !t.N {
			return true
		}
		return c.operandJumps(e)
	case *syntax.Lambda:
		return e.Ref != nil && c.operandJumps(e) // x::f, not a lambda
	case *syntax.Jump, *syntax.Call, *syntax.Member, *syntax.Index, *syntax.Unary, *syntax.Is,
		*syntax.StringLit, *syntax.Ident, *syntax.This, *syntax.ObjectExpr:
		// A variable of type Nothing too: reading it jumps.
	default:
		return false // not judged: a lambda, an object expression, ...
	}
	if t := e.Type(); t.K == types.Nothing && !t.N {
		return true
	}
	return c.operandJumps(e)
}

// declaredNotNothing reports whether variable s is declared with a type
// other than Nothing, which its initializer has as expected type.
func declaredNotNothing(s *syntax.VarStmt) bool {
	return s.Type != nil && (s.Sym == nil || s.Sym.Type.K != types.Nothing)
}

// blockCFGJumps reports whether block b, an if's or a when's branch or a
// try's block or catch, always jumps (see cfgJumps). A loop does only if
// kc found it never ends (jumpingStmt): while (true) { if (b) break } in
// a try's block doesn't.
func (c *Checker) blockCFGJumps(b *syntax.Block) bool {
	return b != nil && c.jumpingStmt(b) >= 0
}

func (c *Checker) anyCFGJumps(es []syntax.Expr) bool {
	for _, e := range es {
		if c.cfgJumps(e, false) {
			return true
		}
	}
	return false
}

// operandJumps reports whether evaluating e always jumps before e itself
// is: an expression it always evaluates first jumps, as todo() in
// todo().foo() or bar(todo()), as kotlinc's control flow graph has it
// (see cfgJumps). That a lambda called in place jumps, as in
// run { return }, doesn't count: the call is where it jumps from.
func (c *Checker) operandJumps(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.Call:
		if e.Invoke {
			if c.cfgJumps(e.Fun, false) {
				return true
			}
		} else if m, ok := e.Fun.(*syntax.Member); ok {
			if c.cfgJumps(m.X, false) {
				return true
			}
			if hasSafeCall(m) {
				return false
			}
		}
		for _, a := range e.Args {
			if _, ok := a.(*syntax.Lambda); !ok && c.cfgJumps(a, false) {
				return true
			}
		}
	case *syntax.Member:
		return c.cfgJumps(e.X, false)
	case *syntax.Index:
		return c.cfgJumps(e.X, false) || !hasSafeCall(e.X) && c.anyCFGJumps(e.Args)
	case *syntax.Binary:
		// true && y and false || y always evaluate y.
		l, lit := unchecked(e.X).(*syntax.BoolLit)
		always := e.Op != syntax.AND && e.Op != syntax.OR && e.Op != syntax.ELVIS || lit && l.Val == (e.Op == syntax.AND)
		return c.cfgJumps(e.X, false) || always && c.cfgJumps(e.Y, false)
	case *syntax.Unary:
		return c.cfgJumps(e.X, false)
	case *syntax.As:
		return c.cfgJumps(e.X, false)
	case *syntax.Is:
		return c.cfgJumps(e.X, false)
	case *syntax.NotNull:
		return c.cfgJumps(e.X, false)
	case *syntax.StringLit:
		for _, p := range e.Parts {
			if c.cfgJumps(p.X, false) {
				return true
			}
		}
	case *syntax.Checked:
		return c.operandJumps(e.X)
	case *syntax.Lambda:
		// (break)::toString: the receiver is evaluated first.
		if r := e.Ref; r != nil {
			return r.X != nil && c.cfgJumps(r.X, false) || r.BoundExpr != nil && c.cfgJumps(r.BoundExpr, false)
		}
	case *syntax.ObjectExpr:
		// object : Foo(todo()) {}: the superclass's constructor call.
		return e.Decl != nil && c.superCallJumps(e.Decl) != nil
	}
	return false
}

// elvisJumps reports whether e is an elvis x ?: y that never completes in
// kotlinc's control flow graph, though it evaluates x: x only gives null
// there (elvisLeftNull), and y always jumps (see cfgJumps).
func (c *Checker) elvisJumps(e syntax.Expr) bool {
	x, ok := unchecked(e).(*syntax.Binary)
	return ok && x.Op == syntax.ELVIS && x.X != nil && x.Y != nil && c.elvisLeftNull(x.X) && c.cfgJumps(x.Y, false)
}

// safePos returns where safe call m's ?. is, which kotlinc reports its
// selector at: before its name, where it is written.
func safePos(m *syntax.Member) syntax.Pos {
	if m.P.Col > 2 {
		return syntax.Pos{Line: m.P.Line, Col: m.P.Col - 2}
	}
	return m.P
}

// deadSelector reports safe call e, if its selector can't run, as kotlinc
// does: its receiver is a safe call whose selector never completes, which
// only that selector's value gets to, as x?.also { throw it }?.hashCode(),
// at the first selector that can't run. The safe calls on e are reported
// with it, and e isn't if code reported already has it.
func (c *Checker) deadSelector(e syntax.Expr) {
	if c.deadSels[e] {
		return
	}
	var m *syntax.Member
	switch x := e.(type) {
	case *syntax.Call:
		if !x.Invoke {
			m, _ = x.Fun.(*syntax.Member)
		}
	case *syntax.Member:
		m = x
	}
	if m == nil || !m.Safe || !c.safeSelectorJumps(m.X) {
		return
	}
	p := safePos(m)
	for x := unchecked(m.X); ; {
		var in *syntax.Member
		switch y := x.(type) {
		case *syntax.Call:
			in, _ = y.Fun.(*syntax.Member)
		case *syntax.Member:
			in = y
		}
		if in == nil || !in.Safe || !c.safeSelectorJumps(in.X) {
			break
		}
		p = safePos(in)
		x = unchecked(in.X)
	}
	c.markSelectors(e)
	c.unreachable(e, p)
}

// markSelectors marks the calls and member accesses in n as in code
// reported as unreachable, which deadSelector doesn't judge.
func (c *Checker) markSelectors(n any) {
	syntax.Inspect(n, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Call:
			c.markSelector(n)
		case *syntax.Member:
			c.markSelector(n)
		}
		return true
	})
}

func (c *Checker) markSelector(e syntax.Expr) {
	if c.deadSels == nil {
		c.deadSels = map[syntax.Expr]bool{}
	}
	c.deadSels[e] = true
}

// elvisLeftNull reports whether the left operand l of an elvis only ever
// gives null in kotlinc's control flow graph, which has the edge from l
// to the elvis's value dead: l is a safe call whose selector never
// completes (safeSelectorJumps), from which only the receiver's null gets
// to the right operand, or l's type is Nothing?, as null's, but not as
// an if's, a when's or a try's, which kotlinc only infers with the
// elvis's.
func (c *Checker) elvisLeftNull(l syntax.Expr) bool {
	l = unchecked(l)
	if c.safeSelectorJumps(l) {
		return true
	}
	switch l.(type) {
	case *syntax.If, *syntax.When, *syntax.Try:
		return false
	}
	t := l.Type()
	return t.K == types.Null || t.K == types.Nothing && t.N
}

// safeSelectorJumps reports whether e is a safe call whose selector never
// completes in kotlinc's control flow graph: a call of type Nothing, or
// one that calls a lambda it takes at least once that always jumps, as
// x?.also { throw it }, or a safe call on such a safe call, which only
// that selector gets to: x?.also { throw it }?.hashCode().
func (c *Checker) safeSelectorJumps(e syntax.Expr) bool {
	var m *syntax.Member
	var call *syntax.Call
	switch x := unchecked(e).(type) {
	case *syntax.Call:
		mm, ok := x.Fun.(*syntax.Member)
		if !ok || x.Invoke {
			return false
		}
		m, call = mm, x
	case *syntax.Member:
		m = x
	default:
		return false
	}
	if !m.Safe {
		return false
	}
	if c.safeSelectorJumps(m.X) {
		return true
	}
	return call != nil && c.inPlaceJumps(call)
}

// inPlaceJumps reports whether call x passes a lambda that always jumps,
// out of it, to a parameter its callee's contract says it calls at least
// once, callsInPlace(f, EXACTLY_ONCE) or AT_LEAST_ONCE: kotlinc's graph
// has the call's end after the lambda's.
func (c *Checker) inPlaceJumps(x *syntax.Call) bool {
	f := x.Sym
	if f == nil || f.Once == nil && f.AtLeastOnce == nil {
		return false
	}
	for k, a := range x.Args {
		l, ok := unchecked(a).(*syntax.Lambda)
		if !ok || l.Ref != nil || l.Anon || l.Body == nil {
			continue
		}
		i := k
		if x.ArgMap != nil {
			if k >= len(x.ArgMap) {
				continue
			}
			i = x.ArgMap[k]
		}
		once := i >= 0 && (i < len(f.Once) && f.Once[i] || i < len(f.AtLeastOnce) && f.AtLeastOnce[i])
		if once && c.blockCFGJumps(l.Body) && !returnsTo(l) {
			return true
		}
	}
	return false
}

// returnsTo reports whether lambda l's body returns from l, return@label,
// which completes it.
func returnsTo(l *syntax.Lambda) bool {
	found := false
	syntax.Inspect(l.Body, func(n any) bool {
		if j, ok := n.(*syntax.Jump); ok && j.Kind == syntax.RETURN && j.Lambda == l {
			found = true
		}
		return !found
	})
	return found
}

// superCallJumps returns the call of class d's superclass's constructor
// in its header, B(x), if an argument of it always jumps, or nil.
func (c *Checker) superCallJumps(d *syntax.ClassDecl) *syntax.Call {
	for _, st := range d.Supers {
		if st.Call != nil && c.operandJumps(st.Call) {
			return st.Call
		}
	}
	return nil
}

// deadStmt reports statement s, which can't run.
func (c *Checker) deadStmt(s syntax.Stmt) {
	if es, ok := s.(*syntax.ExprStmt); ok {
		switch x := es.X.(type) {
		case *syntax.If:
			c.unreachable(x.Cond, syntax.StartPos(x.Cond))
			c.markDead(x.Cond)
			c.deadBlock(x.Then)
			c.deadBlock(x.Else)
			return
		case *syntax.When:
			if x.Subject != nil {
				c.unreachable(x.Subject, syntax.StartPos(x.Subject))
				c.markDead(x.Subject)
			}
			c.deadBranches(x)
			return
		}
	}
	c.markDead(s)
	switch s := s.(type) {
	case *syntax.LocalClass:
		c.unreachable(s.Decl, s.Decl.P)
	default:
		c.unreachable(s, syntax.StmtPos(s))
	}
	c.deadDelegates(s)
}

// deadDelegates reports each property delegate in statement s, which
// can't run, as kotlinc does, at its start: val x by lazy { }, in a
// lambda, a local class or function or an object expression too.
func (c *Checker) deadDelegates(s syntax.Stmt) {
	seen := map[*syntax.ClassDecl]bool{}
	var members func(d *syntax.ClassDecl)
	members = func(d *syntax.ClassDecl) {
		if d == nil || seen[d] {
			return
		}
		seen[d] = true
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.PropDecl:
				if m.DelegateOf != nil && m.Init != nil {
					c.unreachable(m.Init, syntax.StartPos(m.Init))
				}
			case *syntax.ClassDecl:
				members(m)
			}
		}
	}
	// walkCode enters the local classes and object expressions in the
	// code it walks; syntax.Inspect doesn't.
	see := func(n any) bool {
		switch n := n.(type) {
		case *syntax.VarStmt:
			if n.Delegate != nil {
				c.unreachable(n.Delegate, syntax.StartPos(n.Delegate))
			}
		case *syntax.LocalClass:
			members(n.Decl)
		case *syntax.ObjectExpr:
			members(n.Decl)
		}
		return true
	}
	syntax.Inspect(s, func(n any) bool {
		see(n)
		var d *syntax.ClassDecl
		switch n := n.(type) {
		case *syntax.LocalClass:
			d = n.Decl
		case *syntax.ObjectExpr:
			d = n.Decl
		}
		if d != nil {
			walkCode([]syntax.Decl{d}, see)
		}
		return true
	})
}

// deadBranches reports the branches of when x, which can't run.
func (c *Checker) deadBranches(x *syntax.When) {
	for _, br := range x.Branches {
		for _, cond := range br.Conds {
			if cond.X != nil {
				c.unreachable(cond.X, syntax.StartPos(cond.X))
				c.markDead(cond.X)
			} else {
				c.unreachable(nil, cond.P)
			}
		}
		if br.Guard != nil {
			c.markDead(br.Guard)
		}
		c.deadBlock(br.Body)
	}
}

// deadBlock reports the statements of block b, which can't run.
func (c *Checker) deadBlock(b *syntax.Block) {
	if b == nil {
		return
	}
	c.markBlockDead(b)
	for _, s := range b.Stmts {
		c.deadStmt(s)
	}
}

// markDead marks the blocks in n as unreachable code, reported already.
func (c *Checker) markDead(n any) {
	syntax.Inspect(n, func(n any) bool {
		switch n := n.(type) {
		case *syntax.Call:
			c.markSelector(n)
		case *syntax.Member:
			c.markSelector(n)
		case *syntax.Block:
			c.markBlockDead(n)
		case *syntax.Binary:
			if n.Op == syntax.AND || n.Op == syntax.OR {
				if c.deadLogic == nil {
					c.deadLogic = map[*syntax.Binary]bool{}
				}
				c.deadLogic[n] = true
			}
		case *syntax.ClassDecl:
			if c.deadClasses == nil {
				c.deadClasses = map[*syntax.ClassDecl]bool{}
			}
			c.deadClasses[n] = true
		}
		return true
	})
}

// deadWhileBody reports while loop s, at its start, if its condition is
// false, whose body never runs: as kotlinc, only the literal.
func (c *Checker) deadWhileBody(s *syntax.While) {
	if l, ok := unchecked(s.Cond).(*syntax.BoolLit); ok && !l.Val && !c.deadBlocks[s.Body] {
		c.unreachable(s, s.P)
		c.markDead(s.Body)
	}
}

// deadLogicOperand reports the right operand of x, true || y or
// false && y, which never runs: as kotlinc, only of a Boolean literal,
// not a constant, and each operand of a && or || on that side apart, as
// its graph has them.
func (c *Checker) deadLogicOperand(x *syntax.Binary) {
	l, ok := unchecked(x.X).(*syntax.BoolLit)
	if c.deadLogic[x] || x.Y == nil || !ok || l.Val != (x.Op == syntax.OR) || x.Op != syntax.OR && x.Op != syntax.AND {
		return
	}
	var leaves func(e syntax.Expr)
	leaves = func(e syntax.Expr) {
		if b, ok := e.(*syntax.Binary); ok && (b.Op == syntax.AND || b.Op == syntax.OR) && b.X != nil && b.Y != nil {
			leaves(b.X)
			leaves(b.Y)
			return
		}
		c.unreachable(e, syntax.StartPos(e))
	}
	leaves(x.Y)
	c.markDead(x.Y)
}

func (c *Checker) markBlockDead(b *syntax.Block) {
	if c.deadBlocks == nil {
		c.deadBlocks = map[*syntax.Block]bool{}
	}
	c.deadBlocks[b] = true
}

// unreachable reports the code that can't run at p: node n, a statement,
// an expression or a declaration, or nil where kotlinc reports what isn't
// written, as a lambda's implicit return, at its closing brace.
func (c *Checker) unreachable(n any, p syntax.Pos) {
	if r, ok := c.recorder().(DeadCodeRecorder); ok && n != nil {
		r.DeadCode(n)
	}
	if p.Line > 0 && c.u.extraWarnings {
		c.warnf(p, "UNREACHABLE_CODE", "unreachable code")
	}
}

// classDeadCode reports the code of class d that can't run, and of the
// classes nested in it, once: the initializers, init blocks and
// secondary constructors' bodies that its initialization runs after a
// property's initializer or an init block that always jumps, as with
// kotlinc, which judges a class's initialization as one graph.
func (c *Checker) classDeadCode(d *syntax.ClassDecl, done map[*syntax.ClassDecl]bool) {
	if d == nil || done[d] || d.Generated || d.Synthetic || c.deadClasses[d] {
		return
	}
	done[d] = true
	dead := false
	if call := c.superCallJumps(d); call != nil && !d.Anonymous {
		// class C : B(todo()): the call, then the initializers. An object
		// expression's is reported with the code it is in.
		c.unreachable(call, syntax.StartPos(call))
		dead = true
	}
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.ClassDecl:
			c.classDeadCode(m, done)
		case *syntax.PropDecl:
			switch {
			case m.Init == nil || m.Generated:
			case dead:
				c.deadInit(m.Init)
			case m.DelegateOf != nil:
				dead = c.cfgJumps(m.Init, false)
			default:
				dead = c.cfgJumps(m.Init, m.Type != nil && (m.Sym == nil || m.Sym.Type.K != types.Nothing))
			}
		case *syntax.InitBlock:
			if dead {
				c.deadBlock(m.Body)
			} else {
				dead = c.blockCFGJumps(m.Body)
			}
		}
	}
	if !dead {
		return
	}
	for _, m := range d.Members {
		if s, ok := m.(*syntax.SecondaryCtor); ok && s.Serial == nil {
			// Its body runs after the class's initializers.
			c.unreachable(s, s.P)
			c.deadBlock(s.Body)
		}
	}
}

// deadInit reports the initializer or delegate e of a property, which
// can't run, where kotlinc does: at its start and, of a lambda or a call
// with a trailing one, as lazy { }, at the lambda's closing brace; of an
// object expression, at the closing braces of its properties' lambdas,
// and a delegate call's start.
func (c *Checker) deadInit(e syntax.Expr) {
	c.unreachable(e, syntax.StartPos(e))
	if o, ok := e.(*syntax.ObjectExpr); ok && o.Decl != nil {
		for _, m := range o.Decl.Members {
			if pd, ok := m.(*syntax.PropDecl); ok && pd.Init != nil {
				if l := trailingLambda(pd.Init); l != nil {
					if _, call := pd.Init.(*syntax.Call); call {
						c.unreachable(pd.Init, syntax.StartPos(pd.Init))
					}
					c.unreachable(nil, l.Body.End)
				}
			}
		}
	} else if l := trailingLambda(e); l != nil {
		c.unreachable(nil, l.Body.End)
	}
	c.markDead(e)
}

// trailingLambda returns e if it is a lambda or an anonymous function,
// or the lambda that call e takes last, or nil.
func trailingLambda(e syntax.Expr) *syntax.Lambda {
	switch e := e.(type) {
	case *syntax.Lambda:
		if e.Body != nil {
			return e
		}
	case *syntax.Call:
		if len(e.Args) > 0 {
			if l, ok := e.Args[len(e.Args)-1].(*syntax.Lambda); ok && l.Body != nil {
				return l
			}
		}
	}
	return nil
}

// markElseless records e, an if without an else or a when that isn't
// exhaustive used as an expression, which kotlinc reports (see
// elselessJumps).
func (c *Checker) markElseless(e syntax.Expr) {
	if c.elseless == nil {
		c.elseless = map[syntax.Expr]bool{}
	}
	c.elseless[e] = true
}

// elselessJumps reports whether e is an if or when markElseless recorded
// whose branches all jump. kotlinc types it Nothing, the join of its
// branches, so the code after x ?: if (b) return sees x not null.
func (c *Checker) elselessJumps(e syntax.Expr) bool {
	e = unchecked(e)
	if !c.elseless[e] {
		return false
	}
	switch e := e.(type) {
	case *syntax.If:
		return c.blockCFGJumps(e.Then)
	case *syntax.When:
		for _, br := range e.Branches {
			if !c.blockCFGJumps(br.Body) {
				return false
			}
		}
		return len(e.Branches) > 0
	}
	return false
}

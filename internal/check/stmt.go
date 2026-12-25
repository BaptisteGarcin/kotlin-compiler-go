package check

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

func (c *Checker) push() { c.scope = &scope{parent: c.scope, depth: c.scope.depth} }
func (c *Checker) pop() {
	for _, v := range c.scope.aliased {
		c.unalias(v)
	}
	c.scope = c.scope.parent
}

// block checks a block. If valueUsed, the last statement is its value and
// is checked against want.
func (c *Checker) block(b *syntax.Block, want types.Type, valueUsed bool) types.Type {
	if c.file.Annotated != nil {
		c.blockAnnotations(b)
	}
	exit := c.exitWatch
	c.exitWatch = nil
	if lf, ok := braceless(b).(*syntax.LocalFun); ok {
		// for (x in xs) fun f() {}: a body without braces is an
		// expression, which a named function can't be.
		c.errorf(lf.Decl.P, "SINGLE_ANONYMOUS_FUNCTION_WITH_NAME_ERROR", "anonymous functions with names are prohibited")
	}
	c.push()
	t := c.stmts(b, want, valueUsed)
	if b.LostJump {
		// A statement left out may jump, as kotlinc, which keeps it,
		// may find: return a + of a function's body is its return.
		t = types.NothingType
	}
	if exit != nil {
		exit.record(c, t)
	}
	c.blockScope = c.scope
	c.pop()
	return t
}

// braceless returns the statement of a body without braces, as of if (c)
// f(), or nil.
func braceless(b *syntax.Block) syntax.Stmt {
	if b.End.Line == 0 && len(b.Stmts) == 1 {
		return b.Stmts[0]
	}
	return nil
}

// stmts checks a block's statements in the current scope.
func (c *Checker) stmts(b *syntax.Block, want types.Type, valueUsed bool) types.Type {
	t := types.UnitType
	nothing := false
	jump := -1 // the statement that always jumps
	for i, s := range b.Stmts {
		last := i == len(b.Stmts)-1
		c.site = varSite{b, i}
		var branches syntax.Expr // an if or when the block ends with, inferred in sink
		var sink *system
		if last && b == c.tailBlock {
			if es, ok := s.(*syntax.ExprStmt); ok && valueUsed && branchValue(es.X) {
				c.branchSink, branches, sink = c.tailSink, es.X, c.tailSink
			} else {
				c.sink = c.tailSink
			}
			c.tailBlock = nil
		}
		if rec := c.recorder(); rec != nil {
			if nothing {
				rec.Unreachable(s)
			}
			rec.Stmt(s, valueUsed && last)
		}
		st := c.stmt(s, valueUsed && last, want)
		c.placeSAMObjects(reflect.ValueOf(&b.Stmts[i]).Elem())
		if branches != nil {
			c.branchSink = nil
			if st.HasVars() && sink.owns(st) {
				sink.fixups = append(sink.fixups, func(s *system) { branches.SetType(s.final(st)) })
			}
		}
		if st.K == types.Nothing || stmtJumps(s) {
			if !nothing {
				jump = i
			}
			nothing = true
		}
		if last {
			t = st
		}
		c.narrowAfter(s)
	}
	if nothing {
		t = types.NothingType
	}
	// UNREACHABLE_CODE (with -Wextra) and tailrec's warnings read them.
	c.noteJump(b, jump)
	b.T = t
	return t
}

// stmtJumps reports whether a statement always jumps, though its type
// isn't Nothing: what it always evaluates is, as foo(x, return y),
// val a = Array(n, return "OK") and for (i in 1u..return "OK").
func stmtJumps(s syntax.Stmt) bool {
	switch s := s.(type) {
	case *syntax.ExprStmt:
		return jumps(s.X)
	case *syntax.VarStmt:
		return s.Delegate == nil && jumps(s.Init)
	case *syntax.Destructure:
		return jumps(s.Init)
	case *syntax.Assign:
		switch t := s.Target.(type) {
		case *syntax.Member:
			if jumps(t.X) {
				return true
			}
		case *syntax.Index:
			if jumps(t.X) || !hasSafeCall(t.X) && anyJumps(t.Args) {
				return true
			}
		}
		return jumps(s.Value)
	case *syntax.For:
		return jumps(s.Range)
	case *syntax.While:
		// A do-while loop whose condition jumps only ends by a break,
		// which may be the condition's own: do { } while (break).
		return jumps(s.Cond) && (!s.Do || !hasBreak(s.Body, s) && !hasBreak(s.Cond, s))
	}
	return false
}

// jumps reports whether evaluating e always jumps: e, or an expression
// that evaluating it always evaluates, is of type Nothing, as return y
// in foo(x, return y), or it is a lambda that the call it is passed to
// calls exactly once, whose body jumps out of it, as { return a.y } in
// C().apply { return a.y }. The expressions it always evaluates are
// those that alwaysCasts walks.
func jumps(e syntax.Expr) bool {
	if e == nil {
		return false
	}
	if t := e.Type(); t.K == types.Nothing && !t.N {
		return true
	}
	switch e := e.(type) {
	case *syntax.Call:
		if e.Invoke {
			if jumps(e.Fun) {
				return true
			}
		} else if m, ok := e.Fun.(*syntax.Member); ok {
			if jumps(m.X) {
				return true
			}
			if hasSafeCall(m) {
				return false
			}
		}
		for _, a := range e.Args {
			if l, ok := a.(*syntax.Lambda); ok {
				if l.Once && l.Body != nil && l.Body.T.K == types.Nothing && !returnsFrom(l) {
					return true
				}
				continue
			}
			if jumps(a) {
				return true
			}
		}
	case *syntax.Member:
		return jumps(e.X)
	case *syntax.Index:
		return jumps(e.X) || !hasSafeCall(e.X) && anyJumps(e.Args)
	case *syntax.Binary:
		return jumps(e.X) || e.Op != syntax.AND && e.Op != syntax.OR && e.Op != syntax.ELVIS && jumps(e.Y)
	case *syntax.Unary:
		return jumps(e.X)
	case *syntax.As:
		return jumps(e.X)
	case *syntax.Is:
		return jumps(e.X)
	case *syntax.NotNull:
		return jumps(e.X)
	case *syntax.If:
		return jumps(e.Cond)
	case *syntax.When:
		return jumps(e.Subject)
	case *syntax.StringLit:
		for _, p := range e.Parts {
			if jumps(p.X) {
				return true
			}
		}
	}
	return false
}

func anyJumps(es []syntax.Expr) bool {
	for _, e := range es {
		if jumps(e) {
			return true
		}
	}
	return false
}

// returnsFrom reports whether lambda l has a return from it, return@l,
// whose type is Nothing but which completes the call l is passed to.
func returnsFrom(l *syntax.Lambda) bool {
	found := false
	inspect(l.Body, func(n any) bool {
		if j, ok := n.(*syntax.Jump); ok && j.Kind == syntax.RETURN && j.Lambda == l {
			found = true
		}
		return !found
	})
	return found
}

// returnNarrows returns the smart casts that hold once call returns: its
// function's contract's, and those of require(cond) and check(cond), after
// which cond holds, and of requireNotNull(x) and checkNotNull(x), after
// which x isn't null.
func (c *Checker) returnNarrows(call *syntax.Call) []narrow {
	out := c.contractNarrows(call, -1)
	if len(call.Args) == 0 {
		return out
	}
	switch call.Builtin {
	case types.Require, types.Check:
		whenTrue, _ := c.narrowing(call.Args[0])
		out = append(out, whenTrue...)
	case types.RequireNotNull, types.CheckNotNull:
		out = append(out, c.equalNonNull(call.Args[0], true)...)
	}
	return out
}

// argReturnNarrows applies the smart casts that the calls argument a
// always evaluates imply once they return (see returnNarrows), to the
// arguments after it.
func (c *Checker) argReturnNarrows(a syntax.Expr) {
	alwaysEvaluated(a, func(*syntax.As) {}, func(call *syntax.Call) {
		if call.Sym != nil || call.Builtin != 0 {
			c.scope.narrows = append(c.scope.narrows, c.returnNarrows(call)...)
		}
	})
}

// narrowAfter applies smart casts that hold after a statement such as
// `if (x == null) return` or `x as T`.
func (c *Checker) narrowAfter(s syntax.Stmt) {
	cast := func(as *syntax.As) {
		if k, ok := c.castNarrow(as); ok {
			// And the values that hold x's: after val a = d.any; a as A,
			// d.any is an A, as in K2.
			c.scope.narrows = append(append(c.scope.narrows, k), c.impliedBy(k)...)
		}
	}
	// A call anywhere in the statement that always returns before the
	// statement ends: f(requireNotNull(x).y), val s: String = cast(x).
	returned := func(call *syntax.Call) {
		c.scope.narrows = append(c.scope.narrows, c.returnNarrows(call)...)
	}
	// f(v)!!: f returned, and not null.
	notNull := func(x syntax.Expr) bool {
		nn, ok := x.(*syntax.NotNull)
		if !ok {
			return false
		}
		call, ok := nn.X.(*syntax.Call)
		if ok {
			c.scope.narrows = append(c.scope.narrows, c.contractNarrows(call, 2)...)
		}
		return ok
	}
	switch s := s.(type) {
	case *syntax.VarStmt:
		if s.Init != nil {
			alwaysEvaluated(s.Init, cast, returned)
			notNull(s.Init)
		}
	case *syntax.Destructure:
		// The componentN() calls' contracts: returns() implies
		// (this@component1 != null) (AllowContractsOnSomeOperators), of
		// the value too, which the declaration holds.
		for i, vs := range append(slices.Clip(s.Stmts), s.Skipped...) {
			if call, ok := vs.Init.(*syntax.Call); ok && i > 0 {
				returned(call)
			}
		}
	case *syntax.Assign:
		// Not of the target, v = f(v), where it would be of v's new value.
		target, isKey := c.narrowKeyOf(s.Target)
		alwaysEvaluated(s.Value, cast, func(call *syntax.Call) {
			for _, k := range c.returnNarrows(call) {
				if !isKey || k.recv != target.recv || k.sym != target.sym {
					c.scope.narrows = append(c.scope.narrows, k)
				}
			}
		})
		if call, ok := unchecked(s.Value).(*syntax.Call); ok && s.Op == syntax.ASSIGN {
			c.condReturnsAssigned(s.Target, call)
		}
		if call := setterCall(s); call != nil {
			// The setter's contract: returns() implies (value != null).
			c.scope.narrows = append(c.scope.narrows, c.contractNarrows(call, -1)...)
		}
		if idx, ok := s.Target.(*syntax.Index); ok && s.Op == syntax.ASSIGN && idx.Call != nil && !hasSafeCall(idx.X) {
			// a[i] = v of an operator set: returns() implies
			// (this@set != null).
			c.scope.narrows = append(c.scope.narrows, c.contractNarrows(idx.Call, -1)...)
		}
	}
	es, ok := s.(*syntax.ExprStmt)
	if !ok {
		return
	}
	alwaysEvaluated(es.X, cast, returned)
	if _, ok := es.X.(*syntax.As); ok {
		return
	}
	if notNull(es.X) {
		return
	}
	if call, ok := es.X.(*syntax.Call); ok && len(call.Args) > 0 {
		c.argIfsNarrow(call)
		return
	}
	if n, ok := es.X.(*syntax.If); ok {
		c.ifJumpNarrow(n)
	}
}

// ifJumpNarrow adds the smart casts after if n of which one branch
// always jumps: those of its condition being false if it is the then
// branch, true if the else. A branch jumps if its type is Nothing, or
// its last call's, inferred after it: smartCast(null) for a <E>
// smartCast(arg: E?): E.
func (c *Checker) ifJumpNarrow(n *syntax.If) {
	thenJumps := inferredJump(n.Then.T, n.Then).K == types.Nothing
	elseJumps := n.Else != nil && inferredJump(n.Else.T, n.Else).K == types.Nothing
	whenTrue, whenFalse := c.narrowing(n.Cond)
	switch {
	case thenJumps && !elseJumps:
		c.scope.narrows = append(c.scope.narrows, whenFalse...)
	case elseJumps && !thenJumps:
		c.scope.narrows = append(c.scope.narrows, whenTrue...)
	}
}

// argIfsNarrow adds the smart casts after a call statement of the ifs
// that are its arguments, or its arguments' calls', as K2's data flow
// goes through them: id(if (s != null) "" else fail()) leaves s not
// null.
func (c *Checker) argIfsNarrow(call *syntax.Call) {
	if m, ok := call.Fun.(*syntax.Member); ok && hasSafeCall(m) {
		return
	}
	if slices.ContainsFunc(call.Args, func(a syntax.Expr) bool { l, ok := unchecked(a).(*syntax.Lambda); return ok && l.Ref == nil }) {
		return // which may assign what the condition smart casts
	}
	for _, a := range call.Args {
		switch a := unchecked(a).(type) {
		case *syntax.If:
			c.ifJumpNarrow(a)
		case *syntax.Call:
			c.argIfsNarrow(a)
		}
	}
}

// castNarrow returns the smart cast that x as T makes, after it.
func (c *Checker) castNarrow(as *syntax.As) (narrow, bool) {
	k, ok := c.narrowKeyOf(as.X)
	if !ok {
		k, ok = c.shadowKeyOf(as.X)
	}
	if !ok || as.Target.K == types.Invalid {
		return k, false
	}
	cc, tc := c.classOf(k.t.NonNull()), c.classOf(as.Target.NonNull())
	if cc != nil && tc != nil && cc != tc && cc.IsSubclassOf(tc) {
		// A cast up to a supertype, as (ages as Map<Any?, Any?>),
		// which Kotlin intersects with x's type: x keeps its type,
		// non-null if the cast's is.
		if types.MayBeNull(as.Target) {
			return k, false
		}
		k.t = k.t.NonNull()
	} else {
		t := as.Target
		if t.K == types.Class && t.A != nil && allStar(t) {
			// As after x is C<*> (see checkTarget), x has the arguments
			// that follow from its type: a Buildee<PTV> cast to a
			// DerivedBuildee<*> is a DerivedBuildee<PTV>.
			if d := c.bareType(t.C, as.Ref, k.t); c.argsInBounds(d) {
				t = d
			}
		}
		k.t = c.isNarrowed(k.t, t)
	}
	return k, true
}

// argScope returns the scope that argument i of a call, a lambda, is
// checked in: with the smart casts of the arguments before it, as
// onClosed = { onClosedSelectOnSend(element, select) } after element =
// element as E.
func (c *Checker) argScope(args []syntax.Expr, i int) *scope {
	var ns []narrow
	for _, a := range args[:i] {
		alwaysCasts(a, func(as *syntax.As) {
			if k, ok := c.castNarrow(as); ok {
				ns = append(ns, k)
			}
		})
	}
	if ns == nil {
		return c.scope
	}
	return &scope{parent: c.scope, narrows: ns, depth: c.scope.depth}
}

// alwaysCasts calls f on the casts x as T, not x as? T, that evaluating e
// always evaluates, after which x has type T, as in
// assertThat((x as T).title): those in receivers, arguments and operands,
// but not in lambdas, in branches, after a safe call or in the right
// operand of &&, || and ?:.
func alwaysCasts(e syntax.Expr, f func(*syntax.As)) {
	alwaysEvaluated(e, f, func(*syntax.Call) {})
}

// alwaysEvaluated calls cast on the casts of alwaysCasts and call on the
// calls that evaluating e always evaluates, each once what it evaluates
// has been.
func alwaysEvaluated(e syntax.Expr, cast func(*syntax.As), call func(*syntax.Call)) {
	switch e := e.(type) {
	case *syntax.As:
		alwaysEvaluated(e.X, cast, call)
		if !e.Safe {
			cast(e)
		}
	case *syntax.Call:
		if e.Invoke {
			alwaysEvaluated(e.Fun, cast, call)
		} else if m, ok := e.Fun.(*syntax.Member); ok {
			alwaysEvaluated(m.X, cast, call)
			if hasSafeCall(m) {
				return
			}
		}
		for _, a := range e.Args {
			alwaysEvaluated(a, cast, call)
		}
		call(e)
	case *syntax.Member:
		alwaysEvaluated(e.X, cast, call)
		if g := readCall(e); g != nil {
			call(g) // a getter's contract
		}
	case *syntax.Ident:
		if g := readCall(e); g != nil {
			call(g)
		}
	case *syntax.Index:
		alwaysEvaluated(e.X, cast, call)
		if !hasSafeCall(e.X) {
			for _, a := range e.Args {
				alwaysEvaluated(a, cast, call)
			}
			if e.Call != nil {
				call(e.Call) // a[i] of an operator get
			}
		}
	case *syntax.Binary:
		alwaysEvaluated(e.X, cast, call)
		if e.Op != syntax.AND && e.Op != syntax.OR && e.Op != syntax.ELVIS {
			alwaysEvaluated(e.Y, cast, call)
			if e.Call != nil {
				call(e.Call) // x in r, a..b of operator functions
			}
		}
	case *syntax.Unary:
		alwaysEvaluated(e.X, cast, call)
		if e.Call != nil {
			call(e.Call) // -x of an operator function
		}
	case *syntax.NotNull:
		alwaysEvaluated(e.X, cast, call)
	case *syntax.If:
		alwaysEvaluated(e.Cond, cast, call)
	case *syntax.When:
		// The subject, and the first condition, which always runs: x is
		// an Int after when (x) { x as Int -> ...; else -> ... }.
		if e.Subject != nil {
			alwaysEvaluated(e.Subject, cast, call)
		}
		if len(e.Branches) > 0 && len(e.Branches[0].Conds) > 0 && !e.Branches[0].Else {
			if cond := e.Branches[0].Conds[0]; cond.X != nil {
				alwaysEvaluated(cond.X, cast, call)
			}
		}
	case *syntax.StringLit:
		for _, p := range e.Parts {
			if p.X != nil {
				alwaysEvaluated(p.X, cast, call)
			}
		}
	}
}

// hasSafeCall reports whether a chain of member accesses, calls and
// indexing has a safe call, after which the rest of it may not run.
func hasSafeCall(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.Member:
		return e.Safe || hasSafeCall(e.X)
	case *syntax.Call:
		return !e.Invoke && hasSafeCall(e.Fun)
	case *syntax.Index:
		return hasSafeCall(e.X)
	}
	return false
}

func (c *Checker) stmt(s syntax.Stmt, valueUsed bool, want types.Type) types.Type {
	if c.file.Annotated != nil {
		switch s := s.(type) {
		case *syntax.ExprStmt:
			c.annotatedExpr(s.X) // also an if, when or try exprStmt checks
		case *syntax.VarStmt, *syntax.Destructure:
			c.annotatedNode(s, localVarSite)
		case *syntax.Assign, *syntax.While, *syntax.For:
			c.annotatedNode(s, exprSite)
		}
	}
	switch s := s.(type) {
	case *syntax.ExprStmt:
		if valueUsed {
			return c.value(c.standalone(s.X), want)
		}
		return c.exprStmt(s.X)
	case *syntax.VarStmt:
		c.varStmt(s)
	case *syntax.Destructure:
		for _, as := range s.Annotations {
			c.localAnnotations(as, localVarSite)
		}
		c.destructure(s)
	case *syntax.Assign:
		c.assign(s)
	case *syntax.LocalFun:
		c.localFun(s)
	case *syntax.LocalClass:
		c.localClass(s)
	case *syntax.LocalTypeAlias:
		c.localTypeAlias(s)
	case *syntax.While:
		return c.while(s)
	case *syntax.For:
		if s.OuterLabelP.Line != 0 {
			// As kotlinc's JVM backend fails on it, a module without other
			// errors (see dropBackendErrors).
			c.errorf(s.OuterLabelP, "", multipleLoopLabelsMsg)
		}
		c.localAnnotations(s.Annotations, localVarSite)
		if len(s.Names) > 0 && s.Var == "" && s.NoRange {
			// A loop without a range, for ((a, b) x) {}: as in K2, its
			// entries are of no type, without componentN calls.
			var vs []syntax.Stmt
			for i, name := range s.Names {
				if name == "_" {
					continue
				}
				p := s.P
				if i < len(s.NamesP) {
					p = s.NamesP[i]
				}
				vs = append(vs, &syntax.VarStmt{P: p, NameP: p, Name: name, Type: &syntax.TypeRef{P: p, Known: &types.InvalidType}, Init: syntax.Invalid(p)})
			}
			s.Var, s.Names = "_", nil
			s.Unnamed = true
			s.Body.Stmts = append(vs, s.Body.Stmts...)
		}
		if len(s.Names) > 0 && s.Var == "" {
			// for ((k, v) in m) is for (e in m) { val (k, v) = e }.
			c.temps++
			s.Var = fmt.Sprintf("<element%d>", c.temps)
			id := &syntax.Ident{Name: s.Var}
			id.P = s.P
			d := &syntax.Destructure{P: s.P, Names: s.Names, NamesP: s.NamesP, Types: s.Types, Annotations: s.Entries, Form: s.Form, Init: id}
			if c.loopRanges == nil {
				c.loopRanges = map[*syntax.Destructure]syntax.Pos{}
			}
			c.loopRanges[d] = s.Range.Pos()
			if c.paramDestructs == nil {
				c.paramDestructs = map[*syntax.Destructure]bool{}
			}
			c.paramDestructs[d] = true // the body may shadow the entries
			s.Body.Stmts = append([]syntax.Stmt{d}, s.Body.Stmts...)
		}
		elem := types.IntType
		// A builder's variable is fixed on demand (see fixedStub).
		if t := c.fixedStub(c.rangeExpr(s.Range)); t.K != types.Range {
			elem = c.forIterator(s, t)
			c.scope.narrows = append(c.scope.narrows, c.iteratorNarrows(s)...)
		} else {
			elem = t.RangeElem()
		}
		if s.Type != nil {
			s.Typed = true
			// for (x: T in xs) is for (e in xs) { val x: T = e } unless T
			// is the element's type.
			if t := c.resolveType(s.Type); t != elem && t.K != types.Invalid {
				c.temps++
				id := &syntax.Ident{Name: fmt.Sprintf("<element%d>", c.temps)}
				id.P = s.P
				v := &syntax.VarStmt{P: s.P, Name: s.Var, Type: s.Type, Init: id}
				s.Body.Stmts = append([]syntax.Stmt{v}, s.Body.Stmts...)
				s.Var = id.Name
			}
			s.Type = nil
		}
		vars, aliased, unkeep := c.loopVars(s.Body)
		c.push()
		c.resetEntry(vars, aliased)
		s.Sym = &types.VarSym{Name: s.Var, Type: elem, Kind: types.Local}
		c.scope.shadow(s.Sym)
		c.scope.declare(s.Sym)
		c.loops = append(c.loops, &loopCtx{node: s, label: s.Label, lambdas: len(c.lambdas)})
		c.block(s.Body, noWant, false)
		c.loops = c.loops[:len(c.loops)-1]
		c.pop()
		unkeep()
		c.reset(vars)
	case *syntax.Block:
		return c.block(s, want, valueUsed)
	}
	return types.UnitType
}

// while checks a while or a do-while loop. After it, the smart casts are
// those where it ends: where its condition is false, unless it is true,
// and at its breaks. A do-while's condition has those at the end of its
// body and at its continues.
func (c *Checker) while(s *syntax.While) types.Type {
	loop := &loopCtx{node: s, label: s.Label, lambdas: len(c.lambdas)}
	// The vars the loop assigns lose their narrowing in it and after it.
	vars, aliased, unkeep := c.loopVars(s.Cond, s.Body)
	var exits []flowState
	if s.Do {
		// The condition sees the body's declarations.
		c.push()
		c.resetEntry(vars, aliased)
		c.loops = append(c.loops, loop)
		s.Body.T = c.stmts(s.Body, noWant, false)
		if len(loop.flow.continues) > 0 {
			c.deferred++ // the body's vals may be read before they are declared
		}
		if conts := loop.flow.continues; len(conts) > 0 || loop.flow.lost {
			// The condition has the smart casts of the paths to it.
			if s.Body.T.K != types.Nothing {
				conts = append(conts, c.flowState())
			}
			body := c.scope
			c.scope = &scope{parent: body.parent, vars: body.vars, funs: body.funs, classes: body.classes, depth: body.depth}
			c.reset(vars)
			if !loop.flow.lost {
				c.scope.narrows = append(c.scope.narrows, c.joinFlows(conts)...)
			}
		}
		// A break or continue in the condition is the do-while's own.
		c.value(s.Cond, types.BoolType)
		c.wantBool(s.Cond)
		c.loops = c.loops[:len(c.loops)-1]
		if lit, ok := s.Cond.(*syntax.BoolLit); !ok || !lit.Val || !loop.hasBreak {
			// do { … } while (true) ends only at its breaks; without
			// any, what follows is dead, and sees the body's smart casts.
			_, whenFalse := c.narrowing(s.Cond)
			c.push()
			c.scope.narrows = append(c.scope.narrows, whenFalse...)
			exits = append(exits, c.flowState())
			c.pop()
		}
		c.pop()
	} else {
		pre := c.loopEntry(vars)
		c.push()
		c.resetEntry(vars, aliased)
		c.value(s.Cond, types.BoolType)
		c.wantBool(s.Cond)
		whenTrue, whenFalse := c.narrowing(s.Cond)
		c.loops = append(c.loops, loop)
		c.push()
		c.scope.narrows = append(c.scope.narrows, whenTrue...)
		end := c.watchExit(vars)
		c.block(s.Body, noWant, false)
		c.pop()
		c.loops = c.loops[:len(c.loops)-1]
		if lit, ok := s.Cond.(*syntax.BoolLit); !ok || !lit.Val {
			c.push()
			c.scope.narrows = append(c.scope.narrows, c.loopHead(vars, s.Cond, pre, end, loop)...)
			c.scope.narrows = append(c.scope.narrows, whenFalse...)
			exits = append(exits, c.flowState())
			c.pop()
		}
		c.pop()
	}
	unkeep()
	c.reset(vars)
	if !loop.flow.lost {
		c.scope.narrows = append(c.scope.narrows, c.joinFlows(append(exits, loop.flow.breaks...))...)
	}
	if lit, ok := s.Cond.(*syntax.BoolLit); ok && lit.Val && !loop.hasBreak {
		s.Infinite = true
		return types.NothingType
	}
	if s.Do && s.Body.T.K == types.Nothing && !loop.hasBreak && !loop.hasContinue {
		return types.NothingType // the body runs once, and jumps
	}
	return types.UnitType
}

// exprStmt checks an expression whose value is discarded.
func (c *Checker) exprStmt(x syntax.Expr) types.Type {
	var t types.Type
	switch x := x.(type) {
	case *syntax.If:
		t = c.ifExpr(x, noWant, false)
	case *syntax.When:
		t = c.whenExpr(x, noWant, false)
		c.lambdaBranchInters(x)
	case *syntax.Try:
		t = c.tryExpr(x, noWant, false)
	case *syntax.Unary:
		if x.Op == syntax.INC || x.Op == syntax.DEC {
			t = c.incDec(x, false)
			break
		}
		t = c.expr(x, noWant)
	default:
		t = c.expr(c.standalone(x), noWant)
	}
	if n := len(c.lrets); n > 0 && c.lrets[n-1].tail == x {
		c.lrets[n-1].tailType = t
	}
	switch x.(type) {
	case *syntax.If, *syntax.When, *syntax.Try:
		if c.recorder() != nil && t.K != types.Invalid {
			c.recorder().StmtType(x, t)
		}
	}
	if t.K == types.Range {
		c.errorf(x.Pos(), "", "ranges are only supported in 'for' loops and 'in' checks")
	}
	if t.K == types.Nothing {
		return t
	}
	return types.UnitType
}

// genericLocalRead reports, as K2 does, that nothing infers the type
// parameters of local variable x reads if it declares some, which it
// can't (LOCAL_VARIABLE_WITH_TYPE_PARAMETERS): passIt(1) of a val <T>
// passIt is CANNOT_INFER_PARAMETER_TYPE for T.
func (c *Checker) genericLocalRead(x *syntax.Ident) {
	if x.Sym == nil || x.Sym.Kind != types.Local {
		return
	}
	vs, ok := x.Sym.Decl.(*syntax.VarStmt)
	if !ok || len(vs.TypeParams) == 0 || x.P.Line < vs.NameP.Line || x.P.Line == vs.NameP.Line && x.P.Col <= vs.NameP.Col {
		// Not a read the code writes: one a delegate's checks make
		// where it is declared.
		return
	}
	for _, tp := range vs.TypeParams {
		c.errorf(x.P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", tp.Name)
	}
}

func (c *Checker) varStmt(s *syntax.VarStmt) {
	// The site of the declaration, before checking its value: a lambda's
	// block in the value moves c.site to its statements.
	site := c.site
	if s.TypeParams != nil {
		// As kotlinc's, the bounds of type parameters lowering reported
		// are checked, with the parameters in scope only there.
		saved := c.tparams
		c.tparams = append(c.declareTypeParams(s.TypeParams, nil, false), saved...)
		c.resolveBounds(s.TypeParams)
		c.localTypeParamAnnotations(s.TypeParams)
		c.tparams = saved
	}
	if s.Init != nil {
		c.jvmFunctionInit(s.Type, s.Init)
	}
	saved := c.declName
	c.declName = s.Name
	if strings.HasPrefix(s.Name, "<") {
		c.declName = "" // a destructuring declaration's value, whose classes are the function's
	}
	defer func() { c.declName = saved }()
	if s.Unnamed {
		// val _ = e, as kotlinc's FirUnnamedPropertyChecker.
		if s.Mutable {
			c.errorf(s.P, "UNNAMED_VAR_PROPERTY", "'var' properties require a name")
		}
		if s.Delegate != nil {
			c.errorf(s.ByP, "UNNAMED_DELEGATED_PROPERTY", "delegated properties require a name")
		} else if s.Init == nil {
			c.errorf(s.P, "MUST_BE_INITIALIZED", "property must be initialized")
		}
	}
	if s.Delegate != nil {
		if s.Lateinit {
			c.lateinitChecks(s.LateinitP, s.Mutable, false, true, true, types.InvalidType)
		}
		c.localDelegate(s)
		return
	}
	var t types.Type
	narrowed := types.InvalidType
	uninferred := false
	switch {
	case s.Init == nil:
		t = c.resolveType(s.Type)
	case s.Type != nil:
		t = c.resolveType(s.Type)
		c.markRecvParam(s.Init)
		prev := c.initExpr
		c.initExpr = s.Init
		v := c.value(s.Init, t)
		c.initExpr = prev
		n := len(c.errs)
		if c.componentEntry != "" {
			c.componentMismatch(v, t)
		} else {
			name := "INITIALIZER_TYPE_MISMATCH"
			if loopElement(s.Init) {
				// for (x: T in xs) of elements that aren't Ts: K2's
				// TYPE_MISMATCH.
				name = "TYPE_MISMATCH"
			}
			c.assignableExpr(v, t, s.Init, initMismatchPos(s.Init, s.EqP), name)
		}
		c.noInferInit(s.Init, n)
	default:
		nerrs := len(c.errs)
		t = types.ApproxFlexNothing(c.value(c.standalone(s.Init), noWant))
		c.pclaInitLambda(s.Init)
		uninferred = c.uninferredValue(s.Init, t, nerrs)
		if d, ok := c.smartCastFrom(s.Init, t); ok && s.Mutable {
			// As kotlinc's, var x = y, for a y smart cast, is of y's
			// declared type, and smart cast as y is.
			t, narrowed = d, t
		}
		if d, ok := c.getterRefined[s.Init]; ok {
			// As in K2 (KT-79526): val a = x.foo, of a getter whose cond
			// implies returnsNotNull() holds for a variable x, is of the
			// getter's type.
			t = d
		}
		t = inconsistentMissingArgs(t)
	}
	s.Sym = &types.VarSym{Name: s.Name, Type: t, Kind: types.Local, Mutable: s.Mutable, Decl: s, Deferred: s.Init == nil && !s.Lateinit}
	if uninferred {
		if c.uninferred == nil {
			c.uninferred = map[*types.VarSym]bool{}
		}
		c.uninferred[s.Sym] = true
	}
	if s.Lateinit {
		c.lateinitChecks(s.LateinitP, s.Mutable, s.Init != nil, false, true, t)
		s.Sym.Lateinit = true
	}
	if s.Mutable && site.b != nil && site.b.Stmts[site.i] == syntax.Stmt(s) {
		c.varSites[s.Sym] = site
	}
	if s.Type == nil && s.Delegate == nil && s.Init != nil && enumEntryName(s.Init) != "" {
		if c.entryLocals == nil {
			c.entryLocals = map[*types.VarSym]bool{}
		}
		c.entryLocals[s.Sym] = true // see csrAmbiguity
	}
	if s.Sym.Deferred {
		c.deferred++
	}
	if !s.Mutable && s.Init != nil && t.Flex() == types.BoolType {
		c.condVal(s.Sym, s.Init)
	}
	// val _ = e declares nothing: no name is in scope, and another may
	// follow.
	if !s.Unnamed {
		c.scope.shadow(s.Sym)
		if !c.inParamDestructure && c.shadowParamEntry(s.Sym) {
			// A local of the name of an entry of the lambda's
			// destructured parameter shadows it.
		} else if !c.scope.declare(s.Sym) {
			c.errorf(s.P, "REDECLARATION", "conflicting declarations: %s", s.Name)
			// And the local it conflicts with, as kotlinc.
			for _, w := range c.scope.vars {
				if prev, ok := w.Decl.(*syntax.VarStmt); ok && w.Name == s.Name && !c.hasErrorAt(prev.P, "conflicting declarations") {
					c.errorf(prev.P, "REDECLARATION", "conflicting declarations: %s", s.Name)
				}
			}
			// As in kotlinc, the name is the later local's: of a
			// destructuring's entries too, val [a, a] = p.
			for i, w := range c.scope.vars {
				if w.Name == s.Name {
					c.scope.vars[i] = s.Sym
				}
			}
		}
	}
	if narrowed.K != types.Invalid {
		c.assignedVar(s.Sym, narrowed, false)
	}
	if s.Init != nil {
		c.bindValue(s.Sym, s.Init, s.Type != nil)
	}
}

// smartCastFrom returns the declared type of x, a local variable or a
// parameter smart cast to type t.
func (c *Checker) smartCastFrom(x syntax.Expr, t types.Type) (types.Type, bool) {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Sym == nil || id.Member != nil || id.Sym.Delegate != nil || id.Sym.Kind != types.Local && id.Sym.Kind != types.Param {
		return types.InvalidType, false
	}
	d := id.Sym.Type
	if d == t || t.K == types.Invalid || !c.subtype(t, d) || c.subtype(d, t) {
		return types.InvalidType, false
	}
	return d, true
}

// bindValue records the smart casts that local v, declared or assigned
// with the value of x, shares with x, as kotlinc's: unless its type is
// given (typed), v is an alias of x, a stable value or a local var (see
// alias), and if v is a val, its not being null implies that the
// receivers of x's safe calls aren't null either, as for val t = a?.b,
// where t != null means a != null, and that the value x safe-casts is of
// the cast's type.
func (c *Checker) bindValue(v *types.VarSym, x syntax.Expr, typed bool) {
	if !typed {
		c.entryValue(v, x)
	}
	if k, ok := c.narrowKeyOf(x); ok && !typed && c.aliasable(k) {
		c.alias(v, k)
	}
	if v.Mutable || !types.MayBeNull(v.Type) {
		return
	}
	var ns []narrow
	// And of a safe cast: after val c = a as? T, c != null means a is a T.
	for _, k := range append(c.safeReceivers(x), c.safeCastNonNull(x)...) {
		if c.aliasable(k) {
			ns = append(ns, k)
		}
	}
	// And of a call whose contract's returnsNotNull() implies them: after
	// val r = s.f(), r != null means what it does.
	call, _ := x.(*syntax.Call)
	if call == nil {
		call = readCall(x)
	}
	if call != nil {
		for _, k := range c.contractNarrows(call, 2) {
			if c.aliasable(k) {
				ns = append(ns, k)
			}
		}
	}
	if m, ok := x.(*syntax.Member); ok && m.Safe {
		// Nor the stable property it reads: after val t = a?.b, t != null
		// means a.b != null, as in K2.
		if k, ok := c.memberKey(m, m.Type()); ok && types.MayBeNull(k.t) && c.aliasable(k) {
			k.t = k.t.NonNull()
			ns = append(ns, k)
		}
	}
	if len(ns) == 0 {
		return
	}
	if c.implied == nil {
		c.implied = map[*types.VarSym][]narrow{}
	}
	c.implied[v] = ns
}

// entryValue records that local v, assigned or declared without a type
// with the value of x, is the enum entry x names, if it does: as K2's
// flow has it, a when over v needn't cover the other entries, nor null,
// after x = E.B. Not of a Boolean constant, nor of a val or var whose
// type is given, var x: E = E.B.
func (c *Checker) entryValue(v *types.VarSym, x syntax.Expr) {
	var lit coverage
	lit.add(x)
	if len(lit.entries) != 1 || lit.null || lit.isTrue || lit.isFalse || len(lit.classes) > 0 || len(lit.types) > 0 {
		return
	}
	k := narrow{sym: v, t: c.scope.narrowed(v)}
	c.scope.narrows = c.excluding(c.scope.narrows, k, otherValues(x.Type(), &lit))
}

// condVal records the smart casts that v, a Boolean val of value x,
// being true or false implies: x's, of vals, and of local vars that are
// stable, as in K2, until they are assigned (see unalias).
func (c *Checker) condVal(v *types.VarSym, x syntax.Expr) {
	whenTrue, whenFalse := c.narrowing(x)
	stable := func(ns []narrow) []narrow {
		var out []narrow
		for _, k := range ns {
			if !k.sym.Mutable && (k.recv == nil || !k.recv.Mutable) || k.recv == nil && isVar(k.sym) && c.aliasable(k) {
				out = append(out, k)
			}
		}
		return out
	}
	whenTrue, whenFalse = stable(whenTrue), stable(whenFalse)
	if len(whenTrue) == 0 && len(whenFalse) == 0 {
		return
	}
	if c.conds == nil {
		c.conds = map[*types.VarSym][2][]narrow{}
	}
	c.conds[v] = [2][]narrow{whenTrue, whenFalse}
}

// safeTarget splits an assignment target that a safe call's chain ends
// in, a?.b or a?.b.f()[i][j], at its last ?.: it returns the receiver, a,
// and a function that makes the target on a value of it that isn't null,
// t.b or t.b.f()[i][j]. The parts are copies, not yet checked.
func safeTarget(x syntax.Expr) (syntax.Expr, func(syntax.Expr) syntax.Expr, bool) {
	switch x := x.(type) {
	case *syntax.Member:
		if !x.Safe || x.Paren {
			return nil, nil, false
		}
		return x.X, func(t syntax.Expr) syntax.Expr {
			n := *x
			n.X, n.Safe = t, false
			return &n
		}, true
	case *syntax.Call:
		m, ok := x.Fun.(*syntax.Member)
		if !ok || x.Invoke || !m.Safe || x.Paren {
			return nil, nil, false
		}
		return m.X, func(t syntax.Expr) syntax.Expr {
			fn := *m
			fn.X, fn.Safe = t, false
			n := *x
			n.Fun = &fn
			return &n
		}, true
	case *syntax.Index:
		recv, build, ok := safeTarget(x.X)
		if !ok || x.Paren {
			return nil, nil, false
		}
		return recv, func(t syntax.Expr) syntax.Expr {
			n := *x
			n.X = build(t)
			return &n
		}, true
	}
	return nil, nil, false
}

// safeIf checks the receiver of a safe target, a?.b or a?.b[i], into a
// temporary, val t = a, and returns it with if (t != null) and the
// target on t, t.b or t.b[i]. A variable known to be null is seen with
// its declared type, as a safe call's receiver (see declaredIfNull).
func (c *Checker) safeIf(p syntax.Pos, recv syntax.Expr, build func(syntax.Expr) syntax.Expr) (*syntax.VarStmt, *syntax.If, syntax.Expr) {
	tmp := c.temp(p, "receiver", recv, c.declaredIfNull(recv, c.value(recv, noWant)))
	target := build(tempRef(tmp, recv.Pos()))
	null := &syntax.NullLit{}
	null.P = recv.Pos()
	cond := &syntax.Binary{Op: syntax.NE, X: tempRef(tmp, recv.Pos()), Y: null}
	cond.P = recv.Pos()
	if c.safeConds == nil {
		c.safeConds = map[*syntax.Binary]bool{}
	}
	c.safeConds[cond] = true
	ifs := &syntax.If{Cond: cond}
	ifs.P = p
	return tmp, ifs, target
}

// safeAssign checks a?.b = v, or a?.b op= v, which assigns only if a
// isn't null: val t = a; if (t != null) t.b = v. So does a?.b[i] = v.
func (c *Checker) safeAssign(s *syntax.Assign, recv syntax.Expr, build func(syntax.Expr) syntax.Expr) {
	c.push()
	defer c.pop()
	tmp, ifs, target := c.safeIf(s.P, recv, build)
	set := &syntax.Assign{P: s.P, Op: s.Op, Target: target, Value: s.Value}
	ifs.Then = &syntax.Block{P: s.P, Stmts: []syntax.Stmt{set}}
	es := &syntax.ExprStmt{X: ifs}
	c.stmt(es, false, noWant)
	s.Stmts = []syntax.Stmt{tmp, es}
}

// safeIncDec checks a?.b++, a?.b--, ++a?.b or --a?.b, and a?.b[i]++,
// which change b only if a isn't null: val t = a; if (t != null) t.b++.
// As a value it is null when a is: if (t != null) t.b++ else null.
func (c *Checker) safeIncDec(u *syntax.Unary, recv syntax.Expr, build func(syntax.Expr) syntax.Expr, value bool) types.Type {
	c.push()
	defer c.pop()
	tmp, ifs, target := c.safeIf(u.P, recv, build)
	inner := &syntax.Unary{Op: u.Op, X: target, Prefix: u.Prefix}
	inner.P = u.P
	ifs.Then = &syntax.Block{P: u.P, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: inner}}}
	if !value {
		es := &syntax.ExprStmt{X: ifs}
		c.stmt(es, false, noWant)
		u.Stmts = []syntax.Stmt{tmp, es}
		return types.UnitType
	}
	null := &syntax.NullLit{}
	null.P = u.P
	ifs.Else = &syntax.Block{P: u.P, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: null}}}
	t := c.value(ifs, noWant)
	u.Stmts = []syntax.Stmt{tmp, &syntax.ExprStmt{X: checked(ifs, t)}}
	return t
}

// destructure checks val (a, b) = e, as val t = e; val a =
// t.component1(); val b = t.component2(). The forms of Kotlin 2.5 (see
// syntax.DestructForm) are checked so too, but for the name-based one,
// (val a, var b = p) = e, which is val t = e; val a = t.a; var b = t.p.
func (c *Checker) destructure(s *syntax.Destructure) {
	c.destructuringForm(s)
	c.destructForm(s.Names, s.Form)
	nameBased := s.Form.NameBased()
	checkedInit := false
	if s.Stmts == nil {
		c.temps++
		tmp := fmt.Sprintf("<destructured%d>", c.temps)
		init := s.Init
		if s.NoInit && nameBased {
			// K2 reads the properties of the missing value's error
			// type, which reports them unresolved.
			init = syntax.Invalid(s.P)
			init.(*syntax.As).Ref.Known = &errorNotNull
		}
		s.Stmts = []*syntax.VarStmt{{P: s.P, Name: tmp, Init: init}}
		if !nameBased && !s.Form.Positional() && !s.NoInit && c.u.features.On(langfeat.FullValueClasses) {
			// The short form in parentheses of a full value class reads
			// its properties: the value's type decides.
			c.varStmt(s.Stmts[0])
			checkedInit = true
			if v := s.Stmts[0].Sym; v != nil && c.ofFullValue(v.Type) {
				c.fullValueShortForm(s)
				nameBased = true
			}
		}
		for i, name := range s.Names {
			var e syntax.DestructEntry
			if s.Form != nil && i < len(s.Form.Entries) {
				e = s.Form.Entries[i]
			}
			var t *syntax.TypeRef
			if i < len(s.Types) {
				t = s.Types[i]
			}
			unnamed := s.Form.Unnamed(s.Names, i)
			if unnamed && (!nameBased || e.Prop == "") {
				// Nothing to declare: in the name-based form, (val _ =
				// p) reads p, but (val _) is an error (destructForm).
				if !nameBased {
					s.Skipped = append(s.Skipped, c.componentStmt(s, tmp, i, t))
				}
				continue
			}
			vs := &syntax.VarStmt{P: s.P, Name: name, Mutable: s.Mutable, Type: t, Unnamed: unnamed}
			if s.Form != nil {
				vs.P = e.P
				if s.Form.Full {
					vs.Mutable = e.Var
				}
			}
			id := &syntax.Ident{Name: tmp}
			id.P = s.P
			if nameBased {
				// t.p, at p, as kotlinc reports what is wrong with the
				// read there: at the type of an entry that doesn't
				// rename a property and is of the wrong type.
				prop, at := e.Prop, e.PropP
				if prop == "" {
					prop, at = name, e.P
					if t != nil {
						id.P = t.P
					}
				} else {
					id.P = at
				}
				m := &syntax.Member{X: id, Name: prop}
				m.P = at
				vs.Init = m
			} else {
				vs.Init = c.componentStmt(s, tmp, i, t).Init
			}
			s.Stmts = append(s.Stmts, vs)
		}
	}
	for i, vs := range s.Stmts {
		if i == 0 && checkedInit {
			continue
		}
		if m, ok := vs.Init.(*syntax.Member); ok && i > 0 && nameBased {
			c.nameBasedRead = m
		}
		var component string
		call, _ := vs.Init.(*syntax.Call)
		if call != nil {
			if m, ok := call.Fun.(*syntax.Member); ok {
				component = m.Name
			}
		}
		if call != nil && vs.Type != nil {
			c.componentEntry, c.componentAt = component, c.componentPos(s, vs)
		}
		n := len(c.errs)
		if call != nil && i > 0 {
			c.stubComponent(s, vs, call, component)
		}
		param := i > 0 && c.paramDestructs[s]
		c.inParamDestructure = param
		c.varStmt(vs)
		c.inParamDestructure = false
		if param && vs.Sym != nil {
			if c.paramEntries == nil {
				c.paramEntries = map[*types.VarSym]bool{}
			}
			c.paramEntries[vs.Sym] = true
		}
		c.nameBasedRead, c.componentEntry = nil, ""
		if call != nil && i > 0 {
			c.componentMissing(s, vs, component, n)
		}
		if call != nil && i > 0 && call.Sym == nil {
			c.componentNoOperator(s, component, n)
		}
		if call == nil || i == 0 || call.Sym == nil {
			continue
		}
		c.componentOperator(s, vs, call, component)
	}
	for _, vs := range s.Skipped {
		call := vs.Init.(*syntax.Call)
		component := call.Fun.(*syntax.Member).Name
		n := len(c.errs)
		if c.stubComponent(s, vs, call, component) {
			continue
		}
		if vs.Type != nil {
			t := c.resolveType(vs.Type)
			c.componentEntry, c.componentAt = component, c.componentPos(s, vs)
			c.componentMismatch(c.value(call, t), t)
			c.componentEntry = ""
		} else {
			c.value(call, noWant)
		}
		c.componentMissing(s, vs, component, n)
		if call.Sym != nil {
			c.componentOperator(s, vs, call, component)
		}
	}
}

// stubComponent reports, as COMPONENT_FUNCTION_MISSING, the call of
// componentN that initializes entry vs of s if the value destructured is
// of a builder's variable that nothing fixed yet, which K2 doesn't fix
// for it (see unfixedStub), or of an error type, as K2 resolves no
// componentN on one: val [a, b] = unresolved, at the initializer, and a
// lambda's destructured parameter whose type isn't inferred, { [a, b] ->
// }, at the parameter. It makes the entry's value an error. An error type
// whose members are reported (reportedError) reports the call itself
// (componentMissing).
func (c *Checker) stubComponent(s *syntax.Destructure, vs *syntax.VarStmt, call *syntax.Call, component string) bool {
	if len(s.Stmts) == 0 || s.Stmts[0].Sym == nil {
		return false
	}
	t := s.Stmts[0].Sym.Type
	pos := c.componentPos(s, vs)
	switch {
	case c.unfixedStub(t):
	case t.K == types.Invalid && !reportedError(t):
		if c.paramDestructs[s] {
			pos = s.P
		}
		// As iterator() on an error type (errorRangeIterator), every
		// operator extension componentN in scope takes it: the standard
		// library's are ambiguous. Without an initializer, val (a, b),
		// K2 reports only that.
		switch n := c.errorRecvOperators(component); {
		case s.NoInit:
			vs.Init = checked(call, types.InvalidType)
			return true
		case n == 0:
		case n == 1:
			vs.Init = checked(call, types.InvalidType)
			return true
		default:
			c.errorf(pos, "COMPONENT_FUNCTION_AMBIGUITY", "operator call '%s()' is ambiguous for destructuring", component)
			vs.Init = checked(call, types.InvalidType)
			return true
		}
	default:
		return false
	}
	c.errorf(pos, "COMPONENT_FUNCTION_MISSING", "destructuring requires operator function '%s()'", component)
	vs.Init = checked(call, types.InvalidType)
	return true
}

// componentStmt returns entry i of destructuring declaration s, of type t,
// as val _ = tmp.componentN().
func (c *Checker) componentStmt(s *syntax.Destructure, tmp string, i int, t *syntax.TypeRef) *syntax.VarStmt {
	id := &syntax.Ident{Name: tmp}
	id.P = s.P
	m := &syntax.Member{X: id, Name: fmt.Sprintf("component%d", i+1)}
	m.P = s.P
	call := &syntax.Call{Fun: m}
	call.P = s.P
	if c.componentCalls == nil {
		c.componentCalls = map[*syntax.Call]bool{}
	}
	c.componentCalls[call] = true
	vs := &syntax.VarStmt{P: s.P, Name: "_", Type: t, Init: call}
	if s.Form != nil && i < len(s.Form.Entries) {
		vs.P = s.Form.Entries[i].P
	}
	return vs
}

// conventionCall reports whether x is the call of an operator function
// that a convention makes, x[i] or a destructuring declaration's
// componentN(), but that isn't marked Operator: each reports a function
// without the modifier itself (index, componentOperator). As for an
// operator call, such a member gives way to an operator extension.
func (c *Checker) conventionCall(x *syntax.Call) bool {
	return c.indexCalls[x] || c.componentCalls[x]
}

// componentOperator reports a componentN() call of entry vs of s that
// isn't an operator function's.
func (c *Checker) componentOperator(s *syntax.Destructure, vs *syntax.VarStmt, call *syntax.Call, component string) {
	if call.Sym.Name != component {
		// t.componentN() invokes the value of a property componentN,
		// which isn't an operator.
		c.errorf(vs.P, "NOT_FUNCTION_AS_OPERATOR", "property '%s' cannot be used as operator", component)
	} else if !call.Sym.Operator {
		c.errorf(s.P, "OPERATOR_MODIFIER_REQUIRED", "'operator' modifier is required on '%s'", call.Sym.Name)
	}
}

// componentNoOperator reports, as K2 does, the one member componentN of
// the value s destructures that its call, whose errors start at the
// n-th, can't call for want of arguments, if it isn't an operator
// either: fun component1(i: Int) is OPERATOR_MODIFIER_REQUIRED as well
// as NO_VALUE_FOR_PARAMETER.
func (c *Checker) componentNoOperator(s *syntax.Destructure, component string, n int) {
	if len(s.Stmts) == 0 || s.Stmts[0].Sym == nil || !slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "NO_VALUE_FOR_PARAMETER" }) {
		return
	}
	cls := c.classOf(s.Stmts[0].Sym.Type.NonNull())
	if cls == nil {
		return
	}
	if fs := c.javaMethods(cls, component); len(fs) == 1 && !fs[0].Operator {
		c.errorf(s.P, "OPERATOR_MODIFIER_REQUIRED", "'operator' modifier is required on '%s'", component)
	}
}

// destructForm reports what is wrong with the form of Kotlin 2.5 that a
// destructuring declaration of names is written in, f, as kotlinc does:
// an entry of the name-based form that is _ and renames no property.
func (c *Checker) destructForm(names []string, f *syntax.DestructForm) {
	if !f.NameBased() {
		return
	}
	for i, e := range f.Entries {
		if i < len(names) && f.Unnamed(names, i) && e.Prop == "" {
			c.errorf(e.P, "NAME_BASED_DESTRUCTURING_UNDERSCORE_WITHOUT_RENAMING", "underscore in name-based destructuring without renaming is forbidden")
		}
	}
}

// assignsDeferred reports whether a val declared without a value can be
// assigned here, the first time: a local anywhere, a property of the
// class in its constructor's code. Definite assignment checks that it is
// assigned only once.
func (c *Checker) assignsDeferred(v *types.VarSym) bool {
	switch {
	case !v.Deferred:
		return false
	case v.Kind == types.Local:
		return true
	case v.Kind == types.Global:
		// In the initializers of the file's properties, which run in the
		// file's class's static initializer.
		return c.state.fileInit && slices.ContainsFunc(c.file.Decls, func(d syntax.Decl) bool { return d == v.Decl })
	}
	return v.Kind == types.Prop && c.state.init && v.Owner == c.state.cls
}

// valReassigned reports the assignment of val x.Prop, which can't be
// assigned here. In the init blocks and property initializers of an
// object expression or a local class declared in the constructor's code
// of the val's class, which kotlinc treats as a lambda that runs there,
// it reports it as the assignment of a captured member: one that must be
// inlined, of an object, which runs once, or one that may be repeated, of
// a local class.
func (c *Checker) valReassigned(x *syntax.Member) {
	v := x.Prop
	if _, ok := x.X.(*syntax.This); ok && v.Kind == types.Prop && v.Deferred && c.init && c.cls != nil {
		if ctx := c.anon[c.cls]; ctx != nil && ctx.initOf != nil && ctx.initOf == v.Owner {
			if c.cls.Anonymous {
				c.errorf(x.P, "NON_INLINE_MEMBER_VAL_INITIALIZATION", "initialization of captured member values must be inlined")
			} else {
				c.errorf(x.P, "CAPTURED_MEMBER_VAL_INITIALIZATION", "initialization of captured member values is prohibited because of possible reassignments")
			}
			return
		}
	}
	c.errorf(x.P, "VAL_REASSIGNMENT", "val cannot be reassigned")
}

// castThisAssign checks the assignment of a val of the class, in its
// constructor's code, to target, of p, while this is smart cast to a
// subclass that sees p with another type: this as Derived in Base<T>,
// for a Derived : Base<String>. As kotlinc, the target is then the
// intersection override of p and Derived's p, typed String & T, which is
// a val that can't be reassigned and doesn't initialize p.
func (c *Checker) castThisAssign(target syntax.Expr, p *types.VarSym) (types.Type, bool) {
	if p.Mutable || !c.assignsDeferred(p) || p.Kind != types.Prop {
		return types.InvalidType, false
	}
	t, ok := c.castThisProp(p)
	if !ok {
		return types.InvalidType, false
	}
	if c.castThisAssigns == nil {
		c.castThisAssigns = map[syntax.Expr]bool{}
	}
	c.castThisAssigns[target] = true
	c.errorf(target.Pos(), "VAL_REASSIGNMENT", "val cannot be reassigned")
	return t, true
}

// castThisProp returns the type of property p of the class through this
// smart cast to an intersection whose components see it with different
// types, the intersection of those, and whether it is one.
func (c *Checker) castThisProp(p *types.VarSym) (types.Type, bool) {
	t, ok := c.narrowedThis()
	if !ok || p.Owner == nil || !t.IsIntersection() {
		return types.InvalidType, false
	}
	var ts []types.Type
	for _, o := range t.Param().Bounds {
		if o = o.NonNull(); o.K != types.Class || !c.isSubclass(o, p.Owner) {
			continue
		}
		u := c.memberSubst(o, p.Owner).Apply(p.Type)
		if u.K == types.Invalid {
			return types.InvalidType, false
		}
		if !slices.ContainsFunc(ts, func(v types.Type) bool { return c.sameType(u, v) }) {
			ts = append(ts, u)
		}
	}
	if len(ts) < 2 {
		return types.InvalidType, false
	}
	r := c.intersect(ts)
	return r, r.K != types.Invalid
}

// ownPropType is the declared type of sym, a variable a simple name
// assigns: of a property of this class's supertypes, as this class sees
// it, v of a B<String>'s var v: T? a String?.
func (c *Checker) ownPropType(sym *types.VarSym) types.Type {
	if sym.Kind != types.Prop || sym.Owner == nil || c.cls == nil || sym.Owner == c.cls {
		return sym.Type
	}
	return c.memberSubst(c.cls.This(), sym.Owner).Apply(sym.Type)
}

// lvalue resolves an assignment target and returns its declared type.
func (c *Checker) lvalue(x syntax.Expr) (types.Type, bool) {
	switch x := x.(type) {
	case *syntax.Ident:
		sym, _, _, ok := c.lookupVar(x.Name)
		if !ok {
			if c.lookupTypeParam(x.Name) != nil {
				c.errorf(x.P, "TYPE_PARAMETER_IS_NOT_AN_EXPRESSION", "type parameter '%s' cannot be used as an expression", x.Name)
				c.errorf(x.P, "VARIABLE_EXPECTED", "variable expected")
				return types.InvalidType, false
			}
			switch cls := c.findClass(x.Name); {
			case c.packageName(x.Name):
				c.errorf(x.P, "EXPRESSION_EXPECTED_PACKAGE_FOUND", "expression expected, but a package name found")
				c.errorf(x.P, "VARIABLE_EXPECTED", "variable expected")
				return c.qualifierTarget(nil), false
			case cls != nil && (objectOf(cls) != nil || c.plainAssign):
				// An object, AAA++, or a class assigned: neither is a
				// variable. A class's operator, C += v, is unresolved.
				obj := objectOf(cls)
				if obj == nil {
					c.errorf(x.P, "NO_COMPANION_OBJECT", "class '%s' cannot be used as a value", x.Name)
				}
				c.errorf(x.P, "VARIABLE_EXPECTED", "variable expected")
				return c.qualifierTarget(obj), false
			case c.builtinCompanion(x.Name) != nil || c.aliasCompanion(x) != nil:
				// Char = v: Char is Char.Companion, an object.
				obj := c.builtinCompanion(x.Name)
				if obj == nil {
					obj = c.aliasCompanion(x)
				}
				c.errorf(x.P, "VARIABLE_EXPECTED", "variable expected")
				return c.qualifierTarget(obj), false
			default:
				c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
			}
			return types.InvalidType, false
		}
		if p := propParam(sym); p != nil {
			// var x in the primary constructor: x = v assigns the property.
			c.captureThis()
			sym = p
		}
		c.checkTopVar(sym, x.P)
		if sym.Kind == types.Prop && sym.Owner != nil && c.cls != nil && isJavaClass(sym.Owner) && c.memberProp(c.cls, x.Name) == sym {
			c.shadowedField(c.cls, sym, x.P) // a = v of this's a
		}
		x.Sym = sym
		x.T = sym.Type
		if t, ok := c.castThisAssign(x, sym); ok {
			return t, false
		}
		if !sym.Mutable && !c.assignsDeferred(sym) {
			if sym.Kind == types.BackingField {
				// field of a val, in its getter.
				c.errorf(x.P, "VAL_REASSIGNMENT_VIA_BACKING_FIELD_ERROR", "reassignment of read-only property via backing field")
			} else {
				c.errorf(x.P, "VAL_REASSIGNMENT", "val cannot be reassigned")
			}
			return sym.Type, false
		}
		if c.propVisible(sym) && !c.setterVisible(sym) {
			c.invisibleSetter(x.P, sym)
			return sym.Type, false
		}
		c.companionProtectedSetter(sym, x.P)
		return c.ownPropType(sym), true
	case *syntax.Index:
		// Compound assignment of an element: a[i] += x, a[i]++.
		t := c.index(x, "get", x.Args, noWant)
		if f := x.Call.Sym; f != nil && f.Builtin != types.ArrayGet {
			c.unsupported(x.P, "compound indexed assignment", "compound assignment of an indexed element is not supported")
			return types.InvalidType, false
		}
		return t, t.K != types.Invalid
	case *syntax.Member:
		n := len(c.errs)
		if x.Safe && (x.Paren || syntax.InParens(x)) {
			// (a?.b) = v, (a?.b)++: a parenthesized safe call is a
			// value, not a variable, as kotlinc says.
			c.expr(x, noWant)
			c.errorf(x.P, "VARIABLE_EXPECTED", "variable expected")
			return types.InvalidType, false
		}
		if x.Safe {
			// assign and incDec rewrite a?.b = v and a?.b++ first.
			c.unsupported(x.P, "safe-call assignment", "safe-call assignment is not supported")
			return types.InvalidType, false
		}
		c.varTarget = x // see propBound
		c.assignTarget = x
		t := c.member(x)
		c.assignTarget = nil
		if ft, ok := c.funTarget(x, t, n); ok {
			return ft, false
		}
		x.T = t
		c.dslTarget(x)
		if x.Getter != nil && x.Setter == nil {
			x.Setter = x.Getter.ExtSetter // a var extension property's
		}
		switch {
		case x.Field != nil && x.Field.Constant == nil && x.Field.Mutable:
			// Through a projected receiver, the type that can be
			// written differs from the one read, as a property's.
			if rt := x.X.Type(); x.Field.Owner != nil && rt.K == types.Class && rt.A != nil {
				return c.memberSubst(rt.NonNull(), x.Field.Owner).ApplyIn(x.Field.Type), true
			}
			return t, true
		case x.Field != nil:
			c.errorf(x.P, "VAL_REASSIGNMENT", "val cannot be reassigned")
			return t, false
		case x.Getter != nil && x.Setter == nil:
			if owner, what := c.hiddenSetter(x); owner != nil {
				c.errorf(x.P, "INVISIBLE_SETTER", invisibleSetterMsg+"'%s': the setter is %s in '%s'", x.Name, what, owner.DisplayName())
			} else if !missingAccessor(x.Getter) {
				c.errorf(x.P, "VAL_REASSIGNMENT", "val cannot be reassigned")
			}
			return t, false
		case x.Getter != nil && !c.javaSetterVisible(x.Setter, x.X):
			c.errorf(x.P, "INVISIBLE_SETTER", invisibleSetterMsg+"'%s': the setter is %s", x.Name, visibilityOf(memberVisibility(x.Setter), x.Setter.Owner))
			return t, false
		case x.Getter != nil && !x.Setter.Ext && x.Setter.Owner != nil && x.X.Type().K == types.Class && kotlinGetter(x.Getter):
			// A Kotlin override of a Java getter gives the property its
			// type, which the value must fit too: as in K2, a String
			// one with Java's setSomething(Object) takes no 1.
			return t, true
		case x.Getter != nil && !x.Setter.Ext && x.Setter.Owner != nil && x.X.Type().K == types.Class && x.Getter.Owner != x.Setter.Owner && !sameJavaType(x.Setter, x.Getter):
			// So a Java override of the getter with a narrower type:
			// JavaClass2's String getSomething() over JavaClass1's
			// Object one, whose setSomething(Object) takes no 1 then.
			return t, true
		case x.Getter != nil && !x.Setter.Ext && x.Setter.Owner != nil && x.X.Type().K == types.Class:
			// A Java setter's parameter: a List, where the getter
			// gives a MutableList.
			// Through a projected receiver, Nothing where its argument
			// is projected out, as a property's, and as K2 calls the
			// setter, its captured type where a star or an in projection
			// replaces an invariant argument: a Container<in String>'s
			// setWrapper(Wrapper<E>) takes no Wrapper<Any>.
			// A T! that is Unit takes null, as Unit? does, unless the
			// getter's @NotNull T, which gives the property its type,
			// doesn't.
			decl := x.Setter.Params[0].Type
			t := c.memberSubst(x.X.Type().NonNull(), x.Setter.Owner).ApplyParam(decl)
			if x.Getter.Ret.N {
				t = c.unitResult(decl, t)
			}
			return t, true
		case x.Getter != nil:
			if c.extSetterProjectedOut(x) {
				return types.NothingType, true
			}
			return t.Flex(), true
		}
		if x.Prop == nil {
			if t.K != types.Invalid && x.Builtin != 0 && namesObject(x) == nil {
				// A built-in val, s.length = 2: as K2, a val reassigned.
				c.errorf(x.P, "VAL_REASSIGNMENT", "val cannot be reassigned")
				return t, false
			}
			if t.K != types.Invalid {
				c.errorf(x.P, "VARIABLE_EXPECTED", "variable expected")
				return c.qualifierTarget(namesObject(x)), false
			}
			if len(c.errs) == n+1 && c.errs[n].Pos == x.P && c.errs[n].Name == "UNRESOLVED_REFERENCE" {
				if cls := c.classRef(x.X); cls != nil && cls.HiddenStaticFields[x.Name] {
					// J.field = v, of a static field deprecated with
					// level HIDDEN: K2 finds the field, which it doesn't
					// take as a variable either
					// (j+k/deprecations/javaWithHiddenDeprecation.kt).
					c.errorf(x.P, "VARIABLE_EXPECTED", "variable expected")
					return types.InvalidType, false
				}
			}
			if len(c.errs) == n+1 && c.errs[n].Pos == x.P && (c.errs[n].Name == "NO_COMPANION_OBJECT" || c.errs[n].Name == "EXPRESSION_EXPECTED_PACKAGE_FOUND") {
				// p.C = v, a class without a companion or a package.
				c.errorf(x.P, "VARIABLE_EXPECTED", "variable expected")
				return c.qualifierTarget(nil), false
			}
			return types.InvalidType, false
		}
		if th, ok := x.X.(*syntax.This); ok && th.Recv == nil && th.Label == "" {
			if t, ok := c.castThisAssign(x, x.Prop); ok {
				return t, false
			}
		}
		if !x.Prop.Mutable && !(ownThis(x.X) && c.assignsDeferred(x.Prop)) {
			c.valReassigned(x)
			return t, false
		}
		if c.propVisible(x.Prop) && !c.setterVisible(x.Prop) ||
			!protectedMember(x.Prop) && x.Prop.Kind == types.Prop && setterVis(x.Prop) == syntax.Protected && !c.protectedSetterVia(x.Prop, x.X) {
			c.invisibleSetter(x.P, x.Prop)
			return t, false
		}
		if x.Prop.Owner != nil && namesObject(x.X) == x.Prop.Owner {
			c.companionProtectedSetter(x.Prop, x.P)
		}
		// Through a projected receiver, the type that can be written
		// differs from the one read: Nothing for Box<out T>.
		if rt := x.X.Type(); rt.K == types.Class && rt.A != nil {
			t = c.unitResult(x.Prop.Type, c.memberSubst(rt.NonNull(), x.Prop.Owner).ApplyIn(x.Prop.Type))
		}
		return t, true
	}
	c.errorf(x.Pos(), "VARIABLE_EXPECTED", "variable expected")
	return types.InvalidType, false
}

// funTarget follows K2 where x, a plain assignment's target read as t
// with the errors from n on, names a function of its receiver and no
// property: K2 resolves it as the call x.f() it reads as, with that call's
// errors (an unsafe call, a parameter given no value), reports the
// function call expected and a variable expected, and checks the value
// against the call's type. ok is false for any other target.
func (c *Checker) funTarget(x *syntax.Member, t types.Type, n int) (types.Type, bool) {
	if !c.plainAssign || t.K != types.Invalid || x.Prop != nil || x.Getter != nil || x.Field != nil || len(c.errs) != n+1 {
		return types.InvalidType, false
	}
	if e := c.errs[n]; e.Pos != x.P || e.Name != "UNRESOLVED_REFERENCE" && e.Name != "UNSAFE_CALL" {
		return types.InvalidType, false
	}
	rt := x.X.Type()
	if rt.K == types.Invalid || c.classRef(x.X) != nil || !c.hasNamedFun(rt.NonNull(), x.Name) {
		return types.InvalidType, false
	}
	c.errs = c.errs[:n]
	ft := c.callWithoutArgs(x)
	c.errorf(x.P, "VARIABLE_EXPECTED", "variable expected")
	return ft, true
}

// qualifierTarget is the type K2 checks the value of a plain assignment
// to a qualifier against, which isn't a variable: obj's, for an object,
// or Unit, a package's or a class's without a companion, so that null
// doesn't fit either. Invalid, for any other target.
func (c *Checker) qualifierTarget(obj *types.ClassSym) types.Type {
	switch {
	case !c.plainAssign:
		return types.InvalidType
	case obj != nil:
		return obj.This()
	}
	return types.UnitType
}

// kotlinGetter reports whether g, the getter of a synthetic property, is
// a Kotlin function of the program.
func kotlinGetter(g *types.FunSym) bool {
	_, ok := g.Decl.(*syntax.FunDecl)
	return ok && g.Owner != nil && !isJavaClass(g.Owner)
}

// extSetterProjectedOut reports whether generic extension property x's
// value is of a type parameter that its receiver projects out, which
// only Nothing is of: list.p = v for var <T> MutableList<T>.p: T, of a
// MutableList<out Any> list.
func (c *Checker) extSetterProjectedOut(x *syntax.Member) bool {
	g := x.Getter
	if len(g.TypeParams) == 0 || g.Ret.K != types.TypeParam || g.Recv.K != types.Class || g.Recv.A == nil {
		return false
	}
	rt, ok := c.asSuper(x.X.Type().NonNull(), g.Recv.C)
	if !ok || rt.A == nil || rt.A.Len() != g.Recv.A.Len() {
		return false
	}
	for i, a := range g.Recv.A.List {
		if a.V == types.Inv && a.T.K == types.TypeParam && a.T.Param() == g.Ret.Param() {
			if v := rt.A.List[i].V; v == types.Out || v == types.Star {
				return true
			}
		}
	}
	return false
}

// setterProjectedOut names the mismatch after the first n errors of an
// assignment to x, an extension property whose setter its receiver's
// projection makes take Nothing, as K2 does: SETTER_PROJECTED_OUT, at
// the property, y.proxyT = 5 of a Y<out Number> and var <T> Y<T>.proxyT.
func (c *Checker) setterProjectedOut(x *syntax.Member, n int) {
	if x.Getter == nil || x.X == nil || x.X.Type().K == types.Invalid || !c.extSetterProjectedOut(x) {
		return
	}
	for _, e := range c.errs[n:] {
		if e.Name == "ASSIGNMENT_TYPE_MISMATCH" {
			e.Name, e.Pos = "SETTER_PROJECTED_OUT", x.P
			e.Msg = fmt.Sprintf("setter for '%s' is removed by type projection", x.Name)
		}
	}
}

// starWrite reports value type vt that property target can't be set to
// through a star projected receiver: an invariant argument of the
// property's type that is the star's capture is one only Nothing fits,
// t.v = t for var v: Tr<T> of a Tr<*> t. So for a Java field, and a Java
// setter's parameter.
func (c *Checker) starWrite(target syntax.Expr, vt types.Type) {
	x, ok := target.(*syntax.Member)
	if !ok || x.X == nil || vt.K == types.Null {
		return
	}
	var declared types.Type
	var owner *types.ClassSym
	switch {
	case x.Prop != nil:
		declared, owner = x.Prop.Type, x.Prop.Owner
	case x.Field != nil:
		declared, owner = x.Field.Type, x.Field.Owner
	case x.Getter != nil && x.Setter != nil && !x.Setter.Ext && len(x.Setter.Params) == 1:
		declared, owner = x.Setter.Params[0].Type, x.Setter.Owner
	default:
		return
	}
	rt := x.X.Type().NonNull()
	pt := declared.NonNull()
	if rt.K != types.Class || rt.A == nil || pt.K != types.Class || pt.A == nil || owner == nil {
		return
	}
	if pt.C.External {
		pt.C.Ensure()
	}
	sub := c.memberSubst(rt, owner)
	wt := sub.ApplyIn(declared).NonNull()
	if wt.K != types.Class || wt.C != pt.C || wt.A == nil || wt.A.Len() != pt.A.Len() {
		return
	}
	var args []types.Arg
	for i, a := range pt.A.List {
		w := wt.A.List[i]
		// A Java type's E!, but not T?.
		if a.V == types.Inv && a.T.K == types.TypeParam && (!a.T.N || a.T.P) && i < len(pt.C.TypeParams) && pt.C.TypeParams[i].Var == types.Inv {
			if r, ok := sub[a.T.Param()]; ok && r.V == types.Star {
				w = types.Arg{V: types.Out, T: types.NothingType}
			}
		}
		args = append(args, w)
	}
	want := types.GenericType(wt.C, args)
	projected := declared.Has(func(t types.Type) bool {
		if t.K != types.TypeParam {
			return false
		}
		r, ok := sub[t.Param()]
		return ok && r.V != types.Inv
	})
	if (declared.P || javaFieldTarget(target) != nil) && !projected {
		// T[] takes arrays of T's subtypes; but E[][] of a J<*> only
		// Nothing, as K2 approximates the capture.
		want = javaArray(want)
	}
	// An uninferred type argument, Inv<???>, isn't Nothing either.
	if !c.subtype(vt.NonNull(), want) || vt.Has(func(t types.Type) bool { return t.K == types.Invalid }) {
		c.errorf(x.P, "ASSIGNMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", vt, want)
	}
}

// forIterator checks a loop over a collection, or anything else with an
// iterator() method, and returns the element type.
func (c *Checker) forIterator(s *syntax.For, t types.Type) types.Type {
	if t.K == types.Invalid {
		// A range that is an unresolved name, or a call of one, has no
		// iterator() either, as kotlinc reports: for (j in collection).
		var name syntax.Expr = s.Range
		if call, ok := name.(*syntax.Call); ok && !call.Literal {
			name = call.Fun
		}
		if id, ok := name.(*syntax.Ident); ok && c.hasErrorAt(id.P, "unresolved reference: "+id.Name) ||
			c.clUnresolvedAt(s.Range) || s.NoRange {
			c.errorRangeIterator(s)
		}
		return t
	}
	if t.IsUnion() {
		// As kotlinc, a loop over a union is one over a nullable
		// value of its primary type.
		prim, _ := types.UnionParts(t)
		t = prim.Nullable()
	}
	if iter, _ := c.operatorMember(t.NonNull(), "iterator"); iter == nil {
		if _, vt, ok := c.scope.lookup("iterator"); ok && vt.IsExtFunc() && vt.A.Len() == 2 && c.subtype(t, vt.A.Get(0).T) {
			// A local iterator of a function type with a receiver, as
			// T.() -> Iterator<*>, comes before the extensions: it is
			// invoked, but isn't an operator.
			c.errorf(s.Range.Pos(), "NOT_FUNCTION_AS_OPERATOR", "object 'iterator' cannot be used as operator")
			return types.InvalidType
		}
	}
	if types.MayBeNull(t) && !t.P {
		if c.opExtension(t, "iterator") {
			// An extension of a nullable receiver: T?.iterator().
			return c.forCalls(s)
		}
		c.errorf(s.Range.Pos(), "ITERATOR_ON_NULLABLE", "not nullable value required to call an 'iterator()' method on for-loop range")
		return types.InvalidType
	}
	if t.NonNull().IsArray() {
		return types.ArrayElem(t.NonNull()) // an indexed loop
	}
	if t.NonNull() == types.StringType {
		return types.CharType // an indexed loop over its chars
	}
	iter, it := c.operatorMember(t.NonNull(), "iterator")
	if iter == nil && c.propOperator(t.NonNull(), "iterator") {
		// A property iterator of a function type comes before the
		// extensions: it is invoked, but isn't an operator.
		c.errorf(s.Range.Pos(), "NOT_FUNCTION_AS_OPERATOR", "property 'iterator' cannot be used as operator")
		return types.InvalidType
	}
	if iter == nil && c.isMap(t) {
		// A map is iterated through its entries: Map.iterator() is an
		// inline-only extension.
		m := &syntax.Member{X: s.Range, Name: "entries"}
		m.P = s.Range.Pos()
		if et := c.expr(m, noWant); et.K != types.Invalid {
			s.Range = m
			iter, it = c.operatorMember(et.NonNull(), "iterator")
		}
	}
	if iter == nil && c.isIterator(t) {
		// An iterator is its own: Iterator<T>.iterator() is an
		// inline-only extension that returns it. Iter stays nil.
		it = t.NonNull()
	} else if iter == nil {
		return c.forCalls(s)
	}
	if types.MayBeNull(it) && !it.P {
		return c.forCalls(s) // only extensions may take it
	}
	it = it.Flex()
	hasNext, ht := c.operatorMember(it, "hasNext")
	next, elem := c.operatorMember(it, "next")
	if hasNext == nil || next == nil || ht.Flex() != types.BoolType {
		return c.forCalls(s)
	}
	s.Iter, s.HasNext, s.Next, s.IterT = iter, hasNext, next, it
	if cls := c.classOf(it); cls != nil && elem.P && primitiveIterators[cls.Name] && elem.NonNull().IsPrimitive() {
		// IntIterator's next(), a bridge of Iterator<Int>'s, returns an
		// Int: as kotlinc's nextInt(), the element is no platform type.
		elem = elem.Flex()
	}
	c.noteOperator(t.NonNull(), "iterator", iter)
	c.noteOperator(it, "hasNext", hasNext)
	c.noteOperator(it, "next", next)
	for _, f := range []*types.FunSym{iter, hasNext, next} {
		if f != nil {
			c.suspendCall(s.Range.Pos(), f)
		}
	}
	return elem
}

// errorRangeIterator reports the iterator() of loop s over a range of an
// error type: an unresolved name, or a range that is missing, for (i) {}.
// As in K2, every operator extension iterator() in scope takes the error
// type, so that the first level of scope that has one is the call's: with
// the standard library's six, ITERATOR_AMBIGUITY, without any,
// ITERATOR_MISSING (forInStringWithIndexNameBasedDestructuringFullForm.kt,
// Unresolved.kt). A missing range's is reported at the loop.
func (c *Checker) errorRangeIterator(s *syntax.For) {
	p := syntax.StartPos(s.Range)
	if s.NoRange {
		p = s.P
	}
	switch c.errorRecvOperators("iterator") {
	case 0:
		c.errorf(p, "ITERATOR_MISSING", "for-loop range must have an 'iterator()' method")
	case 1:
	default:
		c.errorf(p, "ITERATOR_AMBIGUITY", "method 'iterator()' is ambiguous for this expression")
	}
}

// errorRecvOperators returns the number of operator extension functions
// named name that a receiver of an error type may call: those of the
// first level of scope that has one.
func (c *Checker) errorRecvOperators(name string) int {
	c.errorRecv = true
	defer func() { c.errorRecv = false }()
	n := 0
	for _, cl := range c.extCallees(name, types.InvalidType) {
		if cl.f.Operator {
			n++
		}
	}
	return n
}

// primitiveIterators are the standard library's iterators of primitive
// values.
var primitiveIterators = map[string]bool{
	"kotlin/collections/IntIterator": true, "kotlin/collections/LongIterator": true,
	"kotlin/collections/CharIterator": true, "kotlin/collections/ByteIterator": true,
	"kotlin/collections/ShortIterator": true, "kotlin/collections/FloatIterator": true,
	"kotlin/collections/DoubleIterator": true, "kotlin/collections/BooleanIterator": true,
}

// forCalls checks a loop over a range whose iterator(), or whose
// iterator's hasNext() or next(), operatorMember doesn't find, as calls
// resolved as any other: a member extension of an implicit receiver, a
// generic extension, as <T> FList<T>.iterator(), or one of a nullable
// receiver, as <T : Any> T?.iterator(), and also among several
// extensions, whose ambiguity the calls report. It returns the element
// type.
func (c *Checker) forCalls(s *syntax.For) types.Type {
	p, t := s.Range.Pos(), s.Range.Type()
	none := &syntax.Call{}
	if !c.hasFun(t, "iterator", none) {
		c.errorf(p, "ITERATOR_MISSING", "for-loop range must have an 'iterator()' method")
		return types.InvalidType
	}
	n := len(c.errs)
	iter, it := c.opCall(p, checked(s.Range, t), "iterator", nil, noWant)
	c.loopAmbiguity(n, p, "ITERATOR_AMBIGUITY", "ITERATOR_AMBIGUITY")
	if it.K == types.Invalid {
		return it
	}
	if slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "CANNOT_INFER_PARAMETER_TYPE" }) {
		// As K2, an iterator() whose type arguments aren't inferred
		// isn't the loop's: it has none.
		c.errorf(p, "ITERATOR_MISSING", "for-loop range must have an 'iterator()' method")
		return types.InvalidType
	}
	iv := c.temp(p, "iterator", iter, it)
	if !c.hasFun(it, "hasNext", none) || !c.hasFun(it, "next", none) {
		// As K2, each of the two that the iterator lacks: missing, or,
		// where a member of its non-null type or an extension of the
		// name doesn't take it, none applicable.
		for _, f := range [...]struct{ name, missing, none string }{
			{"hasNext", "HAS_NEXT_MISSING", "HAS_NEXT_FUNCTION_NONE_APPLICABLE"},
			{"next", "NEXT_MISSING", "NEXT_NONE_APPLICABLE"},
		} {
			switch {
			case c.hasFun(it, f.name, none):
			case types.MayBeNull(it) && c.hasFun(it.NonNull(), f.name, none) || len(c.wrongRecvFuns(f.name)) > 0:
				c.errorf(p, f.none, "none of the '%s()' functions of the for-loop range's iterator is applicable", f.name)
			default:
				c.errorf(p, f.missing, "the iterator of the for-loop range has no '%s()' method", f.name)
			}
		}
		return types.InvalidType
	}
	n = len(c.errs)
	hasNext, ht := c.opCall(p, tempRef(iv, p), "hasNext", nil, noWant)
	c.loopAmbiguity(n, p, "HAS_NEXT_FUNCTION_AMBIGUITY", "HAS_NEXT_FUNCTION_NONE_APPLICABLE")
	n = len(c.errs)
	next, elem := c.opCall(p, tempRef(iv, p), "next", nil, noWant)
	c.loopAmbiguity(n, p, "NEXT_AMBIGUITY", "NEXT_NONE_APPLICABLE")
	if ht.K == types.Invalid || elem.K == types.Invalid {
		return types.InvalidType
	}
	if ht.Flex() != types.BoolType {
		c.errorf(p, "HAS_NEXT_FUNCTION_TYPE_MISMATCH", "the iterator of the for-loop range has no 'hasNext()' or 'next()' method")
		return types.InvalidType
	}
	s.IterVar, s.HasNextX, s.NextX = iv, hasNext, next
	return elem
}

// loopElement reports whether x is the element a for loop's variable of
// another type than the element's is initialized with (see stmt).
func loopElement(x syntax.Expr) bool {
	id, ok := x.(*syntax.Ident)
	return ok && strings.HasPrefix(id.Name, "<element")
}

// loopAmbiguity renames the ambiguities reported since the checker had n
// errors, of a for loop's iterator(), hasNext() or next() call at p, as
// K2 names them: name, and none for its candidates none of which is
// applicable, the ambiguity's name for iterator().
func (c *Checker) loopAmbiguity(n int, p syntax.Pos, name, none string) {
	for _, e := range c.errs[n:] {
		switch {
		case e.Name == "OVERLOAD_RESOLUTION_AMBIGUITY":
			e.Name = name
		case e.Name == "NONE_APPLICABLE" && e.Pos == p:
			e.Name = none
		}
	}
}

// isIterator reports whether t is a Kotlin Iterator, with the standard
// library: a Java Iterator too, as a Stream's iterator().
func (c *Checker) isIterator(t types.Type) bool {
	if !c.u.ext.kotlin {
		return false
	}
	it := c.u.ext.kclass("kotlin/collections/Iterator")
	if it == nil {
		return false
	}
	_, ok := c.asSuper(t.NonNull(), it)
	return ok
}

// isMap reports whether t is a Kotlin Map, with the standard library.
func (c *Checker) isMap(t types.Type) bool {
	if !c.u.ext.kotlin || t.NonNull().K != types.Class {
		return false
	}
	m := c.u.ext.kclass("kotlin/collections/Map")
	if m == nil {
		return false
	}
	_, ok := c.asSuper(t.NonNull(), m)
	return ok
}

// operatorMember finds an operator method without parameters, such as
// iterator(), of a receiver of type rt, or a top-level extension, and
// returns its result type.
func (c *Checker) operatorMember(rt types.Type, name string) (*types.FunSym, types.Type) {
	if cls := c.classOf(rt); cls != nil {
		cls.Ensure()
		for _, f := range c.javaMethods(cls, name) {
			if len(f.Params) == 0 && len(f.TypeParams) == 0 && !f.Unsupported && f.Operator {
				ensureFun(f)
				return f, c.memberSubst(rt, f.Owner).Apply(f.Ret)
			}
		}
	}
	// A top-level extension, not generic: operator fun R.iterator(), if
	// it's the only one; among several, the call finds the most specific
	// or reports the ambiguity.
	var found *types.FunSym
	for _, cl := range c.extCallees(name, rt) {
		f := cl.f
		if f.Owner == nil && len(f.Params) == 0 && len(f.TypeParams) == 0 && !f.Unsupported && f.Operator && f.Inline == nil {
			if found != nil {
				return nil, types.InvalidType
			}
			found = f
		}
	}
	if found != nil {
		ensureFun(found)
		return found, found.Ret
	}
	return nil, types.InvalidType
}

// thisJavaTarget rewrites an assignment's target x, a name, to this.x if
// it names a Java property of the class the code is in, inherited from a
// Java class, isDaemon = true in a Thread's subclass, or an extension
// property of the class.
func (c *Checker) thisJavaTarget(x syntax.Expr) syntax.Expr {
	id, ok := x.(*syntax.Ident)
	if !ok || c.cls == nil {
		return x
	}
	if _, _, _, found := c.lookupVar(id.Name); found {
		return x
	}
	// The class's this, which a lambda's receiver doesn't hide: z = v
	// in 123.run { } of a class Some, with a val Some.z, is this@Some.z,
	// and so VAL_REASSIGNMENT in K2 (reassignOfNonMemberProperty_lateInitialization.kt).
	this := &syntax.This{Class: true}
	this.P = id.P
	m := &syntax.Member{X: this, Name: id.Name}
	m.P = id.P
	probe := *m
	if _, found := c.javaProperty(&probe, c.cls.This()); found && (probe.Setter != nil || probe.Getter != nil && !probe.Getter.Ext) {
		// A property of a supertype on the class path, its setter
		// visible or not: x = v is this.x = v, whose errors K2 reports
		// (INVISIBLE_SETTER, VAL_REASSIGNMENT).
		return m
	}
	t := c.cls.This()
	if n, ok := c.narrowedThis(); ok {
		t = n
	}
	if _, found := c.extProp(&syntax.Member{Name: id.Name}, t); found {
		return m
	}
	return x
}

// staticTarget rewrites an assignment's target x, a name that is no
// variable or property of this, to C.x if it names a companion block's
// property of a class the code is in, or a companion extension property
// in scope, which come before a companion object's.
func (c *Checker) staticTarget(x syntax.Expr) syntax.Expr {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Member != nil {
		return x
	}
	if _, _, _, found := c.lookupVar(id.Name); found {
		return x
	}
	n, nw := len(c.errs), len(c.warns)
	probe := *id
	_, ok = c.blockProp(&probe)
	if !ok {
		_, ok = c.companionExtProp(&probe)
	}
	c.errs, c.warns = c.errs[:n], c.warns[:nw]
	if ok && probe.Member != nil {
		return probe.Member
	}
	return x
}

// objectTarget rewrites an assignment's target x, a name that is no
// variable or property of this, to Obj.x if it names a property of an
// object in scope, such as a companion's.
func (c *Checker) objectTarget(x syntax.Expr) syntax.Expr {
	id, ok := x.(*syntax.Ident)
	if !ok || !c.objectHasProp(id.Name) {
		return x
	}
	if _, _, _, found := c.lookupVar(id.Name); found {
		return x
	}
	if _, ok := c.objectMember(id); ok {
		return id.Member
	}
	return x
}

func (c *Checker) assign(s *syntax.Assign) {
	if m, ok := s.Target.(*syntax.Member); ok && s.Op == syntax.ASSIGN {
		defer c.setterProjectedOut(m, len(c.errs))
	}
	if recv, build, ok := safeTarget(s.Target); ok {
		c.safeAssign(s, recv, build)
		return
	}
	if ix, ok := s.Target.(*syntax.Index); ok && s.Op == syntax.ASSIGN {
		args := append(ix.Args[:len(ix.Args):len(ix.Args)], s.Value)
		c.index(ix, "set", args, noWant)
		return
	}
	if s.Op != syntax.ASSIGN && c.u.features.On(langfeat.ForbidParenthesizedLhsInAssignments) {
		if _, _, wrapped := c.wrappedTarget(s); wrapped {
			// Where Kotlin forbids wrapped targets, (x) += v, l@ x += v
			// and @A x += v assign nothing: they are only
			// x.plusAssign(v), as in K2, and (a[i]) += v is
			// a.get(i).plusAssign(v).
			c.assignOpCall(s, s.Target)
			return
		}
	}
	if ix, ok := s.Target.(*syntax.Index); ok && ix.Paren && safeChain(ix.X) {
		// (a?.b[i]) += v: the parenthesized element of a safe call's
		// chain isn't a variable, so this is only a?.b?.get(i)
		// .plusAssign(v), on a value that may be null.
		c.assignOpCall(s, ix)
		return
	}
	if ix, ok := s.Target.(*syntax.Index); ok {
		// An element of a list or a map: x.set(i, x.get(i) op v).
		op := arithOf(s.Op)
		value := func(read syntax.Expr) syntax.Expr {
			b := &syntax.Binary{Op: op, X: read, Y: s.Value}
			b.P = s.P
			return b
		}
		if stmts, _, ok := c.indexCompound(s.P, ix, opNames[s.Op], s.Value, value); ok {
			s.Stmts = stmts
			return
		}
	}
	c.noteWrittenTarget(s, s.Target)
	illegal := c.file.IllegalSelectors[s.Target]
	c.rewrite(&s.Target, c.objectTarget(c.staticTarget(c.thisJavaTarget(c.importTarget(c.recvTarget(s.Target))))))
	n := len(c.errs)
	var tt types.Type
	var mutable, notVar bool
	switch t := s.Target.(type) {
	case *syntax.Member:
		if c.namesObject(s.Target) && s.Op != syntax.ASSIGN {
			tt = c.expr(s.Target, noWant) // p.Obj += v: p.Obj.plusAssign(v)
			break
		}
		if t.Paren && s.Op != syntax.ASSIGN {
			// (a?.b) += v: the parentheses end the chain, so this is
			// plusAssign on the value, which may be null.
			tt = c.expr(s.Target, noWant)
			break
		}
		c.plainAssign = s.Op == syntax.ASSIGN
		tt, mutable = c.lvalue(s.Target)
		c.plainAssign = false
		if s.Op != syntax.ASSIGN {
			var done bool
			if tt, done = c.projectedAssignOp(s, t, tt); done {
				return
			}
		}
	case *syntax.Ident, *syntax.Index:
		if c.namesObject(s.Target) && s.Op != syntax.ASSIGN {
			tt = c.expr(s.Target, noWant) // Obj += v: Obj.plusAssign(v)
			break
		}
		c.plainAssign = s.Op == syntax.ASSIGN
		tt, mutable = c.lvalue(s.Target)
		c.plainAssign = false
	default:
		if s.Op == syntax.ASSIGN {
			tt, mutable = c.lvalue(s.Target) // reports it
			if tt.K == types.Invalid && len(c.errs) == n+1 && c.errs[n].Name == "VARIABLE_EXPECTED" {
				// As K2, which resolves the target all the same, the
				// value is checked against its type: run { print() } = 1
				// assigns an Int to a Unit.
				tt = c.expr(s.Target, noWant)
				if r := missingSelectorRecv(s.Target); r != nil && r.Type().K != 0 {
					tt = r.Type() // A.else = 42: A's
				}
			}
			break
		}
		// x += v on a value that isn't a variable calls x.plusAssign(v):
		// ktor's this += bytes in an extension of its Digest.
		tt = c.expr(s.Target, noWant)
		notVar = true
	}
	if illegal && s.Op == syntax.ASSIGN && !slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "VARIABLE_EXPECTED" }) {
		// a.(b) = v: as K2, the illegal selector, b in parentheses,
		// stands for the access a.(b), which isn't a variable.
		c.errorf(syntax.StartPos(s.Target), "VARIABLE_EXPECTED", "variable expected")
		mutable = false
	}
	if c.assignCall(s, tt, n) {
		return
	}
	if mutable && c.contextWrite(s) {
		return
	}
	// stubTarget is the target's type with a builder's variable, which tt
	// is what the constraints so far fix to.
	stubTarget := types.InvalidType
	if s.Op != syntax.ASSIGN {
		// y += 1 for a var y = get(0) in buildList { add(1) }: y is the
		// element's type (see fixedStub).
		if ft := c.fixedStub(tt); ft != tt {
			// What x op= v is, x.opAssign(v) or x = x op v, is decided
			// here from x's type, which the tree doesn't have yet:
			// from what it has once the variable is written.
			stubTarget = tt
			if tt.P && !ft.P && ft.IsPrimitive() {
				// A platform type of a primitive: Int!, not Int.
				ft.N, ft.P = true, true
			}
			tt = ft
		}
		// x op= v on a val of an error type, where an operator extension
		// opAssign is in scope (the standard library's plusAssign and
		// minusAssign): kotlinc resolves it to x.opAssign(v), which takes
		// the error type, not to an assignment.
		if !mutable && tt.K == types.Invalid && len(c.errs) == n+1 && c.errs[n].Msg == "val cannot be reassigned" && c.errorAssignOp(s) {
			c.errs = c.errs[:n]
		}
	}
	var v *types.VarSym // a local var, whose smart casts the assignment changes
	if id, ok := s.Target.(*syntax.Ident); ok && id.Sym != nil && isVar(id.Sym) {
		v = id.Sym
	}
	if s.Op == syntax.ASSIGN {
		n := len(c.errs)
		want := tt
		if tt.P || javaFieldTarget(s.Target) != nil {
			// A Java array, Array<(out) T>!, takes arrays of T's
			// subtypes, as a Java field of type T[] does.
			want = javaArray(tt)
		}
		vt := c.checkedValue(s.Value, "ASSIGNMENT_TYPE_MISMATCH", func() types.Type { return c.value(s.Value, want) })
		c.assignableExpr(vt, want, s.Value, mismatchPos(s.Value), "ASSIGNMENT_TYPE_MISMATCH")
		uninferred := len(c.errs) > n && !slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name != "CANNOT_INFER_PARAMETER_TYPE" })
		if id, ok := s.Value.(*syntax.Ident); (len(c.errs) == n || uninferred) && !(ok && strings.HasPrefix(id.Name, "$p")) {
			// Not a property reference's set, which is mutable still,
			// as kotlinc's: Klass<*>::mutableProperty. A value whose
			// type arguments aren't inferred is a mismatch too, as K2's:
			// x.foo = invOf() of a Base<*> x (assignToStarProjectedType.kt).
			c.starWrite(s.Target, vt)
		}
		if v != nil {
			if exactValue(s.Value) {
				// As K2, x = a ?: b infers the elvis's type from x's, as
				// a call whose result is @Exact: x is smart cast only to
				// not null, if b can't be. kc keeps the smart cast to a
				// platform type, as Java constants are where K2 knows
				// them not null.
				_, elvis := unchecked(s.Value).(*syntax.Binary)
				switch {
				case elvis && vt.P:
				case elvis && vt.K != types.Invalid && !types.MayBeNull(vt):
					vt = v.Type.NonNull()
				default:
					vt = v.Type
				}
			}
			if len(c.errs) == n {
				vt = c.refAssignedType(s.Value, vt)
			} else {
				vt = c.mismatchAssignedType(v, vt)
			}
			c.assignedVar(v, vt, true)
			c.assignedNested(v, vt)
			c.assignChecked(s, vt)
			if slices.Contains(c.scope.vars, v) {
				c.bindValue(v, s.Value, false)
			} else if c.branchAlias(v) {
				// In a branch, as K2's flow: the alias holds to the
				// branch's end, and after it if every branch that
				// goes on makes it (see merge).
				c.bindValue(v, s.Value, false)
			}
		} else {
			c.assignedVal(s.Target, vt)
		}
		return
	}
	rt := c.targetCast(s.Target, tt)
	if rt == stubTarget {
		rt = tt // no smart cast
	}
	if v != nil && c.unstableCompound(s, v, tt) {
		return
	}
	if mutable && builtinOperand(rt) && !classBound(rt) &&
		(rt != tt || s.Op == syntax.PLUS_EQ && types.MayBeNull(rt) && !rt.P && rt.NonNull() == types.StringType ||
			builtinNullable(rt) && !c.assignExt(tt, s) && c.extOp(rt, opNames[arithOf(s.Op)], s.Value) ||
			s.Op == syntax.PLUS_EQ && v != nil && c.knownNull(s.Target)) {
		// x op= v on an x that a smart cast narrows, an Int? known to be
		// an Int, on a String?, whose + is String?.plus, or on an Int?
		// with an operator extension Int?.plus: x = x op v, which reads x
		// with its smart-cast type and narrows it to the result's. So is
		// x += v on a local var known to be null, whose + is null's
		// String?.plus, as in K2: a String, which x: Int? doesn't take.
		op := arithOf(s.Op)
		s.Stmts, _ = c.reassign(s.P, s.Target, tt, func(read syntax.Expr) syntax.Expr {
			b := &syntax.Binary{Op: op, X: read, Y: s.Value}
			b.P = s.P
			return b
		})
		if v != nil {
			c.assignChecked(s, c.scope.narrowed(v))
		}
		if kt, ok := c.loopKept[v]; v != nil && ok && len(c.errs) == n {
			// A loop around kept v smart cast to kt for its whole body.
			if t := c.scope.narrowed(v); t != kt {
				c.errorf(s.P, "UNRESOLVED_REFERENCE", "smart cast to '%s' is impossible, because '%s' is a local variable that the loop changes to %s", kt, v.Name, t)
			}
		}
		return
	}
	// x op= v on a local var x that a smart cast narrows reads x with it:
	// x.plusAssign(v) for a MutableList? known not to be null.
	var recv syntax.Expr
	if v != nil && rt != tt {
		id := &syntax.Ident{Name: v.Name}
		id.P = s.Target.Pos()
		recv = checked(id, c.expr(id, noWant))
		rt = recv.Type()
	}
	if v != nil {
		c.assignedNested(v, v.Type)
		c.assignChecked(s, v.Type)
	}
	if !builtinOperand(tt) || classBound(tt) || c.assignExt(tt, s) {
		// x += v may call x.plusAssign(v), also on a val or a var whose
		// setter the code can't see, and on a built-in type with an
		// extension plusAssign, as Any.plusAssign for an Int.
		var dropped *syntax.Error
		if !mutable && len(c.errs) == n+1 && (c.errs[n].Msg == "val cannot be reassigned" || strings.HasPrefix(c.errs[n].Msg, invisibleSetterMsg)) {
			dropped, c.errs = c.errs[n], c.errs[:n]
		}
		want := tt // what x = x.plus(v) assigns to: a local's declared type
		if v != nil {
			want = v.Type
		}
		if !c.compoundOp(s, tt, want, mutable, recv, rt, dropped) && v != nil {
			c.reset([]*types.VarSym{v})
		}
		return
	}
	if v != nil {
		defer c.reset([]*types.VarSym{v})
	}
	if c.opProperty(s.Target, tt, opNames[s.Op], s.Value) {
		// An extension property plusAssign of a function type isn't an
		// operator, though x.plusAssign(v) invokes it.
		if mutable {
			c.errorf(s.P, "ASSIGN_OPERATOR_AMBIGUITY", "assignment operators ambiguity: '%s' and '%s' both apply", opNames[s.Op], opNames[arithOf(s.Op)])
		} else {
			c.errorf(s.P, "NOT_FUNCTION_AS_OPERATOR", "property '%s' cannot be used as operator", opNames[s.Op])
		}
		return
	}
	if notVar {
		c.errorf(s.Target.Pos(), "VARIABLE_EXPECTED", "variable expected")
		return
	}
	s.OpType = tt
	vt := c.value(s.Value, noWant).Flex()
	s.Value, vt = builtinBound(s.Value, vt) // counter += i for an i: T, T : Int
	if tt.K == types.Invalid || vt.K == types.Invalid {
		return
	}
	if s.Op == syntax.PLUS_EQ && tt.Flex() == types.StringType {
		s.OpType = types.StringType
		return
	}
	// x op= v is x = x op v, whose result must have x's type.
	op, rt, ok := arith(arithOf(s.Op), tt.Flex(), vt)
	switch {
	case !ok && never(vt) && !never(tt.Flex()):
		// x += todo(): the assignment is dead code. Not for a target of
		// type Nothing, an out-projected property's setter, whose
		// assignment is an error.
	case !ok:
		c.errorf(s.P, "NONE_APPLICABLE", "operator '%s' cannot be applied to %s and %s", s.Op, tt, vt)
	case rt != tt.Flex():
		c.errorf(s.Value.Pos(), "ASSIGNMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", rt, tt)
	default:
		s.OpType = op
	}
}

// mismatchAssignedType returns the type local var v is smart cast to
// after an assignment of a value of type vt that doesn't fit it, which
// was reported: as K2, the intersection of v's type and vt, where kc
// infers one (see narrowedIntersection), so that x = "a" of an x: Int?
// is followed by x.length and x.inc() without errors. Else vt.
func (c *Checker) mismatchAssignedType(v *types.VarSym, vt types.Type) types.Type {
	switch vt.K {
	case types.Invalid, types.Null, types.Nothing:
		return vt
	}
	if c.subtype(vt, v.Type) {
		return vt
	}
	if i, ok := c.narrowedIntersection(v.Type, vt); ok {
		return i
	}
	return vt
}

// refAssignedType returns the type a local var of function type vt is
// smart cast to when assigned x, a callable reference or an if or when
// whose branches all are: as K2 types a reference by its callable, not
// by the expected type, vt with the result the callable returns, String
// for ::f of a () -> CharSequence that f(): String takes. A lambda takes
// the var's type, as kc's references do: vt for anything else.
func (c *Checker) refAssignedType(x syntax.Expr, vt types.Type) types.Type {
	if !vt.IsFunc() || vt.N {
		return vt
	}
	r, ok := c.refResult(x)
	n := vt.A.Len() - 1
	old := vt.A.Get(n).T
	if !ok || r.K == types.Invalid || r == old || !c.subtype(r, old) {
		return vt
	}
	args := slices.Clone(vt.A.List)
	args[n].T = r
	t := types.GenericType(vt.C, args)
	t.E, t.X = vt.E, vt.X
	return t
}

// refResult returns the type the callable of reference x returns, or of
// each branch of an if or a when of references, joined, and whether x is
// one.
func (c *Checker) refResult(x syntax.Expr) (types.Type, bool) {
	var blocks []*syntax.Block
	switch x := unchecked(x).(type) {
	case *syntax.Lambda:
		if x.Ref == nil || x.KProp != nil && !x.T.IsFunc() || x.Body == nil {
			return types.InvalidType, false
		}
		return x.Body.T, true
	case *syntax.If:
		if x.Else == nil {
			return types.InvalidType, false
		}
		blocks = []*syntax.Block{x.Then, x.Else}
	case *syntax.When:
		for _, b := range x.Branches {
			blocks = append(blocks, b.Body)
		}
	default:
		return types.InvalidType, false
	}
	if len(blocks) == 0 {
		return types.InvalidType, false
	}
	var r types.Type
	for i, b := range blocks {
		if b == nil || len(b.Stmts) != 1 {
			return types.InvalidType, false
		}
		e, ok := b.Stmts[0].(*syntax.ExprStmt)
		if !ok {
			return types.InvalidType, false
		}
		t, ok := c.refResult(e.X)
		if !ok {
			return types.InvalidType, false
		}
		if i == 0 {
			r = t
		} else if r, ok = c.join(r, t); !ok {
			return types.InvalidType, false
		}
	}
	return r, true
}

// namesObject reports whether x is a name that isn't a variable but an
// object's, or a class's with a companion object.
func (c *Checker) namesObject(x syntax.Expr) bool {
	if m, ok := x.(*syntax.Member); ok && !m.Paren {
		// p1.p2.Obj, an object named by its package.
		q := c.qualifiedName(m.X)
		if q == "" || !c.packageName(q) || c.lookupClass(q) != nil {
			return false
		}
		cls := c.lookupClass(q + "." + m.Name)
		return cls != nil && objectOf(cls) != nil
	}
	id, ok := x.(*syntax.Ident)
	if !ok {
		return false
	}
	if _, _, _, found := c.lookupVar(id.Name); found {
		return false
	}
	if cls := c.lookupClass(id.Name); cls != nil {
		return objectOf(cls) != nil
	}
	// Int, Int.Companion, or S of typealias S = String.
	return c.builtinCompanion(id.Name) != nil || c.aliasCompanion(id) != nil
}

// arithOf returns the arithmetic operator of a compound assignment.
// assignExt reports whether a target of a built-in type tt has an
// operator extension that x op= v may call, as Any.plusAssign for an Int.
func (c *Checker) assignExt(tt types.Type, s *syntax.Assign) bool {
	return c.extOp(tt, opNames[s.Op], s.Value)
}

// errorAssignOp reports whether an operator extension named as s's
// opAssign is in scope, which a receiver of an error type fits as
// Nothing does: any receiver.
func (c *Checker) errorAssignOp(s *syntax.Assign) bool {
	probe := &syntax.Call{Args: []syntax.Expr{s.Value}}
	for _, cl := range c.extCalleesFor(opNames[s.Op], types.NothingType, probe) {
		if cl.f.Operator && len(cl.f.Params) == 1 {
			return true
		}
	}
	return false
}

// extOp reports whether a value of a built-in type tt has an operator
// extension named name that may take the argument v.
func (c *Checker) extOp(tt types.Type, name string, v syntax.Expr) bool {
	t := tt.Flex()
	if t.K == types.Invalid || t.K == types.Nothing || t.IsParam() {
		return false
	}
	probe := &syntax.Call{Args: []syntax.Expr{v}}
	for _, cl := range c.extCalleesFor(name, t, probe) {
		if cl.f.Operator && c.recvTakes(t, cl.f.Recv) && c.mayTake(cl.f, probe) {
			return true
		}
	}
	return false
}

func arithOf(k syntax.Kind) syntax.Kind {
	switch k {
	case syntax.PLUS_EQ:
		return syntax.PLUS
	case syntax.MINUS_EQ:
		return syntax.MINUS
	case syntax.STAR_EQ:
		return syntax.STAR
	case syntax.SLASH_EQ:
		return syntax.SLASH
	}
	return syntax.PERCENT
}

// incDec checks x++, x--, ++x or --x. It returns the type of x if it is
// a number or a Char, whose value x++ can be, and Unit otherwise, unless
// it is a value: then x = x.inc() and x.set(i, x.get(i).inc()) end with
// the value, an ExprStmt. As kotlinc does, x++ keeps the old value in a
// temporary, <unary>, read before the store, and ++x reads x again
// after it.
func (c *Checker) incDec(u *syntax.Unary, value bool) types.Type {
	u.T = types.UnitType
	if value && !u.Prefix {
		// The value of x++ is x's old value, the error for a cycle if
		// x's initializer reads x so.
		defer c.recursiveRead(u.X, len(c.errs))
	}
	if syntax.IsInvalid(u.X) {
		// ++ with no operand, a syntax error: K2 reports nothing else.
		return types.InvalidType
	}
	if recv, build, ok := safeTarget(u.X); ok {
		return c.safeIncDec(u, recv, build, value)
	}
	var old *syntax.VarStmt
	keep := func(inc func(syntax.Expr) syntax.Expr) func(syntax.Expr) syntax.Expr {
		if !value || u.Prefix {
			return inc
		}
		return func(read syntax.Expr) syntax.Expr {
			old = c.temp(u.P, "unary", read, read.Type())
			r := tempRef(old, u.P)
			return inc(checked(r, c.value(r, noWant)))
		}
	}
	result := func(stmts []syntax.Stmt, reread func() syntax.Expr) types.Type {
		u.Stmts = stmts
		if !value {
			return types.UnitType
		}
		var x syntax.Expr
		switch n := len(stmts); {
		case old != nil:
			u.Stmts = append(stmts[:n-1:n-1], old, stmts[n-1])
			x = tempRef(old, u.P)
		case u.Prefix:
			x = reread()
		default:
			return types.InvalidType // the element is invalid
		}
		t := c.value(x, noWant)
		u.Stmts = append(u.Stmts, &syntax.ExprStmt{X: checked(x, t)})
		return t
	}
	if ix, ok := u.X.(*syntax.Index); ok {
		xt := c.value(ix.X, noWant)
		ix.X = checked(ix.X, xt)
		if c.stub(xt.Flex()) != nil {
			// As in K2, which doesn't fix a builder's variable for the
			// element that x[i]++ reads and writes: its get and its set
			// aren't found.
			c.errorf(ix.P, "UNRESOLVED_REFERENCE", "unresolved reference: get")
			c.errorf(ix.P, "UNRESOLVED_REFERENCE", "unresolved reference: set")
			return types.InvalidType
		}
		// An element of a list or a map: x.set(i, x.get(i).inc()).
		inc := func(read syntax.Expr) syntax.Expr {
			// An operator extension of a nullable element comes first,
			// as for x++: Int?.inc().
			rt := read.Type()
			if builtinIncDec(rt) && !(nullableOperand(rt) && c.opExtension(rt, opNames[u.Op])) {
				one := &syntax.IntLit{Val: 1}
				one.P = u.P
				b := &syntax.Binary{Op: arithOf(map[syntax.Kind]syntax.Kind{syntax.INC: syntax.PLUS_EQ, syntax.DEC: syntax.MINUS_EQ}[u.Op]), X: read, Y: one}
				b.P = u.P
				conv := map[types.Type]string{types.ByteType: "toByte", types.ShortType: "toShort"}[read.Type().Flex().NonNull()]
				if conv == "" {
					return b
				}
				// Byte.inc() is a Byte: (x + 1).toByte().
				m := &syntax.Member{X: b, Name: conv}
				m.P = u.P
				call := &syntax.Call{Fun: m}
				call.P = u.P
				return call
			}
			m := &syntax.Member{X: read, Name: opNames[u.Op]}
			m.P = u.P
			call := &syntax.Call{Fun: m, Operator: true}
			call.P = u.P
			return call
		}
		c.incDecIndex++
		stmts, reread, ok := c.indexCompound(u.P, ix, "", nil, keep(inc))
		if ok {
			if !value && u.Prefix && len(stmts) > 0 {
				// As kotlinc does, ++a[i] reads a[i] again after the
				// set, also where its value isn't used.
				x := reread()
				stmts = append(stmts, &syntax.ExprStmt{X: checked(x, c.value(x, noWant))})
			}
			t := result(stmts, reread)
			c.incDecIndex--
			return t
		}
		c.incDecIndex--
	}
	c.noteWrittenTarget(u, u.X)
	c.rewrite(&u.X, c.objectTarget(c.staticTarget(c.thisJavaTarget(c.importTarget(c.recvTarget(u.X))))))
	n := len(c.errs)
	t, mutable := c.lvalue(u.X)
	if t.K == types.Invalid && len(c.errs) == n+1 && c.errs[n].Name == "VARIABLE_EXPECTED" {
		// this++, ++"a", or ++s. of a selector a syntax error left out:
		// as K2, which still resolves inc() on the value, the receiver
		// of the missing selector's, whose absence it reports too.
		var tt types.Type
		switch x := u.X.(type) {
		case *syntax.This:
			tt = c.value(x, noWant)
		case *syntax.StringLit:
			tt = c.value(x, noWant)
		case *syntax.As:
			if r := missingSelectorRecv(x); r != nil {
				c.value(x, noWant)
				if r.Type().K != 0 {
					tt = r.Type()
				}
			}
		case *syntax.Ident:
			if c.namesObject(x) {
				tt = c.value(x, noWant) // Obj++: Obj.inc()
			}
		case *syntax.Unary:
			if (x.Op == syntax.INC || x.Op == syntax.DEC) && syntax.IsInvalid(x.X) {
				// ++++ with no operand: K2's inc of the inner ++'s
				// error, unresolved where no extension of the name may
				// take it (extraCheckers/kt72537.kt, of the tests'
				// minimal standard library); the full one's,
				// BigInteger.inc and BigDecimal.inc, are ambiguous,
				// which K2 doesn't report of an error type.
				c.value(x, noWant)
				if len(c.errorRecvExts(opNames[u.Op], nil, types.InvalidType)) == 0 {
					c.errorf(u.P, "UNRESOLVED_REFERENCE", "unresolved reference '%s' for operator '%s'", opNames[u.Op], u.Op)
				}
			}
		default:
			if constLit(x) {
				tt = c.value(x, noWant)
			}
		}
		if tt.K != 0 && tt.K != types.Invalid && !builtinIncDec(tt) && !c.hasFun(tt.NonNull(), opNames[u.Op], &syntax.Call{}) {
			c.errorf(u.P, "UNRESOLVED_REFERENCE", "operator '%s' cannot be applied to %s", u.Op, tt)
		} else if th, ok := u.X.(*syntax.This); ok && tt.K != types.Invalid && !builtinIncDec(tt) && c.state.fn != nil && c.state.fn.Name == opNames[u.Op] {
			// The inline inc() that this++ is in calls itself
			// (RECURSION_IN_INLINE).
			c.opCall(u.P, checked(th, tt), opNames[u.Op], nil, noWant)
		}
		return types.InvalidType
	}
	if m, ok := u.X.(*syntax.Member); ok && mutable && never(t) && c.projectedIncDec(u, m) {
		return types.InvalidType
	}
	if f, _ := contextAccessor(u.X, false); !builtinIncDec(t) || f != nil {
		// Also a property with context parameters', whose accessors
		// take them: x = x.inc().
		return result(c.incDecOp(u, t, keep))
	}
	if rt := c.targetCast(u.X, t); mutable && rt != t && builtinIncDec(rt) && !types.MayBeNull(rt) {
		// x++ on an x that a smart cast narrows, an Int? known to be an
		// Int: x = x.inc() reads x as an Int, and the value of x++ is one.
		return result(c.incDecOp(u, t, keep))
	}
	if rt := c.targetCast(u.X, t); nullableOperand(rt) && c.opExtension(rt, opNames[u.Op]) {
		// An operator extension of a nullable receiver: Int?.inc().
		return result(c.incDecOp(u, t, keep))
	}
	if nn := t.NonNull(); t.K != types.Invalid && !t.P && t.N && (nn.IsNumeric() || nn == types.CharType) {
		// ++x of an Int?: K2 calls Int's inc() unsafely, and assigns its
		// Int to x, which is then smart cast to it.
		c.errorf(u.P, "UNSAFE_CALL", "operator '%s' cannot be applied to %s", u.Op, t)
		if id, ok := u.X.(*syntax.Ident); ok && id.Sym != nil && mutable && id.Sym.Kind == types.Local {
			c.assignedVar(id.Sym, nn, false)
		}
		// Its value is still typed, as K2's: x++ the old x, ++x the
		// new one, so that x++ + y goes on to check the plus.
		if u.Prefix {
			return nn
		}
		return t
	}
	if t.K != types.Invalid && !t.Flex().IsNumeric() && t.Flex() != types.CharType {
		if c.numericStub(t) {
			// x++ of a builder's variable whose type isn't inferred yet,
			// though its constraints make it a number: K2's candidates
			// are the numbers' inc, none of which takes it. Of another
			// type, it has none.
			c.errorf(u.P, "NONE_APPLICABLE", "operator '%s' cannot be applied to %s", u.Op, t)
		} else if !c.intersectionWrongRecv(u.P, opNames[u.Op], t, false) {
			c.errorf(u.P, "UNRESOLVED_REFERENCE", "operator '%s' cannot be applied to %s", u.Op, t)
		}
		return types.InvalidType
	}
	return t
}

// targetCast returns the type that a smart cast gives the target x of
// x++ or x op= v, a stable variable declared of type t, or t.
func (c *Checker) targetCast(x syntax.Expr, t types.Type) types.Type {
	k, ok := c.narrowKeyOf(x)
	if !ok || k.t == t || k.t.K == types.Invalid || k.t.K == types.Null || k.t.K == types.Nothing || !c.subtype(k.t, t) {
		return t
	}
	return k.t
}

// knownNull reports whether a smart cast knows target x to be null, as
// after x = null.
func (c *Checker) knownNull(x syntax.Expr) bool {
	k, ok := c.narrowKeyOf(x)
	return ok && k.t.K == types.Null
}

// builtinIncDec reports whether x++ on a value of type t is built in, as
// the operators on it are, but not on a String or a Boolean, whose
// inc() is an extension function.
func builtinIncDec(t types.Type) bool {
	nt := t.Flex().NonNull()
	return builtinOperand(t) && nt != types.StringType && nt != types.BoolType
}

// isInitialized checks this::x.isInitialized, ::x.isInitialized or
// obj::x.isInitialized for a lateinit property x, whose field it reads:
// the receiver becomes the member's, or none for a top-level property.
func (c *Checker) isInitialized(x *syntax.Member, r *syntax.CallableRef) types.Type {
	var p *types.VarSym
	var recv syntax.Expr
	if r.X == nil {
		id := &syntax.Ident{Name: r.Name}
		id.P = x.P
		c.value(id, noWant)
		p = id.Sym
		if m := id.Member; p == nil && m != nil && staticLateinit(m) != nil {
			// A companion block's property or a companion extension: C.x.
			p = staticLateinit(m)
		} else if m := id.Member; p == nil && m != nil {
			// A property of a lambda's receiver, ::x in run { }.
			p, recv = m.Prop, m.X
		} else if p != nil && p.Kind == types.Prop {
			// The instance of the class the code is in, if the property
			// is its, not a nearer lambda's receiver.
			th := &syntax.This{Class: c.cls != nil && c.cls.IsSubclassOf(p.Owner)}
			th.P = x.P
			c.value(th, noWant)
			recv = th
		}
	} else {
		m := &syntax.Member{X: r.X, Name: r.Name}
		m.P = x.P
		c.member(m)
		p, recv = m.Prop, m.X
		if v := staticLateinit(m); p == nil && v != nil {
			p, recv = v, nil // C::x of a companion block's or companion extension x
		}
	}
	if p == nil || !p.Lateinit || p.Kind != types.Prop && p.Kind != types.Global {
		c.errorf(x.P, "LATEINIT_INTRINSIC_CALL_ON_NON_LATEINIT", "this declaration can only be called on a reference to a lateinit property")
		return types.InvalidType
	}
	// Where its backing field is: in its class, or for a top-level one
	// in its file.
	inside := p.Kind == types.Global && p.FieldClass() == c.file.Class()
	for k := c.cls; k != nil && !inside; k = k.Outer {
		inside = k == p.Owner
	}
	for k := c.staticCls; p.CompanionBlock && k != nil && !inside; k = k.Outer {
		inside = k == p.Owner // a companion block member's code
	}
	if !inside {
		c.errorf(x.P, "LATEINIT_INTRINSIC_CALL_ON_NON_ACCESSIBLE_PROPERTY", "backing field of 'var %s: %s' is not accessible at this point", p.Name, p.Type)
		return types.InvalidType
	}
	if fd, ok := c.fnDecl(); ok && c.inInlineFun && len(c.lambdas) == c.base && (fd.Inline || inlineAccessorDecl(fd)) {
		// Its copies elsewhere couldn't read the field; a lambda's
		// can, as kotlinc has it.
		c.errorf(x.P, "LATEINIT_INTRINSIC_CALL_IN_INLINE_FUNCTION", "this declaration cannot be used inside an inline function")
	}
	x.X, x.Prop, x.Builtin = recv, p, types.IsInitialized
	return types.BoolType
}

// staticLateinit returns the property that m, a static member access,
// reads: a companion block's or a companion extension, or nil.
func staticLateinit(m *syntax.Member) *types.VarSym {
	if v := m.Field; v != nil && (v.CompanionBlock || v.CompanionRecv != nil) {
		return v
	}
	return nil
}

// fnDecl returns the declaration of the function being checked.
func (c *Checker) fnDecl() (*syntax.FunDecl, bool) {
	if c.fn == nil {
		return nil, false
	}
	fd, ok := c.fn.Decl.(*syntax.FunDecl)
	return fd, ok
}

// lateinitIntrinsic reports a use of kotlin's isInitialized on a
// property reference that isn't a literal, this::x, which the compiler
// replaces with a read of the field.
func (c *Checker) lateinitIntrinsic(x *syntax.Member) {
	if g := x.Getter; g != nil && g.Ext && g.Name == "isInitialized" && g.Facade == "kotlin/LateinitKt" {
		c.errorf(x.P, "LATEINIT_INTRINSIC_CALL_ON_NON_LITERAL", "this declaration can only be called on a property literal (e.g. 'Foo::bar')")
	}
}

// exactValue reports whether value x takes the type it's expected to,
// not its own, as K2 infers it: an elvis a ?: b, unless b is of type
// Nothing, or a call of a generic function whose result is annotated
// @kotlin.internal.Exact.
func exactValue(x syntax.Expr) bool {
	switch x := unchecked(x).(type) {
	case *syntax.Binary:
		if x.Op != syntax.ELVIS || x.Y == nil {
			return false
		}
		t := x.Y.Type()
		return t.K != types.Nothing && t.K != types.Invalid
	case *syntax.Call:
		if x.Sym == nil || len(x.Sym.TypeParams) == 0 {
			return false
		}
		d, ok := x.Sym.Decl.(*syntax.FunDecl)
		return ok && d.Ret != nil && d.Ret.Exact
	}
	return false
}

// initMismatchPos returns where an initializer x's type mismatch is
// reported, after = at eq: as kotlinc, at the = unless x is a name, a
// call, this, a qualified expression or a callable reference, so on the
// line of the = for an if, a literal or a lambda on the next one.
func initMismatchPos(x syntax.Expr, eq syntax.Pos) syntax.Pos {
	if eq.Line == 0 {
		return mismatchPos(x)
	}
	switch y := x.(type) {
	case *syntax.Ident, *syntax.Call, *syntax.This:
	case *syntax.Member:
		if y.Safe {
			return eq
		}
	case *syntax.Lambda:
		if y.Ref == nil {
			return eq
		}
	default:
		return eq
	}
	return mismatchPos(x)
}

// mismatchPos returns where kotlinc reports that x, an initializer, a
// default value or an assigned value, doesn't fit its expected type: at
// the selector of a qualified expression or a callable reference with a
// receiver, not written in parentheses, which a multi-line call chain's
// last line has; otherwise where x starts.
func mismatchPos(x syntax.Expr) syntax.Pos {
	switch y := x.(type) {
	case *syntax.Call:
		if m, ok := y.Fun.(*syntax.Member); ok && !y.Paren && !y.Invoke && m.X != nil {
			return m.P
		}
	case *syntax.Member:
		if !y.Grouped && y.X != nil {
			return y.P
		}
	case *syntax.Lambda:
		if y.Ref != nil && y.Ref.X != nil {
			return y.P
		}
	}
	return syntax.StartPos(x)
}

// assignOpCall checks s, x op= v, as the call x.plusAssign(v) alone, as
// K2 resolves it on any value that isn't a variable: a parenthesized
// element of a safe call's chain, (a?.b[i]) += v, or, where Kotlin
// forbids them, a target wrapped in parentheses, a label or annotations.
func (c *Checker) assignOpCall(s *syntax.Assign, x syntax.Expr) {
	name := opNames[s.Op]
	tt := c.expr(x, noWant)
	if tt.K == types.Invalid {
		c.unresolvedArg(s.Value)
		return
	}
	probe := &syntax.Call{Args: []syntax.Expr{s.Value}}
	switch {
	case c.hasFun(tt, name, probe):
		call, t := c.opCall(s.P, checked(x, tt), name, []syntax.Expr{s.Value}, noWant)
		c.wantUnit(s.P, name, t)
		s.Stmts = []syntax.Stmt{&syntax.ExprStmt{X: call}}
	case types.MayBeNull(tt) && c.hasFun(tt.NonNull(), name, probe):
		c.errorf(s.P, "UNSAFE_OPERATOR_CALL", "unsafe operator call on receiver of nullable type '%s'. Consider using a safe call '?.' or non-null asserted call '!!.'", tt)
		c.unresolvedArg(s.Value)
	case c.opWrongReceiver(s.P, x, name):
		c.unresolvedArg(s.Value)
	default:
		c.errorf(s.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", name)
		c.unresolvedArg(s.Value)
	}
}

// opWrongReceiver is wrongReceiver for operator name's call at p on x, as
// the call x.name(v) reports it: of one generic function, also the type
// parameters that its receiver doesn't infer, (l) += 1 of a List l and a
// <T> Set<T>.plusAssign(x: T).
func (c *Checker) opWrongReceiver(p syntax.Pos, x syntax.Expr, name string) bool {
	m := &syntax.Member{X: x, Name: name}
	m.P = p
	call := &syntax.Call{Fun: m}
	call.P = p
	saved := c.wrongRecvCall
	c.wrongRecvCall = call
	defer func() { c.wrongRecvCall = saved }()
	return c.wrongReceiver(p, name, false)
}

// numericStub reports whether t is a variable that stubInference is
// inferring, which the constraints so far would fix to a number or Char.
func (c *Checker) numericStub(t types.Type) bool {
	r := c.stub(t.Flex())
	if r == nil {
		return false
	}
	val, ok := r.semiFix(t.Flex().Param())
	return ok && (val.NonNull().IsNumeric() || val.NonNull() == types.CharType)
}

// missingSelectorRecv returns the receiver of x if x is what recovery
// lowers a qualified expression whose selector a syntax error left out
// to, s. or A.else: the receiver without a type (see lower's qualified),
// which K2 types as the receiver where the expression is assigned to or
// incremented.
func missingSelectorRecv(x syntax.Expr) syntax.Expr {
	as, ok := x.(*syntax.As)
	if !ok || as.Ref == nil || as.Ref.Known == nil || as.Ref.Known.K != types.Invalid {
		return nil
	}
	switch as.X.(type) {
	case *syntax.Lambda, *syntax.NullLit:
		// The stand-ins for a lambda or a missing initializer.
		return nil
	}
	return as.X
}

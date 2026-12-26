package codegen

import (
	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The program's inline functions, copied from their AST, keep a primitive
// unboxed where kotlinc's inliner does, as copies of library bodies do
// (see inliner.webs): a value of a type parameter's type that a call
// gives a primitive, which the body only carries from where it enters to
// where it is used, is a web (srcWeb). Where every lambda that gives or
// takes its values does so as one primitive, the caller boxed each value
// that enters it from that primitive, and the call's result is that
// primitive, the copy keeps the web's values as the primitive: its
// locals hold it, the caller's box is taken back, and the call leaves its
// result unboxed.

// srcWeb is a web of the body of one of the program's inline functions:
// the variables of a type parameter's type, the invokes of its lambda
// parameters whose results are of one, and its result, that only pass
// values among themselves.
type srcWeb struct {
	// vars are the web's variables: parameters, the receiver and locals.
	vars []*types.VarSym
	// params are the indexes of the value parameters among vars, whose
	// arguments enter the web, and recv is set if the receiver does.
	params []int
	recv   bool
	// sources are the invokes of lambda parameters whose results enter
	// the web, and sinks the invokes that take its values, by the
	// indexes of the arguments.
	sources []*syntax.Call
	sinks   map[*syntax.Call][]int
	// returns is set if the function's result is the web's.
	returns bool
	// escapes is set while the web is found if a value of it is used
	// otherwise.
	escapes bool
}

// srcWebResult stands for the function's result among a web's nodes.
type srcWebResult struct{}

// webs returns the webs of the body of inline function d: see srcWeb.
func (g *gen) webs(d *syntax.FunDecl) []*srcWeb {
	if ws, ok := g.shared.srcWebs[d]; ok {
		return ws
	}
	ws := findSrcWebs(d)
	if g.shared.srcWebs == nil {
		g.shared.srcWebs = map[*syntax.FunDecl][]*srcWeb{}
	}
	g.shared.srcWebs[d] = ws
	return ws
}

// webType reports whether a value of type t can be in a web: a type
// parameter's, which the JVM holds as a reference.
func webType(t types.Type) bool {
	return t.K == types.TypeParam && !t.N && desc(t)[0] == 'L'
}

// findSrcWebs finds the webs of d's body. A value of a web may be
// declared or assigned only from another of its values, passed only to
// an invoke of a lambda parameter, and returned: any other use of it, in
// the body's lambdas, objects and local functions too, keeps its web out.
func findSrcWebs(d *syntax.FunDecl) []*srcWeb {
	f := d.Sym
	if f == nil || f.Composable || f.Suspend || d.Inlinable == nil {
		return nil
	}
	parent := map[any]any{}
	var find func(k any) any
	find = func(k any) any {
		p, ok := parent[k]
		if !ok {
			parent[k] = k
			return k
		}
		if p == k {
			return k
		}
		r := find(p)
		parent[k] = r
		return r
	}
	union := func(a, b any) { parent[find(a)] = find(b) }
	escaped := map[any]bool{}
	cand := map[*types.VarSym]bool{}
	addVar := func(v *types.VarSym) {
		if v != nil && webType(v.Type) && !v.Captured && v.Delegate == nil && !v.Boxed() {
			cand[v] = true
			find(v)
		}
	}
	paramOf := map[*types.VarSym]int{}
	invocable := map[*types.VarSym]bool{}
	for i, p := range f.Params {
		paramOf[p] = i
		if i < len(d.Inlinable) && d.Inlinable[i] {
			invocable[p] = true
		}
		if i < len(d.Params) && d.Params[i].Default == nil {
			addVar(p)
		}
	}
	addVar(d.RecvSym)
	ret := srcWebResult{}
	if webType(f.Ret) {
		find(ret)
	} else {
		escaped[ret] = true
	}
	isInvoke := func(x *syntax.Call) bool {
		id, ok := x.Fun.(*syntax.Ident)
		if !ok || !x.Invoke || x.Stmts != nil || x.Value != nil || x.ArgMap != nil || len(x.Ctx) > 0 || x.CastFrom.K != types.Invalid || id.Sym == nil || !invocable[id.Sym] {
			return false
		}
		for _, a := range x.Args {
			if _, ok := a.(*syntax.Spread); ok {
				return false
			}
		}
		return true
	}
	plain := func(id *syntax.Ident) bool {
		return id.Sym != nil && cand[id.Sym] && !id.Cast && !id.Unit && id.Call == nil && id.Member == nil && id.Getter == nil && id.Object == nil
	}
	allowed := map[syntax.Expr]bool{}
	// node returns the node that expression x is, if it is one: an if's
	// is joined with its branches' values, which are nodes too.
	var node func(x syntax.Expr) any
	node = func(x syntax.Expr) any {
		switch x := x.(type) {
		case *syntax.If:
			if x.Else == nil || x.Groups || !webType(x.T) {
				return nil
			}
			a, b := blockValue(x.Then), blockValue(x.Else)
			if a == nil || b == nil {
				return nil
			}
			ka, kb := node(a), node(b)
			if ka == nil || kb == nil {
				return nil
			}
			allowed[a], allowed[b] = true, true
			union(x, ka)
			union(x, kb)
			return x
		case *syntax.Ident:
			if plain(x) {
				return x.Sym
			}
		case *syntax.This:
			if x.Recv != nil && cand[x.Recv] && !x.Cast && x.Obj == nil {
				return x.Recv
			}
		case *syntax.Call:
			if isInvoke(x) && webType(x.T) {
				return x
			}
		}
		return nil
	}
	returnOf := func(j *syntax.Jump) bool {
		return j.Kind == syntax.RETURN && j.Lambda == nil && j.Target == d
	}
	type sink struct {
		call *syntax.Call
		k    int
		node any
	}
	var sinks []sink
	type use struct {
		v *types.VarSym
		x syntax.Expr
	}
	var uses []use
	// In the body's lambdas, objects and local functions, every use of a
	// variable and every return from d keeps its web out.
	var nested func(n any) bool
	nested = func(n any) bool {
		switch n := n.(type) {
		case *syntax.Ident:
			if n.Sym != nil {
				escaped[n.Sym] = true
			}
		case *syntax.This:
			if n.Recv != nil {
				escaped[n.Recv] = true
			}
		case *syntax.Jump:
			if returnOf(n) {
				escaped[ret] = true
			}
		case *syntax.ObjectExpr:
			syntax.InspectClass(n.Decl, nested)
		case *syntax.LocalClass:
			syntax.InspectClass(n.Decl, nested)
		}
		return true
	}
	visit := func(n any) bool {
		switch n := n.(type) {
		case *syntax.Lambda, *syntax.LocalFun:
			syntax.Inspect(n, nested)
			return false
		case *syntax.ObjectExpr, *syntax.LocalClass:
			nested(n)
			return false
		case *syntax.VarStmt:
			if n.Sym == nil || n.Unnamed || n.Lateinit || n.Delegate != nil {
				break
			}
			addVar(n.Sym)
			if !cand[n.Sym] || n.Init == nil {
				break
			}
			if k := node(n.Init); k != nil {
				allowed[n.Init] = true
				union(n.Sym, k)
			} else {
				escaped[n.Sym] = true
			}
		case *syntax.Assign:
			id, ok := n.Target.(*syntax.Ident)
			if !ok || n.Op != syntax.ASSIGN || n.Stmts != nil || !plain(id) {
				break
			}
			allowed[id] = true
			if k := node(n.Value); k != nil {
				allowed[n.Value] = true
				union(id.Sym, k)
			} else {
				escaped[id.Sym] = true
			}
		case *syntax.Call:
			if !isInvoke(n) {
				break
			}
			for k, a := range n.Args {
				if key := node(a); key != nil {
					allowed[a] = true
					sinks = append(sinks, sink{n, k, key})
				}
			}
		case *syntax.Jump:
			if !returnOf(n) || n.X == nil {
				break
			}
			if k := node(n.X); k != nil {
				allowed[n.X] = true
				union(ret, k)
			} else {
				escaped[ret] = true
			}
		case *syntax.Ident:
			if n.Sym != nil && cand[n.Sym] {
				uses = append(uses, use{n.Sym, n})
			}
		case *syntax.This:
			if n.Recv != nil && cand[n.Recv] {
				uses = append(uses, use{n.Recv, n})
			}
		}
		return true
	}
	if d.ExprBody != nil {
		if k := node(d.ExprBody); k != nil {
			allowed[d.ExprBody] = true
			union(ret, k)
		} else {
			escaped[ret] = true
		}
	}
	inspectFun(d, visit)
	for _, u := range uses {
		if !allowed[u.x] {
			escaped[u.v] = true
		}
	}
	webs := map[any]*srcWeb{}
	web := func(k any) *srcWeb {
		r := find(k)
		w := webs[r]
		if w == nil {
			w = &srcWeb{}
			webs[r] = w
		}
		return w
	}
	var order []*srcWeb
	for k := range parent {
		w := web(k)
		switch k := k.(type) {
		case *types.VarSym:
			w.vars = append(w.vars, k)
			if i, ok := paramOf[k]; ok {
				w.params = append(w.params, i)
			}
			if k == d.RecvSym {
				w.recv = true
			}
		case *syntax.Call:
			w.sources = append(w.sources, k)
		case srcWebResult:
			w.returns = true
		}
	}
	for _, s := range sinks {
		w := web(s.node)
		if w.sinks == nil {
			w.sinks = map[*syntax.Call][]int{}
		}
		w.sinks[s.call] = append(w.sinks[s.call], s.k)
	}
	for k := range escaped {
		if _, ok := parent[k]; ok {
			web(k).escapes = true
		}
	}
	for _, w := range webs {
		if !w.escapes && (len(w.params) > 0 || w.recv || len(w.sources) > 0) && (len(w.sinks) > 0 || w.returns) {
			order = append(order, w)
		}
	}
	return order
}

// blockValue returns the value of block b, an if's branch: its last
// statement's expression.
func blockValue(b *syntax.Block) syntax.Expr {
	if b == nil || len(b.Stmts) == 0 {
		return nil
	}
	if s, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && !statementOnly(s.X) {
		return s.X
	}
	return nil
}

// srcWebPrims are the webs that a copy keeps as primitives: their
// variables and sources, by the primitive, and the primitive the call's
// result is left as, if the result is one's.
type srcWebPrims struct {
	vars  map[*types.VarSym]types.Type
	calls map[*syntax.Call]types.Type
	ret   types.Type
}

// keptWebs decides which webs of inline function d the copy for call x
// keeps as primitives, as inliner.webs does for library bodies.
func (g *gen) keptWebs(x *syntax.Call, d *syntax.FunDecl) srcWebPrims {
	var kept srcWebPrims
	f := d.Sym
	if !g.code.Reachable() || x.Sym == nil || x.Sym.Suspend || x.Value != nil || x.Stmts != nil {
		return kept
	}
	webs := g.webs(d)
	if len(webs) == 0 {
		return kept
	}
	paramOf := map[*types.VarSym]int{}
	for i, p := range f.Params {
		paramOf[p] = i
	}
	// lambdaOf returns the lambda that the copy inlines for parameter p.
	lambdaOf := func(p *types.VarSym) *syntax.Lambda {
		i, ok := paramOf[p]
		if !ok || g.passedOnArg(x, d, i) != nil {
			return nil
		}
		if l := inlinedArg(x, i); l != nil {
			return l
		}
		if l, _ := g.forwardedArg(x, i); l != nil {
			return l
		}
		return nil
	}
	invoked := func(c *syntax.Call) *syntax.Lambda {
		l := lambdaOf(c.Fun.(*syntax.Ident).Sym)
		if l == nil || l.Composable {
			return nil
		}
		return l
	}
	argOf := func(i int) syntax.Expr {
		var arg syntax.Expr
		for k, a := range x.Args {
			j := k
			if x.ArgMap != nil {
				j = x.ArgMap[k]
			}
			if j == i {
				if arg != nil {
					return nil // a vararg's
				}
				arg = a
			}
		}
		return arg
	}
	for _, w := range webs {
		var prim types.Type
		ok := true
		is := func(t types.Type) {
			if !t.IsPrimitive() || t.P {
				ok = false
				return
			}
			if prim.K == types.Invalid {
				prim = t
			}
			ok = ok && t.K == prim.K
		}
		if g.sm != nil {
			// In a suspend function's state machine, as there for library
			// bodies (see direct): no local of the body's own, and not
			// both a value that enters and the result.
			if (len(w.params) > 0 || w.recv) && w.returns || len(w.vars) > len(w.params)+btoi(w.recv) {
				continue
			}
		}
		for _, i := range w.params {
			a := argOf(i)
			if a == nil {
				ok = false
				break
			}
			is(a.Type())
		}
		if w.recv {
			m, isMember := x.Fun.(*syntax.Member)
			if !isMember || m.Safe || !f.Ext {
				ok = false
			} else {
				is(m.X.Type())
			}
		}
		for _, c := range w.sources {
			l := invoked(c)
			if l == nil {
				ok = false
				break
			}
			is(l.Ret)
		}
		for c, ks := range w.sinks {
			l := invoked(c)
			if l == nil {
				ok = false
				break
			}
			params := l.ParamSyms()
			if len(params) != len(c.Args) {
				ok = false
				break
			}
			for _, k := range ks {
				if params[k] == nil {
					ok = false
					break
				}
				is(params[k].Type)
			}
		}
		if w.returns {
			if x.CastFrom.K != types.Invalid {
				ok = false
			} else {
				is(x.T)
			}
		}
		if !ok || prim.K == types.Invalid {
			continue
		}
		prim = prim.NonNull()
		if kept.vars == nil {
			kept.vars, kept.calls = map[*types.VarSym]types.Type{}, map[*syntax.Call]types.Type{}
		}
		for _, v := range w.vars {
			kept.vars[v] = prim
		}
		for _, c := range w.sources {
			kept.calls[c] = prim
		}
		if w.returns {
			kept.ret = prim
		}
	}
	return kept
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// webPrim returns the primitive that a copy being generated keeps
// variable v as, if it keeps it as one.
func (g *gen) webPrim(v *types.VarSym) (types.Type, bool) {
	for i := len(g.srcInl) - 1; i >= 0; i-- {
		if t, ok := g.srcInl[i].webs.vars[v]; ok {
			return t, true
		}
	}
	return types.Type{}, false
}

// webNode returns the primitive that x, a value of a web of a copy being
// generated, is kept as, if it is one.
func (g *gen) webNode(x syntax.Expr) (types.Type, bool) {
	switch x := x.(type) {
	case *syntax.Ident:
		if x.Sym != nil && !x.Cast {
			return g.webPrim(x.Sym)
		}
	case *syntax.This:
		if x.Recv != nil && !x.Cast {
			return g.webPrim(x.Recv)
		}
	case *syntax.Call:
		for i := len(g.srcInl) - 1; i >= 0; i-- {
			if t, ok := g.srcInl[i].webs.calls[x]; ok {
				return t, true
			}
		}
	case *syntax.If:
		if v := blockValue(x.Then); v != nil && x.Else != nil {
			return g.webNode(v) // its branches' too
		}
	}
	return types.Type{}, false
}

// webExpr generates x, a value of a web that the copy keeps as primitive
// p, leaving p.
func (g *gen) webExpr(x syntax.Expr, p types.Type) {
	switch x := x.(type) {
	case *syntax.Ident:
		g.code.Local(loadOp(p), g.slot(x.Sym))
	case *syntax.This:
		g.code.Local(loadOp(p), g.slot(x.Recv))
	case *syntax.Call:
		l, ctx := g.inlinedInvoke(x)
		if l == nil {
			panic("a web's invoke of a lambda that isn't inlined")
		}
		g.invokeInlinedAs(x, l, ctx, p)
	case *syntax.If:
		els, end := cf.NewLabel(), join(p)
		g.cond(x.Cond, els, false)
		g.webBlock(x.Then, p)
		g.code.Jump(cf.GOTO, end)
		g.code.Place(els)
		g.webBlock(x.Else, p)
		g.code.Place(end)
	default:
		panic("not a web's value")
	}
}

// webBlock generates block b, an if's branch whose value is a web's,
// leaving the value as primitive p.
func (g *gen) webBlock(b *syntax.Block, p types.Type) {
	scope := g.code.Scope()
	for i, s := range b.Stmts {
		g.line(syntax.StmtPos(s))
		if i == len(b.Stmts)-1 {
			g.webExpr(s.(*syntax.ExprStmt).X, p)
			break
		}
		g.stmt(s)
	}
	g.code.EndScope(scope)
}

// storeEntering stores the value on the stack, which the caller boxed
// from primitive p, in a new local of web variable v as p: the box is
// taken back if nothing since refers to it, else unboxed again.
func (g *gen) storeEntering(v *types.VarSym, p types.Type) {
	c := g.code
	d := desc(p)
	if c.BoxedPrim(0) != d || !c.RemoveBox() {
		box := types.PrimOf(p.K).Box
		if c.StackTop().Class() != box {
			c.Checkcast(box)
		}
		g.unbox(p)
	}
	g.setSlot(v, c.AllocLocal(d))
	c.Local(storeOp(p), g.slot(v))
}

// loadWebBoxed loads web variable v, kept as primitive p, boxed: a use
// that its web doesn't have, which only loadStorage sees.
func (g *gen) loadWebBoxed(v *types.VarSym, p types.Type) {
	g.code.Local(loadOp(p), g.slot(v))
	g.box(p)
}

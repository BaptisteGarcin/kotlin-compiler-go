package check

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The program's inline functions. Code generation copies the body of a
// top-level or extension inline function, or a final member of a class,
// into its callers, and inlines there the lambdas passed for its
// function-typed parameters, which it only invokes. In a member's copy,
// this is the call's receiver.

// inlineFun checks an inline function's declaration and decides which of
// its parameters take inlined lambdas: those of a function type, not
// noinline, that its body only invokes.
func (c *Checker) inlineFun(d *syntax.FunDecl, owner *types.ClassSym) {
	virtual := virtualMember(d.Modifiers, owner)
	if virtual {
		// An error, which a @Suppress may silence: kotlinc then copies
		// the body into the calls that resolve to it, as a final
		// member's, though the method can be overridden.
		c.errorf(d.P, "DECLARATION_CANT_BE_INLINED", "'inline' modifier is not allowed on virtual members: only private or final members can be inlined")
		d.VirtualInline = d.Body != nil || d.ExprBody != nil
	} else if d.Override {
		// A call through the overridden function isn't inlined.
		c.warnf(d.P, "OVERRIDE_BY_INLINE", "override by an inline function")
	}
	if owner != nil && !d.VirtualInline && !copiedMember(d.Modifiers, owner) {
		return // an ordinary method
	}
	d.Inlinable = make([]bool, len(d.Params))
	d.CopiedNested = make([]bool, len(d.Params))
	for i, p := range d.Params {
		t := p.Sym.Type
		if p.Noinline || p.Vararg || t.N || !t.Flex().IsFunc() {
			continue
		}
		d.Inlinable[i], d.CopiedNested[i] = onlyInvoked(d, p.Name, p.Crossinline)
		if d.Inlinable[i] {
			invokeCalls(d, p.Name)
		}
	}
	c.inlineDecls = append(c.inlineDecls, d)
}

// invokeCall returns the parameter that x invokes explicitly, name.invoke(args),
// which inlines it as name(args) does in kotlinc.
func invokeCall(x *syntax.Call, name string) *syntax.Ident {
	m, ok := x.Fun.(*syntax.Member)
	if !ok || m.Name != "invoke" || m.Safe || m.ErrorSafe || m.Grouped || len(x.TypeArgs) > 0 {
		return nil
	}
	if id, ok := m.X.(*syntax.Ident); ok && id.Name == name && !syntax.InParens(id) {
		return id
	}
	return nil
}

// invokeCalls rewrites the body of d's explicit invokes of its inlinable
// parameter name, name.invoke(args), as name(args), the form the checker
// and the copies of the body inline. Not those of another variable of the
// name.
func invokeCalls(d *syntax.FunDecl, name string) {
	others := shadowedUses(d, name)
	visit := func(n any) bool {
		if x, ok := n.(*syntax.Call); ok {
			if id := invokeCall(x, name); id != nil && !others[id] {
				x.Fun = id
			}
		}
		return true
	}
	syntax.Inspect(d.Body, visit)
	if d.ExprBody != nil {
		syntax.Inspect(d.ExprBody, visit)
	}
}

// nothingToInline warns of an inline function that has nothing for
// inlining to gain (kotlinc's NOTHING_TO_INLINE, at the inline modifier):
// no reified type parameter, and no parameter or context parameter of a
// function type, not nullable or noinline, whose lambdas would be
// inlined. A suspend, expect or @InlineOnly function is left alone, as
// kotlinc leaves it.
func (c *Checker) nothingToInline(d *syntax.FunDecl) {
	if d.AccessorOf != nil || d.Suspend || d.Expect || d.Find("", "InlineOnly") != nil || d.Find("", "kotlin.internal.InlineOnly") != nil {
		return // kotlinc checks named functions only
	}
	for _, tp := range d.TypeParams {
		if tp.Reified {
			return
		}
	}
	for _, p := range append(slices.Clip(d.Params), d.Contexts...) {
		if p.Sym == nil {
			return // not resolved: don't guess
		}
		if t := p.Sym.Type; !p.Noinline && !p.Vararg && !t.N && t.Flex().IsFunc() {
			return
		}
	}
	pos := d.P
	for _, w := range d.Written {
		if w.Name == "inline" {
			pos = w.P
		}
	}
	c.warnf(pos, "NOTHING_TO_INLINE", "expected performance impact from inlining is insignificant. Inlining works best for functions with parameters of function types")
}

// forwardInlinable makes a crossinline parameter of the program's inline
// function a function object if the function passes it on to a parameter
// of another inline function, of the call's name, that is one: of the
// program's, or a top-level one or an extension of the class path whose
// body captures it.
// kc doesn't copy a crossinline lambda into a nested lambda, as kotlinc
// does, so clikt's convert(metavar, conversion), which passes its
// conversion to convert(metavarGetter, conversion), whose lambda invokes
// it, takes a function object too, and so does a test's fixture(config),
// which passes it to a library's inline featureFixture(config).
func forwardInlinable(checkers []*Checker) {
	byName := map[string][]*syntax.FunDecl{}
	var all []*syntax.FunDecl
	checkerOf := map[*syntax.FunDecl]*Checker{}
	for _, c := range checkers {
		for _, d := range c.inlineDecls {
			byName[d.Name] = append(byName[d.Name], d)
			all = append(all, d)
			checkerOf[d] = c
		}
	}
	for changed := true; changed; {
		changed = false
		for _, d := range all {
			for i, p := range d.Params {
				if d.Inlinable[i] && p.Crossinline && forwardedToObject(d, p.Name, byName, checkerOf[d]) {
					d.Inlinable[i], d.CopiedNested[i] = false, false
					changed = true
				}
			}
		}
	}
	// A crossinline parameter passed on to one whose lambda is copied
	// into nested code is copied there too.
	for changed := true; changed; {
		changed = false
		for _, d := range all {
			for i, p := range d.Params {
				if d.Inlinable[i] && p.Crossinline && !d.CopiedNested[i] && forwardedToCopied(d, p.Name, byName) {
					d.CopiedNested[i] = true
					changed = true
				}
			}
		}
	}
}

// forwardedToCopied reports whether the body of d passes its parameter
// name to a parameter of an inline function in byName whose lambda is
// copied into nested code (see FunDecl.CopiedNested).
func forwardedToCopied(d *syntax.FunDecl, name string, byName map[string][]*syntax.FunDecl) bool {
	found := false
	forwardTargets(d, name, byName, func(g *syntax.FunDecl, j int) {
		found = found || j < len(g.CopiedNested) && g.CopiedNested[j]
	})
	return found
}

// forwardTargets calls visit with each inline function in byName, other
// than d, and its parameter, that the body of d may pass its parameter
// name to, by the call's name.
func forwardTargets(d *syntax.FunDecl, name string, byName map[string][]*syntax.FunDecl, visit func(g *syntax.FunDecl, j int)) {
	others := shadowedUses(d, name)
	inspect := func(n any) bool {
		x, ok := n.(*syntax.Call)
		if !ok {
			return true
		}
		callee := ""
		switch f := x.Fun.(type) {
		case *syntax.Ident:
			callee = f.Name
		case *syntax.Member:
			callee = f.Name
		}
		for k, a := range x.Args {
			if id, ok := a.(*syntax.Ident); !ok || id.Name != name || others[id] {
				continue
			}
			for _, g := range byName[callee] {
				if g == d {
					continue
				}
				j := k
				switch {
				case k < len(x.Names) && x.Names[k] != "":
					j = slices.IndexFunc(g.Params, func(p *syntax.Param) bool { return p.Name == x.Names[k] })
				case x.Trailing() && k == len(x.Args)-1:
					j = len(g.Params) - 1
				}
				if j >= 0 {
					visit(g, j)
				}
			}
		}
		return true
	}
	if d.Body != nil {
		syntax.Inspect(d.Body, inspect)
	}
	if d.ExprBody != nil {
		syntax.Inspect(d.ExprBody, inspect)
	}
}

// forwardedToObject reports whether the body of d, checked by c, passes
// its parameter name to a parameter of an inline function that takes a
// function object: one in byName, or one of the class path's.
func forwardedToObject(d *syntax.FunDecl, name string, byName map[string][]*syntax.FunDecl, c *Checker) bool {
	found := false
	others := shadowedUses(d, name)
	visit := func(n any) bool {
		x, ok := n.(*syntax.Call)
		if !ok || found {
			return !found
		}
		callee := ""
		switch f := x.Fun.(type) {
		case *syntax.Ident:
			callee = f.Name
		case *syntax.Member:
			callee = f.Name
		}
		for k, a := range x.Args {
			if id, ok := a.(*syntax.Ident); !ok || id.Name != name || others[id] {
				continue
			}
			for _, g := range byName[callee] {
				if g == d {
					continue
				}
				j := k
				switch {
				case k < len(x.Names) && x.Names[k] != "":
					j = slices.IndexFunc(g.Params, func(p *syntax.Param) bool { return p.Name == x.Names[k] })
				case x.Trailing() && k == len(x.Args)-1:
					j = len(g.Params) - 1
				}
				if j >= 0 && j < len(g.Inlinable) && !g.Inlinable[j] && !g.Params[j].Noinline {
					found = true
				}
			}
			if c != nil && len(byName[callee]) == 0 {
				switch x.Fun.(type) {
				case *syntax.Ident:
					found = found || c.libTakesObject(callee, x, k, false)
				case *syntax.Member:
					// An extension's, as thenBy's in compareBy(f).thenBy(g).
					found = found || c.libTakesObject(callee, x, k, true)
				}
			}
		}
		return !found
	}
	if d.Body != nil {
		syntax.Inspect(d.Body, visit)
	}
	if d.ExprBody != nil {
		syntax.Inspect(d.ExprBody, visit)
	}
	return found
}

// libTakesObject reports whether a top-level inline function of the class
// path, named name, that call x may call takes a function object for
// argument k: its body captures the parameter, as a crossinline one in a
// lambda. ext is set for a call on a receiver, of an extension: before
// the receiver's type is known, any of the name may be the one.
func (c *Checker) libTakesObject(name string, x *syntax.Call, k int, ext bool) bool {
	for _, fs := range c.kotlinFunLevels(name, ext) {
		for _, f := range fs {
			if f.Inline == nil {
				continue
			}
			j := k
			switch {
			case k < len(x.Names) && x.Names[k] != "":
				j = slices.IndexFunc(f.Params, func(p *types.VarSym) bool { return p.Name == x.Names[k] })
			case x.Trailing() && k == len(x.Args)-1:
				j = len(f.Params) - 1
			}
			if j < 0 || j >= len(f.Inline.Noinline) || f.Inline.Noinline[j] {
				continue
			}
			b, err := inlineBody(f, false)
			if err == nil && b != nil && !inlinable(f, b, j) {
				return true
			}
		}
		if len(fs) > 0 {
			return false
		}
	}
	return false
}

// onlyInvoked reports whether the body of d uses its parameter name only
// to invoke it: name(args), name.invoke(args) or, for a function type
// with a receiver, x.name(args), or to pass it to a call, which must be of an inline
// function that inlines it in turn (see forwardedArgs). A crossinline
// parameter may be used so in a lambda or an object expression too,
// whose copies the lambda passed for it is copied into, as kotlinc copies
// it: nested reports whether it is. One used in a local function or a
// local class is a function object. A variable of the name that the body
// declares isn't the parameter (see shadowedUses).
func onlyInvoked(d *syntax.FunDecl, name string, crossinline bool) (ok, nested bool) {
	others := shadowedUses(d, name)
	invoked := maps.Clone(others)
	ok = true
	// An argument, also of an operator's call, which inlineUsage reports
	// if the function doesn't inline it. Not of an operator's for a
	// crossinline parameter, whose callee forwardInlinable doesn't see.
	forwarded := func(a syntax.Expr) {
		if id, ok := a.(*syntax.Ident); ok && id.Name == name {
			invoked[id] = true
		}
	}
	var visit func(n any) bool
	visit = func(n any) bool {
		switch n := n.(type) {
		case *syntax.LocalFun, *syntax.LocalClass:
			if crossinline && mentions(n, name, others) {
				ok = false
			}
		case *syntax.Lambda:
			if crossinline && mentions(n, name, others) {
				nested = true
			}
		case *syntax.ObjectExpr:
			if crossinline && mentions(n, name, others) {
				// syntax.Inspect doesn't enter the class's members.
				nested = true
				syntax.InspectClass(n.Decl, visit)
			}
		}
		switch n := n.(type) {
		case *syntax.Call:
			if id := invokeCall(n, name); id != nil {
				invoked[id] = true // name.invoke(args)
			}
			switch f := n.Fun.(type) {
			case *syntax.Ident:
				invoked[f] = f.Name == name
			case *syntax.Member:
				if f.Name == name {
					invoked[nil] = true // the receiver form, x.name()
				}
			}
			for _, a := range n.Args {
				forwarded(a) // f(name)
			}
		case *syntax.Binary:
			if !crossinline {
				forwarded(n.X) // name in x
				forwarded(n.Y) // x + name
			}
		case *syntax.Assign:
			if !crossinline {
				forwarded(n.Value) // x += name, x[i] = name
			}
		case *syntax.Index:
			if !crossinline {
				for _, a := range n.Args {
					forwarded(a) // x[name]
				}
			}
		case *syntax.Ident:
			if n.Name == name && !invoked[n] {
				ok = false
			}
		case *syntax.CallableRef:
			ok = false
		}
		return ok
	}
	syntax.Inspect(d.Body, visit)
	if d.ExprBody != nil {
		syntax.Inspect(d.ExprBody, visit)
	}
	return ok, ok && nested
}

// shadowedUses returns the uses of name in the code of d that another
// variable of the name takes, one that a declaration in d's code
// declares around them: a local variable, a parameter of a lambda or of
// an object expression's member, or the variable of a for loop, a catch
// block or a when's subject. A call, name(args), isn't one, as it is the
// parameter's where the variable has no invoke, nor is a use in an
// object expression with a property of the name, before which K2 takes
// the parameter. Local functions and classes, which an inline function
// can't have, are left out.
func shadowedUses(d *syntax.FunDecl, name string) map[*syntax.Ident]bool {
	uses := map[*syntax.Ident]bool{}
	callees := map[*syntax.Ident]bool{}
	var mark func(n any) bool
	mark = func(n any) bool {
		switch n := n.(type) {
		case *syntax.Call:
			if id, ok := n.Fun.(*syntax.Ident); ok {
				callees[id] = true
			}
		case *syntax.Ident:
			if n.Name == name && !callees[n] {
				uses[n] = true
			}
		case *syntax.ObjectExpr:
			syntax.InspectClass(n.Decl, mark)
		}
		return true
	}
	fun := func(params []*syntax.Param, body *syntax.Block, expr syntax.Expr) {
		if slices.ContainsFunc(params, func(p *syntax.Param) bool { return p.Name == name }) {
			syntax.Inspect(body, mark)
			if expr != nil {
				syntax.Inspect(expr, mark)
			}
		}
	}
	var visit func(n any) bool
	var class func(cd *syntax.ClassDecl)
	class = func(cd *syntax.ClassDecl) {
		for _, m := range cd.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				fun(m.Params, m.Body, m.ExprBody)
			case *syntax.PropDecl:
				if m.Setter != nil {
					fun(m.Setter.Params, m.Setter.Body, m.Setter.ExprBody)
				}
			case *syntax.SecondaryCtor:
				fun(m.Params, m.Body, nil)
			case *syntax.ClassDecl:
				class(m)
			}
		}
		syntax.InspectClass(cd, visit)
	}
	visit = func(n any) bool {
		switch n := n.(type) {
		case *syntax.Block:
			for i, st := range n.Stmts {
				if declaresVar(st, name) {
					for _, after := range n.Stmts[i+1:] {
						syntax.Inspect(after, mark)
					}
					break
				}
			}
		case *syntax.While:
			// The condition of a do-while loop is in its body's scope.
			if n.Do && n.Body != nil && slices.ContainsFunc(n.Body.Stmts, func(st syntax.Stmt) bool { return declaresVar(st, name) }) {
				syntax.Inspect(n.Cond, mark)
			}
		case *syntax.For:
			if n.Var == name || slices.Contains(n.Names, name) {
				syntax.Inspect(n.Body, mark)
			}
		case *syntax.Try:
			for _, cb := range n.Catches {
				if cb.Name == name {
					syntax.Inspect(cb.Body, mark)
				}
			}
		case *syntax.When:
			if n.SubjVar == name {
				for _, b := range n.Branches {
					for _, cond := range b.Conds {
						if cond.X != nil {
							syntax.Inspect(cond.X, mark)
						}
					}
					if b.Guard != nil {
						syntax.Inspect(b.Guard, mark)
					}
					syntax.Inspect(b.Body, mark)
				}
			}
		case *syntax.Lambda:
			if slices.ContainsFunc(n.Params, func(p *syntax.LambdaParam) bool { return p.Name == name || slices.Contains(p.Names, name) }) {
				syntax.Inspect(n.Body, mark)
			}
		case *syntax.ObjectExpr:
			class(n.Decl)
		}
		return true
	}
	inspectInline(d, visit)
	return uses
}

// declaresVar reports whether statement st declares a local variable
// name.
func declaresVar(st syntax.Stmt, name string) bool {
	switch st := st.(type) {
	case *syntax.VarStmt:
		return st.Name == name && !st.Unnamed
	case *syntax.Destructure:
		return slices.Contains(st.Names, name)
	}
	return false
}

// mentions reports whether name occurs in node as an identifier or the
// name of a member call, also in the members of the object expressions
// and local classes in it, but for the uses of another variable, others.
func mentions(node any, name string, others map[*syntax.Ident]bool) bool {
	found := false
	var visit func(n any) bool
	visit = func(n any) bool {
		switch n := n.(type) {
		case *syntax.Ident:
			found = found || n.Name == name && !others[n]
		case *syntax.Member:
			found = found || n.Name == name
		case *syntax.ObjectExpr:
			syntax.InspectClass(n.Decl, visit)
		case *syntax.LocalClass:
			syntax.InspectClass(n.Decl, visit)
		}
		return !found
	}
	syntax.Inspect(node, visit)
	return found
}

// sourceInlineCall marks the lambdas that a call of the program's inline
// function d inlines, and records whether non-local jumps can leave them.
func (c *Checker) sourceInlineCall(x *syntax.Call, cl *callee, d *syntax.FunDecl) {
	if c.state.fn == cl.f {
		c.errorf(x.P, "RECURSION_IN_INLINE", "inline function '%s' cannot be recursive", d.Name)
		return
	}
	c.recordInlineCall(x, cl)
	for k, a := range x.Args {
		l, ok := a.(*syntax.Lambda)
		i := cl.paramIndex(k)
		if !ok || i < 0 || i >= len(d.Inlinable) {
			continue
		}
		// A callable reference, whose bound receiver the call evaluates,
		// is passed as an object to a parameter that nested code invokes.
		if !d.Inlinable[i] || l.Ref != nil && i < len(d.CopiedNested) && d.CopiedNested[i] {
			c.markFrontInline(l, inlineParam(cl.f, i), d.Params[i].Crossinline)
			continue
		}
		c.markSourceInline(l, cl.f, d, i)
	}
}

// markSourceInline marks lambda l, passed for parameter i of f, one of
// the program's inline functions whose declaration is d, as inlined, its
// body d.Inlinable says it is.
func (c *Checker) markSourceInline(l *syntax.Lambda, f *types.FunSym, d *syntax.FunDecl, i int) {
	l.Inline = true
	l.Copied = i >= 0 && i < len(d.CopiedNested) && d.CopiedNested[i]
	j := c.jumps[l]
	j.callee, j.composable, j.suspends = f.Name, f.Composable, f.Suspend
	j.crossinline = j.crossinline || d.Params[i].Crossinline
	l.Crossinline = j.crossinline
	c.jumps[l] = j
}

// markFrontInline marks lambda l, passed for a parameter of an inline
// function that kc's backend doesn't inline it into, as kotlinc's frontend
// takes it: inlined if the parameter, inline when inline is set, isn't
// crossinline.
func (c *Checker) markFrontInline(l *syntax.Lambda, inline, crossinline bool) {
	if !inline || crossinline {
		return
	}
	j := c.jumps[l]
	j.frontOnly = true
	c.jumps[l] = j
}

// inlineCode is code that a copy of an inline function contains: its
// body (param -1) or the default value of a parameter.
type inlineCode struct {
	f     *types.FunSym
	param int
}

// inlineCall is a call, at p, in code of one of the program's inline
// functions, of another, whose copy contains callee's body and the
// default values of the parameters the call omits.
type inlineCall struct {
	from   inlineCode
	callee *types.FunSym
	omits  []int
	p      syntax.Pos
}

// recordInlineCall records a call x of the program's inline function
// cl.f, if it is in the code of another.
func (c *Checker) recordInlineCall(x *syntax.Call, cl *callee) {
	from := inlineCode{c.state.fn, -1}
	if from.f == nil {
		from = inlineCode{c.state.defaultsOf, c.state.defaultParam}
	}
	if syntax.SourceInline(from.f) == nil {
		return
	}
	used := map[int]bool{}
	for k := range x.Args {
		used[cl.paramIndex(k)] = true
	}
	ic := inlineCall{from: from, callee: cl.f, p: x.P}
	for j, p := range cl.f.Params {
		if !used[j] && p.Default {
			ic.omits = append(ic.omits, j)
		}
	}
	c.inlineCalls = append(c.inlineCalls, ic)
}

// inlineCycles reports the file's calls among inline functions whose
// copies would contain themselves, which code generation would copy
// forever: inline fun foo(x: Int = bar()), inline fun bar(x: Int = foo()).
func (c *Checker) inlineCycles() {
	calls := map[inlineCode][]inlineCode{}
	for _, ic := range c.inlineCalls {
		calls[ic.from] = append(calls[ic.from], ic.targets()...)
	}
	reaches := func(from []inlineCode, to inlineCode) bool {
		seen := map[inlineCode]bool{}
		for work := from; len(work) > 0; {
			n := work[len(work)-1]
			work = work[:len(work)-1]
			if n == to {
				return true
			}
			if !seen[n] {
				seen[n] = true
				work = append(work, calls[n]...)
			}
		}
		return false
	}
	reported := map[syntax.Pos]bool{}
	for _, ic := range c.inlineCalls {
		if !reported[ic.p] && reaches(ic.targets(), ic.from) {
			reported[ic.p] = true
			c.errorf(ic.p, "INLINE_CALL_CYCLE", "the call of '%s' is a part of an inline call cycle", ic.callee.Name)
		}
	}
}

// targets returns the code a call's copy contains.
func (ic *inlineCall) targets() []inlineCode {
	out := []inlineCode{{ic.callee, -1}}
	for _, j := range ic.omits {
		out = append(out, inlineCode{ic.callee, j})
	}
	return out
}

// hasReified reports whether f has reified type parameters.
func hasReified(f *types.FunSym) bool {
	for _, tp := range f.TypeParams {
		if tp.Reified {
			return true
		}
	}
	return false
}

// reifiedArgs records the type arguments of a call x of f, which has
// reified type parameters: they must be known when the program runs, so
// not type parameters, which are erased, unless reified in turn. Those
// of an implicit invoke, tp(), are the value's, at it, as in K2.
func (c *Checker) reifiedArgs(x *syntax.Call, f *types.FunSym, sub types.Subst, s *system) {
	p := x.P
	if m, ok := x.Fun.(*syntax.Member); ok && x.Operator && m.Name == "invoke" {
		if ch, implicit := m.X.(*syntax.Checked); implicit {
			// Its start, h.p's name for h.p().
			p = syntax.StartPos(ch.X)
			if q, ok := ch.X.(*syntax.Member); ok && !q.Paren {
				p = q.P
			}
		}
	}
	x.Reified = c.reifiedTypes(p, f, sub, s, x.TypeArgs)
	if _, ok := f.Decl.(*syntax.FunDecl); ok && slices.ContainsFunc(x.Reified, hasSuspendFunc) {
		c.suspendReified = append(c.suspendReified, x)
	}
	c.serializerOf(x, f)
	c.reifiedSerializers(x, f)
}

// reifiedProp records the type arguments of a read x of an extension
// property whose getter g has reified type parameters, as reifiedArgs.
func (c *Checker) reifiedProp(x *syntax.Member, g *types.FunSym, sub types.Subst, s *system) {
	x.Reified = c.reifiedTypes(x.P, g, sub, s, nil)
}

// reifiedTypes returns the type arguments of f in a call or read at pos,
// whose written type arguments are written, and checks those of reified
// type parameters.
func (c *Checker) reifiedTypes(pos syntax.Pos, f *types.FunSym, sub types.Subst, s *system, written []*syntax.TypeArg) []types.Type {
	ts := make([]types.Type, len(f.TypeParams))
	for i, tp := range f.TypeParams {
		t := s.final(sub.Apply(types.ParamType(tp)))
		ts[i] = t
		switch {
		case tp.Reified && len(written) == len(f.TypeParams) && written[i].Type != nil && written[i].Type.And != nil:
			c.errorf(written[i].P, "DEFINITELY_NON_NULLABLE_AS_REIFIED", "cannot use definitely-non-nullable type as a reified type argument")
		case tp.Reified && (t.IsUnion() || t.K == types.Class && t.C == c.u.nonError && t.C != nil):
			// A union type, String | E, or NonError has no class.
			c.errorf(pos, "REIFIED_TYPE_FORBIDDEN_SUBSTITUTION", "cannot use '%s' as reified type parameter", t)
		case tp.Reified && t.IsParam() && !t.Param().Reified && c.reifiedDeprecated(pos, tp.Name, t):
		case tp.Reified && c.reifiedIntersection(pos, tp.Name, t):
		case tp.Reified && t.IsParam() && !t.Param().Reified:
			c.errorf(pos, "TYPE_PARAMETER_AS_REIFIED", "cannot use '%s' as reified type parameter", t.Param().Name)
		case tp.Reified && erasedArrayElem(t) != nil:
			p := pos
			if len(written) == len(f.TypeParams) {
				p = written[i].P
			}
			c.errorf(p, "TYPE_PARAMETER_AS_REIFIED_ARRAY_ERROR", "cannot use an array of type parameter '%s' as a reified type argument", erasedArrayElem(t).Name)
		case tp.Reified && s != nil && s.captured(sub[tp]):
			c.errorf(pos, "REIFIED_TYPE_FORBIDDEN_SUBSTITUTION", "cannot use captured type as reified type parameter")
		case tp.Reified && t.K == types.Nothing && !t.N:
			// Nothing has no class; Nothing? is Void's.
			c.errorf(pos, "REIFIED_TYPE_FORBIDDEN_SUBSTITUTION", "cannot use 'Nothing' as reified type parameter")
		}
	}
	if f.Builtin == types.TypeOf && hasSuspendFunc(ts[0]) {
		// kotlin.reflect has no KType of a suspend function type.
		c.errorf(pos, "TYPEOF_SUSPEND_TYPE", "suspend function types can't be used in 'typeOf'")
	}
	// Kotlin 2.5 (JvmSupportRecursiveTypeOf) builds the KTypeParameters
	// of type parameters with recursive bounds, T : Comparable<T>, as
	// well: no TYPEOF_NON_REIFIED_TYPE_PARAMETER_WITH_RECURSIVE_BOUND.
	return ts
}

// reifiedDeprecated warns of t, a type parameter or an intersection
// inferred for reified type parameter tp, if it is definitely non-null
// or flexible, T & Any or (A & B)!, and reports whether it did: K2 checks
// what is inside such a type as a deprecation warning until Kotlin 2.6
// (ReportReificationProblemsInDnnAndFlexible).
func (c *Checker) reifiedDeprecated(pos syntax.Pos, tp string, t types.Type) bool {
	if !t.D && !t.P {
		return false
	}
	const later = ". This will become an error in language version 2.6. See: https://youtrack.jetbrains.com/issue/KTLC-399"
	if t.IsIntersection() {
		var names []string
		for _, b := range t.Param().Bounds {
			names = append(names, "'"+b.String()+"'")
		}
		c.warnf(pos, "TYPE_INTERSECTION_AS_REIFIED_DEPRECATION_WARNING", "type argument for reified type parameter '%s' was inferred to the intersection of [%s]. Reification of an intersection type results in the common supertype being used. This may lead to subtle issues and an explicit type argument is encouraged"+later, tp, strings.Join(names, " & "))
		return true
	}
	c.warnf(pos, "TYPE_PARAMETER_AS_REIFIED_DEPRECATION_WARNING", "cannot use '%s' as reified type parameter. Use a class instead"+later, t.Param().Name)
	return true
}

// generatedDataMember reports whether f is a member that the compiler
// gives a data class of the program: copy or a componentN.
func generatedDataMember(f *types.FunSym) bool {
	return f.Decl == nil && f.Owner != nil && f.Owner.Data && f.Owner.Decl != nil && (f.Name == "copy" || strings.HasPrefix(f.Name, "component"))
}

// publicInline checks the body of an inline function that is public API,
// public or protected in a public class: its copies are compiled into
// other code, which can't use the private and internal declarations the
// body would, as kotlinc requires. @PublishedApi internal ones it can.
func (c *Checker) publicInline(d *syntax.FunDecl, cls *types.ClassSym) {
	if !publicAPIInline(d, cls) {
		return // nor a member of a local class or an object expression
	}
	report := func(p syntax.Pos, what, name string, m *syntax.Modifiers) {
		if m == nil || m.PublishedAPI() != nil {
			return
		}
		if m.Visibility == syntax.Private || m.Visibility == syntax.Internal {
			diag := "NON_PUBLIC_CALL_FROM_PUBLIC_INLINE"
			if (what == "function" || what == "property") && m.Inline {
				diag = "NON_PUBLIC_INLINE_CALL_FROM_PUBLIC_INLINE"
			}
			c.errorf(p, diag, "public-API inline function cannot access non-public-API %s '%s'", what, name)
		}
	}
	// companion checks a use at p of object k as a value by name: a
	// companion object that isn't public API, named as itself or by its
	// class (Companion, C3, typealias C3TA = C3), as kotlinc's
	// FirInlineBodyResolvedQualifierChecker; not by a typealias of the
	// companion itself.
	companion := func(p syntax.Pos, name string, k *types.ClassSym) {
		if k.Outer == nil || k.Outer.Companion != k || publicAPIClass(k) {
			return
		}
		if _, ok := k.Decl.(*syntax.ClassDecl); !ok {
			return
		}
		simple := func(k *types.ClassSym) string {
			n := k.DisplayName()
			return n[strings.LastIndexByte(n, '.')+1:]
		}
		if name != simple(k) && name != simple(k.Outer) && c.findClass(name) != k.Outer {
			return
		}
		c.errorf(p, "NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "public-API inline function cannot access non-public-API companion object '%s'", simple(k))
	}
	// prop checks a use at p of property v, which mustn't be private or
	// internal, nor a member of a class that isn't public API.
	prop := func(p syntax.Pos, v *types.VarSym) {
		if v.Owner != nil && localType(types.ClassType(v.Owner)) {
			return
		}
		m := varModifiers(v)
		if d, ok := v.Decl.(*syntax.PropDecl); ok && (d.InlineGetter || d.InlineSetter) {
			// One with an inline accessor is an inline call too.
			inl := *m
			inl.Inline = true
			m = &inl
		}
		report(p, "property", v.Name, m)
		if v.Owner == nil || c.hasErrorAt(p, "public-API inline") {
			return
		}
		if _, ok := v.Owner.Decl.(*syntax.ClassDecl); ok && !publicAPIClass(v.Owner) {
			diag := "NON_PUBLIC_CALL_FROM_PUBLIC_INLINE"
			if m := varModifiers(v); m != nil && m.Inline {
				diag = "NON_PUBLIC_INLINE_CALL_FROM_PUBLIC_INLINE"
			}
			c.errorf(p, diag, "public-API inline function cannot access non-public-API property '%s'", v.Name)
		}
	}
	// fun checks a call at p of function f, which mustn't be private or
	// internal, nor a member of a class that isn't public API. A call
	// that the tree has twice, as o[i] of o[i] += v, is reported once.
	reported := map[syntax.Pos]map[*types.FunSym]bool{}
	fun := func(p syntax.Pos, f *types.FunSym) {
		if f == nil {
			return
		}
		fd, ok := f.Decl.(*syntax.FunDecl)
		if !ok || fd == d || f.Owner != nil && localType(types.ClassType(f.Owner)) || reported[p][f] {
			return
		}
		if reported[p] == nil {
			reported[p] = map[*types.FunSym]bool{}
		}
		reported[p][f] = true
		n := len(c.errs)
		report(p, "function", f.Name, &fd.Modifiers)
		if f.Owner == nil || len(c.errs) > n {
			return
		}
		if _, ok := f.Owner.Decl.(*syntax.ClassDecl); ok && !publicAPIClass(f.Owner) {
			diag := "NON_PUBLIC_CALL_FROM_PUBLIC_INLINE"
			if fd.Modifiers.Inline {
				diag = "NON_PUBLIC_INLINE_CALL_FROM_PUBLIC_INLINE"
			}
			c.errorf(p, diag, "public-API inline function cannot access non-public-API function '%s'", f.Name)
		}
	}
	// generated checks a call or reference at p of f, a data class's
	// generated member: its copy() of its constructor's visibility, or
	// componentN of an internal or private property, which @PublishedApi
	// on either doesn't publish.
	generated := func(p syntax.Pos, f *types.FunSym) {
		if generatedDataMember(f) && (f.Private || f.Module != "") && !localType(types.ClassType(f.Owner)) {
			c.errorf(p, "NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "public-API inline function cannot access non-public-API function")
		}
	}
	// seen are the calls that callable references and destructuring
	// declarations make, which generated checks at their names.
	seen := map[*syntax.Call]bool{}
	var visit func(n any) bool
	visit = func(n any) bool {
		switch n := n.(type) {
		case *syntax.ObjectExpr:
			syntax.InspectClass(n.Decl, visit) // its class is copied too
			return false
		case *syntax.Lambda:
			if n.Ref != nil {
				if x := refCallOf(n); x != nil {
					generated(n.Ref.NameP, x.Sym)
					seen[x] = true
				}
			}
		case *syntax.Destructure:
			for _, s := range n.Stmts {
				if x, ok := s.Init.(*syntax.Call); ok {
					seen[x] = true
				}
			}
			// A data class's componentN of an internal or private
			// property, which @PublishedApi doesn't publish, of _ too:
			// at its name.
			if n.Form.NameBased() || len(n.Stmts) == 0 || n.Stmts[0].Sym == nil {
				break
			}
			cls := c.classOf(n.Stmts[0].Sym.Type)
			if cls == nil || localType(types.ClassType(cls)) {
				break
			}
			if _, ok := cls.Decl.(*syntax.ClassDecl); !ok {
				break
			}
			for i := range n.Names {
				name := fmt.Sprintf("component%d", i+1)
				for _, f := range cls.Methods[name] {
					if f.Decl == nil && f.Owner == cls && len(f.Params) == 0 && (f.Private || f.Module != "") {
						p := n.P
						if i < len(n.NamesP) {
							p = n.NamesP[i]
						}
						c.errorf(p, "NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "public-API inline function cannot access non-public-API function")
					}
				}
			}
		case *syntax.Ident:
			if v := n.Sym; v != nil && (v.Kind == types.Prop || v.Kind == types.Global) {
				prop(n.P, v)
			}
			if n.Object != nil {
				companion(n.P, n.Name, n.Object)
			}
		case *syntax.Member:
			if n.Object != nil {
				companion(n.P, n.Name, n.Object)
			}
			if v := n.Prop; v != nil && (v.Kind == types.Prop || v.Kind == types.Global) {
				prop(n.P, v)
			} else if g := n.Getter; v == nil && g != nil {
				// An extension property's getter.
				if pd := c.extPropOf(g); pd != nil && pd.Sym != nil {
					prop(n.P, pd.Sym)
				}
			}
		case *syntax.Call:
			if f := n.Sym; f != nil {
				if k := n.Ctor; k != nil {
					// A class that isn't public API, internal or private,
					// can't be constructed in other modules, nor can a
					// private or internal constructor be called there.
					cd, ok := k.Decl.(*syntax.ClassDecl)
					switch {
					case !ok || localType(types.ClassType(k)):
					case !publicAPIClass(k):
						c.errorf(n.P, "NON_PUBLIC_CALL_FROM_PUBLIC_INLINE", "public-API inline function cannot access non-public-API class '%s'", k.DisplayName())
					case f.Decl != nil && !cd.Enum:
						var m *syntax.Modifiers
						switch fd := f.Decl.(type) {
						case *syntax.ClassDecl:
							m = &fd.CtorMods
						case *syntax.SecondaryCtor:
							m = &fd.Modifiers
						}
						report(n.P, "constructor", cd.Name, m)
					}
				} else {
					if !seen[n] {
						generated(calleePos(n), f)
					}
					fun(n.P, f)
				}
			}
		// The calls of operator conventions, which the tree keeps beside
		// the expressions that make them: at the operator, as kotlinc.
		case *syntax.Binary:
			if n.Call != nil {
				fun(n.P, n.Call.Sym)
			}
		case *syntax.Unary:
			if n.Call != nil {
				fun(n.P, n.Call.Sym)
			}
		case *syntax.Index:
			if n.Call != nil {
				fun(syntax.StartPos(n), n.Call.Sym)
			}
		case *syntax.For:
			for _, f := range []*types.FunSym{n.Iter, n.HasNext, n.Next} {
				fun(n.Range.Pos(), f)
			}
		case *syntax.VarStmt:
			if n.Delegate != nil {
				for _, call := range []*syntax.Call{n.Get, n.Set} {
					if call != nil {
						fun(n.Delegate.Pos(), call.Sym)
					}
				}
			}
		case *syntax.When:
			for _, b := range n.Branches {
				for _, cond := range b.Conds {
					if cond.Call != nil {
						fun(cond.X.Pos(), cond.Call.Sym)
					}
				}
			}
		}
		return true
	}
	inspectInline(d, visit)
}

// varModifiers returns the modifiers of a property of the program, or nil.
// extPropOf returns the declaration in this file of the extension
// property whose getter is g, or nil.
func (c *Checker) extPropOf(g *types.FunSym) *syntax.PropDecl {
	gd, ok := g.Decl.(*syntax.FunDecl)
	if !ok || !g.Ext || gd.Property == "" {
		return nil
	}
	var find func(ds []syntax.Decl) *syntax.PropDecl
	find = func(ds []syntax.Decl) *syntax.PropDecl {
		for _, d := range ds {
			switch d := d.(type) {
			case *syntax.PropDecl:
				if d.Getter == gd {
					return d
				}
			case *syntax.ClassDecl:
				if pd := find(d.Members); pd != nil {
					return pd
				}
			}
		}
		return nil
	}
	return find(c.file.Decls)
}

func varModifiers(v *types.VarSym) *syntax.Modifiers {
	switch d := v.Decl.(type) {
	case *syntax.PropDecl:
		return &d.Modifiers
	case *syntax.CtorParam:
		return &d.Modifiers
	}
	return nil
}

// forwardedArgs checks the arguments of call x, of cl, that are inlined
// lambda parameters of the inline function the call is in: the callee
// must inline them too, as Kotlin requires of inline parameters, and
// kc's copies of the function then pass the lambda on.
func (c *Checker) forwardedArgs(x *syntax.Call, cl *callee) {
	d := syntax.SourceInline(c.state.fn)
	if d == nil {
		return
	}
	for k, a := range x.Args {
		id, ok := a.(*syntax.Ident)
		if !ok || id.Sym == nil || id.Sym.Kind != types.Param {
			continue
		}
		j := -1
		for i, p := range d.Params {
			if p.Sym == id.Sym && d.Inlinable[i] {
				j = i
			}
		}
		if j < 0 {
			continue
		}
		if inlineArg(x, k) == argNotInline {
			continue // inlineUsage reports it
		}
		i := cl.paramIndex(k)
		if cl.f.Builtin == types.ArrayInit && i == 1 {
			continue // an array constructor's init is inlined
		}
		if sd := syntax.SourceInline(cl.f); sd != nil {
			if i < len(sd.Inlinable) && sd.Inlinable[i] {
				continue
			}
		} else if b, err := inlineBody(cl.f, cl.omitted(len(x.Args)) > 0); err == nil && b != nil && inlinable(cl.f, b, i) {
			p := b.Params[jvmParam(cl.f, b, i)]
			uncopied := false
			for _, t := range p.InTry {
				uncopied = uncopied || t
			}
			if !uncopied {
				continue
			}
			c.unsupported(id.P, "non-local jump from a try", "passing inline parameter '%s' to '%s' isn't supported: kc doesn't copy its finally block", id.Name, cl.f.Name)
			continue
		}
		c.errorf(id.P, "USAGE_IS_NOT_INLINABLE", "illegal usage of inline-parameter '%s' in '%s': add 'noinline' modifier to the parameter declaration", id.Name, d.Name)
	}
}

// hasSuspendFunc reports whether t is or has as a type argument a suspend
// function type.
// typeOfSuspend reports the calls of the program's inline functions that
// pass a suspend function type for a reified type parameter that reaches
// typeOf, there or through other inline functions: f<suspend () -> Unit>()
// for inline fun <reified X> f() = typeOf<List<X>>(), as kotlinc's
// backend does (TYPEOF_SUSPEND_TYPE). The bodies are all checked.
func (c *Checker) typeOfSuspend() {
	for _, x := range c.suspendReified {
		for i, t := range x.Reified {
			if i < len(x.Sym.TypeParams) && x.Sym.TypeParams[i].Reified && hasSuspendFunc(t) && reachesTypeOf(x.Sym, x.Sym.TypeParams[i], map[*types.TypeParamSym]bool{}) {
				c.errorf(x.P, "TYPEOF_SUSPEND_TYPE", "suspend function types can't be used in 'typeOf'")
				break
			}
		}
	}
}

// reachesTypeOf reports whether the program's inline function f passes
// its reified type parameter tp to typeOf, or to another such parameter
// that does.
func reachesTypeOf(f *types.FunSym, tp *types.TypeParamSym, seen map[*types.TypeParamSym]bool) bool {
	d, ok := f.Decl.(*syntax.FunDecl)
	if !ok || seen[tp] {
		return false
	}
	seen[tp] = true
	found := false
	visit := func(n any) bool {
		x, ok := n.(*syntax.Call)
		if found || !ok || x.Sym == nil {
			return !found
		}
		for j, t := range x.Reified {
			if j >= len(x.Sym.TypeParams) || !mentionsParam(t, tp) {
				continue
			}
			if x.Sym.Builtin == types.TypeOf || x.Sym.TypeParams[j].Reified && reachesTypeOf(x.Sym, x.Sym.TypeParams[j], seen) {
				found = true
				return false
			}
		}
		return true
	}
	if d.Body != nil {
		syntax.Inspect(d.Body, visit)
	}
	if d.ExprBody != nil {
		syntax.Inspect(d.ExprBody, visit)
	}
	return found
}

func hasSuspendFunc(t types.Type) bool {
	if t.IsSuspendFunc() {
		return true
	}
	if t.K == types.Class && t.A != nil {
		for _, a := range t.A.List {
			if a.V != types.Star && hasSuspendFunc(a.T) {
				return true
			}
		}
	}
	return false
}

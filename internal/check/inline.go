package check

import (
	"maps"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/inline"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// inlineCall loads the body of the inline function a call resolves to, the
// first time a call does, and marks the lambda arguments that are inlined
// with it. It runs before the lambdas are checked. Code generation copies
// the body into the caller. An inline-only function whose body kc can't
// copy can't be called; a public one is called instead. It marks the
// lambdas the function calls exactly once too.
func (c *Checker) inlineCall(x *syntax.Call, cl *callee) {
	var lambdas []*syntax.Lambda
	for k, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok {
			i := cl.paramIndex(k)
			l.Once = i >= 0 && i < len(cl.f.Once) && cl.f.Once[i]
			l.AtMostOnce = i >= 0 && i < len(cl.f.AtMostOnce) && cl.f.AtMostOnce[i]
			l.AtLeastOnce = i >= 0 && i < len(cl.f.AtLeastOnce) && cl.f.AtLeastOnce[i]
			l.InPlace = i >= 0 && i < len(cl.f.InPlace) && cl.f.InPlace[i]
			l.InlineArg = inlineParam(cl.f, i)
			lambdas = append(lambdas, l)
		}
	}
	if len(lambdas) > 1 && c.hasVars() {
		c.siblings(lambdas)
	}
	c.forwardedArgs(x, cl)
	if cl.f.Builtin == types.SuspendIntrinsic {
		// Its lambda is generated in the caller, but can't suspend it.
		for _, a := range x.Args {
			if l, ok := a.(*syntax.Lambda); ok {
				l.Inline = true
				j := c.jumps[l]
				j.callee, j.crossinline, j.suspends = cl.f.Name, true, true
				l.Crossinline = true
				c.jumps[l] = j
			}
		}
		return
	}
	if cl.f.Builtin == types.ComposeKey {
		c.composeKey(x, cl)
		return
	}
	if d := syntax.SourceInline(cl.f); d != nil {
		c.sourceInlineCall(x, cl, d)
		return
	}
	// A composable takes the mask of the omitted arguments itself.
	b, err := inlineBody(cl.f, cl.omitted(len(x.Args)) > 0 && !cl.f.Composable)
	if err != nil {
		c.unsupported(x.P, "inline-only call", "can't inline '%s': %v", cl.f.Name, err)
		return
	}
	if b == nil {
		return
	}
	if c.ctorArgs && b.HasHandlers() {
		// Its handlers would start with an empty stack, without the
		// object under construction.
		c.unsupported(x.P, "try in constructor argument", "'%s' can't be an argument of a constructor call: its inlined body has exception handlers", cl.f.Name)
	}
	// The parameters of the body that get lambdas, which a template's
	// copy may inline together.
	lits := map[int]bool{}
	for k, a := range x.Args {
		if _, ok := a.(*syntax.Lambda); ok {
			lits[jvmParam(cl.f, b, cl.paramIndex(k))] = true
		}
	}
	for k, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok {
			c.markInline(l, cl.f, b, cl.paramIndex(k), lits)
		}
	}
}

// inlineParam reports whether f is an inline function that inlines the
// lambdas passed for its parameter i, as kotlinc does: a parameter of a
// function type that isn't noinline.
func inlineParam(f *types.FunSym, i int) bool {
	if i < 0 || i >= len(f.Params) {
		return false
	}
	if p := f.Params[i]; p.Vararg || p.Type.N || !p.Type.Flex().IsFunc() {
		return false
	}
	if d, ok := f.Decl.(*syntax.FunDecl); ok {
		return d.Inline && i < len(d.Params) && !d.Params[i].Noinline
	}
	return f.Declared != nil && i < len(f.Declared.Noinline) && !f.Declared.Noinline[i]
}

// siblings records the locals that each of the lambdas passed to a call
// assigns for the others, which it may run in any order.
func (c *Checker) siblings(lambdas []*syntax.Lambda) {
	for _, l := range lambdas {
		for _, o := range lambdas {
			if o == l {
				continue
			}
			for name := range assignedNames(o) {
				if c.siblingAssigns == nil {
					c.siblingAssigns = map[*syntax.Lambda]map[string]bool{}
				}
				if c.siblingAssigns[l] == nil {
					c.siblingAssigns[l] = map[string]bool{}
				}
				c.siblingAssigns[l][name] = true
			}
		}
	}
}

// markInline marks a lambda passed for f's parameter i inlined if f's body
// b only invokes the parameter, or passes it to templates whose copies
// inline it, and records whether non-local jumps can leave it. lits are
// the body's parameters that the call passes lambdas.
func (c *Checker) markInline(l *syntax.Lambda, f *types.FunSym, b *inline.Body, i int, lits map[int]bool) {
	l.Inline = inlinable(f, b, i)
	if !l.Inline && intoTemplate(f, b, i, lits) {
		// Copied into a class's methods, which run later: its captures
		// are recorded, and the vars it assigns shared, as a closure's.
		l.Inline, l.Template, l.Copied, l.Crossinline = true, true, true, true
		j := c.jumps[l]
		j.callee, j.crossinline = f.Name, true
		c.jumps[l] = j
		return
	}
	if !l.Inline {
		c.markFrontInline(l, inlineParam(f, i), i >= 0 && i < len(f.Inline.Crossinline) && f.Inline.Crossinline[i])
		return
	}
	j := c.jumps[l]
	j.callee, j.composable, j.suspends = f.Name, f.Composable, f.Suspend
	// As K2's, a critical section is synchronized's lambda or
	// kotlin.concurrent's withLock's, which holds a lock and not a monitor.
	j.critical = f.Name == "synchronized" || f.Name == "withLock" && strings.HasPrefix(f.Facade, "kotlin/concurrent/")
	j.crossinline = j.crossinline || f.Inline.Crossinline[i]
	l.Crossinline = j.crossinline
	bp := b.Params[jvmParam(f, b, i)]
	for _, t := range bp.InTry {
		j.inTry = j.inTry || t
	}
	j.inMonitor = bp.InMonitor
	c.jumps[l] = j
}

// jvmParam returns the index of f's parameter i in its body b, where an
// extension's receiver comes first, after a member's dispatch receiver,
// or a value class's value, which its -impl method takes first.
func jvmParam(f *types.FunSym, b *inline.Body, i int) int {
	if f.Ext {
		i++
	}
	if f.Impl {
		i++
	}
	if b.This {
		i++
	}
	return i
}

// inlineBody returns the body that a call of f copies: its own, or with
// omitted arguments its name$default method's. It returns nil if the call
// isn't inlined: f isn't inline, or it is a public inline function whose
// body kc can't copy, which is called instead.
func inlineBody(f *types.FunSym, omitted bool) (*inline.Body, error) {
	in := f.Inline
	if in == nil {
		return nil, nil
	}
	var b *inline.Body
	var err error
	if omitted {
		b, err = in.Defaults(types.DefaultBits(f))
	} else {
		b, err = in.Body()
	}
	if err != nil && !in.Private {
		return nil, nil
	}
	return b, err
}

// inlinable reports whether a lambda passed for f's parameter i is inlined
// with f's body b: the body only invokes the parameter, which isn't
// noinline.
func inlinable(f *types.FunSym, b *inline.Body, i int) bool {
	j := jvmParam(f, b, i)
	if j >= len(b.Params) || i >= len(f.Inline.Noinline) {
		return false
	}
	return b.Params[j].Inlinable && !f.Inline.Noinline[i]
}

// intoTemplate reports whether a lambda passed for f's crossinline
// parameter i is inlined into the copies of the templates f's body b
// passes it to: each gets a lambda for each of its parameters' (lits).
func intoTemplate(f *types.FunSym, b *inline.Body, i int, lits map[int]bool) bool {
	j := jvmParam(f, b, i)
	if j >= len(b.Params) || i >= len(f.Inline.Noinline) || f.Inline.Noinline[i] || !f.Inline.Crossinline[i] || !b.Params[j].IntoTemplate {
		return false
	}
	for _, r := range b.Regens {
		if !slices.Contains(slices.Collect(maps.Values(r.Args)), j) {
			continue
		}
		for _, p := range r.Args {
			if !lits[p] {
				return false
			}
		}
	}
	return true
}

// paramIndex returns the index of the parameter argument i is passed to.
func (cl *callee) paramIndex(i int) int {
	if cl.amap == nil {
		return i
	}
	return cl.amap[i]
}

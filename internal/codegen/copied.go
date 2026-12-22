package codegen

import (
	"slices"
	"strconv"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// A lambda inlined for a crossinline parameter that the inline function
// invokes in a nested lambda or object expression (see
// FunDecl.CopiedNested) is copied into those, as kotlinc copies it: no
// object is created for it. Where the copy creates the nested lambda or
// object, that captures what the lambda captures (Lambda.Copied records
// it), and the this of the lambda's code, in place of the parameter; in
// its method's or class's code, gen.copied are the copies it is in, so
// that an invoke of the parameter generates the lambda's body there,
// reading the captures (see invokeInlined).

// copiedThis is the name of the capture that holds the this of a copied
// lambda's code, as kotlinc names the field of a regenerated object's
// class that holds it.
const copiedThis = "this$0"

// copyLambdas prepares the copy of inline function d, whose inlined
// lambdas are lambdas (those forwarded from other copies by owners), for
// the lambdas its nested code invokes: the lambdas and object expressions
// of d that capture their parameters capture what each lambda captures
// instead, until the function it returns restores them. A lambda whose
// parameter a nested class captures that the copy can't copy, as a
// suspend lambda's or an object expression's class with classes of its
// own, is created as a function object for the parameter, as kc's
// lambdas are, and isn't inlined.
func (g *gen) copyLambdas(d *syntax.FunDecl, lambdas map[*types.VarSym]*syntax.Lambda, owners map[*syntax.Lambda]*srcInline) func() {
	frames := map[*types.VarSym][]*types.VarSym{}
	var undo []func()
	for i, p := range d.Params {
		if i >= len(d.CopiedNested) || !d.CopiedNested[i] || p.Sym == nil {
			continue
		}
		v := p.Sym
		l := lambdas[v]
		if l == nil {
			continue // a function value, in the parameter's local
		}
		// The code the lambda is in: the caller's, or the caller's of
		// the copy that forwarded it.
		decl := g.srcInl
		if o := owners[l]; o != nil {
			decl = o.outer
		}
		thisCls := g.thisClassIn(decl)
		if !l.Copied || l.Composable || !g.copyable(d, v) || l.This && (thisCls == nil || thisCls.Value) {
			g.materialize(d, v, l, decl)
			delete(lambdas, v)
			continue
		}
		frame := slices.Clone(l.Captures)
		if l.This {
			tv := g.shared.copyThis[l]
			if tv == nil {
				tv = &types.VarSym{Name: copiedThis, Type: thisCls.This(), Kind: types.Param}
				saved := g.srcInl
				g.srcInl = decl
				g.loadThis()
				g.srcInl = saved
				slot := g.code.AllocLocal(desc(tv.Type))
				g.code.Local(cf.ASTORE, slot)
				g.setSlot(tv, slot)
				if g.shared.copyThis == nil {
					g.shared.copyThis = map[*syntax.Lambda]*types.VarSym{}
				}
				g.shared.copyThis[l] = tv
				undo = append(undo, func() { delete(g.shared.copyThis, l) })
			}
			frame = append([]*types.VarSym{tv}, frame...)
		}
		frames[v] = frame
	}
	if len(frames) > 0 {
		undo = append(undo, recapture(d, frames)...)
	}
	return func() {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}
}

// thisClassIn returns the class of this in the code of the copies decl,
// as thisClass does.
func (g *gen) thisClassIn(decl []*srcInline) *types.ClassSym {
	saved := g.srcInl
	g.srcInl = decl
	defer func() { g.srcInl = saved }()
	return g.thisClass()
}

// materialize creates the object of lambda l, in the code of the copies
// decl, as a lambda that isn't inlined, for parameter v of the copy of d
// being generated, whose local then holds it. A suspend lambda, which
// the checker didn't give a class, gets one of the copy's, named as its
// objects' copies are (see nameObjects).
func (g *gen) materialize(d *syntax.FunDecl, v *types.VarSym, l *syntax.Lambda, decl []*srcInline) {
	saved, inline, class, own := g.srcInl, l.Inline, l.Class, g.ownClass
	if l.Suspend && l.Class == "" {
		g.ownClass = l
		base := g.cls.Name + "$" + g.code.Name() + "$$inlined$" + d.Name
		for l.Class == "" || g.file.Named[l.Class] {
			g.shared.count[base]++
			l.Class = base + "$" + strconv.Itoa(g.shared.count[base])
		}
	}
	g.srcInl, l.Inline = decl, false
	g.lambda(l)
	g.srcInl, l.Inline, l.Class, g.ownClass = saved, inline, class, own
	g.setSlot(v, g.code.AllocLocal(desc(v.Type)))
	g.code.Local(cf.ASTORE, g.slot(v))
}

// copyable reports whether the copy of d being generated can copy the
// lambda inlined for its parameter v into the nested code that captures
// it: lambdas whose methods or classes each copy generates, and object
// expressions whose classes it copies (see nameObjects).
func (g *gen) copyable(d *syntax.FunDecl, v *types.VarSym) bool {
	ok := true
	var visit func(n any) bool
	visit = func(n any) bool {
		switch n := n.(type) {
		case *syntax.Lambda:
			if slices.Contains(n.Captures, v) && (n.Class != "" || n.SerialClass != "" || n.KFunClass != "" || n.Composable || n.Suspend) {
				ok = false
			}
		case *syntax.ObjectExpr:
			if cd := n.Decl; cd.Sym != nil {
				if slices.Contains(cd.Captures, v) && (g.shared.copies[cd.Sym] == nil || nestsClasses(cd)) {
					ok = false
				}
				syntax.InspectClass(cd, visit)
			}
		case *syntax.LocalClass, *syntax.LocalFun:
			ok = false
		}
		return ok
	}
	inspectFun(d, visit)
	return ok
}

// recapture replaces, in the captures of the lambdas and object
// expressions of d, the parameters in frames with what their frames
// hold, and returns the functions that restore them.
func recapture(d *syntax.FunDecl, frames map[*types.VarSym][]*types.VarSym) []func() {
	var undo []func()
	replace := func(caps *[]*types.VarSym) {
		old := *caps
		if !slices.ContainsFunc(old, func(v *types.VarSym) bool { _, ok := frames[v]; return ok }) {
			return
		}
		var out []*types.VarSym
		for _, v := range old {
			vs := []*types.VarSym{v}
			if f, ok := frames[v]; ok {
				vs = f
			}
			for _, w := range vs {
				if !slices.Contains(out, w) {
					out = append(out, w)
				}
			}
		}
		*caps = out
		undo = append(undo, func() { *caps = old })
	}
	var visit func(n any) bool
	visit = func(n any) bool {
		switch n := n.(type) {
		case *syntax.Lambda:
			replace(&n.Captures)
		case *syntax.ObjectExpr:
			if n.Decl.Sym != nil {
				replace(&n.Decl.Captures)
				syntax.InspectClass(n.Decl, visit)
			}
		}
		return true
	}
	inspectFun(d, visit)
	return undo
}

// inspectFun inspects the code of function d: its parameters' default
// values and its body.
func inspectFun(d *syntax.FunDecl, visit func(any) bool) {
	for _, p := range d.Params {
		if p.Default != nil {
			syntax.Inspect(p.Default, visit)
		}
	}
	if d.Body != nil {
		syntax.Inspect(d.Body, visit)
	}
	if d.ExprBody != nil {
		syntax.Inspect(d.ExprBody, visit)
	}
}

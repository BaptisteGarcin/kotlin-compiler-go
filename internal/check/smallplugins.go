package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The sam-with-receiver plugin gives a lambda converted to an interface
// that has one of its annotations the first parameter of the interface's
// method as its receiver: Gradle's Action<Task> { doLast() }. The
// assignment plugin makes an assignment x = v to a val whose class, or a
// supertype of it, has one of its annotations the call x.assign(v):
// Gradle's Property<T>. The kotlin-dsl plugin of Gradle uses both.

// annotatedClasses tells the classes with one of a plugin's annotations.
type annotatedClasses struct {
	m *pluginMatcher
	// source are the program's classes but local ones, computed before
	// the files are checked, in parallel.
	source map[*types.ClassSym]bool
}

// newAnnotatedClasses returns the classes annotated with the annotations
// with these qualified names, or nil without any. The supertypes and the
// imports of the files are resolved.
func newAnnotatedClasses(names []string, checkers []*Checker) *annotatedClasses {
	m := newPluginMatcher(names, checkers)
	if m == nil {
		return nil
	}
	a := &annotatedClasses{m: m, source: map[*types.ClassSym]bool{}}
	for cls, d := range m.decls {
		a.source[cls] = a.direct(d.c, cls)
	}
	return a
}

func (a *annotatedClasses) direct(c *Checker, cls *types.ClassSym) bool {
	return slices.ContainsFunc(a.m.annotationsOf(c, cls), func(k *types.ClassSym) bool {
		return a.m.names[strings.ReplaceAll(k.Name, "$", "/")]
	})
}

// has reports whether cls has one of the annotations itself. a may be nil.
func (a *annotatedClasses) has(c *Checker, cls *types.ClassSym) bool {
	if a == nil || cls == nil {
		return false
	}
	if v, ok := a.source[cls]; ok {
		return v
	}
	if v, ok := c.annotated[annotatedKey{a, cls}]; ok {
		return v
	}
	v := (&annotatedClasses{m: c.localMatcher(a.m)}).direct(c, cls)
	if c.annotated == nil {
		c.annotated = map[annotatedKey]bool{}
	}
	c.annotated[annotatedKey{a, cls}] = v
	return v
}

type annotatedKey struct {
	a   *annotatedClasses
	cls *types.ClassSym
}

// inherits reports whether cls or one of its supertypes has one.
func (a *annotatedClasses) inherits(c *Checker, cls *types.ClassSym) bool {
	if a == nil || cls == nil {
		return false
	}
	cls.Ensure()
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		found = found || a.has(c, s)
		return !found
	})
	return found || a.has(c, cls)
}

// assignCall makes assignment s, whose target is resolved and has type
// tt, a call of the target's assign if the assignment plugin does, and
// reports whether it did. n is how many errors there were before the
// target was resolved, whose own is then that it is a val.
func (c *Checker) assignCall(s *syntax.Assign, tt types.Type, n int) bool {
	t := tt.Flex().NonNull()
	if c.u.assignment == nil || s.Op != syntax.ASSIGN || t.K != types.Class || !valTarget(s.Target) || !c.u.assignment.inherits(c, t.C) {
		return false
	}
	c.errs = slices.DeleteFunc(c.errs, func(e *syntax.Error) bool {
		return e.Name == "VAL_REASSIGNMENT" && slices.Index(c.errs, e) >= n
	})
	before := len(c.errs)
	m := &syntax.Member{X: checked(s.Target, tt), Name: "assign"}
	m.P = s.P
	call := &syntax.Call{Fun: m, Args: []syntax.Expr{s.Value}}
	call.P = s.P
	rt := c.expr(call, noWant)
	switch {
	case len(c.errs) > before && (call.Sym == nil || slices.ContainsFunc(c.errs[before:], func(e *syntax.Error) bool {
		return e.Name == "ARGUMENT_TYPE_MISMATCH" && e.Pos == mismatchPos(s.Value)
	})):
		c.errorf(s.P, "NO_APPLICABLE_ASSIGN_METHOD", "no applicable 'assign' function found for '=' overload")
	case len(c.errs) == before && rt.K != types.Unit && rt.K != types.Invalid:
		c.errorf(s.P, "CALL_ERROR_ASSIGN_METHOD_SHOULD_RETURN_UNIT", "function 'assign' used for '=' overload must return 'Unit'")
	}
	s.Stmts = []syntax.Stmt{&syntax.ExprStmt{X: call}}
	return true
}

// valTarget reports whether x, resolved as the target of an assignment,
// is a property or a Java field that is a val.
func valTarget(x syntax.Expr) bool {
	val := func(v *types.VarSym) bool {
		switch v.Kind {
		case types.Prop, types.Global, types.Static, types.BackingField:
			return !v.Mutable
		}
		return false
	}
	switch x := x.(type) {
	case *syntax.Ident:
		return x.Sym != nil && val(x.Sym)
	case *syntax.Member:
		switch {
		case x.Field != nil:
			return !x.Field.Mutable
		case x.Prop != nil:
			return val(x.Prop)
		}
		return x.Getter != nil && x.Setter == nil
	}
	return false
}

// assignFun reports fun f, assign with one parameter, of a class whose
// assignments call it if it doesn't return Unit.
func (c *Checker) assignFun(f *syntax.FunDecl) {
	if c.u.assignment == nil || f.Name != "assign" || len(f.Params) != 1 || f.Sym == nil || f.Sym.Ret.K == types.Unit || f.Sym.Ret.K == types.Invalid {
		return
	}
	cls := f.Sym.Owner
	if f.Recv != nil {
		if t := f.Sym.Recv.Flex().NonNull(); t.K == types.Class {
			cls = t.C
		} else {
			cls = nil
		}
	}
	if !c.u.assignment.inherits(c, cls) {
		return
	}
	p := f.NameP
	if f.Ret != nil {
		p = f.Ret.P
	}
	c.errorf(p, "DECLARATION_ERROR_ASSIGN_METHOD_SHOULD_RETURN_UNIT", "function 'assign' used for '=' overload must return 'Unit'")
}

package check

import (
	"fmt"
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Delegated properties.
//
// The parser turns val x by d into a private property x$delegate = d and
// a property x whose getter calls x$delegate.getValue(this, ref), and for
// a var, whose setter calls x$delegate.setValue(this, ref, value): ref is
// x's KProperty, a PropRef. A local val x by d is a hidden local holding
// d; reading x calls getValue on it. The checker checks these like any
// code, then gives each PropRef its place in $$delegatedProperties.

// propRef checks a delegated property's KProperty, which is a
// KProperty<*>.
func (c *Checker) propRef(x *syntax.PropRef) types.Type {
	cls := c.u.ext.class("kotlin/reflect/KProperty")
	if cls == nil {
		c.errorf(x.P, "", "delegated properties need kotlin.reflect.KProperty: compile with the standard library")
		return types.InvalidType
	}
	return types.GenericType(cls, []types.Arg{{V: types.Star}})
}

// localDelegate checks a local delegated property, val x by d.
func (c *Checker) localDelegate(s *syntax.VarStmt) {
	c.localDelegates = true
	c.markDelegateRef(s.Delegate)
	ref := &syntax.PropRef{Name: s.Name, Mutable: s.Mutable, Index: -1}
	ref.P = s.P
	want := c.kpropDelegateWant(s.Delegate)
	var t types.Type
	if s.Type != nil {
		t = c.resolveType(s.Type)
		if want.K == types.Invalid {
			// var x: T? by mutableStateOf(null) is a MutableState<T?>.
			want = c.delegateExprWant(s.Delegate, t, types.NothingType.Nullable())
		}
	}
	var dt types.Type
	provided := noWant
	inferred := false
	if want.K == types.Invalid && (s.Type == nil || t.K != types.Invalid) {
		inferred = true
		// Without a type, getValue's thisRef, a Nothing?, still infers
		// the delegate's: T of a ReadOnlyProperty { _, p -> p }.
		null := types.NothingType.Nullable()
		dt, provided = c.inferDelegate(s.Delegate, t, null, null, s.Mutable)
	} else {
		dt = c.delegateValueOf(s.Delegate, want)
	}
	stubbed := false
	if st, ok := c.stubDelegateOp(dt, "provideDelegate", s.Delegate); ok {
		dt, stubbed = st, true
	} else if dt.K != types.Invalid {
		// The delegate is the result of its provideDelegate operator, if
		// it has one.
		null := &syntax.NullLit{}
		m := &syntax.Member{X: checked(s.Delegate, dt), Name: "provideDelegate"}
		call := &syntax.Call{Fun: m, Args: []syntax.Expr{null, ref}, Operator: true}
		null.P, m.P, call.P = s.P, s.P, s.P
		if c.providesDelegate(dt, call) {
			s.Delegate = call
			dt = c.providedDelegate(call, provided, inferred, s.Mutable, s.P)
		}
	}
	s.DelegateSym = &types.VarSym{Name: s.Name + "$delegate", Type: dt, Kind: types.Local, Decl: s}
	c.scope.declare(s.DelegateSym)
	id := &syntax.Ident{Name: s.DelegateSym.Name}
	null := &syntax.NullLit{}
	m := &syntax.Member{X: id, Name: "getValue"}
	s.Get = &syntax.Call{Fun: m, Args: []syntax.Expr{null, ref}, Operator: true}
	id.P, null.P, m.P, s.Get.P = s.P, s.P, s.P, s.P
	if st, ok := c.stubDelegateOp(dt, "getValue", s.Delegate); ok && s.Type == nil && !stubbed {
		n := len(c.errs)
		c.value(s.Get, noWant)
		c.errs = c.errs[:n] // the stub receiver's, which stubDelegateOp replaced
		t = st
	} else if s.Type != nil {
		c.assignable(c.value(s.Get, t), t, s.Delegate.Pos(), "DELEGATE_SPECIAL_FUNCTION_RETURN_TYPE_MISMATCH")
	} else {
		t = c.value(s.Get, noWant)
	}
	s.Sym = &types.VarSym{Name: s.Name, Type: t, Kind: types.Local, Mutable: s.Mutable, Decl: s, Delegate: s.DelegateSym}
	if s.Mutable && t.K != types.Invalid {
		// Assigning it calls setValue with the value, in a hidden local.
		s.ValueSym = &types.VarSym{Name: "<" + s.Name + "$value>", Type: t, Kind: types.Local}
		c.scope.declare(s.ValueSym)
		id := &syntax.Ident{Name: s.DelegateSym.Name}
		null := &syntax.NullLit{}
		v := &syntax.Ident{Name: s.ValueSym.Name}
		m := &syntax.Member{X: id, Name: "setValue"}
		s.Set = &syntax.Call{Fun: m, Args: []syntax.Expr{null, ref, v}, Operator: true}
		id.P, null.P, v.P, m.P, s.Set.P = s.P, s.P, s.P, s.P, s.P
		c.value(s.Set, noWant)
	}
	c.scope.shadow(s.Sym)
	if !c.scope.declare(s.Sym) {
		c.errorf(s.P, "REDECLARATION", "conflicting declarations: %s", s.Name)
	}
}

// stubDelegateOp returns the result of operator name, getValue or
// provideDelegate, of a local's delegate x of type dt that is still a
// builder's variable, if it is a generic extension of its own type
// parameter, as fun <T> T.getValue(...): T, and reports its type
// parameters as K2 does: it takes the variable for T, which nothing
// infers then, on the delegate, and the local has the variable's type,
// whose members then are the builder's stub receiver's errors.
func (c *Checker) stubDelegateOp(dt types.Type, name string, x syntax.Expr) (types.Type, bool) {
	if c.stub(dt.Flex()) == nil {
		return types.InvalidType, false
	}
	for _, cl := range c.extCallees(name, dt) {
		f := cl.f
		if !f.Operator || !f.Recv.IsParam() || f.Recv.N || !slices.Contains(f.TypeParams, f.Recv.Param()) {
			continue
		}
		ret := types.Subst{f.Recv.Param(): types.Arg{T: dt}}.Apply(f.Ret)
		if ret.HasParams() {
			continue
		}
		for _, tp := range f.TypeParams {
			c.errorf(syntax.StartPos(x), "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", tp.Name)
		}
		return ret, true
	}
	return types.InvalidType, false
}

// inferDelegate checks delegate x of a property of type pt, whose
// provideDelegate takes a thisRef of type owner, and getValue and setValue
// one of type this, as kotlinc infers it: the type arguments that
// x leaves open, and those of its provideDelegate, are those for which
// getValue returns a pt, and, if the property is mutable, setValue takes
// one. Delegates.notNull() for a String is a ReadWriteProperty<Any?,
// String>. It returns x's type and what its provideDelegate returns, or
// noWant if it has none.
func (c *Checker) inferDelegate(x syntax.Expr, pt, owner, this types.Type, mutable bool) (types.Type, types.Type) {
	n := len(c.errs)
	s := newSystem(c)
	t := c.delegateValue(x, s)
	// A constraint that can't hold is left out, for the operator calls'
	// own checks to report.
	try := func(a, b types.Type) {
		trial := s.clone()
		trial.sub(a, b)
		if trial.ok {
			s = trial
		}
	}
	pos := x.Pos()
	rt, provided := t, noWant
	if ps, r, ok := c.delegateOp(s, rt, "provideDelegate", pos); ok {
		try(owner, ps[0])
		rt, provided = s.delegateRecv(r), r
	}
	if s.isVar(rt) && !s.hasLower(rt) && s.hasUpper(rt) {
		// As K2's DELEGATE_SPECIAL_FUNCTION_MISSING: a delegate of a
		// type variable that only a lambda's parameter types bound,
		// T of foo { x: A -> } for a fun <T> foo(x: (T) -> Unit): T,
		// has no getValue while it isn't fixed. One that a lambda's
		// result is yet to give a lower bound, T of keep { boxOf(1) },
		// does.
		c.errorf(pos, "DELEGATE_SPECIAL_FUNCTION_MISSING", "property delegate of type %s has no 'getValue' method: its type isn't inferred yet", s.apply(rt))
		return types.InvalidType, noWant
	}
	if ps, r, ok := c.delegateOp(s, rt, "getValue", pos); ok {
		try(this, ps[0])
		if pt.K != types.Invalid {
			try(r, pt)
		}
	}
	if mutable {
		if ps, _, ok := c.delegateOp(s, rt, "setValue", pos); ok {
			try(this, ps[0])
			if pt.K != types.Invalid {
				try(pt, ps[2])
			}
		}
	}
	c.runLambdas(s, false)
	s.finish()
	t = s.final(t)
	x.SetType(t)
	if call, ok := x.(*syntax.Call); ok && !call.Operator && slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "CANNOT_INFER_PARAMETER_TYPE" }) {
		// As in K2, whose getValue and setValue then take nothing: a
		// delegate call whose type arguments aren't inferred.
		c.errorf(pos, "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE", "property delegate must have a 'getValue' method: the delegate's type isn't inferred")
		if mutable {
			c.errorf(pos, "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE", "property delegate must have a 'setValue' method: the delegate's type isn't inferred")
		}
	}
	if call, ok := x.(*syntax.Call); ok && !call.Operator && slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool {
		return e.Name == "UNRESOLVED_REFERENCE" && slices.ContainsFunc(call.TypeArgs, func(ta *syntax.TypeArg) bool { return ta.Type != nil && ta.Type.P == e.Pos })
	}) {
		// A delegate call with an explicit type argument that doesn't
		// resolve, by Delegate<T>() in val <T> a6 (a local variable's
		// type parameter isn't in scope): K2's getValue, inferred with
		// the call, then takes nothing, though its setValue is still
		// found (localVariablesWithTypeParameters_1_4.kt). Not one in
		// an argument's own arguments, Delegate<List<T>>().
		c.errorf(pos, "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE", "property delegate must have a 'getValue' method: the delegate's type argument doesn't resolve")
	}
	if provided.K != types.Invalid {
		provided = s.final(provided)
	}
	return t, provided
}

// delegateOp returns the parameter and result types of operator name of a
// delegate of type rt, whose type arguments the variables of s may stand
// for, if it has one. The operator's own type parameters become
// variables of s which, as the call of it is checked on its own, need no
// value.
func (c *Checker) delegateOp(s *system, rt types.Type, name string, pos syntax.Pos) ([]types.Type, types.Type, bool) {
	if rt.K == types.Invalid {
		return nil, types.InvalidType, false
	}
	n := operatorArity[name]
	var fs []*types.FunSym
	if rt.K == types.Class {
		for _, f := range c.javaMethods(rt.C, name) {
			if ensureFun(f); len(f.Params) == n {
				fs = append(fs, f)
			}
		}
		// An override hides the method it overrides also when their JVM
		// descriptors differ: ReadOnlyProperty<Owner<V>, T>'s getValue.
		fs = slices.DeleteFunc(fs, func(f *types.FunSym) bool {
			return slices.ContainsFunc(fs, func(g *types.FunSym) bool { return c.overrides(g, f) })
		})
	}
	ext := len(fs) == 0
	if ext {
		for _, cl := range c.extCallees(name, rt) {
			if ensureFun(cl.f); len(cl.f.Params) == n && !cl.f.Recv.IsParam() {
				fs = append(fs, cl.f)
			}
		}
	}
	if name == "provideDelegate" {
		fs = slices.DeleteFunc(fs, func(f *types.FunSym) bool { return !conventionOperator(f) })
	}
	if len(fs) != 1 {
		return nil, types.InvalidType, false
	}
	f := fs[0]
	var base types.Subst
	if !ext {
		base = c.memberSubst(rt, f.Owner)
	}
	sub := s.fresh(f.TypeParams, base, pos)
	for _, p := range f.TypeParams {
		tv := s.byVar[sub[p].T.Param()]
		// provideDelegate's type arguments' bounds are only warned of
		// (see Checker.providing).
		tv.star, tv.warnBounds = true, name == "provideDelegate"
	}
	if ext {
		trial := s.clone()
		if trial.sub(rt, sub.ApplyIn(f.Recv)); !trial.ok {
			return nil, types.InvalidType, false
		}
		*s = *trial
	}
	ps := make([]types.Type, len(f.Params))
	for i, p := range f.Params {
		ps[i] = sub.ApplyIn(p.Type)
	}
	return ps, sub.Apply(f.Ret), true
}

// kprops collects the KProperty objects of a class, or of a file's top
// level, in its $$delegatedProperties array.
type kprops struct {
	owner  string
	refs   []*syntax.PropRef
	locals int // the local delegated properties so far, which are <v#N>
}

// propRefs gives each delegated property's KProperty its place. As with
// kotlinc, a class's array holds its properties' and those of the locals
// in its functions, and the facade's the top-level ones and the locals
// in top-level functions, in order. Only the KProperty objects that the
// delegates use are created: when getValue and setValue are inline
// functions that don't read the parameter, as Lazy's getValue, null is
// passed instead.
func (c *Checker) propRefs() {
	k := &kprops{owner: c.file.Class()}
	for _, d := range c.file.Decls {
		c.declRefs(d, k)
	}
	c.file.KProps = k.refs
	for _, d := range c.file.Anon {
		c.declRefs(d, nil)
	}
}

func (c *Checker) declRefs(d syntax.Decl, k *kprops) {
	switch d := d.(type) {
	case *syntax.PropDecl:
		refDelegate(d)
		if d.RefDelegate != nil {
			break // its accessors don't call getValue and setValue
		}
		if r := d.Ref; r != nil && d.Sym != nil {
			r.Sig = types.GetterJVM(d.Sym) + "()" + descOf(d.Sym.Type)
			if g := d.Getter.Sym; r.Ext && g != nil {
				r.Sig = types.InstanceJVM(g) + memberDesc(g) // getX(LR;)T
			}
			calls := []syntax.Expr{d.Getter.ExprBody}
			if d.Setter != nil {
				calls = append(calls, d.Setter.ExprBody)
			}
			if f := d.Field; f != nil {
				if x, ok := f.Init.(*syntax.Call); ok && x.Operator && len(x.Args) == 2 && x.Args[1] == r {
					calls = append(calls, x) // provideDelegate(thisRef, property)
				}
			}
			k.use(r, calls...)
		}
		c.localRefs(d.Init, k)
		if d.Getter != nil && d.Ref == nil {
			c.localRefs(d.Getter.Body, k)
			c.localRefs(d.Getter.ExprBody, k)
		}
	case *syntax.FunDecl:
		for _, p := range d.Params {
			c.localRefs(p.Default, k)
		}
		c.localRefs(d.Body, k)
		c.localRefs(d.ExprBody, k)
	case *syntax.InitBlock:
		c.localRefs(d.Body, k)
	case *syntax.SecondaryCtor:
		c.localRefs(d.Body, k)
	case *syntax.ClassDecl:
		if d.Sym == nil {
			return
		}
		ck := &kprops{owner: d.Sym.Name}
		for _, m := range d.Members {
			c.declRefs(m, ck)
		}
		d.KProps = ck.refs
	}
}

// localRefs places the KProperty objects of the local delegated
// properties in a body or an expression.
func (c *Checker) localRefs(n any, k *kprops) {
	if n == nil || !c.localDelegates {
		return
	}
	syntax.Inspect(n, func(n any) bool {
		if vs, ok := n.(*syntax.VarStmt); ok && vs.Get != nil {
			r := vs.Get.Args[1].(*syntax.PropRef)
			r.Sig = fmt.Sprintf("<v#%d>", k.locals)
			k.locals++
			calls := []syntax.Expr{vs.Get}
			if vs.Set != nil {
				calls = append(calls, vs.Set)
			}
			if x, ok := vs.Delegate.(*syntax.Call); ok && x.Operator && len(x.Args) == 2 && x.Args[1] == r {
				calls = append(calls, x) // provideDelegate(null, property)
			}
			k.use(r, calls...)
		}
		return true
	})
}

// use places r in the array if one of the calls of getValue and setValue
// uses it.
func (k *kprops) use(r *syntax.PropRef, calls ...syntax.Expr) {
	for _, x := range calls {
		call, ok := x.(*syntax.Call)
		if !ok || call.Sym == nil {
			return // an error
		}
		if readsProperty(call.Sym) {
			r.Owner, r.Index = k.owner, len(k.refs)
			k.refs = append(k.refs, r)
			return
		}
	}
}

// readsProperty reports whether getValue or setValue f uses its
// KProperty parameter: unless it is an inline function of the class
// path whose body doesn't read it.
func readsProperty(f *types.FunSym) bool {
	if f.Inline == nil {
		return true
	}
	b, err := f.Inline.Body()
	if err != nil {
		return true
	}
	i := 1 // thisRef, then the property
	if f.Ext {
		i++ // after the receiver
	}
	if b.This {
		i++ // after the dispatch receiver
	}
	return i >= len(b.Params) || b.Reads(i)
}

// delegateUsesTypeParam reports the delegate x, of type t, of extension
// property p, if a type argument of t is a type parameter of p and the
// delegate's class has a property of a generic type, which could keep a
// value of one receiver's type for another (KT-24643), as kotlinc's
// DELEGATE_USES_EXTENSION_PROPERTY_TYPE_PARAMETER.
func (c *Checker) delegateUsesTypeParam(x syntax.Expr, p *syntax.PropDecl, t types.Type) {
	params := map[*types.TypeParamSym]bool{}
	for _, tp := range p.TypeParams {
		if tp.Sym != nil {
			params[tp.Sym] = true
		}
	}
	if tp := usedTypeParam(t, params); tp != nil {
		c.errorf(x.Pos(), "DELEGATE_USES_EXTENSION_PROPERTY_TYPE_PARAMETER_ERROR", "extension property type parameter '%s' cannot be used in delegates", tp.Name)
	}
}

// usedTypeParam returns the first of params that is a type argument of t,
// at any depth, of a class with a property of a generic type.
func usedTypeParam(t types.Type, params map[*types.TypeParamSym]bool) *types.TypeParamSym {
	if t.K != types.Class || t.A == nil {
		return nil
	}
	for _, a := range t.A.List {
		if a.V == types.Star {
			continue
		}
		if a.T.IsParam() && params[a.T.Param()] && hasGenericProp(t.C, map[*types.ClassSym]bool{}) {
			return a.T.Param()
		}
		if tp := usedTypeParam(a.T, params); tp != nil {
			return tp
		}
	}
	return nil
}

// hasGenericProp reports whether class cls, or a superclass of it, has a
// property whose type mentions a type parameter.
func hasGenericProp(cls *types.ClassSym, seen map[*types.ClassSym]bool) bool {
	if cls == nil || seen[cls] {
		return false
	}
	seen[cls] = true
	cls.Ensure()
	for _, v := range cls.Props {
		if v.Type.Has(func(u types.Type) bool { return u.IsParam() }) {
			return true
		}
	}
	if hasGenericProp(cls.Super, seen) {
		return true
	}
	for _, i := range cls.Interfaces {
		if hasGenericProp(i, seen) {
			return true
		}
	}
	return false
}

// delegateCall reports whether x is a delegated property's getValue,
// setValue or provideDelegate call, which the parser and localDelegate
// build with the property's KProperty for their second argument.
func delegateCall(x *syntax.Call) bool {
	if !x.Operator || len(x.Args) < 2 {
		return false
	}
	if _, ok := x.Args[1].(*syntax.PropRef); !ok {
		return false
	}
	m, ok := x.Fun.(*syntax.Member)
	return ok && (m.Name == "getValue" || m.Name == "setValue" || m.Name == "provideDelegate")
}

// delegateNames are the names K2 gives the errors of a delegated
// property's operator call, by those of the errors of an ordinary call:
// none of the operator's name, none applicable, or several.
var delegateNames = map[string]string{
	"UNRESOLVED_REFERENCE":                "DELEGATE_SPECIAL_FUNCTION_MISSING",
	"UNRESOLVED_REFERENCE_WRONG_RECEIVER": "DELEGATE_SPECIAL_FUNCTION_MISSING",
	"OVERLOAD_RESOLUTION_AMBIGUITY":       "DELEGATE_SPECIAL_FUNCTION_AMBIGUITY",
	"ARGUMENT_TYPE_MISMATCH":              "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	"NO_VALUE_FOR_PARAMETER":              "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	"NULL_FOR_NONNULL_TYPE":               "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	"TOO_MANY_ARGUMENTS":                  "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	"NONE_APPLICABLE":                     "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	"INAPPLICABLE_CANDIDATE":              "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	"UPPER_BOUND_VIOLATED":                "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	"UNSAFE_CALL":                         "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	"NO_CONTEXT_ARGUMENT":                 "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	"OPERATOR_MODIFIER_REQUIRED":          "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
}

// delegateErrors names the errors that delegated property operator call
// x added after the first n, at the call, as K2 names them: one error,
// the first, of each name.
func (c *Checker) delegateErrors(x *syntax.Call, n int) {
	seen := map[string]bool{}
	errs := c.errs[:n]
	// Nothing, as of by TODO(), has no operators: K2 finds none, where
	// kc finds them all.
	fn := x.Fun.(*syntax.Member)
	rt := fn.X.Type()
	nothing := rt.K == types.Nothing
	// A delegate of a type parameter's type, or of a builder's variable,
	// isn't one of the receivers of the library's operators, which K2
	// finds all the same: none of them applies.
	wrongRecv := (rt.Flex().NonNull().K == types.TypeParam || c.hasStub(rt)) && len(c.extCalleesFor(fn.Name, types.NothingType, nil)) > 1
	for _, e := range c.errs[n:] {
		if name, ok := delegateNames[e.Name]; ok && e.Pos == x.P {
			if name == "DELEGATE_SPECIAL_FUNCTION_MISSING" && wrongRecv {
				name = "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE"
				e.Msg = fmt.Sprintf("property delegate must have a '%s' method: none of those of its name takes a receiver of type %s", fn.Name, rt)
			}
			if nothing {
				name = "DELEGATE_SPECIAL_FUNCTION_MISSING"
				e.Msg = fmt.Sprintf("property delegate of type Nothing has no '%s' method", x.Fun.(*syntax.Member).Name)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			e.Name = name
		}
		errs = append(errs, e)
	}
	c.errs = errs
	if !seen["DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE"] && slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "CANNOT_INFER_PARAMETER_TYPE" && e.Pos == x.P }) {
		// K2 reports both: the operator's type arguments aren't
		// inferred, and so it doesn't apply.
		c.errorf(x.P, "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE", "property delegate's '%s' method doesn't apply: its type arguments aren't inferred", x.Fun.(*syntax.Member).Name)
	}
}

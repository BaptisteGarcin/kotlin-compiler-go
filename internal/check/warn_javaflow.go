package check

import (
	"fmt"
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The warnings of warn_java.go where the nullability, for warnings, of a
// Java value reaches past the expression that reads it, as kotlinc's
// enhanced type for warnings does, an attribute of the type that
// inference carries: to the receiver of a lambda that a call passes it to,
// with(j) { foo() } or j.run { foo() }, and to its parameter, j.let {
// it.foo() }, which are then judged as implicit receivers, context
// arguments and values; and to the parameters of a call whose explicit
// type arguments say that they don't take null, checkSubtype<J>(j).

// noteLambdaWarns records the nullability, for warnings, of the values
// that call x of f gives the lambdas it is passed: a lambda's receiver or
// parameter of a type parameter of f, T.() -> R or (T) -> R, gets that
// of the value passed for T, the call's receiver of an extension on T,
// j.run { }, or its argument for a parameter of type T, with(j) { }.
func (c *Checker) noteLambdaWarns(x *syntax.Call, f *types.FunSym) {
	if len(f.TypeParams) == 0 {
		return
	}
	for k, a := range x.Args {
		l, ok := unchecked(a).(*syntax.Lambda)
		if !ok {
			continue
		}
		p := callParam(x, f, k)
		if p == nil || !p.Type.IsFunc() {
			continue
		}
		ft := p.Type
		args := ft.A.List
		first := ft.Contexts()
		if first >= len(args)-1 {
			continue // no receiver or parameter
		}
		in := args[first].T
		if !in.IsParam() || in.N || !ownTypeParam(f, in.Param()) {
			continue
		}
		w := c.warnOfTypeParam(x, f, in.Param(), k)
		if tps, sup, ok := c.concurrentMapArgs(x, f); ok {
			// As K2 reads a ConcurrentHashMap<String, Int>'s V as Int,
			// not Int!, map.forEachValue { v -> } gets a non-null v
			// (KT-8761).
			if w != types.WarnNullable {
				w = types.WarnNone
			}
			for i, tp := range tps {
				if a := sup.A.List[i]; tp == in.Param() && a.V == types.Inv && kotlinNonNull(a.T) {
					w = types.WarnNotNull
				}
			}
		} else if w != types.WarnNullable {
			continue
		}
		if w == types.WarnNone {
			continue
		}
		var v *types.VarSym
		switch {
		case ft.E:
			v = l.Recv
		case l.It != nil:
			v = l.It
		case len(l.Params) > 0:
			v = l.Params[0].Sym
		}
		if v != nil && v.Type.P {
			if c.warnVars == nil {
				c.warnVars = map[*types.VarSym]types.WarnNull{}
			}
			c.warnVars[v] = w
		}
	}
}

// warnOfTypeParam returns the nullability, for warnings, of the value
// that call x of f passes for its type parameter tp: its receiver, if f
// is an extension on tp, or else its one argument, other than argument
// skip, for a parameter of type tp.
func (c *Checker) warnOfTypeParam(x *syntax.Call, f *types.FunSym, tp *types.TypeParamSym, skip int) types.WarnNull {
	if f.Ext && f.Recv.IsParam() && !f.Recv.N && f.Recv.Param() == tp {
		if m, ok := x.Fun.(*syntax.Member); ok && !m.Safe && m.X != nil {
			return c.warnOfExpr(m.X)
		}
		return types.WarnNone
	}
	w := types.WarnNone
	for k, a := range x.Args {
		if k == skip {
			continue
		}
		p := callParam(x, f, k)
		if p == nil || !p.Type.IsParam() || p.Type.N || p.Type.Param() != tp {
			continue
		}
		if w != types.WarnNone {
			return types.WarnNone // more than one
		}
		w = c.warnOfExpr(a)
	}
	return w
}

// callParam returns the parameter of f that argument k of call x is
// passed to, or nil for a vararg one or none.
func callParam(x *syntax.Call, f *types.FunSym, k int) *types.VarSym {
	i := k
	if x.ArgMap != nil {
		if k >= len(x.ArgMap) {
			return nil
		}
		i = x.ArgMap[k]
	}
	if i < 0 || i >= len(f.Params) || f.Params[i].Vararg {
		return nil
	}
	return f.Params[i]
}

// ownTypeParam reports whether tp is a type parameter of f.
func ownTypeParam(f *types.FunSym, tp *types.TypeParamSym) bool {
	for _, p := range f.TypeParams {
		if p == tp {
			return true
		}
	}
	return false
}

// contextWarnings warns of call x's context arguments, implicit values
// that may be null by Java annotations, passed for context parameters
// of f that don't take null.
func (c *Checker) contextWarnings(x *syntax.Call, f *types.FunSym) {
	for k, a := range x.Ctx {
		if k < len(f.Contexts) {
			c.typeMismatchWarningAt(a, types.WarnNone, f.Contexts[k].Type, x)
		}
	}
}

// explicitArgType returns the type of parameter p of call x of f, t, with
// the call's explicit type arguments, if t is one of f's type parameters
// that they give, checkSubtype<J>(j)'s J: the Kotlin type it is then.
func (c *Checker) explicitArgType(x *syntax.Call, f *types.FunSym, t types.Type) types.Type {
	if !t.IsParam() || t.P || t.N || t.D || len(x.TypeArgs) != len(f.TypeParams) {
		return t
	}
	targs := c.callTypeArgs[x]
	if len(targs) != len(f.TypeParams) {
		return t
	}
	for i, tp := range f.TypeParams {
		if tp == t.Param() {
			if a := targs[i]; a.K != types.Invalid && !hasInvalid(a, 0) {
				return a
			}
			return t
		}
	}
	return t
}

// delegateWarnings warns of delegated property d's delegate, if it is
// nullable by Java annotations and the operators its accessors call on
// it, getValue and setValue, need a receiver that isn't null: once for
// each.
func (c *Checker) delegateWarnings(d *syntax.PropDecl) {
	if d.Field == nil || d.Field.Init == nil {
		return
	}
	x := d.Field.Init
	if !c.nullableForWarning(x) {
		return
	}
	for _, acc := range []*syntax.FunDecl{d.Getter, d.Setter} {
		if acc == nil {
			continue
		}
		var body any = acc.ExprBody
		if acc.Body != nil {
			body = acc.Body
		}
		if body == nil {
			continue
		}
		syntax.Inspect(body, func(n any) bool {
			call, ok := n.(*syntax.Call)
			if !ok || call.Sym == nil || call.Sym.Name != "getValue" && call.Sym.Name != "setValue" {
				return true
			}
			if takesNonNullReceiver(call.Sym) {
				c.receiverWarningAt(x, syntax.StartPos(x))
			}
			return false
		})
	}
}

// receiverArg returns the type argument that the type of the explicit
// receiver of call x gives the class's type parameter tp, and whether the
// receiver's type is a platform type, whose invariant arguments are too:
// String of a Callback<String>'s onResult(T), or a projection, * of a
// Callback<*>.
func (c *Checker) receiverArg(x *syntax.Call, tp *types.TypeParamSym) (arg types.Arg, platform, ok bool) {
	cls, isClass := tp.Owner.(*types.ClassSym)
	m, isMember := x.Fun.(*syntax.Member)
	if !isClass || !isMember || m.Safe || m.X == nil || m.Static != nil {
		return types.Arg{}, false, false
	}
	rt := unchecked(m.X).Type()
	if rt.K != types.Class {
		return types.Arg{}, false, false
	}
	platform = rt.P
	if w := c.warnTypeOfExpr(m.X); w != nil && w.C == rt.C {
		// A Java method's result whose type arguments null-marked code
		// makes not null for warnings, Box<String> of a Box<String>.
		rt, platform = *w, false
	}
	sup, found := c.asSuper(rt.NonNull(), cls)
	if !found || sup.A == nil || tp.Index >= sup.A.Len() {
		return types.Arg{}, false, false
	}
	a := sup.A.List[tp.Index]
	if a.Raw || a.V != types.Star && (a.T.HasVars() || hasInvalid(a.T, 0)) {
		return types.Arg{}, false, false
	}
	return a, platform, true
}

// warnTypeOfExpr returns the type, for warnings, of the value of e, a
// call of a Java method or a read of a Java field that has one
// (types.FunSym.WarnRetType, types.VarSym.WarnElems), or of a val that
// has one (warnTypes), or nil.
func (c *Checker) warnTypeOfExpr(e syntax.Expr) *types.Type {
	switch x := unchecked(e).(type) {
	case *syntax.Call:
		if x.Sym != nil && !x.Invoke && x.Value == nil && x.T.P && x.Sym.WarnRetType != nil {
			return x.Sym.WarnRetType
		}
		if x.Sym != nil && !x.Invoke && x.Value == nil && x.Sym.Ret.K == types.TypeParam && !x.Sym.Ret.N {
			return c.warnTypeOfArgRet(x)
		}
	case *syntax.Index:
		if x.Call != nil {
			return c.warnTypeOfExpr(x.Call)
		}
	case *syntax.NotNull:
		if w := c.warnTypeOfExpr(x.X); w != nil {
			t := w.NonNull()
			return &t
		}
	case *syntax.Member:
		if x.Field != nil && !x.Safe && x.T.P {
			return x.Field.WarnElems
		}
	case *syntax.Ident:
		if x.Member != nil {
			return c.warnTypeOfExpr(x.Member)
		}
		if x.Sym != nil && x.Getter == nil {
			if t, ok := c.warnTypes[x.Sym]; ok {
				return &t
			}
		}
	}
	return nil
}

// warnTypeOfArgRet returns the type, for warnings, of the result of call
// x of a member whose result type is its class's type parameter T: the
// type argument for T of the type, for warnings, of the call's explicit
// receiver, List<String?>? of list.get(0) for a list whose type for
// warnings is a List<List<String?>?>, or nil.
func (c *Checker) warnTypeOfArgRet(x *syntax.Call) *types.Type {
	tp := x.Sym.Ret.Param()
	cls, isClass := tp.Owner.(*types.ClassSym)
	m, isMember := x.Fun.(*syntax.Member)
	if !isClass || !isMember || m.Safe || m.X == nil || m.Static != nil {
		return nil
	}
	w := c.warnTypeOfExpr(m.X)
	if w == nil || w.K != types.Class {
		return nil
	}
	sup, found := c.asSuper(w.NonNull(), cls)
	if !found || sup.A == nil || tp.Index >= sup.A.Len() {
		return nil
	}
	a := sup.A.List[tp.Index]
	if a.V != types.Inv || a.Raw || a.T.K != types.Class || a.T.HasVars() || hasInvalid(a.T, 0) {
		return nil
	}
	if rt := x.Type(); rt.K != types.Class || rt.C != a.T.C {
		return nil
	}
	return &a.T
}

// lambdaWarnType returns the type, for warnings, of the value of x, a
// call of a generic function whose result has its type parameter R that
// only its lambda argument's result gives, as map's List<R>, where that
// result is a value that Java annotations kotlinc only warns by make
// nullable: x's type with R's arguments nullable, as K2 infers R with
// their attribute (collection.map { it.method() } of a @Nullable
// method()). Else nil.
func (c *Checker) lambdaWarnType(x syntax.Expr) *types.Type {
	call, ok := unchecked(x).(*syntax.Call)
	if !ok || call.Sym == nil || call.Invoke || call.Value != nil || len(call.TypeArgs) > 0 || call.T.K != types.Class {
		return nil
	}
	var lambda *syntax.Lambda
	for _, a := range call.Args {
		if l, ok := unchecked(a).(*syntax.Lambda); ok {
			if lambda != nil {
				return nil
			}
			lambda = l
		}
	}
	if lambda == nil || lambda.Body == nil || len(lambda.Body.Stmts) == 0 {
		return nil
	}
	var r *types.TypeParamSym
	for _, p := range call.Sym.Params {
		if _, ret, ok := funcParts(p.Type); ok && ret.K == types.TypeParam && !ret.N && slices.Contains(call.Sym.TypeParams, ret.Param()) {
			if r != nil {
				return nil
			}
			r = ret.Param()
		}
	}
	if r == nil {
		return nil
	}
	last, ok := lambda.Body.Stmts[len(lambda.Body.Stmts)-1].(*syntax.ExprStmt)
	if !ok || c.warnOfExpr(last.X) != types.WarnNullable {
		return nil
	}
	t, changed := nullableAt(call.Sym.Ret, call.T, r)
	if !changed {
		return nil
	}
	return &t
}

// nullableAt returns t, a type that decl is substituted to, with the
// types that stand for type parameter r in decl's type arguments
// nullable, and not platform types, and whether there are any.
func nullableAt(decl, t types.Type, r *types.TypeParamSym) (types.Type, bool) {
	if decl.K != types.Class || t.K != types.Class || decl.C != t.C || decl.A.Len() != t.A.Len() {
		return t, false
	}
	args := slices.Clone(t.A.List)
	changed := false
	for i, da := range decl.A.List {
		a := args[i]
		if a.V == types.Star || da.V == types.Star {
			continue
		}
		if da.T.K == types.TypeParam && da.T.Param() == r && !da.T.N {
			a.T.N, a.T.P = true, false
			args[i], changed = a, true
			continue
		}
		if at, ok := nullableAt(da.T, a.T, r); ok {
			a.T = at
			args[i], changed = a, true
		}
	}
	if changed {
		t.A = types.MakeArgs(args)
	}
	return t, changed
}

// capturedName returns how kotlinc names the type it captures of
// projection a: CapturedType(*), CapturedType(out String).
func capturedName(a types.Arg) string {
	switch a.V {
	case types.Star:
		return "CapturedType(*)"
	case types.Out:
		return fmt.Sprintf("CapturedType(out %s)", a.T)
	}
	return fmt.Sprintf("CapturedType(in %s)", a.T)
}

// warnArgWarning warns of argument a of call x passed for parameter p,
// of a Java class's type parameter's type that is as its argument is
// (types.VarSym.WarnArg), if the type argument that the call's explicit
// receiver's type gives it isn't a type null is of: a Kotlin type that
// isn't nullable, as String of a Callback<String>'s onResult(T), or a
// projection that captures a type null isn't of, * or out String, or in
// String, whose capture null isn't of either.
func (c *Checker) warnArgWarning(x *syntax.Call, p *types.VarSym, a syntax.Expr) {
	arg, platform, ok := c.receiverArg(x, p.Type.Param())
	switch {
	case !ok:
	case arg.V == types.Star || arg.V == types.Out || arg.V == types.In && !arg.T.N && !arg.T.P:
		c.typeMismatchWarningText(a, capturedName(arg))
	case arg.V == types.Inv && !platform && kotlinNonNull(arg.T):
		c.typeMismatchWarningIn(a, types.WarnNotNull, true, arg.T, a)
	}
}

// nonNullParamWarning warns of argument a of call x of f, passed for
// parameter p, of a Java type parameter's type that is T & Any for
// warnings (types.TypeParamSym.WarnBound), if a may be null: whatever
// T stands for, the type argument that the call's explicit receiver
// gives a class's type parameter, which the message names, or that the
// call gives f's explicitly.
func (c *Checker) nonNullParamWarning(x *syntax.Call, f *types.FunSym, p *types.VarSym, a syntax.Expr) {
	if t := c.explicitArgType(x, f, p.Type); t != p.Type {
		c.typeMismatchWarningIn(a, types.WarnNotNull, true, t, a)
		return
	}
	if arg, _, ok := c.receiverArg(x, p.Type.Param()); ok {
		if arg.V != types.Inv {
			c.typeMismatchWarningText(a, capturedName(arg)+" & Any")
		} else {
			c.typeMismatchWarningIn(a, types.WarnNotNull, true, arg.T, a)
		}
		return
	}
	c.typeMismatchWarningIn(a, types.WarnNotNull, true, a.Type(), a)
}

// warnNullableSuperArg reports whether parameter p of call x, of a Java
// class's type parameter's type, stands for a type argument of a Java
// supertype of the call's explicit receiver's type that Java annotations
// kotlinc only warns by make nullable (types.ClassSym.WarnSupers): a
// call that kotlinc doesn't warn of, as foo(null) on an AKN of class AKN
// extends SelfType<@Nullable AK>, whose T the call's foo(T) takes.
func (c *Checker) warnNullableSuperArg(x *syntax.Call, p *types.VarSym) bool {
	tp := p.Type.Param()
	cls, ok := tp.Owner.(*types.ClassSym)
	m, mok := x.Fun.(*syntax.Member)
	if !ok || !mok || m.X == nil || m.Static != nil {
		return false
	}
	rt := unchecked(m.X).Type()
	if rt.K != types.Class {
		return false
	}
	sup, ok := c.asSuper(rt.NonNull(), cls)
	if !ok || sup.A == nil || tp.Index >= sup.A.Len() || !sup.A.List[tp.Index].T.P {
		return false
	}
	wsup, ok := c.warnAsSuper(rt.NonNull(), cls, 0)
	return ok && wsup.A != nil && tp.Index < wsup.A.Len() && wsup.A.List[tp.Index].T.N && !wsup.A.List[tp.Index].T.P
}

// warnAsSuper returns t's supertype of class cls as the Java annotations
// kotlinc only warns by make the type arguments of Java classes'
// supertypes (types.ClassSym.WarnSupers), and whether t has one; depth
// bounds the classes followed.
func (c *Checker) warnAsSuper(t types.Type, cls *types.ClassSym, depth int) (types.Type, bool) {
	if t.K != types.Class || t.C == nil || depth > 32 {
		return types.Type{}, false
	}
	if t.C == cls {
		return t, true
	}
	supers := t.C.WarnSupers
	if supers == nil {
		supers = t.C.Supers
	}
	s := classSubst(t)
	for _, st := range supers {
		if r, ok := c.warnAsSuper(s.Apply(st), cls, depth+1); ok {
			return r, true
		}
	}
	return types.Type{}, false
}

// elemsWarning warns of argument a passed for parameter p, whose type for
// warnings, p.WarnElems, Java annotations kotlinc only warns by make not
// null inside, if a's Kotlin type is of p's type but not of that one:
// arrayOf("chrome", null) for a String @Nullable [] in Chromium's
// null-marked code.
func (c *Checker) elemsWarning(a syntax.Expr, p *types.VarSym) {
	t := unchecked(a).Type()
	if t.K != types.Class || t.HasVars() || hasInvalid(t, 0) || t.Has(func(u types.Type) bool { return u.P }) {
		return
	}
	if c.subtype(t, p.Type) && !c.subtype(t, *p.WarnElems) {
		c.warnf(syntax.StartPos(a), "TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS",
			"Java type mismatch: inferred type is '%s', but '%s' was expected.", t, *p.WarnElems)
	}
}

// concurrentMapArgs returns, for call x of f, an extension on
// ConcurrentMap<K, V> of its own type parameters K and V called on a
// ConcurrentHashMap or ConcurrentSkipListMap without type arguments,
// those parameters and the map's type as that class, whose arguments
// are the map's own K and V.
func (c *Checker) concurrentMapArgs(x *syntax.Call, f *types.FunSym) (tps [2]*types.TypeParamSym, sup types.Type, ok bool) {
	if !f.Ext || f.Recv.K != types.Class || f.Recv.N || len(x.TypeArgs) > 0 {
		return
	}
	cm := c.u.ext.class("java/util/concurrent/ConcurrentMap")
	if cm == nil || f.Recv.C != cm || f.Recv.A == nil || f.Recv.A.Len() != 2 {
		return
	}
	for i, a := range f.Recv.A.List {
		if a.V != types.Inv || !a.T.IsParam() || a.T.N || !ownTypeParam(f, a.T.Param()) {
			return
		}
		tps[i] = a.T.Param()
	}
	m, isMember := x.Fun.(*syntax.Member)
	if !isMember || m.X == nil || m.Static != nil {
		return
	}
	rt := unchecked(m.X).Type()
	if rt.P || rt.K != types.Class {
		return
	}
	// The map class's own K and V, as the receiver's type gives them,
	// which are ConcurrentMap's.
	for _, name := range []string{"java/util/concurrent/ConcurrentHashMap", "java/util/concurrent/ConcurrentSkipListMap"} {
		if impl := c.u.ext.class(name); impl != nil {
			if t, found := c.asSuper(rt.NonNull(), impl); found {
				sup = t
				break
			}
		}
	}
	if sup.A == nil || sup.A.Len() != 2 {
		return
	}
	return tps, sup, true
}

// concurrentMapWarnings warns of the arguments of call x of extension f
// on a ConcurrentMap<K, V> of its own type parameters, on a
// ConcurrentHashMap or ConcurrentSkipListMap of Kotlin types null isn't
// of, that are null for a parameter of type K or V: K2 sees those classes
// as purely implementing ConcurrentMap<K!, V!> (KTLC-416), which the call
// infers K and V from, and warns until language version 2.6 makes it an
// error.
func (c *Checker) concurrentMapWarnings(x *syntax.Call, f *types.FunSym) {
	tps, sup, ok := c.concurrentMapArgs(x, f)
	if !ok {
		return
	}
	for k, a := range x.Args {
		p := callParam(x, f, k)
		if p == nil || !p.Type.IsParam() || p.Type.N {
			continue
		}
		for i, tp := range tps {
			if p.Type.Param() != tp {
				continue
			}
			want := sup.A.List[i]
			if want.V != types.Inv || !kotlinNonNull(want.T) {
				continue
			}
			t := unchecked(a).Type()
			if t.P || !t.N || t.K == types.Invalid {
				continue
			}
			c.warnf(syntax.StartPos(a), "NULLABILITY_MISMATCH_BASED_ON_EXPLICIT_TYPE_ARGUMENTS_FOR_JAVA",
				"Java type mismatch because of nullable type argument '%s', as not-null '%s' was expected. This will become an error in language version 2.6. See: https://youtrack.jetbrains.com/issue/KTLC-416.", t, want.T)
		}
	}
}

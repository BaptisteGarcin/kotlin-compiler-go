package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The warnings of the nullability that Java annotations kotlinc only
// warns by give platform types (types.WarnNull, see jsr305.go): where a
// value that is nullable by them is used as a receiver that can't be
// null (RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS), or
// passed or assigned where null can't go
// (TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS), as a Java parameter or
// field that is not null by them.
//
// As the other warnings, each is reported only where kc's types make it
// certain: a receiver of a member or of an extension on a type that
// isn't nullable, an argument of a parameter of such a type. A value of
// a type parameter, which may stand for a nullable type, is never judged,
// nor an implicit receiver but a lambda's that a call gives such a value
// (see warn_javaflow.go).

// warnOfExpr returns the nullability, for warnings, of the value of e:
// that of the Java method it calls, of the Java field it reads, or of the
// initializer of the val it reads, whose type kotlinc infers with it. A
// value whose type isn't a platform type, as a smart cast makes it, has
// none.
func (c *Checker) warnOfExpr(e syntax.Expr) types.WarnNull {
	if e == nil {
		return types.WarnNone
	}
	// The expression of a Checked, the receiver of an operator call, may
	// have no type of its own, which the Checked has as the operator sees
	// it, not null: J.staticN of the invoke() call J.staticN() makes. Its
	// symbol says it.
	_, checked := e.(*syntax.Checked)
	e = unchecked(e)
	if t := e.Type(); !t.P && !(checked && t.K == types.Invalid) {
		return types.WarnNone
	}
	switch e := e.(type) {
	case *syntax.Call:
		if e.Sym != nil && !e.Invoke && e.Value == nil {
			if w := warnOfRet(e.Sym); w != types.WarnNone || e.Sym.Ret.K != types.TypeParam {
				return w
			}
			return c.warnOfArgRet(e)
		}
	case *syntax.Member:
		switch {
		case e.Safe:
		case e.Field != nil:
			return c.warnOfVar(e.Field)
		case e.Getter != nil:
			return warnOfRet(e.Getter)
		case e.Prop != nil:
			return c.warnOfVar(e.Prop)
		}
	case *syntax.Ident:
		switch {
		case e.Member != nil:
			return c.warnOfExpr(e.Member)
		case e.Getter != nil:
			return warnOfRet(e.Getter)
		case e.Sym != nil:
			return c.warnOfVar(e.Sym)
		}
	case *syntax.This:
		if e.Recv != nil && e.Label == "" {
			return c.warnOfVar(e.Recv)
		}
	case *syntax.Index:
		// a[i] is a.get(i).
		if e.Call != nil {
			return c.warnOfExpr(e.Call)
		}
	}
	return types.WarnNone
}

// warnMutOfExpr returns the mutability, for warnings, of the value of e,
// a Java collection: that of the Java method it calls or of the Java
// field it reads (see types.WarnMut).
func (c *Checker) warnMutOfExpr(e syntax.Expr) types.WarnMut {
	e = unchecked(e)
	if e == nil {
		return types.WarnMutNone
	}
	if t := e.Type(); !javaCollection(t) || !t.P && !t.F {
		return types.WarnMutNone
	}
	switch e := e.(type) {
	case *syntax.Call:
		if e.Sym != nil && !e.Invoke && e.Value == nil {
			return e.Sym.WarnRetMut
		}
	case *syntax.Member:
		switch {
		case e.Field != nil:
			return e.Field.WarnMut
		case e.Getter != nil:
			if e.Getter.WarnRetMut == types.WarnMutNone && !e.Safe && e.X != nil {
				return c.warnMutOfStarRet(e.X, e.Getter)
			}
			return e.Getter.WarnRetMut
		case e.Prop != nil:
			return e.Prop.WarnMut
		}
	case *syntax.Ident:
		switch {
		case e.Member != nil:
			return c.warnMutOfExpr(e.Member)
		case e.Getter != nil:
			return e.Getter.WarnRetMut
		case e.Sym != nil:
			return e.Sym.WarnMut
		}
	}
	return types.WarnMutNone
}

// noteSAMWarnMuts gives the parameters of the lambdas that call x
// converts to Java functional interfaces the mutability, for warnings,
// that the annotations on the type arguments of f's parameter give them
// (types.VarSym.WarnArgMuts): arg of J.foo { arg -> } for a
// foo(Consumer<@Unmodifiable List<String>>) is read-only.
func (c *Checker) noteSAMWarnMuts(x *syntax.Call, f *types.FunSym) {
	for k, a := range x.Args {
		l, ok := unchecked(a).(*syntax.Lambda)
		if !ok || l.SAM == nil || l.T.K != types.Class {
			continue
		}
		p := callParam(x, f, k)
		if p == nil || p.WarnArgMuts == nil {
			continue
		}
		for i, lp := range l.Params {
			if i >= len(l.SAM.Params) || lp.Sym == nil || lp.Type != nil {
				continue
			}
			st := l.SAM.Params[i].Type
			if st.K != types.TypeParam || st.Param().Owner != any(l.T.C) || st.Param().Index >= len(p.WarnArgMuts) {
				continue
			}
			if w := p.WarnArgMuts[st.Param().Index]; w != types.WarnMutNone && lp.Sym.Type.P {
				lp.Sym.WarnMut = w
			}
		}
	}
}

// warnMutOfStarRet returns the mutability, for warnings, of the result
// of Java method f, of its class's type parameter's type, called on recv,
// whose type's argument for it is *: that of the parameter's bound
// (types.TypeParamSym.WarnBoundMut).
func (c *Checker) warnMutOfStarRet(recv syntax.Expr, f *types.FunSym) types.WarnMut {
	if f.Ret.K != types.TypeParam {
		return types.WarnMutNone
	}
	tp := f.Ret.Param()
	cls, ok := tp.Owner.(*types.ClassSym)
	rt := unchecked(recv).Type()
	if !ok || tp.WarnBoundMut == types.WarnMutNone || rt.K != types.Class {
		return types.WarnMutNone
	}
	sup, found := c.asSuper(rt.NonNull(), cls)
	if !found || sup.A == nil || tp.Index >= sup.A.Len() || sup.A.List[tp.Index].V != types.Star {
		return types.WarnMutNone
	}
	return tp.WarnBoundMut
}

// readOnlyAs returns t, a Java collection type, as the read-only
// collection type, as kotlinc's enhanced type for warnings renders it.
func readOnlyAs(t types.Type) types.Type {
	t.C, t.F = t.C.ReadOnly, false
	return t
}

// kotlinMutable reports whether t is a Kotlin mutable collection type,
// MutableList<T>, which a read-only list isn't of: not a Java collection,
// which is both.
func kotlinMutable(t types.Type) bool {
	return t.K == types.Class && t.C.ReadOnly != nil && !t.P && !t.F
}

// mutabilityMismatchWarning warns of value x, passed or assigned where
// Kotlin type t is expected, if a mutability annotation that kotlinc
// only warns by makes it read-only and t is a mutable collection type,
// as TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS, at the start of at. It
// reports whether it did.
func (c *Checker) mutabilityMismatchWarning(x syntax.Expr, t types.Type, at syntax.Expr) bool {
	if x == nil || !kotlinMutable(t) || c.warnMutOfExpr(x) != types.WarnReadOnly {
		return false
	}
	c.warnf(syntax.StartPos(unchecked(at)), "TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS",
		"Java type mismatch: inferred type is '%s', but '%s' was expected.", readOnlyAs(unchecked(x).Type()), t)
	return true
}

// extRecvOf returns the receiver type of extension f of a collection
// type, MutableCollection<in T> of plusAssign, with its type parameters
// as receiver x's type gives them: MutableCollection<in String>.
func (c *Checker) extRecvOf(x syntax.Expr, f *types.FunSym) types.Type {
	r := f.Recv
	if r.K != types.Class || r.A == nil {
		return r
	}
	sup := c.memberSubst(unchecked(x).Type().Flex(), r.C)
	if sup == nil {
		return r
	}
	s := types.Subst{}
	for i, a := range r.A.List {
		if a.T.K == types.TypeParam && i < len(r.C.TypeParams) {
			if b, ok := sup[r.C.TypeParams[i]]; ok {
				b.T = b.T.Flex()
				s[a.T.Param()] = b
			}
		}
	}
	return s.Apply(r)
}

// kotlinClassName returns the fully qualified name of class c as kotlinc
// renders its class ID: kotlin.collections.MutableList of a Java List
// that is the mutable collection.
func kotlinClassName(c *types.ClassSym) string {
	name := c.Name
	if c.KotlinName != "" {
		name = c.KotlinName
	}
	return strings.ReplaceAll(strings.ReplaceAll(name, "/", "."), "$", ".")
}

// readOnlyOverload reports whether extension f is a function of
// kotlin.collections that has an overload on a type x's read-only
// collection type is of, as asReversed of List for asReversed of
// MutableList.
func (c *Checker) readOnlyOverload(x syntax.Expr, f *types.FunSym) bool {
	pkg := f.Pkg
	if pkg == "" {
		if i := strings.LastIndexByte(f.Facade, '/'); i >= 0 {
			pkg = strings.ReplaceAll(f.Facade[:i], "/", ".")
		}
	}
	xt := unchecked(x).Type()
	if pkg != "kotlin.collections" || !javaCollection(xt) {
		return false
	}
	ro := xt.C.ReadOnly
	return slices.ContainsFunc(c.u.ext.pkgFuns(pkg, f.Name), func(g *types.FunSym) bool {
		return g.Ext && g.Recv.K == types.Class && ro.IsSubclassOf(g.Recv.C)
	})
}

// receiverMutabilityWarning warns of explicit receiver x of a call of
// member f, if a mutability annotation that kotlinc only warns by makes
// it read-only and f is a member of the mutable collection that the
// read-only one doesn't have, as add of a MutableList
// (RECEIVER_MUTABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS).
func (c *Checker) receiverMutabilityWarning(x syntax.Expr, f *types.FunSym) {
	if this, ok := x.(*syntax.This); ok && this.Implicit || f.Ext || f.Static || f.Owner == nil || f.Owner.ReadOnly == nil {
		return
	}
	if c.warnMutOfExpr(x) != types.WarnReadOnly {
		return
	}
	xt := unchecked(x).Type()
	found := false
	xt.C.ReadOnly.Supertypes(func(s *types.ClassSym) bool {
		for _, g := range s.Methods[f.Name] {
			if !g.Static && len(g.Params) == len(f.Params) {
				found = true
			}
		}
		return !found
	})
	if found {
		return
	}
	c.warnf(syntax.StartPos(x), "RECEIVER_MUTABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS",
		"Java type mismatch: inferred receiver type is '%s', but a member from '%s' is called on it.", readOnlyAs(xt),
		kotlinClassName(xt.C))
}

// warnOfArgRet returns the nullability, for warnings, of the result of
// call x of a Java method whose result type is its class's type
// parameter T, by the type argument for T of the call's explicit
// receiver's type, as Java annotations kotlinc only warns by make it
// (see receiverArg): nullable for Box<@Nullable String>, and for
// ? super String, a raw type and, in null-marked code, ? extends
// @Nullable Object, where T's bound is nullable for warnings
// (types.TypeParamSym.WarnBound). Not for *, which null-marked code
// bounds by its own default.
func (c *Checker) warnOfArgRet(x *syntax.Call) types.WarnNull {
	tp := x.Sym.Ret.Param()
	if _, ok := tp.Owner.(*types.ClassSym); !ok || x.Sym.Ret.N && !x.Sym.Ret.P {
		return types.WarnNone
	}
	arg, platform, ok := c.receiverArg(x, tp)
	if !ok {
		if m, isMember := x.Fun.(*syntax.Member); isMember && !m.Safe && m.X != nil && m.Static == nil && rawReceiver(unchecked(m.X).Type()) && tp.WarnBound == types.WarnNullable {
			return types.WarnNullable
		}
		return types.WarnNone
	}
	nullable := !platform && arg.T.N && !arg.T.P
	switch {
	case arg.V == types.Inv && nullable, arg.V == types.Out && nullable && x.Sym.WarnRetArg:
		return types.WarnNullable
	case arg.V == types.In && tp.WarnBound == types.WarnNullable:
		return types.WarnNullable
	case arg.V == types.Star && tp.WarnBound == types.WarnNotNull:
		// The captured star of ConcreteBuilder<*>, whose B's bound is
		// not null in null-marked code: b.name("x") is (KT-86319).
		return types.WarnNotNull
	}
	return types.WarnNone
}

// rawReceiver reports whether t, a receiver's type, is a raw type, or
// the substitution of one.
func rawReceiver(t types.Type) bool {
	return isRaw(t.NonNull()) || t.K == types.Class && t.A != nil && t.A.Len() > 0 && t.A.List[0].Raw
}

// warnOfVar returns the nullability, for warnings, of variable v: a Java
// field's, or that of the initializer of a val or a property of the
// file without a declared type (noteWarnVar).
func (c *Checker) warnOfVar(v *types.VarSym) types.WarnNull {
	switch {
	case v.WarnNull != types.WarnNone:
		return v.WarnNull
	case v.NotNullColl:
		return types.WarnNotNull
	}
	return c.warnVars[v]
}

// warnOfRet returns the nullability, for warnings, of the result of Java
// method f: that annotations kotlinc only warns by give it, or not null
// for a Java collection that an annotation makes not null, which stays
// a platform type (see types.FunSym.NotNullRet).
func warnOfRet(f *types.FunSym) types.WarnNull {
	if f.WarnRet == types.WarnNone && f.NotNullRet {
		return types.WarnNotNull
	}
	return f.WarnRet
}

// noteWarnVar records the nullability, for warnings, of the value of
// init, which variable v is initialized with and has the type of. A
// local var isn't: kotlinc's smart casts after its assignments may give
// it another type.
func (c *Checker) noteWarnVar(v *types.VarSym, ref *syntax.TypeRef, init syntax.Expr) {
	if v == nil || ref != nil || init == nil || v.Kind == types.Local && v.Mutable {
		return
	}
	if w := c.warnOfExpr(init); w != types.WarnNone {
		if c.warnVars == nil {
			c.warnVars = map[*types.VarSym]types.WarnNull{}
		}
		c.warnVars[v] = w
	}
	t := c.warnTypeOfExpr(init)
	if t == nil {
		t = c.lambdaWarnType(init)
	}
	if t != nil {
		if c.warnTypes == nil {
			c.warnTypes = map[*types.VarSym]types.Type{}
		}
		c.warnTypes[v] = *t
	}
}

// noteWarnProps records the nullability, for warnings, of the file's
// properties without declared types (noteWarnVar), before the code that
// reads them is walked.
func (c *Checker) noteWarnProps(decls []syntax.Decl) {
	for _, d := range decls {
		switch d := d.(type) {
		case *syntax.PropDecl:
			if !d.Generated && d.Getter == nil && d.DelegateOf == nil {
				c.noteWarnVar(d.Sym, d.Type, d.Init)
			}
		case *syntax.ClassDecl:
			c.noteWarnProps(d.Members)
		}
	}
}

// nullableForWarning reports whether the value of e is nullable by Java
// annotations kotlinc only warns by.
func (c *Checker) nullableForWarning(e syntax.Expr) bool {
	return c.warnOfExpr(e) == types.WarnNullable
}

// receiverWarning warns of receiver x of a call or a property read that
// can't take null, if it is nullable by Java annotations.
func (c *Checker) receiverWarning(x syntax.Expr) {
	if x != nil && c.nullableForWarning(x) {
		c.receiverWarningAt(x, syntax.StartPos(x))
	}
}

// receiverWarningAt reports RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
// of receiver x, nullable by Java annotations, at p.
func (c *Checker) receiverWarningAt(x syntax.Expr, p syntax.Pos) {
	c.warnf(p, "RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS",
		"Unsafe call on receiver of nullable type '%s'. Consider using a safe call '?.' or non-null asserted call '!!.'.", x.Type().Nullable())
}

// typeMismatchWarning warns of value x, passed or assigned to a Java
// parameter or field of nullability w for warnings or to a declaration of
// Kotlin type t, if it can be null where the annotations or t say it
// can't.
func (c *Checker) typeMismatchWarning(x syntax.Expr, w types.WarnNull, t types.Type) {
	c.typeMismatchWarningIn(x, w, kotlinNonNull(t), t, x)
}

// typeMismatchWarningAt is typeMismatchWarning, reported at the start of
// at: the call an implicit context argument x is passed by.
func (c *Checker) typeMismatchWarningAt(x syntax.Expr, w types.WarnNull, t types.Type, at syntax.Expr) {
	c.typeMismatchWarningIn(x, w, kotlinNonNull(t), t, at)
}

// declMismatchWarning is typeMismatchWarning for value x of a declaration
// of type t, a variable's or a function's, whose type parameters are
// fixed there: a T, which may stand for a nullable type, still doesn't
// take a nullable value.
func (c *Checker) declMismatchWarning(x syntax.Expr, w types.WarnNull, t types.Type) {
	c.typeMismatchWarningIn(x, w, kotlinNonNull(t) || t.IsParam() && !t.N && !t.P, t, x)
}

// typeMismatchWarningIn is typeMismatchWarning, where nonNull says
// whether the Kotlin type t is one null isn't of, reported at the start
// of at.
func (c *Checker) typeMismatchWarningIn(x syntax.Expr, w types.WarnNull, nonNull bool, t types.Type, at syntax.Expr) {
	if x == nil || c.hasErrorAt(syntax.StartPos(at), "") || c.mutabilityMismatchWarning(x, t, at) {
		// Not of a value already reported as a mismatch, as K2 reports
		// one diagnostic of an argument: a @ReadOnly @Nullable list
		// passed for a MutableList<String>, whose read-only type is
		// strict and whose nullability only warns.
		return
	}
	bad := false
	switch {
	case w == types.WarnNotNull:
		xt := unchecked(x).Type()
		// A T? too, which null is of, unlike T & Any.
		bad = c.nullableForWarning(x) || !xt.P && xt.N && xt.K != types.Invalid
	case w == types.WarnNone && nonNull:
		bad = c.nullableForWarning(x)
	}
	if bad {
		// The types as the annotations make them: kotlinc's enhanced
		// types for warnings.
		actual := x.Type()
		if actual.P {
			actual = actual.Nullable()
		}
		c.warnf(syntax.StartPos(at), "TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS",
			"Java type mismatch: inferred type is '%s', but '%s' was expected.", actual, t.NonNull())
	}
}

// typeMismatchWarningText warns of x, passed where Java annotations
// kotlinc only warns by want a value that isn't null, if it may be null,
// as typeMismatchWarningIn does, where want names the type expected.
func (c *Checker) typeMismatchWarningText(x syntax.Expr, want string) {
	xt := unchecked(x).Type()
	if !c.nullableForWarning(x) && (xt.P || !xt.N || xt.K == types.Invalid) {
		return
	}
	actual := x.Type()
	if actual.P {
		actual = actual.Nullable()
	}
	c.warnf(syntax.StartPos(x), "TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS",
		"Java type mismatch: inferred type is '%s', but '%s' was expected.", actual, want)
}

// kotlinNonNull reports whether t is a Kotlin type that null isn't of: not
// a platform type or one of a type parameter, which may stand for a
// nullable type.
func kotlinNonNull(t types.Type) bool {
	return t.K != types.Invalid && !t.IsParam() && definitelyNonNull(t)
}

// nonNullBuiltins are the builtin functions and properties, which calls
// may have no FunSym of, that are members of their receivers' classes, or
// extensions of types that aren't nullable.
var nonNullBuiltins = map[types.Builtin]bool{
	types.StrLength: true, types.StrIsEmpty: true, types.StrUppercase: true, types.StrLowercase: true,
	types.StrSubstring: true, types.ToInt: true, types.ToLong: true, types.ToDouble: true, types.ToChar: true,
	types.ToFloat: true, types.ToByte: true, types.ToShort: true, types.StrGet: true, types.StrToCharArray: true,
	types.CharCode: true, types.CharMethod: true, types.EntryKey: true, types.EntryValue: true, types.Bitwise: true,
	types.OperatorFun: true, types.ArrayGet: true, types.ArraySet: true, types.ArraySize: true, types.ArrayClone: true,
	types.MapSet: true,
}

// takesNonNullReceiver reports whether f, called on an explicit
// receiver, needs one that isn't null: a member, but Any's, which a
// nullable receiver calls the extensions of, or an extension on a type
// that isn't nullable.
func takesNonNullReceiver(f *types.FunSym) bool {
	if f == nil {
		return false
	}
	if f.Ext {
		return kotlinNonNull(f.Recv)
	}
	switch f.Name {
	case "equals", "hashCode", "toString":
		return false
	}
	return !f.Static
}

// callTakesNonNull reports whether call x, of an operator, needs a
// receiver that isn't null: see takesNonNullReceiver.
func callTakesNonNull(x *syntax.Call) bool {
	if x.Sym == nil {
		return nonNullBuiltins[x.Builtin]
	}
	return takesNonNullReceiver(x.Sym)
}

// javaNullWarnings warns of node n of the walk by Java annotations that
// kotlinc only warns by.
func (c *Checker) javaNullWarnings(n any, callees map[*syntax.Member]bool) {
	switch n := n.(type) {
	case *syntax.LocalFun:
		c.javaNullFunWarnings(n.Decl)
	case *syntax.VarStmt:
		c.noteWarnVar(n.Sym, n.Type, n.Init)
		if n.Type != nil && n.Sym != nil && n.Delegate == nil {
			c.declMismatchWarning(n.Init, types.WarnNone, n.Sym.Type)
		}
	case *syntax.When:
		// when (val x: J = e): a declaration of type J, as a val's.
		if n.SubjType != nil && n.SubjSym != nil && n.Subject != nil {
			c.noteWarnVar(n.SubjSym, n.SubjType, n.Subject)
			c.declMismatchWarning(n.Subject, types.WarnNone, n.SubjSym.Type)
		}
	case *syntax.Call:
		c.callNullWarnings(n)
	case *syntax.Member:
		if !callees[n] && !n.Safe && n.X != nil && n.Static == nil {
			switch {
			case n.Builtin != types.NotBuiltin:
				// A builtin property of a String, a Char or an array.
				if nonNullBuiltins[n.Builtin] {
					c.receiverWarning(n.X)
				}
			case n.Getter != nil:
				if takesNonNullReceiver(n.Getter) {
					c.receiverWarning(n.X)
				}
			case n.Prop != nil && n.Prop.Kind == types.Prop && n.Prop.Owner != nil:
				if d, ok := n.Prop.Decl.(*syntax.PropDecl); !ok || d.Recv == nil {
					c.receiverWarning(n.X)
				}
			}
		}
	case *syntax.Index:
		if n.Call == nil || callTakesNonNull(n.Call) {
			c.receiverWarning(n.X)
		}
	case *syntax.Unary:
		switch n.Op {
		case syntax.MINUS, syntax.PLUS, syntax.NOT, syntax.INC, syntax.DEC:
			if n.Call == nil && n.X.Type().NonNull().IsPrimitive() || n.Call != nil && callTakesNonNull(n.Call) {
				c.receiverWarning(n.X)
			}
		}
	case *syntax.Binary:
		c.binaryNullWarnings(n)
	case *syntax.Assign:
		c.assignNullWarnings(n)
	case *syntax.If:
		c.typeMismatchWarning(n.Cond, types.WarnNone, types.BoolType)
	case *syntax.While:
		c.typeMismatchWarning(n.Cond, types.WarnNone, types.BoolType)
	case *syntax.Jump:
		if n.Kind == syntax.THROW {
			c.typeMismatchWarning(n.X, types.WarnNone, n.X.Type().NonNull())
		}
	case *syntax.For:
		if n.Iter == nil || takesNonNullReceiver(n.Iter) {
			c.receiverWarning(n.Range)
		}
	}
}

// callNullWarnings warns of call x's receiver and arguments.
func (c *Checker) callNullWarnings(x *syntax.Call) {
	f := x.Sym
	if x.Value != nil || x.FromRef {
		return
	}
	if f == nil {
		if m, ok := x.Fun.(*syntax.Member); ok && !m.Safe && m.X != nil && nonNullBuiltins[x.Builtin] {
			c.receiverWarning(m.X)
			if x.Builtin == types.OperatorFun && len(x.Args) == 1 && x.Args[0].Type().NonNull().IsPrimitive() {
				// 1.plus(x), which takes a number.
				c.typeMismatchWarning(x.Args[0], types.WarnNone, x.Args[0].Type().NonNull())
			}
		}
		return
	}
	if x.Invoke {
		// The value of a function type that is called.
		if !x.Recv {
			c.receiverWarning(x.Fun)
		}
		return
	}
	c.noteLambdaWarns(x, f)
	c.noteSAMWarnMuts(x, f)
	c.contextWarnings(x, f)
	c.concurrentMapWarnings(x, f)
	if m, ok := x.Fun.(*syntax.Member); ok && !m.Safe && m.X != nil && m.Static == nil && takesNonNullReceiver(f) {
		if this, ok := m.X.(*syntax.This); ok && this.Implicit {
			// An implicit receiver, which kotlinc reports the call of.
			if c.nullableForWarning(this) {
				c.receiverWarningAt(this, syntax.StartPos(x))
			}
		} else {
			c.receiverWarning(m.X)
		}
	}
	if m, ok := x.Fun.(*syntax.Member); ok && !m.Safe && m.X != nil && m.Static == nil {
		if f.Ext {
			// An extension of a mutable collection, as plusAssign, but
			// for one of kotlin.collections that an overload of the
			// read-only collection has, as asReversed: as kotlinc's
			// shouldSuppressWarningForExtensionReceiver.
			if !c.readOnlyOverload(m.X, f) {
				c.mutabilityMismatchWarning(m.X, c.extRecvOf(m.X, f), m.X)
			}
		} else {
			c.receiverMutabilityWarning(m.X, f)
		}
	}
	for k, a := range x.Args {
		i := k
		if x.ArgMap != nil {
			if k >= len(x.ArgMap) {
				break
			}
			i = x.ArgMap[k]
		}
		if i < 0 || i >= len(f.Params) || f.Params[i].Vararg {
			continue
		}
		p := f.Params[i]
		if p.WarnArg && p.Type.Param().WarnBound == types.WarnNotNull && !c.warnNullableSuperArg(x, p) {
			// T & Any: no nullable argument, whatever T stands for.
			c.nonNullParamWarning(x, f, p, a)
			continue
		}
		if p.WarnArg {
			c.warnArgWarning(x, p, a)
			continue
		}
		if p.WarnElems != nil {
			c.elemsWarning(a, p)
		}
		c.typeMismatchWarning(a, p.WarnNull, c.explicitArgType(x, f, p.Type))
	}
}

// binaryNullWarnings warns of the operands of x: those of an operator
// call, of arithmetic and comparisons of primitives, and of && and ||.
func (c *Checker) binaryNullWarnings(x *syntax.Binary) {
	switch x.Op {
	case syntax.AND, syntax.OR:
		c.typeMismatchWarning(x.X, types.WarnNone, types.BoolType)
		c.typeMismatchWarning(x.Y, types.WarnNone, types.BoolType)
		return
	}
	if x.Call != nil {
		if x.Call.Sym == nil {
			if callTakesNonNull(x.Call) {
				c.receiverWarning(x.X)
			}
			return
		}
		// The receiver is x.X, but of in and !in, x.Y.
		recv, arg := x.X, x.Y
		if x.Op == syntax.IN || x.Op == syntax.NOT_IN {
			recv, arg = x.Y, x.X
		}
		if takesNonNullReceiver(x.Call.Sym) {
			c.receiverWarning(recv)
		}
		if f := x.Call.Sym; len(f.Params) == 1 && !f.Params[0].Vararg {
			c.typeMismatchWarning(arg, f.Params[0].WarnNull, f.Params[0].Type)
		}
		return
	}
	switch x.Op {
	case syntax.PLUS, syntax.MINUS, syntax.STAR, syntax.SLASH, syntax.PERCENT, syntax.LT, syntax.GT, syntax.LE, syntax.GE:
		if x.OpType.IsPrimitive() && x.X.Type().NonNull().IsPrimitive() && x.Y.Type().NonNull().IsPrimitive() {
			c.receiverWarning(x.X)
			c.typeMismatchWarning(x.Y, types.WarnNone, x.Y.Type().NonNull())
		}
	}
}

// assignNullWarnings warns of assignment x's value, assigned to a Java
// field or a Kotlin variable, or of its target, the receiver of a
// compound assignment's operator.
func (c *Checker) assignNullWarnings(x *syntax.Assign) {
	if x.Op != syntax.ASSIGN {
		if x.OpType.IsPrimitive() && x.Target.Type().NonNull().IsPrimitive() {
			c.receiverWarning(x.Target)
			c.typeMismatchWarning(x.Value, types.WarnNone, x.Value.Type().NonNull())
		}
		return
	}
	switch t := unchecked(x.Target).(type) {
	case *syntax.Member:
		switch {
		case t.Safe:
		case t.Field != nil:
			c.typeMismatchWarning(x.Value, t.Field.WarnNull, t.Field.Type)
		case t.Setter != nil:
			if len(t.Setter.Params) == 1 {
				c.typeMismatchWarning(x.Value, t.Setter.Params[0].WarnNull, t.Setter.Params[0].Type)
			}
		case t.Prop != nil && t.Call == nil:
			c.typeMismatchWarning(x.Value, t.Prop.WarnNull, t.Prop.Type)
		}
	case *syntax.Ident:
		if t.Sym != nil && t.Member == nil && t.Call == nil {
			c.declMismatchWarning(x.Value, t.Sym.WarnNull, t.Sym.Type)
		}
	case *syntax.Index:
		if t.Call == nil || callTakesNonNull(t.Call) {
			c.receiverWarning(t.X)
		}
	}
}

// javaNullDeclWarnings warns of the declarations' values, the
// initializers of properties, the default values of parameters and the
// bodies of functions, of declared types that null isn't of.
func (c *Checker) javaNullDeclWarnings(decls []syntax.Decl) {
	for _, d := range decls {
		switch d := d.(type) {
		case *syntax.PropDecl:
			if !d.Generated && d.Type != nil && d.Sym != nil && d.DelegateOf == nil {
				c.declMismatchWarning(d.Init, types.WarnNone, d.Sym.Type)
			}
			if !d.Generated {
				c.delegateWarnings(d)
			}
			c.javaNullFunWarnings(d.Getter)
		case *syntax.FunDecl:
			c.javaNullFunWarnings(d)
		case *syntax.ClassDecl:
			c.javaNullDeclWarnings(d.Members)
		}
	}
}

// javaNullFunWarnings warns of function d's parameters' default values
// and expression body.
func (c *Checker) javaNullFunWarnings(d *syntax.FunDecl) {
	if d == nil || d.Generated || d.Sym == nil {
		return
	}
	for i, p := range d.Params {
		if p.Default != nil && i < len(d.Sym.Params) {
			c.declMismatchWarning(p.Default, types.WarnNone, d.Sym.Params[i].Type)
		}
	}
	if d.ExprBody != nil && d.Ret != nil {
		c.declMismatchWarning(d.ExprBody, types.WarnNone, d.Sym.Ret)
	}
}

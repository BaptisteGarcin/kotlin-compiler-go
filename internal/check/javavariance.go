package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// javaVariances checks the arguments of a call x of cl's function, whose
// parameter types are param(i), with javaVariance, and their names.
func (c *Checker) javaVariances(x *syntax.Call, cl *callee, param func(i int) types.Type) {
	if cl.f.Owner == nil || !isJavaClass(cl.f.Owner) {
		return
	}
	c.javaNamedArgs(x, cl.f)
	for i, a := range x.Args {
		if _, ok := a.(*syntax.Lambda); !ok {
			c.javaVariance(cl.f, cl.param(i), a, param(i))
		}
	}
}

// javaVariance checks an argument a of a call of a Java function f, for
// a parameter p whose type, with the call's type arguments, is want. As
// in K2 (FirJavaGenericVarianceViolationTypeChecker), a Java collection
// parameter is a platform type that takes a read-only collection, List<T>
// for java.util.List<T>, but a mutable one only of its exact element
// type: a MutableList<String> passed for a List<Object> would let the Java
// code add any object to it (JAVA_TYPE_MISMATCH).
func (c *Checker) javaVariance(f *types.FunSym, p *types.VarSym, a syntax.Expr, want types.Type) {
	if f == nil || f.Owner == nil || !isJavaClass(f.Owner) || p.Vararg {
		return
	}
	// A Java collection type with type arguments: raw ones take anything.
	if !want.P || want.K != types.Class || want.A == nil || want.C.ReadOnly == nil {
		return
	}
	t := a.Type()
	if t.K != types.Class && !t.IsParam() {
		return
	}
	// A value of another class than the mutable collection's, as a
	// read-only List, is what the platform type takes.
	if _, ok := c.asSuper(t.NonNull(), want.C); !ok {
		return
	}
	lower := want // the platform type's lower bound, nullable
	lower.P, lower.N = false, true
	if !c.subtype(dropOut(t, true), lower) {
		c.errorf(a.Pos(), "JAVA_TYPE_MISMATCH", "Java type mismatch: expected '%s' but found '%s'. Use explicit cast.", want, t)
	}
}

// dropOut returns t with its out projections in covariant positions as
// invariant arguments, and its star projections there as Any?: K2 compares
// a collection's type with the parameter's without them, since what the
// check is about is the element type, not whether it can be written.
func dropOut(t types.Type, covariant bool) types.Type {
	if t.K != types.Class || t.A == nil {
		return t
	}
	args := make([]types.Arg, t.A.Len())
	copy(args, t.A.List)
	for i, a := range args {
		switch a.V {
		case types.Out:
			if covariant {
				args[i] = types.Arg{T: a.T}
			}
		case types.Star:
			if covariant {
				args[i] = types.Arg{T: types.AnyType.Nullable()}
			}
		case types.In:
			args[i].T = dropOut(a.T, !covariant)
		}
	}
	t.A = types.MakeArgs(args)
	return t
}

// flexArg returns t, the declared type of a Java method's parameter, with
// the call's type arguments sub, those of the method's type parameters
// tps that are platform types inside it, T! of a Class<T>, as K2's
// (T & Any .. T?): for a T given as String?, the parameter takes a
// Class<String> and a Class<String?>, though a Kotlin function's
// Class<T>, or a Java one's of its class's T, only takes the second. A
// Java collection's stay as given, for javaVariance. It reports whether
// there are any.
func flexArg(t types.Type, tps []*types.TypeParamSym, sub types.Subst) (types.Type, bool) {
	found := false
	if t.K == types.Class && t.C.ReadOnly != nil {
		return t, false
	}
	var in func(t types.Type) types.Type
	in = func(t types.Type) types.Type {
		if t.K != types.Class || t.A == nil {
			return t
		}
		args := slices.Clone(t.A.List)
		for i, a := range args {
			if a.V == types.Star || a.Raw {
				continue
			}
			if a.T.K != types.TypeParam || !a.T.P || !slices.Contains(tps, a.T.Param()) {
				args[i].T = in(a.T)
				continue
			}
			if b, ok := sub[a.T.Param()]; ok && b.V == types.Inv && !b.Raw && b.T.N && !b.T.P {
				args[i].T, found = b.T.NonNull().Platform(), true
			}
		}
		t.A = types.MakeArgs(args)
		return t
	}
	t = in(t)
	return sub.ApplyIn(t), found
}

// expectsType reports whether argument a is one whose type the
// parameter's may decide, a lambda or a call: { x -> } for a J<String?>
// has a String? parameter, whatever else the parameter takes.
func expectsType(a syntax.Expr) bool {
	switch unchecked(a).(type) {
	case *syntax.Ident, *syntax.Member, *syntax.This, *syntax.As:
		return false
	}
	return true
}

// javaClassFits reports whether x is k.java of a KClass<C>, of type from,
// where a Class<C?>, to, is expected: K2 infers the T of KClass<T>.java,
// which has no bound though KClass's does, as C or as C?. It does so for
// no other Class<C>, a variable's or javaObjectType.
func (c *Checker) javaClassFits(x syntax.Expr, from, to types.Type) bool {
	m, ok := unchecked(x).(*syntax.Member)
	if !ok || m.Name != "java" {
		return false
	}
	if lit, ok := unchecked(m.X).(*syntax.ClassLit); ok {
		if lit.Bound {
			return false
		}
	} else if k := m.X.Type(); k.K != types.Class || k.C.Name != "kotlin/reflect/KClass" {
		return false
	}
	if from.K != types.Class || to.K != types.Class || from.C != to.C || from.C.Name != "java/lang/Class" || from.A.Len() != 1 || to.A.Len() != 1 {
		return false
	}
	f, t := from.A.Get(0), to.A.Get(0)
	return f.V == types.Inv && t.V == types.Inv && t.T.N && !t.T.P && c.sameType(f.T.Nullable(), t.T)
}

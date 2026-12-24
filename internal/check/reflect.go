package check

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Class literals.

// classLit checks X::class or x::class, and with java, X::class.java,
// which is the java.lang.Class itself and needs no standard library.
func (c *Checker) classLit(x *syntax.ClassLit, java bool) types.Type {
	x.Java = java
	var t types.Type
	if x.Ref != nil && !c.valueLHS(x.Ref) {
		t = c.classLitType(x.Ref, false)
	} else if name, ok := c.typeName(x.X); x.Ref == nil && ok {
		t = c.classLitType(&syntax.TypeRef{P: x.X.Pos(), Name: name}, false)
	} else {
		var vt types.Type
		if x.Ref != nil {
			// a<T>::class or b?::class of a property a or b: the value,
			// as K2 reads it, whose ? makes its type nullable.
			if vt = c.valueLHSType(x.Ref); x.Ref.Nullable && vt.K != types.Invalid {
				vt = vt.Nullable()
			}
		} else {
			vt = c.value(x.X, noWant)
		}
		if vt.K == types.Invalid {
			return vt
		}
		if types.MayBeNull(vt) && !vt.P {
			c.errorf(x.P, "EXPRESSION_OF_NULLABLE_TYPE_IN_CLASS_LITERAL_LHS", "expression in a class literal has a nullable type '%s', use !! to make the type non-nullable", vt)
			return types.InvalidType
		}
		t, x.Bound = vt.NonNull(), true
	}
	if t.K == types.Invalid && (t.ErrorParam() == nil || java || !c.u.ext.kotlin) {
		return types.InvalidType
	}
	x.Class = t
	var cls *types.ClassSym
	if java {
		cls = c.u.ext.class("java/lang/Class")
	} else if c.u.ext.kotlin {
		cls = c.u.ext.class("kotlin/reflect/KClass")
	} else {
		c.errorf(x.P, "", "class literals need the Kotlin standard library; use ::class.java for the Java class")
		return types.InvalidType
	}
	if cls == nil {
		c.errorf(x.P, "", "class literals need java.lang.Class and kotlin.reflect.KClass on the class path")
		return types.InvalidType
	}
	arg := types.Arg{T: t}
	if t.IsParam() && !x.Bound {
		// T::class of a reified T is a KClass<T & Any>, as in K2, and
		// T::class.java is both a Class<T> and a Class<T & Any>.
		if arg.T = t.NonNull(); java && arg.T.D {
			arg.T = t.Platform()
		}
	}
	if x.Bound {
		arg.V = types.Out // the value's class may be a subclass
	}
	return types.GenericType(cls, []types.Arg{arg})
}

// typeName returns the name x spells if it names a type rather than a
// value: String, a.b.C, Outer.Nested.
func (c *Checker) typeName(x syntax.Expr) (string, bool) {
	var parts []string
	for {
		switch e := x.(type) {
		case *syntax.Member:
			if e.Safe {
				return "", false
			}
			parts = append(parts, e.Name)
			x = e.X
			continue
		case *syntax.Ident:
			if c.isVar(e.Name) || len(parts) == 0 && c.implicitExtProp(e.Name) {
				return "", false
			}
			parts = append(parts, e.Name)
		default:
			return "", false
		}
		break
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	name := strings.Join(parts, ".")
	if len(parts) == 1 && (kotlinTypes[name] || c.lookupTypeParam(name) != nil) {
		return name, true
	}
	if len(parts) == 2 && parts[0] == "kotlin" && kotlinTypes[parts[1]] && !c.isVar("kotlin") {
		return name, true // kotlin.String::class, the built-in type
	}
	return name, c.lookupClass(name) != nil || c.lookupAlias(name) != nil
}

// nestedShadowsTypeParam reports whether, on the left of ::, name is a
// class nested in the class whose type parameter tp is: K2 resolves the
// left side as an expression, where the class's nested classes come
// before its type parameters, so in class C<A> { inner class A<K> } the
// A of A<K>::B is the inner class, while a type A<K> is the type
// parameter. So does a local class.
func (c *Checker) nestedShadowsTypeParam(name string, tp *types.TypeParamSym) bool {
	if strings.Contains(name, ".") {
		return false
	}
	cls := c.lookupClass(name)
	if cls == nil {
		return false
	}
	owner, ok := tp.Owner.(*types.ClassSym)
	if !ok || owner == nil {
		// A local class of a function body, which is in scope after the
		// function's type parameters: class A in fun <A> f().
		return cls.Local && !cls.Anonymous
	}
	for k := cls.Outer; k != nil; k = k.Outer {
		if k == owner {
			return true
		}
	}
	return false
}

// classOverParam reports whether the left side ref of a class literal,
// which names type parameter tp, names a class instead: as in K2, T::class
// of a type parameter that isn't reified is a class named T in scope, if
// there is one, fun <T> f() { T::class } in a class with a nested class T.
func (c *Checker) classOverParam(ref *syntax.TypeRef, tp *types.TypeParamSym, callable bool) bool {
	if tp.Reified || callable || ref.Args != nil || ref.Outer != nil || strings.Contains(ref.Name, ".") {
		return false
	}
	return c.lookupClass(ref.Name) != nil
}

// classLitType resolves the class on the left of :: in a class literal or,
// if ref, a callable reference. A generic class without type arguments is
// star-projected: List::class is a KClass<List<*>>. In class literals,
// only arrays take other type arguments.
func (c *Checker) classLitType(ref *syntax.TypeRef, callable bool) types.Type {
	// As in K2, a name that star imports give two classifiers of isn't
	// ambiguous here: HashMap::class is kotlin.collections.HashMap's.
	defer func(old bool) { c.starFallback = old }(c.starFallback)
	c.starFallback = true
	if tp := c.lookupTypeParam(ref.Name); tp != nil && !c.nestedShadowsTypeParam(ref.Name, tp) && !c.classOverParam(ref, tp, callable) {
		if ref.Nullable && !callable {
			c.errorf(ref.P, "NULLABLE_TYPE_IN_CLASS_LITERAL_LHS", "type in a class literal must not be nullable")
			return types.InvalidType
		}
		if tp.Reified && !callable {
			if len(ref.Args) > 0 {
				// R<Int>::class: kotlinc's FirClassLiteralChecker leaves
				// them out, until Kotlin 2.6 with a warning.
				p := ref.ArgsP
				if p == (syntax.Pos{}) {
					p = ref.Args[0].P
				}
				c.uselessArgs(p, "TYPE_ARGUMENTS_NOT_ALLOWED_WARNING", "type arguments are not allowed for type parameters")
			}
			return types.ParamType(tp) // known in each copy of the function
		}
		if callable {
			c.errorf(ref.P, "CALLABLE_REFERENCE_LHS_NOT_A_CLASS", "left-hand side of callable reference cannot be a type parameter")
			return types.InvalidType
		}
		c.errorf(ref.P, "TYPE_PARAMETER_AS_REIFIED", "cannot use '%s' as reified type parameter", ref.Name)
		return types.ParamErrorType(tp) // KClass<T> is then K2's KClass<ERROR>
	}
	if o := ref.Outer; o != nil && o.Outer == nil && c.packageQualifierArgs(ref) {
		// org.example<Int>.foo.A::class: kotlinc 2.5 doesn't resolve a
		// package with type arguments
		// (ForbidAnnotationsTypeArgumentsAndParenthesesForPackageQualifier).
		p := o.P
		if len(o.Parts) > 0 {
			p = o.Parts[len(o.Parts)-1]
		}
		c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference '%s'", o.Name[strings.LastIndex(o.Name, ".")+1:])
		return types.InvalidType
	}
	written := ref.Args != nil || ref.Outer != nil
	args := ref.Args   // as written, before stars are added
	starAlias := false // a generic typealias written without arguments, given stars
	if !written && !kotlinTypes[ref.Name] {
		if cls := c.lookupClass(ref.Name); cls != nil && ensured(cls).TypeParams != nil && cls.Inner && cls.OuterParams > 0 && !callable {
			return starInner(cls) // Outer.Inner::class, for Outer<T>
		} else if own, _ := localOwnParams(cls); cls != nil && (len(cls.TypeParams) > 0 || c.genericAlias(ref.Name)) || cls == nil && !callable && c.genericAlias(ref.Name) {
			// Of a typealias of a built-in class, Z::class for typealias
			// Z<T> = String, but not Z::length, which kotlinc rejects.
			n := len(own)
			if cls != nil && cls.Inner && n == cls.OuterParams {
				// Inner::f in Outer<T>'s code, of an Inner without type
				// parameters of its own: the outer classes' are in scope.
				n = 0
			}
			if a := c.lookupAlias(ref.Name); a != nil {
				// A typealias takes its own type parameters, none for
				// typealias Direct = Pair<String, Int>.
				n = len(a.TypeParams)
			}
			stars := make([]*syntax.TypeArg, n)
			for i := range stars {
				stars[i] = &syntax.TypeArg{P: ref.P, Variance: types.Star}
			}
			if n > 0 {
				ref = &syntax.TypeRef{P: ref.P, Name: ref.Name, Args: stars, Nullable: ref.Nullable}
				starAlias = c.lookupAlias(ref.Name) != nil
			}
		}
	}
	if !callable && args != nil {
		if t, ok := c.getClassArgsWarning(ref); ok {
			return t
		}
	}
	if !callable && !written {
		if t, ok := c.starClassLit(ref); ok {
			return t
		}
	}
	// A local class that captures type parameters is checked as written
	// even without arguments (see applyTypeArgs).
	_, hidden := localOwnParams(c.lookupClass(ref.Name))
	old, oldLit, oldRef := c.refLHS, c.classLitLHS, c.classLitRef
	// So is a typealias nested in a class of a local class, which takes
	// the classes' type parameters (see localOuterArgsRequired).
	localNested := false
	if a := c.lookupAlias(ref.Name); a != nil && a.Local && a.Outer != nil {
		localNested = true
	}
	c.refLHS, c.classLitLHS = callable && (written || len(hidden) > 0 || localNested), true
	if !callable {
		c.classLitRef = ref
	}
	t := c.resolveType(ref)
	c.refLHS, c.classLitLHS, c.classLitRef = old, oldLit, oldRef
	if t.K == types.Invalid && !callable && args != nil {
		// A typealias whose expansion doesn't use its parameters is
		// warned of whether or not its arguments resolve, as in K2:
		// OutClassInObjectWithT<T>::class, where T is unresolved.
		if a := c.lookupAlias(ref.Name); a != nil && a.Resolved && a.Type.K != types.Invalid && len(ref.Args) == len(a.TypeParams) && !a.Type.N && !a.Type.IsArray() {
			c.uselessAliasArgs(ref, a.Type)
		}
	}
	if t.K == types.Invalid || callable {
		return t
	}
	if starAlias {
		c.starAliasBounds(t, ref.P)
	}
	if t.N {
		// A?::class, or a typealias of a nullable type.
		c.errorf(ref.P, "NULLABLE_TYPE_IN_CLASS_LITERAL_LHS", "type in a class literal must not be nullable")
		return types.InvalidType
	}
	if args != nil && c.uselessAliasArgs(ref, t) {
		return t
	}
	if t.IsArray() {
		// As kotlinc, an array's elements must be known at run time:
		// Array<Int?> and Array<Array<Any?>?>, not Array<T> or
		// Array<List<String>>.
		if args != nil && !classLitArray(t) { // Array::class is fine
			// Of its type all the same, as K2: KClass<Array<Any>> of
			// Array<*>::class is a mismatch too.
			c.errorf(ref.P, "CLASS_LITERAL_LHS_NOT_A_CLASS", "only classes are allowed on the left hand side of a class literal")
			return t
		}
		return t
	}
	if ref.Outer != nil || len(args) > 0 {
		// A<*>::class too: only A::class is.
		c.errorf(ref.P, "CLASS_LITERAL_LHS_NOT_A_CLASS", "only classes are allowed on the left hand side of a class literal")
		return types.InvalidType
	}
	if t.K == types.Class && t.C != nil && t.C == c.u.nonError {
		// As K2's FirClassLiteralChecker, of the class a typealias
		// expands to too.
		c.errorf(ref.P, "NON_ERROR_GET_CLASS_CALL", "Class literal on 'NonError' is not supported.")
	}
	return t
}

// starClassLit resolves the simple name on a class literal's left side
// that the file's star imports give several classes of, as K2 resolves it
// as an expression first: to the one whose companion object is a value,
// A::class for the only A with a companion, which is still A's class, or
// OVERLOAD_RESOLUTION_AMBIGUITY if several have one, or NONE_APPLICABLE
// if none has and no default import gives the name, which would then.
// It reports false if the name isn't such, or names a typealias or a
// generic class.
func (c *Checker) starClassLit(ref *syntax.TypeRef) (types.Type, bool) {
	_, vals, ok := c.starClasses(ref.Name)
	if !ok {
		return types.InvalidType, false
	}
	switch {
	case len(vals) == 1:
		return types.ClassType(vals[0]), true
	case len(vals) > 1:
		c.errorf(ref.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is a classifier of more than one star import", ref.Name)
		return types.InvalidType, true
	case !c.defaultClassifier(ref.Name):
		c.errorf(ref.P, "NONE_APPLICABLE", "none of the following candidates is applicable: none of the classifiers named %s that star imports give is a value", ref.Name)
		return types.InvalidType, true
	}
	return types.InvalidType, false
}

// starClasses returns the classes, none generic, that the file's star
// imports give simple name name, if they give several and no typealias,
// and those of them whose companion objects, or which, are values.
func (c *Checker) starClasses(name string) (cls, vals []*types.ClassSym, ok bool) {
	for _, k := range c.starClassifiers(name) {
		if k.alias != nil {
			return nil, nil, false
		}
		if !hiddenClass(k.cls) {
			if len(ensured(k.cls).TypeParams) > 0 {
				return nil, nil, false
			}
			cls = append(cls, k.cls)
			if objectOf(k.cls) != nil {
				vals = append(vals, k.cls)
			}
		}
	}
	return cls, vals, len(cls) > 1
}

// genericAlias reports whether name is a typealias with type parameters.
func (c *Checker) genericAlias(name string) bool {
	a := c.lookupAlias(name)
	return a != nil && len(a.TypeParams) > 0
}

// packageQualifierArgs reports whether the type arguments of ref's outer
// segment, of a class literal's or a callable reference's left side, are
// on a package: org.example<Int> of org.example<Int>.foo.A, where
// org.example isn't a class and the class is org.example.foo.A.
func (c *Checker) packageQualifierArgs(ref *syntax.TypeRef) bool {
	o := ref.Outer
	if o.ArgsP.Line == 0 || !strings.HasPrefix(ref.Name, o.Name+".") || c.lookupClass(o.Name) != nil || c.lookupAlias(o.Name) != nil {
		return false
	}
	if !strings.Contains(o.Name, ".") && c.lookupTypeParam(o.Name) != nil {
		return false
	}
	return c.lookupClass(ref.Name) != nil
}

// classLitArray reports whether array type t may be on the left of a class
// literal: its element type is reified, a class without type arguments,
// or such an array.
func classLitArray(t types.Type) bool {
	if t.A.Len() == 0 {
		return true // IntArray
	}
	a := t.A.Get(0)
	switch e := a.T; {
	case a.V == types.Star:
		return false
	case e.K == types.TypeParam:
		return e.Param().Reified
	case e.IsArray():
		return classLitArray(e)
	case e.K == types.Class:
		return e.A.Len() == 0
	}
	return true
}

// starInner returns an inner class's type with all its type arguments,
// its own and its outer classes', star-projected.
func starInner(cls *types.ClassSym) types.Type {
	args := make([]types.Arg, len(cls.TypeParams))
	for i := range args {
		args[i] = types.Arg{V: types.Star}
	}
	return types.GenericType(cls, args)
}

// ensured loads a class's declarations if they aren't yet, and returns it.
func ensured(cls *types.ClassSym) *types.ClassSym {
	cls.Ensure()
	return cls
}

// Callable references.
//
// A callable reference is parsed as a lambda whose parameters and body the
// checker supplies, once it knows the parameter types: ::f becomes
// { p0, p1 -> f(p0, p1) }, C::m { p0, p1 -> p0.m(p1) }, x::m, with x
// evaluated once, { p0 -> x.m(p0) }, and C::p { p0 -> p0.p }. Overload
// resolution, generic inference, default and vararg parameters, Java and
// standard library members, and SAM conversion are then those of calls
// and lambdas, and so are code generation and inlining. The parameter
// types are the expected function type's, or without one, those of the
// only function the reference can name.

// samConvertedArg reports whether the call that reference x's lambda
// makes converts one of the lambda's parameters to a fun interface, which
// kotlinc doesn't do: foo(A::invokeLater) for foo(x: (() -> Unit) -> Unit)
// and Java's static void invokeLater(Runnable).
func samConvertedArg(x *syntax.Lambda) bool {
	if x.Body == nil || len(x.Body.Stmts) == 0 {
		return false
	}
	es, ok := x.Body.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	call, ok := es.X.(*syntax.Call)
	if !ok || call.SAM {
		return false // a fun interface's constructor converts it: ::KRunnable
	}
	for _, a := range call.Args {
		if ch, ok := a.(*syntax.Checked); ok && ch.SAM != nil {
			return true
		}
	}
	return false
}

// refPastVar reports whether x, the call that a reference's lambda makes,
// ::name, goes past variables of the name to a function: a reference
// names no variable to invoke, as fun g(x: Int) is ::g's in val g: (Int)
// -> Int = ::g.
func (c *Checker) refPastVar(name string, x *syntax.Call) bool {
	if !x.FromRef {
		return false
	}
	if c.anyMayTake(c.topFuns(name), x) || c.anyMayTake(c.kotlinFuns(name, false), x) || c.ownCls() != nil && c.anyMayTake(c.javaMethods(c.cls, name), x) {
		return true
	}
	return slices.ContainsFunc(c.recvs, func(r implicitRecv) bool { return c.memberFun(c.scope.narrowed(r.sym), name, x) })
}

// refForm is a way to read a reference: its lambda's parameter types and
// a builder of its body.
type refForm struct {
	params  []types.Type
	body    func() syntax.Expr
	suspend bool // a reference to a suspend function, without an expected type
	// composable is set on a reference to a composable function, which,
	// without an expected function type, is of a composable type, as
	// Compose's compiler plugin types it: val r = ::Item.
	composable bool
}

// checkRef checks a callable reference, as checkLambda does a lambda.
func (c *Checker) checkRef(x *syntax.Lambda, w lambdaWant) ([]types.Type, types.Type, bool) {
	if r := x.Ref; r.Implied {
		r.Bound, r.BoundExpr, r.Implied = nil, nil, false // of the check before
	}
	return c.checkRef1(x, w)
}

// builtinLHS is how the left side of a reference String?::m, of a
// built-in type whose companion has an m, is read.
type builtinLHS uint8

const (
	lhsEither    builtinLHS = iota // as builtinCompanionRef chooses
	lhsCompanion                   // the companion, which the reference is bound to
	lhsType                        // the nullable type, whose value it takes
)

// builtinCompanionRef checks reference x, X?::m of a built-in type X whose
// companion has an m, against expected function type w: as in K2, it is
// bound to the companion, String?::toString for a () -> String, unless
// only a reference that takes an X? fits, for a (String?) -> String.
func (c *Checker) builtinCompanionRef(x *syntax.Lambda, w lambdaWant) ([]types.Type, types.Type, bool) {
	r, n, nw := x.Ref, len(c.errs), len(c.warns)
	w.builtinLHS = lhsCompanion
	ps, rt, ok := c.checkRef1(x, w)
	if len(c.errs) == n {
		return ps, rt, ok
	}
	undo := func() {
		c.errs = c.errs[:n]
		for _, e := range c.warns[nw:] {
			delete(c.warned, warnKey{e.Pos, e.Name, e.Msg})
		}
		c.warns = c.warns[:nw]
		r.Bound, r.BoundExpr = nil, nil
	}
	undo()
	w.builtinLHS = lhsType
	if ps, rt, ok := c.checkRef1(x, w); len(c.errs) == n {
		return ps, rt, ok
	}
	undo()
	// Neither fits: the companion's errors, or for an argument, that
	// none of the candidates does.
	w.builtinLHS = lhsCompanion
	ps, rt, ok = c.checkRef1(x, w)
	if c.lambdaMismatch(x) == "ARGUMENT_TYPE_MISMATCH" {
		c.noneApplicableRef(n, x.P, r, 2)
	}
	return ps, rt, ok
}

// checkRef1 is checkRef, of a reference whose receiver may be implied.
func (c *Checker) checkRef1(x *syntax.Lambda, w lambdaWant) ([]types.Type, types.Type, bool) {
	r := x.Ref
	x.KProp, x.KFun, r.Prop, r.Lib, r.Recv = nil, nil, nil, nil, types.Type{}
	want := w
	c.inRef++
	savedWant := c.refWant
	c.refWant = nil
	if w.known && !w.recover {
		c.refWant = &w
	}
	defer func() { c.inRef--; c.refWant = savedWant }()
	if w.recover {
		return nil, types.InvalidType, false
	}
	p := x.P
	ident := func(name string) syntax.Expr {
		id := &syntax.Ident{Name: name}
		id.P = p
		return id
	}
	member := func(recv syntax.Expr, name string) syntax.Expr {
		m := &syntax.Member{X: recv, Name: name}
		m.P = p
		return m
	}
	spread := -1 // pass this parameter, an array, to a vararg
	// call calls fn with the parameters ps[from:].
	call := func(fn syntax.Expr, ps []types.Type, from int) syntax.Expr {
		cl := &syntax.Call{Fun: fn, RefArgs: ps[from:], FromRef: true, RefNameP: r.NameP}
		cl.P = p
		for i := from; i < len(ps); i++ {
			a := ident(refParam(i))
			if i == spread {
				sp := &syntax.Spread{X: a}
				sp.P = p
				a = sp
			}
			cl.Args = append(cl.Args, a)
		}
		return cl
	}

	// The left side: none, a class (an unbound reference, whose receiver
	// is the first parameter), or a value (bound).
	var recvType types.Type // of an unbound reference
	var recv func() syntax.Expr
	var static *types.ClassSym // a Java class whose static methods can be named
	var nested *types.ClassSym // Outer::Nested, a nested class's constructor
	if r.Bound != nil {
		if v, _ := c.scope.find(r.Bound.Name); v != r.Bound {
			// Bound in a check of the code before, in another scope: see
			// stubInference.
			r.Bound, r.BoundExpr = nil, nil
		}
	}
	var companion syntax.Expr // the companion of a built-in type, String?::hashCode's
	if r.Bound == nil && w.builtinLHS != lhsType {
		companion, _ = c.builtinCompanionLHS(r)
	}
	var st staticLHS
	isStatic := false
	if r.Type == nil || !c.valueLHS(r.Type) {
		st, isStatic = c.staticRefLHS(r)
		if st.typeOnly && !c.checkStaticLHS(st) {
			return nil, types.InvalidType, false // GTObj?::f, of fun Obj?.f()
		}
	}
	switch {
	case r.Type != nil && c.valueLHS(r.Type):
		// a<T>::foo or b?::foo of a property a or b, or of a b that is
		// nothing: as K2 reads it, a reference bound to the value, whose
		// ? is reserved syntax.
		t := c.valueLHSType(r.Type)
		if r.Type.Nullable {
			c.errorf(r.Type.P, "SAFE_CALLABLE_REFERENCE_CALL", "this syntax is reserved for future use: safe callable references")
		}
		if t = c.fixedStub(t); t.K == types.Invalid {
			return nil, types.InvalidType, false
		}
		c.bindRef(r, t)
		id := &syntax.Ident{Name: r.Type.Name}
		id.P = r.Type.P
		r.BoundExpr = id
		recv = func() syntax.Expr { return ident(r.Bound.Name) }
	case isStatic:
		// A static-like member of a class, G<*>::Nested, E?::values (see
		// staticLHS).
		if !c.checkStaticLHS(st) {
			if st.kind == staticNested && c.javaSAMIface(st.nested) {
				c.errorf(r.NameP, "JAVA_SAM_INTERFACE_CONSTRUCTOR_REFERENCE", "Java SAM interface constructor references are prohibited: %s", refString(r))
			}
			return nil, types.InvalidType, false
		}
		switch st.kind {
		case staticNested:
			if e := st.cls; r.Name == "entries" && e.Entries != nil && c.u.ext.kotlin {
				// An enum's entries and its nested class entries's
				// constructor: as in K2, neither wins.
				c.errorf(p, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is both the entries of %s and the constructor of its nested class", refString(r), e.DisplayName())
				return nil, types.InvalidType, false
			}
			nested = st.nested
		case staticObject, staticCompanion:
			// An object's members are bound to it, Registry::find, and
			// so are a companion's, which the class doesn't have nor an
			// extension of it: Level::parse, but B::foo is fun B.foo().
			obj := st.objectLHS()
			c.bindRef(r, c.value(obj, noWant))
			r.BoundExpr = obj
			recv = func() syntax.Expr { return ident(r.Bound.Name) }
		case staticBlock:
			// C::f of a companion block's member or a companion
			// extension, which takes no receiver: the class needs no
			// type arguments.
			args := make([]types.Arg, len(st.cls.TypeParams))
			for i := range args {
				args[i] = types.Arg{V: types.Star}
			}
			recvType, static = types.GenericType(st.cls, args), st.cls
		default:
			// E::valueOf, J::staticMethod.
			recvType = c.classLitType(&syntax.TypeRef{P: st.namePos(), Name: st.name}, true).NonNull()
			static = st.cls
		}
	case companion != nil:
		// String?::hashCode, bound to String's companion (see
		// builtinCompanionLHS).
		if w.known && w.builtinLHS == lhsEither {
			return c.builtinCompanionRef(x, want)
		}
		c.warnf(r.Type.P, "INVALID_QUALIFIER_IN_LHS_OF_CALLABLE_REFERENCE_TO_STATIC_WARNING",
			"qualifiers in left-hand side of bound callable reference cannot have type arguments or '?'. This will become an error in a future release. See: https://youtrack.jetbrains.com/issue/KT-84956")
		c.bindRef(r, c.value(companion, noWant))
		r.BoundExpr = companion
		recv = func() syntax.Expr { return ident(r.Bound.Name) }
	case st.kind == staticObject && st.args && !st.nullMark && st.alias == nil || c.unitArgsLHS(r):
		// Obj<Int>::f, an object named with type arguments: K2 resolves
		// it as a type whose members it can't find, kotlinc's
		// UNRESOLVED_REFERENCE of f, where Obj<Int>?::f and an alias's
		// arguments are WRONG_NUMBER_OF_TYPE_ARGUMENTS.
		c.errorf(r.NameP, "UNRESOLVED_REFERENCE", "unresolved reference: %s", r.Name)
		return nil, types.InvalidType, false
	case r.Type != nil:
		n := len(c.errs)
		recvType = c.classLitType(r.Type, true)
		if recvType.K == types.Invalid && r.Type.Outer == nil && slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool {
			return e.Name == "UNRESOLVED_REFERENCE" && e.Pos == r.Type.P
		}) {
			// sdf<out Any>::unwrap of an unresolved sdf: K2 takes it as
			// a value, whose projections it checks.
			c.typeArgProjections(r.Type.Args)
		} else if recvType.K == types.Invalid {
			c.refWrongArity(r, n)
		} else if recvType.K == types.Class && recvType.C.Object && !r.Type.Nullable && len(c.errs) > n && !slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool {
			return e.Name != "TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED"
		}) {
			// An object nested in a generic class, written with the
			// outer class's arguments: K2 resolves Outer<Int>.Nested as
			// a type, as Obj<Int>::f, whose members it can't find
			// (nestedObjectWithTypeArgumentsInCallableReferenceLHS.kt).
			c.errorf(r.NameP, "UNRESOLVED_REFERENCE", "unresolved reference: %s", r.Name)
			return nil, types.InvalidType, false
		}
		if recvType.K == types.Class && isJavaClass(recvType.C) {
			static = recvType.C // JavaClass<*>::method, which may be static
		}
	case r.X == nil:
	case r.Bound != nil:
		recv = func() syntax.Expr { return ident(r.Bound.Name) }
	default:
		if name, ok := c.typeName(r.X); ok {
			if cls := c.refNested(name, r.Name); cls != nil {
				if e := c.lookupClass(name); r.Name == "entries" && e != nil && e.Entries != nil && c.u.ext.kotlin {
					// An enum's entries and its nested class entries's
					// constructor: as in K2, neither wins.
					c.errorf(p, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is both the entries of %s and the constructor of its nested class", refString(r), e.DisplayName())
					return nil, types.InvalidType, false
				}
				nested = cls
				break
			}
			if cls := c.lookupClass(name); cls != nil && ensured(cls).Object || c.unitObjectName(name) {
				// An object's members are bound to it: Registry::find, and
				// Unit::toString of the built-in object, also named by a
				// typealias, as TUnit::toString of typealias TUnit<K> =
				// Unit, whose type arguments it then doesn't need.
				c.bindRef(r, c.value(r.X, noWant))
				recv = func() syntax.Expr { return ident(r.Bound.Name) }
				break
			}
			if cls := c.lookupClass(name); cls != nil && cls.Companion != nil && !c.hasCallable(cls, r.Name) && !c.companionStaticNamed(cls, r.Name) && !c.hasInner(cls, r.Name) && (c.hasCallable(cls.Companion, r.Name) || c.hasInner(cls.Companion, r.Name)) && len(c.extCallees(r.Name, cls.This())) == 0 {
				// A member of the companion, which the class doesn't
				// have nor an extension of it, is bound to the companion:
				// Level::parse, but B::foo is fun B.foo().
				c.bindRef(r, c.value(r.X, noWant))
				recv = func() syntax.Expr { return ident(r.Bound.Name) }
				break
			}
			if c.bareAliasLHS(name, r) || c.bareClassLHS(name, r) {
				return nil, types.InvalidType, false
			}
			if cls := c.lookupClass(name); cls != nil && len(cls.TypeParams) > 0 && c.companionStaticNamed(cls, r.Name) {
				// A generic class's companion block member, A::f: the
				// class needs no type arguments, as it has no receiver.
				args := make([]types.Arg, len(cls.TypeParams))
				for i := range args {
					args[i] = types.Arg{V: types.Star}
				}
				recvType = types.GenericType(cls, args)
			} else {
				recvType = c.classLitType(&syntax.TypeRef{P: r.X.Pos(), Name: name}, true)
			}
			if cls := c.lookupClass(name); cls != nil && (cls.External || cls.Entries != nil || c.companionStaticNamed(cls, r.Name)) {
				// And an enum's valueOf and values, E::valueOf, and a
				// companion block's member or a companion extension, C::f.
				static = cls
			}
			break
		}
		// A builder's variable is fixed on demand, as for a member
		// access: otvOwner.provide()::member in a pcla lambda.
		// One that can't be fixed yet is reported as for a member
		// access: this.get(0)::extension of a List<R> receiver.
		t := c.fixedStub(c.value(r.X, noWant))
		if t.K == types.Invalid {
			if reportedError(t) {
				c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference: %s", r.Name)
			}
			return nil, types.InvalidType, false
		}
		if c.unfixedReceiver(r.X, t, r.Name, p) {
			return nil, types.InvalidType, false
		}
		c.bindRef(r, t)
		recv = func() syntax.Expr { return ident(r.Bound.Name) }
	}
	if recvType.K == types.Invalid && recv == nil && nested == nil && (r.Type != nil || r.X != nil) {
		return nil, types.InvalidType, false
	}
	if r.X == nil && r.Type == nil {
		if v, _ := c.scope.find(r.Name); v != nil && c.variableRef(v, r.Name) {
			c.errorf(p, "UNSUPPORTED", "references to variables aren't supported yet")
			return nil, types.InvalidType, false
		}
		if slices.ContainsFunc(c.uninitParams, func(q *syntax.Param) bool { return q.Name == r.Name && q.Sym != nil }) && c.unqualifiedRefCands(r, 0) == 0 {
			// fun f(g: () -> Unit = ::g): as K2, a parameter, in scope
			// in its own default value, of no function of its name.
			c.errorf(p, "UNSUPPORTED", "references to variables aren't supported yet")
			return nil, types.InvalidType, false
		}
		// Only a Kotlin fun interface has a constructor to refer to.
		if cls := c.refClasses(r.Name)[0]; c.javaSAMIface(cls) {
			c.errorf(p, "JAVA_SAM_INTERFACE_CONSTRUCTOR_REFERENCE", "Java SAM interface constructor references are prohibited: %s", refString(r))
			return nil, types.InvalidType, false
		}
		if cls := c.lookupClass(r.Name); cls != nil && cls.External && !cls.KotlinAnnotation() && isAnnotationClass(cls) {
			// A Java annotation's, which has no constructor either.
			c.errorf(p, "CALLABLE_REFERENCE_TO_ANNOTATION_CONSTRUCTOR", "annotation class cannot be instantiated")
			return nil, types.InvalidType, false
		}
	}
	unbound := recvType.K != types.Invalid
	r.Recv = recvType
	reported, oneCtx := c.contextualRef(x, r, w, recvType, static, recv != nil)
	if reported {
		return nil, types.InvalidType, false
	}

	// The forms the reference can take, tried in order: a property, then
	// a function (a Java class's static method last).
	var forms []refForm
	classCands := 0 // see the companion's binding below
	propForm := func(ps []types.Type) refForm {
		return refForm{params: ps, body: func() syntax.Expr {
			switch {
			case unbound:
				return member(ident(refParam(0)), r.Name)
			case recv != nil:
				return member(recv(), r.Name)
			}
			return ident(r.Name)
		}}
	}
	funForm := func(ps []types.Type) refForm {
		return refForm{params: ps, body: func() syntax.Expr {
			switch {
			case unbound:
				return call(member(ident(refParam(0)), r.Name), ps, 1)
			case recv != nil:
				return call(member(recv(), r.Name), ps, 0)
			}
			return call(ident(r.Name), ps, 0)
		}}
	}
	staticForm := func(ps []types.Type) refForm {
		return refForm{params: ps, body: func() syntax.Expr {
			x := r.X
			if x == nil { // JavaClass<*>::staticMethod
				x = javaQualifier(static, r.Type.P)
			}
			return call(member(x, r.Name), ps, 0)
		}}
	}
	if r.X != nil && recv == nil && nested == nil && recvType.K == types.Class && !c.hasCallable(recvType.C, r.Name) {
		// Only extensions that class C declares, of another receiver, as
		// Foo::x for Foo's Int.x and String.x: K2 finds them, but a
		// reference can't take both receivers.
		if k := c.otherMemberExts(recvType, r.Name); k > 0 && len(c.extCallees(r.Name, recvType)) == 0 && !c.hasExtProp(r.Name, recvType) {
			if k == 1 {
				c.errorf(p, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s is an extension declared in a class, of another receiver", refString(r))
			} else {
				c.errorf(p, "NONE_APPLICABLE", "none of the %d candidates for %s is applicable: they are extensions declared in a class, of other receivers", k, refString(r))
			}
			return nil, types.InvalidType, false
		}
	}
	// A Java class's static field, or an enum's entries, is a property
	// without a receiver: JavaClass::staticField is a KProperty0, as
	// Some::entries. An enum's entry isn't: My::V is unsupported, as in
	// K2.
	staticProp := static != nil && (r.X != nil || r.Type != nil) && (static.Entries == nil && (c.staticFieldOf(static, r.Name) != nil || len(c.companionVarsOf(static, r.Name)) > 0) || r.Name == "entries" && static.Entries != nil && c.u.ext.kotlin)
	// blockOnly is set where the name is only a companion block's member
	// or a companion extension, C::f of a class with no member nor
	// extension f.
	blockOnly := static != nil && unbound && c.companionStaticNamed(static, r.Name) && !c.hasCallable(static, r.Name) && len(c.extCallees(r.Name, recvType)) == 0 && !c.hasExtProp(r.Name, recvType)
	staticPropForm := refForm{body: func() syntax.Expr {
		if r.X == nil { // JavaClass?::staticField, TA?::staticField
			return member(javaQualifier(static, r.Type.P), r.Name)
		}
		return member(r.X, r.Name)
	}}
	switch {
	case nested != nil:
		// Outer.Nested(...), with the expected parameters or else those of
		// its only constructor.
		if c.javaSAMIface(nested) {
			c.errorf(r.NameP, "JAVA_SAM_INTERFACE_CONSTRUCTOR_REFERENCE", "Java SAM interface constructor references are prohibited: %s", refString(r))
			return nil, types.InvalidType, false
		}
		ps := slices.Clone(w.params)
		if !w.known {
			ctors := nested.Ctors
			if nested.Ctor != nil {
				ctors = append([]*types.FunSym{nested.Ctor}, ctors...)
			}
			if f := c.samCtorRef(ensured(nested)); f != nil {
				// Outer::FunI, a nested fun interface's SAM constructor.
				ctors = []*types.FunSym{f}
			}
			if len(ctors) != 1 || len(nested.TypeParams) > 0 {
				c.errorf(p, "OVERLOAD_RESOLUTION_AMBIGUITY", "not enough information to infer the constructor of %s: specify the expected function type", refString(r))
				return nil, types.InvalidType, false
			}
			ps = nil
			for _, q := range ctors[0].Params {
				ps = append(ps, q.Type)
			}
		}
		f := staticForm(ps)
		name, _ := c.typeName(r.X)
		own := internalToDotted.Replace(nested.Name)
		if (r.X == nil || c.lookupClass(name+"."+r.Name) == nil) && !strings.HasSuffix(own, "."+r.Name) && own != r.Name {
			// The expansion of a nested typealias through another,
			// GtoNG<Nothing>::Nested for typealias GtoNG<C> = NG and NG's
			// typealias Nested = TopLevel: the class's own name.
			f.body = func() syntax.Expr { return call(qualifiedExpr(own, p), ps, 0) }
		} else if nested.Outer != nil && (r.X == nil || c.lookupClass(name+"."+r.Name) == nil) {
			// Through a typealias, Alias::Nested, or G<*>::Nested: the
			// class's own name, which a.b.Alias.Nested(...) isn't.
			outer := internalToDotted.Replace(nested.Outer.Name)
			f.body = func() syntax.Expr {
				var x syntax.Expr
				for i, n := range strings.Split(outer, ".") {
					if i == 0 {
						x = ident(n)
					} else {
						x = member(x, n)
					}
				}
				return call(member(x, r.Name), ps, 0)
			}
		}
		forms = append(forms, f)
	case w.prop && blockOnly && w.prop1:
		// C::f of a companion block's property, which has no receiver,
		// for a KProperty1<C, T>.
		c.errorf(r.NameP, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s takes no receiver", refString(r))
		return nil, types.InvalidType, false
	case w.prop:
		if staticProp && !w.prop1 {
			return c.kpropLambda(x, staticPropForm, false)
		}
		var ps []types.Type
		if unbound {
			ps = []types.Type{recvType}
		}
		ps, rt, ok := c.kpropLambda(x, propForm(ps), recv != nil)
		if ok {
			c.takeRefShadow()
		}
		return ps, rt, ok
	case w.known:
		ps := slices.Clone(w.params)
		if unbound && r.X != nil && (len(ps) == 0 || !c.subtype(ps[0], recvType)) {
			if name, _ := c.typeName(r.X); c.lookupClass(name) != nil && c.lookupClass(name).Companion != nil && !c.companionStaticNamed(c.lookupClass(name), r.Name) &&
				(c.hasNamed(types.ClassType(c.lookupClass(name).Companion), r.Name) || len(c.refFuns(r, recvType, static, false)) == 0) {
				// Without a receiver of the class to take, the reference
				// is bound to its companion, which may extend it, if it
				// has the name: as K2, a member of the class's alone is
				// inapplicable, foo1(C::bar) of a C.bar(x: CharSequence)
				// for a (String) -> Int.
				classCands = len(c.refFuns(r, recvType, static, false))
				c.bindRef(r, c.value(r.X, noWant))
				recv = func() syntax.Expr { return ident(r.Bound.Name) }
				unbound = false
			}
		}
		switch {
		case blockOnly:
			// Only a companion block's member or a companion extension,
			// which takes no receiver: the expected type's parameters.
			if len(ps) == 0 && staticProp {
				forms = append(forms, staticPropForm)
			}
		case !unbound:
			if len(ps) == 0 && !c.namesClass(r, recv != nil) {
				forms = append(forms, propForm(ps))
			}
			forms = append(forms, funForm(ps))
		case len(ps) > 0 && c.subtype(ps[0], recvType):
			own := ps
			if !w.sam && ps[0].K != types.Invalid && !ps[0].HasVars() && !recvType.HasVars() {
				// It takes C of C::f, whose members and extensions it
				// names, not the subclass expected.
				own = slices.Clone(ps)
				own[0] = recvType
			}
			if len(own) == 1 {
				forms = append(forms, propForm(own))
			}
			forms = append(forms, funForm(own))
		case len(ps) == 0 && staticProp:
			forms = append(forms, staticPropForm)
		}
		if static != nil {
			forms = append(forms, staticForm(ps))
		}
		if len(forms) == 0 {
			// As K2, the one candidate's inapplicability, or, outside a
			// call's arguments, its mismatch with the type expected of
			// it, and of several, none applicable: take(B::foo) of an
			// A.foo() for an (A) -> Unit (callableReference/function/
			// extensionToSupertype.kt).
			// The candidates count the extensions that take the receiver,
			// Any?.toString() too, and a builtin's members, overloaded for
			// a number's operators: g(D::toString) for an Int.() -> String
			// is NONE_APPLICABLE, k(Double::div) for an Int.(Int) -> Int
			// too.
			k := c.refRecvCands(r, recvType, static)
			if c.hasExtProp(r.Name, recvType) {
				k++
			}
			name, at := "NONE_APPLICABLE", p
			if k == 1 {
				name, at = "INAPPLICABLE_CANDIDATE", r.NameP
				if m := c.lambdaMismatch(x); m != "ARGUMENT_TYPE_MISMATCH" && syntax.Expr(x) != c.lambdaTail {
					name = m
					// As K2, whose reference to the one candidate is of
					// its type, with the candidate's own type parameters
					// uninferred: Inner<String>::id of a fun <T> id(x: T)
					// for an Inner<Int>.(String) -> String
					// (innerClasses/inCallableReferenceLHS/genericFunction.kt).
					if fs := c.refFuns(r, recvType, static, false); len(fs) == 1 {
						for _, v := range fs[0].TypeParams {
							c.errorf(r.NameP, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", v.Name)
						}
					}
				}
			}
			c.errorf(at, name, "type mismatch: %s needs a receiver of type %s, but (%s) -> %s was expected",
				refString(r), recvType, typesString(ps), w.ret)
			return nil, types.InvalidType, false
		}
	default:
		var ps []types.Type
		if unbound {
			ps = []types.Type{recvType}
		}
		if staticProp {
			if w.kprop {
				n := len(c.errs)
				if ps, rt, ok := c.kpropLambda(x, staticPropForm, false); ok && len(c.errs) == n {
					return ps, rt, ok
				}
				c.errs, x.KProp = c.errs[:n], nil
			}
			forms = append(forms, staticPropForm)
		} else if !c.namesClass(r, recv != nil) && !c.localExtWins(r, recvType) {
			if w.kprop {
				// A property's reference is a KProperty object, as in
				// Kotlin, if kc can make one, and otherwise a function.
				n := len(c.errs)
				if ps, rt, ok := c.kpropLambda(x, propForm(ps), recv != nil); ok && len(c.errs) == n {
					if c.refFunsToo(r, recvType, static, recv != nil) {
						// As in K2, without an expected type a property
						// and a function of the name are ambiguous.
						c.errorf(p, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity for %s: specify the expected type", refString(r))
						return nil, types.InvalidType, false
					}
					c.takeRefShadow()
					return ps, rt, ok
				}
				c.errs, x.KProp = c.errs[:n], nil
			}
			forms = append(forms, propForm(ps))
		}
		f, ok := c.refTarget(p, r, recvType, static, recv != nil)
		if !ok {
			return nil, types.InvalidType, false
		}
		if f != nil {
			fps := ps
			sub := c.memberSubst(recvType, f.Owner)
			switch {
			case recv != nil:
				sub = c.memberSubst(r.Bound.Type, f.Owner)
			case !unbound && r.X == nil && r.Type == nil:
				sub = c.implicitSubst(f.Owner)
			}
			if f.Name == "<init>" && f.Owner.Inner {
				// An inner class's constructor, whose outer class's type
				// arguments are the receiver's: Foo<String>::Inner.
				rt := recvType
				if recv != nil {
					rt = r.Bound.Type
				}
				sub = c.memberSubst(rt, f.Owner.Outer)
				if vs, ok := c.pclaRefSubs[r]; ok {
					sub = maps.Clone(sub)
					if sub == nil {
						sub = types.Subst{}
					}
					maps.Copy(sub, vs) // see pclaRefVars
				}
			}
			if len(f.TypeParams) > 0 {
				rt := recvType
				if recv != nil {
					rt = r.Bound.Type
				}
				var ok bool
				if sub, ok = c.recvTypeArgs(f, rt); !ok && rt.K == types.Invalid && r.X == nil && r.Type == nil {
					sub, _ = c.implicitRecvTypeArgs(f)
				}
				if vs, ok := c.pclaRefSubs[r]; ok {
					sub = vs // see pclaRefVars
				}
			}
			// A vararg's parameter takes its array, which the call spreads,
			// as in Kotlin: ::f is a KFunction1<IntArray, R> for
			// f(vararg xs: Int).
			vararg := -1
			for _, q := range f.Params {
				if q.Vararg {
					vararg = len(fps)
				}
				fps = append(fps, sub.ApplyIn(q.Type))
			}
			form := funForm(fps)
			if static != nil && (f.Static || f.CompanionRecv != nil) && !objectStatic(f) {
				form = staticForm(fps[1:])
				if vararg >= 0 {
					vararg--
				}
			}
			if vararg >= 0 {
				body := form.body
				form.body = func() syntax.Expr {
					spread = vararg
					defer func() { spread = -1 }()
					return body()
				}
			}
			form.suspend, form.composable = f.Suspend, f.Composable
			forms = append(forms, form)
		} else if rt := recvType; unbound || recv != nil {
			if recv != nil {
				rt = r.Bound.Type
			}
			if bps, ok := builtinRefParams(rt, r.Name); ok {
				// A builtin type's member: Boolean::not, String::plus.
				forms = append(forms, funForm(append(ps, bps...)))
			}
		} else if c.stringCtorRef(r) {
			forms = append(forms, funForm(nil)) // ::String, String()
		} else if r.X == nil && r.Type == nil {
			// An implicit receiver's builtin member, the innermost first:
			// ::toString in with(1) { }.
			for i := len(c.recvs) - 1; i >= 0; i-- {
				if bps, ok := builtinRefParams(c.scope.narrowed(c.recvs[i].sym), r.Name); ok {
					forms = append(forms, funForm(bps))
					break
				}
			}
		}
	}

	if n := len(forms); w.known && n > 0 {
		// An array parameter may be a vararg's, the last one's first:
		// f(*a), f(*a, b = c). As in Kotlin, one in the vararg's place
		// is, before it is one of its elements: an Array<out Any> for a
		// vararg of Any; one in another place is an element.
		last := forms[n-1]
		pos, after, known := c.refVararg(r)
		if !known {
			pos, after, known = c.refVarargOf(r, recvType, static, recv != nil, unbound)
		}
		var spreads []refForm
		for i := len(w.params) - 1; i >= 0; i-- {
			// As in K2, the array is the vararg's whole value: the
			// parameters after it are the function's after the vararg,
			// not more of its elements, ::f for (Array<String>, String).
			pt := w.params[i].NonNull()
			if pt.IsIntersection() {
				// Array<Int> & IntArray, of a variable an In<Array<Int>>
				// gives besides the reference's array.
				if a, ok := c.intersectionArray(pt, types.InvalidType); ok {
					pt = a
				}
			}
			if (pt.IsArray() || pt.K == types.Class && types.IsUnsignedArray(pt.C)) && (!known || i == pos && len(w.params)-1-i <= after) {
				spreads = append(spreads, refForm{params: last.params, suspend: last.suspend, composable: last.composable, body: func() syntax.Expr {
					spread = i
					defer func() { spread = -1 }()
					return last.body()
				}})
			}
		}
		if known {
			forms = append(append(forms[:n-1:n-1], spreads...), last)
		} else {
			forms = append(forms, spreads...)
		}
	}

	// Try each form; report the errors of the last one if none fits. The
	// expected type's receiver and context parameters are the lambda's
	// first parameters.
	expected := w.known // a function type
	w.recv, w.ctx, w.known = false, 0, true
	suspend, composable := w.suspend, w.composable
	// The call a reference to a generic function makes may be inferred
	// with the call the reference is passed to (see checkTail): R of
	// foo<T, R> in check("", 1, ::foo) from check's other arguments.
	var sink *system
	if c.tailBlock == refTail {
		sink = c.tailSink
		defer func() { c.tailBlock, c.tailSink = refTail, sink }()
	}
	// propErrs are the errors of the property form, if it was tried and
	// failed: of a property that can't be invoked, they are the
	// reference's, not those of the call the function form makes.
	var propErrs []*syntax.Error
	propFailed := false
	for i, f := range forms {
		w.suspend = suspend || f.suspend
		w.composable = composable || f.composable && !expected && c.u.compose
		n := len(c.errs)
		x.Params = make([]*syntax.LambdaParam, len(f.params))
		for k := range x.Params {
			x.Params[k] = &syntax.LambdaParam{P: p, Name: refParam(k)}
		}
		x.Body = &syntax.Block{P: p, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: f.body()}}}
		x.Captures, x.This = nil, false
		w.params = f.params
		var tail *system
		if sink != nil {
			tail = newSystem(c)
			c.tailBlock, c.tailSink = x.Body, tail
		}
		savedBody, savedRet, savedSys, savedWritten := c.refBody, c.refRet, c.refSys, c.refWritten
		c.refBody, c.refRet, c.refSys, c.refWritten = nil, types.InvalidType, nil, types.InvalidType
		if call, isCall := x.Body.Stmts[0].(*syntax.ExprStmt).X.(*syntax.Call); isCall && expected {
			switch {
			case w.ret.K != types.Invalid && !w.ret.HasVars():
				c.refBody, c.refRet = call, w.ret
			case w.ret.K == types.Invalid && w.retSys != nil:
				c.refBody, c.refRet, c.refSys = call, w.retHint, w.retSys
			}
			if c.refBody != nil && unbound {
				c.refWritten = recvType
			}
		}
		savedNone, savedProp := c.refNoneFit, c.refProp
		c.refNoneFit, c.refProp = false, nil
		switch x.Body.Stmts[0].(*syntax.ExprStmt).X.(type) {
		case *syntax.Ident, *syntax.Member:
			c.refProp = &refPropUse{}
			if expected && w.ret.K != types.Invalid && !w.ret.HasVars() {
				c.refProp.want = w.ret
			}
		}
		ps, rt, ok := c.checkLambda1(x, w)
		if c.refProp != nil && len(c.errs) > n {
			propErrs, propFailed = slices.Clone(c.errs[n:]), true
		}
		c.refProp = savedProp
		if c.refNoneFit {
			// None of the functions the reference names gives the result
			// its expected type wants: K2's NONE_APPLICABLE, not the
			// ambiguity of the call it makes.
			for _, e := range c.errs[n:] {
				if e.Name == "OVERLOAD_RESOLUTION_AMBIGUITY" && e.Pos == c.refBody.P {
					e.Name = "NONE_APPLICABLE"
					e.Msg = fmt.Sprintf("none of the candidates for %s fits the type expected of it", refString(r))
				}
			}
		}
		c.refBody, c.refRet, c.refSys, c.refNoneFit, c.refWritten = savedBody, savedRet, savedSys, savedNone, savedWritten
		if ok && len(c.errs) == n && samConvertedArg(x) {
			// As K2, an argument's inapplicable candidate, and else the
			// mismatch of the initializer, the assignment or the
			// function's result with the reference's own type, whose
			// function's type parameters nothing infers then:
			// val m: ((String) -> String) -> Inv<String> = inv::map of
			// Java's <R> Inv<R> map(JSam<? super T, ? extends R>) in
			// referenceToSamFunctionAgainstExpectedType.kt.
			name, what := c.refMismatch(x), "inapplicable candidate"
			if name != "INAPPLICABLE_CANDIDATE" {
				what = "type mismatch"
			}
			c.errorf(p, name, "%s: %s takes a fun interface, which a callable reference's parameter isn't converted to", what, refString(r))
			if f := refCallee(x); name != "INAPPLICABLE_CANDIDATE" && f != nil {
				for _, tp := range f.TypeParams {
					c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", tp.Name)
				}
			}
		}
		if ok && len(c.errs) == n && !x.Inline && c.u.ext.kotlin {
			k, mutable, this := c.refProperty(x, recv != nil)
			if k == nil && this == nil && r.X == nil && r.Type == nil {
				this = c.impliedReceiver(x)
			}
			if this != nil && !want.noThis {
				// ::f of this class's or an implicit receiver's member is
				// this::f, whose object holds the receiver.
				r.X, r.Implied = this, true
				ps, rt, ok := c.checkRef1(x, want)
				r.X = nil // it is still written ::f; BoundExpr is the receiver
				if ok && len(c.errs) == n {
					return ps, rt, ok
				}
				c.errs = c.errs[:n]
				r.Bound, r.BoundExpr, r.Implied = nil, nil, false
				want.noThis = true
				return c.checkRef1(x, want)
			} else if k != nil && !w.sam {
				if mutable {
					body := x.Body.Stmts[0].(*syntax.ExprStmt).X
					t := body.Type()
					if t.K != types.Invalid && !t.HasVars() {
						c.refSetter(x, k, f, t)
					}
				}
				r.Prop = k
			}
		}
		if len(c.errs) == n || i == len(forms)-1 {
			if tail != nil {
				sink.merge(tail)
			}
			if len(c.errs) == n {
				if c.memberExtRef(x) {
					return nil, types.InvalidType, false
				}
				c.refContexts(x, p)
				if ok && w.ret.K == types.Unit {
					c.unitRefVar(x, p)
				}
			} else if onlyRecursion(c.errs[n:]) && c.memberExtRef(x) {
				// A member extension whose return type is being inferred,
				// this::contains in Foo.contains's own body: K2 rejects
				// the candidate before it needs the type
				// (kt52503.kt).
				ext := c.errs[len(c.errs)-1]
				c.errs = append(c.errs[:n], ext)
				return nil, types.InvalidType, false
			} else if blockOnly && expected {
				// None of the forms of a member without a receiver takes
				// the expected type's parameters: K2's one candidate.
				c.errs = c.errs[:n]
				c.errorf(r.NameP, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s doesn't take the expected type's parameters", refString(r))
				return nil, types.InvalidType, false
			} else {
				if propFailed && i > 0 && c.notInvocable(n, p) {
					// The name is a property's, whose value can't be
					// called: its form's errors are the reference's,
					// val f: () -> String = ::p of an Int's p.
					c.errs = append(c.errs[:n], propErrs...)
				}
				c.inapplicableRef(n, p, r.Bound)
				k := len(c.refFuns(r, recvType, static, recv != nil)) + classCands
				if r.X == nil && r.Type == nil && recv == nil && recvType.K == types.Invalid {
					k = c.unqualifiedRefCands(r, k)
				}
				if k > 1 {
					c.noneApplicableRef(n, p, r, k)
				} else if name := c.lambdaMismatch(x); name != "ARGUMENT_TYPE_MISMATCH" && !oneCtx && syntax.Expr(x) != c.lambdaTail {
					// The one candidate, which K2 resolves the reference
					// to outside a call's arguments and lambdas' results:
					// its mismatch with the type expected of it,
					// val f: (String) -> A = ::A of a class A().
					for _, e := range c.errs[n:] {
						if e.Name == "INAPPLICABLE_CANDIDATE" && e.Pos == p {
							e.Name = name
							e.Msg = fmt.Sprintf("type mismatch: %s doesn't fit the type expected of it", refString(r))
						}
					}
				}
				if oneCtx {
					// One of several candidates is left by their context
					// arguments, as K2 resolves the reference: its
					// mismatch with the expected type.
					name := c.lambdaMismatch(x)
					if name == "ARGUMENT_TYPE_MISMATCH" {
						name = "INAPPLICABLE_CANDIDATE"
					}
					for _, e := range c.errs[n:] {
						if e.Name == "NONE_APPLICABLE" && e.Pos == p {
							e.Name = name
							e.Msg = fmt.Sprintf("type mismatch: the candidate of %s whose context arguments are found doesn't fit the type expected of it", refString(r))
						}
					}
				}
			}
			return ps, rt, ok
		}
		c.errs = c.errs[:n]
	}
	return nil, types.InvalidType, false
}

// refCallErrors are the names of the errors of the call a callable
// reference makes that K2 reports as the reference's
// INAPPLICABLE_CANDIDATE: the referenced function doesn't take the
// expected type's parameters, or its receiver's projection makes one
// Nothing (MEMBER_PROJECTED_OUT): Box<out CharSequence>::put for a
// (Box<out CharSequence>, CharSequence) -> Unit (innerClasses/
// inCallableReferenceLHS/withProjections.kt).
var refCallErrors = map[string]bool{"ARGUMENT_TYPE_MISMATCH": true, "TOO_MANY_ARGUMENTS": true, "NO_VALUE_FOR_PARAMETER": true, "MEMBER_PROJECTED_OUT": true}

// inapplicableRef names the errors after the first n of the call a
// callable reference at p makes, as K2 names them: one
// INAPPLICABLE_CANDIDATE for those of refCallErrors, and an unsafe call on
// the receiver bound, of a nullable type, UNSAFE_CALLABLE_REFERENCE.
func (c *Checker) inapplicableRef(n int, p syntax.Pos, bound *types.VarSym) {
	errs, seen := c.errs[:n], false
	for _, e := range c.errs[n:] {
		if e.Name == "UNSAFE_CALL" && e.Pos == p && strings.HasPrefix(e.Msg, "only safe") {
			// Of a bound receiver, or of an object named by a nullable
			// type, Obj?::f.
			e.Name = "UNSAFE_CALLABLE_REFERENCE"
			if bound != nil {
				e.Msg = fmt.Sprintf("bound callable reference cannot be created on nullable receiver of type '%s'", bound.Type)
			} else if _, t, ok := strings.Cut(e.Msg, "receiver of type "); ok {
				e.Msg = fmt.Sprintf("bound callable reference cannot be created on nullable receiver of type '%s'", t)
			}
		}
		if refCallErrors[e.Name] && e.Pos == p {
			if seen {
				continue
			}
			seen = true
			e.Name = "INAPPLICABLE_CANDIDATE"
		}
		errs = append(errs, e)
	}
	c.errs = errs
}

// noneApplicableRef names the errors after the first n of reference r at
// p, which names k functions, as K2 names them: none of them fits
// the type expected of it, one NONE_APPLICABLE for its inapplicable
// candidate or its result's mismatch. takeF1(::over) for a
// (String) -> String and over() and over(x: Int).
// unqualifiedRefCands returns the number of candidates of ::name, k of
// which refFuns finds on the first scope level that has any, on all of
// its levels: K2 goes on to the next level when none of a level's fits
// the expected type, and reports those of every level (NONE_APPLICABLE),
// ::foo for an (A) -> Unit in A's code, of a member foo() and a
// top-level foo().
func (c *Checker) unqualifiedRefCands(r *syntax.CallableRef, k int) int {
	seen := map[*types.FunSym]bool{}
	add := func(fs []*types.FunSym) {
		for _, f := range fs {
			if !f.Hidden && !deprecatedHidden(f) {
				seen[f] = true
			}
		}
	}
	if c.scope != nil {
		fs, _ := c.scope.findFuns(r.Name)
		add(fs)
	}
	add(c.topFuns(r.Name))
	for i := range c.recvs {
		if cls := c.classOf(c.scope.narrowed(c.recvs[i].sym).NonNull()); cls != nil {
			add(c.accessible(cls, c.javaMethods(cls, r.Name)))
		}
	}
	if c.ownCls() != nil {
		add(c.accessible(c.cls, c.javaMethods(c.cls, r.Name)))
	}
	return max(k, len(seen))
}

func (c *Checker) noneApplicableRef(n int, p syntax.Pos, r *syntax.CallableRef, k int) {
	errs, seen := c.errs[:n], false
	for _, e := range c.errs[n:] {
		switch e.Name {
		case "INAPPLICABLE_CANDIDATE", "NONE_APPLICABLE", "ARGUMENT_TYPE_MISMATCH", "RETURN_TYPE_MISMATCH", "INITIALIZER_TYPE_MISMATCH", "ASSIGNMENT_TYPE_MISMATCH":
			if e.Pos != p {
				break
			}
			if seen {
				continue
			}
			seen = true
			e.Name = "NONE_APPLICABLE"
			e.Msg = fmt.Sprintf("none of the %d candidates for %s fits the type expected of it", k, refString(r))
		}
		errs = append(errs, e)
	}
	c.errs = errs
}

// unitRefVar reports, of reference x expected to be a function that
// returns Unit, a referenced function whose result is one of its type
// parameters, T or T?, that its parameters give a type other than Unit:
// kotlinc infers the reference's type parameter from the expected
// result too, and can't (val f: (Int) -> Unit = ::id for a
// fun <T> id(x: T): T). A reference passed for a function parameter is
// adapted to drop the result instead.
func (c *Checker) unitRefVar(x *syntax.Lambda, p syntax.Pos) {
	if x == c.adaptedRef {
		return
	}
	call := kfunCall(x)
	if call == nil || len(call.TypeArgs) > 0 || call.Sym.Ret.K != types.TypeParam || call.Ctor != nil {
		return
	}
	if !slices.ContainsFunc(call.Sym.TypeParams, func(tp *types.TypeParamSym) bool { return tp == call.Sym.Ret.Param() }) {
		return
	}
	if t := call.Type().NonNull(); t.K == types.Unit || t.K == types.Invalid {
		return
	}
	c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", call.Sym.Ret.Param().Name)
}

// onlyRecursion reports whether errs are all
// TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM.
func onlyRecursion(errs []*syntax.Error) bool {
	return len(errs) > 0 && !slices.ContainsFunc(errs, func(e *syntax.Error) bool {
		return e.Name != "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM"
	})
}

// memberExtRef reports, if the checked body of reference x calls or reads
// an extension declared in a class or an object, that a callable
// reference can't name one, as kotlinc: String::ext for an Obj's
// String.ext, B::ext and b::ext for a member extension of B's.
func (c *Checker) memberExtRef(x *syntax.Lambda) bool {
	if len(x.Body.Stmts) != 1 {
		return false
	}
	s, ok := x.Body.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	inClass := func(f *types.FunSym) bool {
		return f != nil && f.Ext && f.Owner != nil && !f.Owner.External
	}
	var bad bool
	switch e := s.X.(type) {
	case *syntax.Call:
		m, _ := e.Fun.(*syntax.Member)
		bad = !e.Invoke && (inClass(e.Sym) || m != nil && m.Dispatch != nil)
	case *syntax.Member:
		bad = e.Dispatch != nil || inClass(e.Getter)
	case *syntax.Ident:
		bad = inClass(e.Getter)
	}
	if bad {
		c.errorf(x.P, "EXTENSION_IN_CLASS_REFERENCE_NOT_ALLOWED", "%s: a reference to an extension declared in a class is not allowed", refString(x.Ref))
	}
	return bad
}

// unitArgsLHS reports whether the left side of reference r is Unit, the
// built-in object, written with type arguments: Unit<Int>::f, and
// TUnit<Int>::f or TUnit<Int, Int>::f of typealias TUnit<K> = Unit,
// whose number of type arguments K2 doesn't check there.
func (c *Checker) unitArgsLHS(r *syntax.CallableRef) bool {
	ref := r.Type
	if ref == nil || r.Bound != nil || ref.Nullable || len(ref.Args) == 0 || ref.Outer != nil {
		return false
	}
	return c.unitObjectName(ref.Name)
}

// bareAliasLHS reports whether name, the left side of reference r, is a
// typealias with type parameters written without type arguments, which
// K2 resolves as a type that needs them, and reports it: L::size of
// typealias L<T> = List<T>, P::p of typealias P<T> = Plain. Not one of an
// object, TObj::toString, which is the object, nor C::f of a companion
// block's member or a companion extension, which takes no receiver.
func (c *Checker) bareAliasLHS(name string, r *syntax.CallableRef) bool {
	a := c.lookupAlias(name)
	if a == nil || len(a.TypeParams) == 0 {
		return false
	}
	c.resolveAlias(a)
	if a.Type.N || a.Type.K == types.Invalid {
		return false
	}
	if cls := c.lookupClass(name); cls != nil && (ensured(cls).Object || c.companionStaticNamed(cls, r.Name)) {
		return false
	}
	c.errorf(r.X.Pos(), "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for 'typealias %s%s = %s'.", countArgs(len(a.TypeParams)), a.Name, types.TypeParamsString(a.TypeParams), a.Type)
	return true
}

// bareClassLHS reports whether name, the left side of reference r, is a
// generic class written without type arguments, which K2 resolves as a
// type that needs them, and reports it: G::foo, List::size and
// Comparable::compareTo, whatever the expected type. Not Inner::f in the
// outer class's code of an inner class without type parameters of its
// own, nor a companion block's member or a companion extension, C::f,
// which takes no receiver (see staticLHS for the other static-like ones).
func (c *Checker) bareClassLHS(name string, r *syntax.CallableRef) bool {
	if c.lookupAlias(name) != nil {
		return false
	}
	cls := c.lookupClass(name)
	if cls == nil || ensured(cls).Object || ownTypeParams(cls) == 0 || c.companionStaticNamed(cls, r.Name) {
		return false
	}
	c.errorf(r.X.Pos(), "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for '%s'.", countArgs(ownTypeParams(cls)), classSymText(cls))
	return true
}

// unitObjectName reports whether name, on the left side of a reference,
// names Unit, the built-in object: Unit, kotlin.Unit, or a typealias
// of it that isn't nullable.
func (c *Checker) unitObjectName(name string) bool {
	if a := c.lookupAlias(name); a != nil {
		c.resolveAlias(a)
		return a.Type.K == types.Unit && !a.Type.N
	}
	return (name == "Unit" || name == "kotlin.Unit") && c.lookupClass(name) == nil
}

// refRecvType returns the receiver type of unbound reference r, C of
// C::m, without reporting errors: false if r is bound or has none.
func (c *Checker) refRecvType(r *syntax.CallableRef) (types.Type, bool) {
	var ref *syntax.TypeRef
	switch {
	case r.Bound != nil:
		return types.Type{}, false
	case r.Type != nil:
		ref = r.Type
	case r.X != nil:
		name, ok := c.typeName(r.X)
		if !ok {
			return types.Type{}, false
		}
		cls := c.lookupClass(name)
		if c.companionStaticNamed(cls, r.Name) {
			return types.Type{}, false // may take no receiver: C::f of a companion block's f
		}
		if cls != nil && (ensured(cls).Object || cls.Companion != nil && !c.hasCallable(cls, r.Name) && len(c.extCallees(r.Name, cls.This())) == 0) || cls == nil && c.unitObjectName(name) {
			return types.Type{}, false // may be bound to the object
		}
		if c.refNested(name, r.Name) != nil {
			return types.Type{}, false // a nested class's constructor
		}
		ref = &syntax.TypeRef{P: r.X.Pos(), Name: name}
	default:
		return types.Type{}, false
	}
	n := len(c.errs)
	t := c.classLitType(ref, true)
	if len(c.errs) > n || t.K == types.Invalid {
		c.errs = c.errs[:n]
		return types.Type{}, false
	}
	return t, true
}

// refTail is the tail block that checkTail sets for a reference, whose
// body checkRef builds: its call is checked with the tail system.
var refTail = &syntax.Block{}

// typesString lists types for messages.
func typesString(ts []types.Type) string {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.String()
	}
	return strings.Join(names, ", ")
}

// namesClass reports whether a reference without a receiver names a
// class, ::C, which is its constructor even if the class has a companion
// object that the name could also denote.
func (c *Checker) namesClass(r *syntax.CallableRef, bound bool) bool {
	// A built-in primitive type's name too, ::Char, which names its
	// companion as a value but no property: the functions of its name,
	// Char(code: Int) (constantsWithCallableReferences.kt).
	return r.X == nil && r.Type == nil && !bound && (c.lookupClass(r.Name) != nil || c.stringCtorRef(r) || c.primitiveCtor(r.Name) != "")
}

// refParam names the i'th parameter of a reference's lambda.
func refParam(i int) string { return "$p" + strconv.Itoa(i) }

// refString returns a reference as written, for messages.
func refString(r *syntax.CallableRef) string {
	switch {
	case r.Type != nil:
		return r.Type.Name + "::" + r.Name
	case r.X != nil:
		if name, ok := dotted(r.X); ok {
			return name + "::" + r.Name
		}
	}
	return "::" + r.Name
}

// dotted returns the name a.b.c that x spells, if it does.
func dotted(x syntax.Expr) (string, bool) {
	switch x := x.(type) {
	case *syntax.Ident:
		return x.Name, true
	case *syntax.Member:
		s, ok := dotted(x.X)
		return s + "." + x.Name, ok
	}
	return "", false
}

// bindRef declares the local that holds a bound reference's receiver, of
// type t, in the enclosing scope, where it is evaluated once.
func (c *Checker) bindRef(r *syntax.CallableRef, t types.Type) {
	if t.K == types.Invalid {
		t = types.AnyType.Nullable()
	}
	r.Bound = &types.VarSym{Name: "$receiver" + strconv.Itoa(c.refCount), Type: t, Kind: types.Local}
	c.refCount++
	r.BoundExpr = r.X
	c.scope.declare(r.Bound)
	if th, ok := r.X.(*syntax.This); ok && c.classThis(th) {
		c.thisRefs = append(c.thisRefs, r.Bound)
	}
}

// localExtWins reports whether an unbound reference T::f names a local
// extension function f rather than a property: as in Kotlin, the local
// scope comes before the top level's extension properties, though not
// before a member property of T's.
func (c *Checker) localExtWins(r *syntax.CallableRef, recvType types.Type) bool {
	if recvType.K == types.Invalid {
		return false
	}
	if cls := c.classOf(recvType.NonNull()); cls != nil && c.hasProp(cls, r.Name) {
		return false
	}
	fs, _ := c.scope.findFuns(r.Name)
	for _, f := range fs {
		if f.Ext {
			return true
		}
	}
	return false
}

// refFunsToo reports whether reference r, which names a property, may
// also name a function of the program. A library's, as a Java class's
// size() of its size property, is left out.
func (c *Checker) refFunsToo(r *syntax.CallableRef, recvType types.Type, static *types.ClassSym, bound bool) bool {
	for _, f := range c.refFuns(r, recvType, static, bound) {
		if _, src := f.Decl.(*syntax.FunDecl); src && !f.Hidden {
			return true
		}
	}
	return false
}

// builtinOverloaded reports whether name is an overloaded member function
// of builtin type rt, String or a primitive, as Int's plus.
func builtinOverloaded(rt types.Type, name string) bool {
	if !rt.IsPrimitive() && rt != types.StringType {
		return false
	}
	_, one := builtinRefParams(rt, name)
	return !one && (builtinFun(rt, name, 1) || builtinFun(rt, name, 2))
}

// refTarget finds the only function a reference without an expected type
// can name, nil if it names none (it may name a property), and reports
// an error and false if it names several.
func (c *Checker) refTarget(p syntax.Pos, r *syntax.CallableRef, recvType types.Type, static *types.ClassSym, bound bool) (*types.FunSym, bool) {
	fs := c.refFuns(r, recvType, static, bound)
	if len(fs) > 1 {
		// As in K2, a function whose context arguments aren't found here
		// isn't a candidate: ::bar of a bar() and a context(s: String)
		// bar() names the first outside a String context.
		if found := slices.DeleteFunc(slices.Clone(fs), func(f *types.FunSym) bool { return !c.contextsFound(f) }); len(found) > 0 {
			fs = found
		}
	}
	if len(fs) > 1 {
		if f := c.mostSpecificFun(fs); f != nil {
			fs = []*types.FunSym{f}
		}
	}
	switch {
	case len(fs) == 0 && recvType.K != types.Invalid && c.wrongOuterAlias(r.NameP, r.Name, recvType):
		// Outer::TA of a typealias TA = Inner.InnerInner.
		return nil, false
	case len(fs) == 0 && recvType.K != types.Invalid && !bound && c.refWrongReceiver(r, recvType):
		return nil, false
	case len(fs) == 0 && (builtinOverloaded(recvType, r.Name) || bound && r.Bound != nil && builtinOverloaded(r.Bound.Type, r.Name)):
		// Int::plus or 1::plus, of a builtin type's overloaded operator.
		c.errorf(p, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity for %s: specify the expected function type", refString(r))
		return nil, false
	case len(fs) == 0 && !bound && static != nil && slices.Contains(static.Entries, r.Name):
		// E::V of an enum entry: as K2, no reference to one.
		c.errorf(p, "UNSUPPORTED", "references to enum entries aren't supported")
		return nil, false
	case len(fs) == 0 && recvType.K == types.Invalid && !bound && r.X == nil && r.Type == nil && c.lookupClass(r.Name) == nil && c.primitiveCtor(r.Name) != "":
		// ::Char without a function Char(code) in scope, as of the
		// minimal standard library: as K2, the built-in class's private
		// constructor.
		c.errorf(r.NameP, "INVISIBLE_REFERENCE", "cannot access 'constructor(): %s': it is private in 'kotlin.%s'", c.primitiveCtor(r.Name), c.primitiveCtor(r.Name))
		return nil, false
	case len(fs) == 0:
		return nil, true
	case len(fs) > 1:
		c.errorf(p, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity for %s: specify the expected function type", refString(r))
		return nil, false
	case (len(fs[0].TypeParams) > 0 && !c.recvTypeArgsOK(fs[0], recvType, r, bound) && !c.implicitRecvTypeArgsOK(fs[0], r, recvType, bound) || fs[0].Owner != nil && len(fs[0].Owner.TypeParams) > outerParams(fs[0].Owner) && fs[0].Name == "<init>") && c.pclaRefVars(p, r, fs[0], recvType, bound):
		return fs[0], true
	case len(fs[0].TypeParams) > 0 && !c.recvTypeArgsOK(fs[0], recvType, r, bound) && !c.implicitRecvTypeArgsOK(fs[0], r, recvType, bound) || fs[0].Owner != nil && len(fs[0].Owner.TypeParams) > outerParams(fs[0].Owner) && fs[0].Name == "<init>":
		if x := c.refNoFunc; x != nil && x.Ref == r && c.refMismatch(x) == "INAPPLICABLE_CANDIDATE" {
			// A lambda's result or an argument where a value of a
			// final type is expected: as K2, the reference's candidate
			// doesn't fit, before its type arguments are inferred.
			c.errorf(p, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s, where a value of a final type is expected", refString(r))
			return nil, false
		}
		c.errorf(p, "CANNOT_INFER_PARAMETER_TYPE", "not enough information to infer type arguments of %s: specify the expected function type", refString(r))
		if c.uninferredRefs == nil {
			c.uninferredRefs = map[*syntax.CallableRef]bool{}
		}
		c.uninferredRefs[r] = true
		return nil, false
	}
	return fs[0], true
}

// refWrongReceiver reports unbound reference r, of which receiver type rt
// has no member nor extension, as K2 does where extensions of its name
// take other receivers only: UNRESOLVED_REFERENCE_WRONG_RECEIVER for
// one, NONE_APPLICABLE for several, C<*>?::extFoo of fun
// C.Companion.extFoo(). It reports whether there are such extensions.
func (c *Checker) refWrongReceiver(r *syntax.CallableRef, rt types.Type) bool {
	if cls := c.classOf(rt.NonNull()); cls == nil || c.hasCallable(cls, r.Name) || c.hasInner(cls, r.Name) {
		return false
	}
	if _, ok := builtinRefParams(rt, r.Name); ok || c.hasExtProp(r.Name, rt) {
		return false
	}
	var fs []*types.FunSym
	for _, f := range append(c.wrongRecvFuns(r.Name), c.wrongRecvProps(r.Name)...) {
		if f.Recv.K != types.Invalid && c.recvFits(rt.NonNull(), f.Recv) {
			return false // C?::f of fun C.f(), reported as such
		}
		fs = append(fs, f)
	}
	switch len(fs) {
	case 0:
		return false
	case 1:
		c.errorf(r.NameP, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which needs a receiver of type %s", r.Name, fs[0].Recv)
	default:
		c.errorf(r.NameP, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes the receiver", len(fs), r.Name)
	}
	return true
}

// refWrongArity reports the right side of reference r whose left side,
// a class or a typealias without outer classes written, has the wrong
// number of type arguments, of which the errors since the n-th are the
// only ones: as K2, which resolves the right side on the class with error
// arguments, NG<*>::foo is unresolved where NG has no member foo, and
// extensions of other receivers make it a wrong receiver. So with outer
// classes written, where the outer class's misplaced arguments are
// reported too, Outer<Int>.Middle<String>.Inner<Char>::foo: K2's inner
// class then has arguments that no extension of a particular Inner takes.
func (c *Checker) refWrongArity(r *syntax.CallableRef, n int) {
	ref := r.Type
	if len(c.errs) == n {
		return
	}
	misplaced, counts := false, false
	for _, e := range c.errs[n:] {
		switch e.Name {
		case "WRONG_NUMBER_OF_TYPE_ARGUMENTS":
			counts = true
		case "TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED":
			misplaced = true
		default:
			return
		}
	}
	if ref.Outer != nil && !(misplaced && counts) || ref.Outer == nil && misplaced {
		return
	}
	cls := c.lookupClass(ref.Name)
	if cls == nil {
		return
	}
	if ensured(cls).Inner && ref.Outer == nil {
		if ref.Nullable && counts && strings.Contains(ref.Name, ".") && (c.hasCallable(cls, r.Name) || c.hasInner(cls, r.Name)) {
			// B.C<Int>?::foo for B<Y>: K2 goes on with B<*>, whose
			// C<Int>? is nullable, as B<String>.C<Int>?::foo.
			c.errorf(r.NameP, "UNSAFE_CALLABLE_REFERENCE", "bound callable reference cannot be created on nullable receiver of type '%s?'", cls.DisplayName())
		}
		return
	}
	args := make([]types.Arg, len(cls.TypeParams))
	for i := range args {
		args[i] = types.Arg{T: types.InvalidType}
		if ref.Outer != nil {
			args[i] = types.Arg{V: types.Star}
		}
	}
	t := types.GenericType(cls, args)
	if ref.Nullable {
		t = t.Nullable()
	}
	if ref.Outer != nil {
		c.refMisplacedArgs(r, cls, t)
		return
	}
	if len(c.refFuns(r, t, nil, false)) > 0 || c.hasCallable(cls, r.Name) || c.hasInner(cls, r.Name) || c.hasExtProp(r.Name, t) {
		return
	}
	if _, ok := builtinRefParams(t, r.Name); ok || c.refWrongReceiver(r, t) {
		return
	}
	c.errorf(r.NameP, "UNRESOLVED_REFERENCE", "unresolved reference: %s", r.Name)
}

// refMisplacedArgs is refWrongArity of a left side with outer classes, of
// class cls, as t with star arguments: a member or an extension whose
// receiver t is a subtype of, or a generic one, resolves; other extensions
// of the name are of a wrong receiver.
func (c *Checker) refMisplacedArgs(r *syntax.CallableRef, cls *types.ClassSym, t types.Type) {
	if c.hasCallable(cls, r.Name) || c.hasInner(cls, r.Name) {
		return
	}
	if _, ok := builtinRefParams(t, r.Name); ok {
		return
	}
	var fs []*types.FunSym
	for _, f := range append(c.wrongRecvFuns(r.Name), c.wrongRecvProps(r.Name)...) {
		if len(f.TypeParams) > 0 || f.Recv.K == types.Invalid || c.subtype(t, f.Recv) {
			return
		}
		fs = append(fs, f)
	}
	switch len(fs) {
	case 0:
		c.errorf(r.NameP, "UNRESOLVED_REFERENCE", "unresolved reference: %s", r.Name)
	case 1:
		c.errorf(r.NameP, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which needs a receiver of type %s", r.Name, fs[0].Recv)
	default:
		c.errorf(r.NameP, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes the receiver", len(fs), r.Name)
	}
}

// refVarargOf is refVararg for any reference: the place of the vararg's
// parameter among the reference's parameters, and the number of those
// after it, if every function reference r may name that has a vararg has
// it there. As in kotlinc 2.5 (KT-90169), an array in the vararg's place
// is then its whole value before it is an element, whatever the function:
// arr.let(::listOf) is a List<String>, K()::countM, ::Box and G<Any?>()::c
// take arr's elements.
func (c *Checker) refVarargOf(r *syntax.CallableRef, recvType types.Type, static *types.ClassSym, bound, unbound bool) (int, int, bool) {
	pos, after := -1, 0
	fs := c.refFuns(r, recvType, static, bound)
	if f := arrayFuns[r.Name]; len(fs) == 0 && f != nil && !unbound && !bound {
		fs = []*types.FunSym{f} // ::arrayOf, built in
	}
	for _, f := range fs {
		peekFun(f)
		i := slices.IndexFunc(f.Params, func(q *types.VarSym) bool { return q.Vararg })
		if i < 0 {
			continue
		}
		off := 0
		switch {
		case unbound && !(f.Static && !objectStatic(f)):
			off = 1 // the receiver, C::m's or Outer::Inner's
		case !unbound && !bound && f.Ext:
			return 0, 0, false
		}
		p, a := off+i, len(f.Params)-1-i
		if pos >= 0 && (p != pos || a != after) {
			return 0, 0, false
		}
		pos, after = p, a
	}
	return pos, after, pos >= 0
}

// refFuns returns the functions reference r may name: a receiver's,
// recvType's or the bound one's, or else those of its name in scope.
func (c *Checker) refFuns(r *syntax.CallableRef, recvType types.Type, static *types.ClassSym, bound bool) []*types.FunSym {
	var fs []*types.FunSym
	switch {
	case recvType.K != types.Invalid || bound:
		rt := recvType
		if bound {
			rt = r.Bound.Type
		}
		if never(rt) {
			// A receiver that never completes, (break)::toString, has
			// Any's members, as Nothing is a subtype of Any.
			rt = types.AnyType
		}
		if cls := c.classOf(rt.NonNull()); cls != nil {
			ms := c.accessible(cls, c.javaMethods(cls, r.Name))
			if len(ms) == 0 && len(c.extCallees(r.Name, rt)) == 0 {
				ms = c.javaMethods(cls, r.Name) // invisible: the call reports it
			}
			for _, f := range ms {
				if !f.Static || objectStatic(f) {
					fs = append(fs, f)
				}
			}
			if n, _ := c.innerNamed(cls, r.Name); n != nil {
				// An inner class's constructor, which takes the outer
				// instance: Outer::Inner, outer::Inner.
				n.Ensure()
				fs = append(fs, userCtors(n)...)
			}
		}
		if static != nil && !bound && !static.External {
			fs = append(fs, static.Statics[r.Name]...) // not Enum.valueOf(Class, String)
			fs = append(fs, c.companionExtsOf(static, r.Name)...)
		} else if static != nil && !bound {
			fs = append(fs, javaStatics(static, r.Name)...)
		}
		if _, ok := builtinRefParams(rt, r.Name); len(fs) == 0 && !ok {
			// As in Kotlin, a member wins over an extension: Z::hashCode
			// isn't Any?.hashCode(), 1::toString isn't Int.toString(radix).
			fs = calleeFuns(c.extCallees(r.Name, rt))
		}
	default:
		// The members of an implicit receiver, the innermost first, or of
		// this.
		members := func() []*types.FunSym {
			for i := len(c.recvs) - 1; i >= 0; i-- {
				cls := c.classOf(c.scope.narrowed(c.recvs[i].sym).NonNull())
				if cls == nil {
					continue
				}
				if ms := c.accessible(cls, c.javaMethods(cls, r.Name)); len(ms) > 0 {
					return ms
				}
				if n, _ := c.innerNamed(cls, r.Name); n != nil && !c.recvs[i].outer {
					// An inner class's constructor, which takes the
					// receiver as its outer instance: ::Inner in a fun
					// Outer.f().
					n.Ensure()
					return userCtors(n)
				}
			}
			if c.ownCls() != nil {
				return c.accessible(c.cls, c.javaMethods(c.cls, r.Name))
			}
			return nil
		}
		fs, _ = c.scope.findFuns(r.Name) // local functions first
		if len(fs) == 0 && c.refWant == nil && c.lookupClass(r.Name) == nil {
			// Without an expected type, the closest level's: a member
			// before a top-level function.
			fs = slices.DeleteFunc(slices.Clone(members()), func(f *types.FunSym) bool { return f.Hidden })
		}
		if len(fs) == 0 {
			fs = append(fs, c.topFuns(r.Name)...)
		} else if c.refPastLocals(fs, r.Name) {
			fs = c.topFuns(r.Name)
		}
		if c.u.ext.kotlin && len(fs) == 0 {
			fs = append(fs, c.kotlinFuns(r.Name, false)...)
		}
		if c.stringCtorRef(r) {
			return nil // String(), see stringCtorRef
		}
		for _, cls := range c.refClasses(r.Name) {
			if cls == nil {
				continue
			}
			cls.Ensure()
			if f := c.samCtorRef(cls); f != nil {
				fs = append(fs, f) // ::KRunnable
			} else {
				if cls.Ctor != nil {
					fs = append(fs, cls.Ctor)
				}
				fs = append(fs, cls.Ctors...)
			}
		}
		if len(fs) == 0 {
			fs = members()
		}
		// An extension of an implicit receiver, the innermost first, or of
		// this or an inner class's outer instances: ::f for fun A.f() in
		// A's code. A builtin member wins: ::toString in with(1) { }.
		for i := len(c.recvs) - 1; i >= 0 && len(fs) == 0; i-- {
			rt := c.scope.narrowed(c.recvs[i].sym)
			if _, ok := builtinRefParams(rt, r.Name); ok {
				break
			}
			fs = calleeFuns(c.extCallees(r.Name, rt))
		}
		for k := c.cls; k != nil && len(fs) == 0; k = k.Outer {
			if k != c.cls || c.ownCls() != nil { // not a composable lambda's object's
				fs = calleeFuns(c.extCallees(r.Name, k.This()))
			}
			if !k.Inner {
				break
			}
		}
		if len(fs) == 0 {
			// A member of an object in scope, as a call of the name
			// finds it: ::f in a class's code for its companion's fun
			// f(), or in a class nested in an object for the object's.
			fs = c.outerObjectFuns(r.Name)
		}
	}
	if slices.ContainsFunc(fs, func(f *types.FunSym) bool { return f.Hidden }) {
		fs = slices.DeleteFunc(slices.Clone(fs), func(f *types.FunSym) bool { return f.Hidden })
		if len(fs) == 0 && recvType.K == types.Invalid && !bound {
			// Hidden ones give way to the scopes outside: ::foo in an
			// object nested in one with a foo().
			fs = c.outerObjectFuns(r.Name)
		}
	}
	return fs
}

// stringCtorRef reports whether reference r is ::String of kotlin.*'s
// constructor String(), which comes before kotlin.text.*'s functions
// String(bytes) and others, as the default imports' levels are in K2,
// where no function of the name is declared or imported otherwise.
func (c *Checker) stringCtorRef(r *syntax.CallableRef) bool {
	if r.Name != "String" || r.X != nil || r.Type != nil || r.Bound != nil || c.lookupClass(r.Name) != nil {
		return false
	}
	if ls, _ := c.scope.findFuns(r.Name); len(ls) > 0 {
		return false
	}
	return len(c.topFuns(r.Name)) == 0 && len(c.funImports[r.Name]) == 0
}

// mostSpecificFun returns the most specific of functions fs, which a
// reference without an expected type may name, nil if none is: as in
// Kotlin, B::foo names fun B.foo() rather than fun A.foo() for B : A,
// and ::bar fun bar(a: Int) rather than fun bar(a: Any).
func (c *Checker) mostSpecificFun(fs []*types.FunSym) *types.FunSym {
	var best *types.FunSym
	for _, f := range fs {
		if !slices.ContainsFunc(fs, func(g *types.FunSym) bool { return g != f && !c.funMoreSpecific(f, g) }) {
			if best != nil {
				return nil
			}
			best = f
		}
	}
	return best
}

// funMoreSpecific reports whether f is at least as specific as g, as
// mostSpecific decides for candidates: g takes f's receiver and
// parameters. f's type parameters are kept, g's are inferred within
// their bounds.
func (c *Checker) funMoreSpecific(f, g *types.FunSym) bool {
	ensureFun(f)
	ensureFun(g)
	return c.paramsMoreSpecific(f, g)
}

// paramsMoreSpecific is funMoreSpecific without inferring the functions'
// return types, which comparing them doesn't need: a function being
// inferred can compare itself, as fun A(b: B?) = A(b!!) next to a class
// A(b: B) does.
func (c *Checker) paramsMoreSpecific(f, g *types.FunSym) bool {
	if len(f.Params) != len(g.Params) || f.Ext != g.Ext || len(f.Contexts) > 0 || len(g.Contexts) > 0 {
		return false
	}
	sys := newSystem(c)
	sub := sys.fresh(g.TypeParams, nil, syntax.Pos{})
	for _, p := range g.TypeParams {
		v := sub[p].T
		for _, b := range v.Param().Bounds {
			sys.sub(v, b)
		}
	}
	for i, q := range f.Params {
		fa, ga := q.Type, sub.ApplyIn(g.Params[i].Type)
		if q.Vararg != g.Params[i].Vararg || boxedPrimitive(fa, ga) {
			return false
		}
		if numberMoreSpecific(fa, ga) {
			continue
		}
		sys.sub(fa, ga)
	}
	if f.Ext {
		sys.sub(f.Recv, sub.ApplyIn(g.Recv))
	}
	return sys.ok
}

// recvTypeArgsOK reports whether the type arguments of f, the extension
// a reference names, are those of its receiver (see recvTypeArgs).
func (c *Checker) recvTypeArgsOK(f *types.FunSym, recvType types.Type, r *syntax.CallableRef, bound bool) bool {
	if bound {
		recvType = r.Bound.Type
	}
	_, ok := c.recvTypeArgs(f, recvType)
	return ok
}

// recvTypeArgs returns the type arguments of generic extension f, which a
// reference with receiver type rt names, if they are rt's own: T := Int
// for A<Int>::foo and fun <T> A<T>.foo(x: T), a star projection for
// A<*>::foo. Each type parameter is a type argument of f's receiver type,
// or that type.
func (c *Checker) recvTypeArgs(f *types.FunSym, rt types.Type) (types.Subst, bool) {
	if !f.Ext || f.Recv.K == types.Invalid || rt.K == types.Invalid {
		return nil, false
	}
	sub := types.Subst{}
	own := func(t types.Type) (*types.TypeParamSym, bool) {
		if t.K != types.TypeParam {
			return nil, false
		}
		p := t.Param()
		return p, slices.Contains(f.TypeParams, p)
	}
	recv := f.Recv
	if p, ok := own(recv); ok {
		if recv.N {
			rt = rt.NonNull()
		} else if types.MayBeNull(rt) {
			return nil, false
		}
		sub[p] = types.Arg{T: rt}
	} else if recv.K == types.Class && recv.A != nil {
		sup, ok := c.asSuper(rt, recv.C)
		if !ok || sup.A == nil || sup.A.Len() != recv.A.Len() {
			return nil, false
		}
		for i := range recv.A.Len() {
			if p, ok := own(recv.A.Get(i).T); ok && recv.A.Get(i).V == types.Inv {
				if _, dup := sub[p]; dup {
					return nil, false
				}
				sub[p] = sup.A.Get(i)
			}
		}
	}
	for _, p := range f.TypeParams {
		if _, ok := sub[p]; !ok {
			return nil, false
		}
	}
	return sub, true
}

// implicitRecvTypeArgsOK reports whether f, the generic extension that a
// reference without a receiver names, takes its type arguments from an
// implicit receiver, to which the reference is then bound, as in K2: ::bar
// in Box<String>.f() for fun <K> Box<K>.bar().
func (c *Checker) implicitRecvTypeArgsOK(f *types.FunSym, r *syntax.CallableRef, recvType types.Type, bound bool) bool {
	if bound || r.X != nil || r.Type != nil || recvType.K != types.Invalid {
		return false
	}
	_, ok := c.implicitRecvTypeArgs(f)
	return ok
}

// implicitRecvTypeArgs returns the type arguments of generic extension f
// from the innermost implicit receiver that gives them (see recvTypeArgs).
func (c *Checker) implicitRecvTypeArgs(f *types.FunSym) (types.Subst, bool) {
	if !f.Ext {
		return nil, false
	}
	for i := len(c.recvs) - 1; i >= 0; i-- {
		if sub, ok := c.recvTypeArgs(f, c.scope.narrowed(c.recvs[i].sym)); ok {
			return sub, true
		}
	}
	if c.cls != nil {
		return c.recvTypeArgs(f, c.cls.This())
	}
	return nil, false
}

// outerParams returns the number of the type parameters of cls that are
// its outer class's, if it is an inner class: a reference to its
// constructor takes them from its receiver.
func outerParams(cls *types.ClassSym) int {
	if cls.Inner {
		return cls.OuterParams
	}
	return 0
}

// implicitSubst gives the type arguments of owner, the class of a member
// that a reference without a receiver names, from the innermost implicit
// receiver of that class: ::yield in sequence<String> { } takes a String.
func (c *Checker) implicitSubst(owner *types.ClassSym) types.Subst {
	if owner == nil || len(owner.TypeParams) == 0 {
		return nil
	}
	for i := len(c.recvs) - 1; i >= 0; i-- {
		if sup, ok := c.asSuper(c.scope.narrowed(c.recvs[i].sym).NonNull(), owner); ok {
			return classSubst(sup)
		}
	}
	return nil
}

// objectStatic reports whether f is an object's @JvmStatic function: a
// static method, but a member of the object to Kotlin.
func objectStatic(f *types.FunSym) bool {
	return f.Static && f.Owner != nil && f.Owner.Object
}

// Property references as kotlin.reflect objects.
//
// A reference to a property whose expected type is KProperty1<T, V>, or
// another of kotlin.reflect's property types, is a KProperty object, as
// property(Money::currencyCode) needs, rather than a function, and so is
// one without an expected function type, val p = ::x, where kc can make
// one (see checkRef). It is still checked as a lambda, { p0 -> p0.p } for
// C::p, { x.p } for x::p and { p } for ::p, which is its object's get,
// and for a var, with a second one, which is its set. Its type is KProperty1<C, V> or
// KMutableProperty1<C, V> for C::p, KProperty0<V> or KMutableProperty0<V>
// for the others.

// kpropTypes are the expected types that make a reference a KProperty.
var kpropTypes = map[string]bool{
	"kotlin/reflect/KProperty0": true, "kotlin/reflect/KProperty1": true,
	"kotlin/reflect/KMutableProperty0": true, "kotlin/reflect/KMutableProperty1": true,
	"kotlin/reflect/KProperty": true, "kotlin/reflect/KMutableProperty": true,
	"kotlin/reflect/KCallable": true,
}

// wantsKProp reports whether a callable reference with expected type t
// is a property reference object.
func wantsKProp(x *syntax.Lambda, t types.Type) bool {
	t = t.Flex().NonNull()
	return x.Ref != nil && t.K == types.Class && kpropTypes[t.C.Name]
}

// kpropRef checks a property reference whose expected type, want, is one
// of kotlin.reflect's, and returns its type. Where a KCallable is
// expected, the reference may be a function's, a KFunctionN: ::box.
func (c *Checker) kpropRef(x *syntax.Lambda, want types.Type) types.Type {
	n := len(c.errs)
	ps, rt, ok := c.checkRef(x, lambdaWant{ret: noWant, prop: true, prop1: strings.HasSuffix(want.Flex().NonNull().C.Name, "Property1")})
	if ok {
		c.syntheticPropRef(x)
	}
	if (!ok || rt.K == types.Invalid) && len(c.errs) > n && want.Flex().NonNull().C.Name == "kotlin/reflect/KCallable" {
		errs := c.errs[n:]
		c.errs, x.KProp = c.errs[:n], nil
		if t := c.lambda(x, noWant); t.K != types.Invalid && len(c.errs) == n {
			return t
		}
		c.errs = append(c.errs[:n], errs...)
		return types.InvalidType
	}
	if !ok || rt.K == types.Invalid {
		return types.InvalidType
	}
	return c.kpropType(x, ps, rt)
}

// propRefMismatch returns the name of the error of property reference x,
// of type t, passed for a parameter whose type it doesn't fit, as K2
// names it: the reference's INAPPLICABLE_CANDIDATE, or NONE_APPLICABLE
// where its name has other candidates, which the expected type rejects
// as well: the functions of the name that the receiver takes, or an
// extension property of it besides a member. p0(B::three) for a
// KProperty0<Int>, of B's val three and a val <T> T.three,
// Map.Entry<K, *>::key in kt35887_simple.kt; not of a val String.three.
func (c *Checker) propRefMismatch(x *syntax.Lambda, t types.Type) string {
	k, r := x.KProp, x.Ref
	if k == nil || r == nil {
		return "INAPPLICABLE_CANDIDATE"
	}
	n := len(c.errs)
	defer func() { c.errs = c.errs[:n] }()
	var recv types.Type
	bound := k.Bound && r.Bound != nil
	if bound {
		recv = r.Bound.Type
	} else if t = t.Flex().NonNull(); t.K == types.Class && strings.HasSuffix(t.C.Name, "Property1") && t.A.Len() == 2 {
		recv = t.A.Get(0).T
	}
	cands := 1 + len(c.refFuns(r, recv, nil, bound))
	if bound {
		recv = r.Bound.Type
	}
	member := k.Prop != nil && k.Prop.Kind == types.Prop || k.Getter != nil && !k.Getter.Ext
	if member && recv.K != types.Invalid && c.hasExtProp(r.Name, recv) {
		cands++
	}
	if cands > 1 {
		return "NONE_APPLICABLE"
	}
	return "INAPPLICABLE_CANDIDATE"
}

// kpropType returns the type of property reference x, whose lambda takes
// ps and returns rt.
func (c *Checker) kpropType(x *syntax.Lambda, ps []types.Type, rt types.Type) types.Type {
	name := "kotlin/reflect/KProperty"
	if x.KProp.Set != nil {
		name = "kotlin/reflect/KMutableProperty"
	}
	args := []types.Arg{{T: rt}}
	if len(ps) == 1 {
		name += "1"
		args = append([]types.Arg{{T: ps[0]}}, args...)
	} else {
		name += "0"
	}
	cls := c.u.ext.class(name)
	if cls == nil {
		c.errorf(x.P, "", "property references need kotlin.reflect: compile with the standard library")
		return types.InvalidType
	}
	x.Ret = rt
	return types.GenericType(cls, args)
}

// kpropLambda checks a property reference's lambda, f, and its setter's,
// and sets x.KProp. bound is set on x::p.
func (c *Checker) kpropLambda(x *syntax.Lambda, f refForm, bound bool) ([]types.Type, types.Type, bool) {
	// A Java field that an invisible Kotlin property shadows is reported
	// of a bound reference only, as kotlinc's
	// FirFieldReferenceShadowedByInvisibleKotlinProperty, which needs a
	// dispatch receiver: this::a, not Derived::a. Either keeps its type.
	var notes []shadowNote
	saved := c.shadowNotes
	c.shadowNotes = &notes
	ps, rt, ok := c.kpropLambda1(x, f, bound)
	c.shadowNotes = saved
	c.refShadow = nil
	if ok && bound && len(notes) > 0 {
		c.refShadow = &notes[0] // reported once the reference is taken
	}
	return ps, rt, ok
}

// takeRefShadow reports the shadowed Java field that the property
// reference kpropLambda last checked uses, if any, once it is taken.
func (c *Checker) takeRefShadow() {
	if n := c.refShadow; n != nil {
		c.refShadow = nil
		c.fieldShadowed(n.p, n.shadow)
	}
}

func (c *Checker) kpropLambda1(x *syntax.Lambda, f refForm, bound bool) ([]types.Type, types.Type, bool) {
	p := x.P
	get := refLambda(p, f.params, &syntax.ExprStmt{X: f.body()})
	x.Arrow, x.Params, x.Body, x.Captures, x.This = true, get.Params, get.Body, nil, false
	savedProp := c.refProp
	c.refProp = &refPropUse{}
	ps, rt, ok := c.checkLambda1(x, lambdaWant{params: f.params, known: true, ret: noWant})
	c.refProp = savedProp
	if !ok || rt.K == types.Invalid || c.memberExtRef(x) || c.refContexts(x, p) {
		return ps, rt, false
	}
	k, mutable, this := c.refProperty(x, bound)
	if this != nil {
		x.Ref.X = this
		return c.checkRef(x, lambdaWant{ret: noWant, prop: true})
	}
	if k == nil {
		c.unsupported(p, "property reference", "%s as a kotlin.reflect object: only references to properties of classes, top-level properties and top-level extension properties are supported", refString(x.Ref))
		return ps, rt, false
	}
	if mutable {
		c.refSetter(x, k, f, rt)
	}
	x.KProp = k
	return ps, rt, true
}

// refLambda returns a lambda at p that takes params, named as a
// reference's, and runs body.
func refLambda(p syntax.Pos, params []types.Type, body syntax.Stmt) *syntax.Lambda {
	l := &syntax.Lambda{Arrow: true, Body: &syntax.Block{P: p, Stmts: []syntax.Stmt{body}}}
	l.P = p
	for k := range params {
		l.Params = append(l.Params, &syntax.LambdaParam{P: p, Name: refParam(k)})
	}
	return l
}

// refProperty returns the property that reference x, whose lambda is
// checked, names, and whether it can be set, or nil if its lambda reads
// none that a kotlin.reflect object can name. bound is set on x::p. For
// a ::p of this class's or an implicit receiver's property, which is that
// this::p, it returns the receiver instead.
func (c *Checker) refProperty(x *syntax.Lambda, bound bool) (k *syntax.KProp, mutable bool, this *syntax.This) {
	k = &syntax.KProp{Bound: bound}
	s, ok := x.Body.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return nil, false, nil
	}
	switch e := s.X.(type) {
	case *syntax.Member:
		switch {
		case e.Dispatch != nil:
		case e.Prop != nil && e.Prop.Kind == types.Prop:
			k.Prop, mutable = e.Prop, e.Prop.Mutable && (!e.Prop.SetterPrivate || c.inside(e.Prop.Owner))
		case e.Static != nil && !e.Entries && e.Getter != nil && e.Getter.Static && e.Getter.Name == "getEntries":
			// A Kotlin enum's entries, whose getter is the class's static
			// getEntries(). A Java enum's (Entries) has no getter.
			k.Getter = e.Getter
		case e.Getter != nil && e.Getter.Ext && e.Getter.Owner == nil:
			k.Getter, mutable = e.Getter, e.Getter.ExtSetter != nil
		case e.Getter != nil && !e.Getter.Ext && e.Getter.Owner != nil:
			// A property of a Kotlin class of the class path, or a Java
			// getter seen as one, as Enum's name and ordinal.
			if kp := e.Getter.Owner.KProps[x.Ref.Name]; kp != nil && kp.Getter == e.Getter {
				k.Getter, mutable = e.Getter, kp.Setter != nil
			} else if e.Getter.Owner.External {
				k.Getter, mutable = e.Getter, e.Setter != nil
			}
		case e.Field != nil:
			// A Java class's static field.
			k.Prop, mutable = e.Field, e.Field.Mutable
		case e.Builtin == types.CharCode:
			if c.u.ext.class("kotlin/CharCodeKt") != nil {
				k.Getter = &types.FunSym{Name: "getCode", Facade: "kotlin/CharCodeKt", Desc: "(C)I", Ext: true, Recv: types.CharType, Ret: types.IntType, Resolved: true}
			}
		case e.Builtin == types.StrLength:
			if s := c.u.ext.class("java/lang/String"); s != nil {
				k.Getter = &types.FunSym{Name: "length", Owner: s, Desc: "()I", Ret: types.IntType, Resolved: true}
			}
		}
	case *syntax.Ident:
		switch {
		case e.Sym != nil && e.Sym.Kind == types.Global && e.Getter == nil && e.Member == nil:
			k.Prop, mutable = e.Sym, e.Sym.Mutable
		case e.Member != nil && e.Member.Field != nil:
			// A Java class's static field, imported or inherited.
			k.Prop, mutable = e.Member.Field, e.Member.Field.Mutable
		case !bound && e.Member == nil && c.cls != nil &&
			(e.Sym != nil && e.Sym.Kind == types.Prop && c.cls.IsSubclassOf(e.Sym.Owner) || e.Getter != nil && e.Getter.Owner != nil && c.cls.IsSubclassOf(e.Getter.Owner) ||
				e.Sym != nil && e.Sym.Kind == types.Param && c.userProp(c.cls, e.Name) != nil && c.userProp(c.cls, e.Name).Kind == types.Prop):
			// ::p for a property of this class is this::p, also where p
			// is a constructor's parameter, which a reference can't name.
			this = &syntax.This{Class: true}
		case !bound && e.Member != nil && implicitRecvThis(e.Member.X) != nil:
			// ::p for a property of an implicit receiver, a lambda's, is
			// that receiver's this::p: bar(::a) in myBuilder { }.
			r := implicitRecvThis(e.Member.X)
			this = &syntax.This{Recv: r.Recv, Implicit: true, Label: r.Label}
		case !bound && c.outerPropLabel(e) != "":
			this = &syntax.This{Label: c.outerPropLabel(e)} // this@Outer::p in an inner class
		case !bound:
			this = c.impliedReceiver(x) // an object's or a companion's
		}
	}
	if this != nil {
		this.P = x.P
		return nil, false, this
	}
	if k.Prop == nil && k.Getter == nil {
		return nil, false, nil
	}
	return k, mutable, nil
}

// impliedReceiver returns the receiver of the member or extension that
// reference x, ::f, checked, names, as an expression for the code around
// x: this, an outer class's or a lambda's, or an object; or nil if it has
// none. For ::Inner, it is the outer class's instance.
func (c *Checker) impliedReceiver(x *syntax.Lambda) *syntax.This {
	s, ok := x.Body.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return nil
	}
	var recv syntax.Expr
	var owner *types.ClassSym
	e := s.X
	if call, ok := e.(*syntax.Call); ok {
		switch f := call.Sym; {
		case call.Invoke:
			return nil
		case call.Ctor != nil:
			recv = call.Outer
			if recv == nil {
				return nil
			}
		case f != nil && f.Owner != nil && (!f.Static || f.Owner.Object):
			owner = f.Owner
		}
		if recv == nil {
			e = call.Fun
		}
	}
	switch e := e.(type) {
	case *syntax.Member:
		recv = e.X
	case *syntax.Ident:
		switch {
		case e.Member != nil:
			recv = e.Member.X
		case e.Sym != nil && e.Sym.Kind == types.Prop:
			owner = e.Sym.Owner
		case e.Getter != nil && !e.Getter.Static:
			owner = e.Getter.Owner
		}
	}
	this := &syntax.This{}
	this.P = x.P
	object := func(o *types.ClassSym) *syntax.This {
		if c.cls != nil && c.cls.IsSubclassOf(o) {
			this.Class = true
		} else {
			this.Obj, this.Implicit = o, true
		}
		return this
	}
	switch e := recv.(type) {
	case *syntax.This:
		switch {
		case e.Recv != nil:
			this.Recv, this.Label, this.Implicit = e.Recv, e.Label, true
		case e.Obj != nil:
			this.Obj, this.Implicit = e.Obj, true
		default:
			this.Label, this.Class = e.Label, e.Class
		}
		return this
	case *syntax.Ident:
		if e.Object != nil {
			return object(e.Object)
		}
		return nil
	case nil:
	default:
		return nil
	}
	switch {
	case owner == nil:
	case owner.Object:
		return object(owner)
	case c.cls != nil && c.cls.IsSubclassOf(owner):
		this.Class = true
		return this
	case c.cls != nil:
		for k := c.cls; k.Inner && k.Outer != nil; k = k.Outer {
			if d, ok := k.Outer.Decl.(*syntax.ClassDecl); ok && k.Outer.IsSubclassOf(owner) {
				this.Label = d.Name
				if d.Name == "" {
					return nil
				}
				return this
			}
		}
	}
	return nil
}

// refSetter sets k.Set, the setter of the property of type rt that
// reference x, of form f, names, whose value is its last parameter, unless
// it can't be called.
func (c *Checker) refSetter(x *syntax.Lambda, k *syntax.KProp, f refForm, rt types.Type) {
	p, bound := x.P, k.Bound
	// Its set: the value is the last parameter.
	params := append(slices.Clone(f.params), rt)
	recvs := []types.Type{{}}
	switch {
	case !bound && len(f.params) > 0 && capturedMutable(f.params[0], k):
		// Klass<out N>::p: kotlinc's KMutableProperty1<Klass<out
		// N>, Generic<out N>>, whose set takes a Generic<out N> it
		// may not hold, and sets it as Klass<*>'s, or for a var t:
		// T, Klass<N>'s, of which the JVM sees no difference.
		k.Captured, recvs = true, []types.Type{starredArgs(f.params[0]), c.boundArgs(f.params[0])}
	case bound && x.Ref.Bound != nil && capturedMutable(x.Ref.Bound.Type, k):
		k.Captured = true // k::p of k: Klass<*>
	}
	for _, recv := range recvs {
		if recv.K != types.Invalid {
			params[0] = recv
		}
		value := &syntax.Ident{Name: refParam(len(f.params))}
		value.P = p
		set := refLambda(p, params, &syntax.Assign{P: p, Op: syntax.ASSIGN, Target: f.body(), Value: value})
		n := len(c.errs)
		_, _, ok := c.checkLambda1(set, lambdaWant{params: params, known: true, ret: types.UnitType, check: true})
		if ok && len(c.errs) == n {
			set.Ret, k.Set = types.UnitType, set
			break
		}
		c.errs = c.errs[:n] // a setter it can't call: a KProperty
	}
	k.Captured = k.Captured && k.Set != nil
}

// capturedMutable reports whether recv, the receiver type of a
// reference to the property of k, projects a type parameter of its class
// that the property's type mentions: Klass<*> for a var p: Generic<T> of
// Klass<T>, whose type through it is captured.
func capturedMutable(recv types.Type, k *syntax.KProp) bool {
	recv = recv.Flex().NonNull()
	if recv.K != types.Class || recv.A == nil {
		return false
	}
	var t types.Type
	switch {
	case k.Prop != nil && k.Prop.Owner == recv.C:
		t = k.Prop.Type
	case k.Getter != nil && k.Getter.Owner == recv.C && !k.Getter.Ext:
		t = k.Getter.Ret
	default:
		return false
	}
	for i, a := range recv.A.List {
		if a.V != types.Inv && i < len(recv.C.TypeParams) && mentionsParam(t, recv.C.TypeParams[i]) {
			return true
		}
	}
	return false
}

// starredArgs returns class type t with its projected arguments stars.
func starredArgs(t types.Type) types.Type {
	u := t.Flex().NonNull()
	args := make([]types.Arg, u.A.Len())
	for i, a := range u.A.List {
		if a.V != types.Inv {
			a = types.Arg{V: types.Star}
		}
		args[i] = a
	}
	return types.GenericType(u.C, args)
}

// boundArgs returns class type t with its projected arguments their
// bounds: Klass<N> for Klass<out N> or Klass<in N>, Klass<Any?> for
// Klass<*>.
func (c *Checker) boundArgs(t types.Type) types.Type {
	u := t.Flex().NonNull()
	args := make([]types.Arg, u.A.Len())
	for i, a := range u.A.List {
		switch {
		case a.V == types.Star:
			b := types.AnyType.Nullable()
			if i < len(u.C.TypeParams) {
				if bs := u.C.TypeParams[i].Bounds; len(bs) == 1 && !bs[0].HasParams() {
					b = bs[0]
				}
			}
			a = types.Arg{T: b}
		case a.V != types.Inv:
			a = types.Arg{T: a.T}
		}
		args[i] = a
	}
	return types.GenericType(u.C, args)
}

// Function references as kotlin.reflect objects.
//
// A reference to a function whose expected type is KFunctionN<P1, ...,
// Pn, R> is checked as one whose expected type is the function type
// (P1, ..., Pn) -> R, which KFunctionN extends, and its object is a
// FunctionReference with the function's name, as kotlinc's
// createSegmentFunction(): KFunction2<Long, S, S> = ::createSegment.

// kfunWant returns the function type that a callable reference with
// expected type t is checked against, if t is a KFunctionN or a
// KSuspendFunctionN.
func (c *Checker) kfunWant(t types.Type) (types.Type, bool) {
	t = t.Flex().NonNull()
	if t.K != types.Class || t.A == nil {
		return types.Type{}, false
	}
	n, kind, ok := kfunctionArity(t.C)
	if !ok {
		return types.Type{}, false
	}
	switch kind {
	case kfunSuspend:
		return c.asSuper(t, c.u.ext.funcs.SuspendClass(n))
	case kfunComposable:
		return c.asSuper(t, c.u.ext.funcs.ComposableClass(n))
	}
	return c.asSuper(t, c.u.ext.funcs.Class(n))
}

// kfunRef checks a reference x to a function whose expected type is
// KFunctionN or KSuspendFunctionN want, and returns its type.
func (c *Checker) kfunRef(x *syntax.Lambda, want, fn types.Type) types.Type {
	n := len(c.errs)
	t := c.lambda(x, fn)
	if t.K == types.Invalid || len(c.errs) > n {
		return types.InvalidType // already reported
	}
	if c.composableRefs[x] == refComposable {
		return t // a KComposableFunctionN, which doesn't fit want
	}
	call := kfunCall(x)
	if call == nil {
		call = builtinKFunCall(x)
	}
	if call != nil {
		if adapted, _ := refAdaptation(x, call); adapted {
			// As kotlinc: a reference that leaves parameters to their
			// defaults or varargs, ignores a result or converts to a
			// suspend function isn't a KFunction.
			if c.initResult(x) {
				// val k: KFunction0<String> = ::foo, for a foo(x: String =
				// ""), names foo's KFunction1, which isn't one.
				c.errorf(x.P, "INITIALIZER_TYPE_MISMATCH", "adapted callable reference cannot be used against a reflection type")
			} else {
				c.errorf(x.P, "ADAPTED_CALLABLE_REFERENCE_AGAINST_REFLECTION_TYPE", "adapted callable reference cannot be resolved against reflective types")
			}
			return types.InvalidType
		}
	}
	if call == nil {
		c.unsupported(x.P, "callable reference", "%s as a kotlin.reflect object: only references to functions and constructors of classes are supported", refString(x.Ref))
		return types.InvalidType
	}
	c.setKFun(x, call)
	return types.GenericType(want.Flex().NonNull().C, t.A.List)
}

// initResult reports whether x is the initializer of the declaration
// being checked, or what one of its if's or when's branches results in:
// as K2, a reference there that would need adapting is checked as an
// initializer of the declared type, not resolved against it as an
// argument is.
func (c *Checker) initResult(x syntax.Expr) bool {
	var results func(e syntax.Expr) bool
	block := func(b *syntax.Block) bool {
		if b == nil || len(b.Stmts) == 0 {
			return false
		}
		es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt)
		return ok && results(es.X)
	}
	results = func(e syntax.Expr) bool {
		switch e := e.(type) {
		case *syntax.If:
			return block(e.Then) || block(e.Else)
		case *syntax.When:
			return slices.ContainsFunc(e.Branches, func(b *syntax.WhenBranch) bool { return block(b.Body) })
		}
		return e == x
	}
	return c.initExpr != nil && results(c.initExpr)
}

// setKFun makes reference x, to the function that call calls, a
// kotlin.reflect object, of a class of its own. One whose invoke may be a
// state machine keeps its Class, as a suspend lambda.
func (c *Checker) setKFun(x *syntax.Lambda, call *syntax.Call) {
	x.KFun = call
	x.Ref.Lib = c.refLib(x, call)
	if x.Suspend && x.SAM == nil && x.Class != "" && call.Sym != nil && call.Sym.Suspend && refStateMachine(x, call.Sym) {
		x.KFunClass = ""
		return
	}
	if x.KFunClass == "" && x.Class != "" {
		// A suspend conversion's, named as a suspend lambda's: its object
		// is a reference whose invoke calls the function instead.
		cls := x.Class
		x.KFunClass, x.Class = cls, ""
	}
	if x.KFunClass == "" {
		x.KFunClass = c.anonName()
	}
}

// refLib returns the standard library's function that reference x names
// if call, its lambda's, is of one that kc builds in, or nil.
func (c *Checker) refLib(x *syntax.Lambda, call *syntax.Call) *types.LibFun {
	if f := call.Sym; f != nil {
		return f.Lib
	}
	recv := x.Ref.Recv
	if x.Ref.Bound != nil {
		recv = x.Ref.Bound.Type
	}
	if recv = recv.Flex(); !stdlibExt(recv, x.Ref.Name) && (recv != types.StringType || x.Ref.Name != "isEmpty" && x.Ref.Name != "substring") {
		return nil // a member
	}
	for _, cl := range c.extCallees(x.Ref.Name, recv) {
		if f := cl.f; strings.HasPrefix(f.Facade, "kotlin/") && len(f.Params) == len(call.Args) && !f.Hidden && !deprecatedHidden(f) {
			if f.Lib != nil {
				return f.Lib
			}
			return &types.LibFun{Owner: f.Facade, Sig: f.JVM() + f.Desc}
		}
	}
	return nil
}

// refCall returns the call of the function that reference x, checked, is
// to, if its object can be a FunctionReference: kfunCall's, or
// builtinKFunCall's.
func refCall(x *syntax.Lambda) *syntax.Call {
	if call := kfunCall(x); call != nil {
		if !hasJVMOwner(call) {
			return nil
		}
		return call
	}
	return builtinKFunCall(x)
}

// kfunCall returns the call of the function that reference x, checked,
// is to, if it can be a kotlin.reflect object: a function's or a class's
// constructor's.
func kfunCall(x *syntax.Lambda) *syntax.Call {
	if len(x.Body.Stmts) == 0 {
		return nil // not resolved
	}
	call, ok := x.Body.Stmts[0].(*syntax.ExprStmt).X.(*syntax.Call)
	if !ok || call.Sym == nil || call.Invoke || x.KProp != nil || call.Ctor != nil && call.Ctor.Annotation {
		return nil
	}
	return call
}

// builtinKFunCall returns the call of reference x's lambda, if it is the
// call of a built-in member of its receiver, as Int::and's: its
// kotlin.reflect object names the receiver's class (see kfunArgs in
// internal/codegen), as kotlinc's names kotlin.Int.
func builtinKFunCall(x *syntax.Lambda) *syntax.Call {
	if len(x.Body.Stmts) == 0 || x.KProp != nil || x.Ref.Prop != nil {
		return nil
	}
	s, ok := x.Body.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return nil
	}
	call, ok := s.X.(*syntax.Call)
	if !ok || call.Sym != nil || call.Builtin == 0 || call.Invoke || call.Ctor != nil {
		return nil
	}
	if call.Builtin == types.NewString {
		return call // ::String
	}
	recv := x.Ref.Recv
	if x.Ref.Bound != nil {
		recv = x.Ref.Bound.Type
	}
	if recv.K == types.Invalid {
		return nil
	}
	if _, ok := types.Desc(types.Erase(recv.NonNull())); !ok {
		return nil
	}
	return call
}

// refStateMachine reports whether the invoke of reference x, of a suspend
// function type, to suspend function f is a state machine of its own with
// kotlinc, rather than a call whose result it returns: if x ignores f's
// result, if f is inline, whose body it copies, or if f returns a value
// class's underlying reference, which it boxes.
func refStateMachine(x *syntax.Lambda, f *types.FunSym) bool {
	r := f.Ret
	return x.Ret.K == types.Unit && r.K != types.Unit || syntax.SourceInline(f) != nil || f.Inline != nil ||
		types.Unboxed(r) && !types.Repr(r).IsPrimitive()
}

// hasCallable reports whether cls has a member function or a property
// named name.
// refNested returns the nested class whose constructor Outer::Nested names,
// or nil: a class nested in a class, or, as in K2, in an object or a
// typealias's class, A::Wrapper, unless the object has a member of that
// name.
func (c *Checker) refNested(outer, name string) *types.ClassSym {
	cls := c.lookupClass(outer + "." + name)
	if cls == nil {
		if o := c.lookupClass(outer); o != nil && c.lookupAlias(outer) != nil {
			cls = c.nestedOf(o, name)
			if o.Ensure(); cls == nil && o.Aliases[name] != nil {
				// A nested typealias through one of the outer class:
				// GtoG::Nested, for typealias GtoG<B> = G<B> and G's
				// typealias Nested = Other.
				cls = c.aliasClass(o.Aliases[name])
			}
		}
	}
	if cls == nil || ensured(cls).Object || cls.Inner {
		return nil
	}
	if o := c.lookupClass(outer); o != nil && ensured(o).Object && c.hasCallable(o, name) {
		return nil
	}
	return cls
}

// javaSAMIface reports whether cls is a Java SAM interface, which, unlike
// a Kotlin fun interface, has no constructor a reference can name.
// refRecvCands returns the number of the candidates K2 finds for
// unbound reference r, of a receiver of type recvType, where none takes
// the expected type's receiver: the class's functions of the name and
// its property, a builtin's members, and the extensions that take the
// receiver, which K2 reports with the members. Double::toString is
// Double's and Any?'s, Double::plus overloaded, Boolean::not one.
func (c *Checker) refRecvCands(r *syntax.CallableRef, recvType types.Type, static *types.ClassSym) int {
	n := len(c.errs)
	defer func() { c.errs = c.errs[:n] }()
	seen := map[*types.FunSym]bool{}
	for _, f := range slices.Concat(c.refFuns(r, recvType, static, false), calleeFuns(c.extCallees(r.Name, recvType))) {
		seen[f] = true
	}
	k := len(seen)
	if r.Name == "toString" && !slices.ContainsFunc(slices.Collect(maps.Keys(seen)), func(f *types.FunSym) bool { return f.Ext && f.Recv.K == types.Any && f.Recv.N }) {
		k++ // Any?.toString(), which kc builds in
	}
	if recvType.K == types.Class && c.hasProp(recvType.C, r.Name) {
		k++
	}
	if _, ok := builtinRefParams(recvType, r.Name); ok {
		k++
	} else if builtinFun(recvType, r.Name, 1) {
		k += 2 // the numbers' operators are overloaded
	}
	return k
}

// companionNames reports whether companion object comp has a callable
// named name, or an extension of it does: a reference bound to it may
// name that.
func (c *Checker) companionNames(comp *types.ClassSym, name string) bool {
	t := ensured(comp).This()
	return c.hasCallable(comp, name) || c.hasInner(comp, name) || len(c.extCallees(name, t)) > 0 || c.hasExtProp(name, t)
}

// refClasses returns the classes whose constructors ::name may refer to,
// for a simple name: the one it names, nil if none, but instead of a
// built-in interface, or after another built-in class, the star imports'
// (see callClassifier).
func (c *Checker) refClasses(name string) []*types.ClassSym {
	cls := c.lookupClass(name)
	if cls == nil {
		return []*types.ClassSym{nil}
	}
	k := c.starPastBuiltin(name, c.findClassifier(name))
	alt := k.cls
	if k.alias != nil {
		alt = c.aliasClass(k.alias)
	}
	switch {
	case alt == nil:
		return []*types.ClassSym{cls}
	case cls.Interface && !isAnnotationClass(cls):
		return []*types.ClassSym{alt}
	}
	return []*types.ClassSym{cls, alt}
}

func (c *Checker) javaSAMIface(cls *types.ClassSym) bool {
	return cls != nil && !cls.Fun && !isAnnotationClass(cls) && cls.KotlinName == "" && c.sam(cls) != nil
}

func (c *Checker) hasCallable(cls *types.ClassSym, name string) bool {
	return len(c.javaMethods(cls, name)) > 0 || c.hasProp(cls, name)
}

// implicitRecvThis returns x if it is the implicit this of a receiver
// that isn't the class's, as a lambda's, or nil.
func implicitRecvThis(x syntax.Expr) *syntax.This {
	if t, ok := x.(*syntax.This); ok && t.Implicit && t.Recv != nil {
		return t
	}
	return nil
}

// variableRef reports whether ::name, which finds local v, refers to v:
// a local, a parameter or a property's field, which Kotlin can't refer
// to. A function or a property of the name wins, as K2 resolves callable
// references: a constructor parameter's property, a member's or a
// top-level one.
func (c *Checker) variableRef(v *types.VarSym, name string) bool {
	switch v.Kind {
	case types.BackingField:
		return true
	case types.Local, types.Param:
		if cp, ok := v.Decl.(*syntax.CtorParam); ok && cp.IsProp {
			return false
		}
		if c.nonLocalVar(name) {
			return false
		}
		fs, _ := c.scope.findFuns(name)
		return len(fs) == 0 && len(c.topFuns(name)) == 0 && (!c.u.ext.kotlin || len(c.kotlinFuns(name, false)) == 0)
	}
	return false
}

// starAliasBounds warns at p if t, the expansion of a typealias written
// without its type arguments on the left of a class literal, which are
// stars, has a type argument out of its bounds:
// UPPER_BOUND_VIOLATED_IN_LHS_OF_CLASS_LITERAL_WARNING of TA::class for
// typealias TA<T> = C<Int, List<T>> and class C<X, Y : X>.
func (c *Checker) starAliasBounds(t types.Type, p syntax.Pos) {
	if t.K != types.Class || t.A == nil || len(t.C.TypeParams) != len(t.A.List) {
		return
	}
	s := classSubst(t)
	for i, a := range t.A.List {
		if a.V == types.Star || a.T.K == types.Invalid {
			continue
		}
		for _, b := range t.C.TypeParams[i].Bounds {
			if b = s.Apply(b); b.K != types.Invalid && !b.HasVars() && !c.subtype(a.T, b) {
				c.warnf(p, "UPPER_BOUND_VIOLATED_IN_LHS_OF_CLASS_LITERAL_WARNING", "star projected type alias leads to incompatible upper bound: type parameter '%s' must be subtype of '%s', but actual: '%s'. Consider using the expanded class instead", t.C.TypeParams[i].Name, b, a.T)
				return
			}
		}
	}
}

// kclassSignatures reports, as K2's FirKClassWithIncorrectTypeArgumentChecker,
// a top-level function or property whose inferred type is KClass<T>, or
// has KClass<T> as a type argument (List<KClass<T>>), of a T::class of a
// type parameter T that isn't reified and may be null: once for each such
// KClass, on the declaration (KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE).
// T::class is an error then too, but its type, KClass<T>, has no other.
func (c *Checker) kclassSignatures() {
	for _, d := range c.file.Decls {
		var t types.Type
		var p syntax.Pos
		switch d := d.(type) {
		case *syntax.FunDecl:
			if d.Ret != nil || d.ExprBody == nil || d.Sym == nil || d.Generated {
				continue
			}
			t, p = d.Sym.Ret, namePos(d.NameP, d.P)
		case *syntax.PropDecl:
			if d.Type != nil || d.Sym == nil || d.Generated {
				continue
			}
			t, p = d.Sym.Type, namePos(d.NameP, d.P)
		default:
			continue
		}
		for _, tp := range kclassErrorParams(t) {
			c.errorf(p, "KCLASS_WITH_NULLABLE_TYPE_PARAMETER_IN_SIGNATURE",
				"declaration has an inconsistent return type. Add upper bound 'Any' for type parameter '%s' or specify return type explicitly", tp.Name)
		}
	}
}

// kclassErrorParams returns the nullable type parameters of the
// KClass<T> of a T::class that t is, or has as type arguments, in order.
func kclassErrorParams(t types.Type) []*types.TypeParamSym {
	var ps []*types.TypeParamSym
	kclass := func(t types.Type) {
		if t.K != types.Class || t.C.Name != "kotlin/reflect/KClass" || t.A.Len() != 1 {
			return
		}
		if a := t.A.Get(0); a.V != types.Star {
			if tp := a.T.ErrorParam(); tp != nil && tp.NullableBound() {
				ps = append(ps, tp)
			}
		}
	}
	kclass(t)
	if t.K == types.Class {
		for i := range t.A.Len() {
			if a := t.A.Get(i); a.V != types.Star {
				kclass(a.T)
			}
		}
	}
	return ps
}

// namePos returns name, the position of a declaration's name, at which
// kotlinc reports some of its errors, or at, the declaration's own, if
// the name has none.
func namePos(name, at syntax.Pos) syntax.Pos {
	if name.Line == 0 {
		return at
	}
	return name
}

// otherMemberExts returns the number of the extension functions and
// properties named name that class type t, or a supertype, declares,
// none of them of a receiver t is: Int.x and String.x of Foo for Foo::x
// in Foo, where they are in scope. It returns 0 if one of them extends t,
// which memberExtRef reports, or the code isn't in the class.
func (c *Checker) otherMemberExts(t types.Type, name string) int {
	n := 0
	seen := map[*types.ClassSym]bool{}
	var walk func(k *types.ClassSym) bool
	walk = func(k *types.ClassSym) bool {
		if k == nil || seen[k] {
			return true
		}
		seen[k] = true
		k.Ensure()
		if !slices.ContainsFunc(c.enclosingClasses(), func(e *types.ClassSym) bool { return e == k || e.IsSubclassOf(k) }) {
			// Outside the class, its extensions aren't in scope at all:
			// A::extInt is unresolved, as in K2.
			return false
		}
		for _, fs := range [][]*types.FunSym{k.ExtMethods[name], k.ExtProps[name]} {
			for _, f := range fs {
				if f.Recv.K == types.Invalid || c.subtype(t, f.Recv) {
					return false
				}
				n++
			}
		}
		for _, st := range k.Supers {
			if st.K == types.Class && !walk(st.C) {
				return false
			}
		}
		return true
	}
	if !walk(t.C) {
		return 0
	}
	return n
}

// hasExtProp reports whether an extension property named name takes a
// receiver of type t, without reporting errors.
func (c *Checker) hasExtProp(name string, t types.Type) bool {
	n := len(c.errs)
	_, found := c.extProp(&syntax.Member{Name: name}, t)
	c.errs = c.errs[:n]
	return found
}

// valueLHS reports whether ref, on the left of :: with type arguments or
// a ?, is a value, as K2 reads it: a name of a property in scope, or a
// chain of members from one, a of a<T>::foo or a.b<Int>.c::foo, or, with
// a ?, a simple name of nothing at all, unresolved?::foo.
func (c *Checker) valueLHS(ref *syntax.TypeRef) bool {
	if ref.Known != nil {
		return false
	}
	first := ref
	for first.Outer != nil {
		first = first.Outer
	}
	head, _, dotted := strings.Cut(first.Name, ".")
	if kotlinTypes[head] || c.lookupTypeParam(head) != nil {
		return false
	}
	if c.isVar(head) || c.implicitExtProp(head) {
		return true
	}
	return !dotted && ref.Outer == nil && ref.Nullable && len(ref.Args) == 0 && c.lookupClass(ref.Name) == nil && c.lookupAlias(ref.Name) == nil
}

// valueLHSType returns the type of the value that ref, of valueLHS,
// names, and reports its type arguments, as kotlinc does
// (EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS).
func (c *Checker) valueLHSType(ref *syntax.TypeRef) types.Type {
	var chain []*syntax.TypeRef // outermost first
	for r := ref; r != nil; r = r.Outer {
		chain = append([]*syntax.TypeRef{r}, chain...)
	}
	var x syntax.Expr
	var argsAt []syntax.Pos
	done := ""
	for _, r := range chain {
		names := strings.TrimPrefix(r.Name, done)
		done = r.Name + "."
		for _, name := range strings.Split(strings.TrimPrefix(names, "."), ".") {
			if x == nil {
				id := &syntax.Ident{Name: name}
				id.P = ref.P
				x = id
			} else {
				m := &syntax.Member{X: x, Name: name}
				m.P = ref.P
				x = m
			}
		}
		if len(r.Args) > 0 {
			argsAt = append(argsAt, r.ArgsP)
		}
	}
	n := len(c.errs)
	t := c.value(x, noWant)
	unresolved := slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "UNRESOLVED_REFERENCE" })
	for _, r := range chain {
		for _, a := range r.Args {
			if a.Type != nil {
				c.resolveType(a.Type)
			}
		}
	}
	if !unresolved {
		for _, p := range argsAt {
			c.errorf(p, "EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS", "explicit type arguments are not allowed on a property access")
		}
	}
	return t
}

// implicitExtProp reports whether an extension property named name takes
// an implicit receiver: a of val <T> List<T>.a in fun <T> List<T>.f().
func (c *Checker) implicitExtProp(name string) bool {
	has := func(v *types.VarSym) bool { return v != nil && c.hasExtProp(name, c.scope.narrowed(v)) }
	if has(c.this) {
		return true
	}
	for i := range c.recvs {
		if has(c.recvs[i].sym) {
			return true
		}
	}
	return false
}

// refPastLocals reports whether a reference to name, whose closest
// functions are the local fs, names the top-level ones instead, as K2's
// tower goes past a level none of whose functions fits the expected
// type: of a local ms(): String and a top-level ms(): Int, takeI(::ms)
// for a () -> Int names the second. The call the reference's body makes
// (FromRef) resolves the same way.
func (c *Checker) refPastLocals(fs []*types.FunSym, name string) bool {
	w := c.refWant
	if w == nil || len(fs) == 0 || slices.ContainsFunc(fs, func(f *types.FunSym) bool { return c.mayFitRefWant(f, w) }) {
		return false
	}
	return slices.ContainsFunc(c.topFuns(name), func(f *types.FunSym) bool { return c.mayFitRefWant(f, w) })
}

// mayFitRefWant reports whether a reference to f may fit the expected
// function type w: false only if f, not generic, takes another number of
// parameters, without defaults or varargs, or one that w's parameter type
// isn't a subtype of, or gives a result that isn't a subtype of w's, all
// of them proper types.
func (c *Checker) mayFitRefWant(f *types.FunSym, w *lambdaWant) bool {
	peekFun(f)
	if f.Ext || len(f.TypeParams) > 0 || len(f.Contexts) > 0 || w.ctx > 0 || w.recv || f.Owner != nil && !f.Static {
		return true
	}
	if slices.ContainsFunc(f.Params, func(q *types.VarSym) bool { return q.Vararg || q.Default }) {
		return true
	}
	if len(f.Params) != len(w.params) {
		return false
	}
	for i, q := range f.Params {
		p := w.params[i]
		if p.K == types.Invalid || p.HasVars() || p.HasParams() || q.Type.K == types.Invalid || q.Type.HasParams() {
			continue
		}
		if !c.subtype(p, q.Type) {
			return false
		}
	}
	if r := w.ret; r.K != types.Invalid && r.K != types.Unit && !r.HasVars() && !r.HasParams() && f.Ret.K != types.Invalid && !f.Ret.HasParams() {
		return c.subtype(f.Ret, r)
	}
	return true
}

// notInvocable reports whether the errors after the first n, of the call
// the function form of a reference at p makes, say only that the value
// of the name can't be invoked.
func (c *Checker) notInvocable(n int, p syntax.Pos) bool {
	if len(c.errs) == n {
		return false
	}
	for _, e := range c.errs[n:] {
		switch {
		case e.Name == "UNRESOLVED_REFERENCE" && strings.Contains(e.Msg, "which cannot be invoked as a function"):
		case e.Name == "FUNCTION_EXPECTED" && strings.Contains(e.Msg, "cannot be invoked as a function"):
		default:
			return false
		}
	}
	return true
}

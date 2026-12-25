package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

func (c *Checker) call(x *syntax.Call, want types.Type, sink *system) types.Type {
	if c.u.powerNames != nil {
		if t, ok := c.powerCall(x, want); ok {
			return t
		}
	}
	type mark struct{ cons, joined, extra int }
	var marks []mark
	amb := c.ambiguities
	for _, r := range c.pclaRuns {
		marks = append(marks, mark{len(r.cons), len(r.joined), len(r.extra)})
	}
	for i, a := range x.Args {
		if l, ok := a.(*syntax.Lambda); ok && l.AnonNamed {
			// fun f() {} as an argument: K2's error expression, a
			// value of the error type, not a function literal, so
			// run(fun f() {}) can't infer its R. Its body is checked
			// once, here.
			c.lambda(l, noWant)
			ch := &syntax.Checked{X: l}
			ch.P, ch.T = l.P, errorNotNull
			x.Args[i] = ch
			continue
		}
		c.csrArgTail(a, false, true)
	}
	nerrs := len(c.errs)
	t := c.call1(x, want, sink)
	if delegateCall(x) {
		c.delegateErrors(x, nerrs)
	}
	if id, ok := x.Fun.(*syntax.Ident); ok && id.Underscore && x.Ctor != nil {
		// _<Any>() of a class `_`, not the CHECK_TYPE helper.
		c.errorf(id.P, "UNDERSCORE_USAGE_WITHOUT_BACKTICKS", "names _, __, ___, ..., can be used only in back-ticks (`_`, `__`, `___`, ...)")
	}
	if c.ambiguities > amb {
		// An ambiguous call in a builder's lambda gives the builder's
		// variables nothing, as in kotlinc: what its candidates
		// recorded is dropped, what the calls before it did stays.
		for i, r := range c.pclaRuns[:len(marks)] {
			m := marks[i]
			if len(r.cons) < m.cons || len(r.joined) < m.joined || len(r.extra) < m.extra {
				continue
			}
			for _, v := range r.extra[m.extra:] {
				delete(c.stubs, v)
			}
			r.cons, r.joined, r.extra = r.cons[:m.cons], r.joined[:m.joined], r.extra[:m.extra]
		}
	}
	if len(c.pclaRuns) > 0 {
		t = c.pclaFailedCall(x, t)
	}
	if len(c.uninferred) > 0 {
		c.uninferredArg(x)
	}
	return t
}

func (c *Checker) call1(x *syntax.Call, want types.Type, sink *system) types.Type {
	savedRecvCall := c.wrongRecvCall
	c.wrongRecvCall = x
	defer func() { c.wrongRecvCall = savedRecvCall }()
	if x.Safe && x.Recv {
		return c.safeRecvCall(x, want)
	}
	if m, ok := x.Fun.(*syntax.Member); x.Recv || ok && (m.Paren || m.Grouped) {
		// (a?.b)(v) invokes the value of a?.b: the parentheses end
		// its chain. So does (a.b)(v), of a property b, not a function.
		return c.invoke(x, want, sink)
	}
	if id, ok := x.Fun.(*syntax.Ident); ok && id.Grouped {
		return c.invoke(x, want, sink) // (a)(v): the value of a, not a function a
	}
	if m, ok := x.Fun.(*syntax.Member); ok {
		c.parenthesizedPackage(m) // (p1.p2).foo()
	}
	if t, ok := c.safeChainInvoke(x, want, sink); ok {
		return t
	}
	if t, ok := c.typedCall(x); ok {
		return t
	}
	switch fn := x.Fun.(type) {
	case *syntax.Ident:
		return c.callIdent(x, fn, want, sink)
	case *syntax.Member:
		return c.intersectionResult(x, c.callMember(x, fn, want, sink))
	}
	return c.invoke(x, want, sink)
}

// callIdent resolves a call of a simple name, f(), in Kotlin's order of
// scopes: locals, implicit receivers, the class's members and the objects
// in scope, imports, top-level functions, constructors and the default
// imports.
func (c *Checker) callIdent(x *syntax.Call, fn *syntax.Ident, want types.Type, sink *system) types.Type {
	name := fn.Name
	if show := c.hideUnfitLocals(name, x); show != nil {
		defer show()
	}
	// A variable that can't be invoked doesn't hide functions, as in
	// fun tag(tag: Any?) = tag(Any::class, tag).
	_, t, isVar := c.scope.lookup(name)
	refFun := c.refPastVar(name, x)
	isVar = isVar && !refFun
	if !isVar && c.unknownRecvCall(x, fn) {
		return types.InvalidType
	}
	if c.dynamicRecvCall(x, fn) {
		return dynamicType
	}
	if _, depth := c.scope.find(name); isVar && c.invokable(t) && c.innerMemberTakes(name, x, depth) && c.recvCall(x, fn) {
		// A member of an implicit receiver nearer than the variable
		// comes first, as each level of scope in Kotlin: foo() in
		// with(A()) { } is A's foo, not an outer foo: A.() -> Int.
		return c.call(x, want, sink)
	}
	if isVar && c.invokable(t) {
		fits := c.localInvokeFits(t, x)
		if !fits && len(c.recvs) > 0 && c.recvCall(x, fn) {
			// One that can't take the arguments gives way to an
			// implicit receiver's function, as in Kotlin, where each
			// level of scope is tried in turn: map(crossinline
			// transform) = transform { value -> ... } calls Flow's
			// transform.
			return c.call(x, want, sink)
		}
		if fits || c.ownCls() == nil || !c.anyMayTake(c.accessible(c.cls, c.javaMethods(c.cls, name)), x) {
			return c.invoke(x, want, sink)
		}
		// Or to a method of this class: a constructor parameter
		// log, with an invoke operator, and fun log() in an init block.
	}
	if fs, depth := c.scope.findFunsFor(name, func(fs []*types.FunSym) bool { return c.anyMayTake(fs, x) }); len(fs) > 0 && (c.anyMayTake(fs, x) || !c.invokableProp(name) && !c.anyMayTake(c.topFuns(name), x)) && !c.localGivesWay(fs, name, x) && !(x.FromRef && c.refPastLocals(fs, name)) {
		// Local functions that can't take the arguments give way to
		// top-level ones that can, as each level in Kotlin.
		plain := slices.DeleteFunc(slices.Clone(fs), func(f *types.FunSym) bool { return f.Ext })
		switch {
		case len(plain) < len(fs) && len(plain) > 0 && c.anyMayTake(plain, x):
			// One without a receiver that takes the call comes before
			// the extensions: context(a: A) fun f() before fun A.f().
			fs = plain
		case len(plain) < len(fs):
			// A local extension function called on an implicit
			// receiver: add(1) in buildString { } is this.add(1).
			if len(c.recvs) > 0 && c.recvCall(x, fn) {
				return c.call(x, want, sink)
			}
			if c.ownCls() != nil && c.thisExtension(name, x) {
				retarget(x, classThis(fn.P), name, fn.P)
				return c.call(x, want, sink)
			}
			if len(plain) == 0 && c.invokableProp(name) {
				return c.invoke(x, want, sink) // none has its receiver
			}
		}
		return c.callLocal(x, fs, depth, want, sink)
	}
	if len(c.recvs) > 0 && c.recvCall(x, fn) {
		// A function of an implicit receiver.
		if t, ok := c.onReceiver(x, fn, want, sink); ok {
			return t
		}
	}
	if c.cls != nil {
		if t, ok := c.callInClass(x, fn, name, want, sink); ok {
			return t
		}
	}
	if c.cls == nil && c.staticCls != nil {
		if t, ok := c.callInStaticScope(x, fn, name, want, sink); ok {
			return t
		}
	}
	if mi, ok := c.callableImport(name); ok && !(!c.memberImportTakes(name, x) && c.ctorTakes(name, x)) {
		// An imported static method or method of an object: f() is C.f().
		// Not where only the constructor of a class imported with
		// it takes the arguments: import a.S.A of class A and fun A(c).
		if t, ok := c.explicitImportsCall(x, fn, mi, want, sink); ok {
			return t
		}
		m := c.importedRef(mi, fn.P)
		x.Fun = m
		if m.X.(*syntax.Ident).Object != nil {
			return c.call(x, want, sink)
		}
		return c.staticCall(x, m, mi.owner, want, sink)
	}
	if fs := c.importShadowed(name, x); len(fs) > 0 {
		return c.resolve(x, methodCallees(fs, nil), want, sink)
	}
	if fs := c.visible(c.topFunsFor(name, x), x); len(fs) > 0 {
		if v := c.topVar(name); v != nil && !c.uninvokable(v, name) && !slices.ContainsFunc(fs, c.contextsFound) {
			// Functions whose context arguments aren't found here give
			// way to a property of their name, invoked, as in K2: foo()
			// outside a context(a: A) fun foo() is val foo: () -> R's.
			return c.invoke(x, want, sink)
		}
		if t, ok := c.elaCtorOrFuns(x, c.callClass(name, x), fs, fn.P, want, sink); ok {
			return t
		}
		if cls := c.callClass(name, x); c.ctorBeatsFuns(cls, fs, x) {
			return c.construct(x, cls, fn.P, want, sink)
		} else if c.starCtorTiesFuns(name, cls, fs, x) {
			c.errorf(fn.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is a constructor and a function of the star imports", name)
		}
		// The program's functions that don't fit the call give way to
		// the class path's, as in Kotlin, where each level of scope is
		// tried in turn: okio's minOf(Long, Int) to the standard
		// library's minOf(Long, Long).
		if !c.libraryCallable(name) {
			// Or to a library class of the same name, imported with
			// them: Items() next to a program's Items(range).
			if cls := c.callClass(name, x); cls != nil && cls.External && constructible(cls) && c.ctorsFit(cls, fs, x) {
				return c.construct(x, cls, fn.P, want, sink)
			}
			return c.resolve(x, methodCallees(fs, nil), want, sink)
		}
		fit := c.anyMayTake(fs, x)
		if fit && hasLambda(x.Args) {
			return c.resolve(x, methodCallees(fs, nil), want, sink)
		}
		if fit {
			// Resolving checks the arguments; lambdas are checked once.
			n := len(c.errs)
			if t := c.resolve(x, methodCallees(fs, nil), want, sink); len(c.errs) == n {
				return t
			}
			c.errs = c.errs[:n]
			// Errors the arguments have of their own, as T::class
			// of a T that isn't reified, don't make the program's
			// functions unfit, as in K2: mapOf(T::class, K::class)
			// of a file's mapOf(a: A, b: B) is its own.
			if ts, bad := c.argErrors(x); bad && c.takeTypes(fs, x, ts) {
				return c.resolve(x, methodCallees(fs, nil), want, sink)
			}
		}
		// Nor do they give way to a class of the program none of whose
		// constructors, visible or not, the arguments map to, where
		// theirs map: K2 ranks such a candidate's mapping error below
		// their mismatch, at the same level of scope. A("1") of fun
		// A(y: Int) and class A private constructor(x: Boolean, y: Int)
		// is fun A's ARGUMENT_TYPE_MISMATCH.
		maps := func(f *types.FunSym) bool { _, ok := mapArgs(f, x); return ok }
		if cls := c.callClass(name, x); cls != nil && !cls.External && constructible(cls) && !cls.Interface && !cls.Object &&
			slices.ContainsFunc(fs, maps) && !slices.ContainsFunc(userCtors(cls), maps) {
			return c.resolve(x, methodCallees(fs, nil), want, sink)
		}
	}
	if v := c.topVar(name); v != nil && !refFun && !(c.libraryVar(v) && len(c.kotlinFuns(name, false)) > 0) && !c.importedCtorFirst(name, x) && !c.uninvokable(v, name) {
		// A property of function type, invoked; a library's function
		// of the same name comes first: EmptySerializersModule().
		return c.invoke(x, want, sink)
	}
	if c.valueImport(name) && !refFun {
		// An imported property or enum entry, invoked: import A.ONE,
		// then ONE(42) is A.ONE.invoke(42).
		return c.invoke(x, want, sink)
	}
	if name == "String" && len(x.Args) == 0 || len(x.Args) == 0 && c.aliasOfString(name) {
		x.Builtin = types.NewString // String(): a new empty string
		return types.StringType
	}
	if f := arrayFuns[name]; f != nil && !c.primitiveCtorFirst(name, []*types.FunSym{f}, x) && !c.minimalStdlibChar(name) && (name != "String" && name != "Char" || len(c.kotlinFuns(name, false)) == 0 ||
		c.mayTake(f, x) && c.takeTypes([]*types.FunSym{f}, x, c.argTypes(x))) {
		// String(chars); the standard library has String(bytes),
		// String(bytes, charset) and others. mayTake can't see the
		// type of an argument that is a call, as in
		// String(s.toByteArray()), so the arguments are checked first.
		return c.arrayCall(x, f, want, sink)
	}
	if b, ok := assertions[name]; ok && len(c.funImports[name]) == 0 && c.assertionBuiltin(name) {
		return c.assertCall(x, b, name, want)
	}
	if name == "kc$coerce" && c.state.plugin {
		return c.coerceCall(x)
	}
	callee := c.callClassifier(name, x)
	alias, cls := callee.alias, callee.cls
	if alias != nil {
		cls = c.aliasClass(alias)
	}
	if k := c.packageClassifierPastBounds(name, x); k != (classifier{}) {
		alias, cls = k.alias, k.cls
		if alias != nil {
			cls = c.aliasClass(alias)
		}
	}
	if alt := c.packageClassTaking(name, cls, x); alt != nil {
		cls = alt
	}
	if alias == nil && c.ctorUnusable(cls, x) {
		if k := c.ctorClassPast(name, x); k != (classifier{}) {
			alias, cls = k.alias, k.cls
			if alias != nil {
				cls = c.aliasClass(alias)
			}
		}
	}
	if name == "Array" && cls != nil && cls != types.ArrayClass && !cls.External && !c.ctorsTake(cls, x) {
		cls = types.ArrayClass // kotlin.Array(n) { }, past a class Array of the program's
	}
	var fs []*types.FunSym
	if cls == nil || !constructible(cls) {
		// A function may have a class's name: kotlin.random.Random(seed).
		fs = c.kotlinFuns(name, false)
	} else if gs := c.kotlinFuns(name, false); len(gs) > 0 && cls.External {
		// Or one of the class's: kotlinx.coroutines'
		// CancellationException(message, cause) for the typealias of
		// a class without that constructor.
		if !c.ctorsFit(cls, gs, x) {
			fs = gs
		}
	} else if len(gs) > 0 && !c.ctorsTake(cls, x) && c.anyMayTake(gs, x) {
		// Or a function of the default imports, past a class of the
		// program none of whose constructors takes the call, as K2
		// goes on to the next level of scope: the standard
		// library's with("") { } inside a class with.
		fs = gs
	}
	if len(fs) > 0 && c.primitiveCtorFirst(name, fs, x) {
		fs = nil
	}
	if (cls != nil || alias != nil) && len(fs) == 0 && c.ambiguousCtor(name) {
		// import a.A.B, import a.D.B: B() is unresolved, as K2's.
		c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", name)
		c.args(x, nil)
		return types.InvalidType
	}
	if alias != nil && alias.ErrorArgs && len(fs) == 0 {
		// Bad() of typealias Bad = Foo<Unresolved>: K2 calls Foo's
		// constructor of the error type, reported at the typealias.
		// A local one's class takes none of its type arguments.
		if alias.Local && cls != nil {
			for _, tp := range cls.TypeParams {
				c.cannotInfer(fn.P, tp.Name)
			}
		}
		c.args(x, nil)
		return types.InvalidType
	}
	if a := alias; a != nil && cls != nil && !cls.Object && len(fs) == 0 {
		c.recordAlias(x, a)
		return c.aliasConstruct(x, a, cls, fn.P, want, sink)
	}
	if cls != nil && cls.Object && len(fs) == 0 && !c.hiddenObject(cls) && !hiddenAlias(alias) && c.hasFun(types.ClassType(cls), "invoke", x) {
		// An object with an invoke operator: Colors() is
		// Colors.invoke().
		c.recordInvokeAlias(x, alias)
		x.Fun = objectIdent(cls, fn.P)
		return c.invokeValue(x, types.ClassType(cls), want, sink)
	}
	if cls != nil && len(fs) == 0 {
		if alias == nil && c.libraryAliasOf(name, cls) {
			if c.libAliasCtors == nil {
				c.libAliasCtors = map[*syntax.Call]bool{}
			}
			c.libAliasCtors[x] = true
		}
		return c.construct(x, cls, fn.P, want, sink)
	}
	if a := c.findClassifier(name).alias; a != nil && cls == nil && len(fs) == 0 && len(a.TypeParams) == 0 {
		// ktor's actual typealias SynchronizedObject = Any.
		c.resolveAlias(a)
		if a.Type == types.AnyType {
			name = "Any"
		}
	}
	if name == "Any" && len(fs) == 0 {
		// Any(): a java.lang.Object, typed Any.
		if object := c.u.ext.class("java/lang/Object"); object != nil {
			if c.construct(x, object, fn.P, want, sink).K == types.Invalid {
				return types.InvalidType
			}
			return types.AnyType
		}
	}
	if len(fs) > 0 {
		t := c.resolve(x, methodCallees(fs, nil), want, sink)
		if x.Sym != nil {
			x.Builtin = x.Sym.Builtin
		}
		return t
	}
	if b, ok := builtins[name]; ok && !c.u.ext.kotlin {
		c.noSpread(x)
		x.Sym, x.Builtin = b, b.Builtin
		if len(x.TypeArgs) > 0 {
			c.errorf(x.TypeArgs[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "no type arguments expected for '%s'", name)
		}
		if len(x.Args) > 1 || b.Builtin == types.Print && len(x.Args) != 1 {
			c.errorf(x.P, "NONE_APPLICABLE", "wrong number of arguments for %s", name)
		}
		for _, a := range x.Args {
			if c.value(a, noWant).K == types.Unit {
				c.errorf(a.Pos(), "", "printing Unit is not supported")
			}
		}
		return types.UnitType
	}
	return c.unresolvedCall(x, fn, name, isVar, want, sink)
}

// callInClass resolves f() in a class's code, if it can: to a method of
// this class, also inherited, an extension of this, a static method of a
// class the code is in, or a function of an object in scope.
func (c *Checker) callInClass(x *syntax.Call, fn *syntax.Ident, name string, want types.Type, sink *system) (types.Type, bool) {
	// A method of this class, also inherited: f() is this.f(),
	// unless none takes the arguments and an object in scope's,
	// an imported member of an object, a top-level function of
	// the package or one of the class path's, or an extension of
	// this does.
	// None of a composable lambda's object (see ownCls).
	own := c.ownCls() != nil
	refFun := c.refPastVar(name, x)
	var ms []*types.FunSym
	if own {
		ms = c.lowPriorityGivesWay(c.accessible(c.cls, c.javaMethods(c.cls, name)), name, c.cls.This(), x)
	}
	if !slices.ContainsFunc(ms, func(f *types.FunSym) bool { return !f.Hidden }) {
		// Hidden ones, @Deprecated(level = HIDDEN), give way to
		// the functions of the scopes outside.
		ms = nil
	}
	if len(ms) > 0 && (c.anyMayTake(ms, x) ||
		c.objectTaking(name, x) == nil && !c.memberImportTakes(name, x) && !c.anyMayTake(c.topFuns(name), x) && !c.anyMayTake(c.kotlinFuns(name, false), x) &&
			!c.thisExtension(name, x) && !c.propInvokeFits(name, x) && !c.ctorTakes(name, x)) &&
		// Members that don't take the arguments' types give way to
		// a property of the name whose value does: sut(state) next
		// to fun sut(a: A), for a state whose type is inferred. Its
		// type is inferred only then, as K2 infers it only if no
		// member is applicable: in declaration order otherwise.
		!(c.userProp(c.cls, name) != nil && !c.takeTypes(ms, x, c.argTypes(x)) && c.propInvokeFits(name, x)) {
		if c.thisExtension(name, x) && !c.takeTypes(ms, x, c.argTypes(x)) {
			// Members that don't take the arguments' types give way
			// to the extensions of this, as with this.f():
			// JobSupport's invokeOnCompletion(handler = node) is the
			// internal Job.invokeOnCompletion(handler: JobNode).
			retarget(x, classThis(fn.P), name, fn.P)
			return c.call(x, want, sink), true
		}
		if t, ok := c.outerLevelCall(x, fn, name, ms, want, sink); ok {
			return t, true
		}
		// Members that don't take the arguments' types give way to
		// top-level functions that do, the next level of scope:
		// take(s.ext) for an A, next to a member take(arg: B) and a
		// top-level take(arg: Any). The arguments are checked ahead
		// only where there are such functions.
		if fs := c.visible(c.topFunsFor(name, x), x); len(fs) > 0 && c.anyMayTake(fs, x) {
			if ts := c.argTypes(x); !c.takeTypes(ms, x, ts) && c.takeTypes(fs, x, ts) {
				return c.resolve(x, methodCallees(fs, nil), want, sink), true
			}
			// So do members whose results don't fit the expected
			// type of a callable reference that makes the call, as
			// K2 resolves the reference by it: expectString(::foo)
			// in a class with a fun foo(), for a top-level fun
			// foo(): String.
			if c.refResultMisses(ms, c.cls.This(), x) && !c.refResultMisses(fs, types.InvalidType, x) {
				return c.resolve(x, methodCallees(fs, nil), want, sink), true
			}
		}
		c.captureThis()
		return c.resolve(x, c.memberCallees(ms, c.cls.This()), want, sink), true
	}
	if p := c.userProp(c.cls, name); own && p != nil && !refFun && !(inferring(p) && (c.namesCallee(name) || c.thisExtension(name, x))) {
		// One being inferred gives way to a function of its name:
		// val navOptions = navOptions { }.
		ensureVar(p)
		if c.invokable(p.Type) && !(p.Cyclic && c.anyMayTake(c.visible(c.topFunsFor(name, x), x), x)) {
			// One a cycle left an error type for gives way to a
			// top-level function of its name, as in K2: val bar =
			// test() next to val test = bar().
			return c.invoke(x, want, sink), true
		}
	} else if own && p != nil && !refFun {
		c.inferSyntheticGetter(c.cls, name)
	}
	if own && c.thisExtension(name, x) {
		// An extension function called on this: apply { } is
		// this.apply { }. As in kotlinc, it comes before the
		// functions of the objects in scope.
		retarget(x, classThis(fn.P), name, fn.P)
		if t, ok := c.onReceiver(x, fn, want, sink); ok {
			return t, true
		}
	}
	if cls := c.staticInScope(name); cls != nil {
		// A static method of a class the code is in: valueOf in an
		// enum.
		id := &syntax.Ident{Name: cls.DisplayName(), Implicit: true}
		id.P = fn.P
		m := &syntax.Member{X: id, Name: name}
		m.P = fn.P
		x.Fun = m
		return c.staticCall(x, m, cls, want, sink), true
	}
	if cls := c.companionExtInScope(name, true); cls != nil {
		// A companion extension of a class the code is in, which
		// comes before its companion object's members.
		return c.staticInvoke1(x, cls, name, fn.P, want, sink), true
	}
	if obj := c.objectMethods(name, x); obj != nil && (c.objectTaking(name, x) != nil || !c.importTakes(name, x)) {
		if cls := c.findClass(name); cls != nil && cls.Outer == obj && c.ctorsTake(cls, x) {
			// Or a class nested in it, whose constructors come
			// first, as the classes in scope do before the
			// functions of an implicit receiver in Kotlin: Bar("4")
			// in Owner, for a companion's class Bar(String?) and
			// fun Bar(String).
			return c.construct(x, cls, fn.P, want, sink), true
		}
		// A method of an object in scope: f() is Companion.f().
		retarget(x, implicitObject(obj, fn.P), name, fn.P)
		return c.call(x, want, sink), true
	}
	if obj := c.objectExtension(name, x); obj != nil {
		// An extension of an object in scope, the companion of a
		// superclass too: foo() is A.Companion.foo(), for a
		// fun A.Companion.foo().
		retarget(x, implicitObject(obj, fn.P), name, fn.P)
		return c.call(x, want, sink), true
	}
	if obj := c.objectInner(name); obj != nil && !c.thisMethods(name) {
		// An inner class's constructor of an object in scope:
		// Inner() is Companion.Inner().
		retarget(x, implicitObject(obj, fn.P), name, fn.P)
		return c.call(x, want, sink), true
	}
	if own && c.thisMethods(name) {
		// A method of this's smart-cast type: f() is this.f().
		retarget(x, classThis(fn.P), name, fn.P)
		return c.call(x, want, sink), true
	}
	return types.InvalidType, false
}

// callInStaticScope resolves f() where the class has no instance, in a
// companion block member's body or a this(...) call's arguments, if it
// can: to a static method or a companion's function or extension.
func (c *Checker) callInStaticScope(x *syntax.Call, fn *syntax.Ident, name string, want types.Type, sink *system) (types.Type, bool) {
	if cls := c.staticInScope(name); cls != nil {
		// A static method of the class, in a companion block
		// member's body or a this(...) call's arguments.
		return c.staticInvoke1(x, cls, name, fn.P, want, sink), true
	}
	if cls := c.companionExtInScope(name, true); cls != nil {
		return c.staticInvoke1(x, cls, name, fn.P, want, sink), true
	}
	// A companion's method in a this(...) call's arguments.
	if obj := c.objectMethods(name, x); obj != nil {
		retarget(x, implicitObject(obj, fn.P), name, fn.P)
		return c.call(x, want, sink), true
	}
	// Or an extension of it, the implicit receiver there: run { }
	// of an enum entry's arguments is Companion.run { }.
	if obj := c.objectExtension(name, x); obj != nil {
		retarget(x, implicitObject(obj, fn.P), name, fn.P)
		return c.call(x, want, sink), true
	}
	return types.InvalidType, false
}

// unresolvedCall checks f() that no function or constructor in scope
// takes: a variable invoked, a builtin, or else an error that says why.
func (c *Checker) unresolvedCall(x *syntax.Call, fn *syntax.Ident, name string, isVar bool, want types.Type, sink *system) types.Type {
	if isVar || c.ownCls() != nil && c.userProp(c.cls, name) != nil {
		return c.invoke(x, want, sink) // reports that it can't be invoked
	}
	if (c.cls != nil || c.staticCls != nil) && c.objectHasProp(name) {
		// A property of an object in scope, invoked: an enclosing
		// class's companion's val f: () -> T, as f().
		return c.invoke(x, want, sink)
	}
	if c.ownCls() != nil {
		// A @Deprecated(level = HIDDEN) one isn't a candidate at
		// all: memberFun() is unresolved, as in K2.
		if hidden := slices.DeleteFunc(slices.Clone(c.javaMethods(c.cls, name)), func(f *types.FunSym) bool { return f.Hidden }); len(hidden) > 0 {
			// Only methods of this that the code can't see: a
			// superclass's private ones.
			c.invisibleFun(fn.P, hidden[0])
			c.args(x, nil)
			return types.InvalidType
		}
	}
	if rt, ok := c.nullableImplicit(name, x); ok {
		c.errorf(fn.P, "UNSAFE_CALL", "only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type %s", rt)
		c.args(x, nil)
		return c.unsafeCallResult(x, rt, name)
	}
	if t, ok := c.nullableImplicitInvoke(fn.P, name, x); ok {
		c.errorf(fn.P, "UNSAFE_IMPLICIT_INVOKE_CALL", "reference has a nullable type '%s', use explicit '?.invoke()' to make a function-like call instead", t)
		c.args(x, nil)
		return types.InvalidType
	}
	if t, ok := c.inaccessibleOuterCall(fn.P, name, nil); ok {
		c.args(x, nil)
		return t
	}
	if c.headerInstance(name, true) {
		c.errorf(fn.P, "INSTANCE_ACCESS_BEFORE_SUPER_CALL", "cannot access '<this>' before the instance has been initialized")
		c.args(x, nil)
		return types.InvalidType
	}
	if p := c.primitiveCtor(name); p != "" {
		// kotlinc's primitive types have a private constructor without
		// parameters: Int() can't access it, and Int(42) passes it too
		// many arguments.
		if len(x.Args) == 0 {
			c.errorf(fn.P, "INVISIBLE_REFERENCE", "cannot access 'constructor(): %s': it is private in 'kotlin/%s'", p, p)
		} else {
			c.errorf(x.Args[0].Pos(), "TOO_MANY_ARGUMENTS", "too many arguments for 'constructor(): %s'", p)
		}
		c.args(x, nil)
		return types.InvalidType
	}
	if c.lookupTypeParam(name) != nil {
		c.errorf(fn.P, "TYPE_PARAMETER_IS_NOT_AN_EXPRESSION", "type parameter '%s' cannot be used as an expression", name)
	} else if !c.unseenTop(fn.P, name, true) {
		if c.namedRecvCall(x, fn) {
			return c.call(x, want, sink)
		}
		if own := c.ownCls(); own != nil && c.hasExtProp(name, own.This()) {
			// An extension property of this, invoked: foo(1) in a
			// class's code is this.foo(1), for a val Bar.foo whose
			// value has an invoke operator.
			retarget(x, classThis(fn.P), name, fn.P)
			return c.call(x, want, sink)
		}
		if c.wrongMemberExt(fn.P, name, true) || c.staticScope() && c.companionWrongRecv(fn.P, name, true) {
			c.args(x, nil)
			return types.InvalidType
		}
		if c.wrongReceiver(fn.P, name, true) {
			c.pclaWrongReceiver(x, nil, fn.P, name)
			c.args(x, nil)
			return c.wrongRecvRet
		}
		if h := c.hiddenThisMethod(name); h != nil {
			c.hiddenMethodError(fn.P, h)
		} else {
			c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", name)
			c.indepArgs = true
			c.unresolvedTypeArgs(x.TypeArgs)
		}
	}
	c.args(x, nil)
	return types.InvalidType
}

// hiddenThisMethod returns a method named name that the class of this,
// or the class the code is in, inherits from a Java source class and
// can't use (hiddenMethod): sam() in a Kotlin subclass of a Java class
// with a private sam is INVISIBLE_REFERENCE in K2, not unresolved.
func (c *Checker) hiddenThisMethod(name string) *types.FunSym {
	if c.file.SuppressInvisible {
		return nil
	}
	var cls *types.ClassSym
	if c.this != nil {
		cls = c.classOf(c.this.Type)
	} else {
		cls = c.ownCls()
	}
	if cls == nil {
		return nil
	}
	if h := hiddenMethod(cls, name, false); h != nil {
		return h
	}
	return hiddenMethod(cls, name, true)
}

// callMember resolves a call of a qualified name, a.f().
func (c *Checker) callMember(x *syntax.Call, fn *syntax.Member, want types.Type, sink *system) types.Type {
	if id, ok := fn.X.(*syntax.Ident); ok && fn.Static != nil && id.Object == nil {
		// A static call checked before, as argTypes checks arguments:
		// f() of import p.J.f is J.f(), and J may not be in scope.
		return c.staticCall(x, fn, fn.Static, want, sink)
	}
	if fn.Safe && c.qualifierValue(fn.X) {
		c.noteQualifierSafe(fn)
		c.args(x, nil)
		return types.InvalidType
	}
	pkg := c.packageRef(fn.X)
	if pkg != nil {
		// A top-level function by its qualified name: a.b.f(). A class
		// of the name whose constructors may take the call, and none of
		// the functions, is constructed: the serialization plugin's
		// io.ktor.util.date.GMTDate(seen0, ...) next to ktor's
		// functions GMTDate(timestamp) and GMTDate(seconds, ...).
		// A typealias the code can't see constructs nothing next to
		// them: a.A("") of private typealias A = B and fun A(x: Any).
		if fs := nonExt(pkg.Funs[fn.Name]); len(fs) > 0 && (c.hiddenQualifiedAlias(fn) || !c.ctorsTakeOnly(c.classRef(fn), fs, x)) {
			return c.resolve(x, methodCallees(fs, nil), want, sink)
		}
	} else if fs := c.libraryPackageFuns(fn); len(fs) > 0 && !c.ctorsTakeOnly(c.classRef(fn), fs, x) {
		t := c.resolve(x, methodCallees(fs, nil), want, sink) // kotlin.runCatching { }
		if x.Sym != nil {
			// kotlin.collections.mutableListOf(), a constructor, as
			// mutableListOf() is.
			x.Builtin = x.Sym.Builtin
		}
		return t
	} else if c.kotlinIntrinsic(fn) {
		// kotlin.arrayOf(x), which arrayCall checks by its simple name.
		id := &syntax.Ident{Name: fn.Name}
		id.P = fn.P
		x.Fun = id
		return c.call(x, want, sink)
	}
	if a := c.qualifiedAlias(fn); a != nil && len(x.Args) == 0 && c.stringAlias(a) {
		id := &syntax.Ident{Name: "String"} // Class.S(), S a typealias of String
		id.P = fn.P
		x.Fun, x.Builtin = id, types.NewString
		if c.aliasCtors == nil {
			c.aliasCtors = map[*syntax.Call]*types.AliasSym{}
		}
		c.aliasCtors[x] = a // for its deprecation
		return types.StringType
	}
	if t, ok := c.javaNestedOrStatic(x, fn, want, sink); ok {
		return t
	}
	if cls := c.classRef(fn); cls != nil && !c.companionFunBeatsInner(cls, fn) {
		if name := c.qualifiedName(fn); name != "" {
			if a := c.lookupAlias(name); a != nil {
				c.recordAlias(x, a)
				return c.aliasConstruct(x, a, cls, fn.P, want, sink) // a.b.Alias(1)
			}
		}
		if name := c.qualifiedName(fn); name != "" && c.libraryAliasPath(name, cls) {
			if c.libAliasCtors == nil {
				c.libAliasCtors = map[*syntax.Call]bool{}
			}
			c.libAliasCtors[x] = true // kotlin.collections.HashSet(c)
		}
		return c.construct(x, cls, fn.P, want, sink) // java.util.Random(1)
	}
	if pkg != nil {
		if v := pkg.Vars[fn.Name]; v != nil && len(x.TypeArgs) == 0 {
			// my.xx() of a property of package my: its value's invoke,
			// as xx() is.
			if t := c.value(fn, noWant); t.K != types.Invalid {
				return c.invokeValue(x, t, want, sink)
			}
			c.args(x, nil)
			return types.InvalidType
		}
		c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
		c.unresolvedArgs(x)
		return types.InvalidType
	}
	if k := c.builtinQualifier(fn.X); k != nil && len(c.companionExtsOf(k, fn.Name)) > 0 {
		return c.staticCall(x, fn, k, want, sink) // String.f(), of companion fun String.f()
	}
	if cls := c.classRef(fn.X); cls != nil && (objectOf(cls) == nil || len(javaStatics(cls, fn.Name)) > 0 && c.blockStaticSeen(cls, fn.Name) || len(c.companionExtsOf(cls, fn.Name)) > 0 || len(c.companionVarsOf(cls, fn.Name)) > 0) {
		return c.staticCall(x, fn, cls, want, sink)
	}
	c.rootObject(fn.X)
	if s, ok := fn.X.(*syntax.Super); ok {
		c.superSafeCall(fn)
		return c.superCall(x, fn, s, want, sink)
	}
	if _, ok := c.extFuncVar(fn.Name, fn.X); ok && fn.Safe && !c.memberExtFirst(fn, x) {
		// x?.f() calls a function value with a receiver if x isn't
		// null: x?.let { r -> f(r) }, which evaluates the arguments
		// only then. ktor's reinterpret?.block(subject).
		r := &syntax.Ident{Name: "$receiver"}
		r.P = fn.X.Pos()
		id := &syntax.Ident{Name: fn.Name}
		id.P = fn.P
		inner := &syntax.Call{Fun: id, Args: append([]syntax.Expr{r}, x.Args...)}
		inner.P = x.P
		if x.Names != nil {
			inner.Names = append([]string{""}, x.Names...)
		}
		lam := &syntax.Lambda{Arrow: true, Params: []*syntax.LambdaParam{{P: r.P, Name: r.Name}},
			Body: &syntax.Block{P: x.P, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: inner}}}}
		lam.P = x.P
		let := &syntax.Member{X: fn.X, Name: "let", Safe: true}
		let.P = fn.P
		x.Fun, x.Args, x.Names = let, []syntax.Expr{lam}, nil
		return c.call(x, want, sink)
	}
	ft, ok := c.extFuncVar(fn.Name, fn.X)
	if p := c.orderDependent; p != nil && p.Owner != nil {
		c.warnf(fn.P, "IMPLICIT_PROPERTY_TYPE_MAKES_BEHAVIOR_ORDER_DEPENDANT",
			"the resolution result depends on the declaration order. This can lead to false-positive errors in the IDE. Specify the type of '%s' defined in '%s' explicitly", p.Name, p.Owner.DisplayName())
	}
	if _, lt, found := c.scope.lookup(fn.Name); !ok && found && lt.K == types.Invalid && !c.memberExtFirst(fn, x) {
		// x.f() of a local whose type is an error, as a function type
		// with an unresolved receiver, reported where it is written:
		// K2 invokes it with x, without more errors.
		c.value(fn.X, noWant)
		c.args(x, nil)
		return types.InvalidType
	}
	if (ok || c.extRefLocal(fn.Name)) && !fn.Safe && !c.memberExtFirst(fn, x) {
		// x.f() calls a function value with a receiver: f(x).
		if rt := ft.Flex().NonNull(); ok && rt.Contexts() > 0 && len(x.Args)+1 == rt.A.Len()-1 {
			// With an argument for each context parameter, x among
			// them, which K2 doesn't support: "".f(1, true) for an
			// f: context(String, Int) Boolean.() -> Unit.
			c.errorf(fn.P, "UNSUPPORTED_CONTEXTUAL_DECLARATION_CALL", "unsupported contextual declaration call: '%s' takes its context arguments implicitly", fn.Name)
		}
		id := &syntax.Ident{Name: fn.Name}
		id.P = fn.P
		x.Fun, x.Args = id, append([]syntax.Expr{fn.X}, x.Args...)
		if x.Names != nil {
			x.Names = append([]string{""}, x.Names...)
		}
		if rt := ft.Flex().NonNull(); ok && rt.Contexts() == 0 && c.wrongFunRecv(x, rt, fn.P) {
			return types.InvalidType
		}
		return c.invoke(x, want, sink)
	}
	rw := noWant
	if intLiteralOps[fn.Name] && want.Flex().NonNull() == types.LongType && literalArith(fn.X) && !slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { return !literalArith(a) }) {
		// As 1 + 2, 1 shl 31, 1.plus(2) and (2 + 2 * 3).inv() where
		// a Long is expected are a Long's. Not 1.inc().
		rw = types.LongType
	}
	nerr := len(c.errs)
	rt, nullExts, ok := c.callReceiver(fn, x, rw)
	if !ok && rt.K == types.Invalid && x.Infix && fn.X == c.noArgsCall {
		c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
		c.unresolvedArgs(x)
		return types.InvalidType
	}
	if !ok && !x.Infix && (x.Operator && resolvedUnsafeOp[fn.Name] || !x.Operator && fn.Name != "get" && fn.Name != "set") && len(c.errs) == nerr+1 && c.errs[nerr].Name == "UNSAFE_CALL" && types.MayBeNull(rt) && rt.K != types.Null && c.hasNamedFun(rt.NonNull(), fn.Name) {
		// As K2, the call resolves on the non-null receiver, whose
		// errors it reports too: a.f() for an A? a of f(x: Boolean)
		// is UNSAFE_CALL and NO_VALUE_FOR_PARAMETER.
		unsafeOperatorName(x, fn.Name, c.errs[nerr:])
		fn.X = checked(fn.X, rt.NonNull())
		return c.call1(x, want, sink)
	}
	if !ok {
		named := nerr
		if x.Infix && len(c.errs) == nerr+1 && c.errs[nerr].Name == "UNSAFE_CALL" && types.MayBeNull(rt) && c.nonInfixMember(rt.NonNull(), fn.Name, len(x.Args)) {
			// As K2, which resolves y plus 1 of an Int? y on Int, the
			// function isn't infix either; the call is unsafe, an unsafe
			// infix call of an operator it resolves on the non-null type.
			c.errorf(fn.P, "INFIX_MODIFIER_REQUIRED", "'infix' modifier is required on '%s'", fn.Name)
			if !resolvedUnsafeOp[fn.Name] {
				named = len(c.errs) // a plain UNSAFE_CALL
			}
		}
		unsafeOperatorName(x, fn.Name, c.errs[named:])
		if rt.K == types.Invalid {
			// Whatever the receiver's own errors, as an ambiguity's
			// (callReceiver leaves the call to errorRecvExt).
			if t, ok := c.errorRecvExt(x, fn, rt, want, sink); ok {
				if fn.Safe && t.K != types.Invalid {
					// As K2, whose safe call is nullable whatever its
					// receiver: a?.foo() ?: x of an unresolved a isn't
					// a useless elvis.
					fn.SafeT = t
					if t.K != types.Unit {
						fn.Nothing = t.K == types.Nothing && !t.N
						fn.SelNonNull = !types.MayBeNull(t)
						t = t.Nullable()
					}
				}
				return t
			}
		}
		if rt.K == types.Invalid && len(c.errs) == nerr {
			c.errorRecvCall(x, fn)
		} else if rt.K == types.Invalid && !anyMemberNames[fn.Name] && uninferredCallRecv(fn.X, c.errs[nerr:]) {
			// As K2, whose receiver of a type it couldn't infer has the
			// variable's bound's members, Any?'s: foo().fooA() of fun
			// <T> foo(): T, but not foo().toString(). The extensions
			// of a receiver type without type parameters take it, the
			// error type fitting any: foo().plus("") is String?'s.
			var plain []callee
			for _, cl := range c.errorRecvExts(fn.Name, x, rt) {
				if !ownRecv(cl.f) {
					plain = append(plain, cl)
				}
			}
			if len(plain) > 0 {
				return c.resolve(x, plain, want, sink)
			}
			if fn.Name == "plus" && len(x.Args) == 1 && x.Names == nil {
				// The built-in String?.plus(Any?), which kc doesn't
				// read as an extension (see callMember's).
				c.value(x.Args[0], types.AnyType.Nullable())
				return types.StringType
			}
			c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
		}
		// A call on a receiver as written whose type is an error has no
		// candidate, as a collection literal's listOf without the
		// standard library's package, but not one on an implicit
		// receiver, whose call goes on to the next level of scope. An
		// operator's or an infix call's receiver is written: x > ::f or
		// x f ::g of an unresolved x resolves the reference.
		c.indepArgs = rt.K == types.Invalid && (fn.Written || x.CL || x.Operator || x.Infix)
		c.args(x, nil)
		if len(c.errs) == nerr+1 && c.errs[nerr].Name == "UNRESOLVED_REFERENCE_WRONG_RECEIVER" && c.errs[nerr].Pos == fn.P && rt.NonNull().K == types.TypeParam {
			// Of the one candidate a value of a type parameter's
			// type would have been passed to: r[1] of a T? is
			// MatchGroupCollection.get's MatchGroup?.
			c.pclaFixRigid(fn.X, c.wrongRecvRecv)
			return c.wrongRecvRet
		}
		return c.unsafeCallResult(x, rt, fn.Name)
	}
	n := c.safeReceivers(x)
	if r, ok := fn.X.(*syntax.Call); ok && !fn.Safe {
		// The arguments are evaluated once the receiver's call has
		// returned: requireNotNull(x).let { x.f() }.
		n = append(n, c.returnNarrows(r)...)
	}
	if len(n) > 0 || fn.Safe {
		// The arguments are evaluated only if the receiver isn't
		// null: x?.let { f(x) }, whose smart casts don't outlive
		// it: a?.f(y!!).
		c.push()
		c.scope.narrows = n
		defer func() {
			c.pop()
			// The vars its lambdas assign lose their smart casts
			// past it too (see checkLambda1), which may not run.
			var lambdas []any
			for _, a := range x.Args {
				if l, ok := a.(*syntax.Lambda); ok {
					lambdas = append(lambdas, l.Body)
				}
			}
			c.reset(c.watchedVars(lambdas...))
		}()
	}
	if fn.Safe {
		// x?.f() is f's result or null: an expected T? expects f's
		// result F to be a T?, as F? <: T? does in Kotlin, so that a
		// generic f whose result is nullable infers from it:
		// x?.let { res(it) }.
		if want.K == types.Invalid || !types.AcceptsNull(want) || want.HasVars() {
			want = noWant
		}
	}
	if types.MayBeNull(rt) && !rt.P && !fn.Safe && nullExts == nil && fn.Name == "plus" {
		// String?.plus(Any?): "null" for null, as s + x.
		if len(x.Args) != 1 || x.Names != nil {
			c.errorf(x.P, "TOO_MANY_ARGUMENTS", "wrong number of arguments for %s", fn.Name)
			c.args(x, nil)
			return types.InvalidType
		}
		if c.value(x.Args[0], types.AnyType.Nullable()).K == types.Invalid {
			return types.InvalidType
		}
		x.Builtin = types.StrPlus
		fn.T = rt
		return types.StringType
	}
	if types.MayBeNull(rt) && !rt.P && !fn.Safe && nullExts == nil {
		// Any?.toString(): String.valueOf(x), "null" for null.
		if len(x.Args) != 0 && fn.Name == "toString" && (c.knownNull(fn.X) || !slices.ContainsFunc(c.extCallees(fn.Name, rt.NonNull()), func(cl callee) bool { return len(cl.f.Params) > 0 })) {
			// x.toString("") of an x: T?, or one known null, whose
			// type is Nothing?: as K2, none of Any's member and Any?'s
			// extension takes an argument, and the member needs x
			// non-null.
			c.errorf(fn.P, "NONE_APPLICABLE", "none of the candidates for '%s' is applicable: wrong number of arguments", fn.Name)
			nt := rt.String()
			if c.knownNull(fn.X) {
				nt = "Nothing?"
			}
			c.errorf(fn.P, "UNSAFE_CALL", "unsafe call on a receiver of nullable type '%s'", nt)
			c.args(x, nil)
		} else if len(x.Args) != 0 {
			c.errorf(x.P, "UNSAFE_CALL", "wrong number of arguments for %s", fn.Name)
			c.args(x, nil)
		}
		x.Builtin = types.ToString
		fn.T = rt
		return types.StringType
	}
	var t types.Type
	rt = c.callBound(rt, x, fn.Name)
	cls := c.classOf(rt)
	if cls != nil {
		n, alias := c.innerNamed(cls, fn.Name)
		if n != nil && fn.Safe {
			// outer?.Inner() constructs, and evaluates the arguments,
			// only if outer isn't null: outer?.let { r -> r.Inner() }.
			r := &syntax.Ident{Name: "$receiver"}
			r.P = fn.X.Pos()
			m := &syntax.Member{X: r, Name: fn.Name}
			m.P = fn.P
			inner := &syntax.Call{Fun: m, Args: x.Args, Names: x.Names}
			inner.P = x.P
			lam := &syntax.Lambda{Arrow: true, Params: []*syntax.LambdaParam{{P: r.P, Name: r.Name}},
				Body: &syntax.Block{P: x.P, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: inner}}}}
			lam.P = x.P
			let := &syntax.Member{X: checked(fn.X, fn.X.Type()), Name: "let", Safe: true}
			let.P = fn.P
			x.Fun, x.Args, x.Names = let, []syntax.Expr{lam}, nil
			return c.call(x, want, sink)
		} else if n != nil {
			fn.T = rt
			if alias != nil && !c.aliasOuterFits(alias, n, rt) {
				// x.GIntI() for typealias GIntI = Generic<Int>.Inner
				// needs an x that is a Generic<Int>.
				c.errorf(fn.P, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which needs a receiver of type %s", fn.Name, c.aliasOuter(alias, n))
				c.args(x, nil)
				return alias.Type // still the alias's, as in K2
			}
			if alias != nil && hasUnderscore(x.TypeArgs) {
				// outer.Alias<_>(): the class's, which the call infers.
				if !c.aliasUnderscores(x, alias, n, fn.P) {
					c.args(x, nil)
					return types.InvalidType
				}
			} else if alias != nil && len(x.TypeArgs) > 0 {
				// outer.Alias<A>(): the alias's type arguments.
				if want = c.expandAlias(alias, &syntax.TypeRef{P: fn.P, Name: alias.Name, Args: x.TypeArgs}); want.K == types.Invalid {
					c.args(x, nil)
					return want
				}
				if c.wrongAliasOuter(fn.Name, fn.P, innerOuter(want, n), rt) {
					// this.TA<T>() for typealias TA<T> = Outer<T>.Inner
					// needs a this that is an Outer<T>; the call is
					// still of the alias's type, as in K2.
					c.args(x, nil)
					return want
				}
				x.TypeArgs = nil
				if !want.HasVars() {
					sink = nil // complete, as in aliasConstruct
				}
			}
			return c.innerConstruct(x, n, fn.X, rt, fn.P, want, sink) // outer.Inner()
		} else if a := c.lookupAlias(fn.Name); a != nil && a.ErrorArgs && a.Outer != nil && cls.IsSubclassOf(a.Outer) && !fn.Safe && !c.hasFun(rt, fn.Name, x) {
			// outer.TA() of typealias TA = Outer<T>.Inner<Unresolved>:
			// as Bad() above.
			fn.T = rt
			c.args(x, nil)
			return types.InvalidType
		} else if a := recvInnerAlias(cls, fn.Name); a != nil && !c.aliasOfInner(a) && !fn.Safe && !c.hasFun(rt, fn.Name, x) {
			fn.T = rt
			return c.recvAliasConstruct(x, a, rt, fn.P, want, sink) // c.P() of an inner typealias P
		}
	}
	if nullExts == nil && fn.Safe {
		if pt, ok := c.extPropInvokedType(fn, rt.NonNull(), cls, x); ok {
			if types.MayBeNull(pt) && !pt.P {
				c.errorf(fn.P, "UNSAFE_IMPLICIT_INVOKE_CALL", "reference has a nullable type '%s', use explicit '?.invoke()' to make a function-like call instead", pt)
				c.args(x, nil)
				return types.InvalidType
			}
			// x?.f(y), an extension property's value invoked: x?.let
			// { it.f(y) }.
			return c.safeInvoke(x, fn, want, sink)
		}
	}
	if nullExts == nil && !fn.Safe && (c.extPropInvoked(fn, rt, cls, x) || c.extPropMisinvoked(fn, rt, cls, x)) {
		// An extension property of function type, called: x.f(y).
		fn.X = checked(fn.X, rt)
		fn.T = c.member(fn)
		if g := fn.Getter; g != nil && g.Ext {
			// Its receivers, implicit, as a read of it takes them.
			c.dslMember(fn, fn, true, g.Owner, fn.Name, func() bool { return fn.Getter == g })
		}
		return c.invokeValue(x, fn.T, want, sink)
	}
	switch {
	case nullExts != nil:
		t = c.resolve(x, nullExts, want, sink)
	case cls != nil && !cls.External:
		if x.Operator && c.objectOperator(fn.X, cls, fn.Name) {
			c.errorf(x.P, "NOT_FUNCTION_AS_OPERATOR", "object '%s' cannot be used as operator", fn.Name)
			c.args(x, nil)
			return types.InvalidType
		}
		ms := c.javaMethods(cls, fn.Name)
		// As K2, a property invoked isn't an operator: for a
		// convention, val [a] = x's component1, an operator extension
		// wins over it (KT-65760).
		opExt := (x.Operator || c.conventionCall(x)) && slices.ContainsFunc(c.extCalleesFor(fn.Name, rt, x), func(cl callee) bool {
			return cl.f.Operator && c.mayTake(cl.f, x)
		})
		if p := c.userProp(cls, fn.Name); len(ms) == 0 && p != nil && !opExt && !((!c.propVisible(p) || p.InProgress || !c.invokeFits(p, x)) && c.extCallees(fn.Name, rt) != nil) {
			// A property of function type, called: obj.f(x).
			if fn.Safe {
				return c.safeInvoke(x, fn, want, sink)
			}
			ensureVar(p)
			if p.InProgress && !p.Resolved {
				// Whose type is being inferred: as K2, for which it's
				// an error type, no function, C().h() in h's
				// initializer, instead of the recursion.
				p.ReentryReported++
				c.u.reentries.Add(1)
				c.errorf(fn.P, "FUNCTION_EXPECTED", "expression '%s' of type <ERROR> cannot be invoked as a function", fn.Name)
				c.args(x, nil)
				return types.InvalidType
			}
			if c.redeclaredInvisible(p) {
				// K2's candidates are the conflicting properties, none
				// of which it can see: the call is no invoke of either.
				c.errorf(fn.P, "FUNCTION_EXPECTED", "expression '%s' of type '%s' cannot be invoked as a function", fn.Name, rt)
				c.args(x, nil)
				return types.InvalidType
			}
			fn.Prop = p
			if !c.propVisible(p) {
				c.invisibleProp(fn.P, p)
			}
			fn.T = c.memberSubst(rt, p.Owner).Apply(p.Type)
			if c.stableOn(p, rt) {
				// a.f() after a.f != null: the smart cast of a.f, as
				// a read of it has.
				fn.X = checked(fn.X, rt)
				if k, ok := c.narrowKeyOf(fn); ok && k.t.K != types.Invalid && k.t != fn.T {
					fn.Cast = needsCast(fn.T, k.t)
					fn.T = k.t
				}
			}
			return c.invokeValue(x, fn.T, want, sink)
		}
		t = c.javaCall(x, fn, rt, want, sink)
	case cls != nil && len(c.javaMethods(cls, fn.Name)) == 0 && c.extCallees(fn.Name, rt) == nil && c.hasProp(cls, fn.Name):
		// A property of the class path, called: d.onAwait { } in a
		// select, whose value an invoke operator takes.
		if fn.Safe {
			return c.safeInvoke(x, fn, want, sink)
		}
		pt, _ := c.javaProperty(fn, rt)
		fn.T = pt
		return c.invokeValue(x, fn.T, want, sink)
	case cls != nil:
		t = c.javaCall(x, fn, rt, want, sink)
	default:
		t = c.builtinMember(x, fn, rt, want, sink)
	}
	if x.Sym != nil {
		x.Builtin = x.Sym.Builtin
		none := false
		if x.Infix && !x.Sym.Infix || x.Operator && !x.Sym.Operator {
			if none = c.noneApplicable(x, fn, rt); none {
				// As K2, none of several candidates the call may be
				// is applicable: its type is an error, which a
				// lambda's result can't infer a type with.
				t = types.InvalidType
				p := x.P
				if x.Infix {
					p = fn.P
				}
				c.errorf(p, "NONE_APPLICABLE", "none of the candidates for '%s' is applicable", fn.Name)
			}
		}
		if x.Infix && !x.Sym.Infix && !none {
			c.errorf(fn.P, "INFIX_MODIFIER_REQUIRED", "'infix' modifier is required on '%s'", fn.Name)
		}
		if x.Operator && !x.Sym.Operator {
			if !none {
				c.errorf(x.P, "OPERATOR_MODIFIER_REQUIRED", "'operator' modifier is required on '%s'", fn.Name)
			}
		} else if x.Operator && renamedOperator(x.Sym, fn.Name) {
			c.errorf(x.P, "OPERATOR_MODIFIER_REQUIRED", "'operator' modifier is required on '%s': operator '%s' is imported as '%s'", fn.Name, x.Sym.Name, fn.Name)
		}
		if isArrayFactory(x.Builtin) {
			c.reified(x, t, sink)
		}
	}
	if fn.Safe {
		fn.SafeT = t
	}
	if fn.Safe && t.K != types.Unit {
		fn.Nothing = t.K == types.Nothing && !t.N
		fn.SelNonNull = !types.MayBeNull(t)
		t = t.Nullable()
	}
	fn.T = rt
	return t
}

// noneApplicable reports whether infix or operator call x, of x.Sym that
// lacks the modifier, has another candidate that lacks it too and may
// take it: a member or an extension of the name, in any scope. As in K2,
// whose candidates without the modifier are inapplicable, none of them
// is then applicable: a div b for a member div and an extension div, or
// a local extension and a top-level one, neither of them infix.
func (c *Checker) noneApplicable(x *syntax.Call, fn *syntax.Member, rt types.Type) bool {
	if x.Sym.Ext && slices.Contains(x.Sym.Annotations, "Lkotlin/internal/HidesMembers;") {
		// l forEach { } of a List: K2 tries the standard library's
		// extensions that hide members first, and leaves them out
		// inapplicable, so that the member it then resolves lacks the
		// modifier (coroutines/inference/expectedSomeTypesOnIllegalSelector.kt).
		return false
	}
	lacks := func(f *types.FunSym) bool {
		return f != x.Sym && (x.Infix && !f.Infix || x.Operator && !f.Operator) && c.mayTake(f, x)
	}
	if cls := c.classOf(rt); cls != nil && !types.MayBeNull(rt) && slices.ContainsFunc(c.accessible(cls, c.javaMethods(cls, fn.Name)), lacks) {
		return true
	}
	// A member the call is hides the libraries' extensions: K2 reports
	// the modifier xs contains 1 lacks of a list.
	if slices.ContainsFunc(c.extCalleesFor(fn.Name, rt, x), func(cl callee) bool { return lacks(cl.f) && (x.Sym.Ext || cl.f.Decl != nil) }) {
		return true
	}
	// A local extension's: the top-level ones, which it hides.
	_, local := x.Sym.Decl.(*syntax.LocalFun)
	return local && x.Sym.Ext && slices.ContainsFunc(slices.Concat(c.funsOf(c.pkg, fn.Name), c.userFuns[fn.Name]), func(f *types.FunSym) bool {
		return f.Ext && c.recvFits(rt, f.Recv) && lacks(f)
	})
}

// kotlinIntrinsic reports whether fn, kotlin.f in a call, names an array
// function of the kotlin package that the program doesn't declare.
func (c *Checker) kotlinIntrinsic(fn *syntax.Member) bool {
	if arrayFuns[fn.Name] == nil || !c.u.ext.kotlin || c.qualifiedName(fn.X) != "kotlin" || c.findClass("kotlin") != nil {
		return false
	}
	fs, _ := c.scope.findFuns(fn.Name)
	return len(fs) == 0 && len(c.topFuns(fn.Name)) == 0
}

// extPropInvoked reports whether call x of fn, x.f(args) on a receiver of
// type rt and class cls, invokes an extension property's value: the
// receiver has no member or extension function f and no member property
// f, and an extension property f whose value may take the arguments.
func (c *Checker) extPropInvoked(fn *syntax.Member, rt types.Type, cls *types.ClassSym, x *syntax.Call) bool {
	_, ok := c.extPropInvokedType(fn, rt, cls, x)
	return ok
}

// extPropInvokedType is extPropInvoked, which also returns the type of the
// property's value.
func (c *Checker) extPropInvokedType(fn *syntax.Member, rt types.Type, cls *types.ClassSym, x *syntax.Call) (types.Type, bool) {
	if cls != nil && c.hasProp(cls, fn.Name) || c.hasFun(rt, fn.Name, x) {
		return types.InvalidType, false
	}
	probe := &syntax.Member{X: checked(fn.X, rt), Name: fn.Name}
	probe.P = fn.P
	n := len(c.errs)
	pt, ok := c.extProp(probe, rt)
	c.errs = c.errs[:n]
	if ok && types.MayBeNull(pt) && !pt.P && c.extCallees(fn.Name, rt) == nil {
		// Of a nullable type with an invoke: an unsafe implicit invoke,
		// which invokeValue reports.
		return pt, c.invokableWith(pt.NonNull(), x)
	}
	return pt, ok && c.invokableWith(pt, x)
}

// extPropMisinvoked reports whether call x of fn, x.f(args) on a receiver
// of type rt, invokes an extension property's value of function type that
// doesn't take the arguments, with no function f of the receiver to call
// instead: kotlinc reports the arguments' errors, as for { 8 }.p("") of a
// val (() -> Int).p: (Int) -> String.
func (c *Checker) extPropMisinvoked(fn *syntax.Member, rt types.Type, cls *types.ClassSym, x *syntax.Call) bool {
	pt, ok := c.extPropInvokedType(fn, rt, cls, x)
	if ok || pt.K == types.Invalid || !pt.Flex().IsFunc() || c.extCallees(fn.Name, rt) != nil {
		return false
	}
	return !(cls != nil && c.hasProp(cls, fn.Name) || c.hasFun(rt, fn.Name, x))
}

// propertyCalled reports call x of fn, on a receiver of type rt, that no
// function of the name takes, as FUNCTION_EXPECTED, as K2 does, if a
// property of the name, whose value can't be invoked, is there instead:
// s.length(). If wrongRecv, one of another receiver will do, which K2
// finds all the same: t.isInterface() of a val MyClass.isInterface. It
// reports whether it reported so, and checks the call's arguments.
func (c *Checker) propertyCalled(x *syntax.Call, fn *syntax.Member, rt types.Type, wrongRecv bool) bool {
	var pt types.Type
	if wrongRecv {
		gs := c.wrongRecvProps(fn.Name)
		if len(gs) == 0 {
			return false
		}
		for _, g := range gs {
			if len(g.TypeParams) > 0 || c.invokable(g.Ret) {
				return false
			}
		}
		pt = gs[0].Ret
	} else {
		probe := &syntax.Member{X: checked(fn.X, rt), Name: fn.Name}
		probe.P = fn.P
		n := len(c.errs)
		pt = c.member(probe)
		found := len(c.errs) == n
		c.errs = c.errs[:n]
		if !found || pt.K == types.Invalid || c.invokable(pt) {
			return false
		}
	}
	c.errorf(fn.P, "FUNCTION_EXPECTED", "expression '%s' of type %s cannot be invoked as a function", fn.Name, pt)
	c.args(x, nil)
	return true
}

// uninvokable reports whether top-level property v, named name, can't be
// invoked while a class or function of the name can be called: in Kotlin
// such a property isn't a candidate, so val Border = 1.dp doesn't hide
// the constructor Border(width, color).
// importedCtorFirst reports whether an explicitly imported class's
// constructor may take call x, which then comes before a property of the
// file's package of the name, invoked, as an explicit import comes before
// the package's declarations: Style() in private val base = Style(), next
// to val Style = base.copy(), whose type isn't needed.
func (c *Checker) importedCtorFirst(name string, x *syntax.Call) bool {
	if _, ok := c.userVars[name]; ok {
		return false
	}
	cls := c.imports[name]
	if cls == nil || !constructible(cls) {
		return false
	}
	cls.Ensure()
	return c.anyMayTake(cls.Ctors, x)
}

func (c *Checker) uninvokable(v *types.VarSym, name string) bool {
	other := c.namesCallee(name)
	if v.InProgress {
		// Its own initializer calls the class or function: val Shapes =
		// Shapes(...).
		return other
	}
	ensureVar(v)
	return !c.invokable(v.Type) && other
}

// companionFunBeatsInner reports whether Outer.Inner(...), of an inner
// class qualified by its outer class, which no outer instance can
// construct, is a call of a function of Outer's companion of the name, as
// in K2: Outer.Inner("") for a companion's fun Inner(x: String).
func (c *Checker) companionFunBeatsInner(cls *types.ClassSym, fn *syntax.Member) bool {
	if !cls.Inner || cls.Outer == nil || cls.Outer.Companion == nil {
		return false
	}
	if k := c.classRef(fn.X); k != cls.Outer {
		return false
	}
	return len(c.javaMethods(cls.Outer.Companion, fn.Name)) > 0
}

// javaNestedOrStatic resolves Q.N(args) of a Java class Q with both a
// nested class N and static methods named N, which K2 finds at one level:
// of a constructor and a method that both take the arguments with the
// same parameter types, neither is more specific, and the call is
// OVERLOAD_RESOLUTION_AMBIGUITY, W.E() of javaQualifier.kt; of only
// methods that take them, a method's. It reports false for other calls,
// which are constructions.
func (c *Checker) javaNestedOrStatic(x *syntax.Call, fn *syntax.Member, want types.Type, sink *system) (types.Type, bool) {
	q := c.classRef(fn.X)
	if q == nil || !q.External || q.KotlinName != "" || q.Java != nil {
		return types.InvalidType, false
	}
	n := c.classRef(fn)
	if n == nil || !n.External || n.Object || n.Interface || !constructible(n) {
		return types.InvalidType, false
	}
	ms := javaStatics(q, fn.Name)
	if len(ms) == 0 {
		return types.InvalidType, false
	}
	ts := c.argTypes(x)
	fit := func(fs []*types.FunSym) []*types.FunSym {
		var out []*types.FunSym
		for _, f := range fs {
			if c.takeTypes([]*types.FunSym{f}, x, ts) {
				out = append(out, f)
			}
		}
		return out
	}
	ctors, statics := fit(n.Ctors), fit(ms)
	switch {
	case len(ctors) > 0 && len(statics) > 0:
		all := append(slices.Clone(ctors), statics...)
		for _, g := range all[1:] {
			if len(g.Params) != len(all[0].Params) {
				return types.InvalidType, false
			}
			for i, p := range g.Params {
				if !c.sameType(p.Type, all[0].Params[i].Type) {
					return types.InvalidType, false
				}
			}
		}
		c.errorf(fn.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is the constructor of %s and its static method", fn.Name, n.DisplayName())
		c.args(x, nil)
		return errorNotNull, true // whose members are unresolved: W.E().length
	case len(statics) > 0:
		return c.staticCall(x, fn, q, want, sink), true // W.F(""), of a static F(String) and a class F(int)
	}
	return types.InvalidType, false
}

// ctorsTakeOnly reports whether a class's constructors may take call x and
// none of functions fs, of the same name, may, or one is more specific
// than those that may (see ctorBeatsFuns).
func (c *Checker) ctorsTakeOnly(cls *types.ClassSym, fs []*types.FunSym, x *syntax.Call) bool {
	if c.ctorBeatsFuns(cls, fs, x) {
		return true // or are more specific: bar.Foo("2") for Foo(String) and Foo(String?)
	}
	if cls == nil || !constructible(cls) || c.anyMayTake(fs, x) {
		return false
	}
	cls.Ensure()
	return c.anyMayTake(cls.Ctors, x)
}

// importShadowed returns the functions of the file's package with a name
// that an explicit import of the class path hides, if none of the
// import's functions and constructors may take call x and one of the
// package's may: as in Kotlin, the next level of scope is tried. ktor's
// ByteString(ByteBuffer) is called next to an import of kotlinx.io's
// ByteString, a class and a ByteString(vararg Byte).
func (c *Checker) importShadowed(name string, x *syntax.Call) []*types.FunSym {
	gs := c.funImports[name]
	if len(gs) == 0 || len(c.userFuns[name]) > 0 {
		return nil
	}
	fs := nonExt(c.pkg.Funs[name])
	if !c.anyMayTake(fs, x) || c.anyMayTake(nonExt(gs), x) {
		return nil
	}
	if cls := c.imports[name]; cls != nil && constructible(cls) {
		cls.Ensure()
		if c.anyMayTake(cls.Ctors, x) {
			return nil
		}
	}
	return fs
}

// invokeFits reports whether a property's value may be invoked with a
// call's arguments, or if it isn't of function type, whose invoke is
// resolved. A call with named arguments, or of another number of them,
// is an extension function's of the property's name, as in Kotlin, where
// inapplicable candidates give way: clikt's ProcessedArgument has a
// transformAll property and a transformAll(nvalues, required) extension.
func (c *Checker) invokeFits(p *types.VarSym, x *syntax.Call) bool {
	ensureVar(p)
	return c.invokeFitsType(p.Type, x)
}

// localInvokeFits is invokeFitsType for a local variable's type, whose type
// parameters are those of the declarations it is in: a lambda isn't one.
func (c *Checker) localInvokeFits(t types.Type, x *syntax.Call) bool {
	if !c.invokeFitsType(t, x) {
		return false
	}
	t = t.Flex()
	if !t.IsFunc() {
		return true
	}
	params := t.A.List[:t.A.Len()-1]
	params = params[len(params)-len(x.Args):] // without an implicit receiver's
	for i, a := range x.Args {
		if _, ok := a.(*syntax.Lambda); ok && params[i].T.K == types.TypeParam {
			return false
		}
	}
	return true
}

// propInvokeFits reports whether this class has a property named name
// whose value may be invoked with call x's arguments, which comes before
// its methods named so that can't take them: a property log, with an
// invoke operator, and fun log().
func (c *Checker) propInvokeFits(name string, x *syntax.Call) bool {
	p := c.userProp(c.cls, name)
	if p == nil || p.InProgress {
		return false
	}
	ensureVar(p)
	return c.invokable(p.Type) && c.localInvokeFits(p.Type, x)
}

// packageClassTaking returns the class named name of the code's package,
// if cls, an imported class of that name, has no constructor that may
// take call x's arguments and it has: as in Kotlin, a call that the
// explicitly imported class can't take goes to the next level of scope.
func (c *Checker) packageClassTaking(name string, cls *types.ClassSym, x *syntax.Call) *types.ClassSym {
	if cls == nil || c.imports[name] != cls {
		return nil
	}
	alt := c.pkg.Classes[name]
	if alt == nil {
		path := name
		if c.file.Package != "" {
			path = strings.ReplaceAll(c.file.Package, ".", "/") + "/" + name
		}
		alt = c.u.ext.class(path)
	}
	if alt == nil || alt == cls || !constructible(alt) {
		return nil
	}
	cls.Ensure()
	alt.Ensure()
	if !c.anyMayTake(userCtors(alt), x) || hasLambda(x.Args) {
		return nil
	}
	if c.anyMayTake(userCtors(cls), x) {
		ts := c.argTypes(x)
		if c.takeTypes(userCtors(cls), x, ts) || !c.takeTypes(userCtors(alt), x, ts) {
			return nil
		}
	}
	return alt
}

// callClassifier returns the class or typealias that call x of simple name
// name is of, if it is a constructor's or a SAM constructor's: what
// findClassifier finds, unless that is a built-in class that a default
// import gives and that doesn't take the call. K2 resolves those before
// the star imports, but a call that has no candidate there, or none that
// fits, goes to the next level of scope. With import java.util.function.*,
// Function { } is java.util.function.Function's SAM constructor, although
// the type Function is kotlin.Function; with import java.awt.*, List(3)
// constructs a java.awt.List. Classifiers of several star imports are
// ambiguous, and K2 skips them.
func (c *Checker) callClassifier(name string, x *syntax.Call) classifier {
	k := c.findClassifier(name)
	if alt := c.starPastBuiltin(name, k); alt != (classifier{}) && !c.builtinTakes(k.cls, x) {
		return alt
	}
	if name == "Any" && len(x.Args) == 0 && !c.hidesBuiltin(name) && len(c.starNearest(name)) > 0 {
		return classifier{} // kotlin.Any's constructor, which comes first too
	}
	return k
}

// callClass is callClassifier's class, also of a typealias.
func (c *Checker) callClass(name string, x *syntax.Call) *types.ClassSym {
	k := c.callClassifier(name, x)
	if k.alias != nil {
		return c.aliasClass(k.alias)
	}
	return k.cls
}

// starPastBuiltin returns the class or typealias that the file's star
// imports give simple name name, if k, which it resolves to, is a built-in
// class that a default import gives and theirs has something to call.
func (c *Checker) starPastBuiltin(name string, k classifier) classifier {
	if k.cls == nil || k.alias != nil || !k.cls.External && !k.cls.Array || !builtinClasses[name] && types.ArrayByName(name) == nil || k.cls != c.defaultClass(name) {
		return classifier{}
	}
	ks := c.starNearest(name)
	if len(ks) != 1 || ks[0].cls == k.cls {
		return classifier{}
	}
	cls := ks[0].cls
	if ks[0].alias != nil {
		cls = c.aliasClass(ks[0].alias)
	}
	if cls == nil {
		return classifier{}
	}
	if cls.Ensure(); constructible(cls) || cls.Object || cls.Companion != nil || cls.Interface && c.sam(cls) != nil {
		return ks[0]
	}
	return classifier{}
}

// builtinTakes reports whether a constructor of built-in class cls takes
// call x. An interface has none.
func (c *Checker) builtinTakes(cls *types.ClassSym, x *syntax.Call) bool {
	switch {
	case cls.Array:
		if n := len(x.Args); n == 0 || n > 2 || n == 1 && cls == types.ArrayClass {
			return false
		}
		t := c.argTypes(x)[0]
		return t.K == types.Int || t.K == types.Invalid
	case isAnnotationClass(cls):
		return true
	case cls.Interface:
		return false
	}
	return c.anyMayTake(cls.Ctors, x) && c.takeTypes(cls.Ctors, x, c.argTypes(x))
}

// packageClassifierPastBounds returns the class or typealias named name of
// the code's package when name is an explicitly imported typealias whose
// expansion, with call x's type arguments, gives its class a type argument
// out of its bounds. As in kotlinc
// (ProperlyCheckUpperBoundsViolationsWhenCreatingFreshVariables), that
// constructor isn't a candidate, and the call goes to the next level of
// scope: Alias<Any>() is b.Alias's with import a.Alias, typealias Alias<T>
// = Base<List<T>> for class Base<K : List<CharSequence>>, in package b
// with typealias Alias<K> = Box<K>.
func (c *Checker) packageClassifierPastBounds(name string, x *syntax.Call) classifier {
	a, ok := c.aliasImports[name]
	if !ok || len(x.TypeArgs) == 0 || len(x.TypeArgs) != len(a.TypeParams) || hasUnderscore(x.TypeArgs) || c.findClassifier(name).alias != a {
		return classifier{}
	}
	if c.renamedAway(c.pkg.Name, name) {
		return classifier{}
	}
	var alt classifier
	if cls, ok := c.pkg.Classes[name]; ok {
		alt = classifier{cls: cls}
	} else if al, ok := c.pkg.Aliases[name]; ok && al != a {
		alt = classifier{alias: al}
	}
	if alt == (classifier{}) || c.privateElsewhere(alt) || !c.expansionOutOfBounds(a, x.TypeArgs) {
		return classifier{}
	}
	return alt
}

// expansionOutOfBounds reports whether the expansion of typealias a with
// the type arguments args gives its class a type argument that isn't a
// subtype of the bound of the class's type parameter. It reports no
// errors.
func (c *Checker) expansionOutOfBounds(a *types.AliasSym, args []*syntax.TypeArg) bool {
	c.resolveAlias(a)
	if a.Type.K != types.Class {
		return false
	}
	n := len(c.errs)
	defer func() { c.errs = c.errs[:n] }()
	targs := make([]types.Arg, len(args))
	for i, r := range args {
		targs[i] = types.Arg{V: r.Variance}
		if r.Variance == types.Star {
			continue
		}
		if r.Type == nil {
			return false
		}
		if targs[i].T = c.resolveType(r.Type); targs[i].T.K == types.Invalid {
			return false
		}
	}
	t := a.Expand(targs)
	if t.K != types.Class || t.A == nil || len(t.C.TypeParams) != len(t.A.List) {
		return false
	}
	s := classSubst(t)
	for i, arg := range t.A.List {
		if arg.V == types.Star || arg.T.K == types.Invalid || arg.T.Has(func(u types.Type) bool { return u.K == types.TypeVar }) {
			continue
		}
		for _, b := range t.C.TypeParams[i].Bounds {
			if !c.subtype(arg.T, s.Apply(b)) {
				return true
			}
		}
	}
	return false
}

// memberImportTakes reports whether a member of an object that the file
// imports by name, as import p.Utils.group, may take call x's arguments.
// explicitImportsCall checks call x of a name that the file imports
// explicitly both as static methods of a Java class (mi) and as Kotlin
// functions, of the program or the class path. Explicit imports are one
// level of scope, as in kotlinc, so the most specific of them all is
// called: the Kotlin assertThat(List<Finding>) of import
// dev.detekt.test.assertj.assertThat next to import
// org.assertj.core.api.Assertions.assertThat. It reports whether it
// checked the call: not for other imports, which the static methods
// alone answer, as before.
func (c *Checker) explicitImportsCall(x *syntax.Call, fn *syntax.Ident, mi memberImport, want types.Type, sink *system) (types.Type, bool) {
	fs := nonExt(append(slices.Clone(c.userFuns[fn.Name]), c.funImports[fn.Name]...))
	if len(fs) == 0 || mi.star || mi.owner.Object || len(c.moreMemberImports[fn.Name]) > 0 || !c.usable(mi.owner, fn.P) {
		return types.Type{}, false
	}
	ms := javaStatics(mi.owner, mi.name)
	t := c.resolve(x, methodCallees(append(slices.Clone(fs), ms...), nil), want, sink)
	if slices.Contains(ms, x.Sym) {
		m := c.importedRef(mi, fn.P)
		m.Static, m.T = mi.owner, types.ClassType(mi.owner)
		x.Fun = m
	}
	return t, true
}

func (c *Checker) memberImportTakes(name string, x *syntax.Call) bool {
	for _, mi := range c.memberImportsOf(name) {
		if c.anyMayTake(c.javaMethods(mi.owner, mi.name), x) {
			return true
		}
	}
	return false
}

// importTakes reports whether a function that the file imports, or one
// of the package or the class path, may take call x's arguments, which
// the methods of the objects in scope named so give way to when none of
// them can.
func (c *Checker) importTakes(name string, x *syntax.Call) bool {
	return c.memberImportTakes(name, x) || c.anyMayTake(c.topFuns(name), x) || c.anyMayTake(c.kotlinFuns(name, false), x)
}

// ctorTakes reports whether a class named name has a constructor that
// may take call x's arguments, which comes after this class's methods of
// the name that can't: Settings(mode = 1) next to fun Settings(). An
// inner class's takes none without an outer instance in scope: Inner()
// in a companion with fun Inner(x: String) is that function's call.
func (c *Checker) ctorTakes(name string, x *syntax.Call) bool {
	cls := c.callClass(name, x)
	if cls == nil || cls.Object || cls.Interface {
		return false
	}
	if cls.Ensure(); cls.Inner && !c.hasImplicitOuter(cls.Outer) {
		// Without its outer instance, K2's candidate is worse than an
		// inapplicable function's of the name.
		return false
	}
	return c.anyMayTake(userCtors(cls), x)
}

// invokeFitsType reports whether a value of type ft may be invoked with a
// call's arguments, as invokeFits. A value of another type needs an
// invoke operator that may take them: ktor's ByteReadChannel has a
// readBuffer property, a Source, and a readBuffer() extension.
func (c *Checker) invokeFitsType(ft types.Type, x *syntax.Call) bool {
	ft = ft.Flex()
	if !ft.IsFunc() {
		if x.Infix && ft.K != types.Invalid {
			// b f 3 calls a property f's invoke only if it is infix;
			// otherwise an infix extension f of b is called.
			return c.infixInvoke(ft, x)
		}
		return ft.K == types.Invalid || c.hasFun(ft, "invoke", x)
	}
	if x.Infix {
		// A function type's invoke isn't infix: b f 3 is an infix
		// extension f's call.
		return false
	}
	for _, n := range x.Names {
		if n != "" {
			return false
		}
	}
	n := ft.A.Len() - 1
	params := ft.A.List[:n]
	k := ft.Contexts()
	switch {
	case len(x.Args) == n:
	case k > 0 && len(x.Args) == n-k:
		params = params[k:] // implicit context arguments'
	case ft.IsExtFunc() && len(x.Args) == n-k-1 && c.implicitOf(params[k].T):
		params = params[k+1:] // and the implicit receiver's
	default:
		return false
	}
	for i, a := range x.Args {
		pt := params[i].T
		if _, ok := a.(*syntax.Lambda); ok && pt.K != types.TypeParam && !pt.Flex().IsFunc() {
			return false
		}
		if pt.HasParams() || pt.HasVars() {
			continue
		}
		if t, ok := c.peekType(a); ok && !c.subtype(t, pt) {
			return false
		}
	}
	return true
}

// infixInvoke reports whether a value of type ft, which isn't a function
// type, has an infix invoke operator that may take call x.
func (c *Checker) infixInvoke(ft types.Type, x *syntax.Call) bool {
	if cls := c.classOf(ft); cls != nil && !types.MayBeNull(ft) {
		cls.Ensure()
		for _, f := range c.accessible(cls, c.javaMethods(cls, "invoke")) {
			if f.Infix && c.mayTake(f, x) {
				return true
			}
		}
	}
	for _, cl := range c.extCalleesFor("invoke", ft, x) {
		if cl.f.Infix && c.mayTake(cl.f, x) {
			return true
		}
	}
	return false
}

// implicitOf reports whether an implicit receiver in scope, or this, may
// be of type t, which may mention type parameters.
func (c *Checker) implicitOf(t types.Type) bool {
	t = t.Flex()
	fits := func(r types.Type) bool {
		if t.HasParams() {
			if cls := c.classOf(t.NonNull()); cls != nil {
				_, ok := c.asSuper(r, cls)
				return ok
			}
			return true
		}
		return c.subtype(r, t)
	}
	for i := len(c.recvs) - 1; i >= 0; i-- {
		if fits(c.scope.narrowed(c.recvs[i].sym)) {
			return true
		}
	}
	return c.cls != nil && fits(c.cls.This())
}

// constructible reports whether a class has constructors to call.
func constructible(cls *types.ClassSym) bool {
	cls.Ensure()
	if cls.Abstract {
		return false
	}
	if !cls.External {
		return true
	}
	for _, f := range cls.Ctors {
		if !f.Protected {
			return true
		}
	}
	return false
}

// noSpread reports the spread operator in a call of a function without
// vararg parameters that resolve doesn't check.
func (c *Checker) noSpread(x *syntax.Call) {
	for _, a := range x.Args {
		if isSpread(a) {
			c.errorf(a.Pos(), "NON_VARARG_SPREAD", "the spread operator (*foo) can only be applied in a vararg position")
		}
	}
}

// retarget makes x, a call of a simple name, a call on recv: f() is
// recv.f(), as Kotlin resolves it to a member of an implicit receiver.
func retarget(x *syntax.Call, recv syntax.Expr, name string, p syntax.Pos) {
	m := &syntax.Member{X: recv, Name: name}
	m.P = p
	x.Fun = m
}

// classThis returns the implicit this of the class the code is in, at p.
func classThis(p syntax.Pos) *syntax.This {
	this := &syntax.This{Class: true}
	this.P = p
	return this
}

// safeRecvCall checks r?.(f)(b), which calls f with receiver r only if r
// isn't null: val t = r; if (t != null) (f)(t, b) else null, as kotlinc
// evaluates it, r first, then f and b (see syntax.Call.Safe).
func (c *Checker) safeRecvCall(x *syntax.Call, want types.Type) types.Type {
	c.push()
	defer c.pop()
	if x.Stmts != nil {
		// Checked again, as in a lambda's second pass: from the start.
		x.Stmts = nil
	}
	build := func(t syntax.Expr) syntax.Expr {
		n := *x
		n.Safe, n.Stmts = false, nil
		n.Args = append([]syntax.Expr{t}, x.Args[1:]...)
		return &n
	}
	tmp, ifs, _ := c.safeIf(x.Args[0].Pos(), x.Args[0], build)
	inner := build(tempRef(tmp, x.Args[0].Pos()))
	ifs.Then = &syntax.Block{P: x.P, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: inner}}}
	null := &syntax.NullLit{}
	null.P = x.P
	ifs.Else = &syntax.Block{P: x.P, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: null}}}
	w := noWant
	if want.K != types.Invalid {
		w = want.Nullable()
	}
	t := c.value(ifs, w)
	if t.K != types.Invalid && !t.N {
		t = t.Nullable()
	}
	x.Stmts = []syntax.Stmt{tmp, &syntax.ExprStmt{X: checked(ifs, t)}}
	return t
}

// anyMemberNames are the names of Any's member functions.
var anyMemberNames = map[string]bool{"toString": true, "hashCode": true, "equals": true}

// uninferredCallRecv reports whether receiver x is a call of no arguments
// whose errors, errs, are only that its type parameters couldn't be
// inferred: foo() of fun <T> foo(): T.
func uninferredCallRecv(x syntax.Expr, errs []*syntax.Error) bool {
	call, ok := x.(*syntax.Call)
	if !ok || len(call.Args) > 0 || len(call.TypeArgs) > 0 || len(errs) == 0 {
		return false
	}
	return !slices.ContainsFunc(errs, func(e *syntax.Error) bool { return e.Name != "CANNOT_INFER_PARAMETER_TYPE" })
}

// primitiveCtorFirst reports whether call x of name, a primitive type
// whose private constructor kotlinc's builtins declare, goes to that
// constructor past functions fs of the name: Char() past Char(code: Int),
// as K2, whose visibility error is nearer to fitting than a missing
// argument.
// minimalStdlibChar reports whether name is Char and the standard library
// is one without Char(code), as kotlinc's minimal one for its tests: one
// with kotlin.StandardKt, but not kotlin.CharCodeKt. There Char(x) is the
// class's constructor, which takes no arguments, TOO_MANY_ARGUMENTS
// (javaMappedCtors.kt), not kc's built-in Char(code), which stands for the
// standard library's only where there is none (see assertionBuiltin).
func (c *Checker) minimalStdlibChar(name string) bool {
	return name == "Char" && c.u.ext.class("kotlin/StandardKt") != nil && c.u.ext.class("kotlin/CharCodeKt") == nil
}

func (c *Checker) primitiveCtorFirst(name string, fs []*types.FunSym, x *syntax.Call) bool {
	return len(x.Args) == 0 && c.primitiveCtor(name) != "" && !c.anyMayTake(fs, x)
}

// outerLevelCall resolves f() to the functions of a level of scope
// outside this class, if this class's generic members ms of the name
// can't take the arguments once their type variables are inferred
// (see inferTakes) and those of the outer level can: as K2's tower, an
// inapplicable candidate, or one whose variable would be inferred into
// an empty intersection, makes the resolver go on to the next level.
// fun <T : A> foo(x: T, y: T) of an object gives way to a top-level
// fun <T> foo(x: T, y: T) for foo(a, b) of a b that isn't an A, and a
// nested object's greater(b, b) to its outer object's that infers
// without the empty intersection (compatibilityResolveWhenVariable
// HasComplexIntersectionType.kt). The levels are the objects in scope,
// then the top-level functions.
func (c *Checker) outerLevelCall(x *syntax.Call, fn *syntax.Ident, name string, ms []*types.FunSym, want types.Type, sink *system) (types.Type, bool) {
	if !slices.ContainsFunc(ms, func(f *types.FunSym) bool { return len(f.TypeParams) > 0 }) {
		return types.InvalidType, false
	}
	type level struct {
		obj *types.ClassSym
		fs  []*types.FunSym
	}
	var levels []level
	for _, obj := range c.scopeObjects() {
		if fs := c.accessible(obj, c.javaMethods(obj, name)); c.anyMayTake(fs, x) {
			levels = append(levels, level{obj, fs})
		}
	}
	if fs := c.visible(c.topFunsFor(name, x), x); c.anyMayTake(fs, x) {
		levels = append(levels, level{nil, fs})
	}
	if len(levels) == 0 {
		return types.InvalidType, false
	}
	ts := c.argTypes(x)
	if c.inferTakes(c.memberCallees(ms, c.cls.This()), x, ts) {
		return types.InvalidType, false
	}
	for _, l := range levels {
		if l.obj != nil {
			if c.inferTakes(c.memberCallees(l.fs, l.obj.This()), x, ts) {
				retarget(x, implicitObject(l.obj, fn.P), name, fn.P)
				return c.call(x, want, sink), true
			}
			continue
		}
		if cls := methodCallees(l.fs, nil); c.inferTakes(cls, x, ts) {
			return c.resolve(x, cls, want, sink), true
		}
	}
	return types.InvalidType, false
}

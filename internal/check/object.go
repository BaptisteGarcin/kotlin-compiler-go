package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// This file resolves nested classes, and objects and companion objects
// used as values.

// scopeClass returns the class whose nested classes' names are in scope.
// In the signatures of an object expression's class or a local class,
// which are resolved in the code around it, it is that class, then the
// classes it is in: object { inner class C : B(); open inner class B }.
func (c *Checker) scopeClass() *types.ClassSym {
	if k := c.lookupCls; k != nil && c.cls != nil && (k.Anonymous || k.Local || k.Inner) && k != c.supersOf {
		return k // not in its own supertypes, which don't see its nested classes
	}
	if c.cls != nil {
		return c.cls
	}
	return c.lookupCls
}

// nestedClass finds a nested class by its simple name in the classes the
// code is in, innermost first.
func (c *Checker) nestedClass(name string) *types.ClassSym {
	k := c.nestedClassifier(name)
	if k.alias != nil {
		return c.aliasClass(k.alias)
	}
	return k.cls
}

// nestedClassifier finds a class or a typealias nested in the enclosing
// classes by its simple name.
func (c *Checker) nestedClassifier(name string) classifier {
	for k := c.scopeClass(); k != nil; k = c.nextEnclosing(k) {
		if k == c.headerBounds {
			continue
		}
		var found classifier
		// A class sees its superclasses' nested classes too, but not its
		// interfaces': a Widget.Mode doesn't hide an imported Mode in the
		// classes that implement Widget.
		for s := k; s != nil && found == (classifier{}); s = s.Super {
			s.Ensure()
			if s.External {
				// A class path class's, as java.util.AbstractMap's
				// SimpleEntry, or clikt's AbstractHelpFormatter's
				// RenderedSection.
				if n := c.nestedOf(s, name); n != nil && (!privateClass(n) || n.PackagePrivate && c.samePackage(n)) {
					// A private one isn't inherited: AbstractList's
					// SubList in a subclass's. A package-private one is,
					// in its package: B_S of class X : D() for a Java
					// class B { static class B_S {} } that D extends.
					found = classifier{cls: n}
				}
			} else if n := s.Nested[name]; n != nil {
				found = classifier{cls: n}
			} else if a := s.Aliases[name]; a != nil {
				found = classifier{alias: a}
			}
		}
		// And its companion's: class X { companion object { class Y };
		// val y: Y }, but not in the companion's supertypes.
		if found == (classifier{}) && k.Companion != nil && !k.Companion.External && k.Companion != c.supersOf {
			if n := k.Companion.Nested[name]; n != nil {
				found = classifier{cls: n}
			} else if a := k.Companion.Aliases[name]; a != nil {
				found = classifier{alias: a}
			}
		}
		if found != (classifier{}) && (c.skipClassifier == nil || !c.skipClassifier(found)) {
			return found
		}
	}
	return classifier{}
}

// privateClass loads a class of the class path and reports whether it is
// private.
func privateClass(cls *types.ClassSym) bool {
	cls.Ensure()
	return cls.Private
}

// dottedClass resolves a qualified name of one of the program's classes:
// a.b.C, Outer.Nested or a.b.Outer.Nested. It returns nil for other names.
func (c *Checker) dottedClass(parts []string) *types.ClassSym {
	for i := len(parts) - 1; i >= 1; i-- {
		if cls := c.userClass(strings.Join(parts[:i], "."), parts[i]); cls != nil {
			return nestedPath(cls, parts[i+1:])
		}
	}
	if aliasQualifier(c.findClassifier(parts[0]), parts) {
		return nil
	}
	if cls := c.findClass(parts[0]); cls != nil && !cls.External {
		if n := nestedPath(cls, parts[1:]); n != nil {
			return n
		}
		return c.dependencyNested(cls, parts[1:])
	}
	if c.findClassifier(parts[0]) == (classifier{}) && !c.u.isPackage(parts[0]) {
		if cls := c.rootQualifier(parts[0]); cls != nil {
			// Klass.Nested of the root package's Klass (see rootQualifier).
			for _, n := range parts[1:] {
				if cls = c.nestedOf(cls, n); cls == nil {
					break
				}
			}
			return cls
		}
	}
	return nil
}

// dependencyNested resolves the rest of a dotted name whose first part
// is cls, a top-level class of the file's package that has no such
// nested class, in the class of cls's name a dependency declares in the
// package: as K2, which looks for the qualifier's classifier in the next
// scope where the rest doesn't resolve, C.Companion of a dependency's
// private C with a companion, next to the module's own C without one
// (typealias/privateInFileInDifferentModule.kt).
func (c *Checker) dependencyNested(cls *types.ClassSym, names []string) *types.ClassSym {
	prefix := ""
	if c.file.Package != "" {
		prefix = strings.ReplaceAll(c.file.Package, ".", "/") + "/"
	}
	if cls.Name != prefix+cls.DisplayName() || strings.Contains(cls.DisplayName(), ".") {
		return nil
	}
	return c.u.ext.class(cls.Name + "$" + strings.Join(names, "$"))
}

// aliasQualifier reports whether parts, a dotted name whose first part
// is k, names a class nested in one through a typealias, KT.Nested for
// typealias KT = KTest, which kotlinc doesn't resolve: only the
// companion's members are found through one.
func aliasQualifier(k classifier, parts []string) bool {
	return k.alias != nil && len(parts) > 1 && parts[1] != "Companion"
}

// userClassPath resolves the fully qualified name of one of the program's
// classes, a.b.C or a.b.Outer.Nested, or C or Outer.Nested in the
// default package, or returns nil.
func (c *Checker) userClassPath(parts []string) *types.ClassSym {
	for i := len(parts) - 1; i >= 1; i-- {
		if cls := c.userClass(strings.Join(parts[:i], "."), parts[i]); cls != nil {
			return nestedPath(cls, parts[i+1:])
		}
	}
	if p := c.u.Pkgs[""]; p != nil {
		if cls := p.Classes[parts[0]]; cls != nil {
			return nestedPath(cls, parts[1:])
		}
	}
	return nil
}

func nestedPath(cls *types.ClassSym, names []string) *types.ClassSym {
	for _, n := range names {
		if cls = cls.Nested[n]; cls == nil {
			return nil
		}
	}
	return cls
}

// builtinCompanion returns the companion object of a built-in type, such
// as Int's, when the standard library is on the class path.
func (c *Checker) builtinCompanion(name string) *types.ClassSym {
	jc, ok := companionJVM["kotlin/"+name+".Companion"]
	if !ok || !c.u.ext.kotlin {
		return nil
	}
	return c.u.ext.class(jc)
}

// aliasCompanion returns the companion of the built-in type that x, a
// typealias name or a path to one, stands for: S in typealias S = String
// used as a value is String.Companion.
func (c *Checker) aliasCompanion(x syntax.Expr) *types.ClassSym {
	name, ok := dotted(x)
	if !ok {
		return nil
	}
	if id, ok := x.(*syntax.Ident); ok && c.isVar(id.Name) {
		return nil
	}
	a := c.lookupAlias(name)
	if a == nil {
		return nil
	}
	c.resolveAlias(a)
	if t := a.Type; t.K != types.Class && !t.N && !t.P {
		return c.builtinCompanion(t.String())
	}
	return nil
}

// objectOf returns the object that a class name denotes as a value: the
// object itself, or the class's companion object, or nil.
func objectOf(cls *types.ClassSym) *types.ClassSym {
	cls.Ensure()
	if cls.Object {
		return cls
	}
	return cls.Companion
}

// valueObjectOf returns the object that a classifier denotes as a value,
// or nil if it denotes none that resolution may find: since Kotlin 2.4
// (SkipHiddenObjectsInResolution, KT-82555) an object or companion
// deprecated with level HIDDEN, or newer than the API version, gives way
// to a value further out.
func (c *Checker) valueObjectOf(k classifier) *types.ClassSym {
	cls := k.cls
	if k.alias != nil {
		cls = c.aliasClass(k.alias)
	}
	if cls == nil || c.hiddenObject(cls) {
		return nil
	}
	if obj := objectOf(cls); obj != nil && !c.hiddenObject(obj) {
		return obj
	}
	return nil
}

// hiddenObject reports whether cls, as a qualifier or an object, is
// skipped in resolution: deprecated with level HIDDEN, or the program's
// and of a @SinceKotlin version newer than the API version.
func (c *Checker) hiddenObject(cls *types.ClassSym) bool {
	return hiddenClass(cls) || c.sinceKotlinClassHidden(cls)
}

// valueObjectPast returns the object that a simple name denotes as a
// value when the classifier it names first denotes none, or one that is
// hidden (see valueObjectOf): class Outer { class C { @Deprecated(level =
// HIDDEN) companion object; val obj = C } } with a top-level object C, as
// K2 looks further. It returns nil if no classifier in scope denotes one.
func (c *Checker) valueObjectPast(name string) *types.ClassSym {
	saved := c.skipClassifier
	c.skipClassifier = func(k classifier) bool { return c.valueObjectOf(k) == nil }
	defer func() { c.skipClassifier = saved }()
	return c.valueObjectOf(c.findClassifier(name))
}

// ctorClassPast returns the class that a simple name denotes as the
// callee of call x when the classifier it names first has no candidate
// that may take x (see ctorUnusable), as K2 looks further for one that
// does: class Outer { class C private constructor() { @Deprecated(level
// = HIDDEN) companion object { operator fun invoke() } } } calls a
// top-level class C (KT-82456). It returns nil if no classifier in scope
// has one.
func (c *Checker) ctorClassPast(name string, x *syntax.Call) classifier {
	saved := c.skipClassifier
	c.skipClassifier = func(k classifier) bool { return k.alias == nil && c.ctorUnusable(k.cls, x) }
	defer func() { c.skipClassifier = saved }()
	k := c.findClassifier(name)
	if k.alias == nil && c.ctorUnusable(k.cls, x) {
		return classifier{}
	}
	return k
}

// ctorUnusable reports whether a call x of the program's class cls by
// its name has no candidate it may take: cls is an object deprecated with
// level HIDDEN, or a class whose constructors it can't see or that don't
// take x, without an invoke operator that may, of its companion block,
// or of a companion object that isn't hidden.
func (c *Checker) ctorUnusable(cls *types.ClassSym, x *syntax.Call) bool {
	if cls == nil || cls.External {
		return false
	}
	cls.Ensure()
	if cls.Object {
		return c.hiddenObject(cls)
	}
	if !constructible(cls) || cls.Interface || cls.Abstract || cls.Entries != nil || cls.Array || len(userCtors(cls)) == 0 {
		return false
	}
	if c.ctorsTake(cls, x) {
		return false
	}
	if !c.hiddenObject(cls) && c.staticInvokes(cls, x) {
		return false
	}
	if comp := cls.Companion; comp != nil && !c.hiddenObject(cls) && !c.hiddenObject(comp) && c.companionInvokes(comp, x) {
		return false
	}
	return true
}

// recordInvokeAlias records that call x by typealias a's name, if any,
// calls an invoke operator (see invokeAliases).
func (c *Checker) recordInvokeAlias(x *syntax.Call, a *types.AliasSym) {
	if a == nil {
		return
	}
	if c.invokeAliases == nil {
		c.invokeAliases = map[*syntax.Call]*types.AliasSym{}
	}
	c.invokeAliases[x] = a
}

// hiddenAlias reports whether a is the program's typealias deprecated
// with level HIDDEN.
func hiddenAlias(a *types.AliasSym) bool {
	if a == nil {
		return false
	}
	d, ok := a.Decl.(*syntax.TypeAliasDecl)
	return ok && deprecation(d.Annotations).level == "HIDDEN"
}

// memberPropOf reports whether object obj has a member property named
// name: the program's, or a getter or field of a class path's.
func (c *Checker) memberPropOf(obj *types.ClassSym, name string) bool {
	if !obj.External {
		if c.userProp(obj, name) != nil {
			return true
		}
	} else {
		obj.Ensure()
		if obj.KProps[name] != nil || obj.Fields[name] != nil {
			return true
		}
	}
	return len(c.javaMethods(obj, types.GetterName(name))) > 0
}

// objectValue marks x, which names an object or a class with a companion
// object, as that object used as a value, and returns its type.
func objectValue(x syntax.Expr, obj *types.ClassSym) types.Type {
	t := types.ClassType(obj)
	switch x := x.(type) {
	case *syntax.Ident:
		x.Object = obj
	case *syntax.Member:
		x.Object = obj
	}
	x.SetType(t)
	return t
}

// implicitObject is objectIdent for an object that is an implicit
// receiver, Companion in f() for Companion.f(): not written.
func implicitObject(obj *types.ClassSym, p syntax.Pos) *syntax.Ident {
	id := objectIdent(obj, p)
	id.Implicit = true
	return id
}

// objectIdent returns an expression for an object used as a value.
func objectIdent(obj *types.ClassSym, p syntax.Pos) *syntax.Ident {
	id := &syntax.Ident{Name: obj.DisplayName()}
	id.P = p
	objectValue(id, obj)
	return id
}

// scopeObjects lists the objects whose members are in scope without a
// receiver: the companions of the classes the code is in, and the
// objects it is nested in, innermost first.
func (c *Checker) scopeObjects() []*types.ClassSym {
	if c.inCompanionExt {
		return nil // a companion extension's body
	}
	var out []*types.ClassSym
	for _, k := range c.enclosingClasses() {
		if k != c.cls && k.Object {
			out = append(out, k)
		}
		// Nor is a companion in scope in its own header's annotations:
		// companion object : @Anno(inner) Super() of its const val inner
		// is unresolved to K2 (annotationArgumentOnCompanionResolvesToInner.kt).
		if k.Companion != nil && k.Companion != c.cls && k.Companion != c.annotCls {
			out = append(out, k.Companion)
		}
		// The companions of its superclasses, as Kotlin's static scope
		// has them.
		for s := k.Super; s != nil; s = s.Super {
			if s.Ensure(); s.Companion != nil && s.Companion != c.cls {
				out = append(out, s.Companion)
			}
		}
	}
	return out
}

// objectHasProp reports whether an object in scope may have a property
// named name: a property of the program's, or a getter or field of a
// class path's, or an extension property that fits it.
func (c *Checker) objectHasProp(name string) bool {
	for _, obj := range c.scopeObjects() {
		if c.memberPropOf(obj, name) {
			return true
		}
		if _, ok := c.extProp(&syntax.Member{Name: name}, obj.This()); ok {
			return true
		}
	}
	return false
}

// objectMember checks a name as a property of an object in scope, such as
// a companion's: in class A { companion object { val n = 1 } }, n inside
// A is Companion.n. It reports false if no such object has one.
func (c *Checker) objectMember(x *syntax.Ident) (types.Type, bool) {
	for _, obj := range c.scopeObjects() {
		m := &syntax.Member{X: implicitObject(obj, x.P), Name: x.Name}
		m.P = x.P
		n := len(c.errs)
		t := c.expr(m, noWant)
		if len(c.errs) > n {
			c.errs = c.errs[:n]
			continue
		}
		x.Member = m
		return t, true
	}
	return types.InvalidType, false
}

// objectTaking returns the object in scope with a method named name that
// may take x's arguments, or nil.
func (c *Checker) objectTaking(name string, x *syntax.Call) *types.ClassSym {
	for _, obj := range c.scopeObjects() {
		if c.anyMayTake(c.javaMethods(obj, name), x) {
			return obj
		}
	}
	return nil
}

// ctorsTakeArgs reports whether one of a class's constructors fs may take
// x's arguments, also by the types of those it checks ahead: V(name())
// calls the companion's invoke(String) when the constructor takes an Int.
func (c *Checker) ctorsTakeArgs(fs []*types.FunSym, x *syntax.Call) bool {
	return c.anyMayTake(fs, x) && c.takeTypes(fs, x, c.argTypes(x))
}

// anyMayTake reports whether one of fs may take x's arguments.
func (c *Checker) anyMayTake(fs []*types.FunSym, x *syntax.Call) bool {
	for _, f := range fs {
		if c.mayTake(f, x) {
			return true
		}
	}
	return false
}

// objectMethods returns the object in scope with methods named name that
// may take x's arguments, or else the first with methods named name, or
// nil.
func (c *Checker) objectMethods(name string, x *syntax.Call) *types.ClassSym {
	var first *types.ClassSym
	for _, obj := range c.scopeObjects() {
		ms := c.javaMethods(obj, name)
		if len(ms) == 0 {
			continue
		}
		for _, f := range ms {
			if c.mayTake(f, x) {
				return obj
			}
		}
		if first == nil {
			first = obj
		}
	}
	return first
}

// objectInner returns the innermost object in scope with an inner class
// named name, its own or a superclass's, and no class of the name in
// scope otherwise, or nil: Inner<Char>() in a class whose companion is
// an Outer<String> is Companion.Inner<Char>().
func (c *Checker) objectInner(name string) *types.ClassSym {
	if c.findClass(name) != nil {
		return nil
	}
	for _, obj := range c.scopeObjects() {
		if n, _ := c.innerNamed(obj, name); n != nil {
			return obj
		}
	}
	return nil
}

// objectExtension returns the innermost object in scope with an
// extension function named name that may take x's arguments, or nil.
// An object whose own methods may take them comes first. One whose
// extensions can't take it as their receiver gives way to a top-level
// function, as K2 does: use(1) in a class with a companion object is a
// top-level use(x: Any?), not the standard library's use of a Closeable.
func (c *Checker) objectExtension(name string, x *syntax.Call) *types.ClassSym {
	for _, obj := range c.scopeObjects() {
		if c.anyMayTake(c.javaMethods(obj, name), x) {
			return nil
		}
		var fs []*types.FunSym
		for _, cl := range c.extCalleesFor(name, obj.This(), x) {
			if c.mayTake(cl.f, x) {
				fs = append(fs, cl.f)
			}
		}
		if len(fs) > 0 && !c.wrongRecvExtsGiveWay(obj.This(), name, x) {
			return obj
		}
	}
	return nil
}

// enclosingClasses returns the class the code is in, or whose static
// scope it is in, and the classes around it, the innermost first: past an
// object expression or local class declared in a static scope, such as
// an enum entry's arguments, that scope's class.
func (c *Checker) enclosingClasses() []*types.ClassSym {
	var out []*types.ClassSym
	for k := c.firstEnclosing(); k != nil; k = c.nextEnclosing(k) {
		out = append(out, k)
	}
	return out
}

// firstEnclosing and nextEnclosing walk the classes the code is in, as
// enclosingClasses returns them, without allocating.
func (c *Checker) firstEnclosing() *types.ClassSym {
	if c.cls == nil {
		return c.staticCls
	}
	return c.cls
}

func (c *Checker) nextEnclosing(k *types.ClassSym) *types.ClassSym {
	if k.Outer == nil && c.anon[k] != nil {
		return c.anon[k].staticCls
	}
	return k.Outer
}

// enumEntryInScope finds an entry of an enum class the code is in, which
// its members can use by its simple name, as can its classes' calls of
// their superclasses' constructors.
func (c *Checker) enumEntryInScope(name string) *types.VarSym {
	for _, k := range c.enclosingClasses() {
		if k.Entries != nil && !k.External {
			if e := k.Fields[name]; e != nil {
				return e
			}
		}
	}
	return nil
}

// enumInScope returns the innermost enum class the code is in, whose
// entries its members and its companion's can use unqualified.
func (c *Checker) enumInScope() *types.ClassSym {
	for _, k := range c.enclosingClasses() {
		if k.Entries != nil && !k.External {
			return k
		}
	}
	return nil
}

// entriesEnum returns the enum class whose entries the code's entries is:
// that of the innermost enum the code is in, unless it or a class in
// between has a member entries.
func (c *Checker) entriesEnum() *types.ClassSym {
	for k := c.firstEnclosing(); k != nil; k = c.nextEnclosing(k) {
		if c.hasCallable(k, "entries") {
			return nil
		}
		if k.Entries != nil && !k.External {
			return k
		}
	}
	return nil
}

// enumEntries checks E.entries, the list of an enum's entries, which needs
// the standard library: a static getter returning EnumEntries<E>.
func (c *Checker) enumEntries(x *syntax.Member, cls *types.ClassSym) types.Type {
	ee := c.u.ext.pkgClass("kotlin.enums", "EnumEntries")
	if ee == nil {
		c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: entries")
		return types.InvalidType
	}
	t := types.GenericType(ee, []types.Arg{{T: types.ClassType(cls)}})
	x.Static = cls
	x.Getter = &types.FunSym{Name: "getEntries", Owner: cls, Static: true, Desc: "()Lkotlin/enums/EnumEntries;", Ret: t, Resolved: true}
	if cls.Ensure(); cls.External && len(cls.Statics["getEntries"]) == 0 {
		// A Java enum's: enumEntries(E.values()).
		arr := types.GenericType(types.ArrayClass, []types.Arg{{T: types.ClassType(cls)}})
		x.Getter = &types.FunSym{Name: "values", Owner: cls, Static: true, Desc: "()[L" + cls.Name + ";", Ret: arr, Resolved: true}
		x.Entries = true
	}
	return t
}

// hasStatic reports whether a class has a static field, such as an enum
// entry, or a static property named name, which wins over its companion
// object's members.
func (c *Checker) hasStatic(cls *types.ClassSym, name string) bool {
	if cls == nil {
		return false
	}
	cls.Ensure()
	if f := c.staticFieldOf(cls, name); f != nil {
		return !f.CompanionBlock || c.blockStaticSeen(cls, name)
	}
	return name == "entries" && cls.Entries != nil
}

// staticFieldOf returns a class's static field named name, or nil. A
// companion object's const and @JvmField properties of the class path
// are static fields of the class it is the companion of, where
// Outer.Companion.X finds them.
func (c *Checker) staticFieldOf(cls *types.ClassSym, name string) *types.VarSym {
	if f := c.visibleJavaField(cls, name); f != nil || !cls.External || !cls.Object {
		return f
	}
	i := strings.LastIndexByte(cls.Name, '$')
	if i < 0 {
		return nil
	}
	if outer := c.u.ext.class(cls.Name[:i]); outer != nil {
		if outer.Ensure(); outer.Companion == cls {
			// Not a companion block's property, a static of the outer
			// class too, but not the companion object's.
			if f := c.visibleJavaField(outer, name); f != nil && !f.CompanionBlock {
				return f
			}
		}
	}
	return nil
}

// visibleJavaField returns the static field of a class named name, or
// nil if there is none the code sees: a package-private one is its
// package's. Of two that the class inherits, it returns the first, and
// staticField reports the ambiguity.
func (c *Checker) visibleJavaField(cls *types.ClassSym, name string) *types.VarSym {
	if fs := c.visibleStaticFields(cls, name); len(fs) > 0 {
		return fs[0]
	}
	return nil
}

// visibleStaticFields returns the static fields named name in the static
// scope of cls that the code sees.
func (c *Checker) visibleStaticFields(cls *types.ClassSym, name string) []*types.VarSym {
	var out []*types.VarSym
	for _, f := range staticFields(cls, name) {
		if c.visibleField(f) {
			out = append(out, f)
		}
	}
	return out
}

// staticFields returns the distinct static fields named name in the
// static scope of cls, as K2's JavaClassStaticUseSiteScope has it. A
// Kotlin class has its own only: KotlinSub.JAVA_FIELD is unresolved. A
// Java class has its own, or, if it declares none of the name, those of
// its supertypes, through Kotlin classes, of which two distinct ones are
// ambiguous: E.field, for a class E implementing two interfaces with a
// field. One field reached along two paths is one.
func staticFields(cls *types.ClassSym, name string) []*types.VarSym {
	cls.Ensure()
	if ps := cls.StaticProps[name]; len(ps) > 0 {
		return ps[:1] // a companion block's property
	}
	if f := cls.Fields[name]; f != nil {
		return []*types.VarSym{f}
	}
	if !isJavaClass(cls) {
		return nil
	}
	var out []*types.VarSym
	seen := map[*types.ClassSym]bool{}
	var walk func(s *types.ClassSym)
	walk = func(s *types.ClassSym) {
		if seen[s] {
			return
		}
		seen[s] = true
		if s.Ensure(); isJavaClass(s) {
			for _, f := range staticFields(s, name) {
				if !slices.Contains(out, f) {
					out = append(out, f)
				}
			}
			return
		}
		// A Kotlin class has no statics of its supertypes, but a Java
		// class below it sees those of the Java classes above it.
		if s.Super != nil {
			walk(s.Super)
		}
		for _, t := range s.Interfaces {
			walk(t)
		}
	}
	if cls.Super != nil {
		walk(cls.Super)
	}
	for _, t := range cls.Interfaces {
		walk(t)
	}
	return out
}

// isJavaClass reports whether cls is a Java class: one of the class path
// that Kotlin didn't compile, or of the program's Java sources.
func isJavaClass(cls *types.ClassSym) bool {
	return cls.External && !cls.FromKotlin && cls.KotlinName == "" && cls.Java == nil
}

// inheritedStatic checks a name as a static field in the scope of the
// class the code is in, or an outer one: RESULT_OK in an Activity's code.
// As in K2, that scope is the static scope of the class and of its
// superclasses, so a field of a Java interface the class implements
// directly isn't in it, but one a Java superclass inherits is. The first
// Java superclass's static scope has all those above it.
func (c *Checker) inheritedStatic(x *syntax.Ident) (types.Type, bool) {
	k := c.cls
	if k == nil && c.inCompanionExt {
		k = c.staticCls // a companion extension's: J.field in companion fun J.f()
	}
	for ; k != nil; k = k.Outer {
		for s := k; s != nil; s = s.Super {
			java := isJavaClass(s)
			if fs := c.visibleStaticFields(s, x.Name); len(fs) > 0 {
				id := &syntax.Ident{Name: s.DisplayName(), Implicit: true}
				id.P = x.P
				m := &syntax.Member{X: id, Name: x.Name}
				m.P = x.P
				x.Member = m
				t := c.staticField(m, s)
				m.SetType(t)
				return t, true
			}
			if java {
				break
			}
		}
	}
	return types.InvalidType, false
}

// staticInScope returns the class the code is in, or an outer one, with
// static methods named name, or the Java superclass of one that has them:
// Thread's currentThread() in a subclass's code. As in Kotlin, a class's
// companion comes before its superclasses' statics: it returns nil if one
// on the way has methods named name, which objectMethods finds.
func (c *Checker) staticInScope(name string) *types.ClassSym {
	companionHas := func(k *types.ClassSym) bool {
		return !k.External && k.Companion != nil && len(c.javaMethods(k.Companion, name)) > 0
	}
	for k := c.firstEnclosing(); k != nil; k = c.nextEnclosing(k) {
		if !k.External && len(k.Statics[name]) > 0 && c.blockStaticSeen(k, name) {
			return k
		}
		if isJavaClass(k) && len(javaStatics(k, name)) > 0 {
			return k // in a companion extension of Java class k
		}
		if companionHas(k) {
			return nil
		}
		// The first Java superclass, through which a public static of a
		// package-private class above it is accessible.
		var java *types.ClassSym
		for s := k.Super; s != nil; s = s.Super {
			if s.Ensure(); java == nil && isJavaClass(s) {
				java = s
			}
			if java == nil && hasBlockStatic(s.Statics[name]) && c.blockStaticSeen(s, name) {
				return s // a Kotlin superclass's companion block member
			}
			if !s.External && s.Entries != nil && len(s.Statics[name]) > 0 {
				// An enum entry's body: its enum's values(), valueOf(...)
				// and entries, before java.lang.Enum's valueOf(Class,
				// String).
				return s
			}
			if s.External && s.KotlinName == "" && len(s.Statics[name]) > 0 {
				if java != nil {
					return java
				}
				return s
			}
			if companionHas(s) {
				return nil
			}
		}
	}
	return nil
}

// ownStaticTakes reports whether this class's Java superclasses have a
// static method name that may take call x.
func (c *Checker) ownStaticTakes(name string, x *syntax.Call) bool {
	for s := c.cls; s != nil; s = s.Super {
		if s.Ensure(); s.External && s.KotlinName == "" && c.anyMayTake(s.Statics[name], x) {
			return true
		}
	}
	return false
}

// outerObjectFuns returns the functions named name, not hidden, of the
// first object in scope but this class that has any.
func (c *Checker) outerObjectFuns(name string) []*types.FunSym {
	for _, obj := range c.scopeObjects() {
		if obj == c.cls {
			continue
		}
		var fs []*types.FunSym
		for _, f := range c.accessible(obj, c.javaMethods(obj, name)) {
			if !f.Hidden {
				fs = append(fs, f)
			}
		}
		if len(fs) > 0 {
			return fs
		}
	}
	return nil
}

// localGivesWay reports whether local functions fs, named name, give way
// to the top-level functions of the name in call x: as in Kotlin, where
// each level of scope is tried in turn, fun foobar(x: String) in a block
// doesn't take foobar(MyEnum3.X), which the top level's foobar(x: MyEnum3)
// does.
func (c *Checker) localGivesWay(fs []*types.FunSym, name string, x *syntax.Call) bool {
	tops := c.topFuns(name)
	if len(tops) == 0 || !c.anyMayTake(tops, x) || hasLambda(x.Args) {
		return false
	}
	ts := c.argTypes(x)
	if !c.takeTypes(fs, x, ts) && c.takeTypes(tops, x, ts) {
		return true
	}
	// Or that can't once their type variables are inferred (see
	// inferTakes): a local fun <T : A> foo(x: T, y: T) gives way to a
	// top-level fun <T> foo(x: T, y: T) for foo(a, b) of a b that isn't
	// an A.
	return slices.ContainsFunc(fs, func(f *types.FunSym) bool { return len(f.TypeParams) > 0 }) &&
		!c.inferTakes(methodCallees(fs, nil), x, ts) && c.inferTakes(methodCallees(c.visible(tops, x), nil), x, ts)
}

// hiddenForProp reports whether x, a qualified name of class cls whose
// object is obj, names a property of the object of its qualifier
// instead, as K2 skips a hidden object (see valueObjectOf): C.A is the
// companion's const val A of class C, whose nested object A is
// deprecated with level HIDDEN. A class that is only a value through a
// hidden companion stays the class as the receiver of a dot: C.A.foo()
// is a member of class A's.
func (c *Checker) hiddenForProp(x *syntax.Member, cls, obj *types.ClassSym) bool {
	if !c.hiddenObject(cls) && (!c.hiddenObject(obj) || c.dotRecv != nil && c.dotRecv.X == syntax.Expr(x)) {
		return false
	}
	owner := c.classRef(x.X)
	if owner == nil {
		return false
	}
	o := objectOf(owner)
	return o != nil && !c.hiddenObject(o) && c.memberPropOf(o, x.Name)
}

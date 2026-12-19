package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Imports of members.
//
// import a.b.C.x imports a member of the class or object C: an enum entry
// or a Java static, which C.x names, or a property or function of an
// object, a companion too. resolveImports records it in memberImports,
// and where the name x is used, it is rewritten to C.x, as objectMember
// rewrites the members of a companion in scope. An explicit import comes
// after the members of the classes the code is in and of implicit
// receivers, and before the program's top-level declarations.
//
// import a.b.C.* imports C's enum entries, or a Java class's statics, and
// its nested classes. They come after the declarations of the file's
// package, as a package's star import does.

type memberImport struct {
	owner *types.ClassSym
	name  string // the member's own name: the import may rename it
	p     syntax.Pos
	path  string
	star  bool           // by import C.*
	imp   *syntax.Import // an explicit import's, which an ImportRecorder is told of
	funs  bool           // the import names visible functions of the package too
}

// checkMemberImports reports the member imports that name nothing. They
// are checked once the members of the program's classes are declared.
func (c *Checker) checkMemberImports() {
	for _, ci := range c.classImports {
		c.checkClassImport(ci)
	}
	for name := range c.memberImports {
		for _, mi := range c.memberImportsOf(name) {
			c.checkMemberImport(mi)
		}
	}
}

func (c *Checker) checkMemberImport(mi memberImport) {
	if !c.usable(mi.owner, mi.p) {
		return
	}
	switch {
	case mi.owner.Object && !c.importedStatic(mi) && c.inheritedPrivate(mi.owner, mi.name) != nil:
		p := c.inheritedPrivate(mi.owner, mi.name)
		c.errorf(mi.p, "INVISIBLE_REFERENCE", "cannot access '%s': it is private in '%s'", mi.name, p.Owner.DisplayName())
	case c.importedStatic(mi) || mi.owner.Object && c.objectHas(mi.owner, mi.name):
		c.recordMemberImport(mi)
	case c.objectHas(mi.owner, mi.name):
		c.errorf(mi.p, "CANNOT_BE_IMPORTED", "cannot import '%s'. Functions and properties can only be imported from packages or objects", mi.name)
	case protectedStaticField(mi.owner, mi.name):
		// Which an import may name, as kotlinc.
	case hiddenStatic(mi.owner, mi.name) || slices.ContainsFunc(staticFields(mi.owner, mi.name), func(f *types.VarSym) bool { return !f.Protected }):
		// A Java class's static the code can't see.
		c.errorf(mi.p, "INVISIBLE_REFERENCE", "cannot access '%s': it is invisible in '%s'", mi.name, mi.owner.DisplayName())
	case c.u.blockExts[mi.owner][mi.name]:
		// An extension member of a companion block, which is an error
		// itself, and which the import doesn't make callable either.
	default:
		c.errorf(mi.p, "UNRESOLVED_IMPORT", "unresolved import: %s", mi.path)
	}
}

// recordMemberImport tells an ImportRecorder the member an explicit
// import of a member names, as FIR resolves the import's last name: a
// Java class's static field or method, one it inherits too, as
// GregorianCalendar.YEAR is Calendar's, or an object's property or
// function, or a property compiled from Kotlin, by its *types.KProp. Of
// overloads, it tells the first.
func (c *Checker) recordMemberImport(mi memberImport) {
	r, ok := c.recorder().(ImportRecorder)
	if !ok || mi.imp == nil || mi.star {
		return
	}
	if f := c.staticFieldOf(mi.owner, mi.name); f != nil {
		r.MemberImport(mi.imp, f)
		return
	}
	if fs := javaStatics(mi.owner, mi.name); len(fs) > 0 {
		r.MemberImport(mi.imp, fs[0])
		return
	}
	if !mi.owner.Object {
		return
	}
	if p := c.memberProp(mi.owner, mi.name); p != nil {
		r.MemberImport(mi.imp, p)
		return
	}
	var kp *types.KProp
	mi.owner.Supertypes(func(s *types.ClassSym) bool {
		kp = s.KProps[mi.name]
		return kp == nil
	})
	if kp != nil && kp.Getter != nil {
		r.MemberImport(mi.imp, kp)
		return
	}
	if ms := c.javaMethods(mi.owner, mi.name); len(ms) > 0 {
		r.MemberImport(mi.imp, ms[0])
	}
}

// inheritedPrivate returns the private property of a supertype of cls
// that is all cls has of the name: an object doesn't inherit it, so it
// can't be imported from the object.
func (c *Checker) inheritedPrivate(cls *types.ClassSym, name string) *types.VarSym {
	p := c.userProp(cls, name)
	if p == nil || p.Owner == nil || p.Owner == cls || !propNotInherited(p, cls) || c.memberProp(cls, name) != nil ||
		len(c.javaMethods(cls, name)) > 0 || len(memberExtProps(cls, name)) > 0 || len(memberExtMethods(cls, name)) > 0 {
		return nil
	}
	return p
}

// importedStatic reports whether an imported member is a static field,
// such as an enum entry, or static methods of its class.
func (c *Checker) importedStatic(mi memberImport) bool {
	if mi.name == "entries" && mi.owner.Entries != nil && c.u.ext.kotlin {
		return true // an enum's entries, import E.entries, as staticField reads it
	}
	return c.staticFieldOf(mi.owner, mi.name) != nil || len(javaStatics(mi.owner, mi.name)) > 0
}

// objectHas reports whether a class has a member named name, which its
// instances have: a property, a method, or an extension declared in it.
func (c *Checker) objectHas(cls *types.ClassSym, name string) bool {
	if c.userProp(cls, name) != nil || len(c.javaMethods(cls, name)) > 0 ||
		len(memberExtProps(cls, name)) > 0 || len(memberExtMethods(cls, name)) > 0 {
		return true
	}
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		found = s.KProps[name] != nil
		return !found
	})
	if !found && cls.External {
		m := &syntax.Member{Name: name}
		_, found = c.javaProperty(m, cls.This())
	}
	return found
}

// importedCallable reports whether an imported member can be called by
// its name: a static method, or a method of an object.
func (c *Checker) importedCallable(mi memberImport) bool {
	if len(javaStatics(mi.owner, mi.name)) > 0 {
		return true
	}
	return mi.owner.Object && len(c.javaMethods(mi.owner, mi.name)) > 0
}

// callableImport returns the member import of a name that can be called,
// if there is one.
func (c *Checker) callableImport(name string) (memberImport, bool) {
	mi, ok := c.memberImports[name]
	if !ok || !c.importedCallable(mi) ||
		mi.star && (len(c.userFuns[name]) > 0 || len(c.funImports[name]) > 0 || len(nonExt(c.pkg.Funs[name])) > 0) {
		return memberImport{}, false
	}
	return mi, true
}

// valueImport reports whether a name is imported as a property, an enum
// entry or a static field, rather than as a function.
func (c *Checker) valueImport(name string) bool {
	mi, ok := c.memberImports[name]
	if !ok || c.importedCallable(mi) {
		return false
	}
	if mi.star {
		// The file's package's declarations come first: another file's
		// private property isn't one of them.
		_, user := c.userVars[name]
		_, file := c.fileVars[name]
		_, pkg := c.pkg.Vars[name]
		return !user && !file && !pkg
	}
	return true
}

// importedRef returns the expression C.x that an imported member's name
// stands for, unchecked.
func (c *Checker) importedRef(mi memberImport, p syntax.Pos) *syntax.Member {
	var x syntax.Expr
	if mi.owner.Object && c.staticFieldOf(mi.owner, mi.name) == nil {
		x = objectIdent(mi.owner, p)
	} else {
		id := &syntax.Ident{Name: c.fieldOwner(mi.owner, mi.name).DisplayName()}
		id.P = p
		x = id
	}
	m := &syntax.Member{X: x, Name: mi.name}
	m.P = p
	return m
}

// fieldOwner returns the class whose static field a member of cls named
// name is: a library companion's constants are fields of its outer class,
// as import Context.Companion.TERMINAL_KEY's.
func (c *Checker) fieldOwner(cls *types.ClassSym, name string) *types.ClassSym {
	if cls.External && cls.Object && javaField(cls, name) == nil {
		if i := strings.LastIndexByte(cls.Name, '$'); i >= 0 {
			if outer := c.u.ext.class(cls.Name[:i]); outer != nil {
				if outer.Ensure(); outer.Companion == cls && javaField(outer, name) != nil {
					return outer
				}
			}
		}
	}
	return cls
}

// importedMember checks a name as an imported property, enum entry or
// static field. It reports false if the name isn't one.
func (c *Checker) importedMember(x *syntax.Ident) (types.Type, bool) {
	if !c.valueImport(x.Name) {
		return types.InvalidType, false
	}
	mi := c.memberImports[x.Name]
	c.importAmbiguity(x)
	if o := mi.owner; o.Object && !o.External && o != c.cls && !slices.Contains(c.scopeObjects(), o) && c.userProp(o, mi.name) == nil && c.staticFieldOf(o, mi.name) == nil && len(memberExtProps(o, mi.name)) > 0 {
		// An extension property declared in an object, import
		// C.Companion.ext of val C.Companion.ext: the object is its
		// dispatch receiver, never its extension receiver, which only an
		// implicit receiver gives (see receiverProp).
		c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
		return types.InvalidType, true
	}
	m := c.importedRef(mi, x.P)
	x.Member = m
	return c.checkImportedRef(m, mi), true
}

// checkImportedRef checks the expression importedRef returns. A static is
// found in its class directly: the class's name may not be in scope.
func (c *Checker) checkImportedRef(m *syntax.Member, mi memberImport) types.Type {
	var t types.Type
	if id, ok := m.X.(*syntax.Ident); ok && id.Object == nil {
		if o := mi.owner; c.inPrivateClass(o) {
			// An enum entry or static of a class the code can't
			// see, as the entry of a private nested enum.
			c.invisibleMember(m.P, mi.name, o)
		}
		t = c.staticField(m, c.fieldOwner(mi.owner, mi.name))
	} else {
		t = c.member(m)
	}
	m.SetType(t)
	return t
}

// importTarget returns the target of an assignment: a name that is
// nothing else but an imported property is that property.
func (c *Checker) importTarget(x syntax.Expr) syntax.Expr {
	id, ok := x.(*syntax.Ident)
	if !ok || !c.valueImport(id.Name) {
		return x
	}
	if _, _, _, ok := c.lookupVar(id.Name); ok {
		return x
	}
	return c.importedRef(c.memberImports[id.Name], id.P)
}

// importsOnlyHidden reports whether everything an import of a package's
// name finds is another file's private declaration: kotlinc reports the
// import. Nested declarations and typealiases are checked where they are
// used.
func (c *Checker) importsOnlyHidden(user *Package, name string) bool {
	if cls, ok := user.Classes[name]; ok && !c.privateElsewhere(classifier{cls: cls}) {
		return false
	}
	if _, ok := user.Aliases[name]; ok {
		return false
	}
	if slices.ContainsFunc(user.Funs[name], c.funVisible) || slices.ContainsFunc(user.ExtProps[name], c.funVisible) {
		return false
	}
	if _, ok := user.Vars[name]; ok {
		return false
	}
	if _, ok := c.fileVars[name]; ok && user == c.pkg {
		return false
	}
	return true
}

// checkClassImport reports an import of a class of the class path that
// the file can't see: another module's private or internal class, or a
// Java class that isn't public, of another package.
func (c *Checker) checkClassImport(ci memberImport) {
	cls := ci.owner
	if !cls.External || c.file.SuppressInvisible {
		return
	}
	cls.Ensure()
	switch {
	case cls.Missing:
	case !cls.Private:
		if o := c.invisibleJavaOuter(cls); o != nil {
			// import p.Foo.Nested of a package-private p.Foo.
			c.errorf(ci.p, "INVISIBLE_REFERENCE", "cannot access '%s': it is package-private in '%s'", o.DisplayName(), o.DisplayName())
		}
	case cls.Internal && !ci.funs:
		// One that names a function of the package too isn't: an
		// internal class Source and a fun Source(i: Int), as in K2.
		c.errorf(ci.p, "INVISIBLE_REFERENCE", "cannot access '%s': it is internal in module", ci.name)
	case cls.Internal:
	case ci.path != c.file.Package:
		c.errorf(ci.p, "INVISIBLE_REFERENCE", "cannot access '%s': it is private in file", ci.name)
	}
}

// builtinFuns are the functions of package kotlin that are built into the
// compiler, with no class file of the standard library to find them in,
// which an import may still name: import kotlin.arrayOfNulls.
var builtinFuns = map[string]bool{
	"arrayOf": true, "arrayOfNulls": true, "emptyArray": true,
	"booleanArrayOf": true, "byteArrayOf": true, "charArrayOf": true, "shortArrayOf": true,
	"intArrayOf": true, "longArrayOf": true, "floatArrayOf": true, "doubleArrayOf": true,
	"enumValues": true, "enumValueOf": true,
	// Any?.toString() and String?.plus(Any?), of the built-ins' Library.kt.
	"toString": true, "plus": true,
}

// addStarMember records a member, named name, that import X.* of owner
// imports.
func (c *Checker) addStarMember(owner *types.ClassSym, imp *syntax.Import, name string) {
	mi := memberImport{owner: owner, name: name, p: imp.P, path: imp.Path + "." + name, star: true}
	if first, ok := c.memberImports[name]; !ok {
		c.memberImports[name] = mi
	} else if first.star && first.owner != owner {
		// Another class's, which importAmbiguity finds.
		c.moreMemberImports[name] = append(c.moreMemberImports[name], mi)
	}
}

// importMembers imports the members of owner that import X.* imports: a
// Java class's statics, enum entries too, after the explicit imports, or
// a program's enum's entries, and the nested classes of either.
func (c *Checker) importMembers(owner *types.ClassSym, imp *syntax.Import) {
	owner.Ensure()
	c.starOwners = append(c.starOwners, owner)
	add := func(name string) { c.addStarMember(owner, imp, name) }
	if !owner.External {
		for _, name := range owner.Entries {
			add(name)
		}
		if owner.Entries != nil { // declared with the class's members, later
			add("values")
			add("valueOf")
		}
		if d, ok := owner.Decl.(*syntax.ClassDecl); ok && owner.Object {
			// An object's members, which a star import of it, reported,
			// imports all the same, as K2 does; those it inherits once
			// its supertypes are resolved (see importInheritedStars).
			c.objectStars = append(c.objectStars, aliasStar{imp: imp, obj: owner})
			for _, m := range d.Members {
				switch m := m.(type) {
				case *syntax.FunDecl:
					add(m.Name)
				case *syntax.PropDecl:
					add(m.Name)
				}
			}
		}
		return
	}
	for name := range owner.Fields {
		add(name)
	}
	for name := range owner.Statics {
		add(name)
	}
}

// aliasStar is an import of the members of the class a typealias stands
// for: import p.Alias.*, or, with obj, of a program's object: import
// p.Obj.*.
type aliasStar struct {
	alias *types.AliasSym
	obj   *types.ClassSym
	imp   *syntax.Import
}

// importInheritedStars imports the members that the objects of star
// imports inherit, once their supertypes and signatures are resolved:
// K2's star import of an object, an error, still imports its fake
// overrides, as foo of object MyObject : MyInterface<Int> under import
// MyObject.* (requiredAnnotationWithStarFakeOverrideAsImportedArgument.kt).
// A supertype's private members are left out: they aren't the object's.
func (c *Checker) importInheritedStars() {
	for _, s := range c.objectStars {
		var names []string
		s.obj.Supertypes(func(sup *types.ClassSym) bool {
			if sup == s.obj {
				return true
			}
			for _, p := range sup.Props {
				names = append(names, p.Name)
			}
			for name, fs := range sup.Methods {
				if slices.ContainsFunc(fs, func(f *types.FunSym) bool { return !f.Private && !f.PackagePrivate }) {
					names = append(names, name)
				}
			}
			for name := range sup.KProps {
				names = append(names, name)
			}
			return true
		})
		slices.Sort(names)
		for _, name := range slices.Compact(names) {
			if c.objectHas(s.obj, name) && c.inheritedPrivate(s.obj, name) == nil {
				c.addStarMember(s.obj, s.imp, name)
			}
		}
	}
}

// importedAlias returns the program's typealias a qualified name names,
// at the top level of a package or nested in a class, or nil.
func (c *Checker) importedAlias(path string) *types.AliasSym {
	pkg, simple := "", path
	if i := strings.LastIndexByte(path, '.'); i > 0 {
		pkg, simple = path[:i], path[i+1:]
	}
	if user := c.u.Pkgs[pkg]; user != nil {
		if a := user.Aliases[simple]; a != nil {
			return a
		}
	}
	if owner := c.importOwner(pkg); owner != nil {
		return owner.Aliases[simple]
	}
	return nil
}

// resolveAliasStars imports the members of the classes that star imports
// of typealiases name, once the typealiases are resolved: import
// p.Targets.* for typealias Targets = AnnotationTarget imports its
// entries.
func (c *Checker) resolveAliasStars() {
	for _, s := range c.aliasStars {
		if owner := c.aliasClass(s.alias); owner != nil && owner.Object && !owner.External {
			c.errorf(s.imp.P, "CANNOT_ALL_UNDER_IMPORT_FROM_SINGLETON", "cannot import on demand from object '%s'", owner.DisplayName())
			c.importMembers(owner, s.imp) // all the same, as K2 does
		} else if owner != nil {
			c.importMembers(owner, s.imp)
		} else {
			c.errorf(s.imp.P, "UNRESOLVED_IMPORT", "unresolved import: %s.*", s.imp.Path)
		}
	}
}

// starObject returns the object a class's star import brings in under a
// name that names cls, a class that isn't a value, in a nearer scope:
// kotlinc looks further for a value, so C is object A.B.C under import
// A.B.* though a class C without a companion is in the file's package.
func (c *Checker) starObject(name string, cls *types.ClassSym) *types.ClassSym {
	for _, owner := range c.starOwners {
		if n := c.nestedOf(owner, name); n != nil && n != cls {
			if obj := objectOf(n); obj != nil {
				return obj
			}
		}
	}
	return nil
}

// importAmbiguity reports a name that imports of one level, the explicit
// ones or else the star imports of classes' members, give two distinct
// values: import a.JClass.foo and import b.foo, or import
// first.KtNodeTypes.* and import second.SomeEnum.* that both have SOME.
// x is the name, which resolved to one of them.
func (c *Checker) importAmbiguity(x *syntax.Ident) {
	if c.importedValues(x.Name) > 1 {
		c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is imported more than once", x.Name)
	}
}

// importedValues counts the distinct values that the imports of the
// nearest level that has any give a name.
func (c *Checker) importedValues(name string) int {
	var seen []any
	add := func(v any) {
		if v != nil && !slices.Contains(seen, v) {
			seen = append(seen, v)
		}
	}
	if v, ok := c.userVars[name]; ok {
		add(v)
	}
	for _, star := range []bool{false, true} {
		if star && len(seen) > 0 {
			break
		}
		for _, mi := range c.memberImportsOf(name) {
			if mi.star != star || c.importedCallable(mi) {
				continue
			}
			if f := c.staticFieldOf(c.fieldOwner(mi.owner, mi.name), mi.name); f != nil {
				add(f)
			} else if mi.owner.Object {
				if v := c.userProp(mi.owner, mi.name); v != nil {
					add(v)
				}
			}
		}
	}
	return len(seen)
}

// hiddenStatic reports whether Java source class cls has a static method
// or a field named name that Kotlin can't use (see types.JavaHidden), but
// for a protected one, which an import may name.
func hiddenStatic(cls *types.ClassSym, name string) bool {
	if cls.JavaHidden == nil {
		return false
	}
	return slices.ContainsFunc(cls.JavaHidden.Methods, func(f *types.FunSym) bool { return f.Static && f.Name == name }) ||
		slices.ContainsFunc(cls.JavaHidden.Fields, func(v *types.VarSym) bool { return v.Name == name && !v.Protected })
}

// protectedStaticField reports whether Java class cls has a protected
// static field named name.
func protectedStaticField(cls *types.ClassSym, name string) bool {
	isProt := func(f *types.VarSym) bool { return f.Protected && f.Name == name }
	return slices.ContainsFunc(staticFields(cls, name), isProt) || cls.JavaHidden != nil && slices.ContainsFunc(cls.JavaHidden.Fields, isProt)
}

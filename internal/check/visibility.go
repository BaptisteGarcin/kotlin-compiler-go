package check

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Visibility, as Kotlin checks it for the program's declarations. The
// class path's private and internal declarations aren't loaded (but in
// friend paths), and its protected members are marked Protected, so only
// the program's need their declarations' modifiers:
//
//   - A private member is visible in its class, the classes nested in it
//     and, for a companion object's member, the class the companion is
//     in. A private top-level declaration is visible in its file.
//   - A protected member is visible where a private one is, and in the
//     subclasses of its class (of the class a companion is in) and the
//     classes nested in them.
//   - Public and internal declarations are visible everywhere: the
//     program is one module.
//
// Lookups leave out the declarations the code can't see, so that a name
// resolves to what it would without them (an extension rather than a
// private member of the name), and fall back to them only if nothing
// else is found: then the reference is an error.

// declVisibility returns the visibility of a declaration of the program,
// and false for another (a local, a parameter, the class path's).
func declVisibility(decl any) (syntax.Visibility, bool) {
	switch d := decl.(type) {
	case *syntax.FunDecl:
		return d.Visibility, true
	case *syntax.PropDecl:
		return d.Visibility, true
	case *syntax.CtorParam:
		return d.Visibility, true
	case *syntax.ClassDecl:
		if d.Anonymous || d.Local {
			return syntax.Public, false
		}
		return d.Visibility, true
	case *syntax.TypeAliasDecl:
		return d.Visibility, true
	}
	return syntax.Public, false
}

// funVisibility returns the visibility of a function of the program,
// which an override without a visibility modifier inherits.
func funVisibility(f *types.FunSym) (syntax.Visibility, bool) {
	d, ok := f.Decl.(*syntax.FunDecl)
	if !ok {
		return syntax.Public, false
	}
	if d.AccessorOf != nil {
		// A getter has its property's visibility; a setter's is checked
		// with setterVisible.
		return propVisibility(d.AccessorOf)
	}
	if !d.Explicit && f.Inherited == types.InheritProtected {
		return syntax.Protected, true
	}
	return d.Visibility, true
}

// memberVisibility returns the visibility of any function: of the
// program's by its declaration, Public for the class path's but its
// protected members, whose private ones aren't loaded.
func memberVisibility(f *types.FunSym) syntax.Visibility {
	v, ok := funVisibility(f)
	switch {
	case ok:
		return v
	case f.Private && f.Owner != nil && !f.Owner.External && f.Name != "<init>":
		// Declared by the checker for a private property:
		// componentN() of a data class's private val.
		return syntax.Private
	case f.Protected:
		return syntax.Protected
	}
	return syntax.Public
}

// propVisibility returns the visibility of a property of the program.
func propVisibility(p *types.VarSym) (syntax.Visibility, bool) {
	v, ok := declVisibility(p.Decl)
	if !ok {
		return v, false
	}
	if p.InheritsProtected && !explicitVisibility(p) {
		return syntax.Protected, true
	}
	return v, true
}

// canSee reports whether the code being checked may use a declaration of
// the program of visibility v that is a member of owner, or top-level in
// the file whose class is file if owner is nil.
func (c *Checker) canSee(v syntax.Visibility, owner *types.ClassSym, file string) bool {
	if c.file != nil && c.file.SuppressInvisible {
		// Code under @Suppress("INVISIBLE_REFERENCE") sees everything,
		// as the class path's internal declarations.
		return true
	}
	switch v {
	case syntax.Private:
		if owner == nil {
			return file == "" || c.file == nil || file == c.file.Class()
		}
		return c.inside(owner)
	case syntax.Protected:
		return owner == nil || c.seesProtected(owner)
	}
	return true
}

// seesProtected reports whether the code may use the protected members
// of class owner: in it, a subclass or a class nested in one, or a class
// whose companion is a subclass, or, for a companion object's, the
// subclasses of the class it is in.
func (c *Checker) seesProtected(owner *types.ClassSym) bool {
	for k := c.visFirst(); k != nil; k = c.nextEnclosing(k) {
		if k == owner || owner.CompanionOf == k || k.IsSubclassOf(owner) || owner.CompanionOf != nil && k.IsSubclassOf(owner.CompanionOf) ||
			k.Companion != nil && k.Companion.IsSubclassOf(owner) {
			// The last: B's code calls the protected members its
			// companion inherits, B { companion object : A() }.
			return true
		}
	}
	return false
}

// seesOverridden reports whether the code may use a protected member
// named name of owner because it overrides one that the code sees: as
// in K2, A's code may call other.f() on other: B, B overriding A's
// protected f.
func (c *Checker) seesOverridden(owner *types.ClassSym, name string, fun bool) bool {
	found := false
	owner.Supertypes(func(s *types.ClassSym) bool {
		if s != owner && (fun && len(s.Methods[name]) > 0 || !fun && (s.Prop(name) != nil || s.KProps[name] != nil)) {
			found = c.seesProtected(s)
		}
		return !found
	})
	return found
}

// visFirst returns the innermost class the code is in, as
// firstEnclosing, or in the declaration phase, the class whose
// signatures or supertypes are being resolved.
func (c *Checker) visFirst() *types.ClassSym {
	if k := c.firstEnclosing(); k != nil {
		return k
	}
	if c.supersOf != nil {
		return c.supersOf
	}
	return c.lookupCls
}

// inside reports whether the code is in class cls or a class nested in
// it, or, for a companion object, in the class it is the companion of.
func (c *Checker) inside(cls *types.ClassSym) bool {
	for k := c.visFirst(); k != nil; k = c.nextEnclosing(k) {
		if k == cls || cls.CompanionOf == k {
			return true
		}
	}
	return false
}

// funVisible reports whether the code may call function f: one of the
// program's by its visibility, a protected one of the class path's in
// subclasses of its class.
func (c *Checker) funVisible(f *types.FunSym) bool {
	if o := f.Owner; c.inPrivateClass(o) || o != nil && o.CompanionOf != nil && !o.External && !c.classVisible(o) {
		// A member of a private companion object, outside its class,
		// or of a private class of the program the code can't see, as
		// bar of another file's private class A, through a value of its
		// type that a function exposes.
		return false
	}
	if f.PackagePrivate {
		return c.samePackage(f.Owner)
	}
	if f.Protected && c.javaPackage(f.Owner) {
		return true
	}
	v := memberVisibility(f)
	if v == syntax.Public {
		return true
	}
	if c.canSee(v, f.Owner, f.Facade) {
		return true
	}
	return v == syntax.Protected && c.seesOverridden(f.Owner, f.Name, true)
}

// notInherited reports whether f is a private member of a supertype of
// class on, which on doesn't inherit: b.prv() for B : A, in A's code,
// doesn't call A's private prv, and in an object : A() in A, prv() is
// this@A.prv().
func notInherited(f *types.FunSym, on *types.ClassSym) bool {
	if on == nil || f.Owner == nil || f.Owner == on || f.Owner.External {
		return false
	}
	return memberVisibility(f) == syntax.Private
}

// declaredClass returns, for a variable x smart-cast to class cls, the
// class of its declared type, whose members it has too, or nil. As in
// K2, in A's code, a: A smart-cast to B has A's private members, but a:
// Any smart-cast to A, then B, doesn't.
func (c *Checker) declaredClass(x syntax.Expr, cls *types.ClassSym) *types.ClassSym {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Sym == nil {
		return nil
	}
	if d := c.classOf(id.Sym.Type.NonNull()); d != cls {
		return d
	}
	return nil
}

// propNotInherited is notInherited for a property.
func propNotInherited(p *types.VarSym, on *types.ClassSym) bool {
	if on == nil || p.Owner == nil || p.Owner == on || p.Owner.External {
		return false
	}
	v, ok := propVisibility(p)
	return ok && v == syntax.Private
}

// propVisible reports whether the code may read property p.
func (c *Checker) propVisible(p *types.VarSym) bool {
	if c.inPrivateClass(p.Owner) {
		return false // see funVisible
	}
	if p.PackagePrivate {
		// A Java field of package visibility, which its subclasses in
		// other packages don't see either.
		return c.samePackage(p.Owner)
	}
	if p.Protected && c.javaPackage(p.Owner) {
		return true
	}
	v, ok := propVisibility(p)
	if !ok {
		if !p.Protected {
			return true
		}
		v = syntax.Protected
	}
	if c.canSee(v, p.Owner, p.Facade) {
		return true
	}
	return v == syntax.Protected && c.seesOverridden(p.Owner, p.Name, false)
}

// setterVisible reports whether the code may assign property p: its
// setter's visibility, private set, is at most the property's.
func (c *Checker) setterVisible(p *types.VarSym) bool {
	if !c.propVisible(p) {
		return false
	}
	v := setterVis(p)
	return v == syntax.Public || c.canSee(v, p.Owner, p.FieldClass())
}

// setterVis returns the visibility of the setter of a property of the
// program: its modifier's, or, for an override without modifiers on it
// or its setter, the overridden setter's, as B5's set of override var
// attribute for A5's open var attribute protected set.
func setterVis(p *types.VarSym) syntax.Visibility {
	return setterVis1(p, 0)
}

func setterVis1(p *types.VarSym, depth int) syntax.Visibility {
	d, ok := p.Decl.(*syntax.PropDecl)
	if !ok || d.SetterVis != syntax.Public || d.SetterVisP.Line > 0 || !d.Override || explicitVisibility(p) || p.Owner == nil || depth > 20 {
		if ok {
			return d.SetterVis
		}
		return syntax.Public
	}
	v := syntax.Public
	p.Owner.Supertypes(func(s *types.ClassSym) bool {
		if s == p.Owner || s.External {
			return true
		}
		if q := s.Prop(p.Name); q != nil && q != p && q.Mutable {
			v = setterVis1(q, depth+1)
			return false
		}
		return true
	})
	return v
}

// classVisible reports whether the code may name class cls, and the
// classes it is nested in: Private.Public isn't visible outside the file
// of private class Private.
func (c *Checker) classVisible(cls *types.ClassSym) bool {
	return c.invisibleOuter(cls) == nil
}

// invisibleOuter returns cls, or the class it is nested in, that the code
// can't see, or nil.
func (c *Checker) invisibleOuter(cls *types.ClassSym) *types.ClassSym {
	if cls != nil && cls.External {
		if o := c.protectedOuter(cls); o != nil && !c.samePackage(cls) && !c.seesProtected(o) &&
			!(c.file != nil && c.file.SuppressInvisible) {
			return cls
		}
		return nil
	}
	for k := cls; k != nil && !k.External; k = k.Outer {
		v, ok := declVisibility(k.Decl)
		if !ok {
			return nil // a local class
		}
		if k.Outer == nil && !c.canSee(v, nil, k.File) || k.Outer != nil && !c.canSee(v, k.Outer, "") {
			return k
		}
	}
	return nil
}

// visibilityOf describes where a declaration of visibility v, a member
// of owner or top-level, is visible, for messages.
func visibilityOf(v syntax.Visibility, owner *types.ClassSym) string {
	what := "private"
	if v == syntax.Protected {
		what = "protected"
	}
	if owner == nil {
		return what + " in file"
	}
	return what + " in '" + owner.DisplayName() + "'"
}

// invisibleFun reports a call of a function the code can't see.
func (c *Checker) invisibleFun(p syntax.Pos, f *types.FunSym) {
	if o := f.Owner; o != nil && o.CompanionOf != nil && !o.External && !c.classVisible(o) {
		c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is a member of a private companion object of '%s'", f.Name, o.CompanionOf.DisplayName())
		return
	}
	if c.inPrivateClass(f.Owner) {
		c.invisibleMember(p, f.Name, f.Owner)
		return
	}
	if f.PackagePrivate && f.Owner != nil {
		c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is package-private in '%s'", f.Name, f.Owner.DisplayName())
		return
	}
	c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s", f.Name, visibilityOf(memberVisibility(f), f.Owner))
}

// invisibleProp reports a use of a property the code can't see.
func (c *Checker) invisibleProp(p syntax.Pos, v *types.VarSym) {
	if c.inPrivateClass(v.Owner) {
		c.invisibleMember(p, v.Name, v.Owner)
		return
	}
	vis, ok := propVisibility(v)
	if !ok {
		vis = syntax.Protected
	}
	if !ok && v.PackagePrivate {
		c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is package-private in '%s'", v.Name, v.Owner.DisplayName())
		return
	}
	c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s", v.Name, visibilityOf(vis, v.Owner))
}

// redeclaredInvisible reports whether property p is one of several of
// its class's of the name, conflicting declarations none of which the
// code can see: K2 reports neither as invisible (invokeOnRedeclaredProperty.kt).
func (c *Checker) redeclaredInvisible(p *types.VarSym) bool {
	if p.Owner == nil || p.Owner.External {
		return false
	}
	n := 0
	for _, q := range p.Owner.Props {
		if q.Name == p.Name {
			if c.propVisible(q) {
				return false
			}
			n++
		}
	}
	return n > 1
}

// invisibleMemberProp checks x.Name, which no property of x.X's type rt
// that the code can see takes, as the one it can't see, if rt's class has
// one, as K2 does: the INVISIBLE_REFERENCE of a supertype's private
// property, a Java field the code can't see, or a Java property whose
// getter it can't see, not UNRESOLVED_REFERENCE.
//
// Not in a file that suppresses INVISIBLE_REFERENCE, which would let
// through what kc can't compile.
func (c *Checker) invisibleMemberProp(x *syntax.Member, rt types.Type) (types.Type, bool) {
	cls := c.classOf(rt)
	if cls == nil || c.file.SuppressInvisible {
		return types.Type{}, false
	}
	if p := c.userProp1(cls, x.Name, false); p != nil && (!c.propVisible(p) || propNotInherited(p, cls) || p.Owner != nil && p.Owner.External && !c.visibleField(p)) {
		ensureVar(p)
		x.Prop = p
		c.invisibleProp(x.P, p)
		return c.memberSubst(rt, p.Owner).Apply(p.Type), true
	}
	if f := hiddenField(cls, x.Name); f != nil {
		what := "private"
		if f.PackagePrivate {
			what = "package-private"
		}
		c.errorf(x.P, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s in '%s'", x.Name, what, f.Owner.DisplayName())
		x.Prop = f
		return c.memberSubst(rt, f.Owner).Apply(f.Type), true
	}
	if g := hiddenGetter(cls, x.Name); g != nil {
		// javaClass.somethingPrivate of a private getSomethingPrivate():
		// K2's synthetic property, which the code can't see.
		what := "private"
		if g.PackagePrivate {
			what = "package-private"
		}
		c.errorf(x.P, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s in '%s'", x.Name, what, g.Owner.DisplayName())
		return types.InvalidType, true
	}
	n := len(c.errs)
	if t, ok := c.javaProperty1(x, rt, true); ok && x.Getter != nil {
		if len(c.errs) == n {
			c.invisibleFun(x.P, x.Getter)
		}
		return t, true
	}
	x.Getter, x.Setter = nil, nil
	c.errs = c.errs[:n]
	if c.unseenMember(x.P, cls, "prop", x.Name) {
		return types.InvalidType, true
	}
	return types.Type{}, false
}

// invisibleThisProp reports the name x, which nothing the code can see
// declares, if the supertypes of this's class declare properties of the
// name it can't see, as K2 does: INVISIBLE_REFERENCE for one, as a
// superclass's private property, and NONE_APPLICABLE for several. Or if
// a supertype's companion it can't see declares one: INVISIBLE_REFERENCE
// of the companion.
func (c *Checker) invisibleThisProp(x *syntax.Ident) bool {
	if c.this == nil || c.file.SuppressInvisible {
		return false
	}
	cls := c.classOf(c.this.Type)
	if cls == nil {
		return false
	}
	var ps []*types.VarSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s != cls && !s.External {
			if p := s.Prop(x.Name); p != nil && !slices.Contains(ps, p) && !c.propVisible(p) {
				ps = append(ps, p)
			}
		}
		return true
	})
	switch len(ps) {
	case 0:
		// A property of a supertype's companion the code can't see, as
		// a private one: the companion is what K2 reports.
		var comp *types.ClassSym
		cls.Supertypes(func(s *types.ClassSym) bool {
			if k := s.Companion; s != cls && k != nil && !k.External && k.Prop(x.Name) != nil && !c.classVisible(k) {
				comp = k
			}
			return comp == nil
		})
		if comp == nil {
			return false
		}
		n := len(c.errs)
		if c.checkClassVisible(comp, x.P); len(c.errs) == n {
			return false
		}
	case 1:
		c.invisibleProp(x.P, ps[0])
	default:
		c.errorf(x.P, "NONE_APPLICABLE", "none of the following candidates is applicable: the %d properties '%s' of the supertypes are invisible", len(ps), x.Name)
	}
	return true
}

// invisibleStarStatic reports the name x, which nothing the code can see
// declares, if a Java source class whose members a star import brings,
// import J.*, has a static field of the name the code can't see, as K2
// does: INVISIBLE_REFERENCE.
func (c *Checker) invisibleStarStatic(x *syntax.Ident) bool {
	if c.file.SuppressInvisible {
		return false
	}
	for _, owner := range c.starOwners {
		if owner.JavaHidden == nil {
			continue
		}
		for _, f := range owner.JavaHidden.Fields {
			if f.Kind == types.Static && f.Name == x.Name {
				what := "private"
				if f.PackagePrivate {
					what = "package-private"
				}
				c.errorf(x.P, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s in '%s'", x.Name, what, owner.DisplayName())
				return true
			}
		}
	}
	return false
}

// hiddenGetter returns the getter of a Java source class's property
// name, a method of cls or a superclass that Kotlin can't use
// (types.JavaHidden), or nil.
func hiddenGetter(cls *types.ClassSym, name string) *types.FunSym {
	if r, _ := utf8.DecodeRuneInString(name); !unicode.IsLower(r) {
		return nil
	}
	getter := types.GetterName(name)
	for s := cls; s != nil; s = s.Super {
		if s.JavaHidden == nil {
			continue
		}
		for _, f := range s.JavaHidden.Methods {
			if !f.Static && f.Name == getter && len(f.Params) == 0 && len(f.TypeParams) == 0 {
				return f
			}
		}
	}
	return nil
}

// hiddenField returns the instance field name of a Java source class,
// cls or a superclass of it, that Kotlin can't use (types.JavaHidden), or
// nil.
func hiddenField(cls *types.ClassSym, name string) *types.VarSym {
	for s := cls; s != nil; s = s.Super {
		if h := s.JavaHidden; h != nil {
			for _, f := range h.Fields {
				if f.Name == name && f.Kind == types.Prop {
					return f
				}
			}
		}
	}
	return nil
}

// unseenTop reports the use of name, of a function if fun is set and
// else of a property, as a private or internal top-level declaration of
// a library package that the file star-imports, if it is one, unless the
// file suppresses INVISIBLE_REFERENCE (see invisibleMemberProp). Not of
// the default imports: kotlinc's tests without WITH_STDLIB have a
// standard library without most of those kc has.
func (c *Checker) unseenTop(p syntax.Pos, name string, fun bool) bool {
	if !c.u.ext.kotlin || c.file.SuppressInvisible {
		return false
	}
	for _, r := range c.starPkgs() {
		if c.renamedAway(r.name, name) {
			continue
		}
		if found, internal := c.u.ext.pkgUnseen(r, name, fun); found {
			what := "private"
			if internal {
				what = "internal"
			}
			c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s in file", name, what)
			return true
		}
	}
	return false
}

// unseenMember reports the use of name, of kind "fun" or "prop", as a
// private or internal member of another module's class, cls or a
// supertype of it, if it is one (types.ClassSym.Unseen), unless the file
// suppresses INVISIBLE_REFERENCE (see invisibleMemberProp).
func (c *Checker) unseenMember(p syntax.Pos, cls *types.ClassSym, kind, name string) bool {
	if cls == nil || c.file.SuppressInvisible {
		return false
	}
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		s.Ensure()
		internal, ok := s.Unseen[kind+" "+name]
		if !ok {
			return true
		}
		what := "private"
		if internal {
			what = "internal"
		}
		c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s in '%s'", name, what, s.DisplayName())
		found = true
		return false
	})
	return found
}

// invisibleSetter reports an assignment of a property whose setter the
// code can't see.
func (c *Checker) invisibleSetter(p syntax.Pos, v *types.VarSym) {
	vis := setterVis(v)
	c.errorf(p, "INVISIBLE_SETTER", invisibleSetterMsg+"'%s': the setter is %s", v.Name, visibilityOf(vis, v.Owner))
}

// invisibleSetterMsg begins invisibleSetter's message.
const invisibleSetterMsg = "cannot assign to "

// checkClassVisible reports a use of a class of the program that the
// code can't see.
func (c *Checker) checkClassVisible(cls *types.ClassSym, p syntax.Pos) {
	if k := c.invisibleOuter(cls); k != nil {
		if k.External {
			c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is protected in '%s'", k.DisplayName(), c.protectedOuter(k).DisplayName())
			return
		}
		v, _ := declVisibility(k.Decl)
		c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s", k.DisplayName(), visibilityOf(v, k.Outer))
	}
}

// checkAliasVisible reports a use of a typealias of the program that the
// code can't see.
func (c *Checker) checkAliasVisible(a *types.AliasSym, p syntax.Pos) {
	if v, ok := declVisibility(a.Decl); ok && !c.canSee(v, a.Outer, c.aliasFileClass(a)) {
		c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s", a.Name, visibilityOf(v, a.Outer))
	}
}

// hiddenQualifiedAlias reports whether qualified name m names a
// typealias of the program that the code can't see.
func (c *Checker) hiddenQualifiedAlias(m *syntax.Member) bool {
	a := c.qualifiedAlias(m)
	if a == nil || a.Decl == nil {
		return false
	}
	v, ok := declVisibility(a.Decl)
	return ok && !c.canSee(v, a.Outer, c.aliasFileClass(a))
}

// aliasFileClass returns the class of the file that declares typealias a.
func (c *Checker) aliasFileClass(a *types.AliasSym) string {
	if f := c.u.aliasFile[a]; f != nil {
		return f.file.Class()
	}
	return ""
}

// privateElsewhere reports whether k is a private top-level class or
// typealias of another file, which a simple name finds only if nothing
// else is found: then its use is an error.
func (c *Checker) privateElsewhere(k classifier) bool {
	if k.cls != nil {
		v, ok := declVisibility(k.cls.Decl)
		return ok && v == syntax.Private && k.cls.Outer == nil && !c.canSee(v, nil, k.cls.File)
	}
	v, ok := declVisibility(k.alias.Decl)
	return ok && v == syntax.Private && k.alias.Outer == nil && !c.canSee(v, nil, c.aliasFileClass(k.alias))
}

// checkPrivateToThis reports a use of a member of owner named name that
// is private to this on a receiver other than this: on another instance
// of its class, or on a lambda's receiver. x is the receiver, or nil for
// the implicit this of the class the code is in.
func (c *Checker) checkPrivateToThis(x syntax.Expr, name string, owner *types.ClassSym, p syntax.Pos) {
	switch x := x.(type) {
	case nil:
		return
	case *syntax.This:
		if c.classThis(x) {
			return
		}
	case *syntax.Ident:
		if slices.Contains(c.thisRefs, x.Sym) {
			return // the receiver of this::p
		}
	}
	if c.file.SuppressInvisible {
		return
	}
	c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s'%s'", name, privateToThisMsg, owner.DisplayName())
}

// privateToThisMsg is in checkPrivateToThis's message.
const privateToThisMsg = "private to this in "

// classThis reports whether this, checked, is the instance of the class
// the code is in or of an enclosing class, not a lambda's receiver.
func (c *Checker) classThis(x *syntax.This) bool {
	if x.Recv == nil {
		return true
	}
	r := c.receiverFor(x)
	return r != nil && r.class
}

// isEnumEntry reports whether name is an entry of enum class cls of the
// class path. An entry with a body has a class of its own, Foo$FOO, which
// isn't public, and which the name doesn't name: Foo.FOO is the entry.
func isEnumEntry(cls *types.ClassSym, name string) bool {
	cls.Ensure()
	return cls.Entries != nil && slices.Contains(cls.Entries, name)
}

// annotationScope returns the class whose nested classifiers the
// arguments of an annotation of a declaration in class owner see:
// @Ann(Nested::class) on a member or the constructor of Outer names
// Outer.Nested. A class's own annotations are outside it: they see its
// outer class's.
func annotationScope(owner, lookup *types.ClassSym, site annotSite) *types.ClassSym {
	if owner != nil && site.kind == siteClass {
		return owner.Outer
	}
	if owner != nil {
		return owner
	}
	return lookup
}

// annotationStatics returns the class whose companion members the
// arguments of annotations on site in class owner see. As with K2, a
// class's own annotations are outside it: they see its outer class's, and a
// companion's annotations not its own members.
func annotationStatics(owner *types.ClassSym, site annotSite) *types.ClassSym {
	if owner == nil || site.kind != siteClass {
		return owner
	}
	if o := owner.Outer; o != nil && o.Companion == owner {
		return o.Outer
	}
	return owner.Outer
}

// annotationThis returns the class whose instance is this in the
// arguments of annotations on site in class owner, or nil: as with
// kotlinc, those of a member or its parameters see the class's instance
// members, and those of an inner class its outer class's, as do those of
// its supertypes and its constructors' header (the constructor and its
// parameters), which don't see the class's own. Those of other types are
// left out: owner is only the class the type was first resolved in.
func annotationThis(owner *types.ClassSym, site annotSite) *types.ClassSym {
	if owner == nil {
		return nil
	}
	if site.header {
		if owner.Inner {
			return owner.Outer
		}
		return nil
	}
	switch site.kind {
	case siteClass:
		if owner.Inner {
			return owner.Outer
		}
	case siteFun, siteProp, siteCtorProp, siteParam, siteCtor, siteEnumEntry, siteInit:
		return owner
	case siteType, siteTypealias:
		if site.outerThis {
			return owner
		}
	}
	return nil
}

// protectedVia reports whether the code may use a protected member of
// owner on receiver x, by Kotlin's rule for protected members (Java's
// too): on an explicit receiver, the member is visible in a subclass K
// of owner only if the receiver is a K. Inside User : BaseClass,
// tree.ui of tree: BaseClass reads a field User can't, but this.ui
// can. The rule doesn't apply in owner's own package for a Java class,
// to a companion object's members, nor on this or super.
func (c *Checker) protectedVia(owner *types.ClassSym, x syntax.Expr) bool {
	return c.protectedVia1(owner, nil, x)
}

// callableOn drops the protected members of fs that the code can't call
// on receiver x (see protectedVia), so that the call resolves to another
// overload, as kotlinc's: a.foo(d, d) of a: A in a subclass of A calls
// A's public foo, not a more specific protected one.
func (c *Checker) callableOn(fs []*types.FunSym, x syntax.Expr) []*types.FunSym {
	for i, f := range fs {
		if protectedFun(f) && !c.protectedVia1(f.Owner, f, x) {
			out := slices.Clone(fs[:i])
			for _, g := range fs[i+1:] {
				if !protectedFun(g) || c.protectedVia1(g.Owner, g, x) {
					out = append(out, g)
				}
			}
			return out
		}
	}
	return fs
}

// protectedVia1 is protectedVia for function f, or a property if f is
// nil.
func (c *Checker) protectedVia1(owner *types.ClassSym, f *types.FunSym, x syntax.Expr) bool {
	if owner == nil || owner.CompanionOf != nil || owner.Object || c.javaPackage(owner) ||
		c.file != nil && c.file.SuppressInvisible {
		return true
	}
	switch x := x.(type) {
	case nil, *syntax.This, *syntax.Super:
		return true
	default:
		t := x.Type()
		if t.K == types.Invalid || t.IsIntersection() {
			return true
		}
		rc := c.classOf(t.NonNull())
		// As in K2, an override of a member the code sees is visible on
		// the override's class only through a smart cast from a type
		// whose member the code sees, which K2 falls back to:
		// other.kind() of other: Shape smart-cast to Square, in Shape's
		// code, but not x.kind() of x: Square, nor of x: Any smart-cast
		// to Square. Java's rule is by package, not by the override.
		via := c.castFromClass(x)
		if isJavaClass(owner) {
			via = rc
		}
		return c.protectedViaClass(owner, f, rc, via)
	}
}

// castFromClass returns, for a variable x whose smart cast changes its
// class, the class of its declared type, and nil otherwise.
func (c *Checker) castFromClass(x syntax.Expr) *types.ClassSym {
	switch x := x.(type) {
	case *syntax.Ident:
		if x.Cast && x.Sym != nil {
			return c.classOf(x.Sym.Type.NonNull())
		}
	case *syntax.Member:
		if x.Cast && x.Prop != nil {
			return c.classOf(x.Prop.Type.NonNull())
		}
	}
	return nil
}

// protectedViaClass is protectedVia1 for a receiver of class rc, nil if
// it isn't known. A member of owner that overrides one the code sees is
// visible too if the receiver's class is also via, nil for none: the
// class of the type a smart cast is from.
func (c *Checker) protectedViaClass(owner *types.ClassSym, f *types.FunSym, rc, via *types.ClassSym) bool {
	if rc == nil {
		return true
	}
	for k := c.visFirst(); k != nil; k = c.nextEnclosing(k) {
		if (k == owner || k.IsSubclassOf(owner) || via != nil && (via == k || via.IsSubclassOf(k)) && owner.IsSubclassOf(k) && c.declaresOverridden(k, f)) && (rc == k || rc.IsSubclassOf(k)) {
			return true
		}
		if k.Companion != nil && k.Companion.IsSubclassOf(owner) && (rc == k.Companion || rc.IsSubclassOf(k.Companion)) {
			return true
		}
	}
	return false
}

// protectedSetterVia reports whether the code may assign property p,
// whose setter is protected, on receiver x, by the rule of protectedVia.
// As kotlinc's, it goes by the declared type of a smart cast x, if it's
// not nullable: x.y = 1 in if (x is Derived) is an error for x: Base,
// but not for x: Base?.
func (c *Checker) protectedSetterVia(p *types.VarSym, x syntax.Expr) bool {
	if !c.protectedVia(p.Owner, x) {
		return false
	}
	if x == nil {
		return true
	}
	if d, ok := c.smartCastFrom(x, x.Type()); ok && !d.N && p.Owner != nil && p.Owner.CompanionOf == nil && !p.Owner.Object && !c.javaPackage(p.Owner) {
		dc := c.classOf(d.NonNull())
		return c.protectedViaClass(p.Owner, nil, dc, dc)
	}
	return true
}

// strictProtectedVia reports whether the code may use a protected member
// of owner on a receiver of class rc by Kotlin's rule alone (see
// protectedVia), without the allowance of a member that overrides one
// the code sees: in a subclass K of owner, or a class nested in one,
// whose receiver is a K.
func (c *Checker) strictProtectedVia(owner, rc *types.ClassSym) bool {
	for k := c.visFirst(); k != nil; k = c.nextEnclosing(k) {
		if (k == owner || k.IsSubclassOf(owner)) && (rc == k || rc.IsSubclassOf(k)) {
			return true
		}
	}
	return false
}

// protectedFun reports whether f is a protected instance member, which
// protectedVia checks the receiver of.
// protectedGetter reports a read of a Java class's synthetic property x
// whose getter is protected and isn't visible on x's receiver, as an
// explicit call of the getter is: s.name, for a protected getName, in a
// subclass of s's class, but not on its own instances. x isn't an
// assignment's target, whose setter javaSetterVisible checks.
func (c *Checker) protectedGetter(x *syntax.Member) {
	g := x.Getter
	if g == nil || c.assignTarget == x || g.Owner == nil || !g.Owner.External || !protectedFun(g) || c.protectedVia1(g.Owner, g, x.X) {
		return
	}
	c.invisibleFun(x.P, g)
}

func protectedFun(f *types.FunSym) bool {
	return !f.Static && !f.Ext && f.Owner != nil && memberVisibility(f) == syntax.Protected
}

// protectedMember is protectedFun for a property or a Java field.
func protectedMember(p *types.VarSym) bool {
	if p.Owner == nil || p.Kind != types.Prop {
		return false
	}
	v, ok := propVisibility(p)
	return ok && v == syntax.Protected || !ok && p.Protected
}

// javaSetterVisible reports whether the code may call setter, the setter
// of a Java synthetic property, on receiver x: J().x = 1 in a subclass
// of J doesn't call J's protected setX.
func (c *Checker) javaSetterVisible(setter *types.FunSym, x syntax.Expr) bool {
	if setter.Ext || setter.Owner == nil || !setter.Owner.External {
		return true
	}
	return c.funVisible(setter) && (!protectedFun(setter) || c.protectedVia(setter.Owner, x))
}

// hiddenSetter returns the class of the setter of the property x
// reads through getter x.Getter, if the code can't call it, and the
// setter's visibility: a Java class's private setFoo(String) of getFoo(),
// or another module's var with an internal set, which leave x a val to
// the code. It returns nil if the property has no such setter.
func (c *Checker) hiddenSetter(x *syntax.Member) (*types.ClassSym, string) {
	g := x.Getter
	if g.Ext || g.Owner == nil || !g.Owner.External {
		return nil, ""
	}
	if g.Owner.KProps != nil {
		if kp := g.Owner.KProps[x.Name]; kp != nil {
			for q := range kpropAlts(kp) {
				if q.Getter == g && q.HiddenSetter != "" {
					return g.Owner, q.HiddenSetter
				}
			}
		}
		return nil, ""
	}
	if g.Owner.KotlinName != "" {
		return nil, ""
	}
	name := ""
	switch {
	case strings.HasPrefix(g.Name, "get"):
		name = "set" + g.Name[3:]
	case strings.HasPrefix(g.Name, "is"):
		name = "set" + g.Name[2:]
	default:
		return nil, ""
	}
	cls := c.classOf(x.X.Type().NonNull())
	if cls == nil {
		return nil, ""
	}
	fits := func(f *types.FunSym) bool {
		return f.Name == name && !f.Static && len(f.Params) == 1 && len(f.TypeParams) == 0
	}
	what := func(f *types.FunSym) string {
		switch {
		case f.Private:
			return "private"
		case f.Protected:
			return "protected"
		}
		return "package-private"
	}
	for _, f := range c.javaMethods(cls, name) {
		if fits(f) && !c.funVisible(f) {
			return f.Owner, what(f)
		}
	}
	for s := cls; s != nil; s = s.Super {
		if h := s.JavaHidden; h != nil {
			for _, f := range h.Methods {
				if fits(f) {
					return f.Owner, what(f)
				}
			}
		}
	}
	return nil, ""
}

// protectedOuter returns, for a protected nested Java class, the class
// it is nested in, and nil for another class.
func (c *Checker) protectedOuter(cls *types.ClassSym) *types.ClassSym {
	if !cls.ProtectedNested {
		return nil
	}
	if cls.Outer != nil {
		return cls.Outer
	}
	i := strings.LastIndexByte(cls.Name, '$')
	if i < 0 {
		return nil
	}
	return c.u.ext.class(cls.Name[:i])
}

// companionProtected reports a use of a protected member of the
// companion object of class A, not @JvmStatic, in a subclass of A
// outside A, which the JVM forbids: the member is an instance member
// of A.Companion, which the subclass isn't. Of a generic A, it is a
// warning until Kotlin 2.6 (ReportSubclassCantCallCompanionProtectedNonStaticWithGenerics),
// as kotlinc's check was of the subclass's type being a subtype of A's
// own, A<T>, which no subclass's is.
func (c *Checker) companionProtected(owner *types.ClassSym, name string, jvmStatic bool, p syntax.Pos) {
	if owner == nil || owner.External || owner.CompanionOf == nil || jvmStatic || c.inside(owner.CompanionOf) {
		return
	}
	for k := c.visFirst(); k != nil; k = c.nextEnclosing(k) {
		if k.IsSubclassOf(owner) {
			return // the companion's own subclass, which sees it as its own
		}
	}
	if len(owner.CompanionOf.TypeParams) > 0 {
		c.warnf(p, "SUBCLASS_CANT_CALL_COMPANION_PROTECTED_NON_STATIC_WARNING", "Using protected members that are not '@JvmStatic' in the superclass companion is not yet supported. This will become an error in language version 2.6. See: https://youtrack.jetbrains.com/issue/KTLC-412")
		return
	}
	c.errorf(p, "SUBCLASS_CANT_CALL_COMPANION_PROTECTED_NON_STATIC", "using non-JVM static members protected in the superclass companion is unsupported yet: '%s'", name)
}

// companionProtectedFun is companionProtected for a call of f.
func (c *Checker) companionProtectedFun(f *types.FunSym, p syntax.Pos) {
	if f.Owner == nil || f.Owner.CompanionOf == nil || memberVisibility(f) != syntax.Protected {
		return
	}
	d, _ := f.Decl.(*syntax.FunDecl)
	c.companionProtected(f.Owner, f.Name, d == nil || d.Find("", "JvmStatic") != nil, p)
}

// companionProtectedProp is companionProtected for a use of property v.
func (c *Checker) companionProtectedProp(v *types.VarSym, p syntax.Pos) {
	if v.Owner == nil || v.Owner.CompanionOf == nil || v.Kind != types.Prop || !protectedProp(v) {
		return
	}
	c.companionProtected(v.Owner, v.Name, v.StaticGetter || v.JvmField || v.Const, p)
}

// companionProtectedSetter is companionProtected for an assignment of
// property v, whose setter is protected.
func (c *Checker) companionProtectedSetter(v *types.VarSym, p syntax.Pos) {
	if v.Owner == nil || v.Owner.CompanionOf == nil || v.Kind != types.Prop || protectedProp(v) || setterVis(v) != syntax.Protected {
		return // a protected property's use is reported as such
	}
	c.companionProtected(v.Owner, v.Name, v.StaticSetter || v.JvmField, p)
}

// declaresOverridden reports whether class k declares a member that f, a
// member of a subclass of k, overrides: A's code may call b.f() on b: B
// for B's override of A's protected f, but not that of a member A
// inherits. A property (nil f) is assumed to.
func (c *Checker) declaresOverridden(k *types.ClassSym, f *types.FunSym) bool {
	if f == nil {
		return true
	}
	for _, g := range k.Methods[f.Name] {
		if g.Owner == k && c.sameParams(f.Owner.This(), f, g) {
			return true
		}
	}
	return false
}

// invisibleMember reports a use of member name of class owner, which the
// code can't see, or a class it is nested in.
func (c *Checker) invisibleMember(p syntax.Pos, name string, owner *types.ClassSym) {
	k := c.invisibleOuter(owner)
	v, _ := declVisibility(k.Decl)
	c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is a member of '%s', which is %s", name, owner.DisplayName(), visibilityOf(v, k.Outer))
}

// inPrivateClass reports whether cls is a class of the program that the
// code can't see, or a class it is nested in: a private companion
// object's, another file's private class's, or a protected nested class
// outside its outer class's subclasses, except in a subclass of cls,
// which inherits the member, as K2 has it.
func (c *Checker) inPrivateClass(cls *types.ClassSym) bool {
	if cls == nil || cls.External {
		return false
	}
	k := c.invisibleOuter(cls)
	if k == nil {
		return false
	}
	if v, _ := declVisibility(k.Decl); v == syntax.Protected {
		return !c.seesProtected(cls)
	}
	return true
}

// onlyInvisibleMember returns a member function fn.Name of the non-null
// type of t, the type of receiver fn.X, if the code can see none of them
// on it and no extension takes the name; else nil.
func (c *Checker) onlyInvisibleMember(fn *syntax.Member, t types.Type) *types.FunSym {
	cls := c.classOf(t.NonNull())
	if cls == nil || len(c.extCallees(fn.Name, t.NonNull())) > 0 {
		return nil
	}
	cls.Ensure()
	ms := c.javaMethods(cls, fn.Name)
	if len(ms) == 0 || slices.ContainsFunc(ms, func(f *types.FunSym) bool {
		return c.funVisible(f) && (!protectedFun(f) || c.protectedVia1(f.Owner, f, fn.X))
	}) {
		return nil
	}
	return ms[0]
}

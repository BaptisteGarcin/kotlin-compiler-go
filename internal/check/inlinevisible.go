package check

import (
	"fmt"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// lessVisibleInline checks inline function d, a member of cls or not,
// that is neither private nor in a private or local class, for the types
// less visible than it that its copies would use, as kotlinc's
// ForbidExposingLessVisibleTypesInInline, on by default:
//
//   - a type of its own signature, or one its body names in a check, a
//     cast, a class literal, an explicit type argument or a local's
//     declared type, and an object it uses as a value
//     (LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR);
//   - a type in the signature of a declaration it uses: the return,
//     parameter and receiver types and type parameters' bounds of a
//     function or a constructor, the type of a property or of one of its
//     parameters, and the class of a member or a Java static field
//     (LESS_VISIBLE_TYPE_IN_INLINE_ACCESSED_SIGNATURE_ERROR), of an inline
//     function that isn't public;
//   - a declaration less visible than it, or one whose visibility can't
//     be compared with it, that a callable reference names
//     (CALLABLE_REFERENCE_TO_LESS_VISIBLE_DECLARATION_IN_INLINE_ERROR);
//   - a member of a private class, or of its companion object, it uses
//     (PRIVATE_CLASS_MEMBER_FROM_INLINE).
//
// A type is less visible if its class is local, or private, or nested in
// a private class, or a package-private Java class, or protected, unless
// d is protected in its class or a subclass, or, for a public-API inline
// function, internal. The classes declared in d itself, which its copies
// have, aren't. A public-API inline function's uses are checked by
// publicInline (NON_PUBLIC_CALL_FROM_PUBLIC_INLINE), which kotlinc reports
// instead of the last two.
//
// An inline function of a local class or an object expression, even a
// private one, isn't private to K2 either, but only its uses of a private
// class's members are checked.
func (c *Checker) lessVisibleInline(d *syntax.FunDecl, cls *types.ClassSym) {
	if d.Sym == nil {
		return
	}
	local := false
	for k := cls; k != nil; k = k.Outer {
		if k.Local || k.Anonymous {
			local = true
		}
	}
	if !local && effectivelyPrivate(d.Visibility, cls) {
		return
	}
	publicAPI := !local && publicAPIInline(d, cls)
	level := "internal"
	if publicAPI {
		level = "public"
	}
	// vis is d's effective visibility, as these checks see it: a
	// public-API one is public, or protected in the class whose
	// subclasses see it, and another internal.
	vis := effVis{k: evInternal}
	if publicAPI {
		vis = effVis{k: evPublic}
		if d.Visibility == syntax.Protected {
			vis = effVis{evProtected, cls}
		} else {
			for k := cls; k != nil; k = k.Outer {
				if cd, ok := k.Decl.(*syntax.ClassDecl); ok && cd.Visibility == syntax.Protected {
					vis = effVis{evProtected, k.Outer}
					break
				}
			}
		}
	}
	own := map[*types.ClassSym]bool{} // the classes d declares
	var owned []*syntax.ClassDecl     // and their declarations
	inspectInline(d, func(n any) bool {
		switch n := n.(type) {
		case *syntax.ObjectExpr:
			if n.Decl != nil && n.Decl.Sym != nil {
				own[n.Decl.Sym] = true
				owned = append(owned, n.Decl)
			}
		case *syntax.LocalClass:
			if n.Decl != nil && n.Decl.Sym != nil {
				own[n.Decl.Sym] = true
				owned = append(owned, n.Decl)
			}
		}
		return true
	})
	reported := map[syntax.Pos]map[string]bool{}
	report := func(p syntax.Pos, name, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		if reported[p][msg] {
			return
		}
		if reported[p] == nil {
			reported[p] = map[string]bool{}
		}
		reported[p][msg] = true
		c.errorf(p, name, "%s", msg)
	}
	// lessVisible returns how type t, or a type among its arguments, is
	// less visible than d, and that type, or "".
	var lessVisible func(t types.Type) (string, types.Type)
	lessVisible = func(t types.Type) (string, types.Type) {
		if t.K != types.Class || t.C == nil {
			return "", t
		}
		if why := c.classLessVisible(t.C, publicAPI, vis, own); why != "" {
			return why, t
		}
		if t.A != nil {
			for _, a := range t.A.List {
				if a.V == types.Star {
					continue
				}
				if why, u := lessVisible(a.T); why != "" {
					return why, u
				}
			}
		}
		return "", t
	}
	access := func(p syntax.Pos, t types.Type) {
		if local {
			return
		}
		if why, u := lessVisible(t); why != "" {
			report(p, "LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR", "'%s' type '%s' is accessed from '%s' inline declaration", why, u, level)
		}
	}
	// signature checks the use at p of a declaration named what, with the
	// types ts in its signature.
	signature := func(p syntax.Pos, what string, ts ...types.Type) {
		if publicAPI && vis.k == evPublic || local {
			return // kotlinc checks only an inline function that isn't public
		}
		for _, t := range ts {
			if why, u := lessVisible(t); why != "" {
				report(p, "LESS_VISIBLE_TYPE_IN_INLINE_ACCESSED_SIGNATURE_ERROR", "the signature of '%s' contains '%s' type '%s', but is accessed from '%s' inline declaration", what, why, u, level)
			}
		}
	}
	privateMember := func(p syntax.Pos, owner *types.ClassSym, what string) {
		if publicAPI || owner == nil || !privateClassMember(owner) {
			return
		}
		report(p, "PRIVATE_CLASS_MEMBER_FROM_INLINE", "non-private inline function '%s' cannot access members of private class '%s'", funText(d.Sym), what)
	}
	ownerType := func(owner *types.ClassSym, static bool) []types.Type {
		if owner == nil || static {
			return nil
		}
		return []types.Type{types.ClassType(owner)}
	}
	// usesVar checks a use at p of variable v.
	// unbound is set on an unbound reference's read, PC::p, which has no
	// dispatch receiver to kotlinc.
	usesVar := func(p syntax.Pos, v *types.VarSym, unbound bool) {
		switch v.Kind {
		case types.Param:
			if !isParamOf(v, d) {
				return // a lambda's, which is d's own
			}
			signature(p, v.Name, v.Type)
		case types.Global, types.Prop:
			if v.Owner != nil && c.localMember(v.Owner) {
				return
			}
			kind := "val"
			if v.Mutable {
				kind = "var"
			}
			signature(p, kind+" "+v.Name+": "+v.Type.String(), append([]types.Type{v.Type}, ownerType(v.Owner, unbound)...)...)
			privateMember(p, v.Owner, kind+" "+v.Name+": "+v.Type.String())
		case types.Static:
			// A Java class's static field, whose class kotlinc counts as
			// its dispatch receiver: Private.foo of a package-private
			// Java interface Private.
			if v.Owner == nil {
				return
			}
			kind := "var"
			if !v.Mutable {
				kind = "val"
			}
			signature(p, kind+" "+v.Name+": "+v.Type.String(), v.Type, types.ClassType(v.Owner))
		}
	}
	// usesObject checks a use at p of object k as a value; recv is set on
	// the receiver of a member access.
	usesObject := func(p syntax.Pos, k *types.ClassSym, recv bool) {
		if !recv {
			access(p, types.ClassType(k))
		}
		if k.Outer != nil && k.Outer.Companion == k {
			name := k.DisplayName()
			name = name[strings.LastIndexByte(name, '.')+1:]
			privateMember(p, k.Outer, "companion object "+name+" : Any")
		}
	}
	receivers := map[syntax.Expr]bool{}
	unboundCalls := map[*syntax.Call]bool{}   // the calls of unbound references
	unboundReads := map[*syntax.Member]bool{} // and their property reads
	var visit func(n any) bool
	visit = func(n any) bool {
		switch n := n.(type) {
		case *syntax.Member:
			receivers[n.X] = true
			if n.Object != nil {
				usesObject(n.P, n.Object, receivers[n])
			} else if v := n.Prop; v != nil {
				usesVar(n.P, v, unboundReads[n])
			} else if v := n.Field; v != nil {
				usesVar(n.P, v, false)
			}
		case *syntax.Ident:
			switch {
			case n.Object != nil:
				usesObject(n.P, n.Object, receivers[n])
			case n.Member != nil:
				visit(n.Member)
			case n.Sym != nil:
				usesVar(n.P, n.Sym, false)
			}
		case *syntax.Call:
			// Explicit type arguments: ignore<Private>().
			for _, ta := range n.TypeArgs {
				if ta == nil || ta.Type == nil {
					continue
				}
				refTypes(ta.Type, func(r *syntax.TypeRef) {
					if k := c.refClass(r); k != nil {
						access(r.P, types.ClassType(k))
					}
				})
			}
			f := n.Sym
			if f == nil || n.Invoke {
				break
			}
			p := n.P
			if fn := n.Fun; fn != nil {
				p = fn.Pos()
			}
			if k := n.Ctor; k != nil {
				if m, ok := n.Fun.(*syntax.Member); ok {
					// The object a nested class's constructor is
					// qualified by, O of O.C(), is a type K2 checks.
					if obj := qualifierObject(m.X, k); obj != nil {
						access(syntax.StartPos(m.X), types.ClassType(obj))
					}
				}
				if c.localMember(k) || own[k] {
					break
				}
				what := "constructor(): " + k.DisplayName()
				ts := append([]types.Type{types.ClassType(k)}, paramTypes(f)...)
				signature(p, what, ts...)
				privateMember(p, k, what)
				break
			}
			if fd, ok := f.Decl.(*syntax.FunDecl); ok && fd == d {
				break
			}
			if f.Owner != nil && c.localMember(f.Owner) {
				break
			}
			if _, ok := f.Decl.(*syntax.FunDecl); !ok {
				break // the class path's, which can't use the program's classes
			}
			what := funText(f)
			ts := append([]types.Type{f.Ret}, paramTypes(f)...)
			if f.Ext && f.Recv.K != types.Invalid {
				ts = append(ts, f.Recv)
			}
			for _, tp := range f.TypeParams {
				ts = append(ts, tp.Bounds...) // private1 of fun <T : Private> private1()
			}
			if !unboundCalls[n] {
				// Not of an unbound reference's call, PC::f, which
				// has no dispatch receiver to kotlinc.
				ts = append(ts, ownerType(f.Owner, f.Static)...)
			}
			signature(p, what, ts...)
			privateMember(p, f.Owner, what)
		case *syntax.Is:
			if n.Ref != nil {
				access(n.Ref.P, n.Target)
			}
		case *syntax.As:
			if n.Ref != nil {
				access(n.Ref.P, n.Target)
			}
		case *syntax.ClassLit:
			if !n.Bound && n.Ref != nil {
				access(n.Ref.P, n.Class)
			} else if !n.Bound && n.X != nil && n.Class.K == types.Class {
				access(syntax.StartPos(n.X), types.ClassType(n.Class.C)) // Private::class
			}
		case *syntax.VarStmt:
			if n.Type != nil && n.Sym != nil {
				access(n.Type.P, n.Sym.Type)
			}
		case *syntax.Lambda:
			for _, lp := range n.Params {
				if lp.Type != nil && lp.Sym != nil {
					access(lp.Type.P, lp.Sym.Type)
				}
			}
			if n.Ref != nil && n.Ref.Bound == nil && (n.Ref.X != nil || n.Ref.Type != nil) && n.Body != nil {
				syntax.Inspect(n.Body, func(m any) bool {
					switch x := m.(type) {
					case *syntax.Call:
						if x.FromRef {
							unboundCalls[x] = true
						}
					case *syntax.Member:
						if x.Name == n.Ref.Name {
							unboundReads[x] = true
						}
					}
					return true
				})
			}
			if n.Ref != nil {
				if !publicAPI && !local {
					c.lessVisibleRef(n, vis, report, level)
				}
				// The class an unbound reference names, PC of PC::f.
				if t, ok := c.refRecvType(n.Ref); ok && !refStatic(n) {
					p := n.Ref.X
					if n.Ref.Type != nil {
						access(n.Ref.Type.P, t)
					} else if p != nil {
						access(syntax.StartPos(p), t)
					}
				}
			}
		}
		return true
	}
	// Its own signature, its type parameters' bounds among it.
	for _, tp := range d.TypeParams {
		if tp.Sym == nil || len(tp.Sym.Bounds) != len(tp.Bounds) {
			continue
		}
		for i, b := range tp.Bounds {
			access(b.P, tp.Sym.Bounds[i])
		}
	}
	// The supertypes of the classes and objects it declares.
	for _, cd := range owned {
		for _, st := range cd.Supers {
			if st.Type != nil {
				access(st.Type.P, st.T)
			}
		}
	}
	if d.Recv != nil && d.Sym.Ext {
		access(d.Recv.P, d.Sym.Recv)
	}
	for i, p := range d.Params {
		if p.Type != nil && i < len(d.Sym.Params) {
			access(p.Type.P, d.Sym.Params[i].Type)
		}
	}
	if d.Ret != nil {
		access(d.Ret.P, d.Sym.Ret)
	}
	// The default values of parameters, noinline ones too as of Kotlin
	// 2.5, though they aren't inlined.
	for _, p := range d.Params {
		if p.Default != nil {
			syntax.Inspect(p.Default, visit)
		}
	}
	if d.Body != nil {
		syntax.Inspect(d.Body, visit)
	}
	if d.ExprBody != nil {
		syntax.Inspect(d.ExprBody, visit)
	}
}

// qualifierObject returns the object that x, the qualifier of a call of
// nested class k's constructor, names, or nil: k's outer class, if it is
// an object, O of O.C().
func qualifierObject(x syntax.Expr, k *types.ClassSym) *types.ClassSym {
	o := k.Outer
	if o == nil {
		return nil
	}
	o.Ensure()
	if !o.Object {
		return nil
	}
	name := o.DisplayName()
	name = name[strings.LastIndexByte(name, '.')+1:]
	switch x := x.(type) {
	case *syntax.Ident:
		if x.Name == name && x.Sym == nil {
			return o
		}
	case *syntax.Member:
		if x.Name == name && x.Prop == nil && x.Field == nil {
			return o
		}
	}
	return nil
}

// classLessVisible returns how class k, or the class it is nested in, is
// less visible than an inline function, public API or not, whose own
// classes are own: "local", "private-in-file", "private-in-class" or
// "internal", or "".
func (c *Checker) classLessVisible(k *types.ClassSym, publicAPI bool, vis effVis, own map[*types.ClassSym]bool) string {
	why := ""
	for ; k != nil; k = k.Outer {
		if own[k] {
			return ""
		}
		cd, ok := k.Decl.(*syntax.ClassDecl)
		if !ok {
			// The class path's, or a Java source's: a package-private
			// Java class is less visible than any inline function that
			// isn't private, as Java's package visibility and internal
			// are incomparable to kotlinc, in its package too.
			if k.External && why == "" {
				k.Ensure()
				if k.PackagePrivate {
					return "public/*package*/"
				}
			}
			return why
		}
		switch {
		case k.Local || k.Anonymous || cd.Local || cd.Anonymous:
			return "local"
		case cd.Visibility == syntax.Private:
			if k.Outer == nil {
				why = "private-in-file"
			} else {
				why = "private-in-class"
			}
		case why == "" && publicAPI && cd.Visibility == syntax.Internal && cd.PublishedAPI() == nil:
			why = "internal"
		case why == "" && cd.Visibility == syntax.Protected && protectedHidden(k.Outer, vis):
			why = "protected"
		}
	}
	return why
}

// protectedHidden reports whether a protected class of class outer is
// less visible than an inline function of effective visibility vis: one
// that is public or internal, or protected in a class whose subclasses
// aren't all outer's (kotlinc's LESS or UNKNOWN).
func protectedHidden(outer *types.ClassSym, vis effVis) bool {
	if vis.k != evProtected {
		return true
	}
	r := containerRelation(outer, vis.cls)
	return r != permSame && r != permMore
}

// localMember reports whether the members of class k are local: it is a
// local class or an object expression's, or nested in one.
func (c *Checker) localMember(k *types.ClassSym) bool {
	return localType(types.ClassType(k))
}

// privateClassMember reports whether a member of class owner is a member
// of a private class, as kotlinc's PRIVATE_CLASS_MEMBER_FROM_INLINE sees
// it: owner, or the class whose companion object it is, is private, a
// private companion object too.
func privateClassMember(owner *types.ClassSym) bool {
	for k := owner; ; k = k.Outer {
		if cd, ok := k.Decl.(*syntax.ClassDecl); ok && cd.Visibility == syntax.Private && !cd.Local && !cd.Anonymous {
			return true
		}
		if k.Outer == nil || k.Outer.Companion != k {
			return false
		}
	}
}

// isParamOf reports whether v is one of function d's parameters.
func isParamOf(v *types.VarSym, d *syntax.FunDecl) bool {
	for _, p := range d.Params {
		if p.Sym == v {
			return true
		}
	}
	return d.RecvSym == v
}

// paramTypes returns the types of function f's parameters and context
// parameters.
func paramTypes(f *types.FunSym) []types.Type {
	var ts []types.Type
	for _, p := range f.Params {
		ts = append(ts, p.Type)
	}
	for _, p := range f.Contexts {
		ts = append(ts, p.Type)
	}
	return ts
}

// funText renders f as kotlinc's messages do: fun name(a: A): R.
func funText(f *types.FunSym) string {
	var b strings.Builder
	b.WriteString("fun ")
	if f.Ext && f.Recv.K != types.Invalid {
		b.WriteString(f.Recv.String() + ".")
	}
	b.WriteString(f.Name + "(")
	for i, p := range f.Params {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(p.Name + ": " + p.Type.String())
	}
	b.WriteString("): " + f.Ret.String())
	return b.String()
}

// refClass returns the class that resolved type reference r names, a
// typealias's expanded, or nil.
func (c *Checker) refClass(r *syntax.TypeRef) *types.ClassSym {
	v, ok := c.u.typeUses.Load(r)
	if !ok {
		return nil
	}
	switch v := v.(type) {
	case *types.ClassSym:
		return v
	case *types.AliasSym:
		return c.aliasClass(v)
	}
	return nil
}

// refStatic reports whether callable reference l names a Java class's
// static member, whose class isn't a receiver: Private::foo.
func refStatic(l *syntax.Lambda) bool {
	found := false
	syntax.Inspect(l.Body, func(m any) bool {
		switch x := m.(type) {
		case *syntax.Member:
			if x.Field != nil && x.Name == l.Ref.Name {
				found = true
			}
		case *syntax.Call:
			if x.FromRef && x.Sym != nil && x.Sym.Static && x.Sym.Owner != nil && x.Sym.Owner.External {
				found = true
			}
		}
		return !found
	})
	return found
}

// refTargetVis returns the effective visibility of the program's
// declaration that callable reference l names, a function, a
// constructor or a property, and how kotlinc's messages name it, or
// false for another's, a local one, a member of a private class
// (PRIVATE_CLASS_MEMBER_FROM_INLINE) or one that @PublishedApi makes
// public.
func (c *Checker) refTargetVis(l *syntax.Lambda) (effVis, string, bool) {
	var f *types.FunSym
	var ctor *types.ClassSym
	var prop *types.VarSym
	if l.KProp != nil {
		prop = l.KProp.Prop
		if prop == nil && l.KProp.Getter != nil {
			f = l.KProp.Getter
		}
	}
	if prop == nil && f == nil {
		syntax.Inspect(l.Body, func(m any) bool {
			switch x := m.(type) {
			case *syntax.Call:
				if x.FromRef && x.Sym != nil && f == nil && ctor == nil {
					f, ctor = x.Sym, x.Ctor
				}
			case *syntax.Member:
				if x.Prop != nil && x.Name == l.Ref.Name && prop == nil {
					prop = x.Prop
				} else if x.Getter != nil && x.Name == l.Ref.Name && f == nil {
					f = x.Getter // an extension property's getter
				}
			case *syntax.Ident:
				if x.Sym != nil && x.Name == l.Ref.Name && prop == nil && (x.Sym.Kind == types.Global || x.Sym.Kind == types.Prop) {
					prop = x.Sym
				}
			}
			return f == nil && ctor == nil && prop == nil
		})
	}
	switch {
	case prop != nil:
		if prop.Owner != nil && (c.localMember(prop.Owner) || privateClassMember(prop.Owner)) {
			return effVis{}, "", false
		}
		if _, ok := prop.Decl.(*syntax.PropDecl); !ok {
			if _, ok := prop.Decl.(*syntax.CtorParam); !ok {
				return effVis{}, "", false
			}
		}
		if published(prop.Decl) {
			return effVis{}, "", false
		}
		return propEffVis(prop, prop.Owner), prop.Name, true
	case ctor != nil:
		if c.localMember(ctor) || privateClassMember(ctor) || f == nil {
			return effVis{}, "", false
		}
		if _, ok := ctor.Decl.(*syntax.ClassDecl); !ok {
			return effVis{}, "", false
		}
		return memberEffVis(ctorVisibility(f), ctor, false).lowerBound(classEffVis(ctor)), "constructor", true
	case f != nil:
		fd, ok := f.Decl.(*syntax.FunDecl)
		if !ok || fd.PublishedAPI() != nil {
			return effVis{}, "", false
		}
		if f.Owner != nil && (c.localMember(f.Owner) || privateClassMember(f.Owner)) {
			return effVis{}, "", false
		}
		v, name := fd.Visibility, f.Name
		if fd.Property != "" && v == syntax.Public {
			// An extension property's getter, String::privateVal, of
			// its property's visibility.
			name = fd.Property
			switch {
			case f.Private:
				v = syntax.Private
			case f.Module != "":
				v = syntax.Internal
			}
		}
		return memberEffVis(v, f.Owner, false), name, true
	}
	return effVis{}, "", false
}

// published reports whether property declaration decl is @PublishedApi.
func published(decl any) bool {
	switch d := decl.(type) {
	case *syntax.PropDecl:
		return d.PublishedAPI() != nil
	case *syntax.CtorParam:
		return d.PublishedAPI() != nil
	}
	return false
}

// lessVisibleRef reports callable reference l in an inline function of
// effective visibility vis that isn't public API, when it names a
// declaration less visible than the function, or one whose visibility
// can't be compared with it, as a protected one with an internal
// function (CALLABLE_REFERENCE_TO_LESS_VISIBLE_DECLARATION_IN_INLINE_ERROR):
// the reference's object, copied into the callers, would call it.
func (c *Checker) lessVisibleRef(l *syntax.Lambda, vis effVis, report func(syntax.Pos, string, string, ...any), level string) {
	tv, name, ok := c.refTargetVis(l)
	if !ok {
		return
	}
	if r := tv.relation(vis); r != permLess && r != permUnknown {
		return
	}
	report(l.Ref.NameP, "CALLABLE_REFERENCE_TO_LESS_VISIBLE_DECLARATION_IN_INLINE_ERROR", "a callable reference to '%s' declaration '%s' is accessed from '%s' inline declaration", tv, name, level)
}

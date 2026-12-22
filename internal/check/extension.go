package check

import (
	"fmt"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Extension functions.
//
// A top-level extension function, fun R.f(...), is a top-level function
// with Ext set and its receiver type in Recv; its Params don't include the
// receiver, as for the class path's extensions. Its body has the receiver
// as an implicit receiver, as a lambda with a receiver does: a parameter
// $this$f, as kotlinc names it, which this and this@f mean, and whose
// members and extensions can be used unqualified. On the JVM, it is a
// static method of the file's facade that takes the receiver first.
//
// Calls find extensions through extCallees, after the receiver's members.
//
// An extension function declared in a class, fun R.f(), has two receivers:
// the extension receiver, an implicit receiver as above, and the class's
// this, which this@Class names. It is a method of the class, in ExtMethods
// rather than Methods, that takes the extension receiver first. Code in
// the class (or its subclasses) can call it, on its own this. One declared
// in an object can also be called where the object's members are in
// scope, in the class of a companion, or where it is imported: the object
// is then its dispatch receiver, Member.Dispatch. An extension property
// declared in a class, val R.x get() = ..., is the same, with its getter
// in ExtProps. In an interface, one without a getter is abstract, and
// class delegation implements it, as the interface's other members. In a
// value class, either is a static method that takes the value first.

// checkInfix checks an infix function: a member or an extension with one
// parameter, which is not a vararg. It may have a default value.
func (c *Checker) checkInfix(d *syntax.FunDecl, owner *types.ClassSym) {
	switch {
	case owner == nil && d.Recv == nil:
		c.errorf(d.P, "INAPPLICABLE_INFIX_MODIFIER", "'infix' modifier is inapplicable on this function: must be a member or an extension function")
	case len(d.Params) != 1 || d.Params[0].Vararg:
		c.errorf(d.P, "INAPPLICABLE_INFIX_MODIFIER", "'infix' modifier is inapplicable on this function: must have a single value parameter")
	}
}

// funModifiers reports the modifiers only functions take on another
// declaration, what.
func (c *Checker) funModifiers(m syntax.Modifiers, p syntax.Pos, what string) {
	if m.External {
		c.errorf(m.ExternalP, "WRONG_MODIFIER_TARGET", "modifier 'external' is not applicable to '%s'", what)
	}
	if m.Operator {
		c.errorf(m.PosOf("operator", p), "WRONG_MODIFIER_TARGET", "modifier 'operator' is not applicable to '%s'", what)
	}
	if m.Infix {
		c.errorf(m.PosOf("infix", p), "WRONG_MODIFIER_TARGET", "modifier 'infix' is not applicable to '%s'", what)
	}
	if m.Annotation && what != "class" {
		c.errorf(m.PosOf("annotation", p), "WRONG_MODIFIER_TARGET", "modifier 'annotation' is not applicable to '%s'", what)
	}
}

// declareRecv resolves the receiver type of an extension function, with
// the function's type parameters in scope, and declares its receiver.
// A local function declared again, as in a lambda that stubInference
// checks first, keeps its receiver's symbol, which the calls rewritten
// onto the receiver (see recvCall) refer to.
func (c *Checker) declareRecv(d *syntax.FunDecl) {
	sym := d.Sym
	sym.Ext = true
	sym.Recv = c.resolveType(d.Recv).WithMarkers(c.annotationMarkers(d.RecvAnnotations))
	recv := types.VarSym{Name: "$this$" + d.Name, Type: sym.Recv, Kind: types.Param, Decl: d}
	if d.RecvSym != nil {
		*d.RecvSym = recv
		return
	}
	d.RecvSym = &recv
}

// extRecvs returns the implicit receivers in the body of a function: an
// extension function's or extension property getter's receiver, labeled
// with the function's or the property's name, or none.
func extRecvs(d *syntax.FunDecl) []implicitRecv {
	if d.RecvSym == nil {
		return nil
	}
	return []implicitRecv{{sym: d.RecvSym, label: strings.TrimPrefix(d.RecvSym.Name, "$this$"), owner: d}}
}

// Extension properties.
//
// An extension property, val R.x: T get() = ..., has no field: it is its
// getter, an extension function getX(R) of the facade whose symbol the
// package lists in ExtProps under the property's name. member finds it
// through extProp, as it finds the class path's.

// declareExtProp enters an extension property into its package.
func (c *Checker) declareExtProp(d *syntax.PropDecl) {
	companionExtInit(d)
	c.missingExtAccessors(d)
	d.Sym = &types.VarSym{Name: d.Name, Kind: types.Global, Mutable: d.Mutable, Facade: c.declFacade(d.Visibility), Decl: d}
	if g := d.Getter; g != nil {
		g.Sym = &types.FunSym{Name: types.GetterName(d.Name), JVMName: jvmName(&d.Modifiers, "get"), Facade: c.declFacade(d.Visibility), Decl: g, Ext: true, Final: true,
			Private: privateMethod(&d.Modifiers, nil), Module: c.partSuffix(d.Visibility), Hidden: d.Hidden() || companionExt(&d.Modifiers, true)}
		c.pkg.ExtProps[d.Name] = append(c.pkg.ExtProps[d.Name], g.Sym)
		c.declareExtSetter(d, nil, "")
		c.composeGetter(d, d.Sym, nil, false)
	}
}

// companionExtInit makes the initializer of companion extension property
// d (see companionExt), which kotlinc gives a field as a member of the
// companion, its getter's body, so that it is checked and has its type,
// without EXTENSION_PROPERTY_WITH_BACKING_FIELD.
func companionExtInit(d *syntax.PropDecl) {
	if d.Init == nil || d.Getter != nil || d.Mutable || !companionExt(&d.Modifiers, d.Recv != nil) {
		return
	}
	d.Getter = &syntax.FunDecl{P: d.P, Name: "get", Property: d.Name, Ret: d.Type, ExprBody: d.Init}
	d.Init = nil
}

// missingExtAccessors reports extension property d if it isn't abstract
// and lacks the accessors it needs, which it then gets without bodies, as
// an abstract one's: its uses resolve, as kotlinc's do.
//
// A lateinit one is reported for its lateinit instead, as kotlinc does.
func (c *Checker) missingExtAccessors(d *syntax.PropDecl) {
	if d.Lateinit {
		p := d.PosOf("lateinit", d.P)
		c.lateinitChecks(p, d.Mutable, d.Init != nil, d.Getter != nil || d.Setter != nil, false, types.InvalidType)
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on extension properties")
	}
	if d.Init != nil && d.Getter == nil && !d.Abstract && d.BackingField == nil {
		// EXTENSION_PROPERTY_WITH_BACKING_FIELD (see resolveExtProp), but
		// still a property, with the initializer's type: val R.x = "".
		d.Getter = &syntax.FunDecl{P: d.P, Name: "get", Property: d.Name}
		if d.Mutable && d.Setter == nil {
			d.Setter = &syntax.FunDecl{P: d.P, Name: "set", Property: d.Name, Params: []*syntax.Param{{P: d.P, Name: "value"}}}
		}
		return
	}
	if d.Abstract || d.Init != nil || d.BackingField != nil || d.Getter != nil && (!d.Mutable || d.Setter != nil) {
		return
	}
	if !d.Lateinit {
		c.errorf(d.P, "EXTENSION_PROPERTY_MUST_HAVE_ACCESSORS_OR_BE_ABSTRACT", "extension property must have accessors or be abstract")
	}
	if d.Getter == nil {
		d.Getter = &syntax.FunDecl{P: d.P, Name: "get", Property: d.Name, Ret: d.Type}
	}
	if d.Mutable && d.Setter == nil {
		d.Setter = &syntax.FunDecl{P: d.P, Name: "set", Property: d.Name, Params: []*syntax.Param{{P: d.P, Name: "value"}}}
	}
}

// missingAccessor reports whether f is the getter missingExtAccessors gave
// an extension property: kotlinc, which takes the property for one with a
// field, reports no val assigned in a constructor, and kc nothing more.
func missingAccessor(f *types.FunSym) bool {
	d, ok := f.Decl.(*syntax.FunDecl)
	return ok && f.Ext && !f.Abstract && !d.External && d.Body == nil && d.ExprBody == nil
}

// declareExtSetter creates the symbol of a var extension property's
// setter, which its getter's symbol links to.
func (c *Checker) declareExtSetter(d *syntax.PropDecl, cls *types.ClassSym, module string) {
	st := d.Setter
	if st == nil {
		return
	}
	setter := d.Modifiers
	if d.SetterVis != syntax.Public {
		setter.Visibility = d.SetterVis
	}
	value := &types.VarSym{Name: st.Params[0].Name, Kind: types.Param, Decl: st.Params[0]}
	st.Params[0].Sym = value
	st.Visibility = d.SetterVis
	st.Sym = &types.FunSym{Name: types.SetterName(d.Name), JVMName: accessorName(&d.Modifiers, "set", d.Name, cls), Owner: cls, Decl: st, Ext: true, Final: cls == nil || isFinal(d.Modifiers, cls),
		Abstract: d.Abstract && cls != nil, Module: module, Private: privateMethod(&setter, cls), Params: []*types.VarSym{value}, Ret: types.UnitType, Resolved: true,
		Hidden: d.Hidden() || companionExt(&d.Modifiers, true)}
	if cls == nil {
		st.Sym.Facade = c.declFacade(setter.Visibility)
		st.Sym.Module = c.partSuffix(setter.Visibility)
	}
	d.Getter.Sym.ExtSetter = st.Sym
}

// resolveExtProp resolves an extension property's receiver and type. It
// must have a getter and can't have an initializer: there is no field.
func (c *Checker) resolveExtProp(d *syntax.PropDecl) {
	sym := d.Sym
	c.funModifiers(d.Modifiers, d.P, "property")
	switch {
	case d.Init != nil && d.AccessorP.Line != 0:
		// As K2, with an accessor written, the initializer is that of a
		// property without a backing field.
		c.errorf(d.Init.Pos(), "PROPERTY_INITIALIZER_NO_BACKING_FIELD", "initializer is not allowed here because this property has no backing field")
	case d.Init != nil:
		c.errorf(d.Init.Pos(), "EXTENSION_PROPERTY_WITH_BACKING_FIELD", "extension property cannot be initialized because it has no backing field")
	case d.Getter == nil, d.Mutable && d.Setter == nil:
		c.errorf(d.P, "EXTENSION_PROPERTY_MUST_HAVE_ACCESSORS_OR_BE_ABSTRACT", "extension property must have accessors or be abstract")
	}
	g := d.Getter
	if g == nil {
		sym.Type, sym.Resolved = types.InvalidType, true
		if d.Init != nil && len(d.TypeParams) == 0 {
			// Still resolve the written types, which tools read.
			if sym.Owner != nil {
				c.tparams = sym.Owner.TypeParams
				defer func() { c.tparams = nil }()
			}
			c.resolveType(d.Recv)
			if d.Type != nil {
				sym.Type = c.resolveType(d.Type)
			}
		}
		return
	}
	gs := g.Sym
	c.externalAccessors(d, gs.Owner)
	virtual := c.virtualInlineProp(d, gs.Owner)
	for _, tp := range d.TypeParams {
		switch {
		case !tp.Reified, virtual:
		case !d.Inline && !d.InlineGetter || d.Setter != nil && !d.Inline && !d.InlineSetter,
			gs.Owner != nil && !copiedMember(d.Modifiers, gs.Owner): // an open member isn't inlined
			c.errorf(tp.P, "REIFIED_TYPE_PARAMETER_NO_INLINE", "only type parameters of inline functions can be reified")
		default:
			// Reads copy the getter and writes the setter, as calls of
			// an inline function do.
			g.Inline = true
			if d.Setter != nil {
				d.Setter.Inline = true
			}
			if gs.Owner != nil && gs.Owner.Interface {
				// Private, as the property is, which lets calls copy
				// them.
				g.Visibility = syntax.Private
				if d.Setter != nil {
					d.Setter.Visibility = syntax.Private
				}
			}
		}
	}
	gs.TypeParams = c.declareTypeParams(d.TypeParams, gs, false)
	c.tparams = funTypeParams(gs, gs.Owner)
	defer func() { c.tparams = nil }()
	c.overrideBounds = d.Override
	c.resolveBounds(d.TypeParams)
	c.overrideBounds = false
	gs.Recv = c.resolveType(d.Recv).WithMarkers(c.annotationMarkers(d.RecvAnnotations))
	g.RecvSym = &types.VarSym{Name: "$this$" + d.Name, Type: gs.Recv, Kind: types.Param, Decl: g}
	sym.Getter = gs
	if st := d.Setter; st != nil && st.Sym != nil {
		ss := st.Sym
		ss.TypeParams, ss.Recv = gs.TypeParams, gs.Recv
		st.RecvSym = &types.VarSym{Name: "$this$" + d.Name, Type: gs.Recv, Kind: types.Param, Decl: st}
		sym.Setter = ss
	}
	c.propContexts(d, sym)
	c.unusedPropTypeParams(d, gs.Recv, sym.Contexts)
	switch {
	case d.Type != nil:
		sym.Type, sym.Resolved = c.resolveType(d.Type), true
		gs.Ret, gs.Resolved = sym.Type, true
		unitGetter(gs)
		if d.Setter != nil && d.Setter.Sym != nil {
			d.Setter.Sym.Params[0].Type = sym.Type
			c.setterParamType(d)
		}
	case g.ExprBody == nil && d.Init == nil:
		c.errorf(d.P, "PROPERTY_WITH_NO_TYPE_NO_INITIALIZER", "this property must have a type, be initialized, or have a getter with an expression body")
		sym.Type, sym.Resolved = types.InvalidType, true
		gs.Ret, gs.Resolved = types.InvalidType, true
	default:
		sym.Infer = c.lazily(&sym.Resolved, func() { c.inferProp(d) })
		gs.Infer = func() { ensureVar(sym) }
	}
	c.accessorEffects(d)
	if g.Inline {
		c.inlineFun(g, nil)
		if st := d.Setter; st != nil && st.Sym != nil {
			c.inlineFun(st, nil)
		}
	}
}

// declareMemberExtProp enters an extension property declared in a class
// into the class's ExtProps, and resolves it.
func (c *Checker) declareMemberExtProp(d *syntax.PropDecl, cls *types.ClassSym) {
	if cls.Interface && d.Getter == nil && d.Setter == nil && d.Init == nil {
		d.Abstract = true // implicitly, as an interface's other members
	}
	companionExtInit(d)
	c.missingExtAccessors(d)
	d.Sym = &types.VarSym{Name: d.Name, Kind: types.Prop, Mutable: d.Mutable, Owner: cls, Decl: d, Abstract: d.Abstract}
	if d.Abstract && d.Getter == nil && d.Init == nil {
		// An abstract one's accessors have no bodies.
		d.Getter = &syntax.FunDecl{P: d.P, Name: "get", Property: d.Name, Ret: d.Type}
		if d.Mutable && d.Setter == nil {
			d.Setter = &syntax.FunDecl{P: d.P, Name: "set", Property: d.Name, Params: []*syntax.Param{{P: d.P, Name: "value"}}}
		}
	}
	if g := d.Getter; g != nil {
		if d.Visibility == syntax.Protected && !g.Explicit {
			g.Visibility = d.Visibility // for its method's access
		}
		final := isFinal(d.Modifiers, cls)
		g.Sym = &types.FunSym{Name: types.GetterName(d.Name), JVMName: accessorName(&d.Modifiers, "get", d.Name, cls), Owner: cls, Decl: g, Ext: true, Final: final,
			Abstract: d.Abstract, Module: c.internal(&d.Modifiers, cls, ""), Private: privateMethod(&d.Modifiers, cls), Hidden: d.Hidden() || companionExt(&d.Modifiers, true)}
		if cls.ExtProps == nil {
			cls.ExtProps = map[string][]*types.FunSym{}
			c.u.memberExts = true
		}
		cls.ExtProps[d.Name] = append(cls.ExtProps[d.Name], g.Sym)
		c.declareExtSetter(d, cls, g.Sym.Module)
		implsAccessors(d, cls)
		c.composeGetter(d, d.Sym, cls, false)
		c.jvmStaticExtProp(d, cls)
	}
	c.resolveExtProp(d)
}

// jvmStaticExtProp checks @JvmStatic on extension property d of class
// cls. In an object, its accessors are static methods that take the
// receiver first; in a companion, static methods of the outer class call
// them: see staticStubs.
func (c *Checker) jvmStaticExtProp(d *syntax.PropDecl, cls *types.ClassSym) {
	if d.Find("", "JvmStatic") == nil {
		return
	}
	switch {
	case !cls.Object || cls.Anonymous:
		c.errorf(d.P, "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "only members in named objects and companion objects can be annotated with '@JvmStatic'")
	case cls.CompanionOf != nil:
	case d.Override:
		c.errorf(d.P, "OVERRIDE_CANNOT_BE_STATIC", "override member cannot be '@JvmStatic' in an object")
	default:
		d.Getter.Sym.Static = true
		if d.Setter != nil {
			d.Setter.Sym.Static = true
		}
	}
}

// overriddenExtProps returns the getters of the extension properties of
// cls's supertypes that f, the getter of extension property name of cls,
// overrides: those with its name, whose receiver is its receiver's type.
func (c *Checker) overriddenExtProps(cls *types.ClassSym, name string, f *types.FunSym) []*types.FunSym {
	this := cls.This()
	var out []*types.FunSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s == cls {
			return true
		}
		for _, g := range s.ExtProps[name] {
			ensureFun(g)
			// The type parameters of generic ones correspond by position.
			if len(g.TypeParams) != len(f.TypeParams) {
				continue
			}
			if r := c.overrideSubst(this, f, g).Apply(g.Recv); c.sameType(r, f.Recv) {
				out = append(out, g)
			}
		}
		return true
	})
	return out
}

// checkExtPropOverrides checks the overrides among the extension
// properties declared in class d, and records the bridges they need: an
// override of val R.key, getKey(Object), is getKey(Map.Entry) too.
func (c *Checker) checkExtPropOverrides(d *syntax.ClassDecl) {
	for _, m := range d.Members {
		pd, ok := m.(*syntax.PropDecl)
		if !ok || pd.Recv == nil || pd.Getter == nil || pd.Getter.Sym == nil {
			continue
		}
		over := c.overriddenExtProps(d.Sym, pd.Name, pd.Getter.Sym)
		switch {
		case len(over) == 0 && pd.Override && !c.errorSupers[d]:
			c.errorf(pd.P, "NOTHING_TO_OVERRIDE", "'%s' overrides nothing", pd.Name)
		case len(over) > 0 && !pd.Override:
			c.errorf(pd.P, "VIRTUAL_MEMBER_HIDDEN", "'%s' hides member of supertype '%s' and needs 'override' modifier", pd.Name, over[0].Owner.DisplayName())
		}
		f := pd.Getter.Sym
		own := types.InstanceJVM(f) + memberDesc(f)
		for _, o := range over {
			if o.Final {
				c.errorf(pd.P, "OVERRIDING_FINAL_MEMBER", "'%s' in '%s' is final and cannot be overridden", pd.Name, o.Owner.DisplayName())
				continue
			}
			if od, ok := o.Decl.(*syntax.FunDecl); ok && od.Visibility == syntax.Protected && !pd.Explicit {
				f.Inherited = types.InheritProtected
			}
			if od := o.JVM() + memberDesc(o); od != own && !contains(f.Bridges, od) {
				f.Bridges = append(f.Bridges, od)
			}
			if st, ost := pd.Setter, o.ExtSetter; st != nil && st.Sym != nil && ost != nil {
				if od := ost.JVM() + memberDesc(ost); od != types.InstanceJVM(st.Sym)+memberDesc(st.Sym) && !contains(st.Sym.Bridges, od) {
					st.Sym.Bridges = append(st.Sym.Bridges, od)
				}
			}
		}
	}
}

// mayHaveMemberExts reports whether class cls may declare or inherit
// member extensions: a class of the class path, any class if the program
// declares some, or a class of the program with a supertype from the
// class path, which may declare them.
func (c *Checker) mayHaveMemberExts(cls *types.ClassSym) bool {
	if cls.External || c.u.memberExts {
		return true
	}
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		found = s.External && (len(s.ExtMethods) > 0 || len(s.ExtProps) > 0)
		return !found
	})
	return found
}

// memberExtProps returns the getters of the extension properties named
// name that a class declares or inherits.
func memberExtProps(cls *types.ClassSym, name string) []*types.FunSym {
	var gs []*types.FunSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		gs = append(gs, s.ExtProps[name]...)
		return true
	})
	return gs
}

// memberExtMethods returns the extension functions named name that a
// class declares or inherits.
func memberExtMethods(cls *types.ClassSym, name string) []*types.FunSym {
	var fs []*types.FunSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		fs = append(fs, s.ExtMethods[name]...)
		return true
	})
	return dropOverridden(fs)
}

// dropOverridden drops the member extensions that one before them, of a
// subtype, overrides: they have the same receiver and parameters, and JVM
// name, which tells apart those for value classes of one underlying type,
// the instance method's of a value class's.
func dropOverridden(fs []*types.FunSym) []*types.FunSym {
	seen := map[string]bool{}
	out := fs[:0:0]
	for _, f := range fs {
		d := types.FunDesc(f)
		if d == "" {
			// One whose return type isn't inferred yet, by its parameters.
			var ok bool
			if d, ok = types.ParamsDesc(f.Params); !ok {
				d = fmt.Sprintf("%p", f)
			}
		}
		if i := strings.IndexByte(d, ')'); i >= 0 {
			d = d[:i]
		}
		if r, ok := types.ParamDesc(f.Recv); ok && f.Desc == "" && strings.HasPrefix(d, "(") {
			// The program's: its receiver isn't in its parameters, and
			// comes first, as in a class file's descriptor.
			d = "(" + r + d[1:]
		}
		d = types.InstanceJVM(f) + d // a value class's, not its static -impl
		if seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, f)
	}
	return out
}

// nonExt returns the functions that aren't extensions.
func nonExt(fs []*types.FunSym) []*types.FunSym {
	if !hasExt(fs) {
		return fs
	}
	var out []*types.FunSym
	for _, f := range fs {
		if !f.Ext {
			out = append(out, f)
		}
	}
	return out
}

// hasExt reports whether some of functions are extensions.
func hasExt(fs []*types.FunSym) bool {
	for _, f := range fs {
		if f.Ext {
			return true
		}
	}
	return false
}

// thisExtProp checks a name that is nothing else as an extension property
// of the enclosing class's this: x is this.x.
func (c *Checker) thisExtProp(x *syntax.Ident) (types.Type, bool) {
	if c.cls == nil {
		return types.InvalidType, false
	}
	t := c.cls.This()
	if n, ok := c.narrowedThis(); ok {
		t = n
	}
	if _, ok := c.extProp(&syntax.Member{Name: x.Name}, t); !ok {
		return types.InvalidType, false
	}
	this := &syntax.This{Class: true} // not a nearer receiver's, as with(a) { prop }'s
	this.P = x.P
	m := &syntax.Member{X: this, Name: x.Name}
	m.P = x.P
	x.Member = m
	return c.expr(m, noWant), true
}

// unusedPropTypeParams reports the type parameters of a property that
// neither its receiver type nor its context parameters mention, directly
// or through the bounds of those they mention, as kotlinc's
// TYPE_PARAMETER_OF_PROPERTY_NOT_USED_IN_RECEIVER and
// INCORRECT_TYPE_PARAMETER_OF_PROPERTY: a read couldn't infer them. A
// property without a receiver has only its context parameters.
func (c *Checker) unusedPropTypeParams(d *syntax.PropDecl, recv types.Type, ctxs []*types.VarSym) {
	// But for a receiver that names a type parameter declared twice,
	// T of val <T, T> T.foo, which is either one, and neither is used
	// (redeclarations/RedeclaredTypeParameters.kt).
	redeclared := false
	for i, p := range d.TypeParams {
		for _, q := range d.TypeParams[:i] {
			redeclared = redeclared || p.Name == q.Name
		}
	}
	if len(d.TypeParams) == 0 || d.Recv != nil && recv.K == types.Invalid && !redeclared {
		return
	}
	used := map[*types.TypeParamSym]bool{}
	var mark func(t types.Type)
	mark = func(t types.Type) {
		t.Has(func(u types.Type) bool {
			if !u.IsParam() {
				return false
			}
			if p := u.Param(); p != nil && !used[p] {
				used[p] = true
				for _, b := range p.Bounds {
					mark(b)
				}
			}
			return false
		})
	}
	mark(recv)
	for _, v := range ctxs {
		mark(v.Type)
	}
	for _, tp := range d.TypeParams {
		if tp.Sym != nil && !used[tp.Sym] {
			c.errorf(tp.P, "INCORRECT_TYPE_PARAMETER_OF_PROPERTY", "type parameter of a property must be used in its receiver type or context parameters")
		}
	}
}

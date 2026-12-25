package check

import (
	"slices"
	"sort"
	"strconv"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// delegations declares the members that class delegation implements, as
// in class A(b: I) : I by b: each member of I and its superinterfaces
// that A doesn't declare itself becomes a method of A that calls the
// member on the delegate. As in kotlinc, the members of Kotlin interfaces
// are delegated whether abstract or not, and of Java interfaces only the
// abstract ones. It runs after signatures are resolved, before omitted
// types are inferred, which may call the delegated members.
func (c *Checker) delegations() {
	for _, d := range c.classes {
		cls := d.Sym
		this := cls.This()
		// The members each delegation supplies, by name and parameters,
		// to report one that two supply.
		from := map[string]*syntax.SuperType{}
		fromFun := map[string]*types.FunSym{} // the member of from's
		n := 0
		for _, st := range d.Supers {
			if t, ok := c.delegatedTwice[st]; ok && st.Delegate != nil {
				// I by a, I by b: K2 has the members of both, which the
				// class must override (MANY_IMPL_MEMBER_NOT_IMPLEMENTED).
				c.twiceDelegated(d, t.C, from)
				continue
			}
			if st.Delegate == nil || st.T.K != types.Class || !st.T.C.Interface {
				continue
			}
			st.Field = "$$delegate_" + strconv.Itoa(n)
			if cp := delegateProp(d, st.Delegate); cp != nil {
				st.Field = cp.Name // kotlinc reads the property's field
			}
			n++
			var ms []*types.FunSym // the interface's methods, the most derived first
			st.T.C.Supertypes(func(s *types.ClassSym) bool {
				if s.Interface {
					for _, g := range append(delegable(s), delegableExts(s)...) {
						if !slicesContainsSame(c, this, ms, g) {
							ms = append(ms, g)
						}
					}
				}
				return true
			})
			for _, g := range ms {
				if c.ownMethod(d, this, g) {
					continue
				}
				// As many type parameters: fun a(x: Int) and fun <T> a(x:
				// Int) are different members, which clash only on the JVM.
				key := g.Name + "/" + strconv.Itoa(len(g.TypeParams)) + paramKey(g)
				if g.Ext {
					key = "ext " + key + " " + g.Recv.String()
				}
				if other := from[key]; other != nil && other != st {
					if og := fromFun[key]; og == nil || c.sameParams(this, g, og) {
						c.errorf(d.P, "MANY_IMPL_MEMBER_NOT_IMPLEMENTED", "class '%s' must override '%s' because it inherits multiple implementations for it", cls.DisplayName(), g.Name)
						continue
					}
					// Of other parameter types, as the class sees them,
					// foo(List<String>) of Foo<String> by f and
					// foo(List<Int>) of Bar<Int> by b: two members to K2,
					// which both delegate, and clash on the JVM
					// (jvm/duplicateJvmSignature/erasure/delegateToTwoTraits.kt).
				} else {
					from[key], fromFun[key] = st, g
				}
				f := c.delegatedFun(d, st, g, "")
				if f.Ext {
					if cls.ExtMethods == nil {
						cls.ExtMethods = map[string][]*types.FunSym{}
					}
					cls.ExtMethods[f.Name] = append(cls.ExtMethods[f.Name], f)
					continue
				}
				cls.Methods[f.Name] = append(cls.Methods[f.Name], f)
			}
			c.delegatedProps(d, st, from)
			c.delegatedExtProps(d, st, from)
		}
	}
}

// twiceDelegated reports the functions of interface it, which a
// supertype appearing twice delegates to again, that a delegation before
// it supplies (see from in delegations).
func (c *Checker) twiceDelegated(d *syntax.ClassDecl, it *types.ClassSym, from map[string]*syntax.SuperType) {
	this := d.Sym.This()
	var ms []*types.FunSym
	it.Supertypes(func(s *types.ClassSym) bool {
		if s.Interface {
			for _, g := range delegable(s) {
				if !slicesContainsSame(c, this, ms, g) {
					ms = append(ms, g)
				}
			}
		}
		return true
	})
	for _, g := range ms {
		key := g.Name + "/" + strconv.Itoa(len(g.TypeParams)) + paramKey(g)
		if from[key] != nil && !c.ownMethod(d, this, g) {
			c.errorf(d.P, "MANY_IMPL_MEMBER_NOT_IMPLEMENTED", "class '%s' must override '%s' because it inherits multiple implementations for it", d.Sym.DisplayName(), g.Name)
		}
	}
}

// defaultImpls declares the methods that a class needs to inherit the
// members with bodies of Kotlin interfaces on the class path. Those
// compiled without JVM default methods, as the standard library's are,
// have abstract methods, and their bodies are static methods of a class
// I$DefaultImpls, which take the instance first: as with kotlinc, the
// class gets a method that calls it, unless it or a superclass implements
// the member. So do the program's interfaces compiled without JVM default
// methods (-jvm-default=disable). A member that an interface closer to
// the class overrides without a body has none.
func (c *Checker) defaultImpls() {
	for _, d := range c.classes {
		cls := d.Sym
		if cls.Interface {
			// Also an interface with JVM default methods: as with kotlinc,
			// its DefaultImpls class calls the bodies it inherits from
			// interfaces without them, such as CoroutineContext.Element's.
			if cls.HasDefaultImpls() || cls.JVMDefault {
				c.forwarders(d)
			}
			continue
		}
		this := cls.This()
		abstract := map[string]bool{} // overridden without a body
		cls.Supertypes(func(s *types.ClassSym) bool {
			program := !s.External && s.HasDefaultImpls()
			if !s.External && !s.Interface {
				// The class's or a superclass's abstract override of a
				// member has no body to call: abstract class C : I {
				// abstract override fun f() }.
				declaredAbstract(s, abstract)
				return true
			}
			if !program && (!s.External || !s.Interface || s.KotlinName == "" || s.Java != nil || s.JVMDefault) {
				// A JVMDefault interface's bodies are default methods,
				// which classes inherit, also if it has a DefaultImpls
				// class (-jvm-default=enable).
				return true
			}
			var impls *types.ClassSym
			for _, g := range append(delegable(s), delegableExts(s)...) {
				key := g.Name + paramKey(g)
				if g.Ext {
					key = "ext " + key + " " + c.memberSubst(this, s).Apply(g.Recv).String()
				}
				if g.Abstract {
					abstract[key] = true
					continue
				}
				if abstract[key] || c.implemented(cls, this, g) || forwardedAbove(cls, s) {
					continue
				}
				name := s.Name + "$DefaultImpls"
				if !program {
					if impls == nil {
						if impls = c.u.ext.class(name); impls == nil {
							return true
						}
						impls.Ensure()
					}
					if !hasImpl(impls, g) {
						continue
					}
				}
				f := c.delegatedFun(d, nil, g, "")
				f.Decl.(*syntax.Delegated).Impls = name
				if f.Ext {
					if cls.ExtMethods == nil {
						cls.ExtMethods = map[string][]*types.FunSym{}
					}
					cls.ExtMethods[f.Name] = append(cls.ExtMethods[f.Name], f)
					continue
				}
				cls.Methods[f.Name] = append(cls.Methods[f.Name], f)
			}
			// And its properties' accessors.
			for _, p := range memberProps(s) {
				key := "prop " + p.name
				if p.getter.Abstract {
					abstract[key] = true
					continue
				}
				if abstract[key] || c.propImplemented(cls, s, p.name) || forwardedAbove(cls, s) {
					continue
				}
				if !program && !c.inImpls(s, &impls, p.getter) {
					continue
				}
				c.delegateProp(d, s, nil, s.Name+"$DefaultImpls", p, c.memberSubst(this, s).Apply(p.t))
			}
			for _, p := range delegableExtProps(s) {
				recv := c.memberSubst(this, s).Apply(p.getter.Recv)
				key := "ext prop " + p.name + " " + recv.String()
				if p.getter.Abstract {
					abstract[key] = true
					continue
				}
				if abstract[key] || c.extPropImplemented(cls, this, s, p.name, recv) || forwardedAbove(cls, s) {
					continue
				}
				if !program && !c.inImpls(s, &impls, p.getter) {
					continue
				}
				c.delegateExtProp(d, nil, s.Name+"$DefaultImpls", p)
			}
			return true
		})
	}
}

// samImpls reports whether a lambda or function value converted to fun
// interface cls is an object of a class with methods that call bodies in
// DefaultImpls classes, as kotlinc's: whether cls or an interface it
// extends, compiled without JVM default methods, has a member with a
// body. settleSAMImpls then finds the methods.
func (c *Checker) samImpls(cls *types.ClassSym) bool {
	if cls == nil || cls.SAMImpls() != nil || slices.Contains(c.samIfaces, cls) {
		return cls != nil
	}
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s.HasDefaultImpls() {
			concrete := func(g *types.FunSym) bool { return !g.Abstract }
			accessor := func(p memberProp) bool { return !p.getter.Abstract }
			found = slices.ContainsFunc(delegable(s), concrete) || slices.ContainsFunc(delegableExts(s), concrete) ||
				slices.ContainsFunc(memberProps(s), accessor) || slices.ContainsFunc(delegableExtProps(s), func(p extProp) bool { return !p.getter.Abstract })
		}
		return !found
	})
	if found {
		c.samIfaces = append(c.samIfaces, cls)
	}
	return found
}

// settleSAMImpls declares, for the interfaces samImpls found in the file,
// a class that implements each, whose members are those that the classes
// of lambdas converted to it have: see types.ClassSym.SAMImpls.
func (c *Checker) settleSAMImpls() {
	saved := c.classes
	for _, cls := range c.samIfaces {
		if cls.SAMImpls() != nil {
			continue
		}
		t := cls.This()
		sym := &types.ClassSym{Name: cls.Name + "$sam", TypeParams: cls.TypeParams, Super: c.u.ext.class("java/lang/Object"),
			Interfaces: []*types.ClassSym{cls}, Supers: []types.Type{t}, Final: true, Methods: map[string][]*types.FunSym{}}
		d := &syntax.ClassDecl{Sym: sym}
		sym.Decl = d
		c.classes = []*syntax.ClassDecl{d}
		c.defaultImpls()
		c.settleDelegated()
		cls.SetSAMImpls(d)
	}
	c.classes, c.samIfaces = saved, nil
}

// inImpls reports whether the DefaultImpls class of class-path interface
// s, which *impls caches, has the body of its member g.
func (c *Checker) inImpls(s *types.ClassSym, impls **types.ClassSym, g *types.FunSym) bool {
	if *impls == nil {
		if *impls = c.u.ext.class(s.Name + "$DefaultImpls"); *impls == nil {
			return false
		}
		(*impls).Ensure()
	}
	return hasImpl(*impls, g)
}

// propImplemented reports whether class cls has a property name that
// isn't abstract, declared in a class that inherits interface s's or in
// a superclass, as implemented does for methods. A superclass's call of
// the body of an interface that s extends doesn't count: s's overrides it.
func (c *Checker) propImplemented(cls, s *types.ClassSym, name string) bool {
	found := false
	cls.Supertypes(func(o *types.ClassSym) bool {
		if o == s || o.Interface && !o.IsSubclassOf(s) {
			return true
		}
		if p := o.Prop(name); p != nil {
			found = !p.Abstract && !overriddenBody(p.Decl, s)
		} else if o.External {
			o.Ensure()
			if kp := o.KProps[name]; kp != nil {
				found = !kp.Getter.Abstract
			}
		}
		return !found
	})
	return found
}

// overriddenBody reports whether decl is a call of the body of a member
// of an interface that interface s extends.
func overriddenBody(decl any, s *types.ClassSym) bool {
	dl, ok := decl.(*syntax.Delegated)
	return ok && dl.Impls != "" && dl.Target.Owner != s && s.IsSubclassOf(dl.Target.Owner)
}

// extPropImplemented reports whether class cls, whose type is this, has
// an extension property name of receiver type recv that isn't abstract,
// as propImplemented does other properties.
func (c *Checker) extPropImplemented(cls *types.ClassSym, this types.Type, s *types.ClassSym, name string, recv types.Type) bool {
	found := false
	cls.Supertypes(func(o *types.ClassSym) bool {
		if o == s || o.Interface && !o.IsSubclassOf(s) {
			return true
		}
		o.Ensure()
		for _, g := range o.ExtProps[name] {
			if !g.Abstract && !overriddenBody(g.Decl, s) && c.sameType(c.memberSubst(this, o).Apply(g.Recv), recv) {
				found = true
			}
		}
		return !found
	})
	return found
}

// forwardedAbove reports whether a superclass of class cls, a Kotlin
// class, implements interface s: it has the methods that call the bodies
// in s's DefaultImpls, which the metadata of one on the class path
// doesn't list, as AbstractCoroutineContextElement's get, fold, minusKey
// and plus, and which one of the program may not have been given yet.
func forwardedAbove(cls *types.ClassSym, s *types.ClassSym) bool {
	for sc := cls.Super; sc != nil; sc = sc.Super {
		if (!sc.External || sc.KotlinName != "") && sc.IsSubclassOf(s) {
			return true
		}
	}
	return false
}

// forwarders finds the members with bodies that interface d, compiled
// without JVM default methods, inherits from other such interfaces and
// doesn't override: its DefaultImpls class has static methods that call
// theirs.
func (c *Checker) forwarders(d *syntax.ClassDecl) {
	cls := d.Sym
	seen := map[string]bool{} // overridden, or forwarded
	this := cls.This()
	extKey := func(s *types.ClassSym, g *types.FunSym) string {
		return "ext " + g.Name + paramKey(g) + " " + c.memberSubst(this, s).Apply(g.Recv).String()
	}
	for _, g := range delegable(cls) {
		seen[g.Name+paramKey(g)] = true
	}
	for _, g := range delegableExts(cls) {
		seen[extKey(cls, g)] = true
	}
	for _, p := range memberProps(cls) {
		seen["prop "+p.name] = true
	}
	for _, p := range delegableExtProps(cls) {
		seen["ext prop "+p.name+" "+p.getter.Recv.String()] = true
	}
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s == cls || !s.HasDefaultImpls() {
			return true
		}
		name := s.Name + "$DefaultImpls"
		var impls *types.ClassSym
		if s.External {
			if impls = c.u.ext.class(name); impls == nil {
				return true
			}
			impls.Ensure()
		}
		// overridden reports whether cls or an interface between it and
		// s declares a member that match finds: an override of a member
		// of s, whose body or forwarder, if it has one, is the one cls
		// has.
		overridden := func(match func(o *types.ClassSym) bool) bool {
			found := false
			cls.Supertypes(func(o *types.ClassSym) bool {
				found = o != s && o.Interface && o.IsSubclassOf(s) && match(o)
				return !found
			})
			return found
		}
		recv := func(g *types.FunSym) types.Type { return c.memberSubst(this, g.Owner).Apply(g.Recv) }
		sameFun := func(g *types.FunSym) func(o *types.ClassSym) bool {
			return func(o *types.ClassSym) bool {
				return slices.ContainsFunc(append(delegable(o), delegableExts(o)...), func(h *types.FunSym) bool {
					return h.Name == g.Name && c.sameParams(this, h, g) && (!g.Ext || c.sameType(recv(h), recv(g)))
				})
			}
		}
		forward := func(key string, gs ...*types.FunSym) {
			if seen[key] {
				return
			}
			seen[key] = true
			if gs[0].Abstract || impls != nil && !hasImpl(impls, gs[0]) {
				return
			}
			for _, g := range gs {
				if g != nil {
					d.Forwarders = append(d.Forwarders, syntax.ImplsForwarder{Fun: g, Of: s, Impls: name})
				}
			}
		}
		for _, g := range delegable(s) {
			if !overridden(sameFun(g)) {
				forward(g.Name+paramKey(g), g)
			}
		}
		for _, g := range delegableExts(s) {
			if !overridden(sameFun(g)) {
				forward(extKey(s, g), g)
			}
		}
		for _, p := range memberProps(s) {
			declares := func(o *types.ClassSym) bool {
				return slices.ContainsFunc(memberProps(o), func(q memberProp) bool { return q.name == p.name })
			}
			if !overridden(declares) {
				forward("prop "+p.name, propGetter(s, p), p.setter)
			}
		}
		for _, p := range delegableExtProps(s) {
			declares := func(o *types.ClassSym) bool {
				return slices.ContainsFunc(delegableExtProps(o), func(q extProp) bool {
					return q.name == p.name && c.sameType(recv(q.getter), recv(p.getter))
				})
			}
			if overridden(declares) {
				continue
			}
			forward("ext prop "+p.name+" "+c.memberSubst(this, s).Apply(p.getter.Recv).String(), p.getter, p.getter.ExtSetter)
		}
		return true
	})
}

// hasImpl reports whether DefaultImpls class impls has the body of
// interface member g: a static method with its name that takes the
// instance and its parameters.
func hasImpl(impls *types.ClassSym, g *types.FunSym) bool {
	n := len(g.Params) + 1 // and the interface's instance
	if g.Ext {
		n++ // and the receiver of a member extension: val T.prop
	}
	if g.Suspend {
		n++ // and the continuation
	}
	for _, h := range impls.Statics[g.JVM()] {
		// A composable's takes the Composer and the change flags too.
		if len(h.Params) == n || g.Composable && len(h.Params) > n {
			return true
		}
	}
	return false
}

// delegateProp returns the constructor property that a delegate is, if
// it is a val: class A(val b: I) : I by b.
func delegateProp(d *syntax.ClassDecl, x syntax.Expr) *syntax.CtorParam {
	id, ok := x.(*syntax.Ident)
	if !ok {
		return nil
	}
	for _, cp := range d.CtorParams {
		if cp.Name == id.Name && cp.IsProp && !cp.Mutable {
			return cp
		}
	}
	return nil
}

// declaredAbstract adds to abstract the abstract methods and properties
// that the program's class s declares, whose types are written, by the
// keys of defaultImpls. Unlike delegable and memberProps, it infers no
// omitted types, which are inferred in declaration order, as K2 does:
// the order decides whether x.f() may invoke a property f of function
// type (IMPLICIT_PROPERTY_TYPE_MAKES_BEHAVIOR_ORDER_DEPENDANT).
func declaredAbstract(s *types.ClassSym, abstract map[string]bool) {
	cd, ok := s.Decl.(*syntax.ClassDecl)
	if !ok {
		return
	}
	for _, m := range cd.Members {
		switch m := m.(type) {
		case *syntax.FunDecl:
			if m.Recv == nil && m.Sym != nil && m.Visibility != syntax.Private && m.Sym.Abstract {
				abstract[m.Name+paramKey(m.Sym)] = true
			}
		case *syntax.PropDecl:
			if m.Recv == nil && m.Sym != nil && m.Sym.Abstract {
				abstract["prop "+m.Name] = true
			}
		}
	}
}

// delegable returns the methods of interface s that delegation
// implements, in a stable order: declaration order for the program's
// interfaces.
func delegable(s *types.ClassSym) []*types.FunSym {
	var out []*types.FunSym
	if cd, ok := s.Decl.(*syntax.ClassDecl); ok && !s.External {
		for _, m := range cd.Members {
			if fd, ok := m.(*syntax.FunDecl); ok && fd.Recv == nil && fd.Sym != nil && fd.Visibility != syntax.Private {
				ensureFun(fd.Sym)
				out = append(out, fd.Sym)
			}
		}
		return out
	}
	s.Ensure()
	names := make([]string, 0, len(s.Methods))
	for name := range s.Methods {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, g := range s.Methods[name] {
			switch {
			case g.Static, g.Unsupported, g.Platform, isAnyMember(g):
			case s.KotlinName == "" && !g.Abstract: // a Java default method
			default:
				out = append(out, g)
			}
		}
	}
	return out
}

// delegableExts returns the extension functions declared in interface s
// that delegation implements, as delegable does its other methods.
func delegableExts(s *types.ClassSym) []*types.FunSym {
	var out []*types.FunSym
	if cd, ok := s.Decl.(*syntax.ClassDecl); ok && !s.External {
		for _, m := range cd.Members {
			if fd, ok := m.(*syntax.FunDecl); ok && fd.Recv != nil && fd.Sym != nil && fd.Visibility != syntax.Private {
				ensureFun(fd.Sym)
				out = append(out, fd.Sym)
			}
		}
		return out
	}
	s.Ensure()
	names := make([]string, 0, len(s.ExtMethods))
	for name := range s.ExtMethods {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, g := range s.ExtMethods[name] {
			if !g.Static && !g.Unsupported {
				out = append(out, g)
			}
		}
	}
	return out
}

// isAnyMember reports whether g is equals, hashCode or toString, which
// delegation leaves to the class.
func isAnyMember(g *types.FunSym) bool {
	switch g.Name {
	case "equals":
		return len(g.Params) == 1
	case "hashCode", "toString":
		return len(g.Params) == 0
	}
	return false
}

// slicesContainsSame reports whether ms has a method that g overrides or
// is overridden by: one with its name and parameters.
func slicesContainsSame(c *Checker, this types.Type, ms []*types.FunSym, g *types.FunSym) bool {
	for _, f := range ms {
		if f.Name == g.Name && c.sameParams(this, f, g) {
			return true
		}
	}
	return false
}

// ownMethod reports whether class d declares a method that overrides g.
func (c *Checker) ownMethod(d *syntax.ClassDecl, this types.Type, g *types.FunSym) bool {
	for _, f := range methodsNamed(d.Sym, g) {
		if fd, ok := f.Decl.(*syntax.FunDecl); ok && (fd.Recv != nil) == g.Ext && c.sameParams(this, f, g) {
			return true
		}
	}
	return false
}

// delegatedFun creates the method of class d that calls g, a member of a
// supertype delegated by st, with g's signature as d sees it. g is the
// getter of extension property prop, if it isn't "".
func (c *Checker) delegatedFun(d *syntax.ClassDecl, st *syntax.SuperType, g *types.FunSym, prop string) *types.FunSym {
	cls := d.Sym
	composable := g.Composable
	impls := composable && c.u.compose && st == nil
	if impls {
		// The body of an interface compiled without default methods, in
		// its DefaultImpls class: a forwarder that passes the Composer
		// and the change flags on, as kotlinc's.
		composable = false
	}
	if composable && (!c.u.compose || !composableDelegable(cls, st, g)) {
		c.unsupported(d.P, "compose", "delegating composable function '%s' is not supported", g.Name)
		composable = false
	}
	sub := c.memberSubst(cls.This(), g.Owner)
	dl := &syntax.Delegated{Target: g, Super: st}
	f := &types.FunSym{Name: g.Name, JVMName: g.JVMName, TypeParams: g.TypeParams, Owner: cls, Decl: dl, Resolved: true,
		Ret: sub.Apply(g.Ret), Operator: g.Operator, Infix: g.Infix, Suspend: g.Suspend, Hidden: g.Hidden, Ext: g.Ext}
	if g.Ext {
		f.Recv = sub.Apply(g.Recv)
	}
	if g.Owner.Java != nil {
		// A Kotlin collection type's removeAt, Java's remove(int): as
		// with kotlinc, the class's member has the Kotlin name, which
		// codegen's collection bridges call.
		f.JVMName = ""
	}
	if g.Owner.Name == charSequence && !g.Ext {
		// CharSequence's get and length, charAt() and length() on the
		// JVM: as kotlinc's, the methods have the Kotlin names, and the
		// Java ones are bridges to them.
		switch {
		case g.Name == "charAt" && len(g.Params) == 1:
			f.Name, f.JVMName, f.Operator = "get", "", true
			f.Bridges = []string{"charAt(I)C"}
		case g.Name == "length" && len(g.Params) == 0:
			f.JVMName = "getLength"
			if cls.Value {
				f.JVMName += "-impl" // a static method, as the class's members
			}
			f.Bridges = []string{"length()I"}
		}
	}
	for _, p := range g.Contexts {
		f.Contexts = append(f.Contexts, &types.VarSym{Name: p.Name, Type: sub.Apply(p.Type), Kind: types.Param, Resolved: true})
	}
	defaults := false
	for _, p := range g.Params {
		f.Params = append(f.Params, &types.VarSym{Name: p.Name, Type: sub.Apply(p.Type), Kind: types.Param, Resolved: true,
			Vararg: p.Vararg, Default: p.Default})
		defaults = defaults || p.Default
	}
	if defaults {
		// Omitted arguments go through the interface's name$default method.
		f.DefaultsOf = g
		if g.DefaultsOf != nil {
			f.DefaultsOf = g.DefaultsOf
		}
	}
	if impls {
		f.Composable, f.ComposableGetter, f.Changed = true, g.ComposableGetter, g.Changed
	}
	dl.Sym = f
	d.Delegated = append(d.Delegated, dl)
	if composable {
		args := make([]syntax.Expr, len(f.Params))
		for i, p := range f.Params {
			id := &syntax.Ident{Name: p.Name}
			id.P = d.P
			args[i] = id
			if p.Vararg {
				sp := &syntax.Spread{X: id}
				sp.P = d.P
				args[i] = sp
			}
		}
		var body syntax.Expr
		if g.Ext {
			body = delegatedExtCall(d.P, c.delegateRead(d, st), g.Name, prop, args)
			f.ComposableGetter = prop != ""
		} else {
			m := &syntax.Member{X: c.delegateRead(d, st), Name: g.Name}
			call := &syntax.Call{Fun: m, Args: args}
			m.P, call.P = d.P, d.P
			body = call
		}
		slots := len(f.Params) + 1
		if g.Ext {
			slots++
		}
		c.composableDelegated(d, dl, body, slots)
	}
	return f
}

// delegatedExtCall returns the call of member extension name of the
// delegate, read by delegate, with args, or the read of its extension
// property prop, if not "", whose getter name is, on the receiver of the
// delegated member extension of the same name whose body it is:
//
//	kotlin.with(delegate) { this@name.name(args) }
//	kotlin.with(delegate) { this@name.prop }
func delegatedExtCall(p syntax.Pos, delegate syntax.Expr, name, prop string, args []syntax.Expr) syntax.Expr {
	recv := &syntax.This{Label: name}
	m := &syntax.Member{X: recv, Name: name}
	var call syntax.Expr = &syntax.Call{Fun: m, Args: args}
	if prop != "" {
		m.Name, call = prop, m
	}
	l := &syntax.Lambda{Label: "with", Body: &syntax.Block{Stmts: []syntax.Stmt{&syntax.ExprStmt{X: call}}}}
	kotlin := &syntax.Ident{Name: "kotlin"}
	with := &syntax.Member{X: kotlin, Name: "with"}
	x := &syntax.Call{Fun: with, Args: []syntax.Expr{delegate, l}, Ungrouped: true}
	recv.P, m.P, l.P, kotlin.P, with.P, x.P = p, p, p, p, p, p
	if c, ok := call.(*syntax.Call); ok {
		c.P = p
	}
	return x
}

// composableDelegable reports whether kc compiles member g of the
// interface that st delegates to as a composable member of class cls,
// as Compose's plugin does (see composableDelegated): not one that calls
// the body of a DefaultImpls class.
func composableDelegable(cls *types.ClassSym, st *syntax.SuperType, g *types.FunSym) bool {
	return st != nil
}

// delegateRead returns the read of the delegate of st in a member of
// class d: its field, generated as the field's read.
func (c *Checker) delegateRead(d *syntax.ClassDecl, st *syntax.SuperType) syntax.Expr {
	this := &syntax.This{}
	this.P, this.T = d.P, d.Sym.This()
	x := &syntax.Checked{X: this, Delegate: st}
	x.P, x.T = d.P, st.T
	return x
}

// composableDelegated makes the method of dl, a delegated member of class
// d whose target is composable, a composable function of the class whose
// body is body, a call of the target on the delegate, as Compose's plugin
// compiles it: kotlinc's frontend declares the member as an override, and
// the plugin gives it a restart group, if it can't be overridden, and
// passes the Composer and its parameters' change flags on, as it does a
// function's that it declares. slots is the number of its change flags'
// slots, with the class's. The class's checks check the body.
func (c *Checker) composableDelegated(d *syntax.ClassDecl, dl *syntax.Delegated, body syntax.Expr, slots int) {
	f := dl.Sym
	f.Composable = true
	f.Changed = types.ChangedInts(slots)
	fd := &syntax.FunDecl{P: d.P, End: d.P, Name: f.Name, Sym: f, ExprBody: body, Generated: true}
	fd.Override = true
	anno := syntax.Annotation{P: d.P, Name: composePkg + ".Composable", Implicit: true}
	if cls := c.u.ext.class("androidx/compose/runtime/Composable"); cls != nil {
		anno.Class = cls
	}
	fd.Annotations = []syntax.Annotation{anno}
	if f.Ext {
		t := f.Recv
		fd.Recv = &syntax.TypeRef{P: d.P, Known: &t}
		fd.RecvSym = &types.VarSym{Name: "$this$" + f.Name, Type: t, Kind: types.Param, Decl: fd}
	}
	for _, p := range f.Contexts {
		t := p.Type
		fd.Contexts = append(fd.Contexts, &syntax.Param{P: d.P, Name: p.Name, Sym: p, Type: &syntax.TypeRef{P: d.P, Known: &t}})
	}
	for _, p := range f.Params {
		t := p.Type
		if p.Vararg {
			t = types.StoredElem(t)
		}
		fd.Params = append(fd.Params, &syntax.Param{P: d.P, Name: p.Name, Vararg: p.Vararg, Sym: p, Type: &syntax.TypeRef{P: d.P, Known: &t}})
	}
	dl.Fun = fd
}

// settleDelegated completes the members that delegations, defaultImpls and
// forwarders gave the file's classes, once boxedReturns has found which of
// the members they implement and call return boxes: whether their own
// results are boxed, as an override's, and the bridges they need.
func (c *Checker) settleDelegated() {
	for _, d := range c.classes {
		cls := d.Sym
		for _, fw := range d.Forwarders {
			settleGetter(fw.Fun)
		}
		for _, dl := range d.Delegated {
			settleGetter(dl.Target)
		}
		accessors := map[*types.FunSym]bool{}
		for _, v := range cls.Props {
			if dl, ok := v.Decl.(*syntax.Delegated); ok && v.Owner == cls {
				accessors[v.Getter] = true
				if v.Setter != nil {
					accessors[v.Setter] = true
				}
				c.boxedGetter(cls, v)
				c.delegatedPropBridges(cls, v, dl)
			}
		}
		for _, dl := range d.Delegated {
			switch f := dl.Sym; {
			case accessors[f]:
			case dl.ExtProp == "":
				c.boxedRet(cls, f)
				c.delegatedBridges(cls, f)
			case slices.Contains(cls.ExtProps[dl.ExtProp], f): // not a setter
				c.boxedExtGetter(cls, dl.ExtProp, f)
				c.delegatedExtBridges(cls, dl.ExtProp, f)
			}
		}
	}
}

// settleGetter sets BoxedRet on f if it is the getter that memberProps
// made for a property of the program whose getter returns a box.
func settleGetter(f *types.FunSym) {
	if f == nil || f.Decl != nil || f.Ext || len(f.Params) > 0 || !f.Ret.IsPrimitive() || f.Owner == nil || f.Owner.External {
		return
	}
	cd, ok := f.Owner.Decl.(*syntax.ClassDecl)
	if !ok {
		return
	}
	for _, m := range cd.Members {
		if pd, ok := m.(*syntax.PropDecl); ok && pd.Recv == nil && pd.Sym != nil && types.GetterName(pd.Name) == f.Name {
			f.BoxedRet = f.BoxedRet || pd.Sym.BoxedGetter
		}
	}
}

// delegatedPropBridges records the bridges that the accessors of property
// v, which dl implements in class cls, need: one for each overridden
// accessor whose descriptor differs.
func (c *Checker) delegatedPropBridges(cls *types.ClassSym, v *types.VarSym, dl *syntax.Delegated) {
	add := func(f *types.FunSym, od string) {
		if od != "" && od != types.InstanceJVM(f)+types.FunDesc(f) && !contains(f.Bridges, od) {
			f.Bridges = append(f.Bridges, od)
		}
	}
	// A composable getter's descriptor has the Composer, which only the
	// target's has here.
	if dl.Target.Owner.Java == nil {
		add(v.Getter, dl.Target.JVM()+types.FunDesc(dl.Target))
	}
	for _, o := range c.overriddenProps(cls, v) {
		if o.owner.Java != nil {
			continue // a collection type's size() is a bridge that codegen adds
		}
		add(v.Getter, o.getter)
		if v.Setter != nil {
			add(v.Setter, o.setter)
		}
	}
}

// delegatedExtBridges does the same for get, the getter of extension
// property name, and its setter.
func (c *Checker) delegatedExtBridges(cls *types.ClassSym, name string, get *types.FunSym) {
	for _, o := range c.overriddenExtProps(cls, name, get) {
		if od := o.JVM() + memberDesc(o); od != get.JVM()+memberDesc(get) && !contains(get.Bridges, od) {
			get.Bridges = append(get.Bridges, od)
		}
		if set, ost := get.ExtSetter, o.ExtSetter; set != nil && ost != nil {
			if od := ost.JVM() + memberDesc(ost); od != set.JVM()+memberDesc(set) && !contains(set.Bridges, od) {
				set.Bridges = append(set.Bridges, od)
			}
		}
	}
}

// delegatedBridges records the bridges that a delegated method needs, as
// an override's: one for each overridden method whose erasure differs.
func (c *Checker) delegatedBridges(cls *types.ClassSym, f *types.FunSym) {
	own := types.InstanceJVM(f) + memberDesc(f)
	for _, o := range c.overridden(cls, f) {
		ensureFun(o) // its descriptor needs its return type
		if od := o.JVM() + memberDesc(o); od != own && !contains(f.Bridges, od) {
			f.Bridges = append(f.Bridges, od)
			if f.BridgeOf == nil {
				f.BridgeOf = map[string]*types.FunSym{}
			}
			f.BridgeOf[od] = o
		}
	}
}

// delegatedProps declares the properties of the interface delegated by
// st that class d doesn't declare: each gets a getter, and a var a
// setter, that call the delegate's.
func (c *Checker) delegatedProps(d *syntax.ClassDecl, st *syntax.SuperType, from map[string]*syntax.SuperType) {
	cls := d.Sym
	this := cls.This()
	seen := map[string]bool{}
	st.T.C.Supertypes(func(s *types.ClassSym) bool {
		if !s.Interface {
			return true
		}
		for _, p := range memberProps(s) {
			if seen[p.name] {
				continue // overridden in a subinterface
			}
			seen[p.name] = true
			if own := cls.Prop(p.name); own != nil {
				if _, ok := own.Decl.(*syntax.Delegated); !ok {
					continue // declared by the class
				}
			}
			key := "prop " + p.name
			if other := from[key]; other != nil && other != st {
				c.errorf(d.P, "MANY_IMPL_MEMBER_NOT_IMPLEMENTED", "class '%s' must override '%s' because it inherits multiple implementations for it", cls.DisplayName(), p.name)
				continue
			}
			from[key] = st
			composable := composableProp(s, p)
			if composable && (!c.u.compose || p.setter != nil) {
				c.unsupported(d.P, "compose", "delegating composable property '%s' is not supported", p.name)
				continue
			}
			c.delegateProp(d, s, st, "", p, c.memberSubst(this, s).Apply(p.t))
			if composable {
				v := cls.Props[len(cls.Props)-1]
				v.Composable = true
				v.Getter.ComposableGetter = true
				m := &syntax.Member{X: c.delegateRead(d, st), Name: p.name}
				m.P = d.P
				c.composableDelegated(d, v.Getter.Decl.(*syntax.Delegated), m, 1)
			}
		}
		return true
	})
}

// composableProp reports whether property p of interface s has a
// composable getter.
func composableProp(s *types.ClassSym, p memberProp) bool {
	if q := s.Prop(p.name); q != nil && !s.External {
		return q.Composable
	}
	return p.getter != nil && p.getter.Composable
}

// propGetter returns the getter of property p of interface s: the
// program's composable property's own, which takes a Composer, or
// p.getter.
func propGetter(s *types.ClassSym, p memberProp) *types.FunSym {
	if q := s.Prop(p.name); q != nil && !s.External && q.Composable && q.Getter != nil {
		return q.Getter
	}
	return p.getter
}

// A memberProp is a property declared in a class, not an extension, by
// its name, type and accessors.
type memberProp struct {
	name           string
	t              types.Type
	getter, setter *types.FunSym
}

// memberProps returns the properties declared in interface s, the
// program's in declaration order.
func memberProps(s *types.ClassSym) []memberProp {
	var props []memberProp
	if cd, ok := s.Decl.(*syntax.ClassDecl); ok && !s.External {
		for _, m := range cd.Members {
			pd, ok := m.(*syntax.PropDecl)
			if !ok || pd.Recv != nil || pd.Sym == nil || pd.Visibility == syntax.Private {
				continue
			}
			p := pd.Sym
			ensureVar(p)
			get := &types.FunSym{Name: types.GetterName(p.Name), Owner: s, Ret: p.Type, Resolved: true, Abstract: p.Abstract}
			var set *types.FunSym
			if p.Mutable {
				set = &types.FunSym{Name: types.SetterName(p.Name), Owner: s, Ret: types.UnitType, Resolved: true, Abstract: p.Abstract,
					Params: []*types.VarSym{{Name: "value", Type: p.Type, Kind: types.Param, Resolved: true}}}
			}
			props = append(props, memberProp{p.Name, p.Type, get, set})
		}
		return props
	}
	s.Ensure()
	names := make([]string, 0, len(s.KProps))
	for name := range s.KProps {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		kp := s.KProps[name]
		props = append(props, memberProp{name, kp.Getter.Ret, kp.Getter, kp.Setter})
	}
	return props
}

// delegateProp declares property p of interface s in class d, of type t
// there: its getter, and a var's setter, call the delegate's of st, or
// the bodies in DefaultImpls class impls.
func (c *Checker) delegateProp(d *syntax.ClassDecl, s *types.ClassSym, st *syntax.SuperType, impls string, p memberProp, t types.Type) {
	cls := d.Sym
	get := &types.FunSym{Name: p.getter.Name, JVMName: p.getter.JVMName, Owner: cls, Ret: t, Resolved: true}
	mapped := s.Java != nil // Kotlin's collection type: size is getSize()
	if mapped {
		get.Name, get.JVMName = types.GetterName(p.name), ""
	}
	dl := &syntax.Delegated{Sym: get, Target: p.getter, Super: st, Impls: impls}
	get.Decl = dl
	d.Delegated = append(d.Delegated, dl)
	composable := impls != "" && composableProp(s, p) && c.u.compose
	if composable {
		// A forwarder that passes the Composer and the change flags on,
		// as kotlinc's: see delegatedFun.
		get.Composable, get.ComposableGetter, get.Changed = true, true, types.ChangedInts(1)
		dl.Target = propGetter(s, p) // which takes the Composer
	}
	v := &types.VarSym{Name: p.name, Type: t, Kind: types.Prop, Mutable: p.setter != nil, Owner: cls, Decl: dl,
		Resolved: true, Getter: get, Composable: composable}
	cls.Props = append(cls.Props, v)
	if p.setter != nil {
		set := &types.FunSym{Name: p.setter.Name, JVMName: p.setter.JVMName, Owner: cls, Ret: types.UnitType, Resolved: true,
			Params: []*types.VarSym{{Name: "value", Type: t, Kind: types.Param, Resolved: true}}}
		sdl := &syntax.Delegated{Sym: set, Target: p.setter, Super: st, Impls: impls}
		set.Decl = sdl
		v.Setter = set // and no field
		d.Delegated = append(d.Delegated, sdl)
	}
}

// delegatedExtProps declares the extension properties of the interface
// delegated by st that class d doesn't declare, as delegatedProps does
// its other properties: each gets a getter, and a var a setter, that call
// the delegate's, in the class's ExtProps.
func (c *Checker) delegatedExtProps(d *syntax.ClassDecl, st *syntax.SuperType, from map[string]*syntax.SuperType) {
	cls := d.Sym
	this := cls.This()
	recv := func(g *types.FunSym) types.Type { return c.memberSubst(this, g.Owner).Apply(g.Recv) }
	declared := func(gs []*types.FunSym, g *types.FunSym) bool {
		return slices.ContainsFunc(gs, func(f *types.FunSym) bool { return c.sameType(recv(f), recv(g)) })
	}
	var props []extProp // the most derived first
	seen := map[string][]*types.FunSym{}
	st.T.C.Supertypes(func(s *types.ClassSym) bool {
		if !s.Interface {
			return true
		}
		for _, p := range delegableExtProps(s) {
			if !declared(seen[p.name], p.getter) {
				seen[p.name] = append(seen[p.name], p.getter)
				props = append(props, p)
			}
		}
		return true
	})
	for _, p := range props {
		own := slices.DeleteFunc(slices.Clone(cls.ExtProps[p.name]), func(f *types.FunSym) bool {
			_, ok := f.Decl.(*syntax.Delegated)
			return ok
		})
		if declared(own, p.getter) {
			continue
		}
		key := "ext prop " + p.name + " " + recv(p.getter).String()
		if other := from[key]; other != nil && other != st {
			c.errorf(d.P, "MANY_IMPL_MEMBER_NOT_IMPLEMENTED", "class '%s' must override '%s' because it inherits multiple implementations for it", cls.DisplayName(), p.name)
			continue
		}
		from[key] = st
		c.delegateExtProp(d, st, "", p)
	}
}

// delegateExtProp declares extension property p of an interface in class
// d, as delegateProp does a property that isn't an extension, in the
// class's ExtProps.
func (c *Checker) delegateExtProp(d *syntax.ClassDecl, st *syntax.SuperType, impls string, p extProp) {
	cls := d.Sym
	get := c.delegatedFun(d, st, p.getter, p.name)
	dl := d.Delegated[len(d.Delegated)-1]
	dl.ExtProp, dl.Impls = p.name, impls
	if p.getter.ExtSetter != nil {
		get.ExtSetter = c.delegatedFun(d, st, p.getter.ExtSetter, "")
		dl := d.Delegated[len(d.Delegated)-1]
		dl.ExtProp, dl.Impls = p.name, impls
	}
	if cls.ExtProps == nil {
		cls.ExtProps = map[string][]*types.FunSym{}
	}
	cls.ExtProps[p.name] = append(cls.ExtProps[p.name], get)
}

// An extProp is an extension property declared in a class, by its name
// and getter.
type extProp struct {
	name   string
	getter *types.FunSym
}

// delegableExtProps returns the extension properties declared in
// interface s that delegation implements, as delegable does its methods.
func delegableExtProps(s *types.ClassSym) []extProp {
	var out []extProp
	if cd, ok := s.Decl.(*syntax.ClassDecl); ok && !s.External {
		for _, m := range cd.Members {
			if pd, ok := m.(*syntax.PropDecl); ok && pd.Recv != nil && pd.Getter != nil && pd.Getter.Sym != nil && pd.Visibility != syntax.Private {
				ensureFun(pd.Getter.Sym)
				out = append(out, extProp{pd.Name, pd.Getter.Sym})
			}
		}
		return out
	}
	s.Ensure()
	names := make([]string, 0, len(s.ExtProps))
	for name := range s.ExtProps {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		for _, g := range s.ExtProps[name] {
			out = append(out, extProp{name, g})
		}
	}
	return out
}

// checkDelegates checks the delegates of a class's delegated interfaces:
// like the arguments of the superclass's constructor, they see the
// primary constructor's parameters and the class's nested classes and
// companion, but not its members.
func (c *Checker) checkDelegates(d *syntax.ClassDecl) {
	defer func() { c.lookupCls = nil }()
	for _, st := range d.Supers {
		if st.Delegate == nil {
			continue
		}
		c.state = state{scope: c.ctorScope(d.Sym), tparams: d.Sym.TypeParams, staticCls: d.Sym}
		c.inAnon(d.Sym)
		c.around = &state{cls: d.Sym, init: true}
		c.lookupCls = d.Sym
		want := st.T
		if t, ok := c.delegatedTwice[st]; ok {
			want = t
		}
		if want.K != types.Class || !want.C.Interface {
			want = noWant
		}
		t := c.value(st.Delegate, want)
		if want.K != types.Invalid {
			c.assignable(t, want, st.Delegate.Pos(), "TYPE_MISMATCH")
		}
	}
	c.delegationGenericSignatures(d)
	c.delegationToItself(d)
}

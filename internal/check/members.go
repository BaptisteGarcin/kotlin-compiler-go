package check

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

func (c *Checker) resolveSignatures() {
	for _, d := range c.file.Decls {
		switch d := d.(type) {
		case *syntax.FunDecl:
			c.resolveFun(d, nil)
		case *syntax.PropDecl:
			c.resolveProp(d, nil)
		}
	}
	for _, d := range c.classes {
		c.lookupCls = d.Sym
		c.resolveClass(d)
	}
	c.lookupCls = nil
}

func (c *Checker) resolveFun(d *syntax.FunDecl, owner *types.ClassSym) {
	sym := d.Sym
	if sym == nil {
		sym = &types.FunSym{Name: d.Name, JVMName: jvmName(&d.Modifiers, ""), Owner: owner, Decl: d, Hidden: d.Hidden() || companionExt(&d.Modifiers, d.Recv != nil),
			Module: c.internal(&d.Modifiers, owner, ""), Private: privateMethod(&d.Modifiers, owner)}
		d.Sym = sym
	}
	block := c.inBlock // a companion block's member
	c.inBlock = false
	if block {
		sym.Static, sym.CompanionBlock = true, true
		sym.Private = d.Visibility == syntax.Private
	}
	sym.Throws = c.throws(&d.Modifiers)
	if d.Plugin {
		// A plugin's types, as serialization's KSerializer<C<T>> of a
		// generic class C<T : Any> for a T without the bound, aren't
		// checked, as kotlinc's plugins write IR.
		saved := c.noBoundChecks
		c.noBoundChecks = true
		defer func() { c.noBoundChecks = saved }()
	}
	if d.Annotation {
		what := "member function"
		if owner == nil {
			what = "top level function"
		}
		c.errorf(d.PosOf("annotation", d.P), "WRONG_MODIFIER_TARGET", "modifier 'annotation' is not applicable to '%s'", what)
	}
	sym.TypeParams = c.declareTypeParams(d.TypeParams, sym, false)
	c.tparams = funTypeParams(sym, owner)
	if block {
		c.tparams = sym.TypeParams // a static member doesn't see its class's
	}
	defer func() { c.tparams = nil }()
	c.resolveBounds(d.TypeParams)
	if d.Recv != nil {
		c.declareRecv(d)
		sym.NoInferRecv = noInfer(d.Recv)
	}
	if d.CompanionRecv != nil {
		sym.CompanionRecv = c.resolveCompanionRecv(d.CompanionRecv, len(d.RecvAnnotations) > 0)
	}
	c.declareContexts(d, sym)
	if !block {
		c.memberModifiers(d.Modifiers, owner, d.P, "function '"+d.Name+"'")
	}
	if d.Find("", "JvmStatic") != nil {
		switch {
		case block:
			c.errorf(d.P, "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "only members in named objects and companion objects can be annotated with '@JvmStatic'")
		case owner == nil || !owner.Object || owner.Anonymous:
			c.errorf(d.P, "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "only members in named objects and companion objects can be annotated with '@JvmStatic'")
		case d.External && owner.CompanionOf != nil && owner.CompanionOf.Interface:
			c.errorf(d.P, "JVM_STATIC_ON_EXTERNAL_IN_INTERFACE", "'@JvmStatic' annotation cannot be used on 'external' members of interface companions")
		case owner.CompanionOf != nil && owner.CompanionOf.Interface && d.Visibility != syntax.Public:
			// JVM_STATIC_ON_NON_PUBLIC_MEMBER: an interface's static
			// methods are public.
			c.errorf(d.Find("", "JvmStatic").P, "JVM_STATIC_ON_NON_PUBLIC_MEMBER", jvmStaticNonPublic)
		case owner.CompanionOf != nil:
			// A static method of the outer class calls it: see staticStubs.
		case d.Override:
			c.errorf(d.P, "OVERRIDE_CANNOT_BE_STATIC", "override member cannot be '@JvmStatic' in an object")
		default:
			// Only a static method of the object's class, as kotlinc
			// writes it.
			sym.Static = true
		}
	}
	bodyless := d.Body == nil && d.ExprBody == nil
	sym.Abstract = d.Abstract || !block && owner != nil && owner.Interface && bodyless
	sym.Final = owner == nil || block || isFinal(d.Modifiers, owner)
	sym.Operator, sym.Infix = d.Operator, d.Infix
	// Written bare under import kotlin.internal.*, as kotlinx.coroutines does.
	sym.LowPriority = d.Find("", "internal.LowPriorityInOverloadResolution") != nil || d.Find("", "LowPriorityInOverloadResolution") != nil
	sym.Suspend = d.Suspend && c.coroutines(d.P)
	switch {
	case d.External:
		sym.External = c.external(d, owner, d.Abstract, d.P) && bodyless
	case sym.Abstract && !bodyless:
		c.errorf(d.P, "ABSTRACT_FUNCTION_WITH_BODY", "an abstract function cannot have a body")
	case !sym.Abstract && bodyless && (!d.Expect || block && !expectClass(owner)):
		name := "NON_ABSTRACT_FUNCTION_WITH_NO_BODY"
		if owner == nil {
			name = "NON_MEMBER_FUNCTION_NO_BODY"
		}
		c.errorf(d.P, name, "function '%s' must have a body", d.Name)
	case owner != nil && owner.Interface && bodyless && !d.Abstract && d.Visibility == syntax.Private:
		// Abstract, as it has no body, but no class can implement it.
		c.errorf(modPos(d.Written, "private", d.P), "PRIVATE_FUNCTION_WITH_NO_BODY", "private function '%s' in an interface must have a body", d.Name)
	}
	c.paramClashes(d.Contexts, d.Params)
	for _, p := range d.Params {
		p.Sym = c.paramSym(p, c.resolveType(p.Type), p)
		sym.Params = append(sym.Params, p.Sym)
	}
	c.checkVarargs(d.Params)
	c.declareEqualityBound(d, owner)
	c.composeFun(d, owner)
	if d.Once != nil {
		sym.Once = make([]bool, len(d.Params))
		for i, p := range d.Params {
			sym.Once[i] = d.Once[p.Name]
		}
	}
	if rc := c.u.rvContracts[d.Body]; rc != nil {
		sym.ResultOf = rvContractParams(rc.resultOf, d.Params)
		sym.Returned = rvContractParams(rc.returned, d.Params)
	}
	if d.InPlace != nil {
		sym.InPlace = make([]bool, len(d.Params))
		for i, p := range d.Params {
			sym.InPlace[i] = d.InPlace[p.Name]
		}
	}
	if d.AtLeastOnce != nil {
		sym.AtLeastOnce = make([]bool, len(d.Params))
		for i, p := range d.Params {
			sym.AtLeastOnce[i] = d.AtLeastOnce[p.Name]
		}
	}
	for _, e := range d.Calls {
		for i, p := range d.Params {
			if p.Name == e.Param && e.Kind == "AT_MOST_ONCE" {
				if sym.AtMostOnce == nil {
					sym.AtMostOnce = make([]bool, len(d.Params))
				}
				sym.AtMostOnce[i] = true
			}
		}
	}
	c.contractEffects(d, sym)
	if d.Infix && (block || d.CompanionRecv != nil) {
		c.checkInfix(d, nil) // no receiver at all
	} else if d.Infix {
		c.checkInfix(d, owner)
	}
	switch {
	case d.Ret != nil:
		sym.Ret, sym.Resolved = c.resolveType(d.Ret), true
		sym.NoInferRet = noInfer(d.Ret) // In<@NoInfer E> too
	case d.ExprBody == nil:
		sym.Ret, sym.Resolved = types.UnitType, true
	default:
		sym.Infer = c.lazily(&sym.Resolved, func() { c.inferFun(d) })
	}
	if d.Operator {
		c.checkOperatorDecl(d, owner, block || d.CompanionRecv != nil)
	}
	if d.Suspend {
		c.suspendTest(d)
	}
	if d.Inline {
		if block {
			c.inlineFun(d, nil) // copied as a top-level function's
		} else {
			c.inlineFun(d, owner)
		}
		c.nothingToInline(d)
	}
	c.inlineDecl(d, false)
	for _, tp := range d.TypeParams {
		switch {
		case !tp.Reified:
		case !d.Inline:
			c.errorf(tp.P, "REIFIED_TYPE_PARAMETER_NO_INLINE", "only type parameters of inline functions can be reified")
		case d.Override:
			// REIFIED_TYPE_PARAMETER_IN_OVERRIDE: a call through the
			// overridden function couldn't pass the type.
			c.errorf(tp.P, "REIFIED_TYPE_PARAMETER_IN_OVERRIDE", "override by a function with reified type parameter")
		case block:
		case virtualMember(d.Modifiers, owner):
			// Reported as a virtual inline member.
		case owner != nil && !copiedMember(d.Modifiers, owner):
			c.errorf(tp.P, "REIFIED_TYPE_PARAMETER_NO_INLINE", "only type parameters of inline functions can be reified") // an open member isn't inlined
		}
	}
}

// valueVararg reports a vararg parameter at p of a value class's type t,
// but an unsigned one's, which has no array class.
func (c *Checker) valueVararg(p syntax.Pos, t types.Type) {
	if t.K == types.Class && t.C.Value && !isUnsigned(t) {
		c.errorf(p, "FORBIDDEN_VARARG_PARAMETER_TYPE", "prohibited vararg parameter type '%s'", t)
	}
}

// paramSym creates the symbol of a function's or constructor's parameter
// of declared type t. A vararg parameter's type is an array of t.
func (c *Checker) paramSym(p *syntax.Param, t types.Type, decl any) *types.VarSym {
	sym := &types.VarSym{Name: p.Name, Type: t, Kind: types.Param, Decl: decl, Default: p.Default != nil,
		UnsafeVariance: p.Type != nil && p.Type.UnsafeVariance, NoInfer: noInfer(p.Type), Exact: p.Type != nil && p.Type.Exact}
	if p.External {
		c.errorf(p.ExternalP, "WRONG_MODIFIER_TARGET", "modifier 'external' is not applicable to 'value parameter'")
	}
	if p.Vararg {
		c.valueVararg(p.P, t)
		if nothingLike(t) {
			c.errorf(varargPos(p), "FORBIDDEN_VARARG_PARAMETER_TYPE", "forbidden vararg parameter type: %s", t)
		}
		sym.Vararg, sym.Type = true, types.VarargArray(t)
		if isUnsigned(t) && !t.N {
			// An unsigned array: UIntArray for UInt.
			sym.Type = types.InvalidType
			if a := c.u.ext.class(t.C.Name + "Array"); a != nil {
				sym.Type = types.ClassType(a)
			}
		}
	}
	return sym
}

// checkVarargs checks that at most one parameter is a vararg: of more,
// it reports each, as kotlinc does.
func (c *Checker) checkVarargs(ps []*syntax.Param) {
	n := 0
	for _, p := range ps {
		if p.Vararg {
			n++
		}
	}
	if n < 2 {
		return
	}
	for _, p := range ps {
		if p.Vararg {
			c.errorf(p.P, "MULTIPLE_VARARG_PARAMETERS", "multiple vararg-parameters are prohibited")
		}
	}
}

// memberModifiers checks the inheritance modifiers of a declaration.
func (c *Checker) memberModifiers(m syntax.Modifiers, owner *types.ClassSym, p syntax.Pos, what string) {
	switch {
	case owner == nil && (m.Open || m.Abstract || m.Override):
		c.errorf(p, "WRONG_MODIFIER_TARGET", "modifiers open, abstract and override are only allowed on members of classes")
	case owner != nil && m.Abstract && !owner.Abstract:
		name := "ABSTRACT_PROPERTY_IN_NON_ABSTRACT_CLASS"
		if strings.HasPrefix(what, "function ") {
			name = "ABSTRACT_FUNCTION_IN_NON_ABSTRACT_CLASS"
		}
		c.errorf(p, name, "abstract %s in non-abstract class '%s'", what, owner.DisplayName())
	}
}

// external reports the errors in an external function or accessor d of
// class owner, or of the top level if it is nil, and whether it has none.
// abstract is set if it or its property is abstract, declared at at.
func (c *Checker) external(d *syntax.FunDecl, owner *types.ClassSym, abstract bool, at syntax.Pos) bool {
	ok := true
	report := func(p syntax.Pos, name, msg string) {
		c.errorf(p, name, "%s", msg)
		ok = false
	}
	switch {
	case abstract:
		report(at, "EXTERNAL_DECLARATION_CANNOT_BE_ABSTRACT", "external declaration cannot be abstract")
	case owner != nil && owner.Interface:
		report(d.ExternalP, "EXTERNAL_DECLARATION_IN_INTERFACE", "members of interfaces cannot be external")
	case d.Inline:
		report(d.ExternalP, "EXTERNAL_DECLARATION_CANNOT_BE_INLINED", "inline functions cannot be external")
	}
	if hasBody(d) {
		report(d.ExternalP, "EXTERNAL_DECLARATION_CANNOT_HAVE_BODY", "external declaration cannot have a body")
	}
	return ok
}

// externalAccessors reports the errors in property d's external accessors,
// and marks those without errors external.
func (c *Checker) externalAccessors(d *syntax.PropDecl, owner *types.ClassSym) {
	reported := false // that the property is abstract
	for _, a := range []*syntax.FunDecl{d.Getter, d.Setter} {
		if a == nil || !a.External || a.Sym == nil {
			continue
		}
		ok := c.external(a, owner, d.Abstract && !reported, d.P)
		reported = true
		a.Sym.External = ok && !d.Abstract && !hasBody(a)
	}
}

// copiedMember reports whether calls of an inline member with these
// modifiers copy its body, as it can't be overridden: a final member of a
// class or object, or a private one of an interface (whose other members
// are open).
func copiedMember(m syntax.Modifiers, owner *types.ClassSym) bool {
	if owner.Interface {
		return m.Visibility == syntax.Private
	}
	// An override not marked final in a final class can't be overridden
	// either, so calls of it are inlined, as virtualMember says.
	return isFinal(m, owner) || m.Override && !m.Open && !m.Abstract && owner.Final
}

// isFinal reports whether a member with these modifiers can't be
// overridden: members are final unless open, abstract, or an override not
// marked final; interface members never are.
func isFinal(m syntax.Modifiers, owner *types.ClassSym) bool {
	if owner.Interface {
		return false
	}
	return !m.Open && !m.Abstract && !(m.Override && !m.Final)
}

// privateField reports whether the private properties of class cls are
// only fields: not in interfaces, and not in value classes, whose
// properties are static methods.
func privateField(cls *types.ClassSym) bool {
	return !cls.Interface && !cls.Value
}

// accessorName returns the JVM name of the accessor, target "get" or
// "set", of a property of modifiers m and name, declared in class owner:
// @JvmName's, or for a record's, whose accessors are named as their
// properties, as kotlinc writes them, the property's; or "" for the
// default one.
func accessorName(m *syntax.Modifiers, target, name string, owner *types.ClassSym) string {
	if n := jvmName(m, target); n != "" || !isRecord(owner) {
		return n
	}
	return name
}

// jvmName returns the name that @JvmName, with the use-site target
// target, gives a declaration on the JVM, or "".
func jvmName(m *syntax.Modifiers, target string) string {
	if a := m.Find(target, "JvmName"); a != nil {
		if s, ok := a.Str("name"); ok {
			return s
		}
	}
	return ""
}

func (c *Checker) resolveProp(d *syntax.PropDecl, owner *types.ClassSym) {
	if g := d.Getter; g != nil && g.Ret != nil && d.Type == g.Ret && d.Init != nil {
		// val x = init get(): T: the parsers give x the getter's type,
		// for val x get(): T { ... }, but one with an initializer is
		// of its initializer's type, which the getter's must be.
		d.Type = nil
	}
	c.backingFieldDecl(d, owner)
	if d.Recv != nil {
		c.resolveExtProp(d)
		return
	}
	sym := d.Sym
	if sym == nil {
		sym = &types.VarSym{Name: d.Name, Kind: types.Prop, Mutable: d.Mutable, Owner: owner, Decl: d,
			Module: c.internal(&d.Modifiers, owner, ""), JVMGetter: accessorName(&d.Modifiers, "get", d.Name, owner),
			JVMSetter: accessorName(&d.Modifiers, "set", d.Name, owner)}
		d.Sym = sym
	}
	block := c.inBlock // a companion block's member
	c.inBlock = false
	if block {
		sym.CompanionBlock = true
	}
	if d.CompanionRecv != nil {
		sym.CompanionRecv = c.resolveCompanionRecv(d.CompanionRecv, len(d.RecvAnnotations) > 0)
	}
	if owner != nil && !block {
		c.tparams = owner.TypeParams
		defer func() { c.tparams = nil }()
	}
	if !block {
		c.memberModifiers(d.Modifiers, owner, d.P, "property '"+d.Name+"'")
	}
	if block {
		c.inlineProp(d, nil)
	} else {
		c.inlineProp(d, owner)
	}
	c.funModifiers(d.Modifiers, d.P, "property")
	if d.Find("", "JvmStatic") != nil {
		switch {
		case block || owner == nil || !owner.Object || owner.Anonymous:
			c.errorf(d.P, "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "only members in named objects and companion objects can be annotated with '@JvmStatic'")
		case d.Override && owner.CompanionOf == nil:
			c.errorf(d.P, "OVERRIDE_CANNOT_BE_STATIC", "override member cannot be '@JvmStatic' in an object")
		default:
			sym.JvmStatic = true
			sym.StaticGetter, sym.StaticSetter = true, d.Mutable
		}
	} else if owner == nil || block || !owner.Object || owner.Anonymous || d.Override && owner.CompanionOf == nil {
		// @get:JvmStatic, or @JvmStatic on an accessor.
		as := []*syntax.Annotation{d.Find("get", "JvmStatic"), d.Find("set", "JvmStatic")}
		for _, g := range []*syntax.FunDecl{d.Getter, d.Setter} {
			if g != nil {
				as = append(as, g.Find("", "JvmStatic"))
			}
		}
		name, msg := "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "only members in named objects and companion objects can be annotated with '@JvmStatic'"
		if owner != nil && owner.Object && !owner.Anonymous && d.Override {
			name, msg = "OVERRIDE_CANNOT_BE_STATIC", "override member cannot be '@JvmStatic' in an object"
		}
		for _, a := range as {
			if a != nil {
				c.errorf(a.P, name, "%s", msg)
				break
			}
		}
	} else {
		sym.StaticGetter = d.Find("get", "JvmStatic") != nil
		sym.StaticSetter = d.Mutable && d.Find("set", "JvmStatic") != nil
	}
	if d.Const && d.Field != nil && d.Field.DelegateOf == d && d.AccessorP.Line == 0 && d.Field.Init != nil {
		c.errorf(d.Field.Init.Pos(), "CONST_VAL_WITH_DELEGATE", "const 'val' should not have a delegate")
	} else if d.Const && (d.Getter != nil || d.AccessorP.Line != 0) {
		p := d.AccessorP
		if p.Line == 0 {
			p = d.Getter.P
		}
		c.errorf(p, "CONST_VAL_WITH_GETTER", "const 'val' should not have a getter")
	}
	if block {
		sym.Const = d.Const && !owner.Local
		if d.Const && owner.Local {
			c.errorf(modPos(d.Written, "const", d.P), "CONST_VAL_NOT_TOP_LEVEL_OR_OBJECT", "const 'val' are only allowed on top level, in named objects, or in companion objects")
		}
		sym.Private = !sym.Const && d.Visibility == syntax.Private && d.Getter == nil && d.Setter == nil && d.Field == nil
		sym.JvmField = !sym.Private && d.Find("", "JvmField") != nil && d.Getter == nil && d.Field == nil
		// Its accessors are static, but for a private one's, which the
		// field takes the place of.
		sym.StaticGetter, sym.StaticSetter = true, d.Mutable
	} else if owner != nil {
		// kc doesn't support const outside objects, which is an error.
		sym.Const = d.Const && owner.Object
		if d.Const && (!owner.Object || owner.Anonymous) {
			c.errorf(modPos(d.Written, "const", d.P), "CONST_VAL_NOT_TOP_LEVEL_OR_OBJECT", "const 'val' are only allowed on top level, in named objects, or in companion objects")
		}
		sym.Private = !sym.Const && d.Visibility == syntax.Private && privateField(owner) && d.Getter == nil && d.Setter == nil && d.Field == nil
		sym.JvmField = !sym.Private && d.Find("", "JvmField") != nil && !owner.Interface && d.Getter == nil && d.Field == nil
		// Also through a typealias of JvmStatic.
		if a := c.findAnnotation(d.Annotations, "", "JvmStatic", "kotlin/jvm/JvmStatic"); a != nil && owner.Object && !owner.Anonymous && (sym.JvmField || d.Const) {
			c.errorf(a.P, "JVM_STATIC_ON_CONST_OR_JVM_FIELD", "'@JvmStatic' annotation is useless for const or '@JvmField' properties")
		}

	}
	sym.Abstract = d.Abstract || !block && owner != nil && owner.Interface && d.Init == nil && d.Getter == nil && d.Setter == nil
	sym.Final = owner == nil || block || isFinal(d.Modifiers, owner)
	if d.Field == nil {
		sym.FieldUsed = getterField(d) || usesField(d.Setter)
		// private set: no setter method, as with kotlinc.
		sym.SetterPrivate = d.Mutable && d.Setter == nil && d.SetterVis == syntax.Private && !sym.Private && !sym.JvmField
	}
	if d.SetterVis == syntax.Internal && jvmName(&d.Modifiers, "set") == "" {
		sym.SetterModule = c.internal(&syntax.Modifiers{Visibility: syntax.Internal}, owner, "")
	}
	// A property with context parameters has no field, but one whose
	// accessors would need one is reported as such (propContexts), and
	// is checked as if it had one, as kotlinc does.
	fieldUsed := sym.FieldUsed && len(d.Contexts) == 0 // field is unresolved in the accessors of one with contexts
	// An accessor without a body is a default one, which reads or writes
	// the field, unless it is (wrongly) abstract, as in kotlinc's
	// hasBackingField.
	defGetter := d.Getter == nil && !abstractAccessor(d, false)
	defSetter := d.Mutable && d.Setter == nil && !abstractAccessor(d, true)
	hasField := !sym.Abstract && (defGetter || defSetter || fieldUsed)
	ext := d.Getter != nil && d.Getter.External || d.Setter != nil && d.Setter.External
	iface := owner != nil && owner.Interface && !block // an interface's instance property
	if ext && !sym.Abstract && (owner == nil || !owner.Interface) {
		// kotlinc gives the property a field, which its external
		// accessors don't use: it needn't be initialized.
		sym.FieldUsed = true
	}
	if a := cmp.Or(d.Find("", "JvmStatic"), d.Find("get", "JvmStatic"), d.Find("set", "JvmStatic")); ext && a != nil && owner != nil && owner.CompanionOf != nil && owner.CompanionOf.Interface {
		c.errorf(a.P, "JVM_STATIC_ON_EXTERNAL_IN_INTERFACE", "'@JvmStatic' annotation cannot be used on 'external' members of interface companions")
	} else if owner != nil && owner.CompanionOf != nil && owner.CompanionOf.Interface {
		c.jvmStaticInInterfaceCompanion(d)
	}
	if d.Lateinit {
		if sym.Abstract && d.Mutable && d.Field == nil {
			c.errorf(d.P, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on abstract properties")
		} else {
			c.lateinitChecks(d.P, d.Mutable, d.Init != nil, d.Getter != nil || d.Setter != nil || d.Field != nil, false, types.InvalidType)
		}
		sym.Lateinit = true
	}
	if iface && d.Visibility == syntax.Private && !d.Abstract && d.Init == nil && d.Getter == nil && d.Field == nil {
		// Abstract, as it has no value, but no class can implement it.
		c.errorf(modPos(d.Written, "private", d.P), "PRIVATE_PROPERTY_IN_INTERFACE", "abstract property in an interface cannot be private")
	}
	if owner != nil && owner.Annotation && !block && !d.Abstract && d.Init == nil && d.Getter == nil && d.Setter == nil && d.Field == nil &&
		d.Recv == nil && !d.Expect && !d.Lateinit {
		// A member kotlinc rejects (ANNOTATION_CLASS_MEMBER), of a
		// class, not an interface, to K2: one without a value needs one.
		c.errorf(d.P, "MUST_BE_INITIALIZED_OR_BE_ABSTRACT", "property must be initialized or be abstract")
	}
	switch {
	case d.Abstract && ext:
		// Reported with the accessors, by externalAccessors.
	case sym.Abstract && d.Field == nil && (d.Init != nil || d.Getter != nil || d.Setter != nil):
		// Each of the initializer, at its start, and the accessors with
		// bodies, as kotlinc reports them.
		msg := "an abstract property cannot have an initializer or accessors"
		if d.Init != nil {
			c.errorf(syntax.StartPos(d.Init), "ABSTRACT_PROPERTY_WITH_INITIALIZER", "%s", msg)
		}
		withBody := func(a *syntax.FunDecl) bool { return a != nil && (a.Body != nil || a.ExprBody != nil) }
		accessorPos := func(a *syntax.FunDecl) syntax.Pos {
			if d.Init != nil && a.P.Line != 0 {
				return a.P // on the accessor's line, past the initializer
			}
			return d.P
		}
		if withBody(d.Getter) || d.Init == nil && d.Getter != nil {
			c.errorf(accessorPos(d.Getter), "ABSTRACT_PROPERTY_WITH_GETTER", "%s", msg)
		}
		if withBody(d.Setter) || d.Init == nil && d.Getter == nil && d.Setter != nil {
			c.errorf(accessorPos(d.Setter), "ABSTRACT_PROPERTY_WITH_SETTER", "%s", msg)
		}
		if d.SetterVis == syntax.Private && d.Mutable && d.SetterVisP.Line != 0 && d.Visibility != syntax.Private {
			// Reported too, as by kotlinc: abstract var b: Int = 0; private set.
			c.errorf(d.SetterVisP, "PRIVATE_SETTER_FOR_ABSTRACT_PROPERTY", "private setters are not allowed for abstract properties")
		}
	case iface && d.Init != nil:
		// As K2's checkPropertyInitializer, which reports the field of
		// an accessor with a body too, and its accessors' checker the
		// private setter.
		if hasField && (d.Getter != nil && hasBody(d.Getter) || d.Setter != nil && hasBody(d.Setter)) {
			c.errorf(d.P, "BACKING_FIELD_IN_INTERFACE", "property in an interface cannot have a backing field")
		}
		c.errorf(d.Init.Pos(), "PROPERTY_INITIALIZER_IN_INTERFACE", "property initializers are not allowed in interfaces")
		if d.SetterVis == syntax.Private && d.Mutable && !sym.Final && d.SetterVisP.Line != 0 && d.Visibility != syntax.Private {
			c.errorf(d.SetterVisP, "PRIVATE_SETTER_FOR_OPEN_PROPERTY", "private setters are not allowed for open properties")
		}
	case d.Field != nil && iface:
		c.errorf(d.P, "DELEGATED_PROPERTY_IN_INTERFACE", "delegated properties are not allowed in interfaces")
	case d.Field != nil && d.Abstract:
		c.errorf(d.P, "ABSTRACT_DELEGATED_PROPERTY", "this property cannot be abstract and delegated")
	case iface && hasField:
		c.errorf(d.P, "BACKING_FIELD_IN_INTERFACE", "property in an interface cannot have a backing field")
	case d.Init != nil && !hasField && !fieldUsed:
		c.errorf(d.Init.Pos(), "PROPERTY_INITIALIZER_NO_BACKING_FIELD", "initializer is not allowed here because this property has no backing field")
	case d.SetterVis == syntax.Private && d.Mutable && sym.Abstract && d.SetterVisP.Line != 0 && d.Visibility != syntax.Private:
		c.errorf(d.SetterVisP, "PRIVATE_SETTER_FOR_ABSTRACT_PROPERTY", "private setters are not allowed for abstract properties")
	case d.SetterVis == syntax.Private && d.Mutable && !sym.Final && !sym.Abstract && owner != nil && !owner.Final:
		p := d.P
		if d.SetterVisP.Line != 0 {
			p = d.SetterVisP // at the modifier, as kotlinc
		}
		c.errorf(p, "PRIVATE_SETTER_FOR_OPEN_PROPERTY", "private setters are not allowed for open properties")
	case !sym.Abstract && d.Init == nil && hasField && !d.Lateinit && !d.Expect && (owner != nil || d.BackingField == nil || len(d.Contexts) > 0):
		// A top-level explicit backing field without an initializer is
		// reported as such (backingFieldDecl); a class's, if its
		// constructors don't assign it (definite assignment).
		switch {
		case owner == nil && !block && len(d.Contexts) == 0 && !(d.Mutable && d.Setter != nil && hasBody(d.Setter)):
			// A top-level property can be assigned by the initializers
			// after it, in lambdas run in place, as K2's file-level
			// definite assignment checks (fileAssignment).
		case owner == nil || owner.Interface || block:
			c.errorf(d.P, "MUST_BE_INITIALIZED", "property must be initialized or be abstract")
		case d.Mutable && d.Setter != nil && hasBody(d.Setter):
			// The constructor's assignment would call the setter.
			c.errorf(d.P, "MUST_BE_INITIALIZED", "property must be initialized")
			c.initReported(sym)
		case !sym.Final && !owner.Final && d.Visibility != syntax.Private:
			// A subclass's override would be assigned instead: an error
			// even where the constructors assign it, which definite
			// assignment names (classAssignment).
			if c.openDeferred == nil {
				c.openDeferred = map[*types.VarSym]bool{}
			}
			c.openDeferred[sym] = true
		}
		// Assigned in the constructor's code, as definite assignment
		// checks.
		sym.Deferred = true
	}
	if g := d.Getter; g != nil {
		g.Sym = &types.FunSym{Name: types.GetterName(d.Name), JVMName: sym.JVMGetter, Owner: owner, Decl: g, Final: sym.Final, Module: sym.Module,
			Private: privateMethod(&d.Modifiers, owner)}
		if owner == nil {
			g.Sym.Facade = c.declFacade(d.Visibility)
		}
		g.AccessorOf = sym
		sym.Getter = g.Sym
		if block {
			g.Sym.Static, g.Sym.CompanionBlock, g.Sym.Private = true, true, d.Visibility == syntax.Private
		}
		c.composeGetter(d, sym, owner, hasField)
	} else {
		c.composeGetter(d, sym, owner, hasField)
	}
	if st := d.Setter; st != nil {
		// Its parameter's type is the property's, once known.
		value := &types.VarSym{Name: st.Params[0].Name, Kind: types.Param, Decl: st.Params[0]}
		st.Params[0].Sym = value
		setter := d.Modifiers
		if d.SetterVis != syntax.Public {
			setter.Visibility = d.SetterVis
		}
		module := sym.Module
		if module == "" {
			module = sym.SetterModule
		}
		st.Sym = &types.FunSym{Name: types.SetterName(d.Name), JVMName: sym.JVMSetter, Owner: owner, Decl: st, Final: sym.Final, Module: module,
			Private: privateMethod(&setter, owner),
			Params:  []*types.VarSym{value}, Ret: types.UnitType, Resolved: true}
		if owner == nil {
			st.Sym.Facade = c.declFacade(setter.Visibility)
		}
		st.AccessorOf = sym
		st.Visibility = d.SetterVis
		sym.Setter = st.Sym
		if block {
			st.Sym.Static, st.Sym.CompanionBlock, st.Sym.Private = true, true, setter.Visibility == syntax.Private
		}
	}
	if g := d.Getter; g != nil && len(d.TypeParams) > 0 {
		// Those of a property with context parameters, which they use.
		g.Sym.TypeParams = c.declareTypeParams(d.TypeParams, g.Sym, false)
		c.tparams = funTypeParams(g.Sym, owner)
		if block {
			c.tparams = g.Sym.TypeParams
		}
		c.overrideBounds = d.Override
		c.resolveBounds(d.TypeParams)
		c.overrideBounds = false
		if d.Setter != nil {
			d.Setter.Sym.TypeParams = g.Sym.TypeParams
		}
	} else if len(d.TypeParams) > 0 {
		// val <T> x = ...: as in K2, its type and initializer see T,
		// which no read could infer (see unusedPropTypeParams).
		tps := c.declareTypeParams(d.TypeParams, sym, false)
		var outer []*types.TypeParamSym
		if owner != nil && !block {
			outer = owner.TypeParams
		}
		c.tparams = append(slices.Clip(tps), outer...)
		defer func() { c.tparams = nil }()
		c.resolveBounds(d.TypeParams)
	}
	c.propContexts(d, sym)
	if d.Recv == nil {
		c.unusedPropTypeParams(d, types.InvalidType, sym.Contexts)
	}
	c.externalAccessors(d, owner)
	switch {
	case d.Type != nil:
		sym.Type, sym.Resolved = c.resolveType(d.Type), true
		if d.Lateinit {
			c.lateinitType(d.P, sym.Type, false)
		}
		if d.Getter != nil {
			d.Getter.Sym.Ret, d.Getter.Sym.Resolved = sym.Type, true
			unitGetter(d.Getter.Sym)
			c.getterRetType(d)
		}
		if d.Setter != nil {
			d.Setter.Sym.Params[0].Type = sym.Type
			c.setterParamType(d)
		}
	case d.Init == nil && (d.Getter == nil || d.Getter.ExprBody == nil):
		name := "PROPERTY_WITH_NO_TYPE_NO_INITIALIZER"
		switch {
		case sym.Abstract:
			name = "ABSTRACT_PROPERTY_WITHOUT_TYPE"
		case d.Lateinit:
			name = "LATEINIT_PROPERTY_WITHOUT_TYPE"
		}
		c.errorf(d.P, name, "this property must have a type, be initialized, or have a getter with an expression body")
		sym.Type, sym.Resolved = types.InvalidType, true
		if d.Getter != nil {
			d.Getter.Sym.Ret, d.Getter.Sym.Resolved = types.InvalidType, true
		}
	default:
		sym.Infer = c.lazily(&sym.Resolved, func() { c.inferProp(d) })
	}
	c.backingFieldType(d, owner)
	c.accessorEffects(d)
	implsAccessors(d, owner)
}

// implsAccessors makes the accessors of private property d of an
// interface compiled without JVM default methods private: the methods of
// its DefaultImpls class are, though those of the interface can't be (see
// privateMethod).
func implsAccessors(d *syntax.PropDecl, owner *types.ClassSym) {
	if owner == nil || !owner.HasDefaultImpls() || d.Visibility != syntax.Private {
		return
	}
	if d.Getter != nil {
		d.Getter.Visibility = syntax.Private
	}
	if d.Setter != nil {
		d.Setter.Visibility = syntax.Private
	}
}

// privateMethod reports whether a function or accessor declared with
// modifiers m in class owner, or at the top level if it is nil, is
// private on the JVM, as with kotlinc: an interface's too, if its bodies
// are default methods, not in DefaultImpls. kc keeps those of value
// classes public.
func privateMethod(m *syntax.Modifiers, owner *types.ClassSym) bool {
	return m.Visibility == syntax.Private && (owner == nil || !owner.Value && (!owner.Interface || owner.JVMDefault))
}

// privateCtor reports whether a constructor of class d with modifiers m
// is private on the JVM: a private one, or a sealed class's, as with
// kotlinc. An object's and an enum's are too, but only they call them.
func privateCtor(d *syntax.ClassDecl, m *syntax.Modifiers) bool {
	return !d.Object && !d.Enum && !d.Interface && (m.Visibility == syntax.Private || d.Sealed)
}

func (c *Checker) resolveClass(d *syntax.ClassDecl) {
	cls := d.Sym
	if d.Interface || d.Object || d.Enum && len(d.Secondaries()) == 0 {
		// Their secondary constructors are errors; an enum with
		// secondary constructors has only those.
		d.HasPrimary = true
	}
	if d.Enum && d.CtorMods.Explicit && d.CtorMods.Visibility != syntax.Private {
		c.errorf(d.P, "NON_PRIVATE_CONSTRUCTOR_IN_ENUM", "constructor must be private in enum class")
	}
	if d.CtorMods.External {
		c.errorf(d.CtorMods.ExternalP, "WRONG_MODIFIER_TARGET", "modifier 'external' is not applicable to 'constructor'")
	}
	ctor := &types.FunSym{Name: "<init>", Owner: cls, Ret: cls.This(), Resolved: true, Decl: d,
		Hidden: d.CtorMods.Hidden(), Private: privateCtor(d, &d.CtorMods)}
	if d.HasPrimary {
		d.Ctor = ctor
		cls.Ctor = ctor
	}
	local := d.Local || d.Anonymous
	addProp := func(p *types.VarSym, pos syntax.Pos) {
		if prev := cls.Prop(p.Name); prev != nil {
			if d, ok := p.Decl.(*syntax.PropDecl); ok && (altProp(prev, d) || hiddenFinalProp(prev, d)) {
				addAlt(prev, p)
			} else {
				c.errorf(pos, "REDECLARATION", "conflicting declarations: %s", p.Name)
				if pd, ok := prev.Decl.(*syntax.PropDecl); ok && local && !c.hasErrorAt(pd.P, "conflicting declarations") {
					// And the first, as kotlinc; conflicts does that for
					// the other classes' (see propRedeclarations).
					c.errorf(pd.P, "REDECLARATION", "conflicting declarations: %s", p.Name)
				}
			}
		}
		cls.Props = append(cls.Props, p)
	}
	if d.Interface && (len(d.CtorParams) > 0 || d.WrittenPrimary) {
		c.errorf(d.P, "CONSTRUCTOR_IN_INTERFACE", "an interface may not have a constructor")
	}
	if d.Object && (len(d.CtorParams) > 0 || d.WrittenPrimary) {
		c.errorf(d.P, "CONSTRUCTOR_IN_OBJECT", "constructors are not allowed for objects")
	}
	for _, cp := range d.CtorParams {
		if cp.Const && cp.IsProp {
			c.errorf(modPos(cp.Written, "const", cp.P), "CONST_VAL_NOT_TOP_LEVEL_OR_OBJECT", "const 'val' are only allowed on top level, in named objects, or in companion objects")
		}
		if cp.Lateinit && cp.IsProp {
			c.errorf(modPos(cp.Written, "lateinit", cp.P), "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on primary constructor parameters")
		}
		c.tparams = cls.TypeParams
		cp.Sym = c.paramSym(&cp.Param, c.resolveType(cp.Type), cp)
		c.tparams = nil
		if cls.Annotation {
			c.annotationParam(cls, cp)
			// Its value, the annotation's method of the same name, which
			// returns a KClass as a java.lang.Class.
			cp.PropSym = &types.VarSym{Name: cp.Name, Type: cp.Sym.Type, Kind: types.Prop, Owner: cls, Decl: cp, Resolved: true,
				Abstract: true, JVMGetter: cp.Name}
			addProp(cp.PropSym, cp.P)
			continue
		}
		t := cp.Sym.Type
		if cp.Param.Vararg && d.Data {
			c.errorf(cp.P, "DATA_CLASS_VARARG_PARAMETER", "primary constructor vararg parameters are forbidden for data classes")
		}
		ctor.Params = append(ctor.Params, cp.Sym)
		cls.CtorParams = append(cls.CtorParams, cp.Sym)
		if cp.IsProp {
			cp.PropSym = &types.VarSym{Name: cp.Name, Type: t, Kind: types.Prop, Mutable: cp.Mutable, Owner: cls, Decl: cp, Resolved: true,
				Final: isFinal(cp.Modifiers, cls), Private: cp.Visibility == syntax.Private && privateField(cls),
				Module: c.internal(&cp.Modifiers, cls, ""), JVMGetter: accessorName(&cp.Modifiers, "get", cp.Name, cls),
				JVMSetter: accessorName(&cp.Modifiers, "set", cp.Name, cls)}
			cp.PropSym.JvmField = cp.Find("", "JvmField") != nil && !cp.PropSym.Private
			c.memberModifiers(cp.Modifiers, cls, cp.P, "property '"+cp.Name+"'")
			if cp.Abstract {
				c.errorf(cp.P, "ABSTRACT_PROPERTY_IN_PRIMARY_CONSTRUCTOR_PARAMETERS", "a constructor property cannot be abstract")
			}
			addProp(cp.PropSym, cp.P)
		} else if cp.Open || cp.Abstract || cp.Override {
			c.errorf(cp.P, "WRONG_MODIFIER_TARGET", "modifiers open, abstract and override are only allowed on properties")
		}
	}
	if cls.Value {
		c.valueParam(d)
	} else if cls.FullValue {
		c.fullValueParams(d)
	}
	ps := make([]*syntax.Param, len(d.CtorParams))
	for i, cp := range d.CtorParams {
		ps[i] = &cp.Param
	}
	c.checkVarargs(ps)
	c.resolveSecondaries(d)
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.PropDecl:
			if m.Recv != nil {
				c.declareMemberExtProp(m, cls)
				continue
			}
			c.resolveProp(m, cls)
			addProp(m.Sym, m.P)
		case *syntax.FunDecl:
			c.resolveFun(m, cls)
			if m.Recv != nil {
				if cls.ExtMethods == nil {
					cls.ExtMethods = map[string][]*types.FunSym{}
					c.u.memberExts = true
				}
				cls.ExtMethods[m.Name] = append(cls.ExtMethods[m.Name], m.Sym)
				continue
			}
			cls.Methods[m.Name] = append(cls.Methods[m.Name], m.Sym)
		}
	}
	c.resolveCompanionBlocks(d)
	if d.Data && !d.Object {
		c.dataMembers(d)
	}
	if d.Enum {
		c.enumMembers(d)
	}
	c.checkClassVariance(d)
	c.checkClassTypeParams(d)
}

// enumMembers declares an enum class's entries, as static fields, and its
// static methods valueOf and values.
func (c *Checker) enumMembers(d *syntax.ClassDecl) {
	cls := d.Sym
	d.EntriesList = c.u.ext.kotlin
	t := types.ClassType(cls)
	cls.Fields = map[string]*types.VarSym{}
	for _, e := range d.Entries {
		if _, dup := cls.Fields[e.Name]; dup {
			c.errorf(e.P, "REDECLARATION", "conflicting declarations: %s", e.Name)
		}
		cls.Fields[e.Name] = &types.VarSym{Name: e.Name, Type: t, Kind: types.Static, Owner: cls, Resolved: true}
	}
	str := &types.VarSym{Name: "value", Type: types.StringType, Kind: types.Param}
	statics := map[string][]*types.FunSym{
		"valueOf": {{Name: "valueOf", Owner: cls, Static: true, Params: []*types.VarSym{str}, Ret: t, Resolved: true}},
		"values":  {{Name: "values", Owner: cls, Static: true, Ret: types.ArrayOf(t), Resolved: true}},
	}
	for name, fs := range cls.Statics {
		statics[name] = append(statics[name], fs...) // its companion blocks' functions
	}
	cls.Statics = statics
}

// dataMembers declares the members that a data class gets: componentN for
// each property of the primary constructor, and copy, which takes them
// all, each defaulting to the current value. Codegen writes them, and
// equals, hashCode and toString, unless the class declares them.
func (c *Checker) dataMembers(d *syntax.ClassDecl) {
	cls := d.Sym
	if len(d.CtorParams) == 0 {
		c.errorf(d.P, "DATA_CLASS_WITHOUT_PARAMETERS", "data class must have at least one primary constructor parameter")
	}
	var params []*types.VarSym
	for i, cp := range d.CtorParams {
		if !cp.IsProp {
			c.errorf(cp.P, "DATA_CLASS_NOT_PROPERTY_PARAMETER", "data class primary constructor must only have property (val / var) parameters")
			continue
		}
		params = append(params, &types.VarSym{Name: cp.Name, Type: cp.Sym.Type, Kind: types.Param, Default: true})
		name := fmt.Sprintf("component%d", i+1)
		if len(cls.Methods[name]) == 0 {
			// With the property's visibility: component2$module for an
			// internal one, @PublishedApi or not, which it isn't.
			cls.Methods[name] = []*types.FunSym{{Name: name, Owner: cls, Ret: cp.PropSym.Type, Resolved: true, Final: true, Operator: true,
				Private: privateMethod(&cp.Modifiers, cls), Protected: cp.Visibility == syntax.Protected, Module: c.internal(&syntax.Modifiers{Visibility: cp.Visibility}, cls, "")}}
		}
	}
	if !declaresCopy(cls, params) && len(params) == len(d.CtorParams) {
		copy := &types.FunSym{Name: "copy", Owner: cls, Params: params, Ret: cls.This(), Resolved: true, Final: true}
		if d.Find("", "ConsistentCopyVisibility") != nil {
			// With the constructor's visibility: copy$module for an
			// internal one.
			copy.Private = d.CtorMods.Visibility == syntax.Private
			copy.Protected = d.CtorMods.Visibility == syntax.Protected
			if d.CtorMods.Visibility == syntax.Internal {
				copy.Module = c.u.module // also for a @PublishedApi constructor's
			}
		}
		cls.Methods["copy"] = append(cls.Methods["copy"], copy)
	}
}

// declaresCopy reports whether data class cls declares a copy with the
// parameters params, which takes the place of the one the compiler would
// generate. A copy with other parameters, as GMTDate's copy(), or
// copy(a: B, b: A) of data class D<A, B>(val a: A, val b: B), is an
// overload of it. One with a vararg parameter is judged by the number of
// parameters alone.
func declaresCopy(cls *types.ClassSym, params []*types.VarSym) bool {
	for _, f := range cls.Methods["copy"] {
		if len(f.Params) != len(params) {
			continue
		}
		same := true
		for i, p := range f.Params {
			if p.Vararg != params[i].Vararg || p.Type.String() != params[i].Type.String() {
				same = false
			}
		}
		if same {
			return true
		}
	}
	return false
}

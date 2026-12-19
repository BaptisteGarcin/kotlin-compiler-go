package check

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// fullValue reports whether d declares a full value class or a value
// object (FullValueClasses): written value, without @JvmInline and not
// an inline class, which is an ordinary class on the JVM.
func (c *Checker) fullValue(d *syntax.ClassDecl) bool {
	return d.Value && !d.JvmInline && !d.Inline && !d.Interface && !d.Annotation && !d.Enum && !d.Data &&
		c.u.features.On(langfeat.FullValueClasses)
}

// valueClass checks the declaration of a value class, with kotlinc's
// messages, before its members are resolved.
func (c *Checker) valueClass(d *syntax.ClassDecl) {
	full := c.fullValue(d)
	switch {
	case d.Interface || d.Object && !full:
		// The modifier checks report value on them as WRONG_MODIFIER_TARGET
		// or, with data, INCOMPATIBLE_MODIFIERS.
		if d.Object && d.JvmInline && c.u.features.On(langfeat.FullValueClasses) {
			c.jvmInlineNotValue(d) // a value object is never inlined
		}
		return
	case d.Local:
		c.errorf(valueModPos(d), "VALUE_CLASS_NOT_TOP_LEVEL", "value class cannot be local or inner")
		c.errorf(valueModPos(d), "WRONG_MODIFIER_TARGET", "modifier '%s' is not applicable to 'local class'", valueModName(d))
	case !full && !d.JvmInline && !d.Expect && !inlineValue(d) && writtenMod(d, "value") && d.HasPrimary && len(d.CtorParams) == 1:
		// kotlinc's FirJvmInlineApplicabilityChecker: a value class needs
		// @JvmInline unless it is an inline value class (2.5's
		// ExplicitInlineValueClassesSyntax); one without exactly one
		// parameter has other errors.
		c.errorf(valueModPos(d), "VALUE_CLASS_WITHOUT_JVM_INLINE_ANNOTATION", "value classes without '@JvmInline' annotation are not yet supported")
	}
	if d.Inner {
		c.errorf(valueModPos(d), "VALUE_CLASS_NOT_TOP_LEVEL", "value class cannot be local or inner")
	}
	if d.Inline && !inlineValue(d) {
		at := d.P
		for _, m := range d.Written {
			if m.Name == "inline" {
				at = m.P
			}
		}
		c.warnf(at, "INLINE_CLASS_DEPRECATED", "'inline' modifier is deprecated. Use 'value' instead.")
		for _, a := range d.Annotations {
			if a.Target == "" && a.Is("JvmInline") && !a.Implicit {
				c.errorf(a.P, "JVM_INLINE_WITHOUT_VALUE_CLASS", "'@JvmInline' annotation is applicable only to value classes")
			}
		}
	}
	switch {
	case full && d.Open:
		// A full value class may be abstract or sealed, which its
		// subclasses, value classes or not, extend.
		c.errorf(modPos(d.Written, "open", d.P), "VALUE_CLASS_OPEN", "value class cannot be open")
	case !full && (d.Open || d.Abstract || d.Sealed):
		c.errorf(d.P, "VALUE_CLASS_NOT_FINAL", "%s class can be only final", c.inlineValuePrefix())
	}
	if d.Data || d.Enum || d.Annotation {
		c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifier 'value' is incompatible with data, enum and annotation classes")
	}
	for _, st := range d.Supers {
		if st.Delegate != nil && delegateProp(d, st.Delegate) == nil {
			c.errorf(st.Delegate.Pos(), "VALUE_CLASS_CANNOT_IMPLEMENT_INTERFACE_BY_DELEGATION", "value class cannot implement an interface by delegation if expression is not a parameter")
		}
	}
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.PropDecl:
			if m.DelegateOf != nil && m.Init != nil {
				// x$delegate of val x by d: at d, as kotlinc reports it.
				c.errorf(syntax.StartPos(m.Init), "DELEGATED_PROPERTY_INSIDE_VALUE_CLASS", "value class cannot have delegated properties")
			} else if m.Recv == nil && (m.Init != nil || m.Getter == nil && !m.Abstract) {
				c.errorf(m.P, "PROPERTY_WITH_BACKING_FIELD_INSIDE_VALUE_CLASS", "value class cannot have properties with backing fields")
			}
		}
	}
}

// inlineValuePrefix is how kotlinc's messages name a @JvmInline value
// class: as a value class, or with FullValueClasses, which makes other
// value classes, as a @JvmInline value class.
func (c *Checker) inlineValuePrefix() string {
	if c.u.features.On(langfeat.FullValueClasses) {
		return "@JvmInline value"
	}
	return "value"
}

// fullValueParams checks the primary constructor of a full value class,
// as kotlinc's FirValueClassDeclarationChecker, and its supertypes.
func (c *Checker) fullValueParams(d *syntax.ClassDecl) {
	cls := d.Sym
	for _, st := range d.Supers {
		// A written supertype, but for an interface, a value class or
		// java.lang.Record (Any is supertype's).
		if st.Type == nil || st.Delegate != nil || st.T.K != types.Class || st.T.C == nil {
			continue
		}
		if s := st.T.C; !s.Interface && !s.FullValue && s.Name != "java/lang/Record" {
			c.errorf(st.Type.P, "VALUE_CLASS_CANNOT_EXTEND_IDENTITY_CLASSES", "value class cannot extend identity classes")
		}
	}
	if c.isSubclassOfJava(cls, "java/lang/Cloneable") {
		c.errorf(valueModPos(d), "VALUE_CLASS_CANNOT_BE_CLONEABLE", "value class cannot be 'Cloneable'")
	}
	if d.Object {
		return
	}
	final := !d.Abstract && !d.Sealed && !d.Open
	switch {
	case d.WrittenPrimary:
		if len(d.CtorParams) == 0 && final {
			c.errorf(d.P, "VALUE_CLASS_EMPTY_CONSTRUCTOR", "final value class must have at least one primary constructor parameter")
			return
		}
	case final:
		c.errorf(valueModPos(d), "ABSENCE_OF_PRIMARY_CONSTRUCTOR_FOR_VALUE_CLASS", "primary constructor is required for final value classes")
		return
	}
	for _, cp := range d.CtorParams {
		switch {
		case final && (!cp.IsProp || cp.Mutable || cp.Open || cp.Param.Vararg):
			c.errorf(cp.P, "VALUE_CLASS_CONSTRUCTOR_NOT_FINAL_READ_ONLY_PARAMETER", "final value class primary constructor must only have final read-only ('val') property parameters")
		case d.Abstract && cp.IsProp:
			c.errorf(cp.P, "ABSTRACT_VALUE_CLASS_CONSTRUCTOR_PROPERTY_PARAMETER", "abstract value class primary constructor cannot have property parameters")
		case d.Sealed && cp.IsProp:
			c.errorf(cp.P, "SEALED_VALUE_CLASS_CONSTRUCTOR_PROPERTY_PARAMETER", "sealed value class primary constructor cannot have property parameters")
		case cp.Type != nil && cp.Sym != nil:
			c.fullValueRecursionViaTypeParams(d, cp)
		}
	}
}

// valueCycles reports the properties of value class d's primary
// constructor whose types hold, through the properties of value classes,
// inlined or not, and not nullable, a value of a class that holds itself:
// VALUE_CLASS_CANNOT_BE_RECURSIVE, as kotlinc's plain value class type
// recursion. It runs once all classes' members are resolved. An inlined
// value class's cycles of inlined value classes alone are valueParam's.
func (c *Checker) valueCycles(d *syntax.ClassDecl) {
	cls := d.Sym
	switch {
	case cls.FullValue && cls.Final && !d.Object:
		for _, cp := range d.CtorParams {
			if cp.IsProp && cp.Type != nil && cp.Sym != nil && valueCycle(cp.Sym.Type, map[*types.ClassSym]bool{cls: true}) {
				c.errorf(cp.Type.P, "VALUE_CLASS_CANNOT_BE_RECURSIVE", "value class cannot be recursive")
			}
		}
	case cls.Value && cls.Underlying != nil && len(d.CtorParams) == 1 && d.CtorParams[0].Type != nil:
		if t := cls.Underlying.Type; t.K == types.Class && t.C != nil && t.C.FullValue && valueCycle(t, map[*types.ClassSym]bool{cls: true}) {
			c.errorf(d.CtorParams[0].Type.P, "VALUE_CLASS_CANNOT_BE_RECURSIVE", "value class cannot be recursive")
		}
	}
}

// valueCycle reports whether the values of type t, of a value class not
// nullable, hold through their properties a value of a class of path, or
// of one that holds itself so.
func valueCycle(t types.Type, path map[*types.ClassSym]bool) bool {
	if t.K != types.Class || t.C == nil || t.N {
		return false
	}
	o := t.C
	var props []types.Type
	switch {
	case o.Value && o.Underlying != nil:
		props = []types.Type{o.Underlying.Type}
	case o.FullValue && o.Final && !o.Object:
		od, ok := o.Decl.(*syntax.ClassDecl)
		if !ok {
			return false
		}
		for _, cp := range od.CtorParams {
			if cp.IsProp && cp.Sym != nil {
				props = append(props, cp.Sym.Type)
			}
		}
	default:
		return false
	}
	if path[o] {
		return true
	}
	path[o] = true
	defer delete(path, o)
	return slices.ContainsFunc(props, func(p types.Type) bool { return valueCycle(p, path) })
}

// fullValueRecursionViaTypeParams reports a parameter of full value class
// d whose type is a type parameter bounded by d, as T of
// value class V<T : V<T>>(val x: T), kotlinc's
// VALUE_CLASS_CANNOT_BE_RECURSIVE_VIA_TYPE_PARAMETERS, an error with
// ForbidValueClassRecursionViaTypeParameters. A nullable bound ends it,
// unless the parameter's type is T itself, and of several parameters
// only those of a not nullable T are.
func (c *Checker) fullValueRecursionViaTypeParams(d *syntax.ClassDecl, cp *syntax.CtorParam) {
	t := cp.Sym.Type
	if t.K != types.TypeParam {
		return
	}
	if len(d.CtorParams) > 1 && (t.N || nullableBound(t)) {
		return
	}
	seen := map[*types.TypeParamSym]bool{}
	for t.K == types.TypeParam {
		p := t.Param()
		if seen[p] || len(p.Bounds) == 0 {
			return
		}
		seen[p] = true
		t = p.Bounds[0]
	}
	if t.K == types.Class && t.C == d.Sym {
		c.errorf(cp.Type.P, "VALUE_CLASS_CANNOT_BE_RECURSIVE_VIA_TYPE_PARAMETERS_ERROR", "Value class cannot be recursive.")
	}
}

// nullableBound reports whether type parameter type t's first bound is
// nullable.
func nullableBound(t types.Type) bool {
	p := t.Param()
	return len(p.Bounds) > 0 && p.Bounds[0].N
}

// valueParam checks the one parameter of a value class's primary
// constructor, and makes its property the class's underlying value.
func (c *Checker) valueParam(d *syntax.ClassDecl) {
	cls := d.Sym
	if len(d.CtorParams) != 1 {
		name := "INLINE_CLASS_CONSTRUCTOR_WRONG_PARAMETERS_SIZE"
		if !d.WrittenPrimary {
			// Or only the implicit one, as kotlinc's
			// FirInlineClassDeclarationChecker.
			name = "ABSENCE_OF_PRIMARY_CONSTRUCTOR_FOR_VALUE_CLASS"
		}
		if len(d.CtorParams) > 1 && !d.JvmInline && !d.Inline && writtenMod(d, "value") {
			// kotlinc's: a value class of more properties needs
			// FullValueClasses.
			c.errorf(valueModPos(d), "UNSUPPORTED_FEATURE", "%s", experimentalMsg("full value classes", "-XXLanguage:+FullValueClasses"))
		} else {
			c.errorf(d.P, name, "%s class must have exactly one primary constructor parameter", c.inlineValuePrefix())
		}
		cls.Value = false
		return
	}
	cp := d.CtorParams[0]
	if !cp.IsProp || cp.Mutable || cp.Open || cp.Param.Vararg {
		c.errorf(cp.P, "VALUE_CLASS_CONSTRUCTOR_NOT_FINAL_READ_ONLY_PARAMETER", "value class primary constructor must only have final read-only ('val') property parameters")
	}
	// Any, written, too, as K2 has it.
	if cls.Super != nil && cls.Super.Name != "java/lang/Object" || slices.ContainsFunc(d.Supers, func(st *syntax.SuperType) bool { return c.writtenAny[st] }) {
		c.errorf(d.P, "VALUE_CLASS_CANNOT_EXTEND_CLASSES", "value class cannot extend classes")
	}
	if c.isSubclassOfJava(cls, "java/lang/Cloneable") {
		c.errorf(valueModPos(d), "VALUE_CLASS_CANNOT_BE_CLONEABLE", "value class cannot be 'Cloneable'")
	}
	t := cp.Sym.Type
	switch {
	case t.K == types.Invalid:
		cls.Value = false
	case t.K == types.Unit || t.K == types.Nothing:
		c.errorf(cp.Type.P, "VALUE_CLASS_HAS_INAPPLICABLE_PARAMETER_TYPE", "value class cannot have value parameter of type 'kotlin/%s'", t.NonNull())
		cls.Value = false
	case t.K == types.Class && t.C == cls:
		c.errorf(cp.Type.P, "VALUE_CLASS_CANNOT_BE_RECURSIVE", "value class cannot be recursive")
		cls.Value = false
	case cp.PropSym != nil:
		c.valueRecursionViaTypeParams(d, t)
		cls.Underlying = cp.PropSym
		if types.RecursiveValue(cls) { // through other value classes
			// The other classes of the cycle, checked before cls, are
			// recursive too: kotlinc reports each.
			for o := cls.Underlying.Type.C; o != cls && o != nil && o.Underlying != nil; {
				next := o.Underlying.Type.C
				if od, ok := o.Decl.(*syntax.ClassDecl); ok && len(od.CtorParams) == 1 && od.CtorParams[0].Type != nil {
					c.errorf(od.CtorParams[0].Type.P, "VALUE_CLASS_CANNOT_BE_RECURSIVE", "value class cannot be recursive")
				}
				o.Value, o.Underlying = false, nil
				o = next
			}
			c.errorf(cp.Type.P, "VALUE_CLASS_CANNOT_BE_RECURSIVE", "value class cannot be recursive")
			cls.Value, cls.Underlying = false, nil
		}
	}
}

// valueModPos returns the position of a value class's 'value' or 'inline'
// modifier, where kotlinc reports what is wrong with the class as a
// value class.
func valueModPos(d *syntax.ClassDecl) syntax.Pos {
	for _, m := range d.Written {
		if m.Name == "value" || m.Name == "inline" {
			return m.P
		}
	}
	return d.P
}

// writtenMod reports whether modifier name is written on d.
func writtenMod(d *syntax.ClassDecl, name string) bool {
	for _, m := range d.Written {
		if m.Name == name {
			return true
		}
	}
	return false
}

// jvmInlineNotValue reports @JvmInline on d, a class, interface or
// object that isn't a value class, as kotlinc's
// FirJvmInlineApplicabilityChecker does (JVM_INLINE_WITHOUT_VALUE_CLASS).
func (c *Checker) jvmInlineNotValue(d *syntax.ClassDecl) {
	for _, a := range d.Annotations {
		if a.Target == "" && a.Is("JvmInline") && !a.Implicit {
			c.errorf(a.P, "JVM_INLINE_WITHOUT_VALUE_CLASS", "'@JvmInline' annotation is applicable only to value classes")
		}
	}
}

// inlineValue reports whether d is written inline value class, Kotlin
// 2.5's form (ExplicitInlineValueClassesSyntax) of a @JvmInline value
// class, which needs no @JvmInline and isn't deprecated.
func inlineValue(d *syntax.ClassDecl) bool {
	return d.Inline && writtenMod(d, "value")
}

// valueModName returns the modifier that makes d a value class.
func valueModName(d *syntax.ClassDecl) string {
	for _, m := range d.Written {
		if m.Name == "value" || m.Name == "inline" {
			return m.Name
		}
	}
	return "value"
}

// valueReservedNames are the names of functions that value classes may
// get in future releases, which kotlinc (without the language
// feature CustomEqualsInValueClasses) forbids them to declare or inherit
// with a body.
var valueReservedNames = []string{"box", "unbox", "equals", "hashCode"}

// reservedValueMembers reports the functions of a value class with a
// reserved name: its own, and those it inherits with a body from an
// interface, as K2's value class checker does.
func (c *Checker) reservedValueMembers(d *syntax.ClassDecl) {
	cls := d.Sym
	this := cls.This()
	for _, name := range valueReservedNames {
		for _, m := range d.Members {
			if fd, ok := m.(*syntax.FunDecl); ok && fd.Name == name && fd.Recv == nil && !fd.Abstract {
				c.errorf(fd.P, "RESERVED_MEMBER_INSIDE_VALUE_CLASS", "member name '%s' is reserved for future releases", name)
			}
		}
		cls.Supertypes(func(s *types.ClassSym) bool {
			if s == cls || !s.Interface {
				return true
			}
			for _, g := range s.Methods[name] {
				if g.Abstract || g.Static || g.Private || g.Ext {
					continue
				}
				if c.implementation(cls, this, g) == nil {
					c.errorf(d.P, "RESERVED_MEMBER_FROM_INTERFACE_INSIDE_VALUE_CLASS", "member name '%s' is reserved for future releases but is implemented in supertype '%s'", name, simpleName(s))
				}
			}
			return true
		})
	}
}

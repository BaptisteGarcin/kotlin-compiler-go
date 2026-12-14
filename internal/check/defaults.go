package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// isRef reports whether x is a callable reference, ::f.
func isRef(x syntax.Expr) bool {
	l, ok := x.(*syntax.Lambda)
	return ok && l.Ref != nil
}

// inheritDefaults gives overrides the default values of the methods they
// override: Kotlin doesn't allow an override to declare its own. Overrides
// also inherit the operator and infix modifiers, and the mangling of
// internal members' names.
// builtinOperators are the operator functions of Kotlin's collection types
// and CharSequence, by their Java names: get, MutableList's set, contains
// and iterator, and an Iterator's next and hasNext. CharSequence's get is
// Java's charAt.
var builtinOperators = map[string]bool{"get": true, "set": true, "contains": true, "iterator": true, "next": true, "hasNext": true, "charAt": true}

// declaredPublic reports whether o, an overridden function, is public by
// its own declaration, and not an override that has the visibility of the
// functions it overrides.
func declaredPublic(o *types.FunSym) bool {
	if o.Protected || o.Module != "" || o.PackagePrivate {
		return false
	}
	od, ok := o.Decl.(*syntax.FunDecl)
	if !ok {
		return o.Decl == nil
	}
	return od.Visibility == syntax.Public && (od.Explicit || !od.Override)
}

func (c *Checker) inheritDefaults() {
	for _, d := range c.classes {
		c.inheritModule(d)
		for _, m := range d.Members {
			fd, ok := m.(*syntax.FunDecl)
			if ok && !fd.Override && fd.Sym != nil && len(c.overridden(d.Sym, fd.Sym)) > 0 {
				// One that hides its supertypes' functions without
				// override (VIRTUAL_MEMBER_HIDDEN) inherits their default
				// values all the same, as in K2.
				c.multipleDefaults(fd)
			}
			if !ok || !fd.Override {
				continue
			}
			for _, p := range fd.Params {
				if p.Default != nil && !c.u.expectDefaults[p.Default] {
					c.errorf(p.Default.Pos(), "DEFAULT_VALUE_NOT_ALLOWED_IN_OVERRIDE", "an overriding function is not allowed to specify default values for its parameters")
				}
			}
			c.multipleDefaults(fd)
			over := c.overridden(d.Sym, fd.Sym)
			// An override declared without a visibility has the widest of
			// the overridden functions': public where one of them is, as
			// the clone() of a Java interface that extends Cloneable.
			public := slices.ContainsFunc(over, declaredPublic)
			for _, o := range over {
				// As in Kotlin, an override of an operator or infix
				// function is one too.
				fd.Sym.Operator = fd.Sym.Operator || o.Operator || o.Owner != nil && o.Owner.Name == charSequence && o.Name == "charAt"
				fd.Sym.Infix = fd.Sym.Infix || o.Infix
				// For metadata: an override of a Kotlin operator, a
				// function type's invoke among them, or of Any.equals,
				// which is Object.equals here.
				kotlinOp := o.Owner != nil && (o.Owner.External && o.Owner.KotlinName != "" || o.Owner.Func) && o.Operator
				if o.Owner != nil && (o.Owner.Java != nil || o.Owner.Name == charSequence) {
					// A Java method of a Kotlin collection type or
					// CharSequence: an operator if Kotlin's is.
					// MutableList's set(index, element), not
					// MutableListIterator's set(element).
					kotlinOp = builtinOperators[o.Name] && (o.Name != "set" || len(o.Params) == 2)
				}
				if od, ok := o.Decl.(*syntax.FunDecl); ok {
					kotlinOp = od.Operator || o.KotlinOperator
				}
				if kotlinOp || (o.Name == "equals" || o.Name == "compareTo") && len(o.Params) == 1 {
					fd.Sym.KotlinOperator = true
				}
				if !fd.Explicit && fd.Sym.Inherited == 0 && !public {
					switch od, _ := o.Decl.(*syntax.FunDecl); {
					case o.Protected || o.PackagePrivate || od != nil && od.Visibility == syntax.Protected:
						// As K2, an override of a package-private Java
						// method is protected, on the JVM too.
						fd.Sym.Inherited = types.InheritProtected
						if ow := o.Owner; ow != nil && ow.External && ow.JVMMethods[o.JVM()+types.FunDesc(o)]&classfile.AccPublic != 0 {
							fd.Sym.PublicOnJVM = true
						}
					case o.Module != "" || od != nil && od.Visibility == syntax.Internal:
						fd.Sym.Inherited = types.InheritInternal
					}
				}
				// An override declared without a visibility has the
				// overridden function's: an internal one's name is
				// mangled.
				if !fd.Explicit && fd.Sym.JVMName == "" && o.Module != "" {
					fd.Sym.Module = o.Module
				}
				// A function of the program with default values, or one of
				// the class path's.
				c.inheritExtDefaults(o)
				od, ok := o.Decl.(*syntax.FunDecl)
				if ok && !funDeclaresDefaults(od) || !ok && (o.Decl != nil || !declaresDefaults(o)) {
					continue
				}
				for i, p := range fd.Sym.Params {
					if fd.Inline && o.Params[i].Default && !p.Default {
						c.errorf(fd.Params[i].P, "NOT_YET_SUPPORTED_IN_INLINE", "functional parameters with inherited default values are not yet supported in inline functions")
					}
					p.Default = p.Default || o.Params[i].Default
				}
				fd.Sym.DefaultsOf = o
			}
		}
	}
}

// inheritModule gives the properties of class d that override internal
// properties the mangling of their accessors' JVM names, as with
// kotlinc: an override declared without a visibility has the overridden
// property's.
func (c *Checker) inheritModule(d *syntax.ClassDecl) {
	inherit := func(p *types.VarSym, m *syntax.Modifiers) {
		if m.Explicit || p.Module != "" {
			return
		}
		d.Sym.Supertypes(func(s *types.ClassSym) bool {
			if s != d.Sym && !s.External {
				if sp := s.Prop(p.Name); sp != nil && sp.Module != "" {
					p.Module = sp.Module
					if p.Getter != nil {
						p.Getter.Module = sp.Module
					}
					if p.Setter != nil {
						p.Setter.Module = sp.Module
					}
				}
			}
			return p.Module == ""
		})
	}
	for _, cp := range d.CtorParams {
		if cp.PropSym != nil && cp.Override {
			inherit(cp.PropSym, &cp.Modifiers)
		}
	}
	for _, m := range d.Members {
		if pd, ok := m.(*syntax.PropDecl); ok && pd.Override && pd.Recv == nil && pd.Sym != nil {
			inherit(pd.Sym, &pd.Modifiers)
		}
	}
}

// funDeclaresDefaults reports whether a function declares default values.
// multipleDefaults reports the parameters of override fd that inherit
// default values from more than one function of its direct supertypes: an
// override inherits a default value, and only a function that overrides
// nothing declares one.
func (c *Checker) multipleDefaults(fd *syntax.FunDecl) {
	over := c.overridden(fd.Sym.Owner, fd.Sym)
	for _, o := range over {
		c.inheritExtDefaults(o)
	}
	for i, p := range fd.Params {
		n := 0
		for _, o := range over {
			// Only a direct supertype's; one inherited through another
			// supertype is a deprecation warning
			// (MULTIPLE_DEFAULTS_INHERITED_FROM_SUPERTYPES_DEPRECATION_WARNING).
			if i < len(o.Params) && declaresDefault(o, i) && directSupertype(fd.Sym.Owner, o.Owner) {
				n++
			}
		}
		if n > 1 {
			c.errorf(p.P, "MULTIPLE_DEFAULTS_INHERITED_FROM_SUPERTYPES", "more than one overridden descriptor declares a default value for '%s'", p.Name)
			continue
		}
		// kotlinc counts those of all supertypes, and for those it
		// misses this way warns of what it will report as the error.
		var bases []*types.FunSym
		for _, o := range over {
			if i < len(o.Params) && declaresDefault(o, i) && !slices.Contains(bases, o) {
				bases = append(bases, o)
			}
		}
		if len(bases) > 1 && i < len(fd.Sym.Params) {
			var b strings.Builder
			for _, o := range bases {
				fmt.Fprintf(&b, "\n    %s, defined in %s", defaultsSignature(o), simpleName(o.Owner))
			}
			c.warnf(p.P, "MULTIPLE_DEFAULTS_INHERITED_FROM_SUPERTYPES_DEPRECATION_WARNING",
				"more than one function overridden by '%s' declares a default value for '%s: %s': %s\nAs the compiler can not make sure these values agree, this will be prohibited in the future. See: https://youtrack.jetbrains.com/issue/KT-36188. This will become an error in a future release.",
				fd.Name, p.Name, fd.Sym.Params[i].Type, b.String())
		}
	}
}

// defaultsSignature renders function f as kotlinc's messages about
// default values do: fun f(x: Int = ...): Unit.
func defaultsSignature(f *types.FunSym) string {
	ps := make([]string, len(f.Params))
	for i, p := range f.Params {
		ps[i] = p.Name + ": " + p.Type.String()
		if declaresDefault(f, i) {
			ps[i] += " = ..."
		}
	}
	return fmt.Sprintf("fun %s(%s): %s", f.Name, strings.Join(ps, ", "), f.Ret)
}

// directSupertype reports whether class s is a superclass or an interface
// that class cls names in its supertypes.
func directSupertype(cls, s *types.ClassSym) bool {
	return cls != nil && s != nil && (cls.Super == s || slices.Contains(cls.Interfaces, s))
}

// declaresDefault reports whether function f declares a default value for
// its parameter i, rather than inheriting one.
func declaresDefault(f *types.FunSym, i int) bool {
	if d, ok := f.Decl.(*syntax.FunDecl); ok {
		return i < len(d.Params) && d.Params[i].Default != nil
	}
	return f.Decl == nil && f.DefaultsOf == nil && f.Params[i].Default
}

func funDeclaresDefaults(d *syntax.FunDecl) bool {
	for _, p := range d.Params {
		if p.Default != nil {
			return true
		}
	}
	return false
}

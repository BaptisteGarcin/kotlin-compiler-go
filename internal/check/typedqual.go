package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// A qualifier written with type arguments, C<Int>.x in a file with syntax
// errors (File.QualifierTypeArgs), is a class qualifier to K2 that keeps
// them: no companion object is its value, so its members, and those of
// its companion written out, C<Int>.Companion.x, are unresolved, and a
// nested class through it is reported, as through an instance.

// typedQualifier returns the class that x names if x is a class
// qualifier with type arguments: C<Int>, or C<Int>.Companion.
func (c *Checker) typedQualifier(x syntax.Expr) *types.ClassSym {
	if _, ok := c.file.QualifierTypeArgs[x]; ok {
		if cls := c.classRef(x); cls != nil {
			return cls
		}
		// Unit<Int>, or a typealias to Unit, which classRef leaves out.
		if id, ok := x.(*syntax.Ident); ok && !c.isVar(id.Name) && (id.Name == "Unit" || c.unitAlias(id.Name)) {
			return c.u.ext.class("kotlin/Unit")
		}
		return nil
	}
	if m, ok := x.(*syntax.Member); ok && !m.Safe {
		if outer := c.typedQualifier(m.X); outer != nil {
			if cls := c.classRef(m); cls != nil && cls == ensured(outer).Companion {
				return cls
			}
		}
	}
	return nil
}

// typedMember checks x if its receiver is a class qualifier with type
// arguments (see typedQualifier), and reports whether it did.
func (c *Checker) typedMember(x *syntax.Member) (types.Type, bool) {
	if c.typedPackage(x.X) {
		return types.InvalidType, true
	}
	if c.typedStatic(x, nil) {
		return types.Type{}, false
	}
	outer := c.typedQualifier(x.X)
	if outer == nil {
		return types.Type{}, false
	}
	if cls := c.classRef(x); cls != nil {
		if _, direct := c.file.QualifierTypeArgs[x.X]; direct && cls == ensured(outer).Companion {
			// C<Int>.Companion: the arguments are those of an outer
			// class of a nested one.
			c.errorf(rootPos(x), "TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED", "type arguments are only allowed on an outer class of an inner class: %s", outer.DisplayName())
			return objectValue(x, cls), true
		}
		c.typedReceiver(x.X)
		c.errorf(x.P, "NESTED_CLASS_ACCESSED_VIA_INSTANCE_REFERENCE", "nested %s accessed via an instance reference", cls.DisplayName())
		return c.member1(x), true
	}
	c.typedReceiver(x.X)
	c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
	return types.InvalidType, true
}

// typedCall checks call x of a member of a class qualifier with type
// arguments, C<Int>.f(), and reports whether it did: the member is
// unresolved. A nested class's constructor, Outer<Int>.Nested(), is
// reported, and left to the call's checks.
func (c *Checker) typedCall(x *syntax.Call) (types.Type, bool) {
	fn, ok := x.Fun.(*syntax.Member)
	if ok && c.typedPackage(fn.X) {
		c.args(x, nil)
		return types.InvalidType, true
	}
	if !ok || fn.Paren || fn.Grouped || c.typedStatic(fn, x) || c.typedQualifier(fn.X) == nil {
		return types.Type{}, false
	}
	if cls := c.classRef(fn); cls != nil {
		// Generic<Int>.Nested(): since 2.5 an error of the type
		// arguments. An inner class's, Generic<Int>.Inner(), is the
		// call's missing receiver.
		if ensured(cls).Inner {
			return types.Type{}, false
		}
		p, ok := c.file.QualifierTypeArgs[fn.X]
		if !ok {
			p = fn.P
		}
		if c.u.features.On(langfeat.ProhibitGenericQualifiersOnConstructorCalls) {
			c.errorf(p, "GENERIC_QUALIFIER_ON_CONSTRUCTOR_CALL_ERROR", "a qualifier with type arguments can't call the constructor of nested %s", cls.DisplayName())
		} else {
			// Of the written call, whichever way it is checked.
			c.warnf(p, "GENERIC_QUALIFIER_ON_CONSTRUCTOR_CALL_WARNING", "a qualifier with type arguments to call the constructor of nested %s is deprecated", cls.DisplayName())
		}
		return types.Type{}, false
	}
	c.typedReceiver(fn.X)
	if exts := c.companionExts(fn.Name); len(exts) > 0 && c.classRef(fn.X) != nil {
		// Array<String>.f() of companion extensions of other classes:
		// the call of a static, whose type arguments K2 reports too.
		if p, ok := c.file.QualifierTypeArgs[fn.X]; ok {
			c.errorf(p, "TYPE_ARGUMENTS_NOT_ALLOWED", "type arguments are not allowed when static member is accessed")
		}
		if len(exts) == 1 {
			c.errorf(fn.P, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which is a companion extension of %s", fn.Name, exts[0].CompanionRecv.DisplayName())
		} else {
			c.errorf(fn.P, "NONE_APPLICABLE", "none of the %d candidates for '%s' takes the receiver", len(exts), fn.Name)
		}
		c.args(x, nil)
		return types.InvalidType, true
	}
	c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
	c.args(x, nil)
	return types.InvalidType, true
}

// typedReceiver checks x, a class qualifier with type arguments, as a
// receiver: C<Int>.Companion reports its arguments; C<Int> has nothing
// to check.
func (c *Checker) typedReceiver(x syntax.Expr) {
	if m, ok := x.(*syntax.Member); ok {
		c.expr(m, noWant)
	}
}

// typedStatic reports whether x, a member access or the callee of call,
// is a static member of a class whose qualifier, or an outer class's, is
// written with type arguments: E<Int>.X, JavaUtils<Int>.foo(),
// Outer<Int>.Nested.foo(), or the constructor of a SAM interface,
// K<Int>.I { }. kotlinc resolves it as it does without them, which it
// warns of until Kotlin 2.6 (TYPE_ARGUMENTS_NOT_ALLOWED_WARNING, on the
// type arguments of the last part that has them); typedStatics notes them.
func (c *Checker) typedStatic(x *syntax.Member, call *syntax.Call) bool {
	if x.Safe || x.Paren || x.Grouped {
		return false
	}
	var at syntax.Pos
	found := false
	for q := x.X; !found; {
		// A.B<Int>.s: the type arguments of a selector before a dot are
		// those of a name without a call (File.PropTypeArgs).
		if p, ok := c.file.QualifierTypeArgs[q]; ok {
			at, found = p, true
			break
		}
		if p, ok := c.file.PropTypeArgs[q]; ok {
			at, found = p, true
			break
		}
		m, ok := q.(*syntax.Member)
		if !ok || m.Safe {
			return false
		}
		q = m.X
	}
	cls := c.classRef(x.X)
	if cls == nil || ensured(cls).Object || !c.staticMember(x, cls, call) {
		return false
	}
	if c.typedStatics == nil {
		c.typedStatics = map[syntax.Pos]bool{}
	}
	// A companion block's member's are an error, kotlinc's
	// TYPE_ARGUMENTS_NOT_ALLOWED, not only a warning.
	block := c.companionStaticNamed(cls, x.Name)
	c.typedStatics[at] = c.typedStatics[at] || block
	return true
}

// staticMember reports whether x names a static member of class cls, as
// the callee of call or as a value if call is nil: an enum entry or a
// Java static field, a Java static method or an enum's values() or
// valueOf(), a companion extension, or a nested SAM interface, whose
// constructor is called.
func (c *Checker) staticMember(x *syntax.Member, cls *types.ClassSym, call *syntax.Call) bool {
	if c.hasStatic(cls, x.Name) {
		return true
	}
	if call == nil {
		return false
	}
	if len(javaStatics(cls, x.Name)) > 0 || len(c.companionExtsOf(cls, x.Name)) > 0 {
		return true // J<Int>.f(), or C<Int>.f() of companion fun C.f()
	}
	n := c.classRef(x)
	return n != nil && ensured(n).Interface && c.sam(n) != nil
}

// typedPackage reports, as K2 does, a package name written with type
// arguments in qualifier x, kotlin<Int>.annotation: no package resolves
// with them, so the name is unresolved. It reports whether it did.
func (c *Checker) typedPackage(x syntax.Expr) bool {
	for q := x; ; {
		_, typed := c.file.QualifierTypeArgs[q]
		if _, ok := c.file.PropTypeArgs[q]; ok {
			typed = true
		}
		if typed {
			name := c.qualifiedName(q)
			if name == "" || !c.packageName(name) || c.classRef(q) != nil || c.lookupAlias(name) != nil {
				return false
			}
			if id, ok := q.(*syntax.Ident); ok && c.isVar(id.Name) {
				return false
			}
			p := q.Pos()
			if m, ok := q.(*syntax.Member); ok {
				p = m.P
			}
			c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference: %s", name[strings.LastIndex(name, ".")+1:])
			return true
		}
		m, ok := q.(*syntax.Member)
		if !ok || m.Safe || m.Paren || m.Grouped {
			return false
		}
		q = m.X
	}
}

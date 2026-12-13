package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// shadowedField reports a use of Java field f, read, assigned or
// referenced through an instance of cls, that kotlinc 2.5 rejects
// (JAVA_FIELD_SHADOWED_BY_KOTLIN_PROPERTY, while
// ProperFieldAccessGenerationForFieldAccessShadowedByKotlinProperty is
// off), as its FirFieldAccessShadowedByInvisibleKotlinProperty: a Kotlin
// property with a backing field that has f's name, of a subclass of f's
// class that cls is or extends, which the code can't see (Test2().text
// for Test's field text and Test2's private val text), or one of cls's
// companion object (TAG in a subclass of a Java class with a field TAG,
// whose companion declares val TAG).
func (c *Checker) shadowedField(cls *types.ClassSym, f *types.VarSym, p syntax.Pos) {
	if cls == nil || f == nil || f.Owner == nil || !isJavaClass(f.Owner) {
		return
	}
	var shadow *types.VarSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s.External || !s.IsSubclassOf(f.Owner) {
			return true
		}
		if q := s.Prop(f.Name); q != nil && !c.propVisible(q) && q.HasField() {
			shadow = q
			return false
		}
		return true
	})
	if shadow == nil {
		shadow = companionShadow(cls, f.Name)
	}
	switch {
	case shadow == nil:
	case c.shadowNotes != nil:
		*c.shadowNotes = append(*c.shadowNotes, shadowNote{p, shadow})
	default:
		c.fieldShadowed(p, shadow)
	}
}

// shadowNote is a use of a shadowed Java field in a property reference,
// at p, which kpropLambda reports once it knows the reference is bound.
type shadowNote struct {
	p      syntax.Pos
	shadow *types.VarSym
}

// companionShadow returns the property with a backing field named name of
// cls's companion object, declared in the program, or nil.
func companionShadow(cls *types.ClassSym, name string) *types.VarSym {
	comp := cls.Companion
	if comp == nil || comp.External {
		return nil
	}
	var shadow *types.VarSym
	comp.Supertypes(func(s *types.ClassSym) bool {
		if s.External {
			return true
		}
		if q := s.Prop(name); q != nil && q.HasField() {
			shadow = q
			return false
		}
		return true
	})
	return shadow
}

// superShadowedField reports super<S>.x, of type st, that reads or
// assigns a Java field x of a superclass of S which an invisible Kotlin
// property x of S shadows, as shadowedField. p is the property kc
// resolves the access to: the Java field, or S's invisible property.
func (c *Checker) superShadowedField(st types.Type, p *types.VarSym, pos syntax.Pos) {
	cls := c.classOf(st)
	if cls == nil || p.Owner == nil {
		return
	}
	if isJavaClass(p.Owner) {
		c.shadowedField(cls, p, pos)
		return
	}
	if p.Owner.External || c.propVisible(p) {
		return
	}
	if f := instanceField(cls, p.Name); f != nil && c.visibleField(f) {
		c.shadowedField(cls, f, pos)
	}
}

// fieldShadowed reports JAVA_FIELD_SHADOWED_BY_KOTLIN_PROPERTY at p, of
// the Kotlin property shadow.
func (c *Checker) fieldShadowed(p syntax.Pos, shadow *types.VarSym) {
	ensureVar(shadow) // its type, inferred from its initializer
	kw := "val"
	if shadow.Mutable {
		kw = "var"
	}
	c.errorf(p, "JAVA_FIELD_SHADOWED_BY_KOTLIN_PROPERTY", "This variable access is resolved to Java field, but it is clashed with Kotlin property '%s %s: %s' with backing field which leads to the incorrect bytecode generation and failure at runtime. So such calls are prohibited until corresponding bug will be fixed. See https://youtrack.jetbrains.com/issue/KT-56386 for more details.", kw, shadow.Name, shadow.Type)
}

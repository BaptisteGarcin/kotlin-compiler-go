package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The left side of a callable reference to a static-like member: a
// nested class's constructor, an object's or a companion's member, a
// companion's extension, an enum's values, valueOf and entries, or a
// Java class's static member, Outer::Nested, C::create, E::values.
//
// K2 resolves the left side as a type where it is written with type
// arguments or a ?, where it is a typealias of a nullable type, and
// where it names a generic class or a generic typealias of a class. A
// type that misses its type arguments then is an error, kotlinc's
// WRONG_NUMBER_OF_TYPE_ARGUMENTS of G::Nested for class G<A>, also
// through a typealias, but a type with the right number reads as the
// class, whose type arguments the member ignores: G<*>::Nested is fine.
// Of an object's and a companion's members, only the left side without
// type arguments is the object: G<*>::foo is a member of type G<*>.
//
// A ? written there is reserved syntax, reported as a warning
// (INVALID_QUALIFIER_IN_LHS_OF_CALLABLE_REFERENCE_TO_STATIC, a warning
// until ProhibitCallableReferencesToStaticsWithTypeArgumentsOrNullMarkInLhs):
// String?::hashCode is String.Companion's hashCode, E?::values E's. Type
// arguments alone aren't, before CompanionBlocks.
//
// Of a companion block's member and a companion extension, which have no
// receiver, both are an error from the start
// (INVALID_QUALIFIER_IN_LHS_OF_CALLABLE_REFERENCE_TO_STATIC_ERROR):
// G<*>::foo, C?::foo, and Outer<A>.Inner::foo of an inner class's block,
// whose outer class's type arguments count too.

// staticKind is what static-like member a callable reference's left side
// names (see staticLHS).
type staticKind int

const (
	staticNested    staticKind = iota + 1 // Outer::Nested, a nested class's constructor
	staticObject                          // Obj::f, a member of an object, bound to it
	staticCompanion                       // C::f, a member or an extension of C's companion, bound to it
	staticEnum                            // E::values, E::valueOf, E::entries
	staticJava                            // J::f, a Java class's static member
	staticBlock                           // C::f, a companion block's member or a companion extension
)

// staticLHS is the left side of a callable reference to a static-like
// member.
type staticLHS struct {
	name     string          // the class's or typealias's name, as written
	cls      *types.ClassSym // the class it names
	alias    *types.AliasSym // the typealias it names, or nil
	kind     staticKind      // what it names a member of
	args     bool            // written with type arguments, G<*>::m
	nullMark bool            // written with a ?, C?::m
	nested   *types.ClassSym // of staticNested
	ref      *syntax.TypeRef // the left side written with type arguments or a ?, or nil
	callee   *syntax.CallableRef
	typeOnly bool // Obj?::f of fun Obj?.f(): the type, whose arity alone is checked
	blocks   bool // CompanionBlocks is on
}

// staticRefLHS returns the left side of reference r if it names a
// static-like member of a class, and whether it does. Where it doesn't,
// a left side whose typeOnly is set still names the class as a type.
func (c *Checker) staticRefLHS(r *syntax.CallableRef) (staticLHS, bool) {
	ref := r.Type
	if r.Bound != nil || r.X == nil && ref == nil {
		return staticLHS{}, false
	}
	blocks := c.u.features.On(langfeat.CompanionBlocks)
	var name string
	if ref != nil {
		if ref.Known != nil {
			return staticLHS{}, false
		}
		if ref.Outer != nil && !(blocks && c.companionStaticNamed(c.lookupClass(ref.Name), r.Name)) {
			return staticLHS{}, false // Outer<A>.Inner<B>::m, an inner class's type
		}
		name = ref.Name
	} else if n, ok := c.typeName(r.X); ok {
		name = n
	} else {
		return staticLHS{}, false
	}
	if c.lookupTypeParam(name) != nil {
		return staticLHS{}, false
	}
	cls := c.lookupClass(name)
	if cls == nil || ensured(cls).Inner && !(blocks && c.companionStaticNamed(cls, r.Name)) {
		return staticLHS{}, false
	}
	st := staticLHS{name: name, cls: cls, alias: c.lookupAlias(name), ref: ref, callee: r, blocks: blocks}
	if ref != nil {
		st.args, st.nullMark = ref.Args != nil || ref.Outer != nil && typeRefHasArgs(ref.Outer), ref.Nullable
	}
	if st.alias != nil {
		c.resolveAlias(st.alias)
	}
	switch {
	case c.refNested(name, r.Name) != nil:
		st.kind, st.nested = staticNested, c.refNested(name, r.Name)
	case cls.Object:
		if st.nullMark && c.nullableRecvExt(cls, r.Name) {
			// Obj?::f of an extension of Obj?, which takes the type's
			// values: K2 reads the left side as the type.
			st.typeOnly = true
			return st, false
		}
		st.kind = staticObject
	case cls.Companion != nil && c.companionCallable(cls, r.Name):
		st.kind = staticCompanion
	case blocks && c.companionStaticNamed(cls, r.Name):
		st.kind = staticBlock
	case cls.Entries != nil && (r.Name == "values" || r.Name == "valueOf" || r.Name == "entries"):
		st.kind = staticEnum
	case isJavaClass(cls) && c.javaStaticOnly(cls, r.Name):
		st.kind = staticJava
	default:
		return st, false
	}
	if st.args && (st.kind == staticObject || st.kind == staticCompanion) {
		// GTObj<*>::f, G<*>::foo: the type's members, not the object's.
		return st, false
	}
	return st, true
}

// companionCallable reports whether name is, on the left side of a
// reference, a member or an extension of the companion of cls that the
// class itself has no member nor extension of: Level::parse, but B::foo
// is fun B.foo().
func (c *Checker) companionCallable(cls *types.ClassSym, name string) bool {
	if c.hasCallable(cls, name) || c.hasInner(cls, name) || len(c.extCallees(name, cls.This())) > 0 || c.hasExtProp(name, cls.This()) {
		return false
	}
	comp := cls.Companion.This()
	return c.hasCallable(cls.Companion, name) || c.hasInner(cls.Companion, name) || len(c.extCallees(name, comp)) > 0 || c.hasExtProp(name, comp)
}

// hasInner reports whether cls has an inner class name, its own or a
// superclass's, whose constructor a reference names: G::Inner of class G
// whose companion inherits Inner is the companion's, bound to it.
func (c *Checker) hasInner(cls *types.ClassSym, name string) bool {
	n, a := c.innerNamed(cls, name)
	return n != nil && a == nil
}

// innerOf reports whether the class of t has an inner class name, whose
// constructor a call on a t? is then unsafe: a.B(1) for an A? a.
func (c *Checker) innerOf(t types.Type, name string) bool {
	cls := c.classOf(t)
	return cls != nil && c.hasInner(cls, name)
}

// nullableRecvExt reports whether an extension named name takes a
// receiver of the nullable type of object cls.
func (c *Checker) nullableRecvExt(cls *types.ClassSym, name string) bool {
	t := cls.This().Nullable()
	return len(c.extCallees(name, t)) > 0 || c.hasExtProp(name, t)
}

// javaStaticOnly reports whether name is a static field of Java class
// cls, or names its static methods and none of its instance methods.
func (c *Checker) javaStaticOnly(cls *types.ClassSym, name string) bool {
	if c.staticFieldOf(cls, name) != nil {
		return true
	}
	if len(javaStatics(cls, name)) == 0 {
		return false
	}
	for _, f := range c.javaMethods(cls, name) {
		if !f.Static {
			return false
		}
	}
	return true
}

// typeLike reports whether K2 resolves the left side as a type (see
// above): not an object's name without type arguments, ?, or a
// typealias of a nullable type, nor a class's without type parameters.
func (st staticLHS) typeLike() bool {
	if st.blocks {
		// With CompanionBlocks, only type arguments or a ? make it
		// a type: G::f of generic class G is its static-like member.
		return st.args || st.nullMark
	}
	if st.args || st.nullMark || st.alias != nil && st.alias.Type.N {
		return true
	}
	return st.wantArgs() > 0 && !st.cls.Object
}

// wantArgs returns the number of type arguments the left side's class or
// typealias takes.
func (st staticLHS) wantArgs() int {
	if st.alias != nil {
		return len(st.alias.TypeParams)
	}
	return ownTypeParams(st.cls)
}

// checkStaticLHS reports the errors and the warning of left side st, and
// returns false if the reference can't be resolved.
func (c *Checker) checkStaticLHS(st staticLHS) bool {
	if st.typeLike() && !st.args && st.wantArgs() > 0 {
		// G::Nested: a type without its type arguments.
		p := st.namePos()
		if a := st.alias; a != nil {
			c.errorf(p, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for 'typealias %s%s = %s'.", countArgs(len(a.TypeParams)), a.Name, types.TypeParamsString(a.TypeParams), a.Type)
		} else {
			c.errorf(p, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for '%s'.", countArgs(st.wantArgs()), classSymText(st.cls))
		}
		return false
	}
	if st.args && c.classLitType(st.ref, true).K == types.Invalid {
		return false // NG<*>::Nested, with its errors
	}
	if st.kind == staticBlock && (st.nullMark || st.args) {
		c.errorf(st.qualifierPos(), "INVALID_QUALIFIER_IN_LHS_OF_CALLABLE_REFERENCE_TO_STATIC_ERROR",
			"qualifiers in left-hand side of callable reference to static cannot have type arguments or '?'.")
		return true
	}
	if (st.nullMark || st.blocks && st.args) && !st.typeOnly {
		what := "callable reference to static"
		if st.kind == staticObject || st.kind == staticCompanion {
			what = "bound callable reference"
		}
		c.warnf(st.ref.P, "INVALID_QUALIFIER_IN_LHS_OF_CALLABLE_REFERENCE_TO_STATIC_WARNING",
			"qualifiers in left-hand side of %s cannot have type arguments or '?'. This will become an error in a future release. See: https://youtrack.jetbrains.com/issue/KT-84956", what)
	}
	return true
}

// namePos returns the position of the class's name on the left side,
// after its qualifiers: G of a.b.G?::m.
func (st staticLHS) namePos() syntax.Pos {
	if st.ref == nil {
		return st.callee.X.Pos()
	}
	if n := len(st.ref.Parts); n > 0 {
		return st.ref.Parts[n-1]
	}
	return st.ref.P
}

// qualifierPos returns the position of the left side's qualifier, with
// the outer classes written before it: Outer<A> of Outer<A>.Inner::f.
func (st staticLHS) qualifierPos() syntax.Pos {
	r := st.ref
	for r.Outer != nil {
		r = r.Outer
	}
	return r.P
}

// typeRefHasArgs reports whether type r, or an outer class's it is
// written with, has type arguments: Outer<A>.Inner.
func typeRefHasArgs(r *syntax.TypeRef) bool {
	for ; r != nil; r = r.Outer {
		if r.Args != nil {
			return true
		}
	}
	return false
}

// objectLHS returns the expression naming the object or the companion
// that a reference whose left side is st is bound to: the left side as
// written, or without its ?.
func (st staticLHS) objectLHS() syntax.Expr {
	if st.ref == nil {
		return st.callee.X
	}
	return qualifiedExpr(st.name, st.ref.P)
}

// builtinCompanionLHS returns the expression naming the companion of a
// built-in type that reference r, X?::m, is bound to, and the companion,
// or nil if r isn't one: String?::hashCode is String.Companion's
// hashCode, unless the expected type wants a String? (see
// builtinCompanionRef).
func (c *Checker) builtinCompanionLHS(r *syntax.CallableRef) (syntax.Expr, *types.ClassSym) {
	ref := r.Type
	if ref == nil || !ref.Nullable || len(ref.Args) > 0 || ref.Outer != nil || ref.Name == "" {
		return nil, nil
	}
	if c.lookupClass(ref.Name) != nil || c.lookupAlias(ref.Name) != nil {
		return nil, nil
	}
	name := strings.TrimPrefix(ref.Name, "kotlin.")
	obj := c.builtinCompanion(name)
	if obj == nil || !c.hasCallable(obj, r.Name) || name != ref.Name && (c.lookupClass(name) != nil || c.lookupAlias(name) != nil) {
		return nil, nil
	}
	return qualifiedExpr(name, ref.P), obj
}

// mayBindBuiltinCompanion reports whether reference r may be bound to a
// built-in type's companion (see builtinCompanionLHS).
func (c *Checker) mayBindBuiltinCompanion(r *syntax.CallableRef) bool {
	_, comp := c.builtinCompanionLHS(r)
	return comp != nil
}

// javaQualifier returns the expression that names Java class cls as a
// qualifier, by its own name, which an alias of it isn't: a.b.C.Nested.
func javaQualifier(cls *types.ClassSym, p syntax.Pos) syntax.Expr {
	return qualifiedExpr(internalToDotted.Replace(cls.Name), p)
}

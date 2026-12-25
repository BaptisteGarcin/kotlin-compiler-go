// Package types defines Kotlin types and the symbols the checker resolves
// names to. It does not depend on the AST, so AST nodes can carry types.
package types

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/inline"
)

type Kind uint8

const (
	Invalid Kind = iota
	Unit
	Nothing
	Null // the type of the literal `null`, i.e. Nothing?
	Bool // Bool to Short are the primitives (IsPrimitiveKind)
	Int
	Long
	Double
	Char
	Float
	Byte
	Short
	String
	Any // kotlin.Any, java/lang/Object
	Class
	Range     // an Int, Long or Char range or progression; only valid in `for` and `in`
	TypeParam // a type parameter T of a class or function
	TypeVar   // an inference variable, only seen during type checking
)

// Type is a small value type so types can be compared with ==. Every
// expression node holds one, so it is kept to three words.
type Type struct {
	K Kind
	N bool // nullable
	P bool // platform type from Java (T!): nullable, but usable as T
	D bool // TypeParam and TypeVar: definitely non-null (T & Any)
	// E marks a function type with a receiver, A.(B) -> R, which is the
	// function type (A, B) -> R. Each is assignable to the other.
	E bool
	// X is the number of context parameters of a context function type,
	// context(A) B.(C) -> R, which is the function type (A, B, C) -> R
	// with its first X parameters, before the receiver, marked as
	// contexts. Each is assignable to the other too.
	X uint8
	// B marks the boxed form of a value class type, its instances, which
	// only codegen uses: the elements of an array of a value class.
	B bool
	// M is the type's DSL markers, from its annotations: see Markers.
	M uint8
	// F marks a Java collection type that an annotation makes nullable
	// or non-null, which is still, as a platform one is, both the mutable
	// collection and the read-only one: K2's (Mutable)List<T>?. And a
	// Java array type inside another that annotations were read in, which
	// still takes arrays of subtypes: K2's Array<(out) T>.
	F bool
	// Q marks a Java collection type that a mutability annotation makes
	// the mutable collection only (@Mutable): a platform MutableList<T>
	// that, unlike another, isn't also the read-only List<T>.
	Q bool
	C *ClassSym // Class
	// A is a Class's interned type arguments (nil if it has none). For
	// TypeParam and TypeVar it holds the parameter: see Param.
	A *Args
}

var (
	InvalidType = Type{K: Invalid}
	UnitType    = Type{K: Unit}
	NothingType = Type{K: Nothing}
	NullType    = Type{K: Null, N: true}
	BoolType    = Type{K: Bool}
	IntType     = Type{K: Int}
	LongType    = Type{K: Long}
	DoubleType  = Type{K: Double}
	CharType    = Type{K: Char}
	FloatType   = Type{K: Float}
	ByteType    = Type{K: Byte}
	ShortType   = Type{K: Short}
	StringType  = Type{K: String}
	AnyType     = Type{K: Any}
	RangeType   = Type{K: Range} // an Int range; see RangeOf
)

// RangeOf returns the type of ranges of elem, Int, Long or Char.
func RangeOf(elem Type) Type {
	if elem.K == Char || elem.K == Long {
		return Type{K: Range, A: MakeArgs([]Arg{{T: elem}})}
	}
	return RangeType
}

// RangeElem returns the type of a range's elements.
func (t Type) RangeElem() Type {
	if t.K == Range && t.A != nil {
		return t.A.Get(0).T
	}
	return IntType
}

func ClassType(c *ClassSym) Type { return Type{K: Class, C: c} }

func (t Type) Nullable() Type {
	if t.K == Unit || t.K == Invalid || t.K == Range {
		return t
	}
	if t.K == Nothing {
		return NullType
	}
	t.N, t.P, t.D, t.Q = true, false, false, false
	return t
}

func (t Type) NonNull() Type {
	if t.K == Null {
		return NothingType
	}
	t.N, t.P, t.Q = false, false, false
	if t.IsParam() {
		t.D = t.Param().NullableBound()
	}
	return t
}

// Platform marks t as a platform type, as Java values are.
func (t Type) Platform() Type {
	if t.K == Unit || t.IsPrimitive() {
		return t
	}
	t.N, t.P, t.D = true, true, false
	return t
}

// Flex returns the non-null form of a platform type, which is how
// operators and member accesses see it, and t otherwise.
func (t Type) Flex() Type {
	if t.P {
		return t.NonNull()
	}
	return t
}

// IsNumeric reports whether t is a non-null number: Int, Long, Double,
// Float, Byte or Short. Char is no number in Kotlin.
func (t Type) IsNumeric() bool {
	if t.N {
		return false
	}
	switch t.K {
	case Int, Long, Double, Float, Byte, Short:
		return true
	}
	return false
}

// IsPrimitive reports whether t is stored as a JVM primitive.
func (t Type) IsPrimitive() bool { return !t.N && IsPrimitiveKind(t.K) }

// IsPrimitiveKind reports whether values of kind k are JVM primitives
// when they are not nullable: the kinds from Bool to Short.
func IsPrimitiveKind(k Kind) bool { return Bool <= k && k <= Short }

// IsIntLike reports whether a primitive of type t is an int on the JVM's
// stack: Int, Char, Byte, Short and Boolean.
func (t Type) IsIntLike() bool {
	switch t.K {
	case Int, Char, Byte, Short, Bool:
		return !t.N
	}
	return false
}

func (t Type) String() string {
	var s string
	switch t.K {
	case Invalid:
		return "<error>"
	case Null:
		return "Nothing?"
	case Unit, Nothing, Bool, Int, Long, Double, Char, Float, Byte, Short, String, Any:
		s = kindNames[t.K]
	case Class:
		if t.IsFunc() {
			if fs, ok := funcString(t); ok {
				s = fs
				break
			}
		}
		s = t.C.DisplayName()
		if t.A != nil {
			args := make([]string, len(t.A.List))
			for i, a := range t.A.List {
				args[i] = a.String()
			}
			s += "<" + strings.Join(args, ", ") + ">"
		}
	case Range:
		s = t.RangeElem().String() + "Progression"
	case TypeParam, TypeVar:
		s = t.Param().Name
		if t.Param().Union && (t.N || t.P) {
			// The primary type is nullable: String? | E.
			return unionString(t.Param().Bounds[0].Nullable(), t.Param().Bounds[1:])
		}
		if t.N && t.Param().Intersection {
			s = "(" + s + ")"
		}
		if t.D {
			s += " & Any"
		}
	}
	switch {
	case t.P:
		s += "!"
	case t.N:
		s += "?"
	}
	return s
}

// UnionString renders the union type of primary type prim and errors errs
// as kotlinc does: String? | E1 | E2, (() -> Unit)? | E.
func UnionString(prim Type, errs []Type) string { return unionString(prim, errs) }

func unionString(prim Type, errs []Type) string {
	parts := make([]string, 0, 1+len(errs))
	for _, t := range append([]Type{prim}, errs...) {
		s := t.String()
		if t.IsFunc() && t.N && !t.P {
			s = "(" + strings.TrimSuffix(s, "?") + ")?"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " | ")
}

// Wider returns the result type of arithmetic on two numeric types: the
// wider of Int, Long, Float and Double. Byte and Short are promoted to Int.
func Wider(a, b Type) Type {
	switch {
	case a.K == Double || b.K == Double:
		return DoubleType
	case a.K == Float || b.K == Float:
		return FloatType
	case a.K == Long || b.K == Long:
		return LongType
	}
	return IntType
}

type VarKind uint8

const (
	Local VarKind = iota
	Param
	Global // top-level property, a static field on the file facade
	Prop   // class property
	Static // static field of a Java class
	// BackingField is field in a property's accessors: Prop's field.
	BackingField
)

// WarnNull is the nullability that Java annotations kotlinc reports
// only warnings by, as JSR-305's nicknames and defaults under its
// default -Xjsr305=warn or androidx's RecentlyNullable, give a platform
// type, which they leave as it is: kotlinc's enhanced type for warnings.
type WarnNull int8

const (
	WarnNone     WarnNull = iota // no such annotation, or conflicting ones
	WarnNotNull                  // not null, for warnings
	WarnNullable                 // nullable, for warnings
)

// WarnMut is the mutability that Java's mutability annotations of report
// level warn (-Xnullability-annotations), as @Unmodifiable, give a Java
// collection type, which they leave both the mutable collection and the
// read-only one: kotlinc's enhanced type for warnings.
type WarnMut int8

const (
	WarnMutNone  WarnMut = iota // no such annotation, or conflicting ones
	WarnReadOnly                // the read-only collection, for warnings
	WarnMutable                 // the mutable collection, for warnings
)

// VarSym is a local, parameter, top-level property or class property.
// ReturnValue is a callable's return value status, as kotlinc has it
// (ReturnValueStatus) and Kotlin metadata keeps it: whether its value
// must be used, with -Xreturn-value-checker.
type ReturnValue uint8

const (
	ReturnUnspecified ReturnValue = iota
	ReturnMustUse                 // in a scope marked @MustUseReturnValues, or overriding a must-use one
	ReturnIgnorable               // @IgnorableReturnValue
)

type VarSym struct {
	Name string
	// EqualityBound is, for the parameter of an equals with
	// @EqualityBound(X::class) under StrictEquals, X's type with its type
	// arguments star-projected (Invalid if it doesn't resolve); nil
	// without the annotation.
	EqualityBound *Type
	// ReturnValue is a property's return value status, as kotlinc's
	// return value checker judges a read of it.
	ReturnValue ReturnValue
	// Ambiguous is set on a Java class's field when the class declares
	// another of the name, which only broken code does: a use of it is
	// ambiguous, as in K2.
	Ambiguous bool
	Type      Type
	Kind      VarKind
	Mutable   bool
	// Captured is set when a lambda uses a Local or Param. A captured var
	// is kept in a kotlin.jvm.internal.Ref holder that the lambda shares
	// (a one-element array without the standard library).
	Captured bool
	Owner    *ClassSym // Prop, Static
	Facade   string    // Global: internal name of the file facade class
	Pkg      string    // Global: Kotlin package, as FunSym.Pkg
	// InlineGetter and InlineSetter are set on a Global of the class path
	// whose accessors are declared inline.
	InlineGetter, InlineSetter bool
	// Annotations are the descriptors of the annotations of a top-level
	// property of the class path, and Deprecated its deprecation: what
	// the opt-in and deprecation checks know of it.
	Annotations []string
	Deprecated  *Deprecation
	// WarnNull is, for a Java method's parameter or a Java field, the
	// nullability that annotations kotlinc only warns by give its
	// platform type (see WarnNull).
	WarnNull WarnNull
	// WarnMut is, for a Java field, the mutability that annotations
	// kotlinc only warns by give its collection type (see WarnMut).
	WarnMut WarnMut
	// NotNullColl is set on a Java field or parameter whose type, a Java collection,
	// an annotation or null-marked code makes not null, which stays a
	// platform type (see FunSym.NotNullRet).
	NotNullColl bool
	// WarnArg is set on a Java method's parameter whose type is a use
	// of its class's type parameter in code that annotations kotlinc only
	// warns by make null-marked, Chromium's @NullMarked: for warnings,
	// its type is as the type argument is, not null for a
	// Callback<String>.
	WarnArg bool
	// WarnElems is set on a Java method's parameter, or a Java field,
	// whose type has type arguments or elements that, for warnings, code
	// null-marked by such annotations makes not null: the type for
	// warnings, Array<String>? of a String @Nullable [] there.
	WarnElems *Type
	// WarnArgMuts are, for a Java method's parameter, the mutability
	// that Java mutability annotations kotlinc only warns by give its
	// type's arguments, by index, nil if none: a Consumer<@Unmodifiable
	// List<String>>'s, which the parameter of a lambda converted to it
	// has.
	WarnArgMuts []WarnMut
	// Merged is set on a Java method's parameter that is a platform type
	// because its annotation and that of a method it overrides differ: it
	// inherits no nullability from them.
	Merged bool
	// Part is set on a Global of a multi-file class's part that isn't
	// private: the part, whose field and accessors the facade's call.
	Part string
	Decl any

	// Abbrev is what Type keeps of the typealiases it is written as,
	// where it is inferred, or read from a library's metadata: see
	// Abbrev.
	Abbrev *Abbrev

	// Inference of an omitted type, run before the parallel phase.
	Infer      func()
	Resolved   bool
	InProgress bool
	// Reentered counts the references that reached the declaration while
	// its type was being inferred, and ReentryReported the references to
	// it the checker reported for such a cycle where they are; Cyclic is set when its inference
	// ran into such a cycle and its type is an error, which each
	// reference to it is reported for, as kotlinc reports a reference
	// whose type is its recursive implicit type.
	Reentered, ReentryReported int
	Cyclic                     bool
	// RanIntoCycle is set when its inference ran into a cycle of omitted
	// types, whatever its type.
	RanIntoCycle bool

	// FieldT is the type of a final property's explicit backing field,
	// val x: List<T> field = mutableListOf(), if it has one: what x reads
	// as where the field is visible, in the private scope of x.
	FieldT *Type

	// Deferred is set on a local or a class property declared without a
	// value, which code assigns later: val x: Int, then x = 1. The checker
	// checks that it is assigned before it is read, and a val only once.
	Deferred bool
	// InitInLambda is set on a Deferred local val that a lambda which
	// isn't inlined assigns, one called in place exactly once: the lambda
	// shares it, as it does a captured var.
	InitInLambda bool
	// Delegate is set on a local delegated property: the hidden local
	// that holds its delegate, which reading it calls getValue on.
	Delegate *VarSym

	// NoInfer is set on a parameter whose type, or one of its type
	// arguments, is annotated @NoInfer: its argument is chosen by (a
	// context parameter's) or checked against (a value parameter's) the
	// call's type arguments, not used to infer them.
	NoInfer bool
	// Exact is set on a parameter whose type is annotated
	// @kotlin.internal.Exact: its argument's type must be that type.
	Exact bool

	// Shadowed is set on a local or parameter declared with the name of
	// a local or parameter of an enclosing scope, which it hides: as
	// kotlinc's NAME_SHADOWING warning.
	Shadowed bool

	// Parameters of Kotlin and Java functions read from class files.
	Vararg  bool // takes any number of arguments of Type, passed in an array
	Default bool // declares a default value, so the argument can be omitted
	// UnsafeVariance is set on a parameter of a function in the program
	// whose type is annotated @UnsafeVariance: through an out projection
	// of its class, it takes the projection's type, and through a star,
	// the type parameter's bound, not Nothing.
	UnsafeVariance bool

	// Class properties (Prop).
	Abstract bool    // declared without a value: in an interface, or abstract
	Final    bool    // can't be overridden: not open, abstract or override
	Getter   *FunSym // a custom getter
	Setter   *FunSym // a custom setter, or a delegated property's
	// Contracts are, for a library's top-level property, which has no
	// Getter or Setter, functions that hold only its getter's and its
	// setter's contracts (AllowContractsOnPropertyAccessors), or nil.
	Contracts [2]*FunSym
	// Contexts are the context parameters of a property, which its
	// accessors take first, as their Contexts.
	Contexts []*VarSym
	// Alt links the properties of the same name and owner, which Kotlin
	// allows if their context parameters differ, in a ring: the next one,
	// or nil if there is no other. Lookups find the first declared.
	Alt *VarSym
	// FieldUsed is set on a property whose accessors use field, which
	// then has a backing field though both accessors are custom.
	FieldUsed bool
	// SetterPrivate is set on a property with a default private setter,
	// private set: as with kotlinc, there is no setter method, and its
	// class writes the field. SetterModule is set on one with an
	// internal setter of a property that isn't internal: the setter's
	// JVM name ends with it, as Module ends both accessors' names.
	SetterPrivate bool
	SetterModule  string
	// Prop is the property whose field a BackingField is.
	Prop *VarSym
	// OuterOf is set on the outer instance of an outer instance, which an
	// inner class of an inner class reads: OuterOf's field this$0, of
	// class OuterCls.
	OuterOf  *VarSym
	OuterCls *ClassSym
	// BoxedGetter is set on a property whose getter returns the box of
	// its primitive type, as an override's: see FunSym.BoxedRet.
	BoxedGetter bool
	// Lateinit is set on a lateinit property or local var: reading it
	// before it is assigned throws an UninitializedPropertyAccessException.
	Lateinit bool
	// Private is set on a private class or top-level property with
	// default accessors. As with kotlinc, it has no getter or setter: its
	// class or file facade uses its field, and other classes static
	// access$getX$p methods.
	Private bool
	// ConstBad is set by the checker on a const val whose type or
	// initializer isn't constant: reading it isn't constant either.
	ConstBad bool
	// MaybeConst is set on a static final field of a Java source with no
	// Constant only because it reads a Kotlin class's const val.
	MaybeConst bool
	// ConstReads are, with MaybeConst, the Kotlin classes' fields it
	// reads, as Class.field of the class's internal name.
	ConstReads []string
	// Protected is set on a protected field of a Java class, which only
	// code in its subclasses sees.
	Protected bool
	// PackagePrivate is set on a package-private field of a Java class,
	// which only code in its package sees.
	PackagePrivate bool
	// InheritsProtected is set on an override declared without a
	// visibility of a protected property: its accessors are protected.
	InheritsProtected bool
	// PrivateToThis is set on a private property of a class with in or
	// out type parameters whose type breaks their variance: only the
	// class's own this may use it.
	PrivateToThis bool
	// Const is set on a const val, and JvmField on a class or top-level
	// property annotated @JvmField: on the JVM, either is only its field,
	// without accessors. A const of an object is a static field of its
	// class, and one of a companion object of the class it is in: see
	// ConstOwner.
	Const, JvmField bool
	// Constant is the value of a static field of a class from the class
	// path that has one (its ConstantValue), or of a const val of a
	// compiled Kotlin package: an int64 for an integral, Char or Boolean
	// value, a float32, a float64 or a string. Constant expressions can
	// use it, as kotlinc's do.
	Constant any
	// JvmStatic is set on a property of an object annotated @JvmStatic:
	// its accessors are static methods of the object's class, or for a
	// companion object, static methods of the outer class call them.
	JvmStatic bool
	// StaticGetter and StaticSetter are set on a property of an object
	// whose getter or setter is @JvmStatic: by JvmStatic, both, or by
	// the accessor's own annotation, @get:JvmStatic or @JvmStatic set,
	// that one alone.
	StaticGetter, StaticSetter bool
	// CompanionBlock is set on a property declared in a companion block
	// of its Owner, a static member of it (ClassSym.StaticProps): its
	// field and accessors are static members of Owner's class. Code
	// generation makes it a top-level property of that class (Global, in
	// Facade, with no Owner): see codegen.HostCompanionStatics.
	CompanionBlock bool
	// InterfaceStatic is set, for code generation, on an interface's
	// companion block property: its accessors are static methods of the
	// interface, and its field, if it has one, a package-private one of a
	// class beside it, Part, as kotlinc writes them.
	InterfaceStatic bool
	// CompanionRecv is set on a companion extension property, companion
	// val C.p: a top-level property read as C.p, of no receiver on the
	// JVM, in C's static scope.
	CompanionRecv *ClassSym
	// Bridges are the JVM names and descriptors, getX()I, of the getters
	// of overridden properties whose erasure or name differs from this
	// property's getter's.
	Bridges []string
	// SetterBridges are those of the setters of overridden properties
	// whose erasure or name differs from this property's setter's.
	SetterBridges []string
	// Suspend is set on kotlin.coroutines.coroutineContext, which only
	// suspend code can read: the context of its continuation.
	Suspend bool
	// Composable is set on a property whose getter is @Composable: it
	// takes a Composer and an int of change flags, as FunSym.Composable.
	Composable bool
	// JVMGetter and JVMSetter are the names that @get:JvmName and
	// @set:JvmName give the accessors of a property of the program.
	JVMGetter, JVMSetter string
	// ExposedGetter and ExposedSetter are, for a property of the program
	// whose accessors @JvmExposeBoxed exposes, how it exposes its getter
	// and its setter; nil for one it doesn't.
	ExposedGetter, ExposedSetter *Exposure
	// Module is set on an internal class property: the end of its
	// accessors' JVM names, $ and the module's name, as kotlinc mangles them.
	Module string
}

// Visibilities an override declared without one inherits.
const (
	InheritProtected = 1 + iota
	InheritInternal
)

// HasDefaultImpls reports whether Kotlin interface c keeps its members'
// bodies in static methods of a class c$DefaultImpls, which take the
// instance first, and has abstract methods for them: if it was compiled
// without JVM default methods (kotlinc's -jvm-default=disable). A class
// that implements it gets methods that call those it doesn't implement.
func (c *ClassSym) HasDefaultImpls() bool {
	return c.Interface && !c.JVMDefault && !c.Annotation && c.Java == nil && (!c.External || c.KotlinName != "")
}

// KotlinAnnotation reports whether c is a Kotlin annotation class, the
// program's or the class path's, whose instances A(x) create.
func (c *ClassSym) KotlinAnnotation() bool {
	if c.Annotation {
		return true
	}
	if !c.External {
		return false
	}
	c.Ensure()
	return c.AnnotationParams != nil
}

// StaticField reports whether class property v's field is static, as
// kotlinc writes it: a property of a named object, whose class holds it,
// or of a class's companion object, whose outer class does (ConstOwner),
// where kotlin-reflect looks for it. An interface's or an annotation
// class's companion holds its properties' static fields itself, but for an
// interface's @JvmField ones. A property whose outer class has a property
// of the same name has an instance field in the companion.
func (v *VarSym) StaticField() bool {
	if v.CompanionBlock {
		return !v.Const
	}
	o := v.Owner
	if v.Kind != Prop || o == nil || !o.Object || o.Anonymous || o.External || v.Const {
		return false
	}
	if o.CompanionOf == nil || v.JvmField {
		return true
	}
	outer := o.CompanionOf
	if outer.Interface || outer.Annotation {
		return true
	}
	// Where the outer class has a field of the name, kotlinc renames that;
	// kc leaves the companion's field in the companion instead. A
	// companion block's property has one there too.
	if len(outer.StaticProps[v.Name]) > 0 {
		return false
	}
	for _, p := range outer.Props {
		if p.Name == v.Name {
			return false
		}
	}
	return outer.Fields[v.Name] == nil
}

// ConstOwner returns the class whose static field holds property p of an
// object, a const one or one with StaticField: the object's class, or a
// companion's outer class. An interface's or an annotation class's
// companion holds the fields of its properties itself, but for its consts'
// and its @JvmField ones'.
func (v *VarSym) ConstOwner() *ClassSym {
	if v.CompanionBlock {
		return v.Owner
	}
	c := v.Owner.CompanionOf
	if c == nil || (c.Interface || c.Annotation) && !v.Const && !v.JvmField {
		return v.Owner
	}
	return c
}

// HasField reports whether a class or top-level property has a backing
// field: as in Kotlin, if one of its accessors is a default one, or uses
// field. A delegated property's accessors are custom, and only its
// delegate has a field.
func (v *VarSym) HasField() bool {
	return !v.Abstract && (v.Getter == nil || v.Mutable && v.Setter == nil || v.FieldUsed)
}

// FieldClass returns the internal name of the class whose static field
// holds top-level property v: its file facade, or its multi-file class's
// part.
func (v *VarSym) FieldClass() string {
	if v.Part != "" {
		return v.Part
	}
	return v.Facade
}

// Boxed reports whether v is a var captured by a lambda, or a val a
// lambda assigns, which is kept in a kotlin.jvm.internal.Ref holder (a
// one-element array without the standard library).
func (v *VarSym) Boxed() bool { return v.Captured && (v.Mutable || v.InitInLambda) && v.Kind == Local }

// UnitLocal reports whether v is a local of type Unit, which has no
// storage: its value is the Unit object, and an assignment to it only
// evaluates the value.
func (v *VarSym) UnitLocal() bool { return v.Kind == Local && v.Type.K == Unit && v.Delegate == nil }

// FunSym is a top-level function, method, constructor or builtin.
// Effect is a contract's returns(value) implies (p != null) or (p is
// T): if the function returns true (Returns 1), false (Returns 0), at
// all (Returns -1), a value that isn't null (Returns 2) or null (Returns
// 3), its parameter
// at Param (-1: the extension receiver) isn't null, is null if Null, or
// is an Is when that isn't nil.
type Effect struct {
	Returns, Param int
	Is             *Type
	Holds          bool // the parameter, a Boolean, is true: its argument's smart casts
	Negated        bool // with Holds, it is false: the smart casts of its argument being false
	Null           bool // the parameter is null, rather than not null
	Not            bool // with Is: the parameter is not of type Is
	// Or, if not empty, makes the effect a disjunction: one of its
	// alternatives, each with this Returns, a condition or a
	// conjunction (And), holds; the other fields are unset (Param is
	// -2).
	Or []Effect
	// And, if not empty, makes the effect a conjunction, an
	// alternative of an Or, (a && b) || c: all of its effects, each
	// with this Returns, hold; the other fields are unset (Param is
	// -2). Its parts may be disjunctions in turn.
	And []Effect
}

// HoldsIn is a contract's cond holdsIn block effect: the conditions, all
// of which hold while the lambda the function takes as its parameter
// Lambda runs, are of the parameters as an Effect's, without Returns.
type HoldsIn struct {
	Lambda int
	Conds  []Effect
}

// Exposure is how @JvmExposeBoxed exposes a function, constructor or
// accessor of the program to Java: by a boxed form, another method that
// takes and returns the boxes of the value classes it takes and returns
// unboxed, and calls it.
type Exposure struct {
	Name string // the boxed form's JVM name: <init> for a constructor
	// Arg is the jvmName argument of the @JvmExposeBoxed annotation that
	// the boxed form carries, as kotlinc writes it: the name, given or
	// @JvmName's, or "" for one propagated from its class without
	// @JvmName; nil for an annotation without arguments.
	Arg *string
}

// IntrinsicsKotlin is the class that kotlinc names as the owner of the
// built-in functions no class file declares: arrayOfNulls, or
// Any?.toString.
const IntrinsicsKotlin = "kotlin/jvm/internal/Intrinsics$Kotlin"

// LibFun is a top-level function that kc builds in, as the standard
// library declares it: what a FunctionReference to it names.
type LibFun struct {
	Owner string // the facade class, or IntrinsicsKotlin
	Sig   string // the JVM name and descriptor
}

type FunSym struct {
	Name string
	// ReturnValue is the status of the value a call returns, as kotlinc's
	// return value checker judges an unused one: a property's getter has
	// the property's.
	ReturnValue ReturnValue
	TypeParams  []*TypeParamSym
	Params      []*VarSym
	Ret         Type
	Owner       *ClassSym // methods
	Facade      string    // top-level functions
	Pkg         string    // a library top-level function's Kotlin package, if not Facade's (@JvmPackageName)
	Builtin     Builtin
	Decl        any

	// RetAbbrev is what Ret keeps of the typealiases it is written as,
	// where it is inferred, or read from a library's metadata: see
	// Abbrev.
	RetAbbrev *Abbrev

	// Lib is what a reference to the function names, if kc builds it in
	// and its own class and descriptor aren't that; else nil.
	Lib *LibFun

	// Java methods and Kotlin declarations read from class files.
	Static   bool
	Abstract bool
	// Polymorphic is a signature-polymorphic method (JLS 15.12.3): a
	// native varargs method of MethodHandle or VarHandle taking Object...
	Polymorphic bool
	Desc        string // JVM descriptor
	JVMName     string // JVM method name, if it differs from Name
	// Exposed is, for a function or constructor of the program that
	// @JvmExposeBoxed exposes, how it does; nil if it doesn't.
	Exposed  *Exposure
	Operator bool // can be called by an operator, as get by x[i]: Java methods and Kotlin operator funs
	Infix    bool // can be called as an infix operator: a to b
	Ext      bool // an extension function, called on a receiver of type Recv
	// CompanionBlock is set on a function declared in a companion block
	// of its Owner (in ClassSym.Statics, with Static): a static method of
	// Owner's class. Code generation makes it a top-level function of
	// that class (Facade, with no Owner): see codegen.HostCompanionStatics.
	CompanionBlock bool
	// InterfaceStatic is set, for code generation, on an interface's
	// companion block function: a static method of the interface.
	InterfaceStatic bool
	// CompanionRecv is set on a companion extension function, companion
	// fun C.f() (or one of a companion extension property's accessors): a
	// top-level function called as C.f(), of no receiver on the JVM.
	CompanionRecv *ClassSym
	// MissingAnno is set on a function of the class path whose result
	// type has a type annotation of a class the class path doesn't have,
	// and ParamMissingAnno on one with such a parameter type: the
	// annotation class's name, for kotlinc's
	// MISSING_DEPENDENCY_IN_INFERRED_TYPE_ANNOTATION_ERROR.
	MissingAnno, ParamMissingAnno string
	// NoInferRet is set when the result type is annotated
	// @kotlin.internal.NoInfer: the expected type doesn't constrain the
	// call's variables.
	NoInferRet bool
	// NoInferRecv is set when the receiver type is annotated
	// @kotlin.internal.NoInfer: the receiver doesn't constrain the
	// call's variables, and is checked against the type they infer.
	NoInferRecv bool
	Recv        Type // Invalid if kc doesn't support the receiver's type
	// Contexts are the context parameters of a function of the program,
	// context(a: A) fun f(), which calls pass implicitly. On the JVM,
	// it takes them first, before the extension receiver.
	Contexts []*VarSym
	// ViewOf is set on the view of a function that a call resolves
	// against when it passes some of its context arguments by name,
	// f(a = A()) (ExplicitContextArguments): a copy of ViewOf whose
	// Params end with those context parameters, which only named
	// arguments take, and whose Contexts are the others. ViewCtx are
	// their indices in ViewOf's Contexts. Code generation calls ViewOf
	// (see syntax.Call.CtxAt).
	ViewOf  *FunSym
	ViewCtx []int
	// BoxedRet is set on an override whose result is a primitive where
	// a member it overrides has a type parameter or a nullable type: as
	// with kotlinc, its JVM method returns the box, Integer for Int. On a
	// suspend override whose result is a value class where a member it
	// overrides has another type, it returns the value class's box.
	BoxedRet bool
	// ExtSetter is set on the getter of a var extension property of the
	// program: its setter, which takes the receiver and the value.
	ExtSetter *FunSym
	// WarnRet is, for a Java method, the nullability that annotations
	// kotlinc only warns by give its platform result type (see
	// WarnNull).
	WarnRet WarnNull
	// WarnRetType is, for a Java method, its result type for warnings,
	// if code null-marked by annotations kotlinc only warns by makes its
	// type arguments not null, as Box<String> of a Box<String> there
	// (see VarSym.WarnElems): what a call on its value, a Java member
	// taking its type parameter, takes for warnings.
	WarnRetType *Type
	// WarnRetArg is set on a Java method whose result type is a use of
	// its class's type parameter in null-marked code (see
	// VarSym.WarnArg): for warnings, it is as the type argument is.
	WarnRetArg bool
	// WarnRetMut is, for a Java method, the mutability that annotations
	// kotlinc only warns by give its collection result type (see
	// WarnMut).
	WarnRetMut WarnMut
	// NotNullRet is set on a Java method whose result, a Java
	// collection, an annotation or null-marked code makes not null: it
	// stays a platform type, being both the mutable collection and the
	// read-only one (see check.enhanceSignature), but for the warnings of
	// unnecessary null checks it is K2's (Mutable)List<T>.
	NotNullRet bool
	// MarkedRet is set on a Java method whose result jSpecify's
	// null-marked code, not an annotation, makes not a platform type:
	// a method that overrides it doesn't inherit that nullability.
	MarkedRet bool
	// MergedRet is set on a Java method whose result is a platform type
	// because it is annotated nullable where a method it overrides
	// returns a non-null one: it inherits no nullability from them.
	MergedRet   bool
	Unsupported bool // kc can't call it: see Why
	Hidden      bool // @Deprecated(level = HIDDEN): compiled, but not a candidate for calls
	// Synthesized is set on a class path Kotlin class's member that
	// kotlinc generated, as a data class's equals.
	Synthesized bool
	// KotlinNames is set on a Java method that overrides functions of
	// Kotlin: calls name its parameters as theirs (see
	// check.kotlinOverrideNames), not as a Java method's, which they can't.
	KotlinNames bool
	// JavaNames are the parameter names of a method of the program's Java
	// sources, by parameter, which its Params don't take (they are named
	// p, as a class file's): K2 maps a call's named arguments by them,
	// though it allows none (see check.namedArgError).
	JavaNames []string
	// Annotations are the descriptors of the annotations of a method of
	// the class path, La/b/C;, and Deprecated its deprecation: the
	// program's functions have their declaration's.
	Annotations []string
	Deprecated  *Deprecation
	// PropAnnotations are, for an accessor of a property of the class
	// path, the descriptors of the property's annotations, which kotlinc
	// keeps on its $annotations method: its opt-in markers apply to the
	// accessors' uses.
	PropAnnotations []string
	Why             string // why it is unsupported, if not for its types
	// Feature is the feature that Why reports unsupported, if it isn't
	// an inline-only call.
	Feature string
	// Impl is set on a member of a value class of the class path: a
	// static method of Facade, the class, that takes the value first.
	Impl bool
	// SelfStatic is set on the write$Self that the serialization plugin
	// gave a class of the class path (LibSerial): a static method that
	// takes the instance first.
	SelfStatic bool
	// Suspend is set on a suspend function, which on the JVM takes a
	// Continuation last and returns its result as an Object, or
	// COROUTINE_SUSPENDED.
	Suspend bool
	// External is set on an external function or accessor of the
	// program: a native method, without code.
	External bool
	// Composable is set on a @Composable function, as Compose's compiler
	// plugin compiles it: on the JVM it takes a Composer after its
	// parameters, then Changed ints of change flags and Defaults ints of
	// masks of the omitted arguments. See ComposeDesc.
	Composable bool
	Changed    int
	Defaults   int
	// ComposableGetter is set on a composable property's getter, whose
	// name has no hash for a value class it returns, as kotlinc's.
	ComposableGetter bool
	// ComposeMarker is set by the checker on a composable function that
	// a return from the lambda of an inline composable returns from:
	// its body takes the Composer's marker first (see
	// syntax.Jump.ToMarker).
	ComposeMarker bool
	// ComposeDefaults is set on an open composable member with default
	// values: its method takes no masks, and callers call the static
	// name$default method of its owner's ComposeDefaultImpls class, a
	// composable function that takes the parameters, then the object and
	// the extension receiver, computes the omitted ones and calls it.
	ComposeDefaults bool

	Infer      func()
	Resolved   bool
	InProgress bool
	// Reentered counts the references that reached the declaration while
	// its type was being inferred, and ReentryReported the references to
	// it the checker reported for such a cycle where they are; Cyclic is set when its inference
	// ran into such a cycle and its type is an error, which each
	// reference to it is reported for, as kotlinc reports a reference
	// whose type is its recursive implicit type.
	Reentered, ReentryReported int
	Cyclic                     bool

	// Inheritance.
	Final     bool // can't be overridden
	Protected bool // a protected Java or Kotlin member, for subclasses only
	// PackagePrivate is set on a package-private Java method or
	// constructor, which only code in its package sees.
	PackagePrivate bool
	// Private is set on the program's private functions, accessors and
	// constructors, which are private on the JVM. As kotlinc does, other
	// classes call a function through a static accessor, access$name, and
	// a constructor through one that takes an unused marker last.
	Private bool
	// Marker is set on a constructor of the class path that takes a value
	// class: kotlinc makes it private, and callers call the public
	// synthetic one that takes an unused marker last. Desc leaves the
	// marker out, as the constructor for omitted arguments adds its own.
	Marker bool
	// PrivateToThis is set on a private function of a class with in or
	// out type parameters whose signature breaks their variance, as on a
	// VarSym.
	PrivateToThis bool
	// Throws are the classes of the checked exceptions that a function of
	// the program declares with @Throws, by internal name: empty, not
	// nil, for @Throws(). Of a Kotlin class of the class path, they are
	// its method's Exceptions, as kotlinc 2.5 takes them. A bridge
	// declares those of the overridden function, or else the override's
	// (see the code generator's bridgeThrows).
	Throws []string
	// Module is set on an internal member of a class, or an override of
	// one: the end of its JVM name, $ and the module's name, as kotlinc
	// mangles them so that other modules don't call or override it. On a
	// private function of a multi-file class's part, it is $ and the
	// part's name.
	Module string
	// Bridges are the JVM names and descriptors, f(Ljava/lang/Object;)V,
	// of overridden methods whose erasure or name differs from this one's.
	Bridges []string
	// BoxingBridges are the Bridges of an override that returns a value
	// class, unboxed, whose overridden methods return it boxed: their
	// result's type is Any, an interface or a type parameter. A suspend
	// function's result is boxed where it resumes its caller.
	BoxingBridges []string
	// BridgeOf are the overridden functions of the Bridges, by bridge.
	BridgeOf map[string]*FunSym
	// BoxedParams are the indexes of the parameters of type Result, whose
	// functions keep their names, that an overridden function takes as
	// another type, as T: as with kotlinc, they are passed boxed and the
	// function unboxes them. On a Java method, they are the parameters of
	// a primitive's wrapper class that an annotation makes non-null: a
	// @NonNull Long is a Long to Kotlin, passed boxed.
	BoxedParams []int
	// DefaultsOf is set on an override that inherits default values: the
	// overridden method, whose name$default method supplies them.
	DefaultsOf *FunSym
	// KotlinOperator is set on an override of a Kotlin operator function,
	// which is one too (Operator is also set for Java methods), and
	// Inherited on an override declared without a visibility: the
	// overridden function's, InheritProtected or InheritInternal.
	KotlinOperator bool
	Inherited      uint8
	// PublicOnJVM is set on an override that inherits protected from a
	// member of the class path that is public on the JVM: Kotlin's
	// AbstractCollection.toArray(), which is Collection.toArray().
	PublicOnJVM bool

	// Once marks the parameters whose lambdas the function calls exactly
	// once, as its contract says, callsInPlace(f, EXACTLY_ONCE): definite
	// assignment follows the lambda's body as the call's code.
	Once []bool
	// InPlace marks the parameters whose lambdas it calls in place, any
	// number of times, callsInPlace(f) of any kind: they don't run after
	// it returns.
	InPlace []bool
	// ResultOf are the parameters whose lambdas' results the function
	// returns, as its contract's returnsResultOf(f) says: the return
	// value checker judges those results instead of the call.
	ResultOf []int
	// Returned are the parameters (-1: the receiver) the function returns,
	// as its contract's returnsParameter(p) says: the return value checker
	// judges them instead of the call.
	Returned []int
	// AtLeastOnce marks the parameters whose lambdas it calls at least
	// once, callsInPlace(f, AT_LEAST_ONCE): what the lambda's body surely
	// assigns is assigned after the call.
	AtLeastOnce []bool
	// AtMostOnce marks those it calls at most once, callsInPlace(f,
	// AT_MOST_ONCE).
	AtMostOnce []bool

	// Implies are the effects of the function's contract that say what a
	// parameter is if it returns: returns(false) implies (this != null)
	// of String?.isNullOrEmpty().
	Implies []Effect
	// CondReturns are the effects of its contract that say what it
	// returns if a condition of its parameters holds: (x != null) implies
	// returnsNotNull() (ConditionImpliesReturnsContracts). Returns is what
	// it returns, the rest the condition.
	CondReturns []Effect
	// HoldsIn are those that say a condition holds in a lambda it takes:
	// condition holdsIn block (HoldsInContracts).
	HoldsIn []HoldsIn

	// LowPriority is set on a function annotated
	// @LowPriorityInOverloadResolution: a call chooses another that fits
	// as well, as the JVM runBlocking loses to the common one.
	LowPriority bool

	// Inline is set on an inline function of the class path whose body
	// kc can copy into its callers.
	Inline *InlineInfo
	// Declared is set on every inline function of the class path, one
	// kc calls as an intrinsic too, with its parameters' flags, and on
	// every inline property accessor of the class path.
	Declared *InlineFlags
	// Platform is set on a member of a Kotlin collection type that only
	// its Java interface declares, such as forEach(Consumer). As in
	// kotlinc, an extension that fits the call comes first.
	Platform bool
}

// InlineInfo describes an inline function read from a class file. Its
// body is read and analyzed when a call first resolves to it, from any
// of the goroutines that check bodies.
type InlineInfo struct {
	Class   string // the class file with the body: a multifile part or a file facade
	Name    string // the method's name and descriptor
	Desc    string
	Private bool // inline-only: there is no method to call instead
	// Crossinline and Noinline are the flags of each value parameter.
	Crossinline, Noinline []bool
	// Suspend is set on a suspend function, whose body for inlining is
	// name$$forInline if its class has it: name's is a state machine.
	Suspend bool
	// Load reads and analyzes a method of Class.
	Load func(name, desc string) (*inline.Body, error)
	// Owner is set on a member: the class whose instance its static
	// name$default method takes first.
	Owner string

	body, defaults lazyBody
}

type lazyBody struct {
	once sync.Once
	b    *inline.Body
	err  error
}

func (l *lazyBody) get(load func(name, desc string) (*inline.Body, error), name, desc string) (*inline.Body, error) {
	l.once.Do(func() { l.b, l.err = load(name, desc) })
	return l.b, l.err
}

// Body returns the function's analyzed body.
func (i *InlineInfo) Body() (*inline.Body, error) {
	if i.Suspend {
		load := func(name, desc string) (*inline.Body, error) {
			b, err := i.Load(name+"$$forInline", desc)
			if err != nil && i.Private {
				// An inline-only function's body is for inlining.
				return i.Load(name, desc)
			}
			return b, err
		}
		return i.body.get(load, i.Name, i.Desc)
	}
	return i.body.get(i.Load, i.Name, i.Desc)
}

// Defaults returns the body of the function's name$default method, which
// takes the masks of the omitted arguments of its n parameters (see
// MaskInts) and a marker after the parameters, and computes their default
// values first.
func (i *InlineInfo) Defaults(n int) (*inline.Body, error) {
	k := strings.IndexByte(i.Desc, ')')
	desc := i.Desc[:k] + strings.Repeat("I", MaskInts(n)) + "Ljava/lang/Object;" + i.Desc[k:]
	if i.Owner == "" {
		return i.defaults.get(i.Load, i.Name+"$default", desc)
	}
	// A member's takes the receiver first, as an instance method's body
	// does.
	load := func(name, desc string) (*inline.Body, error) {
		b, err := i.Load(name, desc)
		if b != nil {
			b.This = true
		}
		return b, err
	}
	return i.defaults.get(load, i.Name+"$default", "(L"+i.Owner+";"+desc[1:])
}

// ModuleSuffix returns what the JVM names of a module's internal members
// end with: $ and its name, with the characters that aren't letters or
// ASCII digits replaced by _, as kotlinc writes them.
func ModuleSuffix(module string) string {
	if module == "" {
		module = "main"
	}
	return "$" + strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || '0' <= r && r <= '9' {
			return r
		}
		return '_'
	}, module)
}

// Overridable reports whether member f can be overridden: it is open,
// abstract, or an override that isn't final, of a class that isn't, or
// an interface's that isn't private. Compose's plugin runs such a
// composable's body in a replace group, not a restart group.
func (f *FunSym) Overridable() bool {
	return f.Owner != nil && !f.Final && !f.Static && !f.Private && (f.Owner.Interface || !f.Owner.Final)
}

// JVM returns the name of the method on the JVM. The program's functions
// that take or, as members, return values of value classes have mangled
// names, as kotlinc gives them: see Mangle.
func (f *FunSym) JVM() string {
	if f.JVMName != "" {
		return f.JVMName
	}
	if f.Desc == "" && f.Builtin == NotBuiltin && f.Name != "<init>" {
		return mangledName(f) + f.Module
	}
	return f.Name
}

// KProp is a property of a Kotlin class read from metadata, accessed
// through its getter and setter methods.
type KProp struct {
	Getter *FunSym // Ret is the property's type
	Setter *FunSym // nil for a val
	Alt    *KProp  // as VarSym.Alt
	// HiddenSetter is the visibility of a var's setter that the code
	// can't use, "internal" or "private", where Setter is nil.
	HiddenSetter string
	// Stable is set on a final val with a field and the default getter of
	// a friend path's class, which smart casts as the module's own do: the
	// symbol that stands for it in them.
	Stable *VarSym
}

// LibSerial is what the kotlinx.serialization plugin's subclasses of a
// class of the class path need of it: its write$Self, in Methods, and what
// its synthetic constructor takes.
type LibSerial struct {
	// Order are the names of the properties that its serializer writes,
	// in order, its superclasses' first: the plugin's metadata extension.
	Order []string
	// Props are the class's own properties, by name.
	Props map[string]*LibSerialProp
}

// LibSerialProp is a property of a class of the class path that the
// kotlinx.serialization plugin may serialize.
type LibSerialProp struct {
	Sym *VarSym // its name, type and class; an Invalid type if kc can't read it
	// Default is set if it declares a default value, as the plugin tells
	// from the metadata: its primary constructor parameter has one, or,
	// in the body, it has the default getter.
	Default bool
	// AnnotationsName and AnnotationsDesc are the method that holds its
	// annotations, getX$annotations, or "".
	AnnotationsName, AnnotationsDesc string
}

// ClassSym is a user class or a Java class from the class path. Name is the
// JVM internal name: the simple name for user classes, which are in the
// default package, or a name like java/lang/StringBuilder.
type ClassSym struct {
	Name       string
	TypeParams []*TypeParamSym
	CtorParams []*VarSym // all primary constructor parameters
	Props      []*VarSym
	Ctor       *FunSym
	Methods    map[string][]*FunSym
	// ExtMethods are the extension functions declared in the class, which
	// only code in its scope can call, with an instance of it as an
	// implicit receiver.
	ExtMethods map[string][]*FunSym
	// ExtProps are the getters of the extension properties declared in
	// the class, by the properties' names, which ExtMethods' rules apply to.
	ExtProps  map[string][]*FunSym
	Decl      any
	Func      bool // a function type's interface: see FunctionClass
	Anonymous bool // an object expression's class
	// Array is set on Array<T> and the primitive arrays, whose element
	// type is Elem: see ArrayClass.
	Array bool
	Elem  Type
	// Suspend is set on the interface of a suspend function type, and
	// RestrictsSuspension on a class annotated @RestrictsSuspension, in
	// whose suspend lambdas only its members and extensions can suspend.
	Suspend, RestrictsSuspension bool
	// Composable is set on the interface of a composable function type:
	// see Functions.
	Composable bool

	// Java classes. They are created when first referenced and filled in by
	// load on first use; call Ensure before reading the fields below or
	// Methods.
	External bool
	// Source is set, with External, on a class of the program's Java
	// sources that a check loads over a library it shares with other
	// checks: it lives as long as the check.
	Source  bool
	Missing bool // not found or unreadable
	// FromKotlin is set on a class of the class path that Kotlin
	// compiled, read from its metadata.
	FromKotlin bool
	// PreRelease is set on a class of the class path whose metadata marks
	// it as compiled with a pre-release language feature, which a
	// compilation without one can't use (PRE_RELEASE_CLASS).
	PreRelease bool
	// ArityOf is set on a stand-in for the class path's class of its
	// name, ArityOf, in a type of another module's class file that gives
	// that name another number of type arguments: a class of neither's
	// types.
	ArityOf *ClassSym
	// MethodAnnotations reads the annotations of a method of the class
	// file, by its name and descriptor.
	MethodAnnotations func(name, desc string) (*classfile.MethodAnnotations, error)
	Interface         bool
	Abstract          bool // an abstract class or an interface: it can't be instantiated
	// InvisibleMembers are the internal members of a class of another
	// module, which code can't see but subclasses inherit: by function
	// name and parameter count, or "prop " and a property's name, whether
	// the class declares them abstract.
	InvisibleMembers map[string]bool
	// Unseen are the private and internal members of a class of another
	// module, by "fun " or "prop " and name: whether each is internal,
	// else private. Only errors use them, as kotlinc reports a use of one
	// as INVISIBLE_REFERENCE, not UNRESOLVED_REFERENCE.
	Unseen  map[string]bool
	Final   bool // can't be subclassed
	Private bool // not public
	// ErrorClass is set on an error class or object of rich errors,
	// error class E, which extends kotlin.RichError.
	ErrorClass bool
	// PackagePrivate is set, with Private, on a Java class of package
	// visibility, which only code in its package sees, as its
	// package-private members.
	PackagePrivate bool
	// ProtectedNested is set on a protected nested Java class, which
	// only its package and the subclasses of the class it is in see.
	ProtectedNested bool
	// JavaOuter is set on a protected or private nested Java class that
	// isn't inner, whose Outer isn't: the class it is nested in.
	JavaOuter *ClassSym
	// SourceOuter is set on a nested class of the program's Java sources
	// that isn't inner, whose Outer isn't: the class it is nested in,
	// whose supertypes a Kotlin supertype written through it depends on.
	SourceOuter *ClassSym
	// Internal is set on a Kotlin class that is internal to its module,
	// with Private: code under @Suppress("INVISIBLE_REFERENCE") may use it.
	Internal   bool
	Super      *ClassSym
	Interfaces []*ClassSym
	// ErrorSupers are the classes an interface of the sources lists as
	// supertypes, an error (INTERFACE_WITH_SUPERCLASS), which K2 keeps
	// as supertypes: their members are the interface's (Supertypes walks
	// them), though they are no superclass of its.
	ErrorSupers []*ClassSym
	Supers      []Type // generic supertypes from the class's signature, if it has one
	// WarnSupers are a Java class's Supers as the Java annotations kotlinc
	// only warns by make their type arguments, if they make any nullable:
	// SelfType<AK?> of a class extends SelfType<@Nullable AK> in jSpecify's
	// warn mode.
	WarnSupers []Type
	Ctors      []*FunSym
	// HiddenPrimary is set on a class-path Kotlin data class whose
	// primary constructor code here can't call, private, protected or
	// internal to another module: the constructor, which only tells
	// which copy() is the data class's.
	HiddenPrimary *FunSym
	// InternalCtors are a class-path Kotlin class's internal
	// constructors, which only code under @Suppress("INVISIBLE_MEMBER")
	// may call: Result<String>("OK").
	InternalCtors []*FunSym
	Statics       map[string][]*FunSym
	Fields        map[string]*VarSym // static fields
	// StaticProps are the properties declared in the class's companion
	// blocks, by name (VarSym.CompanionBlock); a name may have properties
	// that differ in their context parameters.
	StaticProps map[string][]*VarSym

	// Objects and nested classes. Object is set on object declarations
	// and companion objects, whose one instance is in a static field: see
	// ObjectField. Outer is the class that a nested class or a companion
	// object is declared in.
	Object      bool
	Companion   *ClassSym // the class's companion object, or nil
	CompanionOf *ClassSym // set on a companion object
	Outer       *ClassSym
	Nested      map[string]*ClassSym // the program's nested classes, by name
	Aliases     map[string]*AliasSym // the program's nested typealiases, by name
	// Entries are an enum class's entries, in order; nil for other classes.
	Entries []string
	// Sealed is set on sealed classes and interfaces of the program, whose
	// Subclasses are their direct subclasses.
	Sealed     bool
	Subclasses []*ClassSym
	// JavaSealed is set on a sealed Java class or interface, which no
	// Kotlin class may extend.
	JavaSealed bool
	// RecordComponents are the names of a Java record's components, which
	// are its properties to Kotlin, read by their accessors.
	RecordComponents []string
	// Value is set on the program's value classes, whose instances are
	// the value of their one property, Underlying, wherever they aren't
	// boxed: see Unboxed.
	Value      bool
	Underlying *VarSym
	// FullValue is set on the value classes and value objects that aren't
	// inlined (FullValueClasses): a value class without @JvmInline, of
	// any number of properties, which may be abstract or sealed. On the
	// JVM it is an ordinary class whose generated equals, hashCode and
	// toString, when it is final, compare and print its primary
	// constructor's properties, as a data class's do.
	FullValue bool
	// Data is set on data classes, of the program or the class path.
	Data bool
	// Fun is set on fun interfaces, of the program or the class path, to
	// whose single abstract method lambdas passed for them convert.
	Fun bool
	// Annotation is set on the program's annotation classes: interfaces
	// whose AnnotationParams are their abstract methods.
	Annotation       bool
	AnnotationParams []*VarSym
	// AnnotationDefaults are the default values of a class-path Kotlin
	// annotation class's parameters, by name: their methods'
	// AnnotationDefault.
	AnnotationDefaults map[string]*classfile.ElementValue
	// AnnotationValues are the arguments of a Java source class's own
	// annotations, as javasrc computes them (classfile.Info's).
	AnnotationValues []classfile.Annotation
	// AnnotationOrder are the names of a Java annotation interface's
	// elements, in the order its class file declares them, which its
	// instances' toString follows.
	AnnotationOrder []string
	// MissingJavaSupers stand for the supertypes a Java class file names
	// that the class path doesn't have, which Super and Interfaces leave
	// out: uses of the class are errors, and SAM conversions to it
	// warnings (see check's missingdep.go).
	MissingJavaSupers []*ClassSym
	// Retention and Targets are set on annotation classes, the program's
	// and the class path's.
	Retention Retention
	Targets   Targets
	// Container is set on a repeatable annotation class of the class
	// path: the annotation class that holds several of its annotations.
	Container *ClassSym
	// TargetsKnown is set on an annotation class whose Targets, and
	// whether it is Repeatable, kc knows for sure: the program's, and the
	// class path's that are Kotlin or have a @Target, but not a Java
	// source's, whose class info is only what javasrc reads.
	TargetsKnown bool
	// TargetsRead is set on an annotation class whose Targets were read
	// from a @Target (or are Kotlin's default), even if kc doesn't check
	// them (TargetsKnown): a Java source's, or a Java class's that may be
	// on a type. They decide where an annotation without a use-site
	// target goes, as Kotlin's default rule does.
	TargetsRead bool
	// RecordComponent is set on an annotation class that Java applies to
	// record components: one whose Java @Target has RECORD_COMPONENT, or
	// that has none. A record's component has those of its field's
	// annotations, as kotlinc writes it.
	RecordComponent bool
	// Repeatable is set on an annotation class annotated @Repeatable,
	// @JvmRepeatable or Java's @Repeatable: an element can have several
	// of its annotations.
	Repeatable bool
	// SerialWith is the serializer of a Java class annotated
	// @Serializable(with = S::class), which properties of its type use.
	SerialWith *ClassSym
	// Serial is set on a class of the class path that the kotlinx.serialization
	// plugin gave a write$Self and a synthetic constructor, which the
	// program's subclasses annotated @Serializable call.
	Serial *LibSerial

	// Kotlin classes read from metadata.
	KotlinName string // class id, e.g. kotlin/collections/Map.Entry; "" for Java classes
	// JVMDefault is set on a Kotlin interface, the class path's or the
	// program's, whose members' bodies are default methods, with their
	// name$default methods static methods of the interface (kotlinc's
	// -jvm-default=no-compatibility, and enable). See HasDefaultImpls for the others.
	JVMDefault bool
	// JVMCompat is set on such an interface whose bodies are also static
	// methods of its DefaultImpls class, for code compiled to call them
	// there: kotlinc's -jvm-default=enable, or @JvmDefaultWithCompatibility.
	JVMCompat bool
	KProps    map[string]*KProp // properties
	// Java is set on Kotlin's built-in collection types, such as List and
	// MutableList: the Java class they are on the JVM, java.util.List.
	Java *ClassSym
	// JavaItself is set on the Java class itself of a class Kotlin sees
	// as a built-in type, java.util.List or java.lang.Comparable, which
	// Kotlin code that names it so gets, as K2 has it, rather than the
	// built-in type: its class id is the Java class's.
	JavaItself bool
	// ReadOnly is set on the mutable collection types: List for
	// MutableList. A Java List is a platform MutableList that also takes
	// read-only lists. Mutable is the other way: MutableList for List.
	ReadOnly, Mutable *ClassSym
	// Local is set on a class declared in a block, whose instances hold
	// what its code captures, as an object expression's do.
	Local bool
	// File is set on the program's classes: the class of the file that
	// declares them (see syntax.File.Class), in which a private
	// top-level class is visible.
	File string
	// Inner is set on an inner class, whose instances hold their outer
	// class's in this$0. Its TypeParams are its own and then its outer
	// class's, the last OuterParams of them.
	Inner       bool
	OuterParams int
	// JavaFields are the public and protected instance fields of a Java
	// class, which Kotlin sees as properties: JvmField ones, read and
	// written as fields.
	JavaFields map[string]*VarSym
	// HiddenStaticFields are the static fields of a Java source class
	// deprecated with level HIDDEN, which aren't candidates: J.field is
	// unresolved, and not a variable to assign.
	HiddenStaticFields map[string]bool
	// JavaHidden is set on a class of the program's Java sources: the
	// members Kotlin can't use, which the Analysis API lists all the same.
	JavaHidden *JavaHidden
	// PrivateCtors is set on a Java class with a private constructor,
	// java.lang.System's, which K2 resolves a call to and reports.
	PrivateCtors bool
	// JVMMethods are the methods of a class on the class path, by name
	// and descriptor, with their access flags: also those its Kotlin
	// metadata doesn't declare, such as kotlinc's collection stubs.
	JVMMethods map[string]uint16
	// Annotations are the classes of the annotations of a class on the
	// class path that its class file keeps, such as Compose's @Stable, or
	// of the program's that are classes, and StabilityInferred is the parameters of its
	// @StabilityInferred, which Compose's compiler plugin writes, or -1:
	// see codegen/stability.go.
	Annotations       []*ClassSym
	StabilityInferred int
	// MustUseReturnValues is set on a Java class annotated with
	// @MustUseReturnValues or an annotation kotlinc takes as such
	// (@CheckReturnValue), and on a class of the program annotated with
	// it: the return values of its members must be used.
	MustUseReturnValues bool
	// ValueBased is set on a Java class annotated @jdk.internal.ValueBased,
	// as the JDK's LocalDate and Optional are: its instances have no
	// identity to rely on (see the checker's warn_valuebased.go).
	ValueBased bool
	// Deprecated is the deprecation of a class of the class path.
	Deprecated *Deprecation
	// OptInLevel is the level of the @RequiresOptIn of an annotation
	// class of the class path, ERROR or WARNING, or "" if it isn't an
	// opt-in requirement marker; SubclassOptIn are the internal names of
	// the markers of a class's @SubclassOptInRequired.
	OptInLevel    string
	SubclassOptIn []string

	// Global is set on a class that a package-level variable declares for
	// all compilations in the process, such as kotlin.Array: see MakeArgs.
	Global bool

	load    func(*ClassSym)
	once    sync.Once
	samOnce sync.Once
	sam     *FunSym
	impls   atomic.Pointer[any] // see SAMImpls
	lists   argsTable           // the interned lists whose table is the class's: see MakeArgs

	// supersFinal is set once the class's Super and Interfaces won't
	// change: see SupersFinal. order is then the order Supertypes visits
	// the class and its supertypes in, once a call has visited them all
	// and found each final.
	supersFinal atomic.Bool
	order       atomic.Pointer[[]*ClassSym]
	// desc is the class's descriptor, with the name it is of: code
	// generation renames local and anonymous classes.
	desc atomic.Pointer[classDesc]
}

// classDesc is a class's descriptor, LName;, and the name it has.
type classDesc struct{ name, desc string }

// descriptor returns the class's descriptor. It is the same string each
// time while the class keeps its name: a class file's constant pool
// finds a string it has seen by where the string is.
func (c *ClassSym) descriptor() string {
	if d := c.desc.Load(); d != nil && d.name == c.Name {
		return d.desc
	}
	d := &classDesc{c.Name, "L" + c.Name + ";"}
	c.desc.Store(d)
	return d.desc
}

// SupersFinal records that c's Super and Interfaces won't change any more,
// which lets Supertypes keep the order it visits c's supertypes in. A
// class that load fills in needs none: its supertypes are final once it
// is loaded.
func (c *ClassSym) SupersFinal() { c.supersFinal.Store(true) }

// final reports whether c's Super and Interfaces won't change, after
// c.Ensure().
func (c *ClassSym) final() bool { return c.load != nil || c.supersFinal.Load() }

// SAM returns the single abstract method of a Java interface, which
// lambdas can implement, computing it with find on first use.
func (c *ClassSym) SAM(find func(*ClassSym) *FunSym) *FunSym {
	c.samOnce.Do(func() { c.sam = find(c) })
	return c.sam
}

// SAMImpls returns what SetSAMImpls set, or nil.
func (c *ClassSym) SAMImpls() any {
	if p := c.impls.Load(); p != nil {
		return *p
	}
	return nil
}

// SetSAMImpls sets the declaration, a *syntax.ClassDecl, of a class that
// implements fun interface c, with the members that a class of a lambda
// converted to c needs besides the lambda's method: those that call the
// bodies that c and its superinterfaces compiled without JVM default
// methods have in their DefaultImpls classes, which a lambda of an
// invokedynamic call site can't have. Each declaration that is set is as
// good as another.
func (c *ClassSym) SetSAMImpls(decl any) { c.impls.Store(&decl) }

// NewExternal returns a Java class that load fills in on first use.
func NewExternal(name string, load func(*ClassSym)) *ClassSym {
	return &ClassSym{Name: name, External: true, load: load}
}

// Ensure loads a Java class's members. It is safe for concurrent use.
// Raw reports whether c's type without arguments is a raw type: whether
// c is generic and not an array class.
func (c *ClassSym) Raw() bool {
	c.Ensure()
	return !c.Array && len(c.TypeParams) > 0
}

func (c *ClassSym) Ensure() {
	if c.load != nil {
		c.once.Do(func() { c.load(c) })
	}
}

// This returns the type of this inside the class: the class applied to its
// own type parameters.
func (c *ClassSym) This() Type {
	if len(c.TypeParams) == 0 {
		return ClassType(c)
	}
	// MakeArgs copies the list, so a small one stays on the stack.
	var buf [4]Arg
	args := buf[:0]
	for _, p := range c.TypeParams {
		args = append(args, Arg{T: ParamType(p)})
	}
	return GenericType(c, args)
}

// DisplayName is the name used in messages: the simple name, with the
// classes a nested class is in: Map.Entry.
func (c *ClassSym) DisplayName() string {
	if c.Anonymous {
		return "<anonymous object>"
	}
	if c.KotlinName != "" {
		return c.KotlinName[strings.LastIndexByte(c.KotlinName, '/')+1:]
	}
	return strings.ReplaceAll(c.Name[strings.LastIndexByte(c.Name, '/')+1:], "$", ".")
}

// ObjectField returns the static field that holds an object's instance:
// INSTANCE in the object's class, or for a companion object, a field of
// the class it belongs to named after it.
func (c *ClassSym) ObjectField() (owner, name string) {
	if c.CompanionOf != nil {
		return c.CompanionOf.Name, c.Name[strings.LastIndexByte(c.Name, '$')+1:]
	}
	return c.Name, "INSTANCE"
}

// Supertypes calls fn on c and then on each of its supertypes, superclasses
// before interfaces, until fn returns false.
func (c *ClassSym) Supertypes(fn func(*ClassSym) bool) {
	if order := c.order.Load(); order != nil {
		for _, s := range *order {
			if !fn(s) {
				return
			}
		}
		return
	}
	// Most classes have a few supertypes: the queue doubles as the
	// set of those seen, searched linearly, until a map pays off.
	var buf [16]*ClassSym
	queue := append(buf[:0], c)
	var seen map[*ClassSym]bool
	// The classes visited, while all are final; their number when not.
	var vbuf [16]*ClassSym
	visited, final := vbuf[:0], true
	for i := 0; i < len(queue); i++ {
		s := queue[i]
		if seen != nil {
			if seen[s] {
				continue
			}
			seen[s] = true
		} else if slices.Contains(queue[:i], s) {
			continue
		} else if i >= 32 {
			seen = make(map[*ClassSym]bool, 2*len(queue))
			for _, q := range queue[:i+1] {
				seen[q] = true
			}
		}
		s.Ensure()
		if final = final && s.final(); final {
			visited = append(visited, s)
		}
		if !fn(s) {
			return
		}
		if s.Super != nil {
			queue = append(queue, s.Super)
		}
		queue = append(queue, s.Interfaces...)
		queue = append(queue, s.ErrorSupers...)
	}
	// All visited, and none will change: later calls walk this order.
	if final {
		order := slices.Clone(visited)
		c.order.Store(&order)
	}
}

// JVMSupertypes is Supertypes without the ErrorSupers, which the class
// file doesn't inherit from: those of a class's JVM signatures.
func (c *ClassSym) JVMSupertypes(fn func(*ClassSym) bool) {
	if !c.hasErrorSupers() {
		c.Supertypes(fn)
		return
	}
	seen := map[*ClassSym]bool{}
	queue := []*ClassSym{c}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		if seen[s] {
			continue
		}
		seen[s] = true
		s.Ensure()
		if !fn(s) {
			return
		}
		if s.Super != nil {
			queue = append(queue, s.Super)
		}
		queue = append(queue, s.Interfaces...)
	}
}

// hasErrorSupers reports whether a supertype of c, or c, has ErrorSupers.
func (c *ClassSym) hasErrorSupers() bool {
	found := false
	c.Supertypes(func(s *ClassSym) bool {
		found = len(s.ErrorSupers) > 0
		return !found
	})
	return found
}

// IsSubclassOf reports whether c is d or inherits from it.
func (c *ClassSym) IsSubclassOf(d *ClassSym) bool {
	found := false
	c.Supertypes(func(s *ClassSym) bool {
		found = s == d
		return !found
	})
	return found
}

func (c *ClassSym) Prop(name string) *VarSym {
	for _, p := range c.Props {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// GetterName and SetterName give the JVM accessor names of a property,
// following Kotlin's rule for properties named isSomething. Kotlin uses the
// same rule to see Java getters and setters as properties.
func GetterName(p string) string {
	if isPrefixed(p) {
		return p
	}
	return "get" + capitalize(p)
}

func SetterName(p string) string {
	if isPrefixed(p) {
		return "set" + p[2:]
	}
	return "set" + capitalize(p)
}

func capitalize(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func isPrefixed(p string) bool {
	return len(p) > 2 && strings.HasPrefix(p, "is") && 'A' <= p[2] && p[2] <= 'Z'
}

// Builtin identifies a function or member that maps directly to JDK code.
type Builtin uint8

const (
	NotBuiltin Builtin = iota
	Println
	Print
	StrLength
	StrIsEmpty
	StrUppercase
	StrLowercase
	StrSubstring
	ToInt
	ToLong
	ToDouble
	ToChar
	ToFloat
	ToByte
	ToShort
	ToString
	StrGet         // String.get(index), s[i]: charAt
	StrToCharArray // String.toCharArray()
	StrPlus        // String.plus(other): concatenation, as with +
	NewString      // String(chars)
	CharCode       // Char.code: the char's int value
	CharMethod     // a Char function that is a static method of java.lang.Character: see CharMethods
	NewInstance    // an inline-only factory such as mutableListOf(): a constructor of the class in Facade
	MapSet         // MutableMap.set(key, value), map[key] = value: put
	EntryKey       // Map.Entry.component1(): getKey
	EntryValue     // Map.Entry.component2(): getValue
	Bitwise        // Int's and Long's and, or, xor, shl, shr, ushr and inv: see BitwiseOps
	OperatorFun    // a number's or Char's operator function, called by name: 1.plus(2), see OperatorFunType
	IsInitialized  // this::x.isInitialized, of a lateinit property: its field isn't null
	RefName        // ::f.name, a constant: the Member's X is the name's string literal, or the reference if its receiver has effects

	// Inline-only preconditions and errors of the standard library.
	Require
	Check
	ErrorCall // error(message)
	Todo      // TODO(), TODO(reason)
	RequireNotNull
	CheckNotNull

	// Arrays: the members of the array classes, their constructors and
	// the standard library's factories, which kotlinc knows.
	ArrayGet
	ArraySet
	ArraySize
	ArrayClone
	ArrayNew     // IntArray(size), arrayOfNulls<T>(size)
	ArrayInit    // Array(size) { init }, IntArray(size) { init }
	ArrayLiteral // arrayOf(...), intArrayOf(...), emptyArray(): the vararg array
	ToTypedArray // Collection<T>.toTypedArray()
	EnumValues   // enumValues<T>(): T.values()
	EnumValueOf  // enumValueOf<T>(name): T.valueOf(name)
	TypeOf       // typeOf<T>(): T's KType, built with kotlin.jvm.internal.Reflection

	// ThenToString is an inline-only function that calls another facade
	// method (its JVMName and Desc) and converts the result with
	// toString(): String.trim().
	ThenToString

	// SuspendIntrinsic is suspendCoroutineUninterceptedOrReturn { c ->
	// ... }: the lambda is inlined, with c the caller's continuation, and
	// its result is the call's, COROUTINE_SUSPENDED if it suspends.
	SuspendIntrinsic

	// ComposeKey is Compose's key(keys...) { ... }: the lambda is inlined
	// in a movable group, whose key the keys are (see codegen/compose.go).
	ComposeKey

	// UnsafeCoerce is `kc$coerce`<R>(x), which only the code kc writes
	// for compiler plugins calls: x, of a value class type held unboxed,
	// as R, the type of its underlying value, or the other way round. On
	// the JVM the value is unchanged, as with kotlinc's IR's unsafe
	// coerce.
	UnsafeCoerce
)

// BitwiseOps are the bitwise functions of Int and Long, which are JVM
// instructions: the shifts take an Int count, the others another operand
// of the receiver's type, and inv none.
var BitwiseOps = map[string]bool{"and": true, "or": true, "xor": true, "shl": true, "shr": true, "ushr": true, "inv": true}

// OperatorFuns are the operator functions of the numbers and Char that
// are JVM instructions, by their number of arguments.
var OperatorFuns = map[string]int{
	"plus": 1, "minus": 1, "times": 1, "div": 1, "rem": 1, "compareTo": 1,
	"inc": 0, "dec": 0, "unaryMinus": 0, "unaryPlus": 0,
}

// OperatorFunType returns the type operator function name of a receiver
// of type recv computes in, given an argument of type arg (ignored for
// the unary ones), and its result's type. As with the operators, numbers
// are computed in the wider of their types, with Byte and Short promoted
// to Int, and Chars as Ints: a Char plus or minus an Int is a Char, and
// the difference of two Chars an Int. inc and dec keep the receiver's
// type.
func OperatorFunType(name string, recv, arg Type) (op, result Type, ok bool) {
	switch {
	case name == "inc" || name == "dec":
		return Wider(recv, IntType), recv, recv.IsNumeric() || recv == CharType
	case name == "unaryMinus" || name == "unaryPlus":
		w := Wider(recv, IntType)
		return w, w, recv.IsNumeric()
	case recv.IsNumeric() && arg.IsNumeric():
		w := Wider(recv, arg)
		if name == "compareTo" {
			return w, IntType, true
		}
		return w, w, true
	case recv != CharType:
	case (name == "plus" || name == "minus") && arg == IntType:
		return IntType, CharType, true
	case (name == "minus" || name == "compareTo") && arg == CharType:
		return IntType, IntType, true
	}
	return InvalidType, InvalidType, false
}

// kindNames are the simple names of the kinds' built-in classes: Int.
var kindNames = [...]string{
	Unit: "Unit", Nothing: "Nothing", Bool: "Boolean", Int: "Int", Long: "Long", Double: "Double",
	Char: "Char", Float: "Float", Byte: "Byte", Short: "Short", String: "String", Any: "Any",
}

// kindIDs are the class ids of the kinds' built-in classes, kotlin/Int,
// and idKinds the kinds by class id.
var kindIDs, idKinds = func() (ids [len(kindNames)]string, kinds map[string]Kind) {
	kinds = map[string]Kind{}
	for k, n := range kindNames {
		if n != "" {
			ids[k] = "kotlin/" + n
			kinds[ids[k]] = Kind(k)
		}
	}
	return ids, kinds
}()

// Name returns the simple name of kind k's built-in class, Int, and ""
// if it has none.
func (k Kind) Name() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return ""
}

// ClassID returns the class id of kind k's built-in class, kotlin/Int,
// and "" if it has none.
func (k Kind) ClassID() string {
	if int(k) < len(kindIDs) {
		return kindIDs[k]
	}
	return ""
}

// IDKind returns the kind whose built-in class has class id id, and
// Invalid if there is none.
func IDKind(id string) Kind { return idKinds[id] }

// Prim describes a kind whose non-null values are JVM primitives.
type Prim struct {
	Desc  string // the JVM descriptor: I
	Box   string // the class that holds it as an object: java/lang/Integer
	Unbox string // the box's method that returns the value: intValue
}

// prims are the primitive kinds' descriptions, by kind; the others' are
// zero.
var prims = [...]Prim{
	Bool:   {"Z", "java/lang/Boolean", "booleanValue"},
	Int:    {"I", "java/lang/Integer", "intValue"},
	Long:   {"J", "java/lang/Long", "longValue"},
	Double: {"D", "java/lang/Double", "doubleValue"},
	Char:   {"C", "java/lang/Character", "charValue"},
	Float:  {"F", "java/lang/Float", "floatValue"},
	Byte:   {"B", "java/lang/Byte", "byteValue"},
	Short:  {"S", "java/lang/Short", "shortValue"},
}

// PrimKinds are the primitive kinds, in the order of their kinds.
var PrimKinds = []Kind{Bool, Int, Long, Double, Char, Float, Byte, Short}

// PrimOf describes kind k, all of whose fields are empty if k isn't
// primitive.
func PrimOf(k Kind) *Prim {
	if int(k) < len(prims) {
		return &prims[k]
	}
	return &prims[Invalid]
}

// descKinds are the primitive kinds, and Unit, by JVM descriptor.
var descKinds = func() (t [128]Kind) {
	for _, k := range PrimKinds {
		t[prims[k].Desc[0]] = k
	}
	t['V'] = Unit
	return t
}()

// DescKind returns the kind of one-byte JVM descriptor d, a primitive's or
// V, Unit, and Invalid for any other.
func DescKind(d byte) Kind { return descKinds[d&127] }

// BoxKind returns the primitive kind that JVM class name boxes, and
// Invalid if it boxes none.
func BoxKind(name string) Kind {
	for _, k := range PrimKinds {
		if prims[k].Box == name {
			return k
		}
	}
	return Invalid
}

// CharMethods are Char functions that the standard library declares
// inline-only and that are static methods of java.lang.Character, by
// Kotlin name. The is functions return Boolean, the others Char.
var CharMethods = map[string]string{
	"isDigit": "isDigit", "isLetter": "isLetter", "isLetterOrDigit": "isLetterOrDigit",
	"isUpperCase": "isUpperCase", "isLowerCase": "isLowerCase", "isTitleCase": "isTitleCase",
	"isISOControl": "isISOControl", "isDefined": "isDefined",
	"isJavaIdentifierStart": "isJavaIdentifierStart", "isJavaIdentifierPart": "isJavaIdentifierPart",
	"uppercaseChar": "toUpperCase", "lowercaseChar": "toLowerCase", "titlecaseChar": "toTitleCase",
}

// Desc returns the JVM descriptor of a type: its erasure, with nullable
// primitives boxed. It reports false for types that have none, such as
// an unresolved type.
func Desc(t Type) (string, bool) {
	if Unboxed(t) {
		return Desc(Repr(t))
	}
	if t.IsParam() {
		return Desc(Erase(t))
	}
	if IsPrimitiveKind(t.K) {
		if t.N {
			return "L" + prims[t.K].Box + ";", true
		}
		return prims[t.K].Desc, true
	}
	switch t.K {
	case Unit:
		return "V", true
	case Nothing, Null:
		// Never a value, or only null: as with kotlinc, a java.lang.Void,
		// of a parameter, field or result that only ever holds null.
		return "Ljava/lang/Void;", true
	case Any:
		return "Ljava/lang/Object;", true
	case String:
		return "Ljava/lang/String;", true
	case Class:
		if t.C.Array {
			return arrayDesc(t)
		}
		return t.C.descriptor(), true
	}
	return "", false
}

// ParamsDesc returns the parameter part of a method descriptor, (I...),
// or false if a parameter's type has no descriptor.
func ParamsDesc(params []*VarSym) (string, bool) {
	var buf [descBuf]byte
	b, ok := appendParamsDesc(buf[:0], params)
	if !ok {
		return "", false
	}
	return string(b), true
}

// descBuf is the size most method descriptors fit in: one is put together
// in a buffer of this size on the stack, and so allocated once, at its
// length.
const descBuf = 192

func appendParamsDesc(b []byte, params []*VarSym) ([]byte, bool) {
	b = append(b, '(')
	for _, p := range params {
		d, ok := ParamDesc(p.Type)
		if !ok {
			return b, false
		}
		b = append(b, d...)
	}
	return append(b, ')'), true
}

// ParamDesc returns the descriptor of a parameter of type t: as with
// kotlinc, one of type Nothing?, which only ever holds null, is a
// java.lang.Void, and one of type Unit a kotlin.Unit.
func ParamDesc(t Type) (string, bool) {
	switch t.K {
	case Null:
		return "Ljava/lang/Void;", true
	case Unit:
		return "Lkotlin/Unit;", true
	}
	return Desc(t)
}

// MethodDesc returns the descriptor of a method with these parameters and
// result, or false if a type has no descriptor.
func MethodDesc(params []*VarSym, ret Type) (string, bool) {
	var buf [descBuf]byte
	b, ok := appendParamsDesc(buf[:0], params)
	r, rok := RetDesc(ret)
	if !ok {
		return r, false
	}
	return string(append(b, r...)), rok
}

// RetDesc returns the descriptor of a method's result of type t. As with
// kotlinc, a function that returns Nothing, which it never does, or
// Nothing?, which is only ever null, returns a java.lang.Void.
func RetDesc(t Type) (string, bool) {
	if t.K == Nothing && !t.N || t.K == Null {
		return "Ljava/lang/Void;", true
	}
	return Desc(t)
}

// FunDesc returns a function's JVM descriptor: the one read from its class
// file, or the one computed from its signature. It is "" if a type in the
// signature has no descriptor, such as an unresolved type.
func FunDesc(f *FunSym) string {
	if f.Desc != "" {
		return f.Desc
	}
	d, ok := MethodDesc(f.Params, JVMRet(f))
	if !ok {
		return ""
	}
	if f.Suspend {
		d = SuspendDesc(d)
	}
	if f.Composable {
		if TakesMasks(f) {
			d = BoxDefaults(d, f.Params)
		}
		d = ComposeDesc(d, f.Changed+f.Defaults)
	}
	return d
}

// GetterType returns the type that property p's getter returns on the
// JVM: its field's, boxed if BoxedGetter is set.
func GetterType(p *VarSym) Type {
	if p.BoxedGetter && p.Type.IsPrimitive() {
		return p.Type.Nullable()
	}
	if p.FieldT != nil && p.Type.K != Unit {
		return p.Type // not an explicit backing field's
	}
	return FieldType(p)
}

// unitObject is kotlin.Unit's class, the type of Unit as an object.
var unitObject = &ClassSym{Name: "kotlin/Unit", KotlinName: "kotlin/Unit", External: true, Final: true, Global: true}

// FieldType returns the type of property p's field, and of its setter's
// parameter, on the JVM: its type, but as with kotlinc a Unit property
// holds the kotlin.Unit object.
func FieldType(p *VarSym) Type {
	if p.FieldT != nil {
		return *p.FieldT // an explicit backing field's
	}
	if p.Type.K == Unit {
		return ClassType(unitObject)
	}
	return p.Type
}

// JVMRet returns the type of f's result on the JVM: its result type,
// boxed if BoxedRet is set, as it is on a Unit property's getter, which
// returns the kotlin.Unit object.
func JVMRet(f *FunSym) Type {
	if f.Ret.K == Unit && f.BoxedRet && !f.Suspend {
		return ClassType(unitObject)
	}
	r := HeldAs(f.Ret)
	if f.Suspend && f.BoxedRet && Unboxed(r) {
		return Boxed(r)
	}
	if i := strings.IndexByte(f.Desc, ')'); i >= 0 && Unboxed(r) && f.Desc[i+1:] == "L"+r.C.Name+";" {
		return Boxed(r) // a Java method's, which returns the box
	}
	if !r.IsPrimitive() || f.Suspend {
		return f.Ret // a suspend function's continuation unboxes it
	}
	boxed := f.BoxedRet
	if i := strings.IndexByte(f.Desc, ')'); i >= 0 && strings.HasPrefix(f.Desc[i+1:], "L") {
		boxed = true // a class file's method that returns the box
	}
	if boxed {
		return r.Nullable()
	}
	return f.Ret
}

// ContinuationDesc is the descriptor of the parameter that suspend
// functions take last.
const ContinuationDesc = "Lkotlin/coroutines/Continuation;"

// SuspendDesc returns the descriptor of a suspend function whose
// descriptor without its continuation is d.
func SuspendDesc(d string) string {
	return d[:strings.IndexByte(d, ')')] + ContinuationDesc + ")Ljava/lang/Object;"
}

// ComposerDesc is the descriptor of the parameter that composable
// functions take after their own.
const ComposerDesc = "Landroidx/compose/runtime/Composer;"

// ComposeDesc returns the descriptor of a composable function whose
// descriptor without its Composer and ints is d: it takes ints more
// ints after the Composer.
func ComposeDesc(d string, ints int) string {
	i := strings.IndexByte(d, ')')
	return d[:i] + ComposerDesc + strings.Repeat("I", ints) + d[i:]
}

// ChangedInts returns how many ints of change flags a composable function
// takes for slots parameters and receivers: each holds the flags of ten,
// and there is one at least.
func ChangedInts(slots int) int { return max(1, (slots+9)/10) }

// DefaultInts returns how many ints of masks of the omitted arguments a
// composable function with n parameters takes, if any has a default
// value: each holds the bits of 31.
func DefaultInts(n int) int { return (n + 30) / 31 }

// MaskInts returns how many ints of masks of the omitted arguments a
// name$default method or a constructor for omitted arguments takes for a
// function with n parameters, as kotlinc writes them: one for every 32.
func MaskInts(n int) int { return max(1, (n+31)/32) }

// DefaultBits returns the number of bits of f's masks of omitted
// arguments: as kotlinc's, its context parameters come before its
// parameters, but not its receivers.
func DefaultBits(f *FunSym) int { return len(f.Contexts) + len(f.Params) }

// KotlinParamsDesc returns the parameters part of descriptor d, "(...)",
// without a composable function's Composer and ints, if f is one.
func KotlinParamsDesc(d string, f *FunSym) string {
	d = d[:strings.IndexByte(d, ')')+1]
	if i := strings.LastIndex(d, ComposerDesc); f.Composable && i >= 0 {
		d = d[:i] + ")"
	}
	return d
}

// Deprecation is what a class file says of a deprecated class or method:
// the message and level of its @kotlin.Deprecated, or Java's
// deprecation, which kotlinc reports as "Deprecated in Java".
type Deprecation struct {
	Message string
	Level   string // WARNING, ERROR or HIDDEN
	// Since is set on the deprecation, of level HIDDEN, of a declaration
	// whose @SinceKotlin version the API version doesn't reach: that
	// version, which kotlinc's API_NOT_AVAILABLE names.
	Since string
	// Requires is set on the deprecation that a version requirement of
	// the declaration's metadata, which the compiler doesn't meet, gives
	// it: the version it requires, and Current the compiler's version of
	// that kind, which kotlinc's VERSION_REQUIREMENT_DEPRECATION names.
	Requires, Current string
}

// InlineFlags are the crossinline and noinline flags of each value
// parameter of an inline function.
type InlineFlags struct {
	Crossinline, Noinline []bool
	// Class is the class file whose metadata declares the inline function
	// or accessor, and which holds its body: the class, or the file
	// facade's part. It is empty for a member of a built-in type.
	Class string
}

// JavaHidden are the members of a Java source class that Kotlin can't use:
// its package-private and private methods and constructors (named
// "<init>"), in class order, and its fields of those visibilities, and
// protected static ones.
type JavaHidden struct {
	Methods []*FunSym
	Fields  []*VarSym
}

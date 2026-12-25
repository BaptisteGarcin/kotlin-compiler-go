package kmeta

import (
	"encoding/binary"
	"math"
	"slices"
)

// The declarations in Kotlin metadata, decoded from the messages of
// core/metadata/src/metadata.proto and the JVM extensions of
// core/metadata.jvm/src/jvm_metadata.proto in the Kotlin repository.

// Type is a use of a type in a signature.
type Type struct {
	Class     string // class id, e.g. kotlin/collections/Map.Entry; "" for a type parameter
	Param     int    // type parameter id, if Class is ""
	ParamName string // type parameter name, if the type refers to one by name
	Args      []Arg
	Nullable  bool
	Flags     int   // TypeSuspend, TypeDefinitelyNonNull
	Upper     *Type // the upper bound of a flexible type, or nil
	// Raw is set on a raw Java type, List of Java's List: JvmProtoBuf.isRaw.
	Raw   bool
	Outer *Type // the outer class's type, for an inner class
	// ExtFunc is set on a function type with a receiver, A.(B) -> C:
	// kotlin.Function2<A, B, C> annotated @ExtensionFunctionType.
	ExtFunc bool
	// Contexts is the number of context parameters of a context function
	// type, context(A) (B) -> C: kotlin.Function2<A, B, C> annotated
	// @ContextFunctionTypeParams(1).
	Contexts int
	// Composable is set on a composable function type, @Composable () ->
	// Unit: kotlin.Function0<Unit> annotated
	// @androidx.compose.runtime.Composable, as Compose's compiler plugin
	// writes it.
	Composable bool
	// NoInfer is set on a type annotated @kotlin.internal.NoInfer, as
	// contextOf's context parameter's, which doesn't infer a call's type
	// arguments.
	NoInfer bool
	// Abbrev is the typealias type the type was written as, if it was:
	// a type whose Alias is the typealias's class id, with the alias's
	// type arguments; the type itself is the alias's expansion.
	Abbrev *Type
	// Alias is the typealias of an Abbrev, whose Class is "".
	Alias string
	// Annotations are the type's other annotations, @A T, with their
	// arguments.
	Annotations []*Annotation
}

// Type flags.
const (
	TypeSuspend           = 1 << 0
	TypeDefinitelyNonNull = 1 << 1
)

// Arg is a type argument. Type is nil for Star.
type Arg struct {
	Proj Projection
	Type *Type
}

type Projection int

const (
	In Projection = iota
	Out
	Inv
	Star
)

// TypeParam is a type parameter of a class, function or property.
type TypeParam struct {
	ID       int // what Type.Param refers to
	Name     string
	Reified  bool
	Variance Projection // In, Out or Inv
	Bounds   []*Type
	// OnlyInput is set by @kotlin.internal.OnlyInputTypes, which the JVM
	// extension typeParameterAnnotation keeps.
	OnlyInput bool
	// Annotations are the type parameter's other annotations, which
	// typeParameterAnnotation keeps too.
	Annotations []*Annotation
}

// Param is a value parameter.
type Param struct {
	Flags  int
	Name   string
	Type   *Type
	Vararg *Type // the element type of a vararg parameter, or nil
	// EqualityBound is the @EqualityBound of equals's parameter
	// (StrictEquals), or nil.
	EqualityBound *Type
	// Annotations are the parameter's annotations, which metadata keeps
	// as kotlinc 2.5 writes them (AnnotationsInMetadata).
	Annotations []*Annotation
}

// Value parameter flags.
const (
	ParamDeclaresDefault = 1 << 1
	ParamCrossinline     = 1 << 2
	ParamNoinline        = 1 << 3
)

// JVMSig is the JVM name and descriptor of a method or field.
type JVMSig struct{ Name, Desc string }

// Visibility is a declaration's visibility (Flags.VISIBILITY).
type Visibility int

const (
	Internal Visibility = iota
	Private
	Protected
	Public
	PrivateToThis
	Local
)

// Modality is a declaration's modality (Flags.MODALITY).
type Modality int

const (
	Final Modality = iota
	Open
	Abstract
	Sealed
)

// Flags common to classes and members (Flags.java): hasAnnotations, then
// visibility in 3 bits, then modality in 2 bits.
type Flags int

func (f Flags) Visibility() Visibility { return Visibility(f >> 1 & 7) }
func (f Flags) Modality() Modality     { return Modality(f >> 4 & 3) }

// MemberKind distinguishes declarations from fake overrides and the like.
func (f Flags) MemberKind() int { return int(f >> 6 & 3) }

// Function is a function: top-level, member or extension.
type Function struct {
	Flags      Flags
	Name       string
	TypeParams []*TypeParam
	Recv       *Type // the extension receiver, or nil
	// CompanionRecv is the class of a companion extension, companion fun
	// C.f(), which takes no receiver, or nil.
	CompanionRecv *Type
	Params        []*Param
	Ret           *Type
	Contexts      int // number of context receivers and parameters
	// ContextParams are the context parameters of a function that kc
	// writes, whose types it writes as context receivers' too, as
	// kotlinc does.
	ContextParams []*Param
	JVM           JVMSig
	// InPlace are the callsInPlace effects of the function's contract.
	InPlace []InPlace
	// Implies are the conditional effects of the function's contract
	// that say a parameter isn't null, or is of a type.
	Implies []Implies
	// CondReturns are its cond implies returnsNotNull() effects, and
	// HoldsIn its cond holdsIn lambda ones (see Contract).
	CondReturns []Implies
	HoldsIn     []HoldsIn
	// ResultOf are the parameters (-1: the extension receiver) of the
	// function's returnsResultOf(lambda) effects, whose result is the
	// function's; Returned those of its returnsParameter(p) effects,
	// returned by it. The return value checker reads them.
	ResultOf, Returned []int
	// Annotations are the classes of annotations, without arguments,
	// that the metadata keeps: @JvmStatic on the serialization plugin's
	// write$Self, a static method of a class.
	Annotations []string
	// AnnotationArgs are the annotations, with their arguments, that the
	// metadata keeps after Annotations: a @JvmSerializableLambda's, and
	// the function's annotations, as kotlinc 2.5 writes them
	// (AnnotationsInMetadata).
	AnnotationArgs []*Annotation
	// RecvAnnotations are the annotations of its extension receiver.
	RecvAnnotations []*Annotation
	// PluginData are what compiler plugins keep of the function: see
	// ComposeMetadata.
	PluginData []PluginData
	// Requirements are the function's version requirements.
	Requirements []VersionRequirement
}

// PluginData is what compiler plugin Plugin keeps of a declaration.
type PluginData struct {
	Plugin string
	Data   []byte
}

// ComposeMetadata is what Compose's compiler plugin keeps of an open
// composable function with default values: the language version, 2.5,
// whose callers call its owner's ComposeDefaultImpls class's
// name$default method, rather than the function with masks.
var ComposeMetadata = PluginData{Plugin: "androidx.compose.compiler.plugins.kotlin", Data: []byte{2, 5}}

// Implies is a contract's returns(value) implies (p != null), (p is T)
// or (p) effect: if the function returns Returns, the parameter at Param
// (-1: the extension receiver) isn't null, is an Is if that isn't nil, or
// is true if Holds. Returns is ReturnsTrue, ReturnsFalse, ReturnsNull,
// ReturnsAny, for returns(), or ReturnsNotNull, for returnsNotNull().
type Implies struct {
	Returns, Param int
	Is             *Type
	Holds          bool
	Negated        bool // with Holds: the parameter is false, implies (!p)
	Null           bool // the parameter is null, implies (p == null)
	Not            bool // with Is: the parameter isn't an Is, implies (p !is T)
	// Or, if not empty, makes the effect a disjunction, implies (a ||
	// b): one of its alternatives, each with this Returns, a condition
	// or a conjunction (And), holds; the other fields are unset (Param
	// is -2).
	Or []Implies
	// And, if not empty, makes the effect a conjunction, an
	// alternative of an Or, (a && b) || c: all of its effects, each
	// with this Returns, hold; the other fields are unset (Param is
	// -2). Its parts may be disjunctions in turn.
	And []Implies
}

// HoldsIn is a contract's cond holdsIn lambda effect: in the lambda that
// is the parameter at Lambda, all of Conds hold, of Returns ReturnsAny.
type HoldsIn struct {
	Lambda int
	Conds  []Implies
}

// Contract is what kc reads of a Contract message. CondReturns are its
// cond implies returns(value) effects (Effect.condition_kind
// RETURNS_CONDITION), whose condition, the effect's conclusion, implies
// that the function returns Returns.
type Contract struct {
	InPlace            []InPlace
	Implies            []Implies
	CondReturns        []Implies
	HoldsIn            []HoldsIn
	ResultOf, Returned []int
}

// The values of Implies.Returns.
const (
	ReturnsTrue    = 0
	ReturnsFalse   = 1
	ReturnsNull    = 2
	ReturnsAny     = -1
	ReturnsNotNull = -3
)

// InPlace is a contract's callsInPlace(lambda, kind) effect: the lambda
// is the parameter at Param (-1: the extension receiver), and Kind is
// AtMostOnce, ExactlyOnce, AtLeastOnce or Unknown.
type InPlace struct {
	Param, Kind int
}

// The kinds of invocation of callsInPlace, as metadata numbers them, and
// Unknown, for none.
const (
	AtMostOnce  = 0
	ExactlyOnce = 1
	AtLeastOnce = 2
	Unknown     = -1
)

// Function flags, after MemberKind.
func (f *Function) IsOperator() bool { return f.Flags>>8&1 != 0 }
func (f *Function) IsInfix() bool    { return f.Flags>>9&1 != 0 }
func (f *Function) IsInline() bool   { return f.Flags>>10&1 != 0 }
func (f *Function) IsSuspend() bool  { return f.Flags>>13&1 != 0 }
func (f *Function) IsExpect() bool   { return f.Flags>>14&1 != 0 }

// IsStatic reports whether the function is a companion block's member:
// a static method of its class, without a dispatch receiver.
func (f *Function) IsStatic() bool { return f.Flags&FunStatic != 0 }

// ReturnValue is the function's return value status (Flags.RETURN_VALUE_STATUS_FUNCTION).
func (f *Function) ReturnValue() ReturnValueStatus {
	return ReturnValueStatus(f.Flags >> funReturnValueShift & 3)
}

// Property is a property: top-level, member or extension.
type Property struct {
	Flags       Flags
	GetterFlags Flags
	SetterFlags Flags
	Name        string
	TypeParams  []*TypeParam
	Recv        *Type
	// CompanionRecv is the class of a companion extension property, or
	// nil (see Function.CompanionRecv).
	CompanionRecv *Type
	Type          *Type
	Contexts      int // number of context receivers and parameters
	// ContextParams are the context parameters of a property that kc
	// supports, as Function's.
	ContextParams []*Param
	Getter        *JVMSig // nil if the property has no getter method
	Setter        *JVMSig
	// SetterParam is the setter's parameter, which kotlinc writes, and
	// reads, when the setter isn't a default one.
	SetterParam *Param
	Field       *JVMSig // the backing field, if it is part of the API
	// DelegateMethod is the static method of a property delegated to a
	// property reference, getX$delegate, which makes the reference that
	// kotlin-reflect's getDelegate returns: such a property has no field.
	DelegateMethod *JVMSig
	// Synthetic is the method that holds the property's annotations,
	// getX$annotations, if it has any.
	Synthetic *JVMSig
	// GetterContract and SetterContract are the contracts of its
	// accessors (AllowContractsOnPropertyAccessors), or nil. Their
	// parameter 0 is the setter's value.
	GetterContract, SetterContract *Contract
	// Annotations are the property's annotations, and the others those of
	// its getter, setter, extension receiver, backing field and
	// delegate's field, which metadata keeps as kotlinc 2.5 writes them
	// (AnnotationsInMetadata).
	Annotations, GetterAnnotations, SetterAnnotations      []*Annotation
	RecvAnnotations, FieldAnnotations, DelegateAnnotations []*Annotation
	// Requirements are the property's version requirements.
	Requirements []VersionRequirement
}

// Property flags, after MemberKind.
func (p *Property) IsVar() bool     { return p.Flags>>8&1 != 0 }
func (p *Property) HasGetter() bool { return p.Flags>>9&1 != 0 }
func (p *Property) HasSetter() bool { return p.Flags>>10&1 != 0 }
func (p *Property) IsConst() bool   { return p.Flags>>11&1 != 0 }

// IsStatic reports whether the property is a companion block's member.
func (p *Property) IsStatic() bool { return p.Flags&PropStatic != 0 }

// FunStatic and PropStatic are the flags of a companion block's function
// and property (Flags.IS_STATIC_FUNCTION and IS_STATIC_PROPERTY), after
// their return value status.
const (
	FunStatic  = 1 << 18
	PropStatic = 1 << 19
)

// ReturnValue is the property's return value status (Flags.RETURN_VALUE_STATUS_PROPERTY).
func (p *Property) ReturnValue() ReturnValueStatus {
	return ReturnValueStatus(p.Flags >> propReturnValueShift & 3)
}

// ReturnValue is the constructor's return value status (Flags.RETURN_VALUE_STATUS_CTOR).
func (c *Constructor) ReturnValue() ReturnValueStatus {
	return ReturnValueStatus(c.Flags >> ctorReturnValueShift & 3)
}

// ReturnValueStatus is metadata's ReturnValueStatus: whether a call's
// value must be used, as kotlinc's return value checker judges it
// (-Xreturn-value-checker).
type ReturnValueStatus int

const (
	ReturnValueUnspecified ReturnValueStatus = iota
	ReturnValueMustUse
	ReturnValueIgnorable // EXPLICITLY_IGNORABLE: @IgnorableReturnValue
)

// The positions of the two bits of the return value status in the flags
// of functions (after IS_FUNCTION_WITH_NON_STABLE_PARAMETER_NAMES, bit
// 15), properties (after IS_EXPECT_PROPERTY, bit 16) and constructors
// (after IS_CONSTRUCTOR_WITH_NON_STABLE_PARAMETER_NAMES, bit 5).
const (
	funReturnValueShift  = 16
	propReturnValueShift = 17
	ctorReturnValueShift = 6
)

// FunReturnValue, PropReturnValue and CtorReturnValue return the flags
// of the return value status s of a function, property or constructor.
func FunReturnValue(s ReturnValueStatus) Flags  { return Flags(s&3) << funReturnValueShift }
func PropReturnValue(s ReturnValueStatus) Flags { return Flags(s&3) << propReturnValueShift }
func CtorReturnValue(s ReturnValueStatus) Flags { return Flags(s&3) << ctorReturnValueShift }

// Property flags beyond IsConst.
const (
	PropVar       = 1 << 8
	PropGetter    = 1 << 9
	PropSetter    = 1 << 10
	PropConst     = 1 << 11
	PropLateinit  = 1 << 12
	PropConstant  = 1 << 13 // hasConstant: the field has a ConstantValue
	PropDelegated = 1 << 15
)

// Flags common to all declarations, and the member kinds.
const FlagAnnotations = 1 << 0

const (
	KindDeclaration = iota
	KindFakeOverride
	KindDelegation
	KindSynthesized
)

// MakeFlags returns flags with hasAnnotations, a visibility, a modality
// and a member kind (0 for classes and constructors).
func MakeFlags(annotations bool, v Visibility, m Modality, kind int) Flags {
	f := Flags(v)<<1 | Flags(m)<<4 | Flags(kind)<<6
	if annotations {
		f |= FlagAnnotations
	}
	return f
}

// Function flags, after the member kind.
const (
	FunOperator = 1 << 8
	FunInfix    = 1 << 9
	FunInline   = 1 << 10
	FunTailrec  = 1 << 11
	FunExternal = 1 << 12
	FunSuspend  = 1 << 13
	FunExpect   = 1 << 14
)

// Accessor flags, after the modality.
const (
	AccessorNotDefault = 1 << 6
	AccessorExternal   = 1 << 7
	AccessorInline     = 1 << 8
)

// Constructor flags, after the visibility.
const CtorSecondary = 1 << 4

// Class flags, after the modality: the kind in 3 bits, then these.
const (
	ClassInner       = 1 << 9
	ClassData        = 1 << 10
	ClassExternal    = 1 << 11
	ClassExpect      = 1 << 12
	ClassValue       = 1 << 13
	ClassFun         = 1 << 14
	ClassEnumEntries = 1 << 15
)

// MakeClassFlags returns a class's flags.
func MakeClassFlags(annotations bool, v Visibility, m Modality, kind ClassKind) Flags {
	f := Flags(v)<<1 | Flags(m)<<4 | Flags(kind)<<6
	if annotations {
		f |= FlagAnnotations
	}
	return f
}

// Constructor is a class constructor.
type Constructor struct {
	Flags  Flags
	Params []*Param
	JVM    JVMSig
	// Annotations are the constructor's annotations, which metadata keeps
	// as kotlinc 2.5 writes them (AnnotationsInMetadata).
	Annotations []*Annotation
	// Requirements are the constructor's version requirements.
	Requirements []VersionRequirement
}

// TypeAlias is a typealias declaration.
type TypeAlias struct {
	Flags      Flags
	Name       string
	TypeParams []*TypeParam
	Underlying *Type
	Expanded   *Type
	// Annotations are its annotations, which metadata keeps, as a type
	// alias has nothing on the JVM to annotate.
	Annotations []*Annotation
	// Requirements are the typealias's version requirements.
	Requirements []VersionRequirement
}

// VersionRequirement is a declaration's version requirement, which
// @kotlin.internal.RequireKotlin, or the compiler for a feature that
// needs it, gives it: the Kotlin language, compiler or API version that
// its uses need, and what a use under an older one is.
type VersionRequirement struct {
	Major, Minor, Patch int
	Level               RequirementLevel
	Kind                RequirementKind
	ErrorCode           int
	Message             string // "" if it has none
}

// RequirementLevel is what a use of a declaration whose version
// requirement isn't met is: VersionRequirement.Level.
type RequirementLevel int

const (
	RequireWarning RequirementLevel = iota
	RequireError
	RequireHidden
)

// RequirementKind is the version a VersionRequirement is of:
// VersionRequirement.VersionKind.
type RequirementKind int

const (
	RequireLanguage RequirementKind = iota
	RequireCompiler
	RequireAPI
)

// Annotation is an annotation that metadata keeps with its arguments.
type Annotation struct {
	Class string // class id
	Args  []AnnotationArg
}

// AnnotationArg is a named argument of an Annotation.
type AnnotationArg struct {
	Name  string
	Value AnnotationValue
}

// AnnotationValue is an argument's value: Kind tells which of the other
// fields holds it.
type AnnotationValue struct {
	Kind  ValueKind
	Int   int64   // the integral kinds, ValueChar and ValueBoolean
	Float float64 // ValueFloat and ValueDouble
	Str   string  // ValueString, and the entry's name of a ValueEnum
	Class string  // ValueClass, and the class id of a ValueEnum
	// ArrayDims are a ValueClass's array dimensions: 1 for
	// Array<String>::class, whose Class is kotlin/String.
	ArrayDims int
	// Unsigned is set on a value of an unsigned type: a UInt is a
	// ValueInt of the same bits.
	Unsigned bool
	Ann      *Annotation
	Elems    []AnnotationValue // ValueArray
}

// ValueKind is the type of an AnnotationValue (Annotation.Argument.Value.Type).
type ValueKind int

const (
	ValueByte ValueKind = iota
	ValueChar
	ValueShort
	ValueInt
	ValueLong
	ValueFloat
	ValueDouble
	ValueBoolean
	ValueString
	ValueClass
	ValueEnum
	ValueAnnotation
	ValueArray
)

// ClassKind is the kind of a class (Flags.CLASS_KIND).
type ClassKind int

const (
	KindClass ClassKind = iota
	KindInterface
	KindEnum
	KindEnumEntry
	KindAnnotation
	KindObject
	KindCompanion
)

// Class is a class, interface or object.
type Class struct {
	Flags      Flags
	Name       string // class id, e.g. kotlin/Pair
	Companion  string // simple name of the companion object, or ""
	TypeParams []*TypeParam
	Supers     []*Type
	Nested     []string
	Ctors      []*Constructor
	Funcs      []*Function
	Props      []*Property
	Aliases    []*TypeAlias
	Contexts   int
	// A value class's underlying property and its type.
	UnderlyingProp string
	Underlying     *Type
	// EnumEntries are an enum class's entries, and SealedSubclasses a
	// sealed class's direct subclasses, by class id.
	EnumEntries      []string
	SealedSubclasses []string
	// Annotations are the class's annotations, and EntryAnnotations
	// those of its enum entries, by index of EnumEntries, which metadata
	// keeps as kotlinc 2.5 writes them (AnnotationsInMetadata).
	Annotations      []*Annotation
	EntryAnnotations [][]*Annotation
	// ModuleName is the module the class is in, if it isn't "main".
	ModuleName string
	// Locals are the local delegated properties of the class's
	// functions, <v#N>, which kotlin-reflect reads (classLocalVariable).
	Locals []*Property
	// JVMFlags are an interface's jvm_class_flags: JVMDefaultMode if its
	// members' bodies are default methods, with JVMCompatibilityMode if
	// it also has a DefaultImpls class.
	JVMFlags int
	// SerialProps are the properties, by name, that the serializer of an
	// open or abstract class annotated @Serializable writes, in order:
	// the kotlinx.serialization plugin's extension, which it reads in
	// other modules to call the class's synthetic constructor from its
	// subclasses'.
	SerialProps []string
	// PluginData are what compiler plugins keep of the class.
	PluginData []PluginData
	// Requirements are the class's version requirements.
	Requirements []VersionRequirement
}

// Bits of Class.JVMFlags.
const (
	JVMDefaultMode       = 1 << 0
	JVMCompatibilityMode = 1 << 1
)

func (c *Class) Kind() ClassKind { return ClassKind(c.Flags >> 6 & 7) }
func (c *Class) IsInner() bool   { return c.Flags>>9&1 != 0 }
func (c *Class) IsData() bool    { return c.Flags>>10&1 != 0 }
func (c *Class) IsValue() bool   { return c.Flags>>13&1 != 0 }

// scope is what decoding a message needs besides its bytes: the name
// resolver and the type table that type ids refer to.
type scope struct {
	names names
	types *typeTable
	// reqs are the encoded VersionRequirements of the class's or
	// package's VersionRequirementTable, which its declarations' version
	// requirements index.
	reqs [][]byte
}

// withRequirements returns the scope for a class or package message,
// with its version requirement table.
func (s scope) withRequirements(msg []byte) scope {
	t := find(msg, 32)
	if t == nil {
		return s
	}
	s.reqs = nil
	d := decoder{t}
	for d.more() {
		f, w := d.key()
		if f == 1 && w == wireBytes {
			s.reqs = append(s.reqs, d.bytes())
		} else {
			d.skip(w)
		}
	}
	return s
}

// requirements returns the version requirements of indices ids into
// the table, as kotlinc's VersionRequirement.create: one out of the
// table is left out.
func (s scope) requirements(ids []int) []VersionRequirement {
	var out []VersionRequirement
	for _, id := range ids {
		if id < 0 || id >= len(s.reqs) {
			continue
		}
		r := VersionRequirement{Level: RequireError}
		version, full := -1, -1
		d := decoder{s.reqs[id]}
		for d.more() {
			f, w := d.key()
			switch f {
			case 1:
				version = d.int()
			case 2:
				full = d.int()
			case 3:
				r.Level = RequirementLevel(d.int())
			case 4:
				r.ErrorCode = d.int()
			case 5:
				r.Message = s.names.str(d.int())
			case 6:
				r.Kind = RequirementKind(d.int())
			default:
				d.skip(w)
			}
		}
		switch {
		case full >= 0:
			r.Major, r.Minor, r.Patch = full&255, full>>8&255, full>>16&65535
		case version >= 0:
			r.Major, r.Minor, r.Patch = version&7, version>>3&15, version>>7&127
		default:
			continue
		}
		out = append(out, r)
	}
	return out
}

// typeTable holds the encoded types of a TypeTable message. They are
// decoded each time they are used, so decoding needs no locks.
type typeTable struct {
	raw           [][]byte
	firstNullable int
}

func readTypeTable(msg []byte) *typeTable {
	t := &typeTable{firstNullable: -1}
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch {
		case f == 1 && w == wireBytes:
			t.raw = append(t.raw, d.bytes())
		case f == 2:
			t.firstNullable = d.int()
		default:
			d.skip(w)
		}
	}
	return t
}

// withTable returns the scope for a message that may have its own type
// table in the given field.
func (s scope) withTable(msg []byte, field int) scope {
	if t := find(msg, field); t != nil {
		s.types = readTypeTable(t)
	}
	return s
}

func (s scope) typeID(id int) *Type {
	if s.types == nil || id < 0 || id >= len(s.types.raw) {
		fail("type id %d out of range", id)
	}
	t := s.typ(s.types.raw[id])
	if s.types.firstNullable >= 0 && id >= s.types.firstNullable {
		t.Nullable = true
	}
	return t
}

func (s scope) typ(msg []byte) *Type {
	t := &Type{Param: -1}
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 1:
			t.Flags = d.int()
		case 2:
			t.Args = append(t.Args, s.arg(d.bytes()))
		case 3:
			t.Nullable = d.bool()
		case 5:
			t.Upper = s.typ(d.bytes())
		case 8:
			t.Upper = s.typeID(d.int())
		case 6:
			t.Class = s.names.class(d.int())
		case 7:
			t.Param = d.int()
		case 9:
			t.ParamName = s.names.str(d.int())
		case 10:
			t.Outer = s.typ(d.bytes())
		case 11:
			t.Outer = s.typeID(d.int())
		case 12:
			t.Alias = s.names.class(d.int())
		case 13:
			t.Abbrev = s.typ(d.bytes())
		case 14:
			t.Abbrev = s.typeID(d.int())
		case 101: // JvmProtoBuf.isRaw
			t.Raw = d.bool()
		case 100: // JvmProtoBuf.typeAnnotation
			a := d.bytes()
			switch s.annotationClass(a) {
			case "kotlin/ExtensionFunctionType":
				t.ExtFunc = true
			case "androidx/compose/runtime/Composable":
				t.Composable = true
			case "kotlin/ContextFunctionTypeParams":
				t.Contexts = intArg(a)
			case "kotlin/internal/NoInfer":
				t.NoInfer = true
			default:
				t.Annotations = append(t.Annotations, s.annotation(a))
			}
		default: // other extensions
			d.skip(w)
		}
	}
	return t
}

// intArg returns the value of the one argument of an Annotation message,
// an integer: count of @ContextFunctionTypeParams(count).
func intArg(msg []byte) int {
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		if f != 2 || w != wireBytes {
			d.skip(w)
			continue
		}
		arg := decoder{d.bytes()}
		for arg.more() {
			f, w := arg.key()
			if f != 2 || w != wireBytes {
				arg.skip(w)
				continue
			}
			v := decoder{arg.bytes()}
			for v.more() {
				f, w := v.key()
				if f == 2 && w == wireVarint {
					n := v.varint()
					return int(n>>1) ^ -int(n&1) // zigzag
				}
				v.skip(w)
			}
		}
	}
	return 0
}

// annotationClass returns the class of an Annotation message.
func (s scope) annotationClass(msg []byte) string {
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		if f == 1 && w == wireVarint {
			return s.names.class(d.int())
		}
		d.skip(w)
	}
	return ""
}

// annotation decodes an Annotation message.
func (s scope) annotation(msg []byte) *Annotation {
	a := &Annotation{}
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch {
		case f == 1 && w == wireVarint:
			a.Class = s.names.class(d.int())
		case f == 2 && w == wireBytes:
			var arg AnnotationArg
			x := decoder{d.bytes()}
			for x.more() {
				f, w := x.key()
				switch {
				case f == 1 && w == wireVarint:
					arg.Name = s.names.str(x.int())
				case f == 2 && w == wireBytes:
					arg.Value = s.annotationValue(x.bytes())
				default:
					x.skip(w)
				}
			}
			a.Args = append(a.Args, arg)
		default:
			d.skip(w)
		}
	}
	return a
}

// annotationValue decodes an Annotation.Argument.Value message.
func (s scope) annotationValue(msg []byte) AnnotationValue {
	var v AnnotationValue
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch {
		case f == 1 && w == wireVarint:
			v.Kind = ValueKind(d.int())
		case f == 2 && w == wireVarint:
			n := d.varint()
			v.Int = int64(n>>1) ^ -int64(n&1) // zigzag
		case f == 3 && w == wire32:
			if len(d.b) < 4 {
				fail("truncated field")
			}
			v.Float = float64(math.Float32frombits(binary.LittleEndian.Uint32(d.b)))
			d.fixed(4)
		case f == 4 && w == wire64:
			if len(d.b) < 8 {
				fail("truncated field")
			}
			v.Float = math.Float64frombits(binary.LittleEndian.Uint64(d.b))
			d.fixed(8)
		case f == 5 && w == wireVarint:
			v.Str = s.names.str(d.int())
		case f == 6 && w == wireVarint:
			v.Class = s.names.class(d.int())
		case f == 7 && w == wireVarint:
			v.Str = s.names.str(d.int())
		case f == 8 && w == wireBytes:
			v.Ann = s.annotation(d.bytes())
		case f == 9 && w == wireBytes:
			v.Elems = append(v.Elems, s.annotationValue(d.bytes()))
		case f == 10 && w == wireVarint:
			v.Unsigned = d.int()&1 != 0
		case f == 11 && w == wireVarint:
			v.ArrayDims = d.int()
		default:
			d.skip(w)
		}
	}
	return v
}

func (s scope) arg(msg []byte) Arg {
	a := Arg{Proj: Inv}
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 1:
			a.Proj = Projection(d.int())
		case 2:
			a.Type = s.typ(d.bytes())
		case 3:
			a.Type = s.typeID(d.int())
		default:
			d.skip(w)
		}
	}
	return a
}

func (s scope) typeParam(msg []byte) *TypeParam {
	p := &TypeParam{Variance: Inv}
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 1:
			p.ID = d.int()
		case 2:
			p.Name = s.names.str(d.int())
		case 3:
			p.Reified = d.bool()
		case 4:
			p.Variance = Projection(d.int())
		case 5:
			p.Bounds = append(p.Bounds, s.typ(d.bytes()))
		case 6:
			for _, id := range d.ints(w, nil) {
				p.Bounds = append(p.Bounds, s.typeID(id))
			}
		case 100:
			if a := d.bytes(); s.annotationClass(a) == "kotlin/internal/OnlyInputTypes" {
				p.OnlyInput = true
			} else {
				p.Annotations = append(p.Annotations, s.annotation(a))
			}
		default:
			d.skip(w)
		}
	}
	return p
}

func (s scope) param(msg []byte) *Param {
	p := &Param{}
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 1:
			p.Flags = d.int()
		case 2:
			p.Name = s.names.str(d.int())
		case 3:
			p.Type = s.typ(d.bytes())
		case 5:
			p.Type = s.typeID(d.int())
		case 4:
			p.Vararg = s.typ(d.bytes())
		case 6:
			p.Vararg = s.typeID(d.int())
		case 9:
			p.EqualityBound = s.typ(d.bytes())
		case 10:
			p.EqualityBound = s.typeID(d.int())
		case 7:
			p.Annotations = append(p.Annotations, s.annotation(d.bytes()))
		default:
			d.skip(w)
		}
	}
	return p
}

// methodSig reads a JvmMethodSignature or JvmFieldSignature; either field
// may be absent.
func (s scope) methodSig(msg []byte) (name, desc string) {
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 1:
			name = s.names.str(d.int())
		case 2:
			desc = s.names.str(d.int())
		default:
			d.skip(w)
		}
	}
	return name, desc
}

// bindNames sets Param for types that refer to a type parameter by name.
// Metadata refers by name to the type parameters of the declaration being
// described, and by id to those of enclosing declarations.
func bindNames(params []*TypeParam, ts ...*Type) {
	if len(params) == 0 {
		return
	}
	var bind func(t *Type)
	bind = func(t *Type) {
		if t == nil {
			return
		}
		if t.ParamName != "" && t.Class == "" {
			for _, p := range params {
				if p.Name == t.ParamName {
					t.Param = p.ID
				}
			}
		}
		for _, a := range t.Args {
			bind(a.Type)
		}
		bind(t.Upper)
		bind(t.Abbrev)
		bind(t.Outer)
	}
	for _, t := range ts {
		bind(t)
	}
	for _, p := range params {
		for _, b := range p.Bounds {
			bind(b)
		}
	}
}

func paramTypes(ps []*Param) []*Type {
	var ts []*Type
	for _, p := range ps {
		ts = append(ts, p.Type, p.Vararg)
	}
	return ts
}

// contract reads the effects of a Contract message. The callsInPlace
// ones are Effects of type CALLS (1) whose argument is a parameter
// reference, 0 for the receiver and i+1 for parameter i. The implies ones
// are of type RETURNS_CONSTANT (0), whose argument, if any, is the
// constant TRUE (0) or FALSE (1), and whose conclusion is a negated
// (flag 1) null check (flag 2) or an instance check of a parameter
// reference. The returnsResultOf and returnsParameter ones, of types
// RETURNS_RESULT_OF (3) and RETURNS_PARAMETER (4), are parameter
// references.
func (s scope) contract(msg []byte) (out []InPlace, implies []Implies, resultOf, returned []int) {
	c := s.contractOf(msg)
	return c.InPlace, c.Implies, c.ResultOf, c.Returned
}

// contractOf reads a Contract message, as contract does, and its
// conditional effects of Effect.condition_kind (5) RETURNS_CONDITION (1),
// cond implies returns(value), and HOLDSIN_CONDITION (2), cond holdsIn
// lambda, whose condition is the effect's conclusion and whose lambda,
// for holdsIn, its argument.
func (s scope) contractOf(msg []byte) Contract {
	var c Contract
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		if f != 1 {
			d.skip(w)
			continue
		}
		e := decoder{d.bytes()}
		typ, kind, param, returns, args, condKind := 0, Unknown, -2, ReturnsAny, 0, 0
		var conclusion expression
		hasConclusion := false
		for e.more() {
			f, w := e.key()
			switch f {
			case 1:
				typ = e.int()
			case 4:
				kind = e.int()
			case 2:
				x := s.expression(e.bytes())
				param = x.param
				if x.constant == ReturnsTrue || x.constant == ReturnsFalse || x.constant == ReturnsNull {
					returns = x.constant
				} else {
					returns = -2
				}
				args++
			case 3:
				conclusion, hasConclusion = s.expression(e.bytes()), true
			case 5:
				condKind = e.int()
			default:
				e.skip(w)
			}
		}
		if typ == 2 && args == 0 {
			// RETURNS_NOT_NULL: returnsNotNull() implies its conclusion.
			typ, returns = 0, ReturnsNotNull
		}
		// conds are the parts of the conclusion, a conjunction, if kc
		// reads them all.
		conds := func(returns int) []Implies {
			var ims []Implies
			parts := append([]expression{conclusion}, conclusion.ands...)
			if conclusion.empty() && len(conclusion.ors) == 0 && len(conclusion.ands) > 0 {
				parts = parts[1:] // (a || b) && c: only and_arguments
			}
			for i, x := range parts {
				// The conclusion's own and_arguments are parts; an
				// and_argument's, a && (b && c), are parts too.
				read := conjunctionBy
				if i == 0 && len(parts) > len(conclusion.ands) {
					read = impliedBy // the conclusion's own condition
				}
				im, ok := read(returns, x)
				if !ok {
					return nil
				}
				if len(im.And) > 0 {
					ims = append(ims, im.And...)
				} else {
					ims = append(ims, im)
				}
			}
			return ims
		}
		switch {
		case condKind == 1:
			// cond implies returns(value): a single condition.
			if typ == 0 && args <= 1 && returns != -2 && hasConclusion && len(conclusion.ands) == 0 {
				if ims := conds(returns); len(ims) == 1 && !ims[0].Holds && len(ims[0].Or) == 0 {
					c.CondReturns = append(c.CondReturns, ims[0])
				}
			}
		case condKind == 2:
			if args == 1 && param >= 0 && hasConclusion {
				if ims := conds(ReturnsAny); ims != nil && !slices.ContainsFunc(ims, func(im Implies) bool { return len(im.Or) > 0 }) {
					c.HoldsIn = append(c.HoldsIn, HoldsIn{Lambda: param, Conds: ims})
				}
			}
		case condKind != 0:
		case typ == 1 && param >= -1:
			c.InPlace = append(c.InPlace, InPlace{Param: param, Kind: kind})
		case typ == 3 && param >= -1 && !hasConclusion:
			c.ResultOf = append(c.ResultOf, param)
		case typ == 4 && param >= -1 && !hasConclusion:
			c.Returned = append(c.Returned, param)
		case typ == 0 && args <= 1 && returns != -2 && hasConclusion:
			// A conjunction holds part by part; all of them must be
			// conditions kc reads, and none an or.
			c.Implies = append(c.Implies, conds(returns)...)
		}
	}
	return c
}

// impliedBy returns the effect of a contract's conclusion x, one part of
// a conjunction, if function returns returns: p != null, p is T or p, or
// a disjunction, whose alternatives may be conjunctions in turn. x's
// own and_arguments aren't read: the caller reads them as parts.
func impliedBy(returns int, x expression) (Implies, bool) {
	if len(x.ors) > 0 {
		// A disjunction of its own condition, if it has one, and its
		// or_arguments, each of which must be a condition kc reads or a
		// conjunction of them: kotlinc writes (a && b) || c as the
		// or_arguments {a, and_argument b} and c. One that has
		// and_arguments too is nothing to kotlinc's deserializer.
		if len(x.ands) > 0 {
			return Implies{}, false
		}
		alts := x.ors
		if !x.empty() {
			base := x
			base.ors = nil
			alts = append([]expression{base}, alts...)
		}
		im := Implies{Returns: returns, Param: -2}
		for _, a := range alts {
			one, ok := conjunctionBy(returns, a)
			if !ok {
				return Implies{}, false
			}
			if len(one.Or) > 0 {
				im.Or = append(im.Or, one.Or...)
			} else {
				im.Or = append(im.Or, one)
			}
		}
		return im, true
	}
	switch {
	case x.param >= -1 && (x.flags == 3 && x.is == nil || x.flags == 0 && x.is != nil):
		return Implies{Returns: returns, Param: x.param, Is: x.is}, true
	case x.param >= -1 && x.flags == 1 && x.is != nil:
		// p !is T.
		return Implies{Returns: returns, Param: x.param, Is: x.is, Not: true}, true
	case x.param >= -1 && x.flags == 2 && x.is == nil:
		// A null check: p == null.
		return Implies{Returns: returns, Param: x.param, Null: true}, true
	case x.param >= -1 && x.flags == 0 && x.is == nil && x.constant < 0:
		// p, or this: the Boolean receiver of this@f holdsIn block.
		return Implies{Returns: returns, Param: x.param, Holds: true}, true
	case x.param >= -1 && x.flags == 1 && x.is == nil && x.constant < 0:
		return Implies{Returns: returns, Param: x.param, Holds: true, Negated: true}, true
	}
	return Implies{}, false
}

// conjunctionBy returns the effect of x, an alternative of a
// disjunction: if it has and_arguments, the conjunction of its own
// condition, if it has one, and them, each a condition kc reads or a
// disjunction (see impliedBy); else x's own effect.
func conjunctionBy(returns int, x expression) (Implies, bool) {
	if len(x.ands) == 0 {
		return impliedBy(returns, x)
	}
	if len(x.ors) > 0 {
		return Implies{}, false // mixed: see impliedBy
	}
	parts := x.ands
	if !x.empty() {
		base := x
		base.ands = nil
		parts = append([]expression{base}, parts...)
	}
	im := Implies{Returns: returns, Param: -2}
	for _, p := range parts {
		one, ok := conjunctionBy(returns, p)
		if !ok {
			return Implies{}, false
		}
		if len(one.And) > 0 {
			im.And = append(im.And, one.And...)
		} else {
			im.And = append(im.And, one)
		}
	}
	return im, true
}

// expression is the part of a contract's Expression message that kc
// reads: its flags, the parameter it refers to (-1: the receiver, -2:
// none), its constant (-1: none) and the type of its instance check.
type expression struct {
	flags, param, constant int
	is                     *Type
	// ands are the and_arguments, which hold with it: kotlinc's
	// (x is Int && y is String); ors the or_arguments, of which it or
	// one holds: (x is Int || x is Long).
	ands, ors []expression
}

// empty reports whether x has no condition of its own, only and_ or
// or_arguments.
func (x expression) empty() bool {
	return x.flags == 0 && x.param == -2 && x.constant < 0 && x.is == nil
}

func (s scope) expression(msg []byte) expression {
	x := expression{param: -2, constant: -1}
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 1:
			x.flags = d.int()
		case 2:
			x.param = d.int() - 1
		case 3:
			x.constant = d.int()
		case 4:
			x.is = s.typ(d.bytes())
		case 5:
			x.is = s.typeID(d.int())
		case 6:
			x.ands = append(x.ands, s.expression(d.bytes()))
		case 7:
			x.ors = append(x.ors, s.expression(d.bytes()))
		default:
			d.skip(w)
		}
	}
	return x
}

// oldFlags converts the flags of metadata older than Kotlin 1.1.
func oldFlags(f int) Flags { return Flags(f&0x3f + (f>>8)<<6) }

func (s scope) function(msg []byte) *Function {
	s = s.withTable(msg, 30)
	fn := &Function{Flags: 6}
	var sig []byte
	var reqs []int
	hasFlags := false
	recvs := 0 // context receivers' types, which kotlinc writes for context parameters too
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 9:
			fn.Flags, hasFlags = Flags(d.int()), true
		case 1:
			if o := d.int(); !hasFlags {
				fn.Flags = oldFlags(o)
			}
		case 2:
			fn.Name = s.names.str(d.int())
		case 3:
			fn.Ret = s.typ(d.bytes())
		case 7:
			fn.Ret = s.typeID(d.int())
		case 4:
			fn.TypeParams = append(fn.TypeParams, s.typeParam(d.bytes()))
		case 5:
			fn.Recv = s.typ(d.bytes())
		case 8:
			fn.Recv = s.typeID(d.int())
		case 10:
			d.skip(w)
			recvs++
		case 11:
			recvs += len(d.ints(w, nil))
		case 13:
			fn.ContextParams = append(fn.ContextParams, s.param(d.bytes()))
		case 12:
			fn.AnnotationArgs = append(fn.AnnotationArgs, s.annotation(d.bytes()))
		case 34:
			fn.RecvAnnotations = append(fn.RecvAnnotations, s.annotation(d.bytes()))
		case 14:
			fn.CompanionRecv = s.typ(d.bytes())
		case 15:
			fn.CompanionRecv = s.typeID(d.int())
		case 6:
			fn.Params = append(fn.Params, s.param(d.bytes()))
		case 32:
			c := s.contractOf(d.bytes())
			fn.InPlace, fn.Implies, fn.ResultOf, fn.Returned = c.InPlace, c.Implies, c.ResultOf, c.Returned
			fn.CondReturns, fn.HoldsIn = c.CondReturns, c.HoldsIn
		case 31:
			reqs = d.ints(w, reqs)
		case 100:
			sig = d.bytes()
		default:
			d.skip(w)
		}
	}
	fn.Requirements = s.requirements(reqs)
	if fn.Ret == nil {
		fail("function %s has no return type", fn.Name)
	}
	fn.Contexts = max(recvs, len(fn.ContextParams))
	bindNames(fn.TypeParams, append(paramTypes(append(fn.ContextParams[:len(fn.ContextParams):len(fn.ContextParams)], fn.Params...)), fn.Recv, fn.Ret)...)
	var bindEffect func(im Implies)
	bindEffect = func(im Implies) {
		bindNames(fn.TypeParams, im.Is) // returns() implies (value is T)
		for _, alt := range append(im.Or[:len(im.Or):len(im.Or)], im.And...) {
			bindEffect(alt)
		}
	}
	for _, im := range fn.Implies {
		bindEffect(im)
	}
	// JvmProtoBufUtil.getJvmMethodSignature: absent parts are the defaults.
	fn.JVM.Name = fn.Name
	if sig != nil {
		name, desc := s.methodSig(sig)
		if name != "" {
			fn.JVM.Name = name
		}
		fn.JVM.Desc = desc
	}
	if fn.JVM.Desc == "" {
		types := make([]*Type, 0, len(fn.Params)+1)
		if fn.Recv != nil {
			types = append(types, fn.Recv)
		}
		for _, p := range fn.Params {
			types = append(types, p.Type)
		}
		fn.JVM.Desc = defaultDesc(types, fn.Ret)
	}
	return fn
}

func (s scope) property(msg []byte) *Property {
	p := &Property{Flags: 518}
	var sig []byte
	var reqs []int
	recvs := 0
	hasFlags, hasGetter, hasSetter := false, false, false
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 11:
			p.Flags, hasFlags = Flags(d.int()), true
		case 1:
			if o := d.int(); !hasFlags {
				p.Flags = oldFlags(o)
			}
		case 2:
			p.Name = s.names.str(d.int())
		case 3:
			p.Type = s.typ(d.bytes())
		case 9:
			p.Type = s.typeID(d.int())
		case 4:
			p.TypeParams = append(p.TypeParams, s.typeParam(d.bytes()))
		case 5:
			p.Recv = s.typ(d.bytes())
		case 10:
			p.Recv = s.typeID(d.int())
		case 6:
			p.SetterParam = s.param(d.bytes())
		case 12:
			d.skip(w)
			recvs++
		case 13:
			recvs += len(d.ints(w, nil))
		case 17:
			p.ContextParams = append(p.ContextParams, s.param(d.bytes()))
		case 18:
			p.CompanionRecv = s.typ(d.bytes())
		case 19:
			p.CompanionRecv = s.typeID(d.int())
		case 7:
			p.GetterFlags, hasGetter = Flags(d.int()), true
		case 8:
			p.SetterFlags, hasSetter = Flags(d.int()), true
		case 14:
			p.Annotations = append(p.Annotations, s.annotation(d.bytes()))
		case 15:
			p.GetterAnnotations = append(p.GetterAnnotations, s.annotation(d.bytes()))
		case 16:
			p.SetterAnnotations = append(p.SetterAnnotations, s.annotation(d.bytes()))
		case 33:
			p.RecvAnnotations = append(p.RecvAnnotations, s.annotation(d.bytes()))
		case 34:
			p.FieldAnnotations = append(p.FieldAnnotations, s.annotation(d.bytes()))
		case 35:
			p.DelegateAnnotations = append(p.DelegateAnnotations, s.annotation(d.bytes()))
		case 40:
			c := s.contractOf(d.bytes())
			p.GetterContract = &c
		case 41:
			c := s.contractOf(d.bytes())
			p.SetterContract = &c
		case 31:
			reqs = d.ints(w, reqs)
		case 100:
			sig = d.bytes()
		default:
			d.skip(w)
		}
	}
	if p.Type == nil {
		fail("property %s has no type", p.Name)
	}
	p.Contexts = max(recvs, len(p.ContextParams))
	p.Requirements = s.requirements(reqs)
	bindNames(p.TypeParams, append(paramTypes(p.ContextParams), p.Recv, p.Type)...)
	// Absent accessor flags share the property's annotations, visibility
	// and modality.
	if !hasGetter {
		p.GetterFlags = p.Flags & 0x3f
	}
	if !hasSetter {
		p.SetterFlags = p.Flags & 0x3f
	}
	if sig != nil {
		sd := decoder{sig}
		for sd.more() {
			f, w := sd.key()
			switch f {
			case 1:
				name, desc := s.methodSig(sd.bytes())
				if name == "" {
					name = p.Name
				}
				if desc == "" {
					desc = mapTypeDefault(p.Type)
				}
				p.Field = &JVMSig{name, desc}
			case 3:
				name, desc := s.methodSig(sd.bytes())
				p.Getter = &JVMSig{name, desc}
			case 4:
				name, desc := s.methodSig(sd.bytes())
				p.Setter = &JVMSig{name, desc}
			case 2:
				name, desc := s.methodSig(sd.bytes())
				p.Synthetic = &JVMSig{name, desc}
			case 5:
				name, desc := s.methodSig(sd.bytes())
				p.DelegateMethod = &JVMSig{name, desc}
			default:
				sd.skip(w)
			}
		}
	}
	return p
}

func (s scope) constructor(msg []byte) *Constructor {
	c := &Constructor{Flags: 6}
	var sig []byte
	var reqs []int
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 1:
			c.Flags = Flags(d.int())
		case 2:
			c.Params = append(c.Params, s.param(d.bytes()))
		case 3:
			c.Annotations = append(c.Annotations, s.annotation(d.bytes()))
		case 31:
			reqs = d.ints(w, reqs)
		case 100:
			sig = d.bytes()
		default:
			d.skip(w)
		}
	}
	c.Requirements = s.requirements(reqs)
	c.JVM.Name = "<init>"
	if sig != nil {
		name, desc := s.methodSig(sig)
		if name != "" {
			c.JVM.Name = name
		}
		c.JVM.Desc = desc
	}
	if c.JVM.Desc == "" {
		types := make([]*Type, len(c.Params))
		for i, p := range c.Params {
			types[i] = p.Type
		}
		c.JVM.Desc = defaultDesc(types, &Type{Class: "kotlin/Unit"})
	}
	return c
}

func (s scope) typeAlias(msg []byte) *TypeAlias {
	a := &TypeAlias{Flags: 6}
	var reqs []int
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 1:
			a.Flags = Flags(d.int())
		case 2:
			a.Name = s.names.str(d.int())
		case 3:
			a.TypeParams = append(a.TypeParams, s.typeParam(d.bytes()))
		case 4:
			a.Underlying = s.typ(d.bytes())
		case 5:
			a.Underlying = s.typeID(d.int())
		case 6:
			a.Expanded = s.typ(d.bytes())
		case 7:
			a.Expanded = s.typeID(d.int())
		case 8:
			a.Annotations = append(a.Annotations, s.annotation(d.bytes()))
		case 31:
			reqs = d.ints(w, reqs)
		default:
			d.skip(w)
		}
	}
	a.Requirements = s.requirements(reqs)
	bindNames(a.TypeParams, a.Underlying, a.Expanded)
	return a
}

func (s scope) class(msg []byte) *Class {
	s = s.withTable(msg, 30).withRequirements(msg)
	c := &Class{Flags: 6}
	var reqs []int
	d := decoder{msg}
	for d.more() {
		f, w := d.key()
		switch f {
		case 1:
			c.Flags = Flags(d.int())
		case 3:
			c.Name = s.names.class(d.int())
		case 4:
			c.Companion = s.names.str(d.int())
		case 5:
			c.TypeParams = append(c.TypeParams, s.typeParam(d.bytes()))
		case 6:
			c.Supers = append(c.Supers, s.typ(d.bytes()))
		case 2:
			for _, id := range d.ints(w, nil) {
				c.Supers = append(c.Supers, s.typeID(id))
			}
		case 7:
			for _, n := range d.ints(w, nil) {
				c.Nested = append(c.Nested, s.names.str(n))
			}
		case 20:
			d.skip(w)
			c.Contexts++
		case 21:
			c.Contexts += len(d.ints(w, nil))
		case 8:
			c.Ctors = append(c.Ctors, s.constructor(d.bytes()))
		case 9:
			c.Funcs = append(c.Funcs, s.function(d.bytes()))
		case 10:
			c.Props = append(c.Props, s.property(d.bytes()))
		case 11:
			c.Aliases = append(c.Aliases, s.typeAlias(d.bytes()))
		case 13: // EnumEntry: its name in field 1, its annotations in 2
			ed := decoder{d.bytes()}
			var as []*Annotation
			for ed.more() {
				switch f, w := ed.key(); {
				case f == 1 && w == wireVarint:
					c.EnumEntries = append(c.EnumEntries, s.names.str(ed.int()))
				case f == 2 && w == wireBytes:
					as = append(as, s.annotation(ed.bytes()))
				default:
					ed.skip(w)
				}
			}
			if as != nil {
				for len(c.EntryAnnotations) < len(c.EnumEntries) {
					c.EntryAnnotations = append(c.EntryAnnotations, nil)
				}
				c.EntryAnnotations[len(c.EnumEntries)-1] = as
			}
		case 25:
			c.Annotations = append(c.Annotations, s.annotation(d.bytes()))
		case 16:
			for _, n := range d.ints(w, nil) {
				c.SealedSubclasses = append(c.SealedSubclasses, s.names.class(n))
			}
		case 101:
			c.ModuleName = s.names.str(d.int())
		case 104:
			c.JVMFlags = d.int()
		case 17:
			c.UnderlyingProp = s.names.str(d.int())
		case 18:
			c.Underlying = s.typ(d.bytes())
		case 19:
			c.Underlying = s.typeID(d.int())
		case 18000: // SerializationPluginMetadataExtensions.propertiesNamesInProgramOrder
			for _, n := range d.ints(w, nil) {
				c.SerialProps = append(c.SerialProps, s.names.str(n))
			}
		case 31:
			reqs = d.ints(w, reqs)
		default:
			d.skip(w)
		}
	}
	c.Requirements = s.requirements(reqs)
	if c.Underlying != nil {
		bindNames(c.TypeParams, c.Underlying)
	}
	bindNames(c.TypeParams, c.Supers...)
	for _, k := range c.Ctors {
		bindNames(c.TypeParams, paramTypes(k.Params)...)
	}
	return c
}

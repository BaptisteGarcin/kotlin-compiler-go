package syntax

import (
	"regexp"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// File is a parsed source file.
type File struct {
	Path string
	// Src is the source, which the driver sets for the power-assert plugin,
	// as ByteCols, which says that the positions' columns count bytes, as
	// the psi frontend's do, not runes.
	Src      string
	ByteCols bool
	// Lines is the number of the file's lines, as kotlinc counts them in
	// an SMAP: one more than its newlines.
	Lines    int
	Package  string // dotted package name; "" for the default package
	PackageP Pos    // the position of the package directive's name
	JvmName  string // the facade's simple name from @file:JvmName, if any
	// Annotations are the file's annotations, @file:X, for its facade.
	Annotations []Annotation
	// AmbiguousLT is set when the file has a comparison x < (... > ...),
	// which kotlinc's parser takes for type arguments if its recovering
	// type parser ends at the >, as x < (if (y > 1) 1 else 2), making a
	// syntax error of it: the driver asks psi, which has its grammar.
	AmbiguousLT bool
	// BadAnnotationArg is set when an argument of one of the file's
	// annotations doesn't parse, as @Suppress(1 +), or is missing, as
	// @A(x = ): the driver asks psi, which reports the error with kotlinc's
	// grammar, also for an annotation whose arguments the checker doesn't
	// read, such as @Suppress.
	BadAnnotationArg bool
	// Dangling are the annotations of modifier lists at the top level that
	// no declaration follows, which kotlinc resolves and checks, as the
	// checker does, but annotate nothing. The file then has a syntax
	// error.
	Dangling []Annotation
	// DanglingContexts are the context parameters of those modifier
	// lists, context(a: A), whose types and annotations kotlinc
	// resolves too.
	DanglingContexts []*Param
	Facade           string // JVM internal name of the class holding top-level declarations
	// Part is set on a file annotated @file:JvmMultifileClass: the class
	// that holds its top-level declarations, Facade__FileKt, whose
	// non-private ones Facade, the multi-file class, calls. Others call
	// them through Facade, and the private ones in the file directly.
	Part string
	// Common is set by the checker on a file of a common
	// (multiplatform) fragment.
	Common  bool
	Imports []*Import
	Decls   []Decl
	// HeldParams are set by the checker: the type parameters declared in
	// the file that are bounded by a primitive type or a value class (see
	// types.HeldAs).
	HeldParams []*types.TypeParamSym
	// Expects are the file's expect declarations. kc compiles for the
	// JVM only, where the actual declarations are the ones that count, so
	// these are only checked against them.
	Expects []Decl
	// Errors are the syntax errors parsing went on after, as kotlinc
	// does: context parameters where Kotlin doesn't allow them, which the
	// checker reports.
	Errors []*Error
	// RedundantPrefixes are, in a file with syntax errors, the string
	// literals with a redundant interpolation prefix, among them those of
	// the statements and declarations left out of the file, which
	// kotlinc reports all the same (REDUNDANT_INTERPOLATION_PREFIX).
	RedundantPrefixes []Pos
	// Lost is what recovery from syntax errors left out of the file that
	// kotlinc's tree keeps (lower.FileRecovering); nil if nothing.
	Lost *Lost
	// SuppressInvisible is set on a file with an annotation, on any
	// declaration or expression, that suppresses INVISIBLE_MEMBER or
	// INVISIBLE_REFERENCE: its code may call the class path's internal
	// top-level functions, as ktor's calls kotlinx.coroutines's
	// recoverStackTrace.
	SuppressInvisible bool
	// NoIntroducedAt is set on a file that Parse found no @IntroducedAt
	// annotation in, which the checks of version overloads then skip.
	NoIntroducedAt bool
	// NoLocals is set on a file that Parse found no local function, local
	// class or object expression in, which the walks that look for them
	// then skip. The checker clears it when it puts objects in the tree.
	NoLocals bool
	// SuppressShadowed is set on a file with an annotation that
	// suppresses RECEIVER_SHADOWED_BY_CONTEXT_PARAMETER, an error kotlinc
	// lets code suppress: the checker doesn't report it in the file.
	SuppressShadowed bool
	// SuppressDSL is set on a file with an annotation that suppresses
	// DSL_SCOPE_VIOLATION, which the checker then doesn't report.
	SuppressDSL bool
	// Annotated are the annotations of statements and expressions, by
	// node: of local variables and destructuring declarations, loops,
	// assignments, and expressions, @A x, which the checker checks but
	// class files don't keep.
	Annotated map[any][]Annotation
	// PropTypeArgs are the names and member accesses written with type
	// arguments but without a call, x<Int>, by the position of their
	// type arguments: as kotlinc, they are read as the name is, and the
	// type arguments reported (EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS,
	// or a warning where kotlinc warns of them). Only a file lowered from
	// psi's tree has them, as kc's parser rejects them.
	PropTypeArgs map[Expr]Pos
	// PropTypeArgLists are the type arguments of PropTypeArgs, by the
	// name, which kotlinc resolves too.
	PropTypeArgLists map[Expr][]*TypeArg
	// QualifierTypeArgs are the names written with type arguments but
	// without a call before a dot, C<Int>.Companion (only in a file
	// lowered from psi's tree, as PropTypeArgs), by the position of
	// their type arguments: as
	// kotlinc, the name is a class qualifier that has them, through which
	// a member is unresolved and a nested class is reported.
	QualifierTypeArgs map[Expr]Pos
	// LocalTypeAliases are the expressions of no type that stand for
	// local typealiases where an expression is expected, val b =
	// typealias B = A (only in a file lowered from psi's tree), whose
	// annotations, in Annotated, are a typealias's. The checker reports
	// them without LocalTypeAliases.
	LocalTypeAliases map[Expr]bool
	// MissingOperands are, in a file with syntax errors, the operands
	// of binary operators that are missing, a + or / b, each an
	// expression of no type (see Invalid): as kotlinc, an operator whose
	// left operand is missing is unresolved.
	MissingOperands map[Expr]bool
	// IllegalSelectors are, in a file with syntax errors, the
	// expressions written after a dot that can't be selectors, b of
	// a.(b), which stand for the access: as kotlinc, a.(b) = v doesn't
	// assign a variable.
	IllegalSelectors map[Expr]bool
	// Arities is set by the checker: bit n is set if the file uses
	// function types with n parameters.
	Arities uint32
	// CompanionStatics is set by the checker on a file that declares
	// companion blocks or companion extensions.
	CompanionStatics bool
	// Anon are the classes of the file's object expressions, which the
	// checker adds.
	Anon []*ClassDecl
	// Named are the names the checker gives the file's anonymous
	// classes: those of object expressions, suspend lambdas and
	// continuations, which code generation's names for other lambdas'
	// classes skip.
	Named map[string]bool
	// KProps are the KProperty objects of the delegated properties, top
	// level and local, whose delegates use them, in the facade's
	// $$delegatedProperties array.
	KProps []*PropRef
}

// Lost is what recovery from syntax errors left out of a file: the
// statements and declarations with a syntax error, or that lowering
// can't lower (lower.FileRecovering).
type Lost struct {
	// Decls is set if what was left out can change what the rest of the
	// module sees: a declaration, an import, the package directive, a
	// file annotation, or a statement in a body whose callers see into
	// it, such as an inline function's, a contract's, or an initializer
	// or expression body with an inferred type.
	Decls bool
	// Bodies are the top-level and member declarations whose bodies lost
	// only statements, which nothing outside them sees: the outermost
	// declaration around each, or the class of an init block, which
	// shares its property initializers' control flow.
	Bodies []Span
	// Dropped are the statements and declarations left out.
	Dropped []Span
}

// Span is the source between two positions, To exclusive.
type Span struct{ From, To Pos }

// Contains reports whether p is in s.
func (s Span) Contains(p Pos) bool {
	return !p.Before(s.From) && p.Before(s.To)
}

// Before reports whether p is before q.
func (p Pos) Before(q Pos) bool {
	return p.Line < q.Line || p.Line == q.Line && p.Col < q.Col
}

// Class returns the class that holds the file's top-level declarations:
// its facade, or its part of a multi-file class.
func (f *File) Class() string {
	if f.Part != "" {
		return f.Part
	}
	return f.Facade
}

// HasFacade reports whether file f has a facade class: whether it declares
// top-level functions, properties or type aliases, but for expect ones.
func (f *File) HasFacade() bool {
	for _, d := range f.Decls {
		switch d.(type) {
		case *FunDecl, *PropDecl, *TypeAliasDecl:
			return true
		}
	}
	return false
}

// Import is `import a.b.C`, `import a.b.C as D` or `import a.b.*`.
type Import struct {
	P     Pos
	PathP Pos    // where the path starts
	Path  string // dotted, without the .*
	Star  bool
	Alias string
}

type Decl interface{ declNode() }

type TypeRef struct {
	P        Pos
	Name     string     // may be qualified: java.util.Random
	Args     []*TypeArg // as written; nil if there are none
	Nullable bool
	// Quest is the position of a nullable type's ?, and Redundant that of
	// a second one, T??, which kotlinc warns of.
	Quest, Redundant Pos
	// Known is set on a type of a declaration the checker writes: the
	// type, which needs no resolving.
	Known *types.Type

	// A function type (Params) -> Ret has a Ret and no Name, and a
	// function type with a receiver, Recv.(Params) -> Ret, a Recv.
	Params []*TypeRef
	Ret    *TypeRef
	Recv   *TypeRef
	// Named are the positions of the names of a function type's named
	// parameters, (x: A) -> R, which a supertype can't have.
	Named []Pos
	// Names are the names of a function type's parameters, one for each
	// of Params, "" for one not named.
	Names []string
	// Suspend is set on a suspend function type: suspend (A) -> R.
	Suspend bool
	// Contexts are the context parameters' types of a context function
	// type, context(A, B) R.(C) -> T, which on the JVM takes them first.
	Contexts []*TypeRef
	// Composable is set on a type annotated @Composable, as Compose's
	// composable function types are.
	Composable bool
	// Outer is set on a type of an inner class written with the outer
	// class's type arguments, Outer<A>.Inner: Outer<A>. Name is then the
	// qualified name, Outer.Inner, and Args the inner class's own.
	Outer *TypeRef
	// Parts are the positions of the names Name adds to its Outer's, or
	// of all its names if it has no Outer, and ArgsP that of the < of
	// its Args: where kotlinc reports misplaced type arguments of a
	// callable reference's left side.
	Parts []Pos
	ArgsP Pos
	// Placeholder is set on a type written as _ without back-ticks, which
	// names no type but a type parameter or class named _: kotlinc
	// reports it as PLACEHOLDER_PROJECTION_IN_TYPEREF where it resolves
	// to none, and as UNDERSCORE_USAGE_WITHOUT_BACKTICKS where it names a
	// type parameter. The parser doesn't report it.
	Placeholder bool
	// UnsafeVariance is set on a type annotated @UnsafeVariance, whose
	// type parameters' variance isn't checked.
	UnsafeVariance bool
	// NoInfer is set on a type annotated @kotlin.internal.NoInfer, which
	// doesn't infer a call's type arguments.
	NoInfer bool
	// Exact is set on a type annotated @kotlin.internal.Exact: a
	// parameter's argument must be of that type, not a subtype.
	Exact bool
	// Wildcards is what the type's annotations say of the wildcards of
	// generic signatures: SuppressWildcards for @JvmSuppressWildcards,
	// ForceWildcards for @JvmWildcard or @JvmSuppressWildcards(false).
	Wildcards Wildcards
	// And is the right part of an intersection type, T & Any, a
	// definitely non-nullable type: the type written before & is this
	// TypeRef without it, or Left if that is set: an intersection in
	// parentheses, (T & Any) & Any, which kotlinc rejects.
	And  *TypeRef
	Left *TypeRef
	// Union are the components of a union type, A | E1 | E2 (rich
	// errors), which has no Name: the first may be a value's type, the
	// others are errors. A component in parentheses may be a union too,
	// (E1 | E2)?, and Nullable is set on a union in parentheses followed
	// by ?.
	Union []*TypeRef
	// Annotations are the type's annotations as written, @A T, which
	// the checker checks and metadata keeps.
	Annotations []Annotation
	// Alias is set by the checker, once it is done, on a type written as
	// a typealias: the alias and its type arguments, which metadata
	// keeps as the type's abbreviation.
	Alias *AliasUse
}

// AliasUse is a typealias a type is written as, with the type arguments
// written for its type parameters: Sym<Args>. Args of a library's alias
// that stands for a class with its own type parameters are the class's.
type AliasUse struct {
	Sym  *types.AliasSym
	Args []types.Arg
}

// Wildcards says whether the generic signatures of a declaration or a
// type have wildcards for declaration-site variance.
type Wildcards int8

const (
	DefaultWildcards Wildcards = iota
	SuppressWildcards
	ForceWildcards
)

// WildcardsOf returns what annotations as say of wildcards: those of a
// type, or of a declaration, which @JvmSuppressWildcards can annotate.
func WildcardsOf(as []Annotation) Wildcards {
	for i := range as {
		a := &as[i]
		switch {
		case a.Target != "":
		case a.Is("JvmSuppressWildcards"):
			if arg := a.Arg(0, "suppress"); arg != nil && len(arg.Toks) == 1 && arg.Toks[0].Text == "false" {
				return ForceWildcards
			}
			return SuppressWildcards
		case a.Is("JvmWildcard"):
			return ForceWildcards
		}
	}
	return DefaultWildcards
}

// TypeArg is a type argument: T, out T, in T or *.
type TypeArg struct {
	P          Pos
	Variance   types.Variance // Inv, Out, In or Star
	Type       *TypeRef       // nil for *
	Underscore bool           // _, a call's type argument it infers
	Padded     bool           // an _ the checker adds for a type argument a call is given too few of
}

// TypeParam is a declared type parameter: T, out T : Bound.
type TypeParam struct {
	P        Pos
	Name     string
	Variance types.Variance // Inv, Out or In
	// Bounds are its upper bounds, none for Any?: the one declared with
	// it, then those of the declaration's where clause, in their order.
	Bounds []*TypeRef
	// DeclBound is set if a bound is declared with it, and WhereBound if
	// the where clause has one.
	DeclBound, WhereBound bool
	Sym                   *types.TypeParamSym
	Reified               bool
	// Annotations are the type parameter's annotations as written.
	Annotations []Annotation
	// OnlyInput is set by @kotlin.internal.OnlyInputTypes.
	OnlyInput bool
}

type Param struct {
	P       Pos
	Name    string
	Type    *TypeRef // the element type of a vararg parameter
	Vararg  bool
	Default Expr // the default value, or nil
	Sym     *types.VarSym
	// Noinline and Crossinline are set on parameters of inline functions:
	// a lambda passed for a noinline one isn't inlined, and one passed
	// for a crossinline one can't return from the caller.
	Noinline, Crossinline bool
	Annotations           []Annotation
	// External is set on a parameter marked external, which is an error.
	External  bool
	ExternalP Pos
	// Mods are its modifiers as written.
	Mods []Mod
}

// Modifiers are the modifiers of a declaration that kc uses.
type Modifiers struct {
	Open, Abstract, Override, Final bool
	// OpenPrivate is set by the checker on a private member that the
	// all-open plugin opens: Kotlin still takes it as final, for smart
	// casts and inline functions, but it is written as open.
	OpenPrivate                   bool
	Companion, Data, Enum, Sealed bool
	Operator, Infix               bool // only on functions
	Vararg                        bool // only on parameters
	VarargP                       Pos
	Expect, Actual                bool
	ExpectP, ActualP              Pos
	Annotation                    bool // only on classes
	Value                         bool // only on classes
	Inline                        bool // on functions, and the deprecated inline classes
	Noinline, Crossinline         bool // only on parameters
	Suspend                       bool // only on functions
	Tailrec                       bool // only on functions
	Lateinit                      bool // only on properties
	Inner                         bool // only on classes
	Error                         bool // only on classes and objects: an error class (rich errors)
	// External is set on an external function or accessor, a native
	// method without a body, and on the declarations it is an error on.
	External  bool
	ExternalP Pos
	// JvmInline is set if the declaration is annotated @JvmInline, which a
	// value class needs on the JVM.
	JvmInline  bool
	Const      bool
	Visibility Visibility
	// Explicit is set if the declaration has a visibility modifier: an
	// override without one has the overridden member's visibility.
	Explicit bool
	// Annotations are the declaration's annotations, with their
	// use-site targets (@get:JvmName applies to a property's getter).
	Annotations []Annotation
	// Contexts are the context parameters of a function or a property,
	// context(a: A, _: B) fun f(), whose names may be _. ContextP is the position of
	// context, if it is written.
	Contexts []*Param
	ContextP Pos
	// DroppedContexts are the context parameters of a class or a
	// constructor, which Kotlin doesn't take (see NoContexts), but whose
	// types kotlinc still resolves.
	DroppedContexts []*Param
	// Written are the modifier keywords as written, in order, repeats
	// included, which the checker checks the targets and combinations of.
	Written []Mod
}

// Mod is a modifier keyword as written, and its position.
type Mod struct {
	Name string
	P    Pos
}

// Set records modifier keyword name, written at p, in m: in Written, and
// in its flag and position. It reports false if name is no modifier. Both
// front ends read modifiers with it.
func (m *Modifiers) Set(name string, p Pos) bool {
	flag, pos := m.modifier(name)
	if flag == nil {
		return false
	}
	*flag = true
	if pos != nil {
		*pos = p
	}
	if v, ok := visibilities[name]; ok {
		m.Visibility = v
	}
	m.Written = append(m.Written, Mod{Name: name, P: p})
	return true
}

// noModifiers is only read, by isModifier.
var noModifiers Modifiers

// isModifier reports whether s is a modifier keyword.
func isModifier(s string) bool {
	flag, _ := noModifiers.modifier(s)
	return flag != nil
}

// modifier returns the flag of modifier keyword name in m, and the field
// of its position if m keeps one; nil if name is no modifier.
func (m *Modifiers) modifier(name string) (flag *bool, pos *Pos) {
	switch name {
	case "private", "public", "internal", "protected":
		return &m.Explicit, nil
	case "open":
		return &m.Open, nil
	case "abstract":
		return &m.Abstract, nil
	case "override":
		return &m.Override, nil
	case "final":
		return &m.Final, nil
	case "companion":
		return &m.Companion, nil
	case "data":
		return &m.Data, nil
	case "enum":
		return &m.Enum, nil
	case "sealed":
		return &m.Sealed, nil
	case "const":
		return &m.Const, nil
	case "vararg":
		return &m.Vararg, &m.VarargP
	case "operator":
		return &m.Operator, nil
	case "infix":
		return &m.Infix, nil
	case "expect":
		return &m.Expect, &m.ExpectP
	case "actual":
		return &m.Actual, &m.ActualP
	case "annotation":
		return &m.Annotation, nil
	case "value":
		return &m.Value, nil
	case "inline":
		return &m.Inline, nil
	case "noinline":
		return &m.Noinline, nil
	case "crossinline":
		return &m.Crossinline, nil
	case "suspend":
		return &m.Suspend, nil
	case "lateinit":
		return &m.Lateinit, nil
	case "tailrec":
		return &m.Tailrec, nil
	case "inner":
		return &m.Inner, nil
	case "error":
		return &m.Error, nil
	case "external":
		return &m.External, &m.ExternalP
	}
	return nil, nil
}

// PosOf returns the position of written modifier name, or p if it isn't
// written.
func (m *Modifiers) PosOf(name string, p Pos) Pos {
	for _, w := range m.Written {
		if w.Name == name {
			return w.P
		}
	}
	return p
}

// Start returns where a declaration whose keyword is at p begins: at its
// first annotation, context parameter list or modifier keyword written
// before p, where kotlinc's diagnostics at the declaration's signature
// begin.
func (m *Modifiers) Start(p Pos) Pos {
	s := p
	at := func(q Pos) {
		if q.Line != 0 && q.Before(s) {
			s = q
		}
	}
	at(m.ContextP)
	for _, a := range m.Annotations {
		if !a.Implicit && !a.Accessor && !a.OnAccessor {
			at(a.P)
		}
	}
	for _, w := range m.Written {
		at(w.P)
	}
	return s
}

// Has reports whether name is among the written modifiers.
func (m *Modifiers) Has(name string) bool {
	for _, w := range m.Written {
		if w.Name == name {
			return true
		}
	}
	return false
}

// Visibility is a declaration's visibility modifier, which the checker
// checks uses of (see check/visibility.go), and the JVM flags and names
// kc writes depend on.
type Visibility uint8

const (
	Public Visibility = iota // also the default
	Private
	Protected
	Internal
)

// An Annotation is kept as written: its name, its use-site target and the
// tokens of its arguments.
// SegmentArg is the type arguments of a segment of an annotation's name
// (Annotation.SegmentArgs).
type SegmentArg struct {
	Name string // the name up to the segment: p.q for p.q<Int>.A
	P    Pos    // of the type arguments
	Args []*TypeArg
}

type Annotation struct {
	P      Pos
	Target string // use-site target: file, get, set, field, param, ...; or empty
	Name   string // as written: JvmName or kotlin.jvm.JvmName
	Args   []AnnotationArg
	// TypeArgs are the explicit type arguments of a generic annotation
	// class: @A<String>(..).
	TypeArgs []*TypeArg
	// SegmentArgs are, in a file with syntax errors, the type arguments
	// written on the segments of the name before the last, by the dotted
	// name up to the segment: p<Int>.q.A, which kotlinc reports for a
	// package. TypeArgs are those of the last segment, or else of the
	// last of these that names a class.
	SegmentArgs []SegmentArg
	// Implicit is set on an annotation that isn't written but that
	// kotlinc adds, as @JvmInline to an inline class: class files keep it,
	// but the declaration's metadata doesn't count it.
	Implicit bool
	// Accessor is set on an annotation written on an accessor, @A get(),
	// which the property keeps with Target get or set.
	Accessor bool
	// OnAccessor is set on an annotation with a use-site target written
	// on an accessor, @get:A get(), which kotlinc reports: the property
	// keeps it as if written on the property.
	OnAccessor bool
	// Placeholder is set on an annotation named _ without back-ticks or
	// a qualifier, @_, which FIR makes a placeholder projection, as a _
	// type (see TypeRef.Placeholder).
	Placeholder bool
	// OnField is set on an annotation written on an explicit backing
	// field, field = x, which the property keeps with Target field.
	OnField bool

	// Set by the checker on an annotation that class files keep (its
	// class's retention isn't SOURCE): its class, and its arguments by
	// parameter, in the parameters' order. Values are set on a
	// @kotlin.internal.RequireKotlin too, whose retention is SOURCE, for
	// the version requirement metadata keeps.
	Class  *types.ClassSym
	Values []AnnotationValue
	// Source is set instead of Class on an annotation of a class whose
	// retention is SOURCE: class files don't keep it, but a property's
	// still gets a $annotations method, as with kotlinc.
	Source *types.ClassSym
	// Moved is set on a @JvmExposeBoxed of a declaration it exposes, or
	// of a class: class files keep it only on the boxed forms, as with
	// kotlinc.
	Moved bool
}

// AnnotationValue is an argument of an annotation that class files keep:
// the value of the annotation class's parameter Name, of type Type. An
// array parameter's value has its elements; another has one.
type AnnotationValue struct {
	Name  string
	Type  types.Type
	Array bool
	Elems []AnnotationElem
	// Omitted marks the empty array of a vararg parameter given no
	// arguments, which isn't written in the source.
	Omitted bool
}

// AnnotationElem is a value, or an element of an array value: a checked
// expression, or an annotation (ReplaceWith("x") in @Deprecated).
type AnnotationElem struct {
	X      Expr
	Nested *Annotation
}

type AnnotationArg struct {
	Name string  // the argument's name, if it is named
	Toks []Token // the argument's tokens, without newlines
	// X is the argument lowered from kotlinc's tree, when recovery keeps
	// what kc's token parser can't read, a class in an expression; nil
	// otherwise, and the checker parses Toks.
	X Expr
	// Imported is the path of the import that renames the argument when
	// it is a single name: kotlin.DeprecationLevel.WARNING for ERROR,
	// under import kotlin.DeprecationLevel.WARNING as ERROR.
	Imported string
}

// Is reports whether a names the annotation name, by its simple name or
// qualified in kotlin or kotlin.jvm: Is("JvmName") matches @JvmName and
// @kotlin.jvm.JvmName.
func (a *Annotation) Is(name string) bool {
	return a.Name == name || len(a.Name) > len(name) && qualifiedIs(a.Name, name)
}

// qualifiedIs reports whether n is kotlin.name or kotlin.jvm.name.
func qualifiedIs(n, name string) bool {
	n, ok := strings.CutPrefix(n, "kotlin.")
	if !ok {
		return false
	}
	if n == name {
		return true
	}
	n, ok = strings.CutPrefix(n, "jvm.")
	return ok && n == name
}

// Arg returns the argument named name, or else the i-th argument if it
// isn't named, or nil. Positional arguments may follow named ones in
// their own places: @Deprecated(message = "", ReplaceWith(""), ERROR).
func (a *Annotation) Arg(i int, name string) *AnnotationArg {
	for j := range a.Args {
		if a.Args[j].Name == name && name != "" {
			return &a.Args[j]
		}
	}
	if i >= 0 && i < len(a.Args) && a.Args[i].Name == "" {
		return &a.Args[i]
	}
	return nil
}

// Str returns the first argument, or the argument named name, if it is
// a string literal without templates.
func (a *Annotation) Str(name string) (string, bool) {
	arg := a.Arg(0, name)
	if arg == nil || len(arg.Toks) != 1 || arg.Toks[0].Kind != STRING {
		return "", false
	}
	s := ""
	for _, part := range arg.Toks[0].Parts {
		if part.IsExpr {
			return "", false
		}
		s += part.Lit
	}
	return s, true
}

// Find returns the annotation named name with the use-site target target,
// or nil.
func (m *Modifiers) Find(target, name string) *Annotation {
	for i := range m.Annotations {
		if a := &m.Annotations[i]; a.Target == target && a.Is(name) {
			return a
		}
	}
	return nil
}

// PublishedAPI returns the declaration's @PublishedApi annotation, also
// as @property:PublishedApi, as on a constructor's property, or nil.
func (m *Modifiers) PublishedAPI() *Annotation {
	if a := m.Find("", "PublishedApi"); a != nil {
		return a
	}
	return m.Find("property", "PublishedApi")
}

// Hidden reports whether the declaration is @Deprecated(level = HIDDEN),
// or @Deprecated with a @DeprecatedSinceKotlin(hiddenSince = v) whose v
// the default API version reaches: it is compiled, but invisible to
// callers.
func (m *Modifiers) Hidden() bool {
	a := m.Find("", "Deprecated")
	if a == nil {
		return false
	}
	arg := a.Arg(2, "level")
	if arg != nil && len(arg.Toks) > 0 && arg.Toks[len(arg.Toks)-1].Text == "HIDDEN" {
		return true
	}
	since := m.Find("", "DeprecatedSinceKotlin")
	if since == nil {
		return false
	}
	reached := func(i int, name string) (set, ok bool) {
		arg := since.Arg(i, name)
		if arg == nil || len(arg.Toks) != 1 || arg.Toks[0].Kind != STRING {
			return false, false
		}
		v := strings.Trim(arg.Toks[0].Text, `"`)
		return true, !classfile.LaterThan(v, classfile.DefaultAPIVersion)
	}
	if set, ok := reached(0, "warningSince"); set && !ok {
		return false
	}
	_, ok := reached(2, "hiddenSince")
	return ok
}

type FunDecl struct {
	Modifiers
	P Pos
	// NameP is the position of the declaration's name, if written.
	NameP Pos
	// Generated is set on a declaration a compiler plugin of kc's
	// declares, which the opt-in and deprecation checks skip.
	Generated  bool
	End        Pos // the last token's, of a function declared in a file or a class, or an accessor
	Name       string
	TypeParams []*TypeParam
	Recv       *TypeRef // an extension function's receiver type, or nil
	// CompanionRecv is set by the checker on a companion extension, in
	// place of Recv: companion fun C.f() is a function of the file,
	// called as C.f(), that takes no receiver.
	CompanionRecv *TypeRef
	// RecvAnnotations are the annotations on the receiver type with the
	// use-site target receiver: fun @receiver:A T.f().
	RecvAnnotations []Annotation
	// RecvSym is set by the checker on an extension function: its
	// receiver, this in its body, which the JVM method takes first.
	RecvSym  *types.VarSym
	Params   []*Param
	Ret      *TypeRef // nil: Unit for block bodies, inferred for expression bodies
	Body     *Block   // block body, or
	ExprBody Expr     // expression body; neither for an abstract function
	// RefDelegate is set by the checker on the accessors of a property
	// delegated to a property reference (PropDecl.RefDelegate), whose
	// code reads or writes the property instead of their ExprBody.
	RefDelegate *PropDecl
	Sym         *types.FunSym
	// AccessorOf is set by the checker on a property's getter or setter:
	// the property, whose backing field is field in the body.
	AccessorOf *types.VarSym
	// Property is the name of the property whose getter or setter it is.
	Property string
	// Inlinable is set by the checker on an inline function that calls
	// inline: whether the lambda passed for each parameter is inlined,
	// which the function only invokes.
	Inlinable []bool
	// CopiedNested is set by the checker beside Inlinable: whether the
	// lambda inlined for a crossinline parameter is copied into the
	// nested lambdas and object expressions of the function's copies that
	// invoke it, or into those of another inline function it is passed
	// on to, as kotlinc copies it. Its Captures are then recorded (see
	// Lambda.Copied).
	CopiedNested []bool
	// Continuation is set by the checker on a suspend function: the name
	// of the class of its continuations, numbered as object expressions
	// are, before those in its body. Entry is set on suspend fun main():
	// the class of the lambda that the JVM entry point runs it with.
	Continuation, Entry string
	// EqualsBound is set by the checker on an equals whose parameter has
	// an equality bound, under StrictEquals: the class its code first
	// checks the argument is an instance of.
	EqualsBound *types.Type
	// Once names the parameters that the function's contract, which the
	// checker drops, says it calls exactly once.
	Once map[string]bool
	// InPlace names those it says it calls in place, callsInPlace of
	// any kind.
	InPlace map[string]bool
	// AtLeastOnce names those it says it calls at least once.
	AtLeastOnce map[string]bool
	// Calls are the contract's callsInPlace effects, in order.
	Calls []CallsEffect
	// Implies are the contract's returns(value) implies (p != null) and
	// (p is T) effects.
	Implies []Implies
	// ContractConds are the conditions its contract's effects imply, as
	// written, for the warnings about them.
	ContractConds []Expr
	// CondReturns are the contract's (p != null) implies returnsNotNull()
	// effects (ConditionImpliesReturnsContracts): Returns is what the
	// function returns, the rest the condition, as of Implies.
	CondReturns []Implies
	// HoldsIn are the contract's cond holdsIn block effects
	// (HoldsInContracts).
	HoldsIn []HoldsIn
	// Plugin is set on a function that kc declares as a compiler plugin
	// of kotlinc's would: serialization's serializer().
	Plugin bool
	// SelfStatic is set on the serialization plugin's write$Self: a
	// member whose JVM method is static, and takes this first, as self.
	SelfStatic bool
	// Group is set by the checker on a composable function with a
	// return before its end: its body, if it has no restart group, runs
	// in a replace group.
	Group bool
	// VirtualInline is set by the checker on an inline member that can be
	// overridden, open or an interface's, whose DECLARATION_CANT_BE_INLINED
	// a @Suppress silences: as kotlinc does, a call copies its body, the
	// one the call resolves to, whatever the receiver's class.
	VirtualInline bool
	// SAMOverride is the fun interface's method that this member
	// overrides, of the object that the checker makes of a lambda
	// converted to the interface whose method is composable, when the
	// lambda declares a parameter's type a supertype of the method's:
	// as kotlinc's plugin does, the member takes the declared types, and
	// a bridge with the method's descriptor calls it.
	SAMOverride *types.FunSym
}

// SourceInline returns the declaration of f if a call of f copies its
// body: an inline function of the program, top-level or a member that
// can't be overridden: final, or private to an interface; or a virtual
// one whose error is suppressed (see FunDecl.VirtualInline).
func SourceInline(f *types.FunSym) *FunDecl {
	if f == nil {
		return nil
	}
	d, ok := f.Decl.(*FunDecl)
	if !ok || !d.Inline || d.Body == nil && d.ExprBody == nil || d.Inlinable == nil {
		return nil
	}
	if f.Owner != nil && !f.Final && !d.VirtualInline && !(f.Owner.Interface && d.Visibility == Private) && !(f.Owner.Final && d.Override && !d.Open && !d.Abstract) {
		return nil
	}
	return d
}

type PropDecl struct {
	Modifiers
	P Pos
	// NameP is the position of the declaration's name, if written.
	NameP Pos
	// EqP is the position of the = before Init, if written.
	EqP Pos
	// Generated is set on a declaration a compiler plugin of kc's
	// declares, which the opt-in and deprecation checks skip.
	Generated  bool
	Name       string
	Mutable    bool
	TypeParams []*TypeParam // only on an extension property: val <T> List<T>.x
	Recv       *TypeRef     // an extension property's receiver type, or nil
	// CompanionRecv is set by the checker on a companion extension
	// property, in place of Recv, as FunDecl's.
	CompanionRecv *TypeRef
	Type          *TypeRef
	Init          Expr       // nil for an abstract property, or one with a getter
	Getter        *FunDecl   // get() = ..., or nil
	SetterVis     Visibility // private set, ...
	// SetterVisP is the position of the setter's visibility modifier, if
	// it has one.
	SetterVisP Pos
	// InlineGetter and InlineSetter are set on inline get and inline set,
	// which compile as ordinary accessors.
	InlineGetter, InlineSetter bool
	// AccessorMods are the modifiers written on each accessor.
	AccessorMods [][]Mod
	// AccessorSets tells which of AccessorMods are a setter's.
	AccessorSets []bool
	// Plugin is set by the checker on a property it declares as a
	// compiler plugin's that metadata doesn't list: serialization's
	// $cachedSerializer$delegate.
	Plugin bool
	Sym    *types.VarSym

	// A delegated property, val x by d, is parsed as a private property
	// x$delegate = d, its Field, declared before it, and x with a getter
	// that calls x$delegate.getValue(this, ref) and, for a var, a setter
	// that calls x$delegate.setValue(this, ref, value), with null for this
	// at top level.
	Field      *PropDecl
	Setter     *FunDecl
	Ref        *PropRef
	DelegateOf *PropDecl // set on the field, x$delegate

	// RefDelegate is set by the checker on a property delegated to a
	// property reference, val x by ::p, s::p or O::p, as kotlinc's
	// PropertyReferenceDelegationLowering makes it: it has no delegate
	// field, its accessors read and write p on the reference's receiver,
	// and a static getX$delegate method makes the reference for
	// reflection. Its Field then holds the receiver, as x$receiver, if
	// the accessors can't read it again (KeepsRecv), or else stands for
	// its evaluation, once, without a field.
	RefDelegate *Lambda
	// KeepsRecv is set on a RefDelegate property's Field, x$receiver.
	KeepsRecv bool

	// RecvAnnotations are the annotations on the receiver type with the
	// use-site target receiver: val @receiver:A T.x.
	RecvAnnotations []Annotation

	// BackingField is the explicit backing field, field: T = init, or nil.
	BackingField *BackingField
	// AccessorP is the first accessor's position, with or without a body.
	AccessorP Pos
}

// BackingField is a property's explicit backing field: val x: List<T>
// field = mutableListOf(), whose type is visible in the private scope of
// the property. Its annotations are the property's, with the target field.
type BackingField struct {
	P    Pos
	Type *TypeRef // nil: the initializer's
	Init Expr     // nil: initialized in an init block or a constructor
	Mods []Mod    // the modifiers written on it, which it can't take
	// Checked is set by the checker, and Allowed on a field that the
	// property can have, and Redundant on one of the property's type.
	Checked, Allowed, Redundant bool
}

// TypeAliasDecl is a typealias, typealias Name<T> = Type, at the top
// level or nested in a class.
type TypeAliasDecl struct {
	Modifiers
	P          Pos
	Name       string
	TypeParams []*TypeParam
	Type       *TypeRef
	Sym        *types.AliasSym
}

// CtorParam is a primary constructor parameter; Prop is set for val/var.
// NoArg is the constructor without parameters that the no-arg compiler
// plugin gives a class: Super is the call of the superclass's constructor,
// without a Sym if that is Any's, and Initializers is set if it runs the
// class's initializers.
type NoArg struct {
	Super        *Call
	Initializers bool
}

type CtorParam struct {
	Modifiers
	Param
	IsProp  bool
	Mutable bool
	PropSym *types.VarSym
}

type ClassDecl struct {
	Modifiers
	P Pos
	// ErrorSuperCall is set by recovery for a supertype list with a call
	// of an error type, class C : A, this(), which it leaves out: as in
	// FIR, the class's superclass is initialized by it.
	ErrorSuperCall bool
	// NameP is the position of the declaration's name, if written.
	NameP Pos
	// Dangling are the annotations of modifier lists in the class's body
	// that no member follows (see File.Dangling), and their context
	// parameters.
	Dangling         []Annotation
	DanglingContexts []*Param
	// BlockBody is set on the transient declaration the parsers read a
	// companion block's members into (CompanionBlock): its delegated
	// properties have no dispatch receiver.
	BlockBody bool
	// PluginData is what compiler plugins keep of the class in its Kotlin
	// metadata, by plugin id: Metro's MetroMetadata.
	PluginData map[string][]byte
	// Generated is set on a declaration a compiler plugin of kc's
	// declares, which the opt-in and deprecation checks skip.
	Generated  bool
	End        Pos // the closing brace's, of a class with a body
	Name       string
	Interface  bool
	Fun        bool // a fun interface
	FunP       Pos  // of a fun interface's fun keyword
	Object     bool // an object declaration, or a companion object
	TypeParams []*TypeParam
	CtorParams []*CtorParam
	Supers     []*SuperType
	// CtorMods are the primary constructor's modifiers and annotations:
	// class A private constructor(...).
	CtorMods Modifiers
	Members  []Decl     // *PropDecl, *FunDecl, *InitBlock, *ClassDecl
	KProps   []*PropRef // the class's $$delegatedProperties, as File.KProps
	// Anonymous is set on an object expression's class. Captures, set by
	// the checker, are the locals and receivers of the enclosing code that
	// its members use, which its constructor takes and keeps in fields;
	// OuterThis, if among them, stands for the enclosing class's this.
	Anonymous bool
	Captures  []*types.VarSym
	OuterThis *types.VarSym
	// SAM is set on the class of the object that a lambda converted to a
	// fun interface whose method is composable is (see the checker's
	// composableSAM): in the method's body, this is what it is around
	// the lambda.
	SAM bool
	// Local is set on a class declared in a block, which, like an object
	// expression's, has Captures.
	Local bool
	// StmtAnnotations are set by the checker on a local class: those
	// written before it as a statement, which LocalClass keeps.
	StmtAnnotations []Annotation
	// EnumEntry is set on the class of an enum entry with a body, a
	// subclass of the enum among its Members, which its name, the entry's,
	// doesn't refer to.
	EnumEntry bool
	// EnclosingCls and EnclosingFun are set by the checker on an object
	// expression's or a local class: the class or facade, and the
	// function, it is declared in (nil outside a function).
	EnclosingCls string
	EnclosingFun *types.FunSym
	// EnclosingInit is set by the checker on one declared in the
	// constructor code of a class that isn't an object, outside a
	// function: a property initializer or an init block. Its enclosing
	// method is the class's primary constructor.
	EnclosingInit *ClassDecl
	// InlineFun is set by the checker on an object expression's class in
	// an inline function, also in the members of another object
	// expression there: the function, whose copies may copy the class.
	InlineFun *types.FunSym
	Entries   []*EnumEntry // an enum class's entries
	// EntriesList is set on an enum class when the standard library is
	// there: the class gets E.entries, an EnumEntries<E>.
	EntriesList bool
	Sym         *types.ClassSym
	Ctor        *types.FunSym
	// SuperCall is the superclass's constructor call, from Supers.
	SuperCall *Call
	// Delegated are the members that class delegation implements.
	Delegated []*Delegated
	// Forwarders are set on an interface compiled without JVM default
	// methods: the bodies it inherits, which its DefaultImpls class has
	// static methods that call, as kotlinc writes them.
	Forwarders []ImplsForwarder
	// InheritedBridges are set on a class whose superclass implements a
	// member of one of its interfaces with another JVM descriptor, as
	// val channel: Channel<E> does ProducerScope's val channel:
	// SendChannel<E>: the class has a bridge that calls it, as kotlinc
	// writes it.
	InheritedBridges []InheritedBridge
	// HasPrimary is set if the class has a primary constructor: declared
	// in its header, or the implicit one of a class without secondary
	// constructors.
	HasPrimary bool
	// WrittenPrimary is set if the class's header declares a primary
	// constructor's parameter list, if an empty one: interface I().
	WrittenPrimary bool
	// PrimaryP is the position of that list's (.
	PrimaryP Pos
	// Parcelize is set by the checker on a class annotated @Parcelize, to
	// which it adds the parcelize plugin's members: its static field
	// CREATOR holds an instance of its class Creator.
	Parcelize bool
	// NoArg is set by the checker on a class the no-arg plugin gives a
	// constructor without parameters.
	NoArg *NoArg
	// Serial is set by the checker on a class annotated @Serializable, to
	// which it adds the kotlinx.serialization plugin's members.
	Serial *Serial
	// SerialImpl is set by the checker on an annotation class that the
	// kotlinx.serialization plugin copies into descriptors (@SerialInfo),
	// which the plugin gives a nested class Impl that implements it.
	SerialImpl bool
	// Synthetic is set by the checker on a class it declares as a
	// compiler plugin's, which is synthetic on the JVM: the
	// kotlinx.serialization plugin's $serializer.
	Synthetic bool
}

// Serial is what the kotlinx.serialization plugin adds to a class: its
// serializer, which writes and reads Props, and a synthetic constructor,
// Ctor, which takes them and sets their fields rather than call the
// primary constructor.
type Serial struct {
	// Name is the class's serial name: its qualified name, or its
	// @SerialName.
	Name string
	// Props are the class's own properties that its serializer writes, in
	// order: the primary constructor's, then the body's. Those of its
	// superclass, if it is @Serializable too (Super), come before them.
	Props []*SerialProp
	Super *ClassDecl
	// Lib is the superclass, if it is of another module and the plugin
	// gave it a write$Self and a synthetic constructor.
	Lib  *SerialLib
	Ctor *SecondaryCtor
}

// SerialLib is a superclass from another module of a class annotated
// @Serializable, which the plugin gave a write$Self and a synthetic
// constructor, Ctor, which takes Props.
type SerialLib struct {
	Class *types.ClassSym
	Props []*SerialProp
	Ctor  *types.FunSym
}

// All returns the properties that the class's serializer writes: its
// superclass's, then its own.
func (s *Serial) All() []*SerialProp {
	var out []*SerialProp
	switch {
	case s.Super != nil:
		out = s.Super.Serial.All()
	case s.Lib != nil:
		out = slices.Clone(s.Lib.Props)
	}
	return append(out, s.Props...)
}

// SuperCtor returns the synthetic constructor of the superclass, if it is
// @Serializable too, and the properties it takes, or nil: a superclass of
// the program's has one once the checker filled it in.
func (s *Serial) SuperCtor() (*types.FunSym, []*SerialProp) {
	switch {
	case s.Super != nil:
		return s.Super.Serial.Ctor.Sym, s.Super.Serial.All()
	case s.Lib != nil:
		return s.Lib.Ctor, s.Lib.Props
	}
	return nil, nil
}

// SerialProp is a property of a class annotated @Serializable that its
// serializer writes: a primary constructor's, Param, or one declared in
// the class's body, Prop.
type SerialProp struct {
	Name     string // its serial name: its name, or its @SerialName
	Param    *CtorParam
	Prop     *PropDecl
	Optional bool // it has a default value, and isn't @Required
	// Lib is a property of a superclass from another module (SerialLib),
	// and LibAnnotations are its annotations, of its getX$annotations.
	// LibSerial are those that name its serializer, @Contextual,
	// @Polymorphic and @Serializable(with = S::class), as if written in
	// the program, with their qualified names.
	Lib            *types.VarSym
	LibAnnotations []classfile.Annotation
	LibSerial      []Annotation
}

// Sym returns the property.
func (p *SerialProp) Sym() *types.VarSym {
	switch {
	case p.Param != nil:
		return p.Param.PropSym
	case p.Lib != nil:
		return p.Lib
	}
	return p.Prop.Sym
}

// Annotations returns the property's annotations: for a superclass's
// from another module, those that name its serializer.
func (p *SerialProp) Annotations() []Annotation {
	switch {
	case p.Param != nil:
		return p.Param.Modifiers.Annotations
	case p.Lib != nil:
		return p.LibSerial
	}
	return p.Prop.Annotations
}

// TypeRef returns the property's type as written, or nil.
func (p *SerialProp) TypeRef() *TypeRef {
	switch {
	case p.Param != nil:
		return p.Param.Type
	case p.Lib != nil:
		return nil
	}
	return p.Prop.Type
}

// Default returns the property's default value, or its initializer.
func (p *SerialProp) Default() Expr {
	switch {
	case p.Param != nil:
		return p.Param.Default
	case p.Lib != nil:
		return nil
	}
	return p.Prop.Init
}

// Secondaries returns the class's secondary constructors.
func (cd *ClassDecl) Secondaries() []*SecondaryCtor {
	var out []*SecondaryCtor
	for _, m := range cd.Members {
		if sc, ok := m.(*SecondaryCtor); ok {
			out = append(out, sc)
		}
	}
	return out
}

// EnumEntry is an entry of an enum class: RED, or GREEN(0x00ff00).
type EnumEntry struct {
	P           Pos
	Name        string
	Call        *Call // the constructor call that creates it, with its arguments
	Annotations []Annotation
	// External is where the entry's external modifier is, which means
	// nothing there and is deprecated; or the zero Pos.
	External Pos
	// Body is the class of an entry with a body, whose superclass's
	// constructor call is Call; or nil.
	Body *ClassDecl
}

// SuperType is a supertype in a class header: B(x), or I.
type SuperType struct {
	Type     *TypeRef
	Call     *Call      // the superclass's constructor call: B(x); nil for an interface
	Delegate Expr       // the object an interface is delegated to: I by x; or nil
	T        types.Type // set by the checker
	// Field is set by the checker on a delegated interface: the field
	// that holds the delegate, $$delegate_N, or the constructor property
	// the delegate is.
	Field string
}

// ImplsForwarder is a member with a body, Fun, that an interface
// inherits from interface Of, whose DefaultImpls class Impls has it.
// InheritedBridge is a bridge with the JVM name and descriptor Bridge,
// f(Ljava/lang/Object;)V, to the method Target that a class inherits,
// which takes Params and returns Ret.
type InheritedBridge struct {
	Bridge, Target string
	Params         []*types.VarSym
	Ret            types.Type
	// Over is the interface's member, whose result may be a value class
	// that the bridge returns unboxed, as I's fun foo(): IC that A<IC>'s
	// fun foo(): T implements, and Fun the superclass's member.
	Over, Fun *types.FunSym
}

type ImplsForwarder struct {
	Fun   *types.FunSym
	Of    *types.ClassSym
	Impls string
}

// Delegated is a member that class delegation implements: it calls
// Target on the object in the field of the delegated supertype Super.
type Delegated struct {
	Sym    *types.FunSym // the method, or a delegated property's getter or setter
	Target *types.FunSym // the member of the interface it calls
	Super  *SuperType
	// Impls is set instead of Super on a method that calls the body of a
	// class-path Kotlin interface's member: the interface's DefaultImpls
	// class, whose static method takes the instance first.
	Impls string
	// ExtProp is the name of the extension property whose getter or
	// setter Sym is.
	ExtProp string
	// Fun is set on a composable member: the method is a function of
	// the class, as Compose's plugin compiles it, whose body calls
	// Target on the delegate (see Checked.Delegate), with a restart
	// group if it can't be overridden.
	Fun *FunDecl
}

type InitBlock struct {
	P           Pos
	Body        *Block
	Annotations []Annotation // which are errors
	// Plugin is set by the checker on one it declares as a compiler
	// plugin's: serialization's, which sets $cachedDescriptor.
	Plugin bool
}

// CompanionBlock is a companion block in a class's body, companion { val
// x = 1; fun f() = x }: its members, Kotlin 2.5's experimental
// CompanionBlocks, are the class's static members, C.f(). It is one of the
// class's Members, in their order, which is that of the static
// initializers; its own Members are what the parser reads in a class
// body, including the declarations the checker reports there (classes,
// constructors, initializers, blocks).
type CompanionBlock struct {
	P   Pos // of the companion keyword
	End Pos // of the closing brace
	// Members are the block's declarations, in order.
	Members []Decl
	// Dangling and DanglingContexts are the annotations and context
	// parameters of modifier lists in the block's body without a
	// declaration, as ClassDecl's.
	Dangling         []Annotation
	DanglingContexts []*Param
}

// SecondaryCtor is a secondary constructor: constructor(x: Int) : this(x, 0)
// { ... }.
type SecondaryCtor struct {
	Modifiers
	P      Pos
	Params []*Param
	// Delegation is the call of this(...) or super(...), nil if omitted:
	// then super() is called. Its Fun is an Ident, this or super.
	Delegation *Call
	ToThis     bool
	Body       *Block // nil without a body
	Sym        *types.FunSym
	// Serial is set on the synthetic constructor that the serialization
	// plugin adds to a class: it takes the bits of the properties read,
	// the properties and a marker, and sets the properties' fields, the
	// default values of those not read.
	Serial *Serial
}

func (*FunDecl) declNode()        {}
func (*TypeAliasDecl) declNode()  {}
func (*PropDecl) declNode()       {}
func (*ClassDecl) declNode()      {}
func (*InitBlock) declNode()      {}
func (*SecondaryCtor) declNode()  {}
func (*CompanionBlock) declNode() {}

// Statements.

type Stmt interface{ stmtNode() }

// StmtPos returns the position of a statement, or the zero Pos.
func StmtPos(s Stmt) Pos {
	switch s := s.(type) {
	case *ExprStmt:
		return StartPos(s.X)
	case *LocalFun:
		return s.Decl.P
	case *LocalTypeAlias:
		return s.Decl.P
	case *VarStmt:
		return s.P
	case *Assign:
		if p := StartPos(s.Target); p.Line > 0 {
			return p
		}
		return s.P
	case *While:
		return s.P
	case *For:
		return s.P
	case *Destructure:
		return s.P
	case *Block:
		return s.P
	}
	return Pos{}
}

type Block struct {
	P     Pos
	End   Pos // the closing brace, if the block has braces
	Stmts []Stmt
	T     types.Type // value type: the last expression's type, Unit, or Nothing
	// LostJump is set if a statement or a when branch recovery from a
	// syntax error left out of the block has a return or a throw,
	// outside of lambdas and local declarations: kotlinc, which keeps
	// it, may find that the block jumps, and so that a function body
	// has its return. The checker takes the block for one of type
	// Nothing.
	LostJump bool
}

type ExprStmt struct{ X Expr }

// LocalFun is a function declared in a block: fun g(x: Int) = x + 1.
// LocalClass is a class declared in a block.
type LocalClass struct {
	Decl *ClassDecl
	// Annotations are those written before it, which the class's
	// annotation checks don't see; the checker gives them to the class's
	// code as Decl.StmtAnnotations.
	Annotations []Annotation
}

// AllAnnotations returns the class's annotations in source order: a
// local class's statement's, then its modifiers'.
func (d *ClassDecl) AllAnnotations() []Annotation {
	if len(d.StmtAnnotations) == 0 {
		return d.Annotations
	}
	return append(slices.Clip(d.StmtAnnotations), d.Annotations...)
}

// LocalTypeAlias is a typealias declared in a block: typealias L =
// List<String> (LocalTypeAliases). Its annotations are Decl's.
type LocalTypeAlias struct {
	Decl *TypeAliasDecl
}

type LocalFun struct {
	Decl *FunDecl
	// Set by the checker. Frame records what the function captures, as a
	// lambda's Captures and This do: the locals and parameters of the
	// enclosing functions it uses, also through the local functions it
	// calls, and whether it uses the enclosing class's this.
	Frame *Lambda
	// Outer are the type parameters in scope where the function is
	// declared, those of the declarations around it, innermost first.
	Outer []*types.TypeParamSym
	// Method is set by codegen: the name of the static method the function
	// is, such as main$g, of class Owner, and Desc its descriptor. This is
	// the class whose this the frame captures.
	Method, Owner, Desc string
	This                *types.ClassSym
}

type VarStmt struct {
	P Pos
	// NameP is the position of the name.
	NameP   Pos
	Name    string
	Mutable bool
	// Unnamed is set on val _ = e, _ not in backticks, which declares
	// nothing: it only evaluates e, and may be repeated in a scope.
	Unnamed bool
	// ByP is the position of a delegated property's by.
	ByP Pos
	// Lateinit is set on a local lateinit var, written at LateinitP.
	Lateinit  bool
	LateinitP Pos
	// Mods are the modifiers written on a local variable.
	Mods []Mod
	// TypeParams are those written on a local variable, val <T> x,
	// an error: their bounds are checked, but they aren't in scope.
	TypeParams []*TypeParam
	Type       *TypeRef
	Init       Expr // nil for a variable assigned later
	EqP        Pos  // the = before Init
	Sym        *types.VarSym

	// A local delegated property, val x by d, keeps d in Delegate, which
	// the checker puts in a hidden local, DelegateSym: reading x is Get,
	// x$delegate.getValue(null, ref). Assigning a var is Set,
	// x$delegate.setValue(null, ref, v), with v in the hidden local
	// ValueSym.
	Delegate    Expr
	DelegateSym *types.VarSym
	Get, Set    *Call
	ValueSym    *types.VarSym
}

type Assign struct {
	P      Pos
	Op     Kind // ASSIGN, PLUS_EQ, ...
	Target Expr // *Ident, *Member or *Index
	Value  Expr
	OpType types.Type // operand type for compound assignment
	// Stmts replace a compound assignment that calls operators, as the
	// checker rewrites it: x.plusAssign(v), or x = x.plus(v) with the
	// receiver and indices of x in temporaries.
	Stmts []Stmt
	// Ambiguous marks x op= v where both x.plusAssign(v) and x = x.plus(v)
	// apply, an error, which, as in K2, assigns nothing.
	Ambiguous bool
}

// While is a while loop, or with Do, a do-while loop, whose condition is
// in the body's scope.
type While struct {
	P        Pos
	Label    string // loop@ while
	Do       bool
	Cond     Expr
	Body     *Block
	Infinite bool // while (true) with no break: the loop never completes
	// Group is set by the checker on a loop in composable code that calls
	// composables, and that composable code follows: it runs in a
	// replace group. BodyGroup is set if it is continued too: each run of
	// its body runs in one.
	Group, BodyGroup bool
}

type For struct {
	P     Pos
	Label string // loop@ for
	// OuterLabelP is the position of the outermost of the labels before
	// Label, l1@ l2@ for, which K2's frontend doesn't report but its JVM
	// backend fails on; zero without them.
	OuterLabelP Pos
	Var         string
	// VarP is the position of Var, and Unnamed is set when it is _, not
	// in backticks.
	VarP    Pos
	Unnamed bool
	Names   []string   // for ((a, b) in xs): the names of a destructuring declaration
	NamesP  []Pos      // and their positions
	Types   []*TypeRef // and their types, nil where omitted
	Type    *TypeRef   // for (x: T in xs): the variable's type, nil if omitted
	// Typed is set by the checker on a loop whose variable has a declared
	// type, as it clears Type.
	Typed bool
	// Annotations are the variable's, for (@A x in xs), and Entries
	// those of the names of a destructuring declaration, nil where there
	// are none. The checker checks them; class files don't keep them.
	Annotations []Annotation
	Entries     [][]Annotation
	Form        *DestructForm // see Destructure.Form
	Sym         *types.VarSym
	Range       Expr // *Binary with RANGE, RANGE_LT, UNTIL, DOWN_TO or STEP, or a collection
	Body        *Block
	// NoRange is set on a loop whose range is missing, for (x) or
	// for (x in ), which recovery from the syntax error keeps with a
	// Range of no type, as FIR does.
	NoRange bool

	// A loop over a collection calls Range's iterator(), and the
	// iterator's hasNext() and next(). Iter is nil for a range, and for
	// an iterator, which is its own. HasNext is nil for a range.
	Iter, HasNext, Next *types.FunSym
	IterT               types.Type // the iterator's type
	// A loop whose operators aren't found that way, as member extensions
	// of an implicit receiver or generic extensions, calls them as the
	// checker resolved them: IterVar holds Range's iterator(), and
	// HasNextX and NextX call hasNext() and next() on it. Iter, HasNext
	// and Next are nil then.
	IterVar          *VarStmt
	HasNextX, NextX  Expr
	Group, BodyGroup bool // see While.Group
}

// Destructure is a destructuring declaration, val (a, b) = e. The checker
// turns it into Stmts: a temporary holding e, then val a =
// temp.component1(), and so on. _ declares nothing.
type Destructure struct {
	P     Pos
	Names []string
	// NamesP are the names' positions.
	NamesP []Pos
	Types  []*TypeRef // val (a: A, b) = e: the names' types, nil where omitted
	// Annotations are the names' own annotations, val (@A a, b) = e; nil
	// where there are none. The checker checks them, and class files
	// don't keep them.
	Annotations [][]Annotation
	Mutable     bool
	// Form is how the declaration is written if it is in a form of
	// Kotlin 2.5 (see DestructForm); nil for val (a, b) = e.
	Form *DestructForm
	Init Expr
	// NoInit is set on a declaration written without an initializer, val
	// (a, b), an error whose Init is Invalid: the entries of the
	// name-based form read their properties of an error type that, as
	// K2's, reports them unresolved.
	NoInit bool
	Stmts  []*VarStmt
	// Skipped are the entries _ of a positional form, val (_, b) = e: the
	// checker checks their componentN() calls, as kotlinc resolves them,
	// but they declare nothing and code doesn't make the calls.
	Skipped []*VarStmt
}

// DestructForm is how a destructuring declaration in a form of Kotlin
// 2.5, kotlinc's LanguageFeature NameBasedDestructuring, is written: in
// square brackets, val [a, b] = e and [val a, var b] = e, which call
// componentN() as val (a, b) = e does, or in the full form, whose
// entries are declared with val or var, (val a, var b = p) = e, which
// reads the properties the entries name.
type DestructForm struct {
	// Bracket is the position of the [ of a form in square brackets; its
	// Line is 0 in parentheses.
	Bracket Pos
	// Full is set when the entries are declared with val or var.
	Full bool
	// Short is set on the short form in parentheses, (a, b), whose
	// entries read the properties they name where kotlinc's experimental
	// EnableNameBasedDestructuringShortForm is on, and call componentN()
	// otherwise. The parser keeps the short form only where an entry
	// renames a property, (x = p), or where an entry is quoted, (`_`, b)
	// (see DestructEntry.Quoted); the checker sets it where the feature
	// makes the form name-based, and drops it where it doesn't.
	Short bool
	// Value is set by the checker on the short form in parentheses that
	// destructures a full value class (FullValueClasses), which is
	// name-based whatever the features of name-based destructuring.
	Value   bool
	Entries []DestructEntry
}

// DestructEntry is an entry of a destructuring declaration (see
// DestructForm).
type DestructEntry struct {
	P   Pos  // the name's position
	Kw  Pos  // in the full form, the position of val or var
	Var bool // in the full form, declared with var
	// Prop is the property that an entry of the name-based form reads,
	// the one it renames, (val a = p), and PropP its position. Prop is ""
	// where the entry isn't renamed: it reads the property it names.
	Prop  string
	PropP Pos
	// Eq is the position of the = of an entry that renames a property.
	Eq Pos
	// Quoted is set on a name written in backticks: `_` is a name, which
	// the entry declares, _ isn't.
	Quoted bool
}

// Unnamed reports whether the i-th of names, the entries of a
// destructuring declaration written in form f, is _ not in backticks,
// which declares nothing.
func (f *DestructForm) Unnamed(names []string, i int) bool {
	return names[i] == "_" && (f == nil || i >= len(f.Entries) || !f.Entries[i].Quoted)
}

// NameBased reports whether f is a name-based form, (val a, val b) = e,
// or the short form where it is name-based, (a, b) = e.
func (f *DestructForm) NameBased() bool {
	return f != nil && (f.Full || f.Short) && f.Bracket.Line == 0
}

// Positional reports whether f is a form in square brackets.
func (f *DestructForm) Positional() bool {
	return f != nil && f.Bracket.Line != 0
}

func (*Destructure) stmtNode()    {}
func (*Block) stmtNode()          {}
func (*ExprStmt) stmtNode()       {}
func (*VarStmt) stmtNode()        {}
func (*Assign) stmtNode()         {}
func (*While) stmtNode()          {}
func (*For) stmtNode()            {}
func (*LocalFun) stmtNode()       {}
func (*LocalClass) stmtNode()     {}
func (*LocalTypeAlias) stmtNode() {}

// Expressions.

// StartPos returns the position of an expression's first token, as far as
// the tree tells: the receiver of a call chain, or the left operand of a
// binary expression. It is x.Pos() for most expressions.
func StartPos(x Expr) Pos {
	p := x.Pos()
	var first Expr
	switch x := x.(type) {
	case *Call:
		first = x.Fun
	case *Member:
		first = x.X
	case *Binary:
		first = x.X
	case *Index:
		first = x.X
	case *NotNull:
		first = x.X
	case *As:
		first = x.X
	case *Is:
		first = x.X
	case *Unary:
		if !x.Prefix {
			first = x.X
		}
	}
	if first != nil {
		if q := StartPos(first); q.Line > 0 && (p.Line == 0 || q.Line < p.Line || q.Line == p.Line && q.Col < p.Col) {
			return q
		}
	}
	return p
}

type Expr interface {
	Pos() Pos
	Type() types.Type
	SetType(types.Type)
}

type exprBase struct {
	P Pos
	T types.Type
	// Paren is set on a safe call, or an index of one, written in
	// parentheses, which end its chain: (a?.b)[i] indexes a nullable
	// value, where a?.b[i] is a?.b?.get(i). See Parenthesized.
	Paren bool
	// LabelP is where a label that nothing can jump to starts, l@ in
	// l@ x = 1, which kotlinc reports on an assignment's target
	// (WRAPPED_LHS_IN_ASSIGNMENT_WARNING); zero if there is none.
	LabelP Pos
	// InParens is set on any expression written in parentheses, (x),
	// which kotlinc reports on an assignment's target too. See
	// Parenthesized and InParens.
	InParens bool
}

// InParens reports whether x is written in parentheses (see
// exprBase.InParens).
func InParens(x Expr) bool {
	if p, ok := x.(interface{ inParens() bool }); ok {
		return p.inParens()
	}
	return false
}

func (e *exprBase) inParens() bool  { return e.InParens }
func (e *exprBase) base() *exprBase { return e }

// ClearInParens marks the expression as not written in parentheses, as
// the selector of a.(b) in a tree recovered from a syntax error.
func (e *exprBase) ClearInParens() { e.InParens = false }

// SetLabelPos records that x is written after a label at p that has no
// effect, l@ x (see exprBase.LabelP).
func SetLabelPos(x Expr, p Pos) {
	if l, ok := x.(interface{ setLabelPos(Pos) }); ok {
		l.setLabelPos(p)
	}
}

// LabelPos returns where the label that x is written after starts, or
// the zero Pos.
func LabelPos(x Expr) Pos {
	if l, ok := x.(interface{ labelPos() Pos }); ok {
		return l.labelPos()
	}
	return Pos{}
}

func (e *exprBase) setLabelPos(p Pos) { e.LabelP = p }
func (e *exprBase) labelPos() Pos     { return e.LabelP }

func (e *exprBase) Pos() Pos             { return e.P }
func (e *exprBase) Type() types.Type     { return e.T }
func (e *exprBase) SetType(t types.Type) { e.T = t }

type Ident struct {
	exprBase
	Name string
	Sym  *types.VarSym
	// Underscore is set on a _ without back-ticks that a call with type
	// arguments calls, _<T>(), which the parser doesn't report: the
	// CHECK_TYPE helper of kotlinc's tests is a function of that name.
	// The checker reports it where it calls a constructor.
	Underscore bool
	// Grouped is set on an identifier written in parentheses: (a)() calls
	// invoke on the value of a, not a function a.
	Grouped bool
	// Implicit is set on a class qualifier, or an object, the checker
	// supplies for an unqualified use of a static member or of an
	// object's, x() for C.x() or Companion.x(): no name is written there.
	Implicit bool
	// Getter is set for a property inherited from a Java or Kotlin class,
	// read through this: message in a subclass of Exception.
	Getter *types.FunSym
	// Cast is set when a smart cast changes the variable's class, not only
	// its nullability: the value read needs a cast to T.
	Cast bool
	// Member is set for a member of this that is only visible through a
	// smart cast of this, or of an object in scope (a companion): the
	// identifier is that member access.
	Member *Member
	// CSR is set when context-sensitive resolution resolved the identifier
	// to Member, a member of the expected type's companion object.
	CSR bool
	// Object is set when the identifier names an object, or a class's
	// companion object, used as a value.
	Object *types.ClassSym
	// Unit is set when the identifier is the Unit object, or a local of
	// type Unit, which has no storage.
	Unit bool
	// Call is set on the read or the assignment of a property with
	// context parameters: the call of its getter or setter, which the
	// checker writes and which is evaluated instead.
	Call *Call
}

type This struct {
	exprBase
	Label string // A in this@A: a class, or a lambda with a receiver
	Cast  bool   // a smart cast changes the class of this: see Ident.Cast
	// Recv is set by the checker on this of a lambda with a receiver: the
	// local that holds the receiver.
	Recv *types.VarSym
	// Class is set on a this the checker writes for the instance of the
	// class the code is in, which lambdas' receivers don't hide.
	Class bool
	// Implicit is set on a this the checker writes for an implicit
	// receiver or context argument.
	Implicit bool
	// Obj is set by the checker on a this in a class's header that is
	// an object: a companion's, or an enclosing object's.
	Obj *types.ClassSym
}

// Super is super, or super<I>, as the receiver of a member access or call,
// and with a label, super@Outer, an outer class's.
type Super struct {
	exprBase
	Iface *TypeRef // I in super<I>, or nil
	Label string   // Outer in super@Outer, or ""
	// BadIface is set on super<> whose type recovery from a syntax
	// error couldn't read, a supertype with no members to K2.
	BadIface bool
	Cls      *types.ClassSym // the supertype the member is looked up in
	// Outer is set by the checker on a super of an outer class: this@Outer,
	// on which the outer class's accessor of the supertype's member is
	// called.
	Outer *This
}

type IntLit struct {
	exprBase
	Val  int64 // an unsigned literal's bits
	Long bool  // L suffix, or too large for Int (UInt for an unsigned one)
	// Unsigned is set on an unsigned literal, 1u or 1uL.
	Unsigned bool
}

type DoubleLit struct {
	exprBase
	Val float64
}

// FloatLit is a Float literal: 1f, 2.5F.
type FloatLit struct {
	exprBase
	Val float32
}

// CharLit is a Char literal: 'a', '\n', '\u0041'.
type CharLit struct {
	exprBase
	Val rune // a UTF-16 code unit
	// Invalid is set on a literal that is a syntax error, an empty one or
	// one of two characters: kotlinc's is an error expression, which fits
	// any type.
	Invalid bool
}

// Implies is a contract's returns(value) implies (p != null) or (p is T)
// effect: Returns is 1 for returns(true), 0 for returns(false), -1 for
// returns(), 2 for returnsNotNull() and 3 for returns(null); Param names the parameter, "this" the extension receiver;
// Is is T, or nil for p != null.
type Implies struct {
	Returns int
	Param   string
	Is      *TypeRef
	Holds   bool // implies (p): p, a Boolean, is true
	Negated bool // with Holds, implies (!p): p is false
	Null    bool // implies (p == null)
	Not     bool // with Is: implies (p !is T)
	// Or, if not empty, makes the effect a disjunction, implies (a ||
	// b): one of its alternatives, each with this Returns, a condition
	// or a conjunction (And), holds; the other fields are unset.
	Or []Implies
	// And, if not empty, makes the effect a conjunction, an
	// alternative of an Or, (a && b) || c: all of its conditions, each
	// with this Returns, hold; the other fields are unset (Param is
	// -2). Its parts may be disjunctions in turn.
	And []Implies
}

// HoldsIn is a contract's cond holdsIn Lambda effect: the conditions,
// all of which hold in the lambda the function takes as its parameter
// Lambda, are those of Implies, without Returns.
type HoldsIn struct {
	Lambda string
	Conds  []Implies
}

// CallsEffect is a contract's callsInPlace(Param, InvocationKind.Kind)
// effect, written at P: Kind is AT_MOST_ONCE, EXACTLY_ONCE,
// AT_LEAST_ONCE or UNKNOWN, which is also the kind without an argument.
type CallsEffect struct {
	P     Pos
	Param string
	Kind  string
}

type BoolLit struct {
	exprBase
	Val bool
}

type NullLit struct {
	exprBase
}

// ObjectExpr is an object expression, object : I { ... }: an instance of
// an anonymous class, Decl.
type ObjectExpr struct {
	exprBase
	Decl *ClassDecl
	// TypeParams are those of object<T> { }, an error: kotlinc checks
	// their bounds, and no code sees them.
	TypeParams []*TypeParam
}

// PropRef is the KProperty of a delegated property, which its delegate's
// getValue and setValue take. The checker fills in where it is: kotlinc
// keeps a class's in a static array, $$delegatedProperties.
type PropRef struct {
	exprBase
	Name    string
	Mutable bool
	Recv    bool // a class's property, whose KProperty takes a receiver
	Ext     bool // an extension property, whose KProperty takes its receiver too
	// Sig is the getter's JVM name and descriptor, getX()I, or <v#N> for
	// the Nth local delegated property of the class or file.
	Sig string
	// Owner is the class with the array, and Index the KProperty's index
	// in it, or -1 when the delegate doesn't use it, so null is passed.
	Owner string
	Index int
}

type TmplPart struct {
	Lit string
	X   Expr // nil for literal parts
}

type StringLit struct {
	exprBase
	Parts []TmplPart
	// Prefix is the number of $ of its interpolation prefix ($$"..."), 0
	// if it has none, and Src its source after the prefix, quotes
	// included, which escapes ("\$") make differ from Parts.
	Prefix int
	Src    string
}

// redundantPrefix matches what looks like an interpolation in a string
// literal's source: kotlinc's RedundantInterpolationPrefixCheckerLiteral.
var redundantPrefix = regexp.MustCompile("(\\$+)(\\w|\\{|`[^`])")

// RedundantPrefix reports whether the literal's interpolation prefix is
// redundant, as kotlinc's experimental REDUNDANT_INTERPOLATION_PREFIX
// warning says: a single $, or a longer prefix of a literal without
// template entries none of whose text looks like one.
func (s *StringLit) RedundantPrefix() bool {
	entries := slices.ContainsFunc(s.Parts, func(p TmplPart) bool { return p.X != nil })
	return RedundantPrefixOf(s.Prefix, entries, s.Src)
}

// RedundantPrefixOf is RedundantPrefix of a string literal with an
// interpolation prefix of prefix $, whose source after it is src, and
// which has template entries if entries.
func RedundantPrefixOf(prefix int, entries bool, src string) bool {
	switch {
	case prefix == 1:
		return true
	case prefix == 0 || entries:
		return false
	}
	return !redundantPrefix.MatchString(src)
}

type Unary struct {
	exprBase
	Op Kind // MINUS, PLUS, NOT, INC, DEC
	X  Expr
	// Prefix is set on ++x and --x, whose value is the new one; x++ and
	// x-- have the old one.
	Prefix bool
	// Call is the operator call that -x, +x or !x is on other types than
	// numbers and Boolean: x.unaryMinus(), x.unaryPlus(), x.not().
	Call *Call
	// Stmts replace x++ or x-- on other types than numbers and Char, as
	// the checker rewrites it: x = x.inc(). As a value, they end with an
	// ExprStmt of the value.
	Stmts []Stmt
}

type Binary struct {
	exprBase
	Op     Kind
	X, Y   Expr
	Paren  bool       // written in parentheses: (a + b)
	OpType types.Type // operand type for arithmetic and comparisons
	// Call is the operator call of an arithmetic operator or a comparison
	// on other types than the built-in ones: x.plus(y), x.compareTo(y),
	// whose result is compared with 0; or of in: y.contains(x).
	Call *Call
	// Groups is set by the checker on &&, || and ?: in composable code
	// whose right side calls composables: it runs in a replace group, and
	// the code that skips it in an empty one.
	Groups bool
}

// ClassLit is a class literal: X::class, or x::class for the class of a
// value. Generic class names come with type arguments in Type
// (List<*>::class, in Ref); otherwise X holds the left side as parsed, a name or
// a value, and the checker decides which.
type ClassLit struct {
	exprBase
	X   Expr
	Ref *TypeRef

	// Set by the checker.
	Class types.Type // the class named, or the static type of the value
	Bound bool       // x::class: the value's run-time class
	Java  bool       // the java.lang.Class itself, for X::class.java
}

// Checked is an expression that the checker already checked, used again
// by a rewrite, as the receiver of an operator call: its type is X's, and
// it is generated as X.
type Checked struct {
	exprBase
	X Expr
	// SAM is set on a function value converted to a fun interface, T:
	// collect(handler) for a FlowCollector. It is the interface's method.
	SAM *types.FunSym
	// Delegate is set on the delegate of a class delegation, read in the
	// body of a delegated composable member (see Delegated.Fun): it is
	// generated as the read of its field, and X is this.
	Delegate *SuperType
}

type Member struct {
	exprBase
	X    Expr
	Name string
	Safe bool
	// ErrorSafe is set on an error-safe access, x|.f (rich errors): on
	// a receiver of a union type, f is of its value's type, and the
	// access's type is f's with the union's errors.
	ErrorSafe bool
	Prop      *types.VarSym
	Builtin   types.Builtin
	// Written is set by the parser on x.f and x?.f as written, outside
	// parentheses: a property of an explicit receiver, x.f() for an f:
	// B.() -> Unit, isn't invoked with an implicit B, as (x.f)() is. The
	// checker's own member accesses, this.f() for f(), don't have it.
	Written bool
	// Dot is the position of the . or ?. of x.f as written.
	Dot Pos
	// Grouped is set on x.f written in parentheses: (x.f)() calls invoke
	// on the value of x.f, not a function f.
	Grouped bool
	// Groups is set by the checker on a safe call in composable code that
	// calls composables: the call runs in a replace group, and a null
	// receiver's path in an empty one.
	Groups bool
	// SelNonNull is set by the checker on a safe access whose selector's
	// own type, before the safe access makes it nullable, isn't.
	SelNonNull bool
	// Nothing is set by the checker on a safe call that, on a non-null
	// receiver, is of type Nothing: a generic one, which may return, as
	// x?.f() for a T := Nothing.
	Nothing bool
	// SafeT is set by the checker on a safe call: its type on a receiver
	// that isn't null, before ?. makes it nullable. A safe call's index,
	// a?.b[i], is of the chain only if it is not nullable.
	SafeT types.Type
	// Object is set when the member access names an object, or a class's
	// companion object, used as a value: Outer.Companion, a.b.Obj.
	Object *types.ClassSym

	// Java members.
	Static *types.ClassSym // X names this class (Math in Math.max) and is not evaluated
	// EvalX is set on a static field read on an object's value with
	// effects, (if (c) A else B).CONST: X is evaluated and dropped.
	EvalX  bool
	Field  *types.VarSym // static field
	Getter *types.FunSym // getX() seen as property x
	Setter *types.FunSym // setX(v), if the property is assigned
	// Entries is set on E.entries of an enum E without getEntries(), a
	// Java enum's: Getter is E.values(), whose array enumEntries makes
	// the list.
	Entries bool

	// Dispatch is set on a call of an extension declared in an object,
	// or the read of such an extension property: the object is the
	// extension's dispatch receiver. DispatchThis is set where it is an
	// implicit receiver, a lambda's. Otherwise this is.
	Dispatch     *types.ClassSym
	DispatchThis *This
	// Cast is set when a smart cast of the property changes its class, as
	// Ident.Cast.
	Cast bool
	// Reified are the type arguments of a read of an extension property
	// with reified type parameters, whose getter it copies, as
	// Call.Reified.
	Reified []types.Type
	// Call is set on the read or the assignment of a property with
	// context parameters, as Ident.Call.
	Call *Call
}

// Index is x[i]. It calls the operator get, or set when it is assigned.
type Index struct {
	exprBase
	X    Expr
	Args []Expr
	Call *Call // x.get(args), or x.set(args, value) for an assignment
}

// Explain is what a call that the power-assert plugin gives a message
// keeps the values of: that of the expression, or
// *WhenCond, At i goes to the i-th
// element of the array Var, and the N+i-th tells that it was evaluated.
type Explain struct {
	Var *types.VarSym
	N   int
	At  map[any]int
}

type Call struct {
	exprBase
	Fun      Expr       // *Ident or *Member, or any expression if Invoke
	TypeArgs []*TypeArg // explicit type arguments: f<Int>(x); a trailing lambda is the last of Args
	Args     []Expr
	Sym      *types.FunSym
	Ctor     *types.ClassSym // constructor call
	Builtin  types.Builtin
	Invoke   bool // Fun is a value of function type, and Sym its invoke
	SAM      bool // Runnable { ... }: the value is the lambda argument
	Infix    bool // a f b, which is a.f(b)
	Literal  bool // [a, b], a collection literal, which is arrayOf(a, b)
	// CL is set by the checker on a collection literal it resolves as
	// one (CollectionLiterals), in place of Literal: Fun is the call it
	// makes, the expected type's C.of or a stdlib factory, kotlin.
	// collections.listOf, which it builds again each time it checks it.
	CL bool
	// TrailingNL is set on a call whose trailing lambda is on a line
	// after the call's: f()\n{ }.
	TrailingNL bool
	// ModifierForm is set on a call in the form of kotlin.suspend's
	// modifier form, which kotlinc's FirSuspendCallChecker looks for: a
	// trailing lambda alone, without parentheses, x.f { }, or an infix
	// call whose right operand is a lambda not in parentheses, x f { }.
	ModifierForm bool
	// Dropped is set by the checker on such a call that takes no lambda
	// there: the lambda, which isn't an argument, and is reported
	// wherever the call is checked.
	Dropped Expr
	Recv    bool // r.(f)(b), which is (f)(r, b): Fun is a value of a function type with a receiver
	// Safe is set on r?.(f)(b), a Recv call only if r isn't null, whose
	// ?. is at SafeDot. The checker rewrites it into Stmts: val t = r;
	// if (t != null) (f)(t, b) else null, ending with an ExprStmt of the
	// value, as kotlinc evaluates f and b only if r isn't null.
	Safe    bool
	SafeDot Pos
	Stmts   []Stmt
	// Explained is set by the checker on a call that the power-assert
	// plugin gives a message: the call as it was, where Stmts end with the
	// one made instead, on which Explain is set.
	Explained *Call
	Explain   *Explain
	// Outer is set by the checker on a call of an inner class's
	// constructor: the instance of the outer class it is in, which the
	// constructor takes first.
	Outer Expr
	// Tail is set by the checker on a tailrec function's call of itself
	// in tail position, which jumps back to the start of its body.
	Tail bool
	// CastFrom is set by the checker on a call whose result, of that
	// type, is cast to T: that of a member of a value of several types,
	// each of which declares it with another result.
	CastFrom types.Type
	Operator bool // a call that an operator makes: Sym must be operator
	// Group is set by the checker on a call in composable code of an
	// inline function that isn't composable, whose inlined lambda calls
	// composables, as on a loop (see While.Group).
	Group bool
	// Ungrouped is set on such a call that the checker writes for code
	// a compiler plugin generates without one, which never gets a group.
	Ungrouped bool
	// Elements is set by the checker on an instance of an annotation of
	// the class path or the program's Java sources, A(x): the parameters
	// of the Java annotations in its default values, which codegen
	// creates instances of.
	Elements types.Elements
	// ArgMap gives the parameter of Sym each argument is passed to, if
	// that is not the one at its position: with varargs, omitted default
	// arguments or a trailing lambda.
	ArgMap []int
	// Reified are the type arguments of a call of the program's inline
	// function with reified type parameters, set by the checker.
	Reified []types.Type
	// ContractTypes are the type arguments of a call of a function
	// without reified type parameters whose contract checks an argument
	// against a type that names them, set by the checker: T of
	// returns(true) implies (value is T).
	ContractTypes []types.Type
	// Vararg is the type of the array a vararg parameter's arguments are
	// passed in, with the call's type arguments: Array<out Int> for
	// listOf(1, 2), whose parameter is vararg elements: T.
	Vararg types.Type
	// Names are the names of named arguments, name = value, by position:
	// "" for a positional argument. It is nil without named arguments, and
	// may be shorter than Args.
	Names []string
	// Ctx is set by the checker on a call of a function with context
	// parameters: the context arguments, implicit values the call passes
	// first, before the receiver.
	Ctx []Expr
	// CtxAt is set where some context arguments are passed by name, f(v,
	// c = x) (ExplicitContextArguments), which are then in Ctx and not in
	// Args: for each, its index among the arguments as written, or -1 for
	// one that is implicit. The arguments are evaluated in the order
	// written, after the receiver.
	CtxAt []int
	// RefArgs is set by the checker on the call a callable reference's
	// lambda makes: the types of its arguments, the reference's
	// parameters, which go to the callee's as Kotlin adapts a reference
	// (see refNames).
	RefArgs []types.Type
	// FromRef is set by the checker on the call a callable reference's
	// lambda makes.
	FromRef bool
	// RefNameP is set with FromRef: where the reference's name is
	// written, ::f, at which kotlinc reports some errors of its call.
	RefNameP Pos
	// Value is set by the checker on a call that a compiler plugin
	// replaces with an expression, which is generated instead: the
	// serialization plugin's serializer<T>() of a known T.
	Value Expr
	// Serializers are set by the checker on a call of an inline function
	// with reified type parameters, by their names: the serializers of
	// their type arguments, which serializer<T>() in its copy becomes, as
	// the serialization plugin replaces it.
	Serializers map[string]Expr
	trailing    bool // has a trailing lambda, or passes the last argument last
}

// Trailing reports whether the last argument is passed to the last
// parameter: a lambda after the parentheses, or the value of an indexed
// assignment's call of set (see PassLast).
func (c *Call) Trailing() bool { return c.trailing }

// DropTrailing removes the call's trailing lambda (see Call.Dropped).
func (c *Call) DropTrailing() {
	c.Dropped, c.Args, c.trailing = c.Args[len(c.Args)-1], c.Args[:len(c.Args)-1], false
}

// PassLast makes the last argument go to the last parameter, as an
// indexed assignment's value goes to set's: a[i] = v passes v after the
// indexes, with the default values or a vararg between, as a trailing
// lambda.
func (c *Call) PassLast() { c.trailing = true }

// AssertArgs splits the arguments of require, check, requireNotNull or
// checkNotNull into the checked ones and the lazy message, a () -> Any
// passed second or as a trailing lambda, or nil.
func AssertArgs(c *Call) (args []Expr, msg Expr) {
	args = c.Args
	if c.trailing || len(args) == 2 {
		return args[:len(args)-1], args[len(args)-1]
	}
	return args, nil
}

// Name returns the name of argument i if it is a named argument, or "".
func (c *Call) Name(i int) string {
	if i < len(c.Names) {
		return c.Names[i]
	}
	return ""
}

// LambdaParam is a lambda's parameter: x, x: Int, or _, or a
// destructuring declaration, (a, b). The checker names a destructured
// parameter and declares its components at the start of the body.
type LambdaParam struct {
	P    Pos
	Name string
	// Quoted is set on a name written in backticks: `_` is a name, which
	// _ isn't.
	Quoted bool
	Names  []string      // the names of a destructured parameter's components
	NamesP []Pos         // and their positions
	Types  []*TypeRef    // and their types, nil where omitted
	Form   *DestructForm // see Destructure.Form
	// EntryAnnotations are the annotations of a destructured parameter's
	// components, { [@A a, b] -> }, as Destructure.Annotations.
	EntryAnnotations [][]Annotation
	Type             *TypeRef // nil: from the expected type
	Sym              *types.VarSym
	// Mods are the modifiers written on an anonymous function's
	// parameter, which ignores them: fun (vararg x: Int) {}, and
	// Annotations its annotations, whose @Suppress the checker reads.
	Mods        []Mod
	Annotations []Annotation
}

// Lambda is a lambda literal: { x, y -> body } or { body }.
type Lambda struct {
	exprBase
	Params []*LambdaParam
	Arrow  bool // -> was written, so Params are all there are (no `it`)
	// NoArrow is set, with Arrow, on a lambda whose -> a syntax error
	// left out, { a, b }: as FIR, it has its parameters, but their
	// number isn't checked against the expected type's.
	NoArrow bool
	Body    *Block
	Label   string // its label, lit@{ }, or the name of the function it is passed to, for return@label
	// SuspendMod is set on a lambda written with the suspend modifier,
	// suspend { x: Int -> x }, a suspend lambda whatever its expected type.
	SuspendMod bool

	// Set by the checker.
	// Ctx are the context parameters of a lambda whose expected type is
	// a context function type: its first parameters, before a receiver.
	Ctx      []*types.VarSym
	Recv     *types.VarSym   // the receiver of a lambda with a receiver, its first parameter
	It       *types.VarSym   // the implicit parameter
	Ret      types.Type      // the body's result type, as the function type sees it
	Captures []*types.VarSym // locals and parameters of enclosing functions it uses
	This     bool            // it uses the enclosing class's this
	// ThisAt is the number of the captures it used before it first used
	// this: where the method of a lambda created with invokedynamic
	// takes this among them, as kotlinc's, in the order of first use.
	ThisAt int
	// Outer is set on the frame of an object expression's class: the
	// capture that stands for the enclosing class's this.
	Outer   *types.VarSym
	SAM     *types.FunSym // the Java interface method it implements, if converted; T is then the interface
	Suspend bool          // a suspend lambda: its expected type is a suspend function type
	Class   string        // the class of a suspend lambda that isn't inlined
	// SerialClass is set on a lambda annotated @JvmSerializableLambda:
	// the name of its class, which extends kotlin.jvm.internal.Lambda,
	// Serializable, as kotlinc's. It is also set on one converted to a
	// fun interface that has bodies in DefaultImpls classes, whose class
	// has the methods that call them (see types.ClassSym.SAMImpls).
	SerialClass string
	// Inline is set on a lambda passed to an inline function that
	// invokes it: its body is generated where the function's inlined body
	// invokes it, and it has no object, method or captures.
	Inline bool
	// Crossinline is set on an inlined lambda passed for a crossinline
	// parameter, whose body isn't the code around the call's: Compose's
	// plugin doesn't remember lambdas in it.
	Crossinline bool
	// Copied is set on an inlined lambda passed for a parameter that
	// FunDecl.CopiedNested marks: its body may be generated in the code
	// of a nested lambda or object of the copy, so its Captures and This
	// are recorded as a lambda object's are, and the vars it captures
	// are shared.
	Copied bool
	// Template is set by the checker, with Inline and Copied, on a lambda
	// passed for a parameter of a library's inline function that the
	// function passes to the constructor of a lambda or object of its
	// own, which the copy regenerates with the lambda inlined in its
	// methods (see inline.Regen).
	Template bool
	// Marked is set by the checker on a composable lambda that a return
	// from the lambda of an inline composable returns from (see
	// Jump.ToMarker): its body takes the Composer's marker first.
	Marked bool
	// InlineArg is set on a lambda passed for a parameter of an inline
	// function that isn't noinline, inlined or not: Compose's plugin
	// doesn't keep it in a ComposableSingletons class.
	InlineArg bool
	// Once is set by the checker on a lambda passed to a function that
	// calls it exactly once, as its contract says: the vars it assigns
	// keep their narrowing at its start.
	Once bool
	// AtMostOnce is set by the checker on a lambda passed to a function
	// that calls it at most once, callsInPlace(f, AT_MOST_ONCE): like
	// Once, the vars it assigns keep their narrowing at its start.
	AtMostOnce bool
	// AtLeastOnce is set by the checker on a lambda passed to a function
	// that calls it at least once, callsInPlace(f, AT_LEAST_ONCE).
	AtLeastOnce bool
	// InPlace is set by the checker on a lambda passed to a function
	// whose contract says it calls it in place, any number of times.
	InPlace bool
	// Ref is set on a callable reference, which is parsed as a lambda: the
	// checker gives it parameters and a body that calls the function, or
	// reads the property, it names.
	Ref *CallableRef
	// KProp is set on a reference to a property: its object is a
	// KProperty, whose get is the lambda. Its type may be a function
	// type, which a KProperty implements: val f: (C) -> Int = C::p.
	KProp *KProp
	// KFun is set on a reference to a function whose expected type is
	// kotlin.reflect's KFunctionN: its object is a FunctionReference,
	// which implements the function type and has the function's name.
	// It is the function's call, the body of the lambda. On a reference
	// converted to a fun interface, its object implements the interface
	// and FunctionAdapter, whose function delegate is a FunctionReference;
	// one whose method is suspend, or whose invoke may be a state
	// machine, keeps its Class, without a KFunClass.
	KFun *Call
	// KFunClass is set by the checker with KFun: the name of the
	// reference's class, after the declarations it is in, as kotlinc
	// names it.
	KFunClass string
	// KFunAdapted is set with KFun on a reference that doesn't call the
	// function as its function type says, an AdaptedFunctionReference:
	// it omits default arguments, passes a vararg's elements, is of a
	// suspend function type or ignores the result. KFunFlags are its
	// flags, as kotlinc's: 2 for the vararg's elements, 4 for the suspend
	// function type, whose continuation invoke ignores, 8 for the ignored
	// result.
	KFunAdapted bool
	KFunFlags   int32
	// Anon is set on an anonymous function, fun (x: Int): Int { ... },
	// with its receiver and return types, if written; AnonUnit on one
	// with a block body and no return type, which returns Unit.
	Anon     bool
	AnonRecv *TypeRef
	AnonRet  *TypeRef
	AnonUnit bool
	// AnonTParams are the names of an anonymous function's type
	// parameters, an error: kotlinc keeps them in scope of its types and
	// body, as kc does, as error types.
	AnonTParams []string
	// AnonNamed is set on an anonymous function written with a name,
	// fun f() {}, an error: kotlinc's tree has a local function there,
	// in an error expression, whose type is an error.
	AnonNamed bool
	// AnonExpr is set on an anonymous function with an expression body,
	// fun (): Unit = x, whose value isn't coerced to Unit.
	AnonExpr bool
	// AnonCtx are the context parameters of an anonymous function,
	// context(a: A) fun () = a, whose symbols are Ctx's. The checker
	// names a lambda's it makes too, without types: see suspendConverted.
	AnonCtx []*Param
	// AnonMods are the modifier keywords written on an anonymous
	// function, tailrec fun () {}: none applies, as the checker reports.
	AnonMods []Mod
	// Annotated is set on a lambda annotated @Composable, which is
	// composable whatever its expected type, with -compose.
	Annotated bool
	// DontMemoize is set on a lambda annotated @DontMemoize, which
	// composable code doesn't remember.
	DontMemoize bool
	// Composable is set by the checker on a composable lambda: its
	// expected type is a composable function type, or it is Annotated.
	Composable bool
	// UnitCoerced is set by the checker on a lambda literal whose body it
	// checked against an expected Unit result, as kotlinc's coercion to
	// Unit: the value of its last statement is dropped.
	UnitCoerced bool
}

// CallableRef is a callable reference: ::f, C::m, x::m, ::C, or the same
// with a generic class name, Box<*>::get.
type CallableRef struct {
	X     Expr     // the left side as parsed, a class name or a value; nil for ::f
	Type  *TypeRef // the left side when it has type arguments
	Name  string
	NameP Pos // where Name is written
	// Shown is set on a reference whose value power-assert shows, which is
	// then evaluated even where its name is all that is read.
	Shown bool

	// Set by the checker.
	Bound     *types.VarSym // a local holding a bound receiver, x in x::m
	BoundExpr Expr          // the value it is initialized with, evaluated once
	// Implied is set where X isn't written: the this of ::p, a property
	// of an implicit receiver, checked against a function type.
	Implied bool
	// Recv is the type X or Type names, of an unbound reference.
	Recv types.Type
	// Lib is set with Lambda.KFun where the function is one of the
	// standard library's that the compiler builds in.
	Lib *types.LibFun
	// Prop is the property a reference checked against a function type
	// names, if its object can be a KProperty: see Lambda.KProp.
	Prop *KProp
}

// KProp is the property a property reference names, and how its
// KProperty object sets it.
type KProp struct {
	Prop   *types.VarSym // a class's or top-level property
	Getter *types.FunSym // or the getter of an extension property, or of a class path class's property
	// Bound is set on a reference with a receiver, x::p, which is the
	// lambda's capture Ref.Bound.
	Bound bool
	// Set is set on a var's: the lambda { p0, v -> p0.p = v } for C::p,
	// { v -> x.p = v } for x::p and ::p.
	Set *Lambda
	// Captured is set on a var's whose receiver projects a type parameter
	// that its type mentions, Klass<*>::p of a var p: Generic<T>, whose
	// set kotlinc warns may throw (MUTABLE_PROPERTY_WITH_CAPTURED_TYPE).
	Captured bool
}

// ParamSyms returns the lambda's parameters, including its context
// parameters and a receiver, which come first, and an implicit it.
func (l *Lambda) ParamSyms() []*types.VarSym {
	syms := l.Ctx[:len(l.Ctx):len(l.Ctx)]
	if l.Recv != nil {
		syms = append(syms, l.Recv)
	}
	if l.It != nil {
		return append(syms, l.It)
	}
	for _, p := range l.Params {
		syms = append(syms, p.Sym)
	}
	return syms
}

// RefName returns the name of the callable that reference l, checked,
// names: <init> for a constructor's, ::Foo.
func (l *Lambda) RefName() string {
	if n := len(l.Body.Stmts); n > 0 {
		if es, ok := l.Body.Stmts[n-1].(*ExprStmt); ok {
			if call, ok := es.X.(*Call); ok && call.Ctor != nil {
				return "<init>"
			}
		}
	}
	return l.Ref.Name
}

// ComposableRef reports whether l is a reference to a composable function
// whose type is a composable function type: as with kotlinc's plugin, a
// FunctionReference whose invoke calls the function with the Composer it
// gets, and the change flags of its parameters, which a composable
// remembers as it does other lambdas.
func (l *Lambda) ComposableRef() bool {
	return l.Composable && l.Ref != nil && l.KFun != nil
}

// Singleton reports whether the composable lambda l is one that Compose
// creates once, in its file's ComposableSingletons class, as kotlinc's
// plugin does: one that returns Unit, isn't an inline function's lambda
// and captures nothing, as the checker found, nor calls a local function,
// or creates an instance of a local class, declared outside it, which the
// plugin counts as captures.
func (l *Lambda) Singleton() bool {
	if !l.Composable || l.ComposableRef() || l.Ret.K != types.Unit || l.Ret.N || l.Inline || l.InlineArg || l.SAM != nil || l.KProp != nil || l.This || len(l.Captures) > 0 {
		return false
	}
	inner := map[any]bool{}
	Inspect(l.Body, func(n any) bool {
		switch n := n.(type) {
		case *LocalFun:
			inner[n] = true
		case *LocalClass:
			inner[n.Decl] = true
		}
		return true
	})
	outer := false
	Inspect(l.Body, func(n any) bool {
		if c, ok := n.(*Call); ok {
			if c.Sym != nil {
				if lf, ok := c.Sym.Decl.(*LocalFun); ok && !inner[lf] {
					outer = true
				}
			}
			if cls := c.Ctor; cls != nil && cls.Local && !inner[cls.Decl] {
				outer = true
			}
		}
		return !outer
	})
	return !outer
}

type NotNull struct {
	exprBase
	X Expr
}

// Spread is *xs, an array passed to a vararg parameter. It is only parsed
// as a call argument.
type Spread struct {
	exprBase
	X Expr
}

type If struct {
	exprBase
	Cond       Expr
	Then, Else *Block // Else may be nil
	// Groups is set by the checker on an if in composable code whose
	// branches call composables: each runs in a replace group of its own,
	// a missing else in an empty one.
	Groups bool
}

type WhenCond struct {
	X      Expr       // nil for is and !is
	In     bool       // `in X`
	NotIn  bool       // `!in X`
	Call   *Call      // X.contains(subject), for in X when X isn't a range
	OpType types.Type // comparison type for subject == X
	// SubjType is the type subject == X takes the subject as, if not the
	// subject's own: a number it was smart cast to by the branches before.
	SubjType types.Type

	// is T, !is T.
	Is, NotIs bool
	P         Pos
	Type      *TypeRef
	Target    types.Type // T, resolved
	// Confusing is set on a condition a && b not in parentheses of a when
	// with a subject, which the checker reports by the subject's type:
	// CONFUSING_BRANCH_CONDITION_ERROR, or WRONG_CONDITION_SUGGEST_GUARD.
	Confusing bool
}

type WhenBranch struct {
	P     Pos
	Conds []WhenCond
	Else  bool
	// Guard is a branch's guard condition, cond if guard -> body, which
	// must hold too, with the smart casts of the conditions.
	Guard Expr
	Body  *Block
}

type When struct {
	exprBase
	Subject Expr   // may be nil
	SubjVar string // x in when (val x = e)
	// SubjVarP is the position of SubjVar, and SubjUnnamed is set when it
	// is _, not in backticks: when (val _ = e).
	SubjVarP    Pos
	SubjUnnamed bool
	SubjType    *TypeRef // its declared type, if any
	Branches    []*WhenBranch
	SubjSym     *types.VarSym // the local holding the subject: x, or a temp
	// NoMatch is the exception class that a when used as a value throws if
	// no branch matches, when it is exhaustive without an else branch.
	NoMatch string
	// Soft is set by the checker on a when without else that ends a
	// lambda: it is the lambda's value if it is exhaustive, and else a
	// statement.
	Soft bool
	// Groups is set as on an If: each branch, and no branch matching,
	// runs in a replace group of its own.
	Groups bool
}

// Is is x is T, or x !is T.
type Is struct {
	exprBase
	X      Expr
	Ref    *TypeRef // T
	Not    bool
	Target types.Type // T, resolved
}

// As is x as T, or x as? T.
type As struct {
	exprBase
	X      Expr
	Ref    *TypeRef // T
	Safe   bool
	Target types.Type // T, resolved
	// Selectorless is set on the stand-in, as X of no type, for X. with
	// its selector missing, a syntax error: as FIR, it has X's type.
	Selectorless bool
}

// Try is try { } catch (e: E) { } finally { }.
type Try struct {
	exprBase
	Body    *Block
	Catches []*Catch
	Finally *Block // or nil
}

// Catch is a catch block: catch (Name: Type) { Body }.
type Catch struct {
	P           Pos
	Name        string
	Quoted      bool // the name is in backticks: `_` names the exception, _ doesn't
	Type        *TypeRef
	Sym         *types.VarSym
	Body        *Block
	Annotations []Annotation // the parameter's
}

// Jump is return, break, continue or throw; its type is Nothing.
type Jump struct {
	exprBase
	Kind  Kind
	X     Expr   // return value, or the exception thrown
	Label string // return@label, break@label, continue@label
	// LabelKind says, of return@label, what the parser found the label
	// to name around it: the checker reports a label it can't return to
	// by it.
	LabelKind LabelKind
	// Target is the function, declared in the file, that the parser
	// found the return to name: the innermost around a bare return, or
	// the one return@label names. The checker checks the value of a
	// return that can't leave it, from a local function or an object,
	// against its return type, as K2 does.
	Target *FunDecl
	// Lambda is set by the checker on a return from a lambda,
	// return@label: the lambda it leaves.
	Lambda *Lambda
	// Loop is set by the checker on a break or continue: the *While or
	// *For it leaves or continues.
	Loop Stmt
	// ToMarker is set by the checker on a return that leaves the lambda
	// of an inline composable, or of key(): it ends the groups opened
	// since the function or lambda it returns from started, those the
	// inline function opened too, which kc doesn't see, with the
	// Composer's endToMarker and the marker that its body took, as
	// kotlinc's plugin does (see types.FunSym.ComposeMarker,
	// Lambda.Marked).
	ToMarker bool
}

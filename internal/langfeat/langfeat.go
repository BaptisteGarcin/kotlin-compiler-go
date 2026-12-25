// Package langfeat is the language features of Kotlin 2.5 that kc can turn
// on or off, as kotlinc's -XXLanguage:+Name and its experimental features'
// own flags do. kc follows Kotlin 2.5.0's defaults (kotlin25); a Set
// records where a compile departs from them.
package langfeat

import (
	"fmt"
	"slices"
	"strings"
)

// Feature is a language feature kc can turn on or off (see Supported).
type Feature uint8

const (
	// NameBasedDestructuring: destructuring in square brackets, val [a, b]
	// = e, and the full form of name-based destructuring, (val a, val b) =
	// e. On since 2.5.
	NameBasedDestructuring Feature = iota
	// DeprecateNameMismatchInShortDestructuringWithParentheses: warnings of
	// val (a, b) = e whose names aren't the properties' (experimental).
	DeprecateNameMismatchInShortDestructuringWithParentheses
	// EnableNameBasedDestructuringShortForm: val (a, b) = e reads the
	// properties a and b, and val (x = a) = e renames (experimental).
	EnableNameBasedDestructuringShortForm
	// ExplicitContextArguments: a context argument passed by name,
	// needsA(a = A()) (since 2.6).
	ExplicitContextArguments
	// ContextSensitiveResolutionUsingExpectedType: a simple name that
	// resolves to nothing is looked up in the class of its expected type,
	// val c: Color = RED, and a type name of an is or as among the sealed
	// class's nested classes of the subject's type, is Left
	// (experimental).
	ContextSensitiveResolutionUsingExpectedType
	// EagerLambdaAnalysis: of overloads a call's lambda fits, the lambda
	// is checked once, without an expected result, before the most
	// specific is chosen, and the candidates whose result type it doesn't
	// fit are dropped, whether or not they are marked
	// @OverloadResolutionByLambdaReturnType; of those left, one that
	// coerces no lambda's result to Unit, and one that takes Int where
	// another takes Long, is more specific (experimental).
	EagerLambdaAnalysis
	// InferThrowableTypeParameterToUpperBound: a Java method's type
	// parameter bounded by Throwable that only a SAM-converted argument's
	// interface mentions, as E of ThrowableComputable<T, E>, whose method
	// only throws E, is inferred to its bound (experimental).
	InferThrowableTypeParameterToUpperBound
	// CompanionBlocks: companion { ... } in a class declares its static
	// members, C.f() (experimental).
	CompanionBlocks
	// CompanionExtensions: companion fun C.f() declares a static
	// extension of C, called as C.f() (experimental).
	CompanionExtensions
	// CollectionLiterals: [a, b] is an expression, a call of the operator
	// of of its expected type's class, or of a stdlib factory, listOf(a,
	// b) when there is none (experimental).
	CollectionLiterals
	// CollectionLiteralsBasedAnnotationResolution: [a, b] in an
	// annotation's arguments resolves as a collection literal does, its
	// stdlib factory before an operator of (experimental).
	CollectionLiteralsBasedAnnotationResolution
	// StrictEquals: @EqualityBound(X::class) on the parameter of equals
	// bounds the values it can equal: its body sees the parameter as an X,
	// a == b true makes b an X, and comparisons outside the bounds are
	// warned of (experimental, test-only in kotlinc 2.5).
	StrictEquals
	// RichErrors: error classes and objects, error class E, the union
	// types of a value and errors, String | E, and the error-safe call,
	// x|.f() (experimental, test-only: no flag but -XXLanguage).
	RichErrors
	ForbidParenthesizedLhsInAssignments
	// MultiPlatformProjects: expect and actual declarations, and the
	// fragments of a multiplatform module, as kotlinc's -Xmulti-platform
	// (experimental).
	MultiPlatformProjects
	// FullValueClasses: a value class without @JvmInline is a class of
	// any number of properties, compiled to a final class with
	// structural equals, hashCode and toString; value classes can be
	// abstract or sealed, and value object declares a value singleton
	// (experimental).
	FullValueClasses
	// CallableReferencesToContextual: a reference to a function or
	// property with context parameters, ::f, binds the context arguments
	// in scope where it is made, as a call would pass them (experimental).
	CallableReferencesToContextual
	// ProhibitGenericQualifiersOnConstructorCalls: Outer<Int>.Nested(),
	// a nested class's constructor called through a qualifier with type
	// arguments, is an error (on since 2.5).
	ProhibitGenericQualifiersOnConstructorCalls
	// LocalTypeAliases: typealias T = X in a block, and in a local class,
	// which the block's code after it sees (experimental).
	LocalTypeAliases
	// ForbidUselessTypeArgumentsIn26: type arguments that mean nothing,
	// Unit<Int>, C<Int>::class of a typealias, a package's p<Int>.C, are
	// errors rather than warnings (since 2.6, KTLC-390).
	ForbidUselessTypeArgumentsIn26
	// ReportEscapingCapturedVariable: ESCAPING_CAPTURED_VARIABLE of a
	// local var read in a lambda that a function such as Thread's
	// constructor or Executor.execute runs later, and that is assigned
	// while it may run (experimental, test-only in kotlinc 2.5).
	ReportEscapingCapturedVariable
	// DataClassCopyRespectsConstructorVisibility: the copy() of a data
	// class is as visible as its primary constructor, as with
	// @ConsistentCopyVisibility, unless the class is annotated
	// @ExposedCopyVisibility (KT-11914, no version yet).
	DataClassCopyRespectsConstructorVisibility
	// ErrorAboutDataClassCopyVisibilityChange: the warnings that copy()
	// will have the primary constructor's visibility are errors
	// (KT-11914, no version yet).
	ErrorAboutDataClassCopyVisibilityChange
	numFeatures
)

// names are kotlinc's names of the features (LanguageFeature's entries).
var names = [numFeatures]string{
	NameBasedDestructuring: "NameBasedDestructuring",
	DeprecateNameMismatchInShortDestructuringWithParentheses: "DeprecateNameMismatchInShortDestructuringWithParentheses",
	EnableNameBasedDestructuringShortForm:                    "EnableNameBasedDestructuringShortForm",
	ExplicitContextArguments:                                 "ExplicitContextArguments",
	ContextSensitiveResolutionUsingExpectedType:              "ContextSensitiveResolutionUsingExpectedType",
	EagerLambdaAnalysis:                                      "EagerLambdaAnalysis",
	InferThrowableTypeParameterToUpperBound:                  "InferThrowableTypeParameterToUpperBound",
	CompanionBlocks:                                          "CompanionBlocks",
	CompanionExtensions:                                      "CompanionExtensions",
	CollectionLiterals:                                       "CollectionLiterals",
	CollectionLiteralsBasedAnnotationResolution:              "CollectionLiteralsBasedAnnotationResolution",
	StrictEquals:                                             "StrictEquals",
	RichErrors:                                               "RichErrors",
	ForbidParenthesizedLhsInAssignments:                      "ForbidParenthesizedLhsInAssignments",
	MultiPlatformProjects:                                    "MultiPlatformProjects",
	FullValueClasses:                                         "FullValueClasses",
	CallableReferencesToContextual:                           "CallableReferencesToContextual",
	ProhibitGenericQualifiersOnConstructorCalls:              "ProhibitGenericQualifiersOnConstructorCalls",
	LocalTypeAliases:                                         "LocalTypeAliases",
	ForbidUselessTypeArgumentsIn26:                           "ForbidUselessTypeArgumentsIn26",
	ReportEscapingCapturedVariable:                           "ReportEscapingCapturedVariable",
	DataClassCopyRespectsConstructorVisibility:               "DataClassCopyRespectsConstructorVisibility",
	ErrorAboutDataClassCopyVisibilityChange:                  "ErrorAboutDataClassCopyVisibilityChange",
}

// String is kotlinc's name of the feature.
func (f Feature) String() string { return names[f] }

// Default reports whether f is on by default in Kotlin 2.5.
func (f Feature) Default() bool { return Latest.has(kotlin25[names[f]]) }

// Supported returns the feature whose kotlinc name is name, if kc can turn
// it on and off.
func Supported(name string) (Feature, bool) {
	for f, n := range names {
		if n == name {
			return Feature(f), true
		}
	}
	return 0, false
}

// Known reports whether name is a language feature of Kotlin 2.5, and if
// so whether it is on by default.
func Known(name string) (on, ok bool) {
	since, ok := kotlin25[name]
	return Latest.has(since), ok
}

// Set is the state of the features kc can turn on or off: a bit is set for
// each feature not in its default state at the language version, which the
// bits from versionShift on hold, 0 for Latest. The zero Set is Kotlin
// 2.5's defaults.
type Set uint64

const versionShift = 48

// Defaults returns the state of the features by default at language
// version v.
func Defaults(v Version) Set {
	if v.or() == Latest {
		return 0
	}
	return Set(v) << versionShift
}

// Version is the language version the features are of.
func (s Set) Version() Version {
	if v := Version(s >> versionShift); v != 0 {
		return v
	}
	return Latest
}

// byDefault reports whether f is on by default at s's language version.
func (s Set) byDefault(f Feature) bool { return s.Version().has(kotlin25[names[f]]) }

// On reports whether f is on.
func (s Set) On(f Feature) bool { return s.byDefault(f) != (s&(1<<f) != 0) }

// With returns s with f turned on or off.
func (s Set) With(f Feature, on bool) Set {
	if on == s.byDefault(f) {
		return s &^ (1 << f)
	}
	return s | 1<<f
}

// Args collects the command line arguments that set language features,
// in kotlinc's spellings, and the warnings and errors they give.
type Args struct {
	version Version
	// set are the features the flags set, in order, before manual.
	set changes
	// manual are the -XXLanguage values, applied after the other flags as
	// kotlinc applies them.
	manual   []string
	Warnings []string
	Errors   []string
}

// LanguageVersion takes kotlinc's -language-version, v, or "" for the
// default.
func (a *Args) LanguageVersion(v string) {
	if v == "" {
		return
	}
	lv, warning, err := ParseVersion(v)
	if err != nil {
		a.Errors = append(a.Errors, err.Error())
		return
	}
	if warning != "" {
		a.Warnings = append(a.Warnings, warning)
	}
	a.version = lv
}

// changes are features set, in order.
type changes []change

type change struct {
	f  Feature
	on bool
}

// With returns cs with f turned on or off after them.
func (cs changes) With(f Feature, on bool) changes { return append(cs, change{f, on}) }

// Turn turns the feature kotlinc names name on or off, as the option
// kotlinc has for it.
func (a *Args) Turn(name string, on bool) {
	if f, ok := Supported(name); ok {
		a.set = a.set.With(f, on)
	} else if def, _ := Known(name); def != on {
		a.Errors = append(a.Errors, fmt.Sprintf("kc doesn't support turning the language feature %s %s", name, onOff(on)))
	}
}

// XXLanguage takes the value of -XXLanguage:, +Name or -Name.
func (a *Args) XXLanguage(v string) { a.manual = append(a.manual, v) }

// NameBasedDestructuringMode takes kotlinc's
// -Xname-based-destructuring=mode, which sets three features
// (CommonCompilerArguments' Enables and Disables of the argument).
func (a *Args) NameBasedDestructuringMode(mode string) {
	var mismatch, short bool
	switch mode {
	case "only-syntax":
	case "name-mismatch":
		mismatch = true
	case "complete":
		mismatch, short = true, true
	default:
		a.Errors = append(a.Errors, fmt.Sprintf("incorrect value for argument '-Xname-based-destructuring'. Actual value: '%s', but allowed values: 'only-syntax', 'name-mismatch', 'complete'.", mode))
		return
	}
	a.set = a.set.With(NameBasedDestructuring, true).
		With(DeprecateNameMismatchInShortDestructuringWithParentheses, mismatch).
		With(EnableNameBasedDestructuringShortForm, short)
}

// ExplicitContextArgumentsFlag takes kotlinc's -Xexplicit-context-arguments.
func (a *Args) ExplicitContextArgumentsFlag() {
	a.set = a.set.With(ExplicitContextArguments, true)
}

// ContextSensitiveResolutionFlag takes kotlinc's
// -Xcontext-sensitive-resolution.
func (a *Args) ContextSensitiveResolutionFlag() {
	a.set = a.set.With(ContextSensitiveResolutionUsingExpectedType, true)
}

// CompanionBlocksFlag takes kotlinc's -Xcompanion-blocks.
func (a *Args) CompanionBlocksFlag() {
	a.set = a.set.With(CompanionBlocks, true)
}

// CompanionBlocksAndExtensionsFlag takes kotlinc's
// -Xcompanion-blocks-and-extensions.
func (a *Args) CompanionBlocksAndExtensionsFlag() {
	a.set = a.set.With(CompanionBlocks, true).With(CompanionExtensions, true)
}

// MultiPlatformFlag takes kotlinc's -Xmulti-platform.
func (a *Args) MultiPlatformFlag() {
	a.set = a.set.With(MultiPlatformProjects, true)
}

// CollectionLiteralsFlag takes kotlinc's -Xcollection-literals.
func (a *Args) CollectionLiteralsFlag() {
	a.set = a.set.With(CollectionLiterals, true)
}

// LocalTypeAliasesFlag takes kotlinc's -Xlocal-type-aliases.
func (a *Args) LocalTypeAliasesFlag() {
	a.set = a.set.With(LocalTypeAliases, true)
}

// ConsistentDataClassCopyVisibilityFlag takes kotlinc's
// -Xconsistent-data-class-copy-visibility.
func (a *Args) ConsistentDataClassCopyVisibilityFlag() {
	a.set = a.set.With(DataClassCopyRespectsConstructorVisibility, true)
}

// CallableReferencesToContextualFlag takes kotlinc's
// -Xcallable-references-to-contextual.
func (a *Args) CallableReferencesToContextualFlag() {
	a.set = a.set.With(CallableReferencesToContextual, true)
}

// preRelease are the features that, turned on with -XXLanguage, make
// kotlinc 2.5 write pre-release binaries (LanguageFeature's
// forcesPreReleaseBinaries before its forcesPreReleaseBinariesBefore
// version): it warns of them.
var preRelease = map[string]bool{"CompanionExtensions": true, "RichErrors": true, "FullValueClasses": true, "LocalTypeAliases": true}

// Set applies the -XXLanguage values and returns the features' state.
// kotlinc warns of a value without + or - and of an unknown feature, and
// ignores them; it warns that any other is an unsafe internal argument.
// A feature of Kotlin 2.5 that kc can't turn on or off, set to what isn't
// its default, is an error: kc would compile the program by other rules.
func (a *Args) Set() Set {
	s := Defaults(a.version)
	for _, c := range a.set {
		s = s.With(c.f, c.on)
	}
	var unsafe, forced []string
	for _, v := range a.manual {
		arg := "-XXLanguage:" + v
		if v == "" || (v[0] != '+' && v[0] != '-') {
			a.Warnings = append(a.Warnings, "incorrect internal argument syntax, missing modificator: "+arg)
			continue
		}
		name, on := v[1:], v[0] == '+'
		def, ok := Known(name)
		if !ok {
			a.Warnings = append(a.Warnings, fmt.Sprintf("unknown language feature '%s' in passed internal argument '%s'", name, arg))
			continue
		}
		unsafe = append(unsafe, arg)
		if f, ok := Supported(name); ok {
			s = s.With(f, on)
			if on && preRelease[name] && !slices.Contains(forced, name) {
				forced = append(forced, name)
			}
		} else if on != def {
			a.Errors = append(a.Errors, fmt.Sprintf("%s: kc doesn't support turning the language feature %s %s", arg, name, onOff(on)))
		}
	}
	if len(unsafe) > 0 {
		a.Warnings = append(a.Warnings, "ATTENTION!\nThis build uses unsafe internal compiler arguments:\n\n"+strings.Join(unsafe, "\n")+"\n\nThis mode is not recommended for production use,\nas no stability/compatibility guarantees are given on\ncompiler or generated code. Use it at your own risk!\n")
	}
	if len(forced) > 0 {
		a.Warnings = append(a.Warnings, "following manually enabled features will force generation of pre-release binaries: "+strings.Join(forced, ", "))
	}
	return s
}

// PreRelease reports whether a compilation with the features s writes
// pre-release binaries, and so may read them: kotlinc 2.5 does with the
// features of preRelease on, companion extensions, rich errors and local
// typealiases (also with -Xlocal-type-aliases), but no longer with
// companion blocks alone (forcesPreReleaseBinariesBefore 2.5).
func (s Set) PreRelease() bool {
	return s.On(CompanionExtensions) || s.On(RichErrors) || s.On(FullValueClasses) || s.On(LocalTypeAliases)
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// Flags returns the -XXLanguage arguments that give s, for a compile that
// passes kc's options on, such as to kotlinc.
func (s Set) Flags() []string {
	var out []string
	if v := s.Version(); v != Latest {
		out = append(out, "-language-version", v.String())
	}
	for f := Feature(0); f < numFeatures; f++ {
		if s&(1<<f) != 0 {
			sign := "+"
			if !s.On(f) {
				sign = "-"
			}
			out = append(out, "-XXLanguage:"+sign+f.String())
		}
	}
	return out
}

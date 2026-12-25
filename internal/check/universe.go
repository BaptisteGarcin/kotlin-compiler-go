package check

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/barteo/kotlin-compiler-go/internal/cmap"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Universe holds every top-level symbol of the compilation, by package.
// It is built sequentially and is read-only during the parallel
// body-checking phase, except for Java classes, which are loaded on demand.
type Universe struct {
	Pkgs map[string]*Package // by dotted name; "" is the default package
	// only is Options.Only, and late is set for the parallel phase of a
	// check of only some files (lazily).
	only map[*syntax.File]bool
	late *lateInfer
	// reentries counts the references to a declaration whose inference was
	// in progress that were reported where they are, so that one can tell
	// whether an inference ran into such a cycle.
	reentries atomic.Int64
	prefixes  map[string]bool // the packages and their prefixes: a and a.b for a.b
	ext       *classTable
	// local holds what ext's caches would but for the program's symbols,
	// which the library, shared by checks one after another, mustn't
	// keep: see caches.
	local caches
	// defaults is ext's defaults for the methods of the program's Java
	// sources loaded over a shared library: see inheritExtDefaults.
	defaults sync.Map
	// memberExts is set if a class of the program declares extension
	// functions, which calls with lambdas' implicit receivers then look
	// for in their classes.
	memberExts bool
	// builtinNames is set if the program declares a class named as a
	// built-in type, as TextValue.String, which hides it where it is
	// in scope.
	builtinNames bool
	// shadowing is set if a class of the program has the name of a class
	// of the class path, which it takes the place of: see
	// classTable.shadow.
	shadowing bool
	// optInValues maps each @OptIn, a *syntax.Annotation, to its checked
	// arguments, a []syntax.AnnotationValue, which class files don't
	// keep, for the opt-in pass. The files' checks store them in parallel.
	optInValues sync.Map
	// sourceValues maps each of the program's annotations with SOURCE
	// retention, a *syntax.Annotation, to its checked values, which
	// class files don't keep but whose expressions the opt-in pass
	// checks as code, as their deprecations.
	sourceValues sync.Map
	// namedAnonArgs maps each of the program's annotations with an
	// argument that is an anonymous function with a name, which kotlinc
	// leaves out of the annotation, to those functions: the opt-in and
	// deprecation pass walks their bodies, as kotlinc checks them.
	namedAnonArgs sync.Map
	// nonError is kotlin.NonError of rich errors: see nonErrorClass.
	nonError     *types.ClassSym
	nonErrorOnce sync.Once
	// eqBounds caches each class's equality bound (see classBound), and
	// eqBoundDiags holds the errors of each @EqualityBound, found as its
	// bound is resolved, for the annotation's checks.
	eqBounds, eqBoundDiags sync.Map
	// unitRefCalls are the calls of callable references, by the function
	// they call, checked while its return type was being inferred, whose
	// expected function type returns Unit (see recursiveCallOrRef): they
	// take its return type once it is inferred (see patchUnitRefCalls).
	unitRefCalls   map[*types.FunSym][]*syntax.Call
	unitRefCallsMu sync.Mutex
	// returnValues is Options.ReturnValues. rvOwners are the program's
	// classes, with their files' checkers, and rvDone the declarations
	// whose return value statuses returnValueStatuses computed.
	returnValues ReturnValueMode
	rvOwners     map[*types.ClassSym]*rvClass
	rvDone       map[any]bool
	// rvExpects are the expect functions that actual member functions
	// stand for, by their symbols: a common function that overrides one
	// takes the expect one's status, as K2 computes it in the common
	// module (see setFunReturnValue).
	rvExpects map[*types.FunSym]expectPair
	// rvAnnotations are the annotations written before a local class or an
	// object expression, which its declaration lacks.
	rvAnnotations map[*syntax.ClassDecl][]syntax.Annotation
	// rvContracts are the returnsResultOf and returnsParameter effects of
	// the contracts of the functions with these bodies.
	rvContracts map[*syntax.Block]*rvContract
	// noReflection is set if kotlin-reflect isn't on the class path,
	// whose ReflectionFactoryImpl the standard library's reflection uses
	// if it is.
	noReflection bool
	// parcelSealed is parcelizeSealed's, with parcelize.
	parcelSealed map[string]bool
	// receiverSAMs are the interfaces the sam-with-receiver plugin is
	// for, and assignment the classes the assignment plugin is for.
	receiverSAMs, assignment *annotatedClasses
	// openMatch and noArgMatch match the classes of the all-open and
	// no-arg plugins, or are nil without them.
	openMatch, noArgMatch *pluginMatcher
	// metaSerial is metaSerializable's, with serialization.
	metaSerial map[string]bool
	// serialInterfaces are the sealed interfaces annotated @Serializable,
	// with serialization.
	serialInterfaces map[*syntax.ClassDecl]bool
	// typeUses holds the classifier, *types.ClassSym or *types.AliasSym,
	// that each resolved *syntax.TypeRef names, and optIns are
	// Library.OptIns, for the checks of optin.go.
	typeUses cmap.Map[*syntax.TypeRef, any]
	// aliasUses are the typealiases the resolved types are written as,
	// which CheckOptions writes to their TypeRefs once the workers that
	// resolve them concurrently are done.
	aliasUses cmap.Map[*syntax.TypeRef, *syntax.AliasUse]
	optIns    []string
	// heldParams are the type parameters that may be bounded by a primitive
	// type or a value class, with their files, whose HeldParams CheckOptions
	// then sets.
	heldParams cmap.Map[*types.TypeParamSym, *syntax.File]
	// aliasFile is the checker of the file that declares each typealias,
	// which resolves its right side in the file's scope.
	aliasFile map[*types.AliasSym]*Checker
	// classFile is the path of the file that declares each class, for
	// findCycles.
	classFile map[*types.ClassSym]string
	// blockExts holds the names of each class's extension members of
	// companion blocks, which kc doesn't declare
	// (COMPANION_BLOCK_MEMBER_EXTENSION) but an import may name, as
	// kotlinc resolves it to them.
	blockExts map[*types.ClassSym]map[string]bool
	// aliasStack is the typealiases being resolved, innermost last: an
	// alias that expands to itself is a cycle of all those after it.
	aliasStack []*types.AliasSym
	// ctx cancels checking, and rec, if set, receives its facts.
	ctx context.Context
	rec Recorder
	// lookups is rec if it records lookups (see lookups.go).
	lookups LookupRecorder
	// bodies is set once the bodies are checked: then the program's
	// classes, other than local ones, and their members don't change,
	// and overriddenMemo keeps what overridden finds for them.
	bodies         bool
	overriddenMemo cmap.Map[memberOf, []*types.FunSym]
	// typeAnnots holds the annotated *syntax.TypeRefs noted, and
	// typeAnnotsDone those checked, for typeannot.go.
	typeAnnots, typeAnnotsDone sync.Map
	// conflicted holds the declarations that conflicts reported as
	// conflicting overloads, whose JVM signature clashes then aren't.
	conflicted map[any]bool

	config // the options of the compilation
}

// config holds the options of a compilation, copied from Options and
// Library, which don't change once checking begins.
type config struct {
	// probe is Options.Probe.
	probe *Probe
	// partial is Options.Signatures: a class type with an argument that
	// doesn't resolve keeps its class, Map<String, Unresolved>, as FIR
	// has it, rather than being an error type as a whole.
	partial bool
	// jvmTarget is Options.JVMTarget, set to 52 if it was 0.
	jvmTarget int
	// noJVMTarget is Options.NoJVMTarget.
	noJVMTarget bool
	// extraWarnings is Options.ExtraWarnings and experimentalWarnings
	// Options.ExperimentalWarnings.
	extraWarnings, experimentalWarnings bool
	// escapingFunctions are the qualified names of the callables whose
	// lambda arguments may run later, elsewhere (see escapingCaptures).
	escapingFunctions map[string]bool
	// explicitAPI is Options.ExplicitAPI and explicitReturnTypes
	// Options.ExplicitReturnTypes.
	explicitAPI, explicitReturnTypes APIMode
	// notMultiplatform is Options.NotMultiplatform.
	notMultiplatform bool
	// fragments is Options.Fragments.
	fragments []Fragment
	// hiddenActuals are the actual functions deprecated with level
	// HIDDEN whose expect functions aren't (unhideActuals): common code
	// sees the expect function, and only the platform's doesn't.
	hiddenActuals map[*types.FunSym]bool
	// missingActuals are the expect declarations without an actual one
	// (matchExpects), which missingActuals reports.
	missingActuals []lateError
	// expectDefaults are the default values the parameters of actual
	// declarations inherit from their expect ones (inheritDefaults),
	// which an actual override may have.
	expectDefaults map[syntax.Expr]bool
	// expectAnnotParams are the parameters of the program's expect
	// annotation classes (expectAnnotationParams).
	expectAnnotParams map[string][]*syntax.Param
	// lenient is Options.Lenient.
	lenient bool
	// separateKmp is Options.SeparateKmp.
	separateKmp bool
	// expectActualClasses is Options.ExpectActualClasses.
	expectActualClasses bool
	// matchExpects is Options.MatchExpects.
	matchExpects bool
	// jvmExposeBoxed is Options.JvmExposeBoxed.
	jvmExposeBoxed bool
	// kotlinPackage is Options.KotlinPackage.
	kotlinPackage bool
	// features is Options.Features.
	features langfeat.Set
	// ambiguous are Options.Ambiguous.
	ambiguous map[any]bool
	// noJVMDefault is Library.NoJVMDefault, and jvmDefaultCompat
	// Library.JVMDefaultCompat.
	noJVMDefault, jvmDefaultCompat bool
	// parcelize is Library.Parcelize, and serialization
	// Library.Serialization, and compose Library.Compose.
	parcelize, serialization, compose bool
	// samWithReceiver and assign are Library.SamWithReceiver and
	// Assignment.
	samWithReceiver, assign []string
	// parcelizeAnnotations is Library.ParcelizeAnnotations.
	parcelizeAnnotations []string
	// lombok is Library.Lombok.
	lombok bool
	// powerAssert is Library.PowerAssert, and powerNames its simple names.
	powerAssert []string
	powerNames  map[string]bool
	// allOpen, noArg and noArgInit are Library.AllOpen, NoArg and
	// NoArgInitializers.
	allOpen, noArg []string
	noArgInit      bool
	// metro is Library.MetroPlan.
	metro *MetroPlan
	// module ends the JVM names of internal members: $ and the module's
	// name.
	module string
}

// Package holds the top-level declarations of one package of the program.
type Package struct {
	Name    string
	Classes map[string]*types.ClassSym
	Funs    map[string][]*types.FunSym
	Vars    map[string]*types.VarSym
	// PrivateVars are the files' private top-level properties, which
	// other files only see to report that they can't.
	PrivateVars map[string]*types.VarSym
	// CompanionFuns and CompanionVars are the package's companion
	// extensions, by name: no plain lookup finds them (see
	// companionExts).
	CompanionFuns map[string][]*types.FunSym
	CompanionVars map[string][]*types.VarSym
	// ExtProps are the getters of the package's extension properties, by
	// the properties' names.
	ExtProps map[string][]*types.FunSym
	Aliases  map[string]*types.AliasSym
}

// pkg returns a package of the program, creating it on first use.
func (u *Universe) pkg(name string) *Package {
	p := u.Pkgs[name]
	if p == nil {
		p = &Package{Name: name, Classes: map[string]*types.ClassSym{}, Funs: map[string][]*types.FunSym{}, Vars: map[string]*types.VarSym{},
			PrivateVars: map[string]*types.VarSym{}, ExtProps: map[string][]*types.FunSym{}, Aliases: map[string]*types.AliasSym{}}
		u.Pkgs[name] = p
		for n := name; n != ""; {
			u.prefixes[n] = true
			i := strings.LastIndexByte(n, '.')
			if i < 0 {
				break
			}
			n = n[:i]
		}
	}
	return p
}

// isPackage reports whether a dotted name is a package of the program, or
// a prefix of one: a in a.b.C.
func (u *Universe) isPackage(name string) bool { return u.prefixes[name] }

// sourceClass returns the program's class with an internal name, as
// a/b/Outer$Inner, or nil.
func (u *Universe) sourceClass(name string) *types.ClassSym {
	pkg, rest := "", name
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		pkg, rest = strings.ReplaceAll(name[:i], "/", "."), name[i+1:]
	}
	p := u.Pkgs[pkg]
	if p == nil {
		return nil
	}
	parts := strings.Split(rest, "$")
	cls := p.Classes[parts[0]]
	for _, n := range parts[1:] {
		if cls == nil {
			return nil
		}
		cls = cls.Nested[n]
	}
	return cls
}

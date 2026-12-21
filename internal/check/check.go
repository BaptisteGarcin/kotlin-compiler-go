// Package check resolves names and types in parsed files and annotates
// the AST for code generation.
package check

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Universe holds every top-level symbol of the compilation, by package.
// It is built sequentially and is read-only during the parallel
// body-checking phase, except for Java classes, which are loaded on demand.
type Universe struct {
	Pkgs map[string]*Package // by dotted name; "" is the default package
	// probe is Options.Probe.
	probe *Probe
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
	// optInValues maps each @OptIn, a *syntax.Annotation, to its checked
	// arguments, a []syntax.AnnotationValue, which class files don't
	// keep, for the opt-in pass. The files' checks store them in parallel.
	optInValues sync.Map
	// explicitAPI is Options.ExplicitAPI and explicitReturnTypes
	// Options.ExplicitReturnTypes.
	explicitAPI, explicitReturnTypes APIMode
	// notMultiplatform is Options.NotMultiplatform.
	notMultiplatform bool
	// ambiguous are Options.Ambiguous.
	ambiguous map[any]bool
	// noReflection is set if kotlin-reflect isn't on the class path,
	// whose ReflectionFactoryImpl the standard library's reflection uses
	// if it is.
	noReflection bool
	// noJVMDefault is Library.NoJVMDefault, and jvmDefaultCompat
	// Library.JVMDefaultCompat.
	noJVMDefault, jvmDefaultCompat bool
	// parcelize is Library.Parcelize, and serialization
	// Library.Serialization, and compose Library.Compose.
	parcelize, serialization, compose bool
	// metro is Library.MetroPlan.
	metro *MetroPlan
	// parcelSealed is parcelizeSealed's, with parcelize.
	parcelSealed map[string]bool
	// serialInterfaces are the sealed interfaces annotated @Serializable,
	// with serialization.
	serialInterfaces map[*syntax.ClassDecl]bool
	// typeUses holds the classifier, *types.ClassSym or *types.AliasSym,
	// that each resolved *syntax.TypeRef names, and optIns are
	// Library.OptIns, for the checks of optin.go.
	typeUses sync.Map
	optIns   []string
	// module ends the JVM names of internal members: $ and the module's
	// name.
	module string
	// aliasFile is the checker of the file that declares each typealias,
	// which resolves its right side in the file's scope.
	aliasFile map[*types.AliasSym]*Checker
	// aliasStack is the typealiases being resolved, innermost last: an
	// alias that expands to itself is a cycle of all those after it.
	aliasStack []*types.AliasSym
	// ctx cancels checking, and rec, if set, receives its facts.
	ctx context.Context
	rec Recorder
	// lookups is rec if it records lookups (see lookups.go).
	lookups LookupRecorder

	// typeAnnots holds the annotated *syntax.TypeRefs noted, and
	// typeAnnotsDone those checked, for typeannot.go.
	typeAnnots, typeAnnotsDone sync.Map

	// conflicted holds the declarations that conflicts reported as
	// conflicting overloads, whose JVM signature clashes then aren't.
	conflicted map[any]bool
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

var builtins = map[string]*types.FunSym{
	"println": {Name: "println", Ret: types.UnitType, Builtin: types.Println, Resolved: true},
	"print":   {Name: "print", Ret: types.UnitType, Builtin: types.Print, Resolved: true},
}

type funKey struct {
	name string
	ext  bool
}

type loopCtx struct {
	node     syntax.Stmt // the *syntax.While or *syntax.For
	label    string
	hasBreak bool
	// hasContinue is set on a continue of the loop: a do-while whose
	// body jumps completes if it continues it.
	hasContinue bool
	lambdas     int // len(c.lambdas) where the loop is
	flow        loopFlow
}

// Checker checks one file. Only one goroutine uses a Checker at a time.
type Checker struct {
	// dotRecv is the member expression whose receiver is being checked,
	// for the errors of a type parameter on the left of its dot.
	dotRecv *syntax.Member
	u       *Universe
	// superCallNoPrimary are the classes without a primary constructor
	// whose supertype is initialized (reported, and the call dropped):
	// kotlinc's class still has a primary constructor without
	// parameters, a candidate of this() in its secondary ones.
	superCallNoPrimary map[*syntax.ClassDecl]bool
	// errorSupers are the classes with a supertype of the error type,
	// whose members, as FIR's, may override anything.
	errorSupers map[*syntax.ClassDecl]bool
	// interfaceSupers are the classes the interfaces inherit from, which
	// is reported: as in FIR, their members override those classes'.
	interfaceSupers map[*syntax.ClassDecl][]*types.ClassSym
	// argLambdas are the lambdas that are arguments of calls in the
	// file, once argLambda has looked for them.
	argLambdas map[*syntax.Lambda]bool
	// namedRecv are the receivers of the member calls with named
	// arguments, for ambiguousParamName.
	namedRecv map[*syntax.Call]namedRecv
	// kotlinNames are the Java methods that override functions of
	// Kotlin, by receiver class and method, with their names (see
	// kotlinNamed).
	kotlinNames map[[2]any]*types.FunSym
	// isRef is the type of the is check being resolved.
	isRef *syntax.TypeRef
	// unstableCasts are the smart-cast types of the local vars that
	// lookupVar couldn't smart cast, since a closure may assign them.
	unstableCasts map[*syntax.Ident]types.Type
	// shadowSyms are the variables that stand for the reads of properties
	// that aren't stable in smart casts (see shadowKeyOf).
	shadowSyms map[shadowKey]*types.VarSym
	// lastUnstable is the type that the last lookupVar couldn't smart
	// cast its variable to, if any.
	lastUnstable types.Type
	// orderDependent is the property whose type extFuncVar couldn't use
	// because it is being inferred or its inference ran into a cycle.
	orderDependent *types.VarSym
	// wrongRecvCall is the call being resolved whose function wrongReceiver
	// may report, for the type parameters it leaves uninferred.
	wrongRecvCall *syntax.Call
	// wrongRecvRet is the type of the call or read wrongReceiver last
	// reported, if it reported one function, whose return type doesn't
	// depend on its own type parameters: K2 gives the call that type
	// despite the receiver, and checks what uses it. InvalidType
	// otherwise.
	wrongRecvRet types.Type
	// inferring is the symbol of the innermost declaration whose omitted
	// type the checker is inferring, a *types.FunSym or *types.VarSym.
	inferring any
	// operator is the operator expression whose operands are being
	// checked. The type an operand is checked with is a hint, as Int for
	// x in 0..2, not a type expected of it: the operator is a call, as
	// (0..2).contains(x) or "a".plus(x) (see tvar.wantUp).
	operator *syntax.Binary
	// inferFrom is one more than the count of reentries
	// (Universe.reentries) when the inference whose declaration the
	// checker is checking began, or 0 outside one: a reference to a declaration left Cyclic is reported
	// only in an inference that ran into the cycle too.
	inferFrom int64
	file      *syntax.File
	pkg       *Package                   // the file's package
	imports   map[string]*types.ClassSym // explicitly imported classes by name
	// aliasImports are the program's explicitly imported typealiases.
	aliasImports map[string]*types.AliasSym
	// conflictingImports are the names that two explicit imports of
	// classifiers give, which are ambiguous: CONFLICTING_IMPORT.
	conflictingImports map[string]bool
	funImports         map[string][]*types.FunSym // explicitly imported Kotlin functions of the class path by name
	// memberImports are the explicitly imported members of classes and
	// objects by name: enum entries, Java statics, objects' members, and
	// those of the classes of starOwners.
	memberImports map[string]memberImport
	// moreMemberImports are the other members imported by a name that
	// memberImports has: extensions of two objects, import A.f and B.f.
	moreMemberImports map[string][]memberImport
	// classImports are the explicitly imported top-level classes of the
	// class path, whose visibility checkMemberImports checks.
	classImports []memberImport
	stars        []string  // star-imported packages of the class path (internal names)
	starRefs     []*pkgRef // stars, resolved: see starPkgs
	// starOwners are the classes whose members and nested classes are
	// star-imported: import E.*.
	starOwners []*types.ClassSym
	aliasStars []aliasStar // import p.Alias.*, resolved after the typealiases
	// Imports of the program's own declarations.
	userFuns map[string][]*types.FunSym
	userVars map[string]*types.VarSym
	// fileVars are the file's private top-level properties, which other
	// files' private properties of the same name don't conflict with.
	fileVars     map[string]*types.VarSym
	userExtProps map[string][]*types.FunSym // getters of extension properties
	userStars    []*Package
	// renamed are the dotted names that the file imports only under
	// another name: import a.A as ER hides a.A's simple name in the
	// file's package, the star imports and the default imports.
	renamed map[string]bool
	cyclic  []*syntax.ClassDecl // classes that inherit from themselves
	// cyclicAt are, for a class of cyclic whose cycle goes through the
	// class path, the supertypes that lead back to it.
	cyclicAt map[*syntax.ClassDecl][]syntax.Pos
	// cyclicKeep are, for a class of cyclic, its supertypes that don't
	// lead back to it, which it keeps, as in FIR: only the supertypes in
	// the cycle are left out.
	cyclicKeep map[*syntax.ClassDecl][]types.Type
	// contractAt are the positions of the contracts that dropContracts
	// took out of the functions' bodies, by body, whose opt-in
	// optInErrors checks.
	contractAt map[*syntax.Block]syntax.Pos
	// contractAnnots are the annotations of nothing in contracts, which
	// syntax errors leave, for allAnnotations to resolve.
	contractAnnots []syntax.Annotation
	// contractSuppress are the ranges of the @Suppress annotations on the
	// contract { } calls that dropContract removes, and in them.
	contractSuppress []suppressRange
	// contractCalls are, by body, the calls of the contract's builder
	// functions, returns, implies, callsInPlace and the like, which are
	// @ExperimentalContracts too.
	contractCalls map[*syntax.Block][]syntax.Pos
	classes       []*syntax.ClassDecl // the file's classes, nested ones too
	// suspendReified are the calls of the program's inline functions
	// with a suspend function type in a reified type argument, which
	// typeOfSuspend checks.
	suspendReified []*syntax.Call
	aliases        []*syntax.TypeAliasDecl // the file's typealiases, nested ones too
	temps          int                     // temporaries named so far, for unique names
	inlineCalls    []inlineCall            // calls among the program's inline functions, for cycles
	inlineDecls    []*syntax.FunDecl       // the file's inline functions that are copied into callers
	// lookupCls is the class whose signatures are being resolved, for its
	// nested classes' names; in bodies, cls is.
	lookupCls *types.ClassSym
	// supersOf is the class whose supertypes are being resolved, which
	// may name its private nested classes: class A : I<A.N>.
	supersOf *types.ClassSym
	// headerBounds is the class whose type parameters' bounds are being
	// resolved; they don't see its nested classes: class A<T : Nested>.
	headerBounds *types.ClassSym
	// anon are the classes of the file's object expressions, with the
	// code around each; anonCount numbers them, by enclosing function.
	anon      map[*types.ClassSym]*anonCtx
	anonCount map[string]int
	// deferred counts the locals declared without a value, and
	// localDelegates is set if the file has local delegated properties:
	// without them, the passes that look for them are skipped.
	deferred       int
	localDelegates bool
	// Results of name lookups that search the class path, which are the
	// same throughout the file. They spare the shared tables' locks.
	classCache map[string]classifier
	starCache  map[string][]classifier // see starClassifiers
	// starFallback is set where a name that star imports give two
	// classifiers of isn't ambiguous: see classLitType.
	starFallback bool
	funCache     map[funKey][]*types.FunSym
	levelCache   map[levelKey][][]*types.FunSym // see extLevels
	looked       lookups                        // the lookups recorded (see lookups.go)
	errs         []*syntax.Error
	// warns are the file's warnings, apart from errs, which speculative
	// checks roll back and count. Warnings are found by passes over the
	// checked code (see warnf).
	warns  []*syntax.Error
	warned map[warnKey]bool
	// maybeNull are the x!! and x ?: y whose x some check of them found
	// may be null: checked again, x may be smart cast by the first check.
	maybeNull map[syntax.Expr]bool
	// bareErrs are the bare types, x is C or x as C, reported as
	// NO_TYPE_ARGUMENTS_ON_RHS, which K2 makes error types: no cast
	// warning judges them.
	bareErrs map[*syntax.TypeRef]bool
	// classValues are the names of classes without a companion object
	// used as values, which K2 types as Unit (see NO_COMPANION_OBJECT)
	// but no warning judges by that type: System!!.
	classValues map[syntax.Expr]bool
	// qualifierSafe are the safe calls on a class without a companion
	// object or a package: see noteQualifierSafe.
	qualifierSafe map[*syntax.Member]bool
	// typeFacts are, for each x is T, x as T and is condition of a when,
	// what its check knew of x (see noteTypeFacts).
	typeFacts map[any]typeFacts
	// identTypes are, for each a == b, a != b, a === b and a !== b, the
	// types of a and b before smart casts and then after them, for the
	// warnings about them (see identityWarnings, enumComparisonWarning).
	identTypes map[*syntax.Binary][4]types.Type
	// branchJoins are, for each if and when that no expected type gave a
	// type, the join of its branches' types (see noteBranchJoin).
	branchJoins map[syntax.Expr]types.Type
	// coveredWhens are the whens with a subject whose branches cover all
	// its values, without an else.
	coveredWhens map[*syntax.When]bool
	// redundantElses are the whens whose else branch is redundant: see
	// noteRedundantElse.
	redundantElses map[*syntax.When]bool
	// nullConds are the null conditions of whens whose subject the
	// branches before left null alone, as after is Any (true), or ruled
	// null out, as after null -> (false): see whenNullWarnings.
	nullConds map[*syntax.WhenCond]bool
	// blockJumps are the blocks with a statement that always jumps, and
	// its index: what follows it is unreachable.
	blockJumps map[*syntax.Block]int
	// nothingTries are the tries used as values whose error type in
	// analysis/ka's plain view errorTryType made Nothing: they jump in
	// FIR's control flow graph, though their blocks don't all jump.
	nothingTries map[*syntax.Try]bool
	// unsuppressed is set while canSee judges as without the file's
	// @Suppress("INVISIBLE_REFERENCE"): see suppressedCall.
	unsuppressed bool
	// platformArgs are the calls and property reads, *syntax.Call and
	// *syntax.Member, with a type argument they infer that is a Java
	// class that is a Kotlin one, java.lang.Integer of
	// java.lang.Integer::class.java: the Kotlin class's name.
	platformArgs map[any]string
	// warnVars are the vals and the file's properties without declared
	// types whose initializers are nullable or not null by Java
	// annotations kotlinc only warns by: see noteWarnVar.
	warnVars map[*types.VarSym]types.WarnNull
	// emptyInters are the calls with a type argument they infer that is
	// an intersection that is or may be empty: see
	// noteEmptyIntersection.
	emptyInters map[*syntax.Call]emptyInter
	// captExprs are the expressions whose types are captured types K2
	// keeps, not their approximations: d::class.myJava, of Class<T> for
	// a KClass<T & Any>, is a Class<Captured(out F)> for an F d; kc's
	// Class<out F> approximates it (see tvar.captArgs).
	captExprs map[syntax.Expr]bool
	// inferredBounds are the calls with a type argument they infer out
	// of its bounds: see noteInferredBounds.
	inferredBounds map[*syntax.Call]inferredBound
	// providing is the provideDelegate call of a delegate whose type is
	// inferred with its operators, while it is checked: its type
	// arguments' bounds are only warned of, as K2 does
	// (successfulProvideDelegateLeadsToRedGetValue of KT-61077).
	providing *syntax.Call
	// superCtorCall is a class's supertype's constructor call, B<X>(x) of
	// class A : B<X>(x), while it is checked.
	superCtorCall *syntax.Call
	// unitInters are the calls a lambda ends with that a bare return
	// leaves it too, whose type argument K2 infers as the intersection of
	// Unit and its bound, if it is or may be empty (see
	// noteUnitIntersection).
	unitInters map[*syntax.Call]emptyInter
	// deadClasses are the local classes and object expressions in code
	// reported unreachable, which classDeadCode doesn't judge.
	deadClasses map[*syntax.ClassDecl]bool
	// deadBlocks are the blocks in code reported as unreachable, and the
	// bodies of callable references' lambdas, which aren't written.
	deadBlocks map[*syntax.Block]bool
	// safeConds are the null checks safeIf makes of the receiver of a
	// safe assignment or increment, a?.b = v, which kotlinc doesn't
	// write: no comparison of them is senseless.
	safeConds map[*syntax.Binary]bool
	// deadLogic are the && and || operations in code reported as
	// unreachable, whose right operands deadLogicOperand doesn't judge.
	deadLogic map[*syntax.Binary]bool
	// deadSels are the calls and member accesses in code reported as
	// unreachable, which deadSelector doesn't judge.
	deadSels map[syntax.Expr]bool
	// refLHS is set while the type on a callable reference's left side
	// is resolved, where an inner class's type arguments may go on to
	// its outer classes': Y<Int, Int>::foo for X<A>.Y<B>.
	refLHS bool
	// overrideBounds is set while the type parameters of an override
	// property are resolved, which have no FINAL_UPPER_BOUND.
	overrideBounds bool
	// classLitLHS is set while the type of a class literal or on a
	// callable reference's left side is resolved, which kotlinc doesn't
	// take for a type reference: no PLATFORM_CLASS_MAPPED_TO_KOTLIN.
	classLitLHS bool
	// refLHSOuter is set while the outer class of an inner class on a
	// callable reference's left side is resolved, Outer<A> of
	// Outer<A>.Inner<B>::f: there, as on the left side itself, a class
	// whose outer classes' type parameters it takes from the code around
	// it, as Inner<B>::f in Outer's code, is an error in kotlinc.
	refLHSOuter bool
	// mustInit are the properties reported as needing an initializer
	// (see initReported).
	mustInit map[*types.VarSym]bool
	// openDeferred are the open properties with a field and no
	// initializer of classes, which need one even where the constructors
	// assign them (see classAssignment).
	openDeferred map[*types.VarSym]bool
	// ignoreContexts is set while mayTake is to take a function whose
	// context arguments aren't in scope (see contextlessFun).
	ignoreContexts bool
	// tailIfs are ifs without else that end a branch of the if a lambda
	// ends with: statements, not values (see markTailIfs).
	tailIfs map[*syntax.If]bool
	// recvParamLambdas are the lambdas that may take an expected receiver
	// as their first parameter, as K2's postponed arguments: the values of
	// branches of an if or when, initializers of a declared type, and
	// arguments for a parameter whose type is a type parameter (see
	// markRecvParam).
	recvParamLambdas map[*syntax.Lambda]bool
	// noInferLambdas are the lambdas passed for @NoInfer parameters, whose
	// declared parameter types don't constrain the call's variables, each
	// with the start of its call, where a mismatch of its type is reported.
	noInferLambdas map[*syntax.Lambda]syntax.Pos
	// projectedLambdas are the lambdas passed for a parameter whose type
	// a receiver's projection made Nothing, whose mismatch is K2's
	// MEMBER_PROJECTED_OUT: t.testFun { } of a TestDummyClass<out R>.
	projectedLambdas map[*syntax.Lambda]bool
	// initExpr is the initializer of a declaration with a type that is
	// being checked (see lambdaMismatch).
	initExpr syntax.Expr
	// valueExpr is a function's result or an assignment's value that is
	// being checked against the type expected of it, and valueName the
	// error of a mismatch there, RETURN_TYPE_MISMATCH or
	// ASSIGNMENT_TYPE_MISMATCH (see lambdaMismatch and checkedValue).
	valueExpr syntax.Expr
	valueName string
	// noArgsCall is the last property syntax naming a function that
	// takes arguments, whose call without them has an error type: K2
	// reports an infix call on it as unresolved, x?.let l { }.
	noArgsCall syntax.Expr
	// stubDepth is the number of stubInference runs in progress.
	stubDepth int
	// shadowed are the calls whose implicit receiver a context parameter
	// shadows, reported once checked (see receiverShadowed).
	shadowed map[syntax.Expr]shadowedUse
	// dslUses are the uses of implicit values that DSL markers don't
	// allow, reported once checked, and markers the markers of classes
	// (see dsl.go).
	dslUses map[dslKey]shadowedUse
	markers map[*types.ClassSym][]string
	// accessed names the properties with context parameters whose
	// accessors' calls reading or assigning them are (see contextAccess).
	accessed map[*syntax.Call]string
	done     map[any]bool // declarations already checked during inference
	inRef    int          // in callable references, which see properties' own types, not their fields'
	// jumps says, for each inlined lambda, whether a non-local return,
	// break or continue can leave it.
	jumps map[*syntax.Lambda]inlineJumps
	// checked are lambda arguments checked while choosing an overload by
	// their result type, with the type of their bodies. postponedLambda
	// doesn't check them again.
	checked map[*syntax.Lambda]types.Type
	// refCount numbers the locals holding bound references' receivers.
	refCount int
	// thisRefs are the locals holding the receivers of references bound
	// to this, this::p, which may name members private to this.
	thisRefs []*types.VarSym
	// stubs are the variables of builder lambdas' parameter types that
	// stubInference is inferring, with the run that records constraints on
	// them.
	stubs map[*types.TypeParamSym]*stubRun
	// ambiguities counts the ambiguous calls reported.
	ambiguities int
	// resultChecked is the lambda last checked to choose a call's
	// candidate by its result (see byLambdaResult).
	resultChecked *syntax.Lambda
	// origSAM is set while candidates compare by the fun interfaces
	// lambdas convert to, not their function types (see funInterfaceView).
	origSAM bool
	sink    *system // set while checking an argument whose inference joins its call's
	// noBoundChecks is set while class bounds are resolved, before
	// all of them are known.
	noBoundChecks bool
	// boundDefNotNull holds the T & Any of the bounds being resolved,
	// whose T's bounds may not be known yet: T : Comparable<T & Any>.
	boundDefNotNull *[]boundDNN
	// ctorAliasRef is the typealias use that a constructor call through
	// it, ctorAliasCall, is expanding, whose bounds only warn where they
	// aren't of the alias's arguments; aliasDeprecated are the calls
	// warned of so (see argBounds).
	ctorAliasRef    *syntax.TypeRef
	ctorAliasCall   *syntax.Call
	aliasDeprecated map[*syntax.Call]bool
	// headerParams are the parameters of the constructor whose
	// parameters' annotations are checked: their arguments see them.
	headerParams []*types.VarSym
	// annotNested is the class whose annotations, or whose supertypes',
	// are checked, which checkAnnotations makes the state's annotCls.
	annotNested *types.ClassSym
	// localClasses are the file's local classes' capture frames.
	localClasses map[*types.ClassSym]localClassFrame
	// tailBlock is a branch whose last statement, a call, is checked with
	// the inference system tailSink: see branch.
	tailBlock *syntax.Block
	// branchSink is the system of the delegate an if, a try or an
	// elvis is: see delegateValue.
	branchSink *system
	unitElvis  syntax.Expr    // see unitBody
	varTarget  *syntax.Member // see propBound
	// castThisAssigns are the assignments' targets that assign the
	// intersection override of a property of this smart cast to a
	// subclass (see castThisProp), which don't initialize it.
	castThisAssigns map[syntax.Expr]bool
	// adaptedRef is the callable reference checked as a call's argument
	// for a parameter of a function type, which it may be adapted to.
	adaptedRef *syntax.Lambda
	// assignTarget is the member an assignment's target is while it is
	// checked, whose getter isn't called (see protectedGetter).
	assignTarget *syntax.Member
	// branchArg is set with branchSink for an if or a when that is a
	// call's argument, whose lambda branches are then the call's
	// postponed arguments (see branch). lambdaSink is set while the
	// branches of such an if or when are checked.
	branchArg, lambdaSink bool
	// inferAliasArgs are the calls of typealiases' constructors that
	// infer the aliases' type arguments: see aliasConstruct.
	inferAliasArgs map[*syntax.Call]bool
	tailSink       *system
	// aliasCtors are the calls of typealiases' constructors, with their
	// aliases: see ownParamArg.
	aliasCtors map[*syntax.Call]*types.AliasSym
	// aliasInners are the types of the calls of typealiases'
	// constructors of inner classes whose expansions fix the outer
	// class's type arguments: Generic<Int>.Inner of GIntI() for
	// typealias GIntI = Generic<Int>.Inner.
	aliasInners map[*syntax.Call]types.Type
	// libAliasCtors are the calls of constructors through a library's
	// typealias, which resolves to its class: HashSet(c) (see
	// tvar.strictFlex).
	libAliasCtors map[*syntax.Call]bool
	// aliasClassImports are the names of imports of a library's typealias
	// that imports holds as its class: import kotlin.collections.HashSet.
	aliasClassImports map[string]bool
	// aliasTypeArgs are the type arguments of the calls of typealiases'
	// constructors with explicit ones, rewritten as their classes'.
	aliasTypeArgs map[*syntax.Call][]*syntax.TypeArg
	// pclaSub is what the variables of a builder's lambda whose check is
	// being committed (see pclaCommit) were inferred as, while the
	// fixups of the systems that finished in it run again.
	pclaSub types.Subst
	// pclaMsgs are the errors of the checks that builder inference
	// keeps whose messages name a type with a variable: how to word
	// them again once it is inferred.
	pclaMsgs map[*syntax.Error]pclaMsg
	// pclaVarErrs are the errors of those checks that a value of a
	// builder's variable caused, an ambiguous pr(get()): they aren't
	// reported if the variable isn't inferred. pclaPoisoned are the
	// calls of extensions on a builder lambda's receiver that such a
	// check saw, reported at its commit if they are after a call that
	// failed the shared system (see poisonedRecv).
	pclaVarErrs  map[*syntax.Error][]*types.TypeParamSym
	pclaPoisoned map[*syntax.Lambda][]pclaRecvCall
	// pclaLive are the nodes of that lambda's tree.
	pclaLive map[any]bool
	// pclaRuns are the runs of stubInference whose lambdas are being
	// checked, the innermost last.
	pclaRuns []*stubRun
	// pclaKept are the runs that keep the check of a lambda whose turn
	// to be checked for good hasn't come.
	pclaKept map[*syntax.Lambda]*stubRun
	// uninferred are the local variables whose type has a type argument
	// that their initializer's call couldn't infer (see uninferredArg),
	// and uninferredRecv the lambdas whose receiver's type is a type
	// parameter that their call couldn't infer, by its name.
	uninferred     map[*types.VarSym]bool
	uninferredCall *syntax.Call // the last call that uninferredArg reported
	uninferredRecv map[*syntax.Lambda]string
	// uninferredThis are the errors of this in such a lambda, reported
	// once it is checked.
	uninferredThis map[*syntax.Lambda][]*syntax.Error
	// elvisCall is the call on the left of an elvis being checked, and
	// elvisWant the type that the right side gives it (see elvisHint).
	elvisCall *syntax.Call
	elvisWant types.Type
	// typeArgWant is the argument being checked against a parameter's
	// type that its call's explicit type arguments give (see
	// tvar.typeArgUp).
	typeArgWant syntax.Expr
	// typeArgStrict is set with typeArgWant where the explicit type
	// arguments aren't flexible in the parameter's type (see
	// tvar.strictArg).
	typeArgStrict bool
	// argWant is the argument being checked against its parameter's type,
	// not one that explicit type arguments give (see tvar.argUp).
	argWant syntax.Expr
	// indexCalls are the get and set calls of indexing operators, a[i] and
	// a[i] = v, whose arguments K2 constrains as an assignment's value:
	// not as an argument's (see tvar.argUp).
	indexCalls map[*syntax.Call]bool
	// incDecIndex is set while x[i]++ or ++x[i] checks the get and set of
	// x[i], whose errors kc names UNRESOLVED_REFERENCE, as K2 does in a
	// builder's lambda, rather than NO_GET_METHOD (see noIndexMethod).
	incDecIndex int
	// elvisFull is the initializer being checked of a local declared
	// without a type, which nothing else is expected of: an elvis that
	// is one is completed on its own.
	elvisFull *syntax.Binary
	// samArg is the call being checked as an argument for a parameter of
	// a fun interface type: see ownParamArg.
	samArg *syntax.Call
	// nothingTail is set while the value of the return that a lambda's
	// last when gives is checked: see lambdaResult.nothingTail.
	nothingTail bool
	// bareRef is the type of an is or as being resolved, whose class's type
	// arguments may be left out, and bareSubject the type checked.
	bareRef     *syntax.TypeRef
	bareSubject types.Type
	// outerSubst binds the outer class's type parameters of an inner class
	// whose constructor call is being checked: see innerConstruct.
	outerSubst types.Subst
	// noCapture is an implicit receiver that a lookup tries, which this
	// mustn't capture unless the lookup finds the name: see recvMember.
	noCapture *types.VarSym
	// Smart casts of local vars (see flow.go): where each is declared,
	// whether code outside a frame reading it assigns it, the types that
	// nested code assigns it, and that each frame does, the next block's
	// exit to record, and the statement being checked.
	varSites      map[*types.VarSym]varSite
	concurrent    map[varFrame]bool
	nestedAssigns map[*types.VarSym][]types.Type
	// aliasVars holds the local vars last given, in their own function,
	// the value of another (see alias): a closure's assignment ends the
	// alias where the closure runs, but not for kotlinc's smart casts of
	// the var (see narrow.stale).
	aliasVars    map[*types.VarSym]bool
	frameAssigns map[varFrame][]types.Type
	// classFrames are the frames of object expressions and local
	// classes, with their declarations, and nullFrames whether such a
	// class's code assigns null to a var it captures (see varStable).
	classFrames map[*syntax.Lambda]*syntax.ClassDecl
	nullFrames  map[varFrame]bool
	// frameNodes are the local functions of their frames, and assignTypes
	// the types of the values that the assignments of local vars checked
	// so far assign (see frameAllows).
	frameNodes  map[*syntax.Lambda]any
	assignTypes map[*syntax.Assign]types.Type
	frameMemo   map[frameName][]*syntax.Assign
	// outsideMemo has the assignments outside a frame that may run while
	// it does, of a local var it reads (see outsideAssigns).
	outsideMemo map[varFrame][]*syntax.Assign
	// siblingAssigns has, for a lambda argument, the names of the locals
	// the call's other lambda arguments assign, which may run before it.
	siblingAssigns map[*syntax.Lambda]map[string]bool
	assignsMemo    map[any][]string
	// loopKept has the vars that the loops being checked keep smart cast
	// to their types, as loopVars has them.
	loopKept map[*types.VarSym]types.Type
	// implied has the smart casts that a local val's not being null
	// implies: those of the safe calls of its value, as K2's for
	// val t = a?.b, where t != null means a != null.
	implied map[*types.VarSym][]narrow
	// conds has the smart casts that a local Boolean val's being true
	// and false imply, those of its value, as K2's for
	// val ok = x != null; if (ok) x.length.
	conds map[*types.VarSym][2][]narrow
	// sameAs has, for a local or a stable value, the values that hold the
	// same value (see alias).
	sameAs map[flowKey][]narrow
	// paths has the values of the stable properties of stable values,
	// a.b of a.b.c, that smart casts are of.
	paths      map[[2]*types.VarSym]*types.VarSym
	objectSyms map[*types.ClassSym]*types.VarSym // see objectSym
	entrySyms  map[string]*types.VarSym          // see entrySym
	// blockScope is the scope of the block checked last, after it.
	blockScope *scope
	exitWatch  *branchExit
	site       varSite
	state      // per-declaration state, saved around nested inference
	// serials are the file's classes annotated @Serializable, which the
	// serialization plugin adds members to: see serialization.go.
	serials []*serialInfo
	// serialFile is what the file's @UseSerializers and
	// @UseContextualSerialization say, or nil.
	serialFile *serialFileContext

	// typeAnnots are the annotated types to check (typeannot.go).
	typeAnnots []typeAnnot
}

type state struct {
	// plugin is set in the body of a function that kc writes for a
	// compiler plugin (FunDecl.Plugin), and in its lambdas: its explicit
	// type arguments needn't be within their bounds, as kotlinc's
	// plugins, which write IR, don't check them either.
	plugin      bool
	scope       *scope
	cls         *types.ClassSym
	this        *types.VarSym // what smart casts of this narrow; nil outside classes
	fn          *types.FunSym // nil in property initializers and init blocks
	plainAssign bool          // lvalue checks the target of a plain assignment, x = v
	retType     types.Type
	retAllowed  bool
	exprRets    *[]exprRet // see exprBodyReturn
	loops       []*loopCtx
	finallies   []finallyCtx // the finally blocks around the code
	allowRange  bool
	tparams     []*types.TypeParamSym // type parameters in scope, innermost first
	lambdas     []*syntax.Lambda      // lambdas being checked, outermost first
	recvs       []implicitRecv        // the receivers of lambdas with receivers, innermost last
	ctxs        []implicitRecv        // the context parameters in scope, innermost last: see context.go
	lrets       []*lambdaResult       // the labeled returns of each of lambdas
	// defaultsOf is the function whose default value of parameter
	// defaultParam is being checked.
	defaultsOf *types.FunSym
	// uninitParams are, in a parameter's default value, that parameter and
	// those after it, which it can't use: kotlinc's UNINITIALIZED_PARAMETER.
	uninitParams []*syntax.Param
	defaultParam int
	// annotDefault is set while an annotation class's parameter default
	// is checked, where a Java annotation can be created: Retention(..).
	annotDefault bool
	// inInlineFun is set in the body of an inline function or accessor,
	// and in its lambdas and local functions, which can't declare local
	// functions or classes.
	inInlineFun bool
	// suppressLocalInline is set in a local function that suppresses
	// NOT_YET_SUPPORTED_LOCAL_INLINE_FUNCTION, for those it declares.
	suppressLocalInline bool
	// staticCls is set where a class's companion members are in scope
	// but this isn't: in the arguments of its constructors' this(...) and
	// super(...) calls.
	staticCls *types.ClassSym
	// annotCls is the class whose own annotations or supertypes'
	// annotations are checked, as staticCls is its outer class: a nested
	// class's, whose arguments don't see its outer class's instance
	// (see headerInaccessibleOuters).
	annotCls *types.ClassSym
	// nestedAlias is the typealias nested in a class whose right side is
	// being resolved, which its class's type parameters aren't in scope
	// of (see aliasCaptures).
	nestedAlias *types.AliasSym
	// ctorArgs is set while the arguments of an annotation's
	// constructor call are checked: on the JVM, the object is already on
	// the stack, uninitialized. It isn't set for those of this(...) and
	// super(...), whose receiver, this, can be kept in a local meanwhile,
	// nor for other constructor calls and enum entries, whose arguments
	// codegen evaluates first if they have a try.
	ctorArgs bool
	// base is the number of lambdas outside the function being checked:
	// in a local function, its frame and those around it, which return,
	// break and continue can't leave.
	base int
	// localCalls are the calls of local functions in the body being
	// checked, shared by the local functions and lambdas in it.
	localCalls *[]localCall
	// loopsOutside is set in a local function or a lambda that isn't
	// inlined, declared in a loop, which break and continue can't leave.
	loopsOutside bool
	// outerSuspend is set in a local function or class that a suspend
	// function or lambda encloses, where a suspend call is still a
	// non-local suspension point to kotlinc.
	outerSuspend bool
	// init is set in a class's constructor code: property initializers,
	// init blocks and secondary constructors, which can assign its vals
	// declared without a value.
	init bool
	// thisBase is the number of lambdas that don't capture this: in an
	// object expression's members, the ones around the object, whose
	// this is another.
	thisBase int
	// lambdaClass is set in a suspend lambda's body: the name of its
	// class, which the classes in it are named after.
	lambdaClass string
	// fnName is set in a local function: its name, after the names of
	// the functions it is in, which name the classes in it, as kotlinc
	// names them: outer$local.
	fnName string
	// declName is the variable or property whose value is being checked,
	// which names the classes of object expressions in it.
	declName string
}

// noWant means there is no expected type.
var noWant = types.InvalidType

// Check type-checks all files, using up to jobs goroutines for function
// bodies. Java classes are looked up in cp, which may be nil. It returns
// all diagnostics sorted by file and position.
func Check(files []*syntax.File, cp *classpath.Path, jobs int) []*syntax.Error {
	return CheckWith(files, NewLibrary(cp), jobs)
}

// Library is what the checker reads from the class path: Java classes and
// Kotlin declarations. It is safe for concurrent use.
type Library struct {
	t *classTable
	// Module is the name of the module being compiled, which the JVM
	// names of its internal members end with, as with kotlinc; "main" if
	// empty.
	Module string
	// NoJVMDefault is set to compile the program's interfaces without JVM
	// default methods, as kotlinc's -jvm-default=disable does: see
	// types.ClassSym.HasDefaultImpls.
	NoJVMDefault bool
	// JVMDefaultCompat is set to compile the program's interfaces with
	// their bodies also in DefaultImpls classes, as kotlinc's
	// -jvm-default=enable does: see types.ClassSym.JVMCompat.
	JVMDefaultCompat bool
	// Parcelize is set to compile as kotlinc does with the parcelize
	// compiler plugin: see parcelize.go.
	Parcelize bool
	// Serialization is set, by EnableSerialization, to compile as kotlinc
	// does with the kotlinx.serialization compiler plugin: see
	// serialization.go.
	Serialization bool
	// Compose is set to compile as kotlinc does with the Compose compiler
	// plugin: see compose.go.
	Compose bool
	// OptIns are the qualified names of the requirement markers the
	// module opts in to, as kotlinc's -opt-in: see optin.go.
	OptIns []string
	// MetroPlan is what the Metro compiler plugin adds to the program:
	// see metro.go.
	MetroPlan *MetroPlan
	// MetroOptions are the Metro plugin's options, by key: see
	// metroOptions.
	MetroOptions map[string]string
}

// EnableSerialization sets Serialization. The code that kc writes for the
// plugin uses the internal declarations of kotlinx.serialization's
// runtime, as the plugin's does, so the classes of its package
// kotlinx.serialization.internal, and UnknownFieldException, are then read
// as a friend path's. It is called before the library is read.
func (l *Library) EnableSerialization() {
	l.Serialization = true
	l.t.serialization = true
}

// NewLibrary returns the library of the classes in cp, which may be nil.
func NewLibrary(cp *classpath.Path) *Library { return &Library{t: newClassTable(cp)} }

// WithSources returns a library of the classes of cp, an overlay of l's
// class path (see classpath.Path.Overlay) with the program's Java sources.
// It shares l's classes and what checking computes from them, keeps the
// classes of the sources, and what is computed from them, to itself, and
// has l's settings. l never sees the sources, so a source class that has
// the name of a class of l's class path doesn't replace it in l's
// classes' signatures, as it would in kotlinc's.
func (l *Library) WithSources(cp *classpath.Path) *Library {
	w := *l
	w.t = l.t.withSources(cp)
	return &w
}

// Clone returns a library that shares l's classes and what checking
// computes from them, with a copy of l's settings, which the copy's
// owner can change for its own checks.
func (l *Library) Clone() *Library {
	c := *l
	return &c
}

// KeepHidden has every Java class keep the members Kotlin can't use, the
// package-private and private ones, in types.ClassSym.JavaHidden, as the
// classes of Java sources do: the Analysis API lists them. Checking
// doesn't see them. Call it before the library loads a class.
func (l *Library) KeepHidden() { l.t.hidden = true }

// JavaTypes has Java declarations' types read as kotlinc reads them,
// where kc's checking approximates them: those annotated with a
// nullability annotation kotlinc reads, such as
// @org.jetbrains.annotations.NotNull or @androidx.annotation.Nullable,
// are non-null or nullable types instead of platform types, and an inner
// class (a nested class that isn't static) has its outer classes' type
// parameters after its own, as a Kotlin inner class has. Call it before
// the library loads a class.
func (l *Library) JavaTypes() { l.t.javaTypes = true }

// Class returns the class of the class path with Kotlin class ID id
// (a/b/Outer.Inner), as Kotlin sees it: kotlin/String is java/lang/String,
// kotlin/collections/List java/util/List; nil if there is none. The
// program's classes aren't among them.
func (l *Library) Class(id string) *types.ClassSym {
	t := l.t
	if t.kotlin {
		return t.kclass(id)
	}
	name := strings.ReplaceAll(id, ".", "$")
	if t.cp == nil || !t.cp.Has(name) {
		return nil
	}
	return t.class(name)
}

// JavaMethods returns the public instance methods that JVM class name
// declares, typed as members of owner, a Kotlin class whose type
// parameters stand for name's by name: the JDK members of a class Kotlin
// maps, as java/util/List's getFirst() for kotlin/collections/List, which
// Class doesn't have. Synthetic and bridge methods are left out, and so
// are those whose types kc doesn't support.
func (l *Library) JavaMethods(name string, owner *types.ClassSym) []*types.FunSym {
	t := l.t
	if t.cp == nil || !t.cp.Has(name) {
		return nil
	}
	info, err := t.cp.Load(name)
	if err != nil {
		return nil
	}
	var out []*types.FunSym
	for _, m := range info.Methods {
		if m.Access&(classfile.AccSynthetic|classfile.AccBridge|classfile.AccStatic) != 0 || m.Access&classfile.AccPublic == 0 ||
			m.Access&classfile.AccVarargs != 0 || strings.HasPrefix(m.Name, "<") {
			continue
		}
		f := &types.FunSym{Name: m.Name, Owner: owner, Desc: m.Desc, Operator: true, Resolved: true,
			Abstract: m.Access&classfile.AccAbstract != 0}
		ok := t.signature(f, m.Desc, false)
		if m.Sig != "" {
			ok = t.methodSignature(f, owner, m.Sig, len(f.Params), m.BoundAnnotations, false)
		}
		if !ok {
			continue
		}
		for _, p := range f.Params {
			p.Type = javaParam(p.Type)
		}
		out = append(out, f)
	}
	return out
}

// internal returns the suffix of the JVM name of a member of a class
// declared with modifiers m: the module's, if it is internal, as kotlinc
// mangles them, but for those that are @PublishedApi, which inline
// functions of other modules call, or renamed by @JvmName.
func (c *Checker) internal(m *syntax.Modifiers, owner *types.ClassSym, target string) string {
	if owner == nil || m.Visibility != syntax.Internal || m.Find("", "PublishedApi") != nil || jvmName(m, target) != "" {
		return ""
	}
	return c.u.module
}

// Prefetch reads the Kotlin standard library's default-imported packages,
// which almost every program uses, so checking finds them read. It does
// nothing without the standard library. It can run while the sources are
// parsed.
func (l *Library) Prefetch() {
	t := l.t
	if !t.kotlin {
		return
	}
	var wg sync.WaitGroup
	wg.Go(func() { t.builtinClasses() })
	for _, pkg := range defaultPackages {
		wg.Go(func() { t.pkg(pkg) })
	}
	wg.Wait()
}

// CheckWith is Check with a library that may have been prefetched.
func CheckWith(files []*syntax.File, lib *Library, jobs int) []*syntax.Error {
	errs, _ := CheckContext(context.Background(), files, lib, jobs, nil)
	return errs
}

// CheckContext is CheckWith, which stops early, with ctx's error, once
// ctx is done, and reports what it finds to rec, if it isn't nil.
func CheckContext(ctx context.Context, files []*syntax.File, lib *Library, jobs int, rec Recorder) ([]*syntax.Error, error) {
	return CheckOptions(ctx, files, lib, jobs, rec, Options{})
}

// Options are what CheckOptions checks.
type Options struct {
	// Signatures is set to check what the declarations are, and not what
	// their code does: the files' declarations and their types, inferred
	// ones included, and their annotations, as an analysis of the
	// program's declarations (analysis/ka) needs them, but not the bodies
	// of functions, of property accessors and initializers, of class
	// initializers, or the default values of parameters, but for those of
	// annotation classes. The errors in what isn't checked aren't found,
	// and the program can't be compiled. A class type with an argument
	// that doesn't resolve keeps its class, with an error type argument.
	Signatures bool
	// Only, if it isn't nil, is the files to check: the others are
	// declared, and their declarations' written types resolved, as the
	// checked files' need them, but their omitted types are inferred only
	// if a checked file needs them, and they aren't checked further. Their
	// errors aren't reported and a Recorder hears of them only in part.
	// An analysis that keeps the earlier results of the others
	// (analysis/ka) checks only the files that changed.
	Only map[*syntax.File]bool
	// Infer is, with Only, the names of the declarations of the files not
	// checked whose omitted types are inferred up front, with the
	// operators' unless LazyOperators is set: those the checked files
	// name. One that isn't is inferred when a checked file needs it, one
	// at a time (lazily).
	Infer map[string]bool
	// LazyOperators is set, with Only, to infer the omitted types of the
	// operators of the files not checked (isOperatorName), which calls
	// don't name, as those of the names not in Infer: when a checked file
	// needs them. Without it, they are all inferred up front, whether a
	// checked file needs them or not. An analysis that infers nothing it
	// doesn't need (analysis) sets it.
	LazyOperators bool
	// Warnings is set to return the warnings, after the errors, among
	// the diagnostics: Severity tells them apart. Without it, only the
	// errors are returned.
	Warnings bool
	// JVMTarget is the class file major version the program is compiled
	// for, 52 (Java 8) if 0: a call of an inline function of a class
	// file of a higher version is an error, as kotlinc's
	// INLINE_FROM_HIGHER_PLATFORM.
	JVMTarget uint16
	// NoJVMTarget says that the module sets no JVM target, as an Analysis
	// API session whose FIR session has no FirJvmTargetProvider: the
	// checks of kotlinc that read the target don't run. A call of an
	// inline function of a class file of any version is not an error,
	// and @JvmRecord needs no target of 16 or later.
	NoJVMTarget bool
	// Recovered says that the files are those of a program with syntax
	// errors, as far as the parser recovered them (syntax.File.Lost): of
	// the warnings, only those RecoveredWarning names are reported in
	// the bodies that lost statements (LostCode), or in the whole module
	// if a declaration was lost (LostDeclarations).
	Recovered bool
	// Raw keeps what the module's errors and syntax errors would filter
	// out: the JVM backend's errors (dropBackendErrors) and, with
	// Recovered unset, the warnings RecoveredWarning leaves out; for a
	// caller that checks some files of a module and filters what all of
	// them report (IsBackendError, RecoveredWarning, LostCode,
	// LostDeclarations).
	Raw bool
	// ExtraWarnings also reports the warnings of kotlinc's extra checkers,
	// which kotlinc reports only with -Wextra, as UNREACHABLE_CODE.
	ExtraWarnings bool
	// DeadCode judges the code that can't run as kotlinc's extra
	// UnreachableCodeChecker does, for the Recorder, if it is a
	// DeadCodeRecorder, without reporting warnings.
	DeadCode bool
	// Ambiguous are function declarations whose calls are ambiguous, as
	// FIR has the calls of an expect function and its actual one when
	// both are declarations of one module (analysis/ka's plain view): a
	// call of one has no callee, OVERLOAD_RESOLUTION_AMBIGUITY, and an
	// error type. And, as FIR's error type fits every candidate, a call
	// with an argument of an error type among more than one candidate
	// that take its arguments is ambiguous too: println(x) of such an x.
	// Set, even empty, it is the plain view, which the checker then types
	// as FIR does where that view's errors leave types out.
	Ambiguous map[syntax.Decl]bool
	// ExperimentalWarnings also reports the warnings of kotlinc's
	// experimental checkers, which kotlinc reports only with
	// -Xuse-fir-experimental-checkers, as REDUNDANT_INTERPOLATION_PREFIX.
	ExperimentalWarnings bool
	// ExplicitAPI is kotlinc's explicit API mode (-Xexplicit-api): the
	// declarations of the program's public API must say their
	// visibility, and their types if they are inferred.
	ExplicitAPI APIMode
	// ExplicitReturnTypes is kotlinc's -XXexplicit-return-types: the
	// declarations of the program's public API must say their types if
	// they are inferred.
	ExplicitReturnTypes APIMode
	// NotMultiplatform is set for a compilation that isn't multiplatform,
	// as kotlinc's without -Xmulti-platform: the expect and actual
	// modifiers are errors (NOT_A_MULTIPLATFORM_COMPILATION).
	NotMultiplatform bool
	// Probe, if it isn't nil, keeps what is in scope where the check
	// reaches its identifier, for completion: see Probe.
	Probe *Probe
}

// CheckOptions is CheckContext, which checks what opts says.
func CheckOptions(ctx context.Context, files []*syntax.File, lib *Library, jobs int, rec Recorder, opts Options) ([]*syntax.Error, error) {
	u, checkers, err := signatures(ctx, files, lib, rec, opts)
	if err != nil {
		return nil, err
	}
	if p := opts.Probe; p != nil {
		u.probe = p
		for _, c := range checkers {
			if c.file == p.File {
				p.file = c
			}
		}
	}
	// checked are the checkers of the files to check (opts.Only).
	checked := onlyCheckers(checkers, opts)
	for _, c := range checked {
		c.checkExposure()
	}
	for _, c := range checked {
		c.serialBodies()
	}
	for _, c := range checked {
		c.boxedReturns()
	}
	conflicts(checkers, opts.Only)
	multifileSynthetic(checkers)
	for _, c := range checked {
		c.checkClashes()
	}

	if r, ok := rec.(PhaseRecorder); ok {
		r.Bodies()
	}
	if opts.Only != nil {
		u.only, u.late = opts.Only, &lateInfer{}
		defer func() { LateInferences.Add(u.late.count.Load()) }()
	}
	if jobs < 1 {
		jobs = 1
	}
	var wg sync.WaitGroup
	work := make(chan *Checker)
	// A panic in a worker is re-raised here, on the caller's goroutine,
	// where the caller can recover it.
	var crash atomic.Pointer[workerPanic]
	for range jobs {
		wg.Go(func() {
			defer func() {
				if v := recover(); v != nil {
					crash.CompareAndSwap(nil, &workerPanic{v, debug.Stack()})
					for range work {
					}
				}
			}()
			for c := range work {
				if ctx.Err() == nil && crash.Load() == nil {
					if opts.Signatures {
						c.checkSignatures()
					} else {
						c.checkBodies()
					}
				}
			}
		})
	}
	for _, c := range checked {
		work <- c
	}
	close(work)
	wg.Wait()
	if p := crash.Load(); p != nil {
		panic(p)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if r, ok := rec.(OverrideRecorder); ok && len(checkers) > 0 {
		c := checkers[0]
		r.Overridden(func(f *types.FunSym) []*types.FunSym {
			if f == nil || f.Owner == nil || f.Static || f.Name == "<init>" {
				return nil
			}
			return c.overridden(f.Owner, f)
		})
	}

	optInErrors(checkers, checked, jobs)
	localClassNames(checkers)
	var errs, warns []*syntax.Error
	for _, c := range checked {
		c.shadowedErrors()
		c.dslErrors()
		c.versionOverloads()
		c.exposeBoxed(c.file.Decls, nil, false)
		for _, d := range c.aliases {
			c.aliasArrayNothing(d)
		}
		c.checkModifiers()
		c.checkExplicitAPI()
		c.kclassSignatures()
		c.classPathChecks()
		c.jvmDefaultModeAnnotations()
		c.typeOfSuspend()
		c.synchronizedLocks()
		if !opts.Signatures && opts.Warnings {
			c.localWarnings()
		}
		if !opts.Signatures && opts.DeadCode && !(opts.Warnings && c.u.extraWarnings) {
			if _, ok := c.u.rec.(DeadCodeRecorder); ok {
				c.deadCode()
			}
		}
		// Without warnings, only errors are there to suppress.
		if opts.Warnings || len(c.errs) > 0 {
			c.suppressErrors()
		}
		byPos := func(ds []*syntax.Error) {
			sort.SliceStable(ds, func(i, j int) bool {
				a, b := ds[i].Pos, ds[j].Pos
				return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col
			})
		}
		byPos(c.errs)
		byPos(c.warns)
		errs = append(errs, c.errs...)
		warns = append(warns, c.warns...)
	}
	if !opts.Raw {
		errs = dropBackendErrors(errs)
	}
	if opts.Recovered {
		byPath := map[string]*syntax.File{}
		decls := false
		for _, f := range files {
			byPath[f.Path] = f
			decls = decls || LostDeclarations(f)
		}
		warns = slices.DeleteFunc(warns, func(w *syntax.Error) bool {
			return !RecoveredWarning(w) && (decls || LostCode(byPath[w.File], w.Pos))
		})
	}
	if opts.Warnings {
		errs = append(errs, warns...)
	}
	return errs, nil
}

// backendErrorPrefixes start the messages of the errors that kotlinc's
// JVM backend reports (JvmBackendErrors): CONFLICTING_JVM_DECLARATIONS,
// CONFLICTING_INHERITED_JVM_DECLARATIONS, ACCIDENTAL_OVERRIDE,
// DUPLICATE_CLASS_NAMES and PRIVATE_TYPE_USED_IN_NON_PRIVATE_INLINE_FUNCTION_ERROR.
var backendErrorPrefixes = []string{"platform declaration clash", "inherited platform declarations clash", "accidental override", "duplicate JVM class name", "private type '"}

// dropBackendErrors returns a module's errors without those of kotlinc's
// JVM backend if there are others: kotlinc doesn't run its backend on a
// module its frontend reports errors in.
func dropBackendErrors(errs []*syntax.Error) []*syntax.Error {
	if !slices.ContainsFunc(errs, func(e *syntax.Error) bool { return e.Severity == syntax.SevError && !IsBackendError(e) }) {
		return errs
	}
	return slices.DeleteFunc(errs, IsBackendError)
}

// IsBackendError reports whether e is an error of kotlinc's JVM backend,
// which a module with other errors doesn't report (Options.Raw).
func IsBackendError(e *syntax.Error) bool {
	return slices.ContainsFunc(backendErrorPrefixes, func(p string) bool { return strings.HasPrefix(e.Msg, p) })
}

// RecoveredWarning reports whether a module with syntax errors reports
// warning w wherever it is (Options.Recovered): one of recoveredWarnings,
// or one judged by literals alone (syntax.Error.Robust).
func RecoveredWarning(w *syntax.Error) bool { return recoveredWarnings[w.Name] || w.Robust }

// LostDeclarations reports whether recovery from syntax errors left out
// of file f what the rest of its module sees (syntax.Lost.Decls): then
// only the warnings RecoveredWarning names are reported in the module.
func LostDeclarations(f *syntax.File) bool { return f != nil && f.Lost != nil && f.Lost.Decls }

// LostCode reports whether position p of file f is in a declaration
// whose body recovery from syntax errors left statements out of
// (syntax.Lost.Bodies): there, only the warnings RecoveredWarning names
// are reported.
func LostCode(f *syntax.File, p syntax.Pos) bool {
	if f == nil || f.Lost == nil {
		return false
	}
	for _, s := range f.Lost.Bodies {
		if s.Contains(p) {
			return true
		}
	}
	return false
}

// signatures declares the files' declarations and resolves their
// signatures: the phases of checking before bodies are checked, as opts
// says.
func signatures(ctx context.Context, files []*syntax.File, lib *Library, rec Recorder, opts Options) (*Universe, []*Checker, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	shadows := lib.t.shadowedBy(files)
	if shadows {
		w := *lib
		w.t = lib.t.private()
		lib = &w
	}
	u := &Universe{ctx: ctx, rec: rec, Pkgs: map[string]*Package{}, prefixes: map[string]bool{}, ext: lib.t, module: types.ModuleSuffix(lib.Module),
		aliasFile: map[*types.AliasSym]*Checker{}, noJVMDefault: lib.NoJVMDefault, jvmDefaultCompat: lib.JVMDefaultCompat, parcelize: lib.Parcelize, serialization: lib.Serialization,
		compose: lib.Compose, serialInterfaces: map[*syntax.ClassDecl]bool{}, optIns: lib.OptIns, metro: lib.MetroPlan, partial: opts.Signatures,
		extraWarnings: opts.ExtraWarnings, experimentalWarnings: opts.ExperimentalWarnings,
		explicitAPI: opts.ExplicitAPI, explicitReturnTypes: opts.ExplicitReturnTypes, notMultiplatform: opts.NotMultiplatform, jvmTarget: max(int(opts.JVMTarget), 52), noJVMTarget: opts.NoJVMTarget}
	u.lookups, _ = rec.(LookupRecorder)
	if o, ok := rec.(lookupOptOut); ok && !o.RecordsLookups() {
		u.lookups = nil
	}
	if opts.Ambiguous != nil {
		u.ambiguous = make(map[any]bool, len(opts.Ambiguous))
		for d := range opts.Ambiguous {
			u.ambiguous[d] = true
		}
	}
	u.noReflection = u.ext.class("kotlin/reflect/jvm/internal/ReflectionFactoryImpl") == nil
	checkers := make([]*Checker, len(files))
	for i, f := range files {
		checkers[i] = &Checker{u: u, file: f, done: map[any]bool{}, checked: map[*syntax.Lambda]types.Type{},
			jumps:    map[*syntax.Lambda]inlineJumps{},
			varSites: map[*types.VarSym]varSite{}, concurrent: map[varFrame]bool{}, nestedAssigns: map[*types.VarSym][]types.Type{}, frameAssigns: map[varFrame][]types.Type{}, assignsMemo: map[any][]string{},
			classCache: map[string]classifier{}, starCache: map[string][]classifier{}, funCache: map[funKey][]*types.FunSym{},
			levelCache: map[levelKey][][]*types.FunSym{}}
	}
	inheritDefaults(files)
	dropContracts(checkers)
	if u.parcelize {
		u.parcelSealed = parcelizeSealed(checkers)
	}
	for _, c := range checkers {
		c.declare()
	}
	if lib.t.cp != nil && lib.t.cp.HasSources() {
		find := u.sourceClass
		lib.t.sources.Store(&find)
	}
	if shadows {
		find := func(name string) *types.ClassSym {
			if lib.t.cp.IsSource(name) {
				return nil
			}
			return u.sourceClass(name)
		}
		lib.t.root().shadow.Store(&find)
		u.shadowing = true
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	expectActual(checkers)
	// Imports can name declarations of any file.
	for _, c := range checkers {
		c.resolveImports()
	}
	// Typealiases can stand for supertypes.
	for _, c := range checkers {
		c.resolveAliases()
	}
	for _, c := range checkers {
		c.resolveAliasStars()
	}
	for _, c := range checkers {
		c.resolveSupertypes()
	}
	for _, c := range checkers {
		c.resolveClassBounds()
	}
	// Before the parallel phase reads them.
	for _, c := range checkers {
		c.resolveAnnotationTargets()
	}
	for _, c := range checkers {
		c.findCycles()
	}
	for _, c := range checkers {
		c.checkSupers()
	}
	for _, c := range checkers {
		c.resolveSignatures()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	forwardInlinable(checkers)
	for _, c := range checkers {
		c.checkMemberImports()
		c.platformClassImports()
	}
	for _, c := range checkers {
		c.inheritDefaults()
	}
	for _, c := range checkers {
		c.delegations()
	}
	for _, c := range checkers {
		c.markInheritedProtected()
	}
	checked := onlyCheckers(checkers, opts)
	for _, c := range checked {
		c.defaultImpls()
	}
	// Omitted return and property types are inferred up front, in order, so
	// the parallel phase only reads signatures.
	for _, c := range checked {
		c.inferAll()
	}
	if opts.Only != nil && (len(opts.Infer) > 0 || !opts.LazyOperators) {
		named := func(name string) bool { return opts.Infer[name] || !opts.LazyOperators && isOperatorName(name) }
		for _, c := range checkers {
			if !opts.Only[c.file] {
				c.inferNamed(named)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return u, checkers, nil
}

// onlyCheckers returns the checkers of the files to check: all of them,
// or those opts.Only names.
func onlyCheckers(checkers []*Checker, opts Options) []*Checker {
	if opts.Only == nil {
		return checkers
	}
	var checked []*Checker
	for _, c := range checkers {
		if opts.Only[c.file] {
			checked = append(checked, c)
		}
	}
	return checked
}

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

// errorf reports an error, which kotlinc names name, or which has no
// name in kotlinc if name is empty: an error about kc's own limits, or one
// kotlinc reports differently.
func (c *Checker) errorf(p syntax.Pos, name, format string, args ...any) {
	e := &syntax.Error{File: c.file.Path, Pos: p, Msg: fmt.Sprintf(format, args...), Name: name}
	c.errs = append(c.errs, e)
	if len(c.pclaRuns) > 0 {
		c.pclaLate(e, format, args)
	}
}

// warnf reports a warning, which kotlinc names name. It is for the passes
// over checked code, after speculative checks are done: a warning isn't
// rolled back with errors. A warning at the same place, with the same
// name, is reported once.
func (c *Checker) warnf(p syntax.Pos, name, format string, args ...any) {
	c.warn(false, p, name, format, args...)
}

// robustWarnf reports a warning as warnf does, judged by literals alone
// (syntax.Error.Robust).
func (c *Checker) robustWarnf(p syntax.Pos, name, format string, args ...any) {
	c.warn(true, p, name, format, args...)
}

func (c *Checker) warn(robust bool, p syntax.Pos, name, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	k := warnKey{p, name, msg}
	if c.warned[k] {
		return
	}
	if c.warned == nil {
		c.warned = map[warnKey]bool{}
	}
	c.warned[k] = true
	c.warns = append(c.warns, &syntax.Error{File: c.file.Path, Pos: p, Msg: msg, Severity: syntax.SevWarning, Name: name, Robust: robust})
}

type warnKey struct {
	p         syntax.Pos
	name, msg string
}

// unsupported reports the use of a Kotlin feature kc doesn't support,
// with a stable name for it, as the parser does.
func (c *Checker) unsupported(p syntax.Pos, feature, format string, args ...any) {
	c.errs = append(c.errs, &syntax.Error{File: c.file.Path, Pos: p, Msg: fmt.Sprintf(format, args...), Feature: feature})
}

// eachChecker calls fn for each checker of cs, on up to jobs goroutines,
// and returns when all calls have; a panic in one is re-raised here.
func eachChecker(cs []*Checker, jobs int, fn func(c *Checker)) {
	if jobs <= 1 || len(cs) <= 1 {
		for _, c := range cs {
			fn(c)
		}
		return
	}
	var wg sync.WaitGroup
	var next atomic.Int64
	var crash atomic.Pointer[workerPanic]
	for range min(jobs, len(cs)) {
		wg.Go(func() {
			defer func() {
				if v := recover(); v != nil {
					crash.CompareAndSwap(nil, &workerPanic{v, debug.Stack()})
				}
			}()
			for crash.Load() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(cs) {
					return
				}
				fn(cs[i])
			}
		})
	}
	wg.Wait()
	if p := crash.Load(); p != nil {
		panic(p)
	}
}

// unsupportedTypes names the feature of built-in Kotlin types kc doesn't
// support.
var unsupportedTypes = map[string]string{
	"UInt": "unsigned integers", "ULong": "unsigned integers", "UByte": "unsigned integers", "UShort": "unsigned integers",
	"UIntArray": "unsigned integers", "ULongArray": "unsigned integers", "UByteArray": "unsigned integers", "UShortArray": "unsigned integers",
}

// hidesBuiltin reports whether a class of the program that is in scope,
// local, nested in an enclosing class (or its supertypes), imported or of
// the file's package, hides the built-in type of a name.
func (c *Checker) hidesBuiltin(name string) bool {
	if c.scope != nil && c.scope.findClass(name) != nil {
		return true
	}
	if k := c.nestedClassifier(name); k.cls != nil && !k.cls.External {
		return true
	}
	if cls, ok := c.imports[name]; ok && !cls.External {
		return true
	}
	_, ok := c.pkg.Classes[name]
	return ok
}

func (c *Checker) resolveType(ref *syntax.TypeRef) types.Type {
	t := c.typeMarkers(ref, c.extFuncAnnotated(ref, c.resolveTypeRef(ref)))
	c.javaBoundCycle(ref, t)
	c.platformClassRef(ref, t)
	if c.u.rec != nil && t.K != types.Invalid {
		c.u.rec.TypeRef(ref, t)
		c.noteType(t)
	}
	return t
}

// resolveTypeRef is resolveType without the type's DSL markers.
func (c *Checker) resolveTypeRef(ref *syntax.TypeRef) types.Type {
	if ref.Known != nil {
		if ref.Known.K == types.Invalid {
			// The annotations of a type syntax errors leave out,
			// List<@A(x)>.
			c.noteTypeAnnotations(ref)
		}
		return *ref.Known
	}
	c.noteTypeAnnotations(ref)
	var a *types.AliasSym // the typealias ref names
	if ref.And == nil && ref.Ret == nil && ref.Outer == nil && c.lookupTypeParam(ref.Name) == nil {
		a = c.lookupAlias(ref.Name)
	}
	if ref.Redundant != (syntax.Pos{}) && a == nil {
		// As kotlinc, not A?? of a typealias, whose A? is.
		c.warnf(ref.Redundant, "REDUNDANT_NULLABLE", "redundant '?'")
	}
	if ref.And != nil {
		return c.defNotNull(ref)
	}
	if ref.Ret != nil {
		return c.resolveFuncType(ref)
	}
	if ref.Outer != nil {
		return c.innerType(ref)
	}
	if c.lookupTypeParam(ref.Name) == nil && !c.starAmbiguity(ref.Name, ref.P) && c.conflictingImports[ref.Name] && c.nestedClassifier(ref.Name) == (classifier{}) {
		c.errorf(ref.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is a classifier of more than one import", ref.Name)
	}
	if a != nil {
		c.u.typeUses.Store(ref, a)
		c.checkAliasVisible(a, ref.P)
		c.recordAlias(ref, a)
		c.aliasRepeatedAnnotations(ref, a)
		t := c.expandAlias(a, ref)
		if innerAlias(a) && a.Outer != nil && t.K != types.Invalid && strings.Contains(ref.Name, ".") && c.enclosingSubclass(a.Outer) == nil {
			// Outer.InnerAlias of an inner typealias of a generic
			// Outer<T>, outside Outer: Outer's arguments are missing, as
			// for Outer.Inner, so the expansion would keep a free T.
			if own := len(a.Outer.TypeParams) - a.Outer.OuterParams; own > 0 {
				c.errorf(ref.P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for class %s", countArgs(own), a.Outer.DisplayName())
				return types.InvalidType
			}
		}
		if innerAlias(a) && a.Outer != nil && t.K != types.Invalid {
			// An inner typealias, in the code of its class or a subclass,
			// of the class's type arguments there: CT of Base<T>'s
			// typealias CT = Cell<T> in a Derived : Base<Int>.
			if k := c.enclosingSubclass(a.Outer); k != nil {
				t = c.memberSubst(k.This(), a.Outer).Apply(t)
			}
		}
		if !c.noBoundChecks {
			c.arrayNothingRef(ref, t)
		}
		if ref.Nullable && a.Resolved && a.Type.N && t.K != types.Invalid {
			// A? of typealias A = B?, which is nullable already.
			c.warnf(ref.Quest, "REDUNDANT_NULLABLE", "redundant '?'")
		}
		if t.K == types.Class && isMissingDep(t.C) {
			// As K2's ForbidTypeAliasWithMissingDependencyType.
			name := missingName(t.C)
			if s := t.String(); strings.IndexAny(s, "<?") >= 0 {
				name += s[strings.IndexAny(s, "<?"):] // its arguments and ?
			}
			c.errorf(ref.P, "MISSING_DEPENDENCY_CLASS", "cannot access class '%s'. Check your module classpath for missing or conflicting dependencies", name)
		}
		return t
	}
	var t types.Type
	if tp := c.lookupTypeParam(ref.Name); tp != nil {
		if ref.Args != nil {
			c.errorf(ref.Args[0].P, "TYPE_ARGUMENTS_NOT_ALLOWED", "type arguments are not allowed for type parameters")
			return types.InvalidType
		}
		t = types.ParamType(tp)
	} else {
		name := ref.Name
		if b, ok := strings.CutPrefix(name, "kotlin."); ok && kotlinTypes[b] {
			name = b // the built-in type, also where a class of the program hides it
		} else if c.u.builtinNames && kotlinTypes[name] && c.hidesBuiltin(name) {
			name = "" // the class
		}
		switch name {
		case "Int":
			t = types.IntType
		case "Long":
			t = types.LongType
		case "Double":
			t = types.DoubleType
		case "Boolean":
			t = types.BoolType
		case "Char":
			t = types.CharType
		case "Float":
			t = types.FloatType
		case "Byte":
			t = types.ByteType
		case "Short":
			t = types.ShortType
		case "String":
			t = types.StringType
		case "Unit":
			t = types.UnitType
		case "Nothing":
			t = types.NothingType
		case "Any":
			t = types.AnyType
		default:
			cls := c.lookupClass(ref.Name)
			if cls == nil {
				if f, ok := unsupportedTypes[ref.Name]; ok {
					c.unsupported(ref.P, f, "unresolved or unsupported type: %s", ref.Name)
				} else if ref.Name == "dynamic" && ref.Args == nil {
					// Kotlin/JS's dynamic type, which kotlinc parses on
					// the JVM too, to report it.
					c.errorf(ref.P, "UNSUPPORTED", "unsupported [dynamic type]")
				} else if !c.enumEntryType(ref) {
					c.errorf(ref.P, "UNRESOLVED_REFERENCE", "unresolved or unsupported type: %s", ref.Name)
				}
				// As in K2, the members of a value of the type are
				// unresolved: c.isInstance(x) for a c: j.Class<T>.
				return errorNotNull
			}
			if !c.usable(cls, ref.P) {
				if cls.Missing || !cls.PackagePrivate {
					return types.InvalidType
				}
				// A package-private Java class: reported, but its type
				// stays, as in FIR.
			} else {
				c.checkClassVisible(cls, ref.P)
			}
			c.u.typeUses.Store(ref, cls)
			if c.hiddenOnly(ref.Name, cls) {
				// As in K2, which finds no applicable classifier, the
				// members of a value of the type are unresolved.
				return errorNotNull
			}
			return c.applyTypeArgs(cls, ref)
		}
		if ref.Args != nil {
			c.errorf(ref.Args[0].P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "no type arguments expected for class %s", ref.Name)
			return types.InvalidType
		}
	}
	return c.nullable(t, ref)
}

// resolveFuncType resolves a function type (A, B) -> R.
// reservedRef keys Checker.done for a function type whose reserved
// context parameter is reported: types are resolved more than once.
type reservedRef struct{ *syntax.TypeRef }

// dupNamesRef keys c.done for a function type whose parameters'
// names funcTypeNames has checked.
type dupNamesRef struct{ ref *syntax.TypeRef }

// funcTypeNames reports a function type two of whose parameters have
// one name: written, (a: A, a: B) -> R, or the first @ParameterName of
// an unnamed one's type.
func (c *Checker) funcTypeNames(ref *syntax.TypeRef) {
	seen := map[string]bool{}
	for i, p := range ref.Params {
		name := ""
		if i < len(ref.Names) {
			name = ref.Names[i]
		}
		if name == "" {
			for _, a := range p.Annotations {
				if a.Target == "" && a.Is("ParameterName") {
					name, _ = a.Str("name")
					break
				}
			}
		}
		if name == "" { // _ too, as kotlinc
			continue
		}
		if seen[name] {
			c.errorf(ref.P, "DUPLICATE_PARAMETER_NAME_IN_FUNCTION_TYPE", "duplicate parameter name in a function type")
			return
		}
		seen[name] = true
	}
}

func (c *Checker) resolveFuncType(ref *syntax.TypeRef) types.Type {
	if len(ref.Params) > types.MaxVarArity {
		c.errorf(ref.P, "FUNCTION_TYPE_OF_TOO_LARGE_ARITY", "function types with more than %d parameters are prohibited", types.MaxVarArity)
		return types.InvalidType
	}
	ps := make([]types.Type, len(ref.Params))
	for i, p := range ref.Params {
		if ps[i] = c.resolveType(p); ps[i].K == types.Invalid {
			return types.InvalidType
		}
	}
	if !c.done[dupNamesRef{ref}] {
		c.done[dupNamesRef{ref}] = true
		c.funcTypeNames(ref)
	}
	r := c.resolveType(ref.Ret)
	if r.K == types.Invalid {
		return types.InvalidType
	}
	if ref.Recv != nil {
		// R.(A) -> T is (R, A) -> T, marked as having a receiver.
		recv := c.resolveType(ref.Recv)
		if recv.K == types.Invalid {
			return types.InvalidType
		}
		ps = append([]types.Type{recv}, ps...)
	}
	if len(ref.Contexts) > 0 {
		// context(C) R.(A) -> T is (C, R, A) -> T, marked as having a
		// context parameter.
		ctx := make([]types.Type, len(ref.Contexts))
		for i, p := range ref.Contexts {
			if ctx[i] = c.resolveType(p); ctx[i].K == types.Invalid {
				return types.InvalidType
			}
			if reservedContext(ctx[i]) && !c.done[reservedRef{ref}] {
				c.done[reservedRef{ref}] = true
				c.reservedContextError(ref.P)
			}
		}
		ps = append(ctx, ps...)
	}
	var t types.Type
	switch {
	case ref.Composable && c.u.compose && (ref.Suspend || len(ps) > types.MaxComposableArity):
		c.unsupported(ref.P, "compose", "composable function types that suspend or have more than %d parameters are not supported", types.MaxComposableArity)
		return types.InvalidType
	case ref.Composable && c.u.compose:
		t = c.u.ext.funcs.ComposableType(ps, r)
	case ref.Suspend && !c.coroutines(ref.P):
		return types.InvalidType
	case ref.Suspend && len(ps)+1 > types.MaxVarArity:
		c.errorf(ref.P, "FUNCTION_TYPE_OF_TOO_LARGE_ARITY", "suspend function types with more than %d parameters are prohibited", types.MaxVarArity-1)
		return types.InvalidType
	case ref.Suspend:
		t = c.u.ext.funcs.SuspendType(ps, r)
	case !c.arityOK(ref.P, len(ps), "function types"):
		return types.InvalidType
	default:
		c.useArity(len(ps))
		t = c.u.ext.funcs.Type(ps, r)
	}
	if ref.Recv != nil {
		t = t.WithReceiver()
	}
	if len(ref.Contexts) > 0 {
		t = t.WithContexts(len(ref.Contexts))
	}
	return c.nullable(t, ref)
}

// coroutines reports whether suspend functions can be compiled: they
// need the standard library's continuations. If not, it reports an error
// at p.
func (c *Checker) coroutines(p syntax.Pos) bool {
	if !c.u.ext.kotlin {
		c.errorf(p, "", "suspend functions need the Kotlin standard library")
		return false
	}
	return true
}

func (c *Checker) nullable(t types.Type, ref *syntax.TypeRef) types.Type {
	if ref.Nullable {
		if t.K == types.Unit {
			// Unit?, the type of kotlin.Unit or null: Unit itself has no
			// value on the JVM, so this is the object's class.
			u := c.u.ext.class("kotlin/Unit")
			if u == nil {
				c.errorf(ref.P, "", "Unit? is not supported")
				return types.InvalidType
			}
			return types.ClassType(u).Nullable()
		}
		t = t.Nullable()
	}
	return t
}

// applyTypeArgs resolves a reference to a class with its type arguments,
// which must match the class's type parameters and their bounds.
func (c *Checker) applyTypeArgs(cls *types.ClassSym, ref *syntax.TypeRef) types.Type {
	if cls.Inner && cls.OuterParams > 0 {
		return c.innerType(ref) // Inner in its outer class's code
	}
	ps, hidden := localOwnParams(cls)
	var extra []*syntax.TypeArg // written for hidden, by position
	if (c.refLHS || c.refLHSOuter) && len(hidden) > 0 {
		// A local class on a callable reference's left side, Local::f:
		// kotlinc 2.4 wants type arguments for its own type parameters
		// and those it captures of the classes around it, not of the
		// functions, and takes the rest as in scope.
		n := len(ps)
		for _, a := range hidden {
			if p := a.T.Param(); p != nil {
				if _, ok := p.Owner.(*types.ClassSym); ok {
					n++
				}
			}
		}
		if len(ref.Args) != n {
			c.errorf(ref.P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for class %s", countArgs(n), cls.DisplayName())
			if len(ref.Args) < len(ps) {
				return types.InvalidType
			}
		} else if n > len(ps) && c.refLHS && ref.ArgsP.Line > 0 {
			// Its own arguments don't fit its own type parameters:
			// kotlinc warns, as of misplaced ones (see lhsArgsWarning).
			c.warnf(ref.ArgsP, "WRONG_NUMBER_OF_TYPE_ARGUMENTS_IN_LOCAL_CLASS_IN_LHS_WARNING",
				"%s expected for '%s'. Try to use a lambda expression instead. This will become an error in language version 2.5. See https://youtrack.jetbrains.com/issue/KTLC-388.",
				countArgs(len(ps)), classSymText(cls))
		}
		// The arguments after its own are those of the parameters it
		// captures, in order, the rest stars, whether or not their number
		// is right, as K2 has it: L<Int> is L<Int, *> for an L<T, U>.
		if len(ref.Args) > len(ps) {
			extra = ref.Args[len(ps):]
			r := *ref
			r.Args = ref.Args[:len(ps)]
			if len(r.Args) == 0 {
				r.Args = nil
			}
			ref = &r
		}
	}
	if ref.Args == nil && len(ps) > 0 && ref == c.bareRef {
		return c.bareType(cls, ref, c.bareSubject)
	}
	if len(ref.Args) != len(ps) {
		p := ref.P
		if ref.Args != nil {
			p = ref.Args[0].P
		}
		if len(ps) == 0 {
			c.errorf(p, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "no type arguments expected for class %s", cls.DisplayName())
		} else {
			c.errorf(p, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for class %s%s", countArgs(len(ps)), cls.DisplayName(), types.TypeParamsString(ps))
		}
		return types.InvalidType
	}
	if len(ps) == 0 && hidden == nil {
		return c.nullable(types.ClassType(cls), ref)
	}
	args := make([]types.Arg, len(ps), len(ps)+len(hidden))
	for i, a := range ref.Args {
		args[i] = types.Arg{V: a.Variance}
		if a.Variance == types.Star {
			continue
		}
		args[i].T = c.resolveType(a.Type)
		if args[i].T.K == types.Invalid && !c.u.partial {
			return types.InvalidType
		}
		if a.Underscore && args[i].T.K == types.TypeParam {
			// Foo<_> of a type parameter named _, which K2 makes write
			// in backticks (UNDERSCORE_USAGE_WITHOUT_BACKTICKS).
			c.errorf(a.Type.P, "UNDERSCORE_USAGE_WITHOUT_BACKTICKS", "names _, __, ___, ..., can be used only in back-ticks (`_`, `__`, `___`, ...)")
		}
		c.projection(a, ps[i], cls)
	}
	if extra != nil {
		hidden = slices.Clone(hidden)
		for i := range hidden {
			if i >= len(extra) || extra[i].Variance == types.Star {
				hidden[i] = types.Arg{V: types.Star}
				continue
			}
			hidden[i] = types.Arg{V: extra[i].Variance, T: c.resolveType(extra[i].Type)}
		}
	}
	t := types.GenericType(cls, append(args, hidden...))
	if !c.noBoundChecks {
		c.checkBounds(t, ref)
		c.arrayNothingRef(ref, t)
	}
	return c.nullable(t, ref)
}

// checkBounds checks the type arguments of t, written as ref, against the
// bounds of its class's type parameters. A typealias's arguments needn't
// be its expansion's, as in One<Any> for TK<Any, Any>: errors in those
// are reported on the whole reference.
func (c *Checker) checkBounds(t types.Type, ref *syntax.TypeRef) {
	c.checkBoundsOf(t, ref, len(t.A.List))
}

// checkBoundsOf checks the first n type arguments of t, as checkBounds:
// an inner class's own, whose outer classes' are checked where they are
// written.
func (c *Checker) checkBoundsOf(t types.Type, ref *syntax.TypeRef, n int) {
	ps := t.C.TypeParams
	s := classSubst(t)
	for i, a := range t.A.List[:n] {
		if a.V == types.Star {
			continue
		}
		p := ref.P
		if len(ref.Args) == len(t.A.List) || len(ref.Args) == n {
			p = ref.Args[i].P
		}
		for _, b := range ps[i].Bounds {
			// A bound on a star-projected parameter, C : B in
			// Constrain<U, *, in T>, says nothing to check against.
			if b.Has(func(u types.Type) bool { return u.IsParam() && starOf(t, u.Param()) }) {
				continue
			}
			if b = s.Apply(b); !c.subtype(a.T, b) {
				if alias := c.lookupAlias(ref.Name); alias != nil && ref.Name != "" && c.aliasClass(alias) == t.C {
					// N<String> for typealias N<T> = Num<T>, as K2 names it,
					// but not a class deeper in the expansion: TK of
					// OneList<Any> for typealias OneList<X> = List<TK<X, X>>.
					c.errorf(p, "UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION", "type argument is not within its bounds in the expansion of typealias %s: type parameter '%s' must be subtype of '%s', but actual: '%s'", alias.Name, ps[i].Name, b, a.T)
				} else {
					c.errorf(p, "UPPER_BOUND_VIOLATED", "type argument is not within its bounds: type parameter '%s' must be subtype of '%s', but actual: '%s'", ps[i].Name, b, a.T)
				}
			}
		}
	}
}

// starOf reports whether t's argument for its class's type parameter p
// is a star projection.
func starOf(t types.Type, p *types.TypeParamSym) bool {
	for i, q := range t.C.TypeParams {
		if q == p {
			return i < len(t.A.List) && t.A.List[i].V == types.Star
		}
	}
	return false
}

// lookupTypeParam finds a type parameter in scope by name.
func (c *Checker) lookupTypeParam(name string) *types.TypeParamSym {
	for _, p := range c.tparams {
		if p.Name == name {
			return p
		}
	}
	// An object expression's or a local class's signatures see the
	// enclosing code's, class Local(val x: T) in fun <T> f(), and so do
	// their inner classes'.
	for k := c.lookupCls; k != nil && (k.Anonymous || k.Inner || k.Local); k = k.Outer {
		for _, p := range c.anon[k].tparams {
			if p.Name == name {
				return p
			}
		}
	}
	return nil
}

// declareTypeParams creates the symbols for declared type parameters.
func (c *Checker) declareTypeParams(decls []*syntax.TypeParam, owner any, allowVariance bool) []*types.TypeParamSym {
	var out []*types.TypeParamSym
	for i, d := range decls {
		for _, e := range decls[:i] {
			if e.Name == d.Name {
				c.errorf(d.P, "REDECLARATION", "conflicting declarations: %s", d.Name)
			}
		}
		if d.Variance != types.Inv && !allowVariance {
			c.errorf(d.P, "VARIANCE_ON_TYPE_PARAMETER_NOT_ALLOWED", "variance annotations are only allowed for type parameters of classes")
		}
		d.Sym = &types.TypeParamSym{Name: d.Name, Var: d.Variance, Index: i, Owner: owner, Reified: d.Reified, OnlyInput: d.OnlyInput}
		for _, a := range d.Annotations {
			// As imported: @OnlyInputTypes for kotlin.internal's.
			if !d.Sym.OnlyInput && strings.HasSuffix(a.Name, "OnlyInputTypes") {
				if cls := c.lookupClass(a.Name); cls != nil && cls.Name == "kotlin/internal/OnlyInputTypes" {
					d.Sym.OnlyInput = true
				}
			}
		}
		if d.Reified {
			if _, fn := owner.(*types.FunSym); !fn {
				c.errorf(d.P, "REIFIED_TYPE_PARAMETER_NO_INLINE", "only type parameters of inline functions can be reified")
			}
		}
		out = append(out, d.Sym)
	}
	return out
}

// resolveBounds resolves the bounds of type parameters, with the
// parameters themselves in scope: T : Comparable<T>.
func (c *Checker) resolveBounds(decls []*syntax.TypeParam) {
	// A bound is checked against its own parameters' bounds once they
	// are all set: T : Enum<T> needs T's bound to check Enum<T>.
	saved := c.noBoundChecks
	c.noBoundChecks = true
	var dnn []boundDNN
	savedDNN := c.boundDefNotNull
	c.boundDefNotNull = &dnn
	refs := map[*syntax.TypeParam][]*syntax.TypeRef{} // the TypeRef of each bound in Bounds
	for _, d := range decls {
		d.Sym.Bounds = nil
		for _, ref := range d.Bounds {
			if ref.Ret != nil && (ref.Recv != nil || ref.Contexts != nil) && !c.hasErrorAt(ref.P, "an extension function type") {
				c.errorf(ref.P, "UPPER_BOUND_IS_EXTENSION_OR_CONTEXT_FUNCTION_TYPE", "an extension function type or a function type with context parameters can't be an upper bound")
			}
			if b := c.resolveType(ref); b.K != types.Invalid {
				d.Sym.Bounds = append(d.Sym.Bounds, b)
				refs[d] = append(refs[d], ref)
			}
		}
		c.checkBoundKinds(d, refs[d])
	}
	// A parameter can't be bounded by itself, T : T or E : E & Any, or
	// through others, T : U, U : T. Such a bound is dropped, so that T
	// has a bound to erase to.
	var cyclic []*syntax.TypeParam
	for _, d := range decls {
		seen := map[*types.TypeParamSym]bool{}
		for p := d.Sym; len(p.Bounds) == 1 && p.Bounds[0].IsParam() && !seen[p]; {
			seen[p] = true
			if p = p.Bounds[0].Param(); p == d.Sym {
				cyclic = append(cyclic, d)
				break
			}
		}
	}
	for _, d := range cyclic {
		c.errorf(d.P, "CYCLIC_GENERIC_UPPER_BOUND", "type parameter %s has cyclic upper bounds", d.Name)
		d.Sym.Bounds = nil
	}
	c.boundDefNotNull = savedDNN
	for _, x := range dnn {
		if !x.p.NullableBound() {
			c.errorf(x.ref.P, "INCORRECT_LEFT_COMPONENT_OF_INTERSECTION", "intersection types are supported only for definitely non-nullable types: left part must be a type parameter with nullable bounds")
		}
	}
	c.noBoundChecks = saved
	if saved {
		return
	}
	c.checkBoundSets(decls)
	for _, d := range decls {
		if len(refs[d]) != len(d.Sym.Bounds) {
			continue // a cyclic bound was dropped
		}
		for i, b := range d.Sym.Bounds {
			if ref := refs[d][i]; b.K == types.Class && b.A != nil {
				if len(ref.Args) != len(b.A.List) {
					if c.lookupAlias(ref.Name) != nil {
						c.refBounds(b.NonNull(), ref, nil, nil) // T : One<Any>
					}
					continue
				}
				c.checkBounds(b.NonNull(), ref)
			}
		}
	}
}

// checkBoundKinds reports what kotlinc reports of a type parameter's
// several bounds: only one of them can be a class, and a type parameter
// can't be one of them.
func (c *Checker) checkBoundKinds(d *syntax.TypeParam, refs []*syntax.TypeRef) {
	if len(d.Sym.Bounds) < 2 {
		return
	}
	classes := 0
	for i, b := range d.Sym.Bounds {
		switch {
		case b.IsParam():
			c.errorf(refs[i].P, "BOUNDS_NOT_ALLOWED_IF_BOUNDED_BY_TYPE_PARAMETER", "type parameter cannot have any other bounds if it's bounded by another type parameter")
		case classUpperBound(b):
			if classes++; classes == 2 {
				c.errorf(refs[i].P, "ONLY_ONE_CLASS_BOUND_ALLOWED", "only one of the upper bounds can be a class")
			}
		}
	}
}

// resolveClassBounds resolves the bounds of class type parameters, which
// other files' signatures may need. Bounds are checked against each
// other only where they are used. Like the supertypes, the bounds don't
// see the class's own nested and inner classes: class A<T : Nested>.
func (c *Checker) resolveClassBounds() {
	c.noBoundChecks = true
	for _, d := range c.classes {
		c.tparams, c.lookupCls, c.headerBounds = d.Sym.TypeParams, d.Sym, d.Sym
		c.resolveBounds(d.TypeParams)
	}
	c.tparams, c.lookupCls, c.headerBounds = nil, nil, nil
	c.noBoundChecks = false
}

// declare enters the file's top-level names into its package.
func (c *Checker) declare() {
	c.errs = append(c.errs, c.file.Errors...)
	c.metroInsert()
	c.serializableWith()
	c.parcelize()
	c.serialization()
	c.pkg = c.u.pkg(c.file.Package)
	prefix := ""
	if c.file.Package != "" {
		prefix = strings.ReplaceAll(c.file.Package, ".", "/") + "/"
	}
	for _, d := range c.file.Decls {
		switch d := d.(type) {
		case *syntax.FunDecl:
			sym := &types.FunSym{Name: d.Name, JVMName: jvmName(&d.Modifiers, ""), Facade: c.declFacade(d.Visibility), Decl: d, Ext: d.Recv != nil, Hidden: d.Hidden(),
				Private: privateMethod(&d.Modifiers, nil), Module: c.partSuffix(d.Visibility)}
			d.Sym = sym
			c.pkg.Funs[d.Name] = append(c.pkg.Funs[d.Name], sym)
		case *syntax.PropDecl:
			if d.Recv != nil {
				c.declareExtProp(d)
				continue
			}
			private := d.Visibility == syntax.Private
			prev, dup := c.fileVars[d.Name]
			if !dup && !private {
				prev, dup = c.pkg.Vars[d.Name]
			}
			alt := dup && altProp(prev, d)
			if dup && !alt {
				c.errorf(d.P, "REDECLARATION", "conflicting declarations: %s", d.Name)
			}
			sym := &types.VarSym{Name: d.Name, Kind: types.Global, Mutable: d.Mutable, Facade: c.file.Class(), Decl: d,
				Const: d.Const, JvmField: d.Find("", "JvmField") != nil,
				JVMGetter: jvmName(&d.Modifiers, "get"), JVMSetter: jvmName(&d.Modifiers, "set")}
			if c.file.Part != "" && !private {
				// The facade's accessors call the part's, which use
				// its field.
				sym.Facade, sym.Part = c.file.Facade, c.file.Part
				if sym.JvmField {
					c.errorf(d.Find("", "JvmField").P, "INAPPLICABLE_JVM_FIELD", "JvmField cannot be applied to top level property of a file annotated with JvmMultifileClass")
				}
			}
			sym.Private = d.Visibility == syntax.Private && d.Getter == nil && d.Setter == nil && d.Field == nil &&
				d.DelegateOf == nil && !sym.Const && !sym.JvmField
			d.Sym = sym
			if alt {
				addAlt(prev, sym)
			}
			if dup && prev.Alt != nil {
				continue // the pair stays
			}
			if private {
				if c.fileVars == nil {
					c.fileVars = map[string]*types.VarSym{}
				}
				c.fileVars[d.Name] = sym
				c.pkg.PrivateVars[d.Name] = sym
			} else {
				c.pkg.Vars[d.Name] = sym
			}
		case *syntax.TypeAliasDecl:
			if _, dup := c.pkg.Classes[d.Name]; dup {
				c.errorf(d.P, "CLASSIFIER_REDECLARATION", "redeclaration: typealias %s", d.Name)
			} else if _, dup := c.pkg.Aliases[d.Name]; dup {
				c.errorf(d.P, "CLASSIFIER_REDECLARATION", "redeclaration: typealias %s", d.Name)
			}
			// The name stays the first declaration's, as kotlinc resolves it.
			if a := c.declareAlias(d, nil); c.pkg.Aliases[d.Name] == nil && c.pkg.Classes[d.Name] == nil {
				c.pkg.Aliases[d.Name] = a
			}
		case *syntax.ClassDecl:
			_, dup := c.pkg.Classes[d.Name]
			dup = (dup || c.pkg.Aliases[d.Name] != nil) && d.Name != noName
			if dup {
				c.errorf(d.P, "CLASSIFIER_REDECLARATION", "redeclaration: class %s", d.Name)
			}
			if d.Companion {
				c.errorf(d.P, "WRONG_MODIFIER_CONTAINING_DECLARATION", "modifier 'companion' is only allowed on objects in classes")
			}
			if sym := c.declareClass(d, prefix+d.Name, nil); !dup {
				c.pkg.Classes[d.Name] = sym
			}
			c.u.builtinNames = c.u.builtinNames || kotlinTypes[d.Name]
		}
	}
}

// declareClass creates the symbol of a class, an interface or an object,
// and of the classes nested in it. On the JVM, a nested class's name is
// its outer class's, $ and its own: Outer$Nested.
func (c *Checker) declareClass(d *syntax.ClassDecl, name string, outer *types.ClassSym) *types.ClassSym {
	c.funModifiers(d.Modifiers, d.P, "class")
	c.expectMembers(d)
	c.javaRedeclaration(d, name)
	if d.Annotation {
		c.annotationClass(d)
	}
	if d.Value {
		c.valueClass(d)
	}
	sym := new(types.ClassSym)
	*sym = types.ClassSym{Name: name, Methods: map[string][]*types.FunSym{}, Decl: d, Annotation: d.Annotation,
		Value: d.Value && !d.Interface && !d.Object, Fun: d.Fun, Data: d.Data,
		Interface: d.Interface || d.Annotation, Abstract: d.Abstract || d.Interface || d.Annotation || d.Sealed,
		Final:  d.Object || d.Enum || !d.Open && !d.Abstract && !d.Interface && !d.Sealed,
		Object: d.Object, Outer: outer, Nested: map[string]*types.ClassSym{}, Aliases: map[string]*types.AliasSym{}, Sealed: d.Sealed,
		File: c.file.Class()}
	if d.Annotation {
		sym.Retention, sym.Targets = declaredAnnotation(&d.Modifiers)
		sym.TargetsKnown, sym.TargetsRead = true, true
		sym.RecordComponent = recordComponentAnnotation(&d.Modifiers)
		sym.Repeatable = slices.ContainsFunc(d.Annotations, func(a syntax.Annotation) bool {
			switch a.Name {
			case "Repeatable", "kotlin.annotation.Repeatable", "JvmRepeatable", "kotlin.jvm.JvmRepeatable", "java.lang.annotation.Repeatable":
				return a.Target == ""
			}
			return false
		})
	}
	sym.JVMDefault = d.Interface && !c.u.noJVMDefault
	if sym.JVMDefault {
		sym.JVMCompat = c.u.jvmDefaultCompat && d.Find("", "JvmDefaultWithoutCompatibility") == nil ||
			d.Find("", "JvmDefaultWithCompatibility") != nil
	}
	if sym.HasDefaultImpls() {
		c.noDefaultsChecks(d)
	}
	if d.Enum {
		sym.Entries = []string{}
		for _, e := range d.Entries {
			sym.Entries = append(sym.Entries, e.Name)
		}
		if d.Interface || d.Object || d.Data || d.Sealed || d.Open || d.Abstract {
			// At the first modifier that makes it not final, as kotlinc.
			pos := d.P
			for _, w := range d.Written {
				if w.Name == "data" || w.Name == "sealed" || w.Name == "open" || w.Name == "abstract" {
					pos = w.P
					break
				}
			}
			c.errorf(pos, "WRONG_MODIFIER_TARGET", "modifier 'enum' is only allowed on final classes")
		}
		for _, m := range d.Members {
			// An enum may declare abstract members, which its entries
			// implement.
			switch m := m.(type) {
			case *syntax.FunDecl:
				sym.Abstract = sym.Abstract || m.Abstract
			case *syntax.PropDecl:
				sym.Abstract = sym.Abstract || m.Abstract
			}
		}
	}
	if d.Sealed && (d.Object || d.Open || d.Data) {
		c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifier 'sealed' is only allowed on classes and interfaces")
	}
	if d.Object && (d.Open || d.Abstract) {
		c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifiers open and abstract are not allowed on objects")
	}
	if d.Data && (d.Open || d.Abstract || d.Interface) {
		c.errorf(d.P, "INCOMPATIBLE_MODIFIERS", "modifier 'data' is incompatible with open, abstract and interfaces")
	}
	if d.Object && len(d.TypeParams) > 0 {
		c.errorf(d.P, "TYPE_PARAMETERS_IN_OBJECT", "an object can't have type parameters")
	}
	olds := make([]*types.TypeParamSym, len(d.TypeParams))
	for i, tp := range d.TypeParams {
		if tp.Sym != nil && tp.Sym.Owner == sym {
			olds[i] = tp.Sym // the class is declared again: so are they
		}
	}
	sym.TypeParams = c.declareTypeParams(d.TypeParams, sym, true)
	for i, old := range olds {
		if old != nil {
			old.Redeclare(sym.TypeParams[i])
			sym.TypeParams[i], d.TypeParams[i].Sym = old, old
		}
	}
	if d.Inner {
		c.declareInner(d, sym, outer)
	}
	d.Sym = sym
	c.classes = append(c.classes, d)
	for _, m := range d.Members {
		if ad, ok := m.(*syntax.TypeAliasDecl); ok {
			if sym.Nested[ad.Name] != nil || sym.Aliases[ad.Name] != nil {
				c.errorf(ad.P, "REDECLARATION", "redeclaration: typealias %s", ad.Name)
			}
			sym.Aliases[ad.Name] = c.declareAlias(ad, sym)
			continue
		}
		md, ok := m.(*syntax.ClassDecl)
		if !ok {
			continue
		}
		if md.EnumEntry {
			// An entry's class is a subclass of the enum, which its name
			// doesn't refer to.
			sym.Final = false
			c.declareClass(md, name+"$"+md.Name, sym)
			continue
		}
		if _, dup := sym.Nested[md.Name]; (dup || sym.Aliases[md.Name] != nil) && md.Name != noName {
			c.errorf(md.P, "REDECLARATION", "redeclaration: class %s", md.Name)
		}
		n := c.declareClass(md, name+"$"+md.Name, sym)
		sym.Nested[md.Name] = n
		c.u.builtinNames = c.u.builtinNames || kotlinTypes[md.Name]
		if md.Companion {
			switch {
			case d.Object:
				c.errorf(md.P, "WRONG_MODIFIER_CONTAINING_DECLARATION", "a companion object is not allowed in an object")
			case sym.Companion != nil:
				c.errorf(md.P, "MANY_COMPANION_OBJECTS", "only one companion object is allowed in a class")
			default:
				sym.Companion, n.CompanionOf = n, sym
			}
		}
	}
	return sym
}

// declFacade returns the class that calls of a top-level function or
// accessor with visibility vis go to: the file's facade, or for a file
// that is a part of a multi-file class, the class for one that isn't
// private, which calls the part's.
func (c *Checker) declFacade(vis syntax.Visibility) string {
	if c.file.Part != "" && vis == syntax.Private {
		return c.file.Part
	}
	return c.file.Facade
}

// partSuffix returns the end of the JVM name of a top-level function or
// accessor with visibility vis: for a private one of a multi-file class's
// part, $ and the part's simple name, as kotlinc names them, so that the
// parts' private functions don't clash.
func (c *Checker) partSuffix(vis syntax.Visibility) string {
	if c.file.Part == "" || vis != syntax.Private {
		return ""
	}
	return "$" + c.file.Part[strings.LastIndexByte(c.file.Part, '/')+1:]
}

// topFuns returns the program's top-level functions that a simple name
// can call, in Kotlin's order: explicit imports, the file's package, then
// star imports. An explicit import from the class path hides them.
func (c *Checker) topFuns(name string) []*types.FunSym {
	if levels := c.topFunLevels(name); len(levels) > 0 {
		return levels[0]
	}
	return nil
}

// topFunsFor is topFuns for call x: as in Kotlin, a level whose functions
// can't take the arguments' types gives way to the next one that can, as
// kotlinx.coroutines.time's delay(Duration) to kotlinx.coroutines'
// delay(Long) for delay(duration.coerceToMillis()).
func (c *Checker) topFunsFor(name string, x *syntax.Call) []*types.FunSym {
	levels := c.topFunLevels(name)
	switch len(levels) {
	case 0:
		return nil
	case 1:
		return levels[0]
	}
	ts := c.argTypes(x)
	for _, fs := range levels {
		if slices.ContainsFunc(fs, func(f *types.FunSym) bool { return c.mayTake(f, x) && c.takeTypes([]*types.FunSym{f}, x, ts) }) {
			return fs
		}
	}
	return levels[0]
}

// topFunLevels returns the levels of topFuns that have functions named
// name, in order.
func (c *Checker) topFunLevels(name string) [][]*types.FunSym {
	var levels [][]*types.FunSym
	if fs := nonExt(c.userFuns[name]); len(fs) > 0 {
		levels = append(levels, fs)
	}
	if _, ok := c.callableImport(name); ok || len(c.funImports[name]) > 0 {
		return levels
	}
	if fs := nonExt(c.funsOf(c.pkg, name)); len(fs) > 0 {
		levels = append(levels, fs)
	}
	cls, ok := c.imports[name]
	if !ok && !c.renamedAway(c.pkg.Name, name) {
		cls = c.pkg.Classes[name]
	}
	if cls != nil && !cls.Object && constructible(cls) {
		// A class imported explicitly or of the file's package comes
		// before the star imports: its constructor is called.
		return levels
	}
	var fs []*types.FunSym
	for _, p := range c.userStars {
		fs = append(fs, nonExt(c.funsOf(p, name))...)
	}
	if len(fs) > 0 {
		levels = append(levels, fs)
	}
	return levels
}

// visible leaves out the private top-level functions of other files,
// which aren't candidates for call x, unless no other may take it: then
// the call reports that it can't access them.
func (c *Checker) visible(fs []*types.FunSym, x *syntax.Call) []*types.FunSym {
	if !slices.ContainsFunc(fs, c.hiddenFun) || !slices.ContainsFunc(fs, func(f *types.FunSym) bool { return !c.hiddenFun(f) && c.mayTake(f, x) }) {
		return fs
	}
	return slices.DeleteFunc(slices.Clone(fs), c.hiddenFun)
}

// hiddenFun reports whether the code can't see function f: another
// file's private top-level function, or a class's private or protected
// member extension.
func (c *Checker) hiddenFun(f *types.FunSym) bool {
	return !c.funVisible(f)
}

// topVar returns the program's top-level property that a simple name
// refers to, in the same order, or nil.
func (c *Checker) topVar(name string) *types.VarSym {
	return c.propAlt(c.topVar1(name))
}

func (c *Checker) topVar1(name string) *types.VarSym {
	if v, ok := c.userVars[name]; ok {
		return v
	}
	if c.valueImport(name) {
		return nil // an explicitly imported member comes first
	}
	if c.renamedAway(c.pkg.Name, name) {
		return c.topVarOutside(name)
	}
	if v, ok := c.fileVars[name]; ok {
		return v
	}
	if v, ok := c.pkg.Vars[name]; ok {
		return v
	}
	if v := c.topVarOutside(name); v != nil {
		return v
	}
	if v, ok := c.pkg.PrivateVars[name]; ok {
		return v // another file's, which checkTopVar reports
	}
	return nil
}

// topVarOutside is topVar1 below the file's package: the star imports,
// then the default imports.
func (c *Checker) topVarOutside(name string) *types.VarSym {
	for _, p := range c.userStars {
		if v, ok := p.Vars[name]; ok && !c.renamedAway(p.Name, name) {
			return v
		}
	}
	if c.u.ext.kotlin {
		// A Kotlin library's, by a star import, then the standard
		// library's default imports: DEFAULT_BUFFER_SIZE.
		for _, r := range c.starPkgs() {
			if c.renamedAway(r.name, name) {
				continue
			}
			if v := c.u.ext.pkgVarIn(r, name); v != nil {
				return v
			}
		}
		for _, r := range c.u.ext.defaultRefs() {
			if c.renamedAway(r.name, name) {
				continue
			}
			if v := c.u.ext.pkgVarIn(r, name); v != nil {
				return v
			}
		}
	}
	return nil
}

// starVarAmbiguous reports whether v, a top-level property of the
// program's packages that one star import gives, is also, as another
// property, given by another: as in Kotlin, the use is ambiguous. So is
// the file's private property that another file of its package declares
// public.
func (c *Checker) starVarAmbiguous(name string, v *types.VarSym) bool {
	if v.Kind != types.Global {
		return false
	}
	if w, ok := c.pkg.Vars[name]; ok && w != v && w.Facade != v.Facade && w.Alt == nil && v.Alt == nil && len(w.Contexts) == 0 && len(v.Contexts) == 0 && c.fileVars[name] == v {
		// The file's private property and another file's public one of
		// the package, a redeclaration that a use doesn't resolve.
		return true
	}
	mine, others := false, false
	for _, p := range c.userStars {
		if w, ok := p.Vars[name]; ok && !c.renamedAway(p.Name, name) && c.propVisible(w) {
			if w == v {
				mine = true
			} else {
				others = true
			}
		}
	}
	return mine && others
}

// libraryVar reports whether v is a top-level property of a library, which
// a star import gives, rather than of the program.
func (c *Checker) libraryVar(v *types.VarSym) bool {
	_, ok := v.Decl.(*syntax.PropDecl)
	return !ok
}

func (c *Checker) resolveSignatures() {
	for _, d := range c.file.Decls {
		switch d := d.(type) {
		case *syntax.FunDecl:
			c.resolveFun(d, nil)
		case *syntax.PropDecl:
			c.resolveProp(d, nil)
		}
	}
	for _, d := range c.classes {
		c.lookupCls = d.Sym
		c.resolveClass(d)
	}
	c.lookupCls = nil
}

func (c *Checker) resolveFun(d *syntax.FunDecl, owner *types.ClassSym) {
	sym := d.Sym
	if sym == nil {
		sym = &types.FunSym{Name: d.Name, JVMName: jvmName(&d.Modifiers, ""), Owner: owner, Decl: d, Hidden: d.Hidden(),
			Module: c.internal(&d.Modifiers, owner, ""), Private: privateMethod(&d.Modifiers, owner)}
		d.Sym = sym
	}
	sym.Throws = c.throws(&d.Modifiers)
	if d.Plugin {
		// A plugin's types, as serialization's KSerializer<C<T>> of a
		// generic class C<T : Any> for a T without the bound, aren't
		// checked, as kotlinc's plugins write IR.
		saved := c.noBoundChecks
		c.noBoundChecks = true
		defer func() { c.noBoundChecks = saved }()
	}
	if d.Annotation {
		what := "member function"
		if owner == nil {
			what = "top level function"
		}
		c.errorf(d.PosOf("annotation", d.P), "WRONG_MODIFIER_TARGET", "modifier 'annotation' is not applicable to '%s'", what)
	}
	sym.TypeParams = c.declareTypeParams(d.TypeParams, sym, false)
	c.tparams = funTypeParams(sym, owner)
	defer func() { c.tparams = nil }()
	c.resolveBounds(d.TypeParams)
	if d.Recv != nil {
		c.declareRecv(d)
		sym.NoInferRecv = noInfer(d.Recv)
	}
	c.declareContexts(d, sym)
	c.memberModifiers(d.Modifiers, owner, d.P, "function '"+d.Name+"'")
	if d.Find("", "JvmStatic") != nil {
		switch {
		case owner == nil || !owner.Object || owner.Anonymous:
			c.errorf(d.P, "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "only members in named objects and companion objects can be annotated with '@JvmStatic'")
		case d.External && owner.CompanionOf != nil && owner.CompanionOf.Interface:
			c.errorf(d.P, "JVM_STATIC_ON_EXTERNAL_IN_INTERFACE", "'@JvmStatic' annotation cannot be used on 'external' members of interface companions")
		case owner.CompanionOf != nil && owner.CompanionOf.Interface && d.Visibility != syntax.Public:
			// JVM_STATIC_ON_NON_PUBLIC_MEMBER: an interface's static
			// methods are public.
			c.errorf(d.Find("", "JvmStatic").P, "JVM_STATIC_ON_NON_PUBLIC_MEMBER", jvmStaticNonPublic)
		case owner.CompanionOf != nil:
			// A static method of the outer class calls it: see staticStubs.
		case d.Override:
			c.errorf(d.P, "OVERRIDE_CANNOT_BE_STATIC", "override member cannot be '@JvmStatic' in an object")
		default:
			// Only a static method of the object's class, as kotlinc
			// writes it.
			sym.Static = true
		}
	}
	bodyless := d.Body == nil && d.ExprBody == nil
	sym.Abstract = d.Abstract || owner != nil && owner.Interface && bodyless
	sym.Final = owner == nil || isFinal(d.Modifiers, owner)
	sym.Operator, sym.Infix = d.Operator, d.Infix
	// Written bare under import kotlin.internal.*, as kotlinx.coroutines does.
	sym.LowPriority = d.Find("", "internal.LowPriorityInOverloadResolution") != nil || d.Find("", "LowPriorityInOverloadResolution") != nil
	sym.Suspend = d.Suspend && c.coroutines(d.P)
	switch {
	case d.External:
		sym.External = c.external(d, owner, d.Abstract, d.P) && bodyless
	case sym.Abstract && !bodyless:
		c.errorf(d.P, "ABSTRACT_FUNCTION_WITH_BODY", "an abstract function cannot have a body")
	case !sym.Abstract && bodyless && !d.Expect:
		name := "NON_ABSTRACT_FUNCTION_WITH_NO_BODY"
		if owner == nil {
			name = "NON_MEMBER_FUNCTION_NO_BODY"
		}
		c.errorf(d.P, name, "function '%s' must have a body", d.Name)
	case owner != nil && owner.Interface && bodyless && !d.Abstract && d.Visibility == syntax.Private:
		// Abstract, as it has no body, but no class can implement it.
		c.errorf(modPos(d.Written, "private", d.P), "PRIVATE_FUNCTION_WITH_NO_BODY", "private function '%s' in an interface must have a body", d.Name)
	}
	c.paramClashes(d.Contexts, d.Params)
	for _, p := range d.Params {
		p.Sym = c.paramSym(p, c.resolveType(p.Type), p)
		sym.Params = append(sym.Params, p.Sym)
	}
	c.checkVarargs(d.Params)
	c.composeFun(d, owner)
	if d.Once != nil {
		sym.Once = make([]bool, len(d.Params))
		for i, p := range d.Params {
			sym.Once[i] = d.Once[p.Name]
		}
	}
	if d.InPlace != nil {
		sym.InPlace = make([]bool, len(d.Params))
		for i, p := range d.Params {
			sym.InPlace[i] = d.InPlace[p.Name]
		}
	}
	if d.AtLeastOnce != nil {
		sym.AtLeastOnce = make([]bool, len(d.Params))
		for i, p := range d.Params {
			sym.AtLeastOnce[i] = d.AtLeastOnce[p.Name]
		}
	}
	for _, e := range d.Calls {
		for i, p := range d.Params {
			if p.Name == e.Param && e.Kind == "AT_MOST_ONCE" {
				if sym.AtMostOnce == nil {
					sym.AtMostOnce = make([]bool, len(d.Params))
				}
				sym.AtMostOnce[i] = true
			}
		}
	}
	c.contractEffects(d, sym)
	if d.Infix {
		c.checkInfix(d, owner)
	}
	switch {
	case d.Ret != nil:
		sym.Ret, sym.Resolved = c.resolveType(d.Ret), true
		sym.NoInferRet = noInfer(d.Ret) // In<@NoInfer E> too
	case d.ExprBody == nil:
		sym.Ret, sym.Resolved = types.UnitType, true
	default:
		sym.Infer = c.lazily(&sym.Resolved, func() { c.inferFun(d) })
	}
	if d.Operator {
		c.checkOperatorDecl(d, owner)
	}
	if d.Inline {
		c.inlineFun(d, owner)
		c.nothingToInline(d)
	}
	c.inlineDecl(d, false)
	for _, tp := range d.TypeParams {
		switch {
		case !tp.Reified:
		case !d.Inline:
			c.errorf(tp.P, "REIFIED_TYPE_PARAMETER_NO_INLINE", "only type parameters of inline functions can be reified")
		case d.Override:
			// REIFIED_TYPE_PARAMETER_IN_OVERRIDE: a call through the
			// overridden function couldn't pass the type.
			c.errorf(tp.P, "REIFIED_TYPE_PARAMETER_IN_OVERRIDE", "override by a function with reified type parameter")
		case virtualMember(d.Modifiers, owner):
			// Reported as a virtual inline member.
		case owner != nil && !copiedMember(d.Modifiers, owner):
			c.errorf(tp.P, "REIFIED_TYPE_PARAMETER_NO_INLINE", "only type parameters of inline functions can be reified") // an open member isn't inlined
		}
	}
}

// paramSym creates the symbol of a function's or constructor's parameter
// of declared type t. A vararg parameter's type is an array of t.
func (c *Checker) paramSym(p *syntax.Param, t types.Type, decl any) *types.VarSym {
	sym := &types.VarSym{Name: p.Name, Type: t, Kind: types.Param, Decl: decl, Default: p.Default != nil,
		UnsafeVariance: p.Type != nil && p.Type.UnsafeVariance, NoInfer: noInfer(p.Type), Exact: p.Type != nil && p.Type.Exact}
	if p.External {
		c.errorf(p.ExternalP, "WRONG_MODIFIER_TARGET", "modifier 'external' is not applicable to 'value parameter'")
	}
	if p.Vararg {
		if t.K == types.Class && t.C.Value && !isUnsigned(t) {
			c.errorf(p.P, "FORBIDDEN_VARARG_PARAMETER_TYPE", "prohibited vararg parameter type '%s'", t)
		}
		if nothingLike(t) {
			c.errorf(varargPos(p), "FORBIDDEN_VARARG_PARAMETER_TYPE", "forbidden vararg parameter type: %s", t)
		}
		sym.Vararg, sym.Type = true, types.VarargArray(t)
		if isUnsigned(t) && !t.N {
			// An unsigned array: UIntArray for UInt.
			sym.Type = types.InvalidType
			if a := c.u.ext.class(t.C.Name + "Array"); a != nil {
				sym.Type = types.ClassType(a)
			}
		}
	}
	return sym
}

// checkVarargs checks that at most one parameter is a vararg: of more,
// it reports each, as kotlinc does.
func (c *Checker) checkVarargs(ps []*syntax.Param) {
	n := 0
	for _, p := range ps {
		if p.Vararg {
			n++
		}
	}
	if n < 2 {
		return
	}
	for _, p := range ps {
		if p.Vararg {
			c.errorf(p.P, "MULTIPLE_VARARG_PARAMETERS", "multiple vararg-parameters are prohibited")
		}
	}
}

// memberModifiers checks the inheritance modifiers of a declaration.
func (c *Checker) memberModifiers(m syntax.Modifiers, owner *types.ClassSym, p syntax.Pos, what string) {
	switch {
	case owner == nil && (m.Open || m.Abstract || m.Override):
		c.errorf(p, "WRONG_MODIFIER_TARGET", "modifiers open, abstract and override are only allowed on members of classes")
	case owner != nil && m.Abstract && !owner.Abstract:
		c.errorf(p, "ABSTRACT_PROPERTY_IN_NON_ABSTRACT_CLASS", "abstract %s in non-abstract class '%s'", what, owner.DisplayName())
	}
}

// external reports the errors in an external function or accessor d of
// class owner, or of the top level if it is nil, and whether it has none.
// abstract is set if it or its property is abstract, declared at at.
func (c *Checker) external(d *syntax.FunDecl, owner *types.ClassSym, abstract bool, at syntax.Pos) bool {
	ok := true
	report := func(p syntax.Pos, name, msg string) {
		c.errorf(p, name, "%s", msg)
		ok = false
	}
	switch {
	case abstract:
		report(at, "EXTERNAL_DECLARATION_CANNOT_BE_ABSTRACT", "external declaration cannot be abstract")
	case owner != nil && owner.Interface:
		report(d.ExternalP, "EXTERNAL_DECLARATION_IN_INTERFACE", "members of interfaces cannot be external")
	case d.Inline:
		report(d.ExternalP, "EXTERNAL_DECLARATION_CANNOT_BE_INLINED", "inline functions cannot be external")
	}
	if hasBody(d) {
		report(d.ExternalP, "EXTERNAL_DECLARATION_CANNOT_HAVE_BODY", "external declaration cannot have a body")
	}
	return ok
}

// externalAccessors reports the errors in property d's external accessors,
// and marks those without errors external.
func (c *Checker) externalAccessors(d *syntax.PropDecl, owner *types.ClassSym) {
	reported := false // that the property is abstract
	for _, a := range []*syntax.FunDecl{d.Getter, d.Setter} {
		if a == nil || !a.External || a.Sym == nil {
			continue
		}
		ok := c.external(a, owner, d.Abstract && !reported, d.P)
		reported = true
		a.Sym.External = ok && !d.Abstract && !hasBody(a)
	}
}

// copiedMember reports whether calls of an inline member with these
// modifiers copy its body, as it can't be overridden: a final member of a
// class or object, or a private one of an interface (whose other members
// are open).
func copiedMember(m syntax.Modifiers, owner *types.ClassSym) bool {
	if owner.Interface {
		return m.Visibility == syntax.Private
	}
	return isFinal(m, owner)
}

// isFinal reports whether a member with these modifiers can't be
// overridden: members are final unless open, abstract, or an override not
// marked final; interface members never are.
func isFinal(m syntax.Modifiers, owner *types.ClassSym) bool {
	if owner.Interface {
		return false
	}
	return !m.Open && !m.Abstract && !(m.Override && !m.Final)
}

// privateField reports whether the private properties of class cls are
// only fields: not in interfaces, and not in value classes, whose
// properties are static methods.
func privateField(cls *types.ClassSym) bool {
	return !cls.Interface && !cls.Value
}

// accessorName returns the JVM name of the accessor, target "get" or
// "set", of a property of modifiers m and name, declared in class owner:
// @JvmName's, or for a record's, whose accessors are named as their
// properties, as kotlinc writes them, the property's; or "" for the
// default one.
func accessorName(m *syntax.Modifiers, target, name string, owner *types.ClassSym) string {
	if n := jvmName(m, target); n != "" || !isRecord(owner) {
		return n
	}
	return name
}

// jvmName returns the name that @JvmName, with the use-site target
// target, gives a declaration on the JVM, or "".
func jvmName(m *syntax.Modifiers, target string) string {
	if a := m.Find(target, "JvmName"); a != nil {
		if s, ok := a.Str("name"); ok {
			return s
		}
	}
	return ""
}

func (c *Checker) resolveProp(d *syntax.PropDecl, owner *types.ClassSym) {
	if g := d.Getter; g != nil && g.Ret != nil && d.Type == g.Ret && d.Init != nil {
		// val x = init get(): T: the parsers give x the getter's type,
		// for val x get(): T { ... }, but one with an initializer is
		// of its initializer's type, which the getter's must be.
		d.Type = nil
	}
	c.backingFieldDecl(d, owner)
	if d.Recv != nil {
		c.resolveExtProp(d)
		return
	}
	sym := d.Sym
	if sym == nil {
		sym = &types.VarSym{Name: d.Name, Kind: types.Prop, Mutable: d.Mutable, Owner: owner, Decl: d,
			Module: c.internal(&d.Modifiers, owner, ""), JVMGetter: accessorName(&d.Modifiers, "get", d.Name, owner),
			JVMSetter: accessorName(&d.Modifiers, "set", d.Name, owner)}
		d.Sym = sym
	}
	if owner != nil {
		c.tparams = owner.TypeParams
		defer func() { c.tparams = nil }()
	}
	c.memberModifiers(d.Modifiers, owner, d.P, "property '"+d.Name+"'")
	c.inlineProp(d, owner)
	c.funModifiers(d.Modifiers, d.P, "property")
	if d.Find("", "JvmStatic") != nil {
		switch {
		case owner == nil || !owner.Object || owner.Anonymous:
			c.errorf(d.P, "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "only members in named objects and companion objects can be annotated with '@JvmStatic'")
		case d.Override && owner.CompanionOf == nil:
			c.errorf(d.P, "OVERRIDE_CANNOT_BE_STATIC", "override member cannot be '@JvmStatic' in an object")
		default:
			sym.JvmStatic = true
			sym.StaticGetter, sym.StaticSetter = true, d.Mutable
		}
	} else if owner == nil || !owner.Object || owner.Anonymous || d.Override && owner.CompanionOf == nil {
		// @get:JvmStatic, or @JvmStatic on an accessor.
		as := []*syntax.Annotation{d.Find("get", "JvmStatic"), d.Find("set", "JvmStatic")}
		for _, g := range []*syntax.FunDecl{d.Getter, d.Setter} {
			if g != nil {
				as = append(as, g.Find("", "JvmStatic"))
			}
		}
		msg := "only members in named objects and companion objects can be annotated with '@JvmStatic'"
		if owner != nil && owner.Object && !owner.Anonymous {
			msg = "override member cannot be '@JvmStatic' in an object"
		}
		for _, a := range as {
			if a != nil {
				c.errorf(a.P, "JVM_STATIC_NOT_IN_OBJECT_OR_COMPANION", "%s", msg)
				break
			}
		}
	} else {
		sym.StaticGetter = d.Find("get", "JvmStatic") != nil
		sym.StaticSetter = d.Mutable && d.Find("set", "JvmStatic") != nil
	}
	if d.Const && (d.Getter != nil || d.AccessorP.Line != 0) {
		p := d.AccessorP
		if p.Line == 0 {
			p = d.Getter.P
		}
		c.errorf(p, "CONST_VAL_WITH_GETTER", "const 'val' should not have a getter")
	}
	if owner != nil {
		// kc doesn't support const outside objects, which is an error.
		sym.Const = d.Const && owner.Object
		if d.Const && (!owner.Object || owner.Anonymous) {
			c.errorf(modPos(d.Written, "const", d.P), "CONST_VAL_NOT_TOP_LEVEL_OR_OBJECT", "const 'val' are only allowed on top level, in named objects, or in companion objects")
		}
		sym.Private = !sym.Const && d.Visibility == syntax.Private && privateField(owner) && d.Getter == nil && d.Setter == nil && d.Field == nil
		sym.JvmField = !sym.Private && d.Find("", "JvmField") != nil && !owner.Interface && d.Getter == nil && d.Field == nil
		// Also through a typealias of JvmStatic.
		if a := c.findAnnotation(d.Annotations, "", "JvmStatic", "kotlin/jvm/JvmStatic"); a != nil && owner.Object && !owner.Anonymous && (sym.JvmField || d.Const) {
			c.errorf(a.P, "JVM_STATIC_ON_CONST_OR_JVM_FIELD", "'@JvmStatic' annotation is useless for const or '@JvmField' properties")
		}

	}
	sym.Abstract = d.Abstract || owner != nil && owner.Interface && d.Init == nil && d.Getter == nil && d.Setter == nil
	sym.Final = owner == nil || isFinal(d.Modifiers, owner)
	if d.Field == nil {
		sym.FieldUsed = getterField(d) || usesField(d.Setter)
		// private set: no setter method, as with kotlinc.
		sym.SetterPrivate = d.Mutable && d.Setter == nil && d.SetterVis == syntax.Private && !sym.Private && !sym.JvmField
	}
	if d.SetterVis == syntax.Internal && jvmName(&d.Modifiers, "set") == "" {
		sym.SetterModule = c.internal(&syntax.Modifiers{Visibility: syntax.Internal}, owner, "")
	}
	// A property with context parameters has no field, but one whose
	// accessors would need one is reported as such (propContexts), and
	// is checked as if it had one, as kotlinc does.
	fieldUsed := sym.FieldUsed && len(d.Contexts) == 0 // field is unresolved in the accessors of one with contexts
	// An accessor without a body is a default one, which reads or writes
	// the field, unless it is (wrongly) abstract, as in kotlinc's
	// hasBackingField.
	defGetter := d.Getter == nil && !abstractAccessor(d, false)
	defSetter := d.Mutable && d.Setter == nil && !abstractAccessor(d, true)
	hasField := !sym.Abstract && (defGetter || defSetter || fieldUsed)
	ext := d.Getter != nil && d.Getter.External || d.Setter != nil && d.Setter.External
	if ext && !sym.Abstract && (owner == nil || !owner.Interface) {
		// kotlinc gives the property a field, which its external
		// accessors don't use: it needn't be initialized.
		sym.FieldUsed = true
	}
	if a := cmp.Or(d.Find("", "JvmStatic"), d.Find("get", "JvmStatic"), d.Find("set", "JvmStatic")); ext && a != nil && owner != nil && owner.CompanionOf != nil && owner.CompanionOf.Interface {
		c.errorf(a.P, "JVM_STATIC_ON_EXTERNAL_IN_INTERFACE", "'@JvmStatic' annotation cannot be used on 'external' members of interface companions")
	} else if owner != nil && owner.CompanionOf != nil && owner.CompanionOf.Interface {
		c.jvmStaticInInterfaceCompanion(d)
	}
	if d.Lateinit {
		if sym.Abstract && d.Mutable && d.Field == nil {
			c.errorf(d.P, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on abstract properties")
		} else {
			c.lateinitChecks(d.P, d.Mutable, d.Init != nil, d.Getter != nil || d.Setter != nil || d.Field != nil, types.InvalidType)
		}
		sym.Lateinit = true
	}
	if owner != nil && owner.Interface && d.Visibility == syntax.Private && !d.Abstract && d.Init == nil && d.Getter == nil && d.Field == nil {
		// Abstract, as it has no value, but no class can implement it.
		c.errorf(modPos(d.Written, "private", d.P), "PRIVATE_PROPERTY_IN_INTERFACE", "abstract property in an interface cannot be private")
	}
	switch {
	case d.Abstract && ext:
		// Reported with the accessors, by externalAccessors.
	case sym.Abstract && d.Field == nil && (d.Init != nil || d.Getter != nil || d.Setter != nil):
		name := "ABSTRACT_PROPERTY_WITH_INITIALIZER"
		if d.Init == nil && d.Getter != nil {
			name = "ABSTRACT_PROPERTY_WITH_GETTER"
		} else if d.Init == nil {
			name = "ABSTRACT_PROPERTY_WITH_SETTER"
		}
		c.errorf(d.P, name, "an abstract property cannot have an initializer or accessors")
	case owner != nil && owner.Interface && d.Init != nil:
		c.errorf(d.Init.Pos(), "PROPERTY_INITIALIZER_IN_INTERFACE", "property initializers are not allowed in interfaces")
	case d.Field != nil && owner != nil && owner.Interface:
		c.errorf(d.P, "DELEGATED_PROPERTY_IN_INTERFACE", "delegated properties are not allowed in interfaces")
	case d.Field != nil && d.Abstract:
		c.errorf(d.P, "ABSTRACT_DELEGATED_PROPERTY", "this property cannot be abstract and delegated")
	case owner != nil && owner.Interface && hasField:
		c.errorf(d.P, "BACKING_FIELD_IN_INTERFACE", "property in an interface cannot have a backing field")
	case d.Init != nil && !hasField && !fieldUsed:
		c.errorf(d.Init.Pos(), "PROPERTY_INITIALIZER_NO_BACKING_FIELD", "initializer is not allowed here because this property has no backing field")
	case d.SetterVis == syntax.Private && d.Mutable && sym.Abstract && d.SetterVisP.Line != 0 && d.Visibility != syntax.Private:
		c.errorf(d.SetterVisP, "PRIVATE_SETTER_FOR_ABSTRACT_PROPERTY", "private setters are not allowed for abstract properties")
	case d.SetterVis == syntax.Private && d.Mutable && !sym.Final && !sym.Abstract && owner != nil && !owner.Final:
		p := d.P
		if d.SetterVisP.Line != 0 {
			p = d.SetterVisP // at the modifier, as kotlinc
		}
		c.errorf(p, "PRIVATE_SETTER_FOR_OPEN_PROPERTY", "private setters are not allowed for open properties")
	case !sym.Abstract && d.Init == nil && hasField && !d.Lateinit && !d.Expect && (owner != nil || d.BackingField == nil || len(d.Contexts) > 0):
		// A top-level explicit backing field without an initializer is
		// reported as such (backingFieldDecl); a class's, if its
		// constructors don't assign it (definite assignment).
		switch {
		case owner == nil || owner.Interface:
			c.errorf(d.P, "MUST_BE_INITIALIZED", "property must be initialized or be abstract")
		case d.Mutable && d.Setter != nil && hasBody(d.Setter):
			// The constructor's assignment would call the setter.
			c.errorf(d.P, "MUST_BE_INITIALIZED", "property must be initialized")
			c.initReported(sym)
		case !sym.Final && !owner.Final && d.Visibility != syntax.Private:
			// A subclass's override would be assigned instead: an error
			// even where the constructors assign it, which definite
			// assignment names (classAssignment).
			if c.openDeferred == nil {
				c.openDeferred = map[*types.VarSym]bool{}
			}
			c.openDeferred[sym] = true
		}
		// Assigned in the constructor's code, as definite assignment
		// checks.
		sym.Deferred = true
	}
	if g := d.Getter; g != nil {
		g.Sym = &types.FunSym{Name: types.GetterName(d.Name), JVMName: sym.JVMGetter, Owner: owner, Decl: g, Final: sym.Final, Module: sym.Module,
			Private: privateMethod(&d.Modifiers, owner)}
		if owner == nil {
			g.Sym.Facade = c.declFacade(d.Visibility)
		}
		g.AccessorOf = sym
		sym.Getter = g.Sym
		c.composeGetter(d, sym, owner)
	}
	if st := d.Setter; st != nil {
		// Its parameter's type is the property's, once known.
		value := &types.VarSym{Name: st.Params[0].Name, Kind: types.Param, Decl: st.Params[0]}
		st.Params[0].Sym = value
		setter := d.Modifiers
		if d.SetterVis != syntax.Public {
			setter.Visibility = d.SetterVis
		}
		module := sym.Module
		if module == "" {
			module = sym.SetterModule
		}
		st.Sym = &types.FunSym{Name: types.SetterName(d.Name), JVMName: sym.JVMSetter, Owner: owner, Decl: st, Final: sym.Final, Module: module,
			Private: privateMethod(&setter, owner),
			Params:  []*types.VarSym{value}, Ret: types.UnitType, Resolved: true}
		if owner == nil {
			st.Sym.Facade = c.declFacade(setter.Visibility)
		}
		st.AccessorOf = sym
		st.Visibility = d.SetterVis
		sym.Setter = st.Sym
	}
	if g := d.Getter; g != nil && len(d.TypeParams) > 0 {
		// Those of a property with context parameters, which they use.
		g.Sym.TypeParams = c.declareTypeParams(d.TypeParams, g.Sym, false)
		c.tparams = funTypeParams(g.Sym, owner)
		c.overrideBounds = d.Override
		c.resolveBounds(d.TypeParams)
		c.overrideBounds = false
		if d.Setter != nil {
			d.Setter.Sym.TypeParams = g.Sym.TypeParams
		}
	} else if len(d.TypeParams) > 0 {
		// val <T> x = ...: as in K2, its type and initializer see T,
		// which no read could infer (see unusedPropTypeParams).
		tps := c.declareTypeParams(d.TypeParams, sym, false)
		var outer []*types.TypeParamSym
		if owner != nil {
			outer = owner.TypeParams
		}
		c.tparams = append(slices.Clip(tps), outer...)
		defer func() { c.tparams = nil }()
		c.resolveBounds(d.TypeParams)
	}
	c.propContexts(d, sym)
	if d.Recv == nil {
		c.unusedPropTypeParams(d, types.InvalidType, sym.Contexts)
	}
	c.externalAccessors(d, owner)
	switch {
	case d.Type != nil:
		sym.Type, sym.Resolved = c.resolveType(d.Type), true
		if d.Lateinit {
			c.lateinitType(d.P, sym.Type)
		}
		if d.Getter != nil {
			d.Getter.Sym.Ret, d.Getter.Sym.Resolved = sym.Type, true
			unitGetter(d.Getter.Sym)
			c.getterRetType(d)
		}
		if d.Setter != nil {
			d.Setter.Sym.Params[0].Type = sym.Type
			c.setterParamType(d)
		}
	case d.Init == nil && (d.Getter == nil || d.Getter.ExprBody == nil):
		name := "PROPERTY_WITH_NO_TYPE_NO_INITIALIZER"
		if sym.Abstract {
			name = "ABSTRACT_PROPERTY_WITHOUT_TYPE"
		}
		c.errorf(d.P, name, "this property must have a type, be initialized, or have a getter with an expression body")
		sym.Type, sym.Resolved = types.InvalidType, true
		if d.Getter != nil {
			d.Getter.Sym.Ret, d.Getter.Sym.Resolved = types.InvalidType, true
		}
	default:
		sym.Infer = c.lazily(&sym.Resolved, func() { c.inferProp(d) })
	}
	c.backingFieldType(d, owner)
}

// privateMethod reports whether a function or accessor declared with
// modifiers m in class owner, or at the top level if it is nil, is
// private on the JVM, as with kotlinc: an interface's too, if its bodies
// are default methods, not in DefaultImpls. kc keeps those of value
// classes public.
func privateMethod(m *syntax.Modifiers, owner *types.ClassSym) bool {
	return m.Visibility == syntax.Private && (owner == nil || !owner.Value && (!owner.Interface || owner.JVMDefault))
}

// privateCtor reports whether a constructor of class d with modifiers m
// is private on the JVM: a private one, or a sealed class's, as with
// kotlinc. An object's and an enum's are too, but only they call them.
func privateCtor(d *syntax.ClassDecl, m *syntax.Modifiers) bool {
	return !d.Object && !d.Enum && !d.Interface && (m.Visibility == syntax.Private || d.Sealed)
}

func (c *Checker) resolveClass(d *syntax.ClassDecl) {
	cls := d.Sym
	if d.Interface || d.Object || d.Enum && len(d.Secondaries()) == 0 {
		// Their secondary constructors are errors; an enum with
		// secondary constructors has only those.
		d.HasPrimary = true
	}
	if d.Enum && d.CtorMods.Explicit && d.CtorMods.Visibility != syntax.Private {
		c.errorf(d.P, "NON_PRIVATE_CONSTRUCTOR_IN_ENUM", "constructor must be private in enum class")
	}
	if d.CtorMods.External {
		c.errorf(d.CtorMods.ExternalP, "WRONG_MODIFIER_TARGET", "modifier 'external' is not applicable to 'constructor'")
	}
	ctor := &types.FunSym{Name: "<init>", Owner: cls, Ret: cls.This(), Resolved: true, Decl: d,
		Hidden: d.CtorMods.Hidden(), Private: privateCtor(d, &d.CtorMods)}
	if d.HasPrimary {
		d.Ctor = ctor
		cls.Ctor = ctor
	}
	local := d.Local || d.Anonymous
	addProp := func(p *types.VarSym, pos syntax.Pos) {
		if prev := cls.Prop(p.Name); prev != nil {
			if d, ok := p.Decl.(*syntax.PropDecl); ok && (altProp(prev, d) || hiddenFinalProp(prev, d)) {
				addAlt(prev, p)
			} else {
				c.errorf(pos, "REDECLARATION", "conflicting declarations: %s", p.Name)
				if pd, ok := prev.Decl.(*syntax.PropDecl); ok && local && !c.hasErrorAt(pd.P, "conflicting declarations") {
					// And the first, as kotlinc; conflicts does that for
					// the other classes' (see propRedeclarations).
					c.errorf(pd.P, "REDECLARATION", "conflicting declarations: %s", p.Name)
				}
			}
		}
		cls.Props = append(cls.Props, p)
	}
	if d.Interface && (len(d.CtorParams) > 0 || d.WrittenPrimary) {
		c.errorf(d.P, "CONSTRUCTOR_IN_INTERFACE", "an interface may not have a constructor")
	}
	if d.Object && (len(d.CtorParams) > 0 || d.WrittenPrimary) {
		c.errorf(d.P, "CONSTRUCTOR_IN_OBJECT", "constructors are not allowed for objects")
	}
	for _, cp := range d.CtorParams {
		if cp.Const && cp.IsProp {
			c.errorf(modPos(cp.Written, "const", cp.P), "CONST_VAL_NOT_TOP_LEVEL_OR_OBJECT", "const 'val' are only allowed on top level, in named objects, or in companion objects")
		}
		if cp.Lateinit && cp.IsProp {
			c.errorf(modPos(cp.Written, "lateinit", cp.P), "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on primary constructor parameters")
		}
		c.tparams = cls.TypeParams
		cp.Sym = c.paramSym(&cp.Param, c.resolveType(cp.Type), cp)
		c.tparams = nil
		if cls.Annotation {
			c.annotationParam(cls, cp)
			// Its value, the annotation's method of the same name, which
			// returns a KClass as a java.lang.Class.
			cp.PropSym = &types.VarSym{Name: cp.Name, Type: cp.Sym.Type, Kind: types.Prop, Owner: cls, Decl: cp, Resolved: true,
				Abstract: true, JVMGetter: cp.Name}
			addProp(cp.PropSym, cp.P)
			continue
		}
		t := cp.Sym.Type
		if cp.Param.Vararg && d.Data {
			c.errorf(cp.P, "DATA_CLASS_VARARG_PARAMETER", "primary constructor vararg parameters are forbidden for data classes")
		}
		ctor.Params = append(ctor.Params, cp.Sym)
		cls.CtorParams = append(cls.CtorParams, cp.Sym)
		if cp.IsProp {
			cp.PropSym = &types.VarSym{Name: cp.Name, Type: t, Kind: types.Prop, Mutable: cp.Mutable, Owner: cls, Decl: cp, Resolved: true,
				Final: isFinal(cp.Modifiers, cls), Private: cp.Visibility == syntax.Private && privateField(cls),
				Module: c.internal(&cp.Modifiers, cls, ""), JVMGetter: accessorName(&cp.Modifiers, "get", cp.Name, cls),
				JVMSetter: accessorName(&cp.Modifiers, "set", cp.Name, cls)}
			cp.PropSym.JvmField = cp.Find("", "JvmField") != nil && !cp.PropSym.Private
			c.memberModifiers(cp.Modifiers, cls, cp.P, "property '"+cp.Name+"'")
			if cp.Abstract {
				c.errorf(cp.P, "ABSTRACT_PROPERTY_IN_PRIMARY_CONSTRUCTOR_PARAMETERS", "a constructor property cannot be abstract")
			}
			addProp(cp.PropSym, cp.P)
		} else if cp.Open || cp.Abstract || cp.Override {
			c.errorf(cp.P, "WRONG_MODIFIER_TARGET", "modifiers open, abstract and override are only allowed on properties")
		}
	}
	if cls.Value {
		c.valueParam(d)
	}
	ps := make([]*syntax.Param, len(d.CtorParams))
	for i, cp := range d.CtorParams {
		ps[i] = &cp.Param
	}
	c.checkVarargs(ps)
	c.resolveSecondaries(d)
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.PropDecl:
			if m.Recv != nil {
				c.declareMemberExtProp(m, cls)
				continue
			}
			c.resolveProp(m, cls)
			addProp(m.Sym, m.P)
		case *syntax.FunDecl:
			c.resolveFun(m, cls)
			if m.Recv != nil {
				if cls.ExtMethods == nil {
					cls.ExtMethods = map[string][]*types.FunSym{}
					c.u.memberExts = true
				}
				cls.ExtMethods[m.Name] = append(cls.ExtMethods[m.Name], m.Sym)
				continue
			}
			cls.Methods[m.Name] = append(cls.Methods[m.Name], m.Sym)
		}
	}
	if d.Data && !d.Object {
		c.dataMembers(d)
	}
	if d.Enum {
		c.enumMembers(d)
	}
	c.checkClassVariance(d)
	c.checkClassTypeParams(d)
}

// enumMembers declares an enum class's entries, as static fields, and its
// static methods valueOf and values.
func (c *Checker) enumMembers(d *syntax.ClassDecl) {
	cls := d.Sym
	d.EntriesList = c.u.ext.kotlin
	t := types.ClassType(cls)
	cls.Fields = map[string]*types.VarSym{}
	for _, e := range d.Entries {
		if _, dup := cls.Fields[e.Name]; dup {
			c.errorf(e.P, "REDECLARATION", "conflicting declarations: %s", e.Name)
		}
		cls.Fields[e.Name] = &types.VarSym{Name: e.Name, Type: t, Kind: types.Static, Owner: cls, Resolved: true}
	}
	str := &types.VarSym{Name: "value", Type: types.StringType, Kind: types.Param}
	cls.Statics = map[string][]*types.FunSym{
		"valueOf": {{Name: "valueOf", Owner: cls, Static: true, Params: []*types.VarSym{str}, Ret: t, Resolved: true}},
		"values":  {{Name: "values", Owner: cls, Static: true, Ret: types.ArrayOf(t), Resolved: true}},
	}
}

// dataMembers declares the members that a data class gets: componentN for
// each property of the primary constructor, and copy, which takes them
// all, each defaulting to the current value. Codegen writes them, and
// equals, hashCode and toString, unless the class declares them.
func (c *Checker) dataMembers(d *syntax.ClassDecl) {
	cls := d.Sym
	if len(d.CtorParams) == 0 {
		c.errorf(d.P, "DATA_CLASS_WITHOUT_PARAMETERS", "data class must have at least one primary constructor parameter")
	}
	var params []*types.VarSym
	for i, cp := range d.CtorParams {
		if !cp.IsProp {
			c.errorf(cp.P, "DATA_CLASS_NOT_PROPERTY_PARAMETER", "data class primary constructor must only have property (val / var) parameters")
			continue
		}
		params = append(params, &types.VarSym{Name: cp.Name, Type: cp.Sym.Type, Kind: types.Param, Default: true})
		name := fmt.Sprintf("component%d", i+1)
		if len(cls.Methods[name]) == 0 {
			// With the property's visibility: component2$module for an
			// internal one.
			cls.Methods[name] = []*types.FunSym{{Name: name, Owner: cls, Ret: cp.PropSym.Type, Resolved: true, Final: true, Operator: true,
				Private: privateMethod(&cp.Modifiers, cls), Protected: cp.Visibility == syntax.Protected, Module: c.internal(&cp.Modifiers, cls, "")}}
		}
	}
	if !declaresCopy(cls, len(params)) && len(params) == len(d.CtorParams) {
		copy := &types.FunSym{Name: "copy", Owner: cls, Params: params, Ret: cls.This(), Resolved: true, Final: true}
		if d.Find("", "ConsistentCopyVisibility") != nil {
			// With the constructor's visibility: copy$module for an
			// internal one.
			copy.Private = d.CtorMods.Visibility == syntax.Private
			copy.Protected = d.CtorMods.Visibility == syntax.Protected
			if d.CtorMods.Visibility == syntax.Internal {
				copy.Module = c.u.module // also for a @PublishedApi constructor's
			}
		}
		cls.Methods["copy"] = append(cls.Methods["copy"], copy)
	}
}

// declaresCopy reports whether data class cls declares a copy with n
// parameters, which takes the place of the one the compiler would
// generate. A copy with other parameters, as GMTDate's copy(), is an
// overload of it.
func declaresCopy(cls *types.ClassSym, n int) bool {
	for _, f := range cls.Methods["copy"] {
		if len(f.Params) == n {
			return true
		}
	}
	return false
}

// boundDNN is a T & Any in a bound, and its T.
type boundDNN struct {
	ref *syntax.TypeRef
	p   *types.TypeParamSym
}

// defNotNull resolves an intersection type, which Kotlin allows only as
// a definitely non-nullable type, T & Any, with kotlinc's messages.
func (c *Checker) defNotNull(ref *syntax.TypeRef) types.Type {
	left := *ref
	left.And, left.Left = nil, nil
	// (T & Any)?, whose ? follows the &, makes the whole type nullable.
	nullable := ref.Nullable && ref.And.P.Before(ref.Quest)
	if nullable {
		left.Nullable, left.Quest, left.Redundant = false, syntax.Pos{}, syntax.Pos{}
	}
	if ref.Left != nil {
		left = *ref.Left
	}
	t := c.resolveType(&left)
	and := c.resolveType(ref.And)
	// As K2, each part is checked on its own; an intersection is neither
	// a type parameter nor Any.
	badRight := ref.And.And != nil || and.K != types.Invalid && and != types.AnyType
	badLeft := ref.Left != nil || t.K != types.Invalid && (!t.IsParam() || t.N || t.D || !t.Param().NullableBound())
	if badRight {
		c.errorf(ref.And.P, "INCORRECT_RIGHT_COMPONENT_OF_INTERSECTION", "intersection types are supported only for definitely non-nullable types: right part must be non-nullable 'Any'")
	}
	if badLeft {
		c.errorf(ref.P, "INCORRECT_LEFT_COMPONENT_OF_INTERSECTION", "intersection types are supported only for definitely non-nullable types: left part must be a type parameter with nullable bounds")
	}
	switch {
	case badLeft || badRight || t.K == types.Invalid || and.K == types.Invalid:
		return types.InvalidType
	case nullable:
		c.errorf(ref.P, "NULLABLE_ON_DEFINITELY_NOT_NULLABLE", "definitely non-nullable type cannot be marked as nullable")
		return t.Nullable()
	case c.boundDefNotNull != nil:
		*c.boundDefNotNull = append(*c.boundDefNotNull, boundDNN{ref, t.Param()}) // checked again once the bounds are
	}
	return t.NonNull() // T & Any
}

// checkClassVariance checks that a class's out type parameters occur only
// in out positions (property and return types) and in parameters only in
// in positions (parameter types). A var property is both.
func (c *Checker) checkClassVariance(d *syntax.ClassDecl) {
	if !variantClass(d.Sym) {
		return
	}
	// As in Kotlin, private members aren't checked: only this class's
	// code, which knows its type arguments, sees them. Those that break
	// the variance are private to this (see markPrivateToThis); the
	// types inferred later are looked at when they are.
	for _, cp := range d.CtorParams {
		if cp.IsProp {
			c.propVariance(cp.PropSym, cp.Type, cp.Mutable, cp.Visibility != syntax.Private)
		}
	}
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.PropDecl:
			if m.Recv == nil && (m.Type != nil || m.Visibility == syntax.Private && m.Sym.Resolved) {
				c.propVariance(m.Sym, m.Type, m.Mutable, m.Visibility != syntax.Private)
			}
			if m.Recv != nil && m.Visibility != syntax.Private {
				if m.Type != nil {
					c.propVariance(m.Sym, m.Type, m.Mutable, true)
				}
				if g := m.Getter; g != nil && g.Sym != nil {
					c.checkVariance(g.Sym.Recv, m.Recv, types.In, true)
				}
			}
			if m.Visibility != syntax.Private {
				c.boundsVariance(m.TypeParams)
			}
		case *syntax.FunDecl:
			if m.SelfStatic {
				// serialization's write$Self, a static function of its own
				// type parameters in kotlinc's code.
				continue
			}
			if m.Recv == nil && (m.Visibility != syntax.Private || m.Sym.Resolved || m.Sym.Infer == nil) {
				c.funVariance(m, m.Visibility != syntax.Private)
			}
			if m.Recv != nil && m.Visibility != syntax.Private {
				c.funVariance(m, true)
				c.checkVariance(m.Sym.Recv, m.Recv, types.In, true)
			}
			if m.Visibility != syntax.Private {
				c.boundsVariance(m.TypeParams)
			}
		}
	}
}

// boundsVariance checks the upper bounds of a member's type parameters,
// which are in in position: what a call passes for the parameter is
// checked against them.
func (c *Checker) boundsVariance(tps []*syntax.TypeParam) {
	for _, tp := range tps {
		if tp.Sym == nil {
			continue
		}
		for i, b := range tp.Sym.Bounds {
			if i < len(tp.Bounds) {
				c.checkVariance(b, tp.Bounds[i], types.In, true)
			}
		}
	}
}

// variantClass reports whether cls has in or out type parameters.
func variantClass(cls *types.ClassSym) bool {
	return cls != nil && slices.ContainsFunc(cls.TypeParams, func(p *types.TypeParamSym) bool { return p.Var != types.Inv })
}

// propVariance checks the type of property v, written as ref (nil if it
// is inferred), with report, or marks v PrivateToThis if it breaks the
// variance.
func (c *Checker) propVariance(v *types.VarSym, ref *syntax.TypeRef, mutable, report bool) {
	pos := types.Out
	if mutable {
		pos = types.Inv
	}
	if !c.checkVariance(v.Type, ref, pos, report) && !report {
		v.PrivateToThis = true
	}
}

// funVariance checks the parameter and return types of member function
// d, as propVariance does.
func (c *Checker) funVariance(d *syntax.FunDecl, report bool) {
	ok := true
	for _, p := range d.Params {
		ok = c.checkVariance(p.Sym.Type, p.Type, types.In, report) && ok
	}
	// The context parameters, in in position as kotlinc 2.4 has them
	// (KT-77417).
	for _, p := range d.Contexts {
		ok = c.checkVariance(p.Sym.Type, p.Type, types.In, report) && ok
	}
	if d.Ret != nil || !report {
		ok = c.checkVariance(d.Sym.Ret, d.Ret, types.Out, report) && ok
	}
	if !ok && !report {
		d.Sym.PrivateToThis = true
	}
}

// markPrivateToThis marks a private member of a class with in or out
// type parameters private to this, once its inferred type is known, if
// the type breaks their variance.
func (c *Checker) markPrivateToThis(d syntax.Decl, owner *types.ClassSym) {
	if !variantClass(owner) {
		return
	}
	switch d := d.(type) {
	case *syntax.PropDecl:
		if d.Visibility == syntax.Private && d.Recv == nil {
			c.propVariance(d.Sym, d.Type, d.Mutable, false)
		} else if d.Visibility != syntax.Private && d.Type == nil && d.DelegateOf == nil {
			// A type inferred from the initializer or the delegate,
			// which breaks the variance as a written one would.
			pos := types.Out
			if d.Mutable {
				pos = types.Inv
			}
			c.checkVariance1(d.Sym.Type, d.Sym.Type, nil, pos, d.P, true)
		}
	case *syntax.FunDecl:
		if d.Visibility == syntax.Private && d.Recv == nil && d.AccessorOf == nil {
			c.funVariance(d, false)
		} else if d.Visibility != syntax.Private && d.Ret == nil && d.AccessorOf == nil && d.Sym != nil {
			c.checkVariance1(d.Sym.Ret, d.Sym.Ret, nil, types.Out, d.P, true)
		}
	}
}

var positionNames = map[types.Variance]string{types.Out: "out", types.In: "in", types.Inv: "invariant"}

// checkVariance checks type t, written as ref, in position pos, and
// reports whether its type parameters occur only where their variance
// allows; with report, it reports where they don't. The parts of ref
// annotated @UnsafeVariance aren't checked.
func (c *Checker) checkVariance(t types.Type, ref *syntax.TypeRef, pos types.Variance, report bool) bool {
	at := syntax.Pos{}
	if ref != nil {
		at = ref.P
	}
	return c.checkVariance1(t, t, ref, pos, at, report)
}

func (c *Checker) checkVariance1(whole, t types.Type, ref *syntax.TypeRef, pos types.Variance, at syntax.Pos, report bool) bool {
	return c.checkVariance2(whole, t, ref, pos, at, report, false, -1)
}

// checkSuperVariance is checkVariance for supertype t, written as ref,
// where only a typealias at its top expands as one (see checkVariance2).
func (c *Checker) checkSuperVariance(t types.Type, ref *syntax.TypeRef) {
	at := syntax.Pos{}
	if ref != nil {
		at = ref.P
	}
	c.checkVariance2(t, t, ref, types.Out, at, true, false, 1)
}

// checkVariance2 is checkVariance1 for t, an argument of a typealias's
// expansion if expanded, whose conflicts K2 reports as
// TYPE_VARIANCE_CONFLICT_IN_EXPANDED_TYPE: S of A1<S> for typealias
// A1<S> = I1<S>. Typealiases expand at every level of t if aliases is
// negative, at its top only if 1, else not at all.
func (c *Checker) checkVariance2(whole, t types.Type, ref *syntax.TypeRef, pos types.Variance, at syntax.Pos, report, expanded bool, aliases int) bool {
	if ref != nil && ref.UnsafeVariance {
		return true
	}
	alias := false
	if r := c.aliasRef(ref); r != nil {
		// A typealias's right side, whose @UnsafeVariance parts aren't
		// checked either.
		ref, alias = r, aliases != 0
	}
	if aliases > 0 {
		aliases = 0
	}
	ok := true
	switch t.K {
	case types.TypeParam:
		if v := t.Param().Var; v != types.Inv && v != pos {
			if report {
				name := "TYPE_VARIANCE_CONFLICT_ERROR"
				if expanded {
					name = "TYPE_VARIANCE_CONFLICT_IN_EXPANDED_TYPE"
				}
				c.errorf(at, name, "type parameter %s is declared as '%s' but occurs in '%s' position in type %s", t.Param().Name, positionNames[v], positionNames[pos], whole)
			}
			ok = false
		}
	case types.Class:
		if t.A == nil {
			return true
		}
		refs := argRefs(ref, len(t.A.List))
		for i, a := range t.A.List {
			v := a.V
			if v == types.Star {
				continue
			}
			if v == types.Inv && i < len(t.C.TypeParams) {
				v = t.C.TypeParams[i].Var
			}
			p := pos
			switch v {
			case types.Inv:
				p = types.Inv
			case types.In:
				switch pos {
				case types.Out:
					p = types.In
				case types.In:
					p = types.Out
				}
			}
			ok = c.checkVariance2(whole, a.T, refs[i], p, at, report, alias, aliases) && ok
		}
	}
	return ok
}

// aliasRef returns the right side of the program's typealias that ref
// names, with ref's type arguments in place of its type parameters, or
// nil.
func (c *Checker) aliasRef(ref *syntax.TypeRef) *syntax.TypeRef {
	if ref == nil || ref.Name == "" || ref.Ret != nil || ref.Known != nil {
		return nil
	}
	a := c.lookupAlias(ref.Name)
	if a == nil {
		return nil
	}
	d, ok := a.Decl.(*syntax.TypeAliasDecl)
	if !ok || d.Type == nil || len(ref.Args) != len(d.TypeParams) {
		return nil
	}
	args := map[string]*syntax.TypeRef{}
	for i, tp := range d.TypeParams {
		args[tp.Name] = ref.Args[i].Type
	}
	var subst func(r *syntax.TypeRef) *syntax.TypeRef
	subst = func(r *syntax.TypeRef) *syntax.TypeRef {
		if r == nil {
			return nil
		}
		if u, ok := args[r.Name]; ok && len(r.Args) == 0 && r.Ret == nil {
			if u == nil {
				return r
			}
			cp := *u
			cp.UnsafeVariance = cp.UnsafeVariance || r.UnsafeVariance
			return &cp
		}
		cp := *r
		list := func(rs []*syntax.TypeRef) []*syntax.TypeRef {
			if rs == nil {
				return nil
			}
			out := make([]*syntax.TypeRef, len(rs))
			for i, x := range rs {
				out[i] = subst(x)
			}
			return out
		}
		cp.Params, cp.Contexts = list(r.Params), list(r.Contexts)
		cp.Ret, cp.Recv, cp.Outer = subst(r.Ret), subst(r.Recv), subst(r.Outer)
		if r.Args != nil {
			cp.Args = make([]*syntax.TypeArg, len(r.Args))
			for i, x := range r.Args {
				y := *x
				y.Type = subst(x.Type)
				cp.Args[i] = &y
			}
		}
		return &cp
	}
	return subst(d.Type)
}

// argRefs returns the type references that type ref writes its n type
// arguments as: a function type's receiver, parameters and result, or
// nils if they aren't known.
func argRefs(ref *syntax.TypeRef, n int) []*syntax.TypeRef {
	var refs []*syntax.TypeRef
	switch {
	case ref == nil:
	case ref.Ret != nil:
		refs = append(refs, ref.Contexts...)
		if ref.Recv != nil {
			refs = append(refs, ref.Recv)
		}
		refs = append(append(refs, ref.Params...), ref.Ret)
	default:
		for _, a := range ref.Args {
			refs = append(refs, a.Type)
		}
	}
	if len(refs) != n {
		refs = make([]*syntax.TypeRef, n)
	}
	return refs
}

func (c *Checker) inferAll() {
	c.inferNamed(func(string) bool { return true })
}

// inferNamed infers the omitted types of the file's top-level and member
// functions and properties whose names named reports.
func (c *Checker) inferNamed(named func(string) bool) {
	for _, d := range c.file.Decls {
		switch d := d.(type) {
		case *syntax.FunDecl:
			if named(d.Name) {
				ensureFun(d.Sym)
			}
		case *syntax.PropDecl:
			if named(d.Name) {
				ensureVar(d.Sym)
			}
		}
	}
	for _, d := range c.classes {
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				if named(m.Name) {
					ensureFun(m.Sym)
				}
			case *syntax.PropDecl:
				if named(m.Name) {
					ensureVar(m.Sym)
				}
			}
		}
	}
}

// isOperatorName reports whether a function called name may be called by
// an operator, a for loop, a destructuring or a delegation, which don't
// name it.
func isOperatorName(name string) bool {
	switch name {
	case "plus", "minus", "times", "div", "rem", "mod", "rangeTo", "rangeUntil", "contains", "get", "set", "invoke",
		"compareTo", "equals", "inc", "dec", "unaryPlus", "unaryMinus", "not", "iterator", "next", "hasNext",
		"getValue", "setValue", "provideDelegate", "plusAssign", "minusAssign", "timesAssign", "divAssign", "remAssign", "modAssign":
		return true
	}
	return strings.HasPrefix(name, "component")
}

// LateInferences counts the omitted types of files not checked that
// checks of only some files inferred in their parallel phase (lazily),
// for tests.
var LateInferences atomic.Int64

// lateInfer lets one goroutine at a time infer omitted types in the files
// not checked, re-entrantly.
type lateInfer struct {
	mu    sync.Mutex
	owner atomic.Uint64 // the goroutine holding mu
	count atomic.Int64
}

func (l *lateInfer) lock() (unlock func()) {
	g := goroutineID()
	if l.owner.Load() == g {
		return func() {}
	}
	l.mu.Lock()
	l.owner.Store(g)
	l.count.Add(1)
	return func() {
		l.owner.Store(0)
		l.mu.Unlock()
	}
}

// goroutineID returns the calling goroutine's ID, from its stack trace's
// first line: "goroutine 12 [running]:".
func goroutineID() uint64 {
	var buf [32]byte
	n := runtime.Stack(buf[:], false)
	b := bytes.TrimPrefix(buf[:n], []byte("goroutine "))
	id, _ := strconv.ParseUint(string(b[:bytes.IndexByte(b, ' ')]), 10, 64)
	return id
}

// lazily returns infer, which infers the omitted type of a declaration
// that resolved reports the resolution of, made safe for the parallel
// phase of a check of only some files: there, a checked file may need the
// type of a declaration of a file not checked that isn't inferred up front
// (Options.Infer), which that file's checker infers, one goroutine at a
// time, as a checker is used by one at a time.
func (c *Checker) lazily(resolved *bool, infer func()) func() {
	return func() {
		if l := c.u.late; l != nil && !c.u.only[c.file] {
			defer l.lock()()
			if *resolved {
				return
			}
		}
		infer()
	}
}

// Inferred infers the omitted return type of function f, or the type of
// the property f is an accessor of, if a check of only some files
// (Options.Only) left it uninferred: a declaration of a file not checked
// that no checked file needed, as one a called function overrides, whose
// type a description of the call names.
func Inferred(f *types.FunSym) {
	if f.Resolved {
		return
	}
	ensureFun(f)
	if d, ok := f.Decl.(*syntax.FunDecl); ok && d.AccessorOf != nil {
		ensureVar(d.AccessorOf)
	}
}

// ensuredRet returns f's return type, inferred if it is omitted: of a
// file a check of only some files may not have inferred it in.
func ensuredRet(f *types.FunSym) types.Type {
	ensureFun(f)
	return f.Ret
}

func ensureFun(f *types.FunSym) {
	if !f.Resolved && f.Infer != nil {
		f.Infer()
	}
}

func ensureVar(v *types.VarSym) {
	if !v.Resolved && v.Infer != nil {
		v.Infer()
	}
}

// inferFun checks an expression-bodied function to find its return type.
// It can run re-entrantly when one inferred function calls another.
func (c *Checker) inferFun(d *syntax.FunDecl) {
	sym := d.Sym
	if sym.InProgress {
		// A reference re-entered it: the reference reports it
		// (recursiveFunRef), or else, at the end, the declaration.
		sym.Reentered++
		sym.Ret = types.InvalidType
		return
	}
	sym.InProgress = true
	if d.Property == "" {
		// A getter's inference is its property's.
		savedInferring := c.inferring
		c.inferring = sym
		defer func() { c.inferring = savedInferring }()
	}
	before := c.u.reentries.Load()
	savedFrom := c.inferFrom
	c.inferFrom = before + 1
	defer func() { c.inferFrom = savedFrom }()
	saved := c.state
	c.checkFun(d, sym.Owner)
	c.done[d] = true
	c.state = saved
	sym.InProgress = false
	sym.Resolved = true
	if sym.Reentered > 0 && sym.ReentryReported == 0 {
		c.errorf(d.P, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the return type of '%s'", d.Name)
	}
	sym.Cyclic = c.u.reentries.Load() > before && sym.Ret.K == types.Invalid
	c.markPrivateToThis(d, sym.Owner)
	if d.Operator && d.Ret == nil && !c.hasErrorAt(d.P, "'operator' modifier") {
		c.operatorReturn(d, sym.Owner)
	}
	if d.Property == "" {
		c.implicitNothingRet(d)
	}
}

// implicitNothingRet reports an expression-bodied function whose inferred
// return type is Nothing, as kotlinc's IMPLICIT_NOTHING_RETURN_TYPE: it
// never returns, which kotlinc wants written. An override's is its
// overridden function's.
func (c *Checker) implicitNothingRet(d *syntax.FunDecl) {
	if d.Ret == nil && d.ExprBody != nil && !d.Override && d.Sym.Ret.K == types.Nothing {
		c.errorf(d.P, "IMPLICIT_NOTHING_RETURN_TYPE", "return type 'Nothing' needs to be specified explicitly")
	}
}

func (c *Checker) inferProp(d *syntax.PropDecl) {
	sym := d.Sym
	if sym.InProgress {
		// As in inferFun, recursiveVarRef reports it.
		sym.Reentered++
		sym.Type = types.InvalidType
		return
	}
	sym.InProgress = true
	savedInferring := c.inferring
	c.inferring = sym
	defer func() { c.inferring = savedInferring }()
	before := c.u.reentries.Load()
	savedFrom := c.inferFrom
	c.inferFrom = before + 1
	defer func() { c.inferFrom = savedFrom }()
	saved := c.state
	if d.Getter != nil && d.Init == nil {
		// val x get() = ...: the type is the getter's.
		restore := getterKeepsAnon(d, sym.Owner)
		c.inferFun(d.Getter)
		restore()
		sym.Type = d.Getter.Sym.Ret
		unitGetter(d.Getter.Sym)
	} else {
		c.checkPropInit(d, sym.Owner)
		if d.Getter != nil {
			d.Getter.Sym.Ret, d.Getter.Sym.Resolved = sym.Type, true
			unitGetter(d.Getter.Sym)
			c.getterRetType(d)
		}
	}
	if d.Setter != nil {
		d.Setter.Sym.Params[0].Type = sym.Type
		c.setterParamType(d)
	}
	if d.Type == nil && d.DelegateOf == nil && !d.Override && sym.Type.K == types.Nothing {
		// As implicitNothingRet, kotlinc's IMPLICIT_NOTHING_PROPERTY_TYPE.
		c.errorf(d.P, "IMPLICIT_NOTHING_PROPERTY_TYPE", "property type 'Nothing' needs to be specified explicitly")
	}
	c.done[d] = true
	c.state = saved
	sym.InProgress = false
	sym.Resolved = true
	// A delegate's field, x$delegate, re-entered through x's getter, is
	// reported as x.
	if sym.Reentered > 0 && sym.ReentryReported == 0 && (d.DelegateOf == nil || d.DelegateOf.Sym.ReentryReported == 0) {
		c.errorf(d.P, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the type of '%s'", d.Name)
	}
	sym.RanIntoCycle = c.u.reentries.Load() > before
	sym.Cyclic = sym.RanIntoCycle && sym.Type.K == types.Invalid
	c.markPrivateToThis(d, sym.Owner)
}

// reportsRecursion reports whether a reference at the checker's position
// to a declaration whose inference is in progress (or, if cyclic, left an
// error for a cycle) is reported.
func (c *Checker) reportsRecursion(inProgress, cyclic bool) bool {
	if inProgress {
		return true
	}
	return cyclic && c.inferFrom > 0 && c.u.reentries.Load() >= c.inferFrom
}

// recursiveFunRef reports a reference at p to function f, resolved with
// ensureFun, that re-entered the inference of its return type, or whose
// return type that inference left an error for a cycle, as kotlinc
// reports each reference in a cycle of omitted types.
func (c *Checker) recursiveFunRef(f *types.FunSym, p syntax.Pos) {
	if c.reportsRecursion(f.InProgress && !f.Resolved, f.Cyclic) {
		f.ReentryReported++
		if f.InProgress {
			c.u.reentries.Add(1)
		}
		c.errorf(p, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the return type of '%s'", f.Name)
	}
}

// recursiveVarRef is recursiveFunRef for a property. A delegated
// property's field, read by its getter, is reported as the property.
func (c *Checker) recursiveVarRef(v *types.VarSym, p syntax.Pos) {
	if d, ok := v.Decl.(*syntax.PropDecl); ok && d.Type != nil {
		return // only its backing field's type is inferred
	}
	if d, ok := v.Decl.(*syntax.PropDecl); ok && d.Field != nil && d.Field.DelegateOf == d {
		// Read in its own delegate, by lazy { x }: reported here, not
		// at the delegate, as kotlinc reports it.
		if f := d.Field.Sym; f != nil && f.InProgress && !f.Resolved {
			f.ReentryReported++
			v.ReentryReported++
			c.u.reentries.Add(1)
			c.errorf(p, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the type of '%s'", v.Name)
			return
		}
	}
	// A property its inference left an error for a cycle is reported in
	// the inference of another one too, as kotlinc reports its type, the
	// error: val z = y.a, for an a = y in y's object.
	if (c.reportsRecursion(v.InProgress && !v.Resolved, v.Cyclic) || v.Cyclic && c.inferFrom > 0) && !strings.Contains(v.Name, "$delegate") {
		v.ReentryReported++
		if v.InProgress {
			c.u.reentries.Add(1)
		}
		c.errorf(p, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the type of '%s'", v.Name)
	}
}

// checkBodies checks everything not already checked during inference.
func (c *Checker) checkBodies() {
	defer func() {
		for l, r := range c.pclaKept {
			if slices.ContainsFunc(r.checks, func(k pclaCheck) bool { return k.l == l }) {
				c.errorf(l.P, "", "internal error: the check of a builder's lambda was never committed")
			}
		}
	}()
	c.allAnnotations()
	done := c.u.ctx.Done()
	for _, d := range c.file.Decls {
		if cancelled(done) {
			return
		}
		switch d := d.(type) {
		case *syntax.FunDecl:
			c.checkDefaults(d.Params, nil, d.Sym)
			if !c.done[d] && (d.Body != nil || d.ExprBody != nil) {
				c.checkFun(d, nil)
			}
		case *syntax.PropDecl:
			c.checkProp(d, nil)
		}
	}
	c.fileAssignment(c.file.Decls)
	for _, d := range c.classes {
		if cancelled(done) {
			return
		}
		c.checkClass(d)
	}
	c.propRefs()
	c.inlineFileChecks()
	c.inlinedLambdaAnnotations()
	c.typeAnnotations()
	c.metroIntrinsics()
}

// inlinedLambdaAnnotations reports the annotations of lambdas passed to
// inline functions' inline parameters that are kept in class files,
// where an inlined lambda has none of its own to keep them in.
func (c *Checker) inlinedLambdaAnnotations() {
	for n, as := range c.file.Annotated {
		l, ok := n.(*syntax.Lambda)
		if !ok || l.Ref != nil || l.Anon || !l.InlineArg {
			continue
		}
		for i := range as {
			if typeUseAnnotations(as[i:i+1]) == nil {
				continue // Compose's @Composable, which its plugin reads
			}
			if cls := c.lookupClass(as[i].Name); cls != nil && cls.Annotation && cls.Retention != types.RetentionSource {
				c.errorf(as[i].P, "NON_SOURCE_ANNOTATION_ON_INLINED_LAMBDA_EXPRESSION", "the lambda expression here is an inlined argument, so this annotation cannot be stored anywhere")
			}
		}
	}
}

// checkSignatures is checkBodies for Options.Signatures: the annotations
// of the file, its declarations and the types they name, and the
// annotation classes, whose parameters' default values are part of what
// they declare.
func (c *Checker) checkSignatures() {
	c.annotations(c.file.Annotations, nil, fileSite)
	for _, d := range c.file.Decls {
		c.declAnnotations(d, nil)
	}
	for _, d := range c.classes {
		if d.Sym != nil && d.Sym.Outer == nil {
			continue
		}
		c.declAnnotations(d, d.Sym.Outer)
	}
	for _, d := range c.classes {
		if d.Annotation {
			c.checkClass(d)
		}
	}
	for _, d := range c.file.Decls {
		c.localDeclAnnotations(d, nil)
	}
	for _, d := range c.classes {
		for _, m := range d.Members {
			c.localDeclAnnotations(m, d.Sym)
		}
	}
	c.typeAnnotations()
}

// localDeclAnnotations checks, for checkSignatures, the annotations of
// the local declarations written directly in the body of function,
// constructor or property d, a member of class owner (nil at top level),
// and resolves the local variables' written types: what an Analysis API
// client lists as its declarations.
func (c *Checker) localDeclAnnotations(d syntax.Decl, owner *types.ClassSym) {
	switch d := d.(type) {
	case *syntax.FunDecl:
		c.localStmtAnnotations(d.Body, d.Sym, owner)
	case *syntax.SecondaryCtor:
		c.localStmtAnnotations(d.Body, d.Sym, owner)
	case *syntax.PropDecl:
		for _, a := range []*syntax.FunDecl{d.Getter, d.Setter} {
			if a != nil {
				c.localStmtAnnotations(a.Body, a.Sym, owner)
			}
		}
	}
}

// localStmtAnnotations checks the annotations of the local variables,
// functions and classes among the statements of body, function f's (if
// known) of class owner, and resolves the variables' written types where
// the body wasn't checked. They are resolved where the function is, with
// the local classes declared before them, and a class's own annotations
// with it, in scope: each a symbol with only its name, which is what a
// class literal or a type needs of it.
func (c *Checker) localStmtAnnotations(body *syntax.Block, f *types.FunSym, owner *types.ClassSym) {
	if body == nil {
		return
	}
	var tparams []*types.TypeParamSym
	if f != nil {
		tparams = funTypeParams(f, owner)
	} else if owner != nil {
		tparams = owner.TypeParams
	}
	var classes []*types.ClassSym
	for _, s := range body.Stmts {
		if lc, ok := s.(*syntax.LocalClass); ok && lc.Decl.Sym == nil {
			d := lc.Decl
			classes = append(classes, &types.ClassSym{Name: d.Name, Decl: d, Local: true, Final: true,
				Interface: d.Interface, Object: d.Object, Annotation: d.Annotation, File: c.file.Class()})
		}
		c.state = state{scope: &scope{classes: slices.Clip(classes)}, cls: owner, tparams: tparams}
		switch s := s.(type) {
		case *syntax.VarStmt:
			c.annotatedNode(s, localVarSite)
			if s.Sym == nil && s.Type != nil {
				c.resolveType(s.Type)
			}
		case *syntax.Destructure:
			c.annotatedNode(s, localVarSite)
			for _, as := range s.Annotations {
				c.localAnnotations(as, localVarSite)
			}
			if s.Stmts == nil {
				for _, t := range s.Types {
					if t != nil {
						c.resolveType(t)
					}
				}
			}
		case *syntax.LocalFun:
			c.localAnnotations(s.Decl.Annotations, localFunSite)
		case *syntax.LocalClass:
			c.localAnnotations(s.Annotations, classSite(s.Decl))
		}
	}
}

// checkClass checks a class's code: its constructors' calls, property
// initializers, init blocks and members' bodies.
func (c *Checker) checkClass(d *syntax.ClassDecl) {
	{
		c.checkInheritance(d)
		if c.pclaRun() != nil && pclaOpenClass(d) {
			// The bridges its members need are decided from their
			// types: again once they are inferred. The errors are those
			// of the types as written, as in K2, which checks an
			// override before the builder's variables are fixed.
			c.pclaDefer(func(types.Subst) {
				n := len(c.errs)
				pclaResetBridges(d)
				c.checkInheritance(d)
				c.errs = c.errs[:n]
			})
		}
		c.classRules(d)
		c.openMembers(d)
		if d.Interface {
			c.methodsOfAny(d)
		}
		if d.Fun {
			c.checkFunInterface(d)
		}
		for _, e := range d.Entries {
			if e.Body != nil {
				continue // its class's superclass constructor call
			}
			// An entry calls the enum's constructor. Its arguments see the
			// enum's nested classes and entries, but not this. Codegen
			// evaluates them first if they have a try.
			c.state = state{scope: &scope{}, tparams: d.Sym.TypeParams, staticCls: d.Sym}
			c.lookupCls = d.Sym
			e.Call.Ctor = d.Sym
			var cands []callee
			for _, f := range userCtors(d.Sym) {
				cands = append(cands, callee{f: f})
			}
			c.resolve(e.Call, cands, noWant, nil)
			c.lookupCls = nil
		}
		params := make([]*syntax.Param, len(d.CtorParams))
		for i, cp := range d.CtorParams {
			params[i] = &cp.Param
		}
		if d.Ctor != nil {
			c.checkDefaults(params, d.Sym, d.Ctor)
		}
		if d.SuperCall == nil && d.HasPrimary && c.errorSupers[d] {
			c.errorSuperArgs(d)
		}
		if d.SuperCall != nil {
			c.superCtor(d)
		}
		c.checkDelegates(d)
		c.checkSecondaries(d)
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				c.checkDefaults(m.Params, d.Sym, m.Sym)
				if !c.done[m] && (m.Body != nil || m.ExprBody != nil) {
					c.checkFun(m, d.Sym)
				}
			case *syntax.PropDecl:
				c.checkProp(m, d.Sym)
			case *syntax.InitBlock:
				if d.Interface {
					c.errorf(m.P, "ANONYMOUS_INITIALIZER_IN_INTERFACE", "anonymous initializers are not allowed in interfaces")
				}
				c.state = state{scope: c.initScope(d.Sym), cls: d.Sym, this: newThis(d.Sym), tparams: d.Sym.TypeParams, init: true}
				c.inAnon(d.Sym)
				c.block(m.Body, noWant, false)
			}
		}
		c.classAssignment(d)
		c.initBeforeDecl(d)
	}
}

// checkDefaults checks the default values of a function's or a
// constructor's parameters. Each can use the parameters before it; in a
// method, it can use the class's members too.
func (c *Checker) checkDefaults(params []*syntax.Param, cls *types.ClassSym, f *types.FunSym) {
	s := &scope{}
	ctor := f.Name == "<init>"
	c.state = state{scope: s, tparams: funTypeParams(f, cls), defaultsOf: f}
	if ctor {
		// A constructor's default values see the class's nested classes
		// and companion, but not this.
		c.staticCls, c.lookupCls = cls, cls
		defer func() { c.lookupCls = nil }()
	} else {
		c.cls, c.this = cls, newThis(cls)
	}
	if d, ok := f.Decl.(*syntax.FunDecl); ok {
		c.recvs, c.ctxs = extRecvs(d), funContexts(d)
		declareNamedContexts(s, d)
	}
	c.inAnon(cls)
	// Those of a default value an object expression's function is in.
	outerUninit := c.uninitParams
	for i, p := range params {
		if p.Default != nil {
			c.defaultParam, c.uninitParams = i, append(slices.Clip(params[i:]), outerUninit...)
			before := len(c.errs)
			c.annotDefault = ctor && cls != nil && cls.Annotation
			c.assignable(c.value(p.Default, p.Sym.Type), p.Sym.Type, p.Default.Pos(), "INITIALIZER_TYPE_MISMATCH")
			c.annotDefault = false
			// As K2, past a mismatch of the type too, but for a bare
			// callable reference's: Int = [{}] and Int = s(), not Array<String> = ::skip.
			mismatch := len(c.errs) > before && !isRef(p.Default) && !slices.ContainsFunc(c.errs[before:], func(e *syntax.Error) bool { return e.Name != "INITIALIZER_TYPE_MISMATCH" })
			if ctor && cls != nil && cls.Annotation && (len(c.errs) == before || mismatch) && c.nonConst(p.Default) != nil {
				c.errorf(p.Default.Pos(), "ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "default value of annotation parameter must be a compile-time constant")
			}
			c.uninitParams = outerUninit
		}
		s.declare(p.Sym)
	}
}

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
			if !ok || !fd.Override {
				continue
			}
			for _, p := range fd.Params {
				if p.Default != nil {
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
			// supertype is a deprecation warning in Kotlin 2.4.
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

// checkProp checks a property's initializer or getter, unless inference
// already has.
func (c *Checker) checkProp(d *syntax.PropDecl, cls *types.ClassSym) {
	c.checkBackingField(d, cls)
	if d.Init != nil && !c.done[d] {
		c.checkPropInit(d, cls)
	}
	c.constInit(d)
	if d.Getter != nil && !c.done[d.Getter] && hasBody(d.Getter) {
		c.checkFun(d.Getter, cls)
	}
	if d.Setter != nil && d.Setter.Sym != nil && hasBody(d.Setter) { // nil: an extension property's without a getter
		c.checkFun(d.Setter, cls)
	}
	c.inlineAccessorChecks(d, cls)
}

// hasBody reports whether a function or an accessor has a body: an
// abstract extension property's accessors don't.
func hasBody(d *syntax.FunDecl) bool { return d.Body != nil || d.ExprBody != nil }

// initReported records that property v was reported as needing an
// initializer where it is declared, which the constructor's code assigning
// it doesn't change: its definite assignment isn't reported again.
func (c *Checker) initReported(v *types.VarSym) {
	if c.mustInit == nil {
		c.mustInit = map[*types.VarSym]bool{}
	}
	c.mustInit[v] = true
}

// lateinitChecks reports the uses of lateinit that Kotlin forbids, on a
// property or a local var. t is the type, or Invalid if it isn't known
// yet: see lateinitType.
func (c *Checker) lateinitChecks(p syntax.Pos, mutable, init, accessors bool, t types.Type) {
	switch {
	case !mutable:
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is allowed only on mutable properties")
	case init:
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on properties with an initializer")
	case accessors:
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on properties with a custom getter or setter, or delegated ones")
	default:
		c.lateinitType(p, t)
	}
}

// lateinitType checks the type of a lateinit property: neither nullable
// nor primitive, nor a type parameter that can be nullable.
func (c *Checker) lateinitType(p syntax.Pos, t types.Type) {
	switch {
	case t.K == types.Invalid:
	case types.MayBeNull(t):
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on properties of nullable types")
	case t.IsPrimitive() || types.Unboxed(t):
		c.errorf(p, "INAPPLICABLE_LATEINIT_MODIFIER", "'lateinit' modifier is not allowed on properties of primitive types")
	}
}

// usesField reports whether a property's accessor reads or assigns its
// backing field, field. Like Kotlin, it goes by the name.
func usesField(a *syntax.FunDecl) bool {
	if a == nil {
		return false
	}
	if fieldShadowedByParam(a) {
		return false
	}
	found := false
	var f func(n any) bool
	f = func(n any) bool {
		switch n := n.(type) {
		case *syntax.Ident:
			if n.Name == "field" {
				found = true
			}
		case *syntax.Block:
			fieldInBlock(n, f)
			return false
		case *syntax.ObjectExpr:
			// An object literal's code sees the accessor's field, but its
			// properties' accessors have their own.
			for _, st := range n.Decl.Supers {
				if st.Call != nil {
					syntax.Inspect(st.Call, f)
				}
				syntax.Inspect(st.Delegate, f)
			}
			for _, m := range n.Decl.Members {
				switch m := m.(type) {
				case *syntax.PropDecl:
					syntax.Inspect(m.Init, f)
				case *syntax.FunDecl:
					syntax.Inspect(m.Body, f)
					syntax.Inspect(m.ExprBody, f)
				case *syntax.InitBlock:
					syntax.Inspect(m.Body, f)
				}
			}
		}
		return !found
	}
	if a.Body != nil {
		syntax.Inspect(a.Body, f)
	}
	if a.ExprBody != nil {
		syntax.Inspect(a.ExprBody, f)
	}
	return found
}

// noField reports whether field is unresolved in accessor d of property p,
// as in K2: p has context parameters, which rule out a field, or d is the
// getter p's type comes from, as p has neither a written type nor an
// initializer.
func noField(p *types.VarSym, d *syntax.FunDecl) bool {
	pd, ok := p.Decl.(*syntax.PropDecl)
	return ok && (len(pd.Contexts) > 0 || pd.Getter == d && pd.Type == nil && pd.Init == nil)
}

// getterRetType checks the return type written on property d's getter,
// get(): T, which must be the property's type, once that is known. One
// that isn't is kotlinc's WRONG_GETTER_RETURN_TYPE, and the getter's body
// is then checked with the type written.
func (c *Checker) getterRetType(d *syntax.PropDecl) {
	g := d.Getter
	if g.Ret == nil || g.Ret == d.Type || d.Field != nil || g.Sym == nil {
		return
	}
	t := c.resolveType(g.Ret)
	pt := d.Sym.Type
	if t.K == types.Invalid || pt.K == types.Invalid || t == pt || t.HasVars() || pt.HasVars() || c.subtype(t, pt) && c.subtype(pt, t) {
		return // the same type, or a platform type's other nullability
	}
	c.errorf(g.Ret.P, "WRONG_GETTER_RETURN_TYPE", "getter return type must be equal to the type of the property, i.e. '%s'", d.Sym.Type)
	g.Sym.Ret = t
}

// setterParamType checks the type written on a setter's parameter, set(v:
// T), which must be the property's.
func (c *Checker) setterParamType(d *syntax.PropDecl) {
	p := d.Setter.Params[0]
	if p.Vararg && p.Sym != nil && d.Sym != nil {
		// set(vararg value), reported: an array in the setter's body,
		// as in kotlinc.
		v := *p.Sym
		v.Type = types.VarargArray(d.Sym.Type)
		p.Sym = &v
	}
	if p.Type == nil || d.Field != nil {
		return
	}
	if t := c.resolveType(p.Type); t.K != types.Invalid && t != d.Sym.Type {
		c.errorf(p.P, "WRONG_SETTER_PARAMETER_TYPE", "setter parameter type must be equal to the type of the property, i.e. '%s'", d.Sym.Type)
		if p.Sym != nil {
			// In the setter's body, the parameter is of the type
			// written, as in kotlinc: field = value is a mismatch. Its
			// callers still pass the property's type.
			v := *p.Sym
			v.Type = t
			p.Sym = &v
		}
	}
}

// ctorScope makes primary constructor parameters visible, as they are in
// the superclass's constructor call and the delegates of delegated
// interfaces.
func (c *Checker) ctorScope(cls *types.ClassSym) *scope {
	s := &scope{}
	for _, p := range cls.CtorParams {
		s.declare(p)
	}
	return s
}

// inlinePropAccessor reports whether d is an accessor of an inline property,
// or an accessor marked inline.
func inlinePropAccessor(d *syntax.FunDecl) bool {
	if d.AccessorOf == nil {
		return false
	}
	pd, ok := d.AccessorOf.Decl.(*syntax.PropDecl)
	if !ok {
		return false
	}
	return pd.Inline || d == pd.Getter && pd.InlineGetter || d == pd.Setter && pd.InlineSetter
}

// initScope makes the primary constructor parameters visible in property
// initializers and init blocks, but for those that declare a property:
// there, as kotlinc resolves it, the name is the property's, which reads
// the property's current value, through an overriding getter if there is
// one, and takes no smart cast unless the property is stable.
func (c *Checker) initScope(cls *types.ClassSym) *scope {
	s := &scope{}
	props := map[*types.VarSym]bool{}
	if cd, ok := cls.Decl.(*syntax.ClassDecl); ok {
		for _, cp := range cd.CtorParams {
			if cp.IsProp {
				props[cp.Sym] = true
			}
		}
	}
	for _, p := range cls.CtorParams {
		if !props[p] {
			s.declare(p)
		}
	}
	return s
}

// mainArgs reports whether a function's only parameter is an
// Array<String>, as main's args.
func mainArgs(sym *types.FunSym) bool {
	if len(sym.Params) != 1 {
		return false
	}
	d, ok := types.Desc(sym.Params[0].Type)
	return ok && d == "[Ljava/lang/String;" && !sym.Params[0].Type.N
}

func (c *Checker) checkFun(d *syntax.FunDecl, cls *types.ClassSym) {
	c.pluginSerializer(d)
	c.parcelBody(d, cls)
	if d.Inline {
		defer c.inlineBodyChecks(d, cls)
	} else if inlinePropAccessor(d) {
		// An inline property's accessor: its parameter, a setter's
		// value, is an inline parameter.
		defer c.inlineUsage(d)
	}
	sym := d.Sym
	s := &scope{}
	if p := d.AccessorOf; p != nil && p.HasField() && !noField(p, d) {
		// An accessor's field is its property's backing field.
		s.declare(&types.VarSym{Name: "field", Kind: types.BackingField, Type: p.Type, Mutable: p.Mutable, Prop: p, Resolved: true})
	}
	declareNamedContexts(s, d)
	for i, p := range sym.Params {
		if d.Property != "" && i < len(d.Params) && d.Params[i].Sym != nil {
			p = d.Params[i].Sym // a setter's, of the type written (setterParamType)
		}
		s.declare(p)
	}
	c.state = state{scope: s, cls: cls, this: newThis(cls), fn: sym, retType: sym.Ret, retAllowed: true, tparams: funTypeParams(sym, cls),
		recvs: extRecvs(d), ctxs: funContexts(d), plugin: d.Plugin, inInlineFun: d.Inline || inlineAccessorDecl(d) || c.anon[cls] != nil && c.anon[cls].inInline}
	c.inAnon(cls)
	if sym.Suspend {
		d.Continuation = c.anonName()
	}
	if sym.Composable {
		defer c.composeFunFlow(d)
	}
	deferred := c.deferred
	defer func() {
		if c.deferred != deferred {
			c.funAssignment(d) // only deferred locals are tracked
		}
	}()
	if sym.Suspend && cls == nil && d.Name == "main" && d.Recv == nil && (len(d.Params) == 0 || mainArgs(sym)) {
		defer func() { d.Entry = c.anonName() }()
	}
	if d.Tailrec {
		defer c.tailCalls(d)
		if cls != nil && !sym.Final && !(cls.Final && cls.Entries == nil) {
			c.errorf(d.P, "TAILREC_ON_VIRTUAL_MEMBER_ERROR", "tailrec is not allowed on open members")
		}
	}
	if d.Body != nil {
		t := c.block(d.Body, noWant, false)
		if sym.Ret.K != types.Unit && sym.Ret.K != types.Invalid && t.K != types.Nothing {
			c.errorf(closing(d.Body), "NO_RETURN_IN_FUNCTION_WITH_BLOCK_BODY", "missing return statement in function '%s'", d.Name)
		}
		return
	}
	if sym.Resolved && sym.Ret.K == types.Unit && delegateSetter(d) {
		c.value(d.ExprBody, noWant) // whatever setValue returns
		return
	}
	if sym.Resolved {
		c.assignableExpr(c.checkedValue(d.ExprBody, "RETURN_TYPE_MISMATCH", func() types.Type { return c.returnValue(d.ExprBody, sym.Ret) }), sym.Ret, d.ExprBody, syntax.StartPos(d.ExprBody), "RETURN_TYPE_MISMATCH")
		return
	}
	c.retAllowed = false // `return` needs an explicit return type
	rets := []exprRet{}
	c.exprRets = &rets
	t := c.safeUnit(d.ExprBody, types.ApproxFlexNothing(c.expr(d.ExprBody, noWant)))
	defer func() { c.checkExprReturns(rets, sym.Ret, d.Name) }()
	if t.K == types.Range {
		c.errorf(d.ExprBody.Pos(), "", "ranges are only supported in 'for' loops and 'in' checks")
		t = types.InvalidType
	}
	c.ambiguousAnon(d, cls, t)
	if sym.Ret = c.approxIntersections(t); !keepsAnon(&d.Modifiers, cls) {
		sym.Ret = approx(sym.Ret)
	}
}

// unitGetter marks getter g of a property as kotlinc's: a Unit property's
// returns the kotlin.Unit object.
func unitGetter(g *types.FunSym) {
	if g.Ret.K == types.Unit {
		g.BoxedRet = true
	}
}

func (c *Checker) checkPropInit(d *syntax.PropDecl, cls *types.ClassSym) {
	c.state = state{scope: &scope{}, cls: cls, this: newThis(cls), init: cls != nil, declName: d.Name}
	if cls != nil {
		c.scope = c.initScope(cls)
		c.tparams = cls.TypeParams
	}
	c.inAnon(cls)
	if d.DelegateOf == nil && d.Recv == nil {
		// val <T> x = T::class: the initializer sees T (see resolveProp).
		for _, tp := range d.TypeParams {
			if tp.Sym != nil {
				c.tparams = append(slices.Clip(c.tparams), tp.Sym)
			}
		}
	}
	if p := d.DelegateOf; p != nil {
		// The delegate sees the property's own type parameters.
		for _, tp := range p.TypeParams {
			if tp.Sym != nil {
				c.tparams = append(slices.Clip(c.tparams), tp.Sym)
			}
		}
	}
	sym := d.Sym
	if d.DelegateOf == nil {
		c.jvmFunctionInit(d.Type, d.Init)
	}
	if sym.Resolved {
		c.markRecvParam(d.Init)
		prev := c.initExpr
		c.initExpr = d.Init
		v := c.value(d.Init, sym.Type)
		c.initExpr = prev
		n := len(c.errs)
		c.assignableExpr(v, sym.Type, d.Init, syntax.StartPos(d.Init), "INITIALIZER_TYPE_MISMATCH")
		c.noInferInit(d.Init, n)
		return
	}
	var t types.Type
	provided := noWant
	inferred := false
	if want := c.delegateWant(d); want.K == types.Invalid && (delegateTyped(d.DelegateOf) || untypedDelegate(d.DelegateOf)) {
		inferred = true
		p := d.DelegateOf
		owner := types.NothingType.Nullable()
		if p.Ref != nil && p.Ref.Recv {
			owner = p.Sym.Owner.This()
		}
		pt := p.Sym.Type
		if p.Type == nil {
			pt = noWant
		}
		t, provided = c.inferDelegate(d.Init, pt, owner, c.delegateThis(p), p.Mutable)
	} else {
		t = types.ApproxFlexNothing(c.value(d.Init, want))
	}
	if p := d.DelegateOf; p != nil && p.Recv != nil && len(p.TypeParams) > 0 {
		c.delegateUsesTypeParam(d.Init, p, t)
	}
	if p := d.DelegateOf; p != nil && p.Ref != nil && t.K != types.Invalid {
		t = c.provideDelegate(d, p, t, provided, inferred)
	}
	c.ambiguousAnon(d, cls, t)
	if sym.Type = c.approxIntersections(t); d.DelegateOf != nil && !keepsAnon(&d.Modifiers, cls) {
		sym.Type = approxTop(sym.Type)
	} else if !keepsAnon(&d.Modifiers, cls) {
		sym.Type = approx(sym.Type)
	}
	if d.Const && sym.Type.P {
		// A constant is never null: one of a Java constant has its type
		// without the platform nullability.
		sym.Type = sym.Type.NonNull()
	}
}

// provideDelegate makes the delegate of property p, the initializer of
// its field d of type t, the result of t's provideDelegate operator, if it
// has one: d.provideDelegate(thisRef, property), as clikt's options and
// arguments register themselves with their command. Its result is
// expected to be of type want. If inferred, t is inferred with the
// delegate's operators (see providing).
func (c *Checker) provideDelegate(d, p *syntax.PropDecl, t, want types.Type, inferred bool) types.Type {
	pos := d.Init.Pos()
	var this syntax.Expr
	if p.Ref.Recv {
		t := &syntax.This{}
		t.P = pos
		this = t
	} else {
		n := &syntax.NullLit{}
		n.P = pos
		this = n
	}
	m := &syntax.Member{X: checked(d.Init, t), Name: "provideDelegate"}
	m.P = pos
	call := &syntax.Call{Fun: m, Args: []syntax.Expr{this, p.Ref}, Operator: true}
	call.P = pos
	if !c.providesDelegate(t, call) {
		return t
	}
	d.Init = call
	return c.providedDelegate(call, want, inferred, p.Mutable, d.P)
}

// providedDelegate checks call, a delegated property's provideDelegate
// operator call, whose result is expected to be of type want, and returns
// its type. If inferred, the delegate's type is inferred with its
// operators, and, as in K2, a type argument of call out of its bounds is
// only warned of (see providing), but its result has no getValue, nor
// setValue if mutable, which it reports at by
// (successfulProvideDelegateLeadsToRedGetValue of KT-61077).
func (c *Checker) providedDelegate(call *syntax.Call, want types.Type, inferred, mutable bool, by syntax.Pos) types.Type {
	if !inferred {
		return c.value(call, want)
	}
	defer func(p *syntax.Call) { c.providing = p }(c.providing)
	c.providing = call
	t := c.value(call, want)
	if _, ok := c.inferredBounds[call]; !ok {
		return t
	}
	c.errorf(by, "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE", "property delegate must have a 'getValue' method: none applies to what its provideDelegate returns with a type argument out of its bounds")
	if mutable {
		c.errorf(by, "DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE", "property delegate must have a 'setValue' method: none applies to what its provideDelegate returns with a type argument out of its bounds")
	}
	return types.InvalidType
}

// delegateWant returns the type a delegated property's delegate is
// expected to have, for its type arguments to be inferred from the
// property's type: Lazy<T> for val x: T by lazy { ... }. For other
// delegates, it returns noWant.
func (c *Checker) delegateWant(d *syntax.PropDecl) types.Type {
	p := d.DelegateOf
	if p != nil {
		if t := c.kpropDelegateWant(d.Init); t.K != types.Invalid {
			return t
		}
	}
	if !delegateTyped(p) {
		return noWant
	}
	return c.delegateExprWant(d.Init, p.Sym.Type, c.delegateThis(p))
}

// delegateTyped reports whether delegated property p's type is declared.
func delegateTyped(p *syntax.PropDecl) bool {
	return p != nil && p.Sym != nil && p.Sym.Resolved && p.Type != nil && p.Sym.Type.K != types.Invalid
}

// delegateThis returns the type of the thisRef that delegated property p
// passes its delegate: its receiver's, or null for a top-level property.
func (c *Checker) delegateThis(p *syntax.PropDecl) types.Type {
	if p.Getter != nil && p.Getter.Sym != nil && p.Getter.Sym.Recv.K != types.Invalid {
		return p.Getter.Sym.Recv
	}
	if owner := p.Sym.Owner; owner != nil {
		return owner.This()
	}
	return types.NothingType.Nullable()
}

// kpropDelegateWant returns KProperty<*> if delegate x is a property
// reference, val y by ::x, which is then a KProperty object, whose
// getValue and setValue are the standard library's, or else noWant.
func (c *Checker) kpropDelegateWant(x syntax.Expr) types.Type {
	l, ok := x.(*syntax.Lambda)
	if !ok || l.Ref == nil {
		return noWant
	}
	if r := l.Ref; r.X == nil && r.Type == nil {
		// by ::f, of a function: a function value, whose provideDelegate
		// extension supplies the delegate.
		sym, _ := c.scope.find(r.Name)
		prop := sym != nil || c.topVar(r.Name) != nil || c.cls != nil && c.memberProp(c.cls, r.Name) != nil
		if !prop && len(c.topFuns(r.Name)) > 0 {
			return noWant
		}
	}
	cls := c.u.ext.class("kotlin/reflect/KProperty")
	if cls == nil {
		return noWant
	}
	return types.GenericType(cls, []types.Arg{{V: types.Star}})
}

// delegateExprWant returns the type that delegate x of a property of type
// t, in a class whose this is of type this, is expected to have.
func (c *Checker) delegateExprWant(x syntax.Expr, t, this types.Type) types.Type {
	call, ok := x.(*syntax.Call)
	if !ok {
		return noWant
	}
	id, ok := call.Fun.(*syntax.Ident)
	if !ok {
		return noWant
	}
	if cls := c.findClass(id.Name); cls != nil && len(cls.TypeParams) > 0 && id.Name != "lazy" {
		// A generic class's constructor, of a ReadOnlyProperty (or a
		// ReadWriteProperty): its type arguments are inferred from the
		// property's type, as for clikt's NullableLateinit<T>.
		rop := c.u.ext.class("kotlin/properties/ReadOnlyProperty")
		if rop == nil {
			return noWant
		}
		found := false
		cls.Supertypes(func(s *types.ClassSym) bool {
			found = s == rop
			return !found
		})
		if !found {
			return noWant
		}
		return types.GenericType(rop, []types.Arg{{T: this}, {T: t}})
	}
	if l := c.passedThrough(call, id.Name); l != nil {
		// remember { mutableStateOf(null) }: the lambda's result is.
		if n := len(l.Body.Stmts); n > 0 {
			if e, ok := l.Body.Stmts[n-1].(*syntax.ExprStmt); ok {
				return c.delegateExprWant(e.X, t, this)
			}
		}
		return noWant
	}
	lazy := c.u.ext.class("kotlin/Lazy")
	if id.Name != "lazy" || lazy == nil || !c.stdlibLazy() {
		return c.delegateFunWant(id.Name, t)
	}
	return types.GenericType(lazy, []types.Arg{{T: t}})
}

// stdlibLazy reports whether lazy is the standard library's, which returns
// a Lazy, and not a function of the program's or imported that hides it.
func (c *Checker) stdlibLazy() bool {
	for _, f := range c.topFuns("lazy") {
		ensureFun(f)
		if f.Ret.K != types.Class || f.Ret.C.Name != "kotlin/Lazy" {
			return false
		}
	}
	return true
}

// passedThrough returns call's trailing lambda if every function with its
// name returns what the lambda returns: the type parameter T of Compose's
// remember(calculation: () -> T): T.
func (c *Checker) passedThrough(call *syntax.Call, name string) *syntax.Lambda {
	if !call.Trailing() {
		return nil
	}
	l, ok := call.Args[len(call.Args)-1].(*syntax.Lambda)
	if !ok || l.Ref != nil {
		return nil
	}
	fs := append(c.topFuns(name), c.kotlinFuns(name, false)...)
	if len(fs) == 0 {
		return nil
	}
	for _, f := range fs {
		ensureFun(f)
		if !f.Ret.IsParam() || !slices.Contains(f.TypeParams, f.Ret.Param()) || len(f.Params) == 0 {
			return nil
		}
		ft := f.Params[len(f.Params)-1].Type
		if !ft.IsFunc() {
			return nil
		}
		r := ft.A.Get(ft.A.Len() - 1).T
		if !r.IsParam() || r.Param() != f.Ret.Param() {
			return nil
		}
	}
	return l
}

// delegateFunWant returns the type that a call of the generic functions
// with a name is expected to have as the delegate of a property of type
// t: C<t>, if they return a C<T> for their type parameter T and C's
// getValue returns its type parameter. ktor's var interceptors: List<...>?
// by atomic(null) is an AtomicRef<List<...>?>, not an AtomicRef<Nothing?>.
// A property of a primitive type is left to the overloads that take one,
// if there are any: atomic(0) for an AtomicInt.
func (c *Checker) delegateFunWant(name string, t types.Type) types.Type {
	if t.K == types.Invalid {
		return noWant
	}
	var out *types.ClassSym
	plain := false // an overload that isn't generic
	fs := append(c.topFuns(name), c.kotlinFuns(name, false)...)
	if c.cls != nil {
		// Extensions of this: a Fragment's viewModels().
		for _, cl := range c.extCallees(name, c.cls.This()) {
			fs = append(fs, cl.f)
		}
	}
	lazy := c.u.ext.class("kotlin/Lazy")
	for _, f := range fs {
		ensureFun(f)
		r := f.Ret
		if r.K != types.Class || r.A.Len() != 1 || !r.A.Get(0).T.IsParam() || !slices.Contains(f.TypeParams, r.A.Get(0).T.Param()) {
			plain = plain || len(f.TypeParams) == 0
			continue
		}
		cls := r.C
		cls.Ensure()
		if len(cls.TypeParams) != 1 {
			continue
		}
		// getValue returns the class's type parameter: a member's, or
		// Lazy's extension for a Lazy of it.
		ofLazy := false
		if lazy != nil {
			l, ok := c.asSuper(types.GenericType(cls, []types.Arg{{T: types.ParamType(cls.TypeParams[0])}}), lazy)
			ofLazy = ok && l.A.Get(0).T.IsParam() && l.A.Get(0).T.Param() == cls.TypeParams[0]
		}
		if !ofLazy && !slices.ContainsFunc(c.javaMethods(cls, "getValue"), func(g *types.FunSym) bool {
			ensureFun(g)
			return len(g.Params) == 2 && g.Ret.IsParam() && g.Ret.Param() == cls.TypeParams[0]
		}) && !c.extGetsParam(cls) {
			continue
		}
		if out != nil && out != cls {
			return noWant
		}
		out = cls
	}
	if out == nil || plain && t.IsPrimitive() {
		return noWant
	}
	return types.GenericType(out, []types.Arg{{T: t}})
}

// extGetsParam reports whether an extension getValue in scope returns
// generic class cls's type parameter: Compose's State<T>.getValue, for
// a MutableState<T>.
func (c *Checker) extGetsParam(cls *types.ClassSym) bool {
	p := cls.TypeParams[0]
	t := types.GenericType(cls, []types.Arg{{T: types.ParamType(p)}})
	return slices.ContainsFunc(c.extCallees("getValue", t), func(cl callee) bool {
		g := cl.f
		ensureFun(g)
		if len(g.Params) != 2 || !g.Ret.IsParam() || g.Recv.K != types.Class || g.Recv.A.Len() != 1 {
			return false
		}
		a := g.Recv.A.Get(0).T
		if !a.IsParam() || a.Param() != g.Ret.Param() {
			return false
		}
		s, ok := c.asSuper(t, g.Recv.C)
		return ok && s.A.Len() == 1 && s.A.Get(0).T.IsParam() && s.A.Get(0).T.Param() == p
	})
}

// funTypeParams lists the type parameters visible in a function: its own,
// then its class's.
func funTypeParams(f *types.FunSym, cls *types.ClassSym) []*types.TypeParamSym {
	if cls == nil || len(cls.TypeParams) == 0 {
		return f.TypeParams
	}
	return append(f.TypeParams[:len(f.TypeParams):len(f.TypeParams)], cls.TypeParams...)
}

func (c *Checker) assignable(from, to types.Type, p syntax.Pos, name string) {
	if c.pclaSub != nil {
		// A fixup run again with what a builder's variables were inferred
		// as (see pclaCommit) has the types it was made with.
		from, to = c.pclaSub.Apply(from), c.pclaSub.Apply(to)
	}
	if !c.subtype(from, to) {
		if from.K == types.Null && strings.HasSuffix(name, "_TYPE_MISMATCH") {
			// kotlinc names null where a non-null value is expected so,
			// whatever expects it.
			name = "NULL_FOR_NONNULL_TYPE"
		}
		c.errorf(p, name, "type mismatch: inferred type is %s but %s was expected", from, to)
	}
}

// assignableExpr checks, as assignable, that expression x of type from
// can be assigned to a to. As kotlinc does, only a null literal is
// NULL_FOR_NONNULL_TYPE: another value of type Nothing?, as a variable
// smart cast by x == null, is a mismatch of what expects it.
func (c *Checker) assignableExpr(from, to types.Type, x syntax.Expr, p syntax.Pos, name string) {
	n := len(c.errs)
	c.assignable(from, to, p, name)
	if isNullLit(x) {
		return
	}
	for _, e := range c.errs[n:] {
		if e.Name == "NULL_FOR_NONNULL_TYPE" {
			e.Name = name
		}
	}
}

// cancelled reports whether done, a context's Done channel, is closed.
func cancelled(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// workerPanic is a panic in one of CheckContext's workers, with the
// worker's stack.
type workerPanic struct {
	v     any
	stack []byte
}

func (p *workerPanic) String() string { return fmt.Sprintf("%v\n\nworker stack:\n%s", p.v, p.stack) }

// closing returns the position of b's closing brace, where kotlinc reports
// what a block lacks at its end, or of b if it has none.
func closing(b *syntax.Block) syntax.Pos {
	if b.End.Line > 0 {
		return b.End
	}
	return b.P
}

// nothingLike reports whether t is Nothing, Nothing? or a type parameter
// bounded by one, which no array can hold elements of.
func nothingLike(t types.Type) bool {
	switch t.K {
	case types.Nothing, types.Null:
		return true
	case types.TypeParam:
		if tp := t.Param(); tp != nil {
			return slices.ContainsFunc(tp.Bounds, func(b types.Type) bool { return b.K == types.Nothing || b.K == types.Null })
		}
	}
	return false
}

// varargPos returns the position of p's vararg modifier, where kotlinc
// reports what is wrong with a vararg parameter, or of p.
func varargPos(p *syntax.Param) syntax.Pos {
	for _, m := range p.Mods {
		if m.Name == "vararg" {
			return m.P
		}
	}
	return p.P
}

// jvmStaticNonPublic is the message of JVM_STATIC_ON_NON_PUBLIC_MEMBER.
const jvmStaticNonPublic = "only public members in interface companion objects can be annotated with '@JvmStatic'"

// jvmStaticInInterfaceCompanion reports @JvmStatic on a property of an
// interface's companion object, or on its accessors, that isn't public,
// or whose setter isn't (JVM_STATIC_ON_NON_PUBLIC_MEMBER): an
// interface's static methods are public.
func (c *Checker) jvmStaticInInterfaceCompanion(d *syntax.PropDecl) {
	setter := d.Visibility
	if d.SetterVisP.Line != 0 {
		setter = d.SetterVis
	}
	if a := d.Find("", "JvmStatic"); a != nil && (d.Visibility != syntax.Public || d.Mutable && setter != syntax.Public) {
		c.errorf(a.P, "JVM_STATIC_ON_NON_PUBLIC_MEMBER", jvmStaticNonPublic)
	}
	if a := d.Find("get", "JvmStatic"); a != nil && d.Visibility != syntax.Public {
		c.errorf(a.P, "JVM_STATIC_ON_NON_PUBLIC_MEMBER", jvmStaticNonPublic)
	}
	if a := d.Find("set", "JvmStatic"); a != nil && d.Mutable && setter != syntax.Public {
		c.errorf(a.P, "JVM_STATIC_ON_NON_PUBLIC_MEMBER", jvmStaticNonPublic)
	}
}

// inlineAccessorDecl reports whether d is an inline property's accessor, or
// one declared inline: inline val p get() = ..., val p inline get() = ....
func inlineAccessorDecl(d *syntax.FunDecl) bool {
	if d.AccessorOf == nil {
		return false
	}
	pd, ok := d.AccessorOf.Decl.(*syntax.PropDecl)
	return ok && (pd.Inline || d.Name == "get" && pd.InlineGetter || d.Name == "set" && pd.InlineSetter)
}

// inlineAccessorBody reports whether the code is in an inline accessor's
// body (see inlineAccessorDecl).
func (c *Checker) inlineAccessorBody() bool {
	if c.fn == nil {
		return false
	}
	d, ok := c.fn.Decl.(*syntax.FunDecl)
	return ok && inlineAccessorDecl(d)
}

// abstractAccessor reports whether property d's getter, or setter if set,
// is written abstract, without a body.
func abstractAccessor(d *syntax.PropDecl, set bool) bool {
	for i, ms := range d.AccessorMods {
		if d.AccessorSets[i] != set {
			continue
		}
		for _, m := range ms {
			if m.Name == "abstract" {
				return true
			}
		}
	}
	return false
}

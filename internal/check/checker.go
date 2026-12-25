package check

import (
	"fmt"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
	"github.com/barteo/kotlin-compiler-go/psi"
)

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
	// quiet counts the quietly calls under way, in which the checker
	// records nothing (see recorder).
	quiet int
	// frontSuspends are the suspend calls in lambdas that kotlinc's
	// frontend takes for inlined and kc's backend doesn't inline (see
	// inlineJumps.frontOnly), which the code around them can suspend:
	// kc can't compile them (see frontInlineSuspends).
	frontSuspends []syntax.Pos
	// errorSafeErrs are the error types of the union receivers of
	// error-safe calls, x|.f(), which their results take (see
	// errorSafeResult).
	errorSafeErrs map[*syntax.Member][]types.Type
	u             *Universe
	// constTrims are the calls of trimMargin in constant expressions,
	// which the evaluator reports (see
	// constTrimMargins).
	constTrims map[*syntax.Call]bool
	// refNames are the bound references x::m whose name, x::m.name, the
	// checker made a string: of a member m, x must be a constant.
	refNames map[*syntax.Member]*syntax.Lambda
	// loopRanges are the ranges of the for loops that destructure their
	// elements, by the destructuring declarations that do it, where
	// kotlinc reports what is wrong with the components.
	loopRanges map[*syntax.Destructure]syntax.Pos
	// paramDestructs are the destructuring declarations of lambdas'
	// destructured parameters, { (a, b) -> }, and of for loops'
	// variables, for ((a, b) in xs), and paramEntries the variables they
	// declare, which the body may shadow as it may a parameter or a
	// loop's variable; inParamDestructure is set while one is checked.
	paramDestructs     map[*syntax.Destructure]bool
	paramEntries       map[*types.VarSym]bool
	inParamDestructure bool
	// namedRecv are the receivers of the member calls with named
	// arguments, for ambiguousParamName.
	namedRecv map[*syntax.Call]namedRecv
	// kotlinNames are the Java methods that override functions of
	// Kotlin, by receiver class and method, with their names (see
	// kotlinNamed).
	kotlinNames map[[2]any]*types.FunSym
	file        *syntax.File
	pkg         *Package            // the file's package
	classes     []*syntax.ClassDecl // the file's classes, nested ones too
	// suspendReified are the calls of the program's inline functions
	// with a suspend function type in a reified type argument, which
	// typeOfSuspend checks.
	suspendReified []*syntax.Call
	aliases        []*syntax.TypeAliasDecl // the file's typealiases, nested ones too
	temps          int                     // temporaries named so far, for unique names
	inlineCalls    []inlineCall            // calls among the program's inline functions, for cycles
	inlineDecls    []*syntax.FunDecl       // the file's inline functions that are copied into callers
	// anon are the classes of the file's object expressions, with the
	// code around each; anonCount numbers them, by enclosing function.
	anon      map[*types.ClassSym]*anonCtx
	anonCount map[string]int
	// deferred counts the locals declared without a value, and
	// localDelegates is set if the file has local delegated properties:
	// without them, the passes that look for them are skipped.
	deferred       int
	localDelegates bool
	// mustInit are the properties reported as needing an initializer
	// (see initReported).
	mustInit map[*types.VarSym]bool
	// openDeferred are the open properties with a field and no
	// initializer of classes, which need one even where the constructors
	// assign them (see classAssignment).
	openDeferred map[*types.VarSym]bool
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
	// substs are the substitutions of class types that classSubst keeps
	// while keepSubsts is set: while the file's bodies are checked.
	substs     map[substKey]types.Subst
	keepSubsts bool
	// funcTypes are the function types resolved, whose parameters'
	// names checkNames checks.
	funcTypes []*syntax.TypeRef
	inRef     int // in callable references, which see properties' own types, not their fields'
	// refWant is the expected type of the callable reference checkRef
	// checks, if it is a function type: a local function that doesn't
	// fit it gives way to a top-level one that does (see refFuns).
	refWant *lambdaWant
	// refCount numbers the locals holding bound references' receivers.
	refCount int
	// thisRefs are the locals holding the receivers of references bound
	// to this, this::p, which may name members private to this.
	thisRefs []*types.VarSym
	// ambiguities counts the ambiguous calls reported, and
	// hiddenAmbiguities those not reported as an argument's type is an
	// error, as K2 doesn't report them, though their call fails all the
	// same (see onlyOpApplies).
	ambiguities, hiddenAmbiguities int
	// localClasses are the file's local classes' capture frames.
	localClasses map[*types.ClassSym]localClassFrame
	// castThisAssigns are the assignments' targets that assign the
	// intersection override of a property of this smart cast to a
	// subclass (see castThisProp), which don't initialize it.
	castThisAssigns map[syntax.Expr]bool
	// powerTrial is set while powerCall checks a copy of a call, and
	// powerTree is the file's psi tree, once it needs it.
	powerTrial bool
	// explaining is set while the arguments of a call that power-assert
	// explains are checked.
	explaining bool
	powerTree  *psi.Snapshot
	// annotated is what annotatedClasses.has found for this file.
	annotated map[annotatedKey]bool
	// writtenTargets are the targets of assignments, x = v and x += v,
	// and of x++ and x--, as written, by the statement, where the checker
	// rewrites them, as a receiver's property a to this.a: the
	// parentheses, labels and annotations around them are those of the
	// targets written (see wrappedTarget).
	writtenTargets map[any]syntax.Expr
	// indexCalls are the get and set calls of indexing operators, a[i] and
	// a[i] = v, whose arguments K2 constrains as an assignment's value:
	// not as an argument's (see tvar.argUp).
	indexCalls map[*syntax.Call]bool
	// componentCalls are the componentN() calls of destructuring
	// declarations (componentStmt).
	componentCalls map[*syntax.Call]bool
	// notAllowedRets are the values of returns that can't leave the
	// expression-bodied function they name, whose return type is being
	// inferred, by the function: checked against it once it is (see
	// notAllowedReturn).
	notAllowedRets map[*syntax.FunDecl][]notAllowedRet
	// notAllowedBare are the bare returns to a lambda, by the lambda,
	// that can't leave the lambda that is its result: checked against
	// its result type once it is inferred (see notAllowedLambdaReturn).
	notAllowedBare map[*syntax.Lambda][]syntax.Pos
	// ctxViews are the views of functions that calls passing context
	// arguments by name resolve against (see ctxView).
	ctxViews map[ctxViewKey]*types.FunSym
	// typeAnnots are the annotated types to check (typeannot.go).
	typeAnnots []typeAnnot

	// The rest of the checker's state, by concern.
	state        // per-declaration state, saved around nested inference
	fileImports  // what the file's imports bring into scope
	lookupCaches // per-file caches of class path lookups
	diagnostics  // the file's errors and warnings
	classShape   // what resolving the file's class headers found
	contractInfo // the file's contracts, taken out of bodies
	annotState   // annotations' arguments and what is being annotated
	flowVars     // smart casts of local variables and stable values (flow.go)
	csrState     // context-sensitive resolution (csr.go)
	pclaState    // builder inference (pcla.go)
	lambdaNotes  // how the file's lambdas are passed and checked
	aliasCalls   // constructor and invoke calls through typealiases
	warnNotes    // facts noted while checking for the later passes
	composeState // Compose's composable references and SAM conversions
	serialState  // kotlinx.serialization (serialization.go)
	checking     // what is being checked or resolved right now
}

// fileImports holds what a file's imports bring into scope, resolved
// before signatures and read-only afterwards.
type fileImports struct {
	imports map[string]*types.ClassSym // explicitly imported classes by name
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
	// objectStars are the star imports of the program's objects, whose
	// inherited members importInheritedStars imports.
	objectStars []aliasStar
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
	// aliasClassImports are the typealiases of a library that imports
	// holds as their classes, by their names in the file: import
	// kotlin.collections.HashSet.
	aliasClassImports map[string]*types.AliasSym
}

// lookupCaches are the results of name lookups that search the class
// path, which are the same throughout a file: they spare the shared
// tables' locks. They hold no facts of their own.
type lookupCaches struct {
	// Results of name lookups that search the class path, which are the
	// same throughout the file. They spare the shared tables' locks.
	classCache map[string]classifier
	starCache  map[string][]classifier // see starClassifiers
	funCache   map[funKey][]*types.FunSym
	levelCache map[levelKey][][]*types.FunSym // see extLevels
	looked     lookups                        // the lookups recorded (see lookups.go)
}

// diagnostics are a file's errors and warnings (see errorf and warnf).
type diagnostics struct {
	errs []*syntax.Error
	// warns are the file's warnings, apart from errs, which speculative
	// checks roll back and count. Warnings are found by passes over the
	// checked code (see warnf).
	warns  []*syntax.Error
	warned map[warnKey]bool
}

// classShape holds what resolving a file's class headers found out
// about its classes' supertypes and type parameters' bounds: cycles,
// error and misplaced supertypes, bounds that didn't resolve.
type classShape struct {
	// unresolvedBounds are the type parameters whose bounds resolveBounds
	// hasn't resolved yet, which a union type's component takes for
	// bounded by an error, as kotlinc does (nonRichError).
	unresolvedBounds map[*types.TypeParamSym]bool
	// superCallNoPrimary are the classes without a primary constructor
	// whose supertype is initialized (reported, and the call dropped):
	// kotlinc's class still has a primary constructor without
	// parameters, a candidate of this() in its secondary ones.
	superCallNoPrimary map[*syntax.ClassDecl]bool
	// noPrimaryCalls are those classes' dropped superclass calls, whose
	// arguments K2 still resolves (see noPrimarySuperArgs).
	noPrimaryCalls map[*syntax.ClassDecl]*syntax.Call
	// boundRefs are, for the type parameters with a bound that doesn't
	// resolve, the bounds that do, as Sym.Bounds has their types.
	boundRefs map[*syntax.TypeParam][]*syntax.TypeRef
	// errorSupers are the classes with a supertype of the error type,
	// whose members, as FIR's, may override anything.
	errorSupers map[*syntax.ClassDecl]bool
	// interfaceSupers are the classes the interfaces inherit from, which
	// is reported: as in FIR, their members override those classes'.
	interfaceSupers map[*syntax.ClassDecl][]*types.ClassSym
	cyclic          []*syntax.ClassDecl // classes that inherit from themselves
	// cyclicAt are, for a class of cyclic whose cycle goes through the
	// class path, Java sources or other files, the supertypes it is
	// reported on (see findCycles).
	cyclicAt map[*syntax.ClassDecl][]syntax.Pos
	// delegatedClasses are the classes, not interfaces, that supertypes
	// delegate to (DELEGATION_NOT_TO_INTERFACE), which aren't supertypes
	// but in which findCycles finds cycles as kotlinc does.
	delegatedClasses map[*syntax.SuperType]types.Type
	// writtenAny are the supertypes that name Any, which kotlinc checks
	// as a class's, though the class's superclass is the default one.
	writtenAny map[*syntax.SuperType]bool
	// delegatedTwice are the interfaces that supertypes appearing twice
	// (SUPERTYPE_APPEARS_TWICE) delegate to, against which K2 still
	// checks the delegates: TYPE_MISMATCH of I by a, I by b.
	delegatedTwice map[*syntax.SuperType]types.Type
	// cyclicKeep are, for a class of cyclic, its supertypes that don't
	// lead back to it, which it keeps, as in FIR: only the supertypes in
	// the cycle are left out.
	cyclicKeep map[*syntax.ClassDecl][]types.Type
}

// contractInfo holds what a file's contracts left behind once
// dropContracts took them out of the functions' bodies.
type contractInfo struct {
	// contractReads are the contract statements that aren't effects,
	// whose reads are reported once declarations are resolved.
	contractReads []contractRead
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
	// inferredActuals are the expect and actual declarations whose types
	// inferredActualTypes compares, once the actual one's is inferred.
	inferredActuals []inferredActual
	// expectPairs are the expect declarations and the actual ones of this
	// file they match, which expectIgnorability, expectAnnotations and
	// expectEqualityBounds compare.
	expectPairs []expectPair
	// annotName is the name of the annotation whose arguments
	// annotationValues checks, as written.
	annotName string
	// inCommon is set on the checker of a file of a common fragment,
	// one another refines.
	inCommon bool
	// contractCalls are, by body, the calls of the contract's builder
	// functions, returns, implies, callsInPlace and the like, which are
	// @ExperimentalContracts too.
	contractCalls map[*syntax.Block][]syntax.Pos
	// extContractCalls are those of them that need
	// kotlin.contracts.ExperimentalExtendedContracts too.
	extContractCalls map[*syntax.Block][]syntax.Pos
	// contractStmts are, by body, the contract's statements that aren't
	// effects, in a copy of its contract { } call, which checkFun checks
	// as code, for the errors K2 reports of them as it resolves the
	// contract's lambda.
	contractStmts map[*syntax.Block]*syntax.Call
}

// annotState holds what the checks of annotations and their arguments
// need: the annotated expressions in arguments, and what is being
// annotated while an annotation is checked.
type annotState struct {
	// argAnnotated are the expressions annotated in annotations'
	// arguments, which the parser recorded (syntax.ParseAnnotatedArg).
	argAnnotated map[any]bool
	// argAnnotations are those expressions' annotations, by expression,
	// which opt in to markers for them (@OptIn).
	argAnnotations map[any][]syntax.Annotation
	// argScopes are the annotations of the annotated expressions that
	// expressions in annotations' arguments are in, by expression: an
	// annotation's values, which flatten arrays, don't hold those.
	argScopes map[any][]syntax.Annotation
	// argObjects are the object expressions in annotations' arguments,
	// which walkCode doesn't reach, for REDUNDANT_VISIBILITY_MODIFIER.
	argObjects []*syntax.ObjectExpr
	// annotArgs is set while an annotation's argument is checked (see
	// arrayLiteralOutsideAnnotation).
	annotArgs int
	// nestedAnnots counts the annotations being checked as arguments
	// of others: Bar(...) of @Baz(Bar(...)).
	nestedAnnots int
	// accessorBodies is set, while a property's annotations are checked,
	// for its getter and setter if declared with bodies (see repeatRank).
	accessorBodies [2]bool
	// headerParams are the parameters of the constructor whose
	// parameters' annotations are checked: their arguments see them.
	headerParams []*types.VarSym
	// annotNested is the class whose annotations, or whose supertypes',
	// are checked, which checkAnnotations makes the state's annotCls.
	annotNested *types.ClassSym
	// annotAlias is the class a typealias nested in it, not inner, is
	// declared in while the alias's annotations are checked (see
	// state.aliasIn).
	annotAlias *types.ClassSym
	// annotTParams are the type parameters that the arguments of the
	// annotations being checked see (see declTParams).
	annotTParams []*types.TypeParamSym
}

// flowVars holds the smart casts of local variables and stable values,
// and what decides whether they are stable (see flow.go).
type flowVars struct {
	// unstableCasts are the smart-cast types of the local vars that
	// lookupVar couldn't smart cast, since a closure may assign them.
	unstableCasts map[*syntax.Ident]types.Type
	// shadowSyms are the variables that stand for the reads of properties
	// that aren't stable in smart casts (see shadowKeyOf).
	shadowSyms map[shadowKey]*types.VarSym
	// closureShadows are those of shadowSyms that stand for a captured
	// local var (see capturedUnstable), or a property of one.
	closureShadows map[*types.VarSym]bool
	// lastUnstable is the type that the last lookupVar couldn't smart
	// cast its variable to, if any.
	lastUnstable types.Type
	// getterRefined are the property reads, of a variable's property,
	// whose type the getter's cond implies returnsNotNull() narrows, with
	// the getter's type: see varStmt.
	getterRefined map[syntax.Expr]types.Type
	// Smart casts of local vars (see flow.go): where each is declared,
	// whether code outside a frame reading it assigns it, the types that
	// nested code assigns it, and that each frame does, the next block's
	// exit to record, and the statement being checked.
	varSites      map[*types.VarSym]varSite
	concurrent    map[varFrame]bool
	nestedAssigns map[*types.VarSym][]types.Type
	// argAssigned counts, for each var, the calls being checked one of
	// whose arguments before the current one has a lambda in a call that
	// assigns it: K2 analyzes such a lambda with the call, after the
	// arguments, so the var's smart casts in them are unstable, y of
	// bar(Z.of({ y = null }), y!!, y).
	argAssigned map[*types.VarSym]int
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
}

// csrState holds what context-sensitive resolution resolved, and the
// expected types it resolves simple names by (see csr.go).
type csrState struct {
	// csrResolved are the simple names context-sensitive resolution
	// resolved (see csrValue).
	csrResolved map[*syntax.Ident]bool
	// csrTypes are the type names of an is or an as that context-
	// sensitive resolution resolved (see csrType).
	csrTypes map[*syntax.TypeRef]bool
	// csrKnown are the types known of the subject of the is or the as
	// whose type is being resolved, besides its type (see
	// csrSubjectClass).
	csrKnown []types.Type
	// csrCompared is the call compared with a value, a == id(X), whose
	// expected type, the value's, a simple name among its arguments does
	// not resolve by (see csrCompared).
	csrComparedCall syntax.Expr
	// csrBranches are the types of the branches before the one a simple
	// name ends, by which it resolves as by its expected type (see
	// csrBranch).
	csrBranches map[*syntax.Ident][]types.Type
	// csrUntargeted are the simple names that end the lambdas of a
	// branch completed with only the other branches' type, which K2
	// doesn't resolve by it (see csrBranchTails).
	csrUntargeted map[*syntax.Ident]bool
	// csrArgWants are the expected types of the simple names passed to a
	// call with several candidates that resolve only by them (see
	// csrPlainCandidates).
	csrArgWants map[syntax.Expr]types.Type
	// csrArgTails are the simple names that end the branches of a try,
	// or of an if or a when passed to a call, whose value K2 checks
	// against the expected type as a call argument (see csrArgTail).
	csrArgTails map[*syntax.Ident]bool
	// csrMismatches are the types of those reported as not fitting it,
	// whose own type is the error type: for the warnings of a !! on one.
	csrMismatches map[*syntax.Ident]types.Type
}

// pclaState holds the state of builder inference, the inference of
// builder lambdas' variables from their bodies (see pcla.go), and the
// variables and lambdas left uninferred.
type pclaState struct {
	// stubDepth is the number of stubInference runs in progress.
	stubDepth int
	// stubs are the variables of builder lambdas' parameter types that
	// stubInference is inferring, with the run that records constraints on
	// them.
	stubs map[*types.TypeParamSym]*stubRun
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
	// builtLambdas are the builders' lambdas whose runs inferred their
	// variables (see tvar.built).
	builtLambdas map[*syntax.Lambda]bool
	// openLambdas are the lambdas whose parameters' types have a
	// variable that K2 keeps open while it checks them, as an earlier
	// lambda of the call ends with a builder's call (see tvar.builtLow):
	// a receiver of such a type that an extension doesn't take is
	// K2's contradiction of the variable's constraints (see
	// openRecvMismatch).
	openLambdas map[*syntax.Lambda]bool
	// frozenStubs are, for a lambda in a builder's lambda, the builder's
	// variables that are the types of its parameters only through its
	// call's variables, and frozenSyms those parameters: a member of one
	// doesn't fix the variable on demand, as in K2, where the parameter's
	// type is the call's variable (see postponedLambda).
	frozenStubs map[*syntax.Lambda][]*types.TypeParamSym
	frozenSyms  map[*types.VarSym]bool
	// fixedRecvs are the explicit receivers of calls whose type was a
	// builder's variable that the call fixed on demand (see
	// pclaWrongReceiver).
	fixedRecvs map[syntax.Expr]bool
	// argNest counts the type arguments that subtype is inside of (see
	// stubRun.add).
	argNest int
	// pclaRefSubs are the type arguments of the references whose
	// function's type parameters are variables of a builder's shared
	// system (see pclaRefVars).
	pclaRefSubs map[*syntax.CallableRef]types.Subst
	// uninferred are the local variables whose type has a type argument
	// that their initializer's call couldn't infer (see uninferredArg),
	// and uninferredRecv the lambdas whose receiver's type is a type
	// parameter that their call couldn't infer.
	uninferred     map[*types.VarSym]bool
	uninferredCall *syntax.Call // the last call that uninferredArg reported
	uninferredRecv map[*syntax.Lambda]uninferredRecv
	// uninferredThis are the errors of this in such a lambda, reported
	// once it is checked.
	uninferredThis map[*syntax.Lambda][]*syntax.Error
}

// uninferredRecv is the receiver's type parameter of a lambda that its
// call couldn't infer: its name, and whether K2 reports the receiver
// itself (see nestedRecvVar).
type uninferredRecv struct {
	name   string
	nested bool
}

// lambdaNotes holds what checking found out about a file's lambdas:
// how they are passed, which are inlined, and the results of those
// checked ahead of time.
type lambdaNotes struct {
	// argLambdas are the lambdas that are arguments of calls in the
	// file, once argLambda has looked for them.
	argLambdas map[*syntax.Lambda]bool
	// delegateRefs are the callable references that are properties'
	// delegates (see syntheticPropRef).
	delegateRefs map[*syntax.Lambda]bool
	// tailIfs are ifs without else that end a branch of the if a lambda
	// ends with: statements, not values (see markTailIfs).
	tailIfs map[*syntax.If]bool
	// returned is the value a function or a return is checked for
	// (returnValue): an if or when without else there, for a Unit
	// result, coerces its branches to Unit, as K2's return does.
	returned syntax.Expr
	// refNoFunc is the callable reference being checked where a value of
	// a final type is expected, which no function is (see refTarget).
	refNoFunc *syntax.Lambda
	// uninferredRefs are the callable references whose function's type
	// arguments couldn't be inferred, ::Foo7 of a class Foo7<T>: K2's
	// reference of an error type argument, which is still an input of an
	// @OnlyInputTypes variable (see onlyInputOK).
	uninferredRefs map[*syntax.CallableRef]bool
	// argRef is the callable reference being checked as a call's
	// argument, whose function or property, if its type is being
	// inferred, is the reference's inapplicable candidate (see
	// recursiveRef).
	argRef *syntax.Lambda
	// recvParamLambdas are the lambdas that may take an expected receiver
	// as their first parameter, as K2's postponed arguments: the values of
	// branches of an if or when, initializers of a declared type, and
	// arguments for a parameter whose type is a type parameter (see
	// markRecvParam).
	recvParamLambdas map[*syntax.Lambda]bool
	// varTailAnons are the anonymous suspend functions that end a lambda
	// whose result is a call's variable (see markVarTailAnon).
	varTailAnons map[*syntax.Lambda]bool
	// unitResultLambdas are the lambdas whose results, Unit, mismatch the
	// result type expected of them (see unitResultReturn).
	unitResultLambdas map[*syntax.Lambda]bool
	// noInferLambdas are the lambdas passed for @NoInfer parameters, whose
	// declared parameter types don't constrain the call's variables, each
	// with the start of its call, where a mismatch of its type is reported.
	noInferLambdas map[*syntax.Lambda]syntax.Pos
	// projectedLambdas are the lambdas passed for a parameter whose type
	// a receiver's projection made Nothing, whose mismatch is K2's
	// MEMBER_PROJECTED_OUT: t.testFun { } of a TestDummyClass<out R>.
	projectedLambdas map[*syntax.Lambda]bool
	// jumps says, for each inlined lambda, whether a non-local return,
	// break or continue can leave it.
	jumps map[*syntax.Lambda]inlineJumps
	// checked are lambda arguments checked while choosing an overload by
	// their result type, with the type of their bodies. postponedLambda
	// doesn't check them again.
	checked map[*syntax.Lambda]types.Type
}

// aliasCalls holds the calls of constructors and invoke operators
// through typealiases, and how they resolved.
type aliasCalls struct {
	// ctorAliasRef is the typealias use that a constructor call through
	// it, ctorAliasCall, is expanding, whose bounds only warn where they
	// aren't of the alias's arguments; aliasDeprecated are the calls
	// warned of so (see argBounds).
	ctorAliasRef    *syntax.TypeRef
	ctorAliasCall   *syntax.Call
	aliasDeprecated map[*syntax.Call]bool
	// placeholderViolated are the constructor calls with a placeholder
	// type argument, C<A, _>(), whose type arguments aren't within their
	// bounds: see placeholderBoundArgs.
	placeholderViolated map[*syntax.Call]bool
	// inferAliasArgs are the calls of typealiases' constructors that
	// infer the aliases' type arguments: see aliasConstruct.
	inferAliasArgs map[*syntax.Call]bool
	// aliasCtors are the calls of typealiases' constructors, with their
	// aliases: see ownParamArg.
	aliasCtors map[*syntax.Call]*types.AliasSym
	// invokeClasses are the calls C() by a class's name that call its
	// static invoke operator, a companion block's, and invokeAliases
	// those A() by a typealias's name that call an invoke operator of
	// the object or companion it expands to: K2 reports the class's and
	// the alias's deprecations there
	// (ReportDeprecationsOfClassifiersInImplicitInvokes).
	invokeClasses map[*syntax.Call]*types.ClassSym
	invokeAliases map[*syntax.Call]*types.AliasSym
	// aliasInners are the types of the calls of typealiases'
	// constructors of inner classes whose expansions fix the outer
	// class's type arguments: Generic<Int>.Inner of GIntI() for
	// typealias GIntI = Generic<Int>.Inner.
	aliasInners map[*syntax.Call]types.Type
	// libAliasCtors are the calls of constructors through a library's
	// typealias, which resolves to its class: HashSet(c) (see
	// tvar.strictFlex).
	libAliasCtors map[*syntax.Call]bool
	// aliasTypeArgs are the type arguments of the calls of typealiases'
	// constructors with explicit ones, rewritten as their classes'.
	aliasTypeArgs map[*syntax.Call][]*syntax.TypeArg
}

// warnNotes are facts noted while checking, by node, for the passes
// over checked code that run afterwards, mostly those that report
// warnings and dead code.
type warnNotes struct {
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
	// callExpected are the names of top-level functions used as values,
	// reported as FUNCTION_CALL_EXPECTED, with the one function of the
	// name, which K2 resolves them to: its deprecation and opt-in
	// markers are reported as of a call.
	callExpected map[*syntax.Ident]*types.FunSym
	// delegateExpr is the delegate expression being checked, a value
	// that isn't a receiver (see delegateValueOf).
	delegateExpr syntax.Expr
	// entryLocals are the local variables of inferred types initialized
	// with an enum entry (see csrAmbiguity).
	entryLocals map[*types.VarSym]bool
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
	// uselessPropArgs are the positions of the type arguments of names
	// written with them but without a call that kotlinc only warns of
	// until Kotlin 2.6 (see uselessPropTypeArgs), by the name.
	uselessPropArgs map[syntax.Expr]syntax.Pos
	// typedStatics are the positions of the type arguments of qualifiers
	// of static members, E<Int>.X, which kotlinc only warns of until
	// Kotlin 2.6 (see typedStatic), and if true, those of a companion
	// block's member, an error.
	typedStatics map[syntax.Pos]bool
	// branchJoins are, for each if and when that no expected type gave a
	// type, the join of its branches' types (see noteBranchJoin).
	branchJoins map[syntax.Expr]types.Type
	// coveredWhens are the whens with a subject whose branches cover all
	// its values, without an else.
	coveredWhens map[*syntax.When]bool
	// elseless are the ifs without an else and the whens that aren't
	// exhaustive used as expressions, which kotlinc reports (see
	// elselessJumps).
	elseless map[syntax.Expr]bool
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
	// platformArgs are the calls and property reads, *syntax.Call and
	// *syntax.Member, with a type argument they infer that is a Java
	// class that is a Kotlin one, java.lang.Integer of
	// java.lang.Integer::class.java: the Kotlin class's name.
	platformArgs map[any]string
	// warnVars are the vals and the file's properties without declared
	// types whose initializers are nullable or not null by Java
	// annotations kotlinc only warns by: see noteWarnVar.
	warnVars map[*types.VarSym]types.WarnNull
	// warnTypes are the types, for warnings, of the vals and the file's
	// properties without declared types whose initializers' type
	// arguments Java annotations kotlinc only warns by make nullable, as
	// a lambda's result infers them (noteWarnVar).
	warnTypes map[*types.VarSym]types.Type
	// callTypeArgs are the explicit type arguments of the calls that
	// have them, as written, for the warnings of warn_javaflow.go.
	callTypeArgs map[*syntax.Call][]types.Type
	// retypeArgs is a call resolved again, whose type arguments typeArgs
	// gives as it resolved them, without reporting their errors again
	// (see resolveWrongCount).
	retypeArgs *syntax.Call
	// inTypeArgs is set while a call's explicit type arguments are
	// resolved (see typeArgs): an unresolved parameter type of a function
	// type there is a placeholder that K2's lambda can't infer, not the
	// declared one whose own error it reports (see declUnresolvedParam).
	inTypeArgs bool
	// javaSamLambdas are the lambdas passed to the SAM constructors of
	// Java interfaces without explicit type arguments, Supplier { s },
	// whose results K2's FirJavaSamConstructorNullabilityChecker checks
	// against the interface's own types (see resultAssignable).
	javaSamLambdas map[*syntax.Lambda]bool
	// emptyInters are the calls with a type argument they infer that is
	// an intersection that is or may be empty: see
	// noteEmptyIntersection.
	emptyInters map[*syntax.Call]emptyInter
	// inferredBounds are the calls with a type argument they infer out
	// of its bounds: see noteInferredBounds.
	inferredBounds map[*syntax.Call]inferredBound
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
}

// composeState holds the composable references and the lambdas
// converted to composable fun interfaces (see compose.go).
type composeState struct {
	// composableRefs are the references being checked against function
	// types that aren't composable, refPlain, and those of them found to
	// name composables, refComposable: KComposableFunctionNs, as with
	// kotlinc, which mismatch those types (see composeCall).
	composableRefs map[*syntax.Lambda]int
	// samObjs are the objects of lambdas converted to fun interfaces
	// whose methods are composable where they aren't arguments of
	// functions that aren't generic, or the conversions of references
	// passed for them to generic ones, not yet put in their places in the
	// tree (see composableSAMLambda and placeSAMObjects).
	samObjs map[*syntax.Lambda]syntax.Expr
	// samIfaces are the fun interfaces that samImpls found lambdas
	// converted to which call bodies in DefaultImpls classes.
	samIfaces []*types.ClassSym
	// samTrials are the copies of such lambdas that samTrial checks, as
	// lambdas, to infer their interfaces' type arguments.
	samTrials map[*syntax.Lambda]bool
	// samTrialVars are the variables that samTrial inferred.
	samTrialVars map[*types.TypeParamSym]bool
}

// serialState holds what the serialization plugin needs of a file (see
// serialization.go).
type serialState struct {
	// serials are the file's classes annotated @Serializable, which the
	// serialization plugin adds members to: see serialization.go.
	serials []*serialInfo
	// serialFile is what the file's @UseSerializers and
	// @UseContextualSerialization say, or nil.
	serialFile *serialFileContext
	// serialMissing is the type argument the serialization plugin found
	// no serializer for, while it looked for a property's (noSerializer).
	serialMissing *serialMissing
	// localSerialAnnos are the annotations of the file's local classes
	// annotated @Serializable, those written before them too.
	localSerialAnnos map[*syntax.ClassDecl][]syntax.Annotation
	// serialFileRead is set once serialFileAnnotations has read the
	// file's annotations, and serialFileOK to what it reported.
	serialFileRead, serialFileOK bool
}

// checking holds what is being checked or resolved right now: each
// field is set by the code that checks some construct, for the code it
// calls, and is restored or cleared once that check is done. Unlike the
// other groups, it holds no results.
type checking struct {
	// inBlock is set for resolveFun and resolveProp to declare a
	// member of a companion block, its owner's static member (see
	// companion.go), which they take and clear.
	inBlock bool
	// impliesDepth bounds impliedNotNull's recursion through nested
	// calls' contracts.
	impliesDepth int
	// dotRecv is the member expression whose receiver is being checked,
	// for the errors of a type parameter on the left of its dot.
	dotRecv *syntax.Member
	// nameBasedRead is the property read of the entry of a name-based
	// destructuring declaration being checked (see destructure).
	nameBasedRead *syntax.Member
	// componentEntry is the operator function, componentN, whose call
	// initializes the typed entry of a positional destructuring
	// declaration being checked, and componentAt where a mismatch of
	// its type is reported (see destructure).
	componentEntry string
	componentAt    syntax.Pos
	// isRef is the type of the is check being resolved.
	isRef *syntax.TypeRef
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
	// wrongRecvRecv is the receiver type of the function wrongReceiver
	// last reported, if it reported one.
	wrongRecvRecv types.Type
	// pclaRigid are the type parameters that the call that failed a
	// builder's shared system gave its type (see pclaFailedCall): K2
	// fixes such a variable to the receiver type of the first candidate
	// that doesn't take its value (see pclaFixRigid).
	pclaRigid map[*types.TypeParamSym]bool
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
	// lookupCls is the class whose signatures are being resolved, for its
	// nested classes' names; in bodies, cls is.
	lookupCls *types.ClassSym
	// supersOf is the class whose supertypes are being resolved, which
	// may name its private nested classes: class A : I<A.N>.
	supersOf *types.ClassSym
	// headerBounds is the class whose type parameters' bounds are being
	// resolved; they don't see its nested classes: class A<T : Nested>.
	headerBounds *types.ClassSym
	// skipClassifier, while set, makes the classifier lookup pass over
	// the classifiers it reports, as to the next scope (see
	// valueObjectPast).
	skipClassifier func(classifier) bool
	// starFallback is set where a name that star imports give two
	// classifiers of isn't ambiguous: see classLitType.
	starFallback bool
	// clPlan is how the collection literal being checked as an argument
	// resolves (see clPlan), if it is passed for a parameter whose type
	// has the call's variables.
	clPlan *clPlan
	// clOuter are the types of the other branches of the if or when
	// whose branch the if or when being checked is, and of those it is a
	// branch of, which its collection literal branches take their class
	// from too (see clBranchFor).
	clOuter []types.Type
	// providing is the provideDelegate call of a delegate whose type is
	// inferred with its operators, while it is checked: its type
	// arguments' bounds are only warned of, as K2 does
	// (successfulProvideDelegateLeadsToRedGetValue of KT-61077).
	providing *syntax.Call
	// superCtorCall is a class's supertype's constructor call, B<X>(x) of
	// class A : B<X>(x), while it is checked.
	superCtorCall *syntax.Call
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
	// classLitRef is the type written on a class literal's left side
	// while it is resolved: the arguments of a typealias there have no
	// projection diagnostics, as K2 reports only
	// CLASS_LITERAL_LHS_NOT_A_CLASS of them.
	classLitRef *syntax.TypeRef
	// castFirst is the type of a cast's operand when the cast was first
	// checked: a call's candidates check a collection literal's
	// elements again, [x as T], after the cast has made x a T.
	castFirst map[*syntax.As]types.Type
	// refLHSOuter is set while the outer class of an inner class on a
	// callable reference's left side is resolved, Outer<A> of
	// Outer<A>.Inner<B>::f: there, as on the left side itself, a class
	// whose outer classes' type parameters it takes from the code around
	// it, as Inner<B>::f in Outer's code, is an error in kotlinc.
	refLHSOuter bool
	// ignoreContexts is set while mayTake is to take a function whose
	// context arguments aren't in scope (see contextlessFun).
	ignoreContexts bool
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
	// propCall is the last read x.f that K2 resolves as the call x.f()
	// of the value of an implicit receiver's property (see
	// implicitPropInvoked): invoking it is invoking the call's result.
	propCall *syntax.Member
	// resultChecked is the lambda last checked to choose a call's
	// candidate by its result (see byLambdaResult).
	resultChecked *syntax.Lambda
	// numericSub is set while candidates are compared with
	// EagerLambdaAnalysis, which takes Int as a subtype of Long (see
	// numericSubtype).
	numericSub bool
	// elaArg is the argument of the call being resolved that is being
	// checked: a call that is one is inferred with the outer call, which
	// EagerLambdaAnalysis takes into account (see lambdaInputs).
	elaArg syntax.Expr
	// lambdaTail is the last statement of the lambda whose body is being
	// checked, its result, which kotlinc resolves, as an argument,
	// without the expected type: see callExpr.
	lambdaTail syntax.Expr
	// delegCall is the last constructor call of a supertype, this(...),
	// super(...) or an enum entry's, resolved: K2's delegated constructor
	// call, not a function call, which EagerLambdaAnalysis leaves alone.
	delegCall *syntax.Call
	// origSAM is set while candidates compare by the fun interfaces
	// lambdas convert to, not their function types (see funInterfaceView).
	origSAM bool
	sink    *system // set while checking an argument whose inference joins its call's
	// opSink is the sink of an arithmetic operator's call to an operator
	// function, as an argument of another call: T of id(z + newA()), for
	// operator fun <T> Z.plus(a: A<T>): A<T> (see binaryOp).
	opSink struct {
		x *syntax.Binary
		s *system
	}
	// noBoundChecks is set while class bounds are resolved, before
	// all of them are known.
	noBoundChecks bool
	// boundDefNotNull holds the T & Any of the bounds being resolved,
	// whose T's bounds may not be known yet: T : Comparable<T & Any>.
	boundDefNotNull *[]boundDNN
	// tailBlock is a branch whose last statement, a call, is checked with
	// the inference system tailSink: see branch.
	tailBlock *syntax.Block
	// branchSink is the system of the delegate an if, a try or an
	// elvis is: see delegateValue.
	branchSink *system
	unitElvis  syntax.Expr    // see unitBody
	varTarget  *syntax.Member // see propBound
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
	// branchFun is set with branchArg where the call takes a function:
	// the lambdas of the branches that take their parameters' types from
	// it are postponed too, funSink while those are checked.
	branchFun, funSink bool
	tailSink           *system
	// refBody is the call a callable reference with an expected function
	// type makes, and refRet the result that type expects: see
	// byRefResult.
	refBody *syntax.Call
	refRet  types.Type
	refSys  *system // the system refRet's variables are of, or nil
	// refWritten is the type an unbound reference that makes refBody names,
	// A of A::f, whose candidates are those whose receiver takes an A.
	refWritten types.Type
	// refNoneFit is set when no candidate of refBody has a result that
	// fits refRet: K2's NONE_APPLICABLE of the reference.
	refNoneFit bool
	// refProp is set while the body of a property reference's lambda is
	// checked, which reads the property: of the properties of its name
	// that differ in their context parameters, it chooses as K2 chooses
	// a reference's candidate (see refPropAlts).
	refProp *refPropUse
	// tailWant is the result expected of the lambda whose body checkTail
	// checks with the tail system it makes, which still has the outer
	// call's variables: see tailWantReady.
	tailWant tailWant
	// lambdasSunk is set while the lambdas of a call that is an argument
	// of another run, before its system is merged into the other's: a
	// collection literal they end with may wait for it (see clTailPlan).
	lambdasSunk bool
	// boundTail is the lambda that ends a lambda whose result type is
	// only expected as a bound or a hint: its own result is then only a
	// bound too (see lambdaWant.boundRet).
	boundTail *syntax.Lambda
	// elvisCall is the call on the left of an elvis being checked, and
	// elvisWant the right sides whose type infers it (see elvisHint).
	elvisCall *syntax.Call
	elvisWant []syntax.Expr
	// elvisLeftOf are the right sides of the elvises that elvisInner is
	// on the left of, the innermost first: ys of (x ?: y) ?: y2.
	elvisInner  *syntax.Binary
	elvisLeftOf []syntax.Expr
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
	// incDecIndex is set while x[i]++ or ++x[i] checks the get and set of
	// x[i], whose errors kc names UNRESOLVED_REFERENCE, as K2 does in a
	// builder's lambda, rather than NO_GET_METHOD (see noIndexMethod).
	incDecIndex int
	// elvisFull is the elvis being checked, if any, that is completed on
	// its own (see standalone).
	elvisFull *syntax.Binary
	// samArg is the call being checked as an argument for a parameter of
	// a fun interface type: see ownParamArg.
	samArg *syntax.Call
	// nothingTail is set while the value of the return that a lambda's
	// last when gives is checked: see lambdaResult.nothingTail.
	nothingTail bool
	// returnedLambda is the lambda that a labeled return gives as a
	// lambda's value while it is checked, return@build { arg -> }: see
	// lambdaParams.
	returnedLambda *syntax.Lambda
	// untypedBranch is the lambda that a branch of an if or a when ends
	// with, completed without types for its parameters: see
	// branchLambda.
	untypedBranch *syntax.Lambda
	// unresolvedLambda is the lambda argument of a call whose callee is
	// unresolved being checked (see unresolvedArgs): its parameters
	// without types have K2's error type whose members it reports.
	unresolvedLambda *syntax.Lambda
	// subAtoms are the lambdas that a lambda chosen among candidates by
	// its result (see byLambdaResult) returns, that its check analyzed
	// already: checked again for the candidate chosen, they aren't, and
	// their parameter isn't inferred, as in K2.
	subAtoms map[*syntax.Lambda]bool
	// itResults are the lambdas that lambdas of no expected type result
	// in, which need parameters: see checkLambda1.
	itResults map[*syntax.Lambda]bool
	// bareRef is the type of an is or as being resolved, whose class's type
	// arguments may be left out, and bareSubject the type checked.
	bareRef     *syntax.TypeRef
	bareSubject types.Type
	// boundsRef is the bound of a function's or property's type
	// parameter whose arguments are being checked, which K2, as those of
	// a cast's or an is check's type (bareRef), reports out of their
	// bounds as UPPER_BOUND_VIOLATED_IN_TYPE_OPERATOR_OR_PARAMETER_BOUNDS_ERROR.
	boundsRef *syntax.TypeRef
	// outerSubst binds the outer class's type parameters of an inner class
	// whose constructor call is being checked: see innerConstruct.
	outerSubst types.Subst
	// recvAlias is the inner typealias whose constructor is being called
	// on an instance of its class, recv.P(), with the substitution of the
	// receiver's type arguments for the class's type parameters.
	recvAlias *recvAliasCall
	// noCapture is an implicit receiver that a lookup tries, which this
	// mustn't capture unless the lookup finds the name: see recvMember.
	noCapture *types.VarSym
	// errorRecv is set while errorRecvOperators looks up the extensions
	// that a receiver of an error type may call: all of them fit it.
	errorRecv bool
}

type state struct {
	// plugin is set in the body of a function that kc writes for a
	// compiler plugin (FunDecl.Plugin), in the initializer of such a
	// property (PropDecl.Plugin), and in their lambdas: its explicit
	// type arguments needn't be within their bounds, as kotlinc's
	// plugins, which write IR, don't check them either, and it may call
	// another module's internal constructors, as the @PublishedApi ones
	// that kotlinx.serialization's plugin calls.
	plugin      bool
	scope       *scope
	cls         *types.ClassSym
	this        *types.VarSym   // what smart casts of this narrow; nil outside classes
	fn          *types.FunSym   // nil in property initializers and init blocks
	clOfCall    *syntax.Call    // the call of a collection literal's of being resolved, which takes no extension
	clOfComp    *types.ClassSym // the companion clOfCall calls of on
	plainAssign bool            // lvalue checks the target of a plain assignment, x = v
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
	// inStaticMember is set, with staticCls, in the body of a member of
	// one of staticCls's companion blocks, which has no instance at all.
	inStaticMember bool
	// inCompanionExt is set, with inStaticMember, in the body of a
	// companion extension of staticCls, where its companion object's
	// members aren't in scope.
	inCompanionExt bool
	// annotCls is the class whose own annotations or supertypes'
	// annotations are checked, as staticCls is its outer class: a nested
	// class's, whose arguments don't see its outer class's instance
	// (see headerInaccessibleOuters).
	annotCls *types.ClassSym
	// aliasIn is the class a typealias whose annotations are checked is
	// nested in, not inner: as K2, their arguments don't see the class's
	// instance, which is INACCESSIBLE_OUTER_CLASS_RECEIVER, as of a
	// nested class's (see headerInaccessibleOuters).
	aliasIn *types.ClassSym
	// fileAnnot is set while the arguments of a file's annotations are
	// checked, where K2 reports no return as RETURN_NOT_ALLOWED.
	fileAnnot bool
	// nestedAlias is the typealias nested in a class whose right side is
	// being resolved, which its class's type parameters aren't in scope
	// of (see aliasCaptures).
	nestedAlias *types.AliasSym
	// shadowNotes is set while a property reference's get and set are
	// checked: the shadowed Java fields they use go to it, and
	// kpropLambda reports them of a bound reference.
	shadowNotes *[]shadowNote
	refShadow   *shadowNote
	// indepArgs is set for the next args of a call with no callee,
	// whose arguments K2 resolves each on its own (see unresolvedArgs).
	indepArgs bool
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
	// around is set in the arguments of a superclass's constructor and
	// in delegates, which kc checks outside the class: the state of the
	// code kotlinc sees them in, which the classes declared there are
	// named after, and enclosed by. An object expression's superclass
	// arguments are in the code around the object, and others in the
	// class's constructor.
	around *state
	// init is set in a class's constructor code: property initializers,
	// init blocks and secondary constructors, which can assign its vals
	// declared without a value.
	init bool
	// fileInit is set in the initializer or delegate of a top-level
	// property, which can assign the file's vals declared without a
	// value.
	fileInit bool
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

// recorder returns the universe's recorder, or nil while the checker
// checks code quietly, whose facts it doesn't keep.
func (c *Checker) recorder() Recorder {
	if c.quiet > 0 {
		return nil
	}
	return c.u.rec
}

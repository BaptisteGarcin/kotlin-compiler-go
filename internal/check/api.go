package check

import (
	"context"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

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
	// ParcelizeAnnotations are the qualified names of annotations that do
	// what @Parcelize does.
	ParcelizeAnnotations []string
	// AllOpen are the qualified names of the annotations of the all-open
	// compiler plugin, and NoArg the no-arg one's, whose constructors run
	// the class's initializers with NoArgInitializers: see allopen.go.
	AllOpen, NoArg    []string
	NoArgInitializers bool
	// SamWithReceiver and Assignment are the qualified names of the
	// annotations of the plugins of those names: see smallplugins.go.
	SamWithReceiver, Assignment []string
	// Lombok says that kotlinc's lombok plugin applies: its annotations on
	// Kotlin declarations are reported (see lombokAnnotation). The members
	// of Java classes are given to their sources, by javasrc.Lombok.
	Lombok bool
	// PowerAssert are the qualified names of the functions of the
	// power-assert plugin: see powerassert.go.
	PowerAssert []string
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

// SetAPIVersion has the library read its classes at API version v, as
// kotlinc's -api-version (see classfile.ParseAPIVersion), rather than
// classfile.DefaultAPIVersion: a declaration whose @SinceKotlin version
// is later is hidden, and @DeprecatedSinceKotlin's versions are judged
// against it. Call it before the library loads a class.
func (l *Library) SetAPIVersion(v string) {
	if v == classfile.DefaultAPIVersion {
		v = ""
	}
	l.t.api = v
}

// SetJSR305 has the library read the nullability of Java declarations
// with kotlinc's -Xjsr305 settings s: the report levels of JSR-305's
// nicknames and defaults. Call it before the library loads a class.
func (l *Library) SetJSR305(s JSR305) {
	if s.Default() {
		s = JSR305{}
	}
	l.t.jsr = s
}

// SetJSpecify has the library read jSpecify's annotations on Java
// declarations at report level l, kotlinc's -Xjspecify-annotations (see
// ParseJSpecify): strict, the default, ignore or warn. Call it before the
// library loads a class.
func (l *Library) SetJSpecify(level ReportLevel) {
	if level == LevelStrict {
		level = levelUnset
	}
	l.t.jspecify = level
}

// SetNullabilityAnnotations has the library read Java's nullability
// annotations at the report levels n gives them, kotlinc's
// -Xnullability-annotations (see ParseNullabilityAnnotations), and the
// others at their defaults. jSpecify's level is SetJSpecify's. Call it
// before the library loads a class.
func (l *Library) SetNullabilityAnnotations(n NullabilityAnnotations) {
	l.t.annView = annotationView(n)
}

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
			ok = t.methodSignature(f, owner, m.Sig, len(f.Params), m.BoundAnnotations, m.TypeNulls, false)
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
	if owner == nil || m.Visibility != syntax.Internal || m.PublishedAPI() != nil || jvmName(m, target) != "" {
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
	// ReturnValues is kotlinc's -Xreturn-value-checker: which unused
	// return values are reported, and the return value statuses of the
	// program's declarations, which their metadata keeps.
	ReturnValues ReturnValueMode
	// EscapingFunctions is kotlinc's -Xescaping-functions: +fq.name adds
	// a callable to those whose lambda arguments ESCAPING_CAPTURED_VARIABLE
	// judges, -fq.name removes one (see escapingCaptures).
	EscapingFunctions []string
	// NotMultiplatform is set for a compilation that isn't multiplatform,
	// as kotlinc's without -Xmulti-platform: the expect and actual
	// modifiers are errors (NOT_A_MULTIPLATFORM_COMPILATION).
	NotMultiplatform bool
	// Fragments are the fragments of a multiplatform module, nil for a
	// compilation of one: see Fragment.
	Fragments []Fragment
	// Lenient is kotlinc's -XXlenient-mode: an expect declaration needs
	// no actual one (NO_ACTUAL_FOR_EXPECT).
	Lenient bool
	// SeparateKmp is kotlinc's -Xseparate-kmp-compilation, of a
	// multiplatform compilation: K2's hierarchicalMultiplatformCompilation,
	// under which the classes of the types of the declarations'
	// receivers, parameters and results whose supertypes the class path
	// lacks are reported (MISSING_DEPENDENCY_SUPERCLASS), as the
	// fragments' own dependencies may lack them.
	SeparateKmp bool
	// ExpectActualClasses is kotlinc's -Xexpect-actual-classes: expect
	// and actual classes and typealiases are stable, without
	// EXPECT_ACTUAL_CLASSIFIERS_ARE_IN_BETA_WARNING.
	ExpectActualClasses bool
	// MatchExpects matches the program's expect declarations with its
	// actual ones, as K2 does (matchExpects), for a compilation of a
	// multiplatform module's fragments, such as kc's. The analysis API,
	// whose views of the fragments keep expect declarations of their own
	// (analysis/ka), leaves it unset.
	MatchExpects bool
	// JvmExposeBoxed is kotlinc's -Xjvm-expose-boxed: every declaration
	// that @JvmExposeBoxed could expose is exposed, as if its class had
	// the annotation, and those it can't are left as they are.
	JvmExposeBoxed bool
	// KotlinPackage reports a file in the kotlin package or one of its
	// subpackages, as kotlinc's KOTLIN_PACKAGE_USAGE without
	// -Xallow-kotlin-package: only the standard library may declare them.
	KotlinPackage bool
	// Features are the language features turned on or off by kotlinc's
	// -XXLanguage and the experimental features' flags; zero is Kotlin
	// 2.5's defaults.
	Features langfeat.Set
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
	conflicts(checkers, opts.Only)
	multifileSynthetic(checkers)
	for _, c := range checked {
		c.checkClashes()
	}
	unionSignatures(checked)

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
	u.bodies = true // before the workers start, which read it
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
	u.heldParams.Range(func(p *types.TypeParamSym, f *syntax.File) {
		if t := types.ParamType(p); types.HeldAs(t) != t {
			f.HeldParams = append(f.HeldParams, p)
		}
	})
	u.aliasUses.Range(func(ref *syntax.TypeRef, use *syntax.AliasUse) { ref.Alias = use })
	if !opts.Signatures {
		inferredAbbrevs(checkers)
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
	moduleAccessErrors(checked, jobs)
	localClassNames(checkers)
	returnValueStatuses(checkers)
	var errs, warns []*syntax.Error
	for _, c := range checked {
		c.shadowedErrors()
		c.dslErrors()
		c.versionOverloads()
		c.exposeBoxed(c.file.Decls, nil, false, c.u.jvmExposeBoxed)
		for _, d := range c.aliases {
			if d.Sym == nil || !d.Sym.Local { // checked where declared
				c.aliasArrayNothing(d)
			}
		}
		c.checkModifiers()
		c.checkExplicitAPI()
		c.kclassSignatures()
		c.classPathChecks()
		c.jvmDefaultModeAnnotations()
		c.typeOfSuspend()
		c.callArgErrors()
		if !opts.Signatures {
			c.inferredBoundErrors()
			c.dataCopyUseErrors()
		}
		c.wrappedLHSErrors()
		c.inferredActualTypes()
		c.expectEqualityBounds()
		c.expectAnnotationDefaults()
		c.actualDefaultArguments()
		if !opts.Signatures && opts.Warnings {
			c.expectIgnorability()
			c.expectAnnotations()
		}
		c.returnValueChecks(!opts.Signatures && opts.Warnings)
		c.checkNames(!opts.Signatures && opts.Warnings)
		if !opts.Signatures && opts.Warnings {
			c.localWarnings()
		}
		if !opts.Signatures && opts.DeadCode && !(opts.Warnings && c.u.extraWarnings) {
			if _, ok := c.recorder().(DeadCodeRecorder); ok {
				c.deadCode()
			}
		}
		if lang := opts.Features.Version(); lang != langfeat.Latest {
			c.oldWarnings(lang)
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
	errs = frontInlineSuspends(checked, errs)
	errs = missingActuals(u.missingActuals, errs)
	if opts.Features.On(langfeat.ExplicitContextArguments) {
		for _, c := range checked {
			unviewCalls(c.file)
		}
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
// DUPLICATE_CLASS_NAMES and PRIVATE_TYPE_USED_IN_NON_PRIVATE_INLINE_FUNCTION_ERROR,
// and the failures on a union type in a signature (unionSignatures) and
// on several labels on a for loop.
var backendErrorPrefixes = []string{"platform declaration clash", "inherited platform declarations clash", "accidental override", "duplicate JVM class name", "private type '", unionSignatureMsg, multipleLoopLabelsMsg}

// multipleLoopLabelsMsg is the message of the error of several labels on
// a for loop, l1@ l2@ for, which K2's frontend doesn't report, but its
// JVM backend fails on.
const multipleLoopLabelsMsg = "the JVM back end can't compile several labels on a for loop"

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

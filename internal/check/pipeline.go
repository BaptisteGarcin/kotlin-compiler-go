package check

import (
	"context"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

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
	u := &Universe{ctx: ctx, rec: rec, Pkgs: map[string]*Package{}, prefixes: map[string]bool{}, ext: lib.t,
		aliasFile: map[*types.AliasSym]*Checker{}, serialInterfaces: map[*syntax.ClassDecl]bool{}, optIns: lib.OptIns, returnValues: opts.ReturnValues,
		config: config{module: types.ModuleSuffix(lib.Module), noJVMDefault: lib.NoJVMDefault, jvmDefaultCompat: lib.JVMDefaultCompat,
			parcelize: lib.Parcelize, parcelizeAnnotations: lib.ParcelizeAnnotations, allOpen: lib.AllOpen, noArg: lib.NoArg, noArgInit: lib.NoArgInitializers, samWithReceiver: lib.SamWithReceiver, assign: lib.Assignment, lombok: lib.Lombok, powerAssert: lib.PowerAssert, powerNames: simpleNames(lib.PowerAssert), serialization: lib.Serialization, compose: lib.Compose, metro: lib.MetroPlan, partial: opts.Signatures,
			extraWarnings: opts.ExtraWarnings, experimentalWarnings: opts.ExperimentalWarnings, escapingFunctions: escapingFunctions(opts.EscapingFunctions),
			explicitAPI: opts.ExplicitAPI, explicitReturnTypes: opts.ExplicitReturnTypes, notMultiplatform: opts.NotMultiplatform, fragments: opts.Fragments, lenient: opts.Lenient, separateKmp: opts.SeparateKmp, expectActualClasses: opts.ExpectActualClasses, matchExpects: opts.MatchExpects, jvmExposeBoxed: opts.JvmExposeBoxed,
			kotlinPackage: opts.KotlinPackage, features: opts.Features, jvmTarget: max(int(opts.JVMTarget), 52), noJVMTarget: opts.NoJVMTarget}}
	u.lookups, _ = rec.(LookupRecorder)
	if o, ok := rec.(lookupOptOut); ok && !o.RecordsLookups() {
		u.lookups = nil
	}
	if len(opts.Ambiguous) > 0 {
		u.ambiguous = make(map[any]bool, len(opts.Ambiguous))
		for d := range opts.Ambiguous {
			u.ambiguous[d] = true
		}
	}
	u.noReflection = u.ext.class("kotlin/reflect/jvm/internal/ReflectionFactoryImpl") == nil
	checkers := make([]*Checker, len(files))
	for i, f := range files {
		checkers[i] = &Checker{u: u, file: f, done: map[any]bool{},
			lambdaNotes: lambdaNotes{checked: map[*syntax.Lambda]types.Type{}, jumps: map[*syntax.Lambda]inlineJumps{}},
			flowVars: flowVars{varSites: map[*types.VarSym]varSite{}, concurrent: map[varFrame]bool{}, nestedAssigns: map[*types.VarSym][]types.Type{},
				frameAssigns: map[varFrame][]types.Type{}, assignsMemo: map[any][]string{}},
			lookupCaches: lookupCaches{classCache: map[string]classifier{}, starCache: map[string][]classifier{}, funCache: map[funKey][]*types.FunSym{},
				levelCache: map[levelKey][][]*types.FunSym{}}}
	}
	if len(opts.Fragments) > 0 {
		of, common := fragmentIndex(checkers, opts.Fragments)
		for i, c := range checkers {
			c.inCommon = of[i] >= 0 && common[of[i]]
			c.file.Common = c.inCommon
		}
	}
	unaliasAnnotations(files)
	u.expectDefaults = inheritDefaults(files)
	u.expectAnnotParams = expectAnnotationParams(files)
	dropContracts(checkers)
	if u.parcelize {
		u.parcelSealed = parcelizeSealed(checkers)
	}
	if u.serialization {
		u.metaSerial = metaSerializable(checkers)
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
	unhideActuals(checkers)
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
	openAnnotated(u, checkers)
	for _, c := range checkers {
		c.resolveSupertypes()
	}
	openInherited(u, checkers)
	u.receiverSAMs, u.assignment = newAnnotatedClasses(u.samWithReceiver, checkers), newAnnotatedClasses(u.assign, checkers)
	for _, c := range checkers {
		c.resolveClassBounds()
	}
	// Before the parallel phase reads them.
	for _, c := range checkers {
		c.resolveAnnotationTargets()
		c.unresolvedAnnotationTargets()
	}
	for _, c := range checkers {
		for _, cd := range c.classes {
			if c.u.classFile == nil {
				c.u.classFile = map[*types.ClassSym]string{}
			}
			c.u.classFile[cd.Sym] = c.file.Path
		}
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
	noArgConstructors(u, checkers)
	for _, c := range checkers {
		c.contractInferenceErrors()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	forwardInlinable(checkers)
	for _, c := range checkers {
		c.importInheritedStars()
	}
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
	// Which results are boxed is known from the types, and decides the
	// descriptors that bodies' overrides and delegated members bridge.
	for _, c := range checked {
		c.boxedReturns()
	}
	for _, c := range checked {
		c.settleDelegated()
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
	u.missingActuals = matchExpects(checkers, u.fragments)
	return u, checkers, nil
}

// frontInlineSuspends adds to errs, the program's errors, the suspend
// calls of the checked files that only kotlinc's frontend takes for made
// where the code can suspend (see inlineJumps.frontOnly), as features kc
// doesn't support, if the program has no other error: one that has is
// rejected all the same, as kotlinc rejects it.
func frontInlineSuspends(checked []*Checker, errs []*syntax.Error) []*syntax.Error {
	if len(errs) > 0 {
		return errs
	}
	for _, c := range checked {
		for _, p := range c.frontSuspends {
			errs = append(errs, &syntax.Error{File: c.file.Path, Pos: p, Feature: "suspend call in non-inlined lambda",
				Msg: "suspension functions can't be called here: kc doesn't inline the lambda into the inline function, which uses its parameter other than by invoking it"})
		}
	}
	return errs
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

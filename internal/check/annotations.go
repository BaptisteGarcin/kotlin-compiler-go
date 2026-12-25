package check

import (
	"cmp"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The annotations that class files keep, those of annotation classes
// whose retention isn't SOURCE, are resolved and their arguments checked
// against the annotation class's parameters, for codegen to write. An
// annotation whose class isn't found is left out, as kc ignored all
// annotations before it wrote them.

// annotArg is an argument of an annotation: its name, if it is named,
// and its value, or the elements of an array literal [a, b].
type annotArg struct {
	name  string
	elems []syntax.Expr
	array bool
	pos   syntax.Pos
}

// annotations resolves and checks the annotations among as, of a
// declaration in class owner (nil at top level), written on site: where
// they are, and whether they repeat. Those that class files keep, and
// those of the program's SOURCE annotation classes, have their arguments
// checked.
func (c *Checker) annotations(as []syntax.Annotation, owner *types.ClassSym, site annotSite) {
	c.checkAnnotations(as, owner, site, false)
}

// localAnnotations checks the annotations as of a local declaration, a
// statement or an expression, written on site, as annotations does, but
// in the current scope, and without keeping them: kc doesn't write them.
// A statement can be checked more than once, as in a lambda's body, so
// the errors are reported once.
func (c *Checker) localAnnotations(as []syntax.Annotation, site annotSite) {
	if len(as) == 0 {
		return
	}
	n := len(c.errs)
	c.checkAnnotations(as, c.cls, site, true)
	c.dropRepeatedErrors(n)
}

// dropRepeatedErrors drops the errors reported since there were n that
// were reported before, as by an earlier check of the same local code,
// which a lambda's is when it is checked again.
func (c *Checker) dropRepeatedErrors(n int) {
	if len(c.errs) == n {
		return
	}
	news := c.errs[n:]
	c.errs = c.errs[:n]
	for _, e := range news {
		if !slices.ContainsFunc(c.errs, func(o *syntax.Error) bool { return o.Pos == e.Pos && o.Msg == e.Msg && o.File == e.File }) {
			c.errs = append(c.errs, e)
		}
	}
}

// annotatedNode checks the annotations the parser recorded of statement
// or expression n (see syntax.File.Annotated), written on site.
func (c *Checker) annotatedNode(n any, site annotSite) {
	if c.file == nil || c.file.Annotated == nil {
		return
	}
	if as, ok := c.file.Annotated[n]; ok {
		c.localAnnotations(as, site)
	}
}

// annotatedExpr checks the annotations of expression x.
func (c *Checker) annotatedExpr(x syntax.Expr) {
	if c.file == nil || c.file.Annotated == nil {
		return
	}
	site := exprSite
	switch x := x.(type) {
	case *syntax.Lambda:
		if x.Ref == nil { // not ::f
			site = lambdaSite
		}
	case *syntax.ObjectExpr:
		site = objectExprSite
	}
	if c.file.LocalTypeAliases[x] {
		site = typealiasSite
	}
	c.annotatedNode(x, site)
}

// javaAnnotationReplacements are the Java annotations that kotlinc
// deems deprecated on Kotlin declarations (DEPRECATED_JAVA_ANNOTATION),
// by class, and the Kotlin annotations that replace them.
var javaAnnotationReplacements = map[string]string{
	"java/lang/Deprecated":            "kotlin.Deprecated",
	"java/lang/annotation/Target":     "kotlin.annotation.Target",
	"java/lang/annotation/Retention":  "kotlin.annotation.Retention",
	"java/lang/annotation/Documented": "kotlin.annotation.MustBeDocumented",
}

// deprecatedSinceOrForRemoval reports whether a, Java's @Deprecated,
// passes since or forRemoval, the only arguments it takes: by name, as
// Java's annotations take them.
func deprecatedSinceOrForRemoval(a *syntax.Annotation) bool {
	for _, arg := range a.Args {
		if arg.Name == "since" || arg.Name == "forRemoval" {
			return true
		}
	}
	return false
}

// checkAnnotations is annotations, or localAnnotations if local is set.
func (c *Checker) checkAnnotations(as []syntax.Annotation, owner *types.ClassSym, site annotSite, local bool) {
	seen := map[repeatKey]*syntax.Annotation{}
	var applied []appliedAnnotation
	defer func() { c.repeatedWithContainer(applied) }()
	// A class with Java's @Target but not Kotlin's targets everything in
	// Kotlin, of which kotlinc warns (ANNOTATION_TARGETS_ONLY_IN_JAVA).
	var javaTarget *syntax.Annotation
	kotlinTarget := false
	if site.kind == siteClass {
		defer func() {
			if javaTarget != nil && !kotlinTarget {
				c.warnf(javaTarget.P, "ANNOTATION_TARGETS_ONLY_IN_JAVA", "No Kotlin '@Target' annotation specified (implicitly targeting everything), but one exists for Java.")
			}
			if javaTarget != nil && kotlinTarget && owner != nil {
				c.incompatibleTargets(javaTarget, owner.Targets)
			}
		}()
	}
	for i := range as {
		a := &as[i]
		if local && site.kind == siteLocal {
			c.localUseSite(a, site)
		}
		if a.Name == "" {
			continue // @[A B]
		}
		cls := c.annotationClassOf(a, owner, site, local)
		if cls == nil {
			continue
		}
		if rec := c.recorder(); rec != nil {
			rec.Annotation(c.file, a, cls)
		}
		c.dslMarkerTarget(a, cls, site)
		c.lombokAnnotation(a, cls)
		switch cls.Name {
		case "java/lang/annotation/Target":
			if javaTarget == nil && a.Target == "" {
				javaTarget = a
			}
		case "kotlin/annotation/Target":
			kotlinTarget = true
		}
		// Java's @Deprecated with since or forRemoval, which Kotlin's has no
		// counterpart of, isn't, as kotlinc 2.5 has it (KT-33232).
		if k := javaAnnotationReplacements[cls.Name]; k != "" && cls.External && !(cls.Name == "java/lang/Deprecated" && deprecatedSinceOrForRemoval(a)) {
			c.warnf(a.P, "DEPRECATED_JAVA_ANNOTATION", "This annotation is deprecated in Kotlin. Use '@%s' instead.", k)
		}
		if cls.Retention != types.NoRetention {
			applied = append(applied, appliedAnnotation{a, cls})
			c.annotationTarget(a, cls, site)
			c.repeated(a, cls, site, seen)
			c.jvmAnnotation(a, cls, site)
			c.compilerRequiredLiteralArgs(a, cls)
			c.javaPositionalArgs(a, cls, func() bool { return c.annotationAliased(a, cls, owner, site, local) })
		}
		if targs := c.annotationSegmentArgs(a); len(targs) != len(a.TypeArgs) {
			// @p<Int>.A: the arguments are a package's, not A's.
			cp := *a
			cp.TypeArgs = targs
			a = &cp
		}
		if ps := cls.TypeParams; cls.Annotation && len(a.TypeArgs) != len(ps) && c.lookupAlias(a.Name) == nil {
			// Unlike a call, an annotation entry doesn't infer its
			// type arguments; a typealias may give them.
			if len(ps) == 0 {
				c.errorf(a.P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "no type arguments expected for annotation class %s", cls.DisplayName())
			} else {
				c.errorf(a.P, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for annotation class %s%s", countArgs(len(ps)), cls.DisplayName(), types.TypeParamsString(ps))
			}
		} else {
			c.annotationTypeArgs(a, owner, site, local)
		}
		source := cls.Retention == types.RetentionSource
		if source && !local {
			a.Source = cls
		}
		if cls.Retention == types.NoRetention {
			continue
		}
		if !c.u.ext.kotlin && !cls.Annotation {
			// Without the standard library, @Deprecated would be
			// java.lang.Deprecated: only the program's are written.
			continue
		}
		// A library's SOURCE-retention annotation, @Suppress or @Throws,
		// is checked as kotlinc resolves it, @Throws(Nope::class) and
		// @Suppress(x = 1) being errors, but its values aren't kept.
		vrec, _ := c.recorder().(ValueRecorder)
		lib := source && !cls.Annotation
		if lib && cls.Name == "kotlin/EqualityBound" && c.strictEqualsOn() {
			// Its bound, X::class, is kept.
			lib = false
		}
		// The classes @OptIn names are kept for the opt-in pass, which
		// warns of those that aren't markers.
		optIn := lib && cls.Name == "kotlin/OptIn"
		// @kotlin.internal.RequireKotlin's are kept for the version
		// requirement metadata keeps.
		require := source && !local && cls.Name == "kotlin/internal/RequireKotlin"
		// Another module's internal annotation class, as JvmPackageName:
		// K2's candidate is invisible, so it doesn't check the arguments'
		// types, only resolves them.
		invisible := cls.External && cls.Private && cls.Internal && cls.Outer == nil && !a.Implicit
		before := len(c.errs)
		args := make([]annotArg, 0, len(a.Args))
		ok := true
		for j := range a.Args {
			arg := &a.Args[j]
			elems, array, annotated, err, also := syntax.ParseFileAnnotatedArg(c.file, arg)
			// The annotations of expressions in it, @Target(@A
			// AnnotationTarget.FIELD), which kotlinc resolves, also on a
			// qualifier: (@A AnnotationTarget).FIELD.
			for x, as := range annotated {
				if c.argAnnotated == nil {
					c.argAnnotated = map[any]bool{}
				}
				c.argAnnotated[x] = true
				if c.argAnnotations == nil {
					c.argAnnotations = map[any][]syntax.Annotation{}
				}
				c.argAnnotations[x] = as
				if c.argScopes == nil {
					c.argScopes = map[any][]syntax.Annotation{}
				}
				syntax.Inspect(x, func(n any) bool {
					if n != x {
						c.argScopes[n] = append(c.argScopes[n], as...)
					}
					return true
				})
				c.localAnnotations(as, exprSite)
			}
			if err != nil {
				for _, e := range also {
					c.errorf(e.Pos, e.Name, "%s", e.Msg)
				}
				c.errorf(err.Pos, cmp.Or(err.Name, "SYNTAX"), "%s", err.Msg)
				if err.Name == "ANONYMOUS_FUNCTION_WITH_NAME" {
					c.namedAnonArgs(a, elems)
				}
				ok = false
				continue
			}
			if c.u.experimentalWarnings {
				for _, e := range elems {
					c.prefixWarnings(e)
				}
			}
			if c.u.extraWarnings {
				for _, e := range elems {
					syntax.Inspect(e, func(n any) bool {
						if o, ok := n.(*syntax.ObjectExpr); ok {
							c.argObjects = append(c.argObjects, o)
						}
						return true
					})
				}
			}
			p := a.P
			if len(arg.Toks) > 0 {
				p = arg.Toks[0].Pos
			}
			args = append(args, annotArg{name: arg.Name, elems: elems, array: array, pos: p})
		}
		if !ok {
			continue
		}
		c.annotName = a.Name
		if local {
			values, ok := c.annotationValues(cls, a.TypeArgs, args, a.P)
			if vrec != nil {
				vrec.AnnotationValues(c.file, a, values)
			}
			if ok && !source && (site == lambdaSite || site.kind == siteClass) {
				// A @JvmSerializableLambda's class keeps it on invoke,
				// and a local class's file those written before it.
				a.Class, a.Values = cls, values
			}
			if optIn && ok {
				c.u.optInValues.Store(a, values)
			}
			if ok && source && !lib {
				c.u.sourceValues.Store(a, values)
			}
			if !lib {
				c.annotationSpreads(cls, args, a.Args)
			}
			continue
		}
		saved, savedLookup := c.state, c.lookupCls
		c.state = state{scope: &scope{}, staticCls: annotationStatics(owner, site), annotCls: c.annotNested, aliasIn: c.annotAlias, fileAnnot: site.kind == siteFile, tparams: c.annotTParams}
		if site.header && site.kind != siteCtor {
			for _, p := range c.headerParams {
				c.scope.declare(p)
			}
		}
		if this := annotationThis(owner, site); this != nil {
			c.cls, c.this, c.staticCls = this, newThis(this), nil
			c.inAnon(this) // an inner or local class's outer receivers
		}
		c.lookupCls = annotationScope(owner, c.lookupCls, site)
		values, ok := c.annotationValues(cls, a.TypeArgs, args, a.P)
		c.state, c.lookupCls = saved, savedLookup
		if invisible {
			kept := c.errs[:before]
			for _, e := range c.errs[before:] {
				if e.Name != "ARGUMENT_TYPE_MISMATCH" {
					kept = append(kept, e)
				}
			}
			c.errs = kept
		}
		if !lib {
			c.annotationSpreads(cls, args, a.Args)
		}
		if vrec != nil {
			vrec.AnnotationValues(c.file, a, values)
		}
		if optIn && ok {
			c.u.optInValues.Store(a, values)
		}
		if require && ok {
			// Metadata keeps its arguments, as a version requirement.
			a.Values = values
		}
		if lib {
			continue
		}
		if ok && !source {
			// Class files keep it.
			a.Class, a.Values = cls, values
		} else if ok {
			c.u.sourceValues.Store(a, values)
		}
	}
}

// javaCounterparts are the entries of java.lang.annotation.ElementType
// that Java needs to apply an annotation where Kotlin's targets do.
var javaCounterparts = []struct {
	kotlin types.Targets
	java   string
}{
	{types.TargetClass, "TYPE"}, {types.TargetAnnotationClass, "ANNOTATION_TYPE"}, {types.TargetTypeParameter, "TYPE_PARAMETER"},
	{types.TargetField, "FIELD"}, {types.TargetLocalVariable, "LOCAL_VARIABLE"}, {types.TargetValueParameter, "PARAMETER"},
	{types.TargetConstructor, "CONSTRUCTOR"}, {types.TargetFunction | types.TargetGetter | types.TargetSetter, "METHOD"},
	{types.TargetType, "TYPE_USE"},
}

// javaElementTypes are the other entries of ElementType, and the names an
// entry is written with.
var javaElementTypes = map[string]bool{"PACKAGE": true, "MODULE": true, "RECORD_COMPONENT": true,
	"ElementType": true, "java": true, "lang": true, "annotation": true, "value": true}

// incompatibleTargets warns of annotation a, Java's @Target of an
// annotation class with Kotlin's targets kotlin, that lacks the
// counterpart of one of them (INCOMPATIBLE_ANNOTATION_TARGETS). Its
// arguments are read as written: with a name that is no entry, nothing is
// reported.
func (c *Checker) incompatibleTargets(a *syntax.Annotation, kotlin types.Targets) {
	java := map[string]bool{}
	for _, arg := range a.Args {
		for _, t := range arg.Toks {
			if t.Kind != syntax.IDENT {
				continue
			}
			if !javaElementTypes[t.Text] && !slices.ContainsFunc(javaCounterparts, func(p struct {
				kotlin types.Targets
				java   string
			}) bool {
				return p.java == t.Text
			}) {
				return
			}
			java[t.Text] = true
		}
	}
	var missing []string
	for _, p := range javaCounterparts {
		if kotlin&p.kotlin != 0 && !java[p.java] {
			missing = append(missing, "'"+p.java+"'")
		}
	}
	if len(missing) > 0 {
		c.warnf(a.P, "INCOMPATIBLE_ANNOTATION_TARGETS", "annotation targets in Java and Kotlin differ: Java lacks %s for the Kotlin targets", strings.Join(missing, ", "))
	}
}

// annotationParams returns the parameters of annotation class cls: its
// constructor's for a Kotlin class, its methods' for a Java one, whose
// value method takes a positional argument, and, if it is an array, any
// number of them, as a vararg parameter. A Java method's Class<T> is a
// KClass<T> to Kotlin.
func (c *Checker) annotationParams(cls *types.ClassSym) []*types.VarSym {
	if cls.Annotation || cls.AnnotationParams != nil {
		return cls.AnnotationParams
	}
	if len(cls.Ctors) > 0 {
		return cls.Ctors[0].Params
	}
	var ps []*types.VarSym
	for _, fs := range cls.Methods {
		for _, f := range fs {
			if f.Abstract && len(f.Params) == 0 {
				t := c.kclassOfJava(f.Ret)
				ps = append(ps, &types.VarSym{Name: f.Name, Type: t, Kind: types.Param, Vararg: f.Name == "value" && t.IsArray(), Default: cls.AnnotationDefaults[f.Name] != nil})
			}
		}
	}
	// The value method first, then the others in the order the class
	// file declares them, as in FIR: J("x", 1) passes value and then the
	// first other element.
	rank := func(name string) int {
		if name == "value" {
			return -1
		}
		if i := slices.Index(cls.AnnotationOrder, name); i >= 0 {
			return i
		}
		return len(cls.AnnotationOrder)
	}
	slices.SortStableFunc(ps, func(a, b *types.VarSym) int {
		if ra, rb := rank(a.Name), rank(b.Name); ra != rb {
			return ra - rb
		}
		return strings.Compare(a.Name, b.Name)
	})
	return ps
}

// kclassOfJava returns t with java.lang.Class, or an array's elements of
// it, as kotlin.reflect.KClass.
func (c *Checker) kclassOfJava(t types.Type) types.Type {
	kclass := c.u.ext.class("kotlin/reflect/KClass")
	if kclass == nil || !c.u.ext.kotlin || t.K != types.Class {
		return t
	}
	if t.C.Array && t.A != nil && t.A.Len() == 1 {
		e := t.A.Get(0)
		if et := c.kclassOfJava(e.T); et != e.T {
			return types.GenericType(t.C, []types.Arg{{V: e.V, T: et}}).Platform()
		}
		return t
	}
	if t.C.Name != "java/lang/Class" {
		return t
	}
	if t.A == nil { // a raw Class, KClass<*>
		return types.GenericType(kclass, []types.Arg{{V: types.Star}}).Platform()
	}
	return types.GenericType(kclass, t.A.List).Platform()
}

// unmappedAnnotationArg resolves an annotation argument that maps to no
// parameter, as kotlinc still does: @A(first) of an A without parameters,
// where first is unresolved, reports both.
//
// K2's constant checker still runs on it, so an argument that isn't
// constant is reported too: @Anno(Lorem, sit-amet) of a one-parameter
// Anno is TOO_MANY_ARGUMENTS and ANNOTATION_ARGUMENT_MUST_BE_CONST
// (kt25876.kt), @A(1, nc) of a val nc also
// NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION. A class literal of a class
// that doesn't resolve is only that.
func (c *Checker) unmappedAnnotationArg(arg annotArg) {
	nonConst := func(from int) bool {
		return slices.ContainsFunc(c.errs[from:], func(e *syntax.Error) bool {
			return e.Msg == nonConstArgMsg || nonConstArgNames[e.Name]
		})
	}
	start := len(c.errs)
	for _, x := range arg.elems {
		if sp, ok := x.(*syntax.Spread); ok {
			c.expr(sp.X, noWant)
			continue
		}
		before := len(c.errs)
		c.annotArgs++
		c.value(x, noWant)
		c.annotArgs--
		inner, unresolved := c.innerArgErrors(x, before)
		c.constArgErrors(x, before, inner, unresolved)
		if _, isArr := syntax.ArrayElems(x); isArr && nonConst(before) {
			// As kotlinc, the array isn't constant either:
			// intArrayOf(nc, 2).
			c.errorf(syntax.StartPos(x), "NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "only 'const val' can be used in constant expressions")
		}
	}
	if arg.array && nonConst(start) {
		c.errorf(arg.pos, "NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "only 'const val' can be used in constant expressions") // [nc]
	}
}

// annotationValues maps the arguments of an annotation of class cls to its
// parameters, and checks them: positional ones in order, until a vararg
// parameter takes the rest, then named ones.
func (c *Checker) annotationValues(cls *types.ClassSym, targs []*syntax.TypeArg, args []annotArg, p syntax.Pos) ([]syntax.AnnotationValue, bool) {
	params := c.annotationParams(cls)
	// The arguments of a generic annotation class's annotation, @A<T>(x),
	// are checked with its type parameters projected: KClass<*> for a
	// KClass<T>.
	var star types.Subst
	if len(cls.TypeParams) > 0 {
		star = types.Subst{}
		for _, tp := range cls.TypeParams {
			star[tp] = types.Arg{V: types.Star}
		}
	}
	byParam := make([][]annotArg, len(params))
	next := 0
	ok := true
	for _, arg := range args {
		j := -1
		switch {
		case arg.name != "":
			j = slices.IndexFunc(params, func(v *types.VarSym) bool { return v.Name == arg.name })
			if j < 0 {
				c.errorf(arg.pos, "NAMED_PARAMETER_NOT_FOUND", "cannot find a parameter with this name: %s", arg.name)
				c.unmappedAnnotationArg(arg)
				ok = false
				continue
			}
			if len(byParam[j]) > 0 {
				// Given already, positionally as @A("a", names = ["b"])
				// of a vararg names: kotlinc's error, the argument then
				// checked on its own.
				c.errorf(arg.pos, "ARGUMENT_PASSED_TWICE", "an argument is already passed for this parameter: %s", arg.name)
				c.unmappedAnnotationArg(arg)
				ok = false
				continue
			}
			if j == next && !params[j].Vararg {
				// Named in its own place: a positional argument may
				// follow, @A(x = 1, 2).
				next++
			}
		case next < len(params):
			j = next
			if !params[j].Vararg {
				next++
			}
		default:
			c.errorf(arg.pos, "TOO_MANY_ARGUMENTS", "too many arguments for annotation %s", cls.Name)
			c.unmappedAnnotationArg(arg)
			ok = false
			continue
		}
		byParam[j] = append(byParam[j], arg)
	}
	var values []syntax.AnnotationValue
	for j, v := range params {
		if len(byParam[j]) == 0 {
			switch {
			case v.Vararg && !v.Default:
				// No arguments for a vararg parameter: kotlinc writes [],
				// unless it has a default value, which [] would hide.
				values = append(values, syntax.AnnotationValue{Name: v.Name, Type: v.Type, Array: true, Omitted: true})
			case !v.Default && (cls.Annotation || javaAnnotation(cls) || cls.External && cls.FromKotlin && cls.AnnotationParams != nil) &&
				!(c.nestedAnnots == 0 && c.expectAliasDefault(c.annotName, v.Name)):
				// An actual typealias's expect class may give the default.
				c.errorf(p, "NO_VALUE_FOR_PARAMETER", "no value passed for parameter '%s'", v.Name)
				ok = false
			}
			continue
		}
		t := star.Apply(v.Type)
		val := syntax.AnnotationValue{Name: v.Name, Type: t, Array: t.IsArray() || t.K == types.Class && types.IsUnsignedArray(t.C)}
		if t.K == types.Invalid && len(byParam[j]) == 1 {
			// An unresolved parameter type, as Array<KClass<*>> without
			// its import: [a, b] is still an array, as in FIR.
			a := byParam[j][0]
			val.Array = a.array
			if len(a.elems) == 1 {
				_, isArr := syntax.ArrayElems(a.elems[0])
				val.Array = val.Array || isArr
			}
		}
		elem := t
		if val.Array {
			elem = types.VarargElem(t)
		}
		for _, arg := range byParam[j] {
			elems := arg.elems
			for _, e := range elems {
				if !c.legacyNestedLiterals(e, t) {
					ok = false
				}
			}
			if v.Vararg && arg.name == "" && arg.array && val.Array && c.clAnnotationResolution() {
				// [a, b] in a vararg's place is one element, resolved
				// by the element's type as collection literals are:
				// @A([1]) of vararg x: Int doesn't resolve, @A([""])
				// of vararg x: Array<String> is an Array<String>.
				fn := &syntax.Ident{Name: "arrayOf"}
				fn.P = arg.pos
				lit := &syntax.Call{Fun: fn, Args: elems, Literal: true}
				lit.P = arg.pos
				arg.elems, arg.array = []syntax.Expr{lit}, false
				elems = arg.elems
			} else if v.Vararg && arg.name == "" && arg.array && val.Array {
				// [a, b] in a vararg's place is one element, an array:
				// @A([""]) of vararg s: String, unlike @A(*[""]).
				c.errorf(arg.pos, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is %s but %s was expected", types.ArrayOf(elem), elem)
				ok = false
				continue
			}
			if sp, spread := firstSpread(elems); spread && !v.Vararg {
				c.errorf(sp.P, "NON_VARARG_SPREAD", "the spread operator (*foo) can only be applied in a vararg position")
				if lit, isLit := sp.X.(*syntax.Call); isLit && lit.Literal && !val.Array && t.K != types.Invalid && c.clAnnotationResolution() {
					c.unresolvedAnnotationLiteral(syntax.StartPos(lit), t) // *[] for an Int
				}
				ok = false
				continue
			}
			if arg.array && !val.Array && t.K != types.Invalid {
				// [a, b] for a parameter that isn't an array: x = [] of
				// x: Int.
				c.literalForNonArray(arg.pos, t, elems, true)
				ok = false
				continue
			}
			var namedSingle syntax.Expr // v = x, for a vararg v
			var array syntax.Pos        // that of arrayOf(a, b) or [a, b], whose elements these are
			if arg.array && (!v.Vararg || arg.name != "") && val.Array {
				// [a, b] for an array parameter, or a vararg one by name:
				// v = [a, b].
				array = arg.pos
			}
			if val.Array && !arg.array && (!v.Vararg || arg.name != "") && len(elems) == 1 {
				// arrayOf(a, b) or [a, b] for an array parameter, or a
				// vararg one by name: ReplaceWith(imports = ["a.b"])
				if inner, ok := syntax.ArrayElems(elems[0]); ok {
					array = syntax.StartPos(elems[0])
					c.arrayOfIntersection(elems[0], elem)
					if got := arrayFactoryType(elems[0]); got.K != types.Invalid && got.C != t.C && t.K != types.Invalid {
						// intArrayOf() for a vararg of Strings
						c.errorf(elems[0].Pos(), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is %s but %s was expected", got, t)
						ok = false
						continue
					}
					elems = inner
				} else if _, spread := elems[0].(*syntax.Spread); !spread {
					if v.Vararg {
						// Unless it is an array, which isn't constant
						// (namedSingle), K2 reports both.
						namedSingle = elems[0]
					} else {
						c.errorf(elems[0].Pos(), "ANNOTATION_ARGUMENT_MUST_BE_CONST", "argument type mismatch: a single value is passed, but %s was expected", t)
					}
					ok = false
				}
			}
			if array.Line > 0 && !c.clAnnotationResolution() && !elem.IsArray() && elem.K != types.Invalid && slices.ContainsFunc(elems, isArrayLiteral) {
				// [[a]] for an Array<A>, which kotlinc reports as the
				// outer array's type.
				c.literalForNonArray(array, t, elems, false)
				ok = false
				continue
			}
			// The array each element spread from arrayOf(a, b) or [a, b]
			// is in, *arrayOf(a, b), which isn't constant either if an
			// element isn't, as in kotlinc.
			var spreadFrom map[syntax.Expr]syntax.Expr
			if val.Array {
				for _, e := range elems {
					if sp, ok := e.(*syntax.Spread); ok {
						c.arrayOfIntersection(sp.X, elem)
						inner, _ := syntax.ArrayElems(sp.X)
						for _, x := range inner {
							if spreadFrom == nil {
								spreadFrom = map[syntax.Expr]syntax.Expr{}
							}
							spreadFrom[x] = sp.X
						}
					}
				}
				elems = syntax.FlattenSpreads(elems) // *arrayOf(a, b)
			}
			var nonConstSpreads []syntax.Expr
			var arrayFuncs []types.Type // see legacyFunctionElem
			nonConst := false
			for _, x := range elems {
				n := len(c.errs)
				var e syntax.AnnotationElem
				var eok bool
				if sp, spread := x.(*syntax.Spread); spread {
					// *a, of an array a that isn't arrayOf(…): an array,
					// not an element, which isn't constant.
					e, eok = c.annotationElem(sp.X, t)
				} else {
					e, eok = c.annotationElem(x, elem)
				}
				if x == namedSingle {
					mismatch, others := false, false
					for _, err := range c.errs[n:] {
						switch {
						case err.Name == "ARGUMENT_TYPE_MISMATCH" && err.Pos == x.Pos():
							mismatch = true
						case err.Msg != nonConstArgMsg && !nonConstArgNames[err.Name]:
							others = true
						}
					}
					if xt := x.Type(); xt.K == types.Class && xt.C.Array && c.subtype(xt, t) && mismatch && !others {
						// v = a, of an array a: it isn't constant.
						c.errs = c.errs[:n]
						name, msg := c.rules().nonConstArgError(x)
						c.errorf(x.Pos(), name, "%s", msg)
					} else {
						// The value's own mismatch with the element's
						// type is this one, as K2 has it.
						c.errs = append(c.errs[:n], slices.DeleteFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "ARGUMENT_TYPE_MISMATCH" && e.Pos == x.Pos() })...)
						c.errorf(x.Pos(), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: a single value is passed, but %s was expected", t)
						name := "ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_ANNOTATION_ERROR"
						if c.nestedAnnots > 0 {
							// A nested annotation is a call to K2.
							name = "ASSIGNING_SINGLE_ELEMENT_TO_VARARG_IN_NAMED_FORM_FUNCTION_ERROR"
						}
						c.errorf(x.Pos(), name, "assigning single elements to varargs in named form is prohibited")
					}
					eok = false
				}
				if _, spread := spreadFrom[x]; !c.clAnnotationResolution() && val.Array && c.legacyFunctionElem(x, elem, n, spread, array, &arrayFuncs) {
					eok = false
				}
				ok = ok && eok
				val.Elems = append(val.Elems, e)
				bad := false
				for _, err := range c.errs[n:] {
					if err.Msg == nonConstArgMsg || nonConstArgNames[err.Name] {
						// Of KClasses, only a class literal's, T::class,
						// not ""::class or a val's, which kotlinc
						// reports as not being class literals.
						lit, isLit := c.nonConst(x).(*syntax.ClassLit)
						kclass := elem.K == types.Class && elem.C.Name == "kotlin/reflect/KClass"
						bad = bad || isLit && !lit.Bound || !isLit && !kclass
					}
				}
				if from, ok := spreadFrom[x]; !bad {
				} else if ok {
					if !slices.Contains(nonConstSpreads, from) {
						nonConstSpreads = append(nonConstSpreads, from)
					}
				} else {
					nonConst = true
				}
			}
			if len(arrayFuncs) > 0 {
				// As kotlinc's arrayOf, of the functions' type.
				et := arrayFuncs[0]
				for _, f := range arrayFuncs[1:] {
					et = c.lub(et, f)
				}
				c.errorf(array, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is %s but %s was expected", types.ArrayOf(et), t)
			}
			if c.nestedAnnots > 0 {
				// As kotlinc, only the array of the annotation's own
				// argument isn't constant, not those of the annotations
				// in it: @Baz(Bar([Anno(nc)])).
				nonConst, nonConstSpreads = false, nil
			}
			if nonConst && array.Line > 0 {
				// As kotlinc, the array isn't constant either.
				c.errorf(array, "NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "only 'const val' can be used in constant expressions")
			}
			for _, from := range nonConstSpreads {
				c.errorf(syntax.StartPos(from), "NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "only 'const val' can be used in constant expressions")
			}
			if ok && arg.array && targs != nil && !v.Vararg && val.Array && !c.clAnnotationResolution() {
				ok = c.literalAnnotations(cls, targs, v.Type, elems, arg.pos)
			}
		}
		values = append(values, val)
	}
	c.ambiguousRequiredArgs(cls, params, byParam)
	return values, ok
}

// namesAlias reports whether class literal x names a typealias by a
// simple name: A::class.
func (c *Checker) namesAlias(x *syntax.ClassLit) bool {
	name := ""
	switch {
	case x.Ref != nil && x.Ref.Outer == nil && !strings.Contains(x.Ref.Name, "."):
		name = x.Ref.Name
	case x.Ref == nil:
		if id, ok := x.X.(*syntax.Ident); ok {
			name = id.Name
		}
	}
	return name != "" && c.lookupAlias(name) != nil
}

// isArrayLiteral reports whether x is a literal [a, b].
func isArrayLiteral(x syntax.Expr) bool {
	call, ok := x.(*syntax.Call)
	return ok && call.Literal
}

// unresolvedAnnotationLiteral reports literal [a, b] at p, an annotation's
// argument of type t, which isn't an array, as kotlinc does with
// collection literals: no operator of of t takes it, and it isn't
// constant.
func (c *Checker) unresolvedAnnotationLiteral(p syntax.Pos, t types.Type) {
	c.errorf(p, "ANNOTATION_ARGUMENT_MUST_BE_CONST", nonConstArgMsg)
	c.errorf(p, "UNRESOLVED_COLLECTION_LITERAL", "collection literal cannot be resolved: no operator 'of' in '%s', and 'List' is not its subtype", t)
}

// clOfUnresolved checks literal e, an element of an annotation's literal
// that doesn't resolve, as kotlinc does: a collection literal of no
// expected type, outside the annotation, listOf of its elements, [] of
// none an uninferred one (inVarargsInAnnotations.kt), not reported as
// unsupported without CollectionLiterals.
func (c *Checker) clOfUnresolved(e syntax.Expr) {
	saved, savedDefault := c.annotArgs, c.annotDefault
	c.annotArgs, c.annotDefault = 0, false
	defer func() { c.annotArgs, c.annotDefault = saved, savedDefault }()
	n := len(c.errs)
	c.value(e, noWant)
	errs := slices.DeleteFunc(c.errs[n:], func(e *syntax.Error) bool { return e.Name == "UNSUPPORTED_FEATURE" && e.Msg == unsupportedCLMsg })
	c.errs = c.errs[:n+len(errs)]
}

// literalForNonArray reports the literal at p of elements elems, the
// argument of an annotation's parameter of type t: one that isn't an
// array if top is set, else an array of elements that aren't, with
// literals among elems. With collection literals, the literal doesn't
// resolve; without, kotlinc's arrayOf makes an array of the elements'
// type, Array<Int> for [1], which isn't a t.
func (c *Checker) literalForNonArray(p syntax.Pos, t types.Type, elems []syntax.Expr, top bool) {
	if c.clAnnotationResolution() {
		c.unresolvedAnnotationLiteral(p, t)
		for _, e := range elems {
			if !isArrayLiteral(e) {
				c.annotArgs++
				c.value(e, noWant)
				c.annotArgs--
			} else {
				c.clOfUnresolved(e)
			}
		}
		return
	}
	// Its elements are constants all the same, or the array isn't
	// either: [{ "a" }] for an Int.
	nonConst := false
	vals := map[syntax.Expr]types.Type{}
	for _, e := range elems {
		if isArrayLiteral(e) {
			continue
		}
		c.annotArgs++
		vals[e] = c.value(e, noWant)
		c.annotArgs--
		if bad := c.nonConst(e); bad != nil {
			name, msg := c.rules().nonConstArgError(bad)
			c.errorf(syntax.StartPos(bad), name, "%s", msg)
			nonConst = true
		}
	}
	var elemType func(es []syntax.Expr, nested bool) string
	elemType = func(es []syntax.Expr, nested bool) string {
		if len(es) == 0 {
			if nested {
				return "Any?"
			}
			return "uninferred T (of fun <T> arrayOf)"
		}
		var lub types.Type
		var lits []string
		for _, e := range es {
			if inner, ok := syntax.ArrayElems(e); ok && isArrayLiteral(e) {
				lits = append(lits, "Array<"+elemType(inner, true)+">")
				continue
			}
			et, ok := vals[e]
			if !ok {
				c.annotArgs++
				et = c.value(e, noWant)
				c.annotArgs--
			}
			if lub.K == types.Invalid {
				lub = et
			} else {
				lub = c.lub(lub, et)
			}
		}
		switch {
		case len(lits) > 0 && lub.K == types.Invalid && !slices.ContainsFunc(lits, func(s string) bool { return s != lits[0] }):
			return lits[0]
		case len(lits) > 0:
			return "Any"
		case lub.K == types.Invalid:
			return "Any?"
		}
		return lub.String()
	}
	c.errorf(p, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is Array<%s> but %s was expected", elemType(elems, !top), t)
	if nonConst && c.nestedAnnots == 0 {
		c.errorf(p, "NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "only 'const val' can be used in constant expressions")
	}
}

// firstSpread returns elems' element that spreads an array, *[a, b], if
// it is its only one.
func firstSpread(elems []syntax.Expr) (*syntax.Spread, bool) {
	if len(elems) != 1 {
		return nil, false
	}
	sp, ok := elems[0].(*syntax.Spread)
	return sp, ok
}

// arrayFactoryType returns the class of the array that x, a call of
// arrayOf, emptyArray or a primitive or unsigned array's factory such as
// intArrayOf, creates, as a type to report, or Invalid for a collection
// literal, whose class is the expected one's.
func arrayFactoryType(x syntax.Expr) types.Type {
	call, ok := x.(*syntax.Call)
	if !ok || call.Literal {
		return types.InvalidType
	}
	var name string
	switch f := call.Fun.(type) {
	case *syntax.Ident:
		name = f.Name
	case *syntax.Member:
		name = f.Name
	}
	switch name {
	case "arrayOf", "emptyArray":
		return types.ClassType(types.ArrayClass)
	}
	// intArrayOf makes an IntArray. An unsigned array's, uintArrayOf,
	// isn't one of these classes.
	if name != "" {
		if cls := types.ArrayByName(strings.ToUpper(name[:1]) + strings.TrimSuffix(name[1:], "Of")); cls != nil {
			return types.ClassType(cls)
		}
	}
	return types.InvalidType
}

// literalAnnotations checks the elements of a collection literal, the
// argument [B(x), ...] of a generic annotation class cls's parameter of
// type want, Array<B<T>>, written with type arguments targs: as in
// kotlinc (KT-82964), each nested annotation's type arguments are
// inferred from its own arguments, without the expected type, B<T> with
// cls's T substituted (unless literals in annotations are resolved as
// collection literals, by their expected type). Only class literals, KClass<T>, are inferred
// from; B() with nothing to infer its T from doesn't fit.
func (c *Checker) literalAnnotations(cls *types.ClassSym, targs []*syntax.TypeArg, want types.Type, elems []syntax.Expr, pos syntax.Pos) bool {
	if !slices.ContainsFunc(cls.TypeParams, func(tp *types.TypeParamSym) bool { return mentionsParam(want, tp) }) {
		return true // the literal has its expected type
	}
	if len(targs) != len(cls.TypeParams) {
		return true
	}
	sub := types.Subst{}
	for i, tp := range cls.TypeParams {
		ta := targs[i]
		if ta.Type == nil || ta.Variance != types.Inv {
			return true
		}
		t := c.resolveTypeRef(ta.Type)
		if t.K == types.Invalid {
			return true
		}
		sub[tp] = types.Arg{V: types.Inv, T: t}
	}
	want = sub.Apply(want)
	wantElem := types.VarargElem(want)
	if wantElem.K != types.Class || len(wantElem.C.TypeParams) == 0 || wantElem.C.Retention == types.NoRetention {
		return true
	}
	var actual []types.Type
	fits := true
	for _, x := range elems {
		call, ok := x.(*syntax.Call)
		if !ok || call.Literal {
			return true
		}
		t, ok := c.literalAnnotationType(wantElem.C, call)
		if !ok {
			return true
		}
		actual = append(actual, t)
		fits = fits && c.subtype(t, wantElem)
	}
	if fits || len(actual) == 0 {
		return true
	}
	elem := actual[0]
	for _, t := range actual[1:] {
		elem = c.lub(elem, t)
	}
	got := types.GenericType(want.C, []types.Arg{{V: types.Inv, T: elem}})
	c.errorf(pos, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is %s but %s was expected", got, want)
	return false
}

// literalAnnotationType returns the type of the nested annotation call
// of class b, with its type arguments explicit or inferred from the
// class literals passed for its KClass<T> parameters; false if they are
// inferred from anything else. A type parameter with nothing to infer it
// from stays itself.
func (c *Checker) literalAnnotationType(b *types.ClassSym, call *syntax.Call) (types.Type, bool) {
	if call.TypeArgs != nil {
		ts := c.typeArgs(call)
		if len(ts) != len(b.TypeParams) {
			return types.Type{}, false
		}
		args := make([]types.Arg, len(ts))
		for i, t := range ts {
			if t.K == types.Invalid {
				return types.Type{}, false
			}
			args[i] = types.Arg{V: types.Inv, T: t}
		}
		return types.GenericType(b, args), true
	}
	params := c.annotationParams(b)
	lower := make(map[*types.TypeParamSym][]types.Type)
	next := 0
	for i, a := range call.Args {
		j := next
		if i < len(call.Names) && call.Names[i] != "" {
			j = slices.IndexFunc(params, func(v *types.VarSym) bool { return v.Name == call.Names[i] })
		} else if j < len(params) && !params[j].Vararg {
			next++
		}
		if j < 0 || j >= len(params) {
			return types.Type{}, false
		}
		v := params[j]
		t := v.Type
		if v.Vararg {
			t = types.VarargElem(t)
		}
		if !slices.ContainsFunc(b.TypeParams, func(tp *types.TypeParamSym) bool { return mentionsParam(t, tp) }) {
			continue
		}
		lit, ok := a.(*syntax.ClassLit)
		if !ok || lit.Bound || lit.Class.K == types.Invalid || t.K != types.Class || len(t.A.List) != 1 || t.A.List[0].V == types.In {
			return types.Type{}, false
		}
		tp := t.A.List[0].T
		if tp.K != types.TypeParam || !slices.Contains(b.TypeParams, tp.Param()) {
			return types.Type{}, false
		}
		lower[tp.Param()] = append(lower[tp.Param()], lit.Class)
	}
	args := make([]types.Arg, len(b.TypeParams))
	for i, tp := range b.TypeParams {
		ts := lower[tp]
		if len(ts) == 0 {
			args[i] = types.Arg{V: types.Inv, T: types.ParamType(tp)}
			continue
		}
		t := ts[0]
		for _, u := range ts[1:] {
			t = c.lub(t, u)
		}
		args[i] = types.Arg{V: types.Inv, T: t}
	}
	return types.GenericType(b, args), true
}

// arrayOfIntersection reports, with collection literals in annotations,
// the intersection K2 infers for the reified T of arrayOf(a, b), x, whose
// elements an array of elem doesn't take, from them alone: @B(*arrayOf(1,
// "b")) for a vararg of Strings is of a Comparable<*> & Serializable
// (annotationWithVarargParameter/*AnnotationWithVarargArgument.kt). The
// elements' mismatches are reported as they are checked.
func (c *Checker) arrayOfIntersection(x syntax.Expr, elem types.Type) {
	call, ok := x.(*syntax.Call)
	if !ok || call.Literal || elem.K == types.Invalid || !c.clAnnotationResolution() {
		return
	}
	var keep []*syntax.Error
	c.quietly(func() {
		fits := true
		c.annotArgs++
		defer func() { c.annotArgs-- }()
		for _, a := range call.Args {
			if t := c.value(a, noWant); t.K != types.Invalid && !c.subtype(t, elem) {
				fits = false
			}
		}
		if fits {
			return
		}
		n := len(c.errs)
		c.value(call, noWant)
		for _, e := range c.errs[n:] {
			if e.Name == "TYPE_INTERSECTION_AS_REIFIED_ERROR" {
				keep = append(keep, e)
			}
		}
	})
	c.errs = append(c.errs, keep...)
}

// annotationElem checks a value of an annotation's argument, of type t:
// a nested annotation if t is an annotation class, else a constant, an
// enum entry or a class literal.
func (c *Checker) annotationElem(x syntax.Expr, t types.Type) (syntax.AnnotationElem, bool) {
	if isArrayLiteral(x) && !t.IsArray() && t.K != types.Invalid && c.clAnnotationResolution() {
		// [a] for an element that isn't an array: Bar([[]]) of Bar(arr:
		// Array<Anno>).
		c.unresolvedAnnotationLiteral(x.Pos(), t)
		for _, a := range x.(*syntax.Call).Args {
			if isArrayLiteral(a) {
				c.clOfUnresolved(a)
			}
		}
		return syntax.AnnotationElem{}, false
	}
	if lit, ok := x.(*syntax.Call); ok && lit.Literal && t.IsArray() && c.clAnnotationResolution() && !slices.ContainsFunc(lit.Args, isSpread) {
		// [a, b] for an element that is an array, of an Array<String>
		// vararg or of an Array<Array<String>>: its elements are
		// checked by the array's element type, as kotlinc resolves the
		// literal by it, and it isn't constant if one isn't: [[]] for
		// an Array<String>, whose [] doesn't resolve.
		if !c.clArrayElemsOK(lit, types.VarargElem(t)) {
			return syntax.AnnotationElem{}, false
		}
	}
	if t.K == types.Class && !t.C.Array {
		t.C.Ensure()
		if t.C.Retention != types.NoRetention {
			call, ok := x.(*syntax.Call)
			if !ok || c.localFunShadows(call) {
				c.errorf(x.Pos(), "ANNOTATION_ARGUMENT_MUST_BE_CONST", nonConstArgMsg)
				return syntax.AnnotationElem{}, false
			}
			args := make([]annotArg, len(call.Args))
			for i, a := range call.Args {
				args[i] = annotArg{elems: []syntax.Expr{a}, pos: a.Pos()}
				if i < len(call.Names) {
					args[i].name = call.Names[i]
				}
			}
			c.nestedAnnots++
			values, ok := c.annotationValues(t.C, nil, args, call.Pos())
			c.nestedAnnots--
			if ok && len(call.TypeArgs) > 0 && t.A != nil && len(call.TypeArgs) == len(t.C.TypeParams) && len(t.A.List) == len(call.TypeArgs) {
				// Its explicit type arguments, which an annotation call
				// doesn't infer: Test2<String, C<String>>(…) for a
				// Test2<Int, C<Int>>.
				targs := make([]types.Arg, len(call.TypeArgs))
				for i, ta := range call.TypeArgs {
					if ta.Type == nil || ta.Underscore {
						targs = nil
						break
					}
					targs[i] = types.Arg{V: ta.Variance, T: c.resolveType(ta.Type)}
				}
				if targs != nil {
					n := len(c.errs)
					c.assignable(types.GenericType(t.C, targs), t, call.Pos(), "ARGUMENT_TYPE_MISMATCH")
					ok = len(c.errs) == n
				}
			}
			nested := &syntax.Annotation{P: call.Pos(), Class: t.C, Values: values, TypeArgs: call.TypeArgs}
			if rec := c.recorder(); rec != nil {
				rec.Annotation(c.file, nested, t.C)
			}
			return syntax.AnnotationElem{Nested: nested}, ok
		}
	}
	before := len(c.errs)
	c.annotArgs++
	vt := c.value(x, t)
	c.annotArgs--
	inner, unresolved := c.innerArgErrors(x, before)
	c.assignable(vt, t, x.Pos(), "ARGUMENT_TYPE_MISMATCH")
	if !c.constArgErrors(x, before, inner, unresolved) {
		if lit, ok := x.(*syntax.ClassLit); ok && vt.K == types.Invalid && !c.namesAlias(lit) {
			// A::class of a class that doesn't resolve: kotlinc has no
			// class to write. Not of a typealias of one, whose error is
			// the alias's, as kotlinc's command line.
			p := lit.P
			if lit.Ref != nil {
				p = lit.Ref.P
			} else if lit.X != nil {
				p = syntax.StartPos(lit.X)
			}
			// But not where its name is itself an error, of the classes
			// star imports give (see starClassLit).
			if !slices.ContainsFunc(c.errs[before:], func(e *syntax.Error) bool {
				return e.Pos == p && (e.Name == "NONE_APPLICABLE" || e.Name == "OVERLOAD_RESOLUTION_AMBIGUITY")
			}) {
				c.errorf(p, "ANNOTATION_ARGUMENT_MUST_BE_CONST", nonConstArgMsg)
			}
		}
	}
	return syntax.AnnotationElem{X: x}, len(c.errs) == before
}

// innerArgErrors reports whether annotation argument x, checked with the
// errors from before on, has errors inside it, and whether one is
// UNRESOLVED_REFERENCE.
func (c *Checker) innerArgErrors(x syntax.Expr, before int) (inner, unresolved bool) {
	// An error inside x, after its start, hides its constness, but not
	// one of a class literal's class, nor a read of a property that
	// resolves but can't be read there: "$prop" of the class whose member
	// the annotation is on, or of the outer class of a nested class's,
	// which kotlinc reports isn't const too.
	if _, lit := x.(*syntax.ClassLit); !lit && !isFunLiteral(x) {
		// A lambda's errors don't: it is never constant. Nor does a
		// reference that no function takes (see lambda).
		for _, e := range c.errs[before:] {
			if e.Pos != syntax.StartPos(x) && e.Name != "INSTANCE_ACCESS_BEFORE_SUPER_CALL" && e.Name != "INACCESSIBLE_OUTER_CLASS_RECEIVER" && !(e.Name == "INAPPLICABLE_CANDIDATE" && isRefAt(x, e.Pos)) {
				inner = true
				unresolved = unresolved || e.Name == "UNRESOLVED_REFERENCE"
			}
		}
	}
	return inner, unresolved
}

// constArgErrors reports annotation argument x, checked with the errors
// from before on, which innerArgErrors found inner and unresolved, where
// it isn't constant, and its arguments' warnings. It reports whether x
// had inner errors or a part that isn't constant, else annotationElem
// goes on to its class literal.
func (c *Checker) constArgErrors(x syntax.Expr, before int, inner, unresolved bool) bool {
	// A function's name read as a value, FUNCTION_CALL_EXPECTED, resolves
	// to K2's error reference, which isn't constant either, reported at
	// the start of the access: "Deprecated in Java".abc of a fun
	// String.abc() (intrinsicConstOnIncorrectProperty.kt), or foo of
	// "x" + foo.
	for _, e := range c.errs[before:] {
		if e.Name != "FUNCTION_CALL_EXPECTED" {
			continue
		}
		syntax.Inspect(x, func(n any) bool {
			switch n := n.(type) {
			case *syntax.Lambda:
				return false // never constant, as a whole
			case *syntax.Member:
				if n.P == e.Pos {
					c.errorf(syntax.StartPos(n), "ANNOTATION_ARGUMENT_MUST_BE_CONST", nonConstArgMsg)
					return false
				}
			case *syntax.Ident:
				if n.P == e.Pos {
					c.errorf(n.P, "ANNOTATION_ARGUMENT_MUST_BE_CONST", nonConstArgMsg)
				}
			}
			return true
		})
	}
	// The post-pass over the code doesn't enter annotations: their
	// arguments' warnings, which don't depend on smart casts, are
	// reported here, with an error too, as kotlinc does. trimMargin's
	// isn't: kotlinc evaluates the argument (blankTrimMargin).
	syntax.Inspect(x, func(n any) bool {
		c.divisionWarning(n)
		constDivisionWarning(c, n)
		if call, ok := n.(*syntax.Call); ok {
			c.conversionWarning(call) // @A(1.0.toDouble())
		}
		return true
	})
	// Whatever else is wrong with it, as kotlinc: a val of another
	// type, or one read before the instance exists, or a call or class
	// literal that doesn't resolve. nonConst takes a name that doesn't
	// resolve for a constant, whose error is enough.
	if unresolved && callLikeArg(x) && !holdsLambda(x) {
		// A call, an operator or a template with a name in it that
		// doesn't resolve isn't constant either, which kotlinc reports
		// at the argument's start: "a" open "b", -foo, 1.plus(foo).
		c.errorf(syntax.StartPos(x), "ANNOTATION_ARGUMENT_MUST_BE_CONST", nonConstArgMsg)
	}
	if j, ok := x.(*syntax.Jump); ok && (j.Kind == syntax.RETURN || j.Kind == syntax.THROW) {
		// Of type Nothing, which K2's constant checker takes for no
		// constant: @file:Some(return x) (annotationWithReturn.kt).
		c.errorf(syntax.StartPos(x), "ANNOTATION_ARGUMENT_MUST_BE_CONST", nonConstArgMsg)
		return true
	}
	if inner {
		return true
	}
	if bad := c.nonConst(x); bad != nil {
		if c.rules().blankTrimMargin(bad) {
			c.warnf(syntax.StartPos(bad), "TRIM_MARGIN_BLANK_PREFIX", "'trimMargin' call with a blank margin prefix throws an exception")
		}
		name, msg := c.rules().nonConstArgError(bad)
		c.errorf(syntax.StartPos(bad), name, "%s", msg) // at its first line, as kotlinc
		return true
	}
	return false
}

// namedAnonArgs checks the anonymous functions with names among elems,
// an argument of annotation a that kotlinc leaves out of the annotation
// (ANONYMOUS_FUNCTION_WITH_NAME), but whose bodies it still checks, as
// @Deprecated(fun box() = foo), whose foo is FUNCTION_CALL_EXPECTED.
func (c *Checker) namedAnonArgs(a *syntax.Annotation, elems []syntax.Expr) {
	var ls []syntax.Expr
	for _, e := range elems {
		if l, ok := e.(*syntax.Lambda); ok && l.AnonNamed {
			c.annotArgs++
			c.value(l, noWant)
			c.annotArgs--
			ls = append(ls, l)
		}
	}
	if len(ls) > 0 {
		if prev, ok := c.u.namedAnonArgs.Load(a); ok {
			ls = append(prev.([]syntax.Expr), ls...)
		}
		c.u.namedAnonArgs.Store(a, ls)
	}
}

// isFunLiteral reports whether x is a lambda or an anonymous function,
// not a callable reference.
func isFunLiteral(x syntax.Expr) bool {
	l, ok := x.(*syntax.Lambda)
	return ok && l.Ref == nil
}

// isRefAt reports whether x is a callable reference whose name is at p.
func isRefAt(x syntax.Expr, p syntax.Pos) bool {
	l, ok := x.(*syntax.Lambda)
	return ok && l.Ref != nil && l.Ref.NameP == p
}

// clArrayElemsOK checks the elements of lit, an annotation's array
// literal of element type et, each as an annotation's element, and
// reports lit as not constant where one isn't. It reports whether there
// were no errors, for annotationElem to check lit as a whole then.
func (c *Checker) clArrayElemsOK(lit *syntax.Call, et types.Type) bool {
	before := len(c.errs)
	nonConst := false
	for _, e := range lit.Args {
		n := len(c.errs)
		c.annotationElem(e, et)
		for _, err := range c.errs[n:] {
			if err.Msg == nonConstArgMsg || nonConstArgNames[err.Name] {
				nonConst = true
			}
		}
	}
	if nonConst {
		c.errorf(lit.Pos(), "NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "only 'const val' can be used in constant expressions")
	}
	return len(c.errs) == before
}

// nonConstArgMsg is the error of an annotation's argument that isn't a
// constant.
const nonConstArgMsg = "annotation argument must be a compile-time constant"

// nonConstArgError returns the error, name and message, of bad, the part
// of an annotation's argument that nonConst found isn't constant, as
// kotlinc names it by what bad is: a class literal of a type parameter or
// of an expression, another KClass or enum value, or a val that isn't
// const.
func (k constRules) nonConstArgError(bad syntax.Expr) (string, string) {
	if lit, ok := bad.(*syntax.ClassLit); ok {
		if !lit.Bound || lit.X != nil && lit.X.Type().IsParam() {
			return "ANNOTATION_ARGUMENT_KCLASS_LITERAL_OF_TYPE_PARAMETER_ERROR", "type parameter in class literal is deprecated in an annotation argument"
		}
		return "ANNOTATION_ARGUMENT_MUST_BE_KCLASS_LITERAL", "an annotation argument must be a class literal (T::class)"
	}
	if k.nonConstRef(bad) {
		return "NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "only 'const val' can be used in constant expressions"
	}
	if controlFlow(bad) {
		return "ANNOTATION_ARGUMENT_WITH_CONTROL_FLOW_NOT_SUPPORTED", "control flow in annotation argument is not supported"
	}
	switch t := bad.Type(); {
	case t.K != types.Class || t.N:
	case t.C.Name == "kotlin/reflect/KClass":
		return "ANNOTATION_ARGUMENT_MUST_BE_KCLASS_LITERAL", "an annotation argument must be a class literal (T::class)"
	case t.C.Entries != nil:
		return "ANNOTATION_ARGUMENT_MUST_BE_ENUM_CONST", "an enum annotation argument must be an enum constant"
	}
	return "ANNOTATION_ARGUMENT_MUST_BE_CONST", nonConstArgMsg
}

// nonConstArgNames are the names of nonConstArgError's errors.
var nonConstArgNames = map[string]bool{
	"ANNOTATION_ARGUMENT_KCLASS_LITERAL_OF_TYPE_PARAMETER_ERROR": true,
	"ANNOTATION_ARGUMENT_MUST_BE_KCLASS_LITERAL":                 true,
	"NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION":                  true,
	"ANNOTATION_ARGUMENT_MUST_BE_ENUM_CONST":                     true,
	"ANNOTATION_ARGUMENT_WITH_CONTROL_FLOW_NOT_SUPPORTED":        true,
}

// declAnnotations checks the annotations of declaration d, in class owner
// (nil at top level), and of its parameters, accessors and members.
func (c *Checker) declAnnotations(d syntax.Decl, owner *types.ClassSym) {
	params := func(ps []*syntax.Param) {
		for _, p := range ps {
			c.noAllTarget(p.Annotations, "value parameters, only properties are allowed")
			c.noReceiver(p.Annotations)
			c.noParamTarget(p.Annotations)
			c.noFileTarget(p.Annotations)
			c.annotations(p.Annotations, owner, paramSite)
		}
	}
	fun := func(f *syntax.FunDecl, site annotSite) {
		if f == nil {
			return
		}
		c.annotations(f.Annotations, owner, site)
		c.annotations(f.RecvAnnotations, owner, recvSite)
		c.signatureTypeAnnotations(owner, f.Recv, f.Ret)
		c.paramTypeAnnotations(owner, f.Params)
		if f.Property == "" {
			params(f.Contexts) // an accessor's are its property's
		}
		params(f.Params)
	}
	c.jvmMemberAnnotations(d, owner)
	savedTParams := c.annotTParams
	defer func() { c.annotTParams = savedTParams }()
	c.annotTParams = declTParams(d, owner)
	switch d := d.(type) {
	case *syntax.FunDecl:
		c.noAllTarget(d.Annotations, "elements other than properties")
		c.noReceiver(d.Annotations)
		c.noParamTarget(d.Annotations)
		c.noFileTarget(d.Annotations)
		c.publishedApi(&d.Modifiers)
		fun(d, funSite(owner))
		c.anyOverrideAnnotations(d, owner)
		c.equalityBounds(d, owner)
		c.typeParamAnnotations(d.TypeParams, owner)
	case *syntax.PropDecl:
		c.noReceiver(d.Annotations)
		c.noParamTarget(d.Annotations)
		c.noFileTarget(d.Annotations)
		c.onAccessor(d.Annotations)
		c.publishedApi(&d.Modifiers)
		site := propSite(owner)
		hasField := d.Sym != nil && (d.Sym.HasField() || d.Lateinit || d.Const || d.BackingField != nil || d.Expect)
		if d.Sym != nil && !hasField && !externalAccessors(d) {
			// Its annotations go to the property, as it has no field.
			site.targets &^= types.TargetField
			if d.Field != nil {
				site.name += " with delegate"
			} else {
				site.name += " without backing field or delegate"
			}
		}
		c.accessorBodies = [2]bool{accessorBody(d.Getter), accessorBody(d.Setter)}
		c.annotations(d.Annotations, owner, site)
		c.accessorBodies = [2]bool{}
		if owner != nil {
			c.accessorTargets(d.Name, &d.Modifiers, d.Getter != nil, d.Setter != nil, d.Field != nil)
		}
		c.volatile(d.Annotations, d.Mutable, d.Field != nil)
		if d.Field != nil {
			c.noAllTarget(d.Annotations, "delegated properties")
		} else if d.Sym != nil {
			c.allTargets(d.Annotations, false, d.Mutable, hasField)
		}
		if !d.Mutable {
			c.setOnImmutable(d.Annotations)
		}
		c.fieldless(d)
		c.annotations(d.RecvAnnotations, owner, recvSite)
		c.typeParamAnnotations(d.TypeParams, owner)
		c.signatureTypeAnnotations(owner, d.Recv, d.Type)
		params(d.Contexts)
		fun(d.Getter, annotSite{siteUnchecked, types.TargetGetter, "getter", false, false, false, false})
		fun(d.Setter, annotSite{siteUnchecked, types.TargetSetter, "setter", false, false, false, false})
		c.repeatedSetparam(d)
	case *syntax.TypeAliasDecl:
		c.noAllTarget(d.Annotations, "elements other than properties")
		c.noFileTarget(d.Annotations)
		// An inner one, reported, sees the class's instance members, as
		// in kotlinc: @Anno(CONST) inner typealias B, for a member CONST,
		// and so do the annotations of the type it stands for: inner
		// typealias B = @Anno(CONST) String
		// (annotationArgumentScopeForNestedTypeAlias.kt).
		site := typealiasSite
		site.outerThis = d.Inner
		savedAlias := c.annotAlias
		if !d.Inner {
			c.annotAlias = owner
		}
		c.annotations(d.Annotations, owner, site)
		c.typeParamAnnotations(d.TypeParams, owner)
		rhs := typeSite
		rhs.outerThis = d.Inner
		c.typeAnnotationsAt(owner, rhs, d.Type)
		c.annotAlias = savedAlias
	case *syntax.ClassDecl:
		cls := d.Sym
		if d.Annotation {
			c.annotationCycles(d)
			c.projectedAnnotationParams(d)
		}
		c.noAllTarget(d.Annotations, "elements other than properties")
		c.noAllTarget(d.CtorMods.Annotations, "elements other than properties")
		c.noReceiver(d.Annotations)
		c.noReceiver(d.CtorMods.Annotations)
		c.noFileTarget(d.Annotations)
		c.noFileTarget(d.CtorMods.Annotations)
		c.publishedApi(&d.Modifiers)
		c.publishedApi(&d.CtorMods)
		// A class's own annotations see the type parameters of its outer
		// class if it is inner, not its own; its constructor's, its own.
		c.annotTParams = nil
		if cls.Inner {
			c.annotTParams = instanceTParams(cls.Outer)
		}
		c.annotNested = cls
		c.annotations(d.Annotations, cls, classSite(d))
		c.annotNested = nil
		c.annotTParams = instanceTParams(cls)
		if d.Annotation {
			c.repeatableContainer(d)
		}
		c.annotations(d.CtorMods.Annotations, cls, ctorSite)
		c.droppedContexts(d.DroppedContexts, cls)
		c.droppedContexts(d.CtorMods.DroppedContexts, cls)
		if !c.done[localHeader{d}] {
			c.annotTParams = nil // as before: the header's
			c.typeParamAnnotations(d.TypeParams, cls)
			superSite := typeSite
			superSite.outerThis = cls.Inner
			c.annotNested = cls
			for _, s := range d.Supers {
				for _, a := range s.Type.Annotations {
					// As K2's FirSupertypesChecker: one without a use-site
					// target may be a type annotation.
					if a.Target != "" {
						c.errorf(a.P, "ANNOTATION_ON_SUPERCLASS_ERROR", "annotations on superclasses are meaningless")
					}
				}
				c.typeAnnotationsAt(cls.Outer, superSite, s.Type) // outside it, as its annotations
			}
			c.annotNested = nil
			c.annotTParams = instanceTParams(cls)
		}
		for _, cp := range d.CtorParams {
			c.signatureTypeAnnotations(cls, cp.Type)
		}
		c.headerParams = cls.CtorParams
		for _, cp := range d.CtorParams {
			c.noReceiver(cp.Modifiers.Annotations)
			c.noFileTarget(cp.Modifiers.Annotations)
			if cp.IsProp {
				c.publishedApi(&cp.Modifiers)
			}
			c.annotations(cp.Modifiers.Annotations, cls, ctorParamSite(cls, cp))
			if cp.IsProp {
				c.accessorTargets(cp.Name, &cp.Modifiers, false, false, false)
			}
			if !cp.IsProp {
				c.noAllTarget(cp.Modifiers.Annotations, ctorParamNoProp)
				for _, a := range cp.Modifiers.Annotations {
					if a.Target == "param" {
						c.warnf(a.P, "REDUNDANT_ANNOTATION_TARGET", "redundant annotation target 'param'")
					}
				}
			} else {
				c.allTargets(cp.Modifiers.Annotations, true, cp.Mutable, !cls.Annotation)
				c.volatile(cp.Modifiers.Annotations, cp.Mutable, false)
				c.synchronized(&cp.Modifiers, cls, "get", false, false)
				c.synchronized(&cp.Modifiers, cls, "set", false, false)
				if cls.Annotation {
					// An annotation parameter's accessors are the annotation
					// interface's methods, which can't declare exceptions
					// (kotlinc's FirJvmThrowsChecker).
					for _, target := range []string{"get", "set"} {
						if a := cp.Modifiers.Find(target, "Throws"); a != nil {
							c.errorf(a.P, "THROWS_IN_ANNOTATION_ERROR", "'@Throws' annotation cannot be used on annotation parameters")
						}
					}
				}
			}
			if cp.IsProp && !cp.Mutable {
				c.setOnImmutable(cp.Modifiers.Annotations)
			}
			if cp.IsProp {
				for _, a := range cp.Modifiers.Annotations {
					if a.Target == "delegate" {
						c.errorf(a.P, "INAPPLICABLE_TARGET_PROPERTY_HAS_NO_DELEGATE", delegateNoDelegate)
					}
				}
			}
		}
		c.headerParams = nil
		c.annotations(d.Dangling, cls, annotSite{kind: siteUnchecked})
		c.danglingContexts(d.DanglingContexts, cls)
		for _, e := range d.Entries {
			c.noAllTarget(e.Annotations, "elements other than properties")
			c.noFileTarget(e.Annotations)
			c.annotations(e.Annotations, cls, enumEntrySite)
		}
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.FunDecl, *syntax.PropDecl, *syntax.TypeAliasDecl:
				c.declAnnotations(m, cls)
			case *syntax.CompanionBlock:
				// Its members' annotations, @JvmField's applicability
				// too, as the class body's.
				blockMembers(m, func(bm syntax.Decl) {
					switch bm.(type) {
					case *syntax.FunDecl, *syntax.PropDecl:
						c.declAnnotations(bm, cls)
					}
				})
				// A block's modifier lists that no declaration follows,
				// as the class body's.
				c.annotations(m.Dangling, cls, annotSite{kind: siteUnchecked})
				c.danglingContexts(m.DanglingContexts, cls)
			case *syntax.InitBlock:
				c.annotations(m.Annotations, cls, initSite)
			case *syntax.SecondaryCtor:
				c.noAllTarget(m.Annotations, "elements other than properties")
				c.noReceiver(m.Annotations)
				c.noFileTarget(m.Annotations)
				c.publishedApi(&m.Modifiers)
				c.annotations(m.Annotations, cls, ctorSite)
				c.droppedContexts(m.DroppedContexts, cls)
				c.jvmMemberAnnotations(m, cls)
				if m.Sym != nil {
					c.headerParams = m.Sym.Params
				}
				for _, p := range m.Params {
					c.noAllTarget(p.Annotations, ctorParamNoProp)
					c.noReceiver(p.Annotations)
					c.noParamTarget(p.Annotations)
					c.noFileTarget(p.Annotations)
					c.annotations(p.Annotations, cls, inHeader(paramSite))
				}
				c.headerParams = nil
			}
		}
	}
}

// declTParams returns the type parameters that the arguments of the
// annotations of declaration d, a member of owner or top-level, see, as
// K2 resolves them: a function's own, and those of owner and the classes
// whose instances it sees, as an inner class does its outer class's.
// @EqualityBound(T::class) on a parameter of a member of A<T> is
// TYPE_PARAMETER_AS_REIFIED, not UNRESOLVED_REFERENCE
// (typeParameterInEqualityBound.kt).
func declTParams(d syntax.Decl, owner *types.ClassSym) []*types.TypeParamSym {
	switch d := d.(type) {
	case *syntax.FunDecl:
		var out []*types.TypeParamSym
		if d.Sym != nil {
			out = append(out, d.Sym.TypeParams...)
		}
		return append(out, instanceTParams(owner)...)
	case *syntax.PropDecl:
		return instanceTParams(owner)
	case *syntax.TypeAliasDecl:
		if d.Inner {
			return instanceTParams(owner)
		}
	}
	return nil
}

// instanceTParams returns the type parameters of class cls and, if it is
// inner, those of its outer classes, innermost first.
func instanceTParams(cls *types.ClassSym) []*types.TypeParamSym {
	var out []*types.TypeParamSym
	for k := cls; k != nil; k = k.Outer {
		out = append(out, k.TypeParams...)
		if !k.Inner {
			break
		}
	}
	return out
}

// setOnImmutable reports the annotations among as of a val with the
// use-site targets of a setter.
func (c *Checker) setOnImmutable(as []syntax.Annotation) {
	for _, a := range as {
		if a.Target == "set" || a.Target == "setparam" {
			c.errorf(a.P, "INAPPLICABLE_TARGET_PROPERTY_IMMUTABLE", "'@%s:' annotations could be applied only to mutable properties", a.Target)
		}
	}
}

// ctorParamNoProp is why @all: can't be on a constructor's parameter that
// isn't a property.
const ctorParamNoProp = "constructor parameters without corresponding property (consider adding val/var)"

// noAllTarget reports the annotations among as with the use-site target
// all, of a declaration that isn't a property, for the reason why
// (INAPPLICABLE_ALL_TARGET). An accessor's are reported by onAccessor.
func (c *Checker) noAllTarget(as []syntax.Annotation, why string) {
	for _, a := range as {
		if a.Target == "all" && !a.OnAccessor {
			c.errorf(a.P, "INAPPLICABLE_ALL_TARGET", "'@all:' annotations cannot be applied to %s", why)
		}
	}
}

// allTargets checks the annotations among as, of a property, with the
// use-site target all, which go to each of the property's elements that
// their class's targets allow: its constructor parameter, if ctorParam
// is set, the property, its field, if hasField is set, its getter, and
// its setter's parameter, if mutable is set. One that goes to none is an
// error (WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET), as is one, as an
// annotation without a use-site target, for a field but not for a
// property, of a property without a field (WRONG_ANNOTATION_TARGET).
func (c *Checker) allTargets(as []syntax.Annotation, ctorParam, mutable, hasField bool) {
	for _, a := range as {
		cls := cmp.Or(a.Class, a.Source)
		if a.Target != "all" || a.OnAccessor || cls == nil || !cls.TargetsKnown {
			continue
		}
		t := cls.Targets
		if t&types.TargetField != 0 && t&types.TargetProperty == 0 && !hasField {
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET", "this annotation is not applicable to target 'member property without backing field or delegate'")
			continue
		}
		if t&types.TargetProperty == 0 && (t&types.TargetField == 0 || !hasField) && t&types.TargetGetter == 0 &&
			(t&types.TargetValueParameter == 0 || !ctorParam && !mutable) {
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target 'member property' and use-site target '@all'")
		}
	}
}

// noReceiver reports the annotations among as of a declaration with the
// use-site target receiver, which can only be on a receiver type.
func (c *Checker) noReceiver(as []syntax.Annotation) {
	for _, a := range as {
		if a.Target == "receiver" {
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target 'declaration' and use-site target '@receiver'")
		}
	}
}

// noParamTarget reports the annotations among as with the use-site
// target param, of a declaration other than a primary constructor's
// parameter (INAPPLICABLE_PARAM_TARGET).
func (c *Checker) noParamTarget(as []syntax.Annotation) {
	for _, a := range as {
		if a.Target == "param" {
			c.errorf(a.P, "INAPPLICABLE_PARAM_TARGET", "'@param:' annotations could be applied only to primary constructor parameters")
		}
	}
}

// noFileTarget reports the annotations among as with the use-site target
// file, of a declaration rather than the file: written after its package
// directive or another annotation (INAPPLICABLE_FILE_TARGET).
func (c *Checker) noFileTarget(as []syntax.Annotation) {
	for _, a := range as {
		if a.Target == "file" {
			c.errorf(a.P, "INAPPLICABLE_FILE_TARGET", "'@file:' annotations could be applied only to the file")
		}
	}
}

// onAccessor reports the annotations among a property's annotations as
// that have a use-site target but are written on an accessor, @get:A
// get(): kotlinc takes them as the accessor's, which has no use-site
// targets (INAPPLICABLE_TARGET_ON_PROPERTY).
func (c *Checker) onAccessor(as []syntax.Annotation) {
	for _, a := range as {
		if !a.OnAccessor {
			continue
		}
		switch a.Target {
		case "get", "set", "property", "setparam":
			c.errorf(a.P, "INAPPLICABLE_TARGET_ON_PROPERTY", "'@%s:' annotations can only be applied to property declarations.", a.Target)
		case "param":
			c.errorf(a.P, "INAPPLICABLE_PARAM_TARGET", "'@param:' annotations could be applied only to primary constructor parameters")
		case "file":
			c.errorf(a.P, "INAPPLICABLE_FILE_TARGET", "'@file:' annotations could be applied only to the file")
		default:
			c.errorf(a.P, "INAPPLICABLE_ALL_TARGET", "this annotation is not applicable to target 'getter' and use-site target '@%s'", a.Target)
		}
	}
}

// localUseSite reports annotation a, of a local variable or a catch
// block's parameter, if it has a use-site target: kotlinc reports all of
// them there but @delegate:.
func (c *Checker) localUseSite(a *syntax.Annotation, site annotSite) {
	switch a.Target {
	case "", "delegate":
	case "get", "set", "property", "setparam":
		c.errorf(a.P, "INAPPLICABLE_TARGET_ON_PROPERTY", "'@%s:' annotations can only be applied to property declarations.", a.Target)
		if a.Target == "get" || a.Target == "property" {
			// A local variable has neither, as kotlinc reports too;
			// a val has no setter to be wrong about.
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target '%s' and use-site target '@%s'", site.name, a.Target)
		}
	case "param":
		c.errorf(a.P, "INAPPLICABLE_PARAM_TARGET", "'@param:' annotations could be applied only to primary constructor parameters")
	case "file":
		c.errorf(a.P, "INAPPLICABLE_FILE_TARGET", "'@file:' annotations could be applied only to the file")
	case "all":
		c.errorf(a.P, "INAPPLICABLE_ALL_TARGET", "'@all:' annotations cannot be applied to local properties, only member or top-level properties are allowed")
	default:
		c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target '%s' and use-site target '@%s'", site.name, a.Target)
	}
}

// fieldless reports the annotations of property d with the use-site
// target field when it has no backing field: a delegated property's
// (INAPPLICABLE_TARGET_PROPERTY_HAS_NO_BACKING_FIELD), or one whose
// accessors don't use one (WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET);
// and those with the use-site target delegate when it isn't delegated
// (INAPPLICABLE_TARGET_PROPERTY_HAS_NO_DELEGATE).
func (c *Checker) fieldless(d *syntax.PropDecl) {
	if d.Sym == nil || d.Expect {
		return
	}
	if d.Field == nil {
		for _, a := range d.Annotations {
			if a.Target == "delegate" {
				c.errorf(a.P, "INAPPLICABLE_TARGET_PROPERTY_HAS_NO_DELEGATE", delegateNoDelegate)
			}
		}
	}
	if d.BackingField != nil || d.Lateinit || d.Const {
		return
	}
	if externalAccessors(d) {
		return
	}
	for _, a := range d.Annotations {
		if a.Target != "field" {
			continue
		}
		switch {
		case d.Field != nil:
			c.errorf(a.P, "INAPPLICABLE_TARGET_PROPERTY_HAS_NO_BACKING_FIELD", "'@field:' annotations could be applied only to properties with backing fields")
		case !d.Sym.HasField():
			c.errorf(a.P, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "this annotation is not applicable to target 'member property without backing field or delegate' and use-site target '@field'")
		}
	}
}

// delegateNoDelegate is kotlinc's INAPPLICABLE_TARGET_PROPERTY_HAS_NO_DELEGATE.
const delegateNoDelegate = "'@delegate:' annotations can only be applied to delegated properties"

// externalAccessors reports whether property d has an external accessor,
// whose field is the native code's business.
func externalAccessors(d *syntax.PropDecl) bool {
	return d.Getter != nil && d.Getter.External || d.Setter != nil && d.Setter.External
}

// repeatedSetparam reports an annotation @setparam:A of property d whose
// setter's parameter is annotated with A too, unless A is repeatable
// (REPEATED_ANNOTATION, on the property's).
func (c *Checker) repeatedSetparam(d *syntax.PropDecl) {
	if d.Setter == nil || len(d.Setter.Params) == 0 {
		return
	}
	on := d.Setter.Params[0].Annotations
	for _, a := range d.Annotations {
		cls := cmp.Or(a.Class, a.Source)
		if a.Target != "setparam" || cls == nil || repeatable(cls) {
			continue
		}
		for _, b := range on {
			if b.Target == "" && cmp.Or(b.Class, b.Source) == cls {
				c.errorf(a.P, "REPEATED_ANNOTATION", "this annotation is not repeatable")
				break
			}
		}
	}
}

// dslMarkerTarget warns, as kotlinc does, of annotation a of class cls on
// site if cls is a DSL marker and site isn't a class, a typealias or a
// type, where the marker has no effect (DSL_MARKER_APPLIED_TO_WRONG_TARGET).
// kc leaves alone the annotations of expressions, among which kotlinc
// warns of a lambda's.
func (c *Checker) dslMarkerTarget(a *syntax.Annotation, cls *types.ClassSym, site annotSite) {
	switch site.kind {
	case siteUnchecked, siteClass, siteTypealias, siteType, siteExpr, siteInit:
		return
	}
	if !isDslMarker(cls) && !declaredDslMarker(cls) {
		return
	}
	target := site.name
	switch {
	case a.Accessor && a.Target == "set", a.Target == "set":
		target = "setter"
	case a.Accessor, a.Target == "get":
		target = "getter"
	case a.Target == "param", a.Target == "setparam":
		target = "value parameter"
	case a.Target == "field", a.Target == "delegate":
		target = "field"
	case a.Target == "file":
		target = "file"
	}
	c.warnf(a.P, "DSL_MARKER_APPLIED_TO_WRONG_TARGET", "applying DSL marker annotation '%s' to target '%s' has no effect. DSL marker annotations must only be applied to types. See https://youtrack.jetbrains.com/issue/KT-81567 for further information.", simpleName(cls), target)
}

// anyOverrideAnnotations warns, as kotlinc does, of the deprecations and
// opt-in markers on d, an override of equals, hashCode or toString of
// Any in class owner, which calls through Any don't report
// (POTENTIALLY_NON_REPORTED_ANNOTATION).
func (c *Checker) anyOverrideAnnotations(d *syntax.FunDecl, owner *types.ClassSym) {
	if !d.Override || owner == nil || d.Sym == nil || d.Recv != nil || len(d.Contexts) > 0 {
		return
	}
	switch ps := d.Sym.Params; d.Name {
	case "equals":
		if len(ps) != 1 || ps[0].Type.K != types.Any || !ps[0].Type.N {
			return
		}
	case "hashCode", "toString":
		if len(ps) != 0 {
			return
		}
	default:
		return
	}
	for i := range d.Annotations {
		a := &d.Annotations[i]
		cls := a.Class
		if cls == nil {
			cls = a.Source
		}
		if cls == nil || a.Target != "" {
			continue
		}
		switch {
		case cls.Name == "kotlin/Deprecated" || cls.Name == "kotlin/SinceKotlin" || cls.Name == "java/lang/Deprecated":
		case optInMarkerClass(cls):
		default:
			continue
		}
		c.warnf(a.P, "POTENTIALLY_NON_REPORTED_ANNOTATION", "Deprecations and opt-ins on a method overridden from 'Any' may not be reported.")
	}
}

// optInMarkerClass reports whether annotation class cls is annotated
// @RequiresOptIn.
func optInMarkerClass(cls *types.ClassSym) bool {
	if d, ok := cls.Decl.(*syntax.ClassDecl); ok {
		return d.Annotation && d.Find("", "RequiresOptIn") != nil
	}
	if cls.External {
		cls.Ensure()
		return cls.OptInLevel != ""
	}
	return false
}

// holdsLambda reports whether x has a lambda in it, whose unresolved names
// kotlinc's report of a constant doesn't follow: listOf({ it }). Not
// the lambda that recovery wraps a class in expression position in (see
// lower's declExpr), which is no lambda to kotlinc.
func holdsLambda(x syntax.Expr) bool {
	found := false
	syntax.Inspect(x, func(n any) bool {
		if lam, ok := n.(*syntax.Lambda); ok {
			if len(lam.Body.Stmts) == 1 {
				if _, ok := lam.Body.Stmts[0].(*syntax.LocalClass); ok {
					return false
				}
			}
			found = true
		}
		return !found
	})
	return found
}

// callLikeArg reports whether an annotation's argument is a call of
// something other than an array factory, an operator, or a template with
// an entry: the arguments kotlinc reports aren't constant even when a
// name in them doesn't resolve. A bare or qualified name, a cast or
// parentheses around one, and an array, it reports only unresolved.
func callLikeArg(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Binary, *syntax.Unary:
		return true
	case *syntax.Call:
		if id, ok := x.Fun.(*syntax.Ident); ok && strings.HasSuffix(id.Name, "rrayOf") || ok && id.Name == "emptyArray" {
			return false
		}
		return true
	case *syntax.StringLit:
		for _, p := range x.Parts {
			if p.X != nil {
				return true
			}
		}
	}
	return false
}

// localFunShadows reports whether call, a nested annotation's in an
// annotation's argument, calls a local function of the annotation's name
// that may take its arguments, which isn't constant: Foo() for a local
// fun Foo(). An array literal is a List where collection literals or the
// annotation resolution based on them are on, else an array.
func (c *Checker) localFunShadows(call *syntax.Call) bool {
	id, ok := call.Fun.(*syntax.Ident)
	if !ok {
		return false
	}
	fs, _ := c.scope.findFuns(id.Name)
	clBased := c.clAnnotationResolution()
	for _, f := range fs {
		ensureFun(f)
		if len(f.Params) != len(call.Args) || len(call.Names) > 0 {
			continue
		}
		fits := true
		for i, a := range call.Args {
			p := f.Params[i].Type
			if lit, isLit := a.(*syntax.Call); isLit && (lit.Literal || lit.CL) {
				k := c.clClass(p.NonNull())
				fits = fits && (p.IsArray() || clBased && k != nil && c.clDeclaresOf(k))
				continue
			}
			fits = fits && c.mayTake(f, call)
		}
		if fits {
			return true
		}
	}
	return false
}

// clBadNestedLiteral reports whether array literal x, of array type t,
// has a literal among its elements, at any depth, for an element type
// that isn't an array: [[]] for an Array<String>, which collection
// literals resolve to nothing.
func clBadNestedLiteral(x *syntax.Call, t types.Type) bool {
	et := types.VarargElem(t)
	for _, a := range x.Args {
		if lit, ok := a.(*syntax.Call); ok && lit.Literal {
			if !et.IsArray() || clBadNestedLiteral(lit, et) {
				return true
			}
		}
	}
	return false
}

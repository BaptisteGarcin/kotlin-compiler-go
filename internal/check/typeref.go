package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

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
	if c.scope != nil && c.scope.hasClassifier(name) {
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
	if c.recorder() != nil && t.K != types.Invalid {
		c.recorder().TypeRef(ref, t)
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
	if ref.Union != nil {
		return c.resolveUnion(ref)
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
		if c.refLHS && strings.Contains(ref.Name, ".") && len(ref.Args) == len(a.TypeParams) && c.localOuterArgsRequired(a, ref.P, ref.Name) {
			return types.InvalidType
		}
		t, args := c.expandAliasArgs(a, ref)
		if t.K != types.Invalid && args != nil {
			c.u.aliasUses.Store(ref, &syntax.AliasUse{Sym: a, Args: args})
		}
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
		if ref.Nullable && ref.Quest != (syntax.Pos{}) && a.Resolved && a.Type.N && t.K != types.Invalid {
			// A? of typealias A = B?, which is nullable already, but
			// for A?::m, whose left side has no Quest: kotlinc reports
			// it there as a qualifier, or not at all.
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
	if tp := c.lookupTypeParam(ref.Name); tp != nil && !(c.classLitLHS && (c.nestedShadowsTypeParam(ref.Name, tp) || c.classLitRef == ref && c.classOverParam(ref, tp, false))) {
		if ref.Args != nil {
			c.errorf(ref.Args[0].P, "TYPE_ARGUMENTS_NOT_ALLOWED", "type arguments are not allowed for type parameters")
			return types.InvalidType
		}
		if ref.Placeholder {
			// _ of a type parameter named _, which K2 makes write in
			// backticks.
			c.errorf(ref.P, "UNDERSCORE_USAGE_WITHOUT_BACKTICKS", "names _, __, ___, ..., can be used only in back-ticks (`_`, `__`, `___`, ...)")
		}
		if c.redeclaredTypeParam(tp) {
			// T of fun <T, T> f(x: T): either one, as K2 has it
			// (redeclarations/RedeclaredTypeParameters.kt).
			c.errorf(ref.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: type parameter %s is declared twice", ref.Name)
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
			if cls == nil || !c.classVisible(cls) {
				// Left of x is Left, by x's sealed class.
				if k := c.csrType(ref); k != nil {
					cls = k
				}
			}
			if cls == nil {
				if f, ok := unsupportedTypes[ref.Name]; ok {
					c.unsupported(ref.P, f, "unresolved or unsupported type: %s", ref.Name)
				} else if ref.Name == "dynamic" && ref.Args == nil {
					// Kotlin/JS's dynamic type, which kotlinc parses on
					// the JVM too, to report it.
					c.errorf(ref.P, "UNSUPPORTED", "unsupported [dynamic type]")
					return dynamicType
				} else if ref.Placeholder && (c.refLHS || c.refLHSOuter) {
					// Box<_>::p.
					c.errorf(ref.P, "PLACEHOLDER_PROJECTION_IN_QUALIFIER", "type arguments are inferred only in calls, not in qualifiers")
				} else if ref.Placeholder {
					// _ in a type, which kotlinc's raw FIR makes a
					// placeholder projection, allowed only as a call's
					// type argument.
					c.errorf(ref.P, "PLACEHOLDER_PROJECTION_IN_TYPEREF", "type arguments are inferred only in calls, not in type references")
				} else if c.anonTypeParam(ref) {
					// A type parameter of an anonymous function, reported.
				} else if !c.enumEntryType(ref) && !c.hasErrorAt(ref.P, "unresolved or unsupported type: "+ref.Name) {
					// Once: a supertype's constructor call resolves its
					// type arguments again, class C : B<Unresolved>().
					c.errorf(ref.P, "UNRESOLVED_REFERENCE", "unresolved or unsupported type: %s", ref.Name)
				}
				if ref.Placeholder && !c.refLHS && !c.refLHSOuter {
					return placeholderType
				}
				// As in K2, the members of a value of the type are
				// unresolved: c.isInstance(x) for a c: j.Class<T>.
				return errorNotNull
			}
			if (cls.External && c.invisibleLibraryClass(cls) || !cls.External && !c.classVisible(cls)) && c.invisibleStarsOnly(ref.Name) {
				c.errorf(ref.P, "NONE_APPLICABLE", "none of the following candidates is applicable: every classifier named %s that the star imports give is invisible", ref.Name)
				return errorNotNull
			}
			if !c.usable(cls, ref.P) {
				if cls.Missing || !cls.PackagePrivate && !cls.Internal && c.invisibleJavaOuter(cls) == nil {
					return types.InvalidType
				}
				// A package-private Java class, a public class nested in
				// one, or a library's internal class: reported, but its
				// type stays, as in FIR, and a declaration exposes it
				// (javac/imports/PackagePrivateAndPublicNested.kt,
				// testsWithStdLib/InaccessibleInternalClass.kt).
			} else {
				c.checkClassVisible(cls, ref.P)
			}
			if ref.Placeholder && ref.Args != nil {
				// _<A> of a class named _, which K2 makes write in
				// backticks, though not _ alone: List<_>.
				c.errorf(ref.P, "UNDERSCORE_USAGE_WITHOUT_BACKTICKS", "names _, __, ___, ..., can be used only in back-ticks (`_`, `__`, `___`, ...)")
			}
			if c.hiddenOnly(ref.Name, cls) {
				// As in K2, which finds no applicable classifier
				// (NONE_APPLICABLE, not its deprecation), the members of
				// a value of the type are unresolved.
				c.errorf(ref.P, "NONE_APPLICABLE", "none of the following candidates is applicable: every classifier named %s is deprecated with level HIDDEN", ref.Name)
				return errorNotNull
			}
			c.u.typeUses.Store(ref, cls)
			found := cls
			if kept := c.keptJavaClass(ref, cls); kept != nil {
				cls = kept
			}
			t := c.applyTypeArgs(cls, ref)
			if t.K == types.Class && found.External {
				if a := c.forwardedBy(ref.Name, found); a != nil {
					var args []types.Arg
					if t.A != nil {
						args = t.A.List
					}
					c.u.aliasUses.Store(ref, &syntax.AliasUse{Sym: a, Args: args})
				}
			}
			return t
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

// kindsRef keys Checker.done for a suspend composable function type,
// reported once.
type kindsRef struct{ *syntax.TypeRef }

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
		// A placeholder, (_) -> T, is reported and keeps the function
		// type, its error type as the parameter's, as in FIR; and so
		// does an unresolved type, (unresolved) -> T, whose lambda's
		// parameter K2 can't infer.
		ps[i] = c.resolveType(p)
		if ps[i] == errorNotNull && p.Ret == nil && len(p.Args) == 0 && !p.Nullable {
			ps[i] = placeholderType
			if !p.Placeholder && !c.inTypeArgs {
				// Written in a declaration, bar(f: (A) -> Unit): K2's
				// lambda takes the parameter's type as it is, with the
				// type's own error (see declUnresolvedParam).
				ps[i] = declUnresolvedParam
			}
		}
		if ps[i].K == types.Invalid && !p.Placeholder && !isPlaceholder(ps[i]) {
			return types.InvalidType
		}
	}
	if !c.done[dupNamesRef{ref}] {
		c.done[dupNamesRef{ref}] = true
		c.funcTypeNames(ref)
		c.funcTypes = append(c.funcTypes, ref)
	}
	r := c.resolveType(ref.Ret)
	if r.K == types.Invalid && !ref.Ret.Placeholder {
		return types.InvalidType
	}
	if ref.Recv != nil {
		// R.(A) -> T is (R, A) -> T, marked as having a receiver.
		recv := c.resolveType(ref.Recv)
		if recv == errorNotNull && c.inTypeArgs && ref.Recv.Ret == nil && len(ref.Recv.Args) == 0 && !ref.Recv.Nullable && !ref.Recv.Placeholder {
			// foo<unresolved.() -> Float> { this }: as a parameter's, the
			// receiver's error type is a placeholder that K2's lambda
			// can't infer (kt49438.kt).
			recv = placeholderType
		}
		if recv.K == types.Invalid && !isPlaceholder(recv) {
			return types.InvalidType
		}
		ps = append([]types.Type{recv}, ps...)
	}
	if len(ref.Contexts) > 0 {
		// context(C) R.(A) -> T is (C, R, A) -> T, marked as having a
		// context parameter.
		ctx := make([]types.Type, len(ref.Contexts))
		for i, p := range ref.Contexts {
			if ctx[i] = c.resolveType(p); ctx[i].K == types.Invalid && !p.Placeholder {
				return types.InvalidType
			}
			// A typealias's expansion is checked as written, as in K2: a
			// context parameter of another typealias's type isn't, typealias
			// F = context(MyContext) () -> Unit.
			viaAlias := len(c.u.aliasStack) > 0 && p.Ret == nil && len(p.Args) == 0 && c.lookupAlias(p.Name) != nil
			if reservedContext(ctx[i]) && !viaAlias && !c.done[reservedRef{ref}] {
				c.done[reservedRef{ref}] = true
				c.reservedContextError(ref.P)
			}
		}
		ps = append(ctx, ps...)
	}
	var t types.Type
	switch {
	case ref.Composable && c.u.compose && ref.Suspend:
		// As with kotlinc: a function type is of one kind.
		if !c.done[kindsRef{ref}] {
			c.done[kindsRef{ref}] = true
			c.errorf(ref.P, "AMBIGUOUS_FUNCTION_TYPE_KIND", "multiple function type conversions are prohibited for a single type. Detected type conversions: [suspend, @Composable]")
		}
		return types.InvalidType
	case ref.Composable && c.u.compose && len(ps) > types.MaxComposableArity:
		c.unsupported(ref.P, "compose", "composable function types with more than %d parameters are not supported", types.MaxComposableArity)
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
		// kotlinc 2.5 wants type arguments for its own type parameters
		// only, and takes those it captures as in scope
		// (ProperSupportOfInnerClassesInCallableReferenceLHS).
		if len(ref.Args) != len(ps) {
			p := ref.P
			if len(ref.Args) > 0 && ref.ArgsP.Line > 0 {
				p = ref.ArgsP
			}
			c.errorf(p, "WRONG_NUMBER_OF_TYPE_ARGUMENTS", "%s expected for '%s'.", countArgs(len(ps)), classSymText(cls))
			if len(ref.Args) < len(ps) {
				return types.InvalidType
			}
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
		// An argument of an error type, Foo<Unresolved>, or a
		// placeholder, Foo<_>, is reported and keeps the class, as in
		// FIR: its members resolve, and a call it's passed to infers
		// Foo<Unresolved>.
		args[i].T = c.resolveType(a.Type)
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
		held := true
		for _, b := range ps[i].Bounds {
			// A bound on a star-projected parameter, C : B in
			// Constrain<U, *, in T>, says nothing to check against.
			if b.Has(func(u types.Type) bool { return u.IsParam() && starOf(t, u.Param()) }) {
				continue
			}
			if b = s.Apply(b); !c.subtype(a.T, b) {
				held = false
				if alias := c.lookupAlias(ref.Name); alias != nil && ref.Name != "" && c.aliasClass(alias) == t.C {
					// N<String> for typealias N<T> = Num<T>, as K2 names it,
					// but not a class deeper in the expansion: TK of
					// OneList<Any> for typealias OneList<X> = List<TK<X, X>>.
					c.errorf(p, "UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION", "type argument is not within its bounds in the expansion of typealias %s: type parameter '%s' must be subtype of '%s', but actual: '%s'", alias.Name, ps[i].Name, b, a.T)
				} else if ref == c.bareRef || ref == c.boundsRef {
					c.errorf(p, "UPPER_BOUND_VIOLATED_IN_TYPE_OPERATOR_OR_PARAMETER_BOUNDS_ERROR", "type argument is not within its bounds: type parameter '%s' must be subtype of '%s', but actual: '%s'", ps[i].Name, b, a.T)
				} else {
					c.errorf(p, "UPPER_BOUND_VIOLATED", "type argument is not within its bounds: type parameter '%s' must be subtype of '%s', but actual: '%s'", ps[i].Name, b, a.T)
				}
			}
		}
		if held {
			c.warnBoundViolated(p, ps[i], a.T)
		}
	}
}

// warnBoundViolated warns of type argument t, at p, for Java type
// parameter tp, whose bound Java annotations kotlinc only warns by make
// not null (types.TypeParamSym.WarnBound), if t is a Kotlin type null is
// of: String? or an unbounded T for a T in a @NullMarked class, in
// jSpecify's warn mode. Its bounds themselves are known to hold.
func (c *Checker) warnBoundViolated(p syntax.Pos, tp *types.TypeParamSym, t types.Type) {
	c.warnBoundViolatedAs(p, tp, t, false)
}

// warnBoundViolatedAs is warnBoundViolated, of an argument of a
// typealias's expansion that its use doesn't write if expanded:
// UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION_BASED_ON_JAVA_ANNOTATIONS,
// as kotlinc names it where the argument has no type reference of the
// use's.
func (c *Checker) warnBoundViolatedAs(p syntax.Pos, tp *types.TypeParamSym, t types.Type, expanded bool) {
	if tp.WarnBound != types.WarnNotNull || t.K == types.Invalid || t.P || t.HasVars() || hasInvalid(t, 0) || c.subtype(t, types.AnyType) {
		return
	}
	b := types.AnyType
	if len(tp.Bounds) > 0 {
		b = tp.Bounds[0]
	}
	name := "UPPER_BOUND_VIOLATED_BASED_ON_JAVA_ANNOTATIONS"
	if expanded {
		name = "UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION_BASED_ON_JAVA_ANNOTATIONS"
	}
	c.warnf(p, name,
		"type argument is not within its bounds: type parameter '%s' must be subtype of '%s', but actual: '%s'.", tp.Name, b.Platform(), t)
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
	// a type parameter nor Any, and nor is an error type on the left:
	// List & Any, of a List without its type argument
	// (explicitDefinitelyNotNullableViaIntersection/bareTypes.kt).
	badRight := ref.And.And != nil || and.K != types.Invalid && and != types.AnyType
	badLeft := ref.Left != nil || !t.IsParam() || t.N || t.D || !t.Param().NullableBound()
	if badRight {
		c.errorf(ref.And.P, "INCORRECT_RIGHT_COMPONENT_OF_INTERSECTION", "intersection types are supported only for definitely non-nullable types: right part must be non-nullable 'Any'")
	}
	if badLeft {
		c.errorf(ref.P, "INCORRECT_LEFT_COMPONENT_OF_INTERSECTION", "intersection types are supported only for definitely non-nullable types: left part must be a type parameter with nullable bounds")
	}
	switch {
	case badLeft && !badRight && !nullable && ref.Left == nil && t.IsParam() && !t.N && !t.D && !t.IsIntersection() && !t.IsUnion():
		// E & Any of an E bounded by a non-null type: an error, but
		// still a type, as K2's, whose uses are checked: E.
		return t.NonNull()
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

// anonTypeParam reports whether ref names a type parameter of an
// anonymous function being checked, which the function's error
// (TYPE_PARAMETERS_NOT_ALLOWED) leaves an error type: val y: T = x in
// fun <T> (x: T): T { ... }.
func (c *Checker) anonTypeParam(ref *syntax.TypeRef) bool {
	if strings.Contains(ref.Name, ".") || ref.Args != nil {
		return false
	}
	for _, l := range c.lambdas {
		if slices.Contains(l.AnonTParams, ref.Name) {
			return true
		}
	}
	return false
}

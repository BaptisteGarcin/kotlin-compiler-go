package check

import (
	"regexp"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// suppressible maps the names of the errors that @Suppress may name to
// kc's messages for each: kotlinc compiles the code without the error,
// warning of the suppression (see errorSuppressionNames). Errors whose
// code the backend can't generate, as an unresolved reference or a
// missing argument, aren't listed. kc's messages don't tell apart some errors
// kotlinc names differently: one type mismatch message is all of
// ARGUMENT_TYPE_MISMATCH, INITIALIZER_TYPE_MISMATCH and the others.
var suppressible = map[string]*regexp.Regexp{}

func init() {
	typeMismatch := `^type mismatch: inferred type is `
	notImplemented := `^(class '.*' is|object is) not abstract and does not implement abstract member `
	invisible := `^cannot access '.*': it is `
	for n, m := range map[string]string{
		"ACTUAL_FUNCTION_WITH_DEFAULT_ARGUMENTS":            `^actual function cannot have default argument values`,
		"ABSTRACT_CLASS_MEMBER_NOT_IMPLEMENTED":             notImplemented,
		"ABSTRACT_FUNCTION_IN_NON_ABSTRACT_CLASS":           `^abstract function '.*' in non-abstract class `,
		"ABSTRACT_MEMBER_NOT_IMPLEMENTED":                   notImplemented,
		"ABSTRACT_PROPERTY_IN_NON_ABSTRACT_CLASS":           `^abstract property '.*' in non-abstract class `,
		"ARGUMENT_TYPE_MISMATCH":                            typeMismatch,
		"ASSIGNMENT_TYPE_MISMATCH":                          typeMismatch,
		"COMPONENT_FUNCTION_ON_NULLABLE":                    `^operator call '.*' cannot be applied to destructuring of nullable type `,
		"CONCURRENT_HASH_MAP_CONTAINS_OPERATOR_ERROR":       `^method 'contains' from ConcurrentHashMap may have unexpected semantics`,
		"CONFLICTING_OVERLOADS":                             `^conflicting overloads: `,
		"INNER_CLASS_INSIDE_VALUE_CLASS":                    `^value class cannot have inner classes`,
		"INAPPLICABLE_JVM_NAME":                             `^'@JvmName' annotation is not applicable to this declaration`,
		"JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE":               `^symbol is declared in module '.*' which does not export package `,
		"CONST_VAL_NOT_TOP_LEVEL_OR_OBJECT":                 `^const 'val' are only allowed on top level`,
		"CONST_VAL_WITH_GETTER":                             `^const 'val' should not have a getter`,
		"INAPPLICABLE_JVM_FIELD":                            `^JvmField `,
		"INAPPLICABLE_OPERATOR_MODIFIER":                    `^'operator' modifier is inapplicable on this function`,
		"INLINE_FROM_HIGHER_PLATFORM":                       `^cannot inline bytecode built with JVM target `,
		"NO_EXPLICIT_RETURN_TYPE_IN_API_MODE":               `^return type must be specified in explicit API mode`,
		"NO_EXPLICIT_VISIBILITY_IN_API_MODE":                `^visibility must be specified in explicit API mode`,
		"NON_PUBLIC_CALL_FROM_PUBLIC_INLINE":                `^public-API inline function cannot access non-public-API `,
		"NON_PUBLIC_INLINE_CALL_FROM_PUBLIC_INLINE":         `^public-API inline function cannot access non-public-API `,
		"PRIVATE_PROPERTY_IN_INTERFACE":                     `^abstract property in an interface cannot be private`,
		"PRIVATE_SETTER_FOR_ABSTRACT_PROPERTY":              `^private setters are not allowed for abstract properties`,
		"SUBCLASS_OPT_IN_INAPPLICABLE":                      `^'@SubclassOptInRequired' is not applicable to `,
		"TYPE_VARIANCE_CONFLICT_ERROR":                      `^type parameter .* is declared as '.*' but occurs in '.*' position`,
		"TYPE_VARIANCE_CONFLICT_IN_EXPANDED_TYPE":           `^type parameter .* is declared as '.*' but occurs in '.*' position`,
		"UPPER_BOUND_CANNOT_BE_ARRAY":                       `^upper bound of a type parameter cannot be an array`,
		"CREATING_AN_INSTANCE_OF_ABSTRACT_CLASS":            `^cannot create an instance of an abstract class`,
		"DATA_CLASS_VARARG_PARAMETER":                       `^primary constructor vararg parameters are forbidden for data classes`,
		"DECLARATION_CANT_BE_INLINED":                       `^'inline' modifier is not allowed on virtual members`,
		"DEPRECATION_ERROR":                                 `' is deprecated with level ERROR`,
		"EQUALITY_NOT_APPLICABLE":                           `^operator '(==|!=|===|!==)' cannot be applied to `,
		"INCOMPATIBLE_ENUM_COMPARISON_ERROR":                `^comparison of incompatible enums `,
		"IMPOSSIBLE_IS_CHECK_ERROR":                         `^check for instance is always .*: .* are incompatible`,
		"INCOMPATIBLE_TYPES":                                `^incompatible types `,
		"INITIALIZER_TYPE_MISMATCH":                         typeMismatch,
		"INTERFACE_WITH_SUPERCLASS":                         `^an interface cannot inherit from a class`,
		"INVISIBLE_MEMBER":                                  invisible,
		"INVISIBLE_REFERENCE":                               invisible,
		"METHOD_OF_ANY_IMPLEMENTED_IN_INTERFACE":            `^an interface may not implement a method of 'Any'`,
		"MULTIPLE_VARARG_PARAMETERS":                        `^multiple vararg-parameters are prohibited`,
		"MUST_BE_INITIALIZED":                               `^property must be initialized`,
		"MUST_BE_INITIALIZED_OR_BE_ABSTRACT":                `^property must be initialized or be abstract`,
		"NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION":         `^only 'const val' can be used in constant expressions`,
		"NOTHING_TO_OVERRIDE":                               `' overrides nothing$`,
		"COMPILER_REQUIRED_ANNOTATION_AMBIGUITY":            `^resolution of the annotation type is ambiguous between .* and the compiler-required annotation`,
		"OVERRIDING_FINAL_MEMBER":                           `' is final and cannot be overridden$`,
		"PROPERTY_WITH_NO_TYPE_NO_INITIALIZER":              `^this property must have a type, be initialized`,
		"RESERVED_MEMBER_INSIDE_VALUE_CLASS":                `^member name '.*' is reserved for future releases$`,
		"RESERVED_MEMBER_FROM_INTERFACE_INSIDE_VALUE_CLASS": `^member name '.*' is reserved for future releases but is implemented in supertype `,
		"REPEATED_ANNOTATION":                               `^this annotation is not repeatable`,
		"RETURN_TYPE_MISMATCH":                              typeMismatch,
		"TYPE_MISMATCH":                                     typeMismatch,
		"TYPEALIAS_SHOULD_EXPAND_TO_CLASS":                  `^typealias should expand to a class`,
		"SMARTCAST_IMPOSSIBLE":                              `^smart cast to '.*' is impossible`,
		"ENUM_ENTRY_AS_TYPE":                                `^use of enum entry names as types is prohibited`,
		"IS_ENUM_ENTRY":                                     `^'is' over enum entry is prohibited`,
		"UNSAFE_CALL":                                       `^only safe \(\?\.\) or non-null asserted \(!!\.\) calls are allowed`,
		"UPPER_BOUND_VIOLATED":                              `^type argument is not within its bounds`,
		"VAL_REASSIGNMENT":                                  `^val cannot be reassigned`,
		"VALUE_CLASS_CANNOT_EXTEND_CLASSES":                 `^value class cannot extend classes`,
	} {
		suppressible[n] = regexp.MustCompile(m)
	}
}

// IsNamed reports whether msg, one of kc's error messages, is of the
// error kotlinc names name, as far as suppressible tells them apart. The
// conformance harness uses it for the errors a test's directives switch
// off.
func IsNamed(msg, name string) bool {
	re, ok := suppressible[name]
	return ok && re.MatchString(msg)
}

// suppressRange is the code of a declaration, statement or expression
// whose @Suppress names diagnostics, from its first annotation to its
// last line.
type suppressRange struct {
	from, to syntax.Pos
	names    []suppressName
}

// suppressName is a string that a @Suppress names, and where. ref
// marks a name of a constant, whose value resolveSuppressRefs makes name.
type suppressName struct {
	name string
	p    syntax.Pos
	ref  bool
}

// errorSuppression is kotlinc's warning about a suppressed error.
const errorSuppression = "suppression of error '%s' might compile and work, but the compiler behavior is UNSPECIFIED and WILL NOT BE PRESERVED. Please report your use case to the Kotlin issue tracker instead: https://kotl.in/issue"

// suppressErrors drops the errors and the warnings that the @Suppress of
// a declaration, statement or expression they are in, or of their file,
// names; @Suppress("warnings") suppresses all warnings. As kotlinc, it
// warns of each string that names an error (ERROR_SUPPRESSION).
func (c *Checker) suppressErrors() {
	var rs []suppressRange
	if ns := suppressStrings(c.file.Annotations); len(ns) > 0 {
		rs = append(rs, suppressRange{syntax.Pos{Line: 1}, syntax.Pos{Line: 1 << 30}, ns})
	}
	for _, d := range c.file.Decls {
		rs = suppressRanges(d, rs)
	}
	rs = c.codeSuppressRanges(rs)
	rs = append(rs, c.contractSuppress...)
	if len(rs) == 0 {
		return
	}
	c.resolveSuppressRefs(rs)
	keptW := c.warns[:0]
	var superArgs []*syntax.Error // TYPE_ARGUMENTS_REDUNDANT_IN_SUPER_QUALIFIER, suppressed
	for _, w := range c.warns {
		if !warningSuppressed(w, rs) {
			keptW = append(keptW, w)
		} else if w.Name == "TYPE_ARGUMENTS_REDUNDANT_IN_SUPER_QUALIFIER" {
			superArgs = append(superArgs, w)
		}
	}
	c.warns = keptW
	for _, s := range superArgs {
		// As K2, suppressing it at a super qualifier also suppresses it
		// at those before it in the same class.
		if d := c.classAt(s.Pos); d != nil {
			c.warns = slices.DeleteFunc(c.warns, func(w *syntax.Error) bool {
				return w.Name == s.Name && before(w.Pos, s.Pos) && c.classAt(w.Pos) == d
			})
		}
	}
	kept := c.errs[:0]
	for _, e := range c.errs {
		// An unsupported feature isn't kotlinc's error to suppress.
		if e.Feature != "" {
			kept = append(kept, e)
			continue
		}
		if _, ok := suppressedBy(e, rs); !ok {
			kept = append(kept, e)
		}
	}
	c.errs = kept
	// kotlinc warns of each string that names an error as it is spelled,
	// whether or not the code has the error.
	reported := map[syntax.Pos]bool{}
	for _, r := range rs {
		for _, n := range r.names {
			if errorSuppressionNames[n.name] && !reported[n.p] {
				reported[n.p] = true
				c.warnf(n.p, "ERROR_SUPPRESSION", errorSuppression, n.name)
			}
		}
	}
}

// suppressedBy returns the name of the error e that a range of rs
// suppresses, and whether one does.
func suppressedBy(e *syntax.Error, rs []suppressRange) (suppressName, bool) {
	for _, r := range rs {
		if before(e.Pos, r.from) || before(r.to, e.Pos) {
			continue
		}
		for _, n := range r.names {
			// As kotlinc, names match whatever their case. An error's name
			// suppresses it only if suppressible lists it: the others
			// leave code the backend can't generate.
			if e.Name != "" && strings.EqualFold(e.Name, n.name) && (e.IsWarning() || suppressible[e.Name] != nil) {
				return n, true
			}
			if m := suppressible[strings.ToUpper(n.name)]; m != nil && m.MatchString(e.Msg) {
				return n, true
			}
		}
	}
	return suppressName{}, false
}

// warningSuppressed reports whether a range of rs suppresses warning w.
func warningSuppressed(w *syntax.Error, rs []suppressRange) bool {
	for _, r := range rs {
		if before(w.Pos, r.from) || before(r.to, w.Pos) {
			continue
		}
		for _, n := range r.names {
			if strings.EqualFold(n.name, w.Name) || strings.EqualFold(n.name, "warnings") {
				return true
			}
		}
	}
	return false
}

// classAt returns the innermost of the file's classes whose code holds
// p, if one does.
func (c *Checker) classAt(p syntax.Pos) *syntax.ClassDecl {
	var in *syntax.ClassDecl
	for _, d := range c.classes {
		if !before(p, d.P) && !before(d.End, p) && (in == nil || before(in.P, d.P)) {
			in = d
		}
	}
	return in
}

func before(a, b syntax.Pos) bool { return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col }

// annotationsRange adds to rs the range of code from p to end that
// annotations anns suppress diagnostics in, if they do.
func annotationsRange(rs []suppressRange, anns []syntax.Annotation, p, end syntax.Pos) []suppressRange {
	ns := suppressStrings(anns)
	if len(ns) == 0 {
		return rs
	}
	from := p
	for _, a := range anns {
		if before(a.P, from) {
			from = a.P
		}
	}
	if before(end, p) {
		end = syntax.Pos{Line: p.Line, Col: 1 << 30}
	}
	return append(rs, suppressRange{from, end, ns})
}

// paramRanges adds to rs the ranges of the parameters ps whose @Suppress
// names diagnostics: their types and default values.
func paramRanges(rs []suppressRange, ps []*syntax.Param) []suppressRange {
	for _, p := range ps {
		if p == nil {
			continue
		}
		end := syntax.Pos{Line: p.P.Line, Col: 1 << 30}
		if p.Default != nil {
			end = nodeEnd(p.Default)
		}
		rs = annotationsRange(rs, p.Annotations, p.P, end)
	}
	return rs
}

// typeParamRanges adds to rs the ranges of the type parameters tps whose
// @Suppress names diagnostics: their bounds, to the end of the line.
func typeParamRanges(rs []suppressRange, tps []*syntax.TypeParam) []suppressRange {
	for _, tp := range tps {
		rs = annotationsRange(rs, tp.Annotations, tp.P, syntax.Pos{Line: tp.P.Line, Col: 1 << 30})
	}
	return rs
}

// funRanges adds to rs the ranges of function d and its parameters.
func funRanges(rs []suppressRange, d *syntax.FunDecl) []suppressRange {
	if d == nil {
		return rs
	}
	end := d.End
	if end.Line == 0 {
		if d.Body != nil {
			end = nodeEnd(d.Body)
		} else if d.ExprBody != nil {
			end = nodeEnd(d.ExprBody)
		}
	}
	rs = annotationsRange(rs, d.Annotations, d.P, end)
	rs = typeParamRanges(rs, d.TypeParams)
	return paramRanges(rs, d.Params)
}

// refEnd returns where type reference ref ends as written, near enough
// for the range of a @Suppress on it: after the last name, type argument
// or ? of it and the types in it.
func refEnd(ref *syntax.TypeRef) syntax.Pos {
	end := ref.P
	var visit func(r *syntax.TypeRef)
	later := func(p syntax.Pos) {
		if before(end, p) {
			end = p
		}
	}
	visit = func(r *syntax.TypeRef) {
		if r == nil {
			return
		}
		name := r.Name
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			name = name[i+1:]
		}
		p := r.P
		if n := len(r.Parts); n > 0 {
			p = r.Parts[n-1]
		}
		later(syntax.Pos{Line: p.Line, Col: p.Col + len(name)})
		if r.Quest.Line > 0 {
			later(syntax.Pos{Line: r.Quest.Line, Col: r.Quest.Col + 1})
		}
		for _, a := range r.Args {
			if a != nil {
				visit(a.Type)
			}
		}
		for _, q := range r.Params {
			visit(q)
		}
		for _, q := range r.Contexts {
			visit(q)
		}
		visit(r.Ret)
		visit(r.Recv)
		visit(r.Outer)
		visit(r.And)
	}
	visit(ref)
	return end
}

// typeRanges adds to rs the ranges of the types among refs, and of those
// in them, whose @Suppress names diagnostics: each the type as written.
func typeRanges(rs []suppressRange, refs ...*syntax.TypeRef) []suppressRange {
	for _, ref := range refs {
		if ref == nil || ref.Known != nil {
			continue
		}
		if len(ref.Annotations) > 0 {
			rs = annotationsRange(rs, ref.Annotations, ref.P, refEnd(ref))
		}
		for _, a := range ref.Args {
			if a != nil {
				rs = typeRanges(rs, a.Type)
			}
		}
		rs = typeRanges(rs, ref.Params...)
		rs = typeRanges(rs, ref.Contexts...)
		rs = typeRanges(rs, ref.Ret, ref.Recv, ref.Outer, ref.And)
	}
	return rs
}

// paramTypeRanges is typeRanges of the types of parameters ps.
func paramTypeRanges(rs []suppressRange, ps []*syntax.Param) []suppressRange {
	for _, p := range ps {
		if p != nil {
			rs = typeRanges(rs, p.Type)
		}
	}
	return rs
}

// boundRanges is typeRanges of the bounds of type parameters tps.
func boundRanges(rs []suppressRange, tps []*syntax.TypeParam) []suppressRange {
	for _, tp := range tps {
		rs = typeRanges(rs, tp.Bounds...)
	}
	return rs
}

// headerTypeRanges adds to rs the ranges of the annotated types of the
// signature of declaration d, not of its members: as kotlinc, a
// @Suppress on a type suppresses in the type.
func headerTypeRanges(d syntax.Decl, rs []suppressRange) []suppressRange {
	switch d := d.(type) {
	case *syntax.FunDecl:
		if d == nil {
			return rs
		}
		rs = boundRanges(rs, d.TypeParams)
		rs = typeRanges(rs, d.Recv, d.Ret)
		rs = paramTypeRanges(rs, d.Params)
	case *syntax.PropDecl:
		rs = boundRanges(rs, d.TypeParams)
		rs = typeRanges(rs, d.Recv, d.Type)
		rs = headerTypeRanges(d.Getter, rs)
		rs = headerTypeRanges(d.Setter, rs)
	case *syntax.TypeAliasDecl:
		rs = boundRanges(rs, d.TypeParams)
		rs = typeRanges(rs, d.Type)
	case *syntax.ClassDecl:
		rs = boundRanges(rs, d.TypeParams)
		for _, p := range d.CtorParams {
			rs = typeRanges(rs, p.Type)
		}
		for _, s := range d.Supers {
			rs = typeRanges(rs, s.Type)
		}
	case *syntax.SecondaryCtor:
		rs = paramTypeRanges(rs, d.Params)
	}
	return rs
}

// suppressRanges adds the ranges of declaration d and its members to rs.
func suppressRanges(d syntax.Decl, rs []suppressRange) []suppressRange {
	rs = headerTypeRanges(d, rs)
	switch d := d.(type) {
	case *syntax.FunDecl:
		rs = funRanges(rs, d)
	case *syntax.PropDecl:
		end := syntax.Pos{}
		for _, a := range []*syntax.FunDecl{d.Getter, d.Setter} {
			if a != nil && before(end, a.End) {
				end = a.End
			}
		}
		if d.Init != nil {
			if e := nodeEnd(d.Init); before(end, e) {
				end = e
			}
		}
		rs = annotationsRange(rs, d.Annotations, d.P, end)
		rs = typeParamRanges(rs, d.TypeParams)
		rs = funRanges(rs, d.Getter)
		rs = funRanges(rs, d.Setter)
	case *syntax.ClassDecl:
		// Without a body, to the end of the supertypes: the superclass's
		// constructor call's arguments may go on to further lines.
		end := d.End
		for _, s := range d.Supers {
			var last any = s.Type
			if s.Call != nil {
				last = s.Call
			} else if s.Delegate != nil {
				last = s.Delegate
			}
			if e := (syntax.Pos{Line: nodeEnd(last).Line, Col: 1 << 30}); before(end, e) {
				end = e
			}
		}
		rs = annotationsRange(rs, d.Annotations, d.P, end)
		rs = typeParamRanges(rs, d.TypeParams)
		if as := d.CtorMods.Annotations; len(as) > 0 {
			// The primary constructor's: its parameters.
			end := syntax.Pos{Line: as[len(as)-1].P.Line, Col: 1 << 30}
			if n := len(d.CtorParams); n > 0 && before(end, d.CtorParams[n-1].P) {
				end = syntax.Pos{Line: d.CtorParams[n-1].P.Line, Col: 1 << 30}
			}
			rs = annotationsRange(rs, as, as[0].P, end)
		}
		for _, p := range d.CtorParams {
			rs = paramRanges(rs, []*syntax.Param{&p.Param})
			end := syntax.Pos{Line: p.P.Line, Col: 1 << 30}
			if p.Default != nil {
				end = nodeEnd(p.Default)
			}
			rs = annotationsRange(rs, p.Modifiers.Annotations, p.P, end)
		}
		for _, m := range d.Members {
			rs = suppressRanges(m, rs)
		}
		for _, e := range d.Entries {
			end := syntax.Pos{Line: e.P.Line, Col: 1 << 30}
			if e.Body != nil && before(end, e.Body.End) {
				end = e.Body.End
			}
			rs = annotationsRange(rs, e.Annotations, e.P, end)
			if e.Body != nil {
				rs = suppressRanges(e.Body, rs)
			}
		}
	case *syntax.SecondaryCtor:
		end := syntax.Pos{Line: d.P.Line, Col: 1 << 30}
		// Without a body, to the end of the parameters or of the call of
		// this(...) or super(...), which may go on to further lines.
		var last any
		if n := len(d.Params); n > 0 {
			last = d.Params[n-1]
		}
		if d.Delegation != nil {
			last = d.Delegation
		}
		if last != nil {
			if e := (syntax.Pos{Line: nodeEnd(last).Line, Col: 1 << 30}); before(end, e) {
				end = e
			}
		}
		if d.Body != nil {
			end = nodeEnd(d.Body)
		}
		rs = annotationsRange(rs, d.Annotations, d.P, end)
		rs = paramRanges(rs, d.Params)
	case *syntax.TypeAliasDecl:
		end := syntax.Pos{Line: d.P.Line, Col: 1 << 30}
		if d.Type != nil {
			if e := (syntax.Pos{Line: refEnd(d.Type).Line, Col: 1 << 30}); before(end, e) {
				end = e
			}
		}
		rs = annotationsRange(rs, d.Annotations, d.P, end)
	}
	return rs
}

// codeSuppressRanges adds to rs the ranges of the local declarations,
// statements and expressions annotated @Suppress in the file's code.
func (c *Checker) codeSuppressRanges(rs []suppressRange) []suppressRange {
	walkCode(c.file.Decls, func(n any) bool {
		switch n := n.(type) {
		case *syntax.LocalFun:
			rs = annotationsRange(rs, n.Decl.Annotations, n.Decl.P, nodeEnd(n))
			rs = paramRanges(rs, n.Decl.Params)
			rs = headerTypeRanges(n.Decl, rs)
		case *syntax.LocalClass:
			end := nodeEnd(n)
			rs = annotationsRange(rs, n.Annotations, n.Decl.P, end)
			rs = annotationsRange(rs, n.Decl.Annotations, n.Decl.P, end)
			rs = headerTypeRanges(n.Decl, rs)
			for _, m := range n.Decl.Members {
				rs = suppressRanges(m, rs)
			}
		case *syntax.ObjectExpr:
			rs = headerTypeRanges(n.Decl, rs)
			for _, m := range n.Decl.Members {
				rs = suppressRanges(m, rs)
			}
		case *syntax.VarStmt:
			rs = typeRanges(rs, n.Type)
		case *syntax.Lambda:
			for _, p := range n.Params {
				if len(p.Annotations) > 0 {
					rs = annotationsRange(rs, p.Annotations, p.P, syntax.Pos{Line: p.P.Line, Col: 1 << 30})
				}
				rs = typeRanges(rs, p.Type)
			}
		}
		if as, ok := c.file.Annotated[n]; ok {
			rs = annotationsRange(rs, as, nodePos(n), nodeEnd(n))
		}
		return true
	})
	return rs
}

// suppressStrings returns the strings that the @Suppress annotations
// among anns name.
func suppressStrings(anns []syntax.Annotation) []suppressName {
	var ns []suppressName
	for i := range anns {
		a := &anns[i]
		// An accessor's annotations are the property's, with a get or
		// set target.
		if !a.Is("Suppress") {
			continue
		}
		for _, arg := range a.Args {
			// @Suppress(DIAG) of a const val DIAG = "...".
			if t, ok := singleToken(arg.Toks); ok && t.Kind == syntax.IDENT {
				ns = append(ns, suppressName{t.Text, t.Pos, true})
				continue
			}
			// "DEPR" + "ECATION" is a constant too.
			var cur *suppressName
			plus := false
			for _, t := range arg.Toks {
				if t.Kind == syntax.STRING {
					if lit, ok := literalString(t); ok {
						if cur != nil && plus {
							cur.name += lit
						} else {
							ns = append(ns, suppressName{name: lit, p: t.Pos})
							cur = &ns[len(ns)-1]
						}
						plus = false
						continue
					}
				}
				plus = cur != nil && t.Kind == syntax.PLUS
				if !plus && t.Kind != syntax.NL {
					cur = nil
				}
			}
		}
	}
	return ns
}

// singleToken returns the only token of toks but newlines, if it has
// one.
func singleToken(toks []syntax.Token) (syntax.Token, bool) {
	var one syntax.Token
	n := 0
	for _, t := range toks {
		if t.Kind != syntax.NL {
			one = t
			n++
		}
	}
	return one, n == 1
}

// resolveSuppressRefs gives the names of constants that the @Suppress
// of rs name their values: those of the file's top-level const vals
// initialized with a String, which kotlinc evaluates. It leaves others
// naming nothing.
func (c *Checker) resolveSuppressRefs(rs []suppressRange) {
	for _, r := range rs {
		for i := range r.names {
			if n := &r.names[i]; n.ref {
				n.name, _ = c.fileConstString(n.name)
				n.ref = false
			}
		}
	}
}

// fileConstString returns the value of the file's top-level const val
// name, if it is initialized with a constant String.
func (c *Checker) fileConstString(name string) (string, bool) {
	for _, d := range c.file.Decls {
		if pd, ok := d.(*syntax.PropDecl); ok && pd.Const && pd.Recv == nil && pd.Name == name && pd.Init != nil {
			return constString(pd.Init, 0)
		}
	}
	return "", false
}

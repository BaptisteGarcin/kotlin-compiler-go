package check

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/codegen"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// K2 warns of an actual declaration that lacks an annotation of the
// expect one it matches, or has it with other arguments
// (ACTUAL_ANNOTATIONS_NOT_MATCH_EXPECT): on the declaration, its type
// parameters, parameters, accessors and the annotated types of its
// signature, and for a class its supertypes and the members that it, or a
// typealias's class, has for the expect class's without declaring them
// actual. It reports the first difference of each actual declaration, at
// its actual modifier, or at an accessor that lacks one of the expect
// accessor's; a member that isn't declared actual is reported on its class
// or typealias. A few annotations, as @Deprecated and @OptIn, aren't
// compared, and an annotation whose arguments can't be compared is the
// same as any other of its class.

// skippedExpectAnnotations are the annotations K2 doesn't compare, by the
// last part of their class's name, in kotlin's packages
// (AbstractExpectActualAnnotationMatchChecker.SKIPPED_CLASS_IDS).
var skippedExpectAnnotations = map[string]bool{
	"Deprecated": true, "DeprecatedSinceKotlin": true, "ImplicitlyActualizedByJvmDeclaration": true,
	"OptionalExpectation": true, "RequireKotlin": true, "SinceKotlin": true, "ExpectRefinement": true,
	"Suppress": true, "WasExperimental": true, "EqualityBound": true, "MustUseReturnValues": true,
	"MustUseReturnValue": true, "IgnorableReturnValue": true, "OptIn": true, "SubclassOptInRequired": true,
	"Effects": true,
}

// resolvedAnnotation is an annotation with its class and arguments, as
// expectAnnotations compares them.
type resolvedAnnotation struct {
	a      *syntax.Annotation
	cls    *types.ClassSym
	values []syntax.AnnotationValue
	known  bool        // values are known
	targs  []types.Arg // its explicit type arguments
	c      *Checker    // the checker of its file
}

// annotMatcher compares the annotations of expect declarations, of
// files whose checkers are given with them, and actual ones, of c's file.
type annotMatcher struct {
	c *Checker
}

// expectAnnotations reports the actual declarations of c's file whose
// annotations don't match their expect ones'.
func (c *Checker) expectAnnotations() {
	if len(c.expectPairs) == 0 {
		return
	}
	m := annotMatcher{c}
	// The members that stand for expect ones without being declared
	// actual, by the position of their class's or typealias's name.
	scope := map[syntax.Pos][]expectPair{}
	for _, p := range c.expectPairs {
		if p.a == nil || !isActualDecl(p.a) {
			scope[p.at] = append(scope[p.at], p)
		}
	}
	for _, ps := range scope {
		slices.SortStableFunc(ps, func(x, y expectPair) int { return comparePos(declNamePos(x.e), declNamePos(y.e)) })
	}
	for _, p := range c.expectPairs {
		if p.a == nil || !isActualDecl(p.a) {
			continue
		}
		at := actualModPos(p.a)
		var reason string
		switch e := p.e.(type) {
		case *syntax.ClassDecl:
			switch a := p.a.(type) {
			case *syntax.ClassDecl:
				reason = m.class(p.ec, e, c, a)
			case *syntax.TypeAliasDecl:
				reason = m.alias(p.ec, e, a)
			}
			if reason == "" {
				reason = m.scope(scope[declNamePos(p.a)])
			}
		default:
			var acc syntax.Pos
			reason, acc = m.member(p.ec, p.e, c, p.a)
			if acc.Line > 0 {
				at = acc
			}
		}
		if reason != "" {
			c.warnf(at, "ACTUAL_ANNOTATIONS_NOT_MATCH_EXPECT", "%s.\nAll annotations from expect %s must be present with the same arguments on actual %s, otherwise they might behave incorrectly.",
				reason, declName(p.e), declName(p.a))
		}
	}
}

func comparePos(a, b syntax.Pos) int {
	if a.Line != b.Line {
		return a.Line - b.Line
	}
	return a.Col - b.Col
}

// actualModPos returns the position of declaration d's actual modifier,
// or of its name.
func actualModPos(d syntax.Decl) syntax.Pos {
	if mods := declModifiers(d); mods != nil && mods.ActualP.Line > 0 {
		return mods.ActualP
	}
	return declNamePos(d)
}

func declModifiers(d syntax.Decl) *syntax.Modifiers {
	switch d := d.(type) {
	case *syntax.FunDecl:
		return &d.Modifiers
	case *syntax.PropDecl:
		return &d.Modifiers
	case *syntax.ClassDecl:
		return &d.Modifiers
	case *syntax.TypeAliasDecl:
		return &d.Modifiers
	case *syntax.SecondaryCtor:
		return &d.Modifiers
	}
	return nil
}

// scope returns how the first of ps, the members that stand for an
// expect class's without being declared actual, doesn't match, or "".
func (m annotMatcher) scope(ps []expectPair) string {
	for _, p := range ps {
		var r string
		switch {
		case p.a != nil:
			r, _ = m.member(p.ec, p.e, m.c, p.a)
		case p.sym != nil:
			r = m.symMember(p.ec, p.e, p.sym)
		}
		if r != "" {
			return r
		}
	}
	return ""
}

// symMember compares expect member e, of ec's file, with sym, the
// member of a class that stands for it: as declared, if it is the
// program's, or else the annotations its class file keeps.
func (m annotMatcher) symMember(ec *Checker, e syntax.Decl, sym any) string {
	var decl any
	var descs []string
	switch s := sym.(type) {
	case *types.FunSym:
		decl, descs = s.Decl, s.Annotations
	case *types.VarSym:
		decl, descs = s.Decl, s.Annotations
	}
	switch d := decl.(type) {
	case *syntax.FunDecl:
		r, _ := m.member(ec, e, m.c, d)
		return r
	case *syntax.PropDecl:
		r, _ := m.member(ec, e, m.c, d)
		return r
	case nil:
		mods := declModifiers(e)
		if mods == nil {
			return ""
		}
		return m.classFile(ec.resolveAnnotationsQuietly(mods.Annotations, nil), descs, nil)
	}
	return ""
}

// javaAnalogues are the Java annotations that a Java class has for
// Kotlin's, which K2 maps to them, by the Kotlin one's class.
var javaAnalogues = map[string]string{
	"kotlin/annotation/Target":           "java/lang/annotation/Target",
	"kotlin/annotation/Retention":        "java/lang/annotation/Retention",
	"kotlin/annotation/Repeatable":       "java/lang/annotation/Repeatable",
	"kotlin/annotation/MustBeDocumented": "java/lang/annotation/Documented",
}

// classFile returns how the annotations of es, those of an expect
// declaration, are missing among those that a class file keeps, by their
// descriptors or classes, or "". Those with SOURCE retention aren't.
func (m annotMatcher) classFile(es []resolvedAnnotation, descs []string, classes []*types.ClassSym) string {
	for _, e := range es {
		if e.cls == nil || skippedAnnotation(e.cls) || targetGroup(e.a) != "" {
			continue
		}
		e.cls.Ensure()
		if e.cls.Retention == types.RetentionSource || e.cls.Name == "kotlin/annotation/Retention" || e.cls.Name == "kotlin/annotation/Target" {
			// The class keeps its retention and targets as its own.
			continue
		}
		names := []string{e.cls.Name, javaAnalogues[e.cls.Name]}
		if slices.ContainsFunc(names, func(n string) bool {
			return n != "" && (slices.Contains(descs, "L"+n+";") || slices.ContainsFunc(classes, func(c *types.ClassSym) bool { return c.Name == n }))
		}) {
			continue
		}
		return missingMsg(e)
	}
	return ""
}

// member compares the annotations of expect declaration e, of ec's file,
// and actual one a, of ac's file: a function, a property or a
// constructor. It returns how they differ, or "", and where an actual
// accessor lacks the expect one's.
func (m annotMatcher) member(ec *Checker, e syntax.Decl, ac *Checker, a syntax.Decl) (string, syntax.Pos) {
	emods, amods := declModifiers(e), declModifiers(a)
	if emods == nil || amods == nil {
		return "", syntax.Pos{}
	}
	var owner *types.ClassSym
	switch a := a.(type) {
	case *syntax.FunDecl:
		if a.Sym != nil {
			owner = a.Sym.Owner
		}
	case *syntax.PropDecl:
		if a.Sym != nil {
			owner = a.Sym.Owner
		}
	}
	es := ec.resolveAnnotationsQuietly(emods.Annotations, nil)
	as := ac.resolveAnnotationsQuietly(amods.Annotations, owner)
	for _, g := range []string{"", "get", "set", "field", "param", "setparam", "delegate", "receiver"} {
		if r := m.missing(filterGroup(es, g), filterGroup(as, g)); r != "" {
			var at syntax.Pos
			if pa, ok := a.(*syntax.PropDecl); ok {
				if g == "get" && pa.Getter != nil && !pa.Getter.Generated {
					at = pa.Getter.P
				}
				if g == "set" && pa.Setter != nil && !pa.Setter.Generated {
					at = pa.Setter.P
				}
			}
			return r, at
		}
	}
	switch e := e.(type) {
	case *syntax.FunDecl:
		a, ok := a.(*syntax.FunDecl)
		if !ok {
			return "", syntax.Pos{}
		}
		if r := m.typeParams(ec, e.TypeParams, ac, a.TypeParams); r != "" {
			return r, syntax.Pos{}
		}
		if r := m.params(ec, e.Params, ac, a.Params); r != "" {
			return r, syntax.Pos{}
		}
		if r := m.missing(ec.resolveAnnotationsQuietly(e.RecvAnnotations, nil), ac.resolveAnnotationsQuietly(a.RecvAnnotations, owner)); r != "" {
			return r, syntax.Pos{}
		}
		if r := m.typeRef(ec, e.Recv, ac, a.Recv); r != "" {
			return r, syntax.Pos{}
		}
		return m.typeRef(ec, e.Ret, ac, a.Ret), syntax.Pos{}
	case *syntax.PropDecl:
		a, ok := a.(*syntax.PropDecl)
		if !ok {
			return "", syntax.Pos{}
		}
		if r := m.typeParams(ec, e.TypeParams, ac, a.TypeParams); r != "" {
			return r, syntax.Pos{}
		}
		if r := m.missing(ec.resolveAnnotationsQuietly(e.RecvAnnotations, nil), ac.resolveAnnotationsQuietly(a.RecvAnnotations, owner)); r != "" {
			return r, syntax.Pos{}
		}
		if r := m.typeRef(ec, e.Recv, ac, a.Recv); r != "" {
			return r, syntax.Pos{}
		}
		return m.typeRef(ec, e.Type, ac, a.Type), syntax.Pos{}
	case *syntax.SecondaryCtor:
		if a, ok := a.(*syntax.SecondaryCtor); ok {
			return m.params(ec, e.Params, ac, a.Params), syntax.Pos{}
		}
	}
	return "", syntax.Pos{}
}

// class compares the annotations of expect class e, of ec's file, and
// actual class a, of ac's file: the class's, its type parameters' and
// its supertypes'.
func (m annotMatcher) class(ec *Checker, e *syntax.ClassDecl, ac *Checker, a *syntax.ClassDecl) string {
	es := ec.resolveAnnotationsQuietly(e.Annotations, nil)
	as := ac.resolveAnnotationsQuietly(a.Annotations, a.Sym)
	if r := m.missing(filterGroup(es, ""), filterGroup(as, "")); r != "" {
		return r
	}
	if r := m.typeParams(ec, e.TypeParams, ac, a.TypeParams); r != "" {
		return r
	}
	for _, s := range e.Supers {
		if s.Type == nil || !typeAnnotated(s.Type) {
			continue
		}
		var t types.Type
		ec.quietly(func() { t = ec.resolveType(s.Type) })
		if t.K != types.Class || t.C == nil {
			continue
		}
		for _, as := range a.Supers {
			if as.T.K == types.Class && as.T.C == t.C {
				if r := m.typeRef(ec, s.Type, ac, as.Type); r != "" {
					return r
				}
				break
			}
		}
	}
	return ""
}

// alias compares the annotations of expect class e, of ec's file, and
// those of the class actual typealias a names: its own, its constructors'
// and its nested classes'. Its members that stand for e's are in
// expectPairs.
func (m annotMatcher) alias(ec *Checker, e *syntax.ClassDecl, a *syntax.TypeAliasDecl) string {
	if a.Sym == nil || !a.Sym.Resolved || a.Sym.Type.K != types.Class || a.Sym.Type.C == nil {
		return ""
	}
	target := a.Sym.Type.C
	d, ok := target.Decl.(*syntax.ClassDecl)
	if !ok {
		target.Ensure()
		es := ec.resolveAnnotationsQuietly(e.Annotations, nil)
		if msg := m.classFile(es, nil, target.Annotations); msg != "" {
			return msg
		}
		return m.classFileArgs(es, m.c.classAnnotationValues(target))
	}
	return m.deep(ec, e, d, false)
}

// classAnnotationValues returns the arguments of the annotations of cls,
// a Java class: a Java source's as javasrc computes them, a class file's
// as it holds them.
func (c *Checker) classAnnotationValues(cls *types.ClassSym) []classfile.Annotation {
	if cls.AnnotationValues != nil || cls.Source || c.u.ext == nil || c.u.ext.cp == nil || !c.u.ext.cp.Has(cls.Name) {
		return cls.AnnotationValues
	}
	b, err := c.u.ext.cp.Bytes(cls.Name)
	if err != nil {
		return nil
	}
	a, err := classfile.ParseAnnotated(b)
	if err != nil {
		return nil
	}
	return a.Class
}

// classFileArgs returns how an annotation of es, an expect declaration's,
// has other arguments than the one of its class among as, a Java class's,
// or "". Arguments that aren't known on either side are the same.
func (m annotMatcher) classFileArgs(es []resolvedAnnotation, as []classfile.Annotation) string {
	for _, e := range es {
		if e.cls == nil || skippedAnnotation(e.cls) || targetGroup(e.a) != "" || !e.known {
			continue
		}
		i := slices.IndexFunc(as, func(a classfile.Annotation) bool { return a.Type == "L"+e.cls.Name+";" })
		if i < 0 {
			continue
		}
		ev, ok := valueKeys(e.values)
		if !ok {
			continue
		}
		av, ok := elementPairKeys(as[i].Values)
		if !ok {
			continue
		}
		same := len(ev) == len(av)
		for name, ks := range ev {
			if !slices.Equal(ks, av[name]) {
				same = false
			}
		}
		if !same {
			return fmt.Sprintf("Annotation `%s` has different arguments on actual declaration", renderAnnotation(e.a))
		}
	}
	return ""
}

// elementPairKeys returns the values vs of a class file's annotation by
// name, as valueKeys does a Kotlin one's: an array's by its elements, a
// single value as an array of one, which Java writes for an array too.
func elementPairKeys(vs []classfile.ElementPair) (map[string][]string, bool) {
	out := map[string][]string{}
	for _, v := range vs {
		elems := []classfile.ElementValue{v.Value}
		if v.Value.Tag == '[' {
			elems = v.Value.Elems
		}
		keys := []string{}
		for _, el := range elems {
			k, ok := elementKeys(el)
			if !ok {
				return nil, false
			}
			keys = append(keys, k)
		}
		out[v.Name] = keys
	}
	return out, true
}

// deep compares expect class e with class a of the program, which isn't
// declared actual, and their constructors and nested classes, and, if
// members is set, their other members, by kind, name and number of
// parameters.
func (m annotMatcher) deep(ec *Checker, e, a *syntax.ClassDecl, members bool) string {
	if r := m.class(ec, e, m.c, a); r != "" {
		return r
	}
	ectors := e.Secondaries()
	if p := primaryCtor(e); p != nil {
		ectors = append([]*syntax.SecondaryCtor{p}, ectors...)
	}
	actors := a.Secondaries()
	if p := primaryCtor(a); p != nil {
		actors = append([]*syntax.SecondaryCtor{p}, actors...)
	} else if !a.HasPrimary && len(actors) == 0 {
		actors = []*syntax.SecondaryCtor{{}} // the default constructor
	}
	for _, ec2 := range ectors {
		for _, ac2 := range actors {
			if len(ac2.Params) == len(ec2.Params) {
				if r, _ := m.member(ec, ec2, m.c, ac2); r != "" {
					return r
				}
				break
			}
		}
	}
	as := classMembers(a)
	for k, ems := range classMembers(e) {
		for _, em := range ems {
			if k.kind == 'i' || k.kind != 'c' && !members {
				continue
			}
			for _, am := range as[k] {
				if k.kind == 'c' {
					en, ok1 := em.(*syntax.ClassDecl)
					an, ok2 := am.(*syntax.ClassDecl)
					if ok1 && ok2 {
						if r := m.deep(ec, en, an, true); r != "" {
							return r
						}
					}
					break
				}
				if paramCount(em) == paramCount(am) {
					if r, _ := m.member(ec, em, m.c, am); r != "" {
						return r
					}
					break
				}
			}
		}
	}
	return ""
}

func paramCount(d syntax.Decl) int {
	if f, ok := d.(*syntax.FunDecl); ok {
		return len(f.Params)
	}
	return 0
}

func (m annotMatcher) typeParams(ec *Checker, eps []*syntax.TypeParam, ac *Checker, aps []*syntax.TypeParam) string {
	if len(eps) != len(aps) {
		return ""
	}
	for i, ep := range eps {
		ap := aps[i]
		if r := m.missing(ec.resolveAnnotationsQuietly(ep.Annotations, nil), ac.resolveAnnotationsQuietly(ap.Annotations, nil)); r != "" {
			return r
		}
		if len(ep.Bounds) == len(ap.Bounds) {
			for j, b := range ep.Bounds {
				if r := m.typeRef(ec, b, ac, ap.Bounds[j]); r != "" {
					return r
				}
			}
		}
	}
	return ""
}

func (m annotMatcher) params(ec *Checker, eps []*syntax.Param, ac *Checker, aps []*syntax.Param) string {
	if len(eps) != len(aps) {
		return ""
	}
	for i, ep := range eps {
		ap := aps[i]
		if r := m.missing(ec.resolveAnnotationsQuietly(ep.Annotations, nil), ac.resolveAnnotationsQuietly(ap.Annotations, nil)); r != "" {
			return r
		}
		if r := m.typeRef(ec, ep.Type, ac, ap.Type); r != "" {
			return r
		}
	}
	return ""
}

// typeRef compares the annotations of expect type e and actual type a,
// and of their parts: a's are those of no type if it isn't written.
func (m annotMatcher) typeRef(ec *Checker, e *syntax.TypeRef, ac *Checker, a *syntax.TypeRef) string {
	if e == nil {
		return ""
	}
	var as []resolvedAnnotation
	if a != nil {
		as = ac.resolveAnnotationsQuietly(a.Annotations, nil)
	}
	if r := m.missing(ec.resolveAnnotationsQuietly(e.Annotations, nil), as); r != "" {
		return r
	}
	part := func(e, a *syntax.TypeRef) string {
		if a == nil {
			return m.typeRef(ec, e, ac, nil)
		}
		return m.typeRef(ec, e, ac, a)
	}
	var aArgs, aParams, aContexts []*syntax.TypeRef
	var aRet, aRecv *syntax.TypeRef
	if a != nil {
		for _, ta := range a.Args {
			aArgs = append(aArgs, ta.Type)
		}
		aParams, aContexts, aRet, aRecv = a.Params, a.Contexts, a.Ret, a.Recv
	}
	at := func(ts []*syntax.TypeRef, i, n int) *syntax.TypeRef {
		if len(ts) != n {
			return nil
		}
		return ts[i]
	}
	for i, ta := range e.Args {
		if r := part(ta.Type, at(aArgs, i, len(e.Args))); r != "" {
			return r
		}
	}
	for i, t := range e.Contexts {
		if r := part(t, at(aContexts, i, len(e.Contexts))); r != "" {
			return r
		}
	}
	if r := part(e.Recv, aRecv); r != "" {
		return r
	}
	for i, t := range e.Params {
		if r := part(t, at(aParams, i, len(e.Params))); r != "" {
			return r
		}
	}
	return part(e.Ret, aRet)
}

// typeAnnotated reports whether type t, or a part of it, is annotated.
func typeAnnotated(t *syntax.TypeRef) bool {
	if t == nil {
		return false
	}
	if len(t.Annotations) > 0 || typeAnnotated(t.Recv) || typeAnnotated(t.Ret) {
		return true
	}
	for _, a := range t.Args {
		if typeAnnotated(a.Type) {
			return true
		}
	}
	return slices.ContainsFunc(t.Params, typeAnnotated) || slices.ContainsFunc(t.Contexts, typeAnnotated)
}

// targetGroup returns the use-site target that annotation a applies with,
// as compared: none on a declaration or its property.
func targetGroup(a *syntax.Annotation) string {
	if a.Target == "property" {
		return ""
	}
	return a.Target
}

func filterGroup(as []resolvedAnnotation, g string) []resolvedAnnotation {
	var out []resolvedAnnotation
	for _, a := range as {
		if targetGroup(a.a) == g {
			out = append(out, a)
		}
	}
	return out
}

// skippedAnnotation reports whether K2 doesn't compare annotations of
// class cls: those of skippedExpectAnnotations and opt-in markers.
func skippedAnnotation(cls *types.ClassSym) bool {
	if strings.HasPrefix(cls.Name, "kotlin/") && skippedExpectAnnotations[lastPart(strings.ReplaceAll(cls.Name, "/", "."))] {
		return true
	}
	return optInMarkerClass(cls)
}

// missing returns how an annotation of es, an expect declaration's, isn't
// among as, the actual one's, or "".
func (m annotMatcher) missing(es, as []resolvedAnnotation) string {
	for _, e := range es {
		if e.cls == nil || skippedAnnotation(e.cls) {
			continue
		}
		found, same := false, false
		for _, a := range as {
			if a.cls == nil || a.cls != e.cls && a.cls.Name != e.cls.Name {
				continue
			}
			found = true
			if sameAnnotation(e, a) {
				same = true
				break
			}
		}
		if !found {
			return missingMsg(e)
		}
		if !same {
			return fmt.Sprintf("Annotation `%s` has different arguments on actual declaration", renderAnnotation(e.a))
		}
	}
	return ""
}

func missingMsg(e resolvedAnnotation) string {
	return fmt.Sprintf("Annotation `%s` is missing on actual declaration", renderAnnotation(e.a))
}

// renderAnnotation renders annotation a as written.
func renderAnnotation(a *syntax.Annotation) string {
	var b strings.Builder
	b.WriteString("@" + a.Name)
	if len(a.Args) > 0 {
		b.WriteByte('(')
		for i, arg := range a.Args {
			if i > 0 {
				b.WriteString(", ")
			}
			if arg.Name != "" {
				b.WriteString(arg.Name + " = ")
			}
			for _, t := range arg.Toks {
				b.WriteString(t.Text)
			}
		}
		b.WriteByte(')')
	}
	return b.String()
}

// sameAnnotation reports whether annotations e and a, of the same class,
// have the same type arguments and arguments, as far as they are known.
// The targets of a @Target need only include e's.
func sameAnnotation(e, a resolvedAnnotation) bool {
	if len(e.targs) > 0 && len(e.targs) == len(a.targs) {
		for i, t := range e.targs {
			if argKey(t) != argKey(a.targs[i]) {
				return false
			}
		}
	}
	if !e.known || !a.known {
		return true
	}
	if e.cls.Name == "kotlin/annotation/Target" {
		ev, ek := valueKeys(e.values)
		av, ak := valueKeys(a.values)
		if !ek || !ak {
			return true
		}
		for _, k := range ev["allowedTargets"] {
			if !slices.Contains(av["allowedTargets"], k) {
				return false
			}
		}
		return true
	}
	return sameValues(e.c, e.values, a.c, a.values)
}

// sameValues reports whether the arguments evs, of an annotation of ec's
// file, and avs, of the same class's, of ac's file, are the same, as far
// as they are known: an argument given to one only isn't.
func sameValues(ec *Checker, evs []syntax.AnnotationValue, ac *Checker, avs []syntax.AnnotationValue) bool {
	given := func(vs []syntax.AnnotationValue) map[string][]syntax.AnnotationElem {
		m := map[string][]syntax.AnnotationElem{}
		for _, v := range vs {
			if !v.Omitted {
				m[v.Name] = v.Elems
			}
		}
		return m
	}
	em, am := given(evs), given(avs)
	if len(em) != len(am) {
		return false
	}
	for name, es := range em {
		as, ok := am[name]
		if !ok || len(es) != len(as) {
			return false
		}
		for i := range es {
			if !sameElem(ec, es[i], ac, as[i]) {
				return false
			}
		}
	}
	return true
}

// sameElem reports whether annotation argument elements e, of ec's file,
// and a, of ac's file, are the same, as far as they are known. The type
// arguments of nested annotations are compared if both are written.
func sameElem(ec *Checker, e syntax.AnnotationElem, ac *Checker, a syntax.AnnotationElem) bool {
	if e.Nested != nil || a.Nested != nil {
		en, an := e.Nested, a.Nested
		if en == nil || an == nil || en.Class == nil || an.Class == nil {
			return true
		}
		if en.Class.Name != an.Class.Name {
			return false
		}
		if len(en.TypeArgs) > 0 && len(en.TypeArgs) == len(an.TypeArgs) {
			ets, ats := ec.typeArgsQuietly(en.TypeArgs), ac.typeArgsQuietly(an.TypeArgs)
			for i := range ets {
				if argKey(ets[i]) != argKey(ats[i]) {
					return false
				}
			}
		}
		return sameValues(ec, en.Values, ac, an.Values)
	}
	ek, eok := elemKey(e)
	ak, aok := elemKey(a)
	return !eok || !aok || ek == ak
}

func argKey(a types.Arg) string {
	if a.V == types.Star {
		return "*"
	}
	return fmt.Sprint(a.V) + " " + a.T.String()
}

// valueKeys returns the values vs by parameter, each element as a key that
// is the same for the same value, or false if one isn't known.
func valueKeys(vs []syntax.AnnotationValue) (map[string][]string, bool) {
	out := map[string][]string{}
	for _, v := range vs {
		if v.Omitted {
			continue
		}
		keys := []string{}
		for _, el := range v.Elems {
			k, ok := elemKey(el)
			if !ok {
				return nil, false
			}
			keys = append(keys, k)
		}
		out[v.Name] = keys
	}
	return out, true
}

// elemKey returns a key of annotation argument element el, not a nested
// annotation, that is the same for the same value, or false if it isn't
// known.
func elemKey(el syntax.AnnotationElem) (string, bool) {
	if el.X == nil {
		return "", false
	}
	if cl, ok := el.X.(*syntax.ClassLit); ok {
		return "class:" + cl.Class.String(), cl.Class.K != types.Invalid
	}
	if v, ok := codegen.RequiredConstValue(el.X); ok {
		return constKey(v)
	}
	t := el.X.Type()
	if t.K == types.Class && t.C != nil {
		switch x := el.X.(type) {
		case *syntax.Ident:
			return "ref:" + t.C.Name + "." + x.Name, true
		case *syntax.Member:
			return "ref:" + t.C.Name + "." + x.Name, true
		}
	}
	return "", false
}

// quietly calls f, which checks code again, without keeping what it
// reports or records.
func (c *Checker) quietly(f func()) {
	nerrs, nwarns, nobjs := len(c.errs), len(c.warns), len(c.argObjects)
	warned := maps.Clone(c.warned)
	// Not by clearing the universe's recorder, which the other files'
	// checkers read at the same time.
	c.quiet++
	defer func() {
		c.errs, c.warns, c.warned, c.argObjects = c.errs[:nerrs], c.warns[:nwarns], warned, c.argObjects[:nobjs]
		c.quiet--
	}()
	f()
}

// typeArgsQuietly resolves type arguments tas.
func (c *Checker) typeArgsQuietly(tas []*syntax.TypeArg) []types.Arg {
	out := make([]types.Arg, len(tas))
	c.quietly(func() {
		for i, ta := range tas {
			if ta.Type == nil || ta.Variance == types.Star {
				out[i] = types.Arg{V: types.Star}
				continue
			}
			out[i] = types.Arg{V: ta.Variance, T: c.resolveType(ta.Type)}
		}
	})
	return out
}

// resolveAnnotationsQuietly returns annotations as, of c's file, of a
// member of class owner (nil at top level), with their classes and
// arguments: as the checker resolved them, or else resolved again, as
// those of matched expect declarations, which aren't the program's.
func (c *Checker) resolveAnnotationsQuietly(as []syntax.Annotation, owner *types.ClassSym) []resolvedAnnotation {
	var out []resolvedAnnotation
	for i := range as {
		a := &as[i]
		if a.Name == "" || a.Implicit {
			continue
		}
		r := resolvedAnnotation{a: a, c: c}
		switch {
		case a.Class != nil:
			r.cls, r.values, r.known = a.Class, a.Values, true
		case a.Source != nil:
			r.cls = a.Source
			if v, ok := c.u.sourceValues.Load(a); ok {
				r.values, r.known = v.([]syntax.AnnotationValue), true
			}
		}
		// A type's annotations have their classes, but not their
		// arguments.
		if r.cls == nil || len(a.Args) > 0 && len(r.values) == 0 {
			r = resolvedAnnotation{a: a, c: c}
			cp := []syntax.Annotation{*a}
			cp[0].Class, cp[0].Source, cp[0].Values = nil, nil, nil
			site := annotSite{kind: siteUnchecked}
			c.quietly(func() {
				c.annotations(cp, owner, site)
				switch {
				case cp[0].Class != nil:
					r.cls, r.values, r.known = cp[0].Class, cp[0].Values, true
				case cp[0].Source != nil:
					r.cls = cp[0].Source
					if v, ok := c.u.sourceValues.Load(&cp[0]); ok {
						r.values, r.known = v.([]syntax.AnnotationValue), true
					}
				default:
					r.cls = c.annotationClassOf(&cp[0], owner, site, false)
				}
			})
		}
		if len(a.TypeArgs) > 0 {
			r.targs = c.typeArgsQuietly(a.TypeArgs)
		}
		out = append(out, r)
	}
	return out
}

package check

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Matching expect declarations with actual ones, as K2's
// FirExpectActualMatchingChecker and IrActualizer do. A declaration
// matches by its kind, name and shape (Mismatch in K2's terms): the
// receiver, the context parameters' and the parameters' types and the
// number of type parameters, compared as written, with a type parameter
// by its index, a qualified name by its last part and an expect class
// whose actual declaration is a typealias by what the alias names. An
// actual declaration that matches no expect one is ACTUAL_WITHOUT_EXPECT;
// one that matches but differs in what K2 checks after (Incompatible),
// as its return type, is EXPECT_ACTUAL_INCOMPATIBLE_*.

// matchKey identifies the expect and actual declarations a declaration
// may match: those of the same kind and name in the same scope.
type matchKey struct {
	scope string // the package, or the classes it is nested in
	kind  byte   // 'f' function, 'p' property, 'c' classifier, 'i' constructor
	name  string
}

// matcher matches the program's expect and actual declarations.
type matcher struct {
	// aliases are the names of the expect classes whose actual
	// declarations are typealiases, by the last part of what they name:
	// a type written as either matches the other.
	aliases map[string]string
	// owner is the checker of the file of each top-level expect
	// declaration.
	owner map[syntax.Decl]*Checker
	// late are the errors K2 reports once it actualizes the IR:
	// AMBIGUOUS_ACTUALS, which missingActuals reports.
	late []lateError
	// eclasses are the expect classes whose members matchClass or
	// matchAlias matches, outermost first.
	eclasses []*syntax.ClassDecl
	// nested are the program's typealiases nested in classes, by their
	// class's and their own names, Outer.A: a type written so is what it
	// expands to, as K2 compares types.
	nested    map[string]*syntax.TypeAliasDecl
	expanding int // the typealiases writeType is expanding
	// tops are the program's top-level typealiases, by their qualified
	// names, and those private to their files by theirs. in is the file
	// that writes the type writeType writes, if it expands them (see
	// same).
	tops map[string]*topAlias
	in   *syntax.File
	// written are the type arguments of the typealias whose right side
	// writeType writes, if it has type parameters.
	written *writtenArgs
	// renamed are the methods memberMatches last counted for an expect
	// function, if one is a built-in member the JVM names otherwise: the
	// Java class's own method of its name, and that one.
	renamed [2]*types.FunSym
}

// topAlias is a top-level typealias, written in file.
type topAlias struct {
	file *syntax.File
	d    *syntax.TypeAliasDecl
}

// writtenArgs are the type arguments, as written, of a typealias, by its
// type parameters' names, and where the type that has them is written: its
// file, the type parameters in scope there, and the arguments of the
// typealias whose right side it is in.
type writtenArgs struct {
	args      map[string]*syntax.TypeArg
	in        *syntax.File
	tps       []*syntax.TypeParam
	outer     *writtenArgs
	expanding int
}

// expectPair is an expect declaration and the actual one it matches,
// which K2 compares further once their statuses and annotations are
// known (expectIgnorability, expectAnnotations): a function, property or
// constructor, or a class and an actual class or typealias.
type expectPair struct {
	ec *Checker    // the checker of e's file
	e  syntax.Decl // the expect declaration
	// eclasses are the expect classes e is a member of, outermost first.
	eclasses []*syntax.ClassDecl
	// a is the actual declaration, or the primary constructor of acls as
	// primaryCtor makes it; nil if sym is the member of an actual class
	// or of a typealias's class that stands for e.
	a    syntax.Decl
	acls *syntax.ClassDecl // the actual class a is a member of
	sym  any               // *types.FunSym or *types.VarSym, if a is nil
	// direct is set if the actual declaration is a member that the actual
	// class declares, or a top-level one: not one it inherits, nor one of
	// a typealias's class.
	direct bool
	at     syntax.Pos // where K2 reports what doesn't match
	owner  string     // the name of the class that declares the actual one
}

// pair records expect declaration e, of ec's file, and the actual one a
// matches, of c's file, a member of class acls (nil at top level).
func (m *matcher) pair(c, ec *Checker, e, a syntax.Decl, acls *syntax.ClassDecl, at syntax.Pos) {
	if ec == nil {
		return
	}
	owner := ""
	if acls != nil {
		owner = acls.Name
	}
	c.expectPairs = append(c.expectPairs, expectPair{ec: ec, e: e, eclasses: slices.Clone(m.eclasses), a: a, acls: acls, direct: true, at: at, owner: owner})
}

// pairSym records expect member e, of ec's file, and sym, the member of
// an actual class or a typealias's class that stands for it, reported at
// at, of c's file.
func (m *matcher) pairSym(c, ec *Checker, e syntax.Decl, sym any, at syntax.Pos) {
	if ec == nil || sym == nil {
		return
	}
	var cls *types.ClassSym
	switch s := sym.(type) {
	case *types.FunSym:
		cls = s.Owner
	case *types.VarSym:
		cls = s.Owner
	}
	owner := ""
	if cls != nil {
		owner = lastPart(strings.NewReplacer("/", ".", "$", ".").Replace(cls.Name))
	}
	c.expectPairs = append(c.expectPairs, expectPair{ec: ec, e: e, eclasses: slices.Clone(m.eclasses), sym: sym, at: at, owner: owner})
}

// lateError is an error that K2 reports once it actualizes the IR, after
// its frontend found none.
type lateError struct {
	c         *Checker
	p         syntax.Pos
	name, msg string
}

// fragmentIndex returns, for each checker, the index of its file's
// fragment among fragments, -1 if there are none, and which fragments are
// common: refined by another.
func fragmentIndex(checkers []*Checker, fragments []Fragment) ([]int, map[int]bool) {
	of := make([]int, len(checkers))
	common := map[int]bool{}
	for i := range of {
		of[i] = -1
	}
	if len(fragments) == 0 {
		return of, common
	}
	byPath := map[string]int{}
	rest := -1
	for k, f := range fragments {
		for _, p := range f.Paths {
			byPath[p] = k
		}
		if f.Rest {
			rest = k
		}
		for _, r := range f.Refines {
			for j, g := range fragments {
				if g.Name == r {
					common[j] = true
				}
			}
		}
	}
	for i, c := range checkers {
		k, ok := byPath[filepath.Clean(c.file.Path)]
		if !ok {
			if abs, err := filepath.Abs(c.file.Path); err == nil {
				k, ok = byPath[abs]
			}
		}
		if !ok {
			k = rest
		}
		of[i] = k
	}
	return of, common
}

// isExpect reports whether top-level or member declaration d is an expect
// one: written so, or a member of an expect class (markExpectMembers).
func isExpect(d syntax.Decl) bool {
	switch d := d.(type) {
	case *syntax.FunDecl:
		return d.Expect
	case *syntax.PropDecl:
		return d.Expect
	case *syntax.ClassDecl:
		return d.Expect
	case *syntax.TypeAliasDecl:
		return d.Expect
	case *syntax.SecondaryCtor:
		return d.Expect
	}
	return false
}

// matchExpects checks the program's actual declarations against its
// expect ones, once their signatures are resolved, and returns the expect
// declarations in common fragments that no actual declaration matches,
// for missingActuals.
func matchExpects(checkers []*Checker, fragments []Fragment) []lateError {
	if len(checkers) == 0 || checkers[0].u.notMultiplatform || !checkers[0].u.matchExpects {
		return nil
	}
	m := &matcher{aliases: map[string]string{}, owner: map[syntax.Decl]*Checker{}, nested: nestedAliases(checkerFiles(checkers)), tops: topAliases(checkerFiles(checkers))}
	type at struct {
		d syntax.Decl
		c *Checker
	}
	expects := map[matchKey][]at{}
	var actuals []at
	seen := map[syntax.Decl]bool{}
	for _, c := range checkers {
		for _, d := range c.file.Expects {
			if !seen[d] {
				seen[d] = true
				if k, ok := topKey(c.file.Package, d); ok {
					expects[k] = append(expects[k], at{d, c})
					m.owner[d] = c
				}
			}
		}
		for _, d := range c.file.Decls {
			if seen[d] {
				continue
			}
			if isExpect(d) {
				seen[d] = true
				if k, ok := topKey(c.file.Package, d); ok {
					expects[k] = append(expects[k], at{d, c})
					m.owner[d] = c
				}
			} else if actual(d) {
				actuals = append(actuals, at{d, c})
				if a, ok := d.(*syntax.TypeAliasDecl); ok && a.Type != nil {
					m.aliases[a.Name] = lastPart(a.Type.Name)
				}
			}
		}
	}
	matched := map[syntax.Decl]bool{}
	for _, a := range actuals {
		k, _ := topKey(a.c.file.Package, a.d)
		var cands []syntax.Decl
		for _, e := range expects[k] {
			cands = append(cands, e.d)
		}
		if e := m.matchOne(a.c, a.d, cands, nil); e != nil {
			matched[e] = true
		}
	}
	of, common := fragmentIndex(checkers, fragments)
	late := m.late
	for _, es := range expects {
		for _, e := range es {
			if matched[e.d] || optionalExpectation(e.d) {
				continue
			}
			if _, ok := e.d.(*syntax.TypeAliasDecl); ok {
				continue // WRONG_MODIFIER_TARGET (checkExpect)
			}
			// Without fragments, the module is its own common one, as
			// kotlinc's -Xmulti-platform has it.
			i := slices.Index(checkers, e.c)
			if (len(fragments) == 0 || i >= 0 && of[i] >= 0 && common[of[i]]) && !(e.c.u.lenient && lenientPlaceholder(e.d)) {
				late = append(late, lateError{e.c, expectPos(e.d), "NO_ACTUAL_FOR_EXPECT", "expected " + declName(e.d) + " has no actual declaration in module for JVM"})
			}
		}
	}
	return late
}

// declName names declaration d in a message: 'name'.
func declName(d syntax.Decl) string {
	switch d := d.(type) {
	case *syntax.FunDecl:
		return "'" + d.Name + "'"
	case *syntax.PropDecl:
		return "'" + d.Name + "'"
	case *syntax.ClassDecl:
		return "'" + d.Name + "'"
	case *syntax.TypeAliasDecl:
		return "'" + d.Name + "'"
	}
	return "declaration"
}

// topKey returns the matchKey of a top-level declaration.
func topKey(pkg string, d syntax.Decl) (matchKey, bool) {
	switch d := d.(type) {
	case *syntax.FunDecl:
		return matchKey{pkg, 'f', d.Name}, true
	case *syntax.PropDecl:
		return matchKey{pkg, 'p', d.Name}, true
	case *syntax.ClassDecl:
		return matchKey{pkg, 'c', d.Name}, true
	case *syntax.TypeAliasDecl:
		return matchKey{pkg, 'c', d.Name}, true
	}
	return matchKey{}, false
}

// namePos returns the position of declaration d's name, where kotlinc
// reports its expect and actual errors.
func declNamePos(d syntax.Decl) syntax.Pos {
	switch d := d.(type) {
	case *syntax.FunDecl:
		if d.NameP.Line > 0 {
			return d.NameP
		}
		return d.P
	case *syntax.PropDecl:
		if d.NameP.Line > 0 {
			return d.NameP
		}
		return d.P
	case *syntax.ClassDecl:
		if d.NameP.Line > 0 {
			return d.NameP
		}
		return d.P
	case *syntax.TypeAliasDecl:
		return d.P
	case *syntax.SecondaryCtor:
		return d.P
	}
	return syntax.Pos{}
}

// matchOne matches actual declaration a, of c's file, with those of cands,
// the expect declarations of its kind and name, and reports what doesn't
// match. tps are the type parameters of the classes it is a member of. It
// returns the expect declaration it matches, or nil.
func (m *matcher) matchOne(c *Checker, a syntax.Decl, cands []syntax.Decl, tps []*syntax.TypeParam) syntax.Decl {
	if len(cands) == 0 {
		c.errorf(declNamePos(a), "ACTUAL_WITHOUT_EXPECT", "%s has no corresponding 'expect' declaration", declDesc(a))
		return nil
	}
	switch a := a.(type) {
	case *syntax.ClassDecl:
		e, ok := cands[0].(*syntax.ClassDecl)
		if !ok {
			return cands[0]
		}
		m.pair(c, m.owner[e], e, a, nil, actualPos(a))
		m.matchClass(c, m.owner[e], e, a, false, nil, nil)
		return e
	case *syntax.TypeAliasDecl:
		if e, ok := cands[0].(*syntax.ClassDecl); ok {
			m.pair(c, m.owner[e], e, a, nil, actualPos(a))
			m.matchAlias(c, m.owner[e], e, a)
		}
		return cands[0]
	}
	for _, e := range cands {
		if m.same(c.file, m.owner[e].file, func(expect bool) string {
			if expect {
				return m.shape(e, tps)
			}
			return m.shape(a, tps)
		}) {
			m.compatible(c, m.owner[e], e, a, tps, tps)
			m.pair(c, m.owner[e], e, a, nil, actualPos(a))
			return e
		}
	}
	c.errorf(declNamePos(a), "ACTUAL_WITHOUT_EXPECT", "%s has no corresponding 'expect' declaration", declDesc(a))
	return nil
}

// actualPos returns where K2 reports how actual declaration d doesn't
// match its expect one: its name, or a constructor's actual modifier.
func actualPos(d syntax.Decl) syntax.Pos {
	if s, ok := d.(*syntax.SecondaryCtor); ok && s.ActualP.Line > 0 {
		return s.ActualP
	}
	return declNamePos(d)
}

// declDesc describes declaration d in a message.
func declDesc(d syntax.Decl) string {
	switch d := d.(type) {
	case *syntax.FunDecl:
		return "actual function '" + d.Name + "'"
	case *syntax.PropDecl:
		return "actual property '" + d.Name + "'"
	case *syntax.ClassDecl:
		return "actual class '" + d.Name + "'"
	case *syntax.TypeAliasDecl:
		return "actual typealias '" + d.Name + "'"
	case *syntax.SecondaryCtor:
		return "actual constructor"
	}
	return "actual declaration"
}

// shape returns what a callable must have in common with an expect
// declaration to match it: K2's Mismatch kinds.
func (m *matcher) shape(d syntax.Decl, outer []*syntax.TypeParam) string {
	var b strings.Builder
	switch d := d.(type) {
	case *syntax.FunDecl:
		tps := append(slices.Clip(outer), d.TypeParams...)
		b.WriteString(strconv.Itoa(len(d.TypeParams)))
		m.writeShape(&b, tps, d.Modifiers, d.Recv, d.CompanionRecv, d.Params)
	case *syntax.PropDecl:
		tps := append(slices.Clip(outer), d.TypeParams...)
		b.WriteString(strconv.Itoa(len(d.TypeParams)))
		m.writeShape(&b, tps, d.Modifiers, d.Recv, d.CompanionRecv, nil)
	case *syntax.SecondaryCtor:
		m.writeShape(&b, outer, syntax.Modifiers{}, nil, nil, d.Params)
	}
	return b.String()
}

func (m *matcher) writeShape(b *strings.Builder, tps []*syntax.TypeParam, mods syntax.Modifiers, recv, companionRecv *syntax.TypeRef, ps []*syntax.Param) {
	b.WriteString("[")
	for _, p := range mods.Contexts {
		m.writeType(b, tps, p.Type)
		b.WriteByte(',')
	}
	b.WriteString("]")
	if mods.Companion && companionRecv == nil {
		companionRecv = recv
		recv = nil
	}
	if companionRecv != nil {
		b.WriteString("companion ")
		m.writeType(b, tps, companionRecv)
	}
	b.WriteByte('(')
	m.writeType(b, tps, recv)
	for _, p := range ps {
		b.WriteByte(',')
		if p.Vararg {
			b.WriteString("...")
		}
		m.writeType(b, tps, p.Type)
	}
	b.WriteByte(')')
}

// typeString returns type t as matching compares it.
func (m *matcher) typeString(tps []*syntax.TypeParam, t *syntax.TypeRef) string {
	var b strings.Builder
	m.writeType(&b, tps, t)
	return b.String()
}

// writeType writes type t as matching compares it: a function type as
// the types of all its parameters, context parameters and receiver
// included, as K2's types are.
func (m *matcher) writeType(b *strings.Builder, tps []*syntax.TypeParam, t *syntax.TypeRef) {
	if t == nil {
		return
	}
	if t.Ret != nil {
		if t.Suspend {
			b.WriteString("suspend ")
		}
		b.WriteByte('(')
		for _, p := range t.Contexts {
			m.writeType(b, tps, p)
			b.WriteByte(',')
		}
		if t.Recv != nil {
			m.writeType(b, tps, t.Recv)
			b.WriteByte(',')
		}
		for _, p := range t.Params {
			m.writeType(b, tps, p)
			b.WriteByte(',')
		}
		b.WriteString(")->")
		m.writeType(b, tps, t.Ret)
		if t.Nullable {
			b.WriteByte('?')
		}
		return
	}
	if env := m.written; env != nil {
		if a, ok := env.args[t.Name]; ok {
			// The argument, where it is written.
			saved, in, n := env, m.in, m.expanding
			m.written, m.in, m.expanding = env.outer, env.in, env.expanding
			if a.Type == nil {
				b.WriteByte('*')
			}
			m.writeType(b, env.tps, nullableRef(a.Type, t.Nullable))
			m.written, m.in, m.expanding = saved, in, n
			return
		}
	}
	param := slices.IndexFunc(tps, func(tp *syntax.TypeParam) bool { return tp.Name == t.Name })
	if x := m.topAlias(t); x != nil && param < 0 && m.expanding < 8 {
		m.expandAlias(b, tps, t, x.d, x.file, nil)
		return
	}
	if x := m.nestedAlias(t); x != nil && m.expanding < 8 {
		m.expandAlias(b, tps, t, x, m.in, tps)
		return
	}
	name := lastPart(t.Name)
	if param >= 0 {
		name = "#" + strconv.Itoa(param)
	} else if a, ok := m.aliases[name]; ok {
		name = a
	}
	b.WriteString(name)
	if t.Args != nil {
		b.WriteByte('<')
		for _, a := range t.Args {
			if a.Type == nil {
				b.WriteByte('*')
			}
			m.writeType(b, tps, a.Type)
			b.WriteByte(',')
		}
		b.WriteByte('>')
	}
	if t.Nullable {
		b.WriteByte('?')
	}
}

// expandAlias writes what type t, written where the type parameters tps
// are, expands to: the right side of typealias d in file, where the type
// parameters dtps are too, with t's type arguments.
func (m *matcher) expandAlias(b *strings.Builder, tps []*syntax.TypeParam, t *syntax.TypeRef, d *syntax.TypeAliasDecl, file *syntax.File, dtps []*syntax.TypeParam) {
	in, args := m.in, m.written
	env := &writtenArgs{in: in, tps: tps, outer: args, expanding: m.expanding}
	if len(d.TypeParams) > 0 {
		env.args = map[string]*syntax.TypeArg{}
		for i, tp := range d.TypeParams {
			env.args[tp.Name] = t.Args[i]
		}
	}
	m.expanding++
	m.in, m.written = file, env
	m.writeType(b, dtps, nullableRef(d.Type, t.Nullable))
	m.in, m.written = in, args
	m.expanding--
}

// nullableRef returns t, or t? if nullable is set.
func nullableRef(t *syntax.TypeRef, nullable bool) *syntax.TypeRef {
	if t == nil || !nullable || t.Nullable {
		return t
	}
	y := *t
	y.Nullable = true
	return &y
}

func lastPart(name string) string { return name[strings.LastIndexByte(name, '.')+1:] }

// compatible reports what K2 checks of expect declaration e and actual
// declaration a once they match: their return types, and the names of
// their context parameters. c and ec are the checkers of their files.
func (m *matcher) compatible(c, ec *Checker, e, a syntax.Decl, eouter, aouter []*syntax.TypeParam) {
	var et, at *syntax.TypeRef
	var em, am syntax.Modifiers
	var etps, atps []*syntax.TypeParam
	switch e := e.(type) {
	case *syntax.FunDecl:
		a := a.(*syntax.FunDecl)
		et, at, em, am, etps, atps = e.Ret, a.Ret, e.Modifiers, a.Modifiers, e.TypeParams, a.TypeParams
		if et == nil && e.Body == nil && e.ExprBody == nil {
			et = &syntax.TypeRef{Name: "Unit"}
		}
		if at == nil && a.Body != nil {
			at = &syntax.TypeRef{Name: "Unit"}
		}
	case *syntax.PropDecl:
		a := a.(*syntax.PropDecl)
		et, at, em, am, etps, atps = e.Type, a.Type, e.Modifiers, a.Modifiers, e.TypeParams, a.TypeParams
		if e.Mutable != a.Mutable {
			c.errorf(declNamePos(a), "EXPECT_ACTUAL_INCOMPATIBLE_PROPERTY_KIND", "actual property '%s' is %s, but its expected declaration is %s", a.Name, valVar(a.Mutable), valVar(e.Mutable))
			return
		}
	default:
		return
	}
	if et != nil && at == nil && len(etps) == 0 && len(eouter) == 0 {
		if ec := m.owner[e]; ec != nil {
			c.inferredActuals = append(c.inferredActuals, inferredActual{ec, e, et, a}) // see inferredActualTypes
		}
	}
	if et != nil && at != nil && !m.same(c.file, ec.file, func(expect bool) string {
		if expect {
			return m.typeString(append(slices.Clip(eouter), etps...), et)
		}
		return m.typeString(append(slices.Clip(aouter), atps...), at)
	}) {
		c.errorf(declNamePos(a), "EXPECT_ACTUAL_INCOMPATIBLE_RETURN_TYPE", "the return type of %s is different from its expected declaration's", declDesc(a))
		return
	}
	for i, p := range em.Contexts {
		if i < len(am.Contexts) && p.Name != am.Contexts[i].Name {
			c.errorf(declNamePos(a), "EXPECT_ACTUAL_INCOMPATIBLE_CONTEXT_PARAMETER_NAMES", "the context parameter names of %s are different from its expected declaration's", declDesc(a))
			return
		}
	}
}

func valVar(mutable bool) string {
	if mutable {
		return "var"
	}
	return "val"
}

// memberScope are the members of a class that match by kind and name:
// those of its body, and those of its companion block, apart.
type memberScope map[matchKey][]syntax.Decl

func classMembers(d *syntax.ClassDecl) memberScope {
	s := memberScope{}
	add := func(scope string, m syntax.Decl) {
		switch m := m.(type) {
		case *syntax.FunDecl:
			s[matchKey{scope, 'f', m.Name}] = append(s[matchKey{scope, 'f', m.Name}], m)
		case *syntax.PropDecl:
			s[matchKey{scope, 'p', m.Name}] = append(s[matchKey{scope, 'p', m.Name}], m)
		case *syntax.ClassDecl:
			s[matchKey{scope, 'c', m.Name}] = append(s[matchKey{scope, 'c', m.Name}], m)
		case *syntax.TypeAliasDecl:
			s[matchKey{scope, 'c', m.Name}] = append(s[matchKey{scope, 'c', m.Name}], m)
		case *syntax.SecondaryCtor:
			s[matchKey{scope, 'i', ""}] = append(s[matchKey{scope, 'i', ""}], m)
		}
	}
	for _, m := range d.Members {
		if b, ok := m.(*syntax.CompanionBlock); ok {
			for _, bm := range b.Members {
				add("companion", bm)
			}
			continue
		}
		add("", m)
	}
	return s
}

// primaryCtor returns class d's primary constructor as a secondary one,
// for matching, or nil if it has none.
func primaryCtor(d *syntax.ClassDecl) *syntax.SecondaryCtor {
	if !d.HasPrimary || d.Expect && !d.WrittenPrimary {
		return nil // an expect class has only the constructors it writes
	}
	return &syntax.SecondaryCtor{Modifiers: d.CtorMods, P: d.P, Params: ctorParams(d.CtorParams)}
}

// matchClass matches the members of actual class a with those of expect
// class e.
func (m *matcher) matchClass(c, ec *Checker, e, a *syntax.ClassDecl, inner bool, eouter, aouter []*syntax.TypeParam) {
	// A final expect class without constructors may be an actual object.
	ctorless := !e.Object && !e.Interface && !e.Enum && !e.Annotation && !e.Open && !e.Abstract && !e.Sealed && !e.WrittenPrimary && len(e.Secondaries()) == 0
	if e.Interface != a.Interface || e.Object != a.Object && !(ctorless && a.Object) || e.Enum != a.Enum || e.Annotation != a.Annotation {
		c.errorf(declNamePos(a), "EXPECT_ACTUAL_INCOMPATIBLE_CLASS_KIND", "actual class '%s' is a different kind of class than its expected declaration", a.Name)
		return
	}
	if !inner {
		eouter, aouter = nil, nil
	}
	tps := append(slices.Clip(eouter), e.TypeParams...)
	atps := append(slices.Clip(aouter), a.TypeParams...)
	if len(e.TypeParams) != len(a.TypeParams) {
		c.errorf(declNamePos(a), "EXPECT_ACTUAL_INCOMPATIBLE_CLASS_TYPE_PARAMETER_COUNT", "actual class '%s' has a different number of type parameters than its expected declaration", a.Name)
		return
	}
	m.eclasses = append(m.eclasses, e)
	defer func() { m.eclasses = m.eclasses[:len(m.eclasses)-1] }()
	es, as := classMembers(e), classMembers(a)
	if p := primaryCtor(e); p != nil {
		es[matchKey{"", 'i', ""}] = append(es[matchKey{"", 'i', ""}], p)
	}
	aprimary := primaryCtor(a)
	if aprimary != nil {
		as[matchKey{"", 'i', ""}] = append(as[matchKey{"", 'i', ""}], aprimary)
	}
	matched := map[syntax.Decl]bool{}
	missing := false
	for k, ems := range es {
		for _, em := range ems {
			if _, ok := em.(*syntax.TypeAliasDecl); ok {
				// An expect class's typealias, which nothing actualizes
				// (EXPECTED_TYPEALIAS).
				missing = true
				continue
			}
			var found syntax.Decl
			if k.kind == 'c' {
				if len(as[k]) > 0 {
					found = as[k][0]
				}
			} else {
				for _, am := range as[k] {
					if m.same(c.file, ec.file, func(expect bool) string {
						if expect {
							return m.shape(em, tps)
						}
						return m.shape(am, atps)
					}) {
						found = am
						break
					}
				}
			}
			if found == nil && k.kind == 'i' && (len(as[k]) == 0 && len(ctorParamsOf(em)) == 0 || e.Annotation) {
				// The actual class's implicit constructor, or one of an
				// annotation class, whose parameters may have defaults.
				continue
			}
			if found == nil {
				if ok, sym := m.inherited(ec, a, k, em, tps); !ok {
					missing = true
				} else {
					m.pairSym(c, ec, em, sym, declNamePos(a))
				}
				continue
			}
			matched[found] = true
			if nested, ok := em.(*syntax.ClassDecl); ok {
				if at, ok := found.(*syntax.TypeAliasDecl); ok && at.Actual {
					c.errorf(declNamePos(at), "EXPECT_ACTUAL_INCOMPATIBLE_NESTED_TYPE_ALIAS", "actual typealias '%s' can't actualize the expected nested class: only a top-level actual typealias can", at.Name)
					continue
				}
				if ac, ok := found.(*syntax.ClassDecl); ok {
					m.pair(c, ec, nested, ac, a, actualPos(ac))
					m.matchClass(c, ec, nested, ac, nested.Inner, tps, atps)
				}
			} else if isActualDecl(found) {
				m.compatible(c, ec, em, found, tps, atps)
				m.pair(c, ec, em, found, a, actualPos(found))
			} else if found == syntax.Decl(aprimary) {
				// The actual class's primary constructor, not marked
				// actual: K2 reports what it doesn't match on the class.
				m.pair(c, ec, em, found, a, declNamePos(a))
			}
		}
	}
	if missing {
		c.errorf(declNamePos(a), "NO_ACTUAL_CLASS_MEMBER_FOR_EXPECTED_CLASS", "actual class '%s' has no corresponding members for expected class members", a.Name)
	}
	for _, ams := range as {
		for _, am := range ams {
			if !matched[am] && isActualDecl(am) {
				c.errorf(declNamePos(am), "ACTUAL_WITHOUT_EXPECT", "%s has no corresponding 'expect' declaration", declDesc(am))
			}
		}
	}
}

func ctorParamsOf(d syntax.Decl) []*syntax.Param {
	if s, ok := d.(*syntax.SecondaryCtor); ok {
		return s.Params
	}
	return nil
}

// isActualDecl reports whether member declaration d is marked actual.
func isActualDecl(d syntax.Decl) bool {
	switch d := d.(type) {
	case *syntax.SecondaryCtor:
		return d.Actual
	}
	return actual(d)
}

// inherited reports whether actual class a has a member that expect
// member em may stand for that it doesn't declare: one it inherits, as
// K2 matches a fake override. ec is the checker of em's file.
func (m *matcher) inherited(ec *Checker, a *syntax.ClassDecl, k matchKey, em syntax.Decl, tps []*syntax.TypeParam) (bool, any) {
	if a.Sym == nil || k.scope != "" {
		return false, nil
	}
	n, sym := m.memberMatches(a.Sym, k, em, tps)
	if n != 1 {
		sym = nil
	}
	return m.found(ec, em, n), sym
}

// found reports whether n members match expect member em, and if more
// than one does, records AMBIGUOUS_ACTUALS on it.
//
// An override that matches a Java class's own method and a built-in
// member the JVM names otherwise, get(int) and CharSequence's charAt,
// which the class implements with a method that isn't final, is
// ACCIDENTAL_OVERRIDE_CLASH_BY_JVM_SIGNATURE in K2, as the actual
// class's own override would be (mixedOverrideClash).
func (m *matcher) found(ec *Checker, em syntax.Decl, n int) bool {
	if n > 1 && ec != nil {
		if plain, special := m.renamedClash(em); special != nil {
			ec.errorf(declNamePos(em), "ACCIDENTAL_OVERRIDE_CLASH_BY_JVM_SIGNATURE", "this function accidentally overrides both '%s' defined in '%s' and a renamed function '%s' defined in '%s' from JVM point of view because of mixed Java/Kotlin hierarchy",
				plain.Name, plain.Owner.DisplayName(), special.Name, special.Owner.DisplayName())
			return true
		}
		m.late = append(m.late, lateError{ec, declNamePos(em), "AMBIGUOUS_ACTUALS", declName(em) + " has several compatible actual declarations"})
	}
	return n > 0
}

// renamedClash returns, for expect override em that memberMatches last
// matched with a Java class's own method and a renamed built-in member,
// that method and the Java class's method that implements the built-in
// one, if it isn't final.
func (m *matcher) renamedClash(em syntax.Decl) (plain, special *types.FunSym) {
	fd, ok := em.(*syntax.FunDecl)
	plain = m.renamed[0]
	if !ok || !fd.Override || plain == nil || m.renamed[1] == nil || plain.Owner == nil {
		return nil, nil
	}
	jvm := m.renamed[1].JVM()
	for _, g := range plain.Owner.Methods[jvm] {
		if !g.Final && !g.Static && len(g.Params) == len(plain.Params) {
			return plain, g
		}
	}
	return nil, nil
}

// memberMatches returns the number of members of class s or its
// supertypes of kind k.kind named k.name that expect member em may stand
// for: those with its number of context parameters and parameters, and
// parameters of its types by their classes' names, counted once for each
// JVM method, in the closest class that has any, with the built-in
// members of its supertypes of another JVM name, and the first of them:
// a *types.FunSym, a *types.VarSym, or nil for a Java field, a library's
// Kotlin property or a class.
func (m *matcher) memberMatches(s *types.ClassSym, k matchKey, em syntax.Decl, tps []*syntax.TypeParam) (int, any) {
	n := 0
	var first any
	seen := map[string]bool{}
	renamedOnly := false
	m.renamed = [2]*types.FunSym{}
	s.Supertypes(func(cs *types.ClassSym) bool {
		switch k.kind {
		case 'f':
			fd := em.(*syntax.FunDecl)
			all := append(slices.Clip(tps), fd.TypeParams...)
			ms := cs.Methods[k.name]
			if renamedOnly {
				ms = nil
			}
			if jvm := renamedBuiltin(cs, k.name); jvm != "" {
				ms = append(slices.Clip(ms), cs.Methods[jvm]...)
			}
			for _, f := range ms {
				if len(f.Params) != len(fd.Params) || len(f.Contexts) != len(fd.Contexts) || f.Ext != (fd.Recv != nil) {
					continue
				}
				desc := f.JVM()
				ok := true
				for i, p := range fd.Params {
					t := f.Params[i].Type
					desc += "," + t.String()
					ok = ok && m.sameClass(all, p.Type, t)
				}
				if ok && !seen[desc] {
					seen[desc] = true
					if n == 0 {
						first = f
					}
					if renamedOnly {
						m.renamed = [2]*types.FunSym{first.(*types.FunSym), f}
					}
					n++
				}
			}
			if n > 0 && !renamedOnly {
				// The closest class's: an override in a subclass
				// stands for what it overrides. A built-in member the
				// JVM names otherwise, CharSequence.get's charAt, is
				// another method all the same, which a Java class's
				// own get(int) doesn't override (renamedBuiltin).
				f, _ := first.(*types.FunSym)
				_, kotlin := cs.Decl.(*syntax.ClassDecl)
				if f == nil || kotlin || cs.FromKotlin || f.JVM() != k.name {
					return false
				}
				renamedOnly = true
			}
		case 'p':
			if n == 0 && cs.Prop(k.name) != nil {
				n, first = 1, cs.Prop(k.name)
			}
			if n == 0 && (cs.JavaFields[k.name] != nil || cs.KProps[k.name] != nil) {
				n = 1
			}
			if n == 0 {
				for _, f := range cs.Methods[types.GetterName(k.name)] {
					if len(f.Params) == 0 {
						n = 1
					}
				}
			}
		case 'c':
			n = 1 // nested classes aren't looked up
		}
		return true
	})
	return n, first
}

// renamedBuiltin returns the JVM name of the member named name that
// Kotlin maps Java class s's method to, if it is another that s's members
// don't list by name: CharSequence's get is charAt. (java.util.List's
// members list remove(int) as removeAt.)
func renamedBuiltin(s *types.ClassSym, name string) string {
	if s.Name == charSequence && name == "get" {
		return "charAt"
	}
	return ""
}

// same reports whether write writes the same for an expect declaration, of
// file ef, as for an actual one, of file af: as they are written, or with
// the top-level typealiases that their files see expanded, as K2 compares
// types: next: Node, for a private typealias Node = LinkedNode, is the
// actual next: LinkedNode.
func (m *matcher) same(af, ef *syntax.File, write func(expect bool) string) bool {
	if write(true) == write(false) {
		return true
	}
	if len(m.tops) == 0 {
		return false
	}
	defer func() { m.in = nil }()
	m.in = ef
	e := write(true)
	m.in = af
	return e == write(false)
}

// checkerFiles returns the checkers' files.
func checkerFiles(checkers []*Checker) []*syntax.File {
	files := make([]*syntax.File, len(checkers))
	for i, c := range checkers {
		files[i] = c.file
	}
	return files
}

// topAliases returns the top-level typealiases of files (matcher.tops).
func topAliases(files []*syntax.File) map[string]*topAlias {
	out := map[string]*topAlias{}
	for _, f := range files {
		for _, d := range f.Decls {
			if a, ok := d.(*syntax.TypeAliasDecl); ok && a.Type != nil && !a.Expect && !a.Actual {
				k := qualify(f.Package, a.Name)
				if a.Visibility == syntax.Private {
					k = f.Path + ":" + a.Name
				}
				out[k] = &topAlias{f, a}
			}
		}
	}
	return out
}

// topAlias returns the top-level typealias that type t names in file
// m.in, with as many type arguments as it has type parameters, or nil.
func (m *matcher) topAlias(t *syntax.TypeRef) *topAlias {
	if m.in == nil {
		return nil
	}
	if x := m.topNamed(t.Name); x != nil && len(x.d.TypeParams) == len(t.Args) {
		return x
	}
	return nil
}

// topNamed returns the top-level typealias that name is in file m.in, or
// nil: one of the file, of an import or of its package.
func (m *matcher) topNamed(name string) *topAlias {
	if x := m.tops[m.in.Path+":"+name]; x != nil {
		return x
	}
	for _, i := range m.in.Imports {
		if !i.Star && (i.Alias == name || i.Alias == "" && lastPart(i.Path) == name) {
			return m.tops[i.Path]
		}
	}
	if x := m.tops[qualify(m.in.Package, name)]; x != nil {
		return x
	}
	for _, i := range m.in.Imports {
		if x := m.tops[i.Path+"."+name]; i.Star && x != nil {
			return x
		}
	}
	return m.tops[name]
}

// nestedAliases returns the typealiases nested in the classes of
// files, by their class's and their own names
// (matcher.nested), nil for a name two of them have.
func nestedAliases(files []*syntax.File) map[string]*syntax.TypeAliasDecl {
	var out map[string]*syntax.TypeAliasDecl
	var walk func(cd *syntax.ClassDecl)
	walk = func(cd *syntax.ClassDecl) {
		for _, d := range cd.Members {
			switch d := d.(type) {
			case *syntax.ClassDecl:
				walk(d)
			case *syntax.TypeAliasDecl:
				if d.Type != nil && !d.Expect && !d.Actual {
					if out == nil {
						out = map[string]*syntax.TypeAliasDecl{}
					}
					// Two classes of a name may both nest one: then
					// neither expands (nil).
					k := cd.Name + "." + d.Name
					if _, ok := out[k]; ok {
						out[k] = nil
					} else {
						out[k] = d
					}
				}
			}
		}
	}
	for _, f := range files {
		for _, d := range f.Decls {
			if cd, ok := d.(*syntax.ClassDecl); ok {
				walk(cd)
			}
		}
	}
	return out
}

// nestedAlias returns the typealias nested in a class (matcher.nested)
// that written type t names by its class, Outer.A, with as many type
// arguments as it has type parameters, or nil.
func (m *matcher) nestedAlias(t *syntax.TypeRef) *syntax.TypeAliasDecl {
	if len(m.nested) == 0 || !strings.Contains(t.Name, ".") {
		return nil
	}
	parts := strings.Split(t.Name, ".")
	d := m.nested[parts[len(parts)-2]+"."+parts[len(parts)-1]]
	if d == nil || len(d.TypeParams) != len(t.Args) || d.Type == t || d.Type.Ret == nil && d.Type.Name == t.Name {
		return nil
	}
	return d
}

// sameClass reports whether written type w, of a declaration with type
// parameters tps, may be type t: their classes' names are the same, or
// either is a type parameter or a function type.
func (m *matcher) sameClass(tps []*syntax.TypeParam, w *syntax.TypeRef, t types.Type) bool {
	if w == nil || w.Ret != nil || t.K == types.TypeParam || t.K == types.TypeVar || t.K == types.Invalid || t.IsFunc() {
		return true
	}
	if slices.ContainsFunc(tps, func(tp *syntax.TypeParam) bool { return tp.Name == w.Name }) {
		return true
	}
	name := lastPart(w.Name)
	if a, ok := m.aliases[name]; ok {
		name = a
	}
	got := t.String()
	if i := strings.IndexAny(got, "<!?"); i >= 0 {
		got = got[:i]
	}
	// A Java collection type is both the read-only and the mutable one.
	return strings.TrimPrefix(lastPart(got), "Mutable") == strings.TrimPrefix(name, "Mutable")
}

// matchAlias matches the members of expect class e with those of the
// class actual typealias a names, once it is resolved: each member needs
// one of its name and number of parameters there.
func (m *matcher) matchAlias(c, ec *Checker, e *syntax.ClassDecl, a *syntax.TypeAliasDecl) {
	if a.Sym == nil || !a.Sym.Resolved || a.Sym.Type.K != types.Class || a.Sym.Type.C == nil {
		return
	}
	target := a.Sym.Type.C
	m.eclasses = append(m.eclasses, e)
	defer func() { m.eclasses = m.eclasses[:len(m.eclasses)-1] }()
	if d, ok := target.Decl.(*syntax.ClassDecl); ok {
		ams := classMembers(d)
		for k, ems := range classMembers(e) {
			if k.kind != 'c' || k.scope != "" {
				continue
			}
			if _, isClass := ems[0].(*syntax.ClassDecl); isClass && len(ams[k]) > 0 {
				if _, isAlias := ams[k][0].(*syntax.TypeAliasDecl); isAlias {
					// A nested class of the expect class, which the
					// typealias's class has a typealias for.
					c.errorf(declNamePos(a), "EXPECT_ACTUAL_INCOMPATIBLE_CLASS_SCOPE", "actual typealias '%s' has a nested typealias for expected nested class '%s'", a.Name, k.name)
					return
				}
			}
		}
	}
	for k, ems := range classMembers(e) {
		if k.scope != "" || k.kind == 'c' || k.kind == 'i' {
			continue
		}
		for _, em := range ems {
			n, sym := m.memberMatches(target, k, em, e.TypeParams)
			if n == 1 {
				m.pairSym(c, ec, em, sym, declNamePos(a))
			}
			if !m.found(ec, em, n) {
				c.errorf(declNamePos(a), "NO_ACTUAL_CLASS_MEMBER_FOR_EXPECTED_CLASS", "actual typealias '%s' has no corresponding members for expected class members", a.Name)
				return
			}
		}
	}
	for k, ems := range classMembers(e) {
		if k.scope != "companion" {
			continue
		}
		for _, em := range ems {
			if !staticMember(target, k, em) {
				c.errorf(declNamePos(a), "NO_ACTUAL_CLASS_MEMBER_FOR_EXPECTED_CLASS", "actual typealias '%s' has no corresponding members for expected class members", a.Name)
				return
			}
		}
	}
}

// missingActuals adds to errs, the program's errors, those K2 reports
// once it actualizes the IR (matchExpects): NO_ACTUAL_FOR_EXPECT for the
// expect declarations of common fragments without an actual one, and
// AMBIGUOUS_ACTUALS, if the program has no other error.
// inferredActualTypes reports EXPECT_ACTUAL_INCOMPATIBLE_RETURN_TYPE on
// the actual declarations of c's file whose types are inferred from their
// bodies, which compatible can't compare as written, once they are.
func (c *Checker) inferredActualTypes() {
	for _, ia := range c.inferredActuals {
		var at types.Type
		switch a := ia.a.(type) {
		case *syntax.FunDecl:
			if a.Sym != nil {
				at = a.Sym.Ret
			}
		case *syntax.PropDecl:
			if a.Sym != nil {
				at = a.Sym.Type
			}
		}
		et := ia.ec.resolveTypeRef(ia.et)
		if et.K == types.Invalid || at.K == types.Invalid || et.HasParams() || at.HasParams() || c.sameType(et, at) {
			continue
		}
		c.errorf(declNamePos(ia.a), "EXPECT_ACTUAL_INCOMPATIBLE_RETURN_TYPE", "the return type of %s is different from its expected declaration's", declDesc(ia.a))
	}
}

// inferredActual is an actual declaration a whose type is inferred, and
// the expect declaration e it matches, of ec's file, whose type is et.
type inferredActual struct {
	ec *Checker
	e  syntax.Decl
	et *syntax.TypeRef
	a  syntax.Decl
}

func missingActuals(late []lateError, errs []*syntax.Error) []*syntax.Error {
	if len(errs) > 0 {
		return errs
	}
	for _, l := range late {
		errs = append(errs, &syntax.Error{File: l.c.file.Path, Pos: l.p, Name: l.name, Msg: l.msg})
	}
	return errs
}

// expectPos returns where kotlinc reports NO_ACTUAL_FOR_EXPECT on d: its
// expect modifier.
func expectPos(d syntax.Decl) syntax.Pos {
	var m *syntax.Modifiers
	switch d := d.(type) {
	case *syntax.FunDecl:
		m = &d.Modifiers
	case *syntax.PropDecl:
		m = &d.Modifiers
	case *syntax.ClassDecl:
		m = &d.Modifiers
	case *syntax.TypeAliasDecl:
		m = &d.Modifiers
	}
	if m != nil && m.ExpectP.Line > 0 {
		return m.ExpectP
	}
	return declNamePos(d)
}

// optionalExpectation reports whether d is an annotation class annotated
// @OptionalExpectation, which needs no actual declaration.
func optionalExpectation(d syntax.Decl) bool {
	cd, ok := d.(*syntax.ClassDecl)
	return ok && cd.Annotation && (cd.Find("", "OptionalExpectation") != nil || cd.Find("", "kotlin.OptionalExpectation") != nil)
}

// staticMember reports whether class s has a static member that member
// em of an expect class's companion block may stand for: a Java class's
// static method or field.
func staticMember(s *types.ClassSym, k matchKey, em syntax.Decl) bool {
	switch k.kind {
	case 'f':
		fd := em.(*syntax.FunDecl)
		for _, f := range s.Statics[k.name] {
			if len(f.Params) == len(fd.Params) && len(fd.Contexts) == 0 {
				return true
			}
		}
	case 'p':
		return s.Fields[k.name] != nil || len(s.Statics[types.GetterName(k.name)]) > 0
	}
	return false
}

// lenientPlaceholder reports whether kotlinc's lenient mode
// (-XXlenient-mode) generates a placeholder for expect declaration d
// without an actual one: not for an enum, annotation or value class, nor
// for a class with a superclass, which it can't construct.
func lenientPlaceholder(d syntax.Decl) bool {
	cd, ok := d.(*syntax.ClassDecl)
	if !ok {
		return true
	}
	return !cd.Enum && !cd.Annotation && !cd.Value && (cd.Interface || cd.Object || len(cd.Supers) == 0)
}

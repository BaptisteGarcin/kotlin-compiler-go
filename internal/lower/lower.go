// Package lower builds kc's AST directly from a psi tree, as the token
// parser in internal/syntax would build it from the same source, and
// records which psi node each AST node came from.
//
// The two front ends must agree: lower_test.go checks that, for every
// file the token parser accepts, lowering its psi tree gives the same AST,
// positions included. The desugarings the parser performs while parsing
// are shared through internal/syntax/build.go.
package lower

import (
	"fmt"
	"sort"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// Provenance maps AST nodes, as pointers, to the psi nodes they were
// lowered from. Nodes that lowering or the checker synthesize, with no
// psi node of their own, have no entry.
type Provenance struct {
	m map[any]psi.NodeID
	// annots are the ANNOTATION_ENTRYs of annotations, by position:
	// syntax.Annotation is a value the AST copies. The checker parses an
	// annotation's arguments from tokens, so the CALL_EXPRESSIONs in them,
	// which may be nested annotations, are here too, by the position of
	// their '(' as a parsed call's.
	annots map[syntax.Pos]psi.NodeID
	// negated are the PREFIX_EXPRESSIONs folded into negative literals:
	// -1 is a literal, which the AST keeps for the INTEGER_CONSTANT.
	negated map[psi.NodeID]*syntax.IntLit
}

// Negated calls fn for each PREFIX_EXPRESSION lowered to a negative
// literal and the literal, in no particular order.
func (p *Provenance) Negated(fn func(prefix psi.NodeID, lit *syntax.IntLit)) {
	if p == nil {
		return
	}
	for id, lit := range p.negated {
		fn(id, lit)
	}
}

// Annotation returns the ANNOTATION_ENTRY of the annotation at p, the
// CALL_EXPRESSION of a nested annotation whose '(' is at p, or 0.
func (p *Provenance) Annotation(at syntax.Pos) psi.NodeID {
	if p == nil {
		return 0
	}
	return p.annots[at]
}

// Node returns the psi node AST node n was lowered from, or 0.
func (p *Provenance) Node(n any) psi.NodeID {
	if p == nil {
		return 0
	}
	return p.m[n]
}

// Len returns the number of AST nodes with a psi node.
func (p *Provenance) Len() int {
	if p == nil {
		return 0
	}
	return len(p.m)
}

// Each calls fn for each AST node and its psi node, in no particular
// order.
func (p *Provenance) Each(fn func(n any, id psi.NodeID)) {
	if p == nil {
		return
	}
	for n, id := range p.m {
		fn(n, id)
	}
}

// WhenSubject is the provenance key of the PROPERTY a when declares
// its subject with, when (val x = e): the AST keeps only its name.
type WhenSubject struct{ When *syntax.When }

type bailout struct{}

type lowerer struct {
	// destructPos are the positions of the names of the destructuring
	// declaration destructuringEntries lowered last.
	destructPos []syntax.Pos
	deadLabels  map[any][]string // see syntax.ResolveReturnLabels
	s           *psi.Snapshot
	src         string
	path        string
	lines       []int // the offsets at which lines start
	prov        map[any]psi.NodeID
	// annots are the annotation entries, by position.
	annots map[syntax.Pos]psi.NodeID
	// importAliases are the paths of the file's imports by their aliases.
	importAliases map[string]string
	// negated are the prefix expressions folded into negative literals.
	negated map[psi.NodeID]*syntax.IntLit

	err   *syntax.Error
	errs  []*syntax.Error
	later []*syntax.Error

	// errorIDs are the ERROR_ELEMENT nodes, in order.
	errorIDs []psi.NodeID

	annotated map[any][]syntax.Annotation
	// propTypeArgs are File.PropTypeArgs.
	propTypeArgs map[syntax.Expr]syntax.Pos
	// propTypeArgLists are File.PropTypeArgLists.
	propTypeArgLists map[syntax.Expr][]*syntax.TypeArg
	// qualTypeArgs are File.QualifierTypeArgs.
	qualTypeArgs map[syntax.Expr]syntax.Pos
	// localAliases are File.LocalTypeAliases.
	localAliases map[syntax.Expr]bool
	// missingOps are File.MissingOperands.
	missingOps map[syntax.Expr]bool
	// illegalSels are File.IllegalSelectors.
	illegalSels map[syntax.Expr]bool
	anonFuns    int

	// hoisted are the ANNOTATED_EXPRESSIONs whose annotations were
	// lowered as their statement's.
	hoisted map[psi.NodeID]bool

	// carry is the companion object name detachName left as a modifier
	// of the next member.
	carry psi.NodeRef

	suppressInvisible, suppressShadowed, suppressDSL bool

	// introducedAt and locals mirror the parser's flags of the same
	// names (see syntax.File.NoIntroducedAt and NoLocals).
	introducedAt, locals bool

	// noTrailing is set while lowering where a brace after an expression
	// isn't a trailing lambda for kc: a delegate in a class header.
	noTrailing bool

	// recovering is set by FileRecovering: an error in a statement of a
	// block drops only that statement (see stmts).
	recovering bool
	// lost is what recovery left out of the file, and lostTops the
	// declarations of lost.Bodies (see lose).
	lost     syntax.Lost
	lostTops map[psi.NodeID]bool
	// signatures is set by Signatures: the bodies SkippedBody names are
	// lowered empty.
	signatures bool
}

// File lowers a psi snapshot to kc's AST, as syntax.ParseAll parses the
// same source: after an error in a declaration, it goes on with the next
// one, so it returns the first error of each declaration that fails.
func File(s *psi.Snapshot) (*syntax.File, *Provenance, []*syntax.Error) {
	return lowerFile(s, false, false)
}

// FileRecovering lowers a file with syntax errors to check as much of it
// as kotlinc does: as File, but an error in a statement of a block, a
// psi error element or a construct kc doesn't lower, drops only that
// statement rather than its whole declaration. A local variable dropped
// this way is kept with an invalid type, so its uses resolve without
// errors of their own. The file is for checking only, never for code.
func FileRecovering(s *psi.Snapshot) (*syntax.File, *Provenance, []*syntax.Error) {
	return lowerFile(s, true, false)
}

// Signatures lowers a file as FileRecovering does, but for the block
// bodies SkippedBody names, which are lowered empty: what a check of the
// other files that doesn't check this one (check.Options.Only) needs of
// it. The errors in the bodies it leaves out aren't found.
func Signatures(s *psi.Snapshot) (*syntax.File, *Provenance, []*syntax.Error) {
	return lowerFile(s, true, true)
}

// SkippedBody reports whether n is a block body that Signatures lowers
// empty: that of a function, property accessor, class initializer or
// secondary constructor, but for an inline function's or accessor's,
// which the checker inlines into its callers, and one that starts with a
// contract, which narrows its callers' types.
func SkippedBody(n psi.NodeRef) bool {
	if n.NumericKind() != psi.KindBLOCK {
		return false
	}
	p := n.Parent()
	inline := func(n psi.NodeRef) bool {
		return n.ChildKind(psi.KindMODIFIER_LIST).ChildKind(psi.KindINLINE_KEYWORD).Valid()
	}
	switch p.NumericKind() {
	case psi.KindFUN:
		if inline(p) {
			return false
		}
	case psi.KindPROPERTY_ACCESSOR:
		if inline(p) || inline(p.Parent()) {
			return false
		}
	case psi.KindCLASS_INITIALIZER, psi.KindSECONDARY_CONSTRUCTOR:
	default:
		return false
	}
	for c := n.FirstChild(); c.Valid(); c = c.NextSibling() {
		if c.IsTrivia() || c.IsLeaf() {
			continue // the brace
		}
		switch c.NumericKind() {
		case psi.KindCALL_EXPRESSION:
			if callee := c.FirstChild(); callee.NumericKind() == psi.KindREFERENCE_EXPRESSION && callee.Text() == "contract" {
				return false
			}
		case psi.KindDOT_QUALIFIED_EXPRESSION:
			if strings.HasPrefix(c.Text(), "kotlin.contracts.contract") {
				return false
			}
		}
		break
	}
	return true
}

func lowerFile(s *psi.Snapshot, recovering, signatures bool) (*syntax.File, *Provenance, []*syntax.Error) {
	l := &lowerer{recovering: recovering, signatures: signatures, s: s, src: s.Source(), path: s.Path(), prov: map[any]psi.NodeID{}, annots: map[syntax.Pos]psi.NodeID{}, negated: map[psi.NodeID]*syntax.IntLit{}, hoisted: map[psi.NodeID]bool{}}
	l.lines = append(l.lines, 0)
	for i := 0; i < len(l.src); i++ {
		if l.src[i] == '\n' {
			l.lines = append(l.lines, i+1)
		}
	}
	for id := psi.NodeID(1); int(id) <= s.NodeCount(); id++ {
		if s.Node(id).NumericKind() == psi.KindERROR_ELEMENT {
			l.errorIDs = append(l.errorIDs, id)
		}
	}
	f := l.file(s.RootNode())
	f.Lines, f.ByteCols = len(l.lines), true
	if len(l.errs) == 0 && !signatures {
		// Every error element is under a declaration that reports it;
		// this keeps a file with one from ever lowering cleanly.
		for _, id := range l.errorIDs {
			if e := s.Node(id); !l.recoverable(e) && !(recovering && (nonLocalDestructuring(e) || refError(e) || objectExprName(e) || missingFileTarget(e) || inDanglingAtEnd(e))) {
				l.attempt(func() { l.failSyntax(e) })
				l.lose(e)
				break
			}
		}
	}
	f.Errors = l.later
	if recovering {
		f.RedundantPrefixes = l.redundantPrefixes()
		if l.lost.Decls || len(l.lost.Dropped) > 0 {
			lost := l.lost
			f.Lost = &lost
		}
	}
	f.SuppressInvisible = l.suppressInvisible
	f.SuppressShadowed = l.suppressShadowed
	f.SuppressDSL = l.suppressDSL
	f.NoIntroducedAt = !l.introducedAt
	f.NoLocals = !l.locals
	f.Annotated = l.annotated
	f.PropTypeArgs = l.propTypeArgs
	f.PropTypeArgLists = l.propTypeArgLists
	f.QualifierTypeArgs = l.qualTypeArgs
	f.MissingOperands = l.missingOps
	f.LocalTypeAliases = l.localAliases
	f.IllegalSelectors = l.illegalSels
	syntax.ResolveReturnLabels(f, l.deadLabels)
	syntax.FinishFile(f, l.path)
	return f, &Provenance{l.prov, l.annots, l.negated}, l.errs
}

// record notes that AST node x comes from n, and returns x.
func record[T any](l *lowerer, x T, n psi.NodeRef) T {
	l.prov[x] = n.ID()
	return x
}

// ---- positions ----

// posAt returns the position of byte offset off: lines count '\n's and
// columns bytes.
func (l *lowerer) posAt(off int) syntax.Pos {
	i := sort.Search(len(l.lines), func(i int) bool { return l.lines[i] > off }) - 1
	return syntax.Pos{Line: i + 1, Col: off - l.lines[i] + 1}
}

// pos returns the position of n's first token: its first leaf that isn't
// trivia, or, for a node without one, the first after it.
func (l *lowerer) pos(n psi.NodeRef) syntax.Pos {
	return l.posAt(l.tokenStart(n))
}

func (l *lowerer) tokenStart(n psi.NodeRef) int { return l.tokenStartFrom(n.ID()) }

// tokenStartFrom returns the offset of the first token at or after node
// id in preorder, or the end of the source.
func (l *lowerer) tokenStartFrom(from psi.NodeID) int {
	for id := from; int(id) <= l.s.NodeCount(); id++ {
		c := l.s.Node(id)
		if c.IsLeaf() && !c.IsTrivia() {
			return c.Range().Start
		}
	}
	return len(l.src)
}

// labeledKeywords are the expressions whose keyword kc scans together
// with the label after it.
var labeledKeywords = map[psi.Kind]bool{
	psi.KindTHIS_EXPRESSION: true, psi.KindSUPER_EXPRESSION: true, psi.KindRETURN: true,
	psi.KindBREAK: true, psi.KindCONTINUE: true,
}

// lastTok returns the position of n's last token: its last leaf that
// isn't trivia or a semicolon. kc scans a string template as one token,
// and a keyword with its label, this@L, as another, so a leaf inside
// one stands for the whole.
func (l *lowerer) lastTok(n psi.NodeRef) syntax.Pos {
	for id := n.SubtreeEnd() - 1; id >= n.ID(); id-- {
		c := l.s.Node(id)
		if !c.IsLeaf() || c.IsTrivia() || c.Range().Start == c.Range().End || c.NumericKind() == psi.KindSEMICOLON {
			continue
		}
		for p := c.Parent(); p.Valid() && p.ID() >= n.ID(); p = p.Parent() {
			switch p.NumericKind() {
			case psi.KindSTRING_TEMPLATE:
				c = p
			case psi.KindLABEL_QUALIFIER:
				// this@L, return@L: kc scans the keyword and its label
				// as one token.
				if q := p.Parent(); labeledKeywords[q.NumericKind()] && q.ID() >= n.ID() {
					c = q
				}
			}
		}
		return l.pos(c)
	}
	return l.pos(n)
}

// end returns the position just after n's text.
func (l *lowerer) end(n psi.NodeRef) syntax.Pos { return l.posAt(n.Range().End) }

// ---- errors ----

func (l *lowerer) failAt(pos syntax.Pos, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	l.err = &syntax.Error{File: l.path, Pos: pos, Msg: msg, Name: syntax.ErrorName(msg)}
	panic(bailout{})
}

func (l *lowerer) fail(n psi.NodeRef, format string, args ...any) {
	l.failAt(l.pos(n), format, args...)
}

func (l *lowerer) unsupported(pos syntax.Pos, feature, format string, args ...any) {
	l.err = &syntax.Error{File: l.path, Pos: pos, Msg: fmt.Sprintf(format, args...), Feature: feature}
	panic(bailout{})
}

func (l *lowerer) errorLater(pos syntax.Pos, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	l.later = append(l.later, &syntax.Error{File: l.path, Pos: pos, Msg: msg, Name: syntax.ErrorName(msg)})
}

// Fail, Later and Unsupported report the errors of the checks shared with
// kc's parser (see syntax.Reporter).
func (l *lowerer) Fail(pos syntax.Pos, format string, args ...any) { l.failAt(pos, format, args...) }
func (l *lowerer) Later(pos syntax.Pos, format string, args ...any) {
	l.errorLater(pos, format, args...)
}
func (l *lowerer) Unsupported(pos syntax.Pos, feature, format string, args ...any) {
	l.unsupported(pos, feature, format, args...)
}

// unexpected fails on node n, which kc's grammar has no place for.
func (l *lowerer) unexpected(n psi.NodeRef) {
	if !n.Valid() {
		l.failAt(l.posAt(len(l.src)), "unexpected end of file")
	}
	l.fail(n, "unexpected %s", strings.ToLower(n.Kind()))
}

// syntaxError fails if n contains a psi syntax error, with its message.
// Errors inside a class body under n don't count: each member of a body
// is lowered with decl, which reports them, so the class keeps its other
// members.
func (l *lowerer) syntaxError(n psi.NodeRef) {
	lo, hi := n.ID(), n.SubtreeEnd()
	i := sort.Search(len(l.errorIDs), func(i int) bool { return l.errorIDs[i] >= lo })
	for ; i < len(l.errorIDs) && l.errorIDs[i] < hi; i++ {
		e := l.s.Node(l.errorIDs[i])
		if l.inBody(e, n) || l.recoverable(e) || l.recovering && (l.inBlock(e, n) || l.inWhenEntry(e, n) || missingRange(e) || rangelessDestructuring(e) || paramListTail(e) || whenSubjectTail(e) || missingCtorKeyword(e) || emptyArgument(e) || emptyParens(e) || unnamedReturnLabel(e) || missingOperand(e) || missingPrefixOperand(e) || whenEntryError(e) || emptyWhenCond(e) || missingTargetColon(e) || strayTargetColon(e) || missingFileTarget(e) || emptyIndex(e) || emptySelector(e) || brokenFunType(e) || missingLambdaArrow(e) || missingRParen(e) || errorCallee(e) || nonLocalDestructuring(e) || destructuringClose(e) || brokenDestructuring(e) || aliasNameTail(e) || emptyBody(e) || missingIfRParen(e) || missingIfCond(e) || missingComma(e) || namelessTypeParam(e) || typeParamListTail(e) || accessorExpected(e) || fieldTail(e) || argTypeSpec(e) || missingType(e) || annotatedNothing(e) || bareAt(e) || missingInitError(e) || missingDelegationCallee(e) || superTypeError(e) || badSuperTypeEntry(e) || refError(e) || objectExprName(e) || namelessRef(e) || missingFunParams(e) || namelessFun(e.Parent()) && (!prev(e).Valid() || prev(e).NumericKind() == psi.KindMODIFIER_LIST) && !first(e).Valid()) {
			continue
		}
		l.failSyntax(e)
	}
}

// refError reports whether the psi error element e is the type arguments
// or the arguments of a callable reference, Foo::bar<Int> or ::foo(x),
// which the lowering leaves out, recovering, as FIR keeps the reference.
func refError(e psi.NodeRef) bool {
	if e.Parent().NumericKind() != psi.KindCALLABLE_REFERENCE_EXPRESSION {
		return false
	}
	p := prev(e)
	for p.NumericKind() == psi.KindERROR_ELEMENT {
		p = prev(p)
	}
	return p.NumericKind() == psi.KindREFERENCE_EXPRESSION
}

// objectExprName reports whether the psi error element e is the name of
// an object expression, 0 + object C {}, or its where clause, object<T>
// where T : A {}, which the lowering leaves out, recovering, as FIR keeps
// the object.
func objectExprName(e psi.NodeRef) bool {
	p := e.Parent()
	if p.NumericKind() != psi.KindOBJECT_DECLARATION || p.Parent().NumericKind() != psi.KindOBJECT_LITERAL {
		return false
	}
	k := first(e).NumericKind()
	return k == psi.KindIDENTIFIER || k == psi.KindWHERE_KEYWORD
}

// superTypeError reports whether the psi error element e is in the type
// of super<>, which the lowering keeps when recovering, as FIR keeps the
// call, of a member it can't resolve (see syntax.Super.BadIface).
func superTypeError(e psi.NodeRef) bool {
	for p := e.Parent(); p.Valid(); p = p.Parent() {
		switch p.NumericKind() {
		case psi.KindTYPE_REFERENCE, psi.KindUSER_TYPE:
		case psi.KindSUPER_EXPRESSION:
			return true
		default:
			return false
		}
	}
	return false
}

// badSuperTypeEntry reports whether the psi error element e is the
// whole type of a supertype list's entry, class C : A, this(), which the
// lowering leaves out of the list, recovering, as FIR keeps the class
// with an error supertype there.
func badSuperTypeEntry(e psi.NodeRef) bool {
	return superTypeEntryError(superTypeEntryOf(e)) == e
}

// superTypeEntryOf returns the SUPER_TYPE_ENTRY or SUPER_TYPE_CALL_ENTRY
// whose type reference is psi node e's parent, if any.
func superTypeEntryOf(e psi.NodeRef) psi.NodeRef {
	tr := e.Parent()
	if tr.NumericKind() != psi.KindTYPE_REFERENCE {
		return psi.NodeRef{}
	}
	switch p := tr.Parent(); p.NumericKind() {
	case psi.KindSUPER_TYPE_ENTRY:
		return p
	case psi.KindCONSTRUCTOR_CALLEE:
		if p.Parent().NumericKind() == psi.KindSUPER_TYPE_CALL_ENTRY {
			return p.Parent()
		}
	}
	return psi.NodeRef{}
}

// superTypeEntryError returns the error element that is the whole type
// of supertype entry n, if it has one.
func superTypeEntryError(n psi.NodeRef) psi.NodeRef {
	if !n.Valid() || n.Parent().NumericKind() != psi.KindSUPER_TYPE_LIST {
		return psi.NodeRef{}
	}
	tr := child(n, psi.KindTYPE_REFERENCE)
	if n.NumericKind() == psi.KindSUPER_TYPE_CALL_ENTRY {
		tr = child(child(n, psi.KindCONSTRUCTOR_CALLEE), psi.KindTYPE_REFERENCE)
	}
	ks := kids(tr)
	if len(ks) != 1 || ks[0].NumericKind() != psi.KindERROR_ELEMENT {
		return psi.NodeRef{}
	}
	return ks[0]
}

// missingDelegationCallee reports whether the psi error element e is
// the missing this or super of a secondary constructor's delegation
// call, : (1) or : context(c: A) super(), which FIR keeps as a call of
// the superclass's constructor with the arguments (see secondaryCtor).
func missingDelegationCallee(e psi.NodeRef) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && e.Parent().NumericKind() == psi.KindCONSTRUCTOR_DELEGATION_CALL && !first(e).Valid()
}

// nonLocalDestructuring reports whether the psi error element e is the
// entries of a destructuring declaration at the top level or in a class
// body, val (a, b) = p, whose initializer the lowering keeps when
// recovering (see lowerer.nonLocalDestructuring).
func nonLocalDestructuring(e psi.NodeRef) bool {
	d := e.Parent()
	if d.NumericKind() != psi.KindDESTRUCTURING_DECLARATION || first(e).NumericKind() != psi.KindLPAR || !has(d, psi.KindEQ) {
		return false
	}
	k := d.Parent().NumericKind()
	return k == psi.KindFILE || k == psi.KindCLASS_BODY
}

// brokenDestructuring reports whether the psi error element e is in the
// entries of a local destructuring declaration, val ( = p) = e or val
// (x = p = 42) = e, where an entry or the closing parenthesis is
// missing: FIR keeps the declaration with the entries that have names
// and the initializer after its own '=', if any.
func brokenDestructuring(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT {
		return false
	}
	d := e.Parent()
	if d.NumericKind() == psi.KindDESTRUCTURING_DECLARATION_ENTRY {
		d = d.Parent()
	}
	return d.NumericKind() == psi.KindDESTRUCTURING_DECLARATION && d.Parent().NumericKind() == psi.KindBLOCK
}

// aliasNameTail reports whether the psi error element e is the dot after
// a typealias's name where its '=' should be, typealias java.util.Date,
// which FIR keeps as an alias of the type after it: util.Date.
func aliasNameTail(e psi.NodeRef) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && e.Parent().NumericKind() == psi.KindTYPEALIAS &&
		first(e).NumericKind() == psi.KindDOT && !next(first(e)).Valid() &&
		prev(e).NumericKind() == psi.KindIDENTIFIER && next(e).NumericKind() == psi.KindTYPE_REFERENCE
}

// missingAliasType reports whether the psi node e is one of the empty
// error elements of a typealias written without '=' and its type,
// typealias A, where psi expects both: FIR keeps the alias, of an error
// type (see typeAlias).
func missingAliasType(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || first(e).Valid() {
		return false
	}
	p := e.Parent()
	if p.NumericKind() == psi.KindTYPE_REFERENCE {
		e, p = p, p.Parent()
		if !emptyTypeRef(e) {
			return false
		}
	} else if k := prev(e).NumericKind(); k != psi.KindIDENTIFIER && k != psi.KindTYPE_PARAMETER_LIST || !emptyTypeRef(child(p, psi.KindTYPE_REFERENCE)) {
		return false
	}
	return p.NumericKind() == psi.KindTYPEALIAS && !has(p, psi.KindEQ)
}

// emptyTypeRef reports whether the psi node t is a TYPE_REFERENCE of
// nothing but an empty error element.
func emptyTypeRef(t psi.NodeRef) bool {
	e := first(t)
	return t.NumericKind() == psi.KindTYPE_REFERENCE && e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid()
}

// emptyBody reports whether the psi node e is the empty error element
// that is all of an if's branch, if (c) at the end of a block, or of a
// loop's body, for (x in xs) at the end of one, which the lowering keeps
// as an expression of no type, as FIR does.
func emptyBody(e psi.NodeRef) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid() && !prev(e).Valid() &&
		(p.NumericKind() == psi.KindTHEN || p.NumericKind() == psi.KindELSE || p.NumericKind() == psi.KindBODY)
}

// missingIfRParen reports whether the psi node e is the empty error
// element where an if's ')' is missing after its condition, if (c {,
// which FIR keeps.
func missingIfRParen(e psi.NodeRef) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && e.Parent().NumericKind() == psi.KindIF &&
		prev(e).NumericKind() == psi.KindCONDITION
}

// missingIfCond reports whether the psi node e is the empty error element
// where an if's parenthesized condition is missing before its branch, if
// x == 1 -> in a when entry: FIR keeps the if, with an error condition.
func missingIfCond(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || first(e).Valid() || e.Parent().NumericKind() != psi.KindIF ||
		prev(e).NumericKind() != psi.KindIF_KEYWORD {
		return false
	}
	then := next(e)
	return then.NumericKind() == psi.KindTHEN && exprChild(then).Valid() && !hasError(then)
}

// missingComma reports whether the psi node e is the empty error element
// where a comma is missing between two arguments, f(context(c) fun() {}),
// whose arguments FIR keeps.
func missingComma(e psi.NodeRef) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && e.Parent().NumericKind() == psi.KindVALUE_ARGUMENT_LIST &&
		prev(e).NumericKind() == psi.KindVALUE_ARGUMENT && next(e).NumericKind() == psi.KindVALUE_ARGUMENT
}

// hasError reports whether the subtree of n holds a psi error element.
func hasError(n psi.NodeRef) bool {
	found := false
	psi.WalkNodes(n, func(c psi.NodeRef) bool {
		found = found || c.NumericKind() == psi.KindERROR_ELEMENT
		return !found
	})
	return found
}

// namelessTypeParam reports whether the psi error element e is a type
// parameter's keyword for a name, fun <break> f(), which the lowering
// keeps with no usable name, as FIR does.
func namelessTypeParam(e psi.NodeRef) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && p.NumericKind() == psi.KindTYPE_PARAMETER && !child(p, psi.KindIDENTIFIER).Valid() && !next(e).Valid() && !prev(e).Valid()
}

// typeParamListTail reports whether the psi error element e ends a type
// parameter list that has no '>', class C<'T> { open fun f(), whose
// parameters FIR keeps as it ignores the tokens after them.
func typeParamListTail(e psi.NodeRef) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && p.NumericKind() == psi.KindTYPE_PARAMETER_LIST && !next(e).Valid() && !has(p, psi.KindGT)
}

// accessorExpected reports whether the psi error element e is the empty
// one that ends a property with an initializer where psi expects an
// accessor, val o = data object : I {}, which FIR keeps with its
// initializer.
func accessorExpected(e psi.NodeRef) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid() &&
		p.NumericKind() == psi.KindPROPERTY && has(p, psi.KindEQ) && prev(e).Valid() && prev(e).NumericKind() != psi.KindEQ
}

// fieldTail reports whether the psi error element e is the names that
// end a property after its explicit backing field, field: T by lazy,
// which FIR leaves out, keeping the field
// (explicitBackingFieldsWithDelegates.kt).
func fieldTail(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || next(e).Valid() || e.Parent().NumericKind() != psi.KindPROPERTY || prev(e).NumericKind() != psi.KindBACKING_FIELD {
		return false
	}
	c := first(e)
	for ; c.Valid(); c = next(c) {
		if c.NumericKind() != psi.KindIDENTIFIER {
			return false
		}
	}
	return first(e).Valid()
}

// argTypeSpec reports whether the psi error element e is a type after an
// argument, f(c: A), which FIR leaves out of the call.
func argTypeSpec(e psi.NodeRef) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && e.Parent().NumericKind() == psi.KindVALUE_ARGUMENT_LIST &&
		prev(e).NumericKind() == psi.KindVALUE_ARGUMENT && first(e).NumericKind() == psi.KindCOLON
}

// destructuringClose reports whether the psi error element e is where a
// destructuring's closing bracket is missing or mistyped, [a, b) -> or
// [a, b -> in a lambda's parameters, whose entries FIR keeps.
func destructuringClose(e psi.NodeRef) bool {
	d := e.Parent()
	if e.NumericKind() != psi.KindERROR_ELEMENT || d.NumericKind() != psi.KindDESTRUCTURING_DECLARATION || next(e).Valid() || d.Parent().NumericKind() != psi.KindVALUE_PARAMETER {
		return false
	}
	c := first(e)
	return !c.Valid() || !next(c).Valid() && (c.NumericKind() == psi.KindRPAR || c.NumericKind() == psi.KindRBRACKET)
}

// annotatedNothing reports whether the psi node e is the empty error
// element of an annotated expression with nothing after its
// annotations, @A at the end of a block, which the lowering keeps as an
// expression of no type.
func annotatedNothing(e psi.NodeRef) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid() &&
		p.NumericKind() == psi.KindANNOTATED_EXPRESSION && !exprChild(p).Valid()
}

// bareAt reports whether the psi node e is an error element of an
// annotated expression's @ without a name, (@ b) = 2, which FIR leaves
// out, keeping the expression.
func bareAt(e psi.NodeRef) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && first(e).NumericKind() == psi.KindAT && !next(first(e)).Valid() &&
		p.NumericKind() == psi.KindANNOTATED_EXPRESSION && exprChild(p).Valid()
}

// namelessRef reports whether the psi node e is the empty error element
// of a callable reference without a receiver or a name, f(::), which the
// lowering keeps as an expression of no type.
func namelessRef(e psi.NodeRef) bool {
	r := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid() && !prev(e).Valid() &&
		r.NumericKind() == psi.KindREFERENCE_EXPRESSION && r.Parent().NumericKind() == psi.KindCALLABLE_REFERENCE_EXPRESSION &&
		prev(r).NumericKind() == psi.KindCOLONCOLON && !prev(prev(r)).Valid()
}

// missingRange reports whether the psi error element e is where a for
// loop's range is missing, for (x in ) or for (x, with stray tokens
// only, which the loop's lowering replaces as FIR does.
func missingRange(e psi.NodeRef) bool {
	p := e.Parent()
	if p.NumericKind() == psi.KindLOOP_RANGE {
		return p.Parent().NumericKind() == psi.KindFOR && !next(e).Valid() && !prev(e).Valid() && inertError(e)
	}
	return p.NumericKind() == psi.KindFOR && !has(p, psi.KindLOOP_RANGE) && inertError(e)
}

// rangelessDestructuring reports whether the psi error element e, of
// stray tokens only, is in the destructuring declaration of the variable
// of a for loop that has no range, for ((var index, var value) in xs)
// when name-based destructuring's full form isn't on: the loop's lowering
// keeps it as FIR does (see syntax.For.NoRange), and leaves out an entry
// without a name.
func rangelessDestructuring(e psi.NodeRef) bool {
	if !inertError(e) {
		return false
	}
	d := e.Parent()
	if d.NumericKind() == psi.KindDESTRUCTURING_DECLARATION_ENTRY {
		d = d.Parent()
	}
	vp := d.Parent()
	return d.NumericKind() == psi.KindDESTRUCTURING_DECLARATION && vp.NumericKind() == psi.KindVALUE_PARAMETER &&
		vp.Parent().NumericKind() == psi.KindFOR && !has(vp.Parent(), psi.KindLOOP_RANGE)
}

// paramListTail reports whether the psi error element e, of stray tokens
// only, is in what ends a function's parameter list that has no ')',
// fun map(f : fun in a block, whose parameters FIR keeps as it ignores
// the tokens after them (completeFunctionArgumentsOfNestedCalls.kt).
func paramListTail(e psi.NodeRef) bool {
	p := e.Parent()
	if !inertError(e) || p.NumericKind() != psi.KindVALUE_PARAMETER_LIST || p.Parent().NumericKind() != psi.KindFUN || has(p, psi.KindRPAR) {
		return false
	}
	for c := next(e); c.Valid(); c = next(c) {
		if !inertError(c) {
			return false
		}
	}
	k := prev(e).NumericKind()
	return k == psi.KindVALUE_PARAMETER || k == psi.KindERROR_ELEMENT || k == psi.KindCOMMA || k == psi.KindLPAR
}

// whenSubjectTail reports whether the psi node e is the empty error
// element after the subject of a when that has no ')' and no branches,
// when (val local: List<String> field = ...) where field isn't a
// keyword: FIR keeps the when, without branches, and the code after it
// (explicitBackingFieldDeclarationScope.kt).
func whenSubjectTail(e psi.NodeRef) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid() && p.NumericKind() == psi.KindWHEN &&
		has(p, psi.KindLPAR) && !has(p, psi.KindRPAR) && !has(p, psi.KindLBRACE) && prev(e).NumericKind() != psi.KindLPAR
}

// emptyIndex reports whether the psi node e is an empty error element
// among the indices of an indexing expression, a[i, , j], which FIR
// drops, unless it is the last one, a[i, ], which cuts the call short;
// not a missing bracket, a[i.
func emptyIndex(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || first(e).Valid() || e.Parent().NumericKind() != psi.KindINDICES {
		return false
	}
	k := prev(e).NumericKind()
	return k == psi.KindCOMMA || k == psi.KindLBRACKET
}

// missingTargetColon reports whether the psi error element e is where
// the colon after an annotation's use-site target is missing, @file A or
// @file @A, which FIR takes as @file:A.
func missingTargetColon(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || e.Parent().NumericKind() != psi.KindANNOTATION_ENTRY || prev(e).NumericKind() != psi.KindANNOTATION_TARGET {
		return false
	}
	c := first(e)
	return !c.Valid() || c.NumericKind() == psi.KindAT && !next(c).Valid()
}

// inDanglingAtEnd reports whether the psi error element e is in the
// arguments of an annotation of a modifier list that ends its class body
// (see danglingAtEnd), whose lowering keeps what FIR does of them.
func inDanglingAtEnd(e psi.NodeRef) bool {
	for p := e.Parent(); p.Valid(); p = p.Parent() {
		if p.NumericKind() == psi.KindMODIFIER_LIST {
			return danglingAtEnd(p)
		}
	}
	return false
}

// strayTargetColon reports whether the psi error element e is the colon
// of an annotation's missing use-site target, @:A(x), which FIR keeps as
// the annotation without a target.
func strayTargetColon(e psi.NodeRef) bool {
	c := first(e)
	return e.NumericKind() == psi.KindERROR_ELEMENT && e.Parent().NumericKind() == psi.KindANNOTATION_ENTRY &&
		prev(e).NumericKind() == psi.KindAT && c.NumericKind() == psi.KindCOLON && !next(c).Valid() &&
		next(e).NumericKind() == psi.KindCONSTRUCTOR_CALLEE
}

// missingFileTarget reports whether the psi node e is the empty error
// element where a file annotation's file: is missing, @A before the
// package directive, which FIR keeps as a file annotation.
func missingFileTarget(e psi.NodeRef) bool {
	a := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && a.NumericKind() == psi.KindANNOTATION_ENTRY &&
		a.Parent().NumericKind() == psi.KindFILE_ANNOTATION_LIST && prev(e).NumericKind() == psi.KindAT
}

// missingOperand reports whether the psi node e is an error element
// where an operand of a binary operator is missing, a + or ~/ b: empty or
// a stray token, which FIR keeps the operator with.
func missingOperand(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || e.Parent().NumericKind() != psi.KindBINARY_EXPRESSION {
		return false
	}
	c := first(e)
	return !c.Valid() || c.IsLeaf() && !next(c).Valid()
}

// missingPrefixOperand reports whether the psi node e is the empty error
// element where the operand of a prefix operator is missing, ++++,
// which FIR keeps the operator with.
func missingPrefixOperand(e psi.NodeRef) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid() &&
		e.Parent().NumericKind() == psi.KindPREFIX_EXPRESSION && prev(e).NumericKind() == psi.KindOPERATION_REFERENCE
}

// whenEntryError reports whether the psi error element e is one that
// FIR keeps a when entry with: a stray comma between its conditions,
// a, , b, or its missing arrow, is A, is B with nothing after; the entry's
// lowering skips the one and gives the other an invalid body.
func whenEntryError(e psi.NodeRef) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || e.Parent().NumericKind() != psi.KindWHEN_ENTRY {
		return false
	}
	if c := first(e); c.Valid() {
		// Or a stray ) after the condition of an entry without its
		// arrow: (*a) ->, where psi's parentheses end before it.
		return (c.NumericKind() == psi.KindCOMMA || c.NumericKind() == psi.KindRPAR && !has(e.Parent(), psi.KindARROW)) && !next(c).Valid()
	}
	return !next(e).Valid() && !has(e.Parent(), psi.KindARROW)
}

// emptyArgument reports whether the psi node e is an empty error element
// that is all of a value argument, f(g( at the end of a block, which a
// call's lowering replaces with an argument of no type, as FIR does.
func emptyArgument(e psi.NodeRef) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && e.Parent().NumericKind() == psi.KindVALUE_ARGUMENT &&
		!prev(e).Valid() && !next(e).Valid()
}

// emptyParens reports whether the psi node e is the empty error element
// of parentheses with nothing in them, a infix (), which the lowering
// keeps as an expression of no type.
func emptyParens(e psi.NodeRef) bool {
	// Or without its ), (*a) in a when's condition, the ) a stray
	// token after the condition (whenEntryError).
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && e.Parent().NumericKind() == psi.KindPARENTHESIZED &&
		prev(e).NumericKind() == psi.KindLPAR && (next(e).NumericKind() == psi.KindRPAR || !next(e).Valid())
}

// emptyWhenCond reports whether the psi node e is the empty error
// element that is a when entry's whole condition, -> {} after a broken
// entry, which the entry's lowering keeps as a condition of no type, as
// FIR does.
func emptyWhenCond(e psi.NodeRef) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && e.Parent().NumericKind() == psi.KindWHEN_CONDITION_EXPRESSION &&
		!prev(e).Valid() && !next(e).Valid()
}

// unnamedReturnLabel reports whether the psi node e is the error element
// of a return's label without a name, return@ x, which FIR keeps as a
// return without a label.
func unnamedReturnLabel(e psi.NodeRef) bool {
	c := first(e)
	return e.NumericKind() == psi.KindERROR_ELEMENT && e.Parent().NumericKind() == psi.KindRETURN &&
		c.NumericKind() == psi.KindAT && !next(c).Valid()
}

// missingRParen reports whether the psi node e is the empty error
// element where the closing parenthesis of a parenthesized expression or
// of an argument list is missing, f((a at the end of a block, which
// changes nothing.
func missingRParen(e psi.NodeRef) bool {
	if !inertError(e) || next(e).Valid() {
		return false
	}
	switch e.Parent().NumericKind() {
	case psi.KindPARENTHESIZED:
		return isExpr(prev(e)) && !first(e).Valid()
	case psi.KindVALUE_ARGUMENT_LIST:
		// Or tokens where it is missing, f(x val, which FIR leaves out.
		return prev(e).NumericKind() == psi.KindVALUE_ARGUMENT
	}
	return false
}

// errorCallee reports whether the psi node e is an error element of
// tokens where a call's callee is missing, = { x } after an operand,
// which the call's lowering replaces with an expression of no type, as
// FIR does.
func errorCallee(e psi.NodeRef) bool {
	c := e.Parent()
	return inertError(e) && !prev(e).Valid() && c.NumericKind() == psi.KindCALL_EXPRESSION && !exprChild(c).Valid() &&
		(has(c, psi.KindVALUE_ARGUMENT_LIST) || has(c, psi.KindLAMBDA_ARGUMENT) || has(c, psi.KindTYPE_ARGUMENT_LIST))
}

// missingInit reports whether the psi node n, a PROPERTY or a FUN, has
// an = with nothing after it but psi's empty error element, val x: Int =
// or fun f(): Int =, which FIR builds without an initializer or a body.
func missingInit(n psi.NodeRef) bool {
	if k := n.NumericKind(); k != psi.KindPROPERTY && k != psi.KindFUN {
		return false
	}
	eq := n.ChildKind(psi.KindEQ)
	if !eq.Valid() || exprAfter(n, psi.KindEQ).Valid() {
		return false
	}
	e := next(eq)
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid()
}

// missingInitError reports whether the psi node e is an error element of
// a PROPERTY or a FUN that missingInit lowers without an initializer:
// the empty one after =, or, in a property, one of stray tokens after it,
// val x: Int = ? (Property getter or setter expected).
func missingInitError(e psi.NodeRef) bool {
	p := e.Parent()
	if e.NumericKind() != psi.KindERROR_ELEMENT || !missingInit(p) {
		return false
	}
	if prev(e).NumericKind() == psi.KindEQ {
		return true
	}
	return p.NumericKind() == psi.KindPROPERTY && inertError(e) && prev(e).NumericKind() == psi.KindERROR_ELEMENT && prev(prev(e)).NumericKind() == psi.KindEQ
}

// namelessFun reports whether the psi node n is the function psi makes
// of a block where a declaration is expected, { ... } at the top level:
// an empty error element, then the block, maybe after modifiers,
// @A companion { ... } in a class without companion blocks.
func namelessFun(n psi.NodeRef) bool {
	e := first(n)
	if e.NumericKind() == psi.KindMODIFIER_LIST {
		e = next(e)
	}
	return n.NumericKind() == psi.KindFUN && e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() &&
		next(e).NumericKind() == psi.KindBLOCK && !next(next(e)).Valid()
}

// missingFunParams reports whether the psi error element e is where a
// named function's parameter list is missing, fun f = 1, which FIR keeps
// as a function without parameters.
func missingFunParams(e psi.NodeRef) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && p.NumericKind() == psi.KindFUN &&
		prev(e).NumericKind() == psi.KindIDENTIFIER && !has(p, psi.KindVALUE_PARAMETER_LIST)
}

// missingLambdaArrow reports whether the psi error element e is where a
// lambda's -> is missing after its parameters, { a, b }, which FIR keeps,
// as a lambda without an explicit parameter list (see Lambda.Arrow).
func missingLambdaArrow(e psi.NodeRef) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid() &&
		p.NumericKind() == psi.KindVALUE_PARAMETER_LIST && p.Parent().NumericKind() == psi.KindFUNCTION_LITERAL &&
		prev(e).NumericKind() == psi.KindVALUE_PARAMETER
}

// emptySelector reports whether the psi node e is the empty error element
// of a qualified expression without its selector, f()., whose lowering
// keeps the receiver as FIR does. FIR resolves a receiver of names only,
// E. or kotlin., as a value: a class without a companion object or a
// package is an error there too.
func emptySelector(e psi.NodeRef) bool {
	p := e.Parent()
	if f := first(e); f.Valid() && !(f.IsLeaf() && (strings.HasSuffix(f.Kind(), "_KEYWORD") || f.NumericKind() == psi.KindLT || f.NumericKind() == psi.KindDOT) && !next(f).Valid()) {
		// A.else = 42: a keyword where the name is expected is no
		// selector either, nor some.< before type arguments, nor a
		// second dot, f(). .g
		// (coroutines/inference/expectedSomeTypesOnIllegalSelector.kt).
		return false
	}
	if e.NumericKind() != psi.KindERROR_ELEMENT || next(e).Valid() ||
		p.NumericKind() != psi.KindDOT_QUALIFIED_EXPRESSION && p.NumericKind() != psi.KindSAFE_ACCESS_EXPRESSION {
		return false
	}
	if k := prev(e).NumericKind(); k != psi.KindDOT && k != psi.KindSAFE_ACCESS {
		return false
	}
	return exprChild(p).Valid()
}

// missingCtorKeyword reports whether the psi error element e is where
// a primary constructor's constructor keyword and parameters are
// missing after its modifiers, class A @Anno {}, which the class's
// lowering keeps as FIR does.
func missingCtorKeyword(e psi.NodeRef) bool {
	pc := prev(e)
	return e.Parent().NumericKind() == psi.KindCLASS && !first(e).Valid() && pc.NumericKind() == psi.KindPRIMARY_CONSTRUCTOR &&
		!has(pc, psi.KindVALUE_PARAMETER_LIST) && !has(pc, psi.KindCONSTRUCTOR_KEYWORD) && has(pc, psi.KindMODIFIER_LIST)
}

// recoverable reports whether the psi error element e leaves its
// declaration whole: a value parameter written without its type, which
// paramType gives an invalid type and reports, an object declaration
// without its name, which class names as FIR does and reports, an enum
// class written without its class keyword (enum Color { RED }), which
// class keeps as FIR does and reports, a typealias without its type
// while recovering (missingAliasType), or a property type's unclosed type
// argument list, which prop keeps as far as it parsed, as FIR does, and
// reports.
func (l *lowerer) recoverable(e psi.NodeRef) bool {
	p := e.Parent()
	if unclosedPropType(e) || unclosedPropContext(e) {
		return true
	}
	if p.NumericKind() == psi.KindOBJECT_DECLARATION && !first(e).Valid() && !has(p, psi.KindIDENTIFIER) {
		return true
	}
	if enumWithoutKeyword(p) && !first(e).Valid() {
		return true
	}
	if unnamedSubject(p) {
		return true
	}
	if l.recovering && missingAliasType(e) {
		return true
	}
	if namelessCtorParam(p) && prev(e).Valid() {
		return true
	}
	if p.NumericKind() == psi.KindVALUE_PARAMETER && emptyParam(p) && p.Parent().NumericKind() == psi.KindVALUE_PARAMETER_LIST &&
		(p.Parent().Parent().NumericKind() == psi.KindFUN || p.Parent().Parent().NumericKind() == psi.KindSECONDARY_CONSTRUCTOR) {
		// fun f(a: Int, , c: Char): a parameter of no name and an
		// error type to FIR.
		return true
	}
	return p.NumericKind() == psi.KindVALUE_PARAMETER && !has(p, psi.KindTYPE_REFERENCE) &&
		has(p, psi.KindIDENTIFIER) && p.Parent().NumericKind() == psi.KindVALUE_PARAMETER_LIST &&
		(p.Parent().Parent().NumericKind() == psi.KindPRIMARY_CONSTRUCTOR ||
			p.Parent().Parent().NumericKind() == psi.KindFUN ||
			p.Parent().Parent().NumericKind() == psi.KindSECONDARY_CONSTRUCTOR)
}

// unclosedPropContext reports whether the psi error element e is where a
// property's context parameter list stops, context(val a: String), whose
// val starts the property, or the ) after the property's type that psi
// leaves in another: as FIR, which keeps the property, of no context
// parameters (contextParameters/declarationAndUsages/
// valVarOnContextParameter.kt).
func unclosedPropContext(e psi.NodeRef) bool {
	ctxErr := func(cl psi.NodeRef) bool {
		last := cl.FirstChild()
		for n := last; n.Valid(); n = n.NextSibling() {
			if !n.IsTrivia() {
				last = n
			}
		}
		return cl.NumericKind() == psi.KindCONTEXT_PARAMETER_LIST && last.NumericKind() == psi.KindERROR_ELEMENT && !first(last).Valid() &&
			!has(cl, psi.KindRPAR)
	}
	p := e.Parent()
	if p.NumericKind() == psi.KindCONTEXT_PARAMETER_LIST {
		ml := p.Parent()
		return ctxErr(p) && ml.NumericKind() == psi.KindMODIFIER_LIST && ml.Parent().NumericKind() == psi.KindPROPERTY &&
			p.Parent().Parent().Parent().NumericKind() == psi.KindFILE
	}
	if p.NumericKind() != psi.KindPROPERTY || p.Parent().NumericKind() != psi.KindFILE {
		return false
	}
	cl := child(child(p, psi.KindMODIFIER_LIST), psi.KindCONTEXT_PARAMETER_LIST)
	f := first(e)
	return cl.Valid() && ctxErr(cl) && f.NumericKind() == psi.KindRPAR && !next(f).Valid() && !next(e).Valid()
}

// unnamedSubject reports whether n is the PROPERTY of a when subject
// written without its name, when (val = x), which psi reports missing.
// when keeps x as its subject, as FIR does, and reports the error.
func unnamedSubject(n psi.NodeRef) bool {
	if n.NumericKind() != psi.KindPROPERTY || n.Parent().NumericKind() != psi.KindWHEN || has(n, psi.KindIDENTIFIER) || !has(n, psi.KindEQ) {
		return false
	}
	errs := 0
	for _, c := range kids(n) {
		if c.NumericKind() == psi.KindERROR_ELEMENT {
			if first(c).Valid() {
				return false
			}
			errs++
		}
	}
	return errs == 1
}

// enumWithoutKeyword reports whether n is a CLASS psi parses from enum and
// a name, without the class keyword it reports missing.
func enumWithoutKeyword(n psi.NodeRef) bool {
	return n.NumericKind() == psi.KindCLASS && !has(n, psi.KindCLASS_KEYWORD) && !has(n, psi.KindINTERFACE_KEYWORD) &&
		has(n, psi.KindIDENTIFIER) && has(child(n, psi.KindMODIFIER_LIST), psi.KindENUM_KEYWORD)
}

// unclosedPropType reports whether the psi error element e is a property
// type's unclosed type argument list, Bar<out P in val x: Bar<out P!!>, or
// the rest of the property after that type, which psi leaves in one error
// element.
func unclosedPropType(e psi.NodeRef) bool {
	p := e.Parent()
	if p.NumericKind() == psi.KindPROPERTY {
		t := prev(e)
		return t.NumericKind() == psi.KindTYPE_REFERENCE && unclosedTypeArgs(t).Valid()
	}
	if p.NumericKind() != psi.KindTYPE_ARGUMENT_LIST || first(e).Valid() || next(e).Valid() {
		return false
	}
	for n := p.Parent(); ; n = n.Parent() {
		switch n.NumericKind() {
		case psi.KindUSER_TYPE, psi.KindNULLABLE_TYPE, psi.KindTYPE_PROJECTION, psi.KindTYPE_ARGUMENT_LIST:
		case psi.KindTYPE_REFERENCE:
			if n.Parent().NumericKind() == psi.KindPROPERTY && prev(n).NumericKind() == psi.KindCOLON {
				return true
			}
		default:
			return false
		}
	}
}

// unclosedTypeArgs returns the error element that ends an unclosed type
// argument list in type reference t, or an invalid NodeRef.
func unclosedTypeArgs(t psi.NodeRef) psi.NodeRef {
	var found psi.NodeRef
	var walk func(n psi.NodeRef)
	walk = func(n psi.NodeRef) {
		for _, c := range kids(n) {
			if found.Valid() {
				return
			}
			if c.NumericKind() == psi.KindERROR_ELEMENT && n.NumericKind() == psi.KindTYPE_ARGUMENT_LIST && unclosedPropType(c) {
				found = c
				return
			}
			walk(c)
		}
	}
	walk(t)
	return found
}

// inBlock reports whether e is inside a BLOCK strictly under n, whose
// statements stmts lowers one by one when recovering.
func (l *lowerer) inBlock(e, n psi.NodeRef) bool {
	for p := e.Parent(); p.Valid() && p.ID() > n.ID(); p = p.Parent() {
		if p.NumericKind() == psi.KindBLOCK {
			return true
		}
	}
	return false
}

// inWhenEntry reports whether e is inside a WHEN_ENTRY strictly under n,
// which when lowers on its own when recovering.
func (l *lowerer) inWhenEntry(e, n psi.NodeRef) bool {
	for p := e.Parent(); p.Valid() && p.ID() > n.ID(); p = p.Parent() {
		if p.NumericKind() == psi.KindWHEN_ENTRY {
			return true
		}
	}
	return false
}

// inBody reports whether e is inside a CLASS_BODY strictly under n.
func (l *lowerer) inBody(e, n psi.NodeRef) bool {
	for p := e.Parent(); p.Valid() && p.ID() > n.ID(); p = p.Parent() {
		if p.NumericKind() == psi.KindCLASS_BODY {
			return true
		}
	}
	return false
}

// failSyntax fails on the psi error element e, with its message.
func (l *lowerer) failSyntax(e psi.NodeRef) {
	pos, msg := l.syntaxMessage(e)
	l.failAt(pos, "%s", msg)
}

// syntaxMessage returns the position and message of the psi error
// element e.
func (l *lowerer) syntaxMessage(e psi.NodeRef) (syntax.Pos, string) {
	msg := "syntax error"
	r := e.Range()
	for _, d := range l.s.Diagnostics() {
		if d.Range.Start >= r.Start && d.Range.End <= r.End {
			msg = d.Message
			break
		}
	}
	return l.posAt(r.Start), msg
}

// decl lowers one declaration with lower. An error is recorded, and
// lowering goes on after the declaration.
func (l *lowerer) decl(n psi.NodeRef, lower func()) {
	if !l.attempt(func() {
		l.syntaxError(n)
		lower()
	}) {
		l.lose(n)
	}
}

// lose records, when recovering, that node n, a statement or
// declaration, is left out of the file (syntax.Lost): in the body of the
// outermost declaration around it, if every body around it is one that
// no other declaration sees into (SkippedBody), or else as code that can
// change what the module sees. An error element of tokens alone, such
// as a stray brace, loses nothing: kotlinc builds nothing of it either.
func (l *lowerer) lose(n psi.NodeRef) {
	if !l.recovering || inertError(n) {
		return
	}
	l.lost.Dropped = append(l.lost.Dropped, syntax.Span{From: l.pos(n), To: l.end(n)})
	var top, body psi.NodeRef
	for p := n.Parent(); p.Valid(); p = p.Parent() {
		switch p.NumericKind() {
		case psi.KindFUN, psi.KindPROPERTY, psi.KindCLASS_INITIALIZER, psi.KindSECONDARY_CONSTRUCTOR:
			top = p
		case psi.KindBLOCK:
			switch p.Parent().NumericKind() {
			case psi.KindFUN, psi.KindPROPERTY_ACCESSOR, psi.KindCLASS_INITIALIZER, psi.KindSECONDARY_CONSTRUCTOR:
				body = p
			}
		}
	}
	// The outermost body decides: a local declaration's callers are all
	// inside it.
	if !top.Valid() || !body.Valid() || !SkippedBody(body) {
		l.lost.Decls = true
		return
	}
	if top.NumericKind() == psi.KindCLASS_INITIALIZER {
		// An init block shares the control flow of the class's property
		// initializers.
		top = top.Parent().Parent()
	}
	if l.lostTops == nil {
		l.lostTops = map[psi.NodeID]bool{}
	}
	if !l.lostTops[top.ID()] {
		l.lostTops[top.ID()] = true
		l.lost.Bodies = append(l.lost.Bodies, syntax.Span{From: l.pos(top), To: l.end(top)})
	}
}

// inertError reports whether n is an error element of tokens alone.
func inertError(n psi.NodeRef) bool {
	if n.NumericKind() != psi.KindERROR_ELEMENT {
		return false
	}
	for id := n.ID() + 1; id < n.SubtreeEnd(); id++ {
		if !n.ContainingFile().Node(id).IsLeaf() {
			return false
		}
	}
	return true
}

// attempt runs lower, and reports whether it finished. If it bails out,
// the error is recorded.
func (l *lowerer) attempt(lower func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, isBailout := r.(bailout); !isBailout {
				panic(r)
			}
			if k := len(l.errs); k == 0 || *l.errs[k-1] != *l.err {
				l.errs = append(l.errs, l.err)
			}
			ok = false
		}
	}()
	lower()
	return true
}

// ---- tree helpers ----

// kids returns n's children that aren't trivia.
func kids(n psi.NodeRef) []psi.NodeRef {
	var out []psi.NodeRef
	for c := n.FirstChild(); c.Valid(); c = c.NextSibling() {
		if !c.IsTrivia() {
			out = append(out, c)
		}
	}
	return out
}

// first returns n's first child that isn't trivia.
func first(n psi.NodeRef) psi.NodeRef {
	c := n.FirstChild()
	for c.Valid() && c.IsTrivia() {
		c = c.NextSibling()
	}
	return c
}

// next returns the first sibling after n that isn't trivia.
func next(n psi.NodeRef) psi.NodeRef {
	c := n.NextSibling()
	for c.Valid() && c.IsTrivia() {
		c = c.NextSibling()
	}
	return c
}

// prev returns the first sibling before n that isn't trivia.
func prev(n psi.NodeRef) psi.NodeRef {
	c := n.PreviousSibling()
	for c.Valid() && c.IsTrivia() {
		c = c.PreviousSibling()
	}
	return c
}

// child returns n's first child of kind k.
func child(n psi.NodeRef, k psi.Kind) psi.NodeRef { return n.ChildKind(k) }

// has reports whether n has a child of kind k.
func has(n psi.NodeRef, k psi.Kind) bool { return n.ChildKind(k).Valid() }

// childAfter returns the first child of n after the first child of kind
// after that isn't trivia.
func childAfter(n psi.NodeRef, after psi.Kind) psi.NodeRef {
	c := n.ChildKind(after)
	if !c.Valid() {
		return psi.NodeRef{}
	}
	return next(c)
}

// ident returns the text of an IDENTIFIER leaf without backticks.
// underscoreRef reports leaf t, a name in a reference, if it is all
// underscores and not in backticks, as kc's parser does.
func (l *lowerer) underscoreRef(t psi.NodeRef) {
	if s := t.Text(); s != "" && strings.Trim(s, "_") == "" {
		l.errorLater(l.pos(t), "names _, __, ___, ..., can be used only in back-ticks (`_`, `__`, `___`, ...)")
	}
}

// reserved reports name, an IDENTIFIER, if it is only underscores, as
// syntax.ReservedName does.
func (l *lowerer) reserved(name psi.NodeRef, unnamed bool) {
	if name.Valid() {
		syntax.ReservedName(ident(name), strings.HasPrefix(name.Text(), "`"), unnamed, l.pos(name), l)
	}
}

func ident(n psi.NodeRef) string {
	s := n.Text()
	if len(s) >= 2 && s[0] == '`' && s[len(s)-1] == '`' {
		return s[1 : len(s)-1]
	}
	return s
}

// newlineBetween reports whether there is a line break between nodes a
// and b, siblings or not.
func (l *lowerer) newlineBetween(a, b psi.NodeRef) bool {
	return strings.Contains(l.src[a.Range().End:l.tokenStart(b)], "\n")
}

// isExpr reports whether n is an expression node.
func isExpr(n psi.NodeRef) bool { return exprKinds[n.NumericKind()] }

var exprKinds = func() map[psi.Kind]bool {
	m := map[psi.Kind]bool{}
	for _, k := range []psi.Kind{
		psi.KindREFERENCE_EXPRESSION, psi.KindDOT_QUALIFIED_EXPRESSION, psi.KindSAFE_ACCESS_EXPRESSION,
		psi.KindERROR_SAFE_ACCESS_EXPRESSION, psi.KindCALL_EXPRESSION, psi.KindBINARY_EXPRESSION, psi.KindBINARY_WITH_TYPE, psi.KindIS_EXPRESSION,
		psi.KindPREFIX_EXPRESSION, psi.KindPOSTFIX_EXPRESSION, psi.KindPARENTHESIZED, psi.KindINTEGER_CONSTANT,
		psi.KindFLOAT_CONSTANT, psi.KindCHARACTER_CONSTANT, psi.KindBOOLEAN_CONSTANT, psi.KindNULL,
		psi.KindSTRING_TEMPLATE, psi.KindTHIS_EXPRESSION, psi.KindSUPER_EXPRESSION, psi.KindIF, psi.KindWHEN,
		psi.KindTRY, psi.KindFOR, psi.KindWHILE, psi.KindDO_WHILE, psi.KindRETURN, psi.KindBREAK,
		psi.KindCONTINUE, psi.KindTHROW, psi.KindLAMBDA_EXPRESSION, psi.KindANNOTATED_EXPRESSION,
		psi.KindLABELED_EXPRESSION, psi.KindARRAY_ACCESS_EXPRESSION, psi.KindCLASS_LITERAL_EXPRESSION,
		psi.KindCALLABLE_REFERENCE_EXPRESSION, psi.KindOBJECT_LITERAL, psi.KindCOLLECTION_LITERAL_EXPRESSION,
		psi.KindFUN, psi.KindBLOCK, psi.KindENUM_ENTRY_SUPERCLASS_REFERENCE_EXPRESSION,
		// Declarations where an expression is expected: see declExpr.
		psi.KindCLASS, psi.KindOBJECT_DECLARATION,
	} {
		m[k] = true
	}
	return m
}()

// exprChild returns n's first child that is an expression.
func exprChild(n psi.NodeRef) psi.NodeRef {
	for c := n.FirstChild(); c.Valid(); c = c.NextSibling() {
		if isExpr(c) {
			return c
		}
	}
	return psi.NodeRef{}
}

// exprAfter returns the first expression child of n after its first
// child of kind k.
func exprAfter(n psi.NodeRef, k psi.Kind) psi.NodeRef {
	c := n.ChildKind(k)
	if !c.Valid() {
		return psi.NodeRef{}
	}
	for c = c.NextSibling(); c.Valid(); c = c.NextSibling() {
		if isExpr(c) {
			return c
		}
	}
	return psi.NodeRef{}
}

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
	s           *tree
	src         string
	path        string
	lines       []int32 // the offsets at which lines start (Snapshot.LineStarts)
	// line is the index in lines of the line posAt found last.
	line int
	prov map[any]psi.NodeID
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
	errorIDs []nodeID

	annotated map[any][]syntax.Annotation
	// propTypeArgs are File.PropTypeArgs.
	propTypeArgs map[syntax.Expr]syntax.Pos
	// propTypeArgLists are File.PropTypeArgLists.
	propTypeArgLists map[syntax.Expr][]*syntax.TypeArg
	// qualTypeArgs are File.QualifierTypeArgs.
	qualTypeArgs map[syntax.Expr]syntax.Pos
	// missingOps are File.MissingOperands.
	missingOps map[syntax.Expr]bool
	anonFuns   int

	// attempts is the depth of attempt calls. While it is above 0, the
	// writes to the maps above are logged in annUndo and exprUndo, so a
	// bailout can take back those of the nodes it drops.
	attempts int
	annUndo  []annUndo
	exprUndo []syntax.Expr

	// hoisted are the ANNOTATED_EXPRESSIONs whose annotations were
	// lowered as their statement's.
	hoisted map[nodeID]bool

	// carry is the companion object name detachName left as a modifier
	// of the next member.
	carry nref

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
	lostTops map[nodeID]bool
	// signatures is set by Signatures: the bodies SkippedBody names are
	// lowered empty.
	signatures bool
}

// File lowers a psi snapshot to kc's AST, as syntax.ParseAll parses the
// same source: after an error in a declaration, it goes on with the next
// one, so it returns the first error of each declaration that fails.
func File(s *psi.Snapshot) (*syntax.File, *Provenance, []*syntax.Error) {
	t := treeOf(s)
	defer t.release()
	return lowerFile(t, s.Path(), false, false, false)
}

// FileRecovering lowers a file with syntax errors to check as much of it
// as kotlinc does: as File, but an error in a statement of a block, a
// psi error element or a construct kc doesn't lower, drops only that
// statement rather than its whole declaration. A local variable dropped
// this way is kept with an invalid type, so its uses resolve without
// errors of their own. The file is for checking only, never for code.
func FileRecovering(s *psi.Snapshot) (*syntax.File, *Provenance, []*syntax.Error) {
	t := treeOf(s)
	defer t.release()
	return lowerFile(t, s.Path(), true, false, false)
}

// Signatures lowers a file as FileRecovering does, but for the block
// bodies SkippedBody names, which are lowered empty: what a check of the
// other files that doesn't check this one (check.Options.Only) needs of
// it. The errors in the bodies it leaves out aren't found.
func Signatures(s *psi.Snapshot) (*syntax.File, *Provenance, []*syntax.Error) {
	t := treeOf(s)
	defer t.release()
	return lowerFile(t, s.Path(), true, true, false)
}

// SkippedBody reports whether n is a block body that Signatures lowers
// empty: that of a function, property accessor, class initializer or
// secondary constructor, but for an inline function's or accessor's,
// which the checker inlines into its callers, and one that starts with a
// contract, which narrows its callers' types.
func SkippedBody(n psi.NodeRef) bool { return skippedBody(n) }

// treeNode is what skippedBody needs of a node: psi's or lowering's.
type treeNode[N any] interface {
	Valid() bool
	NumericKind() psi.Kind
	Parent() N
	ChildKind(psi.Kind) N
	FirstChild() N
	NextSibling() N
	IsTrivia() bool
	IsLeaf() bool
	Text() string
}

func skippedBody[N treeNode[N]](n N) bool {
	if n.NumericKind() != psi.KindBLOCK {
		return false
	}
	p := n.Parent()
	inline := func(n N) bool {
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

// Compile lowers a compile-mode snapshot (psimode.Options.Compile) of a
// file without syntax errors, as File does but without provenance.
func Compile(s *psi.Snapshot) (*syntax.File, []*syntax.Error) {
	t := treeOf(s)
	f, _, errs := lowerFile(t, s.Path(), false, false, true)
	t.release()
	return f, errs
}

// lowerFile lowers s; with compile set, it records no provenance.
func lowerFile(s *tree, path string, recovering, signatures, compile bool) (*syntax.File, *Provenance, []*syntax.Error) {
	l := &lowerer{recovering: recovering, signatures: signatures, s: s, src: s.Source(), path: path, lines: s.lines, hoisted: map[nodeID]bool{}}
	if !compile {
		l.prov, l.annots, l.negated = map[any]psi.NodeID{}, map[syntax.Pos]psi.NodeID{}, map[psi.NodeID]*syntax.IntLit{}
	}
	if len(s.Diagnostics()) > 0 {
		// Every ERROR_ELEMENT has a diagnostic.
		for id := nodeID(1); int(id) <= s.NodeCount(); id++ {
			if s.Node(id).NumericKind() == psi.KindERROR_ELEMENT {
				l.errorIDs = append(l.errorIDs, id)
			}
		}
	}
	f := l.file(s.root())
	f.Lines = len(l.lines)
	if len(l.errs) == 0 && !signatures {
		// Every error element is under a declaration that reports it;
		// this keeps a file with one from ever lowering cleanly.
		for _, id := range l.errorIDs {
			if e := s.Node(id); !l.recoverable(e) && !(recovering && nonLocalDestructuring(e)) {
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
	syntax.ResolveReturnLabels(f, l.deadLabels)
	syntax.FinishFile(f, l.path)
	if l.prov == nil {
		return f, nil, l.errs
	}
	return f, &Provenance{l.prov, l.annots, l.negated}, l.errs
}

// record notes that AST node x comes from n, and returns x.
func record[T any](l *lowerer, x T, n nref) T {
	if l.prov != nil {
		l.prov[x] = n.psiID()
	}
	return x
}

// ---- positions ----

// posAt returns the position of byte offset off: lines count '\n's and
// columns bytes.
func (l *lowerer) posAt(off int) syntax.Pos {
	// Positions are mostly asked for in source order: try the line found
	// last, and the next.
	i := l.line
	if !(i < len(l.lines) && int(l.lines[i]) <= off && (i+1 == len(l.lines) || int(l.lines[i+1]) > off)) {
		if i+2 <= len(l.lines) && int(l.lines[i+1]) <= off && (i+2 == len(l.lines) || int(l.lines[i+2]) > off) {
			i++
		} else {
			i = sort.Search(len(l.lines), func(i int) bool { return int(l.lines[i]) > off }) - 1
		}
	}
	l.line = i
	return syntax.Pos{Line: i + 1, Col: off - int(l.lines[i]) + 1}
}

// pos returns the position of n's first token: its first leaf that isn't
// trivia, or, for a node without one, the first after it.
func (l *lowerer) pos(n nref) syntax.Pos {
	return l.posAt(l.tokenStart(n))
}

func (l *lowerer) tokenStart(n nref) int {
	if !n.Valid() {
		return l.s.tokenStart(0) // as for psi's, from the first node
	}
	return l.s.tokenStart(n.get().Tok)
}

// tokenStartFrom returns the offset of the first token at or after node
// id in preorder, or the end of the source.
func (l *lowerer) tokenStartFrom(from nodeID) int {
	if int(from) > l.s.NodeCount() {
		return len(l.src)
	}
	if from < 1 {
		from = 1
	}
	return l.s.tokenStart(l.s.Node(from).get().Tok)
}

// labeledKeywords are the expressions whose keyword kc scans together
// with the label after it.
var labeledKeywords = kindSet{
	psi.KindTHIS_EXPRESSION: true, psi.KindSUPER_EXPRESSION: true, psi.KindRETURN: true,
	psi.KindBREAK: true, psi.KindCONTINUE: true,
}

// lastTok returns the position of n's last token: its last leaf that
// isn't trivia or a semicolon. kc scans a string template as one token,
// and a keyword with its label, this@L, as another, so a leaf inside
// one stands for the whole.
func (l *lowerer) lastTok(n nref) syntax.Pos {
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
func (l *lowerer) end(n nref) syntax.Pos { return l.posAt(n.Range().End) }

// ---- errors ----

func (l *lowerer) failAt(pos syntax.Pos, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	l.err = &syntax.Error{File: l.path, Pos: pos, Msg: msg, Name: syntax.ErrorName(msg)}
	panic(bailout{})
}

func (l *lowerer) fail(n nref, format string, args ...any) {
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
func (l *lowerer) unexpected(n nref) {
	if !n.Valid() {
		l.failAt(l.posAt(len(l.src)), "unexpected end of file")
	}
	l.fail(n, "unexpected %s", strings.ToLower(n.Kind()))
}

// syntaxError fails if n contains a psi syntax error, with its message.
// Errors inside a class body under n don't count: each member of a body
// is lowered with decl, which reports them, so the class keeps its other
// members.
func (l *lowerer) syntaxError(n nref) {
	lo, hi := n.ID(), n.SubtreeEnd()
	i := sort.Search(len(l.errorIDs), func(i int) bool { return l.errorIDs[i] >= lo })
	for ; i < len(l.errorIDs) && l.errorIDs[i] < hi; i++ {
		e := l.s.Node(l.errorIDs[i])
		if l.inBody(e, n) || l.recoverable(e) || l.recovering && (l.inBlock(e, n) || l.inWhenEntry(e, n) || missingRange(e) || missingCtorKeyword(e) || emptyArgument(e) || emptyParens(e) || unnamedReturnLabel(e) || missingOperand(e) || whenEntryError(e) || missingTargetColon(e) || emptyIndex(e) || l.emptySelector(e) || missingRParen(e) || errorCallee(e) || nonLocalDestructuring(e) || destructuringClose(e) || namelessTypeParam(e) || missingType(e) || annotatedNothing(e) || missingInitError(e) || namelessRef(e) || namelessFun(e.Parent()) && (!prev(e).Valid() || prev(e).NumericKind() == psi.KindMODIFIER_LIST) && !first(e).Valid()) {
			continue
		}
		l.failSyntax(e)
	}
}

// nonLocalDestructuring reports whether the psi error element e is the
// entries of a destructuring declaration at the top level or in a class
// body, val (a, b) = p, whose initializer the lowering keeps when
// recovering (see lowerer.nonLocalDestructuring).
func nonLocalDestructuring(e nref) bool {
	d := e.Parent()
	if d.NumericKind() != psi.KindDESTRUCTURING_DECLARATION || first(e).NumericKind() != psi.KindLPAR || !has(d, psi.KindEQ) {
		return false
	}
	k := d.Parent().NumericKind()
	return k == psi.KindFILE || k == psi.KindCLASS_BODY
}

// namelessTypeParam reports whether the psi error element e is a type
// parameter's keyword for a name, fun <break> f(), which the lowering
// keeps with no usable name, as FIR does.
func namelessTypeParam(e nref) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && p.NumericKind() == psi.KindTYPE_PARAMETER && !child(p, psi.KindIDENTIFIER).Valid() && !next(e).Valid() && !prev(e).Valid()
}

// destructuringClose reports whether the psi error element e is where a
// destructuring's closing bracket is missing or mistyped, [a, b) -> or
// [a, b -> in a lambda's parameters, whose entries FIR keeps.
func destructuringClose(e nref) bool {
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
func annotatedNothing(e nref) bool {
	p := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid() &&
		p.NumericKind() == psi.KindANNOTATED_EXPRESSION && !exprChild(p).Valid()
}

// namelessRef reports whether the psi node e is the empty error element
// of a callable reference without a receiver or a name, f(::), which the
// lowering keeps as an expression of no type.
func namelessRef(e nref) bool {
	r := e.Parent()
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && !next(e).Valid() && !prev(e).Valid() &&
		r.NumericKind() == psi.KindREFERENCE_EXPRESSION && r.Parent().NumericKind() == psi.KindCALLABLE_REFERENCE_EXPRESSION &&
		prev(r).NumericKind() == psi.KindCOLONCOLON && !prev(prev(r)).Valid()
}

// missingRange reports whether the psi error element e is where a for
// loop's range is missing, for (x in ) or for (x, with stray tokens
// only, which the loop's lowering replaces as FIR does.
func missingRange(e nref) bool {
	p := e.Parent()
	if p.NumericKind() == psi.KindLOOP_RANGE {
		return p.Parent().NumericKind() == psi.KindFOR && !next(e).Valid() && !prev(e).Valid() && inertError(e)
	}
	return p.NumericKind() == psi.KindFOR && !has(p, psi.KindLOOP_RANGE) && inertError(e)
}

// emptyIndex reports whether the psi node e is an empty error element
// among the indices of an indexing expression, a[i, , j], which FIR
// drops, unless it is the last one, a[i, ], which cuts the call short;
// not a missing bracket, a[i.
func emptyIndex(e nref) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || first(e).Valid() || e.Parent().NumericKind() != psi.KindINDICES {
		return false
	}
	k := prev(e).NumericKind()
	return k == psi.KindCOMMA || k == psi.KindLBRACKET
}

// missingTargetColon reports whether the psi error element e is where
// the colon after an annotation's use-site target is missing, @file A or
// @file @A, which FIR takes as @file:A.
func missingTargetColon(e nref) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || e.Parent().NumericKind() != psi.KindANNOTATION_ENTRY || prev(e).NumericKind() != psi.KindANNOTATION_TARGET {
		return false
	}
	c := first(e)
	return !c.Valid() || c.NumericKind() == psi.KindAT && !next(c).Valid()
}

// missingOperand reports whether the psi node e is an error element
// where an operand of a binary operator is missing, a + or ~/ b: empty or
// a stray token, which FIR keeps the operator with.
func missingOperand(e nref) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || e.Parent().NumericKind() != psi.KindBINARY_EXPRESSION {
		return false
	}
	c := first(e)
	return !c.Valid() || c.IsLeaf() && !next(c).Valid()
}

// whenEntryError reports whether the psi error element e is one that
// FIR keeps a when entry with: a stray comma between its conditions,
// a, , b, or its missing arrow, is A, is B with nothing after; the entry's
// lowering skips the one and gives the other an invalid body.
func whenEntryError(e nref) bool {
	if e.NumericKind() != psi.KindERROR_ELEMENT || e.Parent().NumericKind() != psi.KindWHEN_ENTRY {
		return false
	}
	if c := first(e); c.Valid() {
		return c.NumericKind() == psi.KindCOMMA && !next(c).Valid()
	}
	return !next(e).Valid() && !has(e.Parent(), psi.KindARROW)
}

// emptyArgument reports whether the psi node e is an empty error element
// that is all of a value argument, f(g( at the end of a block, which a
// call's lowering replaces with an argument of no type, as FIR does.
func emptyArgument(e nref) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && e.Parent().NumericKind() == psi.KindVALUE_ARGUMENT &&
		!prev(e).Valid() && !next(e).Valid()
}

// emptyParens reports whether the psi node e is the empty error element
// of parentheses with nothing in them, a infix (), which the lowering
// keeps as an expression of no type.
func emptyParens(e nref) bool {
	return e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() && e.Parent().NumericKind() == psi.KindPARENTHESIZED &&
		prev(e).NumericKind() == psi.KindLPAR && next(e).NumericKind() == psi.KindRPAR
}

// unnamedReturnLabel reports whether the psi node e is the error element
// of a return's label without a name, return@ x, which FIR keeps as a
// return without a label.
func unnamedReturnLabel(e nref) bool {
	c := first(e)
	return e.NumericKind() == psi.KindERROR_ELEMENT && e.Parent().NumericKind() == psi.KindRETURN &&
		c.NumericKind() == psi.KindAT && !next(c).Valid()
}

// missingRParen reports whether the psi node e is the empty error
// element where the closing parenthesis of a parenthesized expression or
// of an argument list is missing, f((a at the end of a block, which
// changes nothing.
func missingRParen(e nref) bool {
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
func errorCallee(e nref) bool {
	c := e.Parent()
	return inertError(e) && !prev(e).Valid() && c.NumericKind() == psi.KindCALL_EXPRESSION && !exprChild(c).Valid() &&
		(has(c, psi.KindVALUE_ARGUMENT_LIST) || has(c, psi.KindLAMBDA_ARGUMENT))
}

// missingInit reports whether the psi node n, a PROPERTY or a FUN, has
// an = with nothing after it but psi's empty error element, val x: Int =
// or fun f(): Int =, which FIR builds without an initializer or a body.
func missingInit(n nref) bool {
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
func missingInitError(e nref) bool {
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
func namelessFun(n nref) bool {
	e := first(n)
	if e.NumericKind() == psi.KindMODIFIER_LIST {
		e = next(e)
	}
	return n.NumericKind() == psi.KindFUN && e.NumericKind() == psi.KindERROR_ELEMENT && !first(e).Valid() &&
		next(e).NumericKind() == psi.KindBLOCK && !next(next(e)).Valid()
}

// emptySelector reports whether the psi node e is the empty error element
// of a qualified expression without its selector, f()., whose lowering
// keeps the receiver as FIR does. A receiver of names only may be a
// package or a class, which FIR resolves differently, and isn't kept,
// but in a string template.
func (l *lowerer) emptySelector(e nref) bool {
	p := e.Parent()
	if e.NumericKind() != psi.KindERROR_ELEMENT || first(e).Valid() || next(e).Valid() ||
		p.NumericKind() != psi.KindDOT_QUALIFIED_EXPRESSION && p.NumericKind() != psi.KindSAFE_ACCESS_EXPRESSION {
		return false
	}
	if k := prev(e).NumericKind(); k != psi.KindDOT && k != psi.KindSAFE_ACCESS {
		return false
	}
	x := exprChild(p)
	if p.Parent().NumericKind() == psi.KindLONG_STRING_TEMPLATE_ENTRY && x.NumericKind() == psi.KindREFERENCE_EXPRESSION {
		// But a single name in a template, "${buf.}", which kotlinc
		// resolves as a value.
		return true
	}
	for x.NumericKind() == psi.KindDOT_QUALIFIED_EXPRESSION {
		ops := l.operands(x)
		if len(ops) != 2 || ops[1].NumericKind() != psi.KindREFERENCE_EXPRESSION {
			return true
		}
		x = ops[0]
	}
	return x.Valid() && x.NumericKind() != psi.KindREFERENCE_EXPRESSION
}

// missingCtorKeyword reports whether the psi error element e is where
// a primary constructor's constructor keyword and parameters are
// missing after its modifiers, class A @Anno {}, which the class's
// lowering keeps as FIR does.
func missingCtorKeyword(e nref) bool {
	pc := prev(e)
	return e.Parent().NumericKind() == psi.KindCLASS && !first(e).Valid() && pc.NumericKind() == psi.KindPRIMARY_CONSTRUCTOR &&
		!has(pc, psi.KindVALUE_PARAMETER_LIST) && !has(pc, psi.KindCONSTRUCTOR_KEYWORD) && has(pc, psi.KindMODIFIER_LIST)
}

// recoverable reports whether the psi error element e leaves its
// declaration whole: a value parameter written without its type, which
// paramType gives an invalid type and reports, an object declaration
// without its name, which class names as FIR does and reports, an enum
// class written without its class keyword (enum Color { RED }), which
// class keeps as FIR does and reports, or a property type's unclosed type
// argument list, which prop keeps as far as it parsed, as FIR does, and
// reports.
func (l *lowerer) recoverable(e nref) bool {
	p := e.Parent()
	if l.unclosedPropType(e) {
		return true
	}
	if p.NumericKind() == psi.KindOBJECT_DECLARATION && !first(e).Valid() && !has(p, psi.KindIDENTIFIER) {
		return true
	}
	if enumWithoutKeyword(p) && !first(e).Valid() {
		return true
	}
	if l.unnamedSubject(p) {
		return true
	}
	if namelessCtorParam(p) && prev(e).Valid() {
		return true
	}
	if p.NumericKind() == psi.KindVALUE_PARAMETER && l.emptyParam(p) && p.Parent().NumericKind() == psi.KindVALUE_PARAMETER_LIST &&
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

// unnamedSubject reports whether n is the PROPERTY of a when subject
// written without its name, when (val = x), which psi reports missing.
// when keeps x as its subject, as FIR does, and reports the error.
func (l *lowerer) unnamedSubject(n nref) bool {
	if n.NumericKind() != psi.KindPROPERTY || n.Parent().NumericKind() != psi.KindWHEN || has(n, psi.KindIDENTIFIER) || !has(n, psi.KindEQ) {
		return false
	}
	errs := 0
	for _, c := range l.kids(n) {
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
func enumWithoutKeyword(n nref) bool {
	return n.NumericKind() == psi.KindCLASS && !has(n, psi.KindCLASS_KEYWORD) && !has(n, psi.KindINTERFACE_KEYWORD) &&
		has(n, psi.KindIDENTIFIER) && has(child(n, psi.KindMODIFIER_LIST), psi.KindENUM_KEYWORD)
}

// unclosedPropType reports whether the psi error element e is a property
// type's unclosed type argument list, Bar<out P in val x: Bar<out P!!>, or
// the rest of the property after that type, which psi leaves in one error
// element.
func (l *lowerer) unclosedPropType(e nref) bool {
	p := e.Parent()
	if p.NumericKind() == psi.KindPROPERTY {
		t := prev(e)
		return t.NumericKind() == psi.KindTYPE_REFERENCE && l.unclosedTypeArgs(t).Valid()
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
func (l *lowerer) unclosedTypeArgs(t nref) nref {
	var found nref
	var walk func(n nref)
	walk = func(n nref) {
		for _, c := range l.kids(n) {
			if found.Valid() {
				return
			}
			if c.NumericKind() == psi.KindERROR_ELEMENT && n.NumericKind() == psi.KindTYPE_ARGUMENT_LIST && l.unclosedPropType(c) {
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
func (l *lowerer) inBlock(e, n nref) bool {
	for p := e.Parent(); p.Valid() && p.ID() > n.ID(); p = p.Parent() {
		if p.NumericKind() == psi.KindBLOCK {
			return true
		}
	}
	return false
}

// inWhenEntry reports whether e is inside a WHEN_ENTRY strictly under n,
// which when lowers on its own when recovering.
func (l *lowerer) inWhenEntry(e, n nref) bool {
	for p := e.Parent(); p.Valid() && p.ID() > n.ID(); p = p.Parent() {
		if p.NumericKind() == psi.KindWHEN_ENTRY {
			return true
		}
	}
	return false
}

// inBody reports whether e is inside a CLASS_BODY strictly under n.
func (l *lowerer) inBody(e, n nref) bool {
	for p := e.Parent(); p.Valid() && p.ID() > n.ID(); p = p.Parent() {
		if p.NumericKind() == psi.KindCLASS_BODY {
			return true
		}
	}
	return false
}

// failSyntax fails on the psi error element e, with its message.
func (l *lowerer) failSyntax(e nref) {
	pos, msg := l.syntaxMessage(e)
	l.failAt(pos, "%s", msg)
}

// syntaxMessage returns the position and message of the psi error
// element e.
func (l *lowerer) syntaxMessage(e nref) (syntax.Pos, string) {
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
func (l *lowerer) decl(n nref, lower func()) {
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
func (l *lowerer) lose(n nref) {
	if !l.recovering || inertError(n) {
		return
	}
	l.lost.Dropped = append(l.lost.Dropped, syntax.Span{From: l.pos(n), To: l.end(n)})
	var top, body nref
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
	if !top.Valid() || !body.Valid() || !skippedBody(body) {
		l.lost.Decls = true
		return
	}
	if top.NumericKind() == psi.KindCLASS_INITIALIZER {
		// An init block shares the control flow of the class's property
		// initializers.
		top = top.Parent().Parent()
	}
	if l.lostTops == nil {
		l.lostTops = map[nodeID]bool{}
	}
	if !l.lostTops[top.ID()] {
		l.lostTops[top.ID()] = true
		l.lost.Bodies = append(l.lost.Bodies, syntax.Span{From: l.pos(top), To: l.end(top)})
	}
}

// inertError reports whether n is an error element of tokens alone.
func inertError(n nref) bool {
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
// the error is recorded, and what lower wrote to the file's maps
// (Annotated, PropTypeArgs and the like) is taken back: those entries
// are of nodes that aren't in the tree.
func (l *lowerer) attempt(lower func()) (ok bool) {
	anns, exprs := len(l.annUndo), len(l.exprUndo)
	l.attempts++
	defer func() {
		r := recover()
		if r != nil {
			if _, isBailout := r.(bailout); !isBailout {
				l.attempts--
				panic(r)
			}
			if k := len(l.errs); k == 0 || *l.errs[k-1] != *l.err {
				l.errs = append(l.errs, l.err)
			}
			l.undo(anns, exprs)
			ok = false
		}
		if l.attempts--; l.attempts == 0 {
			clear(l.annUndo)
			l.annUndo, l.exprUndo = l.annUndo[:0], l.exprUndo[:0]
		}
	}()
	lower()
	return true
}

// annUndo is how to take back a write to an annotation map: m[key] was
// old, or missing if !had.
type annUndo struct {
	m   map[any][]syntax.Annotation
	key any
	old []syntax.Annotation
	had bool
}

// annotate is syntax.Annotate of the lowerer's annotations, logged for
// attempt.
func (l *lowerer) annotate(n any, as []syntax.Annotation) {
	if len(as) == 0 {
		return
	}
	if l.attempts > 0 {
		if l.annotated == nil {
			l.annotated = map[any][]syntax.Annotation{}
		}
		old, had := l.annotated[n]
		l.annUndo = append(l.annUndo, annUndo{l.annotated, n, old, had})
	}
	syntax.Annotate(&l.annotated, n, as)
}

// noteExprKey logs, for attempt, that x was made a key of the maps of
// expressions (missingOps, qualTypeArgs, propTypeArgs and
// propTypeArgLists). x is a new node, so it had no entry before.
func (l *lowerer) noteExprKey(x syntax.Expr) {
	if l.attempts > 0 {
		l.exprUndo = append(l.exprUndo, x)
	}
}

// undo takes back the map writes logged after the first anns and exprs.
func (l *lowerer) undo(anns, exprs int) {
	for i := len(l.annUndo) - 1; i >= anns; i-- {
		u := l.annUndo[i]
		if u.had {
			u.m[u.key] = u.old
		} else {
			delete(u.m, u.key)
		}
	}
	clear(l.annUndo[anns:])
	l.annUndo = l.annUndo[:anns]
	for _, x := range l.exprUndo[exprs:] {
		delete(l.missingOps, x)
		delete(l.qualTypeArgs, x)
		delete(l.propTypeArgs, x)
		delete(l.propTypeArgLists, x)
	}
	l.exprUndo = l.exprUndo[:exprs]
}

// ---- tree helpers ----

// kids returns n's children that aren't trivia.
func (l *lowerer) kids(n nref) []nref { return n.kids() }

// first returns n's first child that isn't trivia.
func first(n nref) nref {
	c := n.FirstChild()
	for c.Valid() && c.IsTrivia() {
		c = c.NextSibling()
	}
	return c
}

// next returns the first sibling after n that isn't trivia.
func next(n nref) nref {
	c := n.NextSibling()
	for c.Valid() && c.IsTrivia() {
		c = c.NextSibling()
	}
	return c
}

// prev returns the first sibling before n that isn't trivia.
func prev(n nref) nref {
	c := n.PreviousSibling()
	for c.Valid() && c.IsTrivia() {
		c = c.PreviousSibling()
	}
	return c
}

// child returns n's first child of kind k.
func child(n nref, k psi.Kind) nref { return n.ChildKind(k) }

// has reports whether n has a child of kind k.
func has(n nref, k psi.Kind) bool { return n.ChildKind(k).Valid() }

// childAfter returns the first child of n after the first child of kind
// after that isn't trivia.
func childAfter(n nref, after psi.Kind) nref {
	c := n.ChildKind(after)
	if !c.Valid() {
		return nref{}
	}
	return next(c)
}

// ident returns the text of an IDENTIFIER leaf without backticks.
// underscoreRef reports leaf t, a name in a reference, if it is all
// underscores and not in backticks, as kc's parser does.
func (l *lowerer) underscoreRef(t nref) {
	if s := t.Text(); s != "" && strings.Trim(s, "_") == "" {
		l.errorLater(l.pos(t), "names _, __, ___, ..., can be used only in back-ticks (`_`, `__`, `___`, ...)")
	}
}

// reserved reports name, an IDENTIFIER, if it is only underscores, as
// syntax.ReservedName does.
func (l *lowerer) reserved(name nref, unnamed bool) {
	if name.Valid() {
		syntax.ReservedName(ident(name), strings.HasPrefix(name.Text(), "`"), unnamed, l.pos(name), l)
	}
}

func ident(n nref) string {
	s := n.Text()
	if len(s) >= 2 && s[0] == '`' && s[len(s)-1] == '`' {
		return s[1 : len(s)-1]
	}
	return s
}

// newlineBetween reports whether there is a line break between nodes a
// and b, siblings or not.
func (l *lowerer) newlineBetween(a, b nref) bool {
	return strings.Contains(l.src[a.Range().End:l.tokenStart(b)], "\n")
}

// isExpr reports whether n is an expression node.
func isExpr(n nref) bool { return exprKinds[n.NumericKind()] }

var exprKinds = func() *kindSet {
	m := new(kindSet)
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

// kindSet is a set of kinds; kindMap maps kinds to AST kinds, 0 (EOF)
// for none.
type (
	kindSet [psi.KindCount]bool
	kindMap [psi.KindCount]syntax.Kind
)

// exprChild returns n's first child that is an expression.
func exprChild(n nref) nref {
	for c := n.FirstChild(); c.Valid(); c = c.NextSibling() {
		if isExpr(c) {
			return c
		}
	}
	return nref{}
}

// exprAfter returns the first expression child of n after its first
// child of kind k.
func exprAfter(n nref, k psi.Kind) nref {
	c := n.ChildKind(k)
	if !c.Valid() {
		return nref{}
	}
	for c = c.NextSibling(); c.Valid(); c = c.NextSibling() {
		if isExpr(c) {
			return c
		}
	}
	return nref{}
}

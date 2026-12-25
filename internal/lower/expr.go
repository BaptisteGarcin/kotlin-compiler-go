package lower

import (
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// binaryOps maps the operator leaves of binary expressions to kc's
// operator kinds.
var binaryOps = map[psi.Kind]syntax.Kind{
	psi.KindPLUS: syntax.PLUS, psi.KindMINUS: syntax.MINUS, psi.KindMUL: syntax.STAR,
	psi.KindDIV: syntax.SLASH, psi.KindPERC: syntax.PERCENT, psi.KindRANGE: syntax.RANGE,
	psi.KindRANGE_UNTIL: syntax.RANGE_LT, psi.KindEQEQ: syntax.EQ, psi.KindEXCLEQ: syntax.NE,
	psi.KindEQEQEQ: syntax.EQ_EQ_EQ, psi.KindEXCLEQEQ: syntax.NOT_EQ_EQ, psi.KindLT: syntax.LT,
	psi.KindGT: syntax.GT, psi.KindLTEQ: syntax.LE, psi.KindGTEQ: syntax.GE, psi.KindANDAND: syntax.AND,
	psi.KindOROR: syntax.OR, psi.KindELVIS: syntax.ELVIS, psi.KindIN_KEYWORD: syntax.IN,
	psi.KindNOT_IN: syntax.NOT_IN,
}

// assignOps maps the operator leaves of assignments to kc's.
var assignOps = map[psi.Kind]syntax.Kind{
	psi.KindEQ: syntax.ASSIGN, psi.KindPLUSEQ: syntax.PLUS_EQ, psi.KindMINUSEQ: syntax.MINUS_EQ,
	psi.KindMULTEQ: syntax.STAR_EQ, psi.KindDIVEQ: syntax.SLASH_EQ, psi.KindPERCEQ: syntax.PERCENT_EQ,
}

var prefixOps = map[psi.Kind]syntax.Kind{
	psi.KindMINUS: syntax.MINUS, psi.KindPLUS: syntax.PLUS, psi.KindEXCL: syntax.NOT,
	psi.KindPLUSPLUS: syntax.INC, psi.KindMINUSMINUS: syntax.DEC,
}

// opOf returns the operator leaf of an expression's OPERATION_REFERENCE.
func opOf(n psi.NodeRef) psi.NodeRef { return first(child(n, psi.KindOPERATION_REFERENCE)) }

// operands returns the expression children of n.
func operands(n psi.NodeRef) []psi.NodeRef {
	var out []psi.NodeRef
	for _, c := range kids(n) {
		if isExpr(c) {
			out = append(out, c)
		}
	}
	return out
}

// expr lowers an expression.
func (l *lowerer) expr(n psi.NodeRef) syntax.Expr {
	if !n.Valid() {
		l.failAt(l.posAt(len(l.src)), "expected an expression")
	}
	if k := n.NumericKind(); k == psi.KindCLASS || k == psi.KindOBJECT_DECLARATION {
		return l.declExpr(n) // whose wrapper is no psi node's
	}
	if n.NumericKind() == psi.KindPROPERTY && l.recovering {
		return l.propExpr(n)
	}
	if n.NumericKind() == psi.KindTYPEALIAS && l.recovering {
		return l.localTypeAlias(n) // an expression of no type
	}
	if l.recovering && missingOperand(n) {
		return l.missingOperandExpr(n)
	}
	if k := n.NumericKind(); l.recovering && (k == psi.KindWHILE || k == psi.KindDO_WHILE || k == psi.KindFOR) {
		return l.loopExpr(n)
	}
	x := l.expr1(n)
	if _, ok := l.prov[x]; !ok {
		l.prov[x] = n.ID()
	}
	return x
}

// propExpr lowers a local property where an expression is expected,
// (val x) = y, which TreeErrors reports: as declExpr, it is kept as FIR
// keeps it, a local variable in a lambda, the expression of no type, so
// that the code around it is checked.
func (l *lowerer) propExpr(n psi.NodeRef) syntax.Expr {
	v := l.localVar(n)
	p := l.pos(n)
	lam := &syntax.Lambda{Body: &syntax.Block{P: p, Stmts: []syntax.Stmt{v}}}
	lam.P = p
	return &syntax.As{P: p, X: lam, Ref: &syntax.TypeRef{P: p, Known: &types.InvalidType}}
}

// assignExpr lowers an assignment where an expression is expected,
// val x = f() = 2, which TreeErrors reports: as propExpr, it is kept as
// FIR keeps it, an assignment in a lambda, the expression of no type, so
// that both its sides are checked.
func (l *lowerer) assignExpr(n psi.NodeRef) syntax.Expr {
	st := l.stmt(n)
	p := l.pos(n)
	lam := &syntax.Lambda{Body: &syntax.Block{P: p, Stmts: []syntax.Stmt{st}}}
	lam.P = p
	return &syntax.As{P: p, X: lam, Ref: &syntax.TypeRef{P: p, Known: &types.InvalidType}}
}

// loopExpr lowers a loop where an expression is expected, fun f() =
// for (i in 10) {}, which TreeErrors reports. Recovering, it is kept as
// FIR keeps it, so that the loop is checked: ITERATOR_MISSING on 10 in K2
// (ForbidStatementAsDirectFunctionBody.kt). FIR's for is a block, of type
// Unit (val s: String = for ... is INITIALIZER_TYPE_MISMATCH), and its
// while and do-while loops are of no type: a when with only an else
// branch, which runs in place, cast to no type for these.
func (l *lowerer) loopExpr(n psi.NodeRef) syntax.Expr {
	p := l.pos(n)
	w := &syntax.When{Branches: []*syntax.WhenBranch{{P: p, Else: true, Body: &syntax.Block{P: p, Stmts: []syntax.Stmt{l.stmt(n)}}}}}
	w.P = p
	if n.NumericKind() == psi.KindFOR {
		return w
	}
	return &syntax.As{P: p, X: w, Ref: &syntax.TypeRef{P: p, Known: &types.InvalidType}}
}

// declExpr lowers a class or object declaration where an expression is
// expected, fun f() = class C {}, which TreeErrors reports. Recovering,
// it is kept as FIR keeps it, and checked as a local class: in a lambda,
// the expression of no type.
func (l *lowerer) declExpr(n psi.NodeRef) syntax.Expr {
	if !l.recovering {
		l.fail(n, "expected an expression, found a declaration")
	}
	as, m, _, _ := l.stmtModifiers(n)
	lc := l.localClass(n, m)
	lc.Annotations = append(as, lc.Annotations...)
	record(l, lc, n)
	p := l.pos(n)
	lam := &syntax.Lambda{Body: &syntax.Block{P: p, Stmts: []syntax.Stmt{lc}}}
	lam.P = p
	return &syntax.As{P: p, X: lam, Ref: &syntax.TypeRef{P: p, Known: &types.InvalidType}}
}

func (l *lowerer) expr1(n psi.NodeRef) syntax.Expr {
	switch n.NumericKind() {
	case psi.KindREFERENCE_EXPRESSION:
		return l.ident(n)
	case psi.KindPARENTHESIZED:
		if e := next(first(n)); l.recovering && emptyParens(e) {
			// (): as FIR, an error expression, whose members are
			// reported, () * a.
			return syntax.InvalidMembers(l.pos(e))
		}
		e := exprChild(n)
		if pd := child(n, psi.KindPROPERTY); !e.Valid() && pd.Valid() && l.recovering {
			e = pd // (val x) = y: see propExpr
		}
		x := l.expr(e)
		syntax.Parenthesized(x)
		return x
	case psi.KindBINARY_EXPRESSION:
		return l.binary(n)
	case psi.KindIS_EXPRESSION:
		ops := operands(n)
		op := opOf(n)
		is := &syntax.Is{X: l.expr(ops[0]), Ref: l.typeRef(child(n, psi.KindTYPE_REFERENCE)),
			Not: op.NumericKind() == psi.KindNOT_IS}
		is.P = l.pos(op)
		return is
	case psi.KindBINARY_WITH_TYPE:
		op := opOf(n)
		if k := op.NumericKind(); k != psi.KindAS_KEYWORD && k != psi.KindAS_SAFE {
			l.fail(op, "unexpected '%s'", op.Text())
		}
		as := &syntax.As{X: l.expr(operands(n)[0]), Ref: l.typeRef(child(n, psi.KindTYPE_REFERENCE)),
			Safe: op.NumericKind() == psi.KindAS_SAFE}
		as.P = l.pos(op)
		return as
	case psi.KindPREFIX_EXPRESSION:
		return l.prefix(n)
	case psi.KindPOSTFIX_EXPRESSION:
		op := opOf(n)
		x := l.expr(exprChild(n))
		switch op.NumericKind() {
		case psi.KindEXCLEXCL:
			nn := &syntax.NotNull{X: x}
			nn.P = l.pos(op)
			return nn
		case psi.KindPLUSPLUS, psi.KindMINUSMINUS:
			u := &syntax.Unary{Op: prefixOps[op.NumericKind()], X: x}
			u.P = l.pos(op)
			return u
		}
		l.unexpected(op)
	case psi.KindDOT_QUALIFIED_EXPRESSION, psi.KindSAFE_ACCESS_EXPRESSION, psi.KindERROR_SAFE_ACCESS_EXPRESSION:
		return l.qualified(n)
	case psi.KindCALL_EXPRESSION:
		return l.call(n)
	case psi.KindARRAY_ACCESS_EXPRESSION:
		ix := &syntax.Index{X: l.expr(exprChild(n))}
		indices := child(n, psi.KindINDICES)
		ix.P = l.pos(indices)
		var last psi.NodeRef
		for _, c := range kids(indices) {
			if isExpr(c) {
				ix.Args = append(ix.Args, l.expr(c))
			}
			if k := c.NumericKind(); k != psi.KindCOMMA && k != psi.KindRBRACKET {
				last = c
			}
		}
		if l.recovering && emptyIndex(last) {
			// a[i, ]: as FIR, an argument of no type, which the call's
			// missing arguments aren't reported after.
			ix.Args = append(ix.Args, syntax.Invalid(l.pos(last)))
		}
		return ix
	case psi.KindINTEGER_CONSTANT:
		l.checkGlued(n)
		t := first(n)
		text := t.Text()
		if syntax.IllegalUnderscore(text) {
			l.errorLater(l.pos(t), "illegal underscore")
		}
		for _, msg := range syntax.IntLiteralErrors(text) {
			l.errorLater(l.pos(t), "%s", msg)
		}
		lit, ok := syntax.IntLiteral(l.pos(t), text, strings.ContainsAny(text, "uU"))
		if !ok {
			// As kotlinc, an error that leaves the code around it checked.
			l.errorLater(l.pos(t), "the value is out of range")
			return syntax.Invalid(l.pos(t))
		}
		return lit
	case psi.KindFLOAT_CONSTANT:
		l.checkGlued(n)
		t := first(n)
		if syntax.IllegalUnderscore(t.Text()) {
			l.errorLater(l.pos(t), "illegal underscore")
		}
		lit, msg := syntax.FloatLiteral(l.pos(t), t.Text())
		if msg != "" {
			l.fail(t, "%s", msg)
		}
		return lit
	case psi.KindCHARACTER_CONSTANT:
		l.checkGlued(n)
		r, msg := syntax.CharValue(n.Text())
		if text := n.Text(); len(text) < 2 || !strings.HasSuffix(text, "'") {
			// 'ab or ' with no closing quote on its line, as the lexer
			// reports it.
			msg = "unterminated character literal"
		}
		if msg != "" {
			l.errorLater(l.pos(n), "%s", msg)
		}
		c := &syntax.CharLit{Val: r, Invalid: msg != ""}
		c.P = l.pos(n)
		return c
	case psi.KindBOOLEAN_CONSTANT:
		b := &syntax.BoolLit{Val: has(n, psi.KindTRUE_KEYWORD)}
		b.P = l.pos(n)
		return b
	case psi.KindNULL:
		x := &syntax.NullLit{}
		x.P = l.pos(n)
		return x
	case psi.KindSTRING_TEMPLATE:
		l.checkGlued(n)
		return l.stringLit(n)
	case psi.KindTHIS_EXPRESSION:
		th := &syntax.This{Label: l.label(n)}
		th.P = l.pos(n)
		return th
	case psi.KindSUPER_EXPRESSION:
		s := &syntax.Super{Label: l.label(n)}
		s.P = l.pos(n)
		if t := child(n, psi.KindTYPE_REFERENCE); t.Valid() {
			if l.recovering && hasError(t) {
				// super<>.foo(): K2 keeps the call, whose member it
				// can't resolve (thisAndSuper/Super.kt).
				s.BadIface = true
			} else {
				s.Iface = l.typeRef(t)
			}
		}
		return s
	case psi.KindIF:
		return l.ifExpr(n)
	case psi.KindWHEN:
		return l.when(n)
	case psi.KindTRY:
		return l.try(n)
	case psi.KindRETURN, psi.KindBREAK, psi.KindCONTINUE:
		kind := map[psi.Kind]syntax.Kind{psi.KindRETURN: syntax.RETURN, psi.KindBREAK: syntax.BREAK,
			psi.KindCONTINUE: syntax.CONTINUE}[n.NumericKind()]
		j := &syntax.Jump{Kind: kind, Label: l.label(n)}
		j.P = l.pos(n)
		if x := exprChild(n); x.Valid() {
			j.X = l.expr(x)
		}
		return j
	case psi.KindTHROW:
		j := &syntax.Jump{Kind: syntax.THROW, X: l.expr(exprChild(n))}
		j.P = l.pos(n)
		return j
	case psi.KindLAMBDA_EXPRESSION:
		return l.lambda(n)
	case psi.KindLABELED_EXPRESSION:
		start := l.pos(n) // the outermost label's, of several
		n, outer := l.innermostLabel(n)
		name := l.label(n)
		x := exprChild(n)
		switch x.NumericKind() {
		// The lambda's or function's facts are its own node's, which the
		// label wraps.
		case psi.KindLAMBDA_EXPRESSION:
			lam := l.lambda(x)
			lam.Label = name
			l.prov[lam] = x.ID()
			l.deadLabel(lam, outer...)
			return lam
		case psi.KindFUN:
			f := l.anonFun(x, name)
			l.prov[f] = x.ID()
			l.deadLabel(f, outer...)
			return f
		}
		// A label on another expression has no effect, but on a lambda in
		// parentheses or with annotations, l@ ({ ... }), it is the
		// lambda's.
		e := l.expr(x)
		if lam, ok := e.(*syntax.Lambda); ok && lam.Label == "" {
			lam.Label = name
			l.deadLabel(e, outer...)
		} else {
			l.deadLabel(e, append(outer, name)...)
			if _, ok := e.(*syntax.Lambda); !ok {
				syntax.SetLabelPos(e, start)
			}
		}
		return e
	case psi.KindANNOTATED_EXPRESSION:
		var x syntax.Expr
		if e := child(n, psi.KindERROR_ELEMENT); l.recovering && annotatedNothing(e) {
			// @A with nothing after it: an expression of no type,
			// whose annotations kotlinc resolves.
			x = syntax.Invalid(l.pos(e))
		}
		if l.hoisted[n.ID()] {
			// A statement's annotations, lowered with the statement.
			if x != nil {
				return x
			}
			return l.expr(exprChild(n))
		}
		as := l.annotationsOf(n)
		if x == nil {
			x = l.expr(exprChild(n))
		}
		if lam, ok := x.(*syntax.Lambda); ok {
			for _, a := range as {
				syntax.AnnotateLambda(lam, a)
			}
		}
		syntax.Annotate(&l.annotated, x, as)
		return x
	case psi.KindCLASS_LITERAL_EXPRESSION:
		return l.classLit(n)
	case psi.KindCALLABLE_REFERENCE_EXPRESSION:
		return l.callableRef(n)
	case psi.KindOBJECT_LITERAL:
		return l.objectExpr(n)
	case psi.KindCOLLECTION_LITERAL_EXPRESSION:
		fn := &syntax.Ident{Name: "arrayOf"}
		fn.P = l.pos(n)
		c := &syntax.Call{Fun: fn, Literal: true}
		c.P = fn.P
		for _, a := range operands(n) {
			c.Args = append(c.Args, l.expr(a))
		}
		return c
	case psi.KindFUN:
		if id := child(n, psi.KindIDENTIFIER); id.Valid() {
			// fun f() {} as an expression: as kotlinc, an error, and a
			// function in an error expression.
			l.errorLater(l.pos(id), "anonymous functions with names are prohibited")
			f := l.anonFun(n, "")
			f.AnonNamed = true
			return f
		}
		return l.anonFun(n, "")
	}
	l.fail(n, "unexpected %s", describeNode(n))
	return nil
}

// describeNode names a node for an error message.
func describeNode(n psi.NodeRef) string {
	if n.IsLeaf() {
		return "'" + n.Text() + "'"
	}
	return strings.ToLower(strings.ReplaceAll(n.Kind(), "_", " "))
}

// ident lowers a REFERENCE_EXPRESSION.
func (l *lowerer) ident(n psi.NodeRef) *syntax.Ident {
	t := first(n)
	if !t.IsLeaf() || t.NumericKind() == psi.KindTHIS_KEYWORD || t.NumericKind() == psi.KindSUPER_KEYWORD {
		l.fail(t, "unexpected %s", describeNode(t))
	}
	p := n.Parent()
	underscore := t.Text() == "_" && p.NumericKind() == psi.KindCALL_EXPRESSION && has(p, psi.KindTYPE_ARGUMENT_LIST)
	if !underscore {
		l.underscoreRef(t)
	}
	id := &syntax.Ident{Name: ident(t), Underscore: underscore} // see Ident.Underscore
	id.P = l.pos(t)
	return record(l, id, n)
}

// checkGlued reports a literal n written against an identifier, a number
// or a keyword, as kc's lexer does for its parser (see TreeErrors).
func (l *lowerer) checkGlued(n psi.NodeRef) {
	if p := prevLeaf(n); gluedAffix(p) {
		l.errorLater(l.pos(p), syntax.TrailingWhitespaceMsg)
	}
	if x := nextLeaf(n); gluedAffix(x) {
		l.errorLater(l.pos(x), syntax.LeadingWhitespaceMsg)
	}
}

// innermostLabel returns the innermost of the labels n starts with, as
// a@ b@ while (c), reporting the others, as kotlinc does, but on a for
// loop, which K2 doesn't check: a@ b@ for (...) is b's loop, and break@a
// doesn't denote a loop. The others' names are returned, outermost
// first.
func (l *lowerer) innermostLabel(n psi.NodeRef) (psi.NodeRef, []string) {
	var outer []psi.NodeRef
	for x := exprChild(n); x.NumericKind() == psi.KindLABELED_EXPRESSION; x = exprChild(n) {
		outer = append(outer, n)
		n = x
	}
	forLoop := exprChild(n).NumericKind() == psi.KindFOR
	var names []string
	for _, o := range outer {
		if !forLoop {
			l.errorLater(l.pos(child(o, psi.KindLABEL_QUALIFIER)), "multiple labels are forbidden")
		}
		names = append(names, l.label(o))
	}
	return n, names
}

// deadLabel records labels on n, a statement or an expression that a
// return can't name (see syntax.ResolveReturnLabels).
func (l *lowerer) deadLabel(n any, labels ...string) {
	if len(labels) == 0 {
		return
	}
	if l.deadLabels == nil {
		l.deadLabels = map[any][]string{}
	}
	l.deadLabels[n] = append(l.deadLabels[n], labels...)
}

// newLineBefore reports whether whitespace between n and the node before
// it breaks the line (a comment that spans lines doesn't).
func newLineBefore(n psi.NodeRef) bool {
	for c := n.PreviousSibling(); c.Valid() && c.IsTrivia(); c = c.PreviousSibling() {
		if c.NumericKind() == psi.KindWHITE_SPACE && strings.Contains(c.Text(), "\n") {
			return true
		}
	}
	return false
}

// label returns the label of n's LABEL_QUALIFIER, or "".
func (l *lowerer) label(n psi.NodeRef) string {
	q := child(n, psi.KindLABEL_QUALIFIER)
	if !q.Valid() {
		return ""
	}
	name := ident(child(child(q, psi.KindLABEL), psi.KindIDENTIFIER))
	if n.NumericKind() == psi.KindLABELED_EXPRESSION && strings.Trim(name, "_") == "" {
		// As the lexer, of a label's definition: __@{ }.
		l.errorLater(l.pos(q), "names _, __, ___, ... are reserved in Kotlin")
	}
	return name
}

// annotationsOf lowers the annotations of an ANNOTATED_EXPRESSION.
func (l *lowerer) annotationsOf(n psi.NodeRef) []syntax.Annotation {
	var as []syntax.Annotation
	for _, c := range kids(n) {
		switch c.NumericKind() {
		case psi.KindANNOTATION_ENTRY:
			as = append(as, l.annotation(c))
		case psi.KindANNOTATION:
			as = append(as, l.bracketAnnotations(c)...)
		}
	}
	return as
}

func (l *lowerer) binary(n psi.NodeRef) syntax.Expr {
	ops := operands(n)
	op := opOf(n)
	if len(ops) != 2 && l.recovering {
		ops = withMissingOperands(n)
	}
	if len(ops) != 2 {
		l.fail(n, "expected an expression")
	}
	opPos := l.pos(op)
	if op.NumericKind() == psi.KindIDENTIFIER {
		var k syntax.Kind
		switch op.Text() {
		case "until":
			k = syntax.UNTIL
		case "downTo":
			k = syntax.DOWN_TO
		case "step":
			k = syntax.STEP
		default:
			m := &syntax.Member{X: l.expr(ops[0]), Name: ident(op)}
			m.P = opPos
			c := &syntax.Call{Fun: m, Args: []syntax.Expr{l.expr(ops[1])}, Infix: true}
			_, lambda := c.Args[0].(*syntax.Lambda)
			c.P, c.ModifierForm = opPos, lambda && lambdaLike(ops[1])
			syntax.LabelLambdas(c)
			return c
		}
		b := &syntax.Binary{Op: k, X: l.expr(ops[0]), Y: l.expr(ops[1])}
		b.P = opPos
		return b
	}
	k, ok := binaryOps[op.NumericKind()]
	if _, assign := assignOps[op.NumericKind()]; !ok && assign && l.recovering {
		return l.assignExpr(n)
	}
	if !ok {
		l.fail(op, "unexpected '%s'", op.Text())
	}
	b := &syntax.Binary{Op: k, X: l.expr(ops[0]), Y: l.expr(ops[1])}
	b.P = opPos
	return b
}

// withMissingOperands returns the operands of BINARY_EXPRESSION n, with
// a missing one (see missingOperand) as an error element that expr lowers
// to an expression of no type, recorded in File.MissingOperands; nil if
// one is neither.
func withMissingOperands(n psi.NodeRef) []psi.NodeRef {
	op := child(n, psi.KindOPERATION_REFERENCE)
	ops := []psi.NodeRef{prev(op), next(op)}
	for _, o := range ops {
		if !isExpr(o) && !missingOperand(o) && !declOperand(o) {
			return nil
		}
	}
	return ops
}

// declOperand reports whether n is a property or a typealias where an
// operand or an initializer is expected, c(0) + var E: Any, which
// TreeErrors reports and expr keeps, recovering, so that the code around
// it is checked, as in FIR.
func declOperand(n psi.NodeRef) bool {
	k := n.NumericKind()
	return k == psi.KindPROPERTY || k == psi.KindTYPEALIAS
}

// missingOperandExpr returns the expression of no type that stands for
// the missing operand e, recorded in File.MissingOperands.
func (l *lowerer) missingOperandExpr(e psi.NodeRef) syntax.Expr {
	x := syntax.Invalid(l.pos(e))
	if l.missingOps == nil {
		l.missingOps = map[syntax.Expr]bool{}
	}
	l.missingOps[x] = true
	return x
}

func (l *lowerer) prefix(n psi.NodeRef) syntax.Expr {
	op := opOf(n)
	k, ok := prefixOps[op.NumericKind()]
	if !ok {
		l.unexpected(op)
	}
	operand := exprChild(n)
	var x syntax.Expr
	if e := next(child(n, psi.KindOPERATION_REFERENCE)); l.recovering && missingPrefixOperand(e) {
		// ++ with no operand, ++++: as FIR, an operand of no type
		// (extraCheckers/kt72537.kt).
		x = syntax.Invalid(l.pos(e))
	} else {
		x = l.expr(operand)
	}
	if lit, ok := x.(*syntax.IntLit); ok && k == syntax.MINUS {
		// -1 is a literal, but not -(1).
		if last := l.lastLeaf(operand); last.NumericKind() == psi.KindINTEGER_LITERAL && !strings.ContainsAny(last.Text(), "uU") &&
			syntax.NegateLiteral(lit, last.Text(), l.pos(op)) {
			l.negated[n.ID()] = lit
			return lit
		}
	}
	u := &syntax.Unary{Op: k, X: x, Prefix: k == syntax.INC || k == syntax.DEC}
	u.P = l.pos(op)
	return u
}

// lastLeaf returns the last non-trivia leaf in n.
func (l *lowerer) lastLeaf(n psi.NodeRef) psi.NodeRef {
	var last psi.NodeRef
	for id := n.ID(); id < n.SubtreeEnd(); id++ {
		if c := l.s.Node(id); c.IsLeaf() && !c.IsTrivia() {
			last = c
		}
	}
	return last
}

// qualified lowers a DOT_QUALIFIED_EXPRESSION or SAFE_ACCESS_EXPRESSION.
func (l *lowerer) qualified(n psi.NodeRef) syntax.Expr {
	ops := operands(n)
	if len(ops) == 1 && l.recovering && emptySelector(child(n, psi.KindERROR_ELEMENT)) {
		// a.b(). with no selector: as FIR, the receiver is checked, and
		// the expression has its type (Selectorless).
		x := l.expr(ops[0])
		return &syntax.As{P: syntax.StartPos(x), X: x, Ref: &syntax.TypeRef{P: syntax.StartPos(x), Known: &types.InvalidType}, Selectorless: true}
	}
	if len(ops) != 2 {
		l.failAt(l.end(n), "expected a name")
	}
	safe := n.NumericKind() == psi.KindSAFE_ACCESS_EXPRESSION
	errorSafe := n.NumericKind() == psi.KindERROR_SAFE_ACCESS_EXPRESSION
	x := l.expr(ops[0])
	sel := ops[1]
	var dot syntax.Pos
	for _, k := range []psi.Kind{psi.KindDOT, psi.KindSAFE_ACCESS, psi.KindERROR_SAFE_ACCESS} {
		if d := child(n, k); d.Valid() {
			dot = l.pos(d)
		}
	}
	member := func(name psi.NodeRef) *syntax.Member {
		m := l.memberExpr(x, name, safe)
		m.Dot, m.ErrorSafe = dot, errorSafe
		return m
	}
	switch sel.NumericKind() {
	case psi.KindREFERENCE_EXPRESSION:
		return member(sel)
	case psi.KindCALL_EXPRESSION:
		callee := exprChild(sel)
		switch callee.NumericKind() {
		case psi.KindREFERENCE_EXPRESSION:
			if l.typeArgsOnly(sel) {
				return l.propTypeArg(member(callee), sel)
			}
			return l.callOn(member(callee), l.typeArgsOf(sel), sel)
		default:
			if errorSafe || callee.NumericKind() != psi.KindPARENTHESIZED && (safe || !l.recovering) {
				break
			}
			// r.(f)(args) is (f)(r, args), as are r.if (c) f else g() and
			// r.{ }(), whose lambda takes no receiver. r?.(f)(args) is
			// one only if r isn't null (see syntax.Call.Safe).
			c := l.callOn(l.expr(callee), nil, sel)
			c.Args = append([]syntax.Expr{x}, c.Args...)
			c.Recv = true
			if safe {
				c.Safe, c.SafeDot = true, dot
			}
			if c.Names != nil {
				c.Names = append([]string{""}, c.Names...)
			}
			return c
		}
	}
	if l.recovering && sel.NumericKind() != psi.KindERROR_ELEMENT && sel.NumericKind() != psi.KindCALL_EXPRESSION && !sel.IsLeaf() {
		// a."b", a.{ }, a.if (c) b: as FIR, an error, and the selector's
		// value. Of a.(b), not b in parentheses: the expression a.(b)
		// isn't, as the target of an assignment
		// (WRAPPED_LHS_IN_ASSIGNMENT_ERROR).
		l.errorLater(l.pos(sel), "the expression cannot be a selector (occur after a dot)")
		v := l.expr(sel)
		if b, ok := v.(interface{ ClearInParens() }); ok {
			b.ClearInParens()
		}
		switch v := v.(type) {
		case *syntax.Ident:
			v.Grouped = false
		case *syntax.Member:
			// As written after the dot: "".(C().f) reads f of C() as
			// C().f does, a call without arguments.
			v.Grouped, v.Written, v.Paren = false, true, false
		}
		if l.illegalSels == nil {
			l.illegalSels = map[syntax.Expr]bool{}
		}
		l.illegalSels[v] = true
		return v
	}
	l.fail(sel, "expected a name")
	return nil
}

func (l *lowerer) memberExpr(x syntax.Expr, name psi.NodeRef, safe bool) *syntax.Member {
	t := first(name)
	if t.NumericKind() != psi.KindIDENTIFIER {
		l.fail(t, "expected a name")
	}
	l.underscoreRef(t)
	m := &syntax.Member{X: x, Name: ident(t), Safe: safe, Written: true}
	m.P = l.pos(t)
	return record(l, m, name)
}

// typeArgsOf returns the type arguments of a CALL_EXPRESSION, or nil.
func (l *lowerer) typeArgsOf(n psi.NodeRef) []*syntax.TypeArg {
	if ta := child(n, psi.KindTYPE_ARGUMENT_LIST); ta.Valid() {
		return l.typeArgs(ta)
	}
	return nil
}

// call lowers a CALL_EXPRESSION.
func (l *lowerer) call(n psi.NodeRef) syntax.Expr {
	if e := first(n); l.recovering && errorCallee(e) {
		if !has(n, psi.KindVALUE_ARGUMENT_LIST) && !has(n, psi.KindLAMBDA_ARGUMENT) {
			// $x<out Any>: as FIR, an access of no type with the type
			// arguments, which are checked.
			c := &syntax.Call{Fun: syntax.Invalid(l.pos(e)), TypeArgs: l.typeArgsOf(n)}
			c.P = l.pos(child(n, psi.KindTYPE_ARGUMENT_LIST))
			return record(l, c, n)
		}
		return l.callOn(syntax.Invalid(l.pos(e)), nil, n)
	}
	callee := exprChild(n)
	if callee.NumericKind() == psi.KindREFERENCE_EXPRESSION && first(callee).Text() == "suspend" &&
		!has(n, psi.KindTYPE_ARGUMENT_LIST) && !has(n, psi.KindVALUE_ARGUMENT_LIST) {
		// suspend { ... }: a lambda with the suspend modifier.
		// It may have annotations and a label: suspend @A l@ { }.
		la := child(n, psi.KindLAMBDA_ARGUMENT)
		if lambdaLike(first(la)) && !next(la).Valid() && !l.newlineBetween(callee, la) {
			if lam, ok := l.expr(first(la)).(*syntax.Lambda); ok {
				lam.P, lam.SuspendMod = l.pos(callee), true
				return lam
			}
		}
	}
	if callee.NumericKind() == psi.KindREFERENCE_EXPRESSION && l.typeArgsOnly(n) {
		return l.propTypeArg(l.expr(callee), n)
	}
	if callee.NumericKind() == psi.KindREFERENCE_EXPRESSION && l.typedQualifier(n) {
		x := l.expr(callee)
		if l.qualTypeArgs == nil {
			l.qualTypeArgs = map[syntax.Expr]syntax.Pos{}
		}
		l.qualTypeArgs[x] = l.pos(child(n, psi.KindTYPE_ARGUMENT_LIST))
		return x
	}
	return l.callOn(l.expr(callee), l.typeArgsOf(n), n)
}

// lambdaLike reports whether n is a lambda or an anonymous function,
// which may have annotations and a label.
func lambdaLike(n psi.NodeRef) bool {
	for {
		switch n.NumericKind() {
		case psi.KindLAMBDA_EXPRESSION, psi.KindFUN:
			return true
		case psi.KindANNOTATED_EXPRESSION, psi.KindLABELED_EXPRESSION:
			n = exprChild(n)
		default:
			return false
		}
	}
}

// typeArgsOnly reports whether CALL_EXPRESSION n has type arguments but
// no arguments, x<Int>, which kotlinc's parser takes as a call too, and
// FIR as a property access, which kotlinc compiles with a warning or
// reports (File.PropTypeArgs). Before a safe call, C<Int>?.x, it is such
// a value too; not before a dot, C<Int>.Companion, which FIR takes as a
// qualifier (typedQualifier).
func (l *lowerer) typeArgsOnly(n psi.NodeRef) bool {
	if !has(n, psi.KindTYPE_ARGUMENT_LIST) ||
		has(n, psi.KindVALUE_ARGUMENT_LIST) || has(n, psi.KindLAMBDA_ARGUMENT) {
		return false
	}
	p := n.Parent()
	if p.NumericKind() == psi.KindDOT_QUALIFIED_EXPRESSION {
		if ops := operands(p); len(ops) > 0 && ops[0] == n {
			return false
		}
	}
	return true
}

// typedQualifier reports whether CALL_EXPRESSION n is a name with type
// arguments but no arguments before a dot, C<Int>.Companion, which FIR
// takes as a qualifier with type arguments (File.QualifierTypeArgs).
// Before a safe call, C<Int>?.x, it is a value, with its type arguments
// reported (typeArgsOnly).
func (l *lowerer) typedQualifier(n psi.NodeRef) bool {
	if !has(n, psi.KindTYPE_ARGUMENT_LIST) ||
		has(n, psi.KindVALUE_ARGUMENT_LIST) || has(n, psi.KindLAMBDA_ARGUMENT) {
		return false
	}
	p := n.Parent()
	switch p.NumericKind() {
	case psi.KindDOT_QUALIFIED_EXPRESSION:
		ops := operands(p)
		return len(ops) == 2 && ops[0] == n
	}
	return false
}

// propTypeArg returns x, the name or member access that CALL_EXPRESSION
// n calls with type arguments only, noting them (File.PropTypeArgs).
func (l *lowerer) propTypeArg(x syntax.Expr, n psi.NodeRef) syntax.Expr {
	if l.propTypeArgs == nil {
		l.propTypeArgs = map[syntax.Expr]syntax.Pos{}
	}
	l.propTypeArgs[x] = l.pos(child(n, psi.KindTYPE_ARGUMENT_LIST))
	if l.propTypeArgLists == nil {
		l.propTypeArgLists = map[syntax.Expr][]*syntax.TypeArg{}
	}
	l.propTypeArgLists[x] = l.typeArgsOf(n)
	return x
}

// callOn returns a call of fn with type arguments targs and the value
// and lambda arguments of n.
func (l *lowerer) callOn(fn syntax.Expr, targs []*syntax.TypeArg, n psi.NodeRef) *syntax.Call {
	c := &syntax.Call{Fun: fn, TypeArgs: targs}
	args := child(n, psi.KindVALUE_ARGUMENT_LIST)
	if args.Valid() {
		c.P = l.pos(args)
		for _, a := range kids(args) {
			if a.NumericKind() != psi.KindVALUE_ARGUMENT {
				continue
			}
			v := first(a)
			if l.recovering && emptyArgument(v) {
				// f(g( with no argument: as FIR, one of no type.
				c.Args = append(c.Args, syntax.Invalid(l.pos(v)))
				continue
			}
			if v.NumericKind() == psi.KindVALUE_ARGUMENT_NAME {
				for len(c.Names) < len(c.Args) {
					c.Names = append(c.Names, "")
				}
				c.Names = append(c.Names, ident(first(first(v))))
				v = next(next(v))
			}
			if v.NumericKind() == psi.KindMUL {
				s := &syntax.Spread{X: l.expr(next(v))}
				s.P = l.pos(v)
				c.Args = append(c.Args, record(l, s, a))
				continue
			}
			c.Args = append(c.Args, l.expr(v))
		}
	}
	trailing := false
	for _, a := range kids(n) {
		if a.NumericKind() != psi.KindLAMBDA_ARGUMENT {
			continue
		}
		if !args.Valid() && !trailing {
			c.P = l.pos(a)
		}
		if trailing {
			// f() {} {}: kotlinc passes only the first, and reports the
			// others.
			if newLineBefore(a) {
				l.errorLater(l.pos(a), "unexpected trailing lambda on a new line")
			} else {
				l.errorLater(l.pos(a), "only one lambda expression is allowed outside a parenthesized argument list")
			}
			continue
		}
		c.Args = append(c.Args, l.expr(first(a)))
		c.TrailingNL = args.Valid() && newLineBefore(a)
		trailing = true
	}
	if !args.Valid() && !trailing {
		if !exprChild(n).Valid() || exprChild(n).NumericKind() == psi.KindREFERENCE_EXPRESSION || !l.typeArgsOnly(n) {
			l.failAt(l.end(n), "expected '('")
		}
		// (x)<Int>: as FIR, a call of x's invoke with the type
		// arguments and none else, which doesn't resolve.
		c.P = l.pos(child(n, psi.KindTYPE_ARGUMENT_LIST))
	}
	if trailing {
		c.PassLast()
	}
	c.ModifierForm = trailing && !args.Valid() && !has(n, psi.KindTYPE_ARGUMENT_LIST)
	syntax.LabelLambdas(c)
	return record(l, c, n)
}

// dottedName returns the name a.b.C that n spells, and the node of its
// last name.
func dottedName(n psi.NodeRef) (string, psi.NodeRef, bool) {
	switch n.NumericKind() {
	case psi.KindREFERENCE_EXPRESSION:
		if t := first(n); t.NumericKind() == psi.KindIDENTIFIER {
			return ident(t), t, true
		}
	case psi.KindDOT_QUALIFIED_EXPRESSION:
		ops := operands(n)
		if len(ops) == 2 {
			x, _, ok := dottedName(ops[0])
			y, last, ok2 := dottedName(ops[1])
			if ok && ok2 {
				return x + "." + y, last, true
			}
		}
	}
	return "", psi.NodeRef{}, false
}

// genericName returns the type a.b.C<T> that n, before ::, spells, if it
// has type arguments.
func (l *lowerer) genericName(n psi.NodeRef) *syntax.TypeRef {
	prefix := ""
	var parts []syntax.Pos
	if n.NumericKind() == psi.KindDOT_QUALIFIED_EXPRESSION {
		ops := operands(n)
		if len(ops) != 2 {
			return nil
		}
		x, _, ok := dottedName(ops[0])
		if !ok {
			return nil
		}
		prefix, n = x+".", ops[1]
		parts = l.dottedParts(ops[0])
	}
	if n.NumericKind() != psi.KindCALL_EXPRESSION || has(n, psi.KindVALUE_ARGUMENT_LIST) || has(n, psi.KindLAMBDA_ARGUMENT) ||
		!has(n, psi.KindTYPE_ARGUMENT_LIST) {
		return nil
	}
	name, last, ok := dottedName(exprChild(n))
	if !ok || strings.Contains(name, ".") {
		return nil
	}
	ref := &syntax.TypeRef{P: l.pos(last), Name: prefix + name, Parts: append(parts, l.pos(last))}
	if ta := child(n, psi.KindTYPE_ARGUMENT_LIST); ta.Valid() {
		ref.ArgsP = l.pos(ta)
	}
	ref.Args = l.typeArgsOf(n)
	return ref
}

// dottedParts returns the positions of the names of n, a dotted name.
func (l *lowerer) dottedParts(n psi.NodeRef) []syntax.Pos {
	switch n.NumericKind() {
	case psi.KindREFERENCE_EXPRESSION:
		return []syntax.Pos{l.pos(first(n))}
	case psi.KindDOT_QUALIFIED_EXPRESSION:
		if ops := operands(n); len(ops) == 2 {
			return append(l.dottedParts(ops[0]), l.dottedParts(ops[1])...)
		}
	}
	return nil
}

// colonColonLeft returns the left side of a class literal or callable
// reference: the expression, or the type when it has type arguments or
// is nullable.
func (l *lowerer) colonColonLeft(n psi.NodeRef) (syntax.Expr, *syntax.TypeRef) {
	cc := child(n, psi.KindCOLONCOLON)
	left := prev(cc)
	if !left.Valid() {
		return nil, nil
	}
	if left.NumericKind() == psi.KindQUEST {
		x := prev(left)
		name, last, ok := dottedName(x)
		if !ok && x.Valid() {
			if ref, ok := l.typeChain(x, true); ok && hasTypeArgs(ref) {
				// Unit<Int>?::foo: a nullable type with type arguments.
				ref.Nullable = true
				return nil, ref
			}
		}
		if !ok && l.recovering && x.Valid() && n.NumericKind() == psi.KindCALLABLE_REFERENCE_EXPRESSION {
			// f()?::g, which can't be a type: as kotlinc, a reference
			// bound to f(), reported.
			l.errorLater(l.pos(n), "this syntax is reserved for future use: safe callable references")
			return l.expr(x), nil
		}
		if !ok {
			l.unexpected(left)
		}
		return nil, &syntax.TypeRef{P: l.pos(last), Name: name, Nullable: true}
	}
	if ref := l.genericName(left); ref != nil {
		return nil, ref
	}
	if ref, ok := l.typeChain(left, true); ok && hasTypeArgs(ref) {
		return nil, ref
	}
	return l.expr(left), nil
}

// typeChain returns the type that n, before ::, spells as a chain of
// names with type arguments, possibly in parentheses, as kotlinc reads
// it: Outer<A>.Inner<B> or (Outer<A>).Inner<B>. A dotted name's position
// is its last name's, as kc's parser gives it, but in parentheses, where
// the parser reads a type, its first's.
func (l *lowerer) typeChain(n psi.NodeRef, lastPos bool) (*syntax.TypeRef, bool) {
	switch n.NumericKind() {
	case psi.KindPARENTHESIZED:
		return l.typeChain(exprChild(n), false)
	case psi.KindREFERENCE_EXPRESSION:
		if t := first(n); t.NumericKind() == psi.KindIDENTIFIER {
			return &syntax.TypeRef{P: l.pos(t), Name: ident(t), Parts: []syntax.Pos{l.pos(t)}}, true
		}
	case psi.KindCALL_EXPRESSION:
		if has(n, psi.KindVALUE_ARGUMENT_LIST) || has(n, psi.KindLAMBDA_ARGUMENT) || !has(n, psi.KindTYPE_ARGUMENT_LIST) {
			return nil, false
		}
		ref, ok := l.typeChain(exprChild(n), lastPos)
		if !ok || ref.Args != nil || ref.Outer != nil {
			return nil, false
		}
		ref.ArgsP = l.pos(child(n, psi.KindTYPE_ARGUMENT_LIST))
		ref.Args = l.typeArgsOf(n)
		return ref, true
	case psi.KindDOT_QUALIFIED_EXPRESSION:
		ops := operands(n)
		if len(ops) != 2 {
			return nil, false
		}
		outer, ok := l.typeChain(ops[0], lastPos)
		if !ok {
			return nil, false
		}
		seg, ok := l.typeChain(ops[1], lastPos)
		if !ok || seg.Outer != nil || strings.Contains(seg.Name, ".") {
			return nil, false
		}
		if outer.Args != nil {
			return &syntax.TypeRef{P: outer.P, Name: outer.Name + "." + seg.Name, Outer: outer, Args: seg.Args, Parts: seg.Parts, ArgsP: seg.ArgsP}, true
		}
		outer.Name += "." + seg.Name
		outer.Args, outer.ArgsP = seg.Args, seg.ArgsP
		outer.Parts = append(outer.Parts, seg.Parts...)
		if lastPos && outer.Outer == nil {
			outer.P = seg.P
		}
		return outer, true
	}
	return nil, false
}

// hasTypeArgs reports whether a type or one of its outer classes' has type
// arguments.
func hasTypeArgs(ref *syntax.TypeRef) bool {
	for ; ref != nil; ref = ref.Outer {
		if ref.Args != nil {
			return true
		}
	}
	return false
}

func (l *lowerer) classLit(n psi.NodeRef) syntax.Expr {
	cc := child(n, psi.KindCOLONCOLON)
	x, ref := l.colonColonLeft(n)
	if x == nil && ref == nil {
		l.fail(cc, "a class literal needs a class or a value before ::")
	}
	cl := &syntax.ClassLit{X: x, Ref: ref}
	cl.P = l.pos(cc)
	return cl
}

func (l *lowerer) callableRef(n psi.NodeRef) syntax.Expr {
	cc := child(n, psi.KindCOLONCOLON)
	if e := first(next(cc)); l.recovering && namelessRef(e) {
		// f(::): an expression of no type, as FIR's error reference.
		return syntax.Invalid(l.pos(e))
	}
	x, ref := l.colonColonLeft(n)
	name := next(cc)
	if name.NumericKind() != psi.KindREFERENCE_EXPRESSION {
		l.failAt(l.end(cc), "expected a name")
	}
	l.underscoreRef(first(name))
	return syntax.CallableRefLambda(l.pos(cc), &syntax.CallableRef{X: x, Type: ref, Name: ident(first(name)), NameP: l.pos(name)})
}

// stringLit lowers a STRING_TEMPLATE. Its expressions are parsed apart
// in kc, so annotations in them aren't recorded and anonymous functions
// in them are numbered from 1.
func (l *lowerer) stringLit(n psi.NodeRef) syntax.Expr {
	s := &syntax.StringLit{Src: n.Text()}
	s.P = l.pos(n)
	if p := child(n, psi.KindSTRING_INTERPOLATION_PREFIX); p.Valid() {
		s.Prefix = len(p.Text())
		s.Src = s.Src[s.Prefix:]
	}
	var sb strings.Builder
	flush := func() {
		if sb.Len() > 0 {
			s.Parts = append(s.Parts, syntax.TmplPart{Lit: classfile.JoinSurrogates(sb.String())})
			sb.Reset()
		}
	}
	for _, e := range kids(n) {
		switch e.NumericKind() {
		case psi.KindLITERAL_STRING_TEMPLATE_ENTRY:
			sb.WriteString(e.Text())
		case psi.KindESCAPE_STRING_TEMPLATE_ENTRY:
			seq := e.Text()
			r, ok := syntax.EscapeValue(seq)
			if !ok {
				if strings.HasPrefix(seq, `\u`) {
					l.fail(e, "invalid unicode escape")
				}
				l.fail(e, "illegal escape: %s", seq)
			}
			if strings.HasPrefix(seq, `\u`) {
				sb.Write(classfile.AppendChar(nil, r))
			} else {
				sb.WriteByte(byte(r))
			}
		case psi.KindSHORT_STRING_TEMPLATE_ENTRY, psi.KindLONG_STRING_TEMPLATE_ENTRY:
			flush()
			x := exprChild(e)
			if !x.Valid() {
				l.failAt(l.end(first(e)), "expected an expression")
			}
			annotated, anonFuns := l.annotated, l.anonFuns
			inv, sh, dsl := l.suppressInvisible, l.suppressShadowed, l.suppressDSL
			l.annotated, l.anonFuns = nil, 0
			part := l.expr(x)
			l.annotated, l.anonFuns = annotated, anonFuns
			l.suppressInvisible, l.suppressShadowed, l.suppressDSL = inv, sh, dsl
			s.Parts = append(s.Parts, syntax.TmplPart{X: part})
		}
	}
	flush()
	return s
}

// lambda lowers a LAMBDA_EXPRESSION.
func (l *lowerer) lambda(n psi.NodeRef) *syntax.Lambda {
	fl := child(n, psi.KindFUNCTION_LITERAL)
	lbrace := child(fl, psi.KindLBRACE)
	lam := &syntax.Lambda{}
	lam.P = l.pos(lbrace)
	if ps := child(fl, psi.KindVALUE_PARAMETER_LIST); ps.Valid() {
		for _, p := range kids(ps) {
			if p.NumericKind() != psi.KindVALUE_PARAMETER {
				continue
			}
			var lp *syntax.LambdaParam
			if d := child(p, psi.KindDESTRUCTURING_DECLARATION); d.Valid() {
				lp = &syntax.LambdaParam{P: l.pos(d)}
				lp.Names, lp.Types, lp.EntryAnnotations, lp.Form = l.destructuringEntries(d)
				lp.NamesP = l.destructPos
			} else {
				name := child(p, psi.KindIDENTIFIER)
				l.reserved(name, true)
				lp = &syntax.LambdaParam{P: l.pos(name), Name: ident(name)}
			}
			if t := child(p, psi.KindTYPE_REFERENCE); t.Valid() {
				lp.Type = l.typeRef(t)
			}
			lam.Params = append(lam.Params, record(l, lp, p))
		}
	}
	block := child(fl, psi.KindBLOCK)
	rbrace := child(fl, psi.KindRBRACE)
	if !rbrace.Valid() {
		l.missingBrace(n)
	}
	body := &syntax.Block{}
	if ps := child(fl, psi.KindVALUE_PARAMETER_LIST); l.recovering && len(lam.Params) > 0 && !child(fl, psi.KindARROW).Valid() && missingLambdaArrow(child(ps, psi.KindERROR_ELEMENT)) {
		lam.Arrow, lam.NoArrow = true, true
		body.P = l.pos(block)
	} else if arrow := child(fl, psi.KindARROW); arrow.Valid() {
		lam.Arrow = true
		// The body starts at the token after the arrow, or at the end of
		// the line.
		body.P = l.afterToken(arrow)
	} else {
		body.P = l.pos(block)
	}
	body.Stmts, body.LostJump = l.stmts(block)
	body.End = l.pos(rbrace)
	if !rbrace.Valid() {
		body.End = l.end(n)
	}
	lam.Body = record(l, body, block)
	return lam
}

// afterToken returns the position of the token after leaf t, as kc's
// lexer gives it: a line break is a token, at the end of the line's last
// token.
func (l *lowerer) afterToken(t psi.NodeRef) syntax.Pos {
	end := t.Range().End
	nextStart := l.tokenStartFrom(t.ID() + 1)
	if l.newlineIn(end, nextStart) {
		return l.posAt(end)
	}
	return l.posAt(nextStart)
}

// newlineIn reports whether kc's lexer sees a line break between offsets
// from and to, which hold only whitespace and comments.
func (l *lowerer) newlineIn(from, to int) bool {
	return strings.Contains(l.src[from:to], "\n")
}

// destructuringEntries lowers the entries of a DESTRUCTURING_DECLARATION
// with their annotations, (@A a, b): nil where there are none (see
// syntax.Destructure.Annotations), and the form of Kotlin 2.5 it is
// written in, nil for (a, b) with no name in backticks (see
// syntax.DestructForm).
func (l *lowerer) destructuringEntries(d psi.NodeRef) ([]string, []*syntax.TypeRef, [][]syntax.Annotation, *syntax.DestructForm) {
	l.destructPos = nil
	var names []string
	var types []*syntax.TypeRef
	var annots [][]syntax.Annotation
	form := &syntax.DestructForm{}
	quoted := false
	if lb := child(d, psi.KindLBRACKET); lb.Valid() {
		form.Bracket = l.pos(lb)
	}
	for _, e := range kids(d) {
		if e.NumericKind() != psi.KindDESTRUCTURING_DECLARATION_ENTRY {
			continue
		}
		name := child(e, psi.KindIDENTIFIER)
		if !name.Valid() && l.recovering {
			// [ of [val a] in parentheses: FIR leaves the entry out.
			continue
		}
		l.reserved(name, true)
		entry := syntax.DestructEntry{P: l.pos(name), Quoted: strings.HasPrefix(name.Text(), "`")}
		quoted = quoted || entry.Quoted
		l.destructPos = append(l.destructPos, l.pos(name))
		if kw := first(e); kw.NumericKind() == psi.KindVAL_KEYWORD || kw.NumericKind() == psi.KindVAR_KEYWORD {
			form.Full = true
			entry.Kw, entry.Var = l.pos(kw), kw.NumericKind() == psi.KindVAR_KEYWORD
		}
		if eq := child(e, psi.KindEQ); eq.Valid() {
			// (val a = p) or, in the short form, (a = p), which needs
			// kotlinc's experimental EnableNameBasedDestructuringShortForm:
			// the checker judges it (see syntax.DestructForm.Short).
			entry.Eq = l.pos(eq)
			if entry.Kw.Line == 0 {
				form.Short = true
			}
			if r := child(e, psi.KindREFERENCE_EXPRESSION); r.Valid() {
				entry.Prop, entry.PropP = ident(first(r)), l.pos(r)
			}
		}
		form.Entries = append(form.Entries, entry)
		if m := child(e, psi.KindMODIFIER_LIST); m.Valid() {
			// Only annotations: kotlinc's (private a) is a local
			// variable with a modifier that isn't applicable. It lets
			// (lateinit a) be, and so does kc, leaving it out.
			for _, c := range kids(m) {
				if k := c.NumericKind(); k != psi.KindANNOTATION_ENTRY && k != psi.KindANNOTATION && k != psi.KindLATEINIT_KEYWORD {
					if !l.recovering {
						l.unexpected(m)
					}
					l.errorLater(l.pos(c), "modifier '%s' is not applicable to 'local variable'", c.Text())
				}
			}
			for len(annots) < len(names) {
				annots = append(annots, nil)
			}
			annots = append(annots, l.annotationsOf(m))
		}
		names = append(names, ident(name))
		var t *syntax.TypeRef
		if tr := child(e, psi.KindTYPE_REFERENCE); tr.Valid() {
			t = l.typeRef(tr)
		}
		types = append(types, t)
	}
	if !form.Full && !form.Short && form.Bracket.Line == 0 && !quoted {
		form = nil
	}
	if len(names) == 0 && !(l.recovering && hasError(d)) {
		if lb := child(d, psi.KindLBRACKET); lb.Valid() {
			l.failAt(l.end(lb), "unexpected ']'")
		}
		l.failAt(l.end(child(d, psi.KindLPAR)), "unexpected ')'")
	}
	if annots != nil {
		for len(annots) < len(names) {
			annots = append(annots, nil)
		}
	}
	return names, types, annots, form
}

// anonFun lowers an anonymous FUN, with label, or one of its own.
func (l *lowerer) anonFun(n psi.NodeRef, label string) *syntax.Lambda {
	lam := &syntax.Lambda{Arrow: true, Anon: true, Label: label}
	lam.P = l.pos(child(n, psi.KindFUN_KEYWORD))
	if label == "" {
		l.anonFuns++
		lam.Label = "fun$" + strconv.Itoa(l.anonFuns)
	}
	if m := child(n, psi.KindMODIFIER_LIST); m.Valid() {
		// context(a: A) fun () = a: an anonymous function with context
		// parameters; @A fun () {}: an annotated one, which psi takes as
		// a local function's modifiers.
		as := l.annotationsOf(m)
		for _, c := range kids(m) {
			switch c.NumericKind() {
			case psi.KindANNOTATION_ENTRY, psi.KindANNOTATION:
			case psi.KindCONTEXT_PARAMETER_LIST:
				if label != "" || lam.AnonCtx != nil {
					l.unexpected(m)
				}
				lam.P, lam.AnonCtx = l.pos(c), l.contextParams(c)
			default:
				if !c.IsLeaf() {
					l.unexpected(m)
				}
				// tailrec fun () {}: the checker reports it. The function
				// starts at its modifiers, as at its context parameters.
				if lam.AnonMods == nil && lam.AnonCtx == nil {
					lam.P = l.pos(c)
				}
				lam.AnonMods = append(lam.AnonMods, syntax.Mod{Name: c.Text(), P: l.pos(c)})
				// As kotlinc, a suspend one's body is checked as suspend.
				lam.SuspendMod = lam.SuspendMod || c.Text() == "suspend"
			}
		}
		for _, a := range as {
			syntax.AnnotateLambda(lam, a)
		}
		syntax.Annotate(&l.annotated, lam, as)
	}
	if tps := child(n, psi.KindTYPE_PARAMETER_LIST); tps.Valid() {
		// As kotlinc, the function is kept, without them.
		l.errorLater(l.pos(tps), "type parameters are not allowed for anonymous functions")
		names := map[string]bool{}
		for _, tp := range kids(tps) {
			if tp.NumericKind() == psi.KindTYPE_PARAMETER {
				name := ident(child(tp, psi.KindIDENTIFIER))
				names[name] = true
				lam.AnonTParams = append(lam.AnonTParams, name)
			}
		}
		for _, c := range kids(child(n, psi.KindTYPE_CONSTRAINT_LIST)) {
			if ref := child(c, psi.KindREFERENCE_EXPRESSION); c.NumericKind() == psi.KindTYPE_CONSTRAINT && !names[ident(first(ref))] {
				l.errorLater(l.pos(ref), "'%s' does not refer to a type parameter of this declaration", ident(first(ref)))
			}
		}
	}
	ps := child(n, psi.KindVALUE_PARAMETER_LIST)
	if !ps.Valid() {
		l.failAt(l.end(n), "expected '('")
	}
	for c := prev(ps); c.Valid(); c = prev(c) {
		if c.NumericKind() == psi.KindTYPE_REFERENCE {
			lam.AnonRecv = l.typeRef(c)
		}
	}
	for _, p := range kids(ps) {
		if p.NumericKind() != psi.KindVALUE_PARAMETER {
			continue
		}
		m := l.modifiers(child(p, psi.KindMODIFIER_LIST))
		syntax.NoContexts(&m, "value parameters", l)
		name := child(p, psi.KindIDENTIFIER)
		l.reserved(name, true)
		lp := &syntax.LambdaParam{P: l.pos(name), Name: ident(name), Mods: m.Written, Annotations: m.Annotations}
		if t := child(p, psi.KindTYPE_REFERENCE); t.Valid() {
			lp.Type = l.typeRef(t)
		}
		if eq := child(p, psi.KindEQ); eq.Valid() {
			// As kotlinc, the function is kept, without the value.
			l.errorLater(l.pos(exprAfter(p, psi.KindEQ)), "anonymous functions can't have default values")
		}
		lam.Params = append(lam.Params, record(l, lp, p))
	}
	for c := next(ps); c.Valid(); c = next(c) {
		if c.NumericKind() == psi.KindTYPE_REFERENCE {
			lam.AnonRet = l.typeRef(c)
			break
		}
	}
	switch {
	case has(n, psi.KindBLOCK):
		lam.Body = l.block(child(n, psi.KindBLOCK))
		lam.AnonUnit = lam.AnonRet == nil
	case has(n, psi.KindEQ):
		x := l.expr(exprAfter(n, psi.KindEQ))
		lam.Body = &syntax.Block{P: x.Pos(), Stmts: []syntax.Stmt{&syntax.ExprStmt{X: x}}}
		lam.AnonExpr = true
	case lam.AnonRet == nil:
		// fun () without a body: as kotlinc, an error, and a function
		// that does nothing.
		l.errorLater(lam.P, "an anonymous function must have a body")
		lam.Body = &syntax.Block{P: l.end(n)}
		lam.AnonUnit = true
	default:
		l.failAt(l.end(n), "expected the body of an anonymous function")
	}
	syntax.LabelReturns(lam.Body, lam.Label)
	return lam
}

func (l *lowerer) ifExpr(n psi.NodeRef) syntax.Expr {
	x := &syntax.If{}
	x.P = l.pos(n)
	if e := child(n, psi.KindERROR_ELEMENT); l.recovering && !has(n, psi.KindCONDITION) && missingIfCond(e) {
		x.Cond = syntax.Invalid(l.pos(e))
	} else {
		x.Cond = l.expr(exprChild(child(n, psi.KindCONDITION)))
	}
	then := child(n, psi.KindTHEN)
	if !then.Valid() {
		l.failAt(l.end(n), "expected an expression")
	}
	x.Then = l.body(then)
	if e := child(n, psi.KindELSE); e.Valid() {
		x.Else = l.body(e)
	} else if kw := child(n, psi.KindELSE_KEYWORD); kw.Valid() {
		l.failAt(l.end(kw), "expected an expression")
	}
	return x
}

// confusingCond lowers x, a condition of w, reporting it as kc's parser
// does if w has a subject and x is one kotlinc reserves (see confusing),
// or, an a && b, marking it for the checker to (see WhenCond.Confusing).
func (l *lowerer) confusingCond(w *syntax.When, x psi.NodeRef) (syntax.Expr, bool) {
	e := l.expr(x)
	if w.Subject != nil && confusingAnd(x) {
		return e, true
	}
	if w.Subject != nil && confusing(x) {
		l.errorLater(l.pos(x), confusingMsg)
	}
	return e, false
}

func (l *lowerer) when(n psi.NodeRef) syntax.Expr {
	w := &syntax.When{}
	w.P = l.pos(n)
	if has(n, psi.KindLPAR) {
		if dd := child(n, psi.KindDESTRUCTURING_DECLARATION); dd.Valid() && has(dd, psi.KindEQ) {
			// As kotlinc, the names aren't declared, and the subject is
			// the declaration, of type Unit, which evaluates the
			// initializer.
			l.errorLater(l.pos(dd), "illegal variable declaration in 'when' subject: destructuring declaration; only 'val' variables with initializers are allowed")
			x := l.expr(exprAfter(dd, psi.KindEQ))
			w.Subject = &syntax.As{P: syntax.StartPos(x), X: x, Ref: &syntax.TypeRef{P: syntax.StartPos(x), Known: &types.UnitType}}
		} else if pd := child(n, psi.KindPROPERTY); pd.Valid() {
			// A val without an initializer, when (val y: Any), or a
			// delegated one, when (val y by lazy { 1 }).
			noInit := !has(pd, psi.KindEQ) && has(pd, psi.KindIDENTIFIER)
			m := child(pd, psi.KindMODIFIER_LIST)
			if m.Valid() && len(kids(m)) == 1 && first(m).NumericKind() == psi.KindCONTEXT_PARAMETER_LIST {
				// when (context(a: A) val x = e): as kotlinc, only the
				// context parameters are reported.
				l.errorLater(l.pos(m), "context parameters are unsupported in this position")
				m = psi.NodeRef{}
			}
			var annots []syntax.Annotation
			if m.Valid() && onlyAnnotations(m) {
				// when (@A val x = e): as kotlinc, legal, and the
				// annotations are resolved.
				annots = l.annotationsOf(m)
				m = psi.NodeRef{}
			}
			if m.Valid() || has(pd, psi.KindVAR_KEYWORD) || noInit {
				if has(pd, psi.KindTYPE_REFERENCE) && has(pd, psi.KindDOT) || !noInit && !has(pd, psi.KindEQ) {
					l.fail(pd, "unexpected declaration in 'when' subject")
				}
				// As kotlinc, the variable is declared all the same.
				l.errorLater(l.pos(pd), "illegal variable declaration in 'when' subject; only 'val' variables with initializers are allowed")
			}
			id := child(pd, psi.KindIDENTIFIER)
			var recv psi.NodeRef // val T.a: the receiver type
			if c := prev(id); id.Valid() && c.NumericKind() == psi.KindDOT && prev(c).NumericKind() == psi.KindTYPE_REFERENCE {
				recv = prev(c)
			}
			switch {
			case recv.Valid():
				// when (val Int.a = e): as K2, which declares no a.
				l.errorLater(l.pos(recv), "local extension properties are not allowed")
			case id.Valid():
				w.SubjVar, w.SubjVarP, w.SubjUnnamed = ident(id), l.pos(id), id.Text() == "_"
			default:
				if e := child(pd, psi.KindERROR_ELEMENT); unnamedSubject(pd) {
					l.errorLater(l.pos(e), "expecting property name or receiver type")
				}
			}
			l.prov[WhenSubject{w}] = pd.ID()
			if recv.Valid() {
				// Its type is the one after the name, which K2 ignores.
			} else if t := child(pd, psi.KindTYPE_REFERENCE); t.Valid() {
				w.SubjType = l.typeRef(t)
			} else if noInit {
				l.errorLater(l.pos(id), "this variable must either have an explicit type or be initialized")
			}
			if noInit {
				// As kotlinc, a subject of no type: neither the
				// delegate nor anything else gives the variable a value.
				w.Subject = syntax.Invalid(l.pos(pd))
			} else {
				w.Subject = l.expr(exprAfter(pd, psi.KindEQ))
			}
			syntax.Annotate(&l.annotated, w.Subject, annots)
		} else {
			w.Subject = l.expr(exprChild(n))
		}
	}
	for _, e := range kids(n) {
		if e.NumericKind() != psi.KindWHEN_ENTRY {
			continue
		}
		var br *syntax.WhenBranch
		if !l.recovering {
			br = l.whenEntry(w, e)
		} else if !l.attempt(func() {
			l.syntaxError(e)
			br = l.whenEntry(w, e)
		}) {
			l.lose(e)
			br = l.placeholderEntry(e)
		}
		w.Branches = append(w.Branches, record(l, br, e))
	}
	if !has(n, psi.KindRBRACE) {
		l.missingBrace(n)
	}
	return w
}

// whenEntry lowers WHEN_ENTRY e of when w.
func (l *lowerer) whenEntry(w *syntax.When, e psi.NodeRef) *syntax.WhenBranch {
	br := &syntax.WhenBranch{P: l.pos(e), Else: has(e, psi.KindELSE_KEYWORD)}
	for _, c := range kids(e) {
		var wc syntax.WhenCond
		switch c.NumericKind() {
		case psi.KindWHEN_CONDITION_IN_RANGE:
			wc.In = opOf(c).NumericKind() == psi.KindIN_KEYWORD
			wc.NotIn = !wc.In
			wc.P = l.pos(opOf(c))
			wc.X, wc.Confusing = l.confusingCond(w, exprChild(c))
		case psi.KindWHEN_CONDITION_IS_PATTERN:
			kw := first(c)
			wc.Is, wc.NotIs = kw.NumericKind() == psi.KindIS_KEYWORD, kw.NumericKind() == psi.KindNOT_IS
			wc.P = l.pos(kw)
			wc.Type = l.typeRef(child(c, psi.KindTYPE_REFERENCE))
		case psi.KindWHEN_CONDITION_EXPRESSION:
			if e := first(c); l.recovering && emptyWhenCond(e) {
				// -> {} with no condition: as FIR, one of no type.
				wc.X = syntax.Invalid(l.pos(e))
				break
			}
			wc.X, wc.Confusing = l.confusingCond(w, exprChild(c))
		case psi.KindWHEN_ENTRY_GUARD:
			br.Guard = l.expr(exprChild(c))
			continue
		default:
			continue
		}
		if len(br.Conds) > 0 && w.Subject == nil {
			comma := prev(c)
			if whenEntryError(comma) {
				comma = prev(comma) // a, , b: the comma after a
			}
			if comma.NumericKind() == psi.KindCOMMA {
				l.errorLater(l.pos(comma), "%s", syntax.WhenCommaMsg)
			}
		}
		br.Conds = append(br.Conds, wc)
	}
	body := exprAfter(e, psi.KindARROW)
	if l.recovering && !has(e, psi.KindARROW) {
		// is A, is B with no arrow: as FIR, a branch of no value.
		p := l.end(e)
		br.Body = &syntax.Block{P: p, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: syntax.Invalid(p)}}}
		return br
	}
	if !body.Valid() {
		l.failAt(l.end(e), "expected an expression")
	}
	br.Body = l.bodyOf(body)
	return br
}

// placeholderEntry returns the branch to keep, when recovering, for
// WHEN_ENTRY e that has a syntax error: its condition and its value have
// an invalid type, so that they report nothing of their own, and the when
// keeps its other branches.
func (l *lowerer) placeholderEntry(e psi.NodeRef) *syntax.WhenBranch {
	p := l.pos(e)
	invalid := func() syntax.Expr {
		x := &syntax.As{X: &syntax.NullLit{}, Ref: &syntax.TypeRef{P: p, Known: &types.InvalidType}}
		x.X.(*syntax.NullLit).P = p
		x.P = p
		return x
	}
	// An else branch is kept as one only last, where it is valid.
	last := true
	for n := next(e); n.Valid(); n = next(n) {
		if n.NumericKind() == psi.KindWHEN_ENTRY {
			last = false
		}
	}
	br := &syntax.WhenBranch{P: p, Else: has(e, psi.KindELSE_KEYWORD) && last}
	if !br.Else {
		br.Conds = []syntax.WhenCond{{X: invalid()}}
	}
	br.Body = &syntax.Block{P: p, Stmts: []syntax.Stmt{&syntax.ExprStmt{X: invalid()}}, LostJump: hasJump(e)}
	return br
}

func (l *lowerer) try(n psi.NodeRef) syntax.Expr {
	t := &syntax.Try{Body: l.block(child(n, psi.KindBLOCK))}
	t.P = l.pos(n)
	for _, c := range kids(n) {
		switch c.NumericKind() {
		case psi.KindCATCH:
			ps := child(c, psi.KindVALUE_PARAMETER_LIST)
			var p psi.NodeRef
			for _, x := range kids(ps) {
				if x.NumericKind() == psi.KindVALUE_PARAMETER {
					p = x
					break
				}
			}
			if !p.Valid() {
				l.failAt(l.end(c), "expected a name")
			}
			ct := &syntax.Catch{P: l.pos(c), Name: ident(child(p, psi.KindIDENTIFIER))}
			if k := child(p, psi.KindVAL_KEYWORD); k.Valid() {
				l.errorLater(l.pos(k), "'val' on catch parameter is not allowed")
			} else if k := child(p, psi.KindVAR_KEYWORD); k.Valid() {
				l.errorLater(l.pos(k), "'var' on catch parameter is not allowed")
			}
			if m := child(p, psi.KindMODIFIER_LIST); m.Valid() {
				var seen []string
				for _, a := range kids(m) {
					switch a.NumericKind() {
					case psi.KindANNOTATION_ENTRY:
						ct.Annotations = append(ct.Annotations, l.annotation(a))
					case psi.KindANNOTATION:
						ct.Annotations = append(ct.Annotations, l.bracketAnnotations(a)...)
					default:
						if !a.IsLeaf() {
							l.unexpected(a)
						}
						// A catch parameter takes no modifiers, as kotlinc's
						// WRONG_MODIFIER_TARGET, but for one incompatible
						// with one before it; the try is kept.
						if o := syntax.IncompatibleModifier(a.Text(), seen); o != "" {
							l.errorLater(l.pos(a), "modifier '%s' is incompatible with '%s'", a.Text(), o)
						} else {
							l.errorLater(l.pos(a), "modifier '%s' is not applicable to 'local variable'", a.Text())
						}
						seen = append(seen, a.Text())
					}
				}
			}
			if has(p, psi.KindEQ) {
				// As kotlinc, the try is kept, without the default.
				l.errorLater(l.pos(p), "a catch parameter cannot have a default value")
			}
			ct.Type = l.typeRef(child(p, psi.KindTYPE_REFERENCE))
			ct.Body = l.block(child(c, psi.KindBLOCK))
			t.Catches = append(t.Catches, record(l, ct, c))
		case psi.KindFINALLY:
			t.Finally = l.block(child(c, psi.KindBLOCK))
		}
	}
	if len(t.Catches) == 0 && t.Finally == nil {
		l.failAt(t.P, "'try' must have at least one 'catch' or 'finally' block")
	}
	return t
}

// onlyAnnotations reports whether modifier list m holds annotations and
// nothing else.
func onlyAnnotations(m psi.NodeRef) bool {
	for _, c := range kids(m) {
		switch c.NumericKind() {
		case psi.KindANNOTATION_ENTRY, psi.KindANNOTATION:
		default:
			if !c.IsTrivia() {
				return false
			}
		}
	}
	return true
}

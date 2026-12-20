package lower

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// block lowers a BLOCK in braces.
func (l *lowerer) block(n psi.NodeRef) *syntax.Block {
	if !n.Valid() {
		l.failAt(l.posAt(len(l.src)), "expected '{'")
	}
	lb, rb := child(n, psi.KindLBRACE), child(n, psi.KindRBRACE)
	p := l.pos(lb)
	if !lb.Valid() {
		// finally x: as FIR, recovering, the block of what follows,
		// which psi starts with an empty error element.
		if e := first(n); !l.recovering || e.NumericKind() != psi.KindERROR_ELEMENT || first(e).Valid() {
			l.fail(n, "expected '{'")
		}
		p = l.pos(n)
	}
	end := l.pos(rb)
	if !rb.Valid() {
		l.missingBrace(n)
		end = l.end(n)
	}
	b := &syntax.Block{P: p, End: end}
	b.Stmts, b.LostJump = l.stmts(n)
	return record(l, b, n)
}

// bodyBlock lowers the BLOCK body of a function, property accessor,
// class initializer or secondary constructor: empty if Signatures skips
// it (SkippedBody).
func (l *lowerer) bodyBlock(n psi.NodeRef) *syntax.Block {
	if !l.signatures || !n.Valid() || !SkippedBody(n) {
		return l.block(n)
	}
	lb, rb := child(n, psi.KindLBRACE), child(n, psi.KindRBRACE)
	if !lb.Valid() || !rb.Valid() {
		return l.block(n)
	}
	return record(l, &syntax.Block{P: l.pos(lb), End: l.pos(rb)}, n)
}

// missingBrace reports the closing brace missing at the end of n. When
// recovering, n is kept, as FIR keeps it, and checked for errors of its
// own; the error is reported with them.
func (l *lowerer) missingBrace(n psi.NodeRef) {
	if l.recovering {
		l.errorLater(l.end(n), "expected '}'")
		return
	}
	l.failAt(l.end(n), "expected '}'")
}

// stmts lowers the statements of a BLOCK, and reports whether one left out,
// recovering, has a jump (syntax.Block.LostJump).
func (l *lowerer) stmts(n psi.NodeRef) (out []syntax.Stmt, lostJump bool) {
	for _, c := range kids(n) {
		switch c.NumericKind() {
		case psi.KindLBRACE, psi.KindRBRACE, psi.KindSEMICOLON:
			continue
		}
		if !l.recovering {
			out = append(out, l.stmt(c))
			continue
		}
		var st syntax.Stmt
		if l.attempt(func() {
			l.syntaxError(c)
			st = l.stmt(c)
		}) {
			out = append(out, st)
			out = append(out, l.refCallArgs(c)...)
			continue
		}
		// An error about a node that is missing is at the end of the
		// file: it belongs to the statement.
		if e := l.errs[len(l.errs)-1]; before(l.end(c), e.Pos) {
			e2 := *e
			e2.Pos = l.pos(c)
			l.errs[len(l.errs)-1] = &e2
		}
		l.lose(c)
		lostJump = lostJump || hasJump(c)
		if v := l.placeholderVar(c); v != nil {
			out = append(out, v)
		}
		out = append(out, l.salvage(c)...)
	}
	return out, lostJump
}

// salvage returns, for statement n that recovery left out, the
// expressions in it that lower on their own, as statements, so that
// they are checked: as kotlinc's FIR keeps the parts of broken code it
// can build, around error expressions, and resolves them. Of text.map
// Any?::toString, the map of text.map. Only those that don't depend on
// what is around them: not a selector, a callee, a jump, or what is in
// a lambda or a declaration, whose names are its own. An annotation's
// arguments are kept, as FIR resolves those of an annotated expression.
// Their syntax errors are reported already, and what lowering them
// reports again is dropped.
func (l *lowerer) salvage(n psi.NodeRef) []syntax.Stmt {
	var out []syntax.Stmt
	var walk func(n psi.NodeRef)
	walk = func(n psi.NodeRef) {
		for _, k := range kids(n) {
			switch k.NumericKind() {
			case psi.KindLAMBDA_EXPRESSION, psi.KindFUNCTION_LITERAL, psi.KindFUN, psi.KindCLASS, psi.KindOBJECT_LITERAL,
				psi.KindOBJECT_DECLARATION, psi.KindPROPERTY, psi.KindTYPE_REFERENCE, psi.KindTYPEALIAS, psi.KindRETURN,
				psi.KindTHROW, psi.KindBREAK, psi.KindCONTINUE, psi.KindOPERATION_REFERENCE, psi.KindLABEL_QUALIFIER,
				psi.KindTYPE_ARGUMENT_LIST, psi.KindMODIFIER_LIST, psi.KindDESTRUCTURING_DECLARATION,
				psi.KindTHIS_EXPRESSION, psi.KindSUPER_EXPRESSION, psi.KindFOR, psi.KindWHILE, psi.KindDO_WHILE,
				psi.KindBODY, psi.KindBLOCK, psi.KindTHEN, psi.KindELSE, psi.KindWHEN_ENTRY, psi.KindCATCH, psi.KindFINALLY:
				// Code that runs only if something else does.
				continue
			}
			if conditional(k) || changesFlow(k) {
				continue
			}
			if !salvageable(k) {
				walk(k)
				continue
			}
			errs, later := len(l.errs), len(l.later)
			var x syntax.Expr
			ok := l.attempt(func() {
				l.syntaxError(k)
				x = l.expr(k)
			})
			l.errs, l.later = l.errs[:errs], l.later[:later]
			if ok {
				out = append(out, &syntax.ExprStmt{X: x})
			} else {
				walk(k)
			}
		}
	}
	walk(n)
	return out
}

// refCallArgs returns, for statement n, the arguments of the calls of
// callable references without parentheses in it, ::foo(x), as
// statements: kotlinc's parser takes them for an error in the reference,
// which lowering leaves out (refError), and FIR resolves them all the
// same.
func (l *lowerer) refCallArgs(n psi.NodeRef) []syntax.Stmt {
	var out []syntax.Stmt
	var walk func(n psi.NodeRef)
	walk = func(n psi.NodeRef) {
		for _, k := range kids(n) {
			if k.NumericKind() == psi.KindERROR_ELEMENT && refError(k) {
				if args := child(k, psi.KindVALUE_ARGUMENT_LIST); args.Valid() {
					out = append(out, l.salvage(args)...)
				}
				continue
			}
			walk(k)
		}
	}
	walk(n)
	return out
}

// salvageable reports whether n is an expression that salvage keeps, if
// it lowers: not one that is a selector, a callee, or a name that its
// parent gives a meaning, such as a callable reference's.
func salvageable(n psi.NodeRef) bool {
	switch n.NumericKind() {
	case psi.KindCALL_EXPRESSION, psi.KindDOT_QUALIFIED_EXPRESSION, psi.KindSAFE_ACCESS_EXPRESSION, psi.KindREFERENCE_EXPRESSION,
		psi.KindCALLABLE_REFERENCE_EXPRESSION, psi.KindBINARY_EXPRESSION, psi.KindBINARY_WITH_TYPE, psi.KindPARENTHESIZED,
		psi.KindPREFIX_EXPRESSION, psi.KindPOSTFIX_EXPRESSION, psi.KindARRAY_ACCESS_EXPRESSION, psi.KindIS_EXPRESSION,
		psi.KindCLASS_LITERAL_EXPRESSION:
	default:
		return false
	}
	p := n.Parent()
	switch p.NumericKind() {
	case psi.KindDOT_QUALIFIED_EXPRESSION, psi.KindSAFE_ACCESS_EXPRESSION, psi.KindARRAY_ACCESS_EXPRESSION:
		// The receiver, not the selector.
		return first(p) == n
	case psi.KindCALL_EXPRESSION, psi.KindCALLABLE_REFERENCE_EXPRESSION, psi.KindCLASS_LITERAL_EXPRESSION, psi.KindUSER_TYPE, psi.KindLABELED_EXPRESSION,
		psi.KindVALUE_ARGUMENT_NAME, psi.KindIMPORT_DIRECTIVE, psi.KindPACKAGE_DIRECTIVE:
		return false
	}
	return true
}

// hasJump reports whether n is or has a return or a throw, outside of
// lambdas and local declarations, whose jumps are their own.
func hasJump(n psi.NodeRef) bool {
	switch n.NumericKind() {
	case psi.KindRETURN, psi.KindTHROW:
		return true
	case psi.KindLAMBDA_EXPRESSION, psi.KindFUNCTION_LITERAL, psi.KindFUN, psi.KindCLASS, psi.KindOBJECT_LITERAL, psi.KindOBJECT_DECLARATION:
		return false
	}
	for _, c := range kids(n) {
		if hasJump(c) {
			return true
		}
	}
	return false
}

// before reports whether a is before b.
func before(a, b syntax.Pos) bool {
	return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col
}

// placeholderVar returns the variable to keep for a local PROPERTY n that
// failed to lower, so that its uses resolve: of an invalid type, which the
// checker reports nothing about, and initialized. It returns nil if n
// isn't a local variable with a name.
func (l *lowerer) placeholderVar(n psi.NodeRef) *syntax.VarStmt {
	name := child(n, psi.KindIDENTIFIER)
	if n.NumericKind() != psi.KindPROPERTY || !name.Valid() {
		return nil
	}
	kw := child(n, psi.KindVAR_KEYWORD)
	pos := l.pos(name)
	if !kw.Valid() {
		kw = child(n, psi.KindVAL_KEYWORD)
	}
	if kw.Valid() {
		pos = l.pos(kw)
	}
	invalid := func() *syntax.TypeRef { return &syntax.TypeRef{P: l.pos(name), Known: &types.InvalidType} }
	init := &syntax.As{X: &syntax.NullLit{}, Ref: invalid()}
	init.X.(*syntax.NullLit).P = l.pos(name)
	init.P = l.pos(name)
	return &syntax.VarStmt{P: pos, Name: ident(name), Mutable: kw.NumericKind() == psi.KindVAR_KEYWORD, Type: invalid(), Init: init}
}

// body lowers a control structure's body, a THEN, ELSE or BODY: a block,
// or a single statement.
func (l *lowerer) body(n psi.NodeRef) *syntax.Block {
	c := first(n)
	if !c.Valid() || c.NumericKind() == psi.KindSEMICOLON {
		// while (f());: the body is empty, at the semicolon. So is a
		// then branch of if (c) ; else x, which keeps the semicolon.
		return record(l, &syntax.Block{P: l.pos(n)}, n)
	}
	if l.recovering && emptyBody(c) {
		// if (c) with nothing after it: FIR's branch is an error
		// expression, of no type.
		return record(l, &syntax.Block{P: l.pos(c), Stmts: []syntax.Stmt{&syntax.ExprStmt{X: syntax.Invalid(l.pos(c))}}}, n)
	}
	return l.bodyOf(c)
}

// bodyOf lowers statement n as a control structure's body.
func (l *lowerer) bodyOf(n psi.NodeRef) *syntax.Block {
	if n.NumericKind() == psi.KindBLOCK {
		return l.block(n)
	}
	if n.NumericKind() == psi.KindLABELED_EXPRESSION {
		n, _ = l.innermostLabel(n)
		// while (c) a@ { ... }: a labeled block, kotlinc's parser's, where
		// kc's reads a lambda. Its label names no loop, so a jump to it
		// is an error.
		if x := exprChild(n); x.NumericKind() == psi.KindBLOCK {
			l.label(n)
			return l.block(x)
		}
	}
	if n.NumericKind() == psi.KindANNOTATED_EXPRESSION {
		// -> @Suppress("x") { ... }: a block, whose annotations are
		// dropped but those with use-site targets (see
		// syntax.UseSiteAnnotations).
		if x := exprChild(n); x.NumericKind() == psi.KindBLOCK {
			as := l.annotationsOf(n)
			b := l.block(x)
			syntax.Annotate(&l.annotated, b, syntax.UseSiteAnnotations(as))
			return b
		}
	}
	return record(l, &syntax.Block{P: l.pos(n), Stmts: []syntax.Stmt{l.stmt(n)}}, n)
}

// stmtModifiers splits the modifiers of a local declaration as kc reads
// them: the annotations before the first modifier keyword, which it
// reads as a statement's, and the modifiers from that keyword on. It
// returns the keyword's position, if there is one.
func (l *lowerer) stmtModifiers(n psi.NodeRef) (as []syntax.Annotation, m syntax.Modifiers, kw syntax.Pos, hasKw bool) {
	cs := kids(child(n, psi.KindMODIFIER_LIST))
	i := 0
	for ; i < len(cs); i++ {
		switch cs[i].NumericKind() {
		case psi.KindANNOTATION_ENTRY:
			as = append(as, l.annotation(cs[i]))
			continue
		case psi.KindANNOTATION:
			as = append(as, l.bracketAnnotations(cs[i])...)
			continue
		}
		break
	}
	if i < len(cs) {
		kw, hasKw = l.pos(cs[i]), true
	}
	m = l.modifiersOf(cs[i:])
	return
}

// leftOperandKinds are the expressions whose first child is their left
// operand, where a statement's leading annotations end up in psi.
var leftOperandKinds = map[psi.Kind]bool{
	psi.KindBINARY_EXPRESSION: true, psi.KindBINARY_WITH_TYPE: true, psi.KindIS_EXPRESSION: true,
	psi.KindDOT_QUALIFIED_EXPRESSION: true, psi.KindSAFE_ACCESS_EXPRESSION: true,
	psi.KindERROR_SAFE_ACCESS_EXPRESSION: true, psi.KindCALL_EXPRESSION: true,
	psi.KindARRAY_ACCESS_EXPRESSION: true, psi.KindPOSTFIX_EXPRESSION: true,
	psi.KindCALLABLE_REFERENCE_EXPRESSION: true, psi.KindCLASS_LITERAL_EXPRESSION: true,
}

// hoist returns the annotations that start statement n: kc reads them
// as the statement's, where psi puts them on its leftmost operand.
func (l *lowerer) hoist(n psi.NodeRef) []syntax.Annotation {
	var as []syntax.Annotation
	for cur := n; cur.Valid(); {
		for leftOperandKinds[cur.NumericKind()] && isExpr(first(cur)) {
			cur = first(cur)
		}
		if cur.NumericKind() != psi.KindANNOTATED_EXPRESSION {
			break
		}
		as = append(as, l.annotationsOf(cur)...)
		l.hoisted[cur.ID()] = true
		cur = exprChild(cur)
	}
	return as
}

// stmt lowers a statement.
func (l *lowerer) stmt(n psi.NodeRef) syntax.Stmt {
	switch n.NumericKind() {
	case psi.KindPROPERTY:
		return l.localVar(n)
	case psi.KindDESTRUCTURING_DECLARATION:
		as, m, _, hasKw := l.stmtModifiers(n)
		if m.Contexts != nil {
			// As kotlinc, reported and dropped; the declaration is kept.
			l.errorLater(m.ContextP, "context parameters are unsupported in this position")
			m.Contexts = nil
		}
		kw := child(n, psi.KindVAL_KEYWORD)
		if !kw.Valid() {
			kw = child(n, psi.KindVAR_KEYWORD)
		}
		if !kw.Valid() {
			// (val a, var b) = e or [val a] = e, whose entries say
			// whether they are var.
			if kw = child(n, psi.KindLPAR); !kw.Valid() {
				kw = child(n, psi.KindLBRACKET)
			}
		}
		d := &syntax.Destructure{P: l.pos(kw), Mutable: kw.NumericKind() == psi.KindVAR_KEYWORD}
		d.Names, d.Types, d.Annotations, d.Form = l.destructuringEntries(n)
		d.NamesP = l.destructPos
		for _, w := range m.Written {
			// As kotlinc: public val (a, b) = e, or const (val a) = e.
			l.errorLater(w.P, "modifier '%s' is not applicable to 'destructuring declaration'", w.Name)
		}
		if !has(n, psi.KindEQ) {
			// As kotlinc, an error that leaves the declaration checked,
			// with a value of no type; not reported again where its
			// entries have syntax errors.
			if !l.recovering || !hasError(n) {
				l.errorLater(l.pos(n), "initializer required for destructuring declaration")
			}
			d.Init, d.NoInit = syntax.Invalid(l.end(n)), true
		} else {
			d.Init = l.expr(exprAfter(n, psi.KindEQ))
		}
		if hasKw {
			syntax.Annotate(&l.annotated, d, m.Annotations)
		}
		syntax.Annotate(&l.annotated, d, as)
		return record(l, d, n)
	case psi.KindFUN:
		if !has(n, psi.KindIDENTIFIER) {
			break
		}
		as, m, _, _ := l.stmtModifiers(n)
		lf := l.localFun(n, m)
		lf.Decl.Annotations = append(as, lf.Decl.Annotations...)
		return record(l, lf, n)
	case psi.KindCLASS, psi.KindOBJECT_DECLARATION:
		// A named local object is kept: the checker reports it, as
		// kotlinc, and checks its body.
		as, m, _, _ := l.stmtModifiers(n)
		lc := l.localClass(n, m)
		lc.Annotations = append(as, lc.Annotations...)
		return record(l, lc, n)
	case psi.KindTYPEALIAS:
		if !l.recovering {
			l.fail(n, "unexpected typealias")
		}
		return &syntax.ExprStmt{X: l.localTypeAlias(n)}
	}

	as := l.hoist(n)
	s := l.stmt1(l.annotatedStmt(n))
	if es, ok := s.(*syntax.ExprStmt); ok {
		if lam, ok := es.X.(*syntax.Lambda); ok {
			for _, a := range as {
				syntax.AnnotateLambda(lam, a)
			}
		}
		syntax.Annotate(&l.annotated, es.X, as)
	} else {
		syntax.Annotate(&l.annotated, s, as)
	}
	return s
}

// annotatedStmt returns the statement an ANNOTATED_EXPRESSION n whose
// annotations hoist took annotates, if it is one that only a statement
// can be: a loop, a labeled loop or an assignment, as in
// @Suppress("x") while (f()) {}. Otherwise it returns n.
func (l *lowerer) annotatedStmt(n psi.NodeRef) psi.NodeRef {
	x := n
	for x.NumericKind() == psi.KindANNOTATED_EXPRESSION && l.hoisted[x.ID()] {
		x = exprChild(x)
	}
	switch x.NumericKind() {
	case psi.KindFOR, psi.KindWHILE, psi.KindDO_WHILE, psi.KindLABELED_EXPRESSION:
		return x
	case psi.KindBINARY_EXPRESSION:
		if _, ok := assignOps[opOf(x).NumericKind()]; ok {
			return x
		}
	}
	return n
}

// typeParamOfOuter reports whether type reference t of typealias n is
// a type parameter, nullable or not, of a declaration around n.
func (l *lowerer) typeParamOfOuter(n, t psi.NodeRef) bool {
	name := strings.TrimSuffix(strings.TrimSpace(t.Text()), "?")
	for p := n.Parent(); p.Valid(); p = p.Parent() {
		for _, tp := range kids(child(p, psi.KindTYPE_PARAMETER_LIST)) {
			if tp.NumericKind() == psi.KindTYPE_PARAMETER && ident(child(tp, psi.KindIDENTIFIER)) == name {
				return true
			}
		}
	}
	return false
}

func (l *lowerer) stmt1(n psi.NodeRef) syntax.Stmt {
	switch n.NumericKind() {
	case psi.KindLABELED_EXPRESSION:
		var outer []string
		first := n
		n, outer = l.innermostLabel(n)
		x := exprChild(n)
		switch x.NumericKind() {
		case psi.KindFOR, psi.KindWHILE, psi.KindDO_WHILE:
			s := l.stmt1(x)
			switch s := s.(type) {
			case *syntax.For:
				s.Label = l.label(n)
				if len(outer) > 0 {
					s.OuterLabelP = l.pos(child(first, psi.KindLABEL_QUALIFIER))
				}
			case *syntax.While:
				s.Label = l.label(n)
			}
			l.deadLabel(s, outer...)
			return s
		}
	case psi.KindFOR:
		f := &syntax.For{P: l.pos(n)}
		vp := child(n, psi.KindVALUE_PARAMETER)
		if !vp.Valid() {
			l.failAt(l.end(n), "expected a name")
		}
		if m := child(vp, psi.KindMODIFIER_LIST); m.Valid() {
			// Only annotations: for (@A x in xs). As kotlinc, a loop
			// variable's modifiers are reported, and the loop kept.
			for _, c := range kids(m) {
				switch k := c.NumericKind(); {
				case k == psi.KindANNOTATION_ENTRY || k == psi.KindANNOTATION:
				case c.IsLeaf():
					l.errorLater(l.pos(c), "modifier '%s' is not applicable to 'local variable'", c.Text())
				case k == psi.KindCONTEXT_PARAMETER_LIST:
					// As kotlinc, reported, and the loop kept.
					l.errorLater(l.pos(c), "context parameters are unsupported in this position")
				default:
					l.unexpected(m)
				}
			}
			f.Annotations = l.annotationsOf(m)
		}
		for _, k := range kids(vp) {
			if k.NumericKind() == psi.KindVAL_KEYWORD || k.NumericKind() == psi.KindVAR_KEYWORD {
				syntax.ValOnParam(k.Text(), "loop", l.pos(k), l)
			}
		}
		if d := child(vp, psi.KindDESTRUCTURING_DECLARATION); d.Valid() {
			f.Names, f.Types, f.Entries, f.Form = l.destructuringEntries(d)
			f.NamesP = l.destructPos
		} else {
			id := child(vp, psi.KindIDENTIFIER)
			f.Var, f.VarP, f.Unnamed = ident(id), l.pos(id), id.Text() == "_"
			if t := child(vp, psi.KindTYPE_REFERENCE); t.Valid() {
				f.Type = l.typeRef(t)
			}
		}
		if r := child(n, psi.KindLOOP_RANGE); l.recovering && (!r.Valid() || first(r).NumericKind() == psi.KindERROR_ELEMENT) {
			// for (x) or for (x in ): as kotlinc, a range of no type,
			// whose iterator() the checker reports.
			f.Range, f.NoRange = syntax.Invalid(l.pos(n)), true
		} else {
			f.Range = l.expr(exprChild(r))
		}
		f.Body = l.loopBody(n)
		return record(l, f, n)
	case psi.KindWHILE:
		w := &syntax.While{P: l.pos(n), Cond: l.expr(exprChild(child(n, psi.KindCONDITION)))}
		w.Body = l.loopBody(n)
		return record(l, w, n)
	case psi.KindDO_WHILE:
		w := &syntax.While{P: l.pos(n), Do: true}
		if b := child(n, psi.KindBODY); b.Valid() {
			w.Body = l.body(b)
		} else {
			w.Body = &syntax.Block{P: l.pos(child(n, psi.KindWHILE_KEYWORD))}
		}
		w.Cond = l.expr(exprChild(child(n, psi.KindCONDITION)))
		return record(l, w, n)
	case psi.KindBINARY_EXPRESSION:
		op := opOf(n)
		if k, ok := assignOps[op.NumericKind()]; ok {
			ops := operands(n)
			if len(ops) != 2 && l.recovering {
				ops = withMissingOperands(n) // x += with nothing after
			}
			if len(ops) != 2 {
				l.failAt(l.end(op), "expected an expression")
			}
			a := &syntax.Assign{P: l.pos(op), Op: k, Target: l.expr(ops[0]), Value: l.expr(ops[1])}
			return record(l, a, n)
		}
	}
	return &syntax.ExprStmt{X: l.expr(n)}
}

// loopBody lowers the BODY of a for or while loop.
func (l *lowerer) loopBody(n psi.NodeRef) *syntax.Block {
	b := child(n, psi.KindBODY)
	if !b.Valid() {
		l.failAt(l.end(n), "expected an expression")
	}
	return l.body(b)
}

// localVar lowers a local PROPERTY.
func (l *lowerer) localVar(n psi.NodeRef) *syntax.VarStmt {
	as, m, kwPos, hasKw := l.stmtModifiers(n)
	if m.Contexts != nil {
		// As kotlinc, reported and dropped; the variable is kept.
		l.errorLater(m.ContextP, "context parameters are unsupported in this position")
		m.Contexts = nil
	}
	kw := child(n, psi.KindVAL_KEYWORD)
	if !kw.Valid() {
		kw = child(n, psi.KindVAR_KEYWORD)
	}
	name := child(n, psi.KindIDENTIFIER)
	if !name.Valid() {
		l.failAt(l.end(kw), "expected a name")
	}
	l.reserved(name, true)
	var tps []*syntax.TypeParam
	if c := child(n, psi.KindTYPE_PARAMETER_LIST); c.Valid() && !has(n, psi.KindTYPE_CONSTRAINT_LIST) {
		tps = l.typeParams(c)
		l.errorLater(l.pos(c), syntax.LocalTypeParamsMsg)
	}
	for _, k := range []psi.Kind{psi.KindTYPE_PARAMETER_LIST, psi.KindPROPERTY_ACCESSOR, psi.KindTYPE_CONSTRAINT_LIST} {
		if k == psi.KindTYPE_PARAMETER_LIST && tps != nil {
			continue
		}
		if c := child(n, k); c.Valid() {
			l.unexpected(c)
		}
	}
	t := child(n, psi.KindTYPE_REFERENCE)
	if c := prev(name); c.NumericKind() == psi.KindDOT {
		r := prev(c)
		if r.NumericKind() != psi.KindTYPE_REFERENCE {
			l.unexpected(c)
		}
		// val String.n = 1: as kotlinc, a local variable, without the
		// receiver, its type the one after the name.
		l.errorLater(l.pos(r), "local extension properties are not allowed")
		t = psi.NodeRef{}
		for c := next(name); c.Valid(); c = next(c) {
			if c.NumericKind() == psi.KindTYPE_REFERENCE {
				t = c
				break
			}
		}
	}
	vs := &syntax.VarStmt{P: l.pos(kw), NameP: l.pos(name), Name: ident(name), Unnamed: name.Text() == "_", Mutable: kw.NumericKind() == psi.KindVAR_KEYWORD, TypeParams: tps}
	record(l, vs, n)
	if t.Valid() {
		vs.Type = l.typeRef(t)
	}
	switch {
	case has(n, psi.KindPROPERTY_DELEGATE):
		d := child(n, psi.KindPROPERTY_DELEGATE)
		vs.ByP = l.pos(child(d, psi.KindBY_KEYWORD))
		vs.Delegate = l.expr(exprAfter(d, psi.KindBY_KEYWORD))
	case has(n, psi.KindEQ):
		vs.EqP = l.pos(child(n, psi.KindEQ))
		init := exprAfter(n, psi.KindEQ)
		if d := next(child(n, psi.KindEQ)); !init.Valid() && l.recovering && declOperand(d) {
			init = d // val b = typealias B = A: see declOperand
		}
		vs.Init = l.expr(init)
	case vs.Type == nil:
		l.errorLater(l.pos(name), "this variable must either have an explicit type or be initialized")
		vs.Type = &syntax.TypeRef{P: l.pos(name), Known: &types.InvalidType}
	}
	if hasKw {
		vs.Lateinit, vs.LateinitP = m.Lateinit, kwPos
		vs.Mods = m.Written
		syntax.Annotate(&l.annotated, vs, m.Annotations)
	}
	syntax.Annotate(&l.annotated, vs, as)
	return vs
}

// conditional reports whether n is the right operand of &&, || or ?:,
// which runs only as the left one says.
func conditional(n psi.NodeRef) bool {
	p := n.Parent()
	if p.NumericKind() != psi.KindBINARY_EXPRESSION || first(p) == n {
		return false
	}
	op := child(p, psi.KindOPERATION_REFERENCE)
	switch first(op).NumericKind() {
	case psi.KindANDAND, psi.KindOROR, psi.KindELVIS:
		return true
	}
	return false
}

// changesFlow reports whether n is or has what changes what the code
// after it knows: x!!, x as T, or an assignment, which salvage leaves
// out, as code that may not run, or a jump. An operator is one only as
// an operation: not the = of a named argument, or one in an error
// element.
func changesFlow(n psi.NodeRef) bool {
	switch n.NumericKind() {
	case psi.KindLAMBDA_EXPRESSION, psi.KindOBJECT_LITERAL:
		return false
	case psi.KindEXCLEXCL, psi.KindAS_KEYWORD, psi.KindAS_SAFE, psi.KindEQ, psi.KindPLUSEQ, psi.KindMINUSEQ, psi.KindMULTEQ,
		psi.KindDIVEQ, psi.KindPERCEQ, psi.KindPLUSPLUS, psi.KindMINUSMINUS:
		return n.Parent().NumericKind() == psi.KindOPERATION_REFERENCE
	case psi.KindRETURN, psi.KindTHROW, psi.KindBREAK, psi.KindCONTINUE:
		return true
	}
	for _, c := range kids(n) {
		if changesFlow(c) {
			return true
		}
	}
	return false
}

// inInlineFun reports whether n is in the body of an inline function,
// the innermost function around it.
func inInlineFun(n psi.NodeRef) bool {
	for p := n.Parent(); p.Valid(); p = p.Parent() {
		if p.NumericKind() == psi.KindFUN {
			return p.ChildKind(psi.KindMODIFIER_LIST).ChildKind(psi.KindINLINE_KEYWORD).Valid()
		}
	}
	return false
}

// localTypeAlias reports local typealias n, recovering, and returns the
// expression of no type that stands for it.
func (l *lowerer) localTypeAlias(n psi.NodeRef) syntax.Expr {
	// As kotlinc, without LocalTypeAliases, which kc doesn't support,
	// a local typealias is reported and declares nothing. With it,
	// as kotlinc's tests assume, one in an inline function is still
	// unsupported.
	if inInlineFun(n) {
		l.errorLater(l.pos(n), "unsupported [local type aliases in inline functions]")
	} else {
		l.errorLater(l.pos(n), "%s", `the feature "local type aliases" is experimental and should be enabled explicitly. This can be done by supplying the compiler argument '-Xlocal-type-aliases', but note that no stability guarantees are provided`)
	}
	if t := child(n, psi.KindTYPE_REFERENCE); t.Valid() && l.typeParamOfOuter(n, t) {
		l.errorLater(l.pos(t), "typealias should expand to a class, an interface or an object, not a type parameter")
	}
	x := syntax.Invalid(l.pos(n))
	// Its annotations, which kotlinc checks as a typealias's
	// (incompleteCode/classesAndPropertiesAsExpressions.kt).
	if as := l.modifiers(child(n, psi.KindMODIFIER_LIST)).Annotations; len(as) > 0 {
		syntax.Annotate(&l.annotated, x, as)
		if l.localAliases == nil {
			l.localAliases = map[syntax.Expr]bool{}
		}
		l.localAliases[x] = true
	}
	return x
}

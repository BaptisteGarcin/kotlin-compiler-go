package psi

// Port of AbstractKotlinParsing and the token-stream pattern helpers from
// Kotlin 2.5.0 (see THIRD_PARTY_NOTICES.md). Java's overloads become
// separate methods: expect(k), expectMsg(k, msg), expectRS(k, msg, rs).

type abstractParsing struct {
	b psiBuilder
	// base is b when b is a plain builder (direct is set), so that the
	// hot paths below call the builder's methods directly rather than
	// through the interface. Under a truncated or by-clause view it is
	// noBuilder, which the fast paths below never take.
	base   *builder
	direct bool
	isLazy bool
	marks  *builder // the builder under b's views

	// opens is matchTokenStreamPredicate's stack of open brackets, kept
	// for its storage.
	opens []Kind
}

// probe readies a negative fast path, which returns early where the
// ported code would mark, find nothing to parse and roll back. It does
// what mark and RollbackTo together do to the builder: mark skips the
// whitespace, and RollbackTo returns to that token, which is then
// checked. It reports false, doing nothing, when the fast path can't be
// taken: under a builder view, or before the first live production, as
// mark skips no whitespace there but the ported code's token checks do.
//
// After probe, the fast path may return early only where the ported code
// would roll back having done nothing else, such as remap the current
// token, and it must read through the builder (tt, rawLookup and so on)
// so that a speculative parse sees the reads.
func (p *abstractParsing) probe() bool {
	b := p.base
	if !p.direct || !b.anyLive() {
		return false
	}
	b.skipWhitespace()
	if b.st == stUnchecked {
		b.st = stChecked
	}
	return true
}

// noBuilder is the base of a parsing over a builder view: never written,
// it knows no current token.
var noBuilder = &builder{}

func (p *abstractParsing) getLastToken() Kind {
	i := 1
	cur := p.b.currentOffset()
	for i <= cur && whiteSpaceOrCommentSet.has(p.b.rawLookup(-i)) {
		i++
	}
	return p.b.rawLookup(-i)
}

func (p *abstractParsing) error(msg string)     { p.b.error(msg) }
func (p *abstractParsing) lookahead(k int) Kind { return p.b.lookAhead(k) }

// mark calls the underlying builder's mark, which no view overrides.
func (p *abstractParsing) mark() Marker { return p.marks.mark() }

// checkpoint, markAt and release are the underlying builder's (see
// builder.checkpoint).
func (p *abstractParsing) checkpoint() checkpoint     { return p.marks.checkpoint() }
func (p *abstractParsing) markAt(c checkpoint) Marker { return p.marks.markAt(c) }
func (p *abstractParsing) release(c checkpoint)       { p.marks.release(c) }
func (p *abstractParsing) rollbackTo(c checkpoint)    { p.marks.rollbackTo(c) }

func (p *abstractParsing) eof() bool {
	if b := p.base; b.st != stUnchecked {
		return b.cur >= b.n
	}
	return p.eofSlow()
}

func (p *abstractParsing) eofSlow() bool {
	if p.direct {
		return p.base.eof()
	}
	return p.b.eof()
}

// advance's fast path is advanceLexer's for a current token that is
// known and isn't a joined one.
func (p *abstractParsing) advance() {
	if b := p.base; b.st == stSimple {
		b.cur++
		b.st = stUnchecked
		return
	}
	p.advanceSlow()
}

func (p *abstractParsing) advanceSlow() {
	if p.direct {
		p.base.advanceLexer()
		return
	}
	p.b.advanceLexer()
}

func (p *abstractParsing) tt() Kind {
	if statsOn {
		stats.tts++
	}
	if b := p.base; b.st >= stKnown {
		return b.curTT
	}
	return p.ttSlow()
}

func (p *abstractParsing) ttSlow() Kind {
	if p.direct {
		return p.base.tokenTypeSlow()
	}
	return p.b.tokenType()
}

func (p *abstractParsing) newlineBefore() bool {
	if p.direct {
		return p.base.newlineBeforeCurrentToken()
	}
	return p.b.newlineBeforeCurrentToken()
}

func (p *abstractParsing) advanceN(n int) {
	for i := 0; i < n; i++ {
		p.advance()
	}
}

func (p *abstractParsing) advanceAt(k Kind) { p.b.advanceLexer() }

func (p *abstractParsing) tokenText() string {
	s, _ := p.b.tokenText()
	return s
}

func (p *abstractParsing) expectMsg(k Kind, msg string) bool { return p.expectRS(k, msg, nil) }

func (p *abstractParsing) expectRS(k Kind, msg string, rs *tokenSet) bool {
	if p.expect(k) {
		return true
	}
	p.errorWithRecovery(msg, rs)
	return false
}

func (p *abstractParsing) expect(k Kind) bool {
	if p.at(k) {
		p.advance()
		return true
	}
	if t, ok := p.b.tokenText(); k == KindIDENTIFIER && ok && t == "`" {
		p.advance()
	}
	return false
}

func (p *abstractParsing) expectNoAdvance(k Kind, msg string) {
	if p.at(k) {
		p.advance()
		return
	}
	p.error(msg)
}

func (p *abstractParsing) errorWithRecovery(msg string, rs *tokenSet) {
	t := p.tt()
	if rs == nil || rs.has(t) || t == KindLBRACE || t == KindRBRACE ||
		rs.has(kEOLOrSemicolon) && (p.eof() || t == KindSEMICOLON || p.newlineBefore()) {
		p.error(msg)
	} else {
		p.errorAndAdvance(msg)
	}
}

func (p *abstractParsing) errorAndAdvance(msg string) { p.errorAndAdvanceN(msg, 1) }

func (p *abstractParsing) errorAndAdvanceN(msg string, n int) {
	m := p.mark()
	p.advanceN(n)
	m.Error(msg)
}

// _at is the side-effect-free at.
func (p *abstractParsing) _at(k Kind) bool {
	if b := p.base; b.st >= stKnown && k != kEOLOrSemicolon {
		return b.curTT == k
	}
	return p._atSlow(k)
}

func (p *abstractParsing) _atSlow(k Kind) bool { return p.tokenMatches(p.tt(), k) }

func (p *abstractParsing) tokenMatches(t, k Kind) bool {
	if t == k {
		return true
	}
	if k == kEOLOrSemicolon {
		if p.eof() || t == KindSEMICOLON || p.newlineBefore() {
			return true
		}
	}
	return false
}

func (p *abstractParsing) at(k Kind) bool {
	if hardKind[k] && p.base.st >= stKnown {
		return p.base.curTT == k
	}
	return p.atRest(k)
}

// atHard is at for a kind k that hardKind holds, which the caller
// knows: a known token is k or not, and nothing is remapped.
func (p *abstractParsing) atHard(k Kind) bool {
	if b := p.base; b.st >= stKnown {
		return b.curTT == k
	}
	return p.atRest(k)
}

func (p *abstractParsing) atRest(k Kind) bool {
	b := p.base
	if b.st < stKnown && p.direct {
		b.tokenTypeSlow()
	}
	if b.st >= stKnown {
		// Fast path: the known token is k, or can match k only as
		// IDENTIFIER, a soft keyword or EOL_OR_SEMICOLON can.
		t := b.curTT
		if t == k {
			return true
		}
		if hardKind[k] {
			return false
		}
		if k == KindIDENTIFIER {
			if !isSoftKeyword(t) {
				return false
			}
		} else if k != kEOLOrSemicolon && t != KindIDENTIFIER {
			return false // k is a soft keyword
		}
	}
	return p.atSlow(k)
}

// hardKind holds the kinds k for which at(k) is just tt() == k: not
// IDENTIFIER, a soft keyword or EOL_OR_SEMICOLON, which can match other
// tokens or remap the current one. It is indexed by any Kind, so that at
// needs no bounds check.
var hardKind [1 << 16]bool

func init() {
	for k := range Kind(512) {
		hardKind[k] = k != KindIDENTIFIER && k != kEOLOrSemicolon && !isSoftKeyword(k)
	}
}

func (p *abstractParsing) atSlow(k Kind) bool {
	if statsOn {
		stats.ats++
	}
	t := p.tt()
	if p.tokenMatches(t, k) {
		return true
	}
	if t == KindIDENTIFIER && isSoftKeyword(k) && p.b.softKeyword() == k {
		p.b.remapCurrentToken(k)
		return true
	}
	if k == KindIDENTIFIER && isSoftKeyword(t) {
		p.b.remapCurrentToken(KindIDENTIFIER)
		return true
	}
	return false
}

// _atSet is the side-effect-free atSet.
func (p *abstractParsing) _atSet(s *tokenSet) bool {
	t := p.tt()
	if s.has(t) {
		return true
	}
	if s.has(kEOLOrSemicolon) {
		if p.eof() || t == KindSEMICOLON || p.newlineBefore() {
			return true
		}
	}
	return false
}

func (p *abstractParsing) atSet(s *tokenSet) bool {
	b := p.base
	if b.st < stKnown && p.direct {
		b.tokenTypeSlow()
	}
	if b.st >= stKnown {
		// Fast path: a known token is in s, or matches nothing else of s.
		t := b.curTT
		if s.has(t) {
			return true
		}
		if t != KindIDENTIFIER && !isSoftKeyword(t) && !s.has(kEOLOrSemicolon) {
			return false
		}
	}
	return p.atSetSlow(s)
}

func (p *abstractParsing) atSetSlow(s *tokenSet) bool {
	if statsOn {
		stats.atSets++
	}
	if p._atSet(s) {
		return true
	}
	t := p.tt()
	if t == KindIDENTIFIER {
		if kw := p.b.softKeyword(); kw != 0 && s.has(kw) {
			p.b.remapCurrentToken(kw)
			return true
		}
	} else if s.has(KindIDENTIFIER) && isSoftKeyword(t) {
		p.b.remapCurrentToken(KindIDENTIFIER)
		return true
	}
	return false
}

func (p *abstractParsing) consumeIf(k Kind) bool {
	if p.at(k) {
		p.advance()
		return true
	}
	return false
}

func (p *abstractParsing) skipUntil(s tokenSet) {
	stopAtEOL := s.has(kEOLOrSemicolon)
	for !p.eof() && !s.has(p.tt()) && !(stopAtEOL && p.at(kEOLOrSemicolon)) {
		p.advance()
	}
}

func (p *abstractParsing) errorUntil(msg string, s tokenSet) {
	m := p.mark()
	p.skipUntil(s)
	m.Error(msg)
}

// errorIf is AbstractKotlinParsing.errorIf for a marker that is
// checkpoint c: it is made only for the error.
func (p *abstractParsing) errorIf(c checkpoint, cond bool, msg string) {
	if cond {
		p.markAt(c).Error(msg)
	}
	p.release(c)
}

// optionalMarker is AbstractKotlinParsing.OptionalMarker.
type optionalMarker struct {
	p      *abstractParsing
	m      Marker
	ok     bool
	offset int
}

func (p *abstractParsing) newOptionalMarker(actuallyMark bool) optionalMarker {
	o := optionalMarker{p: p, ok: actuallyMark}
	if actuallyMark {
		o.m = p.mark()
	}
	o.offset = p.b.currentOffset()
	return o
}

func (o optionalMarker) done(k Kind) {
	if o.ok {
		o.m.Done(k)
	}
}

func (o optionalMarker) error(msg string) {
	if !o.ok {
		return
	}
	if o.offset == o.p.b.currentOffset() {
		o.m.Drop() // no empty errors
	} else {
		o.m.Error(msg)
	}
}

func (o optionalMarker) drop() {
	if o.ok {
		o.m.Drop()
	}
}

func (p *abstractParsing) eol() bool { return p.newlineBefore() || p.eof() }

func closeDeclarationWithCommentBinders(m Marker, k Kind, precedingNonDocComments bool) {
	m.Done(k)
	left := precedingDocCommentsBinder
	if precedingNonDocComments {
		left = precedingCommentsBinder
	}
	m.SetCustomEdgeTokenBinders(left, trailingCommentsBinder)
}

// ---- token stream patterns ----

// tokenStreamPattern is TokenStreamPattern.
type tokenStreamPattern interface {
	processToken(offset int, topLevel bool) bool
	result() int
	isTopLevel(openAngleBrackets, openBrackets, openBraces, openParentheses int) bool
	handleUnmatchedClosing(k Kind) bool
	reset()
}

// abstractTokenStreamPattern is AbstractTokenStreamPattern.
type abstractTokenStreamPattern struct{ lastOccurrence int }

func (a *abstractTokenStreamPattern) fail()       { a.lastOccurrence = -1 }
func (a *abstractTokenStreamPattern) result() int { return a.lastOccurrence }
func (a *abstractTokenStreamPattern) reset()      { a.lastOccurrence = -1 }
func (a *abstractTokenStreamPattern) isTopLevel(angle, brackets, braces, parens int) bool {
	return braces == 0 && brackets == 0 && parens == 0 && angle == 0
}
func (a *abstractTokenStreamPattern) handleUnmatchedClosing(Kind) bool { return false }

func (p *abstractParsing) matchTokenStreamPredicate(pattern tokenStreamPattern) int {
	pos := p.mark()
	opens := p.opens[:0]
	angle, braces, parens, brackets := 0, 0, 0, 0
	for !p.eof() {
		if pattern.processToken(p.b.currentOffset(), pattern.isTopLevel(angle, brackets, braces, parens)) {
			break
		}
		switch p.tt() {
		case KindLPAR:
			parens++
			opens = append(opens, KindLPAR)
		case KindLT:
			angle++
			opens = append(opens, KindLT)
		case KindLBRACE:
			braces++
			opens = append(opens, KindLBRACE)
		case KindLBRACKET:
			brackets++
			opens = append(opens, KindLBRACKET)
		case KindRPAR:
			parens--
			matched := false
			if len(opens) > 0 {
				top := opens[len(opens)-1]
				opens = opens[:len(opens)-1]
				matched = top == KindLPAR
			}
			if !matched && pattern.handleUnmatchedClosing(KindRPAR) {
				// Java's "break" here only leaves the switch.
			}
		case KindGT:
			angle--
		case KindRBRACE:
			braces--
		case KindRBRACKET:
			brackets--
		}
		p.advance()
	}
	pos.RollbackTo()
	p.opens = opens[:0]
	return pattern.result()
}

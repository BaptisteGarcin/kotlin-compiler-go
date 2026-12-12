package psi

// builder is a port of IntelliJ's PsiBuilderImpl combined with Kotlin's
// SemanticWhitespaceAwarePsiBuilderImpl (see THIRD_PARTY_NOTICES.md).
// The parser records a production list of start, done and error entries
// over the token array; balance and emit turn it into a tree.

// binderID names a WhitespacesAndCommentsBinder.
type binderID uint8

const (
	defaultLeftBinder  binderID = iota // bind no leading trivia
	defaultRightBinder                 // bind no trailing trivia
	precedingCommentsBinder
	precedingDocCommentsBinder
	trailingCommentsBinder
	precedingAllCommentsBinder
	trailingAllCommentsBinder
	doNotBindAnything
	bindFirstShebangWithWhitespaceOnly
	precedingAllBinder // BindAll(false)
	trailingAllBinder  // BindAll(true)
)

const (
	prodStart uint8 = iota
	prodDone
	prodError
	// prodDropped is a dropped marker's start, which Drop leaves in place
	// rather than moving every later production; emit removes it.
	prodDropped
)

// prod is one production entry.
type prod struct {
	m    int32 // marker index
	lex  int32 // lexeme index
	kind uint8
}

// markerData is a marker's data, in 8 bytes without pointers, so that
// the garbage collector needn't scan the marker list and mark stores it
// whole: error messages are in builder.msgs.
type markerData struct {
	typ   Kind
	bind  uint8 // the left binder, and the right one << 4
	flags uint8 // mCollapsed, mLazy, mHasMsg
	// prod is the index the start production had when it was added;
	// Precede can since have moved it to a later index (startIndex).
	prod int32
}

const (
	mCollapsed uint8 = 1 << iota
	mLazy            // collapsed lazily; reparsed when the tree is built
	mHasMsg          // an ERROR_ELEMENT or error item with a message in builder.msgs
)

// defaultBinders is markerData.bind for the default edge binders.
const defaultBinders = uint8(defaultLeftBinder) | uint8(defaultRightBinder)<<4

func (d *markerData) left() binderID  { return binderID(d.bind & 15) }
func (d *markerData) right() binderID { return binderID(d.bind >> 4) }

// Marker is PsiBuilder.Marker.
type Marker struct {
	b *builder
	i int32
}

type builder struct {
	src    string
	types  []Kind  // token kinds; remapCurrentToken writes here
	starts []int32 // len(types)+1 token start offsets
	soft   []Kind  // the soft keyword each IDENTIFIER spells, or 0 (tokenize)
	n      int
	base0  int // index of types[0] in the whole file's token array

	cur int
	// st says whether the whitespace before cur has been skipped and
	// whether curTT is the current token's type. Whatever moves cur,
	// changes a token's kind or changes the joining mode forgets curTT,
	// and so does the start of a speculative parse, which must see every
	// read.
	st    curState
	curTT Kind

	markers []markerData
	prods   []prod
	// msgs holds the error messages of the markers whose mHasMsg is set.
	// A marker index can be reused after a rollback, which the flag
	// guards against.
	msgs map[int32]string

	// newlines and join are the stacks of the newline and complex-token
	// joining modes, whose tops are newlinesOn and joinOn.
	newlines []bool
	join     []bool

	newlinesOn, joinOn bool

	// lastPrecede is the highest marker index Precede made, or -1.
	lastPrecede int32

	// attempts counts the speculative parses running, and remaps holds the
	// token kinds they set, which a rollback keeps. readLo and readHi are
	// the range of tokens whose kinds were read.
	attempts       int
	remaps         []remap
	readLo, readHi int

	// lazyKind selects the reparse entry point for lazily collapsed nodes.
	lazy bool

	// truncated and byClauses are the parsings over views of b, reused.
	truncated, byClauses subParsings

	// cps are the open checkpoints (see checkpoint), innermost last.
	cps []openCheckpoint
}

func newBuilder(src string, types []Kind, starts []int32, soft []Kind, lazy bool) *builder {
	b := &builder{}
	b.reset(src, types, starts, soft, lazy)
	return b
}

// reset makes b a new builder over the tokens types, starts and soft of
// src, keeping the storage of the slices it grows.
func (b *builder) reset(src string, types []Kind, starts []int32, soft []Kind, lazy bool) {
	markers, prods, msgs, remaps := b.markers[:0], b.prods[:0], b.msgs, b.remaps[:0]
	truncated, byClauses := subParsings{list: b.truncated.list}, subParsings{list: b.byClauses.list}
	cps := b.cps[:0]
	newlines, join := append(b.newlines[:0], true), append(b.join[:0], true)
	clear(msgs)
	// Up to about 1.5 markers and 2 productions per token.
	if n := len(types) + len(types)/2 + 16; cap(markers) < n {
		markers = make([]markerData, 0, n)
	}
	if n := 2*len(types) + 16; cap(prods) < n {
		prods = make([]prod, 0, n)
	}
	*b = builder{
		src: src, types: types, starts: starts, soft: soft, n: len(types),
		markers: markers, prods: prods, msgs: msgs, remaps: remaps,
		newlines: newlines, join: join, newlinesOn: true, joinOn: true, lazy: lazy, lastPrecede: -1,
		truncated: truncated, byClauses: byClauses, cps: cps,
	}
}

func isWhitespaceOrComment(k Kind) bool { return trivia[k] }

// trivia holds the whitespace and comment kinds, indexed by any Kind.
var trivia = func() (t [1 << 16]bool) {
	for _, k := range []Kind{KindWHITE_SPACE, KindEOL_COMMENT, KindBLOCK_COMMENT, kDocComment, KindSHEBANG_COMMENT} {
		t[k] = true
	}
	return t
}()

// ---- PsiBuilderImpl ----

func (b *builder) skipWhitespace() {
	for b.cur < b.n && isWhitespaceOrComment(b.types[b.cur]) {
		b.cur++
		b.forget()
	}
}

func (b *builder) rawEOF() bool {
	if b.st == stUnchecked {
		b.st = stChecked
		b.skipWhitespace()
	}
	return b.cur >= b.n
}

func (b *builder) rawTokenType() Kind {
	if b.rawEOF() {
		return kNone
	}
	return b.kind(b.cur)
}

// kind is the kind of token i. In a speculative parse it widens the
// range of tokens read, which only try reads.
func (b *builder) kind(i int) Kind {
	if b.attempts > 0 {
		b.readLo = min(b.readLo, i)
		b.readHi = max(b.readHi, i)
	}
	return b.types[i]
}

func (b *builder) rawTokenText() (string, bool) {
	if b.rawEOF() {
		return "", false
	}
	return b.src[b.starts[b.cur]:b.starts[b.cur+1]], true
}

// softKeyword returns the soft keyword the current token spells, which
// matters when it is an IDENTIFIER: its text is that keyword's. It is 0
// at the end of input and for any other text.
func (b *builder) softKeyword() Kind {
	if b.rawEOF() {
		return 0
	}
	return b.soft[b.cur]
}

func (b *builder) rawAdvance() {
	if b.rawEOF() {
		return
	}
	b.st = stUnchecked
	b.cur++
}

func (b *builder) rawLookAhead(steps int) Kind {
	if b.rawEOF() {
		return kNone
	}
	cur := b.cur
	for steps > 0 {
		cur++
		for cur < b.n && isWhitespaceOrComment(b.types[cur]) {
			cur++
		}
		steps--
	}
	if cur < b.n {
		return b.kind(cur)
	}
	return kNone
}

func (b *builder) rawLookup(steps int) Kind {
	cur := b.cur + steps
	if cur >= 0 && cur < b.n {
		return b.kind(cur)
	}
	return kNone
}

func (b *builder) rawTokenTypeStart(steps int) int {
	cur := b.cur + steps
	if cur < 0 {
		return -1
	}
	if cur >= b.n {
		return int(b.starts[b.n])
	}
	return int(b.starts[cur])
}

func (b *builder) rawTokenIndex() int { return b.cur }

func (b *builder) currentOffset() int {
	if b.rawEOF() {
		return int(b.starts[b.n])
	}
	return int(b.starts[b.cur])
}

func (b *builder) remapCurrentToken(k Kind) {
	if b.cur < b.n {
		if b.attempts > 0 {
			b.remaps = append(b.remaps, remap{b.cur, b.types[b.cur], k})
		}
		b.types[b.cur] = k
		b.forget()
	}
}

// remap is a token's kind that remapCurrentToken set.
type remap struct {
	tok       int
	old, kind Kind
}

func (b *builder) originalText() string { return b.src }

func (b *builder) mark() Marker {
	if statsOn {
		stats.marks++
	}
	if b.cur < b.n && isWhitespaceOrComment(b.types[b.cur]) && b.anyLive() {
		b.skipWhitespace()
	}
	i := int32(len(b.markers))
	b.markers = append(b.markers, markerData{bind: defaultBinders, prod: int32(len(b.prods))})
	b.prods = append(b.prods, prod{m: i, lex: int32(b.cur), kind: prodStart})
	return Marker{b, i}
}

// lastLive returns the index of the last production that isn't a
// dropped marker's, or -1.
func (b *builder) lastLive() int {
	i := len(b.prods) - 1
	for i >= 0 && b.prods[i].kind == prodDropped {
		i--
	}
	return i
}

// anyLive reports whether a production isn't a dropped marker's. The
// first is usually the file's.
func (b *builder) anyLive() bool {
	if len(b.prods) > 0 && b.prods[0].kind != prodDropped || len(b.cps) > 0 {
		return true
	}
	return b.lastLive() >= 0
}

// compact removes the dropped markers' productions.
func (b *builder) compact() {
	j := 0
	for _, p := range b.prods {
		if p.kind != prodDropped {
			b.prods[j] = p
			j++
		}
	}
	b.prods = b.prods[:j]
}

func (b *builder) error(msg string) {
	// An open checkpoint stands for its marker's start production, which
	// is live: it is the last one unless a production follows it.
	if l := b.lastLive(); l >= 0 && (len(b.cps) == 0 || l >= int(b.cps[len(b.cps)-1].prod)) {
		if last := b.prods[l]; last.kind == prodError && int(last.lex) == b.cur {
			return
		}
	}
	i := int32(len(b.markers))
	b.markers = append(b.markers, markerData{typ: KindERROR_ELEMENT, bind: uint8(defaultRightBinder) << 4})
	b.setMsg(i, msg)
	b.prods = append(b.prods, prod{m: i, lex: int32(b.cur), kind: prodError})
}

// isEmpty reports whether the tokens [from, to) are all trivia.
func (b *builder) isEmpty(from, to int) bool {
	for i := from; i < to; i++ {
		if !isWhitespaceOrComment(b.types[i]) {
			return false
		}
	}
	return true
}

func (b *builder) startIndex(m int32) int {
	if i := b.markers[m].prod; int(i) < len(b.prods) && b.prods[i].m == m && b.prods[i].kind == prodStart {
		return int(i)
	}
	return b.startIndexSlow(m)
}

func (b *builder) startIndexSlow(m int32) int {
	// The start production is where it was added, or later by as many
	// productions as Precede has since inserted before it: nothing else
	// moves a live marker's start (Drop leaves a tombstone, and RollbackTo
	// removes only later productions).
	for i := int(b.markers[m].prod); i < len(b.prods); i++ {
		if p := b.prods[i]; p.m == m && p.kind == prodStart {
			return i
		}
	}
	panic("psi: marker not in production")
}

// Done is Marker.done.
func (m Marker) Done(k Kind) {
	d := &m.b.markers[m.i]
	d.typ = k
	// PsiBuilderImpl.processDone: an empty left-bound element binds to the
	// previous token. The left-bound types are the two Kotlin
	// KtLeftBoundNodeTypes and, since the IntelliJ platform bundled with
	// Kotlin 2.4, TokenType.ERROR_ELEMENT.
	if (k == KindCONSTRUCTOR_DELEGATION_CALL || k == KindCONSTRUCTOR_DELEGATION_REFERENCE || k == KindERROR_ELEMENT) && m.b.isEmpty(int(m.b.prods[m.b.startIndex(m.i)].lex), m.b.cur) {
		d.bind = d.bind&^15 | uint8(defaultRightBinder)
	}
	m.b.prods = append(m.b.prods, prod{m: m.i, lex: int32(m.b.cur), kind: prodDone})
}

// Collapse is Marker.collapse: the marker becomes a leaf.
func (m Marker) Collapse(k Kind) {
	m.Done(k)
	if statsOn {
		stats.collapses++
	}
	m.b.markers[m.i].flags |= mCollapsed
	if m.b.lazy && (k == KindBLOCK || k == KindLAMBDA_EXPRESSION) {
		m.b.markers[m.i].flags |= mLazy
	}
}

// Error is Marker.error: done as an ERROR_ELEMENT with a message.
func (m Marker) Error(msg string) {
	m.Done(KindERROR_ELEMENT)
	m.b.setMsg(m.i, msg)
}

// setMsg gives marker m an error message.
func (b *builder) setMsg(m int32, msg string) {
	if b.msgs == nil {
		b.msgs = map[int32]string{}
	}
	b.msgs[m] = msg
	b.markers[m].flags |= mHasMsg
}

// msgOf returns the error message of marker m.
func (b *builder) msgOf(m int32) string {
	if b.markers[m].flags&mHasMsg == 0 {
		return ""
	}
	return b.msgs[m]
}

// Drop is Marker.drop.
func (m Marker) Drop() {
	if statsOn {
		statDrop()
	}
	i := m.b.startIndex(m.i)
	m.b.prods[i].kind = prodDropped
}

// RollbackTo is Marker.rollbackTo.
func (m Marker) RollbackTo() {
	i := m.b.startIndex(m.i)
	if statsOn {
		statRollback(m.b.cur - int(m.b.prods[i].lex))
	}
	if cps := m.b.cps; len(cps) > 0 && int(cps[len(cps)-1].prod) > i {
		panic("psi: rollback past an open checkpoint")
	}
	m.b.cur = int(m.b.prods[i].lex)
	m.b.st = stChecked
	m.b.prods = m.b.prods[:i]
	// The productions left reference only older markers, unless Precede
	// placed a newer marker before m.
	if m.b.lastPrecede < m.i {
		m.b.markers = m.b.markers[:m.i]
	}
}

// Precede is Marker.precede.
func (m Marker) Precede() Marker {
	b := m.b
	if statsOn {
		stats.precedes++
	}
	i := b.startIndex(m.i)
	n := int32(len(b.markers))
	b.lastPrecede = n
	b.markers = append(b.markers, markerData{bind: defaultBinders, prod: int32(i)})
	b.prods = append(b.prods, prod{})
	copy(b.prods[i+1:], b.prods[i:])
	b.prods[i] = prod{m: n, lex: b.prods[i+1].lex, kind: prodStart}
	b.shiftCheckpoints(i)
	return Marker{b, n}
}

// ---- checkpoints ----

// A checkpoint stands for a marker that would be made where it is made
// and usually dropped: mark, then Drop or Precede. Only if markAt makes
// the marker is a start production added, where mark would have added
// it, as Precede adds one; until then nothing is added, and Drop is
// release. While it is open, a checkpoint counts as that marker's live
// start production (anyLive, error), so the parse, and the tree, are the
// same as with the marker.
//
// Checkpoints nest: release closes the innermost. No production before
// an open checkpoint may be removed (RollbackTo of an older marker).
type checkpoint int32

// openCheckpoint is where a checkpoint's start production would be:
// before the production at index prod, at token lex.
// markers is the number of markers there were.
type openCheckpoint struct{ prod, lex, markers int32 }

// checkpoint is mark without the marker.
func (b *builder) checkpoint() checkpoint {
	if statsOn {
		stats.checkpoints++
	}
	if b.cur < b.n && isWhitespaceOrComment(b.types[b.cur]) && b.anyLive() {
		b.skipWhitespace()
	}
	b.cps = append(b.cps, openCheckpoint{int32(len(b.prods)), int32(b.cur), int32(len(b.markers))})
	return checkpoint(len(b.cps) - 1)
}

// markAt makes a marker that starts at checkpoint c, which stays open:
// it is the marker mark would have made there, or Precede since made
// before it, so a marker made at c later encloses it.
func (b *builder) markAt(c checkpoint) Marker {
	if statsOn {
		stats.marks++
		stats.precedes++
	}
	cp := b.cps[c]
	i := int(cp.prod)
	n := int32(len(b.markers))
	b.lastPrecede = n
	b.markers = append(b.markers, markerData{bind: defaultBinders, prod: cp.prod})
	b.prods = append(b.prods, prod{})
	copy(b.prods[i+1:], b.prods[i:])
	b.prods[i] = prod{m: n, lex: cp.lex, kind: prodStart}
	// The checkpoints opened since are after the new production.
	for j := int(c) + 1; j < len(b.cps); j++ {
		b.cps[j].prod++
	}
	return Marker{b, n}
}

// release closes checkpoint c, the innermost open one.
func (b *builder) release(c checkpoint) {
	if int(c) != len(b.cps)-1 {
		panic("psi: checkpoint released out of order")
	}
	b.cps = b.cps[:c]
}

// rollbackTo is RollbackTo of the marker checkpoint c stands for, which
// it releases.
func (b *builder) rollbackTo(c checkpoint) {
	cp := b.cps[c]
	if statsOn {
		statRollback(b.cur - int(cp.lex))
	}
	b.release(c)
	b.cur = int(cp.lex)
	b.st = stChecked
	b.prods = b.prods[:cp.prod]
	if b.lastPrecede < cp.markers {
		b.markers = b.markers[:cp.markers]
	}
}

// shiftCheckpoints moves the open checkpoints after production index i,
// where a production was inserted, past it. One at i is before it: the
// production was added there after the checkpoint was opened.
func (b *builder) shiftCheckpoints(i int) {
	for j := len(b.cps) - 1; j >= 0 && int(b.cps[j].prod) > i; j-- {
		b.cps[j].prod++
	}
}

// SetCustomEdgeTokenBinders is Marker.setCustomEdgeTokenBinders.
func (m Marker) SetCustomEdgeTokenBinders(left, right binderID) {
	m.b.markers[m.i].bind = uint8(left) | uint8(right)<<4
}

// ---- SemanticWhitespaceAwarePsiBuilderImpl ----

func (b *builder) newlineBeforeCurrentToken() bool {
	if !b.newlinesOn {
		return false
	}
	if b.rawEOF() {
		return true
	}
	for i := 1; b.cur-i >= 0; i++ {
		t := b.types[b.cur-i]
		if t == KindBLOCK_COMMENT || t == kDocComment || t == KindEOL_COMMENT || t == KindSHEBANG_COMMENT {
			continue
		}
		if t != KindWHITE_SPACE {
			break
		}
		for j := b.starts[b.cur-i]; j < b.starts[b.cur-i+1]; j++ {
			if b.src[j] == '\n' {
				return true
			}
		}
	}
	return false
}

func (b *builder) disableNewlines() { b.newlines = append(b.newlines, false); b.newlinesOn = false }
func (b *builder) enableNewlines()  { b.newlines = append(b.newlines, true); b.newlinesOn = true }
func (b *builder) restoreNewlinesState() {
	b.newlines = b.newlines[:len(b.newlines)-1]
	b.newlinesOn = b.newlines[len(b.newlines)-1]
}

func (b *builder) disableJoiningComplexTokens() {
	b.join = append(b.join, false)
	b.joinOn = false
	b.forgetJoin()
}

func (b *builder) enableJoiningComplexTokens() {
	b.join = append(b.join, true)
	b.joinOn = true
	b.forgetJoin()
}

func (b *builder) restoreJoiningComplexTokensState() {
	b.join = b.join[:len(b.join)-1]
	b.joinOn = b.join[len(b.join)-1]
	b.forgetJoin()
}

// forgetJoin forgets the current token's type when the joining mode has
// changed and the type can depend on it: when the token starts a joined
// one. The lexer makes no joined kind and remapCurrentToken sets only
// keywords and IDENTIFIER, so any other token reads the same, and is as
// simple, in both modes.
func (b *builder) forgetJoin() {
	if b.cur < b.n && joinStarts[b.types[b.cur]] {
		b.forget()
	}
}

func (b *builder) joining() bool { return b.joinOn }

func isComplexToken(k Kind) bool { return complexTokens[k] }

// complexTokens holds the kinds joined from two tokens, indexed by any
// Kind.
var complexTokens = func() (t [1 << 16]bool) {
	for _, k := range []Kind{KindSAFE_ACCESS, KindERROR_SAFE_ACCESS, KindELVIS, KindEXCLEXCL} {
		t[k] = true
	}
	return t
}()

// joinStarts holds the kinds that start a complex token, indexed by any
// Kind: joinedTokenType returns any other as it is.
var joinStarts = func() (t [1 << 16]bool) {
	t[KindQUEST], t[KindOR], t[KindEXCL] = true, true, true
	return t
}()

func (b *builder) joinedTokenType(raw Kind, steps int) Kind {
	switch raw {
	case KindQUEST:
		switch b.rawLookup(steps) {
		case KindDOT:
			return KindSAFE_ACCESS
		case KindCOLON:
			return KindELVIS
		}
	case KindOR:
		if b.rawLookup(steps) == KindDOT {
			return KindERROR_SAFE_ACCESS
		}
	case KindEXCL:
		if b.rawLookup(steps) == KindEXCL {
			return KindEXCLEXCL
		}
	}
	return raw
}

func (b *builder) tokenType() Kind {
	if statsOn {
		stats.tokenTypes++
	}
	if b.st >= stKnown {
		return b.curTT
	}
	return b.tokenTypeSlow()
}

func (b *builder) tokenTypeSlow() Kind {
	if b.st == stUnchecked {
		b.st = stChecked
		b.skipWhitespace()
	}
	t := kNone
	if b.cur < b.n {
		t = b.kind(b.cur)
		if b.joinOn && joinStarts[t] {
			t = b.joinedTokenType(t, 1)
		}
	}
	b.curTT, b.st = t, stKnown
	if b.cur < b.n && !isComplexToken(t) {
		b.st = stSimple
	}
	return t
}

// curState says what the builder knows of the current token.
type curState uint8

const (
	stUnchecked curState = iota // cur may be whitespace to skip
	stChecked                   // cur is past the whitespace (or at whitespace a rollback returned to)
	stKnown                     // and curTT is its type
	// stSimple: and advancing moves to the next token, as the current
	// one isn't joined and isn't the end of input.
	stSimple
)

// forget forgets the current token's type.
func (b *builder) forget() {
	if b.st > stChecked {
		b.st = stChecked
	}
}

func (b *builder) advanceLexer() {
	if !b.joining() {
		b.rawAdvance()
		return
	}
	if t := b.tokenType(); isComplexToken(t) {
		m := b.mark()
		b.rawAdvance()
		b.rawAdvance()
		m.Collapse(t)
	} else {
		b.rawAdvance()
	}
}

func (b *builder) tokenText() (string, bool) {
	if !b.joining() {
		return b.rawTokenText()
	}
	switch b.tokenType() {
	case KindELVIS:
		return "?:", true
	case KindSAFE_ACCESS:
		return "?.", true
	case KindERROR_SAFE_ACCESS:
		return "|.", true
	}
	return b.rawTokenText()
}

func (b *builder) lookAhead(steps int) Kind {
	if !b.joining() {
		return b.rawLookAhead(steps)
	}
	if isComplexToken(b.tokenType()) {
		return b.rawLookAhead(steps + 1)
	}
	return b.joinedTokenType(b.rawLookAhead(steps), 2)
}

func (b *builder) eof() bool { return b.rawEOF() }

// ---- builder views ----

// psiBuilder is SemanticWhitespaceAwarePsiBuilder. The truncated and
// by-clause adapters override parts of it.
type psiBuilder interface {
	base() *builder
	mark() Marker
	error(msg string)
	tokenType() Kind
	tokenText() (string, bool)
	softKeyword() Kind
	advanceLexer()
	eof() bool
	lookAhead(steps int) Kind
	rawLookup(steps int) Kind
	rawTokenTypeStart(steps int) int
	rawTokenIndex() int
	currentOffset() int
	remapCurrentToken(k Kind)
	originalText() string
	newlineBeforeCurrentToken() bool
	disableNewlines()
	enableNewlines()
	restoreNewlinesState()
	disableJoiningComplexTokens()
	enableJoiningComplexTokens()
	restoreJoiningComplexTokensState()
}

func (b *builder) base() *builder { return b }

// truncatedBuilder is TruncatedSemanticWhitespaceAwarePsiBuilder: input
// ends at eofPos.
type truncatedBuilder struct {
	psiBuilder
	eofPos int
}

func (t *truncatedBuilder) beyond(off int) bool { return t.eofPos >= 0 && off >= t.eofPos }

func (t *truncatedBuilder) eof() bool {
	return t.psiBuilder.eof() || t.beyond(t.currentOffset())
}

func (t *truncatedBuilder) tokenText() (string, bool) {
	if t.eof() {
		return "", false
	}
	return t.psiBuilder.tokenText()
}

func (t *truncatedBuilder) softKeyword() Kind {
	if t.eof() {
		return 0
	}
	return t.psiBuilder.softKeyword()
}

func (t *truncatedBuilder) tokenType() Kind {
	if t.eof() {
		return kNone
	}
	return t.psiBuilder.tokenType()
}

func (t *truncatedBuilder) lookAhead(steps int) Kind {
	if t.eof() {
		return kNone
	}
	cur := 0
	for steps > 0 {
		cur++
		r := t.rawLookup(cur)
		for r != kNone && isWhitespaceOrComment(r) {
			cur++
			r = t.rawLookup(cur)
		}
		steps--
	}
	if t.beyond(t.rawTokenTypeStart(cur)) {
		return kNone
	}
	return t.rawLookup(cur)
}

// byClauseBuilder is SemanticWhitespaceAwarePsiBuilderForByClause.
type byClauseBuilder struct {
	psiBuilder
	stackSize int
}

func (c *byClauseBuilder) disableNewlines()      { c.psiBuilder.disableNewlines(); c.stackSize++ }
func (c *byClauseBuilder) enableNewlines()       { c.psiBuilder.enableNewlines(); c.stackSize++ }
func (c *byClauseBuilder) restoreNewlinesState() { c.psiBuilder.restoreNewlinesState(); c.stackSize-- }

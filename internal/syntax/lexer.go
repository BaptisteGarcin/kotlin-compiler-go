package syntax

import (
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// lexer turns source into tokens. Newlines are significant in Kotlin, so
// it emits NL tokens, except inside (...) and [...] where the grammar lets
// newlines appear almost anywhere.
type lexer struct {
	src    string
	off    int
	line   int
	col    int
	file   string
	stack  []byte // open brackets: '(', '[', '{'
	errs   []*Error
	toks   []Token
	inExpr bool // lexing a ${...} template expression: newlines never matter
	// glued are the errors for literals written against an identifier, a
	// number or a keyword, which kotlinc reports after parsing.
	glued []*Error
}

// Tokenize lexes a whole file.
func Tokenize(file, src string) ([]Token, []*Error) {
	toks, errs, _ := tokenize(file, src, nil)
	return toks, errs
}

// tokenize lexes a whole file into buf, and also returns the errors of
// literals glued to their neighbors (see lexer.glued).
func tokenize(file, src string, buf []Token) ([]Token, []*Error, []*Error) {
	lx := &lexer{src: src, line: 1, col: 1, file: file, toks: buf[:0]}
	lx.run()
	return lx.toks, lx.errs, lx.glued
}

// tokenBufs are token slices to lex into, which Parse returns when it is
// done with them: growing a file's slice from nothing is a fifth of
// lexing's time.
var tokenBufs struct {
	sync.Mutex
	free [][]Token
}

func getTokenBuf() []Token {
	tokenBufs.Lock()
	defer tokenBufs.Unlock()
	n := len(tokenBufs.free)
	if n == 0 {
		return nil
	}
	b := tokenBufs.free[n-1]
	tokenBufs.free = tokenBufs.free[:n-1]
	return b
}

// putTokenBuf keeps b for another file. Nothing may refer to its tokens.
func putTokenBuf(b []Token) {
	tokenBufs.Lock()
	defer tokenBufs.Unlock()
	if len(tokenBufs.free) < 16 {
		tokenBufs.free = append(tokenBufs.free, b)
	}
}

func tokenizeAt(file, src string, pos Pos) ([]Token, []*Error) {
	lx := &lexer{src: src, line: pos.Line, col: pos.Col, file: file, inExpr: true}
	lx.run()
	return lx.toks, lx.errs
}

// tokenizeArgAt lexes src, a call's argument starting at pos, as inside
// its parentheses: newlines count only in the braces of a lambda.
func tokenizeArgAt(file, src string, pos Pos) ([]Token, []*Error) {
	lx := &lexer{src: src, line: pos.Line, col: pos.Col, file: file, stack: []byte{'('}}
	lx.run()
	return lx.toks, lx.errs
}

func (lx *lexer) errorf(p Pos, msg string) {
	lx.errs = append(lx.errs, &Error{File: lx.file, Pos: p, Msg: msg, Name: ErrorName(msg)})
}

func (lx *lexer) pos() Pos { return Pos{lx.line, lx.col} }

func (lx *lexer) peekByte(n int) byte {
	if lx.off+n < len(lx.src) {
		return lx.src[lx.off+n]
	}
	return 0
}

func (lx *lexer) advance(n int) {
	for i := 0; i < n && lx.off < len(lx.src); i++ {
		if lx.src[lx.off] == '\n' {
			lx.line++
			lx.col = 1
		} else {
			lx.col++
		}
		lx.off++
	}
}

// afterAt reports whether the last token is an @ right before p.
func (lx *lexer) afterAt(p Pos) bool {
	n := len(lx.toks)
	return n > 0 && lx.toks[n-1].Kind == AT && lx.toks[n-1].Pos == Pos{p.Line, p.Col - 1}
}

func (lx *lexer) emit(k Kind, p Pos, text string) {
	lx.toks = append(lx.toks, Token{Kind: k, Pos: p, Text: text})
}

func (lx *lexer) newlinesSignificant() bool {
	if lx.inExpr {
		return false
	}
	if n := len(lx.stack); n > 0 && lx.stack[n-1] != '{' {
		return false
	}
	return true
}

// skipSpace skips blanks and comments and reports whether a newline was seen.
func (lx *lexer) skipSpace() bool {
	sawNL := false
	for lx.off < len(lx.src) {
		c := lx.src[lx.off]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\f':
			lx.advance(1)
		case c == '\n':
			sawNL = true
			lx.advance(1)
		case c == '/' && lx.peekByte(1) == '/':
			n := strings.IndexByte(lx.src[lx.off:], '\n')
			if n < 0 {
				n = len(lx.src) - lx.off
			}
			lx.off += n
			lx.col += n
		case c == '/' && lx.peekByte(1) == '*':
			if !lx.blockComment() {
				return sawNL
			}
		default:
			return sawNL
		}
	}
	return sawNL
}

// blockComment skips a block comment, which Kotlin lets nest, and
// reports whether it ends. It counts lines and columns as advance does.
func (lx *lexer) blockComment() bool {
	start := lx.pos()
	src, i, line, col := lx.src, lx.off+2, lx.line, lx.col+2
	for depth := 1; depth > 0; {
		if i >= len(src) {
			lx.off, lx.line, lx.col = i, line, col
			lx.errorf(start, "unterminated comment")
			return false
		}
		switch c := src[i]; {
		case c == '\n':
			line, col = line+1, 1
			i++
			continue
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			depth++
		case c == '*' && i+1 < len(src) && src[i+1] == '/':
			depth--
		default:
			i, col = i+1, col+1
			continue
		}
		i, col = i+2, col+2
	}
	lx.off, lx.line, lx.col = i, line, col
	return true
}

func isLetter(c byte) bool { return c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }
func isDigit(c byte) bool  { return '0' <= c && c <= '9' }
func isHex(c byte) bool    { return isDigit(c) || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F' }

// identChar returns the length in bytes of the identifier character at
// off, or 0 if there is none. Identifiers can contain non-ASCII letters
// and digits; first excludes digits.
func (lx *lexer) identChar(off int, first bool) int {
	if off >= len(lx.src) {
		return 0
	}
	if c := lx.src[off]; c < utf8.RuneSelf {
		if isLetter(c) || !first && isDigit(c) {
			return 1
		}
		return 0
	}
	r, size := utf8.DecodeRuneInString(lx.src[off:])
	if unicode.IsLetter(r) || !first && unicode.IsDigit(r) {
		return size
	}
	return 0
}

// scanIdent advances past the rest of an identifier.
func (lx *lexer) scanIdent() {
	for n := lx.identChar(lx.off, false); n > 0; n = lx.identChar(lx.off, false) {
		lx.off += n
		lx.col++
	}
}

func (lx *lexer) run() {
	lastEnd := -1 // where the last token ended
	for {
		p := lx.pos()
		if lx.skipSpace() && lx.newlinesSignificant() {
			if n := len(lx.toks); n > 0 && lx.toks[n-1].Kind != NL {
				lx.emit(NL, p, "")
			}
		}
		if lx.off >= len(lx.src) {
			lx.emit(EOF, lx.pos(), "")
			lx.toks = expandAnnotationLists(lx.toks)
			return
		}
		n, start := len(lx.toks), lx.off
		lx.next()
		if len(lx.toks) > n {
			if n > 0 && start == lastEnd {
				lx.checkGlued(n)
			}
			lastEnd = lx.off
		}
	}
}

// checkGlued checks the token at i, which its previous token ends right
// before: a literal may not touch an identifier, a number or a keyword,
// as in a foo"bar" or 1in a.
func (lx *lexer) checkGlued(i int) {
	prev, t := &lx.toks[i-1], &lx.toks[i]
	switch {
	case literalToken(prev.Kind) && gluedToken(t.Kind):
		lx.glued = append(lx.glued, &Error{File: lx.file, Pos: t.Pos, Msg: LeadingWhitespaceMsg, Name: "LEADING_WHITESPACE_REQUIRED"})
	case gluedToken(prev.Kind) && literalToken(t.Kind):
		lx.glued = append(lx.glued, &Error{File: lx.file, Pos: prev.Pos, Msg: TrailingWhitespaceMsg, Name: "TRAILING_WHITESPACE_REQUIRED"})
	}
}

// LeadingWhitespaceMsg and TrailingWhitespaceMsg are kotlinc's errors
// (LEADING_WHITESPACE_REQUIRED, TRAILING_WHITESPACE_REQUIRED) for a token
// glued to the end of a literal, as the in of 1in a, and for one glued to
// its start, as the foo of a foo"bar". kotlinc reports both on that token.
const (
	LeadingWhitespaceMsg  = "at least one leading whitespace is required"
	TrailingWhitespaceMsg = "at least one trailing whitespace is required"
)

func literalToken(k Kind) bool {
	switch k {
	case INT, DOUBLE, FLOAT, UNSIGNED, CHAR, STRING:
		return true
	}
	return false
}

// gluedToken reports whether a token of kind k may not touch a literal:
// an identifier, a number or a keyword.
func gluedToken(k Kind) bool {
	switch k {
	case IDENT, INT, DOUBLE, FLOAT, UNSIGNED, NOT_IN, NOT_IS, AS_SAFE:
		return true
	}
	return FUN <= k && k <= TYPEOF
}

func (lx *lexer) next() {
	p := lx.pos()
	c := lx.src[lx.off]
	switch {
	case lx.identChar(lx.off, true) > 0:
		start := lx.off
		lx.scanIdent()
		word := lx.src[start:lx.off]
		k, ok := keywords[word]
		switch {
		case !ok && lx.peekByte(0) == '@' && !lx.afterAt(p):
			// A label: loop@ for (...), lit@{ ... }, but not the name of
			// an annotation followed by another: @A@B.
			lx.advance(1)
			if strings.Trim(word, "_") == "" {
				lx.errorf(p, "names _, __, ___, ... are reserved in Kotlin")
			}
			lx.emit(LABEL, p, word)
		case !ok:
			lx.emit(IDENT, p, word)
		case k == AS && lx.peekByte(0) == '?':
			lx.advance(1)
			lx.emit(AS_SAFE, p, "as?")
		default:
			// A label after a keyword: return@forEach, this@Outer. The
			// token's text includes it.
			switch k {
			case RETURN, BREAK, CONTINUE, THIS, SUPER:
				if lx.peekByte(0) == '@' && lx.identChar(lx.off+1, true) > 0 {
					lx.advance(1)
					lx.scanIdent()
					word = lx.src[start:lx.off]
				} else if lx.peekByte(0) == '@' && lx.peekByte(1) == '`' {
					// return@`yield`
					end := strings.IndexAny(lx.src[lx.off+2:], "`\n")
					if end > 0 && lx.src[lx.off+2+end] == '`' {
						name := lx.src[lx.off+2 : lx.off+2+end]
						lx.advance(end + 3)
						word += "@" + name
					}
				}
			}
			lx.emit(k, p, word)
		}
		return
	case c == '`':
		lx.advance(1)
		start := lx.off
		for lx.off < len(lx.src) && lx.src[lx.off] != '`' && lx.src[lx.off] != '\n' {
			lx.advance(1)
		}
		name := lx.src[start:lx.off]
		if lx.peekByte(0) != '`' || name == "" {
			lx.errorf(p, "unterminated backtick identifier")
		}
		lx.advance(1)
		if lx.peekByte(0) == '@' && name != "" && !lx.afterAt(p) {
			// A label in backticks: `yield`@ p, `a b`@ for (...).
			lx.advance(1)
			lx.toks = append(lx.toks, Token{Kind: LABEL, Pos: p, Text: name, Quoted: true})
			return
		}
		lx.toks = append(lx.toks, Token{Kind: IDENT, Pos: p, Text: name, Quoted: true})
		return
	case isDigit(c) || c == '.' && isDigit(lx.peekByte(1)):
		lx.number(p) // .5 is a Double
		return
	case c == '"':
		lx.str(p)
		return
	case c == '$' && lx.dollarPrefix() > 0:
		lx.str(p)
		return
	case c == '\'':
		lx.char(p)
		return
	case c >= utf8.RuneSelf:
		r, size := utf8.DecodeRuneInString(lx.src[lx.off:])
		lx.errorf(p, "unexpected character "+string(r))
		lx.off += size
		lx.col++
		return
	}

	// !in and !is are single tokens when not followed by an identifier
	// character, so !isEmpty() is a negation.
	for _, o := range [...]op{{"!in", NOT_IN}, {"!is", NOT_IS}} {
		if strings.HasPrefix(lx.src[lx.off:], o.s) && lx.identChar(lx.off+3, false) == 0 {
			lx.advance(3)
			lx.emit(o.k, p, o.s)
			return
		}
	}
	// Kotlin's lexer reads ;; as one token, DOUBLE_SEMICOLON, which
	// separates nothing: println(1);; is an error wherever it is.
	if strings.HasPrefix(lx.src[lx.off:], ";;") {
		lx.errorf(p, "expected newline or ';', found ';;'")
	}
	// A callable reference on a nullable type, String?::plus, is ? and ::,
	// not ?: and :.
	if strings.HasPrefix(lx.src[lx.off:], "?::") {
		lx.advance(1)
		lx.emit(QUEST, p, "?")
		return
	}
	for _, o := range opsByByte[c] {
		if strings.HasPrefix(lx.src[lx.off:], o.s) {
			lx.advance(len(o.s))
			lx.emit(o.k, p, o.s)
			switch o.k {
			case LPAREN, LBRACK, LBRACE:
				lx.stack = append(lx.stack, o.s[0])
			case RPAREN, RBRACK, RBRACE:
				if n := len(lx.stack); n > 0 {
					lx.stack = lx.stack[:n-1]
				}
			}
			return
		}
	}
	lx.errorf(p, "unexpected character "+string(c))
	lx.advance(1)
}

type op struct {
	s string
	k Kind
}

// ops are the operators and punctuation, longest match first.
var ops = [...]op{
	{"===", EQ_EQ_EQ}, {"!==", NOT_EQ_EQ}, {"..<", RANGE_LT}, {"::", COLON_COLON}, {"?.", SAFE_DOT}, {"?:", ELVIS}, {"!!", NOT_NULL}, {"->", ARROW},
	{"..", RANGE}, {"++", INC}, {"--", DEC}, {"+=", PLUS_EQ}, {"-=", MINUS_EQ}, {"*=", STAR_EQ},
	{"/=", SLASH_EQ}, {"%=", PERCENT_EQ}, {"==", EQ}, {"!=", NE}, {"<=", LE}, {">=", GE},
	{"&&", AND}, {"||", OR}, {"|.", ERROR_DOT}, {"|", BAR}, {"&", AMP},
	{"(", LPAREN}, {")", RPAREN}, {"{", LBRACE}, {"}", RBRACE}, {"[", LBRACK}, {"]", RBRACK},
	{",", COMMA}, {":", COLON}, {";", SEMI}, {".", DOT}, {"?", QUEST}, {"+", PLUS}, {"-", MINUS},
	{"*", STAR}, {"/", SLASH}, {"%", PERCENT}, {"=", ASSIGN}, {"<", LT}, {">", GT}, {"!", NOT},
	{"@", AT},
}

// opsByByte are ops by their first byte, in the same order, so the
// first that matches is ops' first.
var opsByByte = func() (t [256][]op) {
	for _, o := range ops {
		t[o.s[0]] = append(t[o.s[0]], o)
	}
	return t
}()

func (lx *lexer) number(p Pos) {
	start := lx.off
	isDouble := false
	if lx.src[lx.off] == '0' && (lx.peekByte(1) == 'x' || lx.peekByte(1) == 'X' || lx.peekByte(1) == 'b' || lx.peekByte(1) == 'B') {
		lx.advance(2)
		for lx.off < len(lx.src) && (isHex(lx.src[lx.off]) || lx.src[lx.off] == '_') {
			lx.advance(1)
		}
	} else {
		lx.digits()
		// A '.' starts a fraction only if a digit follows; "1..2" is a range.
		if lx.peekByte(0) == '.' && isDigit(lx.peekByte(1)) {
			isDouble = true
			lx.advance(1)
			lx.digits()
		}
		if c := lx.peekByte(0); c == 'e' || c == 'E' {
			isDouble = true
			lx.advance(1)
			if c := lx.peekByte(0); c == '+' || c == '-' {
				lx.advance(1)
			}
			lx.digits()
		}
	}
	k := INT
	if isDouble {
		k = DOUBLE
	}
	switch lx.peekByte(0) {
	case 'L', 'l':
		// 1l is a Long, with an error IntLiteralErrors reports.
		if isDouble {
			lx.errorf(p, "invalid Long literal")
		}
		lx.advance(1)
	case 'f', 'F':
		lx.advance(1)
		k = FLOAT
	case 'u', 'U':
		lx.advance(1)
		if c := lx.peekByte(0); c == 'L' || c == 'l' {
			lx.advance(1)
		}
		k = UNSIGNED
	}
	if illegalUnderscore(lx.src[start:lx.off]) {
		lx.errorf(p, "illegal underscore")
	}
	lx.emit(k, p, lx.src[start:lx.off])
}

// illegalUnderscore reports whether a numeric literal has an underscore
// that doesn't separate digits: one that starts or ends a group of
// digits, as in 1_, 0x_f, 1_.1 and 1.0e_1.
// IllegalUnderscore is illegalUnderscore, for the psi frontend.
func IllegalUnderscore(text string) bool { return illegalUnderscore(text) }

func illegalUnderscore(text string) bool {
	if !strings.Contains(text, "_") {
		return false
	}
	text = strings.TrimRight(text, "LluU")
	if len(text) > 2 && text[0] == '0' && strings.ContainsRune("xXbB", rune(text[1])) {
		body := text[2:]
		return body == "" || body[0] == '_' || body[len(body)-1] == '_'
	}
	text = strings.TrimRight(text, "fF")
	groups := strings.FieldsFunc(text, func(r rune) bool { return r == '.' || r == 'e' || r == 'E' || r == '+' || r == '-' })
	for _, g := range groups {
		if g[0] == '_' || g[len(g)-1] == '_' {
			return true
		}
	}
	return false
}

// char lexes a character literal: 'a', '\n', '\u0041'.
func (lx *lexer) char(p Pos) {
	start := lx.off
	lx.advance(1)
	switch c := lx.peekByte(0); {
	case c == '\\' && lx.peekByte(1) == 'u':
		lx.advance(6)
	case c == '\\':
		lx.advance(2)
	case c >= utf8.RuneSelf:
		_, size := utf8.DecodeRuneInString(lx.src[lx.off:])
		lx.off += size
		lx.col++
	case c != '\n' && c != '\'' && c != 0:
		lx.advance(1)
	}
	if lx.peekByte(0) != '\'' {
		lx.errorf(p, "unterminated character literal")
	} else {
		lx.advance(1)
	}
	lx.emit(CHAR, p, lx.src[start:lx.off])
}

// escape returns the character an escape sequence \e stands for, other
// than a unicode escape.
func escape(e byte) (rune, bool) {
	switch e {
	case 't':
		return '\t', true
	case 'b':
		return '\b', true
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case '\'', '"', '\\', '$':
		return rune(e), true
	}
	return 0, false
}

// hexRune decodes the four hex digits of a unicode escape, \uXXXX.
func hexRune(h string) (rune, bool) {
	var r rune
	for _, d := range h {
		r <<= 4
		switch {
		case '0' <= d && d <= '9':
			r |= d - '0'
		case 'a' <= d && d <= 'f':
			r |= d - 'a' + 10
		case 'A' <= d && d <= 'F':
			r |= d - 'A' + 10
		default:
			return 0, false
		}
	}
	return r, len(h) == 4
}

// charValue decodes a character literal's text, quotes included, to the
// UTF-16 code unit it stands for.
func charValue(text string) (rune, string) {
	s := strings.TrimSuffix(strings.TrimPrefix(text, "'"), "'")
	switch {
	case s == "":
		return 0, "empty character literal"
	case s[0] == '\\' && len(s) == 6 && s[1] == 'u':
		if r, ok := hexRune(s[2:]); ok {
			return r, ""
		}
		return 0, "invalid unicode escape"
	case s == "\\":
		return 0, "illegal escape: \\" // '\', unterminated
	case s[0] == '\\':
		if r, ok := escape(s[1]); ok && len(s) == 2 {
			return r, ""
		}
		return 0, "illegal escape: " + s
	}
	r, size := utf8.DecodeRuneInString(s)
	if size != len(s) || r > 0xffff {
		return 0, "too many characters in a character literal"
	}
	return r, ""
}

func (lx *lexer) digits() {
	for lx.off < len(lx.src) && (isDigit(lx.src[lx.off]) || lx.src[lx.off] == '_') {
		lx.advance(1)
	}
}

// dollarPrefix returns the length of the interpolation prefix of the
// multi-dollar string literal at the lexer's position ($$"...", $$"""..."""),
// or 0 if there is none.
func (lx *lexer) dollarPrefix() int {
	n := lx.dollars(lx.off)
	if n == 0 || lx.peekByte(n) != '"' {
		return 0
	}
	return n
}

// dollars returns the length of the run of '$' at off.
func (lx *lexer) dollars(off int) int {
	n := 0
	for off+n < len(lx.src) && lx.src[off+n] == '$' {
		n++
	}
	return n
}

// templateName returns the length in bytes of the identifier that a short
// template entry, $name or $`name`, has at off, or 0 if there is none.
func (lx *lexer) templateName(off int) int {
	if lx.identChar(off, true) > 0 {
		n := 0
		for k := lx.identChar(off, true); k > 0; k = lx.identChar(off+n, false) {
			n += k
		}
		return n
	}
	if off < len(lx.src) && lx.src[off] == '`' {
		end := strings.IndexAny(lx.src[off+1:], "`\n")
		if end > 0 && lx.src[off+1+end] == '`' {
			return end + 2
		}
	}
	return 0
}

// str lexes a string literal, or a raw string literal ("""..."""), which
// has no escapes and can span lines. Either can have an interpolation
// prefix of n dollars ($$"..."; none is n = 1): a template entry is then n
// dollars followed by a name or {, and dollars before those are text.
func (lx *lexer) str(p Pos) {
	written := lx.dollars(lx.off)
	prefix := max(1, written)
	lx.advance(written)
	start := lx.off
	raw := strings.HasPrefix(lx.src[lx.off:], `"""`)
	if raw {
		lx.advance(3)
	} else {
		lx.advance(1)
	}
	var parts []StrPart
	var sb strings.Builder
	flush := func() {
		if sb.Len() > 0 {
			parts = append(parts, StrPart{Lit: classfile.JoinSurrogates(sb.String())})
			sb.Reset()
		}
	}
	for {
		if lx.off >= len(lx.src) || !raw && lx.src[lx.off] == '\n' {
			lx.errorf(p, "unterminated string literal")
			break
		}
		c := lx.src[lx.off]
		if raw && strings.HasPrefix(lx.src[lx.off:], `"""`) {
			// A raw string ends at the last """ of a run of quotes.
			for strings.HasPrefix(lx.src[lx.off+1:], `"""`) {
				sb.WriteByte('"')
				lx.advance(1)
			}
			lx.advance(3)
			break
		}
		if !raw && c == '"' {
			lx.advance(1)
			break
		}
		if !raw && c == '\\' {
			ep := lx.pos()
			lx.advance(1)
			e := lx.peekByte(0)
			lx.advance(1)
			switch r, ok := escape(e); {
			case ok:
				sb.WriteByte(byte(r))
			case e == 'u':
				if lx.off+4 > len(lx.src) {
					lx.errorf(ep, "invalid unicode escape")
					continue
				}
				r, ok := hexRune(lx.src[lx.off : lx.off+4])
				if !ok {
					lx.errorf(ep, "invalid unicode escape")
				}
				lx.advance(4)
				sb.Write(classfile.AppendChar(nil, r))
			default:
				lx.errorf(ep, "illegal escape: \\"+string(e))
			}
			continue
		}
		if c == '$' {
			n := lx.dollars(lx.off)
			after := lx.off + n
			name := lx.templateName(after)
			if n < prefix || name == 0 && (after >= len(lx.src) || lx.src[after] != '{') {
				sb.WriteString(lx.src[lx.off:after])
				lx.advance(n)
				continue
			}
			sb.WriteString(lx.src[lx.off : after-prefix])
			lx.advance(n - prefix)
			flush()
			lx.advance(prefix)
			if name > 0 {
				sp := lx.pos()
				start := lx.off
				// Columns count runes, as in scanIdent.
				for lx.off < start+name {
					_, size := utf8.DecodeRuneInString(lx.src[lx.off:])
					lx.off += size
					lx.col++
				}
				parts = append(parts, StrPart{IsExpr: true, Src: lx.src[start:lx.off], SrcPos: sp})
				continue
			}
			lx.advance(1)
			sp := lx.pos()
			start := lx.off
			if !lx.skipTemplate() {
				lx.errorf(sp, "unterminated template expression")
				break
			}
			parts = append(parts, StrPart{IsExpr: true, Src: lx.src[start:lx.off], SrcPos: sp})
			lx.advance(1)
			continue
		}
		if c == '\n' {
			sb.WriteByte(c)
			lx.advance(1)
			continue
		}
		_, size := utf8.DecodeRuneInString(lx.src[lx.off:])
		sb.WriteString(lx.src[lx.off : lx.off+size])
		lx.off += size
		lx.col++
	}
	flush()
	lx.toks = append(lx.toks, Token{Kind: STRING, Pos: p, Parts: parts, Prefix: written, Text: lx.src[start:lx.off]})
}

// skipTemplate advances to the '}' that ends a ${...} template expression
// and reports whether it found one. String and character literals inside
// it are skipped whole, so their braces and quotes don't count.
func (lx *lexer) skipTemplate() bool {
	depth := 1
	for lx.off < len(lx.src) {
		switch lx.src[lx.off] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return true
			}
		case '"', '\'', '$':
			if lx.src[lx.off] == '$' && lx.dollarPrefix() == 0 {
				break
			}
			// Lex the literal and drop its token; the template's source is
			// lexed again when it is parsed.
			n := len(lx.toks)
			if lx.src[lx.off] != '\'' {
				lx.str(lx.pos())
			} else {
				lx.char(lx.pos())
			}
			lx.toks = lx.toks[:n]
			continue
		}
		lx.advance(1)
	}
	return false
}

// expandAnnotationLists rewrites the annotation lists of toks, @[A B(x)]
// or @get:[A B], as the annotations they list, @A @B(x) or @get:A
// @get:B: the parser reads one annotation at a time.
func expandAnnotationLists(toks []Token) []Token {
	var out []Token
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		j := i + 1 // the [ of @[ or @target:[
		if t.Kind == AT && j+2 < len(toks) && toks[j].Kind == IDENT && toks[j+1].Kind == COLON && toks[j+2].Kind == LBRACK {
			j += 2
		}
		if t.Kind != AT || j >= len(toks) || toks[j].Kind != LBRACK {
			if out != nil {
				out = append(out, t)
			}
			continue
		}
		end, depth := j, 0
		for ; end < len(toks) && toks[end].Kind != EOF; end++ {
			switch toks[end].Kind {
			case LBRACK, LPAREN, LBRACE:
				depth++
			case RBRACK, RPAREN, RBRACE:
				depth--
			}
			if depth == 0 {
				break
			}
		}
		if end >= len(toks) || toks[end].Kind != RBRACK {
			if out != nil {
				out = append(out, t)
			}
			continue // the parser reports it
		}
		if out == nil {
			out = append(make([]Token, 0, len(toks)+8), toks[:i]...)
		}
		target := toks[i+1 : j] // target and colon, or none
		depth = 0
		first := true
		for k := j + 1; k < end; k++ {
			e := toks[k]
			if e.Kind == NL {
				continue
			}
			if depth == 0 && e.Kind == IDENT && (k == j+1 || toks[k-1].Kind != DOT) {
				// The first @ is where the list's is, the others at
				// their names; the parser puts each annotation at its
				// name (see parser.annotation).
				p := e.Pos
				if first {
					p, first = t.Pos, false
				}
				out = append(out, Token{Kind: AT, Pos: p, Text: "@"})
				for _, tt := range target {
					tt.Pos = p
					out = append(out, tt)
				}
			}
			switch e.Kind {
			case LPAREN, LBRACK, LBRACE, LT:
				depth++
			case RPAREN, RBRACK, RBRACE, GT:
				depth--
			}
			out = append(out, e)
		}
		i = end
	}
	if out == nil {
		return toks
	}
	return out
}

package syntax

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/barteo/kotlin-compiler-go/internal/types"
)

type parser struct {
	file string
	// importAliases are the paths of the file's imports by their aliases.
	importAliases map[string]string
	toks          []Token
	i             int
	err           *Error
	// annotationArg is set for an annotation's argument, parsed apart
	// (ParseAnnotationArg), where an anonymous function can have a name
	// that kotlinc reports apart. Elsewhere such code fails, for the
	// file to be parsed with kotlinc's grammar (see driver's parse).
	annotationArg bool
	// typed is the file whose annotation's argument is parsed, given by
	// ParseAnnotatedArg, which records in it the names written with
	// type arguments but without a call, x<Int> (File.PropTypeArgs and
	// File.QualifierTypeArgs), as kotlinc's grammar has them.
	typed *File
	// recover is set by ParseAll: an error in a declaration is recorded in
	// errs, and parsing goes on with the next declaration.
	recover bool
	errs    []*Error
	// destructPos are the positions of the names of the destructuring
	// declaration destructuringEntries parsed last.
	destructPos []Pos
	// ltParen is set on x < (... > ...), a comparison kotlinc's parser
	// may take for type arguments: see File.AmbiguousLT.
	ltParen bool
	// badAnnotationArg is set on an annotation's argument that doesn't
	// parse: see File.BadAnnotationArg.
	badAnnotationArg bool
	// deadLabels are the labels of statements and expressions that nothing
	// can return to, L@ val x = e or L@ run { }, by the node they label.
	deadLabels map[any][]string
	// noTrailing is set while parsing a delegate in a class header, where a
	// brace starts the class body rather than a trailing lambda.
	noTrailing bool
	// ctorMods is set while parsing the modifiers of a primary
	// constructor, which can come right before its parameters when the
	// constructor keyword is missing: class A private (x: Int).
	ctorMods bool
	// typeArgs is the depth of type argument lists being parsed, in which
	// a qualified type name goes on past newlines: List<a.b
	// .C>.
	typeArgs int
	// noIntersection is set for the type parseType parses next, which
	// can't be an intersection, T & Any, as kotlinc's grammar doesn't let
	// the type of as and is be (parseTypeRefWithoutIntersections).
	noIntersection bool
	// noUnion is set for the type parseType parses next, which can't be a
	// union, A | E: a union's component, the right side of an
	// intersection and a receiver type, as kotlinc's grammar has them
	// (parseTypeRefWithoutIntersectionsOrUnions). noIntersection implies
	// it.
	noUnion bool
	// anonFuns numbers the file's anonymous functions, whose labels are
	// fun$1, fun$2, ...
	anonFuns int
	// suppressInvisible is set once an annotation suppresses
	// INVISIBLE_MEMBER or INVISIBLE_REFERENCE (see File.SuppressInvisible).
	suppressInvisible bool
	// introducedAt is set once an annotation is @IntroducedAt (see
	// File.NoIntroducedAt).
	introducedAt bool
	// locals is set once a local function, a local class or an object
	// expression is parsed (see File.NoLocals).
	locals bool
	// typeAnnotation is set while parseType reads a type's annotations,
	// whose arguments may follow a space, as kotlinc has it (see
	// annotation).
	typeAnnotation bool
	// suppressShadowed is set once an annotation suppresses
	// RECEIVER_SHADOWED_BY_CONTEXT_PARAMETER (see File.SuppressShadowed).
	suppressShadowed bool
	// suppressDSL is set once an annotation suppresses
	// DSL_SCOPE_VIOLATION (see File.SuppressDSL).
	suppressDSL bool
	// later are the errors parsing goes on after (see File.Errors).
	later []*Error
	// annotated are the annotations of statements and expressions (see
	// File.Annotated).
	annotated map[any][]Annotation
}

// annotate records annotations as of statement or expression n, before
// those it has.
func (p *parser) annotate(n any, as []Annotation) { Annotate(&p.annotated, n, as) }

type bailout struct{}

// Parse parses one source file. Parsing stops at the first syntax error,
// which is the first of the errors it returns; the others are those found
// before it that parsing went on after (see File.Errors).
func Parse(path, src string) (f *File, errs []*Error) {
	toks, lexErrs, glued := tokenize(path, src, getTokenBuf())
	defer putTokenBuf(toks) // the tree has no tokens of its own
	if len(lexErrs) > 0 {
		return nil, lexErrs
	}
	p := &parser{file: path, toks: toks, later: glued}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(bailout); !ok {
				panic(r)
			}
			f, errs = nil, append([]*Error{p.err}, p.later...)
		}
	}()
	f = p.parseFile()
	f.Errors = p.later
	f.SuppressInvisible = p.suppressInvisible
	f.NoIntroducedAt = !p.introducedAt
	f.NoLocals = !p.locals
	f.SuppressShadowed = p.suppressShadowed
	f.SuppressDSL = p.suppressDSL
	f.Annotated = p.annotated
	f.AmbiguousLT = p.ltParen
	f.BadAnnotationArg = p.badAnnotationArg
	ResolveReturnLabels(f, p.deadLabels)
	FinishFile(f, path)
	f.Lines = strings.Count(src, "\n") + 1
	return f, nil
}

// ParseAll parses a file like Parse, but doesn't stop at the first error.
// After an error in a top-level declaration or a class member, it skips
// to the next one, so it returns the first error of each declaration that
// fails. bench/survey uses it to see past unsupported constructs.
func ParseAll(path, src string) (*File, []*Error) {
	toks, lexErrs, glued := tokenize(path, src, getTokenBuf())
	defer putTokenBuf(toks)
	if len(lexErrs) > 0 {
		return nil, lexErrs
	}
	p := &parser{file: path, toks: toks, recover: true, later: glued}
	f := p.parseFile()
	f.Errors = p.later
	f.SuppressInvisible = p.suppressInvisible
	f.NoIntroducedAt = !p.introducedAt
	f.NoLocals = !p.locals
	f.SuppressShadowed = p.suppressShadowed
	f.SuppressDSL = p.suppressDSL
	f.Annotated = p.annotated
	ResolveReturnLabels(f, p.deadLabels)
	FinishFile(f, path)
	f.Lines = strings.Count(src, "\n") + 1
	return f, p.errs
}

// decl parses one declaration with parse. With p.recover set, an error is
// recorded and the rest of the declaration skipped.
func (p *parser) decl(parse func()) {
	if !p.recover {
		parse()
		return
	}
	start := p.i
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(bailout); !ok {
				panic(r)
			}
			// A declaration after annotations on their own lines is parsed
			// again after them, and fails again.
			if n := len(p.errs); n == 0 || *p.errs[n-1] != *p.err {
				p.errs = append(p.errs, p.err)
			}
			p.i = start
			p.skipDecl()
		}
	}()
	parse()
}

// skipDecl skips the declaration at p.i: up to a newline or ';' outside
// braces that comes before the start of another declaration, or up to the
// '}' that closes the enclosing body.
func (p *parser) skipDecl() {
	depth := 0
	braces := false
	p.next()
	for {
		// The lexer emits no NL after an unclosed ( or [, as in
		// fun f(x: Int {, so a declaration that starts a line also ends
		// the one skipped.
		if prev := p.toks[p.i-1]; depth == 0 && prev.Kind != NL && prev.Kind != ASSIGN && p.tok().Pos.Line > prev.Pos.Line &&
			startsDecl(p.tok()) && (braces || !p.primaryCtorAt(p.i)) && !p.accessorAt(p.i) {
			return
		}
		switch p.tok().Kind {
		case EOF:
			return
		case LBRACE:
			depth++
			braces = true
		case RBRACE:
			if depth == 0 {
				return
			}
			depth--
		case NL, SEMI:
			if depth == 0 {
				// An initializer can start on the next line, as an
				// anonymous function can: val f =\n fun (x: Int) ...
				cont := p.toks[p.i-1].Kind == ASSIGN
				p.skipSemis()
				// A class header can go on with its primary constructor:
				// class A\nprivate constructor(...).
				if t := p.tok(); t.Kind == RBRACE || t.Kind == EOF || !cont && startsDecl(t) && (braces || !p.primaryCtorAt(p.i)) && !p.accessorAt(p.i) {
					return
				}
				continue
			}
		}
		p.next()
	}
}

// accessorAt reports whether a property's accessor starts at j, after
// its annotations and visibility: private set, @A get() = ... It only
// looks at tokens, so that it can't fail while skipping a declaration.
func (p *parser) accessorAt(j int) bool {
	for {
		switch t := p.toks[j]; {
		case t.Kind == AT:
			// @A, @a.B or @get:A
			j += 2
			for (p.toks[j].Kind == DOT || p.toks[j].Kind == COLON) && p.toks[j+1].Kind == IDENT {
				j += 2
			}
			if p.toks[j].Kind == LPAREN {
				for depth := 0; p.toks[j].Kind != EOF; j++ {
					if k := p.toks[j].Kind; k == LPAREN {
						depth++
					} else if k == RPAREN {
						if depth--; depth == 0 {
							j++
							break
						}
					}
				}
			}
			for p.toks[j].Kind == NL {
				j++
			}
		case t.Kind == IDENT && (isVisibility(t.Text) || t.Text == "external"):
			j++
		case t.Kind == IDENT && (t.Text == "get" || t.Text == "set"):
			switch p.toks[j+1].Kind {
			case LPAREN, NL, SEMI, RBRACE, EOF:
				return true
			}
			return false
		default:
			return false
		}
	}
}

// startsDecl reports whether a declaration can start with t.
func startsDecl(t *Token) bool {
	switch t.Kind {
	case FUN, VAL, VAR, CLASS, INTERFACE, OBJECT, TYPEALIAS, PACKAGE, AT:
		return true
	case IDENT:
		switch t.Text {
		case "import", "constructor", "init", "private", "public", "internal", "external":
			return true
		}
	}
	return false
}

// FacadeName returns the JVM class kotlinc uses for top-level declarations
// in a file: Foo.kt -> FooKt, fizz-buzz.kt -> Fizz_buzzKt, -Ext.kt ->
// _ExtKt, 1st.kt -> _1stKt.
func FacadeName(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".kt")
	var sb strings.Builder
	for i, r := range base {
		switch {
		case i == 0 && unicode.IsLetter(r):
			sb.WriteRune(unicode.ToUpper(r))
		case i == 0 && unicode.IsDigit(r):
			sb.WriteByte('_')
			sb.WriteRune(r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			sb.WriteRune(r)
		default:
			sb.WriteByte('_')
		}
	}
	return sb.String() + "Kt"
}

func (p *parser) tok() *Token    { return &p.toks[p.i] }
func (p *parser) at(k Kind) bool { return p.toks[p.i].Kind == k }

func (p *parser) next() Token {
	t := p.toks[p.i]
	if t.Kind != EOF {
		p.i++
	}
	return t
}

func (p *parser) failAt(pos Pos, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	p.err = &Error{File: p.file, Pos: pos, Msg: msg, Name: ErrorName(msg)}
	panic(bailout{})
}

// errorLater records an error that parsing goes on after.
func (p *parser) errorLater(pos Pos, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	p.later = append(p.later, &Error{File: p.file, Pos: pos, Msg: msg, Name: ErrorName(msg)})
}

// unsupported reports the use of a Kotlin feature kc doesn't support.
// feature is a stable name for it, for tools that count them.
func (p *parser) unsupported(pos Pos, feature, format string, args ...any) {
	p.err = &Error{File: p.file, Pos: pos, Msg: fmt.Sprintf(format, args...), Feature: feature}
	panic(bailout{})
}

// notSupported reports an unsupported keyword or construct as
// "'<text>' is not supported".
func (p *parser) notSupported(t *Token, feature string) {
	text := t.Text
	if text == "" {
		text = t.Kind.String()
	}
	p.unsupported(t.Pos, feature, "'%s' is not supported", text)
}

func (p *parser) unexpected(what string) {
	t := p.tok()
	desc := t.Kind.String()
	if t.Kind == IDENT {
		desc = "'" + t.Text + "'"
	} else if t.Kind > STRING {
		desc = "'" + desc + "'"
	}
	p.failAt(t.Pos, "expected %s, found %s", what, desc)
}

func (p *parser) expect(k Kind) Token {
	if !p.at(k) {
		p.unexpected("'" + k.String() + "'")
	}
	return p.next()
}

func (p *parser) ident() Token {
	if !p.at(IDENT) {
		p.unexpected("identifier")
	}
	return p.next()
}

// pastNL returns the index of the first token from i that isn't a
// newline.
func (p *parser) pastNL(i int) int {
	for p.toks[i].Kind == NL {
		i++
	}
	return i
}

// valVar reports whether the token at i is val or var.
func (p *parser) valVar(i int) bool {
	k := p.toks[i].Kind
	return k == VAL || k == VAR
}

func (p *parser) skipNL() {
	for p.at(NL) {
		p.i++
	}
}

// op consumes an operator, or another token, with the newlines around
// it.
func (p *parser) op() Token {
	p.skipNL()
	t := p.next()
	p.skipNL()
	return t
}

// comma consumes the comma after an element of a list, and reports
// whether there is one.
func (p *parser) comma() bool {
	if !p.at(COMMA) {
		return false
	}
	p.next()
	return true
}

func (p *parser) skipSemis() {
	for p.at(NL) || p.at(SEMI) {
		p.i++
	}
}

// peekAfterNL returns the kind of the first non-newline token at or after
// index i.
func (p *parser) peekAfterNL(i int) Kind {
	for p.toks[i].Kind == NL {
		i++
	}
	return p.toks[i].Kind
}

// labelsBeforeFor reports whether the labels at index i, and the
// newlines between them, precede a for loop.
func (p *parser) labelsBeforeFor(i int) bool {
	for p.toks[i].Kind == LABEL || p.toks[i].Kind == NL {
		i++
	}
	return p.toks[i].Kind == FOR
}

// peekPastNL returns the kind of the first non-newline token.
func (p *parser) peekPastNL() Kind { return p.peekAfterNL(p.i) }

// endOfStatement requires a statement separator or the end of the block.
func (p *parser) endOfStatement() {
	switch p.tok().Kind {
	case NL, SEMI, RBRACE, EOF:
		return
	}
	p.unexpected("newline or ';'")
}

// endOfDecl ends a class member or a top-level declaration, which starts
// with kw. As in kotlinc's grammar, declarations need nothing between them,
// as in class A { fun a() {} fun b() = 1 val x = 2 }, but a property does,
// whose accessors can follow it on its line: val x = 1 fun b() {} is an
// error, as is val x get() { ... } fun b() {}.
func (p *parser) endOfDecl(kw Kind) {
	if kw == VAL || kw == VAR {
		p.endOfStatement()
	}
}

var visibilities = map[string]Visibility{"public": Public, "private": Private, "protected": Protected, "internal": Internal}

func isVisibility(s string) bool { _, ok := visibilities[s]; return ok }

// modifiers parses a declaration's modifiers and annotations. kc records
// visibility modifiers but doesn't check them. A modifier is a soft keyword: it
// is a name when no declaration follows it, as in fun f(value: Int).
func (p *parser) modifiers() Modifiers {
	var m Modifiers
	start := p.i
	for {
		// A modifier can end its line, as kotlinpoet wraps long
		// declarations: public\n    val x: T.
		if p.i > start && p.at(NL) && declStart(p.peekPastNL()) {
			p.skipNL()
		}
		switch t := p.tok(); {
		case t.Kind == AT:
			a := p.annotation()
			if a.Target == "" && a.Is("JvmInline") {
				m.JvmInline = true
			}
			if a.Name != "" {
				m.Annotations = append(m.Annotations, a)
			}
			p.skipNL()
		case t.Kind != IDENT:
			return m
		case t.Text == "context" && p.toks[p.i+1].Kind == LPAREN:
			if m.Contexts != nil {
				p.failAt(t.Pos, "repeated context parameter lists")
			}
			m.Contexts, m.ContextP = p.contextParams(), t.Pos
			p.skipNL()
		case !declStart(p.toks[p.i+1].Kind) && !(p.ctorMods && p.toks[p.i+1].Kind == LPAREN):
			return m
		case m.Set(t.Text, t.Pos):
			p.next()
		default:
			return m
		}
	}
}

// contextParams parses a declaration's context parameters, context(a: A,
// _: B). The context receivers that came before them, context(A), are an
// error.
func (p *parser) contextParams() []*Param {
	p.next()
	p.expect(LPAREN)
	ps := []*Param{}
	if p.skipNL(); p.at(RPAREN) {
		p.failAt(p.tok().Pos, "expected a context parameter")
	}
	for p.skipNL(); !p.at(RPAREN); p.skipNL() {
		for j := p.i; ; j++ {
			if t := p.toks[j]; t.Kind == AT {
				j = p.annotationEnd(j) - 1
			} else if t.Kind != IDENT || !isModifier(t.Text) || p.toks[j+1].Kind == COLON {
				break
			} else if t.Text != "noinline" && t.Text != "crossinline" {
				p.errorLater(t.Pos, "modifier '%s' is not applicable to 'context parameter'", t.Text)
			}
		}
		m := p.modifiers()
		// As kotlinc's parser, val or var only on a context parameter
		// after the first: before it, context( starts a property.
		if t := p.tok(); (t.Kind == VAL || t.Kind == VAR) && len(ps) > 0 {
			p.next()
			ValOnParam(t.Kind.String(), "function", t.Pos, p)
		}
		if !p.at(IDENT) || p.toks[p.i+1].Kind != COLON {
			p.failAt(p.tok().Pos, "context parameters must be named: use '_' for an anonymous one, context(_: Type)")
		}
		name := p.next()
		p.next()
		ps = append(ps, &Param{P: name.Pos, Name: name.Text, Type: p.parseType(), Noinline: m.Noinline, Crossinline: m.Crossinline,
			Annotations: m.Annotations})
		if p.skipNL(); p.at(ASSIGN) {
			p.errorLater(name.Pos, "context parameters cannot have default values")
			p.next()
			p.skipNL()
			p.parseExpr()
			p.skipNL()
		}
		if !p.comma() {
			break
		}
	}
	p.expect(RPAREN)
	return ps
}

// contextDecl reports whether a statement is a local declaration with
// context parameters, context(a: A) fun f(), rather than a call.
func (p *parser) contextDecl() bool {
	if p.toks[p.i+1].Kind != LPAREN {
		return false
	}
	depth, j := 0, p.i+1
	for ; p.toks[j].Kind != EOF; j++ {
		if k := p.toks[j].Kind; k == LPAREN {
			depth++
		} else if k == RPAREN {
			if depth--; depth == 0 {
				break
			}
		}
	}
	for j++; p.toks[j].Kind == NL; j++ {
	}
	k := p.toks[j]
	return k.Kind == FUN && !p.anonFunAt(j) || k.Kind == AT || k.Kind == IDENT && isModifier(k.Text) && declStart(p.toks[j+1].Kind)
}

// contextAnonFun reports whether the context at the parser's position
// starts the context parameters of an anonymous function, context(a: A)
// fun () = a, rather than a call.
func (p *parser) contextAnonFun() bool {
	if p.toks[p.i+1].Kind != LPAREN {
		return false
	}
	depth, j := 0, p.i+1
	for ; p.toks[j].Kind != EOF; j++ {
		if k := p.toks[j].Kind; k == LPAREN {
			depth++
		} else if k == RPAREN {
			if depth--; depth == 0 {
				break
			}
		}
	}
	for j++; p.toks[j].Kind == NL; j++ {
	}
	return p.toks[j].Kind == FUN && p.anonFunAt(j) || p.anonFunAfterMods(j)
}

// anonFunAfterMods reports whether modifier keywords at i are an
// anonymous function's, tailrec fun () {}.
func (p *parser) anonFunAfterMods(i int) bool {
	j := i
	for p.toks[j].Kind == IDENT && isModifier(p.toks[j].Text) {
		j++
	}
	return j > i && p.toks[j].Kind == FUN && p.anonFunAt(j)
}

// statementStart reports whether the token at the parser's position
// starts a statement: it follows a newline, a semicolon, a block's
// opening brace or a lambda's or when branch's arrow.
func (p *parser) statementStart() bool {
	if p.i == 0 {
		return true
	}
	switch p.toks[p.i-1].Kind {
	case NL, SEMI, LBRACE, ARROW:
		return true
	}
	return false
}

// anonMods parses the modifier keywords before an anonymous function's
// fun.
func (p *parser) anonMods() []Mod {
	var ms []Mod
	for t := p.tok(); t.Kind == IDENT && isModifier(t.Text); t = p.tok() {
		p.next()
		ms = append(ms, Mod{Name: t.Text, P: t.Pos})
	}
	return ms
}

// danglingContexts reports context parameters that no declaration
// follows.
func (p *parser) danglingContexts(m Modifiers) {
	if m.Contexts != nil {
		p.failAt(m.ContextP, "expected a declaration after the context parameters")
	}
}

// anonFun parses an anonymous function, fun (x: Int): Int { ... },
// fun Int.() = ..., as a lambda with a label of its own, which the
// returns in its body return to, and with typed parameters. The label is
// label, from label@ fun () { ... }, or one of its own.
func (p *parser) anonFun(label string) *Lambda {
	pos := p.expect(FUN).Pos
	l := &Lambda{Arrow: true, Anon: true, Label: label}
	l.P = pos
	if label == "" {
		p.anonFuns++
		l.Label = "fun$" + strconv.Itoa(p.anonFuns)
	}
	if p.annotationArg && p.at(IDENT) && p.toks[p.i+1].Kind == LPAREN {
		// fun f() as an expression: as kotlinc, an error, and a function in an
		// error expression.
		p.errorLater(p.next().Pos, "anonymous functions with names are prohibited")
		l.AnonNamed = true
	}
	if !p.at(LPAREN) {
		// A receiver type, up to the dot before the parameters, or
		// before a name, R.f().
		depth, j, named := 0, p.i, false
		for ; p.toks[j].Kind != EOF; j++ {
			k := p.toks[j].Kind
			if k == LT || k == LPAREN {
				depth++
			} else if k == GT || k == RPAREN {
				depth--
			} else if depth == 0 && (k == DOT || k == SAFE_DOT) && p.toks[j+1].Kind == LPAREN {
				break
			} else if p.annotationArg && depth == 0 && (k == DOT || k == SAFE_DOT) && p.toks[j+1].Kind == IDENT && p.toks[j+2].Kind == LPAREN {
				named = true
				break
			}
		}
		kind := p.toks[j].Kind
		p.toks[j].Kind = SEMI
		func() {
			defer func() { p.toks[j].Kind = kind }()
			p.noUnion = true
			l.AnonRecv = p.parseType()
		}()
		if p.at(SAFE_DOT) {
			p.safeDot(l.AnonRecv, p.i) // ?. is one token
			p.next()
		} else {
			p.expect(DOT)
		}
		if named {
			p.errorLater(p.next().Pos, "anonymous functions with names are prohibited")
			l.AnonNamed = true
		}
	}
	// The parameters, whose types the expected type can give.
	p.expect(LPAREN)
	for !p.at(RPAREN) {
		m := p.modifiers()
		NoContexts(&m, "value parameters", p)
		name := p.ident()
		ReservedName(name.Text, name.Quoted, true, name.Pos, p)
		lp := &LambdaParam{P: name.Pos, Name: name.Text, Quoted: name.Quoted, Mods: m.Written, Annotations: m.Annotations}
		if p.at(COLON) {
			p.next()
			lp.Type = p.parseType()
		}
		if p.at(ASSIGN) {
			// As kotlinc, the function is kept, without the value.
			p.next()
			p.errorLater(p.tok().Pos, "anonymous functions can't have default values")
			p.parseExpr()
		}
		l.Params = append(l.Params, lp)
		if !p.comma() {
			break
		}
	}
	p.expect(RPAREN)
	if p.peekPastNL() == COLON {
		p.op()
		l.AnonRet = p.parseType()
	}
	switch p.peekPastNL() {
	case LBRACE:
		p.skipNL()
		l.Body = p.parseBlock()
		l.AnonUnit = l.AnonRet == nil // a block body returns a value only with return
	case ASSIGN:
		p.op()
		x := p.parseExpr()
		l.Body = &Block{P: x.Pos(), Stmts: []Stmt{&ExprStmt{X: x}}}
		l.AnonExpr = true
	default:
		p.unexpected("the body of an anonymous function")
	}
	LabelReturns(l.Body, l.Label)
	return l
}

// anonFunAt reports whether the fun at i starts an anonymous function,
// fun (x: Int) ... or fun Int.() ...: the parenthesis of its parameters
// follows fun or a receiver's dot, not a name.
func (p *parser) anonFunAt(i int) bool {
	depth := 0
	for j := i + 1; ; j++ {
		switch k := p.toks[j].Kind; {
		case k == EOF:
			return false
		case k == LT:
			depth++
		case k == GT:
			depth--
		case depth > 0:
		case k == LPAREN:
			k := p.toks[j-1].Kind
			return k == FUN || k == DOT || k == SAFE_DOT
		case k != IDENT && k != DOT && k != SAFE_DOT && k != QUEST:
			return false
		}
	}
}

// localClass parses a local class, after its modifiers. Kotlin has no
// local objects or enum classes, nor local interfaces, which the checker
// reports.
func (p *parser) localClass(m Modifiers) *LocalClass {
	p.locals = true
	NoContexts(&m, "classes", p)
	t := p.tok()
	switch {
	case t.Kind == FUN:
		cd := p.funInterface(m)
		cd.Local = true
		return &LocalClass{Decl: cd}
	case t.Kind == OBJECT:
		p.failAt(t.Pos, "named object cannot be local: use an anonymous object instead")
	case m.Enum:
		p.errorLater(t.Pos, "local enum classes are not allowed")
	}
	cd := p.parseClass(m)
	cd.Local = true
	return &LocalClass{Decl: cd}
}

// relabel makes return@label in function fd's body return@fd, but in
// lambdas and functions in it labeled the same.
func relabel(fd *FunDecl, label string) {
	if label == fd.Name {
		return
	}
	f := func(n any) bool {
		switch n := n.(type) {
		case *Lambda:
			return n.Label != label
		case *LocalFun:
			return n.Decl.Name != label
		case *Jump:
			if n.Kind == RETURN && n.Label == label {
				n.Label = fd.Name
			}
		}
		return true
	}
	Inspect(fd.Body, f)
	Inspect(fd.ExprBody, f)
}

// localFun parses a local function, after its modifiers.
func (p *parser) localFun(m Modifiers) *LocalFun {
	ParamOnly(m, p)
	fd := p.parseFun()
	fd.Modifiers = m
	CheckLocalFun(fd, p)
	p.locals = true
	return &LocalFun{Decl: fd}
}

// declStart reports whether a token can follow a modifier: another
// modifier or a name, an annotation, or a declaration keyword.
func declStart(k Kind) bool {
	switch k {
	case IDENT, AT, FUN, VAL, VAR, CLASS, INTERFACE, OBJECT, TYPEALIAS, PACKAGE, NL:
		return true
	}
	return false
}

// modifiedPackage reports whether the tokens ahead are modifiers or
// annotations before a package directive: public package p.
func (p *parser) modifiedPackage() bool {
	j := p.i
	for {
		switch t := p.toks[j]; t.Kind {
		case PACKAGE:
			return j > p.i
		case NL:
			j++
		case IDENT:
			if !isModifier(t.Text) {
				return false
			}
			j++
		case AT:
			j++
			for p.toks[j].Kind == IDENT || p.toks[j].Kind == DOT || p.toks[j].Kind == COLON {
				j++
			}
			if p.toks[j].Kind == LPAREN {
				depth := 0
				for ; p.toks[j].Kind != EOF; j++ {
					if p.toks[j].Kind == LPAREN {
						depth++
					} else if p.toks[j].Kind == RPAREN {
						if depth--; depth == 0 {
							j++
							break
						}
					}
				}
			}
		default:
			return false
		}
	}
}

func (p *parser) parseFile() *File {
	f := &File{}
	p.skipSemis()
	// File annotations: @file:JvmName("Name") names the facade class.
	// Others annotate the first declaration.
	for p.at(AT) && p.toks[p.i+1].Text == "file" && p.toks[p.i+2].Kind == COLON {
		p.decl(func() {
			a := p.annotation()
			if a.Target == "file" && a.Is("JvmName") {
				if s, ok := a.Str(""); ok {
					f.JvmName = s
				}
			}
			if a.Target == "file" {
				f.Annotations = append(f.Annotations, a)
			}
		})
		p.skipSemis()
	}
	if p.at(PACKAGE) || p.modifiedPackage() {
		p.decl(func() {
			if !p.at(PACKAGE) {
				// kotlinc's grammar has modifiers before package, which
				// it reports in later phases.
				m := p.modifiers()
				for _, a := range m.Annotations {
					if a.Target == "" && (len(m.Written) == 0 || a.P.Before(m.Written[0].P)) {
						// @A public package p: kotlinc's grammar reads the
						// annotations before the first modifier as the
						// file's, without their file: target, a syntax
						// error. One with another target, @get:A, is no
						// syntax error.
						p.failAt(Pos{Line: a.P.Line, Col: a.P.Col + 1}, "Expecting \"file:\" prefix for file annotations")
					}
					if a.Target != "" {
						// As K2, a file annotation of that target, which
						// the checker reports.
						f.Annotations = append(f.Annotations, a)
						continue
					}
					p.errorLater(a.P, "annotations are not applicable to a package directive")
				}
				var seen []string
				for _, w := range m.Written {
					if o := IncompatibleModifier(w.Name, seen); o != "" {
						p.errorLater(w.P, "modifier '%s' is incompatible with '%s'", w.Name, o)
					} else {
						p.errorLater(w.P, "modifier '%s' is not applicable to 'package directive'", w.Name)
					}
					seen = append(seen, w.Name)
				}
			}
			p.next()
			f.PackageP = p.tok().Pos
			var name string
			for {
				t := p.ident()
				if InvalidNameChars(t.Text) {
					p.errorLater(f.PackageP, "the package name has characters the JVM doesn't allow: %s", t.Text)
				}
				name += t.Text
				if !p.at(DOT) {
					break
				}
				p.next()
				name += "."
			}
			f.Package = name
			p.endOfStatement()
		})
		p.skipSemis()
	}
	for t := p.tok(); t.Kind == IDENT && t.Text == "import"; t = p.tok() {
		p.decl(func() {
			imp := p.parseImport()
			f.Imports = append(f.Imports, imp)
			if imp.Alias != "" && !imp.Star {
				if p.importAliases == nil {
					p.importAliases = map[string]string{}
				}
				p.importAliases[imp.Alias] = imp.Path
			}
			p.endOfStatement()
		})
		p.skipSemis()
	}
	for !p.at(EOF) {
		p.decl(func() {
			m := p.modifiers()
			ParamOnly(m, p)
			add := func(d Decl) {
				if m.Expect {
					f.Expects = append(f.Expects, d)
				} else {
					f.Decls = append(f.Decls, d)
				}
			}
			switch p.tok().Kind {
			case VAL, VAR:
			case FUN:
				if p.toks[p.i+1].Kind == INTERFACE {
					NoContexts(&m, "classes", p)
				}
			case TYPEALIAS:
				NoContexts(&m, "type aliases", p)
			case CLASS, INTERFACE, OBJECT:
				NoContexts(&m, "classes", p)
			case PACKAGE:
				if m.Contexts != nil {
					p.failAt(m.ContextP, "context parameters are unsupported in this position")
				}
			default:
				p.danglingContexts(m)
			}
			kw := p.tok().Kind
			switch t := p.tok(); t.Kind {
			case FUN:
				if p.toks[p.i+1].Kind == INTERFACE {
					add(p.funInterface(m))
					break
				}
				fd := p.parseFun()
				fd.Modifiers, fd.End = m, p.toks[p.i-1].Pos
				add(fd)
			case VAL, VAR:
				pd := p.parseProp(m)
				for _, d := range DelegatedProp(pd, false, f.Decls) {
					add(d)
				}
			case CLASS, INTERFACE, OBJECT:
				add(p.parseClass(m))
			case TYPEALIAS:
				add(p.parseTypeAlias(m))
			case PACKAGE:
				p.unexpected("declaration")
			case IDENT:
				if t.Text == "import" {
					p.failAt(t.Pos, "imports must come before declarations")
				}
				p.unexpected("declaration")
			default:
				p.unexpected("declaration")
			}
			p.endOfDecl(kw)
		})
		p.skipSemis()
	}
	return f
}

func (p *parser) parseImport() *Import {
	imp := &Import{P: p.next().Pos}
	first := p.ident()
	imp.PathP = first.Pos
	parts := []string{first.Text}
	for p.at(DOT) {
		p.next()
		if p.at(STAR) {
			p.next()
			imp.Star = true
			break
		}
		parts = append(parts, p.ident().Text)
	}
	imp.Path = strings.Join(parts, ".")
	if !imp.Star && p.at(AS) {
		p.next()
		alias := p.ident()
		imp.Alias = alias.Text
		ReservedName(alias.Text, alias.Quoted, false, alias.Pos, p)
	}
	return imp
}

// parseTypeWithoutIntersection parses a type that can't be T & Any, the
// type of as, as?, is and !is.
func (p *parser) parseTypeWithoutIntersection() *TypeRef {
	p.noIntersection = true
	return p.parseType()
}

// parseType parses a type, which may be a union of a value's type and
// errors, A | E1 | E2, whose components it parses with parseType1.
func (p *parser) parseType() *TypeRef {
	noUnion := p.noUnion || p.noIntersection
	p.noUnion = false
	t := p.parseType1(noUnion)
	if noUnion || !p.at(BAR) {
		return t
	}
	u := &TypeRef{P: t.P, Union: []*TypeRef{t}}
	for p.at(BAR) {
		p.next()
		p.noUnion = true
		u.Union = append(u.Union, p.parseType())
	}
	return u
}

// parseType1 parses a type that isn't a union at its outer level, but
// for that of its annotations' type unless noUnion is set.
func (p *parser) parseType1(noUnion bool) *TypeRef {
	noIntersection := p.noIntersection
	p.noIntersection = false
	unsafe, composable, noInfer, exact := false, false, false, false
	var wild Wildcards
	var as []Annotation
	for p.at(AT) {
		p.typeAnnotation = true
		a := p.annotation()
		p.typeAnnotation = false
		p.skipNL()
		as = append(as, a)
		if a.Target == "receiver" {
			// receiver takes those of a receiver type.
			p.failAt(a.P, "this annotation is not applicable to target 'type usage' and use-site target '@receiver'")
		}
		unsafe = unsafe || a.Is("UnsafeVariance")
		noInfer = noInfer || a.Name == "NoInfer" || a.Is("internal.NoInfer")
		exact = exact || a.Is("internal.Exact")
		composable = composable || IsComposable(a)
		if w := WildcardsOf([]Annotation{a}); w != DefaultWildcards {
			wild = w
		}
	}
	if as != nil {
		p.noIntersection = noIntersection
		p.noUnion = noUnion
		t := p.parseType()
		t.Annotations = append(as, t.Annotations...)
		t.UnsafeVariance = t.UnsafeVariance || unsafe
		t.NoInfer = t.NoInfer || noInfer
		t.Exact = t.Exact || exact
		t.Composable = t.Composable || composable
		if wild != DefaultWildcards {
			t.Wildcards = wild
		}
		return t
	}
	if t := p.tok(); t.Kind == IDENT && t.Text == "suspend" && (p.toks[p.i+1].Kind == LPAREN || p.toks[p.i+1].Kind == IDENT) {
		// A suspend function type: suspend (A) -> R, suspend R.(A) -> T.
		p.next()
		if n := p.tok(); n.Kind == IDENT && n.Text == "suspend" {
			p.errorLater(t.Pos, "repeated 'suspend'")
		}
		if p.at(LPAREN) {
			// suspend (() -> R)?: the modifier of a nullable or parenthesized
			// type, which still is a suspend function type.
			if k := p.toks[p.matching(p.i)+1].Kind; k != ARROW && k != DOT && k != SAFE_DOT {
				p.errorLater(t.Pos, "modifier 'suspend' is not applicable to 'nullable type'")
			}
		}
		ft := p.parseType()
		if ft.Ret == nil {
			p.failAt(t.Pos, "expected a function type after 'suspend'")
		}
		ft.P, ft.Suspend = t.Pos, true
		return ft
	}
	if t := p.tok(); t.Kind == IDENT && t.Text == "context" && p.toks[p.i+1].Kind == LPAREN {
		// A context function type: context(A, B) R.(C) -> T.
		p.next()
		p.next()
		var ctx []*TypeRef
		if p.skipNL(); p.at(RPAREN) {
			p.failAt(p.tok().Pos, "expected a context parameter type")
		}
		for p.skipNL(); !p.at(RPAREN); p.skipNL() {
			if t := p.tok(); t.Kind == IDENT && p.toks[p.i+1].Kind == COLON {
				p.errorLater(t.Pos, NamedContextInTypeMsg)
				p.next()
				p.next()
			}
			ctx = append(ctx, p.parseType())
			p.skipNL()
			if !p.comma() {
				break
			}
		}
		p.expect(RPAREN)
		ft := p.parseType()
		if ft.Ret == nil || ft.Nullable || len(ft.Contexts) > 0 {
			p.failAt(t.Pos, "expected a function type after the context parameters")
		}
		ft.P, ft.Contexts = t.Pos, ctx
		return ft
	}
	if p.at(LPAREN) {
		return p.parseParenType()
	}
	t := p.ident()
	placeholder := t.Kind == IDENT && t.Text == "_" && !t.Quoted && (!p.at(DOT) || p.toks[p.i+1].Kind == LPAREN)
	if !placeholder {
		p.underscoreRef(t)
	}
	ref := &TypeRef{P: t.Pos, Name: t.Text, Parts: []Pos{t.Pos}, Placeholder: placeholder}
	for {
		if p.typeArgs > 0 && p.at(NL) && p.peekPastNL() == DOT {
			p.skipNL()
		}
		if !p.at(DOT) || p.toks[p.i+1].Kind == LPAREN {
			break
		}
		p.next()
		p.skipNL()
		n := p.underscoreRef(p.ident())
		ref.Name += "." + n.Text
		ref.Parts = append(ref.Parts, n.Pos)
	}
	if p.at(LT) {
		ref.ArgsP = p.tok().Pos
		ref.Args = p.parseTypeArgs()
	}
	ref = p.innerTypeChain(ref)
	p.quests(ref)
	if p.at(AMP) && !noIntersection {
		// A definitely non-nullable type, T & Any, which the checker
		// checks.
		p.next()
		p.noUnion = true
		ref.And = p.parseType()
	}
	if p.at(SAFE_DOT) && p.toks[p.i+1].Kind == LPAREN {
		// A nullable receiver, R?.(A) -> T: ?. is one token.
		p.safeDot(ref, p.i)
		p.toks[p.i].Kind = DOT
	}
	if p.at(DOT) && p.toks[p.i+1].Kind == LPAREN {
		// A function type with a receiver: R.(A) -> T.
		p.next()
		ft := p.parseParenType()
		if ft.Ret == nil || ft.Recv != nil {
			p.failAt(ft.P, "expected a function type after the receiver type")
		}
		ft.P, ft.Recv = ref.P, ref
		return ft
	}
	return ref
}

// safeDot makes ref nullable by the ? of token i, a ?.: R?.f, or R??.f
// whose second ? is redundant.
func (p *parser) safeDot(ref *TypeRef, i int) {
	switch pos := p.toks[i].Pos; {
	case ref.Quest == Pos{}:
		ref.Quest = pos
	case p.toks[i-1].Kind == QUEST && ref.Redundant == Pos{}:
		ref.Redundant = pos
	}
	ref.Nullable = true
}

// quests skips the ? after type ref, which makes it nullable. A type
// can have more, T??, which kotlinc warns are redundant.
func (p *parser) quests(ref *TypeRef) {
	for n := 0; p.at(QUEST); n++ {
		switch {
		case ref.Quest == Pos{}:
			ref.Quest = p.tok().Pos
		case n > 0 && ref.Redundant == Pos{}:
			ref.Redundant = p.tok().Pos
		}
		ref.Nullable = true
		p.next()
	}
}

// parseParenType parses a function type, (A, B) -> R, or a type in
// parentheses, as in ((A) -> R)?. Parameters may be named: (x: A) -> R.
func (p *parser) parseParenType() *TypeRef {
	pos := p.expect(LPAREN).Pos
	var params []*TypeRef
	var named []Pos
	var names []string
	for {
		p.skipNL()
		if p.at(RPAREN) {
			break
		}
		name := ""
		if p.at(IDENT) && p.toks[p.i+1].Kind == COLON {
			named = append(named, p.toks[p.i].Pos)
			name = p.toks[p.i].Text
			p.i += 2
		}
		names = append(names, name)
		params = append(params, p.parseType())
		p.skipNL()
		if !p.comma() {
			break
		}
	}
	p.expect(RPAREN)
	if p.peekPastNL() == ARROW {
		p.op()
		return &TypeRef{P: pos, Params: params, Ret: p.parseType(), Named: named, Names: names}
	}
	if len(params) != 1 {
		p.unexpected("'->'")
	}
	t := params[0]
	p.quests(t)
	if p.at(SAFE_DOT) && p.toks[p.i+1].Kind == LPAREN {
		// A nullable receiver in parentheses, (A)?.(B) -> R.
		p.safeDot(t, p.i)
		p.toks[p.i].Kind = DOT
	}
	if p.at(DOT) && p.toks[p.i+1].Kind == LPAREN {
		// A receiver in parentheses: (A).(B) -> R.
		p.next()
		ft := p.parseParenType()
		if ft.Ret == nil || ft.Recv != nil {
			p.failAt(ft.P, "expected a function type after the receiver type")
		}
		ft.P, ft.Recv = pos, t
		return ft
	}
	return t
}

// parseTypeArgs parses <A, out B, in C, *>.
func (p *parser) parseTypeArgs() []*TypeArg {
	p.expect(LT)
	p.typeArgs++
	defer func() { p.typeArgs-- }()
	var args []*TypeArg
	for {
		p.skipNL()
		if p.at(GT) && args != nil {
			break // a trailing comma
		}
		a := &TypeArg{P: p.tok().Pos}
		switch {
		case p.at(STAR):
			p.next()
			a.Variance = types.Star
		default:
			a.Variance = p.variance()
			a.Type = p.parseType()
			if last := p.toks[p.i-1]; a.Variance == types.Inv && UnderscoreType(a.Type, last.Kind == IDENT && last.Text == "_" && !last.Quoted) {
				a.Underscore = true
			}
		}
		args = append(args, a)
		p.skipNL()
		if !p.comma() {
			break
		}
	}
	p.expect(GT)
	return args
}

// variance parses an optional `in` or `out` before a type argument or
// type parameter. `out` is only a keyword when a name follows it.
func (p *parser) variance() types.Variance {
	v, vp := types.Inv, Pos{}
	for {
		var w types.Variance
		switch t := p.tok(); {
		case t.Kind == IN:
			w = types.In
		case t.Kind == IDENT && t.Text == "out" && (p.toks[p.i+1].Kind == IDENT || p.toks[p.i+1].Kind == AT || p.toks[p.i+1].Kind == IN):
			w = types.Out
		default:
			return v
		}
		VarianceMod(&v, &vp, w, p.next().Pos, p)
	}
}

// parseTypeParams parses <T, out U : Bound>.
func (p *parser) parseTypeParams() []*TypeParam {
	p.expect(LT)
	var ps []*TypeParam
	for {
		p.skipNL()
		if p.at(GT) && ps != nil {
			break // a trailing comma
		}
		var as []Annotation
		onlyInput, reified := false, false
		// Annotations can go before and after reified.
		for {
			if t := p.tok(); t.Kind == IDENT && t.Text == "reified" && !reified && p.toks[p.i+1].Kind != COMMA && p.toks[p.i+1].Kind != GT && p.toks[p.i+1].Kind != COLON {
				reified = true
				p.next()
				p.skipNL()
				continue
			}
			if !p.at(AT) {
				break
			}
			a := p.annotation() // kc writes no type annotations
			as = append(as, a)
			onlyInput = onlyInput || a.Is("internal.OnlyInputTypes") // for the inference
			p.skipNL()
		}
		tp := &TypeParam{Variance: p.variance(), Reified: reified, Annotations: as, OnlyInput: onlyInput}
		name := p.ident()
		tp.P, tp.Name = name.Pos, name.Text
		if strings.Trim(name.Text, "_") == "" && !name.Quoted {
			p.errorLater(name.Pos, "names _, __, ___, ... are reserved in Kotlin")
		}
		if p.peekPastNL() == COLON {
			p.op()
			tp.Bounds = []*TypeRef{p.parseType()}
			tp.DeclBound = true
		}
		ps = append(ps, tp)
		p.skipNL()
		if !p.comma() {
			break
		}
	}
	p.expect(GT)
	return ps
}

// innerTypeChain parses the rest of the type of an inner class of a
// generic class after the outer one, ref: .Inner<B> of Outer<A>.Inner<B>.
func (p *parser) innerTypeChain(ref *TypeRef) *TypeRef {
	for ref.Args != nil && p.at(DOT) && p.toks[p.i+1].Kind == IDENT {
		p.next()
		outer := ref
		n := p.ident()
		ref = &TypeRef{P: outer.P, Name: outer.Name + "." + n.Text, Outer: outer, Parts: []Pos{n.Pos}}
		for p.at(DOT) && p.toks[p.i+1].Kind == IDENT {
			p.next()
			n := p.ident()
			ref.Name += "." + n.Text
			ref.Parts = append(ref.Parts, n.Pos)
		}
		if p.at(LT) {
			ref.ArgsP = p.tok().Pos
			ref.Args = p.parseTypeArgs()
		}
	}
	return ref
}

// typeArgsAhead reports whether the tokens at p.i are type arguments of
// a call, as in f<Int>(x): a balanced <...> of tokens that can appear in
// types, followed by '(', a lambda, or the end of the line. Otherwise '<'
// is a comparison. Types can be annotated, as in
// mutableListOf<@Composable () -> Unit>(), and long lists wrapped over
// lines. At the end of a line, kotlinc's parser reads them as type
// arguments too, x<Int>, which parseCall then rejects: kc lowers such a
// file, which kotlinc compiles with a warning, from psi's tree, which
// has them (File.PropTypeArgs).
func (p *parser) typeArgsAhead() bool {
	depth := 0
	for j := p.i; ; j++ {
		switch p.toks[j].Kind {
		case LT:
			depth++
		case GT:
			depth--
			if depth == 0 {
				k := p.toks[j+1].Kind
				// f<T> sc@{ ... } has a labeled trailing lambda.
				return k == LPAREN || k == LBRACE || k == NL ||
					(k == LABEL || k == AT) && p.lambdaAfter(j+1)
			}
		case AT:
			// An annotation, whose arguments can be any expressions.
			for p.toks[j+1].Kind == IDENT || p.toks[j+1].Kind == DOT || p.toks[j+1].Kind == COLON {
				j++
			}
			if p.toks[j+1].Kind == LPAREN {
				for n := 0; ; {
					j++
					if k := p.toks[j].Kind; k == LPAREN {
						n++
					} else if k == RPAREN {
						if n--; n == 0 {
							break
						}
					} else if k == EOF {
						return false
					}
				}
			}
		case IDENT, DOT, COMMA, QUEST, STAR, IN, LPAREN, RPAREN, ARROW, COLON, AMP, BAR, NL:
		default:
			return false
		}
	}
}

// typeArgsWithoutCall reports whether the < at the current token opens
// type arguments that no call follows, at the end of an annotation's
// argument or before a dot, x<Int> and C<Int>.Companion, which
// kotlinc's grammar reads as type arguments.
func (p *parser) typeArgsWithoutCall() bool {
	depth := 0
	for j := p.i; ; j++ {
		switch p.toks[j].Kind {
		case LT:
			depth++
		case GT:
			if depth--; depth == 0 {
				switch p.toks[j+1].Kind {
				case EOF, DOT, SAFE_DOT:
					return true
				}
				return false
			}
		case IDENT, DOT, COMMA, QUEST, STAR, IN, LPAREN, RPAREN, ARROW, COLON:
		default:
			return false
		}
	}
}

// typeArgsOnly parses the type arguments of x, a name or a member access
// with no call (typeArgsWithoutCall), and records them in p.typed, as
// psi's lowering does: a name before a dot is a qualifier with type
// arguments, and else x is read as it is, with its type arguments
// reported.
func (p *parser) typeArgsOnly(x Expr) {
	pos := p.tok().Pos
	targs := p.parseTypeArgs()
	f := p.typed
	if _, ok := x.(*Ident); ok && p.at(DOT) {
		if f.QualifierTypeArgs == nil {
			f.QualifierTypeArgs = map[Expr]Pos{}
		}
		f.QualifierTypeArgs[x] = pos
		return
	}
	if f.PropTypeArgs == nil {
		f.PropTypeArgs = map[Expr]Pos{}
	}
	f.PropTypeArgs[x] = pos
	if f.PropTypeArgLists == nil {
		f.PropTypeArgLists = map[Expr][]*TypeArg{}
	}
	f.PropTypeArgLists[x] = targs
}

// gtInParens reports whether a > is between the ( at token j and its ).
func (p *parser) gtInParens(j int) bool {
	for depth := 0; ; j++ {
		switch p.toks[j].Kind {
		case LPAREN:
			depth++
		case RPAREN:
			if depth--; depth == 0 {
				return false
			}
		case GT:
			return true
		case EOF:
			return false
		}
	}
}

// classRefAhead reports whether type arguments and :: follow, as in
// List<*>::class or Map.Entry<K, V>::key, or an inner class of a generic
// class, Outer<A>.Inner<B>::foo.
func (p *parser) classRefAhead() bool {
	_, ok := p.classRefEnd(p.i)
	return ok
}

// classRefEnd reports whether the tokens from j are type arguments, then
// possibly inner classes' names and their type arguments, .Inner<B>, and
// then ::, and returns the index of the ::.
func (p *parser) classRefEnd(j int) (int, bool) {
	depth := 0
	for ; ; j++ {
		k := p.toks[j].Kind
		if depth == 0 {
			// Between type argument lists: .Inner, then :: or more.
			switch k {
			case LT:
				depth++
			case COLON_COLON:
				return j, true
			case QUEST:
				// A nullable type, List<String>?::class, which the
				// checker reports.
				if p.toks[j+1].Kind != QUEST && p.toks[j+1].Kind != COLON_COLON {
					return 0, false
				}
			case DOT:
				if p.toks[j+1].Kind != IDENT {
					return 0, false
				}
			case IDENT:
			default:
				return 0, false
			}
			continue
		}
		switch k {
		case LT:
			depth++
		case GT:
			depth--
			if depth == 0 && p.toks[j+1].Kind != COLON_COLON && p.toks[j+1].Kind != QUEST && (p.toks[j+1].Kind != DOT || p.toks[j+2].Kind != IDENT) {
				return 0, false
			}
		case IDENT, DOT, COMMA, QUEST, STAR, IN, LPAREN, RPAREN, ARROW, AMP:
		default:
			return 0, false
		}
	}
}

// parenTypeRefAhead reports whether the tokens at p.i, a '(', are a
// generic type in parentheses on the left of a callable reference:
// (Outer<A>.Inner)::foo or (Outer<A>).Inner<B>::foo.
func (p *parser) parenTypeRefAhead() bool {
	depth, args := 0, false
	for j := p.i + 1; ; j++ {
		switch p.toks[j].Kind {
		case LT:
			depth++
			args = true
		case GT:
			if depth--; depth < 0 {
				return false
			}
		case RPAREN:
			if depth != 0 || !args {
				return false
			}
			switch p.toks[j+1].Kind {
			case COLON_COLON:
				return true
			case DOT:
				_, ok := p.classRefEnd(j + 1)
				return ok
			}
			return false
		case IDENT, DOT, COMMA, QUEST, STAR, IN:
		default:
			return false
		}
	}
}

// funInterface parses a fun interface, after its modifiers: an interface
// with a single abstract method, to which lambdas convert.
func (p *parser) funInterface(m Modifiers) *ClassDecl {
	fun := p.expect(FUN).Pos
	cd := p.parseClass(m)
	cd.Fun, cd.FunP = true, fun
	return cd
}

func (p *parser) parseFun() *FunDecl {
	pos := p.expect(FUN).Pos
	var tps []*TypeParam
	p.skipNL()
	if p.at(LT) {
		tps = p.parseTypeParams()
		p.skipNL()
	}
	recv, recvAs := p.receiver(true)
	name := p.ident()
	ReservedName(name.Text, name.Quoted, false, name.Pos, p)
	if p.at(LT) && tps == nil {
		// fun f<T>(), kotlinc's DEPRECATED_TYPE_PARAMETER_SYNTAX.
		p.errorLater(p.tok().Pos, "type parameters must be placed before the name of the function")
		tps = p.parseTypeParams()
	}
	fd := &FunDecl{P: pos, NameP: name.Pos, Name: name.Text, TypeParams: tps, Recv: recv, RecvAnnotations: recvAs, Params: p.params("function")}
	// The return type can go on the next line, and its ':' too.
	if p.peekPastNL() == COLON {
		p.op()
		fd.Ret = p.parseType()
	}
	p.whereClause(tps)
	switch p.peekPastNL() {
	case LBRACE:
		p.skipNL()
		fd.Body = p.parseBlock()
	case ASSIGN:
		p.op()
		fd.ExprBody = p.parseExpr()
	default:
		// No body: an abstract function. As in kotlinc's grammar, another
		// declaration can follow on its line: interface I { fun a() fun b() }.
		// What else follows is the caller's to reject.
	}
	return fd
}

// params parses the parameters of a function or a secondary constructor,
// in parentheses.
func (p *parser) params(of string) []*Param {
	var ps []*Param
	p.expect(LPAREN)
	for !p.at(RPAREN) {
		m := p.modifiers()
		NoContexts(&m, "value parameters", p)
		if t := p.tok(); t.Kind == VAL || t.Kind == VAR {
			p.next()
			ValOnParam(t.Kind.String(), of, t.Pos, p)
		}
		pn := p.ident()
		if strings.Trim(pn.Text, "_") == "" && !pn.Quoted {
			p.errorLater(pn.Pos, "names _, __, ___, ... are reserved in Kotlin")
		}
		if !p.at(COLON) && (p.at(RPAREN) || p.at(COMMA) || p.at(ASSIGN)) {
			// fun f(x) or, on its own line, x before the parenthesis:
			// reported at the name, where kotlinc reports it.
			p.failAt(Pos{pn.Pos.Line, pn.Pos.Col + utf8.RuneCountInString(pn.Text)}, "a type annotation is required on a value parameter")
		}
		p.expect(COLON)
		param := &Param{P: pn.Pos, Name: pn.Text, Type: p.parseType(), Vararg: m.Vararg, Noinline: m.Noinline, Crossinline: m.Crossinline,
			Annotations: m.Annotations}
		param.External, param.ExternalP = m.External, m.ExternalP
		param.Mods = m.Written
		if p.at(ASSIGN) {
			p.next()
			p.skipNL()
			param.Default = p.parseExpr()
		}
		ps = append(ps, param)
		if !p.comma() {
			break
		}
	}
	p.expect(RPAREN)
	return ps
}

// secondaryCtor parses a secondary constructor, after its modifiers:
// constructor(x: Int) : this(x, 0) { ... }.
func (p *parser) secondaryCtor(m Modifiers) *SecondaryCtor {
	sc := &SecondaryCtor{Modifiers: m, P: p.next().Pos}
	sc.Params = p.params("secondary constructor")
	if p.peekPastNL() == COLON {
		p.op()
		t := p.tok()
		if t.Kind != THIS && t.Kind != SUPER {
			p.unexpected("'this' or 'super'")
		}
		p.next()
		id := &Ident{Name: t.Kind.String()}
		id.P = t.Pos
		sc.Delegation = p.parseCall(id, nil).(*Call)
		sc.ToThis = t.Kind == THIS
	}
	if p.peekPastNL() == LBRACE {
		p.skipNL()
		sc.Body = p.parseBlock()
	}
	return sc
}

// receiver parses the receiver type of an extension function or property,
// and the dot after it, if the declaration has one: String in
// fun String.f(), List<T>? in val <T> List<T>?.x. The receiver ends at the
// last dot (or ?.) before the name, which is followed by the parameters of
// a function, or by what follows a property's name. A receiver that is a
// function type is in parentheses: fun ((Int) -> Int).f().
// It also returns the annotations before the type with the use-site
// target receiver, which are the receiver parameter's.
func (p *parser) receiver(fun bool) (*TypeRef, []Annotation) {
	var as []Annotation
	for start := p.i; p.at(AT); start = p.i {
		a := p.annotation()
		if a.Target != "receiver" {
			p.i = start // the type's
			break
		}
		as = append(as, a)
	}
	start := p.i
	for p.at(AT) {
		p.typeAnnotation = true
		p.annotation() // parseType's
		p.typeAnnotation = false
	}
	dot := p.receiverDot(fun)
	p.i = start
	if dot < 0 {
		if as != nil {
			p.unexpected("a receiver type")
		}
		return nil, nil
	}
	// Parse the type up to the dot, which parseType would otherwise take
	// as part of a qualified name.
	kind := p.toks[dot].Kind
	p.toks[dot].Kind = SEMI
	defer func() { p.toks[dot].Kind = kind }() // also when parseType fails
	p.noUnion = true
	ref := p.parseType()
	if p.i != dot {
		p.unexpected("'.' before the name")
	}
	p.next()
	if kind == SAFE_DOT {
		p.safeDot(ref, dot) // ?. is one token
	}
	return ref, as
}

// receiverDot returns the index of the token that separates a receiver
// type from a declaration's name, or -1 if the declaration at p.i has no
// receiver. Angle brackets and parentheses nest; at the outer level, a
// function's name is the name before the parenthesis that opens its
// parameters, and a property's the last name before its type, initializer,
// accessors or the end of the line.
func (p *parser) receiverDot(fun bool) int {
	depth := 0
	for j := p.i; ; j++ {
		switch k := p.toks[j].Kind; {
		case k == EOF:
			return -1
		case k == LT || k == LPAREN && (!fun || depth > 0 || j == p.i || p.toks[j-1].Kind != IDENT):
			depth++
			continue
		case k == GT || k == RPAREN:
			if depth--; depth < 0 {
				return -1
			}
			continue
		case depth > 0:
			continue
		case fun && (k == LBRACE || k == ASSIGN):
			// The body of fun f<T>() {}, whose parameters didn't follow a
			// name.
			return -1
		case fun && k == LPAREN:
		case !fun && (k == COLON || k == ASSIGN || k == NL || k == SEMI || k == RBRACE ||
			k == IDENT && j > p.i && p.toks[j-1].Kind == IDENT):
		default:
			continue
		}
		// j follows the name.
		if j-2 < p.i || p.toks[j-1].Kind != IDENT {
			return -1
		}
		if k := p.toks[j-2].Kind; k == DOT || k == SAFE_DOT {
			return j - 2
		}
		return -1
	}
}

// whereClause parses a generic where clause, which can start on the next
// line: where T : A, T : B, U : C. Its bounds are added to those of the
// declaration's type parameters tps.
// underscoreRef reports t, a name in a reference, if it is all
// underscores and not in backticks (UNDERSCORE_USAGE_WITHOUT_BACKTICKS),
// and returns it.
func (p *parser) underscoreRef(t Token) Token {
	if t.Kind == IDENT && !t.Quoted && t.Text != "" && strings.Trim(t.Text, "_") == "" {
		p.errorLater(t.Pos, "names _, __, ___, ..., can be used only in back-ticks (`_`, `__`, `___`, ...)")
	}
	return t
}

func (p *parser) whereClause(tps []*TypeParam) {
	j := p.i
	for p.toks[j].Kind == NL {
		j++
	}
	if t := p.toks[j]; t.Kind != IDENT || t.Text != "where" {
		return
	}
	p.i = j + 1
	for {
		p.skipNL()
		for p.at(AT) {
			a := p.annotation()
			p.errorLater(a.P, "type parameter annotations are not allowed inside where clauses")
			p.skipNL()
		}
		name := p.ident()
		var tp *TypeParam
		for _, q := range tps {
			if q.Name == name.Text {
				tp = q
			}
		}
		if tp == nil {
			p.failAt(name.Pos, "'%s' does not refer to a type parameter of this declaration", name.Text)
		}
		p.skipNL()
		p.expect(COLON)
		p.skipNL()
		tp.Bounds = append(tp.Bounds, p.parseType())
		tp.WhereBound = true
		if p.peekPastNL() != COMMA {
			return
		}
		p.skipNL()
		p.next()
	}
}

func (p *parser) parseProp(m Modifiers) *PropDecl {
	kw := p.next()
	var tps []*TypeParam
	switch {
	case p.at(LT):
		tps = p.parseTypeParams()
	case p.at(LPAREN) && p.receiverDot(false) < 0: // not a receiver: val (Int.() -> T).x
		p.failAt(p.tok().Pos, "Destructuring declarations are only allowed for local variables/values")
	}
	// val <T> x without a receiver is kept, as by kotlinc, whose checker
	// reports its type parameters (INCORRECT_TYPE_PARAMETER_OF_PROPERTY).
	recv, recvAs := p.receiver(false)
	name := p.ident()
	ReservedName(name.Text, name.Quoted, false, name.Pos, p)
	pd := &PropDecl{Modifiers: m, P: kw.Pos, NameP: name.Pos, Name: name.Text, Mutable: kw.Kind == VAR, TypeParams: tps, Recv: recv, RecvAnnotations: recvAs}
	// The type can go on the next line.
	if p.at(COLON) {
		p.next()
		p.skipNL()
		pd.Type = p.parseType()
	}
	p.whereClause(tps)
	// by can go on the next line.
	if t := p.toks[p.i]; t.Kind == NL {
		if j := p.i + 1; p.peekAfterNL(j) == IDENT {
			for p.toks[j].Kind == NL {
				j++
			}
			if p.toks[j].Text == "by" {
				p.i = j
			}
		}
	}
	if t := p.tok(); t.Kind == IDENT && t.Text == "by" {
		if pd.Contexts != nil {
			// As kotlinc, reported and dropped; the property is kept.
			p.errorLater(pd.ContextP, "delegated property cannot have context parameters")
			pd.Contexts = nil
		}
		p.next()
		p.skipNL()
		pd.Field = &PropDecl{P: t.Pos, Name: pd.Name + "$delegate", Init: p.parseExpr(), DelegateOf: pd}
		p.accessors(pd)
		CheckDelegated(pd, p)
		return pd
	}
	if p.peekPastNL() == ASSIGN {
		pd.EqP = p.op().Pos
		pd.Init = p.parseExpr()
	}
	p.accessors(pd)
	return pd
}

// accessorFollows reports whether the other accessor of a property
// starts at j, on the line of one without a body: var x: Int get set,
// or abstract get abstract set.
func (p *parser) accessorFollows(j int) bool {
	for {
		t := p.toks[j]
		switch {
		case t.Kind == AT:
			j = p.annotationEnd(j)
		case t.Kind == IDENT && (t.Text == "get" || t.Text == "set"):
			switch p.toks[j+1].Kind {
			case LPAREN, NL, SEMI, RBRACE, EOF:
				return true
			}
			return false
		case t.Kind == IDENT && (isModifier(t.Text) || isVisibility(t.Text)) && p.toks[j+1].Kind == IDENT:
			j++
		default:
			return false
		}
	}
}

// accessors parses a property's getter and setter, which can follow it on
// the next lines: get() = ..., get() { ... }, private set. kc supports
// getters with a body, and accessors without one, which only change
// visibility or annotations, or are external. An inline accessor is an ordinary one, whose
// metadata says it is inline. An accessor's annotations, which can be on
// the lines before it, are the property's, with the accessor as their
// target, as @get:A is.
func (p *parser) accessors(pd *PropDecl) {
	for {
		j := p.i
		for p.toks[j].Kind == NL || p.toks[j].Kind == SEMI {
			j++
		}
		start := j
		other := false // a modifier only a backing field is written with
		for {
			if t := p.toks[j]; t.Kind == AT {
				j = p.annotationEnd(j)
				for p.toks[j].Kind == NL {
					j++
				}
			} else if t.Kind == IDENT && (t.Text == "private" || t.Text == "protected" || t.Text == "internal" || t.Text == "public") && p.toks[j+1].Kind == IDENT {
				j++
			} else if t.Kind == IDENT && (t.Text == "inline" || t.Text == "external") && p.toks[j+1].Kind == IDENT {
				j++
			} else if t.Kind == IDENT && t.Text == "context" && p.toks[j+1].Kind == LPAREN {
				for j = p.matching(j+1) + 1; p.toks[j].Kind == NL; j++ {
				}
			} else if t.Kind == IDENT && isModifier(t.Text) && p.toks[j+1].Kind == IDENT {
				j, other = j+1, true
			} else {
				break
			}
		}
		t := &p.toks[j]
		if p.backingFieldAt(j) {
			p.i = start
			p.backingField(pd)
			continue
		}
		if t.Kind != IDENT || t.Text != "get" && t.Text != "set" {
			return
		}
		_ = other // the modifier checks report modifiers accessors can't have
		switch p.toks[j+1].Kind {
		case LPAREN, NL, SEMI, RBRACE, EOF:
		default:
			if !p.accessorFollows(j + 1) {
				return
			}
		}
		p.i = start
		m := p.modifiers()
		AccessorMods(pd, t.Text, t.Pos, &m, p)
		if p.toks[j+1].Kind != LPAREN {
			p.i = j + 1 // an accessor without a body
			if m.External {
				ExternalAccessor(pd, t.Text, t.Pos, m, p)
			}
			continue
		}
		if t.Text == "set" {
			p.i = j + 1
			pd.Setter = p.setter(pd, t.Pos, m)
			pd.Setter.End = p.toks[p.i-1].Pos
			continue
		}
		CheckAccessor(pd, "get", t.Pos, p)
		p.i = j + 1
		p.expect(LPAREN)
		p.expect(RPAREN)
		g := &FunDecl{P: t.Pos, Name: "get", Property: pd.Name}
		g.External, g.ExternalP = m.External, m.ExternalP
		if p.at(COLON) {
			p.next()
			g.Ret = p.parseType()
			if pd.Type == nil {
				pd.Type = g.Ret // val x get(): T { ... } is a T
			}
		}
		switch p.peekPastNL() {
		case LBRACE:
			p.skipNL()
			g.Body = p.parseBlock()
		case ASSIGN:
			p.op()
			g.ExprBody = p.parseExpr()
		default:
			p.unexpected("getter body")
		}
		g.End = p.toks[p.i-1].Pos
		pd.Getter = g
	}
}

// backingFieldAt reports whether an explicit backing field starts at j:
// field, field: T or field = init.
func (p *parser) backingFieldAt(j int) bool {
	if t := p.toks[j]; t.Kind != IDENT || t.Text != "field" {
		return false
	}
	switch p.toks[j+1].Kind {
	case COLON, ASSIGN, NL, SEMI, RBRACE, EOF:
		return true
	}
	return false
}

// backingField parses a property's explicit backing field, with the
// modifiers and annotations before it: field: T = init.
func (p *parser) backingField(pd *PropDecl) {
	m := p.modifiers()
	NoContexts(&m, "backing fields", p)
	t := p.next()
	if pd.BackingField != nil {
		p.failAt(t.Pos, "property has two backing fields")
	}
	f := &BackingField{P: t.Pos, Mods: m.Written}
	for _, a := range m.Annotations {
		if a.Target == "" {
			a.Target = "field"
		}
		a.OnField = true
		pd.Annotations = append(pd.Annotations, a)
	}
	if p.at(COLON) {
		p.next()
		p.skipNL()
		f.Type = p.parseType()
	}
	if p.peekPastNL() == ASSIGN {
		p.op()
		f.Init = p.parseExpr()
	}
	pd.BackingField = f
}

// setter parses a setter with a body after set: (value) { ... },
// (v: T) = ... Its parameter's type, which may be omitted, is the
// property's.
func (p *parser) setter(pd *PropDecl, pos Pos, m Modifiers) *FunDecl {
	CheckAccessor(pd, "set", pos, p)
	st := &FunDecl{P: pos, Name: "set", Property: pd.Name}
	st.Visibility = m.Visibility
	st.External, st.ExternalP = m.External, m.ExternalP
	p.expect(LPAREN)
	p.skipNL()
	pm := p.modifiers() // the checker reports those a setter's parameter can't have
	NoContexts(&pm, "value parameters", p)
	name := p.ident()
	param := &Param{P: name.Pos, Name: name.Text, Annotations: pm.Annotations, Vararg: pm.Vararg, Mods: pm.Written,
		Noinline: pm.Noinline, Crossinline: pm.Crossinline}
	if p.at(COLON) {
		p.next()
		param.Type = p.parseType()
	}
	st.Params = []*Param{param}
	p.skipNL()
	if p.at(COMMA) {
		p.next()
		p.skipNL()
	}
	p.expect(RPAREN)
	if p.at(COLON) {
		p.next()
		if t := p.parseType(); t.Name != "Unit" || t.Nullable {
			p.failAt(t.P, "setter return type must be Unit")
		}
	}
	switch p.peekPastNL() {
	case LBRACE:
		p.skipNL()
		st.Body = p.parseBlock()
	case ASSIGN:
		p.op()
		st.ExprBody = p.parseExpr()
	default:
		p.unexpected("setter body")
	}
	return st
}

// parseTypeAlias parses typealias Name<T> = Type, after its modifiers.
func (p *parser) parseTypeAlias(m Modifiers) *TypeAliasDecl {
	d := &TypeAliasDecl{Modifiers: m, P: p.expect(TYPEALIAS).Pos}
	name := p.ident()
	d.Name = name.Text
	ReservedName(name.Text, name.Quoted, false, name.Pos, p)
	if p.at(LT) {
		d.TypeParams = p.parseTypeParams()
	}
	p.expect(ASSIGN)
	p.skipNL()
	d.Type = p.parseType()
	return d
}

// parseClass parses a class, an interface or an object declaration. A
// companion object's name is optional: it is Companion by default.
func (p *parser) parseClass(m Modifiers) *ClassDecl {
	kw := p.next()
	if m.Inline && kw.Kind == CLASS {
		// The deprecated inline class is a value class, which kotlinc
		// annotates @JvmInline.
		InlineClass(&m, kw.Pos)
	}
	if kw.Kind == CLASS {
		EnumAnnotation(&m)
	}
	cd := &ClassDecl{Modifiers: m, P: kw.Pos, Interface: kw.Kind == INTERFACE, Object: kw.Kind == OBJECT}
	defer func() {
		// A class without secondary constructors has a primary one, if
		// only the implicit one without parameters.
		if !cd.HasPrimary && cd.Secondaries() == nil {
			cd.HasPrimary = true
		}
	}()
	if m.Companion && kw.Kind != OBJECT {
		// The modifier checks report companion on a class (WRONG_MODIFIER_TARGET).
		cd.Companion = false
	}
	switch {
	case cd.Companion && !p.at(IDENT):
		cd.Name = "Companion"
	case p.at(LBRACE) || p.at(LPAREN) || p.at(COLON) || p.at(LT):
		// A class or object without its name: FIR keeps it, named
		// <no name provided>.
		p.errorLater(Pos{Line: kw.Pos.Line, Col: kw.Pos.Col + len(kw.Text)}, "Name expected")
		cd.Name = "<no name provided>"
	default:
		// The name can go on the next line: kotlinpoet wraps long ones.
		p.skipNL()
		name := p.ident()
		cd.Name, cd.NameP = name.Text, name.Pos
		ReservedName(name.Text, name.Quoted, false, name.Pos, p)
	}
	if p.at(LT) {
		cd.TypeParams = p.parseTypeParams()
	}
	// The header can go on after a newline, before the primary constructor
	// or the supertypes.
	if p.at(NL) {
		j := p.i
		for p.toks[j].Kind == NL {
			j++
		}
		if k := p.toks[j].Kind; k == LPAREN || k == COLON || p.primaryCtorAt(j) {
			p.i = j
		}
	}
	// The primary constructor's modifiers, as in
	// class A private constructor(...).
	if t := p.tok(); t.Kind == AT || t.Kind == IDENT && t.Text != "where" {
		start := p.i
		p.ctorMods = true
		cd.CtorMods = p.modifiers()
		p.ctorMods = false
		NoContexts(&cd.CtorMods, "primary constructors", p)
		if t := p.tok(); t.Kind == IDENT && t.Text == "constructor" {
			p.next()
			if p.peekPastNL() != LPAREN {
				p.failAt(p.tok().Pos, "expected '(' after 'constructor'")
			}
			p.skipNL()
		} else if p.i > start && p.at(LPAREN) {
			// class A private (x: Int), which kotlinc parses as the
			// primary constructor (MISSING_CONSTRUCTOR_KEYWORD).
			p.errorLater(p.toks[start].Pos, "use the 'constructor' keyword after the modifiers of the primary constructor")
		}
	}
	if p.at(LPAREN) {
		cd.HasPrimary, cd.WrittenPrimary = true, true
		cd.PrimaryP = p.next().Pos
		for !p.at(RPAREN) {
			m := p.modifiers()
			NoContexts(&m, "value parameters", p)
			cp := &CtorParam{Modifiers: m}
			if p.at(VAL) || p.at(VAR) {
				cp.IsProp = true
				cp.Mutable = p.next().Kind == VAR
			}
			pn := p.ident()
			ReservedName(pn.Text, pn.Quoted, false, pn.Pos, p)
			p.expect(COLON)
			cp.P, cp.Name, cp.Type, cp.Param.Vararg = pn.Pos, pn.Text, p.parseType(), m.Vararg
			if !cp.IsProp {
				cp.Param.External, cp.Param.ExternalP = m.External, m.ExternalP
			}
			if p.at(ASSIGN) {
				p.next()
				p.skipNL()
				cp.Default = p.parseExpr()
			}
			cd.CtorParams = append(cd.CtorParams, cp)
			if !p.comma() {
				break
			}
		}
		p.expect(RPAREN)
	}
	if p.peekPastNL() == COLON {
		p.skipNL()
		p.next()
		p.supertypes(cd)
	}
	p.whereClause(cd.TypeParams)
	if p.peekPastNL() != LBRACE {
		return cd
	}
	p.skipNL()
	p.expect(LBRACE)
	if cd.Enum {
		p.enumEntries(cd)
	}
	p.skipSemis()
	for !p.at(RBRACE) && !p.at(EOF) {
		p.decl(func() { p.member(cd) })
		p.skipSemis()
	}
	cd.End = p.expect(RBRACE).Pos
	return cd
}

// objectExpr parses an object expression, object : A(x), I { body }.
func (p *parser) objectExpr() *ObjectExpr {
	kw := p.next()
	cd := &ClassDecl{P: kw.Pos, Anonymous: true, HasPrimary: true}
	if p.peekPastNL() == COLON {
		p.skipNL()
		p.next()
		// The body's brace isn't a trailing lambda.
		saved := p.noTrailing
		p.noTrailing = true
		p.supertypes(cd)
		p.noTrailing = saved
	}
	if p.peekPastNL() == LBRACE {
		p.skipNL()
		p.next()
		p.skipSemis()
		for !p.at(RBRACE) && !p.at(EOF) {
			p.decl(func() { p.member(cd) })
			p.skipSemis()
		}
		cd.End = p.expect(RBRACE).Pos
	}
	p.locals = true
	x := &ObjectExpr{Decl: cd}
	x.P = kw.Pos
	return x
}

// enumEntryEnd reports whether an enum entry's name can be followed by k.
func enumEntryEnd(k Kind) bool {
	switch k {
	case LPAREN, COMMA, SEMI, RBRACE, NL, LBRACE:
		return true
	}
	return false
}

// enumEntries parses the entries at the start of an enum class's body:
// RED, GREEN(0x00ff00), separated by commas, and ended by ';' if members
// follow.
func (p *parser) enumEntries(cd *ClassDecl) {
	for {
		p.skipNL()
		var anns []Annotation
		for p.at(AT) {
			anns = append(anns, p.annotation())
			p.skipNL()
		}
		if t := p.tok(); t.Kind == IDENT && t.Text == "context" && p.toks[p.i+1].Kind == LPAREN {
			j := p.matching(p.i+1) + 1
			for p.toks[j].Kind == NL {
				j++
			}
			if p.toks[j].Kind == IDENT && enumEntryEnd(p.toks[j+1].Kind) {
				p.contextParams()
				p.errorLater(t.Pos, "context parameters on enum entries are unsupported")
				p.skipNL()
			}
		}
		if !p.at(IDENT) && !p.at(IN) {
			break
		}
		// Modifiers on an entry, which takes none: public A. external is
		// deprecated there, where it means nothing.
		j := p.i
		for t := p.toks[j]; (t.Kind == IN || t.Kind == IDENT && (isModifier(t.Text) || isVisibility(t.Text) || t.Text == "out" || t.Text == "reified")) && p.toks[j+1].Kind == IDENT; t = p.toks[j] {
			j++
		}
		var external Pos
		if j > p.i && enumEntryEnd(p.toks[j+1].Kind) {
			for p.i < j {
				if t := p.next(); t.Text != "external" {
					p.errorLater(t.Pos, "modifier '%s' is not applicable to 'enum entry'", t.Text)
				} else if external == (Pos{}) {
					external = t.Pos
				}
			}
		}
		if !enumEntryEnd(p.toks[p.i+1].Kind) {
			return // a member
		}
		name := p.next()
		e := &EnumEntry{P: name.Pos, Name: name.Text, Annotations: anns, External: external}
		id := &Ident{Name: cd.Name}
		id.P = name.Pos
		e.Call = &Call{Fun: id}
		e.Call.P = name.Pos
		if p.at(LPAREN) {
			e.Call = p.parseCall(id, nil).(*Call)
		}
		if p.at(LBRACE) {
			e.Body = p.enumEntryBody(cd, e)
			cd.Members = append(cd.Members, e.Body)
		}
		cd.Entries = append(cd.Entries, e)
		p.skipNL()
		if !p.comma() {
			break
		}
	}
	p.skipNL()
	if p.at(SEMI) {
		p.next()
	}
}

// enumEntryBody parses the body of entry e of enum class cd: the class
// of the entry, a subclass of the enum, whose superclass's constructor
// call is the entry's.
func (p *parser) enumEntryBody(cd *ClassDecl, e *EnumEntry) *ClassDecl {
	body := EnumEntryClass(cd.Name, e)
	p.expect(LBRACE)
	p.skipSemis()
	for !p.at(RBRACE) && !p.at(EOF) {
		p.decl(func() { p.member(body) })
		p.skipSemis()
	}
	body.End = p.expect(RBRACE).Pos
	return body
}

// supertypes parses a class's supertypes, after the ':': B(x), I, J<T>.
func (p *parser) supertypes(cd *ClassDecl) {
	for {
		p.skipNL()
		st := &SuperType{Type: p.parseType()}
		if p.at(LPAREN) {
			st.Call = p.parseCall(TypeExpr(st.Type), st.Type.Args).(*Call)
		}
		j := p.i
		for p.toks[j].Kind == NL {
			j++
		}
		if t := p.toks[j]; t.Kind == IDENT && t.Text == "by" {
			p.i = j // by can go on the next line
			if st.Call != nil {
				p.unexpected("',' or '{'")
			}
			p.next()
			p.skipNL()
			// The class body's brace isn't a trailing lambda.
			saved := p.noTrailing
			p.noTrailing = true
			st.Delegate = p.parseExpr()
			p.noTrailing = saved
		}
		cd.Supers = append(cd.Supers, st)
		j = p.i
		for p.toks[j].Kind == NL {
			j++
		}
		if p.toks[j].Kind != COMMA {
			return
		}
		p.i = j + 1
	}
}

// member parses a class member.
func (p *parser) member(cd *ClassDecl) {
	if t := p.tok(); t.Kind == IDENT && t.Text == "companion" && p.peekAfterNL(p.i+1) == LBRACE {
		// A companion block, as kotlinc's parser: companion written first
		// and followed by a brace.
		p.next()
		p.skipNL()
		p.expect(LBRACE)
		body := &ClassDecl{BlockBody: true}
		p.skipSemis()
		for !p.at(RBRACE) && !p.at(EOF) {
			p.decl(func() { p.member(body) })
			p.skipSemis()
		}
		end := p.expect(RBRACE).Pos
		cd.Members = append(cd.Members, &CompanionBlock{P: t.Pos, End: end, Members: body.Members,
			Dangling: body.Dangling, DanglingContexts: body.DanglingContexts})
		return
	}
	m := p.modifiers()
	ParamOnly(m, p)
	kw := p.tok().Kind
	switch t := p.tok(); t.Kind {
	case FUN:
		if p.toks[p.i+1].Kind == INTERFACE {
			NoContexts(&m, "classes", p)
			cd.Members = append(cd.Members, p.funInterface(m))
			break
		}
		fd := p.parseFun()
		fd.Modifiers, fd.End = m, p.toks[p.i-1].Pos
		cd.Members = append(cd.Members, fd)
	case VAL, VAR:
		pd := p.parseProp(m)
		cd.Members = append(cd.Members, DelegatedProp(pd, !cd.BlockBody, cd.Members)...)
	case CLASS, INTERFACE, OBJECT:
		NoContexts(&m, "classes", p)
		cd.Members = append(cd.Members, p.parseClass(m))
	case TYPEALIAS:
		NoContexts(&m, "type aliases", p)
		cd.Members = append(cd.Members, p.parseTypeAlias(m))
	case IDENT:
		if t.Text == "constructor" && p.toks[p.i+1].Kind == LPAREN {
			NoContexts(&m, "constructors", p)
			cd.Members = append(cd.Members, p.secondaryCtor(m))
			break
		}
		if t.Text == "init" && p.peekAfterNL(p.i+1) == LBRACE {
			// init is a soft keyword: elsewhere, it is a name.
			NoContexts(&m, "initializers", p)
			NoInitModifiers(m, p)
			p.next()
			p.skipNL()
			cd.Members = append(cd.Members, &InitBlock{P: t.Pos, Body: p.parseBlock(), Annotations: m.Annotations})
			break
		}
		p.danglingContexts(m)
		p.unexpected("member declaration")
	default:
		p.danglingContexts(m)
		p.unexpected("member declaration")
	}
	p.endOfDecl(kw)
}

// primaryCtorAt reports whether the tokens at j start a primary
// constructor with modifiers or annotations: private constructor(...).
func (p *parser) primaryCtorAt(j int) bool {
	for {
		switch t := p.toks[j]; {
		case t.Kind == IDENT && t.Text == "constructor":
			return true
		case t.Kind == IDENT && (t.Text == "private" || t.Text == "public" || t.Text == "internal" || t.Text == "protected" || t.Text == "actual"):
			j++
		case t.Kind == AT:
			j = p.annotationEnd(j)
			for p.toks[j].Kind == NL {
				j++
			}
		default:
			return false
		}
	}
}

// annotation parses an annotation: @Name, @a.b.Name(args), @file:Name(args)
// or @[A B]. The arguments are kept as text: kc reads only a few
// annotations, whose arguments are literals or names. An annotation in
// brackets has an empty Name.
func (p *parser) annotation() Annotation {
	var a Annotation
	a.P = p.expect(AT).Pos
	if p.at(IDENT) && p.toks[p.i+1].Kind == COLON {
		a.Target = p.next().Text
		p.next()
	}
	if p.at(LBRACK) {
		p.i = p.matching(p.i) + 1
		return a
	}
	if prev := p.toks[p.i-1]; p.tok().Pos != (Pos{prev.Pos.Line, prev.Pos.Col + 1}) {
		// An entry of a list, @[A B], which the lexer made @A @B: the
		// annotation is at its name.
		a.P = p.tok().Pos
	}
	last := p.ident()
	a.Name = last.Text
	for p.at(DOT) {
		p.next()
		last = p.ident()
		a.Name += "." + last.Text
	}
	if a.Name == "_" && !last.Quoted {
		// @_, which kotlinc's raw FIR makes a placeholder projection
		// as it does _ in a type.
		a.Placeholder = true
	} else if strings.Trim(last.Text, "_") == "" && !last.Quoted {
		p.errorLater(last.Pos, "names _, __, ___, ..., can be used only in back-ticks (`_`, `__`, `___`, ...)")
	}
	if p.at(LT) {
		a.TypeArgs = p.parseTypeArgs()
		last = p.toks[p.i-1]
	}
	// As kotlinc parses them, parentheses after the name are its
	// arguments, after a space or a line break too: @A (x) fun f(), and
	// @A (x) foo() is @A(x) on foo(). Not those whose first token is val
	// or var, a constructor's parameters. On a type, those after a space
	// are its arguments on the same line, unless an arrow follows, which
	// makes them a function type's parameters, or they aren't arguments,
	// as a parenthesized function type: @A () @A () -> Unit is @A() on
	// @A () -> Unit, and @A (() -> Unit) is @A on (() -> Unit).
	if p.typeAnnotation {
		if t := p.tok(); t.Kind == LPAREN && t.Pos.Line == last.Pos.Line && (t.Pos.Col == last.Pos.Col+utf8.RuneCountInString(last.Text) || p.declAfter(p.matching(p.i)+1) ||
			p.toks[p.matching(p.i)+1].Kind != ARROW && !p.arrowIn(p.i)) {
			end := p.matching(p.i)
			a.Args = p.annotationArgs(p.i+1, end)
			p.i = end + 1
		}
	} else if j := p.pastNL(p.i); p.toks[j].Kind == LPAREN && !p.valVar(p.pastNL(j+1)) {
		p.i = j
		end := p.matching(p.i)
		a.Args = p.annotationArgs(p.i+1, end)
		p.i = end + 1
	}
	p.introducedAt = p.introducedAt || a.Is("IntroducedAt")
	inv, sh, dsl := Suppressions(&a)
	p.suppressInvisible = p.suppressInvisible || inv
	p.suppressShadowed = p.suppressShadowed || sh
	p.suppressDSL = p.suppressDSL || dsl
	return a
}

// arrowIn reports whether the parentheses that open at i hold an arrow
// outside other brackets, which no argument list does: (() -> Unit).
func (p *parser) arrowIn(i int) bool {
	end, depth := p.matching(i), 0
	for j := i + 1; j < end; j++ {
		switch p.toks[j].Kind {
		case LPAREN, LBRACK, LBRACE:
			depth++
		case RPAREN, RBRACK, RBRACE:
			depth--
		case ARROW:
			if depth == 0 {
				return true
			}
		}
	}
	return false
}

// declAfter reports whether the token at i, after an annotation, starts
// a declaration other than a local variable's: its modifiers,
// annotations or keyword, on this line or the next.
func (p *parser) declAfter(i int) bool {
	for p.toks[i].Kind == NL {
		i++
	}
	switch t := p.toks[i]; t.Kind {
	case FUN, CLASS, INTERFACE, OBJECT, TYPEALIAS, AT:
		return true
	case IDENT:
		return isModifier(t.Text) && p.toks[i+1].Kind == IDENT || t.Text == "constructor" && p.toks[i+1].Kind == LPAREN
	}
	return false
}

// annotationArgs splits the tokens from i to end, an annotation's
// arguments, at the commas between them.
func (p *parser) annotationArgs(i, end int) []AnnotationArg {
	var args []AnnotationArg
	for i < end {
		for p.toks[i].Kind == NL {
			i++
		}
		if i >= end {
			break
		}
		var arg AnnotationArg
		if p.toks[i].Kind == IDENT && p.toks[i+1].Kind == ASSIGN {
			arg.Name = p.toks[i].Text
			i += 2
		}
		start := i
		for i < end && p.toks[i].Kind != COMMA {
			switch p.toks[i].Kind {
			case LPAREN, LBRACK, LBRACE:
				i = p.matching(i)
			case LT:
				i = p.typeArgsEnd(i) // A<B, C>(x): its commas aren't the arguments'
			}
			i++
		}
		arg.Toks = AnnotationArgToks(p.toks[start:i])
		if len(arg.Toks) == 1 && arg.Toks[0].Kind == IDENT {
			arg.Imported = p.importAliases[arg.Toks[0].Text]
		}
		if !p.badAnnotationArg {
			// Parsed now only to see that it parses: the checker parses
			// it again, and may not for an annotation it doesn't check.
			_, _, err := ParseAnnotationArg(p.file, &arg)
			p.badAnnotationArg = err != nil || len(arg.Toks) == 0
		}
		args = append(args, arg)
		i++ // the comma
	}
	return args
}

// typeArgsEnd returns the index of the > that closes the type arguments of
// a call at the < at token i, or i if they aren't (see typeArgsAhead).
func (p *parser) typeArgsEnd(i int) int {
	saved := p.i
	p.i = i
	ahead := p.typeArgsAhead()
	p.i = saved
	if !ahead {
		return i
	}
	for j, depth := i, 0; ; j++ {
		switch p.toks[j].Kind {
		case LT:
			depth++
		case GT:
			if depth--; depth == 0 {
				return j
			}
		}
	}
}

// AnnotationArgToks returns the tokens of an annotation's argument that
// ParseAnnotationArg parses, toks without EOF. In the argument's
// parentheses the lexer keeps only the newlines in the body of a lambda
// or an anonymous function, which end its statements, as in
// @A({ val x = 1
// x }).
func AnnotationArgToks(toks []Token) []Token {
	var out []Token
	for _, t := range toks {
		if t.Kind != EOF {
			out = append(out, t)
		}
	}
	return out
}

// AnnotationAsArgMsg is the message of ANNOTATION_USED_AS_ANNOTATION_ARGUMENT.
const AnnotationAsArgMsg = "annotations cannot be used as annotation arguments"

// ParseAnnotationArg parses an annotation's argument: an expression, or
// an array literal [a, b], whose elements it returns with array set. Its
// error is a syntax error, or an anonymous function's name
// (ANONYMOUS_FUNCTION_WITH_NAME, in Error.Name).
func ParseAnnotationArg(path string, arg *AnnotationArg) (elems []Expr, array bool, err *Error) {
	elems, array, _, err, _ = ParseAnnotatedArg(path, arg)
	return elems, array, err
}

// ParseAnnotatedArg is ParseAnnotationArg that also returns the
// annotations of the expressions in the argument, as File.Annotated:
// @Target(@A AnnotationTarget.FIELD), and, with a syntax error, the
// errors kotlinc reports besides it: an annotation written as the
// argument, or an element of it, @A(@B()), whose expression is missing
// (ANNOTATION_USED_AS_ANNOTATION_ARGUMENT, as kotlinc's
// FirAnnotationExpressionChecker reports it).
func ParseAnnotatedArg(path string, arg *AnnotationArg) (elems []Expr, array bool, annotated map[any][]Annotation, err *Error, also []*Error) {
	return parseAnnotatedArg(&File{Path: path}, false, arg)
}

// ParseFileAnnotatedArg is ParseAnnotatedArg of an annotation of file f,
// in which it records the names of the argument written with type
// arguments but without a call, @Target(FIELD<Int>) (File.PropTypeArgs,
// File.QualifierTypeArgs), which kotlinc's grammar has and reports in
// later phases.
func ParseFileAnnotatedArg(f *File, arg *AnnotationArg) (elems []Expr, array bool, annotated map[any][]Annotation, err *Error, also []*Error) {
	return parseAnnotatedArg(f, true, arg)
}

func parseAnnotatedArg(f *File, typed bool, arg *AnnotationArg) (elems []Expr, array bool, annotated map[any][]Annotation, err *Error, also []*Error) {
	path := f.Path
	if arg.X != nil {
		return []Expr{arg.X}, false, nil, nil, nil
	}
	toks := arg.Toks
	if len(toks) == 0 {
		return nil, false, nil, nil, nil
	}
	end := Token{Kind: EOF, Pos: toks[len(toks)-1].Pos}
	p := &parser{file: path, toks: append(slices.Clone(toks), end), annotationArg: true}
	if typed {
		p.typed = f
	}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(bailout); !ok {
				panic(r)
			}
			elems, annotated, err = nil, nil, p.err
			for _, e := range p.later {
				if e.Msg == AnnotationAsArgMsg {
					also = append(also, e)
				}
			}
		}
	}()
	if p.at(LBRACK) && p.wholeArg(p.matching(p.i)) {
		array = true
		p.next()
		for !p.at(RBRACK) {
			elems = append(elems, p.parseExpr())
			if !p.comma() {
				break
			}
		}
		p.expect(RBRACK)
	} else if p.at(STAR) {
		// *arrayOf(a, b), a vararg parameter's elements
		pos := p.next().Pos
		sp := &Spread{X: p.parseExpr()}
		sp.P = pos
		elems = []Expr{sp}
	} else {
		elems = []Expr{p.parseExpr()}
	}
	if !p.at(EOF) {
		p.unexpected("the end of the argument")
	}
	for _, e := range p.later {
		// fun f() = 1, which kotlinc's grammar accepts and its raw FIR
		// builder reports, leaving the argument out (its elements are
		// returned all the same, whose bodies kotlinc still checks).
		// The checker reports the others with the argument.
		if e.Name == "ANONYMOUS_FUNCTION_WITH_NAME" {
			return elems, false, nil, e, nil
		}
	}
	return elems, array, p.annotated, nil, nil
}

// wholeArg reports whether the bracket that closes at j ends an
// annotation's argument: [a, b] is an array literal, [a] == [b] an
// expression of array literals. An unclosed one is an array literal too.
func (p *parser) wholeArg(j int) bool {
	return j+1 >= len(p.toks) || p.toks[j].Kind == EOF || p.toks[j+1].Kind == EOF
}

// annotationEnd returns the index of the token after the annotation at j,
// without reading it.
func (p *parser) annotationEnd(j int) int {
	saved := p.i
	defer func() { p.i = saved }()
	p.i = j
	p.annotation()
	return p.i
}

// matching returns the index of the token that closes the bracket at j.
func (p *parser) matching(j int) int {
	open := p.toks[j].Kind
	close := map[Kind]Kind{LPAREN: RPAREN, LBRACK: RBRACK, LBRACE: RBRACE}[open]
	depth := 0
	for ; p.toks[j].Kind != EOF; j++ {
		switch p.toks[j].Kind {
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	p.failAt(p.toks[j].Pos, "expected '%s'", close)
	return j
}

func (p *parser) parseBlock() *Block {
	b := &Block{P: p.expect(LBRACE).Pos}
	p.parseStmts(b)
	return b
}

// parseStmts parses the statements of block b, a lambda's too, and the }
// that ends it.
func (p *parser) parseStmts(b *Block) {
	p.skipSemis()
	for !p.at(RBRACE) {
		st := p.parseStmt()
		b.Stmts = append(b.Stmts, st)
		p.endOfStatement()
		if lf, ok := st.(*LocalFun); ok && lf.Decl.ExprBody != nil && p.peekPastNL() == SEMI {
			// As in Kotlin's grammar, a function with an expression body
			// takes the ';' after it, also on the next line, so what
			// follows on the ';''s line can only be another ';' or end
			// the block: fun a() = 1; println(a()) is an error.
			p.skipNL()
			p.next()
			switch p.tok().Kind {
			case SEMI, NL, RBRACE, EOF:
			default:
				p.failAt(p.tok().Pos, "Unexpected tokens (use ';' to separate expressions on the same line)")
			}
		}
		p.skipSemis()
	}
	b.End = p.next().Pos
}

// parseBody parses a control structure body: a block or a single statement.
func (p *parser) parseBody() *Block {
	pos := p.tok().Pos
	if p.at(SEMI) {
		return &Block{P: pos} // an empty body: while (f());
	}
	p.skipNL()
	pos = p.tok().Pos
	// A brace that starts with lambda parameters is a lambda, as in
	// else { x -> x }: Kotlin prefers a block only without them. So is an
	// annotated one, -> @Suppress("x") { ... }, whose annotations are
	// dropped but those with use-site targets, which the checker reports
	// (see UseSiteAnnotations).
	start := p.i
	var as []Annotation
	for p.at(AT) {
		as = append(as, p.annotation())
		p.skipNL()
	}
	if p.at(LBRACE) && !p.lambdaParamsAt(p.i+1) {
		b := p.parseBlock()
		p.annotate(b, UseSiteAnnotations(as))
		return b
	}
	if len(as) == 0 && p.at(LABEL) && p.toks[p.i+1].Kind == LBRACE && !p.lambdaParamsAt(p.i+2) {
		// while (c) a@ { ... }: a labeled block, as kotlinc's grammar
		// reads it (see lower's bodyOf), not a lambda that is never
		// invoked. Its label names no loop or function, so a jump to it
		// is an error.
		p.next()
		return p.parseBlock()
	}
	p.i = start
	return &Block{P: pos, Stmts: []Stmt{p.parseStmt()}}
}

func (p *parser) parseStmt() Stmt {
	// A local class keeps its annotations, and a local function its, as
	// declarations do; those of other statements are recorded for the
	// checker (see File.Annotated). Codegen looks at a lambda's for
	// Compose's.
	var as []Annotation
	for p.at(AT) {
		as = append(as, p.annotation())
		p.skipNL()
	}
	s := p.parseStmtAfterAnnotations()
	switch s := s.(type) {
	case *LocalClass:
		s.Annotations = append(as, s.Annotations...)
	case *LocalFun:
		s.Decl.Annotations = append(as, s.Decl.Annotations...)
	case *LocalTypeAlias:
		s.Decl.Annotations = append(as, s.Decl.Annotations...)
	case *ExprStmt:
		if l, ok := s.X.(*Lambda); ok {
			for _, a := range as {
				AnnotateLambda(l, a)
			}
		}
		p.annotate(s.X, as)
	default:
		p.annotate(s, as)
	}
	return s
}

func (p *parser) parseStmtAfterAnnotations() Stmt {
	switch t := p.tok(); t.Kind {
	case VAL, VAR:
		p.next()
		if p.at(LPAREN) || p.at(LBRACK) {
			// val (a, b) = e, or val [a, b] = e
			d := &Destructure{P: t.Pos, Mutable: t.Kind == VAR}
			d.Names, d.Types, d.Annotations, d.Form = p.destructuringEntries(false)
			d.NamesP = p.destructPos
			if d.Form != nil && d.Form.Full {
				p.unexpected("name") // val (val a) = e
			}
			p.expect(ASSIGN)
			p.skipNL()
			d.Init = p.parseExpr()
			return d
		}
		var tps []*TypeParam
		if lt := p.tok(); lt.Kind == LT {
			tps = p.parseTypeParams()
			p.errorLater(lt.Pos, LocalTypeParamsMsg)
		}
		name := p.ident()
		ReservedName(name.Text, name.Quoted, true, name.Pos, p)
		vs := &VarStmt{P: t.Pos, NameP: name.Pos, Name: name.Text, Mutable: t.Kind == VAR, TypeParams: tps}
		vs.Unnamed = name.Kind == IDENT && name.Text == "_" && !name.Quoted
		if p.at(COLON) {
			p.next()
			p.skipNL()
			vs.Type = p.parseType()
		}
		if t := p.tok(); t.Kind == IDENT && t.Text == "by" {
			vs.ByP = t.Pos
			p.next()
			p.skipNL()
			vs.Delegate = p.parseExpr()
			return vs
		}
		if !p.at(ASSIGN) {
			// Assigned later: the checker checks that it is before it is
			// read.
			if vs.Type == nil {
				p.errorLater(name.Pos, "this variable must either have an explicit type or be initialized")
				vs.Type = &TypeRef{P: name.Pos, Known: &types.InvalidType}
			}
			return vs
		}
		vs.EqP = p.next().Pos
		p.skipNL()
		vs.Init = p.parseExpr()
		return vs
	case LPAREN, LBRACK:
		if k := p.peekAfterNL(p.i + 1); k != VAL && k != VAR {
			break
		}
		// (val a, var b = p) = e, or [val a, var b] = e
		d := &Destructure{P: t.Pos}
		d.Names, d.Types, d.Annotations, d.Form = p.destructuringEntries(false)
		d.NamesP = p.destructPos
		p.expect(ASSIGN)
		p.skipNL()
		d.Init = p.parseExpr()
		return d
	case FOR:
		p.next()
		p.expect(LPAREN)
		f := &For{P: t.Pos}
		for p.at(AT) {
			f.Annotations = append(f.Annotations, p.annotation()) // for (@A i in r)
			p.skipNL()
		}
		if t := p.tok(); t.Kind == VAL || t.Kind == VAR {
			// for (val i in r): kotlinc parses on and reports it
			// (VAL_OR_VAR_ON_LOOP_PARAMETER).
			p.next()
			ValOnParam(t.Kind.String(), "loop", t.Pos, p)
		}
		if p.at(LPAREN) || p.at(LBRACK) {
			f.Names, f.Types, f.Entries, f.Form = p.destructuringEntries(true) // for ((k, v) in m)
			f.NamesP = p.destructPos
		} else {
			name := p.ident()
			f.Var, f.VarP, f.Unnamed = name.Text, name.Pos, name.Text == "_" && !name.Quoted
			if p.at(COLON) {
				p.next()
				f.Type = p.parseType()
			}
		}
		p.expect(IN)
		f.Range = p.parseExpr()
		p.expect(RPAREN)
		f.Body = p.parseBody()
		return f
	case WHILE:
		p.next()
		p.expect(LPAREN)
		cond := p.parseExpr()
		p.expect(RPAREN)
		return &While{P: t.Pos, Cond: cond, Body: p.parseBody()}
	case DO:
		p.next()
		body := &Block{P: p.tok().Pos} // do while (f()) has no body
		if !p.at(WHILE) {
			body = p.parseBody()
		}
		p.skipNL()
		p.expect(WHILE)
		p.expect(LPAREN)
		cond := p.parseExpr()
		p.expect(RPAREN)
		return &While{P: t.Pos, Do: true, Cond: cond, Body: body}
	case LABEL:
		// loop@ for, loop@ while, loop@ do, also with the loop on the
		// next line.
		switch p.peekAfterNL(p.i + 1) {
		case LABEL:
			// l1@ l2@ for (...): the innermost label is the loop's, and
			// the others, which K2 doesn't report on a for loop, label
			// nothing: break@l1 doesn't denote a loop.
			if p.labelsBeforeFor(p.i + 1) {
				p.next()
				p.skipNL()
				st := p.parseStmt()
				if f, ok := st.(*For); ok {
					f.OuterLabelP = t.Pos
				}
				p.deadLabel(st, t.Text)
				return st
			}
		case FOR, WHILE, DO:
			p.next()
			p.skipNL()
			switch s := p.parseStmt().(type) {
			case *For:
				s.Label = t.Text
				return s
			case *While:
				s.Label = t.Text
				return s
			}
		case VAL, VAR:
			// A label on a declaration has no effect: L@ val x = e.
			p.next()
			p.skipNL()
			st := p.parseStmt()
			p.deadLabel(st, t.Text)
			return st
		case FUN:
			// A labeled local function, L@ fun f() { ... }, whose body can
			// return@L, as return@f.
			j := p.i + 1
			for p.toks[j].Kind == NL {
				j++
			}
			if k := p.toks[j+1].Kind; (k == IDENT || k == LT) && !p.anonFunAt(j) {
				p.i = j
				lf := p.localFun(Modifiers{})
				relabel(lf.Decl, strings.TrimSuffix(t.Text, "@"))
				return lf
			}
		}
	case FUN:
		if k := p.toks[p.i+1].Kind; (k == IDENT || k == LT) && !p.anonFunAt(p.i) {
			return p.localFun(Modifiers{})
		} else if k == INTERFACE {
			return p.localClass(Modifiers{})
		}
	case IDENT:
		if t.Text == "context" && p.contextDecl() {
			return p.localFun(p.modifiers())
		}
		// Modifiers of a local function: infix fun, private fun.
		j := p.i
		for p.toks[j].Kind == IDENT && isModifier(p.toks[j].Text) {
			j++
		}
		if j > p.i {
			switch p.toks[j].Kind {
			case FUN:
				if p.toks[j+1].Kind == INTERFACE {
					return p.localClass(p.modifiers())
				}
				if p.anonFunAt(j) {
					break // an anonymous function's: tailrec fun () {}
				}
				return p.localFun(p.modifiers())
			case CLASS, INTERFACE, OBJECT:
				// data class, open class, ... in a block.
				return p.localClass(p.modifiers())
			case TYPEALIAS:
				// companion typealias, which the checker reports.
				return &LocalTypeAlias{Decl: p.parseTypeAlias(p.modifiers())}
			case VAL, VAR:
				// lateinit var x: T, or annotations and modifiers that
				// mean nothing on locals.
				m := p.modifiers()
				s := p.parseStmt()
				if vs, ok := s.(*VarStmt); ok {
					vs.Lateinit, vs.LateinitP = m.Lateinit, t.Pos
					vs.Mods = m.Written
				}
				p.annotate(s, m.Annotations)
				return s
			}
		}
	case CLASS, INTERFACE:
		return p.localClass(Modifiers{})
	case TYPEALIAS:
		// A local typealias, which the checker reports without
		// LocalTypeAliases.
		return &LocalTypeAlias{Decl: p.parseTypeAlias(Modifiers{})}
	case OBJECT:
		if p.toks[p.i+1].Kind == IDENT {
			p.failAt(t.Pos, "named object '%s' cannot be local: use an anonymous object instead", p.toks[p.i+1].Text)
		}
	}
	x := p.parseExpr()
	switch k := p.tok().Kind; k {
	case ASSIGN, PLUS_EQ, MINUS_EQ, STAR_EQ, SLASH_EQ, PERCENT_EQ:
		pos := p.next().Pos
		p.skipNL()
		return &Assign{P: pos, Op: k, Target: x, Value: p.parseExpr()}
	}
	return &ExprStmt{X: x}
}

// Expressions, from lowest to highest precedence.

func (p *parser) parseExpr() Expr { return p.parseBinary(1) }

func (p *parser) binary(op Token, x, y Expr) Expr {
	b := &Binary{Op: op.Kind, X: x, Y: y}
	b.P = op.Pos
	return b
}

// binaryLevels are the precedences of the binary operators, from 1 for ||
// to 10 for *, / and %, by kind; 0 for any other kind. An IDENT is an
// infix call, a name b, or until, downTo or step.
var binaryLevels = func() (t [256]int8) {
	for i, ks := range [][]Kind{
		{OR}, {AND}, {EQ, NE, EQ_EQ_EQ, NOT_EQ_EQ}, {LT, GT, LE, GE}, {IN, NOT_IN, IS, NOT_IS},
		{ELVIS}, {IDENT}, {RANGE, RANGE_LT}, {PLUS, MINUS}, {STAR, SLASH, PERCENT},
	} {
		for _, k := range ks {
			t[k] = int8(i + 1)
		}
	}
	return t
}()

// parseBinary parses the operands of the binary operators of precedence
// min and above (see binaryLevels), and those operators, by precedence
// climbing. Only ||, && and ?: can start a line.
func (p *parser) parseBinary(min int8) Expr {
	x := p.parseAs()
	for {
		k := p.tok().Kind
		if k == NL {
			if k = p.peekPastNL(); k != OR && k != AND && k != ELVIS {
				return x
			}
		}
		lv := binaryLevels[k]
		if lv < min {
			return x
		}
		op := p.op()
		switch {
		case k == IS || k == NOT_IS:
			is := &Is{X: x, Ref: p.parseTypeWithoutIntersection(), Not: k == NOT_IS}
			is.P = op.Pos
			x = is
		case k == IDENT && rangeWords[op.Text] == 0:
			m := &Member{X: x, Name: op.Text}
			m.P = op.Pos
			lambda := p.at(LBRACE) || p.at(AT) || p.at(LABEL) || p.at(FUN)
			c := &Call{Fun: m, Args: []Expr{p.parseBinary(lv + 1)}, Infix: true}
			_, ok := c.Args[0].(*Lambda)
			c.P, c.ModifierForm = op.Pos, lambda && ok
			LabelLambdas(c)
			x = c
		default:
			if k == IDENT {
				op.Kind = rangeWords[op.Text]
			}
			x = p.binary(op, x, p.parseBinary(lv+1))
		}
	}
}

// rangeWords are the infix functions that are operators.
var rangeWords = map[string]Kind{"until": UNTIL, "downTo": DOWN_TO, "step": STEP}

// parseAs parses x as T and x as? T. A newline may come before as.
func (p *parser) parseAs() Expr {
	x := p.parsePrefix()
	for k := p.peekPastNL(); k == AS || k == AS_SAFE; k = p.peekPastNL() {
		op := p.op()
		as := &As{X: x, Ref: p.parseTypeWithoutIntersection(), Safe: op.Kind == AS_SAFE}
		as.P = op.Pos
		x = as
	}
	return x
}

func (p *parser) parsePrefix() Expr {
	switch t := p.tok(); t.Kind {
	case MINUS, PLUS, NOT:
		op := p.next()
		x := p.parsePrefix()
		if lit, ok := x.(*IntLit); ok && op.Kind == MINUS && p.toks[p.i-1].Kind == INT && NegateLiteral(lit, p.toks[p.i-1].Text, op.Pos) {
			return lit
		}
		u := &Unary{Op: op.Kind, X: x}
		u.P = op.Pos
		return u
	case NOT_NULL:
		// !!x before an operand is two prefix nots.
		op := p.next()
		inner := &Unary{Op: NOT, X: p.parsePrefix()}
		inner.P = Pos{op.Pos.Line, op.Pos.Col + 1}
		u := &Unary{Op: NOT, X: inner}
		u.P = op.Pos
		return u
	case INC, DEC:
		op := p.next()
		u := &Unary{Op: op.Kind, X: p.parsePrefix(), Prefix: true}
		u.P = op.Pos
		return u
	}
	return p.parsePostfix()
}

func (p *parser) parsePostfix() Expr {
	var paren Expr // the primary expression, if it is in parentheses
	inParens := p.at(LPAREN)
	x := p.parsePrimary()
	if inParens {
		paren = x
	}
	nlLambda := false // the brace is on a new line, after the call
	for {
		nl := nlLambda
		nlLambda = false
		switch t := p.tok(); t.Kind {
		case LPAREN:
			x = p.parseCall(x, nil)
		case LT:
			switch x.(type) {
			case *Ident, *Member:
				if name, ok := dottedName(x); ok && p.classRefAhead() {
					// List<*>::class: the type arguments of a class name,
					// and Outer<A>.Inner<B>::foo, an inner class's.
					ref := &TypeRef{P: x.Pos(), Name: name, Parts: dottedParts(x), ArgsP: p.tok().Pos}
					ref.Args = p.parseTypeArgs()
					ref = p.innerTypeChain(ref)
					for p.at(QUEST) {
						p.next()
						ref.Nullable = true
					}
					x = p.parseColonColon(x, ref)
					continue
				}
				if p.typeArgsAhead() {
					x = p.parseCall(x, p.parseTypeArgs())
					continue
				}
				if p.typed != nil && p.typeArgsWithoutCall() {
					p.typeArgsOnly(x)
					continue
				}
				if p.toks[p.i+1].Kind == LPAREN && p.gtInParens(p.i+1) {
					p.ltParen = true
				}
			default:
				// f()<T>() and "a"<T>(): an invoke operator's type
				// arguments, on the value of any other expression.
				if p.typeArgsAhead() {
					x = p.parseCall(x, p.parseTypeArgs())
					continue
				}
			}
			return x
		case NL:
			switch k := p.peekPastNL(); {
			case k == DOT || k == SAFE_DOT || k == ERROR_DOT:
			case k == LBRACE && !p.noTrailing && trailableAfterNL(x):
				// As with kotlinc, a lambda on the next line after a
				// call's arguments is a trailing lambda: Kotlin has no
				// blocks as statements.
				nlLambda = true
			default:
				return x
			}
			p.skipNL()
			continue
		case DOT, SAFE_DOT, ERROR_DOT:
			op := p.next()
			p.skipNL()
			if (op.Kind == DOT || op.Kind == SAFE_DOT) && p.at(LPAREN) {
				// r.(f)(args) calls an extension function value with
				// receiver r: it is (f)(r, args), and like kotlinc it
				// evaluates f before r. r?.(f)(args) does so only if r
				// isn't null, after r (see Call.Safe).
				fn := p.parsePrimary()
				if !p.at(LPAREN) && !p.at(LBRACE) {
					p.expect(LPAREN)
				}
				c := p.parseCall(fn, nil).(*Call)
				c.Args = append([]Expr{x}, c.Args...)
				c.Recv = true
				if op.Kind == SAFE_DOT {
					c.Safe, c.SafeDot = true, op.Pos
				}
				if c.Names != nil {
					c.Names = append([]string{""}, c.Names...)
				}
				x = c
				continue
			}
			name := p.underscoreRef(p.ident())
			m := &Member{X: x, Name: name.Text, Safe: op.Kind == SAFE_DOT, ErrorSafe: op.Kind == ERROR_DOT, Written: true, Dot: op.Pos}
			m.P = name.Pos
			x = m
		case LBRACK:
			p.next()
			ix := &Index{X: x}
			ix.P = t.Pos
			for {
				p.skipNL()
				ix.Args = append(ix.Args, p.parseExpr())
				p.skipNL()
				if !p.comma() {
					break
				}
				if p.peekPastNL() == RBRACK {
					p.skipNL() // a trailing comma
					break
				}
			}
			p.expect(RBRACK)
			x = ix
		case COLON_COLON:
			x = p.parseColonColon(x, nil)
		case QUEST:
			// A callable reference on a nullable type: String?::plus.
			// The ? can repeat: String??::plus.
			name, ok := dottedName(x)
			j := p.i
			for p.toks[j].Kind == QUEST {
				j++
			}
			if !ok || p.toks[j].Kind != COLON_COLON {
				return x
			}
			p.i = j
			x = p.parseColonColon(x, &TypeRef{P: x.Pos(), Name: name, Nullable: true})
		case NOT_NULL:
			p.next()
			n := &NotNull{X: x}
			n.P = t.Pos
			x = n
		case INC, DEC:
			p.next()
			u := &Unary{Op: t.Kind, X: x}
			u.P = t.Pos
			x = u
		case LBRACE, LABEL, AT:
			// A brace after a call or name is a trailing lambda, which may
			// have a label, and annotations before them.
			if p.noTrailing || t.Kind == LABEL && !p.lambdaAfter(p.i) {
				return x
			}
			// After an expression in parentheses, (a to b) { ... }, the
			// lambda is passed to its value's invoke.
			if x != paren && !trailable(x) {
				return x
			}
			fn, ok := x.(*Call)
			ok = ok && x != paren
			start := p.i
			var as []Annotation
			for p.at(AT) {
				as = append(as, p.annotation())
			}
			if !p.at(LBRACE) && (!p.at(LABEL) || !p.lambdaAfter(p.i)) {
				p.i = start
				return x
			}
			l := p.trailingLambda()
			for _, a := range as {
				AnnotateLambda(l, a)
			}
			p.annotate(l, as)
			if !ok {
				fn = &Call{Fun: x, ModifierForm: true}
				fn.P = t.Pos
				x = fn
			}
			fn.Args = append(fn.Args, l)
			fn.trailing = true
			fn.TrailingNL = nl && ok
			LabelLambdas(fn)
		default:
			return x
		}
	}
}

// suspendLambdaAfter reports whether the tokens from j, after a
// suspend, are its lambda on the same line, which may have annotations
// and a label.
func (p *parser) suspendLambdaAfter(j int) bool {
	switch p.toks[j].Kind {
	case LBRACE:
		return true
	case AT, LABEL:
		return p.lambdaAfter(j)
	}
	return false
}

// lambdaAfter reports whether the tokens from j are a lambda with
// annotations or a label before it, which may be on the next line:
// @Ann @[Ann] label@ { x -> x }.
func (p *parser) lambdaAfter(j int) bool {
	for p.toks[j].Kind == AT {
		j++
		if p.toks[j].Kind == IDENT && p.toks[j+1].Kind == COLON {
			j += 2
		}
		if p.toks[j].Kind == LBRACK {
			j = p.matching(j) + 1
			continue
		}
		if p.toks[j].Kind != IDENT {
			return false
		}
		for j++; p.toks[j].Kind == DOT && p.toks[j+1].Kind == IDENT; j += 2 {
		}
		if p.toks[j].Kind == LPAREN {
			j = p.matching(j) + 1
		}
	}
	if p.toks[j].Kind == LABEL {
		j++
		for p.toks[j].Kind == NL {
			j++
		}
	}
	return p.toks[j].Kind == LBRACE
}

// trailingLambda parses a trailing lambda, with its label if it has one.
func (p *parser) trailingLambda() *Lambda {
	if t := p.tok(); t.Kind == LABEL {
		p.next()
		p.skipNL() // label@ NL { ... }
		l := p.parseLambda()
		l.Label = t.Text
		return l
	}
	return p.parseLambda()
}

func (p *parser) parseCall(fn Expr, targs []*TypeArg) Expr {
	c := &Call{Fun: fn, TypeArgs: targs}
	if targs != nil && p.at(NL) && p.peekPastNL() == LBRACE {
		p.skipNL() // f<T>\n{ ... }
	}
	if p.at(LBRACE) || targs != nil && (p.at(LABEL) || p.at(AT)) && p.lambdaAfter(p.i) { // f<T> { ... }, f<T> sc@{ ... }, f<T> @A { ... }
		c.P = p.tok().Pos
		return c
	}
	c.P = p.expect(LPAREN).Pos
	saved := p.noTrailing
	p.noTrailing = false
	defer func() { p.noTrailing = saved }()
	for !p.at(RPAREN) {
		if t := p.tok(); t.Kind == IDENT && p.toks[p.i+1].Kind == ASSIGN {
			// A named argument: name = value.
			for len(c.Names) < len(c.Args) {
				c.Names = append(c.Names, "")
			}
			c.Names = append(c.Names, t.Text)
			p.i += 2
			p.skipNL()
		}
		if t := p.tok(); t.Kind == STAR {
			// The spread operator: *xs passes an array's elements.
			p.next()
			s := &Spread{X: p.parseExpr()}
			s.P = t.Pos
			c.Args = append(c.Args, s)
		} else {
			c.Args = append(c.Args, p.parseExpr())
		}
		if !p.comma() {
			break
		}
	}
	p.expect(RPAREN)
	LabelLambdas(c)
	return c
}

// parseColonColon parses ::class after x, or after the generic class name
// ref, with x its name.
// parenTypeRef parses a callable reference whose left side is a generic
// type in parentheses, (Outer<A>.Inner)::foo or (Outer<A>).Inner<B>::foo,
// which kotlinc reads as the type Outer<A>.Inner<B>.
func (p *parser) parenTypeRef() Expr {
	p.next()
	ref := p.parseType()
	p.expect(RPAREN)
	for p.at(DOT) && p.toks[p.i+1].Kind == IDENT {
		p.next()
		n := p.ident()
		if ref.Args != nil {
			ref = &TypeRef{P: ref.P, Name: ref.Name + "." + n.Text, Outer: ref}
		} else {
			ref.Name += "." + n.Text
		}
		ref.Parts = append(ref.Parts, n.Pos)
		if p.at(LT) {
			ref.ArgsP = p.tok().Pos
			ref.Args = p.parseTypeArgs()
		}
	}
	id := &Ident{Name: ref.Name}
	id.P = ref.P
	return p.parseColonColon(id, ref)
}

func (p *parser) parseColonColon(x Expr, ref *TypeRef) Expr {
	t := p.expect(COLON_COLON)
	p.skipNL()
	if p.at(CLASS) {
		p.next()
		cl := &ClassLit{Ref: ref}
		if ref == nil {
			cl.X = x
		}
		cl.P = t.Pos
		return cl
	}
	name := p.underscoreRef(p.ident())
	return p.callableRef(t.Pos, &CallableRef{X: x, Type: ref, Name: name.Text, NameP: name.Pos})
}

// callableRef returns a callable reference, as a lambda for the checker to
// fill in.
func (p *parser) callableRef(pos Pos, ref *CallableRef) *Lambda {
	if p.at(LT) && p.typeArgsAhead() {
		p.failAt(p.tok().Pos, "type arguments are not allowed")
	}
	if p.at(LPAREN) {
		// ::foo(x): kotlinc's parser takes the arguments for part of the
		// reference, reserved syntax, and FIR checks them all the same.
		p.failAt(p.tok().Pos, "this syntax is reserved for future use; to call a reference, enclose it in parentheses: (foo::bar)(args)")
	}
	return CallableRefLambda(pos, ref)
}

// trailable reports whether a lambda after x is a trailing lambda: x is
// a call without one yet, a name, or an indexing, a[i] { ... }, which
// calls the result's invoke.
func trailable(x Expr) bool {
	switch x := x.(type) {
	case *Call:
		return !x.trailing
	case *Member, *Ident, *Index:
		return true
	}
	return false
}

// trailableAfterNL reports whether a lambda on the line after x is a
// trailing lambda: x is a call with arguments in parentheses, f(x), and
// without one yet. After a name, as kotlinc's parser, the line ends the
// expression: val u = Unit, then a lambda.
func trailableAfterNL(x Expr) bool {
	c, ok := x.(*Call)
	return ok && !c.trailing
}

// dottedName returns the name a.b.C that x spells, if it is one.
// dottedParts returns the positions of the names of x, a dotted name.
func dottedParts(x Expr) []Pos {
	switch x := x.(type) {
	case *Ident:
		return []Pos{x.P}
	case *Member:
		return append(dottedParts(x.X), x.P)
	}
	return nil
}

func dottedName(x Expr) (string, bool) {
	switch x := x.(type) {
	case *Ident:
		return x.Name, true
	case *Member:
		if x.Safe {
			return "", false
		}
		s, ok := dottedName(x.X)
		return s + "." + x.Name, ok
	}
	return "", false
}

func (p *parser) parsePrimary() Expr {
	t := p.tok()
	switch t.Kind {
	case INT:
		p.next()
		return p.intLit(*t)
	case DOUBLE, FLOAT:
		p.next()
		lit, msg := FloatLiteral(t.Pos, t.Text)
		if msg != "" {
			p.failAt(t.Pos, "%s", msg)
		}
		return lit
	case STRING:
		p.next()
		return p.stringLit(*t)
	case TRUE, FALSE:
		p.next()
		b := &BoolLit{Val: t.Kind == TRUE}
		b.P = t.Pos
		return b
	case NULL:
		p.next()
		n := &NullLit{}
		n.P = t.Pos
		return n
	case LBRACK:
		// A collection literal, [a, b], which Kotlin allows in annotations:
		// arrayOf(a, b).
		p.next()
		fn := &Ident{Name: "arrayOf"}
		fn.P = t.Pos
		call := &Call{Fun: fn, Literal: true}
		call.P = t.Pos
		p.skipNL()
		for !p.at(RBRACK) {
			call.Args = append(call.Args, p.parseExpr())
			p.skipNL()
			if !p.comma() {
				break
			}
			p.skipNL()
		}
		p.expect(RBRACK)
		return call
	case THIS:
		p.next()
		th := &This{}
		if _, label, ok := strings.Cut(t.Text, "@"); ok {
			th.Label = label
		}
		th.P = t.Pos
		return th
	case IDENT:
		if t.Text == "context" && p.contextAnonFun() {
			// context(a: A) fun () = a: an anonymous function with
			// context parameters.
			ctx := p.contextParams()
			p.skipNL()
			mods := p.anonMods()
			l := p.anonFun("")
			l.P, l.AnonCtx, l.AnonMods = t.Pos, ctx, mods
			l.SuspendMod = slices.ContainsFunc(mods, func(m Mod) bool { return m.Name == "suspend" })
			return l
		}
		if p.anonFunAfterMods(p.i) {
			if !p.statementStart() {
				// As kotlinc's grammar, which takes modifiers before an
				// anonymous function only as a statement's: elsewhere,
				// take(suspend fun () {}), suspend is a name and fun ()
				// {} another expression, a syntax error between them.
				p.failAt(t.Pos, "expecting ','")
			}
			mods := p.anonMods()
			l := p.anonFun("")
			l.P, l.AnonMods = mods[0].P, mods // it starts at its modifiers
			// As kotlinc, a suspend one's body is checked as suspend.
			l.SuspendMod = slices.ContainsFunc(mods, func(m Mod) bool { return m.Name == "suspend" })
			return l
		}
		if t.Text == "suspend" && !t.Quoted && p.suspendLambdaAfter(p.i+1) {
			// suspend { x: Int -> x }, a lambda with the suspend modifier,
			// which may have annotations and a label, suspend @A l@ { },
			// as kotlinc's ParseLambdaWithSuspendModifier parses it, rather
			// than a call of kotlin.suspend.
			p.next()
			var as []Annotation
			for p.at(AT) {
				as = append(as, p.annotation())
			}
			l := p.trailingLambda()
			for _, a := range as {
				AnnotateLambda(l, a)
			}
			p.annotate(l, as)
			l.P, l.SuspendMod = t.Pos, true
			return l
		}
		p.next()
		underscore := t.Text == "_" && p.at(LT)
		if !underscore {
			p.underscoreRef(*t)
		}
		// _<T>() calls the CHECK_TYPE helper of kotlinc's tests, or
		// another _ the checker reports.
		id := &Ident{Name: t.Text, Underscore: underscore && t.Kind == IDENT && !t.Quoted}
		id.P = t.Pos
		return id
	case LPAREN:
		if p.parenTypeRefAhead() {
			return p.parenTypeRef()
		}
		p.next()
		x := p.parseExpr()
		p.expect(RPAREN)
		Parenthesized(x)
		return x
	case IF:
		return p.parseIf()
	case WHEN:
		return p.parseWhen()
	case RETURN, BREAK, CONTINUE:
		p.next()
		j := &Jump{Kind: t.Kind}
		j.P = t.Pos
		if _, label, ok := strings.Cut(t.Text, "@"); ok {
			j.Label = label
		}
		if t.Kind == RETURN {
			switch p.tok().Kind {
			case NL, SEMI, RBRACE, RPAREN, RBRACK, COMMA, ELSE, EOF:
			default:
				j.X = p.parseExpr()
			}
		}
		return j
	case LBRACE:
		return p.parseLambda()
	case CHAR:
		p.next()
		r, msg := charValue(t.Text)
		if msg != "" {
			// As kotlinc, which reports it after parsing.
			p.errorLater(t.Pos, "%s", msg)
		}
		c := &CharLit{Val: r, Invalid: msg != ""}
		c.P = t.Pos
		return c
	case UNSIGNED:
		p.next()
		return p.intLit(*t)
	case SUPER:
		p.next()
		x := &Super{}
		x.P = t.Pos
		_, x.Label, _ = strings.Cut(t.Text, "@")
		if p.at(LT) {
			p.next()
			x.Iface = p.parseType()
			p.expect(GT)
			if p.at(AT) && x.Label == "" {
				// super<I>@Outer: the label after the type.
				p.next()
				x.Label = p.ident().Text
			}
		}
		return x
	case THROW:
		p.next()
		p.skipNL()
		j := &Jump{Kind: THROW, X: p.parseExpr()}
		j.P = t.Pos
		return j
	case TRY:
		return p.parseTry()
	case OBJECT:
		return p.objectExpr()
	case FUN:
		return p.anonFun("")
	case COLON_COLON:
		p.next()
		p.skipNL()
		if p.at(CLASS) {
			p.failAt(t.Pos, "a class literal needs a class or a value before ::")
		}
		name := p.underscoreRef(p.ident())
		return p.callableRef(t.Pos, &CallableRef{Name: name.Text, NameP: name.Pos})
	case AT:
		// An annotated expression, whose annotation can be on the line
		// before it (see File.Annotated, and annotateLambda).
		a := p.annotation()
		if p.annotationArg {
			switch p.tok().Kind {
			case EOF, COMMA, RBRACK, RPAREN:
				// @A(@B()): an annotation as an annotation's argument,
				// which kotlinc's grammar takes for an annotated
				// expression without its expression.
				p.errorLater(a.P, AnnotationAsArgMsg)
			}
		}
		p.skipNL()
		x := p.parsePrefix()
		if l, ok := x.(*Lambda); ok {
			AnnotateLambda(l, a)
		}
		p.annotate(x, []Annotation{a})
		return x
	case LABEL:
		// lit@{ ... }: the label replaces the function's name.
		if p.toks[p.i+1].Kind == LBRACE {
			return p.trailingLambda()
		}
		if p.toks[p.i+1].Kind == FUN {
			p.next()
			return p.anonFun(t.Text)
		}
		// l@ x: a label on any other expression has no effect, as nothing
		// can jump to it, but on a lambda in parentheses or with
		// annotations, l@ ({ ... }), l@ @A { ... }, it is the lambda's.
		// Of several, l1@ l2@ x, the innermost is, and the others are
		// errors, as kotlinc's MULTIPLE_LABELS_ARE_FORBIDDEN (but see
		// parseStmt's for loops).
		p.next()
		p.skipNL()
		if p.at(LABEL) {
			p.errorLater(t.Pos, "multiple labels are forbidden")
		}
		x := p.parsePrefix()
		if l, ok := x.(*Lambda); ok && l.Label == "" {
			l.Label = t.Text
		} else {
			p.deadLabel(x, t.Text)
			if _, ok := x.(*Lambda); !ok {
				SetLabelPos(x, t.Pos) // the outermost of several
			}
		}
		return x
	}
	p.unexpected("expression")
	return nil
}

// parseLambda parses { a, b: T -> body }, { -> body } or { body }.
func (p *parser) parseLambda() *Lambda {
	l := &Lambda{}
	l.P = p.expect(LBRACE).Pos
	saved := p.noTrailing
	p.noTrailing = false
	defer func() { p.noTrailing = saved }()
	p.skipNL()
	switch t := p.tok(); {
	case t.Kind == ARROW:
		p.next()
		l.Arrow = true
	case p.lambdaParamsAt(p.i):
		for {
			p.skipNL()
			var lp *LambdaParam
			if p.at(LPAREN) || p.at(LBRACK) {
				lp = &LambdaParam{P: p.tok().Pos}
				lp.Names, lp.Types, lp.EntryAnnotations, lp.Form = p.destructuringEntries(true)
				lp.NamesP = p.destructPos
			} else {
				name := p.ident()
				ReservedName(name.Text, name.Quoted, true, name.Pos, p)
				lp = &LambdaParam{P: name.Pos, Name: name.Text, Quoted: name.Quoted}
			}
			if p.at(COLON) {
				p.next()
				lp.Type = p.parseType()
			}
			l.Params = append(l.Params, lp)
			p.skipNL()
			if !p.comma() {
				break
			}
			if p.peekPastNL() == ARROW {
				p.skipNL() // a trailing comma
				break
			}
		}
		p.expect(ARROW)
		l.Arrow = true
	}
	l.Body = &Block{P: p.tok().Pos}
	p.parseStmts(l.Body)
	return l
}

func (p *parser) intLit(t Token) Expr {
	for _, msg := range IntLiteralErrors(t.Text) {
		p.errorLater(t.Pos, "%s", msg)
	}
	lit, ok := IntLiteral(t.Pos, t.Text, t.Kind == UNSIGNED)
	if !ok {
		// As kotlinc, an error that leaves the code around it checked.
		p.errorLater(t.Pos, "the value is out of range")
		return Invalid(t.Pos)
	}
	return lit
}

func (p *parser) stringLit(t Token) Expr {
	s := &StringLit{Prefix: t.Prefix, Src: t.Text}
	s.P = t.Pos
	for _, part := range t.Parts {
		if !part.IsExpr {
			s.Parts = append(s.Parts, TmplPart{Lit: part.Lit})
			continue
		}
		toks, errs := tokenizeAt(p.file, part.Src, part.SrcPos)
		if len(errs) > 0 {
			p.err = errs[0]
			panic(bailout{})
		}
		sub := &parser{file: p.file, toks: toks, importAliases: p.importAliases}
		func() {
			defer func() {
				if r := recover(); r != nil {
					p.err = sub.err
					panic(r)
				}
			}()
			x := sub.parseExpr()
			if !sub.at(EOF) {
				sub.unexpected("'}'")
			}
			s.Parts = append(s.Parts, TmplPart{X: x})
		}()
		p.locals = p.locals || sub.locals
		p.introducedAt = p.introducedAt || sub.introducedAt
	}
	return s
}

// destructuredParam reports whether the ( that the parser is at starts a
// lambda's destructured parameter, (a, b) ->, rather than its body: the
// matching ) is followed by -> or a comma.
// lambdaParamsAt reports whether the lambda parameters or the -> of a
// lambda start at i, the token after its brace: nothing else can start
// with a name and one of ->, ',' and ':', or with (a, b) and one of these.
func (p *parser) lambdaParamsAt(i int) bool {
	for p.toks[i].Kind == NL {
		i++
	}
	switch p.toks[i].Kind {
	case ARROW:
		return true
	case IDENT:
		k := p.toks[i+1].Kind
		return k == ARROW || k == COMMA || k == COLON || k == NL && p.peekAfterNL(i+1) == ARROW
	case LPAREN, LBRACK:
		saved := p.i
		p.i = i
		defer func() { p.i = saved }()
		return p.destructuredParam()
	}
	return false
}

func (p *parser) destructuredParam() bool {
	depth := 0
	for i := p.i; i < len(p.toks); i++ {
		switch p.toks[i].Kind {
		case LPAREN, LBRACK:
			depth++
		case RPAREN, RBRACK:
			if depth--; depth == 0 {
				k := p.peekAfterNL(i + 1)
				return k == ARROW || k == COMMA || k == COLON
			}
		case LBRACE, RBRACE, EOF:
			return false
		}
	}
	return false
}

// destructuringEntries parses the names of a destructuring declaration,
// (@A a: T, b), with their types and annotations: nil where there are
// none. It parses the forms of Kotlin 2.5 too, and returns how the
// declaration is written, nil for (a, b) (see DestructForm): in square
// brackets, [a, b], or in the full form, whose entries are declared with
// val or var, (val a, var b = p) or [val a, var b]. valOnly is set for a
// loop's variable and a lambda's parameter, whose entries can't be var.
func (p *parser) destructuringEntries(valOnly bool) ([]string, []*TypeRef, [][]Annotation, *DestructForm) {
	form := &DestructForm{}
	closing := RPAREN
	if p.at(LBRACK) {
		form.Bracket, closing = p.next().Pos, RBRACK
	} else {
		p.expect(LPAREN)
	}
	form.Full = p.at(VAL) || p.at(VAR)
	p.destructPos = nil
	var names []string
	var types []*TypeRef
	var annots [][]Annotation
	quoted := false
	for !p.at(closing) {
		var entry DestructEntry
		if form.Full {
			if !p.at(VAL) && (valOnly || !p.at(VAR)) {
				p.unexpected("'val'")
			}
			kw := p.next()
			entry.Kw, entry.Var = kw.Pos, kw.Kind == VAR
		}
		var as []Annotation
		for !form.Full && p.at(AT) {
			as = append(as, p.annotation())
		}
		if as != nil {
			for len(annots) < len(names) {
				annots = append(annots, nil)
			}
			annots = append(annots, as)
		}
		if !form.Full && p.at(IDENT) && p.tok().Text == "lateinit" && p.i+1 < len(p.toks) && p.toks[p.i+1].Kind == IDENT {
			// (lateinit a), which kotlinc lets be: left out.
			p.next()
		}
		name := p.ident()
		ReservedName(name.Text, name.Quoted, true, name.Pos, p)
		entry.P, entry.Quoted = name.Pos, name.Quoted
		quoted = quoted || name.Quoted
		names = append(names, name.Text)
		p.destructPos = append(p.destructPos, name.Pos)
		var t *TypeRef
		if p.at(COLON) {
			p.next()
			t = p.parseType()
		}
		types = append(types, t)
		if p.at(ASSIGN) && closing == RPAREN {
			// (val a = p): the property it reads. In the short form,
			// (a = p), it needs kotlinc's experimental
			// EnableNameBasedDestructuringShortForm, which the checker
			// judges.
			entry.Eq = p.next().Pos
			prop := p.ident()
			entry.Prop, entry.PropP = prop.Text, prop.Pos
			form.Short = !form.Full
		}
		form.Entries = append(form.Entries, entry)
		if !p.comma() {
			break
		}
	}
	p.expect(closing)
	if len(names) == 0 {
		p.unexpected("name")
	}
	if annots != nil {
		for len(annots) < len(names) {
			annots = append(annots, nil)
		}
	}
	if !form.Full && !form.Short && form.Bracket.Line == 0 && !quoted {
		form = nil
	}
	return names, types, annots, form
}

// parseTry parses try { } catch (e: E) { } finally { }, with any number of
// catch blocks and at most one finally block, and at least one of them.
func (p *parser) parseTry() Expr {
	x := &Try{}
	x.P = p.expect(TRY).Pos
	p.skipNL()
	x.Body = p.parseBlock()
	for {
		j := p.i
		for p.toks[j].Kind == NL {
			j++
		}
		t := p.toks[j]
		if t.Kind != IDENT || t.Text != "catch" && t.Text != "finally" || x.Finally != nil {
			break
		}
		p.i = j + 1
		p.skipNL()
		if t.Text == "finally" {
			x.Finally = p.parseBlock()
			continue
		}
		p.expect(LPAREN)
		var as []Annotation
		for p.at(AT) {
			as = append(as, p.annotation())
			p.skipNL()
		}
		if t := p.tok(); t.Kind == VAL || t.Kind == VAR {
			p.next()
			p.errorLater(t.Pos, "'%s' on catch parameter is not allowed", t.Kind)
		}
		name := p.ident()
		p.expect(COLON)
		c := &Catch{P: t.Pos, Name: name.Text, Quoted: name.Quoted, Type: p.parseType(), Annotations: as}
		if p.skipNL(); p.at(COMMA) {
			p.next() // a trailing comma
			p.skipNL()
		}
		p.expect(RPAREN)
		p.skipNL()
		c.Body = p.parseBlock()
		x.Catches = append(x.Catches, c)
	}
	if len(x.Catches) == 0 && x.Finally == nil {
		p.failAt(x.P, "'try' must have at least one 'catch' or 'finally' block")
	}
	return x
}

func (p *parser) parseIf() Expr {
	n := &If{}
	n.P = p.expect(IF).Pos
	p.skipNL()
	p.expect(LPAREN)
	n.Cond = p.parseExpr()
	p.expect(RPAREN)
	if p.at(ELSE) {
		n.Then = &Block{P: p.tok().Pos} // an empty branch: if (c) else x
	} else {
		n.Then = p.parseBody()
	}
	j := p.i
	for p.toks[j].Kind == NL || p.toks[j].Kind == SEMI {
		j++
	}
	// An else on a later line followed by -> is the next when branch's.
	if p.toks[j].Kind == ELSE && p.toks[j+1].Kind != ARROW {
		p.i = j + 1
		n.Else = p.parseBody()
	}
	return n
}

// ConfusingCondMsg is CONFUSING_BRANCH_CONDITION_ERROR's message.
const ConfusingCondMsg = "confusing branch condition: wrap it in parentheses, or use a guard (if)"

// confusingCond reports whether x, a condition of a when with a subject
// not in parentheses, is one kotlinc reserves
// (CONFUSING_BRANCH_CONDITION_ERROR): a comparison, in, is, && or ||,
// where when (s) { a == b -> } could read as s == a == b.
func confusingCond(x Expr) bool {
	switch x := x.(type) {
	case *Is:
		return true
	case *Binary:
		switch x.Op {
		case IN, NOT_IN, LT, GT, LE, GE, EQ, NE, EQ_EQ_EQ, NOT_EQ_EQ, AND, OR:
			return true
		}
	}
	return false
}

func (p *parser) parseWhen() Expr {
	n := &When{}
	n.P = p.expect(WHEN).Pos
	if p.at(LPAREN) {
		p.next()
		var annots []Annotation
		if j := p.i; p.at(AT) {
			for p.toks[j].Kind == AT {
				j = p.annotationEnd(j)
			}
			if p.toks[j].Kind == VAL {
				// when (@A val x = e): the annotations are the
				// variable's, resolved as the subject's.
				for p.at(AT) {
					annots = append(annots, p.annotation())
				}
			}
		}
		if p.at(VAL) {
			// when (val x = e): x is the subject, in scope in the branches.
			p.next()
			name := p.ident()
			n.SubjVar, n.SubjVarP, n.SubjUnnamed = name.Text, name.Pos, name.Text == "_" && !name.Quoted
			if p.at(COLON) {
				p.next()
				n.SubjType = p.parseType()
			}
			p.expect(ASSIGN)
			p.skipNL()
		}
		n.Subject = p.parseExpr()
		p.annotate(n.Subject, annots)
		p.expect(RPAREN)
	}
	p.skipNL()
	p.expect(LBRACE)
	p.skipSemis()
	for !p.at(RBRACE) {
		br := &WhenBranch{P: p.tok().Pos}
		if p.at(ELSE) {
			p.next()
			br.Else = true
		} else {
			for {
				var c WhenCond
				switch p.tok().Kind {
				case IN:
					c.P = p.next().Pos
					c.In = true
				case NOT_IN:
					c.P = p.next().Pos
					c.NotIn = true
				case IS, NOT_IS:
					c.Is, c.NotIs = p.at(IS), p.at(NOT_IS)
					c.P = p.next().Pos
					p.skipNL()
					c.Type = p.parseType()
				}
				if c.Type == nil {
					start := p.i
					c.X = p.parseExpr()
					parens := p.toks[start].Kind == LPAREN && p.matching(start) == p.i-1
					if b, ok := c.X.(*Binary); ok && b.Op == AND && n.Subject != nil && !parens {
						c.Confusing = true // see WhenCond.Confusing
					} else if n.Subject != nil && !parens && confusingCond(c.X) {
						p.errorLater(p.toks[start].Pos, ConfusingCondMsg)
					}
				}
				br.Conds = append(br.Conds, c)
				comma := p.tok().Pos
				if !p.comma() {
					break
				}
				p.skipNL()
				if p.at(ARROW) {
					break // a trailing comma
				}
				if n.Subject == nil {
					p.errorLater(comma, "%s", WhenCommaMsg)
				}
			}
		}
		if p.at(IF) {
			// A guard: is T if x.ok -> ..., else if x.ok -> ...
			p.next()
			br.Guard = p.parseExpr()
		}
		p.skipNL()
		p.expect(ARROW)
		br.Body = p.parseBody()
		n.Branches = append(n.Branches, br)
		// Entries need no separator: when { a -> x else -> y }.
		p.skipSemis()
	}
	p.expect(RBRACE)
	return n
}

// Parenthesized marks x, a safe call a?.b or a?.f() or an index of one,
// a?.b[i], as written in parentheses (see exprBase.Paren), and an
// identifier or a member access, which a call then invokes. Any
// expression is marked as written in parentheses (exprBase.InParens).
func Parenthesized(x Expr) {
	if b, ok := x.(interface{ base() *exprBase }); ok {
		b.base().InParens = true
	}
	switch x := x.(type) {
	case *Ident:
		x.Grouped = true
	case *Member:
		x.Paren, x.Written, x.Grouped = x.Safe, false, true
	case *Call:
		x.Paren = true
	case *Index:
		x.Paren = true
	case *Binary:
		x.Paren = true
	}
}

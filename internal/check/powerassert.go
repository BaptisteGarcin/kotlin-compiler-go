package check

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// The power-assert plugin gives the calls of the functions it is
// configured with, kotlin.assert, a message that shows the call's source
// and the value of each part of its arguments below it:
//
//	assert(a.b == 1)
//	       | | |
//	       | | false
//	       | 2
//	       A(b=2)
//
// kotlinc's plugin makes a temporary of each value and a copy of the call
// for each path through &&, || and if. kc keeps the values that are
// evaluated in an array, and makes the message from it where the function
// asks for it, which gives the same text:
//
//	val values = arrayOfNulls<Any>(2 * n)
//	assert(a.b == 1) { ... }

// powerValue is a part of an argument whose value the message shows, at
// position P.
type powerValue struct {
	x any // the expression, or the is condition of a when
	p syntax.Pos
}

// powerCall checks call x with a message as the power-assert plugin does,
// if it is a call of one of its functions that takes one, and reports
// whether it did.
func (c *Checker) powerCall(x *syntax.Call, want types.Type) (types.Type, bool) {
	if x.Explained != nil {
		// Checked again, as in a lambda's second pass: from the start.
		*x = *x.Explained
	}
	name := ""
	switch f := x.Fun.(type) {
	case *syntax.Ident:
		name = f.Name
	case *syntax.Member:
		name = f.Name
		if _, super := f.X.(*syntax.Super); super {
			return types.InvalidType, false
		}
	}
	if c.powerTrial || x.Explain != nil || !c.u.powerNames[name] || len(c.pclaRuns) > 0 || c.file.Src == "" {
		return types.InvalidType, false
	}
	tried := c.tryCall(cloneTreeAt(x), want)
	if tried == nil || tried.Sym == nil || !slices.Contains(c.u.powerAssert, funFqName(tried.Sym)) || len(tried.Sym.Params) == 0 && !tried.Sym.Ext && tried.Sym.Owner == nil {
		return types.InvalidType, false
	}
	params := tried.Sym.Params
	// The last argument is the message if it is the last parameter's and
	// the overload the call goes to has as many.
	last := -1
	for i := range tried.Args {
		j := i
		if tried.ArgMap != nil {
			j = tried.ArgMap[i]
		}
		if j == len(params)-1 {
			last = i
		}
	}
	type attempt struct{ lambda, replace bool }
	for _, a := range []attempt{{true, false}, {true, true}, {false, false}, {false, true}} {
		if a.replace && last < 0 {
			continue
		}
		skip := -1
		if a.replace {
			skip = last
		}
		values := c.powerValues(tried, skip)
		if len(values) == 0 {
			continue
		}
		build := func() (*syntax.Call, []syntax.Stmt, error) {
			return c.powerBuild(x, tried, values, skip, a.lambda)
		}
		undo := c.startTrial()
		c.push()
		c.powerTrial = true
		call, stmts, err := build()
		fits := err == nil
		if fits {
			call = cloneTreeAt(call)
			fits = c.powerFits(call, stmts, tried.Sym, a.lambda, a.replace, want)
		}
		c.powerTrial = false
		c.pop()
		undo()
		if !fits {
			continue
		}
		c.push()
		defer c.pop()
		call, stmts, _ = build()
		for _, s := range stmts {
			c.varStmt(s.(*syntax.VarStmt))
		}
		// The arguments are x's own, so that the values are those of the
		// tree that is generated.
		explain := &syntax.Explain{Var: stmts[0].(*syntax.VarStmt).Sym, N: len(values), At: map[any]int{}}
		call.Explain = explain
		saved := c.explaining
		c.explaining = true
		t := c.value(call, want)
		c.explaining = saved
		for i, v := range c.powerValues(call, c.powerSkip(call, skip, a.replace)) {
			explain.At[v.x] = i
		}
		// x is as the call made, for the contracts of what it calls.
		orig := *x
		orig.Sym = tried.Sym // for the opt-in checks
		*x = *call
		x.Explain, x.Explained = nil, &orig
		x.Stmts = append(stmts, &syntax.ExprStmt{X: call})
		return t, true
	}
	if vs := c.powerValues(tried, -1); len(vs) > 0 {
		var ps []string
		for _, p := range params {
			ps = append(ps, p.Type.String()+", ")
		}
		fq, all := funFqName(tried.Sym), strings.Join(ps, "")
		short := strings.Join(ps[:max(len(ps)-1, 0)], "")
		c.warnf(x.Fun.Pos(), "POWER_ASSERT_CAPABLE_OVERLOAD_MISSING", "unable to find overload of function '%s' for Power-Assert transformation callable as:\n - %[1]s(%[2]sString)\n - %[1]s(%[2]s() -> String)\n - %[1]s(%[3]sString)\n - %[1]s(%[3]s() -> String)", fq, short, all)
	}
	return types.InvalidType, false
}

// powerSkip returns which argument of call is the message.
func (c *Checker) powerSkip(call *syntax.Call, skip int, replace bool) int {
	if replace {
		return skip
	}
	return len(call.Args) - 1
}

// tryCall checks x, a copy, as a trial, and returns it or nil if it has
// errors.
func (c *Checker) tryCall(x *syntax.Call, want types.Type) *syntax.Call {
	undo := c.startTrial()
	defer undo()
	n := len(c.errs)
	saved := c.explaining
	c.powerTrial, c.explaining = true, true
	defer func() { c.powerTrial, c.explaining = false, saved }()
	c.value(x, want)
	if len(c.errs) > n {
		return nil
	}
	return x
}

// powerFits reports whether call, checked as a trial after stmts, goes to
// an overload of f that takes its last argument as a message.
func (c *Checker) powerFits(call *syntax.Call, stmts []syntax.Stmt, f *types.FunSym, lambda, replace bool, want types.Type) bool {
	n := len(c.errs)
	for _, s := range stmts {
		c.varStmt(s.(*syntax.VarStmt))
	}
	saved := c.explaining
	c.explaining = true
	c.value(call, want)
	c.explaining = saved
	g := call.Sym
	if len(c.errs) > n || g == nil || funFqName(g) != funFqName(f) || g.Ext != f.Ext || len(g.TypeParams) != len(f.TypeParams) || len(g.Params) == 0 {
		return false
	}
	if extra := len(g.Params) - len(f.Params); extra != 0 && (extra != 1 || replace) {
		return false
	}
	t := g.Params[len(g.Params)-1].Type.Flex().NonNull()
	isText := func(t types.Type) bool {
		t = t.Flex().NonNull()
		return t.K == types.String || !t.IsParam() && !t.IsFunc() && c.subtype(types.StringType, t)
	}
	if !lambda {
		return isText(t)
	}
	if t.IsFunc() {
		return true
	}
	return t.K == types.Class && t.C.Name == "java/util/function/Supplier"
}

// funFqName is f's qualified name, as kotlinc's option names it.
func funFqName(f *types.FunSym) string {
	pkg := f.Pkg
	if f.Owner != nil {
		return fqName(f.Owner) + "." + f.Name
	}
	if pkg == "" {
		if i := strings.LastIndexByte(f.Facade, '/'); i >= 0 {
			pkg = f.Facade[:i]
		}
	}
	if pkg == "" && f.Builtin != 0 && f.Decl == nil && f.Facade == "" {
		pkg = "kotlin" // one kc builds in
	}
	if pkg == "" {
		return f.Name
	}
	return strings.ReplaceAll(pkg, "/", ".") + "." + f.Name
}

// powerValues returns the parts of the arguments of call x, checked,
// that the message shows, but for argument skip.
func (c *Checker) powerValues(x *syntax.Call, skip int) []powerValue {
	w := powerWalk{c: c}
	if m, ok := x.Fun.(*syntax.Member); ok {
		w.expr(m.X)
	}
	w.args(x, skip)
	return w.values
}

type powerWalk struct {
	c        *Checker
	values   []powerValue
	subjects []*types.VarSym // of the whens around
}

func (w *powerWalk) show(x syntax.Expr, p syntax.Pos) {
	if t := x.Type(); t.K != types.Invalid && t.K != types.Nothing {
		w.values = append(w.values, powerValue{x, p})
	}
}

// subject reports whether x reads the subject of a when, which the
// message shows once.
func (w *powerWalk) subject(x syntax.Expr) bool {
	id, ok := x.(*syntax.Ident)
	return ok && id.Sym != nil && slices.Contains(w.subjects, id.Sym)
}

// callPos returns where the value of call x is shown: at the name of the
// function, or the parenthesis of an implicit invoke.
func (w *powerWalk) callPos(x *syntax.Call) syntax.Pos {
	if l, ok := x.Fun.(*syntax.Lambda); ok && l.Ref != nil {
		src, off := w.c.powerSrc(), w.c.powerOffset(l.P)
		p := l.P
		for ; off < len(src) && src[off] != ')' && src[off] != '\n'; off++ {
			p.Col++
		}
		for ; off < len(src) && src[off] == ')'; off++ {
			p.Col++
		}
		return p
	}
	if m, ok := x.Fun.(*syntax.Member); x.Invoke || ok && m.Name == "invoke" && !strings.HasPrefix(w.c.powerSrc()[w.c.powerOffset(m.P):], "invoke") {
		return x.P
	}
	return x.Fun.Pos()
}

func (w *powerWalk) args(x *syntax.Call, skip int) {
	for i, a := range x.Args {
		if i != skip {
			w.expr(a)
		}
	}
}

func (w *powerWalk) block(b *syntax.Block) {
	if b != nil && len(b.Stmts) > 0 {
		if es, ok := b.Stmts[len(b.Stmts)-1].(*syntax.ExprStmt); ok && b.End == (syntax.Pos{}) {
			w.expr(es.X)
		} else if ok {
			w.show(es.X, b.P)
		}
	}
}

// expr adds the parts of x, as kotlinc's buildTree.
func (w *powerWalk) expr(x syntax.Expr) {
	after := func(p syntax.Pos, n int) syntax.Pos { p.Col += n; return p }
	switch x := x.(type) {
	case *syntax.StringLit:
		shown := false
		for _, p := range x.Parts {
			if p.X != nil {
				shown = true
				w.expr(p.X)
			}
		}
		if shown {
			w.show(x, x.P)
		}
	case *syntax.Ident:
		if !w.subject(x) && x.Object == nil && (x.Sym != nil || x.Getter != nil || x.Call != nil || x.Member != nil) && !enumConst(x.Sym) {
			w.show(x, x.P)
		}
	case *syntax.This:
		if !x.Implicit {
			w.show(x, x.P)
		}
	case *syntax.Checked:
		w.expr(x.X)
	case *syntax.Member:
		if x.Object != nil || enumConst(x.Field) {
			return
		}
		w.expr(x.X)
		w.show(x, x.P)
	case *syntax.Call:
		if x.SAM {
			w.args(x, -1)
			return
		}
		if m, ok := x.Fun.(*syntax.Member); ok && !x.Invoke {
			w.expr(m.X)
		} else if x.Invoke {
			w.expr(x.Fun)
		}
		w.args(x, -1)
		w.show(x, w.callPos(x))
	case *syntax.Binary:
		if _, ok := constString(x, 0); ok && x.Op == syntax.PLUS {
			w.show(x, syntax.StartPos(x))
			return
		}
		w.expr(x.X)
		w.expr(x.Y)
		if x.Op == syntax.EQ && w.subject(x.X) {
			return
		}
		if x.Op != syntax.AND && x.Op != syntax.OR && x.Op != syntax.ELVIS {
			w.show(x, x.P)
		}
	case *syntax.Unary:
		if x.Op == syntax.INC || x.Op == syntax.DEC {
			w.show(x, syntax.StartPos(x))
			return
		}
		switch x.X.(type) {
		case *syntax.IntLit, *syntax.DoubleLit, *syntax.FloatLit:
			return
		}
		w.expr(x.X)
		w.show(x, x.P)
	case *syntax.NotNull:
		w.expr(x.X)
	case *syntax.Spread:
		w.expr(x.X)
	case *syntax.Is:
		w.expr(x.X)
		w.show(x, x.P)
	case *syntax.As:
		w.expr(x.X)
		if x.Safe {
			w.show(x, x.P)
		}
	case *syntax.Index:
		w.expr(x.X)
		for _, a := range x.Args {
			w.expr(a)
		}
		w.show(x, x.P)
	case *syntax.If:
		w.expr(x.Cond)
		w.block(x.Then)
		w.block(x.Else)
	case *syntax.When:
		if x.Subject != nil {
			w.expr(x.Subject)
			w.subjects = append(w.subjects, x.SubjSym)
			defer func() { w.subjects = w.subjects[:len(w.subjects)-1] }()
		}
		for _, b := range x.Branches {
			for i := range b.Conds {
				cond := &b.Conds[i]
				if cond.X != nil {
					w.expr(cond.X)
				}
				switch {
				case cond.Call != nil:
					w.show(cond.Call, cond.P)
				case cond.Is || cond.NotIs:
					w.values = append(w.values, powerValue{cond, cond.P})
				}
			}
			if b.Guard != nil {
				w.expr(b.Guard)
			}
			w.block(b.Body)
		}
	case *syntax.Try:
		w.show(x, x.P)
	case *syntax.ClassLit:
		if x.Bound {
			w.expr(x.X)
		}
		w.show(x, after(x.P, 2))
	case *syntax.Lambda:
		if x.Ref != nil {
			if x.Ref.BoundExpr != nil {
				w.expr(x.Ref.BoundExpr)
			}
			x.Ref.Shown = true
			w.show(x, x.Ref.NameP)
		}
	}
}

func enumConst(v *types.VarSym) bool { return v != nil && rvEnumEntry(v) }

// powerBuild builds call x with a message as its last argument, or in
// place of argument skip, and the declarations before it. The message is
// a lambda that returns a String, or the String.
func (c *Checker) powerBuild(x, tried *syntax.Call, values []powerValue, skip int, lambda bool) (*syntax.Call, []syntax.Stmt, error) {
	c.temps++
	id := c.temps
	name := fmt.Sprintf("<values%d>", id)
	src, err := c.powerMessage(x, values, name)
	if err != nil {
		return nil, nil, err
	}
	var before []syntax.Stmt
	var prefix syntax.Expr
	msg := fmt.Sprintf("<message%d>", id)
	if skip >= 0 {
		read := &syntax.Ident{Name: msg}
		read.P = x.P
		value := func() { before = append(before, &syntax.VarStmt{P: x.P, Name: msg, Init: x.Args[skip]}) }
		switch a := x.Args[skip].(type) {
		case *syntax.StringLit:
			prefix = a
		case *syntax.Lambda, *syntax.Ident:
			value()
			prefix = read
			t := tried.Args[skip].Type().Flex().NonNull()
			_, isLambda := a.(*syntax.Lambda)
			if t.IsFunc() || isLambda {
				call := &syntax.Call{Fun: read}
				call.P = x.P
				prefix = call
			} else if t.K == types.Class && t.C.Name == "java/util/function/Supplier" {
				m := &syntax.Member{X: read, Name: "get"}
				m.P = x.P
				call := &syntax.Call{Fun: m}
				call.P = x.P
				prefix = call
			}
		}
	}
	body := src
	if lambda {
		body = "{ " + src + " }"
	} else {
		body = "kotlin.run { " + src + " }"
	}
	f, errs := syntax.Parse(c.file.Path, fmt.Sprintf("val a = kotlin.arrayOfNulls<kotlin.Any>(%d)\nval b = %s\n", 2*len(values), body))
	if len(errs) > 0 {
		return nil, nil, errs[0]
	}
	decls := f.Decls
	setPos(reflect.ValueOf(decls), x.P, map[uintptr]bool{})
	array := &syntax.VarStmt{P: x.P, Name: name, Init: decls[0].(*syntax.PropDecl).Init}
	message := decls[1].(*syntax.PropDecl).Init
	l, ok := message.(*syntax.Lambda)
	if !ok {
		call := message.(*syntax.Call)
		l = call.Args[len(call.Args)-1].(*syntax.Lambda)
	}
	if prefix != nil {
		append1 := l.Body.Stmts[1].(*syntax.ExprStmt).X.(*syntax.Call)
		append1.Args[0] = prefix
	} else {
		l.Body.Stmts = slices.Delete(l.Body.Stmts, 1, 2)
	}
	n := *x
	n.Stmts, n.Explained, n.Infix = nil, nil, false
	n.Args, n.Names = slices.Clone(x.Args), slices.Clone(x.Names)
	if skip >= 0 {
		n.Args[skip] = message
	} else {
		n.Args = append(n.Args, message)
	}
	return &n, append([]syntax.Stmt{array}, before...), nil
}

// powerMessage returns the statements of a lambda, in Kotlin, that make
// the message of call x of the values in the array named name: the value
// of the i-th is at i, and something at n+i if it was evaluated. Its
// second statement appends the message the call was given.
func (c *Checker) powerMessage(x *syntax.Call, values []powerValue, name string) (string, error) {
	rows, line, err := c.powerSource(x)
	if err != nil {
		return "", err
	}
	if c.file.ByteCols {
		values = slices.Clone(values)
		for i := range values {
			p := &values[i].p
			end := c.powerOffset(*p)
			p.Col = utf8.RuneCountInString(c.powerSrc()[strings.LastIndexByte(c.powerSrc()[:end], '\n')+1:end]) + 1
		}
	}
	indent := -1
	for _, r := range rows {
		if n := slices.IndexFunc(r, func(ch rune) bool { return !strings.ContainsRune(" \t\r\f\v", ch) }); n >= 0 && (indent < 0 || n < indent) {
			indent = n
		}
	}
	indent = max(indent, 0)
	byRow := make([][]int, len(rows))
	for i, v := range values {
		if r := v.p.Line - line; r >= 0 && r < len(rows) && v.p.Col > indent {
			byRow[r] = append(byRow[r], i)
		}
	}
	n := len(values)
	var b strings.Builder
	fmt.Fprintf(&b, "val `<s>` = java.lang.StringBuilder(); `<s>`.append(0); var `<last>` = -1; var `<line>` = java.lang.StringBuilder()\n")
	for r, row := range rows {
		text := ""
		if len(row) > indent {
			text = string(row[indent:])
		}
		blank := strings.TrimSpace(text) == ""
		if r > 0 && len(byRow[r-1]) > 0 && !blank {
			fmt.Fprintf(&b, "if (`<last>` >= 0) `<s>`.append('\\n')\n")
		}
		fmt.Fprintf(&b, "`<s>`.append(%s)\n", kotlinLit("\n"+text))
		vs := byRow[r]
		if len(vs) == 0 {
			continue
		}
		slices.SortStableFunc(vs, func(i, j int) int { return values[i].p.Col - values[j].p.Col })
		space := []rune{}
		for i := indent; i < values[vs[len(vs)-1]].p.Col; i++ {
			if i < len(row) && row[i] == '\t' {
				space = append(space, '\t')
			} else {
				if i < len(row) && row[i] > 0xffff {
					space = append(space, ' ') // two chars
				}
				space = append(space, ' ')
			}
		}
		fmt.Fprintf(&b, "`<last>` = -1; `<line>` = java.lang.StringBuilder(%s)\n", kotlinLit(string(space)))
		at := func(i int) int { return len(utf16.Encode(row[indent:min(values[i].p.Col-1, len(row))])) }
		for _, i := range vs {
			fmt.Fprintf(&b, "if (`%s`[%d] != null) { `<last>` = %d; `<line>`.setCharAt(%[3]d, '|') }\n", name, n+i, at(i))
		}
		fmt.Fprintf(&b, "if (`<last>` >= 0) `<s>`.append('\\n').append(`<line>`, 0, `<last>` + 1)\n")
		for _, i := range slices.Backward(vs) {
			fmt.Fprintf(&b, "if (`%s`[%d] != null) `<s>`.append('\\n').append(`<line>`, 0, %d).append(`%[1]s`[%[4]d])\n", name, n+i, at(i), i)
		}
	}
	fmt.Fprintf(&b, "`<s>`.append('\\n').toString()")
	return b.String(), nil
}

// kotlinLit is s as a Kotlin string literal.
func kotlinLit(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, u := range utf16.Encode([]rune(s)) {
		if u == ' ' || u >= '0' && u <= '9' || u >= 'a' && u <= 'z' || u >= 'A' && u <= 'Z' {
			b.WriteByte(byte(u))
		} else {
			fmt.Fprintf(&b, "\\u%04x", u)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// powerSource returns the lines of the source of call x, with its
// receiver, what is before it on the first blanked, and the number of
// the first line.
func (c *Checker) powerSource(x *syntax.Call) ([][]rune, int, error) {
	src := c.powerSrc()
	node := c.powerTree.NodeAt(c.powerOffset(x.Fun.Pos()))
	for node.Valid() && node.Kind() != "CALL_EXPRESSION" && node.Kind() != "BINARY_EXPRESSION" {
		node = node.Parent()
	}
	if !node.Valid() {
		return nil, 0, fmt.Errorf("no call")
	}
	for p := node.Parent(); (p.Kind() == "DOT_QUALIFIED_EXPRESSION" || p.Kind() == "SAFE_ACCESS_EXPRESSION") && p.Range().End == node.Range().End; p = node.Parent() {
		node = p
	}
	r := node.Range()
	start := strings.LastIndexByte(src[:r.Start], '\n') + 1
	before := strings.Map(func(ch rune) rune {
		if ch == '\t' {
			return ch
		}
		return ' '
	}, src[start:r.Start])
	var rows [][]rune
	for _, l := range strings.Split(before+src[r.Start:r.End], "\n") {
		rows = append(rows, []rune(l))
	}
	return rows, strings.Count(src[:start], "\n") + 1, nil
}

// simpleNames are the simple names of functions names, or nil without any.
func simpleNames(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	m := map[string]bool{}
	for _, n := range names {
		m[n[strings.LastIndexByte(n, '.')+1:]] = true
	}
	return m
}

// powerSrc returns the source of the file, whose tree is c.powerTree.
func (c *Checker) powerSrc() string {
	if c.powerTree == nil {
		c.powerTree = psi.Parse(c.file.Path, strings.ReplaceAll(c.file.Src, "\r\n", "\n"))
	}
	return c.powerTree.Source()
}

// powerOffset returns the offset of p in powerSrc.
func (c *Checker) powerOffset(p syntax.Pos) int {
	src, off := c.powerSrc(), 0
	for l := 1; l < p.Line; l++ {
		off += strings.IndexByte(src[off:], '\n') + 1
	}
	if c.file.ByteCols {
		return min(off+p.Col-1, len(src))
	}
	for col := 1; col < p.Col && off < len(src); col++ {
		_, n := utf8.DecodeRuneInString(src[off:])
		off += n
	}
	return off
}

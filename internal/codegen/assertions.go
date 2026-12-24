package codegen

import (
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Assertions are the options of kotlinc that say which checks the code
// makes: its null checks, which -Xno-param-assertions,
// -Xno-call-assertions and -Xno-receiver-assertions leave out, and how
// the standard library's assert is compiled, -Xassertions.
type Assertions struct {
	// NoParam leaves out the checks that a function's parameters of
	// non-null types aren't null (Intrinsics.checkNotNullParameter).
	NoParam bool
	// NoCall leaves out the checks of values of platform types used as
	// non-null ones (Intrinsics.checkNotNullExpressionValue and
	// checkNotNull), extension receivers' included.
	NoCall bool
	// NoReceiver leaves out those of the values of platform types passed
	// as extension receivers alone.
	NoReceiver bool
	// Mode is -Xassertions: how a call of kotlin.assert is compiled.
	// AssertLegacy (or "") inlines the standard library's, which checks
	// kotlin._Assertions.ENABLED after it evaluates the condition;
	// AssertJVM checks the class's $assertionsDisabled first, which its
	// static initializer sets from desiredAssertionStatus as javac's;
	// AssertAlwaysEnable always checks, and AssertAlwaysDisable never
	// evaluates the arguments.
	Mode string
}

// The values of -Xassertions.
const (
	AssertLegacy        = "legacy"
	AssertJVM           = "jvm"
	AssertAlwaysEnable  = "always-enable"
	AssertAlwaysDisable = "always-disable"
)

// ValidAssertionsMode reports whether mode is a value of kotlinc's
// -Xassertions.
func ValidAssertionsMode(mode string) bool {
	switch mode {
	case AssertLegacy, AssertJVM, AssertAlwaysEnable, AssertAlwaysDisable:
		return true
	}
	return false
}

// assertionsDisabled is the name of the field that holds whether
// assertions are disabled in a class, as javac's and kotlinc's.
const assertionsDisabled = "$assertionsDisabled"

// isAssert reports whether f is the standard library's assert, of
// kotlin.PreconditionsKt.
func isAssert(f *types.FunSym) bool {
	return f != nil && f.Name == "assert" && f.Facade == "kotlin/PreconditionsKt" && !f.Ext && f.Owner == nil &&
		(len(f.Params) == 1 || len(f.Params) == 2) && f.Params[0].Type.K == types.Bool
}

// assertMode returns how calls of assert are compiled: "" for legacy,
// as a call of the standard library's inline function.
func (g *gen) assertMode() string {
	if m := g.shared.opts.Assertions.Mode; m != AssertLegacy {
		return m
	}
	return ""
}

// assertCall generates x if it is a call of kotlin.assert that
// -Xassertions compiles as kotlinc's AssertionLowering does, and reports
// whether it did: with always-disable to nothing, with always-enable to
// if (!value) throw AssertionError(message), and with jvm to that if
// assertions are enabled in the class, as its $assertionsDisabled says.
// The message is the lazyMessage lambda's body, inlined, or else its
// invoke's result; without one "Assertion failed".
func (g *gen) assertCall(x *syntax.Call) bool {
	mode := g.assertMode()
	if mode == "" || !isAssert(x.Sym) || x.Invoke || len(x.Ctx) > 0 {
		return false
	}
	args := make([]syntax.Expr, len(x.Sym.Params))
	for i, a := range x.Args {
		j := i
		if x.ArgMap != nil {
			j = x.ArgMap[i]
		}
		if j < 0 || j >= len(args) {
			return false
		}
		args[j] = a
	}
	if args[0] == nil || len(args) == 2 && args[1] == nil {
		return false
	}
	if mode == AssertAlwaysDisable {
		if x.T.K != types.Unit {
			g.code.FieldInsn(cf.GETSTATIC, "kotlin/Unit", "INSTANCE", "Lkotlin/Unit;")
		}
		return true
	}
	c := g.code
	end := cf.NewLabel()
	if mode == AssertJVM {
		g.assertionsDisabled()
		c.Jump(cf.IFNE, end)
	}
	// A message that isn't a lambda is evaluated first, into a local, as
	// kotlinc's asInlinable does; a lambda's body only if the assertion
	// fails.
	msg := -1
	if len(args) == 2 && !inlinableMessage(args[1]) {
		g.exprAs(args[1], args[1].Type())
		msg = c.AllocLocal(desc(args[1].Type()))
		c.Local(cf.ASTORE, msg)
	}
	g.cond(args[0], end, true)
	if c.Reachable() {
		c.New("java/lang/AssertionError")
		c.Op(cf.DUP)
		switch {
		case msg >= 0:
			c.Local(cf.ALOAD, msg)
			c.InvokeInterface("kotlin/jvm/functions/Function0", "invoke", "()Ljava/lang/Object;")
		case len(args) == 2:
			g.assertMessage(args[1].(*syntax.Lambda))
		default:
			c.Sconst("Assertion failed")
		}
		if c.Reachable() {
			c.Invoke(cf.INVOKESPECIAL, "java/lang/AssertionError", "<init>", "(Ljava/lang/Object;)V")
			c.Checkcast("java/lang/Throwable")
			c.Op(cf.ATHROW)
		}
	}
	c.Place(end)
	if x.T.K != types.Unit && c.Reachable() {
		c.FieldInsn(cf.GETSTATIC, "kotlin/Unit", "INSTANCE", "Lkotlin/Unit;")
	}
	return true
}

// inlinableMessage reports whether the message of an assertion, m, is a
// lambda, whose body is inlined.
func inlinableMessage(m syntax.Expr) bool {
	l, ok := m.(*syntax.Lambda)
	return ok && l.Ref == nil && !l.Suspend && len(l.ParamSyms()) == 0
}

// assertMessage pushes the message of a failed assertion, an Object: the
// value of the body of lambda l, inlined.
func (g *gen) assertMessage(l *syntax.Lambda) {
	c := g.code
	scope := c.Scope()
	defer c.EndScope(scope)
	ctx := &inlineLambda{l: l, end: cf.NewJoin("Ljava/lang/Object;"), depth: c.Depth(), tries: len(g.tries)}
	g.inl = append(g.inl, ctx)
	if l.Ret.K == types.Unit {
		g.block(l.Body, types.UnitType, false)
	} else {
		g.block(l.Body, l.Ret, true)
	}
	g.inlineResult(ctx)
	g.inl = g.inl[:len(g.inl)-1]
	c.Place(ctx.end)
}

// assertionsDisabled pushes whether assertions are disabled in the class
// being generated: its $assertionsDisabled, if its static initializer
// sets it (see assertionsInit), or else !desiredAssertionStatus() of its
// top-level class.
func (g *gen) assertionsDisabled() {
	owner := g.cls.Name
	if g.cls.Access&cf.AccInterface != 0 {
		owner += "$DefaultImpls"
	}
	if g.shared.assertFields[owner] {
		g.code.FieldInsn(cf.GETSTATIC, owner, assertionsDisabled, "Z")
		return
	}
	notDesired(g.code, topLevelClass(g.cls.Name))
}

// notDesired pushes !desiredAssertionStatus() of class top.
func notDesired(c *cf.Code, top string) {
	c.LdcClass(top)
	c.Invoke(cf.INVOKEVIRTUAL, "java/lang/Class", "desiredAssertionStatus", "()Z")
	no, done := cf.NewLabel(), cf.NewJoin("I")
	c.Jump(cf.IFNE, no)
	c.Iconst(1)
	c.Jump(cf.GOTO, done)
	c.Place(no)
	c.Iconst(0)
	c.Place(done)
}

// topLevelClass returns the top-level class that a class of a JVM name
// is declared in, whose desiredAssertionStatus its assertions follow, as
// javac's and kotlinc's: the file's facade for a local class of a
// top-level function.
func topLevelClass(name string) string {
	slash := strings.LastIndexByte(name, '/')
	if i := strings.IndexByte(name[slash+1:], '$'); i > 0 {
		return name[:slash+1+i]
	}
	return name
}

// assertionsInit adds field $assertionsDisabled to class c, if its code
// calls assert with -Xassertions=jvm (see needsAssertField), and sets it
// in the static initializer being generated, as kotlinc does first
// thing: assertions that run before it are checked.
func (g *gen) assertionsInit(c *cf.Class, code func(func(any) bool)) {
	if !g.needsAssertField(c, code) {
		return
	}
	g.assertionsField(c, code)
	notDesired(g.code, topLevelClass(c.Name))
	g.code.FieldInsn(cf.PUTSTATIC, c.Name, assertionsDisabled, "Z")
}

// assertionsField adds field $assertionsDisabled to class c, once, if its
// code needs it (see assertionsInit): first, as kotlinc's, but in an
// object, whose INSTANCE comes first.
func (g *gen) assertionsField(c *cf.Class, code func(func(any) bool)) {
	if g.shared.assertFields[c.Name] || !g.needsAssertField(c, code) {
		return
	}
	c.AddField(cf.AccStatic|cf.AccFinal|cf.AccSynthetic, assertionsDisabled, "Z")
	if g.shared.assertFields == nil {
		g.shared.assertFields = map[string]bool{}
	}
	g.shared.assertFields[c.Name] = true
}

// needsAssertField reports whether class c gets field $assertionsDisabled:
// with -Xassertions=jvm, if code, its declarations' code as syntax.Inspect
// walks it, calls assert, but not in the local classes and objects
// declared in it, nor in suspend lambdas, which are classes of their own.
// An interface's would be in its DefaultImpls class, as kotlinc's; kc's
// assertions there ask desiredAssertionStatus each time instead.
func (g *gen) needsAssertField(c *cf.Class, code func(func(any) bool)) bool {
	if g.assertMode() != AssertJVM || c.Access&cf.AccInterface != 0 {
		return false
	}
	found := false
	code(func(n any) bool {
		if found {
			return false
		}
		switch n := n.(type) {
		case *syntax.Call:
			if isAssert(n.Sym) && !n.Invoke {
				found = true
				return false
			}
		case *syntax.Lambda:
			if n.Suspend {
				return false
			}
		}
		return true
	})
	return found
}

// classCode returns the code of class d, as syntax.InspectClass walks it,
// but for its nested classes'.
func classCode(d *syntax.ClassDecl) func(func(any) bool) {
	return func(f func(any) bool) {
		for _, st := range d.Supers {
			if st.Call != nil {
				syntax.Inspect(st.Call, f)
			}
			if st.Delegate != nil {
				syntax.Inspect(st.Delegate, f)
			}
		}
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				funCode(m, f)
			case *syntax.PropDecl:
				propCode(m, f)
			case *syntax.InitBlock:
				syntax.Inspect(m.Body, f)
			case *syntax.SecondaryCtor:
				if m.Delegation != nil {
					syntax.Inspect(m.Delegation, f)
				}
				if m.Body != nil {
					syntax.Inspect(m.Body, f)
				}
			}
		}
	}
}

// fileCode returns the code of the top-level functions and properties of
// file decls.
func fileCode(decls []syntax.Decl) func(func(any) bool) {
	return func(f func(any) bool) {
		for _, d := range decls {
			switch d := d.(type) {
			case *syntax.FunDecl:
				funCode(d, f)
			case *syntax.PropDecl:
				propCode(d, f)
			}
		}
	}
}

func funCode(fd *syntax.FunDecl, f func(any) bool) {
	if fd == nil {
		return
	}
	for _, p := range fd.Params {
		if p.Default != nil {
			syntax.Inspect(p.Default, f)
		}
	}
	if fd.Body != nil {
		syntax.Inspect(fd.Body, f)
	}
	if fd.ExprBody != nil {
		syntax.Inspect(fd.ExprBody, f)
	}
}

func propCode(pd *syntax.PropDecl, f func(any) bool) {
	if pd.Init != nil {
		syntax.Inspect(pd.Init, f)
	}
	funCode(pd.Getter, f)
	funCode(pd.Setter, f)
}

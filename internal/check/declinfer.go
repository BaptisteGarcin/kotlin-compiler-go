package check

import (
	"bytes"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

func (c *Checker) inferAll() {
	c.inferNamed(func(string) bool { return true })
}

// inferNamed infers the omitted types of the file's top-level and member
// functions and properties whose names named reports.
func (c *Checker) inferNamed(named func(string) bool) {
	for _, d := range c.file.Decls {
		switch d := d.(type) {
		case *syntax.FunDecl:
			if named(d.Name) {
				ensureFun(d.Sym)
			}
		case *syntax.PropDecl:
			if named(d.Name) {
				ensureVar(d.Sym)
			}
		}
	}
	for _, d := range c.classes {
		for _, m := range d.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				if named(m.Name) {
					ensureFun(m.Sym)
				}
			case *syntax.PropDecl:
				if named(m.Name) {
					ensureVar(m.Sym)
				}
			}
		}
	}
}

// isOperatorName reports whether a function called name may be called by
// an operator, a for loop, a destructuring or a delegation, which don't
// name it.
func isOperatorName(name string) bool {
	switch name {
	case "plus", "minus", "times", "div", "rem", "mod", "rangeTo", "rangeUntil", "contains", "get", "set", "invoke",
		"compareTo", "equals", "inc", "dec", "unaryPlus", "unaryMinus", "not", "iterator", "next", "hasNext",
		"getValue", "setValue", "provideDelegate", "plusAssign", "minusAssign", "timesAssign", "divAssign", "remAssign", "modAssign":
		return true
	}
	return strings.HasPrefix(name, "component")
}

// LateInferences counts the omitted types of files not checked that
// checks of only some files inferred in their parallel phase (lazily),
// for tests.
var LateInferences atomic.Int64

// lateInfer lets one goroutine at a time infer omitted types in the files
// not checked, re-entrantly.
type lateInfer struct {
	mu    sync.Mutex
	owner atomic.Uint64 // the goroutine holding mu
	count atomic.Int64
}

func (l *lateInfer) lock() (unlock func()) {
	g := goroutineID()
	if l.owner.Load() == g {
		return func() {}
	}
	l.mu.Lock()
	l.owner.Store(g)
	l.count.Add(1)
	return func() {
		l.owner.Store(0)
		l.mu.Unlock()
	}
}

// goroutineID returns the calling goroutine's ID, from its stack trace's
// first line: "goroutine 12 [running]:".
func goroutineID() uint64 {
	var buf [32]byte
	n := runtime.Stack(buf[:], false)
	b := bytes.TrimPrefix(buf[:n], []byte("goroutine "))
	id, _ := strconv.ParseUint(string(b[:bytes.IndexByte(b, ' ')]), 10, 64)
	return id
}

// lazily returns infer, which infers the omitted type of a declaration
// that resolved reports the resolution of, made safe for the parallel
// phase of a check of only some files: there, a checked file may need the
// type of a declaration of a file not checked that isn't inferred up front
// (Options.Infer), which that file's checker infers, one goroutine at a
// time, as a checker is used by one at a time.
func (c *Checker) lazily(resolved *bool, infer func()) func() {
	return func() {
		if l := c.u.late; l != nil && !c.u.only[c.file] {
			defer l.lock()()
			if *resolved {
				return
			}
		}
		infer()
	}
}

// Inferred infers the omitted return type of function f, or the type of
// the property f is an accessor of, if a check of only some files
// (Options.Only) left it uninferred: a declaration of a file not checked
// that no checked file needed, as one a called function overrides, whose
// type a description of the call names.
func Inferred(f *types.FunSym) {
	if f.Resolved {
		return
	}
	ensureFun(f)
	if d, ok := f.Decl.(*syntax.FunDecl); ok && d.AccessorOf != nil {
		ensureVar(d.AccessorOf)
	}
}

// ensuredRet returns f's return type, inferred if it is omitted: of a
// file a check of only some files may not have inferred it in.
func ensuredRet(f *types.FunSym) types.Type {
	ensureFun(f)
	return f.Ret
}

func ensureFun(f *types.FunSym) {
	if !f.Resolved && f.Infer != nil {
		f.Infer()
	}
}

// peekFun is ensureFun for a scan of the functions a reference may name,
// which doesn't re-enter one whose return type is being inferred: its
// type is unknown to the scan, and only the reference resolving to it is
// a recursive problem, as kotlinc's fold(0, ::foo) in foo's own body,
// which another foo fits, isn't.
func peekFun(f *types.FunSym) {
	if !f.InProgress {
		ensureFun(f)
	}
}

func ensureVar(v *types.VarSym) {
	if !v.Resolved && v.Infer != nil {
		v.Infer()
	}
}

// inferFun checks an expression-bodied function to find its return type.
// It can run re-entrantly when one inferred function calls another.
func (c *Checker) inferFun(d *syntax.FunDecl) {
	sym := d.Sym
	if sym.InProgress {
		// A reference re-entered it: the reference reports it
		// (recursiveFunRef), or else, at the end, the declaration.
		sym.Reentered++
		sym.Ret = types.InvalidType
		return
	}
	sym.InProgress = true
	if d.Property == "" {
		// A getter's inference is its property's.
		savedInferring := c.inferring
		c.inferring = sym
		defer func() { c.inferring = savedInferring }()
	}
	before := c.u.reentries.Load()
	savedFrom := c.inferFrom
	c.inferFrom = before + 1
	defer func() { c.inferFrom = savedFrom }()
	saved := c.state
	c.checkFun(d, sym.Owner)
	c.done[d] = true
	c.state = saved
	sym.InProgress = false
	sym.Resolved = true
	c.patchUnitRefCalls(sym)
	c.checkNotAllowedRets(d)
	if sym.Reentered > 0 && sym.ReentryReported == 0 {
		c.errorf(d.P, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the return type of '%s'", d.Name)
	}
	sym.Cyclic = c.u.reentries.Load() > before && sym.Ret.K == types.Invalid
	c.markPrivateToThis(d, sym.Owner)
	if d.Operator && d.Ret == nil && d.Name == "of" {
		c.operatorOfReturn(d, sym.Owner, sym.CompanionBlock)
	} else if d.Operator && d.Ret == nil && !c.hasErrorAt(d.P, "'operator' modifier") {
		c.operatorReturn(d, sym.Owner)
	}
	if d.Property == "" {
		c.implicitNothingRet(d)
	}
}

// implicitNothingRet reports an expression-bodied function whose inferred
// return type is Nothing, as kotlinc's IMPLICIT_NOTHING_RETURN_TYPE: it
// never returns, which kotlinc wants written. An override's is its
// overridden function's.
func (c *Checker) implicitNothingRet(d *syntax.FunDecl) {
	if d.Ret == nil && d.ExprBody != nil && !d.Override && d.Sym.Ret.K == types.Nothing {
		c.errorf(d.P, "IMPLICIT_NOTHING_RETURN_TYPE", "return type 'Nothing' needs to be specified explicitly")
	}
}

func (c *Checker) inferProp(d *syntax.PropDecl) {
	sym := d.Sym
	if sym.InProgress {
		// As in inferFun, recursiveVarRef reports it.
		sym.Reentered++
		sym.Type = types.InvalidType
		return
	}
	sym.InProgress = true
	savedInferring := c.inferring
	c.inferring = sym
	defer func() { c.inferring = savedInferring }()
	before := c.u.reentries.Load()
	savedFrom := c.inferFrom
	c.inferFrom = before + 1
	defer func() { c.inferFrom = savedFrom }()
	saved := c.state
	if d.Getter != nil && d.Init == nil {
		// val x get() = ...: the type is the getter's.
		restore := getterKeepsAnon(d, sym.Owner)
		c.inferFun(d.Getter)
		restore()
		sym.Type = d.Getter.Sym.Ret
		unitGetter(d.Getter.Sym)
	} else {
		c.checkPropInit(d, sym.Owner)
		if d.Getter != nil {
			d.Getter.Sym.Ret, d.Getter.Sym.Resolved = sym.Type, true
			unitGetter(d.Getter.Sym)
			c.getterRetType(d)
		}
	}
	if d.Setter != nil {
		d.Setter.Sym.Params[0].Type = sym.Type
		c.setterParamType(d)
	}
	if d.Type == nil && d.DelegateOf == nil && !d.Override && sym.Type.K == types.Nothing {
		// As implicitNothingRet, kotlinc's IMPLICIT_NOTHING_PROPERTY_TYPE.
		c.errorf(d.P, "IMPLICIT_NOTHING_PROPERTY_TYPE", "property type 'Nothing' needs to be specified explicitly")
	}
	c.done[d] = true
	c.state = saved
	sym.InProgress = false
	sym.Resolved = true
	// A delegate's field, x$delegate, re-entered through x's getter, is
	// reported as x.
	if sym.Reentered > 0 && sym.ReentryReported == 0 && (d.DelegateOf == nil || d.DelegateOf.Sym.ReentryReported == 0) {
		c.errorf(d.P, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the type of '%s'", d.Name)
	}
	sym.RanIntoCycle = c.u.reentries.Load() > before
	sym.Cyclic = sym.RanIntoCycle && sym.Type.K == types.Invalid
	c.markPrivateToThis(d, sym.Owner)
}

// reportsRecursion reports whether a reference at the checker's position
// to a declaration whose inference is in progress (or, if cyclic, left an
// error for a cycle) is reported.
func (c *Checker) reportsRecursion(inProgress, cyclic bool) bool {
	if inProgress {
		return true
	}
	return cyclic && c.inferFrom > 0 && c.u.reentries.Load() >= c.inferFrom
}

// recursiveFunRef reports a reference at p to function f, resolved with
// ensureFun, that re-entered the inference of its return type, or whose
// return type that inference left an error for a cycle, as kotlinc
// reports each reference in a cycle of omitted types.
func (c *Checker) recursiveFunRef(f *types.FunSym, p syntax.Pos) {
	if c.reportsRecursion(f.InProgress && !f.Resolved, f.Cyclic) {
		f.ReentryReported++
		if f.InProgress {
			c.u.reentries.Add(1)
		}
		if c.recursiveRef(p) {
			return
		}
		c.errorf(p, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the return type of '%s'", f.Name)
	}
}

// recursiveCallOrRef is recursiveFunRef for call x of f, unless x is a
// callable reference's call whose expected function type returns Unit:
// as K2 adapts such a reference, coercing its result to Unit, it doesn't
// need the return type of f, whose inference may be in progress, so
// fun f(vararg xs: Int) = xs.forEach(::f) compiles. Not one whose
// expected result is a type variable, as map's R in
// fun g(x: Int) = listOf(x).map(::g).
func (c *Checker) recursiveCallOrRef(x *syntax.Call, f *types.FunSym) {
	if x.FromRef && f.InProgress && !f.Resolved && c.refWant != nil {
		if r := c.refWant.ret; r.K == types.Unit && !r.N && len(f.TypeParams) == 0 {
			f.ReentryReported++ // nothing to report at the declaration
			c.u.unitRefCallsMu.Lock()
			if c.u.unitRefCalls == nil {
				c.u.unitRefCalls = map[*types.FunSym][]*syntax.Call{}
			}
			c.u.unitRefCalls[f] = append(c.u.unitRefCalls[f], x)
			c.u.unitRefCallsMu.Unlock()
			return
		}
	}
	c.recursiveFunRef(f, x.P)
}

// patchUnitRefCalls gives the calls that recursiveCallOrRef let through
// for function f, whose return type is now inferred, that type: they
// were checked with an error type, which the code they are in, as an
// inlined forEach's lambda, would otherwise generate as no value.
func (c *Checker) patchUnitRefCalls(f *types.FunSym) {
	c.u.unitRefCallsMu.Lock()
	calls := c.u.unitRefCalls[f]
	delete(c.u.unitRefCalls, f)
	c.u.unitRefCallsMu.Unlock()
	for _, x := range calls {
		if x.T.K == types.Invalid {
			x.SetType(f.Ret)
		}
	}
}

// recursiveVarRef is recursiveFunRef for a property. A delegated
// property's field, read by its getter, is reported as the property.
func (c *Checker) recursiveVarRef(v *types.VarSym, p syntax.Pos) {
	if d, ok := v.Decl.(*syntax.PropDecl); ok && d.Type != nil {
		return // only its backing field's type is inferred
	}
	if d, ok := v.Decl.(*syntax.PropDecl); ok && d.Field != nil && d.Field.DelegateOf == d {
		// Read in its own delegate, by lazy { x }: reported here, not
		// at the delegate, as kotlinc reports it.
		if f := d.Field.Sym; f != nil && f.InProgress && !f.Resolved {
			f.ReentryReported++
			v.ReentryReported++
			c.u.reentries.Add(1)
			if c.recursiveRef(p) {
				return
			}
			c.errorf(p, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the type of '%s'", v.Name)
			return
		}
	}
	// A property its inference left an error for a cycle is reported in
	// the inference of another one too, as kotlinc reports its type, the
	// error: val z = y.a, for an a = y in y's object.
	if (c.reportsRecursion(v.InProgress && !v.Resolved, v.Cyclic) || v.Cyclic && c.inferFrom > 0) && !strings.Contains(v.Name, "$delegate") {
		v.ReentryReported++
		if v.InProgress {
			c.u.reentries.Add(1)
		}
		if c.recursiveRef(p) {
			return
		}
		c.errorf(p, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the type of '%s'", v.Name)
	}
}

// recursiveRef reports the use at p of a function or property whose
// type is being inferred if it is that of the callable reference that a
// call's argument is (argRef), map(::f): as K2, the reference's
// candidate, whose type is the error for the cycle, doesn't fit.
func (c *Checker) recursiveRef(p syntax.Pos) bool {
	r := c.argRef
	if r == nil || r.Ref == nil || p != r.P {
		return false
	}
	c.errorf(r.Ref.NameP, "INAPPLICABLE_CANDIDATE", "inapplicable candidate: %s, whose type is being inferred", refString(r.Ref))
	return true
}

// recursiveRead reports an expression whose value is that of x, a
// reference to a property whose inference x re-entered, as kotlinc
// reports the expression, whose type is then the error for the cycle, as
// well as the reference. These are a delegate, by x, and x++. n is the
// number of the checker's errors before x was checked. A property already
// inferred, whose type is the error, is not reported again.
func (c *Checker) recursiveRead(x syntax.Expr, n int) {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Sym == nil {
		return
	}
	d, ok := id.Sym.Decl.(*syntax.PropDecl)
	if !ok || d.Type != nil {
		return
	}
	v := id.Sym
	if d.Field != nil && d.Field.DelegateOf == d && d.Field.Sym != nil {
		v = d.Field.Sym // a delegated property's type is its delegate's
	}
	if !v.InProgress || v.Resolved {
		return
	}
	// x++ in x's own initializer is reported at x's declaration, not at
	// x, which x++ also writes.
	reported := id.Sym.Reentered > 0
	for _, e := range c.errs[n:] {
		reported = reported || e.Name == "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM" && e.Pos == x.Pos()
	}
	if reported {
		c.errorf(x.Pos(), "RECURSION_IN_IMPLICIT_TYPES", "recursion in implicit types")
	}
}

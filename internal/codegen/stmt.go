package codegen

import (
	"math"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// block generates a block. If value, the last statement's value is left
// on the stack as type want.
func (g *gen) block(b *syntax.Block, want types.Type, value bool) {
	scope := g.code.Scope()
	pushed := false
	for i, s := range b.Stmts {
		g.line(syntax.StmtPos(s))
		if value && i == len(b.Stmts)-1 {
			if es, ok := s.(*syntax.ExprStmt); ok && !statementOnly(es.X) {
				g.exprAs(es.X, want)
				pushed = true
				break
			}
		}
		g.stmt(s)
	}
	if value && !pushed && g.code.Reachable() {
		// A block that ends with a declaration, an assignment or an if
		// without else has the value Unit, as in when (t) { 1 -> x = y;
		// else -> z }, or a lambda { if (c) x = y } that returns Any.
		g.coerce(types.UnitType, want)
	}
	g.code.EndScope(scope)
}

// statementOnly reports whether x, a block's last statement, has no
// value of its own: an if without else, or a when that the checker
// checked as a statement.
func statementOnly(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.If:
		return x.Else == nil
	case *syntax.When:
		return x.T.K == types.Invalid
	}
	return false
}

// named gives a variable's local its name in the LocalVariableTable,
// except for the checker's temporaries: in the copy of an inline
// function, with $iv for each copy it is in.
func (g *gen) named(v *types.VarSym) {
	if g.noLines == 0 && v.Name != "" && v.Name != "_" && !strings.HasPrefix(v.Name, "$") && !strings.HasPrefix(v.Name, "<") {
		g.code.NameLocal(g.slot(v), g.ivName(v.Name))
	}
}

// line records that the code from here on comes from the line of p: in
// the copy of an inline function, the line its SMAP maps to it.
func (g *gen) line(p syntax.Pos) {
	if g.noLines == 0 {
		g.code.Line(g.lineOf(p))
	}
}

func (g *gen) stmt(s syntax.Stmt) {
	if g.sm != nil {
		// In a state machine, the temporaries of a statement are dead
		// after it, so suspension points don't save them. A variable it
		// declares isn't one, though in the copy of an inline function
		// it has no name.
		from := g.code.MaxLocals()
		defer func() {
			g.code.RetireTemps(from)
			if v, ok := s.(*syntax.VarStmt); ok {
				for _, sym := range []*types.VarSym{v.Sym, v.DelegateSym} {
					if sym != nil && g.slot(sym) >= from {
						g.code.Unretire(g.slot(sym))
					}
				}
			}
		}()
	}
	switch s := s.(type) {
	case *syntax.ExprStmt:
		g.exprStmt(s.X)
	case *syntax.VarStmt:
		if s.Delegate != nil {
			// A local delegated property: only its delegate is stored.
			d := s.DelegateSym
			g.setSlot(d, g.code.AllocLocal(desc(d.Type)))
			if g.noLines == 0 {
				g.code.NameLocal(g.slot(d), g.ivName(s.Sym.Name+"$delegate"))
			}
			g.exprAs(s.Delegate, d.Type)
			g.code.Local(storeOp(d.Type), g.slot(d))
			break
		}
		if s.Unnamed && s.Init != nil {
			// val _ = e has no storage: e is evaluated, as kotlinc,
			// converted to the declared type, and its value dropped.
			g.exprAs(s.Init, s.Sym.Type)
			g.pop(s.Sym.Type)
			break
		}
		if s.Sym.UnitLocal() {
			if s.Init != nil {
				g.exprAs(s.Init, types.UnitType)
			}
			break
		}
		if s.Sym.Boxed() {
			g.declareBox(s)
			break
		}
		if p, ok := g.webPrim(s.Sym); ok {
			// A web's, kept as the primitive (see srcWeb).
			g.setSlot(s.Sym, g.code.AllocLocal(desc(p)))
			g.named(s.Sym)
			if s.Init != nil {
				g.webExpr(s.Init, p)
				g.code.Local(storeOp(p), g.slot(s.Sym))
			}
			break
		}
		g.setSlot(s.Sym, g.code.AllocLocal(desc(s.Sym.Type)))
		g.named(s.Sym)
		if s.Lateinit {
			g.code.Op(cf.ACONST_NULL) // null until assigned, as with kotlinc
			g.code.Local(cf.ASTORE, g.slot(s.Sym))
			break
		}
		if s.Init == nil {
			break // assigned later
		}
		g.exprAs(s.Init, s.Sym.Type)
		if !s.Mutable && g.knownNonNull(s.Init) {
			g.markNonNull(s.Sym)
		}
		if size(s.Sym.Type) > 0 {
			g.code.Local(storeOp(s.Sym.Type), g.slot(s.Sym))
		}
	case *syntax.Destructure:
		for _, vs := range s.Stmts {
			g.stmt(vs)
		}
	case *syntax.Assign:
		g.assign(s)
	case *syntax.LocalFun:
		g.localFun(s)
	case *syntax.While:
		// A loop in an expression, a when's branch that is an argument,
		// starts with the stack in locals: see spillStack.
		spilled, _ := g.spillStack()
		// In a replace group if the checker says so: see composeFlow.
		g.grouped(s.Group, g.siteKey(s.P, "loop", 0), func() { g.while(s) })
		g.unspill(spilled, "V")
	case *syntax.For:
		spilled, _ := g.spillStack()
		scope := g.code.Scope()
		g.grouped(s.Group, g.siteKey(s.P, "loop", 0), func() { g.forLoop(s) })
		g.code.EndScope(scope)
		g.unspill(spilled, "V")
	case *syntax.Block:
		g.block(s, types.UnitType, false)
	}
}

// while generates a while or do-while loop.
func (g *gen) while(s *syntax.While) {
	if s.Do {
		// The body, then the condition, which jumps back to it.
		top, cont, exit := cf.NewLabel(), cf.NewLabel(), cf.NewLabel()
		g.code.Place(top)
		// A break or continue in the condition is the do-while's own.
		g.pushLoop(s, exit, cont)
		g.loopBody(func() { g.stmts(s.Body.Stmts) })
		g.pushLoop(s, exit, cont)
		g.code.Place(cont)
		g.line(s.Cond.Pos())
		g.cond(s.Cond, top, true)
		g.loops = g.loops[:len(g.loops)-1]
		g.code.Place(exit)
		return
	}
	top, exit := cf.NewLabel(), cf.NewLabel()
	g.code.Place(top)
	g.line(s.P)
	g.cond(s.Cond, exit, false)
	g.pushLoop(s, exit, top)
	g.loopBody(func() { g.block(s.Body, types.UnitType, false) })
	g.code.Jump(cf.GOTO, top)
	g.code.Place(exit)
}

// exprStmt generates an expression and discards its value.
func (g *gen) exprStmt(x syntax.Expr) {
	switch x := x.(type) {
	case *syntax.If:
		g.ifStmt(x)
		return
	case *syntax.When:
		g.when(x, types.UnitType, false)
		return
	case *syntax.Try:
		g.try(x, types.UnitType, false)
		return
	case *syntax.Unary:
		if x.Op == syntax.INC || x.Op == syntax.DEC {
			if x.Stmts != nil {
				g.stmts(x.Stmts) // x = x.inc()
				return
			}
			g.incDec(x)
			return
		}
	}
	if call, ok := x.(*syntax.Call); ok && call.Sym != nil && call.Sym.Suspend && call.T.K != types.Unit && call.T.K != types.Nothing {
		saved := g.unusedSuspend
		g.unusedSuspend, g.leftObject = call, false
		g.expr(x)
		g.unusedSuspend = saved
		if g.leftObject {
			g.leftObject = false
			g.code.Op(cf.POP)
			return
		}
	} else {
		g.expr(x)
	}
	if _, ok := g.uncastErased(); ok {
		g.code.Op(cf.POP)
		return
	}
	g.pop(x.Type())
}

func (g *gen) pop(t types.Type) {
	switch size(t) {
	case 1:
		g.code.Op(cf.POP)
	case 2:
		g.code.Op(cf.POP2)
	}
}

// ifStmt generates an if whose value is unused. Its branches run in
// replace groups if the checker says so, a missing else in an empty one.
func (g *gen) ifStmt(x *syntax.If) {
	els, end := cf.NewLabel(), cf.NewLabel()
	g.cond(x.Cond, els, false)
	g.grouped(x.Groups, g.siteKey(x.P, "if", 0), func() { g.block(x.Then, types.UnitType, false) })
	if x.Else == nil && !x.Groups {
		g.code.Place(els)
		return
	}
	g.code.Jump(cf.GOTO, end)
	g.code.Place(els)
	g.grouped(x.Groups, g.siteKey(x.P, "if", 1), func() {
		if x.Else != nil {
			g.block(x.Else, types.UnitType, false)
		}
	})
	g.code.Place(end)
}

// forEach generates a loop over a collection: it calls iterator(), then
// hasNext() and next() for each element. A loop over an iterator uses it.
func (g *gen) forEach(s *syntax.For) {
	if s.Iter != nil {
		g.suspendOperator(s.Iter, s.Range.Type().NonNull(), func() { g.expr(s.Range) })
		g.coerce(types.JVMRet(s.Iter), s.IterT)
	} else {
		g.expr(s.Range)
		g.coerce(s.Range.Type(), s.IterT)
	}
	it := g.code.AllocLocal(desc(s.IterT))
	g.code.Local(cf.ASTORE, it)
	g.setSlot(s.Sym, g.code.AllocLocal(desc(s.Sym.Type)))
	g.named(s.Sym)
	top, exit := cf.NewLabel(), cf.NewLabel()
	g.code.Place(top)
	g.line(s.P)
	g.suspendOperator(s.HasNext, s.IterT, func() { g.code.Local(cf.ALOAD, it) })
	g.coerce(types.JVMRet(s.HasNext), types.BoolType)
	g.code.Jump(cf.IFEQ, exit)
	g.suspendOperator(s.Next, s.IterT, func() { g.code.Local(cf.ALOAD, it) })
	g.coerce(types.JVMRet(s.Next), s.Sym.Type)
	g.storeLoopVar(s.Sym)
	g.pushLoop(s, exit, top)
	g.loopBody(func() { g.block(s.Body, types.UnitType, false) })
	g.code.Jump(cf.GOTO, top)
	g.code.Place(exit)
}

// storeLoopVar stores the element on the stack in loop variable v. A
// Unit one, as a List<Unit>'s, has no local: its reads are Unit.
func (g *gen) storeLoopVar(v *types.VarSym) {
	if size(v.Type) > 0 {
		g.code.Local(storeOp(v.Type), g.slot(v))
	}
}

// forCalls generates a loop over a collection whose iterator(), hasNext()
// and next() the checker resolved as calls: IterVar holds the iterator.
func (g *gen) forCalls(s *syntax.For) {
	g.stmt(s.IterVar)
	g.setSlot(s.Sym, g.code.AllocLocal(desc(s.Sym.Type)))
	g.named(s.Sym)
	top, exit := cf.NewLabel(), cf.NewLabel()
	g.code.Place(top)
	g.line(s.P)
	g.exprAs(s.HasNextX, types.BoolType)
	g.code.Jump(cf.IFEQ, exit)
	g.exprAs(s.NextX, s.Sym.Type)
	g.storeLoopVar(s.Sym)
	g.pushLoop(s, exit, top)
	g.loopBody(func() { g.block(s.Body, types.UnitType, false) })
	g.code.Jump(cf.GOTO, top)
	g.code.Place(exit)
}

// invokeOperator calls an operator function without parameters on a
// receiver of type rt on the stack: a method, or a top-level extension.
func (g *gen) invokeOperator(f *types.FunSym, rt types.Type) {
	if f.Ext {
		g.coerce(rt, f.Recv)
		g.invokeStatic(f.Facade, f, nil, false)
		return
	}
	g.invokeOperatorMember(f, rt)
}

// invokeOperatorMember calls member f on a receiver of type rt on the
// stack: for a value class of the program unboxed, its static method,
// which takes the value first.
func (g *gen) invokeOperatorMember(f *types.FunSym, rt types.Type) {
	if f.Impl && f.Inline == nil {
		// A class-path value class's: a static method, also taking the
		// value first, as UIntArray's iterator-impl.
		g.invokeStatic(f.Facade, f, nil, false)
		return
	}
	if o := f.Owner; o != nil && o.Value && f.Desc == "" && o.Underlying != nil && types.Unboxed(rt) {
		g.code.Invoke(cf.INVOKESTATIC, o.Name, f.JVM(), "("+desc(o.Underlying.Type)+funDesc(f)[1:])
		return
	}
	if g.inheritedImplGet(f, rt) {
		return
	}
	g.boxReceiver(rt)
	g.invokeJava(f, rt)
}

// pushLoop records loop s, whose break jumps to brk and continue to cont,
// for the jumps in its body.
func (g *gen) pushLoop(s syntax.Stmt, brk, cont *cf.Label) {
	g.loops = append(g.loops, loopLabels{node: s, brk: brk, cont: cont, depth: g.code.Depth(), groups: g.groupDepth()})
}

// loopBody generates the body of the loop pushLoop recorded last, with
// body, each run in a replace group if the checker says so, and forgets
// the loop.
func (g *gen) loopBody(body func()) {
	s := g.loops[len(g.loops)-1].node
	group := false
	switch s := s.(type) {
	case *syntax.While:
		group = s.BodyGroup
	case *syntax.For:
		group = s.BodyGroup
	}
	g.grouped(group, g.siteKey(syntax.StmtPos(s), "loop", 1), body)
	g.loops = g.loops[:len(g.loops)-1]
}

// stmts generates statements that a rewrite made.
func (g *gen) stmts(ss []syntax.Stmt) {
	for _, s := range ss {
		g.stmt(s)
	}
}

func (g *gen) forLoop(s *syntax.For) {
	if s.IterVar != nil {
		g.forCalls(s)
		return
	}
	if p := g.progression(s.Range); p != nil && s.Sym.Type == p.t {
		switch {
		case p.step != nil:
			g.forStepped(s, p.first, p.last, p.op, p.step, p.t.K == types.Long, p.reverse)
		case p.t.K == types.Long:
			g.forLongRange(s, p.first, p.last, p.op)
		default:
			g.forIntRange(s, p.first, p.last, p.op)
		}
		return
	}
	if s.HasNext != nil {
		if g.forProgression(s) {
			return
		}
		g.forEach(s)
		return
	}
	if s.Range.Type().NonNull().IsArray() {
		g.forArray(s)
		return
	}
	if s.Range.Type().NonNull() == types.StringType {
		g.forString(s)
		return
	}
	r := s.Range.(*syntax.Binary)
	op, step := r.Op, syntax.Expr(nil)
	if op == syntax.STEP {
		step = r.Y
		r = r.X.(*syntax.Binary)
		op = r.Op
	}
	if step != nil {
		g.forStepped(s, operand{x: r.X}, operand{x: r.Y}, op, step, s.Sym.Type.K == types.Long, false)
		return
	}
	if s.Sym.Type.K == types.Long {
		g.forLongRange(s, operand{x: r.X}, operand{x: r.Y}, op)
		return
	}
	g.forIntRange(s, operand{x: r.X}, operand{x: r.Y}, op)
}

// forIntRange generates a for loop over the Int range from first to last
// of op, which is RANGE, RANGE_LT, UNTIL or DOWN_TO.
func (g *gen) forIntRange(s *syntax.For, first, last operand, op syntax.Kind) {
	i := g.code.AllocLocal("I")
	g.setSlot(s.Sym, i)
	g.named(s.Sym)
	g.operand(first, types.IntType)
	g.code.Local(cf.ISTORE, i)
	// As kotlinc does, a constant or a val's value is the bound itself;
	// anything else is computed once, into a local.
	var loadEnd func()
	if v, ok := constOf(last.x, 0); ok && last.x.Type().K == types.Int {
		loadEnd = func() { g.code.Iconst(int32(v.(int64))) }
	} else if p := stableLocal(last.x); p != nil {
		loadEnd = func() { g.loadStorage(p) }
	} else if last.x == nil && last.konst != nil {
		v := *last.konst
		loadEnd = func() { g.code.Iconst(v) }
	} else {
		end := g.code.AllocLocal("I")
		g.operand(last, types.IntType)
		g.code.Local(cf.ISTORE, end)
		loadEnd = func() { g.code.Local(cf.ILOAD, end) }
	}
	top, cont, exit := cf.NewLabel(), cf.NewLabel(), cf.NewLabel()
	// exitOp leaves the loop when i is past end.
	var exitOp byte
	switch op {
	case syntax.RANGE:
		exitOp = cf.IF_ICMPGT
	case syntax.RANGE_LT, syntax.UNTIL:
		exitOp = cf.IF_ICMPGE
	case syntax.DOWN_TO:
		exitOp = cf.IF_ICMPLT
	}
	inc := 1
	if op == syntax.DOWN_TO {
		inc = -1
	}
	// Inclusive ranges test for the last element before incrementing, so a
	// range ending at Int.MAX_VALUE does not overflow.
	inclusive := op == syntax.RANGE || op == syntax.DOWN_TO
	if inclusive {
		g.code.Local(cf.ILOAD, i)
		loadEnd()
		g.code.Jump(exitOp, exit)
		g.code.Place(top)
	} else {
		g.code.Place(top)
		g.code.Local(cf.ILOAD, i)
		loadEnd()
		g.code.Jump(exitOp, exit)
	}
	g.pushLoop(s, exit, cont)
	g.loopBody(func() { g.block(s.Body, types.UnitType, false) })
	g.code.Place(cont)
	g.line(s.P)
	if inclusive {
		g.code.Local(cf.ILOAD, i)
		loadEnd()
		g.code.Jump(cf.IF_ICMPEQ, exit)
	}
	g.code.Iinc(i, inc)
	g.code.Jump(cf.GOTO, top)
	g.code.Place(exit)
}

// forLongRange generates a for loop over a Long range, as forLoop does
// over an Int range, with the bound in a local.
func (g *gen) forLongRange(s *syntax.For, first, last operand, op syntax.Kind) {
	i := g.code.AllocLocal("J")
	g.setSlot(s.Sym, i)
	g.named(s.Sym)
	g.operand(first, types.LongType)
	g.code.Local(cf.LSTORE, i)
	end := g.code.AllocLocal("J")
	g.operand(last, types.LongType)
	g.code.Local(cf.LSTORE, end)
	top, cont, exit := cf.NewLabel(), cf.NewLabel(), cf.NewLabel()
	// i compared with end: exitOp leaves the loop.
	cmp := func(exitOp byte) {
		g.code.Local(cf.LLOAD, i)
		g.code.Local(cf.LLOAD, end)
		g.code.Op(cf.LCMP)
		g.code.Jump(exitOp, exit)
	}
	var exitOp byte
	switch op {
	case syntax.RANGE:
		exitOp = cf.IFGT
	case syntax.RANGE_LT, syntax.UNTIL:
		exitOp = cf.IFGE
	case syntax.DOWN_TO:
		exitOp = cf.IFLT
	}
	inclusive := op == syntax.RANGE || op == syntax.DOWN_TO
	if inclusive {
		cmp(exitOp)
		g.code.Place(top)
	} else {
		g.code.Place(top)
		cmp(exitOp)
	}
	g.pushLoop(s, exit, cont)
	g.loopBody(func() { g.block(s.Body, types.UnitType, false) })
	g.code.Place(cont)
	g.line(s.P)
	if inclusive {
		cmp(cf.IFEQ)
	}
	g.code.Local(cf.LLOAD, i)
	g.code.Lconst(1)
	if op == syntax.DOWN_TO {
		g.code.Op(cf.LSUB)
	} else {
		g.code.Op(cf.LADD)
	}
	g.code.Local(cf.LSTORE, i)
	g.code.Jump(cf.GOTO, top)
	g.code.Place(exit)
}

// forStepped generates a for loop over range r with a step, an Int or a
// Long one, as kotlinc does: the step must be positive, an exclusive bound
// becomes an inclusive one, and the loop ends at the progression's last
// element, which getProgressionLastElement computes, so that it does not
// overflow. If reverse is set, the loop counts from that last element
// back to first, with the opposite step, as kotlinc does for reversed().
func (g *gen) forStepped(s *syntax.For, first, lastBound operand, op syntax.Kind, step syntax.Expr, long, reverse bool) {
	t, d, load, store, add, sub, neg, rem := types.IntType, "I", byte(cf.ILOAD), byte(cf.ISTORE), byte(cf.IADD), byte(cf.ISUB), byte(cf.INEG), byte(cf.IREM)
	if long {
		t, d, load, store, add, sub, neg, rem = types.LongType, "J", cf.LLOAD, cf.LSTORE, cf.LADD, cf.LSUB, cf.LNEG, cf.LREM
	}
	local := func(o operand) int {
		slot := g.code.AllocLocal(d)
		g.operand(o, t)
		g.code.Local(store, slot)
		return slot
	}
	i := local(first)
	last, st := local(lastBound), local(operand{x: step})
	exit := cf.NewLabel()
	// cmpJump compares the values pushed and jumps to l on op, one of
	// IF_ICMPxx.
	cmpJump := func(op byte, l *cf.Label) {
		if long {
			g.code.Op(cf.LCMP)
			op -= cf.IF_ICMPEQ - cf.IFEQ
		}
		g.code.Jump(op, l)
	}
	zero := func() {
		if long {
			g.code.Lconst(0)
		} else {
			g.code.Iconst(0)
		}
	}
	if v, _ := constOf(step, 0); !isPositive(v) {
		ok := cf.NewLabel()
		g.code.Local(load, st)
		zero()
		cmpJump(cf.IF_ICMPGT, ok)
		// As kotlinc's for loops, which throw rather than call the
		// standard library's checkStepIsPositive.
		g.code.New("java/lang/IllegalArgumentException")
		g.code.Op(cf.DUP)
		g.concat([]concatItem{
			constItem("Step must be positive, was: "),
			valueItem(t, func() { g.code.Local(load, st) }),
			constItem("."),
		}, false)
		g.code.Invoke(cf.INVOKESPECIAL, "java/lang/IllegalArgumentException", "<init>", "(Ljava/lang/String;)V")
		g.code.Op(cf.ATHROW)
		g.code.Place(ok)
	}
	if op == syntax.RANGE_LT || op == syntax.UNTIL {
		// Nothing is below MIN_VALUE.
		g.code.Local(load, last)
		if long {
			g.code.Lconst(math.MinInt64)
		} else {
			g.code.Iconst(math.MinInt32)
		}
		cmpJump(cf.IF_ICMPEQ, exit)
		g.code.Local(load, last)
		if long {
			g.code.Lconst(1)
		} else {
			g.code.Iconst(1)
		}
		g.code.Op(sub)
		g.code.Local(store, last)
	}
	if g.shared.opts.Stdlib {
		g.code.Local(load, i)
		g.code.Local(load, last)
		g.code.Local(load, st)
		if op == syntax.DOWN_TO {
			g.code.Op(neg)
		}
		g.code.Invoke(cf.INVOKESTATIC, "kotlin/internal/ProgressionUtilKt", "getProgressionLastElement", "("+d+d+d+")"+d)
		g.code.Local(store, last)
	} else {
		// getProgressionLastElement's arithmetic: last moves towards i
		// by the difference of i and last modulo the step.
		mod := func() { // the value on the stack modulo st, from 0
			ok := cf.NewLabel()
			g.code.Local(load, st)
			g.code.Op(rem)
			if long {
				g.code.Op(cf.DUP2)
				g.code.Lconst(0)
				g.code.Op(cf.LCMP)
			} else {
				g.code.Op(cf.DUP)
			}
			g.code.Jump(cf.IFGE, ok)
			g.code.Local(load, st)
			g.code.Op(add)
			g.code.Place(ok)
		}
		from, to, done := i, last, cf.NewLabel()
		skip := byte(cf.IF_ICMPGE)
		if op == syntax.DOWN_TO {
			from, to, skip = last, i, cf.IF_ICMPLE
		}
		g.code.Local(load, i)
		g.code.Local(load, last)
		cmpJump(skip, done)
		g.code.Local(load, last)
		g.code.Local(load, to)
		mod()
		g.code.Local(load, from)
		mod()
		g.code.Op(sub)
		mod()
		if op == syntax.DOWN_TO {
			g.code.Op(add)
		} else {
			g.code.Op(sub)
		}
		g.code.Local(store, last)
		g.code.Place(done)
	}
	g.code.Local(load, i)
	g.code.Local(load, last)
	if op == syntax.DOWN_TO {
		cmpJump(cf.IF_ICMPLT, exit)
	} else {
		cmpJump(cf.IF_ICMPGT, exit)
	}
	// Reversed, the loop runs from last back to i, the first element.
	down := op == syntax.DOWN_TO
	if reverse {
		i, last, down = last, i, !down
	}
	g.setSlot(s.Sym, i)
	g.named(s.Sym)
	top, cont := cf.NewLabel(), cf.NewLabel()
	g.code.Place(top)
	g.pushLoop(s, exit, cont)
	g.loopBody(func() { g.block(s.Body, types.UnitType, false) })
	g.code.Place(cont)
	g.line(s.P)
	g.code.Local(load, i)
	g.code.Local(load, last)
	cmpJump(cf.IF_ICMPEQ, exit)
	g.code.Local(load, i)
	g.code.Local(load, st)
	if down {
		g.code.Op(sub)
	} else {
		g.code.Op(add)
	}
	g.code.Local(store, i)
	g.code.Jump(cf.GOTO, top)
	g.code.Place(exit)
}

// stableLocal returns the local or parameter that x reads if it is an
// Int, Char or Long val of the function being generated: its value
// can't change.
func stableLocal(x syntax.Expr) *types.VarSym {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Sym == nil || id.Cast {
		return nil
	}
	v := id.Sym
	if (v.Kind != types.Local && v.Kind != types.Param) || v.Mutable || v.Delegate != nil || (v.Type != types.IntType && v.Type != types.CharType && v.Type != types.LongType) {
		return nil
	}
	return v
}

// Assignment.

// arithOp returns the instruction of an arithmetic operator on values of
// type t, which is Int, Long, Float or Double.
func arithOp(t types.Type, op syntax.Kind) byte { return arithOps[op][stackKind(t)] }

// arithOps are the arithmetic instructions, by operator and stackKind.
var arithOps = [...][4]byte{
	syntax.PLUS:    {cf.IADD, cf.LADD, cf.FADD, cf.DADD},
	syntax.MINUS:   {cf.ISUB, cf.LSUB, cf.FSUB, cf.DSUB},
	syntax.STAR:    {cf.IMUL, cf.LMUL, cf.FMUL, cf.DMUL},
	syntax.SLASH:   {cf.IDIV, cf.LDIV, cf.FDIV, cf.DDIV},
	syntax.PERCENT: {cf.IREM, cf.LREM, cf.FREM, cf.DREM},
}

func compoundOp(k syntax.Kind) syntax.Kind {
	switch k {
	case syntax.PLUS_EQ, syntax.INC:
		return syntax.PLUS
	case syntax.MINUS_EQ, syntax.DEC:
		return syntax.MINUS
	case syntax.STAR_EQ:
		return syntax.STAR
	case syntax.SLASH_EQ:
		return syntax.SLASH
	}
	return syntax.PERCENT
}

// lvalue describes how to read and write an assignment target. prepare
// pushes any receiver; for compound assignment it is duplicated first.
type lvalue struct {
	t       types.Type
	prepare func()
	recv    int // stack slots prepare pushed: a receiver, or an array and index
	load    func()
	store   func()
	// reread is set when reading calls an accessor, which ++x and --x
	// call again for their value after storing, as kotlinc does.
	reread bool
	// wide is set with recv 3: the two-word receiver on top of the
	// dispatch receiver, a member extension's of Long or Double, which
	// no instruction duplicates (see dup3).
	wide types.Type
}

// dupRecv duplicates what prepare pushed, for compound assignment.
func (g *gen) dupRecv(lv lvalue) {
	switch lv.recv {
	case 1:
		g.code.Op(cf.DUP)
	case 2:
		g.code.Op(cf.DUP2)
	case 3:
		g.dup3(lv.wide, types.Type{})
	}
}

func (g *gen) lvalue(x syntax.Expr) lvalue {
	switch x := x.(type) {
	case *syntax.Index:
		return g.indexLvalue(x)
	case *syntax.Ident:
		if x.Sym == nil && x.Member != nil {
			return g.lvalue(x.Member) // an implicit receiver's, or a static one
		}
		sym := x.Sym
		t := sym.Type
		switch sym.Kind {
		case types.Local, types.Param:
			if vs, ok := sym.Decl.(*syntax.VarStmt); ok && sym.Delegate != nil {
				// A local delegated var: its delegate's getValue and
				// setValue, which takes the value from a hidden local.
				return lvalue{t: t, prepare: func() {}, reread: true,
					load: func() {
						g.expr(vs.Get)
						g.coerce(vs.Get.T, t)
					},
					store: func() {
						v := vs.ValueSym
						g.setSlot(v, g.code.AllocLocal(desc(t)))
						g.code.Local(storeOp(t), g.slot(v))
						g.expr(vs.Set)
						g.pop(vs.Set.T)
						g.code.Retire(g.slot(v))
					}}
			}
			if sym.Boxed() {
				return lvalue{t: t, recv: boxRecv(sym),
					prepare: func() {
						g.loadStorage(sym)
						g.boxIndex(sym)
					},
					load:  func() { g.boxGet(sym) },
					store: func() { g.boxPut(sym) }}
			}
			return lvalue{t: t, prepare: func() {},
				load:  func() { g.code.Local(loadOp(t), g.slot(sym)) },
				store: func() { g.code.Local(storeOp(t), g.slot(sym)) }}
		case types.BackingField:
			p := sym.Prop
			if p.Kind == types.Global {
				return lvalue{t: t, prepare: func() {},
					load:  func() { g.backingField(p, true) },
					store: func() { g.backingField(p, false) }}
			}
			if p.StaticField() {
				ft := types.FieldType(p)
				return lvalue{t: t, prepare: func() {},
					load: func() { g.backingField(p, true) },
					store: func() {
						g.toField(p, ft)
						g.staticField(cf.PUTSTATIC, p)
					}}
			}
			if sym.OuterOf != nil {
				// The accessor's this, as in ident.
				return lvalue{t: t, prepare: func() { g.loadStorage(sym.OuterOf) }, recv: 1,
					load:  func() { g.outerField(p, false) },
					store: func() { g.outerField(p, true) }}
			}
			if g.fieldElsewhere(p) {
				return lvalue{t: t, prepare: g.loadThis, recv: 1,
					load:  func() { g.outerField(p, false) },
					store: func() { g.outerField(p, true) }}
			}
			return lvalue{t: t, prepare: g.loadThis, recv: 1,
				load:  func() { g.getField(p) },
				store: func() { g.putField(p) }}
		case types.Global:
			return g.globalLvalue(sym)
		case types.Prop:
			recv := g.loadThis
			if o := g.thisClass(); o != nil && !sym.Owner.Value {
				this := func() {
					g.loadThis()
					if !g.thisUnboxed() {
						g.unboxValue(o.This()) // the box, in a lambda's class
					}
				}
				if lv, ok := g.implLvalue(sym, x.T, o.This(), this); ok {
					return lv
				}
			}
			if !sym.Owner.Value {
				recv = func() { g.loadThis(); g.boxThis() } // a value class's, for an inherited property
			}
			return g.propLvalue(sym, x.T, recv, g.thisClass(), true)
		}
	case *syntax.Member:
		if f := x.Field; f != nil && f.Kind == types.Global {
			return g.globalLvalue(f) // a companion block's property, C.x
		}
		if f := x.Field; f != nil {
			// A static field: a Java one, or a @JvmField of an object
			// of the class path.
			owner, t := x.Static.Name, x.T
			return lvalue{t: t, prepare: func() {},
				load: func() {
					g.code.FieldInsn(cf.GETSTATIC, owner, f.Name, desc(f.Type))
					g.coerce(f.Type, t)
				},
				store: func() {
					g.coerce(t, f.Type)
					g.code.FieldInsn(cf.PUTSTATIC, owner, f.Name, desc(f.Type))
				}}
		}
		if f, s := x.Getter, x.Setter; f != nil && f.Ext && s != nil {
			// A var extension property: its accessors take the receiver,
			// after the dispatch receiver of one declared in a class.
			rt, t := x.X.Type(), x.T
			prepare := func() {
				g.expr(x.X)
				g.coerce(rt, f.Recv)
			}
			lv := lvalue{t: t, prepare: prepare, recv: size(f.Recv), reread: true,
				load: func() {
					g.invokeFun(accessorCall(x, f), f, nil)
					g.coerce(types.JVMRet(f), t)
				},
				store: func() {
					g.coerce(t, s.Params[0].Type)
					g.invokeFun(accessorCall(x, s), s, nil)
				}}
			if gd := syntax.SourceInline(f); gd != nil {
				// Accessors with reified type parameters: copies of their
				// bodies, as of calls of inline functions. The value is
				// the setter's argument, from a local.
				get := &syntax.Call{Fun: x, Sym: f, Reified: x.Reified}
				get.P, get.T = x.P, t
				push := func() {}
				if f.Owner != nil {
					// A member's: the copies take the extension receiver
					// under the dispatch receiver, which prepare keeps in
					// locals, for both.
					var recv, disp int
					dt := selfType(f.Owner)
					lv.prepare, lv.recv = func() {
						prepare()
						recv = g.code.AllocLocal(desc(f.Recv))
						g.code.Local(storeOp(f.Recv), recv)
						g.dispatch(x, f.Owner)
						disp = g.code.AllocLocal(desc(dt))
						g.code.Local(storeOp(dt), disp)
					}, 0
					push = func() {
						g.code.Local(loadOp(f.Recv), recv)
						g.code.Local(loadOp(dt), disp)
					}
				}
				lv.load = func() {
					push()
					g.inlineBody(get, gd)
					g.coerce(f.Ret, t)
				}
				lv.store = func() {
					pt := s.Params[0].Type
					g.coerce(t, pt)
					v := &types.VarSym{Name: s.Params[0].Name, Type: pt, Kind: types.Local}
					g.setSlot(v, g.code.AllocLocal(desc(pt)))
					g.code.Local(storeOp(pt), g.slot(v))
					arg := &syntax.Ident{Name: v.Name, Sym: v}
					arg.P, arg.T = x.P, pt
					set := &syntax.Call{Fun: x, Sym: s, Args: []syntax.Expr{arg}, Reified: x.Reified}
					set.P, set.T = x.P, types.UnitType
					push()
					g.inlineBody(set, syntax.SourceInline(s))
					g.pop(s.Ret)
				}
				return lv
			}
			if f.Owner != nil {
				lv.prepare, lv.recv = func() {
					if !f.Static {
						g.dispatch(x, f.Owner)
					}
					prepare()
				}, 1+size(f.Recv)
				if f.Static {
					lv.recv--
				}
				if lv.recv == 3 {
					lv.wide = f.Recv
				}
				lv.load = func() {
					if b := inlineBody(f, nil); b != nil {
						g.inline(b, accessorCall(x, f)) // inline-only, of the class path
					} else {
						g.callMethod(f, f.Owner, f.JVM(), funDesc(f))
					}
					g.coerce(types.JVMRet(f), t)
				}
				lv.store = func() {
					g.coerce(t, s.Params[0].Type)
					if b := inlineBody(s, nil); b != nil {
						g.inline(b, accessorCall(x, s))
						return
					}
					g.callMethod(s, s.Owner, s.JVM(), funDesc(s))
				}
			}
			return lv
		}
		if s, ok := x.X.(*syntax.Super); ok {
			// super.p = v calls the supertype's accessors directly.
			t := x.T.Flex()
			lv := lvalue{t: t, prepare: func() { g.superThis(s) }, recv: 1}
			var get, set *types.FunSym
			if x.Getter != nil {
				get, set = g.superFun(s, x.Getter), g.superFun(s, x.Setter)
			} else {
				get, set = g.superGetter(s, x.Prop), g.superSetter(s, x.Prop)
			}
			lv.load = func() {
				g.invokeSuperBody(s, get)
				g.coerce(types.JVMRet(get), t)
			}
			lv.store = func() {
				g.coerce(t, set.Params[0].Type)
				g.invokeSuperBody(s, set)
				g.pop(types.JVMRet(set))
			}
			return lv
		}
		if f, s := x.Getter, x.Setter; f != nil && s != nil && f.Static && s.Static {
			// A static property: a class path object's @JvmStatic one.
			t := x.T.Flex()
			return lvalue{t: t, prepare: func() {}, reread: true,
				load: func() {
					g.code.Invoke(cf.INVOKESTATIC, f.Owner.Name, f.JVM(), funDesc(f))
					g.coerce(types.JVMRet(f), t)
				},
				store: func() {
					g.coerce(t, s.Params[0].Type)
					g.code.Invoke(cf.INVOKESTATIC, s.Owner.Name, s.JVM(), funDesc(s))
				}}
		}
		if x.Getter != nil {
			// A Java property: getX() and setX(v).
			rt := x.X.Type().NonNull()
			t := x.T.Flex()
			if x.T.P {
				t = t.Nullable() // which may be null: p.x = n for an n: Int?, unchecked
			}
			param := x.Setter.Params[0].Type
			return lvalue{t: t, prepare: func() { g.expr(x.X); g.boxReceiver(rt) }, recv: 1, reread: true,
				load: func() {
					if f := x.Getter; f.Static && !f.Ext {
						// An object's property with a @JvmStatic getter only.
						g.code.Op(cf.POP)
						g.code.Invoke(cf.INVOKESTATIC, f.Owner.Name, f.JVM(), funDesc(f))
					} else {
						g.invokeJava(f, rt)
					}
					g.coerce(types.JVMRet(x.Getter), t)
				},
				store: func() {
					g.coerce(t, param)
					if s := x.Setter; s.Static && !s.Ext {
						// An object's property with a @JvmStatic setter only.
						g.dropUnder(param)
						g.code.Invoke(cf.INVOKESTATIC, s.Owner.Name, s.JVM(), funDesc(s))
					} else {
						g.invokeJava(x.Setter, rt)
					}
					g.pop(types.JVMRet(x.Setter)) // a setter that returns a value
				}}
		}
		if p := x.Prop; p.Kind == types.Global {
			return g.globalLvalue(p)
		}
		this := isThis(x.X)
		recv, cls := func() { g.expr(x.X) }, recvClass(x.X.Type())
		if p := x.Prop; x.X.Type().NonNull().IsParam() && p.Owner != nil && cls != nil && !cls.IsSubclassOf(p.Owner) {
			// A property of another bound than the first, as getMember's.
			recv, cls = func() { g.expr(x.X); g.code.Checkcast(p.Owner.Name) }, p.Owner
		} else if t := x.X.Type(); types.Unboxed(t) && p.Owner != nil && !p.Owner.Value {
			if lv, ok := g.implLvalue(p, x.T, t, recv); ok {
				return lv
			}
			recv = func() { g.expr(x.X); g.boxValue(t) } // an inherited property, of the box
		}
		return g.propLvalue(x.Prop, x.T, recv, cls, this)
	}
	panic("bad assignment target")
}

// implLvalue accesses property p of an interface, whose accessors have
// bodies, on the value of value class vt, unboxed, that recv pushes,
// through the class's static methods for them, as kotlinc does (see
// inheritedImpl). It reports false if p isn't such a property.
func (g *gen) implLvalue(p *types.VarSym, t, vt types.Type, recv func()) (lvalue, bool) {
	if p.Getter == nil || p.Setter == nil || !types.Unboxed(vt) || len(p.Setter.Params) != 1 {
		return lvalue{}, false
	}
	cls := vt.NonNull().C
	gn, gd, ok := g.inheritedImpl(cls, p.Getter)
	sn, sd, ok2 := g.inheritedImpl(cls, p.Setter)
	if !ok || !ok2 {
		return lvalue{}, false
	}
	return lvalue{t: t, prepare: recv, recv: size(cls.Underlying.Type), reread: true,
		load: func() {
			g.code.Invoke(cf.INVOKESTATIC, cls.Name, gn, gd)
			g.coerce(types.JVMRet(p.Getter), t)
		},
		store: func() {
			g.coerce(t, p.Setter.Params[0].Type)
			g.code.Invoke(cf.INVOKESTATIC, cls.Name, sn, sd)
		}}, true
}

// globalLvalue accesses top-level property p: its field, or with a
// setter, a delegated property's accessors.
func (g *gen) globalLvalue(p *types.VarSym) lvalue {
	ft := types.FieldType(p)
	d := desc(ft)
	if p.Setter != nil {
		return lvalue{t: p.Type, prepare: func() {}, reread: true,
			load: func() { g.global(p) },
			store: func() {
				g.toField(p, ft)
				g.invokeHost(p.Facade, p.Setter.JVM(), "("+d+")V", p.InterfaceStatic)
			}}
	}
	if g.globalField(p) {
		return lvalue{t: p.Type, prepare: func() {},
			load: func() {
				g.code.FieldInsn(cf.GETSTATIC, p.FieldClass(), p.Name, d)
				g.coerce(ft, p.Type)
			},
			store: func() {
				g.toField(p, ft)
				g.code.FieldInsn(cf.PUTSTATIC, p.FieldClass(), p.Name, d)
			}}
	}
	set, owner := types.SetterJVM(p), p.Facade
	if p.Private || p.SetterPrivate {
		// The private accessor is in the class of the field: a multi-file
		// class's part.
		g.shared.access[p] |= 2
		set, owner = privateSetter(p), accessorClass(p)
	}
	return lvalue{t: p.Type, prepare: func() {}, reread: true,
		load: func() { g.global(p) },
		store: func() {
			g.toField(p, ft)
			g.invokeHost(owner, set, "("+d+")V", p.InterfaceStatic)
		}}
}

// propLvalue accesses property p as type t, which differs from p's type
// when p's type mentions a type parameter of its class: directly in its
// field where this is the receiver and its accessor allows it, or else
// through the accessors of a receiver of class cls.
func (g *gen) propLvalue(p *types.VarSym, t types.Type, recv func(), cls *types.ClassSym, this bool) lvalue {
	ft := types.FieldType(p)
	lv := lvalue{t: t, prepare: recv, recv: 1}
	switch {
	case this && p.StaticField() && g.directGet(p) && g.directSet(p):
		// An object's field: no receiver.
		lv.prepare, lv.recv = func() {}, 0
		lv.load = func() {
			g.staticField(cf.GETSTATIC, p)
			g.lateinit(p)
			g.coerce(ft, p.Type)
		}
		lv.store = func() {
			g.toField(p, ft)
			g.staticField(cf.PUTSTATIC, p)
		}
	case this && g.directGet(p):
		lv.load = func() {
			g.getField(p)
			g.lateinit(p)
		}
	default:
		lv.load = func() { g.getProp(cls, p) }
		lv.reread = true
	}
	switch {
	case lv.store != nil:
	case this && g.directSet(p):
		lv.store = func() { g.putField(p) }
	default:
		lv.store = func() { g.setProp(cls, p) }
	}
	load, store := lv.load, lv.store
	lv.load = func() {
		load()
		g.coerce(p.Type, t)
	}
	lv.store = func() {
		g.coerce(t, p.Type)
		store()
	}
	return lv
}

// accessCall returns the call of an accessor that x, the read or the
// assignment of a property with context parameters, is, or nil.
func accessCall(x syntax.Expr) *syntax.Call {
	switch x := x.(type) {
	case *syntax.Ident:
		return x.Call
	case *syntax.Member:
		return x.Call
	}
	return nil
}

func (g *gen) assign(s *syntax.Assign) {
	if s.Stmts != nil {
		g.stmts(s.Stmts) // operator calls
		return
	}
	if ix, ok := s.Target.(*syntax.Index); ok && s.Op == syntax.ASSIGN {
		g.call(ix.Call) // x[i] = v is x.set(i, v)
		g.pop(ix.Call.T)
		return
	}
	if call := accessCall(s.Target); call != nil {
		g.call(call) // a property with context parameters: x.setP(v)
		g.pop(call.T)
		return
	}
	if id, ok := s.Target.(*syntax.Ident); ok && id.Sym != nil && s.Op == syntax.ASSIGN {
		if p, ok := g.webPrim(id.Sym); ok {
			// A web's, kept as the primitive (see srcWeb).
			g.webExpr(s.Value, p)
			g.code.Local(storeOp(p), g.slot(id.Sym))
			return
		}
	}
	if id, ok := s.Target.(*syntax.Ident); ok && id.Sym != nil && id.Sym.UnitLocal() {
		g.exprAs(s.Value, types.UnitType)
		return
	}
	lv := g.lvalue(s.Target)
	lv.prepare()
	if s.Op == syntax.ASSIGN {
		g.exprAs(s.Value, lv.t)
		lv.store()
		return
	}
	g.dupRecv(lv)
	lv.load()
	if lv.t.Flex().NonNull() == types.StringType {
		// s + v: the value, on the stack, and v's arguments.
		g.concat(append([]concatItem{{t: lv.t}}, concatItems(s.Value)...), true)
	} else {
		// Computed in the operator's type: c += 1 on a Char adds Ints.
		op := s.OpType
		g.coerce(lv.t, op)
		g.exprAs(s.Value, op)
		g.code.Op(arithOp(op, compoundOp(s.Op)))
		g.convert(op, lv.t.Flex().NonNull())
		g.coerce(lv.t.Flex().NonNull(), lv.t)
	}
	lv.store()
}

// incDecValue generates x++ or ++x as a value: the old or the new value,
// kept below the receiver that the store takes.
func (g *gen) incDecValue(u *syntax.Unary) {
	lv := g.lvalue(u.X)
	lv.prepare()
	reread := u.Prefix && lv.reread
	if reread {
		g.dupRecv(lv) // the receiver of the read after the store
	}
	g.dupRecv(lv)
	lv.load()
	// A platform type's value, boxed, is computed with unboxed.
	t := lv.t.Flex().NonNull()
	if !u.Prefix {
		g.dupBelow(lv, lv.t)
	}
	g.coerce(lv.t, t)
	g.addOne(t, compoundOp(u.Op))
	g.convert(types.Wider(t, t), t) // Byte, Short and Char keep their low bits
	g.coerce(t, lv.t)
	if u.Prefix && !reread {
		g.dupBelow(lv, lv.t)
	}
	lv.store()
	if reread {
		lv.load()
	}
}

// dupBelow duplicates the value of type t on top of the stack below the
// receiver slots of lv.
func (g *gen) dupBelow(lv lvalue, t types.Type) {
	wide := size(t) == 2
	switch {
	case lv.recv == 0 && !wide:
		g.code.Op(cf.DUP)
	case lv.recv == 0:
		g.code.Op(cf.DUP2)
	case lv.recv == 1 && !wide:
		g.code.Op(cf.DUP_X1)
	case lv.recv == 1:
		g.code.Op(cf.DUP2_X1)
	case lv.recv == 3:
		g.dup3(lv.wide, t)
	case !wide:
		g.code.Op(cf.DUP_X2)
	default:
		g.code.Op(cf.DUP2_X2)
	}
}

// addOne adds or subtracts 1, as op is PLUS or MINUS, from the value of
// type t on top of the stack.
func (g *gen) addOne(t types.Type, op syntax.Kind) {
	switch t.K {
	case types.Long:
		g.code.Lconst(1)
	case types.Float:
		g.code.Fconst(1)
	case types.Double:
		g.code.Dconst(1)
	default:
		g.code.Iconst(1)
	}
	g.code.Op(arithOp(t, op))
}

func (g *gen) incDec(u *syntax.Unary) {
	if id, ok := u.X.(*syntax.Ident); ok && id.Sym.Type == types.IntType && !id.Sym.Boxed() && id.Sym.Delegate == nil &&
		(id.Sym.Kind == types.Local || id.Sym.Kind == types.Param) {
		inc := 1
		if u.Op == syntax.DEC {
			inc = -1
		}
		g.code.Iinc(g.slot(id.Sym), inc)
		return
	}
	lv := g.lvalue(u.X)
	lv.prepare()
	reread := u.Prefix && lv.reread
	if reread {
		g.dupRecv(lv) // the receiver of the read after the store
	}
	g.dupRecv(lv)
	lv.load()
	t := lv.t.Flex().NonNull()
	g.coerce(lv.t, t)
	g.addOne(t, compoundOp(u.Op))
	g.convert(types.Wider(t, t), t) // Byte, Short and Char keep their low bits
	g.coerce(t, lv.t)
	lv.store()
	if reread {
		lv.load()
		g.pop(lv.t)
	}
}

// isPositive reports whether v, a constant's value, is an integer above 0.
func isPositive(v any) bool {
	n, ok := v.(int64)
	return ok && n > 0
}

// dup3 duplicates the receivers of an lvalue of three words, an object
// under a value of two-word type wide, through locals. With a value of
// type t above them, it instead copies that value below them, as
// dupBelow does.
func (g *gen) dup3(wide, t types.Type) {
	var v int
	if t.K != types.Invalid {
		v = g.code.AllocLocal(desc(t))
		g.code.Local(storeOp(t), v)
	}
	w := g.code.AllocLocal(desc(wide))
	g.code.Local(storeOp(wide), w)
	o := g.code.AllocLocal(objectDesc)
	g.code.Local(cf.ASTORE, o)
	if t.K != types.Invalid {
		g.code.Local(loadOp(t), v)
	} else {
		g.code.Local(cf.ALOAD, o)
		g.code.Local(loadOp(wide), w)
	}
	g.code.Local(cf.ALOAD, o)
	g.code.Local(loadOp(wide), w)
	if t.K != types.Invalid {
		g.code.Local(loadOp(t), v)
	}
}

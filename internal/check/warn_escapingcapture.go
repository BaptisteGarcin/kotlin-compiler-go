package check

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// This file reports ESCAPING_CAPTURED_VARIABLE, the warning of kotlinc's
// FirCapturedVariableStabilityFunctionChecker, an extra checker (-Wextra)
// that runs with -XXLanguage:+ReportEscapingCapturedVariable: a read of
// a local var in a lambda passed to a function that runs it later,
// elsewhere, such as Thread's constructor or Executor.execute (see
// defaultEscapingFunctions), where the var may be assigned while the
// lambda runs.
//
// kotlinc decides it by the code's control flow graph: the writes it
// sees at the read are those that may run after the lambda is created,
// in the code around it, in lambdas and local functions created before
// or after it, and in those the lambda creates before the read, but not
// the lambda's own; and, for a lambda inside another lambda, a local
// function or a local class, the same at each level, from the
// declaration of the var on. A lambda passed to an inline function, or
// for a callsInPlace contract's parameter, runs in place: it is part of
// the code around it. kc follows the code's structure: a write comes
// after a point if it is later in the code, but not in another branch
// of an if, a when or a try's catches, or if both are in one loop.

// defaultEscapingFunctions are the callables whose lambda arguments
// kotlinc judges by default, which -Xescaping-functions changes.
var defaultEscapingFunctions = []string{
	"kotlinx.coroutines.launch",
	"kotlinx.coroutines.async",
	"kotlinx.coroutines.Job.invokeOnCompletion",
	"javax.swing.SwingUtilities.invokeLater",
	"java.awt.EventQueue.invokeLater",
	"com.intellij.openapi.application.Application.invokeLater",
	"java.util.concurrent.Executor.execute",
	"java.util.concurrent.ExecutorService.submit",
	"java.lang.Thread.Thread", // its constructor
}

// escapingFunctions returns the callables whose lambda arguments
// ESCAPING_CAPTURED_VARIABLE judges: the default ones, with those that
// entries, -Xescaping-functions's +fq.name and -fq.name, add and remove.
func escapingFunctions(entries []string) map[string]bool {
	m := map[string]bool{}
	for _, f := range defaultEscapingFunctions {
		m[f] = true
	}
	for _, e := range entries {
		if name, ok := strings.CutPrefix(e, "+"); ok {
			m[name] = true
		}
	}
	for _, e := range entries {
		if name, ok := strings.CutPrefix(e, "-"); ok {
			delete(m, name)
		}
	}
	return m
}

// ecFrame is a construct a point of the code is in, and which of its
// parts: see ecWalk.sub.
type ecFrame struct {
	node any
	slot int
}

// The slots of ecFrame: those of an if's and a when's branches and a
// try's catches are their indices from 1, those of other parts are
// ecOnce, evaluated before the branches or once before a loop, ecLoop,
// in a loop, and ecFinally, a try's finally block.
const (
	ecOnce    = 0
	ecLoop    = -1
	ecFinally = -2
)

// ecScope is code that runs on its own: a function's body, a local
// function's, a local class's member's, or a lambda's that doesn't run
// in place.
type ecScope struct {
	parent   *ecScope
	at       ecPoint // where the parent creates it
	escaping bool    // a lambda passed to an escaping function
}

// ecPoint is a place in the code of a scope.
type ecPoint struct {
	scope *ecScope
	path  []ecFrame // the constructs it is in, in its scope
	pos   syntax.Pos
}

// ecAccess is a read or a write of a local var.
type ecAccess struct {
	ecPoint
	v    *types.VarSym
	name string
}

// ecWalk is the state of escapingCaptures's walk of a function.
type ecWalk struct {
	c      *Checker
	scope  *ecScope
	path   []ecFrame
	vars   map[*types.VarSym]*ecScope // the vars, and the scopes that declare them
	reads  []ecAccess
	writes []ecAccess
	owner  map[*syntax.Lambda]*syntax.Call // the call a lambda is an argument of
}

// escapingCaptures reports the file's ESCAPING_CAPTURED_VARIABLE
// warnings.
func (c *Checker) escapingCaptures() {
	if !c.u.features.On(langfeat.ReportEscapingCapturedVariable) {
		return
	}
	walkCode(c.file.Decls, func(n any) bool {
		w := &ecWalk{c: c, scope: &ecScope{}, vars: map[*types.VarSym]*ecScope{}, owner: map[*syntax.Lambda]*syntax.Call{}}
		w.walk(n)
		w.report()
		return false // each piece of code at the top on its own
	})
}

func (w *ecWalk) point(p syntax.Pos) ecPoint {
	return ecPoint{w.scope, append([]ecFrame(nil), w.path...), p}
}

func (w *ecWalk) walk(n any) {
	syntax.Inspect(n, w.visit)
}

// sub walks part slot of construct node.
func (w *ecWalk) sub(node any, slot int, part any) {
	w.path = append(w.path, ecFrame{node, slot})
	w.walk(part)
	w.path = w.path[:len(w.path)-1]
}

// in walks code that runs on its own, created at the current point.
func (w *ecWalk) in(escaping bool, f func()) {
	outer, path := w.scope, w.path
	w.scope = &ecScope{parent: outer, at: w.point(w.at()), escaping: escaping}
	w.path = nil
	f()
	w.scope, w.path = outer, path
}

// at is the position of the current point: that of its innermost
// construct, which ecWalk.in's callers set in a frame of their own.
func (w *ecWalk) at() syntax.Pos {
	if n := len(w.path); n > 0 {
		return nodePos(w.path[n-1].node)
	}
	return syntax.Pos{}
}

// local returns the identifier x is, if it names a var that
// escapingCaptures follows.
func (w *ecWalk) local(x syntax.Expr) (*syntax.Ident, bool) {
	id, ok := unchecked(x).(*syntax.Ident)
	if !ok || id.Sym == nil || w.vars[id.Sym] == nil {
		return nil, false
	}
	return id, true
}

func (w *ecWalk) read(id *syntax.Ident) {
	w.reads = append(w.reads, ecAccess{w.point(id.P), id.Sym, id.Name})
}

func (w *ecWalk) write(id *syntax.Ident, p syntax.Pos) {
	w.writes = append(w.writes, ecAccess{w.point(p), id.Sym, id.Name})
}

func (w *ecWalk) visit(n any) bool {
	switch n := n.(type) {
	case *syntax.VarStmt:
		if n.Sym != nil && n.Sym.Kind == types.Local && n.Sym.Mutable && n.Delegate == nil {
			w.vars[n.Sym] = w.scope
		}
	case *syntax.Ident:
		if id, ok := w.local(n); ok {
			w.read(id)
		}
	case *syntax.Assign:
		id, ok := w.local(n.Target)
		if !ok {
			return true
		}
		// The write follows the value, which may create lambdas.
		w.walk(n.Value)
		if n.Op != syntax.ASSIGN {
			w.read(id) // x += v reads x
		}
		w.write(id, codeEnd(n.Value, n.P))
		return false
	case *syntax.Unary:
		if n.Op != syntax.INC && n.Op != syntax.DEC {
			break
		}
		if id, ok := w.local(n.X); ok {
			w.read(id)
			w.write(id, id.P)
			return false
		}
	case *syntax.Call:
		for _, a := range n.Args {
			if l, ok := unchecked(a).(*syntax.Lambda); ok {
				w.owner[l] = n
			}
		}
	case *syntax.If:
		w.sub(n, ecOnce, n.Cond)
		w.sub(n, 1, n.Then)
		w.sub(n, 2, n.Else)
		return false
	case *syntax.When:
		w.sub(n, ecOnce, n.Subject)
		for i, b := range n.Branches {
			// A branch's conditions run after the ones before fail.
			for _, cond := range b.Conds {
				w.sub(n, ecOnce, cond.X)
			}
			w.sub(n, ecOnce, b.Guard)
			w.sub(n, i+1, b.Body)
		}
		return false
	case *syntax.While:
		w.sub(n, ecLoop, n.Cond)
		w.sub(n, ecLoop, n.Body)
		return false
	case *syntax.For:
		w.sub(n, ecOnce, n.Range)
		if n.IterVar != nil {
			w.sub(n, ecOnce, n.IterVar)
			w.sub(n, ecLoop, n.HasNextX)
			w.sub(n, ecLoop, n.NextX)
		}
		w.sub(n, ecLoop, n.Body)
		return false
	case *syntax.Try:
		w.sub(n, ecOnce, n.Body)
		for i, ct := range n.Catches {
			w.sub(n, i+1, ct.Body)
		}
		w.sub(n, ecFinally, n.Finally)
		return false
	case *syntax.Lambda:
		if n.Ref != nil || contractInPlace(n) || n.Inline && !n.Crossinline {
			break // a reference, or a lambda that runs in place
		}
		escaping := false
		if call := w.owner[n]; call != nil {
			escaping = w.c.u.escapingFunctions[calleeFQName(call)]
		}
		w.path = append(w.path, ecFrame{n, ecOnce})
		w.in(escaping, func() { w.walk(n.Body) })
		w.path = w.path[:len(w.path)-1]
		return false
	case *syntax.LocalFun:
		w.path = append(w.path, ecFrame{n, ecOnce})
		w.in(false, func() {
			for _, prm := range n.Decl.Params {
				w.walk(prm.Default)
			}
			w.walk(n.Decl.Body)
			w.walk(n.Decl.ExprBody)
		})
		w.path = w.path[:len(w.path)-1]
		return false
	case *syntax.LocalClass:
		w.class(n, n.Decl)
		return false
	case *syntax.ObjectExpr:
		w.class(n, n.Decl)
		return false
	}
	return true
}

// class walks the code of local class or object expression d, which n
// creates: each of its members runs on its own, after it is created.
func (w *ecWalk) class(n any, d *syntax.ClassDecl) {
	if d == nil {
		return
	}
	w.path = append(w.path, ecFrame{n, ecOnce})
	defer func() { w.path = w.path[:len(w.path)-1] }()
	walkCode([]syntax.Decl{d}, func(m any) bool {
		w.in(false, func() { w.walk(m) })
		return false
	})
}

// codeEnd returns the position of the last node of x, or p if x has none
// after it.
func codeEnd(x syntax.Expr, p syntax.Pos) syntax.Pos {
	last := p
	syntax.Inspect(x, func(n any) bool {
		if q := nodePos(n); last.Line < q.Line || last.Line == q.Line && last.Col < q.Col {
			last = q
		}
		return true
	})
	return last
}

// report reports the reads that a write may change while they run.
func (w *ecWalk) report() {
	seen := map[syntax.Pos]bool{}
	for _, r := range w.reads {
		if !r.scope.escaping || seen[r.pos] || w.vars[r.v] == r.scope {
			continue
		}
		if w.unstable(r) {
			seen[r.pos] = true
			w.c.warnf(r.pos, "ESCAPING_CAPTURED_VARIABLE", "variable '%s' is captured and might be modified by another execution context.", r.name)
		}
	}
}

// unstable reports whether a write of r's var is visible at read r, in a
// lambda passed to an escaping function, as kotlinc's
// FindVisibleWrites(excludeLocalInPlaceWrites = true) has it.
func (w *ecWalk) unstable(r ecAccess) bool {
	decl := w.vars[r.v]
	// The scopes from the read's to the var's.
	var chain []*ecScope
	for s := r.scope; s != nil; s = s.parent {
		chain = append(chain, s)
		if s == decl {
			break
		}
	}
	if chain[len(chain)-1] != decl {
		return false
	}
	for _, wr := range w.writes {
		if wr.v != r.v {
			continue
		}
		// The innermost scope of the chain that the write is in, and the
		// one it is in below that, if any.
		var below *ecScope
		i := -1
		for s := wr.scope; s != nil && i < 0; below, s = s, s.parent {
			for j, t := range chain {
				if s == t {
					i = j
					break
				}
			}
			if i >= 0 {
				break
			}
		}
		switch {
		case i < 0:
		case i == 0:
			// In the lambda: only a write in a lambda or a local function
			// it creates before the read.
			if below != nil && ecCompatible(below.at, r.ecPoint) && (ecInLoop(below.at, r.ecPoint) || before(below.at.pos, r.pos)) {
				return true
			}
		default:
			// In scope chain[i], not in chain[i-1], which it creates at p:
			// a write after p, or in other code it creates, before p or
			// after.
			p := chain[i-1].at
			if below == nil {
				if ecInLoop(p, wr.ecPoint) || ecCompatible(p, wr.ecPoint) && before(p.pos, wr.pos) {
					return true
				}
			} else if ecCompatible(p, below.at) {
				return true
			}
		}
	}
	return false
}

// ecCompatible reports whether one run of the scope of points a and b
// may reach both: they aren't in two branches of an if or a when, or
// two catches of a try, unless a loop around them runs them both.
func ecCompatible(a, b ecPoint) bool {
	return ecInLoop(a, b) || !ecExclusive(a.path, b.path)
}

func ecExclusive(a, b []ecFrame) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i].node != b[i].node {
			return false
		}
		if a[i].slot != b[i].slot {
			return a[i].slot > 0 && b[i].slot > 0
		}
	}
	return false
}

// ecInLoop reports whether points a and b are both in one loop.
func ecInLoop(a, b ecPoint) bool {
	for i := 0; i < len(a.path) && i < len(b.path) && a.path[i] == b.path[i]; i++ {
		if a.path[i].slot == ecLoop {
			return true
		}
	}
	return false
}

// calleeFQName returns the qualified name of the function or the
// constructor that call calls, as kotlinc's callable IDs have them:
// java.util.concurrent.Executor.execute, java.lang.Thread.Thread.
func calleeFQName(call *syntax.Call) string {
	if call.Ctor != nil {
		name := fqName(call.Ctor)
		return name + "." + name[strings.LastIndexByte(name, '.')+1:]
	}
	f := call.Sym
	if f == nil {
		return ""
	}
	if f.Owner != nil {
		return fqName(f.Owner) + "." + f.Name
	}
	pkg := f.Pkg
	if pkg == "" && f.Facade != "" {
		if i := strings.LastIndexByte(f.Facade, '/'); i >= 0 {
			pkg = strings.ReplaceAll(f.Facade[:i], "/", ".")
		}
	}
	if pkg == "" {
		return f.Name
	}
	return pkg + "." + f.Name
}

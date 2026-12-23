package check

import (
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// K2's partially constrained lambda analysis (PCLA): a builder's lambda
// is analyzed with the builder's variables unfixed, on a constraint
// system that the builder's call shares with the calls in the lambda.
// A call that depends on the variables is postponed: what of its own
// variables has no proper constraint yet joins the shared system, and is
// fixed with the builder's. A variable is fixed on demand, where the
// members of a value of its type are needed, only from the proper
// constraints it has there. The errors of that analysis are the
// lambda's: a member that isn't resolved because its receiver's variable
// can't be fixed yet stays unresolved, whatever the statements after it
// infer.
//
// kc keeps the lambda's two checks (see stubInference): the first, on
// the shared system, is K2's analysis, and the second, with the variables
// fixed, writes the types into the tree and reports what kotlinc's
// checkers find on them. The shared system isn't one that the calls add
// to in place: each run (stubRun) keeps its call's system, the systems of
// the calls that joined it and the constraints recorded on its variables,
// and buildShared puts those of the runs that are related together where
// a constraint is added, a variable fixed on demand or the run solved.
// The functions here are the first check's rules.

// pclaDebug, from $KC_PCLA_DEBUG, logs the first checks of builders'
// lambdas: their errors, the shared system where a variable is fixed on
// demand, and what each run is solved to.
var pclaDebug = os.Getenv("KC_PCLA_DEBUG") != ""

// pclaLogf logs for $KC_PCLA_DEBUG.
func pclaLogf(format string, args ...any) {
	if pclaDebug {
		fmt.Fprintf(os.Stderr, format, args...)
	}
}

// pclaCheck is the check of a builder's lambda with the builder's
// variables unfixed, kept until the variables are inferred: it is then
// committed, the types it gave the tree written with what they were
// inferred as.
type pclaCheck struct {
	l *syntax.Lambda
	// errs are the check's errors, which a commit reports.
	errs []*syntax.Error
	// w is what the lambda was checked against, and bt the type the
	// check gave its body.
	w  lambdaWant
	bt types.Type
	// postponed and defers are the run's that the check added.
	postponed []*system
	defers    []func(types.Subst)
}

// pclaRun returns the innermost run whose lambda is being checked, if
// any.
func (c *Checker) pclaRun() *stubRun {
	if n := len(c.pclaRuns); n > 0 {
		return c.pclaRuns[n-1]
	}
	return nil
}

// pclaDefer has f called with what the variables of the builder's lambda
// being checked were inferred as, if its check is kept: f decides again
// what the check decided from a type with a variable.
func (c *Checker) pclaDefer(f func(sub types.Subst)) {
	if r := c.pclaRun(); r != nil {
		r.defers = append(r.defers, f)
	}
}

// pclaPostpone records s, the system of a call or another expression
// that finished in a builder's lambda being checked: its fixups, which
// ran with the builder's variables unfixed, run again once they are
// inferred (see pclaCommit), as K2 completes a postponed call with the
// builder's.
func (c *Checker) pclaPostpone(s *system) {
	if r := c.pclaRun(); r != nil && len(s.fixups) > 0 {
		r.postponed = append(r.postponed, s)
	}
}

// pclaMsg is an error's message, as errorf takes it.
type pclaMsg struct {
	format string
	args   []any
}

// pclaLate records how error e, of a check that builder inference may
// keep, is worded, if its message names a type with a variable: the
// variable is inferred after the check, and kotlinc's message names
// what it is inferred as.
func (c *Checker) pclaLate(e *syntax.Error, format string, args []any) {
	if !slices.ContainsFunc(args, func(a any) bool {
		t, ok := a.(types.Type)
		return ok && t.HasVars()
	}) {
		return
	}
	if c.pclaMsgs == nil {
		c.pclaMsgs = map[*syntax.Error]pclaMsg{}
	}
	c.pclaMsgs[e] = pclaMsg{format, slices.Clone(args)}
}

// pclaAmbiguous records that the error just reported, of an ambiguous
// call with arguments of types ts, is of a builder's variable if one of
// them is one: as in K2, it isn't reported if the variable isn't
// inferred, which is the error.
func (c *Checker) pclaAmbiguous(ts []types.Type) {
	if c.pclaRun() == nil || len(c.errs) == 0 {
		return
	}
	var vars []*types.TypeParamSym
	for _, t := range ts {
		if u := t.Flex(); u.K == types.TypeVar && c.stubs[u.Param()] != nil {
			vars = append(vars, u.Param())
		}
	}
	if len(vars) > 0 {
		if c.pclaVarErrs == nil {
			c.pclaVarErrs = map[*syntax.Error][]*types.TypeParamSym{}
		}
		c.pclaVarErrs[c.errs[len(c.errs)-1]] = vars
	}
}

// pclaRecvCall is a call of extension name at p on a receiver of type t.
type pclaRecvCall struct {
	p    syntax.Pos
	name string
	t    types.Type
}

// pclaReword words the errors in errs that pclaLate recorded again,
// with sub.
func (c *Checker) pclaReword(errs []*syntax.Error, sub types.Subst) {
	for _, e := range errs {
		m, ok := c.pclaMsgs[e]
		if !ok {
			continue
		}
		open := false
		for i, a := range m.args {
			if t, ok := a.(types.Type); ok && t.HasVars() {
				if u := sub.Apply(t); !u.Has(func(x types.Type) bool { return x.K == types.Invalid }) {
					// Not one that nothing inferred: the message
					// names the variable.
					t = u
				}
				m.args[i] = t
				open = open || t.HasVars()
			}
		}
		e.Msg = fmt.Sprintf(m.format, m.args...)
		if !open {
			delete(c.pclaMsgs, e)
		}
	}
}

// pclaStale reports whether a fixup of a resolution of call x to f,
// run again by pclaCommit, is of a resolution that the check dropped:
// the call was resolved again, to another function, or isn't in the
// lambda's tree, as the call of an operator that another replaced.
func (c *Checker) pclaStale(x *syntax.Call, f *types.FunSym) bool {
	return c.pclaLive != nil && (!c.pclaLive[x] || x.Sym != f)
}

// pclaCommit keeps the check of lambda l that run r kept, if it can: l,
// an argument of the call with system s, whose variables in l's
// parameter types are fixed, isn't checked again. w is what a check now
// would check l against, params its parameter types and ret its result
// type. The types the check gave the tree are written with what the
// variables were inferred as (see pclaWrite), and the fixups of the
// systems that finished in l run again, with them. It returns the type
// of l's body, or false if r kept no check of l.
func (c *Checker) pclaCommit(s *system, r *stubRun, l *syntax.Lambda, w lambdaWant, ret types.Type, params []types.Type) (types.Type, bool) {
	ki := slices.IndexFunc(r.checks, func(k pclaCheck) bool { return k.l == l })
	if ki < 0 {
		return types.InvalidType, false
	}
	k := r.checks[ki]
	// The check is the lambda's only one: what the commit can't finish
	// is reported, not checked again.
	fail := func(why string) (types.Type, bool) {
		c.pclaStat("unfinished", l.P, why)
		c.errs = append(c.errs, k.errs...)
		c.errorf(l.P, "", "internal error: builder inference left the lambda's check unfinished (%s)", why)
		r.checks = slices.DeleteFunc(r.checks, func(k pclaCheck) bool { return k.l == l })
		return types.InvalidType, true
	}
	if len(k.w.params) != len(params) {
		return fail("params")
	}
	if why := pclaScan(l); why != "" {
		return fail(why)
	}
	// What the variables were inferred as: the builder's in the call's
	// system, and those of the calls in the lambda in the shared one.
	sub := types.Subst{}
	for _, v := range r.vars {
		if tv := s.byVar[v]; tv != nil && tv.fixed {
			if a := s.vals[v]; !a.T.HasVars() && (a.T.K != types.Invalid || r.solved == nil) {
				sub[v] = a
			}
		}
	}
	for _, v := range r.extra {
		if r.solved == nil {
			// The constraints disagree: the calls' own bounds give
			// their variables (see pclaComplete).
			break
		}
		if tv := r.solved.byVar[v]; tv != nil && tv.fixed {
			if a := r.solved.vals[v]; !a.T.HasVars() && a.T.K != types.Invalid {
				sub[v] = a
			}
		}
	}
	ours := func(u types.Type) bool {
		return u.K == types.TypeVar && (slices.Contains(r.vars, u.Param()) || slices.Contains(r.extra, u.Param()))
	}
	// A variable that the call's system gave a type with a variable of
	// a builder around, which was since fixed on demand (see
	// demandStubs), or is the builder's to infer, is what the parameter
	// type now has in its place.
	var bind func(p, q types.Type)
	bind = func(p, q types.Type) {
		if p == q {
			return
		}
		if _, known := sub[p.Param()]; ours(p) && !p.N && !p.P && !p.D && !known {
			if !q.Has(ours) && q.K != types.Invalid {
				sub[p.Param()] = types.Arg{T: q}
			}
			return
		}
		if p.K == types.Class && q.K == types.Class && p.C == q.C && p.A.Len() == q.A.Len() {
			for i := range p.A.Len() {
				bind(p.A.Get(i).T, q.A.Get(i).T)
			}
		}
	}
	for i, p := range k.w.params {
		bind(sub.Apply(p), params[i])
	}
	// And those of the lambdas in l that left theirs to this one.
	for i := len(r.subs) - 1; i >= 0; i-- {
		for v, a := range r.subs[i] {
			if _, known := sub[v]; !known {
				a.T = sub.Apply(a.T)
				sub[v] = a
			}
		}
	}
	for i, p := range k.w.params {
		if sub.Apply(p) != params[i] {
			c.pclaStat("params-differ", l.P, fmt.Sprint(p), fmt.Sprint(sub.Apply(p)), fmt.Sprint(params[i]))
			return fail("params")
		}
	}
	keep := func() {
		c.errs = append(c.errs, k.errs...)
		if o := c.pclaRun(); o != nil {
			// What still has a variable of the builder around is its to
			// complete.
			o.postponed = append(o.postponed, k.postponed...)
			o.defers = append(o.defers, k.defers...)
		}
		r.checks = slices.DeleteFunc(r.checks, func(k pclaCheck) bool { return k.l == l })
	}
	if slices.ContainsFunc(slices.Collect(maps.Values(sub)), func(a types.Arg) bool { return a.T.HasVars() }) {
		// A variable of a builder around isn't inferred yet: its commit
		// completes this check with its own.
		o := c.pclaRun()
		for _, a := range sub {
			if o == nil || a.T.Has(func(u types.Type) bool { return u.K == types.TypeVar && c.stubs[u.Param()] == nil }) {
				return fail("open")
			}
		}
		pclaWrite(l, sub)
		o.subs = append(append(o.subs, r.subs...), sub)
		o.handed = append(append(append(o.handed, r.handed...), r.vars...), r.extra...)
		c.pclaStat("commit", l.P, "handed")
		keep()
		return sub.Apply(k.bt), true
	}
	ours = func(u types.Type) bool {
		return u.K == types.TypeVar && (slices.Contains(r.vars, u.Param()) || slices.Contains(r.extra, u.Param()) || slices.Contains(r.handed, u.Param()))
	}
	n := len(c.errs)
	// The types first: a fixup reads those of the nodes it checks.
	live := pclaWrite(l, sub)
	savedSub, savedLive := c.pclaSub, c.pclaLive
	c.pclaSub, c.pclaLive = sub, live
	// A call whose variable is bounded by one of another's, as flatMap's
	// R by the L of the listOf(it) in its lambda, completes after it,
	// with what its completion inferred.
	pending := slices.Clone(k.postponed)
	completed := len(c.errs)
	for len(pending) > 0 {
		waits := func(q *system) bool {
			theirs := func(u types.Type) bool {
				if u.K != types.TypeVar || q.byVar[u.Param()] != nil {
					return false
				}
				if _, known := sub[u.Param()]; known {
					return false
				}
				return slices.ContainsFunc(pending, func(o *system) bool { return o != q && o.byVar[u.Param()] != nil })
			}
			for _, tv := range q.vars {
				if !tv.fixed && (slices.ContainsFunc(tv.lower, func(t types.Type) bool { return t.Has(theirs) }) ||
					slices.ContainsFunc(tv.upper, func(t types.Type) bool { return t.Has(theirs) })) {
					return true
				}
			}
			return false
		}
		i := slices.IndexFunc(pending, func(q *system) bool { return !waits(q) })
		if i < 0 {
			i = 0
		}
		q := pending[i]
		pending = slices.Delete(pending, i, i+1)
		q.pclaComplete(sub)
		for _, tv := range q.vars {
			if _, known := sub[tv.v]; known || !tv.fixed {
				continue
			}
			if a, ok := q.vals[tv.v]; ok && !sub.Apply(a.T).HasVars() {
				a.T = sub.Apply(a.T)
				sub[tv.v] = a
			}
		}
	}
	if len(r.recvEq) > 0 {
		// The calls whose constraints the receiver's contradicts keep
		// what they gave, as in K2, which reports the contradiction at
		// the receiver's call only.
		c.errs = c.errs[:completed]
	}
	c.pclaSub, c.pclaLive = savedSub, savedLive
	pclaWrite(l, sub)
	for _, f := range k.defers {
		f(sub)
	}
	// What the checks of type checks and casts knew of their operands,
	// for the warnings about them.
	for n := range live {
		if f, ok := c.typeFacts[n]; ok {
			f.orig = sub.Apply(f.orig)
			f.casts = slices.Clone(f.casts)
			for i, t := range f.casts {
				f.casts[i] = sub.Apply(t)
			}
			c.typeFacts[n] = f
		}
	}
	// A variable that nothing inferred: as in K2, where the builder's
	// own variables weren't either, the calls in the lambda reported
	// theirs, and the synthetic ones, as an elvis's K, are left
	// uninferred; else the check can't be kept.
	uninferred := slices.ContainsFunc(r.vars, func(v *types.TypeParamSym) bool { a, ok := sub[v]; return !ok || a.T.K == types.Invalid })
	rewrite := false
	for _, t := range pclaLeft(l) {
		if !t.Has(ours) {
			continue
		}
		if !uninferred || len(c.errs) == n {
			c.errs = c.errs[:n]
			return fail("open")
		}
		t.Has(func(u types.Type) bool {
			if _, known := sub[u.Param()]; ours(u) && !known {
				sub[u.Param()] = types.Arg{T: types.InvalidType}
				rewrite = true
			}
			return false
		})
	}
	if rewrite {
		pclaWrite(l, sub)
	}
	// As in K2, the calls of extensions on the receiver after an
	// call that failed the shared system (see pclaFailedCall) are
	// inapplicable.
	if at := r.failed; at.Line > 0 {
		for _, x := range c.pclaPoisoned[l] {
			if (x.p.Line > at.Line || x.p.Line == at.Line && x.p.Col > at.Col) && sub.Apply(x.t).Has(func(u types.Type) bool { return u.K == types.Invalid }) {
				c.errorf(x.p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s: no candidate takes the receiver, whose builder's type arguments can't be inferred", x.name)
			}
		}
	}
	delete(c.pclaPoisoned, l)
	// An error that a value of a variable that nothing inferred caused
	// isn't reported: that the variable isn't inferred is.
	k.errs = slices.DeleteFunc(k.errs, func(e *syntax.Error) bool {
		return slices.ContainsFunc(c.pclaVarErrs[e], func(v *types.TypeParamSym) bool {
			a, ok := sub[v]
			return ok && a.T.K == types.Invalid
		})
	})
	// An error that the fixups find again is the check's own.
	late := c.errs[n:]
	c.errs = c.errs[:n:n]
	for _, e := range late {
		if !slices.ContainsFunc(k.errs, func(o *syntax.Error) bool { return o.Pos == e.Pos }) &&
			!slices.ContainsFunc(c.errs[n:], func(o *syntax.Error) bool { return o.Pos == e.Pos && o.Msg == e.Msg }) {
			c.errs = append(c.errs, e)
		}
	}
	if len(c.errs) > n {
		c.pclaStat("commit-errors", l.P, c.errs[n].Msg)
	}
	c.pclaReword(k.errs, sub)
	c.pclaStat("commit", l.P)
	keep()
	return sub.Apply(k.bt), true
}

// pclaComplete runs the fixups of s, a system that finished in a
// builder's lambda while the builder's variables were unfixed, again,
// with sub, what they and the variables of s that joined the builder's
// run were inferred as.
func (s *system) pclaComplete(sub types.Subst) {
	if s.vals == nil {
		s.vals = types.Subst{}
	}
	for v, a := range sub {
		if tv := s.byVar[v]; tv != nil {
			if tv.fixed {
				continue
			}
			tv.fixed = true
		}
		s.vals[v] = a
	}
	n := len(s.errs)
	uninferred := func(t types.Type) bool {
		if t.K != types.TypeVar || s.byVar[t.Param()] != nil {
			return false
		}
		a, ok := sub[t.Param()]
		return ok && a.T.K == types.Invalid
	}
	// A bound that mentions one: List<R> as well as R. As K2, the
	// variable that a type of it bounds, T of it.extension() for an
	// it: List<R>, can't be inferred either.
	mentions := func(t types.Type) bool { return t.Has(uninferred) }
	for _, tv := range s.vars {
		// A variable that only a builder's variable that nothing
		// inferred bounds isn't inferred either.
		if !tv.fixed && len(tv.lits) == 0 && (slices.ContainsFunc(tv.lower, mentions) || slices.ContainsFunc(tv.upper, mentions)) &&
			!slices.ContainsFunc(tv.lower, func(l types.Type) bool { return !mentions(l) && s.proper(l) }) {
			tv.fixed = true
			s.vals[tv.v] = types.Arg{T: types.InvalidType}
			if msg := "cannot infer type for type parameter '" + tv.v.Name + "'. Specify it explicitly."; !slices.Contains(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", msg}) {
				s.errs = append(s.errs, inferError{tv.pos, "CANNOT_INFER_PARAMETER_TYPE", msg})
			}
		}
	}
	if s.unfixed() {
		// A variable that the shared system didn't infer, as one of a
		// call that didn't check, which said nothing in it: the call's
		// own bounds give it, with the builder's variables inferred.
		if pclaDebug {
			pclaLogf("PCLA completes:\n")
			s.pclaDump()
		}
		s.complete()
	}
	for i := 0; i < len(s.fixups); i++ {
		s.fixups[i](s)
	}
	for ; n < len(s.errs); n++ {
		s.c.errorf(s.errs[n].pos, s.errs[n].name, "%s", s.errs[n].msg)
	}
}

// pclaScan returns why the check of builder lambda l with the builder's
// variables unfixed can't be kept, if it can't: the first node in it
// whose types mention a variable for which the checker decides
// something from them that the writer of the inferred types (see
// pclaWrite) doesn't decide again. The others only have types, which it
// writes.
func pclaScan(l *syntax.Lambda) string {
	why := ""
	syntax.Inspect(l.Body, func(n any) bool {
		if why != "" {
			return false
		}
		switch n.(type) {
		case *syntax.LocalClass, *syntax.ObjectExpr:
			// The walk doesn't see a class's members: the writer does.
			w := &pclaWriter{seen: map[any]bool{}}
			w.value(reflect.ValueOf(n))
			for m := range w.seen {
				// The first by name, whatever the map's order.
				if y := pclaNode(m); y != "" && (why == "" || y < why) {
					why = y
				}
			}
		default:
			why = pclaNode(n)
		}
		return why == ""
	})
	return why
}

// pclaNode returns why the check of a builder's lambda that has node n,
// or symbol n, in it can't be kept, if n is why (see pclaScan).
func pclaNode(n any) string {
	ok := false
	switch n.(type) {
	case *syntax.Call, *syntax.Block, *syntax.ExprStmt, *syntax.StringLit, *syntax.VarStmt, *syntax.Member, *syntax.Lambda,
		*syntax.Binary, *syntax.Unary, *syntax.Assign, *syntax.Index, *syntax.As, *syntax.If, *syntax.When,
		*syntax.For, *syntax.Jump, *syntax.Destructure, *syntax.Ident, *syntax.This, *syntax.Checked,
		*syntax.NotNull, *syntax.Is:
		// What the check decides for them from a type with a
		// variable, it decides once the variable is fixed on demand
		// (see fixedStub), or in a fixup, which runs again.
		ok = true
	case *syntax.LocalFun, *syntax.LocalClass, *syntax.ObjectExpr, *syntax.FunDecl, *syntax.PropDecl,
		*syntax.Param, *syntax.CtorParam, *syntax.InitBlock, *syntax.LambdaParam, *syntax.SuperType, *syntax.ClassDecl:
		// A declaration's symbols have the types the writer gives them.
		ok = true
	case *types.VarSym, *types.FunSym, *types.ClassSym:
		return ""
	}
	if ok || !pclaTouches(n) {
		return ""
	}
	return strings.TrimPrefix(fmt.Sprintf("%T", n), "*syntax.")
}

// pclaOpenClass reports whether a type of class d's symbol has a
// variable of a builder whose lambda is being checked.
func pclaOpenClass(d *syntax.ClassDecl) bool {
	if d.Sym == nil {
		return false
	}
	open := false
	w := &pclaWriter{seen: map[any]bool{}, left: func(types.Type) { open = true }}
	w.classSym(d.Sym)
	return open
}

// pclaResetBridges forgets the bridges that checkInheritance recorded
// for class d's members, for it to record them again.
func pclaResetBridges(d *syntax.ClassDecl) {
	reset := func(f *types.FunSym) {
		if f != nil {
			f.Bridges, f.BridgeOf, f.BoxingBridges = nil, nil, nil
		}
	}
	for _, m := range d.Members {
		switch m := m.(type) {
		case *syntax.FunDecl:
			reset(m.Sym)
		case *syntax.PropDecl:
			if m.Getter != nil {
				reset(m.Getter.Sym)
			}
			if m.Setter != nil {
				reset(m.Setter.Sym)
			}
			if m.Sym != nil && m.Recv == nil {
				m.Sym.Bridges, m.Sym.SetterBridges = nil, nil
			}
		}
	}
	for _, p := range d.CtorParams {
		if p.PropSym != nil {
			p.PropSym.Bridges, p.PropSym.SetterBridges = nil, nil
		}
	}
	d.InheritedBridges = nil
}

// pclaStats, from $KC_PCLA_STATS, is a file that the checks of builders'
// lambdas are listed in, a tab-separated line each, for measuring what
// builder inference does over a corpus: "lambda", the lambda's
// position, the depth of its run, what it has that the check treats
// specially, and how its check ended; "commit", a check that was kept;
// and "unfinished", one that the commit couldn't finish, with why.
var pclaStats = os.Getenv("KC_PCLA_STATS")

var pclaStatsMu sync.Mutex

// pclaStat adds a line to $KC_PCLA_STATS, for position p of the file
// being checked.
func (c *Checker) pclaStat(kind string, p syntax.Pos, fields ...string) {
	if pclaStats == "" {
		return
	}
	pclaStatsMu.Lock()
	defer pclaStatsMu.Unlock()
	f, err := os.OpenFile(pclaStats, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t%s:%d:%d\t%s\n", kind, c.file.Path, p.Line, p.Col, strings.Join(fields, "\t"))
}

// pclaFeatures lists what lambda l of run r, one of n that the run
// checks, has that builder inference treats specially, for $KC_PCLA_STATS.
func (c *Checker) pclaFeatures(l *syntax.Lambda, r *stubRun, n int) string {
	var fs []string
	add := func(on bool, name string) {
		if on && !slices.Contains(fs, name) {
			fs = append(fs, name)
		}
	}
	add(r.depth > 0, "nested")
	add(n > 1, "group")
	add(l.Anon, "anon-fun")
	add(l.Ref != nil, "ref")
	_, pre := c.checked[l]
	add(pre, "prechecked")
	if l.Body != nil {
		add(endsWithCall(l.Body), "tail-call")
		add(endsWithBranches(l.Body), "tail-branches")
		add(returnsCall(l), "return-call")
		syntax.Inspect(l.Body, func(n any) bool {
			switch n := n.(type) {
			case *syntax.LocalClass:
				add(true, "local-class")
			case *syntax.ObjectExpr:
				add(true, "object-expr")
			case *syntax.LocalFun:
				add(true, "local-fun")
			case *syntax.Lambda:
				add(true, "lambda")
			case *syntax.When:
				add(true, "when")
			case *syntax.For:
				add(true, "for")
			case *syntax.Jump:
				add(n.Kind == syntax.RETURN, "return")
			case *syntax.VarStmt:
				add(n.Delegate != nil, "delegate")
			}
			return true
		})
	}
	add(len(r.joined) > 0, "joined")
	add(len(r.forks) > 0, "forks")
	add(r.demanded, "demanded")
	return strings.Join(fs, ",")
}

// pclaDump logs the variables of s, for $KC_PCLA_DEBUG.
func (s *system) pclaDump() {
	if !s.ok {
		pclaLogf("  contradictory\n")
	}
	for _, e := range s.errs {
		pclaLogf("  error: %s\n", e.msg)
	}
	for _, tv := range s.vars {
		if tv.fixed {
			pclaLogf("  %s := %v\n", tv.v.Name, s.apply(types.VarType(tv.v)))
		} else {
			pclaLogf("  %v <: %s <: %v\n", tv.lower, tv.v.Name, tv.upper)
		}
	}
}

// dependentRun returns the innermost builder's run whose variables the
// receiver, the arguments or the expected type of a call of candidate cd
// mention, if any: as K2's postponed call, it isn't completed on its own.
func (c *Checker) dependentRun(cd *candidate, ts []types.Type, want types.Type) *stubRun {
	if len(c.stubs) == 0 {
		return nil
	}
	var r *stubRun
	see := func(t types.Type) {
		t.Has(func(u types.Type) bool {
			if u.K == types.TypeVar {
				if q := c.stubs[u.Param()]; q != nil && (r == nil || q.depth > r.depth) {
					r = q
				}
			}
			return false
		})
	}
	for _, a := range cd.recv {
		see(a.T)
	}
	see(cd.ext)
	for _, t := range ts {
		see(t)
	}
	see(want)
	return r
}

// completePostponed fixes the variables of s that have a proper
// constraint, as K2 completes a postponed call (PCLA_POSTPONED_CALL): the
// others are left to the builder's call, without an error.
func (s *system) completePostponed() {
	for {
		var pick *tvar
		best := -1
		for _, tv := range s.vars {
			if tv.fixed {
				continue
			}
			if r := s.readiness(tv); r&rdProper != 0 && r > best {
				pick, best = tv, r
			}
		}
		if pick == nil {
			return
		}
		s.fix(pick)
	}
}

// buildShared returns the system that r shares with the calls in its
// lambda (see build) and with the builders around and in it whose
// variables its bounds relate to: K2's one system for them all, nothing of
// it fixed, and the constraints of r that say something in it. A bound of
// an outer builder's variable is one of r's that is below it too.
func (r *stubRun) buildShared(saved map[*types.TypeParamSym]*stubRun) (*system, [][2]types.Type) {
	var all []*stubRun
	for _, q := range saved {
		if !slices.Contains(all, q) {
			all = append(all, q)
		}
	}
	slices.SortFunc(all, func(a, b *stubRun) int { return a.depth - b.depth })
	// The runs related to r: one whose variable a bound or a constraint
	// of another has.
	systems := func(q *stubRun) []*system {
		ss := []*system{q.s}
		for _, j := range q.joined {
			if j.ok && !j.apart && len(j.vars) > 0 {
				ss = append(ss, j)
			}
		}
		return ss
	}
	seen := []*stubRun{r}
	related := func(q *stubRun) bool {
		theirs := func(t types.Type) bool {
			return t.Has(func(u types.Type) bool {
				if u.K != types.TypeVar {
					return false
				}
				o := saved[u.Param()]
				return o != nil && o != q && slices.Contains(seen, o)
			})
		}
		ours := func(t types.Type) bool {
			return t.Has(func(u types.Type) bool { return u.K == types.TypeVar && saved[u.Param()] == q })
		}
		for _, j := range systems(q) {
			for _, tv := range j.vars {
				if !tv.fixed && (slices.ContainsFunc(tv.lower, theirs) || slices.ContainsFunc(tv.upper, theirs)) {
					return true
				}
			}
		}
		if slices.ContainsFunc(q.cons, func(k [2]types.Type) bool { return theirs(k[0]) || theirs(k[1]) }) {
			return true
		}
		for _, o := range seen {
			for _, j := range systems(o) {
				for _, tv := range j.vars {
					if !tv.fixed && (slices.ContainsFunc(tv.lower, ours) || slices.ContainsFunc(tv.upper, ours)) {
						return true
					}
				}
			}
			if slices.ContainsFunc(o.cons, func(k [2]types.Type) bool { return ours(k[0]) || ours(k[1]) }) {
				return true
			}
		}
		return false
	}
	for again := true; again; {
		again = false
		for _, q := range all {
			if !slices.Contains(seen, q) && related(q) {
				seen, again = append(seen, q), true
			}
		}
	}
	if len(seen) == 1 {
		return r.build(saved)
	}
	slices.SortFunc(seen, func(a, b *stubRun) int { return a.depth - b.depth })
	trial := r.s.clone()
	for _, q := range seen {
		for _, j := range systems(q) {
			if j == r.s || trial.byVar[j.vars[0].v] != nil {
				continue
			}
			j = j.clone()
			j.fixups, j.errs, j.lambdas = nil, nil, nil
			trial.merge(j)
		}
	}
	// A bound that is another variable of the system bounds that one
	// too, as sub relates two variables.
	for _, tv := range slices.Clone(trial.vars) {
		if tv.fixed {
			continue
		}
		t := types.VarType(tv.v)
		for _, l := range slices.Clone(tv.lower) {
			if w := trial.unfixedVar(l); w != nil && w != tv && !l.N {
				if trial.apply(l).D {
					trial.addUpper(w, t.Nullable()) // V & Any <: tv, of V <: tv?
				} else {
					trial.addUpper(w, t)
				}
			}
		}
		for _, u := range slices.Clone(tv.upper) {
			if w := trial.unfixedVar(u); w != nil && w != tv {
				trial.addLower(w, t)
			}
		}
	}
	var useful [][2]types.Type
	for _, q := range seen {
		ks := q.useful(trial)
		if q == r {
			useful = ks
		}
		for _, k := range ks {
			trial.sub(k[0], k[1])
		}
	}
	return trial, useful
}

// hasLower reports whether the constraints of r so far give its variable
// v a lower bound, a proper one or not.
func (r *stubRun) hasLower(v *types.TypeParamSym) bool {
	c := r.s.c
	saved := c.stubs
	c.stubs = nil
	defer func() { c.stubs = saved }()
	trial, _ := r.buildShared(saved)
	tv := trial.byVar[v]
	return tv != nil && (len(tv.lower) > 0 || len(tv.lits) > 0)
}

// semiFix returns the type that the constraints of r so far give its
// variable v, as K2 fixes a variable on demand
// (semiFixCurrentResultIfTypeVariableAndReturnBinding): only one with a
// proper constraint of its own, from those constraints alone. A variable
// that only other variables bound isn't fixed, though fixing them would
// give it a type. A constraint with other variables in its type
// arguments is a proper one there, and they stay in the result: OTv of
// constrain(ScopeOwner(Value)) is a ScopeOwner<SOT>.
func (r *stubRun) semiFix(v *types.TypeParamSym) (types.Type, bool) {
	c := r.s.c
	saved := c.stubs
	c.stubs = nil
	defer func() { c.stubs = saved }()
	trial, _ := r.buildShared(saved)
	tv := trial.byVar[v]
	if pclaDebug {
		pclaLogf("PCLA %s fixed on demand in:\n", v.Name)
		trial.pclaDump()
	}
	if tv == nil || !trial.ok || tv.fixed {
		return types.InvalidType, false
	}
	return r.semiFixIn(trial, saved, tv, map[*tvar]bool{})
}

// properFix returns the type that the proper lower bounds of mv, those
// without the placeholders of back for the other variables, fix it to,
// if it has others and each may be a subtype of that type whatever the
// variables are. That is K2's, whose common supertype takes such a
// variable for any type: V of getOrPut(42) { mutableSetOf() } after
// put(0, set) in buildMap { } is set's MutableSet<String>, not a
// MutableSet<out Any?> of it and mutableSetOf's MutableSet<T>.
func (r *stubRun) properFix(mv *tvar, back map[*types.TypeParamSym]*tvar) (types.Type, bool) {
	held := func(t types.Type) bool {
		return t.Has(func(u types.Type) bool { return u.K == types.TypeParam && back[u.Param()] != nil })
	}
	var proper, others []types.Type
	for _, l := range mv.lower {
		if held(l) {
			others = append(others, l)
		} else {
			proper = append(proper, l)
		}
	}
	if len(proper) == 0 || len(others) == 0 || len(mv.lits) > 0 {
		return types.InvalidType, false
	}
	c := r.s.c
	m := newSystem(c)
	pv := &tvar{v: mv.v, pos: mv.pos, flexNull: mv.flexNull, lower: proper, upper: mv.upper}
	m.vars, m.byVar = []*tvar{pv}, map[*types.TypeParamSym]*tvar{mv.v: pv}
	m.fix(pv)
	val := m.vals[mv.v].T
	if !m.ok || len(m.errs) > 0 || val.K == types.Invalid || val.HasVars() || held(val) {
		return types.InvalidType, false
	}
	for _, l := range others {
		var ps []*types.TypeParamSym
		l.Has(func(u types.Type) bool {
			if u.K == types.TypeParam && back[u.Param()] != nil && !slices.Contains(ps, u.Param()) {
				ps = append(ps, u.Param())
			}
			return false
		})
		q := newSystem(c)
		if q.sub(q.fresh(ps, nil, mv.pos).Apply(l), val); !q.ok {
			return types.InvalidType, false
		}
	}
	return val, true
}

// semiFixIn is semiFix for variable tv of trial, the shared system: busy
// are the variables whose types are being found.
func (r *stubRun) semiFixIn(trial *system, saved map[*types.TypeParamSym]*stubRun, tv *tvar, busy map[*tvar]bool) (types.Type, bool) {
	if busy[tv] {
		return types.InvalidType, false
	}
	busy[tv] = true
	defer delete(busy, tv)
	// The other variables are types of their own here: placeholders,
	// which the result has the variables for again.
	hide, show := types.Subst{}, types.Subst{}
	back := map[*types.TypeParamSym]*tvar{}
	for _, o := range trial.vars {
		if o != tv && !o.fixed {
			p := &types.TypeParamSym{Name: o.v.Name}
			hide[o.v] = types.Arg{T: types.ParamType(p)}
			show[p] = types.Arg{T: types.VarType(o.v)}
			back[p] = o
		}
	}
	m := newSystem(r.s.c)
	mv := &tvar{v: tv.v, pos: tv.pos, flexNull: tv.flexNull}
	m.vars, m.byVar = []*tvar{mv}, map[*types.TypeParamSym]*tvar{tv.v: mv}
	// What bounds a variable that bounds v bounds v too, as K2's
	// incorporation has it: the literal of F, for A(1)'s A<T, F> that is
	// an A<X, Y>, is Y's.
	// like returns t as of a variable's type v says of the variable:
	// nullable, of a platform type, or not null.
	like := func(v, t types.Type) types.Type {
		switch {
		case v.P:
			if !t.N {
				t = t.Platform()
			}
		case v.N:
			t = t.Nullable()
		case v.D:
			t = t.NonNull()
		}
		return t
	}
	plain := func(t types.Type) types.Type { return t }
	other := func(t types.Type) *tvar {
		if t.K != types.TypeVar {
			return nil
		}
		if w := trial.byVar[t.Param()]; w != nil && !w.fixed {
			return w
		}
		return nil
	}
	seen := map[*tvar]bool{}
	var lower, upper func(o *tvar, as func(types.Type) types.Type)
	lower = func(o *tvar, as func(types.Type) types.Type) {
		if seen[o] {
			return
		}
		seen[o] = true
		mv.lits = append(mv.lits, o.lits...)
		for _, l := range o.lower {
			l = trial.apply(l)
			if w := other(l); w != nil {
				lower(w, func(t types.Type) types.Type { return as(like(l, t)) })
			} else if l = as(hide.Apply(l)); l.K != types.TypeVar && !slices.Contains(mv.lower, l) {
				mv.lower = append(mv.lower, l)
			}
		}
	}
	lower(tv, plain)
	clear(seen)
	upper = func(o *tvar, as func(types.Type) types.Type) {
		if seen[o] {
			return
		}
		seen[o] = true
		for _, u := range o.upper {
			if slices.Contains(o.declUp, u) {
				continue
			}
			u = trial.apply(u)
			if w := other(u); w != nil {
				upper(w, func(t types.Type) types.Type { return as(like(u, t)) })
			} else if u = as(hide.Apply(u)); u.K != types.TypeVar && !slices.Contains(mv.upper, u) {
				mv.upper = append(mv.upper, u)
			}
		}
	}
	upper(tv, plain)
	if len(mv.lower) == 0 && len(mv.upper) == 0 && len(mv.lits) == 0 {
		return types.InvalidType, false
	}
	if val, ok := r.properFix(mv, back); ok {
		m.vals = types.Subst{tv.v: {T: val}}
	} else {
		m.fix(mv)
	}
	val := m.vals[tv.v].T
	if !m.ok || len(m.errs) > 0 || val.K == types.Invalid || val.HasVars() {
		return types.InvalidType, false
	}
	// A variable in the result that isn't a builder's, as K of Data(1)
	// for T's Data<K>, which nothing fixes on demand later, is fixed
	// here, the same way.
	ok := true
	val.Has(func(u types.Type) bool {
		if u.K != types.TypeParam {
			return false
		}
		if o := back[u.Param()]; o != nil && saved[o.v] == nil {
			if t, fixed := r.semiFixIn(trial, saved, o, busy); fixed {
				show[u.Param()] = types.Arg{T: t}
			} else {
				ok = false
			}
		}
		return false
	})
	if !ok {
		return types.InvalidType, false
	}
	return show.Apply(val), true
}

// unfixedReceiver reports whether t, the type of x, the receiver of
// member name at p, after fixedStub, is still a builder's variable, and
// the error if so: as K2's type variable, it has no members, and what
// takes it, a member of Any or an extension, is not called on it
// (TypeVariablesInExplicitReceivers).
func (c *Checker) unfixedReceiver(x syntax.Expr, t types.Type, name string, p syntax.Pos) bool {
	if c.stub(t.Flex()) == nil {
		return false
	}
	switch {
	case name == "hashCode" || name == "toString" || name == "equals" || c.extCallees(name, t) != nil || len(c.extCalleesFor(name, types.NothingType, nil)) > 0:
		// So is one where only extensions of other receivers have the
		// name, TargetType.ext(), which K2 tries with the variable
		// unfixed (see stubRecvTypeParam).
		c.errorf(syntax.StartPos(x), "BUILDER_INFERENCE_STUB_RECEIVER", "the type of a receiver hasn't been inferred yet. Specify type argument for generic parameter '%s' explicitly.", t.Flex().Param().Name)
	default:
		c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference: %s", name)
	}
	return true
}

// stubRecvTypeParam reports, of the call of fn on a builder's variable t
// that unfixedReceiver reported, the type parameter of a generic
// extension whose receiver is that parameter, as K2 does: T of
// this.get(0).extension() for fun <T> T.extension().
func (c *Checker) stubRecvTypeParam(fn *syntax.Member, t types.Type) {
	cs := c.extCallees(fn.Name, t)
	if len(cs) == 0 && !anyMember[fn.Name] && len(c.extCalleesFor(fn.Name, types.NothingType, nil)) > 1 {
		// Several extensions of the name, none of whose receivers
		// takes the variable: as K2, none applies.
		c.errorf(fn.P, "NONE_APPLICABLE", "none of the extensions '%s' takes a receiver whose type isn't inferred yet", fn.Name)
	}
	if len(cs) != 1 {
		return
	}
	f := cs[0].f
	if f.Recv.K == types.TypeParam && slices.Contains(f.TypeParams, f.Recv.Param()) {
		c.errorf(fn.P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", f.Recv.Param().Name)
	}
}

// inUninferredRecv reports whether a lambda being checked is one whose
// receiver's variable its call couldn't infer (see uninferredRecv).
func (c *Checker) inUninferredRecv() bool {
	for _, r := range c.recvs {
		if l, ok := r.owner.(*syntax.Lambda); ok {
			if _, ok := c.uninferredRecv[l]; ok {
				return true
			}
		}
	}
	return false
}

// unknownRecvCall reports call x of a generic extension, or of an
// extension property's value, whose receiver is its type parameter, on
// the implicit receiver of a lambda whose type its call couldn't infer
// and K2 reports (see nestedRecvVar): the receiver is K2's unknown type,
// which no candidate takes, UNRESOLVED_REFERENCE_WRONG_RECEIVER, and an
// extension function's type parameter isn't inferred. Not where an
// invoke operator is in scope, which K2 calls on the unknown type's
// member of the name instead.
func (c *Checker) unknownRecvCall(x *syntax.Call, id *syntax.Ident) bool {
	if len(c.recvs) == 0 {
		return false
	}
	r := c.recvs[len(c.recvs)-1]
	l, ok := r.owner.(*syntax.Lambda)
	if !ok || !c.uninferredRecv[l].nested || r.sym.Type.K != types.Invalid {
		return false
	}
	generic := func(f *types.FunSym) bool {
		return f.Ext && f.Recv.K == types.TypeParam && slices.Contains(f.TypeParams, f.Recv.Param())
	}
	fs := slices.DeleteFunc(c.wrongRecvFuns(id.Name), func(f *types.FunSym) bool { return !generic(f) || !c.mayTake(f, x) })
	props := slices.DeleteFunc(slices.Concat(c.userExtProps[id.Name], c.pkg.ExtProps[id.Name]), func(f *types.FunSym) bool { return !generic(f) })
	if len(fs)+len(props) != 1 || len(c.wrongRecvFuns("invoke")) > 0 {
		return false
	}
	if v, _ := c.scope.find("invoke"); v != nil {
		return false
	}
	if fs, _ := c.scope.findFunsFor("invoke", func([]*types.FunSym) bool { return true }); len(fs) > 0 {
		return false
	}
	if len(fs) == 1 {
		c.errorf(id.P, "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", fs[0].Recv.Param().Name)
	}
	c.errorf(id.P, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "unresolved reference: %s, which needs a receiver of a type that its lambda's call couldn't infer", id.Name)
	c.args(x, nil)
	return true
}

// unknownRecvInvoke reports call x, this() written in a lambda whose
// receiver's type its call couldn't infer and K2 reports (see
// nestedRecvVar), as K2 resolves it, if it does: this.invoke() on K2's
// type variable of the receiver, which has no members and which an
// extension whose receiver is a type parameter, operator fun <T>
// T.invoke(), can't take (BUILDER_INFERENCE_STUB_RECEIVER's
// restriction), so that the one invoke operator left, the standard
// library's DeepRecursiveFunction<T, R>.invoke(value: T), is called:
// its missing argument is NO_VALUE_FOR_PARAMETER at this, and its type
// parameters aren't inferred (pcla/stubTypes/stubTypeReceiverRestriction.kt).
func (c *Checker) unknownRecvInvoke(x *syntax.Call) bool {
	th, ok := unchecked(x.Fun).(*syntax.This)
	if !ok || th.Label != "" || th.Implicit || th.Recv == nil || len(x.Args) > 0 || len(x.TypeArgs) > 0 {
		return false
	}
	i := slices.IndexFunc(c.lambdas, func(l *syntax.Lambda) bool { return l.Recv == th.Recv })
	if i < 0 || !c.uninferredRecv[c.lambdas[i]].nested {
		return false
	}
	fs := c.wrongRecvFuns("invoke")
	if c.u.ext.kotlin {
		for _, r := range c.u.ext.defaultRefs() {
			if c.renamedAway(r.name, "invoke") {
				continue
			}
			for _, f := range c.u.ext.pkgFunsWhereIn(r, "invoke", false, extFuns, nil) {
				if f.Ext && !slices.Contains(fs, f) && !c.hiddenFun(f) && !deprecatedHidden(f) {
					fs = append(fs, f)
				}
			}
		}
	}
	fs = slices.DeleteFunc(slices.Clip(fs), func(f *types.FunSym) bool {
		return !f.Operator || f.Recv.K == types.TypeParam && slices.Contains(f.TypeParams, f.Recv.Param())
	})
	if len(fs) != 1 {
		return false
	}
	f := fs[0]
	m := mapFIR(f, x)
	if len(m.errs) > 0 || len(m.missing) == 0 {
		return false
	}
	for _, p := range m.missing {
		c.errorf(th.P, "NO_VALUE_FOR_PARAMETER", "no value passed for parameter '%s'", p.Name)
	}
	// The type parameters of the missing arguments' types aren't
	// inferred, T; the others, R, K2 reports only where the call's value
	// is used, as this().extension(), whose own error kc reports there.
	for _, tp := range f.TypeParams {
		if slices.ContainsFunc(m.missing, func(p *types.VarSym) bool {
			return p.Type.Has(func(u types.Type) bool { return u.IsParam() && u.Param() == tp })
		}) {
			c.errorf(syntax.StartPos(x), "CANNOT_INFER_PARAMETER_TYPE", "cannot infer type for type parameter '%s'. Specify it explicitly.", tp.Name)
		}
	}
	return true
}

// pclaRefVars gives the type parameters of generic function f, which
// reference r without an expected type names and whose receiver of type
// recvType doesn't give them, variables at p of the shared system of the
// builder's lambda being checked, as K2 does: the calls of the reference
// after infer them, as callable(TypeArgument) of val callable =
// owner::memberFunction for a fun <A> memberFunction(arg: A), and the
// lambda's commit reports one that nothing infers (see pclaPostpone).
// It reports false outside a builder's lambda.
func (c *Checker) pclaRefVars(p syntax.Pos, r *syntax.CallableRef, f *types.FunSym, recvType types.Type, bound bool) bool {
	run := c.pclaRun()
	if run == nil {
		return false
	}
	if bound {
		recvType = r.Bound.Type
	}
	s := newSystem(c)
	var sub types.Subst
	if f.Name == "<init>" {
		// An inner class's constructor: its class's own type parameters,
		// InnerKlass's C of owner::InnerKlass.
		if f.Owner == nil || !f.Owner.Inner {
			return false
		}
		own := f.Owner.TypeParams[:len(f.Owner.TypeParams)-outerParams(f.Owner)]
		sub = s.fresh(own, nil, p)
	} else {
		sub = s.fresh(f.TypeParams, c.memberSubst(recvType, f.Owner), p)
		if f.Ext && f.Recv.K != types.Invalid && recvType.K != types.Invalid {
			s.sub(recvType, sub.Apply(f.Recv))
		}
	}
	if !s.ok {
		return false
	}
	s.fixups = append(s.fixups, func(*system) {})
	run.join(s)
	c.pclaPostpone(s)
	if c.pclaRefSubs == nil {
		c.pclaRefSubs = map[*syntax.CallableRef]types.Subst{}
	}
	c.pclaRefSubs[r] = sub
	return true
}

// elvisHint gives the variables of params, the parameter types of a
// lambda of the call with system s, that nothing bounds the type that the
// right side of the elvis the call is on the left of gives its result:
// K2's elvis(x: K?, y: K) fixes K from the right side first, and the
// call's variables from it, before the lambda is analyzed, with its
// parameter types known. T of val x = foo { it.length } ?: "" for
// fun <T : Any> foo(f: (T) -> Unit): T? is String. Only where the elvis
// is completed on its own: as an argument, println(foo { it.length } ?:
// ""), K2 analyzes the lambda before K is fixed, with T its bound, Any.
func (c *Checker) elvisHint(s *system, params []types.Type) {
	if s.elvisWant == nil {
		return
	}
	ret, want := s.elvisRet, s.elvisWant
	s.elvisWant = nil
	if len(c.stubVars(s, params, nil)) == 0 {
		return
	}
	yt, ok := c.elvisRightType(want)
	if !ok {
		return
	}
	yt = starsBounded(yt).Nullable()
	trial := s.clone()
	if trial.sub(ret, yt); trial.ok {
		s.sub(ret, yt)
	}
}

// standalone returns x, an expression whose type is inferred from it
// alone: the initializer of a property or local declared without a type,
// an inferred function's body, a receiver, an operator's too, a when's
// subject, a statement, a lambda's last expression or a part of a string
// template, but not an argument, whose inference K2 completes with its
// call's. If it is an elvis, elvisHint applies to it.
func (c *Checker) standalone(x syntax.Expr) syntax.Expr {
	c.elvisFull, _ = x.(*syntax.Binary)
	return x
}

// elvisRightType returns the type of the first of ys, the right sides of
// the elvises that a call is on the left of, that has one of its own: T
// of nullable() ?: nullable() ?: "" is String.
func (c *Checker) elvisRightType(ys []syntax.Expr) (types.Type, bool) {
	for _, y := range ys {
		if t, ok := c.elvisRightOwn(y); ok {
			return t, true
		}
	}
	return types.InvalidType, false
}

// elvisRightOwn is elvisRightFirst for any right side: the type of a
// string template or of "a" + b is known too, an elvis in parentheses has
// its right side's if its left is a call with a lambda, which takes its
// own from it, and a copy of what can't be checked twice, as an if, a
// when, a try or a call with a lambda, is checked on trial.
func (c *Checker) elvisRightOwn(y syntax.Expr) (types.Type, bool) {
	switch y := y.(type) {
	case *syntax.StringLit:
		return types.StringType, true
	case *syntax.BoolLit:
		return types.BoolType, true
	case *syntax.CharLit:
		return types.CharType, true
	case *syntax.Binary:
		switch call, ok := y.X.(*syntax.Call); {
		case y.Op != syntax.ELVIS:
			if _, str := y.X.(*syntax.StringLit); str && y.Op == syntax.PLUS {
				return types.StringType, true
			}
		case ok && hasLambda(call.Args):
			return c.elvisRightOwn(y.Y)
		case simpleExpr(y.X) && (simpleExpr(y.Y) || isLiteral(y.Y)):
			return c.trialType(y)
		}
	}
	if call, ok := y.(*syntax.Call); simpleExpr(y) || isLiteral(y) || ok && c.clArg(call) != nil {
		return c.elvisRightFirst(y)
	}
	switch y.(type) {
	case *syntax.Jump, *syntax.NullLit:
		return c.elvisRightFirst(y)
	}
	return c.trialTypeOf(y)
}

// pclaRecvMismatch reports, after the receiver check at n of call x of
// an extension in a builder's lambda, the mismatch of a type argument of
// the receiver, ext, that is a variable of the builder (a stub), with
// want's: as in K2, where the receiver's constraint on the variable
// contradicts the other calls', the call is inapplicable
// (UNRESOLVED_REFERENCE_WRONG_RECEIVER), and the variable's argument
// doesn't fit (ARGUMENT_TYPE_MISMATCH), on the receiver, or the call if
// it has none: setTypeVariable(DifferentType()) and then
// consumeBuildeeReceiver(), of a Buildee<TargetType>.
func (c *Checker) pclaRecvMismatch(x *syntax.Call, ext, want types.Type, n int) {
	if c.pclaRun() == nil || len(c.errs) != n+1 || c.errs[n].Name != "UNRESOLVED_REFERENCE_WRONG_RECEIVER" {
		return
	}
	e, w := ext.NonNull(), want.NonNull()
	if e.K != types.Class || w.K != types.Class || e.C != w.C || e.A.Len() != w.A.Len() {
		return
	}
	for i := range e.A.Len() {
		a, b := e.A.Get(i).T, w.A.Get(i).T
		if a.K != types.TypeVar || c.stubs[a.Param()] == nil || b.HasVars() || b.K == types.Invalid {
			continue
		}
		p := syntax.StartPos(x)
		if m, ok := x.Fun.(*syntax.Member); ok {
			p = syntax.StartPos(m.X)
		}
		actual := a
		if thisRecv(x) && e.A.Get(i).V == types.Inv && w.A.Get(i).V == types.Inv {
			// The invariant argument of the lambda's receiver, this or
			// an implicit one, ties the variable to b, which K2 infers
			// the builder's call with, reporting the contradiction here
			// only (KT-59426): Buildee<TargetType> of build { }. The
			// lambda keeps what the other calls give it.
			r := c.pclaRun()
			if trial, _ := r.fixAll(); trial.ok {
				if v := trial.vals[a.Param()].T; !v.HasVars() && v.K != types.Invalid {
					actual = v
					// The wrong receiver's type, as the other calls
					// give it: Buildee<DifferentType>.
					c.pclaReword(c.errs[n:n+1], types.Subst{a.Param(): {T: v}})
				}
			}
			r.recvEq = append(r.recvEq, [2]types.Type{a, b})
		}
		c.errorf(p, "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is '%s', but '%s' was expected.", actual, b)
		return
	}
}

// openRecvMismatch reports, after the receiver check at n of call x of
// an extension, a receiver, of type ext, that is a parameter of a lambda
// being checked whose type has a variable K2 keeps open there (see
// Checker.openLambdas): K2 checks the lambda in the call's system, where
// the receiver's constraint contradicts the variable's others, so the
// receiver doesn't fit, ARGUMENT_TYPE_MISMATCH, besides the call's
// UNRESOLVED_REFERENCE_WRONG_RECEIVER: it.myExt() for a List<Int>.myExt()
// in second = { } of b(first = { buildList { add("") } }, second = { })
// for a fun <R> b(first: () -> List<R>, second: (List<R>) -> Unit)
// (pcla/multiLambdaRestriction.kt).
func (c *Checker) openRecvMismatch(x *syntax.Call, ext, want types.Type, n int) {
	if len(c.openLambdas) == 0 || len(c.errs) != n+1 || c.errs[n].Name != "UNRESOLVED_REFERENCE_WRONG_RECEIVER" {
		return
	}
	m, ok := x.Fun.(*syntax.Member)
	if !ok || m.Safe {
		return
	}
	id, ok := unchecked(m.X).(*syntax.Ident)
	if !ok || id.Sym == nil {
		return
	}
	for _, l := range c.lambdas {
		if !c.openLambdas[l] {
			continue
		}
		if id.Sym == l.It || slices.ContainsFunc(l.Params, func(p *syntax.LambdaParam) bool { return p.Sym == id.Sym }) {
			c.errorf(syntax.StartPos(m.X), "ARGUMENT_TYPE_MISMATCH", "argument type mismatch: actual type is '%s', but '%s' was expected.", ext, want)
			return
		}
	}
}

// thisRecv reports whether call x is on this, written or implicit.
func thisRecv(x *syntax.Call) bool {
	m, ok := x.Fun.(*syntax.Member)
	if !ok {
		return true
	}
	_, ok = unchecked(m.X).(*syntax.This)
	return ok
}

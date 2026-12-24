package codegen

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/inline"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The inliner.
//
// A call of an inline function of the class path copies the function's
// body, read from its class file and analyzed by package inline, into the
// code being generated. The arguments are evaluated as for a call, then
// stored in new locals; the body's instructions follow, with:
//
//   - its locals mapped to new locals, one per slot and kind of value. A
//     reference local is declared Object, and each load is followed by a
//     cast to the type the body's code has there: the type last stored, or
//     the type its stack map frame gives. Bodies reuse slots for values of
//     unrelated types, which locals of one declared type couldn't hold.
//   - a label with the frame of each of the body's stack map frames, below
//     which are the values that were on the stack before the call.
//   - its exception handlers, with their ranges mapped to the copy. Their
//     frames start with an empty stack, so the values on the stack before
//     the call are spilled to locals first, as for a try.
//   - each return replaced by a jump to the end, where the result is on
//     the stack as the call would leave it.
//   - its references to its own class, a multifile part, made through the
//     facade, and calls of its class's private methods inlined in turn.
//   - the null checks of its parameters and kotlinc's InlineMarker calls
//     left out.
//
// A lambda passed for a parameter that the body only invokes (see
// inline.Param.Inlinable) is inlined too: it creates no object, and the
// body's loads of the parameter are left out. At each
// invoke, the invoke's arguments are on the stack, as Objects. They are
// stored in new locals, converted to the lambda's parameter types, and the
// lambda's body is generated there, as part of the enclosing function:
// its locals, this, loops and trys are the function's. Its result is boxed,
// as invoke's is. A body that invokes a lambda twice gets two copies of it.

// invokeFun calls a top-level or extension function of the class path,
// whose arguments are on the stack, or copies its body there if it is
// inline. A mask with bits set marks omitted arguments.
func (g *gen) invokeFun(x *syntax.Call, f *types.FunSym, mask argMask) {
	b := inlineBody(f, mask)
	if b == nil {
		if f.Suspend {
			g.calledSuspend(x)
		}
		if f.Facade == "" && f.Owner != nil && !f.Impl && !f.Ext {
			// A class's member, on the receiver below the arguments.
			g.invokeMember(f, f.Owner.This(), mask)
			return
		}
		g.invokeStatic(f.Facade, f, mask, false)
		return
	}
	if mask.any() {
		// name$default takes the masks and a marker after the arguments.
		g.pushMask(mask, types.DefaultBits(f))
	}
	g.inline(b, x)
	if f.Suspend {
		g.inlinedSuspend(x)
	}
}

// inlineBody returns the body that a call of f copies, or nil if it calls
// f: a public inline function whose body kc can't copy is called. With
// omitted arguments, it is f's name$default method's.
func inlineBody(f *types.FunSym, mask argMask) *inline.Body {
	in := f.Inline
	if in == nil {
		return nil
	}
	var b *inline.Body
	var err error
	if mask.any() {
		b, err = in.Defaults(types.DefaultBits(f))
	} else {
		b, err = in.Body()
	}
	switch {
	case err != nil && in.Private:
		panic("can't inline " + f.Name + ": " + err.Error()) // the checker reports it
	case err != nil:
		return nil
	}
	return b
}

// inlineLambda is a lambda whose body is being generated where an inlined
// function invokes it.
type inlineLambda struct {
	l     *syntax.Lambda
	end   *cf.Label // where its result is on the stack, as an Object
	depth int       // the stack depth where its body starts
	tries int       // len(g.tries) where its body starts
	// direct is set on a lambda inlined into a copy of the program's
	// inline function: its result is left as its own type, not boxed.
	direct bool
	// groups is the number of replace groups open where its body starts,
	// which its returns don't end: see composeInlineStart.
	groups int
	// marker is the Composer's marker that its body took, if a return
	// from the lambda of an inline composable returns from it (see
	// syntax.Lambda.Marked).
	marker *jumpMarker
}

type localKey struct {
	slot int
	kind byte // I, J, F, D or A
}

// inliner copies one body into the code being generated.
type inliner struct {
	g      *gen
	mapped map[int]int // the body's lines mapped so far: see mapLine
	c      *cf.Code
	b      *inline.Body
	x      *syntax.Call
	locals map[localKey]int
	// refs holds the type of the reference in each of the body's slots,
	// where it is known to be more specific than Object.
	refs   map[int]cf.VType
	labels map[int]*cf.Label // the frames' labels, by offset in the body
	// point is the suspension point being copied, between its markers,
	// and gaps the code of resume points that the body's handlers don't
	// protect.
	point  *suspendPoint
	gaps   *tryCtx
	finals map[int]int // the depths of the finally blocks copied, by theirs in the body
	pos    map[int]int // where the copy of each instruction starts, by offset in the body
	prefix []cf.VType  // the stack below the body's values
	start  []int       // the locals that hold a value where the body starts
	// callerLocals is the number of the caller's locals, allocated before
	// the body's: frames may add those that an inlined lambda assigns.
	callerLocals int
	end          *cf.Label
	snap         cf.Snapshot
	// lambdas are the inlined lambdas, by parameter; invokes are the
	// instructions that invoke them, and skip the parameters' loads.
	lambdas map[int]*syntax.Lambda
	invokes map[int]*syntax.Lambda
	skip    map[int]bool
	// owners are the copies of the program's inline functions whose
	// callers' code forwarded lambdas are: see srcInline.owners.
	owners map[*syntax.Lambda]*srcInline
	// reified are the classes of the call's type arguments for reified
	// type parameters, by the parameters' names, for the instructions the
	// body marks: also those of the private methods it inlines.
	reified map[string]string
	// renamed are the classes the body creates that the copy creates
	// copies of instead, with the call's type arguments: see
	// inline.Template.
	renamed map[string]string
	// typed are the parameters whose locals have their arguments' types.
	typed map[int]bool
	// regens are the templates the copy regenerates, by the index of
	// their new instruction, and regenAt by that of their constructor's
	// call: see findRegens.
	regens, regenAt map[int]*regenUse

	// cont is the local that holds the caller's continuation, the body's
	// last parameter, and contParam the parameter's slot in the body; -1
	// if the call isn't of a suspend function.
	cont, contParam int
}

// nullable reports whether a marked operation's type is nullable: the
// marker's, T?, or the call's type argument for T, String?.
func (in *inliner) nullable(r inline.Reified) bool {
	t, ok := in.g.reifiedTypes[r.Param]
	return r.Nullable || ok && t.N
}

// nullableInstanceOf generates x is C? for x on the stack: true for null
// too, as kotlinc's reifier does, without branches, as a template's copy
// does it in place (see inline.Template.Instantiate).
func nullableInstanceOf(c *cf.Code, cls string) {
	c.Op(cf.DUP)
	c.Invoke(cf.INVOKESTATIC, "java/util/Objects", "isNull", "(Ljava/lang/Object;)Z")
	c.Op(cf.SWAP)
	c.InstanceOf(cls)
	c.Op(cf.IOR)
}

// cls returns the class that the copy refers to for class name.
func (in *inliner) cls(name string) string {
	if n, ok := in.renamed[name]; ok {
		return n
	}
	return name
}

// desc returns a descriptor with the renamed classes.
func (in *inliner) desc(d string) string {
	for old, n := range in.renamed {
		d = strings.ReplaceAll(d, "L"+old+";", "L"+n+";")
	}
	return d
}

// instantiate generates the copy of template t that the body's
// instruction creates, as kotlinc names it: Class$method$$inlined$f$N. It
// reports whether the copy still operates on reified type parameters, of
// the inline function whose method this is: the copy keeps its markers,
// and is created after a needClassReification call, so that the
// function's copiers, in other modules too, copy it with their type
// arguments, as kotlinc's are.
func (in *inliner) instantiate(t *inline.Template) bool {
	g := in.g
	key := in.copyClassPrefix()
	g.shared.count[key]++
	name := key + "$" + strconv.Itoa(g.shared.count[key])
	reified, cloned := in.reified, false
	for p, typ := range g.reifiedTypes {
		if cls, ok := reified[p]; ok && typ.N && !strings.HasPrefix(cls, "?") && !strings.HasSuffix(cls, "?") {
			// A nullable type argument, whose checks are true for null.
			if !cloned {
				reified, cloned = maps.Clone(in.reified), true
			}
			reified[p] = cls + "?"
		}
	}
	// The names of non-null type arguments, for the messages of the null
	// checks of casts to them.
	names := map[string]string{}
	for p, typ := range g.reifiedTypes {
		if cls, ok := reified[p]; ok && !strings.HasPrefix(cls, "?") && !types.MayBeNull(typ) {
			names[p] = kotlinName(typ)
		}
	}
	sigs := map[string]string{}
	for p, t := range g.reifiedTypes {
		if !g.reifiedParam(t) {
			var w sigWriter
			w.typ(t, nil, declared)
			sigs[p] = w.String()
		}
	}
	reifiable := t.Reifiable(reified)
	copies, err := t.Instantiate(name, reified, sigs, names, in.renamed)
	if err != nil && reifiable {
		// A class whose markers kc can't keep: a copy erased, which the
		// function's copiers can't copy.
		reified, reifiable = maps.Clone(reified), false
		for p, cls := range reified {
			if strings.HasPrefix(cls, "?") {
				reified[p] = "java/lang/Object"
			}
		}
		copies, err = t.Instantiate(name, reified, sigs, names, in.renamed)
	}
	if err != nil {
		panic(err)
	}
	for _, c := range copies {
		g.shared.extra = append(g.shared.extra, Output{Name: c.Name, Bytes: c.Data})
	}
	if in.renamed == nil {
		in.renamed = map[string]string{}
	}
	in.renamed[t.Name] = name
	if reifiable && g.reifiedUse != nil {
		*g.reifiedUse = true // copies of the enclosing class create copies of this one
	}
	return reifiable
}

// inline copies the body b in place of a call whose arguments are on the
// stack, in the order of b's parameters. It leaves the result, of the
// type of b's descriptor. The call's lambdas marked Inline are inlined;
// x is nil for a body inlined into another.
func (g *gen) inline(b *inline.Body, x *syntax.Call) {
	g.inlineWith(b, x, nil)
}

// inlineWith copies the body b as inline does, after preset sets up the
// inliner: the lambdas of a template's field parameters (see
// regenMethod).
func (g *gen) inlineWith(b *inline.Body, x *syntax.Call, preset func(*inliner)) {
	c := g.code
	if !c.Reachable() {
		return // the call is never reached
	}
	if x != nil {
		saved, savedTypes, savedSers := g.reified, g.reifiedTypes, g.serializers
		g.reified, g.reifiedTypes = g.reifiedClasses(x)
		g.serializers = x.Serializers
		if x.Sym != nil {
			g.serializers = g.callSerializers(x, x.Sym)
		}
		defer func() { g.reified, g.reifiedTypes, g.serializers = saved, savedTypes, savedSers }()
	}
	// The copy's lines are mapped to the function's, for the line of the
	// outermost call, but for an inline-only function's, as kotlinc's;
	// a private method the body calls is copied as the body's.
	savedLine, savedFn := g.libLine, g.libFn
	defer func() { g.libLine, g.libFn = savedLine, savedFn }()
	if x != nil {
		g.libLine, g.libFn = g.callLine(x.Pos()), b.Name
		if i := x.Sym.Inline; i != nil && i.Private {
			g.libLine = -1
		}
	}
	in := &inliner{g: g, c: c, b: b, x: x, locals: map[localKey]int{}, refs: map[int]cf.VType{}, reified: g.reified,
		labels: map[int]*cf.Label{}, pos: map[int]int{},
		lambdas: map[int]*syntax.Lambda{}, invokes: map[int]*syntax.Lambda{}, skip: map[int]bool{}, typed: map[int]bool{},
		callerLocals: c.MaxLocals(), cont: -1, contParam: -1}
	in.inlineLambdas()
	if preset != nil {
		preset(in)
	}
	for i := len(b.Params) - 1; i >= 0; i-- {
		p := b.Params[i]
		if in.lambdas[i] != nil {
			if p.Field == "" {
				c.Op(cf.POP) // the placeholder of an inlined lambda
			}
			continue
		}
		k := kind(p.Desc)
		if k == 'A' {
			t := c.StackTop()
			in.refs[p.Slot] = t
			if t.Tag() == cf.VObject && !b.Stores(p.Slot) {
				// A parameter the body doesn't reassign keeps its
				// argument's type, so loads need no cast: kotlinc's
				// inliner follows a lambda only through plain loads.
				d := t.Class()
				if d[0] != '[' {
					d = "L" + d + ";"
				}
				l := c.AllocLocal(d)
				in.locals[localKey{p.Slot, k}] = l
				in.typed[p.Slot] = true
			}
		}
		c.Local(storeOpOf(kindDesc[k]), in.local(p.Slot, k))
		if x != nil && x.Sym.Suspend && i == len(b.Params)-1 && p.Desc == types.ContinuationDesc {
			// The caller's continuation, which its resume points restore.
			g.continuationAlias(in.local(p.Slot, k))
			in.cont, in.contParam = in.local(p.Slot, k), p.Slot
		}
	}
	// The caller's values go to locals meanwhile (see spillStack): a
	// handler starts with an empty stack, and HotSpot compiles a loop
	// on stack replacement only with one.
	spilled, ok := g.spillStack()
	if !ok && b.HasHandlers() {
		panic("an inlined function with exception handlers can't be an argument of a constructor call")
	}
	in.prefix, in.start, in.snap = c.Stack(), c.Assigned(), c.Snapshot()
	ret := b.Ret()
	in.end = cf.NewLabel()
	if ret[0] == 'L' || ret[0] == '[' {
		in.end = cf.NewJoin(ret)
	}
	line := c.LastLine()
	in.gaps = &tryCtx{loops: len(g.loops)}
	g.tries = append(g.tries, in.gaps)
	scope := c.Scope()
	in.copy()
	g.tries = g.tries[:len(g.tries)-1]
	c.Place(in.end)
	c.EndScope(scope)
	c.Line(line) // after the copy's lines and its inlined lambdas', the call's again
	g.unspill(spilled, ret)
}

// inlineLambdas finds the call's lambdas that are inlined, and the
// instructions that load and invoke their parameters.
func (in *inliner) inlineLambdas() {
	x := in.x
	if x == nil {
		return
	}
	first := 0
	if x.Sym.Ext {
		first = 1 // the receiver comes first on the JVM
	}
	if in.b.This || x.Sym.Impl {
		first++ // after the dispatch receiver, or a value class's value
	}
	for k, a := range x.Args {
		l, ok := a.(*syntax.Lambda)
		if ok && (!l.Inline || l.Template && !in.g.regenerates()) {
			continue // an object: see regenerates
		}
		if !ok {
			var owner *srcInline
			if l, owner = in.g.forwarded(a); l == nil {
				continue
			}
			if in.owners == nil {
				in.owners = map[*syntax.Lambda]*srcInline{}
			}
			in.owners[l] = owner
		}
		i := k
		if x.ArgMap != nil {
			i = x.ArgMap[k]
		}
		p := in.b.Params[first+i]
		if !p.Inlinable && !(p.IntoTemplate && ok && l.Template) {
			panic("a lambda is inlined for a parameter its function doesn't only invoke")
		}
		in.lambdas[first+i] = l
		for _, ld := range slices.Concat(p.Loads, p.Swaps) {
			in.skip[ld] = true
		}
		for _, inv := range p.Invokes {
			in.invokes[inv] = l
		}
	}
	in.findRegens()
}

// kind returns the kind of local that holds a value of a JVM type.
func kind(desc string) byte {
	switch desc[0] {
	case 'Z', 'B', 'C', 'S', 'I':
		return 'I'
	case 'J', 'F', 'D':
		return desc[0]
	}
	return 'A'
}

// kindDesc is the declared type of a local of each kind.
var kindDesc = map[byte]string{'I': "I", 'J': "J", 'F': "F", 'D': "D", 'A': "Ljava/lang/Object;"}

// vkind returns the kind of local that holds a value of a verification
// type.
func vkind(t cf.VType) byte {
	switch t.Tag() {
	case cf.VInt:
		return 'I'
	case cf.VLong:
		return 'J'
	case cf.VFloat:
		return 'F'
	case cf.VDouble:
		return 'D'
	}
	return 'A'
}

// local returns the local that holds the body's slot for values of a
// kind, allocating it on first use.
func (in *inliner) local(slot int, k byte) int {
	key := localKey{slot, k}
	l, ok := in.locals[key]
	if !ok {
		l = in.c.AllocLocal(kindDesc[k])
		in.locals[key] = l
	}
	return l
}

// label returns the label of the frame at an offset of the body. It is
// created when first needed: an object under construction on the frame's
// stack refers to the copy of its new instruction, which comes first.
func (in *inliner) label(off int) *cf.Label {
	if l := in.labels[off]; l != nil {
		return l
	}
	f := in.b.Frames[off]
	if f == nil {
		panic("inlined code jumps to an offset without a frame")
	}
	stack := slices.Clone(in.prefix)
	for k, t := range f.Stack {
		if p := in.b.FrameParams[off][k]; p >= 0 && in.lambdas[p] != nil {
			continue // an inlined lambda, which is never on the stack
		}
		if t.Tag() == cf.VUninit {
			pos, ok := in.pos[t.Off()]
			if !ok {
				panic("inlined code refers to an object it hasn't created")
			}
			n := in.b.Index[t.Off()]
			cls := in.cls(in.b.Insns[n].Class)
			if ru := in.regens[n]; ru != nil {
				cls = ru.name
			}
			t = cf.UninitType(cls, pos)
		} else if t.Tag() == cf.VObject && in.renamed[t.Class()] != "" {
			t = cf.ObjectType(in.cls(t.Class()))
		}
		stack = append(stack, t)
	}
	assigned := slices.Clone(in.start)
	for slot, t := range f.Locals {
		if t.Tag() != cf.VTop && !in.lambdaSlot(slot) {
			assigned = append(assigned, in.local(slot, vkind(t)))
		}
	}
	l := in.c.NewFrameLabel(stack, assigned)
	l.Below(in.callerLocals)
	in.labels[off] = l
	return l
}

// place places the label of the frame at an offset, and takes the types
// of the references in locals from the frame.
func (in *inliner) place(off int) {
	in.c.Place(in.label(off))
	clear(in.refs)
	for slot, t := range in.b.Frames[off].Locals {
		if t.Tag() == cf.VObject || t.Tag() == cf.VNull {
			in.refs[slot] = t
		}
	}
}

// debugInfo returns, by the body's offsets, the lines its copy records,
// and its local variables, which start and end there, if the copy has
// debug information. Its lines are the body's: see mapLine.
func (in *inliner) debugInfo() (lines map[int]int, starts, ends map[int][]cf.LocalVar) {
	g, b := in.g, in.b
	if g.noLines > 0 || g.libLine < 0 || b.Source == "" {
		return nil, nil, nil
	}
	lines = map[int]int{}
	for _, e := range b.Lines {
		lines[e[0]] = e[1]
	}
	starts, ends = map[int][]cf.LocalVar{}, map[int][]cf.LocalVar{}
	for _, v := range b.Vars {
		// An inline suspend function's $completion isn't in its copy.
		if in.lambdaSlot(v.Slot) || v.Name == "" || v.Name == "$completion" {
			continue
		}
		starts[v.Start] = append(starts[v.Start], v)
		ends[v.Start+v.Length] = append(ends[v.Start+v.Length], v)
	}
	return lines, starts, ends
}

// nameLocal names the copy's local of a local variable of the body, as
// kotlinc's copy names it: with $iv after it, but for the markers of
// inlined functions.
func (in *inliner) nameLocal(v cf.LocalVar) {
	name := v.Name
	if !strings.HasPrefix(name, "$i$f$") {
		name += "$iv"
	}
	in.c.NameLocal(in.local(v.Slot, kind(v.Desc)), name)
}

// mapLine returns the class's line for a line of the body, as kotlinc's
// SourceMapCopier maps it when the copy reaches it: its file's line, by
// the body's SMAP past the end of its class's file, for the line of the
// copy's call, the same each time the copy reaches it.
func (in *inliner) mapLine(l int) int {
	if l <= 0 {
		return 0
	}
	if out, ok := in.mapped[l]; ok {
		return out
	}
	g, b := in.g, in.b
	file, src := cf.SMAPFile{Name: b.Source, Path: b.Class}, l
	if smap := b.SMAP(); smap != nil && l > smap.Lines() {
		file, src = smap.Resolve(l)
	}
	out := g.mapLine(file, src, g.libLine)
	if in.mapped == nil {
		in.mapped = map[int]int{}
	}
	in.mapped[l] = out
	return out
}

// copy copies the body's instructions and exception handlers.
func (in *inliner) copy() {
	b, c := in.b, in.c
	lines, starts, ends := in.debugInfo()
	depth := in.g.finallyDepth
	for i := range b.Insns {
		ins := &b.Insns[i]
		if b.Frames[ins.Off] != nil {
			in.place(ins.Off)
		}
		for _, v := range ends[ins.Off] {
			if l, ok := in.locals[localKey{v.Slot, kind(v.Desc)}]; ok {
				c.EndLocal(l)
			}
		}
		for _, v := range starts[ins.Off] {
			in.nameLocal(v)
		}
		if l := in.mapLine(lines[ins.Off]); l > 0 {
			c.Line(l)
		}
		in.pos[ins.Off] = c.Pos()
		in.gaps.protects = b.Covered(ins.Off)
		if k, ok := b.Suspends[i]; ok && c.Reachable() {
			if k == inline.BeforeSuspend && in.cont >= 0 && in.g.wrapsContinuation() {
				// As kotlinc's: the call takes the wrapped continuation
				// in place of its load, or else the wrapped one replaces
				// the caller's.
				in.g.wrapContinuation(in.cont, nil)
				if !in.loadsContinuation(i - 2) {
					c.Local(cf.ASTORE, in.cont)
				}
			}
			in.point = in.g.inlineSuspend(k, in.point)
		}
		if in.loadsContinuation(i) && in.g.wrapsContinuation() {
			continue // wrapped at the marker
		}
		if m, ok := b.Finals[i]; ok {
			in.finallyMark(m)
		}
		if !b.Drop[i] && !in.skip[i] {
			in.insn(i)
		}
	}
	in.g.finallyDepth = depth
	in.pos[len(b.Code)] = c.Pos()
	for _, h := range b.Handlers {
		class := h.Catch
		if r, ok := b.CatchReified(h); ok && !strings.HasPrefix(in.reified[r.Param], "?") {
			class = in.reified[r.Param] // catch (e: E) catches E's type argument
		}
		c.Catch(in.snap, in.gaps.ranges(in.pos[h.Start], in.pos[h.End]), in.label(h.Handler), class)
	}
}

// finallyMark copies a marker of a finally block of the body in the
// method of an inline function, whose copies need it too: with the depth
// that the block has there.
func (in *inliner) finallyMark(m inline.FinallyMark) {
	g := in.g
	if !g.marksFinally {
		return
	}
	if m.Start {
		g.finallyDepth++
		if in.finals == nil {
			in.finals = map[int]int{}
		}
		in.finals[m.Depth] = g.finallyDepth
		g.finallyMark("finallyStart", g.finallyDepth)
	} else if d, ok := in.finals[m.Depth]; ok {
		g.finallyMark("finallyEnd", d)
		g.finallyDepth = d - 1
	}
}

// loadsContinuation reports whether instruction i of the body loads the
// caller's continuation for the call that a suspension point's marker
// after it starts.
func (in *inliner) loadsContinuation(i int) bool {
	b := in.b
	if i < 0 || i+2 >= len(b.Insns) || in.cont < 0 || b.Drop[i] || in.skip[i] {
		return false
	}
	ins := &b.Insns[i]
	k, ok := b.Suspends[i+2]
	return ins.Op == cf.ALOAD && ins.Local == in.contParam && !b.Stores(in.contParam) && ok && k == inline.BeforeSuspend &&
		b.Frames[b.Insns[i+1].Off] == nil && b.Frames[b.Insns[i+2].Off] == nil
}

// serializerCall returns the index of the call of serializer<T>(), or
// of a module's serializer<T>(), as kotlinc compiles it with the
// serialization plugin's marker, whose typeOf<T>() placeholder is at
// index i, if T's serializer is known; else -1. pop is set if the
// module is on the stack below the placeholder.
func (in *inliner) serializerCall(i int, r inline.Reified) (end int, pop bool) {
	b := in.b
	if r.Nullable || in.g.serializers[r.Param] == nil || i+3 >= len(b.Insns) {
		return -1, false
	}
	name, magic := &b.Insns[i+1], &b.Insns[i+2]
	if name.Op != cf.LDC && name.Op != cf.LDC_W || name.Const != cf.ConstString ||
		magic.Op != cf.INVOKESTATIC || magic.Owner != "kotlin/jvm/internal/MagicApiIntrinsics" || magic.Name != "voidMagicApiCall" {
		return -1, false
	}
	end = i + 3
	var desc string
	switch name.Str {
	case "kotlinx.serialization.serializer.simple":
		desc = "(Lkotlin/reflect/KType;)Lkotlinx/serialization/KSerializer;"
	case "kotlinx.serialization.serializer.withModule":
		desc = "(Lkotlinx/serialization/modules/SerializersModule;Lkotlin/reflect/KType;)Lkotlinx/serialization/KSerializer;"
		// The module is below, or loaded and swapped below.
		pop = true
		if i+5 < len(b.Insns) && b.Insns[i+3].Op == cf.ALOAD && b.Insns[i+4].Op == cf.SWAP {
			end, pop = i+5, false
		}
	default:
		return -1, false
	}
	for k := i + 1; k <= end; k++ {
		if b.Frames[b.Insns[k].Off] != nil || b.Drop[k] {
			return -1, false
		}
	}
	call := &b.Insns[end]
	if call.Op != cf.INVOKESTATIC || call.Owner != "kotlinx/serialization/SerializersKt" || call.Name != "serializer" || call.Desc != desc {
		return -1, false
	}
	return end, pop
}

// insn copies the instruction at index i.
func (in *inliner) insn(i int) {
	b, c := in.b, in.c
	if !c.Reachable() {
		return // after a lambda that doesn't complete normally
	}
	ins := &b.Insns[i]
	if b.Fakes[i] {
		if in.g.sm != nil {
			in.g.currentContinuation()
			return
		}
		in.g.mark(inline.FakeContinuation) // still a placeholder, in a copy that is inlined in turn
	}
	if in.regenInsn(i) {
		return
	}
	if t := b.Templates[i]; t != nil && in.instantiate(t) {
		c.Invoke(cf.INVOKESTATIC, intrinsics, "needClassReification", "()V")
	}
	if t := b.Copies[i]; t != nil && in.g.publicInline && in.renamed[t.Name] == "" {
		// In the method of a public inline function, which kotlinc's
		// inliner copies into callers in other modules with the classes
		// it creates: they must be this module's, as kotlinc's copy is.
		in.instantiate(t)
	}
	if r, ok := b.Reified[i]; ok && r.Kind == inline.Catch {
		// The astore of a catch block of a reified type, whose handler
		// copy catches the type argument: still a reified type parameter,
		// the marker for the copies of this copy.
		if name, ok := strings.CutPrefix(in.reified[r.Param], "?"); ok {
			if r.Nullable && !strings.HasSuffix(name, "?") {
				name += "?"
			}
			c.Iconst(int32(r.Kind))
			c.Sconst(name)
			c.Invoke(cf.INVOKESTATIC, intrinsics, "reifiedOperationMarker", "(ILjava/lang/String;)V")
		}
	} else if ok {
		cls, ok := in.reified[r.Param]
		if !ok {
			panic("no type argument for reified type parameter " + r.Param)
		}
		if name, ok := strings.CutPrefix(cls, "?"); ok {
			// Still a reified type parameter: the marker, with its name,
			// and the erased instruction, for the copies of this copy.
			if r.Nullable && !strings.HasSuffix(name, "?") {
				name += "?"
			}
			c.Iconst(int32(r.Kind))
			c.Sconst(name)
			c.Invoke(cf.INVOKESTATIC, intrinsics, "reifiedOperationMarker", "(ILjava/lang/String;)V")
			switch {
			case r.Kind == inline.TypeOf:
				c.Op(cf.ACONST_NULL)
			case r.Kind == inline.Enum && ins.Op == cf.ICONST_0:
				c.Iconst(0)
				c.ANewArray("java/lang/Enum") // the placeholder's dropped anewarray
			case r.Kind == inline.Enum:
				c.Op(cf.ACONST_NULL)
			case r.Kind == inline.SafeAs || r.Kind == inline.As:
				c.Checkcast(ins.Class)
			case r.Kind == inline.NewArray:
				c.ANewArray(ins.Class)
			case r.Kind == inline.Is:
				c.InstanceOf(ins.Class)
			case r.Kind == inline.JavaClass:
				c.LdcClass(ins.Class)
			}
			return
		}
		switch r.Kind {
		case inline.TypeOf:
			if end, pop := in.serializerCall(i, r); end > 0 {
				// serializer<T>() of a T whose serializer is known: the
				// plugin's serializer.
				if pop {
					c.Op(cf.POP)
				}
				in.g.expr(in.g.serializers[r.Param])
				for k := i + 1; k <= end; k++ {
					in.skip[k] = true
				}
				return
			}
			t := in.g.reifiedTypes[r.Param]
			if r.Nullable {
				t = t.Nullable()
			}
			in.g.typeOf(t)
		case inline.NewArray:
			c.ANewArray(cls)
		case inline.As:
			if t, ok := in.g.reifiedTypes[r.Param]; ok && !r.Nullable && !types.MayBeNull(t) {
				// x as String throws for null, as kotlinc's reifier has it.
				in.g.checkCastNotNull(t)
			}
			c.Checkcast(cls)
		case inline.SafeAs:
			// x as? C: x if it is a C, else null.
			ok, end := cf.NewLabel(), cf.NewJoin(refDesc(cls))
			c.Op(cf.DUP)
			c.InstanceOf(cls)
			c.Jump(cf.IFNE, ok)
			c.Op(cf.POP)
			c.Op(cf.ACONST_NULL)
			c.Jump(cf.GOTO, end)
			c.Place(ok)
			c.Checkcast(cls)
			c.Place(end)
		case inline.Is:
			if in.nullable(r) {
				nullableInstanceOf(c, cls)
			} else {
				c.InstanceOf(cls)
			}
		case inline.JavaClass:
			c.LdcClass(cls)
		case inline.Enum:
			if ins.Op == cf.ICONST_0 {
				c.Invoke(cf.INVOKESTATIC, cls, "values", "()[L"+cls+";") // enumValues
			} else {
				c.LdcClass(cls) // enumValueOf: Enum.valueOf(C.class, name)
			}
		}
		return
	}
	switch op := ins.Op; {
	case op == cf.BIPUSH || op == cf.SIPUSH:
		c.Iconst(int32(ins.Int))
	case op == cf.LDC:
		switch ins.Const {
		case cf.ConstInt:
			c.Iconst(int32(ins.Int))
		case cf.ConstFloat:
			c.Fconst(float32(ins.Float))
		case cf.ConstLong:
			c.Lconst(ins.Int)
		case cf.ConstDouble:
			c.Dconst(ins.Float)
		case cf.ConstString:
			c.Sconst(ins.Str)
		case cf.ConstClass:
			c.LdcClass(ins.Class)
		}
	case op == cf.ALOAD:
		t, ok := in.refs[ins.Local]
		if ok && t.Tag() == cf.VNull {
			c.Op(cf.ACONST_NULL) // the verifier knows it is null
			break
		}
		c.Local(cf.ALOAD, in.local(ins.Local, 'A'))
		if ok && t.Tag() == cf.VObject && t.Class() != "java/lang/Object" && !in.typed[ins.Local] && !nullChecked(b.Insns, i) {
			c.Checkcast(in.cls(t.Class()))
		}
	case cf.ILOAD <= op && op <= cf.DLOAD:
		c.Local(op, in.local(ins.Local, "IJFD"[op-cf.ILOAD]))
	case op == cf.ASTORE:
		t := c.StackTop()
		if t.Tag() == cf.VUninit {
			panic("inlined code stores an object under construction")
		}
		in.refs[ins.Local] = t
		c.Local(cf.ASTORE, in.local(ins.Local, 'A'))
	case cf.ISTORE <= op && op <= cf.DSTORE:
		c.Local(op, in.local(ins.Local, "IJFD"[op-cf.ISTORE]))
	case op == cf.IINC:
		c.Iinc(in.local(ins.Local, 'I'), int(ins.Int))
	case cf.IFEQ <= op && op <= cf.IF_ACMPNE, op == cf.GOTO, op == cf.IFNULL, op == cf.IFNONNULL:
		c.Jump(op, in.label(ins.Target))
	case op == cf.TABLESWITCH || op == cf.LOOKUPSWITCH:
		targets := make([]*cf.Label, len(ins.Targets))
		for k, t := range ins.Targets {
			targets[k] = in.label(t)
		}
		if op == cf.TABLESWITCH {
			c.TableSwitch(ins.Keys[0], in.label(ins.Target), targets)
		} else {
			c.LookupSwitch(in.label(ins.Target), ins.Keys, targets)
		}
	case cf.IRETURN <= op && op <= cf.ARETURN:
		if c.Depth() > len(in.prefix)+1 {
			// Values the body left below its result are dropped.
			d := typeDesc(c.StackTop())
			tmp := c.AllocLocal(d)
			c.Local(storeOpOf(d), tmp)
			c.PopTo(len(in.prefix))
			c.Local(loadOpOf(d), tmp)
		}
		in.toEnd(i)
	case op == cf.RETURN:
		c.PopTo(len(in.prefix))
		in.toEnd(i)
	case op == cf.GETSTATIC && ins.Name == assertionsDisabled && ins.Desc == "Z":
		// An inline function compiled with -Xassertions=jvm reads its
		// class's field, package-private: the copy asks the class it is
		// copied into, as kotlinc's inliner does.
		in.g.assertionsDisabled()
	case cf.GETSTATIC <= op && op <= cf.PUTFIELD:
		c.FieldInsn(op, in.cls(b.Owner(ins.Owner)), ins.Name, in.desc(ins.Desc))
	case cf.INVOKEVIRTUAL <= op && op <= cf.INVOKEINTERFACE:
		in.invoke(i)
	case op == cf.INVOKEDYNAMIC:
		// String concatenation (see inline.Analyze): the same call site,
		// with the bootstrap method in this class.
		bsm, p := ins.Bootstrap, &in.g.cls.Pool
		ref := p.Method(bsm.Owner, bsm.Name, bsm.Desc)
		if bsm.Iface {
			ref = p.InterfaceMethod(bsm.Owner, bsm.Name, bsm.Desc)
		}
		args := []uint16{}
		for _, a := range bsm.Args {
			switch a.Kind {
			case cf.ConstInt:
				args = append(args, p.Int(int32(a.Int)))
			case cf.ConstFloat:
				args = append(args, p.Float(float32(a.Float)))
			case cf.ConstLong:
				args = append(args, p.Long(a.Int))
			case cf.ConstDouble:
				args = append(args, p.Double(a.Float))
			case cf.ConstString:
				args = append(args, p.String(a.Str))
			case cf.ConstClass:
				args = append(args, p.Class(in.cls(a.Str)))
			default:
				panic("invokedynamic with a method handle or method type argument") // see inline.Analyze
			}
		}
		c.InvokeDynamic(p.Bootstrap(p.MethodHandle(bsm.Kind, ref), args...), ins.Name, in.desc(ins.Desc))
	case op == cf.NEW:
		c.New(in.cls(ins.Class))
	case op == cf.NEWARRAY:
		c.NewArray(byte(ins.Int))
	case op == cf.ANEWARRAY:
		c.ANewArray(ins.Class)
	case op == cf.CHECKCAST:
		c.Checkcast(in.cls(ins.Class))
	case op == cf.INSTANCEOF:
		c.InstanceOf(in.cls(ins.Class))
	case op == cf.MULTIANEWARRAY:
		c.MultiANewArray(ins.Class, int(ins.Int))
	default:
		c.Op(op)
	}
}

// nullChecked reports whether load i is of a parameter that the next
// instructions pass to Intrinsics.checkNotNullParameter, which needs no
// cast: kotlinc's inliner, run with assertions, wants the load right
// before the parameter's name, where it removes the checks of lambdas.
func nullChecked(insns []cf.Insn, i int) bool {
	if i+2 >= len(insns) {
		return false
	}
	name, call := &insns[i+1], &insns[i+2]
	return name.Op == cf.LDC && name.Const == cf.ConstString && call.Op == cf.INVOKESTATIC && call.Owner == intrinsics &&
		(call.Name == "checkNotNullParameter" || call.Name == "checkParameterIsNotNull")
}

// lambdaSlot reports whether a slot holds the parameter of an inlined
// lambda, which the copy never assigns.
func (in *inliner) lambdaSlot(slot int) bool {
	for j := range in.lambdas {
		if in.b.Params[j].Slot == slot {
			return true
		}
	}
	// A local that holds a template's field parameter.
	if pi, ok := in.b.Aliases[slot]; ok && in.lambdas[pi] != nil {
		return true
	}
	return false
}

// toEnd jumps from the return at index i to the end of the copy, unless
// the return is the body's last instruction: the end follows it.
func (in *inliner) toEnd(i int) {
	if i < len(in.b.Insns)-1 {
		in.c.Jump(cf.GOTO, in.end)
	}
}

// invoke copies a method call: a private method of the body's class is
// inlined.
func (in *inliner) invoke(i int) {
	b, c := in.b, in.c
	ins := &b.Insns[i]
	if sub := b.Calls[i]; sub != nil {
		in.g.inline(sub, nil)
		return
	}
	if l := in.invokes[i]; l != nil {
		// A jump out of the lambda leaves the body's trys around the
		// invoke, whose finally blocks it runs: withLock's unlock().
		g := in.g
		fs, _ := b.Finallies(ins.Off)
		n := len(g.tries)
		for k := len(fs) - 1; k >= 0; k-- {
			f := fs[k]
			g.tries = append(g.tries, &tryCtx{loops: len(g.loops), copyFinally: func() { in.copyFinally(f) }})
		}
		line := c.LastLine()
		if owner := in.owners[l]; owner != nil {
			// A forwarded lambda: the code of that copy's caller.
			saved, savedNoLines, savedLines := g.srcInl, g.noLines, g.lines
			g.srcInl, g.noLines, g.lines = owner.outer, owner.noLines, owner.lines
			g.inlineLambda(l)
			g.srcInl, g.noLines, g.lines = saved, savedNoLines, savedLines
		} else {
			g.inlineLambda(l)
		}
		if g.libLine > 0 {
			c.Line(line) // after the lambda's lines, the body's again
		}
		g.tries = g.tries[:n]
		return
	}
	owner, d := in.cls(b.Owner(ins.Owner)), in.desc(ins.Desc)
	switch {
	case ins.Op == cf.INVOKEINTERFACE:
		c.InvokeInterface(owner, ins.Name, d)
	case ins.Iface && ins.Op == cf.INVOKESTATIC:
		c.InvokeStaticInterface(owner, ins.Name, d)
	case ins.Iface && ins.Op == cf.INVOKESPECIAL:
		c.InvokeSpecialInterface(owner, ins.Name, d)
	default:
		c.Invoke(ins.Op, owner, ins.Name, d)
	}
}

// copyFinally copies the finally block f of the body, for a jump out of
// its try in an inlined lambda. The copy isn't in the range of the body's
// handlers, and the locals' references have their types at the handler.
// Its jump targets have labels of their own, whose frames the copy's
// edges give: the handler's frames have its exception in a local. The
// block's own handlers protect their copied ranges.
func (in *inliner) copyFinally(f inline.Finally) {
	c := in.c
	if !c.Reachable() {
		return // after a finally block inside it that throws
	}
	start := c.Pos()
	saved, savedLabels, savedFinals := maps.Clone(in.refs), in.labels, in.finals
	in.finals = nil
	clear(in.refs)
	for slot, t := range in.b.Frames[f.Frame].Locals {
		if t.Tag() == cf.VObject || t.Tag() == cf.VNull {
			in.refs[slot] = t
		}
	}
	in.labels = map[int]*cf.Label{}
	for k := f.Start; k < f.End; k++ {
		off := in.b.Insns[k].Off
		fr := in.b.Frames[off]
		if fr == nil {
			continue
		}
		in.labels[off] = cf.NewLabel()
		if n := len(fr.Stack); n > 0 && !slices.ContainsFunc(f.Handlers, func(h cf.Handler) bool { return h.Handler == off }) {
			in.labels[off] = cf.NewJoin(typeDesc(fr.Stack[n-1])) // of x in println(if (b) x else y)
		}
	}
	type tryStart struct {
		snap cf.Snapshot
		pos  int
	}
	starts := map[int]tryStart{} // by the handler's index in f.Handlers
	for k := f.Start; k < f.End; k++ {
		off := in.b.Insns[k].Off
		// A range ends before its handler's code, whose label is
		// reachable once the handler is added.
		for i, h := range f.Handlers {
			if s, ok := starts[i]; ok && h.End == off {
				c.Catch(s.snap, [][2]int{{s.pos, c.Pos()}}, in.labels[h.Handler], h.Catch)
				delete(starts, i)
			}
		}
		if in.b.Frames[off] != nil {
			in.place(off)
		}
		for i, h := range f.Handlers {
			if h.Start == off {
				starts[i] = tryStart{c.Snapshot(), c.Pos()}
			}
		}
		if m, ok := in.b.Finals[k]; ok {
			in.finallyMark(m)
		}
		if !in.b.Drop[k] && !in.skip[k] {
			in.insn(k)
		}
	}
	in.refs, in.labels, in.finals = saved, savedLabels, savedFinals
	in.gaps.gaps = append(in.gaps.gaps, [2]int{start, c.Pos()})
}

// typeDesc returns the descriptor of a local that can hold a value of a
// verification type.
func typeDesc(t cf.VType) string {
	switch t.Tag() {
	case cf.VInt:
		return "I"
	case cf.VLong:
		return "J"
	case cf.VFloat:
		return "F"
	case cf.VDouble:
		return "D"
	case cf.VObject:
		if c := t.Class(); c[0] == '[' {
			return c
		}
		return "L" + t.Class() + ";"
	}
	return "Ljava/lang/Object;"
}

// refDesc returns the descriptor of a reference type by its internal
// name: an array's is its name.
func refDesc(cls string) string {
	if strings.HasPrefix(cls, "[") {
		return cls
	}
	return "L" + cls + ";"
}

// reifiedClasses returns the classes of call x's type arguments for its
// function's reified type parameters, by name: boxes for primitives.
func (g *gen) reifiedClasses(x *syntax.Call) (map[string]string, map[string]types.Type) {
	if x.Reified == nil || x.Sym == nil {
		return nil, nil
	}
	m := map[string]string{}
	ts := map[string]types.Type{}
	for i, tp := range x.Sym.TypeParams {
		if tp.Reified && i < len(x.Reified) {
			t := g.reify(x.Reified[i])
			ts[tp.Name] = t
			if g.reifiedParam(t) {
				// A reified type parameter of the inline function whose
				// method this is: the copy keeps the markers, with its name.
				name := t.Param().Name
				if t.N {
					name += "?"
				}
				m[tp.Name] = "?" + name
				continue
			}
			m[tp.Name] = types.ClassName(types.Erase(t))
		}
	}
	return m, ts
}

// inlineLambda generates the body of an inlined lambda where the function
// invokes it. The invoke's arguments are on the stack, as Objects; the
// lambda's result is left there, as an Object.
func (g *gen) inlineLambda(l *syntax.Lambda) {
	c := g.code
	if !c.Reachable() {
		return
	}
	scope := c.Scope()
	defer c.EndScope(scope)
	composer, flags := -1, []int(nil)
	if l.Composable {
		composer, flags = g.composeInvoke(l)
	}
	params := l.ParamSyms()
	args := make([]int, len(params))
	for k := len(args) - 1; k >= 0; k-- {
		args[k] = c.AllocLocal("Ljava/lang/Object;")
		c.Local(cf.ASTORE, args[k])
	}
	for k, p := range params {
		if size(p.Type) == 0 {
			continue
		}
		c.Local(cf.ALOAD, args[k])
		g.castErased(types.AnyType.Nullable(), p.Type)
		g.setSlot(p, c.AllocLocal(desc(p.Type)))
		g.named(p)
		c.Local(storeOp(p.Type), g.slot(p))
	}
	// The lambda is the caller's code: its calls of inline functions
	// are mapped for their own lines.
	fn, savedLine := g.libFn, g.libLine
	g.libLine = 0
	defer func() { g.libLine = savedLine }()
	defer g.lambdaMarker(fn, l)()
	// The function's values on the stack, as sum in sum += f(x), go to
	// locals meanwhile: see spillStack.
	spilled, _ := g.spillStack()
	ctx := &inlineLambda{l: l, end: cf.NewJoin("Ljava/lang/Object;"), depth: c.Depth(), tries: len(g.tries)}
	g.inl = append(g.inl, ctx)
	restore := g.composeInlineStart(ctx, composer, flags, g.scope())
	if l.Ret.K == types.Unit {
		g.block(l.Body, types.UnitType, false)
	} else {
		g.block(l.Body, l.Ret, true)
	}
	g.composeInlineEnd(ctx)
	g.inlineResult(ctx)
	restore()
	g.inl = g.inl[:len(g.inl)-1]
	c.Place(ctx.end)
	g.unspill(spilled, "Ljava/lang/Object;")
}

// inlineResult boxes the result of an inlined lambda, of its result type
// (nothing for Unit), as invoke returns it.
func (g *gen) inlineResult(ctx *inlineLambda) {
	if !g.code.Reachable() || ctx.direct {
		return
	}
	if ret := ctx.l.Ret; ret.K == types.Unit {
		g.code.FieldInsn(cf.GETSTATIC, "kotlin/Unit", "INSTANCE", "Lkotlin/Unit;")
	} else {
		g.coerce(ret, types.AnyType.Nullable())
	}
}

// inlineReturn generates return@label from an inlined lambda, which may
// be left from inlined lambdas inside it: the value is computed, the
// finally blocks of the trys in the lambda that it leaves run, and the
// values left on the stack in the lambda are dropped.
func (g *gen) inlineReturn(x *syntax.Jump) {
	c := g.code
	var ctx *inlineLambda
	for _, l := range g.inl {
		if l.l == x.Lambda {
			ctx = l
		}
	}
	if ctx == nil {
		panic("return@" + x.Label + " leaves a lambda that isn't being generated")
	}
	ret := ctx.l.Ret
	g.resultAs(x.X, ret)
	if !c.Reachable() {
		return
	}
	tmp := -1
	if size(ret) > 0 {
		tmp = c.AllocLocal(desc(ret))
		c.Local(storeOp(ret), tmp)
	}
	if x.ToMarker {
		defer g.toMarker(ctx.marker)()
	}
	ended := g.leaveGrouped(ctx.tries, ctx.groups, false)
	c.PopTo(ctx.depth)
	if tmp >= 0 {
		c.Local(loadOp(ret), tmp)
	}
	if !ended {
		g.endGroups(ctx.groups)
	}
	g.inlineResult(ctx)
	c.Jump(cf.GOTO, ctx.end)
}

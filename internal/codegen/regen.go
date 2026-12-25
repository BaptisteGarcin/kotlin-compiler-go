package codegen

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/inline"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Lambdas passed for the parameters of a library's inline function that
// its body passes to the constructor of a lambda or object, a template
// that keeps them in fields its methods only invoke (thenBy's comparator,
// inline.Regen), are inlined into a copy of that class, as kotlinc's
// inliner does it: the copy, Caller$f$$inlined$name$N, has the
// template's other fields, and the lambdas' captures and the caller's
// this in fields of their own; its methods are the template's, copied as
// inline bodies whose field parameters are the lambdas.

// regenUse is a template that a copy regenerates.
type regenUse struct {
	r       *inline.Regen
	name    string
	lambdas map[string]*syntax.Lambda // by field
	this    bool                      // a lambda uses this, which this$0 keeps
	caps    []*types.VarSym           // the lambdas' captures
	ctor    string                    // the constructor's descriptor
	made    bool
}

// regenerates reports whether the code being generated regenerates the
// templates that it passes lambdas marked syntax.Lambda.Template to: not
// in the method of a public inline function, which kotlinc's inliner
// copies, with the classes it creates, into other modules. The lambdas
// are objects there.
func (g *gen) regenerates() bool {
	return !g.publicInline
}

// regenField names the field of a regenerated class that keeps a capture,
// as kotlinc's: $x$inlined.
func regenField(v *types.VarSym) string {
	return lambdaField(v) + "$inlined"
}

// findRegens records the templates of the body that the copy
// regenerates: those whose lambda parameters all get inlined lambdas.
func (in *inliner) findRegens() {
	for n, r := range in.b.Regens {
		ru := &regenUse{r: r, lambdas: map[string]*syntax.Lambda{}}
		ks := slices.Sorted(func(yield func(int) bool) {
			for k := range r.Args {
				if !yield(k) {
					return
				}
			}
		})
		for _, k := range ks {
			l := in.lambdas[r.Args[k]]
			if l == nil || !l.Template {
				ru = nil
				break
			}
			ru.lambdas[r.Fields[k]] = l
			ru.this = ru.this || l.This
			for _, v := range l.Captures {
				if !slices.Contains(ru.caps, v) {
					ru.caps = append(ru.caps, v)
				}
			}
		}
		if ru == nil {
			// Lambdas are inlined only where the checker saw that all are.
			for _, pi := range r.Args {
				if in.lambdas[pi] != nil {
					panic("a template's lambda is inlined without the others")
				}
			}
			continue
		}
		d := "("
		for k, pd := range cf.DescParams(r.Ctor) {
			if _, ok := r.Args[k]; !ok {
				d += pd
			}
		}
		if ru.this {
			d += "L" + in.g.thisClass().Name + ";"
		}
		for _, v := range ru.caps {
			d += storageDesc(v)
		}
		ru.ctor = d + ")V"
		if in.regens == nil {
			in.regens, in.regenAt = map[int]*regenUse{}, map[int]*regenUse{}
		}
		in.regens[n], in.regenAt[r.Init] = ru, ru
	}
}

// regenInsn copies instruction i if it creates a regenerated template:
// its new creates the copy, which is generated first, and its
// constructor's call takes the lambdas' captures in place of the
// lambdas. It reports whether it did.
func (in *inliner) regenInsn(i int) bool {
	g, c := in.g, in.c
	if ru := in.regens[i]; ru != nil {
		if !ru.made {
			in.regenerate(ru)
		}
		c.New(ru.name)
		return true
	}
	ru := in.regenAt[i]
	if ru == nil {
		return false
	}
	if ru.this {
		g.loadThis()
		if g.thisClass().Value {
			// Boxed, as a lambda's class keeps it: see loadThis.
			g.boxValue(g.thisClass().This())
		}
	}
	for _, v := range ru.caps {
		g.loadStorage(v)
	}
	c.Invoke(cf.INVOKESPECIAL, ru.name, "<init>", ru.ctor)
	return true
}

// regenerate generates the copy of a template.
func (in *inliner) regenerate(ru *regenUse) {
	g, r := in.g, ru.r
	key := in.copyClassPrefix()
	for ru.name == "" || g.file.Named[ru.name] {
		g.shared.count[key]++
		ru.name = key + "$" + strconv.Itoa(g.shared.count[key])
	}
	ru.made = true
	super := r.Info.Super
	if super == "" {
		super = "java/lang/Object"
	}
	c := g.newClass(cf.AccPublic|cf.AccFinal|cf.AccSuper, ru.name, super)
	c.ParamNames = false // as kotlinc writes the classes it copies
	c.Interfaces = slices.Clone(r.Info.Interfaces)
	c.Signature = r.Info.Sig
	for _, f := range r.Info.Fields {
		if r.LambdaField(f.Name) {
			continue
		}
		c.AddField(f.Access, f.Name, f.Desc)
		if f.Sig != "" {
			c.LastField().SetSignature(f.Sig)
		}
	}
	owner := ""
	if ru.this {
		owner = "L" + g.thisClass().Name + ";"
		c.AddField(cf.AccFinal|cf.AccSynthetic, "this$0", owner)
	}
	for _, v := range ru.caps {
		c.AddField(cf.AccFinal|cf.AccSynthetic, regenField(v), storageDesc(v))
	}

	// The constructor: the template's stores of its other parameters,
	// the captures', and its call of the superclass's constructor.
	code := c.NewMethod(cf.AccPublic, "<init>", ru.ctor)
	code.AllocLocal("L" + ru.name + ";")
	ds := cf.DescParams(r.Ctor)
	slots := map[int]int{}  // the template's parameters' new locals, by index
	byslot := map[int]int{} // the template's parameters, by slot
	s := 1
	for k, d := range ds {
		byslot[s] = k
		s += cf.KindOf(d).Size
		if _, ok := r.Args[k]; !ok {
			slots[k] = code.AllocLocal(d)
		}
	}
	thisSlot := -1
	if ru.this {
		thisSlot = code.AllocLocal(owner)
	}
	capSlots := make([]int, len(ru.caps))
	for k, v := range ru.caps {
		capSlots[k] = code.AllocLocal(storageDesc(v))
	}
	for _, st := range r.Stores {
		code.Local(cf.ALOAD, 0)
		code.Local(loadOpOf(st.Desc), slots[st.Param])
		code.FieldInsn(cf.PUTFIELD, ru.name, st.Field, st.Desc)
	}
	if ru.this {
		code.Local(cf.ALOAD, 0)
		code.Local(cf.ALOAD, thisSlot)
		code.FieldInsn(cf.PUTFIELD, ru.name, "this$0", owner)
	}
	for k, v := range ru.caps {
		code.Local(cf.ALOAD, 0)
		code.Local(loadOpOf(storageDesc(v)), capSlots[k])
		code.FieldInsn(cf.PUTFIELD, ru.name, regenField(v), storageDesc(v))
	}
	code.Local(cf.ALOAD, 0)
	for _, ins := range slices.Concat(r.Super, r.After) {
		switch op := ins.Op; {
		case op == cf.INVOKESPECIAL:
			code.Invoke(cf.INVOKESPECIAL, ins.Owner, "<init>", ins.Desc)
		case op == cf.PUTFIELD:
			code.FieldInsn(op, ru.name, ins.Name, ins.Desc)
		case op == cf.ALOAD && ins.Local == 0:
			code.Local(op, 0)
		case cf.ILOAD <= op && op <= cf.ALOAD:
			code.Local(op, slots[byslot[ins.Local]])
		case op == cf.ACONST_NULL:
			code.Op(op)
		default:
			code.Iconst(int32(ins.Int))
		}
	}
	code.Op(cf.RETURN)
	finishCode(code)

	c.SourceFile = filepath.Base(g.file.Path) // for the methods' lines: see mapLine
	for _, m := range r.Methods {
		in.regenMethod(c, ru, m)
	}
	line := 0
	if in.x != nil {
		line = in.x.Pos().Line
	}
	g.localClass(c, g.cls, g.code.Name(), g.code.Desc(), line, kmeta.WriteSynthetic())
}

// regenMethod generates a method of a template's copy: the template's
// method, copied as an inline body whose field parameters are the
// lambdas, which read their captures from the copy's fields.
func (in *inliner) regenMethod(c *cf.Class, ru *regenUse, m inline.RegenMethod) {
	g := in.g
	lc := &lambdaCtx{slots: map[*types.VarSym]int{}, class: true}
	rg := &gen{file: g.file, cls: c, owner: g.thisClass(), shared: g.shared, copied: g.copyStack(), prefix: m.Name + "$lambda",
		lam: lc, noLines: g.noLines, lines: g.lines.inLambda(), lambdaReified: g.reifiedSubst(), libLine: g.libLine, libFn: g.libFn}
	rg.code = c.NewMethod(m.Access, m.Name, m.Desc)
	if m.Sig != "" {
		c.LastMethod().SetSignature(m.Sig)
	}
	code := rg.code
	static := m.Access&cf.AccStatic != 0
	if !static {
		code.AllocLocal("L" + c.Name + ";")
	}
	ds := cf.DescParams(m.Desc)
	slots := make([]int, len(ds))
	for k, d := range ds {
		slots[k] = code.AllocLocal(d)
	}
	if ru.this {
		owner := "L" + g.thisClass().Name + ";"
		lc.this = code.AllocLocal(owner)
		code.Local(cf.ALOAD, 0)
		code.FieldInsn(cf.GETFIELD, c.Name, "this$0", owner)
		code.Local(cf.ASTORE, lc.this)
	}
	for _, v := range ru.caps {
		slot := code.AllocLocal(storageDesc(v))
		code.Local(cf.ALOAD, 0)
		code.FieldInsn(cf.GETFIELD, c.Name, regenField(v), storageDesc(v))
		code.Local(storeOpOf(storageDesc(v)), slot)
		lc.slots[v] = slot
	}
	// The body's arguments: this and the parameters. Its field
	// parameters, which are inlined, take no placeholders.
	if !static {
		code.Local(cf.ALOAD, 0)
	}
	for k, d := range ds {
		code.Local(loadOpOf(d), slots[k])
	}
	b := m.Body
	rg.inlineWith(b, nil, func(rin *inliner) {
		rin.renamed = map[string]string{ru.r.Name: c.Name}
		for i, p := range b.Params {
			if p.Field == "" {
				continue
			}
			l := ru.lambdas[p.Field]
			rin.lambdas[i] = l
			for _, ld := range slices.Concat(p.Loads, p.Swaps) {
				rin.skip[ld] = true
			}
			for _, inv := range p.Invokes {
				rin.invokes[inv] = l
			}
		}
	})
	if ret := cf.RetDesc(m.Desc); ret == "V" {
		code.Op(cf.RETURN)
	} else {
		code.Op(cf.KindOf(ret).Return)
	}
	rg.check()
}

// copyClassPrefix returns the start of the names of the classes that the
// copy makes, as kotlinc names them: Caller$method$$inlined$name, with
// the method's JVM name, sort-impl in a value class.
func (in *inliner) copyClassPrefix() string {
	g := in.g
	method := strings.TrimSuffix(g.prefix, "$lambda")
	if n := g.code.Name(); strings.HasPrefix(n, method+"-") {
		method = n // mangled
	}
	return g.copiesName(method, in.b.Name)
}

// copiesName returns the start of the names of the classes that a copy
// of inline function f makes in method: Caller$method$$inlined$f. As
// kotlinc's, whose names of these aren't identifiers, a constructor, an
// initializer and a property's accessor are special, but for a value
// class's getX-impl.
func (g *gen) copiesName(method, f string) string {
	switch n := g.code.Name(); {
	case n == "<init>" || n == "<clinit>", g.accessor != "" && g.prefix == g.accessor && !strings.Contains(n, "-impl"):
		method = "special"
	case g.accessor != "" && g.prefix == g.accessor:
		method = n
	}
	return g.cls.Name + "$" + method + "$$inlined$" + f
}

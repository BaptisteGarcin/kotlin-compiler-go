package check

import (
	"fmt"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The assisted factories of generate-factories=true. For an
// @AssistedFactory, Metro 1.6.0 writes a class Impl nested in it, whose
// function calls the invoke of its target's MetroFactory, and whose
// static create(delegateFactory) returns a Provider of it; and it keeps
// an AssistedFactoryImplProto in the factory's metadata, which a graph in
// another module reads to call create. See docs/metro-factories.md.

// mImplName is the simple name of an assisted factory's implementation.
const mImplName = "Impl"

// assistedImpls writes the Impl of each @AssistedFactory of the program
// whose target's MetroFactory kc wrote (see injectedFactory).
func (m *metroAnalysis) assistedImpls() {
	for _, d := range m.assistedFactories {
		m.assistedImpl(d)
	}
}

// assistedImpl writes the Impl of @AssistedFactory d, an interface, if
// kc can: one whose single abstract function returns its target, a class
// of the program with an assisted MetroFactory, and has a parameter of
// each of the target's assisted parameters' names.
func (m *metroAnalysis) assistedImpl(d *syntax.ClassDecl) {
	f := d.Sym
	if !f.Interface || f.Private || f.Inner {
		return
	}
	var sam *mMember
	for _, mm := range m.inherited(f) {
		if mm.abstract {
			if sam != nil {
				return
			}
			sam = mm
		}
	}
	if sam == nil || sam.prop || sam.recv != nil || sam.suspend || len(sam.typeParams) > 0 || sam.ret.K != types.Class || sam.ret.N {
		return
	}
	target := sam.ret.C
	if !m.assistedTargets[target] {
		return
	}
	ctor, pa, _, _ := m.ctorOf(target)
	if ctor == nil {
		return
	}
	byName := map[string]bool{}
	var params []string
	for _, p := range sam.params {
		ts, ok := kotlinTypeSrc(p.Type)
		if !ok {
			return
		}
		byName[p.Name] = true
		params = append(params, backtick(p.Name)+": "+ts)
	}
	var args []string
	for i, p := range ctor.Params {
		if i < len(pa) && m.findRole(pa[i], rAssisted) != nil {
			if !byName[p.Name] {
				return // Metro reports it
			}
			args = append(args, backtick(p.Name))
		}
	}
	tdecl, targs, ok := classTypeParams(f)
	if !ok {
		return
	}
	ret, ok := kotlinTypeSrc(sam.ret)
	if !ok {
		return
	}
	factory := metroClassName(target) + "." + mFactoryName
	if sam.ret.A != nil && len(sam.ret.A.List) > 0 {
		var ts []string
		for _, a := range sam.ret.A.List {
			s, ok := kotlinTypeSrc(a.T)
			if !ok || a.T.K == types.Invalid {
				return
			}
			ts = append(ts, s)
		}
		factory += "<" + strings.Join(ts, ", ") + ">"
	}
	self := metroClassName(f) + targs
	var b strings.Builder
	fmt.Fprintf(&b, "class %s%s private constructor(private val delegateFactory: %s) : %s {\n", mImplName, tdecl, factory, self)
	fmt.Fprintf(&b, "final override fun %s(%s): %s = delegateFactory.invoke(%s)\n", backtick(sam.name), strings.Join(params, ", "), ret, strings.Join(args, ", "))
	fmt.Fprintf(&b, "companion object {\n@kotlin.jvm.JvmStatic fun %s create(delegateFactory: %s): %s<%s> = dev.zacsweers.metro.providerOf<%s>(%s%s(delegateFactory))\n}\n}",
		tdecl, factory, mProviderSrc, self, self, mImplName, targs)
	m.plan.members[f.Name] = append(m.plan.members[f.Name], b.String())
	m.facts.of(f.Name).assistedImpl = sam.name
}

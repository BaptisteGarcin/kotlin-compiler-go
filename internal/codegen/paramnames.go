package codegen

import (
	"slices"
	"strconv"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The names of methods' parameters that -java-parameters writes, as
// kotlinc's, where they aren't those of the code's locals: a receiver's,
// which has no name in kc's local variable table, a captured variable's,
// and those of methods without code. See cf.MemberRef.NameParams.

// paramNamed are the entries of parameters with these names.
func paramNamed(names ...string) []cf.ParamName {
	ps := make([]cf.ParamName, len(names))
	for i, n := range names {
		ps[i].Name = n
	}
	return ps
}

// thisParam is the entry of the receiver that a DefaultImpls method
// takes first, and valueParam a value class's static method.
var (
	thisParam  = cf.ParamName{Name: "$this", Flags: cf.AccSynthetic}
	valueParam = cf.ParamName{Name: "arg0", Flags: cf.AccSynthetic}
	enumParams = []cf.ParamName{
		{Name: "$enum$name", Flags: cf.AccSynthetic},
		{Name: "$enum$ordinal", Flags: cf.AccSynthetic},
	}
)

// captureParam is the entry of a parameter that takes captured variable
// v: $a for a, $this_f for the receiver of extension function f, and
// this$0 for the enclosing object.
func captureParam(v *types.VarSym) cf.ParamName {
	name := v.Name
	if !strings.HasPrefix(name, "this$") {
		name = lambdaField(v)
	}
	return cf.ParamName{Name: name, Flags: cf.AccSynthetic}
}

// frameParams are the entries of the parameters that frameDesc describes.
func frameParams(x *syntax.Lambda) []cf.ParamName {
	var ps []cf.ParamName
	if x.This {
		ps = append(ps, cf.ParamName{Name: "this$0", Flags: cf.AccSynthetic})
	}
	for _, v := range x.Captures {
		ps = append(ps, captureParam(v))
	}
	return ps
}

// suspendFrameParams is frameParams for the class of a suspend lambda,
// which takes the enclosing object after the captures.
func suspendFrameParams(x *syntax.Lambda) []cf.ParamName {
	ps := frameParams(x)
	if x.This {
		ps = append(ps[1:], ps[0])
	}
	return ps
}

// nameInvoke names the parameters of a suspend lambda's invoke, of
// descriptor d, p1 and so on.
func nameInvoke(mr cf.MemberRef, d string) {
	ps := make([]cf.ParamName, len(cf.DescParams(d)))
	for i := range ps {
		ps[i].Name = "p" + strconv.Itoa(i+1)
	}
	mr.NameParams(ps...)
}

// nameFun names the parameters of mr, a method of function f, declared by
// fd if it isn't nil, that takes the parameters params of f's: first, then
// f's context parameters and receiver, then frame, what a local function
// captures. The parameters after them, as a composable function's, have
// their locals' names.
func (g *gen) nameFun(mr cf.MemberRef, f *types.FunSym, fd *syntax.FunDecl, params []*types.VarSym, frame []cf.ParamName, first ...cf.ParamName) {
	if !g.shared.opts.JavaParameters {
		return
	}
	recv := "$this$" + f.Name
	setter := false
	if fd == nil {
		switch d := f.Decl.(type) {
		case *syntax.FunDecl:
			fd = d
		case *syntax.Delegated:
			// The interface's member that class delegation implements.
			fd, _ = d.Target.Decl.(*syntax.FunDecl)
			setter = g.delegatedSetter(f)
		}
	}
	if fd != nil {
		if fd.RecvSym != nil {
			recv = fd.RecvSym.Name
		} else if fd.Property != "" {
			recv = "$this$" + fd.Property
		}
		setter = setter || unnamedSetter(fd)
	}
	ps := first
	for _, p := range f.Contexts {
		ps = append(ps, cf.ParamName{Name: p.Name})
	}
	if f.Ext {
		r := cf.ParamName{Name: recv}
		if len(first) > 0 && first[0] == valueParam {
			r.Flags = cf.AccMandated // as kotlinc's
		}
		ps = append(ps, r)
	}
	ps = append(ps, frame...)
	for _, p := range params {
		name := p.Name
		if setter {
			name = "<set-?>"
		}
		ps = append(ps, cf.ParamName{Name: name})
	}
	if f.Suspend {
		ps = append(ps, cf.ParamName{Name: "$completion"})
	}
	mr.NameParams(ps...)
}

// delegatedSetter reports whether f, a member that class delegation
// implements, is the setter of a property.
func (g *gen) delegatedSetter(f *types.FunSym) bool {
	return g.owner != nil && slices.ContainsFunc(g.owner.Props, func(p *types.VarSym) bool { return p.Setter == f })
}

// unnamedSetter reports whether fd is the setter of a property that
// declares no parameter for it: a delegated property or an abstract
// extension property.
func unnamedSetter(fd *syntax.FunDecl) bool {
	if fd.Name != "set" || fd.Property == "" {
		return false
	}
	if fd.Body == nil && fd.ExprBody == nil {
		return true
	}
	if fd.AccessorOf != nil {
		pd, ok := fd.AccessorOf.Decl.(*syntax.PropDecl)
		return ok && pd.Field != nil
	}
	return false
}

// nameCtor names the parameters of mr, a constructor of class cls that
// takes params after an enum's name and ordinal, an inner class's outer
// instance or what a local class captures.
func (g *gen) nameCtor(mr cf.MemberRef, cls *types.ClassSym, params []*types.VarSym) {
	if !g.shared.opts.JavaParameters {
		return
	}
	var ps []cf.ParamName
	cd, _ := cls.Decl.(*syntax.ClassDecl)
	switch {
	case cls.Inner:
		ps = append(ps, cf.ParamName{Name: "this$0", Flags: cf.AccMandated})
	case cls.Entries != nil || cd != nil && cd.EnumEntry:
		ps = append(ps, enumParams...)
	}
	if cd != nil && !cls.Inner {
		for _, v := range cd.Captures {
			ps = append(ps, captureParam(v))
		}
	}
	for _, p := range params {
		ps = append(ps, cf.ParamName{Name: p.Name})
	}
	mr.NameParams(ps...)
}

// nameAccessor names the parameters of mr, a property's accessor that kc
// writes: the context parameters ctx, then those named more.
func (g *gen) nameAccessor(mr cf.MemberRef, ctx []*types.VarSym, more ...string) {
	if !g.shared.opts.JavaParameters {
		return
	}
	ps := make([]cf.ParamName, 0, len(ctx)+len(more))
	for _, p := range ctx {
		ps = append(ps, cf.ParamName{Name: p.Name})
	}
	mr.NameParams(append(ps, paramNamed(more...)...)...)
}

// erasedName is the name of parameter i of a function object's method
// that p, a lambda's or reference's, arrives as.
func erasedName(p *types.VarSym) string {
	if strings.HasPrefix(p.Name, "<") {
		return ""
	}
	return strings.TrimPrefix(p.Name, "$") // a reference's $p0
}

// collParams names the parameters of the method name of Java's collection
// interfaces, of descriptor d, that a Kotlin collection type gives its
// class: as Kotlin's built-in member that it is, or p0 and so on.
func collParams(name, d string) []cf.ParamName {
	ds := cf.DescParams(d)
	first := len(ds) > 0 && ds[0] == "I" // may be an index
	switch name + strconv.Itoa(len(ds)) {
	case "add1", "contains1", "indexOf1", "lastIndexOf1":
		return paramNamed("element")
	case "add2", "set2":
		return paramNamed("index", "element")
	case "addAll1", "containsAll1", "removeAll1", "retainAll1":
		return paramNamed("elements")
	case "addAll2":
		return paramNamed("index", "elements")
	case "remove1", "get1":
		if first {
			return paramNamed("index")
		}
		if name == "remove" && cf.RetDesc(d) == "Z" {
			return paramNamed("element")
		}
		return paramNamed("key")
	case "removeAt1", "listIterator1":
		return paramNamed("index")
	case "subList2":
		return paramNamed("fromIndex", "toIndex")
	case "toArray1":
		return paramNamed("array")
	case "containsKey1":
		return paramNamed("key")
	case "containsValue1":
		return paramNamed("value")
	case "put2", "remove2":
		return paramNamed("key", "value")
	case "putAll1":
		return paramNamed("from")
	case "getOrDefault2":
		return paramNamed("key", "defaultValue")
	}
	ps := make([]cf.ParamName, len(ds))
	for i := range ps {
		ps[i].Name = "p" + strconv.Itoa(i)
	}
	return ps
}

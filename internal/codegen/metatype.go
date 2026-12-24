package codegen

import (
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The types of declarations as written: kotlinc keeps in metadata the
// typealias each type was written as (its abbreviation) and the
// annotations written on it, at every level of the type.

// typRef converts type t, written as ref (nil if it wasn't written), to
// metadata, with ref's abbreviations and type annotations.
func (s *metaScope) typRef(t types.Type, ref *syntax.TypeRef) *kmeta.Type {
	kt := s.typ(t)
	s.decorate(kt, ref, nil, false)
	return kt
}

// aliasEnv is the scope of the right side of a typealias that decorate
// walks: what was written for the alias's type parameters, and the
// substitution of their types.
type aliasEnv struct {
	args  map[string]aliasArg
	subst types.Subst
}

// aliasArg is a typealias's type argument as written, in the scope it
// was written in.
type aliasArg struct {
	ref *syntax.TypeRef
	env *aliasEnv
}

// envParam returns what ref, in env, names: the type argument of a
// typealias's type parameter it names, if it does.
func (env *aliasEnv) param(ref *syntax.TypeRef) (aliasArg, bool) {
	if env == nil || ref.Args != nil || ref.Ret != nil || ref.Outer != nil || ref.And != nil || ref.Alias != nil {
		return aliasArg{}, false
	}
	a, ok := env.args[ref.Name]
	return a, ok
}

func (env *aliasEnv) apply(t types.Type) types.Type {
	if env == nil || len(env.subst) == 0 {
		return t
	}
	return env.subst.ApplyExact(t)
}

// decorate adds to kt, the metadata of the type ref was resolved to, the
// typealiases ref and its parts are written as, as their abbreviations,
// and their annotations. Where kt's shape isn't ref's, as a type
// substituted on an override, it leaves the parts out. In aliasForm,
// for the right side of a typealias, a part written as an alias is the
// alias's type itself, not its expansion.
func (s *metaScope) decorate(kt *kmeta.Type, ref *syntax.TypeRef, env *aliasEnv, aliasForm bool) {
	if kt == nil || ref == nil || kt.Upper != nil {
		return
	}
	if a, ok := env.param(ref); ok {
		s.decorate(kt, a.ref, a.env, aliasForm)
		return
	}
	annotations := typeAnnotationsMeta(ref.Annotations)
	defer func() { kt.Annotations = append(kt.Annotations, annotations...) }()
	if use := ref.Alias; use != nil {
		if aliasForm {
			*kt = *s.abbrev(use, ref, env, true)
			return
		}
		if d, ok := use.Sym.Decl.(*syntax.TypeAliasDecl); ok && d.Type != nil && len(d.TypeParams) == len(use.Args) {
			inner := &aliasEnv{args: map[string]aliasArg{}, subst: types.Subst{}}
			for i, tp := range d.TypeParams {
				if i < len(ref.Args) && ref.Args[i].Type != nil {
					inner.args[tp.Name] = aliasArg{ref.Args[i].Type, env}
				}
				if tp.Sym != nil {
					arg := use.Args[i]
					if arg.V != types.Star {
						arg.T = env.apply(arg.T)
					}
					inner.subst[tp.Sym] = arg
				}
			}
			s.decorate(kt, d.Type, inner, false)
		} else if use.Sym.Decl == nil && use.Sym.TypeParams == nil && len(ref.Args) == len(kt.Args) {
			// A library's alias of a class with the class's own type
			// parameters, ArrayList<E>: the arguments are the class's.
			refs := make([]*syntax.TypeRef, len(ref.Args))
			for i, a := range ref.Args {
				refs[i] = a.Type
			}
			s.decorateArgs(kt.Args, refs, env, false)
		}
		kt.Abbrev = s.abbrev(use, ref, env, false)
		// As kotlinc's, the abbreviation has the annotations too.
		kt.Abbrev.Annotations = append(kt.Abbrev.Annotations, annotations...)
		return
	}
	switch {
	case ref.Ret != nil:
		refs := make([]*syntax.TypeRef, 0, len(ref.Contexts)+len(ref.Params)+1)
		refs = append(refs, ref.Contexts...)
		if ref.Recv != nil {
			refs = append(refs, ref.Recv)
		}
		refs = append(refs, ref.Params...)
		if kt.Flags&kmeta.TypeSuspend != 0 {
			// (A) -> R is Function2<A, Continuation<R>, Any?>, whose
			// arguments kotlinc writes expanded on a typealias's right
			// side too.
			if len(kt.Args) != len(refs)+2 {
				return
			}
			aliasForm = false
			s.decorateArgs(kt.Args[:len(refs)], refs, env, aliasForm)
			if cont := kt.Args[len(refs)].Type; cont != nil && len(cont.Args) == 1 {
				s.decorate(cont.Args[0].Type, ref.Ret, env, aliasForm)
			}
			return
		}
		if len(kt.Args) != len(refs)+1 {
			return
		}
		s.decorateArgs(kt.Args, append(refs, ref.Ret), env, aliasForm)
	case ref.And != nil || ref.Union != nil:
	default:
		if ref.Outer != nil {
			s.decorate(kt.Outer, ref.Outer, env, aliasForm)
		}
		if len(ref.Args) == len(kt.Args) {
			refs := make([]*syntax.TypeRef, len(ref.Args))
			for i, a := range ref.Args {
				refs[i] = a.Type
			}
			s.decorateArgs(kt.Args, refs, env, aliasForm)
		}
	}
}

func (s *metaScope) decorateArgs(args []kmeta.Arg, refs []*syntax.TypeRef, env *aliasEnv, aliasForm bool) {
	for i, a := range args {
		if a.Proj != kmeta.Star && i < len(refs) {
			s.decorate(a.Type, refs[i], env, aliasForm)
		}
	}
}

// abbrev returns the typealias type ref is written as, use, with its
// type arguments, in env.
func (s *metaScope) abbrev(use *syntax.AliasUse, ref *syntax.TypeRef, env *aliasEnv, aliasForm bool) *kmeta.Type {
	out := &kmeta.Type{Param: -1, Alias: aliasID(use.Sym), Nullable: ref.Nullable}
	for i, a := range use.Args {
		if a.V == types.Star {
			out.Args = append(out.Args, kmeta.Arg{Proj: kmeta.Star})
			continue
		}
		kt := s.typ(env.apply(a.T))
		if i < len(ref.Args) {
			s.decorate(kt, ref.Args[i].Type, env, aliasForm)
		}
		out.Args = append(out.Args, kmeta.Arg{Proj: variance(a.V), Type: kt})
	}
	return out
}

// aliasID returns a typealias's class id: packages separated by '/',
// nested in a class by '.'. A local one's, declared in a block or a local
// class, is <local>/ and its name, as kotlinc's.
func aliasID(a *types.AliasSym) string {
	if a.Local {
		return "<local>/" + a.Name
	}
	if a.Outer != nil {
		return classID(a.Outer) + "." + a.Name
	}
	if a.Pkg == "" {
		return a.Name
	}
	return strings.ReplaceAll(a.Pkg, ".", "/") + "/" + a.Name
}

// decorateTypeParams adds to the metadata of type parameters tps, as with
// returns them, the annotations and the bounds' abbreviations of their
// declarations decls.
func (s *metaScope) decorateTypeParams(tps []*kmeta.TypeParam, decls []*syntax.TypeParam) {
	for i, d := range decls {
		if i >= len(tps) {
			break
		}
		tp := tps[i]
		tp.Annotations = append(tp.Annotations, typeAnnotationsMeta(d.Annotations)...)
		if len(d.Bounds) == len(tp.Bounds) {
			for j, b := range d.Bounds {
				s.decorate(tp.Bounds[j], b, nil, false)
			}
		}
	}
}

// abbreviate adds to kt, the metadata of an inferred type, the
// typealiases a says the type keeps (see types.Abbrev), as decorate does
// those of a type as written.
func (s *metaScope) abbreviate(kt *kmeta.Type, a *types.Abbrev) {
	if kt == nil || a.Empty() || kt.Upper != nil {
		return
	}
	if a.Aliased() {
		id := a.Lib
		if a.Alias != nil {
			id = aliasID(a.Alias)
		}
		ab := &kmeta.Type{Param: -1, Alias: id, Nullable: a.AliasNullable}
		for i, x := range a.AliasArgs {
			if x.V == types.Star {
				ab.Args = append(ab.Args, kmeta.Arg{Proj: kmeta.Star})
				continue
			}
			at := s.typ(x.T)
			if i < len(a.AliasArgAbbrevs) {
				s.abbreviate(at, a.AliasArgAbbrevs[i])
			}
			ab.Args = append(ab.Args, kmeta.Arg{Proj: variance(x.V), Type: at})
		}
		kt.Abbrev = ab
	}
	args := kt.Args
	if kt.Flags&kmeta.TypeSuspend != 0 {
		// suspend (A) -> R is Function2<A, Continuation<R>, Any?>.
		n := len(a.Args) - 1
		if n < 0 || len(args) != n+2 {
			return
		}
		if cont := args[n].Type; cont != nil && len(cont.Args) == 1 && cont.Args[0].Proj != kmeta.Star {
			s.abbreviate(cont.Args[0].Type, a.Args[n])
		}
		args = args[:n]
	} else if len(args) != len(a.Args) {
		return
	}
	for i, x := range args {
		if x.Proj != kmeta.Star {
			s.abbreviate(x.Type, a.Args[i])
		}
	}
}

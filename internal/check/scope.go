package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// narrow records that a variable is known to have a more specific type
// (a smart cast) for the rest of a scope. With recv, it is the property
// sym of the stable value recv: a.b.
type narrow struct {
	recv *types.VarSym
	sym  *types.VarSym
	t    types.Type
	// not, if set, holds the values it is known not to be, which a when
	// over it needn't cover: after if (e == E.A) return, E.A.
	not *coverage
	// onlyNot is set when that is all it says: t is the type it had, not
	// a smart cast, which the joins of types where paths meet leave out.
	onlyNot bool
	// javaClass is set by an is check whose type is written as the Java
	// class that a built-in type stands for, x is java.lang.CharSequence:
	// kotlinc keeps the Java class, whose length() is a method.
	javaClass bool
	// stale is set on a smart cast of a local var made once a closure
	// assigns it, while the var is an alias of another value (see alias),
	// as after var x = s: kotlinc doesn't record that, where it reports
	// other such smart casts as impossible (see smartcastImpossible).
	stale bool
	// unstable, if set on a narrowing back to the declared type, is the
	// smart cast it ends only as one a lambda that may run at any time
	// may assign the var in: it is SMARTCAST_IMPOSSIBLE, not the
	// declared type's error, as x of f(run { x = "" }, x.length) in K2.
	unstable types.Type
}

type scope struct {
	parent  *scope
	vars    []*types.VarSym
	funs    []*types.FunSym   // local functions
	classes []*types.ClassSym // local classes
	narrows []narrow
	depth   int // the number of lambdas the scope is in
}

// declareFun declares a local function. If the scope has one with the
// same name and parameters, it returns that one instead.
func (s *scope) declareFun(f *types.FunSym) *types.FunSym {
	k := localKey(f)
	for _, g := range s.funs {
		if g.Name == f.Name && localKey(g) == k {
			return g
		}
	}
	s.funs = append(s.funs, f)
	return nil
}

// localKey is paramKey for a local function, whose context parameters
// tell it apart by their types, not erased, and in any order: local
// functions' JVM names differ.
func localKey(f *types.FunSym) string {
	if len(f.Contexts) == 0 {
		return paramKey(f)
	}
	ctx := make([]string, len(f.Contexts))
	for i, p := range f.Contexts {
		ctx[i] = p.Type.String()
	}
	slices.Sort(ctx)
	return paramKey2(f) + "c" + strings.Join(ctx, ",")
}

// findFuns finds the local functions named name in the innermost scope
// that declares one, and returns the depth of that scope.
func (s *scope) findFuns(name string) ([]*types.FunSym, int) {
	for sc := s; sc != nil; sc = sc.parent {
		var fs []*types.FunSym
		for _, f := range sc.funs {
			if f.Name == name {
				fs = append(fs, f)
			}
		}
		if len(fs) > 0 {
			return fs, sc.depth
		}
	}
	return nil, 0
}

// findFunsFor is findFuns for a call, whose functions fits reports may
// take its arguments: as in Kotlin, where each level of scope is tried in
// turn, a scope's local functions give way to an outer scope's when none
// fits. Without any that fits, it is findFuns.
func (s *scope) findFunsFor(name string, fits func([]*types.FunSym) bool) ([]*types.FunSym, int) {
	first, depth := s.findFuns(name)
	if first == nil || fits(first) {
		return first, depth
	}
	for sc := s; sc != nil; sc = sc.parent {
		var fs []*types.FunSym
		for _, f := range sc.funs {
			if f.Name == name {
				fs = append(fs, f)
			}
		}
		if len(fs) > 0 && fits(fs) {
			return fs, sc.depth
		}
	}
	return first, depth
}

func (s *scope) declare(v *types.VarSym) bool {
	for _, w := range s.vars {
		if w.Name == v.Name {
			return false
		}
	}
	s.vars = append(s.vars, v)
	return true
}

// shadow sets v.Shadowed when an enclosing scope has a local or
// parameter of its name, an outer lambda's it among them. s is the scope
// v is declared in: one of its own is a conflict, not shadowing.
func (s *scope) shadow(v *types.VarSym) {
	if v.Name == "_" || v.Name == "" || strings.ContainsAny(v.Name, "<$") {
		return
	}
	for sc := s.parent; sc != nil; sc = sc.parent {
		for _, w := range sc.vars {
			if w.Name == v.Name && (w.Kind == types.Local || w.Kind == types.Param) {
				v.Shadowed = true
				return
			}
		}
	}
}

// lookup finds a local by name and returns it with its smart-cast type.
func (s *scope) lookup(name string) (*types.VarSym, types.Type, bool) {
	v, _ := s.find(name)
	if v == nil {
		return nil, types.Type{}, false
	}
	return v, s.narrowed(v), true
}

// find finds a local by name and returns the depth of the scope that
// declares it.
// findClass finds a local class by its simple name.
func (s *scope) findClass(name string) *types.ClassSym {
	for sc := s; sc != nil; sc = sc.parent {
		for _, k := range sc.classes {
			if k.Decl.(*syntax.ClassDecl).Name == name {
				return k
			}
		}
	}
	return nil
}

func (s *scope) find(name string) (*types.VarSym, int) {
	for sc := s; sc != nil; sc = sc.parent {
		for i := len(sc.vars) - 1; i >= 0; i-- {
			if v := sc.vars[i]; v.Name == name {
				return v, sc.depth
			}
		}
	}
	return nil, 0
}

func (s *scope) narrowed(v *types.VarSym) types.Type {
	return s.narrowedMember(nil, v, v.Type)
}

// narrowedMember returns the smart-cast type of property v of the stable
// value recv, or of variable v if recv is nil, or declared.
func (s *scope) narrowedMember(recv, v *types.VarSym, declared types.Type) types.Type {
	for sc := s; sc != nil; sc = sc.parent {
		for i := len(sc.narrows) - 1; i >= 0; i-- {
			if n := sc.narrows[i]; n.sym == v && n.recv == recv && !n.onlyNot {
				if t := n.t; t.IsIntersection() && t.Param().Unbounded.K != types.Invalid && t != declared {
					u := t.Param().Unbounded
					if t.N {
						u = u.Nullable()
					}
					return u
				}
				return n.t
			}
		}
	}
	return declared
}

// narrowedDepth returns the depth of the scope that the smart cast of
// variable v in effect is made in, or -1 if it has none.
func (s *scope) narrowedDepth(v *types.VarSym) int {
	for sc := s; sc != nil; sc = sc.parent {
		for i := len(sc.narrows) - 1; i >= 0; i-- {
			if n := sc.narrows[i]; n.sym == v && n.recv == nil && !n.onlyNot {
				return sc.depth
			}
		}
	}
	return -1
}

// narrowedStale reports whether the smart cast of variable v in effect is
// stale.
// narrowedUnstable returns the unstable smart cast of variable v (see
// narrow.unstable), if the narrowing in effect has one.
func (s *scope) narrowedUnstable(v *types.VarSym) types.Type {
	for sc := s; sc != nil; sc = sc.parent {
		for i := len(sc.narrows) - 1; i >= 0; i-- {
			if n := sc.narrows[i]; n.sym == v && n.recv == nil && !n.onlyNot {
				return n.unstable
			}
		}
	}
	return types.Type{}
}

func (s *scope) narrowedStale(v *types.VarSym) bool {
	for sc := s; sc != nil; sc = sc.parent {
		for i := len(sc.narrows) - 1; i >= 0; i-- {
			if n := sc.narrows[i]; n.sym == v && n.recv == nil && !n.onlyNot {
				return n.stale
			}
		}
	}
	return false
}

// excluded returns the values that property v of recv, or variable v, is
// known not to be, or nil. The last smart cast of it says: one that
// doesn't, as after an assignment, forgets them.
// javaClassNarrowed tells whether an is check of v against a Java class
// written for a built-in type, as java.lang.CharSequence, is in effect.
func (s *scope) javaClassNarrowed(recv, v *types.VarSym) bool {
	for sc := s; sc != nil; sc = sc.parent {
		for _, n := range sc.narrows {
			if n.sym == v && n.recv == recv && n.javaClass {
				return true
			}
		}
	}
	return false
}

func (s *scope) excluded(recv, v *types.VarSym) *coverage {
	for sc := s; sc != nil; sc = sc.parent {
		for i := len(sc.narrows) - 1; i >= 0; i-- {
			if n := sc.narrows[i]; n.sym == v && n.recv == recv {
				return n.not
			}
		}
	}
	return nil
}

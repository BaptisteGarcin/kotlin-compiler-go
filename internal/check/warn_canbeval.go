package check

import "github.com/barteo/kotlin-compiler-go/internal/syntax"

// kotlinc 2.5's CanBeValChecker (-Wextra) judges a local variable
// declared in a class's initialization by graphs that don't see its
// assignments, so it reports the variable whatever they are: the class's
// instance initialization, which collects the locals of the class's init
// blocks, property initializers and secondary constructors, with all the
// lambdas, local functions, local classes and object expressions in them,
// and its static initialization, which collects those of its companion
// object's init blocks and property initializers and of its enum entries'
// bodies. kc reports these as kotlinc does:
//
//	class C { init { var i = 0; i++ } }            // CAN_BE_VAL
//	class C { companion object { init { var i = 0; i++ } } } // CAN_BE_VAL_DELAYED_INITIALIZATION
//
// An object's own initialization, a local class's and an object
// expression's (outside a class's initialization) are judged by their
// assignments, as a function's.

// initVarKind is where a local variable is declared, for CanBeValChecker.
type initVarKind uint8

const (
	notInInit initVarKind = iota
	// inClassInit is the instance initialization of a class that isn't
	// local or an object (an enum class, data class or value class too):
	// a var with an initializer is CAN_BE_VAL, and also
	// CAN_BE_VAL_DELAYED_INITIALIZATION if it is never assigned; one
	// without is CAN_BE_VAL_DELAYED_INITIALIZATION.
	inClassInit
	// inStaticInit is a companion object's initialization or an enum
	// entry's body: a var is CAN_BE_VAL_DELAYED_INITIALIZATION.
	inStaticInit
)

// classInitVars returns the local variables of decls, a file's
// declarations, that are declared in a class's initialization, by where.
// A lateinit var of either is CAN_BE_VAL_LATEINIT.
func classInitVars(decls []syntax.Decl) map[*syntax.VarStmt]initVarKind {
	out := map[*syntax.VarStmt]initVarKind{}
	mark := func(d syntax.Decl, k initVarKind) {
		walkCode([]syntax.Decl{d}, func(n any) bool {
			switch n := n.(type) {
			case *syntax.VarStmt:
				out[n] = k
			case *syntax.Destructure:
				for _, vs := range n.Stmts {
					out[vs] = k
				}
			}
			return true
		})
	}
	var class func(cd *syntax.ClassDecl)
	class = func(cd *syntax.ClassDecl) {
		if cd == nil || cd.Generated || cd.Synthetic || cd.Local || cd.Anonymous || cd.EnumEntry {
			return
		}
		k := notInInit
		switch {
		case cd.Object && cd.Companion:
			k = inStaticInit
		case !cd.Object && !cd.Interface:
			k = inClassInit
		}
		for _, e := range cd.Entries {
			if e.Body != nil {
				mark(e.Body, inStaticInit)
			}
		}
		for _, m := range cd.Members {
			switch m := m.(type) {
			case *syntax.ClassDecl:
				class(m)
			case *syntax.InitBlock, *syntax.SecondaryCtor:
				if k != notInInit {
					mark(m, k)
				}
			case *syntax.PropDecl:
				if k != notInInit && m.Init != nil {
					// Its initializer, not its accessors.
					p := *m
					p.Getter, p.Setter = nil, nil
					mark(&p, k)
				}
			}
		}
	}
	for _, d := range decls {
		if cd, ok := d.(*syntax.ClassDecl); ok {
			class(cd)
		}
	}
	return out
}

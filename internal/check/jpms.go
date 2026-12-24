package check

import (
	"regexp"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The Java module system's checks of the code's uses of the class path's
// classes, as kotlinc's FirJvmModuleAccessibility checkers: a class of a
// module the code's module doesn't read (JAVA_MODULE_DOES_NOT_DEPEND_ON_MODULE),
// of the unnamed module, which a named module doesn't read
// (JAVA_MODULE_DOES_NOT_READ_UNNAMED_MODULE), or of a package its module
// doesn't export to the code's (JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE). The
// class path says which module each class is in (classpath.Path.ModuleAccess).
//
// kotlinc reports them at type references and at class qualifiers, which
// checkModuleAccess does as the checker resolves them (see usable), and at
// the uses of the functions and properties of the class path, at their
// names, of the class they are members of or of the file facade they are
// in, which moduleAccessErrors does once the code is checked.

func init() {
	for n, m := range map[string]string{
		"JAVA_MODULE_DOES_NOT_DEPEND_ON_MODULE":    `^symbol is declared in module '.*', which the current module does not depend on`,
		"JAVA_MODULE_DOES_NOT_READ_UNNAMED_MODULE": `^symbol is declared in an unnamed module which is not read by current module`,
	} {
		suppressible[n] = regexp.MustCompile(m)
	}
}

// checkModuleAccess reports a use at p of class cls of the class path,
// which the code's Java module may not use. The class's type stays, as in
// FIR.
func (c *Checker) checkModuleAccess(cls *types.ClassSym, p syntax.Pos) {
	if c.u.ext == nil || c.u.ext.cp == nil || cls.Source {
		return
	}
	c.moduleAccess(cls.Name, p)
}

// moduleAccess reports a use at p of class name, by internal name, that
// the code's Java module may not use, once.
func (c *Checker) moduleAccess(name string, p syntax.Pos) {
	access, module := c.u.ext.cp.ModuleAccess(name)
	var diag, msg string
	switch access {
	case classpath.Accessible:
		return
	case classpath.NotExported:
		pkg := ""
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			pkg = strings.ReplaceAll(name[:i], "/", ".")
		}
		diag = "JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE"
		msg = "symbol is declared in module '" + module + "' which does not export package '" + pkg + "'"
	case classpath.NotRead:
		diag = "JAVA_MODULE_DOES_NOT_DEPEND_ON_MODULE"
		msg = "symbol is declared in module '" + module + "', which the current module does not depend on"
	case classpath.UnnamedNotRead:
		diag = "JAVA_MODULE_DOES_NOT_READ_UNNAMED_MODULE"
		msg = "symbol is declared in an unnamed module which is not read by current module"
	}
	for _, e := range c.errs {
		if e.Pos == p && e.Name == diag {
			return
		}
	}
	c.errorf(p, diag, "%s", msg)
}

// moduleAccessErrors reports the checked files' uses of the class path's
// functions and properties that their Java module may not use, at their
// names: see the top of this file. It does nothing for code of the
// unnamed module of a class path and the JDK only, whose classes the
// checker's checkModuleAccess sees to.
func moduleAccessErrors(checked []*Checker, jobs int) {
	if len(checked) == 0 {
		return
	}
	if ext := checked[0].u.ext; ext == nil || ext.cp == nil || !ext.cp.Modular() {
		return
	}
	eachChecker(checked, jobs, func(c *Checker) {
		w := &moduleWalker{c: c}
		for _, d := range c.file.Decls {
			w.decl(d)
		}
	})
}

// moduleWalker walks a file's code for moduleAccessErrors.
type moduleWalker struct {
	c *Checker
}

func (w *moduleWalker) decl(d syntax.Decl) {
	switch d := d.(type) {
	case *syntax.FunDecl:
		w.fun(d)
	case *syntax.PropDecl:
		w.node(d.Init)
		w.fun(d.Getter)
		w.fun(d.Setter)
	case *syntax.ClassDecl:
		syntax.InspectClass(d, w.visit)
	}
}

func (w *moduleWalker) fun(d *syntax.FunDecl) {
	if d == nil {
		return
	}
	if d.Body != nil {
		syntax.Inspect(d.Body, w.visit)
	}
	w.node(d.ExprBody)
}

func (w *moduleWalker) node(n syntax.Expr) {
	if n != nil {
		syntax.Inspect(n, w.visit)
	}
}

func (w *moduleWalker) visit(n any) bool {
	switch n := n.(type) {
	case *syntax.LocalClass:
		syntax.InspectClass(n.Decl, w.visit)
		return false
	case *syntax.ObjectExpr:
		syntax.InspectClass(n.Decl, w.visit)
		return false
	case *syntax.Call:
		w.call(n)
	case *syntax.Binary:
		w.call(n.Call)
	case *syntax.Unary:
		w.call(n.Call)
	case *syntax.Index:
		w.call(n.Call)
	case *syntax.Ident:
		switch {
		case n.Sym != nil:
			w.variable(n.Sym, n.P)
		case n.Getter != nil:
			w.function(n.Getter, n.P)
		}
		if n.Member != nil {
			w.member(n.Member, n.P)
		}
	case *syntax.Member:
		w.member(n, n.P)
	}
	return true
}

// call checks a call of a function or a constructor of the class path,
// at its name.
func (w *moduleWalker) call(n *syntax.Call) {
	if n == nil || n.Invoke {
		return
	}
	p := n.Pos()
	if n.Fun != nil {
		p = n.Fun.Pos()
		if m, ok := n.Fun.(*syntax.Member); ok {
			p = m.P
		}
	}
	if n.Ctor != nil {
		w.class(n.Ctor, p)
		return
	}
	if n.Sym != nil && n.Sym.Name != "<init>" {
		w.function(n.Sym, p)
	}
}

// member checks a read or a write of a property or a field at p.
func (w *moduleWalker) member(n *syntax.Member, p syntax.Pos) {
	switch {
	case n.Prop != nil:
		w.variable(n.Prop, p)
	case n.Field != nil:
		w.variable(n.Field, p)
	case n.Getter != nil:
		w.function(n.Getter, p)
	case n.Setter != nil:
		w.function(n.Setter, p)
	}
}

// function checks a use at p of function f: a member of a class of the
// class path, or a top-level function of one of its file facades.
func (w *moduleWalker) function(f *types.FunSym, p syntax.Pos) {
	if f.Decl != nil || f.Builtin != 0 {
		return // the program's own, or built in
	}
	switch {
	case f.Owner != nil:
		w.class(f.Owner, p)
	case f.Facade != "":
		w.c.moduleAccess(f.Facade, p)
	}
}

// variable checks a use at p of property, or field, v.
func (w *moduleWalker) variable(v *types.VarSym, p syntax.Pos) {
	switch v.Kind {
	case types.Prop, types.Static:
		if v.Owner != nil {
			w.class(v.Owner, p)
		}
	case types.Global:
		if v.Facade != "" {
			w.c.moduleAccess(v.Facade, p)
		}
	}
}

// class checks a use at p of a member of cls, if it is a class of the
// class path.
func (w *moduleWalker) class(cls *types.ClassSym, p syntax.Pos) {
	if !cls.External || cls.Source {
		return
	}
	w.c.moduleAccess(cls.Name, p)
}

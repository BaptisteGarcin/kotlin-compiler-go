package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// declare enters the file's top-level names into its package.
func (c *Checker) declare() {
	c.errs = append(c.errs, c.file.Errors...)
	c.metroInsert()
	c.serializableWith()
	c.parcelize()
	c.serialization()
	c.pkg = c.u.pkg(c.file.Package)
	prefix := ""
	if c.file.Package != "" {
		prefix = strings.ReplaceAll(c.file.Package, ".", "/") + "/"
	}
	for _, d := range c.file.Decls {
		if c.companionExtDecl(d) {
			continue
		}
		switch d := d.(type) {
		case *syntax.FunDecl:
			sym := &types.FunSym{Name: d.Name, JVMName: jvmName(&d.Modifiers, ""), Facade: c.declFacade(d.Visibility), Decl: d, Ext: d.Recv != nil, Hidden: d.Hidden() || companionExt(&d.Modifiers, d.Recv != nil),
				Private: privateMethod(&d.Modifiers, nil), Module: c.partSuffix(d.Visibility)}
			d.Sym = sym
			c.pkg.Funs[d.Name] = append(c.pkg.Funs[d.Name], sym)
		case *syntax.PropDecl:
			if d.Recv != nil {
				c.declareExtProp(d)
				continue
			}
			// A private property's delegate field, name$delegate, is the
			// file's as the property is: two files' private val x by
			// lazy { } don't conflict.
			private := d.Visibility == syntax.Private || d.DelegateOf != nil && d.DelegateOf.Visibility == syntax.Private
			prev, dup := c.fileVars[d.Name]
			if !dup && !private {
				prev, dup = c.pkg.Vars[d.Name]
			}
			alt := dup && altProp(prev, d)
			if dup && !alt {
				c.errorf(d.P, "REDECLARATION", "conflicting declarations: %s", d.Name)
			}
			sym := &types.VarSym{Name: d.Name, Kind: types.Global, Mutable: d.Mutable, Facade: c.file.Class(), Decl: d,
				Const: d.Const, JvmField: d.Find("", "JvmField") != nil,
				JVMGetter: jvmName(&d.Modifiers, "get"), JVMSetter: jvmName(&d.Modifiers, "set")}
			if c.file.Part != "" && !private {
				// The facade's accessors call the part's, which use
				// its field.
				sym.Facade, sym.Part = c.file.Facade, c.file.Part
				if sym.JvmField {
					c.errorf(d.Find("", "JvmField").P, "INAPPLICABLE_JVM_FIELD", "JvmField cannot be applied to top level property of a file annotated with JvmMultifileClass")
				}
			}
			sym.Private = d.Visibility == syntax.Private && d.Getter == nil && d.Setter == nil && d.Field == nil &&
				d.DelegateOf == nil && !sym.Const && !sym.JvmField
			d.Sym = sym
			if dup && !alt {
				// A read of the name is ambiguous, as in K2: val a = 1;
				// val a = 2; f() = a.
				prev.Ambiguous, sym.Ambiguous = true, true
			}
			if alt {
				addAlt(prev, sym)
			}
			if dup && prev.Alt != nil {
				continue // the pair stays
			}
			if private {
				if c.fileVars == nil {
					c.fileVars = map[string]*types.VarSym{}
				}
				c.fileVars[d.Name] = sym
				c.pkg.PrivateVars[d.Name] = sym
			} else {
				c.pkg.Vars[d.Name] = sym
			}
		case *syntax.TypeAliasDecl:
			if _, dup := c.pkg.Classes[d.Name]; dup {
				c.errorf(d.P, "CLASSIFIER_REDECLARATION", "redeclaration: typealias %s", d.Name)
			} else if _, dup := c.pkg.Aliases[d.Name]; dup {
				c.errorf(d.P, "CLASSIFIER_REDECLARATION", "redeclaration: typealias %s", d.Name)
			}
			// The name stays the first declaration's, as kotlinc resolves it.
			if a := c.declareAlias(d, nil); c.pkg.Aliases[d.Name] == nil && c.pkg.Classes[d.Name] == nil {
				c.pkg.Aliases[d.Name] = a
			}
		case *syntax.ClassDecl:
			_, dup := c.pkg.Classes[d.Name]
			dup = (dup || c.pkg.Aliases[d.Name] != nil) && d.Name != noName
			if dup {
				c.errorf(d.P, "CLASSIFIER_REDECLARATION", "redeclaration: class %s", d.Name)
			}
			if d.Companion {
				c.errorf(d.P, "WRONG_MODIFIER_CONTAINING_DECLARATION", "modifier 'companion' is only allowed on objects in classes")
			}
			if sym := c.declareClass(d, prefix+d.Name, nil); !dup {
				c.pkg.Classes[d.Name] = sym
			}
			c.u.builtinNames = c.u.builtinNames || kotlinTypes[d.Name]
		}
	}
}

// declareClass creates the symbol of a class, an interface or an object,
// and of the classes nested in it. On the JVM, a nested class's name is
// its outer class's, $ and its own: Outer$Nested.
func (c *Checker) declareClass(d *syntax.ClassDecl, name string, outer *types.ClassSym) *types.ClassSym {
	c.funModifiers(d.Modifiers, d.P, "class")
	c.expectMembers(d)
	c.javaRedeclaration(d, name)
	if d.Annotation {
		c.annotationClass(d)
	}
	if d.Value {
		c.valueClass(d)
	} else if d.JvmInline {
		c.jvmInlineNotValue(d)
	}
	sym := new(types.ClassSym)
	*sym = types.ClassSym{Name: name, Methods: map[string][]*types.FunSym{}, Decl: d, Annotation: d.Annotation,
		Value: d.Value && !d.Interface && !d.Object && !c.fullValue(d), FullValue: c.fullValue(d), Fun: d.Fun, Data: d.Data,
		Interface: d.Interface || d.Annotation, Abstract: d.Abstract || d.Interface || d.Annotation || d.Sealed,
		// An enum class is final, but for a misplaced modality modifier,
		// which K2 takes as its modality: a nested class of a sealed enum
		// class may extend it.
		Final:  d.Object || !d.Open && !d.Abstract && !d.Interface && !d.Sealed,
		Object: d.Object, Outer: outer, Nested: map[string]*types.ClassSym{}, Aliases: map[string]*types.AliasSym{}, Sealed: d.Sealed,
		File: c.file.Class(), ErrorClass: d.Error && !d.Interface && !d.Annotation && !d.Enum}
	if d.Annotation {
		sym.Retention, sym.Targets = declaredAnnotation(&d.Modifiers)
		sym.TargetsKnown, sym.TargetsRead = true, true
		sym.RecordComponent = recordComponentAnnotation(&d.Modifiers)
		sym.Repeatable = slices.ContainsFunc(d.Annotations, func(a syntax.Annotation) bool {
			switch a.Name {
			case "Repeatable", "kotlin.annotation.Repeatable", "JvmRepeatable", "kotlin.jvm.JvmRepeatable", "java.lang.annotation.Repeatable":
				return a.Target == ""
			}
			return false
		})
	}
	sym.JVMDefault = d.Interface && !c.u.noJVMDefault
	if sym.JVMDefault {
		sym.JVMCompat = c.u.jvmDefaultCompat && d.Find("", "JvmDefaultWithoutCompatibility") == nil ||
			d.Find("", "JvmDefaultWithCompatibility") != nil
	}
	if sym.HasDefaultImpls() {
		c.noDefaultsChecks(d)
	}
	if d.Enum {
		sym.Entries = []string{}
		for _, e := range d.Entries {
			sym.Entries = append(sym.Entries, e.Name)
		}
		if d.Interface || d.Object || d.Data || d.Sealed || d.Open || d.Abstract {
			// At the first modifier that makes it not final, as kotlinc.
			pos, name := d.P, "enum"
			for _, w := range d.Written {
				if w.Name == "data" || w.Name == "sealed" || w.Name == "open" || w.Name == "abstract" {
					pos, name = w.P, w.Name
					break
				}
			}
			c.errorf(pos, "WRONG_MODIFIER_TARGET", "modifier '%s' is not applicable to 'enum class'", name)
		}
		for _, m := range d.Members {
			// An enum may declare abstract members, which its entries
			// implement.
			switch m := m.(type) {
			case *syntax.FunDecl:
				sym.Abstract = sym.Abstract || m.Abstract
			case *syntax.PropDecl:
				sym.Abstract = sym.Abstract || m.Abstract
			}
		}
	}
	if d.Sealed && (d.Object || d.Open || d.Data) {
		c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifier 'sealed' is only allowed on classes and interfaces")
	}
	if d.Object && (d.Open || d.Abstract) {
		c.errorf(d.P, "WRONG_MODIFIER_TARGET", "modifiers open and abstract are not allowed on objects")
	}
	if d.Data && (d.Open || d.Abstract || d.Interface) {
		c.errorf(d.P, "INCOMPATIBLE_MODIFIERS", "modifier 'data' is incompatible with open, abstract and interfaces")
	}
	if d.Object && len(d.TypeParams) > 0 {
		c.errorf(d.P, "TYPE_PARAMETERS_IN_OBJECT", "an object can't have type parameters")
	}
	olds := make([]*types.TypeParamSym, len(d.TypeParams))
	for i, tp := range d.TypeParams {
		if tp.Sym != nil && tp.Sym.Owner == sym {
			olds[i] = tp.Sym // the class is declared again: so are they
		}
	}
	sym.TypeParams = c.declareTypeParams(d.TypeParams, sym, true)
	for i, old := range olds {
		if old != nil {
			old.Redeclare(sym.TypeParams[i])
			sym.TypeParams[i], d.TypeParams[i].Sym = old, old
		}
	}
	if d.Inner {
		c.declareInner(d, sym, outer)
	}
	d.Sym = sym
	c.classes = append(c.classes, d)
	objCompanions := 0 // of an object, which has none
	for _, m := range d.Members {
		if ad, ok := m.(*syntax.TypeAliasDecl); ok {
			if sym.Nested[ad.Name] != nil || sym.Aliases[ad.Name] != nil {
				c.errorf(ad.P, "REDECLARATION", "redeclaration: typealias %s", ad.Name)
			}
			sym.Aliases[ad.Name] = c.declareAlias(ad, sym)
			continue
		}
		md, ok := m.(*syntax.ClassDecl)
		if !ok {
			continue
		}
		if md.EnumEntry {
			// An entry's class is a subclass of the enum, which its name
			// doesn't refer to.
			sym.Final = false
			c.declareClass(md, name+"$"+md.Name, sym)
			continue
		}
		if _, dup := sym.Nested[md.Name]; (dup || sym.Aliases[md.Name] != nil) && md.Name != noName {
			c.errorf(md.P, "REDECLARATION", "redeclaration: class %s", md.Name)
		}
		n := c.declareClass(md, name+"$"+md.Name, sym)
		sym.Nested[md.Name] = n
		c.u.builtinNames = c.u.builtinNames || kotlinTypes[md.Name]
		if md.Companion {
			switch {
			case d.Object:
				c.errorf(md.P, "WRONG_MODIFIER_CONTAINING_DECLARATION", "a companion object is not allowed in an object")
				if objCompanions++; objCompanions > 1 {
					// As K2, which counts them all the same.
					c.errorf(md.P, "MANY_COMPANION_OBJECTS", "only one companion object is allowed in a class")
				}
			case sym.Companion != nil:
				c.errorf(md.P, "MANY_COMPANION_OBJECTS", "only one companion object is allowed in a class")
			default:
				sym.Companion, n.CompanionOf = n, sym
			}
		}
	}
	return sym
}

// declFacade returns the class that calls of a top-level function or
// accessor with visibility vis go to: the file's facade, or for a file
// that is a part of a multi-file class, the class for one that isn't
// private, which calls the part's.
func (c *Checker) declFacade(vis syntax.Visibility) string {
	if c.file.Part != "" && vis == syntax.Private {
		return c.file.Part
	}
	return c.file.Facade
}

// partSuffix returns the end of the JVM name of a top-level function or
// accessor with visibility vis: for a private one of a multi-file class's
// part, $ and the part's simple name, as kotlinc names them, so that the
// parts' private functions don't clash.
func (c *Checker) partSuffix(vis syntax.Visibility) string {
	if c.file.Part == "" || vis != syntax.Private {
		return ""
	}
	return "$" + c.file.Part[strings.LastIndexByte(c.file.Part, '/')+1:]
}

// Package javasrc reads the declarations of Java source files, as kotlinc
// does for a module that mixes Java and Kotlin: the Kotlin code calls the
// Java classes, which javac compiles later, against the Kotlin classes.
// Method bodies and initializers are skipped, and each class becomes the
// classfile.Info a class file of it would give.
package javasrc

import (
	"fmt"
	"slices"
	"strings"
)

// File is a Java source file's declarations.
type File struct {
	Path    string
	Package string // dotted; "" for the default package
	Imports []Import
	Classes []*Class // top-level
	// PackageAnnotations are the annotations of the package declaration,
	// which a package-info.java has.
	PackageAnnotations []*Annotation
	// Module is the module declaration of a module-info.java, or nil.
	Module *ModuleDecl
}

// ModuleDecl is a module declaration: its name, dotted, its annotations,
// and its requires and exports directives, which make the module graph
// (see classpath.ModuleDesc). Its opens, uses and provides directives
// aren't kept.
type ModuleDecl struct {
	Name        string
	Annotations []*Annotation
	Requires    []ModuleRequire
	Exports     []ModuleExport
}

// ModuleRequire is a module declaration's requires directive: the
// module it reads, and whether the modules that read it read that one
// too (requires transitive).
type ModuleRequire struct {
	Module     string
	Transitive bool
	Static     bool
}

// ModuleExport is a module declaration's exports directive: a package,
// dotted, and the modules it is exported to, or none if to all.
type ModuleExport struct {
	Package string
	To      []string
}

// Import is an import declaration.
type Import struct {
	Name   string // dotted, without the .*
	Static bool
	Star   bool
}

// Kind is the kind of a type declaration.
type Kind int

const (
	KindClass Kind = iota
	KindInterface
	KindEnum
	KindRecord
	KindAnnotation
)

// Modifiers are a declaration's modifiers and annotations.
type Modifiers struct {
	Flags       uint16 // classfile access flags: public, static, final and so on
	Default     bool   // an interface's default method
	Sealed      bool   // a sealed class or interface, not a non-sealed one
	Annotations []*Annotation
	// DocDeprecated is set when a doc comment's @deprecated tag
	// deprecates the declaration.
	DocDeprecated bool
}

// Annotation is an annotation, with its arguments' tokens only as names:
// enough to read @Retention and @Target.
type Annotation struct {
	Name string   // as written: Retention or java.lang.annotation.Retention
	Args []string // the identifiers among its arguments
	// Strings are the string literals among its arguments, decoded.
	Strings []string
	// toks are the tokens of its arguments, without the parentheses.
	toks []token
	// desc is the descriptor of an annotation that isn't written, which
	// has no name: it doesn't need to be on the class path.
	desc string
}

// Class is a class, interface, enum, record or annotation type.
type Class struct {
	Modifiers
	Name       string
	Kind       Kind
	TypeParams []*TypeParam
	Extends    []*Type // a class's superclass, or an interface's superinterfaces
	Implements []*Type
	Permits    []*Type  // a sealed class's permitted subclasses
	Components []*Param // a record's
	Fields     []*Field
	Methods    []*Method
	Constants  []string // an enum's
	// ConstantMods are the annotations of Constants, by index.
	ConstantMods []Modifiers
	// ConstantBodies is set on an enum whose constants have class bodies,
	// which subclass it.
	ConstantBodies bool
	Nested         []*Class
	Outer          *Class // nil for a top-level class
	file           *File
}

// TypeParam is a type parameter, with its bounds.
type TypeParam struct {
	Name   string
	Bounds []*Type
	// Annotations are the type parameter's own: <@NotNull T>.
	Annotations []*Annotation
}

// Type is a type as written. A primitive type or void has Prim set; a
// class type has its dotted name's segments, each with its type arguments.
type Type struct {
	Prim string
	Segs []Seg
	Dims int
	// Annotations are the type annotations of the type's class or
	// primitive, before it or its last segment: @NotNull Object or
	// java.lang.@NotNull Object, not those of its array dimensions.
	Annotations []*Annotation
	// DimAnnotations are the type annotations of its array dimensions,
	// outermost first, as String @A [] @B [] is a String @B [] array of
	// @A: nil if none has any, else one per dimension.
	DimAnnotations [][]*Annotation
}

// dimAnnotations returns the annotations of t's array dimension i, the
// outermost first.
func (t *Type) dimAnnotations(i int) []*Annotation {
	if i < len(t.DimAnnotations) {
		return t.DimAnnotations[i]
	}
	return nil
}

// addDims adds n array dimensions to t, with annotations as (nil, or one
// per dimension) outside those it has, as the dimensions after a
// declaration's name are: String @A [] f @B [] is a String @B [] @A [].
func (t *Type) addDims(n int, as [][]*Annotation) {
	if n == 0 {
		return
	}
	if as != nil || t.DimAnnotations != nil {
		if as == nil {
			as = make([][]*Annotation, n)
		}
		inner := t.DimAnnotations
		if inner == nil {
			inner = make([][]*Annotation, t.Dims)
		}
		t.DimAnnotations = append(slices.Clip(as), inner...)
	}
	t.Dims += n
}

// Seg is a segment of a class type's name: Map or Entry<K, V> of
// Map.Entry<K, V>.
type Seg struct {
	Name string
	Args []*TypeArg
}

// TypeArg is a type argument: T, ?, ? extends T or ? super T.
type TypeArg struct {
	Wild byte // 0 for T, '*' for ?, '+' for ? extends T, '-' for ? super T
	Type *Type
	// Annotations are a wildcard's own: @A ? extends T.
	Annotations []*Annotation
}

// Field is a field, or one of the variables of a field declaration.
type Field struct {
	Modifiers
	Type *Type
	Name string
	// Init is the initializer's tokens, which a static final field's
	// constant value is computed from.
	Init []token
}

// Method is a method or a constructor, whose Ret is nil.
type Method struct {
	Modifiers
	TypeParams []*TypeParam
	Ret        *Type
	Name       string
	Params     []*Param
	Varargs    bool
	Throws     []*Type
	Body       bool // it has a body, which isn't kept
	// HasDefault reports whether an annotation method declares a default
	// value, and DefaultValue are its tokens (see annotationDefault).
	HasDefault   bool
	DefaultValue []token
}

// Param is a method's parameter or a record's component.
type Param struct {
	Type        *Type
	Name        string
	Annotations []*Annotation
}

// Parse parses a Java source file's declarations. A member it can't parse
// is left out, as IntelliJ's Java PSI keeps the rest of its class: Parse
// then returns the file without it and the first such error.
func Parse(path, src string) (f *File, err error) {
	toks, err := scan(src)
	if err != nil {
		return nil, fmt.Errorf("%s:%w", path, err)
	}
	p := &parser{toks: toks, file: &File{Path: path}}
	posErr := func(e parseError) error {
		return fmt.Errorf("%s:%d:%d: %s", path, e.tok.line, e.tok.col, e.msg)
	}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(parseError)
			if !ok {
				panic(r)
			}
			f, err = nil, posErr(e)
		}
	}()
	p.compilationUnit()
	if p.skipped != nil {
		return p.file, posErr(*p.skipped)
	}
	return p.file, nil
}

type parseError struct {
	tok token
	msg string
}

type parser struct {
	toks    []token
	pos     int
	file    *File
	skipped *parseError // the first error of a member left out
}

func (p *parser) tok() token           { return p.toks[p.pos] }
func (p *parser) peek(n int) token     { return p.toks[min(p.pos+n, len(p.toks)-1)] }
func (p *parser) is(s string) bool     { t := p.tok(); return t.kind == tPunct && t.text == s }
func (p *parser) isWord(s string) bool { t := p.tok(); return t.kind == tIdent && t.text == s }

func (p *parser) next() token {
	t := p.toks[p.pos]
	if t.kind != tEOF {
		p.pos++
	}
	return t
}

func (p *parser) fail(format string, args ...any) {
	panic(parseError{p.tok(), fmt.Sprintf(format, args...)})
}

func (p *parser) expect(s string) {
	if !p.is(s) {
		p.fail("expected %s, found %s", s, p.describe())
	}
	p.next()
}

// semi accepts the ; that ends a package or import declaration. A missing
// one Java PSI reports and keeps the declaration, as Parse does.
func (p *parser) semi() {
	if !p.accept(";") && p.skipped == nil {
		p.skipped = &parseError{p.tok(), "expected ;"}
	}
}

func (p *parser) describe() string {
	t := p.tok()
	if t.kind == tEOF {
		return "end of file"
	}
	return fmt.Sprintf("%q", t.text)
}

func (p *parser) ident() string {
	t := p.tok()
	if t.kind != tIdent {
		p.fail("expected an identifier, found %s", p.describe())
	}
	p.next()
	return t.text
}

func (p *parser) accept(s string) bool {
	if p.is(s) {
		p.next()
		return true
	}
	return false
}

// qualified parses a dotted name.
func (p *parser) qualified() string {
	name := p.ident()
	for p.is(".") && p.peek(1).kind == tIdent {
		p.next()
		name += "." + p.ident()
	}
	return name
}

func (p *parser) compilationUnit() {
	mods := p.modifiers()
	if p.isWord("package") {
		p.next()
		// A package declaration without its name, as kotlinc's
		// throwableJavaSam has, is recovered from as Kotlin's Java
		// parser does: the file is in the default package.
		if !p.isWord("import") {
			p.file.Package = p.qualified()
			p.file.PackageAnnotations = mods.Annotations
			// As Kotlin's Java parser, a missing ; after the package
			// declaration is no error: kotlinc's EnumEntryVsStaticAmbiguity4.
			p.accept(";")
			mods = p.modifiers()
		}
	}
	for p.isWord("import") {
		p.next()
		imp := Import{}
		if p.isWord("static") {
			p.next()
			imp.Static = true
		}
		imp.Name = p.qualified()
		if p.accept(".") {
			p.expect("*")
			imp.Star = true
		}
		p.semi()
		p.file.Imports = append(p.file.Imports, imp)
		mods = p.modifiers()
	}
	for p.tok().kind != tEOF {
		if p.accept(";") {
			mods = p.modifiers()
			continue
		}
		if p.isWord("module") || p.isWord("open") {
			// module-info.java declares no classes.
			if p.isWord("open") {
				p.next()
			}
			p.next() // module
			p.file.Module = &ModuleDecl{Name: p.qualified(), Annotations: mods.Annotations}
			p.moduleBody(p.file.Module)
			return
		}
		c := p.typeDecl(mods, nil)
		if c == nil {
			p.fail("expected a class, interface, enum or record, found %s", p.describe())
		}
		p.file.Classes = append(p.file.Classes, c)
		mods = p.modifiers()
	}
}

// moduleBody parses the directives of module declaration m, between
// braces. A directive it can't read ends them: the module keeps those
// before it.
func (p *parser) moduleBody(m *ModuleDecl) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(parseError); !ok {
				panic(r)
			}
		}
	}()
	p.expect("{")
	for !p.is("}") && p.tok().kind != tEOF {
		switch {
		case p.accept(";"):
		case p.isWord("requires"):
			p.next()
			r := ModuleRequire{}
			// requires transitive; reads a module named transitive.
			for (p.isWord("transitive") || p.isWord("static")) && p.peek(1).kind == tIdent {
				if p.next().text == "transitive" {
					r.Transitive = true
				} else {
					r.Static = true
				}
			}
			r.Module = p.qualified()
			p.expect(";")
			m.Requires = append(m.Requires, r)
		case p.isWord("exports") || p.isWord("opens"):
			exports := p.next().text == "exports"
			e := ModuleExport{Package: p.qualified()}
			if p.isWord("to") {
				p.next()
				e.To = append(e.To, p.qualified())
				for p.accept(",") {
					e.To = append(e.To, p.qualified())
				}
			}
			p.expect(";")
			if exports {
				m.Exports = append(m.Exports, e)
			}
		default:
			// uses and provides, which name classes.
			for !p.is(";") && !p.is("}") && p.tok().kind != tEOF {
				p.next()
			}
			p.accept(";")
		}
	}
}

var modifierFlags = map[string]uint16{
	"public": 0x0001, "private": 0x0002, "protected": 0x0004, "static": 0x0008, "final": 0x0010,
	"synchronized": 0x0020, "volatile": 0x0040, "transient": 0x0080, "native": 0x0100,
	"abstract": 0x0400, "strictfp": 0x0800,
}

// modifiers parses modifiers and annotations, which the declaration that
// follows has.
func (p *parser) modifiers() Modifiers {
	var m Modifiers
	m.DocDeprecated = p.tok().docDeprecated
	for {
		t := p.tok()
		switch {
		case t.kind == tPunct && t.text == "@" && !(p.peek(1).kind == tIdent && p.peek(1).text == "interface"):
			p.next()
			m.Annotations = append(m.Annotations, p.annotation())
		case t.kind == tIdent && modifierFlags[t.text] != 0:
			p.next()
			m.Flags |= modifierFlags[t.text]
		case t.kind == tIdent && t.text == "default" && !(p.peek(1).kind == tPunct && p.peek(1).text == ":"):
			p.next()
			m.Default = true
		case t.kind == tIdent && (t.text == "sealed" || t.text == "non") && p.sealedModifier():
			m.Sealed = m.Sealed || t.text == "sealed"
		default:
			return m
		}
	}
}

// sealedModifier skips sealed or non-sealed if they are modifiers, before
// a class or interface or another modifier.
func (p *parser) sealedModifier() bool {
	n := 1
	if p.isWord("non") {
		if !(p.peek(1).text == "-" && p.peek(2).text == "sealed") {
			return false
		}
		n = 3
	}
	if p.peek(n).kind != tIdent {
		return false
	}
	p.pos += n
	return true
}

// annotation parses an annotation after its @.
func (p *parser) annotation() *Annotation {
	a := &Annotation{Name: p.qualified()}
	if p.is("(") {
		start := p.pos
		p.skipBalanced()
		a.toks = p.toks[start+1 : p.pos-1]
		for _, t := range p.toks[start:p.pos] {
			switch t.kind {
			case tIdent:
				a.Args = append(a.Args, t.text)
			case tString:
				a.Strings = append(a.Strings, t.text)
			}
		}
	}
	return a
}

// skipBalanced skips a bracketed group: (...), [...] or {...}.
func (p *parser) skipBalanced() {
	depth := 0
	for {
		t := p.next()
		if t.kind == tEOF {
			p.fail("unbalanced brackets")
		}
		if t.kind != tPunct {
			continue
		}
		switch t.text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		}
		if depth == 0 {
			return
		}
	}
}

// typeDecl parses a class, interface, enum, record or annotation type
// after its modifiers, or returns nil if none follows.
func (p *parser) typeDecl(mods Modifiers, outer *Class) *Class {
	c := &Class{Modifiers: mods, Outer: outer, file: p.file}
	switch {
	case p.isWord("class"):
		c.Kind = KindClass
	case p.isWord("interface"):
		c.Kind = KindInterface
	case p.isWord("enum"):
		c.Kind = KindEnum
	case p.isWord("record") && p.peek(1).kind == tIdent && (p.peek(2).text == "(" || p.peek(2).text == "<"):
		c.Kind = KindRecord
	case p.is("@") && p.peek(1).text == "interface":
		p.next()
		c.Kind = KindAnnotation
	default:
		return nil
	}
	p.next()
	c.Name = p.ident()
	c.TypeParams = p.typeParams()
	if c.Kind == KindRecord {
		p.expect("(")
		for !p.is(")") {
			mods := p.modifiers()
			t := p.typ()
			if p.accept("...") {
				t.addDims(1, nil)
			}
			c.Components = append(c.Components, &Param{Type: t, Name: p.ident(), Annotations: mods.Annotations})
			if !p.accept(",") {
				break
			}
		}
		p.expect(")")
	}
	for {
		switch {
		case p.isWord("extends"):
			p.next()
			c.Extends = p.typeList()
			continue
		case p.isWord("implements"):
			p.next()
			c.Implements = p.typeList()
			continue
		case p.isWord("permits"):
			p.next()
			c.Permits = p.typeList()
			continue
		}
		break
	}
	p.classBody(c)
	return c
}

func (p *parser) typeList() []*Type {
	ts := []*Type{p.typ()}
	for p.accept(",") {
		ts = append(ts, p.typ())
	}
	return ts
}

// typeParams parses <T, U extends A & B>, if present.
func (p *parser) typeParams() []*TypeParam {
	if !p.accept("<") {
		return nil
	}
	var tps []*TypeParam
	for {
		as := p.modifiers().Annotations
		tp := &TypeParam{Name: p.ident(), Annotations: as}
		if p.isWord("extends") {
			p.next()
			tp.Bounds = append(tp.Bounds, p.typ())
			for p.accept("&") {
				tp.Bounds = append(tp.Bounds, p.typ())
			}
		}
		tps = append(tps, tp)
		if !p.accept(",") {
			break
		}
	}
	p.expect(">")
	return tps
}

var primitives = map[string]bool{
	"boolean": true, "byte": true, "char": true, "short": true, "int": true, "long": true,
	"float": true, "double": true, "void": true,
}

// typ parses a type, with its array dimensions but not a varargs ....
func (p *parser) typ() *Type {
	t := &Type{Annotations: p.modifiers().Annotations}
	if p.accept("?") {
		// A wildcard outside type arguments, void f(? x), which javac
		// rejects: kotlinc's Java model reads ? extends T and ? super T as
		// T, and ? as Object.
		if p.isWord("extends") || p.isWord("super") {
			p.next()
			return p.typ()
		}
		t.Segs = []Seg{{Name: "java"}, {Name: "lang"}, {Name: "Object"}}
		t.addDims(p.dims())
		return t
	}
	if name := p.tok().text; p.tok().kind == tIdent && primitives[name] {
		p.next()
		t.Prim = name
	} else {
		for i := 0; ; i++ {
			if as := p.modifiers().Annotations; i > 0 && len(as) > 0 {
				t.Annotations = as // java.lang.@NotNull Object
			}
			seg := Seg{Name: p.ident()}
			if p.is("<") {
				seg.Args = p.typeArgs()
			}
			t.Segs = append(t.Segs, seg)
			if !(p.is(".") && (p.peek(1).kind == tIdent || p.peek(1).text == "@")) {
				break
			}
			p.next()
		}
	}
	t.addDims(p.dims())
	return t
}

// dims parses [] pairs, maybe annotated, and returns their number and
// their annotations, nil if none has any, else one per pair.
func (p *parser) dims() (int, [][]*Annotation) {
	n := 0
	var as [][]*Annotation
	for {
		save := p.pos
		a := p.modifiers().Annotations
		if p.is("[") && p.peek(1).text == "]" {
			p.pos += 2
			n++
			if a != nil && as == nil {
				as = make([][]*Annotation, n-1, n)
			}
			if as != nil {
				as = append(as, a)
			}
			continue
		}
		p.pos = save
		return n, as
	}
}

func (p *parser) typeArgs() []*TypeArg {
	p.expect("<")
	var args []*TypeArg
	if p.accept(">") {
		return args // the diamond, in an initializer only
	}
	for {
		mods := p.modifiers().Annotations
		a := &TypeArg{}
		if p.accept("?") {
			a.Annotations = mods
			a.Wild = '*'
			if p.isWord("extends") {
				p.next()
				a.Wild, a.Type = '+', p.typ()
			} else if p.isWord("super") {
				p.next()
				a.Wild, a.Type = '-', p.typ()
			}
		} else {
			a.Type = p.typ()
			if mods != nil {
				a.Type.Annotations = append(mods, a.Type.Annotations...)
			}
		}
		args = append(args, a)
		if !p.accept(",") {
			break
		}
	}
	p.expect(">")
	return args
}

// classBody parses { members }, with an enum's constants first.
func (p *parser) classBody(c *Class) {
	if p.tok().kind == tEOF {
		return // public interface I, at the end of the file: kotlinc's Java parser reads an empty body
	}
	p.expect("{")
	if c.Kind == KindEnum {
		for {
			mods := p.modifiers()
			if p.tok().kind != tIdent {
				break
			}
			c.Constants = append(c.Constants, p.ident())
			c.ConstantMods = append(c.ConstantMods, mods)
			if p.is("(") {
				p.skipBalanced()
			}
			if p.is("{") {
				p.skipBalanced()
				c.ConstantBodies = true
			}
			if !p.accept(",") {
				break
			}
		}
		if !p.accept(";") && !p.is("}") {
			p.fail("expected ; or } after the enum constants, found %s", p.describe())
		}
	}
	for !p.accept("}") {
		if p.tok().kind == tEOF {
			p.fail("expected }")
		}
		p.memberOrSkip(c)
	}
}

// memberOrSkip parses a member declaration of class c or, if it is
// malformed, skips it: up to its `;` or its body's closing brace, or to
// the class's closing brace.
func (p *parser) memberOrSkip(c *Class) {
	nf, nm, nn := len(c.Fields), len(c.Methods), len(c.Nested)
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		e, ok := r.(parseError)
		if !ok || e.tok.kind == tEOF {
			panic(r)
		}
		c.Fields, c.Methods, c.Nested = c.Fields[:nf], c.Methods[:nm], c.Nested[:nn]
		if p.skipped == nil {
			p.skipped = &e
		}
		for {
			t := p.tok()
			switch {
			case t.kind == tEOF:
				panic(r)
			case t.kind != tPunct:
				p.next()
			case t.text == ";":
				p.next()
				return
			case t.text == "}":
				return
			case t.text == "{":
				p.skipBalanced()
				return
			case t.text == "(" || t.text == "[":
				p.skipBalanced()
			default:
				p.next()
			}
		}
	}()
	p.member(c)
}

// member parses a member declaration of class c.
func (p *parser) member(c *Class) {
	if p.accept(";") {
		return
	}
	if p.is("{") || p.isWord("static") && p.peek(1).text == "{" {
		if p.isWord("static") {
			p.next()
		}
		p.skipBalanced() // an initializer
		return
	}
	mods := p.modifiers()
	if n := p.typeDecl(mods, c); n != nil {
		c.Nested = append(c.Nested, n)
		return
	}
	tps := p.typeParams()
	if tps != nil {
		// <T> @NotNull T: a return type's annotations, as the method's.
		mods.Annotations = append(mods.Annotations, p.modifiers().Annotations...)
	}
	// A constructor, or a record's compact canonical constructor. A
	// method without a return type is a misnamed constructor, as
	// IntelliJ's Java PSI reads it.
	if p.tok().kind == tIdent && (p.peek(1).text == "(" || p.tok().text == c.Name && p.peek(1).text == "{" && c.Kind == KindRecord) {
		p.next()
		m := &Method{Modifiers: mods, TypeParams: tps, Name: "<init>"}
		if p.is("{") {
			p.skipBalanced()
			return // the canonical constructor is declared anyway
		}
		p.params(m)
		p.methodRest(m)
		c.Methods = append(c.Methods, m)
		return
	}
	t := p.typ()
	if p.is("(") {
		// A method without a name, void () {}, which IntelliJ's Java PSI
		// keeps as a constructor too: the class then has no default
		// constructor (kotlinc's recovery/namelessInJava).
		if p.skipped == nil {
			p.skipped = &parseError{p.tok(), "expected an identifier"}
		}
		m := &Method{Modifiers: mods, TypeParams: tps, Name: "<init>"}
		p.params(m)
		p.methodRest(m)
		c.Methods = append(c.Methods, m)
		return
	}
	name := p.ident()
	if p.is("(") {
		m := &Method{Modifiers: mods, TypeParams: tps, Ret: t, Name: name}
		p.params(m)
		t.addDims(p.dims())
		p.methodRest(m)
		c.Methods = append(c.Methods, m)
		return
	}
	for {
		ft := &Type{Prim: t.Prim, Segs: t.Segs, Dims: t.Dims, Annotations: t.Annotations, DimAnnotations: t.DimAnnotations}
		ft.addDims(p.dims())
		f := &Field{Modifiers: mods, Type: ft, Name: name}
		c.Fields = append(c.Fields, f)
		if p.accept("=") {
			f.Init = p.initializer()
		}
		if p.accept(";") {
			return
		}
		if _, mod := modifierFlags[p.tok().text]; p.is("}") || mod && p.tok().kind == tIdent {
			// A missing ; before the class's closing brace or the next
			// member's modifiers, which Java PSI reports and keeps the
			// field.
			if p.skipped == nil {
				p.skipped = &parseError{p.tok(), "expected ;"}
			}
			return
		}
		p.expect(",")
		name = p.ident()
	}
}

// params parses a method's parameter list.
func (p *parser) params(m *Method) {
	p.expect("(")
	for !p.is(")") {
		mods := p.modifiers()
		t := p.typ()
		save := p.pos
		// String @NonNull ... args: the array's annotations.
		if as := p.modifiers().Annotations; p.accept("...") {
			var das [][]*Annotation
			if as != nil {
				das = [][]*Annotation{as}
			}
			t.addDims(1, das)
			m.Varargs = true
		} else {
			p.pos = save
		}
		if p.isWord("this") {
			// A receiver parameter, which isn't a parameter.
			p.next()
		} else if p.tok().kind == tIdent && p.peek(1).text == "." && p.peek(2).text == "this" {
			p.pos += 3
		} else {
			name := p.ident()
			t.addDims(p.dims())
			m.Params = append(m.Params, &Param{Type: t, Name: name, Annotations: mods.Annotations})
		}
		if !p.accept(",") {
			break
		}
	}
	p.expect(")")
}

// methodRest parses what follows a method's parameters: throws, and a body
// or ; or an annotation method's default value.
func (p *parser) methodRest(m *Method) {
	if p.isWord("throws") {
		p.next()
		m.Throws = p.typeList()
	}
	if p.isWord("default") {
		p.next()
		m.HasDefault = true
		m.DefaultValue = p.initializer()
		p.expect(";")
		return
	}
	if p.accept(";") {
		return
	}
	if _, mod := modifierFlags[p.tok().text]; p.is("}") || mod && p.tok().kind == tIdent {
		// A missing ; before the class's closing brace or the next
		// member's modifiers, which Java PSI reports and keeps the
		// method.
		if p.skipped == nil {
			p.skipped = &parseError{p.tok(), "expected ;"}
		}
		return
	}
	if !p.is("{") {
		p.fail("expected a method body or ;, found %s", p.describe())
	}
	p.skipBalanced()
	m.Body = true
}

// initializer skips a field's initializer, up to the , or ; that ends it
// or an unmatched closing bracket, and returns its tokens.
func (p *parser) initializer() []token {
	start := p.pos
	depth := 0
	for {
		t := p.tok()
		if t.kind == tEOF {
			p.fail("unterminated initializer")
		}
		if _, ok := modifierFlags[t.text]; ok && t.kind == tIdent && depth == 0 && p.pos > start {
			// The next member's modifier: a missing ;, which Java PSI
			// reports at the end of the expression.
			return p.toks[start:p.pos]
		}
		if t.kind == tPunct {
			switch t.text {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				if depth == 0 {
					// The class's closing brace: a missing ;.
					return p.toks[start:p.pos]
				}
				depth--
			case ";":
				if depth == 0 {
					return p.toks[start:p.pos]
				}
			case "<":
				if n := p.angled(); n > 0 {
					p.pos += n
					continue
				}
			case ",":
				// The next variable.
				if next := p.peek(2); depth == 0 && p.peek(1).kind == tIdent && next.kind == tPunct && strings.Contains("=,;[", next.text) {
					return p.toks[start:p.pos]
				}
			}
		}
		p.next()
	}
}

// angled returns the number of tokens of the type arguments that start
// at the current <, as those of new HashMap<K, V[]>(), or 0 if it is an
// operator: only the tokens of types are before the > that closes them,
// which no comparison has with a comma, a < b, c being two variables.
func (p *parser) angled() int {
	depth := 0
	for i := 0; ; i++ {
		t := p.peek(i)
		switch {
		case t.kind == tIdent:
		case t.kind != tPunct:
			return 0
		case t.text == "<":
			depth++
		case t.text == ">":
			if depth--; depth == 0 {
				return i + 1
			}
		case !strings.Contains(",.?&[]@", t.text):
			return 0
		}
	}
}

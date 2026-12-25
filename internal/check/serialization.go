package check

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// kotlinx.serialization's compiler plugin (-serialization).
//
// A class annotated @Serializable gets from kotlinc's plugin a serializer
// and what the serializer needs. A class C with instances gets:
//
//	// its serializer, an object
//	object $serializer : GeneratedSerializer<C> {
//		override val descriptor: SerialDescriptor // the properties' names
//		override fun childSerializers(): Array<KSerializer<*>>
//		override fun serialize(encoder: Encoder, value: C)
//		override fun deserialize(decoder: Decoder): C
//	}
//	// which its companion object, declared if it has none, returns
//	companion object { fun serializer(): KSerializer<C> = $serializer }
//	// which serialize calls: a static method, internal in a final class
//	fun write$Self(self: C, output: CompositeEncoder, serialDesc: SerialDescriptor)
//	// and which deserialize calls with the properties it read, and a bit
//	// set in seen0 for each: it sets the properties' fields, the default
//	// values of those it didn't read, rather than call the primary
//	// constructor
//	constructor(seen0: Int, ..., serializationConstructorMarker: SerializationConstructorMarker?)
//
// The properties are the primary constructor's and the body's that have
// backing fields, but for those annotated @Transient, after those of the
// class's superclass if it is @Serializable too. Those without a default
// value or an initializer are required: a body's property that an init
// block or a constructor sets too, which the synthetic constructor sets
// to what was read before it runs the init blocks, which may set it
// again. A property's accessors of its own are called as the plugin's
// code calls them: write$Self reads it with its getter, and the synthetic
// constructor sets its field. A class without a primary constructor has
// only the body's. An abstract or sealed
// class has write$Self and the constructor, for its subclasses, and its
// companion's serializer() returns a PolymorphicSerializer, or a
// SealedClassSerializer of its subclasses. A sealed interface has only
// the companion's serializer(), which makes a new SealedClassSerializer
// each time. An enum's and an object's serializer() return serializers
// made when first asked for. A value class has only the $serializer and
// the companion's serializer(): its $serializer writes and reads its
// property inline.
//
// A generic class C<T, ...> gets a $serializer class rather than an
// object, whose constructor takes the type arguments' serializers,
// typeSerial0 and on, which it keeps in private fields and returns from
// typeParametersSerializers. The companion's serializer(typeSerial0, ...)
// makes one each time; an abstract or sealed class's takes them too, and
// passes those of the type parameters a subclass gives the class on to
// the subclass's serializer, a PolymorphicSerializer of Any for the
// others. write$Self takes them as well, and passes a superclass's
// write$Self the serializers of the type arguments the class gives it.
// The deserialization constructor, which has no $serializer object to
// ask, throws its missing-field exception with the class's static
// $cachedDescriptor.
//
// kc declares these as source, before the file is checked, and fills
// in the bodies that depend on the properties' types once those are
// known (serialBodies), as Kotlin that calls kotlinx.serialization's
// runtime as the plugin's code does. Codegen writes the synthetic
// constructor (syntax.Serial) and write$Self (FunDecl.SelfStatic).
//
// A property annotated @Serializable(with = S::class) is written with S,
// an object, or a new S each time, where kotlinc's plugin keeps one in the
// class's $childSerializers. A generic S's primary constructor takes the
// serializers of the property's type arguments, or takes none, and S is
// given the type arguments that make it a serializer of the type
// (withSerializerOf); for another constructor kc reports kotlinc's
// CUSTOM_SERIALIZER_PARAM_ILLEGAL_COUNT or _TYPE.
//
// A property @Contextual marks, or whose type a file's
// @UseContextualSerialization names, is written with a
// ContextualSerializer, which asks the format's module; one @Polymorphic
// marks with a PolymorphicSerializer; and one whose type a file's
// @UseSerializers names with that serializer, made as a property's
// @Serializable(with) is, generic too. A class of more than 32
// properties has a mask for each 32, seen0 and on.
//
// The annotations that formats read, @JsonNames or @ProtoNumber, are
// copied into the descriptors (serialinfo.go).
//
// A superclass from another module that the plugin gave a write$Self and
// a synthetic constructor is serialized as a superclass of the program's
// (seriallib.go). One annotated @Serializable but compiled without the
// plugin is unsupported, as kotlinc's backend fails on it too.
//
// A class annotated @Serializable(with = S::class) and
// @KeepGeneratedSerializer gets the members of a class annotated
// @Serializable, but its serializer() returns S, and an internal
// generatedSerializer() the plugin's serializer; a generic class's take
// its type arguments' serializers. A local class annotated
// @Serializable(with = S::class) gets its serializer() too.
//
// A local class gets the members of a class, which the plugin's code
// names by its simple name, and a serial name of the names of the
// functions and classes around it (serialLocals). Its members that need
// types are written while its enclosing code is checked
// (serialLocalBodies).
//
// A class that delegates an interface to an expression other than a val
// property keeps the delegate in a field, $$delegate_0, which the
// synthetic constructor sets last, from the properties' fields
// (codegen's serialCtor). A companion object annotated @Serializable is
// serialized as an object, but for a @Serializable class's, which is
// kotlinc's error. An annotation whose class is annotated
// @MetaSerializable stands for @Serializable (metaSerialAnnotation).
//
// The types kc knows no serializer for, and local classes that capture
// values or are in generic functions or classes are unsupported; kotlinc
// fails on those local classes too. Any, a star projection's Any?, a
// class that isn't serializable (serialNotFound), an inner class, and
// @Serializable on an interface that isn't sealed are kotlinc's errors.

// serialInfo is a class annotated @Serializable, to which the checker adds
// the plugin's members.
type serialInfo struct {
	cd   *syntax.ClassDecl
	fq   string // its qualified name
	name string // its serial name
	kind serialKind
	// writeSelf is its write$Self, and ser its $serializer object, for a
	// class with instances.
	writeSelf *syntax.FunDecl
	ser       *syntax.ClassDecl
	// lazy is a sealed class's companion's $cachedSerializer$delegate,
	// whose serializer has its subclasses'.
	lazy *syntax.PropDecl
	// serializer is a sealed interface's companion's serializer().
	serializer *syntax.FunDecl
	// poly is a generic abstract class's companion's serializer(), which
	// returns a PolymorphicSerializer.
	poly *syntax.FunDecl
	// entryNames are an enum's entries' serial names, as arguments: a
	// string, or null for those without @SerialName.
	entryNames []string
	// keep is set on a class annotated @KeepGeneratedSerializer.
	keep bool
	// local is set on a local class, whose members serialFill writes when
	// the class is checked, with the code it is in.
	local bool
	// defaults are copies of the Props' default values, nil for those
	// without one, which write$Self compares the properties with.
	defaults []syntax.Expr
	// encode is each of the Props' @EncodeDefault mode.
	encode []encodeMode
	// tparams are the names of a generic class's type parameters. Its
	// serializer is made of their serializers, typeSerial0 and on, which
	// its $serializer keeps, write$Self takes and the companion's
	// serializer takes.
	tparams []string
	// cached is the init block of a generic class's companion that sets
	// $cachedDescriptor, the descriptor that the synthetic constructor
	// reports missing properties with, as the class has no $serializer
	// object to ask.
	cached *syntax.InitBlock
}

// typeArgs returns the class's type parameters as type arguments, <T, U>,
// or "" if it has none.
func (in *serialInfo) typeArgs() string {
	if len(in.tparams) == 0 {
		return ""
	}
	return "<" + strings.Join(in.tparams, ", ") + ">"
}

// starType returns the class's type with star projections for its type
// arguments, C<*, *>, or its name if it has none.
func (in *serialInfo) starType() string {
	if len(in.tparams) == 0 {
		return in.fq
	}
	return in.fq + "<" + strings.TrimSuffix(strings.Repeat("*, ", len(in.tparams)), ", ") + ">"
}

// typeSerialParams returns the parameters of the serializers of type
// parameters tps: typeSerial0: KSerializer<T>, and on.
func typeSerialParams(tps []string) string {
	ps := make([]string, len(tps))
	for i, tp := range tps {
		ps[i] = fmt.Sprintf("typeSerial%d: kotlinx.serialization.KSerializer<%s>", i, tp)
	}
	return strings.Join(ps, ", ")
}

// typeSerialArgs returns the arguments typeSerial0, and on, of n
// serializers of type parameters.
func typeSerialArgs(n int) string {
	as := make([]string, n)
	for i := range as {
		as[i] = fmt.Sprintf("typeSerial%d", i)
	}
	return strings.Join(as, ", ")
}

// serializerFun returns the head of the function of the class's companion,
// or of the object, that returns the plugin's serializer: serializer(), or,
// for a class annotated @KeepGeneratedSerializer, whose serializer()
// returns the one it names, an internal generatedSerializer(), as kotlinc's.
func (in *serialInfo) serializerFun() string {
	if in.keep {
		return "internal fun generatedSerializer()"
	}
	return "fun serializer()"
}

// serializerHead returns the head of the companion's serializer() of the
// class, which for a generic class takes its type parameters'
// serializers, as the plugin's: fun <T> serializer(typeSerial0:
// KSerializer<T>): KSerializer<C<T>>; for a generic class annotated
// @KeepGeneratedSerializer, an internal generatedSerializer(typeSerial0).
func (in *serialInfo) serializerHead() string {
	if len(in.tparams) == 0 {
		return fmt.Sprintf("fun serializer(): kotlinx.serialization.KSerializer<%s>", in.fq)
	}
	head := "fun"
	name := "serializer"
	if in.keep {
		head, name = "internal fun", "generatedSerializer"
	}
	return fmt.Sprintf("%s %s %s(%s): kotlinx.serialization.KSerializer<%s%s>",
		head, in.typeArgs(), name, typeSerialParams(in.tparams), in.fq, in.typeArgs())
}

// copyTypeParams gives a declaration that kc parsed for the plugin, whose
// type parameters are named as class cd's, cd's type parameters, without
// their variance and, as the plugin's, their bounds.
func copyTypeParams(cd *syntax.ClassDecl, tps []*syntax.TypeParam) {
	for i, tp := range cloneTree(cd.TypeParams) {
		tp.Variance = types.Inv
		tp.Bounds, tp.DeclBound, tp.WhereBound = nil, false, false
		tp.P = tps[i].P
		tps[i] = tp
	}
}

// encodeMode is when write$Self writes a property that has a default
// value, as its @EncodeDefault says.
type encodeMode uint8

const (
	encodeIfFormat encodeMode = iota // if it isn't the default, or the format asks to
	encodeAlways                     // @EncodeDefault, or @EncodeDefault(ALWAYS)
	encodeNever                      // @EncodeDefault(NEVER): if it isn't the default
)

type serialKind uint8

const (
	serialPlain     serialKind = iota // a class with instances, which has a $serializer
	serialAbstract                    // serialized with a PolymorphicSerializer
	serialSealed                      // serialized with a SealedClassSerializer
	serialInterface                   // a sealed interface's, made each time
	serialEnum
	serialObject
	serialValue // a value class, whose $serializer writes its value inline
)

// serialization declares the plugin's members of the file's classes
// annotated @Serializable, if kc compiles with the plugin.
func (c *Checker) serialization() {
	if !c.u.serialization {
		return
	}
	prefix := ""
	if c.file.Package != "" {
		prefix = c.file.Package + "."
	}
	seen := map[*syntax.ClassDecl]bool{}
	var visit func(decls []syntax.Decl, outer string, parent *syntax.ClassDecl)
	visit = func(decls []syntax.Decl, outer string, parent *syntax.ClassDecl) {
		for _, d := range decls {
			cd, ok := d.(*syntax.ClassDecl)
			if !ok {
				continue
			}
			seen[cd] = true
			name := outer + cd.Name
			visit(cd.Members, name+".", cd)
			keep := c.findSerial(cd.Annotations, "KeepGeneratedSerializer")
			switch {
			case c.serialInner(cd, cd.Annotations):
			case keep != nil && (customSerializer(cd) == nil || c.serialAnnotated(cd.Annotations)):
				c.errorf(keep.P, "KEEP_SERIALIZER_ANNOTATION_USELESS", "@KeepGeneratedSerializer annotation has no effect, it is only allowed on classes marked with @Serializable(CustomSerializer::class).")
			case keep != nil:
				if c.keepSerializer(cd, cd.Annotations) {
					c.serialClass(cd, name, true)
				}
			case cd.Companion && c.serialAnnotated(cd.Annotations) && (c.serialAnnotated(parent.Annotations) || customSerializer(parent) != nil):
				// A companion is serialized as an object, whose
				// serializer() would be its class's.
				c.errorf(c.serializableAnnotation(cd.Annotations).P, "COMPANION_OBJECT_IS_SERIALIZABLE_INSIDE_SERIALIZABLE_CLASS",
					"this class is a companion object for a @Serializable class %s. Companion objects of serializable classes cannot be serializable with other serializers, because this may lead to runtime errors and incorrect results. The only case where this is allowed is when both class %[1]s and its companion have the same serializer specified in the @Serializable(with = ...) annotation. See https://youtrack.jetbrains.com/issue/KT-70110 for details.", parent.Name)
			case c.serialAnnotated(cd.Annotations):
				c.serialClass(cd, name, false)
			}
		}
	}
	visit(c.file.Decls, prefix, nil)
	c.serialLocals(prefix)
}

// serialLocals declares the plugin's members of the file's local classes
// annotated @Serializable, as of the classes nested in the file's: a local
// class gets a companion object and a $serializer too. Its serial name is
// its qualified name as kotlinc's plugin names it: of the declarations it
// is in, the functions' and properties' names, <init> for a constructor,
// <get-x> and <set-x> for an accessor and <anonymous> for a lambda, as
// pkg.f.<anonymous>.L. kotlinc reports a class in an object expression.
func (c *Checker) serialLocals(prefix string) {
	join := func(path, name string) string {
		if path == "" {
			return name
		}
		return path + "." + name
	}
	var code func(n any, path string, anon bool)
	var class func(cd *syntax.ClassDecl, path string, anon bool)
	fun := func(fd *syntax.FunDecl, path string, anon bool) {
		if fd == nil || fd.Generated {
			return
		}
		for _, p := range fd.Params {
			code(p.Default, path, anon)
		}
		code(fd.Body, path, anon)
		code(fd.ExprBody, path, anon)
	}
	prop := func(pd *syntax.PropDecl, path string, anon bool) {
		if pd.Generated {
			return
		}
		name := pd.Name
		if pd.DelegateOf != nil {
			name = pd.DelegateOf.Name // x$delegate, x's delegate
		}
		code(pd.Init, join(path, name), anon)
		fun(pd.Getter, join(path, "<get-"+name+">"), anon)
		fun(pd.Setter, join(path, "<set-"+name+">"), anon)
	}
	code = func(n any, path string, anon bool) {
		if n == nil || reflect.ValueOf(n).IsNil() {
			return
		}
		syntax.Inspect(n, func(m any) bool {
			switch m := m.(type) {
			case *syntax.Lambda:
				if m.Ref == nil {
					code(m.Body, join(path, "<anonymous>"), anon)
					return false
				}
			case *syntax.LocalFun:
				fun(m.Decl, join(path, m.Decl.Name), anon)
				return false
			case *syntax.LocalClass:
				c.serialLocal(m, path, anon)
				class(m.Decl, join(path, m.Decl.Name), anon)
				return false
			case *syntax.ObjectExpr:
				// syntax.Inspect doesn't enter its members.
				if m.Decl != nil {
					class(m.Decl, join(path, "<no name provided>"), true)
				}
			}
			return true
		})
	}
	class = func(cd *syntax.ClassDecl, path string, anon bool) {
		if cd == nil || cd.Generated || cd.Synthetic {
			return
		}
		for _, p := range cd.CtorParams {
			code(p.Default, join(path, "<init>"), anon)
		}
		for _, st := range cd.Supers {
			code(st.Call, join(path, "<init>"), anon)
			code(st.Delegate, path, anon)
		}
		for _, e := range cd.Entries {
			code(e.Call, join(path, "<init>"), anon)
			class(e.Body, join(path, e.Name), true)
		}
		for _, m := range cd.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				fun(m, join(path, m.Name), anon)
			case *syntax.PropDecl:
				prop(m, path, anon)
			case *syntax.InitBlock:
				code(m.Body, path, anon)
			case *syntax.SecondaryCtor:
				if m.Serial == nil {
					for _, p := range m.Params {
						code(p.Default, join(path, "<init>"), anon)
					}
					code(m.Delegation, join(path, "<init>"), anon)
					code(m.Body, join(path, "<init>"), anon)
				}
			case *syntax.ClassDecl:
				class(m, join(path, m.Name), anon)
			}
		}
	}
	for _, d := range c.file.Decls {
		switch d := d.(type) {
		case *syntax.FunDecl:
			fun(d, prefix+d.Name, false)
		case *syntax.PropDecl:
			prop(d, strings.TrimSuffix(prefix, "."), false)
		case *syntax.ClassDecl:
			class(d, prefix+d.Name, false)
		}
	}
}

// serialLocal declares the plugin's members of local class lc, declared in
// the code of declaration path, in an object expression if anon is set, if
// it is annotated @Serializable. Its inner classes are reported, as
// kotlinc reports them (serialInner).
func (c *Checker) serialLocal(lc *syntax.LocalClass, path string, anon bool) {
	cd := lc.Decl
	as := slices.Concat(lc.Annotations, cd.Annotations)
	var nested func(cd *syntax.ClassDecl)
	nested = func(cd *syntax.ClassDecl) {
		for _, m := range cd.Members {
			m, ok := m.(*syntax.ClassDecl)
			if !ok || m.Generated || m.Synthetic {
				continue
			}
			if m.Inner {
				// The only classes Kotlin allows in a local class.
				c.serialInner(m, m.Annotations)
				nested(m)
			} else if c.serialAnnotated(m.Annotations) {
				c.unsupported(m.P, "serialization", "@Serializable classes nested in local classes are not supported")
			}
		}
	}
	nested(cd)
	with := withSerializer(as)
	if !c.serialAnnotated(as) && with == nil {
		return
	}
	if anon {
		c.errorf(c.serializableAnnotation(as).P, "ANONYMOUS_OBJECTS_NOT_SUPPORTED", "anonymous objects and classes contained in them are not serializable.")
		return
	}
	if c.localSerialAnnos == nil {
		c.localSerialAnnos = map[*syntax.ClassDecl][]syntax.Annotation{}
	}
	c.localSerialAnnos[cd] = as
	if a := c.findSerial(as, "KeepGeneratedSerializer"); a != nil && (with == nil || c.serialAnnotated(as)) {
		c.errorf(a.P, "KEEP_SERIALIZER_ANNOTATION_USELESS", "@KeepGeneratedSerializer annotation has no effect, it is only allowed on classes marked with @Serializable(CustomSerializer::class).")
		return
	}
	keep := false
	if with != nil {
		// The serializer() that returns S, which the plugin's code names
		// the class in by its simple name, as a class's of the file
		// (serializableWith).
		if cd.Interface || cd.Annotation || cd.Inner {
			return
		}
		c.addSerializerFun(cd, cd.Name, with)
		if keep = c.keepSerializer(cd, as); !keep {
			return
		}
	}
	c.serialClass(cd, strings.TrimPrefix(path+"."+cd.Name, "."), keep)
}

// keepSerializer reports whether class cd, whose annotations are as and
// which is annotated @Serializable(with = S::class), is annotated
// @KeepGeneratedSerializer too, where the plugin keeps its serializer:
// kotlinc reports it on an abstract or sealed class.
func (c *Checker) keepSerializer(cd *syntax.ClassDecl, as []syntax.Annotation) bool {
	keep := c.findSerial(as, "KeepGeneratedSerializer")
	if keep == nil {
		return false
	}
	if cd.Abstract || cd.Sealed || cd.Interface || c.findSerial(as, "Polymorphic") != nil {
		c.errorf(keep.P, "KEEP_SERIALIZER_ANNOTATION_ON_POLYMORPHIC", "@KeepGeneratedSerializer annotation is not applicable for abstract or sealed classes and interfaces.")
		return false
	}
	return true
}

// serialInner reports inner class cd, whose annotations are as, if one of
// them makes it serializable: @Serializable, with a serializer of its own
// too, or one that is @MetaSerializable. kotlinc's plugin reports it as
// INNER_CLASSES_NOT_SUPPORTED, as the serializer couldn't make one
// without an outer instance. It reports whether it reported cd.
func (c *Checker) serialInner(cd *syntax.ClassDecl, as []syntax.Annotation) bool {
	if !cd.Inner {
		return false
	}
	a := c.serializableAnnotation(as)
	if a == nil {
		return false
	}
	c.errorf(a.P, "INNER_CLASSES_NOT_SUPPORTED", "inner serializable classes (with a reference to outer this) are not supported. Remove the @Serializable annotation or the 'inner' keyword.")
	return true
}

// serialClassAnnotations returns the annotations of class cd: a local
// class's are those written before it too, which the class doesn't have.
func (c *Checker) serialClassAnnotations(cd *syntax.ClassDecl) []syntax.Annotation {
	if as, ok := c.localSerialAnnos[cd]; ok {
		return as
	}
	return cd.Annotations
}

// serialAnnotated reports whether annotations as, a class's, have
// @Serializable, without a serializer of its own (serializableWith
// declares those), or else an annotation that is @MetaSerializable, which
// stands for @Serializable.
func (c *Checker) serialAnnotated(as []syntax.Annotation) bool {
	for _, a := range as {
		if a.Target == "" && c.serialAnno(a, "Serializable") {
			return len(a.Args) == 0
		}
	}
	return c.metaSerialAnnotation(as) != nil
}

// serializableAnnotation returns the annotation among as, a class's, that
// makes it serializable: @Serializable, or else one that is
// @MetaSerializable; or nil.
func (c *Checker) serializableAnnotation(as []syntax.Annotation) *syntax.Annotation {
	if a := c.findSerial(as, "Serializable"); a != nil {
		return a
	}
	return c.metaSerialAnnotation(as)
}

// metaSerializable returns the qualified names of the program's annotation
// classes annotated @MetaSerializable, which stand for @Serializable on the
// classes they annotate. It reads the syntax, as the files declare their
// classes before any annotation resolves. As kotlinc, it reports one
// nested in a class.
func metaSerializable(checkers []*Checker) map[string]bool {
	metas := map[string]bool{}
	for _, c := range checkers {
		var visit func(decls []syntax.Decl, outer string, nested bool)
		visit = func(decls []syntax.Decl, outer string, nested bool) {
			for _, d := range decls {
				cd, ok := d.(*syntax.ClassDecl)
				if !ok {
					continue
				}
				if a := c.findSerial(cd.Annotations, "MetaSerializable"); a != nil && cd.Annotation {
					if nested {
						c.errorf(a.P, "META_SERIALIZABLE_NOT_APPLICABLE", "@MetaSerializable annotation can be used only on top-level annotation classes.")
					} else {
						metas[outer+cd.Name] = true
					}
				}
				visit(cd.Members, outer+cd.Name+".", true)
			}
		}
		prefix := ""
		if c.file.Package != "" {
			prefix = c.file.Package + "."
		}
		visit(c.file.Decls, prefix, false)
	}
	return metas
}

// metaSerialAnnotation returns the annotation among as, a class's, whose
// class is annotated @MetaSerializable, the program's or the class path's,
// or nil. As the plugin's backend, only an annotation class annotated
// @MetaSerializable itself counts, not one annotated with such an
// annotation. Its name resolves through the file's explicit imports, as
// written, in the file's package or through its star imports.
func (c *Checker) metaSerialAnnotation(as []syntax.Annotation) *syntax.Annotation {
	for i := range as {
		a := &as[i]
		if a.Target != "" || a.Name == "" {
			continue
		}
		first, _, _ := strings.Cut(a.Name, ".")
		var names []string
		for _, imp := range c.file.Imports {
			alias := imp.Alias
			if alias == "" {
				alias = imp.Path[strings.LastIndexByte(imp.Path, '.')+1:]
			}
			if !imp.Star && alias == first {
				names = append(names, imp.Path+a.Name[len(first):])
			}
		}
		names = append(names, a.Name)
		if c.file.Package != "" {
			names = append(names, c.file.Package+"."+a.Name)
		}
		for _, imp := range c.file.Imports {
			if imp.Star {
				names = append(names, imp.Path+"."+a.Name)
			}
		}
		for _, name := range names {
			if c.isMetaSerializable(name) {
				return a
			}
		}
	}
	return nil
}

// isMetaSerializable reports whether the class of qualified name name is an
// annotation class annotated @MetaSerializable: one of the program's,
// metaSerializable's, or of the class path.
func (c *Checker) isMetaSerializable(name string) bool {
	if c.u.metaSerial[name] {
		return true
	}
	if strings.HasPrefix(name, "kotlin.") || strings.HasPrefix(name, "java.") || strings.HasPrefix(name, "kotlinx.serialization.") {
		return false
	}
	cls := c.u.ext.class(strings.ReplaceAll(name, ".", "/"))
	return cls != nil && hasAnnotationClass(cls, "kotlinx/serialization/MetaSerializable")
}

// serialAnno reports whether annotation a is kotlinx.serialization's
// annotation name, as the file names it.
func (c *Checker) serialAnno(a syntax.Annotation, name string) bool {
	return c.pluginAnno(a, "kotlinx.serialization", name)
}

// pluginAnno reports whether annotation a is the annotation name of
// package pkg, as the file names it.
func (c *Checker) pluginAnno(a syntax.Annotation, pkg, name string) bool {
	if a.Name == pkg+"."+name {
		return true
	}
	if a.Name != name {
		return false
	}
	if c.file.Package == pkg {
		return true
	}
	for _, imp := range c.file.Imports {
		if imp.Star && imp.Path == pkg || !imp.Star && imp.Path == pkg+"."+name && imp.Alias == "" {
			return true
		}
	}
	return false
}

// findSerial returns the annotation of a declaration that is
// kotlinx.serialization's annotation name, or nil.
func (c *Checker) findSerial(as []syntax.Annotation, name string) *syntax.Annotation {
	for i := range as {
		if as[i].Target == "" && c.serialAnno(as[i], name) {
			return &as[i]
		}
	}
	return nil
}

// serialName returns the serial name of a declaration named name: its
// @SerialName, or the name.
func (c *Checker) serialName(as []syntax.Annotation, name string) string {
	if a := c.findSerial(as, "SerialName"); a != nil {
		if s, ok := a.Str("value"); ok {
			return s
		}
	}
	return name
}

// serialHasField reports whether a property declared in a class's body
// has a backing field, as the plugin serializes those: as
// types.VarSym.HasField has it, which the checker only knows once bodies
// are checked, read from the declaration: one of its accessors is a
// default one, or uses field. A delegated property's field is its
// delegate's, x$delegate, which isn't serialized.
func serialHasField(pd *syntax.PropDecl) bool {
	if pd.Abstract || pd.DelegateOf != nil || pd.Field != nil || pd.Recv != nil || pd.Const {
		return false
	}
	if pd.Init != nil || pd.BackingField != nil || pd.Getter == nil || pd.Mutable && pd.Setter == nil {
		return true
	}
	uses := false
	for _, f := range []*syntax.FunDecl{pd.Getter, pd.Setter} {
		if f == nil {
			continue
		}
		visit := func(n any) bool {
			if id, ok := n.(*syntax.Ident); ok && id.Name == "field" {
				uses = true
			}
			return !uses
		}
		if f.Body != nil {
			syntax.Inspect(f.Body, visit)
		}
		if f.ExprBody != nil {
			syntax.Inspect(f.ExprBody, visit)
		}
	}
	return uses
}

// serialClass declares the plugin's members of class cd annotated
// @Serializable, whose qualified name is fq. If keep is set, the class is
// annotated @Serializable(with = S::class) and @KeepGeneratedSerializer:
// its serializer() returns an S, and its generatedSerializer() the
// serializer the plugin makes, as it would for the class without S.
func (c *Checker) serialClass(cd *syntax.ClassDecl, fq string, keep bool) {
	annos := c.serialClassAnnotations(cd)
	switch {
	case cd.Annotation:
		c.errorf(cd.P, "", "annotation classes can't be @Serializable")
		return
	case cd.Interface && !cd.Sealed:
		// Polymorphic without it, as kotlinc's plugin reports.
		p := cd.P
		if a := c.serializableAnnotation(annos); a != nil {
			p = a.P
		}
		c.errorf(p, "SERIALIZABLE_ANNOTATION_IGNORED", "the @Serializable annotation without arguments can be used only on sealed interfaces. Non-sealed interfaces are polymorphically serializable by default.")
		return
	case c.serialInner(cd, annos):
		return
	}
	name := c.serialName(annos, fq)
	// The plugin's code names the class by its qualified name, a local
	// class by its name, which only its code and the code after it see.
	if cd.Local {
		fq = cd.Name
	}
	in := &serialInfo{cd: cd, fq: fq, name: name, keep: keep, local: cd.Local}
	for _, tp := range cd.TypeParams {
		in.tparams = append(in.tparams, tp.Name)
	}
	switch {
	case cd.Interface:
		// serialBodies writes the subclasses' serializers.
		in.kind = serialInterface
		members := c.serialCompanion(cd, in.serializerHead()+" { throw java.lang.IllegalStateException() }\n")
		if members != nil {
			in.serializer = members[0].(*syntax.FunDecl)
			in.serializer.Plugin = true
			copyTypeParams(cd, in.serializer.TypeParams)
			c.u.serialInterfaces[cd] = true
			c.serials = append(c.serials, in)
		}
		return
	case cd.Enum:
		in.kind = serialEnum
		c.serialEnum(in, name)
		c.serials = append(c.serials, in) // for the annotations formats read
		return
	case cd.Object:
		in.kind = serialObject
		c.serialLazy(in, cd, fmt.Sprintf("kotlinx.serialization.internal.ObjectSerializer(%q, %s)", name, fq))
		c.serials = append(c.serials, in)
		return
	case cd.Value:
		in.kind = serialValue
		c.serialValueClass(in)
		return
	case cd.Sealed:
		in.kind = serialSealed
	case cd.Abstract:
		in.kind = serialAbstract
	}
	serial := &syntax.Serial{Name: name}
	for _, cp := range cd.CtorParams {
		if !cp.IsProp {
			c.errorf(cp.P, "PRIMARY_CONSTRUCTOR_PARAMETER_IS_NOT_A_PROPERTY", "this class is not serializable automatically because it has primary constructor parameters that are not properties")
			return
		}
		if c.findSerial(cp.Modifiers.Annotations, "Transient") != nil {
			if cp.Default == nil {
				c.errorf(cp.P, "TRANSIENT_MISSING_INITIALIZER", "this property is marked as @Transient and therefore must have an initializing expression")
				return
			}
			continue
		}
		serial.Props = append(serial.Props, &syntax.SerialProp{Name: c.serialName(cp.Modifiers.Annotations, cp.Name), Param: cp,
			Optional: cp.Default != nil && c.findSerial(cp.Modifiers.Annotations, "Required") == nil})
	}
	for _, m := range cd.Members {
		pd, ok := m.(*syntax.PropDecl)
		if !ok {
			continue
		}
		transient := c.findSerial(pd.Annotations, "Transient") != nil
		switch {
		case !serialHasField(pd):
			// A delegate's field, set always, and properties without
			// fields of their own.
		case transient:
			if pd.Init == nil && !pd.Lateinit {
				c.errorf(pd.P, "TRANSIENT_MISSING_INITIALIZER", "this property is marked as @Transient and therefore must have an initializing expression")
				return
			}
		case pd.Init == nil:
			// Required, as it has no initializer to fall back on: a
			// lateinit property, or one an init block or a constructor
			// sets.
			serial.Props = append(serial.Props, &syntax.SerialProp{Name: c.serialName(pd.Annotations, pd.Name), Prop: pd})
		default:
			// Its accessors, if it has its own, are called as the
			// plugin's code calls them: write$Self reads it with its
			// getter, and the synthetic constructor sets its field.
			serial.Props = append(serial.Props, &syntax.SerialProp{Name: c.serialName(pd.Annotations, pd.Name), Prop: pd,
				Optional: c.findSerial(pd.Annotations, "Required") == nil})
		}
	}
	for _, p := range serial.Props {
		var x syntax.Expr
		if p.Optional {
			x = cloneTree(p.Default())
		}
		in.defaults = append(in.defaults, x)
		in.encode = append(in.encode, c.encodeDefault(p.Annotations()))
	}

	// write$Self, internal in a final class, and the $serializer.
	var src strings.Builder
	vis := ""
	if !cd.Open && !cd.Abstract && !cd.Sealed {
		vis = "internal "
	}
	typeSerials := ""
	if len(in.tparams) > 0 {
		typeSerials = ", " + typeSerialParams(in.tparams)
	}
	fmt.Fprintf(&src, "%sfun `write$Self`(output: kotlinx.serialization.encoding.CompositeEncoder, serialDesc: kotlinx.serialization.descriptors.SerialDescriptor%s) {}\n", vis, typeSerials)
	if in.kind == serialPlain {
		args := ""
		if len(in.tparams) > 0 {
			args = ", " + typeSerialArgs(len(in.tparams))
		}
		serialize := "val `$d` = descriptor\n" +
			"val `$c` = encoder.beginStructure(`$d`)\n" +
			"value.`write$Self`(`$c`, `$d`" + args + ")\n" +
			"`$c`.endStructure(`$d`)\n"
		if len(in.tparams) > 0 {
			src.WriteString(genericSerializerSrc(fq, in.tparams, serialize))
		} else {
			src.WriteString(serializerObjectSrc(fq, serialize))
		}
	}
	members, err := parseMembers(c.file.Path, cd.P, src.String())
	if err != nil {
		c.errorf(cd.P, "", "serialization: %v", err)
		return
	}
	in.writeSelf = members[0].(*syntax.FunDecl)
	in.writeSelf.Plugin, in.writeSelf.SelfStatic = true, true
	if in.kind == serialPlain {
		in.ser = members[1].(*syntax.ClassDecl)
		in.ser.Synthetic = true
		if len(in.tparams) > 0 {
			copyTypeParams(cd, in.ser.TypeParams)
		}
		for _, m := range in.ser.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				m.Plugin = true
			case *syntax.PropDecl:
				// typeSerial0 and on, which metadata doesn't list.
				m.Plugin = strings.HasPrefix(m.Name, "typeSerial")
			}
		}
	}
	serial.Ctor = &syntax.SecondaryCtor{P: cd.P, Serial: serial}
	cd.Members = append(cd.Members, members...)
	cd.Members = append(cd.Members, serial.Ctor)
	cd.Serial = serial
	c.serials = append(c.serials, in)

	if len(in.tparams) > 0 {
		c.genericCompanion(in)
		return
	}
	switch in.kind {
	case serialPlain:
		c.serialCompanion(cd, fmt.Sprintf("%s: kotlinx.serialization.KSerializer<%[2]s> = %[2]s.`$serializer`\n", in.serializerFun(), fq))
	case serialAbstract:
		c.serialLazy(in, nil, fmt.Sprintf("kotlinx.serialization.PolymorphicSerializer(%s::class)", fq))
	case serialSealed:
		// serialBodies writes the subclasses' serializers.
		c.serialLazy(in, nil, "throw java.lang.IllegalStateException()")
	}
}

// genericCompanion declares the members of a generic class's companion:
// its serializer(typeSerial0, ...), which makes a new serializer each
// time, of the type parameters' serializers, and, for a class with a
// $serializer, $cachedDescriptor, which serialFill gives its elements.
func (c *Checker) genericCompanion(in *serialInfo) {
	var src strings.Builder
	switch in.kind {
	case serialValue:
		// Without the synthetic constructor, which the descriptor is for.
		fmt.Fprintf(&src, "%s = %s.`$serializer`(%s)\n", in.serializerHead(), in.fq, typeSerialArgs(len(in.tparams)))
	case serialPlain:
		fmt.Fprintf(&src, "%s = %s.`$serializer`(%s)\n", in.serializerHead(), in.fq, typeSerialArgs(len(in.tparams)))
		src.WriteString("private val `$cachedDescriptor`: kotlinx.serialization.descriptors.SerialDescriptor\n" +
			"init { `$cachedDescriptor` = kotlinx.serialization.internal.PluginGeneratedSerialDescriptor(\"\", null, 0) }\n")
	case serialAbstract:
		fmt.Fprintf(&src, "%s = kotlinx.serialization.PolymorphicSerializer(%s::class) as kotlinx.serialization.KSerializer<%[2]s%s>\n", in.serializerHead(), in.fq, in.typeArgs())
	case serialSealed:
		// sealedSerializer writes the subclasses' serializers.
		fmt.Fprintf(&src, "%s { throw java.lang.IllegalStateException() }\n", in.serializerHead())
	}
	members := c.serialCompanion(in.cd, src.String())
	if members == nil {
		return
	}
	f := members[0].(*syntax.FunDecl)
	copyTypeParams(in.cd, f.TypeParams)
	f.Plugin = true
	switch in.kind {
	case serialSealed:
		in.serializer = f
	case serialAbstract:
		in.poly = f
	}
	if in.kind == serialPlain {
		members[1].(*syntax.PropDecl).Plugin = true
		in.cached = members[2].(*syntax.InitBlock)
		in.cached.Plugin = true
	}
}

// genericSerializerSrc returns the source of the $serializer class of
// generic class fq, whose type parameters are tps, as serializerObjectSrc
// for a class without: it keeps its type parameters' serializers,
// typeSerial0 and on, which its public constructor takes and sets after
// it calls its private one, which makes the descriptor, as the plugin's.
// The checker doesn't require the plugin's properties to be initialized.
func genericSerializerSrc(fq string, tps []string, serialize string) string {
	typ := fq + "<" + strings.Join(tps, ", ") + ">"
	var b strings.Builder
	fmt.Fprintf(&b, "@kotlin.Deprecated(message = \"This synthesized declaration should not be used directly\", level = kotlin.DeprecationLevel.HIDDEN)\n"+
		"class `$serializer`<%s> : kotlinx.serialization.internal.GeneratedSerializer<%s> {\n"+
		"final override val descriptor: kotlinx.serialization.descriptors.SerialDescriptor\n"+
		"init { descriptor = kotlinx.serialization.internal.PluginGeneratedSerialDescriptor(\"\", this, 0) }\n"+
		"private constructor()\n",
		strings.Join(tps, ", "), typ)
	for i, tp := range tps {
		fmt.Fprintf(&b, "private val typeSerial%d: kotlinx.serialization.KSerializer<%s>\n", i, tp)
	}
	fmt.Fprintf(&b, "constructor(%s) : this() {\n", typeSerialParams(tps))
	for i := range tps {
		fmt.Fprintf(&b, "this.typeSerial%[1]d = typeSerial%[1]d\n", i)
	}
	b.WriteString("}\n")
	args := typeSerialArgs(len(tps))
	fmt.Fprintf(&b, "final override fun childSerializers(): Array<kotlinx.serialization.KSerializer<*>> = arrayOf<kotlinx.serialization.KSerializer<*>>()\n"+
		"final override fun typeParametersSerializers(): Array<kotlinx.serialization.KSerializer<*>> = arrayOf<kotlinx.serialization.KSerializer<*>>(%[3]s)\n"+
		"final override fun serialize(encoder: kotlinx.serialization.encoding.Encoder, value: %[1]s) {\n%[2]s}\n"+
		"final override fun deserialize(decoder: kotlinx.serialization.encoding.Decoder): %[1]s { throw java.lang.IllegalStateException() }\n"+
		"}\n", typ, serialize, args)
	return b.String()
}

// serializerObjectSrc returns the source of the $serializer object of
// class fq, whose serialize has the statements serialize. serialFill
// writes its other bodies.
func serializerObjectSrc(fq, serialize string) string {
	return fmt.Sprintf("@kotlin.Deprecated(message = \"This synthesized declaration should not be used directly\", level = kotlin.DeprecationLevel.HIDDEN)\n"+
		"object `$serializer` : kotlinx.serialization.internal.GeneratedSerializer<%[1]s> {\n"+
		"final override val descriptor: kotlinx.serialization.descriptors.SerialDescriptor\n"+
		"init { descriptor = kotlinx.serialization.internal.PluginGeneratedSerialDescriptor(\"\", this, 0) }\n"+
		"final override fun childSerializers(): Array<kotlinx.serialization.KSerializer<*>> = arrayOf<kotlinx.serialization.KSerializer<*>>()\n"+
		"final override fun serialize(encoder: kotlinx.serialization.encoding.Encoder, value: %[1]s) {\n%[2]s}\n"+
		"final override fun deserialize(decoder: kotlinx.serialization.encoding.Decoder): %[1]s { throw java.lang.IllegalStateException() }\n"+
		"}\n", fq, serialize)
}

// serialValueClass declares the $serializer of a value class, and its
// companion's serializer(), which returns it. The serializer writes the
// value class's property inline, as the format writes it alone, unless the
// format writes the value class otherwise.
func (c *Checker) serialValueClass(in *serialInfo) {
	cd := in.cd
	if len(cd.CtorParams) != 1 || !cd.CtorParams[0].IsProp {
		return // an error the checker reports
	}
	cp := cd.CtorParams[0]
	a := c.findSerial(cp.Modifiers.Annotations, "Contextual")
	if a == nil {
		a = c.findSerial(cp.Modifiers.Annotations, "Polymorphic")
	}
	if a != nil {
		c.unsupported(a.P, "serialization", "@%s is not supported", a.Name)
		return
	}
	// A generic value class's $serializer is a class, as a generic class's,
	// made of its type arguments' serializers.
	src := serializerObjectSrc(in.fq, "")
	if len(in.tparams) > 0 {
		src = genericSerializerSrc(in.fq, in.tparams, "")
	}
	members, err := parseMembers(c.file.Path, cd.P, src)
	if err != nil {
		c.errorf(cd.P, "", "serialization: %v", err)
		return
	}
	in.ser = members[0].(*syntax.ClassDecl)
	in.ser.Synthetic = true
	if len(in.tparams) > 0 {
		copyTypeParams(cd, in.ser.TypeParams)
		for _, m := range in.ser.Members {
			switch m := m.(type) {
			case *syntax.FunDecl:
				m.Plugin = true
			case *syntax.PropDecl:
				m.Plugin = strings.HasPrefix(m.Name, "typeSerial")
			}
		}
	}
	cd.Members = append(cd.Members, members...)
	cd.Serial = &syntax.Serial{Name: in.name, Props: []*syntax.SerialProp{{Name: c.serialName(cp.Modifiers.Annotations, cp.Name), Param: cp,
		Optional: cp.Default != nil && c.findSerial(cp.Modifiers.Annotations, "Required") == nil}}}
	c.serials = append(c.serials, in)
	if len(in.tparams) > 0 {
		c.genericCompanion(in)
		return
	}
	c.serialCompanion(cd, fmt.Sprintf("%s: kotlinx.serialization.KSerializer<%[2]s> = %[2]s.`$serializer`\n", in.serializerFun(), in.fq))
}

// valueSerializerBodies writes the members of a value class's $serializer
// that depend on the type of its property: they write and read it with
// the encoder and decoder of the value class's descriptor, which the
// format returns.
func (c *Checker) valueSerializerBodies(in *serialInfo) {
	cd := in.cd
	p := cd.Serial.Props[0]
	t := p.Sym().Type
	// A generic value class's type parameters' serializers are its
	// $serializer's, typeSerial0 and on.
	scope := typeSerialScope(cd.Sym.TypeParams)
	c.serialMissing = nil
	ser, ok := c.propSerializer(p.Annotations(), p.Param.P, true, t, scope, c.serialFile, p.TypeRef())
	if !ok {
		return
	}
	custom := ser != ""
	if !custom {
		// The serializer of the type as written, which a typealias's
		// @Serializable(with) may name.
		ser = c.serialSerializerAt(t.NonNull(), scope, c.serialFile, p.TypeRef(), nil)
		custom = serialPrimitives[t.K] != "" && ser != "" && ser != c.serialSerializerIn(t.NonNull(), scope)
	}
	if ser == "" {
		c.noSerializer(p.Param.P, t, p.TypeRef(), nil)
		return
	}
	initBody := c.serialParse(cd, fmt.Sprintf("fun f() {\n"+
		"val `$d` = kotlinx.serialization.internal.InlineClassDescriptor(%q, this)\n"+
		"`$d`.addElement(%q, %t)\n"+
		"%s"+
		"descriptor = `$d`\n}\n", cd.Serial.Name, p.Name, p.Optional, serialInfoPushes(c.propSerialInfo(p.Annotations(), cd.Sym), c.classSerialInfo(cd))))
	children := c.serialParse(cd, fmt.Sprintf("fun f() = arrayOf<kotlinx.serialization.KSerializer<*>>(%s)\n", serialNullable(t, ser)))
	v := "value.`" + p.Sym().Name + "`"
	typ, _ := kotlinTypeOf(t, true)
	var enc, dec string
	switch m := serialPrimitives[t.K]; {
	case m != "" && !t.N && !custom:
		enc = fmt.Sprintf("encode%s(%s)", m, v)
		dec = fmt.Sprintf("decode%s()", m)
	case t.N:
		enc = fmt.Sprintf("encodeNullableSerializableValue(%s, %s)", ser, v)
		dec = fmt.Sprintf("decodeNullableSerializableValue(%s) as %s", ser, typ)
	default:
		enc = fmt.Sprintf("encodeSerializableValue(%s, %s)", ser, v)
		dec = fmt.Sprintf("decodeSerializableValue(%s) as %s", ser, typ)
	}
	serialize := c.serialParse(cd, "fun f() {\nencoder.encodeInline(descriptor)?."+enc+"\n}\n")
	deserialize := c.serialParse(cd, fmt.Sprintf("fun f() {\nreturn %s(decoder.decodeInline(descriptor).%s)\n}\n", in.fq, dec))
	if initBody == nil || children == nil || serialize == nil || deserialize == nil {
		return
	}
	for _, m := range in.ser.Members {
		switch m := m.(type) {
		case *syntax.InitBlock:
			m.Body = initBody.Body
		case *syntax.FunDecl:
			switch m.Name {
			case "childSerializers":
				m.ExprBody = children.ExprBody
			case "serialize":
				m.Body = serialize.Body
			case "deserialize":
				m.Body = deserialize.Body
			}
		}
	}
}

// encodeDefault returns the mode of a property's @EncodeDefault, among
// its annotations as.
func (c *Checker) encodeDefault(as []syntax.Annotation) encodeMode {
	a := c.findSerial(as, "EncodeDefault")
	if a == nil {
		return encodeIfFormat
	}
	if arg := a.Arg(0, "mode"); arg != nil && len(arg.Toks) > 0 && arg.Toks[len(arg.Toks)-1].Text == "NEVER" {
		return encodeNever
	}
	return encodeAlways
}

// serialEnum declares an enum's serializer(), which returns the serializer
// of an enum named name: kotlinx.serialization's, with the entries'
// @SerialNames if they have them.
func (c *Checker) serialEnum(in *serialInfo, name string) {
	named := false
	names := make([]string, len(in.cd.Entries))
	for i, e := range in.cd.Entries {
		in.entryNames = append(in.entryNames, "null")
		names[i] = "null"
		if c.findSerial(e.Annotations, "SerialName") != nil {
			names[i] = fmt.Sprintf("%q", c.serialName(e.Annotations, e.Name))
			in.entryNames[i] = names[i]
			named = true
		}
	}
	if !named {
		c.serialLazy(in, nil, fmt.Sprintf("kotlinx.serialization.internal.createSimpleEnumSerializer(%q, %s.values())", name, in.fq))
		return
	}
	nulls := strings.TrimSuffix(strings.Repeat("null, ", len(names)), ", ")
	c.serialLazy(in, nil, fmt.Sprintf("kotlinx.serialization.internal.createAnnotatedEnumSerializer(%q, %s.values(), arrayOf<kotlin.String?>(%s), arrayOf<Array<kotlin.Annotation>?>(%s), null)",
		name, in.fq, strings.Join(names, ", "), nulls))
}

// serialLazy declares serializer() in object obj, or else in the class's
// companion object: it returns the serializer that x makes, made when first
// asked for and kept in $cachedSerializer$delegate, as the plugin's. A
// class annotated @KeepGeneratedSerializer gets generatedSerializer()
// instead, which keeps it in $cachedKeepSerializer$delegate.
func (c *Checker) serialLazy(in *serialInfo, obj *syntax.ClassDecl, x string) {
	cache := "$cachedSerializer$delegate"
	if in.keep {
		cache = "$cachedKeepSerializer$delegate"
	}
	src := fmt.Sprintf("private val `%[4]s`: kotlin.Lazy<kotlinx.serialization.KSerializer<*>> = kotlin.lazy(kotlin.LazyThreadSafetyMode.PUBLICATION) { %[1]s }\n"+
		"%[3]s: kotlinx.serialization.KSerializer<%[2]s> = `%[4]s`.value as kotlinx.serialization.KSerializer<%[2]s>\n", x, in.fq, in.serializerFun(), cache)
	if obj != nil {
		members, err := parseMembers(c.file.Path, obj.P, src)
		if err != nil {
			c.errorf(obj.P, "", "serialization: %v", err)
			return
		}
		in.lazy = members[0].(*syntax.PropDecl)
		in.lazy.Plugin = true
		obj.Members = append(obj.Members, members...)
		return
	}
	if members := c.serialCompanion(in.cd, src); members != nil {
		in.lazy = members[0].(*syntax.PropDecl)
		in.lazy.Plugin = true
	}
}

// serialCompanion declares members, src, in the companion object of class
// cd, which it declares if cd has none, and returns them.
func (c *Checker) serialCompanion(cd *syntax.ClassDecl, src string) []syntax.Decl {
	members, err := parseMembers(c.file.Path, cd.P, src)
	if err != nil {
		c.errorf(cd.P, "", "serialization: %v", err)
		return nil
	}
	for _, m := range cd.Members {
		if comp, ok := m.(*syntax.ClassDecl); ok && comp.Companion {
			comp.Members = append(comp.Members, members...)
			return members
		}
	}
	comp := &syntax.ClassDecl{P: cd.P, Name: "Companion", Object: true, HasPrimary: true, Members: members, Generated: true}
	comp.Companion = true
	cd.Members = append(cd.Members, comp)
	return members
}

// cloneTree returns a copy of a parsed tree, not yet checked.
func cloneTree[T any](x T) T { return cloneTreeOf(x, false) }

// cloneTreeAt is cloneTree, keeping the positions of the tree's
// expressions and their types, those of their embedded exprBase.
func cloneTreeAt[T any](x T) T { return cloneTreeOf(x, true) }

func cloneTreeOf[T any](x T, embedded bool) T {
	v := reflect.ValueOf(&x).Elem()
	out := reflect.New(v.Type()).Elem()
	cloneValue(out, v, map[uintptr]reflect.Value{}, embedded)
	return out.Interface().(T)
}

// cloneValue copies src to dst, the exported fields of the syntax
// package's structs, and with embedded those of the structs they embed.
func cloneValue(dst, src reflect.Value, seen map[uintptr]reflect.Value, embedded bool) {
	switch src.Kind() {
	case reflect.Pointer:
		if src.IsNil() {
			return
		}
		if src.Type().Elem().PkgPath() != posType.PkgPath() {
			dst.Set(src) // a symbol, which parsing leaves nil
			return
		}
		if p, ok := seen[src.Pointer()]; ok {
			dst.Set(p)
			return
		}
		p := reflect.New(src.Type().Elem())
		seen[src.Pointer()] = p
		cloneValue(p.Elem(), src.Elem(), seen, embedded)
		dst.Set(p)
	case reflect.Interface:
		if src.IsNil() {
			return
		}
		e := reflect.New(src.Elem().Type()).Elem()
		cloneValue(e, src.Elem(), seen, embedded)
		dst.Set(e)
	case reflect.Slice:
		if src.IsNil() {
			return
		}
		s := reflect.MakeSlice(src.Type(), src.Len(), src.Len())
		for i := range src.Len() {
			cloneValue(s.Index(i), src.Index(i), seen, embedded)
		}
		dst.Set(s)
	case reflect.Map:
		if src.IsNil() {
			return
		}
		m := reflect.MakeMapWithSize(src.Type(), src.Len())
		for it := src.MapRange(); it.Next(); {
			e := reflect.New(src.Type().Elem()).Elem()
			cloneValue(e, it.Value(), seen, embedded)
			m.SetMapIndex(it.Key(), e)
		}
		dst.Set(m)
	case reflect.Struct:
		if src.Type().PkgPath() != posType.PkgPath() {
			dst.Set(src)
			return
		}
		for i := range src.NumField() {
			if f := dst.Field(i); f.CanSet() || embedded && dst.Type().Field(i).Anonymous && f.Kind() == reflect.Struct {
				cloneValue(f, src.Field(i), seen, embedded)
			}
		}
	default:
		dst.Set(src)
	}
}

// replaceIdents replaces the names in a parsed tree that are keys of
// repl, used as expressions, with repl's expressions.
func replaceIdents(v reflect.Value, repl map[string]syntax.Expr) {
	replaceIdentsIn(v, repl, map[uintptr]bool{})
}

// replaceIdentsIn is replaceIdents, with seen holding the nodes it has
// been to, as a node can point back to one around it (Jump.Target).
func replaceIdentsIn(v reflect.Value, repl map[string]syntax.Expr, seen map[uintptr]bool) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() && !seen[v.Pointer()] {
			seen[v.Pointer()] = true
			replaceIdentsIn(v.Elem(), repl, seen)
		}
	case reflect.Interface:
		if v.IsNil() {
			return
		}
		if id, ok := v.Interface().(*syntax.Ident); ok && v.CanSet() {
			if x, ok := repl[id.Name]; ok && v.Type() == reflect.TypeFor[syntax.Expr]() {
				v.Set(reflect.ValueOf(&x).Elem())
				return
			}
		}
		replaceIdentsIn(v.Elem(), repl, seen)
	case reflect.Slice:
		for i := range v.Len() {
			replaceIdentsIn(v.Index(i), repl, seen)
		}
	case reflect.Struct:
		if v.Type().PkgPath() != posType.PkgPath() {
			return
		}
		for i := range v.NumField() {
			replaceIdentsIn(v.Field(i), repl, seen)
		}
	}
}

// serialBodies writes what the plugin's members of the file's classes need
// the properties' types for: the synthetic constructors' parameters, and
// the bodies that write and read the properties. It runs once the types
// are inferred, and before bodies are checked.
func (c *Checker) serialBodies() {
	c.serialImpls(c.file.Decls)
	if len(c.serials) > 0 && !c.serialFileAnnotations() {
		return
	}
	for _, in := range c.serials {
		if !in.local {
			c.serialFill(in)
		}
	}
}

// serialLocalBodies writes the plugin's members of local class d that
// need types, as serialBodies does the file's classes', once its
// members' types are known and before its code is checked, which may be
// again.
func (c *Checker) serialLocalBodies(d *syntax.ClassDecl) {
	for _, in := range c.serials {
		if in.cd != d || !in.local {
			continue
		}
		if !c.serialFileAnnotations() {
			return
		}
		if sym := d.Sym; sym != nil && sym.OuterParams > 0 {
			// kotlinc 2.5.0 fails on such a class too, with an internal
			// error of its backend, even where its serializer isn't used.
			c.unsupported(d.P, "serialization", "local @Serializable classes in generic code are not supported, nor does kotlinc compile them")
			return
		}
		c.serialFill(in)
	}
}

// serialLocalCaptures reports local class d, annotated @Serializable, if
// it captures what the code it is in has, or that code's this, which the
// plugin's code can't pass, as its synthetic constructor and its
// $serializer don't have them. kotlinc 2.5.0 fails on such a class too,
// with an internal error of its backend's LocalDeclarationsLowering, even
// where its serializer isn't used.
func (c *Checker) serialLocalCaptures(d *syntax.ClassDecl) {
	if d.Serial != nil && d.Local && (len(d.Captures) > 0 || d.OuterThis != nil) {
		c.unsupported(d.P, "serialization", "local @Serializable classes that capture values are not supported, nor does kotlinc compile them")
	}
}

// serialFill writes the plugin's members of one class that need types.
func (c *Checker) serialFill(in *serialInfo) {
	cd := in.cd
	cls := cd.Sym
	if cls == nil {
		return
	}
	fail := func(format string, args ...any) { c.unsupported(cd.P, "serialization", format, args...) }
	switch in.kind {
	case serialInterface:
		c.sealedSerializer(in)
		return
	case serialSealed:
		c.sealedSerializer(in)
	case serialValue:
		c.valueSerializerBodies(in)
		return
	case serialEnum:
		c.enumSerialInfo(in)
		return
	case serialObject:
		if as := c.classSerialInfo(cd); len(as) > 0 {
			c.setLazy(in, fmt.Sprintf("kotlinx.serialization.internal.ObjectSerializer(%q, %s, %s)", in.name, in.fq, annotationArray(as, false)))
		}
		return
	case serialAbstract:
		if as := c.classSerialInfo(cd); len(as) > 0 {
			x := fmt.Sprintf("kotlinx.serialization.PolymorphicSerializer(%s::class, %s)", in.fq, annotationArray(as, false))
			if in.poly != nil {
				if f := c.serialParse(cd, fmt.Sprintf("fun f() = %s as kotlinx.serialization.KSerializer<%s%s>\n", x, in.fq, in.typeArgs())); f != nil {
					in.poly.Body, in.poly.ExprBody = nil, f.ExprBody
				}
			} else {
				c.setLazy(in, x)
			}
		}
	}
	serial := cd.Serial
	marker := c.u.ext.class("kotlinx/serialization/internal/SerializationConstructorMarker")
	if marker == nil {
		fail("kotlinx.serialization is not on the class path")
		return
	}
	// The superclass's properties come first, if it is @Serializable.
	// Otherwise, the constructor calls its constructor without arguments.
	var all []*syntax.SerialProp
	if s := cls.Super; s != nil {
		s.Ensure()
		switch sd, _ := s.Decl.(*syntax.ClassDecl); {
		case sd != nil && sd.Serial != nil:
			serial.Super = sd
			all = c.serialProps(sd)
		case sd == nil && s.External && s.Serial != nil:
			// A superclass from another module.
			if serial.Lib = c.libSerialSuper(s, marker, fail); serial.Lib == nil {
				return
			}
			all = slices.Clone(serial.Lib.Props)
		case sd == nil && s.External && hasAnnotationClass(s, "kotlinx/serialization/Serializable") && !c.hasSerializerFun(s) && !c.hasGenericSerializerFun(s):
			// Annotated @Serializable, but compiled without the plugin,
			// which gave it neither a write$Self nor a serializer().
			fail("the superclass %s was compiled without the serialization plugin, nor does kotlinc compile its subclass", s.DisplayName())
			return
		case !hasNoArgCtor(superCands(cls)):
			fail("a @Serializable class's superclass that isn't serializable needs a constructor without parameters")
			return
		}
	}
	all = append(all, serial.Props...)
	inherited := len(all) - len(serial.Props)
	scope := typeSerialScope(cls.TypeParams)
	// The properties' types as the class sees them: a generic
	// superclass's with the type arguments the class gives it.
	ts := make([]types.Type, len(all))
	for i, p := range all {
		ts[i] = p.Sym().Type
		if i < inherited {
			ts[i] = c.memberSubst(cls.This(), p.Sym().Owner).Apply(ts[i])
		}
	}
	sers := make([]string, len(all))
	custom := make([]bool, len(all))
	notFound := false
	for i, p := range all {
		t := ts[i]
		report := i >= inherited // the superclass's are reported with it
		pos := cd.P
		switch {
		case !report:
		case p.Param != nil:
			pos = p.Param.P
		default:
			pos = p.Prop.P
		}
		c.serialMissing = nil
		s, ok := c.propSerializer(p.Annotations(), pos, report, t, scope, c.serialFile, p.TypeRef())
		if !ok {
			if !report {
				fail("serialization can't make the serializer of the superclass's property %s of type %s", p.Sym().Name, t)
			}
			return
		}
		if s != "" {
			sers[i], custom[i] = s, true
			continue
		}
		// The serializer of the type as written, whose annotations and
		// the file's may name its own: @Contextual, @Polymorphic.
		if sers[i] = c.serialSerializerAt(t.NonNull(), scope, c.serialFile, p.TypeRef(), p.Annotations()); sers[i] != "" {
			// A primitive's own serializer is called, not the encoder's
			// method for the primitive.
			custom[i] = serialPrimitives[t.K] != "" && sers[i] != c.serialSerializerIn(t.NonNull(), scope)
			continue
		}
		if report {
			if c.noSerializer(pos, t, p.TypeRef(), nil) {
				// kotlinc's error, which it reports for each property.
				notFound = true
				continue
			}
		} else {
			fail("serialization can't write the superclass's property %s of type %s", p.Sym().Name, t)
		}
		return
	}
	if notFound {
		return
	}
	// The synthetic constructor.
	sc := serial.Ctor
	sc.Params = nil // an earlier check's, of a local class
	f := &types.FunSym{Name: "<init>", Owner: cls, Ret: cls.This(), Resolved: true, Decl: sc}
	param := func(name string, t types.Type) {
		p := &syntax.Param{P: cd.P, Name: name}
		p.Sym = c.paramSym(p, t, p)
		sc.Params = append(sc.Params, p)
		f.Params = append(f.Params, p.Sym)
	}
	for i := range serialMasks(len(all)) {
		param(fmt.Sprintf("seen%d", i), types.IntType)
	}
	for i, p := range all {
		t := ts[i]
		if !t.IsPrimitive() {
			t = t.Nullable() // null where it wasn't read
		}
		param(p.Sym().Name, t)
	}
	param("serializationConstructorMarker", types.ClassType(marker).Nullable())
	sc.Sym = f
	cls.Ctors = append(cls.Ctors, f)

	// write$Self writes the superclass's properties, then its own: those
	// with default values only if they differ, or if the format asks to,
	// unless their @EncodeDefault says always or never.
	var b strings.Builder
	var super *types.ClassSym
	switch {
	case serial.Super != nil:
		super = serial.Super.Sym
	case serial.Lib != nil:
		super = serial.Lib.Class
	}
	if super != nil {
		// A generic superclass's takes the serializers of the type
		// arguments the class gives it.
		st, _ := c.asSuper(cls.This(), super)
		typ, ok := kotlinTypeOf(st, true)
		var args strings.Builder
		if st.A != nil {
			for _, a := range st.A.List {
				s := ""
				if a.V != types.Star {
					s = c.serialSerializerIn(a.T.NonNull(), scope)
				}
				if s == "" {
					ok = false
					break
				}
				if a.T.K == types.Null {
					// Nothing?, as kotlinc's plugin passes it: the
					// NothingSerializer, not nullable, for a
					// KSerializer<Nothing?>.
					s = "(" + s + " as kotlinx.serialization.KSerializer<kotlin.Nothing?>)"
				} else {
					s = serialNullable(a.T, s)
				}
				args.WriteString(", " + s)
			}
		}
		if !ok {
			fail("serialization can't write the type arguments of the superclass %s", st)
			return
		}
		fmt.Fprintf(&b, "(this as %s).`write$Self`(output, serialDesc%s)\n", typ, args.String())
	}
	repl := map[string]syntax.Expr{}
	for i, p := range serial.Props {
		j := inherited + i
		v := "this.`" + p.Sym().Name + "`"
		enc := serialEncode(ts[j], j, sers[j], v, custom[j])
		if in.defaults[i] == nil {
			b.WriteString(enc)
			continue
		}
		def := fmt.Sprintf("$default%d", i)
		repl[def] = in.defaults[i]
		switch in.encode[i] {
		case encodeAlways:
			b.WriteString(enc)
		case encodeNever:
			fmt.Fprintf(&b, "if (%s) {\n%s}\n", serialNotDefault(ts[j], v, "`"+def+"`"), enc)
		default:
			fmt.Fprintf(&b, "if (output.shouldEncodeElementDefault(serialDesc, %d) || %s) {\n%s}\n", j, serialNotDefault(ts[j], v, "`"+def+"`"), enc)
		}
	}
	body := c.serialParse(cd, "fun f() {\n"+b.String()+"}\n")
	if body == nil {
		return
	}
	replaceIdents(reflect.ValueOf(body), repl)
	in.writeSelf.Body = body.Body

	if in.ser == nil {
		return // abstract
	}
	if in.cached != nil {
		// As the $serializer's descriptor, without the serializer, which
		// tells the type arguments' serializers.
		if f := c.serialParse(cd, "fun f() {\n"+serialDescriptorSrc(cd.Serial.Name, "null", all, nil, nil)+"`$cachedDescriptor` = `$d`\n}\n"); f != nil {
			in.cached.Body = f.Body
		}
	}
	c.serializerBodies(in, all, ts, sers, custom)
}

// serialNotDefault is the condition under which write$Self encodes the
// value v of a property of type t whose default is def: v != def, but,
// as Kotlin 2.5's plugin compares them, by content for an array:
// contentDeepEquals for an Array, contentEquals for a primitive or
// unsigned array.
func serialNotDefault(t types.Type, v, def string) string {
	nn := t.NonNull()
	if nn.K == types.Class && nn.C != nil {
		switch {
		case nn.C == types.ArrayClass:
			return fmt.Sprintf("!(%s contentDeepEquals %s)", v, def)
		case nn.C.Array:
			return fmt.Sprintf("!(%s contentEquals %s)", v, def)
		}
		switch nn.C.Name {
		case "kotlin/UIntArray", "kotlin/ULongArray", "kotlin/UShortArray", "kotlin/UByteArray":
			return fmt.Sprintf("!(%s contentEquals %s)", v, def)
		}
	}
	return v + " != " + def
}

// serialDescriptorSrc returns the statements that make the descriptor
// `$d` of a class named name whose serializer is ser and whose elements
// are props, with the annotations that formats read: each element's,
// annos, and the class's, classAnnos.
func serialDescriptorSrc(name, ser string, props []*syntax.SerialProp, annos [][]string, classAnnos []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "val `$d` = kotlinx.serialization.internal.PluginGeneratedSerialDescriptor(%q, %s, %d)\n", name, ser, len(props))
	for i, p := range props {
		fmt.Fprintf(&b, "`$d`.addElement(%q, %t)\n", p.Name, p.Optional)
		if i < len(annos) {
			for _, a := range annos[i] {
				fmt.Fprintf(&b, "`$d`.pushAnnotation(%s)\n", a)
			}
		}
	}
	for _, a := range classAnnos {
		fmt.Fprintf(&b, "`$d`.pushClassAnnotation(%s)\n", a)
	}
	return b.String()
}

// serialInfoPushes returns the statements that add the annotations that
// formats read to descriptor `$d`: an element's, annos, after the
// element, and the class's, classAnnos.
func serialInfoPushes(annos, classAnnos []string) string {
	var b strings.Builder
	for _, a := range annos {
		fmt.Fprintf(&b, "`$d`.pushAnnotation(%s)\n", a)
	}
	for _, a := range classAnnos {
		fmt.Fprintf(&b, "`$d`.pushClassAnnotation(%s)\n", a)
	}
	return b.String()
}

// serialScope maps the type parameters of a generic class to the
// serializers of their types: those its serializer was made with.
type serialScope map[*types.TypeParamSym]string

// typeSerialScope returns the scope of a generic class's type parameters,
// tps, in its serializer, its write$Self and its companion's
// serializer(): typeSerial0 and on.
func typeSerialScope(tps []*types.TypeParamSym) serialScope {
	if len(tps) == 0 {
		return nil
	}
	s := serialScope{}
	for i, tp := range tps {
		s[tp] = fmt.Sprintf("typeSerial%d", i)
	}
	return s
}

// of returns the serializer of type parameter p's values, or "".
func (s serialScope) of(p *types.TypeParamSym) string {
	for ; p != nil; p = p.Origin {
		if v, ok := s[p]; ok {
			return v
		}
		if p.Origin == p {
			break
		}
	}
	return ""
}

// serializerBodies writes the members of a class's $serializer that
// depend on its properties, all, of types ts, whose serializers are sers,
// custom where the property names its own.
func (c *Checker) serializerBodies(in *serialInfo, all []*syntax.SerialProp, ts []types.Type, sers []string, custom []bool) {
	cd := in.cd
	// The descriptor names the properties.
	var b strings.Builder
	annos := make([][]string, len(all))
	for i, p := range all {
		if p.Lib != nil {
			annos[i] = c.libSerialInfo(p.LibAnnotations)
		} else {
			annos[i] = c.propSerialInfo(p.Annotations(), p.Sym().Owner)
		}
	}
	b.WriteString(serialDescriptorSrc(cd.Serial.Name, "this", all, annos, c.classSerialInfo(cd)))
	b.WriteString("descriptor = `$d`\n")
	initBody := c.serialParse(cd, "fun f() {\n"+b.String()+"}\n")

	// childSerializers.
	b.Reset()
	b.WriteString("fun f() = arrayOf<kotlinx.serialization.KSerializer<*>>(")
	for i := range all {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(serialNullable(ts[i], sers[i]))
	}
	b.WriteString(")\n")
	children := c.serialParse(cd, b.String())

	// deserialize reads the properties in order, if the format can, or
	// else in the order the format finds them.
	b.Reset()
	b.WriteString("fun f() {\n" +
		"val `$d` = descriptor\n" +
		"var `$flag` = true\n" +
		"var `$index`: kotlin.Int\n")
	for i := range serialMasks(len(all)) {
		fmt.Fprintf(&b, "var `$seen%d` = 0\n", i)
	}
	for i := range all {
		t := ts[i]
		typ, _ := kotlinTypeOf(t, true)
		zero := "null"
		switch t.K {
		case types.Int:
			zero = "0"
		case types.Long:
			zero = "0L"
		case types.Short:
			zero = "0.toShort()"
		case types.Byte:
			zero = "0.toByte()"
		case types.Char:
			zero = "'\\u0000'"
		case types.Float:
			zero = "0.0f"
		case types.Double:
			zero = "0.0"
		case types.Bool:
			zero = "false"
		case types.Unit:
			zero = "kotlin.Unit" // which has no nullable type in kc
		}
		if !t.IsPrimitive() {
			typ, _ = kotlinTypeOf(t.Nullable(), true)
		}
		fmt.Fprintf(&b, "var `$v%d`: %s = %s\n", i, typ, zero)
	}
	b.WriteString("val `$c` = decoder.beginStructure(`$d`)\n" +
		"if (`$c`.decodeSequentially()) {\n")
	for i := range all {
		b.WriteString(serialDecode(ts[i], i, sers[i], custom[i]))
	}
	b.WriteString("} else {\n" +
		"while (`$flag`) {\n" +
		"`$index` = `$c`.decodeElementIndex(`$d`)\n" +
		"when (`$index`) {\n" +
		"-1 -> `$flag` = false\n")
	for i := range all {
		fmt.Fprintf(&b, "%d -> {\n%s}\n", i, serialDecode(ts[i], i, sers[i], custom[i]))
	}
	b.WriteString("else -> throw kotlinx.serialization.UnknownFieldException(`$index`)\n" +
		"}\n" +
		"}\n" +
		"}\n" +
		"`$c`.endStructure(`$d`)\n")
	fmt.Fprintf(&b, "return %s(", in.fq)
	for i := range serialMasks(len(all)) {
		fmt.Fprintf(&b, "`$seen%d`, ", i)
	}
	for i := range all {
		fmt.Fprintf(&b, "`$v%d`, ", i)
	}
	b.WriteString("null)\n}\n")
	deserialize := c.serialParse(cd, b.String())
	if initBody == nil || children == nil || deserialize == nil {
		return
	}
	for _, m := range in.ser.Members {
		switch m := m.(type) {
		case *syntax.InitBlock:
			m.Body = initBody.Body
		case *syntax.FunDecl:
			switch m.Name {
			case "childSerializers":
				m.ExprBody = children.ExprBody
			case "deserialize":
				m.Body = deserialize.Body
			}
		}
	}
}

// serialParse parses a function that kc writes for class cd.
func (c *Checker) serialParse(cd *syntax.ClassDecl, src string) *syntax.FunDecl {
	members, err := parseMembers(c.file.Path, cd.P, src)
	if err != nil {
		c.errorf(cd.P, "", "serialization: %v", err)
		return nil
	}
	return members[0].(*syntax.FunDecl)
}

// serialProps returns the properties that the serializer of class cd
// writes: its superclass's, then its own. It doesn't need the superclasses
// filled in: a superclass from another module's are read again, and the
// reasons kc can't serialize it are reported at the superclass's subclass
// in the program.
func (c *Checker) serialProps(cd *syntax.ClassDecl) []*syntax.SerialProp {
	var out []*syntax.SerialProp
	if s := cd.Sym.Super; s != nil {
		s.Ensure()
		if sd, ok := s.Decl.(*syntax.ClassDecl); ok && sd.Serial != nil {
			out = c.serialProps(sd)
		} else if s.External && s.Serial != nil {
			if marker := c.u.ext.class("kotlinx/serialization/internal/SerializationConstructorMarker"); marker != nil {
				if lib := c.libSerialSuper(s, marker, func(string, ...any) {}); lib != nil {
					out = lib.Props
				}
			}
		}
	}
	return append(out, cd.Serial.Props...)
}

// sealedSerializer writes the serializer of a sealed class or interface:
// a SealedClassSerializer of its subclasses, the classes and objects that
// inherit from it, directly or through sealed classes and interfaces, in
// the order of their names. As the plugin's, it leaves out those it finds
// no serializer for, as a class that isn't @Serializable, which it then
// fails to write at run time.
func (c *Checker) sealedSerializer(in *serialInfo) {
	if in.lazy == nil && in.serializer == nil {
		return
	}
	var classes, sers []string
	// A generic sealed class's serializer takes its type arguments', which
	// its subclasses' type parameters may stand for.
	scope := typeSerialScope(in.cd.Sym.TypeParams)
	var visit func(cls *types.ClassSym)
	visit = func(cls *types.ClassSym) {
		subs := slices.Clone(cls.Subclasses)
		slices.SortFunc(subs, func(a, b *types.ClassSym) int { return strings.Compare(fqName(a), fqName(b)) })
		for _, sub := range subs {
			sub.Ensure()
			if sub.Sealed {
				visit(sub)
				continue
			}
			var ser string
			if sd, ok := sub.Decl.(*syntax.ClassDecl); ok && sd.Serial != nil && sd.Abstract {
				ser = "kotlinx.serialization.PolymorphicSerializer(" + fqName(sub) + "::class)"
			} else if len(sub.TypeParams) > 0 {
				if ser = c.genericSubSerializer(sub, in.cd.Sym, scope); ser == "" {
					continue
				}
			} else if ser = c.serialSerializer(sub.This()); ser == "" {
				continue
			}
			classes = append(classes, fqName(sub)+"::class")
			sers = append(sers, ser)
		}
	}
	visit(in.cd.Sym)
	star := in.starType()
	annos := ""
	if as := c.classSerialInfo(in.cd); len(as) > 0 {
		annos = ", " + annotationArray(as, false)
	}
	x := fmt.Sprintf("kotlinx.serialization.SealedClassSerializer(%q, %s::class, arrayOf<kotlin.reflect.KClass<out %[3]s>>(%[4]s), arrayOf<kotlinx.serialization.KSerializer<out %[3]s>>(%[5]s)%[6]s)",
		in.name, in.fq, star, strings.Join(classes, ", "), strings.Join(sers, ", "), annos)
	if len(in.tparams) > 0 {
		x += fmt.Sprintf(" as kotlinx.serialization.KSerializer<%s%s>", in.fq, in.typeArgs())
	}
	if in.serializer != nil {
		if f := c.serialParse(in.cd, fmt.Sprintf("fun f() = %s\n", x)); f != nil {
			in.serializer.Body, in.serializer.ExprBody = nil, f.ExprBody
		}
		return
	}
	c.setLazy(in, x)
}

// setLazy makes the serializer that the class's $cachedSerializer$delegate
// keeps the one that x makes.
func (c *Checker) setLazy(in *serialInfo, x string) {
	if in.lazy == nil {
		return
	}
	src := fmt.Sprintf("val x: kotlin.Lazy<kotlinx.serialization.KSerializer<*>> = kotlin.lazy(kotlin.LazyThreadSafetyMode.PUBLICATION) { %s }\n", x)
	members, err := parseMembers(c.file.Path, in.cd.P, src)
	if err != nil {
		c.errorf(in.cd.P, "", "serialization: %v", err)
		return
	}
	in.lazy.Init = members[0].(*syntax.PropDecl).Init
}

// enumSerialInfo makes an enum's serializer the one that takes the
// annotations that formats read, the entries' and the class's, if it has
// any, with the entries' serial names.
func (c *Checker) enumSerialInfo(in *serialInfo) {
	cd := in.cd
	entries := make([]string, len(cd.Entries))
	found := false
	for i, e := range cd.Entries {
		as := c.propSerialInfo(e.Annotations, cd.Sym)
		entries[i] = annotationArray(as, true)
		found = found || len(as) > 0
	}
	classAnnos := c.classSerialInfo(cd)
	if !found && len(classAnnos) == 0 {
		return
	}
	c.setLazy(in, fmt.Sprintf("kotlinx.serialization.internal.createAnnotatedEnumSerializer(%q, %s.values(), arrayOf<kotlin.String?>(%s), arrayOf<Array<kotlin.Annotation>?>(%s), %s)",
		in.name, in.fq, strings.Join(in.entryNames, ", "), strings.Join(entries, ", "), annotationArray(classAnnos, true)))
}

// genericSubSerializer returns the serializer of generic subclass sub of
// sealed class base, as the plugin writes it in base's serializer: of each
// of sub's type parameters that base's type argument is, the serializer
// of that argument, in base's scope, and of others a PolymorphicSerializer
// of Any. It returns "" if kc knows none.
func (c *Checker) genericSubSerializer(sub, base *types.ClassSym, scope serialScope) string {
	st, _ := c.asSuper(sub.This(), base)
	args := make([]string, len(sub.TypeParams))
	for i, tp := range sub.TypeParams {
		args[i] = "kotlinx.serialization.PolymorphicSerializer(Any::class)"
		if st.A == nil {
			continue
		}
		for j, a := range st.A.List {
			if a.V != types.Star && a.T.K == types.TypeParam && !a.T.N && a.T.Param() == tp && j < len(base.TypeParams) {
				if s := scope.of(base.TypeParams[j]); s != "" {
					args[i] = s
				}
				break
			}
		}
	}
	if sd, ok := sub.Decl.(*syntax.ClassDecl); ok && sd.Serial != nil && sub.Nested["$serializer"] != nil {
		return fqName(sub) + ".`$serializer`(" + strings.Join(args, ", ") + ")"
	}
	if c.hasGenericSerializerFun(sub) {
		return fqName(sub) + ".serializer(" + strings.Join(args, ", ") + ")"
	}
	return ""
}

// serialPrimitives are the types whose values the plugin writes and reads
// with encoders' and decoders' own methods, encodeIntElement and others,
// by those methods' names.
var serialPrimitives = map[types.Kind]string{
	types.Int: "Int", types.Long: "Long", types.Short: "Short", types.Byte: "Byte", types.Char: "Char",
	types.Float: "Float", types.Double: "Double", types.Bool: "Boolean", types.String: "String",
}

// serialEncode returns the statement of write$Self that writes element i,
// v, of type t, whose serializer is ser, custom if the property names it.
func serialEncode(t types.Type, i int, ser, v string, custom bool) string {
	if m := serialPrimitives[t.K]; m != "" && !t.N && !custom {
		return fmt.Sprintf("output.encode%sElement(serialDesc, %d, %s)\n", m, i, v)
	}
	if t.N {
		return fmt.Sprintf("output.encodeNullableSerializableElement(serialDesc, %d, %s, %s)\n", i, ser, v)
	}
	return fmt.Sprintf("output.encodeSerializableElement(serialDesc, %d, %s, %s)\n", i, ser, v)
}

// serialDecode returns the statements of deserialize that read element i,
// of type t, whose serializer is ser, custom if the property names it,
// into its local. A collection's serializer reads a List, Set or Map: the
// value is cast to t, as kotlinc's code does.
func serialDecode(t types.Type, i int, ser string, custom bool) string {
	var x string
	typ, _ := kotlinTypeOf(t, true)
	switch m := serialPrimitives[t.K]; {
	case m != "" && !t.N && !custom:
		x = fmt.Sprintf("`$c`.decode%sElement(`$d`, %d)", m, i)
	case t.N:
		x = fmt.Sprintf("(`$c`.decodeNullableSerializableElement(`$d`, %d, %s, `$v%d`) as %s)", i, ser, i, typ)
	default:
		x = fmt.Sprintf("(`$c`.decodeSerializableElement(`$d`, %d, %s, `$v%d`) as %s)", i, ser, i, typ)
	}
	bit := strconv.Itoa(1 << (i % 32))
	if i%32 == 31 {
		bit = "(1 shl 31)" // not an Int literal
	}
	return fmt.Sprintf("`$v%d` = %s\n`$seen%d` = `$seen%[3]d` or %s\n", i, x, i/32, bit)
}

// serialMasks returns the number of Int masks, seen0 and on, in which the
// synthetic constructor of a class with n serializable properties, and its
// deserialize, keep a bit for each property that was read: one for each 32
// properties, and at least one.
func serialMasks(n int) int {
	return max(1, (n+31)/32)
}

// propSerializer returns the Kotlin of the serializer that a property's
// @Serializable(with = S::class), among its annotations as, names, for
// the property's type t, written as ref (or nil): withSerializerOf's. It
// returns "" if the property names none, and false, after it reports it if
// report is set, if kc can't make S.
func (c *Checker) propSerializer(as []syntax.Annotation, pos syntax.Pos, report bool, t types.Type, scope serialScope, ctx *serialFileContext, ref *syntax.TypeRef) (string, bool) {
	a, toks := withSerializerAnnotation(as)
	if toks == nil {
		return "", true
	}
	cls := c.withClass(toks, pos)
	if cls == nil {
		if report {
			c.errorf(pos, "UNRESOLVED_REFERENCE", "unresolved reference '%s'", tokensText(toks))
		}
		return "", false
	}
	if ref != nil {
		ref = c.serialTypeOf(ref, 0).ref
	}
	if report && c.serializerCtorError(cls, t.NonNull(), a.P) {
		return "", false
	}
	s := c.withSerializerOf(cls, t.NonNull(), scope, ctx, ref)
	if s == "" {
		if report {
			// A type argument without a serializer, which kotlinc reports
			// for Any and a star, or a constructor kc can't call.
			c.noSerializer(pos, t, ref, func() {
				c.unsupported(pos, "serialization", "serialization can't make %s for a property of type %s", fqName(cls), t)
			})
		}
		return "", false
	}
	return s, true
}

// serializerCtor returns the constructor of serializer class cls that the
// plugin's code calls for a type of k type arguments: its primary
// constructor, which takes no parameters or a serializer of each type
// argument, or, of a class without one (a Java class's), one that does;
// or nil.
func serializerCtor(cls *types.ClassSym, k int) *types.FunSym {
	if cls.Ctor != nil {
		return cls.Ctor
	}
	for _, f := range cls.Ctors {
		if len(f.Params) == k {
			return f
		}
	}
	for _, f := range cls.Ctors {
		if len(f.Params) == 0 {
			return f
		}
	}
	return nil
}

// serializerCtorError reports serializer class cls, which a property's
// @Serializable(with = cls::class), at p, names for the values of type t,
// if the plugin can't call its primary constructor: kotlinc's
// CUSTOM_SERIALIZER_PARAM_ILLEGAL_COUNT if it takes neither no parameters
// nor one for each of t's type arguments, and
// CUSTOM_SERIALIZER_PARAM_ILLEGAL_TYPE if one of those isn't a
// KSerializer. It reports whether it reported cls.
func (c *Checker) serializerCtorError(cls *types.ClassSym, t types.Type, p syntax.Pos) bool {
	cls.Ensure()
	if cls.Object || cls.Ctor == nil {
		return false
	}
	k := 0
	if t.K == types.Class && t.A != nil {
		k = t.A.Len()
	}
	f := cls.Ctor
	if len(f.Params) == 0 {
		return false
	}
	// As kotlinc names them: the serializer, BoxSer<*>, and the type it
	// serializes, of its own type parameters, Box<T (of class BoxSer<T>)>.
	name := cls.DisplayName()
	if n := len(cls.TypeParams); n > 0 {
		name += "<" + strings.TrimSuffix(strings.Repeat("*, ", n), ", ") + ">"
	}
	of := t.String()
	if x, ok := c.serializedType(cls); ok {
		of = ownedTypeStringDeep(x)
	}
	if len(f.Params) != k {
		want := "no parameters"
		if k > 0 {
			want += fmt.Sprintf(" or %d,", k)
		}
		c.errorf(p, "CUSTOM_SERIALIZER_PARAM_ILLEGAL_COUNT", "custom serializer '%s' cannot be used for '%s' since it has an invalid number of parameters in the primary constructor: expected %s but has %d parameters", name, of, want, len(f.Params))
		return true
	}
	ks := c.u.ext.class("kotlinx/serialization/KSerializer")
	for _, prm := range f.Params {
		if ks == nil {
			break
		}
		if _, ok := c.asSuper(prm.Type.NonNull(), ks); !ok || prm.Type.K != types.Class {
			c.errorf(p, "CUSTOM_SERIALIZER_PARAM_ILLEGAL_TYPE", "custom serializer '%s' cannot be used for '%s'. The type of parameter '%s' in the serializer's primary constructor must be 'KSerializer'.", name, of, prm.Name)
			return true
		}
	}
	return false
}

// serializedType returns the type that serializer class cls serializes, X
// of its KSerializer<X>, of cls's own type parameters.
func (c *Checker) serializedType(cls *types.ClassSym) (types.Type, bool) {
	ks := c.u.ext.class("kotlinx/serialization/KSerializer")
	if ks == nil {
		return types.Type{}, false
	}
	st, ok := c.asSuper(cls.This(), ks)
	if !ok || st.A == nil || st.A.Len() != 1 || st.A.Get(0).V == types.Star {
		return types.Type{}, false
	}
	return st.A.Get(0).T, true
}

// ownedTypeStringDeep is ownedTypeString of t's type arguments too, as
// kotlinc's diagnostics render them: Map<String, V (of class S<V>)>.
func ownedTypeStringDeep(t types.Type) string {
	if t.K != types.Class || t.A == nil || t.IsFunc() {
		return ownedTypeString(t)
	}
	args := make([]string, t.A.Len())
	for i, a := range t.A.List {
		switch a.V {
		case types.Star:
			args[i] = "*"
			continue
		case types.Inv:
		default:
			args[i] = a.V.String() + " "
		}
		args[i] += ownedTypeStringDeep(a.T)
	}
	s := t.C.DisplayName() + "<" + strings.Join(args, ", ") + ">"
	if t.N {
		s += "?"
	}
	return s
}

// tokensText returns the source of toks, a qualified name.
func tokensText(toks []syntax.Token) string {
	var name strings.Builder
	for _, t := range toks {
		name.WriteString(t.Text)
	}
	return name.String()
}

// withClass returns the class that toks, the name S of
// @Serializable(with = S::class), names in the file, or nil.
func (c *Checker) withClass(toks []syntax.Token, pos syntax.Pos) *types.ClassSym {
	cls := c.classRef(qualifiedExpr(tokensText(toks), pos))
	if cls != nil {
		cls.Ensure()
	}
	return cls
}

// withSerializerOf returns the Kotlin of serializer class cls, which
// @Serializable(with = cls::class), or a file's @UseSerializers, names
// for the values of type t, which isn't nullable, written as ref (or
// nil): cls, an object, or else a new cls. As with the plugin, the
// constructor of cls takes no parameters, or the serializers of t's type
// arguments: BoxSer(String.serializer()) of Box<String>. A generic cls
// whose constructor takes none is given the type arguments that make it
// a serializer of t: ListSer<String>() of a ListSer<E> : KSerializer<List<E>>
// for List<String>. It returns "" if kc can't make it, with c.serialMissing
// set if a type argument is Any or a star projection.
func (c *Checker) withSerializerOf(cls *types.ClassSym, t types.Type, scope serialScope, ctx *serialFileContext, ref *syntax.TypeRef) string {
	cls.Ensure()
	if cls.Object {
		return fqName(cls)
	}
	k := 0
	if t.K == types.Class && t.A != nil {
		k = t.A.Len()
	}
	f := serializerCtor(cls, k)
	switch {
	case len(cls.TypeParams) == 0 && (f == nil || len(f.Params) == 0):
		return fqName(cls) + "()"
	case f == nil:
		return ""
	case len(f.Params) == 0:
		targs := c.serializerTypeArgs(cls, t)
		if targs == "" {
			return ""
		}
		return fqName(cls) + targs + "()"
	case len(f.Params) != k:
		return ""
	}
	args := make([]string, k)
	for i := range args {
		if args[i] = c.serialTypeArg(t, i, scope, ctx, ref); args[i] == "" {
			return ""
		}
	}
	return fqName(cls) + "(" + strings.Join(args, ", ") + ")"
}

// serializerTypeArgs returns the type arguments, <String>, that make
// generic serializer class cls a serializer of type t: those that its
// KSerializer<X>'s X takes to be t. It returns "" if kc can't find them.
func (c *Checker) serializerTypeArgs(cls *types.ClassSym, t types.Type) string {
	x, ok := c.serializedType(cls)
	if !ok {
		return ""
	}
	sol := map[*types.TypeParamSym]types.Type{}
	var match func(x, t types.Type) bool
	match = func(x, t types.Type) bool {
		switch {
		case x.K == types.TypeParam && slices.Contains(cls.TypeParams, x.Param()):
			if x.N {
				t = t.NonNull()
			}
			if prev, ok := sol[x.Param()]; ok {
				return prev.String() == t.String()
			}
			sol[x.Param()] = t
			return true
		case x.K == types.Class:
			if t.K != types.Class || t.C != x.C || (x.A == nil) != (t.A == nil) || x.A != nil && x.A.Len() != t.A.Len() {
				return false
			}
			if x.A == nil {
				return true
			}
			for i, a := range x.A.List {
				b := t.A.Get(i)
				if a.V == types.Star || b.V == types.Star || !match(a.T, b.T) {
					return false
				}
			}
			return true
		}
		return x.K == t.K
	}
	if !match(x, t) {
		return ""
	}
	args := make([]string, len(cls.TypeParams))
	for i, tp := range cls.TypeParams {
		at, ok := sol[tp]
		if !ok {
			return ""
		}
		if args[i], ok = kotlinTypeOf(at, true); !ok {
			return ""
		}
	}
	return "<" + strings.Join(args, ", ") + ">"
}

// serialTypeArg returns the Kotlin of the serializer of type t's type
// argument i, written in ref (or nil): of a projection's type, and of Any?
// for a star, as the plugin takes them. It returns "" if kc knows none,
// with c.serialMissing set for Any and a star, which kotlinc reports.
func (c *Checker) serialTypeArg(t types.Type, i int, scope serialScope, ctx *serialFileContext, ref *syntax.TypeRef) string {
	if t.A == nil || i >= t.A.Len() {
		return ""
	}
	at := t.A.Get(i).T
	if t.A.Get(i).V == types.Star {
		at = types.AnyType.Nullable()
	}
	s := c.serialSerializerAt(at.NonNull(), scope, ctx, refArg(ref, t, i), nil)
	if s == "" {
		if (at.K == types.Any || c.serialNotFound(at)) && c.serialMissing == nil && ref != nil && len(ref.Args) == t.A.Len() {
			c.serialMissing = &serialMissing{ref.Args[i].P, at}
		}
		return ""
	}
	return serialNullable(at, s)
}

// serialNullable returns the serializer of a nullable type t, from ser,
// its non-null type's.
func serialNullable(t types.Type, ser string) string {
	switch {
	case !t.N || t.K == types.Nothing:
		return ser
	case t.K == types.TypeParam:
		// A type argument's serializer may be nullable already: the
		// plugin's code takes it as it is then, as nullable does.
		return "(" + ser + ").`kotlinx.serialization.builtins.nullable`"
	}
	return "kotlinx.serialization.internal.NullableSerializer(" + ser + ")"
}

// serializerOf sets the serializer that call x of f is, if f is
// kotlinx.serialization's serializer<T>() and kc knows the serializer of
// T: as with the plugin, which replaces the call, it needs no lookup when
// the program runs, which a Java class's @Serializable(with) needs.
func (c *Checker) serializerOf(x *syntax.Call, f *types.FunSym) {
	if f.Name != "serializer" || f.Ext || f.Owner != nil || len(f.Params) != 0 || len(x.Reified) != 1 ||
		f.Facade != "kotlinx/serialization/SerializersKt" {
		return
	}
	x.Value = c.knownSerializer(x.P, x.Reified[0])
}

// reifiedSerializers sets x.Serializers, if f is an inline function,
// whose serializer<T>() calls kc replaces when it copies them: those of
// a library's bytecode, and those of the program's function, also in the
// inline functions it passes T on to.
func (c *Checker) reifiedSerializers(x *syntax.Call, f *types.FunSym) {
	if !c.u.serialization || x.Value != nil {
		return
	}
	for i, tp := range f.TypeParams {
		if !tp.Reified || i >= len(x.Reified) {
			continue
		}
		if v := c.knownSerializer(x.P, x.Reified[i]); v != nil {
			if x.Serializers == nil {
				x.Serializers = map[string]syntax.Expr{}
			}
			x.Serializers[tp.Name] = v
		}
	}
}

// knownSerializer returns the checked expression of the serializer of
// type t that the plugin finds, or nil.
func (c *Checker) knownSerializer(p syntax.Pos, t types.Type) syntax.Expr {
	if t.HasParams() || t.HasVars() {
		return nil
	}
	s := c.serialSerializer(t.NonNull())
	if s == "" {
		return nil
	}
	members, err := parseMembers(c.file.Path, p, "val x = "+serialNullable(t, s)+"\n")
	if err != nil {
		return nil
	}
	v := members[0].(*syntax.PropDecl).Init
	n := len(c.errs)
	if c.expr(v, noWant); len(c.errs) > n {
		c.errs = c.errs[:n]
		return nil
	}
	return v
}

// serialSerializer returns the Kotlin of a serializer of the values of
// type t, which isn't nullable, as the plugin finds it, or "" if kc
// doesn't know it.
func (c *Checker) serialSerializer(t types.Type) string {
	return c.serialSerializerIn(t, nil)
}

// serialSerializerIn is serialSerializer in the code of a generic class's
// serializer, where scope gives the serializers of its type parameters.
func (c *Checker) serialSerializerIn(t types.Type, scope serialScope) string {
	return c.serialSerializerAt(t, scope, nil, nil, nil)
}

// serialFileContext is what a file's annotations tell the plugin about the
// serializers of its classes' properties.
type serialFileContext struct {
	using      map[*types.ClassSym]*types.ClassSym // @UseSerializers: a class's serializer
	contextual map[*types.ClassSym]bool            // @UseContextualSerialization
}

// serialFileAnnotations reads the file's @UseSerializers and
// @UseContextualSerialization into c.serialFile. It reports false, after
// reporting it, for one kc can't read.
func (c *Checker) serialFileAnnotations() bool {
	if c.serialFileRead {
		return c.serialFileOK
	}
	c.serialFileRead = true
	c.serialFileOK = c.readSerialFileAnnotations()
	return c.serialFileOK
}

// readSerialFileAnnotations is serialFileAnnotations, which reads them once.
func (c *Checker) readSerialFileAnnotations() bool {
	c.serialFile = nil
	for _, a := range c.file.Annotations {
		using := c.serialAnno(a, "UseSerializers")
		if !using && !c.serialAnno(a, "UseContextualSerialization") {
			continue
		}
		if c.serialFile == nil {
			c.serialFile = &serialFileContext{using: map[*types.ClassSym]*types.ClassSym{}, contextual: map[*types.ClassSym]bool{}}
		}
		for _, arg := range a.Args {
			cls := c.classLitArg(arg, a.P)
			if cls == nil {
				c.unsupported(a.P, "serialization", "@%s's arguments must be class literals", a.Name)
				return false
			}
			if !using {
				c.serialFile.contextual[cls] = true
				continue
			}
			// The class a serializer serializes: of X of its KSerializer<X>,
			// Box of a generic BoxSer<T> : KSerializer<Box<T>>, whose
			// constructor takes the serializers of a Box's type arguments
			// (withSerializerOf). kotlinc fails on one whose X is a type
			// parameter.
			var of *types.ClassSym
			if x, ok := c.serializedType(cls); ok {
				switch x = x.NonNull(); x.K {
				case types.Class:
					of = x.C
				case types.Any:
					of = c.u.ext.class("java/lang/Object")
				}
			}
			if of == nil {
				c.unsupported(a.P, "serialization", "@%s of %s is not supported", a.Name, fqName(cls))
				return false
			}
			c.serialFile.using[of] = cls
		}
	}
	return true
}

// classLitArg returns the class that an annotation's argument, X::class,
// names, or nil.
func (c *Checker) classLitArg(arg syntax.AnnotationArg, p syntax.Pos) *types.ClassSym {
	toks := arg.Toks
	n := len(toks)
	if n < 3 || toks[n-2].Kind != syntax.COLON_COLON || toks[n-1].Text != "class" {
		return nil
	}
	var name strings.Builder
	for _, t := range toks[:n-2] {
		if t.Kind != syntax.IDENT && t.Kind != syntax.DOT {
			return nil
		}
		name.WriteString(t.Text)
	}
	cls := c.classRef(qualifiedExpr(name.String(), p))
	if cls == nil && (name.String() == "Any" || name.String() == "kotlin.Any") {
		// Any, which isn't a class to the checker, as java.lang.Object.
		cls = c.u.ext.class("java/lang/Object")
	}
	if cls != nil {
		cls.Ensure()
	}
	return cls
}

// serialSerializerAt is serialSerializerIn of a type written as ref (or
// nil), with annotations as, in a file whose annotations are ctx (or nil):
// @Contextual and @Polymorphic, on the property or the type, name the
// serializer, as do the file's @UseSerializers and
// @UseContextualSerialization of a class.
func (c *Checker) serialSerializerAt(t types.Type, scope serialScope, ctx *serialFileContext, ref *syntax.TypeRef, as []syntax.Annotation) string {
	var ta serialTypeAnnotations
	if ref != nil && t.K != types.TypeParam {
		ta = c.serialTypeOf(ref, 0)
		ref = ta.ref
	}
	switch {
	case t.K == types.TypeParam:
	case ta.contextual || c.findSerialType(as, "Contextual"):
		return c.contextualSerializer(t, scope, ctx, ref)
	case ta.polymorphic || c.findSerialType(as, "Polymorphic"):
		if lit := serialClassLiteral(t, false); lit != "" {
			return "kotlinx.serialization.PolymorphicSerializer(" + lit + ")"
		}
		return ""
	case ta.withBad:
		return ""
	case ta.with != nil:
		return c.withSerializerOf(ta.with, t, scope, ctx, ref)
	case ctx != nil && t.K == types.Class:
		if s := ctx.using[t.C]; s != nil {
			// No other serializer if kc can't make it, where kotlinc
			// fails too: one whose constructor takes the serializers of
			// fewer type arguments than the type has.
			return c.withSerializerOf(s, t, scope, ctx, ref)
		}
		if ctx.contextual[t.C] {
			return c.contextualSerializer(t, scope, ctx, ref)
		}
	case ctx != nil && t.K == types.Any:
		// Any::class, which the file's annotations name as a class.
		for cls, s := range ctx.using {
			if isAnyClass(cls) {
				return c.withSerializerOf(s, t, scope, ctx, ref)
			}
		}
		for cls := range ctx.contextual {
			if isAnyClass(cls) {
				return c.contextualSerializer(t, scope, ctx, ref)
			}
		}
	}
	return c.serialSerializerOf(t, scope, ctx, ref)
}

// isAnyClass reports whether cls is Any's class, java.lang.Object.
func isAnyClass(cls *types.ClassSym) bool {
	return cls.Name == "java/lang/Object" || cls.KotlinName == "kotlin/Any"
}

// serialNotFound reports whether type t, of a property or a type
// argument, for which kc found no serializer, is one that kotlinc's plugin
// finds none for either: a class that isn't an interface, which is
// polymorphic, nor an enum, nor serializable, as the JDK's
// java.util.Date, and Number. It leaves out the classes of kotlin and
// kotlinx, which kc may not know a serializer of, and those annotated
// @Serializable or @Polymorphic.
func (c *Checker) serialNotFound(t types.Type) bool {
	if t.K != types.Class || t.C == nil || t.IsFunc() {
		return false
	}
	cls := t.C
	cls.Ensure()
	switch {
	case cls.Interface || cls.Entries != nil || cls.Array || cls.SerialWith != nil:
		return false
	case strings.HasPrefix(cls.Name, "kotlinx/") || strings.HasPrefix(cls.Name, "kotlin/") && cls.Name != "kotlin/Number":
		return false
	case c.hasSerializerFun(cls) || c.hasGenericSerializerFun(cls) || c.serializerObject(cls) != nil:
		return false
	}
	if cd, ok := cls.Decl.(*syntax.ClassDecl); ok {
		as := cd.Annotations
		if las, ok := c.localSerialAnnos[cd]; ok {
			as = las
		}
		for _, a := range as {
			if a.Name == "Serializable" || a.Name == "Polymorphic" || strings.HasSuffix(a.Name, ".Serializable") || strings.HasSuffix(a.Name, ".Polymorphic") {
				return false
			}
		}
		return c.metaSerialAnnotation(as) == nil
	}
	return !hasAnnotationClass(cls, "kotlinx/serialization/Serializable") && !hasAnnotationClass(cls, "kotlinx/serialization/Polymorphic")
}

// serialMissing is where the plugin finds no serializer for a type
// argument, Any or Any?, a star projection, or one serialNotFound finds,
// which kotlinc reports as SERIALIZER_NOT_FOUND.
type serialMissing struct {
	p syntax.Pos
	t types.Type
}

// noSerializer reports that kc found no serializer for a property of type
// t, written ref, at pos: kotlinc's SERIALIZER_NOT_FOUND for Any, Any?, a
// class that serialNotFound finds, and a type argument that is one
// (c.serialMissing), and else that kc doesn't
// support it, which other reports instead if set. It reports whether it
// reported kotlinc's error.
func (c *Checker) noSerializer(pos syntax.Pos, t types.Type, ref *syntax.TypeRef, other func()) bool {
	m := c.serialMissing
	c.serialMissing = nil
	if m == nil && (t.K == types.Any || c.serialNotFound(t)) && ref != nil {
		m = &serialMissing{ref.P, t}
	}
	if m == nil {
		if other != nil {
			other()
		} else {
			c.unsupported(pos, "serialization", "serialization can't write a property of type %s", t)
		}
		return false
	}
	c.errorf(m.p, "SERIALIZER_NOT_FOUND", "serializer was not found for type '%s'. To use a context serializer as the fallback, explicitly annotate type or property with '@Contextual'.", m.t)
	return true
}

// serialTypeAnnotations are what the annotations of a type as written say
// of its serializer, with those of the typealiases it names, as the plugin
// sees them on the type they expand to.
type serialTypeAnnotations struct {
	contextual, polymorphic bool
	with                    *types.ClassSym // S of @Serializable(with = S::class)
	withBad                 bool            // set if kc can't find S
	// ref is the type as written, through the typealiases it names: its
	// type arguments are those of the type it expands to.
	ref *syntax.TypeRef
}

// serialTypeOf returns the serialTypeAnnotations of ref, a type as
// written in the file: those of typealias SBox<T> = @Serializable(with =
// BoxSer::class) Box<T> for SBox<String>, whose ref is then Box<String>.
// A typealias is read in the file that declares it.
func (c *Checker) serialTypeOf(ref *syntax.TypeRef, depth int) serialTypeAnnotations {
	r := serialTypeAnnotations{ref: ref}
	for _, a := range ref.Annotations {
		if a.Target != "" {
			continue
		}
		switch {
		case c.serialAnno(a, "Contextual"):
			r.contextual = true
		case c.serialAnno(a, "Polymorphic"):
			r.polymorphic = true
		case r.with == nil && !r.withBad && c.serialAnno(a, "Serializable"):
			if toks := withSerializer([]syntax.Annotation{a}); toks != nil {
				r.with = c.withClass(toks, a.P)
				r.withBad = r.with == nil
			}
		}
	}
	if ref.Ret != nil || ref.Name == "" || depth > 16 {
		return r
	}
	al := c.lookupAlias(ref.Name)
	if al == nil {
		return r
	}
	d, ok := al.Decl.(*syntax.TypeAliasDecl)
	if !ok || d.Type == nil || len(ref.Args) != len(d.TypeParams) {
		return r
	}
	ac := c.u.aliasFile[al]
	if ac == nil {
		ac = c
	}
	args := map[string]*syntax.TypeRef{}
	for i, tp := range d.TypeParams {
		args[tp.Name] = ref.Args[i].Type
	}
	in := ac.serialTypeOf(substTypeRef(d.Type, args), depth+1)
	r.contextual = r.contextual || in.contextual
	r.polymorphic = r.polymorphic || in.polymorphic
	if r.with == nil && !r.withBad {
		r.with, r.withBad = in.with, in.withBad
	}
	r.ref = in.ref
	return r
}

// substTypeRef returns ref, the right side of a typealias, with the uses
// of its type parameters replaced with args, their arguments as written,
// with the annotations of both: nil for a star projection.
func substTypeRef(ref *syntax.TypeRef, args map[string]*syntax.TypeRef) *syntax.TypeRef {
	if ref == nil {
		return nil
	}
	if a, ok := args[ref.Name]; ok && ref.Args == nil && ref.Ret == nil && ref.Outer == nil {
		if a == nil {
			return nil
		}
		cp := *a
		cp.Annotations = append(cp.Annotations[:len(cp.Annotations):len(cp.Annotations)], ref.Annotations...)
		return &cp
	}
	if ref.Args == nil {
		return ref
	}
	cp := *ref
	cp.Args = make([]*syntax.TypeArg, len(ref.Args))
	for i, a := range ref.Args {
		na := *a
		na.Type = substTypeRef(a.Type, args)
		if a.Type != nil && na.Type == nil {
			na.Variance = types.Star
		}
		cp.Args[i] = &na
	}
	return &cp
}

// findSerialType reports whether as, the annotations of a property or of
// a type, include kotlinx.serialization's annotation name.
func (c *Checker) findSerialType(as []syntax.Annotation, name string) bool {
	for i := range as {
		if (as[i].Target == "" || as[i].Target == "property" || as[i].Target == "param") && c.serialAnno(as[i], name) {
			return true
		}
	}
	return false
}

// contextualSerializer returns the ContextualSerializer of type t, which
// the format's serializers module gives at run time: with the class's own
// serializer, if it has one, to fall back on, and those of its type
// arguments. It returns "" for a type without a class.
func (c *Checker) contextualSerializer(t types.Type, scope serialScope, ctx *serialFileContext, ref *syntax.TypeRef) string {
	lit := serialClassLiteral(t, false)
	if lit == "" {
		return ""
	}
	fallback := c.serialSerializerOf(t, scope, ctx, ref)
	if fallback == "" {
		fallback = "null"
	}
	var args []string
	if t.K == types.Class && t.A != nil && !t.C.Array {
		for i, a := range t.A.List {
			if a.V == types.Star {
				return ""
			}
			s := c.serialSerializerAt(a.T.NonNull(), scope, ctx, refArg(ref, t, i), nil)
			if s == "" {
				return ""
			}
			args = append(args, serialNullable(a.T, s))
		}
	}
	return fmt.Sprintf("kotlinx.serialization.ContextualSerializer(%s, %s, arrayOf<kotlinx.serialization.KSerializer<*>>(%s))",
		lit, fallback, strings.Join(args, ", "))
}

// refArg returns the i-th type argument as written in ref, a type t, or
// nil if ref doesn't write t's arguments.
func refArg(ref *syntax.TypeRef, t types.Type, i int) *syntax.TypeRef {
	if ref == nil || t.A == nil || len(ref.Args) != t.A.Len() || i >= len(ref.Args) {
		return nil
	}
	return ref.Args[i].Type
}

// serialSerializerOf is serialSerializerAt without the annotations of the
// type itself and the file's of its class: the type's own serializer.
func (c *Checker) serialSerializerOf(t types.Type, scope serialScope, ctx *serialFileContext, ref *syntax.TypeRef) string {
	switch t.K {
	case types.TypeParam:
		return scope.of(t.Param())
	case types.Nothing, types.Null:
		return "kotlinx.serialization.internal.NothingSerializer"
	}
	if t.K == types.Bool {
		return "kotlinx.serialization.internal.BooleanSerializer"
	}
	if m := serialPrimitives[t.K]; m != "" {
		return "kotlinx.serialization.internal." + m + "Serializer"
	}
	if t.K == types.Unit {
		return c.serialRuntime("UnitSerializer")
	}
	if t.K != types.Class {
		return ""
	}
	cls := t.C
	cls.Ensure()
	if t.IsFunc() {
		// A function type's interface, FunctionN, is written
		// polymorphically, as any interface. kotlinc's plugin checks none
		// of its parameters' and result's serializers, which the
		// PolymorphicSerializer doesn't take.
		if lit := serialClassLiteral(t, false); lit != "" {
			return "kotlinx.serialization.PolymorphicSerializer(" + lit + ")"
		}
		return ""
	}
	if cls.Value && len(cls.TypeParams) == 0 {
		// A generic value class's serializer() takes its type arguments'
		// serializers, as a generic class's (below).
		switch cls.Name {
		case "kotlin/UInt", "kotlin/ULong", "kotlin/UShort", "kotlin/UByte":
			return "kotlinx.serialization.internal." + cls.Name[len("kotlin/"):] + "Serializer"
		case "kotlin/UIntArray", "kotlin/ULongArray", "kotlin/UShortArray", "kotlin/UByteArray",
			"kotlin/time/Duration":
			// The runtime's serializers of the standard library's value
			// classes, where its version has them.
			return c.serialRuntime(cls.Name[strings.LastIndexByte(cls.Name, '/')+1:] + "Serializer")
		}
		if s := c.serializerObject(cls); s != nil {
			return fqName(s.Outer) + ".`$serializer`"
		}
		if c.hasSerializerFun(cls) {
			return fqName(cls) + ".serializer()"
		}
		return ""
	}
	// The serializers of the type arguments: a projection's type, and
	// Any? for a star, as the plugin takes them.
	arg := func(i int) string { return c.serialTypeArg(t, i, scope, ctx, ref) }
	of := func(class string, n int) string {
		args := make([]string, n)
		for i := range args {
			if args[i] = arg(i); args[i] == "" {
				return ""
			}
		}
		return "kotlinx.serialization.internal." + class + "(" + strings.Join(args, ", ") + ")"
	}
	name := cls.KotlinName
	if name == "" {
		name = cls.Name
	}
	switch name {
	// The plugin's standard serializers, of the classes it names: others,
	// such as MutableCollection and MutableMap.MutableEntry, are
	// interfaces, written polymorphically (below).
	case "kotlin/collections/List", "kotlin/collections/MutableList", "kotlin/collections/Collection",
		"java/util/List", "java/util/ArrayList", "java/util/Collection":
		return of("ArrayListSerializer", 1)
	case "kotlin/collections/Set", "kotlin/collections/MutableSet", "java/util/Set", "java/util/LinkedHashSet":
		return of("LinkedHashSetSerializer", 1)
	case "java/util/HashSet":
		return of("HashSetSerializer", 1)
	case "kotlin/collections/Map", "kotlin/collections/MutableMap", "java/util/Map", "java/util/LinkedHashMap":
		return of("LinkedHashMapSerializer", 2)
	case "java/util/HashMap":
		return of("HashMapSerializer", 2)
	case "kotlin/collections/Map.Entry", "java/util/Map$Entry":
		return of("MapEntrySerializer", 2)
	case "kotlin/Pair":
		return of("PairSerializer", 2)
	case "kotlin/Triple":
		return of("TripleSerializer", 3)
	case "kotlin/time/Instant", "kotlin/uuid/Uuid":
		return c.serialRuntime(name[strings.LastIndexByte(name, '/')+1:] + "Serializer")
	}
	if cls.Array {
		if cls != types.ArrayClass {
			// IntArray and the other primitive arrays.
			m := serialPrimitives[cls.Elem.K]
			if m == "" || m == "String" {
				return ""
			}
			return c.serialRuntime(m + "ArraySerializer")
		}
		// Array<T>, of the elements' class and serializer.
		if t.A == nil {
			return ""
		}
		elem := t.A.Get(0).T
		if t.A.Get(0).V == types.Star {
			elem = types.AnyType.Nullable()
		}
		lit := serialClassLiteral(elem, true)
		s := arg(0)
		if lit == "" || s == "" {
			return ""
		}
		s = "kotlinx.serialization.internal.ReferenceArraySerializer(" + lit + ", " + s + ")"
		if t.A.Get(0).V != types.Inv {
			// A serializer of Array<E> of a projection's type E, as the
			// plugin's code passes it for Array<*> or Array<in E>.
			typ, ok := kotlinTypeOf(t.NonNull(), true)
			if !ok {
				return ""
			}
			s = "(" + s + " as kotlinx.serialization.KSerializer<" + typ + ">)"
		}
		return s
	}
	if len(cls.TypeParams) > 0 && c.hasGenericSerializerFun(cls) {
		// A generic class's companion's serializer() takes its type
		// arguments' serializers.
		args := make([]string, len(cls.TypeParams))
		for i := range args {
			if args[i] = arg(i); args[i] == "" {
				return ""
			}
		}
		return fqName(cls) + ".serializer(" + strings.Join(args, ", ") + ")"
	}
	if cls.Interface && !cls.Sealed && len(cls.TypeParams) > 0 {
		// A generic interface, written polymorphically, as one that isn't
		// (below), of the serializer of none of its type arguments; but
		// kotlinc's plugin reports those it finds none for.
		lit := serialClassLiteral(t, false)
		if lit == "" || !c.serialPolymorphicArgs(t, scope, ctx, ref) {
			return ""
		}
		return "kotlinx.serialization.PolymorphicSerializer(" + lit + ")"
	}
	if len(cls.TypeParams) > 0 || cls.Array {
		return ""
	}
	if s := c.serializerObject(cls); s != nil {
		return fqName(s.Outer) + ".`$serializer`"
	}
	if c.hasSerializerFun(cls) {
		return fqName(cls) + ".serializer()"
	}
	if s := cls.SerialWith; s != nil {
		s.Ensure()
		if s.Object {
			return fqName(s)
		}
		return fqName(s) + "()"
	}
	if cls.Entries != nil {
		return fmt.Sprintf("kotlinx.serialization.internal.createSimpleEnumSerializer(%q, %s.values())", fqName(cls), fqName(cls))
	}
	if cls.Interface && !cls.Sealed {
		// Any interface, the JDK's and the standard library's too
		// (Runnable, CharSequence), as kotlinc's plugin writes it.
		return "kotlinx.serialization.PolymorphicSerializer(" + fqName(cls) + "::class)"
	}
	return ""
}

// serialPolymorphicArgs reports whether kc knows a serializer of each of
// the type arguments of t, a generic interface written polymorphically,
// written in ref (or nil): its PolymorphicSerializer takes none, but
// kotlinc's plugin reports SERIALIZER_NOT_FOUND for one it finds none
// for, as c.serialMissing then records. It skips star projections and
// type parameters, as kotlinc's plugin does.
func (c *Checker) serialPolymorphicArgs(t types.Type, scope serialScope, ctx *serialFileContext, ref *syntax.TypeRef) bool {
	if t.A == nil {
		return true
	}
	for i, a := range t.A.List {
		if a.V == types.Star || a.T.K == types.TypeParam {
			continue
		}
		if c.serialTypeArg(t, i, scope, ctx, ref) == "" {
			return false
		}
	}
	return true
}

// serialRuntime returns the qualified name of the serializer object name
// of kotlinx.serialization's runtime, kotlinx.serialization.internal.name,
// or "" if the runtime on the class path doesn't have it.
func (c *Checker) serialRuntime(name string) string {
	if c.u.ext.class("kotlinx/serialization/internal/"+name) == nil {
		return ""
	}
	return "kotlinx.serialization.internal." + name
}

// serialClassLiteral returns the class literal of type t's class, X::class,
// or "" for a type without one. For a primitive type, it is its box's if
// boxed is set, as the plugin passes a ReferenceArraySerializer the class
// of the array's elements.
func serialClassLiteral(t types.Type, boxed bool) string {
	t = t.NonNull()
	if t.K == types.Class {
		if t.IsFunc() {
			return serialFuncClassLiteral(t)
		}
		if t.C.Interface && t.A != nil {
			// A generic interface's, cast to a KClass of t, as a function
			// type's: of Array<Crate<Int>>, not Array<Crate<*>>.
			typ, ok := kotlinTypeOf(t, true)
			if !ok {
				return ""
			}
			return "(" + fqName(t.C) + "::class as kotlin.reflect.KClass<" + typ + ">)"
		}
		return fqName(t.C) + "::class"
	}
	if b := serialBoxes[t.K]; b != "" && boxed {
		// The boxed class, of which the runtime makes the array:
		// Integer[] for an Array<Int>, as kotlinc's plugin passes it.
		return "java.lang." + b + "::class"
	}
	if t.K == types.TypeParam || t.K == types.Null || t.K == types.Nothing {
		return ""
	}
	s, ok := kotlinTypeOf(t, false)
	if !ok {
		return ""
	}
	return s + "::class"
}

// serialFuncClassLiteral returns the class literal of the JVM interface
// of function type t, as kotlinc's plugin's code names it:
// kotlin.jvm.functions.FunctionN of its N parameters, with its contexts
// and receiver, and a suspend function's continuation, or FunctionN past
// types.MaxArity. It is cast to a KClass of t, which the serializers made
// of it then serialize: to the checker, a suspend function isn't the
// FunctionN+1 it is on the JVM, nor an Array<() -> Unit> an
// Array<Function0<*>>. It returns "" for a composable function type,
// whose interface the Compose plugin gives more parameters.
func serialFuncClassLiteral(t types.Type) string {
	if t.IsComposableFunc() {
		return ""
	}
	typ, ok := kotlinTypeOf(t.NonNull(), true)
	if !ok {
		return ""
	}
	n := t.A.Len() - 1
	if t.IsSuspendFunc() {
		n++
	}
	cls := "FunctionN"
	if n <= types.MaxArity {
		cls = "Function" + strconv.Itoa(n)
	}
	return "(kotlin.jvm.functions." + cls + "::class as kotlin.reflect.KClass<" + typ + ">)"
}

// serialBoxes are the Java classes of the primitive types' boxes.
var serialBoxes = map[types.Kind]string{
	types.Int: "Integer", types.Long: "Long", types.Short: "Short", types.Byte: "Byte", types.Char: "Character",
	types.Float: "Float", types.Double: "Double", types.Bool: "Boolean",
}

// serializerObject returns the $serializer object that the plugin gave
// class cls, or nil.
func (c *Checker) serializerObject(cls *types.ClassSym) *types.ClassSym {
	if cd, ok := cls.Decl.(*syntax.ClassDecl); cls.SerialWith != nil || ok && customSerializer(cd) != nil {
		// The class's serializer is the one it names, not the $serializer
		// that @KeepGeneratedSerializer keeps.
		return nil
	}
	var s *types.ClassSym
	if cls.External {
		s = c.u.ext.class(cls.Name + "$$serializer")
		if s != nil {
			s.Ensure()
			s.Outer = cls
		}
	} else if cd, ok := cls.Decl.(*syntax.ClassDecl); ok && cd.Serial != nil {
		s = cls.Nested["$serializer"]
	}
	if s == nil || !s.Object {
		return nil
	}
	return s
}

// hasGenericSerializerFun reports whether generic class cls's companion
// object has the serializer() that the plugin gives a generic class,
// which takes a serializer for each of its type parameters.
func (c *Checker) hasGenericSerializerFun(cls *types.ClassSym) bool {
	comp := cls.Companion
	if comp == nil {
		return false
	}
	comp.Ensure()
	n := len(cls.TypeParams)
	for _, f := range comp.Methods["serializer"] {
		if len(f.Params) == n && len(f.TypeParams) == n && !f.Ext {
			return true
		}
	}
	return false
}

// hasSerializerFun reports whether class cls, an object, or its companion
// object has a function serializer() without parameters: what the plugin
// gives classes that its serializers serialize.
func (c *Checker) hasSerializerFun(cls *types.ClassSym) bool {
	target := cls
	if !cls.Object {
		target = cls.Companion
	}
	if target == nil {
		return false
	}
	target.Ensure()
	for _, f := range target.Methods["serializer"] {
		if len(f.Params) == 0 && len(f.TypeParams) == 0 && !f.Ext {
			return true
		}
	}
	return false
}

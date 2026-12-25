package check

import (
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/cmap"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// classTable turns class files into symbols. Each class gets one ClassSym
// when it is first referenced; its members are read when first used.
// Body checking runs in parallel, so this is safe for concurrent use.
type classTable struct {
	*tableShared
	cp *classpath.Path // nil: no class path
	// sources finds the program's classes by internal name, which the
	// class path's classes of Java sources name. Checking sets it once
	// the program's classes are declared.
	sources atomic.Pointer[func(string) *types.ClassSym]
	// shadow finds the program's classes by internal name, which take
	// the place of the class path's of their names, as K2's symbol
	// providers look in the program's sources first: the class path's
	// signatures and supertypes that name such a class name the
	// program's. Checking sets it on a table of its own (see private).
	shadow atomic.Pointer[func(string) *types.ClassSym]

	// parent is set on a check's table of its Java sources, whose class
	// path is an overlay of parent's: see withSources. It has the
	// classes of the sources, and finds the others in parent, which
	// never sees them.
	parent *classTable
	srcMu  sync.Mutex
	srcM   map[string]*types.ClassSym

	// base is set on a layer's table (see Library.Layer): the shared
	// table of the class path that cp is a layer over, which reads the
	// classes and packages that cp's own entries don't have (see
	// ownerOf). ownPkgs are the packages, dotted, of cp's own entries.
	base    *classTable
	ownPkgs map[string]bool
}

// tableShared is the part of a class table its children share: the
// classes of the class path and what is computed from them.
type tableShared struct {
	mu sync.Mutex
	m  map[string]*types.ClassSym
	// decoded holds the Kotlin metadata markValue decoded, by class name,
	// until load takes it.
	decoded sync.Map
	// arities caches arity's results, by class path and class name.
	arities sync.Map
	// jsr305 caches what annotation classes are to JSR-305 (see
	// jsr305.go).
	jsr305 jsr305Cache

	// kotlin is set when the Kotlin standard library is on the class path:
	// Kotlin declarations are then read from metadata (see kotlin.go).
	kotlin bool
	// serialization is Library.Serialization: see friend.
	serialization bool
	// hidden is set by Library.KeepHidden: every Java class keeps the
	// members Kotlin can't use, as Java source classes do.
	hidden bool
	// javaTypes is set by Library.JavaTypes: Java declarations
	// annotated @NotNull or @Nullable have non-null or nullable types,
	// and inner classes have their outer classes' type parameters.
	javaTypes bool
	// api is Library.SetAPIVersion's API version, "" for
	// classfile.DefaultAPIVersion.
	api string
	// jsr is Library.SetJSR305's settings, the zero value for kotlinc's
	// default.
	jsr JSR305
	// jspecify is Library.SetJSpecify's report level of jSpecify's
	// annotations, levelUnset for kotlinc's default, strict (see
	// loadJava).
	jspecify ReportLevel
	// annView is what stands for the annotations whose report levels
	// Library.SetNullabilityAnnotations changes from their defaults, by
	// descriptor, in the views loadJava returns; nil for none.
	annView map[string]viewRepl
	// jspecifyViews holds the views of Java classes' class files that
	// loadJava returns, by the class path's *classfile.Info, in the
	// root table.
	jspecifyViews sync.Map
	funcs         *types.Functions // the interfaces of function types
	kotlinTable

	// Results that depend only on loaded classes; those of the program's
	// classes are in Universe.local.
	caches
	// defaults has a sync.Once for each method whose inherited default
	// values inheritExtDefaults looked for.
	defaults     sync.Map // *types.FunSym -> *sync.Once
	inlineBodies sync.Map // inlineKey -> func() (*inline.Body, error)
	// scopes are the type parameters of the Kotlin classes loaded, by
	// their metadata's ids, which their inner classes' metadata uses.
	scopes sync.Map // *types.ClassSym -> tscope
}

// root returns the table of the shared class path: t, or t's parent.
func (t *classTable) root() *classTable {
	if t.parent != nil {
		return t.parent
	}
	return t
}

// withSources returns a table of the classes of cp, an overlay of t's
// class path with Java sources, over t.
func (t *classTable) withSources(cp *classpath.Path) *classTable {
	t = t.root()
	return &classTable{tableShared: t.tableShared, cp: cp, parent: t, srcM: map[string]*types.ClassSym{}}
}

// private returns a new table of t's class path, with t's settings,
// which shares nothing with t: a check whose program has classes of the
// names of the class path's own reads the class path anew, so that
// those classes take the place of the class path's in its signatures
// (see shadow) without a library that checks share (see Libraries in
// internal/driver, and analysis/ka) seeing them.
func (t *classTable) private() *classTable {
	root := t.root()
	n := newClassTable(root.cp)
	n.serialization, n.hidden, n.javaTypes, n.api, n.jsr, n.jspecify = root.serialization, root.hidden, root.javaTypes, root.api, root.jsr, root.jspecify
	if t.parent != nil {
		return n.withSources(t.cp)
	}
	return n
}

// shadowedBy reports whether a class of files has the name of a class
// of t's class path that isn't one of the program's Java sources.
func (t *classTable) shadowedBy(files []*syntax.File) bool {
	root := t.root()
	if root.cp == nil {
		return false
	}
	for _, f := range files {
		pkg := strings.ReplaceAll(f.Package, ".", "/")
		if pkg != "" {
			pkg += "/"
		}
		for _, d := range f.Decls {
			cd, ok := d.(*syntax.ClassDecl)
			if !ok {
				continue
			}
			name := pkg + cd.Name
			if root.cp.Has(name) && (t.cp == nil || !t.cp.IsSource(name)) {
				return true
			}
		}
	}
	return false
}

// sourceClass returns the class of the Java sources with the given name.
func (t *classTable) sourceClass(name string) *types.ClassSym {
	t.srcMu.Lock()
	defer t.srcMu.Unlock()
	c, ok := t.srcM[name]
	if !ok {
		c = types.NewExternal(name, t.load)
		c.Source = true
		t.srcM[name] = c
	}
	return c
}

// caches hold results that checking asks for again and again: supertypes
// with their type arguments, and the methods of a class by name.
type caches struct {
	supers     cmap.Map[superKey, superResult]
	subclasses cmap.Map[classPair, bool]      // see isSubclass
	inters     cmap.Map[interKey, types.Type] // see intersect
	unions     cmap.Map[unionKey, types.Type] // see internUnion
	methods    cmap.Map[methodsKey, []*types.FunSym]
}

type classPair struct{ cls, target *types.ClassSym }

// cache returns the caches for a result computed from ts: the library's
// if they name only the class path's classes (or those every check
// shares), and no type parameters; the universe's otherwise. A library
// can serve check after check (see analysis/ka), and so mustn't keep the
// symbols of any one program.
func (u *Universe) cache(ts ...types.Type) *caches {
	for _, t := range ts {
		if t.Has(programType) {
			return &u.local
		}
	}
	if b := u.ext.base; b != nil {
		// A layer's library keeps the results that name its own classes;
		// the others are its base's, which the next compile shares.
		for _, t := range ts {
			if t.Has(u.ext.layerType) {
				return &u.ext.caches
			}
		}
		return &b.caches
	}
	return &u.ext.caches
}

func programType(t types.Type) bool {
	switch t.K {
	case types.Class:
		return t.C == nil || !t.C.External && !t.C.Global || t.C.Source
	case types.TypeParam, types.TypeVar:
		return true
	}
	return false
}

type superKey struct {
	t      types.Type
	target *types.ClassSym
}

type superResult struct {
	t  types.Type
	ok bool
}

type methodsKey struct {
	cls  *types.ClassSym
	name string
}

func newClassTable(cp *classpath.Path) *classTable {
	t := &classTable{tableShared: &tableShared{m: map[string]*types.ClassSym{}, funcs: types.KcFunctions}, cp: cp}
	if cp != nil && cp.HasKotlin() {
		t.kotlin = true
		t.funcs = types.KotlinFunctions
		t.collections = map[string]*types.ClassSym{}
		t.raw = map[string]*types.ClassSym{}
	}
	return t
}

// javaSource reports whether cls is a class of the program's Java
// sources: one of an overlay's (see withSources), or one the class path
// has from a source file.
func (t *classTable) javaSource(cls *types.ClassSym) bool {
	return cls.Source || cls.External && t.cp != nil && t.cp.IsSource(cls.Name)
}

// class returns the class with the given internal name, or nil if it is
// not on the class path. With the Kotlin standard library, the Java
// collection interfaces are the mutable collection types, and the
// function interfaces are function types.
func (t *classTable) class(name string) *types.ClassSym {
	if o := t.ownerOf(name); o != t {
		if c := o.class(name); c != nil {
			return c
		}
		// The layer's Java sources name the program's classes, which the
		// base, shared by other programs, never sees.
		if src := t.sources.Load(); src != nil {
			return (*src)(name)
		}
		return nil
	}
	if t.parent != nil {
		if t.cp.IsSource(name) {
			return t.sourceClass(name)
		}
		if c := t.parent.class(name); c != nil {
			return c
		}
		if src := t.sources.Load(); src != nil {
			return (*src)(name)
		}
		return nil
	}
	// Most names looked up are of no class: Outer$name for a member, or
	// pkg/Name for a simple name in each star and default import. The
	// filter of the class path's names rules most of them out cheaply.
	if t.cp != nil && t.shadow.Load() == nil && t.sources.Load() == nil && !(t.kotlin && maybeSynthetic(name)) && !t.cp.MayHave(classpath.Hash(name)) && t.builtinOnly(name) == nil {
		if verifyFilter {
			t.verifyAbsent(name, t.rootClass(name))
		}
		return nil
	}
	return t.rootClass(name)
}

// rootClass is class of the root table, without the filter.
func (t *classTable) rootClass(name string) *types.ClassSym {
	// A class looked up before, as most are, is in the map, which holds
	// only classes of the class path that aren't Kotlin's synthetic ones
	// below: only a shadowing class comes before it.
	t.mu.Lock()
	c, ok := t.m[name]
	t.mu.Unlock()
	if ok {
		if sh := t.shadow.Load(); sh != nil {
			if s := (*sh)(name); s != nil {
				return s
			}
		}
		return c
	}
	if t.kotlin {
		if id, ok := mutableOf[name]; ok {
			return t.kclass(id)
		}
		if n, ok := functionArity(name, types.KotlinFunctionPackage); ok {
			return t.funcs.Class(n)
		}
		if n, ok := functionArity(name, "kotlin/reflect/K"); ok {
			return t.kfunction(n, kfunPlain)
		}
		if n, ok := functionArity(name, "kotlin/reflect/KSuspend"); ok {
			return t.kfunction(n, kfunSuspend)
		}
		if n, ok := functionArity(name, "kotlin/coroutines/Suspend"); ok {
			return t.funcs.SuspendClass(n) // kotlin.coroutines.SuspendFunction1, suspend (P1) -> R
		}
	}
	if sh := t.shadow.Load(); sh != nil {
		if c := (*sh)(name); c != nil {
			return c
		}
	}
	builtin := false
	if t.cp == nil || !t.cp.Has(name) {
		if src := t.sources.Load(); src != nil {
			if c := (*src)(name); c != nil {
				return c
			}
		}
		if builtin = t.builtinOnly(name) != nil; !builtin {
			return nil
		}
	}
	// Whether it is a value class is known before anyone sees it: a
	// type's descriptor depends on it, as a field's of Compose's Color,
	// whose members may never be loaded.
	c = types.NewExternal(name, t.load)
	if !builtin && !t.markValue(c) {
		c = nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.m[name]; ok {
		return old
	}
	t.m[name] = c
	return c
}

func (t *classTable) hasPackage(pkg string) bool {
	return t.cp != nil && (t.cp.HasPackage(pkg) || t.builtinOnlyPackage(pkg))
}

// hasPackageTree reports whether a package, or a package inside it, has a
// class on the class path, by its internal name.
func (t *classTable) hasPackageTree(pkg string) bool {
	if t.cp == nil {
		return false
	}
	_, ok := t.cp.Classes(pkg)
	return ok
}

// load fills in a class's supertypes and public members.
func (t *classTable) load(cls *types.ClassSym) {
	orig, err := t.cp.Load(cls.Name)
	if err != nil {
		if kc := t.builtinOnly(cls.Name); kc != nil {
			t.loadBuiltin(cls, kc)
			return
		}
		cls.Missing = true
		return
	}
	// The class's annotations and its methods' are orig's: info has
	// jSpecify's as its report level makes them for nullability.
	info := t.javaView(orig)
	cls.JVMMethods = make(map[string]uint16, len(info.Methods))
	for _, m := range info.Methods {
		cls.JVMMethods[m.Name+m.Desc] = m.Access
	}
	cls.StabilityInferred = info.StabilityInferred
	cls.Deprecated = classFileDeprecation(info.DeprecationAt(t.api))
	cls.OptInLevel, cls.SubclassOptIn = info.OptInLevel, info.SubclassOptIn
	cls.JavaSealed = info.Sealed
	if info.Sealed && len(info.Permitted) > 0 {
		// A when over it needs no else if it covers these, as kotlinc
		// sees it.
		for _, n := range info.Permitted {
			if sub := t.class(n); sub != nil {
				cls.Subclasses = append(cls.Subclasses, sub)
			}
		}
		cls.Sealed = len(cls.Subclasses) > 0
	}
	cls.RecordComponents = info.RecordComponents
	cls.MustUseReturnValues = slices.ContainsFunc(info.Invisible, mustUseAnnotation) || slices.ContainsFunc(info.Visible, mustUseAnnotation)
	cls.ValueBased = slices.Contains(info.Visible, "Ljdk/internal/ValueBased;") || slices.Contains(info.Invisible, "Ljdk/internal/ValueBased;")
	cls.AnnotationValues = orig.AnnotationValues
	for _, a := range slices.Concat(orig.Invisible, orig.Visible) {
		if strings.HasPrefix(a, "L") && strings.HasSuffix(a, ";") {
			if c := t.class(a[1 : len(a)-1]); c != nil {
				cls.Annotations = append(cls.Annotations, c)
			}
		}
	}
	if info.SerialWith != "" {
		cls.SerialWith = t.class(info.SerialWith)
	}
	if info.Access&classfile.AccAnnotation != 0 {
		cls.Retention = types.RetentionOf(info.Retention)
		if cls.Retention == types.NoRetention {
			cls.Retention = types.RetentionBinary // Java's default, CLASS
		}
		if info.Repeatable != "" {
			cls.Container = t.class(info.Repeatable)
		}
		cls.Repeatable = cls.Container != nil || slices.ContainsFunc(cls.Annotations, func(a *types.ClassSym) bool {
			return a.Name == "kotlin/annotation/Repeatable"
		})
		known := true // a Java source's too, when its @Target is written
		switch {
		case info.KotlinTargets != nil && info.Kotlin == nil:
			// A Java annotation class with a @kotlin.annotation.Target
			// applies where it or its @java.lang.annotation.Target allows,
			// as kotlinc has it: without the latter, to Java's
			// declarations, which a property isn't.
			java := javaDeclTargets
			if info.JavaTargets != nil {
				java = types.JavaTargets(info.JavaTargets)
			}
			cls.Targets = types.KotlinTargets(info.KotlinTargets) | java
		case info.KotlinTargets != nil:
			cls.Targets = types.KotlinTargets(info.KotlinTargets)
		case info.Kotlin != nil:
			cls.Targets = types.DefaultTargets // a Kotlin annotation class without @Target
		default:
			// A Java annotation class: without @Target, or with
			// TYPE_USE, which Kotlin may apply to a declaration's type,
			// kc doesn't check where it is written.
			cls.Targets = types.JavaTargets(info.JavaTargets)
			known = known && info.JavaTargets != nil && cls.Targets&types.TargetType == 0
		}
		if cls.Name == "java/lang/Deprecated" {
			// kotlinc reads it as kotlin.Deprecated, which applies to
			// properties: without a field, as val x get() = 1.
			cls.Targets |= types.TargetProperty
		}
		cls.TargetsKnown = known
		cls.RecordComponent = info.JavaTargets == nil || slices.Contains(info.JavaTargets, "RECORD_COMPONENT")
		cls.TargetsRead = known || info.KotlinTargets != nil || info.Kotlin != nil || info.JavaTargets != nil
	}
	cls.MethodAnnotations = func(name, desc string) (*classfile.MethodAnnotations, error) {
		b, err := t.cp.Bytes(cls.Name)
		if err != nil {
			return nil, err
		}
		return classfile.ReadMethodAnnotations(b, name, desc)
	}
	if t.kotlin && info.Kotlin != nil && info.Kotlin.K == kmeta.KindClassFile {
		kc, err := (*kmeta.Class)(nil), error(nil)
		if v, ok := t.decoded.LoadAndDelete(cls.Name); ok {
			kc = v.(*kmeta.Class) // decoded by markValue
		} else {
			kc, err = kmeta.ReadClass(info.Kotlin)
		}
		if err == nil {
			cls.FromKotlin = true
			cls.PreRelease = info.Kotlin.XI&kmeta.XIPreRelease != 0
			t.loadKotlin(cls, info, kc)
			return
		}
	}
	cls.Interface = info.Access&classfile.AccInterface != 0
	cls.Abstract = info.Access&(classfile.AccAbstract|classfile.AccInterface) != 0
	cls.Final = info.Access&classfile.AccFinal != 0
	cls.Private = info.Access&classfile.AccPublic == 0
	cls.PackagePrivate = cls.Private && (info.Inner == nil || info.Inner.Access&classfile.AccPrivate == 0)
	cls.ProtectedNested = info.Inner != nil && info.Inner.Access&classfile.AccProtected != 0
	if (cls.ProtectedNested || cls.Private && !cls.PackagePrivate) && cls.Outer == nil {
		if i := strings.LastIndexByte(cls.Name, '$'); i > 0 {
			cls.JavaOuter = t.class(cls.Name[:i])
		}
	}
	// The package-private members of Java classes are their package's
	// code's, which Kotlin code in another module may be, but not the
	// JDK's.
	samePkg := cls.PackagePrivate || !jdkPackage(cls.Name) || t.cp != nil && (t.cp.IsSource(cls.Name) || t.cp.Friend(cls.Name))
	if info.Super != "" {
		cls.Super = t.class(info.Super)
		if cls.Super == nil {
			if m := t.javaMissingClass(info.Super); m != nil {
				cls.MissingJavaSupers = append(cls.MissingJavaSupers, m)
			}
		}
	}
	for _, name := range info.Interfaces {
		if i := t.class(name); i != nil {
			cls.Interfaces = append(cls.Interfaces, i)
		} else if m := t.javaMissingClass(name); m != nil {
			cls.MissingJavaSupers = append(cls.MissingJavaSupers, m)
		}
	}
	// A nested class that isn't static is an inner class, as a Kotlin
	// one is: its constructors take the outer class's instance first,
	// outer.Inner() passes it, and it sees its outer classes' type
	// parameters, after its own.
	var outer []*types.TypeParamSym
	if info.Inner != nil && info.Inner.Outer != "" && info.Inner.Access&classfile.AccStatic == 0 &&
		info.Access&(classfile.AccInterface|classfile.AccEnum|classfile.AccAnnotation) == 0 {
		if o := t.class(info.Inner.Outer); o != nil && !ensured(o).Interface {
			cls.Inner, cls.Outer = true, o
			outer = o.TypeParams
		}
	}
	if info.Inner != nil && info.Inner.Outer != "" && cls.Outer == nil && t.cp != nil && t.cp.IsSource(cls.Name) {
		cls.SourceOuter = t.class(info.Inner.Outer)
	}
	// jSpecify's null-marked code: the class's members' by default.
	classMarked := t.javaTypes && !t.defaultsDisabled() && t.nullMarkedClass(cls.Name, info)
	if info.Sig != "" || len(outer) > 0 {
		t.classSignature(cls, info.Sig, outer, info.BoundAnnotations, info.TypeNulls, classMarked)
	}
	pure := t.pureInterface(cls, info)
	if pure != nil && t.kotlin {
		addPureSuper(cls, pure)
	}
	cls.Methods = map[string][]*types.FunSym{}
	cls.Statics = map[string][]*types.FunSym{}
	cls.Fields = map[string]*types.VarSym{}
	// A class of the program's Java sources keeps the members Kotlin
	// can't use too, apart, for the Analysis API, which lists them.
	source := t.hidden || t.cp.IsSource(cls.Name)
	if source {
		cls.JavaHidden = &types.JavaHidden{}
	}
	var scopes []jsr305Scope // the defaults of JSR-305's qualifier around the members
	if t.javaTypes {
		scopes = t.jsr305Scopes(info)
		t.warnTypeParams(cls.TypeParams[:len(cls.TypeParams)-cls.OuterParams], info.BoundAnnotations, scopes)
		for i, tp := range cls.TypeParams[:len(cls.TypeParams)-cls.OuterParams] {
			if i < len(info.BoundAnnotations) && len(tp.Bounds) > 0 {
				tp.WarnBoundMut = warnMutOf(info.BoundAnnotations[i], tp.Bounds[0])
			}
		}
	}
	supers := sync.OnceValue(func() map[string][]superMethod { return t.superMethods(info) })
	for mi, m := range info.Methods {
		if m.Default != nil && info.Access&classfile.AccAnnotation != 0 {
			if cls.AnnotationDefaults == nil {
				cls.AnnotationDefaults = map[string]*classfile.ElementValue{}
			}
			cls.AnnotationDefaults[m.Name] = m.Default
		}
		if info.Access&classfile.AccAnnotation != 0 && m.Access&(classfile.AccStatic|classfile.AccSynthetic) == 0 && strings.HasPrefix(m.Desc, "()") {
			cls.AnnotationOrder = append(cls.AnnotationOrder, m.Name)
		}
		if m.Access&(classfile.AccSynthetic|classfile.AccBridge) != 0 {
			continue
		}
		// Protected members are for subclasses, which can be Kotlin classes.
		pkgPrivate := samePkg && packagePrivate(m.Access)
		hidden := m.Access&(classfile.AccPublic|classfile.AccProtected) == 0 && !pkgPrivate
		if hidden && m.Name == "<init>" && m.Access&classfile.AccPrivate != 0 {
			cls.PrivateCtors = true
		}
		if hidden && !source {
			continue
		}
		f := &types.FunSym{Name: m.Name, Owner: cls, Desc: m.Desc, Static: m.Access&classfile.AccStatic != 0, Operator: true, Resolved: true,
			Protected: m.Access&classfile.AccProtected != 0, PackagePrivate: pkgPrivate, Final: m.Access&classfile.AccFinal != 0 || cls.Final,
			Private: hidden && m.Access&classfile.AccPrivate != 0}
		// A varargs method's last parameter is parsed as its element type.
		desc, sig := m.Desc, m.Sig
		varargs := m.Access&classfile.AccVarargs != 0
		vok := true
		if varargs {
			desc, vok = varargElem(desc)
			if sig != "" {
				var sok bool
				sig, sok = varargElem(sig)
				vok = vok && sok
			}
		}
		ok := t.signature(f, desc, !source)
		if ok && m.Name == "<init>" && cls.Inner && len(f.Params) > 0 && f.Params[0].Type.NonNull().C == cls.Outer {
			// The outer instance, which javac's signature leaves out, as
			// Kotlin does: outer.Inner(x) passes it.
			f.Params = f.Params[1:]
		}
		marked := t.javaTypes && (m.NullMarked > 0 && !t.defaultsDisabled() || m.NullMarked == 0 && classMarked)
		if sig != "" {
			ok = t.methodSignature(f, cls, sig, len(f.Params), m.BoundAnnotations, m.TypeNulls, marked)
		}
		for _, p := range f.Params {
			p.Type = javaParam(p.Type)
		}
		if off := len(f.Params) - len(m.ParamNames); len(m.ParamNames) > 0 && off >= 0 {
			// A Java source's names, by the last parameters: an inner
			// class's constructor takes its outer instance first.
			f.JavaNames = make([]string, len(f.Params))
			copy(f.JavaNames[off:], m.ParamNames)
		}
		// javac leaves out synthetic parameters, which come first.
		off := len(f.Params) - len(m.ParamAnnotations)
		if t.javaTypes {
			t.enhanceMethod(f, m, off, varargs, marked, scopes)
			t.mergeOverridden(f, m, supers)
		} else if m.Access&classfile.AccAbstract != 0 {
			// An abstract method's parameter of a type parameter's type
			// that is annotated as not null is a T & Any: the lambda for
			// a Java Predicate<T> with test(@NonNull T) takes an Item for
			// a T that is Item?.
			for i, as := range m.ParamAnnotations {
				if off+i < 0 {
					continue
				}
				if pt := f.Params[off+i].Type; pt.P && pt.IsParam() {
					if pt = enhance(classfile.Nullability(as, paramWhen(m, i)), pt); !pt.N {
						pt.D = true
						f.Params[off+i].Type = pt
					}
				}
			}
		}
		if t.javaTypes && (len(scopes) > 0 || len(m.Annotations) > 0 || len(m.ParamAnnotations) > 0 || len(m.TypeNulls) > 0) {
			t.warnSignature(f, m, off, varargs, scopes)
			if f.WarnRet != types.WarnNone || slices.ContainsFunc(f.Params, func(p *types.VarSym) bool { return p.WarnNull != types.WarnNone }) {
				t.agreeWithOverridden(f, m, info)
			}
		}
		if ok {
			enhanceJDK(cls.Name, f)
			javaSuspend(f)
		}
		if varargs && len(f.Params) > 0 {
			p := f.Params[len(f.Params)-1]
			p.Vararg, p.Type = true, types.VarargArray(p.Type)
		}
		f.Unsupported = !ok || !vok
		f.Abstract = m.Access&classfile.AccAbstract != 0
		f.Polymorphic = varargs && m.Access&classfile.AccNative != 0 && strings.HasPrefix(m.Desc, "([Ljava/lang/Object;)") &&
			(cls.Name == "java/lang/invoke/MethodHandle" || cls.Name == "java/lang/invoke/VarHandle")
		d, deprHidden := t.memberDeprecation(&m)
		f.Annotations, f.Deprecated = orig.Methods[mi].Annotations, classFileDeprecation(d)
		f.ReturnValue = t.javaReturnValue(cls, f, f.Annotations)
		// @kotlin.Deprecated(level = HIDDEN) hides a Java method from calls.
		f.Hidden = deprHidden
		hideJDK(cls.Name, f)
		if m.Name == "toString" && len(f.Params) == 0 && kotlinMapped[cls.Name] {
			// Kotlin sees these classes as Kotlin types, whose toString is
			// Any's: a String, not a platform String!.
			f.Ret = types.StringType
		}
		switch {
		case m.Name == "<clinit>":
		case hidden:
			if m.Name == "<init>" {
				f.Ret = types.ClassType(cls)
				if info.Access&classfile.AccEnum != 0 && strings.HasPrefix(m.Desc, "(Ljava/lang/String;I") && len(f.Params) >= 2 && !strings.HasPrefix(m.Sig, "(Ljava/lang/String;I") {
					// javac's enum constructor takes the entry's name and
					// ordinal first, which the source doesn't declare.
					f.Params = f.Params[2:]
				}
			}
			cls.JavaHidden.Methods = append(cls.JavaHidden.Methods, f)
		case m.Name == "<init>":
			// An abstract class's constructors are for its subclasses.
			f.Ret = types.ClassType(cls)
			cls.Ctors = append(cls.Ctors, f)
			if names := builtinParams[cls.Name+m.Desc]; len(names) == len(f.Params) {
				for i, p := range f.Params {
					p.Name = names[i]
				}
			}
		case f.Static:
			cls.Statics[m.Name] = append(cls.Statics[m.Name], f)
		default:
			cls.Methods[m.Name] = append(cls.Methods[m.Name], f)
		}
	}
	if t.kotlin {
		inheritPure(cls, pure)
	}
	mapCollectionMembers(cls, pure != nil)
	purelyImplement(cls, pure)
	kotlinParamNames(cls)
	builtinParamNames(cls)
	if cls.Name == "java/lang/Number" {
		// Kotlin's Number converts with toInt() and the others, its
		// intValue() methods on the JVM. They are all abstract, though
		// Java's byteValue() and shortValue() aren't: a subclass of the
		// program implements them, and has the Java methods as bridges.
		for _, conv := range numberConversions {
			for _, f := range cls.Methods[conv[1]] {
				k := *f
				k.Name, k.JVMName, k.Abstract = conv[0], conv[1], true
				cls.Methods[conv[0]] = append(cls.Methods[conv[0]], &k)
			}
		}
		// And toChar(), which java.lang.Number doesn't have: kotlinc
		// compiles its calls as toInt().toChar(), and an override is an
		// ordinary method. It is deprecated, an error from Kotlin 2.3 on.
		cls.Methods["toChar"] = append(cls.Methods["toChar"], &types.FunSym{Name: "toChar", Owner: cls, Ret: types.CharType,
			Builtin: types.ToChar, Desc: "()C", Resolved: true, Deprecated: &numberToCharDeprecation})
	}
	if info.Access&classfile.AccEnum != 0 && cls.Entries == nil {
		cls.Entries = []string{} // an enum, even without entries
	}
	for _, fd := range info.Fields {
		pkgPrivate := samePkg && packagePrivate(fd.Access)
		if fd.Access&classfile.AccStatic == 0 && (fd.Access&(classfile.AccPublic|classfile.AccProtected) != 0 || pkgPrivate) && fd.Access&classfile.AccSynthetic == 0 {
			// An instance field: a property to Kotlin, as AbstractList's
			// modCount is in its subclasses.
			if ft, ok := t.fieldType(fd.Desc); ok && ft.K != types.Unit {
				if fd.Sig != "" {
					if st, sok := t.fieldSignature(fd.Sig, cls.TypeParams, classMarked); sok {
						ft = st
					}
				}
				if cls.JavaFields == nil {
					cls.JavaFields = map[string]*types.VarSym{}
				}
				if prev := cls.JavaFields[fd.Name]; prev != nil {
					prev.Ambiguous = true
					continue
				}
				fieldType, notNullColl := t.fieldNullabilityColl(fd, javaFieldType(ft), classMarked, scopes)
				cls.JavaFields[fd.Name] = &types.VarSym{Name: fd.Name, Type: fieldType, NotNullColl: notNullColl, WarnNull: t.fieldWarnNull(fd, ft, scopes), WarnMut: t.fieldWarnMut(fd, ft), WarnElems: t.fieldWarnElems(fd, ft, scopes), Kind: types.Prop, Owner: cls, Resolved: true, Final: true,
					JvmField: true, Mutable: fd.Access&classfile.AccFinal == 0, Protected: fd.Access&classfile.AccProtected != 0, PackagePrivate: pkgPrivate,
					Deprecated: t.fieldDeprecation(&fd)}
			}
			continue
		}
		if fd.Access&(classfile.AccPublic|classfile.AccProtected) == 0 && !pkgPrivate || fd.Access&classfile.AccStatic == 0 {
			static := fd.Access&classfile.AccStatic != 0
			if source && fd.Access&classfile.AccSynthetic == 0 && (static || fd.Access&classfile.AccProtected == 0) {
				var tps []*types.TypeParamSym
				if !static {
					tps = cls.TypeParams
				}
				if ft, ok := t.fieldType(fd.Desc); ok && ft.K != types.Unit {
					if fd.Sig != "" {
						if st, sok := t.fieldSignature(fd.Sig, tps, classMarked); sok {
							ft = st
						}
					}
					kind := types.Prop
					if static {
						kind = types.Static
					}
					cls.JavaHidden.Fields = append(cls.JavaHidden.Fields, &types.VarSym{Name: fd.Name, Type: t.fieldNullability(fd, javaFieldType(ft), classMarked, scopes), Kind: kind,
						Owner: cls, Resolved: true, Final: true, JvmField: true, Mutable: fd.Access&classfile.AccFinal == 0,
						Constant: fieldConstant(fd), PackagePrivate: packagePrivate(fd.Access)})
				}
			}
			continue
		}
		if d, hidden := t.memberDeprecation(&fd); source && (hidden || d != nil && d.Level == "HIDDEN") {
			// A static field of the program's Java sources deprecated
			// with level HIDDEN, which isn't a candidate: J.field is
			// unresolved, as its static methods are.
			if fd.Access&classfile.AccStatic != 0 {
				if cls.HiddenStaticFields == nil {
					cls.HiddenStaticFields = map[string]bool{}
				}
				cls.HiddenStaticFields[fd.Name] = true
			}
			continue
		}
		ft, ok := t.fieldType(fd.Desc)
		if fd.Sig != "" {
			ft, ok = t.fieldSignature(fd.Sig, nil, classMarked)
		}
		if prev := cls.Fields[fd.Name]; prev != nil && prev.Kind == types.Static && prev.Owner == cls {
			prev.Ambiguous = true
			continue
		}
		if ok && ft.K != types.Unit {
			fieldType, notNullColl := t.fieldNullabilityColl(fd, ft, classMarked, scopes)
			cls.Fields[fd.Name] = &types.VarSym{Name: fd.Name, Type: fieldType, NotNullColl: notNullColl, WarnNull: t.fieldWarnNull(fd, ft, scopes), WarnMut: t.fieldWarnMut(fd, ft), WarnElems: t.fieldWarnElems(fd, ft, scopes), Kind: types.Static, Owner: cls, Resolved: true,
				Constant: fieldConstant(fd), Mutable: fd.Access&classfile.AccFinal == 0, PackagePrivate: pkgPrivate,
				Protected: fd.Access&classfile.AccProtected != 0, MaybeConst: fd.MaybeConstant, ConstReads: fd.KotlinReads, Deprecated: t.fieldDeprecation(&fd)}
		}
		if fd.Access&classfile.AccEnum != 0 {
			cls.Entries = append(cls.Entries, fd.Name)
		}
	}
}

// javaFieldType returns the type of an instance field from its
// descriptor or signature, ft: a platform type, but for a use of a type
// parameter whose bound is annotated not-null (see javaParamType).
func javaFieldType(ft types.Type) types.Type {
	if ft.IsParam() && ft.Param().JavaNotNull && !ft.N {
		return ft
	}
	return ft.Platform()
}

// fieldNullability returns the type ft of field fd as its annotations
// make it, and its type annotations, under Library.JavaTypes, in
// jSpecify's null-marked code if marked, and the JSR-305 nicknames and
// defaults of level strict, those of scopes among them. A java.lang.Long
// that isn't null stays a platform type: the field holds the box, not a
// Long.
func (t *classTable) fieldNullability(fd classfile.Member, ft types.Type, marked bool, scopes []jsr305Scope) types.Type {
	e, _ := t.fieldNullabilityColl(fd, ft, marked, scopes)
	return e
}

// fieldNullabilityColl is fieldNullability, which also reports whether
// the field's type is a Java collection that its annotations or
// null-marked code make not null (see types.VarSym.NotNullColl).
func (t *classTable) fieldNullabilityColl(fd classfile.Member, ft types.Type, marked bool, scopes []jsr305Scope) (types.Type, bool) {
	if !t.javaTypes {
		return ft, false
	}
	decl := classfile.Nullability(fd.Annotations, fd.When)
	array := arrayDepth(ft)
	as := append(t.withoutTypeAnnotations(decl, array), topTypeNulls(fd.TypeNulls, classfile.TargetField, 0)...)
	scopes = t.withTopDefaults(scopes, topTypeNulls(fd.TypeNulls, classfile.TargetField, 0))
	if fd.Access&classfile.AccEnum == 0 {
		as, _ = t.withStrict(as, withUnknown(warnAnnotations(decl, topTypeNulls(fd.TypeNulls, classfile.TargetField, 0), ft), fd.When), scopes, "FIELD", ft)
	}
	e := enhance(as, withMutability(as, ft))
	notNull := nullKindOf(as) == nullNotNull
	u := t.typeUseOf(fd.TypeNulls, classfile.TargetField, 0, decl, array, false, marked, scopes)
	if u.active() {
		u.topKind = nullKindOf(as)
		e = u.apply(e, nil, true)
		notNull = notNull || u.marked && u.topKind == nullNone
	}
	if e.IsPrimitive() {
		return ft, false
	}
	return e, notNull && javaCollection(e) && e.P
}

// enhanceMethod gives the result and parameters of Java method f, of
// class file member m, the types its nullability annotations and type
// annotations make them, in jSpecify's null-marked code if marked, and
// its JSR-305 nicknames and defaults of level strict, those of scopes
// among them: m.ParamAnnotations are those of f.Params from off.
func (t *classTable) enhanceMethod(f *types.FunSym, m classfile.Member, off int, varargs, marked bool, scopes []jsr305Scope) {
	if own := t.jsr305Defaults(m.Annotations); own != nil {
		scopes = append([]jsr305Scope{own}, scopes...)
	}
	decl := classfile.Nullability(m.Annotations, m.When)
	array := arrayDepth(f.Ret)
	as := append(t.withoutTypeAnnotations(decl, array), topTypeNulls(m.TypeNulls, classfile.TargetReturn, 0)...)
	rscopes := t.withTopDefaults(scopes, topTypeNulls(m.TypeNulls, classfile.TargetReturn, 0))
	if m.Name != "<init>" {
		var flexible bool
		warn := retWarnAnnotations(m, f.Ret)
		if array > 0 {
			warn = t.withoutRedeclaredTypeAnnotations(warn)
		}
		as, flexible = t.withStrict(as, warn, rscopes, "METHOD", f.Ret)
		// @Nonnull(when = UNKNOWN), and a JSR-305 qualifier of level
		// strict that stands for it, keep a platform type that inherits
		// nothing from the methods it overrides (FORCE_FLEXIBILITY).
		f.MergedRet = f.MergedRet || f.Ret.P && (flexible || m.When == "UNKNOWN")
	}
	if m.Name != "<init>" {
		f.WarnRetMut = warnMutOf(as, f.Ret)
	}
	f.Ret = enhanceSignature(as, withMutability(as, f.Ret))
	f.NotNullRet = m.Name != "<init>" && nullKindOf(as) == nullNotNull
	if u := t.typeUseOf(m.TypeNulls, classfile.TargetReturn, 0, decl, array, false, marked && m.Name != "<init>", rscopes); u.active() {
		u.topKind = nullKindOf(as)
		f.MarkedRet = u.marked && u.topKind == nullNone
		f.Ret = u.apply(f.Ret, nil, true)
		f.NotNullRet = f.NotNullRet || f.MarkedRet
	}
	f.NotNullRet = f.NotNullRet && javaCollection(f.Ret) && f.Ret.P
	for j, p := range f.Params {
		var as []string
		if i := j - off; i >= 0 && i < len(m.ParamAnnotations) {
			as = classfile.Nullability(m.ParamAnnotations[i], paramWhen(m, i))
		}
		// Object's equals takes null, whatever null-marked code says of
		// an override's parameter, as in K2.
		marked := marked && !(m.Name == "equals" && m.Desc == "(Ljava/lang/Object;)Z")
		pt := p.Type
		if varargs && j == len(f.Params)-1 {
			// A declaration annotation on a vararg is the array's, not
			// its elements', which the parameter's type is, but for a
			// type annotation, which javac writes on the elements, as
			// jSpecify's.
			u := t.typeUseOf(m.TypeNulls, classfile.TargetParam, j, as, arrayDepth(pt)+1, true, marked, t.paramScopes(m, j, off, scopes))
			if u.active() {
				if e := u.apply(pt, nil, false); !e.IsPrimitive() || pt.IsPrimitive() {
					p.Type = e
				}
			}
			continue
		}
		array := arrayDepth(pt)
		decl := as
		as = append(t.withoutTypeAnnotations(decl, array), topTypeNulls(m.TypeNulls, classfile.TargetParam, j)...)
		var flexible bool
		as, flexible = t.withStrict(as, paramWarnAnnotations(m, j, off, pt), t.paramScopes(m, j, off, scopes), "PARAMETER", pt)
		p.Merged = p.Merged || pt.P && (flexible || j-off >= 0 && paramWhen(m, j-off) == "UNKNOWN")
		e := enhanceSignature(as, withMutability(as, pt))
		u := t.typeUseOf(m.TypeNulls, classfile.TargetParam, j, decl, array, false, marked, t.paramScopes(m, j, off, scopes))
		if u.active() {
			u.topKind = nullKindOf(as)
			e = u.apply(e, nil, true)
		}
		p.Type = e
		p.NotNullColl = (nullKindOf(as) == nullNotNull || u.active() && u.marked && u.topKind == nullNone) && javaCollection(e) && e.P
		if pt.P && e.IsPrimitive() {
			// A java.lang.Long that isn't null is a Long, which the
			// method still takes boxed.
			f.BoxedParams = append(f.BoxedParams, j)
		}
	}
}

// superMethod is a method of a supertype's class file, of class name.
type superMethod struct {
	name string
	info *classfile.Info
	m    classfile.Member
}

// superMethods returns the methods of the supertypes of the class of
// info, as far as the class path has them, that a method of it can
// override, by name and descriptor.
func (t *classTable) superMethods(info *classfile.Info) map[string][]superMethod {
	out := map[string][]superMethod{}
	seen := map[string]bool{}
	queue := append([]string{info.Super}, info.Interfaces...)
	for k := 0; k < len(queue) && k < 64; k++ {
		name := queue[k]
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		s, err := t.loadJava(name)
		if err != nil {
			continue
		}
		queue = append(append(queue, s.Super), s.Interfaces...)
		for _, m := range s.Methods {
			if m.Access&(classfile.AccStatic|classfile.AccPrivate|classfile.AccSynthetic|classfile.AccBridge) == 0 && m.Name != "<init>" {
				out[m.Name+m.Desc] = append(out[m.Name+m.Desc], superMethod{name, s, m})
			}
		}
	}
	return out
}

// mergeOverridden merges the nullability of the result and parameters of
// Java method f, of class file member m, with that of the methods it
// overrides, those of supers with its name and descriptor, as K2 does: a
// parameter that one of them annotates otherwise is a platform type, and
// so is a nullable result where one of them returns a non-null one. Such
// a type inherits no nullability from them (see enhancedOverrides).
// androidx's FileProvider.insert(@NonNull Uri, @NonNull ContentValues),
// overriding ContentProvider's insert(@NonNull Uri, @Nullable
// ContentValues), takes a ContentValues!.
func (t *classTable) mergeOverridden(f *types.FunSym, m classfile.Member, supers func() map[string][]superMethod) {
	if f.Static || m.Name == "<init>" || m.Access&classfile.AccPrivate != 0 {
		return
	}
	definite := func(t types.Type) bool { return !t.P && !t.IsPrimitive() && t.K != types.Invalid && t.K != types.Unit }
	ret := definite(f.Ret) && f.Ret.N
	params := false
	for _, p := range f.Params {
		params = params || definite(p.Type)
	}
	if !ret && !params {
		return
	}
	for _, s := range supers()[m.Name+m.Desc] {
		m2 := s.m
		// Unannotated types of null-marked code aren't null, but for a
		// type parameter's, which the descriptor can't tell apart, and
		// Object's equals's parameter.
		marked := m2.Sig == "" && m.Name+m.Desc != "equals(Ljava/lang/Object;)Z" &&
			!t.defaultsDisabled() && (m2.NullMarked > 0 || m2.NullMarked == 0 && t.nullMarkedClass(s.name, s.info))
		kind := func(as []string) nullKind {
			if k := nullKindOf(as); k != nullNone || !marked {
				return k
			}
			return nullNotNull
		}
		// Its JSR-305 nicknames and defaults of level strict, which can
		// be there only with -Xjsr305 or @UnderMigration.
		var scopes []jsr305Scope
		if !t.jsr.Default() {
			scopes = t.jsr305Scopes(s.info)
			if own := t.jsr305Defaults(m2.Annotations); own != nil {
				scopes = append([]jsr305Scope{own}, scopes...)
			}
		}
		strict := func(as, warnAs []string, pos string, typ types.Type) []string {
			as, _ = t.withStrict(as, warnAs, scopes, pos, typ)
			return as
		}
		if ret && kind(strict(append(classfile.Nullability(m2.Annotations, m2.When), topTypeNulls(m2.TypeNulls, classfile.TargetReturn, 0)...), retWarnAnnotations(m2, platform(f.Ret)), "METHOD", platform(f.Ret))) == nullNotNull {
			f.Ret, f.MergedRet, f.NotNullRet = platform(f.Ret), true, false
			ret = false
		}
		off := len(f.Params) - len(m2.ParamAnnotations)
		for j, p := range f.Params {
			if !definite(p.Type) {
				continue
			}
			var as []string
			if i := j - off; i >= 0 && i < len(m2.ParamAnnotations) {
				as = classfile.Nullability(m2.ParamAnnotations[i], paramWhen(m2, i))
			}
			if k := kind(strict(append(as, topTypeNulls(m2.TypeNulls, classfile.TargetParam, j)...), paramWarnAnnotations(m2, j, off, p.Type), "PARAMETER", platform(p.Type))); k == nullNotNull && p.Type.N || k == nullNullable && !p.Type.N {
				p.Type, p.Merged = platform(p.Type), true
			}
		}
	}
}

// platform returns t, a Java method's enhanced type, as the platform type
// it is without the annotation at its top.
func platform(t types.Type) types.Type {
	t = t.Platform()
	t.F = false
	return t
}

// warnSignature sets the nullability, for warnings, of the result and
// parameters of Java method f, of class file member m, whose parameters'
// annotations are those of f.Params from off: see warnNull.
func (t *classTable) warnSignature(f *types.FunSym, m classfile.Member, off int, varargs bool, scopes []jsr305Scope) {
	// A method's type parameters' bounds are by its class's defaults,
	// not its own, as K2 reads them.
	t.warnTypeParams(f.TypeParams, m.BoundAnnotations, scopes)
	own := t.jsr305Defaults(m.Annotations)
	if own != nil {
		scopes = append([]jsr305Scope{own}, scopes...)
	}
	if f.Ret.P && m.Name != "<init>" {
		rscopes := t.withTopDefaults(scopes, topTypeNulls(m.TypeNulls, classfile.TargetReturn, 0))
		f.WarnRet = t.warnNull(retWarnAnnotations(m, f.Ret), rscopes, "METHOD", f.Ret.IsParam())
		f.WarnRetArg = f.WarnRet == types.WarnNone && f.Ret.K == types.TypeParam && t.warnAsArg(retWarnAnnotations(m, f.Ret), rscopes, "METHOD")
		f.WarnRetType = t.warnElemsAt(f.Ret, f.WarnRet, m.TypeNulls, classfile.TargetReturn, 0, rscopes, sigRetStars(m.Sig))
	}
	for j, p := range f.Params {
		if !p.Type.P || varargs && j == len(f.Params)-1 {
			continue
		}
		as := paramWarnAnnotations(m, j, off, p.Type)
		pscopes := t.paramScopes(m, j, off, scopes)
		p.WarnNull = t.warnNull(as, pscopes, "PARAMETER", p.Type.IsParam())
		p.WarnArg = p.WarnNull == types.WarnNone && p.Type.K == types.TypeParam && t.warnAsArg(as, pscopes, "PARAMETER")
		p.WarnElems = t.warnElems(p.Type, p.WarnNull, m.TypeNulls, j, pscopes, sigStars(m.Sig, j, len(f.Params)))
	}
	for j, p := range f.Params {
		p.WarnArgMuts = argWarnMuts(m.TypeNulls, j, p.Type)
	}
}

// warnTypeParams sets the bounds, for warnings, of Java type parameters
// tps, whose bounds' annotations are bounds, by the defaults of the
// declarations around them, scopes (types.TypeParamSym.WarnBound): in
// code null-marked by annotations kotlinc only warns by, a bound that
// isn't annotated nullable or unspecified, nor another type parameter,
// isn't null.
func (t *classTable) warnTypeParams(tps []*types.TypeParamSym, bounds [][]string, scopes []jsr305Scope) {
	if len(tps) == 0 || !t.warnAsArg(nil, scopes, "PARAMETER") {
		return
	}
	for i, tp := range tps {
		var as []string
		if i < len(bounds) {
			as = bounds[i]
		}
		_, nullable := boundNullability(as)
		switch {
		case nullable || slices.Contains(as, chromiumNullable):
			tp.WarnBound = types.WarnNullable
		case slices.Contains(as, jsr305Unknown) || nullKindOf(as) == nullUnspecified:
		case slices.Contains(as, chromiumNonNull) || len(tp.Bounds) == 0 || tp.Bounds[0].K != types.TypeParam:
			tp.WarnBound = types.WarnNotNull
		}
	}
}

// paramScopes returns scopes, the defaults of JSR-305's qualifier around
// Java method m, with those among the annotations of its parameter j,
// whose m.ParamAnnotations are those of its parameters from off, first:
// as K2's enhanceValueParameter, a parameter's own default annotation is
// a default for its type, and so is a type annotation on the top of its
// type (see withTopDefaults).
func (t *classTable) paramScopes(m classfile.Member, j, off int, scopes []jsr305Scope) []jsr305Scope {
	scopes = t.withTopDefaults(scopes, topTypeNulls(m.TypeNulls, classfile.TargetParam, j))
	i := j - off
	if i < 0 || i >= len(m.ParamAnnotations) {
		return scopes
	}
	if own := t.jsr305Defaults(m.ParamAnnotations[i]); own != nil {
		return append([]jsr305Scope{own}, scopes...)
	}
	return scopes
}

// withTopDefaults returns scopes with the defaults of JSR-305's qualifier
// among top, the type annotations on the top of a Java declaration's type,
// first: a default that is a type annotation only, as a
// @TypeQualifierDefault(TYPE_USE) @NullableApi on a method's result,
// which javac writes on the type rather than the method, is the type's
// own, as it is in a Java source.
func (t *classTable) withTopDefaults(scopes []jsr305Scope, top []string) []jsr305Scope {
	if len(top) == 0 {
		return scopes
	}
	if own := t.jsr305Defaults(top); own != nil {
		return append([]jsr305Scope{own}, scopes...)
	}
	return scopes
}

// fieldWarnMut returns the mutability, for warnings, that the
// annotations of report level warn of Java field fd give its collection
// type ft (see types.WarnMut).
func (t *classTable) fieldWarnMut(fd classfile.Member, ft types.Type) types.WarnMut {
	if !t.javaTypes {
		return types.WarnMutNone
	}
	return warnMutOf(append(slices.Clip(fd.Annotations), topTypeNulls(fd.TypeNulls, classfile.TargetField, 0)...), ft)
}

// fieldWarnNull returns the nullability, for warnings, of Java field fd:
// see warnNull.
func (t *classTable) fieldWarnNull(fd classfile.Member, ft types.Type, scopes []jsr305Scope) types.WarnNull {
	if !t.javaTypes || fd.Access&classfile.AccEnum != 0 || len(scopes) == 0 && len(fd.Annotations) == 0 && len(fd.TypeNulls) == 0 {
		return types.WarnNone
	}
	as := withUnknown(warnAnnotations(classfile.Nullability(fd.Annotations, fd.When), topTypeNulls(fd.TypeNulls, classfile.TargetField, 0), ft), fd.When)
	return t.warnNull(as, t.withTopDefaults(scopes, topTypeNulls(fd.TypeNulls, classfile.TargetField, 0)), "FIELD", ft.IsParam())
}

// argWarnMuts returns the mutability, for warnings, of the type
// arguments of the type t of a Java method's parameter j, by the type
// annotations among nulls on them (see types.VarSym.WarnArgMuts).
func argWarnMuts(nulls []classfile.TypeNull, j int, t types.Type) []types.WarnMut {
	if t.K != types.Class || t.A == nil {
		return nil
	}
	var out []types.WarnMut
	for i, a := range t.A.List {
		var as []string
		for _, n := range nulls {
			if n.Target == classfile.TargetParam && n.Index == j && len(n.Path) == 1 && n.Path[0].Kind == classfile.PathTypeArg && int(n.Path[0].Arg) == i {
				as = append(as, n.Desc)
			}
		}
		if w := warnMutOf(as, a.T); w != types.WarnMutNone {
			if out == nil {
				out = make([]types.WarnMut, t.A.Len())
			}
			out[i] = w
		}
	}
	return out
}

// fieldWarnElems returns the type, for warnings, of Java field fd of
// type ft, if null-marked code makes its type arguments not null: see
// warnElems.
func (t *classTable) fieldWarnElems(fd classfile.Member, ft types.Type, scopes []jsr305Scope) *types.Type {
	if !t.javaTypes || len(scopes) == 0 || !ft.P {
		return nil
	}
	var sig *sigStar
	if st, _, ok := sigStarType(fd.Sig, 0); ok && fd.Sig != "" {
		sig = st
	}
	return t.warnElemsAt(ft, t.fieldWarnNull(fd, ft, scopes), fd.TypeNulls, classfile.TargetField, 0, t.withTopDefaults(scopes, topTypeNulls(fd.TypeNulls, classfile.TargetField, 0)), sig)
}

// paramWhen returns the when element of the JSR-305 @Nonnull of method
// m's parameter i, by its index in m.ParamAnnotations
// (classfile.Member.ParamWhen).
func paramWhen(m classfile.Member, i int) string {
	if i < len(m.ParamWhen) {
		return m.ParamWhen[i]
	}
	return ""
}

// Nullability annotations kotlinc reads on Java declarations, by
// descriptor: true for those that make a type non-null, false for
// nullable. JSR-305's @javax.annotation.Nonnull is as its when element
// makes it (classfile.Nullability). The other JSR-305 annotations that
// say what a type is, its nicknames (TypeQualifierNickname) and defaults
// (TypeQualifierDefault), such as Spring's @NonNullApi, androidx's
// RecentlyNonNull and RecentlyNullable, only warn by default: they leave platform types as they are, and give them the
// nullability kotlinc's warnings judge them by (see jsr305.go).
var javaNullability = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range []string{"org/jetbrains/annotations/NotNull", "javax/annotation/Nonnull", "androidx/annotation/NonNull",
		"android/support/annotation/NonNull", "android/annotation/NonNull", "com/android/annotations/NonNull",
		"org/eclipse/jdt/annotation/NonNull", "org/checkerframework/checker/nullness/qual/NonNull",
		"org/checkerframework/checker/nullness/compatqual/NonNullDecl", "edu/umd/cs/findbugs/annotations/NonNull",
		"lombok/NonNull", "io/reactivex/annotations/NonNull", "io/reactivex/rxjava3/annotations/NonNull",
		"org/jspecify/annotations/NonNull", "jakarta/annotation/Nonnull"} {
		m["L"+n+";"] = true
	}
	for _, n := range []string{"org/jetbrains/annotations/Nullable", "javax/annotation/Nullable",
		"javax/annotation/CheckForNull", "androidx/annotation/Nullable",
		"android/support/annotation/Nullable", "android/annotation/Nullable", "com/android/annotations/Nullable",
		"org/eclipse/jdt/annotation/Nullable", "org/checkerframework/checker/nullness/qual/Nullable",
		"org/checkerframework/checker/nullness/compatqual/NullableDecl", "edu/umd/cs/findbugs/annotations/Nullable",
		"edu/umd/cs/findbugs/annotations/CheckForNull", "edu/umd/cs/findbugs/annotations/PossiblyNull",
		"io/reactivex/annotations/Nullable", "io/reactivex/rxjava3/annotations/Nullable",
		"org/jspecify/annotations/Nullable", "org/jspecify/nullness/Nullable", "jakarta/annotation/Nullable",
		"io/vertx/codegen/annotations/Nullable"} {
		m["L"+n+";"] = false
	}
	m[jsr305StrictNotNull], m[jsr305StrictNullable] = true, false
	return m
}()

// The descriptors that stand for JSR-305 nicknames and defaults of report
// level strict among the nullability annotations of a Java declaration's
// type (see withStrict), which no class has.
const (
	jsr305StrictNotNull  = "L!jsr305/NotNull;"
	jsr305StrictNullable = "L!jsr305/Nullable;"
)

// withStrict returns as, the nullability annotations that make the
// platform type typ of a Java declaration at position pos (see
// jsr305Null), with the nullability that its annotations warnAs and the
// defaults of scopes of JSR-305 of report level strict give it, if as
// says none.
// It also reports whether they force it to stay a platform type (see
// strictNull).
func (t *classTable) withStrict(as, warnAs []string, scopes []jsr305Scope, pos string, typ types.Type) ([]string, bool) {
	if !typ.P || len(scopes) == 0 && len(warnAs) == 0 || nullKindOf(as) != nullNone {
		return as, false
	}
	null, flexible := t.strictNull(warnAs, scopes, pos, typ.IsParam())
	switch null {
	case types.WarnNotNull:
		return append(slices.Clip(as), jsr305StrictNotNull), false
	case types.WarnNullable:
		return append(slices.Clip(as), jsr305StrictNullable), false
	}
	return as, flexible
}

// enhance returns platform type t as the nullability annotations among
// as make it: non-null or nullable, or t itself with neither or both. A
// Java collection that isn't null stays a platform type, which is the
// only type that is both the mutable collection and the read-only one: a
// Kotlin override may declare either.
func enhance(as []string, t types.Type) types.Type {
	if !t.P && !(t.IsParam() && t.Param().JavaNotNull && !t.N) {
		// Or a use of a type parameter whose bound is annotated not-null,
		// which @Nullable makes nullable: @Nullable T.
		return t
	}
	notNull, nullable := false, false
	for _, a := range as {
		if nn, ok := javaNullability[a]; ok {
			notNull, nullable = notNull || nn, nullable || !nn
		}
	}
	switch {
	case notNull == nullable:
		return t
	case notNull && javaCollection(t):
		return t
	case notNull:
		return nonNullJava(t)
	}
	return nullableJava(t)
}

// nonNullJava returns t, a type of a Java declaration, made non-null by
// an annotation or null-marked code: an array still is one of subtypes'
// too, as K2's Array<(out) T>.
func nonNullJava(t types.Type) types.Type {
	n := t.NonNull()
	n.F = n.F || t.P && t.K == types.Class && t.C == types.ArrayClass
	return n
}

// nullableJava returns t, a type of a Java declaration, made nullable by
// an annotation: a Java collection stays both the mutable collection and
// the read-only one, as K2's (Mutable)List<T>?, and an array one of
// subtypes' too, Array<(out) T>?.
func nullableJava(t types.Type) types.Type {
	n := t.Nullable()
	n.F = javaCollection(t) || t.P && t.K == types.Class && t.C == types.ArrayClass
	return n
}

// enhanceSignature is enhance for a method's parameter and result types,
// of which a Java collection stays a platform type where an annotation
// says it isn't null: an annotated List parameter takes a read-only list,
// and a result is a read-only list where one is expected, as a mock's
// answer. One annotated nullable is (Mutable)List? (see nullableJava).
func enhanceSignature(as []string, t types.Type) types.Type {
	if javaCollection(t) && nullKindOf(as) != nullNullable {
		return t
	}
	return enhance(as, t)
}

// javaCollection reports whether t is a Java collection type, which is a
// Kotlin mutable collection and its read-only one: not one a mutability
// annotation makes the mutable one only (types.Type.Q).
func javaCollection(t types.Type) bool {
	return t.K == types.Class && t.C.ReadOnly != nil && !t.Q
}

// kotlinMapped are the Java classes that are Kotlin types, with Kotlin's
// members.
var kotlinMapped = func() map[string]bool {
	m := map[string]bool{"java/lang/Object": true}
	for _, jc := range javaLangOf {
		m[jc] = true
	}
	return m
}()

// fieldType maps a JVM field descriptor to a Kotlin type. Reference types
// are platform types, as Kotlin sees Java declarations.
func (t *classTable) fieldType(d string) (types.Type, bool) {
	if len(d) == 1 && types.DescKind(d[0]) != types.Invalid {
		return types.Type{K: types.DescKind(d[0])}, true // a primitive, or V
	}
	if elem, ok := strings.CutPrefix(d, "["); ok {
		et, ok := t.fieldType(elem)
		if !ok || et.K == types.Unit {
			return types.InvalidType, false
		}
		return types.ArrayOf(et).Platform(), true
	}
	name, ok := strings.CutPrefix(d, "L")
	if !ok {
		return types.InvalidType, false
	}
	switch name = strings.TrimSuffix(name, ";"); name {
	case "java/lang/String":
		return types.StringType.Platform(), true
	case "java/lang/Object":
		return types.AnyType.Platform(), true
	}
	if k := types.BoxKind(name); k != types.Invalid {
		return types.Type{K: k}.Nullable().Platform(), true
	}
	if c := t.class(name); c != nil {
		return types.ClassType(c).Platform(), true
	}
	return types.InvalidType, false
}

// classFileType is fieldType for a descriptor of a class file's member:
// a class the class path doesn't have is still unsupported, but a type of
// its own, which no other class's type is the same as (see
// javaMissingClass). A Java source's is an error type, as to K2.
func (t *classTable) classFileType(d string) (types.Type, bool) {
	ft, ok := t.fieldType(d)
	if name, isClass := strings.CutPrefix(d, "L"); !ok && isClass {
		if c := t.javaMissingClass(strings.TrimSuffix(name, ";")); c != nil {
			return types.ClassType(c).Platform(), false
		}
	}
	return ft, ok
}

// signature fills in f's parameters and return type from a method
// descriptor and reports whether kc supports all of them. Of a class
// file's method, classFile, a missing class is a type (see
// classFileType).
func (t *classTable) signature(f *types.FunSym, d string, classFile bool) bool {
	ft := t.fieldType
	if classFile {
		ft = t.classFileType
	}
	ok := true
	for _, p := range classfile.DescParams(d) {
		pt, pok := ft(p)
		ok = ok && pok
		f.Params = append(f.Params, &types.VarSym{Name: "p", Type: pt, Kind: types.Param})
	}
	rt, rok := ft(classfile.RetDesc(d))
	f.Ret = rt
	return ok && rok
}

// javaParam returns the type of a Java method's parameter as Kotlin sees
// it: an array parameter, T[], also takes arrays of subtypes of T.
func javaParam(t types.Type) types.Type {
	if t.K != types.Class || t.C != types.ArrayClass || t.A.Get(0).V != types.Inv {
		return t
	}
	return types.GenericType(t.C, []types.Arg{{V: types.Out, T: t.A.Get(0).T}}).Platform()
}

// javaArray returns a Java array type, T[] as Kotlin sees it, Array<(out)
// T>!, as the type of what it takes: an array of T's subtypes, and so on
// for the arrays it holds, Array<(out) Array<(out) E>!>! for E[][].
func javaArray(t types.Type) types.Type {
	if t.K != types.Class || t.C != types.ArrayClass || t.A.Get(0).V != types.Inv {
		return t
	}
	e := t.A.Get(0).T
	if e.P {
		e = javaArray(e)
	}
	return types.GenericType(t.C, []types.Arg{{V: types.Out, T: e}}).Platform()
}

// javaFieldTarget returns the Java field that x names, or nil.
func javaFieldTarget(x syntax.Expr) *types.VarSym {
	var v *types.VarSym
	switch x := x.(type) {
	case *syntax.Member:
		v = x.Prop
	case *syntax.Ident:
		v = x.Sym
	}
	if v == nil || !v.JvmField || v.Owner == nil || !v.Owner.External || v.Owner.FromKotlin {
		return nil
	}
	return v
}

// Kotlin type names never refer to java.lang classes.
var kotlinTypes = map[string]bool{
	"Int": true, "Long": true, "Double": true, "Boolean": true, "String": true,
	"Char": true, "Float": true, "Byte": true, "Short": true,
	"Unit": true, "Nothing": true, "Any": true,
}

// resolveImports checks the file's imports. Explicit imports bind a simple
// name to a class, or to Kotlin top-level functions; star imports add a
// package to search.
func (c *Checker) resolveImports() {
	c.imports = map[string]*types.ClassSym{}
	c.aliasImports = map[string]*types.AliasSym{}
	c.conflictingImports = map[string]bool{}
	c.funImports = map[string][]*types.FunSym{}
	c.memberImports = map[string]memberImport{}
	c.moreMemberImports = map[string][]memberImport{}
	c.userFuns = map[string][]*types.FunSym{}
	c.userVars = map[string]*types.VarSym{}
	c.userExtProps = map[string][]*types.FunSym{}
	c.renamed = map[string]bool{}
	for _, imp := range c.file.Imports {
		if !imp.Star && imp.Alias != "" && imp.Alias != imp.Path[strings.LastIndexByte(imp.Path, '.')+1:] {
			c.renamed[imp.Path] = true
		}
	}
	for _, imp := range c.file.Imports {
		if !imp.Star && (imp.Alias == "" || imp.Alias == imp.Path[strings.LastIndexByte(imp.Path, '.')+1:]) {
			delete(c.renamed, imp.Path) // imported under its own name too
		}
	}
	ext := c.u.ext
	// The file's package on the class path, as a library's Java classes
	// in it, or its classes in the default package: searched before the
	// star imports.
	if name := strings.ReplaceAll(c.file.Package, ".", "/"); ext.hasPackage(name) {
		c.stars = append(c.stars, name)
	}
	starred := map[string]bool{}
	var memberStars []*syntax.Import
	// The explicit imports of classes and type aliases, by the name they
	// import: two of one name conflict, even of one class.
	classifiers := map[string][]syntax.Pos{}
	// The class or the typealias a library's classifier import names, by
	// its position.
	libClassifiers := map[syntax.Pos]classifier{}
	for _, imp := range c.file.Imports {
		c.noteImport(imp)
		name := strings.ReplaceAll(imp.Path, ".", "/")
		if imp.Star {
			if starred[imp.Path] {
				// Imported twice: its members aren't overloads of
				// themselves. An object's is an error each time.
				if owner := c.importOwner(imp.Path); c.u.Pkgs[imp.Path] == nil && owner != nil && owner.Object && !owner.External && !ext.hasPackage(name) && !ext.isKotlinPackage(imp.Path) {
					c.errorf(imp.P, "CANNOT_ALL_UNDER_IMPORT_FROM_SINGLETON", "cannot import on demand from object '%s'", owner.DisplayName())
				}
				continue
			}
			starred[imp.Path] = true
			user := c.u.Pkgs[imp.Path]
			if user != nil && imp.Path != "" {
				c.userStars = append(c.userStars, user)
			}
			if ext.hasPackage(name) || ext.isKotlinPackage(imp.Path) {
				c.stars = append(c.stars, name)
			} else if owner := c.importOwner(imp.Path); user == nil && owner != nil && owner.Object && !owner.External {
				// Its members are imported all the same, as K2 does.
				c.errorf(imp.P, "CANNOT_ALL_UNDER_IMPORT_FROM_SINGLETON", "cannot import on demand from object '%s'", owner.DisplayName())
				memberStars = append(memberStars, imp)
			} else if user == nil && owner != nil {
				memberStars = append(memberStars, imp)
			} else if a := c.importedAlias(imp.Path); user == nil && a != nil {
				c.aliasStars = append(c.aliasStars, aliasStar{alias: a, imp: imp})
			} else if entry := c.importedEntry(imp.Path); user == nil && entry != "" {
				// An enum entry, an object to K2, whose members aren't
				// imported.
				c.errorf(imp.P, "CANNOT_ALL_UNDER_IMPORT_FROM_SINGLETON", "cannot import on demand from object '%s'", entry)
			} else if user == nil && !c.u.ext.optionalPackage(imp.Path) && !c.u.isPackage(imp.Path) && !ext.hasPackageTree(name) {
				// A package with only packages in it, as java, is one all
				// the same: import java.* imports nothing, as in K2.
				c.errorf(imp.P, "UNRESOLVED_IMPORT", "unresolved import: %s.*", imp.Path)
			}
			continue
		}
		alias := imp.Alias
		if alias == "" {
			alias = imp.Path[strings.LastIndexByte(imp.Path, '.')+1:]
		}
		pkg, simple := "", imp.Path
		if i := strings.LastIndexByte(imp.Path, '.'); i > 0 {
			pkg, simple = imp.Path[:i], imp.Path[i+1:]
		}
		// The program's own declarations come first, those of the default
		// package too: import checkSubtype.
		if user := c.u.Pkgs[pkg]; user != nil {
			found := false
			if cls, ok := user.Classes[simple]; ok {
				c.imports[alias], found = cls, true
			}
			if a, ok := user.Aliases[simple]; ok {
				c.aliasImports[alias], found = a, true
			}
			classifier := found
			if found {
				classifiers[alias] = append(classifiers[alias], imp.P)
			}
			if fs := user.Funs[simple]; len(fs) > 0 {
				c.operatorRenamed(imp, simple, fs)
				// Functions of one name imported from several packages
				// are overloads: clikt's options.convert and
				// arguments.convert.
				for _, f := range fs {
					if !slices.Contains(c.userFuns[alias], f) {
						c.userFuns[alias] = append(c.userFuns[alias], f)
					}
				}
				found = true
			}
			if v, ok := user.Vars[simple]; ok {
				c.userVars[alias], found = v, true
			} else if v, ok := c.fileVars[simple]; ok && user == c.pkg {
				c.userVars[alias], found = v, true
			} else if v, ok := user.PrivateVars[simple]; ok {
				c.userVars[alias], found = v, true // reported below
			}
			if gs := user.ExtProps[simple]; len(gs) > 0 {
				for _, g := range gs {
					if !slices.Contains(c.userExtProps[alias], g) {
						c.userExtProps[alias] = append(c.userExtProps[alias], g)
					}
				}
				found = true
			}
			companions := len(user.CompanionFuns[simple]) > 0 || len(user.CompanionVars[simple]) > 0
			found = found || companions // companion extensions, which companionImports finds
			if found && !classifier {
				if cls := ext.class(name); cls != nil {
					// A friend module's class next to the program's
					// functions of its name: test fixtures.
					c.imports[alias] = cls
					c.classImports = append(c.classImports, memberImport{owner: cls, name: simple, p: imp.P, path: pkg})
					classifiers[alias] = append(classifiers[alias], imp.P)
				}
			}
			if found {
				if !companions && c.importsOnlyHidden(user, simple) {
					c.errorf(imp.P, "INVISIBLE_REFERENCE", "cannot access '%s': it is private in file", simple)
				}
				continue
			}
		}
		cls := ext.class(name)
		if cls == nil && ext.kotlin {
			cls = ext.pkgClass(pkg, simple)
		}
		fs := ext.pkgFuns(pkg, simple)
		if cls != nil {
			c.imports[alias] = cls
			c.classImports = append(c.classImports, memberImport{owner: cls, name: simple, p: imp.P, path: pkg, funs: slices.ContainsFunc(fs, c.funVisible)})
			if c.libraryAliasPath(imp.Path, cls) {
				if c.aliasClassImports == nil {
					c.aliasClassImports = map[string]*types.AliasSym{}
				}
				a := ext.forwardingAlias(ext.pkgRef(pkg), simple)
				if a == nil {
					a = &types.AliasSym{Name: simple, Pkg: pkg, Resolved: true, Type: types.ClassType(cls)}
				}
				c.aliasClassImports[alias] = a
			}
		}
		var ta *types.AliasSym
		if cls == nil && ext.kotlin {
			if ta = ext.pkgAlias(pkg, simple); ta != nil {
				c.aliasImports[alias] = ta
			}
		}
		// Functions and extension properties of one name imported from
		// several packages are overloads, as the program's own above. As
		// in K2, one function of two modules, by its package, name and
		// signature, is one candidate.
		c.operatorRenamed(imp, simple, fs)
		for _, f := range fs {
			if !slices.ContainsFunc(c.funImports[alias], func(g *types.FunSym) bool { return sameDeclaration(f, g) }) {
				c.funImports[alias] = append(c.funImports[alias], f)
			}
		}
		// A library's top-level property, or extension properties.
		var v *types.VarSym
		var gs []*types.FunSym
		if ext.kotlin {
			if v = ext.pkgVar(pkg, simple); v != nil {
				c.userVars[alias] = v
			}
			gs = ext.pkgExtProps(pkg, simple)
			for _, g := range gs {
				if !slices.Contains(c.userExtProps[alias], g) {
					c.userExtProps[alias] = append(c.userExtProps[alias], g)
				}
			}
		}
		if cls != nil || ta != nil {
			classifiers[alias] = append(classifiers[alias], imp.P)
			libClassifiers[imp.P] = classifier{cls: cls, alias: ta}
		}
		if ta != nil && cls == nil && len(fs) == 0 && v == nil && len(gs) == 0 {
			// As kotlinc (ForbidTypeAliasWithMissingDependencyType),
			// a library's typealias whose class isn't on the class path
			// imports nothing, though its uses are still the alias.
			if ac := c.aliasClass(ta); ac != nil && ac.Missing {
				c.errorf(imp.P, "UNRESOLVED_IMPORT", "unresolved import: %s", imp.Path)
			}
		}
		if cls != nil || ta != nil || len(fs) > 0 || v != nil || len(gs) > 0 {
			continue
		}
		if ext.kotlin && c.u.features.On(langfeat.CompanionExtensions) &&
			(len(ext.pkgFunsWhere(pkg, simple, false, companionFuns, nil)) > 0 || len(ext.pkgCompanionVars(pkg, simple)) > 0) {
			continue // a library's companion extensions, which companionLibImports finds
		}
		// A.b imports a member of a class or an object, or a nested class.
		if owner := c.importOwner(pkg); owner != nil {
			// As kotlinc, the classes the path goes through are
			// checked, not a nested class it ends with.
			c.checkImportVisible(owner, imp.P)
			if n := c.nestedOf(owner, simple); n != nil {
				c.imports[alias] = n
				classifiers[alias] = append(classifiers[alias], imp.P)
				if cd, _ := owner.Decl.(*syntax.ClassDecl); cd != nil && owner.Object && slices.ContainsFunc(cd.Members, func(m syntax.Decl) bool {
					fd, ok := m.(*syntax.FunDecl)
					return ok && fd.Name == simple
				}) && c.memberImports[alias].owner == nil {
					// import a.S.A of an object's class A and its fun A(c: Int).
					c.memberImports[alias] = memberImport{owner: owner, name: simple, p: imp.P, path: imp.Path, imp: imp}
				}
			} else if a := owner.Aliases[simple]; a != nil {
				c.aliasImports[alias] = a // import p.Outer.A of a nested typealias
				classifiers[alias] = append(classifiers[alias], imp.P)
			} else {
				if cd, _ := owner.Decl.(*syntax.ClassDecl); cd != nil && owner.Object {
					// Its members aren't declared yet.
					var fs []*types.FunSym
					for _, m := range cd.Members {
						if fd, ok := m.(*syntax.FunDecl); ok && fd.Name == simple {
							fs = append(fs, &types.FunSym{Name: simple, Operator: fd.Operator})
						}
					}
					c.operatorRenamed(imp, simple, fs)
				} else if owner.Object {
					c.operatorRenamed(imp, simple, ensured(owner).Methods[simple])
				}
				if mi := (memberImport{owner: owner, name: simple, p: imp.P, path: imp.Path, imp: imp}); c.memberImports[alias].owner != nil {
					c.moreMemberImports[alias] = append(c.moreMemberImports[alias], mi)
				} else {
					c.memberImports[alias] = mi
				}
			}
			continue
		}
		if c.u.ext.optionalAnnotation(imp.Path) {
			continue // an annotation the JVM has no class of
		}
		if pkg == "kotlin" && kotlinTypes[simple] && alias == simple {
			continue // import kotlin.String: a built-in type, imported by default
		}
		if pkg == "kotlin" && builtinFuns[simple] && alias == simple {
			continue // import kotlin.arrayOfNulls: built in, imported by default
		}
		if a := c.lookupAlias(pkg); a != nil && !imp.Star && (strings.Contains(pkg, ".") || !c.u.isPackage(pkg)) {
			if c.aliasClass(a) != nil {
				c.checkAliasVisible(a, imp.P)
			}
			if cls := c.aliasClass(a); cls != nil && cls.Nested[simple] == nil && (!cls.External || c.u.ext.class(cls.Name+"$"+simple) == nil) {
				// import p.Alias.member: an alias names no scope of
				// callables, as kotlinc reports, but K2 still imports
				// the member of its class.
				c.errorf(imp.P, "TYPEALIAS_AS_CALLABLE_QUALIFIER_IN_IMPORT_ERROR", "typealias '%s' cannot be used as a qualifier of a callable in an import", a.Name)
				if mi := (memberImport{owner: cls, name: simple, p: imp.P, path: imp.Path}); c.memberImports[alias].owner != nil {
					c.moreMemberImports[alias] = append(c.moreMemberImports[alias], mi)
				} else {
					c.memberImports[alias] = mi
				}
				continue
			} else if cls != nil {
				// import p.Alias.Nested: accepted, as by kotlinc, but
				// it imports nothing: the name is unresolved where used.
				continue
			}
		}
		if c.u.isPackage(imp.Path) || ext.hasPackageTree(strings.ReplaceAll(imp.Path, ".", "/")) {
			// import a.b of package a.b, as K2 reports.
			c.errorf(imp.P, "PACKAGE_CANNOT_BE_IMPORTED", "packages cannot be imported")
			continue
		}
		c.errorf(imp.P, "UNRESOLVED_IMPORT", "unresolved import: %s", imp.Path)
	}
	for _, imp := range c.file.Imports {
		alias := imp.Alias
		if alias == "" {
			alias = imp.Path[strings.LastIndexByte(imp.Path, '.')+1:]
		}
		if ps := classifiers[alias]; !imp.Star && len(ps) > 1 && slices.Contains(ps, imp.P) {
			// The same class imported twice is still the class, as
			// kotlinc resolves it, for all the error.
			// So is a library's class imported with a typealias of it,
			// kotlin.Throws and kotlin.jvm.Throws, as in K2.
			same := func(o *syntax.Import) bool {
				a, b := libClassifiers[imp.P], libClassifiers[o.P]
				return c.classifierClass(a) != nil && c.classifierClass(a) == c.classifierClass(b)
			}
			c.conflictingImports[alias] = c.conflictingImports[alias] || slices.ContainsFunc(c.file.Imports, func(o *syntax.Import) bool {
				return slices.Contains(ps, o.P) && o.Path != imp.Path && !same(o)
			})
			c.errorf(imp.P, "CONFLICTING_IMPORT", "conflicting import: imported name '%s' is ambiguous", imp.Path[strings.LastIndexByte(imp.Path, '.')+1:])
		}
	}
	// import java.nio.file.StandardOpenOption.* imports a Java class's
	// statics, enum entries too, after the explicit imports, and import
	// kotlinx.coroutines.CoroutineStart.* a program's enum's entries.
	for _, imp := range memberStars {
		owner := c.importOwner(imp.Path)
		if owner != nil {
			c.checkImportVisible(owner, imp.P)
		}
		c.importMembers(owner, imp)
	}
}

// checkImportVisible reports an import through class cls of the program,
// or a class it is nested in, that is private to another file or to a
// class of another file: import p.Private.Nested, import p.C.Companion.f
// of a private companion, import p.C.PrivateNested.*.
func (c *Checker) checkImportVisible(cls *types.ClassSym, p syntax.Pos) {
	if cls.External && !cls.FromKotlin && !c.file.SuppressInvisible {
		// A Java class's: import p.Foo.Nested of a package-private p.Foo.
		if cls.Ensure(); cls.Private && !cls.Missing && !(cls.PackagePrivate && c.samePackage(cls)) {
			c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is not public", cls.DisplayName())
		} else if o := c.invisibleJavaOuter(cls); o != nil {
			c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is not public", o.DisplayName())
		}
		return
	}
	k := c.invisibleOuter(cls)
	if k == nil || k.External {
		return
	}
	top := k
	for top.Outer != nil {
		top = top.Outer
	}
	// As K2, an import sees the private classes of its own file, and
	// those nested in them.
	if v, _ := declVisibility(k.Decl); v == syntax.Private && top.File != c.file.Class() {
		c.checkClassVisible(cls, p)
	}
}

// builtinClasses are the simple names of the classes built into the
// compiler, rather than declared in the standard library, that kotlinc
// resolves before the classes of a file's star imports.
var builtinClasses = map[string]bool{
	"Any": true, "Nothing": true, "Unit": true, "Boolean": true, "Char": true, "Byte": true,
	"Short": true, "Int": true, "Long": true, "Float": true, "Double": true, "String": true,
	"CharSequence": true, "Comparable": true, "Number": true, "Enum": true, "Annotation": true,
	"Throwable": true, "Cloneable": true, "Function": true, "Deprecated": true,
	"DeprecationLevel": true, "ReplaceWith": true, "Suppress": true, "PublishedApi": true,
	"SinceKotlin": true, "DslMarker": true, "ExtensionFunctionType": true, "ParameterName": true,
	"UnsafeVariance": true, "Iterable": true, "MutableIterable": true, "Collection": true,
	"MutableCollection": true, "List": true, "MutableList": true, "Set": true, "MutableSet": true,
	"Map": true, "MutableMap": true, "Iterator": true, "MutableIterator": true,
	"ListIterator": true, "MutableListIterator": true, "Target": true, "Retention": true,
	"Repeatable": true, "MustBeDocumented": true, "AnnotationTarget": true,
	"AnnotationRetention": true, "IntRange": true, "LongRange": true, "CharRange": true,
}

// optionalExpectationPackages are the packages of optionalExpectations,
// which common code can star-import although the JVM has no classes in
// them.
var optionalExpectationPackages = map[string]bool{
	"kotlin.js": true, "kotlin.native": true, "kotlin.native.concurrent": true,
}

// optionalExpectations are the standard library's annotations marked
// @OptionalExpectation that the JVM has no actual class of. As kotlinc
// does, common code can import and use them, and the JVM drops them.
var optionalExpectations = map[string]bool{
	"kotlin.js.JsName":                         true,
	"kotlin.js.JsSymbol":                       true,
	"kotlin.js.JsFileName":                     true,
	"kotlin.js.JsExport":                       true,
	"kotlin.js.JsExport.Ignore":                true,
	"kotlin.js.JsExport.Default":               true,
	"kotlin.js.JsStatic":                       true,
	"kotlin.js.JsNoRuntime":                    true,
	"kotlin.native.CName":                      true,
	"kotlin.native.FreezingIsDeprecated":       true,
	"kotlin.native.ObjCName":                   true,
	"kotlin.native.ObjCEnum":                   true,
	"kotlin.native.HidesFromObjC":              true,
	"kotlin.native.HiddenFromObjC":             true,
	"kotlin.native.ShouldRefineInSwift":        true,
	"kotlin.native.RefinesInSwift":             true,
	"kotlin.native.concurrent.SharedImmutable": true,
	"kotlin.native.concurrent.ThreadLocal":     true,
}

// conventionName matches the names operators call functions by, of which
// kotlinc's OPERATOR_RENAMED_ON_IMPORT warns.
var conventionName = regexp.MustCompile(`^(plus|minus|times|div|rem|rangeTo|rangeUntil|unaryPlus|unaryMinus|not|inc|dec|(plus|minus|times|div|rem)Assign|get|set|invoke|contains|compareTo|equals|iterator|next|hasNext|getValue|setValue|provideDelegate|of|component\d+)$`)

// operatorRenamed warns of import imp of the functions named simple among
// fs under another name that an operator calls, if one of them is an
// operator function: the name doesn't make it that name's operator.
func (c *Checker) operatorRenamed(imp *syntax.Import, simple string, fs []*types.FunSym) {
	if imp.Alias == "" || imp.Alias == simple || !conventionName.MatchString(imp.Alias) {
		return
	}
	if slices.ContainsFunc(fs, func(f *types.FunSym) bool {
		d, _ := f.Decl.(*syntax.FunDecl) // its symbol isn't resolved yet
		return f.Name == simple && (f.Operator || d != nil && d.Operator)
	}) {
		c.warnf(imp.P, "OPERATOR_RENAMED_ON_IMPORT", "renaming an operator function on import to '%s' doesn't make it that operator's function", imp.Alias)
	}
}

// importOwner resolves the qualified name of a class in an import, a.b.C
// or a.b.C.Nested, or returns nil.
// importedEntry returns the name of the enum entry that path names, as
// a.E.E2, or "".
func (c *Checker) importedEntry(path string) string {
	i := strings.LastIndexByte(path, '.')
	if i < 0 {
		return ""
	}
	if owner := c.importOwner(path[:i]); owner != nil && slices.Contains(owner.Entries, path[i+1:]) {
		return path[i+1:]
	}
	return ""
}

func (c *Checker) importOwner(name string) *types.ClassSym {
	if name == "" {
		return nil
	}
	parts := strings.Split(name, ".")
	if cls := c.userClassPath(parts); cls != nil {
		return cls
	}
	if len(parts) == 3 && parts[0] == "kotlin" && parts[2] == "Companion" && kotlinTypes[parts[1]] {
		// import kotlin.Int.Companion.MIN_VALUE: a member of a built-in
		// type's companion object, IntCompanionObject on the JVM.
		if obj := c.builtinCompanion(parts[1]); obj != nil {
			return obj
		}
	}
	ext := c.u.ext
	// On the JVM, a nested class's name is its outer class's, $ and its
	// own.
	for i := len(parts) - 1; i >= 0; i-- {
		n := strings.Join(parts[i:], "$")
		if i > 0 {
			n = strings.Join(parts[:i], "/") + "/" + n
		}
		if cls := ext.class(n); cls != nil {
			return cls
		}
	}
	if ext.kotlin {
		for i := len(parts) - 1; i >= 1; i-- {
			cls := ext.pkgClass(strings.Join(parts[:i], "."), parts[i])
			for _, n := range parts[i+1:] {
				if cls == nil {
					break
				}
				cls = c.nestedOf(cls, n)
			}
			if cls != nil {
				return cls
			}
		}
	}
	return nil
}

// nestedOf returns the class nested in cls named name, or nil.
func (c *Checker) nestedOf(cls *types.ClassSym, name string) *types.ClassSym {
	if !cls.External {
		return cls.Nested[name]
	}
	if isEnumEntry(cls, name) {
		return nil // Foo.FOO is the entry, not its class Foo$FOO
	}
	return c.u.ext.nestedNamed(cls.Name, name)
}

// findClass resolves a simple class name in Kotlin's order: explicit
// imports, classes in the program, star imports, Kotlin's default imports,
// then java.lang.
func (c *Checker) findClass(name string) *types.ClassSym {
	k := c.findClassifier(name)
	if k.alias != nil {
		return c.aliasClass(k.alias)
	}
	return k.cls
}

// classifier is what a simple name in a type names: a class, or one of
// the program's typealiases.
type classifier struct {
	cls   *types.ClassSym
	alias *types.AliasSym
}

// findClassifier resolves a simple name of a class or a typealias, in
// Kotlin's order: nested in the enclosing classes, explicit imports, the
// file's package, the built-in classes (see builtinClass), star imports,
// then the default imports.
func (c *Checker) findClassifier(name string) classifier {
	if c.scope != nil {
		var skip func(*types.ClassSym) bool
		if c.skipClassifier != nil {
			skip = func(k *types.ClassSym) bool { return c.skipClassifier(classifier{cls: k}) }
		}
		if k := c.scope.findClassifierPast(name, skip); k != (classifier{}) {
			return k // a local class or typealias
		}
	}
	if c.u.lookups != nil {
		defer c.noteClassifier(name)
	}
	nested := c.nestedClassifier(name)
	if nested != (classifier{}) && !hiddenClass(nested.cls) {
		return nested
	}
	k, ok := c.classCache[name]
	if c.skipClassifier != nil {
		k = c.findClassifier1(name)
	} else if !ok {
		k = c.findClassifier1(name)
		c.classCache[name] = k
	}
	if k == (classifier{}) {
		// A nested class deprecated with level HIDDEN
		// gives way to the classes outside, as K2's: found only if
		// nothing else is, its use is an error.
		return nested
	}
	return k
}

// hiddenClass reports whether cls is a class deprecated with level
// HIDDEN.
func hiddenClass(cls *types.ClassSym) bool {
	if cls == nil {
		return false
	}
	if !cls.External {
		return classDeprecation(cls) == "HIDDEN" // the program's, as KT-14059's
	}
	cls.Ensure()
	return cls.Deprecated != nil && cls.Deprecated.Level == "HIDDEN"
}

func (c *Checker) findClassifier1(name string) classifier {
	// Another file's private class or typealias is found only if nothing
	// else is: pack1's private SomeClass doesn't hide pack2's by import
	// pack1.*, import pack2.*. Nor does a class deprecated with level
	// HIDDEN, imported explicitly or not, as K2's: its use is an error.
	var hidden classifier
	visible := func(k classifier) bool {
		if c.skipClassifier != nil && c.skipClassifier(k) {
			return false
		}
		if c.privateElsewhere(k) || hiddenClass(k.cls) {
			if hidden == (classifier{}) {
				hidden = k
			}
			return false
		}
		return true
	}
	if cls, ok := c.imports[name]; ok && visible(classifier{cls: cls}) {
		return classifier{cls: cls}
	}
	if a, ok := c.aliasImports[name]; ok {
		return classifier{alias: a}
	}
	own := !c.renamedAway(c.pkg.Name, name)
	if cls, ok := c.pkg.Classes[name]; ok && own && visible(classifier{cls: cls}) {
		return classifier{cls: cls}
	}
	if a, ok := c.pkg.Aliases[name]; ok && own && visible(classifier{alias: a}) {
		return classifier{alias: a}
	}
	// The program's own classes in a default-imported package, as
	// kotlin.RichError of a program compiled with -Xallow-kotlin-package.
	defaults := func() classifier {
		for _, pkg := range defaultPackages {
			if p := c.u.Pkgs[pkg]; p != nil && p != c.pkg && !c.renamedAway(p.Name, name) {
				if cls, ok := p.Classes[name]; ok && visible(classifier{cls: cls}) {
					return classifier{cls: cls}
				}
				if a, ok := p.Aliases[name]; ok && visible(classifier{alias: a}) {
					return classifier{alias: a}
				}
			}
		}
		return classifier{}
	}
	if len(c.userStars) > 0 || len(c.starOwners) > 0 {
		// The built-in classes come before the program's packages that
		// the file star-imports too, as before the class path's: List is
		// kotlin.collections.List, whatever class List they have.
		if cls := c.builtinClass(name); cls != nil {
			if k := defaults(); k != (classifier{}) {
				return k
			}
			if visible(classifier{cls: cls}) {
				return classifier{cls: cls}
			}
		}
	}
	for _, p := range c.userStars {
		if c.renamedAway(p.Name, name) {
			continue
		}
		if cls, ok := p.Classes[name]; ok && visible(classifier{cls: cls}) {
			return classifier{cls: cls}
		}
		if a, ok := p.Aliases[name]; ok && visible(classifier{alias: a}) {
			return classifier{alias: a}
		}
	}
	for _, owner := range c.starOwners {
		if cls := c.nestedOf(owner, name); cls != nil && visible(classifier{cls: cls}) {
			return classifier{cls: cls}
		}
		// import p.Owner.*: its nested typealiases too.
		if a := owner.Aliases[name]; a != nil && visible(classifier{alias: a}) {
			return classifier{alias: a}
		}
	}
	if k := defaults(); k != (classifier{}) {
		return k
	}
	if cls := c.extClass(name); cls != nil && visible(classifier{cls: cls}) {
		return classifier{cls: cls}
	}
	if a := c.extAlias(name); a != nil {
		return classifier{alias: a}
	}
	if name == "NonError" && c.richErrors() && !c.renamedAway("kotlin", name) {
		return classifier{cls: c.nonErrorClass()}
	}
	return hidden
}

// extAlias resolves a simple name of a typealias on the class path that
// isn't one of a class, in the star imports, then the default imports.
func (c *Checker) extAlias(name string) *types.AliasSym {
	ext := c.u.ext
	if kotlinTypes[name] || !ext.kotlin {
		return nil
	}
	for _, r := range c.starPkgs() {
		if a := ext.pkgAliasIn(r, name); a != nil && !c.renamedAway(r.name, name) {
			return a
		}
	}
	for _, r := range ext.defaultRefs() {
		if a := ext.pkgAliasIn(r, name); a != nil && !c.renamedAway(r.name, name) {
			return a
		}
	}
	return nil
}

// libraryAliasOf reports whether simple name name, which resolves to
// class cls, is a library's typealias of it, as HashSet is
// kotlin.collections' of java.util.HashSet: a class on the class path that
// isn't imported, explicitly or by a star import, by its own name.
func (c *Checker) libraryAliasOf(name string, cls *types.ClassSym) bool {
	ext := c.u.ext
	if cls == nil || !cls.External || !ext.kotlin || kotlinTypes[name] {
		return false
	}
	if _, ok := c.imports[name]; ok {
		return c.aliasClassImports[name] != nil
	}
	for _, r := range slices.Concat(c.starPkgs(), ext.defaultRefs()) {
		if k := ext.pkgClassIn(r, name); k != nil {
			return k == cls && ext.pkgClassAlias(r, name) == cls
		}
	}
	return false
}

// forwardedBy returns the typealias of a library that name, simple or
// qualified, is written as where it resolves to class cls, as Exception
// is kotlin's of java.lang.Exception, or nil.
func (c *Checker) forwardedBy(name string, cls *types.ClassSym) *types.AliasSym {
	ext := c.u.ext
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		if !c.libraryAliasPath(name, cls) {
			return nil
		}
		return ext.forwardingAlias(ext.pkgRef(name[:i]), name[i+1:])
	}
	if !c.libraryAliasOf(name, cls) {
		return nil
	}
	if _, ok := c.imports[name]; ok {
		return c.aliasClassImports[name]
	}
	for _, r := range slices.Concat(c.starPkgs(), ext.defaultRefs()) {
		if k := ext.pkgClassIn(r, name); k != nil {
			return ext.forwardingAlias(r, name)
		}
	}
	return nil
}

// libraryAliasPath reports whether qualified name qname is a library's
// typealias of class cls: kotlin.collections.HashSet of java.util.HashSet.
func (c *Checker) libraryAliasPath(qname string, cls *types.ClassSym) bool {
	ext := c.u.ext
	i := strings.LastIndexByte(qname, '.')
	if i < 0 || cls == nil || !cls.External || !ext.kotlin || ext.class(strings.ReplaceAll(qname, ".", "/")) != nil {
		return false
	}
	return ext.pkgClassAlias(ext.pkgRef(qname[:i]), qname[i+1:]) == cls
}

// builtinClass returns the class built into the compiler that a default
// import gives simple name name, which comes before the star imports, or
// nil: import java.lang.reflect.* doesn't hide kotlin.Array. A class of
// that name in the file's own package on the class path hides it.
func (c *Checker) builtinClass(name string) *types.ClassSym {
	if cls := types.ArrayByName(name); cls != nil && !c.renamedAway("kotlin", name) {
		return cls
	}
	ext := c.u.ext
	if !builtinClasses[name] || !ext.kotlin {
		return nil
	}
	if own := strings.ReplaceAll(c.file.Package, ".", "/"); len(c.stars) > 0 && c.stars[0] == own && ext.hasPackage(own) && !c.renamedAway(own, name) {
		if cls := ext.pkgClass(c.file.Package, name); cls != nil {
			return cls
		}
	}
	for _, r := range ext.defaultRefs() {
		if cls := ext.pkgClassIn(r, name); cls != nil && !c.renamedAway(r.name, name) {
			return cls
		}
	}
	return nil
}

// extClass resolves a simple name of a class on the class path.
func (c *Checker) extClass(name string) *types.ClassSym {
	if kotlinTypes[name] {
		return nil
	}
	ext := c.u.ext
	if cls := c.builtinClass(name); cls != nil && (c.skipClassifier == nil || !c.skipClassifier(classifier{cls: cls})) {
		return cls
	}
	// A class deprecated with level HIDDEN gives way to another star
	// import's, as K2's.
	var hidden *types.ClassSym
	for _, r := range c.starPkgs() {
		if c.renamedAway(r.name, name) {
			continue
		}
		var cls *types.ClassSym
		if ext.kotlin {
			cls = ext.pkgClassIn(r, name)
		} else {
			cls = ext.classIn(r.path, r.hash, name)
		}
		if cls != nil && hiddenClass(cls) {
			if hidden == nil {
				hidden = cls
			}
		} else if cls != nil {
			return cls
		}
	}
	if ext.kotlin {
		for _, r := range ext.defaultRefs() {
			if cls := ext.pkgClassIn(r, name); cls != nil && !c.renamedAway(r.name, name) {
				return cls
			}
		}
	}
	if !c.renamedAway("java.lang", name) {
		if cls := ext.classIn("java/lang", javaLangHash, name); cls != nil {
			return cls
		}
	}
	return hidden
}

// kotlinFuns returns the Kotlin top-level functions a simple name can
// call, in Kotlin's order: explicit imports, star imports, then default
// imports. ext selects extension functions, or the others.
func (c *Checker) kotlinFuns(name string, ext bool) []*types.FunSym {
	k := funKey{name, ext}
	if fs, ok := c.funCache[k]; ok {
		return fs
	}
	fs := c.kotlinFuns1(name, ext)
	c.funCache[k] = fs
	return fs
}

func (c *Checker) kotlinFuns1(name string, ext bool) []*types.FunSym {
	for _, fs := range c.kotlinFunLevels(name, ext) {
		if len(fs) > 0 {
			return fs
		}
	}
	return nil
}

// kotlinFunLevels returns the class path's functions with a name, by the
// level of the imports that bring them, highest first: explicit imports,
// star imports and the default imports.
func (c *Checker) kotlinFunLevels(name string, ext bool) [][]*types.FunSym {
	return c.funLevels(name, ext, nil)
}

// funLevels is kotlinFunLevels. If fits isn't nil, the class path's
// extensions are only those whose receiver type it takes, as
// pkgFunsWhere has them.
func (c *Checker) funLevels(name string, ext bool, fits func(types.Type) bool) [][]*types.FunSym {
	keep := func(fs []*types.FunSym) []*types.FunSym {
		var out []*types.FunSym
		for _, f := range fs {
			if f.Ext == ext {
				out = append(out, f)
			}
		}
		return out
	}
	levels := [][]*types.FunSym{keep(c.funImports[name])}
	ext1 := c.u.ext
	if !ext1.kotlin {
		return levels
	}
	kind := nonExtFuns
	if ext {
		kind = extFuns
	}
	var stars, defaults []*types.FunSym
	for _, r := range c.starPkgs() {
		if c.renamedAway(r.name, name) {
			continue
		}
		stars = append(stars, ext1.pkgFunsWhereIn(r, name, false, kind, fits)...)
		if c.file.SuppressInvisible {
			// ktor's recoverStackTrace(e, cont) of kotlinx.coroutines.internal.*
			// under @Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE").
			stars = append(stars, ext1.pkgFunsWhereIn(r, name, true, kind, fits)...)
		}
	}
	for _, r := range ext1.defaultRefs() {
		if !c.renamedAway(r.name, name) {
			defaults = append(defaults, ext1.pkgFunsWhereIn(r, name, false, kind, fits)...)
		}
	}
	return append(levels, stars, defaults)
}

// extCallees returns the extension functions with a name that a receiver
// of type rt may call. The program's come in the order of topFuns, and
// before the class path's default and star imports: the first of these
// scopes that has an extension for the receiver hides the others.
func (c *Checker) extCallees(name string, rt types.Type) []callee {
	return c.extCalleesFor(name, rt, nil)
}

// extLevels returns kotlinFunLevels(name, true) without the class path's
// extensions whose receiver can't take a receiver of type rt, which are
// never converted. They are cached for the receiver types that recvFits
// tells apart by their kind, class, whether a function type has its type
// arguments and whether a value may be null: all but type parameters and
// variables, whose bounds it looks at.
func (c *Checker) extLevels(name string, rt types.Type) [][]*types.FunSym {
	fits := func(r types.Type) bool { return c.recvFits(rt, r) }
	rn := rt.NonNull()
	if rn.K == types.TypeParam || rn.K == types.TypeVar || c.errorRecv {
		return c.funLevels(name, true, fits)
	}
	k := levelKey{name, rn.K, rn.C, rn.A != nil, types.MayBeNull(rt) && !rt.P}
	levels, ok := c.levelCache[k]
	if !ok {
		levels = c.funLevels(name, true, fits)
		c.levelCache[k] = levels
	}
	return levels
}

// levelKey keys Checker.levelCache: see extLevels.
type levelKey struct {
	name     string
	k        types.Kind
	c        *types.ClassSym
	args     bool
	nullable bool
}

// calleeFuns returns the functions of cs.
func calleeFuns(cs []callee) []*types.FunSym {
	fs := make([]*types.FunSym, len(cs))
	for i, cl := range cs {
		fs[i] = cl.f
	}
	return fs
}

// extCalleesFor is extCallees for call x: as in Kotlin, a level of scope
// whose extensions can't take x's arguments gives way to the next one,
// as wire's internal C.use(close, block) to the standard library's
// T.use(block). If no level's can, the first level's are returned, for
// their errors.
func (c *Checker) extCalleesFor(name string, rt types.Type, x *syntax.Call) []callee {
	if cl := c.clOfCall; cl != nil && (x == nil || x == cl) && name == "of" && rt.K == types.Class && c.clOfComp == rt.C {
		// A collection literal's of is its companion's member: K2 looks
		// no further (an extension imported as of isn't one).
		return nil
	}
	var unfit []callee
	fits := func(fs []*types.FunSym) []callee {
		var out []callee
		for _, f := range fs {
			if f.Ext && c.recvFits(rt, f.Recv) {
				out = append(out, callee{f: f, tparams: f.TypeParams, ext: rt})
			}
		}
		if slices.ContainsFunc(out, func(cl callee) bool { return c.hiddenFun(cl.f) }) {
			// Other files' private extensions give way to the visible
			// ones: two files' private Modifier.preview().
			all := out
			out = slices.DeleteFunc(slices.Clone(out), func(cl callee) bool { return c.hiddenFun(cl.f) })
			if len(out) == 0 {
				if unfit == nil {
					unfit = all
				}
				return nil
			}
		}
		if x != nil && x.Operator && slices.ContainsFunc(out, func(cl callee) bool { return cl.f.Operator }) {
			// An operator call's candidates are operator functions:
			// import foo.foo as invoke doesn't make foo one of 42()'s
			// next to an operator Int.invoke.
			out = slices.DeleteFunc(out, func(cl callee) bool { return !cl.f.Operator })
		} else if x != nil && len(out) > 0 && (x.Operator || x.Infix && !slices.ContainsFunc(out, func(cl callee) bool { return cl.f.Infix })) {
			// A level whose candidates all lack the modifier gives way
			// to the next, as in K2: a local fun Example.minus to a
			// top-level operator one, for a - b.
			if unfit == nil {
				unfit = out
			}
			return nil
		}
		if x != nil && len(out) > 0 && !slices.ContainsFunc(out, func(cl callee) bool { return c.recvTakes(rt, cl.f.Recv) && c.mayTake(cl.f, x) }) {
			if unfit == nil {
				unfit = out
			}
			return nil
		}
		return out
	}
	// typedFits is fits for the extensions declared in classes, which
	// give way to the top-level ones when the arguments' types don't fit
	// either: a class's Prefs.get(key, gson: Gson) to an imported
	// Prefs.get(key, default: T) for get(key, 0).
	var ts []types.Type
	typedFits := func(fs []*types.FunSym) []callee {
		out := fits(fs)
		if x == nil || len(out) == 0 {
			return out
		}
		if ts == nil {
			ts = c.argTypes(x)
		}
		if !c.takeTypes(calleeFuns(out), x, ts) {
			if unfit == nil {
				unfit = out
			}
			return nil
		}
		return out
	}
	if name == "iterator" && rt.NonNull().IsArray() && c.u.ext.kotlin {
		// An array's iterator(), a member to Kotlin: a static function of
		// the standard library on the JVM.
		if f := c.arrayIterator(rt.NonNull()); f != nil {
			return []callee{{f: f, tparams: f.TypeParams, ext: rt}}
		}
	}
	if pkg, simple, ok := pluginQualified(c, name); ok {
		return fits(c.u.ext.pkgFuns(pkg, simple))
	}
	// Local extension functions in scope come first.
	// Each scope's are a level: one whose can't take the call gives way
	// to the scope around it, Int.foo for 2.foo() past an inner
	// Long.foo.
	if c.scope != nil {
		for _, fs := range c.localExtLevels(name) {
			if out := fits(fs); len(out) > 0 {
				return out
			}
		}
	}
	// Those declared in the classes of lambdas' implicit receivers, the
	// innermost first, with that receiver as their dispatch receiver:
	// SelectBuilder's SelectClause1<Q>.invoke in select { d.onAwait { } },
	// and the delegate's in with(delegate) { calculate() } in an override
	// of the member extension calculate. Those of receivers outside the
	// class come after its own.
	recvExts := func(outer bool) []callee {
		for i := len(c.recvs) - 1; i >= 0; i-- {
			r := &c.recvs[i]
			if r.outer != outer {
				continue
			}
			rt := c.scope.narrowed(r.sym).NonNull()
			if cls := c.classOf(rt); cls != nil && c.mayHaveMemberExts(cls) {
				if out := fits(memberExtMethods(cls, name)); len(out) > 0 {
					for j := range out {
						out[j].dispatchRecv = r
						out[j].recv = c.memberSubst(rt, out[j].f.Owner) // Builder<R>'s R
					}
					return out
				}
			}
		}
		return nil
	}
	if out := recvExts(false); len(out) > 0 {
		return out
	}
	if c.cls != nil {
		// Then those declared in the enclosing class: their dispatch
		// receiver is the innermost implicit receiver after the lambdas'.
		if out := typedFits(memberExtMethods(c.cls, name)); len(out) > 0 {
			c.captureThis()
			for j := range out {
				out[j].recv = c.memberSubst(c.cls.This(), out[j].f.Owner) // a superclass's C
			}
			return out
		}
		// Then those declared in the objects in scope: companions.
		for _, obj := range c.scopeObjects() {
			if out := typedFits(memberExtMethods(obj, name)); len(out) > 0 {
				return dispatchOn(out, obj)
			}
		}
	}
	if out := recvExts(true); len(out) > 0 {
		return out
	}
	for _, mi := range c.memberImportsOf(name) {
		if mi.owner.Object {
			if out := fits(memberExtMethods(mi.owner, mi.name)); len(out) > 0 {
				return dispatchOn(out, mi.owner)
			}
		}
	}
	if out := fits(c.userFuns[name]); len(out) > 0 {
		return out
	}
	// Explicitly imported ones come before the package's, if one fits.
	if out := fits(c.funImports[name]); len(out) > 0 {
		return out
	}
	var fs []*types.FunSym
	for _, p := range c.userStars {
		fs = append(fs, c.funsOf(p, name)...)
	}
	if out := fits(c.funsOf(c.pkg, name)); len(out) > 0 {
		// They give way to the star-imported ones if only those take the
		// arguments' types: kotlinx.coroutines.time's
		// Flow<T>.debounce(Duration) to kotlinx.coroutines.flow's
		// Flow<T>.debounce(Long).
		if stars := fits(fs); x != nil && len(stars) > 0 {
			if ts == nil {
				ts = c.argTypes(x)
			}
			if !c.takeTypes(calleeFuns(out), x, ts) && c.takeTypes(calleeFuns(stars), x, ts) {
				return stars
			}
		}
		return out
	}
	if out := fits(fs); len(out) > 0 {
		return out
	}
	// The first level of imports with an extension for the receiver.
	for _, fs := range c.extLevels(name, rt) {
		if out := fits(fs); len(out) > 0 {
			return out
		}
	}
	return unfit
}

// memberImportsOf returns the members imported by name.
func (c *Checker) memberImportsOf(name string) []memberImport {
	mi, ok := c.memberImports[name]
	if !ok {
		return nil
	}
	return append([]memberImport{mi}, c.moreMemberImports[name]...)
}

// dispatchOn makes obj the dispatch receiver of member extensions.
func dispatchOn(cands []callee, obj *types.ClassSym) []callee {
	for i := range cands {
		cands[i].dispatch = obj
	}
	return cands
}

// recvFits reports whether an extension declared for receivers of type r
// may be called on a receiver of type rt, judging by its class: inference
// checks type arguments and bounds.
func (c *Checker) recvFits(rt, r types.Type) bool {
	switch {
	case r.K == types.Invalid:
		return false
	case rt.K == types.Invalid && c.errorRecv:
		return true
	case types.MayBeNull(rt) && !rt.P && !types.MayBeNull(r):
		return false
	case r.IsParam():
		return true
	case rt.K == types.Null:
		return true // null fits a nullable receiver: null.f() for Id?.f()
	case rt.K == types.Nothing:
		return true // Nothing is a subtype of every type: todo() * "" for Int.times
	}
	rn := r.NonNull()
	switch rn.K {
	case types.Any:
		return true
	case types.Class:
		return c.isSubclass(rt, rn.C)
	}
	return rt.NonNull().K == rn.K
}

// recvTakes reports whether an extension whose receiver type is r, which
// recvFits rt, takes a receiver of type rt: a receiver type with type
// arguments but no type parameters must be a supertype, so a List<T> has
// no List<Module>.plus, and a type parameter's bound must be one, so
// ktor's T.use for T : Closeable? gives way to the standard library's
// for a kotlinx.io Source, which is only AutoCloseable.
func (c *Checker) recvTakes(rt, r types.Type) bool {
	if r.IsParam() {
		b := r.Param().Bound()
		if b.K != types.Class || b.HasParams() || b.HasVars() || rt.HasVars() {
			return true
		}
		return c.subtype(rt.NonNull(), b.NonNull())
	}
	rn := r.NonNull()
	if rn.K != types.Class || rn.A == nil || rn.HasParams() || rt.HasVars() {
		return true
	}
	return c.subtype(rt.NonNull(), rn)
}

// extProp checks x.name as an extension property of a receiver of type rt.
// The program's extension properties come first, in the order of
// extCallees, then the class path's.
func (c *Checker) extProp(x *syntax.Member, rt types.Type) (types.Type, bool) {
	var best *types.FunSym
	var bestSub types.Subst // a superclass's type parameters, for a member's
	sub := func(g *types.FunSym) types.Subst { return nil }
	// Another file's private one is taken only where no other fits, for
	// the error.
	bestSeen := false
	fits := func(gs []*types.FunSym) {
		for _, g := range gs {
			s := sub(g)
			if g.Hidden {
				continue // deprecated with level HIDDEN: unresolved
			}
			if !c.recvFits(rt, s.Apply(g.Recv)) {
				continue // nor is its type inferred, which may be in progress
			}
			if !c.recvTakes(rt, s.Apply(g.Recv)) {
				continue // { 8 }.p of (() -> String).p: none applicable
			}
			ensureFun(g)
			seen := g.Owner != nil || !g.Private || c.canSee(syntax.Private, nil, g.Facade)
			if best == nil || seen && !bestSeen || seen == bestSeen && c.subtype(s.Apply(g.Recv), bestSub.Apply(best.Recv)) {
				best, bestSub, bestSeen = g, s, seen
			}
		}
	}
	// A plugin's code reads one by its qualified name, as pluginQualified
	// describes for functions.
	if pkg, simple, ok := pluginQualified(c, x.Name); ok {
		fits(c.u.ext.pkgExtProps(pkg, simple))
	}
	// Those declared in the classes of the implicit receivers, the
	// innermost first, with that receiver as their dispatch receiver:
	// vico's MeasuringContext's Dp.pixels in with(context) { }. Those of
	// the code in the class come before the class's, those around an
	// object expression after.
	var dispatch *types.ClassSym
	var dispatchRecv *implicitRecv
	recvs := func(outer bool) {
		for i := len(c.recvs) - 1; i >= 0 && best == nil; i-- {
			r := &c.recvs[i]
			if r.outer != outer {
				continue
			}
			t := c.scope.narrowed(r.sym).NonNull()
			if cls := c.classOf(t); cls != nil && c.mayHaveMemberExts(cls) {
				sub = func(g *types.FunSym) types.Subst { return c.memberSubst(t, g.Owner) }
				if fits(memberExtProps(cls, x.Name)); best != nil {
					dispatch, dispatchRecv = nil, r
				}
				sub = func(g *types.FunSym) types.Subst { return nil }
			}
		}
	}
	recvs(false)
	// Then those declared in the class the code is in, then those of the
	// objects in scope, and imported ones of objects.
	if c.cls != nil && best == nil {
		sub = func(g *types.FunSym) types.Subst { return c.memberSubst(c.cls.This(), g.Owner) }
		if fits(memberExtProps(c.cls, x.Name)); best != nil {
			c.captureThis()
		}
		sub = func(g *types.FunSym) types.Subst { return nil }
		for _, obj := range c.scopeObjects() {
			if best == nil {
				fits(memberExtProps(obj, x.Name))
				dispatch = obj
			}
		}
	}
	recvs(true)
	amb := false
	for _, mi := range c.memberImportsOf(x.Name) {
		if mi.owner.Object && best == nil {
			fits(memberExtProps(mi.owner, mi.name))
			dispatch = mi.owner
		}
	}
	if best == nil {
		dispatch = nil
		if fits(c.userExtProps[x.Name]); best != nil && len(best.TypeParams) == 0 {
			// Two explicitly imported ones for one receiver type are
			// ambiguous: import b.d, import c.d of A.d.
			for _, g := range c.userExtProps[x.Name] {
				if g != best && !g.Hidden && len(g.TypeParams) == 0 && c.recvFits(rt, g.Recv) && c.sameType(g.Recv, best.Recv) {
					c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s", x.Name)
					break
				}
			}
		}
		amb = c.ambiguousExtProp(x, rt, best, c.userExtProps[x.Name])
	}
	if best == nil {
		fits(c.pkg.ExtProps[x.Name])
		amb = c.ambiguousExtProp(x, rt, best, c.pkg.ExtProps[x.Name])
	}
	for _, p := range c.userStars {
		if best == nil {
			fits(p.ExtProps[x.Name])
		}
	}
	if best == nil && c.u.ext.kotlin {
		for _, r := range c.starPkgs() {
			fits(c.u.ext.pkgExtPropsIn(r, x.Name))
		}
		for _, r := range c.u.ext.defaultRefs() {
			fits(c.u.ext.pkgExtPropsIn(r, x.Name))
		}
	}
	if best == nil {
		return types.InvalidType, false
	}
	x.Getter, x.Dispatch = best, dispatch
	if dispatchRecv != nil {
		th := recvThis(dispatchRecv, x.P)
		c.value(th, noWant)
		x.DispatchThis = th
	}
	if amb {
		return types.InvalidType, true // nor does a lambda's result infer a type
	}
	if len(best.TypeParams) == 0 {
		if rt.HasVars() {
			// A builder's receiver, whose variables the receiver type
			// constrains: see stubInference.
			c.subtype(rt, bestSub.Apply(best.Recv))
		}
		return bestSub.Apply(best.Ret), true
	}
	sys := newSystem(c)
	vars := sys.fresh(best.TypeParams, bestSub, x.P)
	sys.sub(rt, vars.ApplyIn(best.Recv))
	for _, cp := range best.Contexts {
		// As a call's (see constrainContexts), the context arguments'
		// types constrain the type parameters too: context(_: C<B>) val
		// <A, B> R<A>.p.
		if want := vars.ApplyIn(cp.Type); want.HasVars() && !cp.NoInfer {
			if _, t, ok, _ := c.contextValue(x.P, func(t types.Type) bool { return c.contextFits(sys.clone(), t, want) }); ok {
				sys.sub(t, want)
			}
		}
	}
	sys.finish()
	if hasReified(best) {
		c.reifiedProp(x, best, vars, sys)
	}
	c.notePlatformArgs(x, best.TypeParams, vars, sys)
	return sys.final(vars.Apply(best.Ret)), true
}

// ambiguousExtProp reports x.name as ambiguous where best, which gs's
// extension properties without type parameters took for a receiver of
// type rt, is no more specific than another of them that takes it too:
// { TODO() }.p of (() -> String).p and (() -> Unit).p.
func (c *Checker) ambiguousExtProp(x *syntax.Member, rt types.Type, best *types.FunSym, gs []*types.FunSym) bool {
	if best == nil || len(best.TypeParams) > 0 || best.Recv.IsParam() || rt.HasVars() {
		return false
	}
	for _, g := range gs {
		if g == best || deprecatedHidden(g) || len(g.TypeParams) > 0 || g.Recv.IsParam() {
			continue
		}
		if c.recvFits(rt, g.Recv) && c.recvTakes(rt, g.Recv) && !c.subtype(best.Recv, g.Recv) {
			c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s", x.Name)
			return true
		}
	}
	return false
}

// lookupClass resolves a simple or qualified class name.
func (c *Checker) lookupClass(name string) *types.ClassSym {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		parts := strings.Split(name, ".")
		if cls := c.dottedClass(parts); cls != nil {
			return cls
		}
		if len(parts) == 2 && parts[1] == "Companion" && kotlinTypes[parts[0]] {
			if obj := c.builtinCompanion(parts[0]); obj != nil {
				return obj // Int.Companion, as an extension's receiver
			}
		}
		if a := c.lookupAlias(name); a != nil {
			return c.aliasClass(a) // a.b.Alias(x), Outer.Alias.member
		}
		if first := c.findClass(parts[0]); first != nil && first.External && !aliasQualifier(c.findClassifier(parts[0]), parts) {
			// A nested type of a Kotlin collection type: Map.Entry.
			if first.KotlinName != "" {
				if _, ok := collectionJVM[first.KotlinName+"."+strings.Join(parts[1:], ".")]; ok {
					return c.u.ext.kclass(first.KotlinName + "." + strings.Join(parts[1:], "."))
				}
			}
			// A nested class of a class on the class path: Thread.State.
			if cls := c.u.ext.class(first.Name + "$" + strings.Join(parts[1:], "$")); cls != nil {
				return cls
			}
			// Or one of a star-imported class of a built-in one's name,
			// which has no such class: K2 resolves the whole path at
			// each level of scope.
			if ks := c.starNearest(parts[0]); first == c.builtinClass(parts[0]) && len(ks) == 1 {
				cls := ks[0].cls
				for _, n := range parts[1:] {
					if cls == nil {
						break
					}
					cls = c.nestedOf(cls, n)
				}
				if cls != nil {
					return cls
				}
			}
		}
		if cls := c.u.ext.class(strings.ReplaceAll(name, ".", "/")); cls != nil {
			return cls
		}
		// A nested type of a Kotlin collection type by its qualified name:
		// kotlin.collections.Map.Entry.
		for j := len(parts) - 1; j >= 2; j-- {
			k := strings.Join(parts[:j], "/") + "." + strings.Join(parts[j:], ".")
			if _, ok := collectionJVM[k]; ok {
				return c.u.ext.kclass(k)
			}
		}
		// A nested class of a class path class by its qualified name:
		// java.util.AbstractMap.SimpleEntry.
		for j := len(parts) - 1; j >= 2; j-- {
			if cls := c.u.ext.class(strings.Join(parts[:j], "/") + "$" + strings.Join(parts[j:], "$")); cls != nil {
				return cls
			}
		}
		if !c.u.ext.kotlin {
			return nil
		}
		return c.u.ext.pkgClass(name[:i], name[i+1:])
	}
	return c.findClass(name)
}

// isVar reports whether name refers to a variable, without inferring its type.
func (c *Checker) isVar(name string) bool {
	if _, _, ok := c.scope.lookup(name); ok {
		return true
	}
	if c.state.plugin && (c.u.isPackage(name) || c.u.ext.hasPackageTree(name)) {
		// A plugin's code names classes by their qualified names, whose
		// packages no property of the class hides, as kotlinc's plugins
		// refer to them: lib.LibPoint in a class with a val lib.
		return false
	}
	return c.nonLocalVar(name)
}

// nonLocalVar reports whether name names a property that isn't a local:
// of the class the code is in, an object in scope, an implicit receiver,
// or a top-level or imported one.
func (c *Checker) nonLocalVar(name string) bool {
	if c.cls != nil && c.userProp(c.cls, name) != nil {
		return true
	}
	if (c.cls != nil || c.staticCls != nil) && c.objectHasProp(name) {
		// A property of a companion or another object in scope, which
		// comes before a package of its name: c.length for a companion's
		// val c, next to a package c.
		return true
	}
	// So does one of an implicit receiver: b.length in fun A.f() or
	// with(a) { }, for an A's val b.
	recvHas := func(v *types.VarSym) bool {
		cls := c.classOf(c.scope.narrowed(v).Flex())
		return cls != nil && c.hasProp(cls, name)
	}
	if c.this != nil && recvHas(c.this) {
		return true
	}
	for i := range c.recvs {
		if recvHas(c.recvs[i].sym) {
			return true
		}
	}
	return c.topVar(name) != nil || c.valueImport(name)
}

// userClass returns a class of the program by its package and name.
func (c *Checker) userClass(pkg, name string) *types.ClassSym {
	if p := c.u.Pkgs[pkg]; p != nil && pkg != "" {
		return p.Classes[name]
	}
	return nil
}

// packageRef returns the package of the program that x names, as a.b in
// a.b.f(), or nil.
func (c *Checker) packageRef(x syntax.Expr) *Package {
	root := x
	for m, ok := root.(*syntax.Member); ok; m, ok = root.(*syntax.Member) {
		root = m.X
	}
	if id, ok := root.(*syntax.Ident); !ok || !c.u.prefixes[id.Name] {
		return nil
	}
	name := c.qualifiedName(x)
	if name == "" || !strings.Contains(name, ".") && c.findClass(name) != nil {
		return nil
	}
	if p := c.u.Pkgs[name]; p != nil && name != "" {
		return p
	}
	return nil
}

// qualifiedName returns the dotted name that x spells, a.b.c, if it is a
// chain of names whose first isn't a variable, or "".
func (c *Checker) qualifiedName(x syntax.Expr) string {
	switch x := x.(type) {
	case *syntax.Ident:
		if c.isVar(x.Name) {
			return ""
		}
		return x.Name
	case *syntax.Member:
		if x.Safe {
			return ""
		}
		if q := c.qualifiedName(x.X); q != "" {
			return q + "." + x.Name
		}
	}
	return ""
}

// recvExtProp reports whether an implicit receiver has an extension
// property name, which comes before a library package of that name:
// kotlin in kotlin.runCatching { } in a fun Class<*>.f() is Class.kotlin.
func (c *Checker) recvExtProp(name string) bool {
	vals := c.implicitVals()
	if len(vals) == 0 {
		return false
	}
	cands := [][]*types.FunSym{c.userExtProps[name], c.pkg.ExtProps[name]}
	for _, p := range c.userStars {
		cands = append(cands, p.ExtProps[name])
	}
	if c.u.ext.kotlin {
		for _, s := range c.stars {
			cands = append(cands, c.u.ext.pkgExtProps(strings.ReplaceAll(s, "/", "."), name))
		}
		for _, pkg := range defaultPackages {
			cands = append(cands, c.u.ext.pkgExtProps(pkg, name))
		}
	}
	for _, v := range vals {
		t := v.t
		if v.sym != nil {
			t = c.scope.narrowed(v.sym)
		}
		for _, gs := range cands {
			for _, g := range gs {
				if c.recvFits(t.Flex(), g.Recv) {
					return true
				}
			}
		}
	}
	return false
}

// libraryPackageFuns returns the top-level functions of a library's
// package that a qualified name a.b.f names, if a.b is that package rather
// than a value or a class.
func (c *Checker) libraryPackageFuns(fn *syntax.Member) []*types.FunSym {
	ext := c.u.ext
	if !ext.kotlin {
		return nil
	}
	name := c.qualifiedName(fn.X)
	if name == "" || !ext.isKotlinPackage(name) {
		return nil
	}
	if root, _, _ := strings.Cut(name, "."); c.findClass(root) != nil || c.u.Pkgs[root] != nil || c.recvExtProp(root) {
		return nil
	}
	fs := ext.pkgFuns(name, fn.Name)
	if c.file.SuppressInvisible {
		// kotlin.coroutines.jvm.internal.probeCoroutineCreated(completion)
		// under @Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE").
		fs = append(slices.Clip(fs), ext.pkgInternalFuns(name, fn.Name)...)
	}
	return nonExt(fs)
}

// libraryPackageVar returns the top-level property of a library's package
// that a qualified name a.b.x names, as libraryPackageFuns its functions.
func (c *Checker) libraryPackageVar(x *syntax.Member) *types.VarSym {
	ext := c.u.ext
	if !ext.kotlin {
		return nil
	}
	name := c.qualifiedName(x.X)
	if name == "" || !ext.isKotlinPackage(name) {
		return nil
	}
	if root, _, _ := strings.Cut(name, "."); c.findClass(root) != nil || c.u.Pkgs[root] != nil || c.recvExtProp(root) {
		return nil
	}
	return ext.pkgVar(name, x.Name)
}

// classRef returns the class that x names, if x is a class name rather
// than a value: Math in Math.max(a, b), or java.util.Random.
func (c *Checker) classRef(x syntax.Expr) *types.ClassSym {
	switch x := x.(type) {
	case *syntax.Ident:
		if c.isVar(x.Name) {
			return nil
		}
		if cls := c.starQualifierDefault(x.Name); cls != nil {
			return cls // Map of import java.util.*, import some.*
		}
		if cls := c.findClass(x.Name); cls != nil {
			return cls
		}
		return c.rootQualifier(x.Name)
	case *syntax.Member:
		var parts []string
		var e syntax.Expr = x
		for {
			if m, ok := e.(*syntax.Member); ok && !m.Safe {
				parts = append(parts, m.Name)
				e = m.X
				continue
			}
			break
		}
		id, ok := e.(*syntax.Ident)
		if !ok || c.isVar(id.Name) {
			return nil
		}
		path := id.Name
		names := []string{id.Name}
		for i := len(parts) - 1; i >= 0; i-- {
			path += "/" + parts[i]
			names = append(names, parts[i])
		}
		first := c.starQualifierDefault(id.Name) // Map.Entry of import java.util.*, import some.*
		starDefault := first != nil
		if first == nil {
			first = c.findClass(id.Name)
		}
		if first != nil && !(c.defaultImported(id.Name, first) && c.u.isPackage(id.Name)) {
			// As in K2, a first name that is a classifier in scope names
			// it, not a package: in a package with a class a, a.b is a's
			// nested b or nothing, even next to a package a with a class
			// b. Thread.State, Outer.Nested. A root package still beats a
			// default import: Package.Outer in a package Package isn't
			// java.lang.Package's.
			cls := first
			if !starDefault && c.findClassifier(id.Name).alias != nil {
				// As in K2, a typealias gives a qualifier only its class's
				// companion: Alias.Nested is unresolved.
				cls = nil
			}
			for i := len(parts) - 1; i >= 0 && cls != nil; i-- {
				cls = c.nestedOf(cls, parts[i])
			}
			if cls != nil {
				return cls
			}
			if a := c.lookupAlias(strings.Join(names, ".")); a != nil {
				return c.aliasClass(a) // Outer.Alias
			}
			return nil
		}
		if cls := c.dottedClass(names); cls != nil {
			return cls
		}
		if a := c.lookupAlias(strings.Join(names, ".")); a != nil {
			return c.aliasClass(a) // a.b.Alias
		}
		if c.u.isPackage(strings.ReplaceAll(path, "/", ".")) {
			return nil
		}
		if cls := c.rootQualifier(id.Name); cls != nil && !c.u.isPackage(id.Name) {
			for i := len(parts) - 1; i >= 0 && cls != nil; i-- {
				cls = c.nestedOf(cls, parts[i])
			}
			if cls != nil {
				return cls // Klass.Nested of the root package's Klass
			}
		}
		if c.binaryNestedName(names) {
			return nil
		}
		if cls := c.u.ext.class(path); cls != nil {
			return cls
		}
		if pkg := strings.Join(names[:len(names)-1], "."); c.u.ext.kotlin {
			// A library's typealias of a class: kotlin.NoSuchElementException.
			if cls := c.u.ext.pkgClass(pkg, names[len(names)-1]); cls != nil {
				return cls
			}
		}
		// java.util.AbstractMap.SimpleEntry: a nested class by its
		// qualified name.
		for j := len(names) - 1; j >= 2; j-- {
			if cls := c.u.ext.class(strings.Join(names[:j], "/") + "$" + strings.Join(names[j:], "$")); cls != nil {
				return cls
			}
		}
	}
	return nil
}

// rootQualifier returns the class that name, the first name of a
// qualified name, names in the root package, or that a typealias there
// expands to, for a file of another package, which doesn't see the root
// package's classifiers by their simple names: as in K2 (KT-69985),
// Klass.Nested and Klass.companionFun() find the root package's Klass,
// though Klass alone doesn't.
func (c *Checker) rootQualifier(name string) *types.ClassSym {
	if c.pkg == nil || c.pkg.Name == "" {
		return nil
	}
	if p := c.u.Pkgs[""]; p != nil {
		if cls := p.Classes[name]; cls != nil && !c.privateElsewhere(classifier{cls: cls}) {
			return cls
		}
		if a := p.Aliases[name]; a != nil && !c.privateElsewhere(classifier{alias: a}) {
			return c.aliasClass(a)
		}
	}
	if cls := c.u.ext.class(name); cls != nil && !privateClass(cls) {
		return cls
	}
	if c.u.ext.kotlin {
		return c.u.ext.pkgClass("", name) // a typealias of another module's
	}
	return nil
}

// rootObject resolves x, the receiver of a member, to the object that a
// class of the root package is or has as its companion, where x names
// nothing else (see rootQualifier): Objekt.f(), Klass.companionF().
func (c *Checker) rootObject(x syntax.Expr) {
	id, ok := x.(*syntax.Ident)
	if !ok || id.Object != nil || c.pkg == nil || c.pkg.Name == "" || c.isVar(id.Name) || c.findClass(id.Name) != nil || c.u.isPackage(id.Name) {
		return
	}
	if cls := c.rootQualifier(id.Name); cls != nil {
		if obj := objectOf(cls); obj != nil {
			id.Object = obj
		}
	}
}

// defaultImported reports whether a simple name finds cls, a class on the
// class path, by a default import only: java.lang.Package, kotlin.Pair.
func (c *Checker) defaultImported(name string, cls *types.ClassSym) bool {
	if !cls.External || cls.Outer != nil {
		return false
	}
	if _, ok := c.imports[name]; ok {
		return false
	}
	pkg, _, _ := strings.Cut(cls.Name, "$")
	if i := strings.LastIndex(pkg, "/"); i >= 0 {
		pkg = pkg[:i]
	} else {
		return false
	}
	if pkg == "java/lang" {
		return true
	}
	for _, d := range defaultPackages {
		if strings.ReplaceAll(d, ".", "/") == pkg {
			return true
		}
	}
	return false
}

// binaryNestedName reports whether a qualified name spells a nested class
// of the class path by its binary name, with a '$' after its outer class's
// name: test.`Outer$Nested`, which Kotlin doesn't resolve.
func (c *Checker) binaryNestedName(names []string) bool {
	for i := 1; i < len(names); i++ {
		outer, _, ok := strings.Cut(names[i], "$")
		if ok && outer != "" && c.u.ext.class(strings.Join(names[:i], "/")+"/"+outer) != nil {
			return true
		}
	}
	return false
}

// packageName reports whether name, as a or a.b, names a package of the
// program or the class path, and not a variable or a class.
func (c *Checker) packageName(name string) bool {
	root, _, _ := strings.Cut(name, ".")
	return name != "" && !c.isVar(root) && c.findClass(root) == nil &&
		(c.u.isPackage(name) || c.u.ext.hasPackageTree(strings.ReplaceAll(name, ".", "/")))
}

// qualifierValue reports, as K2 does, a class without a companion object
// or a package as the receiver of a safe call x?.y, which is a value:
// Test?.FOO for a Java class Test, or foo?.s for a package foo.
func (c *Checker) qualifierValue(x syntax.Expr) bool {
	if cls := c.classRef(x); cls != nil {
		if objectOf(cls) != nil {
			return false
		}
		c.errorf(x.Pos(), "NO_COMPANION_OBJECT", "classifier '%s' does not have a companion object, so it cannot be used as an expression", cls.DisplayName())
		return true
	}
	if name := c.qualifiedName(x); name != "" && c.u.isPackage(name) {
		c.errorf(x.Pos(), "EXPRESSION_EXPECTED_PACKAGE_FOUND", "expression expected, but a package name found")
		return true
	}
	return false
}

// noteQualifierSafe records safe call x whose receiver qualifierValue
// reported, which K2 also warns of as UNNECESSARY_SAFE_CALL.
//
// K2 resolves the member on the error value, of type Unit, where it finds
// none: kotlinc's UNRESOLVED_REFERENCE of FOO too.
func (c *Checker) noteQualifierSafe(x *syntax.Member) {
	p := x.P
	if x.Dot.Line > 0 {
		p = syntax.Pos{Line: x.Dot.Line, Col: x.Dot.Col + 2}
	}
	c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference '%s' on receiver of type 'Unit'", x.Name)
	if c.qualifierSafe == nil {
		c.qualifierSafe = map[*syntax.Member]bool{}
	}
	c.qualifierSafe[x] = true
}

// jdkPackage reports whether class name is in one of the JDK's packages,
// in which Kotlin code can't be.
func jdkPackage(name string) bool {
	for _, p := range []string{"java/", "javax/", "jdk/", "sun/", "com/sun/"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// packagePrivate reports whether a Java member's access flags make it
// package-private: neither public, protected nor private.
func packagePrivate(access uint16) bool {
	return access&(classfile.AccPublic|classfile.AccProtected|classfile.AccPrivate) == 0
}

// samePackage reports whether the code is in the package of class cls.
func (c *Checker) samePackage(cls *types.ClassSym) bool {
	pkg := ""
	if i := strings.LastIndexByte(cls.Name, '/'); i >= 0 {
		pkg = cls.Name[:i]
	}
	return c.file != nil && pkg == strings.ReplaceAll(c.file.Package, ".", "/")
}

// javaPackage reports whether cls is a Java class of the code's package,
// whose protected members the code sees, as Java's do.
func (c *Checker) javaPackage(cls *types.ClassSym) bool {
	return cls != nil && cls.External && cls.KotlinName == "" && c.samePackage(cls)
}

// usable loads a Java class and reports whether kc can use it.
func (c *Checker) usable(cls *types.ClassSym, p syntax.Pos) bool {
	if !cls.External {
		return true
	}
	cls.Ensure()
	switch {
	case cls.Missing:
		c.errorf(p, "MISSING_DEPENDENCY_CLASS", "cannot read class %s", cls.Name)
	case cls.Private && !(cls.Internal && c.file.SuppressInvisible) && !(cls.PackagePrivate && c.samePackage(cls)):
		// SafeCollector : ContinuationImpl under @Suppress("INVISIBLE_REFERENCE").
		c.errorf(p, "INVISIBLE_REFERENCE", "class %s is not public", cls.DisplayName())
	case c.invisibleJavaOuter(cls) != nil:
		c.errorf(p, "INVISIBLE_REFERENCE", "class %s is not public", c.invisibleJavaOuter(cls).DisplayName())
	default:
		c.checkModuleExport(cls, p)
		return true
	}
	return false
}

// invisibleLibraryClass reports whether cls is a class of the class path
// or of the Java sources that the code can't see (see usable): one that
// isn't public, as a package-private class of another package, or nested
// in one.
func (c *Checker) invisibleLibraryClass(cls *types.ClassSym) bool {
	if !cls.External {
		return false
	}
	cls.Ensure()
	return !cls.Missing && cls.Private && !(cls.Internal && c.file.SuppressInvisible) && !(cls.PackagePrivate && c.samePackage(cls)) ||
		c.invisibleJavaOuter(cls) != nil
}

// invisibleJavaOuter returns the Java class that Java class cls is nested
// in, directly or not, that the code can't see, or nil: p.Foo.Nested is
// as invisible as a package-private p.Foo outside p, though public.
func (c *Checker) invisibleJavaOuter(cls *types.ClassSym) *types.ClassSym {
	if cls.FromKotlin || c.u.ext == nil || c.file.SuppressInvisible {
		return nil
	}
	for name := cls.Name; ; {
		i := strings.LastIndexByte(name, '$')
		if i <= strings.LastIndexByte(name, '/')+1 {
			return nil
		}
		name = name[:i]
		o := c.u.ext.class(name)
		if o == nil {
			return nil
		}
		if o.Ensure(); o.Missing || o.FromKotlin {
			return nil
		}
		if o.Private && !(o.PackagePrivate && c.samePackage(o)) {
			return o
		}
	}
}

// checkModuleExport reports a use of a class whose Java module the
// code's may not use: a JDK class whose module doesn't export its package
// to all modules, as the program's unnamed module needs (sun.awt.image's,
// of java.desktop), and in the Java module system more (see jpms.go). The
// class's type stays, as in FIR.
func (c *Checker) checkModuleExport(cls *types.ClassSym, p syntax.Pos) {
	c.checkModuleAccess(cls, p)
}

// boundWith returns the first bound for which has holds of a type
// parameter t with several bounds, whose members are those of all of
// them: x.copy() for T : Throwable, T : Copyable<T>. Otherwise, it
// returns t.
func (c *Checker) boundWith(t types.Type, has func(*types.ClassSym) bool) types.Type {
	if t.K != types.TypeParam && t.K != types.TypeVar || len(t.Param().Bounds) < 2 {
		return t
	}
	for _, b := range t.Param().Bounds {
		if cls := c.classOf(b.NonNull()); cls != nil && has(cls) {
			return b.NonNull()
		}
	}
	return t
}

// classOf returns the class whose members a receiver of type t has.
func (c *Checker) classOf(t types.Type) *types.ClassSym {
	switch t.K {
	case types.Class:
		return t.C
	case types.Any:
		return c.u.ext.class("java/lang/Object")
	case types.Unit:
		return c.u.ext.class("kotlin/Unit") // the object's
	case types.TypeParam, types.TypeVar:
		return c.classOf(t.Param().Bound().NonNull())
	}
	return nil
}

// jvmClass returns the Java class of values of type t, boxed for
// primitives, for subtype checks against Java classes.
func (c *Checker) jvmClass(t types.Type) *types.ClassSym {
	switch t.K {
	case types.String:
		return c.u.ext.class("java/lang/String")
	case types.Class:
		return t.C
	}
	if box := types.PrimOf(t.K).Box; box != "" {
		return c.u.ext.class(box)
	}
	return nil
}

// javaMethods collects the instance methods named name of cls and its
// supertypes. An override hides the methods it overrides.
func (c *Checker) javaMethods(cls *types.ClassSym, name string) []*types.FunSym {
	k := methodsKey{cls, name}
	cache := &c.u.ext.caches
	if !cls.External && !cls.Global || cls.Source {
		cache = &c.u.local
	}
	if ms, ok := cache.methods.Load(k); ok {
		return ms
	}
	ms := javaMethods(cls, name)
	if len(ms) == 0 && (cls.Interface || cls.Array) && anyMember[name] {
		// A Kotlin interface's supertypes, as its metadata gives them, end
		// without Any: a function value's f.equals(g) is Object's. So do
		// an array's: a.toString().
		if object := c.u.ext.class("java/lang/Object"); object != nil {
			ms = javaMethods(object, name)
		}
	}
	for _, f := range ms {
		c.inheritExtDefaults(f)
	}
	if !cls.External && len(ms) > 0 {
		// A Java interface's getX() that a Kotlin property's accessor
		// implements is the property's, which code reads by its name:
		// a call getX() is unresolved, as in Kotlin.
		ms = slices.DeleteFunc(slices.Clone(ms), func(f *types.FunSym) bool {
			o := f.Owner
			return f.Abstract && o != nil && o.External && o.KotlinName == "" && o.Java == nil && kotlinAccessorImplements(cls, o, f)
		})
	}
	if len(ms) > 0 && (strings.HasPrefix(name, "get") || strings.HasPrefix(name, "is")) {
		// A Java class's method that overrides a Kotlin property's getter
		// is the property's too: x.getA() is unresolved, as in Kotlin, for
		// a Java class extending a Kotlin class with a val a. Not one that
		// overrides a Kotlin function as well, nor a setter's override,
		// which kotlinc resolves.
		ms = slices.DeleteFunc(slices.Clone(ms), func(f *types.FunSym) bool {
			o := f.Owner
			return !f.Static && o != nil && o.External && o.KotlinName == "" && !o.FromKotlin && isJavaClass(o) &&
				kotlinAccessorImplements(o, o, f) && !overridesKotlinFun(o, f)
		})
	}
	if len(ms) > 0 && slices.ContainsFunc(numberConversions, func(conv [2]string) bool { return conv[1] == name }) {
		// A Java method of Number, or of a subclass, with the Java name of
		// one of its conversions is that conversion to Kotlin: n.intValue()
		// is unresolved, n.toInt() not. So is one it overrides, from an
		// interface too.
		if number := c.u.ext.class("java/lang/Number"); number != nil && cls.IsSubclassOf(number) {
			ms = slices.DeleteFunc(slices.Clone(ms), func(f *types.FunSym) bool {
				o := f.Owner
				return len(f.Params) == 0 && !f.Static && o != nil && o.External && !o.FromKotlin
			})
		}
	}
	ms = c.notHidden(cls, name, ms)
	ms = c.intersectionDefaults(cls, ms)
	ms = c.functionNOverrides(cls, ms)
	ms = c.enhancedOverrides(cls, ms)
	ms = c.firstSuperParams(cls, ms)
	cache.methods.Store(k, ms)
	return ms
}

// firstSuperParams gives a Kotlin member that the program's class cls
// inherits the parameter types of a Java method of the same parameters
// that a supertype written before the one it comes through has, as K2's
// intersection override takes the first supertype's signature: of class
// X : Base, Derived(), where Derived overrides Java's Base.delete(String)
// or only declares a delete(s: String), x.delete(s) takes Base's String!
// and a String? (KT-50850). The parameters are the same as cls sees them,
// with the type arguments it gives the supertypes: those of a Base<T>'s
// delete(T) and a Derived's delete(s: String) in a class X : Base<String>,
// Derived(). Not of a Kotlin parameter of a function type with context
// parameters, which K2's intersection keeps whichever supertype is first
// (see contextTypedKotlin).
func (c *Checker) firstSuperParams(cls *types.ClassSym, ms []*types.FunSym) []*types.FunSym {
	if cls.External && !cls.FromKotlin {
		return ms
	}
	var out []*types.FunSym
	for i, f := range ms {
		o := f.Owner
		if f.Static || o == nil || o == cls || isJavaClass(o) || len(f.Params) == 0 {
			continue
		}
		var params []*types.VarSym
	supers:
		for _, st := range cls.Supers {
			if st.K != types.Class || st.C == o {
				break
			}
			if st.C.IsSubclassOf(o) {
				// f's supertype comes first: f is as that one has it.
				if st.C.External && !st.C.FromKotlin {
					break
				}
				for _, h := range c.javaMethods(st.C, f.Name) {
					if h != f && h.Owner == o && paramKey(h) == paramKey(f) {
						params = h.Params
					}
				}
				break
			}
			for _, g := range c.javaMethods(st.C, f.Name) {
				if g.Static || g.Owner == nil || !isJavaClass(g.Owner) {
					continue
				}
				if ps, ok := c.javaParams(cls, f, g); ok {
					params = ps
					break supers
				}
			}
		}
		if params == nil {
			continue
		}
		if out == nil {
			out = slices.Clone(ms)
		}
		fo := *f
		fo.Params = params
		out[i] = &fo
	}
	if out == nil {
		return ms
	}
	return out
}

// javaParams returns the parameters of Kotlin method f with the platform
// types of those of Java method g, and whether g's are the same as f's to
// class cls, which inherits both. They are nil if g's types are no
// different.
func (c *Checker) javaParams(cls *types.ClassSym, f, g *types.FunSym) ([]*types.VarSym, bool) {
	if len(g.Params) != len(f.Params) || len(g.TypeParams) != len(f.TypeParams) || g.Ext != f.Ext || len(f.Contexts) > 0 {
		return nil, false
	}
	fs, gs := c.memberSubst(cls.This(), f.Owner), c.memberSubst(cls.This(), g.Owner)
	if len(f.TypeParams) > 0 {
		// g's type parameters are f's by position, with the same bounds.
		gs = maps.Clone(gs)
		if gs == nil {
			gs = types.Subst{}
		}
		for j, p := range g.TypeParams {
			gs[p] = types.Arg{T: types.ParamType(f.TypeParams[j])}
		}
		for j, p := range g.TypeParams {
			if !c.sameType(fs.ApplyExact(f.TypeParams[j].Bound()), gs.ApplyExact(p.Bound())) {
				return nil, false
			}
		}
	}
	params := make([]*types.VarSym, len(f.Params))
	differ := false
	for j, p := range f.Params {
		q := g.Params[j].Type
		if p.Type != q && (p.Type.NonNull().Contexts() > 0 || !c.sameType(fs.ApplyExact(p.Type), gs.ApplyExact(invariantArray(q)))) {
			return nil, false
		}
		t := platformLike(p.Type, q)
		if t != p.Type {
			// An Int and Java's Integer aren't the same on the JVM.
			dp, ok := types.ParamDesc(p.Type)
			dt, tok := types.ParamDesc(t)
			if !ok || !tok || dp != dt {
				return nil, false
			}
			differ = true
		}
		v := *p
		v.Type = t
		params[j] = &v
	}
	if !differ {
		return nil, true
	}
	return params, true
}

// invariantArray returns Java's array type t, an Array<(out) String!>!,
// as the Array<String!>! it also is.
func invariantArray(t types.Type) types.Type {
	if !t.IsArray() || t.A.Len() != 1 || t.A.Get(0).V != types.Out {
		return t
	}
	t.A = types.MakeArgs([]types.Arg{{T: invariantArray(t.A.Get(0).T)}})
	return t
}

// platformLike returns Kotlin type t as the platform type that q, Java's
// for the same type, is, and so for its type arguments: List<T!>! for a
// List<T> and Java's List<String>, in terms of t's own type parameters.
func platformLike(t, q types.Type) types.Type {
	if t.K == types.Class && q.K == types.Class && t.A.Len() == q.A.Len() {
		r := q
		if t.A.Len() > 0 {
			args := make([]types.Arg, t.A.Len())
			for i := range args {
				args[i] = q.A.Get(i)
				if a := t.A.Get(i); a.V == types.Star {
					args[i] = a
				} else if args[i].V != types.Star {
					args[i].T = platformLike(a.T, args[i].T)
				}
			}
			r.A = types.MakeArgs(args)
		}
		return r
	}
	if q.P {
		return t.Platform()
	}
	return t
}

// enhancedOverrides replaces each Java method of ms with a parameter of a
// platform type that, in a Java method it overrides, an annotation makes
// non-null, with a copy whose parameter is non-null: as in Kotlin, an
// override inherits the nullability of its parameters, C's foo(F x) of
// A's foo(@NotNull T x), and of its result, nullable for B's bar() of
// A's @Nullable bar(), in a class whose JSR-305 default only warns too.
// So for a result of a platform type that a
// Kotlin member it overrides gives as not null (see kotlinNonNullRet),
// as K2 enhances it, with the read-only collection type of the members
// it overrides (see readOnlyRet): List<String>, not MutableList<String>,
// for a java.util.List.
func (c *Checker) enhancedOverrides(cls *types.ClassSym, ms []*types.FunSym) []*types.FunSym {
	var out []*types.FunSym
	for i, f := range ms {
		if f.Static || f.Owner == nil || f.Name == "<init>" {
			continue
		}
		var fo *types.FunSym
		if f.Ret.P && !f.MergedRet && (isJavaClass(f.Owner) || f.Platform && f.Owner.Java != nil) && kotlinNonNullRet(f) {
			cp := *f
			cp.Ret.P, cp.Ret.N = false, false
			if cp.Ret.K == types.Class && cp.Ret.C.ReadOnly != nil && readOnlyRet(f, cp.Ret.C.ReadOnly) {
				cp.Ret.C = cp.Ret.C.ReadOnly
			}
			fo = &cp
		}
		inheritRet := fo == nil && f.Ret.P && !f.MergedRet && f.Ret.K != types.Invalid
		// A Java collection result that no mutability annotation of its
		// own makes read-only or mutable takes a read-only one from the
		// methods it overrides, as K2 enhances it, at report level warn
		// for warnings.
		inheritMut := fo == nil && javaCollection(f.Ret) && (f.Ret.P || f.Ret.F) && f.WarnRetMut == types.WarnMutNone
		if !isJavaClass(f.Owner) || !inheritRet && !inheritMut && !slices.ContainsFunc(f.Params, func(p *types.VarSym) bool { return p.Type.P }) {
			if fo != nil {
				if out == nil {
					out = slices.Clone(ms)
				}
				out[i] = fo
			}
			continue
		}
		// The result's nullability, from the Java methods it overrides, as
		// K2 selects it for a covariant position: not-null if one of them
		// says so, else nullable if one does. Only an annotation's, not
		// null-marked code's default nor the JDK's predefined nullability,
		// which is only its own methods'.
		var retNotNull, retNullable, retReadOnly, retWarnReadOnly bool
		f.Owner.Supertypes(func(s *types.ClassSym) bool {
			if s == f.Owner || !isJavaClass(s) {
				return true
			}
			for _, g := range s.Methods[f.Name] {
				if g.Static || g.Private || len(g.Params) != len(f.Params) || jvmDesc(g) != jvmDesc(f) && !c.substOverrides(f, g) {
					continue
				}
				if r := g.Ret; inheritMut && r.K == types.Class && !jdkPackage(s.Name) {
					retReadOnly = retReadOnly || r.C == f.Ret.C.ReadOnly
					retWarnReadOnly = retWarnReadOnly || g.WarnRetMut == types.WarnReadOnly
				}
				if r := g.Ret; inheritRet && !r.P && r.K != types.Invalid && !g.MarkedRet && !jdkPackage(s.Name) {
					retNotNull = retNotNull || !types.MayBeNull(r)
					retNullable = retNullable || r.N
				}
				for j, p := range f.Params {
					if q := g.Params[j].Type; p.Type.P && !p.Merged && !q.P && !types.MayBeNull(q) && q.K != types.Invalid {
						if fo == nil {
							cp := *f
							cp.Params = slices.Clone(f.Params)
							fo = &cp
						}
						if fo.Params[j] == p {
							v := *p
							v.Type = p.Type.NonNull()
							fo.Params[j] = &v
						}
					}
				}
			}
			return true
		})
		// A Java collection result that isn't null stays a platform type,
		// as an annotated one does (see enhanceSignature).
		if retNotNull && !javaCollection(f.Ret) || !retNotNull && retNullable {
			if fo == nil {
				cp := *f
				fo = &cp
			}
			if retNotNull {
				fo.Ret = f.Ret.NonNull()
			} else {
				fo.Ret = nullableJava(f.Ret)
			}
		}
		if retReadOnly || retWarnReadOnly {
			if fo == nil {
				cp := *f
				fo = &cp
			}
			if retReadOnly {
				fo.Ret.C, fo.Ret.F = f.Ret.C.ReadOnly, false
			} else {
				fo.WarnRetMut = types.WarnReadOnly
			}
		}
		if fo == nil {
			continue
		}
		if out == nil {
			out = slices.Clone(ms)
		}
		out[i] = fo
	}
	if out == nil {
		return ms
	}
	return out
}

// kotlinNonNullRet reports whether Java method f overrides a Kotlin
// member whose result can't be null: a Kotlin class's, a built-in
// collection type's, or a built-in class's, as Any's toString(). K2
// takes the nullability of a Java method's result from what it
// overrides, so that StringBuilder().toString() and
// ArrayList<Int>().iterator() aren't null.
// f is a Java class's method, or the Java interface's member of a
// built-in collection type that doesn't declare it, MutableList's
// iterator() that MutableCollection does.
func kotlinNonNullRet(f *types.FunSym) bool {
	found := false
	f.Owner.Supertypes(func(s *types.ClassSym) bool {
		if s == f.Owner {
			return true
		}
		// The Java classes that are Kotlin built-in ones: Any's
		// toString(): String, CharSequence's subSequence(): CharSequence.
		switch s.Name {
		case "java/lang/Object":
			found = f.Name == "toString" && len(f.Params) == 0
			return !found
		case "java/lang/CharSequence":
			if f.Name == "subSequence" && len(f.Params) == 2 {
				found = true
				return false
			}
		}
		if isJavaClass(s) {
			return true
		}
		for _, g := range s.Methods[f.Name] {
			if !g.Static && !g.Private && !g.Platform && len(g.Params) == len(f.Params) && len(g.TypeParams) == len(f.TypeParams) &&
				g.Name == f.Name && jvmDesc(g) == jvmDesc(f) && definitelyNonNull(g.Ret) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// readOnlyRet reports whether the Kotlin members that Java method f
// overrides return read-only collection type ro, and none another type:
// List for a Kotlin interface's List result, not for ArrayList's
// iterator(), which overrides MutableCollection's.
func readOnlyRet(f *types.FunSym, ro *types.ClassSym) bool {
	found, other := false, false
	f.Owner.Supertypes(func(s *types.ClassSym) bool {
		if s == f.Owner || isJavaClass(s) {
			return true
		}
		for _, g := range s.Methods[f.Name] {
			if !g.Static && !g.Private && !g.Platform && len(g.Params) == len(f.Params) && jvmDesc(g) == jvmDesc(f) {
				if g.Ret.K == types.Class && g.Ret.C == ro {
					found = true
				} else {
					other = true
				}
			}
		}
		return true
	})
	return found && !other
}

// substOverrides reports whether Java method f overrides g, a method of
// a generic supertype, through the type arguments f's class gives it: B's
// bar(String x) of A's bar(T x), for a B that extends A<String>, whose
// descriptors differ.
func (c *Checker) substOverrides(f, g *types.FunSym) bool {
	if len(g.TypeParams) != 0 || len(f.TypeParams) != 0 || g.Owner == nil || len(g.Owner.TypeParams) == 0 {
		return false
	}
	gs := c.memberSubst(f.Owner.This(), g.Owner)
	if gs == nil {
		return false
	}
	for j, p := range f.Params {
		dp, ok := types.ParamDesc(p.Type)
		dq, qok := types.ParamDesc(gs.ApplyIn(g.Params[j].Type))
		if !ok || !qok || dp != dq {
			return false
		}
	}
	return true
}

// functionNOverrides adds to ms, for each Java method whose parameter is
// a kotlin.jvm.functions.FunctionN and which overrides a Kotlin function
// whose parameter there is a function type of more than 22 parameters,
// the JVM's FunctionN, a copy that takes the function type: as in
// Kotlin, both a lambda and a FunctionN are arguments.
func (c *Checker) functionNOverrides(cls *types.ClassSym, ms []*types.FunSym) []*types.FunSym {
	var out []*types.FunSym
	for _, f := range ms {
		if f.Static || f.Owner == nil || !isJavaClass(f.Owner) || !slices.ContainsFunc(f.Params, functionNParam) {
			continue
		}
		var g *types.FunSym
		cls.Supertypes(func(s *types.ClassSym) bool {
			if s == f.Owner || isJavaClass(s) || !f.Owner.IsSubclassOf(s) {
				return true
			}
			for _, h := range s.Methods[f.Name] {
				if !h.Static && len(h.Params) == len(f.Params) && jvmDesc(h) == jvmDesc(f) {
					g = h
					return false
				}
			}
			return true
		})
		if g == nil {
			continue
		}
		if out == nil {
			out = slices.Clone(ms)
		}
		fo := *f
		fo.Params = slices.Clone(f.Params)
		for j, p := range f.Params {
			if t := g.Params[j].Type; functionNParam(p) && t.IsFunc() && t.A.Len() > 22 {
				q := *p
				q.Type = g.Params[j].Type
				fo.Params[j] = &q
			}
		}
		out = append(out, &fo)
	}
	if out == nil {
		return ms
	}
	return out
}

func functionNParam(p *types.VarSym) bool {
	t := p.Type.NonNull()
	return t.K == types.Class && t.C != nil && t.C.Name == "kotlin/jvm/functions/FunctionN"
}

// notHidden adds to ms the methods of cls's supertypes that a method of
// ms, compiled by Kotlin, hides by its erasure without overriding them:
// their parameter types differ once the supertypes' type arguments are
// substituted. A class of one name from two modules has them, C's
// foo(G1<Int>?) and B's foo(G1<out Any?>?), for a C that extends another
// module's B, and so does a Kotlin class's function that overrides
// nothing (NOTHING_TO_OVERRIDE) of a Java superclass's method of its
// erasure, B<V>'s takeInv(Inv<V>) of A<V>'s takeInv(Inv<@NotNull V>).
// As in K2, a call is ambiguous, unless one is more specific in cls's
// scope (see scopeMostSpecific).
func (c *Checker) notHidden(cls *types.ClassSym, name string, ms []*types.FunSym) []*types.FunSym {
	var out []*types.FunSym
	for _, f := range ms {
		if f.Static || f.Owner == nil || !f.Owner.FromKotlin && f.Owner.External {
			continue
		}
		key := paramKey(f)
		cls.Supertypes(func(s *types.ClassSym) bool {
			if s == f.Owner || !hiddenSuper(f.Owner, s) || !f.Owner.IsSubclassOf(s) {
				return true
			}
			for _, g := range s.Methods[name] {
				if g.Static || g.Private || paramKey(g) != key || slices.Contains(ms, g) || slices.Contains(out, g) {
					continue
				}
				if c.notOverridden(f, g) {
					out = append(out, g)
				}
			}
			return true
		})
	}
	if out == nil {
		return ms
	}
	return append(slices.Clone(ms), out...)
}

// hidesNotOverrides reports whether one of methods f and g is of a class
// of the program that is a subclass of the other's Java class, and
// doesn't override the other (see notOverridden).
func (c *Checker) hidesNotOverrides(f, g *types.FunSym) bool {
	if f.Owner == nil || g.Owner == nil || f.Owner == g.Owner {
		return false
	}
	if g.Owner.IsSubclassOf(f.Owner) {
		f, g = g, f
	}
	return !f.Owner.External && isJavaClass(g.Owner) && f.Owner.IsSubclassOf(g.Owner) && c.notOverridden(f, g)
}

// hiddenSuper reports whether the methods of class s, a supertype of
// class sub, may have methods of sub's erasure that sub's don't override
// (see notOverridden): both are the class path's Kotlin classes, or sub
// is the program's and s a Java class.
func hiddenSuper(sub, s *types.ClassSym) bool {
	return sub.FromKotlin && s.FromKotlin || !sub.External && isJavaClass(s)
}

// notOverridden reports whether f, a method of a subclass of g's class,
// compiled by Kotlin, doesn't override g, compiled by Kotlin, or a Java
// method of a superclass of a class of the program, though it has g's erasure: its parameter types differ from
// g's, seen through f's class.
func (c *Checker) notOverridden(f, g *types.FunSym) bool {
	if f.Owner == nil || g.Owner == nil || !hiddenSuper(f.Owner, g.Owner) {
		return false
	}
	if f.Owner.FromKotlin {
		ensureFun(f)
		ensureFun(g)
	}
	// A function of the program declares its parameters' types: its
	// return type, which inferring may lead back to this call, isn't
	// needed.
	return !c.sameParams(f.Owner.This(), f, g)
}

// intersectionDefaults replaces each method of ms without default values
// that also implements, in cls, an interface's method with default values
// with a copy that takes them, as Kotlin's intersection override does: B's
// f of class B : A(), I, with A's f(x: String) and I's f(x: String = "1").
// Callers leave arguments out through the interface method's name$default
// method (see DefaultsOf), as kotlinc does.
func (c *Checker) intersectionDefaults(cls *types.ClassSym, ms []*types.FunSym) []*types.FunSym {
	var out []*types.FunSym
	for i, f := range ms {
		if f.Static || len(f.Params) == 0 || hasDefaults(f) {
			continue
		}
		var g *types.FunSym
		this := cls.This()
		cls.Supertypes(func(s *types.ClassSym) bool {
			if s == f.Owner || !s.Interface {
				return true
			}
			for _, h := range s.Methods[f.Name] {
				if !h.Static && !h.Private && hasDefaults(h) && c.sameParams(this, f, h) {
					g = h
					return false
				}
			}
			return true
		})
		if g == nil {
			continue
		}
		if out == nil {
			out = slices.Clone(ms)
		}
		fo := *f
		fo.Params = make([]*types.VarSym, len(f.Params))
		for j, p := range f.Params {
			q := *p
			q.Default = q.Default || g.Params[j].Default
			fo.Params[j] = &q
		}
		fo.DefaultsOf = g
		if g.DefaultsOf != nil {
			fo.DefaultsOf = g.DefaultsOf
		}
		if !f.Resolved && f.Infer != nil {
			// The result's type, when f's is inferred.
			fo.Infer = func() {
				ensureFun(f)
				fo.Ret, fo.Resolved = f.Ret, true
			}
		}
		out[i] = &fo
	}
	if out == nil {
		return ms
	}
	return out
}

// inheritExtDefaults gives a method of a class-path class that overrides a
// function with default values those values, as in Kotlin: an override's
// metadata declares none, and callers leave arguments out through the
// overridden function's name$default method, as for the program's
// overrides (see DefaultsOf).
func (c *Checker) inheritExtDefaults(f *types.FunSym) {
	if f.Decl != nil || f.Owner == nil || !f.Owner.External || f.Static || f.Name == "<init>" || len(f.Params) == 0 {
		return
	}
	defaults := &c.u.ext.ownerOf(f.Owner.Name).defaults
	if f.Owner.Source {
		defaults = &c.u.defaults
	}
	once, _ := defaults.LoadOrStore(f, new(sync.Once))
	once.(*sync.Once).Do(func() {
		if declaresDefaults(f) {
			return
		}
		for _, g := range c.overridden(f.Owner, f) {
			c.inheritExtDefaults(g)
			// A class-path function's, or one of the program's Kotlin
			// functions: a Java class's override of one.
			gd, src := g.Decl.(*syntax.FunDecl)
			if src && !funDeclaresDefaults(gd) && g.DefaultsOf != nil {
				g = g.DefaultsOf
				gd, src = g.Decl.(*syntax.FunDecl)
			}
			if g.Decl == nil && declaresDefaults(g) || src && funDeclaresDefaults(gd) && len(g.Params) == len(f.Params) {
				for i, p := range f.Params {
					p.Default = g.Params[i].Default
				}
				f.DefaultsOf = g
				return
			}
		}
	})
}

// declaresDefaults reports whether a class-path function declares
// default values, rather than inheriting them.
func declaresDefaults(f *types.FunSym) bool {
	if f.DefaultsOf != nil {
		return false
	}
	for _, p := range f.Params {
		if p.Default {
			return true
		}
	}
	return false
}

func javaMethods(cls *types.ClassSym, name string) []*types.FunSym {
	var out []*types.FunSym
	seen := map[string]bool{}
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s != cls && s.Name == "java/lang/Object" && !anyMember[name] && !(name == "clone" && cloneable(cls)) && !seesObject(cls) {
			// Kotlin types have Any's members, not Object's wait() or
			// clone(): a Kotlin Cloneable's.
			return true
		}
		if s != cls && s.Name == javaLangAnnotation && javaAnnotationHidden(cls) {
			// kotlin.Annotation, which has only Any's members: not
			// java.lang.annotation.Annotation's annotationType().
			return true
		}
		var own []string
		for _, f := range s.Methods[name] {
			params := paramKey(f)
			if seen[params] || javaRemoveAt(cls, f) || kotlinShaped(s, f) || irrelevantObjectImpl(cls, s, f) || contextTypedKotlin(cls, s, f, params) {
				continue
			}
			// The program's overloads in one class are distinct even when
			// their erasures are the same, as f(List<A>) and f(List<B>)
			// renamed by @JvmName, and so are a class file's whose JVM
			// names aren't their own. A class file's others are distinct
			// by descriptor, but for covariant return bridges.
			// So are two of a Java class's that differ only by their
			// result, which only broken code declares: a call is
			// ambiguous, as in K2.
			if f.Decl == nil && (f.JVMName == "" || f.JVMName == f.Name) && (f.Builtin != types.NotBuiltin || !isJavaClass(s)) {
				seen[params] = true
			} else {
				own = append(own, params)
			}
			out = append(out, f)
		}
		for _, p := range own {
			seen[p] = true
		}
		return true
	})
	return out
}

// contextTypedKotlin reports whether f, a method of Java class s, a
// supertype of cls, gives way to a member of a Kotlin supertype of cls
// that it overrides together with, of the same parameters, params, which
// takes a function type with context parameters: of interface I : J, K,
// K's foo(a: context(String) (String) -> String), not J's foo(Function2),
// whose lambdas are of the contextual type, as K2's intersection
// override's, whichever supertype is first.
func contextTypedKotlin(cls, s *types.ClassSym, f *types.FunSym, params string) bool {
	if s == cls || f.Static || !isJavaClass(s) {
		return false
	}
	found := false
	cls.Supertypes(func(t *types.ClassSym) bool {
		if t == cls || isJavaClass(t) || t.KotlinName != "" {
			return true
		}
		found = slices.ContainsFunc(t.Methods[f.Name], func(g *types.FunSym) bool {
			return !g.Static && paramKey(g) == params && slices.ContainsFunc(g.Params, func(p *types.VarSym) bool { return p.Type.NonNull().Contexts() > 0 })
		})
		return !found
	})
	return found
}

const javaLangAnnotation = "java/lang/annotation/Annotation"

// javaAnnotationHidden reports whether a cls that inherits from
// java.lang.annotation.Annotation sees it as kotlin.Annotation, which has
// only Any's members. It is that in the supertypes of an annotation
// class, Kotlin's or Java's, and of a Java class: as in kotlinc, a
// Retention's or a Java interface J extends Annotation's annotationType()
// is unresolved. A Kotlin class that names java.lang.annotation.Annotation
// as a supertype, with PLATFORM_CLASS_MAPPED_TO_KOTLIN, has its members,
// and so do its subtypes.
func javaAnnotationHidden(cls *types.ClassSym) bool {
	declared := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s.Name == javaLangAnnotation || isAnnotationClass(s) || isJavaClass(s) || s.KotlinName != "" {
			return true
		}
		declared = slices.ContainsFunc(s.Interfaces, func(i *types.ClassSym) bool { return i.Name == javaLangAnnotation })
		return !declared
	})
	return !declared
}

// seesObject reports whether Kotlin sees java.lang.Object's own members,
// wait() or finalize(), on cls: a program's class or interface that names
// java.lang.Object as a supertype, with PLATFORM_CLASS_MAPPED_TO_KOTLIN,
// has them, and so do its subtypes. Other types have only Any's.
func seesObject(cls *types.ClassSym) bool {
	if cls.External {
		return false
	}
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		found = !s.External && slices.ContainsFunc(s.Supers, func(t types.Type) bool { return t.K == types.Class && t.C.Name == "java/lang/Object" })
		return !found
	})
	return found
}

// cloneable reports whether cls implements java.lang.Cloneable.
func cloneable(cls *types.ClassSym) bool {
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		found = s.Name == "java/lang/Cloneable"
		return !found
	})
	return found
}

// declaredProtected replaces, among the methods ms of the class cls that
// variable x is smart-cast to, the protected members of cls the code
// can't call on a cls by Kotlin's rule with the members of x's declared
// class of the same parameters that it can call, as K2, which drops
// them, has the declared type's candidates too: b.foo(d, d) for b: B
// smart-cast to C, in B's code, is B's foo(Derived, Derived), not C's
// protected override of it.
func (c *Checker) declaredProtected(x syntax.Expr, cls *types.ClassSym, ms []*types.FunSym) []*types.FunSym {
	d := c.declaredClass(x, cls)
	if d == nil || d.External || cls.External || !cls.IsSubclassOf(d) || len(ms) == 0 {
		return ms
	}
	out, cloned := ms, false
	for _, f := range c.javaMethods(cls, ms[0].Name) {
		if !protectedFun(f) || f.Owner == d || d.IsSubclassOf(f.Owner) || c.strictProtectedVia(f.Owner, cls) {
			continue
		}
		if !cloned {
			out, cloned = slices.Clone(ms), true
		}
		out = slices.DeleteFunc(out, func(g *types.FunSym) bool { return g == f })
		key := paramKey(f)
		for _, g := range c.javaMethods(d, f.Name) {
			if paramKey(g) == key && c.funVisible(g) && (!protectedFun(g) || c.strictProtectedVia(g.Owner, d)) && !slices.Contains(out, g) {
				out = append(out, g)
			}
		}
	}
	return out
}

// irrelevantObjectImpl reports whether f, a method of a Java class s that
// isn't a collection (or map), taking an Object, is one that implements a
// collection's member taking an element (or a map's taking a key or a
// value) in cls, which is a collection through a subclass of s: AImpl's remove(Object) in class X : A(), for a
// Java class A extends AImpl implements List<String>. K2 sees the
// collection's remove(element: String), which a supertype has.
func irrelevantObjectImpl(cls, s *types.ClassSym, f *types.FunSym) bool {
	var iface string
	switch f.Name {
	case "remove", "contains", "indexOf", "lastIndexOf":
		iface = "java/util/Collection"
	case "containsKey", "containsValue":
		// So for a Map's: SomeMap's containsValue(Object) of a Java
		// interface MyMap, beside Map, is Map's containsValue(V).
		iface = "java/util/Map"
	default:
		return false
	}
	if s == cls || f.Static || !isJavaClass(s) || len(f.Params) != 1 || f.Params[0].Type.K != types.Any {
		return false
	}
	coll := func(k *types.ClassSym) bool {
		found := false
		k.Supertypes(func(t *types.ClassSym) bool {
			found = t.Name == iface
			return !found
		})
		return found
	}
	return !coll(s) && coll(cls)
}

// javaRemoveAt reports whether f, a method of class cls or of one of its
// superclasses, is a Java List's remove(int), which Kotlin, which sees
// every Java List as a MutableList, calls removeAt: remove(x) on a list of
// Ints removes the element x. So is a remove(int) that a Java List
// inherits from a class that isn't one, Java's or Kotlin's: of
// class A extends AImpl implements List<String>, AImpl's.
func javaRemoveAt(cls *types.ClassSym, f *types.FunSym) bool {
	if f.Name != "remove" || f.Owner == nil || f.Owner.KotlinName != "" || len(f.Params) != 1 || f.Params[0].Type.Flex() != types.IntType {
		return false
	}
	if f.Owner.External && !strings.HasPrefix(f.Desc, "(I)") {
		return false
	}
	list := listInterface(cls)
	if list == nil {
		return false
	}
	// A Kotlin class's remove(element: Int) of its own MutableList<Int>
	// is the element's.
	return f.Owner.External || !f.Owner.IsSubclassOf(list)
}

// kotlinShaped reports whether f, a method of Java class s, overrides a
// member of a Kotlin supertype of s with context parameters or a receiver,
// which its JVM method takes first: foo(String a, int b) of
// context(a: String) fun foo(b: Int), getBar(String a) of
// context(a: String) val bar. K2 sees the Kotlin member, which is called
// with its context arguments and receiver, not the Java method.
func kotlinShaped(s *types.ClassSym, f *types.FunSym) bool {
	if f.Static || !isJavaClass(s) {
		return false
	}
	fits := func(g *types.FunSym) bool {
		return g != nil && (len(g.Contexts) > 0 || g.Ext) && g.JVM() == f.Name && jvmArity(g) == len(f.Params)
	}
	found := false
	s.Supertypes(func(t *types.ClassSym) bool {
		if t == s || isJavaClass(t) || t.KotlinName != "" {
			return true
		}
		found = slices.ContainsFunc(t.Methods[f.Name], fits) || slices.ContainsFunc(t.ExtMethods[f.Name], fits)
		for _, p := range t.Props {
			found = found || len(p.Contexts) > 0 && types.GetterJVM(p) == f.Name && len(p.Contexts) == len(f.Params)
		}
		for _, gs := range t.ExtProps {
			found = found || slices.ContainsFunc(gs, fits)
		}
		return !found
	})
	return found
}

// listInterface returns the java.util.List class among cls's supertypes,
// or nil.
func listInterface(cls *types.ClassSym) *types.ClassSym {
	var l *types.ClassSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s.Name == "java/util/List" {
			l = s
		}
		return l == nil
	})
	return l
}

// javaStatics collects the static methods named name of cls and, for a
// Java class, of its Java superclasses, through Kotlin classes. A Kotlin
// class has its own only: KotlinSub.javaStatic() is unresolved.
func javaStatics(cls *types.ClassSym, name string) []*types.FunSym {
	var out []*types.FunSym
	hidden := map[string]bool{} // the parameters of a subclass's
	for s := cls; s != nil; s = s.Super {
		s.Ensure()
		if s != cls && (!isJavaClass(cls) || !isJavaClass(s)) {
			continue
		}
		// A subclass's static method hides its superclass's of the same
		// parameters: GoogleApiAvailability.getInstance(). Two of one
		// class both stay, and a call is ambiguous.
		var own []string
		for _, f := range s.Statics[name] {
			params, _, _ := strings.Cut(f.Desc, ")")
			if f.Desc != "" && hidden[params] {
				continue
			}
			own = append(own, params)
			out = append(out, f)
		}
		for _, p := range own {
			hidden[p] = true
		}
	}
	return out
}

func javaField(cls *types.ClassSym, name string) *types.VarSym {
	var f *types.VarSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		f = s.Fields[name]
		return f == nil
	})
	return f
}

func (c *Checker) isCharSequence(cls *types.ClassSym) bool {
	return c.isSubclassOf(cls, "java/lang/CharSequence")
}

// charSequenceGet returns Kotlin's CharSequence.get(index), which is
// charAt(index) on the JVM.
func (c *Checker) charSequenceGet() *types.FunSym {
	return &types.FunSym{Name: "get", JVMName: "charAt", Owner: c.u.ext.class(charSequence), Desc: "(I)C", Operator: true, Resolved: true,
		Params: []*types.VarSym{{Name: "index", Type: types.IntType, Kind: types.Param}}, Ret: types.CharType}
}

func (c *Checker) isSubclassOf(cls *types.ClassSym, name string) bool {
	d := c.u.ext.class(name)
	return d != nil && cls.IsSubclassOf(d)
}

// isSubclassOfJava is isSubclassOf, but also through the Java class
// itself of a class Kotlin sees as a built-in type, which code that
// names it so extends (see keptJavaClass): value class C :
// java.lang.Cloneable is Cloneable to K2, which judges by class id.
func (c *Checker) isSubclassOfJava(cls *types.ClassSym, name string) bool {
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		found = s.Name == name
		return !found
	})
	return found || c.isSubclassOf(cls, name)
}

// hasSize reports whether Kotlin sees size() of cls as the property size,
// as it does for collections and maps.
func (c *Checker) hasSize(cls *types.ClassSym) bool {
	return c.isSubclassOf(cls, "java/util/Collection") || c.isSubclassOf(cls, "java/util/Map")
}

// dedupe drops methods that a method earlier in the list overrides:
// those with the same parameter types once the receiver's type
// arguments are substituted, such as Comparable<BigInteger>.compareTo(T)
// after BigInteger.compareTo(BigInteger).
// skipFieldDesc returns d after its first field descriptor.
func skipFieldDesc(d string) string {
	i := 0
	for i < len(d) && d[i] == '[' {
		i++
	}
	if i < len(d) && d[i] == 'L' {
		if j := strings.IndexByte(d[i:], ';'); j >= 0 {
			return d[i+j+1:]
		}
	}
	if i < len(d) {
		return d[i+1:]
	}
	return d[i:]
}

func (c *Checker) dedupe(cands []callee) []callee {
	generic := func(cl callee) bool {
		if len(cl.tparams) > 0 {
			return true
		}
		for _, p := range cl.f.Params {
			if p.Type.HasParams() {
				return true
			}
		}
		return false
	}
	// A Java method whose boxed parameter an annotation makes non-null
	// takes the primitive, as Kotlin sees it: B.foo(@NotNull Integer)
	// overrides A.foo(int), both foo(Int) (KT-9182). So does a mapped
	// collection member, a Collection<String>'s contains(Object), a
	// contains(String!), which a Kotlin contains(String) overrides.
	// Not one whose number or other primitive parameter's descriptor
	// differs otherwise, as a Map<Integer, V>'s containsKey(Object), a
	// containsKey(Int!) to Kotlin, which a subclass's containsKey(int)
	// doesn't override.
	boxed := func(cl callee) bool {
		if cl.f.Desc == "" || cl.f.Owner == nil || !cl.f.Owner.External {
			return false
		}
		d, ok := types.ParamsDesc(cl.f.Params)
		if !ok || strings.HasPrefix(cl.f.Desc, d) {
			return false
		}
		rest := cl.f.Desc[1:]
		for _, p := range cl.f.Params {
			pd, ok := types.ParamDesc(p.Type)
			bd, bok := types.ParamDesc(p.Type.Nullable())
			switch {
			case ok && strings.HasPrefix(rest, pd):
				rest = rest[len(pd):]
			case bok && p.Type.IsPrimitive() && strings.HasPrefix(rest, bd):
				rest = rest[len(bd):]
			case !ok || types.IsPrimitiveKind(p.Type.K):
				return false // a primitive's, or a boxed one's
			default:
				rest = skipFieldDesc(rest)
			}
		}
		return true
	}
	any := false
	for _, cl := range cands {
		any = any || generic(cl) || boxed(cl)
	}
	if !any {
		return cands // erased descriptors already tell them apart
	}
	generic0 := generic
	generic = func(cl callee) bool { return generic0(cl) || boxed(cl) }
	out := cands[:0:0]
outer:
	for _, cl := range cands {
		for _, prev := range out {
			if len(prev.f.Params) != len(cl.f.Params) || len(prev.tparams) != len(cl.tparams) || !generic(prev) && !generic(cl) {
				continue
			}
			if prev.f.Owner != nil && prev.f.Owner == cl.f.Owner {
				// Overloads of one class, which neither overrides, as
				// Base<String>'s foo(x: T) and foo(y: String): named
				// arguments tell them apart.
				continue
			}
			if c.hidesNotOverrides(prev.f, cl.f) {
				// A subclass's function that overrides nothing of a Java
				// superclass's method of its erasure (see notHidden): both
				// are candidates, as in K2.
				continue
			}
			same := true
			for i, p := range cl.f.Params {
				if !c.sameType(prev.recv.ApplyIn(prev.f.Params[i].Type), cl.recv.ApplyIn(p.Type)) {
					same = false
					break
				}
			}
			if same {
				continue outer
			}
		}
		out = append(out, cl)
	}
	return out
}

// staticInvokes reports whether a static invoke operator of class cls
// may take x's arguments: a companion block's, or a Java class's static
// invoke method, which K2 calls when no constructor takes them, before
// the companion object's. With companion blocks off, it calls neither.
func (c *Checker) staticInvokes(cls *types.ClassSym, x *syntax.Call) bool {
	if !c.u.features.On(langfeat.CompanionBlocks) {
		return false
	}
	var ms []*types.FunSym
	for _, f := range javaStatics(cls, "invoke") {
		if f.CompanionBlock && f.Operator || isJavaClass(f.Owner) {
			ms = append(ms, f)
		}
	}
	for _, f := range c.companionExtsOf(cls, "invoke") {
		if f.Operator {
			ms = append(ms, f)
		}
	}
	return c.anyMayTake(ms, x)
}

// staticInvoke checks call x of class cls, at p, as the call of its
// static invoke operator, C.invoke(x).
func (c *Checker) staticInvoke(x *syntax.Call, cls *types.ClassSym, p syntax.Pos, want types.Type, sink *system) types.Type {
	if c.invokeClasses == nil {
		c.invokeClasses = map[*syntax.Call]*types.ClassSym{}
	}
	c.invokeClasses[x] = cls
	return c.staticInvoke1(x, cls, "invoke", p, want, sink)
}

// staticInvoke1 checks call x, at p, as the call of class cls's static
// function name, C.name(x): a static method, a companion block's member
// or a companion extension.
func (c *Checker) staticInvoke1(x *syntax.Call, cls *types.ClassSym, name string, p syntax.Pos, want types.Type, sink *system) types.Type {
	id := &syntax.Ident{Name: cls.DisplayName(), Implicit: true}
	id.P = p
	m := &syntax.Member{X: id, Name: name}
	m.P = p
	x.Fun = m
	return c.staticCall(x, m, cls, want, sink)
}

// companionInvoke checks call x of a class's name at p, whose Fun is its
// companion's invoke, as an operator call: an operator imported under
// the name invoke isn't one, as f1.B(b) for import f1.times as invoke.
func (c *Checker) companionInvoke(x *syntax.Call, p syntax.Pos, want types.Type, sink *system) types.Type {
	t := c.call(x, want, sink)
	if x.Sym != nil && renamedOperator(x.Sym, "invoke") {
		c.errorf(p, "OPERATOR_MODIFIER_REQUIRED", "'operator' modifier is required on 'invoke': operator '%s' is imported as 'invoke'", x.Sym.Name)
	}
	return t
}

// companionInvokes reports whether an invoke operator of object comp, a
// companion or another, a member or an extension, may take x's arguments.
func (c *Checker) companionInvokes(comp *types.ClassSym, x *syntax.Call) bool {
	if c.anyMayTake(c.javaMethods(comp, "invoke"), x) {
		return true
	}
	for _, cl := range c.extCalleesFor("invoke", types.ClassType(comp), x) {
		if cl.f.Operator && c.mayTake(cl.f, x) {
			return true
		}
	}
	return false
}

// companionMapsOnly reports whether an invoke operator member of
// companion comp takes as many arguments as call x has, with their names,
// and none of constructors ctors does: K2's invoke is then the more
// applicable candidate, whose errors it reports, C(null) of a C() and a
// Companion.invoke(x: Any). So is a generic invoke for a call with type
// arguments, whose number it reports: C<Int, Int>("") of a class C<T>()
// and a Companion's fun <T> invoke(name: String).
func (c *Checker) companionMapsOnly(comp *types.ClassSym, ctors []*types.FunSym, x *syntax.Call) bool {
	if len(ctors) == 0 {
		return false
	}
	maps := func(f *types.FunSym) bool { _, ok := mapArgs(f, x); return ok }
	return !slices.ContainsFunc(ctors, maps) && slices.ContainsFunc(c.javaMethods(comp, "invoke"), func(f *types.FunSym) bool {
		return f.Operator && (len(f.TypeParams) > 0) == (len(x.TypeArgs) > 0) && maps(f)
	})
}

// ctorBeatsFuns reports whether a constructor of cls that may take call x
// is more specific than each of the functions fs that may, as in Kotlin,
// where a class and functions of its name at one level of scope are
// candidates together: Foo("1") for a class Foo(str: String) and a fun
// Foo(string: String?) constructs a Foo.
func (c *Checker) ctorBeatsFuns(cls *types.ClassSym, fs []*types.FunSym, x *syntax.Call) bool {
	if cls != nil && cls.Fun && len(x.Args) == 1 && c.sam(cls) != nil {
		return c.samCtorBeatsFuns(cls, fs, x)
	}
	if cls == nil || !constructible(cls) || cls.Object || cls.Interface || cls.Entries != nil || cls.Array {
		return false
	}
	var fit []*types.FunSym
	for _, f := range fs {
		if c.mayTake(f, x) {
			fit = append(fit, f)
		}
	}
	if len(fit) == 0 {
		return false
	}
	ctors := cls.Ctors
	if !cls.External {
		ctors = c.visibleCtors(cls)
	}
	// A function marked @LowPriorityInOverloadResolution gives way to a
	// constructor that takes the arguments' types, as kotlinx-datetime's
	// fun LocalDate(year: Int, monthNumber: Int, dayOfMonth: Int) to
	// LocalDate's constructor(year: Int, month: Int, day: Int).
	var ts []types.Type
	takes := func(k *types.FunSym) bool {
		if ts == nil {
			ts = c.argTypes(x)
		}
		return c.takeTypes([]*types.FunSym{k}, x, ts)
	}
	for _, k := range ctors {
		if !c.mayTake(k, x) {
			continue
		}
		beats := func(g *types.FunSym) bool {
			return c.paramsMoreSpecific(k, g) && !c.paramsMoreSpecific(g, k) || g.LowPriority && !k.LowPriority && takes(k)
		}
		if !slices.ContainsFunc(fit, func(g *types.FunSym) bool { return !beats(g) }) {
			return true
		}
	}
	return false
}

// samCtorBeatsFuns reports whether the SAM constructor of fun interface
// cls, Foo { }, which takes the method's function type, is more specific
// for call x than each of the functions fs of its name that may take it:
// as in K2, where it is a function of the interface's level of scope,
// Foo(block: () -> T) beats fun <T> Foo(value: T).
func (c *Checker) samCtorBeatsFuns(cls *types.ClassSym, fs []*types.FunSym, x *syntax.Call) bool {
	_, ft := c.samTarget(cls.This())
	if ft.K == types.Invalid {
		return false
	}
	k := &types.FunSym{Name: cls.DisplayName(), Owner: cls, Ret: cls.This(), TypeParams: cls.TypeParams, Resolved: true,
		Params: []*types.VarSym{{Name: "function", Type: ft, Kind: types.Param}}}
	fit := false
	for _, g := range fs {
		if !c.mayTake(g, x) {
			continue
		}
		fit = true
		if !c.paramsMoreSpecific(k, g) || c.paramsMoreSpecific(g, k) {
			return false
		}
	}
	return fit
}

// starCtorTiesFuns reports whether a constructor of the program's class
// cls, star-imported as name, may take call x and none of the functions fs,
// also star-imported, that may is more specific: as K2's, a class and
// functions of its name at one level of scope are candidates together, an
// abstract class's constructor included (its call is an error too), so
// with import a.* and import b.*, Cls() for a.Cls and b.Cls() is
// ambiguous.
func (c *Checker) starCtorTiesFuns(name string, cls *types.ClassSym, fs []*types.FunSym, x *syntax.Call) bool {
	if cls == nil || cls.External || cls.Object || cls.Interface || cls.Entries != nil || cls.Array || cls.Local {
		return false
	}
	if _, ok := c.imports[name]; ok || c.pkg.Classes[name] != nil || len(c.userFuns[name]) > 0 {
		return false
	}
	var stars []*types.FunSym
	starCls := false
	for _, p := range c.userStars {
		if p == c.pkg || c.renamedAway(p.Name, name) {
			continue
		}
		stars = append(stars, nonExt(c.funsOf(p, name))...)
		starCls = starCls || p.Classes[name] == cls
	}
	if !starCls || slices.ContainsFunc(fs, func(f *types.FunSym) bool { return !slices.Contains(stars, f) }) {
		return false
	}
	var fit []*types.FunSym
	for _, f := range fs {
		if c.mayTake(f, x) {
			fit = append(fit, f)
		}
	}
	if len(fit) == 0 {
		return false
	}
	// By the arguments' types too, which mayTake doesn't check: with
	// fun Lexer(json: Json, source: String) and class Lexer(source:
	// String, config: Config), Lexer(json, text) calls the function.
	var ts []types.Type
	takes := func(f *types.FunSym) bool {
		if ts == nil {
			ts = c.argTypes(x)
		}
		return c.takeTypes([]*types.FunSym{f}, x, ts)
	}
	for _, k := range c.visibleCtors(cls) {
		if c.mayTake(k, x) && !slices.ContainsFunc(fit, func(g *types.FunSym) bool { return c.paramsMoreSpecific(g, k) && !c.paramsMoreSpecific(k, g) }) &&
			takes(k) && slices.ContainsFunc(fit, takes) {
			return true
		}
	}
	return false
}

// ctorsTake reports whether a constructor of cls may take call x.
func (c *Checker) ctorsTake(cls *types.ClassSym, x *syntax.Call) bool {
	if !constructible(cls) || cls.Object || cls.Interface || cls.Entries != nil || cls.Array {
		return false
	}
	if cls.External {
		return c.anyMayTake(cls.Ctors, x)
	}
	return c.anyMayTake(c.visibleCtors(cls), x)
}

// outerCompanion returns the companion object of the class cls is nested
// in, if any.
func outerCompanion(cls *types.ClassSym) *types.ClassSym {
	if cls.Outer == nil {
		return nil
	}
	return cls.Outer.Companion
}

// construct checks a constructor call of a user or Java class.
func (c *Checker) construct(x *syntax.Call, cls *types.ClassSym, p syntax.Pos, want types.Type, sink *system) types.Type {
	cls.Ensure()
	c.platformConstruct(x, cls, p)
	if cls.Array {
		return c.arrayConstruct(x, cls, want, sink)
	}
	if cls.Object && c.hiddenObject(cls) {
		// An object deprecated with level HIDDEN, which resolution
		// skips, as K2's: it can't be invoked.
		c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference: %s", cls.DisplayName())
		c.args(x, nil)
		return types.InvalidType
	}
	if cls.Object && c.companionInvokes(cls, x) {
		// An object's invoke operator: E.f() for an object f with
		// operator fun invoke() is E.f.invoke().
		m := &syntax.Member{X: objectIdent(cls, p), Name: "invoke"}
		m.P = p
		x.Fun = m
		return c.call(x, want, sink)
	}
	if comp := outerCompanion(cls); cls.Object && comp != nil && comp != cls {
		// Or a function of its name in the companion of the class it is
		// nested in: SourceLocation.NoLocation("") for an object
		// NoLocation and a companion's fun NoLocation(description).
		name := cls.DisplayName()
		name = name[strings.LastIndexByte(name, '.')+1:]
		if c.anyMayTake(c.accessible(comp, c.javaMethods(comp, name)), x) {
			m := &syntax.Member{X: objectIdent(comp, p), Name: name}
			m.P = p
			x.Fun = m
			return c.call(x, want, sink)
		}
	}
	if cls.Object && c.hasOperatorNamed(types.ClassType(cls), "invoke") {
		// One whose invoke operators don't take the arguments: K2 still
		// resolves the call as theirs, and reports why they don't.
		m := &syntax.Member{X: objectIdent(cls, p), Name: "invoke"}
		m.P = p
		x.Fun = m
		return c.call(x, want, sink)
	}
	if cls.Object {
		c.errorf(p, "UNRESOLVED_REFERENCE", "expression '%s' of type '%s' cannot be invoked as a function", cls.DisplayName(), cls.DisplayName())
		c.args(x, nil)
		return types.InvalidType
	}
	if cls.Entries != nil && !x.FromRef && c.staticInvokes(cls, x) {
		return c.staticInvoke(x, cls, p, want, sink) // E(x), of a companion block's invoke: no constructor is callable
	}
	if cls.Entries != nil && !cls.External {
		if !c.inside(cls) {
			// As K2, its constructors are private: only that, of ::E.
			c.errorf(p, "INVISIBLE_REFERENCE", "cannot access 'constructor': it is private in '%s'", cls.DisplayName())
		}
		if !x.FromRef || c.inside(cls) {
			c.errorf(p, "ENUM_CLASS_CONSTRUCTOR_CALL", "enum types cannot be instantiated")
		}
		c.args(x, nil)
		return types.InvalidType
	}
	if x.FromRef && isAnnotationClass(cls) {
		c.errorf(p, "CALLABLE_REFERENCE_TO_ANNOTATION_CONSTRUCTOR", "annotation class cannot be instantiated")
		c.args(x, nil)
		return types.InvalidType
	}
	if cls.KotlinAnnotation() {
		// The program's annotation class, or a Kotlin one of the class
		// path.
		return c.annotationConstruct(x, cls, p, want, sink)
	}
	if cls.External && cls.Java == nil && cls.Interface {
		if cls.Ensure(); cls.Retention != types.NoRetention {
			if c.annotDefault {
				return c.javaAnnotationDefault(x, cls, want, sink)
			}
			// J(x): a Java annotation's instance.
			return c.javaAnnotationConstruct(x, cls, p, want, sink)
		}
	}
	if _, explicit := x.Fun.(*syntax.Member); cls.Inner && x.Outer != nil && !explicit {
		// An implicit outer instance, which an earlier check of the call
		// found: this one records too that the lambdas around capture it.
		c.value(x.Outer, noWant)
	}
	if cls.Inner && x.Outer == nil {
		// Outer.Inner(), qualified by a class, takes no implicit outer
		// instance, even in Outer's code.
		_, qualified := x.Fun.(*syntax.Member)
		var outer syntax.Expr
		var ot types.Type
		if !qualified {
			outer, ot = c.implicitOuter(cls.Outer, p)
		}
		if outer == nil {
			if !qualified && c.cls == nil && c.staticCls != nil && !c.inStaticMember && c.staticCls.IsSubclassOf(cls.Outer) {
				// Inner() in the outer class's header, before its instance.
				c.errorf(p, "INSTANCE_ACCESS_BEFORE_SUPER_CALL", "cannot access '<this>' before the instance has been initialized")
			} else if id, ok := x.Fun.(*syntax.Ident); ok && x.FromRef {
				// ::Inner without an outer instance in scope: K2's
				// reference finds no constructor it can bind.
				c.errorf(x.RefNameP, "UNRESOLVED_REFERENCE", "unresolved reference: %s", id.Name)
			} else if !qualified && c.outerInaccessible(cls.Outer) {
				c.errorf(p, "INACCESSIBLE_OUTER_CLASS_RECEIVER", "outer class '%s' of non-inner class cannot be used as receiver", cls.Outer.DisplayName())
			} else if rt := c.innermostRecv(); !qualified && c.aliasCtors[x] != nil && rt.K != types.Invalid {
				// TA() of a typealias of an inner class, where no
				// implicit receiver is of its outer class: K2 resolves
				// the alias's constructor, inapplicable to the innermost.
				c.errorf(p, "UNRESOLVED_REFERENCE_WRONG_RECEIVER", "candidate 'constructor(): %s' is inapplicable because of a receiver type mismatch. Actual receiver type is '%s'.", cls.DisplayName(), rt)
			} else {
				c.errorf(p, "INNER_CLASS_CONSTRUCTOR_NO_RECEIVER", "constructor of inner class %s can be called only with receiver of containing class", cls.DisplayName())
			}
			c.args(x, nil)
			return errorNotNull // see reportedError
		}
		if a, t := c.aliasCtors[x], c.aliasInners[x]; a != nil && c.wrongAliasOuter(a.Name, p, innerOuter(t, cls), ot) {
			// GIntI() in Generic<T>'s code, for typealias GIntI =
			// Generic<Int>.Inner, needs a this that is a Generic<Int>;
			// the call is still of the alias's type, as in K2.
			c.args(x, nil)
			return t
		}
		return c.innerConstruct(x, cls, outer, ot, p, want, sink)
	}
	if cls.Fun && len(x.Args) == 1 && c.sam(cls) != nil {
		return c.samConstructor(x, cls, want, sink) // a fun interface of the program
	}
	if !cls.External {
		c.checkClassVisible(cls, p)
		ctors := c.visibleCtors(cls)
		if cls.Interface {
			// An interface has no constructor: I() calls its companion's
			// invoke operator.
			ctors = nil
		}
		// The invoke operators of a class, a typealias or a companion
		// deprecated with level HIDDEN are no candidates (KT-82456): the
		// call is of the constructors, which may be invisible.
		alias := c.aliasCtors[x]
		hidden := c.hiddenObject(cls) || hiddenAlias(alias)
		if !hidden && c.staticInvokes(cls, x) && !c.ctorsTakeArgs(ctors, x) {
			c.recordInvokeAlias(x, alias)
			return c.staticInvoke(x, cls, p, want, sink)
		}
		if comp := cls.Companion; cls.Interface && comp != nil && !hidden && c.hiddenObject(comp) {
			// An interface whose companion is hidden: its name is no
			// value, as K2's, and has no constructor.
			c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference: %s", simpleName(cls))
			c.args(x, nil)
			return types.InvalidType
		}
		if comp := cls.Companion; comp != nil && !hidden && !c.hiddenObject(comp) && (c.companionInvokes(comp, x) || c.companionMapsOnly(comp, ctors, x)) && !c.ctorsTakeArgs(ctors, x) {
			c.recordInvokeAlias(x, alias)
			// The companion's invoke operator, as kotlinc calls it when
			// no constructor it sees takes the arguments: A(x) is
			// A.Companion.invoke(x), a member or an extension, also for
			// an interface's.
			m := &syntax.Member{X: objectIdent(comp, p), Name: "invoke"}
			m.P = p
			x.Fun = m
			return c.companionInvoke(x, p, want, sink)
		}
		if cls.Sealed && !cls.Interface && !c.inside(cls) && (c.cls == nil || !c.cls.IsSubclassOf(cls)) {
			// As K2, whose sealed classes' constructors are protected
			// or private.
			c.errorf(p, "INVISIBLE_REFERENCE", "cannot access 'constructor': it is protected in '%s'", cls.DisplayName())
			c.args(x, nil)
			return types.InvalidType
		}
		if cls.Abstract {
			kind, name := "an abstract class", "CREATING_AN_INSTANCE_OF_ABSTRACT_CLASS"
			switch {
			case cls.Interface && x.FromRef:
				// ::A of an interface: as K2, there's no constructor
				// to refer to.
				c.errorf(p, "UNRESOLVED_REFERENCE", "unresolved reference: %s", cls.Name)
				c.args(x, nil)
				return types.InvalidType
			case cls.Interface:
				kind, name = "an interface", "INTERFACE_AS_FUNCTION"
			case cls.Sealed:
				// In the class's code or its subclasses', which see its
				// constructors.
				c.errorf(p, "SEALED_CLASS_CONSTRUCTOR_CALL", "sealed types cannot be instantiated")
				c.args(x, nil)
				return types.InvalidType
			}
			c.errorf(p, name, "cannot create an instance of %s: %s", kind, cls.DisplayName())
			c.args(x, nil)
			return types.InvalidType
		}
		// Its arguments may have a try: codegen evaluates them before
		// the object is created, as kotlinc does.
		x.Ctor = cls
		var cands []callee
		// A subclass sees the protected constructors, as in K2, to
		// report the one it calls outside a super call.
		prot := c.protectedCtors(cls, ctors)
		for _, f := range slices.Concat(ctors, prot) {
			cands = append(cands, callee{f: f, tparams: cls.TypeParams[:len(cls.TypeParams)-cls.OuterParams], recv: c.outerSubst})
		}
		switch {
		case len(cands) == 0 && len(userCtors(cls)) > 0:
			what := "private"
			if ctorVisibility(userCtors(cls)[0]) == syntax.Protected {
				what = "protected"
			}
			c.errorf(p, "INVISIBLE_REFERENCE", "cannot access 'constructor': it is %s in '%s'", what, cls.DisplayName())
			c.args(x, nil)
			return types.InvalidType
		case len(cands) == 0:
			c.errorf(p, "NONE_APPLICABLE", "cannot create an instance of %s", cls.DisplayName())
			c.args(x, nil)
			return types.InvalidType
		}
		if f := c.invisibleCtorTakes(cls, slices.Concat(ctors, prot), x); f != nil {
			// As in K2, which resolves to a constructor it can't see
			// rather than report the others' mismatches.
			c.errorf(p, "INVISIBLE_REFERENCE", "cannot access 'constructor': it is %s in '%s'", visibilityName(ctorVisibility(f)), cls.DisplayName())
			c.args(x, nil)
			return types.InvalidType
		}
		if cls.Local {
			defer c.localConstructed(cls)
		}
		return c.protectedNotSuper(x, prot, p, c.resolve(x, cands, want, sink))
	}
	if !c.usable(cls, p) {
		c.args(x, nil)
		if cls.PackagePrivate && !cls.Missing && len(cls.TypeParams) == 0 {
			// As K2's, the call of a package-private class's constructor
			// from another package is still of the class's type: the
			// property it initializes exposes it.
			return types.ClassType(cls)
		}
		return types.InvalidType
	}
	if len(x.Args) == 1 && c.sam(cls) != nil && (cls.Fun || cls.KotlinName == "") {
		return c.samConstructor(x, cls, want, sink)
	}
	var cands []callee
	var ctors, prot []*types.FunSym
	pkgPrivate := false // a package-private constructor of another package was left out
	if !cls.Abstract {
		all := cls.Ctors
		if c.file.SuppressInvisible || c.state.plugin {
			all = slices.Concat(all, cls.InternalCtors)
		}
		own := cls.TypeParams[:len(cls.TypeParams)-cls.OuterParams] // an inner class's outer ones are the receiver's
		if len(own) > 0 && c.outerSubst[own[0]].Raw {
			// Erased, on a raw outer (see innerConstruct), with the
			// type arguments written for them.
			own = nil
			for _, a := range x.TypeArgs {
				if a.Type != nil {
					c.resolveType(a.Type)
				}
			}
			x.TypeArgs = nil
		}
		// A protected constructor is also for code in the class's package,
		// as in Java.
		samePkg := c.javaPackage(cls)
		sub := !samePkg && c.seesProtected(cls)
		for _, f := range all {
			if f.PackagePrivate && !samePkg {
				// Package-private, as a Java source's Nameless() {}.
				pkgPrivate = true
				continue
			}
			if !f.Protected || samePkg {
				ctors = append(ctors, f)
				cands = append(cands, callee{f: f, tparams: append(own[:len(own):len(own)], f.TypeParams...), recv: c.outerSubst})
			} else if sub {
				prot = append(prot, f) // see protectedCtors
			}
		}
		for _, f := range prot {
			cands = append(cands, callee{f: f, tparams: append(own[:len(own):len(own)], f.TypeParams...), recv: c.outerSubst})
		}
	}
	if c.staticInvokes(cls, x) && !c.ctorsTakeArgs(ctors, x) {
		return c.staticInvoke(x, cls, p, want, sink) // J(s), of a Java static invoke(String)
	}
	if comp := cls.Companion; comp != nil && c.companionInvokes(comp, x) && !c.ctorsTakeArgs(ctors, x) {
		// A library's companion invoke operator: TypeVariableName("T").
		m := &syntax.Member{X: objectIdent(comp, p), Name: "invoke"}
		m.P = p
		x.Fun = m
		return c.companionInvoke(x, p, want, sink)
	}
	if len(cands) == 0 && c.javaSealedCtorCall(cls, p) {
		c.args(x, nil)
		return types.InvalidType
	}
	if len(cands) == 0 && pkgPrivate {
		c.errorf(p, "INVISIBLE_REFERENCE", "cannot access 'constructor': it is package-private in '%s'", cls.DisplayName())
		c.args(x, nil)
		return types.InvalidType
	}
	if len(cands) == 0 && len(prot) == 0 && !cls.Interface && !cls.Abstract && len(cls.InternalCtors) > 0 {
		// Only another module's internal constructors, UInt(): K2
		// resolves to them, and reports the arguments they don't take,
		// or else that it can't see them.
		var ic []callee
		for _, f := range cls.InternalCtors {
			ic = append(ic, callee{f: f, tparams: append(cls.TypeParams[:len(cls.TypeParams)-cls.OuterParams:len(cls.TypeParams)-cls.OuterParams], f.TypeParams...), recv: c.outerSubst})
		}
		n := len(c.errs)
		c.resolve(x, ic, want, sink)
		if len(c.errs) == n {
			c.errorf(p, "INVISIBLE_REFERENCE", "cannot access 'constructor': it is internal in '%s'", cls.DisplayName())
		}
		x.Ctor = nil
		return types.InvalidType
	}
	if len(cands) == 0 && len(prot) == 0 && !cls.Interface && !cls.Abstract && cls.PrivateCtors {
		// Only private constructors, System(): K2 resolves to them.
		c.errorf(p, "INVISIBLE_REFERENCE", "cannot access 'constructor': it is private in '%s'", cls.DisplayName())
		c.args(x, nil)
		return types.InvalidType
	}
	if len(cands) == 0 {
		if cls.Name == "kotlin/annotations/jvm/KotlinActual" {
			// Which the opt-in pass reports of a constructor call that
			// resolves.
			c.errorf(p, "KOTLIN_ACTUAL_ANNOTATION_HAS_NO_EFFECT_IN_KOTLIN", "'@KotlinActual' has no effect in Kotlin: it is meant for Java sources")
		}
		c.errorf(p, "INTERFACE_AS_FUNCTION", "cannot create an instance of %s", cls.DisplayName())
		c.args(x, nil)
		if cls.Interface && len(cls.TypeParams) == 0 {
			// As in K2, the value is still of the interface's type: its
			// members are checked, j.toString(s = "") of a J {}.
			return types.ClassType(cls)
		}
		return types.InvalidType
	}
	x.Ctor = cls
	return c.protectedNotSuper(x, prot, p, c.resolve(x, cands, want, sink))
}

// protectedCtors returns the protected constructors of one of the
// program's classes that visibleCtors leaves out of visible, if the code
// is in a subclass, which sees them.
func (c *Checker) protectedCtors(cls *types.ClassSym, visible []*types.FunSym) []*types.FunSym {
	var out []*types.FunSym
	for _, f := range userCtors(cls) {
		if ctorVisibility(f) == syntax.Protected && !slices.Contains(visible, f) {
			out = append(out, f)
		}
	}
	if len(out) == 0 || !c.seesProtected(cls) {
		return nil
	}
	return out
}

// invisibleCtorTakes returns the first constructor of one of the program's
// classes that the code can't call, of those but visible, that takes x's
// arguments, if none of visible does.
func (c *Checker) invisibleCtorTakes(cls *types.ClassSym, visible []*types.FunSym, x *syntax.Call) *types.FunSym {
	var hidden []*types.FunSym
	for _, f := range userCtors(cls) {
		if !slices.Contains(visible, f) {
			hidden = append(hidden, f)
		}
	}
	if len(hidden) == 0 || len(visible) == 0 || c.ctorsTakeArgs(visible, x) {
		return nil
	}
	for _, f := range hidden {
		if c.ctorsTakeArgs([]*types.FunSym{f}, x) {
			return f
		}
	}
	return nil
}

// protectedNotSuper reports a call that resolved to one of a class's
// protected constructors, prot, which only a subclass's super call may
// call (PROTECTED_CONSTRUCTOR_NOT_IN_SUPER_CALL), and returns t.
func (c *Checker) protectedNotSuper(x *syntax.Call, prot []*types.FunSym, p syntax.Pos, t types.Type) types.Type {
	if x.Sym != nil && slices.Contains(prot, x.Sym) {
		c.errorf(p, "PROTECTED_CONSTRUCTOR_NOT_IN_SUPER_CALL", "protected constructor '%s' cannot be called outside of a super constructor call", x.Ctor.DisplayName())
		return types.InvalidType
	}
	return t
}

// samConstructor checks Runnable { ... }: a lambda converted to a Java
// interface named explicitly, or Runnable(f), a function value converted
// as one passed for the interface is (see samValue).
func (c *Checker) samConstructor(x *syntax.Call, cls *types.ClassSym, want types.Type, sink *system) types.Type {
	x.SAM = true
	t := cls.This()
	f := &types.FunSym{Name: cls.DisplayName(), Owner: cls, Ret: t, Resolved: true,
		Params: []*types.VarSym{{Name: "function", Type: t, Kind: types.Param}}}
	if l, ok := x.Args[0].(*syntax.Lambda); ok && x.TypeArgs == nil && !l.Anon && isJavaClass(cls) && c.samRetParam(cls) {
		if c.javaSamLambdas == nil {
			c.javaSamLambdas = map[*syntax.Lambda]bool{}
		}
		c.javaSamLambdas[l] = true
	}
	rt := c.resolve(x, []callee{{f: f, tparams: cls.TypeParams}}, want, sink)
	if o, ok := x.Args[0].(*syntax.ObjectExpr); ok && o.Decl.SAM {
		return rt // a composable lambda's object: see composableSAM
	}
	if _, ok := x.Args[0].(*syntax.Lambda); !ok && rt.K != types.Invalid {
		// It takes the method's function type, not the interface.
		if ch, ok := x.Args[0].(*syntax.Checked); !ok || ch.SAM == nil {
			_, ft := c.samTarget(rt)
			c.errorf(x.Args[0].Pos(), "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", x.Args[0].Type(), ft)
			return types.InvalidType
		}
	}
	return rt
}

// samRetParam reports whether the method of fun interface cls returns
// one of cls's type parameters, T of Supplier's T get(), whose platform
// type K2 infers a SAM constructor's call with.
func (c *Checker) samRetParam(cls *types.ClassSym) bool {
	m := c.sam(cls)
	return m != nil && m.Ret.K == types.TypeParam && slices.Contains(cls.TypeParams, m.Ret.Param())
}

// resultAssignable checks, as assignable, that lambda x's result of type
// bt is of the type ret expected of it, reporting a mismatch at p as name.
// But where x is passed to the SAM constructor of a Java interface
// without explicit type arguments and bt differs from ret only in
// nullability, it is ARGUMENT_TYPE_MISMATCH, null's too: K2 infers the
// call with the method's flexible types, and its
// FirJavaSamConstructorNullabilityChecker reports the result, val s:
// Supplier<String> = Supplier { nullableString() }, as an argument of
// the interface's types.
func (c *Checker) resultAssignable(x *syntax.Lambda, bt, ret types.Type, p syntax.Pos, name string) {
	if name == "RETURN_TYPE_MISMATCH" && c.javaSamLambdas[x] && c.pclaSub == nil && !c.subtype(bt, ret) && c.subtype(bt.NonNull(), ret) {
		c.errorf(p, "ARGUMENT_TYPE_MISMATCH", "type mismatch: inferred type is %s but %s was expected", bt, ret)
		return
	}
	c.assignable(bt, ret, p, name)
}

// samCtorRef returns the constructor that ::KRunnable names, for fun
// interface cls: a function of the type of its method, whose call is
// KRunnable(function).
func (c *Checker) samCtorRef(cls *types.ClassSym) *types.FunSym {
	if !cls.Fun || c.sam(cls) == nil {
		return nil
	}
	t := cls.This()
	_, ft := c.samTarget(t)
	return &types.FunSym{Name: cls.DisplayName(), Owner: cls, Ret: t, Resolved: true, TypeParams: cls.TypeParams,
		Params: []*types.VarSym{{Name: "function", Type: ft, Kind: types.Param}}}
}

// staticCall checks a call such as Math.max(a, b).
func (c *Checker) staticCall(x *syntax.Call, fn *syntax.Member, cls *types.ClassSym, want types.Type, sink *system) types.Type {
	fn.Static = cls
	fn.T = types.ClassType(cls)
	if !c.usable(cls, fn.X.Pos()) {
		c.args(x, nil)
		return types.InvalidType
	}
	ms := javaStatics(cls, fn.Name)
	if cls.Java != nil && !c.namesJavaItself(fn.X, cls.Java) {
		// A built-in collection type, List, has none of its Java class's
		// static methods: List.of() is unresolved, java.util.List.of()
		// isn't.
		ms = slices.DeleteFunc(ms, func(f *types.FunSym) bool { return !f.CompanionBlock })
	}
	if exts := c.companionExtsOf(cls, fn.Name); len(exts) > 0 && (len(ms) == 0 || !c.blockStaticSeen(cls, fn.Name)) {
		// A companion extension of the class, which only its companion
		// block's members come before.
		return c.resolve(x, methodCallees(exts, nil), want, sink)
	}
	if len(ms) == 0 && (c.hasStatic(cls, fn.Name) || len(c.companionVarsOf(cls, fn.Name)) > 0) {
		// A static field's value, invoked: E.ENTRY(x) with an invoke
		// operator.
		fn.Static, fn.T = nil, types.Type{}
		return c.invokeValue(x, c.member(fn), want, sink)
	}
	if len(ms) == 0 {
		if cls.External && len(c.javaMethods(cls, fn.Name)) > 0 {
			c.errorf(fn.P, "UNRESOLVED_REFERENCE", "'%s' is not a static method of %s", fn.Name, cls.DisplayName())
		} else if h := hiddenMethod(cls, fn.Name, true); h != nil && !c.file.SuppressInvisible {
			// One of a Java source class the code can't see.
			c.hiddenMethodError(fn.P, h)
		} else if c.companionWrongRecv(fn.P, fn.Name, true) {
			// D.f(), for a companion extension of C.
		} else if c.u.features.On(langfeat.CompanionExtensions) && !cls.External && c.wrongReceiver(fn.P, fn.Name, false) {
			// C.f(), for an extension of C's instances.
		} else {
			c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
		}
		c.args(x, nil)
		return types.InvalidType
	}
	t := c.resolve(x, methodCallees(ms, nil), want, sink)
	c.blockFeatureUse(fn.P, x.Sym, nil)
	return t
}

// namesJavaItself reports whether qualifier x names java, the Java class
// of a built-in collection type, by its Java name: java.util.List, or
// List imported from java.util.
func (c *Checker) namesJavaItself(x syntax.Expr, java *types.ClassSym) bool {
	name := strings.ReplaceAll(java.Name, "/", ".")
	switch x := x.(type) {
	case *syntax.Member:
		return c.qualifiedName(x) == name
	case *syntax.Ident:
		if c.starQualifierDefault(x.Name) != nil {
			// Not by an ambiguous star import: the default import's.
			return false
		}
		pkg, simple := name[:strings.LastIndexByte(name, '.')], name[strings.LastIndexByte(name, '.')+1:]
		for _, imp := range c.file.Imports {
			switch {
			case imp.Star:
				if imp.Path == pkg && x.Name == simple {
					return true
				}
			case imp.Path == name:
				if imp.Alias == x.Name || imp.Alias == "" && x.Name == simple {
					return true
				}
			}
		}
	}
	return false
}

// javaCall checks a method call on a Java object.
func (c *Checker) javaCall(x *syntax.Call, fn *syntax.Member, rt types.Type, want types.Type, sink *system) types.Type {
	cls := c.classOf(rt)
	if cls != nil && (fn.Name == "toString" || fn.Name == "hashCode") && len(x.Args) == 0 && c.invisibleLibraryClass(cls) {
		// toString() and hashCode() of a class the code can't see, of a
		// library's internal class, are Any's, which it can, to K2 (not
		// equals, which K2 reports).
		return c.javaCall(x, fn, types.AnyType, want, sink)
	}
	if cls == nil || isMissingDep(cls) || !c.usable(cls, fn.P) {
		// A class that isn't there has no members, to K2 too.
		if cls == nil || isMissingDep(cls) {
			c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
		}
		c.args(x, nil)
		return types.InvalidType
	}
	if fn.Name == "length" && c.isCharSequence(cls) || fn.Name == "size" && c.hasSize(cls) {
		c.errorf(fn.P, "FUNCTION_EXPECTED", "expression '%s' of type Int cannot be invoked as a function", fn.Name)
		c.args(x, nil)
		return types.InvalidType
	}
	if m := javaAnnotationElement(cls, fn.Name); m != nil {
		// Kotlin sees a Java annotation's elements as properties.
		c.errorf(fn.P, "FUNCTION_EXPECTED", "expression '%s' of type %s cannot be invoked as a function", fn.Name, c.kclassOfJava(m.Ret))
		c.args(x, nil)
		return types.InvalidType
	}
	if hides := c.hidingExts(fn.Name, rt, x); len(hides) > 0 {
		return c.resolve(x, hides, want, sink)
	}
	ms := c.lowPriorityGivesWay(c.callableOn(c.accessible(cls, c.javaMethods(cls, fn.Name), c.declaredClass(fn.X, cls)), fn.X), fn.Name, rt, x)
	ms = c.declaredProtected(fn.X, cls, ms)
	// A member deprecated with level HIDDEN is no candidate, so an
	// extension of its name is called: Material3's
	// ExposedDropdownMenuBoxScope.ExposedDropdownMenu(expanded, ...) { }.
	ms = slices.DeleteFunc(slices.Clone(ms), func(f *types.FunSym) bool { return f.Hidden })
	if slices.ContainsFunc(x.Names, func(n string) bool { return n != "" }) {
		defer c.ambiguousNamedArgs(x, cls, rt)
		if c.namedRecv == nil {
			c.namedRecv = map[*syntax.Call]namedRecv{}
		}
		c.namedRecv[x] = namedRecv{cls, rt}
		ms = c.kotlinOverrideNames(cls, rt, ms)
	}
	if x.CL {
		// A collection literal calls an operator of of the companion,
		// which has one: the others are no candidates.
		ms = slices.DeleteFunc(slices.Clone(ms), func(f *types.FunSym) bool { return !f.Operator })
	}
	if x.Operator || c.conventionCall(x) {
		if x.Operator {
			ms = slices.DeleteFunc(slices.Clone(ms), varargNonOperator)
		}
		if slices.ContainsFunc(ms, func(f *types.FunSym) bool { return !f.Operator }) && slices.ContainsFunc(c.extCalleesFor(fn.Name, rt, x), func(cl callee) bool { return cl.f.Operator && c.mayTake(cl.f, x) }) {
			// A member without the operator modifier is inapplicable to
			// the convention, so an operator extension wins over it.
			ms = slices.DeleteFunc(slices.Clone(ms), func(f *types.FunSym) bool { return !f.Operator })
		}
	}
	if x.Infix && slices.ContainsFunc(ms, func(f *types.FunSym) bool { return !f.Infix }) && slices.ContainsFunc(c.extCalleesFor(fn.Name, rt, x), func(cl callee) bool { return cl.f.Infix && c.mayTake(cl.f, x) }) {
		// So does an infix one over a member that isn't infix: a minus b
		// for a member minus and an infix extension.
		ms = slices.DeleteFunc(slices.Clone(ms), func(f *types.FunSym) bool { return !f.Infix })
	}
	if len(ms) == 0 && fn.Name == "get" && c.isCharSequence(cls) {
		ms = []*types.FunSym{c.charSequenceGet()} // s[i]: charAt(i)
	}
	if len(ms) == 0 {
		if cands := c.extCalleesFor(fn.Name, rt, x); len(cands) > 0 {
			return c.resolve(x, cands, want, sink)
		}
		if hidden := c.javaMethods(cls, fn.Name); len(hidden) > 0 {
			// Only members the code can't see, or private members of
			// cls's supertypes, which it doesn't inherit.
			t := c.resolve(x, c.memberCallees(hidden, rt), want, sink)
			if f := x.Sym; f != nil && c.funVisible(f) {
				c.invisibleFun(fn.P, f)
			}
			return t
		}
		if c.wrongOuterAlias(fn.P, fn.Name, rt) {
			c.args(x, nil)
			return types.InvalidType
		}
		if h := hiddenMethod(cls, fn.Name, false); h != nil && !c.file.SuppressInvisible {
			// One of a Java source class the code can't see.
			c.hiddenMethodError(fn.P, h)
		} else if !c.unseenMember(fn.P, cls, "fun", fn.Name) {
			if c.propertyCalled(x, fn, rt, false) {
				return types.InvalidType
			}
			if k := c.classRef(fn.X); k != nil && !k.Object && c.companionWrongRecv(fn.P, fn.Name, true) {
				// D.f() on D's companion object, for a companion
				// extension of another class.
				c.args(x, nil)
				return types.InvalidType
			}
			if c.intersectionWrongRecv(fn.P, fn.Name, rt, false) || c.wrongReceiverOn(fn.P, fn.Name, rt, fn.X) {
				c.pclaWrongReceiver(x, fn.X, fn.P, fn.Name)
				c.args(x, nil)
				return c.wrongRecvRet
			}
			if c.propertyCalled(x, fn, rt, true) {
				return types.InvalidType
			}
			if fn.Name == "unaryMinus" && unsignedLiteral(fn.X) && c.u.ext.kotlin {
				// -1u: K2 types 1u as an integer literal type, which
				// takes the standard library's extensions unaryMinus of
				// BigInteger and BigDecimal as candidates, though their
				// receivers don't fit. Not -x of an x: UInt, nor -1uL.
				c.errorf(fn.P, "NONE_APPLICABLE", "none of the following candidates is applicable: the unaryMinus functions of BigInteger and BigDecimal don't take %s", rt)
				c.args(x, nil)
				return types.InvalidType
			}
			c.errorf(fn.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", fn.Name)
			c.indepArgs = true
		}
		c.args(x, nil)
		return types.InvalidType
	}
	if c.allPlatform(ms) {
		// The JDK's own collection members come after extensions:
		// xs.forEach { } is Iterable.forEach's, if the lambda fits.
		var fit []callee
		for _, cl := range c.extCallees(fn.Name, rt) {
			// Not getOrDefault(key, value), which the member hides.
			if c.mayTake(cl.f, x) && !c.objectForFunction(cl.f, x) && !platformDependentExt(cl.f) {
				fit = append(fit, cl)
			}
		}
		if len(fit) > 0 {
			return c.resolve(x, fit, want, sink)
		}
	}
	cands := c.memberCallees(ms, rt)
	// Members that don't apply give way to extensions, as in Kotlin:
	// Taggable's tag(type) to the extension tag<T>(), BigDecimal's
	// plus(MathContext) to the operator BigDecimal.plus(BigDecimal).
	exts := c.extCalleesFor(fn.Name, rt, x)
	if slices.ContainsFunc(exts, func(cl callee) bool { return platformDependentExt(cl.f) }) {
		// The member hides them, and the others don't take the arguments.
		exts = slices.DeleteFunc(exts, func(cl callee) bool {
			_, ok := mapArgs(cl.f, x)
			return !ok || platformDependentExt(cl.f) && slices.ContainsFunc(ms, func(f *types.FunSym) bool { return len(f.Params) == len(cl.f.Params) })
		})
	}
	if len(exts) > 0 {
		fit := false
		for _, f := range ms {
			fit = fit || c.mayTake(f, x)
		}
		if fit && hasLambda(x.Args) && !slices.ContainsFunc(cands, func(cl callee) bool { return c.lambdasFitMember(cl, x) }) {
			// Nor do members whose parameter, the class's type parameter
			// as the receiver gives it, takes no lambda: Fmt<Comps>'s
			// format(value: T) gives way to Fmt<Comps>.format(block) in
			// kotlinx-datetime's format.format { }.
			fit = false
		}
		if !fit || c.refsMissAll(cands, x) && !c.refsMissAll(exts, x) {
			return c.resolve(x, exts, want, sink)
		}
		if c.refResultMisses(ms, rt, x) && !c.refResultMisses(calleeFuns(exts), rt, x) {
			// Members whose results don't fit the expected type of a
			// callable reference that makes the call: B::foo for a
			// (B) -> String is fun B.foo(): String, not a member fun foo().
			return c.resolve(x, exts, want, sink)
		}
		if !hasLambda(x.Args) && len(c.stubs) == 0 && slices.ContainsFunc(ms, func(f *types.FunSym) bool { return len(f.TypeParams) > 0 }) {
			// Generic members that can't take the arguments once their
			// type variables are inferred give way to extensions that
			// can (see inferTakes), decided ahead: a call that is a
			// generic call's argument reports the errors of its
			// inference only with that call's, too late to try the
			// extensions after the members. o.foo(a, b) of a member
			// fun <T : A> foo(x: T, y: T) is fun <T> O.foo(x: T, y: T)'s
			// for a b that isn't an A.
			if ts := c.argTypes(x); !c.inferTakes(cands, x, ts) && c.inferTakes(exts, x, ts) {
				return c.resolve(x, exts, want, sink)
			}
		}
		if !x.Operator && hasLambda(x.Args) || len(c.stubs) > 0 {
			// The arguments' types, without the lambdas, decide: a
			// LazyListScope's items(list) { } is the extension's, not
			// the member items(count: Int) { }. So they do in a builder's
			// lambda, where the member's call, inferred with the
			// builder's variables, reports its errors only later:
			// addAll(arrayOf(1)) in buildList { } is the extension's.
			ts := c.argTypes(x)
			gs := make([]*types.FunSym, len(exts))
			for i, cl := range exts {
				gs[i] = cl.f
			}
			if !c.takeTypes(ms, x, ts) && c.takeTypes(gs, x, ts) {
				return c.resolve(x, exts, want, sink)
			}
		}
		if x.Operator || !hasLambda(x.Args) {
			// Resolving checks the arguments; lambdas are checked once.
			// A simple name among them is checked again for the other
			// group as it was: map[stringProp] that context-sensitive
			// resolution resolved against the member get's MyClass, where
			// it didn't fit, resolves for the extension get by its K's
			// bounds (notNullAssertion.kt).
			names := map[*syntax.Ident]syntax.Ident{}
			for _, a := range x.Args {
				if id, ok := a.(*syntax.Ident); ok {
					names[id] = *id
				}
			}
			restore := func() {
				for id, saved := range names {
					*id = saved
				}
			}
			n := len(c.errs)
			if t := c.resolve(x, cands, want, sink); len(c.errs) == n || x.Operator && inLambdaBodies(x, c.errs[n:]) {
				// An operator's lambda's body doesn't make the member
				// inapplicable, as in K2: {1} in setOf({1f}) is
				// Set.contains', the lambda's RETURN_TYPE_MISMATCH, not
				// the @OnlyInputTypes extension's
				// (pcla/specialCallsWithLambdas.kt). Its declared
				// parameters' types do: { x: String -> "" } in a
				// List<(Int) -> String>.
				return c.mapGet(x, fn, cls, t)
			}
			c.errs = c.errs[:n]
			restore()
			if t := c.resolve(x, exts, want, sink); len(c.errs) == n || slices.ContainsFunc(c.errs[n:], func(e *syntax.Error) bool { return !inapplicableErr[e.Name] }) {
				return t
			}
			// As K2's tower, where the extensions are inapplicable too, the
			// members, an earlier group, give the errors:
			// mc.addAll(listOf("")) of a MutableCollection<out CharSequence>
			// is the member's argument mismatch. Not where an extension
			// applies but for its errors after, as contains' of
			// @OnlyInputTypes.
			c.errs = c.errs[:n]
			restore()
			return c.mapGet(x, fn, cls, c.resolve(x, cands, want, sink))
		}
	}
	return c.mapGet(x, fn, cls, c.resolve(x, cands, want, sink))
}

// inLambdaBodies reports whether each of errs is in the body of one of
// call x's lambda arguments, after its parameters.
func inLambdaBodies(x *syntax.Call, errs []*syntax.Error) bool {
	for _, e := range errs {
		in := false
		for _, a := range x.Args {
			l, ok := a.(*syntax.Lambda)
			if !ok || l.Ref != nil || l.Body == nil || len(l.Body.Stmts) == 0 || l.Body.End == (syntax.Pos{}) {
				continue
			}
			start := syntax.StmtPos(l.Body.Stmts[0])
			if es, ok := l.Body.Stmts[0].(*syntax.ExprStmt); ok {
				start = syntax.StartPos(es.X)
			}
			if !e.Pos.Before(start) && e.Pos.Before(l.Body.End) {
				in = true
				break
			}
		}
		if !in {
			return false
		}
	}
	return true
}

// platformDependentExt reports whether f is one of the standard library's
// extensions marked @PlatformDependent, Map's getOrDefault(key, value) and
// MutableMap's remove(key, value): on the JVM, the member hides them.
func platformDependentExt(f *types.FunSym) bool {
	return f.Ext && strings.HasPrefix(f.Facade, "kotlin/collections/") && len(f.Params) == 2 && (f.Name == "remove" || f.Name == "getOrDefault")
}

// mapGet returns the type t of a call x of a member of cls, or t? for
// get(key) of a Java Map: Kotlin's Map.get returns V?, unless the Java
// class's get is annotated not to return null.
func (c *Checker) mapGet(x *syntax.Call, fn *syntax.Member, cls *types.ClassSym, t types.Type) types.Type {
	if fn.Name == "get" && len(x.Args) == 1 && t.K != types.Invalid && c.isSubclassOf(cls, "java/util/Map") && !(x.Sym != nil && c.u.ext.nonNullAnnotated(x.Sym.Annotations)) {
		return t.Nullable()
	}
	return t
}

// nonNullAnnotations are the annotations that, as kotlinc reads them,
// mark a Java method's result as never null.
var nonNullAnnotations = map[string]bool{
	"Landroidx/annotation/NonNull;":                        true,
	"Landroid/annotation/NonNull;":                         true,
	"Landroid/support/annotation/NonNull;":                 true,
	"Lcom/android/annotations/NonNull;":                    true,
	"Lorg/jetbrains/annotations/NotNull;":                  true,
	"Ljavax/annotation/Nonnull;":                           true,
	"Ledu/umd/cs/findbugs/annotations/NonNull;":            true,
	"Llombok/NonNull;":                                     true,
	"Lio/reactivex/annotations/NonNull;":                   true,
	"Lio/reactivex/rxjava3/annotations/NonNull;":           true,
	"Lorg/checkerframework/checker/nullness/qual/NonNull;": true,
	"Lorg/eclipse/jdt/annotation/NonNull;":                 true,
	"Lorg/jspecify/annotations/NonNull;":                   true,
}

// nonNullAnnotated reports whether annotations, a Java method's, mark its
// result as never null: jSpecify's only at its report level strict.
func (t *classTable) nonNullAnnotated(annotations []string) bool {
	return slices.ContainsFunc(annotations, func(a string) bool {
		return nonNullAnnotations[a] && (t.jspecifyStrict() || jspecifyWarn[a] == "")
	})
}

// allPlatform reports whether methods are all members that only the Java
// collection interfaces declare, or a Java class's overrides of them: as
// ArrayList.forEach(Consumer) overrides Iterable's.
func (c *Checker) allPlatform(ms []*types.FunSym) bool {
	if !c.u.ext.kotlin {
		return false
	}
	for _, f := range ms {
		if !(f.Platform || f.Owner != nil && f.Owner.External) || !c.u.ext.platform()[f.Name+f.Desc] {
			return false
		}
	}
	return true
}

// objectForFunction reports whether call x passes f an object that is no
// function where f takes a function: a Consumer for Iterable<T>.forEach's
// (T) -> Unit, in xs.forEach(Consumer { }) or xs.forEach(consumer).
func (c *Checker) objectForFunction(f *types.FunSym, x *syntax.Call) bool {
	amap, ok := mapArgs(f, x)
	if !ok {
		return false
	}
	cl := callee{f: f, amap: amap, names: x.Names}
	var ts []types.Type
	for i, a := range x.Args {
		if !cl.argType(i, x.Args).Flex().IsFunc() {
			continue
		}
		t := types.InvalidType
		if k, ok := a.(*syntax.Call); ok && len(k.Args) == 1 && len(k.TypeArgs) == 0 {
			// A SAM constructor: Consumer { }, or with its package.
			if _, isLambda := k.Args[0].(*syntax.Lambda); isLambda {
				var cls *types.ClassSym
				if id, ok := k.Fun.(*syntax.Ident); ok {
					cls = c.callClass(id.Name, k)
				} else if q := c.qualifiedName(k.Fun); q != "" {
					cls = c.u.ext.class(strings.ReplaceAll(q, ".", "/"))
				}
				if cls != nil {
					cls.Ensure()
				}
				if cls != nil && cls.Interface {
					t = types.ClassType(cls)
				}
			}
		} else if _, isLambda := a.(*syntax.Lambda); !isLambda {
			if ts == nil {
				ts = c.argTypes(x)
			}
			t = ts[i]
		}
		if t = t.Flex(); t.K == types.Class && !t.IsFunc() && !c.isSubclassOf(t.C, "kotlin/Function") {
			return true
		}
	}
	return false
}

// staticField checks an access such as Integer.MAX_VALUE.
func (c *Checker) staticField(x *syntax.Member, cls *types.ClassSym) types.Type {
	x.Static = cls
	if !c.usable(cls, x.X.Pos()) {
		return types.InvalidType
	}
	f := c.staticFieldOf(cls, x.Name)
	// A Java enum's own static field entries wins over its entries.
	if x.Name == "entries" && cls.Entries != nil && c.u.ext.kotlin && (f == nil || !cls.External || cls.FromKotlin) {
		return c.enumEntries(x, cls)
	}
	if vs := c.companionVarsOf(cls, x.Name); len(vs) > 0 && (f == nil || !f.CompanionBlock) {
		// A companion extension property of the class, which only its
		// companion block's properties come before.
		v := vs[0]
		ensureVar(v)
		x.Field = v
		return c.staticFieldRead(x, v)
	}
	if f == nil {
		if fs := staticFields(cls, x.Name); len(fs) > 0 && !c.file.SuppressInvisible {
			// One the code can't see, as kotlinc reports it.
			c.invisibleProp(x.P, fs[0])
			return fs[0].Type
		}
		if hiddenStatic(cls, x.Name) && !c.file.SuppressInvisible {
			c.errorf(x.P, "INVISIBLE_REFERENCE", "cannot access '%s': it is invisible in '%s'", x.Name, cls.DisplayName())
			return types.InvalidType
		}
		if c.assignTarget != x && x.Written && len(javaStatics(cls, x.Name)) > 0 {
			// Collections.emptyList: K2 resolves it as the call
			// Collections.emptyList(), whose errors it reports.
			return c.callWithoutArgs(x)
		}
		if !c.companionWrongRecv(x.P, x.Name, false) {
			c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
		}
		return types.InvalidType
	}
	if fs := c.visibleStaticFields(cls, x.Name); len(fs) > 1 {
		c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is a static field of both %s and %s", x.Name, fs[0].Owner.DisplayName(), fs[1].Owner.DisplayName())
	}
	if f.Ambiguous {
		c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s", x.Name)
	}
	x.Field = f
	c.blockFeatureUse(x.P, nil, f)
	if f.CompanionBlock {
		ensureVar(f) // its type, if omitted
		if f.FieldT != nil {
			return c.staticFieldRead(x, f)
		}
	}
	if c.stable(f) {
		// A final field of the program's Java sources, smart cast as in
		// K2 (see stable).
		return c.scope.narrowed(f)
	}
	return f.Type
}

// inferSyntheticGetter infers the return type of the program's override
// in cls of a Java getter, getName(), whose synthetic property is name:
// as in kotlinc, a call name() that the class's property being inferred
// gives way to tries that property's invoke first, so a getter that reads
// the property runs into the recursion (KT-57166).
func (c *Checker) inferSyntheticGetter(cls *types.ClassSym, name string) {
	if r, _ := utf8.DecodeRuneInString(name); !unicode.IsLower(r) {
		return
	}
	for _, f := range c.javaMethods(cls, types.GetterName(name)) {
		if f.Owner == cls && !f.Resolved && f.Infer != nil && len(f.Params) == 0 && c.javaAccessorIn(cls, f) && !overridesKotlinFun(cls, f) {
			ensureFun(f)
		}
	}
}

// javaProperty checks x.name on a Java object, which Kotlin maps to
// getName() (or isName() for names starting with "is") and setName(v).
func (c *Checker) javaProperty(x *syntax.Member, rt types.Type) (types.Type, bool) {
	return c.javaProperty1(x, rt, false)
}

// javaProperty1 is javaProperty, with the getters the code can't see too
// if all is set.
func (c *Checker) javaProperty1(x *syntax.Member, rt types.Type, all bool) (types.Type, bool) {
	cls := c.classOf(rt)
	if cls == nil {
		return types.InvalidType, false
	}
	if !c.usable(cls, x.P) {
		return types.InvalidType, true
	}
	var kp *types.KProp
	cls.Supertypes(func(s *types.ClassSym) bool {
		kp = s.KProps[x.Name]
		return kp == nil
	})
	if kp = c.kpropAlt(kp); kp != nil {
		x.Getter, x.Setter = kp.Getter, kp.Setter
		return c.memberSubst(rt, kp.Getter.Owner).Apply(kp.Getter.Ret), true
	}
	// Nor is a name that can't start a Java identifier, as `1` of get1().
	if r, _ := utf8.DecodeRuneInString(x.Name); !unicode.IsLetter(r) && r != '_' && r != '$' {
		return types.InvalidType, false
	}
	getterName := types.GetterName(x.Name)
	special, annotElem := false, false
	switch {
	case x.Name == "length" && c.isCharSequence(cls):
		getterName, special = "length", true // Kotlin's CharSequence.length property
	case x.Name == "size" && c.hasSize(cls):
		getterName, special = "size", true // Kotlin's Collection.size and Map.size
	case (x.Name == "name" || x.Name == "ordinal") && c.isSubclassOf(cls, "java/lang/Enum"):
		getterName, special = x.Name, true // Kotlin's Enum.name and Enum.ordinal
	case cls.External && cls.Retention != types.NoRetention:
		getterName, special = x.Name, true // a Java annotation's element: name()
		annotElem = true
	case recordComponent(cls, x.Name) && !slices.ContainsFunc(c.javaMethods(cls, getterName), func(f *types.FunSym) bool { return len(f.Params) == 0 }):
		// A Java record's component: x(), unless the record has a getX(),
		// which K2 reads as its property.
		getterName, special = x.Name, true
	}
	setterName := types.SetterName(x.Name)
	// Not those of an earlier check of x, an extension property's: a
	// member setTextColor isn't the setter of TextView.textColor.
	x.Getter, x.Setter = nil, nil
	if (getterName == "getFirst" || getterName == "getLast") && cls.KotlinName != "" {
		// JDK 21's List.getFirst() and getLast(), hidden in Kotlin's
		// List, aren't its properties: list.last is the program's or the
		// standard library's. Those of a Java class's or the program's
		// overrides of them are, deprecated (see
		// deprecatedOverrideOfHidden).
		return types.InvalidType, false
	}
	getter := func(name string) *types.FunSym {
		var g *types.FunSym
		ms := c.javaMethods(cls, name)
		if !all {
			ms = c.accessible(cls, ms)
		}
		for _, f := range ms {
			// Only Java methods are seen as properties, and the program's
			// overrides of them; not generic ones, nor an annotation's
			// elements, but by their own names (see annotElem).
			// isX() is the getter of isX whatever its result, as Rx's
			// Maybe.isEmpty(), a Single<Boolean>.
			if fd, ok := f.Decl.(*syntax.FunDecl); ok && !fd.Override && (name == "getFirst" || name == "getLast") {
				// A program's getFirst() without override doesn't
				// override JDK 21's, hidden in Kotlin's List, and isn't a
				// property's getter.
				continue
			}
			if c.javaAccessorIn(cls, f) && len(f.Params) == 0 && len(f.TypeParams) == 0 && !f.Unsupported && f.Ret.K != types.Unit &&
				!overridesKotlinFun(cls, f) && (special || f.Owner == nil || !isAnnotationClass(f.Owner)) {
				g = f
			}
		}
		return g
	}
	if special {
		x.Getter = getter(getterName)
	} else {
		// K2's getters of a property, getUrl() and getURL() of url, of
		// which two are ambiguous.
		var found []*types.FunSym
		for _, name := range javaGetterNames(x.Name) {
			if g := getter(name); g != nil {
				found = append(found, g)
			}
		}
		if len(found) > 1 {
			c.errorf(x.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is the property of %s() and %s()", x.Name, found[0].Name, found[1].Name)
			return types.InvalidType, true
		}
		if len(found) == 1 {
			// The setter of getX() or isX() is setX().
			x.Getter = found[0]
			if g := x.Getter.Name; strings.HasPrefix(g, "get") {
				setterName = "set" + g[3:]
			} else {
				setterName = "set" + g[2:]
			}
		}
	}
	if x.Getter == nil {
		return types.InvalidType, false
	}
	if g := x.Getter; g.InProgress && !g.Resolved {
		// The program's override whose return type is being inferred:
		// override fun getFoo() = foo.
		c.errorf(x.P, "TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM", "type checking has run into a recursive problem; specify the return type of '%s'", g.Name)
		return types.InvalidType, true
	}
	sub := c.memberSubst(rt, x.Getter.Owner)
	// A setter may return a value, which an assignment drops: Android's
	// Intent.setFlags returns the Intent. Its parameter is of the type of
	// the getter or of a getter that it overrides: EditText.getText()'s
	// Editable overrides TextView.getText()'s CharSequence, which
	// setText(CharSequence) takes.
	getters := []*types.FunSym{x.Getter}
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s != cls {
			for _, g := range c.javaMethods(s, x.Getter.Name) {
				if len(g.Params) == 0 {
					getters = append(getters, g)
				}
			}
		}
		return true
	})
	for _, f := range c.accessible(cls, c.javaMethods(cls, setterName)) {
		// Not of a vararg parameter, setSomething5(int... value), as K2
		// has it: the property is a val
		// (syntheticExtensions/javaProperties/FalseSetters.kt). It may be
		// a Kotlin function that overrides nothing: only the getter needs
		// to be a Java one's.
		if !f.Static && !f.Ext && !f.Suspend && len(f.Params) == 1 && !f.Params[0].Vararg && !f.Unsupported && len(f.TypeParams) == 0 && c.pairedSetter(cls, f, getters) {
			x.Setter = f
		}
	}
	if annotElem && x.Getter.Name == x.Name {
		return c.kclassOfJava(sub.Apply(x.Getter.Ret)), true // a Class element is a KClass
	}
	// A getter's T? or T! that is Unit is Unit?, which keeps its value.
	return c.unitResult(x.Getter.Ret, notRaw(sub).Apply(x.Getter.Ret)), true
}

// notRaw returns sub, a raw type's members' substitution among them,
// with its parameters still their erasures but the members' other
// generic types as declared, as K2 types a raw type's synthetic
// properties: generic.foo is the List<String> of getFoo(), whose call
// is a raw List.
func notRaw(sub types.Subst) types.Subst {
	raw := false
	for _, a := range sub {
		raw = raw || a.Raw
	}
	if !raw {
		return sub
	}
	out := make(types.Subst, len(sub))
	for p, a := range sub {
		a.Raw = false
		out[p] = a
	}
	return out
}

// javaDeclTargets are the targets kotlinc gives a Java annotation class
// with a @kotlin.annotation.Target but no @java.lang.annotation.Target,
// before adding the former's.
const javaDeclTargets = types.TargetClass | types.TargetAnnotationClass | types.TargetField | types.TargetLocalVariable |
	types.TargetValueParameter | types.TargetConstructor | types.TargetFunction | types.TargetGetter | types.TargetSetter |
	types.TargetExpression

// pairedSetter reports whether Java method f of cls is the setter of
// one of getters: of its type, or overriding a supertype's method that
// is, as JavaOverride.setFoo(@Nullable String) overrides
// JavaBase.setFoo(String) for a @NotNull getFoo().
func (c *Checker) pairedSetter(cls *types.ClassSym, f *types.FunSym, getters []*types.FunSym) bool {
	paired := func(f *types.FunSym) bool {
		return slices.ContainsFunc(getters, func(g *types.FunSym) bool { return sameJavaType(f, g) })
	}
	if paired(f) {
		return true
	}
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		if s != cls {
			for _, m := range c.javaMethods(s, f.Name) {
				if len(m.Params) == 1 && len(m.TypeParams) == 0 && m.Desc != "" && m.Desc == f.Desc && paired(m) {
					found = true
				}
			}
		}
		return !found
	})
	return found
}

// sameJavaType reports whether setter's parameter is of getter's type,
// in Java's terms when both are Java methods: their descriptors.
func sameJavaType(setter, getter *types.FunSym) bool {
	if p, r := setter.Params[0].Type, getter.Ret; !p.P && !r.P && p.N != r.N && !p.IsPrimitive() {
		// @Nullable String setFoo's for a @NotNull getFoo(), which
		// K2 doesn't pair (KT-56506).
		return false
	}
	if setter.Desc != "" && getter.Desc != "" && setter.Decl == nil && getter.Decl == nil {
		_, ret, _ := strings.Cut(getter.Desc, ")")
		return strings.HasPrefix(setter.Desc, "("+ret+")")
	}
	return setter.Params[0].Type.NonNull() == getter.Ret.NonNull()
}

// builtinParams has the names of the parameters of the constructors of
// the Java classes that are Kotlin's built-in classes, which Kotlin
// declares: Throwable(message = "x").
var builtinParams = map[string][]string{
	"java/lang/Throwable(Ljava/lang/String;)V":                      {"message"},
	"java/lang/Throwable(Ljava/lang/Throwable;)V":                   {"cause"},
	"java/lang/Throwable(Ljava/lang/String;Ljava/lang/Throwable;)V": {"message", "cause"},
}

// javaAccessor reports whether method f can be a Java property's getter
// or setter: a Java method, or a Kotlin override of one, as ChipButton's
// setEnabled(Boolean), which View.isEnabled's assignments call.
func (c *Checker) javaAccessor(f *types.FunSym) bool {
	if f.Owner.External {
		// Not a class-path Kotlin class's getX(), whose classes have
		// properties of their own, unless it overrides a Java method.
		if f.Owner.KProps == nil {
			return true
		}
		found := false
		f.Owner.Supertypes(func(s *types.ClassSym) bool {
			found = s != f.Owner && s.KProps == nil && s.Name != "java/lang/Object" &&
				slices.ContainsFunc(s.Methods[f.Name], func(g *types.FunSym) bool { return len(g.Params) == len(f.Params) })
			return !found
		})
		return found
	}
	if f.Decl == nil {
		return false
	}
	for _, g := range c.overridden(f.Owner, f) {
		if c.javaAccessor(g) {
			return true
		}
	}
	return false
}

// javaAccessorIn reports whether method f of class cls or a supertype
// can be a Java property's getter or setter in cls (see javaAccessor):
// also a Kotlin method that a Java supertype of cls declares too, as
// Kotlin class AK's getX() is in Java class B extends AK implements AJ,
// AJ declaring getX(), and in B's subclasses.
func (c *Checker) javaAccessorIn(cls *types.ClassSym, f *types.FunSym) bool {
	if c.javaAccessor(f) {
		return true
	}
	if f.Static {
		return false
	}
	found := false
	cls.Supertypes(func(s *types.ClassSym) bool {
		found = s.External && s.KotlinName == "" && s.Java == nil && s.KProps == nil && s.Name != "java/lang/Object" &&
			slices.ContainsFunc(s.Methods[f.Name], func(g *types.FunSym) bool { return !g.Static && len(g.Params) == len(f.Params) })
		return !found
	})
	return found
}

// overridesKotlinFun reports whether method f overrides functions of
// Kotlin classes only: as in K2 (KT-63067, KT-63076), a getter whose
// overridden declarations all go back to Kotlin functions, a Java getX()
// overriding a Kotlin fun getX() and a Kotlin override of that, is no
// property's getter. One that goes back to a Java method, also through
// a Kotlin override or beside a Kotlin function, is.
//
// The declarations are those of the classes of cls, the receiver's class,
// which may implement a Java interface beside a Kotlin superclass's
// function.
func overridesKotlinFun(cls *types.ClassSym, f *types.FunSym) bool {
	if f.Owner == nil || f.Static || cls == nil {
		return false
	}
	declares := func(s *types.ClassSym) bool {
		return slices.ContainsFunc(s.Methods[f.Name], func(g *types.FunSym) bool { return !g.Static && len(g.Params) == len(f.Params) })
	}
	var decls []*types.ClassSym
	cls.Supertypes(func(s *types.ClassSym) bool {
		if declares(s) {
			decls = append(decls, s)
		}
		return true
	})
	kotlinRoot, javaRoot := false, false
	for _, s := range decls {
		root := !slices.ContainsFunc(decls, func(t *types.ClassSym) bool { return t != s && s.IsSubclassOf(t) })
		if !root {
			continue
		}
		if (!s.External || s.FromKotlin || s.KProps != nil) && s.Java == nil {
			kotlinRoot = true
		} else {
			javaRoot = true
		}
	}
	return kotlinRoot && !javaRoot
}

// javaGetterNames returns the names of the Java methods that are getters
// of a property named p, as K2's possibleGetMethodNames: isX() of isX,
// getUrl() or getURL() of url, whose name, decapitalized back, is p.
// getURL() isn't uRL's, nor getКУ() кУ's: only ASCII letters change
// case.
func javaGetterNames(p string) []string {
	var names []string
	if startsWithIs(p) {
		names = append(names, p)
	}
	c1 := capitalizeASCII(p)
	names = append(names, "get"+c1)
	if c2 := capitalizeFirstWordASCII(p); c2 != c1 {
		names = append(names, "get"+c2)
	}
	return slices.DeleteFunc(names, func(n string) bool { return javaPropertyName(n) != p })
}

// javaPropertyName returns the name of the property whose getter is the
// method named m, as K2's propertyNameByGetMethodName, or "": url of
// getURL(), htmlFile of getHTMLFile(), isX of isX().
func javaPropertyName(m string) string {
	if strings.HasPrefix(m, "get") && len(m) > 3 && !isLowerASCII(m[3]) {
		return decapitalizeSmartASCII(m[3:])
	}
	if startsWithIs(m) {
		return m
	}
	return ""
}

// startsWithIs reports whether s is is followed by a character that
// isn't an ASCII lower-case letter: isEmpty, as JvmAbi's.
func startsWithIs(s string) bool {
	return len(s) > 2 && strings.HasPrefix(s, "is") && !isLowerASCII(s[2])
}

func isLowerASCII(b byte) bool { return 'a' <= b && b <= 'z' }
func isUpperASCII(b byte) bool { return 'A' <= b && b <= 'Z' }

func capitalizeASCII(s string) string {
	if s != "" && isLowerASCII(s[0]) {
		return string(s[0]-'a'+'A') + s[1:]
	}
	return s
}

// capitalizeFirstWordASCII upper-cases the ASCII letters of the first
// word of s, up to the first character after the first that isn't an
// ASCII lower-case letter: URL of url, HTMLFile of htmlFile.
func capitalizeFirstWordASCII(s string) string {
	i := 1
	for i < len(s) && isLowerASCII(s[i]) {
		i++
	}
	return upperASCII(s[:i]) + s[i:]
}

// decapitalizeSmartASCII lower-cases the ASCII letters of the first word
// of s, an acronym as a whole: url of URL, htmlFile of HTMLFile, as K2's
// decapitalizeSmartForCompiler(asciiOnly = true).
func decapitalizeSmartASCII(s string) string {
	if s == "" || !isUpperASCII(s[0]) {
		return s
	}
	if len(s) == 1 || !isUpperASCII(s[1]) {
		return string(s[0]-'A'+'a') + s[1:]
	}
	i := 0
	for i < len(s) && isUpperASCII(s[i]) {
		i++
	}
	if i == len(s) {
		return lowerASCII(s)
	}
	return lowerASCII(s[:i-1]) + s[i-1:]
}

func upperASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if isLowerASCII(c) {
			b[i] = c - 'a' + 'A'
		}
	}
	return string(b)
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if isUpperASCII(c) {
			b[i] = c - 'A' + 'a'
		}
	}
	return string(b)
}

// numberToCharDeprecation is that of kotlin.Number's toChar().
var numberToCharDeprecation = types.Deprecation{Level: "ERROR", Message: "Direct conversion to Char is deprecated. Use toInt().toChar() or Char constructor instead.\n" +
	"If you override toChar() function in your Number inheritor, it's recommended to gradually deprecate the overriding function and then remove it."}

// numberConversions are kotlin.Number's functions and the methods of
// java.lang.Number that they are.
var numberConversions = [][2]string{
	{"toByte", "byteValue"}, {"toShort", "shortValue"}, {"toInt", "intValue"},
	{"toLong", "longValue"}, {"toFloat", "floatValue"}, {"toDouble", "doubleValue"},
}

// arrayIterator returns the function that iterator() of an array of type
// t is, as kotlinc compiles it: ArrayIteratorKt.iterator(T[]) for an
// Array<T>, giving an Iterator<T>, and ArrayIteratorsKt.iterator(int[])
// and the others for primitive arrays, giving an IntIterator.
func (c *Checker) arrayIterator(t types.Type) *types.FunSym {
	f := &types.FunSym{Name: "iterator", Ext: true, Operator: true, Final: true, Resolved: true}
	if t.C == types.ArrayClass {
		it := c.u.ext.class("java/util/Iterator")
		if it == nil {
			return nil
		}
		tp := &types.TypeParamSym{Name: "T", Owner: f}
		pt := types.ParamType(tp)
		f.TypeParams = []*types.TypeParamSym{tp}
		f.Recv = types.GenericType(types.ArrayClass, []types.Arg{{V: types.Out, T: pt}})
		f.Ret = types.GenericType(it, []types.Arg{{T: pt}})
		f.Facade, f.Desc = "kotlin/jvm/internal/ArrayIteratorKt", "([Ljava/lang/Object;)Ljava/util/Iterator;"
		return f
	}
	name := "kotlin/collections/" + strings.TrimPrefix(t.C.KotlinName, "kotlin/")
	it := c.u.ext.class(strings.TrimSuffix(name, "Array") + "Iterator")
	if it == nil {
		return nil
	}
	f.Recv, f.Ret = types.ClassType(t.C), types.ClassType(it)
	f.Facade, f.Desc = "kotlin/jvm/internal/ArrayIteratorsKt", "("+t.C.Name+")L"+it.Name+";"
	return f
}

// classFileDeprecation is the deprecation a class file gives a class or member.
func classFileDeprecation(d *classfile.Deprecation) *types.Deprecation {
	if d == nil {
		return nil
	}
	return &types.Deprecation{Message: d.Message, Level: d.Level, Since: d.Since}
}

// fieldDeprecation returns field fd's deprecation at the table's API
// version.
func (t *classTable) fieldDeprecation(fd *classfile.Member) *types.Deprecation {
	d, _ := t.memberDeprecation(fd)
	return classFileDeprecation(d)
}

// apiVersion returns the API version the table's classes are read at.
func (t *classTable) apiVersion() string {
	if t.api == "" {
		return classfile.DefaultAPIVersion
	}
	return t.api
}

// memberDeprecation returns member m's deprecation, and whether it is
// hidden from calls, at the table's API version.
func (t *classTable) memberDeprecation(m *classfile.Member) (*classfile.Deprecation, bool) {
	return m.DeprecationAt(t.api)
}

// equivalentFun reports whether f and g are one top-level function: the
// same, or of the same package, name and signature, as one library's
// functions in two modules on the class path.
func equivalentFun(f, g *types.FunSym) bool {
	if f == g {
		return true
	}
	if f.Desc == "" || f.Desc != g.Desc || f.Name != g.Name || f.Facade == "" || g.Facade == "" || f.Ext != g.Ext {
		return false
	}
	pkg := func(facade string) string {
		i := strings.LastIndexByte(facade, '/')
		return facade[:max(i, 0)]
	}
	return pkg(f.Facade) == pkg(g.Facade)
}

// javaCycle reports a supertype that is a class of the program's Java
// sources in a cycle of its hierarchy, or that inherits from one:
// interface A extends A, which javac rejects. kotlinc runs out of stack generating code for its subclasses.
func (c *Checker) javaCycle(st *syntax.SuperType) {
	if st.Type == nil || st.T.K != types.Class || st.T.C == nil || !st.T.C.External || !c.u.ext.javaSource(st.T.C) {
		return
	}
	// It, or a Java class it inherits from.
	var cyclic *types.ClassSym
	st.T.C.Supertypes(func(s *types.ClassSym) bool {
		if s.External && c.u.ext.javaSource(s) && inherits(s, s, c.u.ext.javaSource, map[*types.ClassSym]bool{}) {
			cyclic = s
		}
		return cyclic == nil
	})
	if cyclic != nil {
		c.errorf(st.Type.P, "", "there's a cycle in the inheritance hierarchy of '%s'", cyclic.DisplayName())
	}
}

// javaBoundCycle reports a type of a class of the program's Java sources
// whose type parameters' bounds are a cycle, X extends Y, Y extends X,
// which javac rejects. kotlinc can't write its erasure to metadata.
func (c *Checker) javaBoundCycle(ref *syntax.TypeRef, t types.Type) {
	if t.K != types.Class || t.C == nil || !t.C.External || len(t.C.TypeParams) == 0 || !c.u.ext.javaSource(t.C) {
		return
	}
	for _, p := range t.C.TypeParams {
		if types.ParamCycle(p) {
			c.errorf(ref.P, "", "the upper bounds of the type parameters of '%s' are a cycle", t.C.DisplayName())
			return
		}
	}
}

// javaHidden reports whether the functions over, which a function of cls
// overrides, are all hidden by methods of Java classes cls inherits from
// that override them with other parameter types, as Base's foo(Box box),
// with a raw Box, does I<String>'s foo(Box<T>): the function overrides
// nothing, as in K2.
func javaHidden(cls *types.ClassSym, over []*types.FunSym) bool {
	for _, g := range over {
		hidden := false
		cls.Supertypes(func(s *types.ClassSym) bool {
			if s == cls || s == g.Owner || !isJavaClass(s) || !isJavaClass(g.Owner) || g.Owner.Name == charSequence || !s.IsSubclassOf(g.Owner) {
				return true
			}
			for _, m := range s.Methods[g.Name] {
				if !m.Static && !m.Private && len(m.Params) == len(g.Params) && !slices.Contains(over, m) && jvmDesc(m) == jvmDesc(g) {
					hidden = true
					return false
				}
			}
			return true
		})
		if !hidden {
			return false
		}
	}
	return len(over) > 0
}

// javaAnnotationElement returns the element name of Java annotation class
// cls, its abstract method without parameters, or nil.
func javaAnnotationElement(cls *types.ClassSym, name string) *types.FunSym {
	if cls.Ensure(); cls.Retention == types.NoRetention || !javaAnnotation(cls) {
		return nil
	}
	for _, f := range cls.Methods[name] {
		if f.Abstract && len(f.Params) == 0 && f.Owner == cls {
			return f
		}
	}
	return nil
}

// rootPos returns the position of the name a qualified name a.b.c starts
// with.
func rootPos(x syntax.Expr) syntax.Pos {
	for m, ok := x.(*syntax.Member); ok; m, ok = x.(*syntax.Member) {
		x = m.X
	}
	return x.Pos()
}

// hiddenMethod returns a method named name of class cls, or of a
// superclass of it, a Java source class, that Kotlin can't use (see
// types.JavaHidden), a static one if static; nil if there is none.
func hiddenMethod(cls *types.ClassSym, name string, static bool) *types.FunSym {
	for s := cls; s != nil; s = s.Super {
		if s.JavaHidden == nil {
			continue
		}
		if i := slices.IndexFunc(s.JavaHidden.Methods, func(f *types.FunSym) bool { return f.Static == static && f.Name == name }); i >= 0 {
			return s.JavaHidden.Methods[i]
		}
	}
	return nil
}

// hiddenMethodError reports the call at p of f, a method of a Java source
// class that Kotlin can't use (hiddenMethod), as K2 does: by its
// visibility in the class that declares it.
func (c *Checker) hiddenMethodError(p syntax.Pos, f *types.FunSym) {
	what := "private"
	if f.PackagePrivate || !f.Private {
		what = "package-private"
	}
	c.errorf(p, "INVISIBLE_REFERENCE", "cannot access '%s': it is %s in '%s'", f.Name, what, f.Owner.DisplayName())
}

// inapplicableErr are the names of the errors of a call none of whose
// candidates applies.
var inapplicableErr = map[string]bool{"NONE_APPLICABLE": true, "INAPPLICABLE_CANDIDATE": true, "ARGUMENT_TYPE_MISMATCH": true}

// unsignedLiteral reports whether x is an unsigned literal without the L
// suffix, 1u, whose type K2 infers from where it is used.
func unsignedLiteral(x syntax.Expr) bool {
	for {
		switch e := x.(type) {
		case *syntax.Checked:
			x = e.X
		case *syntax.IntLit:
			return e.Unsigned && !e.Long
		default:
			return false
		}
	}
}

// lambdasFitMember reports whether member callee cl may take call x's
// lambdas, its parameters' types substituted as its receiver gives
// them: format(value: T) of a Fmt<Comps> takes no { }.
// fixedByArgs returns the type that an argument of call x other than
// the i-th, of types ts, gives callee cl's type parameter tp through an
// invariant position of its parameter's type: String of Inv<T> for an
// Inv<String>. It reports false if none does, or the type isn't proper.
func (c *Checker) fixedByArgs(cl callee, x *syntax.Call, ts []types.Type, i int, tp *types.TypeParamSym) (types.Type, bool) {
	for j, b := range x.Args {
		if j == i || j >= len(ts) {
			continue
		}
		if _, ok := b.(*syntax.Lambda); ok {
			continue
		}
		pt, at := cl.argType(j, x.Args), ts[j]
		if pt.K != types.Class || pt.A == nil || at.K != types.Class || at.P {
			continue
		}
		sup, ok := c.asSuper(at.NonNull(), pt.C)
		if !ok {
			continue
		}
		if t, ok := typeAt(pt, sup, tp); ok && t != pt && t.K != types.Invalid && !t.HasParams() && !t.HasVars() && t.K != types.TypeParam {
			return t, true
		}
	}
	return types.Type{}, false
}

func (c *Checker) lambdasFitMember(cl callee, x *syntax.Call) bool {
	if !c.mayTake(cl.f, x) {
		return false
	}
	amap, ok := mapArgs(cl.f, x)
	if !ok {
		return false
	}
	cl.amap, cl.names = amap, x.Names
	var ts []types.Type
	for i, a := range x.Args {
		l, ok := a.(*syntax.Lambda)
		if !ok {
			continue
		}
		p := cl.argType(i, x.Args)
		if p.K == types.TypeParam && slices.Contains(cl.f.TypeParams, p.Param()) {
			// The member's own type parameter, which another argument
			// fixes through an invariant position to a type no lambda
			// is: mixedOverload(box: Inv<T>, value: T) of an
			// Inv<String> takes no { "hello" }, and K2 goes on to an
			// extension mixedOverload(box: Inv<T>, value: () -> T)
			// (CheckLambdaAgainstTypeVariableContradictionInResolution).
			if ts == nil {
				ts = c.argTypes(x)
			}
			if t, ok := c.fixedByArgs(cl, x, ts, i, p.Param()); ok && !c.lambdaFits(l, t) {
				return false
			}
			continue
		}
		if p.K != types.TypeParam || len(cl.recv) == 0 {
			continue
		}
		if q := cl.recv.Apply(p); q.K != types.TypeParam && q.K != types.TypeVar && !q.HasParams() && !c.lambdaFits(l, q) {
			return false
		}
	}
	return true
}

// classifierClass returns the class that k names, a typealias's expanded
// to, or nil.
func (c *Checker) classifierClass(k classifier) *types.ClassSym {
	if k.cls != nil {
		return k.cls
	}
	if k.alias != nil {
		return c.aliasClass(k.alias)
	}
	return nil
}

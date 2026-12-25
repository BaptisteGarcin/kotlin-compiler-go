package kmeta

import (
	"archive/zip"
	"bytes"
	"fmt"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/classpath"
)

func stdlib(t *testing.T) string {
	t.Helper()
	path, err := classpath.FindStdlib()
	if err != nil {
		t.Skip(err)
	}
	return path
}

// stdlibClasses parses every class file in the standard library.
func stdlibClasses(t *testing.T) map[string]*classfile.Info {
	t.Helper()
	r, err := zip.OpenReader(stdlib(t))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	classes := map[string]*classfile.Info{}
	for _, f := range r.File {
		if !strings.HasSuffix(f.Name, ".class") || strings.HasPrefix(f.Name, "META-INF/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		info, err := classfile.Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		classes[info.Name] = info
	}
	return classes
}

var local = regexp.MustCompile(`\$[0-9]`)

func hasMethod(info *classfile.Info, sig JVMSig) bool {
	return slices.ContainsFunc(info.Methods, func(m classfile.Member) bool {
		return m.Name == sig.Name && m.Desc == sig.Desc
	})
}

// TestStdlibSignatures decodes the metadata of every class in the standard
// library and checks that the JVM signature of each function, constructor
// and property accessor names a method of the class file.
func TestStdlibSignatures(t *testing.T) {
	classes := stdlibClasses(t)
	var nclasses, nfuncs, missing int
	check := func(info *classfile.Info, what string, sig JVMSig) {
		nfuncs++
		if !hasMethod(info, sig) {
			missing++
			if missing <= 20 {
				t.Errorf("%s: %s %s%s not found", info.Name, what, sig.Name, sig.Desc)
			}
		}
	}
	// Every type parameter a signature uses must be in scope.
	var unbound int
	var inner bool
	var walk func(where string, scope []*TypeParam, typ *Type)
	walk = func(where string, scope []*TypeParam, typ *Type) {
		if typ == nil {
			return
		}
		if typ.Class == "" && !slices.ContainsFunc(scope, func(p *TypeParam) bool { return p.ID == typ.Param }) {
			unbound++
			if unbound <= 5 {
				t.Errorf("%s: type parameter %d (%q) not in scope", where, typ.Param, typ.ParamName)
			}
		}
		for _, a := range typ.Args {
			walk(where, scope, a.Type)
		}
		walk(where, scope, typ.Upper)
	}
	checkScope := func(where string, outer, own []*TypeParam, ts ...*Type) {
		// Local and anonymous classes may use the type parameters of the
		// function that declares them, and inner classes those of the
		// outer class.
		if local.MatchString(where) || inner {
			return
		}
		scope := append(slices.Clip(outer), own...)
		for _, typ := range ts {
			walk(where, scope, typ)
		}
		for _, p := range own {
			for _, b := range p.Bounds {
				walk(where, scope, b)
			}
		}
	}
	checkProp := func(info *classfile.Info, p *Property) {
		if p.Getter != nil {
			check(info, "getter", *p.Getter)
		}
		if p.Setter != nil {
			check(info, "setter", *p.Setter)
		}
	}
	for _, info := range classes {
		m := info.Kotlin
		if m == nil {
			continue
		}
		switch m.K {
		case KindClassFile:
			c, err := ReadClass(m)
			if err != nil {
				t.Fatalf("%s: %v", info.Name, err)
			}
			nclasses++
			// Anonymous objects copied from inline functions keep the
			// original's metadata.
			if want := strings.ReplaceAll(c.Name, ".", "$"); want != info.Name && !strings.Contains(info.Name, "$$inlined") {
				t.Errorf("%s: metadata names class %s", info.Name, c.Name)
			}
			inner = c.IsInner()
			checkScope(c.Name, nil, c.TypeParams, c.Supers...)
			for _, f := range c.Funcs {
				check(info, "function", f.JVM)
				checkScope(c.Name+"."+f.Name, c.TypeParams, f.TypeParams, append(paramTypes(f.Params), f.Recv, f.Ret)...)
			}
			// Annotation classes have constructors only in Kotlin.
			for _, k := range c.Ctors {
				if c.Kind() != KindAnnotation {
					check(info, "constructor", k.JVM)
				}
			}
			for _, k := range c.Ctors {
				checkScope(c.Name+".<init>", c.TypeParams, nil, paramTypes(k.Params)...)
			}
			for _, p := range c.Props {
				checkProp(info, p)
				checkScope(c.Name+"."+p.Name, c.TypeParams, p.TypeParams, p.Recv, p.Type)
			}
		case KindFileFacade, KindMultiFilePart:
			inner = false
			p, err := ReadPackage(m)
			if err != nil {
				t.Fatalf("%s: %v", info.Name, err)
			}
			nclasses++
			funcs, props, _ := p.Names()
			for _, name := range funcs {
				fs, err := p.Functions(name)
				if err != nil {
					t.Fatalf("%s.%s: %v", info.Name, name, err)
				}
				for _, f := range fs {
					check(info, "function", f.JVM)
					checkScope(info.Name+"."+f.Name, nil, f.TypeParams, append(paramTypes(f.Params), f.Recv, f.Ret)...)
				}
			}
			for _, name := range props {
				ps, err := p.Properties(name)
				if err != nil {
					t.Fatalf("%s.%s: %v", info.Name, name, err)
				}
				for _, p := range ps {
					checkProp(info, p)
					checkScope(info.Name+"."+p.Name, nil, p.TypeParams, p.Recv, p.Type)
				}
			}
		}
	}
	t.Logf("%d classes, %d members, %d not found, %d unbound type parameters", nclasses, nfuncs, missing, unbound)
	if nclasses < 500 {
		t.Errorf("decoded %d classes, want at least 500", nclasses)
	}
}

func openStdlib(t *testing.T) *classpath.Path {
	t.Helper()
	p, err := classpath.Open("", []string{stdlib(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p
}

func loadPackage(t *testing.T, cp *classpath.Path, class string) *Package {
	t.Helper()
	info, err := cp.Load(class)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ReadPackage(info.Kotlin)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFunctions(t *testing.T) {
	cp := openStdlib(t)

	console := loadPackage(t, cp, "kotlin/io/ConsoleKt")
	fs, err := console.Functions("println")
	if err != nil {
		t.Fatal(err)
	}
	var descs []string
	for _, f := range fs {
		descs = append(descs, f.JVM.Desc)
	}
	if !slices.Contains(descs, "(Ljava/lang/Object;)V") || !slices.Contains(descs, "(I)V") || !slices.Contains(descs, "()V") {
		t.Errorf("println overloads: %v", descs)
	}

	part := loadPackage(t, cp, "kotlin/collections/CollectionsKt___CollectionsKt")
	fs, err = part.Functions("map")
	if err != nil {
		t.Fatal(err)
	}
	var m *Function
	for _, f := range fs {
		if f.Recv != nil && f.Recv.Class == "kotlin/collections/Iterable" {
			m = f
		}
	}
	if m == nil {
		t.Fatal("Iterable<T>.map not found")
	}
	if !m.IsInline() || len(m.TypeParams) != 2 || len(m.Params) != 1 {
		t.Errorf("map: inline %v, %d type params, %d params", m.IsInline(), len(m.TypeParams), len(m.Params))
	}
	tp := m.TypeParams[0]
	if m.Recv.Args[0].Type.Param != tp.ID || tp.Name != "T" {
		t.Errorf("map's receiver is not Iterable<T>: %+v", m.Recv.Args[0].Type)
	}
	if fn := m.Params[0].Type; fn.Class != "kotlin/Function1" || len(fn.Args) != 2 || fn.Args[0].Proj != Inv || fn.ExtFunc {
		t.Errorf("map's parameter: %+v", fn)
	}

	// apply's block is a function type with a receiver: T.() -> Unit.
	fs, err = loadPackage(t, cp, "kotlin/StandardKt__StandardKt").Functions("apply")
	if err != nil || len(fs) != 1 {
		t.Fatalf("apply: %v, %d functions", err, len(fs))
	}
	if fn := fs[0].Params[0].Type; fn.Class != "kotlin/Function1" || !fn.ExtFunc {
		t.Errorf("apply's parameter: %+v", fn)
	}
	if m.Ret.Class != "kotlin/collections/List" || m.Ret.Nullable {
		t.Errorf("map returns %+v", m.Ret)
	}
	if m.JVM != (JVMSig{"map", "(Ljava/lang/Iterable;Lkotlin/jvm/functions/Function1;)Ljava/util/List;"}) {
		t.Errorf("map's JVM signature: %v", m.JVM)
	}

	fs, err = part.Functions("joinToString")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		if f.Params[0].Name != "separator" || f.Params[0].Flags&ParamDeclaresDefault == 0 {
			t.Errorf("joinToString's separator: %+v", f.Params[0])
		}
	}

	fs, err = loadPackage(t, cp, "kotlin/collections/CollectionsKt__CollectionsKt").Functions("listOf")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(fs, func(f *Function) bool {
		return len(f.Params) == 1 && f.Params[0].Vararg != nil && f.Params[0].Type.Class == "kotlin/Array"
	}) {
		t.Error("listOf(vararg elements: T) not found")
	}
}

func TestModule(t *testing.T) {
	cp := openStdlib(t)
	data, err := cp.Resource("META-INF/kotlin-stdlib.kotlin_module")
	if err != nil {
		t.Fatal(err)
	}
	m, err := ReadModule(data)
	if err != nil {
		t.Fatal(err)
	}
	parts := m.Packages["kotlin.collections"]
	if !slices.Contains(parts, Part{"kotlin/collections/CollectionsKt___CollectionsKt", "kotlin/collections/CollectionsKt"}) {
		t.Errorf("kotlin.collections parts: %v", parts)
	}
	if !slices.Contains(m.Packages["kotlin.io"], Part{"kotlin/io/ConsoleKt", ""}) {
		t.Errorf("kotlin.io parts: %v", m.Packages["kotlin.io"])
	}
	for pkg, parts := range m.Packages {
		for _, p := range parts {
			if !cp.Has(p.Class) || p.Facade != "" && !cp.Has(p.Facade) {
				t.Errorf("%s: part %v not on the class path", pkg, p)
			}
		}
	}

	// kotlin.collections.ArrayList is a typealias in a file facade.
	var found bool
	for _, p := range parts {
		info, err := cp.Load(p.Class)
		if err != nil {
			t.Fatal(err)
		}
		pkg, err := ReadPackage(info.Kotlin)
		if err != nil {
			t.Fatal(err)
		}
		as, err := pkg.TypeAliases("ArrayList")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range as {
			found = a.Expanded.Class == "java/util/ArrayList" && len(a.TypeParams) == 1
		}
	}
	if !found {
		t.Error("typealias ArrayList<E> = java.util.ArrayList<E> not found")
	}
}

func TestWriteModule(t *testing.T) {
	data := WriteModule(map[string][]ModulePart{"a.b": {{Name: "FKt"}, {Name: "EKt"}, {Name: "G__HKt", Facade: "G"}}, "": {{Name: "MainKt"}}}, nil, langfeat.Latest)
	m, err := ReadModule(data)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]Part{"a.b": {{"a/b/G__HKt", "a/b/G"}, {"a/b/EKt", ""}, {"a/b/FKt", ""}}, "": {{"MainKt", ""}}}
	if !reflect.DeepEqual(m.Packages, want) {
		t.Errorf("got %v, want %v", m.Packages, want)
	}
}

// TestModuleOptionalAnnotations checks that the optional annotation
// classes a .kotlin_module lists, kotlinc's optional_annotation_class,
// are written and read back with their names in the module's tables.
func TestModuleOptionalAnnotations(t *testing.T) {
	str := &Type{Class: "kotlin/String"}
	b := &Class{Flags: MakeClassFlags(false, Public, Final, KindAnnotation) | ClassExpect, Name: "a/b/B", Nested: []string{"C"},
		Supers: []*Type{{Class: "kotlin/Annotation"}},
		Ctors:  []*Constructor{{Flags: 6, Params: []*Param{{Name: "s", Type: str}}}}}
	c := &Class{Flags: MakeClassFlags(false, Public, Final, KindAnnotation) | ClassExpect, Name: "a/b/B.C", Supers: []*Type{{Class: "kotlin/Annotation"}}}
	data := WriteModule(map[string][]ModulePart{"a.b": {{Name: "FKt"}}}, []*Class{b, c}, langfeat.Latest)
	m, err := ReadModule(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.OptionalAnnotations) != 2 {
		t.Fatalf("optional annotations: %d, want 2", len(m.OptionalAnnotations))
	}
	got := m.OptionalAnnotations[0]
	if got.Name != "a/b/B" || got.Flags != b.Flags || !slices.Equal(got.Nested, []string{"C"}) || len(got.Ctors) != 1 ||
		got.Ctors[0].Params[0].Name != "s" || got.Ctors[0].Params[0].Type.Class != "kotlin/String" || got.Supers[0].Class != "kotlin/Annotation" {
		t.Errorf("got %+v", got)
	}
	if n := m.OptionalAnnotations[1].Name; n != "a/b/B.C" {
		t.Errorf("nested name %s, want a/b/B.C", n)
	}
	if !reflect.DeepEqual(m.Packages, map[string][]Part{"a.b": {{"a/b/FKt", ""}}}) {
		t.Errorf("packages %v", m.Packages)
	}

	// The standard library's: kotlin.js.JsName, among others.
	cp := openStdlib(t)
	data, err = cp.Resource("META-INF/kotlin-stdlib.kotlin_module")
	if err != nil {
		t.Fatal(err)
	}
	if m, err = ReadModule(data); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(m.OptionalAnnotations, func(c *Class) bool { return c.Name == "kotlin/js/JsName" }) {
		t.Errorf("kotlin.js.JsName not among the standard library's optional annotations (%d)", len(m.OptionalAnnotations))
	}
}

func TestBuiltins(t *testing.T) {
	cp := openStdlib(t)
	names := cp.Resources(".kotlin_builtins")
	if !slices.Contains(names, "kotlin/collections/collections.kotlin_builtins") {
		t.Fatalf("builtins files: %v", names)
	}
	classes := map[string]*Class{}
	for _, n := range names {
		data, err := cp.Resource(n)
		if err != nil {
			t.Fatal(err)
		}
		b, err := ReadBuiltins(data)
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		for _, c := range b.Classes {
			classes[c.Name] = c
		}
	}
	list := classes["kotlin/collections/List"]
	if list == nil {
		t.Fatalf("no kotlin.collections.List among %d classes", len(classes))
	}
	if list.Kind() != KindInterface || len(list.TypeParams) != 1 || list.TypeParams[0].Variance != Out {
		t.Errorf("List: kind %v, type params %+v", list.Kind(), list.TypeParams)
	}
	if len(list.Supers) != 1 || list.Supers[0].Class != "kotlin/collections/Collection" {
		t.Errorf("List's supertypes: %+v", list.Supers)
	}
	if !slices.ContainsFunc(list.Funcs, func(f *Function) bool {
		return f.Name == "get" && len(f.Params) == 1 && f.Params[0].Type.Class == "kotlin/Int" &&
			f.Ret.Param == list.TypeParams[0].ID && f.IsOperator()
	}) {
		t.Error("operator fun get(index: Int): E not found")
	}
	if !slices.ContainsFunc(list.Props, func(p *Property) bool { return p.Name == "size" }) {
		t.Error("List.size not found")
	}
	if c := classes["kotlin/collections/Map.Entry"]; c == nil || len(c.TypeParams) != 2 {
		t.Errorf("Map.Entry: %+v", c)
	}
	if c := classes["kotlin/Int"]; c == nil || !slices.ContainsFunc(c.Funcs, func(f *Function) bool { return f.Name == "toLong" }) {
		t.Error("Int.toLong not found")
	}
}

func TestConcurrentDecode(t *testing.T) {
	cp := openStdlib(t)
	p := loadPackage(t, cp, "kotlin/collections/CollectionsKt___CollectionsKt")
	funcs, _, _ := p.Names()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for _, name := range funcs {
				if _, err := p.Functions(name); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// TestRoundTrip decodes the metadata of every class and facade in the
// standard library, encodes it again, and checks that it decodes to the
// same declarations.
func TestRoundTrip(t *testing.T) {
	classes := stdlibClasses(t)
	var n, failed int
	meta := func(h Header) *classfile.KotlinMeta {
		return &classfile.KotlinMeta{K: h.K, MV: h.MV, XI: h.XI, D1: mutf8(h.D1), D2: h.D2}
	}
	report := func(name string, a, b any) {
		failed++
		if failed <= 10 {
			t.Errorf("%s: decoded again differently:\n%s", name, firstDiff(reflect.ValueOf(a), reflect.ValueOf(b), ""))
		}
	}
	for name, info := range classes {
		m := info.Kotlin
		if m == nil {
			continue
		}
		switch m.K {
		case KindClassFile:
			c, err := ReadClass(m)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			c2, err := ReadClass(meta(WriteClass(c, langfeat.Latest)))
			if err != nil {
				t.Fatalf("%s: encoded: %v", name, err)
			}
			n++
			if !reflect.DeepEqual(c, c2) {
				report(name, c, c2)
			}
		case KindFileFacade, KindMultiFilePart:
			p, err := ReadPackage(m)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			d, err := p.All()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			p2, err := ReadPackage(meta(WritePackage(d, langfeat.Latest)))
			if err != nil {
				t.Fatalf("%s: encoded: %v", name, err)
			}
			d2, err := p2.All()
			if err != nil {
				t.Fatalf("%s: encoded: %v", name, err)
			}
			if slices.ContainsFunc(d.Funcs, func(f *Function) bool { return f.Contexts > len(f.ContextParams) }) {
				continue // context receivers, which kc doesn't encode
			}
			n++
			if !reflect.DeepEqual(d, d2) {
				report(name, d, d2)
			}
		}
	}
	t.Logf("%d classes and facades encoded again, %d differ", n, failed)
}

// firstDiff describes the first difference between two values.
func firstDiff(a, b reflect.Value, path string) string {
	if a.Kind() != b.Kind() {
		return path + ": kinds differ"
	}
	switch a.Kind() {
	case reflect.Pointer, reflect.Interface:
		if a.IsNil() || b.IsNil() {
			if a.IsNil() != b.IsNil() {
				return path + ": nil differs"
			}
			return ""
		}
		return firstDiff(a.Elem(), b.Elem(), path)
	case reflect.Struct:
		for i := range a.NumField() {
			if d := firstDiff(a.Field(i), b.Field(i), path+"."+a.Type().Field(i).Name); d != "" {
				return d
			}
		}
		return ""
	case reflect.Slice:
		if a.Len() != b.Len() {
			return path + ": lengths " + strconv.Itoa(a.Len()) + " and " + strconv.Itoa(b.Len())
		}
		for i := range a.Len() {
			if d := firstDiff(a.Index(i), b.Index(i), path+"["+strconv.Itoa(i)+"]"); d != "" {
				return d
			}
		}
		return ""
	}
	if a.CanInterface() && !reflect.DeepEqual(a.Interface(), b.Interface()) {
		return path + ": " + fmt.Sprint(a.Interface()) + " != " + fmt.Sprint(b.Interface())
	}
	return ""
}

// TestEncodeD1 checks that long metadata is split into strings that a
// class file's Utf8 constants can hold, and decodes back.
func TestEncodeD1(t *testing.T) {
	b := make([]byte, 100000)
	for i := range b {
		b[i] = byte(i * 7) // NULs and bytes above 0x7f take two bytes each
	}
	d1 := encodeD1(b)
	if len(d1) < 2 {
		t.Fatalf("%d strings, want the bytes split", len(d1))
	}
	c := classfile.NewClass(0, "T", "java/lang/Object")
	for _, s := range d1 {
		c.Utf8(s) // panics if the modified UTF-8 is over 65535 bytes
	}
	if got := Bytes(mutf8(d1)); !slices.Equal(got, b) {
		t.Errorf("decoded %d bytes, want the %d encoded", len(got), len(b))
	}
}

// TestContractEffects checks that the effects kc writes, returnsNotNull()
// and returns(null) implies (w == null) among them, decode as they were, and that a conclusion with an or,
// which kc can't read, gives no effect.
func TestContractEffects(t *testing.T) {
	intN := &Type{Class: "kotlin/Int", Nullable: true}
	f := &Function{Name: "f", Params: []*Param{{Name: "v", Type: intN}, {Name: "w", Type: intN}},
		Ret: &Type{Class: "kotlin/Boolean", Nullable: true}}
	f.Implies = []Implies{
		{Returns: ReturnsNotNull, Param: 0},
		{Returns: ReturnsTrue, Param: 1},
		{Returns: ReturnsAny, Param: 0, Is: &Type{Class: "kotlin/Int"}},
		{Returns: ReturnsNull, Param: 1, Null: true},
	}
	h := WritePackage(&PackageData{Funcs: []*Function{f}}, langfeat.Latest)
	p, err := ReadPackage(&classfile.KotlinMeta{K: h.K, MV: h.MV, XI: h.XI, D1: mutf8(h.D1), D2: h.D2})
	if err != nil {
		t.Fatal(err)
	}
	fs, err := p.Functions("f")
	if err != nil || len(fs) != 1 {
		t.Fatalf("functions: %v, %d", err, len(fs))
	}
	got := fs[0].Implies
	if len(got) != 4 || got[2].Is == nil || got[2].Is.Class != "kotlin/Int" {
		t.Fatalf("effects decoded as %+v, want %+v", got, f.Implies)
	}
	got[2].Is, f.Implies[2].Is = nil, nil
	if !reflect.DeepEqual(got, f.Implies) {
		t.Errorf("effects decoded as %+v, want %+v", got, f.Implies)
	}

	// returns() implies (v != null || w != null): an Expression with an
	// or_argument (7), whose own fields are its first part.
	var enc1, enc2 enc
	enc1.int(1, 3)
	enc1.int(2, 1)
	enc2.int(1, 3)
	enc2.int(2, 2)
	enc1.msg(7, enc2.b)
	var eff, contract enc
	eff.int(1, 0)
	eff.msg(3, enc1.b)
	contract.msg(1, eff.b)
	wantOr := []Implies{{Returns: ReturnsAny, Param: -2, Or: []Implies{{Returns: ReturnsAny, Param: 0}, {Returns: ReturnsAny, Param: 1}}}}
	if _, implies, _, _ := (scope{}).contract(contract.b); !reflect.DeepEqual(implies, wantOr) {
		t.Errorf("a disjunction decoded as %+v, want %+v", implies, wantOr)
	}
	// Written back, it reads the same.
	var w writer
	if _, implies, _, _ := (scope{}).contract(w.contract(&Contract{Implies: wantOr})); !reflect.DeepEqual(implies, wantOr) {
		t.Errorf("a disjunction round-tripped as %+v, want %+v", implies, wantOr)
	}
	// And an and_argument (6): both hold.
	var a1, a2 enc
	a1.int(1, 3)
	a1.int(2, 1)
	a2.int(1, 3)
	a2.int(2, 2)
	a1.msg(6, a2.b)
	var eff2, contract2 enc
	eff2.int(1, 0)
	eff2.msg(3, a1.b)
	contract2.msg(1, eff2.b)
	_, implies, _, _ := (scope{}).contract(contract2.b)
	want := []Implies{{Returns: ReturnsAny, Param: 0}, {Returns: ReturnsAny, Param: 1}}
	if !reflect.DeepEqual(implies, want) {
		t.Errorf("a conjunction decoded as %+v, want %+v", implies, want)
	}
}

// TestContractNestedLogic decodes the conjunctions in a contract's
// disjunction as kotlinc writes them, never mixing and_ (6) and
// or_arguments (7) in one Expression, and writes them back the same.
func TestContractNestedLogic(t *testing.T) {
	// p != null, of parameter i, with and_ or or_arguments.
	notNull := func(i int, field int, args ...[]byte) []byte {
		var x enc
		x.int(1, 3)
		x.int(2, i+1)
		for _, a := range args {
			x.msg(field, a)
		}
		return x.b
	}
	seq := func(field int, args ...[]byte) []byte {
		var x enc
		for _, a := range args {
			x.msg(field, a)
		}
		return x.b
	}
	// {a, and: b, or: c}, which kotlinc never writes.
	var mixed enc
	mixed.int(1, 3)
	mixed.int(2, 1)
	mixed.msg(6, notNull(1, 0))
	mixed.msg(7, notNull(2, 0))
	cond := func(i int) Implies { return Implies{Returns: ReturnsAny, Param: i} }
	and := func(ims ...Implies) Implies { return Implies{Returns: ReturnsAny, Param: -2, And: ims} }
	or := func(ims ...Implies) Implies { return Implies{Returns: ReturnsAny, Param: -2, Or: ims} }
	for _, c := range []struct {
		name string
		expr []byte
		want []Implies
	}{
		// (a && b) || c: {or: [{a, and: b}, c]}.
		{"(a && b) || c", seq(7, notNull(0, 6, notNull(1, 0)), notNull(2, 0)),
			[]Implies{or(and(cond(0), cond(1)), cond(2))}},
		// c || (a && b): {c, or: {a, and: b}}.
		{"c || (a && b)", notNull(2, 7, notNull(0, 6, notNull(1, 0))),
			[]Implies{or(cond(2), and(cond(0), cond(1)))}},
		// (a && (b || c)) || d: {or: [{a, and: {b, or: c}}, d]}.
		{"(a && (b || c)) || d", seq(7, notNull(0, 6, notNull(1, 7, notNull(2, 0))), notNull(3, 0)),
			[]Implies{or(and(cond(0), or(cond(1), cond(2))), cond(3))}},
		// ((a || b) && c) || d: {or: [{and: [{a, or: b}, c]}, d]}.
		{"((a || b) && c) || d", seq(7, seq(6, notNull(0, 7, notNull(1, 0)), notNull(2, 0)), notNull(3, 0)),
			[]Implies{or(and(or(cond(0), cond(1)), cond(2)), cond(3))}},
		// a && (b && c): {a, and: {b, and: c}}, three parts.
		{"a && (b && c)", notNull(0, 6, notNull(1, 6, notNull(2, 0))),
			[]Implies{cond(0), cond(1), cond(2)}},
		// An alternative with both: nothing, as to kotlinc's deserializer.
		{"mixed", seq(7, mixed.b, notNull(3, 0)), nil},
	} {
		var eff, contract enc
		eff.int(1, 0)
		eff.msg(3, c.expr)
		contract.msg(1, eff.b)
		_, implies, _, _ := (scope{}).contract(contract.b)
		if !reflect.DeepEqual(implies, c.want) {
			t.Errorf("%s decoded as %+v, want %+v", c.name, implies, c.want)
		}
		if c.want == nil {
			continue
		}
		var w writer
		written := w.contract(&Contract{Implies: c.want})
		if len(c.want) == 1 && !bytes.Equal(written, contract.b) {
			t.Errorf("%s written as %x, want kotlinc's %x", c.name, written, contract.b)
		}
		if _, implies, _, _ := (scope{}).contract(written); !reflect.DeepEqual(implies, c.want) {
			t.Errorf("%s round-tripped as %+v, want %+v", c.name, implies, c.want)
		}
	}
}

// A typealias's annotations, which only metadata keeps, are decoded with
// their arguments: kc reads the markers and @Deprecated of the class
// path's typealiases.
func TestTypeAliasAnnotations(t *testing.T) {
	str := &Type{Class: "kotlin/String"}
	dep := &Annotation{Class: "kotlin/Deprecated", Args: []AnnotationArg{
		{Name: "message", Value: AnnotationValue{Kind: ValueString, Str: "old"}},
		{Name: "level", Value: AnnotationValue{Kind: ValueEnum, Class: "kotlin/DeprecationLevel", Str: "HIDDEN"}},
	}}
	a := &TypeAlias{Flags: MakeFlags(true, Public, Final, 0), Name: "S", Underlying: str, Expanded: str,
		Annotations: []*Annotation{{Class: "a/Marker"}, dep}}
	h := WritePackage(&PackageData{Aliases: []*TypeAlias{a}}, langfeat.Latest)
	p, err := ReadPackage(&classfile.KotlinMeta{K: h.K, MV: h.MV, XI: h.XI, D1: mutf8(h.D1), D2: h.D2})
	if err != nil {
		t.Fatal(err)
	}
	as, err := p.TypeAliases("S")
	if err != nil || len(as) != 1 {
		t.Fatalf("typealiases: %v, %d", err, len(as))
	}
	if !reflect.DeepEqual(as[0].Annotations, a.Annotations) {
		t.Errorf("annotations decoded as %+v, want %+v", as[0].Annotations, a.Annotations)
	}
}

// TestTypeParamAnnotations checks that a type parameter's annotations
// (JvmProtoBuf.typeParameterAnnotation) decode as they were, apart from
// @OnlyInputTypes, which is a flag.
func TestTypeParamAnnotations(t *testing.T) {
	tp := &TypeParam{ID: 0, Name: "T", Variance: Inv, OnlyInput: true, Annotations: []*Annotation{{Class: "a/TP"}}}
	f := &Function{Name: "f", TypeParams: []*TypeParam{tp}, Ret: &Type{Class: "kotlin/Unit", Param: -1}}
	h := WritePackage(&PackageData{Funcs: []*Function{f}}, langfeat.Latest)
	p, err := ReadPackage(&classfile.KotlinMeta{K: h.K, MV: h.MV, XI: h.XI, D1: mutf8(h.D1), D2: h.D2})
	if err != nil {
		t.Fatal(err)
	}
	fs, err := p.Functions("f")
	if err != nil || len(fs) != 1 || len(fs[0].TypeParams) != 1 {
		t.Fatalf("functions: %v, %+v", err, fs)
	}
	got := fs[0].TypeParams[0]
	if !got.OnlyInput || !reflect.DeepEqual(got.Annotations, tp.Annotations) {
		t.Errorf("type parameter decoded as %+v, want %+v", got, tp)
	}
}

// mutf8 encodes strings in modified UTF-8, as a class file holds d1.
func mutf8(ss []string) [][]byte {
	out := make([][]byte, len(ss))
	for i, s := range ss {
		var b []byte
		for _, r := range s {
			switch {
			case r != 0 && r < 0x80:
				b = append(b, byte(r))
			case r < 0x800:
				b = append(b, byte(0xC0|r>>6), byte(0x80|r&0x3F))
			default:
				b = append(b, byte(0xE0|r>>12), byte(0x80|(r>>6)&0x3F), byte(0x80|r&0x3F))
			}
		}
		out[i] = b
	}
	return out
}

// TestConditionalContracts checks that the contract effects of Kotlin
// 2.3's contract features that kc writes decode as they were: cond
// implies returnsNotNull() (Effect.condition_kind RETURNS_CONDITION),
// cond holdsIn lambda (HOLDSIN_CONDITION), of a conjunction and of the
// receiver, p !is T, and the contracts of a property's getter and
// setter (Property fields 40 and 41).
func TestConditionalContracts(t *testing.T) {
	strN := &Type{Class: "kotlin/String", Nullable: true}
	boolT := &Type{Class: "kotlin/Boolean"}
	block := &Type{Class: "kotlin/Any"}
	f := &Function{Name: "f", Recv: boolT, Params: []*Param{{Name: "a", Type: strN}, {Name: "b", Type: boolT}, {Name: "block", Type: block}},
		Ret: strN}
	f.CondReturns = []Implies{
		{Returns: ReturnsNotNull, Param: 0},
		{Returns: ReturnsNotNull, Param: 0, Is: &Type{Class: "kotlin/Number"}, Not: true},
		{Returns: ReturnsNotNull, Param: 0, Null: true},
	}
	f.HoldsIn = []HoldsIn{
		{Lambda: 2, Conds: []Implies{{Returns: ReturnsAny, Param: 0, Is: &Type{Class: "kotlin/String"}}, {Returns: ReturnsAny, Param: 1, Holds: true, Negated: true}}},
		{Lambda: 2, Conds: []Implies{{Returns: ReturnsAny, Param: -1, Holds: true}}},
	}
	f.Implies = []Implies{{Returns: ReturnsTrue, Param: 0, Is: &Type{Class: "kotlin/String"}, Not: true}}
	get := &Contract{Implies: []Implies{{Returns: ReturnsTrue, Param: -1}}}
	set := &Contract{Implies: []Implies{{Returns: ReturnsAny, Param: 0}}}
	p := &Property{Name: "p", Flags: 518 | 1<<8 | 1<<10, Recv: strN, Type: strN, GetterContract: get, SetterContract: set,
		Getter: &JVMSig{Name: "getP", Desc: "(Ljava/lang/String;)Ljava/lang/String;"}, Setter: &JVMSig{Name: "setP", Desc: "(Ljava/lang/String;Ljava/lang/String;)V"}}
	h := WritePackage(&PackageData{Funcs: []*Function{f}, Props: []*Property{p}}, langfeat.Latest)
	pkg, err := ReadPackage(&classfile.KotlinMeta{K: h.K, MV: h.MV, XI: h.XI, D1: mutf8(h.D1), D2: h.D2})
	if err != nil {
		t.Fatal(err)
	}
	fs, err := pkg.Functions("f")
	if err != nil || len(fs) != 1 {
		t.Fatalf("functions: %v, %d", err, len(fs))
	}
	// The types decode with what Is doesn't compare.
	norm := func(ims []Implies) []Implies {
		out := slices.Clone(ims)
		for i := range out {
			if out[i].Is != nil {
				out[i].Is = &Type{Class: out[i].Is.Class}
			}
		}
		return out
	}
	g := fs[0]
	if got := norm(g.CondReturns); !reflect.DeepEqual(got, f.CondReturns) {
		t.Errorf("cond implies returns decoded as %+v, want %+v", got, f.CondReturns)
	}
	if len(g.HoldsIn) != len(f.HoldsIn) {
		t.Fatalf("holdsIn decoded as %+v, want %+v", g.HoldsIn, f.HoldsIn)
	}
	for i, h := range g.HoldsIn {
		if h.Lambda != f.HoldsIn[i].Lambda || !reflect.DeepEqual(norm(h.Conds), f.HoldsIn[i].Conds) {
			t.Errorf("holdsIn %d decoded as %+v, want %+v", i, h, f.HoldsIn[i])
		}
	}
	if got := norm(g.Implies); !reflect.DeepEqual(got, f.Implies) {
		t.Errorf("returns implies decoded as %+v, want %+v", got, f.Implies)
	}
	ps, err := pkg.Properties("p")
	if err != nil || len(ps) != 1 {
		t.Fatalf("properties: %v, %d", err, len(ps))
	}
	if q := ps[0]; q.GetterContract == nil || q.SetterContract == nil || !reflect.DeepEqual(*q.GetterContract, *get) || !reflect.DeepEqual(*q.SetterContract, *set) {
		t.Errorf("accessor contracts decoded as %+v and %+v, want %+v and %+v", q.GetterContract, q.SetterContract, get, set)
	}
	// An effect of an unknown condition kind gives nothing, not the
	// returns(value) implies cond it would read as without it.
	var cond, eff, contract enc
	cond.int(1, 3)
	cond.int(2, 1)
	eff.int(1, 0)
	eff.msg(3, cond.b)
	eff.int(5, 3)
	contract.msg(1, eff.b)
	if c := (scope{}).contractOf(contract.b); len(c.Implies)+len(c.CondReturns)+len(c.HoldsIn) != 0 {
		t.Errorf("an effect of condition kind 3 decoded as %+v, want none", c)
	}
}

// TestSerialProps encodes and decodes the kotlinx.serialization plugin's
// extension of a class, its serializable properties in order.
func TestSerialProps(t *testing.T) {
	c := &Class{Flags: 6, Name: "a/B", SerialProps: []string{"z", "a", "m"}}
	h := WriteClass(c, langfeat.Latest)
	c2, err := ReadClass(&classfile.KotlinMeta{K: h.K, MV: h.MV, XI: h.XI, D1: mutf8(h.D1), D2: h.D2})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c2.SerialProps, c.SerialProps) {
		t.Errorf("got %q, want %q", c2.SerialProps, c.SerialProps)
	}
}

// TestVersionRequirements checks that the version requirements kc writes,
// in the tables of a package and a class, decode as they were: a version
// that fits the packed field and one that doesn't, each level and kind, a
// message, and one that two declarations share.
func TestVersionRequirements(t *testing.T) {
	warn := VersionRequirement{Major: 2, Minor: 6, Level: RequireWarning, Kind: RequireLanguage}
	reqs := []VersionRequirement{
		warn,
		{Major: 2, Minor: 5, Patch: 200, Level: RequireError, Kind: RequireCompiler, Message: "needs new things"},
		{Major: 9, Minor: 1, Level: RequireHidden, Kind: RequireAPI, ErrorCode: 7},
	}
	unit := &Type{Class: "kotlin/Unit"}
	f := &Function{Name: "f", Ret: unit, Requirements: reqs}
	p := &Property{Name: "p", Type: &Type{Class: "kotlin/Int"}, Requirements: []VersionRequirement{warn}}
	a := &TypeAlias{Name: "A", Underlying: unit, Expanded: unit, Requirements: []VersionRequirement{warn}}
	h := WritePackage(&PackageData{Funcs: []*Function{f}, Props: []*Property{p}, Aliases: []*TypeAlias{a}}, langfeat.Latest)
	pkg, err := ReadPackage(&classfile.KotlinMeta{K: h.K, MV: h.MV, XI: h.XI, D1: mutf8(h.D1), D2: h.D2})
	if err != nil {
		t.Fatal(err)
	}
	fs, err := pkg.Functions("f")
	if err != nil || len(fs) != 1 {
		t.Fatalf("functions: %v, %d", err, len(fs))
	}
	if !reflect.DeepEqual(fs[0].Requirements, reqs) {
		t.Errorf("function's requirements decoded as %+v, want %+v", fs[0].Requirements, reqs)
	}
	if ps, err := pkg.Properties("p"); err != nil || len(ps) != 1 || !reflect.DeepEqual(ps[0].Requirements, p.Requirements) {
		t.Errorf("property's requirements: %v %+v", err, ps)
	}
	if as, err := pkg.TypeAliases("A"); err != nil || len(as) != 1 || !reflect.DeepEqual(as[0].Requirements, a.Requirements) {
		t.Errorf("typealias's requirements: %v %+v", err, as)
	}

	c := &Class{Name: "p/C", Requirements: []VersionRequirement{reqs[1]},
		Ctors: []*Constructor{{Flags: 6, Requirements: []VersionRequirement{warn}}},
		Funcs: []*Function{{Name: "m", Ret: unit, Requirements: reqs[2:]}}}
	h = WriteClass(c, langfeat.Latest)
	got, err := ReadClass(&classfile.KotlinMeta{K: h.K, MV: h.MV, XI: h.XI, D1: mutf8(h.D1), D2: h.D2})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Requirements, c.Requirements) {
		t.Errorf("class's requirements decoded as %+v, want %+v", got.Requirements, c.Requirements)
	}
	if len(got.Ctors) != 1 || !reflect.DeepEqual(got.Ctors[0].Requirements, c.Ctors[0].Requirements) {
		t.Errorf("constructor's requirements: %+v", got.Ctors)
	}
	if len(got.Funcs) != 1 || !reflect.DeepEqual(got.Funcs[0].Requirements, reqs[2:]) {
		t.Errorf("member's requirements: %+v", got.Funcs)
	}
}

// TestEqualityBound checks that the equality bound of a parameter
// (StrictEquals: ValueParameter.equality_bound_type) decodes as it was
// written.
func TestEqualityBound(t *testing.T) {
	bound := &Type{Class: "p/Box", Args: []Arg{{Proj: Star}}}
	f := &Function{Flags: MakeFlags(false, Public, Final, 0), Name: "f",
		Params: []*Param{{Name: "other", Type: &Type{Class: "kotlin/Any", Nullable: true}, EqualityBound: bound}}, Ret: &Type{Class: "kotlin/Boolean"}}
	h := WritePackage(&PackageData{Funcs: []*Function{f}}, langfeat.Latest)
	p, err := ReadPackage(&classfile.KotlinMeta{K: h.K, MV: h.MV, XI: h.XI, D1: mutf8(h.D1), D2: h.D2})
	if err != nil {
		t.Fatal(err)
	}
	fs, err := p.Functions("f")
	if err != nil || len(fs) != 1 || len(fs[0].Params) != 1 {
		t.Fatalf("functions: %v, %+v", err, fs)
	}
	if got := fs[0].Params[0].EqualityBound; got == nil || got.Class != bound.Class || !reflect.DeepEqual(got.Args, bound.Args) {
		t.Errorf("equality bound decoded as %+v, want %+v", got, bound)
	}
}

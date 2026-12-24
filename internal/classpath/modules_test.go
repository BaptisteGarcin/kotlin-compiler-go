package classpath

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// moduleInfoClass returns a module-info class file of module m.
func moduleInfoClass(m *classfile.Module) []byte {
	var pool bytes.Buffer
	n := uint16(1)
	utf8 := func(s string) uint16 {
		pool.WriteByte(1)
		binary.Write(&pool, binary.BigEndian, uint16(len(s)))
		pool.WriteString(s)
		n++
		return n - 1
	}
	named := func(tag byte, s string) uint16 {
		i := utf8(s)
		pool.WriteByte(tag)
		binary.Write(&pool, binary.BigEndian, i)
		n++
		return n - 1
	}
	this := named(7, "module-info")
	attr := utf8("Module")
	var body bytes.Buffer
	u2 := func(v uint16) { binary.Write(&body, binary.BigEndian, v) }
	u2(named(19, m.Name))
	u2(0) // flags
	u2(0) // version
	u2(uint16(len(m.Requires)))
	for _, r := range m.Requires {
		u2(named(19, r.Module))
		flags := uint16(0)
		if r.Transitive {
			flags |= 0x20
		}
		if r.Static {
			flags |= 0x40
		}
		u2(flags)
		u2(0)
	}
	u2(uint16(len(m.Exports)))
	for _, e := range m.Exports {
		u2(named(20, e.Package))
		u2(0)
		u2(uint16(len(e.To)))
		for _, to := range e.To {
			u2(named(19, to))
		}
	}
	u2(0) // opens
	u2(0) // uses
	u2(0) // provides
	var b bytes.Buffer
	w := func(v any) { binary.Write(&b, binary.BigEndian, v) }
	w(uint32(0xCAFEBABE))
	w(uint16(0))
	w(uint16(53))
	w(n)
	b.Write(pool.Bytes())
	w(uint16(0x8000))
	w(this)
	w(uint16(0)) // super
	w(uint16(0)) // interfaces
	w(uint16(0)) // fields
	w(uint16(0)) // methods
	w(uint16(1)) // attributes
	w(attr)
	w(uint32(body.Len()))
	b.Write(body.Bytes())
	return b.Bytes()
}

// writeModuleJar writes a jar of files, by name.
func writeModuleJar(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(files[name])
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A module-info class file's Module attribute is read: its requires
// directives with their flags and its exports, qualified or not.
func TestReadModule(t *testing.T) {
	want := &classfile.Module{Name: "m.a",
		Requires: []classfile.ModuleRequire{{Module: "java.base"}, {Module: "m.b", Transitive: true}, {Module: "m.c", Static: true}},
		Exports:  []classfile.ModuleExport{{Package: "a"}, {Package: "a/impl", To: []string{"m.b", "m.c"}}},
	}
	got, err := classfile.ReadModule(moduleInfoClass(want))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	name, exports, err := classfile.ModuleExports(moduleInfoClass(want))
	if err != nil || name != "m.a" || !slices.Equal(exports, []string{"a"}) {
		t.Errorf("ModuleExports = %s, %v, %v", name, exports, err)
	}
}

// The modules of the module path's entries: a module-info class at the
// root of a jar or a directory, or of a multi-release jar's versions; a
// jar without one is an automatic module, a directory isn't a module.
func TestReadModuleRoot(t *testing.T) {
	t.Cleanup(CloseUnused)
	dir := t.TempDir()
	mi := func(name string) []byte { return moduleInfoClass(&classfile.Module{Name: name}) }
	jar := func(name string, files map[string][]byte) string {
		p := filepath.Join(dir, name)
		writeModuleJar(t, p, files)
		return p
	}
	classDir := filepath.Join(dir, "classes")
	os.MkdirAll(classDir, 0o755)
	os.WriteFile(filepath.Join(classDir, "module-info.class"), mi("from.dir"), 0o644)
	plainDir := filepath.Join(dir, "plain")
	os.MkdirAll(plainDir, 0o755)
	for _, tc := range []struct {
		path      string
		name      string
		automatic bool
	}{
		{jar("root.jar", map[string][]byte{"module-info.class": mi("at.root")}), "at.root", false},
		{jar("mr.jar", map[string][]byte{
			"META-INF/MANIFEST.MF":                   []byte("Manifest-Version: 1.0\r\nMulti-Release: true\r\n\r\n"),
			"META-INF/versions/11/module-info.class": mi("v11"),
			"META-INF/versions/9/module-info.class":  mi("v9"),
		}), "v9", false},
		// Not multi-release: its versions aren't read.
		{jar("kotlin-stdlib-2.5.0.jar", map[string][]byte{"META-INF/versions/9/module-info.class": mi("v9")}), "kotlin.stdlib", true},
		{jar("named.jar", map[string][]byte{"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\nAutomatic-Module-Name: org.example.lib\n\n")}), "org.example.lib", true},
		{jar("annotations-13.0.jar", nil), "annotations", true},
		{jar("foo_bar--baz.jar", nil), "foo.bar.baz", true},
		{classDir, "from.dir", false},
		{plainDir, "", false},
	} {
		d, err := readModuleRoot(tc.path)
		if err != nil {
			t.Errorf("%s: %v", tc.path, err)
			continue
		}
		if tc.name == "" {
			if d != nil {
				t.Errorf("%s: module %+v, want none", tc.path, d)
			}
			continue
		}
		if d == nil || d.Name != tc.name || d.Automatic != tc.automatic {
			t.Errorf("%s: module %+v, want %s (automatic %v)", tc.path, d, tc.name, tc.automatic)
		}
	}
}

// The module graph is kotlinc's JavaModuleGraph's: a root's requires and
// the modules they require transitively, and reads through transitive
// requires, with kotlinc's quirk (KT-66622).
func TestModuleGraph(t *testing.T) {
	req := func(m string, transitive bool) classfile.ModuleRequire {
		return classfile.ModuleRequire{Module: m, Transitive: transitive}
	}
	ms := &modules{
		jdk: map[string]*ModuleDesc{
			"java.base":    {Name: "java.base"},
			"java.logging": {Name: "java.logging"},
			"java.sql":     {Name: "java.sql", Requires: []classfile.ModuleRequire{req("java.logging", true)}},
			"java.desktop": {Name: "java.desktop"},
		},
		user: map[string]*ModuleDesc{
			"a":    {Name: "a", Requires: []classfile.ModuleRequire{req("java.sql", true)}},
			"b":    {Name: "b", Requires: []classfile.ModuleRequire{req("a", true)}},
			"c":    {Name: "c", Requires: []classfile.ModuleRequire{req("b", false)}},
			"d":    {Name: "d", Requires: []classfile.ModuleRequire{req("c", false), req("b", false)}},
			"auto": {Name: "auto", Automatic: true},
		},
	}
	if got, want := ms.allDependencies([]string{"d"}), []string{"d", "java.base", "c", "b", "a", "java.sql", "java.logging"}; !slices.Equal(got, want) {
		t.Errorf("allDependencies(d) = %v, want %v", got, want)
	}
	if got, want := ms.allDependencies([]string{"c"}), []string{"c", "java.base", "b", "a", "java.sql", "java.logging"}; !slices.Equal(got, want) {
		t.Errorf("allDependencies(c) = %v, want %v", got, want)
	}
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"d", "a", true}, // through b, which d requires, transitively
		{"d", "java.logging", true},
		{"c", "a", true}, // kotlinc's KT-66622: c requires b, which requires a transitively
		{"d", "java.desktop", false},
		{"d", "java.base", true},
		{"a", "a", true},
		{"a", "b", false},
		{"auto", "d", true}, // an automatic module reads all
	} {
		if got := ms.reads(tc.from, tc.to); got != tc.want {
			t.Errorf("reads(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
	exp := &ModuleDesc{Name: "e", Exports: []classfile.ModuleExport{{Package: "p"}, {Package: "q", To: []string{"friend"}}}}
	for _, tc := range []struct {
		pkg, to string
		want    bool
	}{{"p", "", true}, {"q", "", false}, {"q", "friend", true}, {"q", "other", false}, {"r", "", false}} {
		if got := exp.exports(tc.pkg, tc.to); got != tc.want {
			t.Errorf("exports(%s, %q) = %v, want %v", tc.pkg, tc.to, got, tc.want)
		}
	}
}

// A named module sees the JDK's modules it reads only, and the module
// path's modules are of the unnamed module's graph only if added. The
// modules' classes are accessible as their modules say.
func TestOpenModules(t *testing.T) {
	jdk, err := FindJDK()
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(CloseUnused)
	dir := t.TempDir()
	modA := filepath.Join(dir, "a.jar")
	writeModuleJar(t, modA, map[string][]byte{
		"module-info.class": moduleInfoClass(&classfile.Module{Name: "modA", Exports: []classfile.ModuleExport{{Package: "a"}}}),
		"a/A.class":         {0xCA, 0xFE},
		"a/impl/I.class":    {0xCA, 0xFE},
	})
	unnamed := filepath.Join(dir, "u")
	os.MkdirAll(filepath.Join(unnamed, "u"), 0o755)
	os.WriteFile(filepath.Join(unnamed, "u", "U.class"), []byte{0xCA, 0xFE}, 0o644)

	source := &ModuleDesc{Name: "main", Requires: []classfile.ModuleRequire{{Module: "java.logging"}}}
	p, problems, err := OpenModules(jdk, 0, &ModuleOptions{Source: source}, []string{modA, unnamed})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if len(problems) != 0 {
		t.Errorf("problems %v", problems)
	}
	if !p.Has("java/util/logging/Logger") || p.Has("javax/swing/JFrame") || !p.Has("java/lang/String") {
		t.Errorf("a named module sees the JDK's modules it reads only")
	}
	if !p.HasPackage("java/util/logging") || p.HasPackage("javax/swing") {
		t.Errorf("a named module sees the JDK's packages of modules it reads only")
	}
	for _, tc := range []struct {
		class  string
		access Access
		module string
	}{
		{"a/A", NotRead, "modA"},
		{"u/U", UnnamedNotRead, ""},
		{"java/util/logging/Logger", Accessible, "java.logging"},
		{"jdk/internal/misc/Unsafe", NotExported, "java.base"},
	} {
		if access, module := p.ModuleAccess(tc.class); access != tc.access || module != tc.module {
			t.Errorf("ModuleAccess(%s) = %v, %s; want %v, %s", tc.class, access, module, tc.access, tc.module)
		}
	}

	// The unnamed module: modA of the module path only if added.
	q, _, err := OpenModules(jdk, 0, &ModuleOptions{ModulePath: []string{modA}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if q.Has("a/A") || !q.Has("javax/swing/JFrame") {
		t.Errorf("the unnamed module sees modA, not added, or not the JDK's java.desktop")
	}
	r, _, err := OpenModules(jdk, 0, &ModuleOptions{ModulePath: []string{modA}, AddModules: []string{"modA"}}, []string{unnamed})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, tc := range []struct {
		class  string
		access Access
	}{{"a/A", Accessible}, {"a/impl/I", NotExported}, {"u/U", Accessible}, {"sun/awt/image/ImageWatched", NotExported}} {
		if access, _ := r.ModuleAccess(tc.class); access != tc.access {
			t.Errorf("unnamed: ModuleAccess(%s) = %v, want %v", tc.class, access, tc.access)
		}
	}

	// A named module that requires a module the graph doesn't have, and
	// not the standard library.
	s, problems, err := OpenModules(jdk, 0, &ModuleOptions{Source: &ModuleDesc{Name: "main", Requires: []classfile.ModuleRequire{{Module: "missing"}}}, SourceFile: "module-info.java", RequireStdlib: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	want := []ModuleProblem{
		{Msg: "module missing cannot be found in the module graph"},
		{File: "module-info.java", Msg: "the Kotlin standard library is not found in the module graph. Please ensure you have the 'requires kotlin.stdlib' clause in your module definition"},
	}
	if !reflect.DeepEqual(problems, want) {
		t.Errorf("problems %v, want %v", problems, want)
	}
}

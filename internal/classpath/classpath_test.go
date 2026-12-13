package classpath

import (
	"archive/zip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

func jdk(t *testing.T) string {
	t.Helper()
	home, err := FindJDK()
	if err != nil {
		t.Skip(err)
	}
	return home
}

func TestJDKImage(t *testing.T) {
	p, err := Open(jdk(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	t.Logf("indexed %d classes in %v", p.Len(), p.IndexTime)
	if p.Len() < 20000 {
		t.Errorf("indexed %d classes, want at least 20000", p.Len())
	}
	if !p.HasPackage("java/util") || p.HasPackage("java/nope") {
		t.Error("HasPackage is wrong")
	}
	if !p.Has("java/lang/StringBuilder") || p.Has("java/lang/Nope") {
		t.Error("Has is wrong")
	}

	info, err := p.Load("java/lang/StringBuilder")
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "java/lang/StringBuilder" || info.Super != "java/lang/AbstractStringBuilder" {
		t.Errorf("got class %s extends %s", info.Name, info.Super)
	}
	found := false
	for _, m := range info.Methods {
		if m.Name == "append" && m.Desc == "(Ljava/lang/String;)Ljava/lang/StringBuilder;" {
			found = m.Access&classfile.AccPublic != 0
		}
	}
	if !found {
		t.Error("public StringBuilder.append(String) not found")
	}
	if info, err := p.Load("java/util/ArrayList"); err != nil || !strings.HasPrefix(info.Sig, "<E:") {
		t.Errorf("ArrayList should be generic: %v %v", info, err)
	}
	if info, err := p.Load("java/lang/CharSequence"); err != nil || info.Access&classfile.AccInterface == 0 {
		t.Errorf("CharSequence should be an interface: %v", err)
	}
}

// TestConcurrentLoad is meant to run under -race: the checker loads
// classes from many goroutines.
func TestConcurrentLoad(t *testing.T) {
	// The classes other tests read from the JDK count in theirs.
	CloseUnused()
	p, err := Open(jdk(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	names := []string{"java/lang/String", "java/lang/Math", "java/util/Random", "java/math/BigInteger"}
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			if _, err := p.Load(names[i%len(names)]); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n, _ := p.Loaded(); n != len(names) {
		t.Errorf("loaded %d, want %d unique classes", n, len(names))
	}
}

type countingSource struct {
	data  []byte
	reads atomic.Int64
}

func (s *countingSource) read(*entry) ([]byte, error) {
	s.reads.Add(1)
	return append([]byte(nil), s.data...), nil
}

func (s *countingSource) close() error { return nil }

func TestConcurrentDependencyCache(t *testing.T) {
	c := classfile.NewClass(classfile.AccPublic, "demo/A", "java/lang/Object")
	src := &countingSource{data: c.Bytes()}
	p := &Path{classes: map[string]entry{"demo/A": {src: src}}}
	readers := make([]*classfile.MethodReader, 32)
	var wg sync.WaitGroup
	for i := range readers {
		wg.Go(func() {
			if _, err := p.Bytes("demo/A"); err != nil {
				t.Error(err)
			}
			if _, err := p.Load("demo/A"); err != nil {
				t.Error(err)
			}
			var err error
			readers[i], err = p.MethodReader("demo/A")
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := src.reads.Load(); n != 1 {
		t.Errorf("read dependency %d times, want 1", n)
	}
	for _, r := range readers {
		if r == nil || r != readers[0] {
			t.Fatal("method reader was not shared")
		}
	}
}

// TestJarAndDir builds a class with the classfile writer and reads it back
// from a jar and from a directory.
func TestJarAndDir(t *testing.T) {
	c := classfile.NewClass(classfile.AccPublic|classfile.AccSuper, "demo/Greeter", "java/lang/Object")
	c.AddField(classfile.AccPublic|classfile.AccStatic, "COUNT", "I")
	code := c.NewMethod(classfile.AccPublic|classfile.AccStatic, "hello", "()V")
	code.Op(classfile.RETURN)
	data := c.Bytes()

	tmp := t.TempDir()
	jarPath := filepath.Join(tmp, "demo.jar")
	f, err := os.Create(jarPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, name := range []string{"demo/Greeter.class", "META-INF/versions/9/demo/Greeter.class"} {
		w, _ := zw.Create(name)
		w.Write(data)
	}
	// Kotlin metadata files are indexed as resources.
	for _, name := range []string{"META-INF/demo.kotlin_module", "demo/demo.kotlin_builtins", "META-INF/x/y.kotlin_module", "demo/notes.txt"} {
		w, _ := zw.Create(name)
		w.Write([]byte(name))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	classDir := filepath.Join(tmp, "classes")
	os.MkdirAll(filepath.Join(classDir, "demo"), 0o755)
	os.WriteFile(filepath.Join(classDir, "demo", "Other.class"), data, 0o644)
	shadow := classfile.NewClass(classfile.AccPublic, "demo/Greeter", "java/lang/Object")
	shadow.AddField(classfile.AccPublic, "SHADOW", "I")
	os.WriteFile(filepath.Join(classDir, "demo", "Greeter.class"), shadow.Bytes(), 0o644)
	os.MkdirAll(filepath.Join(classDir, "META-INF"), 0o755)
	os.WriteFile(filepath.Join(classDir, "META-INF", "other.kotlin_module"), []byte("other"), 0o644)
	os.WriteFile(filepath.Join(classDir, "META-INF", "demo.kotlin_module"), []byte("shadowed"), 0o644)

	p, err := Open("", []string{jarPath, classDir})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.Len() != 2 {
		t.Errorf("indexed %d classes, want 2", p.Len())
	}
	for _, name := range []string{"demo/Greeter", "demo/Other"} {
		info, err := p.Load(name)
		if err != nil {
			t.Fatal(err)
		}
		if info.Name != "demo/Greeter" || len(info.Fields) != 1 || len(info.Methods) != 1 ||
			info.Methods[0].Name != "hello" || info.Fields[0].Desc != "I" {
			t.Errorf("%s: unexpected contents %+v", name, info)
		}
	}

	if got, want := p.Resources(".kotlin_module"), []string{"META-INF/demo.kotlin_module", "META-INF/other.kotlin_module"}; !slices.Equal(got, want) {
		t.Errorf("module files %v, want %v", got, want)
	}
	if got := p.Resources(".kotlin_builtins"); !slices.Equal(got, []string{"demo/demo.kotlin_builtins"}) {
		t.Errorf("builtins files %v", got)
	}
	for name, want := range map[string]string{"META-INF/demo.kotlin_module": "META-INF/demo.kotlin_module", "META-INF/other.kotlin_module": "other"} {
		if got, err := p.Resource(name); err != nil || string(got) != want {
			t.Errorf("%s: %q, %v; want %q", name, got, err, want)
		}
	}
	// Every copy of a module file is kept, in class path order.
	if all, err := p.ResourceAll("META-INF/demo.kotlin_module"); err != nil || len(all) != 2 ||
		string(all[0]) != "META-INF/demo.kotlin_module" || string(all[1]) != "shadowed" {
		t.Errorf("all copies of demo.kotlin_module: %q, %v", all, err)
	}
	if p.HasKotlin() {
		t.Error("HasKotlin without kotlin/kotlin.kotlin_builtins")
	}
	for pkg, want := range map[string][]string{"demo": {"demo/Greeter", "demo/Other"}, "": nil, "dem": nil} {
		got, ok := p.Classes(pkg)
		if !slices.Equal(got, want) || ok != (pkg != "dem") {
			t.Errorf("Classes(%q) = %v, %v; want %v", pkg, got, ok, want)
		}
	}
	// A second compilation has its own cache, and reversed class path
	// precedence must produce the directory's definition, not the jar's.
	reversed, err := Open("", []string{classDir, jarPath})
	if err != nil {
		t.Fatal(err)
	}
	defer reversed.Close()
	info, err := reversed.Load("demo/Greeter")
	if err != nil || len(info.Fields) != 1 || info.Fields[0].Name != "SHADOW" {
		t.Fatalf("cache ignored class path precedence: %+v, %v", info, err)
	}
}

// A class of the class path hides the JDK's class of the same name, and
// the JDK has the classes that the class path lacks: a platform's jar of
// java classes stands in for the JDK's.
func TestClassPathBeforeJDK(t *testing.T) {
	home := jdk(t)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "java", "lang"), 0o755)
	shadow := classfile.NewClass(classfile.AccPublic|classfile.AccInterface|classfile.AccAbstract, "java/lang/Runnable", "java/lang/Object")
	shadow.AddField(classfile.AccPublic|classfile.AccStatic|classfile.AccFinal, "SHADOW", "I")
	os.WriteFile(filepath.Join(dir, "java", "lang", "Runnable.class"), shadow.Bytes(), 0o644)

	p, err := Open(home, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	info, err := p.Load("java/lang/Runnable")
	if err != nil || len(info.Fields) != 1 || info.Fields[0].Name != "SHADOW" || len(info.Methods) != 0 {
		t.Errorf("java/lang/Runnable is not the class path's: %+v, %v", info, err)
	}
	for _, name := range []string{"java/lang/String", "java/lang/management/ManagementFactory"} {
		if !p.Has(name) {
			t.Errorf("%s of the JDK not found", name)
		}
	}
}

// A source file's class hides a class file of the same name, and has no
// bytes.
func TestAddSource(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "demo"), 0o755)
	c := classfile.NewClass(classfile.AccPublic|classfile.AccSuper, "demo/A", "java/lang/Object")
	os.WriteFile(filepath.Join(dir, "demo", "A.class"), c.Bytes(), 0o644)
	p, err := Open("", []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// A cached binary must not hide a subsequently registered source.
	if _, err := p.Load("demo/A"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.MethodReader("demo/A"); err != nil {
		t.Fatal(err)
	}
	if p.HasSources() {
		t.Error("HasSources before AddSource")
	}
	for _, name := range []string{"demo/A", "src/B"} {
		p.AddSource(name, func() (*classfile.Info, error) { return &classfile.Info{Name: name, Super: "java/lang/Object"}, nil }, nil)
	}
	if !p.HasSources() || !p.Has("src/B") || !p.HasPackage("src") || !p.IsSource("demo/A") {
		t.Error("source classes not indexed")
	}
	info, err := p.Load("demo/A")
	if err != nil || info.Name != "demo/A" || len(info.Methods) != 0 {
		t.Errorf("Load(demo/A) = %+v, %v; want the source's", info, err)
	}
	if _, err := p.Bytes("src/B"); err == nil {
		t.Error("Bytes of a source class: no error")
	}
	if _, err := p.MethodReader("demo/A"); err == nil {
		t.Error("MethodReader of a source class: no error")
	}
}

func TestOverlay(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "demo"), 0o755)
	for _, n := range []string{"A", "C"} {
		c := classfile.NewClass(classfile.AccPublic|classfile.AccSuper, "demo/"+n, "java/lang/Object")
		os.WriteFile(filepath.Join(dir, "demo", n+".class"), c.Bytes(), 0o644)
	}
	p, err := Open("", []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	before, _ := p.Classes("demo")
	o := p.Overlay()
	for _, name := range []string{"demo/A", "demo/B", "src/D"} {
		o.AddSource(name, func() (*classfile.Info, error) { return &classfile.Info{Name: name, Super: "java/lang/Object"}, nil }, nil)
	}
	if p.HasSources() || p.Has("demo/B") || p.HasPackage("src") || p.IsSource("demo/A") {
		t.Error("overlay sources leaked into the base")
	}
	if !o.HasSources() || !o.Has("demo/B") || !o.Has("demo/C") || !o.HasPackage("src") || !o.HasPackage("demo") || !o.IsSource("demo/A") || o.IsSource("demo/C") {
		t.Error("overlay doesn't see its sources and the base's classes")
	}
	if got, _ := o.Classes("demo"); !slices.Equal(got, []string{"demo/A", "demo/B", "demo/C"}) {
		t.Errorf("overlay Classes(demo) = %v", got)
	}
	if got, _ := p.Classes("demo"); !slices.Equal(got, before) {
		t.Errorf("base Classes(demo) = %v, want %v", got, before)
	}
	if got := o.Package("demo"); !slices.Equal(got, []string{"demo/A", "demo/B", "demo/C"}) {
		t.Errorf("overlay Package(demo) = %v", got)
	}
	if got := p.Package("demo"); !slices.Equal(got, []string{"demo/A", "demo/C"}) {
		t.Errorf("base Package(demo) = %v", got)
	}
	if info, err := o.Load("demo/A"); err != nil || info.Access != 0 {
		t.Errorf("overlay Load(demo/A) = %+v, %v; want the source's", info, err)
	}
	if info, err := p.Load("demo/A"); err != nil || info.Access == 0 {
		t.Errorf("base Load(demo/A) = %+v, %v; want the class file's", info, err)
	}
	if _, err := o.Bytes("demo/C"); err != nil {
		t.Errorf("overlay Bytes(demo/C): %v", err)
	}
	if _, err := o.MethodReader("demo/C"); err != nil {
		t.Errorf("overlay MethodReader(demo/C): %v", err)
	}
	if o.Len() != p.Len()+3 {
		t.Errorf("overlay Len = %d, base %d", o.Len(), p.Len())
	}
	o.Close()
	if _, err := p.Bytes("demo/C"); err != nil {
		t.Errorf("base after overlay Close: %v", err)
	}
}

func TestModuleHidden(t *testing.T) {
	p, err := Open(jdk(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, tt := range []struct {
		name, module string
		hidden       bool
	}{
		{"java/util/List", "java.base", false},
		{"sun/misc/Unsafe", "jdk.unsupported", false}, // exported
		{"sun/awt/image/ImageDecoder", "java.desktop", true},
		{"jdk/internal/misc/Unsafe", "java.base", true}, // exported to named modules only
		{"java/awt/Image", "java.desktop", false},
	} {
		module, hidden := p.ModuleHidden(tt.name)
		if hidden != tt.hidden || hidden && module != tt.module {
			t.Errorf("ModuleHidden(%s) = %q, %v; want %q, %v", tt.name, module, hidden, tt.module, tt.hidden)
		}
	}
}

// The indexes over the JDK's classes and an entry's, which hides some of
// them, answer as the names do: Classes, Package, Has, HasPackage and
// MayHave, with the JDK indexed apart and the indexes built by Warm.
func TestIndexes(t *testing.T) {
	home := jdk(t)
	dir := t.TempDir()
	var own []string
	for _, name := range []string{"java/lang/Runnable", "java/lang/Mine", "java/lang/Mine$Inner", "demo/A", "demo/A$B", "demo/package-info", "demo/sub/C", "Root"} {
		c := classfile.NewClass(classfile.AccPublic|classfile.AccSuper, name, "java/lang/Object")
		path := filepath.Join(dir, filepath.FromSlash(name)+".class")
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, c.Bytes(), 0o644)
		own = append(own, name)
	}
	jdkOnly, err := Open(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer jdkOnly.Close()
	p, err := Open(home, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	p.Warm()

	names := map[string]bool{}
	jdkOnly.eachName(func(n string) { names[n] = true })
	for _, n := range own {
		names[n] = true
	}
	if p.Len() != len(names) {
		t.Errorf("Len() = %d, want %d", p.Len(), len(names))
	}
	if !p.Duplicated("java/lang/Runnable") || p.Duplicated("java/lang/Mine") || p.Duplicated("java/lang/String") {
		t.Error("Duplicated is wrong")
	}
	if e, _ := p.lookup("java/lang/Runnable"); e.src == nil || e.path == "" {
		t.Error("java/lang/Runnable is not the entry's")
	}
	byPkg := map[string][]string{}
	top := map[string][]string{}
	all := map[string]bool{}
	for n := range names {
		pkg, rel := "", n
		if i := strings.LastIndexByte(n, '/'); i >= 0 {
			pkg, rel = n[:i], n[i+1:]
		}
		byPkg[pkg] = append(byPkg[pkg], n)
		if !strings.Contains(rel, "$") && rel != "module-info" && rel != "package-info" {
			top[pkg] = append(top[pkg], n)
		}
		for q := pkg; ; q = q[:strings.LastIndexByte(q, '/')] {
			all[q] = true
			if !strings.Contains(q, "/") {
				all[""] = true
				break
			}
		}
		if !p.Has(n) || !p.MayHave(Hash(n)) {
			t.Fatalf("%s: not found", n)
		}
	}
	for pkg := range all {
		want := top[pkg]
		slices.Sort(want)
		if got, ok := p.Classes(pkg); !ok || !slices.Equal(got, want) {
			t.Fatalf("Classes(%q) = %d names, %v; want %d", pkg, len(got), ok, len(want))
		}
		want = byPkg[pkg]
		slices.Sort(want)
		if got := p.Package(pkg); !slices.Equal(got, want) {
			t.Fatalf("Package(%q) = %d names; want %d", pkg, len(got), len(want))
		}
		if len(byPkg[pkg]) > 0 != p.HasPackage(pkg) {
			t.Fatalf("HasPackage(%q) = %v", pkg, p.HasPackage(pkg))
		}
	}
	if _, ok := p.Classes("nope"); ok || p.Has("java/lang/Nope") || p.HasPackage("nope") {
		t.Error("found what isn't there")
	}
}

func TestLayer(t *testing.T) {
	home := jdk(t)
	tmp := t.TempDir()
	greeter := classfile.NewClass(classfile.AccPublic|classfile.AccSuper, "demo/Greeter", "java/lang/Object")
	jarPath := filepath.Join(tmp, "demo.jar")
	f, err := os.Create(jarPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("demo/Greeter.class")
	w.Write(greeter.Bytes())
	w, _ = zw.Create("META-INF/demo.kotlin_module")
	w.Write([]byte("demo"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()

	// A module's output: a class the jar also has, which the jar's hides,
	// and classes and a module file of its own.
	dir := filepath.Join(tmp, "classes")
	os.MkdirAll(filepath.Join(dir, "demo"), 0o755)
	os.MkdirAll(filepath.Join(dir, "lib", "sub"), 0o755)
	os.MkdirAll(filepath.Join(dir, "META-INF"), 0o755)
	shadow := classfile.NewClass(classfile.AccPublic, "demo/Greeter", "java/lang/Object")
	os.WriteFile(filepath.Join(dir, "demo", "Greeter.class"), shadow.Bytes(), 0o644)
	for _, n := range []string{"lib/Thing", "lib/sub/Other"} {
		c := classfile.NewClass(classfile.AccPublic|classfile.AccSuper, n, "demo/Greeter")
		os.WriteFile(filepath.Join(dir, n+".class"), c.Bytes(), 0o644)
	}
	os.WriteFile(filepath.Join(dir, "META-INF", "lib.kotlin_module"), []byte("lib"), 0o644)

	base, err := Open(home, []string{jarPath})
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	whole, err := Open(home, []string{jarPath, dir})
	if err != nil {
		t.Fatal(err)
	}
	defer whole.Close()

	l, err := base.Layer([]string{dir}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if l.Len() != whole.Len() {
		t.Errorf("layer Len = %d, Open of both = %d", l.Len(), whole.Len())
	}
	for _, name := range []string{"demo/Greeter", "lib/Thing", "lib/sub/Other", "java/lang/Object"} {
		if !l.Has(name) {
			t.Errorf("layer doesn't have %s", name)
		}
	}
	if base.Has("lib/Thing") || base.HasPackage("lib") {
		t.Error("the layer's classes leaked into its base")
	}
	if info, err := l.Load("demo/Greeter"); err != nil || info.Access&classfile.AccSuper == 0 {
		t.Errorf("layer Load(demo/Greeter) = %+v, %v; want the jar's", info, err)
	}
	if !l.Duplicated("demo/Greeter") || l.Duplicated("lib/Thing") || base.Duplicated("demo/Greeter") {
		t.Error("Duplicated: want only the layer's demo/Greeter")
	}
	if !l.Own("lib/Thing") || l.Own("demo/Greeter") || l.Own("java/lang/Object") || base.Own("demo/Greeter") {
		t.Error("Own: want only the layer's own classes")
	}
	if got := l.OwnPackages(); !slices.Equal(got, []string{"lib", "lib/sub"}) {
		t.Errorf("OwnPackages = %v", got)
	}
	if base.OwnPackages() != nil {
		t.Error("OwnPackages of a path that isn't a layer")
	}
	if !l.Friend("lib/Thing") || l.Friend("demo/Greeter") {
		t.Error("Friend: want the friend directory's classes")
	}
	if got, _ := l.Classes("lib"); !slices.Equal(got, []string{"lib/Thing"}) {
		t.Errorf("layer Classes(lib) = %v", got)
	}
	if got := l.Resources(".kotlin_module"); !slices.Equal(got, whole.Resources(".kotlin_module")) {
		t.Errorf("layer Resources = %v, Open of both = %v", got, whole.Resources(".kotlin_module"))
	}
	own, err := l.OwnResources(".kotlin_module")
	if err != nil || len(own) != 1 || len(own["META-INF/lib.kotlin_module"]) != 1 || string(own["META-INF/lib.kotlin_module"][0]) != "lib" {
		t.Errorf("OwnResources = %q, %v", own, err)
	}
	if got := base.Resources(".kotlin_module"); !slices.Equal(got, []string{"META-INF/demo.kotlin_module"}) {
		t.Errorf("base Resources after Layer = %v", got)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := base.Bytes("demo/Greeter"); err != nil {
		t.Errorf("base after layer Close: %v", err)
	}
	if _, err := l.Layer([]string{dir}); err != ErrLayer {
		t.Errorf("Layer of a layer: %v, want ErrLayer", err)
	}

	// A class of the JDK's in a layer is ErrLayer: on a path of its own
	// it would hide the JDK's.
	jdkDir := filepath.Join(tmp, "jdk")
	os.MkdirAll(filepath.Join(jdkDir, "java", "lang"), 0o755)
	obj := classfile.NewClass(classfile.AccPublic, "java/lang/Object", "")
	os.WriteFile(filepath.Join(jdkDir, "java", "lang", "Object.class"), obj.Bytes(), 0o644)
	if _, err := base.Layer([]string{jdkDir}); err != ErrLayer {
		t.Errorf("Layer over a JDK class: %v, want ErrLayer", err)
	}
	if _, err := base.Layer([]string{filepath.Join(tmp, "missing")}); err == nil {
		t.Error("Layer of a missing entry: no error")
	}
}

// The classes of a jar or a directory with a module-info.class at its root
// are in its module, whose annotations Module returns; those of one
// without, and the sources', unless AddSource gives one, are in none.
func TestModule(t *testing.T) {
	mi := classfile.NewClass(0x8000, "module-info", "") // ACC_MODULE
	mi.Annotate(classfile.Annotation{Type: "Lorg/jspecify/annotations/NullMarked;"}, true)
	class := func(name string) []byte {
		return classfile.NewClass(classfile.AccPublic|classfile.AccSuper, name, "java/lang/Object").Bytes()
	}
	tmp := t.TempDir()
	modDir, plainDir := filepath.Join(tmp, "mod"), filepath.Join(tmp, "plain")
	for dir, files := range map[string]map[string][]byte{
		modDir:   {"module-info.class": mi.Bytes(), "m/A.class": class("m/A")},
		plainDir: {"p/B.class": class("p/B")},
	} {
		for name, data := range files {
			os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
			os.WriteFile(filepath.Join(dir, name), data, 0o644)
		}
	}
	jarPath := filepath.Join(tmp, "mod.jar")
	f, err := os.Create(jarPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, data := range map[string][]byte{"module-info.class": mi.Bytes(), "j/C.class": class("j/C")} {
		w, _ := zw.Create(name)
		w.Write(data)
	}
	zw.Close()
	f.Close()
	p, err := Open("", []string{modDir, plainDir, jarPath})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	src := NewSourceModule(func() (*classfile.Info, error) { return &classfile.Info{Name: "module-info", NullMarked: -1}, nil })
	p.AddSource("s/D", func() (*classfile.Info, error) { return &classfile.Info{Name: "s/D"}, nil }, src)
	p.AddSource("s/E", func() (*classfile.Info, error) { return &classfile.Info{Name: "s/E"}, nil }, nil)
	for name, want := range map[string]int8{"m/A": 1, "j/C": 1, "s/D": -1} {
		m, err := p.Module(name)
		if err != nil || m == nil || m.NullMarked != want {
			t.Errorf("Module(%s) = %+v, %v; want NullMarked %d", name, m, err, want)
		}
	}
	for _, name := range []string{"p/B", "s/E", "missing/X"} {
		if m, err := p.Module(name); m != nil || err != nil {
			t.Errorf("Module(%s) = %+v, %v; want none", name, m, err)
		}
	}
}

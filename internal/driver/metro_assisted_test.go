package driver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// TestMetroAssistedFactories compiles a library of assisted-injected
// classes and their @AssistedFactory interfaces with kc and
// generate-factories, which writes their MetroFactory classes, the
// factories' Impl classes and Metro's metadata, and a program against it
// with kotlinc and Metro 1.6.0's plugin, if found, and with kc, and runs
// both. With kotlinc it also compiles the library with Metro, and checks
// that the public methods and the fields' types of the
// classes that Metro writes are kc's, as are their annotations Metro
// reads.
func TestMetroAssistedFactories(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	rt, _ := metroJars()
	if lib == "" || rt == "" {
		t.Skip("kotlin-stdlib.jar or Metro 1.6.0's runtime not found")
	}
	const header = "import dev.zacsweers.metro.*\n"
	const libSrc = `@Inject class Dep(val s: String)
@AssistedInject class Foo(@Assisted val x: Int, val dep: Dep, @Assisted val b: String, val p: Provider<Dep>) {
  @Inject lateinit var m: Dep
  @AssistedFactory interface Factory { fun create(b: String, x: Int): Foo }
}
@AssistedInject class Bar(@Assisted val y: Long, val dep: Dep)
@AssistedFactory fun interface BarFactory { fun make(y: Long): Bar }
@AssistedInject class Bar2(@Assisted val y: Long) { @AssistedFactory interface F { fun create(y: Long): Bar2 } }
@AssistedInject class Gen<T>(@Assisted val t: T, @Named("n") val s: String, val l: Lazy<Dep>) { @AssistedFactory interface F<T> { fun create(t: T): Gen<T> } }
@AssistedFactory interface GenInt { fun create(t: Int): Gen<Int> }
@AssistedInject class D(@Assisted val a: Int, val s: String = "def", val d: () -> Dep) { @AssistedFactory interface F { fun create(a: Int): D } }
@HasMemberInjections abstract class Base { @Inject lateinit var bs: String }
@AssistedInject class E(@Assisted val a: Int) : Base() { @AssistedFactory interface F { fun create(a: Int): E } }
@Inject class Z(val a: Dep, val b: Provider<Dep>, @Named("n") val c: String, val d: Lazy<Dep>) { @Inject lateinit var e: Dep }
`
	const appSrc = `@DependencyGraph interface G {
  val ff: Foo.Factory
  val bf: BarFactory
  val b2: Bar2.F
  val gf: Gen.F<String>
  val gi: GenInt
  val z: Z
  val e: E.F
  @Provides fun s(): String = "s"
  @Provides @Named("n") fun n(): String = "n"
}
@DependencyGraph interface H { val d: D.F
  @Provides fun dep(): Dep = Dep("h") }
fun main() {
  val g = createGraph<G>()
  val f = g.ff.create("bb", 4)
  println("${f.x} ${f.b} ${f.dep.s} ${f.p().s} ${f.m.s} ${g.bf.make(5L).y} ${g.b2.create(6L).y} ${g.gf.create("t").t} ${g.gf.create("t").s} ${g.gi.create(7).l.value.s}")
  val h = createGraph<H>().d.create(8)
  println("${g.z.c} ${g.z.d.value.s} ${g.z.e.s} ${g.e.create(2).bs} ${g.e.create(2).a} ${h.a} ${h.s} ${h.d().s}")
}
`
	const want = "4 bb s s s 5 6 t n s\nn s s s 2 8 def h\n"
	libDir, libOut := t.TempDir(), t.TempDir()
	libFile := filepath.Join(libDir, "lib.kt")
	os.WriteFile(libFile, []byte("package lib8\n"+header+libSrc), 0o644)
	if err := Compile([]string{libFile}, Options{OutDir: libOut, Jobs: 1, ClassPath: []string{lib, rt}, ModuleName: "lib", Metro: true,
		MetroOptions: map[string]string{"generate-factories": "true"}, JVMTarget: "17"}); err != nil {
		t.Fatalf("compile lib: %v", err)
	}
	for _, appCompiler := range []string{"kotlinc", "kc"} {
		t.Run(appCompiler, func(t *testing.T) {
			appOut := metroCompile(t, appCompiler, "main", "package app\n"+header+"import lib8.*\n"+appSrc, nil, []string{lib, rt, libOut})
			cp := strings.Join([]string{appOut, libOut, rt, lib}, string(os.PathListSeparator))
			out, err := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", cp, "app.MainKt").CombinedOutput()
			if err != nil {
				t.Fatalf("java: %v\n%s", err, out)
			}
			if string(out) != want {
				t.Errorf("got %q, want %q", out, want)
			}
		})
	}
	t.Run("shapes", func(t *testing.T) {
		metroOut := metroCompile(t, "kotlinc", "lib", "package lib8\n"+header+libSrc, nil, []string{lib, rt})
		for _, cls := range []string{"Foo$MetroFactory", "Foo$MetroFactory$Companion", "Foo$Factory$Impl", "Foo$Factory$Impl$Companion",
			"BarFactory$Impl", "Bar2$MetroFactory", "Bar2$F$Impl", "Gen$MetroFactory", "Gen$F$Impl", "GenInt$Impl",
			"D$MetroFactory", "D$MetroFactory$Companion", "E$MetroFactory", "Z$MetroFactory", "Z$MetroFactory$Companion"} {
			want, got := classShape(t, filepath.Join(metroOut, "lib8", cls+".class")), classShape(t, filepath.Join(libOut, "lib8", cls+".class"))
			if want != got {
				t.Errorf("%s: got\n%s\nwant\n%s", cls, got, want)
			}
		}
	})
}

// classShape describes a class file as Metro's consumers see it: its
// supertypes, the types of its fields, its non-synthetic public
// methods, and its annotations that Metro reads.
func classShape(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := classfile.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("class %s : %s %v", info.Name, info.Super, info.Interfaces))
	for _, f := range info.Fields {
		lines = append(lines, fmt.Sprintf("field %#x %s", f.Access&(classfile.AccStatic|classfile.AccPublic), f.Desc))
	}
	for _, mt := range info.Methods {
		if mt.Access&classfile.AccSynthetic != 0 || mt.Access&classfile.AccPublic == 0 || mt.Name == "<clinit>" {
			continue
		}
		lines = append(lines, fmt.Sprintf("method %#x %s%s", mt.Access&(classfile.AccStatic|classfile.AccPublic), mt.Name, mt.Desc))
	}
	if a, err := classfile.ParseAnnotated(data); err == nil {
		for _, an := range a.Class {
			if strings.Contains(an.Type, "AssistedMarker") {
				lines = append(lines, "@"+an.Type)
			}
		}
		for _, mt := range a.Methods {
			if mt.Name != "declarationMirror" {
				continue
			}
			for i, ps := range mt.Params {
				for _, an := range ps {
					if strings.HasPrefix(an.Type, "Ldev/zacsweers/metro/") {
						lines = append(lines, fmt.Sprintf("mirror param %d @%s", i, an.Type))
					}
				}
			}
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n")
}

package driver

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestMetroPrivate compiles graphs that use private @Provides functions,
// private @Inject constructors and private injected members, as Metro
// allows, of other files of the module, with kc and, if found, with
// kotlinc and Metro 1.6.0's plugin, and runs them. kc's graphs call them
// through the synthetic accessors that their owners get, as kotlinc's
// for the factories that Metro nests in them.
func TestMetroPrivate(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	rt, plugin := metroJars()
	if lib == "" || rt == "" {
		t.Skip("kotlin-stdlib.jar or Metro 1.6.0's runtime not found")
	}
	kotlinc, _ := exec.LookPath("kotlinc")
	const header = "package app\nimport dev.zacsweers.metro.*\n"
	type tc struct {
		files map[string]string
		want  string
	}
	extensions := tc{map[string]string{
		"a.kt": `@BindingContainer class CMod(private val base: Int) { @Provides private fun l(): Long = base + 1L }
@BindingContainer interface IMod { companion object { @Provides private fun f(): Float = 2f } }
interface Ext { @Provides private fun d(): Double = 1.5
  @Provides private fun String.len(): Int = length }`,
		"main.kt": `@DependencyGraph(bindingContainers = [IMod::class]) interface G : Ext { val l: Long; val f: Float; val d: Double; val i: Int
  @Provides private fun s(): String = "abc"
  @DependencyGraph.Factory interface F { fun create(@Includes c: CMod): G } }
fun main() { val g = createGraphFactory<G.F>().create(CMod(4)); println("${g.l} ${g.f} ${g.d} ${g.i}") }`,
	}, "5 2.0 1.5 3\n"}
	cases := map[string]tc{
		"graph's own provider": {map[string]string{
			"main.kt": `@DependencyGraph interface G { val s: String
  @Provides private fun s(): String = "graph" }
fun main() { println(createGraph<G>().s) }`,
		}, "graph\n"},
		"object container": {map[string]string{
			"a.kt": `@BindingContainer object C { @Provides private fun s(): String = "container" }`,
			"main.kt": `@DependencyGraph(bindingContainers = [C::class]) interface G { val s: String }
fun main() { println(createGraph<G>().s) }`,
		}, "container\n"},
		"contributed container": {map[string]string{
			"a.kt": `@ContributesTo(AppScope::class) @BindingContainer object C { @Provides private fun s(): String = "contributed" }`,
			"main.kt": `@DependencyGraph(AppScope::class) interface G { val s: String }
fun main() { println(createGraph<G>().s) }`,
		}, "contributed\n"},
		"class, companion and interface containers": extensions,
		"defaults and scopes": {map[string]string{
			"a.kt": `@BindingContainer object M { @Provides private fun s(@Named("n") n: Int = 5): String = "n=$n"
  @SingleIn(AppScope::class) @Provides private fun counter(): Long = (c++).toLong() }
var c = 0L`,
			"main.kt": `@DependencyGraph(AppScope::class, bindingContainers = [M::class]) interface G { val s: String; val l: Long; val l2: Long; val e: E.F }
@GraphExtension interface E { val s: String; val p: Provider<Long>
  @GraphExtension.Factory interface F { fun create(): E } }
fun main() { val g = createGraph<G>(); println("${g.s} ${g.l} ${g.l2} ${g.e.create().s} ${g.e.create().p()}") }`,
		}, "n=5 0 0 n=5 0\n"},
		"constructors": {map[string]string{
			"a.kt": `class Dep @Inject private constructor() { override fun toString() = "dep" }
class Sec private constructor(val s: String) { @Inject private constructor(n: Int) : this("sec$n") }
@SingleIn(AppScope::class) class Scoped @Inject private constructor() { val id = count++ }
var count = 0
class Foo @AssistedInject private constructor(@Assisted val x: Int, val s: String) { @AssistedFactory interface Fac { fun create(x: Int): Foo } }`,
			"main.kt": `@DependencyGraph(AppScope::class) interface G { val dep: Dep; val sec: Sec; val sc: Scoped; val sc2: Scoped; val f: Foo.Fac
  @Provides private fun n(): Int = 7
  @Provides private fun s(): String = "s" }
fun main() { val g = createGraph<G>(); val f = g.f.create(3); println("${g.dep} ${g.sec.s} ${g.sc.id} ${g.sc2.id} ${f.x}${f.s}") }`,
		}, "dep sec7 0 0 3s\n"},
		"members": {map[string]string{
			"a.kt": `@HasMemberInjections open class Base { @Inject private lateinit var b: String
  @Inject private var opt: Int? = null
  @Inject private fun setUp(l: Long) { log += "base $l;" }
  var log = ""
  fun base() = "$b/$opt/$log" }`,
			"b.kt": `@Inject class Child : Base() { @Inject private lateinit var c: String
  fun all() = base() + c }`,
			"main.kt": `@DependencyGraph interface G { val child: Child; fun inject(b: Base); val inj: MembersInjector<Child>
  @Provides private fun s(): String = "s"
  @Provides private fun i(): Int? = 1
  @Provides private fun l(): Long = 2L }
fun main() { val g = createGraph<G>(); println(g.child.all()); val b = Base(); g.inject(b); println(b.base()); val c = Child(); g.inj.injectMembers(c); println(c.all()) }`,
		}, "s/1/base 2;s\ns/1/base 2;\ns/1/base 2;s\n"},
	}
	for _, name := range slices.Sorted(maps.Keys(cases)) {
		c := cases[name]
		for _, compiler := range []string{"kc", "kotlinc"} {
			t.Run(name+"/"+compiler, func(t *testing.T) {
				if compiler == "kotlinc" && (kotlinc == "" || plugin == "") {
					t.Skip("kotlinc or Metro 1.6.0's compiler plugin not found")
				}
				dir, out := t.TempDir(), t.TempDir()
				var files []string
				for _, f := range slices.Sorted(maps.Keys(c.files)) {
					path := filepath.Join(dir, f)
					os.WriteFile(path, []byte(header+c.files[f]+"\n"), 0o644)
					files = append(files, path)
				}
				if compiler == "kc" {
					if err := Compile(files, Options{OutDir: out, Jobs: 1, ClassPath: []string{lib, rt}, ModuleName: "app", Metro: true, JVMTarget: "17"}); err != nil {
						t.Fatalf("compile: %v", err)
					}
				} else {
					args := append([]string{"-nowarn", "-jvm-target", "17", "-Xplugin=" + plugin, "-module-name", "app", "-cp", rt, "-d", out}, files...)
					if b, err := compileKotlinc(t, kotlinc, nil, args...); err != nil {
						t.Fatalf("kotlinc: %v\n%s", err, b)
					}
				}
				runMetroMain(t, java, "app.MainKt", []string{out, rt, lib}, c.want)
			})
		}
	}
	t.Run("interface providers without JVM default methods", func(t *testing.T) {
		dir, out := t.TempDir(), t.TempDir()
		var files []string
		for _, f := range slices.Sorted(maps.Keys(extensions.files)) {
			path := filepath.Join(dir, f)
			os.WriteFile(path, []byte(header+extensions.files[f]+"\n"), 0o644)
			files = append(files, path)
		}
		if err := Compile(files, Options{OutDir: out, Jobs: 1, ClassPath: []string{lib, rt}, ModuleName: "app", Metro: true, JVMTarget: "17", NoJVMDefault: true}); err != nil {
			t.Fatalf("compile: %v", err)
		}
		runMetroMain(t, java, "app.MainKt", []string{out, rt, lib}, extensions.want)
	})
	t.Run("private provider property", func(t *testing.T) {
		// Metro's PROVIDES_PROPERTIES_CANNOT_BE_PRIVATE, at the modifier.
		file := filepath.Join(t.TempDir(), "main.kt")
		os.WriteFile(file, []byte(header+"@BindingContainer object M {\n  @Provides private val s: String get() = \"s\" }\n@DependencyGraph(bindingContainers = [M::class]) interface G { val s: String }\n"), 0o644)
		err := Compile([]string{file}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, rt}, Metro: true})
		if want := "4:13: `@Provides` properties cannot be private yet."; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	})
	t.Run("private provider properties", func(t *testing.T) {
		// Metro's option enable-private-provider-properties, which its
		// Gradle plugin turns on for Kotlin 2.4.20 and later, as in its box
		// test PrivateProvidesProperties: in interfaces, through getters
		// and their annotations, abstract classes, with backing fields,
		// objects, classes, companion objects, and extensions.
		const src = `@Qualifier annotation class StringValue
@Qualifier annotation class IntValue
@Qualifier annotation class LongValue
@Qualifier annotation class Ext
interface Providers {
  @Provides @StringValue private val providedString: String get() = "Hello"
  @get:Provides @get:IntValue private val providedInt: Int get() = 42
  @Provides @Ext private val String.len: Int get() = length }
abstract class FieldProviders { @Provides @LongValue private val providedLong: Long = 3L }
@BindingContainer object Obj { @Provides private val d: Double = 1.5 }
@BindingContainer class Cls(private val base: Int) { @Provides private val f: Float get() = base + 0.5f }
@BindingContainer interface Comp { companion object { @Provides private val c: Char get() = 'c' } }
@DependencyGraph(bindingContainers = [Obj::class, Comp::class])
abstract class AppGraph : FieldProviders(), Providers {
  @StringValue abstract val string: String
  @IntValue abstract val int: Int
  @LongValue abstract val long: Long
  @Ext abstract val ext: Int
  abstract val d: Double
  abstract val f: Float
  abstract val c: Char
  @Provides fun plain(): String = "abcd"
  @DependencyGraph.Factory interface F { fun create(@Includes cls: Cls): AppGraph } }
fun main() {
  val g = createGraphFactory<AppGraph.F>().create(Cls(2))
  println("${g.string} ${g.int} ${g.long} ${g.ext} ${g.d} ${g.f} ${g.c}") }
`
		for _, compiler := range []string{"kc", "kotlinc"} {
			t.Run(compiler, func(t *testing.T) {
				out := metroCompile(t, compiler, "app", header+src, map[string]string{"enable-private-provider-properties": "true"}, []string{lib, rt})
				runMetroMain(t, java, "app.AppKt", []string{out, rt, lib}, "Hello 42 3 4 1.5 2.5 c\n")
			})
		}
	})
}

// TestMetroPrivateClassPath compiles a library whose private @Provides
// functions, @Inject constructors and injected members a graph uses, with
// kotlinc and Metro 1.6.0's plugin or with kc and generate-factories, and
// a program against it with kc and kotlinc, and runs the programs. kc's
// graphs call the static functions of the factories and members
// injectors that either compiler wrote for them.
func TestMetroPrivateClassPath(t *testing.T) {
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
	const libSrc = `@BindingContainer object ObjMod { @Provides private fun s(): String = "obj" }
@BindingContainer class ClsMod(val n: Int) { @Provides private fun l(i: Int): Long = i.toLong() * n }
@BindingContainer object Ext { @Provides private fun withDefault(n: Short = 3): Byte = n.toByte() }
@BindingContainer class Holder { companion object { @Provides private fun c(): Char = 'c' } }
@ContributesTo(AppScope::class) @BindingContainer object Contributed {
  @Provides @IntoSet private fun one(): Float = 1f
  @Provides @SingleIn(AppScope::class) @Named("x") private fun x(): String = "xx" }
class Dep @Inject private constructor(val s: String) { override fun toString() = "Dep($s)" }
class Asst @AssistedInject private constructor(@Assisted val a: Int, val s: String) {
  @AssistedFactory interface F { fun create(a: Int): Asst }
  override fun toString() = "Asst($a,$s)" }
@HasMemberInjections open class Svc {
  @Inject private lateinit var s: String
  @Inject @Named("x") private lateinit var q: String
  private var dep: Dep? = null
  @Inject private fun setDep(d: Dep) { dep = d }
  fun show() = "$s/$q/$dep" }
`
	const appSrc = `class Sub : Svc()
@DependencyGraph(AppScope::class, bindingContainers = [ObjMod::class, Ext::class, Holder::class]) interface G {
  val s: String; val l: Long; val b: Byte; val c: Char; val fs: Set<Float>; val dep: Dep; val f: Asst.F
  fun inject(x: Svc)
  fun injectSub(x: Sub)
  @Provides fun i(): Int = 4
  @DependencyGraph.Factory interface F { fun create(@Includes m: ClsMod): G } }
fun main() {
  val g = createGraphFactory<G.F>().create(ClsMod(3))
  val svc = Svc(); g.inject(svc)
  val sub = Sub(); g.injectSub(sub)
  println("${g.s} ${g.l} ${g.b} ${g.c} ${g.fs} ${g.dep} ${g.f.create(2)}")
  println("${svc.show()} ${sub.show()}")
}
`
	const want = "obj 12 3 c [1.0] Dep(obj) Asst(2,obj)\nobj/xx/Dep(obj) obj/xx/Dep(obj)\n"
	for _, libCompiler := range []string{"kotlinc", "kc"} {
		t.Run("lib by "+libCompiler, func(t *testing.T) {
			var options map[string]string
			if libCompiler == "kc" {
				options = map[string]string{"generate-factories": "true"}
			}
			libOut := metroCompile(t, libCompiler, "lib", "package lib\n"+header+libSrc, options, []string{lib, rt})
			for _, appCompiler := range []string{"kc", "kotlinc"} {
				t.Run("app by "+appCompiler, func(t *testing.T) {
					appOut := metroCompile(t, appCompiler, "app", "package app\n"+header+"import lib.*\n"+appSrc, nil, []string{lib, rt, libOut})
					runMetroMain(t, java, "app.AppKt", []string{appOut, libOut, rt, lib}, want)
				})
			}
		})
	}
	t.Run("private provider properties", func(t *testing.T) {
		// Metro's box test PrivateProvidesPropertiesInOtherModule, with a
		// binding container's and a public one: kc's generate-factories
		// writes the factories, and the metadata that names them, of
		// classes that aren't binding containers too, as Metro.
		options := map[string]string{"enable-private-provider-properties": "true"}
		const libSrc = `@Qualifier annotation class StringValue
@Qualifier annotation class IntValue
@Qualifier annotation class LongValue
interface Providers {
  @Provides @StringValue private val providedString: String get() = "Hello"
  @get:Provides @get:IntValue private val providedInt: Int get() = 42
  @Provides @Named("pub") val pub: String get() = "pub" }
abstract class FieldProviders { @Provides @LongValue private val providedLong: Long = 3L }
@BindingContainer object Obj { @Provides private val d: Double = 1.5 }
`
		const appSrc = `@DependencyGraph(bindingContainers = [Obj::class])
abstract class AppGraph : FieldProviders(), Providers {
  @StringValue abstract val string: String
  @IntValue abstract val int: Int
  @LongValue abstract val long: Long
  abstract val d: Double
  @Named("pub") abstract val p: String }
fun main() { val g = createGraph<AppGraph>(); println("${g.string} ${g.int} ${g.long} ${g.d} ${g.p}") }
`
		for _, libCompiler := range []string{"kotlinc", "kc"} {
			t.Run("lib by "+libCompiler, func(t *testing.T) {
				libOptions := options
				if libCompiler == "kc" {
					libOptions = map[string]string{"enable-private-provider-properties": "true", "generate-factories": "true"}
				}
				libOut := metroCompile(t, libCompiler, "lib", "package lib\n"+header+libSrc, libOptions, []string{lib, rt})
				for _, appCompiler := range []string{"kc", "kotlinc"} {
					t.Run("app by "+appCompiler, func(t *testing.T) {
						appOut := metroCompile(t, appCompiler, "app", "package app\n"+header+"import lib.*\n"+appSrc, options, []string{lib, rt, libOut})
						runMetroMain(t, java, "app.AppKt", []string{appOut, libOut, rt, lib}, "Hello 42 3 1.5 pub\n")
					})
				}
			})
		}
	})
	t.Run("private extension provider property", func(t *testing.T) {
		// One with a receiver, whose qualifier is its getter's parameter's,
		// as in Metro's box test PrivateExtensionPropertyProvidersInOtherModule
		// without its context parameter. kc's generate-factories writes no
		// factory for it.
		options := map[string]string{"enable-private-provider-properties": "true"}
		libOut := metroCompile(t, "kotlinc", "lib", "package lib\n"+header+`interface Providers {
  @Provides @Named("ext") private val @receiver:Named("name") String.ext: String get() = "<$this>" }
`, options, []string{lib, rt})
		appOut := metroCompile(t, "kc", "app", "package app\n"+header+`import lib.*
@DependencyGraph interface AppGraph : Providers { @Named("ext") val ext: String
  @Provides @Named("name") fun name(): String = "name" }
fun main() { println(createGraph<AppGraph>().ext) }
`, options, []string{lib, rt, libOut})
		runMetroMain(t, java, "app.AppKt", []string{appOut, libOut, rt, lib}, "<name>\n")
	})
	t.Run("interface and extension providers", func(t *testing.T) {
		// Private @Provides that kc's generate-factories writes no factory
		// for: an extension, and one of an interface that a graph extends,
		// whose qualifier and scope apply, as in Metro's box test
		// ExplicitlyPrivateProviderAnnotationsArePropagated.
		libOut := metroCompile(t, "kotlinc", "lib", "package lib\n"+header+`private var count = 0L
interface Base { @Named("Hi") @SingleIn(AppScope::class) @Provides private fun provideLong(): Long = count++ }
@BindingContainer object Ext { @Provides private fun Int.ext(@Named("x") s: String): Short = (this + s.length).toShort() }
`, nil, []string{lib, rt})
		appOut := metroCompile(t, "kc", "app", "package app\n"+header+`import lib.*
@DependencyGraph(AppScope::class, bindingContainers = [Ext::class]) interface G : Base { @Named("Hi") val l: Long; val sh: Short
  @Provides fun i(): Int = 4
  @Provides @Named("x") fun x(): String = "xx" }
fun main() { val g = createGraph<G>(); println("${g.l} ${g.l} ${g.sh}") }
`, nil, []string{lib, rt, libOut})
		runMetroMain(t, java, "app.AppKt", []string{appOut, libOut, rt, lib}, "0 0 6\n")
	})
}

// runMetroMain runs class main with the class path cp, verifying its
// classes, and checks its output.
func runMetroMain(t *testing.T, java, main string, cp []string, want string) {
	t.Helper()
	out, err := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", strings.Join(cp, string(os.PathListSeparator)), main).CombinedOutput()
	if err != nil {
		t.Fatalf("java: %v\n%s", err, out)
	}
	if string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

package driver

import (
	"os/exec"
	"testing"
)

// TestMetroGenerateAssistedFactories compiles programs with Metro's option
// generate-assisted-factories, with kc and with kotlinc and Metro 1.6.0's
// plugin, and runs them, as Metro's box tests with
// GENERATE_ASSISTED_FACTORIES: an assisted-injected class without a nested
// Factory gets one, which the program names, whose function keeps the
// assisted parameters' default values and identifiers. A library's,
// compiled by either, is a graph's in another module too.
func TestMetroGenerateAssistedFactories(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	rt, _ := metroJars()
	if lib == "" || rt == "" {
		t.Skip("kotlin-stdlib.jar or Metro 1.6.0's runtime not found")
	}
	options := map[string]string{"generate-assisted-factories": "true"}
	const header = "import dev.zacsweers.metro.*\n"
	const src = `@AssistedInject class Basic(@Assisted val count: Int, val message: String) { fun call() = message + count }
@AssistedFactory fun interface BasicFactory { fun create(count: Int): Basic }
@AssistedInject class WithDefault(@Assisted val count: Int = 2, val message: String)
@AssistedInject class Later(val n: Int, @Assisted val text: String) {
  fun template() = text + n
  @AssistedFactory interface Factory { fun create(@Assisted text: String): Later } }
class Sec(val a: String, val b: Int) {
  @AssistedInject constructor(@Assisted b: Int, @Assisted c: Int = 4, s: String) : this(s, b + c) }
@DependencyGraph interface AppGraph {
  val basic: Basic.Factory
  val custom: BasicFactory
  val withDefault: WithDefault.Factory
  val later: Later.Factory
  val sec: Sec.Factory
  @Provides val string: String get() = "Hello, "
  @Provides val int: Int get() = 7 }
fun main() {
  val g = createGraph<AppGraph>()
  val f: Basic.Factory = Basic.Factory { Basic(it, "sam ") }
  println("${g.basic.create(2).call()} ${g.custom.create(3).call()} ${f.create(1).call()} ${g.withDefault.create().count} ${g.withDefault.create(count = 5).count} ${g.later.create("hi ").template()}")
  val s = g.sec.create(c = 1, b = 2); val s2 = g.sec.create(b = 1)
  println("${s.a}${s.b} ${s2.b}") }
`
	const want = "Hello, 2 Hello, 3 sam 1 2 5 hi 7\nHello, 3 5\n"
	for _, compiler := range []string{"kc", "kotlinc"} {
		t.Run(compiler, func(t *testing.T) {
			out := metroCompile(t, compiler, "app", "package app\n"+header+src, options, []string{lib, rt})
			runMetroMain(t, java, "app.AppKt", []string{out, rt, lib}, want)
		})
	}
	t.Run("dagger identifiers", func(t *testing.T) {
		// DefaultAssistedFactoryWithCustomIdentifiers.
		_, api := metroInteropJars()
		if api == nil {
			t.Skip("Dagger not found")
		}
		opts := map[string]string{"generate-assisted-factories": "true", "interop-include-dagger-annotations": "true"}
		const src = `@Suppress("DEPRECATION") @AssistedInject
class ExampleClass(@dagger.assisted.Assisted("1") val count1: Int, @dagger.assisted.Assisted("2") val count2: Int, val message: String) {
  fun call(): String = message + count1 + " " + count2 }
@DependencyGraph interface AppGraph { val factory: ExampleClass.Factory
  @Provides val string: String get() = "Hello, " }
fun main() { println(createGraph<AppGraph>().factory.create(count2 = 3, count1 = 2).call()) }
`
		for _, compiler := range []string{"kc", "kotlinc"} {
			t.Run(compiler, func(t *testing.T) {
				cp := append([]string{lib, rt}, api...)
				out := metroCompile(t, compiler, "app", "package app\n"+header+src, opts, cp)
				runMetroMain(t, java, "app.AppKt", append([]string{out}, cp...), "Hello, 2 3\n")
			})
		}
	})
	t.Run("class path", func(t *testing.T) {
		const libSrc = `@AssistedInject class Foo(@Assisted val x: Int, val s: String)`
		const appSrc = `import lib.*
@DependencyGraph interface AppGraph { val f: Foo.Factory
  @Provides fun s(): String = "s" }
fun main() { val foo = createGraph<AppGraph>().f.create(3); println("${foo.x}${foo.s}") }
`
		for _, libCompiler := range []string{"kotlinc", "kc"} {
			t.Run("lib by "+libCompiler, func(t *testing.T) {
				libOptions := options
				if libCompiler == "kc" {
					libOptions = map[string]string{"generate-assisted-factories": "true", "generate-factories": "true"}
				}
				libOut := metroCompile(t, libCompiler, "lib", "package lib\n"+header+libSrc, libOptions, []string{lib, rt})
				for _, appCompiler := range []string{"kc", "kotlinc"} {
					t.Run("app by "+appCompiler, func(t *testing.T) {
						appOut := metroCompile(t, appCompiler, "app", "package app\n"+header+appSrc, nil, []string{lib, rt, libOut})
						runMetroMain(t, java, "app.AppKt", []string{appOut, libOut, rt, lib}, "3s\n")
					})
				}
			})
		}
	})
}

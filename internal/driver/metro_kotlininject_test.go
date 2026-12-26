package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// kotlinInjectJars returns the jars of kotlin-inject 0.9.0's and
// kotlin-inject-anvil 0.1.7's runtimes, from KC_KOTLIN_INJECT_CP or
// Gradle's cache, or nil.
func kotlinInjectJars() []string {
	if cp := os.Getenv("KC_KOTLIN_INJECT_CP"); cp != "" {
		return filepath.SplitList(cp)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var out []string
	for _, jar := range []string{
		"me.tatarka.inject/kotlin-inject-runtime-jvm/0.9.0/*/kotlin-inject-runtime-jvm-0.9.0.jar",
		"software.amazon.lastmile.kotlin.inject.anvil/runtime-jvm/0.1.7/*/runtime-jvm-0.1.7.jar",
	} {
		jars, _ := filepath.Glob(filepath.Join(home, ".gradle/caches/modules-2/files-2.1", jar))
		if len(jars) == 0 {
			return nil
		}
		out = append(out, jars[0])
	}
	return out
}

// TestMetroKotlinInject compiles programs that use kotlin-inject's
// annotations with interop-include-kotlin-inject-annotations, and
// kotlin-inject-anvil's with interop-include-kotlin-inject-anvil-annotations,
// with kc and with kotlinc and Metro 1.6.0's plugin, and with kc against a
// library of either, and runs them, as Metro's sample
// customAnnotations-kotlinInject and its box tests with WITH_KI_ANVIL:
// @Component is a graph, @Inject, @Provides, @Assisted, @Qualifier and
// @Scope play their Metro roles, and kotlin-inject-anvil's contributions,
// with multibinding = true into a set, @MergeComponent and @Origin are
// Metro's.
func TestMetroKotlinInject(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	rt, _ := metroJars()
	ki := kotlinInjectJars()
	if lib == "" || rt == "" || ki == nil {
		t.Skip("kotlin-stdlib.jar, Metro 1.6.0's runtime or kotlin-inject not found")
	}
	kiOpts := map[string]string{"interop-include-kotlin-inject-annotations": "true"}
	kiaOpts := map[string]string{"interop-include-kotlin-inject-anvil-annotations": "true"}
	const header = "import dev.zacsweers.metro.AppScope\nimport dev.zacsweers.metro.AssistedFactory\nimport dev.zacsweers.metro.AssistedInject\nimport dev.zacsweers.metro.DependencyGraph\n" +
		"import dev.zacsweers.metro.createGraph\nimport dev.zacsweers.metro.createGraphFactory\n"
	const kiHeader = "import me.tatarka.inject.annotations.*\n"
	const kiaHeader = "import me.tatarka.inject.annotations.Inject\nimport me.tatarka.inject.annotations.Provides\nimport software.amazon.lastmile.kotlin.inject.anvil.*\nimport software.amazon.lastmile.kotlin.inject.anvil.internal.Origin\n"
	for name, tc := range map[string]struct {
		lib, app string // lib is package lib, app package app, which imports it
		header   string
		options  map[string]string
		want     string
	}{
		"kotlin-inject": {
			header: kiHeader,
			app: "@Qualifier annotation class Named(val value: String)\n@Scope annotation class Singleton\n" +
				"@Singleton @DependencyGraph interface SimpleComponent {\nval message: String\n@Named(\"qualified\") val qualifiedMessage: String\nval int: Int\n" +
				"val injectedClass: InjectedClass\nval scopedInjectedClass: ScopedInjectedClass\nval assistedClassFactory: AssistedClass.Factory\nval consumer: Consumer\n" +
				"@Provides fun provideInt(): Int = 42\n" +
				"@DependencyGraph.Factory interface Factory { fun create(@dev.zacsweers.metro.Provides message: String, @dev.zacsweers.metro.Provides @Named(\"qualified\") qualifiedMessage: String): SimpleComponent }\n}\n" +
				"@Inject class InjectedClass(val message: String, @Named(\"qualified\") val qualifiedMessage: String)\n" +
				"@Singleton @Inject class ScopedInjectedClass(val message: String)\n" +
				"@AssistedInject class AssistedClass(@Assisted val assisted: String, val message: String) { @AssistedFactory interface Factory { fun create(assisted: String): AssistedClass } }\n" +
				"@Inject class Foo\n@Inject class Consumer(val fooProvider: () -> Foo, val lazyFoo: Lazy<Foo>)\n" +
				"@Singleton @Component interface NoArgComponent { val int: Int\n@IntoSet @Provides fun one(): Long = 1L\nval longs: Set<Long>\n@Provides fun provideInt(): Int = 7 }\n" +
				"fun main() {\nval c = createGraphFactory<SimpleComponent.Factory>().create(\"Hello\", \"QHello\")\n" +
				"println(\"${c.int} ${c.message} ${c.qualifiedMessage} ${c.injectedClass !== c.injectedClass} ${c.injectedClass.qualifiedMessage}\")\n" +
				"println(\"${c.scopedInjectedClass === c.scopedInjectedClass} ${c.assistedClassFactory.create(\"a\").assisted} ${c.assistedClassFactory.create(\"a\").message}\")\n" +
				"val k = c.consumer\nprintln(\"${k.fooProvider() !== k.fooProvider()} ${k.lazyFoo.value === k.lazyFoo.value}\")\n" +
				"val n = createGraph<NoArgComponent>()\nprintln(\"${n.int} ${n.longs}\")\n}\n",
			options: kiOpts,
			want:    "42 Hello QHello true QHello\ntrue a Hello\ntrue true\n7 [1]\n",
		},
		"kotlin-inject-anvil": {
			header: kiaHeader,
			app: "abstract class Scope private constructor()\n" +
				"interface BaseClass { val message: String }\n" +
				"@ContributesBinding(Scope::class) @Inject class Impl(override val message: String) : BaseClass\n" +
				"@ContributesTo(Scope::class) interface ContributedInterface\n" +
				"@MergeComponent(Scope::class) interface MergedComponent { val message: String\nval baseClass: BaseClass\n@Provides fun provideMessage(): String = \"Hello\" }\n" +
				"interface Multi\ninterface Other\n" +
				"@ContributesBinding(AppScope::class, multibinding = true) @Inject class Impl1 : Multi\n" +
				"@ContributesBinding(AppScope::class, multibinding = true, boundType = Multi::class) @Inject class Impl2 : Multi, Other\n" +
				"interface Mixed\n@ContributesBinding(AppScope::class)\n@ContributesBinding(AppScope::class, multibinding = true)\n@Inject class MixedImpl : Mixed\n" +
				"abstract class Foo { abstract val value: String }\n" +
				"@Origin(Foo::class) @Inject @dev.zacsweers.metro.ContributesBinding(AppScope::class) class GeneratedFoo : Foo() { override val value = \"real\" }\n" +
				"@Inject @dev.zacsweers.metro.ContributesBinding(AppScope::class) class FakeFoo : Foo() { override val value = \"fake\" }\n" +
				"@DependencyGraph(AppScope::class, excludes = [Foo::class]) interface AppGraph { val multis: Set<Multi>\nval mixed: Mixed\nval mixeds: Set<Mixed>\nval foo: Foo }\n" +
				"fun main() {\nval c = createGraph<MergedComponent>()\nprintln(\"${c.message} ${c is ContributedInterface} ${c.baseClass.message}\")\n" +
				"val g = createGraph<AppGraph>()\nprintln(\"${g.multis.map { it::class.simpleName!! }.sorted()} ${g.mixed::class.simpleName} ${g.mixeds.map { it::class.simpleName }} ${g.foo.value}\")\n}\n",
			options: kiaOpts,
			want:    "Hello true Hello\n[Impl1, Impl2] MixedImpl [MixedImpl] fake\n",
		},
		"class path": {
			header: kiaHeader,
			lib: "interface Multi\n@ContributesBinding(AppScope::class, multibinding = true) @Inject class Impl1 : Multi\n" +
				"@ContributesBinding(AppScope::class, multibinding = true) @Inject class Impl2(val s: String) : Multi\n" +
				"interface Single\n@ContributesBinding(AppScope::class) @Inject class SingleImpl : Single\n" +
				"@ContributesTo(AppScope::class) interface Strings { @Provides fun s(): String = \"lib\" }\n",
			app: "import lib.*\n@MergeComponent(AppScope::class) interface G { val multis: Set<Multi>\nval single: Single\nval s: String }\n" +
				"fun main() { val g = createGraph<G>()\nprintln(\"${g.multis.map { it::class.simpleName!! }.sorted()} ${g.single::class.simpleName} ${g.s}\") }\n",
			options: kiaOpts,
			want:    "[Impl1, Impl2] SingleImpl lib\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			cp := append([]string{lib, rt}, ki...)
			libs := []string{""}
			if tc.lib != "" {
				libs = []string{"kc", "kotlinc"}
			}
			for _, libCompiler := range libs {
				for _, appCompiler := range []string{"kc", "kotlinc"} {
					t.Run(libCompiler+"-"+appCompiler, func(t *testing.T) {
						appCP, runCP := cp, cp
						if libCompiler != "" {
							options := tc.options
							if libCompiler == "kc" {
								options = map[string]string{"generate-factories": "true"}
								for k, v := range tc.options {
									options[k] = v
								}
							}
							libOut := metroCompile(t, libCompiler, "lib", "package lib\n"+header+tc.header+tc.lib, options, cp)
							appCP = append([]string{libOut}, cp...)
							runCP = appCP
						}
						appOut := metroCompile(t, appCompiler, "main", "package app\n"+header+tc.header+tc.app, tc.options, appCP)
						runCP = append([]string{appOut}, runCP...)
						out, err := exec.Command(java, "-XX:-UsePerfData", "-cp", strings.Join(runCP, string(os.PathListSeparator)), "app.MainKt").CombinedOutput()
						if err != nil {
							t.Fatalf("java: %v\n%s", err, out)
						}
						if string(out) != tc.want {
							t.Errorf("got %q, want %q", out, tc.want)
						}
					})
				}
			}
		})
	}
}

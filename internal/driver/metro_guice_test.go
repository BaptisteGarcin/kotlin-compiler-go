package driver

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// guiceJars returns the jars of Guice 7 and Metro's Guice interop runtime,
// from KC_GUICE_CP or Gradle's cache, or nil.
func guiceJars() []string {
	if cp := os.Getenv("KC_GUICE_CP"); cp != "" {
		return filepath.SplitList(cp)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var out []string
	for _, jar := range []string{
		"com.google.inject/guice/7.0.0/*/guice-7.0.0.jar",
		"com.google.inject.extensions/guice-assistedinject/7.0.0/*/guice-assistedinject-7.0.0.jar",
		"dev.zacsweers.metro/interop-guice/1.6.0/*/interop-guice-1.6.0.jar",
	} {
		jars, _ := filepath.Glob(filepath.Join(home, ".gradle/caches/modules-2/files-2.1", jar))
		if len(jars) == 0 {
			return nil
		}
		out = append(out, jars[0])
	}
	return out
}

// TestMetroGuice compiles programs that use Guice's annotations with
// interop-include-guice-annotations, or with enable-guice-runtime-interop
// alone, with kc and with kotlinc and Metro 1.6.0's plugin, and with kc
// against a library of either, and runs them: Guice's @Inject, @Provides,
// Provider, @BindingAnnotation qualifiers, @ScopeAnnotation scopes,
// assisted injection, which Metro's @AssistedFactory creates, and
// @ProvidesIntoSet and @ProvidesIntoMap; and, as Metro's runtime interop,
// a com.google.inject.Module is a binding container.
func TestMetroGuice(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	rt, _ := metroJars()
	all, api := metroInteropJars()
	guice := guiceJars()
	if lib == "" || rt == "" || api == nil || guice == nil {
		t.Skip("kotlin-stdlib.jar, Metro 1.6.0's runtime, jakarta.inject or Guice 7 not found")
	}
	guiceOpts := map[string]string{"interop-include-guice-annotations": "true"}
	const header = "import com.google.inject.*\nimport com.google.inject.assistedinject.*\nimport com.google.inject.multibindings.*\nimport jakarta.inject.Named\nimport jakarta.inject.Singleton\n" +
		"import dev.zacsweers.metro.DependencyGraph\nimport dev.zacsweers.metro.Includes\nimport dev.zacsweers.metro.AssistedFactory\nimport dev.zacsweers.metro.BindingContainer\n" +
		"import dev.zacsweers.metro.createGraphFactory\nimport dev.zacsweers.metro.createGraph\n"
	for name, tc := range map[string]struct {
		lib, app string // lib is package lib, app package app, which imports it
		options  map[string]string
		want     string
	}{
		"annotations": {
			app: "@BindingAnnotation annotation class Q\n" +
				"class GuiceModule(private val message: String, private val qualifiedMessage: String) : AbstractModule() {\n" +
				"@Provides fun message(): String = message\n@Provides @Named(\"qualified\") fun qualifiedMessage(): String = qualifiedMessage\n}\n" +
				"@Singleton @DependencyGraph(bindingContainers = [Mods::class]) interface AppGraph {\n" +
				"val message: String\n@get:Named(\"qualified\") val qualifiedMessage: String\nval injectedClass: InjectedClass\nval scoped: ScopedInjectedClass\n" +
				"val messageProvider: Provider<String>\nval messageLazy: Lazy<String>\nval fb: FooBar\nval af: Asst.F\nval set: Set<Int>\nval map: Map<String, Int>\n" +
				"@DependencyGraph.Factory interface Factory { fun create(@Includes bindings: GuiceModule): AppGraph }\n}\n" +
				"@BindingContainer object Mods {\n@Provides @ProvidesIntoSet fun one(): Int = 1\n@Provides @ProvidesIntoSet fun two(): Int = 2\n" +
				"@Provides @ProvidesIntoMap @StringMapKey(\"a\") fun a(): Int = 3\n@Provides @Q fun q(): Long = 9L\n}\n" +
				"class InjectedClass @Inject constructor(val message: String, @Named(\"qualified\") val qualifiedMessage: String)\n" +
				"@Singleton class ScopedInjectedClass @Inject constructor(val message: String)\n" +
				"class Foo @Inject constructor()\n" +
				"class FooBar @Inject constructor(val provider: Provider<Foo>, val lazy: Lazy<Foo>, @Q val q: Long) { @Inject lateinit var m: String }\n" +
				"class Asst @AssistedInject constructor(@Assisted val n: Int, val message: String) { @AssistedFactory interface F { fun create(n: Int): Asst } }\n" +
				"fun main() {\nval g = createGraphFactory<AppGraph.Factory>().create(GuiceModule(\"Hello\", \"QHello\"))\n" +
				"println(\"${g.message} ${g.qualifiedMessage} ${g.messageProvider.get()} ${g.messageLazy.value}\")\n" +
				"println(\"${g.injectedClass !== g.injectedClass} ${g.scoped === g.scoped} ${g.injectedClass.qualifiedMessage}\")\n" +
				"val fb = g.fb\nprintln(\"${fb.provider.get() !== fb.provider.get()} ${fb.lazy.value === fb.lazy.value} ${fb.q} ${fb.m}\")\n" +
				"println(\"${g.af.create(5).n} ${g.af.create(5).message} ${g.set.sorted()} ${g.map}\")\n}\n",
			options: guiceOpts,
			want:    "Hello QHello Hello Hello\ntrue true QHello\ntrue true 9 Hello\n5 Hello [1, 2] {a=3}\n",
		},
		"runtime interop modules": {
			app: "class Mod(private val m: String) : AbstractModule() { @dev.zacsweers.metro.Provides fun message(): String = m }\n" +
				"@dev.zacsweers.metro.Inject class Foo\n" +
				"@DependencyGraph interface G { val s: String\nval foo: Foo\n@DependencyGraph.Factory interface F { fun create(@Includes m: Mod): G } }\n" +
				"fun main() { val g = createGraphFactory<G.F>().create(Mod(\"hi\"))\nprintln(\"${g.s} ${g.foo !== g.foo}\") }\n",
			options: map[string]string{"enable-guice-runtime-interop": "true"},
			want:    "hi true\n",
		},
		"class path": {
			lib: "class Dep @Inject constructor(@Named(\"n\") val s: String)\n" +
				"class User @Inject constructor(val p: Provider<Dep>) { @Inject lateinit var dep: Dep }\n" +
				"class LibModule : AbstractModule() { @Provides @Named(\"n\") fun n(): String = \"lib\" }\n",
			app: "import lib.*\n@DependencyGraph interface G { val u: User\n@DependencyGraph.Factory interface F { fun create(@Includes m: LibModule): G } }\n" +
				"fun main() { val u = createGraphFactory<G.F>().create(LibModule()).u\nprintln(\"${u.p.get().s} ${u.dep.s}\") }\n",
			options: guiceOpts,
			want:    "lib lib\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			cp := append([]string{lib, rt}, append(api, guice...)...)
			libs := []string{""}
			if tc.lib != "" {
				libs = []string{"kc", "kotlinc"}
			}
			for _, libCompiler := range libs {
				for _, appCompiler := range []string{"kc", "kotlinc"} {
					if libCompiler == "kc" && appCompiler == "kotlinc" {
						continue // kotlinc reads only kc's generated factories
					}
					t.Run(libCompiler+"-"+appCompiler, func(t *testing.T) {
						appCP := cp
						runCP := append([]string{lib, rt}, append(all, guice...)...)
						if libCompiler != "" {
							libOut := metroCompile(t, libCompiler, "lib", "package lib\n"+header+tc.lib, tc.options, cp)
							appCP = append([]string{libOut}, cp...)
							runCP = append([]string{libOut}, runCP...)
						}
						appOut := metroCompile(t, appCompiler, "main", "package app\n"+header+tc.app, tc.options, appCP)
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

// TestMetroMultibindingSite checks that kc reports Metro's error for a
// multibinding contribution that is neither @Provides nor @Binds, Metro's
// own @IntoSet or Guice's @ProvidesIntoSet, which Metro doesn't take for
// a @Provides.
func TestMetroMultibindingSite(t *testing.T) {
	lib := stdlib()
	rt, _ := metroJars()
	_, api := metroInteropJars()
	guice := guiceJars()
	if lib == "" || rt == "" || api == nil || guice == nil {
		t.Skip("kotlin-stdlib.jar, Metro 1.6.0's runtime, jakarta.inject or Guice 7 not found")
	}
	const msg = "4:%d: `@IntoSet`, `@IntoMap`, and `@ElementsIntoSet` must be used in conjunction with `@Provides` or `@Binds` annotations."
	for _, tc := range []struct {
		ann     string
		col     int
		options map[string]string
	}{
		{"dev.zacsweers.metro.IntoSet", 66, nil},
		{"com.google.inject.multibindings.ProvidesIntoSet", 86, map[string]string{"interop-include-guice-annotations": "true"}},
	} {
		dir := t.TempDir()
		file := filepath.Join(dir, "main.kt")
		src := "package app\nimport dev.zacsweers.metro.*\n\n@BindingContainer object Mods { @" + tc.ann + " fun one(): Int = 1 }\n" +
			"@DependencyGraph(bindingContainers = [Mods::class]) interface G { val s: Set<Int> }\n"
		os.WriteFile(file, []byte(src), 0o644)
		err := Compile([]string{file}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: append([]string{lib, rt}, append(api, guice...)...), Metro: true, MetroOptions: tc.options})
		if want := fmt.Sprintf(msg, tc.col); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %s", tc.ann, err, want)
		}
	}
}

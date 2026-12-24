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

// metroCompile compiles the Kotlin file src, of module name, to a new
// directory that it returns, with kc's Metro plugin or, for kotlinc, with
// kotlinc and Metro's compiler plugin, with the plugin's options and the
// class path cp. It skips the test where kotlinc or the plugin is missing.
func metroCompile(t *testing.T, compiler, name, src string, options map[string]string, cp []string) string {
	t.Helper()
	dir, out := t.TempDir(), t.TempDir()
	file := filepath.Join(dir, name+".kt")
	os.WriteFile(file, []byte(src), 0o644)
	if compiler == "kc" {
		opts := Options{OutDir: out, Jobs: 1, ClassPath: cp, ModuleName: name, Metro: true, MetroOptions: options, JVMTarget: "17"}
		if err := Compile([]string{file}, opts); err != nil {
			t.Fatalf("kc %s: %v", name, err)
		}
		return out
	}
	kotlinc, _ := exec.LookPath("kotlinc")
	_, plugin := metroJars()
	if kotlinc == "" || plugin == "" {
		t.Skip("kotlinc or Metro 1.6.0's compiler plugin not found")
	}
	args := []string{"-nowarn", "-jvm-target", "17", "-Xplugin=" + plugin, "-module-name", name, "-cp", strings.Join(cp, string(os.PathListSeparator)), "-d", out}
	for _, k := range slices.Sorted(maps.Keys(options)) {
		args = append(args, "-P", "plugin:"+MetroPluginID+":"+k+"="+options[k])
	}
	if b, err := compileKotlinc(t, kotlinc, nil, append(args, file)...); err != nil {
		t.Fatalf("kotlinc %s: %v\n%s", name, err, b)
	}
	return out
}

// TestMetroAnvil compiles programs that use Anvil's annotations with
// interop-include-anvil-annotations, which also includes Dagger's, with
// kc and with kotlinc and Metro 1.6.0's plugin, and with kc against a
// library of either, and runs them: @ContributesSubcomponent is a graph
// extension, whose parentScope Metro doesn't read; @ContributesBinding's
// rank is its priority, and its enum priority is ignored; @MergeModules
// and @MergeInterfaces merge nothing, as Metro reads neither.
func TestMetroAnvil(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	rt, _ := metroJars()
	all, api := metroInteropJars()
	anvil := anvilJar()
	if lib == "" || rt == "" || api == nil || anvil == "" {
		t.Skip("kotlin-stdlib.jar, Metro 1.6.0's runtime, javax.inject, Dagger or Anvil's annotations not found")
	}
	anvilOpts := map[string]string{"interop-include-anvil-annotations": "true"}
	const header = "import com.squareup.anvil.annotations.*\nimport dagger.*\nimport javax.inject.Inject\n"
	for name, tc := range map[string]struct {
		lib, app string // lib is package lib, app package app, which imports it
		options  map[string]string
		want     string
	}{
		"contributed subcomponents": {
			app: "abstract class AppScope private constructor()\nabstract class ChildScope private constructor()\nabstract class LeafScope private constructor()\n" +
				"interface Svc { fun s(): String }\n" +
				"@ContributesBinding(ChildScope::class) class Impl @Inject constructor(val n: Int) : Svc { override fun s() = \"impl$n\" }\n" +
				"@ContributesBinding(ChildScope::class) class Impl2 @Inject constructor() : Svc { override fun s() = \"impl2\" }\n" +
				"@dev.zacsweers.metro.SingleIn(ChildScope::class) class Cnt @Inject constructor()\n" +
				"@ContributesTo(ChildScope::class) @Module object ChildMod { @Provides fun l(): Long = 7L }\n" +
				"@Module object Extra { @Provides fun d(): Double = 1.5 }\n" +
				"@ContributesSubcomponent(ChildScope::class, parentScope = AppScope::class, modules = [Extra::class], exclude = [Impl2::class])\n" +
				"interface Child { val svc: Svc\nval l: Long\nval d: Double\nval c1: Cnt\nval c2: Cnt\nval leaf: Leaf\nval s: String\n" +
				"@ContributesSubcomponent.Factory interface F { fun create(@BindsInstance s: String): Child }\n" +
				"@ContributesTo(AppScope::class) interface ParentComponent { fun childFactory(): F } }\n" +
				"@ContributesSubcomponent(LeafScope::class, parentScope = ChildScope::class) interface Leaf { val n: Int\nval l: Long }\n" +
				"@ContributesTo(AppScope::class) @Module object AppMod { @Provides fun n(): Int = 3 }\n" +
				"@MergeComponent(AppScope::class) interface G\n" +
				"fun main() { val c = (dev.zacsweers.metro.createGraph<G>() as Child.ParentComponent).childFactory().create(\"x\")\n" +
				"println(\"${c.svc.s()} ${c.l} ${c.d} ${c.c1 === c.c2} ${c.leaf.n} ${c.leaf.l} ${c.s}\") }",
			options: anvilOpts,
			want:    "impl3 7 1.5 true 3 7 x\n",
		},
		"class path subcomponent": {
			lib: "abstract class AppScope private constructor()\nabstract class ChildScope private constructor()\n" +
				"interface Svc { fun s(): String }\n" +
				"@ContributesBinding(ChildScope::class) class Impl @Inject constructor(val n: Int) : Svc { override fun s() = \"impl$n\" }\n" +
				"@ContributesBinding(ChildScope::class, rank = ContributesBinding.RANK_HIGHEST) class Impl2 @Inject constructor() : Svc { override fun s() = \"impl2\" }\n" +
				"@ContributesSubcomponent(ChildScope::class, parentScope = AppScope::class) interface Child { val svc: Svc\n" +
				"@ContributesSubcomponent.Factory interface F { fun create(): Child }\n" +
				"@ContributesTo(AppScope::class) interface ParentComponent { fun childFactory(): F } }\n",
			app: "@ContributesTo(lib.AppScope::class) @Module object AppMod { @Provides fun n(): Int = 3 }\n" +
				"@MergeComponent(lib.AppScope::class) interface G\n" +
				"fun main() { println((dev.zacsweers.metro.createGraph<G>() as lib.Child.ParentComponent).childFactory().create().svc.s()) }",
			options: anvilOpts,
			want:    "impl2\n",
		},
		"rank": {
			app: "abstract class AppScope private constructor()\ninterface Svc { fun s(): String }\ninterface Other { fun o(): String }\ninterface Third { fun t(): String }\n" +
				"@ContributesBinding(AppScope::class) class A @Inject constructor() : Svc { override fun s() = \"a\" }\n" +
				"@ContributesBinding(AppScope::class, rank = ContributesBinding.RANK_HIGH) class B @Inject constructor() : Svc { override fun s() = \"b\" }\n" +
				"@ContributesBinding(AppScope::class, rank = 5) class C @Inject constructor() : Other { override fun o() = \"c\" }\n" +
				"@ContributesBinding(AppScope::class, rank = ContributesBinding.RANK_HIGHEST) class D @Inject constructor() : Other { override fun o() = \"d\" }\n" +
				"@Suppress(\"DEPRECATION\") @ContributesBinding(AppScope::class, priority = ContributesBinding.Priority.HIGHEST) class E @Inject constructor() : Third { override fun t() = \"e\" }\n" +
				"@ContributesBinding(AppScope::class, rank = 1) class F @Inject constructor() : Third { override fun t() = \"f\" }\n" +
				"@MergeComponent(AppScope::class) interface G { val svc: Svc\nval o: Other\nval t: Third }\n" +
				"fun main() { val g = dev.zacsweers.metro.createGraph<G>(); println(\"${g.svc.s()} ${g.o.o()} ${g.t.t()}\") }",
			options: anvilOpts,
			want:    "b d f\n",
		},
		"rank of custom annotations": {
			app: "annotation class MyBinding(val scope: kotlin.reflect.KClass<*>, val rank: Int = Int.MIN_VALUE)\n" +
				"abstract class S private constructor()\ninterface Svc { fun s(): String }\ninterface Other { fun o(): String }\n" +
				"@MyBinding(S::class) class A : Svc { override fun s() = \"a\" }\n@MyBinding(S::class, rank = 2) class B : Svc { override fun s() = \"b\" }\n" +
				"@dev.zacsweers.metro.ContributesBinding(S::class, priority = 3) @dev.zacsweers.metro.Inject class C : Other { override fun o() = \"c\" }\n" +
				"@MyBinding(S::class, rank = 7) class D : Other { override fun o() = \"d\" }\n" +
				"@dev.zacsweers.metro.DependencyGraph(S::class) interface G { val svc: Svc\nval o: Other }\n" +
				"fun main() { val g = dev.zacsweers.metro.createGraph<G>(); println(\"${g.svc.s()} ${g.o.o()}\") }",
			options: map[string]string{"custom-contributes-binding": "app/MyBinding", "enable-dagger-anvil-interop": "true"},
			want:    "b d\n",
		},
		"compat merges": {
			app: "import com.squareup.anvil.annotations.compat.*\nabstract class AppScope private constructor()\n" +
				"@ContributesTo(AppScope::class) @Module object AppMod { @Provides fun n(): Int = 3 }\n" +
				"@ContributesTo(AppScope::class) interface Acc { val n: Int }\n" +
				"@MergeInterfaces(AppScope::class) interface Merged\n" +
				"@MergeModules(AppScope::class) @Module object MergedMod { @Provides fun s(): String = \"s\" }\n" +
				"@Component(modules = [MergedMod::class]) interface G { val s: String }\n" +
				"fun main() { println(\"${dev.zacsweers.metro.createGraph<G>().s} ${Merged::class.java.interfaces.toList()} ${G::class.java.interfaces.toList()}\") }",
			options: anvilOpts,
			want:    "s [] []\n",
		},
		"class path graph extension": {
			lib: "abstract class ChildScope private constructor()\ninterface Svc { fun s(): String }\n" +
				"@dev.zacsweers.metro.ContributesBinding(ChildScope::class) @dev.zacsweers.metro.Inject class Impl(val n: Int) : Svc { override fun s() = \"impl$n\" }\n" +
				"@dev.zacsweers.metro.GraphExtension(ChildScope::class) interface Child { val svc: Svc\n" +
				"@dev.zacsweers.metro.GraphExtension.Factory interface F { fun create(): Child }\n" +
				"@dev.zacsweers.metro.ContributesTo(dev.zacsweers.metro.AppScope::class) interface ParentComponent { fun childFactory(): F } }\n",
			app: "@dev.zacsweers.metro.DependencyGraph(dev.zacsweers.metro.AppScope::class) interface G { @dev.zacsweers.metro.Provides fun n(): Int = 3 }\n" +
				"fun main() { println((dev.zacsweers.metro.createGraph<G>() as lib.Child.ParentComponent).childFactory().create().svc.s()) }",
			want: "impl3\n",
		},
	} {
		libCompilers := []string{""}
		if tc.lib != "" {
			libCompilers = []string{"kc", "kotlinc"}
		}
		for _, libCompiler := range libCompilers {
			for _, appCompiler := range []string{"kc", "kotlinc"} {
				if libCompiler == "kc" && appCompiler == "kotlinc" {
					continue // Metro's graphs need generate-factories, which writes no graph extensions
				}
				sub := name + "/" + appCompiler
				if libCompiler != "" {
					sub = name + "/lib-" + libCompiler + "/" + appCompiler
				}
				t.Run(sub, func(t *testing.T) {
					cp := append([]string{lib, rt, anvil}, api...)
					run := slices.Clone(cp)
					if libCompiler != "" || appCompiler == "kotlinc" {
						run = append(run, all...) // Metro's interop runtime, for kotlinc's code
					}
					if libCompiler != "" {
						libOut := metroCompile(t, libCompiler, "lib", "package lib\n"+header+tc.lib, tc.options, cp)
						cp, run = append(cp, libOut), append(run, libOut)
					}
					appOut := metroCompile(t, appCompiler, "main", "package app\n"+header+tc.app+"\n", tc.options, cp)
					out, err := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", strings.Join(append([]string{appOut}, run...), string(os.PathListSeparator)), "app.MainKt").CombinedOutput()
					if err != nil {
						t.Fatalf("java: %v\n%s", err, out)
					}
					if string(out) != tc.want {
						t.Errorf("got %q, want %q", out, tc.want)
					}
				})
			}
		}
	}
}

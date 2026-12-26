package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMetroContributionProviders compiles programs with Metro's option
// generate-contribution-providers, with kc and with kotlinc and Metro
// 1.6.0's plugin, and runs them, as Metro's box tests in
// aggregation/contributionproviders: contributed bindings, set elements
// and map entries, through @Provides functions that construct the class,
// with its default values and injected members, scoped once for all of
// its bindings, replaced, excluded and prioritized; objects; classes that
// keep their @Binds functions, with a private constructor or
// @ExposeImplBinding; and both compilers' modules on each other's class
// paths.
func TestMetroContributionProviders(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	rt, _ := metroJars()
	if lib == "" || rt == "" {
		t.Skip("kotlin-stdlib.jar or Metro 1.6.0's runtime not found")
	}
	options := map[string]string{"generate-contribution-providers": "true"}
	const header = "import dev.zacsweers.metro.*\n"
	t.Run("module", func(t *testing.T) {
		const src = `interface MessageService { fun message(): String }
class Suffix(val value: String)
@HasMemberInjections
abstract class BaseService<T : Any> { @Inject @Named("prefix") lateinit var prefix: T }
fun defaultCount() = 3
@Inject
@ContributesBinding(AppScope::class, binding = binding<MessageService>())
class MessageServiceImpl(prefix: Int = defaultCount()) : BaseService<String>(), MessageService {
  private val count = prefix
  @Inject var suffix: Suffix? = null
  private var injectionCount = 0
  @Inject private fun initialize(@Named("expectedPrefix") expectedPrefix: String) { check(expectedPrefix == prefix); injectionCount++ }
  override fun message(): String = "$prefix $count ${suffix?.value} $injectionCount"
}
interface Service { fun name(): String }
@ContributesBinding(AppScope::class)
internal object ServiceImpl : Service { override fun name(): String = "object" }
interface Base { fun value(): String }
@ContributesBinding(AppScope::class)
class PrivateImpl @Inject private constructor(val input: String) : Base { override fun value(): String = input }
interface Exposed
@ExposeImplBinding @ContributesBinding(AppScope::class) @Inject class ExposedImpl : Exposed
interface Repo { fun id(): String }
@ContributesBinding(AppScope::class) @Inject class RealRepo : Repo { override fun id() = "real" }
@ContributesBinding(AppScope::class, replaces = [RealRepo::class]) @Inject class FakeRepo : Repo { override fun id() = "fake" }
interface Foo
interface Bar
@ContributesBinding(AppScope::class, binding = binding<Foo>())
@ContributesBinding(AppScope::class, binding = binding<Bar>())
@ContributesIntoSet(AppScope::class, binding = binding<Foo>())
@SingleIn(AppScope::class) @Inject class Multi : Foo, Bar
interface Single
@SingleIn(AppScope::class) @ContributesBinding(AppScope::class) @Inject class SingleImpl : Single
interface Handler
@Inject @StringKey("a") @ContributesIntoMap(AppScope::class, priority = 1) class LowerHandler : Handler
@Inject @StringKey("a") @ContributesIntoMap(AppScope::class, priority = 100) class HigherHandler : Handler
@Inject @ExposeImplBinding @StringKey("b") @ContributesIntoMap(AppScope::class, priority = 100) class HigherAliasHandler : Handler
@Inject @StringKey("b") @ContributesIntoMap(AppScope::class, priority = 1) class LowerProviderHandler : Handler
interface Service2
@Inject @ContributesBinding(AppScope::class, priority = 1) class LowerService : Service2
@Inject @ContributesBinding(AppScope::class, priority = 10) class HigherService : Service2
interface Excluded
@ContributesBinding(AppScope::class) @Inject class ExcludedImpl : Excluded
@DependencyGraph(AppScope::class, excludes = [ExcludedImpl::class])
interface AppGraph {
  val service: MessageService
  val obj: Service
  val base: Base
  val exposed: Exposed
  val exposedImpl: ExposedImpl
  val repo: Repo
  val foo: Foo
  val bar: Bar
  val foos: Set<Foo>
  val single: Single
  val single2: Single
  val handlers: Map<String, Handler>
  val service2: Service2
  val excluded: Excluded?
  @Provides @Named("prefix") fun prefix(): String = "hello"
  @Provides @Named("expectedPrefix") fun expectedPrefix(): String = "hello"
  @Provides fun suffix(): Suffix? = Suffix("world")
  @Provides fun string(): String = "input"
  @Provides fun excluded(): Excluded? = null
}
fun main() {
  val g = createGraph<AppGraph>()
  println("${g.service.message()} ${g.obj.name()} ${g.base.value()} ${g.exposed is ExposedImpl} ${g.repo.id()}")
  println("${g.foo === g.bar} ${g.foos.single() === g.foo} ${g.single === g.single2} ${g.handlers.mapValues { it.value::class.simpleName }.toSortedMap()} ${g.service2::class.simpleName} ${g.excluded}")
  println(Class.forName("app.MessageServiceImplContributions\$ToAppScope").declaredMethods.map { it.name }.filter { !it.contains("$") }.sorted())
}
`
		const want = "hello 3 world 1 object input true fake\n" +
			"true true true {a=HigherHandler, b=HigherAliasHandler} HigherService null\n" +
			"[provideMessageServiceImplAsMessageService]\n"
		for _, compiler := range []string{"kc", "kotlinc"} {
			t.Run(compiler, func(t *testing.T) {
				out := metroCompile(t, compiler, "app", "package app\n"+header+src, options, []string{lib, rt})
				runMetroMain(t, java, "app.AppKt", []string{out, rt, lib}, want)
			})
		}
	})
	t.Run("class path", func(t *testing.T) {
		const libSrc = `package lib
import dev.zacsweers.metro.*
interface Repo { fun id(): String }
@ContributesBinding(AppScope::class) @Inject class RealRepo : Repo { override fun id() = "real" }
interface Other { fun id(): String }
@ContributesBinding(AppScope::class) @Inject class RealOther : Other { override fun id() = "realOther" }
interface Plugin { fun id(): String }
@ContributesIntoSet(AppScope::class) @Inject class P1 : Plugin { override fun id() = "p1" }
@ContributesIntoSet(AppScope::class) @Inject class P2 : Plugin { override fun id() = "p2" }
@Named("x") @ContributesIntoSet(AppScope::class) @Inject class P3 : Plugin { override fun id() = "p3" }
@ContributesIntoMap(AppScope::class) @ClassKey @Inject class P4 : Plugin { override fun id() = "p4" }
internal class Outer { @ContributesIntoMap(AppScope::class) @StringKey("nested") @Inject class Nested : Plugin { override fun id() = "nested" } }
interface Service { fun name(): String }
@ContributesBinding(AppScope::class)
internal object ServiceImpl : Service { override fun name(): String = "object" }
interface MessageService { fun message(): String }
interface OtherService
@HasMemberInjections
abstract class BaseService {
  private var text = "uninitialized"
  @Inject private fun initialize(@Named("message") text: String) { this.text = text }
  fun injectedMessage(): String = text
}
@Inject
@SingleIn(AppScope::class)
@ContributesBinding(AppScope::class, binding = binding<MessageService>())
@ContributesBinding(AppScope::class, binding = binding<OtherService>())
@ContributesIntoSet(AppScope::class, binding = binding<MessageService>())
internal class MessageServiceImpl(val n: Int = 3) : BaseService(), MessageService, OtherService {
  override fun message(): String = injectedMessage() + " " + n
}
`
		const appSrc = `package app
import dev.zacsweers.metro.*
import lib.*
@ContributesBinding(AppScope::class, replaces = [RealRepo::class]) @Inject class FakeRepo : Repo { override fun id() = "fake" }
@DependencyGraph(AppScope::class, excludes = [P2::class, RealOther::class])
interface AppGraph {
  val repo: Repo
  val plugins: Set<Plugin>
  @Named("x") val xs: Set<Plugin>
  val map: Map<kotlin.reflect.KClass<*>, Plugin>
  val smap: Map<String, Plugin>
  val service: Service
  val messages: MessageService
  val other: OtherService
  val all: Set<MessageService>
  @Provides fun other(): Other = object : Other { override fun id() = "provided" }
  @Provides @Named("message") fun message(): String = "injected"
}
fun main() {
  val g = createGraph<AppGraph>()
  println("${g.repo.id()} ${g.plugins.map { it.id() }.sorted()} ${g.xs.map { it.id() }} ${g.map.values.map { it.id() }} ${g.smap.keys} ${g.service.name()}")
  println("${g.messages.message()} ${g.messages === g.other} ${g.all.single() === g.messages}")
}
`
		const want = "fake [p1] [p3] [p4] [nested] object\ninjected 3 true true\n"
		for _, libCompiler := range []string{"kotlinc", "kc"} {
			t.Run("lib by "+libCompiler, func(t *testing.T) {
				libOptions := options
				if libCompiler == "kc" {
					libOptions = map[string]string{"generate-contribution-providers": "true", "generate-factories": "true"}
				}
				libOut := metroCompile(t, libCompiler, "lib", libSrc, libOptions, []string{lib, rt})
				for _, appCompiler := range []string{"kc", "kotlinc"} {
					t.Run("app by "+appCompiler, func(t *testing.T) {
						appOut := metroCompile(t, appCompiler, "app", appSrc, options, []string{lib, rt, libOut})
						runMetroMain(t, java, "app.AppKt", []string{appOut, libOut, rt, lib}, want)
					})
				}
			})
		}
	})
	t.Run("hidden class", func(t *testing.T) {
		// InjectingContributesClassWithoutExposeImplBinding: the class
		// is no binding of the graph.
		const src = "package app\n" + header + "interface Repository\n@ContributesBinding(AppScope::class) @Inject class RepositoryImpl : Repository\n" +
			"@DependencyGraph(AppScope::class) interface AppGraph { val impl: RepositoryImpl }\n"
		file := filepath.Join(t.TempDir(), "app.kt")
		os.WriteFile(file, []byte(src), 0o644)
		err := Compile([]string{file}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, rt}, ModuleName: "app", Metro: true, MetroOptions: options})
		if err == nil || !strings.Contains(err.Error(), "[Metro/MissingBinding]") || !strings.Contains(err.Error(), "RepositoryImpl") {
			t.Errorf("got %v, want a [Metro/MissingBinding] of RepositoryImpl", err)
		}
	})
	t.Run("assisted factory", func(t *testing.T) {
		// AssistedFactoryWithContributionProviders: a contributed
		// @AssistedFactory keeps its @Binds function. With either
		// option, the files are parsed again after MetroPrePlan,
		// whether or not it adds declarations.
		const src = `interface Base {
  val text: String
  interface Factory { fun create(text: String): Base }
}
@AssistedInject
class Impl(@Assisted override val text: String) : Base {
  @ContributesBinding(AppScope::class)
  @AssistedFactory
  interface Factory : Base.Factory { override fun create(text: String): Impl }
}
@DependencyGraph(AppScope::class) interface AppGraph { val factory: Base.Factory }
fun main() { println(createGraph<AppGraph>().factory.create("foo").text) }
`
		for _, opt := range []string{"generate-contribution-providers", "generate-assisted-factories"} {
			for _, compiler := range []string{"kc", "kotlinc"} {
				t.Run(opt+"/"+compiler, func(t *testing.T) {
					out := metroCompile(t, compiler, "app", "package app\n"+header+src, map[string]string{opt: "true"}, []string{lib, rt})
					runMetroMain(t, java, "app.AppKt", []string{out, rt, lib}, "foo\n")
				})
			}
		}
	})
}

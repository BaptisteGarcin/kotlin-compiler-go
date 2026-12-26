package driver

import (
	"os/exec"
	"testing"
)

// TestMetroKClassToClassInterop compiles programs with Metro's option
// enable-kclass-to-class-interop, with kc and with kotlinc and Metro
// 1.6.0's plugin, and runs them, as Metro's box tests in interop/kclass:
// a map multibinding keyed by KClass, as @ClassKey's, is also a map keyed
// by Class, directly, wrapped, in a constructor or member injection, and
// with wrapped values, and Dagger's @ClassKey and map keys of Class
// contribute to the same map.
func TestMetroKClassToClassInterop(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	rt, _ := metroJars()
	if lib == "" || rt == "" {
		t.Skip("kotlin-stdlib.jar or Metro 1.6.0's runtime not found")
	}
	options := map[string]string{"enable-kclass-to-class-interop": "true"}
	const src = `import dev.zacsweers.metro.*
import kotlin.reflect.KClass
interface Greeting
class HelloGreeting : Greeting
class GoodbyeGreeting : Greeting
@Inject class GreetingHolder(val greetings: Map<Class<*>, Greeting>)
private var calls = 0
@Inject class TrackingHandler(val tags: () -> Map<Class<*>, Any>)
class Activity { @Inject lateinit var handler: TrackingHandler }
@MapKey annotation class FirstClassKey(val value: KClass<*>)
@MapKey annotation class SecondClassKey(val value: KClass<*>)
@DependencyGraph interface ExampleGraph {
  @Provides @IntoMap @ClassKey(HelloGreeting::class) fun provideHello(): Greeting = HelloGreeting()
  @Provides @IntoMap @ClassKey(GoodbyeGreeting::class) fun provideGoodbye(): Greeting = GoodbyeGreeting()
  val greetings: Map<Class<*>, Greeting>
  val kgreetings: Map<KClass<*>, Greeting>
  val providerOfGreetings: () -> Map<Class<*>, Greeting>
  val lazyOfGreetings: Lazy<Map<Class<*>, Greeting>>
  val providers: Map<Class<*>, () -> Greeting>
  val holder: GreetingHolder
  fun inject(activity: Activity)
  @Provides @IntoMap @ClassKey(String::class) fun tag(): Any { calls++; return "TrackingTag" }
  val kotlinClasses: Map<KClass<*>, String>
  val javaClasses: Map<Class<*>, String>
  @Provides @IntoMap @FirstClassKey(Array<String>::class) fun strings(): String = "strings"
  @Provides @IntoMap @SecondClassKey(Array<Int>::class) fun ints(): String = "ints"
  @Provides @IntoMap @ClassKey(Array<Array<String>>::class) fun nestedStrings(): String = "nested strings"
}
fun main() {
  val g = createGraph<ExampleGraph>()
  println("${g.greetings.keys.all { it is Class<*> }} ${g.greetings[HelloGreeting::class.java] is HelloGreeting} ${g.greetings[GoodbyeGreeting::class.java] is GoodbyeGreeting}")
  println("${g.kgreetings.keys.all { it is KClass<*> }} ${g.kgreetings[HelloGreeting::class] is HelloGreeting}")
  println("${g.providerOfGreetings()[HelloGreeting::class.java] is HelloGreeting} ${g.lazyOfGreetings.value[HelloGreeting::class.java] is HelloGreeting} ${g.providers.getValue(GoodbyeGreeting::class.java)() is GoodbyeGreeting}")
  println("${g.holder.greetings.size} ${g.holder.greetings[HelloGreeting::class.java] is HelloGreeting}")
  val a = Activity(); g.inject(a)
  val first = a.handler.tags(); val second = a.handler.tags()
  println("$first ${first == second} ${first !== second} $calls")
  val expected: Map<Class<*>, String> = mapOf(arrayOf<String>().javaClass to "strings", arrayOf<Int>().javaClass to "ints", arrayOf<Array<String>>().javaClass to "nested strings")
  println("${g.javaClasses == expected} ${g.kotlinClasses == expected.mapKeys { (k, _) -> k.kotlin }}")
}
`
	const want = "true true true\ntrue true\ntrue true true\n2 true\n{class java.lang.String=TrackingTag} true true 2\ntrue true\n"
	for _, compiler := range []string{"kc", "kotlinc"} {
		t.Run(compiler, func(t *testing.T) {
			out := metroCompile(t, compiler, "app", "package app\n"+src, options, []string{lib, rt})
			runMetroMain(t, java, "app.AppKt", []string{out, rt, lib}, want)
		})
	}
	t.Run("dagger", func(t *testing.T) {
		// SingleEntryClassMapProviderCanBeInjected and, in one library,
		// ClassMapKeyInjectedClassProviderAcrossModules.
		// Metro converts the providers with interop-jakarta's functions,
		// which must be on the class path.
		all, _ := metroInteropJars()
		if all == nil {
			t.Skip("Dagger not found")
		}
		opts := map[string]string{"enable-kclass-to-class-interop": "true", "interop-include-dagger-annotations": "true"}
		// Metro 1.6.0 fails, with kotlinc, when the consumer, the bindings
		// and the graph are in one module: they are in three, as in
		// Metro's test.
		const consumerSrc = `package consumer
import dagger.MapKey
import javax.inject.Inject
import javax.inject.Provider
import kotlin.reflect.KClass
interface Worker
interface ChildWorkerFactory<T : Worker> { fun create(): T }
@MapKey annotation class WorkerKey(val value: KClass<out Worker>)
class AppWorkerFactory @Inject constructor(val creators: Map<Class<out Worker>, @JvmSuppressWildcards Provider<ChildWorkerFactory<*>>>)
`
		const bindingsSrc = `package bindings
import dagger.Binds
import dagger.Module
import dagger.multibindings.IntoMap
import javax.inject.Inject
import consumer.*
class HelloWorker : Worker
class HelloWorkerFactory @Inject constructor() : ChildWorkerFactory<HelloWorker> { override fun create(): HelloWorker = HelloWorker() }
@Module abstract class WorkerModule {
  @Binds @IntoMap @WorkerKey(HelloWorker::class) abstract fun bindHello(factory: HelloWorkerFactory): ChildWorkerFactory<*> }
`
		const appSrc = `package app
import dagger.Component
import dagger.Module
import dagger.Provides
import dagger.multibindings.ClassKey
import dagger.multibindings.IntoMap
import dev.zacsweers.metro.DependencyGraph
import dev.zacsweers.metro.createGraph
import javax.inject.Inject
import javax.inject.Provider
import consumer.*
import bindings.*
@Module interface TagsModule { companion object { @Provides @IntoMap @ClassKey(String::class) fun tag(): Any = "TrackingTag" } }
class TrackingHandler @Inject constructor(val tags: @JvmSuppressWildcards Provider<Map<Class<*>, Any>>)
@DependencyGraph(bindingContainers = [WorkerModule::class]) interface AppGraph { val appWorkerFactoryProvider: Provider<AppWorkerFactory> }
@Component(modules = [TagsModule::class]) interface TagsGraph { val handler: TrackingHandler }
fun main() {
  val factory = createGraph<AppGraph>().appWorkerFactoryProvider.get()
  println(factory.creators.getValue(HelloWorker::class.java).get().create() is HelloWorker)
  println(createGraph<TagsGraph>().handler.tags.get())
}
`
		cp := append([]string{lib, rt}, all...)
		for _, libCompiler := range []string{"kotlinc", "kc"} {
			t.Run("libs by "+libCompiler, func(t *testing.T) {
				libOptions := opts
				if libCompiler == "kc" {
					libOptions = map[string]string{"enable-kclass-to-class-interop": "true", "interop-include-dagger-annotations": "true", "generate-factories": "true"}
				}
				consumerOut := metroCompile(t, libCompiler, "consumer", consumerSrc, libOptions, cp)
				bindingsOut := metroCompile(t, libCompiler, "bindings", bindingsSrc, libOptions, append([]string{consumerOut}, cp...))
				for _, appCompiler := range []string{"kc", "kotlinc"} {
					t.Run("app by "+appCompiler, func(t *testing.T) {
						appOut := metroCompile(t, appCompiler, "app", appSrc, opts, append([]string{consumerOut, bindingsOut}, cp...))
						runMetroMain(t, java, "app.AppKt", append([]string{appOut, consumerOut, bindingsOut}, cp...), "true\n{class java.lang.String=TrackingTag}\n")
					})
				}
			})
		}
	})
}

# Metro factories in kc

`kc -metro` writes each graph's code into its `Impl` class. There it calls
injected constructors, `@Provides` functions and member injections
directly, including those of the class path. The class path's could have
been compiled by either compiler. Metro 1.6.0 instead writes a factory
class for each binding, and graphs in other modules call those factories.
So without them a graph that `kotlinc` compiles can't use a module that
`kc` compiled: it finds no factory classes there. With `kc`'s option
`-P plugin:dev.zacsweers.metro.compiler:generate-factories=true`, `kc`
writes them, as this document describes. The option is off by default.

## What Metro writes

For a module compiled with Metro 1.6.0, where `lib` is the package:

| Declaration | Class Metro writes | Shape |
|---|---|---|
| `@Inject class Dep(s: String)` | `lib/Dep$MetroFactory` | `final class : dev.zacsweers.metro.internal.Factory<Dep>`, with a private constructor that takes a `Provider` for each parameter, `invoke(): Dep`, a `Companion` with `create(Provider<String>...)` and `newInstance(String...)` (also as statics), and `declarationMirror(String): Dep`, which throws `IllegalStateException("Never called")` |
| a class with `@Inject` members | `lib/Svc$MetroMembersInjector` | `: MembersInjector<Svc>`, with a `Provider` for each member, `injectMembers(Svc)`, a `Companion` with `create(...)`, and static `injectX(Svc, T)` for each member, named after the property or function (`injectSetY` for `setY`) |
| `@Provides fun s(): String` in object `Mod` | `lib/Mod$SMetroFactory` | an `object` (`INSTANCE`) `: Factory<String>`, with static `create()` and static `s()`, which calls the function |
| `@Provides fun l(): Long` in graph `G` | `lib/G$LMetroFactory` | a class with the receiver as `instance`, and static `create(G)` and `l(G)` |
| `@Provides @Named("s") private val s: String` in interface `I`, with `enable-private-provider-properties` | `lib/I$SMetroFactory` | as a function's, but `declarationMirror` is a property, whose getter `getDeclarationMirror()` carries the qualifier, and the static `s(I)` calls the synthetic accessor `I.access$getS` |
| `@AssistedInject class Foo(@Assisted x: Int, d: Dep)` | `lib/Foo$MetroFactory` | as an `@Inject` class's, annotated `@AssistedMarker`, but no `Factory`: `invoke(x: Int): Foo` takes the assisted parameters, and `create` only the others' `Provider`s; `declarationMirror` keeps their `@Assisted` |
| `@AssistedFactory interface F { fun create(x: Int): Foo }` | `lib/F$Impl` | `: F`, with a private constructor that takes the target's `MetroFactory` as `delegateFactory`, whose `invoke` its function calls, and a `Companion` with `create(delegateFactory): Provider<F>` (also static) |

A `@Provides` factory is named with the function's or property's name,
capitalized, followed by `MetroFactory`: `s` gives `SMetroFactory`. Parameters become
`Provider` fields and `create` parameters, in declaration order. A
class's factory has one field for each qualified type that its
constructor's and injected members' parameters request, whether as `T`,
`Provider<T>`, `Lazy<T>` or `() -> T`, but one for each parameter with a
default value, and none for assisted parameters; `newInstance` and
`declarationMirror` take the constructor's parameters as declared. Each of
these classes is nested in its declaration's class, as an `InnerClasses`
entry, and the outer class's Kotlin metadata lists it as nested.

Metro also keeps a protobuf message in the Kotlin metadata of each class
it reads from other modules: `DependencyGraphProto` for graphs,
`InjectedClassProto` for injected classes, binding containers' too,
and the same as a graph's for any other class that has `@Provides`,
private ones included, and `AssistedFactoryImplProto`, the function's name and `Impl`,
for an `@AssistedFactory`. The message sits in the class's
compiler-plugin data, under the
plugin id `dev.zacsweers.metro.compiler`. It names the factories, for
example `lib/G.LMetroFactory` with its function `l`, and that is how
Metro, compiling a graph in another module, finds the `@Provides` of a
graph or container it doesn't compile. The `.proto` schemas are in
Metro's compiler jar, under `dev/zacsweers/metro/compiler/proto`.

## What kc writes

1. **Factory classes as Kotlin source.** `PlanMetro` adds Kotlin members
   to classes (`MetroPlan.members`), and with the option it adds the
   nested classes above (`internal/check/metrofactory.go`): `class
   MetroFactory private constructor(...)`, whose `companion object` has
   the `@JvmStatic` `create` and `newInstance`, a `MetroMembersInjector`,
   and for each `@Provides` a `<Name>MetroFactory` with the annotation
   `@CallableMetadata` that Metro reads. These are ordinary nested
   classes, so they get the names in the table with no help from
   codegen. Each `declarationMirror` and `create` keeps the parameters'
   qualifiers, which Metro reads from them, and a parameter's default
   value is copied from its declaration into `newInstance`, the
   `@Provides` helper and `create`, whose `Provider` computes it. An
   `@AssistedFactory` interface gets its `Impl` once the factory of the
   class its function returns is written, after all classes'
   (`internal/check/metroassisted.go`); `create` wraps it with
   `providerOf`, where Metro's `InstanceFactory` is the same.
2. **Metadata.** `syntax.ClassDecl.PluginData` holds the plan's message
   for a class, which codegen copies to `kmeta.Class.PluginData`, written
   as the class's `compilerPluginData` (field 33). The messages hold
   only what Metro reads: the version; for an injected class, its
   `InjectedClassProto`, the factory's and members injector's names and
   the injector's functions; for a binding container, its companion
   object, a contributing class's nested interface, and any other class
   but a graph that has `@Provides`, a `DependencyGraphProto` with the
   provider factories' class ids, function names and whether each is an
   object. With `enable-private-provider-properties`, the factory of a
   private `@Provides` property declares `declarationMirror` as a
   property, as Metro's does; it is nested in the property's class, so
   it reads the property directly. Metro also annotates that getter
   `@ComptimeOnly`, whose targets don't include getters in source, so
   `kc` leaves it out: Metro doesn't read it.
3. **Contributions.** A `@ContributesTo` interface also gets the nested
   interface that Metro writes, `@MetroContribution(scope = ...)
   interface MetroContributionTo... : Contributed`, which Metro's graphs
   extend to get its `@Provides`.
   With `generate-contribution-providers`, a contributed class's
   holder, `<Class>Contributions` with an object `To<Scope>` per scope,
   is a binding container like any other: its `@Provides` get factories,
   `Provide<Class>As<Type>MetroFactory`, and the object gets the nested
   interface, which Metro's graphs extend, with `@Origin` of the class
   for `replaces` and `excludes`. The class itself gets no factory, as
   in Metro, so a `kotlinc` graph that requests it reports
   `[Metro/MissingBinding]`.
4. **The graph's own code stays as it is.** `Impl` keeps calling
   declarations directly. Factories are only for Metro's graphs in other
   modules, so `kc`'s output is unchanged apart from the extra classes.
   The one exception is a private constructor, `@Provides` or injected
   member of the class path, which `kc` doesn't read from the metadata:
   its graphs find it in the class file and call the static function
   that its factory or members injector declares, `newInstance`, the
   provider's name or `injectX`, with the types that the function, or
   for a provider its `declarationMirror`, declares. Metro hides these
   classes, deprecated with level `HIDDEN`, and its metadata doesn't name
   their companion objects, so the calls suppress `DEPRECATION_ERROR` and
   name `Companion`.
5. **Tests.** `TestMetroFactories` in `internal/driver` compiles a
   library with `kc` and the option, and a program against it with
   `kotlinc` and Metro 1.6.0 and with `kc`, runs both and compares their
   output. The factories' shapes, as `javap -p` prints them, are Metro's
   for the declarations in the table. `TestMetroAssistedFactories` does
   the same for assisted injection, and compares the public methods,
   fields and the annotations Metro reads of the classes that kc and
   Metro write. `TestMetroContributionProviders` runs contribution
   providers in a module and across modules, in both directions.

What `kc` doesn't write a factory for, and so what a `kotlinc` graph
can't use from a `kc` module, is listed in
[unsupported.md](unsupported.md#metro--metro).

## Risks

- The metadata protobufs are Metro's internal format, and nothing in the
  runtime pins them. They can change in any Metro release, so `kc` has
  to follow each one. The factories' shapes are internal too
  (`dev.zacsweers.metro.internal.Factory`).
- Metro checks that a class-path declaration's factory exists and has
  the expected `create` signature. A mismatch fails at compile time in
  the consuming module rather than at run time, which keeps errors
  visible.
- The extra classes and statics add binary size to every Metro module
  that `kc` compiles, which is why only the option writes them.

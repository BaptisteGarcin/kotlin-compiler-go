# kotlin-compiler-go: a Kotlin compiler in Go

> This fork adds kotlinc's all-open and no-arg plugins (`kotlin("plugin.spring")` and `kotlin("plugin.jpa")`), so `kc` compiles Spring Boot and JPA applications: see [examples/spring-jpa](examples/spring-jpa). The rest is [barteo/kotlin-compiler-go](https://github.com/barteo/kotlin-compiler-go).

`kc` is a Kotlin compiler for the JVM, written in Go. On real libraries
it compiles 10x faster or more than `kotlinc` in a warm Gradle daemon, and
uses a seventh to a tenth of the memory. The libraries it builds pass their own test
suites ([Survey of real code](docs/survey.md)). It passes all 7,329
`kotlinc` box tests that it runs, and agrees with `kotlinc` on every one
of the 10,876 diagnostics tests it runs ([Conformance](docs/conformance.md)).

It is a prototype: it compiles most of Kotlin but not all of it, and it
checks less than `kotlinc` does ([What it doesn't do](#what-it-doesnt-do)).

## Results

`kc` against `kotlinc` 2.5.0 on a Linux x86_64 cloud machine (4 CPUs,
15 GB), JDK 21: the compile tasks of a Gradle 8.14.3 build, rebuilt in one
warm daemon. `kotlinc` runs warm in the Kotlin daemon, and `kc` on the
`kc -serve` processes the daemon keeps
([the init script](#use-it-in-a-gradle-build)), on one core (`kc -j 1`).

| Project | Files | Lines | `kotlinc` | `kc -j 1` | Speedup |
|:---|---:|---:|---:|---:|---:|
| kotlinpoet 2.4.0 | 39 | 8.7k | 3.21 s | 214 ms | **15.0x** |
| Ktor 3.6.0 (`ktor-io`, `ktor-utils`, `ktor-http`) | 236 | 24k | 6.15 s | 494 ms | **12.4x** |
| kotlinx-coroutines-core 1.11.0 | 169 | 34k | 5.35 s | 462 ms | **11.6x** |

- **On all cores** (`kc -j 4`, the default) `kc` is 12–21x faster than
  warm `kotlinc`: 156 ms, 378 ms and 431 ms.
- **Cold**, with a new JVM per build as on the command line or in CI,
  `kotlinc` takes 13.0 s, 36.6 s and 22.2 s, 45–55x slower than
  `kc -j 1` run as a process (234 ms, 677 ms and 491 ms).
- **Memory:** `kc -j 1` peaks at 104–148 MB, and cold `kotlinc`, with an
  8 GB heap limit, at 0.95–1.05 GB.

How each number is measured, and the full tables with CPU time, are in
[Benchmark](docs/benchmark.md).

## What it doesn't do

`kc` doesn't do all the work `kotlinc` does. It leaves out:

- **Some of the language.** A few features aren't supported.
  [Unsupported Kotlin](docs/unsupported.md) lists them all.
- **Most of `kotlinc`'s checks.** `kotlinc` runs 289 checkers for
  warnings and errors after type checking. `kc` reports every syntax
  error, the errors that type checking finds, and only a few of those
  checkers' errors (opt-in and deprecation, for example), which is why it
  reports only 99.99% of the errors the diagnostics tests expect on their
  lines, all of those under `kotlinc`'s names. Of the
  warnings, it reports more than 170 kinds, such as deprecations, opt-ins,
  useless and unchecked casts, unreachable code and unnecessary safe
  calls: 99.98% of those the diagnostics tests expect.
- **Anything but the JVM.** There is no Kotlin/Native, JS or Wasm.
- **Refusing later features under an earlier `-language-version`.**
- **Incremental compilation, a Gradle plugin and IDE support.**
- **Identical output.** The class files work the same, but differ in
  places. For example, `kc` shares the objects of inline functions where
  `kotlinc` copies them, so it writes 790 classes for
  kotlinx-coroutines-core and `kotlinc` writes 850.
  [Differences from kotlinc](docs/unsupported.md#differences-from-kotlinc)
  lists them.

The checkers don't explain the speedup. In a profile of both compilers
on one thread, `kc` is faster at each phase that both of them run:

| Work | `kotlinc` | `kc -j 1` | Ratio |
|:---|---:|---:|---:|
| Parsing | 7.0 s | 0.47 s | ~15x |
| Resolution and type checking | 21.7 s | 4.06 s | ~5x |
| Checkers (warnings and errors) | 19.5 s | none | |
| Reading the class path | 1.2 s | 0.03 s | |
| Backend, with inlining and writing | 42.7 s | 2.12 s | ~20x |
| **Total** | **92.2 s** | **7.12 s** | **13x** |

Even without its checkers, `kotlinc` would take 73 s, 10x as long as
`kc`. This profile is of 500 generated files (202k lines) in a warm JVM
([Where kotlinc's time goes](docs/benchmark.md#where-kotlincs-time-goes)).

## Why it's faster

- **No JVM.** `kc` starts in milliseconds; a cold `kotlinc` spends
  seconds starting the JVM and warming up the JIT.
- **Parallelism.** `kc` parses, checks bodies and generates class files
  on all cores; `kotlinc`'s frontend uses one.
- **Fewer passes.** `kotlinc`'s time is spread over 96 IR lowerings and
  356 checkers, none above about 1%. `kc` generates code in one pass
  over the checked AST.
- **Lazy inputs.** `kc` indexes the class path in about 30 ms while
  parsing, and decodes a class only when it's first used.

[Design](docs/design.md) describes the pipeline.

## Try it

### Install a release

The [releases](https://github.com/barteo/kotlin-compiler-go/releases) have
`kc` for Linux, macOS and Windows, on x86_64 (`amd64`) and arm64. Each
archive (a `.zip` for Windows, a `.tar.gz` otherwise) holds the binary, this
README, the license and the [Gradle init script](#use-it-in-a-gradle-build). `kc` still needs a JDK, and
`kotlin-stdlib.jar` on the class path for most programs (below).

Set `V` to the release's name, as the releases page lists it:

```sh
V=<release> P=linux_amd64  # or linux_arm64, darwin_amd64, darwin_arm64
curl -fLO https://github.com/barteo/kotlin-compiler-go/releases/download/$V/kc_${V}_$P.tar.gz
curl -fLO https://github.com/barteo/kotlin-compiler-go/releases/download/$V/SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS  # on macOS: shasum -a 256 --ignore-missing -c SHA256SUMS
tar xzf kc_${V}_$P.tar.gz && sudo install kc_${V}_$P/kc /usr/local/bin/
kc -version
```

The macOS binaries aren't signed. If macOS refuses to run one that a browser
downloaded, clear its quarantine with `xattr -d com.apple.quarantine kc`.

On Windows, in PowerShell (`windows_arm64` for arm64), compare the archive's
hash with its line in `SHA256SUMS` before you unpack it, and add the
unpacked folder to `PATH` to run `kc` from anywhere:

```powershell
$V = "<release>"; $P = "windows_amd64"
Invoke-WebRequest -OutFile "kc_${V}_$P.zip" "https://github.com/barteo/kotlin-compiler-go/releases/download/$V/kc_${V}_$P.zip"
Invoke-WebRequest -OutFile SHA256SUMS "https://github.com/barteo/kotlin-compiler-go/releases/download/$V/SHA256SUMS"
(Get-FileHash "kc_${V}_$P.zip").Hash; Select-String "kc_${V}_$P.zip" SHA256SUMS
Expand-Archive "kc_${V}_$P.zip" .
.\kc_${V}_$P\kc.exe -version
```

The Windows binaries aren't signed either, so SmartScreen may warn about
them. On Windows, `-cp` entries are separated by `;`.

### Build from source

Requires Go 1.27.2+ and a JDK. The tests and benchmarks also need
`kotlinc` and `hyperfine`, and the benchmarks Gradle. On macOS: `brew
install go openjdk@21 kotlin hyperfine gradle`. On Linux, get Go from
[go.dev/dl](https://go.dev/dl/) and the rest from your package manager
(for example `apt install openjdk-21-jdk hyperfine`, plus `kotlinc` from
the [Kotlin releases](https://github.com/JetBrains/kotlin/releases) and
Gradle from [gradle.org](https://gradle.org/install/)).

```sh
git clone https://github.com/barteo/kotlin-compiler-go && cd kotlin-compiler-go
go build -o bin/kc ./cmd/kc
bin/kc -d out testdata/run/fizzBuzz.kt
java -cp out FizzBuzzKt
```

`kc` doesn't add the standard library by itself. Put `kotlin-stdlib.jar`,
and any other libraries the program uses, on the class path to compile
and run it. For example, with kotlinx.coroutines, which ships with
`kotlinc`:

```sh
L=$(brew --prefix kotlin)/libexec/lib
CP=$L/kotlin-stdlib.jar:$L/kotlinx-coroutines-core-jvm.jar
bin/kc -cp $CP -d out testdata/run/stdlibCoroutinesBasics.kt
java -cp out:$CP StdlibCoroutinesBasicsKt
```

Arguments can be files or directories. Flags:

| Flag | Meaning |
|---|---|
| `-d` | output directory (default `.`), or a `.jar` file, whose manifest names the class with `main` |
| `-include-runtime` | with `-d x.jar`, add the class path's `kotlin-stdlib` and, without `-no-reflect`, `kotlin-reflect`, as `kotlinc` |
| `-kotlin-home`, `-no-stdlib`, `-no-reflect` | which of a Kotlin distribution's libraries are on the class path, as in `kotlinc`; without `-kotlin-home`, `kc` adds none |
| `-cp`, `-classpath` | jars and directories to compile against |
| `-jdk-home` | JDK whose classes to use, after the class path's (default: `$JAVA_HOME`, or the JDK of `java` on `PATH`) |
| `-no-jdk` | don't use JDK classes |
| `-Xjdk-release` | compile against an earlier Java release's API, as `kotlinc`'s `-Xjdk-release` and `javac`'s `--release`: `1.8` or `8`, or `9` and later, read from the JDK's `lib/ct.sym`. It is also the JVM target, as with `kotlinc`, which refuses another `-jvm-target` |
| `-module-name` | module name, as in `kotlinc` (default `main`) |
| `-friend-paths` | class path entries whose internal declarations are visible (`kotlinc`'s `-Xfriend-paths`) |
| `-opt-in` | opt in to a requirement marker by qualified name, as `kotlinc`'s `-opt-in`; may be repeated |
| `-parcelize`, `-serialization`, `-compose`, `-metro` | apply the parcelize, kotlinx.serialization, Compose and Metro plugins |
| `-P plugin:org.jetbrains.kotlin.allopen:preset=spring` | apply the all-open plugin, as `kotlin("plugin.spring")` does; also `preset=quarkus`, `micronaut` or `jpa`, and `annotation=<name>` |
| `-P plugin:org.jetbrains.kotlin.noarg:preset=jpa` | apply the no-arg plugin, as `kotlin("plugin.jpa")` does; also `annotation=<name>` and `invokeInitializers=true` |
| `-P plugin:org.jetbrains.kotlin.samWithReceiver:annotation=<name>` | apply the sam-with-receiver plugin, as Gradle's `kotlin-dsl` does: a lambda for an interface with the annotation has its method's first parameter as its receiver |
| `-P plugin:org.jetbrains.kotlin.assignment:annotation=<name>` | apply the assignment plugin, as `kotlin-dsl` does: `x = v` for a `val` whose class has the annotation is `x.assign(v)` |
| `-P plugin:org.jetbrains.kotlin.powerassert:function=<name>` | apply the power-assert plugin to the calls of the function, as `kotlin("plugin.power-assert")` does with its `functions`: a failure shows the value of each part of the condition; may be repeated |
| `-lombok`, `-P plugin:org.jetbrains.kotlin.lombok:config=<path>` | apply the lombok plugin, as `kotlin("plugin.lombok")` does: Kotlin code sees the members Lombok gives the module's Java classes; `config` is a `lombok.config` |
| `-P plugin:org.jetbrains.kotlin.parcelize:additionalAnnotation=<name>` | an annotation that does what `@Parcelize` does, with `-parcelize`; may be repeated |
| `-P plugin:androidx.compose.compiler.plugins.kotlin:stabilityConfigurationPath=<path>` | a stability configuration file, with `-compose`; may be repeated. `kc` takes the plugin's other options too, those for tools without effect: see [docs/unsupported.md](docs/unsupported.md) |
| `-P` | a Metro option, as `kotlinc`'s `-P plugin:dev.zacsweers.metro.compiler:key=value`; may be repeated |
| `-Xplugin` | the plugins above by their jars, as `kotlinc` takes them: `kc` runs its own in their place, and refuses another |
| `-jvm-default` | how interface bodies compile, as in `kotlinc` (default `enable`, as `kotlinc`'s: default methods, and `DefaultImpls` classes too) |
| `-jvm-target` | the JVM version the class files are for, as in `kotlinc`: `1.8` (the default), or `9` to `28`; a library's inline functions built for a higher one are errors |
| `-java-parameters` | write the names of methods' parameters into the class files for Java reflection (`java.lang.reflect.Parameter`), as in `kotlinc` |
| `-Xemit-jvm-type-annotations` | write the annotations of the types in declarations' signatures as JVM type annotations too (`RuntimeVisibleTypeAnnotations`), as in `kotlinc` |
| `-Xstring-concat` | how string templates compile for a `-jvm-target` of 9 or later, as in `kotlinc`: `indy-with-constants` (the default: `StringConcatFactory.makeConcatWithConstants`), `indy` (`makeConcat`) or `inline` (`StringBuilder`, as for 1.8) |
| `-Xlambdas` | how lambdas of function types compile, as in `kotlinc`: `indy` (the default: `invokedynamic`, `LambdaMetafactory`) or `class` (a class of its own for each, which extends `kotlin.jvm.internal.Lambda`) |
| `-Xsam-conversions` | how lambdas and function values converted to Java and fun interfaces compile, as in `kotlinc`: `indy` (the default: `invokedynamic`, `LambdaMetafactory`) or `class` (a class of its own for each lambda, a wrapper class for function values) |
| `-Xexplicit-api` | explicit API mode, as in `kotlinc`: `strict` (errors) or `warning` where a public API declaration doesn't say its visibility or its inferred type; `-XXexplicit-return-types` requires only the types |
| `-Xreturn-value-checker` | the return value checker, as in `kotlinc`: `check` warns of unused values of calls of must-use declarations (`@MustUseReturnValues`, and most of the standard library), `full` also takes every declaration of the module as must-use, and `disable` checks nothing; `default`, the default, is `check`; the statuses are written into the metadata as `kotlinc` writes them |
| `-Xmulti-platform` | compile a multiplatform module's sources (`expect` and `actual` declarations, errors without it), as in `kotlinc` |
| `-Xfragments`, `-Xfragment-sources`, `-Xfragment-refines`, `-Xcommon-sources`, `-XXlenient-mode` | a multiplatform module's fragments (source sets) and which refine which, compiled together with expect declarations matched with actual ones, as in `kotlinc` |
| `-Xseparate-kmp-compilation` | with `-Xmulti-platform`, `kotlinc`'s separate compilation scheme: the classes the declarations' signatures name whose supertypes the class path lacks are errors (`MISSING_DEPENDENCY_SUPERCLASS`) |
| `-Xjvm-expose-boxed` | expose every declaration with value classes in its signature that `@JvmExposeBoxed` could expose, as in `kotlinc` |
| `-language-version` | compile as an earlier language version, `2.0` to `2.5` (the default): the features on by default, the metadata's version, and errors that were warnings. A later version's syntax isn't refused |
| `-api-version` | the version of the standard library's API the program may use, as in `kotlinc`: `2.2` to `2.5` (the default); declarations of a later `@SinceKotlin` version are unavailable |
| `-Xjsr305` | the report level of JSR-305's nicknames and defaults (as Spring's `@Nullable` and `@NonNullApi`), as in `kotlinc`: `ignore`, `warn` (the default) or `strict`, `under-migration:level` and `@fq.Name:level`; may be repeated |
| `-Xjspecify-annotations` | the report level of jSpecify's nullability annotations, as in `kotlinc`: `strict` (the default: they make types), `warn` (warnings only) or `ignore` (as if absent, and with them the defaults of JSR-305) |
| `-Xdebug` | keep dead variables in suspend functions for debuggers, as in `kotlinc` |
| `-Xname-based-destructuring` | the name-based destructuring of Kotlin 2.5, as in `kotlinc`: `only-syntax` (the default: `[a, b]` and `(val a, val b)`), `name-mismatch` (also warns of a short form `(a, b)` whose names would change its meaning) or `complete` (the short form `(a, b)` reads the properties `a` and `b`, experimental) |
| `-Xexplicit-context-arguments` | pass context arguments by name, `f(ctx = c)`, as in `kotlinc` (experimental) |
| `-Xcontext-sensitive-resolution` | resolve a name by its expected type, as in `kotlinc`: `RED` for `Color.RED` in `val c: Color = RED`, and `is Left` for a nested class of the subject's sealed class (experimental) |
| `-Xcallable-references-to-contextual` | references to functions and properties with context parameters, `::f`, which bind the context arguments in scope, as in `kotlinc` (experimental) |
| `-Xcompanion-blocks` | companion blocks, `companion { … }` members that are statics of their class, as in `kotlinc` (experimental) |
| `-Xcompanion-blocks-and-extensions` | companion blocks and companion extensions, `companion fun C.f()`, as in `kotlinc` (experimental) |
| `-Xcollection-literals` | collection literals, `[a, b]` calling the expected type's `operator fun of` (of its companion object or companion block) or the standard library's `listOf`, `setOf`, `arrayOf` and the like, as in `kotlinc` (experimental) |
| `-Xlocal-type-aliases` | typealiases declared in a block or a local class, `typealias L = List<String>` in a function's body, as in `kotlinc` (experimental) |
| `-Xconsistent-data-class-copy-visibility` | give a data class's generated `copy()` the visibility of its primary constructor, unless `@ExposedCopyVisibility`, as in `kotlinc`; without it, `copy()` is public and exposing a non-public constructor is a warning |
| `-XXLanguage:+Feature` | turn a language feature on, or off with `-Feature`, as in `kotlinc`: those of the flags above, `EagerLambdaAnalysis` (choose between overloads by their lambdas' results, checked first), `InferThrowableTypeParameterToUpperBound` (infer a Java method's `E extends Throwable` that only a SAM argument's interface has to its bound) `RichErrors` (`error class`, union types `T \| E` and `\|.`), `FullValueClasses` (`value class` without `@JvmInline` of any number of properties, abstract and sealed value classes, `value object`), `ForbidUselessTypeArgumentsIn26` (the useless type arguments that Kotlin 2.6 rejects are errors, not warnings), `ErrorAboutDataClassCopyVisibilityChange` (the warnings of a `copy()` that exposes a non-public constructor are errors), `ReportEscapingCapturedVariable` (with `-Wextra`, warn of a local `var` read in a lambda passed to `Thread`, `Executor.execute` and the like, which another write may change while it runs) and `StrictEquals` (`@EqualityBound` on an `equals` parameter, which `kotlinc` allows only in its own tests), all experimental; a feature as it is by default changes nothing, and any other fails the compile |
| `-Xallow-kotlin-package` | allow the program to declare the `kotlin` package and its subpackages, as in `kotlinc` |
| `-j` | parallel workers (default: all CPUs) |
| `-version` | print `kc`'s version and exit |
| `-time` | print per-phase timings |
| `-features` | print each diagnostic with its severity, name and unsupported feature, tab-separated |
| `-Wextra` | also report the warnings of `kotlinc`'s extra checkers (`UNREACHABLE_CODE`), as in `kotlinc` |
| `-Xescaping-functions` | with `-XXLanguage:+ReportEscapingCapturedVariable`, add (`+fq.name`) or remove (`-fq.name`) a function whose lambda arguments are judged for escaping local variables, as in `kotlinc`; a list separated by commas |
| `-Xuse-fir-experimental-checkers` | also report the warnings of `kotlinc`'s experimental checkers (`REDUNDANT_INTERPOLATION_PREFIX`, `EMPTY_RANGE`), as in `kotlinc` |
| `-Werror` | fail if there are warnings, as in `kotlinc` |
| `-Xwarning-level` | `NAME:error`, `NAME:warning` or `NAME:disabled` for a warning's name, as in `kotlinc`; several are separated by commas |
| `-nowarn` | don't print warnings (and don't fail with `-Werror`), as in `kotlinc` |
| `-Xrender-internal-diagnostic-names` | print each diagnostic's name before its message, `[UNNECESSARY_SAFE_CALL]`, as in `kotlinc` |
| `@file` | the arguments in `file`, separated by whitespace and grouped by quotes, as `kotlinc`'s and `java`'s argument files |

The options may come among the files. `kc` also takes `kotlinc`'s options that change nothing for it: those that turn on what Kotlin 2.5 does by default (`-Xcontext-parameters`, `-Xwhen-guards`), and those of how `kotlinc` works or what it reports about itself (`-Xbackend-threads`, `-Xreport-perf`). It refuses the others it knows, such as `-Xjava-direct`, and warns of an unknown `-X` option, as `kotlinc` does.

`kc -serve` compiles again and again for a tool that runs many small
compiles: each line of stdin is one compile's arguments as a JSON array,
answered on stdout with its exit code and output. It keeps the JDK's
index and the classes it read from jars for the compiles after, which
is most of a small compile's work. The build's own outputs on a
module's class path, its earlier modules' class directories after the
jars and the entries `-build-cp` names, are read anew for each compile
over the kept jars. `kc -serve -libraries N` keeps the N class paths
that no compile is using (16 by default), dropping the least recently
used. It also keeps the names of the classes it last wrote to each
output directory, and creates their files while the next compile to the
directory is parsed and checked ([Writing](docs/design.md#writing)).
The conformance tests use it
([Conformance](docs/conformance.md#long-lived-kc)), as does the Gradle
init script below ([Benchmark](docs/benchmark.md#results)).

### Use it in a Gradle build

There is no Gradle plugin. [tools/gradle/use-kc.init.gradle.kts](tools/gradle/use-kc.init.gradle.kts) is an init script that makes every Kotlin/JVM compile task of a build run `kc` instead of `kotlinc`: `compileKotlin`, Android's `compile<Variant>Kotlin`, and a multiplatform module's `compileAndroidMain` and `compileKotlinJvm`. `kc` gets the task's own sources, Java sources, class path, friend paths, module name, `-jvm-default` mode, JVM target, explicit API mode, API version (`apiVersion` and `-api-version`), the markers it opts in to (`optIn` and `-opt-in`), `-Xjvm-expose-boxed`, `-Xjsr305`, `-Xjspecify-annotations`, `-Xjdk-release`, `-XXLanguage`, `-Xname-based-destructuring`, `-Xexplicit-context-arguments`, `-Xcontext-sensitive-resolution` and the other options in the table above among its free arguments, `javaParameters`, `allWarningsAsErrors`, `extraWarnings` (a language feature `kc` can't turn on fails its compile, and `kotlinc` then compiles the module, see `KC_STRICT`), `-Xmulti-platform` for a multiplatform module and Compose, kotlinx.serialization, Parcelize and Metro plugins, with Metro's options. A module compiles against its class path and then the JDK of its Java toolchain, so an Android module's `android.jar` stands in for the JDK's classes. Dexing, R8, javac and packaging then use `kc`'s classes. It is meant for fast local builds; CI and release builds should keep `kotlinc`.

```sh
KC=$PWD/bin/kc ./gradlew assembleDebug --init-script /path/to/kotlin-compiler-go/tools/gradle/use-kc.init.gradle.kts
```

The tasks compile on `kc -serve` processes that the Gradle daemon keeps for its later tasks and builds, as it keeps `kotlinc` warm in the Kotlin daemon. A server keeps the JDK's index and what it read of each module's libraries for that module's next compile, and reads the build's own outputs on the class path, the jars and directories under the root project's directory, anew each time. A task goes to the server that compiled it last if that one is free, and a new server starts when all are busy, so there are as many as the build ran tasks at once, each of about 200 MB for Ktor's modules. A server that fails, or that runs a `kc` binary since replaced, is replaced, and a task whose server didn't answer runs `kc` as a process of its own. On Ktor's three modules the compile tasks take 683 ms this way at `-j 1` and 454 ms at `-j 4`, against 7.1 s with warm `kotlinc` ([bench/results/time-ktor.md](bench/results/time-ktor.md), from `bench/ktor-time.sh`). `KC_SERVE=0` runs a process per task.

If `kc` fails on a module, `kotlinc` compiles that module and the build log says so. A module that uses a compiler plugin `kc` doesn't apply, such as one that generates code the program needs, is also left to `kotlinc`, with a warning that names the plugin, and so is one with a free compiler argument that `kc` doesn't know and that may change its class files, such as `-Xno-optimized-callable-references`. `kc` has no language versions and no progressive mode: a module that sets one is compiled without it, and the build log says so once. `kc` compiles whole modules, so the tasks are not incremental. A new `kc` binary recompiles every module, and a build without the init script recompiles with `kotlinc`.

`kc` follows one `kotlinc` release, which `kc -kotlin-version` prints (2.5.0, which CI checks it against). A module whose Kotlin Gradle plugin is of another minor version, such as 2.6.0, is left to `kotlinc` with a warning, as `kc` would compile it by other rules. Another patch or pre-release version, such as 2.5.0-RC2 or 2.5.20, only warns once, as its class files may differ in small ways.

| Variable | Meaning |
|---|---|
| `KC` | the `kc` binary (default: `kc` on `PATH`) |
| `KC_STRICT` | `1`: a `kc` failure, an unsupported compiler plugin or argument, or another Kotlin minor version fails the build instead of falling back to `kotlinc` |
| `KC_SKIP` | comma-separated task paths to leave to `kotlinc`, such as `:app:compileDebugKotlin` |
| `KC_ANY_KOTLIN` | `1`: `kc` compiles a module whatever the project's Kotlin version |
| `KC_VARIANTS` | comma-separated Android build types or variants, such as `debug` or `freeDebug`, to compile with `kc`; every other variant keeps `kotlinc` |
| `KC_KSP` | the directory of kc's KSP backend, which also runs the KSP tasks on kc (below) |
| `KC_IGNORE_ARGS` | comma-separated free compiler arguments, as `-Xno-optimized-callable-references`, that `kc` may leave out instead of leaving the module to `kotlinc` |
| `KC_IGNORE_PLUGINS` | comma-separated compiler plugins, as `artifact` or `group:artifact`, that `kc` may leave out because the program works without them (default: `compose-stability-compiler`) |
| `KC_METRO_FACTORIES` | `1`: modules that use Metro also get Metro's factory classes and metadata (`kc`'s option `generate-factories=true`), so that the graphs of modules that `kotlinc` compiles can use them ([docs/metro-factories.md](docs/metro-factories.md)) |
| `KC_JDK_HOME` | the JDK to compile against, in place of the task's Java toolchain |
| `KC_SERVE` | `0`: each task runs `kc` as a process of its own instead of on the daemon's `kc -serve` processes |
| `KC_SERVE_LIBRARIES` | how many modules' class paths a server keeps, its `kc -serve -libraries` (default 16) |
| `KC_JOBS` | `kc`'s `-j`, how many goroutines check and generate code (default: one per CPU) |

`KC_VARIANTS` keeps `kc` out of the variants it doesn't list, so the init script can stay on for every build of a project while a release build is compiled by `kotlinc` alone:

```sh
KC_VARIANTS=debug KC=$PWD/bin/kc ./gradlew assembleDebug assembleRelease --init-script /path/to/kotlin-compiler-go/tools/gradle/use-kc.init.gradle.kts
```

An entry is a build type, which covers each variant of that type (`debug` covers `freeDebug` and `paidDebug`), or one variant's name. A listed variant's unit and instrumented tests go with it. The compile task of any other variant is left as it is: it gets neither the `kc` step nor the binary as an input, so it stays up to date after a `kotlinc` build and never reuses classes `kc` wrote. A module without variants, such as a Kotlin/JVM library, is part of every variant that depends on it, so `kc` compiles it only in a build that runs tasks of listed variants and of no other, as `assembleDebug` does; in the build above, and in one that runs no variant's tasks at all, `kotlinc` compiles it. When that module was last compiled by `kc`, Gradle runs its compile task again with `kotlinc`. A task of an Android module whose variant the script cannot tell keeps `kotlinc`. An empty `KC_VARIANTS` lists nothing, so `kotlinc` compiles everything.

With `KC_KSP`, the KSP tasks (`kspKotlin`, `ksp<Variant>Kotlin`) of the modules and variants `kc` compiles run KSP on [kc's KSP backend](docs/analysis-api.md), in KSP's own Gradle plugin. `jvm/kc-aa/build.sh` writes the directory:

```sh
jvm/kc-aa/build.sh
KC_KSP=$PWD/jvm/kc-aa/build/kc-ksp KC_VARIANTS=debug KC=$PWD/bin/kc ./gradlew assembleDebug --init-script /path/to/kotlin-compiler-go/tools/gradle/use-kc.init.gradle.kts
```

Such a task keeps its processors, options and output directories. Its KSP class path becomes the directory's loader and KSP API jars and, from its own, KSP's configuration classes, the Kotlin standard library and kotlinx.coroutines. Those are all a processor sees of KSP, as with stock KSP: the libraries kc's backend runs on, kotlin-compiler's bundled Guava among them, are in a class loader of their own, so a processor uses the Guava or kotlinx.serialization it brings. `KC_VARIANTS` and `KC_SKIP` choose KSP tasks as they choose compile tasks, so the KSP task of a variant that isn't listed stays stock KSP's and never loads kc. If the run on kc fails, stock KSP processes the module in the same task and the build log says so; with `KC_STRICT=1` the task fails. An error a processor reports, or an exception it throws, fails the run on kc too, and stock KSP still runs, because a wrong answer from kc can be what the processor complains about. Such errors are reported once: the run on kc holds them back, so when stock KSP fails as well the build log has stock KSP's messages only, and when stock KSP passes, the task passes and one line of the log says that the processors reported errors on kc alone, a bug in kc worth reporting, followed by those errors. With `KC_STRICT=1` the errors on kc are printed as they are reported. A build that changes which of the two runs a task runs the task again.

KSP's Gradle plugin loads the processors' classes anew for every task of every build, so each run starts on code the JVM has not compiled yet. KSP on kc keeps them loaded instead, for as long as the processors' jars stay the same, and the tasks and builds of a daemon share them. A processor then keeps its static state from one run to the next. For a processor whose state from one run breaks the next, `KC_KSP_KEEP=0` loads them anew for every task.

Between builds, KSP on kc keeps the parsed files, the models and the class paths of the modules whose KSP tasks ran last, so that the build after an edit parses and checks only what changed. In a large project that is gigabytes of the daemon's memory, for a second or less of such a build. With `KC_KSP_FORGET=1` a run keeps nothing for the next. Either way, the memory a run's checks leave free goes back to the system two seconds after the last KSP task of a build ends.

The daemon loads the directory's `libkc.so` once and keeps it, so every build in a daemon has to name the same directory and the same file: after building kc again, restart the daemon. It is checked with the KSP Gradle plugin 2.3.12 and 2.3.13 on Linux; `jvm/kc-aa/gradle.sh` runs Moshi's, Dagger's and Room's processors this way and compares their output with stock KSP's.

[bench/kotlinpoet/kc.init.gradle.kts](bench/kotlinpoet/kc.init.gradle.kts) is a narrower version that the kotlinpoet benchmark uses.

### Repeat the benchmark

```sh
git clone --depth 1 --branch 1.11.0 https://github.com/Kotlin/kotlinx.coroutines.git \
  "${TMPDIR:-/tmp}/kc-survey/kotlinx-coroutines-1.11.0"
COOLDOWN=0 RUNS=3 WARM_RUNS=10 bench/coroutines-time.sh
```

`bench/coroutines-time.sh` builds `kc`, downloads the library's
dependencies from Maven Central, compiles it with both compilers using
its Gradle build's options, builds it with Gradle with each of them, and
writes the tables to
[bench/results/time-coroutines.md](bench/results/time-coroutines.md).
It expects `kotlinc` and the JDK where Homebrew installs them; set
`KOTLIN_HOME` and `JAVA_HOME` otherwise. `bench/kotlinpoet-time.sh` and
`bench/ktor-time.sh` time the other two libraries
([Benchmark](docs/benchmark.md#running)).

## Documentation

- [Unsupported Kotlin](docs/unsupported.md): what `kc` doesn't support, and
  where its output differs from `kotlinc`'s
- [Design](docs/design.md): the pipeline, type checking, class file
  generation, the inliner, coroutines and compiler plugins
- [Benchmark](docs/benchmark.md): how `kc` is measured against `kotlinc`,
  and the results
- [Survey of real code](docs/survey.md): which features real libraries use,
  and libraries built with `kc` and tested end to end
- [Conformance](docs/conformance.md): `kotlinc`'s own box and diagnostics
  tests run against `kc`
- [PSI and analysis](docs/psi.md): the public parser and analysis API for
  linters and other tools

## PSI API

Package [`psi`](psi/doc.go) is a public, lossless Kotlin parser whose trees
have the shape of the Kotlin compiler's PSI: the same element kinds, nesting,
whitespace and comment placement, and syntax error messages. Linters and
other tools use it without a JVM:

```go
s := psi.Parse("A.kt", text)
for _, d := range s.DeclarationNodes() {
    fmt.Println(d.Kind(), d.Name())
}
```

Its tests compare every tree with stock Kotlin's, from dumps made by
[`tools/psidump`](tools/psidump/README.md).

Package [`analysis`](analysis/analysis.go) runs `kc`'s checker on psi
snapshots and reports what it resolved, keyed by psi node: expression
types, symbols, calls, `when` coverage, smart casts, unreachable code and
more:

```go
r, err := analysis.AnalyzeArena(ctx, analysis.Config{ClassPath: cp}, snapshots)
if err != nil { ... }
if d := r.Diagnostics(); len(d) > 0 { ... } // errors; facts of what kc resolved, if any
f, ok := r.Fact(analysis.ElementID{Snapshot: s.ID(), Node: n.ID()})
```

See [docs/psi.md](docs/psi.md) for how both work.

## Tests

```sh
go test ./...
```

Tests use the JDK in `$JAVA_HOME`, or the JDK of `java` on `PATH`. On macOS
`/usr/bin/java` is only a launcher, so set `JAVA_HOME`, for example
`export JAVA_HOME=$(/usr/libexec/java_home -v 21)`. Without a JDK, tests fail
with unresolved references to Java classes such as `HashMap`.

Tests that need the standard library find `kotlin-stdlib.jar` in `$KOTLIN_HOME/lib` or next to `kotlinc` on `PATH`, and are skipped without it. Tests that compare with `kotlinc` are skipped if it isn't on `PATH`. They keep what `kotlinc` writes in a cache, `kc/kotlinc` in the user's cache directory (`~/.cache` on Linux, `~/Library/Caches` on macOS), keyed by the `kotlinc` and its JRE, the flags and the contents of the sources, jars and class directories `kotlinc` is given, so a run compiles again only what changed: `KC_KOTLINC_CACHE` names another directory, and `KC_KOTLINC_CACHE=off` runs `kotlinc` every time. The kotlinx.serialization 1.9.0, Compose runtime 1.9.2 and Metro 1.6.0 tests use jars from Gradle's cache, or from `KC_SERIALIZATION_CP`, `KC_COMPOSE_CP`, and `KC_METRO_CP` (Metro's runtime) with `KC_METRO_PLUGIN` (its compiler plugin), and are skipped without them. The Metro interop tests also use javax.inject 1, jakarta.inject-api 2.0.1, Dagger 2.57 and Metro's `interop-javax`, `interop-jakarta` and `interop-dagger` 1.6.0, from Gradle's cache or `KC_METRO_INTEROP_CP`, the jars separated by colons.

- `testdata/run/`: programs compiled with `kc` and run under
  `java -Xverify:all`. Output must match `*.out`, which
  `testdata/gen_expected.sh` generates with `kotlinc`. A directory is a
  multi-file program with `main` in `main.kt`.
- `testdata/lib/`: a library compiled by `kc` and a program compiled
  against it by `kc` and by `kotlinc`. Both must produce `X.out`.
- `testdata/errors/`: each `// ERROR <text>` comment marks a line that must
  produce a diagnostic containing that text.
- `TestCoroutineShapes`: compares `kc`'s and `kotlinc`'s coroutine classes;
  differences must be listed in `testdata/coroutine-shapes.golden`.
- Package tests in `internal/` cover the parser, Kotlin metadata, class
  file frames and methods, the inliner and class path loading.

## Releasing

A release is named `<kotlin>-<n>`: the Kotlin release whose `kotlinc` `kc`
is checked against (`KOTLIN_VERSION` in
[.github/workflows/pr-checks.yml](.github/workflows/pr-checks.yml)), and
`kc`'s n-th release for it, starting at 1 for each Kotlin release. To
release, push an annotated tag of that name on a commit of `main` whose
checks passed:

```sh
git tag -a <kotlin>-<n> -m "kc <kotlin>-<n>" && git push origin <kotlin>-<n>
```

[.github/workflows/release.yml](.github/workflows/release.yml) builds the six
archives (Linux, macOS and Windows, on amd64 and arm64), runs each binary on
its own platform, and publishes them with `SHA256SUMS` and notes generated from the merged pull requests. It fails on a
tag whose Kotlin release isn't `KOTLIN_VERSION`. A suffix after `<n>`, such
as `-rc.1`, makes a prerelease. Running the workflow by hand
builds and tests the archives without publishing them.

## License

Apache License 2.0, the same as `kotlinc`. See [LICENSE](LICENSE). Package
`psi` translates parts of Kotlin's and IntelliJ's parser; see
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

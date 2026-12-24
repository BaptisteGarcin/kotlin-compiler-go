# Conformance with kotlinc's own tests

```sh
bench/kotlin-tests.sh box            # 7,740 box tests, about 20 s after the first clone
bench/kotlin-tests.sh diagnostics    # 11,608 diagnostics tests, about 45 s
```

The [survey](survey.md) counts the features real code uses, but can't say
whether `kc` gets their semantics right, or rejects what `kotlinc`
rejects. The Kotlin repository's own tests can:

- **Box tests** (`compiler/testData/codegen/box`): small programs whose
  `fun box(): String` returns `"OK"`. Each is compiled by `kc` and run.
- **Diagnostics tests** (`compiler/testData/diagnostics`): sources whose
  markup, `<!NAME!>code<!>`, marks the diagnostics `kotlinc` reports.
  Each is compiled by `kc` without its markup, and whether `kc` rejects
  it is compared with `kotlinc`.

The script makes a sparse checkout of JetBrains/kotlin at the tag of the
installed Kotlin (`v2.5.0-RC2`) in `$TMPDIR`, with the test data and the
files that declare the diagnostics, and runs `bench/conformance`. It
writes [bench/results/box.md](../bench/results/box.md) and
[bench/results/diagnostics.md](../bench/results/diagnostics.md), each
with a `.tsv` file beside it: one line per test, with its path, category,
key and detail. Flags after the mode go to the harness:

- `-filter when/` runs the tests whose path starts with it.
- `-list FILE` runs the tests whose paths the file lists, one a line
  (the first field of a TSV line; `#` starts a comment).
- `-errors FILE` (diagnostics) writes `kc`'s errors on lines where the
  markup expects no diagnostic to a TSV file: the test, its category, the
  file and line, the error's name and the message. It leaves out errors
  of a kind the test's `DIAGNOSTICS` directive switches off. `bench/kotlin-tests.sh diagnostics` writes
  it to [bench/results/diagnostics-stray.tsv](../bench/results/diagnostics-stray.tsv),
  the backlog of errors `kotlinc` doesn't report.
- `-marks FILE` (diagnostics) writes each diagnostic the markup expects
  to a TSV file: the test, its category, the file and line, the
  diagnostic and its severity, and `hit` if `kc` reported on its line an
  error, for an error, or the same warning, for a warning, or `miss`,
  followed for a missed error or warning by its cause.
- `-warnings FILE` (diagnostics) writes `kc`'s warnings on lines where
  the markup doesn't expect them, other than those a test's `DIAGNOSTICS`
  directive switches off, to a TSV file: the test, its category, the
  file and line, the warning and its message. Warnings in the shared
  helper files, which the markup doesn't cover, aren't counted, nor
  `ERROR_SUPPRESSION` in a test with `DONT_WARN_ON_ERROR_SUPPRESSION`,
  nor `NEWER_VERSION_IN_SINCE_KOTLIN` in one with `API_VERSION`, which
  the test infrastructure drops. As in the test infrastructure
  (`DEFAULT_UNUSED_DIAGNOSTICS`), the unused warnings, `UNUSED_VARIABLE`,
  `UNUSED_PARAMETER`, `UNUSED_EXPRESSION` and the like, count as switched
  off but in `tests/controlFlowAnalysis/` and `tests/extraCheckers/`, and
  in `tests/crv/` and `tests/crvFull/` but for `UNUSED_VARIABLE`, unless
  the test asks for them, with `DIAGNOSTICS: +NAME` or a mark of the
  warning: kotlinc reports them, but the markup of the other tests never
  expects them.
- `-baseline bench/results/box.tsv -o "" -tsv ""` compares a run with the
  committed one, printing the tests that stopped passing and those that
  started, and fails if any stopped. The baseline is read before the run,
  so a run can also write its results over it.
- `-missed FILE` (diagnostics) writes each expected error `kc` doesn't
  report on its line to a TSV file: the test, the file and line, the
  diagnostic and why it was missed (see below). `bench/kotlin-tests.sh
  diagnostics` writes it to
  [bench/results/diagnostics-missed.tsv](../bench/results/diagnostics-missed.tsv),
  the backlog of missed errors.
- `-missed-baseline bench/results/diagnostics-missed.tsv` (diagnostics,
  with `-baseline`) compares a run's missed errors with that file's, and
  fails if `kc` misses an error it reported on its line before. Tests
  that weren't type-checked in either run, such as unsupported ones,
  are left out.
- `-missed-warnings FILE` and `-missed-warnings-baseline FILE`
  (diagnostics) do the same for the expected warnings `kc` doesn't report
  on their lines, by their names.
  `bench/kotlin-tests.sh diagnostics` writes them to
  [bench/results/diagnostics-missed-warnings.tsv](../bench/results/diagnostics-missed-warnings.tsv),
  the backlog of missed warnings. A warning's cause is *syntax-error*
  (in a range recovery left out), *module-not-compiled* or
  *missing-check*.
- `-misnamed FILE` and `-misnamed-baseline FILE` (diagnostics) do the
  same for the expected errors `kc` doesn't report under their names on
  their lines: each line has the test, the file and line, the
  diagnostic, and the names of `kc`'s errors on the line (`-` for one
  `kc` doesn't name), or `missed` if there are none. `kc` gives each
  error the name `kotlinc` gives it, as it does its warnings, so an
  error on the right line under another name is a different error, or
  the right one called something else. The report tells these apart: an
  error is *secondary* where each of `kc`'s errors on its line is another
  one the line expects (`kc` found the line's error, but not this one,
  which `kotlinc` reports too), and *other name* where none is.
  `bench/kotlin-tests.sh diagnostics` writes it to
  [bench/results/diagnostics-misnamed.tsv](../bench/results/diagnostics-misnamed.tsv),
  the backlog of misnamed errors.
- `-errors-baseline bench/results/diagnostics-stray.tsv` (diagnostics,
  with `-baseline`) compares a run's errors on lines where the markup
  expects no diagnostic with that `-errors` file's, by the test, the file
  and line and the error's name, and fails if `kc` reports one it didn't.
  Tests that weren't type-checked in either run are left out.
- `-jvm-target 17` compiles the modules without a `JVM_TARGET`
  directive for that target.
- `-kotlinc kotlinc -sample 100` runs a random sample with `kotlinc`
  instead of `kc` (see [Checking the harness](#checking-the-harness)).
- `-serve=false` starts a `kc` process for each module, instead of
  long-lived ones (see [Long-lived kc](#long-lived-kc)).

### Long-lived kc

Most of compiling a test is work every test repeats: indexing the JDK's
28,900 classes, and reading the standard library's default imports and
the classes the test uses. Compiling an empty file takes about 62 ms of
CPU, and the median test 66 ms. So the harness compiles on `-j`
processes of `kc -serve`, each of which keeps the class path and the
library it reads it with (`driver.Libraries`) for its next compiles,
and leaves each test's own classes to that test's check, as
`analysis/ka` does for KSP. Only class paths of the JDK and jars are
kept, keyed by their size and modification time and by the settings the
library reads classes with. A later module of a test, compiled against
the output directories of the modules it depends on after the jars,
reads those directories as a layer over the kept jars
(`classpath.Path.Layer`, `check.Library.Layer`): the layer indexes and
decodes only the directories' classes and keeps them, and what checking
computes from them, to that compile. A directory whose packages the
jars also have, or that has a JDK class, gets a class path of its own,
as does a class path that starts with a directory.

On 4 CPUs this takes each suite from about 3 minutes to 10 to 15
seconds; each server peaks at about 225 MB.

| Suite (4 CPUs) | A process a module | Long-lived |
|:---|---:|---:|
| box | 2 min 53 s | 14 s |
| diagnostics | 2 min 57 s | 9 s |

Those times are from before the diagnostics tests with Java sources
ran. A compile with Java sources gets a class path of its own, since
the sources are added to it, so those 1,221 tests take most of the
diagnostics suite's 45 s now.

A server compiles one test at a time, so a panic, which ends it with
its trace as it would end `kc`, is charged to the test that caused it,
and a new server takes the next. A server also exits after any failure
that isn't a diagnostic, such as code generation that panicked and
recovered, so no later test sees what it left behind. Both modes put
every test in the same category and write the same reports. Their
class files differ only where `kc` differs from run to run anyway, in
the order of some members, and in one test where `kc`'s result depends
on whether `lazy` was used before (`regressions/objectInsideDelegation.kt`: a
signature `kotlinc` doesn't write at all), which a warm library looks
like. `-serve=false` rules out such order effects.

## Box tests

The harness compiles a test's modules (`// MODULE: main(lib)(friend)`,
`// FILE: a.kt`, where the code before a module's first `// FILE:` is
that file's start) in order, each against the modules it names as
dependencies and friends, as the test infrastructure does: only those,
not theirs, so a library's own dependencies are missing from the class
path unless the module names them too. Friends' output directories are
also its `-friend-paths`. It compiles with `kc -features`, which names the unsupported feature behind an error.
It then runs `box()` in a fresh class loader of a long-lived JVM
(`bench/conformance/BoxRunner.java`), with a 10 s timeout. As the test
infrastructure does, it puts the JetBrains annotations
(`org.jetbrains.annotations`), the standard library and kotlin-test on
the class path (and kotlin-reflect for `WITH_REFLECT`), adds the helper
sources for `WITH_COROUTINES`, `CHECK_TYPE` and `INFERENCE_HELPERS`,
turns `OPTIONAL_JVM_INLINE_ANNOTATION` into `@JvmInline` and
a module's `JVM_DEFAULT_MODE` and `JVM_TARGET` (or the test's, before
its first module) into `-jvm-default` and `-jvm-target`, removes
diagnostic markup, and looks for `box()` in the class `kotlinc` puts it
in. A multiplatform test's modules that others refine (`dependsOn`)
are compiled as fragments of each platform module that refines them,
with `-Xmulti-platform`, `-Xfragments`, `-Xfragment-refines` and
`-Xfragment-sources` (each module's default file named
`module_<module>_<test>.kt`, as the infrastructure names it), and a
single-module one as one fragment. It skips tests for other backends, tests `kotlinc`'s JVM backend
ignores, and tests that need `LANGUAGE` features, compiler arguments,
and the one test that
compiles only against a JDK before 21 (`extensionFunctions/kt475`:
there `array.last = "5"` assigns the synthetic `val` of JDK 21's
`ArrayList.getLast()`, which `kotlinc` rejects too). A `LANGUAGE` that
only sets features as Kotlin 2.5 has them by default doesn't count:
the harness reads which features are on by default from the
checkout's `LanguageVersionSettings.kt` (`enum class LanguageFeature`:
those whose `sinceVersion` is `LATEST_STABLE` or earlier), so
`+ContextParameters` or `-ForbidParenthesizedLhsInAssignments` changes
nothing, while a feature still experimental in 2.5 (no `sinceVersion`,
such as `+ContractSyntaxV2`), one turned off that is on, or a name that
isn't a feature skips the test. The features `kc` turns on and off as
`kotlinc` does (`kcFeatures` in `bench/conformance/features.go`: the
name-based destructuring ones, `ExplicitContextArguments`,
`ContextSensitiveResolutionUsingExpectedType`, `CompanionBlocks`,
`CompanionExtensions`, `CollectionLiterals`,
`CollectionLiteralsBasedAnnotationResolution`, `EagerLambdaAnalysis`,
`InferThrowableTypeParameterToUpperBound`, `RichErrors`, `StrictEquals`, `FullValueClasses`,
`CallableReferencesToContextual`,
`DataClassCopyRespectsConstructorVisibility`,
`ErrorAboutDataClassCopyVisibilityChange` and
`ProhibitGenericQualifiersOnConstructorCalls`) don't: the harness passes them as
`-XXLanguage:+Feature` or `-Feature`, to `-kotlinc` too. The test infrastructure also gives
some directories' tests a feature without a `LANGUAGE` line (its
`forTestsMatching` blocks, see *Diagnostics tests*); no box test
directory gets one. `javaDirect/` is skipped (`-Xjava-direct`): those
are the regression tests of the Java facade over a syntax tree
(`compiler/java-direct`), whose own test classes run every test with
`-Xjava-direct`; no directive asks for it.

A test's Java sources are read by `kc` as in the diagnostics tests (see
*Diagnostics tests*), and those of the last module, which call its
Kotlin code, are then compiled with `javac` against its classes, into
the directory `box()` runs from; `javac`'s errors count as linkage
errors, as they mean that something the Java code calls isn't there.
`-suite` runs the tests of another directory of `compiler/testData`
than `codegen/box`, such as `codegen/boxJvm`, whose tests mix Kotlin
and Java more; `bench/kotlin-tests.sh` checks out
`codegen/boxJvm/inlineClasses/jvmExposeBoxed` for it. Tests with
`JVM_EXPOSE_BOXED` are compiled with `-Xjvm-expose-boxed`, and those
with `API_VERSION`, by both compilers, with `-api-version`; those of an
API version `kotlinc` 2.5 no longer supports (1.x to 2.1) or of one
later than its language version are skipped, in both modes.

| Category | What happened |
|:---|:---|
| pass | `box()` returned `"OK"` |
| parse/unsupported | `kc` doesn't support a feature (`syntax.Error.Feature`), or can't parse the code |
| check error | `kc`'s checker rejected valid code |
| crash | `kc` panicked, ran out of stack, or timed out |
| codegen error | `kc` checked the code but couldn't generate it |
| VerifyError | the JVM rejected a class (`VerifyError`, `ClassFormatError`) |
| linkage error | another `LinkageError`, or no `box()` where `kotlinc` puts it |
| exception | `box()` threw |
| wrong result | `box()` returned something else |
| timeout | `box()` ran for more than 10 s |

The last five are silent miscompilation: `kc` accepted the program and
wrote classes that don't do what `kotlinc`'s do.

## Diagnostics tests

The JVM tests are those of `tests/`, `testsWithStdLib/`,
`testsWithJvmBackend/`, `testsWithAnyBackend/` and
`foreignAnnotationsTests/`, without the variant
files (`.ll.kt`, `.latestLV.kt`, ...). A test is **invalid** if it marks
an error or its `RUN_PIPELINE_TILL` stops it before code generation
(`FRONTEND`, `FIR2IR`, or `LOWERINGS`, the lowerings before a klib's
serialization, which two tests for any backend name); one that runs to
the backend (`CODEGEN`, `BACKEND` before Kotlin 2.5) can still mark the
JVM backend's errors, such as `CONFLICTING_JVM_DECLARATIONS`. Severities
come from the declarations of the diagnostics (`FirErrors`,
`FirJvmErrors`, `FirSyntaxErrors`, `JvmBackendErrors`,
`CommonBackendErrors`), and a deprecation's from its name in the markup
(`NAME_ERROR` or `NAME_WARNING`).

| Category | `kotlinc` | `kc` |
|:---|:---|:---|
| rejects invalid | rejects | rejects |
| accepts valid | compiles | compiles |
| **accepts invalid** | rejects | compiles |
| **rejects valid** | compiles | rejects |
| parse/unsupported | either | uses a feature it doesn't support, or can't parse the code |

Accepting invalid code is a correctness bug, not a missing feature. The
report ranks those tests by the errors they expect, with *only error*
counting the tests one check alone would fix. Since `kc` reports many
errors per file, it also checks each expected error for one of `kc`'s on
its line, and lists `kc`'s errors on lines that expect none. Warnings
don't change a test's category: the report counts, by warning, those the
tests expect that `kc` reports on their lines and those it reports on
lines that don't expect them, which `-Werror` would turn into rejected
valid code, and lists the warnings `kc` doesn't report.

Four things differ from the test infrastructure:

- **The standard library.** Without `WITH_STDLIB` (or `WITH_REFLECT`,
  or a directory whose test class adds it: `testsWithStdLib/`,
  `tests/unsignedTypes/`, `tests/collectionLiterals/stdlibTypes/`,
  `tests/jvm/`, `tests/testsWithJava17/` and `tests/testsWithJava21/`),
  the infrastructure gives `kotlinc` an unpublished minimal library
  (`libraries/stdlib/jvm-minimal-for-test`): the built-in classes, but
  of the top-level functions only a few (`Standard.kt`'s, contracts,
  `contextOf`, `enumEntries`), and no unsigned types. The harness gives
  `kc` a stand-in, `minimal-stdlib.jar` in its work directory, which it
  builds from `kotlin-stdlib.jar` at startup: every class but the
  unsigned types, those of packages the minimal library doesn't have
  (such as `kotlin.math` and `kotlin.properties`, but the runtime's
  `internal` ones), those of `kotlin.reflect`, which the minimal library
  has only in its `.kotlin_builtins` files, so that both compilers read
  them from there, with fewer members (`KCallable` has no `call`), and
  the file facades (and multifile parts) that
  declare a public top-level function or property the minimal library
  doesn't have, with a module file that lists only the parts it keeps,
  so an import of another package is unresolved. A test can still resolve what it expects not to through what the
  two differ by. The most common such call, `x.hashCode()` or
  `x.toString()` on a nullable `x` that the markup expects to be an
  `UNSAFE_CALL` (or that it can't be smart cast, a
  `SMARTCAST_IMPOSSIBLE`), would resolve to the full library's `Any?`
  extension in a test with it: the harness calls an extension of `Any`
  that it declares at the end of the file instead, which both compilers
  then reject unless `x` is smart cast to non-null. It does the same for
  a bound reference, `x::hashCode`, that the markup expects to be an
  `UNSAFE_CALLABLE_REFERENCE`. `WITH_KOTLIN_JVM_ANNOTATIONS` puts
  `kotlin-annotations-jvm.jar` (`-annotations-jvm`) on the class path.
- **The `CHECK_TYPE` helpers** declare names (`_`) that `kotlinc` reports
  outside the infrastructure. A test that adds them stops in the
  frontend even when valid, so only its marks count.
- **Directory options.** Directories whose test classes give `kotlinc`
  options are compiled with them where `kc` has them (explicit API mode in
  `testsWithExplicitApi/`, explicit return types in
  `testsWithExplicitReturnTypes/`, as for the `EXPLICIT_API_MODE`
  directive; the return value checker's `check` mode in `crv/` and `full`
  in `crvFull/`, as for the `RETURN_VALUE_CHECKER_MODE` directive, and
  the checker disabled elsewhere, as the test infrastructure has it), and
  skipped where it doesn't (`-Xjava-direct` for `tests/jvm/javaDirect/`,
  see *Box tests*), as are tests with `LANGUAGE` features (but those on
  by default in Kotlin 2.5, and those `kc` sets with `-XXLanguage`, see
  *Box tests*) or `IGNORE_FIR_DIAGNOSTICS`. The language
  features include those the infrastructure gives a directory's tests
  without a `LANGUAGE` line, `pathLanguage` in
  `bench/conformance/features.go` (from `BaseDiagnosticConfiguration.kt`'s
  `forTestsMatching` blocks): `multiplatform/` (`+MultiPlatformProjects`),
  `contextSensitiveResolutionUsingExpectedType/`
  (`+ContextSensitiveResolutionUsingExpectedType`), `collectionLiterals/`
  (`+CollectionLiterals`), `richErrors/` (`+RichErrors`) and
  `strictEquals/enabled/` (`+StrictEquals`) run with the feature, which a
  test's `LANGUAGE` line may turn off again, and
  `crv/`, `crvFull/`, `nestedTypeAliases/` and
  `testsWithStdLib/properties/backingField/` get features on by default. So are `IDE_MODE`
  tests that mark the error form of a diagnostic (such as
  `IMPLICIT_PROPERTY_TYPE_MAKES_BEHAVIOR_ORDER_DEPENDANT_ERROR`), which
  `kotlinc` reports only in the IDE.
- **Toggled features.** A test with `LANGUAGE_FEATURE_TOGGLED` marks
  what `kotlinc` reports with the feature on, and its `.disabled.kt`
  variant what it reports with the feature off. When `kc` sets every
  toggled feature (`kcFeatures`), the harness runs both, the main file
  with `-XXLanguage:+Feature` and the variant with `-Feature`. Otherwise
  it runs the one of Kotlin 2.5's default: the main file when every
  toggled feature is on by default, the `.disabled.kt` variant when
  every one is off (or the main file, if it says
  `LANGUAGE_FEATURE_TOGGLED_IDENTICAL`, the same markup for both), and
  skips the test when the features are mixed or one isn't a feature.
- **The JDK.** A test with `JDK_KIND: FULL_JDK_21` runs as one with
  `FULL_JDK`, since the harness runs on JDK 21. One with an earlier JDK,
  `FULL_JDK_11` or `FULL_JDK_17`, or in `tests/testsWithJava17/`, which
  the test infrastructure compiles against JDK 17, runs against that
  release's API with `-Xjdk-release`, as does a module with
  `JDK_RELEASE`. The JDK's `ct.sym` has only the API, so a test of an
  earlier JDK that uses its internals (it expects
  `JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE`) runs against JDK 21's. A test
  whose `JDK_RELEASE` is later than its JDK, a later JDK
  (`FULL_JDK_25`) and `MODIFIED_MOCK_JDK` are skipped.
- **`ALLOW_KOTLIN_PACKAGE`.** A test with the directive runs with
  `-Xallow-kotlin-package`, as do those of `withAllowedKotlinPackage/`:
  they declare classes of the `kotlin` package themselves, as the
  `richErrors/` tests do `kotlin.RichError`, or annotations that
  `kotlinc` knows by their names, as `@kotlin.test.Test`.
- **Java modules.** A test with a `module-info.java` compiles its
  Java sources as the test infrastructure does: each `module-info.java`'s
  directory is a Java source root, a named module, and a module's Java
  sources that a later one depends on are compiled with javac as a
  module, on the module path. java9-annotations, which they require
  (`requires java9_annotations`), is compiled with its own
  `module-info.java`; a jar of the class path that is a named module, as
  the standard library, is on javac's module path, and the module's
  Kotlin classes, which kc compiled, patch it (`--patch-module`). A
  module with `FORCE_COMPILE_AS_JAVA_MODULE` and no `module-info.java`,
  the unnamed module, has its dependencies on the module path
  (`-Xmodule-path`) and not on the class path, and its
  `ADDITIONAL_JAVA_MODULES` are `-Xadd-modules`, as the test
  infrastructure's `JvmEnvironmentConfigurator` sets them up.
- **Switched-off backend errors.** A test that switches off
  `CONFLICTING_JVM_DECLARATIONS`, `CONFLICTING_INHERITED_JVM_DECLARATIONS`
  or `ACCIDENTAL_OVERRIDE` with the `DIAGNOSTICS` directive still runs
  to the backend, which `kotlinc` outside the infrastructure stops on.
  `kc` reports these errors in its checker, and the harness drops them
  (by their messages, which begin as the backend's do) from such tests.
  They still reject a test that is invalid without an error marked, as
  `problems/kt34064.kt`'s two delegated members of one signature:
  that error is the one `kotlinc` rejects it for.
- **Errors on code that ends in a syntax error.** The test
  infrastructure leaves out a diagnostic whose element ends in a syntax
  error (its positioning strategy's `isValid`, kotlinc's
  `hasSyntaxErrors`: the element is an error element, or its last child
  that isn't a token is, at any depth), which `kotlinc` reports. The
  harness drops `kc`'s errors of the same, for those it reports on a
  declaration or supertype entry (`anchoredErrors`): an unimplemented
  abstract member of a class whose body ends in a syntax error, a missing
  return of a function whose last statement does, or a final supertype
  whose entry does (`A<`).

`kotlinc`'s extra and experimental checkers report only with `-Wextra`
and `-Xuse-fir-experimental-checkers`. The infrastructure runs the extra
ones for tests with `WITH_EXTRA_CHECKERS` and those of
`controlFlowAnalysis/deadCode/` and `extraCheckers/`, and the experimental ones for tests with
`WITH_EXPERIMENTAL_CHECKERS` and those of `extraCheckers/` (whose
`EMPTY_RANGE` is an experimental checker's); the harness passes `kc` the
flags for the same tests.

Tests with Java sources run: `kc` gets a module's `.java` files as a
source root, its directory, with `-Xjava-source-roots`, and reads their
declarations, as `kotlinc` does with the test infrastructure's
`java-sources` directory. There a class is found only in the file its
name puts it in, `<package's directories>/<Name>.java`: the other classes
of a file are missing to the Kotlin code (`j+k/differentFilename`,
`problems/multipleJavaClassesInOneFile`), and `kc` reports
`MISSING_DEPENDENCY_CLASS` for them as `kotlinc` does, while given the
`.java` files themselves, as Gradle passes them, both compilers find
them. Like
`kotlinc`'s Java parser, `kc` reads past the syntax errors that IntelliJ's
Java PSI recovers from, leaving out the member, as some tests' malformed
Java (`public statis void function()`, a parameter of type `?`) needs;
`javac` reports them in a build. The Java
sources of a module that later modules depend on are then compiled with
`javac` against its Kotlin classes, as the test infrastructure does, and
those of the last module are only read. A library's classes of the
JDK's own packages, as its `java.util.Date`, which `javac` compiles with
`--patch-module`, are left out of its class directory in a test without
`FULL_JDK`: the test infrastructure's mock JDK, a jar, comes before the
library on its class path, so `kotlinc` finds the JDK's class
(`jvm/classpath/classFromJdkInLibrary`). Given a JDK of modules, as the
harness gives `kc`, both compilers find the library's. The mock JDK's
classes that a test sees otherwise than the JDK's come before the JDK in
such a test: its `java.lang.Deprecated`, which has no elements, so
`@java.lang.Deprecated(x)` has one argument too many
(`annotations/AmbigiousAnnotationConstructor.kt`). The harness copies
them out of the checkout's `third-party/mockJDKs` at startup.

The tests of Java's nullability annotations, `foreignAnnotationsTests/`,
compile against the annotations' sources in the checkout, as the
infrastructure's `AbstractForeignAnnotationsTest` does: the harness
builds them with `javac` at startup into its work directory, JSR-305's
(`third-party/jsr305`) and the nicknames and defaults of JSR-305 that the
tests use (`diagnostics/helpers/jsr305_test_annotations`, with
`kotlin-annotations-jvm.jar`) for every test, and for the tests of
`tests/`, `java8Tests/` and `java11Tests/` those of
`third-party/annotations`, `third-party/java8-annotations` and
`third-party/java9-annotations`. Another test with
`ENABLE_FOREIGN_ANNOTATIONS` compiles against
`third-party/java8-annotations`, whose jSpecify annotations it uses and
whose JetBrains `@NotNull` and `@Nullable` are type annotations, as its
markup reads them: `@NotNull String...` makes the elements not null
(`j+k/jSpecifyWithVarargs.kt`). Both compilers get
the JSR-305 report levels of `JSR305_GLOBAL_REPORT`,
`JSR305_MIGRATION_REPORT` and `JSR305_SPECIAL_REPORT` as `-Xjsr305`
flags (`strict`, `under-migration:warn`, `@MyNonnull:ignore`), and the
report level of jSpecify's annotations of `JSPECIFY_STATE` as
`-Xjspecify-annotations` (outside `foreignAnnotationsTests/` too), and
the report levels of the other annotations of `NULLABILITY_ANNOTATIONS`
as `-Xnullability-annotations`. A test that sets `ANNOTATIONS_PATH` is
skipped, as `kc` has no option for it. So is a test that uses
`@UnderMigration`, a JSR-305 annotation's own report level, with a
global level other than `warn` and no under-migration level: the
infrastructure's markup then follows the annotation's own level, but
`kotlinc`'s command line takes the global level for it. Vert.x's and
Jakarta's annotations, which the infrastructure takes from Maven, not
from the checkout, are compiled from stubs with the same targets and
retention (`bench/conformance/stubs/`).

A `RUN_PIPELINE_TILL` before `CODEGEN` makes a test invalid even if it
marks no error, but not where the test infrastructure of the tag
doesn't check it, as then it can be stale: `kotlinc` compiles the test.
At v2.5.0 that is so of every test with `LANGUAGE_FEATURE_TOGGLED`: its
`.disabled.kt` variant runs without the `PhasedPipelineChecker` and
copies the main file's directive, and the checker never reports a test
that passes beyond the phase it names. Later versions check both, and
moved such tests to `CODEGEN`. These count as invalid only by their
marks, unless their `DIAGNOSTICS` directive switches an error off; so
do the tests without the directive that later versions moved to
`CODEGEN` too (`staleFrontend` in `bench/conformance/diagnostics.go`):
`j+k/missingTypeOfParameterInFakeOverride_1`, whose frontend accepts
the missing type of a dependency's dependency, and
`versionOverloads/valueClassSecondaryConstructor` (KT-87505), which
`kotlinc` 2.5.0 compiles as `kc` does: a value class's secondary
constructor gets no version overload, only `constructor-impl` and its
`$default`. So does
`callResolution/eagerLambdaAnalysis/propertyContextVsExtensionReceiver`:
`kotlinc` 2.5.0 compiles it, choosing a context property over an
extension property of a lambda's receiver, and
`callResolution/eagerLambdaAnalysis/samAndLambda`, which it compiles
choosing, for a lambda that ends in an endless loop, the overload that
takes a fun interface whose method returns `Unit`. So do
`callArgumentPosition/shadowedByUnrelatedExtensionCompanionBlocksStarImport`
(KT-89822) and `jvmRecord/companionBlockMembers` (KT-89457), which
`kotlinc` 2.5.0 compiles, the record class running as `kc`'s. The
self-check below puts all 145 such tests the harness runs in the
category their marks say. The four that mark no error and have a
`.fail` file, in which the test infrastructure records the exception
`kotlinc`'s frontend throws on them, are skipped (`hasMarkup`):
`suspendAndSamWithAnonymFun` (KT-86325), `withDisabledCL` and
`outerTypeVariableInExpectedType` (KT-81777), a lambda in an array
literal with collection literals off, and `lambdaInCallInAnnotation`.
`kotlinc` 2.5.0 crashes on them, so they say neither that it accepts the
code nor that it rejects it. Two `FIR2IR` tests that mark no error count
as valid too (`backendCrash`):
`nullableTypes/nullAssertOnTypeWithNullableUpperBound` and
`safeCallOnTypeWithNullableUpperBound` are valid to the frontend, and
`kotlinc` 2.5.0's JVM backend crashes on them ("Fake override should
have at least one overridden descriptor"), which is why they stop at
`FIR2IR`: no error rejects them. `kc` compiles them, and they run as
Kotlin says.

## Checking the harness

A failure must be `kc`'s, not the harness's, so `-kotlinc` runs tests
through the same steps with `kotlinc`. Every box test must pass, and
every diagnostics test must come out *rejects invalid* or *accepts
valid*. Against Kotlin 2.5.0-RC2, a sample of 300 box tests all pass,
and a sample of 300 diagnostics tests all agree, as do the 312 tests
that run since the harness reads the default features; earlier samples
found the rules above. `kotlinc` reports the names `_`, `__`, ...
outside back-ticks as errors in a test that adds the `CHECK_TYPE`
helpers, which the self-check ignores; in a test without them, the
error is the test's.
Repeated runs put every test in the same category, though some details
change from run to run, such as which missing member a class is reported
for, or the order of two clashing methods.

## Results

Kotlin 2.5.0's tests on `kc`, which the baselines in
`bench/results/*.tsv` record:

| Box tests | Tests | Share of run |
|:---|---:|---:|
| run (of 7,740) | 7,329 | |
| pass | 7,329 | 100% |
| any other result | 0 | |

| Diagnostics tests | Tests | Share of run |
|:---|---:|---:|
| run (of 11,608) | 10,900 | |
| rejects invalid | 5,719 | 52.5% |
| accepts valid | 5,181 | 47.5% |
| rejects valid | 0 | |
| parse/unsupported | 0 | |
| accepts invalid | 0 | |
| crash | 0 | |

`kc` agrees with `kotlinc` on every diagnostics test it runs: none
that `kotlinc` rejects compiles, and none that it compiles is
rejected. It misses 2 expected errors on their lines
([diagnostics-missed.tsv](../bench/results/diagnostics-missed.tsv)),
both of the test environment.

It reports 30,458 of the 30,460 expected errors (100.0%) on their
lines, all of them under the names `kotlinc` gives them
([diagnostics-misnamed.tsv](../bench/results/diagnostics-misnamed.tsv)
lists the 2 it misses). `classLiteral/typealiases.kt` isn't run: its
markup is of no `kotlinc` 2.5, which crashes on the test (KT-79187), and
on the code without the crash reports local typealiases in an inline
function as `kc` does, `UNSUPPORTED_FEATURE` without the language
feature, where the markup has `UNSUPPORTED` and
`UNRESOLVED_REFERENCE`. It reports
5,932 of the 5,933 expected warnings (100.0%), with 2 warnings on
lines that expect none (see [unsupported.md](unsupported.md)). It
reports 7 errors on lines that expect none
([diagnostics-stray.tsv](../bench/results/diagnostics-stray.tsv)), all
of them differences [unsupported.md](unsupported.md) describes.
Those don't count kc's errors that stand for a failure of `kotlinc`'s
after its frontend, in a test that is invalid without an error its
frontend reports (its `RUN_PIPELINE_TILL` stops before the backend):
`kc`'s unnamed errors, such as a union type in a signature or an inline
function's inherited functional default value (KT-49722), which
`kotlinc`'s JVM backend fails on with no error on a line, and the JVM
backend's own errors, such as a platform declaration clash.

Every box test that runs passes. The tests of the
features still experimental in Kotlin 2.5 that `kc` can't turn on aren't
run: those that turn one on with `LANGUAGE`, as well as
`tests/jvm/javaDirect/` (16 tests, `-Xjava-direct`). Those that turn
on multiplatform projects, the name-based destructuring features,
explicit context arguments, context-sensitive resolution, collection
literals, rich errors, strict equality, full value classes, local
typealiases, the errors of useless type arguments
(`ForbidUselessTypeArgumentsIn26`) or the warning of escaping captured
variables (`ReportEscapingCapturedVariable`) run with them
(`kcFeatures`), as do all 150 diagnostics tests
of `contextSensitiveResolutionUsingExpectedType/`, 244 of the
249 of `collectionLiterals/` (the others need a JDK kind or an API
version the harness doesn't give, or crash `kotlinc`) and the 11 box tests of
`collectionLiterals/`. Of the tests that are run, 312 count since the
harness reads the features on by default from
`LanguageVersionSettings.kt`: they turn on features of Kotlin 2.4 and
earlier that the hand-kept lists it had before left out (such as
`+AllowContractsOnPropertyAccessors`, on since 2.3), or turn off
experimental ones. `kotlinc` puts all 312 in the category their markup
says:

- **Rejects valid**: none.
- **Accepts invalid**: none.
- **Parse/unsupported**: none.

The committed `.tsv` files serve as a ratchet: a change must make
`-baseline` report no regressions, and the tests it fixes measure it.
CI's *Conformance* job (`.github/workflows/pr-checks.yml`) runs both
suites against them on every pull request and push to `main`, and fails
if a test that passes there stopped passing, or, for the diagnostics
tests, if an expected error or warning `kc` reported on its line is now
missed, or `kc` reports an error on a line where the markup expects none
that it didn't. The job's summary has each suite's counts. A test that started
passing, or an error or warning newly reported, is a warning: running `bench/kotlin-tests.sh
box` or `diagnostics` writes the new baselines to commit with the change.

The diagnostics report sorts the missed errors by cause (*Missed errors
by cause*), the first of these that applies:

- *accepted*: `kc` compiled the test.
- *environment*: the test runs `kotlinc` with less of a library than the
  harness gives `kc`, which then resolves what `kotlinc` reports
  unresolved. With the minimal standard library stand-in (see above)
  this is rare; the cause is kept for what the two still differ by. With
  no `WITH_STDLIB`, `kotlinc` has the test infrastructure's minimal
  standard library (`libraries/stdlib/jvm-minimal-for-test`), and the
  error is an
  unsigned literal (`UNSIGNED_LITERAL_WITHOUT_DECLARATIONS_ON_CLASSPATH`),
  an `UNRESOLVED_REFERENCE` of a name that only the full standard
  library declares at the top level (`listOf`, `println`,
  `requireNotNull`, `map`, or `..` and `..<` of `Comparable`s), an
  index operator only it declares (`NO_GET_METHOD`, `NO_SET_METHOD`:
  `MutableMap.set`), or an `UNRESOLVED_IMPORT` of a package only it has
  (`kotlin.math`). The harness reads these names from the standard
  library's file facades' metadata. With no `FULL_JDK`, `kotlinc` has
  the mock JDK, and the error is an `UNRESOLVED_IMPORT` of a package it
  leaves out (`java.util.function`, `java.util.stream`, `java.time`), or
  an `UNRESOLVED_REFERENCE` of a member it leaves out (`parameters`,
  Java 8's `Method.getParameters()`).
- *syntax-error*: `kc`'s parser rejected the code, and the error is in
  code that recovery left out. `kc` checks such a file as `psi`, which
  has `kotlinc`'s grammar, parses it, keeping what FIR keeps of the
  broken constructs, and leaving out the statements, or declarations,
  that it can't lower (see [psi.md](psi.md)). `kc -features` prints each
  range it left out as a `dropped` line, which the harness reads.
- *module-not-compiled*: the error is in a module after one that
  failed, which the harness doesn't compile.
- *nearby*: `kc` reported an error within three lines of it, on a line
  the markup expects none on: most likely this error, at another
  position.
- *missing-check*: none of those.

Some *missing-check* errors are out of reach for the same reason: the
harness puts a real JDK on every test's class path, so `kc` resolves the
members a test against the mock JDK, or JDK 17, expects to be
unresolved, such as `Method.parameters`, and names of the standard
library that aren't top-level, such as members a lambda's `it` of an
unresolved call would have, stay *missing-check*.

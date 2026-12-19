# Kotlin's diagnostics tests on kc

The diagnostics tests of JetBrains/kotlin v2.5.0 for the JVM (`compiler/testData/diagnostics/`: tests/, testsWithStdLib/, testsWithJvmBackend/, testsWithAnyBackend/, foreignAnnotationsTests/), each compiled by kc. A test's markup marks the diagnostics kotlinc reports, and its `RUN_PIPELINE_TILL` says whether kotlinc stops with errors before code generation (`FRONTEND`, `FIR2IR`, `LOWERINGS`) or goes on to the backend (`CODEGEN`). `bench/kotlin-tests.sh diagnostics` writes this file, and [docs/conformance.md](../../docs/conformance.md) explains it.

Of 11608 test files, 746 are skipped and 10862 run.

| Result | Tests | Share |
|:---|---:|---:|
| rejects invalid | 5693 | 52.4% |
| accepts valid | 5169 | 47.6% |
| accepts invalid | 0 | 0.0% |
| rejects valid | 0 | 0.0% |
| parse/unsupported | 0 | 0.0% |
| crash | 0 | 0.0% |

*Rejects invalid* and *accepts valid* agree with kotlinc. *Accepts invalid* is code kotlinc rejects that kc compiles; *rejects valid*, code kotlinc compiles that kc's checker rejects. Both are bugs. A *parse/unsupported* test uses a feature kc doesn't support, which says nothing about its checks.

Of the 5693 tests both reject, kc reports an error on the line of an expected one in 5672.

A test is invalid if it stops before the backend or marks an error: one that runs to it (`CODEGEN`) can mark the JVM backend's errors, such as `CONFLICTING_JVM_DECLARATIONS`. Of the tests run, 269 stop at `FRONTEND` but mark no error: most add the `CHECK_TYPE` helpers, whose names (`_`) kotlinc reports outside the test infrastructure, or have a `RUN_PIPELINE_TILL` the test infrastructure doesn't check (`LANGUAGE_FEATURE_TOGGLED`), and count as valid; the others leave their errors out with the `DIAGNOSTICS` directive. 136 run to the backend and mark one. 9 marked names have no declared severity (debug information, for one), and count as neither.

The names without a severity: `DEBUG_INFO_EXPRESSION_TYPE` (1384), `DEBUG_INFO_CSR_MIGHT_BE_USED` (54), `DEBUG_INFO_CALL` (31), `DEBUG_INFO_CSR_MIGHT_BE_USED_INSTEAD_OF_IMPORT` (16), `NO_ACTUAL_FOR_EXPECT` (13), `DEBUG_INFO_CALLABLE_OWNER` (6), `ACTUAL_ANNOTATION_CONFLICTING_DEFAULT_ARGUMENT_VALUE` (3), `AMBIGUOUS_ACTUALS` (2), `EXPECT_ACTUAL_IR_MISMATCH` (1).

## Skipped

Tests for other platforms, that need language features off by default or compiler options, or modules other than plain dependencies, or whose FIR diagnostics aren't checked.

| Reason | Tests | Examples |
|:---|---:|:---|
| `LANGUAGE` | 397 | `foreignAnnotationsTests/java8Tests/jspecify/warnMode/DnnOverridesFlexibleDisabled.kt`, `foreignAnnotationsTests/java8Tests/jspecify/warnMode/forkPointCausedByWarnAnnotationDisableConsiderForkPointsWhenCheckingContradictions.kt` |
| `IGNORE_FIR_DIAGNOSTICS` | 217 | `tests/jvm/contextParameters/kt59590WithContextParameters.kt`, `tests/jvm/duplicateJvmSignature/accidentalOverrides/overridesNothing.kt` |
| `API_VERSION` | 51 | `tests/collectionLiterals/experimentalMarkerWasExperimental.kt`, `tests/deprecated/deprecatedSinceKotlin/error.kt` |
| `LANGUAGE_FEATURE_TOGGLED` | 25 | `tests/annotations/positionedValueArgumentForJava.kt`, `tests/callableReference/generic/innerConstructorsThroughInheritedCompanion.kt` |
| `-Xjava-direct` | 16 | `tests/jvm/javaDirect/ambiguousInheritedInnerClassAcrossSourceAndKotlinSupertypes.kt`, `tests/jvm/javaDirect/inheritedInnerShadowsOuterDeclared.kt` |
| `Java modules (module-info.java)` | 10 | `tests/jvm/modules/dependOnManyModules.kt`, `tests/jvm/modules/jdkModulesFromNamed.kt` |
| `other sources (.xml)` | 8 | `foreignAnnotationsTests/tests/externalAnnotations/constructorParameterNotNull.kt`, `foreignAnnotationsTests/tests/externalAnnotations/constructorParameterNotNull2.kt` |
| `JDK_KIND` | 7 | `tests/j+k/javaModuleImportDeclarations.kt`, `tests/jvm/modules/jdkReleaseFlag/jdk11Release12.kt` |
| `kotlinc crashes` | 5 | `tests/callResolution/eagerLambdaAnalysis/suspendAndSamWithAnonymFun.kt`, `tests/collectionLiterals/collectionLiteralsDisabled/outerTypeVariableInExpectedType.kt` |
| `DONT_TARGET_EXACT_BACKEND: JVM_IR` | 3 | `testsWithAnyBackend/tailrec/overload/noConflictingOverloadsWithDeprecatedHidden/FunctionsInMemberScope_klib.kt`, `testsWithAnyBackend/tailrec/overload/noConflictingOverloadsWithDeprecatedHidden/FunctionsInPackage_klib.kt` |
| `LANGUAGE_VERSION` | 2 | `tests/companionBlocks/binaryPoisoningBefore2_5.kt`, `tests/testsWithJava21/newListMethodsImmutable22.kt` |
| `TARGET_BACKEND: NATIVE, JS_IR, WASM` | 2 | `testsWithAnyBackend/inlineOverrideDefaultWarning.kt`, `testsWithAnyBackend/inlineOverrideDefaultWarningWithInlinedFunInKlib.kt` |
| `@UnderMigration` | 1 | `foreignAnnotationsTests/tests/jsr305NullabilityWarnings/migration/customMigration.kt` |
| `IDE_MODE error` | 1 | `tests/resolve/implicitPropertyTypeThatMakesBehaviorOrderDependantIdeMode.kt` |
| `TARGET_BACKEND: NATIVE, JS_IR` | 1 | `testsWithAnyBackend/crossFileInlineCycle.kt` |

## Accepts invalid

Tests kotlinc rejects that kc compiles, by the errors their markup expects. A test counts for each; *Only error* counts the tests it is the only expected error of, which implementing it alone would fix.

## Rejects valid

Tests kotlinc compiles that kc's checker rejects, by kc's first error, with names replaced by _.

## Errors by diagnostic

For each expected error of the tests kc checked (not unsupported), whether kc reported an error on its line. Sorted by the errors kc missed.

kc reports 30153 of 30155 expected errors (100.0%) on their lines. Of the 716 diagnostics expected, kc reports every one of 714 on its line; the table lists the other 2.

| Diagnostic | Expected | Reported | Missed |
|:---|---:|---:|---:|
| `UNRESOLVED_IMPORT` | 58 | 57 | 1 |
| `UNRESOLVED_REFERENCE` | 3438 | 3437 | 1 |

### Missed errors by cause

Why kc reports no error on the line of an expected one, the first that applies: *accepted*, it compiled the test; *environment*, the test has no `WITH_STDLIB`, which gives kotlinc the test infrastructure's minimal standard library, and the error is an unsigned literal, a name, index operator or package that only the full one, which kc gets, declares (`println`, `listOf`, `MutableMap.set`, `kotlin.math`), or the test has no `FULL_JDK`, which gives kotlinc the mock JDK, and the error is an import of a package or a member that only the real one has (`java.util.function`, `Method.parameters`); *syntax-error*, kc's parser rejected the code, and kc checked it as recovered from kotlinc's grammar, and the error is in a statement or declaration that recovery left out; *module-not-compiled*, the error is in a module after one that failed, which isn't compiled; *nearby*, kc reported an error within 3 lines of it on a line the markup expects none on (most likely the error, at another position); *missing-check*, none of those.

| Cause | Missed | Share | Most missed |
|:---|---:|---:|:---|
| accepted | 0 | 0.0% |  |
| environment | 2 | 100.0% | `UNRESOLVED_IMPORT` 1, `UNRESOLVED_REFERENCE` 1 |
| syntax-error | 0 | 0.0% |  |
| module-not-compiled | 0 | 0.0% |  |
| nearby | 0 | 0.0% |  |
| missing-check | 0 | 0.0% |  |

### Errors by name

kc reports 30104 of the 30155 expected errors (99.8%) on their lines under kotlinc's names, and 49 (0.2% of those it reports on their lines) under other names: the error is found, but called something else, or kc reports another error first. [diagnostics-misnamed.tsv](diagnostics-misnamed.tsv) lists each expected error kc doesn't report under its name, with the names kc reports on its line.

Of those, 26 are *secondary*: each of kc's errors on the line is another diagnostic the line expects, so kc found the line's error but not this one, which kotlinc reports as well, most often as a consequence of the first. 12 are *other name*: none of kc's errors on the line is expected there, so kc called the error something else or reported another first. 11 are *mixed*.

| Kind | Errors | Most often |
|:---|---:|:---|
| secondary | 26 | `ARGUMENT_TYPE_MISMATCH` 5, `CANNOT_INFER_PARAMETER_TYPE` 4, `CANNOT_INFER_IT_PARAMETER_TYPE` 2, `NO_VALUE_FOR_PARAMETER` 2, `RETURN_TYPE_MISMATCH` 2 |
| other name | 12 | `CANNOT_INFER_PARAMETER_TYPE` 2, `TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR` 2, `ACCIDENTAL_OVERRIDE` 1, `CANNOT_INFER_IT_PARAMETER_TYPE` 1, `CONST_VAL_WITH_NON_CONST_INITIALIZER` 1 |
| mixed | 11 | `CANNOT_INFER_PARAMETER_TYPE` 2, `INAPPLICABLE_CANDIDATE` 2, `ASSIGNMENT_TYPE_MISMATCH` 1, `INITIALIZER_TYPE_MISMATCH` 1, `INSTANCE_ACCESS_BEFORE_SUPER_CALL` 1 |

The diagnostics kc reports most often under other names:

| Diagnostic | Expected | Reported | Named | Other name |
|:---|---:|---:|---:|---:|
| `CANNOT_INFER_PARAMETER_TYPE` | 1107 | 1107 | 1099 | 8 |
| `ARGUMENT_TYPE_MISMATCH` | 2038 | 2038 | 2033 | 5 |
| `TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR` | 67 | 67 | 63 | 4 |
| `CANNOT_INFER_IT_PARAMETER_TYPE` | 9 | 9 | 6 | 3 |
| `UNRESOLVED_REFERENCE` | 3438 | 3437 | 3434 | 3 |
| `INAPPLICABLE_CANDIDATE` | 179 | 179 | 177 | 2 |
| `INITIALIZER_TYPE_MISMATCH` | 526 | 526 | 524 | 2 |
| `NO_VALUE_FOR_PARAMETER` | 197 | 197 | 195 | 2 |
| `PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT` | 20 | 20 | 18 | 2 |
| `RETURN_TYPE_MISMATCH` | 473 | 473 | 471 | 2 |
| `TOO_MANY_ARGUMENTS` | 133 | 133 | 131 | 2 |
| `ACCIDENTAL_OVERRIDE` | 68 | 68 | 67 | 1 |
| `ASSIGNMENT_TYPE_MISMATCH` | 169 | 169 | 168 | 1 |
| `CONST_VAL_WITH_NON_CONST_INITIALIZER` | 206 | 206 | 205 | 1 |
| `INFIX_MODIFIER_REQUIRED` | 52 | 52 | 51 | 1 |
| `INSTANCE_ACCESS_BEFORE_SUPER_CALL` | 116 | 116 | 115 | 1 |
| `MEMBER_PROJECTED_OUT` | 50 | 50 | 49 | 1 |
| `NAMED_PARAMETER_NOT_FOUND` | 54 | 54 | 53 | 1 |
| `NONE_APPLICABLE` | 233 | 233 | 232 | 1 |
| `TYPE_MISMATCH` | 38 | 38 | 37 | 1 |
| `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 348 | 348 | 347 | 1 |
| `UPPER_BOUND_VIOLATED` | 207 | 207 | 206 | 1 |
| `VAL_REASSIGNMENT` | 254 | 254 | 253 | 1 |
| `WRONG_ANNOTATION_TARGET` | 425 | 425 | 424 | 1 |
| `WRONG_NUMBER_OF_TYPE_ARGUMENTS` | 294 | 294 | 293 | 1 |

What kc reports instead, by the expected error and kc's names of the errors on its line (`-` for an error kc doesn't name):

| Expected | kc | Count |
|:---|:---|---:|
| `ARGUMENT_TYPE_MISMATCH` | `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 2 |
| `CANNOT_INFER_PARAMETER_TYPE` | `OVERLOAD_RESOLUTION_AMBIGUITY` | 2 |
| `INAPPLICABLE_CANDIDATE` | `ARGUMENT_TYPE_MISMATCH,CANNOT_INFER_PARAMETER_TYPE,CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR` | 2 |
| `TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR` | `CANNOT_INFER_PARAMETER_TYPE` | 2 |
| `ACCIDENTAL_OVERRIDE` | `NOTHING_TO_OVERRIDE` | 1 |
| `ARGUMENT_TYPE_MISMATCH` | `CANNOT_INFER_PARAMETER_TYPE,UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 1 |
| `ARGUMENT_TYPE_MISMATCH` | `MISSING_DEPENDENCY_CLASS` | 1 |
| `ARGUMENT_TYPE_MISMATCH` | `UNRESOLVED_REFERENCE` | 1 |
| `ASSIGNMENT_TYPE_MISMATCH` | `CANNOT_INFER_PARAMETER_TYPE,UNRESOLVED_REFERENCE` | 1 |
| `CANNOT_INFER_IT_PARAMETER_TYPE` | `CANNOT_INFER_PARAMETER_TYPE,FUNCTION_CALL_EXPECTED,NO_VALUE_FOR_PARAMETER,SYNTAX,UNRESOLVED_REFERENCE` | 1 |
| `CANNOT_INFER_IT_PARAMETER_TYPE` | `CANNOT_INFER_PARAMETER_TYPE,OVERLOAD_RESOLUTION_AMBIGUITY` | 1 |
| `CANNOT_INFER_IT_PARAMETER_TYPE` | `RETURN_TYPE_MISMATCH` | 1 |
| `CANNOT_INFER_PARAMETER_TYPE` | `CANNOT_INFER_VALUE_PARAMETER_TYPE` | 1 |
| `CANNOT_INFER_PARAMETER_TYPE` | `EXPRESSION_EXPECTED_PACKAGE_FOUND,UNRESOLVED_REFERENCE` | 1 |
| `CANNOT_INFER_PARAMETER_TYPE` | `OVERLOAD_RESOLUTION_AMBIGUITY,UNRESOLVED_REFERENCE` | 1 |
| `CANNOT_INFER_PARAMETER_TYPE` | `UNRESOLVED_REFERENCE` | 1 |
| `CANNOT_INFER_PARAMETER_TYPE` | `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 1 |
| `CANNOT_INFER_PARAMETER_TYPE` | `WRONG_NUMBER_OF_TYPE_ARGUMENTS` | 1 |
| `CONST_VAL_WITH_NON_CONST_INITIALIZER` | `TOO_MANY_ARGUMENTS,TYPE_CANT_BE_USED_FOR_CONST_VAL` | 1 |
| `INFIX_MODIFIER_REQUIRED` | `SYNTAX` | 1 |
| `INITIALIZER_TYPE_MISMATCH` | `NO_COMPANION_OBJECT,UNRESOLVED_REFERENCE` | 1 |
| `INITIALIZER_TYPE_MISMATCH` | `WRONG_NUMBER_OF_TYPE_ARGUMENTS` | 1 |
| `INSTANCE_ACCESS_BEFORE_SUPER_CALL` | `NO_VALUE_FOR_PARAMETER,SYNTAX` | 1 |
| `MEMBER_PROJECTED_OUT` | `UPPER_BOUND_VIOLATED` | 1 |
| `NAMED_PARAMETER_NOT_FOUND` | `NAMED_ARGUMENTS_NOT_ALLOWED` | 1 |
| `NONE_APPLICABLE` | `UNRESOLVED_REFERENCE` | 1 |
| `NO_VALUE_FOR_PARAMETER` | `CANNOT_INFER_PARAMETER_TYPE,CANNOT_INFER_RECEIVER_PARAMETER_TYPE` | 1 |
| `NO_VALUE_FOR_PARAMETER` | `NAMED_ARGUMENTS_NOT_ALLOWED` | 1 |
| `PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT` | `EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS,UNRESOLVED_REFERENCE` | 1 |
| `PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT` | `UNRESOLVED_REFERENCE` | 1 |
| `RETURN_TYPE_MISMATCH` | `ARGUMENT_TYPE_MISMATCH,UNRESOLVED_REFERENCE` | 1 |
| `RETURN_TYPE_MISMATCH` | `RETURN_NOT_ALLOWED` | 1 |
| `TOO_MANY_ARGUMENTS` | `ARGUMENT_TYPE_MISMATCH` | 1 |
| `TOO_MANY_ARGUMENTS` | `POSITIONED_VALUE_ARGUMENT_FOR_JAVA_ANNOTATION,UNRESOLVED_REFERENCE` | 1 |
| `TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR` | `UNRESOLVED_REFERENCE` | 1 |
| `TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR` | `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 1 |
| `TYPE_MISMATCH` | `ARGUMENT_TYPE_MISMATCH,CANNOT_INFER_PARAMETER_TYPE` | 1 |
| `UNRESOLVED_REFERENCE` | `SYNTAX` | 1 |
| `UNRESOLVED_REFERENCE` | `TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM` | 1 |
| `UNRESOLVED_REFERENCE` | `UNRESOLVED_LABEL` | 1 |
| *5 more* | | |

Names kc gives its errors that kotlinc doesn't declare as errors (a plugin's, or a mistake): `ACTUAL_ANNOTATION_CONFLICTING_DEFAULT_ARGUMENT_VALUE` (3), `AMBIGUOUS_ACTUALS` (2), `NO_ACTUAL_FOR_EXPECT` (14).

## Errors kotlinc doesn't report

kc's errors on lines where the markup expects no diagnostic, in the tests it checked, by their names, or by their messages with names replaced by _ for those kc doesn't name. Not those of an error the test's `DIAGNOSTICS` directive switches off, which kotlinc reports too, as far as kc's messages name it. In a test kotlinc compiles, one is a false error; in one it rejects, it can also be the same error on another line, or one kotlinc doesn't report after a first.

| Error | Count |
|:---|---:|
| `EXTENDING_AN_ANNOTATION_CLASS_ERROR` | 4 |
| `UNRESOLVED_REFERENCE` | 2 |
| `ABSTRACT_MEMBER_NOT_IMPLEMENTED` | 1 |
| `UNSUPPORTED` | 1 |

## Unsupported features

By the features the parser (with error recovery) and the checker found. A test counts for each.

### Greedy order

At each step, the feature that unblocks the most tests given the ones before it.

## Warnings

Of the tests kc compiled, warnings don't decide the category: those are about errors. kc reports 5899 of the 5900 warnings the tests expect (100.0%) on their lines, and 2 warnings on lines that don't expect them, but for those a test's `DIAGNOSTICS` directive switches off.

Of the 174 warnings kc reports, 171 are on every line the tests expect them and nowhere else; the table lists the other 3.

| Warning kc reports | Expected | On their lines | Elsewhere |
|:---|---:|---:|---:|
| `UNREACHABLE_CODE` | 162 | 161 | 0 |
| `INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING` | 34 | 34 | 1 |
| `OVERRIDE_DEPRECATION` | 30 | 30 | 1 |

The warnings the tests expect that kc doesn't report, as a backlog.

| Warning | Count |
|:---|---:|


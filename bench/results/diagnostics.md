# Kotlin's diagnostics tests on kc

The diagnostics tests of JetBrains/kotlin v2.5.0 for the JVM (`compiler/testData/diagnostics/`: tests/, testsWithStdLib/, testsWithJvmBackend/, testsWithAnyBackend/, foreignAnnotationsTests/), each compiled by kc. A test's markup marks the diagnostics kotlinc reports, and its `RUN_PIPELINE_TILL` says whether kotlinc stops with errors before code generation (`FRONTEND`, `FIR2IR`, `LOWERINGS`) or goes on to the backend (`CODEGEN`). `bench/kotlin-tests.sh diagnostics` writes this file, and [docs/conformance.md](../../docs/conformance.md) explains it.

Of 11608 test files, 747 are skipped and 10861 run.

| Result | Tests | Share |
|:---|---:|---:|
| rejects invalid | 5692 | 52.4% |
| accepts valid | 5169 | 47.6% |
| accepts invalid | 0 | 0.0% |
| rejects valid | 0 | 0.0% |
| parse/unsupported | 0 | 0.0% |
| crash | 0 | 0.0% |

*Rejects invalid* and *accepts valid* agree with kotlinc. *Accepts invalid* is code kotlinc rejects that kc compiles; *rejects valid*, code kotlinc compiles that kc's checker rejects. Both are bugs. A *parse/unsupported* test uses a feature kc doesn't support, which says nothing about its checks.

Of the 5692 tests both reject, kc reports an error on the line of an expected one in 5671.

A test is invalid if it stops before the backend or marks an error: one that runs to it (`CODEGEN`) can mark the JVM backend's errors, such as `CONFLICTING_JVM_DECLARATIONS`. Of the tests run, 269 stop at `FRONTEND` but mark no error: most add the `CHECK_TYPE` helpers, whose names (`_`) kotlinc reports outside the test infrastructure, or have a `RUN_PIPELINE_TILL` the test infrastructure doesn't check (`LANGUAGE_FEATURE_TOGGLED`), and count as valid; the others leave their errors out with the `DIAGNOSTICS` directive. 136 run to the backend and mark one. 9 marked names have no declared severity (debug information, for one), and count as neither.

The names without a severity: `DEBUG_INFO_EXPRESSION_TYPE` (1384), `DEBUG_INFO_CSR_MIGHT_BE_USED` (54), `DEBUG_INFO_CALL` (31), `DEBUG_INFO_CSR_MIGHT_BE_USED_INSTEAD_OF_IMPORT` (16), `NO_ACTUAL_FOR_EXPECT` (13), `DEBUG_INFO_CALLABLE_OWNER` (6), `ACTUAL_ANNOTATION_CONFLICTING_DEFAULT_ARGUMENT_VALUE` (3), `AMBIGUOUS_ACTUALS` (2), `EXPECT_ACTUAL_IR_MISMATCH` (1).

## Skipped

Tests for other platforms, that need language features off by default or compiler options, or modules other than plain dependencies, or whose FIR diagnostics aren't checked.

| Reason | Tests | Examples |
|:---|---:|:---|
| `LANGUAGE` | 398 | `foreignAnnotationsTests/java8Tests/jspecify/warnMode/DnnOverridesFlexibleDisabled.kt`, `foreignAnnotationsTests/java8Tests/jspecify/warnMode/forkPointCausedByWarnAnnotationDisableConsiderForkPointsWhenCheckingContradictions.kt` |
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

kc reports 30137 of 30140 expected errors (100.0%) on their lines. Of the 716 diagnostics expected, kc reports every one of 713 on its line; the table lists the other 3.

| Diagnostic | Expected | Reported | Missed |
|:---|---:|---:|---:|
| `ARGUMENT_TYPE_MISMATCH` | 2038 | 2037 | 1 |
| `UNRESOLVED_IMPORT` | 58 | 57 | 1 |
| `UNRESOLVED_REFERENCE` | 3434 | 3433 | 1 |

### Missed errors by cause

Why kc reports no error on the line of an expected one, the first that applies: *accepted*, it compiled the test; *environment*, the test has no `WITH_STDLIB`, which gives kotlinc the test infrastructure's minimal standard library, and the error is an unsigned literal, a name, index operator or package that only the full one, which kc gets, declares (`println`, `listOf`, `MutableMap.set`, `kotlin.math`), or the test has no `FULL_JDK`, which gives kotlinc the mock JDK, and the error is an import of a package or a member that only the real one has (`java.util.function`, `Method.parameters`); *syntax-error*, kc's parser rejected the code, and kc checked it as recovered from kotlinc's grammar, and the error is in a statement or declaration that recovery left out; *module-not-compiled*, the error is in a module after one that failed, which isn't compiled; *nearby*, kc reported an error within 3 lines of it on a line the markup expects none on (most likely the error, at another position); *missing-check*, none of those.

| Cause | Missed | Share | Most missed |
|:---|---:|---:|:---|
| accepted | 0 | 0.0% |  |
| environment | 2 | 66.7% | `UNRESOLVED_IMPORT` 1, `UNRESOLVED_REFERENCE` 1 |
| syntax-error | 0 | 0.0% |  |
| module-not-compiled | 0 | 0.0% |  |
| nearby | 0 | 0.0% |  |
| missing-check | 1 | 33.3% | `ARGUMENT_TYPE_MISMATCH` 1 |

### Errors by name

kc reports 29640 of the 30140 expected errors (98.3%) on their lines under kotlinc's names, and 497 (1.6% of those it reports on their lines) under other names: the error is found, but called something else, or kc reports another error first. [diagnostics-misnamed.tsv](diagnostics-misnamed.tsv) lists each expected error kc doesn't report under its name, with the names kc reports on its line.

Of those, 255 are *secondary*: each of kc's errors on the line is another diagnostic the line expects, so kc found the line's error but not this one, which kotlinc reports as well, most often as a consequence of the first. 199 are *other name*: none of kc's errors on the line is expected there, so kc called the error something else or reported another first. 43 are *mixed*.

| Kind | Errors | Most often |
|:---|---:|:---|
| secondary | 255 | `UNRESOLVED_REFERENCE` 35, `ARGUMENT_TYPE_MISMATCH` 30, `CANNOT_INFER_PARAMETER_TYPE` 20, `UNRESOLVED_REFERENCE_WRONG_RECEIVER` 7, `INAPPLICABLE_CANDIDATE` 6 |
| other name | 199 | `ARGUMENT_TYPE_MISMATCH` 23, `UNRESOLVED_REFERENCE` 17, `NONE_APPLICABLE` 14, `CANNOT_INFER_PARAMETER_TYPE` 13, `INAPPLICABLE_CANDIDATE` 12 |
| mixed | 43 | `UNRESOLVED_REFERENCE` 5, `INAPPLICABLE_CANDIDATE` 4, `ARGUMENT_TYPE_MISMATCH` 3, `CANNOT_INFER_PARAMETER_TYPE` 3, `CANNOT_INFER_IT_PARAMETER_TYPE` 2 |

The diagnostics kc reports most often under other names:

| Diagnostic | Expected | Reported | Named | Other name |
|:---|---:|---:|---:|---:|
| `UNRESOLVED_REFERENCE` | 3434 | 3433 | 3376 | 57 |
| `ARGUMENT_TYPE_MISMATCH` | 2038 | 2037 | 1981 | 56 |
| `CANNOT_INFER_PARAMETER_TYPE` | 1105 | 1105 | 1069 | 36 |
| `INAPPLICABLE_CANDIDATE` | 179 | 179 | 157 | 22 |
| `NONE_APPLICABLE` | 233 | 233 | 212 | 21 |
| `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 348 | 348 | 337 | 11 |
| `NO_VALUE_FOR_PARAMETER` | 197 | 197 | 187 | 10 |
| `RETURN_TYPE_MISMATCH` | 473 | 473 | 463 | 10 |
| `TOO_MANY_ARGUMENTS` | 133 | 133 | 124 | 9 |
| `INITIALIZER_TYPE_MISMATCH` | 526 | 526 | 518 | 8 |
| `INVISIBLE_REFERENCE` | 559 | 559 | 551 | 8 |
| `NULL_FOR_NONNULL_TYPE` | 422 | 422 | 414 | 8 |
| `ASSIGNMENT_TYPE_MISMATCH` | 169 | 169 | 162 | 7 |
| `CANNOT_INFER_IT_PARAMETER_TYPE` | 9 | 9 | 3 | 6 |
| `CANNOT_INFER_VALUE_PARAMETER_TYPE` | 114 | 114 | 108 | 6 |
| `TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR` | 67 | 67 | 61 | 6 |
| `TYPE_MISMATCH` | 38 | 38 | 32 | 6 |
| `UNSUPPORTED` | 230 | 230 | 224 | 6 |
| `FUNCTION_CALL_EXPECTED` | 31 | 31 | 26 | 5 |
| `LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR` | 53 | 53 | 48 | 5 |
| `OVERLOAD_RESOLUTION_AMBIGUITY` | 386 | 386 | 381 | 5 |
| `VARIABLE_EXPECTED` | 58 | 58 | 53 | 5 |
| `WRONG_NUMBER_OF_TYPE_ARGUMENTS` | 293 | 293 | 288 | 5 |
| `ANNOTATION_ARGUMENT_MUST_BE_CONST` | 252 | 252 | 248 | 4 |
| `NAMED_PARAMETER_NOT_FOUND` | 54 | 54 | 50 | 4 |
| `OTHER_ERROR` | 4 | 4 | 0 | 4 |
| `PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT` | 20 | 20 | 16 | 4 |
| `SMARTCAST_IMPOSSIBLE` | 213 | 213 | 209 | 4 |
| `UNSAFE_CALL` | 939 | 939 | 935 | 4 |
| `VAL_REASSIGNMENT` | 254 | 254 | 250 | 4 |
| `WRONG_ANNOTATION_TARGET` | 425 | 425 | 421 | 4 |
| `ARGUMENT_PASSED_TWICE` | 25 | 25 | 22 | 3 |
| `CANNOT_INFER_RECEIVER_PARAMETER_TYPE` | 8 | 8 | 5 | 3 |
| `CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR` | 17 | 17 | 14 | 3 |
| `DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE` | 49 | 49 | 46 | 3 |
| `EXPOSED_TYPEALIAS_EXPANDED_TYPE` | 35 | 35 | 32 | 3 |
| `ITERATOR_AMBIGUITY` | 3 | 3 | 0 | 3 |
| `ITERATOR_MISSING` | 22 | 22 | 19 | 3 |
| `OPERATOR_MODIFIER_REQUIRED` | 36 | 36 | 33 | 3 |
| `RECURSION_IN_IMPLICIT_TYPES` | 3 | 3 | 0 | 3 |

What kc reports instead, by the expected error and kc's names of the errors on its line (`-` for an error kc doesn't name):

| Expected | kc | Count |
|:---|:---|---:|
| `UNRESOLVED_REFERENCE` | `SYNTAX` | 14 |
| `ARGUMENT_TYPE_MISMATCH` | `NONE_APPLICABLE` | 5 |
| `ARGUMENT_TYPE_MISMATCH` | `UNRESOLVED_REFERENCE` | 5 |
| `ARGUMENT_TYPE_MISMATCH` | `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 5 |
| `CANNOT_INFER_PARAMETER_TYPE` | `UNRESOLVED_REFERENCE` | 5 |
| `ARGUMENT_TYPE_MISMATCH` | `CANNOT_INFER_PARAMETER_TYPE` | 4 |
| `ARGUMENT_TYPE_MISMATCH` | `INVALID_TYPE_OF_ANNOTATION_MEMBER,RETURN_TYPE_MISMATCH` | 4 |
| `ARGUMENT_TYPE_MISMATCH` | `RETURN_TYPE_MISMATCH` | 4 |
| `CANNOT_INFER_PARAMETER_TYPE` | `OVERLOAD_RESOLUTION_AMBIGUITY` | 4 |
| `CANNOT_INFER_PARAMETER_TYPE` | `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 4 |
| `INAPPLICABLE_CANDIDATE` | `CANNOT_INFER_PARAMETER_TYPE` | 4 |
| `OVERLOAD_RESOLUTION_AMBIGUITY` | `UNRESOLVED_REFERENCE` | 4 |
| `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | `TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED,WRONG_NUMBER_OF_TYPE_ARGUMENTS` | 4 |
| `ARGUMENT_TYPE_MISMATCH` | `NO_COMPANION_OBJECT` | 3 |
| `ARGUMENT_TYPE_MISMATCH` | `OPERATOR_MODIFIER_REQUIRED` | 3 |
| `CANNOT_INFER_PARAMETER_TYPE` | `ARGUMENT_TYPE_MISMATCH` | 3 |
| `CANNOT_INFER_PARAMETER_TYPE` | `NONE_APPLICABLE` | 3 |
| `EXPOSED_TYPEALIAS_EXPANDED_TYPE` | `INVISIBLE_REFERENCE` | 3 |
| `FUNCTION_CALL_EXPECTED` | `UNRESOLVED_REFERENCE` | 3 |
| `INAPPLICABLE_CANDIDATE` | `ARGUMENT_TYPE_MISMATCH` | 3 |
| `NONE_APPLICABLE` | `INAPPLICABLE_CANDIDATE` | 3 |
| `NONE_APPLICABLE` | `OVERLOAD_RESOLUTION_AMBIGUITY` | 3 |
| `NONE_APPLICABLE` | `UNRESOLVED_REFERENCE` | 3 |
| `NULL_FOR_NONNULL_TYPE` | `ARGUMENT_TYPE_MISMATCH,CANNOT_INFER_PARAMETER_TYPE` | 3 |
| `SMARTCAST_IMPOSSIBLE` | `UNSAFE_CALL` | 3 |
| `UNRESOLVED_REFERENCE` | `CANNOT_INFER_VALUE_PARAMETER_TYPE` | 3 |
| `UNSUPPORTED` | `SYNTAX` | 3 |
| `ARGUMENT_TYPE_MISMATCH` | `ANNOTATION_ARGUMENT_MUST_BE_CONST,CANNOT_INFER_PARAMETER_TYPE,NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION` | 2 |
| `ARGUMENT_TYPE_MISMATCH` | `CANNOT_INFER_VALUE_PARAMETER_TYPE` | 2 |
| `ARGUMENT_TYPE_MISMATCH` | `INAPPLICABLE_CANDIDATE` | 2 |
| `ARGUMENT_TYPE_MISMATCH` | `INITIALIZER_TYPE_MISMATCH,TYPE_INTERSECTION_AS_REIFIED_ERROR` | 2 |
| `ARGUMENT_TYPE_MISMATCH` | `INNER_CLASS_CONSTRUCTOR_NO_RECEIVER` | 2 |
| `ARGUMENT_TYPE_MISMATCH` | `INVISIBLE_REFERENCE` | 2 |
| `ASSIGNMENT_TYPE_MISMATCH` | `CANNOT_INFER_PARAMETER_TYPE` | 2 |
| `ASSIGNMENT_TYPE_MISMATCH` | `EXPECTED_PARAMETER_TYPE_MISMATCH` | 2 |
| `BACKING_FIELD_IN_INTERFACE` | `PROPERTY_INITIALIZER_IN_INTERFACE` | 2 |
| `CANNOT_INFER_PARAMETER_TYPE` | `ERROR_IN_CONTRACT_DESCRIPTION` | 2 |
| `CANNOT_INFER_PARAMETER_TYPE` | `FUNCTION_CALL_EXPECTED,SYNTAX,UNRESOLVED_REFERENCE` | 2 |
| `CANNOT_INFER_PARAMETER_TYPE` | `SYNTAX` | 2 |
| `CANNOT_INFER_PARAMETER_TYPE` | `UNRESOLVED_REFERENCE_WRONG_RECEIVER,UPPER_BOUND_VIOLATED` | 2 |
| *307 more* | | |

Names kc gives its errors that kotlinc doesn't declare as errors (a plugin's, or a mistake): `ACTUAL_ANNOTATION_CONFLICTING_DEFAULT_ARGUMENT_VALUE` (3), `AMBIGUOUS_ACTUALS` (2), `NO_ACTUAL_FOR_EXPECT` (14).

## Errors kotlinc doesn't report

kc's errors on lines where the markup expects no diagnostic, in the tests it checked, by their names, or by their messages with names replaced by _ for those kc doesn't name. Not those of an error the test's `DIAGNOSTICS` directive switches off, which kotlinc reports too, as far as kc's messages name it. In a test kotlinc compiles, one is a false error; in one it rejects, it can also be the same error on another line, or one kotlinc doesn't report after a first.

| Error | Count |
|:---|---:|
| `EXTENDING_AN_ANNOTATION_CLASS_ERROR` | 4 |
| `UNRESOLVED_REFERENCE` | 2 |
| `ABSTRACT_MEMBER_NOT_IMPLEMENTED` | 1 |
| `ARGUMENT_TYPE_MISMATCH` | 1 |
| `CANNOT_INFER_PARAMETER_TYPE` | 1 |
| `UNSUPPORTED` | 1 |

## Unsupported features

By the features the parser (with error recovery) and the checker found. A test counts for each.

### Greedy order

At each step, the feature that unblocks the most tests given the ones before it.

## Warnings

Of the tests kc compiled, warnings don't decide the category: those are about errors. kc reports 5889 of the 5898 warnings the tests expect (99.8%) on their lines, and 2 warnings on lines that don't expect them, but for those a test's `DIAGNOSTICS` directive switches off.

Of the 173 warnings kc reports, 167 are on every line the tests expect them and nowhere else; the table lists the other 6.

| Warning kc reports | Expected | On their lines | Elsewhere |
|:---|---:|---:|---:|
| `UNREACHABLE_CODE` | 162 | 161 | 0 |
| `RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS` | 114 | 111 | 0 |
| `USELESS_CAST` | 95 | 94 | 0 |
| `ACTUAL_ANNOTATIONS_NOT_MATCH_EXPECT` | 60 | 59 | 0 |
| `INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING` | 34 | 31 | 1 |
| `OVERRIDE_DEPRECATION` | 30 | 30 | 1 |

The warnings the tests expect that kc doesn't report, as a backlog.

| Warning | Count |
|:---|---:|


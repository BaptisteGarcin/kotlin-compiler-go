# Kotlin's diagnostics tests on kc

The diagnostics tests of JetBrains/kotlin v2.5.0 for the JVM (`compiler/testData/diagnostics/`: tests/, testsWithStdLib/, testsWithJvmBackend/, testsWithAnyBackend/, foreignAnnotationsTests/), each compiled by kc. A test's markup marks the diagnostics kotlinc reports, and its `RUN_PIPELINE_TILL` says whether kotlinc stops with errors before code generation (`FRONTEND`, `FIR2IR`, `LOWERINGS`) or goes on to the backend (`CODEGEN`). `bench/kotlin-tests.sh diagnostics` writes this file, and [docs/conformance.md](../../docs/conformance.md) explains it.

Of 11608 test files, 1100 are skipped and 10508 run.

| Result | Tests | Share |
|:---|---:|---:|
| rejects invalid | 5600 | 53.3% |
| accepts valid | 4908 | 46.7% |
| accepts invalid | 0 | 0.0% |
| rejects valid | 0 | 0.0% |
| parse/unsupported | 0 | 0.0% |
| crash | 0 | 0.0% |

*Rejects invalid* and *accepts valid* agree with kotlinc. *Accepts invalid* is code kotlinc rejects that kc compiles; *rejects valid*, code kotlinc compiles that kc's checker rejects. Both are bugs. A *parse/unsupported* test uses a feature kc doesn't support, which says nothing about its checks.

Of the 5600 tests both reject, kc reports an error on the line of an expected one in 5578.

A test is invalid if it stops before the backend or marks an error: one that runs to it (`CODEGEN`) can mark the JVM backend's errors, such as `CONFLICTING_JVM_DECLARATIONS`. Of the tests run, 269 stop at `FRONTEND` but mark no error: most add the `CHECK_TYPE` helpers, whose names (`_`) kotlinc reports outside the test infrastructure, or have a `RUN_PIPELINE_TILL` the test infrastructure doesn't check (`LANGUAGE_FEATURE_TOGGLED`), and count as valid; the others leave their errors out with the `DIAGNOSTICS` directive. 132 run to the backend and mark one. 5 marked names have no declared severity (debug information, for one), and count as neither.

The names without a severity: `DEBUG_INFO_EXPRESSION_TYPE` (1367), `DEBUG_INFO_CSR_MIGHT_BE_USED` (54), `DEBUG_INFO_CALL` (31), `DEBUG_INFO_CSR_MIGHT_BE_USED_INSTEAD_OF_IMPORT` (16), `DEBUG_INFO_CALLABLE_OWNER` (6).

## Skipped

Tests for other platforms, that need language features off by default or compiler options, or modules other than plain dependencies, or whose FIR diagnostics aren't checked.

| Reason | Tests | Examples |
|:---|---:|:---|
| `LANGUAGE` | 530 | `foreignAnnotationsTests/java8Tests/jspecify/warnMode/DnnOverridesFlexibleDisabled.kt`, `foreignAnnotationsTests/java8Tests/jspecify/warnMode/forkPointCausedByWarnAnnotationDisableConsiderForkPointsWhenCheckingContradictions.kt` |
| `LANGUAGE +MultiPlatformProjects (directory)` | 370 | `tests/multiplatform/abstractEnumInIr.kt`, `tests/multiplatform/actualAnnotationsNotMatchExpect/actualInnerClassMissingMember.kt` |
| `Java modules (module-info.java)` | 60 | `foreignAnnotationsTests/java11Tests/jspecify/moduleAnnotations/strict/NullUnmarkedAndNullMarkedConflictA.kt`, `foreignAnnotationsTests/java11Tests/jspecify/moduleAnnotations/strict/NullUnmarkedAndNullMarkedConflictB.kt` |
| `API_VERSION` | 50 | `tests/collectionLiterals/experimentalMarkerWasExperimental.kt`, `tests/deprecated/deprecatedSinceKotlin/error.kt` |
| `LANGUAGE_FEATURE_TOGGLED` | 26 | `tests/annotations/positionedValueArgumentForJava.kt`, `tests/callableReference/generic/innerConstructorsThroughInheritedCompanion.kt` |
| `IGNORE_FIR_DIAGNOSTICS` | 17 | `tests/jvm/contextParameters/kt59590WithContextParameters.kt`, `tests/jvm/duplicateJvmSignature/accidentalOverrides/overridesNothing.kt` |
| `-Xjava-direct` | 16 | `tests/jvm/javaDirect/ambiguousInheritedInnerClassAcrossSourceAndKotlinSupertypes.kt`, `tests/jvm/javaDirect/inheritedInnerShadowsOuterDeclared.kt` |
| `other sources (.xml)` | 8 | `foreignAnnotationsTests/tests/externalAnnotations/constructorParameterNotNull.kt`, `foreignAnnotationsTests/tests/externalAnnotations/constructorParameterNotNull2.kt` |
| `JDK_KIND` | 7 | `tests/j+k/javaModuleImportDeclarations.kt`, `tests/jvm/modules/jdkReleaseFlag/jdk11Release12.kt` |
| `kotlinc crashes` | 4 | `tests/callResolution/eagerLambdaAnalysis/suspendAndSamWithAnonymFun.kt`, `tests/collectionLiterals/collectionLiteralsDisabled/outerTypeVariableInExpectedType.kt` |
| `DONT_TARGET_EXACT_BACKEND: JVM_IR` | 3 | `testsWithAnyBackend/tailrec/overload/noConflictingOverloadsWithDeprecatedHidden/FunctionsInMemberScope_klib.kt`, `testsWithAnyBackend/tailrec/overload/noConflictingOverloadsWithDeprecatedHidden/FunctionsInPackage_klib.kt` |
| `LANGUAGE_VERSION` | 2 | `tests/companionBlocks/binaryPoisoningBefore2_5.kt`, `tests/testsWithJava21/newListMethodsImmutable22.kt` |
| `TARGET_BACKEND: NATIVE, JS_IR, WASM` | 2 | `testsWithAnyBackend/inlineOverrideDefaultWarning.kt`, `testsWithAnyBackend/inlineOverrideDefaultWarningWithInlinedFunInKlib.kt` |
| `modules with dependsOn` | 2 | `tests/noLibraryProvidersDuplication.kt`, `tests/smartCasts/variables/propertyFromDependsOnModule.kt` |
| `@UnderMigration` | 1 | `foreignAnnotationsTests/tests/jsr305NullabilityWarnings/migration/customMigration.kt` |
| `IDE_MODE error` | 1 | `tests/resolve/implicitPropertyTypeThatMakesBehaviorOrderDependantIdeMode.kt` |
| `TARGET_BACKEND: NATIVE, JS_IR` | 1 | `testsWithAnyBackend/crossFileInlineCycle.kt` |

## Accepts invalid

Tests kotlinc rejects that kc compiles, by the errors their markup expects. A test counts for each; *Only error* counts the tests it is the only expected error of, which implementing it alone would fix.

## Rejects valid

Tests kotlinc compiles that kc's checker rejects, by kc's first error, with names replaced by _.

## Errors by diagnostic

For each expected error of the tests kc checked (not unsupported), whether kc reported an error on its line. Sorted by the errors kc missed.

kc reports 29674 of 29689 expected errors (99.9%) on their lines. Of the 690 diagnostics expected, kc reports every one of 682 on its line; the table lists the other 8.

| Diagnostic | Expected | Reported | Missed |
|:---|---:|---:|---:|
| `UNRESOLVED_REFERENCE` | 3419 | 3414 | 5 |
| `UNRESOLVED_IMPORT` | 58 | 55 | 3 |
| `RETURN_TYPE_MISMATCH` | 472 | 470 | 2 |
| `ARGUMENT_PASSED_TWICE` | 25 | 24 | 1 |
| `ARGUMENT_TYPE_MISMATCH` | 2038 | 2037 | 1 |
| `CANNOT_INFER_PARAMETER_TYPE` | 1105 | 1104 | 1 |
| `RETURN_NOT_ALLOWED` | 72 | 71 | 1 |
| `UNSAFE_CALL` | 939 | 938 | 1 |

### Missed errors by cause

Why kc reports no error on the line of an expected one, the first that applies: *accepted*, it compiled the test; *environment*, the test has no `WITH_STDLIB`, which gives kotlinc the test infrastructure's minimal standard library, and the error is an unsigned literal, a name, index operator or package that only the full one, which kc gets, declares (`println`, `listOf`, `MutableMap.set`, `kotlin.math`), or the test has no `FULL_JDK`, which gives kotlinc the mock JDK, and the error is an import of a package or a member that only the real one has (`java.util.function`, `Method.parameters`); *syntax-error*, kc's parser rejected the code, and kc checked it as recovered from kotlinc's grammar, and the error is in a statement or declaration that recovery left out; *module-not-compiled*, the error is in a module after one that failed, which isn't compiled; *nearby*, kc reported an error within 3 lines of it on a line the markup expects none on (most likely the error, at another position); *missing-check*, none of those.

| Cause | Missed | Share | Most missed |
|:---|---:|---:|:---|
| accepted | 0 | 0.0% |  |
| environment | 5 | 33.3% | `UNRESOLVED_IMPORT` 3, `UNRESOLVED_REFERENCE` 2 |
| syntax-error | 4 | 26.7% | `UNRESOLVED_REFERENCE` 2, `RETURN_NOT_ALLOWED` 1, `RETURN_TYPE_MISMATCH` 1 |
| module-not-compiled | 0 | 0.0% |  |
| nearby | 2 | 13.3% | `ARGUMENT_PASSED_TWICE` 1, `CANNOT_INFER_PARAMETER_TYPE` 1 |
| missing-check | 4 | 26.7% | `ARGUMENT_TYPE_MISMATCH` 1, `RETURN_TYPE_MISMATCH` 1, `UNRESOLVED_REFERENCE` 1, `UNSAFE_CALL` 1 |

### Errors by name

kc reports 28983 of the 29689 expected errors (97.6%) on their lines under kotlinc's names, and 691 (2.3% of those it reports on their lines) under other names: the error is found, but called something else, or kc reports another error first. [diagnostics-misnamed.tsv](diagnostics-misnamed.tsv) lists each expected error kc doesn't report under its name, with the names kc reports on its line.

Of those, 371 are *secondary*: each of kc's errors on the line is another diagnostic the line expects, so kc found the line's error but not this one, which kotlinc reports as well, most often as a consequence of the first. 270 are *other name*: none of kc's errors on the line is expected there, so kc called the error something else or reported another first. 50 are *mixed*.

| Kind | Errors | Most often |
|:---|---:|:---|
| secondary | 371 | `UNRESOLVED_REFERENCE` 65, `ARGUMENT_TYPE_MISMATCH` 48, `CANNOT_INFER_PARAMETER_TYPE` 34, `CANNOT_INFER_VALUE_PARAMETER_TYPE` 9, `TOO_MANY_ARGUMENTS` 9 |
| other name | 270 | `UNRESOLVED_REFERENCE` 25, `ARGUMENT_TYPE_MISMATCH` 23, `NONE_APPLICABLE` 19, `INAPPLICABLE_CANDIDATE` 15, `CANNOT_INFER_PARAMETER_TYPE` 13 |
| mixed | 50 | `UNRESOLVED_REFERENCE` 7, `ARGUMENT_TYPE_MISMATCH` 4, `INAPPLICABLE_CANDIDATE` 4, `CANNOT_INFER_PARAMETER_TYPE` 3, `CANNOT_INFER_IT_PARAMETER_TYPE` 2 |

The diagnostics kc reports most often under other names:

| Diagnostic | Expected | Reported | Named | Other name |
|:---|---:|---:|---:|---:|
| `UNRESOLVED_REFERENCE` | 3419 | 3414 | 3317 | 97 |
| `ARGUMENT_TYPE_MISMATCH` | 2038 | 2037 | 1962 | 75 |
| `CANNOT_INFER_PARAMETER_TYPE` | 1105 | 1104 | 1054 | 50 |
| `NONE_APPLICABLE` | 217 | 217 | 189 | 28 |
| `INAPPLICABLE_CANDIDATE` | 174 | 174 | 149 | 25 |
| `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 344 | 344 | 329 | 15 |
| `RETURN_TYPE_MISMATCH` | 472 | 470 | 457 | 13 |
| `TOO_MANY_ARGUMENTS` | 133 | 133 | 121 | 12 |
| `INITIALIZER_TYPE_MISMATCH` | 516 | 516 | 505 | 11 |
| `NO_VALUE_FOR_PARAMETER` | 197 | 197 | 186 | 11 |
| `CANNOT_INFER_VALUE_PARAMETER_TYPE` | 114 | 114 | 104 | 10 |
| `ASSIGNMENT_TYPE_MISMATCH` | 169 | 169 | 160 | 9 |
| `SYNTAX` | 1076 | 1076 | 1067 | 9 |
| `INVISIBLE_REFERENCE` | 559 | 559 | 551 | 8 |
| `NULL_FOR_NONNULL_TYPE` | 390 | 390 | 382 | 8 |
| `VARIABLE_EXPECTED` | 58 | 58 | 50 | 8 |
| `CONST_VAL_WITH_NON_CONST_INITIALIZER` | 206 | 206 | 199 | 7 |
| `WRONG_MODIFIER_TARGET` | 512 | 512 | 505 | 7 |
| `CANNOT_INFER_IT_PARAMETER_TYPE` | 9 | 9 | 3 | 6 |
| `FUNCTION_CALL_EXPECTED` | 31 | 31 | 25 | 6 |
| `TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR` | 67 | 67 | 61 | 6 |
| `TYPE_MISMATCH` | 38 | 38 | 32 | 6 |
| `UNSUPPORTED` | 230 | 230 | 224 | 6 |
| `LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR` | 53 | 53 | 48 | 5 |
| `NO_CONTEXT_ARGUMENT` | 155 | 155 | 150 | 5 |
| `OVERLOAD_RESOLUTION_AMBIGUITY` | 382 | 382 | 377 | 5 |
| `WRONG_NUMBER_OF_TYPE_ARGUMENTS` | 285 | 285 | 280 | 5 |
| `ANNOTATION_ARGUMENT_MUST_BE_CONST` | 252 | 252 | 248 | 4 |
| `ITERATOR_MISSING` | 22 | 22 | 18 | 4 |
| `NAMED_PARAMETER_NOT_FOUND` | 54 | 54 | 50 | 4 |
| `OTHER_ERROR` | 4 | 4 | 0 | 4 |
| `PROJECTION_ON_NON_CLASS_TYPE_ARGUMENT` | 20 | 20 | 16 | 4 |
| `SMARTCAST_IMPOSSIBLE` | 209 | 209 | 205 | 4 |
| `UNSAFE_CALL` | 939 | 938 | 934 | 4 |
| `UNSUPPORTED_FEATURE` | 222 | 222 | 218 | 4 |
| `VAL_REASSIGNMENT` | 254 | 254 | 250 | 4 |
| `WRONG_ANNOTATION_TARGET` | 422 | 422 | 418 | 4 |
| `ABSTRACT_FUNCTION_IN_NON_ABSTRACT_CLASS` | 3 | 3 | 0 | 3 |
| `ARGUMENT_PASSED_TWICE` | 25 | 24 | 21 | 3 |
| `CANNOT_INFER_RECEIVER_PARAMETER_TYPE` | 8 | 8 | 5 | 3 |

What kc reports instead, by the expected error and kc's names of the errors on its line (`-` for an error kc doesn't name):

| Expected | kc | Count |
|:---|:---|---:|
| `UNRESOLVED_REFERENCE` | `SYNTAX` | 31 |
| `ARGUMENT_TYPE_MISMATCH` | `CANNOT_INFER_PARAMETER_TYPE` | 8 |
| `ARGUMENT_TYPE_MISMATCH` | `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 7 |
| `CANNOT_INFER_PARAMETER_TYPE` | `UNRESOLVED_REFERENCE` | 7 |
| `NONE_APPLICABLE` | `UNRESOLVED_REFERENCE` | 7 |
| `ARGUMENT_TYPE_MISMATCH` | `UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR,UNSUPPORTED_FEATURE` | 6 |
| `CANNOT_INFER_PARAMETER_TYPE` | `ARGUMENT_TYPE_MISMATCH` | 6 |
| `UNRESOLVED_REFERENCE` | `ARGUMENT_TYPE_MISMATCH` | 6 |
| `ARGUMENT_TYPE_MISMATCH` | `UNRESOLVED_REFERENCE` | 5 |
| `CANNOT_INFER_PARAMETER_TYPE` | `OVERLOAD_RESOLUTION_AMBIGUITY` | 5 |
| `CANNOT_INFER_VALUE_PARAMETER_TYPE` | `UNRESOLVED_REFERENCE` | 5 |
| `ARGUMENT_TYPE_MISMATCH` | `INVALID_TYPE_OF_ANNOTATION_MEMBER,RETURN_TYPE_MISMATCH` | 4 |
| `ARGUMENT_TYPE_MISMATCH` | `NONE_APPLICABLE` | 4 |
| `ARGUMENT_TYPE_MISMATCH` | `NO_VALUE_FOR_PARAMETER` | 4 |
| `ARGUMENT_TYPE_MISMATCH` | `RETURN_TYPE_MISMATCH` | 4 |
| `CANNOT_INFER_PARAMETER_TYPE` | `INAPPLICABLE_CANDIDATE,UPPER_BOUND_VIOLATED` | 4 |
| `CANNOT_INFER_PARAMETER_TYPE` | `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | 4 |
| `INAPPLICABLE_CANDIDATE` | `CANNOT_INFER_PARAMETER_TYPE` | 4 |
| `OVERLOAD_RESOLUTION_AMBIGUITY` | `UNRESOLVED_REFERENCE` | 4 |
| `UNRESOLVED_REFERENCE` | `ASSIGNMENT_IN_EXPRESSION_CONTEXT` | 4 |
| `UNRESOLVED_REFERENCE` | `INITIALIZER_REQUIRED_FOR_DESTRUCTURING_DECLARATION` | 4 |
| `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | `TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED,WRONG_NUMBER_OF_TYPE_ARGUMENTS` | 4 |
| `UNRESOLVED_REFERENCE_WRONG_RECEIVER` | `UNRESOLVED_REFERENCE` | 4 |
| `ARGUMENT_TYPE_MISMATCH` | `NO_COMPANION_OBJECT` | 3 |
| `ARGUMENT_TYPE_MISMATCH` | `OPERATOR_MODIFIER_REQUIRED` | 3 |
| `ARGUMENT_TYPE_MISMATCH` | `UNSAFE_CALL` | 3 |
| `ASSIGNMENT_TYPE_MISMATCH` | `NONE_APPLICABLE` | 3 |
| `CANNOT_INFER_PARAMETER_TYPE` | `NONE_APPLICABLE` | 3 |
| `CONST_VAL_WITH_NON_CONST_INITIALIZER` | `UNRESOLVED_REFERENCE` | 3 |
| `EXPOSED_TYPEALIAS_EXPANDED_TYPE` | `INVISIBLE_REFERENCE` | 3 |
| `FUNCTION_CALL_EXPECTED` | `UNRESOLVED_REFERENCE` | 3 |
| `INAPPLICABLE_CANDIDATE` | `ARGUMENT_TYPE_MISMATCH` | 3 |
| `INAPPLICABLE_CANDIDATE` | `NONE_APPLICABLE` | 3 |
| `INCOMPATIBLE_MODIFIERS` | `WRONG_MODIFIER_TARGET` | 3 |
| `INITIALIZER_TYPE_MISMATCH` | `ARGUMENT_TYPE_MISMATCH,UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR,UNSUPPORTED_FEATURE` | 3 |
| `NONE_APPLICABLE` | `INAPPLICABLE_CANDIDATE` | 3 |
| `NONE_APPLICABLE` | `OVERLOAD_RESOLUTION_AMBIGUITY` | 3 |
| `NULL_FOR_NONNULL_TYPE` | `ARGUMENT_TYPE_MISMATCH,CANNOT_INFER_PARAMETER_TYPE` | 3 |
| `RETURN_TYPE_MISMATCH` | `ARGUMENT_TYPE_MISMATCH` | 3 |
| `SMARTCAST_IMPOSSIBLE` | `UNSAFE_CALL` | 3 |
| *387 more* | | |

## Errors kotlinc doesn't report

kc's errors on lines where the markup expects no diagnostic, in the tests it checked, by their names, or by their messages with names replaced by _ for those kc doesn't name. Not those of an error the test's `DIAGNOSTICS` directive switches off, which kotlinc reports too, as far as kc's messages name it. In a test kotlinc compiles, one is a false error; in one it rejects, it can also be the same error on another line, or one kotlinc doesn't report after a first.

| Error | Count |
|:---|---:|
| `CANNOT_INFER_PARAMETER_TYPE` | 15 |
| `ARGUMENT_TYPE_MISMATCH` | 10 |
| `OVERLOAD_RESOLUTION_AMBIGUITY` | 7 |
| `UNRESOLVED_REFERENCE` | 7 |
| `EXTENDING_AN_ANNOTATION_CLASS_ERROR` | 4 |
| `NONE_APPLICABLE` | 4 |
| `ABSTRACT_MEMBER_NOT_IMPLEMENTED` | 2 |
| `CONFLICTING_JVM_DECLARATIONS` | 2 |
| `INITIALIZER_TYPE_MISMATCH` | 2 |
| `MULTIPLE_VARARG_PARAMETERS` | 2 |
| `SUPERTYPE_NOT_INITIALIZED` | 2 |
| `WRONG_MODIFIER_TARGET` | 2 |
| `ABSTRACT_CLASS_MEMBER_NOT_IMPLEMENTED` | 1 |
| `AMBIGUOUS_COLLECTION_LITERAL` | 1 |
| `ASSIGNMENT_TYPE_MISMATCH` | 1 |
| `ASSIGN_OPERATOR_AMBIGUITY` | 1 |
| `CANNOT_INFER_VALUE_PARAMETER_TYPE` | 1 |
| `CONTEXT_SENSITIVE_RESOLUTION_AMBIGUITY` | 1 |
| `DELEGATE_SPECIAL_FUNCTION_MISSING` | 1 |
| `FINAL_SUPERTYPE` | 1 |
| `FUNCTION_EXPECTED` | 1 |
| `IMPLICIT_NOTHING_RETURN_TYPE` | 1 |
| `INCONSISTENT_RETURN_TYPES_IN_OF_OVERLOADS` | 1 |
| `INVISIBLE_REFERENCE` | 1 |
| `JAVA_FIELD_SHADOWED_BY_KOTLIN_PROPERTY` | 1 |
| `MISSING_DEPENDENCY_CLASS` | 1 |
| `NO_COMPANION_OBJECT` | 1 |
| `NO_CONTEXT_ARGUMENT` | 1 |
| `NO_RETURN_IN_FUNCTION_WITH_BLOCK_BODY` | 1 |
| `RETURN_TYPE_MISMATCH_OF_OPERATOR_OF` | 1 |
| *14 more* | |

## Unsupported features

By the features the parser (with error recovery) and the checker found. A test counts for each.

### Greedy order

At each step, the feature that unblocks the most tests given the ones before it.

## Warnings

Of the tests kc compiled, warnings don't decide the category: those are about errors. kc reports 5593 of the 5635 warnings the tests expect (99.3%) on their lines, and 2 warnings on lines that don't expect them, but for those a test's `DIAGNOSTICS` directive switches off.

Of the 168 warnings kc reports, 148 are on every line the tests expect them and nowhere else; the table lists the other 20.

| Warning kc reports | Expected | On their lines | Elsewhere |
|:---|---:|---:|---:|
| `DEPRECATION` | 218 | 217 | 0 |
| `TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS` | 186 | 176 | 0 |
| `UNNECESSARY_NOT_NULL_ASSERTION` | 182 | 179 | 0 |
| `UNREACHABLE_CODE` | 162 | 161 | 0 |
| `UNNECESSARY_SAFE_CALL` | 159 | 156 | 0 |
| `RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS` | 114 | 110 | 0 |
| `UNCHECKED_CAST` | 107 | 106 | 0 |
| `USELESS_CAST` | 95 | 94 | 0 |
| `USELESS_ELVIS` | 72 | 71 | 0 |
| `NO_REFLECTION_IN_CLASS_PATH` | 37 | 36 | 0 |
| `INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING` | 34 | 30 | 1 |
| `OVERRIDE_DEPRECATION` | 30 | 30 | 1 |
| `WRONG_TYPE_FOR_JAVA_OVERRIDE` | 27 | 26 | 0 |
| `EQUALITY_NOT_APPLICABLE_WARNING` | 16 | 15 | 0 |
| `ILLEGAL_TYPE_ARGUMENT_FOR_VARARG_PARAMETER_WARNING` | 13 | 12 | 0 |
| `CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING` | 10 | 9 | 0 |
| `FORBIDDEN_IDENTITY_EQUALS_WARNING` | 8 | 7 | 0 |
| `UNNECESSARY_LATEINIT` | 7 | 6 | 0 |
| `RECEIVER_MUTABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS` | 6 | 2 | 0 |
| `OVERLOADS_WITHOUT_DEFAULT_ARGUMENTS` | 3 | 2 | 0 |

The warnings the tests expect that kc doesn't report, as a backlog.

| Warning | Count |
|:---|---:|
| `WRAPPED_LHS_IN_ASSIGNMENT_WARNING` | 1 |


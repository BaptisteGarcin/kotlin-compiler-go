package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// madeErrors are the errors that were warnings before a language feature
// was on: kotlinc's KtDiagnosticFactoryForDeprecation, whose names end in
// _WARNING until then.
var madeErrors = map[string]string{
	"INLINE_PROPERTY_WITH_BACKING_FIELD_DEPRECATION_ERROR":                "ProhibitInlineModifierOnPrimaryConstructorParameters",
	"SINGLE_ANONYMOUS_FUNCTION_WITH_NAME_ERROR":                           "ProhibitSingleNamedFunctionAsExpression",
	"SYNCHRONIZED_BLOCK_ON_VALUE_CLASS_OR_PRIMITIVE_ERROR":                "ProhibitSynchronizationByValueClassesAndPrimitives",
	"SYNCHRONIZED_ON_VALUE_CLASS_ERROR":                                   "ProhibitSynchronizationByValueClassesAndPrimitives",
	"TYPEALIAS_AS_CALLABLE_QUALIFIER_IN_IMPORT_ERROR":                     "ProhibitTypealiasAsCallableQualifierInImport",
	"VAR_IMPLEMENTED_BY_INHERITED_VAL_ERROR":                              "ProhibitImplementingVarByInheritedVal",
	"CONSTRUCTOR_OR_SUPERTYPE_ON_TYPEALIAS_WITH_TYPE_PROJECTION_ERROR":    "ProhibitConstructorAndSupertypeOnTypealiasWithTypeProjection",
	"DECLARATION_OF_ENUM_ENTRY_ENTRIES_ERROR":                             "ForbidEnumEntryNamedEntries",
	"PROJECTION_IN_TYPE_OF_ANNOTATION_MEMBER_ERROR":                       "ForbidProjectionsInAnnotationProperties",
	"REIFIED_TYPE_PARAMETER_ON_ALIAS_ERROR":                               "ForbidReifiedTypeParametersOnTypeAliases",
	"SYNCHRONIZED_IN_ANNOTATION_ERROR":                                    "ForbidJvmAnnotationsOnAnnotationParameters",
	"THROWS_IN_ANNOTATION_ERROR":                                          "ForbidJvmAnnotationsOnAnnotationParameters",
	"ABSTRACT_MEMBER_INCORRECTLY_DELEGATED_ERROR":                         "ForbidObjectDelegationToItself",
	"ANNOTATION_WITH_USE_SITE_TARGET_ON_EXPRESSION_ERROR":                 "ForbidAnnotationsWithUseSiteTargetOnExpressions",
	"IMPLEMENTATION_BY_DELEGATION_WITH_DIFFERENT_GENERIC_SIGNATURE_ERROR": "ForbidImplementationByDelegationWithDifferentGenericSignature",
	"JVM_SERIALIZABLE_LAMBDA_ON_INLINED_FUNCTION_LITERALS_ERROR":          "ForbidJvmSerializableLambdaOnInlinedFunctionLiterals",
	"NESTED_CLASS_NOT_ALLOWED_IN_LOCAL_ERROR":                             "ForbidCompanionInLocalInnerClass",
	"NULLABLE_SUPERTYPE_THROUGH_TYPEALIAS_ERROR":                          "ProhibitNullableTypeThroughTypealias",
	"TYPE_INTERSECTION_AS_REIFIED_ERROR":                                  "ProhibitIntersectionReifiedTypeParameter",
	"CALLABLE_REFERENCE_TO_LESS_VISIBLE_DECLARATION_IN_INLINE_ERROR":      "ForbidExposingLessVisibleTypesInInline",
	"EXTENDING_AN_ANNOTATION_CLASS_ERROR":                                 "ProhibitExtendingAnnotationClasses",
	"LESS_VISIBLE_TYPE_ACCESS_IN_INLINE_ERROR":                            "ForbidExposingLessVisibleTypesInInline",
	"LESS_VISIBLE_TYPE_IN_INLINE_ACCESSED_SIGNATURE_ERROR":                "ForbidExposingLessVisibleTypesInInline",
	"MISSING_DEPENDENCY_IN_INFERRED_TYPE_ANNOTATION_ERROR":                "ForbidImplicitTypeAnnotationWithMissingDependency",
	"PRIVATE_TYPE_USED_IN_NON_PRIVATE_INLINE_FUNCTION_ERROR":              "ForbidExposingLessVisibleTypesInInline",
	"TYPEALIAS_EXPANDS_TO_COMPILER_REQUIRED_ANNOTATION_ERROR":             "ForbidTypeAliasToCompilerRequiredAnnotation",
	"UNSUPPORTED_ARRAY_LITERAL_OUTSIDE_OF_ANNOTATION_ERROR":               "ForbidArrayLiteralsInNonAnnotationContexts",
	"COMPILER_REQUIRED_ANNOTATION_ARGUMENT_MUST_BE_LITERAL_ERROR":         "ForbidNonLiteralStringArgumentsForCompilerRequiredAnnotationParameters",
	"PARENTHESIZED_PACKAGE_QUALIFIER_ERROR":                               "ForbidAnnotationsTypeArgumentsAndParenthesesForPackageQualifier",
	"UPPER_BOUND_VIOLATED_IN_TYPE_OPERATOR_OR_PARAMETER_BOUNDS_ERROR":     "ForbidUpperBoundsViolationOnTypeOperatorAndParameterBounds",
	"VALUE_CLASS_CANNOT_BE_RECURSIVE_VIA_TYPE_PARAMETERS_ERROR":           "ForbidValueClassRecursionViaTypeParameters",
}

// oldWarnings makes warnings of the file's errors that are warnings at
// language version lang.
func (c *Checker) oldWarnings(lang langfeat.Version) {
	c.errs = slices.DeleteFunc(c.errs, func(e *syntax.Error) bool {
		f, ok := madeErrors[e.Name]
		if !ok || lang.Has(f) {
			return false
		}
		w := *e
		w.Severity, w.Name = syntax.SevWarning, strings.TrimSuffix(e.Name, "_ERROR")+"_WARNING"
		c.warns = append(c.warns, &w)
		return true
	})
}

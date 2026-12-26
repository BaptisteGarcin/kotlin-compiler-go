# Unsupported Kotlin

`kc` compiles Kotlin 2 for the JVM with `kotlinc`'s ABI (see [The JVM
ABI](design.md#the-jvm-abi)). This lists what it doesn't compile, or
compiles only in part, and then, in [Differences from
kotlinc](#differences-from-kotlinc), where what it compiles differs from
`kotlinc`'s output. What isn't listed is meant to work as with `kotlinc`.
[Conformance](conformance.md) measures how far that holds on `kotlinc`'s
own tests.

## The language

- Warnings: `kc` reports `kotlinc`'s warnings by their names and
  messages, but only where the types make them certain, so that
  `-Werror` doesn't reject what `kotlinc` compiles. `@Suppress`
  silences a warning by its name, or all of them with `"warnings"`.
  It silences an error by its name, warning of it as `kotlinc` does
  (`ERROR_SUPPRESSION`), only where `kc` can still generate the code: an
  unresolved reference, a missing argument or `dynamic` (`UNSUPPORTED`)
  stays an error.
  These warnings that `kotlinc` 2.5.0 reports with its default
  settings are reported only in part:
  - Those of useless type arguments (KTLC-390), in part: `kc` reports
    `TYPE_ARGUMENTS_NOT_ALLOWED_WARNING` (of a package, of a qualifier
    before a static member or a SAM constructor, and of a reified type
    parameter's class literal),
    `EXPLICIT_TYPE_ARGUMENTS_IN_PROPERTY_ACCESS_WARNING` (of `Unit<T>`
    and a typealias to an object) and
    `WRONG_NUMBER_OF_TYPE_ARGUMENTS_IN_GET_CLASS_WARNING`, each the
    error it becomes in Kotlin 2.6 with
    `-XXLanguage:+ForbidUselessTypeArgumentsIn26` (see below). Its own
    parser doesn't take type arguments without a call (`Unit<Int>`,
    `C<Int>.x`, `C<Int>?.x`); a file it rejects only for those is
    compiled from the tree of `kotlinc`'s grammar instead, as is
    `(x)<Int>`, a call of `x`'s `invoke` that doesn't resolve, and a
    package name with type arguments, `kotlin<Int>.annotation`, which
    is unresolved, as in `kotlinc`. In an annotation's argument, which
    that parser reads apart, it takes them, as `kotlinc`'s grammar
    does: `@A(X<Int>)`, `@A(kotlin<Int>.x.Y)`, but not a list of more
    than one, `@A(X<Int, Int>)`, which is a syntax error, as is an
    annotation's package qualifier with type arguments, `@p<Int>.q.A`.
  - Of the diagnostics that are a `_WARNING` until a language version
    makes them an `_ERROR`, `kc` reports `IMPOSSIBLE_IS_CHECK_WARNING`,
    `IMPOSSIBLE_IS_CHECK_RELYING_ON_NULL_WARNING`,
    `MULTIPLE_DEFAULTS_INHERITED_FROM_SUPERTYPES_DEPRECATION_WARNING`,
    `UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION_DEPRECATION_WARNING`,
    `UPPER_BOUND_VIOLATED_IN_LHS_OF_CLASS_LITERAL_WARNING`,
    `CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING` (of a typealias written with
    type arguments), `DATA_CLASS_COPY_VISIBILITY_WILL_BE_CHANGED_WARNING`,
    `DATA_CLASS_INVISIBLE_COPY_USAGE_WARNING`,
    `NON_PUBLIC_DATA_COPY_CALL_FROM_PUBLIC_INLINE_WARNING` (not of a
    library's data class in an inline function; these three are errors,
    under their `_ERROR` names, with
    `ErrorAboutDataClassCopyVisibilityChange`),
    `TYPE_PARAMETER_AS_REIFIED_DEPRECATION_WARNING`,
    `TYPE_INTERSECTION_AS_REIFIED_DEPRECATION_WARNING`,
    `IDENTITY_SENSITIVE_OPERATIONS_WITH_VALUE_TYPE` and
    `SYNCHRONIZED_BLOCK_ON_JAVA_VALUE_BASED_CLASS` (of a primitive, a
    value class or a class annotated `@jdk.internal.ValueBased`), and,
    in part, `INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING`
    and `UPPER_BOUND_VIOLATED_DEPRECATION_WARNING` (see below).
  - Of the return value checker (`-Xreturn-value-checker=check`, the
    default, or `full`), `kc` reports `RETURN_VALUE_NOT_USED`,
    `RETURN_VALUE_NOT_USED_COERCION` and
    `OVERRIDING_IGNORABLE_WITH_MUST_USE`, and reads `returnsResultOf`
    and `returnsParameter` contracts, with the conformance tests' gaps
    listed in `bench/results/`.

  `kotlinc` 2.5.0 declares other warnings that it doesn't report with
  its default settings, which `kc` doesn't report either: its
  `-XXLanguage` turns on only the features it supports (see below). A feature on by default since 2.5
  or earlier reports an error in their place:
  `WRONG_ANNOTATION_TARGET_WARNING`,
  `INAPPLICABLE_TARGET_ON_PROPERTY_WARNING`,
  `ANNOTATION_WILL_BE_APPLIED_ALSO_TO_PROPERTY_OR_FIELD`,
  `INAPPLICABLE_JVM_FIELD_WARNING`, the
  `DEPRECATED_ACCESS_TO_ENTR*` and `DEPRECATED_ACCESS_TO_ENUM_ENTRY_*`
  warnings, the `MUST_BE_INITIALIZED_*_WARNING`s,
  `INITIALIZATION_BEFORE_DECLARATION_WARNING`,
  `NOT_YET_SUPPORTED_IN_INLINE_WARNING`, `INVISIBLE_REFERENCE_WARNING`,
  `EXPOSED_TYPE_PARAMETER_BOUND_DEPRECATION_WARNING`,
  `NON_PUBLIC_CALL_FROM_PUBLIC_INLINE_DEPRECATION`,
  `DEPRECATED_SMARTCAST_ON_DELEGATED_PROPERTY`,
  `DEPRECATION_ERROR_MIGRATION_PERIOD_WARNING`,
  `ROOT_IDE_PACKAGE_DEPRECATED`, `DEPRECATED_MODIFIER_FOR_TARGET`,
  `INAPPLICABLE_OPERATOR_MODIFIER_WARNING`,
  `MISSING_DEPENDENCY_CLASS_IN_EXPRESSION_TYPE`,
  `MISSING_DEPENDENCY_CLASS_IN_LAMBDA_PARAMETER`,
  `MISSING_DEPENDENCY_CLASS_IN_LAMBDA_RECEIVER`,
  `MISSING_DEPENDENCY_CLASS_IN_TYPEALIAS`,
  `EXPRESSION_OF_NULLABLE_TYPE_IN_CLASS_LITERAL_LHS_WARNING`,
  `UNSUPPORTED_ARRAY_OF_NOTHING_IN_CLASS_LITERAL_LHS`,
  `CONFLICTING_PROJECTION_IN_CALLABLE_REFERENCE_WARNING`,
  `SYNTHETIC_PROPERTY_WITHOUT_JAVA_ORIGIN` and
  `TYPE_MISMATCH_WHEN_FLEXIBILITY_CHANGES`. Others need a feature
  that is off by default:
  `MISSING_BRANCH_FOR_NON_ABSTRACT_SEALED_CLASS`
  and `INEFFICIENT_EQUALS_OVERRIDING_IN_VALUE_CLASS`. Some have no report
  site in K2: `REDUNDANT_LABEL_WARNING`,
  `RESOLVED_TO_UNDERSCORE_NAMED_CATCH_PARAMETER`,
  `REPEATED_ANNOTATION_WARNING`, `OPT_IN_MARKER_ON_OVERRIDE_WARNING`,
  `LOCAL_VARIABLE_WITH_TYPE_PARAMETERS_WARNING`,
  `DEPRECATED_MODIFIER_PAIR` and
  `DEPRECATED_MODIFIER_CONTAINING_DECLARATION` (no modifier pair or
  containing declaration is deprecated).

  Of a program with a syntax error, `kc` checks what `kotlinc`'s FIR
  keeps of the broken code, but leaves out the statements and
  declarations it can't lower. Where it left something out, only the
  warnings that what is left out can't be the reason for are reported:
  those judged by the syntax and modifiers of what is kept, by literals
  alone, by the types of a declaration's header, or by two declarations
  that are both kept, such as `REDUNDANT_MODIFIER`, `FINAL_UPPER_BOUND`
  and a `USELESS_IS_CHECK` of a literal; not those of what isn't used or
  reached, of an expression's type, of what a name resolves to, or of
  overrides. That is so in the whole module if it left out a
  declaration, or code other declarations see (an inline function's
  body, a contract, an expression body or initializer whose type is
  inferred); else only in the outermost declarations whose bodies lost
  statements, with a class's whole body for an `init` block. The other
  warnings are all reported. `kotlinc`'s command line prints no
  warnings at all with an error.

  These are reported only in part:
  - The null checks, such as `UNNECESSARY_SAFE_CALL`,
    `SENSELESS_COMPARISON` and `USELESS_ELVIS`, never of a platform
    type, a type parameter or a type `kc` couldn't resolve, but
    `UNNECESSARY_SAFE_CALL` and `UNNECESSARY_NOT_NULL_ASSERTION` of a
    value that Java annotations that only warn say isn't null (see
    the next item), and of a Java collection that an annotation or
    null-marked code makes not null, which stays a platform type, being
    both the mutable collection and the read-only one: the result of a
    Java method, a Java field, or a `val` initialized with them, where
    K2's type is `(Mutable)List<T>`, and of a lambda's parameter of type
    `V` of an extension on `ConcurrentMap<K, V>` called on a
    `ConcurrentHashMap<String, Int>`, which K2 warns of as an `Int`
    until language version 2.6 (KTLC-416).
  - `TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS` and
    `RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS`, of the
    nullability that the Java annotations `kotlinc` only warns by
    under its default report levels give Java declarations: JSR-305's
    nicknames of `@Nonnull` (`@TypeQualifierNickname`, as Spring's
    `@Nullable`), its defaults (`@TypeQualifierDefault`, as
    `@ParametersAreNonnullByDefault` or Spring's `@NonNullApi` and
    `@NonNullFields`) on methods, classes, outer classes and packages
    (`package-info`), androidx's `RecentlyNonNull` and
    `RecentlyNullable`, and Chromium's
    `@Nullable`, `@NonNull`, `@NullMarked` and `@NullUnmarked`, as
    jSpecify's under `-Xjspecify-annotations=warn` (see below). The
    receiver warning
    is reported of an explicit receiver of a member, of an extension on
    a type that isn't nullable, of an operator or a `for` loop; the
    mismatch of an argument, an assigned value, a condition, a thrown
    value, and the value of a declaration of a type that isn't
    nullable. The values judged are calls of Java methods, reads of
    Java fields, and `val`s and the file's properties initialized with
    them without a declared type; not implicit receivers (in `with`,
    context arguments), destructuring, delegates, a generic callee's
    parameter of a type parameter, or a value `kc` smart casts. A type
    argument's warn-level nullability, inside or around one whose
    annotation is strict, is judged of a value read from it through a
    member whose result is the class's type parameter, `list.get(0)`,
    `list[0]` and `e!!.get(0)`, of a call, a Java field or a `val`
    initialized with them. A type argument inferred from a lambda's result is judged only where a
    `val` is initialized with the call, `mapped[0]` of `val mapped =
    c.map { it.method() }`, and only by the lambda's last expression. A Java
    method that overrides another keeps such nullability only where the
    methods it overrides have the same, as `kotlinc` merges theirs; the
    warn-level nullability a Java method inherits from those it
    overrides isn't read, though the nullability their annotations give
    its result is, as in `kotlinc`, over its class's own warn-level
    default. `WRONG_TYPE_FOR_JAVA_OVERRIDE` is reported of a Kotlin
    override of such a method, by the top of its result's and
    parameters' types: written as nullable or a type parameter that may
    be where the method's is not null, or, for a parameter it makes
    nullable, as one that can't be. `UNEXHAUSTIVE_WHEN_BASED_ON_JAVA_ANNOTATIONS`
    is reported of a `when` whose subject is such a value that the
    annotations say may be null, whose branches cover every value but
    null, and `WHEN_SUBJECT_CAN_BE_NULL_IN_JAVA` of one whose subject is
    a platform value of an enum or `Boolean` that no annotation says
    isn't null. `-Xjsr305` sets the report levels of JSR-305's
    nicknames and defaults as `kotlinc`'s does: `ignore` leaves them
    out, and with it jSpecify's and Chromium's defaults, `strict` makes
    types by them, as the annotations `kotlinc` always reads do, and
    `under-migration:` and `@fq.Name:` set those of annotations marked
    `@UnderMigration` and of one annotation, whose own
    `@UnderMigration` status is its level otherwise. Strict nicknames
    and defaults for `TYPE_USE` reach type arguments, wildcards' bounds
    and array elements, from the declaration's scopes or a type
    annotation on the type itself, as K2 enhances them; a Java
    collection they make non-null stays a platform type (see the null
    checks above), and a Java override's strict nullability is merged with the methods' it
    overrides only by the top of its types. `-Xjspecify-annotations` sets the report level of jSpecify's
    annotations as `kotlinc`'s does: `strict`, the default, makes types
    by them; `warn` only warns by them, as by Chromium's, which are
    jSpecify's under other names: by `@Nullable` and `@NonNull` at the
    top of a declaration's type and on its array elements, and by the
    defaults of `@NullMarked` and `@NullUnmarked` there, with
    `@NullnessUnspecified` keeping a platform type. Inside a parameter's
    type, on its type arguments and wildcards' bounds, an argument is
    judged by the type the annotations and defaults make it, and on type
    parameters' bounds: in null-marked code a bound not annotated
    nullable or unspecified isn't null (a method's type parameter's by
    its class's defaults, as K2), so a use of the type parameter there
    takes no nullable argument (`T & Any`), a type argument null is of,
    written or inferred, draws
    `UPPER_BOUND_VIOLATED_BASED_ON_JAVA_ANNOTATIONS`, and a use whose
    bound is nullable is as the receiver's type argument is (a
    projection's capture taking no null). So are the type arguments of
    a null-marked method's result and of a field: a member of such a
    value whose parameter or result is of its class's type parameter
    takes or gives what the value's type argument says, `consume(null)`
    on a `Box<String>` warning, as does the `produce()` of a
    `Box<@Nullable String>`, a `Box<? super String>` and, from a
    null-marked method, a `Box<? extends @Nullable Object>` (by the
    parameter's nullable bound for `? super`, and a raw type).
    `ignore` leaves them out, and with them the defaults of JSR-305 and
    Chromium, as `kotlinc`'s `disabledDefaultAnnotations`.
    `-Xnullability-annotations=@fq.name:level` sets the report level of
    the nullability and mutability annotations of a class or package as
    `kotlinc`'s does, the most specific name winning, over `kotlinc`
    2.5's defaults: `strict` makes types by them, `warn` only warns by
    them, as by androidx's `Recently` annotations, and `ignore` leaves
    them out; `@org.jspecify.annotations:level` is
    `-Xjspecify-annotations`'s. A violated bound of such a Java type
    parameter that a typealias's expansion supplies draws
    `UPPER_BOUND_VIOLATED_IN_TYPEALIAS_EXPANSION_BASED_ON_JAVA_ANNOTATIONS`,
    as in `kotlinc`.
  - The mutability annotations of Java collections, JetBrains'
    `@Unmodifiable`, `@UnmodifiableView`, `@ReadOnly` and `@Mutable` and
    `kotlin.annotations.jvm`'s `@ReadOnly` and `@Mutable`, make a Java
    method's, field's or type argument's collection type read-only or
    mutable, as `kotlinc` 2.5 does under its default levels (`strict`),
    including on type parameters' bounds and through overrides. At
    `warn` they give `RECEIVER_MUTABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS`
    of a call of a mutable collection's member on a value that a
    read-only one makes read-only, `TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS`
    of such a value passed or assigned where a mutable one is expected,
    or extended by a mutable collection's extension that has no read-only
    overload, and `WRONG_TYPE_FOR_JAVA_OVERRIDE` of a Kotlin override
    that returns a read-only collection where the method returns a
    mutable one, also of a lambda's parameter whose type a Java SAM
    type's annotated argument gives (`J.foo { list -> list.add("") }`
    for a `Consumer<@Unmodifiable List<String>>`) and of a value whose
    type is a type parameter captured with such a bound (`b.t` of a
    `B<*>`).
  - Type checks and casts, such as `USELESS_IS_CHECK`,
    `IMPOSSIBLE_IS_CHECK_WARNING`, `USELESS_CAST` and
    `CAST_NEVER_SUCCEEDS`, are judged as `kotlinc` judges them, by the
    declared type and then by its smart casts, but never where a type
    `kc` couldn't resolve is involved, and a platform operand only by
    its nullable upper bound, for `USELESS_IS_CHECK` and `USELESS_CAST`.
  - `UNCHECKED_CAST` only of a cast to a type parameter that isn't
    reified (of another type parameter's value only where it isn't
    smart cast), to a generic type from `Any` or a star-projected
    supertype, to a function type from another of its class, or to a
    generic type whose type arguments its operand's type, smart casts
    included, doesn't tell (a primitive or a `String` only where it
    isn't smart cast), judged as `kotlinc` does but only where
    that type's arguments map to the target class's type parameters
    one by one, without projections, and not of a lambda or a
    reference to an interface; of a platform operand only where its
    type arguments are all stars, as a cast of `Class.forName(name)`.
  - `PARAMETER_NAME_CHANGED_ON_OVERRIDE`,
    `DIFFERENT_NAMES_FOR_THE_SAME_PARAMETER_IN_SUPERTYPES` and
    `DELEGATED_MEMBER_HIDES_SUPERTYPE_OVERRIDE` compare parameter names
    only where they are stable, of the program's and Kotlin libraries'
    functions and the built-in classes' members (`Any`, `CharSequence`,
    `Comparable` and the collections), not Java methods, and the last
    two only of the program's Kotlin members.
  - `PLATFORM_CLASS_MAPPED_TO_KOTLIN` where the Java class is named,
    not through a typealias, and at a call that infers it as a type
    argument only for a boxed primitive's class, as
    `java.lang.Integer::class.java`.
  - `NO_TAIL_CALLS_FOUND` not where a recursive call in tail position
    may be a tail call to `kotlinc`, as one on another receiver.
  - `UNUSED_EXPRESSION` never of property reads, calls or operators;
    of an object only by its name, qualified or not.
  - `EXTENSION_SHADOWED_BY_MEMBER` and
    `EXTENSION_FUNCTION_SHADOWED_BY_MEMBER_PROPERTY_WITH_INVOKE` by the
    members of the program's classes and of the class path's Kotlin
    classes, not of Java classes, and of built-in types only by the
    `size` of arrays, collections and maps, the `length` of strings and
    the operators of numbers and `Char` (`Int.plus`), not their other
    members.
  - `REDUNDANT_ELSE_IN_WHEN` only of a `when` over a Boolean, an enum
    or a sealed class, or one exhaustive through an unguarded `is`
    check of a supertype of the subject's type, also over a Java enum
    or a Java sealed class; not over a type parameter's value.
  - `INCOMPATIBLE_ENUM_COMPARISON` and
    `FORBIDDEN_IDENTITY_EQUALS_WARNING` not where a platform type is
    involved, but for `FORBIDDEN_IDENTITY_EQUALS_WARNING` between two
    values of platform type parameters, judged by their bounds.
  - `EQUALITY_NOT_APPLICABLE_WARNING` of smart-cast values, not of
    enums nor an identity comparison of a value without identity, of
    unrelated types that K1 let both have subtypes, as an interface
    and a class compared with `===`, and of two values of type
    parameters whose class bounds are incompatible,
    `fun <T : Number, K : String> eq(a: T, b: K) = a == b`; not where
    one of the bounds is an enum class.
  - `INCOMPATIBLE_TYPES_WARNING` only of a `when` whose subject is a
    smart-cast variable.
  - `UPPER_BOUND_VIOLATED_DEPRECATION_WARNING` of a typealias's
    constructor call that infers the typealias's type arguments, of a
    class in its type's type arguments, and of a call's inferred type
    argument out of a bound over its type parameter and the call's
    others, as `B : Builder<B, S>`, which K2 doesn't solve as a
    constraint, so that the call compiles, of one inferred for a call
    given too few type arguments, and of a provideDelegate's, of a
    delegate whose type is inferred with its operators, whose result
    then has no `getValue` (KT-61077). Not of a platform type, nor
    of a type parameter that `kc` approximates as a captured star, nor
    of a call `kc` reports an error of the type argument for: one out
    of a proper bound is K2's `CANNOT_INFER_PARAMETER_TYPE`, with
    `ARGUMENT_TYPE_MISMATCH` on the argument whose type puts it out of
    the bound, or on the call where it is an argument for a parameter
    of a proper type; one out of a bound over the type parameter alone,
    as `E : Enum<E>`, and one out of a proper bound in a builder's
    lambda, is named `UPPER_BOUND_VIOLATED`. Where an argument's call's
    type argument is out of such a bound by the type an outer call's
    variable is fixed to, as `K` of `select(SubInv<String>(),
    create())` for `<K : Number> create(): Inv<K>`, the error is the
    outer call's `TYPE_MISMATCH` and the argument's call has the
    warning, as in K2.
  - `INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING` and
    `INFERRED_TYPE_VARIABLE_INTO_POSSIBLE_EMPTY_INTERSECTION` of a call's
    type argument that `kc` infers as an intersection, or that only
    upper constraints and its declared bounds give, of a delegated
    property's `getValue`, and of a lambda's last call after a bare
    `return`, with Unit.
  - `DSL_MARKER_APPLIED_TO_WRONG_TARGET` not on a lambda.
  - `REDUNDANT_EXPLICIT_BACKING_FIELD` not of a field the property
    can't have.
  - `LEAKED_IN_PLACE_LAMBDA` and `WRONG_INVOCATION_KIND` not of a
    parameter used in a callable reference, a safe call or a context
    argument, nor the invocation kind where its calls are in a loop
    that jumps, a lambda that jumps, or a `when` without `else` that
    isn't exhaustive, or in a function that never returns normally but
    by a last `throw` or `TODO()` without using the parameter.
  - `MULTIPLE_DEFAULTS_INHERITED_FROM_SUPERTYPES_DEPRECATION_WARNING`
    not of a class that doesn't override the function.
  - `UNNECESSARY_LATEINIT` not where an object expression or a local
    class reads the property, nor of a type parameter's type.
  - `WRONG_NUMBER_OF_TYPE_ARGUMENTS` not of the inner classes of a local
    class that captures a class's type parameters.
  - `ILLEGAL_TYPE_ARGUMENT_FOR_VARARG_PARAMETER_WARNING` not of a
    constructor call.
  - `CONTEXTUAL_OVERLOAD_SHADOWED` not where a platform type or a type
    `kc` couldn't resolve is involved, nor between overloads with more
    than sixteen pairs of context parameters to compare.
  - `REDUNDANT_ANNOTATION_TARGET` not of an annotation in a bracketed
    list, as `@param:[A B]`.
  - `INCOMPATIBLE_ANNOTATION_TARGETS` only where Java's `@Target` names
    the entries of `ElementType`, not constants of its own.
  - `REDUNDANT_MODIFIER_FOR_TARGET` only of an `open interface`.
  - `OPERATOR_RENAMED_ON_IMPORT` of top-level functions and objects'
    members, the program's and the class path's Kotlin ones.
  - `CANNOT_WEAKEN_ACCESS_PRIVILEGE_WARNING`,
    `CANNOT_CHANGE_ACCESS_PRIVILEGE_WARNING` and
    `CANNOT_INFER_VISIBILITY_WARNING` only of an inherited var's setter.
  - `INFERRED_INVISIBLE_RETURN_TYPE_WARNING`,
    `INFERRED_INVISIBLE_WHEN_TYPE_WARNING`,
    `INFERRED_INVISIBLE_REIFIED_TYPE_ARGUMENT_WARNING` and
    `INFERRED_INVISIBLE_VARARG_TYPE_ARGUMENT_WARNING` only of a private
    top-level class of another file or a package-private Java class of
    another package, or a class nested in one, not of a private or
    protected nested class, nor of an `if` or `when` that an expected
    type gives a type.
  - `JAVA_CLASS_ON_COMPANION` not through an alias of a built-in type.
  - `IMPLICIT_PROPERTY_TYPE_MAKES_BEHAVIOR_ORDER_DEPENDANT` not of a
    delegated property.
  - With `-Wextra`: `UNREACHABLE_CODE` only after a statement that
    always jumps, in the right operand of `true ||` and `false &&` and
    in the body of `while (false)`, not after a loop whose only `break`
    is in such an operand, nor the dead code of a class's
    initialization order; once for each statement, where its dead code
    starts, as `kotlinc`'s command line prints it, though the test data
    marks each range of it apart, as the arguments after one of type
    `Nothing` on a later line (`deadCode/commentsInDeadCode.kt`);
    `ASSIGNED_VALUE_IS_NEVER_READ` and
    `VARIABLE_INITIALIZER_IS_REDUNDANT` only where no statement that
    may read the value comes before it is overwritten or out of scope,
    through `if`, `when`, `try` and loops, and through a `break` or
    `continue` only where it is a statement of its own (not in an `if`
    or a `when`, nor after the value is written in the same statement),
    a catch taken as entered after any statement of the `try`, and, for
    a variable that a lambda not passed to an inline function, a local
    function or a local class reads, only before the first of them and
    outside loops, and in a lambda that only assigns it only where
    nothing reads it after the lambda; a lambda passed to an inline
    function, not for a `crossinline` parameter, runs where it is
    passed, as in `kotlinc`'s graph, its value going on in the rest of
    that statement, left to right, then after it, and to the lambda's
    start again unless a contract says it runs at most once, but not
    from a loop's condition nor past a `return@label` to the lambda
    after the write; `UNUSED_ANONYMOUS_PARAMETER` not
    of a parameter whose name the lambda's body uses for another
    variable; `REDUNDANT_VISIBILITY_MODIFIER` not on an override
    `var` whose modifier may widen a setter it inherits, an override
    property's accessors, nor on an override of a member that inherits
    its visibility; `USELESS_CALL_ON_NOT_NULL` not of a callable
    reference; and `CAN_BE_VAL_DELAYED_INITIALIZATION` and
    `CAN_BE_VAL_LATEINIT` not of a `var` assigned in a loop that runs
    once, `do { … } while (false)`.

- Language features still experimental in Kotlin 2.5 (no
  `sinceVersion` in kotlinc's `LanguageFeature`), which `kotlinc` 2.5
  also rejects without their `-XXLanguage` flags. `kc` turns on, as
  `kotlinc` does, the name-based destructuring short form
  (`-Xname-based-destructuring=only-syntax|name-mismatch|complete`, or
  `-XXLanguage:+EnableNameBasedDestructuringShortForm` and
  `+DeprecateNameMismatchInShortDestructuringWithParentheses`) and
  explicit context arguments (`-Xexplicit-context-arguments`, or
  `-XXLanguage:+ExplicitContextArguments`) and context-sensitive
  resolution by the expected type (`-Xcontext-sensitive-resolution`, or
  `-XXLanguage:+ContextSensitiveResolutionUsingExpectedType`),
  strict equality (`-XXLanguage:+StrictEquals`), full value classes
  (`-XXLanguage:+FullValueClasses`), references to declarations with
  context parameters (`-Xcallable-references-to-contextual`, or
  `-XXLanguage:+CallableReferencesToContextual`), collection literals
  (`-Xcollection-literals`, or `-XXLanguage:+CollectionLiterals` with
  `+CollectionLiteralsBasedAnnotationResolution`), local typealiases
  (`-Xlocal-type-aliases`, or `-XXLanguage:+LocalTypeAliases`:
  `typealias` in a block or a local class, resolved where it is
  declared, with pre-release binaries, as `kotlinc` writes them), the
  constructor's visibility of a data class's `copy()`
  (`-Xconsistent-data-class-copy-visibility`, or
  `-XXLanguage:+DataClassCopyRespectsConstructorVisibility`), the errors
  of a `copy()` that exposes a non-public constructor
  (`-XXLanguage:+ErrorAboutDataClassCopyVisibilityChange`), the
  errors of useless type arguments
  (`-XXLanguage:+ForbidUselessTypeArgumentsIn26`: the KTLC-390 warnings
  are errors, and a typealias of an object written with type arguments
  as a value is the object, `val v by TObj<Int>`, as in `kotlinc`),
  the warning of escaping captured variables
  (`-XXLanguage:+ReportEscapingCapturedVariable` with `-Wextra`, and
  `-Xescaping-functions`: `ESCAPING_CAPTURED_VARIABLE` of a local `var`
  read in a lambda passed to `Thread`, `Executor.execute` and the like,
  which a write after the lambda is created, or in another lambda, may
  change while it runs; `kc` follows the code's structure, through ifs,
  whens, tries and loops, where `kotlinc` follows its control flow
  graph, so a write after a `return` or a `break` still counts) and the
  error for
  wrapped assignment targets
  (`-XXLanguage:+ForbidParenthesizedLhsInAssignments`): `(x) = v`,
  `l@ x = v`, `@A x = v` and `(x)++` report
  `WRAPPED_LHS_IN_ASSIGNMENT_ERROR` in place of the warning, and
  `(x) += v` is only `x.plusAssign(v)`, as in `kotlinc`. A `-XXLanguage` that sets a
  feature as it is by default changes nothing; one that turns on any
  other experimental feature, or turns off one that is on, fails the
  compile (`language feature X is not supported`), so the Gradle
  integration hands the module to `kotlinc`.

  Collection literals are checked and compiled as `kotlinc` 2.5 does:
  `[a, b]` calls the `operator fun of` of its expected type's class, in
  its companion object or companion block (a Java class's static `of`
  too), or the standard library's `listOf`, `setOf`, `arrayOf`,
  `intArrayOf` and the like, by its qualified name; without an expected
  type, or where `Unit` is expected (`return [1]` in a function that
  returns `Unit`), `listOf`. A literal passed to a generic or overloaded call takes
  its class from the parameter's type, or its type variable's bounds,
  after the other arguments, and makes a candidate it can't be passed to
  inapplicable; one in an `if`, `when`, elvis or `try` takes it from the
  other branches; one that ends a lambda passed to a generic call takes
  it from the call that call is an argument of,
  `select(run { [] }, setOf<Int>())`. As `kotlinc`'s postponed literals,
  those of an `if` or `when` passed to an overloaded call don't tell its
  candidates apart: `[1] + if (c) [2] else [3]` is ambiguous.
  `operator fun of` and its overloads are checked as `kotlinc` checks
  them. With
  `CollectionLiteralsBasedAnnotationResolution` alone, literals in
  annotation arguments are resolved by their expected type and others are
  `UNSUPPORTED_FEATURE`. Neither marks the classes pre-release. The checks
  differ from `kotlinc`'s in these shapes:
  - A branch of such an `if` or `when` with statements before its
    literal, `if (c) { val q = 1; [q] } else [3]` passed to overloads,
    is a `List` that no candidate takes (`NONE_APPLICABLE`), where
    `kotlinc` reports `OVERLOAD_RESOLUTION_AMBIGUITY`.
  - A callable reference in a literal for a type variable bounded by a
    fun interface isn't resolved by that bound.

  Companion blocks and companion extensions (`-Xcompanion-blocks`,
  `-Xcompanion-blocks-and-extensions`, or `-XXLanguage:+CompanionBlocks`
  and `+CompanionExtensions`) are checked as `kotlinc` 2.5 checks them:
  a block's members are statics of its class, and a companion extension
  is a static its receiver class's name calls, whose reference `C::f`
  takes no type arguments or `?` on `C` or its outer classes. `kc`
  compiles them as
  `kotlinc` does: static methods and fields of the class, an interface's
  fields in its `I$$PrivateFieldsN` classes, initialized in source order
  with the companion object's, and a companion extension a static of its
  file facade without a receiver parameter, with their metadata, which it
  reads from libraries too. It marks the classes of a program that turns
  on companion extensions pre-release, as `kotlinc` 2.5 does (companion
  blocks alone no longer do), and reports `PRE_RELEASE_CLASS` where a
  program that doesn't turn on a feature that does, companion extensions or
  rich errors, names such a class of the class path as a type, an
  annotation, a class literal, a reference or a constructor call (not as
  the qualifier of a member, where `kotlinc` reports it too). Without the
  flags, `kc` reports them as `kotlinc` 2.5 does: `UNSUPPORTED_FEATURE` on
  a block's `companion` and on the uses of its members, which are still
  declared, also those of a library's class, whose companion object's
  member of the name comes first, and a companion extension is left out
  of resolution. The checks differ
  from `kotlinc`'s in this shape: a companion block member's modifiers
  `abstract`, `open` and `override` aren't reported.

  Strict equality (`-XXLanguage:+StrictEquals`) is checked and compiled
  as `kotlinc` 2.5 does: `@EqualityBound(X::class)` on the parameter of
  an `equals` override bounds the values it can equal, an override
  without it inherits the bounds of those it overrides, and a data or
  value class's generated `equals` is bounded by its class. The body of
  such an `equals` sees its parameter as an `X`, `a == b` and
  `a.equals(b)` being true smart cast `b` to the bound of `a`'s type,
  comparisons outside the bounds are warned of
  (`EQUALITY_NOT_APPLICABLE_BY_EQUALITY_BOUNDS`,
  `EQUALITY_SUSPICIOUS_BY_EQUALITY_BOUNDS`), and the bounds' errors at
  the declaration and between overrides are reported. The `equals`
  starts with `kotlinc`'s checks, true for `this === other` and false
  for an argument that isn't an `X`, and the bound goes in the
  parameter's metadata, which `kc` reads from libraries too. `kotlinc`
  2.5 allows the feature only in its own tests: it rejects
  `-XXLanguage:+StrictEquals` on the command line, which `kc` accepts.
  StrictEqualsForStructuralClasses, which bounds data and value classes'
  `equals` without the annotation, isn't supported.

  Full value classes (`-XXLanguage:+FullValueClasses`) are checked and
  compiled as `kotlinc` 2.5 does: a `value class` without `@JvmInline`
  (and not `inline`) has any number of `val` properties in its primary
  constructor, may be `abstract` or `sealed` (and extended by value
  classes or ordinary ones, but extends only those), and `value object`
  declares a value singleton. Neither is inlined: each compiles to an
  ordinary class whose generated `equals`, `hashCode` and `toString`,
  when it is final, compare and print its constructor's properties, as
  a data class's do (without the `this === other` shortcut, and without
  `componentN` or `copy`), and whose constructor stores its properties
  before the superclass's runs, as `kotlinc`'s does. `==` of references
  calls `Intrinsics.areEqual`, as `kotlinc`'s does, so that a value's
  `equals` decides. The short destructuring form in parentheses,
  `val (x, y) = p`, reads a full value class's properties by name. The
  classes are marked value classes in their metadata, without an
  underlying property, which `kc` reads from libraries, and pre-release.
  The declaration checks are `kotlinc`'s (`VALUE_CLASS_OPEN`,
  `VALUE_CLASS_CANNOT_EXTEND_IDENTITY_CLASSES`,
  `ABSTRACT_VALUE_CLASS_CONSTRUCTOR_PROPERTY_PARAMETER`,
  `VALUE_CLASS_EMPTY_CONSTRUCTOR`, recursion through other value
  classes, and the rest), `===` on one is `FORBIDDEN_IDENTITY_EQUALS`,
  and a final one may be a `@JvmRecord`. Without the flag, `kc` reports
  `UNSUPPORTED_FEATURE` on a value class of more than one property, as
  `kotlinc` does. The checks differ from `kotlinc`'s in this shape:
  - `-XXLanguage:-ForbidValueClassRecursionViaTypeParameters` can't be
    turned off, so a full value class recursive through its type
    parameters' bounds stays an error.

  Rich errors (`-XXLanguage:+RichErrors`; `kotlinc` 2.5 marks the
  feature test-only, has no `-X` flag for it, and takes the
  `-XXLanguage` only with `-Dkotlinc.test.allow.testonly.language.features=true`)
  are checked as `kotlinc` 2.5 checks them: `error class` and
  `error object` extend `kotlin.RichError`, union types `T | E1 | E2`
  (with `kotlin.NonError`) resolve, flatten and subtype as kotlinc's,
  and `|.` calls a member of a union's non-error type. Like `kotlinc`'s
  conformance tests, a program must declare `kotlin.RichError` itself
  (`-Xallow-kotlin-package`), as the standard library doesn't yet. An
  error class or object compiles as a class that extends it, marked
  pre-release. `kotlinc`'s JVM backend fails on a union type in a
  declaration's signature (it can't write it in metadata), and `kc`
  rejects one too, with an error of its own if there are no others.
  Without the flag, `kc` reports `UNSUPPORTED_FEATURE` where `kotlinc`
  does: on the `error` modifier, a union type and `|.`. The checks differ
  from `kotlinc`'s in these shapes:
  - `UNSAFE_CALL` and the related errors on a union-typed receiver have
    the messages of a nullable receiver, not `kotlinc`'s union wording.
  - A misplaced `error` in an expression (`val x = error object {}`)
    reports only the syntax error, without `kotlinc`'s
    `UNRESOLVED_REFERENCE` (`errorModifierApplicability`).

  Multiplatform compilation (`-Xmulti-platform`, `-Xfragments`,
  `-Xfragment-sources`, `-Xfragment-refines`, `-Xcommon-sources`,
  `-Xexpect-actual-classes` and `-XXlenient-mode`) compiles a module's fragments together for the JVM,
  matches expect declarations with actual ones by kind, name and shape,
  and checks each common fragment's files again on their own, against
  its expect declarations, as K2 does. An error that only the whole
  module's view finds in a common file (where common code resolves
  against the actual declarations) is reported only if the module has
  no other error, as code generation can't go on past it. The
  `ACTUAL_TYPE_ALIAS_*` checks on an actual typealias's right side are
  K2's. `-Xseparate-kmp-compilation` reports, as K2's platform
  compilation in that scheme does, `MISSING_DEPENDENCY_SUPERCLASS` on a
  declaration's receiver, parameter and result types whose supertypes
  the class path lacks. An `@OptionalExpectation`
  annotation class without an actual one is written, as `kotlinc` writes
  it, in the module's `.kotlin_module` file, from which other modules'
  common code, compiled by either compiler, resolves it. It differs from `kotlinc`'s in
  these shapes (the conformance tests' gaps are listed in
  `bench/results/`):
  - `ACTUAL_ANNOTATIONS_NOT_MATCH_EXPECT` compares the arguments of an
    annotation on a Java source class that an actual typealias expands
    to only where they are integral, `Boolean`, `Char` or `String`
    constants, or arrays of them, not floating-point numbers, enum
    entries, class literals or annotations.
  - An actual property or class `@Deprecated(level = HIDDEN)` hides the
    expect one from common code too; an actual function doesn't
    (`deprecatedAnnotationOnlyOnActual_useInCommon`).
  - The experimental features `ExpectRefinement` and
    `DirectJavaActualization` can't be turned on.

  Context-sensitive resolution differs from `kotlinc`'s in one shape
  (the conformance tests' gaps are listed in `bench/results/`): in an
  `if` or a `when` without an expected type, a name resolves by the
  types of the branches before its own, `Right` of
  `if (b) MySealed.Left else Right`, but not by those after it.

  Explicit context arguments are evaluated in the order written, except
  that in a call of an inline function of the program being compiled
  they are evaluated before all the value arguments, and in any call
  before the values of a vararg written ahead of them; `kotlinc`
  evaluates them in the order written.
- Local `external` functions inside an interface's members when the
  interface's methods are JVM default methods (`-jvm-default=enable`,
  the default, or `no-compatibility`), which are reported as unsupported: kotlinc writes
  them as native interface methods, which the JVM refuses to load.
- Several labels on a `for` loop, `l1@ l2@ for (...)`: `kotlinc`'s
  frontend doesn't report them, as it does on other loops and
  expressions (`MULTIPLE_LABELS_ARE_FORBIDDEN`), but its JVM backend
  fails on them. `kc` reports an error of its own, where the module has
  no other errors.
- Opt-in requirements (`@RequiresOptIn`, `@SubclassOptInRequired`) and
  `@Deprecated` are checked, the class path's read from its class files
  and metadata. Markers and deprecations with level `WARNING` (Java's
  `@Deprecated` and a Java source's javadoc `@deprecated` among them)
  give the warnings `OPT_IN_USAGE` and `DEPRECATION`. `@DeprecatedSinceKotlin`'s
  versions are judged against the API version, `-api-version` (2.2 to
  2.5, as `kotlinc` 2.5 takes), and a class path's declarations of a
  later `@SinceKotlin` version are hidden, as K2's
  `FutureApiDeprecationInfo`: calls and properties are unresolved, types,
  typealiases and the constructors of such classes are `API_NOT_AVAILABLE`,
  and those of `@WasExperimental` are kept. The program's own
  `@SinceKotlin` hides only its functions, and its objects and companion
  objects used as values, which give way to another value of their name
  as those deprecated with level `HIDDEN` do (KT-82555), not its classes
  otherwise, properties or typealiases. A class path's typealias opts in to nothing, as the
  `@OptIn` it may have had in its source isn't in its class files: the
  markers of what it expands to are required of its uses.
- A class of the program with the name of a class of the class path
  takes its place in the class path's signatures and supertypes, as in
  K2. A class of the program's Java sources doesn't: the class path's
  signatures still name the class path's class of its name.
- A captured `var` is smart cast as in K2: not where a lambda or local
  function that may run later assigns it, nor where the outermost lambda
  entered since its declaration holds an assignment that isn't checked
  yet or assigns another type, nor where an assignment that may run
  while the lambda does, in a loop around it among them, does; `x++` and
  `x--` aren't assignments there. A lambda that may run more than once
  is a loop: it drops the smart casts of the vars it assigns with `=` at
  its start. Where such a lambda drops a smart cast, as in the arguments
  after one that a call's lambda assigns (`foo(x.length, run { x = ""
  }, x.length)`), or after a lambda that may run later, the cast is
  unstable, as in K2: a use that needs it is `SMARTCAST_IMPOSSIBLE`, not
  an error of the declared type. So is a smart cast made in those later
  arguments, `y` of `bar(Z.of({ y = null }), y!!, y)`, even of a lambda
  run in place: K2 analyzes it with the outer call. After the call, the
  var has its declared type, unless a lambda argument that may run later
  assigns it, whose cast stays unstable (`z` of `run3({ z = null }, {});
  z.plus(1)`). A lambda that is itself an argument is
  analyzed after the call's other arguments, as in K2, so what it
  assigns leaves the smart casts of the arguments after it as they are
  (`foo(x.length, { x = "" }, x.length)`), but not those of the lambdas
  after it, which may run before it. A smart cast made in a lambda or
  local function, of a var of the code around it that the code after it
  assigns, or of a property of such a var, is unstable too (`s as
  String; s.length` in `invokeLater { }` before `s = null`).
- Two classes of one name on the class path, from different modules,
  are one class, the first, as in K2. A type in the other module's class
  files with another number of type arguments is a type of neither, so
  `A<Int>` isn't the first module's `A`. kc reads those type arguments only
  from Kotlin metadata, not from Java generic signatures: a Java class's
  method that names the other class keeps the first class.
- Java modules (JPMS) are as `kotlinc`'s command line sets them up: a
  `module-info.java` among the Java sources (given as a file, or at the
  root of an `-Xjava-source-roots` directory) makes the compile a named
  module, whose class path is its module path too; `-Xmodule-path` and
  `-Xadd-modules` (`ALL-MODULE-PATH` too) add modules to the unnamed
  module's graph. A named module sees the JDK's modules it reads only,
  and a use of a class, or of a function or property of one or of a
  file facade, that the code's module may not use is
  `JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE`,
  `JAVA_MODULE_DOES_NOT_DEPEND_ON_MODULE` or
  `JAVA_MODULE_DOES_NOT_READ_UNNAMED_MODULE`, as in K2. A module the
  graph needs that isn't found, and a named module that doesn't read
  `kotlin.stdlib`, are errors, as `kotlinc`'s. In part: the unnamed
  module sees all of the JDK's modules, where `kotlinc` sees those of
  the default root modules' graph (the JDK's modules that export a
  package, and those they read), the program's own output directory on
  the class path isn't part of its named module, and `kotlinc`'s warning
  of a module path entry whose module's name an earlier one has isn't
  reported (the earlier one is the module).
- Builder inference follows the rules of K2's PCLA: a builder's lambda
  is checked once, with the builder's variables unfixed, on the
  constraint system that the builder's call shares with the calls in
  the lambda and with the builders around and in it. A call that
  mentions the variables is postponed as K2's is, a variable is fixed on
  demand, for a member or a bound callable reference (`v::member`) of a
  value of its type or a type written without its arguments in an `is`
  or `as`, only from the proper constraints it
  has at that statement, but not for a destructuring declaration, whose
  `componentN` calls on a value of its type are
  `COMPONENT_FUNCTION_MISSING` while it isn't fixed (KT-71772), and the
  errors of this check are the lambda's:
  a member of a value whose variable can't be fixed yet is unresolved,
  whatever the statements after it infer, and doesn't keep the
  variables from being inferred. The inferred types are then written
  into the lambda's tree. What differs
  from K2:
  - A call that fails K2's shared constraint system, a generic
    extension called on an unresolved receiver with a lambda or the
    lambda's `this` (`Unresolved().apply { }`), fails the calls after
    it as K2 does, but leaves the builder's variables uninferred even
    where a call before it gave them a type, and words the errors of
    the members of a value whose type wasn't inferred differently.
    A call on the lambda's receiver of an extension that doesn't take
    it, `this.f()` for `fun Number.f()` in `buildList { }`, fails the
    system as K2's does (KT-87881), leaving the builder's variables
    inferred: kc reports the receiver, then the arguments of the
    synthetic calls after it, the operands of an equality with an `if`
    or a `when` and the branches of an `if`, a `when` or a `try` used as
    a value or ending the lambda, with `SMARTCAST_TO_TYPE_VARIABLE` on a
    variable compared with one. Only these three tests' cases and
    `try` were checked against K2.
  - A variable that is a component of a smart cast's intersection,
    `OTv & A` after `x is A` or an assignment, is fixed for a member as
    K2 fixes it, but where nothing bounds it yet K2 reports that the
    receiver's type hasn't been inferred, and kc reports nothing there.
    kc fixes one for `++x[i]` and `x[i]++` too, which K2 doesn't
    (KT-71778).
  - A call whose constraints contradict the others' in a builder's
    lambda, `baz(a, 1)` after `baz(a, w)` fixed the builder's variable
    to `T`, is that call's error, as in K2, and the builder's variables
    are inferred without it; kc reports it at the call's receiver and
    the argument that tied its variable, where K2 reports the argument
    that doesn't fit (`1`). In nested builders, whose one system K2
    fixes in an order kc doesn't follow, it still fails the calls after
    it. A call of a Java generic method between the variables of two
    nested builders, `select(get(), Test.foo(this@outer.getInv()))`, is
    accepted where K2 reports its argument.
  - The positions of K2's "cannot infer" on a parameter or a type
    argument (`CANNOT_INFER_PARAMETER_TYPE`) in a lambda with errors
    are kc's own. Of a lambda that a builder's lambda returns before its
    end, `if (b) return@build { arg -> arg.length }`, only the errors of
    a parameter nothing infers whose member the lambda ends with were
    checked against K2.
  - An extension called on the lambda's receiver whose receiver type
    contradicts the builder's variable's equality constraint,
    `consumeBuildeeReceiver()` of a `Buildee<TargetType>` after
    `setTypeVariable(DifferentType())`, is reported at the call as a
    wrong receiver, with one `ARGUMENT_TYPE_MISMATCH` where K2 reports
    it twice, and the builder's call is inferred with the receiver's
    type, `TargetType`, as in K2 (KT-59426); the lambda's own tree keeps
    the type the other calls gave it.
  - A builder's variable whose only bound is a top-level `Any?`, as of
    `consumeNullableAny(getTypeVariable())`, is inferred as `Any?`, as
    in K2, but not where the builder is smart cast, after
    `this as DerivedBuildee<*>` (KT-55281). There K2 still counts the
    bound of a local that the value was assigned to first,
    `val x = getTypeVariable()`, and kc doesn't.
  - A `var x: Any?` assigned a value of a builder's variable's type is
    smart cast to it as an argument of an overloaded function, where K2
    chooses by the declared type: `x = get(); println(x)` is ambiguous.
  - A collection literal whose expected type is a builder's variable,
    `getOrPut(k) { [] }`, is postponed as in K2 and takes its class from
    the builder's other constraints. A smart cast of a builder's value,
    `x as B` of `x = get()`, makes it the intersection of the builder's
    variable and `B`, as in K2, without constraining the variable.
  - A fork of the constraint system over a builder's variables waits
    for its lambda's constraints. A call's variable that captures an
    `out` projection of a builder's variable is reported as uninferred,
    and its argument as a mismatch, as K2 reports them, but kc infers
    its other captures of builders' variables, which K2 may not.
  - An `if` or `when` whose branches mention a builder's variable joins
    them into its inference. A branch's generic call that only the
    builder's variable, not yet bounded, gives a type to, as
    `removeLast()` before `add(42)` in the other branch, takes the
    other branches' join as its bound, as K2's fixation of the join's
    variable first does; K2's own order of fixation isn't modeled
    otherwise, but for KT-58232: a builder call returned by the
    one-branch `when` a lambda ends with can't infer its variables,
    which are `Nothing`.
  - A builder's lambda that casts its receiver to a star-projected
    subtype, `this as DerivedBuildee<*>`, infers the variable as
    `Unit`, where K2 infers a captured type.
  - The right side of an elvis gives the call on its left its
    variables before that call's lambda is analyzed, as K2's `K` of
    `elvis(x: K?, y: K)` does, where the elvis's type is inferred from
    it alone: `val x = find { it.length } ?: ""`, an inferred body, a
    receiver, a statement or an argument for a type that the call
    infers, `listOf(find { it.length } ?: "")`. Not in a builder's
    lambda where the right side has a lambda, an `if`, a `when` or a
    `try`, or is a call on a literal, `1 to 2`. An elvis whose two sides
    are both generic calls that only the outer call's parameter infers
    isn't inferred where that call has overloads, as `yieldAll` and
    `buildList`'s `addAll` in `addAll(nul() ?: emptyList())`. On the
    right of `==`, or in `"" + x`, `kc` compiles it, where K2 expects an
    `Any?` and rejects it.
  - A builder's variable read on the left of an elvis that is an
    `Any?` argument, `consume(get() ?: 1)`, is inferred from the right
    side, `Int?`, where K2 infers `Any?`.
  - A call with two lambdas whose first returns a builder's call,
    `b(first = { buildList { add("") } }, second = { it.myExt() })`,
    infers the builder's variable before it checks the second lambda,
    where K2 analyzes the second with the variable open. An extension
    called on the second lambda's parameter that doesn't take it is
    reported as in K2, a wrong receiver and the receiver's argument
    type mismatch (`pcla/multiLambdaRestriction.kt`), but on another
    value of the variable's type, as a local initialized with the
    parameter, only as a wrong receiver.
  - In the lambda of `b { }` for a `b(lambda: R.(List<R>) -> Unit)`,
    whose `R` kc fixes to the error type before it checks the lambda,
    `this()` calls the one `invoke` operator in scope whose receiver
    isn't a type parameter, as K2, whose receiver is `R`'s type
    variable, which `operator fun <T> T.invoke()` can't take: the
    standard library's `DeepRecursiveFunction<T, R>.invoke(value: T)`,
    without its argument (`NO_VALUE_FOR_PARAMETER`,
    `pcla/stubTypes/stubTypeReceiverRestriction.kt`). With arguments,
    or among several such operators, kc calls none.

## Without the standard library

Without `kotlin-stdlib` on the class path, only these of it are
available, built in: `println`, `print`, the array factories
(`arrayOf`, `emptyArray`, `arrayOfNulls`), `Char(code)`,
`String(chars)`, the `Char` functions that are `java.lang.Character`
methods, and `require`, `check`, `requireNotNull`, `checkNotNull`,
`error` and `TODO` (which throws an `UnsupportedOperationException`).
A library with the standard library's `kotlin.StandardKt` but not its
`kotlin.PreconditionsKt` (as `kotlinc`'s minimal one for its tests) is
taken for a standard library without them: there only `TODO` is built
in. Collection factories and types
(`listOf`, `mutableListOf`, `MutableList`), `map[key] = value`,
`toTypedArray()` and `String.trim()` need the standard library. Use the
Java classes directly for the rest. Also:

- Unsigned literals (`1u`) are an error, as with `kotlinc`
  (`UNSIGNED_LITERAL_WITHOUT_DECLARATIONS_ON_CLASSPATH`): the unsigned
  types are the standard library's.

- Ranges work only in `for` loops and `in` checks; they aren't values
  (`val r = 1..10` needs `IntRange`). With a library that has the range
  classes but not the `until` extension (`kotlinc`'s minimal test
  library), `a..<b` as a value is `a..(b - 1)`, which differs for a `b`
  of `MIN_VALUE`.
- `X::class` isn't a `KClass`; `X::class.java` works.
- Suspend functions and coroutines aren't available.
- Programs that use function types need the interfaces `kc` writes to
  `kc/jvm/functions/` in the output directory.
- A `var` that lambdas, objects or local functions capture is kept in a
  one-element array of its type, not a `kotlin.jvm.internal.Ref`.

## Inlining

- A library's inline function whose body has an `invokedynamic` call
  other than `StringConcatFactory`'s, such as an indy lambda's
  (`LambdaMetafactory`) that refers to a private method of the library's
  class, can't be inlined. A call of one with reified type parameters,
  or of an inline-only one, is reported; another is called as a
  function instead, and its lambdas can't return from the caller.
  `kotlinc` 2.x never writes such a call in an inline function: it
  compiles a lambda there to a class, even with `-Xlambdas=indy`, and
  `kc` copies that class as it inlines. Only libraries built by older
  `kotlinc` versions with `-Xlambdas=indy` or `-Xsam-conversions=indy`,
  or by other compilers, have them.
- An inline function of a class file built for a higher JVM target
  than `-jvm-target` (default 1.8), such as one `kotlinc` compiled for
  JVM 9 and later with `StringConcatFactory` string templates, is an
  error, as with `kotlinc` (`INLINE_FROM_HIGHER_PLATFORM`).
- The program's inline function inlines the lambdas of a parameter that
  its body only invokes, as `c(x)` or `c.invoke(x)`, or passes on to
  another inline function, an operator too (`a + c`), or, for a
  crossinline parameter, only invokes
  or passes on in the lambdas and object expressions of its body, which
  each copy then copies the lambda into, as `kotlinc` does. A lambda for
  a crossinline parameter that a local function or class uses, that is
  passed on to an operator, that a
  nested suspend, composable, `@JvmSerializableLambda` or reflected
  lambda or an object expression with classes of its own invokes, or
  that uses the `this` of a value class, is a function object, where
  `kotlinc` copies the lambda into theirs too, and so is a callable
  reference (`f(::bar)`) for such a parameter. A suspend call in a
  lambda for a parameter that isn't crossinline is inlined with it, and
  would be reported as not supported if `kc` didn't inline the lambda;
  no code is known to need that.
- A `return`, `break` or `continue` out of a lambda that a library's
  inline function calls in a `try` with a `finally` isn't compiled if
  the `finally` block never completes normally (it ends in a `throw`, or
  leaves the function or a loop), as its class file has no end for the
  copy that `kotlinc` makes before the jump, or if the class file lacks
  the markers around the block, as those of libraries that older versions
  of `kc` built do: neither the jump nor passing such a parameter on as
  an inline one. Build the library again for the latter.
- Open and interface inline members, which `kotlinc` accepts with
  `@Suppress("DECLARATION_CANT_BE_INLINED")`, are inlined from the
  declaration a call resolves to, as with `kotlinc`, and stay virtual
  methods. Their overrides are `ACCIDENTAL_OVERRIDE` errors, as
  `kotlinc`'s JVM back end reports them. Calls of `abstract inline`
  members, which `kotlinc`'s back end fails to inline, are reported as
  not supported, and so are calls of a library interface's inline member
  compiled without JVM default methods (`-jvm-default=disable`), whose
  body is only in `DefaultImpls`.

## kotlinx.serialization (`-serialization`)

Not supported: properties of composable function types. `kc` reports
some classes as not supported that kotlinc 2.5.0 fails on too, with an
internal error of its backend: local classes that capture values (the
enclosing code's locals or `this`), local classes in generic functions
or in the functions of generic classes, even where their serializers
aren't used, subclasses of a superclass from
another module annotated `@Serializable` but compiled without the
plugin, which gave it no `write$Self`, and the properties of a file whose
`@UseSerializers` names a serializer of a type parameter
(`KSerializer<T>`), or one whose constructor takes the serializers of
fewer type arguments than the property's type has. Properties
can be of the primitive types, `String`, `Unit`, enums, `@Serializable`
classes (generic and local ones too), objects and value classes (generic
ones too), `UInt`, `ULong`,
`UShort`, `UByte`, `Duration`, `Instant`, `Uuid`, interfaces
(polymorphically), the JDK's and the standard library's too
(`Runnable`, `CharSequence`, `Comparable<T>`, and `MutableCollection`
and `MutableMap.MutableEntry`, which have no serializers of their own),
generic ones, whose type arguments' serializers kotlinc's plugin checks
but doesn't use, and function types, suspend ones too, as their
`FunctionN` interfaces, whose parameters' and results' serializers it
doesn't check, the class's type parameters, the primitive and
unsigned arrays, and `Array`, `List`, `Set`, `Map`, `HashSet`,
`HashMap`, `Pair` and `Triple` of these, each nullable too; of types
`@Contextual` or `@Polymorphic` mark, on the property or its type, and of
those a file's `@UseSerializers` and `@UseContextualSerialization`
name, `Any` too, which is also the `Any?` of star projections
(`Array<*>`, `List<*>`). A serializer that `@Serializable(with = ...)`
or `@UseSerializers` names can be generic, as Arrow's `OptionSerializer`:
the plugin's code passes its primary constructor the serializers of the
type's arguments, or, if it takes none, makes one with the type
arguments that make it a serializer of the type. As kotlinc's plugin, `kc` reports a property of
type `Any` or a star projection that has no serializer, or of a class
that isn't serializable, the JDK's (`java.util.Date`) too, without
`@UseSerializers` or `@Contextual`, at the type or type argument
(`SERIALIZER_NOT_FOUND`), a property's serializer whose primary
constructor takes neither no parameters nor a serializer of each of the
type's arguments (`CUSTOM_SERIALIZER_PARAM_ILLEGAL_COUNT`,
`CUSTOM_SERIALIZER_PARAM_ILLEGAL_TYPE`), an inner class
(`INNER_CLASSES_NOT_SUPPORTED`), `@Serializable` on an interface that isn't
sealed, which is polymorphic without it
(`SERIALIZABLE_ANNOTATION_IGNORED`) and on a class in an object
expression (`ANONYMOUS_OBJECTS_NOT_SUPPORTED`), a `@Serializable`
companion object of a `@Serializable` class
(`COMPANION_OBJECT_IS_SERIALIZABLE_INSIDE_SERIALIZABLE_CLASS`), and
`@MetaSerializable` on a nested annotation class
(`META_SERIALIZABLE_NOT_APPLICABLE`). As kotlinc's plugin's backend, `kc`
takes an annotation for `@Serializable` only if its class is annotated
`@MetaSerializable` itself, not through another annotation.

Without `-serialization`, only classes annotated `@Serializable(with =
S::class)`, generic ones too, get their `serializer()`. kotlinc without
its plugin gives no class one, so `kc` leaves the others without it too.

## Parcelize (`-parcelize`)

A class that kotlinc reports an error for, or fails to compile, is left
to kotlinc: one with a property of a type that the plugin can only write
with `writeValue` and that isn't annotated `@RawValue`, such as a value
class that isn't `Parcelable` or `Serializable`, or of a type parameter
whose bound is a collection; a `@TypeParceler` or `@WriteWith` whose
`Parceler` isn't an object or doesn't fit the type, or two
`@TypeParceler`s for one type; a `Parceler` companion object of another
type than the class's; a `@DataClass` type whose data class's
constructor or properties the class can't see, or whose data class, or
one in it, is another module's, such as `Pair`, for which kotlinc's
plugin finds no properties and crashes.

## Compose (`-compose`)

Lambdas converted to fun interfaces with composable methods are, as
`kotlinc`'s plugin compiles them, objects whose composable overrides of
the method have their bodies, wherever they are: `val l: Labeler = {
... }`, a function's result, an argument of a generic function, and with
destructured parameters too. Names and `super` in their bodies are the
code around's, as in the lambdas, not the objects', and the type
arguments that they give their interfaces are inferred, as `P { 1 }` is
a `P<Int>` of a `fun interface P<T>`. A lambda that declares a
parameter's type a supertype of the method's, as `{ x: Any -> ... }`,
overrides the method with one that takes the declared type, and a
bridge.

References to composables convert to fun interfaces with composable
methods only as arguments, as `take(::Label)` for a `fun take(l:
Labeler)`, which `kc` compiles as `kotlinc`'s plugin does, to the
remembered reference wrapped in an object of the interface. Elsewhere a
reference is a `KComposableFunctionN`, as with `kotlinc`, which such an
interface, a function type that isn't composable, or a `KFunctionN`
mismatches (`val l: Labeler = ::Label`), as do the function types that
aren't composable that generic functions infer, as `val l: List<(Int) ->
Unit> = listOf(::Item)` does; of overloads that take a function type
that isn't composable and one that is, it chooses the one that is.

Not supported, as `kotlinc`'s plugin fails to compile them or compiles
them to code that leaves groups open or fails at run time:

- composable lambdas with more than 9 parameters;
- `key` with only spread arrays of keys, as a named `keys = ks` is (with
  other keys, the spread arrays are left out and not evaluated, as with
  `kotlinc`);
- `key` whose block is a variable or a reference, as `key(id, block =
  content)`: `kotlinc`'s plugin takes only a lambda, the trailing one or
  `block = { ... }`;
- non-local `break` and `continue` out of the lambdas of inline
  composables;
- returns out of the lambdas of inline composables to the lambda of an
  inline function that isn't composable, as `forEach`'s, to the lambda
  of `key`, or to an inlined composable lambda that returns a value;
- classes that implement composable function types, which `kotlinc`'s
  plugin compiles without the `invoke` that takes the Composer and the
  change flags, so that composable code that calls one fails with an
  `AbstractMethodError`;
- lambdas converted to fun interfaces with composable methods whose
  type arguments, inferred from them, other arguments give otherwise, as
  `both({ 1 }, { "" })` does for a `fun <T> both(x: P<T>, y: P<T>)`:
  `kotlinc` infers a common supertype, whose projections its plugin fails
  on.

As with `kotlinc`'s plugin, suspend composables, suspend composable
function types, `is` checks of composable function types (whose type
arguments are erased), composable `var`s, composable properties with
backing fields, references to composable properties and `key` without
keys are errors, and so are composable calls in a `try` block (those in
`catch` and `finally` blocks compile). Casts to composable function
types check the arity of their JVM types, with the Composer and the
change flags.
A composable annotated `@JvmOverloads` gets no overloads, as with
`kotlinc`.

Without `-compose`, calls of libraries' composables aren't supported:
`kotlinc` compiles them, without its plugin, to calls of methods that
don't exist, without the Composer and the change flags, which fail with
a `NoSuchMethodError`.

## Metro (`-metro`)

`kc` implements Metro 1.6.0's dependency graphs: `@DependencyGraph` and its factory, an interface or an abstract class, with `@Provides` and `@Includes` parameters; `@Inject` constructors and objects, `@Provides`, including extensions, `@Binds`, qualifiers and `@SingleIn` scopes; requests as `() -> T`, `Provider<T>` and `Lazy<T>`, and of a `MembersInjector<T>`; accessors annotated `@OptionalBinding`, whose default bodies apply where the graph has no binding; set and map multibindings, including `@ElementsIntoSet`, `@Multibinds` and wrapped map values; `@BindingContainer`; assisted injection; member injection, also into classes of the class path, whose injected fields and methods it reads from their class files, and of members that request their own class as `Lazy` or `Provider`; `@ContributesTo`, `@ContributesBinding`, `@ContributesIntoSet` and `@ContributesIntoMap` with `replaces` and `excludes`, from this module or the class path, and `@Origin`, whose class is replaced and excluded with its origin; `@GraphExtension`s with their factories, which also call their parents' unscoped `@Provides` functions whose dependencies only they provide; `CloseableGraph`s, with their `@OnGraphInit` and `@OnGraphClose` functions and extensions that close with them; graph members that are extensions; calls of `createGraph` and `createGraphFactory`, also those whose type argument Kotlin infers, as from a parameter's type; and `createDynamicGraph` and `createDynamicGraphFactory`, for each graph and set of binding containers writing a graph class, as Metro does, whose containers' bindings replace the graph's. Where Metro rejects a graph, `kc` reports Metro's error.

Graphs, graph extensions and contributed interfaces may have generic supertypes, whose accessors, inject functions and extension factories `kc` reads with the supertype's type arguments, and so may assisted factories, classes with injected members and `@Includes` binding containers. As in Metro, `@Provides` and `@Binds` declared in a generic supertype of a graph bind nothing, so requests of their types are `[Metro/MissingBinding]`s.

The options `interop-include-javax-annotations`, `interop-include-jakarta-annotations`, `interop-include-dagger-annotations` (with `enable-dagger-runtime-interop`), `interop-include-anvil-annotations` and `interop-include-guice-annotations` make the annotations and types that they name in Metro play their Metro roles: javax and Jakarta `@Inject`, `@Qualifier`, `@Scope` and `Provider`; and Dagger's `@Component` and `@Subcomponent` with their factories, `@Module` with `includes`, `@Provides`, `@Binds`, `@BindsInstance`, `dagger.Lazy`, assisted injection, multibindings, `@MapKey` and `@BindsOptionalOf`, whose `java.util.Optional` is empty where the graph has no binding; and Anvil's `@ContributesTo`, `@ContributesBinding` with `boundType` and `rank`, `@ContributesMultibinding`, into a map where the class has a map key, `@MergeComponent` with `exclude`, `@MergeSubcomponent`, and `@ContributesSubcomponent` with its factory, `modules` and `exclude`, which, as in Metro, is a graph extension of its scope whose `parentScope` nothing reads: a parent graph exposes it through an accessor, as of a contributed interface. As in Metro, `interop-include-anvil-annotations` includes Dagger's annotations, and with it or `enable-dagger-anvil-interop` a contribution's `rank` is its `priority`, where it has none; Anvil's deprecated `priority`, an enum, and its `@MergeModules` and `@MergeInterfaces`, which Metro doesn't read, change nothing; and Guice's `@Inject`, `@Provides`, `Provider`, `@BindingAnnotation` qualifiers, `@ScopeAnnotation` scopes, `@AssistedInject` and `@Assisted`, whose classes, as in Metro, Metro's `@AssistedFactory` creates, `@MapKey`, and `@ProvidesIntoSet` and `@ProvidesIntoMap`, which, as in Metro, also need a `@Provides`, with Jakarta's annotations; `interop-include-kotlin-inject-annotations` kotlin-inject's `@Component`, a graph, `@Inject`, `@Provides`, `@Assisted`, `@AssistedFactory`, `@IntoSet`, `@IntoMap`, `@Qualifier` and `@Scope`; and `interop-include-kotlin-inject-anvil-annotations` kotlin-inject-anvil's `@ContributesTo`, `@ContributesBinding`, which with `multibinding = true` contributes into a set, as in Metro, even with a map key, `@MergeComponent`, a graph, `@ContributesSubcomponent`, a graph extension, with its factory, and its `@Origin`, with kotlin-inject's annotations. With it or `enable-guice-runtime-interop`, as in Metro, a class that implements Guice's `Module`, as an `AbstractModule`, is a binding container. So do the `custom-*` options, which name annotations and types by class ID (`pkg/Outer.Inner`), separated by colons, for every role. With `enable-derived-bindings`, `@Provides` and `@Binds` functions with type parameters, and classes with type parameters annotated `@ContributesBinding`, bind each type they return that a request matches, before injected classes do; where several match, the most specific does, else `kc` reports Metro's `[Metro/AmbiguousDerivedBinding]`; without it, `kc` reports their type parameters, as Metro does. As in Metro, such functions can't also be `@IntoSet`, `@ElementsIntoSet` or `@IntoMap`, nor can classes with type parameters be `@ContributesIntoSet` or `@ContributesIntoMap`: Metro derives no multibindings, and `kc` reports Metro's errors for them. As in Metro, a parameter of an injected constructor or a `@Provides` function with a default value is an optional dependency, whose default applies where the graph has no binding; with `optional-binding-behavior=REQUIRE_OPTIONAL_BINDING` only if it is also annotated `@OptionalBinding`, and with `DISABLED` never, also of the class path. `kc` reports Metro's errors for a parameter annotated `@OptionalBinding` without a default value, or with `DISABLED`, but not Metro's warning that the annotation is redundant by default. With `DISABLED`, as in Metro, the factories that `generate-factories` writes copy only assisted parameters' default values, and they keep `@OptionalBinding`, which Metro reads in other modules with `REQUIRE_OPTIONAL_BINDING`. As in Metro's command line, the option's old value `REQUIRE_OPTIONAL_DEPENDENCY` is an error. With `generate-assisted-factories`, as in Metro, a class with an assisted-injected constructor and no nested class named `Factory` gets a nested `@AssistedFactory fun interface Factory`, whose `create` takes the assisted parameters, with their `@Assisted` annotations and default values, and which the program can name; where it has default values, which Kotlin's source can't give a `fun interface`'s function, it is an `interface`, and a lambda can't implement it. Generic classes get none. With `enable-kclass-to-class-interop`, as in Metro, a map multibinding keyed by `java.lang.Class`, as by Dagger's `@ClassKey`, is keyed by `KClass`, and a request of a map keyed by `Class`, directly, wrapped or with wrapped values, gets it with its keys converted (`mapKeys { it.key.java }`). With `generate-contribution-providers`, as in Metro, a class contributed with `@ContributesBinding`, `@ContributesIntoSet` or `@ContributesIntoMap`, without `@ExposeImplBinding`, that isn't an `@AssistedFactory`, generic or local, and whose injected constructor isn't private, is bound through a top-level `abstract class <Class>Contributions` in its package, which holds an object `To<Scope>` per scope, a contributed binding container with `@Origin` of the class, whose `@Provides` functions, `provide<Class>As<Type>`, `provideIntoSet…` and `provideIntoMap…`, construct it, with its default values, and inject its members; a scoped class with more than one binding is constructed once, by `provideScopedInstance<Class>` under the qualifier `@Named("metro_scoped_<package>/<Class>")`. The class itself is then no binding of the graph, which reports `[Metro/MissingBinding]` where it is requested; with `@ExposeImplBinding` or a private constructor it is bound as without the option. `replaces`, `excludes`, priorities and graph extensions see the holder as its class. Unlike Metro, `kc` doesn't hide the holder with `@Deprecated(HIDDEN)` or mark it `@IROnlyFactories`, so the program can name it; the hash that Metro appends to a function's name for its qualifier or map key, which varies between builds, is a stable hash in `kc`'s; `kc` doesn't shorten long names; a class that a superclass of the class path injects members of takes a `MembersInjector` of the class where Metro passes the members' values; and `kc` reports no `NON_EXPOSED_IMPL_TYPE` warning. Modules that either compiler compiled with the option can use each other's holders, `kc`'s with `generate-factories`. With `companion-mode=none` graphs get no companion objects, and their factories an object `Impl` nested in them, as in Metro. With `companion-block` and `compatibility`, which need `-Xcompanion-blocks` and `generate-classes-in-ir=true`, as in Metro, a graph's creator is also static, in a companion block of the graph: `invoke()`, a copy of an interface factory's function with the default values that the graph's file declares, or `factory()` for an abstract class factory; `companion-block` writes no companion objects, as `none`, and `compatibility` keeps them. `@Provides` in the companion blocks of graphs and binding containers bind as Metro's do, and `createGraph` and `createGraphFactory` of graphs of the class path call their static creators, or the `Impl` classes that Metro hides. `kc` implements a custom `Provider` or `Lazy` type in its graph's code, so its output needs none of Metro's `interop-*` runtime jars, and it calls the constructors and `@Provides` functions of class-path Dagger declarations, Java ones included, where Metro requires the factories that Dagger's processor generates.

Metro 1.6.0's own code fails at run time on member injection that requests the member's own class: with a `NullPointerException` through `Lazy` or `Provider`, and with a `StackOverflowError` directly. `kc`'s code works for the former, and reports the latter as a `[Metro/DependencyCycle]`. Metro's `MembersInjector` of a class of the class path whose superclass has injected members fails with a `ClassCastException`; `kc`'s works.

As in Metro, requests of `dagger.MembersInjector` and Guice's `MembersInjector`, and of an `Optional` of a `Provider` or a `Lazy`, are `[Metro/MissingBinding]`s. Metro 1.6.0's runtime has no `SuspendCloseableGraph`, so a graph can't implement one with either compiler. Metro's graphs hand out one `Provider` of a binding, Metro's or another framework's, to all that request it; `kc`'s make one at each request, so two requests get providers that aren't the same object (`===`).

Not supported, and reported as such:

- the options that Metro 1.6.0 marks experimental, `enable-top-level-function-injection`, `enable-suspend-providers`, `interop-include-hilt-annotations` and `enable-circuit-codegen`, with other values than their defaults; `kc` implements Metro's other options that change its output, and ignores those that only tune Metro's own code generation, reports or diagnostics;
- graphs and contributed interfaces with type parameters, on which Metro 1.6.0 itself fails;
- calls of `createDynamicGraph` and `createDynamicGraphFactory` whose type argument is inferred other than from a declared type, a return type or a delegation, as from a parameter's type, and whose arguments are other than objects and calls of binding containers' constructors.

As in Metro, `@Inject` constructors, `@Provides` functions and injected members may be private, and `@Provides` properties may not: `` `@Provides` properties cannot be private yet. ``, unless Metro's option `enable-private-provider-properties` allows them, as Metro's Gradle plugin does for Kotlin 2.4.20 and later. `kc`'s graphs call those of the module through synthetic accessors of their classes, as `kotlinc` does for the factories that Metro nests in them, and those of the class path through the static functions of the factories and members injectors that Metro, or `kc` with `generate-factories=true`, wrote for them. A module that `kc` compiled without that option has none, so a graph that needs one of its private constructors or `@Provides` reports a `[Metro/MissingBinding]`, and one that injects its private members reports that it can't.

A graph that `kc` compiles can use modules that either compiler compiled. A graph that `kotlinc` compiles with Metro can use a module that `kc` compiles only with `kc`'s own option `-P plugin:dev.zacsweers.metro.compiler:generate-factories=true`, which writes the factory classes and the metadata that Metro reads in other modules (see [metro-factories.md](metro-factories.md)). It writes them for `@Inject` classes, with `Provider`, `Lazy`, `() -> T` and `Provider<Lazy<T>>` parameters, which share a field per qualified type as Metro's do, qualifiers, default values and type parameters, and with the members they inject, private ones included, their own or those of one superclass of the module; for classes with injected members, whose superclasses inject none; for assisted-injected classes and the `@AssistedFactory` interfaces that create them, whose `Impl` classes it writes; for the `@Provides` of binding containers, objects, classes and interfaces, their companion objects and companion blocks, and of `@ContributesTo` interfaces, with their qualifiers, scopes, multibinding annotations and default values, and as Metro, of any other class but a graph, which a graph that extends it binds, private properties included, whose factories' `declarationMirror` is a property; and Metro's metadata on those classes and on contributing classes' nested interfaces. It writes none, and Metro reports an error where a graph uses them, such as `[Metro/UnprocessedUpstreamDeclaration]` or `[Metro/MissingBinding]`, for `@AssistedFactory` abstract classes, factories whose function is generic or returns a class of another module, and assisted-injected classes whose other parameters' default values use assisted ones, on which Metro 1.6.0 itself fails; for `kc`'s graphs and graph extensions, which a `kotlinc` graph can't include or extend; for `@Provides` with type parameters, a receiver or `suspend`, named `create`, `invoke` or `declarationMirror`, or of generic containers; for classes whose injected members come from more than one class or from the class path, or that are private or inner; and for parameters of other frameworks' `Provider` and `Lazy` types. Its contributing classes' nested interfaces keep `kc`'s names, `MetroContributionToDevzacsweersmetroAppScope`, where Metro 1.6.0 writes `MetroContributionToAppScope`; Metro finds them by their annotation either way.

## Differences from kotlinc

Code that compiles, but not to what `kotlinc` writes, by design or not
yet done. [Design](design.md) describes how `kc` compiles it.

**Checking**

- A call on a value of a type parameter's type that its bounds have no
  member or extension of, or on a property of such a type read through
  a star or `out` projection (`c.x` of a `C<*>`, K2's captured type), is
  the wrong receiver of the extensions of the name, the default imports'
  and the built-in `String?.plus` among them, and of the one candidate's
  type, as in K2: `r[1]` of a `T` is `MatchGroupCollection.get`'s,
  a `MatchGroup?`. In a builder's lambda whose system a call failed,
  `Unresolved().apply { }` also reports `apply`'s `T` uninferred, which
  K2 doesn't. As in K2, the first wrong receiver on a local of that
  value, `references[1]`, fixes its type to the candidate's receiver
  (`MatchGroupCollection`), on which the uses after it resolve; and
  K2's `Double` that stands for an arithmetic operator's call that no
  candidate applies to is followed only as the left side of `..`
  (`pcla/regresssions/exponentialErrorsInCSInitial.kt`).
- `x in c` takes the standard library's `contains` extensions as
  candidates beside the member: a lambda, `{1} in setOf({1f})`, which
  K2 passes to the member `contains` and checks against its parameter
  (`RETURN_TYPE_MISMATCH`), is `TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR`
  of `Iterable<T>.contains`; `c.contains({1})` is K2's
  (`pcla/specialCallsWithLambdas.kt`).
- `dynamic`, which only Kotlin/JS has, is `UNSUPPORTED` as in
  `kotlinc`'s JVM compiler. Of the calls on such a receiver, K2 checks
  only those of a simple name in an extension on `dynamic`, as `kc`
  does; `kc` resolves none written on a `dynamic` value, `d.f(x)`.
- Intersection types (`A & B`) are inferred only for the shared
  supertypes of Kotlin classes and generic Java ones (a Java class's
  non-generic interfaces only when nothing else is shared), smart casts between a class type, `String` or a
  primitive type and an unrelated interface (`Int & A`, `Box<T> & A`), or of such an intersection to another (`C & A & B`),
  smart casts of a value of a type parameter's type to a class
  type, a primitive type, a value class, `String` or another type parameter
  (`String & T`, `Int & T`, `T & R`), identity or safe equality of two
  generic class types or a cast of one to the other (`Box<T> & Box<A>`),
  an `is` check or cast of one to a subclass of another instance
  (`B & A<T>` for a `B : A<Int>`) or to a third instance of the class
  (`L<A> & L<B> & L<C>`), identity equality of a value of a generic
  type with one of a class type that has another instance as a
  supertype (`C & MyList<E>` for a `C : MyList<String>`), and
  incomparable upper bounds of a variable. Other smart casts are to the
  target type alone. A member called on an intersection whose
  components are instances of one class has the return type of the one
  it's taken from, where K2 intersects them: after `b as Box<Int>` of a
  `Box<String>`, `b.get()` is an `Int`, not `String & Int`. So has a
  generic member, or one whose results are type parameters, of
  components of different classes. A call on an
  intersection takes the first component with a member of the name
  whose parameters take its arguments (of those without parameters, the
  one with the most specific result, a Kotlin one over a Java method's
  platform type);
  where a call's variable is constrained by an intersection whose
  components are different instances of one class, inference forks
  over them as K2 does, taking the first whose constraint system holds,
  but only over the call's own constraints, not its value's use, and
  with the cast's type first. A variable whose upper constraints don't meet its declared
  bounds, as `T` of `fun <T : Foo> foo(): T?` for a `Bar?`, is inferred
  from the constraints alone, where Kotlin infers `Foo & Bar`. A local
  variable whose inferred type is an intersection, as
  `val v = if (b) 1 else ""`, has the intersection's first type (here
  `Comparable`) in the local variable table, where kotlinc's has
  `Object`; declarations are approximated as kotlinc's are.
- A generic candidate of an inner level of scope that doesn't apply once
  its type variables are inferred, out of its bounds or into an empty
  intersection (`INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING`),
  gives way to an outer level's that does, as in K2's tower and its
  compatibility resolution, between a class's members and the objects in
  scope and top-level functions, a local function and top-level ones,
  and a receiver's members and its extensions, but is decided before the
  call's lambdas are checked: a candidate that only a lambda argument
  makes inapplicable keeps the call. Where no outer candidate infers
  without the empty intersection, both choose the first, with the
  warning.
- Variables are fixed in K2's readiness order, but their constraints
  are bounds without K2's kinds and origins: an invariant argument is
  two bounds rather than an equality, and of the origins only declared
  bounds are told apart. A safe call passed to a generic call, whose
  selector K2 completes on its own, is part of the outer call's system,
  with its variables fixed first.
- A lambda's parameter types are fixed from the constraints known when
  the lambda is reached; K2 picks the order from the whole system, so it
  infers some combinations of lambdas `kc` can't. Of K2's ordering,
  `kc` runs the lambdas whose parameter types are known first, and a
  lambda that returns a lambda for a function type whose inputs aren't
  known yet last. As in K2, a lambda written before a nested call whose
  own lambda takes a type with variables in it (`mapValues`'
  `Map.Entry<K, V>`) runs first when only that lambda's result would
  infer its parameter's variable, which then is its declared bound. A
  lambda that declares
  all its parameters' types is checked on its own only when its
  variable has no function type among its bounds.
- The branches of an `if` or `when` aren't K2's synthetic call: a
  branch that is a lambda without its parameters' types takes them from
  the other branches only when the `if` has no expected type. A lambda
  takes an expected receiver and context parameters as its first
  parameters, as in K2, only where it is a branch's value, the
  initializer of a property or variable of a declared type, or an
  argument for a parameter whose type is a type parameter. The branch
  lambdas and references of an `if` or `when` that is a call's argument
  are postponed with the call, as K2's synthetic call's arguments are,
  where the parameter is of a function type, a fun interface or a type
  parameter (`list.map(if (b) { { it.length } } else { { 1 } })`), but
  not a lambda after other statements of its branch, nor one passed to a
  SAM constructor with type arguments that is an argument itself
  (`f("a", F<String, Int>(if (b) { { it.length } } else { { 1 } }))`).
- Conversions during inference are partial. A function value passed for
  a suspend function type with variables gives the converted type's
  constraint, and so does a generic call's result (`id(f)`) whose
  variable has one lower bound. A lambda passed for a variable takes
  its type from the variable's upper bound only when that is a suspend
  function type or a Java SAM interface. As in K2, a Java type parameter
  without constraints can't be inferred (`J.make()` of `<V extends
  CharSequence>`), and one whose only constraints tie it to another
  variable, as a SAM constructor's `E` passed for `run`'s
  (`run(Comp { 1 })`), is inferred as its bound; but only when that
  bound is one class other than `Object`. Among overloads, the declared
  bound of an argument's call's variable rules out a candidate whose
  parameter's class can't meet it (`println(J.v())` is `println(Any?)`)
  only for a Java variable with such a bound, where K2 counts every
  variable's bounds.
- `kc` has no captured types: a projection a variable stands for is
  approximated by its bounds where it is substituted. A variable that
  captures a projection of an argument is inferred as that projection,
  so a parameter of the argument's own or a supertype's type takes it
  (`Future<F>` for a `CompletableFuture<*>`), and a reified one is an
  error. As in K2, a call's arguments can't give such a variable a
  second capture, or a type below it other than `Nothing`: `cp(x, y)`
  for `fun <T> cp(a: MutableList<T>, b: MutableList<T>)` and two
  `MutableList<out Number>`s, or `foo(m)` for a `Map<*, *>` passed for
  a `Map<T, T>`, is an error, and the latter, whose captures conflict
  within one argument, also leaves `T` uninferred; but only where the projections are the
  arguments' own type arguments, not those of a receiver or nested
  deeper in a parameter's type. A member's parameter whose type holds a projected argument
  takes `Nothing` there, except a lambda's function type (see below),
  and a value read directly from the same stable receiver: a parameter,
  a local `val` or a `var` not assigned in the call's arguments, or
  `this`, whose member's declared type is the same capture, or a type
  holding it in the parameter's place (`o.set(o.bar())` of an
  `Outer<out String>` whose `bar()` and `set` take its inner class), as K2
  captures the receiver once (`a[0] = a[1]` of an `Array<*>`,
  `l.add(l[0])` of a `MutableList<*>`, `b.put(b.take())`, a Java
  method's `r.set(r.get())` of an `AtomicReference<*>`, and
  `encodeToString(sv.serializer, sv.value)` for a callee's own type
  parameter). Not a value stored in a local first, nor one read through
  `!!`, an `if` or a scope function's result, most of which K2 rejects
  too, as it approximates the capture. A function value passed
  for such a parameter can't return the capture, and a
  member's type parameter, explicit or inferred, is checked against a
  bound with a projection approximated as such a parameter is (`E :
  Out<T>` of an `A<out CharSequence>` is bounded by `Out<Nothing>`). Two reads
  of one `Out<*>` value are the same type, where they are different
  captures in Kotlin: only an elvis's left call, inferred with the right
  side's type, sees a star of it as below its bound. A star for a
  parameter with a recursive bound reads as that bound with a star for
  the parameter (`Out3<*>` is an `Out3<Out3<*>>` for `Out3<out T :
  Out3<T>>`), as K2 approximates its capture, and a star for a
  parameter whose bound names another, given a type without a projection,
  reads as that bound with the argument (`Box<String, *>` of `Box<A, B
  : List<A>>` holds a `List<String>`). The capture of an
  `in` projection is checked against the variable's bounds only at the
  top of an argument's type. A property written through a projected
  receiver takes `Nothing` for a generic extension property's type
  parameter its receiver projects out, and for an invariant argument of
  a member property's type that a star captures, checked after the
  value is inferred against the read type; so does a Java field or a
  Java setter's parameter. A call's parameter, and a Java synthetic
  setter's, takes `Nothing` for an invariant argument that a star or an
  `in` projection captures (`setW(w)` of a `KC<in String>`); a Kotlin
  property's assignment keeps the projection, as K2 approximates it.
  A call's result that is the receiver of another call keeps its
  captures, as in K2, only where the call is a member's whose result is
  its class's type parameter: `mapper.get().bar(out)` of a
  `Mapper.Impl<*, *>`, whose `get()` is a `Foo<Out<I>>`, takes only an
  `Out` of the capture of `I`.
- Of K2's captured types, `kc` has only those of reading an explicit
  backing field through a stable receiver whose type projects the
  field's type parameters, `o.num` for an `o: C<*>`: the receiver is
  smart cast to its type with the projections captured, whose members
  then take the field's value, `o.consume(o.num)`; and those of a
  receiver's `out` projection, not of an intersection, in the function
  type of a member's parameter that a lambda is passed for: the lambda
  takes the capture, which reads as the projection's type, and returns
  only the capture or `Nothing` (`a.foo { "" }` is a mismatch for
  `foo(block: () -> E)` of an `A<out CharSequence>`, `x.foo { it }`
  isn't for `foo(f: (E) -> E)`). A variable of another lambda's input
  types fixed to the capture takes the projection's type, as K2
  approximates it; other variables keep the capture. A generic
  extension property's value, whose type has an invariant argument
  that captures an `out` projection, is the capture only where it is
  passed directly as a generic call's argument: the variable the
  argument fixes isn't then within its bounds the way the projection
  is (`Enum.valueOf(d::class.myJava, s)` for `KClass<T & Any>.myJava:
  Class<T>` is an argument mismatch, KT-79864). Stored in a value, it
  reads as the projection.
- A lambda's result chooses between overloads of the program's
  functions only when one of them is marked
  `@OverloadResolutionByLambdaReturnType`, as in K2, but between
  library functions' whether or not they are: `kc` reads the mark from
  class files only to choose the one candidate that isn't marked when
  the lambda's result fits none, or fits several, none more specific
  (`foo { c }` for a `C : A, B` is the unmarked `foo(() -> B)`), or is
  an error (`seq.flatMap { it.length2 }` is the unmarked `flatMap`
  taking an `Iterable`, whose `R` it can't infer). As in K2 without EagerLambdaAnalysis
  (off in 2.5), the lambda is checked once, against the first
  candidate's function type, so a first one returning `Unit` coerces
  its result, and the variables of its input types stay fixed in the
  candidate chosen, before an expected type. With
  `-XXLanguage:+EagerLambdaAnalysis`, as in K2, every overloaded call
  with lambdas checks each one once, without an expected result, before
  the most specific candidate is chosen, and the mark is ignored. A
  lambda or callable reference that is a lambda's result counts only by
  the candidates' function types, and a nested lambda is checked next.
  A class's constructor and the functions of its name are chosen
  together by the lambdas' results only where neither has type
  parameters and the lambdas have no parameters; otherwise a constructor
  more specific by its parameters wins, else the functions. A lambda
  inside another argument is postponed, as K2 does, only in a spread
  call of a function like `arrayOf`, `spread(*arrayOf({ "" }))`, which
  is then ambiguous between candidates taking different function types.
  `@HidesMembers` is read only on the
  program's top-level functions, as K2 reads it on no member extension or
  local function; the standard library's `forEach` hides only
  members that just Java's collection interfaces declare, and, called
  infix, `l forEach { }`, is left out as K2 leaves it out inapplicable,
  for the member's `INFIX_MODIFIER_REQUIRED`.
- `@OnlyInputTypes` (`contains`, `get`, `assertEquals`) is checked only
  when the types a call's variable is constrained by have no captured
  types (star projections) and no type parameters out of scope where
  the call is, and the inferred type isn't an intersection's component.
- Of the Java collection members K2 gives Kotlin's signatures, `kc` maps
  `contains`, `remove`, `containsAll`, `removeAll`, `retainAll`,
  `indexOf`, `lastIndexOf`, and a map's `containsKey`, `containsValue`,
  `get`, `getOrDefault` and both `remove`s; others keep Java's, though
  named arguments take Kotlin's parameter names. Only the collection
  class's own methods are mapped: one it inherits from a superclass
  that isn't a collection, as `remove(Object)` of
  `class A extends AImpl implements List<String>`, keeps Java's.
- K2's predefined nullability of JDK members is applied to the members
  of the classes it names, not to their overrides in other classes:
  `Map`'s `compute` takes a function that may return null, `HashMap`'s
  keeps Java's platform types.
- A Java class's `@kotlin.jvm.PurelyImplements` is honoured only when it
  names one of Kotlin's collection types (`MutableList`, `Set`, `Map`
  and the others), the only ones K2's JDK classes (`ArrayList`,
  `HashSet`, `HashMap` and others) purely implement too.
- A nullable argument for a Java method's `T!` makes `T` nullable,
  except in an in-projected type argument, where kc's substituted
  explicit type arguments stand for K2's equality constraints. Even
  where the call's expected type would have `T` not null:
  `val s: Set<String> = java.util.HashSet(setOf(null))` is an error.
- A type written as a Java class that Kotlin maps to a built-in type,
  by its qualified name or a name an explicit import gives it, as
  `java.lang.Comparable<*>` or `java.util.List<Int>`, is the Java class,
  as in K2: it has the Java class's members, and isn't the built-in
  type nor a subtype or supertype of it, but `java.lang.Object`, which is
  `Any`. Not `java.lang.String`, which is `String`, where `kotlinc`
  keeps the Java class. A type written as one of the classes
  `kotlin.jvm.functions.FunctionN` is the function type, but where
  a lambda, an anonymous function or a callable reference initializes a
  property or a variable of that type, which is an error, as with
  `kotlinc`: one passed for a parameter of that type is taken.
- Nullability annotations, jSpecify's `@Nullable` and `@NonNull` among
  them, are read, from Java sources and class files, at the top of a Java
  method's, parameter's or field's type, inside it (on type arguments,
  wildcards' bounds, array elements and dimensions, and a vararg's
  element), on supertypes' type arguments, and on type parameters'
  bounds, as K2 reads them; one whose class is a type annotation
  (`TYPE_USE`), written before an array type, annotates its element, as
  javac writes it. A not-null one on a type parameter's bound, `T extends
  @NotNull Object`, makes the bound and the type parameter's uses in its
  class's or method's members non-null. jSpecify's `@NullMarked` and
  `@NullUnmarked` are read on methods, classes, the classes they are in,
  packages (`package-info`) and modules (`module-info`, of a jar or
  directory of classes, or a `module-info.java` of the Java sources,
  whose module has the sources in its directory and those in it); both
  on one declaration are as neither, as K2 reads them: in
  null-marked code a type no annotation is on isn't a platform type, a
  bound, `Object` included, is non-null, a type parameter's use is as its
  argument is, and `@NullnessUnspecified` makes a type flexible again.
  Not read: an annotation on a wildcard itself, `List<@NotNull ?>`. As
  in K2, outside null-marked code a `?` for a class's type parameter
  whose bounds have nullability annotations that are jSpecify's, or
  that make it nullable, is an `out` projection of its first bound as a
  platform type (`Box<?>` is `Box<out Any!>` for `Box<V extends
  @Nullable Object>`), which bounds a call's variable for it. A nullable one on
  a type parameter's only bound, `T extends @Nullable Object`, makes an
  explicit type argument for it a type that isn't flexible inside the
  type of a parameter, as in K2: `nb<String>(JavaBox(null))` for a Java `<T extends
  @Nullable Object> void nb(JavaBox<T>)` is an error. But not where the
  parameter's type is the type parameter itself, nor of a constructor:
  K2 rejects `n2<String>(null)` for a `<T extends @Nullable Object> void
  n2(T)`, and `val h: HC<String> = HC(null)` for a class `HC<T extends
  @Nullable Object>` whose constructor takes a `T`, which `kc` compiles.
- Of Java members, only those of the program's Java sources count
  toward an inherited member that must be overridden because it has
  several implementations; a class-path Java class's do not.
- Java sources compiled with the program see the member classes a
  Kotlin class inherits through a supertype with type arguments, as
  `Base<String>.Inner` in a Java subclass of `class K :
  Base<String>()`, only where those arguments are classes, built-in
  types named by their simple names, or the class's type parameters,
  each with such arguments: not function types, nor a nested class's
  type with its outer class's arguments. Through other supertypes the
  name stays unresolved in the signatures `kc` reads.
- A value of an error type has members without errors where K2
  reports some of them unresolved: an element of an array of such a
  type, or a property whose delegate has no `getValue`. (The members
  of such a value smart-cast to non-null, of a variable whose written
  type doesn't resolve or names only classes deprecated with level
  `HIDDEN`, several of them, of a cast to such a type, or of an inner
  class constructed without an outer instance, are reported, but not
  `Any`'s.)
- The calls in a contract's lambda (`contract { callsInPlace(f) }`)
  are read as its description: only a statement that doesn't describe
  an effect, `ERROR_IN_CONTRACT_DESCRIPTION`, is resolved as code too,
  for the errors K2 reports with it (a missing argument, a receiver an
  extension doesn't take). Their warnings aren't reported.
- An instance of a Java annotation of the program's Java sources,
  `J(x)`, must be given the arguments of the elements whose default
  value is, or holds, an annotation of the program's own Kotlin code
  (`default @K(x = 1)`) or a class literal of a class that `kc` doesn't
  find.
- Where annotations are written isn't checked for Java annotations
  without `@Target` or from Java sources, nor whether they repeat on a
  property or with a use-site target, nor, for any annotation, for
  use-site targets on expressions other than `@all:`, nor across a typealias's expansion
  (`@A T` where `typealias T = @A Int`).
- A few diagnostics `kc` reports as the `kotlinc` command line does,
  where Kotlin's diagnostics tests expect otherwise:
  - `EXTENDING_AN_ANNOTATION_CLASS_ERROR` on each class that inherits
    an annotation class through a Java interface, `interface J extends
    kotlin.annotation.Target` (`annotations/inheritFromAnnotationClass2.kt`).
  - `OVERRIDE_DEPRECATION` on an override of `Object.finalize`, which
    the real JDK deprecates and the tests' mock JDK doesn't
    (`TraitOverrideObjectMethods.kt`).
  - `UNREACHABLE_CODE` once, at the first of its ranges, as the
    command line shows it: the tests also mark its second range, the
    arguments after one that always jumps, which can be on a later
    line (`deadCode/commentsInDeadCode.kt`).
  - `ARGUMENT_TYPE_MISMATCH` at a class's declaration, of its `this`
    that a lambda called where it is written, `{ data: Int -> }()`,
    takes as its first argument: the command line reports it there,
    where the tests, whose framework leaves out diagnostics with no
    source of their own, don't
    (`diagnostics/instanceAccessBeforeSuperCallErrorOnRed.kt`).
  - An error that `@Suppress` names but that leaves code the backend
    can't generate, which `kc` reports all the same, with
    `ERROR_SUPPRESSION` on the name: `UNRESOLVED_REFERENCE`, named by a
    constant expression or not (`suppress/complexSuppress.kt`), and
    `UNSUPPORTED` of `dynamic`, `run<dynamic> { "" }`, on which
    `kotlinc`'s JVM backend fails
    (`coercionToUnit/coercionToUnitWithNothingType.kt`). The diagnostics
    tests stop at the frontend.

**Classes and members**

- The methods of lambdas whose parameters or results are value classes,
  reified type parameters, `Unit`, `Nothing` or `null`, and of suspend
  and composable lambdas, take and return erased types (`Object`), where
  `kotlinc`'s take the lambda's own types and let `LambdaMetafactory`
  box. A value class's lambda takes its `this` boxed. A local function
  in an `init` block, and a lambda in a property's initializer, take the
  values of the `val` constructor parameters they use, where `kotlinc`'s
  read their fields.
- With `-Xlambdas=class`, a callable reference converted to a function
  type is still an `invokedynamic` call site, where `kotlinc`'s is an
  object of a class of its own that extends `FunctionReferenceImpl`. So,
  with `-Xsam-conversions=class`, is one converted to a Java or fun
  interface, and the class of a lambda converted to one implements the
  interface's method with its erased types, without `kotlinc`'s bridge.
  Where `kc` names an object expression's class differently from
  `kotlinc` (the objects after a lambda in the same function), a lambda's
  class can get another name than `kotlinc`'s too. A class or object
  expression in such a lambda is nested in the lambda's enclosing class,
  not in the lambda's class, and a lambda in the arguments of an object
  expression's superclass constructor is created in the object's
  constructor, not in the function around it, which reflection's
  enclosing method and class show.
- A lambda annotated `@JvmSerializableLambda` and converted to a fun
  interface or Java interface is compiled to `invokedynamic`, where
  `kotlinc` generates a class for it; neither is `Serializable`. Where
  `kc` inlines an inline function from source, a serializable lambda in
  it gets a class of the caller's, as other classes there do, where
  `kotlinc` uses the function's own.
- A property reference converted to a fun interface
  (`FunInterface(String::length)`) is a lambda, so two of the same
  property aren't equal, where `kotlinc`'s object is a `FunctionAdapter`
  that compares them.
- A reference to a declaration with context parameters
  (`-Xcallable-references-to-contextual`) passes its context arguments
  to its superclass's constructor, so `equals` and
  `boundContextArguments` see them as in `kotlinc`, but it also keeps
  them in capture fields of its own, which its `invoke`, `get` and `set`
  read, where `kotlinc`'s read `boundContextArguments`.
- A `when` in an inline function of the program, which `kc` copies from
  source, maps enum entries in the caller's `$WhenMappings`, not the
  function's class's, which `kotlinc`'s copied bytecode reads.
- Where a companion's property has the name of a property of the outer
  class, `kotlinc` renames the outer class's field (`x$1`) and moves the
  companion's to the outer class, as it does other companion properties'
  fields; `kc` keeps the companion's field in the companion, a
  package-private instance field. The lambdas and local functions of an
  interface companion's initializers and `init` blocks are static methods
  of the interface.
- Class files for a `-jvm-target` above 1.8 are those for 1.8 with a
  higher version, string concatenation with `StringConcatFactory` from
  9 on, and `PermittedSubclasses` attributes from 17 on, as `kotlinc`
  writes them.
- In a string template or `+` chain, `toString()` called on an implicit
  `this` is concatenated as the `String` it returns; `kotlinc`
  concatenates `this`.
- A call of the `length` or `get` of a class that implements
  `CharSequence`, or of the `size` of one that implements a collection
  type, calls its `getLength()`, `get(int)` or `getSize()`, where
  `kotlinc`'s calls the bridge of the Java name, `length()`, `charAt(int)`
  or `size()`. A class that delegates to a `$$delegate_0` field calls the
  delegate's members through the interface, where `kotlinc`'s field has
  the delegate's type, whose members it calls.
- With `-Xassertions=jvm`, the assertions of an interface's bodies, of
  a suspend lambda, of an object expression and of a copy of an inline
  function call `desiredAssertionStatus()` each time, where `kotlinc`
  reads a `$assertionsDisabled` field of the `DefaultImpls` class, of
  the lambda's or object's class or of the class the copy is in, which
  it adds.
- The boxed form of a companion's `@JvmStatic` member that
  `@JvmExposeBoxed` exposes, in the outer class, calls the companion's
  mangled method and boxes its result, where `kotlinc`'s calls the
  companion's boxed form. The metadata of a `@JvmSerializableLambda`'s
  class lists its strings in another order than `kotlinc`'s.
- A property delegated to a final property, `val s by impl`, keeps the
  delegate in a field; `kotlinc` reads it again each time and returns it
  from `getX$delegate`. So does one delegated to a reference to an
  extension property, and a local one delegated to a property reference,
  whose accessors `kotlinc` makes local functions. A delegate's receiver
  that a local class captures is kept in `x$receiver`, where `kotlinc`
  reads the capture. A local delegated property's accessors are inlined
  where used. The program's own inline `getValue` always gets a
  `KProperty`.
- The spread operator copies with `clone()` and `System.arraycopy`, not
  `Arrays.copyOf` and `SpreadBuilder`. `Array(n, ::f)` calls its init
  function as an object; `kotlinc` inlines it.

**Inlining**

- A library's inline functions, inlined from their bytecode, leave out
  the boxing of a primitive that only goes between the caller, their
  lambdas, their locals and their result, as `kotlinc`'s inliner does:
  `IntArray.forEach`'s element, `fold`'s accumulator, `maxOf`'s maximum,
  `let`'s receiver and result. Other boxing stays: a value whose web (see
  `docs/design.md`) has any other use, a value of an inline suspend
  function's body, and a caller's box that a later argument's branch
  keeps in place, which the copy unboxes again. In a copy in a suspend
  function, as with `kotlinc`, only a value that goes straight from the
  caller to the lambda or from the lambda to the result is unboxed
  (`let`, `run`); the boxing that stays is `valueOf`, where `kotlinc`'s
  is `Boxing.boxInt` and the others. Their arguments always go through
  locals, with a cast after each reference load, and their `$default`
  bodies' masks are tested at run time rather than folded.
- The program's own inline functions, copied from their AST, leave out
  the boxing of a primitive of a generic type that only goes between the
  caller, their parameters and extension receiver, their locals, the
  arguments and results of their inlined lambdas, an `if`'s branches and
  their result, as `kotlinc`'s inliner does (`inline fun <T, R> f(x: T,
  g: (T) -> R) = g(x)` called with an `Int`, a `timed { … }` that keeps
  the block's result in a local, a `fold` with a `var` accumulator).
  Other boxing stays, where `kotlinc` leaves some of it out: a value that
  a `when` joins, that is compared (`==`, `compareTo`), passed to another
  call or inline function, captured by a lambda or object that isn't
  inlined, or that a lambda taking a nullable type (`Int?`) gets; a
  parameter with a default value; and, in a suspend function's state
  machine, a value that goes through a local of the body's own. There,
  as with `kotlinc`, a value that goes from the caller straight to the
  result stays boxed too.
- A lambda passed for a crossinline parameter that a library's inline
  function keeps in a lambda or object of its own, a template
  (`ComparisonsKt__ComparisonsKt$thenBy$1`, `sortedBy`'s and `Iterable { }`'s
  too), is inlined into a copy of that class that the call regenerates,
  `Caller$f$$inlined$thenBy$1`, as `kotlinc` does, if the class's code only
  invokes it. The copy's source file is the caller's, whose SMAP maps the
  template's lines; `kotlinc` keeps the template's. The lambda is an object
  of the template's class where the template creates classes of its own,
  where its constructor does more than store fields and call its
  superclass's, and in a public inline function's method, where
  `kotlinc` regenerates it too. So is a crossinline suspend lambda that
  an object captures (`Flow.map`): a `SuspendLambda` passed to the copy
  of the template.
- The lambdas of a copy of the program's inline function, the copied
  crossinline lambdas' included, are `invokedynamic` lambdas, where
  `kotlinc` regenerates the function's lambda classes per call site
  (`Caller$f$$inlined$lambdaOf$1`). A copy of an object expression that
  a nested copy makes is named after the innermost function
  (`K$go$$inlined$action$2`), where `kotlinc` names it after the
  outermost call (`K$go$$inlined$twice$1`). The lines of a lambda copied
  into a nested lambda or object aren't mapped in its SMAP.
- In a copy of a library's object or lambda class, `x as? T` of a reified
  `T` calls a private synthetic method of the class (`safeAs$0`), where
  `kotlinc` writes the check in place. A suspend member of such an object
  that captures a crossinline lambda is copied from the member, where
  `kotlinc` copies its `name$$forInline` twin: a cast to `T` that
  `kotlinc` left out of the member (`f() as? T`, of the lambda's result)
  isn't checked.
- `-java-parameters` gives the parameters of the synthetic methods that
  `kc` writes differently, those of lambdas and local functions, `kc`'s
  own names.
- The `DefaultImpls` method of the program's interface inline member
  (under `-jvm-default=enable`) calls the default method through a
  synthetic `access$name$jd`; `kotlinc` copies the body there.

**Coroutines**

- The dispatch is at the end of the method.
- When a suspension point in a loop (or a `tailrec` function) has to
  clear continuation fields that only a later point fills, it jumps to a
  stub at the end of the method that stores null in them; `kotlinc`
  stores it in place. The lines after suspension points come from
  `kc`'s line tables.

**Debug information and metadata**

- A template class that a library inline function's copy copies for its
  reified type parameters, or in a public inline function's method,
  keeps the library's SMAP and gets no `$i$a$` markers.
- A copy keeps some locals that `kotlinc`'s doesn't, such as the
  arguments of omitted parameters, so state machines save them as well.
- Metadata repeats declarations' annotations, as `kotlinc` 2.5 does
  (`AnnotationsInMetadata`), but a few that `kotlinc` keeps in its class
  files are missing from `kc`'s: a data class's `copy` and a value
  class's constructor, `<init>` and `constructor-impl`, don't have the
  constructor parameters' annotations.
- Synthetic classes are named otherwise: `kotlinc` numbers every lambda
  of a function, `kc` only those that become classes, and `kc` copies
  an inline function's objects and continuations as its own classes
  (`wrapCause$default$1`, `lookAhead$1`) where `kotlinc` has `$$inlined$`
  copies.
- A local class declared in a lambda that is inlined (`run { ... }`) is
  named after the function or class around the lambda
  (`K$Local`); `kotlinc` names it after the lambda too (`K$q$1$Local`).
- The types of a local class or an object expression's class that use
  type parameters of the declarations around it, which the class doesn't
  declare, give them other ids than `kotlinc`'s, which numbers them as
  its serializer meets them, member by member. Neither names a type
  parameter a reader can find.
- An inferred type keeps its typealias as `kotlinc`'s does through
  calls (generic ones too), constructor calls of aliases, lambdas, `!!`,
  smart casts, `?:`, `if`, `when` and `try`: `val r = f()` where `f`
  returns an `Id` is an `Id` in metadata. Through other expressions, as
  operators' results, `kc` writes the type expanded where `kotlinc` may
  keep the alias as its abbreviation.
- The nullable type of a type parameter bounded by another that is
  bounded by a primitive type or by a value class over one, `U?` of
  `<T : Int, U : T>`, is the box in descriptors, as `T?` is. `kotlinc`
  uses the primitive (`int`), which holds no null: its code fails
  verification where one is passed.
- With `-jvm-default=disable`, the `$default` method of an interface
  function without a body is in the interface if none of the interface's
  functions has a body; `kotlinc` puts it in `DefaultImpls`.
- The annotations of a local function's type parameters aren't type
  annotations of its method, as `kotlinc` writes them. With
  `-Xemit-jvm-type-annotations`, only the types written in source get
  type annotations: `kotlinc` also carries a Java method's `TYPE_USE`
  annotations of its result into an inferred type, and annotates the
  types of lambdas' methods. Those of suspend and composable functions,
  extension properties' accessors and enum and value classes'
  constructors aren't written either.

**Compiler plugins**

- The parcelize plugin reads a `FileDescriptor` with
  `Parcel.readFileDescriptor()`, which returns a `ParcelFileDescriptor`.
  `kotlinc` casts it to `FileDescriptor`, which fails, except for the
  elements of collections and arrays, which it leaves uncast; `kc` casts
  those too.
- A custom `Parceler`'s `write`, a member extension, is called through an
  inlined `with`, which leaves a `Unit` loaded and popped after the call
  that `kotlinc` doesn't have, and a `Parceler` companion's `newArray` is
  cast to the array type, which `kotlinc` doesn't. kotlinc reports
  `@TypeParceler` and `@WriteWith` in a class that isn't `@Parcelize`
  as errors; `kc` ignores them.
- `kotlinc`'s plugin code casts values to the types they are passed as
  where those are supertypes, as a list read to `List` or the receiver of
  `toPersistentList` to `Iterable`; `kc`'s doesn't, and casts the
  elements of a value class that it reads into a list to the class.
- `Uuid` is written with an inlined `toLongs`, whose lambda's result
  `kc` boxes (see Inlining).
- A reference to a composable converted to a fun interface whose method
  is composable, outside composable code, is a `FunctionReferenceImpl`
  wrapped in the interface's SAM wrapper (`$sam$P$0`), as in composable
  code; `kotlinc` makes one class that implements the interface and
  `FunctionAdapter` there.

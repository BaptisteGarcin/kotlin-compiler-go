// The warnings kotlinc 2.5.0 reports of class literals of typealiases
// written with type arguments it only warns of until Kotlin 2.6, as
// TestWarningsClassLiteralAliases reads them: each line ends with a
// comment naming the warnings it reports, if any.
class Some

typealias SomeAlias<T> = Some
typealias StringAlias<T> = String
typealias IntsAlias<T> = IntArray
typealias ArrayAlias<T> = Array<T>
typealias FixedArrayAlias<T> = Array<String>
typealias AliasOfAlias<T> = StringAlias<T>

fun literals() = listOf(
    SomeAlias::class,
    SomeAlias<Int>::class, // CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING
    SomeAlias<Unresolved>::class, // CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING error
    StringAlias<Int>::class, // CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING
    IntsAlias<Int>::class, // CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING
    ArrayAlias<Int>::class, // CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING
    FixedArrayAlias<*>::class, // CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING
    AliasOfAlias<Int>::class, // CLASS_LITERAL_LHS_NOT_A_CLASS_WARNING
    Array<Int>::class,
    StringAlias::class,
    FixedArrayAlias::class,
    SomeAlias<Int, String>::class, // WRONG_NUMBER_OF_TYPE_ARGUMENTS_IN_GET_CLASS_WARNING
    StringAlias<Int, String>::class, // WRONG_NUMBER_OF_TYPE_ARGUMENTS_IN_GET_CLASS_WARNING
    FixedArrayAlias<Int, String>::class, // WRONG_NUMBER_OF_TYPE_ARGUMENTS_IN_GET_CLASS_WARNING
    AliasOfAlias<Int, String>::class, // WRONG_NUMBER_OF_TYPE_ARGUMENTS_IN_GET_CLASS_WARNING
)

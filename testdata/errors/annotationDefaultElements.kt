// kotlinc: -XXLanguage:+CollectionLiteralsBasedAnnotationResolution
annotation class Bar(
    val a: Array<String> = [' '], // ERROR inferred type is Char but String was expected
    val c: Array<String> = ["", 1], // ERROR inferred type is Int but String was expected
    val d: Array<String> = ["", "x"],
    val e: IntArray = [1, 2],
)

annotation class Fun(
    @Suppress("INVALID_TYPE_OF_ANNOTATION_MEMBER")
    val f: Array<() -> Int> = [fun() { return 1 }], // ERROR inferred type is () -> Unit but () -> Int was expected
)

@Bar
class C

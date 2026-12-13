// kotlinc: -XXLanguage:+FullValueClasses
// Full value classes, which the library marks value classes in their
// metadata but doesn't inline: the app reads them as ordinary classes.
package values

@JvmInline
value class Id(val raw: Int)

value class Pair2(val first: Int, val second: String)

value class Tagged(val id: Id, val tag: String)

abstract value class Base {
    abstract val n: Int
    fun twice() = n * 2
}

value class Num(override val n: Int, val unit: String) : Base()

value object Nothing2

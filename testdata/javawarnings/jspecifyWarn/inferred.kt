// kotlinc: -Xjspecify-annotations=warn
import marked.ConcreteBuilder
import marked.InPackage

// The result of name, B of a ConcreteBuilder<*>, whose bound is not null
// in null-marked code (KT-86319).
fun build(): String? = ConcreteBuilder.newBuilder()
    .name("a")
    ?.name("b") // WARNING UNNECESSARY_SAFE_CALL
    ?.build()

// An override of a Kotlin function whose result type is inferred from a
// call that annotations only warn is not null.
open class Intermediate {
    open fun produced() = InPackage.produce()
    open fun declared(): String = InPackage.produce()
}

class Wrong : Intermediate() {
    override fun produced(): String? = null // WARNING WRONG_TYPE_FOR_JAVA_OVERRIDE
}

class Right : Intermediate() {
    override fun produced(): String = ""
}

abstract class Derived : Base<String> {
    override fun delete(s: String) {}
}

open class JavaFirst : Base<String>, Derived()
open class KotlinFirst : Derived(), Base<String>

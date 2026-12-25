// Classes the all-open plugin opens, by its spring preset, and ones it doesn't.
package app

import org.springframework.stereotype.*
import org.springframework.stereotype.Service as Srv
import org.springframework.transaction.annotation.*

@Component class Config { fun a() = "x"; fun b(): Int = a().length }

@Srv class Members(val dep: Config, private val p: Int, var m: String) {
    val x = 1
    var y = 2
        protected set
    private var z = 3
    private val g get() = z
    lateinit var late: String
    internal fun i() = z + g
    protected fun prot() {}
    private fun priv() = p
    private suspend fun privSuspend() = 1
    final fun fin() = 1
    suspend fun sus() = privSuspend()
    override fun toString() = "S" + priv()
    fun dflt(a: Int = 3, b: String = "q") = b + a
    val String.ext get() = 1
    fun String.e() = 1
    companion object { fun c() = 1; const val K = 2 }
    class Nested { fun n() = 1 }
    inner class In { fun n() = x }
    @Component class Annotated { fun n() = 1 }
}

// Private members are open only in the class file: Kotlin still takes them as final.
@Component class Private(private val s: String?) {
    private inline fun inl(f: () -> Int) = f()
    fun f(): Int = if (s != null) s.length else inl { 3 }
}

final @Component class Final { fun f() = 1; var q = 1 }
abstract @Component class Abs { fun f() = 1; abstract fun g() }
class FromAbs : Abs() { override fun g() {}; fun own() = 1; final override fun hashCode() = 1 }
class Plain { fun f() = 1 }
class FromLibrary : LibraryService() { fun own() = 1 }
class Tx : LibraryTx { override fun t() {}; fun u() {} }

@Srv annotation class UseCase
@UseCase annotation class Deeper
@Deeper class Deep { fun d() = 1 }
class MembersOnly { @Marker fun a() {} }
annotation class Marker

@Component object Obj { fun o() = 1 }
@Component enum class En { A; fun o() = 1 }
@Component data class Data(val a: Int, val b: String = "z") { fun f() = 1 }
@Component sealed class Sealed { fun s() = 1; class One : Sealed() { fun one() = 1 } }

typealias Tr = Transactional
@Tr class Aliased { fun f() = 1 }

// The superclass comes after, and isn't written open.
@Component class Early : Late() { fun f() = 1 }
@Component class Late { fun g() = 1 }

fun local(): Any {
    @Component class L { fun l() = 1 }
    class M : L() { fun m() = 1 }
    return M()
}

@Component class Gen<T : Any>(val t: T) : Comparable<Gen<T>> { override fun compareTo(other: Gen<T>) = 0 }

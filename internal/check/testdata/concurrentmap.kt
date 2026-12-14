// A ConcurrentHashMap's K and V, explicit and non-null, are read as
// non-null in an extension on ConcurrentMap<K, V> (KT-8761, KTLC-416).
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.ConcurrentMap

fun <K, V> ConcurrentMap<K, V>.forEachValue(action: (V) -> Unit) {}
fun <K, V> ConcurrentMap<K, V>.forEachKey(action: (K) -> Unit) {}
fun <K, V> ConcurrentMap<K, V>.replaceIfPresent(k: K, v: V) {}

fun main() {
    val map = ConcurrentHashMap<String, Int>()
    map.forEachValue { v -> println(v?.plus(2)) } // UNNECESSARY_SAFE_CALL
    map.forEachKey { println(it?.length) } // UNNECESSARY_SAFE_CALL
    map.replaceIfPresent("", null) // NULLABILITY_MISMATCH_BASED_ON_EXPLICIT_TYPE_ARGUMENTS_FOR_JAVA
    val nmap = ConcurrentHashMap<String, Int?>()
    nmap.forEachValue { v -> println(v?.plus(2)) }
}

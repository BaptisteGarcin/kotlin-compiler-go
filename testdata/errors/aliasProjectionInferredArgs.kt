class C<T>()
typealias CO<T> = C<out T>
class D<T>(val t: T)
typealias DI<T> = D<in T>

val t2 = CO() // ERROR type alias with projections in its expansion
val t4 = DI(1) // ERROR type alias with projections in its expansion

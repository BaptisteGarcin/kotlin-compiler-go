// kotlinc: -jvm-default=disable
// Suspend members with bodies inherited from generic interfaces compiled
// without JVM default methods: each compiler's classes call the methods of
// the DefaultImpls classes the other wrote for the subinterfaces.
package lib

interface Source<T> {
    suspend fun pick(k: Int, z: T): String = "pick $k $z"

    suspend fun same(z: T): T = z

    suspend fun defaults(z: T, n: Int = 2): String = "defaults $z $n"

    suspend fun T.ext(b: Long): String = "ext $this $b"

    suspend fun <R> own(z: T, r: R): R = r
}

interface LibStrings : Source<String>

interface LibInts : Source<Int>

interface LibLists<U> : Source<List<U>>

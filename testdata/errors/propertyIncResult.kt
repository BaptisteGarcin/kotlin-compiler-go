class I
class E
class A

operator fun I.invoke(): E = E()

val A.inc: I get() = I()
val E.dec: I get() = I()

fun use(a0: A, e0: E) {
    var a = a0
    a++ // ERROR type mismatch: inferred type is E but A was expected
    var e = e0
    e-- // ERROR property 'dec' cannot be used as operator
}

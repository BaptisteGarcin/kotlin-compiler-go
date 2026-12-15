class C

class A {
    @C class D // ERROR C is not an annotation class
    fun f(): @C Unit {} // ERROR this annotation is not applicable to target 'type usage'
    @C init {} // ERROR this annotation is not applicable to target 'initializer'
    fun g(x: Int) {
        val y = @C x // ERROR this annotation is not applicable to target 'expression'
    }
}

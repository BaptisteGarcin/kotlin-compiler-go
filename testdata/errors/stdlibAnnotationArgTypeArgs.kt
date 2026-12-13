// Type arguments without a call in an annotation's argument, which
// kotlinc's grammar reads as such: a property access's are reported, and
// through a name with them before a dot, a qualifier, nothing resolves.
@Target(AnnotationTarget.FIELD<String>) // ERROR explicit type arguments are not allowed on a property access
annotation class A

@Target(kotlin<Int>.annotation.AnnotationTarget.FIELD) // ERROR unresolved reference: kotlin
annotation class B

@Target(kotlin.annotation<Int>.AnnotationTarget.FIELD) // ERROR unresolved reference: annotation
annotation class C

// A class literal of a typealias of an unresolved class has only the
// alias's error, as kotlinc's command line reports it.

import kotlin.reflect.KClass

public annotation class Throws(vararg val exceptionClasses: KClass<out Throwable>)

typealias UEAlias = UE // ERROR unresolved or unsupported type: UE

@Throws(UEAlias::class)
fun throwsTypealiasToUnresolved() {}

/* GENERATED_FIR_TAGS: annotationDeclaration, classReference, functionDeclaration, outProjection, primaryConstructor,
propertyDeclaration, typeAliasDeclaration, vararg */

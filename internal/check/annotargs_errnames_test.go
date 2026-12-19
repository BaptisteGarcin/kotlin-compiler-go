package check

import (
	"strings"
	"testing"
)

// TestAnnotationArgumentErrorNames checks the names kotlinc 2.5.0 gives
// errors in annotation arguments, constants, type references and
// qualifiers, and the names in class headers, where kc named them
// otherwise in the diagnostics conformance tests.
func TestAnnotationArgumentErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		// import Obj.* is an error, but K2 imports the object's members
		// all the same, those it inherits too
		// (requiredAnnotationWithStarFakeOverrideAsImportedArgument.kt);
		// a supertype's private member isn't one of them.
		{"star import of an object's inherited members", `
package p
import p.MyObject.*
interface MyInterface<T> {
    val foo: T? get() = null
    fun ff(): Int = 1
}
abstract class Base { val bp = 1; private val priv = 2 }
object MyObject : Base(), MyInterface<Int>
annotation class Ann(val x: Int)
@Target(foo)
annotation class A
@Ann(foo) fun f() {}
fun g() = foo!! + ff() + bp + priv
`, Options{}, []string{"11:AMBIGUOUS_ANNOTATION_ARGUMENT", "11:ANNOTATION_ARGUMENT_MUST_BE_CONST", "11:ARGUMENT_TYPE_MISMATCH",
			"13:ANNOTATION_ARGUMENT_MUST_BE_CONST", "13:ARGUMENT_TYPE_MISMATCH", "14:UNRESOLVED_REFERENCE", "3:CANNOT_ALL_UNDER_IMPORT_FROM_SINGLETON"}},
		// The arguments past an annotation's parameters are still
		// checked as constants, an array of them too (kt25876.kt); a
		// class literal of a class that doesn't resolve is only that.
		{"constness of arguments past the parameters", `
annotation class Anno(val value: String)
val nc = 1
fun foo() = 1
@Anno("", sit-amet, nc, "dolor", ipsum::class) fun f1() {}
@Anno("", foo()) fun f2() {}
@Anno("", intArrayOf(nc, 2)) fun f3() {}
@Anno("", [nc]) fun f4() {}
`, Options{}, []string{"5:ANNOTATION_ARGUMENT_MUST_BE_CONST", "5:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION",
			"5:TOO_MANY_ARGUMENTS", "5:TOO_MANY_ARGUMENTS", "5:TOO_MANY_ARGUMENTS", "5:TOO_MANY_ARGUMENTS",
			"5:UNRESOLVED_REFERENCE", "5:UNRESOLVED_REFERENCE", "5:UNRESOLVED_REFERENCE",
			"6:ANNOTATION_ARGUMENT_MUST_BE_CONST", "6:TOO_MANY_ARGUMENTS",
			"7:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "7:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "7:TOO_MANY_ARGUMENTS",
			"8:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "8:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "8:TOO_MANY_ARGUMENTS"}},
		// A positional argument past a Java annotation's elements is
		// only TOO_MANY_ARGUMENTS (AmbigiousAnnotationConstructor.kt).
		{"positional arguments past a Java annotation's elements", `
import java.lang.annotation.Retention
import java.lang.annotation.RetentionPolicy
@Retention(RetentionPolicy.RUNTIME, 1) annotation class A
`, Options{}, []string{"4:TOO_MANY_ARGUMENTS"}},
		// A companion isn't in scope in its own header's annotations,
		// but its outer class's other statics are
		// (annotationArgumentOnCompanionResolvesToInner.kt).
		{"a companion's members in its supertypes' annotations", `
@Target(AnnotationTarget.CLASS, AnnotationTarget.TYPE)
annotation class Anno(val value: Int)
abstract class Super(c: Int)
interface I
class C {
    object N { const val n = 1 }
    @Anno(inner)
    companion object : @Anno(inner) Super(1), @Anno(N.n) I {
        const val inner = 1
    }
}
`, Options{}, []string{"8:UNRESOLVED_REFERENCE", "9:UNRESOLVED_REFERENCE"}},
		// An inner typealias, an error, sees its class's instance members
		// in the annotations of the type it stands for too
		// (annotationArgumentScopeForNestedTypeAlias.kt).
		{"annotations of an inner typealias's type", `
@Target(AnnotationTarget.TYPE, AnnotationTarget.TYPEALIAS)
annotation class Anno(val value: Int)
const val CONST = 1
class C {
    val CONST = "str"
    typealias A = @Anno(CONST) String
    inner typealias B = @Anno(CONST) String
}
`, Options{}, []string{"8:ARGUMENT_TYPE_MISMATCH", "8:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "8:WRONG_MODIFIER_TARGET"}},
		// A function's name read as a value isn't constant either
		// (intrinsicConstOnIncorrectProperty.kt).
		{"a function's name as an annotation argument", `
fun String.abc(): String = this
fun foo(): String = ""
@Deprecated("x".abc) fun t1() {}
@Deprecated(foo) fun t2() {}
@Deprecated("x" + foo) fun t3() {}
@Deprecated("x".nope) fun t4() {}
`, Options{}, []string{"4:ANNOTATION_ARGUMENT_MUST_BE_CONST", "4:FUNCTION_CALL_EXPECTED",
			"5:ANNOTATION_ARGUMENT_MUST_BE_CONST", "5:FUNCTION_CALL_EXPECTED",
			"6:ANNOTATION_ARGUMENT_MUST_BE_CONST", "6:FUNCTION_CALL_EXPECTED", "7:UNRESOLVED_REFERENCE"}},
		// A bare generic type, NO_TYPE_ARGUMENTS_ON_RHS, is an error type
		// to K2: no smart cast, and no ambiguity with a sealed class's
		// nested class (regularlyResolvedNoGenericArgument.kt).
		{"an is check of a bare type that is an error", `
interface Left<T> { val z: String }
fun f(a: Any) {
    if (a is Left) a.z
    when (a) { is Left -> a.z }
}
`, Options{}, []string{"4:NO_TYPE_ARGUMENTS_ON_RHS", "4:UNRESOLVED_REFERENCE", "5:NO_TYPE_ARGUMENTS_ON_RHS", "5:UNRESOLVED_REFERENCE"}},
		// A delegate call with a type argument that doesn't resolve has
		// no getValue to K2 (localVariablesWithTypeParameters_1_4.kt).
		{"a delegate call with an unresolved type argument", `
import kotlin.reflect.KProperty
class Delegate<F> {
    operator fun getValue(thisRef: Any?, property: KProperty<*>): String = ""
    operator fun setValue(thisRef: Any?, property: KProperty<*>, value: String) {}
}
fun test(p: Delegate<Int>) {
    val a by Delegate<Unr>()
    var b by (Delegate<List<Unr>>())
    val c by p
}
`, Options{}, []string{"8:DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE", "8:UNRESOLVED_REFERENCE",
			"9:UNRESOLVED_REFERENCE"}},
		// An extension member of a companion block, which isn't declared,
		// still has its receiver type resolved (extensionInCompanionBlock.kt).
		{"the receiver of a companion block's extension", `
class MyColor(val name: String) {
    companion {
        val MyColor.Companion.EXT: MyColor get() = MyColor("x")
        fun String.ok() {}
    }
}
`, Options{}, []string{"3:UNSUPPORTED_FEATURE", "4:COMPANION_BLOCK_MEMBER_EXTENSION", "4:UNRESOLVED_REFERENCE",
			"5:COMPANION_BLOCK_MEMBER_EXTENSION"}},
		// A reference to a member extension is rejected before its
		// return type is needed (kt52503.kt).
		{"a reference to a member extension in its own body", `
abstract class Foo
object A {
    fun Foo.contains(vararg xs: Int) =
        xs.forEach(this::contains)
}
`, Options{}, []string{"5:EXTENSION_IN_CLASS_REFERENCE_NOT_ALLOWED"}},
		// return and throw aren't constants; a file annotation's return
		// isn't RETURN_NOT_ALLOWED to K2 (annotationWithReturn.kt).
		{"return and throw as annotation arguments", `
@file:Some(return x)
annotation class Some(val value: Int)
const val x = 42
@Some(return x) class C
@Some(throw Exception()) val p = 1
fun h() { @Some(return) val y = 1 }
`, Options{}, []string{"2:ANNOTATION_ARGUMENT_MUST_BE_CONST", "2:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET",
			"5:ANNOTATION_ARGUMENT_MUST_BE_CONST", "5:RETURN_NOT_ALLOWED", "6:ANNOTATION_ARGUMENT_MUST_BE_CONST",
			"7:ANNOTATION_ARGUMENT_MUST_BE_CONST"}},
		// An error type on the left of & isn't a type parameter either
		// (explicitDefinitelyNotNullableViaIntersection/bareTypes.kt).
		{"an error type left of an intersection", `
fun <T> f() {
    val w: List & Any = null!!
    val u: Unr & Any = null!!
    val y: T<Int> & Any = null!!
}
`, Options{}, []string{"3:INCORRECT_LEFT_COMPONENT_OF_INTERSECTION", "3:WRONG_NUMBER_OF_TYPE_ARGUMENTS",
			"4:INCORRECT_LEFT_COMPONENT_OF_INTERSECTION", "4:UNRESOLVED_REFERENCE",
			"5:INCORRECT_LEFT_COMPONENT_OF_INTERSECTION", "5:TYPE_ARGUMENTS_NOT_ALLOWED"}},
		// The context parameters of a class or a constructor, which are
		// unsupported, still have their types resolved, with the class's
		// type parameters in scope (contextParameterOnPrimaryConstructor.kt).
		{"the types of a class's and a constructor's context parameters", `
context(c: Unr1)
class A
class B<X> context(c: Unr2, d: X) constructor(i: Int)
class C {
    context(c: Unr3) constructor()
    val p: Int context(c: Unr4) get() = 1
}
`, Options{}, []string{"2:UNRESOLVED_REFERENCE", "2:UNSUPPORTED", "4:UNRESOLVED_REFERENCE", "4:UNSUPPORTED",
			"6:UNRESOLVED_REFERENCE", "6:UNSUPPORTED", "7:UNSUPPORTED"}},
		// Annotation arguments see the type parameters of the declaration
		// and of the class whose instance it sees, not a nested class's
		// own annotations or a class's own (typeParameterInEqualityBound.kt).
		{"type parameters in annotation arguments", `
import kotlin.reflect.KClass
annotation class Anno(val k: KClass<*>)
class A<T> {
    fun f(@Anno(T::class) x: Int) {}
    fun <U> h(@Anno(U::class) x: Int) {}
    @Anno(T::class) class N
    inner class I(@Anno(T::class) val y: Int)
}
@Anno(T::class) class B<T>(@Anno(T::class) val q: Int)
`, Options{}, []string{"10:ANNOTATION_ARGUMENT_MUST_BE_CONST", "10:TYPE_PARAMETER_AS_REIFIED", "10:UNRESOLVED_REFERENCE",
			"5:TYPE_PARAMETER_AS_REIFIED", "6:TYPE_PARAMETER_AS_REIFIED", "7:ANNOTATION_ARGUMENT_MUST_BE_CONST", "7:UNRESOLVED_REFERENCE",
			"8:TYPE_PARAMETER_AS_REIFIED"}},
		// An object nested in a generic class, written with the outer
		// class's type arguments on a reference's left, is a type without
		// members to K2 (nestedObjectWithTypeArgumentsInCallableReferenceLHS.kt).
		{"a nested object with its outer class's type arguments", `
class Outer<T> {
    object Nested { fun f() = 1 }
    class NC { fun g() = 1 }
}
fun main() {
    Outer<Int>.Nested::toString
    Outer<Int>.NC::g
}
`, Options{}, []string{"7:TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED", "7:UNRESOLVED_REFERENCE",
			"8:TYPE_ARGUMENTS_FOR_OUTER_CLASS_WHEN_NESTED_REFERENCED"}},
		// A type alias parameter's bound is resolved, if not allowed
		// (boundsViolationRecursive.kt).
		{"a type alias parameter's bound", `
typealias R<T: List<R>> = List<T>
`, Options{}, []string{"2:BOUND_ON_TYPE_ALIAS_PARAMETER_NOT_ALLOWED", "2:WRONG_NUMBER_OF_TYPE_ARGUMENTS"}},
		// @get:JvmOverloads and @set:JvmOverloads are checked as the
		// accessor's (annotationsOnUseSiteTargets.kt).
		{"JvmOverloads on accessors", `
interface Test {
    @get:JvmOverloads val d: Int
    @set:JvmOverloads var e: Int
}
class C { @get:JvmOverloads val d: Int = 1 }
abstract class D { @get:JvmOverloads abstract val d: Int }
fun loc() { class L { @get:JvmOverloads val d: Int get() = 1 } }
`, Options{}, []string{"3:OVERLOADS_INTERFACE", "3:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET",
			"4:OVERLOADS_INTERFACE", "4:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET",
			"6:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET", "7:OVERLOADS_ABSTRACT", "7:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET",
			"8:OVERLOADS_LOCAL", "8:WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNamesWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}

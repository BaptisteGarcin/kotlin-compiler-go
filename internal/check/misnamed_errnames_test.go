package check

import (
	"strings"
	"testing"
)

// TestMisnamedErrorNames checks code from the diagnostics conformance
// tests where kc reported an expected error under another name, against
// kotlinc 2.5.0's names.
func TestMisnamedErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		// A property of a type parameter read through a star projection
		// is of K2's captured type, which, as a type parameter's value,
		// takes the default imports' extensions of a name as candidates:
		// none takes it (strictEquals/enabled/inlineValueClasses.kt).
		{"extension call on a captured read", `
class G<T : CharSequence>(val x: T)
fun f(c: G<*>, d: G<out String>, i: G<StringBuilder>) {
    c.x.plus("!")
    d.x.plus("!")
    i.x.plus("!")
}
`, Options{}, []string{"4:NONE_APPLICABLE", "6:UNRESOLVED_REFERENCE"}},
		// K2's declaration checkers' names.
		{"abstract function in a class that isn't abstract", `
class C {
    abstract fun f()
    abstract val p: Int
}
`, Options{}, []string{"3:ABSTRACT_FUNCTION_IN_NON_ABSTRACT_CLASS", "4:ABSTRACT_PROPERTY_IN_NON_ABSTRACT_CLASS"}},
		{"const val with a delegate", `
import kotlin.reflect.KProperty
class D { operator fun getValue(t: Any?, p: KProperty<*>): Int = 1 }
const val x: Int by D()
`, Options{}, []string{"4:CONST_VAL_WITH_DELEGATE"}},
		{"enum entry body that doesn't implement", `
enum class E {
    A { override fun f() = 1 },
    B { };
    abstract fun f(): Int
}
`, Options{}, []string{"4:ABSTRACT_MEMBER_NOT_IMPLEMENTED_BY_ENUM_ENTRY"}},
		{"override of an enum's name", `
enum class E {
    A;
    override val name: String = ""
    override val ordinal: Int = 0
}
`, Options{}, []string{"4:OVERRIDING_FINAL_MEMBER", "5:OVERRIDING_FINAL_MEMBER"}},
		{"extension property initializer", `
val String.a: Int = 1
val String.b: Int = 2
    get() = 3
`, Options{}, []string{"2:EXTENSION_PROPERTY_WITH_BACKING_FIELD", "3:PROPERTY_INITIALIZER_NO_BACKING_FIELD"}},
		// A for loop's iterator: each of hasNext and next it lacks,
		// missing or none applicable (a nullable iterator's members, an
		// extension of another receiver).
		{"for loop iterator operators", `
class It { operator fun hasNext() = false; operator fun next() = 1 }
class C1 { operator fun iterator(): It? = null }
class It2 { operator fun hasNext() = false }
class C2 { operator fun iterator(): It2 = It2() }
class It3
class C3 { operator fun iterator(): It3 = It3() }
interface Doo
operator fun Doo.next() {}
class X
operator fun <T> X.iterator(): Iterable<T> = TODO()
fun f() {
    for (x in C1()) {}
    for (x in C2()) {}
    for (x in C3()) {}
    for (x in X()) {}
}
`, Options{}, []string{"13:HAS_NEXT_FUNCTION_NONE_APPLICABLE", "13:NEXT_NONE_APPLICABLE", "14:NEXT_NONE_APPLICABLE",
			"15:HAS_NEXT_MISSING", "15:NEXT_NONE_APPLICABLE", "16:CANNOT_INFER_PARAMETER_TYPE", "16:ITERATOR_MISSING"}},
		// A local generic class's inner class written bare in a cast,
		// whose arguments K2 doesn't infer.
		{"bare inner class of a local class", `
fun f(y: Any?) {
    class Outer<F> { inner class Inner }
    y as Outer.Inner
}
`, Options{}, []string{"4:NO_TYPE_ARGUMENTS_ON_RHS"}},
		// A deferred val of the class assigned in the code of an object
		// or a local class declared in its constructor's code: the
		// object's runs there, once, but isn't inlined; the local
		// class's may run again. In a function, it's reassigned.
		{"captured member val initialization", `
class Test {
    val h: String
    val i: String
    init {
        object {
            init { h = "x" }
            fun f() { h = "z" }
        }
        class Local {
            init { i = "y" }
        }
    }
}
`, Options{}, []string{"11:CAPTURED_MEMBER_VAL_INITIALIZATION", "4:MUST_BE_INITIALIZED_OR_BE_ABSTRACT", "7:NON_INLINE_MEMBER_VAL_INITIALIZATION", "8:VAL_REASSIGNMENT"}},
		// An infix call on a nullable receiver of a member that isn't
		// infix: both errors, the unsafe call an infix one of an
		// operator K2 resolves on the non-null type.
		{"infix call of a non-infix member on a nullable receiver", `
class B { fun foo(i: Int) = i; infix fun bar(i: Int) = i }
fun g(y: Int?, b: B?) {
    y plus 1
    b foo 1
    b bar 1
}
`, Options{}, []string{"4:INFIX_MODIFIER_REQUIRED", "4:UNSAFE_INFIX_CALL", "5:INFIX_MODIFIER_REQUIRED", "5:UNSAFE_CALL", "6:UNSAFE_INFIX_CALL"}},
		{"abstract super call with default arguments", `
abstract class A { abstract fun foo(a: String = "") }
abstract class B : A() { fun test() { super.foo() } }
`, Options{}, []string{"3:ABSTRACT_SUPER_CALL", "3:SUPER_CALL_WITH_DEFAULT_PARAMETERS"}},
		{"sealed class constructor call in its code", `
sealed class Base {
    fun foo() = Base()
}
`, Options{}, []string{"3:SEALED_CLASS_CONSTRUCTOR_CALL"}},
		{"lateinit property without a type", `
class A { lateinit var x }
`, Options{}, []string{"2:LATEINIT_PROPERTY_WITHOUT_TYPE"}},
		{"JvmStatic accessor of an override in an object", `
interface I { val p: Int }
object O : I {
    override val p: Int = 0
        @JvmStatic get
}
`, Options{}, []string{"5:OVERRIDE_CANNOT_BE_STATIC"}},
		// A property and classifiers of one name: the classifiers are
		// classifier redeclarations of each other.
		{"property and classifiers of one name", `
val Test4 = null
class Test4
interface Test4
`, Options{}, []string{"2:REDECLARATION", "3:CLASSIFIER_REDECLARATION", "4:CLASSIFIER_REDECLARATION"}},
		{"star import of an enum entry", `
package a
import a.E.E2.*
enum class E { E1, E2 }
`, Options{}, []string{"3:CANNOT_ALL_UNDER_IMPORT_FROM_SINGLETON"}},
		{"reified type parameter of a type alias", `
class Foo<T>
typealias Alias<reified R> = Foo<R>
`, Options{}, []string{"3:REIFIED_TYPE_PARAMETER_ON_ALIAS_ERROR"}},
		// A const val's initializer that is a call with errors is no
		// constant; an unresolved property read is only unresolved.
		{"const val initializer with errors", `
const val a: Int = undeclared
const val b: Int = 60 * undeclared
const val c: String = "abc".foo()
const val d: Int = -undeclared
`, Options{}, []string{"2:UNRESOLVED_REFERENCE", "3:CONST_VAL_WITH_NON_CONST_INITIALIZER", "3:UNRESOLVED_REFERENCE",
			"4:CONST_VAL_WITH_NON_CONST_INITIALIZER", "4:UNRESOLVED_REFERENCE", "5:CONST_VAL_WITH_NON_CONST_INITIALIZER", "5:UNRESOLVED_REFERENCE"}},
		// Modifiers none of which applies to a package directive: one
		// incompatible with one before it is reported so.
		{"incompatible modifiers on a package directive", `
override const package p
`, Options{}, []string{"2:INCOMPATIBLE_MODIFIERS", "2:WRONG_MODIFIER_TARGET"}},
		{"inline member property with a backing field", `
class A {
    inline val z1 = 1
    inline lateinit var z2: String
}
inline val t = 1
`, Options{}, []string{"3:INLINE_PROPERTY_WITH_BACKING_FIELD", "3:WRONG_MODIFIER_TARGET", "4:INLINE_PROPERTY_WITH_BACKING_FIELD", "4:WRONG_MODIFIER_TARGET", "6:INLINE_PROPERTY_WITH_BACKING_FIELD"}},
		// Out of bounds in a cast's or an is check's type, or a
		// function's type parameter's bound, but not a class's.
		{"upper bound violated in a type operator or a parameter bound", `
interface Consumer<T : Consumer<T>>
class Impl : Consumer<Impl>
fun main() { val e = Impl() as Consumer<Any> }
interface MyI
fun <T : Enum<out MyI>> f(arg: T) {}
class C<T : Enum<out MyI>>(val arg: T)
`, Options{}, []string{"4:UPPER_BOUND_VIOLATED_IN_TYPE_OPERATOR_OR_PARAMETER_BOUNDS_ERROR",
			"6:UPPER_BOUND_VIOLATED_IN_TYPE_OPERATOR_OR_PARAMETER_BOUNDS_ERROR", "7:UPPER_BOUND_VIOLATED"}},
		{"expect written on an expect class's members", `
expect class E {
    expect fun f()
    expect val x: Int
}
`, Options{NotMultiplatform: true}, []string{"2:NOT_A_MULTIPLATFORM_COMPILATION", "3:NOT_A_MULTIPLATFORM_COMPILATION", "3:WRONG_MODIFIER_TARGET",
			"4:NOT_A_MULTIPLATFORM_COMPILATION", "4:WRONG_MODIFIER_TARGET"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNamesWith(t, tc.src, tc.opts); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}

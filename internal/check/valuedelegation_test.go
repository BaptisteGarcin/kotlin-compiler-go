package check

import (
	"strings"
	"testing"
)

// TestValueClassAndDelegationErrors checks kotlinc 2.5's errors of value
// classes recursive through type parameters, @JvmExposeBoxed on sealed
// constructors and objects that delegate to themselves.
func TestValueClassAndDelegationErrors(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"value class recursive through type parameters", `
@JvmInline
value class A<T : A<T>>(val x: T)
@JvmInline
value class B<T : B<T>>(val x: T?)
@JvmInline
value class C<T : S, S : R, R : C<T, S, R>?>(val x: R)
@JvmInline
value class D<T : Comparable<T>>(val x: T)
@JvmInline
value class E<T : E<T>>(val x: List<T>)
@JvmInline
value class F<T>(val x: T)
`, []string{"3:VALUE_CLASS_CANNOT_BE_RECURSIVE_VIA_TYPE_PARAMETERS_ERROR", "5:VALUE_CLASS_CANNOT_BE_RECURSIVE_VIA_TYPE_PARAMETERS_ERROR",
			"7:VALUE_CLASS_CANNOT_BE_RECURSIVE_VIA_TYPE_PARAMETERS_ERROR"}},
		{"value classes recursive through each other's type parameters", `
@JvmInline
value class A<T : B>(val x: T?)
@JvmInline
value class B(val y: C)
@JvmInline
value class C(val y: A<*>?)
@JvmInline
value class D<T : E>(val x: T)
@JvmInline
value class E(val x: List<D<*>>)
`, []string{"3:VALUE_CLASS_CANNOT_BE_RECURSIVE_VIA_TYPE_PARAMETERS_ERROR", "5:VALUE_CLASS_CANNOT_BE_RECURSIVE", "7:VALUE_CLASS_CANNOT_BE_RECURSIVE"}},
		{"JvmExposeBoxed on a sealed class's constructors", `
@file:OptIn(ExperimentalStdlibApi::class)
@JvmInline
value class IC(val s: String)
sealed class S @JvmExposeBoxed constructor(ic: IC) {
    @JvmExposeBoxed
    constructor(ic: IC, i: Int) : this(ic)
}
@JvmExposeBoxed
sealed class P(ic: IC)
abstract class A @JvmExposeBoxed constructor(ic: IC)
`, []string{"5:JVM_EXPOSE_BOXED_CANNOT_EXPOSE_SEALED_CONSTRUCTOR", "6:JVM_EXPOSE_BOXED_CANNOT_EXPOSE_SEALED_CONSTRUCTOR"}},
		{"object delegating to itself", `
interface A {
    fun foo(): Int
    val bar: String
}
object B : A by B
object C : A by B
object D : A by D {
    override fun foo() = 1
    override val bar = ""
}
`, []string{"6:ABSTRACT_MEMBER_INCORRECTLY_DELEGATED_ERROR"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNames(t, tc.src); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got  %v\nwant %v", got, tc.want)
			}
		})
	}
}

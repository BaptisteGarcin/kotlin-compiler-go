package check

import (
	"slices"
	"testing"
)

// TestInferenceMisnamedErrorNames checks, against kotlinc 2.5.0's names,
// errors of calls kc infers (tests/inference), which kc reported under
// other names.
func TestInferenceMisnamedErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// An error type as a variable's type argument is a contradiction
		// of the call's system: K2 reports the argument, and the variable
		// if nothing else infers it. Not an error type as the argument
		// itself, nor against a proper type or within another type
		// argument (commonSuperTypeOfErrorTypes.kt,
		// reportingImprovements/ErrorTypeAsGenericParameter.kt).
		{"error type as a type argument for a variable", `
class Foo<T>
class Bar<S>
fun <T> consume(x: Foo<out T>, y: Foo<out T>) {}
fun <T> c0(x: T) {}
fun <T> c1(x: List<T?>) {}
fun <T> c2(x: Foo<Bar<T>>) {}
fun <T> c3(x: Map<String, T>) {}
fun f(x: Foo<out Bar<Int>>) {}
fun test(fe: Foo<ErrorType>, fb: Foo<Bar<Int>>, e: ErrorType, l: List<ErrorType>, m: Map<ErrorType, String>) {
    consume(fb, fe)
    consume(fe, fe)
    c0(e)
    c1(l)
    c2(fe)
    c3(m)
    f(fe)
}
`, []string{"10:UNRESOLVED_REFERENCE", "10:UNRESOLVED_REFERENCE", "10:UNRESOLVED_REFERENCE", "10:UNRESOLVED_REFERENCE",
			"11:ARGUMENT_TYPE_MISMATCH", "12:ARGUMENT_TYPE_MISMATCH", "12:ARGUMENT_TYPE_MISMATCH", "12:CANNOT_INFER_PARAMETER_TYPE",
			"13:CANNOT_INFER_PARAMETER_TYPE", "14:ARGUMENT_TYPE_MISMATCH", "14:CANNOT_INFER_PARAMETER_TYPE",
			"15:CANNOT_INFER_PARAMETER_TYPE"}},
		// A star projection within a type argument isn't captured for a
		// variable it is equal to: the argument mismatches and the
		// variable is uninferred; not out of an in position, nor for an
		// out projection (constraints/
		// constraintFromVariantTypeWithNestedProjection.kt).
		{"star projection within a type argument for a variable", `
class Out<out T>
class In<in T>
class Inv<T>
fun <R> choose1(c: Out<Out<R>>) {}
fun <R> choose2(c: In<In<R>>) {}
fun <R> choose3(c: Inv<Inv<R>>) {}
fun <R> choose4(c: Out<Inv<R>>) {}
fun <R> choose5(c: Inv<Inv<R>>, r: R) {}
fun f(o: Out<Out<*>>, i: In<In<*>>, inv: Inv<Inv<*>>, oi: Out<Inv<*>>) {
    choose1(o)
    choose2(i)
    choose3(inv)
    choose4(oi)
    choose5(inv, 1)
}
`, []string{"12:CANNOT_INFER_PARAMETER_TYPE", "13:ARGUMENT_TYPE_MISMATCH", "13:CANNOT_INFER_PARAMETER_TYPE",
			"14:ARGUMENT_TYPE_MISMATCH", "14:CANNOT_INFER_PARAMETER_TYPE", "15:ARGUMENT_TYPE_MISMATCH"}},
		// A property reference that doesn't fit a parameter's KProperty
		// type with the call's variables is its INAPPLICABLE_CANDIDATE,
		// and constrains nothing (kt39220.kt,
		// callableReference/constraintFromLHSWithCorrectDirection*.kt).
		{"property reference that doesn't fit a generic KProperty parameter", `
import kotlin.reflect.*
val Int.x1 get() = ""
val top = 1
fun <K> bar10(f: KProperty1<K, String>) {}
fun <K> bar12(f: KProperty0<K>) {}
fun <K> bar13(f: KMutableProperty0<K>) {}
fun <K> bar14(f: KProperty1<K, K>) {}
fun Int.ext() {
    bar10(::x1)
    bar10(Int::x1)
    bar10(String::length)
    bar12(Int::x1)
    bar13(::top)
    bar14(String::length)
}
`, []string{"10:CANNOT_INFER_PARAMETER_TYPE", "10:INAPPLICABLE_CANDIDATE", "12:CANNOT_INFER_PARAMETER_TYPE", "12:INAPPLICABLE_CANDIDATE",
			"13:CANNOT_INFER_PARAMETER_TYPE", "13:INAPPLICABLE_CANDIDATE", "14:CANNOT_INFER_PARAMETER_TYPE", "14:INAPPLICABLE_CANDIDATE",
			"15:CANNOT_INFER_PARAMETER_TYPE", "15:INAPPLICABLE_CANDIDATE"}},
		// The type expected of a call whose result is a @NoInfer T infers
		// nothing, but contradicts a lambda's result for T: the result's
		// RETURN_TYPE_MISMATCH, and T uninferred if nothing else gives
		// it. Not where the arguments' bounds already contradict it, the
		// call's mismatch (noInferUnit.kt).
		{"lambda result for a @NoInfer result", `
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <T> f(fn: () -> T): @kotlin.internal.NoInfer T = fn()
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <T> h(x: T, fn: () -> T): @kotlin.internal.NoInfer T = fn()
fun bar() {
    val x: Unit = f { 42 }
    val y: String = f { "" }
    val z: Number = f { 42 }
    val a: String = h("") { 42 }
    val b: String = h(1) { 42 }
}
fun foo(): String = f { 42 }
`, []string{"10:RETURN_TYPE_MISMATCH", "11:INITIALIZER_TYPE_MISMATCH", "13:CANNOT_INFER_PARAMETER_TYPE", "13:RETURN_TYPE_MISMATCH",
			"7:CANNOT_INFER_PARAMETER_TYPE", "7:RETURN_TYPE_MISMATCH"}},
		// The type expected of a call whose result is @NoInfer: a mismatch
		// is also K2's TYPE_MISMATCH only where it gives the variable a
		// lower bound alone, In<String> for an In<@NoInfer E>, checked once
		// E is fixed (annotationsForResolve/noInferAnnotation.kt).
		{"initializer of a @NoInfer result", `
class In<in T>
class Out<out T>
class Inv<T>
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <E> i1(e: E): In<@kotlin.internal.NoInfer E> = TODO()
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <E> o1(e: E): Out<@kotlin.internal.NoInfer E> = TODO()
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <E> v1(e: E): Inv<@kotlin.internal.NoInfer E> = TODO()
@Suppress("INVISIBLE_MEMBER", "INVISIBLE_REFERENCE")
fun <E> b1(e: E): @kotlin.internal.NoInfer E = TODO()
fun usage(y: Int) {
    val a: In<String> = i1(y)
    val b: Out<String> = o1(y)
    val c: Inv<String> = v1(y)
    val d: String = b1(y)
}
`, []string{"14:INITIALIZER_TYPE_MISMATCH", "14:TYPE_MISMATCH", "15:INITIALIZER_TYPE_MISMATCH", "16:INITIALIZER_TYPE_MISMATCH", "17:INITIALIZER_TYPE_MISMATCH"}},
		// A receiver's star projection is captured for a reified type
		// parameter too, which the capture can't be: K2's
		// REIFIED_TYPE_FORBIDDEN_SUBSTITUTION, also for a self type's
		// star, not a receiver mismatch; not a star within a type
		// argument, which isn't captured (recursiveTypes/
		// starProjectionOfRecursiveTypeParameterAsReifiedTypeArgument.kt).
		{"star projection for a reified type parameter", `
interface Parent<PT>
class Box<BT: Parent<BT>>(var storage: Array<BT?>)
class Box2<BT>(var storage: Array<BT?>)
inline fun <reified RT: Parent<RT>> Box<RT>.refresh() {}
inline fun <reified RT> Box2<RT>.refresh2() {}
inline fun <reified RT: Parent<RT>> bar(x: Box<RT>) {}
inline fun <reified T> List<Box2<T>>.g() {}
fun test(b: Box<*>, b2: Box2<*>, l: List<Box2<*>>) {
    b.refresh()
    b2.refresh2()
    bar(b)
    l.g()
}
`, []string{"10:REIFIED_TYPE_FORBIDDEN_SUBSTITUTION", "11:REIFIED_TYPE_FORBIDDEN_SUBSTITUTION", "12:REIFIED_TYPE_FORBIDDEN_SUBSTITUTION", "13:UNRESOLVED_REFERENCE_WRONG_RECEIVER"}},
		// A variable out of its bound only by the value another one is
		// fixed to: K2 checks the bound once it is fixed,
		// UPPER_BOUND_VIOLATED and TYPE_MISMATCH, where an argument's
		// type that puts it there makes it uninferred (upperBoundViolated
		// OnVariableDependentOnLambdaParameter.kt).
		{"variable out of its bound by another's fixation", `
interface Out<out E>
fun <S : Out<T>, T : CharSequence> foo(x: (S) -> Unit) {}
fun <S : List<T>, T : CharSequence> foo6(x: (S) -> Unit) {}
fun <S : Out<T>, T : CharSequence> mk(): S = null!!
fun bar() {
    foo { x: Out<Any> -> }
    foo6 { x: List<Int> -> }
    val x: Out<Any> = mk()
    foo { x: Out<String> -> }
}
`, []string{"7:TYPE_MISMATCH", "7:UPPER_BOUND_VIOLATED", "8:TYPE_MISMATCH", "8:UPPER_BOUND_VIOLATED", "9:TYPE_MISMATCH", "9:UPPER_BOUND_VIOLATED"}},
		// An operator's lambda argument whose body doesn't fit the
		// member's parameter doesn't make the member inapplicable: x in
		// set is Set.contains', not the @OnlyInputTypes extension's; its
		// declared parameter types do (pcla/specialCallsWithLambdas.kt).
		{"operator member with a lambda argument", `
fun t() {
    val a = {1} in setOf({1f})
    val m = mutableListOf<(Int) -> String>()
    val b = { x: String -> "" } in m
}
`, []string{"3:RETURN_TYPE_MISMATCH", "5:TYPE_INFERENCE_ONLY_INPUT_TYPES_ERROR"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkErrorNames(t, tc.src)
			if !slices.Equal(got, tc.want) {
				t.Errorf("errors\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}

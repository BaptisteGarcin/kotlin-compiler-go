package check

import (
	"slices"
	"testing"
)

// TestFunctionAssignTarget checks a plain assignment to a function's
// name, x.f = v: as K2, the call x.f() it reads as, with its errors, a
// function call expected and a variable expected, and the value checked
// against the call's type; and to a built-in val, s.length = v, a val
// reassigned (testsWithStdLib/pcla/unsafeAssignment.kt).
func TestFunctionAssignTarget(t *testing.T) {
	got := checkErrorNames(t, `class C { fun f() {}; fun g(i: Int) = i }
fun h(s: String?, t: String, c: C?, d: C) {
    t.trim = 1
    c.f = 1
    d.g = 1
    s.length = 2
    t.length = 2
    t.hashCode = 3
}
`)
	want := []string{
		"3:ASSIGNMENT_TYPE_MISMATCH",
		"3:FUNCTION_CALL_EXPECTED",
		"3:VARIABLE_EXPECTED",
		"4:ASSIGNMENT_TYPE_MISMATCH",
		"4:FUNCTION_CALL_EXPECTED",
		"4:UNSAFE_CALL",
		"4:VARIABLE_EXPECTED",
		"5:FUNCTION_CALL_EXPECTED",
		"5:NO_VALUE_FOR_PARAMETER",
		"5:VARIABLE_EXPECTED",
		"6:UNSAFE_CALL",
		"6:VAL_REASSIGNMENT",
		"7:VAL_REASSIGNMENT",
		"8:FUNCTION_CALL_EXPECTED",
		"8:VARIABLE_EXPECTED",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestTypeParamDelegate checks a delegate of a type parameter's type: as
// K2, the library's getValue operators don't apply to it, where a class
// type has none (testsWithStdLib/pcla/unsafeAssignmentExtra.kt).
func TestTypeParamDelegate(t *testing.T) {
	got := checkErrorNames(t, `fun f1(a: Any) { val x by a }
fun <T : Any> f2(a: T) { val x by a }
`)
	want := []string{
		"1:DELEGATE_SPECIAL_FUNCTION_MISSING",
		"2:DELEGATE_SPECIAL_FUNCTION_NONE_APPLICABLE",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestLambdaValueParamMismatch checks a lambda assigned or returned
// whose declared parameter types don't fit the function type expected
// of it: as K2, a mismatch of the whole value, as an initializer's, not
// of its parameters, which an argument's is
// (initializerTypeMismatchWithLambdaAndOuterTvInPCLA.kt).
func TestLambdaValueParamMismatch(t *testing.T) {
	got := checkErrorNames(t, `class Box<T> {
    var prop: (T, Int) -> Unit = { _, _ -> }
    fun get(lam: (T, Int) -> Unit) {}
}
fun f(b: Box<Int>) {
    b.prop = { x: Int, y: String -> }
    b.get { x: Int, y: String -> }
}
fun r1(): (Int, Int) -> Unit = { x: Int, y: String -> }
`)
	want := []string{
		"6:ASSIGNMENT_TYPE_MISMATCH",
		"7:EXPECTED_PARAMETER_TYPE_MISMATCH",
		"9:RETURN_TYPE_MISMATCH",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestBuilderLocalLambdaIt checks a lambda that initializes a local in a
// builder's lambda and can't infer a call's type argument: as K2, which
// postpones it with the builder's variables, its implicit parameter
// isn't inferred either (pcla/buildListToUpperBoundForbidden.kt).
func TestBuilderLocalLambdaIt(t *testing.T) {
	got := checkErrorNames(t, `fun a1() { buildList { val foo = { first() }; add(0, foo) } }
fun a5() { buildList { add(0, { first() }) } }
fun a6() { val foo = { emptyList() } }
`)
	want := []string{
		"1:CANNOT_INFER_IT_PARAMETER_TYPE",
		"1:CANNOT_INFER_PARAMETER_TYPE",
		"1:CANNOT_INFER_PARAMETER_TYPE",
		"2:CANNOT_INFER_PARAMETER_TYPE",
		"2:CANNOT_INFER_PARAMETER_TYPE",
		"3:CANNOT_INFER_PARAMETER_TYPE",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestStubReceiverOtherExtensions checks a call on an unfixed builder
// variable whose name only extensions of other receivers have: as K2,
// the receiver's type isn't inferred yet and, with several such
// extensions, none applies (pcla/issues/kt43710b.kt).
func TestStubReceiverOtherExtensions(t *testing.T) {
	got := checkErrorNames(t, `class A; class B; class C
fun A.two(): C = C()
fun B.two(): C = C()
fun A.one(): C = C()
class Bx<V> {
    fun set(v: V) {}
    fun use(f: (V) -> C) {}
}
fun <P> bx(f: Bx<P>.() -> Unit): Bx<P> = Bx<P>().apply(f)
fun t() {
    bx { use { it.two() }; set(A()) }
    bx { use { it.one() }; set(A()) }
}
`)
	want := []string{
		"11:BUILDER_INFERENCE_STUB_RECEIVER",
		"11:NONE_APPLICABLE",
		"12:BUILDER_INFERENCE_STUB_RECEIVER",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestBuilderUninferredInBound checks a call in a builder's lambda whose
// variable a type that mentions the builder's variable bounds, which
// nothing infers: as K2, it can't be inferred either, T of listOf(this)
// in buildList { } as well as T of first() in id(first()).
func TestBuilderUninferredInBound(t *testing.T) {
	got := checkErrorNames(t, `fun <T> T.extension() {}
fun <R> c(lambda: (List<R>) -> Unit) {}
fun t1() { buildList { val x = listOf(this) } }
fun t2() { buildList { val p = Pair(this, 1) } }
fun t3() { c { it.extension() } }
fun t4() { buildList { add(1); val x = listOf(this) } }
`)
	want := []string{
		"3:CANNOT_INFER_PARAMETER_TYPE",
		"3:CANNOT_INFER_PARAMETER_TYPE",
		"4:CANNOT_INFER_PARAMETER_TYPE",
		"4:CANNOT_INFER_PARAMETER_TYPE",
		"5:CANNOT_INFER_PARAMETER_TYPE",
		"5:CANNOT_INFER_PARAMETER_TYPE",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestBuilderOutCaptureArg checks a call whose variable captures an out
// projection of a builder's variable: as K2, the variable can't be
// inferred and the argument doesn't fit its parameter
// (pcla/stubTypes/capturedTypes.kt, capturedTypesId.kt).
func TestBuilderOutCaptureArg(t *testing.T) {
	got := checkErrorNames(t, `class Inv<T>
interface TI<R> { fun emit(r: R); fun getOut(): Inv<out R> }
fun <R> build(block: TI<R>.() -> Unit): R = TODO()
fun <K> capture(x: Inv<K>): K = TODO()
fun <I> id(x: I): I = x
fun t() {
    build { emit(""); capture(getOut()); Unit }
    build { emit(""); capture(id(getOut())); Unit }
    build<String> { emit(""); capture(id(getOut())); Unit }
}
`)
	want := []string{
		"7:ARGUMENT_TYPE_MISMATCH",
		"7:CANNOT_INFER_PARAMETER_TYPE",
		"8:ARGUMENT_TYPE_MISMATCH",
		"8:CANNOT_INFER_PARAMETER_TYPE",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

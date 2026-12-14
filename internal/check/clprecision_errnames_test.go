package check

import (
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestCollectionLiteralPrecisionErrorNames checks, as kotlinc 2.5.0
// reports them, the errors of collection literals in compound
// assignments, when conditions, spreads, returns of Unit, annotations
// and the operator of overloads they resolve by.
func TestCollectionLiteralPrecisionErrorNames(t *testing.T) {
	cl := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true)}
	ann := Options{Features: langfeat.Set(0).With(langfeat.CollectionLiterals, true).With(langfeat.CollectionLiteralsBasedAnnotationResolution, true)}
	for _, tc := range []struct {
		name, src string
		opts      Options
		want      []string
	}{
		{"a literal that fits neither plus nor plusAssign", `
class MyList<T> {
    companion object {
        operator fun <K> of(vararg k: K) = MyList<K>()
    }
    operator fun plus(other: MyList<T>): MyList<T> = this
}
operator fun <U> MyList<U>.plusAssign(other: MyList<U>) { }
fun test() {
    var x: MyList<Int> = [1, 2, 3]
    x += [1, 2, 3]
    x += ["string"]
}
`, cl, []string{"11:ASSIGN_OPERATOR_AMBIGUITY", "12:ARGUMENT_TYPE_MISMATCH"}},
		// A generic reference whose type parameter's bound no fun
		// interface's result but one's meets chooses that one's class
		// (multipleOverloads/callableReferenceInCLSamConverted.kt).
		{"a generic reference in literals of overloads", `
class A {
    fun interface Sam { fun foo(): String }
    companion object { operator fun of(vararg sams: Sam): A = A() }
}
class B {
    fun interface Sam { fun foo(): Int }
    companion object { operator fun of(vararg sams: Sam): B = B() }
}
fun ab(a: A) = 1
fun ab(b: B) = "A"
fun <T : Number> materializeNumber(): T = null!!
fun <T> materialize(): T = null!!
fun t() {
    val a3: String = ab([::materializeNumber])
    val a4: Int = ab([::materialize])
}
`, cl, []string{"16:CANNOT_INFER_PARAMETER_TYPE", "16:CANNOT_INFER_PARAMETER_TYPE", "16:OVERLOAD_RESOLUTION_AMBIGUITY"}},
		{"a literal that ends a try block", `
fun t() {
    val a: MutableCollection<*> = try {
        [1, 2, 3]
    } catch (e: Throwable) {
        mutableSetOf("!")
    }
    val b: MutableCollection<*> = if (true) [1, 2, 3] else mutableSetOf("!")
}
`, cl, []string{"8:UNRESOLVED_COLLECTION_LITERAL"}},
		{"branches of a generic call and a literal for another class", `
fun cond() = true
fun t() {
    val a: Set<*> = when {
        cond() -> mutableListOf()
        else -> [42]
    }
    val b: Set<*> = if (cond()) mutableListOf() else [42]
    val c: Set<*> = when {
        cond() -> setOf()
        else -> [42]
    }
    val d: List<Int> = if (cond()) listOf() else emptySet()
}
`, cl, []string{"10:CANNOT_INFER_PARAMETER_TYPE", "13:INITIALIZER_TYPE_MISMATCH", "4:INITIALIZER_TYPE_MISMATCH", "8:INITIALIZER_TYPE_MISMATCH"}},
		{"an elvis of generic calls of different classes", `
fun <T> id(t: T): T = t
fun <T> nid(t: T): T? = t
fun <T> nullableSet(): Set<T>? = null
fun t() {
    val a = id(nullableSet()) ?: nid(["!"])
    val b = id(nullableSet()) ?: listOf("!")
    val c = nullableSet() ?: nid(listOf("!"))
}
`, cl, nil},
		{"a literal below variables bounded by two instances of one class", `
fun <K1 : K2, K2, K3 : K2> throughDeclared(k: K1, vararg lam: (K3) -> Unit) { }
fun <T> mset(): MutableSet<T> = mutableSetOf()
fun test() {
    throughDeclared([], { it: MutableSet<Int> -> }, { it: MutableSet<String> -> })
    throughDeclared([], { it: Set<Int> -> }, { it: Set<String> -> })
    throughDeclared(mset(), { it: Set<Int> -> }, { it: Set<String> -> })
    throughDeclared([], { it: List<Int> -> }, { it: Set<String> -> })
}
`, cl, []string{"8:AMBIGUOUS_COLLECTION_LITERAL"}},
		{"a val with plus only", `
class C(val d: MutableIterable<Int>) {
    fun test() {
        d += [4, 5, 6]
    }
}
`, cl, []string{"4:OVERLOAD_RESOLUTION_AMBIGUITY", "4:VAL_REASSIGNMENT"}},
		{"a when condition that passes a literal", `
fun <T> id(t: T): T = t
fun test() {
    when ([1, 2, 3]) {
        id([]) -> { }
        id(["!"]) -> { }
    }
}
`, cl, []string{"5:CANNOT_INFER_PARAMETER_TYPE", "5:CONDITION_TYPE_MISMATCH"}},
		{"a literal returned for Unit", `
fun returnUnit() {
    return [1, 2, 3]
}
`, cl, []string{"3:RETURN_TYPE_MISMATCH"}},
		{"operator of parameters of types that don't resolve", `
class ErrorRegular {
    companion object {
        operator fun of(p1: Unresolved, vararg ps: Int): ErrorRegular = ErrorRegular()
    }
}
class ErrorSame {
    companion object {
        operator fun of(p1: Unresolved, vararg ps: Unresolved): ErrorSame = ErrorSame()
    }
}
`, cl, []string{"4:INCONSISTENT_PARAMETER_TYPES_IN_OF_OVERLOADS", "4:UNRESOLVED_REFERENCE",
			"9:INCONSISTENT_PARAMETER_TYPES_IN_OF_OVERLOADS", "9:UNRESOLVED_REFERENCE", "9:UNRESOLVED_REFERENCE"}},
		{"a spread literal that doesn't resolve", `
annotation class Anno(val x: Int)
fun foo() {
    Anno(*[])
}
`, cl, []string{"4:NON_VARARG_SPREAD", "4:SPREAD_OF_NULLABLE", "4:UNRESOLVED_COLLECTION_LITERAL"}},
		{"a callable reference in an annotation's literal", `
fun skip() {}
annotation class Strs(val e: Array<String> = [::skip])
annotation class Ints(val e: IntArray)
@Ints([::skip])
fun f() {}
`, ann, []string{"3:ANNOTATION_PARAMETER_DEFAULT_VALUE_MUST_BE_CONSTANT", "3:INAPPLICABLE_CANDIDATE",
			"5:ANNOTATION_ARGUMENT_MUST_BE_CONST", "5:INAPPLICABLE_CANDIDATE", "5:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkErrorNamesWith(t, tc.src, tc.opts)
			if strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("got %s, want %s", strings.Join(got, " "), strings.Join(tc.want, " "))
			}
		})
	}
}

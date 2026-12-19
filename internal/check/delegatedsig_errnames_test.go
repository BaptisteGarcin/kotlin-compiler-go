package check

import (
	"strings"
	"testing"
)

// TestDelegatedSignatureErrorNames checks two delegations that supply
// members of one name and erasure: of the same parameter types as the
// class sees them, one member that the class must override
// (MANY_IMPL_MEMBER_NOT_IMPLEMENTED); of other types, two members, which
// both delegate and clash on the JVM, as K2 has it
// (jvm/duplicateJvmSignature/erasure/delegateToTwoTraits.kt,
// multiplatform/delegationWithTypeParametersAndJavaActualization.kt).
func TestDelegatedSignatureErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"same erasure", `interface Foo<T> {
    fun foo(l: List<T>)
}
interface Bar<T> {
    fun foo(l: List<T>)
}
class Baz(f: Foo<String>, b: Bar<Int>) : Foo<String> by f, Bar<Int> by b
`, []string{"7:CONFLICTING_JVM_DECLARATIONS"}},
		{"bridges", `interface B1<T> { fun foo(t: T): T }
interface B2<K> { fun foo(t: K): K }
class T3(val a: B1<Int>, val b: B2<Number>): B1<Int> by a, B2<Number> by b
`, []string{"3:CONFLICTING_INHERITED_JVM_DECLARATIONS"}},
		{"accidental override", `interface B1<T> { fun foo(t: T): T }
interface B2<K> { fun foo(t: K): K }
class T4(val a: B1<Int>, val b: B2<Any>): B1<Int> by a, B2<Any> by b
`, []string{"3:ACCIDENTAL_OVERRIDE"}},
		{"same member", `interface B1<T> { fun foo(t: T): T }
interface B2<K> { fun foo(t: K): K }
class T5(val a: B1<Int>, val b: B2<Int>): B1<Int> by a, B2<Int> by b
class T6<T>(val a: B1<T>, val b: B2<T>): B1<T> by a, B2<T> by b {
    override fun foo(t: T): T = t
}
`, []string{"3:MANY_IMPL_MEMBER_NOT_IMPLEMENTED"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkErrorNames(t, tc.src); strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("errors %v, want %v", got, tc.want)
			}
		})
	}
}

package check

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
)

// companionOptions turns on companion blocks and companion extensions,
// in a compilation that isn't multiplatform, as the driver's.
var companionOptions = Options{
	Features:         langfeat.Set(0).With(langfeat.CompanionBlocks, true).With(langfeat.CompanionExtensions, true),
	NotMultiplatform: true,
}

// checkErrorNamesWith checks src against the standard library with opts
// and returns its errors, one "line:NAME" each, sorted.
func checkErrorNamesWith(t *testing.T, src string, opts Options) []string {
	t.Helper()
	lib, err := classpath.FindStdlib()
	if err != nil {
		t.Skip(err)
	}
	jdk, err := classpath.FindJDK()
	if err != nil {
		t.Skip(err)
	}
	cp, err := classpath.Open(jdk, []string{lib})
	if err != nil {
		t.Fatal(err)
	}
	f, errs := syntax.Parse("t.kt", src)
	if len(errs) > 0 {
		t.Fatal(errs[0])
	}
	ds, err := CheckOptions(context.Background(), []*syntax.File{f}, NewLibrary(cp), 1, nil, opts)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range ds {
		if !d.IsWarning() {
			got = append(got, fmt.Sprintf("%d:%s", d.Pos.Line, d.Name))
		}
	}
	sort.Strings(got)
	return got
}

// TestCompanionErrorNames checks the errors of companion blocks and of
// calls by a class's name through invoke operators, with companion
// blocks on.
func TestCompanionErrorNames(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		// KT-82456: a class or companion deprecated with level HIDDEN
		// has no invoke operator for a call by its name. Where its
		// constructors can't be called, a class of the name further out
		// is, else the constructor is invisible.
		// A companion block's member and a companion extension take no
		// receiver: type arguments or a ? on the left side of a
		// reference to one are an error, an outer class's too.
		{"block member references with type arguments", `
class G<A> {
    companion { fun foo() { } }
    inner class Inner {
        companion { fun bar() { } }
    }
    fun test() {
        Inner::bar
        G<Int>.Inner::bar
    }
}
class NG
companion fun NG.ext() { }
typealias TAtoNG = NG?
fun test() {
    G::foo
    G<*>::foo
    G?::foo
    NG::ext
    NG?::ext
    TAtoNG::ext
    G<Int, Int>::foo
}
`, []string{
			"17:INVALID_QUALIFIER_IN_LHS_OF_CALLABLE_REFERENCE_TO_STATIC_ERROR",
			"18:WRONG_NUMBER_OF_TYPE_ARGUMENTS", // G?::foo: the type G misses its argument
			"20:INVALID_QUALIFIER_IN_LHS_OF_CALLABLE_REFERENCE_TO_STATIC_ERROR",
			"22:WRONG_NUMBER_OF_TYPE_ARGUMENTS",
			"9:INVALID_QUALIFIER_IN_LHS_OF_CALLABLE_REFERENCE_TO_STATIC_ERROR",
		}},
		{"hidden invoke gives way", `
class C2

class Outer {
    class C2 private constructor() {
        @Deprecated("", level = DeprecationLevel.HIDDEN)
        companion object {
            operator fun invoke() { }
        }
    }

    fun test() {
        C2()
    }
}
`, nil},
		{"hidden invoke without another class", `
@Deprecated("", level = DeprecationLevel.HIDDEN)
object O {
    operator fun invoke() { }
}

@Deprecated("", level = DeprecationLevel.HIDDEN)
class B private constructor() {
    companion {
        operator fun invoke() { }
    }
}

class C private constructor() {
    @Deprecated("", level = DeprecationLevel.HIDDEN)
    companion object {
        operator fun invoke() { }
    }
}

interface I {
    @Deprecated("", level = DeprecationLevel.HIDDEN)
    companion object {
        operator fun invoke() { }
    }
}

fun test() {
    O()
    B()
    C()
    I()
}
`, []string{"29:UNRESOLVED_REFERENCE", "30:DEPRECATION_ERROR", "30:INVISIBLE_REFERENCE", "31:INVISIBLE_REFERENCE", "32:UNRESOLVED_REFERENCE"}},
		// The deprecation of a class whose companion block's invoke a
		// call by its name calls, and of a typealias whose object's.
		{"deprecations of implicit invokes", `
@Deprecated("", level = DeprecationLevel.ERROR)
class B private constructor() {
    companion {
        operator fun invoke() { }
    }
}

object Obj {
    operator fun invoke() { }
}

@Deprecated("", level = DeprecationLevel.ERROR)
typealias TObj = Obj

fun test() {
    B()
    TObj()
}
`, []string{"17:DEPRECATION_ERROR", "18:DEPRECATION_ERROR"}},
		// An interface's companion's invoke operator, as I() calls it.
		{"interface companion invoke", `
interface I {
    companion object {
        operator fun invoke(): Int = 1
    }
}

class Outer {
    interface J {
        companion object {
            operator fun invoke(): Int = 1
        }
    }

    fun test() = J() + I()
}

fun test() = I() + Outer.J()
`, nil},
		// expect and actual on a companion block's members, and an expect
		// function without a body, whose class needs one.
		{"block member expect", `
class C {
    companion {
        expect fun f(): String
        actual fun g() {}
        expect val x: String
        var y = 1
            internal set
    }
}
`, []string{"4:NON_ABSTRACT_FUNCTION_WITH_NO_BODY", "4:NOT_A_MULTIPLATFORM_COMPILATION", "4:WRONG_MODIFIER_TARGET", "5:NOT_A_MULTIPLATFORM_COMPILATION", "6:NOT_A_MULTIPLATFORM_COMPILATION", "6:WRONG_MODIFIER_TARGET"}},
		// An interface's companion block's properties are fields, which
		// @JvmField may make public only if all the properties of its
		// companion blocks and companion object are public vals with it.
		{"interface block @JvmField", `
interface I1 {
    companion {
        @JvmField
        val x = 1
        @JvmField
        val y = 1
    }
}

interface I2 {
    companion {
        @JvmField
        val x = 1
    }
    companion object {
        val y = 1
    }
}

interface I3 {
    companion {
        @JvmField
        private val x = 1
    }
}
`, []string{"13:INAPPLICABLE_JVM_FIELD", "23:INAPPLICABLE_JVM_FIELD", "23:INAPPLICABLE_JVM_FIELD"}},
		// A companion block's static clashes with a superclass's static
		// of the same JVM signature but another Kotlin one, and with
		// the overloads kotlinc adds, but hides one of the same Kotlin
		// signature, also an instance member's.
		{"block statics' accidental overrides", `
open class A {
    fun member(x: List<Int>) {}
    companion {
        fun same(x: List<Int>) {}
        fun other(x: List<Int>) {}
        fun overloads(x: List<Int>) {}
    }
}

class B : A() {
    companion {
        fun member(x: List<Int>) {}
        fun same(x: List<Int>) {}
        fun other(x: List<String>) {}
        @JvmOverloads
        fun overloads(x: List<Int>, y: Int = 0) {}
    }
}
`, []string{"15:ACCIDENTAL_OVERRIDE", "17:ACCIDENTAL_OVERRIDE"}},
		// A companion block's property read before its initializer runs,
		// in the class's static initializer, after an enum's entries.
		{"block property initialization order", `
class C {
    companion {
        val a = b
        val b = 1
        val c = d
        const val d = 1
        const val e = f
        const val f = 1
        val g = 1
        const val h = g
    }
}

enum class E(val s: String) {
    A(x),
    B(y);

    companion {
        val x: String = B.name
        val y: String get() = A.name
    }
}
`, []string{"11:NON_CONST_VAL_USED_IN_CONSTANT_EXPRESSION", "16:UNINITIALIZED_VARIABLE", "4:UNINITIALIZED_VARIABLE", "8:UNINITIALIZED_VARIABLE"}},
		// An extension member of a companion block, from its context
		// parameters, whose initializer is an error too.
		{"block extension members", `
class C1
class E

class A {
    companion {
        context(c1: C1)
        val E.a: Int = 42
    }
}
`, []string{"7:COMPANION_BLOCK_MEMBER_EXTENSION", "7:CONTEXT_PARAMETERS_WITH_BACKING_FIELD", "8:EXTENSION_PROPERTY_WITH_BACKING_FIELD"}},
		// An import names a block extension member, which kotlinc
		// resolves, though it is an error itself and the import
		// doesn't make it callable.
		{"import of a block extension member", `
package test

import test.MyColor.EXT
import test.MyColor.MISSING

class MyColor(val name: String) {
    companion {
        val MyColor.EXT: MyColor get() = MyColor("ext")
    }
}

val c: MyColor = EXT
`, []string{"13:UNRESOLVED_REFERENCE", "5:UNRESOLVED_IMPORT", "9:COMPANION_BLOCK_MEMBER_EXTENSION"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkErrorNamesWith(t, tc.src, companionOptions)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

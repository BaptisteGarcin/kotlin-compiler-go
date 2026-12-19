package check

import (
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// TestWrittenAnyErrorNames checks a supertype list that names Any,
// which K2 checks as any other superclass, though the class's superclass
// is the default one: it has a constructor to call
// (SUPERTYPE_NOT_INITIALIZED), isn't an interface to delegate to or for
// an enum class to extend, and a record or a value class can't extend it
// (testsWithJava17/fullValueClasses/javaRecord.kt).
func TestWrittenAnyErrorNames(t *testing.T) {
	src := `class X : Any
class X2(val a: Int) : Any
class X3 : Any()
class Y : Any { constructor() : super() }
enum class E : Any { A }
annotation class An : Any
class Z(val o: Any) : Any by o
class W : Any, Comparable<W> { override fun compareTo(other: W) = 0 }
object O : Any
fun f() { val o = object : Any {} }
interface I : Any
@JvmRecord
data class R(val x: Int) : Any
@JvmRecord
data class R2(val x: Int) : Any()
@JvmInline
value class V(val x: Int) : Any
`
	want := []string{
		"1:SUPERTYPE_NOT_INITIALIZED",
		"2:SUPERTYPE_NOT_INITIALIZED",
		"5:CLASS_IN_SUPERTYPE_FOR_ENUM",
		"6:SUPERTYPES_FOR_ANNOTATION_CLASS",
		"7:DELEGATION_NOT_TO_INTERFACE", "7:SUPERTYPE_NOT_INITIALIZED",
		"8:SUPERTYPE_NOT_INITIALIZED",
		"9:SUPERTYPE_NOT_INITIALIZED",
		"10:SUPERTYPE_NOT_INITIALIZED",
		"11:INTERFACE_WITH_SUPERCLASS",
		"13:JVM_RECORD_EXTENDS_CLASS", "13:SUPERTYPE_NOT_INITIALIZED",
		"15:JVM_RECORD_EXTENDS_CLASS",
		"17:SUPERTYPE_NOT_INITIALIZED", "17:VALUE_CLASS_CANNOT_EXTEND_CLASSES",
	}
	slices.Sort(want)
	if got := checkErrorNamesWith(t, src, Options{JVMTarget: 61}); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("errors\n%v\nwant\n%v", got, want)
	}
	// A full value class's.
	full := Options{JVMTarget: 61, Features: langfeat.Set(0).With(langfeat.FullValueClasses, true)}
	want = []string{"1:SUPERTYPE_NOT_INITIALIZED", "1:VALUE_CLASS_CANNOT_EXTEND_IDENTITY_CLASSES"}
	if got := checkErrorNamesWith(t, "value class V(val x: Int) : Any\n", full); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("errors\n%v\nwant\n%v", got, want)
	}
}

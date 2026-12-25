package driver

import (
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// TestValueClassInherited compiles testdata/run/valueInheritedCalls.kt
// with kotlinc and kc and compares, in each method, the calls: callers
// holding a value class's value call the members it inherits from
// Kotlin interfaces, and Any's toString and hashCode, through the
// class's static methods, without boxing it, as kotlinc does in its
// default -jvm-default=enable mode.
func TestValueClassInherited(t *testing.T) {
	describe := func(_ string, in classfile.Insn) string {
		switch in.Op {
		case classfile.INVOKESTATIC, classfile.INVOKEVIRTUAL, classfile.INVOKESPECIAL, classfile.INVOKEINTERFACE:
			switch in.Owner {
			case "java/lang/StringBuilder", "kotlin/jvm/internal/Intrinsics", "java/io/PrintStream":
				return "" // concatenation and parameter checks, of their own tests
			}
			return in.Owner + "." + in.Name + in.Desc
		}
		return ""
	}
	compareShapesIn(t, []string{"../../testdata/run/valueInheritedCalls.kt"}, "1.8", "valueinherited.golden", describe, nil, true)
}

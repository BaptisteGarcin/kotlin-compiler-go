package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/codegen"
)

// nullAssertionsSrc has the null checks that kotlinc's
// -Xno-param-assertions, -Xno-call-assertions and -Xno-receiver-assertions
// leave out: parameters', values of platform types (of the JDK's
// methods) used as non-null ones, those passed as extension receivers,
// and those of the standard library's functions that kc stands in for.
const nullAssertionsSrc = `
fun String.ext(): Int = length
class C(val x: String) {
    fun m(y: String, u: Unit) = y
    var v: String = ""
    private fun priv(z: String) = z
}
fun platform(): String = System.getProperty("a")
fun local(): Int { val p = System.getProperty("a"); return p.ext() }
fun recv() = System.getProperty("a").ext()
fun implicitRecv() = with(System.getProperty("a")) { ext() }
fun builtinRecv() = System.getProperty("a").uppercase()
fun unboxed(): Int = Integer.getInteger("a") + 1
fun member() = System.getProperty("a").length
fun safe() = System.getProperty("a")?.ext()
fun cast(s: String): Any = s as CharSequence
fun eq(a: Any?, b: Any?) = a == b
data class D(val a: String, val b: Any?)
`

// TestNullAssertions compiles nullAssertionsSrc with kotlinc and kc, with
// each of the flags and without, and compares the null checks of each
// method.
func TestNullAssertions(t *testing.T) {
	describe := func(_ string, in classfile.Insn) string {
		switch {
		case in.Op != classfile.INVOKESTATIC:
		case in.Owner == "kotlin/jvm/internal/Intrinsics" && (strings.HasPrefix(in.Name, "check") || in.Name == "areEqual"):
			return in.Name
		case in.Owner == "java/util/Objects":
			return "Objects." + in.Name
		}
		return ""
	}
	for _, flags := range [][]string{nil, {"-Xno-param-assertions"}, {"-Xno-call-assertions"}, {"-Xno-receiver-assertions"}} {
		t.Run(strings.Join(append([]string{"default"}, flags...)[min(len(flags), 1):], ","), func(t *testing.T) {
			var a codegen.Assertions
			a.NoParam = slices.Contains(flags, "-Xno-param-assertions")
			a.NoCall = slices.Contains(flags, "-Xno-call-assertions")
			a.NoReceiver = slices.Contains(flags, "-Xno-receiver-assertions")
			compareChecks(t, nullAssertionsSrc, flags, a, describe, map[string]bool{
				// kc's lambda takes an Object; kotlinc's a String.
				"AKt.implicitRecv$lambda$0": true,
			})
		})
	}
}

// assertSrc calls assert in the places that -Xassertions=jvm gives
// $assertionsDisabled fields: a file's functions and lambdas, classes,
// objects, companions, nested, inner and local classes.
const assertSrc = `
fun top(x: Int) { assert(x > 0) }
fun topMsg(x: Int) { assert(x > 0) { "bad $x" } }
fun lazyMsg(x: Int, m: () -> Any) { assert(x > 0, m) }
class K {
    fun m(x: Int) { assert(x > 0) }
    companion object { fun c(x: Int) { assert(x > 0) } }
    inner class In { fun i(x: Int) { assert(x > 0) } }
    class N { fun n(x: Int) = run { assert(x > 0) } }
}
object O { fun o(x: Int) { assert(x > 0) } }
fun lam() = { x: Int -> assert(x > 0) }
fun local(x: Int) { class L { fun l() { assert(x > 0) } }; L().l() }
`

// TestAssertionsMode compiles assertSrc with kotlinc and kc with each
// -Xassertions mode, and compares how each method checks assertions and
// the $assertionsDisabled fields of the classes.
func TestAssertionsMode(t *testing.T) {
	describe := func(_ string, in classfile.Insn) string {
		switch {
		case in.Op == classfile.GETSTATIC && (in.Name == "$assertionsDisabled" || in.Owner == "kotlin/_Assertions"):
			return "get " + in.Owner + "." + in.Name
		case in.Op == classfile.PUTSTATIC && in.Name == "$assertionsDisabled":
			return "put " + in.Owner + "." + in.Name
		case in.Op == classfile.INVOKEVIRTUAL && in.Name == "desiredAssertionStatus":
			return "desiredAssertionStatus"
		case in.Op == classfile.LDC && in.Const == classfile.ConstClass:
			return "ldc " + in.Class
		case in.Op == classfile.NEW && in.Class == "java/lang/AssertionError":
			return "new AssertionError"
		case in.Op == classfile.INVOKEINTERFACE && in.Name == "invoke":
			return "invoke"
		}
		return ""
	}
	for _, mode := range []string{codegen.AssertLegacy, codegen.AssertJVM, codegen.AssertAlwaysEnable, codegen.AssertAlwaysDisable} {
		t.Run(mode, func(t *testing.T) {
			compareChecks(t, assertSrc, []string{"-Xassertions=" + mode}, codegen.Assertions{Mode: mode}, describe, map[string]bool{
				// kc's lambda takes an Object; kotlinc's an int.
				"AKt.lam$lambda$0": true,
			})
		})
	}
}

// compareChecks compiles src, as A.kt, with kotlinc and its flags and
// with kc and assertions, and reports the methods that describe
// describes otherwise, by class and name, but those of skip.
func compareChecks(t *testing.T, src string, flags []string, assertions codegen.Assertions, describe func(string, classfile.Insn) string, skip map[string]bool) {
	t.Helper()
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	kotlinc, err := exec.LookPath("kotlinc")
	if err != nil {
		t.Skip("kotlinc not found on PATH")
	}
	path := filepath.Join(t.TempDir(), "A.kt")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	kotlincOut, kcOut := t.TempDir(), t.TempDir()
	args := append(append([]string{"-nowarn", "-d", kotlincOut}, flags...), path)
	if out, err := compileKotlinc(t, kotlinc, nil, args...); err != nil {
		t.Fatalf("kotlinc: %v\n%s", err, out)
	}
	if err := Compile([]string{path}, Options{Jobs: runtime.NumCPU(), ClassPath: []string{lib}, OutDir: kcOut, Assertions: assertions}); err != nil {
		t.Fatalf("compile: %v", err)
	}
	fields := func(data []byte) string {
		info, err := classfile.Parse(data)
		if err != nil {
			return err.Error()
		}
		for _, f := range info.Fields {
			if f.Name == "$assertionsDisabled" {
				return "$assertionsDisabled"
			}
		}
		return ""
	}
	want, wantClasses := codeShapes(t, kotlincOut, describe, fields)
	got, gotClasses := codeShapes(t, kcOut, describe, fields)
	for name, w := range want {
		g, ok := got[name]
		if skip[strings.SplitN(name, "(", 2)[0]] || !ok && len(w) == 0 {
			continue
		}
		if !ok {
			t.Errorf("%s: kc has no such method; kotlinc: %v", name, w)
			continue
		}
		if !slices.Equal(g, w) {
			t.Errorf("%s:\n kc:      %v\n kotlinc: %v", name, g, w)
		}
	}
	for name, w := range wantClasses {
		if gotClasses[name] != w {
			t.Errorf("class %s: kc %q, kotlinc %q", name, gotClasses[name], w)
		}
	}
	for name, g := range gotClasses {
		if wantClasses[name] != g {
			t.Errorf("class %s: kc %q, kotlinc %q", name, g, wantClasses[name])
		}
	}
}

package driver

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestHiddenLibraryExtProp checks that an explicitly imported extension
// property of the class path that is deprecated with level HIDDEN isn't
// a candidate, as in kotlinc: the Analysis API's KaSymbolProviderKt
// keeps hidden copies of the KtDeclaration.symbol that moved to
// SymbolByPsiKt, of the same package and signature, and import
// org.jetbrains.kotlin.analysis.api.symbols.symbol reads the new one.
func TestHiddenLibraryExtProp(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(tmp, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := write("lib/old.kt", `package lib
class Session
open class Decl
@Deprecated("moved", level = DeprecationLevel.HIDDEN)
context(s: Session) val Decl.symbol: String get() = "old"
`)
	moved := write("lib/new.kt", `package lib
context(s: Session) val Decl.symbol: String get() = "new"
`)
	libOut := filepath.Join(tmp, "libout")
	if err := Compile([]string{old, moved}, Options{OutDir: libOut, Jobs: 1, ClassPath: []string{lib}}); err != nil {
		t.Fatalf("compile library: %v", err)
	}
	app := write("app/main.kt", `import lib.Decl
import lib.Session
import lib.symbol

fun main() {
    with(Session()) { println(Decl().symbol) }
}
`)
	out := filepath.Join(tmp, "out")
	if err := Compile([]string{app}, Options{OutDir: out, Jobs: 1, ClassPath: []string{lib, libOut}}); err != nil {
		t.Fatalf("compile: %v", err)
	}
	cmd := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", strings.Join([]string{out, libOut, lib}, string(os.PathListSeparator)), "MainKt")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("java: %v\n%s", err, stderr.String())
	}
	if got := stdout.String(); got != "new\n" {
		t.Errorf("output %q, want %q", got, "new\n")
	}
}

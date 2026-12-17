package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStdlibChar checks Char calls with the standard library, whose
// Char(code: UShort) and Char(code: Int) are functions beside Char's
// private constructor: Char(u) of a UShort compiles, and Char() is the
// constructor's, which it can't access, as in K2.
func TestStdlibChar(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	compile := func(src string) error {
		path := filepath.Join(t.TempDir(), "a.kt")
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return Compile([]string{path}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}})
	}
	if err := compile(`fun f(): String = "" + Char(65) + Char(66.toUShort())
`); err != nil {
		t.Errorf("Char(code: UShort): %v", err)
	}
	if err := compile(`fun f() = Char()
`); err == nil || !strings.Contains(err.Error(), "it is private in 'kotlin/Char'") {
		t.Errorf("Char(): got %v, want the private constructor's error", err)
	}
}

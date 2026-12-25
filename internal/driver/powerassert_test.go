package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestPowerAssert compares the messages of the power-assert plugin with
// those of a program that kotlinc 2.5.0 compiled with its own.
func TestPowerAssert(t *testing.T) {
	lib := stdlib()
	java, _ := exec.LookPath("java")
	if lib == "" || java == "" {
		t.Skip("kotlin-stdlib.jar or java not found: set KOTLIN_HOME and PATH")
	}
	want, err := os.ReadFile("testdata/powerassert/t.txt")
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	opts := Options{OutDir: out, Jobs: 1, ClassPath: []string{lib}, PowerAssert: []string{"kotlin.assert", "kotlin.require", "kotlin.check", "kotlin.requireNotNull"}}
	if _, err := CompileWarnings([]string{filepath.Join("testdata", "powerassert", "t.kt")}, opts); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-ea", "-Dstdout.encoding=UTF-8", "-cp", out+string(os.PathListSeparator)+lib, "TKt")
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, got)
	}
	if string(got) != string(want) {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

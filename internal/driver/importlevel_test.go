package driver

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestExplicitImportsOneLevel checks that a name imported explicitly as
// static methods of a Java class and as Kotlin functions, of the class
// path or of the program, calls the most specific of them all, as
// kotlinc does: explicit imports are one level of scope. The Kotlin
// functions here are more specific, and the Java ones are called where
// only they take the arguments, as assertj's Assertions.assertThat next
// to detekt's assertThat(List<Finding>).
func TestExplicitImportsOneLevel(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	javac, err := exec.LookPath("javac")
	if err != nil {
		t.Skip("javac not found on PATH")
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
	jsrc := write("j/j/A.java", `package j;
import java.util.List;
public class A {
    public static <E> String one(List<? extends E> l) { return "java one"; }
    public static <T> String two(T t) { return "java two"; }
    public static String three(Object o) { return "java three"; }
}
`)
	jout := filepath.Join(tmp, "jout")
	if out, err := exec.Command(javac, "-d", jout, jsrc).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	klib := write("k/k.kt", `package k
class F
fun one(l: List<F>) = "kotlin one"
fun two(f: F?) = "kotlin two"
`)
	kout := filepath.Join(tmp, "kout")
	if err := Compile([]string{klib}, Options{OutDir: kout, Jobs: 1, ClassPath: []string{lib, jout}}); err != nil {
		t.Fatalf("compile library: %v", err)
	}
	own := write("app/own.kt", `package own
fun three(f: k.F) = "own three"
`)
	app := write("app/main.kt", `import j.A.one
import j.A.two
import j.A.three
import k.F
import k.one
import k.two
import own.three

fun main() {
    val l = listOf(F())
    val a: String = one(l)
    val b: String = two(F())
    val c: String = three(F())
    println(listOf(a, b, c, one(listOf("s")), two("s"), three("s")).joinToString())
}
`)
	out := filepath.Join(tmp, "out")
	if err := Compile([]string{app, own}, Options{OutDir: out, Jobs: 1, ClassPath: []string{lib, jout, kout}}); err != nil {
		t.Fatalf("compile: %v", err)
	}
	cmd := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", strings.Join([]string{out, kout, jout, lib}, string(os.PathListSeparator)), "MainKt")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("java: %v\n%s", err, stderr.String())
	}
	const want = "kotlin one, kotlin two, own three, java one, java two, java three\n"
	if got := stdout.String(); got != want {
		t.Errorf("output %q, want %q", got, want)
	}
}

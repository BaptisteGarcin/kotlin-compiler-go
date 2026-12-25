package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestStabilityConfig reads the $stable fields that classes get with the
// Compose plugin's stability configuration files: 0 if stable, else 8.
func TestStabilityConfig(t *testing.T) {
	lib := stdlib()
	java, _ := exec.LookPath("java")
	if lib == "" || java == "" {
		t.Skip("kotlin-stdlib.jar or java not found: set KOTLIN_HOME and PATH")
	}
	src := filepath.Join(t.TempDir(), "t.kt")
	if err := os.WriteFile(src, []byte(`package p
class Mutable { var x = 1 }
class ByName(val m: java.time.Instant)
class ByWildcard(val m: java.util.concurrent.atomic.AtomicInteger)
class ListOfStable(val l: List<String>)
class ListOfUnstable(val l: List<Thread>)
interface Base
class Derived : Base { var y = 1 }
fun main() = print(listOf("Mutable", "ByName", "ByWildcard", "ListOfStable", "ListOfUnstable", "Derived").joinToString { "$it=" + Class.forName("p.$it").getField("\$stable").getInt(null) })
`), 0o666); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		configs []string
		want    string
	}{
		{nil, "Mutable=8, ByName=8, ByWildcard=8, ListOfStable=8, ListOfUnstable=8, Derived=8"},
		{[]string{"java.time.Instant\njava.util.concurrent.**\n", "kotlin.collections.List<*>\np.Base\n"},
			"Mutable=8, ByName=0, ByWildcard=0, ListOfStable=0, ListOfUnstable=8, Derived=0"},
	} {
		out := t.TempDir()
		opts := Options{OutDir: out, Jobs: 1, ClassPath: []string{lib}, JavaTypes: true, Compose: true, StabilityConfigs: tc.configs}
		if _, err := CompileWarnings([]string{src}, opts); err != nil {
			t.Fatal(err)
		}
		got, err := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", out+string(os.PathListSeparator)+lib, "p.TKt").CombinedOutput()
		if err != nil || string(got) != tc.want {
			t.Errorf("%q: got %s (%v), want %s", tc.configs, got, err, tc.want)
		}
	}
}

// TestParcelizeAnnotation gives a class annotated with an annotation of
// the program's, which the parcelize plugin's additionalAnnotation names,
// its Parcelable members.
func TestParcelizeAnnotation(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	dir := t.TempDir()
	var files []string
	for name, text := range map[string]string{
		"Parcelable.java": `package android.os; public interface Parcelable { int describeContents(); void writeToParcel(Parcel p, int flags); interface Creator<T> { T createFromParcel(Parcel p); T[] newArray(int n); } }`,
		"Parcel.java":     `package android.os; public class Parcel { public void writeInt(int i) {} public int readInt() { return 0; } }`,
		"t.kt":            "package app\nimport common.CommonParcelize\n@CommonParcelize class K(val a: Int) : android.os.Parcelable\nfun f(k: K) = k.describeContents()\n",
		"c.kt":            "package common\nannotation class CommonParcelize\n",
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
		files = append(files, p)
	}
	opts := Options{OutDir: filepath.Join(dir, "out"), Jobs: 1, ClassPath: []string{lib}, JavaTypes: true, Parcelize: true}
	if _, err := CompileWarnings(files, opts); err == nil {
		t.Error("the class compiles without the option")
	}
	opts.ParcelizeAnnotations = []string{"common.CommonParcelize"}
	if _, err := CompileWarnings(files, opts); err != nil {
		t.Error(err)
	}
}

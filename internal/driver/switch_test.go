package driver

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// codeShapes returns, for each method of the class files in dir, by
// Class.name+desc, what describe makes of its instructions, and, for
// each class, by its name, what describeClass makes of it, if not "".
func codeShapes(t *testing.T, dir string, describe func(string, classfile.Insn) string, describeClass func(data []byte) string) (map[string][]string, map[string]string) {
	t.Helper()
	methods, classes := map[string][]string{}, map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".class") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := classfile.Parse(data)
		if err != nil {
			return err
		}
		if describeClass != nil {
			if s := describeClass(data); s != "" {
				classes[info.Name] = s
			}
		}
		ms, err := classfile.ReadMethods(data)
		if err != nil {
			return err
		}
		for _, m := range ms {
			if m.Code == nil {
				continue
			}
			insns, err := m.Decode()
			if err != nil {
				return fmt.Errorf("%s.%s%s: %v", info.Name, m.Name, m.Desc, err)
			}
			var out []string
			for _, in := range insns {
				if s := describe(info.Name, in); s != "" {
					out = append(out, s)
				}
			}
			methods[info.Name+"."+m.Name+m.Desc] = out
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return methods, classes
}

// compareShapes compiles srcs with kotlinc and kc for JVM target, and
// reports the methods and classes whose shapes differ, but for those
// golden lists, by name, in testdata/golden.
func compareShapes(t *testing.T, srcs []string, target, golden string, describe func(string, classfile.Insn) string, describeClass func([]byte) string) {
	t.Helper()
	compareShapesIn(t, srcs, target, golden, describe, describeClass, false)
}

// compareShapesIn is compareShapes, with kc compiling as kotlinc's
// default -jvm-default=enable if enable is set, and else as
// no-compatibility, the driver's default.
func compareShapesIn(t *testing.T, srcs []string, target, golden string, describe func(string, classfile.Insn) string, describeClass func([]byte) string, enable bool) {
	t.Helper()
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	kotlinc, err := exec.LookPath("kotlinc")
	if err != nil {
		t.Skip("kotlinc not found on PATH")
	}
	allowed := map[string]bool{}
	if golden != "" {
		data, err := os.ReadFile(filepath.Join("../../testdata", golden))
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(data), "\n") {
			if l != "" && !strings.HasPrefix(l, "#") {
				allowed[strings.Fields(l)[0]] = true
			}
		}
	}
	kotlincOut, kcOut := t.TempDir(), t.TempDir()
	args := append([]string{"-nowarn", "-jvm-target", target, "-d", kotlincOut}, srcs...)
	if out, err := compileKotlinc(t, kotlinc, nil, args...); err != nil {
		t.Fatalf("kotlinc: %v\n%s", err, out)
	}
	if err := Compile(srcs, Options{Jobs: runtime.NumCPU(), ClassPath: []string{lib}, OutDir: kcOut, JVMTarget: target, JVMDefaultCompat: enable}); err != nil {
		t.Fatalf("compile: %v", err)
	}
	want, wantClasses := codeShapes(t, kotlincOut, describe, describeClass)
	got, gotClasses := codeShapes(t, kcOut, describe, describeClass)
	used := map[string]bool{}
	check := func(name, g, w string) {
		if g == w {
			return
		}
		if allowed[name] {
			used[name] = true
			return
		}
		t.Errorf("%s:\n kc:      %s\n kotlinc: %s", name, g, w)
	}
	names := func(m map[string][]string) []string {
		var out []string
		for n := range m {
			out = append(out, n)
		}
		slices.Sort(out)
		return out
	}
	for _, name := range names(want) {
		if g, ok := got[name]; ok {
			check(name, strings.Join(g, "; "), strings.Join(want[name], "; "))
		}
	}
	for name, w := range wantClasses {
		check(name, gotClasses[name], w)
	}
	for name, g := range gotClasses {
		if _, ok := wantClasses[name]; !ok {
			check(name, g, "")
		}
	}
	for name := range allowed {
		if !used[name] {
			t.Errorf("%s: listed in %s, but kc and kotlinc agree", name, golden)
		}
	}
}

// TestWhenSwitches compiles testdata/switch with kotlinc and kc and
// compares, in each method, the tableswitch and lookupswitch instructions
// and the $WhenMappings arrays read, and the $WhenMappings classes: their
// arrays, and the entries each maps, in order.
func TestWhenSwitches(t *testing.T) {
	srcs := append(sources(t, "../../testdata/switch"), "../../testdata/switch/JEnum.java")
	describe := func(cls string, in classfile.Insn) string {
		switch {
		case in.Op == classfile.TABLESWITCH:
			return fmt.Sprintf("tableswitch %d..%d", in.Keys[0], in.Keys[len(in.Keys)-1])
		case in.Op == classfile.LOOKUPSWITCH:
			return fmt.Sprintf("lookupswitch %v", in.Keys)
		case in.Op == classfile.GETSTATIC && strings.HasSuffix(in.Owner, "$WhenMappings"):
			return "mapping " + in.Owner + "." + in.Name
		case in.Op == classfile.GETSTATIC && !strings.HasPrefix(in.Owner, "java/") && in.Desc == "L"+in.Owner+";" && strings.HasSuffix(cls, "$WhenMappings"):
			return "entry " + in.Name
		case in.Op == classfile.PUTSTATIC && strings.HasSuffix(in.Owner, "$WhenMappings"):
			return "store " + in.Name
		}
		return ""
	}
	describeClass := func(data []byte) string {
		info, err := classfile.Parse(data)
		if err != nil || !strings.HasSuffix(info.Name, "$WhenMappings") {
			return ""
		}
		var fields []string
		for _, f := range info.Fields {
			fields = append(fields, fmt.Sprintf("%#x %s %s", f.Access, f.Name, f.Desc))
		}
		inner := ""
		if info.Inner != nil {
			inner = fmt.Sprintf(" inner %s %#x", info.Inner.Outer, info.Inner.Access)
		}
		return fmt.Sprintf("%#x%s %s", info.Access, inner, strings.Join(fields, ", "))
	}
	for _, target := range []string{"1.8", "17"} {
		t.Run(target, func(t *testing.T) {
			compareShapes(t, srcs, target, "switch.golden", describe, describeClass)
		})
	}
	t.Run("run", func(t *testing.T) {
		compareShapes(t, []string{"../../testdata/run/stdlibWhenSwitches.kt"}, "1.8", "", describe, describeClass)
	})
}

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

	"github.com/barteo/kotlin-compiler-go/internal/check"
	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/metadump"
)

// TestAllOpen compiles testdata/allopen/app with the all-open plugin's
// spring preset and the no-arg plugin's jpa one, against lib, which has
// their annotations. Its declarations, in the metadata and the class
// files, must match allopen.golden, kotlinc's with the plugins, and its
// output, of entities created without arguments, allopen.out. With kotlinc
// on PATH, whose plugins it has, the test also checks those two files.
// KC_UPDATE=1 writes them from it.
func TestAllOpen(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	const dir = "testdata/allopen"
	allOpen, noArg := check.AllOpenPresets["spring"], check.NoArgPresets["jpa"]
	compile := func(out, part string, cp ...string) error {
		return Compile(sources(t, filepath.Join(dir, part)), Options{OutDir: out, Jobs: runtime.NumCPU(), ClassPath: append([]string{lib}, cp...),
			AllOpen: allOpen, NoArg: noArg, JavaTypes: true})
	}
	java, _ := exec.LookPath("java")
	run := func(cp ...string) string {
		cmd := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", strings.Join(append(cp, lib), string(os.PathListSeparator)), "MainKt")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("java: %v\n%s", err, out)
		}
		return strings.ReplaceAll(string(out), "\r\n", "\n")
	}
	same := func(what, file, got string) {
		t.Helper()
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if w := strings.ReplaceAll(string(want), "\r\n", "\n"); w != got {
			t.Errorf("%s differs from %s:\n%s", what, filepath.Base(file), lineDiff(w, got))
		}
	}

	kotlinc, _ := exec.LookPath("kotlinc")
	plugins := filepath.Dir(lib)
	if _, err := os.Stat(filepath.Join(plugins, "allopen-compiler-plugin.jar")); err == nil && kotlinc != "" {
		refLib, refApp := t.TempDir(), t.TempDir()
		build := func(out, part, cp string) {
			args := []string{"-nowarn", "-Xplugin=" + filepath.Join(plugins, "allopen-compiler-plugin.jar"), "-Xplugin=" + filepath.Join(plugins, "noarg-compiler-plugin.jar"),
				"-P", "plugin:org.jetbrains.kotlin.allopen:preset=spring", "-P", "plugin:org.jetbrains.kotlin.noarg:preset=jpa", "-d", out}
			if cp != "" {
				args = append(args, "-cp", cp)
			}
			if out, err := compileKotlinc(t, kotlinc, nil, append(args, sources(t, filepath.Join(dir, part))...)...); err != nil {
				t.Fatalf("kotlinc %s: %v\n%s", part, err, out)
			}
		}
		build(refLib, "lib", "")
		build(refApp, "app", refLib)
		members := classMembers(t, refApp)
		if os.Getenv("KC_UPDATE") != "" {
			if err := os.WriteFile(dir+".golden", []byte(members), 0o666); err != nil {
				t.Fatal(err)
			}
			if java != "" {
				if err := os.WriteFile(dir+".out", []byte(run(refApp, refLib)), 0o666); err != nil {
					t.Fatal(err)
				}
			}
		}
		same("kotlinc's build", dir+".golden", members)
	}

	libOut, appOut := t.TempDir(), t.TempDir()
	if err := compile(libOut, "lib"); err != nil {
		t.Fatalf("compile lib: %v", err)
	}
	if err := compile(appOut, "app", libOut); err != nil {
		t.Fatalf("compile app: %v", err)
	}
	same("kc's build", dir+".golden", classMembers(t, appOut))
	if java != "" {
		same("the program's output", dir+".out", run(appOut, libOut))
	}
	checkErrors(t, sources(t, filepath.Join(dir, "errors")), compile(t.TempDir(), "errors", libOut))
}

// classMembers returns the Kotlin metadata of the classes in dir, and
// which of their methods Java can override, a line each: what subclasses
// made at run time see. Generated ones' flags, of which kotlinc's versions
// differ, are left out.
func classMembers(t *testing.T, dir string) string {
	t.Helper()
	lines, err := metadump.Dir(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, ".class") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		k, err := classfile.Parse(b)
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("class %s final=%t", k.Name, k.Access&classfile.AccFinal != 0))
		for _, m := range k.Methods {
			if m.Access&(classfile.AccSynthetic|classfile.AccStatic) == 0 {
				lines = append(lines, fmt.Sprintf("method %s.%s%s final=%t private=%t", k.Name, m.Name, m.Desc,
					m.Access&classfile.AccFinal != 0, m.Access&classfile.AccPrivate != 0))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n") + "\n"
}

// lineDiff returns the lines only in want, with -, and only in got, with +.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	var b strings.Builder
	for _, l := range w {
		if !slices.Contains(g, l) {
			b.WriteString("- " + l + "\n")
		}
	}
	for _, l := range g {
		if !slices.Contains(w, l) {
			b.WriteString("+ " + l + "\n")
		}
	}
	return b.String()
}

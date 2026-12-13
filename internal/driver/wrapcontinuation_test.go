package driver

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// The tests here compile testdata/wrapcontinuation/tails.kt and compare
// two things in the method bodies with kotlinc 2.5's:
//
//   - the calls of TailCallAsyncStackTraceEntryKt.wrapContinuation that
//     suspend functions in tail form make before their tail calls
//     (WrapContinuationForTailCallFunctions, KT-74051): the class, method,
//     file and line they pass, and the names of the variables in their
//     arrays;
//   - whether a suspend lambda's state machine checks the result
//     (ResultKt.throwOnFailure) before its dispatch, which kotlinc 2.5
//     does unless a suspension point is in a try, instead of at each
//     resume point.
//
// kotlinc.txt is kotlinc 2.5.0's. kc's state machines aren't laid
// out as kotlinc's (its dispatch is at the end), so only these are
// compared, not the bytes.

const wrapContinuationDir = "../../testdata/wrapcontinuation"

// TestWrapContinuation compiles tails.kt with kc: the calls and checks
// must be kotlinc.txt's, but for the differences differences.golden
// lists for tails.kt.
func TestWrapContinuation(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	out := t.TempDir()
	kcCompiler(lib)(t, out, nil, filepath.Join(wrapContinuationDir, "tails.kt"))
	runTails(t, out, lib)
	b, err := os.ReadFile(filepath.Join(wrapContinuationDir, "kotlinc.txt"))
	if err != nil {
		t.Fatal(err)
	}
	allowed := tailDifferences(t)
	seen := map[string]bool{}
	compareTails(t, strings.Split(strings.TrimSpace(string(b)), "\n"), dumpTails(t, out), allowed, seen)
	for d := range allowed {
		if strings.Contains(d, "tails/") && !seen[d] {
			t.Errorf("golden difference no longer seen: %s", d)
		}
	}
}

// runTails runs tails.kt, compiled to out, with the standard library lib
// and -Xverify:all: it must print tails.out.
func runTails(t *testing.T, out, lib string) {
	t.Helper()
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	want, err := os.ReadFile(filepath.Join(wrapContinuationDir, "tails.out"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(java, "-XX:-UsePerfData", "-Xverify:all", "-cp", out+string(os.PathListSeparator)+lib, "tails.TailsKt")
	cmd.Env = append(os.Environ(), "JAVA_TOOL_OPTIONS=", "_JAVA_OPTIONS=")
	got, err := cmd.Output()
	if err != nil {
		t.Fatalf("java: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("output mismatch\n%s", diff(string(want), string(got)))
	}
}

// TestWrapContinuationLive compiles tails.kt and the coroutine test
// programs with kc and with a kotlinc 2.5, the one KC_KOTLINC_25 names or
// else the one on PATH, and compares their calls and checks: they must
// differ only as differences.golden lists. kotlinc's for tails.kt must
// be kotlinc.txt's, which KC_UPDATE_WRAPCONTINUATION=1 rewrites.
func TestWrapContinuationLive(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	bin := os.Getenv("KC_KOTLINC_25")
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("kotlinc"); err != nil {
			t.Skip("KC_KOTLINC_25 isn't set and kotlinc isn't on PATH")
		}
	}
	if v, _ := kotlincID(bin); !strings.Contains(v, "kotlinc-jvm 2.5.") {
		t.Skipf("%s isn't kotlinc 2.5: %s", bin, v)
	}
	allowed := tailDifferences(t)
	var mu sync.Mutex
	seen := map[string]bool{}
	files := append([]string{filepath.Join(wrapContinuationDir, "tails.kt")}, coroutinePrograms()...)
	t.Run("programs", func(t *testing.T) {
		for _, f := range files {
			t.Run(filepath.Base(f), func(t *testing.T) {
				t.Parallel()
				cp := []string{lib}
				if strings.HasPrefix(filepath.Base(f), "stdlibCoroutines") {
					cp = append(cp, kotlinxCoroutines(lib))
				}
				kc, ref := t.TempDir(), t.TempDir()
				flags := kotlincFlags(f)
				opts := Options{OutDir: kc, Jobs: 1, ClassPath: cp}
				flagOptions(&opts, flags)
				if err := Compile([]string{f}, opts); err != nil {
					t.Fatal(err)
				}
				args := append(flags, "-nowarn", "-cp", strings.Join(cp, string(os.PathListSeparator)), "-d", ref, f)
				if out, err := compileKotlinc(t, bin, nil, args...); err != nil {
					t.Fatalf("kotlinc: %v\n%s", err, out)
				}
				want := dumpTails(t, ref)
				if filepath.Base(f) == "tails.kt" {
					golden := filepath.Join(wrapContinuationDir, "kotlinc.txt")
					if os.Getenv("KC_UPDATE_WRAPCONTINUATION") != "" {
						if err := os.WriteFile(golden, []byte(strings.Join(want, "\n")+"\n"), 0o644); err != nil {
							t.Fatal(err)
						}
					}
					b, err := os.ReadFile(golden)
					if err != nil {
						t.Fatal(err)
					}
					if g := strings.TrimSpace(string(b)); g != strings.Join(want, "\n") {
						t.Errorf("kotlinc's calls and checks:\n%s\nwant kotlinc.txt's:\n%s", strings.Join(want, "\n"), g)
					}
				}
				s := map[string]bool{}
				compareTails(t, want, dumpTails(t, kc), allowed, s)
				mu.Lock()
				maps.Copy(seen, s)
				mu.Unlock()
			})
		}
	})
	if t.Failed() {
		return
	}
	for d := range allowed {
		if !seen[d] {
			t.Errorf("golden difference no longer seen: %s", d)
		}
	}
}

// tailDifferences returns the differences between kc's lines of
// dumpTails and kotlinc's that differences.golden lists: "- " lines are
// kotlinc's, "+ " lines kc's.
func tailDifferences(t *testing.T) map[string]bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(wrapContinuationDir, "differences.golden"))
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			allowed[l] = true
		}
	}
	return allowed
}

// dumpTails returns the wrapContinuation calls and the result checks of
// the classes under dir, a line each, sorted:
//
//	Class.method wrap c=... m=... f=... l=N [names]
//	Class.invokeSuspend hoisted=true|false
//
// A suspend lambda's line is there if its state machine has a
// suspension point; a variable of inlined code ($i$f$..., $i$a$...,
// ...$iv) isn't listed: kc's copies don't keep quite the same ones, in
// the same order, as kotlinc's.
func dumpTails(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || !strings.HasSuffix(path, ".class") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		ms, err := cf.ReadMethods(data)
		if err != nil {
			return fmt.Errorf("%s: %v", path, err)
		}
		for _, m := range ms {
			insns, err := m.Decode()
			if err != nil {
				return fmt.Errorf("%s.%s: %v", path, m.Name, err)
			}
			out = append(out, tailLines(m.Class+"."+m.Name, insns)...)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// tailLines returns the lines of dumpTails of a method's code.
func tailLines(method string, insns []cf.Insn) []string {
	var out []string
	str := func(i int) (string, bool) {
		in := &insns[i]
		return in.Str, (in.Op == cf.LDC || in.Op == cf.LDC_W) && in.Const == cf.ConstString
	}
	isInt := func(i int) bool {
		switch insns[i].Op {
		case cf.BIPUSH, cf.SIPUSH:
			return true
		}
		if insns[i].Op >= cf.ICONST_M1 && insns[i].Op <= cf.ICONST_5 {
			return true
		}
		return (insns[i].Op == cf.LDC || insns[i].Op == cf.LDC_W) && insns[i].Const == cf.ConstInt
	}
	checks, hoisted, states := 0, false, false
	for i := range insns {
		in := &insns[i]
		switch {
		case in.Op == cf.ANEWARRAY && in.Class == "java/lang/Object" && i >= 5:
			c, ok1 := str(i - 5)
			name, ok2 := str(i - 4)
			file, ok3 := str(i - 3)
			if !ok1 || !ok2 || !ok3 || !isInt(i-2) || !isInt(i-1) {
				continue
			}
			var names []string
			end := -1
			for j := i + 1; j < len(insns); j++ {
				if s, ok := str(j); ok && j+1 < len(insns) && insns[j+1].Op == cf.AASTORE {
					if !strings.HasPrefix(s, "$i$") && !strings.HasSuffix(s, "$iv") {
						names = append(names, s)
					}
				}
				if insns[j].Op == cf.INVOKESTATIC && insns[j].Name == "wrapContinuation" {
					end = j
					break
				}
			}
			if end < 0 || insns[end].Owner != "kotlin/coroutines/jvm/internal/TailCallAsyncStackTraceEntryKt" {
				continue
			}
			out = append(out, fmt.Sprintf("%s wrap c=%s m=%s f=%s l=%d %v", method, c, name, file, insns[i-2].Int, names))
		case in.Op == cf.INVOKESTATIC && in.Owner == "kotlin/ResultKt" && in.Name == "throwOnFailure":
			checks++
		case in.Op == cf.TABLESWITCH:
			// kotlinc's has a case for label 0 too, kc's doesn't.
			states = slices.ContainsFunc(in.Keys, func(k int32) bool { return k >= 1 })
			for j := i - 1; j >= max(i-4, 0); j-- {
				if insns[j].Op == cf.INVOKESTATIC && insns[j].Name == "throwOnFailure" {
					hoisted = true
				}
			}
		}
	}
	if strings.HasSuffix(method, ".invokeSuspend") && checks > 0 && states {
		out = append(out, fmt.Sprintf("%s hoisted=%t", method, hoisted))
	}
	return out
}

// compareTails reports the differences between kotlinc's lines, want, and
// kc's, got, but those allowed, which it records in seen.
func compareTails(t *testing.T, want, got []string, allowed, seen map[string]bool) {
	t.Helper()
	report := func(d string) {
		seen[d] = true
		if !allowed[d] {
			t.Errorf("%s", d)
		}
	}
	for _, l := range want {
		if !slices.Contains(got, l) {
			report("- " + l)
		}
	}
	for _, l := range got {
		if !slices.Contains(want, l) {
			report("+ " + l)
		}
	}
}

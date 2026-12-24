package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
)

// TestOptionFlags checks -api-version's values as kotlinc 2.5 takes
// them: 2.3 to 2.5, 2.2 with a warning, and errors for those it no
// longer supports and those later than its language version; and
// -Xjsr305's; and the flags that turn language features on and off,
// -XXLanguage and the experimental features' own.
func TestOptionFlags(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.kt")
	if err := os.WriteFile(src, []byte("fun f() = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	for _, tc := range []struct {
		flags []string
		code  int
		want  string // a substring of the output, or none if empty
	}{
		{[]string{"-api-version", "2.5"}, 0, ""},
		{[]string{"-api-version=2.3"}, 0, ""},
		{[]string{"-api-version", "2.2"}, 0, "kc: warning: API version 2.2 is deprecated"},
		{[]string{"-nowarn", "-api-version", "2.2"}, 0, ""},
		{[]string{"-api-version", "2.1"}, 2, "kc: error: API version 2.1 is no longer supported"},
		{[]string{"-api-version", "2.6"}, 2, "kc: error: -api-version (2.6) cannot be greater than -language-version (2.5)"},
		{[]string{"-api-version", "x"}, 2, "kc: error: Unknown API version: x"},
		{[]string{"-Xjsr305=strict", "-Xjsr305=under-migration:warn,@a.N:ignore"}, 0, ""},
		{[]string{"-Xjsr305=enable"}, 0, "kc: warning: Option 'enable' for -Xjsr305 flag is deprecated"},
		{[]string{"-Xjsr305=strict", "-Xjsr305=ignore"}, 2, "kc: error: Conflict duplicating -Xjsr305 value: strict, ignore"},
		{[]string{"-Xjspecify-annotations=warn"}, 0, ""},
		{[]string{"-Xjspecify-annotations=ignore", "-Xjspecify-annotations=strict"}, 0, ""},
		{[]string{"-Xjspecify-annotations=enable"}, 2, "kc: error: Unrecognized -Xjspecify-annotations option: enable. Possible values are 'ignore'/'warn'/'strict'"},
		{[]string{"-Xname-based-destructuring=complete"}, 0, ""},
		{[]string{"-Xname-based-destructuring=all"}, 2, "kc: error: incorrect value for argument '-Xname-based-destructuring'. Actual value: 'all', but allowed values: 'only-syntax', 'name-mismatch', 'complete'."},
		{[]string{"-Xexplicit-context-arguments"}, 0, ""},
		{[]string{"-Xcontext-sensitive-resolution"}, 0, ""},
		{[]string{"-XXLanguage:+EnableNameBasedDestructuringShortForm"}, 0, "kc: warning: ATTENTION!\nThis build uses unsafe internal compiler arguments:\n\n-XXLanguage:+EnableNameBasedDestructuringShortForm\n"},
		{[]string{"-nowarn", "-XXLanguage:-NameBasedDestructuring"}, 0, ""},
		{[]string{"-nowarn", "-XXLanguage:+ContextParameters"}, 0, ""}, // on already
		{[]string{"-XXLanguage:NameBasedDestructuring"}, 0, "kc: warning: incorrect internal argument syntax, missing modificator: -XXLanguage:NameBasedDestructuring"},
		{[]string{"-XXLanguage:+NoSuchFeature"}, 0, "kc: warning: unknown language feature 'NoSuchFeature' in passed internal argument '-XXLanguage:+NoSuchFeature'"},
		{[]string{"-Xcompanion-blocks"}, 0, ""},
		{[]string{"-Xcompanion-blocks-and-extensions"}, 0, ""},
		{[]string{"-Xcollection-literals"}, 0, ""},
		{[]string{"-Xlocal-type-aliases"}, 0, ""},
		{[]string{"-Xconsistent-data-class-copy-visibility"}, 0, ""},
		{[]string{"-nowarn", "-XXLanguage:+ErrorAboutDataClassCopyVisibilityChange"}, 0, ""},
		{[]string{"-nowarn", "-XXLanguage:+LocalTypeAliases"}, 0, ""},
		{[]string{"-XXLanguage:+CompanionExtensions"}, 0, "kc: warning: following manually enabled features will force generation of pre-release binaries: CompanionExtensions"},
		{[]string{"-nowarn", "-XXLanguage:+StrictEquals"}, 0, ""}, // test-only in kotlinc, which rejects it
		{[]string{"-XXLanguage:+StrictEqualsForStructuralClasses"}, 2, "kc: error: -XXLanguage:+StrictEqualsForStructuralClasses: kc doesn't support turning the language feature StrictEqualsForStructuralClasses on"},
		{[]string{"-XXLanguage:+RichErrors"}, 0, "kc: warning: following manually enabled features will force generation of pre-release binaries: RichErrors"},
		{[]string{"-XXLanguage:+FullValueClasses"}, 0, "kc: warning: following manually enabled features will force generation of pre-release binaries: FullValueClasses"},
		{[]string{"-java-parameters"}, 0, ""},
		{[]string{"-Xallow-kotlin-package"}, 0, ""},
		{[]string{"-Xexpect-actual-classes"}, 0, ""},
		{[]string{"-Xmulti-platform", "-Xexpect-actual-classes"}, 0, ""},
		{[]string{"-Xmulti-platform", "-Xseparate-kmp-compilation"}, 0, ""},
		{[]string{"-XXLanguage:+ExpectRefinement"}, 2, "kc: error: -XXLanguage:+ExpectRefinement: kc doesn't support turning the language feature ExpectRefinement on"},
		{[]string{"-Xjdk-release=17"}, 0, ""},
		{[]string{"-Xjdk-release=1.8", "-jvm-target", "1.8"}, 0, ""},
		{[]string{"-Xjdk-release=17", "-jvm-target", "17"}, 0, ""},
		{[]string{"-Xjdk-release=x"}, 2, "kc: error: Unknown JDK release version: x"},
		{[]string{"-Xjdk-release=5"}, 2, "kc: error: Unknown JDK release version: 5"},
		{[]string{"-Xjdk-release=9", "-jvm-target", "10"}, 2, "kc: error: '-Xjdk-release=9' option conflicts with '-jvm-target 10'. Please remove the '-jvm-target' option"},
		{[]string{"-Xjdk-release=11", "-jvm-target", "1.8"}, 2, "kc: error: '-Xjdk-release=11' option conflicts with '-jvm-target 1.8'. Please remove the '-jvm-target' option"},
		{[]string{"-Xjdk-release=1.7", "-jvm-target", "11"}, 2, "kc: error: '-Xjdk-release=1.7' option conflicts with '-jvm-target 11'. Please change the value of the 'jvm-target' option to 1.8"},
		{[]string{"-Xjdk-release=7"}, 2, "kc: error: '-Xjdk-release=7' option requires JVM target explicitly set to 1.8. Please specify the '-jvm-target' option"},
		{[]string{"-XXLanguage:-ContextParameters"}, 2, "kc: error: -XXLanguage:-ContextParameters: kc doesn't support turning the language feature ContextParameters off"},
	} {
		var stderr strings.Builder
		args := append(append([]string{"-no-jdk", "-d", out}, tc.flags...), src)
		code, err := compile(args, &stderr, nil)
		if err != nil {
			t.Fatalf("%v: %v", tc.flags, err)
		}
		got := stderr.String()
		if code != tc.code {
			t.Errorf("%v: exit %d, want %d; output:\n%s", tc.flags, code, tc.code, got)
		}
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("%v: output %q, want %q", tc.flags, got, tc.want)
		}
	}
}

// TestJDKRelease compiles against an earlier release's API with
// -Xjdk-release, which is also the class files' version: JDK 21's
// SequencedCollection isn't in 17's.
func TestJDKRelease(t *testing.T) {
	home, err := classpath.FindJDK()
	if err != nil {
		t.Skip(err)
	}
	if _, err := os.Stat(filepath.Join(home, "lib", "ct.sym")); err != nil {
		t.Skip(err)
	}
	if !jdkHas(t, home, "java/util/SequencedCollection") {
		t.Skip("the JDK is earlier than 21")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "a.kt")
	if err := os.WriteFile(src, []byte("fun f(c: java.util.SequencedCollection<Int>) = c.size\nfun g(l: java.util.ArrayList<Int>) = l.removeIf { it > 0 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		flags []string
		code  int
		want  string
	}{
		{nil, 0, ""},
		{[]string{"-Xjdk-release=21"}, 0, ""},
		{[]string{"-Xjdk-release=17"}, 1, "a.kt:1:10: unresolved or unsupported type: java.util.SequencedCollection"},
		{[]string{"-Xjdk-release=1.8", "-jvm-target", "1.8"}, 1, "unresolved or unsupported type: java.util.SequencedCollection"},
		{[]string{"-Xjdk-release=28"}, 1, "'-Xjdk-release=28' option is not supported by used JDK: " + home},
	} {
		out := filepath.Join(dir, "out")
		var stderr strings.Builder
		code, _ := compile(append(append([]string{"-jdk-home", home, "-d", out}, tc.flags...), src), &stderr, nil)
		got := stderr.String()
		if code != tc.code || !strings.Contains(got, tc.want) || tc.want == "" && got != "" {
			t.Errorf("%v: exit %d, output %q; want %d, %q", tc.flags, code, got, tc.code, tc.want)
		}
	}
	// The class files are 17's.
	var stderr strings.Builder
	out := filepath.Join(dir, "out17")
	if err := os.WriteFile(src, []byte("fun f() = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _ := compile([]string{"-jdk-home", home, "-Xjdk-release=17", "-d", out, src}, &stderr, nil); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(out, "AKt.class"))
	if err != nil {
		t.Fatal(err)
	}
	if major := int(data[6])<<8 | int(data[7]); major != 61 {
		t.Errorf("class file version %d, want 61 (Java 17)", major)
	}
}

func jdkHas(t *testing.T, home, class string) bool {
	t.Helper()
	p, err := classpath.Open(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	return p.Has(class)
}

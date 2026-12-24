package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// A test is one test file of the Kotlin repository: its directives, and
// its sources split into modules and files by the // MODULE: and // FILE:
// markers.
type test struct {
	path string // relative to the suite's directory
	// root is the suite's directory relative to compiler/testData, with
	// a trailing slash: diagnostics/ or codegen/box/.
	root       string
	directives map[string][]string
	// global are the directives before the first module's // MODULE:
	// line, which apply to all modules.
	global  map[string][]string
	modules []*module
	// fails is whether the test has a .fail file beside it, in which the
	// test infrastructure records the exception kotlinc's frontend throws
	// on it.
	fails bool
	// jdkInternals is set on a test whose markup expects
	// JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE: see usesJDKInternals.
	jdkInternals bool
}

type module struct {
	name      string
	deps      []string
	friends   []string
	dependsOn []string
	files     []*srcFile
	// directives are those after its // MODULE: line, which apply to it
	// alone.
	directives map[string][]string
	// declared is set on a module of a // MODULE: line, whose files
	// without a // FILE: line are named module_<name>_<test>.kt.
	declared bool
}

type srcFile struct {
	name string // relative, as // FILE: names it
	text string
	// line is the line of the test file that the file's first line is,
	// counting from 1.
	line int
}

// directiveRE matches a directive line: // NAME or // NAME: value, also
// in the older // !NAME form.
var directiveRE = regexp.MustCompile(`^//\s*!?([A-Z][A-Z0-9_]+)(?:\s*:\s*(.*?))?\s*$`)

// moduleRE matches a module's specification: its name, then its
// dependencies, friends and dependsOn modules in parentheses.
var moduleRE = regexp.MustCompile(`^([\w.-]+)\s*((?:\([^)]*\))*)`)

// readTest reads and splits the test file abs.
func readTest(abs, rel string) (*test, error) {
	src, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	t := &test{path: rel, directives: map[string][]string{}, global: map[string][]string{}}
	if _, err := os.Stat(strings.TrimSuffix(abs, ".kt") + ".fail"); err == nil {
		t.fails = true
	}
	var mod *module
	var file *srcFile
	var sb strings.Builder
	defaultName := filepath.Base(abs)
	flush := func() {
		if file != nil {
			file.text = sb.String()
		}
		sb.Reset()
	}
	named := false // whether the module's files have a // FILE: name
	newModule := func(name string) {
		flush()
		named = false
		mod = &module{name: name, directives: map[string][]string{}}
		t.modules = append(t.modules, mod)
		file = &srcFile{name: defaultName}
		mod.files = append(mod.files, file)
	}
	lines := strings.SplitAfter(string(src), "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		m := directiveRE.FindStringSubmatch(trimmed)
		switch {
		case m != nil && m[1] == "MODULE":
			spec := moduleRE.FindStringSubmatch(m[2])
			if spec == nil {
				t.directives[m[1]] = append(t.directives[m[1]], m[2])
				continue
			}
			newModule(spec[1])
			mod.declared = true
			groups := strings.Split(strings.TrimSuffix(strings.TrimPrefix(spec[2], "("), ")"), ")(")
			lists := []*[]string{&mod.deps, &mod.friends, &mod.dependsOn}
			for j, g := range groups {
				if j < len(lists) {
					*lists[j] = splitList(g)
				}
			}
			mod.files[0].line = i + 2
			t.directives["MODULE"] = append(t.directives["MODULE"], m[2])
			continue
		case m != nil && m[1] == "FILE":
			if mod == nil {
				newModule("main")
			}
			if len(mod.files) == 1 && file.name == defaultName && !named && !onlyComments(sb.String()) {
				// As in the test infrastructure, the code before a
				// module's first // FILE: is that file's start: the
				// import java.util.*; of a Java file's AbstractList.
				file.name = m[2]
				named = true
				sb.WriteString("\n")
				continue
			}
			named = true
			flush()
			file = &srcFile{name: m[2], line: i + 2}
			mod.files = append(mod.files, file)
			continue
		case m != nil:
			t.directives[m[1]] = append(t.directives[m[1]], m[2])
			if mod != nil && t.has("MODULE") {
				mod.directives[m[1]] = append(mod.directives[m[1]], m[2])
			} else {
				t.global[m[1]] = append(t.global[m[1]], m[2])
			}
		}
		if mod == nil {
			newModule("main")
			file.line = i + 1
		}
		sb.WriteString(line)
	}
	flush()
	// Drop the files that hold only directives and comments, as the text
	// before the first // FILE: usually does.
	// A multiplatform module without files of its own is still a
	// fragment: a platform module's compilation is of the common modules
	// it depends on (dependsOn).
	mpp := map[string]bool{}
	for _, m := range t.modules {
		if len(m.dependsOn) > 0 {
			mpp[m.name] = true
			for _, d := range m.dependsOn {
				mpp[d] = true
			}
		}
	}
	var mods []*module
	for _, m := range t.modules {
		m.files = filterFiles(m.files, func(f *srcFile) bool { return !onlyComments(f.text) })
		if len(m.files) > 0 || mpp[m.name] {
			mods = append(mods, m)
		}
		// As the test infrastructure names the file of a module of a
		// // MODULE: line without a // FILE: line: module_common_test.kt
		// and module_jvm_test.kt, whose facades don't clash, in a
		// multiplatform test, whose fragments are compiled together, and
		// module_lib_test.kt and module_main_test.kt, of two modules on
		// one class path.
		for _, f := range m.files {
			if (len(mpp) > 0 || m.declared) && f.name == defaultName {
				f.name = "module_" + m.name + "_" + defaultName
			}
		}
	}
	t.modules = mods
	// Read before the diagnostics mode strips the markup: see
	// usesJDKInternals.
	t.jdkInternals = t.marks("JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE")
	return t, nil
}

func filterFiles(fs []*srcFile, keep func(*srcFile) bool) []*srcFile {
	var out []*srcFile
	for _, f := range fs {
		if keep(f) {
			out = append(out, f)
		}
	}
	return out
}

// onlyComments reports whether src holds only blank lines and // comments.
func onlyComments(src string) bool {
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "//") {
			return false
		}
	}
	return true
}

// splitList splits a directive's value, a list separated by commas or
// spaces.
func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
}

// has reports whether the test has the directive name.
func (t *test) has(name string) bool {
	_, ok := t.directives[name]
	return ok
}

// values returns the values of all of the directive's occurrences.
func (t *test) values(name string) []string {
	var vs []string
	for _, v := range t.directives[name] {
		vs = append(vs, splitList(v)...)
	}
	return vs
}

// anyOf reports whether a value of the directive name is one of vs.
func (t *test) anyOf(name string, vs ...string) bool {
	for _, v := range t.values(name) {
		for _, w := range vs {
			if v == w {
				return true
			}
		}
	}
	return false
}

// files returns all of the test's files.
func (t *test) files() []*srcFile {
	var fs []*srcFile
	for _, m := range t.modules {
		fs = append(fs, m.files...)
	}
	return fs
}

// commonSkip returns why the harnesses don't run a test, or "": it is for
// another platform, needs kotlinc's options or sources other than Kotlin
// and Java.
func commonSkip(t *test) string {
	if vs := t.values("TARGET_BACKEND"); len(vs) > 0 && !t.anyOf("TARGET_BACKEND", "JVM", "JVM_IR") {
		return "TARGET_BACKEND: " + strings.Join(vs, ", ")
	}
	if t.anyOf("DONT_TARGET_EXACT_BACKEND", "JVM", "JVM_IR") {
		return "DONT_TARGET_EXACT_BACKEND: JVM_IR"
	}
	if vs := t.values("TARGET_PLATFORM"); len(vs) > 0 && !slicesContainsFold(vs, "JVM") {
		return "TARGET_PLATFORM: " + strings.Join(vs, ", ")
	}
	for _, f := range t.values("LANGUAGE") {
		if !changesNothing(f) && !kcToggles(f) {
			return "LANGUAGE"
		}
	}
	if r := pathSkip(t); r != "" {
		return r
	}
	for _, v := range t.values("API_VERSION") {
		if v == "LATEST" {
			continue
		}
		if _, err := classfile.ParseAPIVersion(v); err != nil {
			// 1.x and 2.0-2.1, which kotlinc 2.5 no longer supports, and
			// those later than its language version.
			return "API_VERSION"
		}
	}
	for _, d := range []string{"LANGUAGE_VERSION", "FREE_COMPILER_ARGS", "ALLOW_KOTLIN_PACKAGE"} {
		if t.has(d) && !(d == "ALLOW_KOTLIN_PACKAGE" && allowsKotlinPackage(t)) {
			return d
		}
	}
	if t.anyOf("LAMBDAS", "CLASS") {
		return "LAMBDAS: CLASS" // -Xlambdas=class, which kc doesn't have
	}
	for _, f := range t.files() {
		if !strings.HasSuffix(f.name, ".kt") && !isJava(f) {
			return "other sources (" + filepath.Ext(f.name) + ")"
		}
	}
	return ""
}

// isJava reports whether f is a Java source file.
func isJava(f *srcFile) bool { return strings.HasSuffix(f.name, ".java") }

func slicesContainsFold(vs []string, s string) bool {
	for _, v := range vs {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

// assertionsFlags returns the flags of test t's checks, for both
// compilers: -Xassertions of its ASSERTIONS_MODE (always-enable,
// always-disable, jvm or legacy), and -Xno-param-assertions and
// -Xno-call-assertions of DISABLE_PARAM_ASSERTIONS and
// DISABLE_CALL_ASSERTIONS.
func assertionsFlags(t *test) []string {
	var flags []string
	for _, v := range t.values("ASSERTIONS_MODE") {
		flags = append(flags, "-Xassertions="+v)
	}
	if t.has("DISABLE_PARAM_ASSERTIONS") {
		flags = append(flags, "-Xno-param-assertions")
	}
	if t.has("DISABLE_CALL_ASSERTIONS") {
		flags = append(flags, "-Xno-call-assertions")
	}
	return flags
}

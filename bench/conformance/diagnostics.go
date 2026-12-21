package main

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/barteo/kotlin-compiler-go/internal/check"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// The categories of a diagnostics test's result, besides skip, crash and
// parse/unsupported, which the box mode's are.
const (
	catRejectsInvalid = "rejects invalid"
	catAcceptsValid   = "accepts valid"
	catAcceptsInvalid = "accepts invalid"
	catRejectsValid   = "rejects valid"
)

// The suites of compiler/testData/diagnostics that are for the JVM, or
// any platform.
var diagSuites = []string{"tests/", "testsWithStdLib/", "testsWithJvmBackend/", "testsWithAnyBackend/", foreignSuite}

// The files that declare the diagnostics, with their severities,
// relative to the checkout.
var diagDefs = []string{
	"compiler/fir/checkers/gen/org/jetbrains/kotlin/fir/analysis/diagnostics/FirErrors.kt",
	"compiler/fir/checkers/checkers.jvm/gen/org/jetbrains/kotlin/fir/analysis/diagnostics/jvm/FirJvmErrors.kt",
	"compiler/fir/raw-fir/raw-fir.common/gen/org/jetbrains/kotlin/fir/builder/FirSyntaxErrors.kt",
	"compiler/ir/backend.jvm/src/org/jetbrains/kotlin/backend/jvm/JvmBackendErrors.kt",
	"compiler/ir/backend.common/src/org/jetbrains/kotlin/backend/common/CommonBackendErrors.kt",
}

// variantRE matches the files that are variants of another test's, for
// the Analysis API, the latest language version and so on: those of
// CUSTOM_TEST_DATA_EXTENSION_PATTERN in compiler/test-infrastructure-utils'
// CustomTestDataUtils.kt. A .disabled.kt variant, of a test with the
// language features of its LANGUAGE_FEATURE_TOGGLED off, is one too, but
// the harness runs it where those are kc's (toggledSkip).
var variantRE = regexp.MustCompile(`\.(ll|latestLV|reversed|partialBody)\.kt$`)

// isDiagTest reports whether the file at rel, relative to
// compiler/testData/diagnostics, may be a diagnostics test for the JVM: a
// .disabled.kt variant is one only where toggledVariant says so.
func isDiagTest(rel string) bool {
	if variantRE.MatchString(rel) {
		return false
	}
	for _, s := range diagSuites {
		if strings.HasPrefix(rel, s) {
			return true
		}
	}
	return false
}

// diagSkip returns why the diagnostics mode doesn't run t, or "".
func diagSkip(t *test) string {
	if r := commonSkip(t); r != "" {
		return r
	}
	if t.has("IGNORE_FIR_DIAGNOSTICS") {
		return "IGNORE_FIR_DIAGNOSTICS"
	}
	if r := toggledSkip(t); r != "" {
		return r
	}
	if r := jdkSkip(t); r != "" {
		return r
	}
	for _, f := range t.files() {
		if path.Base(f.name) == "module-info.java" && !strings.HasPrefix(t.path, foreignSuite) {
			// What a named Java module reads and exports, which kc
			// doesn't check (JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE of a
			// module of the class path, not of the JDK). Those of
			// foreignSuite test a module's annotations, as jSpecify's
			// @NullMarked, which kc reads.
			return "Java modules (module-info.java)"
		}
	}
	if t.has("IDE_MODE") && t.marks("IMPLICIT_PROPERTY_TYPE_MAKES_BEHAVIOR_ORDER_DEPENDANT_ERROR") {
		// Checked as the IDE does, which reports the command line's
		// warning as an error.
		return "IDE_MODE error"
	}
	if r := foreignSkip(t); r != "" {
		return r
	}
	if t.fails && (!t.hasMarkup() || resolveCrash[t.path]) {
		return "kotlinc crashes"
	}
	return ""
}

// resolveCrash are the tests with a .fail file whose markup kotlinc 2.5.0
// doesn't report: its frontend throws while it resolves the bodies,
// before any checker runs, so the marks are an older kotlinc's.
// classLiteral/typealiases.kt's local typealiases of a reified type
// parameter throw "Expected some types" (KT-79187) at `X::class`; without
// that line kotlinc reports the aliases' UNSUPPORTED_FEATURE,
// TYPEALIAS_EXPANSION_CAPTURES_OUTER_TYPE_PARAMETERS and
// TYPEALIAS_SHOULD_EXPAND_TO_CLASS, as kc does, where the markup has
// UNSUPPORTED (nestedTypeAliases/localTypeAliasesDisabled.kt marks
// UNSUPPORTED_FEATURE).
var resolveCrash = map[string]bool{
	"tests/classLiteral/typealiases.kt": true,
}

// hasMarkup reports whether any of t's files marks a diagnostic. A test
// with a .fail file (t.fails) that marks none stops at FRONTEND by its
// RUN_PIPELINE_TILL because kotlinc's frontend crashes on it: it says
// neither that kotlinc accepts the code nor that it rejects it. kotlinc
// 2.5.0 throws "anonymous function ... not analyzed" for an anonymous
// function a lambda returns, for overloads that EagerLambdaAnalysis
// chooses between (KT-86325), and for a lambda in an array literal with
// collection literals off (KT-81777), and "flow ... not initialized" for
// a lambda in a call in an annotation. A .fail test that marks errors is
// run: its marks are those kotlinc reports before it crashes, but for
// resolveCrash's.
func (t *test) hasMarkup() bool {
	for _, m := range t.modules {
		for _, f := range m.files {
			if strings.Contains(f.text, "<!") {
				return true
			}
		}
	}
	return false
}

// isDisabledVariant reports whether t is the .disabled.kt variant of a
// test with LANGUAGE_FEATURE_TOGGLED.
func (t *test) isDisabledVariant() bool { return strings.HasSuffix(t.path, ".disabled.kt") }

// toggledVariant reports whether the diagnostics mode reads t, a test
// file isDiagTest accepts: any but a .disabled.kt variant, and that
// variant where it is the one toggledSkip runs.
func toggledVariant(t *test) bool {
	return !t.isDisabledVariant() || toggledDefault(t) == toggledOff || toggledByKC(t)
}

// toggledByKC reports whether kc can turn on and off every feature of t's
// LANGUAGE_FEATURE_TOGGLED, so that both its main file and its
// .disabled.kt variant run, with the features set by languageFlags.
func toggledByKC(t *test) bool {
	fs := t.values("LANGUAGE_FEATURE_TOGGLED")
	for _, f := range fs {
		if !kcToggles("+" + f) {
			return false
		}
	}
	return len(fs) > 0
}

// The states the language features of a test's LANGUAGE_FEATURE_TOGGLED
// have by default.
const (
	toggledNone  = iota // no LANGUAGE_FEATURE_TOGGLED
	toggledOn           // all on, as for the test's main file
	toggledOff          // all off, as for its .disabled.kt variant
	toggledMixed        // some on and some off, or unknown
)

// toggledDefault tells which state t's toggled features have by default.
func toggledDefault(t *test) int {
	fs := t.values("LANGUAGE_FEATURE_TOGGLED")
	if len(fs) == 0 {
		return toggledNone
	}
	on, off := 0, 0
	for _, f := range fs {
		switch v, ok := defaultOn[f]; {
		case !ok:
			return toggledMixed
		case v:
			on++
		default:
			off++
		}
	}
	switch {
	case off == 0:
		return toggledOn
	case on == 0:
		return toggledOff
	}
	return toggledMixed
}

// toggledSkip returns why the diagnostics mode doesn't run t for its
// LANGUAGE_FEATURE_TOGGLED, or "". Kotlin's test infrastructure checks
// such a test's main file with the features it names on, and its
// .disabled.kt variant with them off; LANGUAGE_FEATURE_TOGGLED_IDENTICAL
// says the main file's markup holds for both. The harness runs the file
// whose features are as they are by default, which kc follows.
func toggledSkip(t *test) string {
	if toggledByKC(t) {
		return ""
	}
	switch toggledDefault(t) {
	case toggledNone:
		return ""
	case toggledOn:
		if !t.isDisabledVariant() {
			return ""
		}
	case toggledOff:
		if t.isDisabledVariant() || t.has("LANGUAGE_FEATURE_TOGGLED_IDENTICAL") {
			return ""
		}
	case toggledMixed:
		if !t.isDisabledVariant() && t.has("LANGUAGE_FEATURE_TOGGLED_IDENTICAL") {
			return ""
		}
	}
	return "LANGUAGE_FEATURE_TOGGLED"
}

// harnessJDK is the major version of the JDK the harness runs on, as
// beforeJDK21 and CI's setup-java have it.
const harnessJDK = 21

// fullJDK reports whether kotlinc's test infrastructure compiles t
// against a real JDK, as the harness does: FULL_JDK, or a JDK_KIND or a
// directory that names the harness's JDK or an earlier one, whose API
// the harness compiles against with -Xjdk-release (see jdkRelease).
func (t *test) fullJDK() bool {
	n := t.testJDK()
	return t.has("FULL_JDK") || n != 0 && n <= harnessJDK
}

// testJDK returns the release of the real JDK kotlinc's test
// infrastructure compiles t against, if t names one: a JDK_KIND of
// FULL_JDK_n, or 17 for tests/testsWithJava17/, as
// JvmDiagnosticConfiguration has it; 0 if neither.
func (t *test) testJDK() int {
	for _, v := range t.values("JDK_KIND") {
		if n, ok := strings.CutPrefix(v, "FULL_JDK_"); ok {
			if n, err := strconv.Atoi(n); err == nil {
				return n
			}
		}
	}
	if strings.HasPrefix(t.path, "tests/testsWithJava17/") {
		return 17
	}
	return 0
}

// jdkRelease returns the -Xjdk-release module m is compiled with, or ""
// for the harness's JDK's own API: its JDK_RELEASE, or the release of
// the test's JDK (testJDK) if earlier than the harness's, whose API the
// harness's JDK's ct.sym has, unless the module's JVM target is another,
// which -Xjdk-release would conflict with.
func jdkRelease(t *test, m *module, jvmTarget string) string {
	if r := moduleDirective(t, m, "JDK_RELEASE"); r != "" {
		return r
	}
	// A test of the JDK's internals runs against the harness's JDK's:
	// see jdkSkip.
	if n := t.testJDK(); n != 0 && n < harnessJDK && !t.usesJDKInternals() {
		r := strconv.Itoa(n)
		if jvmTarget == "" || jvmTarget == r {
			return r
		}
	}
	return ""
}

// usesJDKInternals reports whether t uses a package the JDK's modules
// don't export, which ct.sym, the API alone, lacks: a test of an earlier
// JDK that does runs against the harness's own JDK, whose internals are
// mostly the same.
func (t *test) usesJDKInternals() bool {
	return t.jdkInternals
}

// jdkSkip returns why the harness can't compile t against the JDK
// kotlinc's test infrastructure does, or "": a JDK later than the
// harness's, or a release the test's JDK doesn't have.
func jdkSkip(t *test) string {
	n := t.testJDK()
	if t.has("JDK_KIND") && !t.fullJDK() {
		return "JDK_KIND"
	}
	for _, m := range t.modules {
		if r, err := strconv.Atoi(moduleDirective(t, m, "JDK_RELEASE")); err == nil && n != 0 && r > n {
			return "JDK_KIND"
		}
	}
	return ""
}

// marks reports whether the markup of one of the test's files names the
// diagnostic name.
func (t *test) marks(name string) bool {
	for _, m := range t.modules {
		for _, f := range m.files {
			if strings.Contains(f.text, "<!"+name+"!>") || strings.Contains(f.text, ", "+name+"!>") || strings.Contains(f.text, "<!"+name+",") {
				return true
			}
		}
	}
	return false
}

// Severities of diagnostics. A deprecation is a warning or an error
// depending on the language version; the markup names it NAME_ERROR or
// NAME_WARNING.
const (
	sevError       = "error"
	sevWarning     = "warning"
	sevDeprecation = "deprecation"
)

var (
	factoryRE  = regexp.MustCompile(`KtDiagnosticFactory(ForDeprecation)?\d*\(\s*"([A-Z0-9_]+)",\s*(\w+)`)
	delegateRE = regexp.MustCompile(`val ([A-Z0-9_]+) by (error|warning|deprecationError|info)\d*`)
)

// readSeverities reads the diagnostics' severities from their
// declarations in the files of diagDefs.
func readSeverities(kotlin string) (map[string]string, error) {
	sev := map[string]string{}
	for _, def := range diagDefs {
		src, err := os.ReadFile(filepath.Join(kotlin, def))
		if err != nil {
			return nil, err
		}
		for _, m := range factoryRE.FindAllStringSubmatch(string(src), -1) {
			switch {
			case m[1] != "":
				// The markup names a deprecation by its severity.
				sev[m[2]] = sevDeprecation
				sev[m[2]+"_ERROR"] = sevError
				sev[m[2]+"_WARNING"] = sevWarning
			case m[3] == "ERROR":
				sev[m[2]] = sevError
			case m[3] == "WARNING":
				sev[m[2]] = sevWarning
			}
		}
		for _, m := range delegateRE.FindAllStringSubmatch(string(src), -1) {
			switch m[2] {
			case "error":
				sev[m[1]] = sevError
			case "warning":
				sev[m[1]] = sevWarning
			case "deprecationError":
				sev[m[1]] = sevDeprecation
				sev[m[1]+"_ERROR"] = sevError
				sev[m[1]+"_WARNING"] = sevWarning
			}
		}
	}
	return sev, nil
}

// diagConfig is the diagnostics mode's configuration.
type diagConfig struct {
	kotlin string // the checkout
	suite  string // compiler/testData/diagnostics
	work   string
	jobs   int
	keep   bool
	comp   *compiler
	sev    map[string]string
	// strayErrs is the file to write kc's errors on lines without an
	// expected diagnostic to, or "".
	strayErrs string
	// marks is the file to write each expected diagnostic to, with
	// whether kc hit its line, or "".
	marks string
	// strayWarns is the file to write kc's warnings on lines that don't
	// expect them to, or "".
	strayWarns string
	// missed are the expected errors kc didn't report on their lines,
	// as missed-errors TSV lines (missedLines), once the tests have run,
	// and missedWarns the expected warnings (missedWarningLines).
	missed      []string
	missedWarns []string
	// misnamed are the expected errors kc didn't report under their
	// names on their lines, as misnamed-errors TSV lines (misnamedLines).
	misnamed []string
	// stray are kc's errors on lines without an expected diagnostic,
	// by strayLineKey (strayLines).
	stray []string
	// stdlibOnly and stdlibOnlyPackages are the standard library's
	// top-level names and packages that the minimal one doesn't have
	// (stdlibOnlyNames).
	stdlibOnly, stdlibOnlyPackages map[string]bool
}

// missedLines returns the expected errors of the tests kc checked that
// it didn't report on their lines, as TSV lines: the test's path, file:line,
// the diagnostic's name and the cause (missCause), sorted.
func missedLines(rs []*result, dts []*diagTest) []string {
	var ls []string
	for i, dt := range dts {
		if dt == nil || !marksChecked(rs[i].category) {
			continue
		}
		for _, e := range dt.errors {
			if !dt.hit(e) {
				ls = append(ls, fmt.Sprintf("%s\t%s:%d\t%s\t%s", rs[i].path, e.file, e.line, e.name, dt.missCause(rs[i].category, e)))
			}
		}
	}
	slices.Sort(ls)
	return ls
}

// misnamedLines returns the expected errors of the tests kc checked that
// it didn't report under their names on their lines, as TSV lines: the
// test's path, file:line, the diagnostic's name, and the names of kc's
// errors on the line, "-" for one kc doesn't name, or "missed" if there
// are none, sorted.
func misnamedLines(rs []*result, dts []*diagTest) []string {
	var ls []string
	for i, dt := range dts {
		if dt == nil || !marksChecked(rs[i].category) {
			continue
		}
		for _, e := range dt.errors {
			if !dt.named(e) {
				ls = append(ls, fmt.Sprintf("%s\t%s:%d\t%s\t%s", rs[i].path, e.file, e.line, e.name, dt.namesOn(e)))
			}
		}
	}
	slices.Sort(ls)
	return ls
}

// The kinds of an expected error kc reports on its line only under other
// names (misnameKind).
const (
	// misnamedSecondary: each of kc's errors on the line is another
	// diagnostic the line expects. kc found the line's error, but not this
	// one, which kotlinc reports too, most often after it.
	misnamedSecondary = "secondary"
	// misnamedMixed: some of them are.
	misnamedMixed = "mixed"
	// misnamedOther: none of them is: kc called the error something else.
	misnamedOther = "other name"
)

// misnameKind returns the kind of e, an expected error kc reports on its
// line, but not under its name.
func (dt *diagTest) misnameKind(e mark) string {
	expected, other := 0, 0
	for _, d := range dt.kc {
		if d.file != e.file || d.line != e.line {
			continue
		}
		if d.name != "" && slices.ContainsFunc(dt.marks, func(m mark) bool {
			return m.file == e.file && m.line == e.line && m.name == d.name
		}) {
			expected++
		} else {
			other++
		}
	}
	switch {
	case other == 0:
		return misnamedSecondary
	case expected > 0:
		return misnamedMixed
	}
	return misnamedOther
}

// misnamedHeader is the first line of a misnamed-errors TSV file.
const misnamedHeader = "path\tfile:line\tname\tkc"

// namesOn returns the names of kc's errors on the line of e, distinct,
// sorted and separated by commas, with "-" for an error kc doesn't
// name, or "missed" if kc reported none there.
func (dt *diagTest) namesOn(e mark) string {
	var ns []string
	for _, d := range dt.kc {
		if d.file == e.file && d.line == e.line {
			n := d.name
			if n == "" {
				n = "-"
			}
			ns = append(ns, n)
		}
	}
	if len(ns) == 0 {
		return "missed"
	}
	slices.Sort(ns)
	return strings.Join(slices.Compact(ns), ",")
}

// missedWarningLines returns the expected warnings of the tests kc
// compiled that it didn't report on their lines, as TSV lines like
// missedLines': the cause is that the warning is in code that kc's
// recovery from syntax errors left out, that it is in a module that
// wasn't compiled, or neither.
func missedWarningLines(sev map[string]string, rs []*result, dts []*diagTest) []string {
	var ls []string
	for i, dt := range dts {
		if !compiled(rs[i], dt) {
			continue
		}
		for _, m := range dt.marks {
			if sev[m.name] == sevWarning && !dt.warnHit(m) {
				ls = append(ls, fmt.Sprintf("%s\t%s:%d\t%s\t%s", rs[i].path, m.file, m.line, m.name, dt.warnMissCause(m)))
			}
		}
	}
	slices.Sort(ls)
	return ls
}

// warnMissCause returns why kc didn't report the expected warning m on
// its line: the first of the causes that applies.
func (dt *diagTest) warnMissCause(m mark) string {
	switch {
	case dt.inDropped(m.file, m.line):
		return causeParse
	case dt.tried != nil && !dt.tried[m.file]:
		return causeModule
	}
	return causeMissingCheck
}

// marksChecked reports whether a test in category has its marks checked
// against kc's errors: whether kc type-checked it.
func marksChecked(category string) bool {
	switch category {
	case catRejectsInvalid, catAcceptsInvalid, catAcceptsValid, catRejectsValid:
		return true
	}
	return false
}

// missedHeader is the first line of a missed-errors TSV file.
const missedHeader = "path\tfile:line\tname\tcause"

// compareMissed prints the expected errors kc reports on their lines in
// the baseline but misses now, and how many it reports now that it
// missed. The baseline is a missed-errors TSV file, read from path, and
// cats are the baseline's categories of the tests (its results TSV); a
// test whose marks weren't checked then, or aren't now, is left out. It
// returns an error if an error is missed that wasn't. what is "errors",
// or "warnings" for the files of missed warnings.
func compareMissed(what, path string, data []byte, cats map[string]string, rs []*result, missed []string) error {
	worse, better := compareLines(strings.Split(string(data), "\n")[1:], cats, rs, missed)
	fmt.Printf("missed %s %s: %d newly missed, %d newly reported\n", what, path, len(worse), better)
	for _, s := range worse {
		fmt.Println("  newly missed:", s)
	}
	if len(worse) > 0 {
		return fmt.Errorf("%d expected %s are no longer reported on their lines (see %s)", len(worse), what, path)
	}
	return nil
}

// compareStray prints kc's errors on lines without an expected
// diagnostic that the baseline, a file -errors wrote, read from path,
// doesn't have, and how many of its errors are gone. Tests whose marks
// weren't checked in both runs are left out, as by compareMissed. It
// returns an error if there is a new one.
func compareStray(path string, data []byte, cats map[string]string, rs []*result, stray []string) error {
	var old []string
	for _, line := range strings.Split(string(data), "\n") {
		if k := strayLineKey(line); k != "" {
			old = append(old, k)
		}
	}
	worse, better := compareLines(old, cats, rs, stray)
	fmt.Printf("errors kotlinc doesn't report %s: %d new, %d gone\n", path, len(worse), better)
	for _, s := range worse {
		fmt.Println("  new:", s)
	}
	if len(worse) > 0 {
		return fmt.Errorf("%d errors on lines kotlinc reports none on are new (see %s)", len(worse), path)
	}
	return nil
}

// strayLineKey returns the key compareStray compares a line of an -errors
// file by: its test's path, file:line and the error's name.
func strayLineKey(line string) string {
	f := strings.SplitN(line, "\t", 5)
	if len(f) < 4 {
		return ""
	}
	return f[0] + "\t" + f[2] + "\t" + f[3]
}

// strayLines returns kc's errors on lines without an expected diagnostic,
// by strayLineKey.
func strayLines(rs []*result, dts []*diagTest) []string {
	var lines []string
	for i, dt := range dts {
		if dt == nil {
			continue
		}
		for _, d := range dt.stray() {
			lines = append(lines, strayLineKey(strayLine(rs[i], d)))
		}
	}
	return lines
}

// compareLines compares a run's lines, each a key whose first column
// is the test's path, with a baseline's: worse are those of the run
// that are more often than in the baseline, better counts those fewer
// often, both only of tests checked in both runs (marksChecked).
func compareLines(baseline []string, cats map[string]string, rs []*result, lines []string) (worse []string, better int) {
	key := func(line string) (string, string) {
		f := strings.SplitN(line, "\t", 4)
		if len(f) < 3 {
			return "", ""
		}
		return f[0], f[0] + "\t" + f[1] + "\t" + f[2]
	}
	old := map[string]int{}
	for _, line := range baseline {
		if _, k := key(line); k != "" {
			old[k]++
		}
	}
	now := map[string]int{}
	for _, line := range lines {
		_, k := key(line)
		now[k]++
	}
	checked := map[string]bool{}
	for _, r := range rs {
		if marksChecked(r.category) && marksChecked(cats[r.path]) {
			checked[r.path] = true
		}
	}
	for k, n := range now {
		p, _ := key(k)
		if checked[p] && n > old[k] {
			worse = append(worse, strings.ReplaceAll(k, "\t", " "))
		}
	}
	for k, n := range old {
		p, _ := key(k)
		if checked[p] && n > now[k] {
			better += n - now[k]
		}
	}
	slices.Sort(worse)
	return worse, better
}

// mark is an expected diagnostic of a test, in a file.
type mark struct {
	file string
	expected
}

// A diagTest is a test's expectations, and what kc did.
type diagTest struct {
	rejects  bool   // kotlinc rejects it
	pipeline string // its RUN_PIPELINE_TILL
	marks    []mark // its expected diagnostics
	errors   []mark // those that are errors
	kc       []diag // the errors kc reported, unless it crashed or found an unsupported feature
	// kcWarns are the warnings kc reported, and off the names of the
	// diagnostics the test's DIAGNOSTICS directive switches off, which
	// it doesn't mark. Warnings don't decide the test's category.
	kcWarns []diag
	off     map[string]bool
	// dropped are the lines of the code kc left out of its check when
	// recovering from syntax errors, by file, and tried the files of the
	// modules kc compiled or tried to: what missCause needs.
	dropped map[string][]lineSpan
	tried   map[string]bool
	// stdlibOnly and stdlibOnlyPackages, for a test without WITH_STDLIB,
	// are the top-level names and the packages of the standard library
	// kc gets that kotlinc's minimal one doesn't have (environment), and
	// nil otherwise.
	stdlibOnly, stdlibOnlyPackages map[string]bool
	// mockJDK is set for a test kotlinc compiles against the test
	// infrastructure's mock JDK, which has no java.util.function, where
	// kc gets the real one.
	mockJDK bool
}

// inDropped reports whether line of file is in code kc left out of its
// check (dropped).
func (dt *diagTest) inDropped(file string, line int) bool {
	for _, s := range dt.dropped[file] {
		if line >= s.from && line <= s.to {
			return true
		}
	}
	return false
}

// The causes of an expected error that kc doesn't report on its line.
const (
	causeAccepted     = "accepted"            // kc compiled the test
	causeParse        = "syntax-error"        // it is in code kc's recovery from syntax errors left out
	causeModule       = "module-not-compiled" // it is in a module after one that failed
	causeEnvironment  = "environment"         // kc has a declaration kotlinc's test infrastructure leaves out (environment)
	causeNearby       = "nearby"              // kc reported an error within cascadeLines of it, on a line without a mark
	causeMissingCheck = "missing-check"       // none of those
	cascadeLines      = 3
)

// causes are the causes in the order the report lists them.
var causes = []string{causeAccepted, causeEnvironment, causeParse, causeModule, causeNearby, causeMissingCheck}

// missCause returns why kc didn't report the expected error e on its
// line, given the test's category: the first of the causes that applies.
func (dt *diagTest) missCause(category string, e mark) string {
	switch {
	case category == catAcceptsInvalid:
		return causeAccepted
	case dt.environment(e):
		return causeEnvironment
	case dt.inDropped(e.file, e.line):
		return causeParse
	case dt.tried != nil && !dt.tried[e.file]:
		return causeModule
	}
	// An error on a line the markup expects another one on is most
	// likely that one.
	for _, d := range dt.stray() {
		if d.file == e.file && d.line >= e.line-cascadeLines && d.line <= e.line+cascadeLines {
			return causeNearby
		}
	}
	return causeMissingCheck
}

// runDiagnostics runs the tests and writes the report.
func runDiagnostics(c *diagConfig, tests []*test, tag string) ([]*result, string, error) {
	sev, err := readSeverities(c.kotlin)
	if err != nil {
		return nil, "", err
	}
	c.sev = sev
	results := make([]*result, len(tests))
	dts := make([]*diagTest, len(tests))
	var wg sync.WaitGroup
	var done atomic.Int64
	next := make(chan int)
	for range c.jobs {
		wg.Go(func() {
			for i := range next {
				results[i], dts[i] = c.runOne(i, tests[i])
				progress(done.Add(1), len(tests))
			}
		})
	}
	for i := range tests {
		next <- i
	}
	close(next)
	wg.Wait()
	if c.strayErrs != "" {
		if err := writeStray(c.strayErrs, results, dts); err != nil {
			return nil, "", err
		}
	}
	if c.marks != "" {
		if err := writeMarks(c.marks, c.sev, results, dts); err != nil {
			return nil, "", err
		}
	}
	if c.strayWarns != "" {
		if err := writeStrayWarnings(c.strayWarns, results, dts); err != nil {
			return nil, "", err
		}
	}
	c.missed = missedLines(results, dts)
	c.misnamed = misnamedLines(results, dts)
	c.stray = strayLines(results, dts)
	c.missedWarns = missedWarningLines(c.sev, results, dts)
	return results, reportDiagnostics(c, results, dts, tag), nil
}

// writeMarks writes each expected diagnostic of the tests kc compiled as
// TSV: the test's path, its category, file:line, the diagnostic's name,
// its severity, and hit if kc reported an error on its line, or miss,
// followed for a missed error by its cause (missCause), and for a missed
// warning by its (warnMissCause).
func writeMarks(name string, sev map[string]string, rs []*result, dts []*diagTest) error {
	var sb strings.Builder
	for i, dt := range dts {
		if dt == nil || rs[i].category == catUnsupported || rs[i].category == catCrash {
			continue
		}
		for _, m := range dt.marks {
			hit := "miss"
			if sev[m.name] == sevWarning && dt.warnHit(m) || sev[m.name] != sevWarning && dt.hit(m) {
				hit = "hit"
			}
			s := sev[m.name]
			if s == "" {
				s = "-"
			}
			switch {
			case hit == "miss" && s == sevError:
				hit += "\t" + dt.missCause(rs[i].category, m)
			case hit == "miss" && s == sevWarning:
				hit += "\t" + dt.warnMissCause(m)
			}
			fmt.Fprintf(&sb, "%s\t%s\t%s:%d\t%s\t%s\t%s\n", rs[i].path, rs[i].category, m.file, m.line, m.name, s, hit)
		}
	}
	return os.WriteFile(name, []byte(sb.String()), 0o644)
}

// writeStray writes kc's errors on lines without an expected diagnostic
// as TSV: the test's path, its category, file:line and the message.
func writeStray(name string, rs []*result, dts []*diagTest) error {
	var sb strings.Builder
	for i, dt := range dts {
		if dt == nil {
			continue
		}
		for _, d := range dt.stray() {
			sb.WriteString(strayLine(rs[i], d))
			sb.WriteByte('\n')
		}
	}
	return os.WriteFile(name, []byte(sb.String()), 0o644)
}

// strayLine returns the line of an -errors file of d, an error of r's
// test on a line without an expected diagnostic: the test's path, its
// category, file:line, the error's name (- if kc doesn't name it) and its
// message.
func strayLine(r *result, d diag) string {
	msg := strings.NewReplacer("\t", " ", "\n", " ").Replace(d.msg)
	name := d.name
	if name == "" {
		name = "-"
	}
	return fmt.Sprintf("%s\t%s\t%s:%d\t%s\t%s", r.path, r.category, d.file, d.line, name, msg)
}

// stray returns kc's errors on lines without an expected diagnostic.
// Not those that stand for a failure of kotlinc's after its frontend, in
// a test that is invalid without an error its frontend reports (its
// RUN_PIPELINE_TILL stops before the backend): kc's unnamed errors, as
// the Java cycles kotlinc's backend overflows its stack on, which has no
// line of its own, or a union type in a signature, and the errors of
// kotlinc's JVM backend (check.IsBackendError), as a platform
// declaration clash.
func (dt *diagTest) stray() []diag {
	backend := (dt.rejects || dt.pipeline == "FIR2IR" || dt.pipeline == "LOWERINGS") && len(dt.errors) == 0
	var ds []diag
	for _, d := range dt.kc {
		if backend && (d.name == "" || check.IsBackendError(&syntax.Error{Msg: d.msg})) {
			continue
		}
		if !slices.ContainsFunc(dt.marks, func(m mark) bool { return m.file == d.file && m.line == d.line }) && !dt.switchedOff(d) {
			ds = append(ds, d)
		}
	}
	return ds
}

// switchedOff reports whether d, an error of kc's, is of an error the
// test's DIAGNOSTICS directive switches off: kotlinc reports it too, but
// the markup leaves it out.
func (dt *diagTest) switchedOff(d diag) bool {
	for name := range dt.off {
		if d.name == name || check.IsNamed(d.msg, name) {
			return true
		}
		if re := offNames[name]; re != nil && re.MatchString(d.msg) {
			return true
		}
	}
	return false
}

// offNames maps the names of errors that the tests' DIAGNOSTICS
// directives switch off to kc's messages for them, beyond those that
// check.IsNamed knows, which are the errors @Suppress may silence.
var offNames = map[string]*regexp.Regexp{}

func init() {
	for n, m := range map[string]string{
		"ABSTRACT_SUPER_CALL":                                `^abstract member cannot be accessed directly`,
		"CANNOT_CHECK_FOR_ERASED":                            `^cannot check for instance of erased type`,
		"CONFLICTING_PROJECTION":                             `^projection is conflicting with variance`,
		"EXPOSED_PARAMETER_TYPE":                             ` function exposes its .* parameter type `,
		"EXPOSED_SUPER_INTERFACE":                            ` sub-interface exposes its .* supertype `,
		"GETTER_VISIBILITY_DIFFERS_FROM_PROPERTY_VISIBILITY": `^getter visibility must be the same as property visibility`,
		"INCOMPATIBLE_MODIFIERS":                             `^modifier '.*' is incompatible with `,
		"INFIX_MODIFIER_REQUIRED":                            `^'infix' modifier is required on `,
		"MANY_COMPANION_OBJECTS":                             `^only one companion object is allowed in a class`,
		"MULTIPLE_LABELS_ARE_FORBIDDEN":                      `^multiple labels are forbidden`,
		"NON_ASCENDING_VERSION_ANNOTATION":                   `^version .* is lower than the earlier `,
		"NON_LOCAL_RETURN_NOT_ALLOWED":                       ` here: it may contain non-local returns`,
		"NULLABLE_INLINE_PARAMETER":                          `^inline-parameter .* must not be nullable`,
		"RECURSION_IN_INLINE":                                `^inline function .* cannot be recursive`,
		"SUPERTYPES_FOR_ANNOTATION_CLASS":                    `^annotation class cannot have supertypes`,
		"TYPE_PARAMETER_AS_REIFIED":                          `^cannot use .* as reified type parameter`,
		"TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM":         `^type checking has run into a recursive problem`,
		"TYPECHECKER_HAS_RUN_INTO_RECURSIVE_PROBLEM_ERROR":   `^type checking has run into a recursive problem`,
		"UNDERSCORE_IS_RESERVED":                             `^names _, __, ___, \.\.\. are reserved in Kotlin`,
		"UNSUPPORTED":                                        `^unresolved or unsupported type: dynamic$`,
		"VARIABLE_EXPECTED":                                  `^variable expected`,
	} {
		offNames[n] = regexp.MustCompile(m)
	}
}

func (c *diagConfig) runOne(i int, t *test) (*result, *diagTest) {
	r := &result{path: t.path}
	if reason := diagSkip(t); reason != "" {
		r.category, r.key = catSkip, reason
		return r, nil
	}
	dt := &diagTest{}
	if vs := t.values("RUN_PIPELINE_TILL"); len(vs) > 0 {
		dt.pipeline = vs[0]
	}
	stdlib := withStdlib(t)
	if !stdlib {
		dt.stdlibOnly, dt.stdlibOnlyPackages = c.stdlibOnly, c.stdlibOnlyPackages
	}
	dt.mockJDK = !t.fullJDK()
	for _, f := range t.files() {
		if !stdlib && strings.HasSuffix(f.name, ".kt") {
			f.text = nonNullAnyCalls(f.text)
		}
		var es []expected
		f.text, es = stripMarkup(f.text)
		lines := strings.Split(f.text, "\n")
		for i, e := range es {
			if e.name == "UNRESOLVED_IMPORT" && e.line <= len(lines) {
				es[i].imported = importedPrefix(lines[e.line-1], e.text)
				e = es[i]
			}
			m := mark{f.name, e}
			dt.marks = append(dt.marks, m)
			if c.sev[e.name] == sevError {
				dt.errors = append(dt.errors, m)
			}
		}
	}
	// A test runs to the backend (CODEGEN) when its errors are the JVM
	// backend's, so it is invalid if it stops earlier (stopsBeforeCodegen)
	// or marks an error. The CHECK_TYPE helpers declare names kotlinc
	// reports as errors (_), and a test that adds them stops in the
	// frontend: only its marks count. So do they in a test whose
	// RUN_PIPELINE_TILL the test infrastructure doesn't check
	// (c.pipelineUnchecked).
	dt.rejects = len(dt.errors) > 0
	if !usesCheckType(t) && !c.pipelineUnchecked(t) && stopsBeforeCodegen[dt.pipeline] {
		dt.rejects = true
	}
	helpers, err := helperFiles(filepath.Join(c.suite, "helpers"), t)
	if err != nil {
		r.category, r.key, r.detail = catKc, "harness error", err.Error()
		return r, nil
	}
	// The unsupported features the parser finds, with recovery. A parse
	// error that isn't about a feature is kc rejecting the test, if kc
	// rejects it: a file kc's parser rejects that kotlinc's grammar
	// accepts kc lowers from psi's tree.
	var parseErrs []diag
	if c.comp.kotlinc == "" {
		var features []diag
		for _, d := range parseFeatures(append(t.files(), helpers...)) {
			if d.feature != "" {
				features = append(features, d)
			} else {
				parseErrs = append(parseErrs, d)
			}
		}
		if len(features) > 0 {
			r.category, r.keys = catUnsupported, unsupportedKeys(features, true)
			r.key = r.keys[0]
			r.detail = fmt.Sprintf("%s:%d: %s", features[0].file, features[0].line, features[0].msg)
			return r, dt
		}
	}
	dir := filepath.Join(c.work, fmt.Sprint(i))
	if !c.keep {
		defer os.RemoveAll(dir)
	}
	libs := libraries{
		// Without WITH_STDLIB, the test infrastructure gives kotlinc a
		// minimal standard library, which isn't published: the built-in
		// declarations, run, let and a few more. kc gets a copy of the
		// standard library cut down to it (see writeMinimalStdlib), so
		// that a test doesn't resolve what kotlinc doesn't, such as
		// listOf, UInt or an extension that takes the place of an
		// inapplicable member. Not Any?.hashCode() or toString(), which
		// nonNullAnyCalls takes out of the test's calls.
		stdlib:         true,
		minimal:        !stdlib,
		mockJDK:        dt.mockJDK,
		annotationsJVM: t.has("WITH_KOTLIN_JVM_ANNOTATIONS"),
		reflect:        t.has("WITH_REFLECT"),
		optIns:         t.values("OPT_IN"),
		foreign:        c.comp.foreignFor(t),
	}
	cr, err := c.comp.compile(t, dir, helpers, libs)
	if err != nil {
		r.category, r.key, r.detail = catKc, "harness error", err.Error()
		return r, nil
	}
	dt.kcWarns, dt.off = cr.warns, switchedOff(t, dt.marks)
	dt.dropped, dt.tried = cr.dropped, cr.tried
	rejected := false
	switch {
	case cr.crash != "":
		r.category, r.key = catCrash, cr.crash
		return r, dt
	case strings.Contains(cr.other, "runtime error: "):
		r.category, r.key, r.detail = catCrash, otherKey(cr.other), cr.other
		return r, dt
	case c.comp.kotlinc != "":
		rejected = !cr.ok
		r.detail = cr.other
	case !cr.ok && cr.other == "":
		if keys := unsupportedKeys(cr.diags, false); len(keys) > 0 {
			r.category, r.keys, r.key = catUnsupported, keys, keys[0]
			return r, dt
		}
		dt.kc = dropHelperNames(t, dropOffBackendErrors(t, dropSyntaxErrorAnchors(t, cr.diags)))
		// A backend error the test switches off doesn't make it invalid,
		// but kotlinc reports it: where the test is invalid without an
		// error marked, as with two delegated members of one signature
		// (kt34064.kt), it is what kotlinc rejects it for.
		rejected = len(dt.kc) > 0 || dt.rejects && len(dropHelperNames(t, cr.diags)) > 0
	}
	// A code generation error isn't a diagnostic: kc's checker accepted
	// the test.
	switch {
	case !dt.rejects && rejected && len(parseErrs) > 0:
		// Valid code kc's parser doesn't parse.
		r.category, r.keys = catUnsupported, unsupportedKeys(parseErrs, true)
		r.key = r.keys[0]
		r.detail = fmt.Sprintf("%s:%d: %s", parseErrs[0].file, parseErrs[0].line, parseErrs[0].msg)
	case dt.rejects && rejected:
		r.category, r.key = catRejectsInvalid, "on an expected line"
		if !dt.hitAny() && c.comp.kotlinc == "" {
			r.key = "elsewhere"
		}
	case !dt.rejects && !rejected:
		r.category = catAcceptsValid
	case dt.rejects:
		r.category = catAcceptsInvalid
		r.keys = dt.errorNames()
		if len(r.keys) == 0 {
			// Its errors are deprecations, which are errors in this
			// language version, or unmarked.
			for _, m := range dt.marks {
				if c.sev[m.name] == sevDeprecation && !slices.Contains(r.keys, m.name) {
					r.keys = append(r.keys, m.name)
				}
			}
		}
		if len(r.keys) == 0 {
			r.keys = []string{"(no error marked)"}
		}
		r.key = r.keys[0]
		if len(dt.errors) > 0 {
			e := dt.errors[0]
			r.detail = fmt.Sprintf("%s:%d: %s", e.file, e.line, e.name)
		}
	default:
		r.category = catRejectsValid
		if c.comp.kotlinc != "" {
			r.key = template(r.detail)
			break
		}
		d := dt.kc[0]
		r.key = template(d.msg)
		r.detail = fmt.Sprintf("%s:%d: %s", d.file, d.line, d.msg)
	}
	return r, dt
}

// stopsBeforeCodegen are the RUN_PIPELINE_TILL phases before the
// backend's code generation, CODEGEN (BACKEND before Kotlin 2.5), at
// which a test stops with errors: TestPhase in compiler/test-infrastructure.
// LOWERINGS, the lowerings before a klib's serialization, is what the
// tests whose error a lowering reports name.
var stopsBeforeCodegen = map[string]bool{"FRONTEND": true, "FIR2IR": true, "LOWERINGS": true}

// pipelineUnchecked reports whether Kotlin's test infrastructure at the
// tag doesn't check the test's RUN_PIPELINE_TILL, so that a phase before
// CODEGEN without an error marked is stale: kotlinc compiles the test.
// Only its marks then say whether it is invalid. At v2.5.0 that is so of
// a test with LANGUAGE_FEATURE_TOGGLED: its .disabled.kt variant runs
// without the PhasedPipelineChecker
// (AbstractFirLightTreeDiagnosticsWithLanguageFeatureDisabledTest) and
// copies the directive of the main file, and PhasedPipelineChecker's
// checkIfTestShouldBeUnmuted, which would report a main file that passes
// the phase it names, is empty. Later versions check both, and move
// such tests to CODEGEN. A test whose DIAGNOSTICS directive switches an
// error off still stops where it says, as the error is there.
// staleFrontend lists the other tests whose phase they moved.
func (c *diagConfig) pipelineUnchecked(t *test) bool {
	if staleFrontend[t.path] || backendCrash[t.path] {
		return true
	}
	if !t.has("LANGUAGE_FEATURE_TOGGLED") {
		return false
	}
	for _, v := range t.values("DIAGNOSTICS") {
		if n, ok := strings.CutPrefix(v, "-"); ok && c.sev[n] != sevWarning {
			return false
		}
	}
	return true
}

// staleFrontend are the tests without LANGUAGE_FEATURE_TOGGLED that stop
// at FRONTEND by their RUN_PIPELINE_TILL but mark no error and that
// kotlinc compiles, which Kotlin's later versions run to CODEGEN (see
// pipelineUnchecked): a frontend that accepts the missing type of a
// dependency's dependency, and a value class's secondary constructor,
// which gets no version overload (KT-87505), calls whose arguments
// context-sensitive resolution resolves, by their bounds, and a context
// property chosen over an extension property of a lambda receiver with
// EagerLambdaAnalysis, an overload taking a fun interface whose method
// returns Unit chosen for a lambda that ends in an endless loop, with
// EagerLambdaAnalysis too, a call that context-sensitive resolution resolves
// past an extension that a star import brings in (KT-89822), and a
// @JvmRecord class with a companion block, whose statics are no fields of
// the record (KT-89457), and a stdlib interface declared again from
// source with -Xallow-kotlin-package (KT-82772).
var staleFrontend = map[string]bool{
	"tests/callResolution/eagerLambdaAnalysis/propertyContextVsExtensionReceiver.kt":                                                  true,
	"tests/callResolution/eagerLambdaAnalysis/samAndLambda.kt":                                                                        true,
	"tests/contextSensitiveResolutionUsingExpectedType/alignmentWithCollectionLiterals/boundsFromShallowDependencies.kt":              true,
	"tests/contextSensitiveResolutionUsingExpectedType/alignmentWithCollectionLiterals/typeVariableExpectedType.kt":                   true,
	"tests/contextSensitiveResolutionUsingExpectedType/callArgumentPosition/bound.kt":                                                 true,
	"tests/contextSensitiveResolutionUsingExpectedType/callArgumentPosition/overload.kt":                                              true,
	"tests/contextSensitiveResolutionUsingExpectedType/callArgumentPosition/shadowedByUnrelatedExtensionCompanionBlocksStarImport.kt": true,
	"tests/j+k/missingTypeOfParameterInFakeOverride_1.kt":                                                                             true,
	"tests/testsWithJava17/jvmRecord/companionBlockMembers.kt":                                                                        true,
	"testsWithStdLib/j+k/mutableMapFromSources.kt":                                                                                    true,
	"testsWithStdLib/versionOverloads/valueClassSecondaryConstructor.kt":                                                              true,
}

// backendCrash are the tests that stop before CODEGEN by their
// RUN_PIPELINE_TILL but mark no error, because kotlinc's frontend accepts
// them and its JVM backend then crashes: the phase keeps the test
// infrastructure from running the backend, not from reporting an error.
// kotlinc 2.5.0 throws "Fake override should have at least one
// overridden descriptor" generating `toString()` of a value of a type
// parameter smart cast to `T & Any` by `!!` or `?.`; kc compiles them, and
// they run as Kotlin says. They count as valid.
var backendCrash = map[string]bool{
	"tests/nullableTypes/nullAssertOnTypeWithNullableUpperBound.kt": true,
	"tests/nullableTypes/safeCallOnTypeWithNullableUpperBound.kt":   true,
}

// backendMessages are the beginnings of kc's messages for the JVM
// backend's errors, which kc reports in its checker.
var backendMessages = map[string]string{
	"CONFLICTING_JVM_DECLARATIONS":                           "platform declaration clash",
	"CONFLICTING_INHERITED_JVM_DECLARATIONS":                 "inherited platform declarations clash",
	"ACCIDENTAL_OVERRIDE":                                    "accidental override",
	"DUPLICATE_CLASS_NAMES":                                  "duplicate JVM class name",
	"PRIVATE_TYPE_USED_IN_NON_PRIVATE_INLINE_FUNCTION_ERROR": "private type '",
}

// anchoredErrors are the errors kotlinc reports on a declaration or
// supertype entry, by the kinds of psi node they are reported on.
var anchoredErrors = map[string][]psi.Kind{
	"ABSTRACT_MEMBER_NOT_IMPLEMENTED":       {psi.KindCLASS, psi.KindOBJECT_DECLARATION},
	"ABSTRACT_CLASS_MEMBER_NOT_IMPLEMENTED": {psi.KindCLASS, psi.KindOBJECT_DECLARATION},
	"NO_RETURN_IN_FUNCTION_WITH_BLOCK_BODY": {psi.KindFUN, psi.KindPROPERTY_ACCESSOR},
	"FINAL_SUPERTYPE":                       {psi.KindSUPER_TYPE_ENTRY, psi.KindSUPER_TYPE_CALL_ENTRY, psi.KindDELEGATED_SUPER_TYPE_ENTRY},
	"SUPERTYPE_NOT_INITIALIZED":             {psi.KindSUPER_TYPE_ENTRY, psi.KindSUPER_TYPE_CALL_ENTRY, psi.KindDELEGATED_SUPER_TYPE_ENTRY},
}

// dropSyntaxErrorAnchors returns kc's errors without those of
// anchoredErrors whose declaration or supertype entry, the innermost of
// its kinds around the error's line, ends in a syntax error
// (psi.HasSyntaxErrors). The test infrastructure doesn't report them
// (their positioning strategy's isValid), though kotlinc does: in a
// class whose body ends in a syntax error, a member it doesn't implement.
func dropSyntaxErrorAnchors(t *test, ds []diag) []diag {
	trees := map[string]*psi.Snapshot{}
	tree := func(file string) *psi.Snapshot {
		s, ok := trees[file]
		if !ok {
			for _, f := range t.files() {
				if f.name == file {
					s = psi.Parse(f.name, f.text)
				}
			}
			trees[file] = s
		}
		return s
	}
	return slices.DeleteFunc(slices.Clone(ds), func(d diag) bool {
		kinds := anchoredErrors[d.name]
		if kinds == nil {
			return false
		}
		s := tree(d.file)
		if s == nil || len(s.Diagnostics()) == 0 {
			return false
		}
		var in psi.NodeRef
		psi.WalkNodes(s.RootNode(), func(n psi.NodeRef) bool {
			if !slices.Contains(kinds, n.NumericKind()) {
				return true
			}
			r := n.Range()
			from, _, err1 := s.Position(r.Start)
			to, _, err2 := s.Position(max(r.End-1, r.Start))
			if err1 == nil && err2 == nil && from <= d.line && d.line <= to {
				in = n // preorder: the last one is the innermost
			}
			return true
		})
		return in.Valid() && psi.HasSyntaxErrors(in)
	})
}

// dropOffBackendErrors returns kc's errors without those of the JVM
// backend that the test's DIAGNOSTICS directive switches off. The test
// infrastructure doesn't report them, though kotlinc does.
func dropOffBackendErrors(t *test, ds []diag) []diag {
	var off []string
	for _, v := range t.values("DIAGNOSTICS") {
		if p, ok := backendMessages[strings.TrimPrefix(v, "-")]; ok && strings.HasPrefix(v, "-") {
			off = append(off, p)
		}
	}
	if len(off) == 0 {
		return ds
	}
	return slices.DeleteFunc(slices.Clone(ds), func(d diag) bool {
		return slices.ContainsFunc(off, func(p string) bool { return strings.HasPrefix(d.msg, p) })
	})
}

// dropHelperNames returns ds without the errors of the names the helpers
// declare that kotlinc reports outside the test infrastructure (_, the
// CHECK_TYPE helpers'), as kotlincError leaves out kotlinc's, and, in a
// test with CHECK_TYPE, without UNDERSCORE_USAGE_WITHOUT_BACKTICKS, which
// the test infrastructure filters out of all its files (FirDiagnosticsHandler):
// a test calls the helper _<T>() unquoted.
func dropHelperNames(t *test, ds []diag) []diag {
	checkType := t.has("CHECK_TYPE")
	return slices.DeleteFunc(slices.Clone(ds), func(d diag) bool {
		return strings.HasPrefix(d.file, "helpers/") && strings.HasPrefix(d.msg, "names _, __, ___") ||
			checkType && strings.HasPrefix(d.msg, underscoreUsage)
	})
}

// underscoreUsage starts kc's message of UNDERSCORE_USAGE_WITHOUT_BACKTICKS.
const underscoreUsage = "names _, __, ___, ..., can be used only in back-ticks"

// hit reports whether kc reported an error on the line of e.
func (dt *diagTest) hit(e mark) bool {
	for _, d := range dt.kc {
		if d.file == e.file && d.line == e.line {
			return true
		}
	}
	return false
}

// named reports whether kc reported an error on the line of e under its
// name.
func (dt *diagTest) named(e mark) bool {
	for _, d := range dt.kc {
		if d.file == e.file && d.line == e.line && d.name == e.name {
			return true
		}
	}
	return false
}

// hitAny reports whether kc reported an error on the line of any
// expected error, or of any expected diagnostic if none is an error.
func (dt *diagTest) hitAny() bool {
	ms := dt.errors
	if len(ms) == 0 {
		ms = dt.marks
	}
	return slices.ContainsFunc(ms, dt.hit)
}

// errorNames returns the names of the test's expected errors, without
// duplicates.
func (dt *diagTest) errorNames() []string {
	var names []string
	for _, e := range dt.errors {
		if !slices.Contains(names, e.name) {
			names = append(names, e.name)
		}
	}
	return names
}

// reportDiagnostics writes the diagnostics mode's report.
func reportDiagnostics(c *diagConfig, rs []*result, dts []*diagTest, tag string) string {
	var sb strings.Builder
	cats := byCategory(rs)
	run := len(rs) - cats[catSkip]
	compilerName := "kc"
	if c.comp.kotlinc != "" {
		compilerName = "kotlinc (the harness's self-check)"
	}
	fmt.Fprintf(&sb, "# Kotlin's diagnostics tests on %s\n\n", compilerName)
	fmt.Fprintf(&sb, "The diagnostics tests of JetBrains/kotlin %s for the JVM (`compiler/testData/diagnostics/`: %s), each compiled by %s. A test's markup marks the diagnostics kotlinc reports, and its `RUN_PIPELINE_TILL` says whether kotlinc stops with errors before code generation (`FRONTEND`, `FIR2IR`, `LOWERINGS`) or goes on to the backend (`CODEGEN`). `bench/kotlin-tests.sh diagnostics` writes this file, and [docs/conformance.md](../../docs/conformance.md) explains it.\n\n",
		tag, strings.Join(diagSuites, ", "), compilerName)
	fmt.Fprintf(&sb, "Of %d test files, %d are skipped and %d run.\n\n", len(rs), cats[catSkip], run)
	fmt.Fprintf(&sb, "| Result | Tests | Share |\n|:---|---:|---:|\n")
	for _, cat := range []string{catRejectsInvalid, catAcceptsValid, catAcceptsInvalid, catRejectsValid, catUnsupported, catCrash} {
		fmt.Fprintf(&sb, "| %s | %d | %s |\n", cat, cats[cat], pct(cats[cat], run))
	}
	fmt.Fprintln(&sb)
	fmt.Fprintf(&sb, "*Rejects invalid* and *accepts valid* agree with kotlinc. *Accepts invalid* is code kotlinc rejects that kc compiles; *rejects valid*, code kotlinc compiles that kc's checker rejects. Both are bugs. A *parse/unsupported* test uses a feature kc doesn't support, which says nothing about its checks.\n\n")
	reject := 0
	for _, r := range rs {
		if r.category == catRejectsInvalid && r.key == "on an expected line" {
			reject++
		}
	}
	fmt.Fprintf(&sb, "Of the %d tests both reject, kc reports an error on the line of an expected one in %d.\n\n", cats[catRejectsInvalid], reject)

	// The expectations' consistency: the pipeline and the markup.
	frontendNoError, backendError, unknown := 0, 0, map[string]int{}
	for _, dt := range dts {
		if dt == nil {
			continue
		}
		switch {
		case dt.pipeline == "FRONTEND" && len(dt.errors) == 0:
			frontendNoError++
		case dt.pipeline == "CODEGEN" && len(dt.errors) > 0:
			backendError++
		}
		for _, m := range dt.marks {
			if c.sev[m.name] == "" {
				unknown[m.name]++
			}
		}
	}
	fmt.Fprintf(&sb, "A test is invalid if it stops before the backend or marks an error: one that runs to it (`CODEGEN`) can mark the JVM backend's errors, such as `CONFLICTING_JVM_DECLARATIONS`. Of the tests run, %d stop at `FRONTEND` but mark no error: most add the `CHECK_TYPE` helpers, whose names (`_`) kotlinc reports outside the test infrastructure, or have a `RUN_PIPELINE_TILL` the test infrastructure doesn't check (`LANGUAGE_FEATURE_TOGGLED`), and count as valid; the others leave their errors out with the `DIAGNOSTICS` directive. %d run to the backend and mark one. %d marked names have no declared severity (debug information, for one), and count as neither.\n\n",
		frontendNoError, backendError, len(unknown))

	if len(unknown) > 0 {
		var names []string
		for n := range unknown {
			names = append(names, n)
		}
		slices.SortFunc(names, func(a, b string) int {
			if d := unknown[b] - unknown[a]; d != 0 {
				return d
			}
			return strings.Compare(a, b)
		})
		for i, n := range names {
			names[i] = fmt.Sprintf("`%s` (%d)", n, unknown[n])
		}
		fmt.Fprintf(&sb, "The names without a severity: %s.\n\n", strings.Join(names, ", "))
	}

	fmt.Fprintf(&sb, "## Skipped\n\nTests for other platforms, that need language features off by default or compiler options, or modules other than plain dependencies, or whose FIR diagnostics aren't checked.\n\n")
	reportKeys(&sb, rs, catSkip, "Reason", 30, false)

	fmt.Fprintf(&sb, "## Accepts invalid\n\nTests kotlinc rejects that kc compiles, by the errors their markup expects. A test counts for each; *Only error* counts the tests it is the only expected error of, which implementing it alone would fix.\n\n")
	reportKeysSole(&sb, rs, catAcceptsInvalid, "Expected error", 60)

	fmt.Fprintf(&sb, "## Rejects valid\n\nTests kotlinc compiles that kc's checker rejects, by kc's first error, with names replaced by _.\n\n")
	reportKeys(&sb, rs, catRejectsValid, "First error", 40, false)

	fmt.Fprintf(&sb, "## Errors by diagnostic\n\nFor each expected error of the tests kc checked (not unsupported), whether kc reported an error on its line. Sorted by the errors kc missed.\n\n")
	byName := map[string]*nameRecall{}
	extra := map[string]int{}
	missed := map[string]map[string]int{}        // by cause, by name
	misnamed := map[string]int{}                 // by name and kc's names on its line
	misnamedKinds := map[string]map[string]int{} // by misnameKind, by name
	kcUnknown := map[string]int{}                // kc's error names kotlinc doesn't declare as errors
	for i, dt := range dts {
		if dt == nil || rs[i].category == catUnsupported || rs[i].category == catCrash || rs[i].category == catKc {
			continue
		}
		for _, e := range dt.errors {
			rc := byName[e.name]
			if rc == nil {
				rc = &nameRecall{name: e.name}
				byName[e.name] = rc
			}
			rc.expected++
			if dt.named(e) {
				rc.named++
			} else if n := dt.namesOn(e); n != "missed" {
				misnamed[e.name+"\t"+n]++
				k := dt.misnameKind(e)
				if misnamedKinds[k] == nil {
					misnamedKinds[k] = map[string]int{}
				}
				misnamedKinds[k][e.name]++
			}
			if dt.hit(e) {
				rc.hits++
			} else {
				cause := dt.missCause(rs[i].category, e)
				if missed[cause] == nil {
					missed[cause] = map[string]int{}
				}
				missed[cause][e.name]++
			}
		}
		// kc's errors on lines without an expected diagnostic.
		for _, d := range dt.stray() {
			extra[strayKey(d)]++
		}
		for _, d := range dt.kc {
			if d.name != "" && d.feature == "" && c.sev[d.name] != sevError {
				kcUnknown[d.name]++
			}
		}
	}
	var rl []*nameRecall
	totalExp, totalHit, totalNamed := 0, 0, 0
	for _, rc := range byName {
		rl = append(rl, rc)
		totalExp += rc.expected
		totalHit += rc.hits
		totalNamed += rc.named
	}
	slices.SortFunc(rl, func(a, b *nameRecall) int {
		if d := (b.expected - b.hits) - (a.expected - a.hits); d != 0 {
			return d
		}
		return strings.Compare(a.name, b.name)
	})
	// Only the diagnostics kc misses somewhere: the rest work.
	gaps := slices.DeleteFunc(slices.Clone(rl), func(rc *nameRecall) bool { return rc.hits == rc.expected })
	fmt.Fprintf(&sb, "kc reports %d of %d expected errors (%s) on their lines. Of the %d diagnostics expected, kc reports every one of %d on its line; the table lists the other %d.\n\n",
		totalHit, totalExp, pct(totalHit, totalExp), len(rl), len(rl)-len(gaps), len(gaps))
	if len(gaps) > 0 {
		fmt.Fprintf(&sb, "| Diagnostic | Expected | Reported | Missed |\n|:---|---:|---:|---:|\n")
		for _, rc := range gaps {
			fmt.Fprintf(&sb, "| `%s` | %d | %d | %d |\n", rc.name, rc.expected, rc.hits, rc.expected-rc.hits)
		}
		fmt.Fprintln(&sb)
	}
	reportMissCauses(&sb, missed, totalExp-totalHit)
	var nrl []nameRecall
	for _, rc := range rl {
		nrl = append(nrl, *rc)
	}
	reportNames(&sb, nrl, misnamed, misnamedKinds, kcUnknown, totalExp, totalHit, totalNamed)

	fmt.Fprintf(&sb, "## Errors kotlinc doesn't report\n\nkc's errors on lines where the markup expects no diagnostic, in the tests it checked, by their names, or by their messages with names replaced by _ for those kc doesn't name. Not those of an error the test's `DIAGNOSTICS` directive switches off, which kotlinc reports too, as far as kc's messages name it. In a test kotlinc compiles, one is a false error; in one it rejects, it can also be the same error on another line, or one kotlinc doesn't report after a first.\n\n")
	type kc struct {
		key string
		n   int
	}
	var el []kc
	for k, n := range extra {
		el = append(el, kc{k, n})
	}
	slices.SortFunc(el, func(a, b kc) int {
		if a.n != b.n {
			return b.n - a.n
		}
		return strings.Compare(a.key, b.key)
	})
	fmt.Fprintf(&sb, "| Error | Count |\n|:---|---:|\n")
	for i, e := range el {
		if i == 30 {
			fmt.Fprintf(&sb, "| *%d more* | |\n", len(el)-i)
			break
		}
		fmt.Fprintf(&sb, "| %s | %d |\n", cell(e.key), e.n)
	}
	fmt.Fprintln(&sb)

	fmt.Fprintf(&sb, "## Unsupported features\n\nBy the features the parser (with error recovery) and the checker found. A test counts for each.\n\n")
	reportKeys(&sb, rs, catUnsupported, "Feature", 30, true)
	fmt.Fprintf(&sb, "### Greedy order\n\nAt each step, the feature that unblocks the most tests given the ones before it.\n\n")
	reportGreedy(&sb, rs, 20)

	if cats[catCrash] > 0 {
		fmt.Fprintf(&sb, "## Crashes\n\n")
		reportKeys(&sb, rs, catCrash, "Panic", 1000, false)
	}

	reportWarnings(&sb, c, rs, dts)
	return sb.String()
}

// reportMissCauses writes the expected errors kc missed by their cause
// (missCause), each with the diagnostics it misses most.
func reportMissCauses(sb *strings.Builder, missed map[string]map[string]int, total int) {
	fmt.Fprintf(sb, "### Missed errors by cause\n\n")
	fmt.Fprintf(sb, "Why kc reports no error on the line of an expected one, the first that applies: *%s*, it compiled the test; *%s*, the test has no `WITH_STDLIB`, which gives kotlinc the test infrastructure's minimal standard library, and the error is an unsigned literal, a name, index operator or package that only the full one, which kc gets, declares (`println`, `listOf`, `MutableMap.set`, `kotlin.math`), or the test has no `FULL_JDK`, which gives kotlinc the mock JDK, and the error is an import of a package or a member that only the real one has (`java.util.function`, `Method.parameters`); *%s*, kc's parser rejected the code, and kc checked it as recovered from kotlinc's grammar, and the error is in a statement or declaration that recovery left out; *%s*, the error is in a module after one that failed, which isn't compiled; *%s*, kc reported an error within %d lines of it on a line the markup expects none on (most likely the error, at another position); *%s*, none of those.\n\n",
		causeAccepted, causeEnvironment, causeParse, causeModule, causeNearby, cascadeLines, causeMissingCheck)
	fmt.Fprintf(sb, "| Cause | Missed | Share | Most missed |\n|:---|---:|---:|:---|\n")
	for _, cause := range causes {
		byName := missed[cause]
		n := 0
		type named struct {
			name string
			n    int
		}
		var ns []named
		for name, k := range byName {
			n += k
			ns = append(ns, named{name, k})
		}
		slices.SortFunc(ns, func(a, b named) int {
			if a.n != b.n {
				return b.n - a.n
			}
			return strings.Compare(a.name, b.name)
		})
		var top []string
		for i, x := range ns {
			if i == 5 {
				break
			}
			top = append(top, fmt.Sprintf("`%s` %d", x.name, x.n))
		}
		fmt.Fprintf(sb, "| %s | %d | %s | %s |\n", cause, n, pct(n, total), strings.Join(top, ", "))
	}
	fmt.Fprintln(sb)
}

// reportKeysSole writes reportKeys's table with the Only column named
// for errors.
func reportKeysSole(sb *strings.Builder, rs []*result, category, keyName string, limit int) {
	var t strings.Builder
	reportKeys(&t, rs, category, keyName, limit, true)
	sb.WriteString(strings.Replace(t.String(), "| Only blocker |", "| Only error |", 1))
}

// strayKey is the key of d, one of kc's errors on a line without an
// expected diagnostic, in the report: its name, or its message with
// names replaced by _ if kc doesn't name it.
func strayKey(d diag) string {
	if d.name != "" {
		return d.name
	}
	return template(d.msg)
}

// nameRecall is how many of the expected errors of a diagnostic kc
// reports on their lines, and how many of those under its name.
type nameRecall struct {
	name                  string
	expected, hits, named int
}

// reportNames writes how many of the expected errors kc reports under
// kotlinc's names, the diagnostics it names least, the names it gives
// those it doesn't, and the names of its errors that kotlinc doesn't
// declare as errors.
func reportNames(sb *strings.Builder, rl []nameRecall, misnamed map[string]int, kinds map[string]map[string]int, unknown map[string]int, totalExp, totalHit, totalNamed int) {
	fmt.Fprintf(sb, "### Errors by name\n\n")
	fmt.Fprintf(sb, "kc reports %d of the %d expected errors (%s) on their lines under kotlinc's names, and %d (%s of those it reports on their lines) under other names: the error is found, but called something else, or kc reports another error first. [diagnostics-misnamed.tsv](diagnostics-misnamed.tsv) lists each expected error kc doesn't report under its name, with the names kc reports on its line.\n\n",
		totalNamed, totalExp, pct(totalNamed, totalExp), totalHit-totalNamed, pct(totalHit-totalNamed, totalHit))
	reportMisnameKinds(sb, kinds)
	slices.SortFunc(rl, func(a, b nameRecall) int {
		if d := (b.hits - b.named) - (a.hits - a.named); d != 0 {
			return d
		}
		return strings.Compare(a.name, b.name)
	})
	fmt.Fprintf(sb, "The diagnostics kc reports most often under other names:\n\n| Diagnostic | Expected | Reported | Named | Other name |\n|:---|---:|---:|---:|---:|\n")
	for i, rc := range rl {
		if i == 40 || rc.hits == rc.named {
			break
		}
		fmt.Fprintf(sb, "| `%s` | %d | %d | %d | %d |\n", rc.name, rc.expected, rc.hits, rc.named, rc.hits-rc.named)
	}
	fmt.Fprintln(sb)
	type pair struct {
		key string
		n   int
	}
	var ps []pair
	for k, n := range misnamed {
		ps = append(ps, pair{k, n})
	}
	slices.SortFunc(ps, func(a, b pair) int {
		if a.n != b.n {
			return b.n - a.n
		}
		return strings.Compare(a.key, b.key)
	})
	fmt.Fprintf(sb, "What kc reports instead, by the expected error and kc's names of the errors on its line (`-` for an error kc doesn't name):\n\n| Expected | kc | Count |\n|:---|:---|---:|\n")
	for i, p := range ps {
		if i == 40 {
			fmt.Fprintf(sb, "| *%d more* | | |\n", len(ps)-i)
			break
		}
		exp, kc, _ := strings.Cut(p.key, "\t")
		fmt.Fprintf(sb, "| `%s` | %s | %d |\n", exp, cell(kc), p.n)
	}
	fmt.Fprintln(sb)
	if len(unknown) > 0 {
		var us []string
		for n, k := range unknown {
			us = append(us, fmt.Sprintf("`%s` (%d)", n, k))
		}
		slices.Sort(us)
		fmt.Fprintf(sb, "Names kc gives its errors that kotlinc doesn't declare as errors (a plugin's, or a mistake): %s.\n\n", strings.Join(us, ", "))
	}
}

// reportMisnameKinds writes how many of the errors kc reports on their
// lines only under other names are of each misnameKind, with the names
// of each kind most often.
func reportMisnameKinds(sb *strings.Builder, kinds map[string]map[string]int) {
	total := func(k string) int {
		n := 0
		for _, c := range kinds[k] {
			n += c
		}
		return n
	}
	fmt.Fprintf(sb, "Of those, %d are *secondary*: each of kc's errors on the line is another diagnostic the line expects, so kc found the line's error but not this one, which kotlinc reports as well, most often as a consequence of the first. %d are *other name*: none of kc's errors on the line is expected there, so kc called the error something else or reported another first. %d are *mixed*.\n\n",
		total(misnamedSecondary), total(misnamedOther), total(misnamedMixed))
	fmt.Fprintf(sb, "| Kind | Errors | Most often |\n|:---|---:|:---|\n")
	for _, k := range []string{misnamedSecondary, misnamedOther, misnamedMixed} {
		type pair struct {
			name string
			n    int
		}
		var ps []pair
		for n, c := range kinds[k] {
			ps = append(ps, pair{n, c})
		}
		slices.SortFunc(ps, func(a, b pair) int {
			if a.n != b.n {
				return b.n - a.n
			}
			return strings.Compare(a.name, b.name)
		})
		var most []string
		for i, p := range ps {
			if i == 5 {
				break
			}
			most = append(most, fmt.Sprintf("`%s` %d", p.name, p.n))
		}
		fmt.Fprintf(sb, "| %s | %d | %s |\n", k, total(k), strings.Join(most, ", "))
	}
	fmt.Fprintln(sb)
}

// withStdlibDirs are the directories whose tests kotlinc's test
// infrastructure compiles with WITH_STDLIB, whether or not they say so:
// BaseDiagnosticConfiguration's, and the JDK 21 tests', which call
// listOf without it and expect no error.
var withStdlibDirs = []string{"testsWithStdLib/", "tests/unsignedTypes/", "tests/collectionLiterals/stdlibTypes/", "tests/jvm/", "tests/testsWithJava17/", "tests/testsWithJava21/"}

// withStdlib reports whether the test compiles against the standard
// library, not the minimal one: it has WITH_STDLIB, or WITH_REFLECT, which
// gives kotlinc both, or WITH_COROUTINES, whose helpers kotlinc compiles
// without errors with the standard library's startCoroutine and
// Result.getOrThrow, or is in one of withStdlibDirs.
func withStdlib(t *test) bool {
	if t.has("WITH_STDLIB") || t.has("WITH_REFLECT") || t.has("WITH_COROUTINES") {
		return true
	}
	for _, d := range withStdlibDirs {
		if strings.HasPrefix(t.path, d) {
			return true
		}
	}
	return false
}

package main

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// foreignSuite holds the tests of Java's nullability annotations, those
// of third parties (JSR-305, jSpecify, androidx, ...) among them, which
// kotlinc's test infrastructure compiles against the annotations' sources
// in the checkout's third-party/ (see foreignRoots).
const foreignSuite = "foreignAnnotationsTests/"

// foreignRoots are the annotation sources, relative to the checkout, that
// the tests of each of the suite's directories compile against, as
// kotlinc's AbstractForeignAnnotationsTest gives them (ANNOTATIONS_PATH),
// with JSR-305's (JvmForeignAnnotationsConfigurator's jsr305 jar), which
// all of them get.
var foreignRoots = []struct{ prefix, root string }{
	{foreignSuite + "tests/", "third-party/annotations"},
	{foreignSuite + "java8Tests/", "third-party/java8-annotations"},
	{foreignSuite + "java11Tests/", "third-party/java9-annotations"},
}

// foreignJSR305 is JSR-305's sources, relative to the checkout, and
// foreignJSR305Test the nicknames and defaults of JSR-305 that the tests
// use (MyNonnull, test.NonNullApi), which the test infrastructure gives
// them with WITH_JSR305_TEST_ANNOTATIONS.
const (
	foreignJSR305     = "third-party/jsr305"
	foreignJSR305Test = "compiler/testData/diagnostics/helpers/jsr305_test_annotations"
)

// foreignStubs holds the sources of the annotations that kotlinc's test
// infrastructure takes from Maven, not from the checkout: Vert.x's
// @Nullable and Jakarta's @Nullable and @Nonnull, with the targets and
// retention of the versions it takes. All of the suite's tests compile
// against them.
//
//go:embed stubs
var foreignStubs embed.FS

// foreignSkip returns why a test isn't run for its annotations' report
// levels, or "": kc has kotlinc's options to set them (-Xjsr305,
// -Xjspecify-annotations and -Xnullability-annotations; see jsr305Flags,
// jspecifyFlags and nullabilityFlags), but not ANNOTATIONS_PATH's.
func foreignSkip(t *test) string {
	if !strings.HasPrefix(t.path, foreignSuite) {
		return ""
	}
	if t.has("ANNOTATIONS_PATH") {
		return "ANNOTATIONS_PATH"
	}
	for _, f := range t.files() {
		// A JSR-305 annotation's own report level, @UnderMigration's,
		// which the test infrastructure's markup follows where the global
		// level isn't warn and no under-migration level is set, but
		// kotlinc's command line doesn't: there, -Xjsr305's global level
		// is its under-migration level too.
		if strings.Contains(f.text, "@UnderMigration") && !t.has("JSR305_MIGRATION_REPORT") && slices.ContainsFunc(t.values("JSR305_GLOBAL_REPORT"), func(v string) bool { return v != "warn" }) {
			return "@UnderMigration"
		}
	}
	return ""
}

// jsr305Flags returns the -Xjsr305 flags of test t's JSR-305 directives,
// for both compilers, as kotlinc's JvmForeignAnnotationsConfigurator sets
// them: JSR305_GLOBAL_REPORT's level, JSR305_MIGRATION_REPORT's as
// under-migration, and JSR305_SPECIAL_REPORT's annotations' (MyNonnull:strict).
func jsr305Flags(t *test) []string {
	var flags []string
	for _, v := range t.values("JSR305_GLOBAL_REPORT") {
		flags = append(flags, "-Xjsr305="+v)
	}
	for _, v := range t.values("JSR305_MIGRATION_REPORT") {
		flags = append(flags, "-Xjsr305=under-migration:"+v)
	}
	for _, v := range t.values("JSR305_SPECIAL_REPORT") {
		flags = append(flags, "-Xjsr305=@"+v)
	}
	return flags
}

// jspecifyFlags returns the -Xjspecify-annotations flag of test t's
// JSPECIFY_STATE, for both compilers, as kotlinc's
// JvmForeignAnnotationsConfigurator sets the level of jSpecify's
// annotations by it, of foreignSuite or not (tests/smartCasts/kt87278/
// sets it).
func jspecifyFlags(t *test) []string {
	var flags []string
	for _, v := range t.values("JSPECIFY_STATE") {
		flags = append(flags, "-Xjspecify-annotations="+v)
	}
	return flags
}

// nullabilityFlags returns the -Xnullability-annotations flags of test
// t's NULLABILITY_ANNOTATIONS, for both compilers, as kotlinc's
// JvmForeignAnnotationsConfigurator sets the annotations' report levels
// by it: a list separated by commas of @fq.name:level.
func nullabilityFlags(t *test) []string {
	var flags []string
	for _, v := range t.values("NULLABILITY_ANNOTATIONS") {
		for item := range strings.SplitSeq(v, ",") {
			if item = strings.TrimSpace(item); item != "" {
				flags = append(flags, "-Xnullability-annotations="+item)
			}
		}
	}
	return flags
}

// buildForeign compiles the annotations of foreignRoots and JSR-305's in
// the checkout kotlin with javac into directories under work, and
// records them in c.foreign. Without the sources (an older checkout), it
// records nothing, and the suite's tests compile without them.
func (c *compiler) buildForeign(kotlin, work string) error {
	jsr := filepath.Join(work, "foreign", "jsr305")
	if ok, err := c.javacTree(filepath.Join(kotlin, foreignJSR305), jsr, nil); err != nil || !ok {
		return err
	}
	cp := []string{jsr}
	stubSrc := filepath.Join(work, "foreign", "stubs-src")
	if err := os.RemoveAll(stubSrc); err != nil {
		return err
	}
	if err := os.CopyFS(stubSrc, foreignStubs); err != nil {
		return err
	}
	stubs := filepath.Join(work, "foreign", "stubs")
	if ok, err := c.javacTree(stubSrc, stubs, nil); err != nil {
		return err
	} else if ok {
		cp = append(cp, stubs)
	}
	if c.annotationsJVM != "" {
		// And kotlin-annotations-jvm, which the configurator adds
		// (jvmAnnotationsForTests), whose @UnderMigration the test
		// annotations use.
		cp = append(cp, c.annotationsJVM)
	}
	jsrTest := filepath.Join(work, "foreign", "jsr305-test")
	if ok, err := c.javacTree(filepath.Join(kotlin, foreignJSR305Test), jsrTest, cp); err != nil {
		return err
	} else if ok {
		cp = append(cp, jsrTest)
	}
	c.foreign = map[string][]string{}
	for _, r := range foreignRoots {
		out := filepath.Join(work, "foreign", filepath.Base(r.root))
		ok, err := c.javacTree(filepath.Join(kotlin, r.root), out, cp)
		if err != nil {
			return err
		}
		if ok {
			c.foreign[r.prefix] = append([]string{out}, cp...)
		}
	}
	return nil
}

// javacTree compiles the Java sources under src into out against cp, and
// reports whether src has sources. A module-info.java among them, as
// java9-annotations' (module java9_annotations), makes out a named Java
// module, as the tests' module-info.java files require it.
func (c *compiler) javacTree(src, out string, cp []string) (bool, error) {
	var javas []string
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".java") {
			javas = append(javas, p)
		}
		return nil
	})
	if os.IsNotExist(err) || len(javas) == 0 {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return false, err
	}
	if err := c.compileJava(out, cp, javas); err != nil {
		return false, fmt.Errorf("%s: %v", src, err)
	}
	return true, nil
}

// foreignFor returns the class path of the annotations test t compiles
// against: those of its directory of foreignSuite, java8-annotations' for
// another test with ENABLE_FOREIGN_ANNOTATIONS, as jSpecify's and the
// JetBrains annotations that are type annotations, which its markup
// reads (j+k/jSpecifyWithVarargs.kt's @NotNull String...), or none.
func (c *compiler) foreignFor(t *test) []string {
	for _, r := range foreignRoots {
		if strings.HasPrefix(t.path, r.prefix) {
			return c.foreign[r.prefix]
		}
	}
	if t.has("ENABLE_FOREIGN_ANNOTATIONS") {
		return c.foreign[foreignSuite+"java8Tests/"]
	}
	return nil
}

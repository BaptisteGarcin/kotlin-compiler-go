package check

import (
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
)

// jdkLibrary returns a library of the JDK and the standard library, or
// skips the test if either is missing.
func jdkLibrary(t *testing.T) *Library {
	t.Helper()
	lib, err := classpath.FindStdlib()
	if err != nil {
		t.Skip(err)
	}
	jdk, err := classpath.FindJDK()
	if err != nil {
		t.Skip(err)
	}
	cp, err := classpath.Open(jdk, []string{lib})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cp.Close() })
	return NewLibrary(cp)
}

// TestStarQualifierDefault checks the root of a qualifier that two star
// imports give classifiers of: as K2's resolveRootPartOfQualifier, it
// skips their scope for the default imports'
// (testsWithStdLib/resolve/ambiguousTypeReferences/qualifierForStaticCase.kt).
func TestStarQualifierDefault(t *testing.T) {
	lib := jdkLibrary(t)
	srcs := map[string]string{
		"some/Map.kt":  "package some\n\nclass Map {\n    companion object {\n        fun of() = 42\n    }\n}\n",
		"other/Map.kt": "package other\n\nclass Map\n",
		// some.Map has a companion with an of, but Map is
		// kotlin.collections.Map's, which has none.
		"test.kt": "import java.util.*\nimport some.*\n\nfun test() = Map.of()\n",
		// Neither star import's Map is a value: the same.
		"test2.kt": "import java.util.*\nimport other.*\n\nfun test2() = Map.of()\n",
		// One star import: java.util.Map's static of.
		"test3.kt": "import java.util.*\n\nfun test3() = Map.of<String, String>()\n",
		// An explicit import: some.Map's companion.
		"test4.kt": "import some.Map\n\nfun test4() = Map.of()\n",
	}
	got, _ := checkOnly(t, lib, srcs, "", Options{})
	var errs []string
	for _, d := range got {
		if f := strings.Fields(d); f[1] != "PLATFORM_CLASS_MAPPED_TO_KOTLIN" {
			errs = append(errs, f[0]+" "+f[1])
		}
	}
	want := []string{
		"test.kt:4:18 UNRESOLVED_REFERENCE",
		"test2.kt:4:19 UNRESOLVED_REFERENCE",
	}
	if !slices.Equal(errs, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMetroOptionalBindingBehavior compiles programs with Metro's option
// optional-binding-behavior, as Metro's tests with
// OPTIONAL_DEPENDENCY_BEHAVIOR: by default, a parameter with a default
// value is an optional dependency; with REQUIRE_OPTIONAL_BINDING only if
// it is also annotated @OptionalBinding; with DISABLED never. The library's
// constructors and providers are optional as the program's option has
// it, whichever compiler compiled them.
func TestMetroOptionalBindingBehavior(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	lib := stdlib()
	rt, _ := metroJars()
	if lib == "" || rt == "" {
		t.Skip("kotlin-stdlib.jar or Metro 1.6.0's runtime not found")
	}
	const header = "import dev.zacsweers.metro.*\n"
	// DefaultWorksWithoutAnnotation and RequiredAnnotationWorksWhenPresent.
	const plainLib = "@Inject class Example(val value: String? = null)\ninterface Base { val int: Int\n  @Provides fun provideInt(long: Long? = null): Int = long?.toInt() ?: 3 }\n"
	const annotatedLib = "@Inject class Example(@OptionalBinding val value: String? = null)\ninterface Base { val int: Int\n  @Provides fun provideInt(@OptionalBinding long: Long? = null): Int = long?.toInt() ?: 3 }\n"
	const app = "import lib.*\n@DependencyGraph interface AppGraph : Base { val example: Example; val exampleFactory: () -> Example }\n" +
		"fun main() { val g = createGraph<AppGraph>(); println(\"${g.example.value} ${g.exampleFactory().value} ${g.int}\") }\n"
	for name, tc := range map[string]struct {
		behavior, libSrc string
		missing          bool // the app's graph has missing bindings
	}{
		"default":                {"DEFAULT", plainLib, false},
		"require, annotated":     {"REQUIRE_OPTIONAL_BINDING", annotatedLib, false},
		"require, not annotated": {"REQUIRE_OPTIONAL_BINDING", plainLib, true},
		"disabled":               {"DISABLED", plainLib, true},
	} {
		options := map[string]string{"optional-binding-behavior": tc.behavior}
		for _, libCompiler := range []string{"kotlinc", "kc"} {
			t.Run(name+"/lib by "+libCompiler, func(t *testing.T) {
				libOptions := options
				if libCompiler == "kc" {
					libOptions = map[string]string{"optional-binding-behavior": tc.behavior, "generate-factories": "true"}
				}
				libOut := metroCompile(t, libCompiler, "lib", "package lib\n"+header+tc.libSrc, libOptions, []string{lib, rt})
				if !tc.missing {
					for _, appCompiler := range []string{"kc", "kotlinc"} {
						appOut := metroCompile(t, appCompiler, "app", "package app\n"+header+app, options, []string{lib, rt, libOut})
						runMetroMain(t, java, "app.AppKt", []string{appOut, libOut, rt, lib}, "null null 3\n")
					}
					return
				}
				file := filepath.Join(t.TempDir(), "app.kt")
				os.WriteFile(file, []byte("package app\n"+header+app), 0o644)
				err := Compile([]string{file}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, rt, libOut}, ModuleName: "app", Metro: true, MetroOptions: options})
				if err == nil || !strings.Contains(err.Error(), "[Metro/MissingBinding]") {
					t.Errorf("got %v, want a [Metro/MissingBinding]", err)
				}
			})
		}
	}
	// The module's own: DisabledResultsInMissingBindings,
	// RequiredAnnotationResultsInMissingBindings,
	// OptionalBindingErrorIfDisabled and
	// OptionalBindingParamRequiresDefaultValue.
	const own = "@Inject class Example(val value: String? = null)\n@DependencyGraph interface AppGraph { val example: Example\n  val int: Int\n  @Provides fun provideInt(long: Long? = null): Int = long?.toInt() ?: 3 }\n"
	for name, tc := range map[string]struct {
		behavior, src, want string
	}{
		"disabled": {"DISABLED", own, "[Metro/MissingBinding]"},
		"require":  {"REQUIRE_OPTIONAL_BINDING", own, "[Metro/MissingBinding]"},
		"disabled, annotated function": {"DISABLED", "@DependencyGraph interface AppGraph {\n  @Provides fun provideString(@OptionalBinding value: Int = 3): String = value.toString() }\n",
			"4:48: @OptionalBinding is disabled in this project."},
		"disabled, annotated constructor": {"DISABLED", "@Inject class Example(@OptionalBinding val value: Int = 3)\n",
			"3:44: @OptionalBinding is disabled in this project."},
		"require, no default": {"REQUIRE_OPTIONAL_BINDING", "@DependencyGraph interface AppGraph {\n  @Provides fun provideString(@OptionalBinding value: Int): String = value.toString() }\n",
			"4:55: @OptionalBinding-annotated parameters must have a default value."},
		"default, no default": {"DEFAULT", "@Inject class Example(@OptionalBinding val value: Int)\n",
			"3:51: @OptionalBinding-annotated parameters must have a default value."},
		"invalid": {"SOMETIMES", own, "Metro option optional-binding-behavior=SOMETIMES is not one of"},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "app.kt")
			os.WriteFile(file, []byte("package app\n"+header+tc.src), 0o644)
			err := Compile([]string{file}, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib, rt}, ModuleName: "app", Metro: true, MetroOptions: map[string]string{"optional-binding-behavior": tc.behavior}})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %s", err, tc.want)
			}
		})
	}
}

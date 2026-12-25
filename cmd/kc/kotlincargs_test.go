package main

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// TestKotlincOptions checks the options of kotlinc's that kc translates,
// ignores, refuses or doesn't know.
func TestKotlincOptions(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.kt")
	if err := os.WriteFile(src, []byte("@Deprecated(\"old\") fun f() = 1\nfun g() = f()\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const deprecated = "'f' is deprecated. old"
	for _, tc := range []struct {
		flags []string
		code  int
		want  string // a substring of the output, or none if empty
	}{
		{[]string{"-nowarn", "-Xcontext-parameters", "-progressive", "-Xbackend-threads=0", "-Xuse-fast-jar-file-system"}, 0, ""},
		{[]string{"-nowarn", "-no-stdlib", "-no-reflect", "-Xfriend-paths=x.jar,y.jar"}, 0, ""},
		{[]string{"-Xno-such-option"}, 0, "flag is not supported by this version of the compiler: -Xno-such-option"},
		{[]string{"-Xjava-direct"}, 2, "kc doesn't support kotlinc's option -Xjava-direct"},
		{[]string{"-nowarn", "-Xplugin=/lib/kotlin-allopen-compiler-plugin.jar"}, 0, ""},
		{[]string{"-Xplugin=/lib/other-plugin.jar"}, 2, "kc doesn't have the compiler plugin /lib/other-plugin.jar"},
		{[]string{"-nowarn", "-lombok"}, 0, ""},
		{[]string{"-Xplugin=/lib/kotlin-lombok-compiler-plugin.jar"}, 0, "Lombok Kotlin compiler plugin is an experimental feature."},
		{[]string{"-lombok", "-P", "plugin:org.jetbrains.kotlin.lombok:config=/no/lombok.config"}, 0, "lombok.config file not found: "},
		{[]string{"-nowarn", "-compose", "-P", "plugin:androidx.compose.compiler.plugins.kotlin:sourceInformation=true,plugin:androidx.compose.compiler.plugins.kotlin:featureFlag=-PausableComposition"}, 0, ""},
		{[]string{"-compose", "-P", "plugin:androidx.compose.compiler.plugins.kotlin:stabilityConfigurationPath=/no/stable.conf"}, 0, "Stability configuration file not found at /no/stable.conf"},
		{[]string{"-compose", "-P", "plugin:androidx.compose.compiler.plugins.kotlin:reportsDestination=/no"}, 0, "kc doesn't write Compose's reports and metrics"},
		{[]string{"-compose", "-P", "plugin:androidx.compose.compiler.plugins.kotlin:liveLiterals=true"}, 2, "unsupported option liveLiterals=true"},
		{[]string{"-nowarn", "-serialization", "-P", "plugin:org.jetbrains.kotlinx.serialization:disableIntrinsic=true"}, 0, ""},
		{[]string{"-nowarn", "-P", "plugin:org.jetbrains.kotlin.parcelize:additionalAnnotation=p.Parcel"}, 0, ""},
		{nil, 0, deprecated},
		{[]string{"-Xwarning-level=DEPRECATION:disabled"}, 0, ""},
		{[]string{"-Xwarning-level=DEPRECATION:error"}, 1, deprecated},
		{[]string{"-Werror"}, 1, deprecated},
		{[]string{"-Werror", "-Xwarning-level=DEPRECATION:warning"}, 0, deprecated},
		{[]string{"-Xwarning-level=DEPRECATION:loud"}, 2, "incorrect value for warning level: loud"},
		{[]string{"-Xannotation-default-target=all"}, 2, "incorrect value for argument '-Xannotation-default-target'"},
		{[]string{"-Xjvm-default=some"}, 2, "unsupported -Xjvm-default=some"},
		{[]string{"-nowarn", "-language-version", "2.3"}, 0, ""},
		{[]string{"-language-version", "1.9"}, 2, "1.9"},
	} {
		var stderr strings.Builder
		// The options may follow the files.
		args := append([]string{"-no-jdk", "-d", filepath.Join(dir, "out"), src}, tc.flags...)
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

// TestJar writes a program to a jar with the libraries it runs with.
func TestJar(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.kt")
	if err := os.WriteFile(src, []byte("package p\nfun main(args: Array<String>) {}\nclass C\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lib := func(name, class string) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		for _, n := range []string{"META-INF/MANIFEST.MF", class} {
			if _, err := z.Create(n); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cp := strings.Join([]string{lib("kotlin-stdlib-jdk8-2.5.0.jar", "no/N.class"), lib("kotlin-stdlib-2.5.0.jar", "s/S.class"), lib("kotlin-reflect.jar", "r/R.class")}, string(os.PathListSeparator))
	for _, tc := range []struct {
		flags []string
		want  []string
	}{
		{nil, nil},
		{[]string{"-include-runtime"}, []string{"s/S.class", "r/R.class"}},
		{[]string{"-include-runtime", "-no-reflect"}, []string{"s/S.class"}},
	} {
		jar := filepath.Join(dir, "sub", "o.jar")
		var stderr strings.Builder
		code, err := compile(append([]string{"-no-jdk", "-cp", cp, "-d", jar, src}, tc.flags...), &stderr, nil)
		if err != nil || code != 0 {
			t.Fatalf("%v: exit %d, %v:\n%s", tc.flags, code, err, stderr.String())
		}
		z, err := zip.OpenReader(jar)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, f := range z.File {
			names = append(names, f.Name)
		}
		m, err := z.File[0].Open()
		if err != nil {
			t.Fatal(err)
		}
		manifest, _ := io.ReadAll(m)
		m.Close()
		z.Close()
		want := append([]string{"META-INF/MANIFEST.MF", "META-INF/main.kotlin_module", "p/AKt.class", "p/C.class"}, tc.want...)
		if !slices.Equal(names, want) {
			t.Errorf("%v: entries %q, want %q", tc.flags, names, want)
		}
		if want := "Manifest-Version: 1.0\r\nCreated-By: JetBrains Kotlin\r\nMain-Class: p.AKt\r\n\r\n"; string(manifest) != want {
			t.Errorf("%v: manifest %q, want %q", tc.flags, manifest, want)
		}
	}
}

// TestLanguageVersion checks the version the metadata says.
func TestLanguageVersion(t *testing.T) {
	stdlib := filepath.Join(os.Getenv("KOTLIN_HOME"), "lib", "kotlin-stdlib.jar")
	if _, err := os.Stat(stdlib); err != nil {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "a.kt")
	if err := os.WriteFile(src, []byte("class C\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var last []byte
	for _, v := range []string{"2.5", "2.4", "2.3"} {
		var stderr strings.Builder
		if code, err := compile([]string{"-nowarn", "-cp", stdlib, "-d", dir, "-language-version", v, src}, &stderr, nil); err != nil || code != 0 {
			t.Fatalf("%s: exit %d, %v:\n%s", v, code, err, stderr.String())
		}
		b, err := os.ReadFile(filepath.Join(dir, "C.class"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := classfile.Parse(b); err != nil {
			t.Errorf("%s: %v", v, err)
		}
		if string(b) == string(last) {
			t.Errorf("%s: the same class file as the version after it", v)
		}
		last = b
	}
}

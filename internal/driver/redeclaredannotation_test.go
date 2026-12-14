package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/check"
)

// TestRedeclaredTypeAnnotation checks that a Java source's JSR-305
// nickname that a Kotlin source redeclares (an error) as a type
// annotation is read by the Kotlin class's targets, as K2 resolves it:
// on a method returning an array it annotates the element, and the array
// is nullable as in the method it overrides, as kotlinc's
// jsr305/overrideWithTypeUseInClasspathWithArray.kt.
func TestRedeclaredTypeAnnotation(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	tmp := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(tmp, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	srcs := []string{
		write("javax/annotation/meta/When.java", "package javax.annotation.meta;\npublic enum When { ALWAYS, UNKNOWN, MAYBE, NEVER }\n"),
		write("javax/annotation/meta/TypeQualifier.java", "package javax.annotation.meta;\nimport java.lang.annotation.*;\n@Documented @Target(ElementType.ANNOTATION_TYPE) @Retention(RetentionPolicy.RUNTIME)\npublic @interface TypeQualifier { Class<?> applicableTo() default Object.class; }\n"),
		write("javax/annotation/meta/TypeQualifierNickname.java", "package javax.annotation.meta;\nimport java.lang.annotation.*;\n@Documented @Target(ElementType.ANNOTATION_TYPE)\npublic @interface TypeQualifierNickname {}\n"),
		write("javax/annotation/Nonnull.java", "package javax.annotation;\nimport java.lang.annotation.*;\nimport javax.annotation.meta.*;\n@Documented @TypeQualifier @Retention(RetentionPolicy.RUNTIME)\npublic @interface Nonnull { When when() default When.ALWAYS; }\n"),
		write("spr/Nullable.java", "package spr;\nimport java.lang.annotation.*;\nimport javax.annotation.Nonnull;\nimport javax.annotation.meta.*;\n@Target({ElementType.TYPE_USE}) @Retention(RetentionPolicy.RUNTIME) @Nonnull(when = When.MAYBE) @TypeQualifierNickname\npublic @interface Nullable {}\n"),
		write("spr/NotNull.java", "package spr;\nimport java.lang.annotation.*;\nimport javax.annotation.Nonnull;\nimport javax.annotation.meta.*;\n@Target({ElementType.METHOD, ElementType.PARAMETER}) @Retention(RetentionPolicy.RUNTIME) @Nonnull @TypeQualifierNickname\npublic @interface NotNull {}\n"),
		write("J1.java", "import spr.*;\npublic interface J1<T> { T @Nullable [] getFoo(); }\n"),
		write("J2.java", "import spr.*;\npublic class J2 implements J1<String> { @NotNull public String[] getFoo() { return null; } }\n"),
		write("NotNull.kt", `package spr
import javax.annotation.meta.TypeQualifierNickname
import javax.annotation.Nonnull
@Target(AnnotationTarget.FUNCTION, AnnotationTarget.VALUE_PARAMETER, AnnotationTarget.TYPE)
@Retention(AnnotationRetention.RUNTIME)
@Nonnull
@TypeQualifierNickname
annotation class NotNull
`),
		write("main.kt", "fun bar(j2: J2) {\n    j2.foo.get(0)\n}\n"),
	}
	strict, _, _ := check.ParseJSR305([]string{"strict"})
	err := Compile(srcs, Options{OutDir: t.TempDir(), Jobs: 1, ClassPath: []string{lib}, JSR305: strict, JavaTypes: true})
	if err == nil {
		t.Fatal("compiled, want errors")
	}
	if msg := err.Error(); !strings.Contains(msg, "main.kt:2:12: only safe (?.) or non-null asserted (!!.) calls are allowed") {
		t.Errorf("errors %q, want the unsafe call of j2.foo", msg)
	}
}

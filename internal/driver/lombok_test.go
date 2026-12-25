package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lombokAnnotations are Lombok's annotations, as far as the test uses
// them: the plugin only reads them, so that it needs no Lombok.
var lombokAnnotations = map[string]string{
	"lombok/AccessLevel.java":               `package lombok; public enum AccessLevel { PUBLIC, MODULE, PROTECTED, PACKAGE, PRIVATE, NONE }`,
	"lombok/Getter.java":                    `package lombok; public @interface Getter { AccessLevel value() default AccessLevel.PUBLIC; }`,
	"lombok/Setter.java":                    `package lombok; public @interface Setter { AccessLevel value() default AccessLevel.PUBLIC; }`,
	"lombok/Data.java":                      `package lombok; public @interface Data { String staticConstructor() default ""; }`,
	"lombok/Value.java":                     `package lombok; public @interface Value { String staticConstructor() default ""; }`,
	"lombok/With.java":                      `package lombok; public @interface With { AccessLevel value() default AccessLevel.PUBLIC; }`,
	"lombok/Singular.java":                  `package lombok; public @interface Singular { String value() default ""; boolean ignoreNullCollections() default false; }`,
	"lombok/Builder.java":                   `package lombok; public @interface Builder { String builderMethodName() default "builder"; boolean toBuilder() default false; }`,
	"lombok/ToString.java":                  `package lombok; public @interface ToString {}`,
	"lombok/AllArgsConstructor.java":        `package lombok; public @interface AllArgsConstructor { String staticName() default ""; }`,
	"lombok/RequiredArgsConstructor.java":   `package lombok; public @interface RequiredArgsConstructor { String staticName() default ""; }`,
	"lombok/experimental/SuperBuilder.java": `package lombok.experimental; public @interface SuperBuilder {}`,
	"p/Person.java": `package p;
import lombok.*;
import java.util.List;
@Data @AllArgsConstructor
public class Person {
    private final String name;
    private boolean active;
    @Getter(AccessLevel.NONE) private int hidden;
    @With private int age;
}`,
	"p/Order.java": `package p;
import lombok.*;
import java.util.List;
@Value(staticConstructor = "of")
public class Order { String id; }`,
	"p/Basket.java": `package p;
import lombok.*;
import java.util.*;
@Builder(toBuilder = true) @Getter
public class Basket {
    private final long id;
    @Singular private final List<String> entries;
}`,
	"p/Base.java": `package p;
@lombok.experimental.SuperBuilder
public class Base { public int a; }`,
	"p/Derived.java": `package p;
@lombok.experimental.SuperBuilder
public class Derived extends Base { public String b; }`,
	"p/Loop1.java": `package p;
@lombok.experimental.SuperBuilder
public class Loop1 extends Loop2 { public int a; }`,
	"p/Loop2.java": `package p;
@lombok.experimental.SuperBuilder
public class Loop2 extends Loop1 { public int b; }`,
}

// TestLombok compiles Kotlin code that uses the members Lombok gives Java
// classes, whose types it declares, with the lombok plugin.
func TestLombok(t *testing.T) {
	lib := stdlib()
	if lib == "" {
		t.Skip("kotlin-stdlib.jar not found: set KOTLIN_HOME")
	}
	dir := t.TempDir()
	var files []string
	write := func(name, text string) string {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for name, text := range lombokAnnotations {
		files = append(files, write(name, text))
	}
	compile := func(text string, opts Options) string {
		opts.OutDir, opts.Jobs, opts.ClassPath, opts.JavaTypes = t.TempDir(), 1, []string{lib}, true
		if _, err := CompileWarnings(append(files, write("t.kt", "import p.*\n"+text)), opts); err != nil {
			return err.Error()
		}
		return ""
	}
	const use = `
fun use(p: Person) {
    val name: String = p.name
    p.isActive = !p.isActive
    p.setHidden(2)
    val older: Person = p.withAge(p.age + 1)
    val made = Person("a", true, 1, 2)
    val id: String = Order.of("x").id
    val b: Basket = Basket.builder().id(1L).entry("a").entries(listOf("b")).clearEntries().build()
    val entries: List<String> = b.toBuilder().build().entries
    val d: Derived = Derived.builder().a(1).b("x").a(2).build()
}
`
	if err := compile(use, Options{Lombok: true}); err != "" {
		t.Error(err)
	}
	if err := compile("fun f(o: Order) = o.id", Options{}); err == "" {
		t.Error("Lombok's members are visible without the plugin")
	}
	for text, want := range map[string]string{
		"fun f() = Order(\"x\")":                                    "Order",
		"fun f(p: Person) = p.hidden":                               "hidden",
		"fun f() = Loop1.builder().a(1).b(2)":                       "b",
		"@lombok.ToString class K(val a: Int)":                      "Lombok's annotation 'ToString' on a Kotlin declaration is not supported",
		"fun f() = Basket.builder().entries(null as List<String>?)": "type mismatch",
	} {
		if err := compile(text, Options{Lombok: true}); !strings.Contains(err, want) {
			t.Errorf("%s: got error %q, want one with %q", text, err, want)
		}
	}
	// A lombok.config changes the names.
	if err := compile("fun f(p: Person) { val n: String = p.name(); p.age(3).active(true) }", Options{Lombok: true, LombokConfig: "lombok.accessors.fluent = true\n"}); err != "" {
		t.Error(err)
	}
}

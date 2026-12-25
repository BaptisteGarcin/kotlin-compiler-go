package main

import (
	"archive/zip"
	"bytes"
	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
	"slices"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
)

func TestMinimalStdlibClass(t *testing.T) {
	for cls, want := range map[string]bool{
		"kotlin/Unit":                                     true,
		"kotlin/collections/CollectionsKt":                true,
		"kotlin/properties/ReadOnlyProperty":              false,
		"kotlin/math/Constants":                           false,
		"kotlin/coroutines/jvm/internal/ContinuationImpl": true,
		"kotlin/jvm/internal/markers/KMappedMarker":       true,
		"java/lang/Object":                                true,
	} {
		if got := minimalStdlibClass(cls); got != want {
			t.Errorf("minimalStdlibClass(%s) = %v, want %v", cls, got, want)
		}
	}
}

func TestBuiltinsOnlyClass(t *testing.T) {
	for cls, want := range map[string]bool{
		"kotlin/reflect/KCallable":               true,
		"kotlin/reflect/KProperty1$Getter":       true,
		"kotlin/reflect/jvm/internal/KClassImpl": false,
		"kotlin/Unit":                            false,
		"kotlin/jvm/internal/Reflection":         false,
	} {
		if got := builtinsOnlyClass(cls); got != want {
			t.Errorf("builtinsOnlyClass(%s) = %v, want %v", cls, got, want)
		}
	}
}

// TestMinimalModule checks that the minimal standard library's module
// file lists only the parts it keeps, and no package without one.
func TestMinimalModule(t *testing.T) {
	src := kmeta.WriteModule(map[string][]kmeta.ModulePart{
		"kotlin":      {{Name: "StandardKt__StandardKt", Facade: "StandardKt"}, {Name: "PreconditionsKt__PreconditionsKt", Facade: "PreconditionsKt"}},
		"kotlin.math": {{Name: "MathKt__MathJVMKt", Facade: "MathKt"}},
	}, nil, langfeat.Latest)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("META-INF/a.kotlin_module")
	w.Write(src)
	zw.Close()
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	data, err := minimalModule(zr.File[0], []string{"kotlin/StandardKt__StandardKt", "kotlin/StandardKt"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := kmeta.ReadModule(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Packages) != 1 || !slices.Equal(m.Packages["kotlin"], []kmeta.Part{{Class: "kotlin/StandardKt__StandardKt", Facade: "kotlin/StandardKt"}}) {
		t.Errorf("packages %v, want kotlin's StandardKt part alone", m.Packages)
	}
}

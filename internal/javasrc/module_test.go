package javasrc

import (
	"path/filepath"
	"reflect"
	"testing"
)

// A module-info.java's module declaration is read, and the classes of the
// sources in its directory and the directories in it are in its module.
func TestModule(t *testing.T) {
	parse := func(path, src string) *File {
		f, err := Parse(filepath.FromSlash(path), src)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	mi := parse("root/m/module-info.java", "import org.jspecify.annotations.NullMarked;\n@NullMarked\nopen module a.b {\n  requires java9_annotations;\n  exports p;\n}\n")
	if mi.Module == nil || mi.Module.Name != "a.b" || len(mi.Module.Annotations) != 1 {
		t.Fatalf("Module = %+v", mi.Module)
	}
	in := parse("root/m/p/A.java", "package p;\npublic class A { public static class N {} }\n")
	out := parse("root/q/B.java", "package q;\npublic class B {}\n")
	s := NewSet([]*File{mi, in, out})
	for name, want := range map[string]*File{"p/A": mi, "p/A$N": mi, "q/B": nil} {
		if got := s.Module(name); got != want {
			t.Errorf("Module(%s) = %v, want %v", name, got, want)
		}
	}
	info, err := s.ModuleInfo(mi)
	if err != nil || info.NullMarked != 1 {
		t.Errorf("ModuleInfo = %+v, %v; want NullMarked", info, err)
	}
}

// A module declaration's requires and exports directives are read, as
// the module graph needs them; opens, uses and provides are skipped.
func TestModuleDirectives(t *testing.T) {
	src := `module m.a {
    requires transitive java.logging;
    requires static q;
    requires transitive;
    exports a;
    exports a.impl to m.b, m.c;
    opens a.res;
    uses a.Service;
    provides a.Service with a.impl.ServiceImpl, a.impl.Other;
    requires kotlin.stdlib;
}
`
	f, err := Parse("module-info.java", src)
	if err != nil {
		t.Fatal(err)
	}
	m := f.Module
	if m == nil || m.Name != "m.a" {
		t.Fatalf("Module = %+v", m)
	}
	wantReq := []ModuleRequire{{"java.logging", true, false}, {"q", false, true}, {"transitive", false, false}, {"kotlin.stdlib", false, false}}
	if !reflect.DeepEqual(m.Requires, wantReq) {
		t.Errorf("Requires = %+v, want %+v", m.Requires, wantReq)
	}
	wantExp := []ModuleExport{{"a", nil}, {"a.impl", []string{"m.b", "m.c"}}}
	if !reflect.DeepEqual(m.Exports, wantExp) {
		t.Errorf("Exports = %+v, want %+v", m.Exports, wantExp)
	}
	// A module named module.
	f, err = Parse("module-info.java", "module module {\n exports foo;\n requires kotlin.stdlib;\n}\n")
	if err != nil || f.Module == nil || f.Module.Name != "module" || len(f.Module.Exports) != 1 || len(f.Module.Requires) != 1 {
		t.Fatalf("Module = %+v, %v", f.Module, err)
	}
}

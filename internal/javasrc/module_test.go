package javasrc

import (
	"path/filepath"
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

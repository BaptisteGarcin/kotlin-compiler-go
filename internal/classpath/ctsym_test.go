package classpath

import (
	"archive/zip"
	"path/filepath"
	"strings"
	"testing"
)

// jdkRelease returns the home of the JDK the tests run with and its
// release, as its ct.sym tells, skipping the test if it has none.
func jdkRelease(t *testing.T) (string, int) {
	t.Helper()
	home := jdk(t)
	r, err := zip.OpenReader(filepath.Join(home, "lib", "ct.sym"))
	if err != nil {
		t.Skip(err)
	}
	defer r.Close()
	return home, ctSymRelease(&r.Reader)
}

func hasMethod(t *testing.T, p *Path, class, name string) bool {
	t.Helper()
	info, err := p.Load(class)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range info.Methods {
		if m.Name == name {
			return true
		}
	}
	return false
}

// A release's API is ct.sym's: the classes and members of the release,
// not those the JDK added since, by module.
func TestJDKRelease(t *testing.T) {
	home, own := jdkRelease(t)
	if own < 21 {
		t.Skipf("the JDK is %d: the test needs 21 or later", own)
	}
	p, err := OpenRelease(home, 17, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if !p.Has("java/util/ArrayList") || !p.Has("java/lang/Record") || !p.HasPackage("java/util/function") {
		t.Error("17's classes are missing")
	}
	if p.Has("java/util/SequencedCollection") {
		t.Error("17 has 21's SequencedCollection")
	}
	if hasMethod(t, p, "java/util/ArrayList", "getFirst") {
		t.Error("17's ArrayList has 21's getFirst")
	}
	if !hasMethod(t, p, "java/util/ArrayList", "removeIf") {
		t.Error("17's ArrayList has no removeIf")
	}
	if p.Len() < 4000 { // ct.sym has the exported packages alone
		t.Errorf("indexed %d classes, want at least 4000", p.Len())
	}
	for _, tt := range []struct {
		name, module string
		hidden       bool
	}{
		{"java/util/List", "java.base", false},
		{"sun/misc/Unsafe", "jdk.unsupported", false},
		{"java/awt/Image", "java.desktop", false},
	} {
		module, hidden := p.ModuleHidden(tt.name)
		if hidden != tt.hidden || module != tt.module {
			t.Errorf("ModuleHidden(%s) = %q, %v; want %q, %v", tt.name, module, hidden, tt.module, tt.hidden)
		}
	}

	// 8 has no modules, nor 9's classes.
	p8, err := OpenRelease(home, 8, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p8.Close()
	if !p8.Has("java/util/ArrayList") || p8.Has("java/lang/Module") || p8.Has("java/lang/Record") {
		t.Error("8's classes are wrong")
	}
	if module, hidden := p8.ModuleHidden("java/util/List"); module != "" || hidden {
		t.Errorf("8's List is in module %q, hidden %v", module, hidden)
	}

	// The JDK's own release is its image's, with its internals.
	pOwn, err := OpenRelease(home, own, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer pOwn.Close()
	if _, ok := pOwn.image.(*jimage); !ok || !pOwn.Has("java/util/SequencedCollection") {
		t.Error("the JDK's own release isn't its image")
	}

	// A release the JDK doesn't know, as kotlinc says.
	for _, release := range []int{own + 1, 7} {
		if _, err := OpenRelease(home, release, nil); err == nil || !strings.Contains(err.Error(), "option is not supported by used JDK") {
			t.Errorf("release %d: got %v", release, err)
		}
	}
	if _, err := OpenRelease(t.TempDir(), 17, nil); err == nil || !strings.Contains(err.Error(), "does not have the 'ct.sym' file") {
		t.Errorf("no ct.sym: got %v", err)
	}
}

package classpath

import (
	"archive/zip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// writeJar writes a jar of a class demo/A with the given fields, and a
// module file, and sets its modification time to mod.
func writeJar(t *testing.T, path string, mod time.Time, fields ...string) {
	t.Helper()
	c := classfile.NewClass(classfile.AccPublic|classfile.AccSuper, "demo/A", "java/lang/Object")
	for _, f := range fields {
		c.AddField(classfile.AccPublic, f, "I")
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("demo/A.class")
	w.Write(c.Bytes())
	w, _ = zw.Create("META-INF/demo.kotlin_module")
	w.Write([]byte("module"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

// withRetention sets the store's retention for a test, and starts the
// test with no unused files.
func withRetention(t *testing.T, r Retention) {
	CloseUnused()
	SetRetention(r)
	t.Cleanup(func() {
		SetRetention(DefaultRetention)
		CloseUnused()
	})
}

func fieldNames(t *testing.T, p *Path, name string) []string {
	t.Helper()
	info, err := p.Load(name)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range info.Fields {
		names = append(names, f.Name)
	}
	return names
}

// Class paths that list a jar share the opened jar and the classes read
// from it.
func TestSharedJar(t *testing.T) {
	withRetention(t, Retention{Files: 10})
	jar := filepath.Join(t.TempDir(), "a.jar")
	writeJar(t, jar, time.Now(), "X")
	p, err := Open("", []string{jar})
	if err != nil {
		t.Fatal(err)
	}
	q, err := Open("", []string{jar}, jar)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.files) != 1 || len(q.files) != 1 || p.files[0] != q.files[0] {
		t.Fatal("the class paths don't share the jar")
	}
	a, err := p.Load("demo/A")
	if err != nil {
		t.Fatal(err)
	}
	b, err := q.Load("demo/A")
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Error("the class paths don't share the class read")
	}
	if n, _ := q.Loaded(); n != 0 {
		t.Errorf("q loaded %d classes, want 0: p read it", n)
	}
	// Friend paths are each class path's own.
	if p.Friend("demo/A") || !q.Friend("demo/A") {
		t.Error("Friend is wrong")
	}
	p.Close()
	p.Close() // again: no effect
	if unused, _ := files.counts(); unused != 0 {
		t.Errorf("%d unused files while q uses the jar", unused)
	}
	q.Close()
	if unused, all := files.counts(); unused != 1 || all != 1 {
		t.Errorf("%d unused files of %d, want the jar kept", unused, all)
	}
	// A class path opened again reads the kept jar's classes.
	r, err := Open("", []string{jar})
	if err != nil {
		t.Fatal(err)
	}
	if c, err := r.Load("demo/A"); err != nil || c != a {
		t.Errorf("the kept jar's class isn't reused: %v", err)
	}
	if data, err := r.Resource("META-INF/demo.kotlin_module"); err != nil || string(data) != "module" {
		t.Errorf("module file %q, %v", data, err)
	}
	r.Close()
	CloseUnused()
	if unused, all := files.counts(); unused != 0 || all != 0 {
		t.Errorf("%d unused files of %d after CloseUnused", unused, all)
	}
}

// A jar rebuilt is another file: a class path opened before reads the
// old one, one opened after the new one.
func TestRebuiltJar(t *testing.T) {
	withRetention(t, Retention{Files: 10})
	jar := filepath.Join(t.TempDir(), "a.jar")
	writeJar(t, jar, time.Now().Add(-time.Hour), "X")
	old, err := Open("", []string{jar})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if got := fieldNames(t, old, "demo/A"); len(got) != 1 || got[0] != "X" {
		t.Fatalf("old fields %v", got)
	}
	// Rewritten as a build does: a new file renamed over the old one.
	tmp := jar + ".tmp"
	writeJar(t, tmp, time.Now(), "Y", "Z")
	if err := os.Rename(tmp, jar); err != nil {
		t.Fatal(err)
	}
	cur, err := Open("", []string{jar})
	if err != nil {
		t.Fatal(err)
	}
	if got := fieldNames(t, cur, "demo/A"); len(got) != 2 || got[0] != "Y" {
		t.Errorf("new fields %v", got)
	}
	if old.files[0] == cur.files[0] {
		t.Error("the rebuilt jar is the old one's file")
	}
	// The old file, which no class path will list again, is closed with
	// its last user; the new one is kept.
	old.Close()
	cur.Close()
	if unused, all := files.counts(); unused != 1 || all != 1 {
		t.Errorf("%d unused files of %d, want the new jar only", unused, all)
	}
}

func TestRetention(t *testing.T) {
	dir := t.TempDir()
	var jars []string
	for _, n := range []string{"a.jar", "b.jar", "c.jar"} {
		jar := filepath.Join(dir, n)
		writeJar(t, jar, time.Now())
		jars = append(jars, jar)
	}
	open := func(jar string) {
		t.Helper()
		p, err := Open("", []string{jar})
		if err != nil {
			t.Fatal(err)
		}
		p.Close()
	}

	// Closed with its last user.
	withRetention(t, Retention{})
	open(jars[0])
	if _, all := files.counts(); all != 0 {
		t.Errorf("%d files kept, want none", all)
	}

	// The files unused the longest are closed past Files.
	SetRetention(Retention{Files: 2})
	for _, jar := range jars {
		open(jar)
		time.Sleep(time.Millisecond)
	}
	files.mu.Lock()
	_, first := files.files[keyFor(t, jars[0])]
	files.mu.Unlock()
	if unused, all := files.counts(); unused != 2 || all != 2 || first {
		t.Errorf("%d unused files of %d, a.jar kept %v; want b.jar and c.jar", unused, all, first)
	}
	SetRetention(Retention{Files: 1})
	if unused, _ := files.counts(); unused != 1 {
		t.Errorf("%d unused files, want 1", unused)
	}

	// Closed after Idle.
	SetRetention(Retention{Files: 10, Idle: 20 * time.Millisecond})
	if unused, _ := files.counts(); unused != 1 {
		t.Errorf("%d unused files, want 1 before Idle", unused)
	}
	open(jars[0])
	// Acquired again before Idle: kept for another Idle.
	p, err := Open("", []string{jars[0]})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if _, all := files.counts(); all != 1 {
		t.Errorf("%d files, want a.jar, in use", all)
	}
	p.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, all := files.counts(); all == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("unused files not closed after Idle")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func keyFor(t *testing.T, path string) fileKey {
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return keyOf(path, fi)
}

// Class paths opened concurrently open a file once. Run under -race.
func TestConcurrentOpen(t *testing.T) {
	withRetention(t, Retention{Files: 10})
	jar := filepath.Join(t.TempDir(), "a.jar")
	writeJar(t, jar, time.Now(), "X")
	paths := make([]*Path, 16)
	var wg sync.WaitGroup
	for i := range paths {
		wg.Go(func() {
			p, err := Open("", []string{jar})
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := p.Load("demo/A"); err != nil {
				t.Error(err)
			}
			paths[i] = p
		})
	}
	wg.Wait()
	if t.Failed() {
		return
	}
	first := paths[0].files[0]
	for _, p := range paths {
		if p.files[0] != first {
			t.Error("a class path opened the jar again")
		}
		p.Close()
	}
	if unused, all := files.counts(); unused != 1 || all != 1 {
		t.Errorf("%d unused files of %d, want 1", unused, all)
	}
}

// The class paths of a JDK share its image and its index, which a class
// that one of them has hides from it alone.
func TestSharedJDK(t *testing.T) {
	home := jdk(t)
	withRetention(t, Retention{Files: 10})
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "java", "lang"), 0o755)
	shadow := classfile.NewClass(classfile.AccPublic|classfile.AccInterface|classfile.AccAbstract, "java/lang/Runnable", "java/lang/Object")
	shadow.AddField(classfile.AccPublic|classfile.AccStatic|classfile.AccFinal, "SHADOW", "I")
	os.WriteFile(filepath.Join(dir, "java", "lang", "Runnable.class"), shadow.Bytes(), 0o644)

	plain, err := Open(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	hiding, err := Open(home, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	defer hiding.Close()
	if plain.image != hiding.image {
		t.Fatal("the class paths don't share the JDK's image")
	}
	if hiding.Len() != plain.Len() {
		t.Errorf("Len() = %d, want the JDK's %d", hiding.Len(), plain.Len())
	}
	hiding.AddSource("java/lang/Thread", func() (*classfile.Info, error) {
		return &classfile.Info{Name: "java/lang/Thread", Super: "java/lang/Object"}, nil
	}, nil)
	hiding.AddSource("src/New", func() (*classfile.Info, error) {
		return &classfile.Info{Name: "src/New", Super: "java/lang/Object"}, nil
	}, nil)
	if hiding.Len() != plain.Len()+1 {
		t.Errorf("Len() = %d after AddSource, want %d", hiding.Len(), plain.Len()+1)
	}
	for _, name := range []string{"java/lang/Runnable", "java/lang/Thread"} {
		info, err := plain.Load(name)
		if err != nil || len(info.Methods) == 0 {
			t.Errorf("%s of the JDK: %v", name, err)
		}
		if mine, err := hiding.Load(name); err != nil || mine == info || len(mine.Methods) != 0 {
			t.Errorf("%s isn't the hiding class path's own: %v", name, err)
		}
	}
	n := 0
	hiding.eachName(func(name string) {
		if name == "java/lang/Runnable" || name == "java/lang/Thread" {
			n++
		}
	})
	if n != 2 {
		t.Errorf("eachName gave the hidden classes %d times, want 2", n)
	}
	// A layer over the hiding class path may have a class its base hides
	// from the JDK.
	ldir := t.TempDir()
	os.MkdirAll(filepath.Join(ldir, "java", "lang"), 0o755)
	os.WriteFile(filepath.Join(ldir, "java", "lang", "Runnable.class"), shadow.Bytes(), 0o644)
	l, err := hiding.Layer([]string{ldir})
	if err != nil {
		t.Fatalf("Layer: %v", err)
	}
	l.Close()
}

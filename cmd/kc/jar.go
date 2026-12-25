package main

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// jarTime is the time kotlinc gives the entries of its jars, for the same
// program to give the same jar.
var jarTime = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

// writeJar writes jar, as kotlinc's -d x.jar: the files of dir, with a
// manifest that names the class with main, if there is one, and then those
// of the jars runtime, the standard library's and kotlin-reflect's
// (-include-runtime).
func writeJar(jar, dir string, runtime []string) (err error) {
	var files []string
	main := ""
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return err
	}
	slices.Sort(files)
	if err := os.MkdirAll(filepath.Dir(jar), 0o755); err != nil {
		return err
	}
	f, err := os.Create(jar)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	z := zip.NewWriter(f)
	contents := make([][]byte, len(files))
	for i, n := range files {
		if contents[i], err = os.ReadFile(filepath.Join(dir, filepath.FromSlash(n))); err != nil {
			return err
		}
		if c, ok := strings.CutSuffix(n, ".class"); ok && main == "" && hasMain(contents[i]) {
			main = strings.ReplaceAll(c, "/", ".")
		}
	}
	manifest := "Manifest-Version: 1.0\r\nCreated-By: JetBrains Kotlin\r\n"
	if main != "" {
		manifest += wrapManifest("Main-Class: " + main)
	}
	names := map[string]bool{}
	add := func(name string, b []byte) error {
		if names[name] {
			return nil
		}
		names[name] = true
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: jarTime})
		if err == nil {
			_, err = w.Write(b)
		}
		return err
	}
	if err := add("META-INF/MANIFEST.MF", []byte(manifest+"\r\n")); err != nil {
		return err
	}
	for i, n := range files {
		if err := add(n, contents[i]); err != nil {
			return err
		}
	}
	for _, lib := range runtime {
		r, err := zip.OpenReader(lib)
		if err != nil {
			return err
		}
		defer r.Close()
		for _, e := range r.File {
			if !strings.HasSuffix(e.Name, ".class") && !strings.HasSuffix(e.Name, ".kotlin_builtins") && !strings.HasSuffix(e.Name, ".kotlin_module") ||
				path.Base(e.Name) == "module-info.class" {
				continue
			}
			rc, err := e.Open()
			if err != nil {
				return err
			}
			b, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return err
			}
			if err := add(e.Name, b); err != nil {
				return err
			}
		}
	}
	return z.Close()
}

// hasMain reports whether class has a public static void main(String[]).
func hasMain(class []byte) bool {
	info, err := classfile.Parse(class)
	if err != nil {
		return false
	}
	for _, m := range info.Methods {
		if m.Name == "main" && m.Desc == "([Ljava/lang/String;)V" && m.Access&(classfile.AccPublic|classfile.AccStatic) == classfile.AccPublic|classfile.AccStatic {
			return true
		}
	}
	return false
}

// wrapManifest returns a line of a manifest, whose lines have at most 72
// bytes: it goes on in lines that begin with a space.
func wrapManifest(line string) string {
	var b strings.Builder
	for len(line) > 70 {
		fmt.Fprintf(&b, "%s\r\n", line[:70])
		line = " " + line[70:]
	}
	fmt.Fprintf(&b, "%s\r\n", line)
	return b.String()
}

// findJar returns the jar on the class path of the Kotlin library name,
// kotlin-stdlib or kotlin-reflect: name.jar or name-VERSION.jar; or "".
func findJar(classPath []string, name string) string {
	for _, e := range classPath {
		rest, ok := strings.CutPrefix(filepath.Base(e), name)
		if ok && (rest == ".jar" || len(rest) > 1 && rest[0] == '-' && rest[1] >= '0' && rest[1] <= '9' && strings.HasSuffix(rest, ".jar") && !strings.HasSuffix(rest, "-sources.jar")) {
			return e
		}
	}
	return ""
}

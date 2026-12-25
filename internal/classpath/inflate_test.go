package classpath

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
)

func deflated(t testing.TB, data []byte, level int) []byte {
	var b bytes.Buffer
	w, err := flate.NewWriter(&b, level)
	if err != nil {
		t.Fatal(err)
	}
	w.Write(data)
	w.Close()
	return b.Bytes()
}

// TestInflate decompresses what compress/flate wrote, at each level, of
// data that compresses well, badly and not at all.
func TestInflate(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for _, size := range []int{0, 1, 2, 7, 300, 5000, 70000, 300000} {
		for _, symbols := range []int{1, 2, 5, 60, 256} {
			data := make([]byte, size)
			for i := range data {
				if i > 300 && r.Intn(4) == 0 {
					data[i] = data[i-1-r.Intn(300)]
				} else {
					data[i] = byte(r.Intn(symbols))
				}
			}
			for level := flate.HuffmanOnly; level <= 9; level++ {
				src := deflated(t, data, level)
				got := make([]byte, size)
				if !inflate(got, src) || !bytes.Equal(got, data) {
					t.Fatalf("size %d, %d symbols, level %d: differs", size, symbols, level)
				}
				if size > 0 && inflate(got[:size-1], src) {
					t.Errorf("size %d, %d symbols, level %d: taken for a size of one less", size, symbols, level)
				}
				if inflate(make([]byte, size+1), src) {
					t.Errorf("size %d, %d symbols, level %d: taken for a size of one more", size, symbols, level)
				}
				if inflate(got, src[:len(src)/2]) {
					t.Errorf("size %d, %d symbols, level %d: taken when cut", size, symbols, level)
				}
			}
		}
	}
}

// TestInflateJar reads each entry of the standard library's jar as
// archive/zip does.
func TestInflateJar(t *testing.T) {
	home := os.Getenv("KOTLIN_HOME")
	if home == "" {
		t.Skip("KOTLIN_HOME is not set")
	}
	r, err := zip.OpenReader(filepath.Join(home, "lib", "kotlin-stdlib.jar"))
	if err != nil {
		t.Skip(err)
	}
	defer r.Close()
	for _, f := range r.File {
		if f.UncompressedSize64 == 0 || f.Method != zip.Deflate {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		want, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := readDeflated(f); !ok || !bytes.Equal(got, want) {
			t.Errorf("%s: differs, ok = %v", f.Name, ok)
		}
	}
}

// FuzzInflate checks that a stream that inflate takes is one that
// compress/flate reads the same.
func FuzzInflate(f *testing.F) {
	f.Add(deflated(f, []byte("hello hello hello hello"), 9), uint16(23))
	f.Add(deflated(f, bytes.Repeat([]byte("abcdefgh"), 500), 6), uint16(4000))
	f.Add(deflated(f, []byte("stored"), 0), uint16(6))
	f.Fuzz(func(t *testing.T, src []byte, size uint16) {
		got := make([]byte, size)
		ok := inflate(got, src)
		want, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(src)), 1<<17))
		if valid := err == nil && len(want) == int(size); ok != valid {
			t.Fatalf("inflate: %v, compress/flate: %v with %d bytes for %d", ok, err, len(want), size)
		}
		if ok && !bytes.Equal(got, want) {
			t.Fatal("differs")
		}
	})
}

func BenchmarkReadZip(b *testing.B) {
	r, err := zip.OpenReader(filepath.Join(os.Getenv("KOTLIN_HOME"), "lib", "kotlin-stdlib.jar"))
	if err != nil {
		b.Skip(err)
	}
	defer r.Close()
	for _, bc := range []struct {
		name string
		read func(*zip.File) error
	}{
		{"inflate", func(f *zip.File) error { _, err := readZip(f); return err }},
		{"archive/zip", func(f *zip.File) error {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()
			_, err = io.ReadFull(rc, make([]byte, f.UncompressedSize64))
			return err
		}},
	} {
		b.Run(bc.name, func(b *testing.B) {
			for b.Loop() {
				for _, f := range r.File {
					if err := bc.read(f); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}

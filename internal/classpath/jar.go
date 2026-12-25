package classpath

import (
	"archive/zip"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// A jar is an opened jar, indexed: its classes, by internal name, and its
// Kotlin metadata files, each in the jar's order. A jar is shared by the
// class paths that list it (see acquireJar), as are the classes read
// from it.
type jar struct {
	r         *zip.ReadCloser
	classes   []jarClass
	resources []*zip.File
	c         caches
	// module is the module the jar's module-info.class declares, or nil.
	module *Module
}

type jarClass struct {
	name string
	zf   *zip.File
}

func (j *jar) cache() *caches { return &j.c }

func (j *jar) read(e *entry) ([]byte, error) { return readZip(e.zf) }

// readZip reads the bytes of the zip entry f. It decompresses the entry
// at once (inflate), and leaves one that this can't read, or whose CRC
// differs, to archive/zip, for its error.
func readZip(f *zip.File) ([]byte, error) {
	if data, ok := readDeflated(f); ok {
		return data, nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if f.UncompressedSize64 > 1<<30 {
		return io.ReadAll(rc)
	}
	// The entry's size is known: read it into a buffer of that size, not
	// one ReadAll grows and copies. The reader checks the CRC at its end,
	// which the last read reaches.
	data := make([]byte, f.UncompressedSize64)
	if _, err := io.ReadFull(rc, data); err != nil {
		return nil, err
	}
	var b [1]byte
	if n, err := rc.Read(b[:]); n != 0 || err != io.EOF {
		if err == nil || err == io.EOF {
			err = zip.ErrFormat
		}
		return nil, err
	}
	return data, nil
}

// readDeflated reads the bytes of f if it is compressed with DEFLATE, and
// not so large that its sizes should not be trusted.
func readDeflated(f *zip.File) ([]byte, bool) {
	const most = 1 << 26
	if f.Method != zip.Deflate || f.Flags&1 != 0 || f.CRC32 == 0 || f.CompressedSize64 > most || f.UncompressedSize64 > most {
		return nil, false
	}
	raw, err := f.OpenRaw()
	if err != nil {
		return nil, false
	}
	b := compressed.Get().(*[]byte)
	defer compressed.Put(b)
	*b = slices.Grow((*b)[:0], int(f.CompressedSize64))[:f.CompressedSize64]
	if _, err := io.ReadFull(raw, *b); err != nil {
		return nil, false
	}
	data := make([]byte, f.UncompressedSize64)
	return data, inflate(data, *b) && crc32.ChecksumIEEE(data) == f.CRC32
}

// compressed holds buffers for what readDeflated decompresses.
var compressed = sync.Pool{New: func() any { return new([]byte) }}

func (j *jar) close() error { return j.r.Close() }

// openJar opens and indexes a jar. Opening it reads only the central
// directory.
func openJar(path string) (*jar, error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	j := &jar{r: r}
	for _, f := range r.File {
		if isResource(f.Name) {
			j.resources = append(j.resources, f)
			continue
		}
		name, ok := strings.CutSuffix(f.Name, ".class")
		if ok && name == "module-info" {
			j.module = newModule(func() ([]byte, error) { return readZip(f) })
			continue
		}
		// Multi-release variants under META-INF/versions are ignored.
		if !ok || strings.HasPrefix(name, "META-INF/") || strings.HasSuffix(name, "module-info") {
			continue
		}
		j.classes = append(j.classes, jarClass{name, f})
	}
	return j, nil
}

// addJar indexes the jar at path, of which fi is os.Stat's: the store's
// copy, which the class paths that list it share.
func (p *Path) addJar(path string, fi os.FileInfo, friend bool) error {
	f, err := acquireJar(path, fi)
	if err != nil {
		return err
	}
	p.files = append(p.files, f)
	j := f.jar
	for _, zf := range j.resources {
		p.addResource(zf.Name, entry{src: j, zf: zf})
	}
	module := j.module
	if p.rootModules != nil {
		module = p.entryModule(path, module)
	}
	for _, c := range j.classes {
		p.add(c.name, entry{src: j, zf: c.zf, friend: friend, module: module})
	}
	return nil
}

type dir struct{}

func (dir) read(e *entry) ([]byte, error) { return os.ReadFile(e.path) }
func (dir) close() error                  { return nil }

func (p *Path) addDir(root string, friend bool) error {
	src := dir{}
	var module *Module
	if mi := filepath.Join(root, "module-info.class"); fileExists(mi) {
		module = newModule(func() ([]byte, error) { return os.ReadFile(mi) })
	}
	if p.rootModules != nil {
		module = p.entryModule(root, module)
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel := filepath.ToSlash(rel); isResource(rel) {
			p.addResource(rel, entry{src: src, path: path})
			return nil
		}
		if !strings.HasSuffix(path, ".class") {
			return nil
		}
		p.add(filepath.ToSlash(strings.TrimSuffix(rel, ".class")), entry{src: src, path: path, friend: friend, module: module})
		return nil
	})
}

// fileExists reports whether path is a regular file.
func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

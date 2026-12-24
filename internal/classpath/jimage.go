package classpath

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"unsafe"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// The JDK stores its classes in lib/modules, a "jimage" file:
//
//	header      7 x u4: magic, version, flags, resource count, table length,
//	            locations size, strings size
//	redirect    table length x s4 (perfect hash; unused here)
//	offsets     table length x u4: offset of each location in the locations
//	locations   attribute lists, see below
//	strings     NUL-terminated names
//	resources   class file bytes, at index size + the location's offset
//
// A location is a list of attributes, each a byte (kind<<3 | length-1)
// followed by a big-endian value, ending with kind 0. The name of a class
// is /module/parent/base.extension, each part an offset into strings.
// Integers are in the platform's byte order, which is little-endian on
// every platform the JDK ships for today.
//
// A JDK linked with jlink --compress, such as the one Android Studio
// bundles, stores most classes compressed: the location's compressed size
// is nonzero, and the resource starts with a header,
//
//	magic 0xCAFEFAFA (u4), compressed size (u8), uncompressed size (u8),
//	decompressor name (u4 offset into strings), config (u4), terminal (u1)
//
// followed by the compressed bytes. Decompressing them can give another
// header, when compressions were stacked. The "zip" decompressor is zlib;
// the other one the JDK has, "compact-cp", shares constant pool strings
// across classes and is not supported.

const (
	jimageMagic = 0xCAFEDADA

	attrEnd          = 0
	attrModule       = 1
	attrParent       = 2
	attrBase         = 3
	attrExtension    = 4
	attrOffset       = 5
	attrCompressed   = 6
	attrUncompressed = 7

	compressedMagic      = 0xCAFEFAFA
	compressedHeaderSize = 29
)

type jimage struct {
	f         *os.File
	indexSize int64
	strs      []byte
	// packages are the modules of the image's packages, by internal
	// name, and moduleInfos their module-info classes, by module name:
	// see exported.
	packages    map[string]string
	moduleInfos map[string]entry
	exports     func() map[string]bool // module/package -> exported to all
	descs       func() map[string]*ModuleDesc
	// c are the classes read from the image, which the class paths that
	// share it share (see acquireJDK).
	c caches
}

func (j *jimage) cache() *caches { return &j.c }

// exported reports whether the module of a package of the image exports
// it to all modules, as the module of an unnamed module's code needs: a
// package of the JDK's internals, as sun.awt.image, isn't. A package of
// no module, or whose module-info can't be read, counts as exported.
func (j *jimage) exported(pkg string) (module string, ok bool) {
	return exportedFrom(pkg, j.packages, j.moduleInfos, j.exports)
}

func (j *jimage) moduleOf(pkg string) string { return j.packages[pkg] }

func (j *jimage) moduleDescs() map[string]*ModuleDesc { return j.descs() }

func (j *jimage) hasPackage(pkg string) bool {
	_, ok := j.packages[pkg]
	return ok
}

// exportedFrom is a JDK's exported: packages are the modules of its
// packages, infos the module-info classes of its modules and exports
// what they export (moduleExports).
func exportedFrom(pkg string, packages map[string]string, infos map[string]entry, exports func() map[string]bool) (module string, ok bool) {
	module = packages[pkg]
	if _, has := infos[module]; !has {
		return module, true
	}
	ex := exports()
	if ex == nil || !ex[module+"/"] {
		return module, true
	}
	return module, ex[module+"/"+pkg]
}

// readExports reads the image's module-info classes: see moduleExports.
func (j *jimage) readExports() map[string]bool {
	return moduleExports(j, j.moduleInfos)
}

// moduleExports reads the module-info classes of src, by module name:
// for each module it could read, module/ and module/package for each
// package it exports to all modules.
func moduleExports(src source, infos map[string]entry) map[string]bool {
	ex := map[string]bool{}
	for module, e := range infos {
		data, err := src.read(&e)
		if err != nil {
			continue
		}
		name, pkgs, err := classfile.ModuleExports(data)
		if err != nil || name != module {
			continue
		}
		ex[module+"/"] = true
		for _, pkg := range pkgs {
			ex[module+"/"+pkg] = true
		}
	}
	return ex
}

func (j *jimage) str(off uint64) ([]byte, error) {
	if off >= uint64(len(j.strs)) {
		return nil, errors.New("bad string offset")
	}
	s := j.strs[off:]
	if end := bytes.IndexByte(s, 0); end >= 0 {
		return s[:end], nil
	}
	return nil, errors.New("unterminated string")
}

func (j *jimage) read(e *entry) ([]byte, error) {
	b := make([]byte, e.size)
	if _, err := j.f.ReadAt(b, j.indexSize+e.off); err != nil {
		return nil, err
	}
	for len(b) >= compressedHeaderSize && binary.LittleEndian.Uint32(b) == compressedMagic {
		size := binary.LittleEndian.Uint64(b[4:])
		usize := binary.LittleEndian.Uint64(b[12:])
		name, err := j.str(uint64(binary.LittleEndian.Uint32(b[20:])))
		if err != nil {
			return nil, err
		}
		if size > uint64(len(b)-compressedHeaderSize) {
			return nil, errors.New("bad compressed resource size")
		}
		if string(name) != "zip" {
			return nil, fmt.Errorf("resource compressed with %q, which is not supported", name)
		}
		r, err := zlib.NewReader(bytes.NewReader(b[compressedHeaderSize : compressedHeaderSize+size]))
		if err != nil {
			return nil, err
		}
		out := make([]byte, usize)
		if _, err := io.ReadFull(r, out); err != nil {
			return nil, fmt.Errorf("decompressing: %w", err)
		}
		b = out
	}
	return b, nil
}

func (j *jimage) close() error { return j.f.Close() }

// openJImage indexes the JDK's module image at path: its classes, by
// internal name, and its packages and module-info classes.
func openJImage(path string) (*jimage, map[string]uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	j := &jimage{f: f, packages: map[string]string{}, moduleInfos: map[string]entry{}}
	j.exports = sync.OnceValue(j.readExports)
	j.descs = sync.OnceValue(func() map[string]*ModuleDesc { return readJDKModules(j, j.moduleInfos, false) })
	classes, err := j.index(path)
	if err != nil {
		return j, nil, err
	}
	return j, classes, nil
}

// A jimageLoc is where a class of the image is: the offset of its
// resource in the high 32 bits, and its size in the low ones.
func jimageLoc(off, size uint64) (uint64, bool) {
	return off<<32 | size, off < 1<<32 && size < 1<<32
}

// entry returns the entry of the class at loc, a jimageLoc.
func (j *jimage) entry(loc uint64) entry {
	return entry{src: j, off: int64(loc >> 32), size: int64(loc & (1<<32 - 1))}
}

// index reads the image's index: it returns the image's classes, by
// internal name, at their jimageLocs, and fills in j.packages and
// j.moduleInfos.
func (j *jimage) index(path string) (map[string]uint64, error) {
	f := j.f
	const headerSize = 28
	var hb [headerSize]byte
	if _, err := f.ReadAt(hb[:], 0); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var h [7]uint32
	for i := range h {
		h[i] = binary.LittleEndian.Uint32(hb[4*i:])
	}
	if h[0] != jimageMagic {
		return nil, fmt.Errorf("%s: not a little-endian jimage file", path)
	}
	if major := h[1] >> 16; major != 1 {
		return nil, fmt.Errorf("%s: unsupported jimage version %d", path, major)
	}
	tableLen, locSize, strSize := int64(h[4]), int64(h[5]), int64(h[6])
	j.indexSize = headerSize + 8*tableLen + locSize + strSize

	index := make([]byte, j.indexSize-headerSize)
	if _, err := f.ReadAt(index, headerSize); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	offsets := index[4*tableLen : 8*tableLen]
	locs := index[8*tableLen : 8*tableLen+locSize]
	j.strs = index[8*tableLen+locSize:]
	str := j.str

	// The JDK has about 28,000 classes, of about 30,000 resources.
	classes := make(map[string]uint64, tableLen)
	// The names are cut from large buffers, not allocated one by one; a
	// buffer, once its bytes are names, isn't written again.
	var arena []byte
	name := func(parent, base []byte) string {
		n := len(parent) + 1 + len(base)
		if len(parent) == 0 {
			n = len(base)
		}
		if cap(arena)-len(arena) < n {
			arena = make([]byte, 0, max(n, 64<<10))
		}
		start := len(arena)
		if len(parent) > 0 {
			arena = append(append(arena, parent...), '/')
		}
		arena = append(arena, base...)
		return unsafe.String(&arena[start], n)
	}
	var attrs [8]uint64
	// parent is the name of the parent at offset parentOff, and pkgOff
	// that of the last package recorded.
	parentOff, pkgOff := ^uint64(0), ^uint64(0)
	var parent []byte
	for i := range tableLen {
		loc := int(binary.LittleEndian.Uint32(offsets[4*i:]))
		attrs = [8]uint64{}
		for loc < len(locs) {
			b := locs[loc]
			kind := b >> 3
			if kind == attrEnd {
				break
			}
			n := int(b&7) + 1
			if loc+1+n > len(locs) {
				return nil, fmt.Errorf("%s: bad location", path)
			}
			var v uint64
			for _, c := range locs[loc+1 : loc+1+n] {
				v = v<<8 | uint64(c)
			}
			if kind < 8 {
				attrs[kind] = v
			}
			loc += 1 + n
		}
		// The extension, "class" for a class, is most often another's.
		if ext := attrs[attrExtension]; ext >= uint64(len(j.strs)) || !bytes.HasPrefix(j.strs[ext:], []byte("class\x00")) {
			if _, err := str(ext); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			continue
		}
		// Classes of a package follow each other: its name is read once.
		if attrs[attrParent] != parentOff {
			var err error
			if parent, err = str(attrs[attrParent]); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			parentOff = attrs[attrParent]
		}
		base, err := str(attrs[attrBase])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		size := attrs[attrUncompressed]
		if attrs[attrCompressed] != 0 {
			size = attrs[attrCompressed]
		}
		at, ok := jimageLoc(attrs[attrOffset], size)
		if !ok {
			return nil, fmt.Errorf("%s: resource too large", path)
		}
		if string(base) == "module-info" {
			if len(parent) == 0 {
				module, err := str(attrs[attrModule])
				if err != nil {
					return nil, fmt.Errorf("%s: %w", path, err)
				}
				j.moduleInfos[string(module)] = j.entry(at)
			}
			continue
		}
		if attrs[attrParent] != pkgOff {
			pkgOff = attrs[attrParent]
			if _, ok := j.packages[string(parent)]; !ok {
				module, err := str(attrs[attrModule])
				if err != nil {
					return nil, fmt.Errorf("%s: %w", path, err)
				}
				j.packages[string(parent)] = string(module)
			}
		}
		// A package is a module's, so no two classes have a name.
		classes[name(parent, base)] = at
	}
	return classes, nil
}

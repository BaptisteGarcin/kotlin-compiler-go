package classpath

import (
	"archive/zip"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// A JDK's lib/ct.sym, a zip, has the API of the earlier Java releases the
// JDK's javac --release compiles against, which kotlinc's -Xjdk-release
// reads too. A release is a digit or letter, its number in base 36: 8,
// 9, A for 10, B for 11 and so on. A top-level directory holds the
// classes of the releases its name lists, whose API they are the same
// in: 89A/java.base/java/util/ArrayList.sig is java.util.ArrayList of
// Java 8, 9 and 10, of module java.base. Each module of a release has a
// module-info.sig, from 9; release 8's directories are by module too,
// for the classes' sake, but release 8 has no modules. The .sig files
// are class files.
//
// The JDK's own release has no directory but for a list of its modules
// (L/system-modules): its classes are those of the JDK's module image.
//
// The JDKs before 12 laid ct.sym out without the module directories,
// <releases>/java/util/ArrayList.sig, and the module-info classes in
// directories of their own (<releases>-modules/<module>/module-info.sig).
// Their classes are read; their modules aren't, so none of their
// packages is hidden.

// A ctSym is a release's API in a JDK's ct.sym: its classes, of which
// its jdkLoc is an index into files.
type ctSym struct {
	r     *zip.ReadCloser
	files []*zip.File
	// packages are the modules of the packages, by internal name, and
	// moduleInfos the modules' module-info classes, by module name: see
	// exportedFrom.
	packages    map[string]string
	moduleInfos map[string]entry
	exports     func() map[string]bool
	descs       func() map[string]*ModuleDesc
	c           caches
}

func (s *ctSym) cache() *caches { return &s.c }

func (s *ctSym) read(e *entry) ([]byte, error) { return readZip(e.zf) }

func (s *ctSym) close() error { return s.r.Close() }

func (s *ctSym) entry(loc uint64) entry { return entry{src: s, zf: s.files[loc]} }

func (s *ctSym) hasPackage(pkg string) bool {
	_, ok := s.packages[pkg]
	return ok
}

func (s *ctSym) moduleOf(pkg string) string { return s.packages[pkg] }

func (s *ctSym) moduleDescs() map[string]*ModuleDesc { return s.descs() }

func (s *ctSym) exported(pkg string) (module string, ok bool) {
	return exportedFrom(pkg, s.packages, s.moduleInfos, s.exports)
}

// releaseCode is release's name in ct.sym, as kotlinc's codeFor.
func releaseCode(release int) string {
	return strings.ToUpper(strconv.FormatInt(int64(release), 36))
}

// ctSymRelease returns the release of the JDK whose ct.sym r is: the
// latest of the releases its directories name, as kotlinc's
// compilationJdkVersion.
func ctSymRelease(r *zip.Reader) int {
	latest := -1
	seen := map[string]bool{}
	for _, f := range r.File {
		dir, _, ok := strings.Cut(f.Name, "/")
		if !ok || dir == "META-INF" || seen[dir] {
			continue
		}
		seen[dir] = true
		for _, c := range strings.TrimSuffix(dir, "-modules") {
			if n := releaseDigit(c); n > latest {
				latest = n
			}
		}
	}
	return latest
}

// releaseDigit returns the release c names in ct.sym, a base-36 digit
// (0-9, A-Z), or -1 if c isn't one.
func releaseDigit(c rune) int {
	switch {
	case '0' <= c && c <= '9':
		return int(c - '0')
	case 'A' <= c && c <= 'Z':
		return int(c-'A') + 10
	}
	return -1
}

// openCtSym opens the JDK's ct.sym at path and indexes release's API.
// own is the JDK's own release, whose API is its module image's, which
// the caller reads instead: openCtSym returns own when it can tell.
func openCtSym(path string, release int) (s *ctSym, classes map[string]uint64, own int, err error) {
	r, err := zip.OpenReader(path)
	if err != nil {
		return nil, nil, 0, err
	}
	own = ctSymRelease(&r.Reader)
	if release == own {
		r.Close()
		return nil, nil, own, nil
	}
	s = &ctSym{r: r, packages: map[string]string{}, moduleInfos: map[string]entry{}}
	s.exports = sync.OnceValue(func() map[string]bool { return moduleExports(s, s.moduleInfos) })
	s.descs = sync.OnceValue(func() map[string]*ModuleDesc { return readJDKModules(s, s.moduleInfos, true) })
	code := releaseCode(release)
	byModule := own >= 12
	classes = make(map[string]uint64, 1<<15)
	for _, f := range r.File {
		dir, rest, ok := strings.Cut(f.Name, "/")
		// The -modules directories are of the JDKs before 12, whose
		// modules aren't read.
		if !ok || dir == "META-INF" || strings.Contains(dir, "-") || !strings.Contains(dir, code) {
			continue
		}
		module := ""
		if byModule {
			if module, rest, ok = strings.Cut(rest, "/"); !ok {
				continue
			}
		}
		name, ok := strings.CutSuffix(rest, ".sig")
		if !ok {
			continue
		}
		if name == "module-info" {
			if module != "" && release >= 9 {
				s.moduleInfos[module] = entry{src: s, zf: f}
			}
			continue
		}
		pkg := ""
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			pkg = name[:i]
		}
		if _, ok := s.packages[pkg]; !ok {
			if release < 9 {
				module = "" // release 8's directories aren't its modules
			}
			s.packages[pkg] = module
		}
		classes[name] = uint64(len(s.files))
		s.files = append(s.files, f)
	}
	if len(classes) == 0 {
		r.Close()
		return nil, nil, own, fmt.Errorf("'-Xjdk-release=%d' option is not supported by used JDK", release)
	}
	return s, classes, own, nil
}

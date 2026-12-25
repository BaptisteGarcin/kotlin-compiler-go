package driver

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/barteo/kotlin-compiler-go/internal/check"
	"github.com/barteo/kotlin-compiler-go/internal/classpath"
)

// Libraries keeps the class paths and libraries of a process's compiles,
// for the later compiles of the same configuration: indexing the JDK and
// reading the standard library's classes is most of the work of
// compiling a small program, as a test is. It is set in Options by a
// process that compiles many times, as kc -serve does.
//
// The checker keeps what it learns of the class path's classes in the
// library and what it learns of the program's in each check's own
// Universe, so checks one after another can share a library (as
// analysis/ka's sessions do). Each compile gets its own copy of the
// library's settings.
//
// A configuration is shared only if its class path is the JDK and jars,
// which are identified by their size and modification time: a
// directory's classes can change without the directory's own time
// changing. Java sources' classes are put over the shared class path
// anew each compile. Directories after the jars, and the
// entries Options.BuildClassPath names wherever they are, are read anew
// each compile over the other entries' shared library.
type Libraries struct {
	mu   sync.Mutex
	list []*sharedLibrary // most recently used last
	// Max is how many libraries no compile uses are kept; 16 if 0.
	Max int
	// outputs are the classes that the last compiles wrote, by output
	// directory, most recently written last: what the next compile to a
	// directory creates ahead (see ahead). At most maxOutputs are kept.
	outputs []outputClasses
	// compiled are the last compiles of modules, most recent last: see
	// reuse.
	compiled []*compiled
}

// outputClasses are the classes a compile wrote to output directory dir:
// their internal names, each on a line.
type outputClasses struct {
	dir, names string
}

// maxOutputs is how many output directories' classes Libraries keeps: a
// module's are some tens of bytes a class.
const maxOutputs = 64

// outputKey returns what identifies output directory dir across compiles.
func outputKey(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}

// lastOutputs returns the internal names of the classes that the last
// compile to output directory dir wrote, each on a line, or "" if ls,
// which may be nil, doesn't know them.
func (ls *Libraries) lastOutputs(dir string) string {
	if ls == nil {
		return ""
	}
	key := outputKey(dir)
	ls.mu.Lock()
	defer ls.mu.Unlock()
	for _, o := range ls.outputs {
		if o.dir == key {
			return o.names
		}
	}
	return ""
}

// setOutputs keeps names, the internal names of the classes that a
// compile wrote to output directory dir, for the next compile to it. ls
// may be nil.
func (ls *Libraries) setOutputs(dir string, names []string) {
	if ls == nil {
		return
	}
	key := outputKey(dir)
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.outputs = slices.DeleteFunc(ls.outputs, func(o outputClasses) bool { return o.dir == key })
	if len(ls.outputs) >= maxOutputs {
		ls.outputs = slices.Delete(ls.outputs, 0, len(ls.outputs)-maxOutputs+1)
	}
	if len(names) > 0 {
		ls.outputs = append(ls.outputs, outputClasses{key, strings.Join(names, "\n")})
	}
}

type sharedLibrary struct {
	key  string
	cp   *classpath.Path
	lib  *check.Library
	refs int // the compiles using it, guarded by Libraries.mu
}

// get returns the class path and a library for opts, and a function the
// caller calls once it is done with them. The library is shared, if opts
// allow, with the caller's own copy of the settings; otherwise both are
// opened as for a compile without Libraries, and done closes the class
// path.
func (ls *Libraries) get(opts Options) (cp *classpath.Path, lib *check.Library, done func(), shared bool, err error) {
	return ls.getWithJava(opts, nil)
}

// getWithJava is get for a compile with Java sources, whose classes java,
// if not nil, adds to the class path it is given: the compile's own, over
// the shared one.
func (ls *Libraries) getWithJava(opts Options, java func(*classpath.Path) error) (cp *classpath.Path, lib *check.Library, done func(), shared bool, err error) {
	var base, layer []string
	reordered := false
	key := ""
	if b, r, moved := splitBuild(opts.ClassPath, opts.BuildClassPath); len(r) > 0 {
		// The build's own outputs, as its earlier modules' jars, which
		// change from build to build: the other entries are shared, and
		// the outputs put over them anew each compile.
		base, layer, reordered = b, r, moved
		key = libraryKey(opts, base)
	} else if key = libraryKey(opts, opts.ClassPath); key != "" {
		base = opts.ClassPath
	} else if b, r := splitLayer(opts.ClassPath); len(b) > 0 {
		// A class path of jars followed by directories, as a module's
		// that the build's earlier modules compiled to directories: its
		// jars are shared, and the rest is put over them anew each
		// compile (see classpath.Path.Layer).
		base, layer = b, r
		key = libraryKey(opts, base)
	}
	unshared := func() (*classpath.Path, *check.Library, func(), bool, error) {
		cp, err := openClassPath(opts)
		if err != nil {
			return nil, nil, nil, false, err
		}
		if java != nil {
			if err := java(cp); err != nil {
				cp.Close()
				return nil, nil, nil, false, err
			}
		}
		return cp, newLibrary(cp, opts), func() { cp.Close() }, false, nil
	}
	if key == "" {
		return unshared()
	}
	s, err := ls.acquire(key, opts, base)
	if err != nil {
		return nil, nil, nil, false, err
	}
	release := sync.OnceFunc(func() {
		ls.mu.Lock()
		defer ls.mu.Unlock()
		s.refs--
		ls.trimLocked()
	})
	if layer == nil && java == nil {
		return s.cp, configure(s.lib.Clone(), opts), release, true, nil
	}
	lp, err := s.cp.Layer(layer, opts.FriendPaths...)
	if err == nil && java != nil {
		if jerr := java(lp); jerr != nil {
			lp.Close()
			release()
			return nil, nil, nil, false, jerr
		}
	}
	if err == nil && reordered && lp.HidesBase() {
		// A build output's class that came before an entry of the same
		// class on the class path: over the shared entries, theirs would
		// hide it.
		lp.Close()
		err = classpath.ErrLayer
	}
	if err != nil {
		release()
		if !errors.Is(err, classpath.ErrLayer) {
			return nil, nil, nil, false, err
		}
		return unshared()
	}
	done = sync.OnceFunc(func() {
		lp.Close()
		release()
	})
	// The layer's classes are read by a library of the compile's own,
	// which reads the others from the shared one, unless the layer's
	// packages are also the jars': then the jars' classes are read
	// again, from the shared class path, or, if the build's outputs
	// were moved after them, from the class path in its own order.
	if l, ok := s.lib.Layer(lp); ok {
		return lp, configure(l, opts), done, true, nil
	}
	if reordered {
		done()
		return unshared()
	}
	return lp, newLibrary(lp, opts), done, false, nil
}

// acquire returns the shared library of key, opening it for opts with
// the class path base if no compile has, and counts the caller among its
// users.
func (ls *Libraries) acquire(key string, opts Options, base []string) (*sharedLibrary, error) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	var s *sharedLibrary
	for i, t := range ls.list {
		if t.key == key {
			s = t
			ls.list = slices.Delete(ls.list, i, i+1)
			break
		}
	}
	if s == nil {
		o := opts
		o.ClassPath = base
		cp, err := openClassPath(o)
		if err != nil {
			return nil, err
		}
		s = &sharedLibrary{key: key, cp: cp, lib: newLibrary(cp, o)}
	}
	ls.list = append(ls.list, s)
	s.refs++
	ls.trimLocked()
	return s, nil
}

// splitBuild splits a class path into the entries that aren't in build,
// the build's own outputs, and those that are, each in class path order.
// moved reports whether an output came before another entry.
func splitBuild(entries, build []string) (base, outputs []string, moved bool) {
	if len(build) == 0 {
		return entries, nil, false
	}
	marked := map[string]bool{}
	for _, b := range build {
		marked[filepath.Clean(b)] = true
	}
	for _, e := range entries {
		if marked[filepath.Clean(e)] {
			outputs = append(outputs, e)
		} else {
			moved = moved || len(outputs) > 0
			base = append(base, e)
		}
	}
	return base, outputs, moved
}

// splitLayer splits a class path into the jars it starts with and the
// rest, from its first directory on; base is empty if the class path
// has no directory or starts with one.
func splitLayer(entries []string) (base, rest []string) {
	for i, e := range entries {
		fi, err := os.Stat(e)
		if err != nil {
			return nil, nil
		}
		if fi.IsDir() {
			return entries[:i], entries[i:]
		}
	}
	return nil, nil
}

// trimLocked closes the least recently used libraries no compile uses,
// past Max.
func (ls *Libraries) trimLocked() {
	idle := 0
	for _, s := range ls.list {
		if s.refs == 0 {
			idle++
		}
	}
	ls.list = slices.DeleteFunc(ls.list, func(s *sharedLibrary) bool {
		if s.refs > 0 || idle <= cmp.Or(ls.Max, 16) {
			return false
		}
		idle--
		s.cp.Close()
		return true
	})
}

// Close closes the class paths kept. The compiles using them must be
// done.
func (ls *Libraries) Close() {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	for _, s := range ls.list {
		s.cp.Close()
	}
	ls.list = nil
	ls.outputs = nil
	ls.compiled = nil
}

// configure sets the settings of lib that each check reads for itself,
// which compiles sharing a library can differ in.
func configure(lib *check.Library, opts Options) *check.Library {
	lib.Module = opts.ModuleName
	lib.OptIns = opts.OptIns
	lib.MetroPlan = nil
	lib.MetroOptions = nil
	return lib
}

// libraryKey returns what identifies the library of opts, over the
// class path entries, across compiles: the entries, with the size and
// modification time of the JDK's class image and of each jar, and the
// settings that the library's classes are read with, or that checks
// might compute shared results with. It returns "" if the library can't
// be shared: if entries has a directory or a file that can't be read.
func libraryKey(opts Options, entries []string) string {
	jdk := opts.JDKHome
	if jdk == "" && !opts.NoJDK {
		jdk, _ = classpath.FindJDK()
	}
	jspecify := opts.JSpecify.String()
	if jspecify == "" {
		jspecify = check.LevelStrict.String() // the default
	}
	var b strings.Builder
	fmt.Fprintf(&b, "jdk=%q release=%d friends=%q hidden=%t javatypes=%t serialization=%t parcelize=%t %q allopen=%q noarg=%q noarginit=%t receiver=%q assign=%q power=%q lombok=%t %q compose=%t nojvmdefault=%t jvmdefaultcompat=%t api=%q jsr305=%q jspecify=%q nullability=%q\n",
		jdk, opts.JDKRelease, opts.FriendPaths, opts.KeepHidden, opts.JavaTypes, opts.Serialization, opts.Parcelize, opts.ParcelizeAnnotations, opts.AllOpen, opts.NoArg, opts.NoArgInitializers, opts.SamWithReceiver, opts.Assignment, opts.PowerAssert, opts.Lombok, opts.LombokConfig, opts.Compose,
		opts.NoJVMDefault, opts.JVMDefaultCompat, opts.APIVersion, opts.JSR305.String(), jspecify, opts.NullabilityAnnotations.String())
	stamp := func(path string) bool {
		fi, err := os.Stat(path)
		if err != nil || fi.IsDir() {
			return false
		}
		fmt.Fprintf(&b, "%q %d %d\n", path, fi.Size(), fi.ModTime().UnixNano())
		return true
	}
	if jdk != "" && !stamp(filepath.Join(jdk, "lib", "modules")) {
		return ""
	}
	if jdk != "" && opts.JDKRelease != 0 && !stamp(filepath.Join(jdk, "lib", "ct.sym")) {
		return ""
	}
	for _, p := range entries {
		if !stamp(p) {
			return ""
		}
	}
	return b.String()
}

// Package classpath finds and reads class files from the JDK's module image
// and from jars and directories on a class path.
//
// Opening a class path indexes the names of all classes, which is cheap.
// Class files are read and parsed only when the compiler asks for them.
package classpath

import (
	"archive/zip"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// source reads the bytes of one indexed class file.
type source interface {
	read(e *entry) ([]byte, error)
	close() error
}

type entry struct {
	src  source
	off  int64 // jimage: offset of the resource
	size int64 // jimage: size of the resource
	// zf is a jar entry's file and path a directory's file: separate
	// fields, so a jar entry's name never reaches a file system call.
	zf   *zip.File
	path string
	// friend is set on the classes of a friend path, a jar or directory
	// whose internal declarations the module sees, as a unit test sees its
	// main code's.
	friend bool
	// info returns the class of a source file, which has no class file:
	// see AddSource.
	info func() (*classfile.Info, error)
	// module is the named Java module the class is in, or nil: its
	// jar's or directory's module-info.class, or its source's
	// module-info.java (see Module).
	module *Module
}

// A Module is a named Java module of a class path's jars, directories or
// sources: its module-info, which a jar or directory of classes has at
// its root, or a module-info.java of the sources. Its classes see what
// its annotations say of their code, as jSpecify's @NullMarked.
type Module struct {
	info func() (*classfile.Info, error) // nil if it has no module-info
	// desc is the module in the module system, which a compile of a
	// named module, or of the module path's modules, sees: see
	// OpenModules. It is nil otherwise.
	desc *ModuleDesc
}

// newModule returns the module of the module-info.class data reads.
func newModule(data func() ([]byte, error)) *Module {
	return &Module{info: sync.OnceValues(func() (*classfile.Info, error) {
		b, err := data()
		if err != nil {
			return nil, err
		}
		return classfile.Parse(b)
	})}
}

// NewSourceModule returns the module of a module-info.java, whose
// annotations info returns as its class file would hold them.
func NewSourceModule(info func() (*classfile.Info, error)) *Module {
	return &Module{info: sync.OnceValues(info)}
}

// Module returns the module-info of the named Java module of a jar, a
// directory or a source file that class name is in, or nil if the class
// isn't in one, as a class of the JDK's image or of the unnamed module.
func (p *Path) Module(name string) (*classfile.Info, error) {
	e, own := p.lookup(name)
	if !own {
		if p.base != nil {
			return p.base.Module(name)
		}
		return nil, nil
	}
	if e.module == nil || e.module.info == nil {
		return nil, nil
	}
	return e.module.info()
}

// Path is an indexed class path. It is safe for concurrent use once Open
// returns.
type Path struct {
	classes  map[string]entry // internal name -> where to read it
	packages map[string]bool  // internal package names, e.g. java/util
	// jdk are the classes of the JDK's module image, as the image's
	// locations (see jimageLoc), and image the image, whose packages it
	// knows: Open indexes them apart, concurrently with the jars and
	// directories. The map is the store's, which the class paths of the
	// image share, and isn't changed: a class classes has hides the
	// JDK's, and jdkHidden counts them.
	jdk       map[string]uint64
	image     jdkImage
	jdkHidden int
	// dups are the names of classes more than one entry of the class
	// path has, of which the first is read: see Duplicated.
	dups map[string]bool
	// resources are the Kotlin metadata files, by path in the jar. A path
	// can appear in several jars: modules are often named alike (common,
	// or the empty module files of umbrella artifacts), so every copy is
	// kept, in class path order.
	resources map[string][]entry
	resNames  []string // keys of resources, in class path order
	// sources are the sources p closes, and files the store's files it
	// releases, on Close: those of its own entries.
	sources []source
	files   []*sharedFile
	// sourceCount counts the classes of source files: see AddSource.
	sourceCount int
	// base is the class path an overlay reads its other classes from:
	// see Overlay and Layer.
	base *Path
	// layer is set on a Layer's path, whose own classes come after its
	// base's: a class its base has hides its own.
	layer bool
	// hidesJDK is set on a Layer's path that has a class of its base's
	// JDK, which its own entry would hide on a path of its own.
	hidesJDK bool
	// hidesBase is set on a Layer's path that has a class its base has.
	hidesBase bool
	// ownRes are a Layer's own entries' Kotlin metadata files, which
	// resources has after its base's: see OwnResources.
	ownRes map[string][]entry
	// merged caches Classes's merge of an overlay's packages with its
	// base's: string -> []string.
	merged sync.Map
	// mods is the Java module graph of a path OpenModules opened, and
	// rootModules the modules of its entries that are modules of it, by
	// their cleaned paths.
	mods        *modules
	rootModules map[string]*ModuleDesc

	// own caches the classes p reads from sources that aren't shared:
	// those of a jar or the JDK's image are cached in the store's file,
	// for every class path that lists it (see cacheOf).
	own caches

	// byPackage lists the top-level classes of each package, and the
	// packages that have a class in them or in a package inside them;
	// built on first use. See Classes.
	byPackage func() packageIndex

	pkgOnce    sync.Once
	pkgClasses map[string][]string // see Package

	// names filters lookups of classes that aren't there: see MayHave.
	filterOnce sync.Once
	names      *nameFilter

	IndexTime time.Duration
	loaded    atomic.Int64
	loadNanos atomic.Int64

	// Kotlin counts the Kotlin declarations decoded from metadata and the
	// time spent decoding them, as reported by the checker.
	Kotlin Counter
	// Inline counts the bodies of inline functions read and analyzed, and
	// the time spent, as reported by the checker.
	Inline Counter
}

// A jdkImage is where a class path reads the JDK's classes from: its
// module image (jimage), or its ct.sym's API of an earlier Java release
// (ctSym). A class's location in it is a uint64 of its own: see Path.jdk.
type jdkImage interface {
	sharedSource
	source
	entry(loc uint64) entry
	hasPackage(pkg string) bool
	// exported reports whether the module of pkg exports it to all
	// modules, and returns the module.
	exported(pkg string) (module string, ok bool)
	// moduleOf returns the module of package pkg, or "", and
	// moduleDescs the image's modules, by name.
	moduleOf(pkg string) string
	moduleDescs() map[string]*ModuleDesc
}

// Counter accumulates a count and a duration from several goroutines.
type Counter struct {
	n     atomic.Int64
	nanos atomic.Int64
}

// Add adds n items and the time d spent on them.
func (c *Counter) Add(n int, d time.Duration) {
	c.n.Add(int64(n))
	c.nanos.Add(int64(d))
}

// Get returns the totals.
func (c *Counter) Get() (int, time.Duration) {
	return int(c.n.Load()), time.Duration(c.nanos.Load())
}

// Open indexes the given jars and directories, followed by the JDK in
// jdkHome (skipped if empty). Earlier entries win when a class appears
// twice, as on the JVM, and the entries win over the JDK, as with kotlinc:
// a jar of a platform's own java classes stands in for the JDK's, which
// has the classes that the jar lacks. The entries also in friends are
// friend paths (kotlinc's -Xfriend-paths).
//
// The jars and the JDK's image are opened in the store the class paths of
// the process share: see Retention.
func Open(jdkHome string, entries []string, friends ...string) (*Path, error) {
	return OpenRelease(jdkHome, 0, entries, friends...)
}

// OpenRelease is Open, with the JDK's API of an earlier Java release if
// release isn't 0, as kotlinc's -Xjdk-release: the JDK's lib/ct.sym's,
// which javac's --release reads. A release that is the JDK's own is its
// module image's.
func OpenRelease(jdkHome string, release int, entries []string, friends ...string) (*Path, error) {
	return openPath(jdkHome, release, entries, friends, nil)
}

// openPath is OpenRelease, and OpenModules if mo isn't nil.
func openPath(jdkHome string, release int, entries, friends []string, mo *ModuleOptions) (*Path, error) {
	start := time.Now()
	p := &Path{
		classes:   make(map[string]entry),
		packages:  make(map[string]bool),
		resources: make(map[string][]entry),
	}
	p.byPackage = sync.OnceValue(p.indexPackages)
	// The JDK is indexed on a goroutine of its own, into a map of its
	// own, while the entries are: its classes are added after theirs.
	type jdkResult struct {
		f   *sharedFile
		err error
	}
	var jdkDone chan jdkResult
	if jdkHome != "" {
		jdkDone = make(chan jdkResult, 1)
		go func() {
			f, err := acquireRelease(jdkHome, release)
			jdkDone <- jdkResult{f, err}
		}()
	}
	closeJDK := func() {
		if jdkDone != nil {
			if r := <-jdkDone; r.f != nil {
				files.release(r.f)
			}
		}
	}
	if mo != nil {
		if err := p.readModuleRoots(mo, entries); err != nil {
			p.Close()
			closeJDK()
			return nil, err
		}
	}
	if err := p.addEntries(entries, friends); err != nil {
		p.Close()
		closeJDK()
		return nil, err
	}
	if jdkDone != nil {
		r := <-jdkDone
		if r.err != nil {
			p.Close()
			return nil, r.err
		}
		p.files = append(p.files, r.f)
		p.image, p.jdk = r.f.image, r.f.jdk
	}
	if mo != nil {
		if err := p.addEntries(p.resolveModules(mo, entries), friends); err != nil {
			p.Close()
			return nil, err
		}
	}
	if p.jdk != nil {
		// The entries' classes hide the JDK's, which are duplicates.
		for name := range p.classes {
			if _, dup := p.jdk[name]; dup {
				if p.dups == nil {
					p.dups = map[string]bool{}
				}
				p.dups[name] = true
				p.jdkHidden++
			}
		}
	}
	p.IndexTime = time.Since(start)
	return p, nil
}

// acquireRelease returns the shared classes of the JDK at jdkHome: its
// module image's, or its API of release, if not 0: see OpenRelease.
func acquireRelease(jdkHome string, release int) (*sharedFile, error) {
	if release != 0 {
		ctSym := filepath.Join(jdkHome, "lib", "ct.sym")
		if _, err := os.Stat(ctSym); err != nil {
			// kotlinc's message.
			return nil, fmt.Errorf("This JDK does not have the 'ct.sym' file required for the '-Xjdk-release=%d' option: %s", release, jdkHome)
		}
		f, err := acquireCtSym(ctSym, release)
		if err != nil {
			return nil, fmt.Errorf("%w: %s", err, jdkHome)
		}
		if !f.ownRelease {
			return f, nil
		}
		files.release(f)
	}
	return acquireJDK(filepath.Join(jdkHome, "lib", "modules"))
}

func (p *Path) add(name string, e entry) {
	if p.layer {
		if p.base.inJDK(name) {
			p.hidesJDK = true
		}
		if p.base.Has(name) {
			p.hidesBase = true
			if p.dups == nil {
				p.dups = map[string]bool{}
			}
			p.dups[name] = true
			return
		}
	}
	if _, dup := p.classes[name]; dup {
		if p.dups == nil {
			p.dups = map[string]bool{}
		}
		p.dups[name] = true
		return
	}
	p.classes[name] = e
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		p.packages[name[:i]] = true
	} else {
		p.packages[""] = true
	}
}

// lookup returns where to read class name of p's own, and whether p has
// it: the entries' and the sources' classes, then the JDK's.
func (p *Path) lookup(name string) (entry, bool) {
	if e, ok := p.classes[name]; ok {
		return e, true
	}
	loc, ok := p.jdk[name]
	if !ok || p.mods != nil && !p.jdkVisible(name) {
		return entry{}, false
	}
	return p.image.entry(loc), true
}

// inJDK reports whether name is a class of p's own that p reads from the
// JDK's image: one of the image's that classes doesn't hide.
func (p *Path) inJDK(name string) bool {
	if _, ok := p.jdk[name]; !ok || p.mods != nil && !p.jdkVisible(name) {
		return false
	}
	_, hidden := p.classes[name]
	return !hidden
}

// eachName calls f with the name of each of p's own classes.
func (p *Path) eachName(f func(name string)) {
	for name := range p.classes {
		f(name)
	}
	for name := range p.jdk {
		if p.mods != nil && !p.jdkVisible(name) {
			continue
		}
		if p.jdkHidden > 0 {
			if _, hidden := p.classes[name]; hidden {
				continue
			}
		}
		f(name)
	}
}

// Duplicated reports whether more than one entry of the class path has
// the class name, as two modules that each declare a class of a name: the
// first entry's is the class, and a signature of the other's may name it
// with other type arguments.
func (p *Path) Duplicated(name string) bool {
	if p.dups[name] {
		return true
	}
	return p.base != nil && p.base.Duplicated(name)
}

// AddSource adds a class that a source file of the module declares, as a
// Java class of a module that mixes Java and Kotlin: info returns what
// its class file would hold, and module is the Java module of its
// module-info.java, or nil. It hides a class of the same name on the
// class path, as kotlinc's sources do. It is called before the path is
// shared.
func (p *Path) AddSource(name string, info func() (*classfile.Info, error), module *Module) {
	if p.inJDK(name) {
		p.jdkHidden++
	}
	p.classes[name] = entry{info: info, module: module}
	if p.names != nil {
		p.names.add(Hash(name))
	}
	p.own.bytes.Delete(name)
	p.own.infos.Delete(name)
	p.own.methods.Delete(name)
	p.sourceCount++
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		p.packages[name[:i]] = true
	} else {
		p.packages[""] = true
	}
}

// ModuleHidden reports whether a class of the JDK's image is in a package
// its module doesn't export to all modules, which the program, in the
// unnamed module, can't use (kotlinc's JAVA_MODULE_DOES_NOT_EXPORT_PACKAGE),
// and returns the module. A class of a jar, a directory or a source file
// is never hidden.
func (p *Path) ModuleHidden(name string) (module string, hidden bool) {
	e, ok := p.lookup(name)
	if !ok {
		if p.base != nil {
			return p.base.ModuleHidden(name)
		}
		return "", false
	}
	j, ok := e.src.(jdkImage)
	if !ok {
		return "", false
	}
	pkg := ""
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		pkg = name[:i]
	}
	module, exported := j.exported(pkg)
	return module, !exported
}

// Overlay returns a class path with p's classes, to which AddSource adds
// classes p doesn't see: a module's Java sources over a class path that
// checks of other versions of the module, or other modules, share.
// Closing it doesn't close p. Its Kotlin, Inline and Loaded figures are
// its own, the classes it reads from p count in p's.
func (p *Path) Overlay() *Path {
	o := &Path{
		classes:   map[string]entry{},
		packages:  map[string]bool{},
		resources: p.resources,
		resNames:  p.resNames,
		base:      p,
	}
	o.byPackage = sync.OnceValue(o.indexPackages)
	return o
}

// ErrLayer is the error of Layer for entries it can't put over its
// path as they would be on a path of their own.
var ErrLayer = errors.New("class path entries can't be layered")

// Layer returns the class path of p's entries followed by entries, jars
// and directories, as Open(jdk, append(p's entries, entries...)) would
// index them, reading p's classes from p: the classes p reads and parses
// are shared by every layer over it, which indexes only its own
// entries. A class of p hides one of entries of the same name, as an
// earlier entry does. The entries also in friends are friend paths.
// Closing the layer doesn't close p.
//
// It returns ErrLayer if a class of entries would hide one of the JDK's,
// as entries do on a path of their own and can't over p, which put its
// JDK after its own entries; p must have been opened by Open.
func (p *Path) Layer(entries []string, friends ...string) (*Path, error) {
	if p.base != nil {
		return nil, ErrLayer
	}
	start := time.Now()
	o := &Path{
		classes:   map[string]entry{},
		packages:  map[string]bool{},
		resources: make(map[string][]entry, len(p.resources)),
		resNames:  slices.Clip(p.resNames),
		base:      p,
		layer:     true,
	}
	for name, es := range p.resources {
		o.resources[name] = slices.Clip(es)
	}
	o.byPackage = sync.OnceValue(o.indexPackages)
	if err := o.addEntries(entries, friends); err != nil {
		o.Close()
		return nil, err
	}
	if o.hidesJDK {
		o.Close()
		return nil, ErrLayer
	}
	o.IndexTime = time.Since(start)
	return o, nil
}

// addEntries indexes jars and directories, earlier ones winning.
func (p *Path) addEntries(entries, friends []string) error {
	infos := make([]os.FileInfo, len(entries))
	var size int64
	for i, e := range entries {
		fi, err := os.Stat(e)
		if err != nil {
			return fmt.Errorf("class path: %w", err)
		}
		if infos[i] = fi; !fi.IsDir() {
			size += fi.Size()
		}
	}
	if len(p.classes) == 0 {
		// A jar takes 1 to 2 KB per class.
		p.classes = make(map[string]entry, min(size/2048, 1<<15))
	}
	for i, e := range entries {
		fi := infos[i]
		var err error
		friend := false
		for _, f := range friends {
			friend = friend || filepath.Clean(f) == filepath.Clean(e)
		}
		if fi.IsDir() {
			err = p.addDir(e, friend)
		} else {
			err = p.addJar(e, fi, friend)
		}
		if err != nil {
			return fmt.Errorf("class path: %s: %w", e, err)
		}
	}
	return nil
}

// HasSources reports whether AddSource added classes.
func (p *Path) HasSources() bool { return p.sourceCount > 0 }

// IsSource reports whether a class is one AddSource added.
func (p *Path) IsSource(name string) bool { return p.classes[name].info != nil }

// isResource reports whether a non-class file is Kotlin metadata the
// compiler reads: module files, which list each package's top-level
// declaration classes, and the descriptions of the built-in classes.
func isResource(name string) bool {
	return strings.HasSuffix(name, ".kotlin_builtins") ||
		strings.HasPrefix(name, "META-INF/") && strings.HasSuffix(name, ".kotlin_module") &&
			!strings.Contains(name[len("META-INF/"):], "/")
}

func (p *Path) addResource(name string, e entry) {
	if _, dup := p.resources[name]; !dup {
		p.resNames = append(p.resNames, name)
	}
	p.resources[name] = append(p.resources[name], e)
	if p.layer {
		if p.ownRes == nil {
			p.ownRes = map[string][]entry{}
		}
		p.ownRes[name] = append(p.ownRes[name], e)
	}
}

// HidesBase reports whether a Layer's own entries have a class its base
// has, which the base's hides.
func (p *Path) HidesBase() bool { return p.hidesBase }

// Own reports whether a class is one of a Layer's own entries', not its
// base's. It is false on a path that isn't a Layer's.
func (p *Path) Own(name string) bool {
	if !p.layer {
		return false
	}
	_, ok := p.classes[name]
	return ok
}

// OwnPackages returns the internal names of the packages of a Layer's
// own entries' classes.
func (p *Path) OwnPackages() []string {
	if !p.layer {
		return nil
	}
	return slices.Sorted(maps.Keys(p.packages))
}

// OwnResources returns the copies of a Kotlin metadata file that a
// Layer's own entries have, by the files' paths whose names end in
// suffix, in class path order.
func (p *Path) OwnResources(suffix string) (map[string][][]byte, error) {
	all := map[string][][]byte{}
	for name, es := range p.ownRes {
		if !strings.HasSuffix(name, suffix) {
			continue
		}
		for _, e := range es {
			data, err := readResource(name, e)
			if err != nil {
				return nil, err
			}
			all[name] = append(all[name], data)
		}
	}
	return all, nil
}

// Resource reads a Kotlin metadata file by its path in the jar or
// directory, e.g. kotlin/kotlin.kotlin_builtins. When several jars have
// it, the first on the class path wins, as for classes.
func (p *Path) Resource(name string) ([]byte, error) {
	es, ok := p.resources[name]
	if !ok {
		return nil, fmt.Errorf("%s not found", name)
	}
	return readResource(name, es[0])
}

// ResourceAll reads every copy of a Kotlin metadata file on the class
// path, in class path order.
func (p *Path) ResourceAll(name string) ([][]byte, error) {
	es, ok := p.resources[name]
	if !ok {
		return nil, fmt.Errorf("%s not found", name)
	}
	all := make([][]byte, len(es))
	for i, e := range es {
		data, err := readResource(name, e)
		if err != nil {
			return nil, err
		}
		all[i] = data
	}
	return all, nil
}

func readResource(name string, e entry) ([]byte, error) {
	data, err := e.src.read(&e)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", name, err)
	}
	return data, nil
}

// Resources returns the paths of the Kotlin metadata files whose names end
// in suffix, in class path order.
func (p *Path) Resources(suffix string) []string {
	var names []string
	for _, n := range p.resNames {
		if strings.HasSuffix(n, suffix) {
			names = append(names, n)
		}
	}
	return names
}

// HasKotlin reports whether the Kotlin standard library is on the class
// path: it describes the built-in classes such as kotlin.Int.
func (p *Path) HasKotlin() bool {
	_, ok := p.resources["kotlin/kotlin.kotlin_builtins"]
	return ok
}

// Close releases open files: those of p's own entries, not its base's.
// The jars and the JDK's image other class paths list stay open, and an
// unused one is kept as Retention says. Closing p again does nothing.
func (p *Path) Close() error {
	var errs []error
	for _, s := range p.sources {
		errs = append(errs, s.close())
	}
	p.sources = nil
	for _, f := range p.files {
		files.release(f)
	}
	p.files = nil
	return errors.Join(errs...)
}

// Len returns the number of indexed classes.
func (p *Path) Len() int {
	if p.base != nil {
		return p.base.Len() + len(p.classes)
	}
	return len(p.classes) + len(p.jdk) - p.jdkHidden
}

// Has reports whether a class exists, by internal name (java/util/Random).
func (p *Path) Has(name string) bool {
	_, ok := p.lookup(name)
	return ok || p.base != nil && p.base.Has(name)
}

// HasPackage reports whether any class is in the package, by internal name
// (java/util).
func (p *Path) HasPackage(pkg string) bool {
	if p.packages[pkg] {
		return true
	}
	if p.image != nil && p.image.hasPackage(pkg) && p.jdkPackageVisible(pkg) {
		return true
	}
	return p.base != nil && p.base.HasPackage(pkg)
}

// packageIndex is Path.byPackage's result.
type packageIndex struct {
	classes map[string][]string // package -> top-level classes, sorted
	all     map[string]bool     // packages, and the packages they are in
}

// Classes returns the internal names of the top-level classes of a
// package, by internal name (java/util), sorted: the classes whose names
// have no $ after the package's. They include Kotlin's file facades and
// synthetic classes: the caller reads them to tell. ok reports whether
// the package, or a package inside it, has a class: the root package ""
// does if the path has a class.
func (p *Path) Classes(pkg string) (names []string, ok bool) {
	idx := p.byPackage()
	if p.base == nil {
		return idx.classes[pkg], idx.all[pkg]
	}
	names, ok = p.base.Classes(pkg)
	ok = ok || idx.all[pkg]
	own := idx.classes[pkg]
	if len(own) == 0 {
		return names, ok
	}
	if m, done := p.merged.Load(pkg); done {
		return m.([]string), ok
	}
	m := slices.Concat(names, own)
	slices.Sort(m)
	m = slices.Compact(m)
	p.merged.Store(pkg, m)
	return m, ok
}

func (p *Path) indexPackages() packageIndex {
	p.ownPackage("") // p.pkgClasses
	idx := packageIndex{classes: map[string][]string{}, all: map[string]bool{}}
	for pkg, names := range p.pkgClasses {
		var top []string
		for _, name := range names {
			rel := name
			if pkg != "" {
				rel = name[len(pkg)+1:]
			}
			if !strings.Contains(rel, "$") && rel != "module-info" && rel != "package-info" {
				top = append(top, name)
			}
		}
		if top != nil {
			idx.classes[pkg] = top // sorted, as names are
		}
		for q := pkg; !idx.all[q]; {
			idx.all[q] = true
			i := strings.LastIndexByte(q, '/')
			if i < 0 {
				if q != "" {
					q = ""
					continue
				}
				break
			}
			q = q[:i]
		}
	}
	return idx
}

// Package returns the internal names of the classes in a package, by
// internal name (java/util), sorted. Classes of nested packages aren't in
// it. An overlay's are its own and its base's. The slice must not be
// modified.
func (p *Path) Package(pkg string) []string {
	if p.base != nil {
		own := p.ownPackage(pkg)
		base := p.base.Package(pkg)
		if len(own) == 0 {
			return base
		}
		if len(base) == 0 {
			return own
		}
		all := slices.Concat(own, base)
		slices.Sort(all)
		return slices.Compact(all)
	}
	return p.ownPackage(pkg)
}

// ownPackage is Package of p's own classes.
func (p *Path) ownPackage(pkg string) []string {
	p.pkgOnce.Do(func() {
		p.pkgClasses = map[string][]string{}
		p.eachName(func(name string) {
			i := strings.LastIndexByte(name, '/')
			pk := ""
			if i >= 0 {
				pk = name[:i]
			}
			p.pkgClasses[pk] = append(p.pkgClasses[pk], name)
		})
		for _, names := range p.pkgClasses {
			slices.Sort(names)
		}
	})
	return p.pkgClasses[pkg]
}

// cacheOf returns the caches of the classes of e's source: the store's
// file's, or p's own.
func (p *Path) cacheOf(e entry) *caches {
	if s, ok := e.src.(sharedSource); ok {
		return s.cache()
	}
	return &p.own
}

// Bytes reads a class file by internal name. The returned bytes are shared
// for the lifetime of Path and must not be modified.
func (p *Path) Bytes(name string) ([]byte, error) {
	e, ok := p.lookup(name)
	if !ok && p.base != nil {
		return p.base.Bytes(name)
	}
	if !ok {
		return nil, fmt.Errorf("class %s not found", name)
	}
	if e.info != nil {
		return nil, fmt.Errorf("class %s is in a source file", name)
	}
	c := p.cacheOf(e)
	if load, ok := c.bytes.Load(name); ok {
		return load.(func() ([]byte, error))()
	}
	load := sync.OnceValues(func() ([]byte, error) {
		data, err := e.src.read(&e)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", name, err)
		}
		return data, nil
	})
	actual, _ := c.bytes.LoadOrStore(name, load)
	return actual.(func() ([]byte, error))()
}

// MethodReader indexes a class's methods once and decodes their bodies on
// demand. It shares the class bytes and constant pool across inline calls.
func (p *Path) MethodReader(name string) (*classfile.MethodReader, error) {
	e, own := p.lookup(name)
	if !own && p.base != nil {
		return p.base.MethodReader(name)
	}
	c := p.cacheOf(e)
	if load, ok := c.methods.Load(name); ok {
		return load.(func() (*classfile.MethodReader, error))()
	}
	load := sync.OnceValues(func() (*classfile.MethodReader, error) {
		data, err := p.Bytes(name)
		if err != nil {
			return nil, err
		}
		return classfile.NewMethodReader(data)
	})
	actual, _ := c.methods.LoadOrStore(name, load)
	return actual.(func() (*classfile.MethodReader, error))()
}

// Friend reports whether a class is in a friend path, by internal name.
func (p *Path) Friend(name string) bool {
	if e, own := p.lookup(name); own || p.base == nil {
		return e.friend
	}
	return p.base.Friend(name)
}

// Load reads and parses a class by internal name. The result is shared and
// must not be modified. Source declarations are supplied by their owner.
func (p *Path) Load(name string) (*classfile.Info, error) {
	e, own := p.lookup(name)
	if e.info != nil {
		return e.info()
	}
	if !own && p.base != nil {
		return p.base.Load(name)
	}
	c := p.cacheOf(e)
	if load, ok := c.infos.Load(name); ok {
		return load.(func() (*classfile.Info, error))()
	}
	load := sync.OnceValues(func() (*classfile.Info, error) {
		start := time.Now()
		data, err := p.Bytes(name)
		if err != nil {
			return nil, err
		}
		info, err := classfile.Parse(data)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", name, err)
		}
		p.loaded.Add(1)
		p.loadNanos.Add(int64(time.Since(start)))
		return info, nil
	})
	actual, _ := c.infos.LoadOrStore(name, load)
	return actual.(func() (*classfile.Info, error))()
}

// Loaded returns how many classes Load has read and the total time spent,
// summed over goroutines. A class of a jar or the JDK's image that another
// class path already read counts in that one's.
func (p *Path) Loaded() (int, time.Duration) {
	return int(p.loaded.Load()), time.Duration(p.loadNanos.Load())
}

// FindJDK returns the home directory of a JDK with a module image: JAVA_HOME
// if set, otherwise the JDK of the java command on PATH.
func FindJDK() (string, error) {
	isJDK := func(home string) bool {
		_, err := os.Stat(filepath.Join(home, "lib", "modules"))
		return err == nil
	}
	if home := os.Getenv("JAVA_HOME"); home != "" {
		if isJDK(home) {
			return home, nil
		}
		return "", fmt.Errorf("JAVA_HOME=%s has no lib/modules", home)
	}
	java, err := exec.LookPath("java")
	if err == nil {
		if java, err = filepath.EvalSymlinks(java); err == nil {
			if home := filepath.Dir(filepath.Dir(java)); isJDK(home) {
				return home, nil
			}
		}
	}
	return "", errors.New("no JDK found: set JAVA_HOME or use -jdk-home")
}

// FindStdlib returns the path of kotlin-stdlib.jar: in KOTLIN_HOME/lib if
// set, otherwise next to the kotlinc command on PATH.
func FindStdlib() (string, error) {
	jar := func(home string) string {
		p := filepath.Join(home, "lib", "kotlin-stdlib.jar")
		if _, err := os.Stat(p); err != nil {
			return ""
		}
		return p
	}
	if home := os.Getenv("KOTLIN_HOME"); home != "" {
		if p := jar(home); p != "" {
			return p, nil
		}
		return "", fmt.Errorf("KOTLIN_HOME=%s has no lib/kotlin-stdlib.jar", home)
	}
	kotlinc, err := exec.LookPath("kotlinc")
	if err == nil {
		if kotlinc, err = filepath.EvalSymlinks(kotlinc); err == nil {
			// bin/kotlinc, in a distribution or in Homebrew's libexec.
			home := filepath.Dir(filepath.Dir(kotlinc))
			for _, h := range []string{home, filepath.Join(home, "libexec")} {
				if p := jar(h); p != "" {
					return p, nil
				}
			}
		}
	}
	return "", errors.New("kotlin-stdlib.jar not found: set KOTLIN_HOME")
}

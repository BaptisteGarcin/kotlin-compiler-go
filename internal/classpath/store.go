package classpath

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// The store shares opened jars and JDK images, and the classes read from
// them, among the class paths of the process: a language server opens a
// class path for each module of a project, and most modules list the same
// jars and the same JDK. A file is opened and indexed once, whatever the
// number of class paths that list it, and a class read from it is read and
// parsed once.
//
// A file is keyed by its path, size and modification time: a file rebuilt
// is another file, which a class path opened after the build reads, while
// one opened before keeps reading the old one. Directories of classes,
// which builds change often and few class paths share, aren't shared.
//
// Each class path counts among the users of the files it lists until it is
// closed. A file no class path uses is kept, by Retention, for the next
// class path that lists it: a language server closes a module's class path
// and opens it again for the next search.

// caches are the classes read from one source, by internal name. The
// bytes and decoded objects are immutable, and a concurrent first lookup
// performs the read once.
type caches struct {
	bytes   sync.Map // string -> func() ([]byte, error)
	infos   sync.Map // string -> func() (*classfile.Info, error)
	methods sync.Map // string -> func() (*classfile.MethodReader, error)
}

// A sharedSource is a source whose classes are cached in the source,
// for every class path that reads it, not in each class path.
type sharedSource interface {
	cache() *caches
}

// Retention says which files that no class path uses the store keeps open
// for the next class path that lists them, with the classes read from them.
type Retention struct {
	// Files is the most unused files kept: past it, the file unused the
	// longest is closed. 0 closes a file when the last class path that
	// uses it is closed.
	Files int
	// Idle is how long an unused file is kept; 0 keeps it until Files
	// closes it.
	Idle time.Duration
}

// DefaultRetention is the store's retention until SetRetention changes it.
var DefaultRetention = Retention{Files: 1024, Idle: 10 * time.Minute}

// SetRetention sets which unused files the store keeps, closing those it
// no longer keeps.
func SetRetention(r Retention) {
	files.setRetention(r)
}

// CloseUnused closes the files no class path uses, and drops the classes
// read from them.
func CloseUnused() {
	files.closeUnused()
}

type fileKey struct {
	path string // absolute
	size int64
	mod  int64 // modification time, Unix nanoseconds
}

// A sharedFile is a jar or a JDK image of the store.
type sharedFile struct {
	key  fileKey
	once sync.Once
	err  error
	jar  *jar
	// image is a JDK's module image, or its ct.sym's API of a release,
	// and jdk its classes: see Path.jdk.
	image jdkImage
	jdk   map[string]uint64
	// ownRelease is set on a ct.sym's release that is the JDK's own,
	// whose API is its module image's: image is nil.
	ownRelease bool

	// The fields below are guarded by the store's mu.
	refs   int
	idleAt time.Time   // when refs last dropped to 0
	timer  *time.Timer // closes the file after Retention.Idle
	gen    uint64      // counts acquires, which stale a timer
}

func (f *sharedFile) close() error {
	switch {
	case f.jar != nil:
		return f.jar.close()
	case f.image != nil:
		return f.image.close()
	}
	return nil
}

type store struct {
	mu     sync.Mutex
	files  map[fileKey]*sharedFile
	latest map[string]fileKey // the key of each path last acquired
	idle   int                // the files of no users
	ret    Retention
}

var files = &store{
	files:  map[fileKey]*sharedFile{},
	latest: map[string]fileKey{},
	ret:    DefaultRetention,
}

// keyOf returns the key of the file at path, of which fi is os.Stat's.
func keyOf(path string, fi os.FileInfo) fileKey {
	if !filepath.IsAbs(path) {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
	}
	return fileKey{path: filepath.Clean(path), size: fi.Size(), mod: fi.ModTime().UnixNano()}
}

// acquire returns the shared file of key, opening it with open if no
// class path has, and counts the caller among its users until it calls
// release. open is called once, even when class paths acquire the file
// concurrently.
func (s *store) acquire(key fileKey, open func(f *sharedFile) error) (*sharedFile, error) {
	s.mu.Lock()
	f := s.files[key]
	var stale *sharedFile
	if f == nil {
		f = &sharedFile{key: key}
		s.files[key] = f
		// A file rebuilt since: the old one isn't listed again.
		if old, ok := s.latest[key.path]; ok && old != key {
			if o := s.files[old]; o != nil && o.refs == 0 {
				s.removeLocked(o)
				stale = o
			}
		}
		s.latest[key.path] = key
	}
	if f.refs == 0 && f.idleAt != (time.Time{}) {
		s.idle--
		f.idleAt = time.Time{}
	}
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	f.refs++
	f.gen++
	s.mu.Unlock()
	if stale != nil {
		stale.close()
	}
	f.once.Do(func() { f.err = open(f) })
	if f.err != nil {
		err := f.err
		s.release(f)
		return nil, err
	}
	return f, nil
}

// release counts a user of f out: see acquire.
func (s *store) release(f *sharedFile) {
	s.mu.Lock()
	f.refs--
	if f.refs > 0 {
		s.mu.Unlock()
		return
	}
	var closing []*sharedFile
	if f.err != nil || s.ret.Files <= 0 || s.latest[f.key.path] != f.key {
		s.removeLocked(f)
		closing = append(closing, f)
	} else {
		f.idleAt = time.Now()
		s.idle++
		if s.ret.Idle > 0 {
			gen := f.gen
			f.timer = time.AfterFunc(s.ret.Idle, func() { s.expire(f, gen) })
		}
		closing = s.trimLocked()
	}
	s.mu.Unlock()
	for _, c := range closing {
		c.close()
	}
}

// expire closes f if no class path has acquired it since the release of
// generation gen.
func (s *store) expire(f *sharedFile, gen uint64) {
	s.mu.Lock()
	if f.refs > 0 || f.gen != gen || s.files[f.key] != f {
		s.mu.Unlock()
		return
	}
	s.removeLocked(f)
	s.mu.Unlock()
	f.close()
}

// removeLocked takes f, of no users, out of the store.
func (s *store) removeLocked(f *sharedFile) {
	if s.files[f.key] != f {
		return
	}
	delete(s.files, f.key)
	if s.latest[f.key.path] == f.key {
		delete(s.latest, f.key.path)
	}
	if f.refs == 0 && f.idleAt != (time.Time{}) {
		s.idle--
	}
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
}

// trimLocked takes out of the store the unused files past Retention.Files,
// those unused the longest, and returns them to be closed.
func (s *store) trimLocked() []*sharedFile {
	var out []*sharedFile
	for s.idle > max(s.ret.Files, 0) {
		var oldest *sharedFile
		for _, f := range s.files {
			if f.refs == 0 && f.idleAt != (time.Time{}) && (oldest == nil || f.idleAt.Before(oldest.idleAt)) {
				oldest = f
			}
		}
		if oldest == nil {
			break
		}
		s.removeLocked(oldest)
		out = append(out, oldest)
	}
	return out
}

func (s *store) setRetention(r Retention) {
	s.mu.Lock()
	s.ret = r
	closing := s.trimLocked()
	for _, f := range s.files {
		if f.refs > 0 || f.idleAt == (time.Time{}) {
			continue
		}
		if f.timer != nil {
			f.timer.Stop()
			f.timer = nil
		}
		if r.Idle <= 0 {
			continue
		}
		left := r.Idle - time.Since(f.idleAt)
		gen := f.gen
		f.timer = time.AfterFunc(max(left, 0), func() { s.expire(f, gen) })
	}
	s.mu.Unlock()
	for _, f := range closing {
		f.close()
	}
}

func (s *store) closeUnused() {
	s.mu.Lock()
	var closing []*sharedFile
	for _, f := range s.files {
		if f.refs == 0 && f.idleAt != (time.Time{}) {
			closing = append(closing, f)
		}
	}
	for _, f := range closing {
		s.removeLocked(f)
	}
	s.mu.Unlock()
	for _, f := range closing {
		f.close()
	}
}

// counts returns the number of files the store keeps that no class path
// uses, and the number it has in all, for tests.
func (s *store) counts() (unused, all int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idle, len(s.files)
}

// acquireJar returns the shared jar at path, of which fi is os.Stat's.
func acquireJar(path string, fi os.FileInfo) (*sharedFile, error) {
	return files.acquire(keyOf(path, fi), func(f *sharedFile) error {
		j, err := openJar(path)
		f.jar = j
		return err
	})
}

// acquireJDK returns the shared JDK image at path.
func acquireJDK(path string) (*sharedFile, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	return files.acquire(keyOf(path, fi), func(f *sharedFile) error {
		j, classes, err := openJImage(path)
		if err != nil {
			if j != nil {
				j.close()
			}
			return err
		}
		f.image, f.jdk = j, classes
		return nil
	})
}

// acquireCtSym returns the shared API of release in the JDK's ct.sym at
// path: see openCtSym. Its image is nil, and ownRelease set, if release
// is the JDK's own.
func acquireCtSym(path string, release int) (*sharedFile, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	key := keyOf(path, fi)
	// Each release of the file is a file of the store's.
	key.path += "!release=" + strconv.Itoa(release)
	return files.acquire(key, func(f *sharedFile) error {
		s, classes, own, err := openCtSym(path, release)
		if err != nil {
			return err
		}
		if release == own {
			f.ownRelease = true
			return nil
		}
		f.image, f.jdk = s, classes
		return nil
	})
}

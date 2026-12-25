// Package classfile writes JVM class files (version 52, Java 8, with
// StackMapTable frames, which SetMajor raises for a higher JVM target)
// and reads the parts of them the compiler needs.
package classfile

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"hash/maphash"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

const (
	AccPublic     = 0x0001
	AccPrivate    = 0x0002
	AccStatic     = 0x0008
	AccFinal      = 0x0010
	AccEnum       = 0x4000
	AccAnnotation = 0x2000
	AccSuper      = 0x0020
	AccVolatile   = 0x0040 // a field's; a method's is AccBridge
	AccTransient  = 0x0080 // a field's; a method's is AccVarargs
	// A method's: AccSynchronized has a class's AccSuper's value.
	AccSynchronized = 0x0020
	AccNative       = 0x0100 // a method's, without code
	AccStrict       = 0x0800

	majorVersion = 52 // Java 8
	// Java9 is Java 9's major version, from which kotlinc concatenates
	// strings with StringConcatFactory.
	Java9 = 53
	// Java17 is Java 17's major version, from which classes have a
	// PermittedSubclasses attribute.
	Java17 = 61
)

// TargetMajor returns the class file major version of JVM target, as
// kotlinc's -jvm-target names it: 1.8 or 9 and later. "" is 1.8.
func TargetMajor(target string) (uint16, bool) {
	if target == "" || target == "1.8" {
		return majorVersion, true
	}
	n, err := strconv.Atoi(target)
	if err != nil || n < 9 || n > 28 || strconv.Itoa(n) != target {
		return 0, false
	}
	return uint16(44 + n), true
}

// TargetName returns the JVM target of class file major version major,
// as kotlinc's -jvm-target names it.
func TargetName(major int) string {
	if major <= majorVersion {
		return "1." + strconv.Itoa(major-44)
	}
	return strconv.Itoa(major - 44)
}

// Major returns the major version of class file data, or 0 if data isn't
// one.
func Major(data []byte) int {
	if len(data) < 8 || binary.BigEndian.Uint32(data) != 0xCAFEBABE {
		return 0
	}
	return int(binary.BigEndian.Uint16(data[6:8]))
}

// SetMajor returns class file data with major version major if this
// package wrote it, as version 52: a copy, data is left as it is. Other
// class files, such as a library's that the compiler copies, keep their
// version.
func SetMajor(data []byte, major uint16) []byte {
	if major == majorVersion || Major(data) != majorVersion {
		return data
	}
	out := append([]byte(nil), data...)
	binary.BigEndian.PutUint16(out[6:8], major)
	return out
}

const (
	tagUtf8               = 1
	tagInteger            = 3
	tagFloat              = 4
	tagLong               = 5
	tagDouble             = 6
	tagClass              = 7
	tagString             = 8
	tagFieldref           = 9
	tagMethodref          = 10
	tagInterfaceMethodref = 11
	tagNameAndType        = 12
	tagMethodHandle       = 15
	tagMethodType         = 16
	tagDynamic            = 17
	tagInvokeDynamic      = 18
)

// RefInvokeStatic is the method handle kind of a static method.
const RefInvokeStatic = 6

type poolKey struct {
	tag  byte
	a, b string
	n    uint64
}

// Pool is a constant pool with deduplication. It also holds the class's
// bootstrap methods, which InvokeDynamic constants refer to by index.
//
// Most constants are found by the indexes of the constants they hold, as
// a Methodref by its Class and NameAndType, so only Utf8 constants are
// found by a string.
type Pool struct {
	buf   []byte
	count uint16 // next free index
	// utf8 are the Utf8 constants, in the order of their indexes.
	utf8 []utf8Const
	// t finds the Utf8, NameAndType and member reference constants: see
	// poolTab. It is nil before the first constant and once Bytes has
	// written the pool.
	t *poolTab
	// invalid are the strings of the Utf8 constants that aren't valid
	// UTF-8, by index: read, which reads the others from the pool's
	// bytes, can't.
	invalid   map[uint16]string
	index     map[poolKey]uint16 // the other constants
	bootstrap [][]uint16         // each a method handle and its arguments
	bsmIndex  map[string]uint16
}

// reserve makes room for a constant of slots slots and returns its index.
func (p *Pool) reserve(slots uint16) uint16 {
	if p.count == 0 {
		p.count = 1
	}
	if int(p.count)+int(slots) > math.MaxUint16 {
		panic("constant pool overflow")
	}
	i := p.count
	p.count += slots
	return i
}

func (p *Pool) add(k poolKey, entry []byte, slots uint16) uint16 {
	if p.index == nil {
		p.index = map[poolKey]uint16{}
	}
	if i, ok := p.index[k]; ok {
		return i
	}
	i := p.reserve(slots)
	p.buf = append(p.buf, entry...)
	p.index[k] = i
	return i
}

func u2(b []byte, v uint16) []byte { return binary.BigEndian.AppendUint16(b, v) }
func u4(b []byte, v uint32) []byte { return binary.BigEndian.AppendUint32(b, v) }

// modifiedUTF8 encodes s the way class files require: NUL as two bytes and
// supplementary characters as surrogate pairs.
func modifiedUTF8(s string) []byte {
	return appendModifiedUTF8(make([]byte, 0, len(s)), s)
}

// MaxStringConstant is the most bytes of modified UTF-8 a constant pool
// entry can hold, and so a String constant.
const MaxStringConstant = math.MaxUint16

// ModifiedUTF8Len returns the length of s in modified UTF-8.
func ModifiedUTF8Len(s string) int {
	n := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c != 0 && c < 0x80 {
			n++
			i++
			continue
		}
		r, w := nextRune(s, i)
		n += runeLen(r)
		i += w
	}
	return n
}

// runeLen returns the length of r in modified UTF-8.
func runeLen(r rune) int {
	switch {
	case r != 0 && r < 0x80:
		return 1
	case r < 0x800:
		return 2
	case r < 0x10000:
		return 3
	}
	return 6 // a surrogate pair
}

// SplitString splits s into parts whose modified UTF-8 fits a constant
// pool entry, without splitting a character or a surrogate pair.
func SplitString(s string) []string {
	var parts []string
	start, n := 0, 0
	for i := 0; i < len(s); {
		r, w := nextRune(s, i)
		l := runeLen(r)
		if n+l > MaxStringConstant {
			parts = append(parts, s[start:i])
			start, n = i, 0
		}
		n += l
		i += w
	}
	return append(parts, s[start:])
}

func appendModifiedUTF8(out []byte, s string) []byte {
	ascii := true
	for i := range len(s) {
		if s[i] == 0 || s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return append(out, s...)
	}
	for i := 0; i < len(s); {
		r, w := nextRune(s, i)
		i += w
		switch {
		case r != 0 && r < 0x80:
			out = append(out, byte(r))
		case r < 0x800:
			out = append(out, byte(0xC0|r>>6), byte(0x80|r&0x3F))
		case r < 0x10000:
			out = append(out, byte(0xE0|r>>12), byte(0x80|(r>>6)&0x3F), byte(0x80|r&0x3F))
		default:
			hi, lo := utf16.EncodeRune(r)
			for _, c := range [2]rune{hi, lo} {
				out = append(out, byte(0xE0|c>>12), byte(0x80|(c>>6)&0x3F), byte(0x80|c&0x3F))
			}
		}
	}
	return out
}

func (p *Pool) Utf8(s string) uint16 { return p.utf8[p.utf8Const(s)].i }

// utf8Const returns the position in p.utf8 of the Utf8 constant of s,
// which it adds if the pool doesn't have it.
func (p *Pool) utf8Const(s string) int {
	t := p.t
	if t == nil {
		t = p.tab()
	}
	// The same string as one asked for before, most often.
	data := unsafe.StringData(s)
	last := &t.last[uint64(uintptr(unsafe.Pointer(data)))*0x9E3779B97F4A7C15>>(64-lastBits)]
	if last.p == data && int(last.size) == len(s) && data != nil {
		return int(last.n) - 1
	}
	h := uint32(maphash.String(poolSeed, s))
	mask := uint32(len(t.utf8) - 1)
	for i := h & mask; ; i = (i + 1) & mask {
		v := t.utf8[i]
		if v == 0 {
			break
		}
		if n := int(v&0xFFFF) - 1; v>>16 == h>>16 && p.utf8[n].hash == h && p.utf8[n].s == s {
			*last = lastSlot{data, uint32(len(s)), uint32(n + 1)}
			return n
		}
	}
	// Encode directly into the destination pool, avoiding a temporary
	// byte slice for every newly encountered string.
	plain, nests := scanUtf8(s)
	start := len(p.buf)
	p.buf = append(p.buf, tagUtf8, 0, 0)
	if plain {
		p.buf = append(p.buf, s...)
	} else {
		p.buf = appendModifiedUTF8(p.buf, s)
		if !utf8.ValidString(s) {
			// Its bytes in the pool read as another string.
			if p.invalid == nil {
				p.invalid = map[uint16]string{}
			}
			p.invalid[p.count] = s
		}
	}
	size := len(p.buf) - start - 3
	if size > math.MaxUint16 {
		p.buf = p.buf[:start]
		panic("string constant too long")
	}
	if p.count == 0 {
		p.count = 1
	}
	if p.count == math.MaxUint16 {
		p.buf = p.buf[:start]
		panic("constant pool overflow")
	}
	n := len(p.utf8)
	p.utf8 = append(p.utf8, utf8Const{s: s, hash: h, i: p.count, nests: nests})
	p.count++
	if 2*len(p.utf8) > len(t.utf8) {
		t.growUtf8(p.utf8)
	} else {
		t.putUtf8(h, n)
	}
	*last = lastSlot{data, uint32(len(s)), uint32(n + 1)}
	p.buf[start+1], p.buf[start+2] = byte(size>>8), byte(size)
	return n
}

func (p *Pool) Class(name string) uint16 {
	n := p.utf8Const(name)
	if i := p.utf8[n].class; i != 0 {
		return i
	}
	i, u := p.reserve(1), p.utf8[n].i
	p.buf = append(p.buf, tagClass, byte(u>>8), byte(u))
	p.utf8[n].class = i
	return i
}

func (p *Pool) String(s string) uint16 {
	n := p.utf8Const(s)
	if i := p.utf8[n].str; i != 0 {
		return i
	}
	i, u := p.reserve(1), p.utf8[n].i
	p.buf = append(p.buf, tagString, byte(u>>8), byte(u))
	p.utf8[n].str = i
	return i
}

func (p *Pool) Int(v int32) uint16 { return p.word(tagInteger, uint32(v)) }

func (p *Pool) Float(v float32) uint16 { return p.word(tagFloat, math.Float32bits(v)) }

// word returns the Integer or Float constant of tag with the bits v.
func (p *Pool) word(tag byte, v uint32) uint16 {
	t, k := p.tab(), uint64(tag)<<32|uint64(v)
	if i := t.ints.get(k); i != 0 {
		return i
	}
	i := p.reserve(1)
	p.buf = u4(append(p.buf, tag), v)
	t.ints.put(k, i)
	return i
}

func (p *Pool) Long(v int64) uint16 {
	e := binary.BigEndian.AppendUint64([]byte{tagLong}, uint64(v))
	return p.add(poolKey{tag: tagLong, n: uint64(v)}, e, 2)
}

func (p *Pool) Double(v float64) uint16 {
	bits := math.Float64bits(v)
	e := binary.BigEndian.AppendUint64([]byte{tagDouble}, bits)
	return p.add(poolKey{tag: tagDouble, n: bits}, e, 2)
}

func (p *Pool) NameAndType(name, desc string) uint16 {
	n, d := p.Utf8(name), p.Utf8(desc)
	k := uint64(n)<<16 | uint64(d)
	t := p.tab()
	if i := t.nat.get(k); i != 0 {
		return i
	}
	i := p.reserve(1)
	p.buf = append(p.buf, tagNameAndType, byte(n>>8), byte(n), byte(d>>8), byte(d))
	t.nat.put(k, i)
	return i
}

// ref returns the Fieldref, Methodref or InterfaceMethodref constant of
// tag for a member.
func (p *Pool) ref(tag byte, owner, name, desc string) uint16 {
	c, nt := p.Class(owner), p.NameAndType(name, desc)
	k := uint64(tag)<<32 | uint64(c)<<16 | uint64(nt)
	t := p.tab()
	if i := t.refs.get(k); i != 0 {
		return i
	}
	i := p.reserve(1)
	p.buf = append(p.buf, tag, byte(c>>8), byte(c), byte(nt>>8), byte(nt))
	t.refs.put(k, i)
	return i
}

func (p *Pool) Field(owner, name, desc string) uint16 {
	return p.ref(tagFieldref, owner, name, desc)
}

func (p *Pool) Method(owner, name, desc string) uint16 {
	return p.ref(tagMethodref, owner, name, desc)
}

func (p *Pool) InterfaceMethod(owner, name, desc string) uint16 {
	return p.ref(tagInterfaceMethodref, owner, name, desc)
}

// MethodHandle returns a method handle constant of the given kind for a
// Methodref or InterfaceMethodref.
func (p *Pool) MethodHandle(kind byte, ref uint16) uint16 {
	return p.add(poolKey{tag: tagMethodHandle, n: uint64(kind)<<16 | uint64(ref)}, u2([]byte{tagMethodHandle, kind}, ref), 1)
}

func (p *Pool) MethodType(desc string) uint16 {
	d := p.Utf8(desc)
	return p.add(poolKey{tag: tagMethodType, a: desc}, u2([]byte{tagMethodType}, d), 1)
}

// Bootstrap adds a bootstrap method, a method handle and its static
// arguments (constants), and returns its index.
func (p *Pool) Bootstrap(handle uint16, args ...uint16) uint16 {
	entry := append([]uint16{handle}, args...)
	key := fmt.Sprint(entry)
	if i, ok := p.bsmIndex[key]; ok {
		return i
	}
	if p.bsmIndex == nil {
		p.bsmIndex = map[string]uint16{}
	}
	i := uint16(len(p.bootstrap))
	p.bootstrap = append(p.bootstrap, entry)
	p.bsmIndex[key] = i
	return i
}

func (p *Pool) InvokeDynamic(bsm uint16, name, desc string) uint16 {
	nt := p.NameAndType(name, desc)
	return p.add(poolKey{tag: tagInvokeDynamic, a: name, b: desc, n: uint64(bsm)}, u2(u2([]byte{tagInvokeDynamic}, bsm), nt), 1)
}

type member struct {
	access, name, desc uint16
	nameStr            string // the name, for AddDelegates, HasMethod and FieldSignature
	descriptor         string
	excNames           []string // the Exceptions, by internal name
	code               *Code
	constant           uint16   // a field's ConstantValue, or 0
	exceptions         []uint16 // a method's Exceptions
	anns               annotations
	params             []annotations // the parameters', by index
	synthetic          int           // leading parameters without annotations: see SyntheticParams
	paramNames         []ParamName   // the MethodParameters set by NameParams, by index
	deflt              *ElementValue // an annotation method's AnnotationDefault
	deprecated         bool          // the Deprecated attribute
	signature          string        // the Signature attribute, if any
}

// annotations are the annotations of a class, member or parameter: those
// visible to reflection and those that aren't.
type annotations struct {
	visible, invisible []Annotation
	// typeVisible and typeInvisible are the type annotations, and
	// typesLater the TypeAnnotators that add more once the class is
	// written.
	typeVisible, typeInvisible []TypeAnnotation
	typesLater                 []TypeAnnotator
}

func (a *annotations) add(an Annotation, visible bool) {
	if visible {
		a.visible = append(a.visible, an)
	} else {
		a.invisible = append(a.invisible, an)
	}
}

// Class is a class file being built.
type Class struct {
	Pool
	Access     uint16
	Name       string
	Super      string
	SourceFile string
	// SMAP is the class's source map, if code inlined into it has lines
	// of other files: it is written to the SourceDebugExtension
	// attribute, and to the @kotlin.jvm.internal.SourceDebugExtension
	// annotation, as kotlinc writes them, if it maps any.
	SMAP       *SMAP
	Interfaces []string
	// InnerClasses are the entries of the InnerClasses attribute: the
	// class itself if it is nested, and the nested classes it declares
	// or refers to.
	InnerClasses []InnerClassEntry
	// Nested, if set, gives the entry of a class the class file names,
	// whether it is nested: Bytes adds those the class's constants name,
	// in descriptors and generic signatures too, as the JVM specification
	// asks and kotlinc writes them. A Kotlin compiler reading the class
	// file needs them to tell a nested class's name from a top-level one
	// with $ in it, as in an annotation of a nested annotation class.
	Nested func(name string) (InnerClassEntry, bool)
	// Hidden, if set, reports the classes the class's code can't name, a
	// package-private class of another package: its methods leave a value
	// of one uncast, create its arrays as Object arrays and declare its
	// locals as Objects, as kotlinc does where Kotlin infers such a type.
	Hidden func(name string) bool
	// ParamNames says whether the class's methods get a MethodParameters
	// attribute, which kotlinc writes with -java-parameters.
	ParamNames bool
	// Enclosing is set on a local or anonymous class declared in a
	// method: the EnclosingMethod attribute's class, method name and
	// descriptor.
	Enclosing *EnclosingMethod
	// Line is the line of the class's declaration, which methods the
	// compiler generates for it, without lines of their own, get.
	Line int
	// Signature is the class's generic signature, its Signature
	// attribute, if it has one.
	Signature string
	// Permitted are the classes of the PermittedSubclasses attribute, of
	// a sealed class or interface, if it has one.
	Permitted []string
	fields    []*member
	// components are the record components of a record's Record
	// attribute, which only has one if it has some.
	components []*member
	methods    []*member
	written    bool // see Written
	anns       annotations
}

// EnclosingMethod is the method a local or anonymous class is declared
// in: Name and Desc are empty if it is not in a method.
type EnclosingMethod struct {
	Class, Name, Desc string
}

// InnerClassEntry is an entry of the InnerClasses attribute: a nested
// class, the class it is declared in and its simple name, which are
// empty for an anonymous class, and its access flags as declared.
type InnerClassEntry struct {
	Inner, Outer, Simple string
	Access               uint16
}

func NewClass(access uint16, name, super string) *Class {
	return &Class{Access: access, Name: name, Super: super}
}

func (c *Class) AddField(access uint16, name, desc string) {
	c.fields = append(c.fields, &member{access: access, name: c.Utf8(name), nameStr: name, desc: c.Utf8(desc), descriptor: desc})
}

// AddConstField adds a static final field whose ConstantValue is value,
// an Integer, Long, Float, Double or String constant of the pool.
func (c *Class) AddConstField(access uint16, name, desc string, value uint16) {
	c.fields = append(c.fields, &member{access: access, name: c.Utf8(name), nameStr: name, desc: c.Utf8(desc), descriptor: desc, constant: value})
}

// AddRecordComponent adds a record component to the class's Record
// attribute and returns it, for its signature and annotations.
func (c *Class) AddRecordComponent(name, desc string) MemberRef {
	m := &member{name: c.Utf8(name), nameStr: name, desc: c.Utf8(desc), descriptor: desc}
	c.components = append(c.components, m)
	return MemberRef{m}
}

// FieldSignature returns the generic signature of the class's field of a
// name, if it has one.
func (c *Class) FieldSignature(name string) string {
	for _, f := range c.fields {
		if f.nameStr == name {
			return f.signature
		}
	}
	return ""
}

// NewMethod adds a method and returns its code buffer.
func (c *Class) NewMethod(access uint16, name, desc string) *Code {
	code := newCode(&c.Pool, c.Name, access, name, desc)
	code.hidden = c.Hidden
	c.methods = append(c.methods, &member{access: access, name: c.Utf8(name), nameStr: name, desc: c.Utf8(desc), descriptor: desc, code: code})
	return code
}

// AddAbstractMethod adds a method without code.
func (c *Class) AddAbstractMethod(access uint16, name, desc string) {
	c.methods = append(c.methods, &member{access: access, name: c.Utf8(name), nameStr: name, desc: c.Utf8(desc), descriptor: desc})
}

// HasMethod reports whether the class has a method with a name and
// descriptor.
func (c *Class) HasMethod(name, desc string) bool {
	for _, m := range c.methods {
		if m.nameStr == name && m.descriptor == desc {
			return true
		}
	}
	return false
}

// NumMethods returns the number of methods the class has so far.
func (c *Class) NumMethods() int { return len(c.methods) }

// Throws gives the method added last an Exceptions attribute: the
// checked exceptions it declares, by internal name.
func (c *Class) Throws(classes ...string) {
	m := c.methods[len(c.methods)-1]
	for _, e := range classes {
		m.exceptions = append(m.exceptions, c.Class(e))
	}
	m.excNames = append(m.excNames, classes...)
}

// MemberRef is a field or method of a class being built, to give attributes
// once it is added: annotations, which codegen writes after the code,
// which may add other methods.
type MemberRef struct{ m *member }

// LastMethod returns the method added last.
func (c *Class) LastMethod() MemberRef { return MemberRef{c.methods[len(c.methods)-1]} }

// LastField returns the field added last.
func (c *Class) LastField() MemberRef { return MemberRef{c.fields[len(c.fields)-1]} }

// Annotate adds an annotation to the class: a RuntimeVisibleAnnotations
// one if visible, else a RuntimeInvisibleAnnotations one.
func (c *Class) Annotate(a Annotation, visible bool) { c.anns.add(a, visible) }

// Annotate adds an annotation to the member.
func (m MemberRef) Annotate(a Annotation, visible bool) { m.m.anns.add(a, visible) }

// AnnotateParam adds an annotation to the method's parameter i, counted
// in its descriptor.
func (m MemberRef) AnnotateParam(i int, a Annotation, visible bool) {
	for len(m.m.params) <= i {
		m.m.params = append(m.m.params, annotations{})
	}
	m.m.params[i].add(a, visible)
}

// SyntheticParams marks the method's first n parameters as synthetic,
// as an inner class constructor's outer instance or an enum
// constructor's name and ordinal: as with kotlinc and javac, its
// parameter annotations attributes leave them out.
func (m MemberRef) SyntheticParams(n int) { m.m.synthetic = n }

// SetDefault gives an annotation class's method its default value.
func (m MemberRef) SetDefault(v ElementValue) { m.m.deflt = &v }

// Deprecate gives the member the Deprecated attribute.
// AddAccess adds access flags to the member.
func (m MemberRef) AddAccess(flags uint16) { m.m.access |= flags }

// RemoveAccess clears access flags of the member.
func (m MemberRef) RemoveAccess(flags uint16) { m.m.access &^= flags }

func (m MemberRef) Deprecate() { m.m.deprecated = true }

// SetSignature gives the member a generic signature, its Signature
// attribute.
func (m MemberRef) SetSignature(sig string) { m.m.signature = sig }

// MethodSignature returns the generic signature of the class's method of
// a name and descriptor, if it has one.
func (c *Class) MethodSignature(name, desc string) string {
	for _, m := range c.methods {
		if m.nameStr == name && m.descriptor == desc {
			return m.signature
		}
	}
	return ""
}

// beginAttr appends the header of an attribute whose name and length
// endAttr fills in, and returns where it starts: an attribute is written
// straight into the class file's buffer, its name's constant added to the
// pool where the attribute's contents add their constants, before or
// after them, which fixes the pool's order.
func beginAttr(b []byte) ([]byte, int) { return append(b, 0, 0, 0, 0, 0, 0), len(b) }

// endAttr fills in the header of the attribute that starts at at and ends
// at the end of b.
func endAttr(b []byte, at int, name uint16) {
	binary.BigEndian.PutUint16(b[at:], name)
	binary.BigEndian.PutUint32(b[at+2:], uint32(len(b)-at-6))
}

// appendAnnotationAttrs appends the attributes of annotations as and
// returns how many it appended.
func (c *Class) appendAnnotationAttrs(b []byte, as annotations) ([]byte, int) {
	n := 0
	enc := func(name string, list []Annotation) {
		if len(list) == 0 {
			return
		}
		var at int
		b, at = beginAttr(b)
		b = u2(b, uint16(len(list)))
		for _, a := range list {
			b = c.annotation(b, a)
		}
		endAttr(b, at, c.Utf8(name))
		n++
	}
	enc("RuntimeVisibleAnnotations", as.visible)
	enc("RuntimeInvisibleAnnotations", as.invisible)
	b, k := c.appendTypeAnnotationAttrs(b, as)
	return b, n + k
}

// appendMemberAttrs appends the annotation attributes of a member and
// returns how many it appended.
func (c *Class) appendMemberAttrs(b []byte, m *member) ([]byte, int) {
	n := 0
	if m.deprecated {
		b = u4(u2(b, c.Utf8("Deprecated")), 0)
		n++
	}
	if m.signature != "" {
		name := c.Utf8("Signature")
		b = u2(u4(u2(b, name), 2), c.Utf8(m.signature))
		n++
	}
	m.anns.annotateTypes(cmp.Or(m.signature, m.descriptor))
	b, k := c.appendAnnotationAttrs(b, m.anns)
	n += k
	if len(m.params) > 0 {
		k := min(m.synthetic, len(m.params))
		np := len(paramTypes(m.descriptor)) - m.synthetic
		params := func(name string, visible bool) {
			any := false
			for _, p := range m.params[k:] {
				if visible && len(p.visible) > 0 || !visible && len(p.invisible) > 0 {
					any = true
				}
			}
			if !any {
				return
			}
			var at int
			b, at = beginAttr(b)
			b = append(b, byte(np))
			for i := m.synthetic; i < m.synthetic+np; i++ {
				var list []Annotation
				if i < len(m.params) {
					list = m.params[i].invisible
					if visible {
						list = m.params[i].visible
					}
				}
				b = u2(b, uint16(len(list)))
				for _, a := range list {
					b = c.annotation(b, a)
				}
			}
			endAttr(b, at, c.Utf8(name))
			n++
		}
		params("RuntimeVisibleParameterAnnotations", true)
		params("RuntimeInvisibleParameterAnnotations", false)
	}
	if c.ParamNames {
		var k int
		b, k = c.appendMethodParameters(b, m)
		n += k
	}
	if m.deflt != nil {
		name := c.Utf8("AnnotationDefault")
		var at int
		b, at = beginAttr(b)
		b = c.elementValue(b, *m.deflt)
		endAttr(b, at, name)
		n++
	}
	return b, n
}

// bodies are buffers for the part of class files after the constant pool,
// which Bytes writes before it knows the pool's size.
var bodies sync.Pool

// Written reports whether Bytes has serialized the class.
func (c *Class) Written() bool { return c.written }

// Bytes serializes the class.
func (c *Class) Bytes() []byte {
	c.written = true
	this, super := c.Class(c.Name), c.Class(c.Super)
	ifaces := make([]uint16, len(c.Interfaces))
	for i, name := range c.Interfaces {
		ifaces[i] = c.Class(name)
	}
	// The members and attributes add constants, so they are written to a
	// buffer of their own, in the order they add them, and copied after the
	// pool.
	bp, _ := bodies.Get().(*[]byte)
	if bp == nil {
		bp = new([]byte)
	}
	defer bodies.Put(bp)
	b := (*bp)[:0]
	b = u2(b, uint16(len(c.fields)))
	for _, f := range c.fields {
		b = u2(u2(u2(b, f.access), f.name), f.desc)
		countAt, n := len(b), 0
		b = append(b, 0, 0)
		if f.constant != 0 {
			b = u2(u4(u2(b, c.Utf8("ConstantValue")), 2), f.constant)
			n++
		}
		var k int
		b, k = c.appendMemberAttrs(b, f)
		binary.BigEndian.PutUint16(b[countAt:], uint16(n+k))
	}
	b = u2(b, uint16(len(c.methods)))
	for _, m := range c.methods {
		b = u2(u2(u2(b, m.access), m.name), m.desc)
		countAt, n := len(b), 0
		b = append(b, 0, 0)
		if m.code != nil {
			name := c.Utf8("Code")
			var at int
			b, at = beginAttr(b)
			b = c.appendCode(b, m)
			endAttr(b, at, name)
			n++
		}
		if len(m.exceptions) > 0 {
			var at int
			b, at = beginAttr(b)
			b = u2(b, uint16(len(m.exceptions)))
			for _, e := range m.exceptions {
				b = u2(b, e)
			}
			endAttr(b, at, c.Utf8("Exceptions"))
			n++
		}
		var k int
		b, k = c.appendMemberAttrs(b, m)
		binary.BigEndian.PutUint16(b[countAt:], uint16(n+k))
	}
	classAt, n := len(b), 0
	b = append(b, 0, 0)
	if c.SourceFile != "" {
		name := c.Utf8("SourceFile")
		b = u2(u4(u2(b, name), 2), c.Utf8(c.SourceFile))
		n++
	}
	anns := c.anns
	if c.SMAP.Inlined() {
		smap := c.SMAP.String()
		b = append(u2(b, c.Utf8("SourceDebugExtension")), byte(len(smap)>>24), byte(len(smap)>>16), byte(len(smap)>>8), byte(len(smap)))
		b = append(b, smap...)
		n++
		var chunks []ElementValue
		for _, ch := range smapChunks(smap) {
			chunks = append(chunks, ElementValue{Tag: 's', Const: ch})
		}
		anns.invisible = append(slices.Clip(anns.invisible), Annotation{Type: "Lkotlin/jvm/internal/SourceDebugExtension;",
			Values: []ElementPair{{Name: "value", Value: ElementValue{Tag: '[', Elems: chunks}}}})
	}
	// The InnerClasses attribute's place: it is encoded last, as it lists
	// the nested classes the other attributes' constants name.
	innerAt := len(b)
	if c.Signature != "" {
		name := c.Utf8("Signature")
		b = u2(u4(u2(b, name), 2), c.Utf8(c.Signature))
		n++
	}
	if e := c.Enclosing; e != nil {
		var m uint16
		if e.Name != "" {
			m = c.NameAndType(e.Name, e.Desc)
		}
		name := c.Utf8("EnclosingMethod")
		b = u2(u2(u4(u2(b, name), 4), c.Class(e.Class)), m)
		n++
	}
	anns.annotateTypes(c.signature())
	b, k := c.appendAnnotationAttrs(b, anns)
	n += k
	if len(c.Permitted) > 0 {
		var at int
		b, at = beginAttr(b)
		b = u2(b, uint16(len(c.Permitted)))
		for _, name := range c.Permitted {
			b = u2(b, c.Class(name))
		}
		endAttr(b, at, c.Utf8("PermittedSubclasses"))
		n++
	}
	if len(c.components) > 0 {
		var at int
		b, at = beginAttr(b)
		b = u2(b, uint16(len(c.components)))
		for _, m := range c.components {
			b = u2(u2(b, m.name), m.desc)
			countAt := len(b)
			b = append(b, 0, 0)
			var k int
			b, k = c.appendMemberAttrs(b, m)
			binary.BigEndian.PutUint16(b[countAt:], uint16(k))
		}
		endAttr(b, at, c.Utf8("Record"))
		n++
	}
	if len(c.bootstrap) > 0 {
		// After the code, which adds bootstrap methods.
		var at int
		b, at = beginAttr(b)
		b = u2(b, uint16(len(c.bootstrap)))
		for _, m := range c.bootstrap {
			b = u2(b, m[0])
			b = u2(b, uint16(len(m)-1))
			for _, a := range m[1:] {
				b = u2(b, a)
			}
		}
		endAttr(b, at, c.Utf8("BootstrapMethods"))
		n++
	}
	// The InnerClasses attribute, after the others, moves to its place
	// when the parts are copied.
	end := len(b)
	b = c.appendInnerClasses(b)
	if len(b) > end {
		b, _ = beginAttr(b)
		endAttr(b, len(b)-6, c.Utf8("InnerClasses"))
		binary.BigEndian.PutUint32(b[len(b)-4:], uint32(len(b)-6-end))
		n++
	}
	binary.BigEndian.PutUint16(b[classAt:], uint16(n))
	*bp = b

	size := 10 + len(c.buf) + 8 + 2*len(ifaces) + len(b)
	out := make([]byte, 0, size)
	out = u4(out, 0xCAFEBABE)
	out = u2(out, 0)
	out = u2(out, majorVersion)
	out = u2(out, c.count)
	out = append(out, c.buf...)
	c.release(out[len(out)-len(c.buf):])
	out = u2(out, c.Access)
	out = u2(out, this)
	out = u2(out, super)
	out = u2(out, uint16(len(ifaces)))
	for _, i := range ifaces {
		out = u2(out, i)
	}
	out = append(out, b[:innerAt]...)
	if len(b) > end {
		out = append(out, b[len(b)-6:]...) // the InnerClasses header
		out = append(out, b[end:len(b)-6]...)
	}
	out = append(out, b[innerAt:end]...)
	return out
}

// appendInnerClasses appends the InnerClasses attribute's contents, or
// nothing if it has no entries: InnerClasses, then the nested classes the
// constants name that Nested knows, in the order of their names, which
// puts a class after the classes it is nested in.
func (c *Class) appendInnerClasses(b []byte) []byte {
	// A class is listed once, which the JVM requires: the code generator
	// may add it from both the class and its outer class.
	var entries []InnerClassEntry
	seen := map[string]bool{}
	for _, e := range c.InnerClasses {
		if !seen[e.Inner] {
			seen[e.Inner] = true
			entries = append(entries, e)
		}
	}
	if c.Nested != nil {
		var named []InnerClassEntry
		var add func(name string)
		add = func(name string) {
			if seen[name] || strings.IndexByte(name, '$') <= 0 {
				return
			}
			seen[name] = true
			e, ok := c.Nested(name)
			if !ok {
				return
			}
			named = append(named, e)
			if e.Outer != "" {
				add(e.Outer)
			}
		}
		// In any order: the names reached don't depend on it, and they
		// are sorted below.
		for i := range c.utf8 {
			u := &c.utf8[i]
			if !u.nests {
				continue
			}
			if u.class != 0 && !strings.HasPrefix(u.s, "[") {
				add(u.s)
			}
			descriptorNames(u.s, add)
		}
		slices.SortFunc(named, func(a, b InnerClassEntry) int { return strings.Compare(a.Inner, b.Inner) })
		entries = append(entries, named...)
	}
	if len(entries) == 0 {
		return b
	}
	b = u2(b, uint16(len(entries)))
	for _, e := range entries {
		var outer, simple uint16
		if e.Outer != "" {
			outer = c.Class(e.Outer)
		}
		if e.Simple != "" {
			simple = c.Utf8(e.Simple)
		}
		b = u2(u2(u2(u2(b, c.Class(e.Inner)), outer), simple), e.Access)
	}
	return b
}

// descriptorNames calls add with the class names of s read as a
// descriptor or a generic signature: Lp/A$B; and, in Lp/A<TT;>.B;, also
// p/A$B. Another string gives names no class has.
func descriptorNames(s string, add func(string)) {
	var open []string // the classes whose type arguments s is in
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 'L':
			j := i + 1
			for j < len(s) && s[j] != ';' && s[j] != '<' && s[j] != '.' {
				j++
			}
			add(s[i+1 : j])
			if j < len(s) && s[j] == '<' {
				open = append(open, s[i+1:j])
			}
			i = j
		case '>':
			if len(open) == 0 {
				continue
			}
			name := open[len(open)-1]
			open = open[:len(open)-1]
			for i+1 < len(s) && s[i+1] == '.' {
				j := i + 2
				for j < len(s) && s[j] != ';' && s[j] != '<' && s[j] != '.' {
					j++
				}
				name += "$" + s[i+2:j]
				add(name)
				if j < len(s) && s[j] == '<' {
					open = append(open, name)
					i = j
					break
				}
				i = j - 1
			}
		}
	}
}

// appendCode finishes a method's code and appends its Code attribute's
// contents, with its frames and debug information.
func (c *Class) appendCode(b []byte, m *member) []byte {
	code := m.code
	if err := code.finish(); err != nil {
		panic(err)
	}
	if c.Line > 0 && len(code.lines) == 0 && len(code.buf) > 0 && m.access&(AccSynthetic|AccBridge) == 0 {
		code.lines = []lineEntry{{0, c.Line}}
	}
	b = u2(b, uint16(code.max))
	b = u2(b, uint16(code.maxLocals))
	b = u4(b, uint32(len(code.buf)))
	b = append(b, code.buf...)
	b = u2(b, uint16(len(code.handlers)))
	for _, h := range code.handlers {
		b = u2(u2(u2(u2(b, uint16(h.start)), uint16(h.end)), uint16(h.handler.pos)), h.catchType)
	}
	countAt, n := len(b), 0
	b = append(b, 0, 0)
	// The attributes' constants are added in this order: the frames',
	// StackMapTable, the local variables', LineNumberTable,
	// LocalVariableTable.
	b, at := beginAttr(b)
	b = append(b, 0, 0)
	b = code.appendFrames(b)
	if code.frames > 0 {
		binary.BigEndian.PutUint16(b[at+6:], uint16(code.frames))
		endAttr(b, at, c.Utf8("StackMapTable"))
		n++
	} else {
		b = b[:at]
	}
	linesAt, varsAt := -1, -1
	if nlines := code.numLines(); nlines > 0 {
		b, linesAt = beginAttr(b)
		b = code.appendLines(u2(b, uint16(nlines)))
	}
	b, varsAt = beginAttr(b)
	b = append(b, 0, 0)
	b, nvars := code.appendVars(b)
	if nvars > 0 {
		binary.BigEndian.PutUint16(b[varsAt+6:], uint16(nvars))
	} else {
		b, varsAt = b[:varsAt], -1
	}
	if linesAt >= 0 {
		// Its length is up to the variables'.
		binary.BigEndian.PutUint16(b[linesAt:], c.Utf8("LineNumberTable"))
		end := len(b)
		if varsAt >= 0 {
			end = varsAt
		}
		binary.BigEndian.PutUint32(b[linesAt+2:], uint32(end-linesAt-6))
		n++
	}
	if varsAt >= 0 {
		endAttr(b, varsAt, c.Utf8("LocalVariableTable"))
		n++
	}
	binary.BigEndian.PutUint16(b[countAt:], uint16(n))
	return b
}

// Package classfile writes JVM class files (version 52, Java 8, with
// StackMapTable frames, which SetMajor raises for a higher JVM target)
// and reads the parts of them the compiler needs.
package classfile

import (
	"encoding/binary"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unicode/utf8"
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
	if err != nil || n < 9 || n > 25 || strconv.Itoa(n) != target {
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
	count uint16            // next free index
	utf8  map[string]uint16 // most entries need only a string key
	// The Class and String constants of each Utf8 constant, by its index,
	// or 0.
	classOf, stringOf []uint16
	nat               map[uint32]uint16  // NameAndType: name<<16 | desc
	refs              map[uint64]uint16  // Fieldref, Methodref, InterfaceMethodref: tag<<32 | class<<16 | nat
	index             map[poolKey]uint16 // the other constants
	bootstrap         [][]uint16         // each a method handle and its arguments
	bsmIndex          map[string]uint16
}

// poolHint is the number of Utf8 constants of the last class written, the
// size its successor's maps start at, so that they rarely grow.
var poolHint atomic.Int32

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
		r, w := utf8.DecodeRuneInString(s[i:])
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
	for i, r := range s {
		l := runeLen(r)
		if n+l > MaxStringConstant {
			parts = append(parts, s[start:i])
			start, n = i, 0
		}
		n += l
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
	for _, r := range s {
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

func (p *Pool) Utf8(s string) uint16 {
	if i, ok := p.utf8[s]; ok {
		return i
	}
	// Encode directly into the destination pool, avoiding a temporary
	// byte slice for every newly encountered string.
	start := len(p.buf)
	p.buf = append(p.buf, tagUtf8, 0, 0)
	p.buf = appendModifiedUTF8(p.buf, s)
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
	if p.utf8 == nil {
		p.utf8 = make(map[string]uint16, max(16, poolHint.Load()))
	}
	i := p.count
	p.count++
	p.utf8[s] = i
	p.buf[start+1], p.buf[start+2] = byte(size>>8), byte(size)
	return i
}

// of returns the constant that of holds for Utf8 constant u, or 0.
func of(of []uint16, u uint16) uint16 {
	if int(u) < len(of) {
		return of[u]
	}
	return 0
}

// setOf records i as the constant of Utf8 constant u in *of.
func setOf(of *[]uint16, u, i uint16) {
	if int(u) >= len(*of) {
		*of = append(*of, make([]uint16, int(u)+1-len(*of)+len(*of)/2)...)
	}
	(*of)[u] = i
}

func (p *Pool) Class(name string) uint16 {
	n := p.Utf8(name)
	if i := of(p.classOf, n); i != 0 {
		return i
	}
	i := p.reserve(1)
	p.buf = append(p.buf, tagClass, byte(n>>8), byte(n))
	setOf(&p.classOf, n, i)
	return i
}

func (p *Pool) String(s string) uint16 {
	n := p.Utf8(s)
	if i := of(p.stringOf, n); i != 0 {
		return i
	}
	i := p.reserve(1)
	p.buf = append(p.buf, tagString, byte(n>>8), byte(n))
	setOf(&p.stringOf, n, i)
	return i
}

func (p *Pool) Int(v int32) uint16 {
	return p.add(poolKey{tag: tagInteger, n: uint64(uint32(v))}, u4([]byte{tagInteger}, uint32(v)), 1)
}

func (p *Pool) Float(v float32) uint16 {
	bits := math.Float32bits(v)
	return p.add(poolKey{tag: tagFloat, n: uint64(bits)}, u4([]byte{tagFloat}, bits), 1)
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
	k := uint32(n)<<16 | uint32(d)
	if i, ok := p.nat[k]; ok {
		return i
	}
	if p.nat == nil {
		p.nat = make(map[uint32]uint16, max(8, poolHint.Load()/4))
	}
	i := p.reserve(1)
	p.buf = append(p.buf, tagNameAndType, byte(n>>8), byte(n), byte(d>>8), byte(d))
	p.nat[k] = i
	return i
}

// ref returns the Fieldref, Methodref or InterfaceMethodref constant of
// tag for a member.
func (p *Pool) ref(tag byte, owner, name, desc string) uint16 {
	c, nt := p.Class(owner), p.NameAndType(name, desc)
	k := uint64(tag)<<32 | uint64(c)<<16 | uint64(nt)
	if i, ok := p.refs[k]; ok {
		return i
	}
	if p.refs == nil {
		p.refs = make(map[uint64]uint16, max(8, poolHint.Load()/4))
	}
	i := p.reserve(1)
	p.buf = append(p.buf, tag, byte(c>>8), byte(c), byte(nt>>8), byte(nt))
	p.refs[k] = i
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
	deflt              *ElementValue // an annotation method's AnnotationDefault
	deprecated         bool          // the Deprecated attribute
	signature          string        // the Signature attribute, if any
}

// annotations are the annotations of a class, member or parameter: those
// visible to reflection and those that aren't.
type annotations struct{ visible, invisible []Annotation }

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
	return b, n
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

// Bytes serializes the class.
func (c *Class) Bytes() []byte {
	defer func() { poolHint.Store(int32(len(c.utf8))) }()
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
	b, k := c.appendAnnotationAttrs(b, c.anns)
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
		strs := make([]string, 0, len(c.utf8))
		for s := range c.utf8 {
			strs = append(strs, s)
		}
		slices.Sort(strs)
		for _, s := range strs {
			if of(c.classOf, c.utf8[s]) != 0 && !strings.HasPrefix(s, "[") {
				add(s)
			}
			descriptorNames(s, add)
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

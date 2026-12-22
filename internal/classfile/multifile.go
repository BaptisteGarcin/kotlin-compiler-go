package classfile

import (
	"encoding/binary"
	"math"
	"strings"
)

// AddDelegates adds to c, the facade of a multi-file class, a method for
// each static method of part, one of its parts, that isn't private, as
// kotlinc writes them: with the method's name, descriptor, flags,
// annotations, checked exceptions and parameter names, calling it. The
// synthetic accessors of private members, access$x, and the holders of
// properties' annotations, x$annotations, aren't delegated.
// The part's constants that aren't private, its const vals, are fields
// of the facade too.
func (c *Class) AddDelegates(part *Class) error {
	for _, f := range part.fields {
		if f.constant == 0 || f.access&AccPrivate != 0 {
			continue
		}
		c.AddConstField(f.access, f.nameStr, f.descriptor, c.Pool.copyConst(&part.Pool, f.constant))
		d := c.fields[len(c.fields)-1]
		d.anns = f.anns
		d.deprecated = f.deprecated
	}
	for _, m := range part.methods {
		if m.access&AccStatic == 0 || m.access&AccPrivate != 0 || m.code == nil ||
			m.nameStr == "<clinit>" || strings.HasPrefix(m.nameStr, "access$") || strings.HasSuffix(m.nameStr, "$annotations") {
			continue
		}
		code := c.NewMethod(m.access, m.nameStr, m.descriptor)
		d := c.methods[len(c.methods)-1]
		d.anns = m.anns
		d.params = m.params
		d.paramNames = m.paramNames
		d.deprecated = m.deprecated
		if len(m.excNames) > 0 {
			c.Throws(m.excNames...)
		}
		code.Line(1)
		for _, pd := range DescParams(m.descriptor) {
			slot := code.AllocLocal(pd)
			code.Local(KindOf(pd).Load, slot)
			code.NameLocal(slot, m.code.paramName(slot))
		}
		code.Invoke(INVOKESTATIC, part.Name, m.nameStr, m.descriptor)
		code.Op(KindOf(RetDesc(m.descriptor)).Return)
		if err := code.Err(); err != nil {
			return err
		}
	}
	return nil
}

// paramName returns the name of the local in slot where the code starts:
// a parameter's.
func (c *Code) paramName(slot int) string {
	for _, v := range c.vars {
		if v.slot == slot && v.start == 0 {
			return v.name
		}
	}
	return ""
}

// copyConst adds to p constant i of pool from, a ConstantValue: a
// number or a string. It reads it from the pool's bytes, which are all
// that a pool has of its constants once it is written.
func (p *Pool) copyConst(from *Pool, i uint16) uint16 {
	b := from.constAt(i)
	switch b[0] {
	case tagInteger:
		return p.Int(int32(binary.BigEndian.Uint32(b[1:])))
	case tagFloat:
		return p.Float(math.Float32frombits(binary.BigEndian.Uint32(b[1:])))
	case tagLong:
		return p.Long(int64(binary.BigEndian.Uint64(b[1:])))
	case tagDouble:
		return p.Double(math.Float64frombits(binary.BigEndian.Uint64(b[1:])))
	case tagString:
		u := from.constAt(binary.BigEndian.Uint16(b[1:]))
		return p.String(decodeModifiedUTF8(u[3 : 3+binary.BigEndian.Uint16(u[1:])]))
	}
	panic("classfile: no constant to copy")
}

// constAt returns the pool's bytes from constant i on.
func (p *Pool) constAt(i uint16) []byte {
	b := p.buf
	for n := uint16(1); n < i && len(b) > 0; {
		slots, size := uint16(1), 4
		switch b[0] {
		case tagUtf8:
			size = 2 + int(binary.BigEndian.Uint16(b[1:]))
		case tagClass, tagString, tagMethodType:
			size = 2
		case tagMethodHandle:
			size = 3
		case tagLong, tagDouble:
			slots, size = 2, 8
		}
		n += slots
		b = b[1+size:]
	}
	if len(b) == 0 {
		panic("classfile: no constant to copy")
	}
	return b
}

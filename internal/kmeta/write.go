package kmeta

import (
	"encoding/binary"
	"slices"
	"sort"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// ModulePart is a class with a package's top-level declarations: a file
// facade, or a part of a multi-file class, whose facade's simple name is
// Facade.
type ModulePart struct {
	Name   string // simple name
	Facade string
}

// WriteModule encodes a .kotlin_module file that lists the file facades
// and multi-file class parts of a module's packages, by package name
// (dotted), as kotlinc writes it: its metadata version, flags, and a
// PackageParts message for each package, which lists the parts first,
// each with the index of its facade's name (+1). optional are the
// module's annotation classes marked @OptionalExpectation that have no
// actual class, which other modules' common code may still use: kotlinc
// writes their metadata there (optional_annotation_class), the names they
// refer to in the module's string and qualified name tables. lang is the
// language version.
func WriteModule(facades map[string][]ModulePart, optional []*Class, lang langfeat.Version) []byte {
	var out []byte
	out = binary.BigEndian.AppendUint32(out, uint32(len(lang.Metadata())))
	for _, v := range lang.Metadata() {
		out = binary.BigEndian.AppendUint32(out, uint32(v))
	}
	out = binary.BigEndian.AppendUint32(out, 0) // no flags
	pkgs := make([]string, 0, len(facades))
	for p := range facades {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	for _, p := range pkgs {
		parts := append([]ModulePart(nil), facades[p]...)
		sort.Slice(parts, func(i, j int) bool {
			if (parts[i].Facade != "") != (parts[j].Facade != "") {
				return parts[i].Facade != ""
			}
			return parts[i].Name < parts[j].Name
		})
		part := field(nil, 1, []byte(p))
		var ids []byte
		var names []string
		for _, n := range parts {
			part = field(part, 2, []byte(n.Name))
			if n.Facade == "" {
				continue
			}
			k := slices.Index(names, n.Facade)
			if k < 0 {
				k = len(names)
				names = append(names, n.Facade)
			}
			ids = binary.AppendUvarint(ids, uint64(k+1))
		}
		if ids != nil {
			part = field(part, 3, ids)
		}
		for _, n := range names {
			part = field(part, 4, []byte(n))
		}
		out = field(out, 1, part)
	}
	// The string table and qualified name table, empty without optional
	// annotation classes, as kotlinc writes them.
	w := &writer{st: newStringTable(), lang: lang}
	w.st.qualified, w.st.qindex = true, map[[2]int]int{}
	var classes [][]byte
	for _, c := range optional {
		classes = append(classes, w.class(c))
	}
	strs, qnames := w.st.tables()
	out = field(out, 4, strs)
	out = field(out, 5, qnames)
	for _, c := range classes {
		out = field(out, 16, c)
	}
	return out
}

// field appends a length-delimited protobuf field.
func field(b []byte, num int, data []byte) []byte {
	b = binary.AppendUvarint(b, uint64(num)<<3|2)
	b = binary.AppendUvarint(b, uint64(len(data)))
	return append(b, data...)
}

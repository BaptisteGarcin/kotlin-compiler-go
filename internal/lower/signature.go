package lower

import (
	"hash/fnv"
	"strconv"

	"github.com/barteo/kotlin-compiler-go/psi"
)

// SignatureHash returns a hash of what s declares: its tokens but for
// whitespace, comments and the block bodies SkippedBody names, of
// functions, accessors, initializers and secondary constructors, which
// the checks of the other files don't read. A block body doesn't make a
// declaration's type: a function with one and no written return type
// returns Unit. An inline function's body and a body that starts with a
// contract are hashed. Two parses with the same hash declare the same,
// so the other files of a module don't need checking again when only
// bodies change: analysis's incremental updates and the driver's
// compiles again (see driver.reuse) rely on it.
func SignatureHash(s *psi.Snapshot) uint64 {
	return hashNodes(s, 1, psi.NodeID(s.NodeCount()+1))
}

// DeclarationHash returns SignatureHash's hash of the subtree of n: two
// parses of a declaration with the same hash declare the same.
func DeclarationHash(n psi.NodeRef) uint64 {
	return hashNodes(n.ContainingFile(), n.ID(), n.SubtreeEnd())
}

// hashNodes hashes the nodes of s from id to end, a run of subtrees.
func hashNodes(s *psi.Snapshot, id, end psi.NodeID) uint64 {
	h := fnv.New64a()
	var buf []byte
	// depth is the nodes' depths below the first's parent, which, written
	// with each node, makes the tree's shape part of the hash.
	depth := make([]uint16, int(end-id)+1)
	first := id
	for id < end {
		n := s.Node(id)
		if p := n.Parent(); p.Valid() && p.ID() >= first {
			depth[id-first] = depth[p.ID()-first] + 1
		}
		d := uint64(depth[id-first])
		if SkippedBody(n) {
			buf = strconv.AppendUint(buf[:0], d, 10)
			buf = append(buf, "{}"...)
			h.Write(buf)
			id = n.SubtreeEnd()
			continue
		}
		switch {
		case n.IsTrivia():
		case n.IsLeaf():
			buf = strconv.AppendUint(buf[:0], d, 10)
			buf = append(buf, ' ')
			buf = strconv.AppendUint(buf, uint64(n.NumericKind()), 10)
			buf = append(buf, ':')
			buf = append(buf, n.Text()...)
			buf = append(buf, 0)
			h.Write(buf)
		default:
			buf = strconv.AppendUint(buf[:0], d, 10)
			buf = append(buf, ' ')
			buf = strconv.AppendUint(buf, uint64(n.NumericKind()), 10)
			buf = append(buf, '(')
			h.Write(buf)
		}
		id++
	}
	return h.Sum64()
}

package analysis

import (
	"slices"

	"github.com/barteo/kotlin-compiler-go/internal/lower"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// signatureHash returns a hash of what s declares: see
// lower.SignatureHash.
func signatureHash(s *psi.Snapshot) uint64 { return lower.SignatureHash(s) }

// declarationHash returns signatureHash's hash of the subtree of n: two
// parses of a declaration with the same hash declare the same.
func declarationHash(n psi.NodeRef) uint64 { return lower.DeclarationHash(n) }

// isSkippedBody reports whether n is a block body the hashes leave out:
// those lower.Signatures lowers empty, as a check of the other files
// doesn't read them.
func isSkippedBody(n psi.NodeRef) bool { return lower.SkippedBody(n) }

// signatureNodes returns the nodes signatureHash hashes, in order: the
// nodes but for trivia and the insides of block bodies, whose blocks it
// lists. Two parses with the same hash have as many, of the same kinds,
// and the i-th of one declares what the i-th of the other does: an
// incremental update maps what refers to the declarations of an edited
// file's last parse to its new one by them.
func signatureNodes(s *psi.Snapshot) []psi.NodeID {
	var ids []psi.NodeID
	for id, end := psi.NodeID(1), psi.NodeID(s.NodeCount()+1); id < end; {
		n := s.Node(id)
		if isSkippedBody(n) {
			ids = append(ids, id)
			id = n.SubtreeEnd()
			continue
		}
		if !n.IsTrivia() {
			ids = append(ids, id)
		}
		id++
	}
	return ids
}

// alignSignatureNodes returns the signatureNodes of old and cur that
// correspond, in order: those of the longest common prefix and suffix
// of the two lists, nodes of the same kinds and, for leaves, texts.
// What a declaration edit changed is between them, and corresponds to
// nothing. Two parses with the same signatureHash correspond whole.
func alignSignatureNodes(old, cur *psi.Snapshot) (oldIDs, curIDs []psi.NodeID) {
	a, b := signatureNodes(old), signatureNodes(cur)
	same := func(i, j int) bool {
		x, y := old.Node(a[i]), cur.Node(b[j])
		if x.NumericKind() != y.NumericKind() {
			return false
		}
		return !x.IsLeaf() || x.Text() == y.Text()
	}
	p := 0
	for p < len(a) && p < len(b) && same(p, p) {
		p++
	}
	q := 0
	for q < len(a)-p && q < len(b)-p && same(len(a)-1-q, len(b)-1-q) {
		q++
	}
	oldIDs = append(slices.Clip(a[:p]), a[len(a)-q:]...)
	curIDs = append(slices.Clip(b[:p]), b[len(b)-q:]...)
	return oldIDs, curIDs
}

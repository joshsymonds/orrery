package fleetagent

import (
	"strconv"
	"strings"
)

// ackedIDs is the exact set of the Work ids whose Result the controller has stored. A copy of such a Work is answered as already
// settled and carried out by nothing, since the controller settled the Work, and a cancel of it needs nothing carried out.
// Membership is all that is kept: no Result, payload or record of the Work. An id that is a canonical decimal, with or
// without the h of a host-work id, takes
// one bit in a sparse bitmap, so sequential ids cost 1 bit each. Any other id is kept as its exact text. Canonical means the
// digits are exactly those strconv writes for the number, so 01 is not 1, and no two ids share a bit.
type ackedIDs struct {
	plain  sparseBits          // canonical decimal ids, such as 7
	hosted sparseBits          // canonical decimal ids that follow an h, such as h7
	other  map[string]struct{} // every other id, by its exact text
}

// sparseBits is a set of uint64 numbers with one bit each. Word w holds the bits of the numbers from 64w to 64w+63, and only
// the words that hold a member are kept. So a set of far-apart numbers costs no more than its members.
type sparseBits map[uint64]uint64

// wordBits is the number of ids that one word of a sparseBits holds.
const wordBits = 64

// newAckedIDs returns an empty ackedIDs.
func newAckedIDs() *ackedIDs {
	return &ackedIDs{plain: sparseBits{}, hosted: sparseBits{}, other: map[string]struct{}{}}
}

// set adds n to the set.
func (b sparseBits) set(n uint64) {
	b[n/wordBits] |= 1 << (n % wordBits)
}

// get reports whether n is in the set.
func (b sparseBits) get(n uint64) bool {
	return b[n/wordBits]&(1<<(n%wordBits)) != 0
}

// bitsFor returns the bitmap that holds id and the number it stands for, and whether id is a canonical decimal, with or
// without its h. An id that is not one returns false, and is kept by its text.
func (a *ackedIDs) bitsFor(id string) (sparseBits, uint64, bool) {
	digits, hosted := strings.CutPrefix(id, "h")
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil || strconv.FormatUint(n, 10) != digits {
		return nil, 0, false
	}
	if hosted {
		return a.hosted, n, true
	}
	return a.plain, n, true
}

// add adds id to the set.
func (a *ackedIDs) add(id string) {
	if bits, n, ok := a.bitsFor(id); ok {
		bits.set(n)
		return
	}
	a.other[id] = struct{}{}
}

// has reports whether id is in the set. Only the exact id is: h01 is not in it when h1 is.
func (a *ackedIDs) has(id string) bool {
	if bits, n, ok := a.bitsFor(id); ok {
		return bits.get(n)
	}
	_, ok := a.other[id]
	return ok
}

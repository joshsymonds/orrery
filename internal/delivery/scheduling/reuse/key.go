package reuse

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// keyFormat versions the equivalence key. Change it whenever a field is added or its meaning changes, so that no
	// result recorded under the earlier meaning can match.
	keyFormat         = "orrery-reuse/1"
	fingerprintFormat = "orrery-reuse-claim/1"
	digestPrefix      = "sha256:"
	// maxName bounds an identity, so records stay small.
	maxName = 1024
)

// encoder hashes a sequence of values. Every value carries its length, so no two sequences encode alike.
type encoder struct{ sum hash.Hash }

func newEncoder(format string) encoder {
	e := encoder{sum: sha256.New()}
	e.text(format)
	return e
}

// A hash never fails to write.
func (e encoder) number(n int64) {
	_, _ = e.sum.Write(binary.BigEndian.AppendUint64(nil, uint64(n))) //nolint:gosec // it keeps every bit
}

func (e encoder) text(values ...string) {
	for _, v := range values {
		e.number(int64(len(v)))
		_, _ = e.sum.Write([]byte(v))
	}
}

func (e encoder) flag(b bool) {
	if b {
		e.number(1)
		return
	}
	e.number(0)
}

func (e encoder) mapping(m map[string]string) {
	e.flag(m == nil)
	e.number(int64(len(m)))
	for _, name := range slices.Sorted(maps.Keys(m)) {
		e.text(name, m[name])
	}
}

func (e encoder) inputs(in *Inputs) {
	e.text(in.Repository, in.Revision, in.Tree, in.Edits, in.Directory, in.Closure, in.Platform, in.Isolation)
	e.number(int64(len(in.Command)))
	e.text(in.Command...)
	e.mapping(in.Bindings)
	e.mapping(in.External)
	e.number(int64(in.Limits.Timeout))
	e.number(in.Limits.MilliCPU)
	e.number(in.Limits.MemoryBytes)
	e.number(in.Limits.OutputBytes)
	e.flag(in.Outputs == nil)
	e.number(int64(len(in.Outputs)))
	for _, o := range sortedOutputs(in.Outputs) {
		e.text(o.Path)
		e.flag(o.Optional)
	}
	e.number(int64(len(in.Unknown)))
	e.text(in.Unknown...)
}

func (e encoder) digest() string { return digestPrefix + hex.EncodeToString(e.sum.Sum(nil)) }

func sortedOutputs(outputs []Output) []Output {
	return slices.SortedFunc(slices.Values(outputs), func(a, b Output) int { return cmp.Compare(a.Path, b.Path) })
}

// equivalence is the key under which results may be shared.
func equivalence(boundary, version string, in *Inputs) string {
	e := newEncoder(keyFormat)
	e.text(boundary, version)
	e.inputs(in)
	return e.digest()
}

// fingerprint identifies the whole content of a claim, so a consumer ID cannot be reused for another.
func fingerprint(r *Request) string {
	e := newEncoder(fingerprintFormat)
	e.text(r.Principal)
	e.number(int64(r.Mode))
	e.number(int64(r.Class))
	e.number(int64(r.MaxAge))
	e.inputs(&r.Inputs)
	return e.digest()
}

func isHex(text string, lengths ...int) bool {
	if !slices.Contains(lengths, len(text)) {
		return false
	}
	return strings.Trim(text, "0123456789abcdef") == ""
}

func isObject(id string) bool {
	return isHex(id, hex.EncodedLen(20), hex.EncodedLen(sha256.Size)) //nolint:mnd // the sizes of SHA-1 and SHA-256
}

func isDigest(text string) bool {
	sum, found := strings.CutPrefix(text, digestPrefix)
	return found && isHex(sum, hex.EncodedLen(sha256.Size))
}

// unidentified says which input is missing or could change without notice. It is empty when all are pinned.
func unidentified(in *Inputs) string {
	for _, c := range []struct {
		name string
		ok   bool
	}{
		{"repository", in.Repository != ""},
		{"revision", isObject(in.Revision)},
		{"tree", isObject(in.Tree)},
		{"edits", in.Edits == NoEdits || isDigest(in.Edits)},
		{"directory", localPath(in.Directory)},
		{"command", len(in.Command) > 0},
		{"closure", isDigest(in.Closure)},
		{"platform", in.Platform != ""},
		{"bindings", in.Bindings != nil && every(in.Bindings, func(version string) bool { return version != "" })},
		{"external inputs", in.External != nil && every(in.External, isDigest)},
		{"isolation", in.Isolation != ""},
		{"limits", in.Limits.Timeout > 0 && in.Limits.MilliCPU > 0 && in.Limits.MemoryBytes > 0 &&
			in.Limits.OutputBytes > 0},
		{"outputs", in.Outputs != nil},
	} {
		if !c.ok {
			return "its " + c.name + " could not be identified"
		}
	}
	if len(in.Unknown) > 0 {
		return "it depends on something that could not be pinned"
	}
	return ""
}

func every(m map[string]string, ok func(string) bool) bool {
	for name, value := range m {
		if name == "" || !ok(value) {
			return false
		}
	}
	return true
}

// ineligible says why a claim must be private before the project policy is asked.
func ineligible(r *Request) string {
	switch {
	case r.Mode != Share:
		return "a fresh execution was requested"
	case r.Class != Deterministic:
		return "it is not declared deterministic"
	default:
		return unidentified(&r.Inputs)
	}
}

func (g Grant) refusal() string {
	if !g.Approved {
		return "project policy does not approve sharing it"
	}
	if !named(g.Boundary) || !named(g.Version) {
		return "project policy names no trust boundary and version"
	}
	return ""
}

// localPath reports a clean, slash-separated path that stays below its root, or the root itself.
func localPath(p string) bool {
	return p != "" && p == path.Clean(p) && !path.IsAbs(p) && p != ".." && !strings.HasPrefix(p, "../") &&
		utf8.ValidString(p) && !strings.ContainsRune(p, 0)
}

// named reports a usable identity. Records are JSON, which would silently alter invalid text.
func named(name string) bool { return name != "" && len(name) <= maxName && utf8.ValidString(name) }

func checkRequest(r *Request) error {
	if !named(r.Consumer) || !named(r.Principal) || !named(r.Attempt) {
		return fmt.Errorf("%w: name a consumer, principal and attempt", ErrInvalid)
	}
	if r.MaxAge < 0 {
		return fmt.Errorf("%w: negative maximum age", ErrInvalid)
	}
	seen := make(map[string]bool, len(r.Inputs.Outputs))
	for _, o := range r.Inputs.Outputs {
		if !localPath(o.Path) || o.Path == "." || seen[o.Path] {
			return fmt.Errorf("%w: output %q is not a distinct relative path", ErrInvalid, o.Path)
		}
		seen[o.Path] = true
	}
	for _, o := range r.Inputs.Outputs {
		for dir := path.Dir(o.Path); dir != "."; dir = path.Dir(dir) {
			if seen[dir] {
				return fmt.Errorf("%w: output %q is inside output %q", ErrInvalid, o.Path, dir)
			}
		}
	}
	return nil
}

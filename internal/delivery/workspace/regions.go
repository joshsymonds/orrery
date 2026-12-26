package workspace

import (
	"context"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

type interval struct{ lo, hi int }
type document struct {
	ref          *v1.SourceRange
	body         string
	changed      []interval
	declarations []interval
	units        []*unit
}
type snapshot map[string]*document
type reviewIndex struct {
	plan   *v1.ReviewPlan
	target int
	units  []*unit
	links  []dependency
	gaps   map[string]bool
}

func (x *reviewIndex) gap(msg string) {
	if x.gaps[msg] {
		return
	}
	x.gaps[msg] = true
	x.plan.Gaps += "; " + msg
}

// Plan resolves the two retained trees. Only changed regions own primary space.
func Plan(
	ctx context.Context,
	repo, base, head string,
	target, overlap int,
	accepted ...string,
) (*v1.ReviewPlan, error) {
	return PlanAssembly(ctx, repo, base, base, head, target, overlap, accepted...)
}

// PlanAssembly retains changes against the comparison tree even when the
// result matches an imported tree, if both sides changed the agreed file.
func PlanAssembly(
	ctx context.Context,
	repo, agreed, base, head string,
	target, overlap int,
	accepted ...string,
) (*v1.ReviewPlan, error) {
	if target <= 0 || overlap < 0 || overlap > 20 {
		return nil, fmt.Errorf("invalid group budget")
	}
	b, err := tree(ctx, repo, base)
	if err != nil {
		return nil, err
	}
	h, err := tree(ctx, repo, head)
	if err != nil {
		return nil, err
	}
	original := maps.Clone(b)
	var guard map[string]treeEntry
	if len(accepted) != 0 && agreed != base {
		guard, err = tree(ctx, repo, agreed)
		if err != nil {
			return nil, err
		}
	}
	if failure := excludeAccepted(ctx, repo, b, h, guard, accepted); failure != nil {
		return nil, failure
	}
	x := &reviewIndex{
		target: target,
		gaps:   map[string]bool{},
		plan: &v1.ReviewPlan{
			Gaps: "Inspect omissions, indirect dispatch and runtime wiring. Missing edges do not prove independence.",
		},
	}
	// Only immutable blob contents are shared. Each tree budgets its own paths and resolves its own references.
	bodies := make(map[string]string)
	before, err := x.snapshot(ctx, repo, original, b, h, true, bodies)
	if err != nil {
		return nil, err
	}
	after, err := x.snapshot(ctx, repo, h, b, h, false, bodies)
	if err != nil {
		return nil, err
	}
	if failure := x.regions(ctx, repo, base, head, b, h, before, after); failure != nil {
		return nil, failure
	}
	for _, files := range []snapshot{after, before} {
		if failure := ctx.Err(); failure != nil {
			return nil, fmt.Errorf("map source: %w", failure)
		}
		x.analyze(ctx, files)
	}
	x.pack(overlap)
	return x.plan, nil
}

func mapped(name string) bool {
	return path.Ext(name) == ".go" || path.Base(name) == "go.mod" || scriptSource(name)
}

func (x *reviewIndex) snapshot(
	ctx context.Context,
	repo string,
	files, b, h map[string]treeEntry,
	prior bool,
	bodies map[string]string,
) (snapshot, error) {
	remain := maxMapBytes
	docs := snapshot{}
	names := slices.Sorted(maps.Keys(files))
	for _, same := range []bool{false, true} {
		for _, name := range names {
			if (b[name] == h[name]) != same || same && !mapped(name) {
				continue
			}
			f := files[name]
			if f.size < 0 || f.size > maxBlob || f.size > remain || !utf8.ValidString(name) {
				if !same {
					return nil, fmt.Errorf("cannot map changed blob %q, inspect size or mode", name)
				}
				x.gap("incomplete unchanged source index")
				continue
			}
			remain -= f.size
			kind := unchanged
			switch {
			case same:
			case prior:
				kind = deleted
			case b[name].blob == "":
				kind = "added"
			default:
				kind = "modified"
			}
			docs[name] = &document{ref: &v1.SourceRange{Path: name, Blob: f.blob, Change: kind, End: int64(f.size)}}
		}
	}
	return x.loadDocuments(ctx, repo, docs, bodies)
}

func (x *reviewIndex) loadDocuments(
	ctx context.Context, repo string, docs snapshot, bodies map[string]string,
) (snapshot, error) {
	missing := make(map[string]bool)
	for _, f := range docs {
		if _, loaded := bodies[f.ref.Blob]; !loaded {
			missing[f.ref.Blob] = true
		}
	}
	if len(missing) > 0 {
		data, err := blobs(ctx, repo, slices.Sorted(maps.Keys(missing)))
		if err != nil {
			return nil, err
		}
		maps.Copy(bodies, data)
	}
	for name, f := range docs {
		f.body = bodies[f.ref.Blob]
		if strings.ContainsRune(f.body, 0) || !utf8.ValidString(f.body) {
			if f.ref.Change != unchanged {
				x.gap("binary change needs direct inspection " + name)
			}
			delete(docs, name)
		}
	}
	return docs, nil
}

func (x *reviewIndex) regions(
	ctx context.Context,
	repo, base, head string,
	b, h map[string]treeEntry,
	before, after snapshot,
) error {
	var markers strings.Builder
	header := regexp.MustCompile("(?m)^@@ -([0-9]+)(,[0-9]+)? [+]([0-9]+)(,[0-9]+)? @@")
	for _, name := range slices.Sorted(maps.Keys(before)) {
		old := before[name]
		if old.ref.Change == unchanged {
			continue
		}
		if h[name].blob == "" {
			old.whole()
			continue
		}
		cur := after[name]
		if cur == nil {
			old.whole()
			continue
		}
		diff, err := git(
			ctx,
			repo,
			nil,
			"--literal-pathspecs",
			"diff-tree",
			"--no-commit-id",
			"-r",
			"--no-renames",
			"--no-ext-diff",
			"--no-textconv",
			"--no-color",
			"--text",
			"-U0",
			base,
			head,
			"--",
			name,
		)
		if err != nil {
			return err
		}
		fmt.Fprintf(&markers, "%q\n", name)
		for _, m := range header.FindAllStringSubmatch(diff, -1) {
			markers.WriteString(m[0] + "\n")
			old.hunk(m[1], m[2])
			cur.hunk(m[3], m[4])
		}
		if len(old.changed)+len(cur.changed) == 0 {
			cur.whole()
		}
	}
	for name, cur := range after {
		if cur.ref.Change != unchanged && (b[name].blob == "" || before[name] == nil) {
			cur.whole()
		}
	}
	x.plan.Markers = markers.String()
	return nil
}

func (d *document) whole() { d.changed = []interval{{0, len(d.body)}} }
func (d *document) hunk(start, count string) {
	if count == ",0" {
		return
	}
	line, err := strconv.Atoi(start)
	if err != nil {
		d.whole()
		return
	}
	n := 1
	if count != "" {
		n, err = strconv.Atoi(count[1:])
		if err != nil {
			d.whole()
			return
		}
	}
	lo := afterLines(d.body, line-1)
	hi := lo + afterLines(d.body[lo:], n)
	d.changed = append(d.changed, interval{lo, hi})
}
func afterLines(s string, n int) int {
	pos := 0
	for range n {
		i := strings.IndexByte(s[pos:], '\n')
		if i < 0 {
			return len(s)
		}
		pos += i + 1
	}
	return pos
}

func (x *reviewIndex) analyze(ctx context.Context, files snapshot) {
	links := x.goReferences(files)
	links = append(links, x.scriptReferences(ctx, files)...)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		d := files[name]
		if len(d.changed) == 0 {
			continue
		}
		if len(d.declarations) == 0 {
			x.gap("hunk-only coverage for " + path.Ext(name))
		}
		for _, r := range d.regions() {
			x.split(d, r)
		}
	}
	for _, ref := range links {
		x.connect(ref)
	}
}

func (d *document) regions() []interval {
	var out []interval
	for _, c := range d.changed {
		for _, decl := range d.declarations {
			if c.lo < decl.hi && c.hi > decl.lo {
				c.lo = min(c.lo, decl.lo)
				c.hi = max(c.hi, decl.hi)
			}
		}
		if n := len(out); n != 0 && out[n-1].hi >= c.lo {
			out[n-1].hi = max(c.hi, out[n-1].hi)
		} else {
			out = append(out, c)
		}
	}
	return d.pieces(out)
}
func (d *document) pieces(out []interval) []interval {
	// Keep interstitial source once, on the preceding declaration. This
	// makes new files divisible even when they fit as a whole.
	var pieces []interval
	for _, r := range out {
		first := true
		for _, decl := range d.declarations {
			if decl.lo < r.lo || decl.lo >= r.hi {
				continue
			}
			if !first {
				pieces = append(pieces, interval{r.lo, decl.lo})
				r.lo = decl.lo
			}
			first = false
		}
		pieces = append(pieces, r)
	}
	return pieces
}

func (x *reviewIndex) split(d *document, r interval) {
	size := x.target * bytesPerToken
	for {
		end := d.boundary(r, size)
		u := &unit{ref: span(d.ref, r.lo, end), group: -1, neighbors: map[*unit]int{}}
		x.units = append(x.units, u)
		d.units = append(d.units, u)
		if end == r.hi {
			break
		}
		r.lo = end
	}
}

func (d *document) boundary(r interval, size int) int {
	end := r.hi
	if r.hi-r.lo > size {
		end = r.lo + size
		if i := strings.LastIndexByte(d.body[r.lo:end], '\n'); i >= 0 {
			end = r.lo + i + 1
		}
		for _, decl := range d.declarations {
			if decl.lo < end && decl.hi > end && decl.lo > r.lo {
				end = decl.lo
				break
			}
		}
		for end > r.lo && !utf8.RuneStart(d.body[end]) {
			end--
		}
		if end == r.lo {
			_, n := utf8.DecodeRuneInString(d.body[end:])
			end += n
		}
	}
	return end
}

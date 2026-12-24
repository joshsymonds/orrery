package workspace

import (
	"cmp"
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

// A plan refers only to retained blobs. Rebuilding the index from the two
// trees avoids consulting a potentially stale language server or checkout.
type treeEntry struct {
	blob string
	size int
	mode string
}
type source struct {
	ref   *v1.SourceRange
	text  string
	names map[string]*v1.SourceRange
	group int
}

const (
	unchanged     = "unchanged"
	deleted       = "deleted"
	maxMapBytes   = 16 << 20
	maxBlob       = 2 << 20
	maxUnits      = 512
	bytesPerToken = 3
	percent       = 100
)

func tree(ctx context.Context, repo, rev string) (map[string]treeEntry, error) {
	raw, err := git(ctx, repo, nil, "ls-tree", "-rlz", rev)
	if err != nil {
		return nil, err
	}
	files := map[string]treeEntry{}
	for _, line := range records(raw) {
		meta, name, _ := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		const sizeIndex = 3
		if len(fields) <= sizeIndex {
			return nil, fmt.Errorf("incomplete tree for %s", rev)
		}
		size, parseErr := strconv.Atoi(fields[sizeIndex])
		if parseErr != nil {
			size = -1
		}
		files[name] = treeEntry{fields[2], size, fields[0]}
	}
	return files, nil
}

func blobs(ctx context.Context, repo string, ids []string) (map[string]string, error) {
	data, err := git(ctx, repo, []byte(strings.Join(ids, "\n")+"\n"), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, id := range ids {
		header, body, _ := strings.Cut(data, "\n")
		_, n, _ := strings.Cut(header, id+" blob ")
		size, e := strconv.Atoi(n)
		if e != nil || size < 0 || size >= len(body) {
			return nil, fmt.Errorf("unavailable blob %s", id)
		}
		out[id], data = body[:size], body[size+1:]
	}
	return out, nil
}

type index struct {
	plan      *v1.ReviewPlan
	units     []*source
	files     []*v1.SourceRange
	names     map[string]bool
	stems     map[string]bool
	remaining int
}

func (x *index) gap(detail string) {
	const maxGap = 2048
	if len(x.plan.Gaps) < maxGap {
		x.plan.Gaps += "; " + detail
	}
}

func (x *index) collect(name string, b, h treeEntry) {
	kind := "modified"
	switch {
	case h.blob == "":
		h = b
		kind = deleted
	case b.blob == "":
		kind = "added"
	case b == h:
		kind = unchanged
	}
	if h.size < 0 || h.size > maxBlob || h.size > x.remaining || !utf8.ValidString(name) {
		x.gap(fmt.Sprintf("omitted %s %q", kind, name))
		return
	}
	x.remaining -= h.size
	x.files = append(x.files, &v1.SourceRange{Path: name, Blob: h.blob, Change: kind, End: int64(h.size)})
}

func stem(name string) string {
	s := strings.TrimSuffix(path.Base(name), path.Ext(name))
	for _, suffix := range []string{"_test", ".test", ".spec", "Test"} {
		s = strings.TrimSuffix(s, suffix)
	}
	return s
}

// Only identifiers in changed lines and their enclosing hunks nominate
// unchanged files. Rank scarce matches ahead of ubiquitous vocabulary.
// Bound the entire supplement, even when every line is a possible match.
func (x *index) consumers(contents map[string]string, words *regexp.Regexp, target int) {
	rank := x.consumerRank(contents, words)

	order := slices.Collect(maps.Keys(rank))
	slices.SortFunc(order, func(a, b *v1.SourceRange) int {
		return cmp.Or(cmp.Compare(rank[a], rank[b]), strings.Compare(a.Path, b.Path))
	})
	const contextFraction = 4
	left := int64(target / contextFraction)
	for _, f := range order {
		if tokens(f) > left {
			x.gap("unchanged context limit, inspect " + f.Path)
			continue
		}
		left -= tokens(f)
		x.add(f, contents[f.Blob], target, words)
	}
}

func (x *index) consumerRank(contents map[string]string, words *regexp.Regexp) map[*v1.SourceRange]int {
	const maxUses = 16
	uses := map[string][]*v1.SourceRange{}
	rank := map[*v1.SourceRange]int{}
	x.findConsumers(contents, words, uses, rank, maxUses)
	var common bool
	for _, files := range uses {
		if len(files) > maxUses {
			common = true
			continue
		}
		for _, f := range files {
			if old, ok := rank[f]; !ok || old > len(files) {
				rank[f] = len(files)
			}
		}
	}
	if common {
		x.gap("common references omitted, inspect unchanged callers")
	}
	return rank
}

func (x *index) findConsumers(
	contents map[string]string,
	words *regexp.Regexp,
	uses map[string][]*v1.SourceRange,
	rank map[*v1.SourceRange]int,
	maxUses int,
) {
	for _, f := range x.files {
		if f.Change != unchanged {
			continue
		}
		if x.stems[stem(f.Path)] {
			rank[f] = 0
		}
		text := contents[f.Blob]
		if strings.ContainsRune(text, 0) {
			continue
		}
		for _, name := range words.FindAllString(text, -1) {
			if !x.names[name] {
				continue
			}
			files := uses[name]
			if len(files) <= maxUses && (len(files) == 0 || files[len(files)-1] != f) {
				uses[name] = append(files, f)
			}
		}
	}
}

func (x *index) add(f *v1.SourceRange, text string, target int, words *regexp.Regexp) {
	if strings.ContainsRune(text, 0) || !utf8.ValidString(text) {
		x.gap("binary " + f.Path)
		return
	}
	if f.Change != unchanged {
		x.stems[stem(f.Path)] = true
	}
	for off := 0; ; {
		if len(x.units) >= maxUnits {
			x.gap("source index limit reached at " + f.Path)
			return
		}
		end := min(len(text), off+target*bytesPerToken)
		if end < len(text) {
			if pos := strings.LastIndexByte(text[off:end], '\n'); pos >= 0 {
				end = off + pos + 1
			}
			for end < len(text) && !utf8.RuneStart(text[end]) {
				end++
			}
		}
		part := span(f, off, end)
		u := &source{ref: part, text: text[off:end], names: map[string]*v1.SourceRange{}, group: -1}
		u.indexNames(words, x)
		x.units = append(x.units, u)
		if end == len(text) {
			return
		}
		off = end
	}
}

func span(f *v1.SourceRange, off, end int) *v1.SourceRange {
	return &v1.SourceRange{Path: f.Path, Blob: f.Blob, Change: f.Change, Start: int64(off), End: int64(end)}
}

func (u *source) indexNames(words *regexp.Regexp, x *index) {
	const maxNames = 512
	off := int(u.ref.Start)
	for line := range strings.SplitSeq(u.text, "\n") {
		for _, name := range words.FindAllString(line, -1) {
			if !symbol(name) {
				continue
			}
			if len(u.names) >= maxNames {
				x.gap("identifier limit " + u.ref.Path)
				return
			}
			if u.names[name] == nil {
				u.names[name] = span(u.ref, off, off+len(line))
			}
		}
		off += len(line) + 1
	}
}

// Filter common syntax and prefer identifiers used at a declaration or
// call over arbitrary matching words in comments and prose.
func symbol(name string) bool {
	switch name {
	case "return",
		"function",
		"export",
		"import",
		"package",
		"const",
		"class",
		"string",
		"false",
		"true",
		"public",
		"private",
		"struct",
		"interface",
		"error",
		"break",
		"default",
		"switch",
		"continue",
		"range",
		"assert",
		"context",
		"testing",
		"undefined",
		"async",
		"await":
		return false
	}
	return true
}

func (x *index) changes(ctx context.Context, repo, base, head string, words *regexp.Regexp) error {
	diff, err := Diff(ctx, repo, base, head)
	if err != nil {
		return err
	}
	var markers strings.Builder
	for line := range strings.SplitSeq(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			markers.WriteString(line + "\n")
		case strings.HasPrefix(line, "@@ "):
			hunk, _, _ := strings.Cut(line[3:], " @@")
			markers.WriteString("@@ " + hunk + " @@\n")
			fallthrough
		case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"),
			strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
			for _, name := range words.FindAllString(line, -1) {
				if symbol(name) {
					x.names[name] = true
				}
			}
		case strings.HasPrefix(line, "[truncated"):
			x.gap("truncated change markers and removed-name index, inspect full Git diff")
		}
	}
	x.plan.Markers = markers.String()
	return nil
}

func (x *index) load(ctx context.Context, repo, base, head string, target int) error {
	ids := make([]string, 0, len(x.files))
	for _, f := range x.files {
		ids = append(ids, f.Blob)
	}
	contents, err := blobs(ctx, repo, ids)
	if err != nil {
		return err
	}
	words := regexp.MustCompile(`[A-Za-z_][A-Za-z_0-9]{4,63}`)
	if failure := x.changes(ctx, repo, base, head, words); failure != nil {
		return failure
	}
	for _, f := range x.files {
		if f.Change != unchanged {
			x.add(f, contents[f.Blob], target, words)
		}
	}
	x.consumers(contents, words, target)
	return nil
}

// Plan balances whole files first, then joins lexical references across bins.
// Even an empty diff owes investigation of the agreement.
func Plan(
	ctx context.Context,
	repo, base, head string,
	target, overlap int,
	accepted ...string,
) (*v1.ReviewPlan, error) {
	const maxOverlap = 20
	if target <= 0 || overlap < 0 || overlap > maxOverlap {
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
	if failure := excludeAccepted(ctx, repo, b, h, accepted); failure != nil {
		return nil, failure
	}
	x := index{
		plan: &v1.ReviewPlan{
			Gaps: "lexical fallback, all languages: unresolved, dynamic and short references may be missing. Check omissions against every Blueprint and inspect the base diff.",
		},
		names:     map[string]bool{},
		stems:     map[string]bool{},
		remaining: maxMapBytes,
	}
	names := slices.Sorted(maps.Keys(h))
	for name := range b {
		if h[name].blob == "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, same := range []bool{false, true} {
		for _, name := range names {
			if (b[name] == h[name]) == same {
				x.collect(name, b[name], h[name])
			}
		}
	}
	if loadErr := x.load(ctx, repo, base, head, target); loadErr != nil {
		return nil, loadErr
	}
	x.pack(int64(target))
	x.connect(int64(overlap))
	return x.plan, nil
}

func tokens(r *v1.SourceRange) int64 { return (r.End - r.Start + bytesPerToken - 1) / bytesPerToken }

func matches(a, b *source) []string {
	var names []string
	for name := range a.names {
		if b.names[name] != nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

func (x *index) pack(target int64) {
	slices.SortStableFunc(x.units, func(a, b *source) int { return cmp.Compare(len(b.text), len(a.text)) })
	var total int64
	for _, u := range x.units {
		total += tokens(u.ref)
	}
	for range max(1, (total+target-1)/target) {
		x.plan.Groups = append(x.plan.Groups, &v1.ReviewGroup{})
	}
	for _, u := range x.units {
		u.group = x.choose(u, target)
		if u.group == len(x.plan.Groups) {
			x.plan.Groups = append(x.plan.Groups, &v1.ReviewGroup{})
		}
		g := x.plan.Groups[u.group]
		g.Primary = append(g.Primary, u.ref)
		g.PrimaryTokens += tokens(u.ref)
	}
}

func (x *index) choose(u *source, target int64) int {
	const related = 1024
	groups := x.plan.Groups
	weights := make([]int, len(groups))
	for _, other := range x.units {
		if other.group < 0 {
			break
		}
		weights[other.group] += len(matches(u, other))
		if stem(other.ref.Path) == stem(u.ref.Path) {
			weights[other.group] += related
		}
	}
	best := len(groups)
	for n, g := range groups {
		if g.PrimaryTokens+tokens(u.ref) > target {
			continue
		}
		if best == len(groups) || weights[n] > weights[best] ||
			weights[n] == weights[best] && g.PrimaryTokens < groups[best].PrimaryTokens {
			best = n
		}
	}
	return best
}

func (x *index) share(group int, r *v1.SourceRange, overlap int64) {
	g := x.plan.Groups[group]
	if slices.ContainsFunc(g.Shared, func(v *v1.SourceRange) bool { return v.Path == r.Path && v.Start == r.Start }) {
		return
	}
	if g.SharedTokens+tokens(r) > g.PrimaryTokens*overlap/percent {
		x.gap("shared context omitted, follow references")
		return
	}
	g.Shared = append(g.Shared, r)
	g.SharedTokens += tokens(r)
}

func (x *index) connect(overlap int64) {
	pairs := map[[2]int]*v1.ReviewPair{}
	for i, a := range x.units {
		for _, b := range x.units[:i] {
			if a.group == b.group {
				continue
			}
			x.link(pairs, a, b, overlap)
		}
	}
}

func (x *index) link(pairs map[[2]int]*v1.ReviewPair, a, b *source, overlap int64) {
	const maxReferences = 4096
	names := matches(a, b)
	if len(names) == 0 && stem(a.ref.Path) != stem(b.ref.Path) {
		return
	}
	if a.group > b.group {
		a, b = b, a
	}
	key := [2]int{a.group, b.group}
	pair := pairs[key]
	if pair == nil {
		//nolint:gosec // Group indices are bounded by maxUnits.
		pair = &v1.ReviewPair{Left: uint32(a.group), Right: uint32(b.group)}
		pairs[key] = pair
		x.plan.Pairs = append(x.plan.Pairs, pair)
	}
	if len(pair.References) < maxReferences {
		pair.References += fmt.Sprintf("%q <-> %q %s\n", a.ref.Path, b.ref.Path, strings.Join(names, ","))
	} else {
		x.gap("reference index truncated")
	}
	for _, name := range names {
		x.share(a.group, b.names[name], overlap)
		x.share(b.group, a.names[name], overlap)
	}
}

// Packet resolves the exact byte ranges chosen during planning.
func Packet(ctx context.Context, repo string, g *v1.ReviewGroup) (string, error) {
	refs := slices.Concat(g.Primary, g.Shared)
	ids := map[string]bool{}
	for _, f := range refs {
		ids[f.Blob] = true
	}
	data, err := blobs(ctx, repo, slices.Sorted(maps.Keys(ids)))
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for i, f := range refs {
		if i == len(g.Primary) {
			out.WriteString("Shared interfaces and uses\n")
		}
		body := data[f.Blob]
		if f.Start < 0 || f.End < f.Start || f.End > int64(len(body)) {
			return "", fmt.Errorf("stale range %s", f.Path)
		}
		fmt.Fprintf(&out, "%s [%s] bytes %d..%d\n%s\n", f.Path, f.Change, f.Start, f.End, body[f.Start:f.End])
	}
	return out.String(), nil
}

// Previously accepted inputs remain available as interface context. A path
// differing from the accepted input belongs to the new assembly delta.
func excludeAccepted(ctx context.Context, repo string, base, head map[string]treeEntry, accepted []string) error {
	for _, rev := range accepted {
		prior, err := tree(ctx, repo, rev)
		if err != nil {
			return err
		}
		for name, file := range head {
			if file == prior[name] {
				base[name] = file
			}
		}
		for name := range base {
			if head[name].blob == "" && prior[name].blob == "" {
				delete(base, name)
			}
		}
	}
	return nil
}

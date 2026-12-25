package workspace

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// A plan refers only to retained blobs. Rebuilding the index from the two
// trees avoids consulting a potentially stale language server or checkout.
type treeEntry struct {
	blob string
	size int
	mode string
}

const (
	unchanged   = "unchanged"
	deleted     = "deleted"
	maxMapBytes = 16 << 20
	maxBlob     = 2 << 20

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

func span(f *v1.SourceRange, off, end int) *v1.SourceRange {
	return &v1.SourceRange{Path: f.Path, Blob: f.Blob, Change: f.Change, Start: int64(off), End: int64(end)}
}

func tokens(r *v1.SourceRange) int64 { return (r.End - r.Start + bytesPerToken - 1) / bytesPerToken }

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

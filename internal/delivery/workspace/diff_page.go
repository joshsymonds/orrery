package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

const pageBytes = 16 << 10

// DiffPage returns changed paths or one path's patch between two frozen commits.
// A nonzero continuation counts raw Git bytes, before escaping paths for the wire.
func DiffPage(ctx context.Context, repo, base, head, part, id string, cursor int64) (string, int64, error) {
	if err := checkAbsolute(repo); err != nil {
		return "", 0, err
	}
	if cursor < 0 {
		return "", 0, errors.New("negative diff cursor")
	}
	for _, revision := range []string{base, head} {
		if _, err := exactCommit(ctx, repo, revision); err != nil {
			return "", 0, err
		}
	}
	args := []string{
		"--attr-source=" + head,
		"diff-tree",
		"-r",
		"--no-renames",
		"--ignore-submodules=none",
		"--no-ext-diff",
		"--no-textconv",
		"--no-color",
	}
	switch {
	case part == "files" && id == "":
		args = append(args, "-z", "--name-status", base, head, "--")
	case part == "patch":
		name, err := url.PathUnescape(id)
		if err != nil || !plainPath(name) {
			return "", 0, errors.New("invalid patch path")
		}
		// Exclude descendants even if a directory replaced a file in one tree.
		args = append(args, "--patch", "--binary", "--full-index", "--submodule=short", base, head, "--",
			":(top,literal)"+name, ":(top,exclude,literal)"+name+"/")
	default:
		return "", 0, errors.New("invalid diff selection")
	}
	raw, err := readDiff(ctx, repo, cursor, args...)
	if err != nil {
		return "", 0, err
	}
	if part == "files" {
		return filePage(raw, cursor)
	}
	return patchPage(raw, cursor)
}

// With rename detection off, each status has exactly one NUL-delimited path.
func filePage(raw string, cursor int64) (string, int64, error) {
	var page strings.Builder
	for raw != "" {
		status, rest, _ := strings.Cut(raw, "\x00")
		name, tail, complete := strings.Cut(rest, "\x00")
		row := status + "\t" + (&url.URL{Path: name}).EscapedPath() + "\n"
		if !complete || len(status) != 1 || page.Len()+len(row) > pageBytes {
			if page.Len() == 0 {
				return "", 0, errors.New("invalid or oversized changed path")
			}
			return page.String(), cursor, nil
		}
		page.WriteString(row)
		cursor += int64(len(raw) - len(tail))
		raw = tail
	}
	return page.String(), 0, nil
}

// A single line can span many pages. Advance only by complete characters,
// spelling malformed bytes explicitly instead of losing them in protojson.
func patchPage(raw string, cursor int64) (string, int64, error) {
	if raw == "" {
		return "", 0, errors.New("no patch at this path and cursor")
	}
	var page strings.Builder
	for pos, r := range raw {
		text := string(r)
		if r == utf8.RuneError && !strings.HasPrefix(raw[pos:], text) {
			text = fmt.Sprintf("\\x%02x", raw[pos])
		}
		if page.Len()+len(text) > pageBytes {
			return page.String(), cursor + int64(pos), nil
		}
		page.WriteString(text)
	}
	return page.String(), 0, nil
}

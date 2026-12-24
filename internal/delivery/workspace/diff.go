package workspace

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"unicode/utf8"
)

// DiffLimit is the most bytes Diff returns, its truncation note included.
const DiffLimit = 64 << 10

// Diff returns what changes from base to head in repo: a summary that names the changed files, then the patch. It
// compares the two commits themselves, whatever their ancestry and whatever the working tree holds. Each may be any
// name of a commit. The text is valid UTF-8. A text past DiffLimit is cut at a line, and its last line says so.
func Diff(ctx context.Context, repo, base, head string) (string, error) {
	if err := checkAbsolute(repo); err != nil {
		return "", err
	}
	from, err := resolveCommit(ctx, repo, base)
	if err != nil {
		return "", err
	}
	to, err := resolveCommit(ctx, repo, head)
	if err != nil {
		return "", err
	}
	out, err := readDiff(ctx, repo, from, to)
	if err != nil {
		return "", fmt.Errorf("diff %s %s: %w", from, to, err)
	}
	text := strings.ToValidUTF8(out, string(utf8.RuneError))
	if len(text) <= DiffLimit {
		return text, nil
	}
	note := fmt.Sprintf("[truncated at %d bytes; run git diff %s %s -- PATH for the rest]\n", DiffLimit, from, to)
	end := DiffLimit - len(note)
	for !utf8.RuneStart(text[end]) {
		end--
	}
	if line := strings.LastIndexByte(text[:end], '\n'); line >= 0 {
		return text[:line+1] + note, nil
	}
	return text[:end-1] + "\n" + note, nil
}

// readDiff reads git's diff and stops git once it has written more than DiffLimit, so an enormous diff is never held in
// memory. diff-tree runs no external diff program or text conversion a repository configures, unlike git diff.
func readDiff(ctx context.Context, repo, from, to string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	//nolint:gosec // git runs with argv and no shell, and both revisions are resolved commit ids.
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "diff-tree", "-r", "-M", "--patch", "--stat=240,200,200",
		"--stat-graph-width=10", "--no-color", "--ignore-submodules=none", from, to)
	cmd.Env = environment()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("open git's output: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return "", fmt.Errorf("start git: %w", err)
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, DiffLimit+1))
	truncated := len(out) > DiffLimit
	if truncated || readErr != nil {
		cancel()
	}
	if err = cmd.Wait(); err != nil && !truncated {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if readErr != nil {
		return "", fmt.Errorf("read git's output: %w", readErr)
	}
	return string(out), nil
}

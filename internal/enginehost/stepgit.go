package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
)

// stepCheck is the result of one check of a step's done return.
type stepCheck struct {
	Name   string
	OK     bool
	Detail string
}

// stepGitPathLimit caps the paths a failed check names in its Detail.
const stepGitPathLimit = 20

// The names of the four checks, in the order commitChecks returns them.
const (
	stepGitHeadName     = "head"
	stepGitAncestryName = "ancestry"
	stepGitCleanName    = "clean"
	stepGitOwnedName    = "owned"
)

// stepGitCheckoutName is the name of the check a read-only step's return stores when its checkout moved.
const stepGitCheckoutName = "checkout"

// stepCheckout is the state of a read-only step's checkout at one moment: its HEAD, and a sha256 over git status and
// git diff HEAD. Ignored files are in neither, so they never change it. The zero value is no recorded state.
type stepCheckout struct {
	head string
	hash string
}

// stepGit runs git in dir on host and returns its trimmed stdout. On failure the error is the host's, which carries
// git's stderr. Like proc, it builds the argument vector itself: git runs with argv and no shell.
func stepGit(ctx context.Context, host hostexec.Host, dir string, args ...string) (string, error) {
	out, err := host.Git(ctx, hostexec.GitCall{Dir: dir, Args: args})
	if err != nil {
		return "", fmt.Errorf("git in %s: %w", dir, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// stepGitResolve returns the full commit id rev names on host. The end-of-options marker keeps a rev that starts with
// a dash from being read as a git option.
func stepGitResolve(ctx context.Context, host hostexec.Host, dir, rev string) (string, error) {
	return stepGit(ctx, host, dir, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
}

// commitChecks returns the four checks on a done return, in order: head, ancestry, clean, owned. The owned check also
// accepts the declared paths, the ones the return names in its declared_files list with a reason (see
// stepDeclaredPaths). Each check only reads the repository on host.
func commitChecks(
	ctx context.Context, host hostexec.Host, dir, start, commit string, owned []string, declared ...string,
) []stepCheck {
	return []stepCheck{
		stepGitHeadCheck(ctx, host, dir, commit),
		stepGitAncestryCheck(ctx, host, dir, start),
		stepGitCleanCheck(ctx, host, dir),
		stepGitOwnedCheck(ctx, host, dir, start, commit, owned, declared),
	}
}

// stepGitHeadCheck passes when HEAD is the commit that commit resolves to.
func stepGitHeadCheck(ctx context.Context, host hostexec.Host, dir, commit string) stepCheck {
	want, err := stepGitResolve(ctx, host, dir, commit)
	if err != nil {
		return stepCheck{Name: stepGitHeadName, Detail: fmt.Sprintf("commit %q does not resolve: %v", commit, err)}
	}
	got, err := stepGitResolve(ctx, host, dir, "HEAD")
	if err != nil {
		return stepCheck{Name: stepGitHeadName, Detail: fmt.Sprintf("HEAD does not resolve: %v", err)}
	}
	if got != want {
		return stepCheck{Name: stepGitHeadName, Detail: fmt.Sprintf("HEAD is %s, want %s", got, want)}
	}
	return stepCheck{Name: stepGitHeadName, OK: true, Detail: "HEAD is " + got}
}

// stepGitAncestryCheck passes when start is an ancestor of HEAD.
func stepGitAncestryCheck(ctx context.Context, host hostexec.Host, dir, start string) stepCheck {
	base, err := stepGitResolve(ctx, host, dir, start)
	if err != nil {
		return stepCheck{Name: stepGitAncestryName, Detail: fmt.Sprintf("start %q does not resolve: %v", start, err)}
	}
	if _, err = stepGit(ctx, host, dir, "merge-base", "--is-ancestor", base, "HEAD"); err != nil {
		detail := fmt.Sprintf("start %s is not an ancestor of HEAD: %v", base, err)
		return stepCheck{Name: stepGitAncestryName, Detail: detail}
	}
	return stepCheck{Name: stepGitAncestryName, OK: true, Detail: "start " + base + " is an ancestor of HEAD"}
}

// stepGitCleanCheck passes when no tracked change, staged or unstaged, and no untracked non-ignored file exists. It takes
// no optional lock, so git does not refresh the index of the step's worktree.
func stepGitCleanCheck(ctx context.Context, host hostexec.Host, dir string) stepCheck {
	out, err := stepGit(
		ctx,
		host,
		dir,
		"--no-optional-locks",
		"status",
		"--porcelain=v1",
		"-z",
		"--untracked-files=all",
		"--no-renames",
	)
	if err != nil {
		return stepCheck{Name: stepGitCleanName, Detail: fmt.Sprintf("status: %v", err)}
	}
	// stepGit trims the whole output, which can eat the leading space of the first record's status column, so each
	// record is kept whole and trimmed rather than sliced at a fixed offset.
	var dirty []string
	for _, rec := range strings.Split(out, "\x00") {
		if rec = strings.TrimSpace(rec); rec != "" {
			dirty = append(dirty, rec)
		}
	}
	if len(dirty) == 0 {
		return stepCheck{Name: stepGitCleanName, OK: true, Detail: "working tree is clean"}
	}
	return stepCheck{Name: stepGitCleanName, Detail: stepGitListPaths("working tree has changes: ", dirty)}
}

// stepGitDeclaredFilesKey is the key of the done return's list of files the step changed outside its owned files. Each
// entry is an object with a path and a reason (see stepDeclaredPaths).
const stepGitDeclaredFilesKey = "declared_files"

// stepGitDeclaredFile is one entry of a done return's declared_files list.
type stepGitDeclaredFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// stepDeclaredPaths returns the paths value, a done return, declares in its declared_files list: each entry that is an
// object with a non-blank path and a non-blank reason. A value with no declared_files key, a key that is not a list, an
// entry that is not an object, and an entry with a blank path or reason declare nothing.
func stepDeclaredPaths(value json.RawMessage) []string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(value, &fields); err != nil {
		return nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(fields[stepGitDeclaredFilesKey], &entries); err != nil {
		return nil
	}
	var paths []string
	for _, entry := range entries {
		var file stepGitDeclaredFile
		if err := json.Unmarshal(entry, &file); err != nil {
			continue
		}
		if strings.TrimSpace(file.Path) != "" && strings.TrimSpace(file.Reason) != "" {
			paths = append(paths, file.Path)
		}
	}
	return paths
}

// stepGitOwnedCheck passes when every path changed from start to commit is owned (see ownedPaths). A path that is not
// owned passes when it is among declared, the paths the done return declares with a reason. Without rename detection git reports both the old and the new side of a rename, so both are checked.
func stepGitOwnedCheck(
	ctx context.Context, host hostexec.Host, dir, start, commit string, owned, declared []string,
) stepCheck {
	from, err := stepGitResolve(ctx, host, dir, start)
	if err != nil {
		return stepCheck{Name: stepGitOwnedName, Detail: fmt.Sprintf("start %q does not resolve: %v", start, err)}
	}
	to, err := stepGitResolve(ctx, host, dir, commit)
	if err != nil {
		return stepCheck{Name: stepGitOwnedName, Detail: fmt.Sprintf("commit %q does not resolve: %v", commit, err)}
	}
	out, err := stepGit(ctx, host, dir, "diff", "--name-only", "-z", "--no-renames", from, to)
	if err != nil {
		return stepCheck{Name: stepGitOwnedName, Detail: fmt.Sprintf("diff %s %s: %v", from, to, err)}
	}
	isOwned := ownedPaths(owned)
	declaredSet := make(map[string]bool, len(declared))
	for _, name := range declared {
		declaredSet[name] = true
	}
	var outside, accepted []string
	for _, changed := range strings.Split(out, "\x00") {
		if changed == "" || isOwned(changed) {
			continue
		}
		if declaredSet[changed] {
			accepted = append(accepted, changed)
			continue
		}
		outside = append(outside, changed)
	}
	if len(outside) == 0 {
		if len(accepted) == 0 {
			return stepCheck{Name: stepGitOwnedName, OK: true, Detail: "every changed path is owned"}
		}
		return stepCheck{
			Name:   stepGitOwnedName,
			OK:     true,
			Detail: stepGitListPaths("every changed path is owned or declared in declared_files: ", accepted),
		}
	}
	detail := stepGitListPaths("changed paths outside owned: ", outside)
	return stepCheck{
		Name: stepGitOwnedName,
		Detail: detail + "; take those files out of the commit or declare each in declared_files with its reason, " +
			"and the work in the worktree is kept",
	}
}

// ownedPaths returns whether a path is owned: equal to an entry of owned, or under an entry that ends in "/", which owns
// every path below that directory. An entry without the slash owns that exact path only.
func ownedPaths(owned []string) func(path string) bool {
	allowed := make(map[string]bool, len(owned))
	var dirs []string
	for _, p := range owned {
		if strings.HasSuffix(p, "/") {
			dirs = append(dirs, p)
		} else {
			allowed[p] = true
		}
	}
	return func(path string) bool { return allowed[path] || underOwnedDir(path, dirs) }
}

// underOwnedDir reports whether path lies below one of dirs, each an owned entry ending in "/".
func underOwnedDir(path string, dirs []string) bool {
	for _, dir := range dirs {
		if strings.HasPrefix(path, dir) {
			return true
		}
	}
	return false
}

// stepGitListPaths joins up to stepGitPathLimit entries after prefix and notes how many were left out.
func stepGitListPaths(prefix string, entries []string) string {
	shown := entries
	if len(entries) > stepGitPathLimit {
		shown = entries[:stepGitPathLimit]
	}
	detail := prefix + strings.Join(shown, ", ")
	if left := len(entries) - len(shown); left > 0 {
		detail += fmt.Sprintf(" and %d more", left)
	}
	return detail
}

// stepGitCheckout returns the state of the checkout at dir. It reads with no optional locks, so git does not refresh the
// index of the step's worktree.
func stepGitCheckout(ctx context.Context, host hostexec.Host, dir string) (stepCheckout, error) {
	head, err := stepGitResolve(ctx, host, dir, "HEAD")
	if err != nil {
		return stepCheckout{}, err
	}
	status, err := stepGit(
		ctx,
		host,
		dir,
		"--no-optional-locks",
		"status",
		"--porcelain=v1",
		"-z",
		"--untracked-files=all",
		"--no-renames",
	)
	if err != nil {
		return stepCheckout{}, err
	}
	diff, err := stepGit(ctx, host, dir, "--no-optional-locks", "diff", "HEAD")
	if err != nil {
		return stepCheckout{}, err
	}
	sum := sha256.Sum256([]byte(status + "\x00" + diff))
	return stepCheckout{head: head, hash: hex.EncodeToString(sum[:])}, nil
}

// stepGitCheckoutCheck returns the checkout check of a read-only step's return. It passes when the checkout at dir is still
// the state before records. Otherwise it fails with a detail that names the move, and a git error fails it closed.
func stepGitCheckoutCheck(ctx context.Context, host hostexec.Host, dir string, before stepCheckout) stepCheck {
	now, err := stepGitCheckout(ctx, host, dir)
	if err != nil {
		return stepCheck{Name: stepGitCheckoutName, Detail: fmt.Sprintf("read the checkout: %v", err)}
	}
	if now == before {
		return stepCheck{Name: stepGitCheckoutName, OK: true, Detail: "checkout is as the step started it"}
	}
	detail, err := stepGitCheckoutMove(ctx, host, dir, before, now)
	if err != nil {
		return stepCheck{Name: stepGitCheckoutName, Detail: fmt.Sprintf("read the checkout: %v", err)}
	}
	return stepCheck{Name: stepGitCheckoutName, Detail: detail}
}

// stepGitCheckoutMove returns the detail of a checkout at dir that moved from before to now: HEAD's move when HEAD moved,
// and the paths changed since before. Those are the paths the commits since before changed and the paths that differ from
// HEAD now, sorted and capped by stepGitListPaths.
func stepGitCheckoutMove(
	ctx context.Context, host hostexec.Host, dir string, before, now stepCheckout,
) (string, error) {
	var parts, paths []string
	if now.head != before.head {
		parts = append(parts, fmt.Sprintf("HEAD moved from %s to %s", before.head, now.head))
		committed, err := stepGit(ctx, host, dir, "diff", "--name-only", "-z", "--no-renames", before.head, now.head)
		if err != nil {
			return "", err
		}
		paths = append(paths, stepGitNULRecords(committed)...)
	}
	tracked, err := stepGit(ctx, host, dir, "--no-optional-locks", "diff", "--name-only", "-z", "--no-renames", "HEAD")
	if err != nil {
		return "", err
	}
	untracked, err := stepGit(ctx, host, dir, "--no-optional-locks", "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", err
	}
	paths = append(paths, stepGitNULRecords(tracked)...)
	paths = append(paths, stepGitNULRecords(untracked)...)
	slices.Sort(paths)
	paths = slices.Compact(paths)
	if len(paths) > 0 {
		parts = append(parts, stepGitListPaths("changed paths: ", paths))
	}
	if len(parts) == 0 {
		return "working tree differs from the state it started in", nil
	}
	return strings.Join(parts, "; "), nil
}

// stepGitNULRecords returns the NUL-terminated records of out, without the empty ones.
func stepGitNULRecords(out string) []string {
	var records []string
	for _, rec := range strings.Split(out, "\x00") {
		if rec != "" {
			records = append(records, rec)
		}
	}
	return records
}

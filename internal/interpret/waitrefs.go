package interpret

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/store"
)

// errNoWaitRefs is what the read of a Runner built with no WaitRefs returns.
var errNoWaitRefs = errors.New("no reader of ref conditions is configured")

// WaitRefs reads the ref condition of a standing wait from origin, through the checkout the condition names on the host of
// the epic that holds the wait. Read returns what the read saw, or the error that says why the condition could not be
// read. The Runner calls Read on a goroutine of its own, so no pass waits on it.
type WaitRefs interface {
	Read(ctx context.Context, epic store.ChangeRow, condition store.WaitCondition) (RefSight, error)
}

// RefSight is what a read of a ref condition saw. Holds reports whether the condition holds, and Detail says what the read
// saw: the origin ref and the commit that hold it, or what each matching ref has when none holds.
type RefSight struct {
	Holds  bool
	Detail string
}

// noWaitRefs is the WaitRefs of a Runner built with none: it reads nothing, so each ref condition is unreadable.
type noWaitRefs struct{}

// Read refuses every read, with errNoWaitRefs.
func (noWaitRefs) Read(context.Context, store.ChangeRow, store.WaitCondition) (RefSight, error) {
	return RefSight{}, errNoWaitRefs
}

// RefReader is the WaitRefs that reads ref conditions from origin. The epic's host resolves through the hosts it is given,
// and the checkout a condition names must lie under one of the roots that the roots of that host list (see
// hostrepo.Checkout). A host with no entry in roots has no checkout to read.
type RefReader struct {
	hosts hostexec.Hosts
	roots map[string]hostrepo.RootLister
}

// NewRefReader returns the RefReader over hosts and roots, each host's roots by the host's name.
func NewRefReader(hosts hostexec.Hosts, roots map[string]hostrepo.RootLister) *RefReader {
	return &RefReader{hosts: hosts, roots: roots}
}

// Read fetches origin's refs that the condition's ref names into the checkout (hostrepo.FetchWaitRef), then reads each of
// them in name order and stops at the first that holds the condition. A condition the reader cannot read is refused
// before git runs for it.
func (r *RefReader) Read(ctx context.Context, epic store.ChangeRow, condition store.WaitCondition) (RefSight, error) {
	if err := checkCondition(condition); err != nil {
		return RefSight{}, err
	}
	host, err := r.hosts.Host(epic.Host)
	if err != nil {
		return RefSight{}, fmt.Errorf("host %s of epic %s: %w", epic.Host, epic.ID, err)
	}
	lister, ok := r.roots[epic.Host]
	if !ok {
		return RefSight{}, fmt.Errorf("host %s holds no roots to find a checkout under", epic.Host)
	}
	checkout, err := hostrepo.Checkout(ctx, host, lister, condition.Repository)
	if err != nil {
		return RefSight{}, fmt.Errorf("checkout of %s: %w", condition.Repository, err)
	}
	err = hostrepo.FetchWaitRef(ctx, host, checkout, condition.Ref)
	if err != nil {
		return RefSight{}, fmt.Errorf("fetch of %s: %w", condition.Ref, err)
	}
	tips, err := hostrepo.WaitRefTips(ctx, host, checkout, condition.Ref)
	if err != nil {
		return RefSight{}, fmt.Errorf("refs of %s: %w", condition.Ref, err)
	}
	if len(tips) == 0 {
		return RefSight{Detail: fmt.Sprintf("no ref of origin matches %s", condition.Ref)}, nil
	}
	saw := make([]string, 0, len(tips))
	for _, tip := range tips {
		holds, detail, readErr := holdsAt(ctx, host, checkout, condition, tip)
		if readErr != nil {
			return RefSight{}, readErr
		}
		if holds {
			return RefSight{Holds: true, Detail: detail}, nil
		}
		saw = append(saw, detail)
	}
	return RefSight{Detail: strings.Join(saw, "; ")}, nil
}

// checkCondition refuses a ref condition whose fields cannot be read: a condition with no ref, a contains that is no
// commit id, and a condition with neither contains nor a path.
func checkCondition(condition store.WaitCondition) error {
	switch {
	case condition.Ref == "":
		return errors.New("the condition names no ref")
	case condition.Contains != "" && !isCommitID(condition.Contains):
		return fmt.Errorf("contains %q is no commit id", condition.Contains)
	case condition.Contains == "" && condition.Path == "":
		return errors.New("the condition names neither contains nor a path")
	}
	return nil
}

// holdsAt reads the condition at one ref of origin, tip. It reports whether the ref holds the condition, and what the read
// saw of that ref: its name and commit, and what it has or lacks. A contains holds when the ref's commit contains the
// condition's commit. A path holds when the ref's tree has an entry at the path, and a path with text holds when that
// entry is a file with the text in it.
func holdsAt(
	ctx context.Context, host hostexec.Host, checkout string, condition store.WaitCondition, tip hostrepo.RefTip,
) (bool, string, error) {
	at := tip.Name + " at " + tip.Commit
	if condition.Contains != "" {
		ok, err := hostrepo.IsAncestor(ctx, host, checkout, condition.Contains, tip.Commit)
		if err != nil {
			return false, "", fmt.Errorf("contains %s at %s: %w", condition.Contains, tip.Commit, err)
		}
		if ok {
			return true, fmt.Sprintf("%s contains %s", at, condition.Contains), nil
		}
		return false, fmt.Sprintf("%s does not contain %s", at, condition.Contains), nil
	}
	kind, oid, found, err := hostrepo.TreeEntry(ctx, host, checkout, tip.Commit, condition.Path)
	if err != nil {
		return false, "", fmt.Errorf("path %s at %s: %w", condition.Path, tip.Commit, err)
	}
	if !found {
		return false, fmt.Sprintf("%s has no path %s", at, condition.Path), nil
	}
	if condition.Text == "" {
		return true, fmt.Sprintf("%s holds path %s", at, condition.Path), nil
	}
	if kind != "blob" {
		return false, fmt.Sprintf("%s has no file at %s", at, condition.Path), nil
	}
	content, err := hostrepo.Blob(ctx, host, checkout, oid)
	if err != nil {
		return false, "", fmt.Errorf("text of %s at %s: %w", condition.Path, tip.Commit, err)
	}
	if bytes.Contains(content, []byte(condition.Text)) {
		return true, fmt.Sprintf("%s holds path %s with text %q", at, condition.Path, condition.Text), nil
	}
	return false, fmt.Sprintf("%s has no text %q in %s", at, condition.Text, condition.Path), nil
}

// isCommitID reports whether s is a commit id as git reads one: 4 to 64 hexadecimal digits, so that git takes it as a
// commit and never as an option.
func isCommitID(s string) bool {
	if len(s) < 4 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return true
}

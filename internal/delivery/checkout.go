package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/inotify"
)

const (
	gitMarker    = ".git"
	commonMarker = "commondir"
)

// Git reopens the worktree, admin and common directories across commands.
// Watch paths through every link and ancestor so a temporary rename
// followed by restoration cannot fool the final identity comparison.
func withCheckout(
	ctx context.Context, dir string, use func(transport.Workspace) error,
) (id *wire.CheckoutIdentity, failure error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(root) {
		return nil, invalid("schedule needs a Git checkout")
	}
	w, err := inotify.New()
	if err != nil {
		return nil, fmt.Errorf("monitor checkout: %w", err)
	}
	defer func() { failure = errors.Join(failure, w.Close()) }()
	if problem := watchCheckoutChildren(w, root); problem != nil {
		return nil, problem
	}
	before, err := identifyCheckout(ctx, root)
	if err != nil {
		return nil, err
	}
	if problem := watchCheckoutChildren(w, before.Admin); problem != nil {
		return nil, problem
	}
	if problem := watchGitEntry(w, root, gitMarker, "gitdir: ", before.Admin); problem != nil {
		return nil, problem
	}
	if problem := watchGitEntry(w, before.Admin, commonMarker, "", before.Common); problem != nil {
		return nil, problem
	}
	if problem := use(transport.Workspace{Root: root, Admin: before.Admin}); problem != nil {
		return nil, problem
	}
	after, err := identifyCheckout(ctx, dir)
	changed, queryErr := checkoutChanged(w)
	if queryErr != nil || changed || err != nil || !proto.Equal(before, after) {
		return nil, errors.Join(stale("source checkout changed during capture"), queryErr)
	}
	return before, nil
}

// Watch the entry and the unexpanded path it names. A gitfile can point
// through symlinks outside both the worktree and the resolved Git directory.
// With core.worktree the marker can be above the worktree. Watch every
// intervening directory before checking for a closer marker.
func watchGitEntry(w *inotify.Inotify, dir, name, prefix, expected string) error {
	for {
		_, err := os.Lstat(filepath.Join(dir, name))
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("inspect Git marker: %w", err)
		}
		if dir == expected {
			return nil
		}
		if name != gitMarker {
			return stale("source checkout changed during capture")
		}
		if filepath.Dir(dir) == dir {
			// A node can supply GIT_DIR directly. The reported admin
			// directory is already watched and bound for Git reads.
			return nil
		}
		dir = filepath.Dir(dir)
		// All ancestors already have self watches from the root walk.
		if problem := watchGitChildren(w, dir); problem != nil {
			return problem
		}
	}
	actual, err := watchCheckoutPath(w, dir, name)
	if err != nil {
		return err
	}
	if actual == expected {
		return nil
	}
	target, err := workspace.GitPathTarget(actual, prefix)
	if err != nil {
		return fmt.Errorf("inspect Git directory pointer: %w", err)
	}
	actual, err = watchCheckoutPath(w, dir, target)
	if err != nil {
		return err
	}
	if actual != expected {
		return stale("source checkout changed during capture")
	}
	return nil
}

// Watch the directory entry even when it starts absent. A nested .git
// can temporarily change discovery without moving either watched root.
func watchCheckoutChildren(w *inotify.Inotify, dir string) error {
	if _, err := watchCheckoutPath(w, "/", dir); err != nil {
		return err
	}
	return watchGitChildren(w, dir)
}

func watchGitChildren(w *inotify.Inotify, dir string) error {
	const changes = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO
	if _, err := w.Add(dir, changes|unix.IN_MASK_ADD|unix.IN_ONLYDIR); err != nil {
		return fmt.Errorf("monitor Git directory entries: %w", err)
	}
	return nil
}

func checkoutChanged(w *inotify.Inotify) (bool, error) {
	for {
		ready, err := w.Pending()
		if err != nil {
			return false, fmt.Errorf("query checkout monitor: %w", err)
		}
		if !ready {
			return false, nil
		}
		events, err := w.Read()
		if err != nil {
			return false, fmt.Errorf("read checkout monitor: %w", err)
		}
		for _, e := range events {
			// Self events and queue overflow have no entry name. Ignore
			// unrelated edits and Git's own transient lock files.
			if e.Name == "" || e.Name == gitMarker || e.Name == commonMarker {
				return true, nil
			}
		}
	}
}

// Expand one component at a time. Cleaning a path before following
// a link can discard a link/.. pair that changes the destination.
func watchCheckoutPath(w *inotify.Inotify, base, path string) (string, error) {
	active := make(map[string]bool)
	var walk func(string, string) (string, error)
	walk = func(dir, remaining string) (string, error) {
		if filepath.IsAbs(remaining) {
			dir = "/"
		}
		for part := range strings.SplitSeq(remaining, "/") {
			if part == "" || part == "." {
				continue
			}
			next := filepath.Join(dir, part)
			link, err := watchCheckoutEntry(w, next)
			if err != nil {
				return "", err
			}
			if link == "" {
				dir = next
				continue
			}
			if active[next] {
				return "", invalid("cyclic checkout symlink")
			}
			active[next] = true
			dir, err = walk(dir, link)
			delete(active, next)
			if err != nil {
				return "", err
			}
		}
		return dir, nil
	}
	return walk(base, path)
}

func watchCheckoutEntry(w *inotify.Inotify, path string) (string, error) {
	mask := uint32(unix.IN_MOVE_SELF | unix.IN_DELETE_SELF | unix.IN_DONT_FOLLOW | unix.IN_MASK_ADD)
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("inspect checkout: %w", err)
	}
	if info.IsDir() {
		mask |= unix.IN_ONLYDIR
	} else {
		mask |= unix.IN_MODIFY | unix.IN_ATTRIB
	}
	if _, err = w.Add(path, mask); err != nil {
		return "", fmt.Errorf("monitor checkout: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, failure := os.Readlink(path)
		if failure != nil {
			return "", fmt.Errorf("read checkout symlink: %w", failure)
		}
		return target, nil
	}
	return "", nil
}

// Return the identity only for the exact checkout that passed the role
// validation on this node. A standalone clone can have the same HEAD.
func roleCheckout(ctx context.Context, q *wire.CommandWork) (*wire.CommandSource, error) {
	id, err := withCheckout(ctx, q.Directory, func(checkout transport.Workspace) error {
		l := localSource(checkout.Root)
		if q.Repository == q.Directory {
			return cleanSource(ctx, l, q.Comparison)
		}
		return validateRoleHead(ctx, l, q.Comparison)
	})
	if err != nil {
		return nil, err
	}
	return &wire.CommandSource{Revision: q.Comparison, Checkout: id}, nil
}

package delivery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/inotify"
)

// Git reopens the worktree, admin and common directories across commands.
// Watch the resolved paths, including ancestors, so a temporary rename
// followed by restoration cannot fool the final identity comparison.
func withCheckout(
	ctx context.Context, dir string, use func(string) error,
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
	if problem := watchWorktree(w, root); problem != nil {
		return nil, problem
	}
	before, err := identifyCheckout(ctx, root)
	if err != nil {
		return nil, err
	}
	if problem := watchCheckoutPath(w, before.Common); problem != nil {
		return nil, problem
	}
	if problem := watchCheckoutChildren(w, before.Admin); problem != nil {
		return nil, problem
	}
	if before.Admin != before.Common {
		if problem := watchCheckoutPath(w, filepath.Join(before.Admin, "commondir")); problem != nil {
			return nil, problem
		}
	}
	if problem := use(root); problem != nil {
		return nil, problem
	}
	after, err := identifyCheckout(ctx, dir)
	changed, queryErr := checkoutChanged(w)
	if queryErr != nil || changed || err != nil || !proto.Equal(before, after) {
		return nil, errors.Join(stale("source checkout changed during capture"), queryErr)
	}
	return before, nil
}

// A node can supply a separate Git directory. In that case there need
// not be a .git entry. Always watch the worktree and Git's actual paths.
func watchWorktree(w *inotify.Inotify, root string) error {
	if err := watchCheckoutPath(w, root); err != nil {
		return err
	}
	if err := watchCheckoutChildren(w, root); err != nil {
		return err
	}
	dot := filepath.Join(root, ".git")
	if _, err := os.Lstat(dot); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return watchCheckoutEntry(w, dot)
}

// Watch the directory entry even when it starts absent. A nested .git
// can temporarily change discovery without moving either watched root.
func watchCheckoutChildren(w *inotify.Inotify, dir string) error {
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
			if e.Name == "" || e.Name == ".git" || e.Name == "commondir" {
				return true, nil
			}
		}
	}
}

func watchCheckoutPath(w *inotify.Inotify, path string) error {
	if parent := filepath.Dir(path); parent != path {
		if err := watchCheckoutPath(w, parent); err != nil {
			return err
		}
	}
	return watchCheckoutEntry(w, path)
}

func watchCheckoutEntry(w *inotify.Inotify, path string) error {
	mask := uint32(unix.IN_MOVE_SELF | unix.IN_DELETE_SELF | unix.IN_DONT_FOLLOW | unix.IN_MASK_ADD)
	// A linked worktree uses regular files for .git and commondir.
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect checkout: %w", err)
	}
	if !info.IsDir() {
		mask |= unix.IN_MODIFY
	}
	if _, err = w.Add(path, mask); err != nil {
		return fmt.Errorf("monitor checkout: %w", err)
	}
	return nil
}

// Return the identity only for the exact checkout that passed the role
// validation on this node. A standalone clone can have the same HEAD.
func roleCheckout(ctx context.Context, q *wire.CommandWork) (*wire.CommandSource, error) {
	id, err := withCheckout(ctx, q.Directory, func(root string) error {
		l := localSource(root)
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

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
func withCheckout(ctx context.Context, dir string, use func(string) error) (*wire.CheckoutIdentity, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(root) {
		return nil, invalid("schedule needs a Git checkout")
	}
	w, err := inotify.New()
	if err != nil {
		return nil, fmt.Errorf("monitor checkout: %w", err)
	}
	defer w.Close()
	if err := watchCheckoutPath(w, filepath.Join(root, ".git")); err != nil {
		return nil, err
	}
	before, err := identifyCheckout(ctx, root)
	if err != nil {
		return nil, err
	}
	if err := watchCheckoutPath(w, before.Common); err != nil {
		return nil, err
	}
	if before.Admin != before.Common {
		if err := watchCheckoutPath(w, filepath.Join(before.Admin, "commondir")); err != nil {
			return nil, err
		}
	}
	if err := use(root); err != nil {
		return nil, err
	}
	after, err := identifyCheckout(ctx, dir)
	changed, failure := w.Pending()
	if failure != nil || changed || err != nil || !proto.Equal(before, after) {
		return nil, errors.Join(stale("source checkout changed during capture"), failure)
	}
	return before, nil
}

func watchCheckoutPath(w *inotify.Inotify, path string) error {
	if parent := filepath.Dir(path); parent != path {
		if err := watchCheckoutPath(w, parent); err != nil {
			return err
		}
	}
	mask := uint32(unix.IN_MOVE_SELF | unix.IN_DELETE_SELF | unix.IN_DONT_FOLLOW | unix.IN_MASK_ADD)
	// A linked worktree uses regular files for .git and commondir.
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect checkout: %w", err)
	}
	if !info.IsDir() {
		mask |= unix.IN_MODIFY
	}
	if _, err := w.Add(path, mask); err != nil {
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
		head, dirty, err := roleHead(ctx, l)
		if err != nil {
			return err
		}
		if head != q.Comparison || dirty {
			return errors.New("role checkout changed before launch")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &wire.CommandSource{Revision: q.Comparison, Checkout: id}, nil
}

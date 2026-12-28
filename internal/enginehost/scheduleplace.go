package enginehost

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/schedule"
)

// ResolveSelection returns what a Start of selection would run, once the harness default, the routing registry and the
// controller's conversation default have been applied. It fails for a host this controller does not run sessions on, and
// for a harness or model it does not accept. It does not ask the host anything.
func (m *Manager) ResolveSelection(selection schedule.Selection) (schedule.Selection, error) {
	return m.SelectionResolver()(selection)
}

// SelectionResolver returns a ResolveSelection that reads the routing registry once, for a caller with many selections.
func (m *Manager) SelectionResolver() func(schedule.Selection) (schedule.Selection, error) {
	load := sync.OnceValues(m.routing)
	return func(selection schedule.Selection) (schedule.Selection, error) {
		return m.resolveSelection(selection, load)
	}
}

func (m *Manager) resolveSelection(
	selection schedule.Selection, load func() (roles.Routing, error),
) (schedule.Selection, error) {
	place, err := m.resolveHost(selection.Host)
	if err != nil {
		return selection, err
	}
	if dirErr := checkAbsDir(selection.Dir); dirErr != nil {
		return selection, dirErr
	}
	sp, err := sessionSpawnBy(selection.Harness, selection.Model, load)
	if err != nil {
		return selection, err
	}
	selection.Host, selection.Harness, selection.Model = place.name, sp.harness, sp.model
	selection.Effort = cmp.Or(selection.Effort, sp.effort)
	return selection, nil
}

// CheckSelection reports why a session of selection could not start: ResolveSelection refuses it, its host does not
// answer before ctx ends, or its directory is not on that host. Start itself accepts a host that is away and waits for it,
// which suits an owner who has just asked. A scheduled run is held back instead, so that runs do not pile up in the host's
// inbox.
func (m *Manager) CheckSelection(ctx context.Context, selection schedule.Selection) error {
	selection, err := m.ResolveSelection(selection)
	if err != nil {
		return err
	}
	place, err := m.resolveHost(selection.Host)
	if err != nil {
		return err
	}
	away := fmt.Errorf("host %s is not answering: %w", selection.Host, ErrHostUnreachable)
	for place.host != nil {
		reachable, changed := place.host.Reach()
		if reachable {
			break
		}
		select {
		case <-ctx.Done():
			return away
		case <-changed:
		}
	}
	if m.files == nil {
		return checkDir(selection.Dir)
	}
	files, err := m.files.Host(selection.Host)
	if err != nil {
		return fmt.Errorf("files of host %s: %w", selection.Host, err)
	}
	err = checkDirOn(ctx, files, selection.Dir)
	switch {
	case ctx.Err() != nil:
		return away
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w: %s does not exist on host %s", ErrBadDir, selection.Dir, selection.Host)
	}
	return err
}

// PageFolders admits the directories in which the page may start a conversation, as Control.Start does: those under Home on
// the controller, and those under its own roots on every other host.
type PageFolders struct {
	// Controller is the controller's orrery name, and Home the owner's home directory there.
	Controller, Home string
	// Hosts tells which hosts answer, and Work asks one of them.
	Hosts map[string]holderhost.Host
	Work  PaneWork
}

// Admit returns dir on host with its symlinks resolved. It refuses a directory outside the page's folders with ErrBadDir, and
// a host that does not answer before ctx ends, or is away now, with ErrHostUnreachable.
func (f PageFolders) Admit(ctx context.Context, host, dir string) (string, error) {
	outside := func(cause string) error {
		return fmt.Errorf(
			"%w: %s on host %s is not in a folder where the page may start a conversation: %s",
			ErrBadDir,
			dir,
			host,
			cause,
		)
	}
	if host == f.Controller {
		home, err := hostexec.NewLocal().EvalSymlinks(ctx, f.Home)
		if err != nil || !filepath.IsAbs(f.Home) || home == string(filepath.Separator) {
			return "", outside("the controller has no home directory")
		}
		folder, err := node.CheckFolder([]string{home}, dir)
		if err != nil {
			return "", outside(err.Error())
		}
		return folder, nil
	}
	away := fmt.Errorf("host %s is not answering: %w", host, ErrHostUnreachable)
	place, known := f.Hosts[host]
	if !known || f.Work == nil {
		return "", away
	}
	ctx, cancel := whileReachable(ctx, place)
	defer cancel()
	if ctx.Err() != nil {
		return "", away
	}
	result, err := f.Work.Call(ctx, host, &fleetv1.Work{
		Kind: &fleetv1.Work_CheckFolder{CheckFolder: &fleetv1.CheckFolder{Dir: dir}},
	})
	switch {
	case err != nil && (ctx.Err() != nil || connect.CodeOf(err) == connect.CodeUnavailable):
		return "", away
	case err != nil:
		return "", fmt.Errorf("check folder %s on host %s: %w", dir, host, err)
	case !result.GetOk():
		return "", outside(cmp.Or(result.GetDetail(), "the host refused it"))
	}
	return result.GetFolder(), nil
}

// ScheduleProjectDir preserves the old grouping of linked worktrees and their
// corresponding subdirectories only when this host confirms both Git links.
// A name alone, a copied .git file or an unavailable node grants no access.
func (m *Manager) ScheduleProjectDir(ctx context.Context, host, dir string) string {
	candidate := schedule.ProjectDir(dir)
	if candidate == dir || m.files == nil {
		return dir
	}
	files, err := m.files.Host(host)
	if err != nil {
		return dir
	}
	if h := m.hosts[host]; h != nil {
		var cancel context.CancelFunc
		ctx, cancel = whileReachable(ctx, h)
		defer cancel()
		if ctx.Err() != nil {
			return dir
		}
	}
	return verifiedScheduleDir(ctx, files, dir, candidate)
}

func verifiedScheduleDir(ctx context.Context, files hostexec.Files, dir, candidate string) string {
	// The nearest marker decides, including an independent nested checkout.
	for at, primary := dir, candidate; ; at, primary = filepath.Dir(at), filepath.Dir(primary) {
		data, readErr := files.ReadRooted(ctx, at, ".git")
		if errors.Is(readErr, fs.ErrNotExist) && filepath.Base(at) == filepath.Base(primary) && at != filepath.Dir(at) {
			continue
		}
		admin, ok := gitLink(at, data, "gitdir: ")
		if readErr != nil || !ok || filepath.Dir(admin) != filepath.Join(primary, ".git", "worktrees") {
			return dir
		}
		back, backErr := files.ReadRooted(ctx, admin, "gitdir")
		marker, ok := gitLink(admin, back, "")
		if backErr != nil || !ok || marker != filepath.Join(at, ".git") {
			return dir
		}
		return candidate
	}
}

func gitLink(base string, data []byte, prefix string) (string, bool) {
	path, ok := strings.CutPrefix(strings.TrimSuffix(string(data), "\n"), prefix)
	if !ok || path == "" {
		return "", false
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	return filepath.Clean(path), true
}

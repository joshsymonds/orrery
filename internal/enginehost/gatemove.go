package enginehost

import (
	"context"
	"crypto/rand"
	"fmt"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
)

// gateMovedDirName is the directory under a gate's state directory that the worktrees of moved gates are added under,
// one per move.
const gateMovedDirName = "moved-worktrees"

// gateMoveOf returns the Move a gate runs under, for a ruling that moves it (see gateRun.Move): a closure over
// gateMoveReady that readies the gate's place on the named host at revision of repository, under stateDir, and reads
// the origin of repository on from, the host the gate runs on. A release step's gate gets no Move, since a release step
// may only let its run go on or rerun it (see exceptionalChoices).
func gateMoveOf(
	hosts hostexec.Hosts, roots map[string]hostrepo.RootLister, from hostexec.Host, argv []string,
	repository, revision, stateDir string,
) func(ctx context.Context, host string) (gateMoved, error) {
	if releaseStepArgv(argv) {
		return nil
	}
	return func(ctx context.Context, name string) (gateMoved, error) {
		return gateMoveReady(ctx, hosts, roots, from, name, repository, revision, stateDir)
	}
}

// gateMoveReady readies a gate's place on the host named name, for a ruling that moves the gate there (see
// gateRun.Move). It resolves name through hosts, and reads the origin of repository on from. It makes that origin
// available on name with hostrepo.Ensure, under name's roots from roots, and adds a worktree at revision under
// stateDir/moved-worktrees on name. It returns name, the host, the worktree's directory, and a Remove that removes the
// worktree. A name hosts cannot resolve, a name with no roots lister, and a failed Ensure or worktree are errors that
// name the host and say why.
func gateMoveReady(
	ctx context.Context, hosts hostexec.Hosts, roots map[string]hostrepo.RootLister,
	from hostexec.Host, name, repository, revision, stateDir string,
) (gateMoved, error) {
	if hosts == nil {
		hosts = hostexec.LocalHosts()
	}
	host, err := hosts.Host(name)
	if err != nil {
		return gateMoved{}, fmt.Errorf("move to host %s: %w", name, err)
	}
	origin, err := hostrepo.OriginURL(ctx, from, repository)
	if err != nil {
		return gateMoved{}, fmt.Errorf("move to host %s: %w", name, err)
	}
	lister, ok := roots[name]
	if !ok || lister == nil {
		return gateMoved{}, fmt.Errorf("move to host %s: host %s has no roots to hold a checkout", name, name)
	}
	checkout, err := hostrepo.Ensure(ctx, host, lister, hostrepo.Request{
		Host: name, Origin: origin, Preferred: repository, Base: revision,
	})
	if err != nil {
		return gateMoved{}, fmt.Errorf("move to host %s: %w", name, err)
	}
	root, err := gateStateDir(stateDir)
	if err != nil {
		return gateMoved{}, fmt.Errorf("move to host %s: %w", name, err)
	}
	dir := filepath.Join(root, gateMovedDirName, rand.Text())
	if err = addStepWorktree(ctx, host, checkout, dir, revision); err != nil {
		return gateMoved{}, fmt.Errorf("move to host %s: %w", name, err)
	}
	return gateMoved{
		Name: name,
		Host: host,
		Dir:  dir,
		Remove: func(ctx context.Context) error {
			return removeStepWorktree(ctx, host, checkout, dir)
		},
	}, nil
}

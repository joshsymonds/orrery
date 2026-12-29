package delivery

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleettest"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/portable"
)

// Lose the add reply or disconnect before Git sees the move.
type interruptedStage struct {
	hostexec.Host
	cancel  context.CancelFunc
	stage   string
	loseAdd bool
}

func (h *interruptedStage) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	args := call.Args
	if n := len(args); n >= 4 && args[n-4] == "worktree" && args[n-3] == "move" {
		h.stage = args[n-2]
		h.cancel()
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out, err := h.Host.Git(ctx, call)
	if h.loseAdd && err == nil && strings.HasSuffix(call.Dir, "-source") && len(args) >= 2 {
		path := args[len(args)-2]
		if strings.HasPrefix(filepath.Base(path), ".orrery-") && filepath.Dir(path) == filepath.Dir(call.Dir) {
			h.stage = path
			h.cancel()
			return nil, ctx.Err()
		}
	}
	return out, err
}

func TestPlacementStageRetry(t *testing.T) {
	repo := t.TempDir()
	roleGit(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("scratch\n"), privateMode); err != nil {
		t.Fatal(err)
	}
	roleGit(t, repo, "add", ".gitignore")
	roleGit(t, repo, "-c", "user.name=Example", "-c", "user.email=a@example.test", "commit", "-qm", "base")
	base := strings.TrimSpace(roleGit(t, repo, "rev-parse", "HEAD"))
	nodes := fleettest.StartHosts(t, fleettest.Options{}, "build")
	root := filepath.Join(nodes.Roots["build"], "delivery")
	if err := os.MkdirAll(filepath.Join(root, "profiles"), dirMode); err != nil {
		t.Fatal(err)
	}
	c := &Controller{root: root, steps: placementSteps(nodes.Hosts)}
	env := &v1.ProjectEnvironment{Version: "example", Repository: filepath.Join(repo, ".git")}
	if err := persist(profilePath(root, env.Version), &profile{Public: env, Source: sourceKey(env)}); err != nil {
		t.Fatal(err)
	}
	t.Run("before move", func(t *testing.T) { checkStageRetry(t, c, env, base, false) })
	t.Run("lost add reply", func(t *testing.T) { checkStageRetry(t, c, env, base, true) })
}

func checkStageRetry(t *testing.T, c *Controller, env *v1.ProjectEnvironment, base string, loseAdd bool) {
	t.Helper()
	ctx := t.Context()
	repo := filepath.Dir(env.Repository)
	dir := filepath.Join(c.root, filepath.Base(t.Name()))
	host, err := c.placementFiles("build")
	if err != nil {
		t.Fatal(err)
	}
	src := portable.Location{Host: host, Dir: dir + "-source"}
	lost, cancel := context.WithCancel(ctx)
	defer cancel()
	h := &interruptedStage{Host: src.Host, cancel: cancel, loseAdd: loseAdd}
	first := src
	first.Host = h
	err = copyRole(lost, first, repo, dir, base, c.trackRole("build", dir, env))
	if !errors.Is(err, context.Canceled) || h.stage == "" ||
		loseAdd && !strings.Contains(err.Error(), "add role worktree") {
		t.Fatalf("expected interrupted staging, got %v", err)
	}
	before, err := identifyCheckout(ctx, h.stage)
	if err != nil {
		t.Fatal(err)
	}
	retry := func() error { return copyRole(ctx, src, repo, dir, base, c.trackRole("build", dir, env)) }
	if loseAdd {
		checkMissingStageReceipt(t, src.Dir, retry)
	} else {
		roleGit(t, repo, "tag", "late", base)
		defer roleGit(t, repo, "tag", "-d", "late")
	}
	checkStagePreserved(t, h.stage, before.Admin, retry)
	if !loseAdd {
		roleGit(t, src.Dir, "tag", "worker", base)
		if err = retry(); err == nil || roleGit(t, src.Dir, "tag") != "worker\n" {
			t.Fatalf("refreshed a changed source or an unverified registration: %v", err)
		}
		roleGit(t, src.Dir, "tag", "-d", "worker")
	}
	if err = retry(); err != nil {
		t.Fatal(err)
	}
	if !loseAdd && roleGit(t, dir, "rev-parse", "refs/tags/late") != base+"\n" {
		t.Fatal("missing tag added during interruption")
	}
	after, err := identifyCheckout(ctx, dir)
	if err != nil || before.AdminId != after.AdminId || before.CommonId != after.CommonId {
		t.Fatalf("retry replaced registration: %v, %v, %v", before, after, err)
	}
	if err = c.bindRole("build", dir, env, after); err != nil {
		t.Fatal("recovered identity was not recorded", err)
	}
	mapping := profilePath(c.root, "mapped-"+checkoutVersion("build", after))
	var bound mappedSource
	if err = readPrivate(mapping, &bound); err != nil || bound.Workspace != dir || bound.Source != sourceKey(env) {
		t.Fatalf("recovered mapping = %+v, %v", bound, err)
	}
	if err = c.removeRemote(ctx, "build", dir, base, ""); err != nil {
		t.Error(err)
	}
	for _, path := range []string{h.stage, dir, src.Dir, mapping, c.roleRecord("build", dir)} {
		if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("left %s: %v", path, err)
		}
	}
}

// A lone clean registration still requires its creation receipt.
func checkMissingStageReceipt(t *testing.T, source string, retry func() error) {
	t.Helper()
	receipt := filepath.Join(source, ".git", "orrery-stage")
	if err := os.Rename(receipt, receipt+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := retry(); err == nil {
		t.Fatal("accepted an unrecorded stage")
	}
	if err := os.Rename(receipt+".saved", receipt); err != nil {
		t.Fatal(err)
	}
}

// Each refusal must leave the original registration recoverable.
func checkStagePreserved(t *testing.T, stage, admin string, retry func() error) {
	t.Helper()
	scratch := filepath.Join(stage, "scratch")
	if err := os.WriteFile(scratch, []byte("scratch\n"), privateMode); err != nil {
		t.Fatal(err)
	}
	if err := retry(); err == nil || !strings.Contains(err.Error(), "changed staged role checkout") {
		t.Fatalf("expected refusal of ignored work, got %v", err)
	}
	if data, err := os.ReadFile(scratch); err != nil || string(data) != "scratch\n" {
		t.Fatal("lost ignored work", err)
	}
	if err := os.Remove(scratch); err != nil {
		t.Fatal(err)
	}

	// Keep the original inode allocated. The new registration has the same
	// path, contents and commit but must never acquire the original identity.
	old := filepath.Join(filepath.Dir(stage), "original-admin")
	if err := os.Rename(admin, old); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(admin, os.DirFS(old)); err != nil {
		t.Fatal(err)
	}
	if err := retry(); err == nil || !strings.Contains(err.Error(), "identity changed during placement") {
		t.Fatalf("expected refusal of replaced registration, got %v", err)
	}
	if err := os.RemoveAll(admin); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, admin); err != nil {
		t.Fatal(err)
	}
}

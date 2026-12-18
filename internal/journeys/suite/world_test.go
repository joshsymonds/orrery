package suite

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/device"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
	"github.com/joshsymonds/orrery/internal/journeys/gitgate"
	"github.com/joshsymonds/orrery/internal/journeys/observe"
	"github.com/joshsymonds/orrery/internal/journeys/peer"
	"github.com/joshsymonds/orrery/internal/journeys/registry"
)

// TestMain re-enters the exact tested binary as the isolated supervisor or
// a provider executable. The host test process never sets up a world.
func TestMain(m *testing.M) {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	if exe != "/bin/journey" {
		os.Exit(m.Run())
	}
	if len(os.Args) == 4 && os.Args[1] == "member" {
		name := os.Args[2]
		if name != "worker-a" && name != "worker-b" || unix.Sethostname([]byte(name)) != nil {
			os.Exit(2)
		}
		args := []string{
			"/bin/orrery",
			"-L",
			name,
			"node",
			"--controller",
			"controller",
			"--relay",
			os.Args[3],
			"--secret-file",
			"/work/fleet.secret",
			"--root",
			"/work/home/project", "--root", "/work/home/.local/state/orrery/step-worktrees", "--root",
			"/work/" + name,
		}
		if err := unix.Exec(args[0], args, os.Environ()); err != nil {
			os.Exit(2)
		}
	}
	name := filepath.Base(os.Args[0])
	if name == "git" {
		if err := gitgate.Main(context.Background(), os.Args[1:]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if name == "claude" || name == "codex" {
		os.Exit(executablePeer(name))
	}
	if len(os.Args) != 5 || os.Args[1] != "world" || os.Getenv("HOME") != "/work/home" {
		os.Exit(2)
	}
	if err := world(os.Args[2], os.Args[3], os.Args[4]); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func world(name, revision, mode string) error {
	// The outer report directory is private. Only this isolated child should
	// check out Git blobs with the modes used by the reviewed witness.
	unix.Umask(0022)
	if _, err := os.Stdout.Write([]byte{1}); err != nil {
		return err
	}
	if err := receive(); err != nil {
		return err
	}
	cases, err := selectCases("case-"+name, true)
	if err != nil || len(cases) != 1 {
		return errors.New("invalid child scenario")
	}
	guard, err := exectest.IsolateProviders("/work")
	if err != nil {
		return err
	}
	if err := os.Mkdir("/work/bin", 0700); err != nil {
		return err
	}
	for _, h := range []string{"claude", "codex"} {
		if err := os.Symlink("/bin/journey", "/work/bin/"+h); err != nil {
			return err
		}
	}
	if err := os.Setenv("PATH", "/work/bin:"+os.Getenv("PATH")); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), worldTimeout)
	defer cancel()
	out := json.NewEncoder(os.Stdout)
	sc := cases[0]
	if mode == "guard" || mode == "kill" {
		actor := sc.Actor
		sc.Actor = func(ctx context.Context, r journeys.Recorder) error {
			if err := actor(ctx, r); err != nil {
				return err
			}
			if err := out.Encode(frame{Live: true}); err != nil {
				return err
			}
			if err := receive(); err != nil {
				return err
			}
			if mode == "guard" {
				// Simulate a shell ignoring a provider failure. Guard.Check must still veto the report.
				return exec.CommandContext(ctx, "/bin/sh", "-c", "/work/guard/claude || true").Run()
			}
			return errors.New("kill control was released")
		}
	}
	rec := &streamLog{Recorder: observe.New(), out: out}
	res := registry.Run(ctx, revision, observe.Measure(sc, rec), rec)
	if guard.Check(0) != 0 {
		res.Passed = false
		res.Failure = "unexpected provider access"
	}
	return out.Encode(frame{Result: &res})
}

type runtime struct {
	nativeStepRole string
	nativeByModel  map[string]string
	*fixture.World
	client *device.Client
	actors *actors
}

func (rt *runtime) start(ctx context.Context, rec journeys.Recorder, play script) error {
	return rt.open(ctx, rec, play, fixture.Start)
}

func (rt *runtime) open(
	ctx context.Context,
	rec journeys.Recorder,
	play script,
	start func(context.Context, journeys.Recorder) (*fixture.World, error),
) error {
	var err error
	rt.actors, err = listen(ctx, rt.instrument(rec, play))
	if err != nil {
		return err
	}
	rt.World, err = start(ctx, rec)
	if err != nil {
		return err
	}
	rt.client, err = device.New(rt.URL, "journey-device")
	if err != nil {
		return err
	}
	if err := rt.client.Register(ctx); err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "register", Phase: "end"})
	return nil
}

func (rt *runtime) close(ctx context.Context) error {
	var err error
	if rt.client != nil {
		rt.client.Close()
	}
	if rt.World != nil {
		err = errors.Join(err, rt.World.Close(ctx))
	}
	if rt.actors != nil {
		err = errors.Join(err, rt.actors.close())
	}
	return err
}

func receive() error {
	var b [1]byte
	if _, err := io.ReadFull(os.Stdin, b[:]); err != nil {
		return err
	}
	if b[0] != 1 {
		return errors.New("bad control input")
	}
	return nil
}

// Stream sanitized observations as they happen so an abrupt exit cannot
// erase the last useful event. The final snapshot is in recorder order.
type streamLog struct {
	journeys.Recorder
	out *json.Encoder
	mu  sync.Mutex
}

func (s *streamLog) Emit(e journeys.Event) journeys.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	e = s.Recorder.Emit(e)
	if err := s.out.Encode(frame{Event: &e}); err != nil {
		panic("lost journey supervisor")
	}
	return e
}

func executablePeer(name string) int {
	if _, err := respond(context.Background(), peer.Request{Harness: name, Args: os.Args[1:]}); err != nil {
		return 1
	}
	if name == "claude" && peer.ShortRole(os.Args[1:]) != "" {
		ctx := context.Background()
		if err := peer.Short(
			ctx,
			os.Args[1:],
			os.Stdin,
			os.Stdout,
			func(p peer.Request) error { _, err := respond(ctx, p); return err },
		); err != nil {
			return 1
		}
		return 0
	}
	if err := peer.Main(context.Background(), name, os.Stdin, os.Stdout, respond); err != nil {
		return 1
	}
	return 0
}

func (rt *runtime) startFleet(ctx context.Context, rec journeys.Recorder, play script) error {
	return rt.open(ctx, rec, play, fixture.StartFleet)
}

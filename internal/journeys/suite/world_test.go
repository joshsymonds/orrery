package suite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/device"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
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
	name := filepath.Base(os.Args[0])
	if name == "claude" || name == "codex" {
		if err := peer.Main(context.Background(), name, os.Stdin, os.Stdout, respond); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) != 4 || os.Args[1] != "world" || os.Getenv("HOME") != "/work/home" {
		os.Exit(2)
	}
	if err := world(os.Args[2], os.Args[3]); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func world(name, revision string) error {
	cases, err := selectCases(name, true)
	if err != nil || len(cases) != 1 {
		return errors.New("invalid child scenario")
	}
	if err := os.Setenv("ORRERY_JOURNEY_CHILD", "1"); err != nil {
		return err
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
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	res := registry.Run(ctx, revision, cases[0], observe.New())
	if guard.Check(0) != 0 {
		res.Passed = false
		res.Failure = "unexpected provider access"
	}
	return json.NewEncoder(os.Stdout).Encode(res)
}

type runtime struct {
	*fixture.World
	client *device.Client
	actors *actors
}

func (rt *runtime) start(ctx context.Context, rec journeys.Recorder, play script) error {
	var err error
	rt.actors, err = listen(ctx, play)
	if err != nil {
		return err
	}
	rt.World, err = fixture.Start(ctx, rec)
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
		err = rt.client.Close()
	}
	if rt.World != nil {
		err = errors.Join(err, rt.World.Close(ctx))
	}
	if rt.actors != nil {
		err = errors.Join(err, rt.actors.close())
	}
	return err
}

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/engine/capture"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// Only the command recorder sees ./... . Never run the repository race gate.
func TestSelectedPrerequisites(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []string
		pkg  string
		runs int
	}{
		{"sockets", []string{"selected-sockets"}, allGo, 1},
		{"budget", []string{"selected-budget"}, allGo, 1},
		{"both", []string{"selected-budget", "selected-sockets"}, hostPkg, 1},
		{"joint", []string{"selected-budget", "selected-race", "selected-sockets"}, allGo, 1},
		{"lint only", []string{"selected-lint"}, hostPkg, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newBatchFixture(t, selectedRecipe, tc.ids...)
			for i := range fx.req.Expected {
				fx.req.Expected[i].Packages = []string{tc.pkg}
			}
			fx.events = strings.Replace(passedHost, `"Action":"run"`, `"Action":"artifacts","Path":"/untrusted"`, 1)
			fx.events = strings.SplitN(passedHost, "\n", 2)[0] + "\n" + fx.events
			obs := fx.run(t)
			count := 0
			for _, args := range fx.calls {
				if !slices.Contains(args, "-race") {
					continue
				}
				count++
				if args[0] != "scripts/test-deadline.sh" || args[1] != "go" || args[2] != "test" ||
					args[len(args)-1] != tc.pkg ||
					!slices.Contains(args, "-count=1") ||
					!slices.Contains(args, "-artifacts") ||
					!slices.Contains(args, "-json") ||
					!slices.Contains(args, filepath.Join(fx.req.Root, "scripts/test-deadline.sh")) ||
					slices.Contains(args, "-coverpkg=./...") {
					t.Fatal(args)
				}
			}
			if count != tc.runs {
				t.Fatalf("got %d races, want %d", count, tc.runs)
			}
			if obs.Truncated || obs.GetExitCode() != 0 {
				t.Fatal(obs.Coverage.Gaps)
			}
			for _, id := range tc.ids {
				if m := wantGo(t, obs, id, goOK); m.Witness != id {
					t.Fatal(m)
				}
			}
			if !slices.Contains(tc.ids, "selected-race") && slices.Contains(obs.Coverage.Members, "selected-race") {
				t.Fatal("unrequested race received credit")
			}
			if count > 0 {
				raw, err := os.ReadFile(filepath.Join(fx.dir, "selected-race.jsonl"))
				if err != nil || string(raw) != fx.events {
					t.Fatal("lost raw event stream", err)
				}
			}
		})
	}
}

func TestSelectedPrerequisiteIntegrity(t *testing.T) {
	t.Run("incompatible", func(t *testing.T) {
		fx := newBatchFixture(t, selectedRecipe, "selected-sockets", "selected-race", "selected-budget")
		fx.req.Expected[0].Packages = []string{allGo}
		obs := fx.run(t)
		wantGo(t, obs, "selected-sockets", goMissing)
		wantGo(t, obs, "selected-race", goOK)
		wantGo(t, obs, "selected-budget", goOK)
	})
	t.Run("missing package scope", func(t *testing.T) {
		fx := newBatchFixture(t, selectedRecipe, "selected-budget")
		fx.req.Expected[0].Packages = nil
		wantGo(t, fx.run(t), "selected-budget", goMissing)
		if len(fx.calls) != 2 {
			t.Fatal(fx.calls)
		}
	})
	t.Run("independent names", func(t *testing.T) {
		fx := newBatchFixture(t, selectedRecipe, "selected-budget", "selected-sockets", "selected-race")
		fx.req.Expected[0].Tests = []string{"TestMissing"}
		fx.req.Expected[1].Tests = []string{"TestHostSeam"}
		fx.req.Expected[2].Tests = []string{"TestOther"}
		obs := fx.run(t)
		wantGo(t, obs, "selected-budget", goMissing)
		wantGo(t, obs, "selected-sockets", goOK)
		wantGo(t, obs, "selected-race", goMissing)
		if obs.GetExitCode() == 0 {
			t.Fatal("missing names passed")
		}
	})
	t.Run("failed race", func(t *testing.T) {
		fx := newBatchFixture(t, selectedRecipe, "selected-sockets", "selected-budget")
		fx.fail = true
		fx.events = strings.ReplaceAll(passedHost, `"pass"`, `"fail"`)
		fx.leak = true
		obs := fx.run(t)
		wantGo(t, obs, "test:"+hostPath+"/TestHostSeam", goFailed)
		wantGo(t, obs, "selected-sockets", goFailed)
		if obs.GetExitCode() == 0 || obs.Integrity != goMixed {
			t.Fatal("lost failure")
		}
	})
	t.Run("truncated", func(t *testing.T) {
		fx := newBatchFixture(t, selectedRecipe, "selected-sockets", "selected-budget")
		fx.events = passedHost + "{"
		obs := fx.run(t)
		if !obs.Truncated || obs.GetExitCode() == 0 {
			t.Fatal("lost truncation")
		}
		wantGo(t, obs, "selected-sockets", goMissing)
		wantGo(t, obs, "selected-budget", goMissing)
	})
}

func TestGoScratchIsolation(t *testing.T) {
	t.Setenv("TMPDIR", goScratch)
	clean := t.TempDir()
	if err := os.Chmod(clean, 0700); err != nil {
		t.Fatal(err)
	}
	dirty := t.TempDir()
	marker := filepath.Join(dirty, ".git")
	nested := filepath.Join(dirty, "child")
	for _, dir := range []string{marker, nested} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMPDIR", dirty)
	if err := capture.OutsideRepository(nested); err == nil || !strings.Contains(err.Error(), marker) {
		t.Fatalf("unexpected containment result %v", err)
	}
	checkReceiptContainment(t, clean, nested)
	fx := newBatchFixture(t, selectedRecipe, "selected-race")
	var temp string
	execute := func(ctx context.Context, cmd Command) error {
		for _, item := range cmd.Env {
			if dir, ok := strings.CutPrefix(item, "TMPDIR="); ok {
				if dir == "/tmp" || dir == dirty || temp != "" && dir != temp {
					t.Fatalf("unsafe or inconsistent TMPDIR: %q", dir)
				}
				if err := capture.OutsideRepository(dir); err != nil {
					t.Fatal(err)
				}
				temp = dir
			}
		}
		if temp == "" {
			return fmt.Errorf("missing TMPDIR")
		}
		return fx.execute(ctx, cmd)
	}
	res, err := goBatch(t.Context(), fx.req, fx.recipe, execute, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantGo(t, res.Observation, "selected-race", goOK)
	if _, err = os.Stat(marker); err != nil {
		t.Fatal(err)
	}
}

// Keep the projected deployment bytes identical. Only the directory
// ancestry differs between the two protected reads.
func checkReceiptContainment(t *testing.T, clean, dirty string) {
	t.Helper()
	ref := &enginev1.FleetScenarioRef{Version: fleetproof.Version, ScenarioId: "fixture"}
	tuple := &enginev1.ProofTuple{ScenarioSha256: strings.Repeat("a", 64)}
	data, err := proto.Marshal(tuple)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{clean, dirty} {
		if writeErr := os.WriteFile(filepath.Join(dir, "deployed-fixture.pb"), data, 0400); writeErr != nil {
			t.Fatal(writeErr)
		}
		reader := fleetproof.ReceiptReader{StateDir: dir}
		_, receiptErr := reader.Latest(t.Context())
		current, pinErr := reader.Current(t.Context(), ref)
		if dir == clean {
			if !errors.Is(receiptErr, fleetproof.ErrAbsent) || pinErr != nil || !proto.Equal(current, tuple) {
				t.Fatalf("clean storage: %v, %v", receiptErr, pinErr)
			}
		} else if receiptErr == nil || errors.Is(receiptErr, fleetproof.ErrAbsent) || pinErr == nil {
			t.Fatalf("marker ignored: %v, %v", receiptErr, pinErr)
		}
	}
}

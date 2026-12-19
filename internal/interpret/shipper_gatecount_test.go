package interpret

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// Run the fixture command synchronously in the admitted checkout. Only the
// detached holder is replaced, so the test needs no installed Orrery binary.
type shipmentGateHost struct{ hostexec.Host }

func (shipmentGateHost) Launch(ctx context.Context, l hostexec.Launch) (hostexec.Held, error) {
	if l.Path != "/bin/sh" {
		return nil, fmt.Errorf("unexpected shipment command %q", l.Path)
	}
	ctx, cancel := context.WithTimeout(ctx, l.Limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, l.Path, l.Args...)
	cmd.Dir, cmd.Env = l.Dir, l.Env
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("run shipment gate: %w", err)
	}
	return shipmentGateExit{Reason: hostexec.ReasonExited, Stdout: string(out), StdoutBytes: int64(len(out))}, nil
}

type shipmentGateExit hostexec.Exit

func (e shipmentGateExit) Exit() (hostexec.Exit, bool) { return hostexec.Exit(e), true }
func (shipmentGateExit) Wait() error                   { return nil }
func (shipmentGateExit) Detach() error                 { return nil }

func shipmentGateChecks(t *testing.T, w *releaseWorld, log string) *enginehost.NodeChecks {
	t.Helper()
	nodeWrite(t, w.state, "orrery/pools.toml", `[pools.lint]
host = "local"
cap = 2
members = ["one", "two"]
wake = ["true"]
wake_limit = 60
status = ["true"]
status_limit = 60
admit = ["true"]
admit_limit = 60
`)
	env := []string{"PATH=" + os.Getenv("PATH"), "XDG_CONFIG_HOME=" + w.state, "GATE_LOG=" + log}
	broker := grants.NewBroker(grants.Config{Store: w.s, Host: "local", Environ: env})
	t.Cleanup(broker.Close)
	checks := enginehost.NewNodeChecks(enginehost.NodeChecksConfig{
		Store: w.s, Pools: broker, Environ: env, StateDir: w.state, GateStateDir: w.state,
		Hosts: hostexec.Map{"": shipmentGateHost{hostexec.NewLocal()}},
	})
	t.Cleanup(checks.Close)
	checks.SetReleaseFence(w.runner.releaseLaunch)
	return checks
}

func shipmentGateReceipt(
	t *testing.T,
	w *releaseWorld,
	checks *enginehost.NodeChecks,
	id, file string,
) store.NodeCheck {
	t.Helper()
	flow := w.flowOf(id)
	if len(flow.Checks) != 1 || !store.IsOrdinaryMergeCheck(flow.Checks[0]) {
		t.Fatalf("%s checks %+v: %s", id, flow.Checks, w.logs)
	}
	want := flow.Checks[0]
	if _, err := checks.Await(t.Context(), want.ID); err != nil {
		t.Fatal(err)
	}
	flow = w.flowOf(id)
	got, err := flow.MergeReceipt(want)
	if err != nil || got.Epic != id || got.Gate != integrateDoneGate || got.Stdout != file+"\n" {
		t.Fatalf("%s receipt %+v: %v", id, flow.Checks, err)
	}
	return got
}

// Measure today's cost below NodeChecks.Run. The same policy on the same
// combined commit still produces a separate admitted receipt per Change.
// Any future sharing must retain both authorizations and distinguish inputs.
func TestShipperDoneGateExecutions(t *testing.T) {
	for _, tc := range []struct{ name, peerFile string }{
		{"same-policy", "first.txt"},
		{"different-input", "second.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, _, first, second := shippingPair(t)
			log := filepath.Join(w.state, "executions")
			checks := shipmentGateChecks(t, w, log)
			w.runner.checks = checks
			const file = "first.txt"
			for id, input := range map[string]string{runEpic: file, releaseSecondEpic: tc.peerFile} {
				const script = `set -e
git ls-files --error-unmatch "$1"
head=$(git rev-parse HEAD)
printf '%s %s\n' "$head" "$1" >> "$GATE_LOG"`
				argv, err := json.Marshal([]string{"/bin/sh", "-c", script, "lint", input})
				if err != nil {
					t.Fatal(err)
				}
				execStoreFile(
					t,
					w.path,
					"UPDATE epic_gates SET argv=$1 WHERE epic=$2 AND name=$3",
					string(argv),
					id,
					integrateDoneGate,
				)
			}
			chooseShipment(t, w, 0, runEpic, releaseSecondEpic)
			publisher := shipmentGateReceipt(t, w, checks, runEpic, file)
			peer := shipmentGateReceipt(t, w, checks, releaseSecondEpic, tc.peerFile)
			head := publisher.Revision
			if head != peer.Revision || !containsCommit(t, w.repo, first, head) ||
				!containsCommit(t, w.repo, second, head) {
				t.Fatalf("expected both contributions on one commit, got %s and %s", head, peer.Revision)
			}
			if slices.Equal(publisher.Argv, peer.Argv) != (file == tc.peerFile) {
				t.Fatalf("unexpected gate inputs %q and %q", publisher.Argv, peer.Argv)
			}
			flow := w.flowOf(releaseSecondEpic)
			flow.Checks = []store.NodeCheck{publisher}
			if _, err := flow.MergeReceipt(peer); err == nil {
				t.Fatal("publisher receipt satisfied peer gate")
			}

			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			runs := strings.Split(strings.TrimSpace(string(data)), "\n")
			slices.Sort(runs)
			want := []string{head + " " + file, head + " " + tc.peerFile}
			if !slices.Equal(runs, want) {
				t.Fatalf("physical executions %q, want %q", runs, want)
			}
		})
	}
}

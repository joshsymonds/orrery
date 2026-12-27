package integration_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Exercise only the site's plan and authority commands. The inventory contains absolute
// command paths, so block process launches and network access even outside PATH.
const runFleetSite = `
import json, os, runpy, subprocess, sys

def guard(event, args):
    if event.startswith(("subprocess.", "socket.", "os.exec", "os.spawn", "os.posix_spawn", "os.system", "os.fork")):
        raise RuntimeError("unexpected live operation: " + event)

sys.addaudithook(guard)
sys.argv = sys.argv[1:]
if sys.argv[1] == "supervise":
    calls = []
    def scripted(argv, **kwargs):
        assert os.environ["PATH"] == "/run/current-system/sw/bin"
        assert os.environ["XDG_RUNTIME_DIR"] == "/run/user/" + str(os.getuid())
        calls.append(argv)
        return subprocess.CompletedProcess(argv, 0, stdout='{"outcome":"passed"}')
    subprocess.run = scripted
runpy.run_path(sys.argv[0], run_name="__main__")
if sys.argv[1] == "supervise":
    assert calls[0][1] == "supervise" and len(calls) == 2
    assert calls[1][0].endswith("/systemd-run") and "--user" in calls[1] and "follow" in calls[1]
    assert calls[1][-4:] == ["--operation", "controller-switch", "--rollout", "rollout-gnomon"]
    assert calls[0][3] == calls[1][calls[1].index("--plan")+1]
if sys.argv[1] == "plan":
    with open("plan.json") as f:
        plan = json.load(f)
    # Preserve the emitted order across the Go JSON boundary.
    plan["hosts"] = list(plan["hosts"])
    print(json.dumps(plan))
`

func (site *fleetSite) runSite(t *testing.T, input fields, refusal string, args ...string) []byte {
	t.Helper()
	helper, err := filepath.Abs("../../.orrery/helpers/fleet/orrery-site")
	if err != nil {
		t.Fatal(err)
	}
	argv := append([]string{"-ISB", "-c", runFleetSite, helper}, args...)
	cmd := site.command(t, "ultraviolet", "python3", argv...)
	cmd.Dir = site.dir
	cmd.Env = append(cmd.Env, "PATH="+site.path("home"))
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stdin = bytes.NewReader(data)
	}
	out, err := cmd.CombinedOutput()
	if refusal == "" {
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	} else if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 ||
		!strings.Contains(string(out), refusal) {
		t.Fatalf("%v: got %v, %q, want exit 1 with output containing %q", args, err, out, refusal)
	}
	return out
}

func TestDeliveryFleetOnlineSite(t *testing.T) {
	// The operator supplies the frozen online audience in rollout order.
	for name, members := range map[string][]string{
		"all online":         {"vermissian", "gnomon", "ultraviolet"},
		"Vermissian offline": {"gnomon", "ultraviolet"},
	} {
		t.Run(name, func(t *testing.T) {
			site := &fleetSite{dir: t.TempDir()}
			site.mkdir(t, "home")

			const controller = "ultraviolet"
			const pkg, hash = "/nix/store/example-orrery", "sha256-example"
			revision := fleetRevision("a")
			args := []string{"plan", ".", "release-7", revision, pkg, hash}
			out := site.runSite(t, nil, "", slices.Concat(args, members)...)
			var plan struct {
				Hosts              []string
				Controller, Canary string
				Canaries           map[string]struct{ After []string }
			}
			if err := json.Unmarshal(out, &plan); err != nil {
				t.Fatalf("plan: %v\n%s", err, out)
			}
			if !slices.Equal(plan.Hosts, members) || plan.Controller != controller || plan.Canary != members[0] {
				t.Fatalf("want %v, canary %s, controller %s, got %+v", members, members[0], controller, plan)
			}
			others := members[1 : len(members)-1]
			if len(plan.Canaries) != len(others) {
				t.Fatalf("unexpected predecessors for %v: %v", members, plan.Canaries)
			}
			for _, host := range others {
				if !slices.Equal(plan.Canaries[host].After, members[:1]) {
					t.Fatalf("%s must follow %s, got %v", host, members[0], plan.Canaries)
				}
			}

			prep := fleetAnswer{Previous: "/system/one", Desired: "/system/two",
				Package: fields{"path": pkg, "revision": revision, "narHash": hash}}
			prep.Diff.Digest = "sha256:example"
			op := site.operation(controller, "switch-controller", prep, fleetHealthy)
			after := make([]fields, 0, len(members)-1)
			for _, host := range members[:len(members)-1] {
				after = append(after, fields{"host": host, "operation": "switch-" + host})
			}
			op["after"] = after
			op["watch"] = fields{"host": members[0], "id": fleetWatch(op)}
			site.runSite(t, op, "", "authority", ".", controller)
			t.Run("missing watch", func(t *testing.T) {
				request := maps.Clone(op)
				delete(request, "watch")
				site.runSite(t, request, "independent watch", "authority", ".", controller)
			})
			t.Run("wrong revision", func(t *testing.T) {
				request := maps.Clone(op)
				request["package"] = fields{"path": pkg, "revision": fleetRevision("b"), "narHash": hash}
				site.runSite(t, request, "staged rollout", "authority", ".", controller)
			})
		})
	}
}

func TestStandingFleetSite(t *testing.T) {
	t.Parallel()
	site := &fleetSite{dir: t.TempDir()}
	site.mkdir(t, "home")
	site.runSite(t, nil, "", "standing", ".")
	// Same host installation, different rollout and watch. No root-owned release file.
	for _, watch := range []string{"vermissian", "gnomon"} {
		op := fields{"host": "ultraviolet", "rollout": "rollout-" + watch, "after": []fields{{"host": watch}}}
		site.runSite(t, op, "independent watch", "check", ".", "ultraviolet")
		op["watch"] = fields{"host": watch}
		site.runSite(t, op, "", "check", ".", "ultraviolet")
		site.runSite(
			t,
			nil,
			"",
			"snapshot",
			".",
			"rollout-"+watch,
			fleetRevision("a"),
			"/store/pkg",
			"sha256-value",
			watch,
			"ultraviolet",
		)
		site.runSite(
			t,
			nil,
			"already",
			"snapshot",
			".",
			"rollout-"+watch,
			fleetRevision("b"),
			"/store/other",
			"sha256-other",
			watch,
			"ultraviolet",
		)
	}
	site.runSite(
		t,
		fields{"host": "ultraviolet", "phase": "health", "operation": "controller-switch", "rollout": "rollout-gnomon"},
		"",
		"supervise",
		".",
	)
}

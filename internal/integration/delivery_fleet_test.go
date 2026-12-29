package integration_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Two disposable hosts share one simulated binary cache. The canary runs a node. The controller's host runs the service
// whose replacement everything here protects. Each host has its own directory, and each process of a host can be killed
// alone. scripts/delivery/fleet/testdata/sim.sh stands in for Nix, Attic, systemd and ssh, and logs every effect.
const (
	fleetCanary     = "canary"
	fleetController = "controller"
	fleetWaits      = 75
	fleetStops      = 3
)

type fleetSite struct {
	dir, tool, config, sim string
	settings               map[string]fields
}

type fleetCheck struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
	Detail  string `json:"detail"`
}

type fleetTransition struct {
	Outcome     string       `json:"outcome"`
	Reason      string       `json:"reason"`
	Published   bool         `json:"published"`
	Reconciled  bool         `json:"reconciled"`
	PreExisting bool         `json:"preExisting"`
	Activations int          `json:"activations"`
	Exit        *int         `json:"exit"`
	Health      string       `json:"health"`
	Checks      []fleetCheck `json:"checks"`
	Deadline    int64        `json:"deadline"`
	Window      int          `json:"window"`
	Settled     int64        `json:"settled"`
}

// fleetAnswer has the fields that the journeys read from any command's answer.
type fleetAnswer struct {
	Code        int              `json:"-"`
	Outcome     string           `json:"outcome"`
	Reason      string           `json:"reason"`
	Built       bool             `json:"built"`
	Reused      bool             `json:"reused"`
	Previous    string           `json:"previous"`
	Desired     string           `json:"desired"`
	Package     fields           `json:"package"`
	Switch      *fleetTransition `json:"switch"`
	Restoration *fleetTransition `json:"restoration"`
	// Earlier has the results that a later decision replaced.
	Earlier    []fleetTransition `json:"earlier"`
	Supervised bool              `json:"supervised"`
	Running    bool              `json:"running"`
	AtRisk     []string          `json:"atRisk"`
	Diff       struct {
		Digest     string   `json:"digest"`
		Unexpected []string `json:"unexpected"`
	} `json:"diff"`
	Notification *struct {
		ID        string `json:"id"`
		Delivered bool   `json:"delivered"`
		Receipt   string `json:"receipt"`
	} `json:"notification"`
	Now *struct {
		System  string `json:"system"`
		Profile string `json:"profile"`
		Package string `json:"package"`
		Healthy bool   `json:"healthy"`
	} `json:"now"`
}

func newFleetSite(t *testing.T) *fleetSite {
	t.Helper()
	return newFleetSiteOf(t, fleetCanary, fleetController)
}

func newFleetSiteOf(t *testing.T, canary, controller string, other ...string) *fleetSite {
	t.Helper()
	tool, err := fleetTool()
	if err != nil {
		t.Fatal(err)
	}
	return newFleetSiteWithTool(t, tool, canary, controller, other...)
}

func newFleetSiteWithTool(t *testing.T, tool, canary, controller string, other ...string) *fleetSite {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile("../../scripts/delivery/fleet/testdata/sim.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := &fleetSite{dir: dir, tool: tool, config: filepath.Join(dir, "fleet.json"), sim: filepath.Join(dir, "sim")}
	header := fmt.Sprintf("#!%s\nsite=%q\n", bash, dir)
	if err = os.WriteFile(s.sim, append([]byte(header), program...), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"store", "cache", "flake", "guard", "home"} {
		s.mkdir(t, sub)
	}
	trip := fmt.Sprintf("#!%s\necho \"$0 $*\" >> %q\nexit 97\n", bash, s.path("escaped"))
	for _, name := range fleetLive() {
		if err = os.WriteFile(s.path("guard", name), []byte(trip), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s.settings = map[string]fields{}
	for _, host := range append([]string{canary, controller}, other...) {
		s.mkdir(t, host, "valid")
		s.mkdir(t, host, "state", "holds")
		s.write(t, "0", host, "pid")
		s.write(t, "9", host, "allow")
		s.write(t, "schema-1", host, "schema")
		s.settings[host] = fields{
			"platform": "x86_64-linux", "reach": []string{s.sim, "reach", host},
			"state":   filepath.Join(dir, host, "state"),
			"profile": filepath.Join(dir, host, "profile"),
			"current": filepath.Join(dir, host, "current"),
			"nix":     []string{s.sim, "nix"}, "setProfile": []string{s.sim, "profile"},
			"cache":       fields{"url": "sim://cache", "push": []string{s.sim, "push"}},
			"launch":      []string{s.sim, "launch"},
			"authority":   []string{s.sim, "authority"},
			"storage":     []string{s.sim, "storage"},
			"services":    []fields{{"name": "vadad", "pid": []string{s.sim, "pid"}, "exe": "bin/vadad"}},
			"probes":      []fields{{"name": "remote", "argv": []string{s.sim, "probe"}, "baseline": true}},
			"package":     host + ".vada",
			"system":      host + ".toplevel",
			"expect":      []string{"vada", "vadad.service"},
			"controller":  host == controller,
			"pollMillis":  fleetPoll.Milliseconds(),
			"graceMillis": 200,
			"receiver":    []string{s.sim, "receive"},
			"inbox":       []string{s.sim, "inbox"},
		}
	}
	s.configure(t)
	t.Cleanup(func() {
		s.stop(t)
		if calls := s.escaped(t); calls != "" {
			t.Errorf("the journey called a live program:\n%s", calls)
		}
	})
	for host := range s.settings {
		s.provision(t, host)
	}
	return s
}

// fleetLive names the programs through which a journey could reach a real store, cache, host or service manager. Each is
// shadowed by one that records the call and fails.
func fleetLive() []string {
	return []string{
		"nix", "nix-build", "nix-env", "nix-store", "nix-copy-closure", "nixos-rebuild", "attic", "ssh", "curl",
		"systemctl", "systemd-run", "sudo", "runuser", "psql",
	}
}

// command prepares a process of a host. It inherits nothing from the developer's environment: no login, agent, Nix
// settings or home directory. The address of the Nix daemon, whose build hook uploads to a real cache, leads nowhere.
func (s *fleetSite) command(t *testing.T, host, name string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Env = []string{
		"SIM_HOST=" + host, "PATH=" + s.path("guard") + ":" + os.Getenv("PATH"), "HOME=" + s.path("home"),
		"TMPDIR=" + s.path("home"), "NIX_REMOTE=unix://" + s.path("no-daemon"),
		"NIX_CONFIG=post-build-hook =",
	}
	return cmd
}

func (s *fleetSite) escaped(t *testing.T) string {
	t.Helper()
	calls, err := os.ReadFile(s.path("escaped"))
	if err != nil && !os.IsNotExist(err) {
		t.Error(err)
	}
	return string(calls)
}

// provision starts a host's supervisor service, as the owner does once and apart from any controller.
func (s *fleetSite) provision(t *testing.T, host string) {
	t.Helper()
	if err := syscall.Mkfifo(s.path(host, "requests"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := s.command(t, host, s.sim, "service")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Wait() })
	s.appears(t, host, "service")
}

// stop ends every process of the site, so that none outlives its directory.
func (s *fleetSite) stop(t *testing.T) {
	t.Helper()
	procs, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Error(err)
	}
	for _, name := range procs {
		line, readErr := os.ReadFile(name)
		pid, numErr := strconv.Atoi(strings.Split(name, "/")[2])
		exe, _ := os.Readlink(filepath.Join(filepath.Dir(name), "exe"))
		if readErr == nil && numErr == nil && pid != os.Getpid() &&
			(bytes.Contains(line, []byte(s.dir)) || strings.HasPrefix(exe, s.dir)) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

func (s *fleetSite) configure(t *testing.T) {
	t.Helper()
	data, err := json.Marshal(fields{"hosts": s.settings})
	if err != nil {
		t.Fatal(err)
	}
	s.write(t, string(data), "fleet.json")
}

func (s *fleetSite) path(parts ...string) string {
	return filepath.Join(append([]string{s.dir}, parts...)...)
}

func (s *fleetSite) mkdir(t *testing.T, parts ...string) {
	t.Helper()
	if err := os.MkdirAll(s.path(parts...), 0o700); err != nil {
		t.Fatal(err)
	}
}

func (s *fleetSite) write(t *testing.T, text string, parts ...string) {
	t.Helper()
	if err := os.WriteFile(s.path(parts...), []byte(text+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s *fleetSite) remove(t *testing.T, parts ...string) {
	t.Helper()
	if err := os.Remove(s.path(parts...)); err != nil {
		t.Fatal(err)
	}
}

func fleetRevision(version string) string { return strings.Repeat(version, 40)[:40] }
func fleetConfig(version string) string   { return "sim:config/" + fleetRevision(version) }

// add puts a version of the package and the system of each host that contains it into the simulated store. Its
// configuration revision evaluates to them. Nothing is valid on a host until it is built or fetched there.
func (s *fleetSite) add(t *testing.T, version string) {
	t.Helper()
	pkg := s.path("store", "vada-"+version)
	for _, dir := range []string{"bin", "share/vada"} {
		s.mkdir(t, "store", "vada-"+version, dir)
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile(sleep)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(pkg, "bin/vadad"), program, 0o700); err != nil {
		t.Fatal(err)
	}
	s.write(t, fleetRevision(version), "store", "vada-"+version, "share/vada/commit")
	s.write(t, "sha256-vada-"+version, "store", "vada-"+version, "nar")
	for host := range s.settings {
		name := "nixos-" + host + "-" + version
		s.mkdir(t, "store", name, "bin")
		script := fmt.Sprintf("#!/bin/sh\nexec %q activate %q \"$1\"\n", s.sim, s.path("store", name))
		if err = os.WriteFile(s.path("store", name, "bin/switch-to-configuration"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		s.write(t, pkg, "store", name, "package")
		s.write(t, pkg+"\n"+s.path("store", name), "store", name, "closure")
		s.write(t, "sha256-"+name, "store", name, "nar")
		s.write(t, "vada: +1.0 KiB", "store", name, "diff")
		s.write(t, "would restart the following units: vadad.service", "store", name, "units")
		s.evaluates(t, version, host, version)
	}
}

// evaluates makes a configuration revision give a host the system with the given version.
func (s *fleetSite) evaluates(t *testing.T, config, host, version string) {
	t.Helper()
	base := strings.NewReplacer("/", "_", "#", "_", ":", "_").Replace(fleetConfig(config) + "#" + host)
	s.write(t, s.path("store", "vada-"+version), "flake", base+".vada.outPath")
	s.write(t, s.path("store", "nixos-"+host+"-"+version), "flake", base+".toplevel.outPath")
}

// place makes a version the system of both hosts without starting anything.
func (s *fleetSite) place(t *testing.T, version string) {
	t.Helper()
	for host := range s.settings {
		system := s.path("store", "nixos-"+host+"-"+version)
		for _, path := range []string{system, s.path("store", "vada-"+version)} {
			nar, err := os.ReadFile(filepath.Join(path, "nar"))
			if err != nil {
				t.Fatal(err)
			}
			s.write(t, strings.TrimSpace(string(nar)), host, "valid", filepath.Base(path))
		}
		for _, link := range []string{"profile", "current"} {
			if err := os.Symlink(system, s.path(host, link)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// install makes a version the running system of both hosts, outside the helper.
func (s *fleetSite) install(t *testing.T, version string) {
	t.Helper()
	s.place(t, version)
	for host := range s.settings {
		cmd := s.command(t, host, s.sim, "start", s.path("store", "vada-"+version))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("start the service on %s: %v\n%s", host, err, out)
		}
		s.until(t, host, func(a fleetAnswer) bool { return a.Now != nil && a.Now.Healthy }, "observe")
	}
}

// restart replaces the canary's service process by hand with one of the given version.
func (s *fleetSite) restart(t *testing.T, version string) {
	t.Helper()
	pkg := s.path("store", "vada-"+version)
	if out, err := s.command(t, fleetCanary, s.sim, "start", pkg).CombinedOutput(); err != nil {
		t.Fatalf("restart the service on the canary: %v\n%s", err, out)
	}
	s.until(t, fleetCanary, func(a fleetAnswer) bool { return a.Now != nil && a.Now.Package == pkg }, "observe")
}

// run runs one command of the helper on a host, as that host's own operator would.
func (s *fleetSite) run(t *testing.T, host string, input any, args ...string) fleetAnswer {
	t.Helper()
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd := s.command(t, host, s.tool, append([]string{"--config", s.config, "--host", host}, args...)...)
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	answer := fleetAnswer{Code: cmd.ProcessState.ExitCode()}
	if err = json.Unmarshal(out, &answer); err != nil {
		t.Fatalf("%s on %s exited with %d and answered %q: %s", args, host, answer.Code, out, &stderr)
	}
	return answer
}

const fleetPoll = 100 * time.Millisecond

func (s *fleetSite) until(
	t *testing.T, host string, ready func(fleetAnswer) bool, args ...string,
) fleetAnswer {
	t.Helper()
	tick := time.NewTicker(fleetPoll)
	defer tick.Stop()
	for {
		if answer := s.run(t, host, nil, args...); ready(answer) {
			return answer
		}
		select {
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-tick.C:
		}
	}
}

// settled waits for an operation's outcome.
func (s *fleetSite) settled(t *testing.T, host, id string) fleetAnswer {
	t.Helper()
	return s.until(t, host, func(a fleetAnswer) bool { return a.Outcome != "running" }, "status", id)
}

func (s *fleetSite) appears(t *testing.T, parts ...string) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(s.path(parts...)); err == nil {
			return
		}
		select {
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-tick.C:
		}
	}
}

// effects counts the logged effects that begin with prefix.
func (s *fleetSite) effects(t *testing.T, prefix string) int {
	t.Helper()
	data, err := os.ReadFile(s.path("log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count("\n"+string(data), "\n"+prefix)
}

func (s *fleetSite) wantEffects(t *testing.T, want map[string]int) {
	t.Helper()
	for prefix, count := range want {
		if got := s.effects(t, prefix); got != count {
			t.Errorf("%d effects %q, want %d", got, prefix, count)
		}
	}
}

func (s *fleetSite) received(t *testing.T, kind string) []fields {
	t.Helper()
	data, err := os.ReadFile(s.path("received"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []fields
	for line := range strings.Lines(string(data)) {
		var message fields
		if err = json.Unmarshal([]byte(line), &message); err != nil {
			t.Fatal(err)
		}
		if message["kind"] == kind {
			out = append(out, message)
		}
	}
	return out
}

func (a fleetAnswer) want(t *testing.T, outcome string, code int) fleetAnswer {
	t.Helper()
	if a.Outcome != outcome || a.Code != code {
		t.Fatalf("outcome %q with exit %d (%s), want %q with %d: %+v", a.Outcome, a.Code, a.Reason, outcome, code, a)
	}
	return a
}

// because requires the reason to say what stopped the operation.
func (a fleetAnswer) because(t *testing.T, text string) fleetAnswer {
	t.Helper()
	if !strings.Contains(a.Reason, text) {
		t.Fatalf("reason %q does not mention %q", a.Reason, text)
	}
	return a
}

// publish and prepare work on version 2, which every journey ships.
func (s *fleetSite) publish(t *testing.T) fleetAnswer {
	t.Helper()
	return s.run(
		t,
		fleetCanary,
		fields{
			"configRef": fleetConfig("2"),
			"revision":  fleetRevision("2"),
			"permit":    fleetPermit("publish"),
		},
		"package",
	)
}

func (s *fleetSite) prepare(t *testing.T, host string, pkg, extra fields) fleetAnswer {
	t.Helper()
	input := fields{"configRef": fleetConfig("2"), "package": pkg}
	maps.Copy(input, extra)
	return s.run(t, host, input, "prepare")
}

func fleetPermit(id string) fields {
	return fields{"id": id, "expires": time.Now().Add(time.Hour).UnixMilli()}
}

// operation is an authorized switch of a prepared host. The controller's host is supervised by its owner unless a
// journey arms a watch.
func (s *fleetSite) operation(host, id string, prep fleetAnswer, within time.Duration) fields {
	op := fields{
		"id": id, "rollout": "release-7", "incident": "release-7/" + host, "host": host,
		"package": prep.Package, "previous": prep.Previous, "desired": prep.Desired, "diff": prep.Diff.Digest,
		"deadline": time.Now().Add(within).UnixMilli(), "permit": fleetPermit("owner-publish"),
	}
	if host == fleetController {
		op["supervised"] = "owner-present"
	}
	return op
}

// ready installs version 1, then builds version 2 once and prepares both hosts.
func (s *fleetSite) ready(t *testing.T) (canary, controller fleetAnswer) {
	t.Helper()
	s.add(t, "1")
	s.add(t, "2")
	s.install(t, "1")
	pkg := s.publish(t).want(t, "ready", 0)
	return s.prepare(t, fleetCanary, pkg.Package, nil).want(t, "ready", 0),
		s.prepare(t, fleetController, pkg.Package, nil).want(t, "ready", 0)
}

const (
	fleetHealthy = time.Minute
	// fleetExpires is the deadline of a switch that must run out of time after its write, also on a loaded machine.
	fleetExpires = 8 * time.Second
)

// restores is a permit to put back the version before, for exactly this switch.
func fleetRestores(op fields, storage ...string) fields {
	return fields{
		"permit": fleetPermit("owner-rollback"), "from": op["desired"], "to": op["previous"],
		"storage": storage, "seconds": 60,
	}
}

// crash kills the supervisor and everything it started, as a restart of the host would.
func (s *fleetSite) crash(t *testing.T, host, id string) {
	t.Helper()
	s.until(t, host, func(a fleetAnswer) bool {
		if a.Outcome != "running" {
			t.Fatalf("%s was %s before the crash: %s", id, a.Outcome, a.Reason)
		}
		_, err := os.Stat(s.path(host, "paused"))
		return err == nil
	}, "status", id)
	s.kill(t, host, "supervise", id)
	s.remove(t, host, "paused")
	// The kernel ends the group's processes one after another. Any of them can still hold the operation.
	s.until(t, host, func(a fleetAnswer) bool { return !a.Supervised }, "status", id)
}

// kill ends one of this site's loops with everything it started. Another run on this machine can use the same IDs.
func (s *fleetSite) kill(t *testing.T, host, command, id string) {
	t.Helper()
	procs, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range procs {
		line, readErr := os.ReadFile(name)
		if readErr != nil || !bytes.Contains(line, []byte(s.config)) ||
			!bytes.Contains(line, []byte("\x00"+host+"\x00"+command+"\x00"+id+"\x00")) {
			continue
		}
		pid, numErr := strconv.Atoi(strings.Split(name, "/")[2])
		if numErr != nil {
			t.Fatal(numErr)
		}
		if err = syscall.Kill(-pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("no %s of %s on %s", command, id, host)
}

// fleetTool builds the project's fleet helper once. Each journey runs it as separate processes on its own hosts.
//
//nolint:gochecknoglobals // One build serves every parallel journey.
var fleetTool = sync.OnceValues(func() (string, error) {
	tool := filepath.Join(os.Getenv(binDirEnv), "vada-fleet")
	out, err := exec.Command("go", "build", "-o", tool, "../../scripts/delivery/fleet").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("build the fleet helper: %w\n%s", err, out)
	}
	return tool, nil
})

func TestDeliveryFleetSingleton(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	canary, controller := s.ready(t)
	first := s.operation(fleetCanary, "op-canary", canary, fleetHealthy)
	s.run(t, fleetCanary, first, "switch")
	s.settled(t, fleetCanary, "op-canary").want(t, "healthy", 0)

	second := s.operation(fleetController, "op-controller", controller, fleetHealthy)
	second["after"] = []fields{{"host": fleetCanary, "operation": "op-canary"}}
	s.arm(t, second).want(t, "armed", 0)
	s.run(t, fleetController, second, "switch")
	done := s.settled(t, fleetController, "op-controller").want(t, "healthy", 0)
	if !done.Switch.Published || done.Switch.Activations != 1 || !done.Now.Healthy {
		t.Errorf("the receipt does not establish one healthy switch: %+v", done.Switch)
	}
	s.until(
		t,
		fleetCanary,
		func(a fleetAnswer) bool { return a.Outcome == "disarmed" },
		"watch-status",
		fleetWatch(second),
	)
	if alerts := s.received(t, "alert"); len(alerts) != 0 {
		t.Errorf("a healthy switch paged the owner: %v", alerts)
	}

	// Every request is repeated, as after a lost reply. The receipts come back and nothing is done again.
	if again := s.publish(t).want(t, "ready", 0); again.Built {
		t.Error("the package was built again")
	}
	if again := s.prepare(t, fleetCanary, canary.Package, nil); again.Outcome != "installed" {
		t.Error("the canary was prepared again")
	}
	s.run(t, fleetCanary, first, "switch").want(t, "healthy", 0)
	s.run(t, fleetController, second, "switch").want(t, "healthy", 0)
	s.run(t, fleetController, nil, "recover", "op-controller").want(t, "healthy", 0)
	s.wantEffects(t, map[string]int{
		"build canary vada-2": 1, "build controller vada-2": 0, "fetch controller vada-2": 1, "push ": 1,
		"build canary nixos": 1, "build controller nixos": 1,
		"switch canary": 1, "switch controller": 1,
	})
	// The same operation ID cannot stand for something else.
	second["desired"] = second["previous"]
	s.run(t, fleetController, second, "switch").want(t, "refused", fleetStops).because(t, "another request")
}

func TestDeliveryFleetAuthority(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	canary, _ := s.ready(t)
	// Never permitted, permitted until the intent is saved, and held after the intent is saved.
	s.write(t, "0", fleetCanary, "allow")
	s.run(t, fleetCanary, s.operation(fleetCanary, "op-denied", canary, fleetHealthy), "switch")
	s.settled(t, fleetCanary, "op-denied").want(t, "refused", fleetStops).because(t, "the grant has ended")
	s.write(t, "1", fleetCanary, "allow")
	s.run(t, fleetCanary, s.operation(fleetCanary, "op-ended", canary, fleetHealthy), "switch")
	s.settled(t, fleetCanary, "op-ended").want(t, "refused", fleetStops).because(t, "the grant has ended")
	s.write(t, "9", fleetCanary, "allow")
	s.write(t, "", fleetCanary, "hold-after-ask")
	s.run(t, fleetCanary, s.operation(fleetCanary, "op-held", canary, fleetHealthy), "switch")
	held := s.settled(t, fleetCanary, "op-held").want(t, "refused", fleetStops).because(t, "hold")
	if held.Switch.Published || held.Switch.Activations != 0 {
		t.Errorf("a held switch reports an effect: %+v", held.Switch)
	}
	// A host without an authority command never switches.
	s.remove(t, fleetCanary, "hold-after-ask")
	s.run(t, fleetCanary, nil, "unhold", "owner").want(t, "released", 0)
	authority := s.settings[fleetCanary]["authority"]
	delete(s.settings[fleetCanary], "authority")
	s.configure(t)
	s.run(t, fleetCanary, s.operation(fleetCanary, "op-unbound", canary, fleetHealthy), "switch")
	s.settled(t, fleetCanary, "op-unbound").want(t, "refused", fleetStops).because(t, "authority")
	s.wantEffects(t, map[string]int{"switch": 0})
	// Control: with the binding back and no hold, the same request runs.
	s.settings[fleetCanary]["authority"] = authority
	s.configure(t)
	retry := s.operation(fleetCanary, "op-unbound", canary, fleetHealthy)
	retry["incident"] = "release-7/canary-retry"
	s.run(t, fleetCanary, retry, "switch")
	s.settled(t, fleetCanary, "op-unbound").want(t, "healthy", 0)
	look := fields{"id": "fresh", "action": "verify", "deadline": time.Now().Add(fleetHealthy).UnixMilli()}
	s.run(t, fleetCanary, look, "recover", "op-unbound")
	if got := s.settled(t, fleetCanary, "op-unbound").want(t, "healthy", 0); got.Switch.Window != 2 {
		t.Errorf("verify after retry asked window %d, want 2", got.Switch.Window)
	}
	s.wantEffects(t, map[string]int{"switch canary": 1})
}

// TestDeliveryFleetQueuedPermit holds a second request behind the first until its permit has expired.
func TestDeliveryFleetQueuedPermit(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	canary, _ := s.ready(t)
	s.write(t, "", fleetCanary, "pause-early")
	s.run(t, fleetCanary, s.operation(fleetCanary, "op-first", canary, fleetHealthy), "switch")
	s.appears(t, fleetCanary, "paused")
	queued := s.operation(fleetCanary, "op-queued", canary, fleetHealthy)
	expires := time.Now().Add(3 * time.Second)
	queued["permit"] = fields{"id": "short", "expires": expires.UnixMilli()}
	s.run(t, fleetCanary, queued, "switch").want(t, "running", fleetWaits)
	<-time.After(time.Until(expires))
	s.remove(t, fleetCanary, "pause-early")
	s.settled(t, fleetCanary, "op-first").want(t, "healthy", 0)
	s.settled(t, fleetCanary, "op-queued").want(t, "refused", fleetStops).because(t, "expired")
	s.wantEffects(t, map[string]int{"switch canary": 1})
}

func TestDeliveryFleetDistribution(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	s.add(t, "1")
	s.add(t, "2")
	s.install(t, "1")
	pkg := s.publish(t).want(t, "ready", 0)
	cached := []string{"cache", "vada-2"}
	s.remove(t, cached...)
	s.prepare(t, fleetController, pkg.Package, nil).want(t, "pending", fleetWaits).because(t, "cache")
	s.write(t, "sha256-tampered", cached...)
	s.prepare(t, fleetController, pkg.Package, nil).want(t, "stopped", fleetStops).because(t, "sha256-tampered")
	s.wantEffects(t, map[string]int{"fetch": 0, "build controller": 0})
	// Publishing again repairs the cache without a build.
	s.remove(t, cached...)
	s.publish(t).want(t, "ready", 0)

	// A revision that would give the host another package is refused before anything is built.
	s.add(t, "3")
	s.evaluates(t, "2", fleetController, "3")
	s.prepare(t, fleetController, pkg.Package, nil).want(t, "stopped", fleetStops).because(t, "vada-3")
	s.evaluates(t, "2", fleetController, "2")
	s.wantEffects(t, map[string]int{"build controller": 0})

	s.write(t, "vada: +1.0 KiB\nopenssh: 10.1 -> 10.2", "store", "nixos-controller-2", "diff")
	diff := s.prepare(t, fleetController, pkg.Package, nil).want(t, "stopped", fleetStops).because(t, "openssh")
	if !slices.Equal(diff.Diff.Unexpected, []string{"openssh"}) {
		t.Errorf("unexpected changes %v", diff.Diff.Unexpected)
	}
	s.run(t, fleetController, s.operation(fleetController, "op-diff", diff, fleetHealthy), "switch").
		want(t, "refused", fleetStops).because(t, "prepared")
	// A decision names the diff it accepts.
	s.prepare(t, fleetController, pkg.Package, fields{"accept": "sha256:other"}).want(t, "stopped", fleetStops)
	s.prepare(t, fleetController, pkg.Package, fields{"accept": diff.Diff.Digest}).want(t, "ready", 0)

	// The canary can continue while the controller's host is away. Its confirmed work is reused when it returns.
	s.write(t, "", "offline-controller")
	input := fields{"configRef": fleetConfig("2"), "package": pkg.Package, "accept": diff.Diff.Digest}
	s.run(t, fleetCanary, input, "on", fleetController, "prepare").want(t, "offline", fleetWaits)
	s.prepare(t, fleetCanary, pkg.Package, nil).want(t, "ready", 0)
	s.remove(t, "offline-controller")
	back := s.run(t, fleetCanary, input, "on", fleetController, "prepare").want(t, "ready", 0)
	if !back.Reused {
		t.Error("the reconnected host was prepared again")
	}
	op := s.operation(fleetController, "op-back", back, fleetHealthy)
	s.run(t, fleetCanary, op, "on", fleetController, "switch")
	s.settled(t, fleetController, "op-back").want(t, "healthy", 0)
	s.wantEffects(t, map[string]int{
		"build canary vada": 1, "fetch controller vada-2": 1, "build controller nixos": 1, "switch": 1,
	})
}

func TestDeliveryFleetStaleCanary(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	canary, controller := s.ready(t)
	s.write(t, "", fleetCanary, "stale")
	s.run(t, fleetCanary, s.operation(fleetCanary, "op-canary", canary, fleetExpires), "switch")
	stale := s.settled(t, fleetCanary, "op-canary").want(t, "failed", fleetStops).because(t, "vada-1")
	if !stale.Switch.Published || stale.Switch.Health != "failed" {
		t.Errorf("publication and health are not separate: %+v", stale.Switch)
	}
	op := s.operation(fleetController, "op-blocked", controller, fleetHealthy)
	op["after"] = []fields{{"host": fleetCanary, "operation": "op-canary"}}
	s.run(t, fleetController, op, "switch")
	s.settled(t, fleetController, "op-blocked").want(t, "refused", fleetStops).because(t, "op-canary")
	s.wantEffects(t, map[string]int{"switch controller": 0})

	// The service is restarted by hand. A new verification reads and never switches.
	s.remove(t, fleetCanary, "stale")
	s.restart(t, "2")
	s.run(t, fleetCanary, fields{
		"id": "look-again", "action": "verify", "deadline": time.Now().Add(fleetHealthy).UnixMilli(),
	}, "recover", "op-canary")
	s.settled(t, fleetCanary, "op-canary").want(t, "healthy", 0)
	// The healthy receipt counts only while the canary still runs what it is about.
	s.restart(t, "1")
	op = s.operation(fleetController, "op-late", controller, fleetHealthy)
	op["after"] = []fields{{"host": fleetCanary, "operation": "op-canary"}}
	s.run(t, fleetController, op, "switch")
	s.settled(t, fleetController, "op-late").want(t, "refused", fleetStops).because(t, "no longer runs")
	s.restart(t, "2")
	op = s.operation(fleetController, "op-open", controller, fleetHealthy)
	op["after"] = []fields{{"host": fleetCanary, "operation": "op-canary"}}
	s.run(t, fleetController, op, "switch")
	s.settled(t, fleetController, "op-open").want(t, "healthy", 0)
	s.wantEffects(t, map[string]int{"switch canary": 1, "switch controller": 1})
}

// TestDeliveryFleetRestartAfterEffect cuts the power after the system changed and before anyone learned of it.
func TestDeliveryFleetRestartAfterEffect(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	_, controller := s.ready(t)
	s.write(t, "", fleetController, "pause-late")
	op := s.operation(fleetController, "op-lost", controller, fleetHealthy)
	s.run(t, fleetController, op, "switch")
	s.crash(t, fleetController, "op-lost")
	s.remove(t, fleetController, "pause-late")
	lost := s.run(t, fleetController, nil, "status", "op-lost").want(t, "running", fleetWaits)
	if lost.Supervised {
		t.Error("a dead supervisor is reported as running")
	}
	// The surviving host recovers it. The controller plays no part. The next supervisor is lost too, with the answer of
	// its first probe, and the one after it asks the same.
	s.write(t, "", fleetController, "pause-reply-health")
	s.run(t, fleetCanary, nil, "on", fleetController, "recover", "op-lost")
	s.crash(t, fleetController, "op-lost")
	s.remove(t, fleetController, "pause-reply-health")
	s.run(t, fleetCanary, nil, "on", fleetController, "recover", "op-lost")
	got := s.settled(t, fleetController, "op-lost").want(t, "healthy", 0)
	if !got.Switch.Reconciled || !got.Switch.Published || got.Switch.Exit != nil {
		t.Errorf("the receipt does not say how the result was established: %+v", got.Switch)
	}
	s.repeats(t, fleetController, "op-lost", "health", 0, 2)
	s.run(t, fleetController, op, "switch").want(t, "healthy", 0)
	s.wantEffects(t, map[string]int{"switch controller": 1})
}

// TestDeliveryFleetRestartBeforeEffect cuts the power with the profile changed and the system not.
func TestDeliveryFleetRestartBeforeEffect(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	_, controller := s.ready(t)
	s.write(t, "", fleetController, "pause-early")
	op := s.operation(fleetController, "op-partial", controller, fleetHealthy)
	op["restore"] = fleetRestores(op, "schema-1")
	s.run(t, fleetController, op, "switch")
	s.crash(t, fleetController, "op-partial")
	s.remove(t, fleetController, "pause-early")
	s.run(t, fleetController, nil, "recover", "op-partial")
	got := s.settled(t, fleetController, "op-partial").want(t, "uncertain", fleetStops)
	if got.Restoration != nil || got.Now.System != controller.Previous || got.Now.Profile != controller.Desired {
		t.Errorf("a partial switch was not left as it was found: %+v", got)
	}
	// It also stops any other operation on the host.
	s.run(t, fleetController, s.operation(fleetController, "op-next", controller, fleetHealthy), "switch")
	s.settled(t, fleetController, "op-next").want(t, "refused", fleetStops).because(t, "op-partial")
	s.wantEffects(t, map[string]int{"switch controller": 1})
	decision := fields{
		"id": "finish-it", "action": "resume", "permit": fleetPermit("owner-finish"),
		"deadline": time.Now().Add(fleetHealthy).UnixMilli(),
	}
	s.run(t, fleetController, decision, "recover", "op-partial")
	s.settled(t, fleetController, "op-partial").want(t, "healthy", 0)
	s.run(t, fleetController, decision, "recover", "op-partial").want(t, "healthy", 0)
	s.repeats(t, fleetController, "op-partial", "health", 1, 1)
	s.wantEffects(t, map[string]int{"switch controller": 2})
}

func TestDeliveryFleetPermittedRestoration(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	_, controller := s.ready(t)
	s.write(t, "", fleetController, "broken-vada-2")
	op := s.operation(fleetController, "op-broken", controller, fleetExpires)
	op["restore"] = fleetRestores(op, "schema-1")
	s.run(t, fleetController, op, "switch")
	got := s.settled(t, fleetController, "op-broken").want(t, "restored", fleetStops)
	if got.Switch.Outcome != "failed" || got.Switch.Exit == nil || *got.Switch.Exit != 4 {
		t.Errorf("the restoration hides the failure: %+v", got.Switch)
	}
	if got.Restoration.Outcome != "healthy" || got.Now.System != controller.Previous || !got.Now.Healthy {
		t.Errorf("the previous system is not healthy: %+v %+v", got.Restoration, got.Now)
	}
	asked := s.questions(t, fleetController)
	if last := asked[len(asked)-1]; last.Phase != "restored" || last.Package != s.path("store", "vada-1") ||
		last.Revision != fleetRevision("1") || last.Deadline != got.Restoration.Deadline {
		t.Errorf("the restored host was asked about %+v", last)
	}
	// The restored system can be looked at again, which is a new window of the same phase.
	s.repeats(t, fleetController, "op-broken", "restored", 0, 1)
	s.run(t, fleetController, fields{
		"id": "look", "action": "verify", "deadline": time.Now().Add(fleetHealthy).UnixMilli(),
	}, "recover", "op-broken")
	s.settled(t, fleetController, "op-broken").want(t, "restored", fleetStops)
	s.repeats(t, fleetController, "op-broken", "restored", 1, 1)
	s.wantEffects(
		t,
		map[string]int{"switch controller nixos-controller-2": 1, "switch controller nixos-controller-1": 1},
	)
}

func TestDeliveryFleetRestorationRefused(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	_, controller := s.ready(t)
	s.write(t, "", fleetController, "broken-vada-2")
	op := s.operation(fleetController, "op-other", controller, fleetExpires)
	// A permit for another pair of systems cannot travel with this switch.
	op["restore"] = fleetRestores(fields{"desired": "/nix/store/other", "previous": op["previous"]}, "schema-1")
	s.run(t, fleetController, op, "switch").want(t, "refused", fleetStops).because(t, "restor")
	// The new controller migrated its store before it failed. The earlier one cannot open it.
	s.write(t, "schema-2", fleetController, "migrates")
	op = s.operation(fleetController, "op-migrated", controller, fleetExpires)
	op["restore"] = fleetRestores(op, "schema-1")
	s.run(t, fleetController, op, "switch")
	got := s.settled(t, fleetController, "op-migrated").want(t, "failed", fleetStops)
	if got.Restoration == nil || got.Restoration.Outcome != "refused" ||
		!strings.Contains(got.Restoration.Reason, "schema-2") {
		t.Errorf("an incompatible restoration was not refused: %+v", got.Restoration)
	}
	s.wantEffects(t, map[string]int{"switch controller": 1})
}

// TestDeliveryFleetRecoveryDecision fails the controller with no permit to restore. The owner decides from the surviving host.
func TestDeliveryFleetRecoveryDecision(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	_, controller := s.ready(t)
	s.write(t, "", fleetController, "broken-vada-2")
	op := s.operation(fleetController, "op-down", controller, fleetExpires)
	s.run(t, fleetController, op, "switch")
	got := s.settled(t, fleetController, "op-down").want(t, "failed", fleetStops)
	if got.Restoration != nil || got.Now.System != controller.Desired {
		t.Errorf("a restoration without a permit: %+v", got)
	}
	s.wantEffects(t, map[string]int{"switch controller": 1})
	// The live authority is part of the failed controller, so a recovery decision carries its own permit.
	s.write(t, "0", fleetController, "allow")
	decision := func(id string, expires time.Time) fields {
		restore := fleetRestores(op, "schema-1")
		restore["permit"] = fields{"id": id, "expires": expires.UnixMilli()}
		return fields{"id": id, "action": "restore", "restore": restore}
	}
	s.run(t, fleetCanary, decision("too-late", time.Now().Add(-time.Second)),
		"on", fleetController, "recover", "op-down").want(t, "refused", fleetStops).because(t, "expired")
	s.run(t, fleetController, nil, "hold", "owner").want(t, "held", 0)
	s.run(t, fleetCanary, decision("while-held", time.Now().Add(time.Hour)),
		"on", fleetController, "recover", "op-down")
	s.settled(t, fleetController, "op-down").want(t, "failed", fleetStops)
	s.run(t, fleetController, nil, "unhold", "owner").want(t, "released", 0)
	s.wantEffects(t, map[string]int{"switch controller": 1})
	s.run(t, fleetCanary, decision("back", time.Now().Add(time.Hour)), "on", fleetController, "recover", "op-down")
	s.settled(t, fleetController, "op-down").want(t, "restored", fleetStops)
	// The refused decision was not recorded, so this one is the second.
	s.repeats(t, fleetController, "op-down", "restored", 2, 1)
	s.wantEffects(t, map[string]int{"switch controller": 2})
}

func TestDeliveryFleetPublishedPin(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	canary, _ := s.ready(t)
	s.write(t, "failed", fleetCanary, "probe-health")
	s.run(t, fleetCanary, s.operation(fleetCanary, "op-canary", canary, fleetHealthy), "switch")
	s.settled(t, fleetCanary, "op-canary").want(t, "failed", fleetStops)
	risk := func(config string) fleetAnswer {
		return s.run(t, fleetCanary, fields{"configRef": fleetConfig(config), "package": canary.Package}, "exposure")
	}
	if got := risk("2").want(t, "at-risk", fleetStops); !slices.Equal(got.AtRisk, []string{fleetController}) {
		t.Errorf("at risk %v, want the controller", got.AtRisk)
	}
	// The controller's host cannot be read. The pin still puts it at risk.
	s.write(t, "", "offline-controller")
	risk("2").want(t, "at-risk", fleetStops)
	s.remove(t, "offline-controller")
	// The owner authorizes a new configuration commit with the version before.
	s.add(t, "3")
	for host := range s.settings {
		s.evaluates(t, "3", host, "1")
	}
	risk("3").want(t, "clear", 0)
	cmd := s.command(t, fleetController, "sh", "-ec",
		`system=$("$1" nix build --out-link "$2" --print-out-paths "$3"); "$system/bin/switch-to-configuration" switch`,
		"switch", s.sim, s.path("ordinary"), fleetConfig("3")+"#controller.toplevel")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ordinary switch: %v\n%s", err, out)
	}
	s.until(t, fleetController, func(a fleetAnswer) bool { return a.Now.Healthy }, "observe")
	running, err := os.Readlink(s.path(fleetController, "current"))
	if err != nil || running != s.path("store", "nixos-controller-1") {
		t.Errorf("an ordinary switch installed %s (%v)", running, err)
	}
}

func TestDeliveryFleetPromotion(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name            string
		faults          map[string]string
		within          time.Duration
		outcome, reason string
		switches        int
	}{
		{"broken-baseline", map[string]string{"probe-baseline": "failed"}, fleetHealthy, "refused", "before the switch", 0},
		{"pending-baseline", map[string]string{"probe-baseline": "unknown\nbroken\nunknown\npassed"}, fleetHealthy,
			"healthy", "", 1},
		{"pending-then-broken-baseline", map[string]string{"probe-baseline": "unknown\nfailed"}, fleetHealthy, "refused",
			"failed before the switch", 0},
		{"no-baseline-evidence", map[string]string{"probe-baseline": "unknown"}, fleetExpires, "refused",
			"unknown before the switch", 0},
		{"incompatible-controller", map[string]string{"probe-health": "failed"}, fleetHealthy, "failed", "remote", 1},
		{"no-evidence", map[string]string{"probe-health": "unknown"}, fleetExpires, "unknown", "remote", 1},
		{"probe-cannot-run", map[string]string{"probe-health": "broken"}, fleetExpires, "unknown", "no verdict", 1},
		{"delayed-registration", map[string]string{"probe-health": "unknown\nunknown\nunknown\npassed"}, fleetHealthy,
			"healthy", "", 1},
		// Each of these verdicts says that the remote operation passed.
		{"verdict-from-the-baseline", map[string]string{"replays": ""}, fleetExpires, "unknown", "baseline", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			site := newFleetSite(t)
			canary, controller := site.ready(t)
			for name, text := range c.faults {
				site.write(t, text, fleetCanary, name)
			}
			site.run(t, fleetCanary, site.operation(fleetCanary, "op", canary, c.within), "switch")
			code, next := fleetStops, 0
			if c.outcome == "healthy" {
				code, next = 0, 1
			}
			got := site.settled(t, fleetCanary, "op").want(t, c.outcome, code).because(t, c.reason)
			// Only missing evidence is worth waiting for until the deadline.
			if waited := got.Switch.Settled >= got.Switch.Deadline; waited != (c.within == fleetExpires) {
				t.Errorf("settled at %d with the deadline %d", got.Switch.Settled, got.Switch.Deadline)
			}
			// The process itself is the right one in every case.
			if c.switches == 1 && !got.Now.Healthy {
				t.Errorf("the process check does not pass: %+v", got.Now)
			}
			op := site.operation(fleetController, "next", controller, fleetHealthy)
			op["after"] = []fields{{"host": fleetCanary, "operation": "op"}}
			site.run(t, fleetController, op, "switch")
			promoted := site.settled(t, fleetController, "next")
			if (promoted.Outcome == "healthy") != (next == 1) {
				t.Errorf("promotion after %s: %s (%s)", c.outcome, promoted.Outcome, promoted.Reason)
			}
			site.wantEffects(t, map[string]int{"switch canary": c.switches, "switch controller": next})
		})
	}
}

// controls runs a switch as a process below the controller, then kills the controller while the switch is under way.
func (s *fleetSite) controls(t *testing.T, op fields) (pid string) {
	t.Helper()
	data, err := json.Marshal(op)
	if err != nil {
		t.Fatal(err)
	}
	s.write(t, string(data), fleetController, "request")
	cmd := s.command(t, fleetController, s.sim, "controller",
		s.tool, "--config", s.config, "--host", fleetController, "switch")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s.appears(t, fleetController, "answer")
	s.appears(t, fleetController, "chains")
	if err = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	return strconv.Itoa(cmd.Process.Pid)
}

// questions are what the probes of a host were asked, in order.
func (s *fleetSite) questions(t *testing.T, host string) []fleetQuestion {
	t.Helper()
	data, err := os.ReadFile(s.path(host, "questions"))
	if err != nil {
		t.Fatal(err)
	}
	var out []fleetQuestion
	for line := range strings.Lines(string(data)) {
		var q fleetQuestion
		if err = json.Unmarshal([]byte(line), &q); err != nil {
			t.Fatal(err)
		}
		q.text = line
		out = append(out, q)
	}
	return out
}

// repeats requires that a probe was asked at least count times in one window of a phase, each time the very same.
func (s *fleetSite) repeats(t *testing.T, host, operation, phase string, window, count int) fleetQuestion {
	t.Helper()
	asked := slices.DeleteFunc(s.questions(t, host), func(q fleetQuestion) bool {
		return q.Operation != operation || q.Phase != phase || q.Window != window
	})
	if len(asked) < count {
		t.Fatalf("window %d of %s was asked %d times, want %d or more", window, phase, len(asked), count)
	}
	for _, q := range asked[1:] {
		if q.text != asked[0].text {
			t.Errorf("window %d of %s changed from %s to %s", window, phase, asked[0].text, q.text)
		}
	}
	return asked[0]
}

type fleetQuestion struct {
	text string

	Phase     string `json:"phase"`
	Operation string `json:"operation"`
	Rollout   string `json:"rollout"`
	Package   string `json:"package"`
	Revision  string `json:"revision"`
	Window    int    `json:"window"`
	Since     int64  `json:"since"`
	Deadline  int64  `json:"deadline"`
	After     []struct {
		Host      string `json:"host"`
		Operation string `json:"operation"`
		Outcome   string `json:"outcome"`
		Settled   int64  `json:"settled"`
		Seen      int64  `json:"seen"`
	} `json:"after"`
}

// The controller's probe can snapshot its sessions while the earlier version still runs, and learns then which canary
// the supervisor found healthy. The rollout ties the two operations together.
func TestDeliveryFleetHandoff(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	next := s.chained(t)

	// A healthy canary of another rollout is no evidence for this one, although it runs the same package.
	other := next("op-other")
	other["rollout"] = "release-8"
	s.run(t, fleetController, other, "switch")
	s.settled(t, fleetController, "op-other").want(t, "refused", fleetStops).because(t, "release-7")
	// Nor is a healthy canary with another package, although it belongs to the rollout.
	s.add(t, "3")
	newer := s.run(t, fleetCanary,
		fields{"configRef": fleetConfig("3"), "revision": fleetRevision("3"), "permit": fleetPermit("publish-3")},
		"package").want(t, "ready", 0)
	prepared := s.run(t, fleetController,
		fields{"configRef": fleetConfig("3"), "package": newer.Package}, "prepare").want(t, "ready", 0)
	other = s.operation(fleetController, "op-newer", prepared, fleetHealthy)
	other["after"] = []fields{{"host": fleetCanary, "operation": "op-canary"}}
	s.run(t, fleetController, other, "switch")
	s.settled(t, fleetController, "op-newer").want(t, "refused", fleetStops).because(t, "vada-2")
	// Without a probe, nothing could show that this host's behavior survived.
	probes := s.settings[fleetController]["probes"]
	s.settings[fleetController]["probes"] = []fields{}
	s.configure(t)
	s.run(t, fleetController, next("op-blind"), "switch")
	s.settled(t, fleetController, "op-blind").want(t, "refused", fleetStops).because(t, "no baseline probe")
	s.settings[fleetController]["probes"] = probes
	s.configure(t)

	op := next("op-controller")
	s.run(t, fleetController, op, "switch")
	s.settled(t, fleetController, "op-controller").want(t, "healthy", 0)
	log, err := os.ReadFile(s.path("log"))
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for line := range strings.Lines(string(log)) {
		if words := strings.Fields(line); words[0] == "probe" || words[0] == "switch" {
			order = append(order, strings.Join(words, " "))
		}
	}
	if want := []string{
		"probe canary baseline", "switch canary nixos-canary-2", "probe canary health",
		"probe controller baseline", "switch controller nixos-controller-2", "probe controller health",
	}; !slices.Equal(order, want) {
		t.Errorf("order %q, want %q", order, want)
	}
	for _, q := range s.questions(t, fleetCanary) {
		if q.Rollout != "release-7" || len(q.After) != 0 {
			t.Errorf("the canary's probe was asked %+v", q)
		}
	}
	for _, q := range s.questions(t, fleetController) {
		if q.Rollout != "release-7" || q.Operation != "op-controller" || q.Revision != fleetRevision("2") ||
			q.Deadline != op["deadline"] || len(q.After) != 1 {
			t.Fatalf("the controller's probe was asked %+v", q)
		}
		if a := q.After[0]; a.Host != fleetCanary || a.Operation != "op-canary" || a.Outcome != "healthy" ||
			a.Settled == 0 || a.Seen < a.Settled {
			t.Errorf("the controller's probe learned about the canary: %+v", a)
		}
	}
}

// chained makes the canary healthy and gives operations of the controller's host that come after it.
func (s *fleetSite) chained(t *testing.T) func(id string) fields {
	t.Helper()
	canary, controller := s.ready(t)
	s.run(t, fleetCanary, s.operation(fleetCanary, "op-canary", canary, fleetHealthy), "switch")
	s.settled(t, fleetCanary, "op-canary").want(t, "healthy", 0)
	return func(id string) fields {
		op := s.operation(fleetController, id, controller, fleetHealthy)
		op["after"] = []fields{{"host": fleetCanary, "operation": "op-canary"}}
		return op
	}
}

// The supervisor is lost while the baseline runs, and again with its answer. Each successor asks exactly the same, so
// the probe finds the command that it already began.
func TestDeliveryFleetBaselineRestart(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	op := s.chained(t)("op")
	s.write(t, "unknown", fleetController, "probe-baseline")
	s.write(t, "", fleetController, "pause-reply-baseline")
	s.run(t, fleetController, op, "switch")
	s.crash(t, fleetController, "op")
	s.write(t, "passed", fleetController, "probe-baseline")
	s.run(t, fleetController, nil, "recover", "op")
	s.crash(t, fleetController, "op")
	s.remove(t, fleetController, "pause-reply-baseline")
	s.run(t, fleetController, nil, "recover", "op")
	got := s.settled(t, fleetController, "op").want(t, "healthy", 0)
	if q := s.repeats(t, fleetController, "op", "baseline", 0, 3); q.Deadline != op["deadline"] ||
		got.Switch.Deadline != op["deadline"] || q.Since == 0 || len(q.After) != 1 {
		t.Errorf("the baseline was asked %+v for the deadline %v", q, op["deadline"])
	}
	s.wantEffects(t, map[string]int{"switch controller": 1})
}

// What allowed the switch can end while the baseline is pending. It is checked again once the baseline has passed.
func TestDeliveryFleetBaselineRecheck(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	next := s.chained(t)
	for _, c := range []struct {
		id, reason string
		change     func()
	}{
		{"op-held", "hold", func() { s.run(t, fleetController, nil, "hold", "owner").want(t, "held", 0) }},
		{"op-ended", "the grant has ended", func() { s.write(t, "0", fleetController, "allow") }},
		{"op-after", "no longer runs", func() { s.restart(t, "1") }},
		{"op-moved", "nixos-canary-1", func() {
			// Somebody else changes the system meanwhile.
			s.remove(t, fleetController, "current")
			if err := os.Symlink(s.path("store", "nixos-canary-1"), s.path(fleetController, "current")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		s.write(t, "unknown", fleetController, "probe-baseline")
		s.run(t, fleetController, next(c.id), "switch")
		s.appears(t, fleetController, "ledger-"+c.id+"-baseline-0")
		c.change()
		// The simulator may already be reading the next verdict. Never expose
		// an empty file between truncating "unknown" and writing "passed".
		s.write(t, "passed", fleetController, "next-baseline")
		if err := os.Rename(
			s.path(fleetController, "next-baseline"),
			s.path(fleetController, "probe-baseline"),
		); err != nil {
			t.Fatal(err)
		}
		s.settled(t, fleetController, c.id).want(t, "refused", fleetStops).because(t, c.reason)
		if c.id == "op-held" {
			s.run(t, fleetController, nil, "unhold", "owner").want(t, "released", 0)
		}
		s.write(t, "9", fleetController, "allow")
		if c.id == "op-after" {
			s.restart(t, "2")
		}
	}
	s.wantEffects(t, map[string]int{"switch controller": 0})
}

// Every decision to look again is a new window, also with the same deadline. Repeating the decision or restarting is not.
func TestDeliveryFleetWindows(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	canary, _ := s.ready(t)
	s.run(t, fleetCanary, s.operation(fleetCanary, "op", canary, fleetHealthy), "switch")
	s.settled(t, fleetCanary, "op").want(t, "healthy", 0)
	deadline := time.Now().Add(fleetHealthy)
	look := func(id string, deadline time.Time) fields {
		return fields{"id": id, "action": "verify", "deadline": deadline.UnixMilli()}
	}

	// The answer to the first look is lost with its supervisor.
	s.write(t, "", fleetCanary, "pause-reply-health")
	s.run(t, fleetCanary, look("one", deadline), "recover", "op")
	s.crash(t, fleetCanary, "op")
	s.remove(t, fleetCanary, "pause-reply-health")
	for range 2 {
		s.run(t, fleetCanary, look("one", deadline), "recover", "op")
		if got := s.settled(t, fleetCanary, "op").want(t, "healthy", 0); got.Switch.Window != 1 {
			t.Errorf("the first decision has the window %d", got.Switch.Window)
		}
	}
	s.repeats(t, fleetCanary, "op", "health", 1, 2)

	// The behavior broke since. The same bounds do not bring the earlier verdict back.
	s.write(t, "failed", fleetCanary, "probe-health")
	s.run(t, fleetCanary, look("two", deadline), "recover", "op")
	s.settled(t, fleetCanary, "op").want(t, "failed", fleetStops)
	s.repeats(t, fleetCanary, "op", "health", 2, 1)

	// A verdict without a window is for the first one, so it says nothing here.
	s.write(t, "passed", fleetCanary, "probe-health")
	s.write(t, `s/"window":[0-9]*,//`, fleetCanary, "rewrites-health")
	s.run(t, fleetCanary, look("three", time.Now().Add(fleetExpires/4)), "recover", "op")
	s.settled(t, fleetCanary, "op").want(t, "unknown", fleetStops).because(t, "window 0")
	s.wantEffects(t, map[string]int{"switch canary": 1})
}

// A later look that passes does not remove the failure from the record.
func TestDeliveryFleetEarlierFailure(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	canary, _ := s.ready(t)
	s.write(t, "failed\npassed", fleetCanary, "probe-health")
	op := s.operation(fleetCanary, "op", canary, fleetHealthy)
	s.run(t, fleetCanary, op, "switch")
	s.settled(t, fleetCanary, "op").want(t, "failed", fleetStops)
	later := time.Now().Add(2 * fleetHealthy).UnixMilli()
	s.run(t, fleetCanary, fields{"id": "look", "action": "verify", "deadline": later}, "recover", "op")
	got := s.settled(t, fleetCanary, "op").want(t, "healthy", 0)
	if len(got.Earlier) != 1 || got.Earlier[0].Outcome != "failed" || got.Earlier[0].Deadline != op["deadline"] ||
		!slices.ContainsFunc(got.Earlier[0].Checks, func(c fleetCheck) bool { return c.Outcome == "failed" }) {
		t.Errorf("the receipt lost the failure: %+v", got.Earlier)
	}
	s.wantEffects(t, map[string]int{"switch canary": 1})
}

// TestDeliveryFleetProbeOwner requests a switch from below the controller. The probes need the owner's access, which only
// the separately provisioned service has.
func TestDeliveryFleetProbeOwner(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	_, controller := s.ready(t)
	// Control: a supervisor that stays below the controller has no owner access, so it establishes nothing.
	provisioned := s.settings[fleetController]["launch"]
	s.settings[fleetController]["launch"] = []string{s.sim, "launch-here"}
	s.configure(t)
	s.controls(t, s.operation(fleetController, "op-below", controller, fleetExpires))
	s.settled(t, fleetController, "op-below").want(t, "refused", fleetStops).because(t, "owner's access")
	s.wantEffects(t, map[string]int{"switch": 0})

	s.settings[fleetController]["launch"] = provisioned
	s.configure(t)
	for _, name := range []string{"chains", "answer"} {
		s.remove(t, fleetController, name)
	}
	pid := s.controls(t, s.operation(fleetController, "op-apart", controller, fleetHealthy))
	s.settled(t, fleetController, "op-apart").want(t, "healthy", 0)
	service, err := os.ReadFile(s.path(fleetController, "service"))
	if err != nil {
		t.Fatal(err)
	}
	chains, err := os.ReadFile(s.path(fleetController, "chains"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for line := range strings.Lines(string(chains)) {
		seen++
		if above := strings.Fields(line); slices.Contains(above, pid) ||
			!slices.Contains(above, strings.TrimSpace(string(service))) {
			t.Errorf("a probe ran below %s, not only below the service %s", above, service)
		}
	}
	if seen < 2 {
		t.Errorf("%d probes ran, want the baseline and the health check", seen)
	}
}

// TestDeliveryFleetIsolation shows that the guard of every journey works: a live program found by name is stopped and
// noticed, and nothing of the developer's environment is there for one that is not.
func TestDeliveryFleetIsolation(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	for _, name := range fleetLive() {
		cmd := s.command(t, fleetCanary, "sh", "-c", name+" probe")
		if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 97 {
			t.Errorf("%s ran: %v", name, err)
		}
	}
	if calls := strings.Count(s.escaped(t), "\n"); calls != len(fleetLive()) {
		t.Errorf("%d of %d calls were noticed", calls, len(fleetLive()))
	}
	s.remove(t, "escaped")
	for host, settings := range s.settings {
		data, err := json.Marshal(settings)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("/nix/")) || bytes.Contains(data, []byte("/run/")) {
			t.Errorf("%s names a live path: %s", host, data)
		}
	}
}

// TestDeliveryFleetDeadlineSurvives restarts the supervisor while it waits for evidence.
func TestDeliveryFleetDeadlineSurvives(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	canary, _ := s.ready(t)
	s.write(t, "unknown", fleetCanary, "probe-health")
	op := s.operation(fleetCanary, "op-wait", canary, fleetExpires)
	s.run(t, fleetCanary, op, "switch")
	s.until(t, fleetCanary, func(a fleetAnswer) bool { return a.Outcome != "running" || len(a.Switch.Checks) > 0 },
		"status", "op-wait")
	s.write(t, "", fleetCanary, "paused")
	s.crash(t, fleetCanary, "op-wait")
	s.run(t, fleetCanary, nil, "recover", "op-wait")
	got := s.settled(t, fleetCanary, "op-wait").want(t, "unknown", fleetStops)
	if got.Switch.Deadline != op["deadline"] {
		t.Errorf("the deadline moved from %v to %d", op["deadline"], got.Switch.Deadline)
	}
	s.wantEffects(t, map[string]int{"switch canary": 1})
}

func fleetWatch(op fields) string { return fmt.Sprintf("watch-%s", op["id"]) }

// arm puts a watch for a switch of the controller's host on the canary. It waits a little longer than the host's own
// supervisor, so that a host that can still answer reports its result itself.
func (s *fleetSite) arm(t *testing.T, op fields) fleetAnswer {
	t.Helper()
	delete(op, "supervised")
	op["watch"] = fields{"host": fleetCanary, "id": fleetWatch(op)}
	deadline, ok := op["deadline"].(int64)
	if !ok {
		t.Fatalf("the operation has the deadline %v", op["deadline"])
	}
	return s.run(t, fleetCanary, fields{
		"id": fleetWatch(op), "incident": op["incident"], "host": fleetController, "operation": op["id"],
		"deadline": deadline + fleetPoll.Milliseconds(),
	}, "watch-arm")
}

func (s *fleetSite) alerted(t *testing.T, op fields) fleetAnswer {
	t.Helper()
	return s.until(
		t,
		fleetCanary,
		func(a fleetAnswer) bool { return a.Outcome != "armed" },
		"watch-status",
		fleetWatch(op),
	)
}

func TestDeliveryFleetOutage(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	_, controller := s.ready(t)
	s.write(t, "", fleetController, "broken-vada-2")
	op := s.operation(fleetController, "op-down", controller, fleetExpires)
	s.arm(t, op).want(t, "armed", 0)
	if tests := s.received(t, "test"); len(tests) != 1 {
		t.Fatalf("the route was tested %d times before the switch", len(tests))
	}
	s.run(t, fleetController, op, "switch")
	s.settled(t, fleetController, "op-down").want(t, "failed", fleetStops)
	s.alerted(t, op).want(t, "notified", fleetStops)
	alerts := s.received(t, "alert")
	if len(alerts) != 1 || alerts[0]["id"] != op["incident"] || alerts[0]["outcome"] != "failed" ||
		!strings.HasPrefix(fmt.Sprint(alerts[0]["text"]), "Vada's switch on controller is failed. ") ||
		!strings.Contains(fmt.Sprint(alerts[0]["recovery"]), "recover op-down") {
		t.Fatalf("the owner received %v", alerts)
	}
	// Arming again is a repeated request. It neither tests nor alerts again.
	s.arm(t, op)
	// The controller is back. Its inbox takes the incident under the same ID, already delivered.
	s.remove(t, fleetController, "broken-vada-2")
	s.run(t, fleetController, fields{
		"id": "again", "action": "resume", "permit": fleetPermit("owner-finish"),
		"deadline": time.Now().Add(fleetHealthy).UnixMilli(),
	}, "recover", "op-down")
	s.settled(t, fleetController, "op-down").want(t, "healthy", 0)
	for range 2 {
		got := s.run(t, fleetCanary, nil, "watch-reconcile", fleetWatch(op)).want(t, "reconciled", 0)
		if got.Notification == nil || got.Notification.ID != op["incident"] || !got.Notification.Delivered ||
			got.Notification.Receipt == "" {
			t.Errorf("the inbox cannot match the incident: %+v", got.Notification)
		}
	}
	if len(s.received(t, "alert")) != 1 || len(s.received(t, "test")) != 1 {
		t.Error("the owner was paged twice for one incident")
	}
}

// TestDeliveryFleetPartition separates the hosts while the switch succeeds, with a restoration permit in place.
func TestDeliveryFleetPartition(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	_, controller := s.ready(t)
	op := s.operation(fleetController, "op-cut", controller, fleetExpires)
	op["restore"] = fleetRestores(op, "schema-1")
	s.write(t, "unknown", fleetController, "probe-health")
	s.arm(t, op).want(t, "armed", 0)
	s.run(t, fleetController, op, "switch")
	s.write(t, "", "offline-controller")
	s.alerted(t, op).want(t, "notified", fleetStops)
	if alerts := s.received(t, "alert"); len(alerts) != 1 || alerts[0]["outcome"] != "unknown" {
		t.Errorf("the owner received %v", alerts)
	}
	s.run(t, fleetCanary, nil, "watch-reconcile", fleetWatch(op)).want(t, "offline", fleetWaits)
	got := s.settled(t, fleetController, "op-cut").want(t, "unknown", fleetStops)
	if got.Restoration != nil || got.Now.System != controller.Desired || !got.Now.Healthy {
		t.Errorf("a partition led to a restoration: %+v", got)
	}
	s.wantEffects(t, map[string]int{"switch controller": 1})
	s.remove(t, "offline-controller")
	s.run(t, fleetCanary, nil, "watch-reconcile", fleetWatch(op)).want(t, "reconciled", 0)
}

func TestDeliveryFleetWatchRequired(t *testing.T) {
	t.Parallel()
	s := newFleetSite(t)
	_, controller := s.ready(t)
	s.write(t, "", "receiver-down")
	op := s.operation(fleetController, "op-alone", controller, fleetHealthy)
	s.arm(t, op).want(t, "refused", fleetStops).because(t, "receiver")
	s.run(t, fleetController, op, "switch")
	s.settled(t, fleetController, "op-alone").want(t, "refused", fleetStops).because(t, "watch")
	op = s.operation(fleetController, "op-bare", controller, fleetHealthy)
	delete(op, "supervised")
	s.run(t, fleetController, op, "switch").want(t, "refused", fleetStops).because(t, "supervised")
	s.wantEffects(t, map[string]int{"switch": 0})
	s.remove(t, "receiver-down")
	// A watch whose process has died watches nothing. Arming it again starts it without another test.
	op = s.operation(fleetController, "op-unwatched", controller, fleetHealthy)
	s.arm(t, op).want(t, "armed", 0)
	s.kill(t, fleetCanary, "watch-run", fleetWatch(op))
	s.until(t, fleetCanary, func(a fleetAnswer) bool { return !a.Running }, "watch-status", fleetWatch(op))
	s.run(t, fleetController, op, "switch")
	s.settled(t, fleetController, "op-unwatched").want(t, "refused", fleetStops).because(t, "not armed and running")
	s.wantEffects(t, map[string]int{"switch": 0})
	s.arm(t, op)
	s.alerted(t, op).want(t, "disarmed", 0)
	if tests := s.received(t, "test"); len(tests) != 1 {
		t.Errorf("the route was tested %d times", len(tests))
	}
	// An incident that the inbox already has is not raised a second time.
	s.write(t, "release-7/controller", "inbox")
	s.write(t, "failed", fleetController, "probe-health")
	op = s.operation(fleetController, "op-reported", controller, fleetHealthy)
	s.arm(t, op).want(t, "armed", 0)
	s.run(t, fleetController, op, "switch")
	s.settled(t, fleetController, "op-reported").want(t, "failed", fleetStops)
	s.alerted(t, op).want(t, "transferred", 0)
	if alerts := s.received(t, "alert"); len(alerts) != 0 {
		t.Errorf("a second page for a known incident: %v", alerts)
	}
}

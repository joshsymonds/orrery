package integration_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/holdertest"
)

const (
	probePath    = "../../scripts/delivery/probes/orrery-probe"
	probeCanary  = "destination"
	priorBuild   = "1111111111111111111111111111111111111111"
	shippedBuild = "2222222222222222222222222222222222222222"
)

// probeFleet is a disposable installation of two hosts. The controller's host runs orreryd and its node, and the canary
// runs a node that reaches the controller through the real relay. Each host runs from an installed package with a build
// of its own, so replacing one is observable from the kernel, as it is on a real host.
type probeFleet struct {
	*deliveryProject
	secret, addr string
	relay        string            // the orreryd that packages hold, among the test binaries
	packages     map[string]string // by build
	controller   *orreryProcess
	local        *orreryProcess // the controller host's node
	remote       *orreryProcess // the canary's node
	args         []string       // the controller's flags
	plan         fields
	record       string
}

func newProbeFleet(t *testing.T) *probeFleet {
	t.Helper()
	f := &probeFleet{deliveryProject: newDeliveryProject(t), addr: unusedAddress(t), packages: map[string]string{}}
	f.secret, f.record = filepath.Join(f.root, "fleet"), filepath.Join(f.root, "probe.json")
	writeFile(t, f.secret, "disposable fixture", 0o600)
	writeFile(t, filepath.Join(f.root, "config", "orrery", "hosts.toml"),
		"name = \""+testHost+"\"\n[[hosts]]\nname = \""+probeCanary+"\"\naddress = \"fixture-node:1\"\n", 0o600)
	// A delivery role is played by the test. Any other session runs the scripted claude.
	provider := filepath.Join(f.root, "sessions-provider")
	writeFile(
		t,
		provider,
		fmt.Sprintf("#!%s\ncase $ORRERY_SESSION:$PWD in d311beef*|*:%q) exec %q \"$@\" ;; esac\nexec %q \"$@\"\n",
			f.shell, f.repo, f.fakeClaude, os.Getenv(fakeClaudeEnv)),
		0o700,
	)
	f.fakeClaude = provider
	f.relay = relayController(t)
	for _, build := range []string{priorBuild, shippedBuild} {
		f.packages[build] = f.install(t, build)
	}
	f.args = []string{
		"-L", f.server, "--host", testHost, "--socket", f.socket, "--claude", f.fakeClaude, "--sessions",
		"--session-shell", f.shell, "--relay-listen", f.addr, "--fleet-secret", f.secret,
		"--holder-scope", holdertest.FakeScope(t),
	}
	pid := func(name string) string { return filepath.Join(f.root, name+".pid") }
	f.plan = fields{
		"operation": "example-release", "socket": f.socket, "store": f.dbPath,
		"orrery":     filepath.Join(os.Getenv(binDirEnv), "orrery"),
		"controller": testHost, "canary": probeCanary, "deadlineSeconds": 120, "retrySeconds": 0.5,
		"hosts": fields{
			testHost: fields{"package": f.packages[shippedBuild], "revision": shippedBuild, "services": []fields{
				{"name": "orreryd", "pidFile": pid("orreryd")}, {"name": "node", "pidFile": pid("node")},
			}},
			probeCanary: fields{"package": f.packages[shippedBuild], "revision": shippedBuild, "services": []fields{
				{"name": "node", "pidFile": pid("canary")},
			}},
		},
	}
	return f
}

// install lays out a package as the release build does, with the commit it was built from beside its programs.
func (f *probeFleet) install(t *testing.T, build string) string {
	t.Helper()
	dir := filepath.Join(f.root, "packages", build[:4])
	stepReadoptWrite(t, filepath.Join(dir, "share", "orrery", "commit"), build+"\n")
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{"orrery": "orrery", "orreryd": f.relay} {
		if err := os.Link(filepath.Join(os.Getenv(binDirEnv), source), filepath.Join(dir, "bin", name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// program names a package's program relative to the test binaries, as the process helpers take it.
func (f *probeFleet) program(t *testing.T, build, name string) string {
	t.Helper()
	path, err := filepath.Rel(os.Getenv(binDirEnv), filepath.Join(f.packages[build], "bin", name))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *probeFleet) runs(t *testing.T, service string, p *orreryProcess) *orreryProcess {
	t.Helper()
	writeFile(t, filepath.Join(f.root, service+".pid"), fmt.Sprintln(p.cmd.Process.Pid), 0o600)
	return p
}

// startController runs the controller's host from the package of build.
func (f *probeFleet) startController(t *testing.T, build string) {
	t.Helper()
	f.controller = f.runs(t, "orreryd",
		startProcess(t, f.program(t, build, "orreryd"), f.env, false, nil, f.args...))
	f.controller.waitForListener(t, f.sessions)
	node := startNodeBesideFrom(t, f.program(t, build, "orrery"), f.controller, f.socket, f.env, f.args)
	t.Cleanup(func() { terminate(node) })
	f.local = f.runs(t, "node", node)
}

// stopController ends both services of the controller's host, as a system switch does. Holders have scopes of their own.
func (f *probeFleet) stopController(t *testing.T) {
	t.Helper()
	wantExit(t, f.controller.stop(t), 0)
	f.local.stop(t)
}

func (f *probeFleet) startCanary(t *testing.T, build string) {
	t.Helper()
	f.remote = f.runs(
		t,
		"canary",
		portableNodeFrom(t, f.deliveryProject, f.program(t, build, "orrery"), f.addr, f.secret, probeCanary),
	)
}

func (f *probeFleet) replaceCanary(t *testing.T, build string) {
	t.Helper()
	f.remote.stop(t)
	f.startCanary(t, build)
}

type probeClaim struct {
	Name        string   `json:"name"`
	Outcome     string   `json:"outcome"`
	Detail      string   `json:"detail"`
	Command     string   `json:"command"`
	Execution   string   `json:"execution"`
	Directory   string   `json:"directory"`
	Outstanding []string `json:"outstanding"`
	Completed   []string `json:"completed"`
	Lost        []string `json:"lost"`
}

type probeReport struct {
	Verdict  string       `json:"verdict"`
	Deadline float64      `json:"deadline"`
	Looks    int          `json:"looks"`
	Claims   []probeClaim `json:"claims"`
	code     int
}

func (r probeReport) claim(t *testing.T, name string) probeClaim {
	t.Helper()
	for _, c := range r.Claims {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no claim %q in %+v", name, r.Claims)
	return probeClaim{}
}

func (f *probeFleet) command(t *testing.T, phase string, args ...string) *exec.Cmd {
	t.Helper()
	data, err := json.Marshal(f.plan)
	if err != nil {
		t.Fatal(err)
	}
	plan := filepath.Join(f.root, "plan.json")
	writeFile(t, plan, string(data), 0o600)
	probe, err := filepath.Abs(probePath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(
		t.Context(),
		probe,
		append([]string{phase, "--plan", plan, "--record", f.record}, args...)...)
	cmd.Env = f.env
	return cmd
}

// probe runs one phase to its verdict.
func (f *probeFleet) probe(t *testing.T, phase string, args ...string) probeReport {
	t.Helper()
	cmd := f.command(t, phase, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, _ := cmd.Output()
	report := probeReport{code: cmd.ProcessState.ExitCode()}
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("%s exited %d with %q: %s", phase, report.code, out, stderr.String())
	}
	if want := map[string]int{"pass": 0, "fail": 1, "unknown": 3}[report.Verdict]; want != report.code {
		t.Fatalf("%s says %s and exits %d", phase, report.Verdict, report.code)
	}
	return report
}

func (f *probeFleet) passes(t *testing.T, phase string, args ...string) probeReport {
	t.Helper()
	report := f.probe(t, phase, args...)
	if report.Verdict != "pass" {
		t.Fatalf("%s should pass: %+v", phase, report)
	}
	return report
}

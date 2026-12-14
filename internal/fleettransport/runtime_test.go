package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func TestFleetR7_Runtime(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "ambient-agent-canary")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-credential-canary")
	canary, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer canary.Close()
	fd, err := unix.FcntlInt(canary.Fd(), unix.F_DUPFD, 80)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	installed := runtimeFixture(t, fd)
	tools := NewTools(Hooks{})
	env, err := tools.Resolve(t.Context(), installed)
	if err != nil {
		t.Fatal(err)
	}
	runtimeProvision(t, installed, env)
	runtimeIsolation(t, installed, env)
	runtimeGroupControl(t)
	driver, err := clock.NewDriver(t.TempDir(), time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	driven, err := clock.OpenDriven(driver.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer driven.Close()
	manager := &runtimeServices{groups: make(map[string]*runtimeService)}
	runner := NewRuntime(Hooks{Clock: driven})
	runner.manager = manager
	runtimeExit(t, runner, installed, env)
	runtimeStop(t, runner, installed, env, manager)
	runtimeRefusals(t, runner, installed, env, manager)
}

func runtimeWrite(t *testing.T, file, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

func runtimeHash(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }

const fixtureStore = "nix/store/00000000000000000000000000000000-paper/bin/paper"

func runtimeFixture(t *testing.T, fd int) Installed {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	// This is the executable in the export. No arguments are shell code.
	script := fmt.Sprintf(`#!%s
set -eu
# Stand in for the manager's private status channel, not stdout/stderr.
printf '{"child-pid":%%d}\n' "$$" >&3
trap 'printf "{\"exit-code\":%%d}\n" "$?" >&3' EXIT
[ -z "${SSH_AUTH_SOCK+x}${AWS_SECRET_ACCESS_KEY+x}" ] || exit 91
[ ! -e /proc/self/fd/%d ] || exit 92
[ "$HOME:$TMPDIR:$XDG_CACHE_HOME" = /home/attempt:/tmp:/cache ] || exit 93
[ "$APPROVED:$ORRERY_GATE_BASE:$ORRERY_GATE_REPORT" = yes:base:result ] || exit 94
[ -f tool.lock ] || exit 95
if [ "$1" = block ]; then
  printf ready
  read -r reply < hold
  exit 96
fi
printf '%%s\000' "$@"
printf guarded >&2
exit 75
`, sh, fd)
	root := t.TempDir()
	source := filepath.Join(root, "authorized-export")
	runtimeWrite(t, filepath.Join(source, fixtureStore), script, 0o700)
	if err = os.Mkdir(filepath.Join(source, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink("../"+fixtureStore, filepath.Join(source, "bin/paper")); err != nil {
		t.Fatal(err)
	}
	provisioner := filepath.Join(root, "runner")
	runtimeWrite(t, provisioner, "invented-manager", 0o700)
	cfg := ToolConfig{
		Entry: "paper-shell", LockSHA256: runtimeHash("pin"), Project: "paper", TrustDomain: "blue",
		CacheRoot: filepath.Join(root, "cold"), LockedSource: source, Provisioner: provisioner,
		Runner:      &fleetv1.FleetComponent{Version: "one", Sha256: runtimeHash("invented-manager")},
		Environment: map[string]string{"APPROVED": "yes", "ORRERY_GATE_REPORT": "result"},
	}
	cfg.ClosureSHA256, err = MeasureClosure(t.Context(), source, cfg)
	if err != nil {
		t.Fatal(err)
	}
	fence := protocolFence()
	fence.BoardGeneration = proto.Uint64(0)
	manifest := &wire.Manifest{
		Tree:                "pkg",
		InstalledTreeSha256: runtimeHash("installed"),
		Argv:                []string{"paper", "blue paper", "", "--", "$HOME", "a\nb", "; exit 0", "'quote'"},
		Pins: &fleetv1.FleetPins{
			ToolEntry:  cfg.Entry,
			LockPath:   "pkg/tool.lock",
			LockSha256: cfg.LockSHA256,
			Runner:     proto.CloneOf(cfg.Runner),
		},
		Tool:       &wire.Tool{ClosureSha256: cfg.ClosureSHA256, Cache: wire.Cache_CACHE_PROJECT},
		Comparison: &wire.Comparison{Base: &fleetv1.FleetRevision{Commit: "base"}},
		Outputs: &wire.OutputPolicy{
			Outputs: []*wire.Output{{Path: "result", Delivery: wire.Delivery_DELIVERY_LOCAL}},
		},
		DeviceIds: []string{
			"selected",
		},
		OriginOnly:   true,
		Origin:       proto.CloneOf(fence.Machine),
		SiteInputIds: []string{"sample"},
	}
	local := LocalInput{Target: "private/sample", Path: filepath.Join(root, "sample"), SHA256: runtimeHash("local")}
	runtimeWrite(t, local.Path, "local", 0o600)
	policy := Policy{
		Tool:       cfg,
		Devices:    map[string][]string{"selected": {"/dev/null"}, "other": {"/dev/zero"}},
		SiteInputs: map[string]LocalInput{"sample": local},
	}
	installed := Installed{
		Workspace:  Workspace{Plan: Plan{Fence: fence, Manifest: manifest}, Policy: policy},
		TreeSHA256: manifest.InstalledTreeSha256,
		Inputs:     []LocalInput{local},
	}
	return runtimeWorkspace(t, installed)
}

func runtimeWorkspace(t *testing.T, installed Installed) Installed {
	t.Helper()
	root := t.TempDir()
	installed.Workspace.Root = root
	installed.Tree = filepath.Join(root, "work")
	installed.Home = filepath.Join(root, "home")
	installed.Temp = filepath.Join(root, "temp")
	installed.Reports = filepath.Join(root, "reports")
	for _, dir := range []string{installed.Home, installed.Temp, installed.Reports} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	runtimeWrite(t, filepath.Join(installed.Tree, "tool.lock"), "pin", 0o600)
	plan := &installed.Workspace.Plan
	plan.Fence = proto.CloneOf(plan.Fence)
	plan.Manifest = proto.CloneOf(plan.Manifest)
	plan.Fence.AttemptId = filepath.Base(root)
	runtimeSeal(t, *plan)
	return installed
}

func runtimeSeal(t *testing.T, plan Plan) {
	t.Helper()
	digest, err := ManifestSHA256(plan.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	plan.Fence.ManifestSha256 = digest
}

func runtimeProvision(t *testing.T, installed Installed, env Environment) {
	t.Helper()
	cfg := installed.Workspace.Policy.Tool
	if env.ClosureSHA256 != cfg.ClosureSHA256 || len(env.Mounts) != 2 || !withinRuntime(cfg.CacheRoot, env.Mounts[0]) {
		t.Fatal("wrong cold tools")
	}
	cold, err := os.ReadFile(filepath.Join(env.Mounts[0], "bin/paper"))
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(cfg.LockedSource, fixtureStore))
	if err != nil || !bytes.Equal(cold, source) {
		t.Fatal("tool bytes differ")
	}
	t.Logf(
		"cold authorized Nix layout: expected closure %s measured %s; exported tool %x installed %x",
		cfg.ClosureSHA256,
		env.ClosureSHA256,
		sha256.Sum256(source),
		sha256.Sum256(cold),
	)
	// A different trust domain must never see the same generation.
	independent := runtimeWorkspace(t, installed)
	independent.Workspace.Policy.Tool.TrustDomain = "red"
	tools := NewTools(Hooks{})
	other, err := tools.Resolve(t.Context(), independent)
	if err != nil || other.Mounts[0] == env.Mounts[0] {
		t.Fatal("trust domains mixed", err)
	}
	runtimeWrite(t, filepath.Join(env.Cache, "sentinel"), "untouched", 0o600)
	if err = os.RemoveAll(cfg.LockedSource); err != nil {
		t.Fatal(err)
	}
	reused, err := tools.Resolve(t.Context(), runtimeWorkspace(t, installed))
	if err != nil || !slices.Equal(reused.Mounts, env.Mounts) || reused.ClosureSHA256 != cfg.ClosureSHA256 ||
		reused.Cache == env.Cache {
		t.Fatal("unverified reuse or shared writable cache", err)
	}
	if _, err = os.Stat(filepath.Join(reused.Cache, "sentinel")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("previous attempt visible")
	}
	data, err := os.ReadFile(filepath.Join(env.Cache, "sentinel"))
	if err != nil || string(data) != "untouched" {
		t.Fatal("other cache damaged")
	}
	t.Logf(
		"reuse without source: expected %s measured %s; private writable caches, unrelated sentinel intact, trust domains separated",
		cfg.ClosureSHA256,
		reused.ClosureSHA256,
	)
}

func runtimeIsolation(t *testing.T, installed Installed, env Environment) {
	t.Helper()
	cmd, err := isolatedCommand(t.Context(), installed, env)
	if err != nil {
		t.Fatal(err)
	}
	argv := installed.Workspace.Plan.Manifest.Argv
	if cmd.program != installed.Workspace.Policy.Tool.Provisioner ||
		!slices.Equal(cmd.args[len(cmd.args)-len(argv):], argv) {
		t.Fatal("argv changed")
	}
	var bindings []string
	for _, arg := range cmd.args[:len(cmd.args)-len(argv)] {
		if strings.Contains(arg, "ambient-") || strings.Contains(arg, ".git") || arg == "/dev/zero" || arg == "/run" ||
			arg == "/" ||
			arg == os.Getenv("HOME") {
			t.Fatal("unexpected host exposure")
		}
		if strings.Contains(arg, "bind") {
			bindings = append(bindings, arg)
		}
	}
	if len(bindings) != 10 {
		t.Fatalf("unexpected mounts: %v", bindings)
	}
	joined := "\x00" + strings.Join(cmd.args, "\x00") + "\x00"
	for _, seq := range [][]string{
		{"--json-status-fd", "3"}, {"--unshare-pid"}, {"--unshare-user"}, {"--unshare-net"}, {"--unshare-ipc"}, {"--disable-userns"}, {"--cap-drop", "ALL"}, {"--clearenv"},
		{"--bind", installed.Tree, "/work"}, {"--chdir", "/work", "--", "paper"}, {"--bind", env.Cache, "/cache"},
		{"--bind", installed.Temp, "/tmp"}, {"--bind", installed.Home, "/home/attempt"}, {"--bind", installed.Reports, "/reports"},
		{"--ro-bind", env.Mounts[0], "/tool"}, {"--ro-bind", env.Mounts[1], "/nix/store"},
		{"--ro-bind", filepath.Join(installed.Tree, "tool.lock"), "/work/tool.lock"},
		{"--ro-bind", installed.Inputs[0].Path, "/work/private/sample"}, {"--dev-bind", "/dev/null", "/dev/null"},
	} {
		if !strings.Contains(joined, "\x00"+strings.Join(seq, "\x00")+"\x00") {
			t.Fatalf("missing isolation binding: %v", seq)
		}
	}
	t.Log(
		"production invocation: empty root, mandatory PID/user/network/IPC namespaces, no ambient home, agent, Git or host store; read-only lock, closure and origin input; only selected device",
	)
}

// Supply the cgroup files deterministically, exercising the real descriptor
// operations after admission. The name is replaced while the handle is live.
func runtimeGroupControl(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "group")
	runtimeWrite(t, filepath.Join(path, "cgroup.events"), "populated 1\nfrozen 0\n", 0o600)
	runtimeWrite(t, filepath.Join(path, "cpu.stat"), "usage_usec 77\nuser_usec 21\n", 0o600)
	runtimeWrite(t, filepath.Join(path, "cgroup.kill"), "0", 0o600)
	dir, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	group := &cgroup{dir: dir, ref: groupRef{Path: path}}
	defer group.close()
	cmd := new(exec.Cmd)
	group.attach(cmd)
	if !cmd.SysProcAttr.UseCgroupFD || cmd.SysProcAttr.CgroupFD != int(dir.Fd()) {
		t.Fatal("not born inside group")
	}
	original := filepath.Join(root, "original")
	if err = os.Rename(path, original); err != nil {
		t.Fatal(err)
	}
	runtimeWrite(t, filepath.Join(path, "cgroup.kill"), "unrelated", 0o600)
	readings := &fleetv1.FleetReadings{Actual: &fleetv1.FleetDimensions{}}
	live, err := group.sample(readings)
	if err != nil || !live || readings.GetCpuUsec() != 77 || readings.Actual.RamBytes != nil {
		t.Fatal("wrong population or measurement", err)
	}
	if err = group.kill(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{original: "1", path: "unrelated"} {
		value, readErr := os.ReadFile(filepath.Join(name, "cgroup.kill"))
		if readErr != nil || string(value) != want {
			t.Fatal("wrong cancellation target")
		}
	}
	if !errors.Is(group.remove(), errScope) {
		t.Fatal("attempted to remove a replacement group")
	}
	t.Log(
		"production scope: atomic cgroup attachment, populated descendants, CPU 77 usec and missing memory, descriptor-scoped kill protected replacement",
	)
}

func runtimeExit(t *testing.T, runner *ScopeRuntime, installed Installed, env Environment) {
	t.Helper()
	failed := &fleetv1.FleetResult{ExitStatus: proto.Int32(1)}
	for _, raw := range []string{"", `{"child-pid":3}`, `{"child-pid":3}{"exit-code":0}`} {
		if verifiedExit(strings.NewReader(raw), failed) {
			t.Fatal("runner failure became a command status")
		}
	}
	ctx := t.Context()
	scope, err := runner.Reserve(ctx, installed.Workspace.Plan.Fence)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	pulse := make(chan *fleetv1.FleetReadings, 1)
	streams := Streams{
		Stdout: &stdout,
		Stderr: &stderr,
		Pulse:  func(_ context.Context, sample *fleetv1.FleetReadings) error { pulse <- sample; return nil },
	}
	if err = runner.Start(ctx, scope, installed, env, streams); err != nil {
		t.Fatal(err)
	}
	obs, err := runner.Wait(ctx, scope)
	if err != nil || !obs.Empty || obs.State != ScopeExited || obs.Result.GetExitStatus() != 75 ||
		obs.Result.Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED {
		t.Fatalf("exit: %v %v", obs, err)
	}
	want := strings.Join(installed.Workspace.Plan.Manifest.Argv[1:], "\x00") + "\x00"
	if stdout.String() != want || stderr.String() != "guarded" {
		t.Fatal("argv or streams changed")
	}
	if len(pulse) != 1 {
		t.Fatal("missing attempt pulse")
	}
	for _, sample := range []*fleetv1.FleetReadings{<-pulse, obs.Readings} {
		if sample.AttemptId != scope.Fence.AttemptId || !proto.Equal(sample.Machine, scope.Fence.Machine) ||
			sample.WallUsec == nil ||
			*sample.WallUsec != 0 ||
			sample.GetCpuUsec() != 44 ||
			sample.Actual.GetRamBytes() != 1024 ||
			sample.Actual.VramBytes != nil ||
			sample.GpuUtilization != nil ||
			!slices.Equal(sample.DeviceIds, []string{"selected"}) {
			t.Fatalf("measurements %v", sample)
		}
	}
	recovered, err := NewRuntime(Hooks{}).Inspect(ctx, scope)
	if err != nil || !proto.Equal(recovered.Result, obs.Result) || !proto.Equal(recovered.Readings, obs.Readings) {
		t.Fatal("exit not durable", err)
	}
	if runner.Start(ctx, scope, installed, env, streams) == nil {
		t.Fatal("replayed completed scope")
	}
	t.Logf(
		"real child: exact literal argv including empty, newline and shell metacharacters; guarded stdout/stderr; environment and inheritable descriptor canaries absent; recovered status %d, pulse + final CPU %d usec RAM %d wall measured zero, GPU/VRAM absent",
		obs.Result.GetExitStatus(),
		obs.Readings.GetCpuUsec(),
		obs.Readings.Actual.GetRamBytes(),
	)
}

func runtimeStop(t *testing.T, runner *ScopeRuntime, installed Installed, env Environment, manager *runtimeServices) {
	t.Helper()
	ctx := t.Context()
	start := func() (Scope, *runtimeService) {
		work := runtimeWorkspace(t, installed)
		work.Workspace.Plan.Manifest.Argv = []string{"paper", "block"}
		runtimeSeal(t, work.Workspace.Plan)
		private, err := NewTools(Hooks{}).Resolve(ctx, work)
		if err != nil || private.Cache == env.Cache {
			t.Fatal("stop workspace", err)
		}
		if err = unix.Mkfifo(filepath.Join(work.Tree, "hold"), 0o600); err != nil {
			t.Fatal(err)
		}
		scope, err := runner.Reserve(ctx, work.Workspace.Plan.Fence)
		if err != nil {
			t.Fatal(err)
		}
		reader, writer := io.Pipe()
		if err = runner.Start(ctx, scope, work, private, Streams{Stdout: writer, Stderr: io.Discard}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { reader.Close(); writer.Close(); runner.Stop(ctx, scope); runner.Wait(ctx, scope) })
		ready := make([]byte, 5)
		if _, err = io.ReadFull(reader, ready); err != nil || string(ready) != "ready" {
			t.Fatal("missing child handshake")
		}
		return scope, manager.groups[scope.ID]
	}
	target, service := start()
	other, _ := start()
	recovered := NewRuntime(Hooks{Clock: runner.clock})
	recovered.manager = manager
	stale := target
	stale.Incarnation = other.Incarnation
	if recovered.Stop(ctx, stale) == nil {
		t.Fatal("stale scope accepted")
	}
	manager.mu.Lock()
	service.ref.Inode++
	manager.mu.Unlock()
	if recovered.Stop(ctx, target) == nil {
		t.Fatal("reused group accepted")
	}
	manager.mu.Lock()
	service.ref.Inode--
	manager.mu.Unlock()
	if err := recovered.Stop(ctx, target); err != nil {
		t.Fatal(err)
	}
	obs, err := runner.Wait(ctx, target)
	if err != nil || !obs.Empty || obs.Result.GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED ||
		obs.Result.ExitStatus != nil ||
		!service.removed {
		t.Fatal("stop not drained", err)
	}
	live, err := recovered.Inspect(ctx, other)
	if err != nil || live.Empty || live.State != ScopeLive {
		t.Fatal("unrelated process stopped", err)
	}
	if err = runner.Stop(ctx, other); err != nil {
		t.Fatal(err)
	}
	if obs, err = runner.Wait(ctx, other); err != nil || !obs.Empty {
		t.Fatal("second scope not drained", err)
	}
	t.Log(
		"restart matched reserved group; stale incarnation and reused group refused; scoped stop drained child and descendant membership, unrelated child remained live",
	)
}

func runtimeRefusals(
	t *testing.T,
	runner *ScopeRuntime,
	installed Installed,
	env Environment,
	manager *runtimeServices,
) {
	t.Helper()
	before := len(manager.groups)
	refuse := func(reason string, work Installed, tools Environment) {
		runtimeSeal(t, work.Workspace.Plan)
		scope, err := runner.Reserve(t.Context(), work.Workspace.Plan.Fence)
		if err != nil {
			t.Fatal(err)
		}
		if runner.Start(t.Context(), scope, work, tools, Streams{Stdout: io.Discard, Stderr: io.Discard}) == nil ||
			len(manager.groups) != before {
			t.Fatalf("%s reached process creation", reason)
		}
		t.Logf("%s refused before execution", reason)
	}
	pending, err := runner.Reserve(t.Context(), installed.Workspace.Plan.Fence)
	if err != nil || runner.Stop(t.Context(), pending) != nil {
		t.Fatal("could not fence pending launch", err)
	}
	if runner.Start(t.Context(), pending, installed, env, Streams{Stdout: io.Discard, Stderr: io.Discard}) == nil ||
		len(manager.groups) != before {
		t.Fatal("launch after cancellation")
	}
	changed := env
	changed.Mounts = []string{"/"}
	refuse("forged mount", installed, changed)
	wrong := installed
	wrong.Workspace.Plan = Plan{
		Fence:    proto.CloneOf(installed.Workspace.Plan.Fence),
		Manifest: proto.CloneOf(installed.Workspace.Plan.Manifest),
	}
	wrong.Workspace.Plan.Manifest.Pins.ToolEntry = "other"
	refuse("wrong entry", wrong, env)
	wrong.Workspace.Plan.Manifest.Pins.ToolEntry = installed.Workspace.Policy.Tool.Entry
	wrong.Workspace.Plan.Manifest.Tool.ClosureSha256 = runtimeHash("other")
	refuse("wrong closure pin", wrong, env)
	wrong.Workspace.Plan.Manifest = proto.CloneOf(installed.Workspace.Plan.Manifest)
	wrong.Workspace.Plan.Manifest.OriginOnly = false
	refuse("portable site input", wrong, env)
	wrong.Workspace.Plan.Manifest.OriginOnly = true
	wrong.Workspace.Plan.Manifest.Outputs.Outputs[0].Delivery = wire.Delivery_DELIVERY_RETURN
	refuse("off-site report with site input", wrong, env)
	lock := filepath.Join(installed.Tree, "tool.lock")
	runtimeWrite(t, lock, "changed", 0o600)
	refuse("wrong lock bytes", installed, env)
	runtimeWrite(t, lock, "pin", 0o600)
	provisioner := installed.Workspace.Policy.Tool.Provisioner
	runtimeWrite(t, provisioner, "substituted", 0o700)
	refuse("wrong runner bytes", installed, env)
	runtimeWrite(t, provisioner, "invented-manager", 0o700)
	runtimeWrite(t, filepath.Join(env.Mounts[0], fixtureStore), "corrupt", 0o700)
	refuse("changed cached closure content", installed, env)
}

// Replace only the kernel manager and namespace setup. Spawn the provisioned
// executable through the production pipe, status, supervision and exit path.
type runtimeServices struct {
	mu     sync.Mutex
	groups map[string]*runtimeService
}

type runtimeService struct {
	ref                groupRef
	cmd                *exec.Cmd
	populated, removed bool
}

func (m *runtimeServices) create(id string) (groupRef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ref := groupRef{Path: id, Boot: "boot", Inode: 1}
	m.groups[id] = &runtimeService{ref: ref, populated: true}
	return ref, nil
}

func (m *runtimeServices) open(ref groupRef) (processGroup, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.groups[ref.Path]
	if s == nil || s.removed || ref != s.ref {
		return processGroup{}, errScope
	}
	return processGroup{
		attach: s.attach,
		kill: func() error {
			m.mu.Lock()
			defer m.mu.Unlock()
			err := s.cmd.Process.Kill()
			if err != nil && !errors.Is(err, os.ErrProcessDone) {
				return err
			}
			s.populated = false
			return nil
		},
		sample: func(sample *fleetv1.FleetReadings) (bool, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			sample.CpuUsec = proto.Int64(44)
			sample.Actual.RamBytes = proto.Int64(1024)
			return s.populated, nil
		},
		remove: func() error {
			m.mu.Lock()
			defer m.mu.Unlock()
			if s.populated {
				return errScope
			}
			s.removed = true
			return nil
		},
		close: func() error { return nil },
	}, nil
}

func (s *runtimeService) attach(cmd *exec.Cmd) {
	s.cmd = cmd
	var tools string
	for i, arg := range cmd.Args {
		switch arg {
		case "--ro-bind":
			if cmd.Args[i+2] == "/tool" {
				tools = cmd.Args[i+1]
			}
		case "--bind":
			if cmd.Args[i+2] == "/work" {
				cmd.Dir = cmd.Args[i+1]
			}
		case "--setenv":
			cmd.Env = append(cmd.Env, cmd.Args[i+1]+"="+cmd.Args[i+2])
		case "--":
			cmd.Args = cmd.Args[i+1:]
			cmd.Path = filepath.Join(tools, "bin", cmd.Args[0])
			return
		}
	}
}

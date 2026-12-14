package fleettransport

import (
	"bytes"
	"context"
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

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const paperCommand = `#!%s
set -eu
printf '{"child-pid":%%d}\n' "$$" >&3
trap 'printf "{\"exit-code\":%%d}\n" "$?" >&3' EXIT
[ -z "${AWS_SECRET_ACCESS_KEY+x}${SSH_AUTH_SOCK+x}" ] && [ ! -e ambient ] && [ ! -e local/private ] || exit 92
[ -x 'edit me' ] && [ ! -e remove ] && [ -f 'new file' ] || exit 93
printf '%%s\000' "$@" > "$ORRERY_REPORTS/report"
printf 'dump:INK-CANARY' > "$ORRERY_REPORTS/core.dump"
printf 'started:INK-CANARY\n'
read -r answer < hold
printf 'base=%%s\n' "$ORRERY_GATE_BASE"
printf 'end' >&2
exit "${answer}"
`

type paperKit struct {
	sourceFixture
	helper string
	pin    *fv.FleetComponent
	tool   ToolConfig
}

func makePaper(t *testing.T) paperKit {
	t.Helper()
	root := t.TempDir()
	helper := filepath.Join(root, "worker")
	build := exec.CommandContext(
		t.Context(),
		"go",
		"build",
		"-buildmode=exe",
		"-o",
		helper,
		"../../cmd/orrery-fleet-worker",
	)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if data, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build worker: %v %s", err, data)
	}
	fx := fixtureSource(t, "")
	declaration := strings.NewReplacer(`"origin"`, `"portable"`, `["local/private"]`, `[]`, `["report"]`, `["report","core.dump"]`, `"local"`, `"return"`, `dump="deny"`, `dump="return"`).
		Replace(sourceProfile)
	runtimeWrite(t, filepath.Join(fx.repo, fleet.DeclarationPath), "version=1\n"+declaration, 0o600)
	sourceGit(t, fx.repo, "commit", "-m", "portable", "--", fleet.DeclarationPath)
	fx.installed = sourceGit(t, fx.repo, "rev-parse", "HEAD")
	sourceGit(t, fx.repo, "update-ref", fleet.InstalledRef, fx.installed)
	fx.execution.Binding.Selection.InstalledCommit = fx.installed
	sh, err := exec.LookPath("sh")
	sourceOK(t, err)
	tool := fx.access.Policy.Tool
	tool.Project, tool.TrustDomain = "stationery", "blue"
	tool.Provisioner = filepath.Join(root, "runner")
	runtimeWrite(t, tool.Provisioner, "component", 0o700)
	tool.LockedSource = filepath.Join(root, "export")
	runtimeWrite(t, filepath.Join(tool.LockedSource, "bin/fixture"), fmt.Sprintf(paperCommand, sh), 0o755)
	// Reconstruct the digest independently of the worker walk: no environment,
	// exactly two directories and one executable in this export.
	tool.ClosureSHA256 = fixtureHash(fmt.Sprintf("%q\nnull\n%q %o %q\n%q %o %q\n%q %o %q\n",
		[]string{"fixture", fixtureHash("locked"), "v1", fixtureHash("component")},
		"", os.ModeDir, "", "/bin", os.ModeDir, "", "/bin/fixture", 0o111, fixtureHash(fmt.Sprintf(paperCommand, sh))))
	return paperKit{
		fx,
		helper,
		&fv.FleetComponent{Version: "paper", Sha256: fixtureHash(string(routeFile(t, helper)))},
		tool,
	}
}

// Use the Runtime proof's unprivileged service boundary instead of requiring
// delegated host cgroups. Map the reports bind too. Start, pipes, guarded
// status, exit, drain, scope records and the exported executable are real.
type paperServices struct{ *runtimeServices }

func (m paperServices) open(ref groupRef) (processGroup, error) {
	g, err := m.runtimeServices.open(ref)
	if err != nil {
		return g, err
	}
	attach := g.attach
	g.attach = func(cmd *exec.Cmd) {
		i := slices.Index(cmd.Args, "/reports")
		reports := cmd.Args[i-1]
		attach(cmd)
		cmd.Env[slices.Index(cmd.Env, "ORRERY_REPORTS=/reports")] = "ORRERY_REPORTS=" + reports
	}
	return g, nil
}

type paperClock struct{ *controllerRig }

func (paperClock) After(time.Duration) <-chan time.Time { return nil }

type paperRun struct {
	*controllerRig
	paperKit
	controller     *JournalController
	worker         *Worker
	destination    WorkerConfig
	config         ExecutorConfig
	manager        paperServices
	policy         Policy
	peer           *os.File
	detach         context.CancelFunc
	sessions       sync.WaitGroup
	received, sent bytes.Buffer
	output         map[wire.Channel]string
	pulse          bool
	pause          func(context.Context, string) error
	answer         string
}

func (p *paperRun) Identify(context.Context) (WorkerIdentity, error) {
	return WorkerIdentity{
		Observation: p.access.Endpoint.Observation,
		Helper:      p.pin,
		Runner:      p.tool.Runner,
		AsOf:        p.Now(),
	}, nil
}
func (p *paperRun) Authorize(_ context.Context, f *wire.Frame) (Policy, error) {
	if !matchesGrant(p.exec.Grant, f.Fence) {
		return Policy{}, errWorkerAuthority
	}
	return p.policy, nil
}
func (p *paperRun) session(ctx context.Context, e Endpoint) (*os.File, error) {
	if !e.Local || e.Worker.Name != "paper-box" {
		return nil, errRoute
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	owner := os.NewFile(uintptr(pair[0]), "owner")
	session, cancel := context.WithCancel(ctx)
	p.peer, p.detach = owner, cancel
	p.sessions.Go(func() {
		defer owner.Close()
		defer cancel()
		if serveErr := p.worker.Serve(
			session,
			io.TeeReader(owner, &p.received),
			io.MultiWriter(&p.sent, owner),
		); serveErr != nil && session.Err() == nil && !errors.Is(serveErr, errResidue) &&
			!errors.Is(serveErr, unix.ECONNRESET) {
			p.t.Errorf("worker: %v", serveErr)
		}
	})
	return os.NewFile(uintptr(pair[1]), "session"), nil
}
func (p *paperRun) Progress(ctx context.Context, f *wire.Fence, b *wire.Progress) error {
	if !matchesGrant(p.exec.Grant, f) || int64(len(p.output[b.Channel])) != b.Offset {
		return ErrFrame
	}
	p.output[b.Channel] += string(b.Redacted)
	if b.Channel != wire.Channel_CHANNEL_STDOUT || b.Offset != 0 {
		return nil
	}
	if string(b.Redacted) != "started:[redacted]\n" {
		return ErrFrame
	}
	return p.pause(ctx, "execution")
}
func (p *paperRun) Pulse(_ context.Context, _ *wire.Fence, r *fv.FleetReadings) error {
	if r.GetCpuUsec() != 44 {
		return ErrFrame
	}
	p.pulse = true
	return nil
}
func (p *paperRun) inventory() {
	pr := p.access.Candidate.Profile
	machine := p.exec.Grant.Request.Origin
	route := pr.Routes[0]
	p.exec.Route = route
	sample := fleet.Observation{
		Host:       "paper-box",
		Machine:    machine,
		Freshness:  p.fresh(),
		Platform:   pr.Capabilities.Platform,
		Toolchains: []fleet.Toolchain{pr.Toolchain},
		Hardware:   fleet.Dimensions{CPUCores: proto.Float64(4)},
	}
	host := fleet.Authority{Name: sample.Host, OriginPC: true, Worker: true, Machine: machine}
	reach := fleet.Reach{Origin: machine, Destination: machine, Route: route}
	p.access.Endpoint = Endpoint{Local: true, Observation: sample, Worker: host, Reach: reach, Helper: p.pin}
	candidate := &p.access.Candidate
	candidate.Route = route
	candidate.Outputs = []fleet.Artifact{{Path: "core.dump", Dump: true, Regular: true, Delivery: fleet.DeliveryReturn}}
	candidate.Inventory = fleet.Inventory{
		Policy:    p.exec.Binding.Policy,
		OutputCap: pr.Outputs,
		Hosts:     []fleet.Authority{host},
		Routes:    []fleet.Reach{reach},
		Known:     fleet.Catalog{Platforms: []string{sample.Platform}, Entries: []string{pr.Toolchain.Entry}},
		Classes:   []fleet.Class{{Name: route.Class, Hosts: []string{host.Name}, Reach: []string{host.Name}}},
		Facts: fleet.Facts{
			AsOf:     p.Now(),
			Origin:   sample,
			Machines: []fleet.Observation{sample},
			Leases:   []*fv.FleetRecord{p.exec.Grant.Lease},
		},
	}
}

func (k paperKit) start(t *testing.T) *paperRun {
	t.Helper()
	fx := k.sourceFixture
	fx.access.Policy.Tool = k.tool
	fx.access.Policy.Redactions = [][]byte{[]byte("INK-CANARY")}
	fx.access.Policy.AllowSource = func(_ context.Context, m Material) error {
		if bytes.Contains(m.Object.Data, []byte("CANARY")) {
			return errSource
		}
		return nil
	}
	bindSource(t, &fx)
	r := &controllerRig{
		t:      t,
		key:    Key{"work", "attempt"},
		path:   filepath.Join(t.TempDir(), "journal"),
		exec:   fx.execution,
		access: fx.access,
	}
	storetest.Seed(t, r.path)
	r.restart()
	t.Cleanup(func() { r.check(r.Store.Close()) })
	g := r.exec.Grant
	r.check(r.SaveFleetRequest(t.Context(), g.Request))
	r.appendRecords(g.Board, g.Ruling, g.Lease, g.Attempt)
	p := &paperRun{
		controllerRig: r,
		paperKit:      k,
		policy:        r.access.Policy,
		manager:       paperServices{&runtimeServices{groups: map[string]*runtimeService{}}},
		output:        make(map[wire.Channel]string),
		answer:        "75",
	}
	p.inventory()
	p.exec.Observe = p
	p.pause = func(context.Context, string) error { return nil }
	p.policy.Tool.CacheRoot = filepath.Join(t.TempDir(), "cold")
	hooks := Hooks{Clock: paperClock{r}}
	runner := NewRuntime(hooks)
	runner.manager = p.manager
	p.destination = WorkerConfig{Hooks: hooks, PrivateRoot: t.TempDir(), Authority: p, Runtime: runner}
	p.destination.Barrier = p.workerBarrier
	p.config = ExecutorConfig{
		Hooks:            hooks,
		Journal:          r.Store,
		Authority:        r,
		BootstrapBusy:    &routeFacts{root: t.TempDir() + "/"},
		PrivateRoot:      t.TempDir(),
		HelperExecutable: k.helper,
		LocalSession:     p.session,
	}
	p.config.Barrier = func(ctx context.Context, _ Key, b Boundary) error { return p.pause(ctx, "controller-"+string(b)) }
	runtimeWrite(t, filepath.Join(p.destination.PrivateRoot, "unrelated"), "untouched", 0o600)
	var err error
	p.check(os.Chmod(p.destination.PrivateRoot, 0o700))
	p.check(os.Chmod(p.config.PrivateRoot, 0o700))
	p.worker, err = NewWorker(t.Context(), p.destination)
	p.check(err)
	p.controller, err = NewExecutor(p.config)
	p.check(err)
	t.Cleanup(p.teardownPaper)
	return p
}

func (p *paperRun) loadOwner() Ownership {
	o, _, err := (ownershipFiles{p.destination.PrivateRoot}).Load(p.t.Context(), p.key)
	p.check(err)
	return o
}
func (p *paperRun) workerBarrier(ctx context.Context, k Key, b Boundary) error {
	if b == BeforeLaunch {
		o, _, err := (ownershipFiles{p.destination.PrivateRoot}).Load(ctx, k)
		if err != nil {
			return err
		}
		if err := unix.Mkfifo(filepath.Join(o.Root, checkout, "hold"), 0o600); err != nil {
			return err
		}
	}
	return p.pause(ctx, "worker-"+string(b))
}
func (p *paperRun) finishCommand(ctx context.Context) error {
	o, _, err := (ownershipFiles{p.destination.PrivateRoot}).Load(ctx, p.key)
	if err != nil {
		return err
	}
	observation, err := p.destination.Runtime.Inspect(ctx, o.Scope)
	if err != nil {
		return err
	}
	if observation.State != ScopeLive || observation.Empty || o.Receipt != nil {
		return errors.New("progress was not live")
	}
	f, err := os.OpenFile(filepath.Join(o.Root, checkout, "hold"), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, p.answer)
	return errors.Join(err, f.Close())
}
func (p *paperRun) teardownPaper() {
	if p.t.Failed() {
		if err := p.stopPaper(); err != nil {
			p.t.Errorf("paper teardown: %v", err)
		}
	}
}

func (p *paperRun) stopPaper() (err error) {
	// The last successfully opened worker retains the exact scope and
	// fenced busy marker even if a replacement could not recover.
	ctx := context.WithoutCancel(p.t.Context())
	a := p.worker.destination.attempt(p.key)
	a.mu.Lock()
	defer a.mu.Unlock()
	o := a.owner
	if a.lock == nil && o.BusyID != "" && o.Cleanup == nil {
		// After handoff, never retire another owner's marker. Recheck
		// the checkpoint under the same directory fence as recovery.
		if err := a.takeLock(); err != nil {
			return err
		}
		defer func() {
			err = errors.Join(err, a.lock.Close())
			a.lock = nil
		}()
		_, rev, loadErr := a.State.Load(ctx, a.key)
		if loadErr != nil || rev != a.revision || !a.matches() {
			return errors.Join(errResidue, loadErr)
		}
	}
	if o.Scope.ID != "" {
		if err := p.destination.Runtime.Stop(ctx, o.Scope); err != nil {
			return fmt.Errorf("stop paper scope: %w", err)
		}
	}
	if o.BusyID != "" {
		if err := a.Busy.Release(ctx, o.Plan.Fence, o.BusyID); err != nil {
			return fmt.Errorf("release paper marker: %w", err)
		}
	}
	return nil
}

func TestFleetR7_EndToEnd(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SSH_AUTH_SOCK", "agent-CANARY")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "credential-CANARY")
	kit := makePaper(t)
	for _, code := range []string{"0", "75"} {
		t.Run("cold-exit-"+code, func(t *testing.T) {
			p := kit.start(t)
			p.answer = code
			if _, err := os.Lstat(p.policy.Tool.CacheRoot); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("warm destination")
			}
			p.exercise(t, "execution", func() { p.compareInput(t); p.check(p.finishCommand(t.Context())) })
			p.verifyCaller(t)
			p.auditClean(t, true)
			if code == "0" {
				p.rejectTampering(t)
			}
		})
	}
	t.Run("wrong-lock", func(t *testing.T) {
		p := kit.start(t)
		p.policy.Tool.LockSHA256 = fixtureHash("wrong")
		report, err := p.controller.Execute(t.Context(), p.exec)
		p.sessions.Wait()
		if err != nil || report.Cleanup == nil || report.ResultID != "" || len(p.manager.groups) != 0 {
			t.Fatalf("wrong lock launched or unresolved: %v %v", report, err)
		}
		if _, err = os.Stat(p.policy.Tool.CacheRoot); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("provisioned wrong lock")
		}
		t.Logf(
			"wrong destination lock %s != declared %s: no provision, scope, command or result",
			p.policy.Tool.LockSHA256,
			p.tool.LockSHA256,
		)
		p.auditClean(t, false)
	})
}

func (p *paperRun) compareInput(t *testing.T) {
	t.Helper()
	o := p.loadOwner()
	root := filepath.Join(o.Root, checkout)
	if root == p.repo || sourceGit(t, root, "rev-parse", "HEAD") != p.head ||
		sourceGit(t, root, "merge-base", "HEAD", "origin/main") != p.base ||
		p.base == p.head {
		t.Fatal("wrong Git identity")
	}
	objects := sourceGit(t, root, "cat-file", "--batch-all-objects", "--batch-check=%(objectname)")
	if strings.Contains(objects, p.sourceFixture.history) || strings.Contains(objects, p.installed) {
		t.Fatal("excess history")
	}
	files := map[string]string{}
	for _, name := range []string{"edit me", "kit/tool", "kit/lock", "new file", "samples/public", ".gitattributes", ".gitignore", "-literal name"} {
		files[name] = string(routeFile(t, filepath.Join(root, name)))
	}
	base := map[string]string{}
	for _, name := range strings.Split(sourceGit(t, p.repo, "ls-tree", "-r", "--name-only", p.base), "\n") {
		data := sourceGit(t, root, "show", p.base+":"+name)
		if name == ".gitattributes" || name == ".gitignore" {
			data += "\n"
		}
		base[name] = data
	}
	sum, original := fixtureDigest(files, "edit me", "kit/tool"), fixtureDigest(base)
	m := o.Plan.Manifest
	if m.InstalledTreeSha256 != sum || original != m.Comparison.Base.Sha256 || files["edit me"] != "approved" ||
		files["samples/public"] != "portable" ||
		files["new file"] != "added" ||
		base["kit/tool"] != "base version" ||
		files["kit/tool"] != "head version" {
		t.Fatal("source mismatch")
	}
	dirs, err := os.ReadDir(p.policy.Tool.CacheRoot)
	p.check(err)
	if len(dirs) != 1 {
		t.Fatal("expected one cold generation")
	}
	generation := filepath.Join(p.policy.Tool.CacheRoot, dirs[0].Name())
	closure, err := MeasureClosure(t.Context(), generation, p.policy.Tool)
	p.check(err)
	if closure != p.tool.ClosureSHA256 ||
		!bytes.Equal(
			routeFile(t, filepath.Join(generation, "bin/fixture")),
			routeFile(t, filepath.Join(p.tool.LockedSource, "bin/fixture")),
		) {
		t.Fatal("tool mismatch")
	}
	t.Logf(
		"cold isolated destination: Git HEAD=%s base=%s; measured source=%s (edit/add/delete + portable) base=%s closure=%s equal independent pins; no prior history; progress before exit",
		p.head,
		p.base,
		sum,
		original,
		closure,
	)
}

func (p *paperRun) verifyCaller(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	commit, err := p.controller.ReadResult(ctx, p.key)
	p.check(err)
	receipt := commit.Receipt
	m := p.loadOwner().Plan.Manifest
	if receipt.InstalledTreeSha256 != m.InstalledTreeSha256 || receipt.ClosureSha256 != p.tool.ClosureSHA256 ||
		!proto.Equal(receipt.Base, m.Comparison.Base) ||
		!slices.Equal(m.Argv, []string{"fixture", "two words", "*"}) {
		t.Fatal("caller provenance mismatch")
	}
	sample := receipt.Readings
	if !p.pulse || sample.GetCpuUsec() != 44 || sample.Actual.GetRamBytes() != 1024 || sample.WallUsec == nil ||
		!proto.Equal(commit.Readings.GetReadings(), sample) {
		t.Fatal("wrong scoped readings")
	}
	wantOut := "started:[redacted]\nbase=" + p.base + "\n"
	if receipt.Result.ExitStatus == nil || fmt.Sprint(*receipt.Result.ExitStatus) != p.answer ||
		p.output[wire.Channel_CHANNEL_STDOUT] != wantOut ||
		p.output[wire.Channel_CHANNEL_STDERR] != "end" ||
		receipt.Stdout.Sha256 != fixtureHash(wantOut) ||
		receipt.Stderr.Sha256 != fixtureHash("end") {
		t.Fatal("caller status or stream mismatch")
	}
	t.Logf(
		"caller status=%s argv=%q stdout=%q stderr=end; CPU=%dus RAM=%d wall=%dus equal scope sample; stdout/stderr SHA256=%s/%s; receipt source, base and tool pins match",
		p.answer,
		p.exec.Binding.Argv,
		wantOut,
		sample.GetCpuUsec(),
		sample.Actual.GetRamBytes(),
		sample.GetWallUsec(),
		receipt.Stdout.Sha256,
		receipt.Stderr.Sha256,
	)
	want := map[string]string{"report": "two words\x00*\x00", "core.dump": "dump:[redacted]"}
	for _, a := range receipt.Artifacts {
		path := a.Output.Path
		ref := a.Evidence
		reader, openErr := p.controller.OpenResult(ctx, p.key, ref.ArtifactId)
		p.check(openErr)
		b, readErr := io.ReadAll(reader)
		p.check(errors.Join(readErr, reader.Close()))
		if string(b) != want[path] || ref.Sha256 != fixtureHash(want[path]) || ref.SizeBytes != int64(len(b)) {
			t.Fatal("artifact mismatch")
		}
		t.Logf("caller %s=%q SHA256=%s matches", path, b, ref.Sha256)
		delete(want, path)
	}
	if len(want) != 0 {
		t.Fatal("missing returned artifacts")
	}
}

// Exercise the journal-backed reader after transport cleanup, not just the
// leaf verifier. A link to otherwise correct bytes must still be refused.
func (p *paperRun) rejectTampering(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	commit, err := p.controller.ReadResult(ctx, p.key)
	p.check(err)
	ref := commit.Receipt.Artifacts[0].Evidence
	reject := func(id string) {
		r, openErr := p.controller.OpenResult(ctx, p.key, id)
		if !errors.Is(openErr, errReturnIntegrity) || r != nil {
			t.Fatal("unsafe caller read")
		}
	}
	reject("../" + ref.ArtifactId)
	id, err := messageDigest(commit.Fence)
	p.check(err)
	blob := filepath.Join(p.config.PrivateRoot, "returns", id, blobPrefix+ref.Sha256)
	outside := filepath.Join(t.TempDir(), "copy")
	p.check(os.Rename(blob, outside))
	p.check(os.Symlink(outside, blob))
	reject(ref.ArtifactId)
	p.check(os.Remove(blob))
	data := routeFile(t, outside)
	if fixtureHash(string(data)) != ref.Sha256 {
		t.Fatal("changed unrelated bytes")
	}
	data[0] ^= 1
	p.check(os.WriteFile(blob, data, 0o600))
	reject(ref.ArtifactId)
	t.Log("caller denied traversal id, symlink to matching bytes, and same-size corruption; unrelated copy unchanged")
}

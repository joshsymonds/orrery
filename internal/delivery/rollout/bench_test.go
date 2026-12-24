package rollout_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery/publication"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
)

const (
	// crashEnv has TestControllerProcess run as a controller that dies at a chosen moment.
	crashEnv = "ORRERY_ROLLOUT_TEST_CRASH"
	// serviceArg has the test binary, published as a compiled service, run until its input ends.
	serviceArg = "example-service"

	earlier  = "#!/bin/sh\necho earlier\n"
	accepted = "#!/bin/sh\necho accepted\n"
)

// Where a controller process is killed.
const (
	diesBeforeReceipt   = "the file is replaced and the receipt is not saved"
	diesBeforeWrite     = "the intent is saved and the file is not replaced"
	diesBetweenReports  = "the first Director is told and the second is not"
	diesAfterActivation = "the service was restarted and that is not saved"
)

var errStale = errors.New("the record has moved on")

// policy is what the disposable controller decides permits from. The tests change it between and during calls.
type policy struct {
	Approvals    []string
	GrantExpires time.Time
	Opens        time.Time
	Closes       time.Time
	Hold         string
	// AssembledOn is the base of the accepted assembly, and Base is where the base is now.
	AssembledOn, Base string
	LocalCheck        string
	HostedCI          string
}

// bench is a disposable controller, its durable directory and the destinations it publishes to. Everything it knows is
// on disk, so a process that opens the same directory continues from there.
type bench struct {
	root  string
	clock clock.Clock
	drive *clock.Driver
	dies  string
	// permitting runs before each answer to Permit, with the number of the question.
	permitting func(question int)
	questions  int
	reportErr  error
}

func newBench(t *testing.T) *bench {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"store", "trusted", "first", "second", "clock"} {
		if err = os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	drive, err := clock.NewDriver(filepath.Join(root, "clock"), time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{root: root, drive: drive}
	b.open(t)
	b.trust(t, accepted)
	b.allow(t, policy{Approvals: []string{"publish"}, LocalCheck: "passed"})
	return b
}

func (b *bench) open(t *testing.T) {
	t.Helper()
	driven, err := clock.OpenDriven(b.drive.Path())
	if err != nil {
		t.Fatal(err)
	}
	b.clock = driven
	t.Cleanup(func() {
		if closeErr := driven.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
}

func (b *bench) path(parts ...string) string {
	return filepath.Join(append([]string{b.root}, parts...)...)
}

func (b *bench) engine() rollout.Engine {
	return rollout.Engine{Store: publication.Store{Dir: b.path("store")}, Clock: b.clock, Hooks: b}
}

func (b *bench) allow(t *testing.T, p policy) {
	t.Helper()
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	write(t, b.path("policy.json"), string(data), 0o600)
}

// trust puts content in the trusted storage that Retrieve reads.
func (b *bench) trust(t *testing.T, content string) string {
	t.Helper()
	digest := digestOf(content)
	write(t, b.path("trusted", digest), content, 0o600)
	return digest
}

// recorded returns the durable state, or nil.
func (b *bench) recorded() (*rollout.State, error) {
	data, err := os.ReadFile(b.path("state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state rollout.State
	return &state, json.Unmarshal(data, &state)
}

func (b *bench) Save(_ context.Context, state rollout.State) error {
	held, err := b.recorded()
	if err != nil {
		return err
	}
	if held == nil && state.Version != 1 || held != nil && state.Version != held.Version+1 {
		return errStale
	}
	if held != nil && b.dies == diesBeforeReceipt && len(state.Receipts()) > len(held.Receipts()) {
		die()
	}
	if held != nil && b.dies == diesAfterActivation && activated(state) > activated(*held) {
		die()
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err = os.WriteFile(b.path("next.json"), data, 0o600); err != nil {
		return err
	}
	return os.Rename(b.path("next.json"), b.path("state.json"))
}

func activated(state rollout.State) int {
	count := 0
	for _, e := range state.Effects {
		for _, a := range e.Activations {
			if a.Outcome == rollout.Confirmed {
				count++
			}
		}
	}
	return count
}

func die() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}

func (b *bench) Permit(_ context.Context, request rollout.Request) (rollout.Permit, error) {
	b.questions++
	if b.permitting != nil {
		b.permitting(b.questions)
	}
	if held, err := b.recorded(); err != nil {
		return rollout.Permit{}, err
	} else if b.dies == diesBeforeWrite && intended(*held, request.Effect) {
		die()
	}
	data, err := os.ReadFile(b.path("policy.json"))
	if err != nil {
		return rollout.Permit{}, err
	}
	var p policy
	if err = json.Unmarshal(data, &p); err != nil {
		return rollout.Permit{}, err
	}
	now := b.clock.Now()
	switch {
	case p.Hold != "":
		return rollout.Permit{}, &rollout.Refusal{Reason: p.Hold}
	case p.LocalCheck != "passed":
		return rollout.Permit{}, &rollout.Refusal{Reason: "required local check " + p.LocalCheck}
	case p.AssembledOn != p.Base:
		return rollout.Permit{}, &rollout.Refusal{Reason: "the base moved after acceptance"}
	case now.Before(p.Opens):
		return rollout.Permit{}, &rollout.Refusal{Reason: "the window is closed", Next: p.Opens}
	}
	expires := p.GrantExpires
	if !p.Closes.IsZero() {
		expires = p.Closes
	}
	return rollout.Permit{Approvals: p.Approvals, Expires: expires}, nil
}

func intended(state rollout.State, id string) bool {
	return slices.ContainsFunc(state.Effects, func(e rollout.Effect) bool {
		return e.ID == id && len(e.Attempts) > 0 && e.Attempts[len(e.Attempts)-1].Outcome == rollout.Intended
	})
}

func (b *bench) Retrieve(_ context.Context, digest string, out io.Writer) error {
	if err := b.count("retrievals"); err != nil {
		return err
	}
	data, err := os.ReadFile(b.path("trusted", digest))
	if err != nil {
		return err
	}
	_, err = out.Write(data)
	return err
}

// Report links each receipt to both Directors, once each.
func (b *bench) Report(_ context.Context, event rollout.Event) error {
	if b.reportErr != nil {
		return b.reportErr
	}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	for i, director := range []string{"first", "second"} {
		if i == 1 && b.dies == diesBetweenReports {
			die()
		}
		file, openErr := os.OpenFile(
			b.path(director, hex.EncodeToString([]byte(event.ID))), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(openErr, os.ErrExist) {
			continue
		}
		if openErr != nil {
			return openErr
		}
		if _, err = file.Write(data); err != nil {
			return err
		}
		if err = file.Close(); err != nil {
			return err
		}
	}
	return nil
}

// told returns what a Director was told, by event ID.
func (b *bench) told(t *testing.T, director string) map[string]rollout.Event {
	t.Helper()
	entries, err := os.ReadDir(b.path(director))
	if err != nil {
		t.Fatal(err)
	}
	events := map[string]rollout.Event{}
	for _, entry := range entries {
		data, readErr := os.ReadFile(b.path(director, entry.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		var event rollout.Event
		if err = json.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
		events[event.ID] = event
	}
	return events
}

func (b *bench) count(name string) error {
	file, err := os.OpenFile(b.path(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = file.WriteString("once\n")
	return err
}

func (b *bench) counted(t *testing.T, name string) int {
	t.Helper()
	data, err := os.ReadFile(b.path(name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

// command describes a destination whose program is run to identify it. Its health check is counted.
func (b *bench) command(t *testing.T, id string) rollout.Destination {
	t.Helper()
	dir := b.path("host-" + id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "example")
	write(t, path, earlier, 0o700)
	verify := rollout.Verification{
		Running: rollout.Running{Command: []string{path}},
		Checks: []rollout.Check{{
			Name: "smoke", Argv: []string{"/bin/sh", "-c", `echo once >>"$0"; "$1"`, b.path("checks"), path},
			Expect: "accepted",
		}},
		DeadlineSeconds: 60,
	}
	back := verify
	back.Checks = []rollout.Check{{Name: "smoke", Argv: []string{path}, Expect: "earlier"}}
	return rollout.Destination{
		ID: id, Publisher: rollout.LocalExecutable, Path: path, Expect: digestOf(earlier),
		Approvals: []string{"publish"}, Verify: verify,
		Rollback: &rollout.Restoration{Approvals: []string{"rollback"}, Verify: back},
	}
}

// plan puts each destination in a stage of its own.
func plan(destinations ...rollout.Destination) rollout.Plan {
	p := rollout.Plan{Release: "example-release", Artifact: rollout.Artifact{Digest: digestOf(accepted)}}
	for _, d := range destinations {
		p.Stages = append(p.Stages, rollout.Stage{Name: "stage-" + d.ID, Destinations: []rollout.Destination{d}})
	}
	return p
}

func (b *bench) start(t *testing.T, p rollout.Plan) rollout.State {
	t.Helper()
	recorded, err := b.recorded()
	if err != nil {
		t.Fatal(err)
	}
	state, err := b.engine().Start(t.Context(), p, recorded)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return state
}

// advance continues from the durable record alone, as a restarted controller does.
func (b *bench) advance(t *testing.T) rollout.State {
	t.Helper()
	held, err := b.recorded()
	if err != nil || held == nil {
		t.Fatalf("no durable record: %v", err)
	}
	state, err := b.engine().Advance(t.Context(), *held)
	if err != nil {
		t.Fatalf("Advance: %v", err)
	}
	if held, err = b.recorded(); err != nil || held.Version != state.Version {
		t.Fatalf("Advance returned version %d, saved %d, error %v", state.Version, held.Version, err)
	}
	return state
}

func (b *bench) retry(t *testing.T, id string) rollout.State {
	t.Helper()
	held, err := b.recorded()
	if err != nil {
		t.Fatal(err)
	}
	state, err := b.engine().Retry(t.Context(), *held, rollout.Decision{ID: id, Actor: "shipper", Reason: "repaired"})
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	return state
}

func (b *bench) rollback(t *testing.T, id string, destinations ...string) rollout.State {
	t.Helper()
	held, err := b.recorded()
	if err != nil {
		t.Fatal(err)
	}
	state, err := b.engine().Rollback(t.Context(), *held, rollout.Decision{
		ID: id, Actor: "shipper", Reason: "unhealthy", Rollback: destinations,
	})
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	return state
}

func (b *bench) advanceClock(t *testing.T, by time.Duration) {
	t.Helper()
	if err := b.drive.Advance(by); err != nil {
		t.Fatal(err)
	}
}

// crash runs Advance in another process that is killed where dies says.
func (b *bench) crash(t *testing.T, dies string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestControllerProcess$")
	cmd.Env = append(os.Environ(), crashEnv+"="+b.root+"\n"+b.drive.Path()+"\n"+dies)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("the controller ended with %v, want SIGKILL when %s: %s", err, dies, out)
	}
}

// TestControllerProcess is not a test. crash runs it.
func TestControllerProcess(t *testing.T) {
	fields := strings.Split(os.Getenv(crashEnv), "\n")
	if len(fields) != 3 {
		return
	}
	driven, err := clock.OpenDriven(fields[1])
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{root: fields[0], clock: driven, dies: fields[2]}
	held, err := b.recorded()
	if err != nil {
		t.Fatal(err)
	}
	state, err := b.engine().Advance(t.Context(), *held)
	t.Fatalf("survived with %+v, error %v", state.Status(), err)
}

// TestServiceProcess is not a test. A supervisor runs the published test binary with it.
func TestServiceProcess(t *testing.T) {
	if flag.Arg(0) != serviceArg {
		return
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
}

// supervisor keeps one process of the program at path running and records its ID, as a service manager does.
type supervisor struct {
	path, pidFile, requests, replies string
	running                          *exec.Cmd
	input                            io.Closer
}

// serve returns two compiled programs with different content, and a destination that runs the first.
func (b *bench) serve(t *testing.T, id string) (rollout.Destination, *supervisor) {
	t.Helper()
	first, second := services(t)
	b.trust(t, second)
	dir := b.path("host-" + id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := &supervisor{
		path: filepath.Join(dir, "service"), pidFile: filepath.Join(dir, "pid"),
		requests: filepath.Join(dir, "requests"), replies: filepath.Join(dir, "replies"),
	}
	write(t, s.path, first, 0o700)
	for _, pipe := range []string{s.requests, s.replies} {
		if err := unix.Mkfifo(pipe, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s.restart(t)
	t.Cleanup(func() { s.stop(t) })
	verify := rollout.Verification{
		Running:         rollout.Running{PIDFile: s.pidFile},
		Checks:          []rollout.Check{{Name: "health", Argv: []string{"true"}}},
		DeadlineSeconds: 60,
	}
	return rollout.Destination{
		ID: id, Publisher: rollout.LocalExecutable, Path: s.path, Expect: digestOf(first),
		Approvals: []string{"publish"}, Verify: verify,
		Activate: []string{"/bin/sh", "-c", `echo restart >"$0"; read -r _ <"$1"`, s.requests, s.replies},
		Rollback: &rollout.Restoration{Approvals: []string{"rollback"}, Verify: verify},
	}, s
}

func services(t *testing.T) (first, second string) {
	t.Helper()
	binary, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	return string(binary) + "first", string(binary) + "second"
}

func (s *supervisor) stop(t *testing.T) {
	t.Helper()
	if s.running == nil {
		return
	}
	if err := errors.Join(s.input.Close(), s.running.Wait()); err != nil {
		t.Errorf("stop the service: %v", err)
	}
	s.running = nil
}

func (s *supervisor) restart(t *testing.T) {
	t.Helper()
	s.stop(t)
	cmd := exec.Command(s.path, "-test.run=^TestServiceProcess$", serviceArg)
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s.running, s.input = cmd, input
	write(t, s.pidFile, strconv.Itoa(cmd.Process.Pid)+"\n", 0o600)
}

// answer carries out the given number of restart requests and closes the returned channel.
func (s *supervisor) answer(t *testing.T, requests int) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range requests {
			if _, err := os.ReadFile(s.requests); err != nil {
				t.Error(err)
				return
			}
			s.restart(t)
			if err := os.WriteFile(s.replies, []byte("done\n"), 0); err != nil {
				t.Error(err)
			}
		}
	}()
	return done
}

func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func digestOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	var stat unix.Stat_t
	if err := unix.Lstat(path, &stat); err != nil {
		t.Fatal(err)
	}
	return stat.Ino
}

func wantHolds(t *testing.T, path, content string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Fatalf("%s holds %s, want %s", path, digestOf(string(data)), digestOf(content))
	}
}

func wantStatus(t *testing.T, state rollout.State, released bool, health rollout.Outcome, outstanding ...string) {
	t.Helper()
	got := state.Status()
	if got.Released != released || got.Health != health || !slices.Equal(got.Outstanding, outstanding) {
		t.Fatalf("status is %s; want released %v, health %s, outstanding %v", show(got), released, health, outstanding)
	}
}

func wantStop(t *testing.T, state rollout.State, destination string, outcome rollout.Outcome, reason string) {
	t.Helper()
	if state.Stop == nil || state.Stop.Destination != destination || state.Stop.Outcome != outcome ||
		!strings.Contains(state.Stop.Reason, reason) {
		t.Fatalf("stop is %s; want %s at %s about %q", show(state.Stop), outcome, destination, reason)
	}
}

func wantWait(t *testing.T, state rollout.State, reason string, until time.Time) {
	t.Helper()
	if state.Stop != nil || len(state.Waits) != 1 || !strings.Contains(state.Waits[0].Reason, reason) ||
		!state.Waits[0].Until.Equal(until) {
		t.Fatalf("waits are %s, stop %s; want one about %q until %v", show(state.Waits), show(state.Stop), reason, until)
	}
}

func wantAttempts(t *testing.T, attempts []rollout.Attempt, outcomes ...rollout.Outcome) {
	t.Helper()
	var got []rollout.Outcome
	for _, a := range attempts {
		got = append(got, a.Outcome)
	}
	if !slices.Equal(got, outcomes) {
		t.Fatalf("attempts are %s, want outcomes %v", show(attempts), outcomes)
	}
}

func show(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(data)
}

// tracked commits content as an executable of a private repository.
func (b *bench) tracked(t *testing.T, content string) *rollout.Tracked {
	t.Helper()
	repo := b.path("repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "HOME="+b.root, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Example",
			"GIT_AUTHOR_EMAIL=author@example.test", "GIT_COMMITTER_NAME=Example",
			"GIT_COMMITTER_EMAIL=author@example.test")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	write(t, filepath.Join(repo, "example"), content, 0o700)
	git("add", ".")
	git("commit", "-qm", "Add example")
	return &rollout.Tracked{Repository: repo, Revision: git("rev-parse", "HEAD"), Path: "example"}
}

package artifacts_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/artifacts"
)

const (
	revision = "0123456789abcdef0123456789abcdef01234567"
	program  = "#!/bin/sh\necho accepted\n"
	platform = "linux/amd64"
)

// The durable command service runs this binary again as its worker.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == delivery.WorkerFlag {
		if delivery.Worker() != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

// must(call())(t) is the call's value, or the end of the test.
func must[T any](value T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
}

func blobOf(content string) artifacts.Blob {
	sum := sha256.Sum256([]byte(content))
	return artifacts.Blob{Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: int64(len(content))}
}

func input() artifacts.Input {
	return artifacts.Input{
		Revision: revision, Configuration: "tool", Platform: platform,
		Build: "printf '#!/bin/sh\\necho accepted\\n' >out/tool", Output: "out/tool",
	}
}

func request(consumer string, in artifacts.Input) artifacts.Request {
	return artifacts.Request{
		Consumer: consumer, Repository: "/example", Input: in,
		Acceptance: artifacts.Acceptance{
			Candidate: "candidate-" + consumer, Revision: in.Revision, Evidence: []string{"review-1"},
		},
	}
}

func accepted(consumer string, in artifacts.Input, content string) artifacts.Request {
	r := request(consumer, in)
	r.Artifact = &artifacts.Artifact{Input: in, Blob: blobOf(content), Evidence: []string{"build-observation"}}
	return r
}

// files is a Ledger in one directory. Each Record goes through JSON on every use, as in a controller's database.
type files struct {
	dir string
	// refuse fails the commits it selects, after the change ran.
	refuse func(artifacts.Record) error
}

func (f *files) Update(_ context.Context, key string, change func(*artifacts.Record) error) error {
	lock, err := os.OpenFile(filepath.Join(f.dir, key+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	name := filepath.Join(f.dir, key+".json")
	var r artifacts.Record
	data, err := os.ReadFile(name)
	if err == nil {
		err = json.Unmarshal(data, &r)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := change(&r); err != nil {
		return err
	}
	if f.refuse != nil {
		if err := f.refuse(r); err != nil {
			return err
		}
	}
	if data, err = json.Marshal(r); err != nil {
		return err
	}
	return os.WriteFile(name, data, 0o600)
}

func (f *files) read(t *testing.T, key string) artifacts.Record {
	t.Helper()
	var r artifacts.Record
	data := must(os.ReadFile(filepath.Join(f.dir, key+".json")))(t)
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// trusted counts what is read from trusted storage.
type trusted struct {
	*artifacts.Directory

	opens atomic.Int32
	fault error
}

func (s *trusted) Open(ctx context.Context, digest string) (io.ReadCloser, error) {
	s.opens.Add(1)
	if s.fault != nil {
		return nil, s.fault
	}
	return s.Directory.Open(ctx, digest)
}

// shelf is a disposable destination store that counts what it is sent.
type shelf struct {
	*artifacts.Directory

	root  string
	sends atomic.Int32
	// after sees the outcome of a real receive and decides the reply.
	after func(error) error
}

func (s *shelf) Receive(ctx context.Context, b artifacts.Blob, content io.Reader) error {
	s.sends.Add(1)
	err := s.Directory.Receive(ctx, b, content)
	if s.after != nil {
		return s.after(err)
	}
	return err
}

// host is a command service that keeps its commands and never runs one until told. Its counts are the ones that
// matter: a command that starts, not a request for it.
type host struct {
	mu       sync.Mutex
	commands map[string]artifacts.Command
	outcomes map[string]artifacts.Outcome
	starts   int
}

func (h *host) Submit(_ context.Context, c artifacts.Command) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, again := h.commands[c.ID]; again {
		return nil
	}
	h.starts++
	h.commands[c.ID] = c
	h.outcomes[c.ID] = artifacts.Outcome{State: artifacts.CommandRunning}
	return nil
}

func (h *host) Inspect(_ context.Context, id string) (artifacts.Outcome, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if o, ok := h.outcomes[id]; ok {
		return o, nil
	}
	return artifacts.Outcome{State: artifacts.CommandUnknown}, nil
}

// finish runs the command in an empty checkout and reports it on the inputs that were asked for.
func (h *host) finish(t *testing.T, id string, edit func(*artifacts.Outcome)) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	c, ok := h.commands[id]
	if !ok {
		t.Fatalf("%s was not submitted", id)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "out"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), c.Argv[0], c.Argv[1:]...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	o := artifacts.Outcome{
		State: artifacts.CommandExited, ExitCode: int32(cmd.ProcessState.ExitCode()),
		Revision: c.Revision, Environment: c.Environment, Platform: c.Platform, Tree: "tree-1",
		Evidence: "observation-" + id, Detail: string(out),
	}
	if edit != nil {
		edit(&o)
	}
	h.outcomes[id] = o
}

// site is everything that outlives a controller.
type site struct {
	ledger   *files
	storage  *trusted
	shelf    string // where storage keeps its files
	holdings string
	staging  string
	commands artifacts.Commands
	host     *host
	clock    clock.Clock
}

func newSite(t *testing.T) *site {
	t.Helper()
	h := &host{commands: map[string]artifacts.Command{}, outcomes: map[string]artifacts.Outcome{}}
	root := t.TempDir()
	return &site{
		ledger: &files{dir: t.TempDir()}, shelf: root,
		storage:  &trusted{Directory: must(artifacts.NewDirectory(root))(t)},
		holdings: t.TempDir(), staging: t.TempDir(), commands: h, host: h,
	}
}

// start returns a Service that knows only what outlived the last one.
func (s *site) start(t *testing.T) *artifacts.Service {
	t.Helper()
	return must(artifacts.New(artifacts.Config{
		Ledger: s.ledger, Commands: s.commands, Source: s.storage, Staging: s.staging,
		Holdings: must(artifacts.NewDirectory(s.holdings))(t), Clock: s.clock,
	}))(t)
}

func (s *site) store(t *testing.T) {
	t.Helper()
	if err := s.storage.Receive(t.Context(), blobOf(program), strings.NewReader(program)); err != nil {
		t.Fatalf("fill trusted storage: %v", err)
	}
}

func shelves(t *testing.T, names ...string) (map[string]*shelf, map[string]artifacts.Destination) {
	t.Helper()
	made, targets := map[string]*shelf{}, map[string]artifacts.Destination{}
	for _, name := range names {
		root := t.TempDir()
		made[name] = &shelf{Directory: must(artifacts.NewDirectory(root))(t), root: root}
		targets[name] = made[name]
	}
	return made, targets
}

// wantProgram reads what a store holds without the package's help.
func (s *shelf) wantProgram(t *testing.T) {
	t.Helper()
	entries := must(os.ReadDir(s.root))(t)
	if len(entries) != 1 {
		t.Fatalf("store holds %v, want one file", entries)
	}
	if got := string(must(os.ReadFile(filepath.Join(s.root, entries[0].Name())))(t)); got != program {
		t.Errorf("store holds %q, want %q", got, program)
	}
}

func wantPhase(t *testing.T, r artifacts.Record, err error, want artifacts.Phase) {
	t.Helper()
	if err != nil || r.Phase != want {
		t.Fatalf("phase %q (%s), error %v, want %q", r.Phase, r.Reason, err, want)
	}
}

func newClock(t *testing.T) (*clock.Driver, clock.Clock) {
	t.Helper()
	driver := must(clock.NewDriver(t.TempDir(), time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)))(t)
	driven := must(clock.OpenDriven(driver.Path()))(t)
	t.Cleanup(func() {
		if err := driven.Close(); err != nil {
			t.Error(err)
		}
	})
	return driver, driven
}

package artifacts_test

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery"
	"github.com/joshsymonds/orrery/internal/delivery/artifacts"
	"github.com/joshsymonds/orrery/internal/delivery/peer"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const design, engineer = "example", "engineer"

// durable is a command service over the released one: the controller's own capture, its PostgreSQL record and its
// detached worker. It uses only what a commissioned Engineer can call.
type durable struct {
	*delivery.Controller

	repo string
	// caller is this process on the controller's private socket.
	caller context.Context //nolint:containedctx // it carries the caller's identity, not a lifetime
}

func (d *durable) Submit(_ context.Context, c artifacts.Command) error {
	if c.Repository != d.repo || c.Environment != "" || c.Platform != runtime.GOOS+"/"+runtime.GOARCH {
		return errors.New("this host does not serve that command")
	}
	r := connect.NewRequest(&v1.ActRequest{
		DesignId: design, OperationId: c.ID, Generation: 1,
		Action: &v1.ActRequest_Capture{Capture: &v1.Capture{Argv: c.Argv, Revision: c.Revision, Async: true}},
	})
	r.Header().Set(protocol.HeaderSession, engineer)
	_, err := d.Act(d.caller, r)
	return err
}

func (d *durable) Inspect(_ context.Context, id string) (artifacts.Outcome, error) {
	return d.attempt(id, false)
}

func (d *durable) attempt(id string, wait bool) (artifacts.Outcome, error) {
	r := connect.NewRequest(&v1.InspectRequest{DesignId: design, Part: "attempt", Id: id, Await: wait})
	r.Header().Set(protocol.HeaderSession, engineer)
	reply, err := d.Controller.Inspect(d.caller, r)
	if connect.CodeOf(err) == connect.CodePermissionDenied && strings.Contains(err.Error(), "accessible attempt") {
		return artifacts.Outcome{State: artifacts.CommandUnknown}, nil
	}
	if err != nil {
		return artifacts.Outcome{}, err
	}
	a, o := reply.Msg.Attempt, reply.Msg.Observation
	if a.Ended == 0 {
		return artifacts.Outcome{State: artifacts.CommandRunning}, nil
	}
	out := artifacts.Outcome{
		State: artifacts.CommandExited, ExitCode: o.GetExitCode(), Revision: a.Manifest.Revision,
		Tree: a.Manifest.Tree, Environment: a.Manifest.Environment, Platform: a.Manifest.Platform,
		Evidence: a.Observation, Detail: o.Evidence.Text + o.Evidence.Limitations,
	}
	if o.GetExitCode() < 0 {
		out.State = artifacts.CommandLost
	}
	return out, nil
}

// identify returns a context that says, as the kernel does, that this process is on the other end of a unix socket.
func identify(t *testing.T, dir string) context.Context {
	t.Helper()
	listener := must(net.Listen("unix", filepath.Join(dir, "s")))(t)
	defer listener.Close()
	var dialer net.Dialer
	near := must(dialer.DialContext(t.Context(), "unix", listener.Addr().String()))(t)
	defer near.Close()
	far := must(listener.Accept())(t)
	defer far.Close()
	return peer.ConnContext(t.Context(), far)
}

// commission records this process as the session of an Engineer at work on source. Commissioning one through the
// owner needs a provider, which has no part in this journey.
func commission(t *testing.T, state, repo, base string, db *store.Store) {
	t.Helper()
	stat := string(must(os.ReadFile("/proc/self/stat"))(t))
	const startTime = 19
	started := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])[startTime]
	dir := must(holder.SessionDir(filepath.Join(state, "holders"), engineer))(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pids := holder.Pids{Holder: os.Getpid(), HolderStart: started, Child: os.Getpid(), ChildStart: started}
	if err := holder.WritePids(filepath.Join(dir, holder.PidsName), pids); err != nil {
		t.Fatal(err)
	}
	record := &v1.DeliveryRecord{Design: &v1.Design{
		Generation: 1, Execution: v1.ExecutionIntent_EXECUTION_INTENT_ACTIVE,
		Agreements: []*v1.AgreeRequest{{DesignId: design, Repository: repo, Base: base, AuthorizeWork: true}},
		Changes: []*v1.Change{{
			Commission: &v1.Commission{Id: "render"}, Generation: 1, Engineer: engineer,
		}},
		Invocations: []*v1.Invocation{{
			Id: engineer, Role: "Engineer", State: "running", Generation: 1, Workspace: repo, Base: base,
			Subject: &v1.Subject{Kind: v1.SubjectKind_SUBJECT_KIND_CHANGE, Id: "render"},
		}},
	}}
	data := must(proto.Marshal(record))(t)
	if err := db.SaveDeliveryVersion(t.Context(), store.DeliveryRecord{ID: design, Version: 1, Data: data}, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func source(t *testing.T) (repo, base string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo = t.TempDir()
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{
			"-C", repo, "-c", "user.name=Example", "-c", "user.email=author@example.test",
		}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.WriteFile(filepath.Join(repo, "tool.in"), []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	git("init", "-q", "-b", "main")
	git("add", "tool.in")
	git("commit", "-q", "-m", "Example")
	return repo, git("rev-parse", "HEAD")
}

// Journey 7 from source. Requests from several Designs meet in one build by the released command service, which keeps
// running while the controller restarts. Three empty stores then get the same bytes and run nothing.
func TestSourceBuildsOnceAcrossARestart(t *testing.T) {
	repo, base := source(t)
	state := t.TempDir()
	file := filepath.Join(state, "private")
	storetest.Seed(t, file)
	db := must(store.Open(t.Context(), file))(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	commission(t, state, repo, base, db)
	caller := identify(t, state)
	boot := func() *durable {
		c := delivery.New(db, nil, state, "local", slog.New(slog.DiscardHandler), nil)
		c.Start(t.Context())
		return &durable{Controller: c, repo: repo, caller: caller}
	}

	runs, gate := filepath.Join(state, "runs"), filepath.Join(state, "gate")
	if out, err := exec.CommandContext(t.Context(), "mkfifo", gate).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v: %s", err, out)
	}
	in := artifacts.Input{
		Revision: base, Configuration: "tool", Platform: runtime.GOOS + "/" + runtime.GOARCH, Output: "out/tool",
		Build: "echo build >>'" + runs + "'; cat '" + gate + "'; mkdir out; cp tool.in out/tool",
	}
	s := newSite(t)
	first := boot()
	s.commands = first
	key := must(in.Key())(t)

	// Each request comes from a Service of its own, as after a restart or from another Design.
	ask := func(count int) {
		t.Helper()
		var wg sync.WaitGroup
		for n := range count {
			service := s.start(t)
			wg.Go(func() {
				want := request("release-"+strconv.Itoa(n%3), in)
				want.Repository = repo
				r, err := service.Request(t.Context(), want)
				if err == nil {
					r, err = service.Advance(t.Context(), r.Key)
				}
				if err != nil || r.Phase != artifacts.Building {
					t.Errorf("concurrent request: %+v, %v", r, err)
				}
			})
		}
		wg.Wait()
	}
	ask(12)
	if t.Failed() {
		return
	}
	// Opening the gate for writing waits for the build to reach it.
	held := must(os.OpenFile(gate, os.O_WRONLY, 0))(t)
	first.Stop()
	first.Wait()

	second := boot()
	t.Cleanup(func() { second.Stop(); second.Wait() })
	s.commands = second
	ask(6)
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	build := s.ledger.read(t, key).Builds[0]
	if o := must(second.attempt(build.ID, true))(t); o.State != artifacts.CommandExited {
		t.Fatalf("build ended as %+v", o)
	}
	service := s.start(t)
	r, err := service.Advance(t.Context(), key)
	wantPhase(t, r, err, artifacts.Ready)

	made, targets := shelves(t, "north", "south", "west")
	r, err = service.Distribute(t.Context(), key, r.Artifact.Digest, targets)
	wantPhase(t, r, err, artifacts.Ready)
	for _, store := range made {
		store.wantContent(t, program)
	}
	if got := string(must(os.ReadFile(runs))(t)); got != "build\n" {
		t.Errorf("builds that ran: %q", got)
	}
	if len(r.Builds) != 1 || len(r.Consumers) != 3 || r.Fetches != 0 || s.storage.opens.Load() != 0 ||
		r.Artifact.Blob != blobOf(program) || r.Artifact.Input != in || r.Artifact.Tree == "" ||
		len(r.Transfers) != 3 || len(r.Artifact.Evidence) != 1 || r.Artifact.Evidence[0] != build.ID {
		t.Errorf("record %+v with artifact %+v", r, r.Artifact)
	}
	if left := must(os.ReadDir(s.staging))(t); len(left) != 0 {
		t.Errorf("staging still holds %v", left)
	}
}

package delivery

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/vada/internal/enginehost"
	"github.com/joshsymonds/vada/internal/fleettest"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	"github.com/joshsymonds/vada/internal/holder"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/portable"
)

func TestNodeCommandRecovery(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	execution := rand.Text()
	count := filepath.Join(root, "count")
	j := job{
		Attempt: &v1.CommandAttempt{
			Execution: execution,
			Host:      "other",
			Origin:    ordinary,
			Manifest:  &v1.InputManifest{},
		},
		Dir:  root,
		Argv: []string{"sh", "-c", `echo "$1" >> "$2"; cat "$2"; exit 9`, "sh", "$(false); *", count},
	}
	send := func(ctx context.Context, op fleet.CommandOperation, data *fleet.CommandJob) *fleet.CommandAnswer {
		t.Helper()
		answer, err := NodeCommand(
			ctx,
			root,
			"",
			&fleet.CommandWork{Execution: execution, Operation: op, Request: data, Directory: root},
		)
		if err != nil {
			t.Fatal(err)
		}
		return answer
	}
	data := encodeJob(&j)
	send(ctx, stageCommand, data)
	send(ctx, probeCommand, nil) // drop the launch reply
	for range 2 {
		answer := send(ctx, waitCommand, nil)
		r, err := decodeReceipt(answer.Receipt, execution)
		if err != nil || r.Result.ExitCode != 9 || r.Result.Text != "$(false); *\n" {
			t.Fatalf("%+v %v", r, err)
		}
	}
	if b, err := os.ReadFile(count); err != nil || string(b) != "$(false); *\n" {
		t.Fatalf("effects %q %v", b, err)
	}

	// The caller and a recovery scan can collect the same terminal receipt.
	// Hold the first cleanup's lock while the second arrives.
	synctest.Test(t, func(t *testing.T) {
		dir := filepath.Join(root, "delivery", "commands", execution)
		lock, err := holder.Lock(filepath.Join(dir, "stage.lock"))
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		clean := &fleet.CommandWork{Operation: cleanCommand, Execution: execution}
		done := make(chan error, 1)
		go func() {
			_, failure := NodeCommand(t.Context(), root, "", clean)
			done <- failure
		}()
		synctest.Wait()
		select {
		case failure := <-done:
			t.Fatalf("cleanup returned while another observer held the lock: %v", failure)
		default:
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := NodeCommand(ctx, root, "", clean); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled cleanup wait: %v", err)
		}
		if err := lock.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		var saved job
		if err := readPrivate(filepath.Join(dir, "request"), &saved); err != nil || len(saved.Argv) != 0 {
			t.Fatalf("cleanup did not clear command arguments: %v", err)
		}
	})
}

func TestRemoteBindingGrant(t *testing.T) {
	p := profile{
		Public: &v1.ProjectEnvironment{Host: "controller", Recipe: &v1.ProjectRecipe{}},
		Values: map[string]string{"TEST": "private"},
	}
	if p.allows("other") {
		t.Fatal("implicit export")
	}
	p.Public.Recipe.BindingHosts = []string{"other"}
	if !p.allows("other") || p.allows("another") {
		t.Fatal("grant not host scoped")
	}
}

func TestCommandIdentity(t *testing.T) {
	root := t.TempDir()
	controller := func() *Controller {
		c := New(nil, nil, root, "local", nil, nil)
		c.CommandPending = func(_ context.Context, actor, op string) error {
			t.Errorf("synchronous submission registered %s/%s", actor, op)
			return nil
		}
		return c
	}
	c := controller()
	dir := t.TempDir()
	req := &v1.RunCommandRequest{
		OperationId: "one",
		Host:        "local",
		Argv:        []string{"sh", "-c", "echo x >> count; cat count"},
		Await:       true,
	}
	for range 2 {
		got, err := c.runCommand(t.Context(), "actor", "local", dir, req)
		if err != nil || got.Phase != passed || got.Output != "x\n" {
			t.Fatalf("result %v %v", got, err)
		}
	}
	// Reconnect with a different await preference. The original submission
	// determines whether this consumer is owed a wake.
	c = controller()
	req.Await = false
	if replay, err := c.runCommand(
		t.Context(),
		"actor",
		"local",
		dir,
		req,
	); err != nil || replay.Phase != passed ||
		replay.Output != "x\n" {
		t.Fatal(replay, err)
	}
	c = controller()
	req.Host = "other"
	if _, err := c.runCommand(t.Context(), "actor", "local", dir, req); err == nil {
		t.Fatal("changed host accepted")
	}
	read := &v1.RunCommandRequest{OperationId: "one"}
	if _, err := c.runCommand(t.Context(), "another", "local", dir, read); err == nil {
		t.Fatal("cross-session read")
	}
	got, err := c.runCommand(t.Context(), "actor", "moved", "/moved", read)
	if err != nil || got.Host != "local" || got.Output != "x\n" {
		t.Fatal(got, err)
	}
}

func TestFleetCommandPlacement(t *testing.T) {
	ctx := t.Context()
	f := fleettest.StartWith(t, fleettest.Options{RunCommand: NodeCommand}, "builder")
	y := newStoreYard(t)
	source := y.repo
	git := func(args ...string) string {
		t.Helper()
		b, err := hostexec.NewLocal().Git(ctx, hostexec.GitCall{Dir: source, Args: args})
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	git("init", "-q")
	git("config", "user.name", "fixture")
	git("config", "user.email", "fixture@example.test")
	git("commit", "--allow-empty", "-qm", "base")
	base := git("rev-parse", "HEAD")
	sub := filepath.Join(source, "CaSe")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(source, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "deps\n.env\n")
	write("CaSe/file", "clean")
	git("add", ".")
	git("commit", "-qm", "candidate")
	rev := git("rev-parse", "HEAD")
	write("CaSe/file", "dirty")
	write("CaSe/new", "added")
	controller := func() *Controller {
		steps := enginehost.NewSteps(enginehost.StepsConfig{Host: "controller", Hosts: f.Hosts})
		return New(y.db, steps, y.dir, "controller", nil, nil)
	}
	c := controller()
	q := &v1.RunCommandRequest{
		OperationId: "build",
		Host:        "builder",
		Argv:        []string{"sh", "-c", "pwd; cat file new; exit 7"},
		Await:       true,
	}
	got, err := c.runCommand(ctx, "actor", "controller", sub, q)
	if err != nil || got.Phase != failed || got.GetExitCode() != 7 ||
		!strings.HasPrefix(got.Output, f.StateDirs["builder"]) ||
		!strings.HasSuffix(got.Output, "/CaSe\ndirtyadded") {
		t.Fatalf("%v %v", got, err)
	}
	if _, err = os.Stat(
		filepath.Join(f.StateDirs["builder"], "delivery", "commands", got.Execution, "work"),
	); !errors.Is(
		err,
		os.ErrNotExist,
	) {
		t.Fatal("retained snapshot", err)
	}
	q.Host = ""
	if _, err = c.runCommand(ctx, "actor", "controller", sub, q); err == nil {
		t.Fatal("replayed explicit remote placement as a local command")
	}
	version := rand.Text()
	env := &v1.ProjectEnvironment{
		Version:    version,
		Host:       c.host,
		Repository: source,
		Worktree:   source,
		Recipe: &v1.ProjectRecipe{
			Activate:     hostTools,
			BindingHosts: []string{"builder"},
			Dependencies: []*v1.ProjectDependency{
				{Prepare: []string{"sh", "-c", "echo prepared > deps"}, Outputs: []string{"deps"}},
			},
		},
	}
	p := profile{
		Public: env,
		Source: sourceKey(env),
		Values: map[string]string{"TEST_VALUE": "private-value"},
		Files:  map[string][]byte{".env": []byte("private-file")},
	}
	if err = os.MkdirAll(filepath.Join(c.root, "profiles"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = persist(profilePath(c.root, version), p); err != nil {
		t.Fatal(err)
	}
	if err = c.finishSource(p.Source, env); err != nil {
		t.Fatal(err)
	}
	count := filepath.Join(f.Roots["builder"], "count")
	a := &v1.CommandAttempt{
		Execution: rand.Text(),
		Host:      "builder",
		Origin:    "mandatory",
		Candidate: "candidate",
		Manifest:  &v1.InputManifest{Revision: rev, Environment: version},
	}
	j := job{Root: c.root, Repo: source, Attempt: a, Argv: []string{"sh", "-ec", `git merge-base --is-ancestor "$1" HEAD
test "$(cat CaSe/file)" = clean
test "$(cat deps)" = prepared
echo once >> "$2"
echo "$TEST_VALUE"; cat .env`, "sh", base, count}}
	dir := j.spool()
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err = persist(filepath.Join(dir, "request"), &j); err != nil {
		t.Fatal(err)
	}
	target, err := c.target("builder")
	if err != nil {
		t.Fatal(err)
	}
	if r, e := c.stageRemote(ctx, dir, &j, target); e != nil || r != nil {
		t.Fatal(r, e)
	}
	if _, err = target.send(ctx, &fleet.CommandWork{Operation: waitCommand, Execution: a.Execution}); err != nil {
		t.Fatal(err)
	}
	f.StopAgent(t, "builder")
	f.RestartAgent(t, "builder")
	r, err := controller().watch(ctx, dir, a.Execution, a.Host)
	if err != nil || r.Result.ExitCode != 0 || !r.Result.Redacted || strings.Contains(r.Result.Text, "private") ||
		len(r.Setup) != 1 {
		t.Fatalf("receipt %+v %v", r, err)
	}
	if b, e := os.ReadFile(count); e != nil || string(b) != "once\n" {
		t.Fatal("duplicate or missing invocation", e)
	}
	if _, e := os.Stat(filepath.Join(source, "deps")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("dependency ran on source")
	}
}

func TestFleetCancellation(t *testing.T) {
	ctx := t.Context()
	f := fleettest.StartWith(t, fleettest.Options{RunCommand: NodeCommand}, "worker")
	steps := enginehost.NewSteps(enginehost.StepsConfig{Host: "controller", Hosts: f.Hosts})
	c := New(nil, steps, t.TempDir(), "controller", nil, nil)
	source := f.Roots["worker"]
	ready := filepath.Join(source, "ready")
	if err := syscall.Mkfifo(ready, 0600); err != nil {
		t.Fatal(err)
	}
	q := &v1.RunCommandRequest{
		OperationId: "long",
		Host:        "worker",
		Argv:        []string{"sh", "-ec", "echo started; echo ready > ready; cat ready"},
	}
	got, err := c.runCommand(ctx, "actor", "worker", source, q)
	if err != nil {
		t.Fatal(err)
	}
	c.resumeCommand(ctx, got.Execution)
	if b, e := os.ReadFile(ready); e != nil || string(b) != "ready\n" {
		t.Fatalf("%q %v", b, e)
	}
	stop := &v1.RunCommandRequest{OperationId: q.OperationId, Cancel: true, Await: true}
	got, err = c.runCommand(ctx, "actor", "controller", "/moved", stop)
	if err != nil || got.Phase != stopped || got.Host != "worker" || !strings.Contains(got.Output, "started") {
		t.Fatal(got, err)
	}
	c.Wait()
}

func TestLostNodeSpoolIsTerminal(t *testing.T) {
	ctx := t.Context()
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	j := job{
		Root:       c.root,
		Attempt:    &v1.CommandAttempt{Execution: rand.Text(), Host: "local", Origin: ordinary},
		SourceHost: "away",
	}
	if err := os.MkdirAll(j.spool(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := persist(filepath.Join(j.spool(), "request"), &j); err != nil {
		t.Fatal(err)
	}
	if err := mark(j.spool(), "staged"); err != nil {
		t.Fatal(err)
	}
	r, err := c.watch(ctx, j.spool(), j.Attempt.Execution, j.Attempt.Host)
	if err != nil || r.Result.ExitCode >= 0 || !strings.Contains(r.Limit, "missing") {
		t.Fatal(r, err)
	}
}

func TestCommandTransferFailure(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "controller", nil, nil)
	q := &v1.RunCommandRequest{Host: "controller", OperationId: "bad", Argv: []string{"true"}, Await: true}
	f := fleettest.StartWith(t, fleettest.Options{RunCommand: NodeCommand}, "builder")
	c.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: c.host, Hosts: f.Hosts})
	got, err := c.runCommand(t.Context(), "actor", "builder", f.Roots["builder"], q)
	if err != nil || got.Phase != uncertain || got.Limitation == "" {
		t.Fatal(got, err)
	}
}

func TestFleetRoleCapture(t *testing.T) {
	ctx := t.Context()
	f := newCaptureFixture(t)
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: NodeCommand}, "builder")
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	q := &v1.Capture{Host: "builder", Argv: []string{"sh", "-ec", "pwd; cat dirty; cat deps; echo \"$TEST_VALUE\""}}
	if _, err := f.capture(ctx, f.Controller, engineer, "refused", q); err == nil {
		t.Fatal("unapproved override succeeded")
	}
	s := f.state(t)
	if err := f.configure(
		ctx,
		s,
		&v1.ProjectRecipe{
			Activate:     hostTools,
			CommandHosts: []string{"builder"},
			BindingHosts: []string{"builder"},
			Export:       []string{"TEST_VALUE"},
			Bindings:     map[string]string{"TEST_VALUE": "private-value"},
			Dependencies: []*v1.ProjectDependency{
				{Prepare: []string{"sh", "-c", "echo prepared > deps"}, Outputs: []string{"deps"}},
			},
		},
		"",
	); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	f.shell(t, "echo dirty > dirty; echo deps > .gitignore")
	for range 2 {
		o, err := f.capture(ctx, f.Controller, engineer, "inspect", q)
		if err != nil || o.GetExitCode() != 0 || !strings.HasPrefix(o.Evidence.Text, nodes.StateDirs["builder"]) ||
			!strings.Contains(o.Evidence.Text, "dirty\nprepared") ||
			!strings.Contains(o.Evidence.Limitations, "uncommitted") ||
			!o.Redacted {
			t.Fatalf("%v %v", o, err)
		}
	}
	if s = f.state(t); len(s.Attempts) != 1 || s.Attempts[0].Host != "builder" {
		t.Fatal(s.Attempts)
	}
}

func TestFleetPreparedRole(t *testing.T) {
	ctx := t.Context()
	f := newCaptureFixture(t)
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: NodeCommand}, "worker")
	steps := enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	c := New(f.db, steps, nodes.Roots["worker"], f.host, nil, nil)
	revision := f.shell(t, "echo .env > .gitignore; git add .gitignore; "+commit+"; git rev-parse HEAD")
	version := rand.Text()
	env := &v1.ProjectEnvironment{
		Version:    version,
		Host:       c.host,
		Repository: f.repo,
		Worktree:   f.repo,
		Recipe:     &v1.ProjectRecipe{Activate: hostTools, BindingHosts: []string{"worker"}},
	}
	p := profile{Public: env, Source: sourceKey(env), Files: map[string][]byte{".env": []byte("private-test")}}
	if err := os.MkdirAll(filepath.Join(c.root, "profiles"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := persist(profilePath(c.root, version), p); err != nil {
		t.Fatal(err)
	}
	if err := c.finishSource(p.Source, env); err != nil {
		t.Fatal(err)
	}
	a := &v1.CommandAttempt{
		Execution: rand.Text(),
		Host:      "worker",
		Origin:    prepareRole,
		Manifest:  &v1.InputManifest{Revision: revision, Environment: version},
	}
	if err := c.stage(f.state(t), a); err != nil {
		t.Fatal(err)
	}
	r, err := c.watch(ctx, c.spool(a), a.Execution, a.Host)
	if err != nil || r.Result.ExitCode != 0 {
		t.Fatalf("role %+v %v", r, err)
	}
	prepared := portable.Location{Host: nodes.Hosts[a.Host], Dir: c.preparedDir(a)}
	if err := c.validateRole(ctx, prepared, a.Host, revision, env, false); err != nil {
		t.Fatal("prepared checkout lost its identity", err)
	}
	id, err := identifyCheckout(ctx, prepared.Dir)
	if err != nil || !exists(filepath.Join(c.root, "profiles"), "mapped-"+checkoutVersion(a.Host, id)) {
		t.Fatal("missing prepared checkout mapping", err)
	}
	path := filepath.Join(c.preparedDir(a), ".env")
	if b, e := os.ReadFile(path); e != nil || string(b) != "private-test" {
		t.Fatal("missing material", e)
	}
	c.cleanRoleOnHost(t.Context(), a)
	if _, e := os.Stat(path); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("material retained", e)
	}
	if b, e := os.ReadFile(
		filepath.Join(nodes.StateDirs["worker"], "delivery", "commands", a.Execution, "request"),
	); e != nil ||
		strings.Contains(string(b), "private-test") {
		t.Fatal("retained request binding", e)
	}
}

func TestFleetRetryDestination(t *testing.T) {
	ctx := t.Context()
	f := newCaptureFixture(t)
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: NodeCommand}, "builder")
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	s := f.state(t)
	if err := f.configure(
		ctx,
		s,
		&v1.ProjectRecipe{Activate: hostTools, CommandHosts: []string{"builder"}},
		"",
	); err != nil {
		t.Fatal(err)
	}
	if err := f.save(ctx, s); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"", "builder"} {
		o, err := f.capture(
			ctx,
			f.Controller,
			engineer,
			"retry-"+host,
			&v1.Capture{Host: host, Argv: []string{"sh", "-c", "pwd; exit 4"}},
		)
		if err != nil || o.GetExitCode() != 4 ||
			host == "builder" && !strings.HasPrefix(o.Evidence.Text, nodes.StateDirs["builder"]) {
			t.Fatal(o, err)
		}
	}
}

func TestLostStageReply(t *testing.T) {
	ctx := t.Context()
	f := newCaptureFixture(t)
	nodes := fleettest.StartWith(t, fleettest.Options{RunCommand: NodeCommand}, "worker")
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{Host: f.host, Hosts: nodes.Hosts})
	f.shell(t, "echo first > file")
	q := &v1.RunCommandRequest{OperationId: "handoff", Host: "worker", Argv: []string{"cat", "file"}}
	j, err := f.commandRequest(engineer, f.host, f.repo, rand.Text(), q)
	if err != nil {
		t.Fatal(err)
	}
	target, err := f.target("worker")
	if err != nil {
		t.Fatal(err)
	}
	send := target.send
	target.send = func(ctx context.Context, q *fleet.CommandWork) (*fleet.CommandAnswer, error) {
		answer, e := send(ctx, q)
		if e == nil && q.Operation == stageCommand {
			return nil, errors.New("lost reply")
		}
		return answer, e
	}
	dir := j.spool()
	if _, err = f.watchNode(ctx, dir, j, target); err == nil {
		t.Fatal("fault not injected")
	}
	f.shell(t, "echo later > file")
	r, err := f.watch(ctx, dir, j.Attempt.Execution, "worker")
	if err != nil || r.Result.Text != "first\n" {
		t.Fatalf("receipt %+v %v", r, err)
	}
}

// A recovery scan can start staging just as the caller begins waiting for
// its capture. The observer must join that execution, even on a fast return.
func TestConcurrentTransferObserver(t *testing.T) {
	dir := t.TempDir()
	lock, err := holder.Lock(filepath.Join(dir, "transfer"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	synctest.Test(t, func(t *testing.T) {
		const id = "capture"
		j := &job{Attempt: &v1.CommandAttempt{Execution: id}}
		target := commandTarget{send: func(context.Context, *fleet.CommandWork) (*fleet.CommandAnswer, error) {
			return nil, errors.New("dispatched again after receipt")
		}}
		done := make(chan error, 1)
		go func() {
			got, watchErr := new(Controller).watchNode(t.Context(), dir, j, target)
			if watchErr == nil && (got == nil || got.Execution != id) {
				watchErr = errors.New("missing shared receipt")
			}
			done <- watchErr
		}()
		synctest.Wait()
		if e := mark(dir, "staged"); e != nil {
			t.Fatal(e)
		}
		if e := persist(filepath.Join(dir, "receipt"), &receipt{Execution: id}); e != nil {
			t.Fatal(e)
		}
		if e := lock.Close(); e != nil {
			t.Fatal(e)
		}
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	})
}

func TestDefaultSessionHost(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	q := &v1.RunCommandRequest{OperationId: "default", Argv: []string{"pwd"}, Await: true}
	dir := t.TempDir()
	got, err := c.runCommand(t.Context(), "actor", "local", dir, q)
	if err != nil || got.Host != "local" || got.Output != dir+"\n" {
		t.Fatalf("default host: %v, %v", got, err)
	}
}

func TestDirectWithdrawalKeepsAcceptedWorker(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	if err := persist(filepath.Join(dir, "request"), job{}); err != nil {
		t.Fatal(err)
	}
	lock, err := holder.Lock(filepath.Join(dir, "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = withdrawNode(ctx, dir, false); !errors.Is(err, holder.ErrLocked) {
		t.Fatal("uncertain launch", err)
	}
	if err = mark(dir, "accepted"); err != nil {
		t.Fatal(err)
	}
	if err = withdrawNode(ctx, dir, false); err != nil || exists(dir, cancelFile) {
		t.Fatal("stopped active command", err)
	}
}

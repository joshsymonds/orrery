package releasestep

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// fixturePackage is the package the fixture's hosts install, as a project file names one, and fixtureNix are the nix
// files it is built with.
const fixturePackage = "./cmd/app"

func fixtureNix() []string {
	return []string{"flake.nix", "flake.lock"}
}

// fixtureRun is the install argv the fixture's hosts queue, with {host} where each host's name goes.
func fixtureRun() []string {
	return []string{"install-orrery", "--host", "{host}"}
}

// fixtureFiles are the files of the fixture's first build: a Go module whose package fixturePackage imports
// internal/lib, the nix files, and internal/other, which no build of the package reads.
func fixtureFiles() [][2]string {
	return [][2]string{
		{"go.mod", "module example.test/fixture\n\ngo 1.21\n"},
		{"go.sum", ""},
		{"cmd/app/main.go", "package main\n\nimport \"example.test/fixture/internal/lib\"\n\n" +
			"func main() { lib.Hello() }\n"},
		{"internal/lib/lib.go", "package lib\n\n// Hello is called by the package.\nfunc Hello() {}\n"},
		{"internal/other/other.go", "package other\n"},
		{"flake.nix", "{}\n"},
		{"flake.lock", "{}\n"},
	}
}

// libChanged is the text of internal/lib/lib.go after a change to a file the package is built from.
const libChanged = "package lib\n\n// Hello changed.\nfunc Hello() {}\n"

// otherChanged is the text of internal/other/other.go after a change to a file no build of the package reads.
const otherChanged = "package other\n\n// Changed.\n"

// hostsRepo returns a world whose repository holds the fixture's files in one commit on main, and that commit, the
// build a host runs before any change. The hosts step reads only the repository it runs in, never origin, so the
// repository is a plain one: it has no signing key, origin or push, which newWorld makes for the other steps.
func hostsRepo(t *testing.T) (*world, string) {
	t.Helper()
	w := &world{repo: t.TempDir()}
	gitIn(t, w.repo, "init", "-q", "-b", "main")
	for _, file := range fixtureFiles() {
		writeFile(t, w.repo, file[0], file[1])
	}
	gitIn(t, w.repo, "add", "--all")
	gitIn(t, w.repo, "commit", "-q", "-m", "fixture")
	return w, gitIn(t, w.repo, "rev-parse", "HEAD")
}

// candidateWorktree checks commit out detached in a worktree of w's repository, and returns the worktree's directory:
// the directory the step runs in, as orreryd runs it at the candidate.
func candidateWorktree(t *testing.T, w *world, commit string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "candidate")
	gitIn(t, w.repo, "worktree", "add", "-q", "--detach", dir, commit)
	return dir
}

// danglingCommit writes a commit object whose tree the repository does not hold, which git names but cannot read the
// difference of, and returns its id.
func danglingCommit(t *testing.T, repo string) string {
	t.Helper()
	text := "tree " + strings.Repeat("1", 40) + "\nauthor Test <test@example.invalid> 0 +0000\n" +
		"committer Test <test@example.invalid> 0 +0000\n\ndangling\n"
	dir := t.TempDir()
	writeFile(t, dir, "commit", text)
	return gitIn(t, repo, "hash-object", "-t", "commit", "-w", filepath.Join(dir, "commit"))
}

// fakeHosts is the controller's Hosts client in a test. List answers the records it holds, one for each host the
// controller lists. QueueUpdate adds an UpdateOrrery to its host's record, as the controller's inbox does: it answers
// the item the record already holds for the target, or else settles the items the request supersedes and queues one
// with the next id. Each call is recorded.
type fakeHosts struct {
	mu      sync.Mutex
	records []*fleetv1.HostRecord
	calls   []*fleetv1.HostsQueueUpdateRequest
	nextID  int
}

// newFakeHosts returns a client that lists records.
func newFakeHosts(records ...*fleetv1.HostRecord) *fakeHosts {
	return &fakeHosts{records: records}
}

// heardAt is the unix second a fake host reports it was last heard from. Any second but 0 counts as heard, so a fake
// host is not one the controller has never heard.
const heardAt int64 = 1790000000

// hostRecord returns the record of a host that reports version and build, and holds the updates given. The controller
// has heard the host.
func hostRecord(name string, version uint32, build string, updates ...*fleetv1.QueuedUpdate) *fleetv1.HostRecord {
	return &fleetv1.HostRecord{Name: name, Heard: heardAt, Build: build, Protocol: version, Updates: updates}
}

// List answers the host records.
func (f *fakeHosts) List(
	_ context.Context,
	_ *connect.Request[fleetv1.HostsListRequest],
) (*connect.Response[fleetv1.HostsListResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&fleetv1.HostsListResponse{Hosts: f.records}), nil
}

// QueueUpdate queues an UpdateOrrery in the record of the host the request names, or answers the item that record
// already holds for the request's target. Queuing drops the items the request supersedes from the record. A host no
// record names is refused.
func (f *fakeHosts) QueueUpdate(
	_ context.Context,
	req *connect.Request[fleetv1.HostsQueueUpdateRequest],
) (*connect.Response[fleetv1.HostsQueueUpdateResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req.Msg)
	record := f.record(req.Msg.GetHost())
	if record == nil {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no host %s", req.Msg.GetHost()))
	}
	for _, update := range record.GetUpdates() {
		if update.GetTargetBuild() == req.Msg.GetTargetBuild() {
			return connect.NewResponse(&fleetv1.HostsQueueUpdateResponse{Id: update.GetId(), Queued: false}), nil
		}
	}
	record.Updates = slices.DeleteFunc(record.Updates, func(update *fleetv1.QueuedUpdate) bool {
		return slices.Contains(req.Msg.GetSupersedes(), update.GetId())
	})
	f.nextID++
	id := strconv.Itoa(f.nextID)
	record.Updates = append(record.Updates, &fleetv1.QueuedUpdate{Id: id, TargetBuild: req.Msg.GetTargetBuild()})
	return connect.NewResponse(&fleetv1.HostsQueueUpdateResponse{Id: id, Queued: true}), nil
}

// record returns the record of the host named name, or nil when no record names it. The caller holds f.mu.
func (f *fakeHosts) record(name string) *fleetv1.HostRecord {
	for _, record := range f.records {
		if record.GetName() == name {
			return record
		}
	}
	return nil
}

// queued returns the QueueUpdate requests the client was sent, in order.
func (f *fakeHosts) queued() []*fleetv1.HostsQueueUpdateRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// runHostsStep runs `release-step hosts` for candidate in dir, against the controller client hosts and the machine,
// with the fixture's package, nix files and install argv. It returns the command's result.
func runHostsStep(t *testing.T, dir string, machine machine, hosts *fakeHosts, candidate string) result {
	t.Helper()
	params := Params{Package: fixturePackage, Nix: fixtureNix(), Run: fixtureRun()}
	argv := Argv(KindHosts, params, candidate, "the change")
	var stdout, stderr bytes.Buffer
	s := &step{
		git:     hostexec.NewLocal(),
		machine: machine,
		repo:    dir,
		hosts:   func() (fleetv1connect.HostsClient, error) { return hosts, nil },
		stdout:  &stdout,
		stderr:  &stderr,
	}
	code := s.main(context.Background(), argv[2:])
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// wantQueued fails the test unless the client was sent a QueueUpdate for each of hosts, in order, each for target with
// the fixture's install argv and its own name.
func wantQueued(t *testing.T, hosts *fakeHosts, target string, names ...string) {
	t.Helper()
	calls := hosts.queued()
	got := make([]string, 0, len(calls))
	for _, req := range calls {
		got = append(got, req.GetHost())
		want := []string{"install-orrery", "--host", req.GetHost()}
		if req.GetTargetBuild() != target || !slices.Equal(req.GetArgv(), want) {
			t.Errorf("QueueUpdate on %s = target %s argv %q, want target %s argv %q", req.GetHost(),
				req.GetTargetBuild(), req.GetArgv(), target, want)
		}
	}
	if !slices.Equal(got, names) {
		t.Errorf("queued on hosts %q, want %q", got, names)
	}
}

// wantNone fails the test unless the client was sent no QueueUpdate.
func wantNone(t *testing.T, hosts *fakeHosts) {
	t.Helper()
	if got := hosts.queued(); len(got) != 0 {
		t.Errorf("the step queued %d updates, want none", len(got))
	}
}

// TestHostsStepNoHostsFile: a controller that lists no host holds the step with the fact that nothing is queued. The
// step runs no command, not even the listing of the package, and queues nothing.
func TestHostsStepNoHostsFile(t *testing.T) {
	t.Parallel()
	w, build := hostsRepo(t)
	machine := newFakeMachine(t)
	hosts := newFakeHosts()
	res := runHostsStep(t, w.repo, machine, hosts, build)
	wantCode(t, res, exitHeld)
	wantOut(t, "stdout", res.stdout, factNoHosts)
	if runs := machine.runs(); len(runs) != 0 {
		t.Errorf("the step ran %v, want no command", runs)
	}
	wantNone(t, hosts)
}

// TestUpdateOrreryQueuedWhenPackageFileChanged: a host whose build differs from the candidate in a file the package is
// built from needs the candidate, so the step queues it an UpdateOrrery in its inbox, with the install argv named for
// it. The facts name each host as waiting on the item it queued. The file may be the package's own, one of the module's
// packages it depends on, or a nix file the package reads.
func TestUpdateOrreryQueuedWhenPackageFileChanged(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, file, text string
	}{
		{name: "a file of a dependency", file: "internal/lib/lib.go", text: libChanged},
		{name: "a file of the package", file: "cmd/app/main.go", text: "package main\n\nfunc main() {}\n"},
		{name: "a nix file", file: "flake.nix", text: "{ changed = true; }\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w, build := hostsRepo(t)
			candidate := commitFile(t, w.repo, c.file, c.text)
			hosts := newFakeHosts(
				hostRecord("alpha", protocol.FleetProtocolVersion, build),
				hostRecord("beta", protocol.FleetProtocolVersion, build),
			)
			res := runHostsStep(t, candidateWorktree(t, w, candidate), osMachine{}, hosts, candidate)
			wantCode(t, res, exitHeld)
			wantQueued(t, hosts, candidate, "alpha", "beta")
			wantOut(t, "stdout", res.stdout,
				"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate,
				"host beta: waiting on inbox item 2, an UpdateOrrery for candidate "+candidate)
		})
	}
}

// TestUpdateOrreryNeverHeardHostQueuedAndNamed: a host the controller has never heard on the fleet protocol, with
// protocol 0 and no build, needs the candidate, so the step queues it one UpdateOrrery with the install argv named for
// it. The step holds once the item is queued, and names the host as never heard with the item it waits on, never as
// no host.
func TestUpdateOrreryNeverHeardHostQueuedAndNamed(t *testing.T) {
	t.Parallel()
	w, _ := hostsRepo(t)
	candidate := commitFile(t, w.repo, "internal/other/other.go", otherChanged)
	record := &fleetv1.HostRecord{Name: "alpha"}
	hosts := newFakeHosts(record)
	res := runHostsStep(t, candidateWorktree(t, w, candidate), osMachine{}, hosts, candidate)
	wantCode(t, res, exitHeld)
	wantQueued(t, hosts, candidate, "alpha")
	wantOut(t, "stdout", res.stdout,
		"host alpha: never heard on the fleet protocol, waiting on inbox item 1, an UpdateOrrery for candidate "+
			candidate)
	if strings.Contains(res.stdout, factNoHosts) {
		t.Errorf("stdout holds %q, want the host named:\n%s", factNoHosts, res.stdout)
	}
	// A held run prints no reason, so the reason the host needs the update is read from the check directly.
	h := &updateHosts{candidate: candidate}
	why := h.needOf(context.Background(), record, nil)
	if !strings.Contains(why, "never been heard on the fleet protocol") {
		t.Errorf("needOf = %q, want the host never heard on the fleet protocol", why)
	}
}

// TestUpdateOrreryNoneWhenReleaseTouchesNoPackageFile: a release whose change touches no file the package is built from
// queues nothing for a host on an older build with the same protocol, and the facts name each host as needing none.
func TestUpdateOrreryNoneWhenReleaseTouchesNoPackageFile(t *testing.T) {
	t.Parallel()
	w, build := hostsRepo(t)
	candidate := commitFile(t, w.repo, "internal/other/other.go", otherChanged)
	hosts := newFakeHosts(
		hostRecord("alpha", protocol.FleetProtocolVersion, build),
		hostRecord("beta", protocol.FleetProtocolVersion, build),
	)
	res := runHostsStep(t, candidateWorktree(t, w, candidate), osMachine{}, hosts, candidate)
	wantCode(t, res, exitHeld)
	wantNone(t, hosts)
	wantOut(t, "stdout", res.stdout,
		"host alpha: needs no update to candidate "+candidate,
		"host beta: needs no update to candidate "+candidate)
}

// TestUpdateOrreryQueuedWhenProtocolDiffers: a host that reports a protocol other than the controller's needs the
// candidate whatever its build, so each such host is queued, even when the release touches no file the package is built
// from.
func TestUpdateOrreryQueuedWhenProtocolDiffers(t *testing.T) {
	t.Parallel()
	w, build := hostsRepo(t)
	candidate := commitFile(t, w.repo, "internal/other/other.go", otherChanged)
	hosts := newFakeHosts(
		hostRecord("alpha", protocol.FleetProtocolVersion+1, build),
		hostRecord("beta", 0, build),
	)
	res := runHostsStep(t, candidateWorktree(t, w, candidate), osMachine{}, hosts, candidate)
	wantCode(t, res, exitHeld)
	wantQueued(t, hosts, candidate, "alpha", "beta")
	wantOut(t, "stdout", res.stdout,
		"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate,
		"host beta: waiting on inbox item 2, an UpdateOrrery for candidate "+candidate)
}

// TestUpdateOrreryQueuedWhenDifferenceCannotBeComputed: a host whose build is empty, is not a commit the repository
// holds, or is a commit whose difference from the candidate cannot be read, is queued, even when the release touches no
// file the package is built from.
func TestUpdateOrreryQueuedWhenDifferenceCannotBeComputed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		build func(t *testing.T, repo string) string
	}{
		{name: "no build", build: func(*testing.T, string) string { return "" }},
		{name: "a build git does not know", build: func(*testing.T, string) string {
			return "1234567890abcdef1234567890abcdef12345678"
		}},
		{name: "a build whose tree the repository lacks", build: danglingCommit},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w, _ := hostsRepo(t)
			build := c.build(t, w.repo)
			candidate := commitFile(t, w.repo, "internal/other/other.go", otherChanged)
			hosts := newFakeHosts(hostRecord("alpha", protocol.FleetProtocolVersion, build))
			res := runHostsStep(t, candidateWorktree(t, w, candidate), osMachine{}, hosts, candidate)
			wantCode(t, res, exitHeld)
			wantQueued(t, hosts, candidate, "alpha")
			wantOut(t, "stdout", res.stdout,
				"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate)
		})
	}
}

// TestUpdateOrreryNoneForHostOnCandidate: a host whose build is the candidate needs nothing, and is named as on it,
// while a host on an older build that the change reaches is queued in the same run.
func TestUpdateOrreryNoneForHostOnCandidate(t *testing.T) {
	t.Parallel()
	w, build := hostsRepo(t)
	candidate := commitFile(t, w.repo, "internal/lib/lib.go", libChanged)
	hosts := newFakeHosts(
		hostRecord("alpha", protocol.FleetProtocolVersion, candidate),
		hostRecord("beta", protocol.FleetProtocolVersion, build),
	)
	res := runHostsStep(t, candidateWorktree(t, w, candidate), osMachine{}, hosts, candidate)
	wantCode(t, res, exitHeld)
	wantQueued(t, hosts, candidate, "beta")
	wantOut(t, "stdout", res.stdout,
		"host alpha: on candidate "+candidate,
		"host beta: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate)
}

// TestHostsStepHeldWhenEveryHostRunsCandidate: every host runs the candidate, so the postcondition held before the
// step, which then does nothing and queues nothing.
func TestHostsStepHeldWhenEveryHostRunsCandidate(t *testing.T) {
	t.Parallel()
	w, _ := hostsRepo(t)
	candidate := commitFile(t, w.repo, "internal/lib/lib.go", libChanged)
	hosts := newFakeHosts(
		hostRecord("alpha", protocol.FleetProtocolVersion, candidate),
		hostRecord("beta", protocol.FleetProtocolVersion, candidate),
	)
	res := runHostsStep(t, candidateWorktree(t, w, candidate), osMachine{}, hosts, candidate)
	wantCode(t, res, exitHeld)
	wantNone(t, hosts)
	wantOut(t, "stdout", res.stdout, "the postcondition held before the step, so nothing was done",
		"host alpha: on candidate "+candidate, "host beta: on candidate "+candidate)
}

// TestUpdateOrreryPostconditionNamesWaitingHosts: the step holds when every host needs no update or has one waiting in
// its inbox. Its facts name each host on the candidate or needing none, and each host still waiting with its item's id.
// A host that already holds an update for the candidate is not queued again.
func TestUpdateOrreryPostconditionNamesWaitingHosts(t *testing.T) {
	t.Parallel()
	w, build := hostsRepo(t)
	candidate := commitFile(t, w.repo, "internal/lib/lib.go", libChanged)
	hosts := newFakeHosts(
		hostRecord("alpha", protocol.FleetProtocolVersion, build),
		hostRecord("delta", protocol.FleetProtocolVersion, build,
			&fleetv1.QueuedUpdate{Id: "7", TargetBuild: candidate}),
		hostRecord("beta", protocol.FleetProtocolVersion, candidate),
		hostRecord("gamma", protocol.FleetProtocolVersion+1, build),
	)
	res := runHostsStep(t, candidateWorktree(t, w, candidate), osMachine{}, hosts, candidate)
	wantCode(t, res, exitHeld)
	wantQueued(t, hosts, candidate, "alpha", "gamma")
	wantOut(t, "stdout", res.stdout,
		"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate,
		"host delta: waiting on inbox item 7, an UpdateOrrery for candidate "+candidate,
		"host beta: on candidate "+candidate,
		"host gamma: waiting on inbox item 2, an UpdateOrrery for candidate "+candidate)
}

// updateIDs returns the ids of the unsettled updates the host named name holds in hosts, in order.
func updateIDs(hosts *fakeHosts, name string) []string {
	hosts.mu.Lock()
	defer hosts.mu.Unlock()
	updates := hosts.record(name).GetUpdates()
	ids := make([]string, 0, len(updates))
	for _, update := range updates {
		ids = append(ids, update.GetId())
	}
	return ids
}

// TestUpdateSupersedesOlderItemsNamed: a host on an old build holds unsettled updates for a proper ancestor of the
// candidate and for a commit unrelated to it. The step queues the candidate on the host with supersedes naming only the
// ancestor's item, so the inbox settles that item and keeps the unrelated one. A second check then sees the ancestor's
// item gone, and holds on the item it queued for the candidate.
func TestUpdateSupersedesOlderItemsNamed(t *testing.T) {
	t.Parallel()
	w, build := hostsRepo(t)
	ancestor := commitFile(t, w.repo, "internal/other/other.go", otherChanged)
	candidate := commitFile(t, w.repo, "internal/lib/lib.go", libChanged)
	unrelated := commitFile(t, candidateWorktree(t, w, build), "internal/other/side.go", "package other\n\n// Side.\n")
	hosts := newFakeHosts(hostRecord("alpha", protocol.FleetProtocolVersion, build,
		&fleetv1.QueuedUpdate{Id: "7", TargetBuild: ancestor},
		&fleetv1.QueuedUpdate{Id: "8", TargetBuild: unrelated},
	))
	dir := candidateWorktree(t, w, candidate)
	res := runHostsStep(t, dir, osMachine{}, hosts, candidate)
	wantCode(t, res, exitHeld)
	wantQueued(t, hosts, candidate, "alpha")
	calls := hosts.queued()
	if len(calls) != 1 {
		t.Fatalf("the step sent %d QueueUpdate calls, want 1", len(calls))
	}
	if got := calls[0].GetSupersedes(); !slices.Equal(got, []string{"7"}) {
		t.Errorf("QueueUpdate on alpha supersedes %q, want [7]", got)
	}
	wantOut(t, "stdout", res.stdout,
		"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate)

	again := runHostsStep(t, dir, osMachine{}, hosts, candidate)
	wantCode(t, again, exitHeld)
	if got := updateIDs(hosts, "alpha"); !slices.Equal(got, []string{"8", "1"}) {
		t.Errorf("alpha holds updates %q, want [8 1]: the ancestor's item settled, the unrelated one kept", got)
	}
	wantQueued(t, hosts, candidate, "alpha")
	wantOut(t, "stdout", again.stdout,
		"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate)
}

// TestUpdateSupersedesNothingQueuedBehindDescendant: a host on an old build holds an unsettled update for a commit that
// descends from the candidate, so the candidate is already contained in it. The step queues nothing and holds, and its
// fact names the host, the item's id and the item's target.
func TestUpdateSupersedesNothingQueuedBehindDescendant(t *testing.T) {
	t.Parallel()
	w, build := hostsRepo(t)
	candidate := commitFile(t, w.repo, "internal/lib/lib.go", libChanged)
	descendant := commitFile(t, w.repo, "internal/other/other.go", otherChanged)
	hosts := newFakeHosts(hostRecord("alpha", protocol.FleetProtocolVersion, build,
		&fleetv1.QueuedUpdate{Id: "7", TargetBuild: descendant},
	))
	res := runHostsStep(t, candidateWorktree(t, w, candidate), osMachine{}, hosts, candidate)
	wantCode(t, res, exitHeld)
	wantNone(t, hosts)
	wantOut(t, "stdout", res.stdout,
		"host alpha: waiting on inbox item 7, an UpdateOrrery for "+descendant+", which contains candidate "+candidate)
}

// The texts of the files the import-graph test builds on. internal/lib's lib.go embeds data.txt, and the package has a
// cgo file, cgo.go, and a test file, lib_test.go. Each changed text differs from the one its build holds.
const (
	libWithEmbed = "package lib\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n\n" +
		"// Hello is called by the package.\nfunc Hello() {}\n"
	libWithEmbedChanged = "package lib\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n\n" +
		"// Hello changed.\nfunc Hello() {}\n"
	cgoFile        = "package lib\n\nimport \"C\"\n\nfunc Cgo() {}\n"
	cgoChanged     = "package lib\n\nimport \"C\"\n\n// Cgo changed.\nfunc Cgo() {}\n"
	libTest        = "package lib\n\nimport \"testing\"\n\nfunc TestHello(t *testing.T) {}\n"
	libTestChanged = "package lib\n\nimport \"testing\"\n\n// TestHello changed.\nfunc TestHello(t *testing.T) {}\n"
)

// importGraphRepo returns a world whose repository holds the fixture with internal/lib as the import-graph test reads
// it: lib.go embeds data.txt, and the package has a cgo file and a test file. It returns that build.
func importGraphRepo(t *testing.T) (*world, string) {
	t.Helper()
	w, _ := hostsRepo(t)
	for _, file := range [][2]string{
		{"internal/lib/lib.go", libWithEmbed},
		{"internal/lib/data.txt", "data\n"},
		{"internal/lib/cgo.go", cgoFile},
		{"internal/lib/lib_test.go", libTest},
	} {
		writeFile(t, w.repo, file[0], file[1])
	}
	gitIn(t, w.repo, "add", "--all")
	gitIn(t, w.repo, "commit", "-q", "-m", "import graph")
	return w, gitIn(t, w.repo, "rev-parse", "HEAD")
}

// TestUpdateOrreryReadsImportGraphWithoutGoCommand: the step reads a package's file set in-process from the candidate's
// import graph, so a machine that runs no go command still queues a host whose build differs from the candidate in a
// file the package is built from. That file may be a Go file of a dependency, an embedded file or a cgo file. A file no
// build of the package reads, such as another package's or a test file, queues none, and the step holds.
func TestUpdateOrreryReadsImportGraphWithoutGoCommand(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, file, text string
		queued           bool
	}{
		{name: "a change to a dependency", file: "internal/lib/lib.go", text: libWithEmbedChanged, queued: true},
		{name: "a change to an embedded file", file: "internal/lib/data.txt", text: "changed\n", queued: true},
		{name: "a change to a cgo file", file: "internal/lib/cgo.go", text: cgoChanged, queued: true},
		{name: "a change to an unrelated package", file: "internal/other/other.go", text: otherChanged},
		{name: "a change to a test file", file: "internal/lib/lib_test.go", text: libTestChanged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w, build := importGraphRepo(t)
			candidate := commitFile(t, w.repo, c.file, c.text)
			machine := newFakeMachine(t)
			hosts := newFakeHosts(hostRecord("alpha", protocol.FleetProtocolVersion, build))
			res := runHostsStep(t, candidateWorktree(t, w, candidate), machine, hosts, candidate)
			wantCode(t, res, exitHeld)
			for _, run := range machine.runs() {
				if run.argv[0] == "go" {
					t.Errorf("the step ran %q, want no go command", run.argv)
				}
			}
			if c.queued {
				wantQueued(t, hosts, candidate, "alpha")
			} else {
				wantNone(t, hosts)
			}
		})
	}
}

// TestUpdateOrreryHostsStepRunsNoSSH: the hosts step reaches its hosts through orreryd and runs no ssh. Its source
// names no path of this repository, such as a flake, a unit or a package, which the project file names instead.
func TestUpdateOrreryHostsStepRunsNoSSH(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("hosts.go")
	if err != nil {
		t.Fatalf("read hosts.go: %v", err)
	}
	for _, word := range []string{"ssh", "nix-config", "flake.nix", "flake.lock", "web-node-modules", "cmd/orrery",
		"orrery-node"} {
		if strings.Contains(string(src), word) {
			t.Errorf("hosts.go holds %q", word)
		}
	}
}

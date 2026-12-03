package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	fleetv1connect "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// hostsPackage is the package a hosts command reads the files of its build from.
const hostsPackage = "./cmd/app"

// hostsHeard is the unix second a fake host reports it was last heard from. Any second but 0 counts as heard.
const hostsHeard int64 = 1790000000

// hostsLibChanged is the text of internal/lib/lib.go after a change to a file the package is built from.
const hostsLibChanged = "package lib\n\n// Hello changed.\nfunc Hello() {}\n"

// hostsOtherChanged is the text of internal/other/other.go after a change to a file no build of the package reads.
const hostsOtherChanged = "package other\n\n// Changed.\n"

// hostsFiles are the files of the fixture's first build: a Go module whose package hostsPackage imports internal/lib,
// the nix files, and internal/other, which no build of the package reads.
func hostsFiles() [][2]string {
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

// hostsInstallArgv is the install argv a host is queued with, with its name where {host} is in the run argv.
func hostsInstallArgv(host string) []string {
	return []string{"install-orrery", "--host", host}
}

// hostsArgs returns the command line of `orrery-deploy hosts <mode>` for candidate, on the fixture's package, its nix
// files and its install argv.
func hostsArgs(mode, candidate string) []string {
	return []string{"hosts", mode, "-candidate", candidate, "-package", hostsPackage,
		"-nix", "flake.nix", "-nix", "flake.lock", "--", "install-orrery", "--host", "{host}"}
}

// hostsRepo makes a repository on main whose one commit holds the fixture's files. It returns the repository and that
// commit, the build a host runs before any change. The hosts command reads only the repository it runs in, so the
// repository has no origin.
func hostsRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	for _, file := range hostsFiles() {
		writeFile(t, dir, file[0], file[1])
	}
	gitIn(t, dir, "add", "--all")
	gitIn(t, dir, "commit", "-q", "-m", "fixture")
	return dir, gitIn(t, dir, "rev-parse", "HEAD")
}

// hostsWorktree checks commit out detached in a worktree of the repository at dir, and returns the worktree's
// directory: the directory the command runs in, as orreryd runs it at the candidate.
func hostsWorktree(t *testing.T, dir, commit string) string {
	t.Helper()
	wt := filepath.Join(t.TempDir(), "candidate")
	gitIn(t, dir, "worktree", "add", "-q", "--detach", wt, commit)
	return wt
}

// hostsDanglingCommit writes a commit object whose tree the repository does not hold, which git names but cannot read
// the difference of, and returns its id.
func hostsDanglingCommit(t *testing.T, dir string) string {
	t.Helper()
	text := "tree " + strings.Repeat("1", 40) + "\nauthor Test <test@example.invalid> 0 +0000\n" +
		"committer Test <test@example.invalid> 0 +0000\n\ndangling\n"
	tmp := t.TempDir()
	writeFile(t, tmp, "commit", text)
	return gitIn(t, dir, "hash-object", "-t", "commit", "-w", filepath.Join(tmp, "commit"))
}

// hostsFake is the controller's Hosts client in a test. List answers the records it holds. QueueUpdate queues an
// UpdateOrrery in the record of the host it names, as the controller's inbox does: it answers the item the record
// already holds for the target, or queues one with the next id. Each request is recorded. Call, Send and Watch answer
// unimplemented: the hosts command runs no pane work.
type hostsFake struct {
	records []*fleetv1.HostRecord
	calls   []*fleetv1.HostsQueueUpdateRequest
	nextID  int
}

// hostsRecord returns the record of a host that reports version and build, and holds the updates given. The controller
// has heard the host.
func hostsRecord(name string, version uint32, build string, updates ...*fleetv1.QueuedUpdate) *fleetv1.HostRecord {
	return &fleetv1.HostRecord{Name: name, Heard: hostsHeard, Build: build, Protocol: version, Updates: updates}
}

// List answers the host records.
func (f *hostsFake) List(
	_ context.Context,
	_ *connect.Request[fleetv1.HostsListRequest],
) (*connect.Response[fleetv1.HostsListResponse], error) {
	return connect.NewResponse(&fleetv1.HostsListResponse{Hosts: f.records}), nil
}

// QueueUpdate queues an UpdateOrrery in the record of the host the request names, or answers the item that record
// already holds for the request's target. Queuing drops the items the request supersedes from the record. A host no
// record names is refused.
func (f *hostsFake) QueueUpdate(
	_ context.Context,
	req *connect.Request[fleetv1.HostsQueueUpdateRequest],
) (*connect.Response[fleetv1.HostsQueueUpdateResponse], error) {
	f.calls = append(f.calls, req.Msg)
	record := f.record(req.Msg.GetHost())
	if record == nil {
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no host %s", req.Msg.GetHost()))
	}
	for _, update := range record.GetUpdates() {
		if update.GetTargetBuild() == req.Msg.GetTargetBuild() {
			return connect.NewResponse(&fleetv1.HostsQueueUpdateResponse{Id: update.GetId()}), nil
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

// Call answers unimplemented.
func (f *hostsFake) Call(
	_ context.Context,
	_ *connect.Request[fleetv1.HostsCallRequest],
) (*connect.Response[fleetv1.HostsCallResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, fmt.Errorf("the fake hosts client runs no calls"))
}

// Send answers unimplemented.
func (f *hostsFake) Send(
	_ context.Context,
	_ *connect.Request[fleetv1.HostsSendRequest],
) (*connect.Response[fleetv1.HostsSendResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, fmt.Errorf("the fake hosts client runs no sends"))
}

// Watch answers unimplemented.
func (f *hostsFake) Watch(
	_ context.Context,
	_ *connect.Request[fleetv1.HostsWatchRequest],
) (*connect.ServerStreamForClient[fleetv1.HostsWatchResponse], error) {
	return nil, connect.NewError(connect.CodeUnimplemented, fmt.Errorf("the fake hosts client runs no watches"))
}

// record returns the record of the host named name, or nil when no record names it.
func (f *hostsFake) record(name string) *fleetv1.HostRecord {
	for _, record := range f.records {
		if record.GetName() == name {
			return record
		}
	}
	return nil
}

// hostsDeploy returns the deploy that runs a hosts command in dir, against the machine m and the controller client
// hosts, with its facts and failures written to stdout and stderr.
func hostsDeploy(dir string, m machine, hosts *hostsFake, stdout, stderr io.Writer) *deploy {
	return &deploy{
		git:     hostexec.NewLocal(),
		machine: m,
		repo:    dir,
		hosts:   func() (fleetv1connect.HostsClient, error) { return hosts, nil },
		stdout:  stdout,
		stderr:  stderr,
	}
}

// hostsRun runs the program with args, the arguments after its name, in dir, against the machine m and the controller
// client hosts. It returns the result.
func hostsRun(dir string, m machine, hosts *hostsFake, args []string) result {
	var stdout, stderr bytes.Buffer
	code := hostsDeploy(dir, m, hosts, &stdout, &stderr).main(context.Background(), args)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// hostsCommand runs `orrery-deploy hosts <mode>` for candidate in dir, as hostsRun does, and returns the result.
func hostsCommand(dir string, m machine, hosts *hostsFake, mode, candidate string) result {
	return hostsRun(dir, m, hosts, hostsArgs(mode, candidate))
}

// hostsWantQueued fails the test unless the client was sent a QueueUpdate for each of names, in order, each for target
// with the install argv named for its own host.
func hostsWantQueued(t *testing.T, hosts *hostsFake, target string, names ...string) {
	t.Helper()
	got := make([]string, 0, len(hosts.calls))
	for _, req := range hosts.calls {
		got = append(got, req.GetHost())
		want := hostsInstallArgv(req.GetHost())
		if req.GetTargetBuild() != target || !slices.Equal(req.GetArgv(), want) {
			t.Errorf("QueueUpdate on %s = target %s argv %q, want target %s argv %q", req.GetHost(),
				req.GetTargetBuild(), req.GetArgv(), target, want)
		}
	}
	if !slices.Equal(got, names) {
		t.Errorf("queued on hosts %q, want %q", got, names)
	}
}

// TestOrreryReleaseStepsHostsNoHostsHolds: a controller that lists no host holds both modes with the fact that nothing
// is switched. The command runs no command and queues nothing.
func TestOrreryReleaseStepsHostsNoHostsHolds(t *testing.T) {
	t.Parallel()
	dir, build := hostsRepo(t)
	for _, mode := range []string{modeCheck, modeRun} {
		m := newFakeMachine()
		hosts := &hostsFake{}
		res := hostsCommand(dir, m, hosts, mode, build)
		wantCode(t, res, exitHeld)
		wantOut(t, "stdout", res.stdout, factNoHosts)
		if len(m.calls) != 0 {
			t.Errorf("hosts %s ran %v, want no command", mode, m.calls)
		}
		hostsWantQueued(t, hosts, build)
	}
}

// TestOrreryReleaseStepsHostsQueuesHostsThatNeedIt: a host needs the candidate when its build differs from it in a file
// the package is built from or a nix file, when it reports another protocol, or when its build is empty, unknown to the
// repository, or a commit whose difference cannot be read. Check holds for none and names what it needs; run queues
// each in its inbox with the install argv named for it, and holds with each waiting on its item.
func TestOrreryReleaseStepsHostsQueuesHostsThatNeedIt(t *testing.T) {
	t.Parallel()
	onHead := func(_ *testing.T, _, head string) string { return head }
	cases := []struct {
		name, file, text string
		version          uint32
		build            func(t *testing.T, dir, head string) string
	}{
		{name: "a file of a dependency", file: "internal/lib/lib.go", text: hostsLibChanged,
			version: protocol.FleetProtocolVersion, build: onHead},
		{name: "a file of the package", file: "cmd/app/main.go", text: "package main\n\nfunc main() {}\n",
			version: protocol.FleetProtocolVersion, build: onHead},
		{name: "a nix file", file: "flake.nix", text: "{ changed = true; }\n",
			version: protocol.FleetProtocolVersion, build: onHead},
		{name: "another protocol", file: "internal/other/other.go", text: hostsOtherChanged,
			version: protocol.FleetProtocolVersion + 1, build: onHead},
		{name: "no build", file: "internal/other/other.go", text: hostsOtherChanged,
			version: protocol.FleetProtocolVersion, build: func(*testing.T, string, string) string { return "" }},
		{name: "a build git does not know", file: "internal/other/other.go", text: hostsOtherChanged,
			version: protocol.FleetProtocolVersion, build: func(*testing.T, string, string) string {
				return "1234567890abcdef1234567890abcdef12345678"
			}},
		{name: "a build whose tree the repository lacks", file: "internal/other/other.go", text: hostsOtherChanged,
			version: protocol.FleetProtocolVersion, build: func(t *testing.T, dir, _ string) string {
				t.Helper()
				return hostsDanglingCommit(t, dir)
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir, head := hostsRepo(t)
			candidate := commitFile(t, dir, c.file, c.text)
			build := c.build(t, dir, head)
			hosts := &hostsFake{records: []*fleetv1.HostRecord{
				hostsRecord("alpha", c.version, build),
				hostsRecord("beta", c.version, build),
			}}
			wt := hostsWorktree(t, dir, candidate)
			checked := hostsCommand(wt, osMachine{}, hosts, modeCheck, candidate)
			wantCode(t, checked, exitFailed)
			wantOut(t, "stderr", checked.stderr, "host alpha needs an update to candidate "+candidate)
			hostsWantQueued(t, hosts, candidate)
			res := hostsCommand(wt, osMachine{}, hosts, modeRun, candidate)
			wantCode(t, res, exitHeld)
			hostsWantQueued(t, hosts, candidate, "alpha", "beta")
			wantOut(t, "stdout", res.stdout,
				"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate,
				"host beta: waiting on inbox item 2, an UpdateOrrery for candidate "+candidate)
		})
	}
}

// TestOrreryReleaseStepsHostsNeverHeardHostNamed: a host the controller has never heard on the fleet protocol needs the
// candidate, so it is queued one UpdateOrrery, and its own fact names it as never heard with the item it waits on. The
// step holds with the host waiting on that item.
func TestOrreryReleaseStepsHostsNeverHeardHostNamed(t *testing.T) {
	t.Parallel()
	dir, _ := hostsRepo(t)
	candidate := commitFile(t, dir, "internal/other/other.go", hostsOtherChanged)
	hosts := &hostsFake{records: []*fleetv1.HostRecord{{Name: "alpha"}}}
	res := hostsCommand(hostsWorktree(t, dir, candidate), osMachine{}, hosts, modeRun, candidate)
	wantCode(t, res, exitHeld)
	hostsWantQueued(t, hosts, candidate, "alpha")
	wantOut(t, "stdout", res.stdout,
		"host alpha: never heard on the fleet protocol, waiting on inbox item 1, an UpdateOrrery for candidate "+
			candidate)
}

// TestOrreryReleaseStepsHostsUnchangedPackageNeedsNone: a candidate that changes no file the package is built from
// needs no update from a host on an older build of the same protocol. The step holds before it runs, and each host is
// named as needing none, or as on the candidate.
func TestOrreryReleaseStepsHostsUnchangedPackageNeedsNone(t *testing.T) {
	t.Parallel()
	dir, build := hostsRepo(t)
	candidate := commitFile(t, dir, "internal/other/other.go", hostsOtherChanged)
	hosts := &hostsFake{records: []*fleetv1.HostRecord{
		hostsRecord("alpha", protocol.FleetProtocolVersion, build),
		hostsRecord("beta", protocol.FleetProtocolVersion, candidate),
	}}
	res := hostsCommand(hostsWorktree(t, dir, candidate), osMachine{}, hosts, modeRun, candidate)
	wantCode(t, res, exitHeld)
	hostsWantQueued(t, hosts, candidate)
	wantOut(t, "stdout", res.stdout,
		"host alpha: needs no update to candidate "+candidate,
		"host beta: on candidate "+candidate,
		"the postcondition held before the step, so nothing was done")
}

// TestOrreryReleaseStepsHostsBuildPastCandidateNeedsNone: a host whose build is a later commit than the candidate, one
// that changes a file the package is built from, contains the candidate and needs no update, so it is never moved back.
// The step holds before it runs, and queues nothing.
func TestOrreryReleaseStepsHostsBuildPastCandidateNeedsNone(t *testing.T) {
	t.Parallel()
	dir, _ := hostsRepo(t)
	candidate := commitFile(t, dir, "internal/other/other.go", hostsOtherChanged)
	later := commitFile(t, dir, "internal/lib/lib.go", hostsLibChanged)
	hosts := &hostsFake{records: []*fleetv1.HostRecord{hostsRecord("alpha", protocol.FleetProtocolVersion, later)}}
	res := hostsCommand(hostsWorktree(t, dir, candidate), osMachine{}, hosts, modeRun, candidate)
	wantCode(t, res, exitHeld)
	hostsWantQueued(t, hosts, candidate)
	wantOut(t, "stdout", res.stdout,
		"host alpha: needs no update to candidate "+candidate,
		"the postcondition held before the step, so nothing was done")
}

// TestOrreryReleaseStepsHostsQueuedHostHolds: a host that already holds an UpdateOrrery for the candidate is named as
// waiting on its item and is not queued again. Once every host needs no update or waits on its item the step holds, so
// a second run queues nothing.
func TestOrreryReleaseStepsHostsQueuedHostHolds(t *testing.T) {
	t.Parallel()
	dir, build := hostsRepo(t)
	candidate := commitFile(t, dir, "internal/lib/lib.go", hostsLibChanged)
	hosts := &hostsFake{records: []*fleetv1.HostRecord{
		hostsRecord("alpha", protocol.FleetProtocolVersion, build),
		hostsRecord("delta", protocol.FleetProtocolVersion, build,
			&fleetv1.QueuedUpdate{Id: "7", TargetBuild: candidate}),
		hostsRecord("beta", protocol.FleetProtocolVersion, candidate),
		hostsRecord("gamma", protocol.FleetProtocolVersion+1, build),
	}}
	wt := hostsWorktree(t, dir, candidate)
	res := hostsCommand(wt, osMachine{}, hosts, modeRun, candidate)
	wantCode(t, res, exitHeld)
	hostsWantQueued(t, hosts, candidate, "alpha", "gamma")
	wantOut(t, "stdout", res.stdout,
		"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate,
		"host delta: waiting on inbox item 7, an UpdateOrrery for candidate "+candidate,
		"host beta: on candidate "+candidate,
		"host gamma: waiting on inbox item 2, an UpdateOrrery for candidate "+candidate)
	again := hostsCommand(wt, osMachine{}, hosts, modeRun, candidate)
	wantCode(t, again, exitHeld)
	wantOut(t, "stdout", again.stdout, "the postcondition held before the step, so nothing was done")
	hostsWantQueued(t, hosts, candidate, "alpha", "gamma")
}

// updateIDs returns the ids of the unsettled updates the host named name holds in hosts, in order.
func updateIDs(hosts *hostsFake, name string) []string {
	updates := hosts.record(name).GetUpdates()
	ids := make([]string, 0, len(updates))
	for _, update := range updates {
		ids = append(ids, update.GetId())
	}
	return ids
}

// TestUpdateSupersedesOlderItemsNamed: a host on an old build holds unsettled updates for a proper ancestor of the
// candidate and for a commit unrelated to it. The command queues the candidate on the host with supersedes naming only
// the ancestor's item, so the inbox settles that item and keeps the unrelated one. A second check then sees the
// ancestor's item gone, and holds on the item it queued for the candidate.
func TestUpdateSupersedesOlderItemsNamed(t *testing.T) {
	t.Parallel()
	dir, build := hostsRepo(t)
	ancestor := commitFile(t, dir, "internal/other/other.go", hostsOtherChanged)
	candidate := commitFile(t, dir, "internal/lib/lib.go", hostsLibChanged)
	unrelated := commitFile(t, hostsWorktree(t, dir, build), "internal/other/side.go", "package other\n\n// Side.\n")
	hosts := &hostsFake{records: []*fleetv1.HostRecord{hostsRecord("alpha", protocol.FleetProtocolVersion, build,
		&fleetv1.QueuedUpdate{Id: "7", TargetBuild: ancestor},
		&fleetv1.QueuedUpdate{Id: "8", TargetBuild: unrelated},
	)}}
	wt := hostsWorktree(t, dir, candidate)
	res := hostsCommand(wt, osMachine{}, hosts, modeRun, candidate)
	wantCode(t, res, exitHeld)
	if len(hosts.calls) != 1 {
		t.Fatalf("the command sent %d QueueUpdate calls, want 1", len(hosts.calls))
	}
	hostsWantQueued(t, hosts, candidate, "alpha")
	if got := hosts.calls[0].GetSupersedes(); !slices.Equal(got, []string{"7"}) {
		t.Errorf("QueueUpdate on alpha supersedes %q, want [7]", got)
	}
	wantOut(t, "stdout", res.stdout,
		"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate)

	again := hostsCommand(wt, osMachine{}, hosts, modeRun, candidate)
	wantCode(t, again, exitHeld)
	if got := updateIDs(hosts, "alpha"); !slices.Equal(got, []string{"8", "1"}) {
		t.Errorf("alpha holds updates %q, want [8 1]: the ancestor's item settled, the unrelated one kept", got)
	}
	hostsWantQueued(t, hosts, candidate, "alpha")
	wantOut(t, "stdout", again.stdout,
		"host alpha: waiting on inbox item 1, an UpdateOrrery for candidate "+candidate)
}

// TestUpdateSupersedesNothingQueuedBehindDescendant: a host on an old build holds an unsettled update for a commit that
// descends from the candidate, so the candidate is already contained in it. The command queues nothing and holds, and
// its fact names the host, the item's id and the item's target.
func TestUpdateSupersedesNothingQueuedBehindDescendant(t *testing.T) {
	t.Parallel()
	dir, build := hostsRepo(t)
	candidate := commitFile(t, dir, "internal/lib/lib.go", hostsLibChanged)
	descendant := commitFile(t, dir, "internal/other/other.go", hostsOtherChanged)
	hosts := &hostsFake{records: []*fleetv1.HostRecord{hostsRecord("alpha", protocol.FleetProtocolVersion, build,
		&fleetv1.QueuedUpdate{Id: "7", TargetBuild: descendant},
	)}}
	res := hostsCommand(hostsWorktree(t, dir, candidate), osMachine{}, hosts, modeRun, candidate)
	wantCode(t, res, exitHeld)
	hostsWantQueued(t, hosts, candidate)
	wantOut(t, "stdout", res.stdout,
		"host alpha: waiting on inbox item 7, an UpdateOrrery for "+descendant+", which contains candidate "+candidate)
}

// The texts of the files the import-graph test builds on. internal/lib's lib.go embeds data.txt, and the package has a
// cgo file, cgo.go, and a test file, lib_test.go. Each changed text differs from the one its build holds.
const (
	hostsLibWithEmbed = "package lib\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n\n" +
		"// Hello is called by the package.\nfunc Hello() {}\n"
	hostsLibWithEmbedChanged = "package lib\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n\n" +
		"// Hello changed.\nfunc Hello() {}\n"
	hostsCgoFile        = "package lib\n\nimport \"C\"\n\nfunc Cgo() {}\n"
	hostsCgoChanged     = "package lib\n\nimport \"C\"\n\n// Cgo changed.\nfunc Cgo() {}\n"
	hostsLibTest        = "package lib\n\nimport \"testing\"\n\nfunc TestHello(t *testing.T) {}\n"
	hostsLibTestChanged = "package lib\n\nimport \"testing\"\n\n// TestHello changed.\nfunc TestHello(t *testing.T) {}\n"
)

// hostsImportGraphRepo makes the fixture's repository with internal/lib as the import-graph test reads it: lib.go
// embeds data.txt, and the package has a cgo file and a test file. It returns the repository and that build.
func hostsImportGraphRepo(t *testing.T) (string, string) {
	t.Helper()
	dir, _ := hostsRepo(t)
	for _, file := range [][2]string{
		{"internal/lib/lib.go", hostsLibWithEmbed},
		{"internal/lib/data.txt", "data\n"},
		{"internal/lib/cgo.go", hostsCgoFile},
		{"internal/lib/lib_test.go", hostsLibTest},
	} {
		writeFile(t, dir, file[0], file[1])
	}
	gitIn(t, dir, "add", "--all")
	gitIn(t, dir, "commit", "-q", "-m", "import graph")
	return dir, gitIn(t, dir, "rev-parse", "HEAD")
}

// TestOrreryReleaseStepsHostsReadsImportGraphWithoutGoCommand: the command reads a package's file set in-process from
// the candidate's import graph, so a machine that runs no go command still queues a host whose build differs from the
// candidate in a file the package is built from. That file may be a Go file of a dependency, an embedded file or a cgo
// file. A file no build of the package reads, such as another package's or a test file, queues none, and the command
// holds.
func TestOrreryReleaseStepsHostsReadsImportGraphWithoutGoCommand(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, file, text string
		queued           bool
	}{
		{name: "a change to a dependency", file: "internal/lib/lib.go", text: hostsLibWithEmbedChanged, queued: true},
		{name: "a change to an embedded file", file: "internal/lib/data.txt", text: "changed\n", queued: true},
		{name: "a change to a cgo file", file: "internal/lib/cgo.go", text: hostsCgoChanged, queued: true},
		{name: "a change to an unrelated package", file: "internal/other/other.go", text: hostsOtherChanged},
		{name: "a change to a test file", file: "internal/lib/lib_test.go", text: hostsLibTestChanged},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir, build := hostsImportGraphRepo(t)
			candidate := commitFile(t, dir, c.file, c.text)
			m := newFakeMachine()
			hosts := &hostsFake{records: []*fleetv1.HostRecord{
				hostsRecord("alpha", protocol.FleetProtocolVersion, build),
			}}
			res := hostsCommand(hostsWorktree(t, dir, candidate), m, hosts, modeRun, candidate)
			wantCode(t, res, exitHeld)
			for _, ran := range m.calls {
				if ran.argv[0] == "go" {
					t.Errorf("the command ran %q, want no go command", ran.argv)
				}
			}
			if c.queued {
				hostsWantQueued(t, hosts, candidate, "alpha")
			} else {
				hostsWantQueued(t, hosts, candidate)
			}
		})
	}
}

// TestOrreryReleaseStepsHostsUsageRefused: a hosts command line with no -package, no -nix, a blank -nix or no run argv
// after -- exits 2 and names the hosts usage. It runs no command and queues nothing.
func TestOrreryReleaseStepsHostsUsageRefused(t *testing.T) {
	t.Parallel()
	dir, build := hostsRepo(t)
	base := []string{"hosts", modeRun, "-candidate", build}
	cases := []struct {
		name string
		args []string
	}{
		{name: "no package", args: append(slices.Clone(base), "-nix", "flake.nix", "--", "install-orrery")},
		{name: "no nix", args: append(slices.Clone(base), "-package", hostsPackage, "--", "install-orrery")},
		{name: "a blank nix", args: append(slices.Clone(base), "-package", hostsPackage, "-nix", " ", "--",
			"install-orrery")},
		{name: "no run argv", args: append(slices.Clone(base), "-package", hostsPackage, "-nix", "flake.nix")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newFakeMachine()
			hosts := &hostsFake{}
			res := hostsRun(dir, m, hosts, c.args)
			wantCode(t, res, exitUsage)
			wantOut(t, "stderr", res.stderr, hostsUsageLine)
			if res.stdout != "" || len(m.calls) != 0 || len(hosts.calls) != 0 {
				t.Errorf("a refused command line printed %q, ran %v and queued %d updates", res.stdout, m.calls,
					len(hosts.calls))
			}
		})
	}
}

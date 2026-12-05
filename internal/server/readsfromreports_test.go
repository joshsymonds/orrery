package server_test

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/open"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

// readsBFolder is the folder host b reports under its root, which a proposal may name.
const readsBFolder = "/b/project"

// fakeAgent is the agent of each host the ReadsFromReports tests name. A controller holds no address of it, so no call
// of a controller dials it. Each dial of the fake agent would count as one call of the agent.
type fakeAgent struct {
	calls  atomic.Int64
	called chan struct{}
}

// newFakeAgent returns a fake agent that no call reaches.
func newFakeAgent() *fakeAgent {
	return &fakeAgent{called: make(chan struct{}, 1)}
}

// requireNoCalls requires that the fake agent was dialed no time.
func requireNoCalls(t *testing.T, fake *fakeAgent) {
	t.Helper()
	if got := fake.calls.Load(); got != 0 {
		t.Fatalf("the fake agent was dialed %d times, want none", got)
	}
}

// answer is the result of one call that a test runs apart from itself.
type answer[T any] struct {
	value T
	err   error
}

// runCall runs call on a goroutine, and returns the channel its answer arrives on.
func runCall[T any](call func() (T, error)) <-chan answer[T] {
	done := make(chan answer[T], 1)
	go func() {
		value, err := call()
		done <- answer[T]{value: value, err: err}
	}()
	return done
}

// awaitAnswer returns the answer of the call done receives. A call that dials the fake agent fails the test at once: a
// call that reads the stored reports never reaches a host, and an answer that waited on the agent would never come.
func awaitAnswer[T any](t *testing.T, fake *fakeAgent, done <-chan answer[T]) answer[T] {
	t.Helper()
	select {
	case got := <-done:
		return got
	case <-fake.called:
		t.Fatalf("the call dialed the fake agent, which hangs")
	}
	return answer[T]{}
}

// reportClock is the controller's clock in the ReadsFromReports tests. It reads only the time the test sets.
type reportClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now returns the time the clock reads.
func (c *reportClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Set moves the clock to at.
func (c *reportClock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

// reportedPanesOfB returns the panes host b reports, as its heartbeat carries them: each without its host.
func reportedPanesOfB() []*orreryv1.Pane {
	return []*orreryv1.Pane{
		{
			Id: "%5", OrreryId: "b-5", Session: "b-work", Window: 2, Cwd: readsBFolder, Command: "claude",
			State: "waiting", Summary: "b summary", Label: "b label", Changed: 1700000500, Seen: 1700000600,
			Question: "b asks", Context: "b context", Tool: "Bash", ClaudeSession: "b-claude",
		},
		{Id: "%6", OrreryId: "b-6", State: "idle"},
	}
}

// reportedHeartbeat returns the heartbeat host b last stored: its folder, and its panes.
func reportedHeartbeat() *fleetv1.Heartbeat {
	heartbeat := &fleetv1.Heartbeat{Folders: []string{readsBFolder}}
	for _, pane := range reportedPanesOfB() {
		heartbeat.Panes = append(heartbeat.Panes, &fleetv1.HostPane{Server: "-L b", Pane: pane})
	}
	return heartbeat
}

// wantPanesOfB returns the panes Panes.List lists for host b: each as reportedPanesOfB gives it, naming host b, and
// unreachable when unreachable is set.
func wantPanesOfB(unreachable bool) []*orreryv1.Pane {
	panes := reportedPanesOfB()
	for _, pane := range panes {
		pane.Host = routingHost
		pane.Unreachable = unreachable
	}
	return panes
}

// requirePanes requires got to hold the panes of want, in order, and reports each pane that differs.
func requirePanes(t *testing.T, want, got []*orreryv1.Pane) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("panes = %v, want %v", got, want)
	}
	for index := range want {
		if !proto.Equal(want[index], got[index]) {
			t.Errorf("pane %d = %v, want %v", index, got[index], want[index])
		}
	}
}

// readsHandler serves a controller whose hosts.toml hosts are b and c. Its store holds the controller's report, which
// lists controllerFolders and is heard at reportUnix, and host b's report, heard at reportUnix too, and its clock is
// now. Its Picker is picker, or nil for no Picker. The controller is routingController.
func readsHandler(
	t *testing.T, now func() time.Time, picker func() (open.Config, error), controllerFolders ...string,
) http.Handler {
	t.Helper()
	path := seedReports(t, controllerReport(controllerFolders...), storedReport{
		host: routingHost, heard: time.Unix(reportUnix, 0), heartbeat: reportedHeartbeat(),
		load: statusBLoad, memory: statusBMemory,
	})
	handler, err := server.New(server.Config{
		Logins:   []string{allowedLogin},
		HostName: routingController,
		Tmux:     newTmuxClient(t),
		Push:     newPushStore(t),
		Hosts:    []string{routingHost, statusHostC},
		Sessions: store.NewReader(path),
		Picker:   picker,
		Now:      now,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

// readsPicker returns the open configuration of a Propose test: the controller's folders under root, and the fake
// claude at claude.
func readsPicker(t *testing.T, root, claude string) func() (open.Config, error) {
	t.Helper()
	cfg := open.Config{Tmux: newTmuxClient(t), Claude: claude, Root: root, Home: t.TempDir()}
	return func() (open.Config, error) { return cfg, nil }
}

// awaitList calls Panes.List through panes, and returns the panes of its answer.
func awaitList(t *testing.T, fake *fakeAgent, panes orreryv1connect.PanesClient) []*orreryv1.Pane {
	t.Helper()
	got := awaitAnswer(t, fake, runCall(func() (*connect.Response[orreryv1.PanesListResponse], error) {
		return panes.List(t.Context(), connect.NewRequest(&orreryv1.PanesListRequest{}))
	}))
	if got.err != nil {
		t.Fatalf("Panes.List: %v", got.err)
	}
	return got.value.Msg.GetPanes()
}

// awaitStatus calls Host.Status through host, and returns the entries of its answer.
func awaitStatus(t *testing.T, fake *fakeAgent, host orreryv1connect.HostClient) []*orreryv1.HostEntry {
	t.Helper()
	got := awaitAnswer(t, fake, runCall(func() (*connect.Response[orreryv1.HostStatusResponse], error) {
		return host.Status(t.Context(), connect.NewRequest(&orreryv1.HostStatusRequest{}))
	}))
	if got.err != nil {
		t.Fatalf("Host.Status: %v", got.err)
	}
	return got.value.Msg.GetHosts()
}

// awaitPropose calls Picker.Propose of text through picker, and returns the proposals of its answer.
func awaitPropose(
	t *testing.T, fake *fakeAgent, picker orreryv1connect.PickerClient, text string,
) []*orreryv1.StartProposal {
	t.Helper()
	got := awaitAnswer(t, fake, runCall(func() (*connect.Response[orreryv1.ProposeResponse], error) {
		return picker.Propose(t.Context(), connect.NewRequest(&orreryv1.ProposeRequest{Text: text}))
	}))
	if got.err != nil {
		t.Fatalf("Picker.Propose: %v", got.err)
	}
	return got.value.Msg.GetProposals()
}

// TestReadsFromReportsPanesList lists the panes of a controller whose host b reported its panes, while host c never
// reported and b's agent hangs. The listing carries b's panes from the heartbeat b stored, each naming b and reachable,
// and none of c's. No host is dialed.
func TestReadsFromReportsPanesList(t *testing.T) {
	t.Parallel()
	fake := newFakeAgent()
	panes := panesClient(t, readsHandler(t, reportNow, nil))

	requirePanes(t, wantPanesOfB(false), awaitList(t, fake, panes))
	requireNoCalls(t, fake)
}

// TestReadsFromReportsHostStatus answers Host.Status over a controller whose host b reported at reportUnix, while
// host c never reported and b's agent hangs. The controller reads reachable, with the load and memory of its stored
// health. b reads reachable, with its heard time and the load and memory it reported. c reads unreachable with heard 0,
// both percents 0, and no stats, with the reason that it sent no health. No host is dialed.
func TestReadsFromReportsHostStatus(t *testing.T) {
	t.Parallel()
	fake := newFakeAgent()
	host := hostClient(t, readsHandler(t, reportNow, nil))

	requireHostEntries(t, []*orreryv1.HostEntry{
		storedControllerEntry(),
		{Name: routingHost, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true},
		{Name: statusHostC, StatsUnread: "no health received"},
	}, awaitStatus(t, fake, host))
	requireNoCalls(t, fake)
}

// TestReadsFromReportsPickerPropose proposes over a controller whose host b reported its folder, while host c never
// reported and b's agent hangs. The model reads the controller's and b's loads and folders, and does not read c. A
// reply that names c's folder, which c never reported, gets no proposal, and b's and the controller's folders do.
func TestReadsFromReportsPickerPropose(t *testing.T) {
	t.Parallel()
	fake := newFakeAgent()
	root := t.TempDir()
	controllerDir := filepath.Join(root, "dir-a1")
	mkdirAt(t, controllerDir)
	claude, stdin := installProposeClaude(t, strings.Join([]string{
		"c /c/project", "b " + readsBFolder, "a " + controllerDir,
	}, "\n")+"\n")
	picker := pickerClient(t, readsHandler(t, reportNow, readsPicker(t, root, claude), controllerDir))

	requireProposals(t, []*orreryv1.StartProposal{
		{Host: routingHost, Dir: readsBFolder},
		{Host: routingController, Dir: controllerDir},
	}, awaitPropose(t, fake, picker, "example text"))
	lines := readStdin(t, stdin)
	for _, want := range []string{"host a load 25.5% memory 61.25%", "host b load 150.5% memory 40.75%"} {
		if !slices.Contains(lines, want) {
			t.Errorf("stdin has no line %q", want)
		}
	}
	if slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "host c ") }) {
		t.Errorf("stdin names the host c, which never reported")
	}
	requireNoCalls(t, fake)
}

// TestReadsFromReportsOfflineAfterSixtySeconds reads a controller's answers as the reports of host b and of the
// controller age. Both were heard at reportUnix. At 60 s both are still online. At 61 s both are offline: Panes.List
// lists b's panes unreachable, with every other field kept, Host.Status reads b and the controller unreachable with
// their heard time and the percents they last reported, and Picker.Propose proposes no folder on b, while the
// controller's folder still counts. Host c, which never reported, reads heard 0. No host is dialed at any of these
// times.
func TestReadsFromReportsOfflineAfterSixtySeconds(t *testing.T) {
	t.Parallel()
	fake := newFakeAgent()
	root := t.TempDir()
	controllerDir := filepath.Join(root, "dir-a1")
	mkdirAt(t, controllerDir)
	claude, _ := installProposeClaude(t, "b "+readsBFolder+"\na "+controllerDir+"\n")
	clock := &reportClock{now: time.Unix(reportUnix, 0)}
	handler := readsHandler(t, clock.Now, readsPicker(t, root, claude), controllerDir)
	panes := panesClient(t, handler)
	host := hostClient(t, handler)
	picker := pickerClient(t, handler)
	controller := storedControllerEntry()
	controllerUnreachable := &orreryv1.HostEntry{
		Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Heard: reportUnix,
	}
	neverHeard := &orreryv1.HostEntry{Name: statusHostC, StatsUnread: "no health received"}
	bReachable := &orreryv1.HostEntry{
		Name: routingHost, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix, Reachable: true,
	}
	bUnreachable := &orreryv1.HostEntry{
		Name: routingHost, LoadPercent: statusBLoad, MemoryPercent: statusBMemory, Heard: reportUnix,
	}
	proposedB := []*orreryv1.StartProposal{
		{Host: routingHost, Dir: readsBFolder},
		{Host: routingController, Dir: controllerDir},
	}
	proposedControllerOnly := []*orreryv1.StartProposal{{Host: routingController, Dir: controllerDir}}

	requirePanes(t, wantPanesOfB(false), awaitList(t, fake, panes))
	requireHostEntries(t, []*orreryv1.HostEntry{controller, bReachable, neverHeard}, awaitStatus(t, fake, host))
	requireProposals(t, proposedB, awaitPropose(t, fake, picker, "example text"))

	clock.Set(time.Unix(reportUnix+60, 0))
	requireHostEntries(t, []*orreryv1.HostEntry{controller, bReachable, neverHeard}, awaitStatus(t, fake, host))

	clock.Set(time.Unix(reportUnix+61, 0))
	requirePanes(t, wantPanesOfB(true), awaitList(t, fake, panes))
	requireHostEntries(
		t,
		[]*orreryv1.HostEntry{controllerUnreachable, bUnreachable, neverHeard},
		awaitStatus(t, fake, host),
	)
	requireProposals(t, proposedControllerOnly, awaitPropose(t, fake, picker, "example text"))
	requireNoCalls(t, fake)
}

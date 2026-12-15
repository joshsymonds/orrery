package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	h "github.com/joshsymonds/orrery/internal/hostrelay"
)

type custodyTest struct {
	observer  *h.ClientObserver
	session   h.ClientSession
	client    *http.Client
	attempt   h.ClientAttempt
	assertion h.ClientAssertion
	msg       *v1.AcquireRequest
	home      string
	machine   h.MachineMeasure
	challenge chan string
	received  chan struct{}
	release   chan struct{}
	call      chan error
}

const (
	sandboxMachineID = "sandbox-fixture-machine"
	sandboxBootID    = "sandbox-fixture-boot"
)

// sandboxMachine supplies the machine identity that the Nix sandbox lacks, /etc/machine-id. The fixture writes its
// own identity files once per test and returns the measurement over them, so signing and custody read the same value.
func sandboxMachine(t *testing.T) h.MachineMeasure {
	t.Helper()
	dir := t.TempDir()
	machinePath := filepath.Join(dir, "machine-id")
	bootPath := filepath.Join(dir, "boot-id")
	remoteOK(t, os.WriteFile(machinePath, []byte(sandboxMachineID+"\n"), 0600))
	remoteOK(t, os.WriteFile(bootPath, []byte(sandboxBootID+"\n"), 0600))
	return func() (h.MachineIdentity, error) { return h.MeasureFiles(machinePath, bootPath) }
}

func (nodeTest *custodyTest) configure(t *testing.T) h.ForwardConfig {
	t.Helper()
	var cfg h.ForwardConfig
	remoteOK(
		t,
		configureClientNode(
			t.Context(),
			&cfg,
			nodeTest.home,
			func(string) string { return nodeTest.home },
			slog.Default(),
			nodeTest.machine,
		),
	)
	nodeTest.observer = cfg.Observer
	nodeTest.session.Generation += "x"
	remoteOK(t, nodeTest.observer.Activate(t.Context(), nodeTest.session))
	return cfg
}

func newCustodyTest(t *testing.T, args []string) *custodyTest {
	t.Helper()
	nodeTest := &custodyTest{
		home:    t.TempDir(),
		session: h.ClientSession{Version: h.ClientProtocol, Host: "pc", Incarnation: "stable"},
		machine: sandboxMachine(t),
	}
	cfg := nodeTest.configure(t)
	nodeTest.received = make(chan struct{})
	nodeTest.challenge = make(chan string, 1)
	nodeTest.release = make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, result *http.Request) {
		if result.URL.Path != enginev1connect.PoolsAcquireProcedure {
			nonce := rand.Text()
			nodeTest.challenge <- nonce
			w.Header().Set("Orrery-Client-Challenge", nonce)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, err := io.Copy(io.Discard, result.Body)
		if err != nil || result.Trailer.Get("Orrery-Client-Proof") == "" {
			t.Error("missing stream proof")
		}
		nodeTest.received <- struct{}{}
		<-nodeTest.release
	}))
	cfg.Address = strings.TrimPrefix(server.URL, "http://")
	cfg.Secret = "synthetic"
	ln, err := net.Listen("unix", filepath.Join(nodeTest.home, "sessions.sock"))
	remoteOK(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- h.Forward(ctx, ln, cfg) }()
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", ln.Addr().String())
	}
	nodeTest.client = &http.Client{Transport: &http.Transport{DialContext: dial}}
	nodeTest.msg = &v1.AcquireRequest{ClientPid: int32(os.Getpid()), Command: args}
	nodeTest.open(t)
	t.Cleanup(func() {
		close(nodeTest.release)
		if err := <-nodeTest.call; err != nil {
			t.Error(err)
		}
		nodeTest.client.CloseIdleConnections()
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		server.Close()
	})
	conn, err := dial(ctx, "", "")
	remoteOK(t, err)
	defer conn.Close()
	peer, cwd, _, err := nodeTest.observer.Edges.Peer(ctx, conn)
	remoteOK(t, err)
	peer.Host, peer.Incarnation = nodeTest.session.Host, nodeTest.session.Incarnation
	request, err := h.SelectClient(nodeTest.msg, false)
	remoteOK(t, err)
	nodeTest.assertion = h.ClientAssertion{
		ID:         "consumed",
		Connection: <-nodeTest.challenge,
		Peer:       peer,
		Request:    request,
	}
	m := &fv.FleetMachine{MachineId: peer.MachineID, Incarnation: peer.Incarnation}
	nodeTest.attempt = h.ClientAttempt{
		Lease: fleet.ClientLease{Process: peer, Directory: cwd, Work: request.Work},
		Use: fleet.Use{
			DecisionID: "decision",
			Snapshot:   fleet.SnapshotRef{ID: "snapshot"},
			Version:    fleet.RequestVersion{RequestID: "request"},
			Attempt: fleet.AttemptFence{
				RequestID: "request",
				GrantID:   "grant",
				HolderID:  "holder",
				LeaseID:   "lease",
				AttemptID: "attempt",
				Machine:   m,
			},
			Placement: fleet.Placement{RouteID: "local", HolderID: "holder", Destination: m},
		},
	}
	nodeTest.must(t, h.ClientAssociate)
	return nodeTest
}

func (nodeTest *custodyTest) open(t *testing.T) {
	t.Helper()
	raw, err := json.Marshal(nodeTest.msg)
	remoteOK(t, err)
	nodeTest.call = make(chan error, 1)
	go func() {
		resp, err := nodeTest.client.Post(
			"http://unix"+enginev1connect.PoolsAcquireProcedure,
			"application/json",
			bytes.NewReader(raw),
		)
		if err == nil {
			err = resp.Body.Close()
		}
		nodeTest.call <- err
	}()

	<-nodeTest.received
}

func (nodeTest *custodyTest) reconnect(t *testing.T, afterStop bool) {
	t.Helper()
	nodeTest.release <- struct{}{}
	remoteOK(t, <-nodeTest.call)
	nodeTest.refuse(t, nodeTest.command(h.ClientCurrent))
	nodeTest.msg.GrantId = "grant"
	nodeTest.open(t)
	request, err := h.SelectClient(nodeTest.msg, afterStop)
	remoteOK(t, err)
	nodeTest.assertion = h.ClientAssertion{
		Connection: <-nodeTest.challenge,
		ID:         rand.Text(),
		Peer:       nodeTest.attempt.Lease.Process,
		Request:    request,
	}
	nodeTest.must(t, h.ClientAssociate)
}

func (nodeTest *custodyTest) command(op h.ClientOperation) h.ClientCommand {
	command := h.ClientCommand{Session: nodeTest.session, Operation: op, Attempt: nodeTest.attempt}
	if op == h.ClientAssociate || op == h.ClientCurrent || op == h.ClientRegister || op == h.ClientConfirm {
		command.Assertion = nodeTest.assertion
	}
	return command
}

func (nodeTest *custodyTest) must(t *testing.T, op h.ClientOperation) h.ClientReply {
	t.Helper()
	result, err := nodeTest.observer.Dispatch(t.Context(), nodeTest.command(op))
	if err != nil {
		t.Fatalf("%s: %v", op, err)
	}
	return result
}

func (nodeTest *custodyTest) refuse(t *testing.T, command h.ClientCommand) {
	t.Helper()
	if _, err := nodeTest.observer.Dispatch(t.Context(), command); err == nil {
		t.Fatalf("accepted %s", command.Operation)
	}
}

func (nodeTest *custodyTest) local(t *testing.T, in h.ClientLocalRequest, want int) h.ClientRecord {
	t.Helper()
	raw, err := json.Marshal(in)
	remoteOK(t, err)
	resp, err := nodeTest.client.Post("http://unix"+h.ClientLocalPath, "application/json", bytes.NewReader(raw))
	remoteOK(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("local response %d want %d", resp.StatusCode, want)
	}
	var result h.ClientRecord
	if want == http.StatusOK {
		remoteOK(t, json.NewDecoder(resp.Body).Decode(&result))
	}
	return result
}

func TestFleetR9_ClientNode(t *testing.T) {
	t.Run("current", func(t *testing.T) {
		nodeTest := newCustodyTest(t, []string{"true"})
		cwd, err := os.Getwd()
		remoteOK(t, err)
		result := nodeTest.must(t, h.ClientCurrent).Reading
		if result.Directory != cwd || result.Config != filepath.Join(nodeTest.home, "orrery") ||
			result.Association.Assertion.Peer.PID != os.Getpid() {
			t.Fatal("incorrect live observation")
		}
		nodeTest.refuse(t, nodeTest.command(h.ClientAssociate))
		t.Chdir(nodeTest.home)
		nodeTest.refuse(t, nodeTest.command(h.ClientCurrent))
	})
	t.Run("changed-process", func(t *testing.T) {
		nodeTest := newCustodyTest(t, []string{"true"})
		command := nodeTest.command(h.ClientCurrent)
		command.Assertion.Peer.Start++
		nodeTest.refuse(t, command)
		command = nodeTest.command(h.ClientCurrent)
		command.Assertion.Peer.BootID = "other"
		nodeTest.refuse(t, command)
		command = nodeTest.command(h.ClientCurrent)
		command.Session.Generation = "old"
		nodeTest.refuse(t, command)
	})
	t.Run("uncertain", func(t *testing.T) {
		nodeTest := newCustodyTest(t, []string{"true"})
		nodeTest.must(t, h.ClientRegister)
		nodeTest.must(t, h.ClientConfirm)
		nodeTest.configure(t)
		nodeTest.refuse(t, nodeTest.command(h.ClientRedeem))
		nodeTest.refuse(t, nodeTest.command(h.ClientStop))
		if result := nodeTest.must(t, h.ClientInspect).Record; result.State != h.ClientStarted || result.EventID != "" {
			t.Fatal("lost uncertain ownership")
		}
	})
	for _, name := range []string{"wrong-work", "fast-exit", "restart", "stop"} {
		t.Run(name, func(t *testing.T) { exerciseCustody(t, name) })
	}
}

// TestFleetR9_SandboxCustody checks the machine fixture on its own: the sandbox may lack /etc/machine-id, the
// identity the observer signs is the fixture's, custody verifies that same identity, and a changed or absent identity
// is refused.
func TestFleetR9_SandboxCustody(t *testing.T) {
	machine := sandboxMachine(t)
	want, err := machine()
	remoteOK(t, err)
	if _, err := os.Stat("/etc/machine-id"); err != nil {
		t.Logf("sandbox input /etc/machine-id absent: %v", err)
	} else {
		t.Log("sandbox input /etc/machine-id present; the fixture does not read it")
	}
	if want.MachineID != sandboxMachineID || want.BootID != sandboxBootID {
		t.Fatalf("fixture measured machine-id=%q boot-id=%q", want.MachineID, want.BootID)
	}
	t.Logf("fixture identity machine-id=%s boot-id=%s", want.MachineID, want.BootID)

	nodeTest := newCustodyTest(t, []string{"true"})
	peer := nodeTest.must(t, h.ClientCurrent).Reading.Association.Assertion.Peer
	if peer.MachineID != want.MachineID || peer.BootID != want.BootID {
		t.Fatalf("signing observed machine-id=%q boot-id=%q", peer.MachineID, peer.BootID)
	}
	t.Logf("signing observed machine-id=%s boot-id=%s pid=%d", peer.MachineID, peer.BootID, peer.PID)

	start, _ := hostexec.LocalPeerProcess(os.Getpid())
	if start <= 0 {
		t.Fatal("no start ticks for the test process")
	}
	record := h.ClientRecord{
		Attempt: nodeTest.attempt,
		State:   h.ClientLive,
		Child:   h.ClientChild{PID: os.Getpid(), Group: os.Getpid(), Start: start},
	}
	if !(clientCustody{machine: machine}).clientIdentity(record) {
		t.Fatal("custody rejected the identity that signing observed")
	}
	t.Logf("custody verified parent identity machine-id=%s boot-id=%s", peer.MachineID, peer.BootID)

	changed := h.MachineMeasure(func() (h.MachineIdentity, error) {
		return h.MachineIdentity{MachineID: "changed-machine", BootID: want.BootID}, nil
	})
	if (clientCustody{machine: changed}).clientIdentity(record) {
		t.Fatal("custody accepted a changed machine identity")
	}
	t.Log("custody refused a changed machine identity")
	absent := h.MachineMeasure(func() (h.MachineIdentity, error) {
		return h.MachineIdentity{}, os.ErrNotExist
	})
	if (clientCustody{machine: absent}).clientIdentity(record) {
		t.Fatal("custody accepted an absent machine identity")
	}
	t.Log("custody refused an absent machine identity")

	socket := filepath.Join(t.TempDir(), "probe.sock")
	ln, err := net.Listen("unix", socket)
	remoteOK(t, err)
	defer ln.Close()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", socket)
	remoteOK(t, err)
	defer conn.Close()
	config := filepath.Join(t.TempDir(), "orrery")
	observed, _, _, err := h.ReadClientPeer(conn, config, changed)
	if err != nil || observed.MachineID == want.MachineID {
		t.Fatalf("observed machine-id=%q after change: %v", observed.MachineID, err)
	}
	if _, _, _, err := h.ReadClientPeer(conn, config, absent); err == nil {
		t.Fatal("observed a process with an absent machine identity")
	}
	t.Log("observer signed the changed identity and refused the absent one")
}

func exerciseCustody(t *testing.T, name string) {
	t.Helper()
	path, err := exec.LookPath("sh")
	remoteOK(t, err)
	marker := filepath.Join(t.TempDir(), "effect")
	args := []string{path, "-c", `printf done >> "$1"; exit 37`, "sh", marker}
	if name == "stop" {
		args[2] = "while :; do :; done"
	}
	nodeTest := newCustodyTest(t, args)
	nodeTest.must(t, h.ClientRegister)
	nodeTest.must(t, h.ClientConfirm)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	actual := args
	if name == "wrong-work" {
		actual = []string{path, "-c", "exit 38"}
	}
	cmd := exec.CommandContext(t.Context(), path, actual[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Ptrace: true, Setpgid: true}
	remoteOK(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	pid := cmd.Process.Pid
	var status unix.WaitStatus
	_, err = unix.Wait4(pid, &status, 0, nil)
	remoteOK(t, err)
	if !status.Stopped() {
		t.Fatal("no exec barrier")
	}
	start, _ := hostexec.LocalPeerProcess(pid)
	arm := &h.ClientHandoff{
		Version:   h.ClientProtocol,
		Request:   nodeTest.msg,
		RequestID: "request",
		GrantID:   "grant",
		Work:      nodeTest.attempt.Lease.Work,
		Child:     h.ClientChild{PID: pid, Group: pid, Start: start},
	}
	in := h.ClientLocalRequest{Arm: arm}
	if name == "wrong-work" {
		nodeTest.local(t, in, http.StatusForbidden)
		return
	}
	live := nodeTest.local(t, in, http.StatusOK)
	if !arm.Bound(live) {
		t.Fatal("child not bound")
	}
	nodeTest.local(t, in, http.StatusForbidden)
	forged := live
	forged.ExitCode = 37
	nodeTest.local(t, h.ClientLocalRequest{BeforeReap: &forged}, http.StatusForbidden)
	fd, err := unix.PidfdOpen(pid, 0)
	remoteOK(t, err)
	defer unix.Close(fd)
	remoteOK(t, unix.PtraceDetach(pid))
	if name == "stop" {
		testForeignMember(t, nodeTest, pid)
		nodeTest.reconnect(t, false)
		reclaim := nodeTest.command(h.ClientReclaim)
		reclaim.Assertion = nodeTest.assertion
		reply, reclaimErr := nodeTest.observer.Dispatch(t.Context(), reclaim)
		remoteOK(t, reclaimErr)
		if reply.Record.Child != live.Child {
			t.Fatal("reclaim replaced child")
		}
		testCustodyStop(t, nodeTest)
	}
	_, err = unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, -1)
	remoteOK(t, err)
	terminal := nodeTest.local(t, h.ClientLocalRequest{BeforeReap: &live}, http.StatusOK)
	if cmd.Wait() == nil {
		t.Fatal("missing child failure")
	}
	want, state := 37, h.ClientExited
	if name == "stop" {
		want, state = 137, h.ClientStopped
		nodeTest.reconnect(t, true)
		reoffer := nodeTest.command(h.ClientReoffer)
		reoffer.Assertion = nodeTest.assertion
		reply, reofferErr := nodeTest.observer.Dispatch(t.Context(), reoffer)
		remoteOK(t, reofferErr)
		if reply.Record.EventID != terminal.EventID {
			t.Fatal("reoffer lost stop")
		}
	}
	if terminal.ExitCode != want || terminal.State != state || terminal.EventID == "" || terminal.Child != arm.Child {
		t.Fatalf("wrong kernel evidence %+v", terminal)
	}
	if name == "restart" {
		testCustodyRestart(t, nodeTest, terminal)
		nodeTest.local(t, in, http.StatusForbidden)
		data, readErr := os.ReadFile(marker)
		if readErr != nil || string(data) != "done" {
			t.Fatal("command effect missing or repeated")
		}
	}
}

func testForeignMember(t *testing.T, nodeTest *custodyTest, pid int) {
	t.Helper()
	foreign := exec.CommandContext(t.Context(), "cat")
	foreign.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pid}
	input, err := foreign.StdinPipe()
	remoteOK(t, err)
	remoteOK(t, foreign.Start())
	defer func() { input.Close(); remoteOK(t, foreign.Wait()) }()
	nodeTest.refuse(t, nodeTest.command(h.ClientStop))
	if nodeTest.must(t, h.ClientInspect).Record.State != h.ClientLive {
		t.Fatal("stopped ambiguous group")
	}
}

func testCustodyStop(t *testing.T, nodeTest *custodyTest) {
	t.Helper()
	other := exec.CommandContext(t.Context(), "cat")
	input, err := other.StdinPipe()
	remoteOK(t, err)
	remoteOK(t, other.Start())
	defer func() { input.Close(); remoteOK(t, other.Wait()) }()
	command := nodeTest.command(h.ClientStop)
	command.Attempt.Use.Attempt.AttemptID = "wrong"
	nodeTest.refuse(t, command)
	if nodeTest.must(t, h.ClientInspect).Record.State != h.ClientLive {
		t.Fatal("wrong attempt stopped")
	}
	if nodeTest.must(t, h.ClientStop).Record.State != h.ClientStopped {
		t.Fatal("stop not confirmed")
	}
	remoteOK(t, other.Process.Signal(syscall.Signal(0)))
}

func testCustodyRestart(t *testing.T, nodeTest *custodyTest, result h.ClientRecord) {
	t.Helper()
	if nodeTest.must(t, h.ClientRedeem).Record.EventID != result.EventID {
		t.Fatal("event changed")
	}
	nodeTest.configure(t)
	nodeTest.refuse(t, nodeTest.command(h.ClientRedeem))
	again := nodeTest.must(t, h.ClientInspect).Record
	if again.EventID != result.EventID || again.Child != result.Child || !again.Attempt.Matches(result.Attempt) ||
		again.ExitCode != 37 {
		t.Fatal("lost custody after restart")
	}
	command := nodeTest.command(h.ClientAcknowledge)
	command.EventID = "other"
	nodeTest.refuse(t, command)
	command.EventID = result.EventID
	_, err := nodeTest.observer.Dispatch(t.Context(), command)
	remoteOK(t, err)
	nodeTest.configure(t)
	nodeTest.refuse(t, nodeTest.command(h.ClientRedeem))
	store := clientCustody{dir: filepath.Join(nodeTest.home, "client-custody")}
	_, err = store.transaction("grant", func(entry *clientEntry) error {
		if !entry.Acknowledged || !entry.Redeemed || entry.Record.EventID != result.EventID {
			return fleet.ErrStaleRuling
		}
		return nil
	})
	remoteOK(t, err)
}

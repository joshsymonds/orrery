package peer_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/peer"
	"github.com/joshsymonds/orrery/internal/engine/proc"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// The test binary also runs as the processes of the fixture, named by its first argument.
const (
	holderMode     = "holder"     // the orrery holder that holder.Launch starts
	controllerMode = "controller" // serves Authorize on a socket until its stdin closes
	providerMode   = "provider"   // calls the socket once for each call on its stdin
	launcherMode   = "launcher"   // starts a provider and exits, leaving it an orphan
)

// Where a provider makes a call from.
const (
	itself     = "itself"
	subprocess = "subprocess"
	orphan     = "orphan"
	daemon     = "daemon" // an orphan in a process group of its own
)

// call asks a provider to call the socket, claiming a session.
type call struct {
	From  string `json:"from"`
	Claim string `json:"claim"`
}

// answer is what the socket answered: status 200 when Authorize permits the call, else 403 and its error.
type answer struct {
	Status int    `json:"status"`
	Text   string `json:"text"`
}

func TestMain(m *testing.M) {
	run := map[string]func([]string) error{
		holderMode: runHolder, controllerMode: runController, providerMode: runProvider, launcherMode: runLauncher,
	}
	if len(os.Args) > 1 && run[os.Args[1]] != nil {
		if err := run[os.Args[1]](os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// Under -race each process of the fixture would sleep for a second before it exits.
	os.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	os.Exit(m.Run())
}

// runHolder holds a child as cmd/orrery does: --session NAME --state-dir DIR -- PATH ARGS.
func runHolder(args []string) error {
	split := slices.Index(args, "--")
	dir, err := holder.SessionDir(filepath.Join(args[3], "holders"), args[1])
	if err != nil {
		return err
	}
	_, err = holder.Run(context.Background(), holder.Config{
		Dir: dir, Session: args[1],
		Child: holder.ChildConfig{Path: args[split+1], Args: args[split+2:]},
	})
	return err
}

func runController(args []string) error {
	ln, err := net.Listen("unix", args[0])
	if err != nil {
		return err
	}
	srv := authServer(args[1])
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	fmt.Fprintln(os.Stdout, "ready")
	if _, err = io.Copy(io.Discard, os.Stdin); err != nil {
		return err
	}
	if closeErr := srv.Close(); closeErr != nil {
		return closeErr
	}
	if err = <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runProvider(args []string) error {
	calls, answers := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var c call
		if err := calls.Decode(&c); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		from := map[string]func(string, string) (answer, error){
			itself: ask, subprocess: askFromSubprocess, orphan: askFromOrphan, daemon: askFromDaemon,
		}[c.From]
		got, err := from(args[0], c.Claim)
		if err != nil {
			got = answer{Text: err.Error()}
		}
		if encodeErr := answers.Encode(got); encodeErr != nil {
			return encodeErr
		}
	}
}

// runLauncher starts a provider on its own stdin and stdout and leaves it running, in a session of its own as a daemon.
func runLauncher(args []string) error {
	cmd := exec.Command(os.Args[0], providerMode, args[0])
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: args[1] == daemon}
	return cmd.Start()
}

func authServer(stateDir string) *http.Server {
	return &http.Server{
		ConnContext: peer.ConnContext,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := peer.Authorize(r.Context(), stateDir, r.Header.Get(protocol.HeaderSession)); err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
			}
		}),
	}
}

// ask calls the socket from this process.
func ask(sock, claim string) (answer, error) {
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", sock)
		},
	}}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://controller/", nil)
	if err != nil {
		return answer{}, err
	}
	if claim != "" {
		req.Header.Set(protocol.HeaderSession, claim)
	}
	res, err := client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return answer{Status: res.StatusCode, Text: strings.TrimSpace(string(body))}, err
}

func askFromSubprocess(sock, claim string) (answer, error) {
	in, err := json.Marshal(call{From: itself, Claim: claim})
	if err != nil {
		return answer{}, err
	}
	cmd := exec.Command(os.Args[0], providerMode, sock)
	cmd.Stdin, cmd.Stderr = strings.NewReader(string(in)), os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return answer{}, err
	}
	var got answer
	err = json.Unmarshal(out, &got)
	return got, err
}

func askFromOrphan(sock, claim string) (answer, error) { return askDetached(sock, claim, orphan) }

func askFromDaemon(sock, claim string) (answer, error) { return askDetached(sock, claim, daemon) }

// askDetached calls from a process whose parent has been reaped before it is told to call.
func askDetached(sock, claim, as string) (answer, error) {
	in, tell, err := os.Pipe()
	if err != nil {
		return answer{}, err
	}
	hear, out, err := os.Pipe()
	if err != nil {
		return answer{}, err
	}
	defer hear.Close()
	cmd := exec.Command(os.Args[0], launcherMode, sock, as)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, os.Stderr
	err = errors.Join(cmd.Run(), in.Close(), out.Close())
	if err != nil {
		return answer{}, errors.Join(err, tell.Close())
	}
	err = errors.Join(json.NewEncoder(tell).Encode(call{From: itself, Claim: claim}), tell.Close())
	if err != nil {
		return answer{}, err
	}
	var got answer
	err = json.NewDecoder(hear).Decode(&got)
	return got, err
}

// startController serves stateDir from a process of its own, so this test is an owner's process beside it.
func startController(t *testing.T, stateDir string) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "s")
	cmd := exec.CommandContext(t.Context(), os.Args[0], controllerMode, sock, stateDir)
	cmd.Stderr = os.Stderr
	stop, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stop.Close()
		if waitErr := cmd.Wait(); waitErr != nil && t.Context().Err() == nil {
			t.Errorf("controller: %v", waitErr)
		}
	})
	if line, readErr := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		t.Fatalf("controller said %q (%v)", line, readErr)
	}
	return sock
}

// provider is a live process under a real holder.
type provider struct {
	in  *json.Encoder
	out *json.Decoder
}

func startProvider(t *testing.T, stateDir, session, sock string) provider {
	t.Helper()
	return startScoped(t, stateDir, session, sock, "")
}

// startScoped is startProvider with its holder in a scope of systemdRun's, or in none when that is empty.
func startScoped(t *testing.T, stateDir, session, sock, systemdRun string) provider {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := holder.Launch(t.Context(), holder.LaunchConfig{
		Orrery: self, Scope: systemdRun, StateDir: stateDir, Session: session,
		Child: proc.Config{Path: self, Args: []string{providerMode, sock}, Dir: t.TempDir()},
	})
	if err != nil {
		t.Fatalf("launch %s: %v", session, err)
	}
	t.Cleanup(func() {
		if stopErr := p.Stop(); stopErr != nil {
			t.Errorf("stop %s: %v", session, stopErr)
		}
	})
	return provider{in: json.NewEncoder(p.Stdin()), out: json.NewDecoder(p.Stdout())}
}

func (p provider) ask(t *testing.T, from, claim string) answer {
	t.Helper()
	if err := p.in.Encode(call{From: from, Claim: claim}); err != nil {
		t.Fatal(err)
	}
	var got answer
	if err := p.out.Decode(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

func want(t *testing.T, got answer, status int) {
	t.Helper()
	if got.Status != status {
		t.Errorf("got %d %q, want %d", got.Status, got.Text, status)
	}
}

func askOwner(t *testing.T, sock, claim string) answer {
	t.Helper()
	got, err := ask(sock, claim)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestHeldRole(t *testing.T) {
	dir := t.TempDir()
	sock := startController(t, dir)
	role := startProvider(t, dir, "role", sock)
	startProvider(t, dir, "other", sock)
	for _, tc := range []struct {
		name, from, claim string
		status            int
	}{
		{"own session", itself, "role", http.StatusOK},
		{"own session from a tool", subprocess, "role", http.StatusOK},
		{"another live session", itself, "other", http.StatusForbidden},
		{"another live session from a tool", subprocess, "other", http.StatusForbidden},
		{"unknown session", itself, "absent", http.StatusForbidden},
		{"path as session", itself, "../holders/role", http.StatusForbidden},
		{"omitted session", itself, "", http.StatusForbidden},
		{"omitted session from a tool", subprocess, "", http.StatusForbidden},
		{"omitted session from an orphan", orphan, "", http.StatusForbidden},
		{"omitted session from a daemon", daemon, "", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := role.ask(t, tc.from, tc.claim)
			want(t, got, tc.status)
			if strings.Contains(got.Text, dir) {
				t.Errorf("refusal discloses the state directory: %s", got.Text)
			}
		})
	}
}

func TestOwner(t *testing.T) {
	dir := t.TempDir()
	sock := startController(t, dir)
	want(t, askOwner(t, sock, ""), http.StatusOK)
	startProvider(t, dir, "role", sock)
	want(t, askOwner(t, sock, ""), http.StatusOK)
	want(t, askOwner(t, sock, "role"), http.StatusForbidden)
}

// An orrery session's processes inherit the marker that names it. It is evidence against an owner wherever the process
// has gone since, unless the controller itself runs in that session, as one under test can.
func TestInheritedMarker(t *testing.T) {
	t.Setenv(protocol.EnvSession, "outer")
	sock := startController(t, t.TempDir())
	for _, tc := range []struct {
		name, session string
		status        int
	}{
		{"unmarked", "", http.StatusOK},
		{"session of the controller itself", "outer", http.StatusOK},
		{"another session", "ended", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(protocol.EnvSession, tc.session)
			got, err := askFromSubprocess(sock, "")
			if err != nil {
				t.Fatal(err)
			}
			want(t, got, tc.status)
		})
	}
}

func TestControllerCommand(t *testing.T) {
	dir, sock := t.TempDir(), filepath.Join(t.TempDir(), "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := authServer(dir)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	t.Cleanup(func() {
		srv.Close()
		<-served
	})
	got, err := askFromSubprocess(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	want(t, got, http.StatusForbidden)
	want(t, askOwner(t, sock, ""), http.StatusForbidden)
}

// record writes a session record that names this process as the child, started at start.
func record(t *testing.T, stateDir, session, start string) {
	t.Helper()
	dir := filepath.Join(stateDir, "holders", session)
	if err := holder.PrepareDir(dir); err != nil {
		t.Fatal(err)
	}
	pids := holder.Pids{Holder: os.Getppid(), HolderStart: "1", Child: os.Getpid(), ChildStart: start}
	if err := holder.WritePids(filepath.Join(dir, holder.PidsName), pids); err != nil {
		t.Fatal(err)
	}
}

func ownStart(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(os.Getpid()) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(raw[bytes.LastIndexByte(raw, ')')+1:]))[19]
}

// A pid is only the recorded process while its start matches: the kernel gives the pid of an ended child to others.
func TestReusedPid(t *testing.T) {
	for _, tc := range []struct {
		name, start    string
		claimed, owner int
	}{
		{"same process", ownStart(t), http.StatusOK, http.StatusForbidden},
		{"reused pid", "2", http.StatusForbidden, http.StatusOK},
		{"unknown start", "", http.StatusForbidden, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sock := startController(t, dir)
			record(t, dir, "role", tc.start)
			want(t, askOwner(t, sock, "role"), tc.claimed)
			want(t, askOwner(t, sock, ""), tc.owner)
		})
	}
}

// An unreadable record can hide a live session, and an ended session's cannot.
func TestUnreadableRecord(t *testing.T) {
	stateDir := t.TempDir()
	sock := startController(t, stateDir)
	dir := filepath.Join(stateDir, "holders", "role")
	if err := holder.PrepareDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, holder.PidsName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	want(t, askOwner(t, sock, ""), http.StatusOK)
	lock, err := holder.Lock(filepath.Join(dir, holder.LockName))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	got := askOwner(t, sock, "")
	want(t, got, http.StatusForbidden)
	if strings.Contains(got.Text, stateDir) {
		t.Errorf("refusal discloses the state directory: %s", got.Text)
	}
}

func TestNoLocalPeer(t *testing.T) {
	if err := peer.Authorize(t.Context(), t.TempDir(), ""); err == nil {
		t.Error("permitted a call with no recorded connection")
	}
	srv := httptest.NewUnstartedServer(authServer(t.TempDir()).Handler)
	srv.Config.ConnContext = peer.ConnContext
	srv.Start()
	defer srv.Close()
	res, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("a TCP connection got %d", res.StatusCode)
	}
}

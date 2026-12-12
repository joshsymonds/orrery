package main

import (
	"context"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1/enginev1connect"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// classesWiringHost is the controller of the classes wiring tests, the one name of their hosts file.
const classesWiringHost = "ultraviolet"

// classesWiringHosts is the hosts file of the classes wiring tests: the controller alone, so no host needs a fleet
// secret.
const classesWiringHosts = `name = "ultraviolet"
`

// classesWiringGates is a launched class of the controller, the class the good-file and fleet tests load.
const classesWiringGates = `[[classes]]
name = "gates"
address = "{name}.example.ts.net:7443"
reach = ["ultraviolet"]
launcher = "ultraviolet"
launch = ["launch-gate"]
retire = ["retire-gate"]
list = ["list-gates"]
limit = 900
most = 2
`

// startClassesWiring starts orreryd's sessions over a fresh store, under a config that holds the hosts file of
// classesWiringHosts, and the classes file classesTOML when it is not empty. The stored fleet hosts are put in the
// store before the start. It returns the started host and a Pools client on its session socket, which is the Pools
// service orreryd serves. The host stops when the test ends.
func startClassesWiring(
	t *testing.T, classesTOML string, stored ...store.FleetHost,
) (*sessionHost, enginev1connect.PoolsClient) {
	t.Helper()
	env := map[string]string{
		"XDG_STATE_HOME":  t.TempDir(),
		"XDG_CONFIG_HOME": t.TempDir(),
	}
	getenv := func(key string) string { return env[key] }
	writeRoutingFile(t, filepath.Join(env["XDG_CONFIG_HOME"], "orrery", "hosts.toml"), classesWiringHosts)
	if classesTOML != "" {
		writeRoutingFile(t, filepath.Join(env["XDG_CONFIG_HOME"], "orrery", "classes.toml"), classesTOML)
	}
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	st := openPaneStore(t, path)
	for _, host := range stored {
		if host.State == store.FleetHostLaunching {
			holdClassLaunch(t, filepath.Dir(path), host.Name)
		}
		if err := st.PutFleetHost(t.Context(), host); err != nil {
			t.Fatalf("PutFleetHost of %s: %v", host.Name, err)
		}
	}
	opts := options{socket: filepath.Join(t.TempDir(), "orreryd.sock")}
	opts.fleet = controllerNodeFleet(t, st, classesWiringHost, opts, getenv)
	host, err := startSessions(t.Context(), opts, classesWiringHost, st, nil, slog.New(slog.DiscardHandler), getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	t.Cleanup(func() {
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	pools := enginev1connect.NewPoolsClient(
		cronWiringHTTP(t, protocol.SessionSocketPath(opts.socket)), "http://pools.invalid")
	return host, pools
}

// classesWiringStatus returns the pools status orreryd answers on the session socket. A failed call is a test
// failure, so the caller sees the status only while orreryd serves it.
func classesWiringStatus(t *testing.T, pools enginev1connect.PoolsClient) *v1.PoolsStatusResponse {
	t.Helper()
	resp, err := pools.Status(t.Context(), connect.NewRequest(&v1.PoolsStatusRequest{}))
	if err != nil {
		t.Fatalf("pools status: %v", err)
	}
	return resp.Msg
}

// TestClassesBadFileServesWithReasonInPoolsStatus checks that a classes file which does not load leaves orreryd
// serving: the pools status answers with no class and with the reason, which names the key, the host or the launcher
// that the file gets wrong. Each case is a file that one check refuses.
func TestClassesBadFileServesWithReasonInPoolsStatus(t *testing.T) {
	t.Parallel()
	const gatesAddress = `address = "{name}.example.ts.net:7443"`
	cases := []struct {
		name    string
		classes string
		reason  string
	}{
		{
			name: "unknown key",
			classes: `[[classes]]
name = "gates"
` + gatesAddress + `
reach = ["ultraviolet"]
launcher = "ultraviolet"
launch = ["launch-gate"]
retire = ["retire-gate"]
list = ["list-gates"]
limit = 900
most = 2
bogus = 1
`,
			reason: `key bogus: unknown key`,
		},
		{
			name: "unknown host",
			classes: `[[classes]]
name = "workers"
` + gatesAddress + `
reach = ["ultraviolet"]
hosts = ["gnomon"]
`,
			reason: `unknown host "gnomon"`,
		},
		{
			name: "unknown launcher",
			classes: `[[classes]]
name = "gates"
` + gatesAddress + `
reach = ["ultraviolet"]
launcher = "nowhere"
launch = ["launch-gate"]
retire = ["retire-gate"]
list = ["list-gates"]
limit = 900
most = 2
`,
			reason: `unknown launcher "nowhere"`,
		},
		{
			name: "most below one",
			classes: `[[classes]]
name = "gates"
` + gatesAddress + `
reach = ["ultraviolet"]
launcher = "ultraviolet"
launch = ["launch-gate"]
retire = ["retire-gate"]
list = ["list-gates"]
limit = 900
most = 0
`,
			reason: `key most: 0 is below 1`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, pools := startClassesWiring(t, c.classes)
			status := classesWiringStatus(t, pools)
			if len(status.GetClasses()) != 0 {
				t.Fatalf("pools status classes = %v, want none for a file that does not load", status.GetClasses())
			}
			if !strings.Contains(status.GetClassesError(), "classes file") ||
				!strings.Contains(status.GetClassesError(), c.reason) {
				t.Fatalf("pools status classes error = %q, want the file and %q", status.GetClassesError(), c.reason)
			}
		})
	}
}

// TestClassesGoodFileReachesBroker checks that a classes file which loads reaches the broker, and that the pools status
// shows its class in full, with no reason.
func TestClassesGoodFileReachesBroker(t *testing.T) {
	t.Parallel()
	host, pools := startClassesWiring(t, classesWiringGates)
	status := classesWiringStatus(t, pools)
	if status.GetClassesError() != "" {
		t.Fatalf("pools status classes error = %q, want none for a file that loaded", status.GetClassesError())
	}
	want := &v1.PoolClass{
		Name: "gates", Address: "{name}.example.ts.net:7443", Reach: []string{"ultraviolet"},
		Launcher: "ultraviolet", Launch: []string{"launch-gate"}, Retire: []string{"retire-gate"},
		List: []string{"list-gates"}, LimitSeconds: 900, Most: 2,
	}
	if got := status.GetClasses(); len(got) != 1 || !proto.Equal(got[0], want) {
		t.Fatalf("pools status classes = %v, want [%v]", got, want)
	}
	if got := host.broker.Status().Classes; len(got) != 1 || got[0].Name != "gates" || got[0].Most != 2 {
		t.Fatalf("broker classes = %+v, want the gates class", got)
	}
}

// TestClassesMissingFileServesWithNoReason checks that orreryd with no classes file serves its pools status with no
// class and no reason, since a missing file names no class.
func TestClassesMissingFileServesWithNoReason(t *testing.T) {
	t.Parallel()
	_, pools := startClassesWiring(t, "")
	status := classesWiringStatus(t, pools)
	if len(status.GetClasses()) != 0 || status.GetClassesError() != "" {
		t.Fatalf("pools status classes = %v, error %q; want none and no error for a missing file",
			status.GetClasses(), status.GetClassesError())
	}
}

// TestFleetHostsGivenToBrokerAtStart checks that a store holding fleet hosts gives its instances to the broker at the
// start: each instance is a machine of the board with its class and its stored size, and the launched class counts the
// live and launching instances of its class against its most.
func TestFleetHostsGivenToBrokerAtStart(t *testing.T) {
	t.Parallel()
	listed := time.UnixMilli(1700000003000)
	host, _ := startClassesWiring(t, classesWiringGates,
		store.FleetHost{
			Name: "gates-1", Class: "gates", State: store.FleetHostLive, CPUs: 8, MemBytes: 16 << 30, Listed: listed,
		},
		store.FleetHost{Name: "gates-2", Class: "gates", State: store.FleetHostLaunching, Listed: listed},
	)
	board := host.broker.FleetBoard()
	var machine *grants.FleetBoardMachine
	for i := range board.Machines {
		if board.Machines[i].Name == "gates-1" {
			machine = &board.Machines[i]
		}
	}
	if machine == nil {
		t.Fatalf("board machines = %+v, want gates-1 among them", board.Machines)
	}
	if machine.Class != "gates" || machine.CPUs != 8 || machine.MemBytes != 16<<30 {
		t.Fatalf("board machine gates-1 = %+v, want class gates with 8 CPUs and 16 GiB", *machine)
	}
	want := grants.FleetBoardClass{Name: "gates", Live: 1, Launching: 1, Most: 2}
	if len(board.Classes) != 1 || board.Classes[0] != want {
		t.Fatalf("board classes = %+v, want [%+v]", board.Classes, want)
	}
}

// holdClassLaunch leaves a real gate for the controller node to reattach. A launching row without a
// holder is correctly marked gone as soon as the asynchronous follow answers.
func holdClassLaunch(t *testing.T, state, name string) {
	t.Helper()
	root := filepath.Join(state, "fleet-launches")
	fifo := filepath.Join(t.TempDir(), "release")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	local := hostexec.NewLocal()
	dir, err := local.SessionDir(filepath.Join(root, "holders"), name)
	if err != nil {
		t.Fatal(err)
	}
	held, err := local.Launch(
		t.Context(),
		hostexec.Launch{
			Session:  name,
			StateDir: root,
			Path:     shell,
			Args:     []string{"-c", `read -r signal < "$1"`, "launch", fifo},
			Limit:    time.Minute,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if clearErr := local.Clear(context.Background(), dir); clearErr != nil {
			t.Errorf("clear launch: %v", clearErr)
		}
	})
	if err := held.Detach(); err != nil {
		t.Fatal(err)
	}
}

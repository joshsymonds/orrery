package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleethost"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type recordingProbe struct {
	fleethost.Keeper
	peer    fleet.Authority
	out     string
	calls   []hostexec.CommandCall
	fail    error
	revoked bool
	onRead  func()
}

func (c *recordingProbe) Peer() (fleet.Authority, bool) { return c.peer, !c.revoked }

func (c *recordingProbe) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	c.calls = append(c.calls, call)
	if c.onRead != nil {
		c.onRead()
	}
	return []byte(c.out), c.fail
}

func (c *recordingProbe) CallHost(ctx context.Context, name string, work *fleetv1.Work) (*fleetv1.Result, error) {
	spec := work.GetCommand().GetCommand()
	if name != c.peer.Name || spec == nil {
		return nil, errors.New("not a node command for this peer")
	}
	out, err := c.Command(ctx, hostexec.CommandCall{Dir: spec.Dir, Argv: spec.Argv})
	if err != nil {
		return nil, err
	}
	return &fleetv1.Result{
		Ok:     true,
		Answer: &fleetv1.Result_Command{Command: &fleetv1.CommandAnswer{Started: true, Stdout: out}},
	}, nil
}

func (c *recordingProbe) check(t *testing.T, dir string, modes ...string) {
	t.Helper()
	if len(c.calls) != len(modes) {
		t.Fatalf("%s: got %d calls want %v", c.peer.Name, len(c.calls), modes)
	}
	prefix := []string{
		"/usr/bin/env",
		"-i",
		"PATH=/run/current-system/sw/bin:/usr/bin:/bin",
		"HOME=/nonexistent",
		"LC_ALL=C",
		"MESA_SHADER_CACHE_DISABLE=true",
		"__GL_SHADER_DISK_CACHE=0",
		"VK_LOADER_LAYERS_DISABLE=~implicit~",
		"python3",
		"-I",
		"-S",
		"-B",
		"-c",
	}
	for i, call := range c.calls {
		if call.Dir != dir || len(call.Argv) != len(prefix)+2 || !slices.Equal(call.Argv[:len(prefix)], prefix) ||
			call.Argv[len(prefix)+1] != modes[i] {
			t.Fatalf("unexpected argv/cwd: %+v", call)
		}
		// Pin the reviewed engine script as well as the wrapper. No extra
		// shell, project paths, command fragments or environment may enter.
		script := call.Argv[len(prefix)]
		if fmt.Sprintf(
			"%x",
			sha256.Sum256([]byte(script)),
		) != "45bfd0f344e6596ee84a5115c0b6a559cecf929a17946de6037449013203b9da" {
			t.Fatal("unexpected remote program")
		}
	}
}

func TestFleetR3_RemoteSource(t *testing.T) {
	t.Parallel()
	observed := time.Unix(1800000000, 31)
	now := observed.Add(4 * time.Second)
	policy := fleetinventory.ProbePolicy{Now: func() time.Time { return now }, MaxAge: 30 * time.Second}
	pc := fleet.Authority{Name: "forwarder", OriginPC: true, Mapping: "route-7", BootID: "boot-pc",
		Machine: &fleetv1.FleetMachine{MachineId: "pc", Incarnation: "install-1"}}
	worker := fleet.Authority{Name: "box", Worker: true, Mapping: "route-8", BootID: "boot-box",
		Machine: &fleetv1.FleetMachine{MachineId: "destination", Incarnation: "instance-123"}}
	payload := func(binding fleet.Authority, count int) string {
		return fmt.Sprintf(
			`{"machine":%q,"boot":%q,"sample":"read-%d","observed":%d,"arch":"x86_64","affinity":1,"levels":[],
			"files":{"/proc/stat":"cpu %d\ncpu0 %d\n","/proc/meminfo":"MemTotal: 8192 kB\n","/proc/pressure/io":null,"/proc/net/dev":"eth0: 123"}}`,
			binding.Machine.MachineId,
			binding.BootID,
			count,
			observed.UnixNano(),
			count,
			count,
		)
	}
	node := &recordingProbe{peer: pc, out: payload(pc, 11)}
	ssh := &recordingProbe{peer: worker, out: payload(worker, 77)}
	host := fleethost.New(fleethost.Config{Name: pc.Name, Keeper: node})
	route := fleet.Route{Name: "existing", Class: "fixed"}
	reach := fleet.Reach{Route: route, Origin: pc.Machine, Destination: worker.Machine}
	inv := fleet.Inventory{Hosts: []fleet.Authority{pc, worker}, Routes: []fleet.Reach{reach},
		Classes: []fleet.Class{{Name: route.Class, Hosts: []string{worker.Name}, Reach: []string{pc.Name}}}}
	probe := FleetProbe{
		Candidate: fleet.Candidate{
			Origin:      pc.Machine,
			Destination: worker.Machine,
			Route:       route,
			Profile: fleet.Profile{
				Routes:   []fleet.Route{route},
				Locality: fleet.LocalityPortable,
				Tree:     "/project/secret",
				Argv:     []string{"./malicious", "$(touch marker)"},
			},
		},
		Current: func(context.Context) (fleet.Inventory, error) { return inv, nil },
		Now:     policy.Now,
		Origin: FleetNodeObserver(
			policy,
			host,
			"/var/lib/orrery",
			func(*fleethost.Host) (fleet.Authority, bool) { return node.Peer() },
		),
		Destination: policy.SSH(ssh),
	}
	live, err := probe.Live(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	facts := live.Inventory.Facts
	if facts.Origin.Host != pc.Name || len(facts.Machines) != 1 ||
		facts.Machines[0].Machine.GetMachineId() != "destination" ||
		!facts.Machines[0].Freshness.ObservedAt.Equal(observed) ||
		!facts.AsOf.Equal(now) {
		t.Fatalf("wrong live R1 facts: %+v", facts)
	}
	var source fleet.SampleSource = probe
	sample, err := source.ReadSample(t.Context(), worker)
	if err != nil {
		t.Fatal(err)
	}
	if sample.Source != "ssh" || sample.BootID != worker.BootID || sample.SampleID != "read-77" ||
		sample.Machine.GetIncarnation() != "instance-123" || sample.Machine.GetMachineId() != "destination" {
		t.Fatalf("wrong destination identity: %+v", sample)
	}
	if !sample.Observed.Equal(observed) || !sample.Received.Equal(now) {
		t.Fatalf("wrong sample times: %v -> %v", sample.Observed, sample.Received)
	}
	if string(sample.Files["/proc/stat"]) != "cpu 77\ncpu0 77\n" ||
		string(sample.Files["/proc/net/dev"]) != "eth0: 123" ||
		sample.Missing["/proc/pressure/io"] == "" {
		t.Fatalf("destination sample: %+v %v", sample, err)
	}
	t.Logf(
		"remote source=%s identity=%s incarnation=%s boot=%s sample=%s observed=%v received=%v age=%s; IO PSI %s",
		sample.Source,
		sample.Machine.MachineId,
		sample.Machine.Incarnation,
		sample.BootID,
		sample.SampleID,
		sample.Observed,
		sample.Received,
		sample.Received.Sub(sample.Observed),
		sample.Missing["/proc/pressure/io"],
	)
	ssh.out = payload(worker, 88)
	execution, err := probe.ReadSample(t.Context(), worker)
	if err != nil || execution.SampleID != "read-88" || string(execution.Files["/proc/stat"]) != "cpu 88\ncpu0 88\n" {
		t.Fatalf("execution reused a sample or measured the forwarder: %+v %v", execution, err)
	}
	node.check(t, "/var/lib/orrery", "inventory")
	ssh.check(t, "/", "inventory", "counters", "counters")
	t.Log("exact node and SSH requests, private state and / cwd, clean environment, isolated Python, no project code")
	refuse := func(want string, calls int) {
		t.Helper()
		before := len(ssh.calls)
		raw, readErr := probe.ReadSample(t.Context(), worker)
		if readErr == nil || !strings.Contains(readErr.Error(), want) || strings.Contains(readErr.Error(), "SECRET") ||
			raw.Machine != nil ||
			len(ssh.calls) != before+calls ||
			len(node.calls) != 1 {
			t.Fatalf(
				"want %s, got %v %+v; destination calls=%d node=%d",
				want,
				readErr,
				raw,
				len(ssh.calls)-before,
				len(node.calls),
			)
		}
		t.Logf("refused: %v; destination calls=%d, no local or forwarder fallback", readErr, calls)
	}
	inv.Routes = nil
	refuse("unreachable", 0)
	if _, err = probe.Live(t.Context()); err == nil || len(node.calls) != 1 || len(ssh.calls) != 3 {
		t.Fatal("live inventory contacted a denied route")
	}
	inv.Routes = []fleet.Reach{reach}
	inv.Hosts[1].Controller = true
	refuse("not an authorized worker", 0)
	inv.Hosts[1] = worker
	ssh.peer.Mapping = "rebound"
	refuse("stale mapping", 0)
	ssh.peer = worker
	ssh.revoked = true
	refuse("unknown peer identity", 0)
	ssh.revoked = false
	probe.Destination = policy.SSH(nil)
	refuse("no authorized ssh channel", 0)
	probe.Destination = policy.SSH(ssh)
	ssh.fail = errors.New("SECRET connection details")
	refuse("destination read failed", 1)
	ssh.fail = nil
	now = observed.Add(policy.MaxAge)
	refuse("stale destination", 1)
	now = observed
	ssh.out = payload(pc, 11)
	refuse("machine or boot changed", 1)
	ssh.out = payload(worker, 99)
	ssh.onRead = func() { inv.Hosts[1].Mapping = "replaced" }
	refuse("stale mapping", 1)
	inv.Hosts[1] = worker
	ssh.onRead = func() { pc.Machine.Incarnation = "install-2" }
	refuse("stale mapping", 1)
	ssh.onRead = func() { worker.Machine.Incarnation = "instance-456" }
	refuse("unknown peer identity", 1)
	ssh.onRead = func() { ssh.revoked = true }
	refuse("unknown peer identity", 1)
}

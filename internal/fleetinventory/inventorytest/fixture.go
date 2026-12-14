// Package inventorytest provides an invented service home and authorized
// endpoints for exercising the same installation through each adapter.
package inventorytest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const (
	address      = "{name}.invalid"
	toolName     = "nix"
	digestSize   = 64
	commitSize   = 40
	fixtureEpoch = 1800000000
)

// Channel tracks owner contacts separately from observation commands.
type Channel struct {
	Binding       fleet.Authority
	Status        fleet.OwnerStatus
	Revoked       bool
	Owners, Reads int
	Observed      time.Time
	Tool          string
	OnRead        func()
}

// Peer exposes the independent connection identity.
func (c *Channel) Peer() (fleet.Authority, bool) { return c.Binding, !c.Revoked }

// Owner reads the current helper and owner status.
func (c *Channel) Owner(context.Context) (fleet.OwnerStatus, error) {
	c.Owners++
	return c.Status, nil
}

// Command serves only the read-only inventory and counter modes.
func (c *Channel) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	c.Reads++
	if c.OnRead != nil {
		c.OnRead()
	}
	mode := call.Argv[len(call.Argv)-1]
	if call.Dir != "/" || mode != "inventory" && mode != "counters" {
		return nil, errors.New("unexpected command")
	}
	return fmt.Appendf(
		nil,
		`{"machine":%q,"boot":%q,"sample":"%s-%d","observed":%d,"arch":"x86_64","affinity":1,"levels":[],"tools":{"nix":%q},"files":{"/proc/stat":"cpu 1\ncpu0 1\n","/proc/meminfo":"MemTotal: 8192 kB\nMemAvailable: 4096 kB\n"}}`,
		c.Binding.Machine.MachineId,
		c.Binding.BootID,
		c.Binding.Name,
		c.Reads,
		c.Observed.UnixNano(),
		c.Tool,
	), nil
}

// Home keeps service configuration and store separate from any checkout.
type Home struct {
	Config, State  string
	Files          map[string]string
	At             time.Time
	Origin, Worker *Channel
	Installed      fleetinventory.Installation
	Binding        fleet.Binding
	Store          *store.Store
}

// Lookup exposes only the selected request.
func (home *Home) Lookup(_ context.Context, id string) (fleetinventory.Installation, error) {
	if id != home.Installed.Request.RequestId {
		return fleetinventory.Installation{}, errors.New("no installation")
	}
	return home.Installed, nil
}

// Getenv resolves the invented service directories.
func (home *Home) Getenv(key string) string {
	switch key {
	case "XDG_CONFIG_HOME":
		return filepath.Dir(home.Config)
	case "XDG_STATE_HOME":
		return filepath.Dir(home.State)
	default:
		return ""
	}
}

// Now supplies the test clock.
func (home *Home) Now() time.Time { return home.At }

// New creates the service installation and two instrumented endpoints.
func New(t *testing.T) *Home {
	t.Helper()
	home := &Home{
		Config: filepath.Join(t.TempDir(), "orrery"),
		State:  filepath.Join(t.TempDir(), "orrery"),
		At:     time.Unix(fixtureEpoch, 0),
	}
	for _, dir := range []string{home.Config, home.State} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	home.Files = map[string]string{
		"hosts.toml": `name="control"
[[hosts]]
name="desk"
address="desk.invalid:7443"
[[hosts]]
name="lab"
address="lab.invalid:7443"`,
		"classes.toml": `[[classes]]
name="fixed"
address="{name}.invalid"
reach=["desk"]
hosts=["lab"]`,
		"pools.toml": `[pools.kit]
host="desk"
members=["part1","part2"]
cap=1
wake=["never-run"]
wake_limit=1
status=["never-run"]
status_limit=1
admit=["never-run"]
admit_limit=1`,
	}
	for name, text := range home.Files {
		if err := os.WriteFile(filepath.Join(home.Config, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db := filepath.Join(home.State, "orrery.db")
	storetest.Seed(t, db)
	st, err := store.Open(t.Context(), db, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := st.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	home.Store = st
	home.install()
	return home
}

func (home *Home) install() {
	pin := func(label string) *fleetv1.FleetComponent {
		return &fleetv1.FleetComponent{Version: label, Sha256: strings.Repeat("a", digestSize)}
	}
	installed := &home.Installed
	installed.Pins = fleet.ExecutionPins{
		Helper:       pin("helper"),
		Runner:       pin("runner"),
		Policy:       pin("policy"),
		Capabilities: pin("capabilities"),
	}
	chain := fleet.Toolchain{
		Entry:      "env",
		Lock:       "env.lock",
		LockSHA256: strings.Repeat("b", digestSize),
		Cache:      fleet.CacheAttempt,
	}
	installed.Catalog = fleet.Catalog{
		Platforms: []string{"linux-amd64"},
		Entries:   []string{chain.Entry},
		Tools:     []string{toolName},
	}
	installed.Outputs = fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny}
	home.Origin = home.channel("desk", true)
	home.Worker = home.channel("lab", false)
	for _, ch := range []*Channel{home.Origin, home.Worker} {
		installed.Endpoints = append(
			installed.Endpoints,
			fleetinventory.Endpoint{
				Host:    ch.Binding.Snapshot(),
				Address: ch.Binding.Name + ".invalid:7443",
				SSHHost: ch.Binding.Name + ".invalid",
				MaxAge:  time.Minute,
				Channel: ch,
				Helper:  installed.Pins.Helper,
				Tools:   []fleetinventory.ToolPin{{Name: toolName, SHA256: ch.Tool, Chain: chain}},
				Policy: fleettransport.Policy{
					Outputs:     installed.Outputs,
					AllowSource: func(context.Context, fleettransport.Material) error { return errors.New("observation only") },
					Tool: fleettransport.ToolConfig{
						Runner:        installed.Pins.Runner,
						Entry:         chain.Entry,
						LockSHA256:    chain.LockSHA256,
						ClosureSHA256: strings.Repeat("c", digestSize),
					},
				},
			},
		)
	}
	home.bindRequest(chain)
}

func (home *Home) bindRequest(chain fleet.Toolchain) {
	installed := &home.Installed
	route := fleet.Route{Name: "existing", Class: "fixed"}
	installed.Paths = []fleetinventory.Path{
		{
			Address: address,
			Reach: fleet.Reach{
				Origin:      home.Origin.Binding.Machine,
				Destination: home.Worker.Binding.Machine,
				Route:       route,
			},
		},
	}
	argv := []string{"run-test"}
	profile := fleet.Profile{
		Tree:         ".",
		Argv:         argv,
		Locality:     fleet.LocalityPortable,
		Routes:       []fleet.Route{route},
		Toolchain:    chain,
		Outputs:      installed.Outputs,
		Capabilities: fleet.Capabilities{Platform: "linux-amd64", Tools: []string{toolName}},
	}
	revision := &fleetv1.FleetRevision{Commit: strings.Repeat("a", commitSize)}
	installed.Resolution = fleet.Resolution{
		Code:        revision,
		Declaration: revision,
		Source:      fleetv1.FleetSource_FLEET_SOURCE_PROJECT,
		Manifest:    &fleet.Declaration{Version: fleet.Version, Profiles: map[string]fleet.Profile{"test": profile}},
		LockSHA256:  map[string]string{chain.Lock: chain.LockSHA256},
	}
	installed.Request = &fleetv1.FleetRequest{
		RequestId: "one",
		Origin:    home.Origin.Binding.Machine,
		Argv:      argv,
		Pins: &fleetv1.FleetPins{
			Profile:            "test",
			DeclarationVersion: fleet.Version,
			Source:             installed.Resolution.Source,
			CodeRevision:       revision,
			Declaration:        revision,
			ToolEntry:          chain.Entry,
			LockPath:           chain.Lock,
			LockSha256:         chain.LockSHA256,
			Runner:             installed.Pins.Runner,
			Capabilities:       installed.Pins.Capabilities,
			Policy:             installed.Pins.Policy,
		},
	}
	home.Binding = fleet.Binding{
		RequestID:    installed.Request.RequestId,
		Argv:         argv,
		Origin:       installed.Request.Origin,
		Runner:       installed.Pins.Runner,
		Capabilities: installed.Pins.Capabilities,
		Policy:       installed.Pins.Policy,
	}
}

func (home *Home) channel(name string, origin bool) *Channel {
	host := fleet.Authority{
		Name:     name,
		OriginPC: origin,
		Worker:   !origin,
		BootID:   "boot-" + name,
		Mapping:  "mapping-1",
		Machine:  &fleetv1.FleetMachine{MachineId: name, Incarnation: "installed"},
	}
	peer := fleet.Peer{
		Transport: protocol.FleetProtocolVersion,
		Features:  fleet.Active{}.Advertise(),
		Freshness: fleet.Freshness{Authenticated: true, ObservedAt: home.At, ValidUntil: home.At.Add(time.Minute)},
	}
	return &Channel{
		Binding: host,
		Status: fleet.OwnerStatus{
			WorkerProtocol: fleettransport.ProtocolVersion,
			Peer:           peer,
			Authority:      host.Snapshot(),
			Recovered:      true,
			Installed:      home.Installed.Pins,
		},
		Observed: home.At,
		Tool:     strings.Repeat("d", digestSize),
	}
}

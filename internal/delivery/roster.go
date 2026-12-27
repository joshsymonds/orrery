package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	"github.com/joshsymonds/orrery/internal/delivery/scheduling/transport"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

const (
	rosterRecord = "roster"
	mebibyte     = 1 << 20
	milliPerCPU  = 1000
	// transientRisk is the assumed chance, in parts per million, that a transient host is lost within an hour.
	transientRisk = 50_000
	contactLimit  = 30 * time.Second
)

// ledgerStorage keeps the shared fleet ledger separate from every Design.
type ledgerStorage struct{ db *store.Store }

func (l ledgerStorage) Load(ctx context.Context) (int64, []byte, error) {
	version, data, err := fleet.LoadCombined(ctx, l)
	if err != nil {
		return 0, nil, fmt.Errorf("load combined fleet ledger: %w", err)
	}
	return version, data, nil
}

func (l ledgerStorage) Save(ctx context.Context, version int64, data []byte) error {
	if err := fleet.SaveCombined(ctx, l, version, data); err != nil {
		return fmt.Errorf("save combined fleet ledger: %w", err)
	}
	return nil
}

func (l ledgerStorage) LoadFleetParts(
	ctx context.Context,
	active, history int64,
) (int64, int64, []byte, []byte, error) {
	version, hv, data, settled, err := l.db.FleetParts(ctx, active, history)
	if err != nil {
		return 0, 0, nil, nil, fmt.Errorf("load fleet ledger: %w", err)
	}
	return version, hv, data, settled, nil
}

func (l ledgerStorage) SaveFleetParts(ctx context.Context, version int64, active, history []byte) error {
	err := l.db.WriteFleetParts(ctx, version, active, history)
	if errors.Is(err, store.ErrSchedulingConflict) {
		return fmt.Errorf("%w: %w", fleet.ErrConflict, err)
	}
	if err != nil {
		return fmt.Errorf("save fleet ledger: %w", err)
	}
	return nil
}

// roster is what the owner enrolled and enabled. The ledger holds capacity, and this holds how to reach each host.
type roster struct {
	Hosts map[string]enrolled `json:"hosts"`
	// Reuse permits sharing across requests, for commands a project approved.
	Reuse bool `json:"reuse"`
	// Operations holds the fingerprint of each completed or pending owner operation.
	Operations map[string][]byte `json:"operations"`
	// Interrupts pins an unfinished owner operation to its original boot across crashes.
	Interrupts map[string]string `json:"interrupts,omitempty"`
	// Closures holds the verified dependency closure of each approved environment, by its inputs and platform.
	Closures map[string]string `json:"closures"`
	// Realized lists the closures that each host has built or fetched for a run. A host can drop one since, which only
	// makes the run there slower.
	Realized map[string][]string `json:"realized"`
}

type enrolled struct {
	Target transport.Target `json:"target"`
	Host   json.RawMessage  `json:"host"`
}

func (c *Controller) roster(ctx context.Context) (roster, int64, error) {
	r := roster{
		Hosts: map[string]enrolled{}, Operations: map[string][]byte{}, Closures: map[string]string{},
		Realized: map[string][]string{},
	}
	version, data, err := c.db.SchedulingRecord(ctx, rosterRecord)
	if err == nil && version > 0 {
		err = json.Unmarshal(data, &r)
	}
	if err != nil {
		return roster{}, 0, fmt.Errorf("read enrolled hosts: %w", err)
	}
	return r, version, nil
}

// changeRoster repeats change on the newest record until it is saved.
func (c *Controller) changeRoster(ctx context.Context, change func(*roster) error) error {
	for {
		r, version, err := c.roster(ctx)
		if err != nil {
			return err
		}
		if failure := change(&r); failure != nil {
			return failure
		}
		data, err := json.Marshal(r)
		if err != nil {
			return fmt.Errorf("encode enrolled hosts: %w", err)
		}
		err = c.db.SaveSchedulingRecord(ctx, rosterRecord, version+1, data)
		if !errors.Is(err, store.ErrSchedulingConflict) {
			return errors.Join(err)
		}
	}
}

// Fleet reads or changes the hosts this controller may place work on.
func (c *Controller) Fleet(
	ctx context.Context,
	r *connect.Request[v1.FleetRequest],
) (*connect.Response[v1.FleetResponse], error) {
	if err := c.authorize(ctx, ""); err != nil {
		return nil, err
	}
	if r.Header().Get(protocol.HeaderSession) != "" {
		return nil, denied("only the owner manages the fleet")
	}
	if r.Msg.Action != nil {
		if !validID(r.Msg.OperationId) {
			return nil, invalid("supply a stable operation identifier")
		}
		c.owning.Lock()
		err := c.changeFleet(ctx, r.Msg)
		c.owning.Unlock()
		if err != nil {
			return nil, err
		}
		c.wakeFleet()
		c.wakeDesign("")
	}
	out, err := c.fleetView(ctx)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}

// changeFleet carries out one owner operation once. Every effect can be repeated after a crash before its receipt.
func (c *Controller) changeFleet(ctx context.Context, m *v1.FleetRequest) error {
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode fleet operation: %w", err)
	}
	sum := sha256.Sum256(raw)
	r, _, err := c.roster(ctx)
	if err != nil {
		return err
	}
	if known, ok := r.Operations[m.OperationId]; ok {
		if !bytes.Equal(known, sum[:]) {
			return refuse(connect.CodeAlreadyExists,
				"operation identity reused with different input; choose another operation ID")
		}
		if _, pending := r.Interrupts[m.OperationId]; !pending {
			return nil
		}
	}
	// The ledger can commit even if the subsequent roster receipt fails.
	defer c.notifyScheduler()
	record := func(*roster) {}
	switch action := m.Action.(type) {
	case *v1.FleetRequest_Enroll:
		record, err = c.enroll(ctx, r, action.Enroll)
	case *v1.FleetRequest_Drain:
		err = c.drainHost(ctx, r, action.Drain, true)
	case *v1.FleetRequest_Resume:
		err = c.drainHost(ctx, r, action.Resume, false)
	case *v1.FleetRequest_Interrupt:
		err = c.interruptHost(ctx, action.Interrupt, m.OperationId, sum[:])
	case *v1.FleetRequest_Enable:
		if action.Enable.Placement != nil {
			err = c.ledger.SetPlacement(ctx, action.Enable.GetPlacement())
		}
		record = func(r *roster) {
			if action.Enable.Reuse != nil {
				r.Reuse = action.Enable.GetReuse()
			}
		}
	}
	if err != nil {
		return fleetRefusal(err)
	}
	return c.changeRoster(ctx, func(r *roster) error {
		record(r)
		delete(r.Interrupts, m.OperationId)
		r.Operations[m.OperationId] = sum[:]
		return nil
	})
}

func fleetRefusal(err error) error {
	switch {
	case errors.Is(err, fleet.ErrInvalid):
		return invalid(err.Error())
	case errors.Is(err, fleet.ErrUnknown), errors.Is(err, fleet.ErrStale), errors.Is(err, fleet.ErrBusy):
		return refuse(connect.CodeFailedPrecondition, err.Error()+"; read the fleet for its hosts")
	case errors.Is(err, transport.ErrTarget):
		return refuse(connect.CodeUnavailable, err.Error())
	}
	return err
}

// enroll identifies the host through its configured command node, and grants no project anything.
func (c *Controller) enroll(ctx context.Context, r roster, h *v1.FleetHost) (func(*roster), error) {
	if err := c.checkHost(h); err != nil {
		return nil, err
	}
	sample, err := c.sample(ctx, h.Name)
	if err != nil {
		return nil, refuse(connect.CodeUnavailable, "enroll "+h.Name+": "+err.Error())
	}
	target := transport.Target{Host: h.Name, Root: sample.Root, Boot: sample.Boot, Platform: sample.Platform}
	if target.Root == "" {
		return nil, refuse(connect.CodeUnavailable, "the command reached another host than "+h.Name)
	}
	if h.Expires > 0 {
		target.Expires = time.UnixMilli(h.Expires).UTC()
	}
	prior, known := r.Hosts[h.Name]
	rebuilt := known && prior.Target.Root != target.Root
	if rebuilt {
		// Work on the old root could never be found again.
		if failure := c.ledger.RemoveHost(ctx, h.Name); failure != nil {
			return nil, fmt.Errorf("replace %s: %w", h.Name, failure)
		}
	}
	host := ledgerHost(h, target)
	if h.StorageMib == 0 {
		// Without an explicit offer the disk may support setup, but no
		// user-requested storage. Samples reduce this as the disk fills.
		host.SetupOnly = true
		host.Capacity.Storage = sample.AvailableStorage
	}
	if failure := c.setHost(ctx, host); failure != nil {
		return nil, fmt.Errorf("enroll %s: %w", h.Name, failure)
	}
	own := proto.CloneOf(h)

	data, err := protojson.Marshal(own)
	if err != nil {
		return nil, fmt.Errorf("encode host: %w", err)
	}
	return func(r *roster) {
		r.Hosts[h.Name] = enrolled{Target: target, Host: data}
		if rebuilt {
			delete(r.Realized, h.Name)
		}
	}, nil
}

// setHost replaces what the owner said about a host, and keeps what was measured.
func (c *Controller) setHost(ctx context.Context, h fleet.Host) error {
	c.placing.hosts.Lock()
	defer c.placing.hosts.Unlock()
	st, err := c.hostStatus(ctx, h.ID)
	if err == nil && st != nil {
		h.BytesPerSecond, h.Projects, h.Trust = st.Host.BytesPerSecond, st.Host.Projects, st.Host.Trust
	}
	if err == nil {
		err = c.ledger.SetHost(ctx, h)
	}
	return err //nolint:wrapcheck // the caller names the host
}

// amendHost changes one thing about an enrolled host, whatever else has changed since the caller looked.
func (c *Controller) amendHost(ctx context.Context, name string, change func(*fleet.Host) bool) error {
	c.placing.hosts.Lock()
	defer c.placing.hosts.Unlock()
	st, err := c.hostStatus(ctx, name)
	if err != nil || st == nil {
		return err
	}
	h := st.Host
	if !change(&h) {
		return nil
	}
	if err = c.ledger.SetHost(ctx, h); err != nil {
		return fmt.Errorf("amend %s: %w", name, err)
	}
	return nil
}

func (c *Controller) hostStatus(ctx context.Context, name string) (*fleet.HostStatus, error) {
	snap, err := c.ledger.Active(ctx)
	if err != nil {
		return nil, fmt.Errorf("read fleet: %w", err)
	}
	for i, st := range snap.Hosts {
		if st.Host.ID == name {
			return &snap.Hosts[i], nil
		}
	}
	return nil, nil //nolint:nilnil // it is not enrolled
}

// rate remembers how fast inputs reach a host. A small transfer says more about the connection's start, and a rate that
// has hardly moved would only have everything planned again.
func (c *Controller) rate(ctx context.Context, host string, bytes int64, took time.Duration) {
	if bytes < ratedBytes || took <= 0 {
		return
	}
	const part = 4
	now := max(int64(float64(bytes)/took.Seconds()), 1)
	err := c.amendHost(ctx, host, func(h *fleet.Host) bool {
		change := now - h.BytesPerSecond
		if max(change, -change) <= h.BytesPerSecond/part {
			return false
		}
		h.BytesPerSecond = now
		return true
	})
	if err != nil {
		c.log.WarnContext(ctx, "remember how fast a host receives", "host", host, "error", err)
	}
}

func (c *Controller) checkHost(h *v1.FleetHost) error {
	switch {
	case !validID(h.Name) || h.Cpus < 1 || h.MemoryMib < 1:
		return invalid("enroll a host by name with its cpus and memoryMib")
	case min(h.StorageMib, h.ProtectedCpus, h.ProtectedMemoryMib, h.ProtectedStorageMib) < 0 ||
		max(h.Cpus, h.MemoryMib, h.StorageMib, h.ProtectedCpus, h.ProtectedMemoryMib, h.ProtectedStorageMib) > mostUnits:
		return invalid(fmt.Sprintf("host capacity and protected shares must be between zero and %d units", mostUnits))
	case h.Transient && h.Expires <= c.now().UnixMilli():
		return invalid("a transient host needs a future expires")
	}
	return nil
}

func ledgerHost(h *v1.FleetHost, target transport.Target) fleet.Host {
	out := fleet.Host{
		ID: h.Name, Platform: target.Platform, Capabilities: h.Capabilities, Isolation: h.Isolation,
		Capacity: resources(h.Cpus, h.MemoryMib, h.StorageMib, h.Devices),
		Protected: fleet.Resources{
			MilliCPU: h.ProtectedCpus * milliPerCPU,
			Memory:   h.ProtectedMemoryMib * mebibyte,
			Storage:  h.ProtectedStorageMib * mebibyte,
		},
		MicrosPerHour: h.HourlyMicros, BudgetMicros: h.BudgetMicros, Transient: h.Transient, ExpiresAt: target.Expires,
	}
	if h.Transient {
		out.InterruptPPM = transientRisk
	}
	return out
}

func resources(cpus, memory, storage int64, devices []string) fleet.Resources {
	out := fleet.Resources{MilliCPU: cpus * milliPerCPU, Memory: memory * mebibyte, Storage: storage * mebibyte}
	for _, kind := range devices {
		if out.Devices == nil {
			out.Devices = map[string]int64{}
		}
		out.Devices[kind]++
	}
	return out
}

// drainHost stops new work in the ledger first, so an unreachable host is drained too.  Resuming needs its answer.
func (c *Controller) drainHost(ctx context.Context, r roster, name string, draining bool) error {
	h, ok := r.Hosts[name]
	if !ok {
		return fmt.Errorf("%w: host %s", fleet.ErrUnknown, name)
	}
	contact, cancel := context.WithTimeout(ctx, contactLimit)
	defer cancel()
	if draining {
		if err := c.ledger.Drain(ctx, name, time.Time{}); err != nil {
			return fmt.Errorf("drain %s: %w", name, err)
		}
		return nil
	}
	sample, err := c.sample(contact, name)
	if err != nil || sample.Root != h.Target.Root {
		return fmt.Errorf("%w: identify %s before resuming", transport.ErrTarget, name)
	}
	if failure := c.ledger.Resume(ctx, name); failure != nil {
		return fmt.Errorf("resume %s: %w", name, failure)
	}
	return nil
}

// interruptHost saves the boot before retiring it. A lost ledger reply must
// never extend the owner's confirmation of loss to a replacement boot.
func (c *Controller) interruptHost(ctx context.Context, name, id string, sum []byte) error {
	var boot string
	err := c.changeRoster(ctx, func(r *roster) error {
		if known, ok := r.Operations[id]; ok {
			if !bytes.Equal(known, sum) {
				return refuse(
					connect.CodeAlreadyExists,
					"operation identity reused with different input; choose another operation ID",
				)
			}
			boot = r.Interrupts[id]
			return nil
		}
		st, err := c.hostStatus(ctx, name)
		if err != nil {
			return err
		}
		if st == nil {
			return fmt.Errorf("%w: host %s", fleet.ErrUnknown, name)
		}
		boot = st.Boot
		if r.Interrupts == nil {
			r.Interrupts = map[string]string{}
		}
		r.Operations[id] = sum
		r.Interrupts[id] = boot
		return nil
	})
	if err != nil || boot == "" {
		return err
	}
	if _, err = c.ledger.Interrupt(ctx, name, boot); err != nil {
		return fmt.Errorf("interrupt %s: %w", name, err)
	}
	return nil
}

func (c *Controller) fleetView(ctx context.Context) (*v1.FleetResponse, error) {
	snap, err := c.ledger.Active(ctx)
	if err != nil {
		return nil, fmt.Errorf("read fleet: %w", err)
	}
	r, _, err := c.roster(ctx)
	if err != nil {
		return nil, err
	}
	on := !snap.PlacementOff
	out := &v1.FleetResponse{
		Version: snap.Version, Launches: int64(snap.Totals.Launches), CostMicros: snap.Totals.CostMicros,
		Enabled: &v1.FleetSwitch{Placement: &on, Reuse: &r.Reuse},
	}
	for _, st := range snap.Hosts {
		h := new(v1.FleetHost)
		member := r.Hosts[st.Host.ID]
		if len(member.Host) > 0 {
			if err = protojson.Unmarshal(member.Host, h); err != nil {
				return nil, fmt.Errorf("read host %s: %w", st.Host.ID, err)
			}
		}
		h.Platform, h.State, h.Boot = st.Host.Platform, hostState(st), st.Boot
		h.ReservedCpus, h.ReservedMemoryMib = (st.Held.MilliCPU+milliPerCPU-1)/milliPerCPU, st.Held.Memory/mebibyte
		h.CommittedMicros = st.CommittedMicros
		h.SpentMicros, h.Projects = st.SpentMicros, int64(len(st.Host.Projects))
		h.Seen = 0
		if !st.SeenAt.IsZero() {
			h.Seen = st.SeenAt.UnixMilli()
		}
		out.Hosts = append(out.Hosts, h)
	}
	for _, q := range snap.Queue {
		out.Waiting = append(out.Waiting, q.Request.Title+": "+c.reasonFor(q.Request.ID))
	}
	return out, nil
}

func hostState(st fleet.HostStatus) string {
	switch {
	case !st.Owner.ReservedUntil.IsZero():
		return "reserved"
	case st.Drained:
		return "drained"
	case st.Draining:
		return "draining"
	case !st.Fresh:
		// Hosts are observed only while work needs them.
		return "idle"
	}
	return "ready"
}

// projectOf is the stable identity of an approved source. Grants, budgets and sharing never cross it.
func projectOf(e *v1.ProjectEnvironment) string { return sourceKey(e) }

// policyOf reads the project's current policy, whichever Design asks. A revoked grant applies at once.
func (c *Controller) policyOf(project string) (*v1.SchedulingPolicy, error) {
	var env v1.ProjectEnvironment
	if err := readPrivate(profilePath(c.root, project), &env); err != nil {
		return nil, fmt.Errorf("read project policy: %w", err)
	}
	return env.GetRecipe().GetScheduling(), nil
}

func bindingTrust(project string) string { return "bindings of " + project }

// syncGrants gives each enrolled host exactly the projects that currently approve it.
func (c *Controller) syncGrants(ctx context.Context, snap fleet.Snapshot) error {
	files, err := os.ReadDir(filepath.Join(c.root, "profiles"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("list project policies: %w", err)
	}
	projects, trust := map[string][]string{}, map[string][]string{}
	for _, f := range files {
		if !strings.HasPrefix(f.Name(), "source-") {
			continue
		}
		var env v1.ProjectEnvironment
		readErr := readPrivate(profilePath(c.root, f.Name()), &env)
		policy := env.GetRecipe().GetScheduling()
		if readErr != nil {
			// An unreadable policy grants nothing.
			c.log.WarnContext(ctx, "project policy grants no host", "error", readErr)
			continue
		}
		for _, grant := range policy.GetHosts() {
			projects[grant.Host] = append(projects[grant.Host], f.Name())
			if grant.Bindings && (grant.Host == env.Host || slices.Contains(env.Recipe.BindingHosts, grant.Host)) {
				trust[grant.Host] = append(trust[grant.Host], bindingTrust(f.Name()))
			}
		}
	}
	for _, st := range snap.Hosts {
		id := st.Host.ID
		current := func(h fleet.Host) bool {
			return slices.Equal(h.Projects, projects[id]) && slices.Equal(h.Trust, trust[id])
		}
		if current(st.Host) {
			continue
		}
		if err = c.amendHost(ctx, id, func(h *fleet.Host) bool {
			h.Projects, h.Trust = projects[id], trust[id]
			return true
		}); err != nil {
			return fmt.Errorf("apply grants: %w", err)
		}
	}
	return nil
}

// grants answers the transport from the project's current policy.
type grants struct{ c *Controller }

func (g grants) host(project, host string) (*v1.HostGrant, error) {
	policy, err := g.c.policyOf(project)
	if err != nil {
		return nil, err
	}
	for _, grant := range policy.GetHosts() {
		if grant.Host == host {
			return grant, nil
		}
	}
	return nil, errors.New("the project's scheduling policy does not name this host")
}

package fleetinstall

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinventory"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

var errSpot = errors.New("spot launch, ownership or SSH pin changed; reconcile private custody")
var operationID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")
var launcherName = regexp.MustCompile("^[a-z0-9][a-z0-9.-]*$")

// LaunchPin is the entire launcher response forwarded over authenticated
// service reach. No tokens, paths or other known_hosts entries cross it.
type LaunchPin struct {
	Operation, Region, Instance, Name, Key string
}

// launchPinFields lists the pin's members in their canonical order.
func launchPinFields(pin *LaunchPin) []jsonField {
	return []jsonField{
		{"Operation", &pin.Operation}, {"Region", &pin.Region}, {"Instance", &pin.Instance},
		{"Name", &pin.Name}, {"Key", &pin.Key},
	}
}

func (pin LaunchPin) canonicalJSON() ([]byte, error) { return canonicalObject(launchPinFields(&pin)) }

// jsonField is one member of a canonical JSON object: its exported Go field
// name, which encoding/json uses by default, and a pointer to the field.
type jsonField struct {
	name  string
	value any
}

// canonicalObject encodes the fields in the order given. Each member is spelled
// as encoding/json spells a struct field of that name, so records keep the bytes
// stored before.
func canonicalObject(fields []jsonField) ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, f := range fields {
		key, err := json.Marshal(f.name)
		if err != nil {
			return nil, errSpot
		}
		value, err := json.Marshal(f.value)
		if err != nil {
			return nil, errSpot
		}
		if i > 0 {
			out.WriteByte(',')
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// objectMembers reads the members of one JSON object. Absent data has none.
func objectMembers(data []byte) (map[string]json.RawMessage, error) {
	members := map[string]json.RawMessage{}
	if data == nil {
		return members, nil
	}
	if json.Unmarshal(data, &members) != nil {
		return nil, errSpot
	}
	return members, nil
}

// decodeFields reads one JSON object into the fields. As with a struct, an absent
// member keeps its zero value. When strict, a member no field names is refused.
func decodeFields(data []byte, strict bool, fields []jsonField) error {
	members, err := objectMembers(data)
	if err != nil {
		return err
	}
	for name := range members {
		if strict && !slices.ContainsFunc(fields, func(f jsonField) bool { return f.name == name }) {
			return errSpot
		}
	}
	for _, f := range fields {
		member, ok := members[f.name]
		if ok && json.Unmarshal(member, f.value) != nil {
			return errSpot
		}
	}
	return nil
}

type launchEvent struct {
	Phase    string `json:"phase"`
	Region   string `json:"region"`
	Name     string `json:"name"`
	Instance string `json:"instance"`
}

func validTarget(target fleet.CapacityIdentity) bool {
	return operationID.MatchString(target.LaunchID) && launcherName.MatchString(target.Name) && target.Generation > 0 &&
		target.ProviderID != "" &&
		target.Machine.GetMachineId() != "" &&
		target.Machine.GetIncarnation() != ""
}

// LauncherPin runs only inside the private launcher service. State is its
// ec2-fleet directory. Root is a separate private, persistent binding store.
func LauncherPin(state, root string, target fleet.CapacityIdentity, region string) (LaunchPin, error) {
	if !validTarget(target) || region == "" || !filepath.IsAbs(state) {
		return LaunchPin{}, errSpot
	}
	dir, err := os.OpenRoot(state)
	if err != nil {
		return LaunchPin{}, errSpot
	}
	data, err := dir.ReadFile(filepath.Join("operations", target.LaunchID, "record"))
	hosts, hostErr := dir.ReadFile("known_hosts")
	if errors.Join(err, hostErr, dir.Close()) != nil || !readyLaunch(data, target, region) {
		return LaunchPin{}, errSpot
	}
	key, err := launcherKey(hosts, target.Name)
	if err != nil {
		return LaunchPin{}, err
	}
	pin := LaunchPin{target.LaunchID, region, target.ProviderID, target.Name, key}
	if saveErr := pin.remember(root, target); saveErr != nil {
		return LaunchPin{}, saveErr
	}
	return pin, nil
}

func readyLaunch(data []byte, target fleet.CapacityIdentity, region string) bool {
	var record struct {
		Operation string        `json:"operation"`
		Action    string        `json:"action"`
		Events    []launchEvent `json:"events"`
	}
	if json.Unmarshal(data, &record) != nil || record.Operation != target.LaunchID ||
		record.Action != "launch" ||
		len(record.Events) < 2 {
		return false
	}
	ready := launchEvent{"ready", region, target.Name, target.ProviderID}
	launched := ready
	launched.Phase = "launched"
	n := len(record.Events)
	if record.Events[n-1] != ready || record.Events[n-2] != launched {
		return false
	}
	for _, event := range record.Events[:n-2] {
		if event.Phase == "ready" || event.Instance == target.ProviderID {
			return false
		}
	}
	return true
}

func launcherKey(hosts []byte, name string) (string, error) {
	var found string
	for _, line := range strings.Split(string(hosts), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		marker, names, key, _, _, err := ssh.ParseKnownHosts([]byte(line))
		if err != nil || marker != "" {
			return "", errSpot
		}
		for _, host := range names {
			if strings.ContainsAny(host, "|*?!") {
				return "", errSpot
			}
			if !strings.EqualFold(host, name) {
				continue
			}

			if found != "" || len(names) != 1 || host != name {
				return "", errSpot
			}
			found = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
		}
	}
	if found == "" {
		return "", errSpot
	}
	return found, nil
}

func (pin LaunchPin) remember(root string, target fleet.CapacityIdentity) error {
	data, err := json.Marshal([]any{pin, target})
	if err != nil {
		return errSpot
	}
	for _, id := range []string{"operation:" + pin.Operation, "instance:" + pin.Instance, "name:" + pin.Name, "key:" + pin.Key, "incarnation:" + target.Machine.GetIncarnation()} {
		if _, err = reservePin(root, id, string(data)); err != nil {
			return err
		}
	}
	return nil
}

// ProvisionalPin binds one launch operation's ready launcher record and its
// pin before any remote measurement. It names no machine and grants no worker
// or project authority. It lives apart from the full-target records and is
// keyed by launch operation alone.
type ProvisionalPin struct {
	Identity PremeasureIdentity
	Pin      LaunchPin
}

// canonicalJSON encodes the binding as {"Identity":...,"Pin":...}.
func (p ProvisionalPin) canonicalJSON() ([]byte, error) {
	identity, err := p.Identity.canonicalJSON()
	if err != nil {
		return nil, err
	}
	pin, err := p.Pin.canonicalJSON()
	if err != nil {
		return nil, err
	}
	return canonicalObject([]jsonField{{"Identity", json.RawMessage(identity)}, {"Pin", json.RawMessage(pin)}})
}

// decodeProvisional reads a stored binding. The caller compares its canonical
// bytes with the stored record, which refuses any member it does not name.
func decodeProvisional(data []byte) (ProvisionalPin, error) {
	var p ProvisionalPin
	members, err := objectMembers(data)
	if err != nil {
		return ProvisionalPin{}, err
	}
	if decodeFields(members["Identity"], false, premeasureFields(&p.Identity)) != nil ||
		decodeFields(members["Pin"], false, launchPinFields(&p.Pin)) != nil {
		return ProvisionalPin{}, errSpot
	}
	return p, nil
}

func provisionalID(operation string) string { return "provisional:" + operation }

// ProvisionalLaunchPin reads the ready launcher record and the known_hosts key
// for the identity, then durably binds them before any probe. A repeat call
// returns the stored binding only when the pin is unchanged; a changed key is
// refused rather than replaced.
func ProvisionalLaunchPin(state, root string, id PremeasureIdentity) (ProvisionalPin, error) {
	if !id.Valid() || !filepath.IsAbs(state) {
		return ProvisionalPin{}, errSpot
	}
	dir, err := os.OpenRoot(state)
	if err != nil {
		return ProvisionalPin{}, errSpot
	}
	data, err := dir.ReadFile(filepath.Join("operations", id.LaunchOperation, "record"))
	hosts, hostErr := dir.ReadFile("known_hosts")
	target := fleet.CapacityIdentity{LaunchID: id.LaunchOperation, Name: id.Name, ProviderID: id.Instance}
	if errors.Join(err, hostErr, dir.Close()) != nil || !readyLaunch(data, target, id.Region) {
		return ProvisionalPin{}, errSpot
	}
	key, err := launcherKey(hosts, id.Name)
	if err != nil {
		return ProvisionalPin{}, err
	}
	bound := ProvisionalPin{id, LaunchPin{id.LaunchOperation, id.Region, id.Instance, id.Name, key}}
	if saveErr := bound.remember(root); saveErr != nil {
		return ProvisionalPin{}, saveErr
	}
	return bound, nil
}

func (p ProvisionalPin) remember(root string) error {
	data, err := p.canonicalJSON()
	if err != nil {
		return errSpot
	}
	_, err = reservePin(root, provisionalID(p.Identity.LaunchOperation), string(data))
	return err
}

// readProvisionalRecord reads the stored provisional record of the identity from
// a private, absolute root. Any other root, or a record that cannot be read
// whole, is refused.
func readProvisionalRecord(root string, id PremeasureIdentity) ([]byte, error) {
	info, err := os.Lstat(root)
	if !id.Valid() || !filepath.IsAbs(root) || err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errSpot
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, errSpot
	}
	data, readErr := dir.ReadFile(pinName(provisionalID(id.LaunchOperation)))
	if errors.Join(readErr, dir.Close()) != nil {
		return nil, errSpot
	}
	return data, nil
}

// LoadProvisional returns the stored binding for the identity after restart.
// A missing, torn or conflicting record is refused, never rebuilt.
func LoadProvisional(root string, id PremeasureIdentity) (ProvisionalPin, error) {
	data, err := readProvisionalRecord(root, id)
	if err != nil {
		return ProvisionalPin{}, err
	}
	stored, err := decodeProvisional(data)
	if err != nil || stored.Identity != id ||
		stored.Pin.Operation != id.LaunchOperation || stored.Pin.Region != id.Region ||
		stored.Pin.Instance != id.Instance || stored.Pin.Name != id.Name || stored.Pin.Key == "" {
		return ProvisionalPin{}, errSpot
	}
	if again, marshalErr := stored.canonicalJSON(); marshalErr != nil || string(again) != string(data) {
		return ProvisionalPin{}, errSpot
	}
	return stored, nil
}

// Agrees reports whether a finalized full-target pin names the same identity
// and the same key as this provisional binding.
func (p ProvisionalPin) Agrees(pin LaunchPin, target fleet.CapacityIdentity) bool {
	return pin == p.Pin && target.LaunchID == p.Identity.LaunchOperation &&
		target.Generation == p.Identity.Generation && target.Name == p.Identity.Name &&
		target.ProviderID == p.Identity.Instance && target.Region == p.Identity.Region
}

// KeyFile binds the provisional key to a private known_hosts file and the
// equipment origin for premeasurement probes. It grants no worker authority: the
// file names only the launcher key, and the origin enforces the literal probes.
func (p ProvisionalPin) KeyFile(root string, origin *fleettransport.OriginSSH) (fleettransport.SSHKey, error) {
	if origin == nil || origin.Open == nil || !p.Identity.Valid() || !p.Pin.Binds(p.Identity) ||
		os.MkdirAll(root, 0700) != nil {
		return fleettransport.SSHKey{}, errSpot
	}
	file, err := reservePin(root, "ssh:"+p.Pin.Operation, "orrery-spot "+p.Pin.Key+"\n")
	if err != nil {
		return fleettransport.SSHKey{}, err
	}
	return fleettransport.SSHKey{Key: p.Pin.Key, File: file, Origin: origin}, nil
}

func pinName(id string) string { return fmt.Sprintf("spot-%x", sha256.Sum256([]byte(id))) }

// Exclusive creation makes a torn first publication a refusal on restart.
func reservePin(root, id, content string) (string, error) {
	info, err := os.Lstat(root)
	if !filepath.IsAbs(root) || err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errSpot
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", errSpot
	}
	path, saveErr := writePin(dir, root, id, content)
	return path, errors.Join(saveErr, dir.Close())
}

func writePin(dir *os.Root, root, id, content string) (string, error) {
	const privateMode = 0600
	name := pinName(id)
	path := filepath.Join(root, name)
	file, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, privateMode)
	if errors.Is(err, os.ErrExist) {
		old, readErr := dir.ReadFile(name)
		if readErr != nil || string(old) != content {
			return "", errSpot
		}
		return path, nil
	}
	if err != nil {
		return "", errSpot
	}
	_, err = file.WriteString(content)
	if errors.Join(err, file.Sync(), file.Close()) != nil {
		return "", errSpot
	}
	parent, err := dir.Open(".")
	if err != nil || errors.Join(parent.Sync(), parent.Close()) != nil {
		return "", errSpot
	}
	return path, nil
}

// SpotAuthority is assembled from the protected slot journal, provider,
// launcher and current authenticated origin deployment by the service.
// Current must read the authorized region independently of launcher evidence.
type SpotAuthority struct {
	// AuthenticateOrigin proves the established SSH session and rechecks
	// current launcher ownership, strict pin and approval on every frame.
	AuthenticateOrigin func(context.Context, *os.Process) (fleettransport.SpotProof, error)
	Origin             func(context.Context, fleettransport.SpotBinding) (*fleettransport.OriginSSH, error)
	Root               string
	Now                func() time.Time
	Current            func(context.Context) (fleet.CapacitySnapshot, string, error)
	ObserveCapacity    func(context.Context, fleet.CapacitySnapshot) (fleet.CapacityObservation, error)
	Launcher           func(context.Context, fleet.CapacityIdentity, string) (LaunchPin, error)
	Deployment         func(context.Context) (fleettransport.SpotBinding, error)
}

func sameTarget(a, b fleet.CapacityIdentity) bool {
	return a.Generation == b.Generation && a.LaunchID == b.LaunchID && a.ProviderID == b.ProviderID &&
		a.Name == b.Name &&
		proto.Equal(a.Machine, b.Machine)
}

func ownsSlot(snapshot fleet.CapacitySnapshot, observed fleet.CapacityObservation) bool {
	return snapshot.Slot != "" && snapshot.Revision > 0 && !snapshot.EffectUncertain && snapshot.Pending == nil &&
		snapshot.Launcher != "" && snapshot.Class != "" &&
		observed.Slot == snapshot.Slot && sameTarget(observed.Target, snapshot.Target) &&
		observed.OwnershipVerified &&
		observed.Presence == fleet.CapacityPresent &&
		!observed.SafetyShutdown &&
		observed.Permission == fleet.CapacityAuthorized && observed.SerializedGuard
}

// The list identifies a route by name. The protected observation must
// independently cover the exact slot head, launch and provider identity.
func coversLaunch(snapshot fleet.CapacitySnapshot, observed fleet.CapacityObservation) bool {
	if observed.ThroughRevision != snapshot.Revision || observed.CoveredOperation != snapshot.Target.LaunchID {
		return false
	}
	if previous := snapshot.Observation; previous != nil &&
		observed.Provider.Freshness.ObservedAt.Before(previous.Provider.Freshness.ObservedAt) {
		return false
	}
	for _, old := range snapshot.Fenced {
		if old.ProviderID == snapshot.Target.ProviderID || proto.Equal(old.Machine, snapshot.Target.Machine) {
			return false
		}
	}
	return true
}

// OwnedSpot requires a current, independently covered, matching observation.
func OwnedSpot(snapshot fleet.CapacitySnapshot, observed fleet.CapacityObservation, now time.Time) bool {
	provider := observed.Provider
	fresh := provider.Freshness
	if !ownsSlot(snapshot, observed) || !coversLaunch(snapshot, observed) {
		return false
	}
	if provider.ListFailed || provider.Uncertain ||
		provider.Launcher != snapshot.Launcher ||
		provider.Class != snapshot.Class ||
		!fresh.Authenticated ||
		fresh.ObservedAt.IsZero() ||
		fresh.ObservedAt.After(now) ||
		!now.Before(fresh.ValidUntil) ||
		len(provider.Instances) != 1 {
		return false
	}
	return providerMatches(provider.Instances[0], snapshot.Target)
}

func providerMatches(instance fleet.Instance, target fleet.CapacityIdentity) bool {
	return instance.ID == target.Name && instance.Spot && !instance.Pending && !instance.Uncertain &&
		proto.Equal(instance.Machine, target.Machine)
}

func (a SpotAuthority) authorized(ctx context.Context, binding fleettransport.SpotBinding) bool {
	if a.Now == nil || a.Current == nil || a.ObserveCapacity == nil || a.Launcher == nil || a.Deployment == nil ||
		ctx.Err() != nil {
		return false
	}
	deployment, err := a.Deployment(ctx)
	return err == nil && binding.SameDeployment(deployment) && proto.Equal(binding.Fence, deployment.Fence)
}

func matchesSpot(snapshot fleet.CapacitySnapshot, binding fleettransport.SpotBinding) bool {
	target := snapshot.Target
	// authorized has already checked the complete SSH login against the
	// independent deployment. Require its destination to be this exact box.
	login, host, ok := strings.Cut(binding.Host, "@")
	return ok && login != "" && host == target.Name && validTarget(target) && target.Name == binding.Worker.Name &&
		proto.Equal(target.Machine, binding.Worker.Machine) &&
		snapshot.Class == binding.Route.Class
}

func (a SpotAuthority) resolve(ctx context.Context, binding fleettransport.SpotBinding) (fleettransport.SSHKey, error) {
	if !a.authorized(ctx, binding) {
		return fleettransport.SSHKey{}, errSpot
	}
	snapshot, region, err := a.Current(ctx)
	if err != nil || region == "" || !matchesSpot(snapshot, binding) {
		return fleettransport.SSHKey{}, errSpot
	}
	observed, err := a.ObserveCapacity(ctx, snapshot)
	if err != nil || !OwnedSpot(snapshot, observed, a.Now()) || ctx.Err() != nil {
		return fleettransport.SSHKey{}, errSpot
	}
	target := snapshot.Target
	pin, err := a.Launcher(ctx, target, region)
	expected := LaunchPin{target.LaunchID, region, target.ProviderID, target.Name, binding.HostKey}
	if err != nil || pin != expected {
		return fleettransport.SSHKey{}, errSpot
	}
	return a.publish(ctx, binding, region, snapshot, observed, pin)
}

func (a SpotAuthority) publish(
	ctx context.Context,
	binding fleettransport.SpotBinding,
	region string,
	snapshot fleet.CapacitySnapshot,
	observed fleet.CapacityObservation,
	pin LaunchPin,
) (fleettransport.SSHKey, error) {
	latest, currentRegion, err := a.Current(ctx)
	if err != nil || latest.Revision != snapshot.Revision || !sameTarget(latest.Target, snapshot.Target) ||
		currentRegion != region ||
		!OwnedSpot(latest, observed, a.Now()) ||
		!a.authorized(ctx, binding) {
		return fleettransport.SSHKey{}, errSpot
	}
	if saveErr := pin.remember(a.Root, snapshot.Target); saveErr != nil {
		return fleettransport.SSHKey{}, saveErr
	}
	// A fresh controller session may rotate its verifier but must recover the
	// same measured worker, including the device and runtime mapping.
	data, err := json.Marshal([]any{pin, binding.Worker, binding.DestinationService})
	if err != nil {
		return fleettransport.SSHKey{}, errSpot
	}
	if _, err = reservePin(a.Root, "worker:"+pin.Operation, string(data)); err != nil {
		return fleettransport.SSHKey{}, err
	}
	file, err := reservePin(a.Root, "ssh:"+pin.Operation, "orrery-spot "+pin.Key+"\n")
	if err != nil {
		return fleettransport.SSHKey{}, err
	}
	key := fleettransport.SSHKey{File: file, Key: pin.Key, Session: binding.SessionID()}
	if a.Origin != nil {
		key.Origin, err = a.Origin(ctx, binding)
		if err != nil || key.Origin == nil {
			return fleettransport.SSHKey{}, errSpot
		}
	}
	return key, nil
}

// SpotRoute binds one verified bootstrap to all subsequent dial paths.
// Revocation is sticky. Reestablish through a new private bootstrap.
type SpotRoute struct {
	authority SpotAuthority
	binding   fleettransport.SpotBinding
	proof     fleettransport.SpotProof
	revoke    context.CancelFunc
}

// Bind freezes the authorized deployment for the service lifetime.
func (a SpotAuthority) Bind(ctx context.Context, binding fleettransport.SpotBinding) (*SpotRoute, error) {
	binding = binding.Snapshot()
	if !binding.Valid() {
		return nil, errSpot
	}
	if _, err := a.resolve(ctx, binding); err != nil {
		return nil, err
	}
	life, revoke := context.WithCancel(ctx)
	r := &SpotRoute{authority: a, binding: binding, revoke: revoke}
	r.proof = fleettransport.SpotProof{Revoked: life.Done(), Current: func() (fleettransport.SpotBinding, bool) {
		_, err := r.Pin(life, binding.Host, binding.Worker)
		return binding.Snapshot(), err == nil
	}}
	return r, nil
}

// Pin resolves a scoped SSH key or permanently withdraws this route.
func (r *SpotRoute) Pin(ctx context.Context, host string, worker fleet.Authority) (fleettransport.SSHKey, error) {
	select {
	case <-r.proof.Revoked:
		return fleettransport.SSHKey{}, errSpot
	default:
	}
	if host != r.binding.Host || !fleetinventory.SameBinding(worker, r.binding.Worker) {
		return fleettransport.SSHKey{}, errSpot
	}
	key, err := r.authority.resolve(ctx, r.binding)
	if err != nil {
		r.revoke()
		return fleettransport.SSHKey{}, err
	}
	select {
	case <-r.proof.Revoked:
		return fleettransport.SSHKey{}, errSpot
	default:
		return key, nil
	}
}

// Resolve rechecks the fence and measured service before returning any custody.
func (r *SpotRoute) Resolve(
	ctx context.Context,
	fence *wire.Fence,
	reader ServiceReader,
	cfg fleettransport.ExecutorConfig,
) (RouteBinding, fleettransport.ExecutorConfig, error) {
	binding := r.binding
	if !proto.Equal(fence, binding.Fence) {
		return RouteBinding{}, fleettransport.ExecutorConfig{}, errSpot
	}
	if _, err := r.Pin(ctx, binding.Host, binding.Worker); err != nil {
		return RouteBinding{}, fleettransport.ExecutorConfig{}, err
	}
	reader = r.Probe(cfg.SSHExecutable, reader)
	measured, err := reader.Bind(ctx, binding.Worker.Name)
	if err != nil || !fleetinventory.SameBinding(binding.Worker, measured.endpoint.Host) ||
		measured.endpoint.SSHHost != binding.Host ||
		measured.deployment.Expected.ServiceIdentity != binding.DestinationService {
		r.revoke()
		return RouteBinding{}, fleettransport.ExecutorConfig{}, errSpot
	}
	if _, err = measured.Sample(ctx); err != nil {
		r.revoke()
		return RouteBinding{}, fleettransport.ExecutorConfig{}, errSpot
	}
	cfg.SpotPin = r.Pin
	ep, cfg, err := BindSSH(measured.endpoint, measured, cfg)
	if err != nil {
		return RouteBinding{}, fleettransport.ExecutorConfig{}, err
	}
	return RouteBinding{
		Endpoint: ep,
		Expected: binding.DestinationService,
		Pins:     measured.deployment.Pins,
		Authenticate: func() (ServiceIdentity, bool) {
			_, ok := r.proof.Current()
			return binding.DestinationService, ok
		},
	}, cfg, nil
}

// Probe binds service and workload measurements to the same pinned path as work.
func (r *SpotRoute) Probe(executable string, reader ServiceReader) ServiceReader {
	owner := fleettransport.SSHOwner{
		Executable: executable,
		Host:       r.binding.Host,
		SpotPin:    r.Pin,
		AuthenticatedPeer: func() (fleet.Authority, bool) {
			binding, ok := r.proof.Current()
			return binding.Worker, ok
		},
	}
	authenticate := reader.Authenticate
	if authenticate != nil {
		reader.Authenticate = func() (ServicePeer, bool) {
			peer, verified := authenticate()
			_, current := r.proof.Current()
			return peer, verified && current
		}
	}
	reader.ServiceRead = owner.SpotProbe
	reader.Observe = owner.SpotProbe
	return reader
}

// Exchanges accepts only the independently authenticated process supplied
// by the origin. Losing this route also interrupts a blocked journal read.
func (r *SpotRoute) Exchanges(ssh fleettransport.SpotSSH) ServeExchanges {
	ssh = r.scopedSSH(ssh)
	return func(ctx context.Context, id ServiceIdentity, serve func(context.Context, fleettransport.EvidenceStream) error) error {
		child, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-r.proof.Revoked:
				cancel()
			case <-child.Done():
			}
		}()
		return SpotExchanges(ssh)(child, id, serve)
	}
}

// Bootstrap uses the same route as the subsequent independent journal reads.
func (r *SpotRoute) Bootstrap(ctx context.Context, ssh fleettransport.SpotSSH) error {
	ssh = r.scopedSSH(ssh)
	if err := ssh.Bootstrap(ctx); err != nil {
		r.revoke()
		return fmt.Errorf("spot owner bootstrap: %w", err)
	}
	_, err := r.Pin(ctx, r.binding.Host, r.binding.Worker)
	return err
}

// Keep the process proof connection-specific and check launcher ownership
// again before and after each read, including on a reconnected process.
func (r *SpotRoute) scopedSSH(client fleettransport.SpotSSH) fleettransport.SpotSSH {
	client.Binding = r.binding.Snapshot()
	client.SpotPin = r.Pin
	if r.authority.Origin != nil && r.authority.AuthenticateOrigin != nil {
		client.Authenticate = r.originProof
		return client
	}
	authenticate := client.Authenticate
	if authenticate != nil {
		client.Authenticate = func(ctx context.Context, process *os.Process) (fleettransport.SpotProof, error) {
			proof, err := authenticate(ctx, process)
			current := proof.Current
			if err != nil || current == nil {
				return fleettransport.SpotProof{}, errSpot
			}
			proof.Current = func() (fleettransport.SpotBinding, bool) {
				peer, verified := current()
				_, live := r.proof.Current()
				return peer, verified && live
			}
			return proof, nil
		}
	}
	return client
}

// Binding returns a snapshot of the public session data after rechecking
// launcher custody. A retained snapshot cannot authorize a later dial.
func (r *SpotRoute) Binding(ctx context.Context) (fleettransport.SpotBinding, error) {
	if _, err := r.Pin(ctx, r.binding.Host, r.binding.Worker); err != nil {
		return fleettransport.SpotBinding{}, err
	}
	return r.binding.Snapshot(), nil
}

// ReadinessPin checks the same independent observations as Bind without
// creating a SpotRoute. An empty session cannot open a worker or journal.
func (a SpotAuthority) ReadinessPin(
	ctx context.Context,
	binding fleettransport.SpotBinding,
) (fleettransport.SSHKey, error) {
	worker := binding.Worker
	if binding.Fence != nil || len(binding.Verifier) != 0 || binding.HostKey == "" ||
		worker.LaunchedClass == "" || !fleetinventory.Pinned(worker) || !worker.Worker ||
		worker.Controller || worker.OriginPC || !binding.DestinationService.Valid() ||
		binding.Origin.GetMachineId() == "" {
		return fleettransport.SSHKey{}, errSpot
	}
	return a.resolve(ctx, binding)
}

type launcherQuery struct {
	Generation int64  `json:"generation"`
	Operation  string `json:"operation"`
	Instance   string `json:"instance"`
	Region     string `json:"region"`
	Machine    string `json:"machine"`
	Name       string `json:"name"`
}

// launcherRoots resolves the launcher's state directory and its private pin
// store. Both are absolute and created with private permissions.
func launcherRoots(getenv func(string) string) (state, root string, err error) {
	state = getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(getenv("HOME"), ".local", "state")
	}
	if !filepath.IsAbs(state) {
		return "", "", errSpot
	}
	root = filepath.Join(state, "orrery", "fleet-launcher-pins")
	if os.MkdirAll(root, 0700) != nil {
		return "", "", errSpot
	}
	return state, root, nil
}

// checkLauncherKey accepts exactly one authorized key in its canonical form.
func checkLauncherKey(key string) error {
	parsed, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil || len(rest) != 0 || key != strings.TrimSpace(string(ssh.MarshalAuthorizedKey(parsed))) {
		return errSpot
	}
	return nil
}

// ServeLauncherPin runs under the launcher node's own service account. The
// controller names a single journal identity, never a path or a key.
func ServeLauncherPin(getenv func(string) string, request string, out io.Writer) error {
	var query launcherQuery
	if json.Unmarshal([]byte(request), &query) != nil {
		return errSpot
	}
	target := fleet.CapacityIdentity{
		Generation: query.Generation,
		LaunchID:   query.Operation,
		ProviderID: query.Instance,
		Region:     query.Region,
		Name:       query.Name,
		Machine:    &fv.FleetMachine{MachineId: query.Machine, Incarnation: query.Region + "/" + query.Instance},
	}
	if !validTarget(target) || target.Region == "" {
		return errSpot
	}
	state, root, err := launcherRoots(getenv)
	if err != nil {
		return errSpot
	}
	pin, err := LauncherPin(filepath.Join(state, "ec2-fleet"), root, target, target.Region)
	if err != nil || json.NewEncoder(out).Encode(pin.Key) != nil {
		return errSpot
	}
	return nil
}

// ServeLauncherPremeasurePin is the strict launcher query for a protected slot
// before any machine is measured. The request is one complete premeasure
// identity: unknown fields and trailing data are refused. It binds the ready
// launch record and key through ReadPremeasurePin in the same private directories
// as ServeLauncherPin. A changed key or launch record is refused by that binding.
func ServeLauncherPremeasurePin(getenv func(string) string, request string, out io.Writer) error {
	dec := json.NewDecoder(strings.NewReader(request))
	var raw json.RawMessage
	if dec.Decode(&raw) != nil {
		return errSpot
	}
	if _, err := dec.Token(); err != io.EOF {
		return errSpot
	}
	var id PremeasureIdentity
	if decodeFields(raw, true, premeasureFields(&id)) != nil || !id.Valid() {
		return errSpot
	}
	state, root, err := launcherRoots(getenv)
	if err != nil {
		return errSpot
	}
	pin, err := ReadPremeasurePin(filepath.Join(state, "ec2-fleet"), root, id)
	if err != nil || json.NewEncoder(out).Encode(pin.Key) != nil {
		return errSpot
	}
	return nil
}

// ReadLauncherPin uses the existing authenticated launcher host. Discard all
// diagnostics at this boundary, including malformed or extra response data.
func ReadLauncherPin(
	ctx context.Context,
	host hostexec.Host,
	dir string,
	target fleet.CapacityIdentity,
	region string,
) (LaunchPin, error) {
	if ctx.Err() != nil || Missing(host) || !validTarget(target) || !filepath.IsAbs(dir) ||
		region == "" || region != target.Region || target.Machine.Incarnation != region+"/"+target.ProviderID {
		return LaunchPin{}, errSpot
	}
	data, err := json.Marshal(
		launcherQuery{
			target.Generation,
			target.LaunchID,
			target.ProviderID,
			target.Region,
			target.Machine.MachineId,
			target.Name,
		},
	)
	if err != nil {
		return LaunchPin{}, errSpot
	}
	reply, err := host.Command(
		ctx,
		hostexec.CommandCall{Dir: dir, Argv: []string{"orrery", "fleet", "launcher-pin", string(data)}},
	)
	pin := LaunchPin{target.LaunchID, region, target.ProviderID, target.Name, ""}
	if err != nil || ctx.Err() != nil || json.Unmarshal(reply, &pin.Key) != nil || checkLauncherKey(pin.Key) != nil {
		return LaunchPin{}, errSpot
	}
	return pin, nil
}

// ReadLauncherPremeasurePin reads the premeasurement pin through the
// authenticated launcher host, before any machine is known. The query carries
// only the complete identity. The reply must be exactly one canonical key, and
// the pin it yields binds the identity's own operation, region, instance and name.
func ReadLauncherPremeasurePin(
	ctx context.Context,
	host hostexec.Host,
	dir string,
	id PremeasureIdentity,
) (LaunchPin, error) {
	if ctx.Err() != nil || Missing(host) || !id.Valid() || !filepath.IsAbs(dir) {
		return LaunchPin{}, errSpot
	}
	data, err := id.canonicalJSON()
	if err != nil {
		return LaunchPin{}, errSpot
	}
	reply, err := host.Command(
		ctx,
		hostexec.CommandCall{Dir: dir, Argv: []string{"orrery", "fleet", "launcher-premeasure-pin", string(data)}},
	)
	var key string
	if err != nil || ctx.Err() != nil || json.Unmarshal(reply, &key) != nil || checkLauncherKey(key) != nil {
		return LaunchPin{}, errSpot
	}
	pin := LaunchPin{id.LaunchOperation, id.Region, id.Instance, id.Name, key}
	if !pin.Binds(id) {
		return LaunchPin{}, errSpot
	}
	return pin, nil
}

// SpotEquipment measures only the CPU installation. Toolchain commitments
// come from the release and authorized profiles, never the guest report.
func (d *Deployment) SpotEquipment(
	ctx context.Context,
	now func() time.Time,
	command func(context.Context, hostexec.CommandCall) ([]byte, error),
	profiles []fleet.Profile,
	local LocalPolicy,
) (fleetinventory.Endpoint, error) {
	if !d.Scoped || !d.Expected.eligible(d.Expected.Name) || d.Expected.Class == "" || d.Expected.Node ||
		d.Expected.Local {
		return fleetinventory.Endpoint{}, errSpot
	}
	read := spotProbe(command)
	policy := d.policy(now)
	facts, err := policy.MeasureInstallation(ctx, read, nil)
	if err != nil {
		return fleetinventory.Endpoint{}, errSpot
	}
	tools, err := policy.InstalledTools(ctx, facts, read)
	if err != nil {
		return fleetinventory.Endpoint{}, errSpot
	}
	d.addSpotTools(profiles, local, tools)
	if len(d.Tools) == 0 || !now().Before(facts.ValidUntil) {
		return fleetinventory.Endpoint{}, errSpot
	}
	return d.derive(facts)
}

// RunOriginSSH uses a single immutable alias at the selected origin and
// never consults the origin's ambient known_hosts or SSH configuration.
func RunOriginSSH(
	ctx context.Context,
	dir, executable string,
	req fleettransport.SSHRequest,
	stream io.ReadWriteCloser,
) error {
	return runOriginSSH(ctx, dir, executable, req, stream, false)
}

// RunEquipmentOriginSSH is RunOriginSSH restricted to the literal equipment
// probes. The origin enforces the restriction; the controller's request is
// never trusted to choose it.
func RunEquipmentOriginSSH(
	ctx context.Context,
	dir, executable string,
	req fleettransport.SSHRequest,
	stream io.ReadWriteCloser,
) error {
	return runOriginSSH(ctx, dir, executable, req, stream, true)
}

func runOriginSSH(
	ctx context.Context,
	dir, executable string,
	req fleettransport.SSHRequest,
	stream io.ReadWriteCloser,
	equipment bool,
) error {
	login, name, ok := strings.Cut(req.Host, "@")
	if !ok || login == "" || !launcherName.MatchString(name) || !filepath.IsAbs(dir) {
		return errSpot
	}
	root := filepath.Join(dir, "fleet-origin-pins")
	if os.MkdirAll(root, 0700) != nil {
		return errSpot
	}
	key, err := launcherKey([]byte(name+" "+req.Key+"\n"), name)
	if err != nil || key != req.Key {
		return errSpot
	}
	file, err := reservePin(root, "ssh:"+name, "orrery-spot "+key+"\n")
	if err != nil {
		return err
	}
	var probes []hostexec.CommandCall
	for _, mode := range []string{"installation", "inventory", "devices", "counters"} {
		probe, valid := fleetinventory.FixedProbe(mode)
		if !valid {
			return errSpot
		}
		probes = append(probes, probe)
	}
	pin := fleettransport.SSHKey{File: file, Key: key, Session: req.Session}
	serve := fleettransport.ServeOriginSSH
	if equipment {
		serve = fleettransport.ServeEquipmentSSH
	}
	if err = serve(ctx, executable, pin, req, probes, stream); err != nil {
		return fmt.Errorf("serve origin SSH: %w", err)
	}
	return nil
}

// DiscoveryKey binds launcher custody before the first equipment read. It
// cannot supply a signed session or publish a worker mapping.
func (pin LaunchPin) DiscoveryKey(
	root string,
	target fleet.CapacityIdentity,
	origin *fleettransport.OriginSSH,
) (fleettransport.SSHKey, error) {
	if origin == nil || !validTarget(target) || pin.Operation != target.LaunchID || pin.Instance != target.ProviderID ||
		pin.Region != target.Region ||
		pin.Name != target.Name ||
		pin.Key == "" ||
		os.MkdirAll(root, 0700) != nil ||
		pin.remember(root, target) != nil {
		return fleettransport.SSHKey{}, errSpot
	}
	file, err := reservePin(root, "ssh:"+pin.Operation, "orrery-spot "+pin.Key+"\n")
	if err != nil {
		return fleettransport.SSHKey{}, err
	}
	return fleettransport.SSHKey{Key: pin.Key, File: file, Origin: origin}, nil
}

func (d *Deployment) addSpotTools(profiles []fleet.Profile, local LocalPolicy, tools []fleetinventory.ToolPin) {
	for _, profile := range profiles {
		chain := profile.Toolchain
		if chain.Entry != local.Tool.Entry || chain.LockSHA256 != local.Tool.LockSHA256 ||
			chain.Cache != fleet.CacheAttempt {
			continue
		}
		for _, tool := range tools {
			if slices.Contains(profile.Capabilities.Tools, tool.Name) {
				tool.Chain = chain
				if !slices.Contains(d.Tools, tool) {
					d.Tools = append(d.Tools, tool)
				}
			}
		}
	}
}

// originProof retains sticky route revocation without recursively opening
// another dial path around the controller's live, connection-specific proof.
func (r *SpotRoute) originProof(ctx context.Context, process *os.Process) (fleettransport.SpotProof, error) {
	proof, err := r.authority.AuthenticateOrigin(ctx, process)
	if err != nil || proof.Current == nil || proof.Revoked == nil {
		return fleettransport.SpotProof{}, errSpot
	}
	current := proof.Current
	proof.Current = func() (fleettransport.SpotBinding, bool) {
		peer, verified := current()
		if !verified || peer.SessionID() != r.binding.SessionID() {
			r.revoke()
		}
		select {
		case <-r.proof.Revoked:
			return fleettransport.SpotBinding{}, false
		default:
			return peer, true
		}
	}
	return proof, nil
}

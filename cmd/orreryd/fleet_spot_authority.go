package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
)

// spotSource is supplied by the private installation on the launcher. The
// launcher credential stays there. All cloud calls below are observations.
type spotSource struct {
	Class  hosts.Class
	MaxAge time.Duration
}

type spotAuthority struct {
	Host    hostexec.Host
	Now     func() time.Time
	Journal fleet.CapacityJournal
	spotSource
	slot      fleet.CapacitySlot
	inventory fleet.InventoryReader
	budget    float64
	// measure is the pinned, equipment-only probe of a launched guest's
	// machine, and workers supplies the inventory for that measured machine.
	// Both are set together by a caller that can reach the guest. Otherwise the
	// journal's own worker binding is corroborated as before.
	measure func(context.Context, fleetinstall.PremeasureIdentity) (coldOrigin, error)
	workers func(fleet.Authority) fleet.InventoryReader
	// measureNow reads the newest published measurement port. It is consulted
	// each time a pending launch is observed, when measure is not set directly.
	measureNow func() *spotPremeasure
}

// measurement is the port a pending launch is measured through right now. A
// port set directly on the authority is used as it is; otherwise the newest
// published port is read at this observation.
func (a spotAuthority) measurement() spotPremeasure {
	if a.measure == nil && a.measureNow != nil {
		if port := a.measureNow(); port != nil {
			return *port
		}
	}
	return spotPremeasure{Measure: a.measure, Workers: a.workers}
}

const (
	phaseIssuing    = "issuing"
	phaseRefused    = "refused"
	phaseReady      = "ready"
	phaseRetiring   = "retiring"
	phaseTerminated = "terminated"
	phaseLaunched   = "launched"
	stateRunning    = "running"
)

type spotEvent struct {
	Phase    string `json:"phase"`
	Region   string `json:"region"`
	Name     string `json:"name"`
	Instance string `json:"instance"`
	Token    string `json:"token"`
}

// Empty fields are part of the protocol. In particular a missing token field
// is not the explicit empty token on a ready or retirement event.
func (event *spotEvent) UnmarshalJSON(data []byte) error {
	var fields map[string]*string
	if json.Unmarshal(data, &fields) != nil || len(fields) != 5 {
		return fleet.ErrCapacityUnavailable
	}
	for key, out := range map[string]*string{
		"phase": &event.Phase, "region": &event.Region, "name": &event.Name,
		"instance": &event.Instance, "token": &event.Token,
	} {
		if fields[key] == nil {
			return fleet.ErrCapacityUnavailable
		}
		*out = *fields[key]
	}
	return nil
}

type spotRecord struct {
	Operation string      `json:"operation"`
	Action    string      `json:"action"`
	Events    []spotEvent `json:"events"`
}

var spotID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func (a spotAuthority) operation(ctx context.Context, id, action string) ([]spotEvent, error) {
	if !spotID.MatchString(id) {
		return nil, fleet.ErrCapacityUnavailable
	}
	data, err := a.Host.Command(ctx, hostexec.CommandCall{Argv: []string{a.Class.Launch[0], "operation", id}})
	var record spotRecord
	if err != nil || json.Unmarshal(data, &record) != nil || record.Operation != id || record.Action != action ||
		len(record.Events) == 0 {
		return nil, fleet.ErrCapacityUnavailable
	}
	return record.Events, nil
}

// A ready event omits the token. Retain the issuing token across every phase
// and require the preceding attempt to finish before accepting another region.
func launchAttempts(events []spotEvent) ([]spotEvent, bool) {
	var attempts []spotEvent
	for _, event := range events {
		if !spotID.MatchString(event.Name) || (event.Region != "us-west-2" && event.Region != "eu-west-1") {
			return nil, false
		}
		if event.Phase == phaseIssuing {
			if !event.canIssue(attempts) {
				return nil, false
			}
			attempts = append(attempts, event)
			continue
		}
		if len(attempts) == 0 {
			return nil, false
		}
		if !attempts[len(attempts)-1].advance(event) {
			return nil, false
		}
	}
	return attempts, len(attempts) > 0
}

func (event *spotEvent) canIssue(attempts []spotEvent) bool {
	return event.Instance == "" && spotID.MatchString(event.Token) &&
		!slices.ContainsFunc(attempts, func(old spotEvent) bool {
			return old.Region == event.Region || old.Token == event.Token ||
				(old.Phase != phaseTerminated && old.Phase != phaseRefused)
		})
}

func (event *spotEvent) advance(next spotEvent) bool {
	if event.Name != next.Name || event.Region != next.Region {
		return false
	}
	if next.Phase == phaseReady {
		if next.Token != "" || event.Phase != phaseLaunched || event.Instance != next.Instance {
			return false
		}
	} else if event.Token != next.Token || !event.transition(next) {
		return false
	}
	event.Phase = next.Phase
	return true
}

func (event *spotEvent) transition(next spotEvent) bool {
	switch next.Phase {
	case phaseRefused:
		return event.Phase == phaseIssuing && next.Instance == ""
	case phaseLaunched:
		if event.Phase != phaseIssuing || !spotID.MatchString(next.Instance) {
			return false
		}
		event.Instance = next.Instance
		return true
	case phaseRetiring:
		return event.Phase == phaseLaunched && event.Instance == next.Instance
	case phaseTerminated:
		return event.Phase == phaseRetiring && event.Instance == next.Instance
	default:
		return false
	}
}

type spotBox struct {
	Region   string `json:"region"`
	Name     string `json:"name"`
	Instance string `json:"instance"`
	Token    string `json:"token"`
	State    string `json:"state"`
	Market   string `json:"market"`
	Price    string `json:"price"`
}

type spotSample struct {
	Limit string    `json:"limit"`
	Spent string    `json:"spent"`
	Boxes []spotBox `json:"boxes"`
}

// Use the launcher's existing read permissions. Restrict stdout to the
// fields the controller needs. In particular never return credential data,
// command diagnostics, user data or arbitrary tags.
// spotPrelude is the launcher-side credential boundary shared by every
// read-only spot script. It exports only the two credentials and the region.
const spotPrelude = `set -euo pipefail
unset AWS_SESSION_TOKEN AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
while IFS='=' read -r key value || [ -n "$key" ]; do
 case "$key" in
 AWS_ACCESS_KEY_ID|AWS_SECRET_ACCESS_KEY) export "$key=$value";;
 esac
done < "${EC2_FLEET_AWS_ENV_FILE:-${XDG_RUNTIME_DIR:?}/agenix/ec2-fleet-aws}"
: "${AWS_ACCESS_KEY_ID:?}" "${AWS_SECRET_ACCESS_KEY:?}"
export AWS_PAGER="" AWS_REGION=us-east-1
`

const describeSpot = spotPrelude + `account=$(aws sts get-caller-identity --query Account --output text)
budget=$(aws budgets describe-budget --account-id "$account" --budget-name ec2-fleet --output json)
boxes='[]'
for region in us-west-2 eu-west-1; do
 data=$(aws ec2 describe-instances --region "$region" --output json --filters Name=tag:fleet,Values=ec2 "Name=tag:fleet-class,Values=$1")
 rows=$(jq -ce --arg r "$region" '
 def tag($k): [.Tags[] | select(.Key==$k) | .Value][0] // "";
 [.Reservations[].Instances[] | {Region:$r,Name:tag("Name"),Instance:.InstanceId,Token:tag("fleet-launch"),State:.State.Name,Market:.InstanceLifecycle,Zone:.Placement.AvailabilityZone,Type:.InstanceType}]' <<<"$data")
 lines=$(jq -c '.[]' <<<"$rows")
 [ -n "$lines" ] || continue
 while read -r row; do
  if [ "$(jq -r .State <<<"$row")" = running ]; then
   price=$(aws ec2 describe-spot-price-history --region "$region" --instance-types "$(jq -r .Type <<<"$row")" --availability-zone "$(jq -r .Zone <<<"$row")" --product-descriptions Linux/UNIX --max-items 1 --output json)
   row=$(jq -c --argjson p "$price" '.Price=$p.SpotPriceHistory[0].SpotPrice' <<<"$row")
  fi
  boxes=$(jq -c --argjson row "$row" '.+[$row]' <<<"$boxes")
 done <<<"$lines"
done
jq -ce --argjson boxes "$boxes" '.Budget | select(.BudgetName=="ec2-fleet" and .BudgetLimit.Unit=="USD" and .CalculatedSpend.ActualSpend.Unit=="USD" and .TimeUnit=="MONTHLY") | {Limit:.BudgetLimit.Amount,Spent:.CalculatedSpend.ActualSpend.Amount,Boxes:$boxes}' <<<"$budget"`

func (a spotAuthority) sample(ctx context.Context) (spotSample, fleet.Freshness, error) {
	start := a.Now()
	data, err := a.Host.Command(
		ctx,
		hostexec.CommandCall{Argv: []string{"bash", "-c", describeSpot, "spot-observe", a.Class.Name}},
	)
	fresh := fleet.Freshness{ObservedAt: start, ValidUntil: start.Add(a.MaxAge), Authenticated: true}
	var sample spotSample
	if err != nil || json.Unmarshal(data, &sample) != nil || sample.Boxes == nil || !a.Now().Before(fresh.ValidUntil) {
		return spotSample{}, fleet.Freshness{}, fleet.ErrCapacityUnavailable
	}
	return sample, fresh, nil
}

func (a spotAuthority) coverage(ctx context.Context, head fleet.CapacitySnapshot) ([]spotEvent, string, error) {
	var attempts []spotEvent
	id := head.Target.LaunchID
	if id != "" {
		events, err := a.operation(ctx, id, "launch")
		var ok bool
		attempts, ok = launchAttempts(events)
		if err != nil || !ok {
			return nil, "", fleet.ErrCapacityUnavailable
		}
	}
	if op := head.Pending; op != nil {
		if op.Action == fleet.CapacityRetire {
			events, err := a.operation(ctx, op.OperationID, "retire")
			target := head.Target
			retiring := spotEvent{phaseRetiring, target.Region, target.Name, target.ProviderID, ""}
			terminated := retiring
			terminated.Phase = phaseTerminated
			if err != nil || !slices.Equal(events, []spotEvent{retiring, terminated}) {
				return nil, "", fleet.ErrCapacityUnavailable
			}
			id = op.OperationID
		} else if op.OperationID != id {
			return nil, "", fleet.ErrCapacityUnavailable
		}
	}
	return attempts, id, nil
}

func (a spotAuthority) ObserveCapacity(
	ctx context.Context,
	head fleet.CapacitySnapshot,
) (fleet.CapacityObservation, error) {
	var none fleet.CapacityObservation
	attempts, id, coverageErr := a.coverage(ctx, head)
	sample, fresh, err := a.sample(ctx)
	if err != nil {
		return none, err
	}
	obs, err := a.observation(sample, fresh, head, id)
	if err != nil {
		return none, err
	}
	// Keep independently observed occupants visible even when the claim
	// cannot yet establish ownership or release the reservation.
	if len(attempts) == 0 {
		return unattributedObservation(head, obs, coverageErr), nil
	}
	box, ok := sample.correlate(attempts)
	if !ok || head.Target.Machine != nil && !box.owns(head.Target) {
		obs.Provider.Uncertain = true
		return obs, nil
	}
	if box.State == phaseTerminated {
		obs.OwnershipVerified = true
		return obs, nil
	}
	if capacityUnsettled(head, obs, box) {
		return obs, nil
	}
	if head.Target.Machine == nil && head.Pending != nil {
		if port := a.measurement(); port.Measure != nil && port.Workers != nil {
			a.measure, a.workers = port.Measure, port.Workers
			return a.measureWorker(ctx, head, id, obs, box)
		}
	}
	return a.bindWorker(ctx, obs, box, a.inventory)
}

// capacityUnsettled reports whether the correlated box is not one running
// instance the observation shows, or whether a retire is pending for the head.
func capacityUnsettled(head fleet.CapacitySnapshot, obs fleet.CapacityObservation, box spotBox) bool {
	return box.State != stateRunning || len(obs.Provider.Instances) != 1 ||
		head.Pending != nil && head.Pending.Action == fleet.CapacityRetire
}

// unattributedObservation holds the occupant as uncertain when no attempt can be
// attributed to it and the coverage is incomplete, or the head is not settled.
func unattributedObservation(
	head fleet.CapacitySnapshot,
	obs fleet.CapacityObservation,
	coverageErr error,
) fleet.CapacityObservation {
	if coverageErr != nil || head.Target.Generation != 0 || head.Pending != nil {
		obs.Provider.Uncertain = true
	}
	return obs
}

// measureWorker names the launched guest from the correlated box, because the
// pending launch's own observation is the only place its identity exists before
// a machine is known. Ownership then waits for a pinned measurement that agrees
// twice and for the journal, operation and fresh sample to show the same guest
// afterwards. Any doubt holds the occupant as uncertain.
func (a spotAuthority) measureWorker(
	ctx context.Context,
	head fleet.CapacitySnapshot,
	id string,
	obs fleet.CapacityObservation,
	box spotBox,
) (fleet.CapacityObservation, error) {
	obs.Target.Region, obs.Target.ProviderID, obs.Target.Name = box.Region, box.Instance, box.Name
	held := func() (fleet.CapacityObservation, error) {
		obs.Provider.Uncertain = true
		return obs, nil
	}
	identity := fleetinstall.PremeasureIdentity{
		Slot:            string(a.slot),
		Class:           a.Class.Name,
		Launcher:        a.Class.Launcher,
		JournalRevision: head.Revision,
		Generation:      head.Target.Generation,
		LaunchOperation: id,
		Region:          box.Region,
		Instance:        box.Instance,
		Name:            box.Name,
	}
	if !identity.Valid() {
		return held()
	}
	first, err := a.measure(ctx, identity)
	if err != nil || first.Incarnation != box.Region+"/"+box.Instance {
		return held()
	}
	second, err := a.measure(ctx, identity)
	if err != nil || second != first || !a.stillLaunched(ctx, head, id, box) {
		return held()
	}
	worker := fleet.Authority{
		Name:          box.Name,
		Machine:       &fleetv1.FleetMachine{MachineId: first.Machine, Incarnation: first.Incarnation},
		Worker:        true,
		LaunchedClass: a.Class.Name,
	}
	return a.bindWorker(ctx, obs, box, a.workers(worker))
}

// stillLaunched rechecks, after a probe, that the journal head has not moved,
// the same operation still covers the launch, and a fresh sample shows exactly
// the one correlated guest. A probe is evidence only for that unchanged guest.
func (a spotAuthority) stillLaunched(ctx context.Context, head fleet.CapacitySnapshot, id string, box spotBox) bool {
	history, err := a.Journal.ReadCapacity(ctx, a.slot)
	if err != nil || len(history.Entries) == 0 ||
		history.Entries[len(history.Entries)-1].After.Revision != head.Revision {
		return false
	}
	attempts, covered, err := a.coverage(ctx, head)
	if err != nil || covered != id {
		return false
	}
	sample, _, err := a.sample(ctx)
	if err != nil {
		return false
	}
	live := 0
	for _, candidate := range sample.Boxes {
		if candidate.State != phaseTerminated {
			live++
		}
	}
	again, ok := sample.correlate(attempts)
	return ok && live == 1 && again == box
}

func (a spotAuthority) bindWorker(
	ctx context.Context,
	obs fleet.CapacityObservation,
	box spotBox,
	inventory fleet.InventoryReader,
) (fleet.CapacityObservation, error) {
	inv, err := inventory.ReadInventory(ctx, fleet.Facts{AsOf: a.Now(), Providers: []fleet.Provider{obs.Provider}})
	if err != nil {
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	for _, worker := range inv.Hosts {
		if worker.Name == box.Name && worker.Machine.GetIncarnation() == box.Region+"/"+box.Instance &&
			inv.CapacityWorker(a.Class.Name, box.Name, worker.Machine) {
			obs.Target.Region, obs.Target.ProviderID, obs.Target.Name, obs.Target.Machine = box.Region, box.Instance, box.Name, worker.Machine
			obs.Provider.Instances[0].Machine = worker.Machine
			obs.OwnershipVerified = true
		}
	}
	return obs, nil
}

func (a spotAuthority) observation(
	sample spotSample,
	fresh fleet.Freshness,
	head fleet.CapacitySnapshot,
	id string,
) (fleet.CapacityObservation, error) {
	limit, e1 := strconv.ParseFloat(sample.Limit, 64)
	spent, e2 := strconv.ParseFloat(sample.Spent, 64)
	if e1 != nil || e2 != nil || limit != a.budget || !(spent >= 0) || math.IsInf(spent, 0) {
		return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
	}
	remaining := limit - spent
	obs := fleet.CapacityObservation{
		Slot: a.slot,
		Provider: fleet.Provider{
			Class:           a.Class.Name,
			Launcher:        a.Class.Launcher,
			Freshness:       fresh,
			BudgetRemaining: &remaining,
		},
		Target:           head.Target,
		ThroughRevision:  head.Revision,
		CoveredOperation: id,
		Presence:         fleet.CapacityAbsent,
		SerializedGuard:  true,
		Permission:       fleet.CapacityAuthorized,
		AuthorizedActions: []fleet.CapacityAction{
			fleet.CapacityLaunch,
			fleet.CapacityReplace,
			fleet.CapacityReuse,
			fleet.CapacityRetire,
		},
	}
	if remaining <= 0 {
		obs.Permission = fleet.CapacityDenied
	}
	return sample.occupancy(obs, head.Observation)
}

func (s spotSample) occupancy(
	obs fleet.CapacityObservation, prior *fleet.CapacityObservation,
) (fleet.CapacityObservation, error) {
	seen := make(map[string]bool)
	obs.Occupants = []string{}
	for _, box := range s.Boxes {
		key := box.Region + "/" + box.Instance
		if seen[key] || !spotID.MatchString(box.Instance) || !spotID.MatchString(box.Region) ||
			!spotID.MatchString(box.Name) {
			return fleet.CapacityObservation{}, fleet.ErrCapacityUnavailable
		}
		seen[key] = true
		if box.State == phaseTerminated {
			continue
		}
		obs.Occupants = append(obs.Occupants, key)
		if box.State == "shutting-down" || box.State == "stopping" || box.State == "stopped" {
			obs.SafetyShutdown = true
		}
		obs.Provider.Instances = append(obs.Provider.Instances, box.instance())
		obs.Presence = fleet.CapacityPresent
	}
	if prior != nil {
		for _, key := range prior.Occupants {
			if !seen[key] {
				obs.Occupants = append(obs.Occupants, key)
				obs.Provider.Uncertain = true
			}
		}
	}
	return obs, nil
}

func (box spotBox) instance() fleet.Instance {
	instance := fleet.Instance{
		ID:        box.Name,
		Spot:      box.Market == "spot",
		Pending:   box.State == "pending",
		Uncertain: box.State != stateRunning,
	}
	if price, parseErr := strconv.ParseFloat(box.Price, 64); parseErr == nil && price > 0 && !math.IsInf(price, 0) {
		instance.HourlyUSD = &price
	}
	return instance
}

func (box spotBox) owns(target fleet.CapacityIdentity) bool {
	return box.Region == target.Region && box.Instance == target.ProviderID && box.Name == target.Name &&
		target.Machine.GetIncarnation() == box.Region+"/"+box.Instance
}

func (box spotBox) matches(attempt spotEvent) bool {
	return box.Market == "spot" && box.Token == attempt.Token && box.Instance == attempt.Instance &&
		box.Region == attempt.Region &&
		box.Name == attempt.Name
}

func (s spotSample) byAttempt(attempt spotEvent) []spotBox {
	var found []spotBox
	for _, box := range s.Boxes {
		if box.Token == attempt.Token || (box.Region == attempt.Region && box.Instance == attempt.Instance) {
			found = append(found, box)
		}
	}
	return found
}

func (s spotSample) correlate(attempts []spotEvent) (spotBox, bool) {
	var result spotBox
	for _, attempt := range attempts {
		found := s.byAttempt(attempt)
		if attempt.Phase == phaseRefused && len(found) == 0 {
			continue
		}
		if len(found) != 1 {
			return spotBox{}, false
		}
		box := found[0]
		if !box.matches(attempt) {
			return spotBox{}, false
		}
		switch attempt.Phase {
		case phaseTerminated:
			if box.State != phaseTerminated {
				return spotBox{}, false
			}
		case phaseReady:
			result = box
		default:
			return spotBox{}, false
		}
	}
	return result, result.Instance != ""
}

func (a spotAuthority) VerifyDestroyed(
	ctx context.Context,
	machine *fleetv1.FleetMachine,
) (fleettransport.Destruction, error) {
	var none fleettransport.Destruction
	history, err := a.Journal.ReadCapacity(ctx, a.slot)
	if err != nil || len(history.Entries) == 0 {
		return none, fleet.ErrCapacityUnavailable
	}
	for _, id := range history.Entries[len(history.Entries)-1].After.Fenced {
		if !proto.Equal(id.Machine, machine) {
			continue
		}
		events, readErr := a.operation(ctx, id.LaunchID, "launch")
		attempts, ok := launchAttempts(events)
		if readErr != nil || !ok {
			return none, fleet.ErrCapacityUnavailable
		}
		sample, fresh, sampleErr := a.sample(ctx)
		box, verified := sample.correlate(attempts)
		if sampleErr != nil || !verified || box.State != phaseTerminated || !box.owns(id) {
			return none, fleet.ErrCapacityUnavailable
		}
		data, encodeErr := json.Marshal(box)
		if encodeErr != nil {
			return none, fleet.ErrCapacityUnavailable
		}
		return fleettransport.Destruction{
			Machine:   proto.CloneOf(machine),
			Freshness: fresh,
			Evidence: &fleetv1.FleetEvidence{
				ArtifactId: "ec2/" + box.Region + "/" + box.Instance,
				Sha256:     fmt.Sprintf("%x", sha256.Sum256(data)),
				SizeBytes:  int64(len(data)),
			},
		}, nil
	}
	return none, fleet.ErrCapacityUnavailable
}

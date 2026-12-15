package fleet

import (
	"context"
	"reflect"
	"time"
)

// ClientProcess identifies the node's kernel-observed Unix peer across reconnects.
type ClientProcess struct {
	Host        string `json:"host"`
	MachineID   string `json:"machineId"`
	Incarnation string `json:"incarnation"`
	BootID      string `json:"bootId"`
	UID         uint32 `json:"uid"`
	PID         int    `json:"pid"`
	Start       int64  `json:"start"`
}

// ClientLease is a durable selector, never a credential. Work hashes the
// entire Acquire body except the separately checked reclaim grant.
type ClientLease struct {
	Process   ClientProcess `json:"process"`
	Directory string        `json:"directory"`
	Work      string        `json:"work"`
}

// Valid checks that all durable selectors are present.
func (l ClientLease) Valid() bool {
	p := l.Process
	return p.Host != "" && p.MachineID != "" && p.Incarnation != "" && p.BootID != "" && p.PID > 0 && p.Start > 0 &&
		l.Directory != "" && l.Work != ""
}

// ClientAdmission pins one consumed assertion to the controller's independent
// resolution. Connection and assertion IDs expire with the node session.
type ClientAdmission struct {
	Lease                          ClientLease
	Connection, Assertion, GrantID string
	AfterStop                      bool
	// Body is the immutable, stream-scoped Acquire message. Never persist it.
	Body string `json:"-"`
}

// ClientAuthority is private to the controller. Every read must recheck
// the live admission and installed policy. Pack applies shared hard checks
// and outstanding charges to this client alone, without granting worker reach.
type ClientAuthority struct {
	Bind       func(context.Context, ClientAdmission, Binding) (Binder, error)
	Inventory  func(context.Context, ClientAdmission, Binding, time.Time) (InventoryVersion, error)
	CheckLocal func(ClientAdmission, Candidate, []Allocation) (Check, Allocation)
	BeforeUse  func(context.Context, ClientAdmission, Binding, Use) error
}

// Complete reports whether all controller checks are installed.
func (a ClientAuthority) Complete() bool {
	return a.Bind != nil && a.Inventory != nil && a.CheckLocal != nil && a.BeforeUse != nil
}

// Pack rejects substitutions before consulting the client-only constraints.
func (a ClientAuthority) Pack(admission ClientAdmission, candidate Candidate, active []Allocation) (Check, Allocation) {
	p := admission.Lease.Process
	if !a.Complete() || !admission.Lease.Valid() || admission.Connection == "" || admission.Assertion == "" ||
		candidate.RequestID == "" || candidate.RouteID == "" || len(candidate.DeviceIDs) != 0 ||
		candidate.Origin.GetMachineId() != p.MachineID || candidate.Origin.GetIncarnation() != p.Incarnation ||
		candidate.Destination.GetMachineId() != p.MachineID || candidate.Destination.GetIncarnation() != p.Incarnation {
		return Check{
			Findings: []Diagnostic{
				{Code: "client-route", Field: "destination", Summary: "Client requires its authenticated origin."},
			},
		}, Allocation{}
	}
	return a.CheckLocal(admission, candidate, active)
}

// PackClient uses the authenticated PC as its own execution site. No class
// membership, worker credentials or provider authority are conferred.
func (Constraints) PackClient(admission ClientAdmission, candidate Candidate, active []Allocation) (Check, Allocation) {
	eval := evaluation{Candidate: candidate}
	host := eval.authority(candidate.Origin, "origin")
	peer := admission.Lease.Process
	if !host.clientOrigin(peer) || !admission.Lease.Valid() || admission.Connection == "" ||
		admission.Assertion == "" ||
		!sameMachine(candidate.Origin, candidate.Destination) ||
		len(candidate.DeviceIDs) != 0 ||
		candidate.Inventory.StoreUnavailable {
		eval.deny("client", "origin", "Authenticated local client required.")
	}
	eval.inputs()
	eval.outputs()
	sample := eval.observe(candidate.Inventory.Facts.Origin, host, "origin")
	if candidate.Route != (Route{}) {
		eval.reach(host, host)
		eval.capabilities(sample)
	} else if len(candidate.Profile.Routes) != 0 || candidate.Profile.Locality != LocalityOrigin ||
		candidate.Profile.Toolchain != (Toolchain{}) || !reflect.DeepEqual(candidate.Profile.Capabilities, Capabilities{}) {
		eval.deny("route", "routes", "A configured command requires an authorized local route.")
	}
	eval.exclusive(host, sample)
	eval.totals(host, sample)
	eval.pack(sample, active)
	eval.result.Satisfied = len(eval.result.Findings) == 0
	return eval.result, eval.allocation
}

func (host Authority) clientOrigin(peer ClientProcess) bool {
	return host.Name == peer.Host && host.Machine.GetMachineId() == peer.MachineID &&
		host.Machine.GetIncarnation() == peer.Incarnation && host.BootID == peer.BootID && host.Mapping != "" &&
		host.OriginPC && !host.Controller && host.LaunchedClass == ""
}

package fleet

import (
	"context"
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

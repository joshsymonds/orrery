package fleetinstall

import (
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
)

// PremeasureIdentity names one protected slot generation before any remote
// measurement. It is additive: it carries no worker or project capability,
// and it is never a substitute for the full target that LaunchPin and
// ReadLauncherPin require. Region, instance and name are each correlated
// against the capacity journal and the provider inventory by the
// journal-validation seam; none of them is derived from another.
//
// It is not read from journal records; the journal stays the only record of a
// slot, and this type is built in memory from it.
type PremeasureIdentity struct {
	Slot            string
	Class           string
	Launcher        string
	JournalRevision int64
	Generation      int64
	LaunchOperation string
	Region          string
	Instance        string
	Name            string
}

// premeasureFields lists the identity's members in their canonical order.
func premeasureFields(id *PremeasureIdentity) []jsonField {
	return []jsonField{
		{"Slot", &id.Slot}, {"Class", &id.Class}, {"Launcher", &id.Launcher},
		{"JournalRevision", &id.JournalRevision}, {"Generation", &id.Generation},
		{"LaunchOperation", &id.LaunchOperation}, {"Region", &id.Region},
		{"Instance", &id.Instance}, {"Name", &id.Name},
	}
}

// canonicalJSON is the identity's canonical encoding, the bytes a request carries.
func (id PremeasureIdentity) canonicalJSON() ([]byte, error) {
	return canonicalObject(premeasureFields(&id))
}

// Valid checks the identity's shape. It does not consult the journal or the
// provider; the journal-validation seam refuses a shape-valid identity that
// names another generation.
func (id PremeasureIdentity) Valid() bool {
	return id.Slot != "" && id.Class != "" && launcherName.MatchString(id.Launcher) &&
		id.JournalRevision > 0 && id.Generation > 0 && operationID.MatchString(id.LaunchOperation) &&
		id.Region != "" && id.Instance != "" && launcherName.MatchString(id.Name)
}

// PremeasureObservation is the single equipment reading for one identity. The
// pin is copied by value at construction, so the observation's provenance
// does not change after settlement.
type PremeasureObservation struct {
	Identity    PremeasureIdentity
	Machine     string
	KernelBoot  string
	Incarnation string
	Pin         LaunchPin
	Freshness   fleet.Freshness
}

// Usable reports whether the observation can serve as a destination at now.
// It is a validity check on the reading only: a usable observation still
// needs corroboration before any operational factory consumes it.
func (o PremeasureObservation) Usable(now time.Time) bool {
	return o.Identity.Valid() && o.Machine != "" && o.KernelBoot != "" &&
		o.Incarnation == o.Identity.Region+"/"+o.Identity.Instance &&
		o.Pin.Operation == o.Identity.LaunchOperation && o.Pin.Region == o.Identity.Region &&
		o.Pin.Instance == o.Identity.Instance && o.Pin.Name == o.Identity.Name && o.Pin.Key != "" &&
		o.Freshness.Authenticated && !now.Before(o.Freshness.ObservedAt) && now.Before(o.Freshness.ValidUntil)
}

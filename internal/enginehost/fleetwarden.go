package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/hosts"
)

// FleetChoice is the choice the fleet Warden returns for a class. FleetLaunch launches a machine of the class,
// FleetRetire retires one, FleetWait waits, and FleetTell tells the owner.
type FleetChoice string

// The choices the fleet Warden can return.
const (
	FleetLaunch FleetChoice = "launch"
	FleetRetire FleetChoice = "retire"
	FleetWait   FleetChoice = "wait"
	FleetTell   FleetChoice = "tell"
)

// FleetWardenReturn is what the fleet Warden returns: its Choice, the Class and Instance the choice acts on, its Reason,
// the Tell line the owner reads when the choice is FleetTell, and NextLook, how many seconds to wait before the fleet is
// looked at again.
type FleetWardenReturn struct {
	Choice   FleetChoice `json:"choice"`
	Class    string      `json:"class"`
	Instance string      `json:"instance"`
	Reason   string      `json:"reason"`
	Tell     string      `json:"tell"`
	NextLook int         `json:"nextLook"`
}

// MachineLister lists the machines of a class. List returns the names of the class's machines that its list reports.
type MachineLister interface {
	List(ctx context.Context, class hosts.Class) ([]string, error)
}

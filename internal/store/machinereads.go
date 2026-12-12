package store

import (
	"context"
	"fmt"
	"time"
)

// errMachineReadNotBuilt is the error the machine reads return until they are built.
func errMachineReadNotBuilt(read string) error {
	return fmt.Errorf("%s is not built yet", read)
}

// HostHealthBetween returns the health messages host sent that the controller received in [from, to], oldest first.
// It is not built yet and returns an error saying so.
func (*Store) HostHealthBetween(context.Context, string, time.Time, time.Time) ([]HostHealth, error) {
	return nil, errMachineReadNotBuilt("host health between two times")
}

// InstanceRuns returns the process runs on the machine instance that started in [from, to]. It is not built yet and
// returns an error saying so.
func (*Store) InstanceRuns(context.Context, string, time.Time, time.Time) ([]ProcessRun, error) {
	return nil, errMachineReadNotBuilt("process runs on a machine instance")
}

// GrantRun returns the newest process run recorded under grant, and whether one is. It is not built yet and returns an
// error saying so.
func (*Store) GrantRun(context.Context, string) (ProcessRun, bool, error) {
	return ProcessRun{}, false, errMachineReadNotBuilt("the process run of a grant")
}

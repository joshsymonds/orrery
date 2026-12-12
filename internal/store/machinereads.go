package store

import (
	"context"
	"fmt"
	"time"
)

// notBuilt returns the zero value of T and the error the machine reads return until they are built, which says that
// read is not built yet.
func notBuilt[T any](read string) (T, error) {
	var none T
	return none, fmt.Errorf("%s is not built yet", read)
}

// HostHealthBetween returns the health messages host sent that the controller received in [from, to], oldest first.
// It is not built yet and returns an error saying so.
func (*Store) HostHealthBetween(context.Context, string, time.Time, time.Time) ([]HostHealth, error) {
	return notBuilt[[]HostHealth]("host health between two times")
}

// InstanceRuns returns the process runs on the machine instance that started in [from, to]. It is not built yet and
// returns an error saying so.
func (*Store) InstanceRuns(context.Context, string, time.Time, time.Time) ([]ProcessRun, error) {
	return notBuilt[[]ProcessRun]("process runs on a machine instance")
}

// GrantRun returns the newest process run recorded under grant, and whether one is. It is not built yet and returns an
// error saying so.
func (*Store) GrantRun(context.Context, string) (ProcessRun, bool, error) {
	run, err := notBuilt[ProcessRun]("the process run of a grant")
	return run, false, err
}

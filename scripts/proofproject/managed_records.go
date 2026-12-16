package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewedrecords"
)

// managedMount is the sandbox's reviewed members directory. It is a variable only so tests can point the managed mode
// at a temporary directory instead of the real mount.
var managedMount = "/reports/members"

// managedRecipes are the explicit variable recipes that publish through the reviewed records stream when they run at
// managedMount. Nothing else grants the mode: a profile never does.
var managedRecipes = map[string]bool{
	"proto":     true,
	"generated": true,
	"web":       true,
	"android":   true,
	"claims":    true,
}

// managedMode reports whether one batch publishes its outputs as the single reviewed records stream. It needs both the
// exact managed mount and one of the explicit recipes. Anything else keeps the local one-file-per-output layout.
func managedMode(req Request, recipe proof.Recipe) bool {
	return req.Artifacts == managedMount && managedRecipes[recipe.ID]
}

// openRecords creates the one reviewed records file of a managed batch. The file is exclusive: an existing file, or a
// link to one, is refused and left untouched. It is opened beneath the artifacts root, so it cannot name a path outside.
func openRecords(artifacts *os.Root) (*os.File, error) {
	file, err := artifacts.OpenFile(reviewedrecords.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFile)
	if err != nil {
		return nil, fmt.Errorf("reviewed records: %w", err)
	}
	return file, nil
}

// publish stores one serial output. A managed batch appends it to the records stream under the same name; a local
// batch writes it as its own file.
func (b *batch) publish(name string, data []byte) error {
	if b.records != nil {
		return reviewedrecords.Append(b.records, name, data)
	}
	return b.artifacts.WriteFile(name, data, privateFile)
}

// scratchDir is where a batch makes its temporary work trees. A managed batch never makes them beside its members, so the
// members directory holds only the stream.
func (s *step) scratchDir() string {
	if s.records != nil {
		return os.TempDir()
	}
	return s.req.Artifacts
}

// closeRecords closes a batch's stream. A batch that failed removes the stream, because a stream cut short mid-record is
// not evidence. The removal happens only for a stream this batch created.
func (runner *batch) closeRecords(artifacts *os.Root) error {
	if runner.records == nil {
		return nil
	}
	err := runner.records.Close()
	if runner.err != nil || err != nil {
		err = errors.Join(err, artifacts.Remove(reviewedrecords.Name))
	}
	return err
}

package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewedrecords"
)

// reportsMembers is the sandbox's reviewed members directory. Only a batch whose artifacts are this exact directory can
// take the managed mode; tests pass their own directory explicitly instead.
const reportsMembers = "/reports/members"

// managedRecipe reports whether id is one of the explicit variable recipes that publish through the reviewed records
// stream when they run at the managed mount. Nothing else grants the mode: a profile never does.
func managedRecipe(id string) bool {
	switch id {
	case protoRecipe, generatedRecipe, webName, androidName, "claims":
		return true
	}
	return false
}

// managedMode reports whether one batch publishes its outputs as the single reviewed records stream. It needs both the
// exact mount and one of the explicit recipes. Anything else keeps the local one-file-per-output layout.
func managedMode(req Request, recipe proof.Recipe, mount string) bool {
	return req.Artifacts == mount && managedRecipe(recipe.ID)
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
		if err := reviewedrecords.Append(b.records, name, data); err != nil {
			return fmt.Errorf("reviewed records %s: %w", name, err)
		}
		return nil
	}
	if err := b.artifacts.WriteFile(name, data, privateFile); err != nil {
		return fmt.Errorf("output %s: %w", name, err)
	}
	return nil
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
func (b *batch) closeRecords(artifacts *os.Root) error {
	if b.records == nil {
		return nil
	}
	err := b.records.Close()
	if b.err != nil || err != nil {
		err = errors.Join(err, artifacts.Remove(reviewedrecords.Name))
	}
	return err
}

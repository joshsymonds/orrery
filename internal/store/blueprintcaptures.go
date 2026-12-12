package store

import (
	"context"
	"fmt"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// PutCaptures stores design's captures, in one write. It replaces the captures the design held: a capture left out of
// captures is gone. A capture id that repeats in the design fails the write, and the write leaves the stored captures as
// they were.
func (s *Store) PutCaptures(ctx context.Context, design string, captures []*orreryv1.Capture) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeleteBlueprintCaptures(ctx, design); err != nil {
			return fmt.Errorf("delete captures of design %s: %w", design, err)
		}
		for _, capture := range captures {
			if err := queries.InsertBlueprintCapture(ctx, sqlcgen.InsertBlueprintCaptureParams{
				Design: design, ID: capture.GetId(), Kind: int64(capture.GetKind()), Epic: capture.GetEpic(),
				Ordinal: int64(capture.GetOrdinal()), CommitSha: capture.GetCommit(), Time: capture.GetTime(),
			}); err != nil {
				return fmt.Errorf("insert capture %s of design %s: %w", capture.GetId(), design, err)
			}
		}
		return nil
	})
}

// Captures returns design's captures as PutCaptures stored them, in the order they were taken. A design with no captures
// has none.
func (s *Store) Captures(ctx context.Context, design string) ([]*orreryv1.Capture, error) {
	var captures []*orreryv1.Capture
	err := readEngineTx(ctx, s.read.DB, func(queries *sqlcgen.Queries) error {
		var readErr error
		captures, readErr = readBlueprintCaptures(ctx, queries, design)
		return readErr
	})
	return captures, err
}

// readBlueprintCaptures returns design's captures read with queries, in the order they were taken.
func readBlueprintCaptures(ctx context.Context, queries *sqlcgen.Queries, design string) ([]*orreryv1.Capture, error) {
	rows, err := queries.ListBlueprintCaptures(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list captures of design %s: %w", design, err)
	}
	captures := make([]*orreryv1.Capture, 0, len(rows))
	for _, row := range rows {
		kind, kindInRange := int32Of(row.Kind)
		ordinal, ordinalInRange := int32Of(row.Ordinal)
		if !kindInRange || !ordinalInRange {
			return nil, fmt.Errorf("capture %s of design %s holds a kind or ordinal outside the range of int32",
				row.ID, design)
		}
		captures = append(captures, &orreryv1.Capture{
			Id: row.ID, Kind: orreryv1.CaptureKind(kind), Epic: row.Epic, Ordinal: ordinal, Commit: row.CommitSha,
			Time: row.Time,
		})
	}
	return captures, nil
}

// PutDiffs stores design's diffs, in one write. It replaces the diffs the design held: a diff left out of diffs, with its
// changed regions and their restyled marks, is gone. A diff that repeats a capture and sheet, or a changed region that
// repeats within its diff, fails the write, and the write leaves the stored diffs as they were.
func (s *Store) PutDiffs(ctx context.Context, design string, diffs []*orreryv1.Diff) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := deleteBlueprintDiffs(ctx, queries, design); err != nil {
			return err
		}
		for _, diff := range diffs {
			if err := putBlueprintDiff(ctx, queries, design, diff); err != nil {
				return err
			}
		}
		return nil
	})
}

// deleteBlueprintDiffs removes every row of design's diffs: their restyled marks, the epics of their changes, their changed
// regions and the diffs themselves.
func deleteBlueprintDiffs(ctx context.Context, queries *sqlcgen.Queries, design string) error {
	for _, step := range []struct {
		name   string
		delete func(context.Context, string) error
	}{
		{"restyled marks", queries.DeleteBlueprintRestyled},
		{"change epics", queries.DeleteBlueprintDiffChangeEpics},
		{"changed regions", queries.DeleteBlueprintDiffChanges},
		{"diffs", queries.DeleteBlueprintDiffs},
	} {
		if err := step.delete(ctx, design); err != nil {
			return fmt.Errorf("delete %s of design %s: %w", step.name, design, err)
		}
	}
	return nil
}

// putBlueprintDiff writes diff of design, with each changed region, the epics that touched it and its restyled mark.
func putBlueprintDiff(ctx context.Context, queries *sqlcgen.Queries, design string, diff *orreryv1.Diff) error {
	capture, sheet := diff.GetCapture(), diff.GetSheet()
	if err := queries.InsertBlueprintDiff(ctx, sqlcgen.InsertBlueprintDiffParams{
		Design: design, Capture: capture, Sheet: sheet,
	}); err != nil {
		return fmt.Errorf("insert diff of sheet %s at capture %s of design %s: %w", sheet, capture, design, err)
	}
	for _, change := range diff.GetChanges() {
		region := change.GetRegion()
		if err := queries.InsertBlueprintDiffChange(ctx, sqlcgen.InsertBlueprintDiffChangeParams{
			Design: design, Capture: capture, Sheet: sheet, Region: region, Merged: boolInt(change.GetMerged()),
		}); err != nil {
			return fmt.Errorf("insert region %s of diff of sheet %s at capture %s of design %s: %w",
				region, sheet, capture, design, err)
		}
		for position, epic := range change.GetEpics() {
			if err := queries.InsertBlueprintDiffChangeEpic(ctx, sqlcgen.InsertBlueprintDiffChangeEpicParams{
				Design: design, Capture: capture, Sheet: sheet, Region: region, Position: int64(position), Epic: epic,
			}); err != nil {
				return fmt.Errorf("insert epic %d of region %s of diff of sheet %s at capture %s of design %s: %w",
					position, region, sheet, capture, design, err)
			}
		}
		if restyled := change.GetRestyled(); restyled != nil {
			if err := queries.InsertBlueprintRestyled(ctx, sqlcgen.InsertBlueprintRestyledParams{
				Design: design, Capture: capture, Sheet: sheet, Region: region,
				BasePictureHash: restyled.GetBasePictureHash(), TipPictureHash: restyled.GetTipPictureHash(),
			}); err != nil {
				return fmt.Errorf(
					"insert restyled mark of region %s of diff of sheet %s at capture %s of design %s: %w",
					region,
					sheet,
					capture,
					design,
					err,
				)
			}
		}
	}
	return nil
}

// Diffs returns design's diffs as PutDiffs stored them, by capture and then sheet. Each diff's changed regions are in key
// order, and each region's epics are in the order they were planned. A design with no diffs has none.
func (s *Store) Diffs(ctx context.Context, design string) ([]*orreryv1.Diff, error) {
	var diffs []*orreryv1.Diff
	err := readEngineTx(ctx, s.read.DB, func(queries *sqlcgen.Queries) error {
		var readErr error
		diffs, readErr = readBlueprintDiffs(ctx, queries, design)
		return readErr
	})
	return diffs, err
}

// blueprintDiffKey names a diff by its capture and its sheet.
type blueprintDiffKey struct {
	capture, sheet string
}

// blueprintChangeKey names a changed region by its capture, its sheet and its key.
type blueprintChangeKey struct {
	capture, sheet, region string
}

// readBlueprintDiffs returns design's diffs read with queries, in the order Diffs returns them.
func readBlueprintDiffs(ctx context.Context, queries *sqlcgen.Queries, design string) ([]*orreryv1.Diff, error) {
	rows, err := queries.ListBlueprintDiffs(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list diffs of design %s: %w", design, err)
	}
	diffs := make([]*orreryv1.Diff, 0, len(rows))
	byDiff := make(map[blueprintDiffKey]*orreryv1.Diff, len(rows))
	for _, row := range rows {
		diff := &orreryv1.Diff{Capture: row.Capture, Sheet: row.Sheet}
		diffs = append(diffs, diff)
		byDiff[blueprintDiffKey{capture: row.Capture, sheet: row.Sheet}] = diff
	}

	changes, err := queries.ListBlueprintDiffChanges(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list changed regions of design %s: %w", design, err)
	}
	byChange := make(map[blueprintChangeKey]*orreryv1.Diff_Change, len(changes))
	for _, row := range changes {
		diff, found := byDiff[blueprintDiffKey{capture: row.Capture, sheet: row.Sheet}]
		if !found {
			return nil, fmt.Errorf("changed region %s of sheet %s at capture %s of design %s has no diff row",
				row.Region, row.Sheet, row.Capture, design)
		}
		change := &orreryv1.Diff_Change{Region: row.Region, Merged: row.Merged != 0}
		diff.Changes = append(diff.Changes, change)
		byChange[blueprintChangeKey{capture: row.Capture, sheet: row.Sheet, region: row.Region}] = change
	}

	epics, err := queries.ListBlueprintDiffChangeEpics(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list epics of changed regions of design %s: %w", design, err)
	}
	for _, row := range epics {
		change, found := byChange[blueprintChangeKey{capture: row.Capture, sheet: row.Sheet, region: row.Region}]
		if !found {
			return nil, fmt.Errorf(
				"epic %s of region %s of sheet %s at capture %s of design %s has no changed region row",
				row.Epic,
				row.Region,
				row.Sheet,
				row.Capture,
				design,
			)
		}
		change.Epics = append(change.Epics, row.Epic)
	}

	restyled, err := queries.ListBlueprintRestyled(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list restyled marks of design %s: %w", design, err)
	}
	for _, row := range restyled {
		change, found := byChange[blueprintChangeKey{capture: row.Capture, sheet: row.Sheet, region: row.Region}]
		if !found {
			return nil, fmt.Errorf(
				"restyled mark of region %s of sheet %s at capture %s of design %s has no changed region row",
				row.Region,
				row.Sheet,
				row.Capture,
				design,
			)
		}
		change.Restyled = &orreryv1.Restyled{BasePictureHash: row.BasePictureHash, TipPictureHash: row.TipPictureHash}
	}
	return diffs, nil
}

// PutVerdicts stores design's verdicts, in one write. It replaces the verdicts the design held: a verdict left out of
// verdicts, with its findings, is gone. A verdict that repeats a pin and capture fails the write, and the write leaves the
// stored verdicts as they were.
func (s *Store) PutVerdicts(ctx context.Context, design string, verdicts []*orreryv1.Verdict) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeleteBlueprintVerdictFindings(ctx, design); err != nil {
			return fmt.Errorf("delete verdict findings of design %s: %w", design, err)
		}
		if err := queries.DeleteBlueprintVerdicts(ctx, design); err != nil {
			return fmt.Errorf("delete verdicts of design %s: %w", design, err)
		}
		for _, verdict := range verdicts {
			if err := putBlueprintVerdict(ctx, queries, design, verdict); err != nil {
				return err
			}
		}
		return nil
	})
}

// putBlueprintVerdict writes verdict of design, with its findings, each at its position.
func putBlueprintVerdict(
	ctx context.Context,
	queries *sqlcgen.Queries,
	design string,
	verdict *orreryv1.Verdict,
) error {
	pin, capture := int64(verdict.GetPin()), verdict.GetCapture()
	if err := queries.InsertBlueprintVerdict(ctx, sqlcgen.InsertBlueprintVerdictParams{
		Design: design, Pin: pin, Capture: capture, Outcome: int64(verdict.GetOutcome()),
	}); err != nil {
		return fmt.Errorf("insert verdict of pin %d at capture %s of design %s: %w", pin, capture, design, err)
	}
	for position, finding := range verdict.GetFindings() {
		if err := queries.InsertBlueprintVerdictFinding(ctx, sqlcgen.InsertBlueprintVerdictFindingParams{
			Design: design, Pin: pin, Capture: capture, Position: int64(position), Claim: finding.GetClaim(),
			Observed: finding.GetObserved(), Material: boolInt(finding.GetMaterial()),
		}); err != nil {
			return fmt.Errorf("insert finding %d of verdict of pin %d at capture %s of design %s: %w",
				position, pin, capture, design, err)
		}
	}
	return nil
}

// Verdicts returns design's verdicts as PutVerdicts stored them, by pin and then capture. Each verdict's findings are in
// the order they were written. A design with no verdicts has none.
func (s *Store) Verdicts(ctx context.Context, design string) ([]*orreryv1.Verdict, error) {
	var verdicts []*orreryv1.Verdict
	err := readEngineTx(ctx, s.read.DB, func(queries *sqlcgen.Queries) error {
		var readErr error
		verdicts, readErr = readBlueprintVerdicts(ctx, queries, design)
		return readErr
	})
	return verdicts, err
}

// blueprintVerdictKey names a verdict by its pin and its capture.
type blueprintVerdictKey struct {
	pin     int64
	capture string
}

// readBlueprintVerdicts returns design's verdicts read with queries, in the order Verdicts returns them.
func readBlueprintVerdicts(ctx context.Context, queries *sqlcgen.Queries, design string) ([]*orreryv1.Verdict, error) {
	rows, err := queries.ListBlueprintVerdicts(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list verdicts of design %s: %w", design, err)
	}
	verdicts := make([]*orreryv1.Verdict, 0, len(rows))
	byKey := make(map[blueprintVerdictKey]*orreryv1.Verdict, len(rows))
	for _, row := range rows {
		pin, pinInRange := int32Of(row.Pin)
		outcome, outcomeInRange := int32Of(row.Outcome)
		if !pinInRange || !outcomeInRange {
			return nil, fmt.Errorf(
				"verdict of pin %d at capture %s of design %s holds a pin or outcome outside the range of int32",
				row.Pin,
				row.Capture,
				design,
			)
		}
		verdict := &orreryv1.Verdict{
			Pin: pin, Capture: row.Capture, Outcome: orreryv1.VerdictOutcome(outcome),
		}
		verdicts = append(verdicts, verdict)
		byKey[blueprintVerdictKey{pin: row.Pin, capture: row.Capture}] = verdict
	}

	findings, err := queries.ListBlueprintVerdictFindings(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list findings of design %s: %w", design, err)
	}
	for _, row := range findings {
		verdict, found := byKey[blueprintVerdictKey{pin: row.Pin, capture: row.Capture}]
		if !found {
			return nil, fmt.Errorf("finding %s of verdict of pin %d at capture %s of design %s has no verdict row",
				row.Claim, row.Pin, row.Capture, design)
		}
		verdict.Findings = append(verdict.Findings, &orreryv1.Verdict_Finding{
			Claim: row.Claim, Observed: row.Observed, Material: row.Material != 0,
		})
	}
	return verdicts, nil
}

// PutLandingSentences stores design's landing sentences, in one write. It replaces the sentences the design held: a
// sentence left out of sentences is gone. An epic and sheet that repeat in the design fail the write, and the write leaves
// the stored sentences as they were.
func (s *Store) PutLandingSentences(ctx context.Context, design string, sentences []*orreryv1.LandingSentence) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeleteBlueprintLandingSentences(ctx, design); err != nil {
			return fmt.Errorf("delete landing sentences of design %s: %w", design, err)
		}
		for _, sentence := range sentences {
			if err := queries.InsertBlueprintLandingSentence(ctx, sqlcgen.InsertBlueprintLandingSentenceParams{
				Design: design, Epic: sentence.GetEpic(), Sheet: sentence.GetSheet(), Will: sentence.GetWill(),
				Did: sentence.GetDid(),
			}); err != nil {
				return fmt.Errorf("insert landing sentence of epic %s on sheet %s of design %s: %w",
					sentence.GetEpic(), sentence.GetSheet(), design, err)
			}
		}
		return nil
	})
}

// LandingSentences returns design's landing sentences as PutLandingSentences stored them, by epic and then sheet. A design
// with no landing sentences has none.
func (s *Store) LandingSentences(ctx context.Context, design string) ([]*orreryv1.LandingSentence, error) {
	var sentences []*orreryv1.LandingSentence
	err := readEngineTx(ctx, s.read.DB, func(queries *sqlcgen.Queries) error {
		var readErr error
		sentences, readErr = readBlueprintLandingSentences(ctx, queries, design)
		return readErr
	})
	return sentences, err
}

// readBlueprintLandingSentences returns design's landing sentences read with queries, in the order LandingSentences
// returns them.
func readBlueprintLandingSentences(
	ctx context.Context,
	queries *sqlcgen.Queries,
	design string,
) ([]*orreryv1.LandingSentence, error) {
	rows, err := queries.ListBlueprintLandingSentences(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list landing sentences of design %s: %w", design, err)
	}
	sentences := make([]*orreryv1.LandingSentence, 0, len(rows))
	for _, row := range rows {
		sentences = append(sentences, &orreryv1.LandingSentence{
			Epic: row.Epic, Sheet: row.Sheet, Will: row.Will, Did: row.Did,
		})
	}
	return sentences, nil
}

// PutStrays stores design's strays, in one write. It replaces the strays the design held: a stray left out of strays is
// gone. The strays are numbered by their place in strays, so a stray keeps its place among the others it was written with.
func (s *Store) PutStrays(ctx context.Context, design string, strays []*orreryv1.Stray) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeleteBlueprintStrays(ctx, design); err != nil {
			return fmt.Errorf("delete strays of design %s: %w", design, err)
		}
		for position, stray := range strays {
			if err := queries.InsertBlueprintStray(ctx, sqlcgen.InsertBlueprintStrayParams{
				Design: design, Position: int64(position), What: stray.GetWhat(), Epic: stray.GetEpic(),
				RaisedToOwner: boolInt(stray.GetRaisedToOwner()), PlannerReason: stray.GetPlannerReason(),
			}); err != nil {
				return fmt.Errorf("insert stray %d of design %s: %w", position, design, err)
			}
		}
		return nil
	})
}

// Strays returns design's strays as PutStrays stored them, in the order they were written. A design with no strays has
// none.
func (s *Store) Strays(ctx context.Context, design string) ([]*orreryv1.Stray, error) {
	var strays []*orreryv1.Stray
	err := readEngineTx(ctx, s.read.DB, func(queries *sqlcgen.Queries) error {
		var readErr error
		strays, readErr = readBlueprintStrays(ctx, queries, design)
		return readErr
	})
	return strays, err
}

// readBlueprintStrays returns design's strays read with queries, in the order they were written.
func readBlueprintStrays(ctx context.Context, queries *sqlcgen.Queries, design string) ([]*orreryv1.Stray, error) {
	rows, err := queries.ListBlueprintStrays(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list strays of design %s: %w", design, err)
	}
	strays := make([]*orreryv1.Stray, 0, len(rows))
	for _, row := range rows {
		strays = append(strays, &orreryv1.Stray{
			What: row.What, Epic: row.Epic, RaisedToOwner: row.RaisedToOwner != 0,
			PlannerReason: row.PlannerReason,
		})
	}
	return strays, nil
}

// BlueprintRecord returns design's whole blueprint record as the store holds it: its sheets with their revisions and
// regions, its pins, captures, diffs, verdicts, landing sentences and strays. Every part is read in one read, so the parts
// agree with one another. A design with nothing stored has an empty record of its own.
func (s *Store) BlueprintRecord(ctx context.Context, design string) (*orreryv1.BlueprintRecord, error) {
	record := &orreryv1.BlueprintRecord{Design: design}
	err := readEngineDBTx(ctx, s.read.DB, func(db sqlcgen.DBTX) error {
		queries := sqlcgen.New(db)
		var readErr error
		if record.Sheets, readErr = readBlueprintSheets(ctx, queries, design); readErr != nil {
			return readErr
		}
		if record.Pins, readErr = readBlueprintPins(ctx, db, design); readErr != nil {
			return readErr
		}
		if record.Captures, readErr = readBlueprintCaptures(ctx, queries, design); readErr != nil {
			return readErr
		}
		if record.Diffs, readErr = readBlueprintDiffs(ctx, queries, design); readErr != nil {
			return readErr
		}
		if record.Verdicts, readErr = readBlueprintVerdicts(ctx, queries, design); readErr != nil {
			return readErr
		}
		if record.LandingSentences, readErr = readBlueprintLandingSentences(ctx, queries, design); readErr != nil {
			return readErr
		}
		record.Strays, readErr = readBlueprintStrays(ctx, queries, design)
		return readErr
	})
	if err != nil {
		return nil, err
	}
	return record, nil
}

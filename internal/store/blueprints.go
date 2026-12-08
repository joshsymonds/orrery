package store

import (
	"context"
	"fmt"
	"math"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// PutSheets stores design's sheets, as the blueprint record of the design, in one write. It replaces the sheets the design
// held: each sheet's capture ref, revisions and regions are written as sheet gives them, and a sheet left out of sheets,
// with its revisions and regions, is gone. The design's pins are not touched (see PutPins). A sheet id that repeats in the
// design, or a revision number or a region key that repeats in its sheet, fails the write, and the write leaves the
// stored sheets as they were.
func (s *Store) PutSheets(ctx context.Context, design string, sheets []*orreryv1.Sheet) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := deleteBlueprintSheets(ctx, queries, design); err != nil {
			return err
		}
		for _, sheet := range sheets {
			if err := putBlueprintSheet(ctx, queries, design, sheet); err != nil {
				return err
			}
		}
		return nil
	})
}

// deleteBlueprintSheets removes every row of design's sheets: its sheets, capture refs, revisions, judge notes, regions and
// the epics its regions name.
func deleteBlueprintSheets(ctx context.Context, queries *sqlcgen.Queries, design string) error {
	for _, step := range []struct {
		name   string
		delete func(context.Context, string) error
	}{
		{"region epics", queries.DeleteBlueprintRegionEpics},
		{"regions", queries.DeleteBlueprintRegions},
		{"judge notes", queries.DeleteBlueprintJudgeNotes},
		{"revisions", queries.DeleteBlueprintRevisions},
		{"capture lists", queries.DeleteBlueprintCaptureLists},
		{"sheets", queries.DeleteBlueprintSheets},
	} {
		if err := step.delete(ctx, design); err != nil {
			return fmt.Errorf("delete %s of design %s: %w", step.name, design, err)
		}
	}
	return nil
}

// putBlueprintSheet writes sheet of design, with its capture ref, its revisions and its regions. A drawn sheet with no
// capture ref stores no artifact kind, so its capture ref reads back as none.
func putBlueprintSheet(ctx context.Context, queries *sqlcgen.Queries, design string, sheet *orreryv1.Sheet) error {
	ref := sheet.GetCaptureRef()
	var artifactKind any
	if ref != nil {
		artifactKind = ref.GetArtifactKind()
	}
	if err := queries.InsertBlueprintSheet(ctx, sqlcgen.InsertBlueprintSheetParams{
		Design: design, ID: sheet.GetId(), Kind: sheet.GetKind(), Family: int64(sheet.GetFamily()),
		Name: sheet.GetName(), SideEffect: boolInt(sheet.GetSideEffect()), Captured: boolInt(sheet.GetCaptured()),
		CaptureArtifactKind: artifactKind,
	}); err != nil {
		return fmt.Errorf("insert sheet %s of design %s: %w", sheet.GetId(), design, err)
	}
	if ref != nil {
		if err := putCaptureList(
			ctx,
			queries,
			design,
			sheet.GetId(),
			"harness_paths",
			ref.GetHarnessPaths(),
		); err != nil {
			return err
		}
		if err := putCaptureList(ctx, queries, design, sheet.GetId(), "argv", ref.GetArgv()); err != nil {
			return err
		}
	}
	for _, revision := range sheet.GetRevisions() {
		if err := putBlueprintRevision(ctx, queries, design, sheet.GetId(), revision); err != nil {
			return err
		}
	}
	for _, region := range sheet.GetRegions() {
		if err := putBlueprintRegion(ctx, queries, design, sheet.GetId(), region); err != nil {
			return err
		}
	}
	return nil
}

// putCaptureList writes the values of one list of a sheet's capture ref, list being 'harness_paths' or 'argv', each at its
// position in values.
func putCaptureList(ctx context.Context, queries *sqlcgen.Queries, design, sheet, list string, values []string) error {
	for position, value := range values {
		if err := queries.InsertBlueprintCaptureList(ctx, sqlcgen.InsertBlueprintCaptureListParams{
			Design: design, Sheet: sheet, List: list, Position: int64(position), Value: value,
		}); err != nil {
			return fmt.Errorf("insert %s %d of sheet %s of design %s: %w", list, position, sheet, design, err)
		}
	}
	return nil
}

// putBlueprintRevision writes revision of sheet of design, with its judge notes, each at its position.
func putBlueprintRevision(
	ctx context.Context, queries *sqlcgen.Queries, design, sheet string, revision *orreryv1.Revision,
) error {
	number := int64(revision.GetNumber())
	if err := queries.InsertBlueprintRevision(ctx, sqlcgen.InsertBlueprintRevisionParams{
		Design: design, Sheet: sheet, Number: number, Sentence: revision.GetSentence(),
		ArtifactHash: revision.GetArtifactHash(), FirstPictureHash: revision.GetFirstPictureHash(),
		FinalPictureHash: revision.GetFinalPictureHash(), WhatChanged: revision.GetWhatChanged(),
		SelfCheck: revision.GetSelfCheck(),
	}); err != nil {
		return fmt.Errorf("insert revision %d of sheet %s of design %s: %w", number, sheet, design, err)
	}
	for position, note := range revision.GetJudgeNotes() {
		if err := queries.InsertBlueprintJudgeNote(ctx, sqlcgen.InsertBlueprintJudgeNoteParams{
			Design: design, Sheet: sheet, Number: number, Position: int64(position), What: note.GetWhat(),
			Text: note.GetText(),
		}); err != nil {
			return fmt.Errorf("insert judge note %d of revision %d of sheet %s of design %s: %w",
				position, number, sheet, design, err)
		}
	}
	return nil
}

// putBlueprintRegion writes region of sheet of design, with the epics it plans, each at its position. A region with no
// place stores NULL in its four place columns.
func putBlueprintRegion(
	ctx context.Context, queries *sqlcgen.Queries, design, sheet string, region *orreryv1.Region,
) error {
	params := sqlcgen.InsertBlueprintRegionParams{
		Design: design, Sheet: sheet, Region: region.GetKey(), Text: region.GetText(),
		Disposition: int64(region.GetDisposition()), WontBuildWhy: region.GetWontBuildWhy(),
		HowChecked: region.GetCheck(), Unchecked: boolInt(region.GetUnchecked()),
	}
	if place := region.GetPlace(); place != nil {
		params.PlaceX, params.PlaceY = place.GetX(), place.GetY()
		params.PlaceWidth, params.PlaceHeight = place.GetWidth(), place.GetHeight()
	}
	if err := queries.InsertBlueprintRegion(ctx, params); err != nil {
		return fmt.Errorf("insert region %s of sheet %s of design %s: %w", region.GetKey(), sheet, design, err)
	}
	for position, epic := range region.GetEpics() {
		if err := queries.InsertBlueprintRegionEpic(ctx, sqlcgen.InsertBlueprintRegionEpicParams{
			Design: design, Sheet: sheet, Region: region.GetKey(), Position: int64(position), Epic: epic,
		}); err != nil {
			return fmt.Errorf("insert epic %d of region %s of sheet %s of design %s: %w",
				position, region.GetKey(), sheet, design, err)
		}
	}
	return nil
}

// Sheets returns design's sheets as PutSheets stored them, in id order. Each sheet has its capture ref, if it has one, its
// revisions in number order, and its regions in key order. A design with no sheets has none.
func (s *Store) Sheets(ctx context.Context, design string) ([]*orreryv1.Sheet, error) {
	var sheets []*orreryv1.Sheet
	err := readEngineTx(ctx, s.read.DB, func(queries *sqlcgen.Queries) error {
		var readErr error
		sheets, readErr = readBlueprintSheets(ctx, queries, design)
		return readErr
	})
	return sheets, err
}

// readBlueprintSheets returns design's sheets with their children, read with queries, in the order Sheets returns them.
// Each child list is read in the order of its key, so the children of a sheet come back in the order they were written.
func readBlueprintSheets(ctx context.Context, queries *sqlcgen.Queries, design string) ([]*orreryv1.Sheet, error) {
	rows, err := queries.ListBlueprintSheets(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list sheets of design %s: %w", design, err)
	}
	sheets := make([]*orreryv1.Sheet, 0, len(rows))
	byID := make(map[string]*orreryv1.Sheet, len(rows))
	for _, row := range rows {
		family, inRange := int32Of(row.Family)
		if !inRange {
			return nil, fmt.Errorf("family %d of sheet %s of design %s is outside the range of int32",
				row.Family, row.ID, design)
		}
		sheet := &orreryv1.Sheet{
			Id: row.ID, Kind: row.Kind, Family: orreryv1.SheetFamily(family), Name: row.Name,
			SideEffect: row.SideEffect != 0, Captured: row.Captured != 0,
		}
		if row.CaptureArtifactKind != nil {
			kind, isText := row.CaptureArtifactKind.(string)
			if !isText {
				return nil, fmt.Errorf("artifact kind of sheet %s of design %s is %T, not text",
					row.ID, design, row.CaptureArtifactKind)
			}
			sheet.CaptureRef = &orreryv1.CaptureRef{ArtifactKind: kind}
		}
		sheets = append(sheets, sheet)
		byID[row.ID] = sheet
	}
	err = readCaptureLists(ctx, queries, design, byID)
	if err != nil {
		return nil, err
	}
	err = readRevisions(ctx, queries, design, byID)
	if err != nil {
		return nil, err
	}
	err = readRegions(ctx, queries, design, byID)
	if err != nil {
		return nil, err
	}
	return sheets, nil
}

// int32Of returns v as the int32 a proto field holds, and whether v is in that range. A stored value outside it is not one
// the store writes from an int32 field.
func int32Of(v int64) (int32, bool) {
	if v < math.MinInt32 || v > math.MaxInt32 {
		return 0, false
	}
	return int32(v), true
}

// readCaptureLists adds the harness paths and argv of each sheet's capture ref, in position order.
func readCaptureLists(
	ctx context.Context,
	queries *sqlcgen.Queries,
	design string,
	byID map[string]*orreryv1.Sheet,
) error {
	rows, err := queries.ListBlueprintCaptureLists(ctx, design)
	if err != nil {
		return fmt.Errorf("list capture lists of design %s: %w", design, err)
	}
	for _, row := range rows {
		sheet, found := byID[row.Sheet]
		if !found {
			return fmt.Errorf("capture list %s of sheet %s of design %s has no sheet row", row.List, row.Sheet, design)
		}
		if sheet.CaptureRef == nil {
			return fmt.Errorf(
				"capture list %s of sheet %s of design %s has no capture ref",
				row.List,
				row.Sheet,
				design,
			)
		}
		switch row.List {
		case "harness_paths":
			sheet.CaptureRef.HarnessPaths = append(sheet.CaptureRef.HarnessPaths, row.Value)
		case "argv":
			sheet.CaptureRef.Argv = append(sheet.CaptureRef.Argv, row.Value)
		default:
			return fmt.Errorf("capture list %s of sheet %s of design %s is unknown", row.List, row.Sheet, design)
		}
	}
	return nil
}

// blueprintRevisionKey names a revision by its sheet and its number.
type blueprintRevisionKey struct {
	sheet  string
	number int64
}

// readRevisions adds each sheet's revisions, in number order, and the judge notes of each revision, in position order.
func readRevisions(
	ctx context.Context,
	queries *sqlcgen.Queries,
	design string,
	byID map[string]*orreryv1.Sheet,
) error {
	rows, err := queries.ListBlueprintRevisions(ctx, design)
	if err != nil {
		return fmt.Errorf("list revisions of design %s: %w", design, err)
	}
	revisions := make(map[blueprintRevisionKey]*orreryv1.Revision, len(rows))
	for _, row := range rows {
		sheet, found := byID[row.Sheet]
		if !found {
			return fmt.Errorf("revision %d of sheet %s of design %s has no sheet row", row.Number, row.Sheet, design)
		}
		number, inRange := int32Of(row.Number)
		if !inRange {
			return fmt.Errorf("number %d of a revision of sheet %s of design %s is outside the range of int32",
				row.Number, row.Sheet, design)
		}
		revision := &orreryv1.Revision{
			Number: number, Sentence: row.Sentence, ArtifactHash: row.ArtifactHash,
			FirstPictureHash: row.FirstPictureHash, FinalPictureHash: row.FinalPictureHash,
			WhatChanged: row.WhatChanged, SelfCheck: row.SelfCheck,
		}
		sheet.Revisions = append(sheet.Revisions, revision)
		revisions[blueprintRevisionKey{sheet: row.Sheet, number: row.Number}] = revision
	}
	notes, err := queries.ListBlueprintJudgeNotes(ctx, design)
	if err != nil {
		return fmt.Errorf("list judge notes of design %s: %w", design, err)
	}
	for _, note := range notes {
		revision, found := revisions[blueprintRevisionKey{sheet: note.Sheet, number: note.Number}]
		if !found {
			return fmt.Errorf("judge note of revision %d of sheet %s of design %s has no revision row",
				note.Number, note.Sheet, design)
		}
		revision.JudgeNotes = append(
			revision.JudgeNotes,
			&orreryv1.Revision_JudgeNote{What: note.What, Text: note.Text},
		)
	}
	return nil
}

// blueprintRegionKey names a region by its sheet and its key.
type blueprintRegionKey struct {
	sheet, region string
}

// readRegions adds each sheet's regions, in key order, and the epics each region plans, in position order.
func readRegions(ctx context.Context, queries *sqlcgen.Queries, design string, byID map[string]*orreryv1.Sheet) error {
	rows, err := queries.ListBlueprintRegions(ctx, design)
	if err != nil {
		return fmt.Errorf("list regions of design %s: %w", design, err)
	}
	regions := make(map[blueprintRegionKey]*orreryv1.Region, len(rows))
	for _, row := range rows {
		sheet, found := byID[row.Sheet]
		if !found {
			return fmt.Errorf("region %s of sheet %s of design %s has no sheet row", row.Region, row.Sheet, design)
		}
		disposition, inRange := int32Of(row.Disposition)
		if !inRange {
			return fmt.Errorf("disposition %d of region %s of sheet %s of design %s is outside the range of int32",
				row.Disposition, row.Region, row.Sheet, design)
		}
		place, placed, placeErr := regionPlace(row.PlaceX, row.PlaceY, row.PlaceWidth, row.PlaceHeight)
		if placeErr != nil {
			return fmt.Errorf(
				"place of region %s of sheet %s of design %s: %w",
				row.Region,
				row.Sheet,
				design,
				placeErr,
			)
		}
		region := &orreryv1.Region{
			Key: row.Region, Text: row.Text, Disposition: orreryv1.RegionDisposition(disposition),
			WontBuildWhy: row.WontBuildWhy, Check: row.HowChecked, Unchecked: row.Unchecked != 0,
		}
		if placed {
			region.Place = place
		}
		sheet.Regions = append(sheet.Regions, region)
		regions[blueprintRegionKey{sheet: row.Sheet, region: row.Region}] = region
	}
	epics, err := queries.ListBlueprintRegionEpics(ctx, design)
	if err != nil {
		return fmt.Errorf("list epics of regions of design %s: %w", design, err)
	}
	for _, row := range epics {
		region, found := regions[blueprintRegionKey{sheet: row.Sheet, region: row.Region}]
		if !found {
			return fmt.Errorf("epic %s of region %s of sheet %s of design %s has no region row",
				row.Epic, row.Region, row.Sheet, design)
		}
		region.Epics = append(region.Epics, row.Epic)
	}
	return nil
}

// regionPlace returns the place of a region from its four place columns, and whether it has one. The columns are NULL
// together for a region drawn from text, and a region with a place has all four.
func regionPlace(x, y, width, height any) (*orreryv1.Region_Place, bool, error) {
	if x == nil && y == nil && width == nil && height == nil {
		return nil, false, nil
	}
	var coords [4]float64
	for i, column := range [4]any{x, y, width, height} {
		value, ok := column.(float64)
		if !ok {
			return nil, false, fmt.Errorf("place column %d is %v, not set with the others", i, column)
		}
		coords[i] = value
	}
	return &orreryv1.Region_Place{X: coords[0], Y: coords[1], Width: coords[2], Height: coords[3]}, true, nil
}

// PutPins stores design's pins, in one write. It replaces the pins the design held: a pin left out of pins is gone. A
// pin number that repeats within the design fails the write, and the write leaves the stored pins as they were.
func (s *Store) PutPins(ctx context.Context, design string, pins []*orreryv1.BlueprintPin) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeleteBlueprintPins(ctx, design); err != nil {
			return fmt.Errorf("delete pins of design %s: %w", design, err)
		}
		for _, pin := range pins {
			if err := queries.InsertBlueprintPin(ctx, sqlcgen.InsertBlueprintPinParams{
				Design: design, Number: int64(pin.GetNumber()), Sheet: pin.GetSheet(), Region: pin.GetRegion(),
				Words: pin.GetWords(), Requirement: pin.GetRequirement(), Epic: pin.GetEpic(),
				MovedAtRevision: int64(pin.GetMovedAtRevision()),
			}); err != nil {
				return fmt.Errorf("insert pin %d of design %s: %w", pin.GetNumber(), design, err)
			}
		}
		return nil
	})
}

// Pins returns design's pins as PutPins stored them, in number order. A design with no pins has none.
func (s *Store) Pins(ctx context.Context, design string) ([]*orreryv1.BlueprintPin, error) {
	var pins []*orreryv1.BlueprintPin
	err := readEngineTx(ctx, s.read.DB, func(queries *sqlcgen.Queries) error {
		var readErr error
		pins, readErr = readBlueprintPins(ctx, queries, design)
		return readErr
	})
	return pins, err
}

// readBlueprintPins returns design's pins read with queries, in number order.
func readBlueprintPins(ctx context.Context, queries *sqlcgen.Queries, design string) ([]*orreryv1.BlueprintPin, error) {
	rows, err := queries.ListBlueprintPins(ctx, design)
	if err != nil {
		return nil, fmt.Errorf("list pins of design %s: %w", design, err)
	}
	pins := make([]*orreryv1.BlueprintPin, 0, len(rows))
	for _, row := range rows {
		number, numberInRange := int32Of(row.Number)
		moved, movedInRange := int32Of(row.MovedAtRevision)
		if !numberInRange || !movedInRange {
			return nil, fmt.Errorf("pin %d of design %s holds a number outside the range of int32", row.Number, design)
		}
		pins = append(pins, &orreryv1.BlueprintPin{
			Number: number, Sheet: row.Sheet, Region: row.Region, Words: row.Words,
			Requirement: row.Requirement, Epic: row.Epic, MovedAtRevision: moved,
		})
	}
	return pins, nil
}

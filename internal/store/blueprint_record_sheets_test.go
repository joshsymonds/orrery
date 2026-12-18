package store

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// This file checks the blueprint store methods of blueprints.go against the wireframe's blueprints, web/visual/wireframe/
// round11/alchemy/sheets.js. The design ids, sheet ids, kinds, names, families, captured and side-effect marks, region
// texts and places, dispositions, why and how a region is checked, planned epics, revision sentences that the drawing
// gives, judge notes, pins, words, requirements and moved marks are the wireframe's. What the drawing does not give is
// invented: the artifact and picture hashes, the capture refs, the self-checks the drawing does not give, the sentences of
// revisions it does not give, and the region each pin sits on, since the drawing places a pin by a point, not by a key.

// The wireframe's designs, and the epics the blueprints name.
const (
	blueprintPlanet   = "cf-planet"
	blueprintHosts    = "hosts-push"
	blueprintAccounts = "accounts-round9"

	blueprintEngine       = "host-engine-work"
	blueprintProtocol     = "host-protocol"
	blueprintPane         = "host-pane-work"
	blueprintOfflineDroid = "hosts-offline-android"
	blueprintHead         = "accounts-round9-web-head"
)

// blueprintDesign is one design and its sheets, as the wireframe draws them.
type blueprintDesign struct {
	id     string
	sheets []*orreryv1.Sheet
}

// blueprintPins is one design and its pins.
type blueprintPins struct {
	id   string
	pins []*orreryv1.BlueprintPin
}

// wireframeBlueprintDesigns returns the sheets of the wireframe's three designs that the tests store, each freshly built.
func wireframeBlueprintDesigns() []blueprintDesign {
	return []blueprintDesign{
		{id: blueprintPlanet, sheets: cfPlanetSheets()},
		{id: blueprintHosts, sheets: hostsPushSheets()},
		{id: blueprintAccounts, sheets: accountsRound9Sheets()},
	}
}

// cfPlanetSheets returns the sheets of the cf-planet design: the planet as surveyed, its row in the sim and the system's
// fingerprint, which has no regions of its own here.
func cfPlanetSheets() []*orreryv1.Sheet {
	return []*orreryv1.Sheet{
		{
			Id: "world", Kind: "world", Family: orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
			Name: "Epsilon Eridani f, as surveyed", Captured: true,
			CaptureRef: &orreryv1.CaptureRef{
				ArtifactKind: "world-picture", HarnessPaths: []string{"src/CommonFrame.Sim/World.cs"},
			},
			// Revision 2 is listed before revision 1, so the store must return the revisions in number order.
			Revisions: []*orreryv1.Revision{
				{
					Number:           2,
					Sentence:         "The planet, as surveyed, with an old impact scar its basin drains into",
					ArtifactHash:     "world-artifact-2",
					FirstPictureHash: "world-first-2",
					FinalPictureHash: "world-final-2",
					WhatChanged:      "The low plain is an old impact scar now, with a broken rim. The basin drains into it.",
					JudgeNotes: []*orreryv1.Revision_JudgeNote{
						{
							What: "Readability",
							Text: "Left of the disc two labels lie on each other: “Outside the ring” and “A thin haze at the limb”.",
						},
						{
							What: "Contrast",
							Text: "The haze is drawn on the disc’s own edge, so it can’t be told from it.",
						},
					},
					SelfCheck: "The haze’s label moved below the others, and the haze is drawn a little outside the disc.",
				},
				{
					Number: 1, Sentence: "The planet, as surveyed, with a low plain", ArtifactHash: "world-artifact-1",
					FirstPictureHash: "world-first-1", FinalPictureHash: "world-final-1",
					SelfCheck: "Drawn from the survey, with the labels as first placed.",
				},
			},
		},
		{
			Id: "row", Kind: "code", Family: orreryv1.SheetFamily_SHEET_FAMILY_SHAPE, Name: "Its row in the sim",
			Captured: true,
			CaptureRef: &orreryv1.CaptureRef{
				ArtifactKind: "code-lines", HarnessPaths: []string{"src/CommonFrame.Sim/World.cs"},
				Argv: []string{"grep", "-n", "EpsilonEridaniPlanets"},
			},
			Revisions: []*orreryv1.Revision{
				{
					Number:           1,
					Sentence:         "The planet’s row, with its orbit and its look filled in",
					ArtifactHash:     "row-artifact-1",
					FirstPictureHash: "row-first-1",
					FinalPictureHash: "row-final-1",
					SelfCheck:        "Read against the sim’s row, line for line.",
				},
			},
		},
		{
			Id: "hash", Kind: "cli", Family: orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
			Name: "The system’s fingerprint changes", SideEffect: true, Captured: true,
			CaptureRef: &orreryv1.CaptureRef{
				ArtifactKind: "command-output", HarnessPaths: []string{"gameplay/golden-advance.script"},
				Argv: []string{"orrery", "golden"},
			},
		},
	}
}

// hostsPushSheets returns the sheets of the hosts-push design, with the regions the wireframe draws for each: text regions
// for the sheets drawn from lines, and place regions for the phone's boxes. A region an epic changes in place is not among
// them, since no disposition describes one.
func hostsPushSheets() []*orreryv1.Sheet {
	return []*orreryv1.Sheet{
		{
			Id: "calls", Kind: "seq", Family: orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
			Name: "Who calls whom, to run work on a host", Captured: true,
			CaptureRef: &orreryv1.CaptureRef{
				ArtifactKind: "call-sequence", HarnessPaths: []string{"internal/fleet"},
				Argv: []string{"go", "test", "./internal/fleet"},
			},
			Regions: []*orreryv1.Region{
				textRegion(
					"result",
					"result",
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintProtocol,
					blueprintEngine,
				),
				textRegion(
					"old.pane",
					"send keys to a pane",
					orreryv1.RegionDisposition_REGION_DISPOSITION_GOES,
					blueprintPane,
				),
				textRegion(
					"report",
					"report: my sessions and status",
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintProtocol,
				),
				textRegion(
					"old.ping",
					"ping, every 5 s",
					orreryv1.RegionDisposition_REGION_DISPOSITION_GOES,
					blueprintEngine,
				),
				textRegion(
					"leave.pane",
					"leave: send to a pane",
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintPane,
				),
				{
					Key: "wont.link", Disposition: orreryv1.RegionDisposition_REGION_DISPOSITION_WONT_BUILD,
					WontBuildWhy: "a session link the controller dials",
					Check:        "checked: not seen in the 4 captured runs",
				},
			},
		},
		{
			Id: "node", Kind: "code", Family: orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
			Name: "What the node and fleet packages offer", Captured: true,
			CaptureRef: &orreryv1.CaptureRef{ArtifactKind: "code-shape", HarnessPaths: []string{"internal/node"}},
			Regions: []*orreryv1.Region{
				textRegion(
					"ping",
					"func (c *Client) Ping(ctx) error",
					orreryv1.RegionDisposition_REGION_DISPOSITION_GOES,
					blueprintEngine,
				),
				textRegion(
					"run",
					"func (a *Agent) Run(ctx) error",
					orreryv1.RegionDisposition_REGION_DISPOSITION_STAYS,
				),
				textRegion(
					"work",
					"type Work struct { ID uint64; Kind Kind }",
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintProtocol,
				),
				textRegion(
					"leave",
					"func (i *Inbox) Leave(host string, w Work) error",
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintProtocol,
				),
				textRegion(
					"heard",
					"func (i *Inbox) Heard(host string) (time.Time, bool)",
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintEngine,
				),
			},
		},
		{
			Id: "unit", Kind: "config", Family: orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
			Name: "The unit that starts a host", Captured: true,
			CaptureRef: &orreryv1.CaptureRef{ArtifactKind: "unit-file", HarnessPaths: []string{"nix/home-manager.nix"}},
			Regions: []*orreryv1.Region{
				textRegion(
					"controller",
					"    --controller ultraviolet \\",
					orreryv1.RegionDisposition_REGION_DISPOSITION_STAYS,
				),
				textRegion(
					"listen",
					"    --listen 0.0.0.0:7717",
					orreryv1.RegionDisposition_REGION_DISPOSITION_GOES,
					blueprintEngine,
				),
				{
					Key: "listen.kept", Text: "    --listen, taken and ignored",
					Disposition:  orreryv1.RegionDisposition_REGION_DISPOSITION_WONT_BUILD,
					WontBuildWhy: "a flag kept for old units",
					Check:        "checked: the word is in none of the 4 captured states",
				},
			},
		},
		{
			Id:       "pools",
			Kind:     "cli",
			Family:   orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
			Name:     "What “orrery pools” prints",
			Captured: true,
			CaptureRef: &orreryv1.CaptureRef{
				ArtifactKind: "command-output", Argv: []string{"orrery", "pools"},
			},
			Regions: []*orreryv1.Region{
				textRegion(
					"gate.heard",
					"  heard 4 s ago",
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintEngine,
				),
				textRegion(
					"gate.1",
					"  gate-1   admitted   granted … just check-changed 1m",
					orreryv1.RegionDisposition_REGION_DISPOSITION_VARIES,
				),
				textRegion(
					"gnomon.ping",
					"  unreachable: ping timed out",
					orreryv1.RegionDisposition_REGION_DISPOSITION_GOES,
					blueprintEngine,
				),
				textRegion(
					"gnomon.quiet",
					"  quiet since 14:02 · 3 waiting in its inbox",
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintEngine,
				),
			},
		},
		{
			Id:       "quiet",
			Kind:     "fault",
			Family:   orreryv1.SheetFamily_SHEET_FAMILY_SCENARIO,
			Name:     "A host goes quiet, then comes back",
			Captured: true,
			CaptureRef: &orreryv1.CaptureRef{
				ArtifactKind: "scenario-timeline",
				HarnessPaths: []string{"internal/enginehost"},
			},
			Regions: []*orreryv1.Region{
				textRegion("fault.stop", "stops answering", orreryv1.RegionDisposition_REGION_DISPOSITION_STAYS),
				textRegion(
					"rest.frozen",
					"frozen: the engine waits on the host",
					orreryv1.RegionDisposition_REGION_DISPOSITION_GOES,
					blueprintProtocol,
				),
				textRegion(
					"ctl.quiet",
					"60 s unheard: quiet",
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintEngine,
				),
			},
		},
		{
			Id: "hostsphone", Kind: "phone", Family: orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
			Name: "Hosts, on the phone",
			Regions: []*orreryv1.Region{
				placedRegion("title", 310, 22, 280, 40, orreryv1.RegionDisposition_REGION_DISPOSITION_STAYS),
				placedRegion(
					"uv.heard",
					310,
					112,
					280,
					30,
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintOfflineDroid,
				),
				placedRegion(
					"gn.down",
					310,
					194,
					280,
					30,
					orreryv1.RegionDisposition_REGION_DISPOSITION_GOES,
					blueprintOfflineDroid,
				),
			},
		},
	}
}

// accountsRound9Sheets returns the sheets of the accounts-round9 design the tests store: the web header, at its second
// revision, and the phone's header, which is drawn only and so has no capture ref.
func accountsRound9Sheets() []*orreryv1.Sheet {
	return []*orreryv1.Sheet{
		{
			Id:       "head",
			Kind:     "web",
			Family:   orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
			Name:     "A conversation’s header, on the web",
			Captured: true,
			CaptureRef: &orreryv1.CaptureRef{
				ArtifactKind: "web-page",
				HarnessPaths: []string{"web/visual"},
				Argv:         []string{"just", "web-page"},
			},
			// Revision 2 is listed before revision 1, so the store must return the revisions in number order.
			Revisions: []*orreryv1.Revision{
				{
					Number:           2,
					Sentence:         "The header with 4 meters: the machine’s cpu, memory, disk and net",
					ArtifactHash:     "head-artifact-2",
					FirstPictureHash: "head-first-2",
					FinalPictureHash: "head-final-2",
					WhatChanged:      "Building 4 meters: cpu, memory, disk and net. Pin 1 changed its words.",
					SelfCheck:        "Each meter reads its own host, and a host that can’t be read shows its name and no meters.",
				},
				{
					Number: 1, Sentence: "The header, as first drawn, with 2 meters", ArtifactHash: "head-artifact-1",
					FirstPictureHash: "head-first-1", FinalPictureHash: "head-final-1",
					SelfCheck: "as first drawn, with 2 meters",
				},
			},
			Regions: []*orreryv1.Region{
				placedRegion("title", 20, 16, 566, 44, orreryv1.RegionDisposition_REGION_DISPOSITION_STAYS),
				placedRegion(
					"title.context",
					592,
					16,
					178,
					44,
					orreryv1.RegionDisposition_REGION_DISPOSITION_GOES,
					blueprintHead,
				),
				placedRegion("title.buttons", 776, 16, 104, 44, orreryv1.RegionDisposition_REGION_DISPOSITION_STAYS),
				placedRegion(
					"machine.cpu",
					222,
					68,
					160,
					42,
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintHead,
				),
				placedRegion(
					"machine.disk",
					564,
					68,
					152,
					42,
					orreryv1.RegionDisposition_REGION_DISPOSITION_COMES,
					blueprintHead,
				),
				{
					Key:          "account.price",
					Place:        &orreryv1.Region_Place{X: 662, Y: 166, Width: 218, Height: 30},
					Disposition:  orreryv1.RegionDisposition_REGION_DISPOSITION_WONT_BUILD,
					WontBuildWhy: "list price, anywhere",
					Check:        "checked: the words are in no captured state",
				},
			},
		},
		{
			Id: "phone", Kind: "phone", Family: orreryv1.SheetFamily_SHEET_FAMILY_SHAPE,
			Name: "A conversation’s header, on the phone",
			Regions: []*orreryv1.Region{
				placedRegion("title", 310, 22, 280, 40, orreryv1.RegionDisposition_REGION_DISPOSITION_STAYS),
				{
					Key:          "machine",
					Place:        &orreryv1.Region_Place{X: 310, Y: 68, Width: 280, Height: 40},
					Disposition:  orreryv1.RegionDisposition_REGION_DISPOSITION_WONT_BUILD,
					WontBuildWhy: "the machine’s meters. The phone keeps them hidden, as today.",
					Check:        "unchecked: nothing captures a phone screen yet",
					Unchecked:    true,
				},
				placedRegion("said", 310, 226, 280, 50, orreryv1.RegionDisposition_REGION_DISPOSITION_STAYS),
			},
		},
	}
}

// textRegion returns a region drawn from text, with the disposition and the epics that plan it.
func textRegion(key, text string, disposition orreryv1.RegionDisposition, epics ...string) *orreryv1.Region {
	return &orreryv1.Region{Key: key, Text: text, Disposition: disposition, Epics: epics}
}

// placedRegion returns a region drawn in a box of the sheet, with the disposition and the epics that plan it.
func placedRegion(
	key string, x, y, width, height float64, disposition orreryv1.RegionDisposition, epics ...string,
) *orreryv1.Region {
	return &orreryv1.Region{
		Key: key, Place: &orreryv1.Region_Place{X: x, Y: y, Width: width, Height: height},
		Disposition: disposition, Epics: epics,
	}
}

// wireframeBlueprintPins returns pins of the wireframe's hosts-push design, numbers 2, 3, 4, 6, 7, 8, 11 and 10 in the order
// the wireframe lists them, and of its accounts-round9 design, numbers 1 and 3. Pin 1 is the drawing's pin 1 at its second
// revision, which moved at revision 2. The drawing's pin 1 at its first revision is not stored, since a design's pin
// numbers are unique. Each pin's region is the region of its sheet that its words name.
func wireframeBlueprintPins() []blueprintPins {
	return []blueprintPins{
		{id: blueprintHosts, pins: []*orreryv1.BlueprintPin{
			{
				Number:      2,
				Sheet:       "calls",
				Region:      "result",
				Words:       "A host that accepts no connection runs a step end to end",
				Requirement: "R1",
				Epic:        blueprintEngine,
			},
			{
				Number:      3,
				Sheet:       "calls",
				Region:      "report",
				Words:       "A host reports, and takes its own work",
				Requirement: "R2",
				Epic:        blueprintProtocol,
			},
			{Number: 4, Sheet: "quiet", Region: "ctl.quiet", Words: "Unheard for 60 s is quiet", Requirement: "R2",
				Epic: blueprintEngine},
			{
				Number:      6,
				Sheet:       "quiet",
				Region:      "rest.frozen",
				Words:       "Nothing else waits on a quiet host",
				Requirement: "R4",
				Epic:        blueprintProtocol,
			},
			{Number: 7, Sheet: "unit", Region: "listen", Words: "The unit passes no --listen", Requirement: "R3",
				Epic: blueprintEngine},
			{Number: 8, Sheet: "pools", Region: "gnomon.quiet", Words: "A quiet host says since when, and what waits",
				Requirement: "R2", Epic: blueprintEngine},
			{Number: 11, Sheet: "hostsphone", Region: "uv.heard", Words: "A quiet host says since when, on the phone",
				Requirement: "R2", Epic: blueprintOfflineDroid},
			{Number: 10, Sheet: "node", Region: "ping", Words: "Ping, Reach and Listen are gone", Requirement: "R3",
				Epic: blueprintEngine},
		}},
		{id: blueprintAccounts, pins: []*orreryv1.BlueprintPin{
			{Number: 1, Sheet: "head", Region: "machine.cpu", Words: "Its own machine’s cpu, memory, disk and net",
				Requirement: "R1", Epic: blueprintHead, MovedAtRevision: 2},
			{
				Number:      3,
				Sheet:       "head",
				Region:      "title.context",
				Words:       "The context meter moves down into the account band",
				Requirement: "R2",
				Epic:        blueprintHead,
			},
		}},
	}
}

// openBlueprintStore opens a store in a fresh file, which migrates it to the newest version. Its slow-call clock is a fake
// clock that does not move, so no test reads the wall clock. The store is closed when the test ends.
func openBlueprintStore(t *testing.T) *Store {
	t.Helper()
	clock := &slowCallClock{now: time.Unix(1796256000, 0)}
	path := filepath.Join(t.TempDir(), "orrery.db")
	seedMigrated(t, path)
	s, err := Open(t.Context(), path, noSync(), withCallClock(clock.Now))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	return s
}

// sheetWithoutRegions returns a copy of sheet with its regions left out and its revisions in number order, which is the
// order Sheets returns them in. The regions are compared by TestBlueprintRecordStoreRegions.
func sheetWithoutRegions(t *testing.T, sheet *orreryv1.Sheet) *orreryv1.Sheet {
	t.Helper()
	clone, ok := proto.Clone(sheet).(*orreryv1.Sheet)
	if !ok {
		t.Fatalf("clone of sheet %s is not a sheet", sheet.GetId())
	}
	clone.Regions = nil
	slices.SortFunc(clone.Revisions, func(a, b *orreryv1.Revision) int {
		return cmp.Compare(a.GetNumber(), b.GetNumber())
	})
	return clone
}

// sortedSheets returns sheets in id order, the order Sheets returns them in, without changing sheets.
func sortedSheets(sheets []*orreryv1.Sheet) []*orreryv1.Sheet {
	return slices.SortedFunc(slices.Values(sheets), func(a, b *orreryv1.Sheet) int {
		return strings.Compare(a.GetId(), b.GetId())
	})
}

// TestBlueprintRecordStoreSheets checks that each design's sheets, with their capture refs and their numbered revisions
// with their judge notes and self-checks, are written and read back equal. The sheets are written in the wireframe's
// order and read back in id order, and the revisions are written out of number order and read back in number order. A
// second PutSheets of a design replaces its sheets, so a sheet left out of it is gone.
func TestBlueprintRecordStoreSheets(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	for _, design := range wireframeBlueprintDesigns() {
		if err := s.PutSheets(ctx, design.id, design.sheets); err != nil {
			t.Fatalf("PutSheets of %s: %v", design.id, err)
		}
		got, err := s.Sheets(ctx, design.id)
		if err != nil {
			t.Fatalf("Sheets of %s: %v", design.id, err)
		}
		want := sortedSheets(design.sheets)
		if len(got) != len(want) {
			t.Fatalf("Sheets of %s = %d sheets, want %d", design.id, len(got), len(want))
		}
		for i := range want {
			g, w := sheetWithoutRegions(t, got[i]), sheetWithoutRegions(t, want[i])
			if !proto.Equal(g, w) {
				t.Errorf("sheet %d of %s = %s, want %s", i, design.id, prototext.Format(g), prototext.Format(w))
			}
		}
	}

	// The design's sheets are replaced: only its row sheet is written, so Sheets returns that one sheet, and the sheets
	// written before it are gone.
	row := cfPlanetSheets()[1]
	if row.GetId() != "row" {
		t.Fatalf("sheet 1 of %s = %s, want row", blueprintPlanet, row.GetId())
	}
	if err := s.PutSheets(ctx, blueprintPlanet, []*orreryv1.Sheet{row}); err != nil {
		t.Fatalf("PutSheets replacing %s: %v", blueprintPlanet, err)
	}
	got, err := s.Sheets(ctx, blueprintPlanet)
	if err != nil {
		t.Fatalf("Sheets of %s after replacing: %v", blueprintPlanet, err)
	}
	if len(got) != 1 || !proto.Equal(sheetWithoutRegions(t, got[0]), sheetWithoutRegions(t, row)) {
		t.Errorf("Sheets of %s after replacing = %v, want only row", blueprintPlanet, got)
	}
}

// TestBlueprintRecordStoreRegions checks that each sheet's regions, drawn in a box or from text, with their dispositions
// and why and how they are checked, and with the epics planned for them, are written and read back equal. The regions are
// written in the wireframe's order and read back in key order, and the epics of a region read back in the order planned.
func TestBlueprintRecordStoreRegions(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	for _, design := range wireframeBlueprintDesigns() {
		if err := s.PutSheets(ctx, design.id, design.sheets); err != nil {
			t.Fatalf("PutSheets of %s: %v", design.id, err)
		}
		got, err := s.Sheets(ctx, design.id)
		if err != nil {
			t.Fatalf("Sheets of %s: %v", design.id, err)
		}
		want := sortedSheets(design.sheets)
		if len(got) != len(want) {
			t.Fatalf("Sheets of %s = %d sheets, want %d", design.id, len(got), len(want))
		}
		for i := range want {
			if got[i].GetId() != want[i].GetId() {
				t.Fatalf("sheet %d of %s = %s, want %s", i, design.id, got[i].GetId(), want[i].GetId())
			}
			wantRegions := slices.SortedFunc(slices.Values(want[i].GetRegions()), func(a, b *orreryv1.Region) int {
				return strings.Compare(a.GetKey(), b.GetKey())
			})
			gotRegions := got[i].GetRegions()
			if len(gotRegions) != len(wantRegions) {
				t.Fatalf(
					"regions of %s/%s = %d, want %d",
					design.id,
					want[i].GetId(),
					len(gotRegions),
					len(wantRegions),
				)
			}
			for j := range wantRegions {
				if !proto.Equal(gotRegions[j], wantRegions[j]) {
					t.Errorf("region %d of %s/%s = %s, want %s", j, design.id, want[i].GetId(),
						prototext.Format(gotRegions[j]), prototext.Format(wantRegions[j]))
				}
			}
		}
	}
}

// TestBlueprintRecordStorePins checks that each design's pins, with the sheet and region each sits on, its words, its
// requirement, its epic and the revision it moved at, are written and read back equal in number order. A second PutPins
// of a design replaces its pins.
func TestBlueprintRecordStorePins(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openBlueprintStore(t)
	for _, design := range wireframeBlueprintPins() {
		if err := s.PutPins(ctx, design.id, design.pins); err != nil {
			t.Fatalf("PutPins of %s: %v", design.id, err)
		}
		got, err := s.Pins(ctx, design.id)
		if err != nil {
			t.Fatalf("Pins of %s: %v", design.id, err)
		}
		want := slices.SortedFunc(slices.Values(design.pins), func(a, b *orreryv1.BlueprintPin) int {
			return cmp.Compare(a.GetNumber(), b.GetNumber())
		})
		if len(got) != len(want) {
			t.Fatalf("Pins of %s = %d pins, want %d", design.id, len(got), len(want))
		}
		for i := range want {
			if !proto.Equal(got[i], want[i]) {
				t.Errorf(
					"pin %d of %s = %s, want %s",
					i,
					design.id,
					prototext.Format(got[i]),
					prototext.Format(want[i]),
				)
			}
		}
	}

	hosts := wireframeBlueprintPins()[0]
	if err := s.PutPins(ctx, blueprintHosts, hosts.pins[:1]); err != nil {
		t.Fatalf("PutPins replacing %s: %v", blueprintHosts, err)
	}
	got, err := s.Pins(ctx, blueprintHosts)
	if err != nil {
		t.Fatalf("Pins of %s after replacing: %v", blueprintHosts, err)
	}
	if len(got) != 1 || !proto.Equal(got[0], hosts.pins[0]) {
		t.Errorf("Pins of %s after replacing = %v, want only pin %d", blueprintHosts, got, hosts.pins[0].GetNumber())
	}
}

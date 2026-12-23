package store

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// listingResultCase is one stored result and the summary a listing reads of it.
type listingResultCase struct {
	name    string
	result  string
	summary string
}

// listingResultCases are the results the listing tests store: well-formed objects, values that are not strings, keys
// held twice, and results that are not JSON objects at all.
func listingResultCases() []listingResultCase {
	filler := strings.Repeat("synthetic filler ", 300)
	return []listingResultCase{
		{
			name:    "summary among other keys",
			result:  `{"summary":"synthetic summary","status":"done"}`,
			summary: "synthetic summary",
		},
		{name: "no key", result: `{"status":"done"}`},
		{name: "empty string", result: `{"summary":""}`},
		{name: "value that is not a string", result: `{"summary":3}`},
		{name: "null value", result: `{"summary":null}`},
		{name: "key held twice", result: `{"summary":"first","summary":"second"}`, summary: "second"},
		{name: "key held twice, last not a string", result: `{"summary":"first","summary":3}`},
		{name: "nested key", result: `{"result":{"summary":"inner"}}`},
		{name: "escaped key", result: `{"summary":"escaped summary"}`, summary: "escaped summary"},
		{name: "escaped value", result: `{"summary":"line one\nline \"two\""}`, summary: "line one\nline \"two\""},
		{name: "malformed", result: `{"summary":"cut`},
		{name: "trailing garbage", result: `{"summary":"synthetic"} trailing`},
		{name: "json5", result: `{summary:'synthetic',}`},
		{name: "raw control character", result: "{\"summary\":\"a\tb\"}"},
		{name: "array", result: `["summary","synthetic"]`},
		{name: "string", result: `"summary"`},
		{name: "number", result: `42`},
		{name: "null", result: `null`},
		{name: "empty", result: ``},
		{
			name:    "large object",
			result:  `{"notes":"` + filler + `","summary":"after the notes","more":"` + filler + `"}`,
			summary: "after the notes",
		},
	}
}

// listedStepOf is the step stepAddOf gives, called by the session listingCaller.
func listedStepOf(id string) StepAdd {
	add := stepAddOf(id)
	add.Caller = Caller{Session: listingCaller}
	return add
}

// listingCaller is the session that calls the steps the listing tests store.
const listingCaller = "listing-caller"

// openListingStore opens a store that holds the listingCaller session.
func openListingStore(t *testing.T) *Store {
	t.Helper()
	s := openSyncStore(t)
	caller := EngineAdd{ID: listingCaller, Dir: "/work", State: "idle"}
	if err := s.ApplyEngine(context.Background(), []EngineOp{caller}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine add %s: %v", listingCaller, err)
	}
	return s
}

// TestStepListingsReadTheResultAsStepRowListingDoes stores a step for each listing result case and reads it back both
// ways: through the step_listings view, and as StepRow.Listing of the full row. Each must give the case's summary, so
// the view and the Go reading are one rule, and no result fails the view's read.
func TestStepListingsReadTheResultAsStepRowListingDoes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openListingStore(t)
	cases := listingResultCases()
	ops := make([]EngineOp, 0, 2*len(cases))
	for i, tc := range cases {
		id := fmt.Sprintf("s%02d", i)
		ops = append(ops, listedStepOf(id), StepReturn{ID: id, Result: tc.result})
	}
	if err := s.ApplyEngine(ctx, ops, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	listings, err := s.CallerStepListings(ctx, listingCaller)
	if err != nil {
		t.Fatalf("CallerStepListings: %v", err)
	}
	if len(listings) != len(cases) {
		t.Fatalf("CallerStepListings = %d listings, want %d", len(listings), len(cases))
	}
	for i, tc := range cases {
		listing := listings[i]
		row, err := s.Step(ctx, listing.ID)
		if err != nil {
			t.Fatalf("Step %s: %v", listing.ID, err)
		}
		for _, got := range []struct {
			by      string
			listing StepListing
		}{{"step_listings", listing}, {"StepRow.Listing", row.Listing()}} {
			if got.listing.Summary != tc.summary {
				t.Errorf("%s: %s = summary %q, want %q", tc.name, got.by, got.listing.Summary, tc.summary)
			}
		}
	}
}

// TestStepListingsCarryEveryListedFieldOfTheRow stores steps with every field a listing carries set, through every
// step write, and checks that each listing step_listings reads equals StepRow.Listing of its full row.
func TestStepListingsCarryEveryListedFieldOfTheRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openListingStore(t)
	t0 := engineNowAt()
	running := listedStepOf("running")
	running.ReadOnly = false
	ended := listedStepOf("ended")
	if err := s.ApplyEngine(ctx, []EngineOp{running, ended}, t0); err != nil {
		t.Fatalf("ApplyEngine add: %v", err)
	}
	if err := s.ApplyEngine(ctx, []EngineOp{
		StepReturn{ID: "running", Result: `{"summary":"synthetic"}`, Checks: []StepCheck{
			{Round: 1, Name: "head", OK: false, Detail: "exit 1", Stdout: "synthetic out", Stderr: "synthetic err"},
		}},
		StepLoop{
			ID: "running", Round: 2, Limited: true, LimitKind: "synthetic-kind", LimitResets: t0.Add(time.Hour),
			Stage: StepStageLimited, StageFrom: t0.Add(time.Minute),
		},
		StepReturn{ID: "ended", Result: `{"summary":"synthetic ended"}`},
		StepEnd{ID: "ended", End: "done", Status: "DONE", Reason: "returned"},
	}, t0.Add(2*time.Minute)); err != nil {
		t.Fatalf("ApplyEngine writes: %v", err)
	}
	listings, err := s.CallerStepListings(ctx, listingCaller)
	if err != nil {
		t.Fatalf("CallerStepListings: %v", err)
	}
	if got := len(listings); got != 2 {
		t.Fatalf("CallerStepListings = %d listings, want 2", got)
	}
	for _, listing := range listings {
		row, err := s.Step(ctx, listing.ID)
		if err != nil {
			t.Fatalf("Step %s: %v", listing.ID, err)
		}
		if want := row.Listing(); !reflect.DeepEqual(listing, want) {
			t.Errorf("listing of %s = %+v, want %+v", listing.ID, listing, want)
		}
	}
	// Both started at t0, so the listings are in id order: ended, then running.
	endedListing, runningListing := listings[0], listings[1]
	if runningListing.LoopLimitResets.IsZero() || runningListing.LoopStageFrom.IsZero() ||
		len(runningListing.Checks) != 1 || runningListing.Summary != "synthetic" ||
		endedListing.Ended.IsZero() || endedListing.End != "done" || endedListing.Summary != "synthetic ended" {
		t.Errorf("listings = %+v, want the running step's limit, stage, check and summary and the ended "+
			"step's end and summary", listings)
	}
}

// listingMarkers are the texts the large fixture's prompts and results hold that no listing may carry.
const (
	listingPromptMarker = "synthetic-prompt-marker"
	listingResultMarker = "synthetic-result-marker"
)

// TestStepListingsCarryNoPromptOrResultText stores an ended step and a running one, each with a 64 KiB prompt and a
// result that holds a 32 KiB note besides its summary: each listing has the result's summary and none of the prompt's
// or result's text.
func TestStepListingsCarryNoPromptOrResultText(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openListingStore(t)
	result := `{"notes":"` + listingResultMarker + strings.Repeat("r", 32<<10) + `","summary":"synthetic summary"}`
	ended, running := listedStepOf("ended"), listedStepOf("running")
	ended.Prompt = listingPromptMarker + strings.Repeat("p", 64<<10)
	running.Prompt = ended.Prompt
	if err := s.ApplyEngine(ctx, []EngineOp{
		ended, StepReturn{ID: "ended", Result: result}, StepEnd{ID: "ended", End: "done", Status: "DONE"},
		running, StepReturn{ID: "running", Result: result},
	}, engineNowAt()); err != nil {
		t.Fatalf("ApplyEngine: %v", err)
	}
	listings, err := s.CallerStepListings(ctx, listingCaller)
	if err != nil {
		t.Fatalf("CallerStepListings: %v", err)
	}
	if got := stepListingIDs(listings); !slices.Equal(got, []string{"ended", "running"}) {
		t.Fatalf("CallerStepListings = %v, want ended and running", got)
	}
	requireLeanListings(t, listings)
}

// requireLeanListings fails unless every listing carries the fixture's summary and none of its prompt or result text.
func requireLeanListings(t *testing.T, listings []StepListing) {
	t.Helper()
	for _, listing := range listings {
		text := fmt.Sprintf("%+v", listing)
		if strings.Contains(text, listingPromptMarker) || strings.Contains(text, listingResultMarker) {
			t.Errorf("listing %s carries prompt or result text", listing.ID)
		}
		if listing.Summary != "synthetic summary" {
			t.Errorf("listing %s = summary %q, want the fixture's summary", listing.ID, listing.Summary)
		}
	}
}

// stepListingIDs returns the ids of listings, in order.
func stepListingIDs(listings []StepListing) []string {
	ids := make([]string, 0, len(listings))
	for _, listing := range listings {
		ids = append(ids, listing.ID)
	}
	return ids
}

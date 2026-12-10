package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// recordLedgerItem records one occurrence of the failure identity in the ledger of the test epic's repository, from
// source, at the candidate.
func recordLedgerItem(t *testing.T, s *store.Store, candidate, source string, identity store.FailureIdentity) {
	t.Helper()
	if err := s.RecordFailure(context.Background(), store.FailureRecord{
		Epic: runEpic, Source: source, Commit: candidate, Ruling: store.FailureRulingBase,
		KeyLines: identity.Description, Identity: identity,
	}, runClock()); err != nil {
		t.Fatalf("RecordFailure %s: %v", source, err)
	}
}

// itemIDOf returns the id of the item among items whose description is description, and fails when there is none.
func itemIDOf(t *testing.T, items []store.FailureItem, description string) int64 {
	t.Helper()
	i := slices.IndexFunc(items, func(item store.FailureItem) bool { return item.Identity.Description == description })
	if i < 0 {
		t.Fatalf("no item described %q among %+v", description, items)
	}
	return items[i].ID
}

// unreadItems is a store whose ledger reads fail, so a triage's prompt states the failed read in place of the items.
type unreadItems struct {
	Store
}

// RelatedFailures fails, as a read of a ledger that cannot be read does.
func (unreadItems) RelatedFailures(context.Context, store.RelatedFailureQuery) (store.LedgerSlice, error) {
	return store.LedgerSlice{}, errors.New("the ledger is shut")
}

// TestFailureLedgerTriageNamesWhatFailed_PromptListsOpenItems: a triage's prompt lists each open item of the epic's
// repository the epic reported with its id, why it is listed, its identity and its description, and leaves out an item
// that is closed.
func TestFailureLedgerTriageNamesWhatFailed_PromptListsOpenItems(t *testing.T) {
	t.Parallel()
	w, candidate := triageWorld(t)
	ctx := context.Background()
	recordLedgerItem(t, w.s, candidate, "run-1", store.FailureIdentity{
		Package: "github.com/x/y", Test: "TestSlow", Kind: "assertion", Description: "TestSlow ran past its budget",
	})
	recordLedgerItem(t, w.s, candidate, "run-2", store.FailureIdentity{
		Sign: "lint exit 2", Kind: "lint", Description: "vet: unreachable code",
	})
	recordLedgerItem(t, w.s, candidate, "run-3", store.FailureIdentity{
		Package: "github.com/x/z", Kind: "build", Description: "a build that was fixed",
	})
	repository, err := w.s.LedgerRepository(ctx, runEpic)
	if err != nil {
		t.Fatalf("LedgerRepository: %v", err)
	}
	all, err := w.s.FailureItems(ctx, store.FailureFilter{Repository: repository, Open: true})
	if err != nil || len(all) != 3 {
		t.Fatalf("open FailureItems = %+v, %v; want the three recorded items", all, err)
	}
	fixed := itemIDOf(t, all, "a build that was fixed")
	closed := store.FailureStateChange{State: store.FailureClosed, Words: "fixed"}
	if err = w.s.SetFailure(ctx, fixed, closed, runClock()); err != nil {
		t.Fatalf("SetFailure: %v", err)
	}
	open, err := w.s.FailureItems(ctx, store.FailureFilter{Repository: repository, Open: true})
	if err != nil || len(open) != 2 {
		t.Fatalf("open items = %+v, %v; want the two not closed", open, err)
	}

	gate := workID(t, w.s, integrateBatch, "done 1")
	endCheckWith(t, w.s, gate, store.NodeCheckEnd{Exit: 1,
		Stdout: "--- FAIL: TestX (0.10s)\n    b_test.go:12: boom\nFAIL\tgithub.com/x/b\t0.2s\n"})
	w.pass()

	prompt := w.triageAt(candidate).Prompt
	section := ledgerSection(t, prompt)
	for _, want := range []string{
		fmt.Sprintf("- item %d, reported by this epic: package github.com/x/y, test TestSlow, file (none), sign (none), "+
			"kind assertion. Said: TestSlow ran past its budget\n", itemIDOf(t, open, "TestSlow ran past its budget")),
		fmt.Sprintf("- item %d, reported by this epic: package (none), test (none), file (none), sign lint exit 2, "+
			"kind lint. Said: vet: unreachable code\n", itemIDOf(t, open, "vet: unreachable code")),
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Open ledger items section lacks %q:\n%s", want, section)
		}
	}
	if strings.Contains(section, "a build that was fixed") {
		t.Errorf("Open ledger items section lists a closed item:\n%s", section)
	}
}

// TestFailureLedgerTriageNamesWhatFailed_UnreadItemsAreStated: a read of the open items that fails is stated in the
// prompt in place of the list, and the triage starts all the same.
func TestFailureLedgerTriageNamesWhatFailed_UnreadItemsAreStated(t *testing.T) {
	t.Parallel()
	w, candidate := triageWorld(t)
	w.runner.store = unreadItems{Store: w.runner.store}
	gate := workID(t, w.s, integrateBatch, "done 1")
	endCheckWith(t, w.s, gate, store.NodeCheckEnd{
		Exit: 1, Stdout: "--- FAIL: TestX (0.10s)\nFAIL\tgithub.com/x/b\t0.2s\n",
	})
	w.pass()

	section := ledgerSection(t, w.triageAt(candidate).Prompt)
	if !strings.Contains(section, "Its open items could not be read, so none is listed here: the ledger is shut\n") {
		t.Errorf("Open ledger items section = %q, want the failed read stated", section)
	}
	if strings.Contains(section, "- item ") {
		t.Errorf("Open ledger items section lists items after a failed read:\n%s", section)
	}
}

// TestFailureLedgerTriageNamesWhatFailed_SchemaOffersItemAndIdentity: the triage's return schema offers an optional
// item and an optional identity, whose package, test, file, kind and description are required strings and whose kind
// is one of store.FailureKinds, with no empty kind. The return's status, verdict, evidence, citation and reason stay
// required as they were.
func TestFailureLedgerTriageNamesWhatFailed_SchemaOffersItemAndIdentity(t *testing.T) {
	t.Parallel()
	type property struct {
		Type        string              `json:"type"`
		Description string              `json:"description"`
		Enum        []string            `json:"enum"`
		Required    []string            `json:"required"`
		Properties  map[string]property `json:"properties"`
	}
	var schema struct {
		Required   []string            `json:"required"`
		Properties map[string]property `json:"properties"`
	}
	if err := json.Unmarshal([]byte(TriageSchema), &schema); err != nil {
		t.Fatalf("TriageSchema is not JSON: %v", err)
	}
	if want := []string{"status", "verdict", "evidence", "citation", "reason"}; !slices.Equal(schema.Required, want) {
		t.Errorf("required = %q, want %q: item and identity are optional", schema.Required, want)
	}
	item, ok := schema.Properties["item"]
	if !ok || item.Type != "integer" {
		t.Errorf("item = %+v, want an integer property", item)
	}
	identity, ok := schema.Properties["identity"]
	if !ok || identity.Type != "object" {
		t.Fatalf("identity = %+v, want an object property", identity)
	}
	if want := []string{"package", "test", "file", "kind", "description"}; !slices.Equal(identity.Required, want) {
		t.Errorf("identity required = %q, want %q", identity.Required, want)
	}
	for _, name := range []string{"package", "test", "file", "description"} {
		if got := identity.Properties[name]; got.Type != "string" || got.Description == "" {
			t.Errorf("identity %s = %+v, want a described string", name, got)
		}
	}
	kind := identity.Properties["kind"]
	if want := store.FailureKinds(); !slices.Equal(kind.Enum, want) {
		t.Errorf("identity kind enum = %q, want %q", kind.Enum, want)
	}
	if kind.Description == "" {
		t.Errorf("identity kind has no description")
	}
}

// ledgerSection returns the Open ledger items section of prompt, which must hold one.
func ledgerSection(t *testing.T, prompt string) string {
	t.Helper()
	_, section, found := strings.Cut(prompt, "## Open ledger items\n")
	if !found {
		t.Fatalf("prompt has no Open ledger items section:\n%s", prompt)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	return section
}

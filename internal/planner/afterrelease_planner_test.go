package planner

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// afterReleaseLine is the line the Read after release section gives R2, the marked Requirement of these tests.
const afterReleaseLine = "- R2 is read after release by the release's last step, so no task needs to claim it"

// afterReleaseRequirement returns an invented Requirement of id whose evidence item is a capture, marked read after
// release when marked is set.
func afterReleaseRequirement(id string, marked bool) store.EpicRequirement {
	return store.EpicRequirement{
		ID: id, Text: "invented " + id, Evidence: "invented evidence", Kind: "capture",
		Item: evidence.Item{
			Kind: evidence.KindCapture, Capture: []string{"scripts/check"}, Limit: 60,
			Conclusion: "invented conclusion", Judge: "a judge", AfterRelease: marked,
		},
	}
}

// afterReleaseSection returns the lines of the prompt section headed heading, without its heading, or nil when the
// prompt has no such section. A section ends at the blank line before the next heading.
func afterReleaseSection(prompt, heading string) []string {
	_, body, found := strings.Cut(prompt, "\n## "+heading+"\n")
	if !found {
		return nil
	}
	body, _, _ = strings.Cut(body, "\n\n")
	return strings.Split(body, "\n")
}

// afterReleaseTask returns a task of an invented planner return: it touches internal/a.go, claims the Requirements
// given, contributes to those given, and its evidence item is a capture that a judge rules on.
func afterReleaseTask(title string, claims, contributes []string) map[string]any {
	return map[string]any{
		"title": title, "deliverable": "d", "files": []string{"internal/a.go"},
		"requirements": claims, "contributes": contributes, "gate": "check",
		"evidence": map[string]any{
			"capture": []string{"scripts/check"}, "limit": 60, "artifacts": []string{}, "supplied": []string{},
			"conclusion": "c", "judge": "a judge", "kind": "capture",
		},
	}
}

// afterReleaseReturn returns a planner return of outcome that holds tasks, as the planner's JSON.
func afterReleaseReturn(t *testing.T, outcome string, tasks ...map[string]any) json.RawMessage {
	t.Helper()
	value, err := json.Marshal(map[string]any{
		"status": "done", "decisions": []string{}, "tasks": tasks,
		"outline": "o", "questions": []string{}, "outcome": outcome,
	})
	if err != nil {
		t.Fatalf("json.Marshal(planner return) = %v", err)
	}
	return value
}

// TestPlannerAfterReleasePromptListsAMarkedRequirementUnderItsOwnSection: the prompt lists a Requirement marked read
// after release under Read after release, right after Unclaimed requirements and not under it, while an unmarked
// Requirement no live task claims is still listed as unclaimed.
func TestPlannerAfterReleasePromptListsAMarkedRequirementUnderItsOwnSection(t *testing.T) {
	t.Parallel()
	epic := store.EpicRow{
		Requirements: []store.EpicRequirement{
			afterReleaseRequirement("R1", false),
			afterReleaseRequirement("R2", true),
			afterReleaseRequirement("R3", false),
		},
		Tasks: []store.EpicTask{{Seq: 1, Title: "stored", Status: "open", Requirements: []string{"R1"}}},
	}
	prompt, err := Prompt(epic, 2, nil, nil, nil, Held{}, store.ParkHistory{})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if got, want := afterReleaseSection(prompt, "Unclaimed requirements"),
		[]string{"- R3 is claimed by no live task"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Unclaimed requirements = %q, want %q", got, want)
	}
	if got, want := afterReleaseSection(prompt, "Read after release"),
		[]string{afterReleaseLine}; !reflect.DeepEqual(got, want) {
		t.Errorf("Read after release = %q, want %q", got, want)
	}
	const adjacent = "\n## Unclaimed requirements\n- R3 is claimed by no live task\n\n## Read after release\n"
	if !strings.Contains(prompt, adjacent) {
		t.Errorf("prompt lacks %q, so Read after release does not follow Unclaimed requirements", adjacent)
	}
}

// TestPlannerAfterReleaseCheckAcceptsAClaimContributionOrCompleteLeaving: the plan check accepts a return that claims a
// marked Requirement, one that contributes to it, and a complete return that leaves it unclaimed.
func TestPlannerAfterReleaseCheckAcceptsAClaimContributionOrCompleteLeaving(t *testing.T) {
	t.Parallel()
	epic := store.EpicRow{Requirements: []store.EpicRequirement{
		afterReleaseRequirement("R1", false), afterReleaseRequirement("R2", true),
	}}
	check := returnCheck(context.Background(), epic, store.Review{}, testResolver{}, false, nil)
	cases := []struct {
		name    string
		outcome string
		tasks   []map[string]any
	}{
		{"a task claims a marked Requirement", "work", []map[string]any{
			afterReleaseTask("Claim it", []string{"R1", "R2"}, []string{}),
		}},
		{"a task contributes to a marked Requirement that another task claims", "work", []map[string]any{
			afterReleaseTask("Build it", []string{"R1"}, []string{"R2"}),
			afterReleaseTask("Test it", []string{"R2"}, []string{}),
		}},
		{"a complete return leaves the marked Requirement unclaimed", "complete", []map[string]any{
			afterReleaseTask("Claim R1", []string{"R1"}, []string{}),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := check(afterReleaseReturn(t, tc.outcome, tc.tasks...)); got != nil {
				t.Errorf("returnCheck = %q, want none", got)
			}
		})
	}
}

// TestPlannerAfterReleaseBatchCapturesNothingForAMarkedRequirement: the batch that composes a task which claims or
// contributes to a marked Requirement captures nothing for it. kinds.VerifyScopeOf leaves it out of the items, the
// floor and the fallback, while the unmarked Requirement stays in each.
func TestPlannerAfterReleaseBatchCapturesNothingForAMarkedRequirement(t *testing.T) {
	t.Parallel()
	requirements := []store.EpicRequirement{afterReleaseRequirement("R1", false), afterReleaseRequirement("R2", true)}
	want := kinds.VerifyScope{Items: []string{"R1"}, Floor: []string{"R1"}, Fallback: []string{"R1"}}
	cases := []struct {
		name string
		task store.EpicTask
	}{
		{"a composed task claims the marked Requirement", store.EpicTask{
			Seq: 1, Title: "claims", Status: "open", Requirements: []string{"R1", "R2"},
		}},
		{"a composed task contributes to the marked Requirement", store.EpicTask{
			Seq: 1, Title: "contributes", Status: "open", Requirements: []string{"R1"}, Contributes: []string{"R2"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows := kinds.Rows{Epic: store.EpicRow{Requirements: requirements, Tasks: []store.EpicTask{tc.task}}}
			batch := store.NodeRun{Result: `{"composed":[{"task":1}]}`}
			if got := kinds.VerifyScopeOf(batch, rows, 0); !reflect.DeepEqual(got, want) {
				t.Errorf("VerifyScopeOf = %+v, want %+v", got, want)
			}
		})
	}
}

// TestPlannerAfterReleaseUnbuiltLeavesAMarkedRequirementUnnamed: a Requirement no task claims is named by kinds.Unbuilt
// only when it is unmarked, so a plan that leaves a marked one unclaimed is complete.
func TestPlannerAfterReleaseUnbuiltLeavesAMarkedRequirementUnnamed(t *testing.T) {
	t.Parallel()
	marked := kinds.Rows{Epic: store.EpicRow{
		Requirements: []store.EpicRequirement{afterReleaseRequirement("R2", true)},
	}}
	if got := kinds.Unbuilt(marked); got != nil {
		t.Errorf("Unbuilt of a marked unclaimed Requirement = %q, want none", got)
	}
	unmarked := kinds.Rows{Epic: store.EpicRow{
		Requirements: []store.EpicRequirement{afterReleaseRequirement("R2", false)},
	}}
	if got := kinds.Unbuilt(unmarked); len(got) != 1 || !strings.HasPrefix(got[0], "R2 is not green") {
		t.Errorf("Unbuilt of an unmarked unclaimed Requirement = %q, want it named as not green", got)
	}
}

// TestPlannerAfterReleaseRoleHoldsTheParagraphAfterTheClaimParagraph: role.md holds the paragraph on a Requirement
// marked read after release directly after the paragraph that opens with A task claims the Requirements it delivers.
func TestPlannerAfterReleaseRoleHoldsTheParagraphAfterTheClaimParagraph(t *testing.T) {
	t.Parallel()
	const claimOpening = "A task claims the Requirements it delivers."
	const want = "A Requirement whose evidence item is marked read after release is proven after release by the " +
		"release's last step, which reads it once the release is made. A task may build what that check reads, and no " +
		"task needs to claim such a Requirement: the Read after release section names each one, and the Unclaimed " +
		"requirements section never does."
	paragraphs := strings.Split(role, "\n\n")
	at := slices.IndexFunc(paragraphs, func(p string) bool { return strings.HasPrefix(p, claimOpening) })
	if at < 0 || at+1 >= len(paragraphs) || paragraphs[at+1] != want {
		t.Errorf("the paragraph after %q is not the Read after release paragraph %q", claimOpening, want)
	}
}

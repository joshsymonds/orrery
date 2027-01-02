package eval

import (
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
	"github.com/joshsymonds/vada/internal/eval/score"
)

func TestFrozenJudgingCriteria(t *testing.T) {
	var f criteria
	key := assessment{
		Model: "judge/pinned",
		Grades: score.Grades{
			Thresholds: &score.Thresholds{Reject: .1, Accept: .9},
			Aliases:    map[string]string{"alternate": "known"},
		},
	}
	if err := f.validate("sample", key); err != nil {
		t.Fatal(err)
	}
	other := key
	other.Grades.Thresholds = &score.Thresholds{Reject: .1, Accept: .8}
	if err := f.validate("sample", other); err == nil {
		t.Fatal("changed calibration for same evidence")
	}
	other = key
	other.Grades.Aliases = nil
	if err := f.validate("sample", other); err == nil {
		t.Fatal("changed alias map")
	}
	other = key
	other.Model = "another/judge"
	if err := f.validate("sample", other); err == nil {
		t.Fatal("different judge on same answers")
	}
}
func TestUnavailableVerificationKeepsExpertGrades(t *testing.T) {
	var s study
	item := bench.Case{Input: bench.Input{Kind: "engineering"}, Gold: bench.Gold{Oracle: &bench.Oracle{}}}
	a := assessment{Grades: score.Grades{Behavior: new(true), Preservation: new(true), Maintainability: new(.5)}}
	m, err := s.metrics(t.Context(), item, bench.Response{}, a, true)
	if err != nil || m["maintainability"] != .5 || m["verification_available"] != 0 {
		t.Fatalf("metrics=%v err=%v", m, err)
	}
	if _, ok := m["success"]; ok {
		t.Fatal("invented success")
	}
}

func TestCanonicalEvidenceBeforeJudge(t *testing.T) {
	item := bench.Case{Input: bench.Input{Kind: "discovery"}, Gold: bench.Gold{Evidence: []bench.Finding{
		{ID: "one", Basis: "verified", Axis: "performance"}, {ID: "sibling", Basis: "closure", Axis: "performance"},
	}}}
	refs, err := canonical(item, map[string]string{"sibling": "one"})
	if err != nil || len(refs.Gold.Evidence) != 1 || refs.Gold.Evidence[0].ID != "one" || len(item.Gold.Evidence) != 2 {
		t.Fatalf("bad canonical key: %+v %v", refs, err)
	}
	if _, err = canonical(item, map[string]string{"one": "unknown"}); err == nil {
		t.Fatal("missing target")
	}
}

func TestFrozenQuestionVersion(t *testing.T) {
	current := assessment{Model: "judge/pinned", QuestionVersion: "v2"}
	legacy := assessment{Model: current.Model}
	for _, pair := range [][2]assessment{{legacy, current}, {current, legacy}} {
		var f criteria
		if err := f.validate("a", pair[0]); err != nil {
			t.Fatal(err)
		}
		if err := f.validate("b", assessment{}); err != nil {
			t.Fatal(err)
		}
		if err := f.validate("c", pair[1]); err == nil {
			t.Fatal("mixed versioned and legacy judge output")
		}
	}
	for _, bad := range []assessment{{QuestionVersion: "v2"}, {QuestionVersion: "v1", Model: current.Model}} {
		var f criteria
		if err := f.validate("a", bad); err == nil {
			t.Fatal("accepted invalid question binding")
		}
	}
}

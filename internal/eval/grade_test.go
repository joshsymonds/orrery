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

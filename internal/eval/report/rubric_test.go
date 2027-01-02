package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func TestObligationCountsAreSummed(t *testing.T) {
	trial := bench.Trial{
		Model:    "model",
		Pipeline: "engineering",
		Kind:     "engineering",
		Status:   "complete",
		CaseID:   "a",
		Split:    "development",
		Metrics: map[string]float64{
			"obligation_yes":     2,
			"obligation_no":      4,
			"obligation_unknown": 6,
			"obligation_na":      3,
		},
	}
	other := trial
	other.CaseID = "b"
	var out bytes.Buffer
	if err := Write(&out, []bench.Trial{trial, other}, nil); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"4 (2/2)", "8 (2/2)", "12 (2/2)", "6 (2/2)"} {
		if !strings.Contains(out.String(), v) {
			t.Fatalf("missing %s in %s", v, out.String())
		}
	}
}

package bench_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/eval/bench"
)

func TestCandidateInputExcludesReference(t *testing.T) {
	var c bench.Case
	if err := json.Unmarshal([]byte(`{"Input":{"Prompt":"task"},"Gold":{"Notes":"hidden"}}`), &c); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(c.Input)
	if err != nil || !strings.Contains(string(b), "task") || strings.Contains(string(b), "hidden") ||
		c.Gold.Notes != "hidden" {
		t.Fatalf("candidate input %s, error %v", b, err)
	}
}

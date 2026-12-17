package enginehost

import (
	"strings"
	"testing"
)

func TestCommandGuidance(t *testing.T) {
	for _, want := range []string{
		"shell directly", "neighbors", "pipelines", "time alone", "estimates", "host", "task-check",
		"Never bypass a refusal", "correct the input", "nothing started", "uncertain", "owner explicitly authorizes direct execution", "only within that scope",
	} {
		if !strings.Contains(commandHint, want) {
			t.Errorf("missing command guidance %q", want)
		}
	}
	if strings.Contains(commandHint, "uncertain cost or duration") {
		t.Error("duration alone still directs scouts into admission")
	}
}

package gates

import (
	"reflect"
	"strings"
	"testing"
)

func TestRunCostSlowdownsFloorsTableAcceptedByGates(t *testing.T) {
	runCost := table("run_cost", `test_floor = 9`, `gate_floor = 120`, `other = 1`)
	got, err := ParseProject(testPath, []byte(runCost))
	if err != nil {
		t.Fatalf("ParseProject of a project file with [run_cost]: %v", err)
	}
	if got != nil {
		t.Fatalf("ParseProject = %+v, want no gates", got)
	}

	text := file(table("gates.alpha", gateKeys()...)) + runCost
	got, err = ParseProject(testPath, []byte(text))
	if err != nil {
		t.Fatalf("ParseProject with a gate and [run_cost]: %v", err)
	}
	if want := []Gate{alphaGate()}; !reflect.DeepEqual(got, want) {
		t.Fatalf("ParseProject = %+v, want %+v", got, want)
	}

	_, err = ParseFile(testPath, []byte(text))
	if err == nil {
		t.Fatal("ParseFile accepted a gates file with [run_cost], want an error naming run_cost")
	}
	for _, want := range []string{testPath, "run_cost"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

package pools

import (
	"reflect"
	"testing"
)

func TestRunCostSlowdownsFloorsTableAcceptedByPools(t *testing.T) {
	pools := table("pools.alpha", poolKeys()...)
	want, err := Parse(testPath, []byte(pools))
	if err != nil {
		t.Fatalf("Parse without run_cost: %v", err)
	}
	runCost := table("run_cost", `test_floor = 9`, `gate_floor = 120`, `other = 1`)
	got, err := Parse(testPath, []byte(pools+runCost))
	if err != nil {
		t.Fatalf("Parse of a project file with [run_cost]: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse with run_cost = %+v, want %+v", got, want)
	}
}

package pools

import (
	"reflect"
	"testing"
)

func TestBlueprintsTableAcceptedByPools(t *testing.T) {
	pools := table("pools.alpha", poolKeys()...)
	want, err := Parse(testPath, []byte(pools))
	if err != nil {
		t.Fatalf("Parse without blueprints: %v", err)
	}
	web := table("blueprints.web", `argv = ["scripts/capture-web", "{moment}"]`, `limit = 300`, `paths = ["web"]`)
	blueprints := web + table("blueprints.config", `argv = ["scripts/capture-config"]`)
	got, err := Parse(testPath, []byte(pools+blueprints))
	if err != nil {
		t.Fatalf("Parse of a project file with [blueprints]: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse with blueprints = %+v, want %+v", got, want)
	}
}

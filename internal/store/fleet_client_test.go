package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
)

func TestFleetR9_ClientLease(t *testing.T) {
	old, err := decodeActions(
		[]byte(`{"allocations":{"historical":{"cpu":2},"transport":{}},"managed":{"transport":false}}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, managed := old.Managed["historical"]
	if managed || old.Clients != nil || old.Allocations["historical"].CPU != 2 {
		t.Fatalf("historical custody inferred: %+v", old)
	}
	raw, err := old.encodeActions()
	if err != nil || bytes.Contains(raw, []byte(`"clients"`)) {
		t.Fatalf("old format %s: %v", raw, err)
	}
	lease := fleet.ClientLease{
		Process: fleet.ClientProcess{
			Host:        "node",
			MachineID:   "m",
			Incarnation: "i",
			BootID:      "boot",
			PID:         42,
			UID:         501,
			Start:       7,
		},
		Directory: "/checkout",
		Work:      "digest",
	}
	old.Clients = map[string]fleet.ClientLease{"shell": lease}
	if _, err = old.encodeActions(); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatal("uncharged client accepted")
	}
	old.Allocations["shell"] = fleet.Allocation{CPU: 1}
	raw, err = old.encodeActions()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := decodeActions(raw)
	if err != nil || restored.Clients["shell"] != lease {
		t.Fatalf("lost client: %+v %v", restored, err)
	}
	var legacy struct {
		Managed     map[string]bool
		Allocations map[string]fleet.Allocation
	}
	if err = json.Unmarshal(raw, &legacy); err != nil {
		t.Fatal(err)
	}
	if restart, ok := legacy.Managed["transport"]; !ok || restart || len(legacy.Managed) != 1 ||
		legacy.Allocations["shell"].CPU != 1 {
		t.Fatalf("legacy reader: %+v", legacy)
	}
	old.Managed["shell"] = false
	if _, err = old.encodeActions(); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatal("dual owner accepted")
	}
	conflict := bytes.Replace(raw, []byte(`"transport":false`), []byte(`"transport":false,"shell":false`), 1)
	if _, err = decodeActions(conflict); !errors.Is(err, fleet.ErrStaleRuling) {
		t.Fatal("dual owner restored")
	}
}

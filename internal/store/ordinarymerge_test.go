package store

import (
	"errors"
	"testing"
	"time"
)

func TestMergeReceiptRequiresOnePhysicalAdmittedSuccess(t *testing.T) {
	t.Parallel()
	want := NodeCheck{
		ID:       "request",
		Epic:     "change",
		Path:     OrdinaryMergePath("step"),
		Revision: "merge",
		Gate:     "check",
		Argv:     []string{"scripts/check"},
		Limit:    437,
		Needs:    []EpicGateNeed{{Pool: "build", Count: 1}},
	}
	pass := want
	pass.State, pass.Grant, pass.Holder, pass.Ended = NodeEnded, "admission", "holder", time.Unix(100, 0)
	flow := EpicFlow{}
	if _, err := flow.MergeReceipt(want); !errors.Is(err, ErrNoNodeCheck) {
		t.Fatalf("absent: %v", err)
	}
	flow.Checks = []NodeCheck{pass}
	if got, err := flow.MergeReceipt(want); err != nil || got.Holder != pass.Holder {
		t.Fatalf("valid check: %+v %v", got, err)
	}
	for name, change := range map[string]func(*NodeCheck){
		"different authority": func(c *NodeCheck) { c.ID = "other" },
		"other change":        func(c *NodeCheck) { c.Epic = "other" },
		"earlier step":        func(c *NodeCheck) { c.Path = OrdinaryMergePath("earlier") },
		"integration":         func(c *NodeCheck) { c.Revision = "tip" },
		"different gate":      func(c *NodeCheck) { c.Gate = "quick" },
		"other command":       func(c *NodeCheck) { c.Argv = []string{"true"} },
		"other budget":        func(c *NodeCheck) { c.Limit++ },
		"other needs":         func(c *NodeCheck) { c.Needs = nil },
		"step command":        func(c *NodeCheck) { c.Step = "step" },
		"cost sample":         func(c *NodeCheck) { c.Sample = "sample" },
		"controller":          func(c *NodeCheck) { c.OnController = true },
		"running":             func(c *NodeCheck) { c.State = NodeRunning },
		"no end":              func(c *NodeCheck) { c.Ended = time.Time{} },
		"no grant":            func(c *NodeCheck) { c.Grant = "" },
		"no holder":           func(c *NodeCheck) { c.Holder = "" },
		"lost":                func(c *NodeCheck) { c.NotRun = LostAtRestart },
		"stopped":             func(c *NodeCheck) { c.Stopped = "stopped" },
		"timeout":             func(c *NodeCheck) { c.TimedOut = true },
		"failed":              func(c *NodeCheck) { c.Exit = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bad := pass
			change(&bad)
			f := EpicFlow{Checks: []NodeCheck{bad}}
			if _, err := f.MergeReceipt(want); err == nil || errors.Is(err, ErrNoNodeCheck) {
				t.Fatalf("incompatible result granted credit or retry: %v", err)
			}
			f.Checks = append(f.Checks, pass)
			if _, err := f.MergeReceipt(want); err == nil {
				t.Fatal("credited conflicting checks")
			}
		})
	}
}

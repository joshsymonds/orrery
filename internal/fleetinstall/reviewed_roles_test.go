//go:build linux

package fleetinstall

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// reviewedRepositoryRule is the flake's reportless repository rule: the result, six members and the excluded diagnostic.
func reviewedRepositoryRule() TransferRule {
	return TransferRule{
		Profile:   "repository",
		Argv:      []string{"go", "run", "./scripts/proofproject", "run", "repository"},
		Redaction: RedactionLocal,
		Outputs: fleet.Outputs{
			Paths: []string{
				"test-artifacts/repository.json", "000001-stdout", "000002-stderr", "000003-command",
				"000004-stdout", "000005-stderr", "000006-command", "test-artifacts/diagnostic.dump",
			},
			MaxBytes: 268435456,
			Return:   fleet.DeliveryReturn,
			Dump:     fleet.DeliveryReturn,
		},
		Uses: []ft.MaterialUse{ft.Code, ft.Comparison, ToolMaterial},
		Reviewed: &ReviewedRoles{
			Result: "test-artifacts/repository.json",
			Members: []string{
				"000001-stdout", "000002-stderr", "000003-command", "000004-stdout", "000005-stderr", "000006-command",
			},
			Diagnostic: "test-artifacts/diagnostic.dump",
		},
	}
}

// TestFleetR9_LegacyTransferEncodingUnchanged pins the canonical bytes of a rule without reviewed roles. The optional
// field must be omitted entirely, so every release already signed keeps its exact encoding.
func TestFleetR9_LegacyTransferEncodingUnchanged(t *testing.T) {
	rule := TransferRule{
		Profile:   "check",
		Argv:      []string{"run"},
		Redaction: RedactionLocal,
		Outputs: fleet.Outputs{
			Paths: []string{"out.json"}, MaxBytes: 1024, Return: fleet.DeliveryReturn, Dump: fleet.DeliveryReturn,
		},
		Uses: []ft.MaterialUse{ft.Code},
	}
	got, err := (TransferRestrictions{Version: TransferVersion, Rules: []TransferRule{rule}}).Canonical()
	exportOK(t, err)
	const want = `{"Rules":[{"Argv":["run"],"Outputs":{"Paths":["out.json"],"MaxBytes":1024,"Return":"return",` +
		`"Dump":"return"},"Profile":"check","Redaction":"local","Report":"","Uses":["code"]}],"Version":"orrery-transfer/1"}`
	if string(got) != want {
		t.Fatalf("legacy encoding changed:\n%s", got)
	}
	decoded, err := DecodeTransfer(got)
	exportOK(t, err)
	if !reflect.DeepEqual(decoded.Rules[0], rule) {
		t.Fatalf("legacy rule decoded differently: %+v", decoded.Rules[0])
	}
}

func TestFleetR9_ReviewedRolesCanonical(t *testing.T) {
	restrictions := TransferRestrictions{Version: TransferVersion, Rules: []TransferRule{reviewedRepositoryRule()}}
	data, err := restrictions.Canonical()
	exportOK(t, err)
	decoded, err := DecodeTransfer(data)
	exportOK(t, err)
	if !reflect.DeepEqual(decoded, restrictions) {
		t.Fatalf("reviewed roles did not round trip: %+v", decoded)
	}
	want := `"Reviewed":{"Result":"test-artifacts/repository.json",` +
		`"Members":["000001-stdout","000002-stderr","000003-command","000004-stdout","000005-stderr","000006-command"],` +
		`"Diagnostic":"test-artifacts/diagnostic.dump"}}`
	if !strings.Contains(string(data), want) {
		t.Fatalf("reviewed roles encoded differently:\n%s", data)
	}
}

func TestFleetR9_ReviewedRolesRefuseTampering(t *testing.T) {
	cases := map[string]func(*TransferRule){
		"undeclared-result": func(r *TransferRule) { r.Reviewed.Result = "test-artifacts/other.json" },
		"result-is-diagnostic": func(r *TransferRule) {
			r.Reviewed.Result = r.Reviewed.Diagnostic
		},
		"undeclared-member": func(r *TransferRule) { r.Reviewed.Members[0] = "000009-stdout" },
		"duplicate-member": func(r *TransferRule) {
			r.Reviewed.Members = append(r.Reviewed.Members, r.Reviewed.Members[0])
		},
		"member-is-result": func(r *TransferRule) { r.Reviewed.Members[0] = r.Reviewed.Result },
		"member-is-diagnostic": func(r *TransferRule) {
			r.Reviewed.Members[0] = r.Reviewed.Diagnostic
		},
		"unclassified-path": func(r *TransferRule) {
			r.Outputs.Paths = append(r.Outputs.Paths, "000007-stdout")
		},
		"no-diagnostic": func(r *TransferRule) { r.Reviewed.Diagnostic = "" },
		"no-members":    func(r *TransferRule) { r.Reviewed.Members = nil },
		"no-result":     func(r *TransferRule) { r.Reviewed.Result = "" },
		"native-report": func(r *TransferRule) { r.Report = r.Reviewed.Result },
		"escaping-path": func(r *TransferRule) { r.Reviewed.Members[0] = "../000001-stdout" },
		"private-clash": func(r *TransferRule) {
			r.Reviewed.Members[1] = "other/000001-stdout"
			r.Outputs.Paths = append(r.Outputs.Paths, "other/000001-stdout")
		},
		"return-limited": func(r *TransferRule) { r.Outputs.Return = fleet.DeliveryLocal; r.Outputs.Dump = fleet.DeliveryLocal },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			rule := reviewedRepositoryRule()
			rule.Reviewed.Members = append([]string(nil), rule.Reviewed.Members...)
			rule.Outputs.Paths = append([]string(nil), rule.Outputs.Paths...)
			mutate(&rule)
			_, err := (TransferRestrictions{Version: TransferVersion, Rules: []TransferRule{rule}}).Canonical()
			if !errors.Is(err, ErrApprovalStale) {
				t.Fatalf("tampered roles accepted: %v", err)
			}
		})
	}
}

func TestFleetR9_ReviewedOutputsMapping(t *testing.T) {
	outputs, err := reviewedRepositoryRule().ReviewedOutputs()
	exportOK(t, err)
	want := []ft.ReviewedOutput{
		{Path: "test-artifacts/repository.json", Required: true, Delivery: wire.Delivery_DELIVERY_RETURN,
			Private: "result.json", MaxBytes: 268435456},
		{Path: "000001-stdout", Delivery: wire.Delivery_DELIVERY_RETURN, Private: "members/000001-stdout",
			MaxBytes: 268435456},
		{Path: "000002-stderr", Delivery: wire.Delivery_DELIVERY_RETURN, Private: "members/000002-stderr",
			MaxBytes: 268435456},
		{Path: "000003-command", Delivery: wire.Delivery_DELIVERY_RETURN, Private: "members/000003-command",
			MaxBytes: 268435456},
		{Path: "000004-stdout", Delivery: wire.Delivery_DELIVERY_RETURN, Private: "members/000004-stdout",
			MaxBytes: 268435456},
		{Path: "000005-stderr", Delivery: wire.Delivery_DELIVERY_RETURN, Private: "members/000005-stderr",
			MaxBytes: 268435456},
		{Path: "000006-command", Delivery: wire.Delivery_DELIVERY_RETURN, Private: "members/000006-command",
			MaxBytes: 268435456},
		{Path: "test-artifacts/diagnostic.dump", Delivery: wire.Delivery_DELIVERY_LOCAL,
			Private: "members/diagnostic.dump", MaxBytes: 268435456},
	}
	if !reflect.DeepEqual(outputs, want) {
		t.Fatalf("reviewed mapping:\n got %+v\nwant %+v", outputs, want)
	}
	legacy := reviewedRepositoryRule()
	legacy.Reviewed = nil
	none, err := legacy.ReviewedOutputs()
	exportOK(t, err)
	if none != nil {
		t.Fatalf("legacy rule produced reviewed outputs: %+v", none)
	}
}

// TestFleetR9_ReviewedCeilingWithin pins the local ceiling. An approved mapping passes only when every output is one the
// released rule's own mapping already allows for the exact selection: same path, required flag, delivery and private
// member, with no more bytes. Absent ceilings and widened or foreign outputs are refused.
func TestFleetR9_ReviewedCeilingWithin(t *testing.T) {
	ceiling, err := reviewedRepositoryRule().ReviewedOutputs()
	exportOK(t, err)
	clone := func() []ft.ReviewedOutput { return append([]ft.ReviewedOutput(nil), ceiling...) }

	for name, approved := range map[string][]ft.ReviewedOutput{
		"identical": clone(),
		"subset":    clone()[:1],
		"narrower": func() []ft.ReviewedOutput {
			out := clone()
			out[1].MaxBytes = 1024
			return out
		}(),
	} {
		if err := ReviewedWithin(ceiling, approved); err != nil {
			t.Fatalf("%s mapping refused: %v", name, err)
		}
	}

	refused := map[string]func() ([]ft.ReviewedOutput, []ft.ReviewedOutput){
		"absent-ceiling": func() ([]ft.ReviewedOutput, []ft.ReviewedOutput) { return nil, clone() },
		"empty-approval": func() ([]ft.ReviewedOutput, []ft.ReviewedOutput) { return ceiling, nil },
		"wider-bytes": func() ([]ft.ReviewedOutput, []ft.ReviewedOutput) {
			out := clone()
			out[0].MaxBytes++
			return ceiling, out
		},
		"foreign-path": func() ([]ft.ReviewedOutput, []ft.ReviewedOutput) {
			return ceiling, append(
				clone(),
				ft.ReviewedOutput{Path: "000007-stdout", Delivery: wire.Delivery_DELIVERY_RETURN,
					Private: "members/000007-stdout", MaxBytes: 1024},
			)
		},
		"changed-private": func() ([]ft.ReviewedOutput, []ft.ReviewedOutput) {
			out := clone()
			out[1].Private = "members/other"
			return ceiling, out
		},
		"diagnostic-returned": func() ([]ft.ReviewedOutput, []ft.ReviewedOutput) {
			out := clone()
			out[7].Delivery = wire.Delivery_DELIVERY_RETURN
			return ceiling, out
		},
		"changed-required": func() ([]ft.ReviewedOutput, []ft.ReviewedOutput) {
			out := clone()
			out[1].Required = true
			return ceiling, out
		},
		"duplicate-path": func() ([]ft.ReviewedOutput, []ft.ReviewedOutput) {
			return ceiling, append(clone(), clone()[1])
		},
		"dropped-required": func() ([]ft.ReviewedOutput, []ft.ReviewedOutput) {
			// The released rule requires the result; a mapping that omits it is not within the ceiling.
			return ceiling, clone()[1:]
		},
	}
	for name, call := range refused {
		c, approved := call()
		if err := ReviewedWithin(c, approved); err == nil {
			t.Fatalf("%s mapping passed the local ceiling", name)
		}
	}
}

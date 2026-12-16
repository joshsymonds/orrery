package fleetinstall_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/fleet"
	fi "github.com/joshsymonds/orrery/internal/fleetinstall"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
)

// Golden bytes pin the signed transfer wire shape: PascalCase keys, legacy rules without a Reviewed key, and
// Reviewed last when present. They were captured from the encoder before any change to TransferRule's encoding.
const (
	wireLegacyRules = `[{"Argv":["make","check"],` +
		`"Outputs":{"Paths":["report","dump"],"MaxBytes":128,"Return":"return","Dump":"return"},` +
		`"Profile":"profile-a","Redaction":"local","Report":"report","Uses":["code"]}]`
	wireLegacyCanonical = `{"Rules":` + wireLegacyRules + `,"Version":"orrery-transfer/1"}`
	// wireLegacyReordered has Version ahead of Rules: valid JSON, not canonical.
	wireLegacyReordered   = `{"Version":"orrery-transfer/1","Rules":` + wireLegacyRules + `}`
	wireReviewedCanonical = `{"Rules":[{"Argv":["make","check"],` +
		`"Outputs":{"Paths":["result.json","member.txt","diagnostic.log"],"MaxBytes":128,"Return":"return","Dump":"deny"},` +
		`"Profile":"profile-a","Redaction":"local","Report":"","Uses":["code"],` +
		`"Reviewed":{"Result":"result.json","Members":["member.txt"],"Diagnostic":"diagnostic.log"}}],` +
		`"Version":"orrery-transfer/1"}`
)

func wireLegacyRule() fi.TransferRule {
	return fi.TransferRule{
		Argv: []string{"make", "check"},
		Outputs: fleet.Outputs{
			Paths:    []string{"report", "dump"},
			MaxBytes: 128,
			Return:   fleet.DeliveryReturn,
			Dump:     fleet.DeliveryReturn,
		},
		Profile:   "profile-a",
		Redaction: "local",
		Report:    "report",
		Uses:      []ft.MaterialUse{ft.Code},
	}
}

func wireReviewedRule() fi.TransferRule {
	return fi.TransferRule{
		Argv: []string{"make", "check"},
		Outputs: fleet.Outputs{
			Paths:    []string{"result.json", "member.txt", "diagnostic.log"},
			MaxBytes: 128,
			Return:   fleet.DeliveryReturn,
			Dump:     fleet.DeliveryDeny,
		},
		Profile:   "profile-a",
		Redaction: "local",
		Uses:      []ft.MaterialUse{ft.Code},
		Reviewed: &fi.ReviewedRoles{
			Result:     "result.json",
			Members:    []string{"member.txt"},
			Diagnostic: "diagnostic.log",
		},
	}
}

func TestTransferWireLegacyRuleBytesPinned(t *testing.T) {
	section := fi.TransferRestrictions{Version: fi.TransferVersion, Rules: []fi.TransferRule{wireLegacyRule()}}
	data, err := section.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != wireLegacyCanonical {
		t.Fatalf("legacy wire bytes changed:\n got %s\nwant %s", data, wireLegacyCanonical)
	}
	decoded, err := fi.DecodeTransfer(data)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Rules[0].Reviewed != nil {
		t.Fatal("legacy rule decoded with a Reviewed section")
	}
	again, err := decoded.Canonical()
	if err != nil || string(again) != wireLegacyCanonical {
		t.Fatalf("legacy re-encode changed: %v %s", err, again)
	}
}

func TestTransferWireReviewedRuleBytesPinned(t *testing.T) {
	section := fi.TransferRestrictions{Version: fi.TransferVersion, Rules: []fi.TransferRule{wireReviewedRule()}}
	data, err := section.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != wireReviewedCanonical {
		t.Fatalf("reviewed wire bytes changed:\n got %s\nwant %s", data, wireReviewedCanonical)
	}
	decoded, err := fi.DecodeTransfer(data)
	if err != nil {
		t.Fatal(err)
	}
	roles := decoded.Rules[0].Reviewed
	if roles == nil || roles.Result != "result.json" || roles.Diagnostic != "diagnostic.log" ||
		len(roles.Members) != 1 || roles.Members[0] != "member.txt" {
		t.Fatalf("reviewed roles decoded wrongly: %+v", roles)
	}
	again, err := decoded.Canonical()
	if err != nil || string(again) != wireReviewedCanonical {
		t.Fatalf("reviewed re-encode changed: %v %s", err, again)
	}
}

func TestTransferWireRejectsNoncanonicalEncodings(t *testing.T) {
	reviewed := []byte(wireReviewedCanonical)
	legacy := []byte(wireLegacyCanonical)
	cases := map[string][]byte{
		"renamed reviewed key": []byte(strings.Replace(string(reviewed), `"Reviewed":{`, `"reviewed":{`, 1)),
		"upper reviewed key":   []byte(strings.Replace(string(reviewed), `"Reviewed":{`, `"REVIEWED":{`, 1)),
		"null reviewed on legacy": []byte(strings.Replace(
			string(legacy), `"Uses":["code"]}]`, `"Uses":["code"],"Reviewed":null}]`, 1)),
		"reordered top-level keys": []byte(wireLegacyReordered),
	}
	for name, data := range cases {
		if _, err := fi.DecodeTransfer(data); !errors.Is(err, fi.ErrApprovalStale) {
			t.Fatalf("%s accepted: %v", name, err)
		}
	}
}

func TestTransferWireZeroReviewedRejected(t *testing.T) {
	rule := wireReviewedRule()
	rule.Reviewed = &fi.ReviewedRoles{}
	section := fi.TransferRestrictions{Version: fi.TransferVersion, Rules: []fi.TransferRule{rule}}
	if _, err := section.Canonical(); !errors.Is(err, fi.ErrApprovalStale) {
		t.Fatalf("zero reviewed roles encoded: %v", err)
	}
}

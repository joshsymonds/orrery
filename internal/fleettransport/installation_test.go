package fleettransport

import (
	"encoding/json"
	"reflect"
	"testing"
)

// The journal pair commitment is saved in receipts as a digest, so its bytes are
// pinned here. Both expected encodings are the legacy untagged struct's bytes.
const (
	journalPairReviewedCommitment = `{"Selection":{"profile":{"Argv":null,"Tree":"","Base":"","Edits":null,"Toolchain":{"Lock":"","LockSHA256":"","Entry":"","Cache":""},"Inputs":{"Portable":null,"SiteBound":null},"Outputs":{"Paths":null,"MaxBytes":0,"Return":"","Dump":""},"Routes":null,"Locality":"","Capabilities":{"Platform":"","Tools":null,"GPU":"","ICD":"","Fork":"","Heap":""},"Exclusive":{"Host":false,"Device":false,"Resources":null},"Minimum":{"CPUCores":null,"RAMBytes":null,"GPUCount":null,"VRAMBytes":null},"Estimate":{"CPUCores":null,"RAMBytes":null,"GPUCount":null,"VRAMBytes":null}},"catalog":{"Platforms":null,"Tools":null,"GPUs":null,"ICDs":null,"Forks":null,"Entries":null},"origin":null,"freshness":{"ObservedAt":"0001-01-01T00:00:00Z","ValidUntil":"0001-01-01T00:00:00Z","Authenticated":false},"sshhost":"builder.example"},"ApprovalDigest":"approval-1","Reviewed":{"Transfer":"transfer-1","Proof":1,"Deployment":"deployment-1","Tool":{"Entry":"devenv","LockSHA256":"lock-1","ClosureSHA256":"closure-1"},"Candidate":"candidate-1","Request":"request-1","Attempt":"attempt-1","Reporter":"reporter-1","Selection":"selection-1","Outputs":"outputs-1"},"ReviewedRevision":"revision-1"}`
	journalPairEscapedCommitment  = `{"Selection":{"profile":{"Argv":null,"Tree":"","Base":"","Edits":null,"Toolchain":{"Lock":"","LockSHA256":"","Entry":"","Cache":""},"Inputs":{"Portable":null,"SiteBound":null},"Outputs":{"Paths":null,"MaxBytes":0,"Return":"","Dump":""},"Routes":null,"Locality":"","Capabilities":{"Platform":"","Tools":null,"GPU":"","ICD":"","Fork":"","Heap":""},"Exclusive":{"Host":false,"Device":false,"Resources":null},"Minimum":{"CPUCores":null,"RAMBytes":null,"GPUCount":null,"VRAMBytes":null},"Estimate":{"CPUCores":null,"RAMBytes":null,"GPUCount":null,"VRAMBytes":null}},"catalog":{"Platforms":null,"Tools":null,"GPUs":null,"ICDs":null,"Forks":null,"Entries":null},"origin":null,"freshness":{"ObservedAt":"0001-01-01T00:00:00Z","ValidUntil":"0001-01-01T00:00:00Z","Authenticated":false},"sshhost":"a\u003cb\u003e\u0026c"},"ApprovalDigest":"x\u003cy\u0026z","Reviewed":null,"ReviewedRevision":""}`
)

// TestJournalPairCommitmentIsPinned checks the exact bytes of both shapes:
// a reviewed pair with its permission, and an escaped pair with no permission.
// HTML-significant characters are escaped as encoding/json always escapes them.
func TestJournalPairCommitmentIsPinned(t *testing.T) {
	reviewed := JournalPair{
		Selection:      FixedSelection{SSHHost: "builder.example"},
		ApprovalDigest: "approval-1",
		Reviewed: &ReviewedPermission{
			Transfer:   "transfer-1",
			Proof:      1,
			Deployment: "deployment-1",
			Tool:       ReviewedTool{Entry: "devenv", LockSHA256: "lock-1", ClosureSHA256: "closure-1"},
			Candidate:  "candidate-1",
			Request:    "request-1",
			Attempt:    "attempt-1",
			Reporter:   "reporter-1",
			Selection:  "selection-1",
			Outputs:    "outputs-1",
		},
		ReviewedRevision: "revision-1",
	}
	got, err := reviewed.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != journalPairReviewedCommitment {
		t.Fatalf("reviewed commitment bytes changed:\n got %s\nwant %s", got, journalPairReviewedCommitment)
	}

	escaped := JournalPair{Selection: FixedSelection{SSHHost: "a<b>&c"}, ApprovalDigest: "x<y&z"}
	got, err = escaped.Commitment()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != journalPairEscapedCommitment {
		t.Fatalf("escaped commitment bytes changed:\n got %s\nwant %s", got, journalPairEscapedCommitment)
	}
}

// JournalPair is a plain value: its commitment bytes come from Commitment alone,
// so it has no MarshalJSON method and no struct tags that would suggest another
// encoding.
func TestJournalPairIsPlainValue(t *testing.T) {
	typ := reflect.TypeOf(JournalPair{})
	if typ.Implements(reflect.TypeOf((*json.Marshaler)(nil)).Elem()) {
		t.Fatalf("JournalPair must not implement json.Marshaler")
	}
	for i := range typ.NumField() {
		if tag := typ.Field(i).Tag; tag != "" {
			t.Fatalf("JournalPair field %s must have no struct tag, has %q", typ.Field(i).Name, tag)
		}
	}
}

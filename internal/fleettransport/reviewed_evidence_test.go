package fleettransport

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// reviewedRead is the owner evidence the controller holds for one reviewed
// attempt, projected by the production rule from the fixture's approved facts.
func reviewedRead(t *testing.T, c *reviewedOwnerCase) OwnerEvidence {
	t.Helper()
	permission, revision, err := projectReviewed(c.intent, c.access)
	if err != nil {
		t.Fatalf("project reviewed evidence: %v", err)
	}
	return OwnerEvidence{
		Intent: c.intent,
		History: fleet.History{
			Request: c.intent.Grant.Request,
			Records: []*fv.FleetRecord{c.intent.Grant.Attempt},
		},
		Binding:          "pin",
		Reviewed:         permission,
		ReviewedRevision: revision,
	}
}

// ordinaryRead is the same evidence for ordinary work, with no approved binding.
func ordinaryRead(c *reviewedOwnerCase) OwnerEvidence {
	return OwnerEvidence{
		Intent:  c.ordinary,
		History: fleet.History{Request: c.ordinary.Grant.Request, Records: []*fv.FleetRecord{c.ordinary.Grant.Attempt}},
		Binding: "pin",
	}
}

func keyOf(in Intent) Key {
	return Key{RequestID: in.Plan.Fence.GetRequestId(), AttemptID: in.Plan.Fence.GetAttemptId()}
}

// throughWire encodes a reply exactly as the stream does and decodes it again.
func throughWire(t *testing.T, reply evidenceReply) evidenceReply {
	t.Helper()
	data, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("encode reply: %v", err)
	}
	var out evidenceReply
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	return out
}

func TestFleetR9_ReviewedEvidenceProjection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)

	t.Run("approved-projects-permission-and-revision", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		permission, revision, err := projectReviewed(c.intent, c.access)
		if err != nil {
			t.Fatalf("approved reviewed attempt not projected: %v", err)
		}
		if permission == nil || *permission != c.perm || revision != c.binding.Source.Revision {
			t.Fatal("projection does not carry the approved permission and revision")
		}
	})

	t.Run("ordinary-projects-nothing", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		access := c.access
		access.Reviewed, access.Policy.Reviewed, access.Policy.ReviewedPermission = nil, nil, nil
		permission, revision, err := projectReviewed(c.ordinary, access)
		if err != nil || permission != nil || revision != "" {
			t.Fatalf("ordinary work projected reviewed evidence: %v", err)
		}
	})

	refused := map[string]func(*reviewedOwnerCase){
		"permission-absent": func(c *reviewedOwnerCase) {
			c.access.Reviewed = nil
		},
		"permission-differs-from-policy": func(c *reviewedOwnerCase) {
			other := c.perm
			other.Attempt = "other-attempt"
			c.access.Reviewed = &other
		},
		"policy-permission-absent": func(c *reviewedOwnerCase) {
			c.access.Policy.ReviewedPermission = nil
		},
		"binding-substituted": func(c *reviewedOwnerCase) {
			c.access.Policy.Reviewed = substituted(c.binding, func(b *ReviewedBinding) {
				b.Source.Files[0].SHA256 = strings.Repeat("9", 64)
			})
		},
		"fence-attempt-substituted": func(c *reviewedOwnerCase) {
			fence := proto.CloneOf(c.intent.Plan.Fence)
			fence.AttemptId = "other-attempt"
			c.intent.Plan.Fence = fence
		},
		"descriptor-without-binding": func(c *reviewedOwnerCase) {
			c.intent = c.ordinary
			c.access.Policy.Reviewed = c.binding
		},
	}
	for name, change := range refused {
		t.Run(name+"-refused", func(t *testing.T) {
			c := newReviewedOwnerCase(t, kit)
			change(c)
			if _, _, err := projectReviewed(c.intent, c.access); err == nil {
				t.Fatal("reviewed evidence projected without exact independent approval")
			}
		})
	}
}

func TestFleetR9_ReviewedEvidenceCodec(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kit := makePaper(t)
	challenge := make([]byte, 32)

	t.Run("roundtrip-carries-permission-and-revision", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		reply, err := replyFor(reviewedRead(t, c), challenge)
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		got, err := throughWire(t, reply).read(keyOf(c.intent))
		if err != nil {
			t.Fatalf("approved reply refused on read: %v", err)
		}
		if got.Reviewed == nil || *got.Reviewed != c.perm || got.ReviewedRevision != c.binding.Source.Revision {
			t.Fatal("reviewed evidence lost in the reply round trip")
		}
	})

	t.Run("ordinary-legacy-absence-unchanged", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		reply, err := replyFor(ordinaryRead(c), challenge)
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		if reply.Reviewed != nil {
			t.Fatal("ordinary reply carries a reviewed block")
		}
		got, err := throughWire(t, reply).read(keyOf(c.ordinary))
		if err != nil || got.Reviewed != nil || got.ReviewedRevision != "" {
			t.Fatalf("ordinary reply refused or changed: %v", err)
		}
	})

	// resign recomputes the canonical digest, so only the exact checks refuse.
	resign := func(t *testing.T, reply *evidenceReply) {
		t.Helper()
		digest, err := reply.Reviewed.digest()
		if err != nil {
			t.Fatalf("digest: %v", err)
		}
		reply.Reviewed.Digest = digest
	}
	refusals := map[string]func(*testing.T, *evidenceReply){
		"tampered-without-redigest": func(_ *testing.T, r *evidenceReply) {
			r.Reviewed.Permission.Deployment = "tampered"
		},
		"missing-digest": func(_ *testing.T, r *evidenceReply) {
			r.Reviewed.Digest = ""
		},
		"partial-revision": func(t *testing.T, r *evidenceReply) {
			t.Helper()
			r.Reviewed.Revision = ""
			resign(t, r)
		},
		"partial-candidate": func(t *testing.T, r *evidenceReply) {
			t.Helper()
			r.Reviewed.Permission.Candidate = ""
			resign(t, r)
		},
		"substituted-attempt": func(t *testing.T, r *evidenceReply) {
			t.Helper()
			r.Reviewed.Permission.Attempt = "other-attempt"
			resign(t, r)
		},
		"substituted-request": func(t *testing.T, r *evidenceReply) {
			t.Helper()
			r.Reviewed.Permission.Request = "other-request"
			resign(t, r)
		},
		"substituted-transfer": func(t *testing.T, r *evidenceReply) {
			t.Helper()
			r.Reviewed.Permission.Transfer = strings.Repeat("9", 64)
			resign(t, r)
		},
		"missing-block-for-reviewed-work": func(_ *testing.T, r *evidenceReply) {
			r.Reviewed = nil
		},
	}
	for name, mutate := range refusals {
		t.Run(name+"-refused", func(t *testing.T) {
			c := newReviewedOwnerCase(t, kit)
			reply, err := replyFor(reviewedRead(t, c), challenge)
			if err != nil {
				t.Fatalf("reply: %v", err)
			}
			wire := throughWire(t, reply)
			mutate(t, &wire)
			if got, err := throughWire(t, wire).read(keyOf(c.intent)); err == nil {
				t.Fatalf("tampered reviewed evidence accepted: %+v", got.Reviewed)
			}
		})
	}

	t.Run("present-on-ordinary-work-refused", func(t *testing.T) {
		c := newReviewedOwnerCase(t, kit)
		reviewed, err := replyFor(reviewedRead(t, c), challenge)
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		ordinary, err := replyFor(ordinaryRead(c), challenge)
		if err != nil {
			t.Fatalf("reply: %v", err)
		}
		ordinary.Reviewed = reviewed.Reviewed
		if _, err := throughWire(t, ordinary).read(keyOf(c.ordinary)); err == nil {
			t.Fatal("reviewed block accepted on ordinary work")
		}
	})
}

func TestFleetR9_ReviewedEvidenceStream(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := newReviewedOwnerCase(t, makePaper(t))
	peer := c.p.access.Endpoint.Worker.Snapshot()
	peer.Worker, peer.Controller = true, false
	peer.BootID, peer.Mapping = "boot", "private"
	controller := peer.Snapshot()
	controller.Worker, controller.Controller, controller.Name = false, true, "control"
	controller.Machine = &fv.FleetMachine{MachineId: "control", Incarnation: "control-1"}

	// serve answers one private read on the pipe as the controller would.
	serve := func(remote evidencePipe, read OwnerEvidence) <-chan error {
		done := make(chan error, 1)
		go func() {
			var request evidenceRequest
			if err := json.NewDecoder(remote).Decode(&request); err != nil {
				done <- err
				return
			}
			reply, err := replyFor(read, request.Challenge)
			if err == nil {
				err = json.NewEncoder(remote).Encode(reply)
			}
			done <- err
		}()
		return done
	}
	fetch := func(read OwnerEvidence, in Intent) (OwnerEvidence, error) {
		var served <-chan error
		source := ControllerSource(controller, func(_ context.Context) (EvidenceStream, error) {
			local, remote := net.Pipe()
			served = serve(evidencePipe{remote, peer}, read)
			return evidencePipe{local, controller}, nil
		})
		got, err := source(t.Context(), keyOf(in))
		if served != nil {
			if serveErr := <-served; serveErr != nil && err == nil {
				err = serveErr
			}
		}
		return got, err
	}

	got, err := fetch(reviewedRead(t, c), c.intent)
	if err != nil {
		t.Fatalf("reviewed read over the authenticated stream: %v", err)
	}
	if got.Reviewed == nil || *got.Reviewed != c.perm || got.ReviewedRevision != c.binding.Source.Revision {
		t.Fatal("reviewed evidence did not survive the authenticated stream")
	}
	if got, err = fetch(ordinaryRead(c), c.ordinary); err != nil || got.Reviewed != nil {
		t.Fatalf("ordinary read over the stream changed: %v", err)
	}
}

// TestReviewedEvidenceWireBytesArePinned pins the exact signed encoding of the
// reviewed block and its canonical digest. Each permission field keeps the name
// the untagged permission has always encoded, so the bytes never change.
func TestReviewedEvidenceWireBytesArePinned(t *testing.T) {
	permission := ReviewedPermission{
		Transfer:   "transfer",
		Proof:      7,
		Deployment: "deployment",
		Tool:       ReviewedTool{Entry: "entry", LockSHA256: "lock", ClosureSHA256: "closure"},
		Candidate:  "candidate",
		Request:    "request",
		Attempt:    "attempt",
		Reporter:   "reporter",
		Selection:  "selection",
		Outputs:    "outputs",
	}
	const encodedPermission = `{"Transfer":"transfer","Proof":7,"Deployment":"deployment",` +
		`"Tool":{"Entry":"entry","LockSHA256":"lock","ClosureSHA256":"closure"},` +
		`"Candidate":"candidate","Request":"request","Attempt":"attempt","Reporter":"reporter",` +
		`"Selection":"selection","Outputs":"outputs"}`
	evidence, err := newReviewedEvidence(permission, "revision")
	if err != nil {
		t.Fatalf("seal reviewed evidence: %v", err)
	}
	wire, err := json.Marshal(evidence)
	if err != nil {
		t.Fatalf("encode reviewed evidence: %v", err)
	}
	want := `{"permission":` + encodedPermission + `,"revision":"revision","digest":"` + evidence.Digest + `"}`
	if string(wire) != want {
		t.Fatalf("reviewed block wire bytes changed:\n got %s\nwant %s", wire, want)
	}
	digest := outputSHA([]byte(`["orrery-reviewed-evidence-v1",` + encodedPermission + `,"revision"]`))
	if evidence.Digest != digest {
		t.Fatalf("reviewed digest changed: got %s want %s", evidence.Digest, digest)
	}
}

// TestReviewedEvidenceEscapedRoundTrip carries a nonzero reply whose strings need
// JSON escapes through the wire. The decoded block re-encodes to the same bytes
// and admits exactly as sealed. A byte changed inside an escape, without a new
// digest, is refused.
func TestReviewedEvidenceEscapedRoundTrip(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := newReviewedOwnerCase(t, makePaper(t))
	permission := c.perm
	permission.Tool.Entry = "tool \"entry\"\\<&>\n\u2028\u00e9"
	permission.Outputs = "outputs\t\"quoted\"\\"
	evidence, err := newReviewedEvidence(permission, c.binding.Source.Revision)
	if err != nil {
		t.Fatalf("seal escaped reviewed evidence: %v", err)
	}
	reply := evidenceReply{
		Challenge:   []byte{1, 2, 3},
		Binding:     "pin",
		Class:       "class\"",
		Route:       "route\\",
		Files:       []string{"a\"b", "c\nd"},
		ReceiptHash: "receipt<&>",
		StagedHash:  "staged",
		Reviewed:    evidence,
	}
	wire, err := json.Marshal(reply)
	if err != nil {
		t.Fatalf("encode escaped reply: %v", err)
	}
	var decoded evidenceReply
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("decode escaped reply: %v", err)
	}
	again, err := json.Marshal(decoded)
	if err != nil || !bytes.Equal(wire, again) {
		t.Fatalf("escaped reply re-encodes differently: %v\n got %s\nwant %s", err, again, wire)
	}
	if decoded.Reviewed == nil || decoded.Reviewed.Permission != permission ||
		decoded.Reviewed.Digest != evidence.Digest {
		t.Fatal("escaped reviewed evidence lost in the wire round trip")
	}
	if _, _, err := decoded.Reviewed.admit(c.intent); err != nil {
		t.Fatalf("sealed escaped evidence refused after the round trip: %v", err)
	}

	escaped := []byte(`\u2028`)
	if bytes.Count(wire, escaped) != 1 {
		t.Fatalf("wire does not carry exactly one escaped separator: %s", wire)
	}
	tampered := bytes.Replace(wire, escaped, []byte(`\u2029`), 1)
	var refused evidenceReply
	if err := json.Unmarshal(tampered, &refused); err != nil {
		t.Fatalf("decode tampered reply: %v", err)
	}
	if _, _, err := refused.Reviewed.admit(c.intent); err == nil {
		t.Fatal("escaped reviewed evidence tampered without a new digest was accepted")
	}
}

// TestReviewedZeroValuesKeepWireNames pins that a zero permission, including
// proof zero and empty tool fields, still encodes every name and zero value and
// decodes back to the same struct.
func TestReviewedZeroValuesKeepWireNames(t *testing.T) {
	const zeroPermission = `{"Transfer":"","Proof":0,"Deployment":"",` +
		`"Tool":{"Entry":"","LockSHA256":"","ClosureSHA256":""},` +
		`"Candidate":"","Request":"","Attempt":"","Reporter":"","Selection":"","Outputs":""}`
	evidence, err := newReviewedEvidence(ReviewedPermission{}, "")
	if err != nil {
		t.Fatalf("seal zero reviewed evidence: %v", err)
	}
	wire, err := json.Marshal(evidence)
	if err != nil {
		t.Fatalf("encode zero reviewed evidence: %v", err)
	}
	want := `{"permission":` + zeroPermission + `,"revision":"","digest":"` + evidence.Digest + `"}`
	if string(wire) != want {
		t.Fatalf("zero reviewed block wire bytes changed:\n got %s\nwant %s", wire, want)
	}
	var decoded reviewedEvidence
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("decode zero reviewed evidence: %v", err)
	}
	if decoded.Permission != (ReviewedPermission{}) || decoded.Digest != evidence.Digest {
		t.Fatal("zero reviewed evidence lost in the wire round trip")
	}
}

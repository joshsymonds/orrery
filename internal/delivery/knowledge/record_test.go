package knowledge

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

const token = "ghp_000000000000000000000000000000000000"

func subject(kind v1.SubjectKind, id string) *v1.Subject { return &v1.Subject{Kind: kind, Id: id} }

func observe(e *v1.Evidence) *v1.ActRequest {
	return &v1.ActRequest{OperationId: "op", DesignId: "list", Action: &v1.ActRequest_Observe{Observe: e}}
}

func find(e *v1.Evidence) *v1.ActRequest {
	return &v1.ActRequest{OperationId: "op", DesignId: "list", Action: &v1.ActRequest_Finding{Finding: e}}
}

func resolve(r *v1.Disposition) *v1.ActRequest {
	return &v1.ActRequest{OperationId: "op", DesignId: "list", Action: &v1.ActRequest_Resolve{Resolve: r}}
}

func note(text string) *v1.ActRequest {
	return &v1.ActRequest{OperationId: "op", DesignId: "list", Action: &v1.ActRequest_Note{Note: text}}
}

func at() time.Time { return time.UnixMilli(5000) }

func record(t *testing.T, d *v1.Design, actor string, req *v1.ActRequest) {
	t.Helper()
	id, err := Record(d, invocation(t, d, actor), req, at())
	if err != nil || id != "op" {
		t.Fatalf("%s records %v: got id %q, error %v", actor, req, id, err)
	}
}

func TestRecordObservationSuppliesAttribution(t *testing.T) {
	for _, c := range []struct {
		name, actor, revision string
		given, subject        *v1.Subject
	}{
		{"own running work leaves the revision unknown", "i-left", "", nil, subject(v1.SubjectKind_SUBJECT_KIND_ASSIGNMENT, "left")},
		{
			"own Change may have moved past its last retained revision", "e-transport", "", nil,
			subject(v1.SubjectKind_SUBJECT_KIND_CHANGE, "transport"),
		},
		{"own retained work", "e-render", "rev-render", nil, subject(v1.SubjectKind_SUBJECT_KIND_CHANGE, "render")},
		{"returned contribution", "e-render", "rev-right", subject(v1.SubjectKind_SUBJECT_KIND_ASSIGNMENT, "right"), nil},
		{"candidate under Review", "r2", "rev-k2", nil, subject(v1.SubjectKind_SUBJECT_KIND_CANDIDATE, "k2")},
		{"candidate it corrects", "r2", "rev-k1", subject(v1.SubjectKind_SUBJECT_KIND_CANDIDATE, "k1"), nil},
		{"Release has its candidate's revision", "s2", "rev-k2", nil, subject(v1.SubjectKind_SUBJECT_KIND_RELEASE, "k2")},
		{"Design has no software revision", "d2", "", nil, subject(v1.SubjectKind_SUBJECT_KIND_DESIGN, "list")},
		{"Blueprint has no software revision", "e-render", "", subject(v1.SubjectKind_SUBJECT_KIND_BLUEPRINT, "empty"), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := example(t)
			want := proto.CloneOf(d)
			about := c.subject
			if about == nil {
				about = c.given
			}
			want.Observations = append(want.Observations, &v1.Observation{
				Id: "op", Actor: c.actor, Generation: 2, UnixMillis: 5000, Revision: c.revision, Origin: "reported",
				Evidence: &v1.Evidence{Text: "Seen", Limitations: "Once", Subject: about},
			})
			record(t, d, c.actor, observe(&v1.Evidence{Text: "Seen", Limitations: "Once", Subject: c.given}))
			same(t, want, d)
		})
	}
}

func TestRecordFindingLinksOnlyTheAuthorsReview(t *testing.T) {
	for actor, linked := range map[string]bool{"r2": true, "e-render": false, "d2": false} {
		t.Run(actor, func(t *testing.T) {
			d := example(t)
			// A second independent Review of the same candidate must stay untouched.
			d.Reviews = slices.Insert(d.Reviews, 0, &v1.Review{Candidate: "k2", Execution: "r-other", Generation: 2})
			want := proto.CloneOf(d)
			evidence := &v1.Evidence{
				Text: "Conforms", Blueprints: []string{"empty"}, Observations: []string{"replay"},
				Subject: subject(v1.SubjectKind_SUBJECT_KIND_CANDIDATE, "k2"),
			}
			want.Findings = append(
				want.Findings,
				&v1.Finding{
					Id:         "op",
					Actor:      actor,
					Generation: 2,
					Evidence:   evidence,
					Revision:   "rev-k2",
					UnixMillis: 5000,
				},
			)
			if linked {
				want.Reviews[2].Findings = []string{"op"}
			}
			record(t, d, actor, find(evidence))
			same(t, want, d)
		})
	}
}

func TestRecordConcernNeedsNoEvidence(t *testing.T) {
	d := example(t)
	record(t, d, "i-left", find(&v1.Evidence{Text: "I suspect a race"}))
	if f := d.Findings[len(d.Findings)-1]; f.Id != "op" || f.Evidence.Subject.GetId() != "left" {
		t.Fatal(f)
	}
}

func TestRecordDispositionKeepsTheFinding(t *testing.T) {
	for _, actor := range []string{"d2", "e-render", "r2"} {
		t.Run(actor, func(t *testing.T) {
			d := example(t)
			want := proto.CloneOf(d)
			answer := &v1.Disposition{
				Finding:      "duplicate",
				Explanation:  "Reproduced again",
				Observations: []string{"replay"},
			}
			want.Findings[0].Dispositions = append(want.Findings[0].Dispositions, answer)
			record(t, d, actor, resolve(answer))
			same(t, want, d)
		})
	}
}

func TestRecordEngineerResolvesDesignWideFinding(t *testing.T) {
	d := example(t)
	record(
		t,
		d,
		"e-render",
		resolve(&v1.Disposition{Finding: "device", Explanation: "Fixed", Observations: []string{"phone"}}),
	)
	if len(d.Findings[2].Dispositions) != 1 {
		t.Fatal(d.Findings[2])
	}
}

func TestRecordNoteLeavesHistoryToTheCaller(t *testing.T) {
	d := example(t)
	want := proto.CloneOf(d)
	record(t, d, "s2", note("Inspect the target first"))
	same(t, want, d)
}

func TestRecordRedactsWithoutChangingTheRequest(t *testing.T) {
	d := example(t)
	evidence := &v1.Evidence{Text: "Printed " + token, Limitations: "Used " + token}
	answer := &v1.Disposition{Finding: "duplicate", Explanation: "Rotated " + token}
	for _, req := range []*v1.ActRequest{observe(evidence), find(evidence), resolve(answer)} {
		before := proto.CloneOf(req)
		record(t, d, "r2", req)
		same(t, before, req)
	}
	o, f := d.Observations[len(d.Observations)-1], d.Findings[len(d.Findings)-1]
	if !o.Redacted || o.Evidence.Text != "Printed [redacted]" || o.Evidence.Limitations != "Used [redacted]" {
		t.Fatal(o)
	}
	if f.Evidence.Text != "Printed [redacted]" || f.Evidence.Limitations != "Used [redacted]" {
		t.Fatal(f)
	}
	if got := d.Findings[0].Dispositions[1].Explanation; got != "Rotated [redacted]" {
		t.Fatal(got)
	}
}

func TestRecordKeepsNoReferenceToTheRequest(t *testing.T) {
	d := example(t)
	evidence := &v1.Evidence{Text: "Seen", Observations: []string{"replay"}}
	record(t, d, "r2", observe(evidence))
	evidence.Text, evidence.Observations[0] = "Changed", "changed"
	if e := d.Observations[len(d.Observations)-1].Evidence; e.Text != "Seen" || e.Observations[0] != "replay" {
		t.Fatal(e)
	}
}

func TestRecordUsesTheActorsAgreementRevision(t *testing.T) {
	d := example(t)
	retired := observe(&v1.Evidence{Text: "Seen", Blueprints: []string{"retired"}})
	record(t, d, "r1", retired)
	if o := d.Observations[len(d.Observations)-1]; o.Generation != 1 {
		t.Fatal(o)
	}
	if _, err := Record(d, invocation(t, d, "r2"), retired, at()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Blueprint absent from revision 2 got %v", err)
	}
}

func TestRecordRefusesWithoutEffect(t *testing.T) {
	about := func(kind v1.SubjectKind, id string) *v1.ActRequest {
		return observe(&v1.Evidence{Text: "Seen", Subject: subject(kind, id)})
	}
	citing := func(id string) *v1.ActRequest {
		return find(&v1.Evidence{Text: "Seen", Observations: []string{"replay", id}})
	}
	for _, c := range []struct {
		name, actor string
		req         *v1.ActRequest
		want        error
	}{
		{"no operation", "d2", &v1.ActRequest{Action: &v1.ActRequest_Note{Note: "Seen"}}, ErrInvalid},
		{"no action", "d2", &v1.ActRequest{OperationId: "op"}, ErrInvalid},
		{"another action", "d2", &v1.ActRequest{OperationId: "op", Action: &v1.ActRequest_Publish{Publish: "k2"}}, ErrInvalid},
		{"empty observation", "d2", observe(nil), ErrInvalid},
		{"blank finding", "d2", find(&v1.Evidence{Text: " \n"}), ErrInvalid},
		{"blank note", "d2", note(" "), ErrInvalid},
		{"unexplained disposition", "d2", resolve(&v1.Disposition{Finding: "duplicate"}), ErrInvalid},
		{"subject without kind", "d2", about(v1.SubjectKind_SUBJECT_KIND_UNSPECIFIED, "render"), ErrInvalid},
		{"unknown kind", "d2", about(99, "render"), ErrInvalid},
		{"subject of another kind", "d2", about(v1.SubjectKind_SUBJECT_KIND_CHANGE, "k2"), ErrNotFound},
		{"subject without id", "d2", about(v1.SubjectKind_SUBJECT_KIND_CHANGE, ""), ErrNotFound},
		{"unpublished Release", "d2", about(v1.SubjectKind_SUBJECT_KIND_RELEASE, "k1"), ErrNotFound},
		{"retired Blueprint", "e-render", about(v1.SubjectKind_SUBJECT_KIND_BLUEPRINT, "retired"), ErrNotFound},
		{"unknown observation", "r2", citing("imagined"), ErrNotFound},
		{"unknown Blueprint", "r2", find(&v1.Evidence{Text: "Seen", Blueprints: []string{"empty", "imagined"}}), ErrNotFound},
		{"unknown finding", "d2", resolve(&v1.Disposition{Finding: "imagined", Explanation: "Fixed"}), ErrNotFound},
		{
			"unknown disposition evidence", "d2",
			resolve(&v1.Disposition{Finding: "duplicate", Explanation: "Fixed", Observations: []string{"imagined"}}), ErrNotFound,
		},
		{"unrelated observation", "r2", citing("sink-full"), ErrForbidden},
		{"another Change", "e-render", about(v1.SubjectKind_SUBJECT_KIND_CHANGE, "audit"), ErrForbidden},
		{"another Change's Blueprint", "e-render", observe(&v1.Evidence{Text: "Seen", Blueprints: []string{"logged"}}), ErrForbidden},
		{"another Assignment", "i-left", about(v1.SubjectKind_SUBJECT_KIND_ASSIGNMENT, "right"), ErrForbidden},
		{"Implementer on the Change", "i-left", about(v1.SubjectKind_SUBJECT_KIND_CHANGE, "render"), ErrForbidden},
		{"another candidate", "r2", about(v1.SubjectKind_SUBJECT_KIND_CANDIDATE, "k9"), ErrForbidden},
		{"another Release", "s2", about(v1.SubjectKind_SUBJECT_KIND_RELEASE, "k9"), ErrForbidden},
		{"Engineer on the Design", "e-render", about(v1.SubjectKind_SUBJECT_KIND_DESIGN, "list"), ErrForbidden},
		{"Engineer disposes elsewhere", "e-render", resolve(&v1.Disposition{Finding: "slow-sink", Explanation: "Fixed"}), ErrForbidden},
		{"Implementer disposes", "i-left", resolve(&v1.Disposition{Finding: "duplicate", Explanation: "Fixed"}), ErrForbidden},
		{"Shipper disposes", "s2", resolve(&v1.Disposition{Finding: "duplicate", Explanation: "Fixed"}), ErrForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := example(t)
			before := proto.CloneOf(d)
			id, err := Record(d, invocation(t, d, c.actor), c.req, at())
			if id != "" || !errors.Is(err, c.want) {
				t.Fatalf("want %v, got id %q, error %v", c.want, id, err)
			}
			same(t, before, d)
		})
	}
}

func TestRecordRefusesAnActorWithoutACommission(t *testing.T) {
	for name, actor := range map[string]*v1.Invocation{
		"none":              nil,
		"unknown role":      {Id: "x", Role: "Planner", Subject: subject(v1.SubjectKind_SUBJECT_KIND_DESIGN, "list")},
		"role's wrong kind": {Id: "x", Role: "Engineer", Subject: subject(v1.SubjectKind_SUBJECT_KIND_DESIGN, "list")},
		"missing subject":   {Id: "x", Role: "Engineer", Subject: subject(v1.SubjectKind_SUBJECT_KIND_CHANGE, "gone")},
		"other Design":      {Id: "x", Role: "Director", Subject: subject(v1.SubjectKind_SUBJECT_KIND_DESIGN, "other")},
	} {
		t.Run(name, func(t *testing.T) {
			d := example(t)
			before := proto.CloneOf(d)
			if _, err := Record(d, actor, note("Seen"), at()); !errors.Is(err, ErrForbidden) {
				t.Fatalf("got %v", err)
			}
			same(t, before, d)
		})
	}
}

func TestRecordRefusesAReviewFindingWithNoReview(t *testing.T) {
	d := example(t)
	d.Reviews = slices.DeleteFunc(d.Reviews, func(r *v1.Review) bool { return r.Execution == "r2" })
	before := proto.CloneOf(d)
	if _, err := Record(
		d,
		invocation(t, d, "r2"),
		find(&v1.Evidence{Text: "Seen"}),
		at(),
	); !errors.Is(
		err,
		ErrNotFound,
	) {
		t.Fatalf("got %v", err)
	}
	same(t, before, d)
}

func TestLongReportPreservesUnredactedAccount(t *testing.T) {
	d := example(t)
	account := strings.Repeat("case observed\n", 9000)
	record(t, d, "e-render", observe(&v1.Evidence{Text: account}))
	o := d.Observations[len(d.Observations)-1]
	if o.Redacted || o.Evidence.Text != account {
		t.Fatalf("retained %d of %d bytes, redacted=%t", len(o.Evidence.Text), len(account), o.Redacted)
	}
}

func TestEvidenceLinksOtherAgreedBehavior(t *testing.T) {
	for _, actor := range []string{"e-render", "i-left"} {
		t.Run(actor, func(t *testing.T) {
			d := example(t)
			record(t, d, actor, observe(&v1.Evidence{Text: "Also affects the log", Blueprints: []string{"logged"}}))
		})
	}
}

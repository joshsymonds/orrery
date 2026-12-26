package knowledge

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// view reads as the invocation with the given id, or as the owner when it is empty, and checks that reading left the
// record alone and handed out none of its memory.
func view(t *testing.T, d *v1.Design, actor, part, id string) *v1.Design {
	t.Helper()
	var by *v1.Invocation
	if actor != "" {
		by = invocation(t, d, actor)
	}
	before := proto.CloneOf(d)
	got, err := View(d, by, part, id)
	if err != nil {
		t.Fatalf("%s reads %q %q: %v", actor, part, id, err)
	}
	result := proto.CloneOf(got)
	scribble(got)
	same(t, before, d)
	return result
}

// scribble changes every kind of record a view can hold.
func scribble(d *v1.Design) {
	for _, a := range d.Agreements {
		a.Intent = "scribbled"
		for _, b := range a.Blueprints {
			b.Expected = "scribbled"
		}
	}
	for _, c := range d.Changes {
		c.Commission.Objective = "scribbled"
	}
	for _, a := range d.Assignments {
		a.Brief.Brief = "scribbled"
	}
	for _, c := range d.Candidates {
		c.Submission.Base = "scribbled"
	}
	for _, r := range d.Reviews {
		r.Findings = append(r.Findings, "scribbled")
	}
	for _, r := range d.Releases {
		r.Released = true
	}
	for _, i := range d.Incidents {
		i.Observed = "scribbled"
	}
	for _, o := range d.Observations {
		o.Evidence.Text = "scribbled"
	}
	for _, f := range d.Findings {
		f.Evidence.Text = "scribbled"
	}
	for _, i := range d.Invocations {
		i.Summary = "scribbled"
	}
	for _, h := range d.History {
		h.Detail = "scribbled"
	}
}

// names lists every record in a view as kind:id.
func names(d *v1.Design) string {
	var out []string
	for _, a := range d.Agreements {
		out = append(out, "agreement:"+a.OperationId)
		for _, b := range a.Blueprints {
			out = append(out, "blueprint:"+b.Id)
		}
	}
	for _, c := range d.Changes {
		out = append(out, "change:"+c.Commission.Id)
	}
	for _, a := range d.Assignments {
		out = append(out, "assignment:"+a.Brief.Id)
	}
	for _, c := range d.Candidates {
		out = append(out, "candidate:"+c.Submission.Id)
	}
	for _, r := range d.Reviews {
		out = append(out, "review:"+r.Execution)
	}
	for _, r := range d.Releases {
		out = append(out, "release:"+r.Candidate)
	}
	for _, o := range d.Observations {
		out = append(out, "observation:"+o.Id)
	}
	for _, f := range d.Findings {
		out = append(out, "finding:"+f.Id)
	}
	for _, i := range d.Invocations {
		out = append(out, "invocation:"+i.Id)
	}
	for _, h := range d.History {
		out = append(out, "history:"+h.OperationId)
	}
	for _, w := range d.Waits {
		out = append(out, "wait:"+w.Reason.Event)
	}
	for _, s := range d.Signals {
		out = append(out, "signal:"+s.Event)
	}
	for _, n := range d.Notices {
		out = append(out, "notice:"+n.Id)
	}
	if d.Delivered != nil {
		out = append(out, "delivered")
	}
	return strings.Join(out, " ")
}

func TestViewOwnerReadsEverything(t *testing.T) {
	d := example(t)
	same(t, d, view(t, d, "", "", ""))
}

func TestViewScopesEachPart(t *testing.T) {
	for _, c := range []struct{ actor, part, want string }{
		{"e-render", "agreement", "agreement:amend blueprint:empty"},
		{
			"e-render", "work", "change:render assignment:left assignment:right candidate:k1 candidate:k2 review:r1 review:r2 " +
				"invocation:e-render invocation:i-left invocation:i-right invocation:r1 invocation:r2 invocation:s2 " +
				"wait:phone wait:reset signal:phone notice:n-right notice:n-read",
		},
		{"e-render", "releases", "release:k2"},
		{"e-render", "observations", "observation:replay observation:wire-log observation:left-try observation:phone"},
		{"e-render", "findings", "finding:duplicate finding:old-null finding:device"},
		{"e-render", "history", "history:agree-list history:marker-note history:install history:bare"},
		{"i-left", "agreement", "agreement:amend blueprint:empty"},
		{"i-left", "work", "assignment:left invocation:i-left"},
		{"i-left", "releases", ""},
		{"i-left", "observations", "observation:left-try"},
		// Its Change realizes the Blueprint this finding is about.
		{"i-left", "findings", "finding:old-null"},
		{"i-left", "history", "history:marker-note"},
		{"r2", "agreement", "agreement:amend blueprint:empty blueprint:receipt blueprint:logged"},
		{
			"r2", "work", "change:render change:transport assignment:left assignment:right candidate:k1 candidate:k2 " +
				"review:r1 review:r2 invocation:e-render invocation:e-transport invocation:i-left invocation:i-right " +
				"invocation:r1 invocation:r2 invocation:s2 wait:phone wait:reset signal:phone notice:n-right notice:n-read",
		},
		{
			"r2", "observations",
			"observation:replay observation:wire-log observation:wire-idle observation:left-try observation:phone",
		},
		{"r2", "findings", "finding:duplicate finding:old-null finding:device"},
		{"r9", "findings", "finding:old-null finding:device finding:slow-sink"},
		{"r9", "releases", "release:k9"},
		{"s2", "releases", "release:k2"},
		{"s2", "history", "history:agree-list history:marker-note history:install history:bare"},
		{
			"d2", "agreement",
			"agreement:agree-list blueprint:empty blueprint:retired " +
				"agreement:amend blueprint:empty blueprint:receipt blueprint:logged",
		},
		{"d2", "releases", "release:k2 release:k9 delivered"},
		{"d2", "findings", "finding:duplicate finding:old-null finding:device finding:slow-sink"},
		{"", "history", "history:agree-list history:marker-note history:install history:bare history:sink-note"},
	} {
		t.Run(c.actor+" "+c.part, func(t *testing.T) {
			d := example(t)
			got := view(t, d, c.actor, c.part, "")
			if names(got) != c.want {
				t.Fatalf("want %s\ngot  %s", c.want, names(got))
			}
			if got.Generation != 2 || got.Execution != v1.ExecutionIntent_EXECUTION_INTENT_ACTIVE {
				t.Fatalf("a reader cannot tell which revision is current: %v", got)
			}
		})
	}
}

// Only who decides about a Release reads its incidents. An index keeps the open ones, without their evidence.
func TestViewShowsIncidentsToWhoDecides(t *testing.T) {
	d := example(t)
	incident := func(id, candidate string, resolved int64) *v1.ReleaseIncident {
		return &v1.ReleaseIncident{
			Id: id, Candidate: candidate, Resolved: resolved, Evidence: []string{"effect"},
			Actions: []*v1.IncidentAction{{Name: "retry"}},
		}
	}
	d.Incidents = []*v1.ReleaseIncident{
		incident("over", "k2", 1), incident("mine", "k2", 0), incident("other", "k9", 0),
	}
	for _, c := range []struct{ actor, part, id, want string }{
		{"", "releases", "", "over mine other"},
		{"d2", "index", "", "mine other"},
		{"d2", "releases", "over", "over"},
		{"d2", "releases", "k2", "over mine"},
		{"s2", "releases", "", "over mine"},
		{"s2", "index", "", "mine"},
		{"e-render", "releases", "", ""},
		{"r2", "index", "", ""},
		{"i-left", "index", "", ""},
	} {
		read := view(t, d, c.actor, c.part, c.id).Incidents
		got := make([]string, 0, len(read))
		for _, i := range read {
			got = append(got, i.Id)
			if brief := len(i.Evidence) == 0 && len(i.Actions) == 0; brief != (c.part == "index" && c.id == "") {
				t.Errorf("%s reads %s %s: detail left out %t", c.actor, c.part, i.Id, brief)
			}
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s reads %s %s: got %v, want %s", c.actor, c.part, c.id, got, c.want)
		}
	}
}

func TestViewFollowsCitationsToTheirEvidence(t *testing.T) {
	d := example(t)
	// The Engineer sees finding device, which cites phone, which annotates sink-full from an unrelated Change.
	d.Observations[5].Evidence.Observations = []string{"sink-full"}
	got := names(view(t, d, "e-render", "observations", ""))
	if !strings.Contains(got, "observation:sink-full") || strings.Contains(got, "observation:wire-idle") {
		t.Fatal(got)
	}
	d = example(t)
	d.Findings[0].Dispositions[0].Observations = []string{"sink-full"}
	got = names(view(t, d, "e-render", "observations", ""))
	if !strings.Contains(got, "observation:sink-full") || strings.Contains(got, "observation:wire-idle") {
		t.Fatal(got)
	}
}

func TestViewKeepsAnAmendedReadersOwnAgreement(t *testing.T) {
	got := view(t, example(t), "r1", "agreement", "")
	want := "agreement:agree-list blueprint:empty blueprint:retired " +
		"agreement:amend blueprint:empty blueprint:receipt blueprint:logged"
	if names(got) != want {
		t.Fatal(names(got))
	}
}

// firstAgreement reads the oldest agreement the actor is shown.
func firstAgreement(t *testing.T, d *v1.Design, actor string) *v1.AgreeRequest {
	t.Helper()
	got := view(t, d, actor, "agreement", "")
	if len(got.Agreements) == 0 {
		t.Fatalf("%s is shown no agreement", actor)
	}
	return got.Agreements[0]
}

func TestViewGivesImplementerOnlyWhatItsBriefNeeds(t *testing.T) {
	d := example(t)
	want := &v1.AgreeRequest{
		OperationId: "amend", DesignId: "list", ExpectedGeneration: 1, Base: "base1", Checks: []string{"./check"},
		Constraints: "No network", Blueprints: d.Agreements[1].Blueprints[:1],
	}
	same(t, want, firstAgreement(t, d, "i-left"))
	if a := firstAgreement(t, d, "e-render"); a.Intent == "" || len(a.Profiles) != 0 {
		t.Fatal(a)
	}
	if a := firstAgreement(t, d, "d2"); len(a.Profiles) != 1 {
		t.Fatal(a)
	}
}

func TestViewSelectsOneRecordInFull(t *testing.T) {
	d := example(t)
	for _, c := range []struct{ actor, part, id, want string }{
		{"", "", "k2", "candidate:k2 review:r2 release:k2"},
		{"e-render", "agreement", "empty", "agreement:amend blueprint:empty"},
		{"d2", "agreement", "agree-list", "agreement:agree-list blueprint:empty blueprint:retired"},
		{"d2", "agreement", "empty", "agreement:agree-list blueprint:empty agreement:amend blueprint:empty"},
		{"e-render", "work", "render", "change:render"},
		{"e-render", "work", "left", "assignment:left"},
		{"e-render", "work", "i-left", "assignment:left invocation:i-left"},
		{"r2", "work", "k1", "candidate:k1 review:r1"},
		{"e-render", "work", "phone", "wait:phone signal:phone"},
		{"e-render", "work", "n-read", "notice:n-read"},
		{"e-render", "observations", "wire-log", "observation:wire-log"},
		{"e-render", "findings", "device", "finding:device"},
		{"e-render", "history", "marker-note", "history:marker-note"},
		{"s2", "releases", "k2", "release:k2"},
		{"e-render", "index", "device", "finding:device"},
	} {
		t.Run(c.actor+" "+c.part+" "+c.id, func(t *testing.T) {
			if got := names(view(t, d, c.actor, c.part, c.id)); got != c.want {
				t.Fatalf("want %s\ngot  %s", c.want, got)
			}
		})
	}
	if got := view(
		t,
		d,
		"e-render",
		"findings",
		"duplicate",
	).Findings; len(got) != 1 ||
		!proto.Equal(d.Findings[0], got[0]) {
		t.Fatal(got)
	}
}

func TestViewDefaultsToAnIndexOfWhatIsOutstanding(t *testing.T) {
	d := example(t)
	got := view(t, d, "e-render", "", "")
	same(t, view(t, d, "e-render", "index", ""), got)
	want := "agreement:amend blueprint:empty change:render assignment:left assignment:right candidate:k1 candidate:k2 " +
		"review:r1 review:r2 release:k2 observation:replay observation:wire-log observation:left-try observation:phone " +
		"finding:duplicate finding:old-null finding:device invocation:e-render invocation:i-left invocation:i-right " +
		"invocation:r1 invocation:r2 invocation:s2 wait:phone notice:n-right"
	if names(got) != want {
		t.Fatalf("want %s\ngot  %s", want, names(got))
	}
	c := got.Changes[0]
	if c.Commission.Objective != "Repair empty list" || c.Revision != "rev-render" || c.Candidate != "k2" ||
		c.Conditions[0].Value == nil || *c.Conditions[0].Value || got.Agreements[0].Base != "base1" ||
		len(got.Findings[0].Dispositions) != 1 || got.Releases[0].Attempts[0].Uncertainty != "Reply lost" {
		t.Fatalf("a successor cannot resume from %v", got)
	}
}

func TestViewIndexStaysCompact(t *testing.T) {
	d := example(t)
	long := strings.Repeat("é", 5000)
	many := slices.Repeat([]string{"example/path/file.go"}, 1000)
	d.Agreements[1].Intent, d.Agreements[1].Constraints, d.Agreements[1].Blueprints[0].Expected = long, long, long
	d.Agreements[1].Blueprints[0].References = many
	d.Changes[0].Commission.Objective, d.Changes[0].Commission.Owned = long, many
	d.Changes[0].Conditions[0].Reason = long
	d.Assignments[0].Brief.Brief, d.Assignments[0].Brief.Title = long, long
	d.Assignments[0].Brief.Owned, d.Assignments[0].Paths = many, many
	d.Candidates[1].Submission.Inputs = many
	d.Releases[0].Attempts[0].Uncertainty = long
	d.Observations[0].Evidence.Text, d.Observations[0].Evidence.Limitations = long, long
	d.Observations[0].Argv, d.Observations[0].Artifacts = many, many
	d.Findings[0].Evidence.Text, d.Findings[0].Dispositions[0].Explanation = long, long
	d.Invocations[1].Summary, d.Invocations[1].Fault, d.Invocations[1].Paths = long, long, many
	d.Waits[0].Reason.Detail = long
	d.Reviews[0].Plan = &v1.ReviewPlan{Markers: long, Gaps: long}
	d.Invocations[1].ReviewTask = &v1.ReviewTask{Verdicts: []*v1.Verdict{{Evidence: long}}}
	d.Findings[0].Claim = &v1.Claim{Reproduce: long}
	for _, actor := range []string{"", "e-render"} {
		got := view(t, d, actor, "index", "")
		text, err := protojson.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if n := utf8.RuneCount(text); n > 12000 {
			t.Fatalf("index for %q has %d characters: %s", actor, n, text)
		}
		if len(got.Observations) == 0 {
			t.Fatalf("index for %q lists no observations", actor)
		}
		o := got.Observations[0].Evidence.Text
		if !strings.HasPrefix(o, "éé") || !strings.HasSuffix(o, "…") {
			t.Fatalf("shortened text does not say so: %q", o)
		}
	}
	if view(t, d, "e-render", "observations", "replay").Observations[0].Evidence.Text != long {
		t.Fatal("detail is not retrievable")
	}
}

func TestViewIndexLetsReviewerChallengeFirst(t *testing.T) {
	d := example(t)
	summary := func(v *v1.Design) string { return invocation(t, v, "e-render").Summary }
	if got := summary(view(t, d, "r2", "", "")); got != "" {
		t.Fatalf("index opens with the author's account %q", got)
	}
	if summary(view(t, d, "r2", "work", "")) == "" || summary(view(t, d, "d2", "", "")) == "" {
		t.Fatal("the author's account is not retrievable")
	}
}

func TestViewRefuses(t *testing.T) {
	d := example(t)
	for _, c := range []struct {
		name, actor, part, id string
		want                  error
	}{
		{"unknown part", "e-render", "transcript", "", ErrInvalid},
		{"unknown part for the owner", "", "transcript", "", ErrInvalid},
		{"unknown record", "e-render", "findings", "imagined", ErrNotFound},
		{"record of another part", "e-render", "findings", "replay", ErrNotFound},
		{"unknown record for the owner", "", "", "imagined", ErrNotFound},
		{"record outside the commission", "e-render", "observations", "sink-full", ErrForbidden},
		{"Change outside the commission", "i-left", "work", "render", ErrForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			var by *v1.Invocation
			if c.actor != "" {
				by = invocation(t, d, c.actor)
			}
			if got, err := View(d, by, c.part, c.id); got != nil || !errors.Is(err, c.want) {
				t.Fatalf("want %v, got %v, error %v", c.want, got, err)
			}
		})
	}
	if _, err := View(d, &v1.Invocation{Id: "x", Role: "Planner"}, "", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unknown role got %v", err)
	}
}

func TestCommissionedIntegrationCanRetrieveTheOtherRevision(t *testing.T) {
	d := example(t)
	d.Candidates = nil
	c := change(d, "render")
	if err := protojson.Unmarshal([]byte(`{"id":"render","integrates":["transport"]}`), c.Commission); err != nil {
		t.Fatalf("Director could not name the work to integrate: %v", err)
	}
	got := view(t, d, "e-render", "work", "transport")
	if len(got.Changes) != 1 || got.Changes[0].Revision != "rev-transport" {
		t.Fatal(got)
	}
	if _, err := View(d, invocation(t, d, "e-render"), "work", "audit"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unrelated change: %v", err)
	}
}

func TestAnswersStayWithTheirQuestions(t *testing.T) {
	d := example(t)
	d.Signals = append(
		d.Signals,
		&v1.Signal{Event: "phone", QuestionId: "owner-only", Detail: "Separate owner decision"},
	)
	got := view(t, d, "e-render", "work", "phone")
	if len(got.Signals) != 1 || got.Signals[0].QuestionId != "" {
		t.Fatal(got.Signals)
	}
}

func TestIndexBoundsObservationHistory(t *testing.T) {
	d := example(t)
	for range 200 {
		o := proto.CloneOf(d.Observations[0])
		o.Id = "another"
		d.Observations = append(d.Observations, o)
	}
	got := view(t, d, "", "index", "")
	if got.ObservationCount != int64(len(d.Observations)) || len(got.Observations) > 20 {
		t.Fatalf("index repeated %d observations", len(got.Observations))
	}
	if len(view(t, d, "", "observations", "").Observations) != len(d.Observations) {
		t.Fatal("history lost")
	}
}

func TestReviewerCannotReadEngineerCapture(t *testing.T) {
	d := example(t)
	o := d.Observations[0]
	o.Actor, o.Argv = "e-render", []string{"author-test"}
	for _, part := range []string{"", "observations"} {
		for _, got := range view(t, d, "r2", part, "").Observations {
			if got.Id == o.Id {
				t.Fatalf("%q exposed Engineer capture", part)
			}
		}
	}
	if _, err := View(d, invocation(t, d, "r2"), "observations", o.Id); !errors.Is(err, ErrForbidden) {
		t.Fatalf("named access: %v", err)
	}
	if len(view(t, d, "d2", "observations", o.Id).Observations) != 1 {
		t.Fatal("lost Director access")
	}
}

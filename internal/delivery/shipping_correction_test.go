package delivery

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/delivery/brief"
	"github.com/joshsymonds/vada/internal/delivery/workspace"
	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

// The two independently reviewed revisions require an adapter together.
// Both the policy and a Shipper can test that interaction.
const (
	adapterCheck = "./list | ./notes"
	strictReader = "#!/bin/sh\nif test -x ./adapter; then exec ./adapter; fi\ngrep -Fxq null\n"
	emptyReader  = "#!/bin/sh\ngrep -Fxq -e null -e '[]' && echo empty\n"
)

func (y *yard) magnum(configured bool) string {
	y.t.Helper()
	return y.magnumDesigns(configured, intended(publicationRequired))
}

func (y *yard) magnumDesigns(configured bool, configure func(*v1.Design)) string {
	y.t.Helper()
	y.policy = map[string]any{"limit": 2, "base": "refs/heads/main"}
	if configured {
		y.policy["interface"] = []any{map[string]string{
			"id": "adapter", "command": adapterCheck, "assertion": "The reader accepts an empty list",
		}}
	}
	y.write("notes", "#!/bin/sh\ncat\n")
	y.agree()
	y.move()
	for _, id := range []string{"list", "notes"} {
		value := strictReader
		if id == "list" {
			value = shippedList
		}
		y.design(id, y.commit(y.base, map[string]string{id: value}), configure)
		if err := y.allowDelivery(id); err != nil {
			y.t.Fatal(err)
		}
		y.deliveryStep(id, "members", `{"audience":{"source":"observed","members":[
			{"target":"artifact:source","state":"AUDIENCE_STATE_REQUIRED"},
			{"target":"service:app","state":"AUDIENCE_STATE_REQUIRED"}]}}`)
	}
	y.settle()
	y.wantStates("active list notes")
	return y.lane().Batches[0].Id
}

func TestMagnumConfiguredFailure(t *testing.T) {
	y := newYard(t)
	id := y.magnum(true)
	y.restart(nil)
	y.settle()
	s := y.state(id)
	if len(s.Findings) != 1 || len(s.Releases) != 0 {
		t.Fatalf("want one routed Finding before release, got %v and %v", s.Findings, s.Releases)
	}
	f := s.Findings[0]
	k := s.Candidates[0]
	if f.CorrectionChange != combinationChange || f.Revision != k.Revision ||
		!slices.Equal(f.Evidence.Observations, k.Checks) || len(k.Checks) != 1 ||
		s.attempt(k.Checks[0]).Status.Phase != failed {
		t.Fatal("missing failed check evidence", f)
	}
	y.rejectUnchanged(id)
	y.fixAssembly(id)
	y.settle()
	if s = y.state(id); len(s.Reviews) != 0 || len(s.Releases) != 1 || len(s.Candidates[1].Checks) != 1 ||
		s.attempt(s.Candidates[1].Checks[0]).Status.Phase != passed {
		t.Fatal("correction did not earn its own check", s.Candidates, s.Releases)
	}
}

func (y *yard) fixAssembly(id string) string {
	y.t.Helper()
	s := y.state(id)
	i := s.invocation(s.change(combinationChange).Engineer)
	if i.State != queued || i.Base != s.Candidates[0].Revision ||
		!strings.Contains(brief.Prompt(s.Design, i), s.Findings[0].Id) {
		y.t.Fatal("wrong correction checkout or missing Finding", i)
	}
	if y.waking(id, i.Cause) != 1 {
		y.t.Fatal("restarted correction", s.Invocations)
	}
	fixed := y.commit(i.Base, map[string]string{"adapter": emptyReader})
	dir := y.target("engineer")
	if err := workspace.Checkout(y.t.Context(), y.repo, dir, fixed); err != nil {
		y.t.Fatal(err)
	}
	y.edit(id, func(s *state) {
		e := s.invocation(i.Id)
		if err := y.started(y.t.Context(), s, e, enginehost.StepStart{Workspace: dir, Host: y.host}); err != nil {
			y.t.Fatal(err)
		}
		if err := y.actAs(s, e, &v1.ActRequest{OperationId: "fix", Action: &v1.ActRequest_Submit{
			Submit: &v1.Submission{Id: "corrected"},
		}}); err != nil {
			y.t.Fatal(err)
		}
	})
	y.restart(nil)
	y.edit(id, func(s *state) {
		e := s.invocation(i.Id)
		e.Status, e.Revision = ready, y.commit(fixed, map[string]string{"late": "after submission"})
		y.end(y.t.Context(), s, e, store.StepRow{})
		if s.change(combinationChange).Engineer != i.Id {
			y.t.Fatal("duplicate Engineer after ready return")
		}
	})
	return fixed
}

func TestMagnumShipperFailure(t *testing.T) {
	y := newYard(t)
	id := y.magnumDesigns(false, func(d *v1.Design) {
		intended(publicationRequired)(d)
		d.DirectorSession = ""
	})
	if y.state(id).DirectorSession != "" {
		t.Fatal("expected unbound combination")
	}
	// Withhold the command after submission but before host acceptance.
	file := y.target("forbidden")
	y.deliveryStep(id, "withheld", fmt.Sprintf(`{"capture":{"argv":["touch",%q],"async":true}}`, file))
	y.tell("list", "pause", &v1.ShippingInstruction{Text: "Wait", Hold: true})
	y.pass(id)
	y.tell("list", "resume", &v1.ShippingInstruction{Withdraw: "pause"})
	y.restart(nil)
	if a := y.state(id).attempt("withheld"); a.Ended == 0 || a.Status.Phase != dispatchWithheld {
		t.Fatal("write was not withheld", a)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("unexpected effect", err)
	}
	check := y.shipperDefect(id)
	// A lost receipt or a live command must still keep this Release open.
	s := y.state(id)
	a := s.attempt("withheld")
	a.Cancel, a.Status.Phase = "", uncertain
	if s.beforePublication(s.Releases[0]) {
		t.Fatal("lost receipt allowed replacement")
	}
	a.Ended, a.Status.Phase = 0, running
	if s.beforePublication(s.Releases[0]) {
		t.Fatal("live command allowed replacement")
	}
	y.routeAdapter(id)
	fixed := y.fixAssembly(id)
	y.settle()
	y.publishAdapter(id, fixed, check)
}

func TestMagnumMovedRetest(t *testing.T) {
	y := newYard(t)
	id := y.magnum(false)
	check := y.shipperDefect(id)
	y.routeAdapter(id)
	for _, member := range []string{"list", "notes"} {
		y.amend(member, "source-only", "service:app", v1.AudienceState_AUDIENCE_STATE_EXCLUDED)
	}
	fixed := y.fixAssembly(id)
	y.settle()
	y.main(map[string]string{"guide": "new"})
	if _, err := y.deliveryAction(id, "stale-probe", check); err == nil {
		t.Fatal("permitted stale assembly")
	}
	y.restart(nil)
	y.settle()
	y.wantStates("dissolved list notes; active list notes")
	s := y.state(y.lane().Batches[1].Id)
	if len(s.Releases) != 1 || !slices.Equal(s.Releases[0].Destinations, []string{"artifact:source"}) {
		t.Fatal("did not narrow destinations", s.Releases)
	}
	if len(s.Findings) != 1 || len(s.Findings[0].Evidence.Observations) != 1 {
		t.Fatal("lost correction before independent retest", s.Releases, s.Findings)
	}
	y.git("merge-base", "--is-ancestor", fixed, s.Releases[0].Revision)
	y.publishAdapter(s.id, s.Releases[0].Revision, check)
}

func (y *yard) shipperDefect(id string) string {
	y.t.Helper()
	t := y.t
	check := fmt.Sprintf(`{"capture":{"argv":["sh","-ec",%q],"readback":true}}`, adapterCheck)
	if got := y.deliveryStep(id, "probe", check); got.Observation.GetExitCode() == 0 {
		t.Fatal("control unexpectedly passed", got)
	}
	y.deliveryStep(
		id,
		"missing-adapter",
		`{"finding":{"text":"Missing adapter for this pair","observations":["probe"]}}`,
	)
	if _, err := y.deliveryAction(
		id,
		"wrong-role",
		`{"correct":{"change":"combination","finding":"missing-adapter"}}`,
	); err == nil {
		t.Fatal("Shipper took a Director action")
	}
	const ask = `{"ask":{"event":"correction:missing-adapter","detail":"Repair the combined consumer"}}`
	y.deliveryStep(id, "route", ask)
	if _, err := y.deliveryAction(id, "premature", `{"capture":{"argv":["true"]}}`); err == nil {
		t.Fatal("write while Director decision pending")
	}
	y.restart(nil)
	y.deliveryStep(id, "route", ask)
	y.settle()
	y.edit(id, func(s *state) {
		sh := s.invocation(s.Releases[0].Execution)
		sh.State, sh.Status = ended, blocked
		s.shipped(t.Context(), sh)
	})
	s := y.state(id)
	if s.DirectorSession == "" {
		y.restoreCombinationDirector(id)
		s = y.state(id)
	}
	var questions []string
	for _, n := range s.Notices {
		if n.Recipient == s.DirectorSession && n.QuestionId == "route" {
			questions = append(questions, brief.Notice(s.Design, n))
		}
	}
	if len(questions) != 1 || !strings.Contains(questions[0], `"change":"combination"`) {
		t.Fatalf("combined Director needs one actionable question, got %v", questions)
	}
	return check
}

func (y *yard) routeAdapter(id string) {
	y.t.Helper()
	y.edit(id, func(s *state) {
		r := s.Releases[0]
		sh := s.invocation(r.Execution)
		d := s.invocation(s.DirectorSession)
		req := &v1.ActRequest{OperationId: "route-defect", Action: &v1.ActRequest_Correct{
			Correct: &v1.Correction{Change: combinationChange, Finding: "missing-adapter"},
		}}
		if err := y.actAs(s, d, req); err != nil {
			y.t.Fatal(err)
		}
		if err := y.actAs(s, d, req); err == nil || s.authorized(sh) || s.waitingForAnswer(sh.Id) {
			y.t.Fatal("duplicate correction, obsolete publisher or outstanding wait", s.Waits)
		}
	})
	y.restart(nil)
	y.settle()
}

func (y *yard) publishAdapter(id, fixed, check string) {
	y.t.Helper()
	s := y.state(id)
	if len(s.Releases) != 1 || len(s.Reviews) != 0 || s.Releases[0].Revision != fixed {
		y.t.Fatalf("expected only corrected Release %s, got %v", fixed, s.Releases)
	}
	r := s.Releases[0]
	current := s.invocation(r.Execution)
	if !strings.Contains(brief.Prompt(s.Design, current), "correction:<finding-id>") ||
		slices.ContainsFunc(s.Invocations, func(i *v1.Invocation) bool {
			return i.Role == shipper && i != current && (live(i) || i.Subject.Id == r.Candidate)
		}) {
		y.t.Fatal("unexpected Shipper starts or missing correction instructions", s.Invocations)
	}
	view, err := y.acceptanceView(y.t.Context(), s, r.Candidate)
	if err != nil || !view.Accepted || view.Revision != fixed || len(view.Sources) != 2 {
		y.t.Fatal("wrong acceptance", view, err)
	}
	remote := y.target("remote.git")
	y.git("init", "-q", "--bare", remote)
	write := fmt.Sprintf(
		`{"capture":{"argv":["sh","-ec","git rev-parse HEAD >> \"$1\" && git push -q \"$2\" HEAD:refs/heads/main","push",%q,%q]}}`,
		y.target("pushes"),
		remote,
	)
	_, err = y.deliveryAction(id, "untested", write)
	refusedWith(y.t, err, "retest "+s.Findings[0].Id)
	got := y.deliveryStep(id, "retest", check).Observation
	if got.GetExitCode() != 0 || got.Revision != fixed || strings.TrimSpace(got.Evidence.Text) != "empty" {
		y.t.Fatal("wrong retest", got)
	}
	y.rejectStaleRetest(id)
	if _, err := y.deliveryAction(id, "no-comparison", write); err == nil {
		y.t.Fatal("a bare exit passed for independent assessment")
	}
	y.deliveryStep(
		id,
		"verified",
		fmt.Sprintf(
			`{"observe":{"text":"Adapter now works on this pair","observations":[%q,"retest"]}}`,
			s.Findings[0].Evidence.Observations[0],
		),
	)
	y.hold("list")
	if _, err := y.deliveryAction(id, "held", write); err == nil {
		y.t.Fatal("ignored a source hold")
	}
	y.unhold()
	y.deliverAdapter(id, fixed, write, remote)

	if len(y.lane().Batches) > 1 {
		y.wantRebasedPair()
	} else {
		y.wantStates("released list notes")
	}
	for _, member := range []string{"list", "notes"} {
		source := y.state(member)
		if len(source.Reviews) != 1 || len(source.Candidates) != 1 || !y.released(member).Released ||
			y.released(member).Revision != fixed || len(y.released(member).Attempts) != len(r.Destinations) {
			y.t.Fatal("missing shared publication or repeated review", member, source.Releases)
		}
	}
}

func TestMagnumMovesDuringCorrection(t *testing.T) {
	y := newYard(t)
	id := y.magnum(true)
	for _, member := range []string{"list", "notes"} {
		y.amend(member, "app-only", "artifact:source", v1.AudienceState_AUDIENCE_STATE_EXCLUDED)
	}
	y.wantStates("active list notes")
	y.main(map[string]string{"moved": "another change"})
	y.restart(nil)
	y.settle()
	if y.state(id).closed() {
		t.Fatal("main abandoned the routed correction")
	}
	fixed := y.fixAssembly(id)
	y.settle()
	y.wantStates("dissolved list notes; active list notes")
	current := y.state(y.lane().Batches[1].Id)
	if len(current.Releases) != 1 || len(current.Reviews) != 0 || len(current.Candidates[0].Checks) != 1 ||
		current.attempt(current.Candidates[0].Checks[0]).Status.Phase != passed ||
		!slices.Equal(current.Releases[0].Destinations, []string{"service:app"}) {
		t.Fatal("missing new checks or lost correction", current.Releases, current.Findings)
	}
	y.git("merge-base", "--is-ancestor", fixed, current.Releases[0].Revision)
	y.git("merge-base", "--is-ancestor", "main", current.Releases[0].Revision)
}

func (y *yard) deliverAdapter(id, fixed, write, remote string) {
	y.t.Helper()
	y.deliveryStep(id, "push", write)
	y.restart(nil)
	y.deliveryStep(id, "push", write)
	y.holds("pushes", fixed+"\n")
	if s := y.state(id); s.beforePublication(s.Releases[0]) {
		y.t.Fatal("accepted push allowed replacement before confirmation")
	}
	got := y.deliveryStep(
		id,
		"read-source",
		fmt.Sprintf(
			`{"capture":{"argv":["git","--git-dir",%q,"rev-parse","refs/heads/main"],"readback":true}}`,
			remote,
		),
	)
	if strings.TrimSpace(got.Observation.Evidence.Text) != fixed {
		y.t.Fatal("wrong revision published", got)
	}
	y.deliveryStep(
		id,
		"source",
		`{"confirm":{"destination":"artifact:source","observation":"read-source","explanation":"Remote holds exact revision","health":"healthy"}}`,
	)
	y.restart(nil)
	y.settle()
	if len(y.released("list").Destinations) == 1 {
		_, err := y.deliveryAction(
			id, "excluded",
			`{"confirm":{"destination":"service:app","observation":"read-source","explanation":"excluded"}}`,
		)
		refusedWith(y.t, err, "owed destination")
		return
	}
	if y.released("list").Released || y.released("notes").Released {
		y.t.Fatal("closed before app delivery")
	}
	y.deliveryStep(id, "install", fmt.Sprintf(`{"capture":{"argv":["cp","adapter",%q]}}`, y.target("app")))
	got = y.deliveryStep(
		id,
		"independent",
		fmt.Sprintf(`{"capture":{"argv":["sh","-ec","./list | \"$1\"","verify",%q],"readback":true}}`, y.target("app")),
	)
	if strings.TrimSpace(got.Observation.Evidence.Text) != "empty" {
		y.t.Fatal("app missing adapter", got)
	}
	y.deliveryStep(
		id,
		"done",
		`{"confirm":{"destination":"service:app","observation":"independent","explanation":"Adapter installed","health":"healthy"}}`,
	)
	y.settle()
	y.holds("pushes", fixed+"\n")
}

func (y *yard) rejectUnchanged(id string) {
	y.t.Helper()
	t := y.t
	s := y.state(id)
	e := s.invocation(s.change(combinationChange).Engineer)
	e.State, e.Workspace = running, y.target("untouched")
	if err := workspace.Checkout(t.Context(), y.repo, e.Workspace, e.Base); err != nil {
		t.Fatal(err)
	}
	err := y.actAs(
		s,
		e,
		&v1.ActRequest{OperationId: "same", Action: &v1.ActRequest_Submit{Submit: &v1.Submission{Id: "same"}}},
	)
	refusedWith(t, err, "unchanged")
}

func TestMagnumShipperDecision(t *testing.T) {
	y := newYard(t)
	id := y.magnum(false)
	y.shipperDefect(id)
	s := y.state(id)
	d := s.invocation(s.DirectorSession)
	req := &v1.ActRequest{OperationId: "route", Action: &v1.ActRequest_Correct{
		Correct: &v1.Correction{Change: combinationChange, Finding: "missing-adapter"},
	}}
	s.Releases[0].SourceEvidence = &v1.Confirmation{Observation: "already-public"}
	if err := y.actAs(s, d, req); err == nil || !s.publishable(s.Candidates[0]) || len(s.Releases) != 1 {
		t.Fatal("lost prior publication")
	}
	s.Releases[0].SourceEvidence = nil
	s.Findings[0].Revision = y.base
	if err := y.actAs(s, d, req); err == nil || !s.publishable(s.Candidates[0]) {
		t.Fatal("stale Finding invalidated newer assembly")
	}
	y.edit(id, func(s *state) {
		if err := y.actAs(s, d, &v1.ActRequest{OperationId: "answer", Action: &v1.ActRequest_Answer{
			Answer: &v1.Signal{
				Event:      "correction:missing-adapter",
				QuestionId: "route",
				Detail:     "Keep this revision and investigate the environment.",
			},
		}}); err != nil {
			t.Fatal(err)
		}
	})
	y.restart(nil)
	y.settle()
	s = y.state(id)
	if s.awaitingCorrection() || len(s.Candidates) != 1 || !s.publishable(s.Candidates[0]) ||
		s.Findings[0].CorrectionChange != "" {
		t.Fatal("answer forced a correction")
	}
}

// A superseded Shipper may still report an Observation. It cannot
// accept a comparison on behalf of its successor.
func (y *yard) rejectStaleRetest(id string) {
	y.t.Helper()
	s := y.state(id)
	if len(s.Candidates) < 2 {
		return
	}
	f := s.Findings[0]
	k := s.Candidates[1]
	late := &v1.Evidence{
		Subject: subject(releaseKind, k.Submission.Id), Text: "Unrelated prior Shipper",
		Observations: []string{"probe", "retest"},
	}
	err := y.actAs(
		s,
		s.invocation(f.Actor),
		&v1.ActRequest{OperationId: "late", Action: &v1.ActRequest_Observe{Observe: late}},
	)
	if err != nil {
		y.t.Fatal(err)
	}
	if err = s.checkRetests(k); err == nil {
		y.t.Fatal("superseded Shipper vouched for the new Release")
	}
}

func (y *yard) restoreCombinationDirector(id string) {
	y.t.Helper()
	t := y.t
	const words = "Attach Design list to this conversation"
	if err := y.db.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: controlSession, Kind: store.KindEngine, Host: y.host, Dir: y.repo},
		store.EnginePrompt{
			ID:            controlSession,
			PromptID:      "attach",
			Text:          words,
			OwnerVerified: true,
			Sender:        store.PromptSenderOwner,
		},
	}, y.now()); err != nil {
		t.Fatal(err)
	}
	req := withControlSession(&v1.ControlRequest{
		DesignId:         "list",
		Generation:       1,
		ExpectedVersion:  y.state("list").version,
		OperationId:      "attach",
		OwnerInstruction: words,
		Action:           &v1.ControlRequest_DirectorSession{DirectorSession: controlSession},
	})
	if _, err := y.Control(commandPeer(t, y.Controller, controlSession), req); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := y.reconcile(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		y.restart(nil)
	}
	if s := y.state(id); s.DirectorSession != controlSession || !s.awaitingCorrection() {
		t.Fatal("did not restore the Director with pending question", s.DirectorSession, s.Waits)
	}
}

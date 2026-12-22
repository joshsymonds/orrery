package suite

import (
	"context"
	"encoding/json"
	"html"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/journeys"
)

// deliveryRegression combines two contributions that are each right alone. The same reviewer finds their interaction
// on the combined Change, and then a defect its correction introduced on the release candidate. That second review is
// lost to a restart before it answers. Both findings must stay readable and only the last correction may ship.
func deliveryRegression() journeys.Scenario {
	r := &regressionPlay{delivery: regressionDelivery()}
	r.participant = r.play
	finish := r.finish
	r.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := r.interrupt(ctx, rec); err != nil {
			return err
		}
		if err := finish(ctx, rec); err != nil {
			return err
		}
		return r.history(ctx, rec)
	}
	sc := r.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = regressionCase, false, true, []string{"repair", "recovery"}
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		return installRefHook(r.rt.Repo, siblingHook)
	}
	checks := regressionChecks()
	for _, c := range checks {
		sc.Required = append(sc.Required, c.name)
	}
	sc.Required = append(sc.Required, "delivery-work", "verification-work", "assessment-reads", "owner-conversation")
	base := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		got := base(events)
		s := scanRegression(events)
		for _, c := range checks {
			got = append(got, journeys.Check{Name: c.name, Pass: c.pass(s)})
		}
		return append(got,
			journeys.Check{Name: "delivery-work", Pass: regressionWork(events)},
			journeys.Check{Name: "verification-work", Pass: ordinaryProofWorkForGates(events, 8)},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
			journeys.Check{Name: "owner-conversation", Pass: regressionConversation(events, r.prompt)},
		)
	}
	return countGoWork(sc, regressionTests())
}

type regressionCheck struct {
	name string
	pass func(regressionScan) bool
}

func regressionChecks() []regressionCheck {
	return []regressionCheck{
		{"sound-contributions", regressionScan.sound},
		{"interaction-found", regressionScan.interaction},
		{"correction-regressed", regressionScan.regressed},
		{"review-interrupted", regressionScan.interrupted},
		{"settled-once", regressionScan.settled},
		{"attributed-histories", regressionScan.attributed},
		{"corrected-release", regressionScan.corrected},
	}
}

// regressionScan is the case's own events. runs is what the observer saw by contribution, and by commit for candidates.
type regressionScan struct {
	events   []journeys.Event
	runs     map[string]regressionRun
	reviews  []regressionVerdict
	reviewed []int
	record   regressionRecord
}

func scanRegression(events []journeys.Event) regressionScan {
	s := regressionScan{events: events, runs: map[string]regressionRun{}}
	for i, e := range events {
		switch {
		case e.Name == regressionRan && e.Source == "observer" && e.Outcome == "ok":
			var run regressionRun
			if json.Unmarshal(e.Data, &run) != nil {
				continue
			}
			key := run.Of
			if key == "candidate" {
				key = run.Commit
			}
			s.runs[key] = run
		case e.Name == regressionReviewed && e.Source == "reviewer" && e.Role == regressionRole:
			var v regressionVerdict
			if json.Unmarshal(e.Data, &v) == nil {
				s.reviews, s.reviewed = append(s.reviews, v), append(s.reviewed, i)
			}
		case e.Name == regressionHistory && e.Source == "owner":
			if json.Unmarshal(e.Data, &s.record) != nil {
				s.record = regressionRecord{}
			}
		}
	}
	return s
}

// printed holds when the revision passes its own package tests and its program printed exactly these streams.
func (s regressionScan) printed(of, stdout, stderr string) bool {
	run, ok := s.runs[of]
	return ok && run.Green && findingCommitID.MatchString(run.Commit) && run.Stdout == stdout && run.Stderr == stderr
}

// sound holds when each contribution alone leaves both streams as they should be. T2 keeps the base's greeting.
func (s regressionScan) sound() bool {
	return s.printed("T1", findingHello, "") && s.printed("T2", "before\n", "")
}

// interaction holds when the reviewer's first answer raises the one claim about the combined revision, a verifier
// reproduces it there, and the closure is judged on the next reviewed revision.
func (s regressionScan) interaction() bool {
	if len(s.reviews) != 3 {
		return false
	}
	first, second := s.reviews[0], s.reviews[1]
	return s.printed(first.Commit, "ready\nhello\n", "") && slices.Equal(first.Claims, []string{
		regressionFinding(first.Commit, "standard output", "ready\nhello\n", findingHello),
	}) && movedHead(s.events, regressionConfirmed) == first.Commit &&
		movedHead(s.events, regressionClosed) == second.Commit &&
		jointOne(s.events, jointNamed(regressionClosed)) < s.reviewed[1]
}

// regressed holds when the correction moved the defect to the other stream and only that is raised against it.
func (s regressionScan) regressed() bool {
	if len(s.reviews) != 3 {
		return false
	}
	second := s.reviews[1]
	return second.Commit != s.reviews[0].Commit && s.printed(second.Commit, findingHello, "ready\n") &&
		slices.Equal(second.Claims, []string{regressionFinding(second.Commit, "standard error", "ready\n", "")})
}

// interrupted holds when the second review was lost to a restart, then answered by another process on its revision.
func (s regressionScan) interrupted() bool {
	held := jointOne(s.events, jointNamed(regressionHeld))
	if held < 0 || len(s.reviews) != 3 || string(s.events[held].Data) != s.reviews[1].Commit ||
		s.events[held].Attempt == s.events[s.reviewed[1]].Attempt {
		return false
	}
	exit, ready := -1, -1
	for i, e := range s.events[held:] {
		if e.Source == "fixture" && e.Kind == journeys.Process && e.Name == blockedDaemonName {
			switch {
			case e.Phase == "exit" && exit < 0:
				exit = held + i
			case e.Phase == "ready" && exit >= 0 && ready < 0:
				ready = held + i
			}
		}
	}
	return exit >= 0 && exit < ready && ready < s.reviewed[1]
}

// gatedOnce holds when the mandatory gate passed once on each task's commit and once on each task's merge.
func (s regressionScan) gatedOnce() bool {
	commits := map[string]bool{}
	for _, gate := range s.record.Gates {
		commit, exit, _ := strings.Cut(gate, " ")
		if !findingCommitID.MatchString(commit) || exit != "0" || commits[commit] {
			return false
		}
		commits[commit] = true
	}
	for _, v := range s.reviews {
		if !commits[v.Commit] {
			return false
		}
	}
	return len(commits) == 8 && commits[s.runs["T1"].Commit] && commits[s.runs["T2"].Commit]
}

// settled holds when each candidate has one answered review from its own process, no gate was repeated, and the
// planner was asked once for each finding and once for the interrupted release.
func (s regressionScan) settled() bool {
	commits, attempts := map[string]bool{}, map[string]bool{}
	for i, v := range s.reviews {
		commits[v.Commit], attempts[s.events[s.reviewed[i]].Attempt] = true, true
	}
	var plans []string
	for _, e := range s.events {
		if e.Name == regressionPlanned {
			plans = append(plans, string(e.Data))
		}
	}
	return len(s.reviews) == 3 && len(commits) == 3 && len(attempts) == 3 && s.gatedOnce() &&
		slices.Equal(plans, []string{"contributions", "T3", "resume", "T4"})
}

// attributed holds when the owner still reads both findings where they were raised: the first confirmed and closed in
// the ledger, the second in the release review that refused its own revision. Neither stands in for the other, and the
// interrupted review is kept beside them without credit.
func (s regressionScan) attributed() bool {
	if len(s.reviews) != 3 || len(s.record.Ledger) != 1 {
		return false
	}
	first, second, third := s.reviews[0], s.reviews[1], s.reviews[2]
	f := s.record.Ledger[0]
	if len(first.Claims) != 1 || len(second.Claims) != 1 || f.GetId() != regressionFirst ||
		f.GetReviewer() != regressionReviewer || f.GetClaim() != first.Claims[0] || f.GetResult() != "confirmed" ||
		f.GetStep() == "" || len(f.GetClosures()) != 1 || f.GetClosures()[0].GetResult() != "closed" ||
		f.GetClosures()[0].GetStep() == "" || !strings.Contains(f.GetClosures()[0].GetReason(), second.Commit) {
		return false
	}
	if len(s.record.Releases) != 3 {
		return false
	}
	lost, refused, held := s.record.Releases[0], s.record.Releases[1], s.record.Releases[2]
	for _, run := range s.record.Releases {
		if run.GetPart() != "review" || run.GetStep() != regressionReviewer {
			return false
		}
	}
	return !lost.GetPassed() && lost.GetHead() == second.Commit && lost.GetReason() == regressionLost &&
		!refused.GetPassed() && refused.GetHead() == second.Commit &&
		strings.Contains(refused.GetReason(), second.Claims[0]) &&
		held.GetPassed() && held.GetHead() == third.Commit && held.GetEnd() == "done"
}

// corrected holds when the last reviewed revision is clean, is the one the integrated review approved, and is the only
// one published.
func (s regressionScan) corrected() bool {
	approved, err := approvedCandidate(s.events)
	if err != nil || len(s.reviews) != 3 {
		return false
	}
	third := s.reviews[2]
	return len(third.Claims) == 0 && s.printed(third.Commit, findingHello, "") && approved == third.Commit &&
		s.record.Released == third.Commit &&
		jointOne(s.events, jointNamed(ordinaryReviewEvent)) < jointOne(s.events, jointNamed("publication"))
}

// regressionTests counts every go test the engine and the observer start. Each of the four tasks has one red and one
// green capture under its own overlay, a gate on its commit and on its merge, and one reproduction of the agreement's
// test on that merge. Only the published revision is measured, twice for release and twice for fulfillment. Work
// repeated by the interruption, or proof collected for the refused candidate, raises a count.
func regressionTests() map[string]int {
	return map[string]int{
		"direct": 4, "recipe": 4, "gate": 8, "checkout": 1,
		"greeting-capture": 2, "routed-capture": 2, "moved-capture": 2, "quiet-capture": 2,
	}
}

// The interrupted reviewer never ran its two commands. The other three
// checked their HEAD and both streams. Three verifier assignments confirm,
// close and independently review. The Director receives three release notices.
func regressionWork(events []journeys.Event) bool {
	b := ordinaryCommands(events)
	b["prompt/director"] = 5
	b["start/planner"], b["prompt/planner"] = 4, 4
	b["start/implementer"], b["prompt/implementer"] = 4, 4
	b["start/verifier"], b["prompt/verifier"] = 3, 3
	b["start/"+regressionRole], b["prompt/"+regressionRole] = 4, 4
	b[regressionRole+"/git"], b[regressionRole+"/sh"] = 3, 6
	b["implementer/git"], b["implementer/tee"] = 16, 8
	b["verifier/git"], b["verifier/sh"] = 8, 4
	b["director/orrery"] -= 2
	return exactPeerWork(events, b)
}

// Match the three notices the Director answered to the actual device transcript.
func regressionConversation(events []journeys.Event, prompt string) bool {
	var notices, prompts, replies []string
	for _, e := range events {
		if e.Name == regressionNotice {
			notices = append(notices, string(e.Data))
		}
	}
	for _, item := range transcriptItems(events) {
		switch item.GetKind() {
		case "prompt":
			prompts = append(prompts, html.UnescapeString(item.GetText()))
		case "reply":
			replies = append(replies, item.GetText())
		}
	}
	const recovery = "The planner decides how the release recovers."
	if len(notices) != 3 || len(prompts) != 5 || prompts[0] != prompt ||
		!strings.Contains(prompts[4], combinedPrompt) ||
		!slices.Equal(
			replies,
			[]string{proposalReply, recovery, recovery, recovery, "The released greeting is verified."},
		) {
		return false
	}
	for i, notice := range notices {
		if notice == "" || !strings.Contains(prompts[i+1], notice) {
			return false
		}
	}
	return true
}

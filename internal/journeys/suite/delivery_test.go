package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/fixture"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

func newDelivery() *delivery {
	d := &delivery{
		prompt:  director.Prompt,
		propose: director.Propose,
		rt:      &runtime{nativeStepRole: "orrery-reviewer-integration"},
		files:   project.Files(),
	}
	d.finish = func(ctx context.Context, rec journeys.Recorder) error {
		if err := d.rt.verifyDelivery(ctx, rec); err != nil {
			return err
		}
		if err := gateFacts(ctx, d.rt, rec); err != nil {
			return err
		}
		return d.rt.readTranscript(ctx, rec)
	}
	return d
}

// Variants share the same entry, authorization and release checks. They can
// change the project inputs or supply a different scripted participant.
func (d *delivery) scenario() journeys.Scenario {
	rt := d.rt
	const notice = "ordinary-acceptance"
	return journeys.Scenario{
		Name:   "delivery-proposal",
		Smoke:  true,
		Groups: []string{"delivery", "proof", "recovery", "routing"},
		Required: append(
			inspectionRequired(),
			"proposal",
			"unregistered",
			"stale",
			"begin",
			notice,
			"publication",
		),
		Setup: func(ctx context.Context, rec journeys.Recorder) error {
			return rt.open(ctx, rec, d.play, func(ctx context.Context, rec journeys.Recorder) (*fixture.World, error) {
				if err := deliveryRoles(); err != nil {
					return nil, err
				}
				if d.configure != nil {
					if err := d.configure(); err != nil {
						return nil, err
					}
				}
				if d.fleet {
					return fixture.StartFleetProject(ctx, rec, d.files)
				}
				return fixture.StartProject(ctx, rec, d.files)
			})
		},
		Actor: func(ctx context.Context, rec journeys.Recorder) error {
			if d.fleet {
				if err := fleetWorkReady(ctx, rt); err != nil {
					return err
				}
			}
			if err := d.rememberOrigin(ctx); err != nil {
				return err
			}
			_, err := rt.client.Control.Start(
				ctx,
				connect.NewRequest(
					&v1.StartRequest{
						Id:      sessionID,
						Dir:     rt.Repo,
						Harness: "claude",
						Model:   "fixture-claude",
						Prompt:  d.prompt,
					},
				),
			)
			if err != nil {
				return err
			}
			event, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == "turn" && e.Phase == "end" })
			if err != nil || event.Outcome != "ok" {
				return errors.New("director could not propose")
			}
			if watchErr := watch(ctx, rt.client, rec); watchErr != nil {
				return watchErr
			}
			r, err := owner.Read(ctx, rt.client, director.DesignID)
			if err != nil {
				return err
			}
			data, err := proto.Marshal(r)
			if err != nil {
				return err
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "proposal", Data: data})
			if beginErr := owner.Begin(ctx, rt.client, rt.URL, r, rec); beginErr != nil {
				return beginErr
			}
			accepted, readErr := owner.Read(ctx, rt.client, director.DesignID)
			if readErr != nil || accepted.GetAcceptedPlan() != 1 || accepted.GetOwnerVersion() != 1 {
				return errors.New("owner acceptance missing")
			}
			rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: notice})
			return d.finish(ctx, rec)
		},
		Verdict: func(events []journeys.Event) []journeys.Check {
			checks := inspectionChecks(events)
			want := map[string]string{"unregistered": "unauthenticated", "stale": "aborted", "begin": "accepted"}
			for _, e := range events {
				if e.Name == "publication" {
					var c released.Counts
					checks = append(
						checks,
						journeys.Check{
							Name: e.Name,
							Pass: e.Source == "observer" && json.Unmarshal(e.Data, &c) == nil && c.Published == 1 &&
								c.Checked > 0 &&
								c.Run > 0 &&
								c.Discover > 0,
						},
					)
				}
				if e.Name == notice {
					checks = append(
						checks,
						journeys.Check{
							Name: e.Name,
							Pass: e.Source == "owner" && e.Kind == journeys.Protocol,
						},
					)
				}
				if result, ok := want[e.Name]; ok && e.Source == "owner" {
					checks = append(checks, journeys.Check{Name: e.Name, Pass: e.Outcome == result})
				}
				if e.Name != "proposal" {
					continue
				}
				var r v1.DeliveryRecord
				valid := proto.Unmarshal(e.Data, &r) == nil && r.GetContract() == director.ContractID &&
					r.GetVersion() == 1 &&
					r.GetAcceptedPlan() == 0 &&
					r.GetPlan().GetRevision() == 1 &&
					len(r.GetPlan().GetChanges()) == 1 &&
					r.GetPlan().GetChanges()[0].GetId() == director.ChangeID
				checks = append(checks, journeys.Check{Name: "proposal", Pass: valid})
			}
			return checks
		},
		Cleanup: rt.close,
	}
}

func deliveryRoles() error {
	const dir = "/work/home/.config/orrery"
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	var b strings.Builder
	for _, role := range []string{"director", "planner", "implementer", "reviewer", "integrator", "judge", "verifier", "warden"} {
		fmt.Fprintf(&b, "[%s]\nharness=\"claude\"\nmodel=\"fixture-%s\"\n", role, role)
		if role == "implementer" {
			b.WriteString("writer_guide=\"Implement a bounded change to the greeting.\"\n")
		}
	}
	if err := os.WriteFile(dir+"/pools.toml", []byte(`[pools.gate]
host="controller"
cap=2
members=["gate1","gate2"]
wake=["true"]
wake_limit=30
status=["true"]
status_limit=30
admit=["true"]
admit_limit=30
`), 0600); err != nil {
		return err
	}
	return os.WriteFile(dir+"/role-definitions.toml", []byte(b.String()), 0600)
}

func (rt *runtime) verifyDelivery(ctx context.Context, rec journeys.Recorder) error {
	if err := rt.awaitJudgment(ctx, rec); err != nil {
		return err
	}
	return rt.verifyPublication(ctx, rec)
}
func (rt *runtime) awaitJudgment(ctx context.Context, rec journeys.Recorder) error {
	return rt.awaitSummary(ctx, rec, "The released greeting is verified.")
}

func (rt *runtime) awaitSummary(ctx context.Context, rec journeys.Recorder, summary string) error {
	judged := false
	event, err := rec.Await(ctx, func(e journeys.Event) bool {
		if e.Name == "combined" && e.Source == "director" {
			judged = true
		}
		return e.Name == "turn" && e.Phase == "end" && (e.Outcome != "ok" || e.Role == "director" && judged)
	})
	if err != nil || event.Outcome != "ok" {
		return errors.New("delivery participant failed")
	}
	return rt.awaitClosure(ctx, rec, summary)
}

func (rt *runtime) verifyPublication(ctx context.Context, rec journeys.Recorder) error {
	r, err := owner.Read(ctx, rt.client, director.DesignID)
	if err != nil {
		return err
	}
	rev := fulfilledRevision(r)
	if rev == "" || !combinedReady(r) {
		return errors.New("released delivery lacks a current cited proof")
	}
	counts, err := released.Verify(ctx, "/work/home", rev)
	if err != nil {
		return err
	}
	data, err := json.Marshal(counts)
	if err != nil {
		return err
	}
	rec.Emit(journeys.Event{Source: "observer", Name: "publication", Kind: journeys.Proof, Outcome: "ok", Data: data})

	return nil
}

type delivery struct {
	fleet                      bool
	observation                bool
	initial                    atomic.Pointer[string]
	farewell                   string // Replaces the correct farewell.go; see farewellSource.
	prompt                     string
	propose                    func(context.Context, director.Call, string, string, time.Time) error
	files                      map[string]string
	configure                  func() error
	participant                script
	finish                     func(context.Context, journeys.Recorder) error
	rt                         *runtime
	planned, inspected, judged atomic.Bool
}

func (d *delivery) play(ctx context.Context, t *turn) (string, error) {
	// Inspect the first independent release review, including held reviews and custom peers.
	if t.role == "verifier" && ordinaryReviewPrompt(t.Prompt) && !d.inspected.Swap(true) {
		if err := inspect(ctx, d.rt, t.rec, t); err != nil {
			return "", err
		}
	}
	if d.participant != nil {
		return d.participant(ctx, t)
	}
	return d.standard(ctx, t)
}

// reviewRange reads a reviewer prompt's range under review and how many assertions it judges.
func (t *turn) reviewRange() (base, commit string, assertions int, err error) {
	m := regexp.MustCompile(`The change under review is [^\n]*?([a-f0-9]{40})[.][.]([a-f0-9]{40})[;,]`).
		FindStringSubmatch(t.Prompt)
	_, list, ok := strings.Cut(t.Prompt, "\nAssertions:\n")
	block, _, _ := strings.Cut(list, "\n\n")
	if !ok || block == "" || len(m) != 3 {
		return "", "", 0, errors.New("missing review range or assertions")
	}
	return m[1], m[2], strings.Count(block, "\n") + 1, nil
}
func (d *delivery) direct(ctx context.Context, t *turn) (string, error) {
	if t.Caller != sessionID || !strings.Contains(t.Prompt, d.prompt) {
		return "", errors.New("unexpected Director request")
	}
	if err := d.propose(ctx, t.call, d.rt.Repo, "controller", time.Now()); err != nil {
		return "", err
	}
	return "Review the proposed agreement and plan.", nil
}

func combinedReady(r *v1.DeliveryRecord) bool {
	// Each fixture Requirement needs a claim and a named project test.
	const measurements = 2
	for _, req := range r.GetRequirements() {
		runs := map[string]bool{}
		for _, p := range req.GetEvidence() {
			if p.GetApplicable() && p.GetTask() == "" &&
				(p.GetPhase() == "interaction" || p.GetPhase() == "observation") &&
				p.GetVerdict() == "holds" {
				if p.GetRun() != "" {
					runs[p.GetRun()] = true
				}
			}
		}
		if len(runs) < measurements {
			return false
		}
	}
	return len(r.GetRequirements()) > 0
}

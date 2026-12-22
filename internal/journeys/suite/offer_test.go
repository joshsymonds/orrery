package suite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
)

// An owner arrives with real work on a side branch. No delivery or proof
// rows exist. The original main must still show the missing behavior.
func offeredDelivery() journeys.Scenario {
	d := newDelivery()
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		if t.role == "implementer" || t.role == "planner" {
			return "", errors.New("unexpected engineering for a complete candidate")
		}
		return d.standard(ctx, t)
	}
	sc := checkDecisions(d, false, func(events []journeys.Event) map[string]int {
		calls := ordinaryCommands(events)
		for _, key := range []string{"start/planner", "prompt/planner", "start/implementer", "prompt/implementer", "implementer/git", "implementer/tee"} {
			delete(calls, key)
		}
		return calls
	}, func(events []journeys.Event) bool {
		return deliveryDecisions(events, "director", "verifier", "director")
	})
	sc.Name, sc.Smoke = "delivery-existing", false
	actor := sc.Actor
	sc.Actor = func(ctx context.Context, rec journeys.Recorder) error {
		candidate, err := d.offer(ctx)
		if err != nil {
			return err
		}
		rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "offered", Outcome: candidate})
		d.propose = director.Commission(candidate)
		if err := actor(ctx, rec); err != nil {
			return err
		}
		approved, err := approvedCandidate(rec.Snapshot())
		if err != nil {
			return err
		}
		// The integrator may create its own merge commit. Require the exact
		// offered commit in its ancestry and an identical tree at publication.
		for _, args := range [][]string{{"merge-base", "--is-ancestor", candidate, approved}, {"diff", "--exit-code", candidate, approved}} {
			if _, err = findingGitHost().Git(ctx, hostexec.GitCall{Dir: d.rt.Repo, Args: args}); err != nil {
				return fmt.Errorf("offered commit %s and approved %s: %w", candidate, approved, err)
			}
		}
		rec.Emit(
			journeys.Event{
				Source:  "observer",
				Kind:    journeys.Proof,
				Name:    "included",
				Outcome: approved,
				Phase:   candidate,
			},
		)
		return nil
	}
	sc.Required = append(sc.Required, "reviewed-offer")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		approved, err := approvedCandidate(events)
		var offered []string
		var included []journeys.Event
		for _, e := range events {
			if e.Source == "observer" && e.Name == "included" {
				included = append(included, e)
			}
			if e.Source == "owner" && e.Name == "offered" {
				offered = append(offered, e.Outcome)
			}
		}
		return append(
			check(events),
			journeys.Check{
				Name: "reviewed-offer",
				Pass: err == nil && len(offered) == 1 && len(included) == 1 && offered[0] == included[0].Phase &&
					approved == included[0].Outcome,
			},
		)
	}
	return sc
}

func (d *delivery) offer(ctx context.Context) (string, error) {
	git := func(dir string, args ...string) (string, error) {
		out, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: dir, Args: args})
		if err != nil {
			return "", fmt.Errorf("offer %s: %w", args[0], err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	dir := filepath.Join(findingHome, "owner-work")
	if _, err := git(d.rt.Repo, "worktree", "add", "-qb", "offered", dir, "HEAD"); err != nil {
		return "", err
	}
	for name, body := range map[string]string{workflow.GreetingFile: project.Fixed, workflow.TestFile: d.files[workflow.TestFile] + workflow.CLIExample} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			return "", err
		}
	}
	if _, err := git(
		dir,
		"-c",
		"user.name=Owner",
		"-c",
		"user.email=owner@example.invalid",
		"commit",
		"-qam",
		"Implement the greeting",
	); err != nil {
		return "", err
	}
	return git(dir, "rev-parse", "HEAD")
}

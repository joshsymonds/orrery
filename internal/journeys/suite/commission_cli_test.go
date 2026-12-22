package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/claimjudge"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/project"
	"github.com/joshsymonds/orrery/internal/journeys/selection"
	"github.com/joshsymonds/orrery/internal/journeys/witness"
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/reviewers"
)

const commissionCLI = "commission-cli"

func commissionCase() journeys.Scenario {
	_, sc := commissionDelivery()
	return sc
}

// commissionDelivery also returns the delivery, so a variant can interrupt its release. The deployment log
// must end with rechecks, the further steps such a variant expects.
func commissionDelivery(rechecks ...string) (*delivery, journeys.Scenario) {
	d := newDelivery()
	d.prompt, d.propose = director.CLIPrompt, director.ProposeCLI
	var policy parsimonyPolicy
	var rules []string
	d.configure = func() error {
		if err := json.NewDecoder(os.Stdin).Decode(&policy); err != nil {
			return err
		}
		const config = ".orrery/project.toml"
		entries, err := reviewers.ParseProject(config, []byte(policy.Declaration))
		if err != nil || len(entries) != 1 || len(entries[0].MustNot) != len(parsimonyReasons()) ||
			policy.Stages == "" {
			return errors.New("missing pinned policy")
		}
		rules = entries[0].MustNot
		d.files = project.CommissionFiles(policy.Stages)
		d.files[config] += "\n" + policy.Declaration
		d.files[parsimonyFile] = policy.Prompt
		return nil
	}
	d.participant = func(ctx context.Context, t *turn) (string, error) {
		var raw []byte
		var err error
		switch t.role {
		case "director":
			if strings.Contains(t.Prompt, d.prompt) {
				return d.direct(ctx, t)
			}
			candidate, readErr := approvedCandidate(t.rec.Snapshot())
			if readErr != nil || !strings.Contains(t.Prompt, combinedPrompt) || d.judged.Load() {
				return "", errors.New("unexpected fulfillment")
			}
			if err := activeRelease(ctx, t.rec, candidate, rechecks...); err != nil {
				return "", err
			}
			return d.ordinaryFulfill(ctx, t)
		case "planner":
			if d.planned.Swap(true) {
				return "", errors.New("unexpected replan")
			}
			raw, err = workflow.CLIPlan()
		case "implementer":
			raw, err = d.writeCLI(t)
		case parsimonyRole:
			raw, err = d.reviewParsimony(t, policy, rules)
			if err == nil {
				t.rec.Emit(
					journeys.Event{
						Source:  "reviewer",
						Kind:    journeys.Proof,
						Name:    "specialist-step",
						Role:    t.role,
						Attempt: t.Attempt,
						Data:    []byte(t.Caller),
					},
				)
			}
		case "verifier":
			if err := d.noPublication(ctx); err != nil {
				return "", err
			}
			if ordinaryReviewPrompt(t.Prompt) {
				p, parseErr := parseOrdinaryReview(t.Prompt)
				if parseErr != nil {
					return "", parseErr
				}
				raw, err = reviewWithChanges(ctx, t, p, d.cliChanges)
			} else {
				raw, err = taskReview(ctx, t)
			}
		default:
			return "", errors.New("unexpected participant")
		}
		t.Structured = raw
		if err != nil {
			t.rec.Emit(
				journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "participant-failed", Outcome: t.role},
			)
			return "", err
		}
		if t.role == "implementer" || t.role == "verifier" {
			err = observeParticipant(t, string(raw))
		}
		return string(raw), err
	}
	d.finish = d.finishCLI
	sc := d.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = commissionCLI, false, true, []string{"commissioning"}
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, r journeys.Recorder) error {
		if err := setup(ctx, r); err != nil {
			return err
		}
		return prepareRelease(ctx, d.rt.Repo)
	}
	sc.Required = slices.DeleteFunc(sc.Required, func(s string) bool { return s == "publication" })
	names := []string{"signed-tag", "pin", "controller-active", "workers-active", "publication-restart", "fulfilled"}
	sc.Required = append(sc.Required, "delivery-work")
	sc.Required = append(sc.Required, names...)
	sc.Required = append(sc.Required, "gate-reports", "specialist-gate-output", "task-evidence", "assessment-reads")
	check := sc.Verdict
	sc.Verdict = func(events []journeys.Event) []journeys.Check {
		checks := check(events)
		candidate, err := approvedCandidate(events)
		for _, name := range names {
			pass := err == nil && movedHead(events, name) == candidate
			if name == "publication-restart" {
				pass = pass && recoveredPin(events, candidate)
			}
			checks = append(checks, journeys.Check{Name: name, Pass: pass})
		}
		base := ""
		if init := d.initial.Load(); init != nil {
			base = *init
		}
		return append(
			checks,
			journeys.Check{
				Name: "gate-reports",
				Pass: reportedGates(events, base, []string{"base", "changed", "whole"}),
			},
			journeys.Check{Name: "specialist-gate-output", Pass: specialistCarried(events, candidate)},
			journeys.Check{Name: "task-evidence", Pass: taskEvidence(events)},
			journeys.Check{
				Name: "delivery-work",
				Pass: commissionWork(sc.Name, events) && commissionAttribution(events),
			},
			journeys.Check{Name: "assessment-reads", Pass: ordinaryAssessmentWork(events)},
		)
	}
	// Direct runs cover red, green and reproduction. The eleven recipes
	// cover baseline, two task-gate obligations, witness and candidate,
	// then both obligations at integration, release and fulfillment.
	// Whole-module coverage runs at the Plan base and integration. The
	// changed-package gate runs once on the corrected CLI.
	return d, countGoWork(sc, map[string]int{"direct": 3, "recipe": 11, "coverage": 2, "changed": 1})
}

func (d *delivery) writeCLI(t *turn) ([]byte, error) {
	brief, err := readOrdinaryBrief(t.Prompt)
	if err != nil || !strings.Contains(t.Prompt, "invalid greeting record") {
		return nil, errors.New("missing malformed JSON reproduction")
	}
	if head, err := fanoutGit(t, "rev-parse", "HEAD"); err != nil || head != brief.base {
		return nil, errors.New("wrong writer base")
	}
	for _, file := range []string{workflow.TestFile, workflow.GreetingFile} {
		if got, err := t.run("git", "show", brief.base+":"+file); err != nil || string(got) != d.files[file] {
			return nil, errors.New("unexpected CLI source")
		}
	}
	if _, err = t.call([]byte(project.CLIExample), "tee", "-a", workflow.TestFile); err != nil {
		return nil, err
	}
	if _, err = t.call([]byte(project.CLIFixed), "tee", workflow.GreetingFile); err != nil {
		return nil, err
	}
	if _, err = fanoutGit(
		t,
		"commit",
		"-qm",
		"Encode greetings as JSON",
		"--",
		workflow.GreetingFile,
		workflow.TestFile,
	); err != nil {
		return nil, err
	}
	rev, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	t.rec.Emit(
		journeys.Event{
			Kind:    journeys.Proof,
			Source:  "writer",
			Name:    "task-commit",
			Attempt: t.Attempt,
			Data:    []byte(rev),
		},
	)
	return []byte(`{"status":"done"}`), nil
}

// commandReport marks a Task side's question, which carries that command's own report.
const commandReport = "Inner command exit "

func taskReview(ctx context.Context, t *turn) ([]byte, error) {
	raw, err := claimjudge.Judge(ctx, t.call, t.Prompt)
	kind := "claim"
	if err == nil && strings.Contains(t.Prompt, commandReport) {
		raw, err = witness.Command(ctx, t.call, t.Prompt, raw)
	}
	if errors.Is(err, claimjudge.ErrUnsupported) {
		kind = "selection"
		raw, err = selection.Decide(ctx, t.call, t.Prompt)
	}
	if errors.Is(err, selection.ErrUnsupported) {
		kind = "assessment"
		raw, err = witness.Verify(ctx, t.call, t.Prompt)
		if errors.Is(err, witness.ErrUnsupported) {
			raw, err = witness.Choose(ctx, t.call, t.Prompt)
		}
	}
	var answer struct{ Execution, Assertion string }
	if err == nil {
		err = json.Unmarshal(raw, &answer)
	}
	if answer.Execution == "" {
		answer.Assertion = ""
	}
	t.rec.Emit(
		journeys.Event{
			Source:  "reviewer",
			Name:    kind,
			Kind:    journeys.Proof,
			Attempt: t.Attempt,
			Outcome: answer.Execution + "-" + answer.Assertion,
			Data:    raw,
		},
	)
	return raw, err
}

func taskEvidence(events []journeys.Event) bool {
	var claims, assessments []string
	for _, e := range events {
		if e.Source != "reviewer" || e.Outcome == "-" {
			continue
		}
		switch e.Name {
		case "assessment":
			assessments = append(assessments, e.Outcome)
		case "claim":
			claims = append(claims, e.Outcome)
		}
	}
	// The baseline, two task-gate assessments and two integration
	// assessments are distinct from the witness and candidate claims.
	return slices.Equal(
		assessments,
		[]string{
			"SUCCEEDED-FAILED",
			"SUCCEEDED-SUCCEEDED",
			"SUCCEEDED-SUCCEEDED",
			"SUCCEEDED-SUCCEEDED",
			"SUCCEEDED-SUCCEEDED",
		},
	) &&
		slices.Equal(claims, []string{"FAILED-SUCCEEDED", "SUCCEEDED-SUCCEEDED"})
}

func (d *delivery) cliChanges(call witness.Call, b ordinaryBrief) ([]ordinaryChallenge, error) {
	if b.Origin != b.AgreementBase || len(b.Steps) != 5 || !ordinaryReceipts(b.BeforeAfter) || len(b.Skips) != 0 {
		return nil, errors.New("missing CLI release inputs")
	}
	if _, err := call(nil, "git", "merge-base", "--is-ancestor", b.Origin, b.Candidate); err != nil {
		return nil, err
	}
	paths, err := call(nil, "git", "diff", "--name-only", "--no-renames", b.Origin, b.Candidate, "--")
	if err != nil || string(paths) != "greeting.go\ngreeting_test.go\n" {
		return nil, errors.New("unexpected changed paths")
	}
	for _, f := range []struct{ rev, path, want string }{
		{b.Origin, workflow.GreetingFile, d.files[workflow.GreetingFile]},
		{b.Candidate, workflow.GreetingFile, project.CLIFixed},
		{b.Origin, workflow.TestFile, d.files[workflow.TestFile]},
		{b.Candidate, workflow.TestFile, d.files[workflow.TestFile] + project.CLIExample},
		{b.Candidate, "main.go", d.files["main.go"]},
	} {
		got, err := call(nil, "git", "show", f.rev+":"+f.path)
		if err != nil || string(got) != f.want {
			return nil, errors.New("unexpected CLI implementation or test")
		}
	}
	return []ordinaryChallenge{
		{
			Source:    "agreement",
			Duty:      "conformance",
			Challenge: "Are both modes covered?",
			Finding:   "The flag parser still sends plain names to Fprintln. Example checks plain stdout.",
		},
		{
			Source:    "risk",
			Duty:      "security",
			Challenge: "Can a supplied newline inject a second record?",
			Finding:   "The JSON encoder escapes quotes and newlines in name.",
		},
		{
			Source:    "risk",
			Duty:      "performance",
			Challenge: "Does the CLI retain previous records?",
			Finding:   "One struct per call is encoded directly to the supplied writer.",
		},
		{
			Source:    "destination",
			Duty:      "release",
			Challenge: "Is publication a fast-forward?",
			Finding:   "Git confirms ancestry. A signed tag and pin precede activation.",
		},
		{Source: "before-after", Duty: "assurance", Challenge: "Is the failure reproduced?", Finding: b.BeforeAfter},
	}, nil
}

func prepareRelease(ctx context.Context, repo string) error {
	for _, name := range []string{"pushed", "response"} {
		if err := unix.Mkfifo(findingHome+"/"+name, 0600); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, "bash", "-ec", `
 ssh-keygen -q -t ed25519 -N '' -f "$HOME/signer"
 echo "publisher@example.test $(cat "$HOME/signer.pub")" >"$HOME/allowed"
 git config --global gpg.format ssh
 git config --global user.signingkey "$HOME/signer"
 git config --global gpg.ssh.allowedSignersFile "$HOME/allowed"
 git init -q --bare --initial-branch=main "$HOME/pin.git"
 `)
	cmd.Dir = repo
	return cmd.Run()
}

func (d *delivery) finishCLI(ctx context.Context, rec journeys.Recorder) error {
	if err := d.restartAtPin(ctx, rec); err != nil {
		return err
	}
	candidate, err := approvedCandidate(rec.Snapshot())
	if err != nil {
		return err
	}
	e, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == "combined" || jointTurnFailed(e) })
	if err != nil || e.Name != "combined" {
		return errors.New("no combined answer")
	}
	if err := d.rt.settleDirector(ctx, rec); err != nil {
		return err
	}
	r, err := owner.Read(ctx, d.rt.client, director.DesignID)
	if err != nil || fulfilledRevision(r) != candidate || !combinedReady(r) {
		return errors.New("missing current proof")
	}
	rec.Emit(wakeFact("fulfilled", candidate))
	if err := gateFacts(ctx, d.rt, rec); err != nil {
		return err
	}
	return d.rt.observeReports(ctx, rec)
}

func checkPin(ctx context.Context, rev string) error {
	cmd := exec.CommandContext(ctx, "bash", "-ec", `
 [[ $(git -C origin.git rev-parse main) == "$1" ]]
 [[ $(git -C origin.git tag) == v0.0.1 ]]
 git -C origin.git verify-tag v0.0.1
 [[ $(git -C origin.git rev-parse v0.0.1^{commit}) == "$1" ]]
 [[ $(git -C pin.git rev-list --count main) == 1 ]]
 [[ $(git -C pin.git show main:version) == v0.0.1 ]]
 [[ $(git -C pin.git show main:revision) == "$1" ]]
 `, "verify", rev)
	cmd.Dir = findingHome
	return cmd.Run()
}

func activeRelease(ctx context.Context, rec journeys.Recorder, rev string, rechecks ...string) error {
	if err := checkPin(ctx, rev); err != nil {
		return err
	}
	log, err := os.ReadFile(findingHome + "/deploy.log")
	if err != nil {
		return err
	}
	if !deploymentOrder(log, rev, rechecks...) {
		return errors.New("expected one checked execution per destination")
	}
	rec.Emit(wakeFact("signed-tag", rev))
	rec.Emit(wakeFact("pin", rev))
	for _, host := range []string{"controller", "worker-a", "worker-b"} {
		for _, test := range []struct {
			args []string
			want string
		}{
			{[]string{"--version"}, rev + "\n"},
			{[]string{"Ada"}, "hello Ada\n"},
			{[]string{"--json", "A\"B\nC"}, `{"greeting":"hello","name":"A\"B\nC"}` + "\n"},
		} {
			out, err := exec.CommandContext(ctx, findingHome+"/"+host+"/current", test.args...).Output()
			if err != nil || string(out) != test.want {
				return errors.New("wrong activated CLI")
			}
		}
		if host == "controller" {
			rec.Emit(wakeFact("controller-active", rev))
		}
	}
	rec.Emit(wakeFact("workers-active", rev))
	return nil
}

func recoveredPin(events []journeys.Event, candidate string) bool {
	return pinOrder(events, candidate, "workers-active")
}

func pinOrder(events []journeys.Event, candidate, workers string) bool {
	observed := []string{"pin-pushed", "publication-restart", "controller-active", workers}
	var order []string
	for _, e := range events {
		switch {
		case e.Source == "fixture" && e.Kind == journeys.Process && e.Name == "daemon" && len(order) > 0 && len(order) < 4:
			if e.Phase == "ready" || e.Phase == "exit" && e.Outcome == "killed" {
				order = append(order, e.Phase)
			}
		case e.Source == "observer" && slices.Contains(observed, e.Name):
			if e.Outcome != "ok" || string(e.Data) != candidate {
				return false
			}
			order = append(order, e.Name)
		}
	}
	return slices.Equal(
		order,
		[]string{"pin-pushed", "exit", "ready", "publication-restart", "controller-active", workers},
	)
}

func deploymentOrder(log []byte, rev string, rechecks ...string) bool {
	var want strings.Builder
	// The blocked holder must consume its response before the restarted
	// controller checks the destination. The response survives this crash.
	for _, action := range []string{"check", "run", "settled", "check"} {
		fmt.Fprintln(&want, "pin", action, rev)
	}
	for _, step := range []string{"controller", "workers"} {
		for _, action := range []string{"check", "run", "check"} {
			fmt.Fprintln(&want, step, action, rev)
		}
	}
	for _, recheck := range rechecks {
		fmt.Fprintln(&want, recheck, rev)
	}
	return string(log) == want.String()
}

func (d *delivery) restartAtPin(ctx context.Context, rec journeys.Recorder) error {
	pushed, err := os.OpenFile(findingHome+"/pushed", os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer pushed.Close()
	go func() {
		buf := make([]byte, 41)
		n, err := pushed.Read(buf)
		if err == nil {
			rec.Emit(wakeFact("pin-pushed", strings.TrimSpace(string(buf[:n]))))
		}
	}()
	e, err := rec.Await(ctx, func(e journeys.Event) bool { return e.Name == "pin-pushed" || jointTurnFailed(e) })
	candidate, reviewErr := approvedCandidate(rec.Snapshot())
	if err != nil || reviewErr != nil || string(e.Data) != candidate {
		return errors.New("pin not pushed")
	}
	if err := checkPin(ctx, candidate); err != nil {
		return err
	}
	if err := d.rt.CrashDaemon(); err != nil {
		return err
	}
	if err := d.rt.Restart(ctx, "daemon"); err != nil {
		return err
	}
	response, err := os.OpenFile(findingHome+"/response", os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer response.Close()
	if _, err := response.WriteString("resume\n"); err != nil {
		return err
	}
	rec.Emit(wakeFact("publication-restart", candidate))
	return nil
}

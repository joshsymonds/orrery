package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/joshsymonds/orrery/internal/enginehost"
	enginepb "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// R5's gate facts, observed where the delivery's processes actually started and never from a participant's report, a
// prompt or the store:
//
//   - gateFactsEvent end: Command from "observer", once, after rt.verifyDelivery. Data is []gateLaunch as JSON, one per
//     trace that the project's scripts/check and scripts/proof wrote under $HOME/journey-effects as they started. Each is
//     reduced to the facts gateLaunch names; no other argv, directory or environment value is kept.
//   - gateSizesEvent and captureGrantsEvent end: the Director reads the admitted package checks
//     and greeting captures through command_metrics in its combined judgment or failure handoff.
//
// A failed observation carries no Data, and its check fails closed.
const (
	gateFactsEvent     = "gate-facts"
	gateSizesEvent     = "gate-sizes"
	captureGrantsEvent = "capture-grants"
)

// The checks gateChecks reports, in gateRequired's order.
const (
	gateLimitCheck       = "gate-limit"
	gateAdmissionCheck   = "proof-admission"
	gateEnvironmentCheck = "proof-environment"
	gateSizeCheck        = "proof-size"
)

// The project pins these limits and resource floors on the package check.
const (
	gateLimitSeconds = 437
	gateCores        = 3.0
	gateNodeMemory   = int64(768 << 20)
	gateReviewedEnv  = "GREETING_COMMAND_ENV=reviewed"
	gateEffects      = "/work/home/journey-effects"
)

// The traced scripts and the actions gateChecks judges. A scripts/check launch with or without gateChanged is a check
// gate.
const (
	gateCheckScript = "scripts/check"
	gateProofScript = "scripts/proof"
	gateChanged     = "changed"
	gateDiscover    = "discover"
	gateRun         = "run"
)

// The public gate observation: gateObserverSource's Proof launches and the gateObservationEvent status that ends them.
const (
	gateObserverSource   = "gate-observer"
	gateObservationEvent = "gate-observation"
)

// gateLaunch is one traced start of scripts/check or scripts/proof. Action is the first argument of either.
//
// Holder is whether the script's parent process was `orrery holder`, and Limit the --gate-limit in seconds that holder
// was started with; zero when the trace records no parent or the parent had none. Granted is whether orreryd's gate
// launch named a run-info file (runinfo.Env), which it does only for a run it holds a broker grant for. Reserved is
// whether the launch carried a Warden reservation's holder (enginehost.GateHolderIDEnv). Reviewed is whether the script
// ran under the pinned project command environment.
type gateLaunch struct {
	Recipe   string `json:"recipe,omitempty"`
	Script   string `json:"script"`
	Action   string `json:"action,omitempty"`
	Holder   bool   `json:"holder"`
	Limit    int64  `json:"limit,omitempty"`
	Granted  bool   `json:"granted"`
	Reserved bool   `json:"reserved"`
	Reviewed bool   `json:"reviewed"`
}

// gateSize keeps the admission facts from one run without exposing grant identities.
type gateSize struct {
	Kind    string   `json:"kind"`
	Granted bool     `json:"granted"`
	Ruled   bool     `json:"ruled"`
	Cores   *float64 `json:"cores,omitempty"`
	Memory  *int64   `json:"memory,omitempty"`
}

// unadmitted reports whether s lacks an unruled node check grant. The engine runs each capture as an unnamed node
// check, and the package gate as a named one that also declares CPU and memory floors.
func (s gateSize) unadmitted() bool {
	return s.Kind != string(grants.KindNodeCheck) || !s.Granted || s.Ruled
}

// errGateTrace is a trace that is not what scripts/record-effect.sh writes.
var errGateTrace = errors.New("gate facts: malformed trace")

// gateFacts records the gate facts the delivery's traces hold, once every participant is done and the release is
// verified. It reads only the private world's effect traces.
func gateFacts(ctx context.Context, _ *runtime, rec journeys.Recorder) error {
	return gateFactsIn(ctx, gateEffects, rec)
}

// gateFactsIn records the gate facts the traces in dir hold: first the private gateFactsEvent, unchanged, and then,
// only once that event is ok, one public Proof observation per traced launch for the offline evaluator, which counts
// actual executions by Name. Each carries only Source gateObserverSource, Phase "observed" and a fixed Name:
// "package-gate" for scripts/check, "changed-package-gate" for scripts/check changed, "recipe-discovery" and
// "recipe-run" for scripts/proof discover and run, and "unknown-proof-command" for any other traced action, so an
// unexpected launch is still counted and visible. No argv, recipe, identity, environment, output or Data is kept. A
// trace records a start, not a result, so Outcome stays empty, and the traces carry no launch time, so no Elapsed or
// Logical is set; the recorder stamps the time this was observed. Observations are sorted by Name, so the order traces
// are listed in never shows. The public gateObserverStatus follows: ok after every observation, or failed with none
// when the read fails, so the evaluator can tell a complete count from an unknown one and the private event's failure
// still fails its checks closed.
func gateFactsIn(ctx context.Context, dir string, rec journeys.Recorder) error {
	e := gateObserved(gateFactsEvent)
	launches, err := gateLaunches(dir)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		e.Data, err = json.Marshal(launches)
	}
	if err == nil {
		e.Outcome = "ok"
	}
	rec.Emit(e)
	if err != nil {
		rec.Emit(gateObserverStatus("failed"))
		return err
	}
	names := make([]string, 0, len(launches))
	for _, l := range launches {
		name := "unknown-proof-command"
		switch {
		case l.Script == gateCheckScript && l.Action == "":
			name = "package-gate"
		case l.Script == gateCheckScript && l.Action == gateChanged:
			name = "changed-package-gate"
		case l.Script == gateProofScript && l.Action == gateDiscover:
			name = "recipe-discovery"
		case l.Script == gateProofScript && l.Action == gateRun:
			name = "recipe-run"
		}
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		rec.Emit(journeys.Event{Source: gateObserverSource, Kind: journeys.Proof, Name: name, Phase: "observed"})
	}
	rec.Emit(gateObserverStatus("ok"))
	return nil
}

// gateObserverStatus is the public end of one gate observation with outcome. It carries nothing else.
func gateObserverStatus(outcome string) journeys.Event {
	return journeys.Event{
		Source: gateObserverSource, Kind: journeys.Proof, Name: gateObservationEvent, Phase: "end", Outcome: outcome,
	}
}

// gateObserved is the observer's failed end of name, which its caller marks ok once it holds the facts.
func gateObserved(name string) journeys.Event {
	return journeys.Event{Source: "observer", Kind: journeys.Command, Name: name, Phase: "end", Outcome: "failed"}
}

// gateMetrics reads all runs for exactly argv in repo. A partial page cannot establish an exact count.
func gateMetrics(t *turn, repo string, argv []string) ([]gateSize, error) {
	query := &enginepb.CommandMetricsRequest{Argv: argv, Project: repo, Count: 100}
	input, err := protojson.Marshal(query)
	if err != nil {
		return nil, fmt.Errorf("gate sizes: encode command_metrics input: %w", err)
	}
	out, err := t.call(input, "/bin/orrery", "tool", "command_metrics")
	if err != nil {
		return nil, fmt.Errorf("gate sizes: command_metrics: %w", err)
	}
	var res enginepb.CommandMetricsResponse
	answer := protojson.UnmarshalOptions{DiscardUnknown: true}
	if err = answer.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		return nil, fmt.Errorf("gate sizes: command_metrics answer: %w", err)
	}
	page := res.GetPage()
	if res.GetProject() != repo || !slices.Equal(res.GetArgv(), argv) || page.GetNextCursor() != "" ||
		page.GetOmitted() != 0 || page.GetTotal() != uint64(len(res.GetRuns())) {
		return nil, errors.New("incomplete or mismatched command_metrics answer")
	}
	sizes := make([]gateSize, 0, len(res.GetRuns()))
	seen := make(map[string]bool, len(res.GetRuns()))
	for _, run := range res.GetRuns() {
		if seen[run.GetGrant()] {
			return nil, errors.New("repeated command_metrics grant")
		}
		seen[run.GetGrant()] = true
		s := gateSize{Kind: run.GetKind(), Granted: run.GetGrant() != "", Ruled: run.GetLastRuling() != nil}
		// Inspect the grant's sizing because the gate declares project resource floors.
		if sized := run.GetFeedback().GetProvenance().GetSizing(); sized != nil {
			s.Cores, s.Memory = sized.CpuCores, sized.RamBytes
		}
		sizes = append(sizes, s)
	}
	return sizes, nil
}

// gateLaunches reads every trace in dir and returns the launches of scripts/check and scripts/proof among them. Any
// malformed trace fails the read, so an unreadable launch is never silently left out.
func gateLaunches(dir string) (launches []gateLaunch, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("gate facts: read traces: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("gate facts: read traces: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	for _, entry := range entries {
		data, readErr := root.ReadFile(entry.Name())
		if readErr != nil {
			return nil, fmt.Errorf("gate facts: read trace %s: %w", entry.Name(), readErr)
		}
		launch, gate, traceErr := gateTrace(data)
		if traceErr != nil {
			return nil, fmt.Errorf("%w %s", traceErr, entry.Name())
		}
		if gate {
			launches = append(launches, launch)
		}
	}
	return launches, nil
}

// gateTrace reduces one trace, as released.Parse reads it, to its gateLaunch, and reports whether it traces
// scripts/check or scripts/proof. Its parent records are the part of the script's parent argv that
// scripts/record-effect.sh keeps.
func gateTrace(data []byte) (gateLaunch, bool, error) {
	trace, ok := released.Parse(data)
	if !ok {
		return gateLaunch{}, false, errGateTrace
	}
	var launch gateLaunch
	for _, value := range trace.Env {
		name, _, _ := strings.Cut(value, "=")
		launch.Granted = launch.Granted || name == runinfo.Env
		launch.Reserved = launch.Reserved || name == enginehost.GateHolderIDEnv
		launch.Reviewed = launch.Reviewed || value == gateReviewedEnv
	}
	argv := trace.Argv
	switch {
	case argv[0] == gateCheckScript:
		launch.Script = argv[0]
		if len(argv) > 1 {
			launch.Action = argv[1]
		}
	case argv[0] == gateProofScript && len(argv) > 1:
		launch.Script, launch.Action = argv[0], argv[1]
		if len(argv) > 2 {
			launch.Recipe = argv[2]
		}
	case argv[0] == gateProofScript:
		return gateLaunch{}, false, errGateTrace
	default:
		return gateLaunch{}, false, nil
	}
	var err error
	launch.Holder, launch.Limit, err = gateHolder(trace.Parent)
	return launch, true, err
}

// gateHolder reads a parent argv: whether it is `orrery holder`, and the --gate-limit among the holder's own flags,
// before the separator that starts its child's argv.
func gateHolder(parent []string) (bool, int64, error) {
	if len(parent) < 2 || filepath.Base(parent[0]) != "orrery" || parent[1] != "holder" {
		return false, 0, nil
	}
	for i := 2; i < len(parent) && parent[i] != "--"; i++ {
		if parent[i] != "--gate-limit" {
			continue
		}
		if i+1 == len(parent) {
			return true, 0, errGateTrace
		}
		n, err := strconv.ParseInt(parent[i+1], 10, 64)
		if err != nil || n <= 0 {
			return true, 0, errGateTrace
		}
		return true, n, nil
	}
	return true, 0, nil
}

// gateRequired names the checks gateChecks reports, each exactly once.
func gateRequired() []string {
	return []string{gateLimitCheck, gateAdmissionCheck, gateEnvironmentCheck, gateSizeCheck}
}

// gateChecks requires one successful, decodable observer event for each set of facts.
//
//   - gateLimitCheck: at least one scripts/check launch, and every one ran under a holder with Limit gateLimitSeconds.
//   - gateAdmissionCheck: at least one scripts/proof run launch; every such launch has Holder and Granted, every
//     scripts/check launch has Granted, and none of either is Reserved. The baseline, reproduction and
//     candidate must have three ordinary grants for the exact capture command.
//   - gateEnvironmentCheck: at least one scripts/proof discover and one run launch; every scripts/proof launch is
//     Reviewed and no scripts/check launch is, so the environment comes from the pinned wrapper and not the world.
//   - gateSizeCheck: the controller admitted the package check at the declared resource floors.
func gateChecks(events []journeys.Event) []journeys.Check {
	return gateChecksFor(events, 0)
}

// movementGateChecks is gateChecks for a delivery whose target moved: the controller admitted exactly two check
// gates, the approved candidate's and the merge's, and command_metrics answers exactly their two runs. Each launch and
// each run must hold as gateChecks requires of one; no participant starts a gate of its own.
func movementGateChecks(events []journeys.Event) []journeys.Check {
	return gateChecksFor(events, 2)
}

// A moving target requires a distinct launch and grant on each exact merge.
func gateChecksFor(events []journeys.Event, gates int) []journeys.Check {
	var launches []gateLaunch
	var sizes, captures []gateSize
	facts := gateRead(events, gateFactsEvent, &launches)
	sized := gateRead(events, gateSizesEvent, &sizes)
	captured := gateRead(events, captureGrantsEvent, &captures)

	checks, runs := gateEvery(launches, gateCheckScript, ""), gateEvery(launches, gateProofScript, gateRun)
	discoveries, proofs := gateEvery(launches, gateProofScript, gateDiscover), gateEvery(launches, gateProofScript, "")

	limit := facts && len(checks) > 0 && (gates <= 0 || len(checks) == gates) &&
		!slices.ContainsFunc(checks, func(l gateLaunch) bool { return !l.Holder || l.Limit != gateLimitSeconds })
	// A named project proof inherits the check limit. Accepted claims
	// instead carry the limit declared by their evidence item.
	named := false
	for _, run := range runs {
		if run.Recipe == "greeting" {
			named = true
			limit = limit && run.Limit == gateLimitSeconds
		}
	}
	limit = limit && named
	admission := facts && len(runs) > 0 && captured && len(captures) == 3 &&
		!slices.ContainsFunc(captures, gateSize.unadmitted) &&
		!slices.ContainsFunc(runs, func(l gateLaunch) bool { return !l.Holder || !l.Granted || l.Reserved }) &&
		!slices.ContainsFunc(checks, func(l gateLaunch) bool { return !l.Granted || l.Reserved })
	environment := facts && len(discoveries) > 0 && len(runs) > 0 &&
		!slices.ContainsFunc(proofs, func(l gateLaunch) bool { return !l.Reviewed }) &&
		!slices.ContainsFunc(checks, func(l gateLaunch) bool { return l.Reviewed })
	sizedAs := func(s gateSize) bool {
		return s.Cores != nil && *s.Cores == gateCores && s.Memory != nil &&
			*s.Memory == gateNodeMemory
	}
	size := sized && len(sizes) > 0 && (gates <= 0 || len(sizes) == gates) &&
		!slices.ContainsFunc(sizes, func(s gateSize) bool { return s.unadmitted() || !sizedAs(s) })

	return []journeys.Check{
		{Name: gateLimitCheck, Pass: limit},
		{Name: gateAdmissionCheck, Pass: admission},
		{Name: gateEnvironmentCheck, Pass: environment},
		{Name: gateSizeCheck, Pass: size},
	}
}

// gateRead decodes into v the Data of the observer's one event named name, and reports whether that event exists
// exactly once, is an ok end Command and its Data decodes. A participant's event of the same name is not the
// observer's and counts for nothing.
func gateRead(events []journeys.Event, name string, v any) bool {
	var observed []journeys.Event
	for _, e := range events {
		if e.Source == "observer" && e.Name == name {
			observed = append(observed, e)
		}
	}
	if len(observed) != 1 {
		return false
	}
	e := observed[0]
	return e.Kind == journeys.Command && e.Phase == "end" && e.Outcome == "ok" && json.Unmarshal(e.Data, v) == nil
}

// gateEvery returns the launches of script, with action when it is not empty, or every action of script when it is.
// gateChecks matches scripts/check by script alone, so the package and changed-package gates share one policy.
func gateEvery(launches []gateLaunch, script, action string) []gateLaunch {
	var matched []gateLaunch
	for _, l := range launches {
		if l.Script == script && (action == "" || l.Action == action) {
			matched = append(matched, l)
		}
	}
	return matched
}

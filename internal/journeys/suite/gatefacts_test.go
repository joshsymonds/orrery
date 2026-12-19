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
	"github.com/joshsymonds/orrery/internal/journeys/workflow"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// R5's gate facts, observed where the delivery's processes actually started and never from a participant's report, a
// prompt or the store:
//
//   - gateFactsEvent end: Command from "observer", once, after rt.verifyDelivery. Data is []gateLaunch as JSON, one per
//     trace that the project's scripts/check and scripts/proof wrote under $HOME/journey-effects as they started. Each is
//     reduced to the facts gateLaunch names; no other argv, directory or environment value is kept.
//   - gateSizesEvent end: Command from "observer", once, recorded by gateSizes inside a live step turn. Data is
//     []gateSize as JSON: the runs of the TestGreeting capture as the product's command_metrics answers them to that
//     step's session.
//
// Either event with Outcome failed carries no Data, and its check fails closed.
const (
	gateFactsEvent = "gate-facts"
	gateSizesEvent = "gate-sizes"
)

// The checks gateChecks reports, in gateRequired's order.
const (
	gateLimitCheck       = "gate-limit"
	gateAdmissionCheck   = "proof-admission"
	gateEnvironmentCheck = "proof-environment"
	gateSizeCheck        = "proof-size"
)

// What the delivery pins: the check gate's limit in the project's .orrery/project.toml, the size the scripted gatherer
// submits with evidence_capture (delivery_test.go's turn.capture), the variable scripts/command-env exports and the
// effects file it lives in.
const (
	gateLimitSeconds = 437
	gateCores        = 3.0
	gateMemory       = int64(800000000)
	gateReviewedEnv  = "GREETING_COMMAND_ENV=reviewed"
	gateEffects      = "/work/home/journey-effects"
)

// The traced scripts and the scripts/proof actions gateChecks judges.
const (
	gateCheckScript = "scripts/check"
	gateProofScript = "scripts/proof"
	gateDiscover    = "discover"
	gateRun         = "run"
)

// gateCaptureArgv is the TestGreeting capture the workflow's task names (workflow.Planner) and the gatherer submits.
func gateCaptureArgv() []string {
	return []string{"/usr/bin/env", "go", "test", "-count=1", "-v", "-run", "^" + workflow.TestName + "$", "."}
}

// gateLaunch is one traced start of scripts/check or scripts/proof.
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

// gateSize is one run of the TestGreeting capture as command_metrics answers it: its kind, whether it held a grant,
// whether the grant received a ruling, and the size submitted for it. Ordinary grants also have attempt IDs.
type gateSize struct {
	Kind    string   `json:"kind"`
	Granted bool     `json:"granted"`
	Ruled   bool     `json:"ruled"`
	Cores   *float64 `json:"cores,omitempty"`
	Memory  *int64   `json:"memory,omitempty"`
}

// errGateTrace is a trace that is not what scripts/record-effect.sh writes.
var errGateTrace = errors.New("gate facts: malformed trace")

// gateFacts records the gate facts the delivery's traces hold, once every participant is done and the release is
// verified. It reads only the private world's effect traces.
func gateFacts(ctx context.Context, _ *runtime, rec journeys.Recorder) error {
	e := gateObserved(gateFactsEvent)
	launches, err := gateLaunches(gateEffects)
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
	return err
}

// gateSizes records how the product admitted the TestGreeting capture: t's session, while its step turn runs, asks the
// session's own command_metrics, through the step's `orrery tool` with its actual caller and permissions, for the
// capture's runs in rt's project. Signal reads answer only a running step turn, so this cannot run after the delivery
// ends.
func gateSizes(ctx context.Context, rt *runtime, rec journeys.Recorder, t *turn) error {
	e := gateObserved(gateSizesEvent)
	err := ctx.Err()
	var sizes []gateSize
	if err == nil {
		sizes, err = gateMetrics(t, rt.Repo, gateCaptureArgv())
	}
	if err == nil {
		e.Data, err = json.Marshal(sizes)
	}
	if err == nil {
		e.Outcome = "ok"
	}
	rec.Emit(e)
	return err
}

// gateObserved is the observer's failed end of name, which its caller marks ok once it holds the facts.
func gateObserved(name string) journeys.Event {
	return journeys.Event{Source: "observer", Kind: journeys.Command, Name: name, Phase: "end", Outcome: "failed"}
}

// gateMetrics runs the step's /bin/orrery tool command_metrics in t for the capture's runs in repo.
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
	sizes := make([]gateSize, 0, len(res.GetRuns()))
	for _, run := range res.GetRuns() {
		s := gateSize{Kind: run.GetKind(), Granted: run.GetGrant() != "", Ruled: run.GetLastRuling() != nil}
		// A project gate supplies resource floors, not a caller estimate.
		// Read the actual sized request for a node check. Gatherers still
		// have to provide their own submitted estimate.
		submitted := run.GetFeedback().GetSubmitted()
		if run.GetKind() == string(grants.KindNodeCheck) && slices.Equal(argv, []string{gateCheckScript}) {
			submitted = run.GetFeedback().GetProvenance().GetSizing()
		}
		if submitted != nil {
			s.Cores, s.Memory = submitted.CpuCores, submitted.RamBytes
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

// gateChecks judges the gate facts among a delivery's events. The facts count only as exactly one ok gateFactsEvent
// and one ok gateSizesEvent, each an end Command from "observer" whose Data decodes; otherwise the checks they feed
// fail.
//
//   - gateLimitCheck: at least one scripts/check launch, and every one ran under a holder with Limit gateLimitSeconds.
//   - gateAdmissionCheck: at least one scripts/proof run launch; every such launch has Holder and Granted, every
//     scripts/check launch has Granted, and none of either is Reserved.
//   - gateEnvironmentCheck: at least one scripts/proof discover and one run launch; every scripts/proof launch is
//     Reviewed and no scripts/check launch is, so the environment comes from the pinned wrapper and not the world.
//   - gateSizeCheck: every answered run is Granted and none is Warden, and at least one is a grants.KindCapture run
//     submitted at exactly gateCores and gateMemory. Engine-started reproductions may submit no size of their own.
func gateChecks(events []journeys.Event) []journeys.Check {
	return gateChecksFor(events, string(grants.KindCapture), gateMemory, false)
}

func ordinaryGateChecks(events []journeys.Event) []journeys.Check {
	return gateChecksFor(events, string(grants.KindNodeCheck), 768<<20, false)
}

func movementGateChecks(events []journeys.Event) []journeys.Check {
	return gateChecksFor(events, string(grants.KindNodeCheck), 768<<20, true)
}

func gateChecksFor(events []journeys.Event, kind string, memory int64, merge bool) []journeys.Check {
	var launches []gateLaunch
	var sizes []gateSize
	facts := gateRead(events, gateFactsEvent, &launches)
	sized := gateRead(events, gateSizesEvent, &sizes)

	checks, runs := gateEvery(launches, gateCheckScript, ""), gateEvery(launches, gateProofScript, gateRun)
	discoveries, proofs := gateEvery(launches, gateProofScript, gateDiscover), gateEvery(launches, gateProofScript, "")

	// The integrator issues an admitted command under the reviewed environment.
	// Its --limit is checked in mergeGateCommand. Only the node gate uses --gate-limit.
	nodes := checks
	if merge {
		nodes = slices.DeleteFunc(slices.Clone(checks), func(l gateLaunch) bool { return l.Reviewed })
	}
	limit := facts && len(nodes) > 0 && !slices.ContainsFunc(nodes, func(l gateLaunch) bool {
		return !l.Holder || l.Limit != gateLimitSeconds
	})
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
	admission := facts && len(runs) > 0 &&
		!slices.ContainsFunc(runs, func(l gateLaunch) bool { return !l.Holder || !l.Granted || l.Reserved }) &&
		!slices.ContainsFunc(checks, func(l gateLaunch) bool { return !l.Granted || l.Reserved })
	environment := facts && len(discoveries) > 0 && len(runs) > 0 &&
		!slices.ContainsFunc(proofs, func(l gateLaunch) bool { return !l.Reviewed }) &&
		((merge && len(checks) == 2 && len(nodes) == 1) || (!merge && !slices.ContainsFunc(checks, func(l gateLaunch) bool { return l.Reviewed })))
	size := sized &&
		!slices.ContainsFunc(sizes, func(s gateSize) bool { return !s.Granted || s.Ruled }) &&
		slices.ContainsFunc(sizes, func(s gateSize) bool {
			return s.Kind == kind && s.Cores != nil && *s.Cores == gateCores &&
				s.Memory != nil && *s.Memory == memory
		})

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
// scripts/check has no action, so its launches are matched by script alone.
func gateEvery(launches []gateLaunch, script, action string) []gateLaunch {
	var matched []gateLaunch
	for _, l := range launches {
		if l.Script == script && (action == "" || l.Action == action) {
			matched = append(matched, l)
		}
	}
	return matched
}

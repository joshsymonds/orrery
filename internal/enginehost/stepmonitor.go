package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/haikuprompt"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepMonitorSchema is the JSON schema the monitor's reply must match: one of the watch's four verdicts and a one-line
// account of what the step is doing now.
const stepMonitorSchema = `{
	"type": "object",
	"properties": {
		"verdict": {"type": "string", "enum": ["progressing", "long_command", "looping", "wedged"]},
		"doing": {"type": "string"}
	},
	"required": ["verdict", "doing"],
	"additionalProperties": false
}`

// stepMonitorDoingBytes is the longest doing line kept.
const stepMonitorDoingBytes = 200

// stepMonitorInstruction closes the monitor's input, after its tagged parts. It defines each verdict, says what each one
// makes the watch do, and asks for the doing line.
const stepMonitorInstruction = "A coding step has tripped a watch. Judge what it is doing from the recent events, " +
	"its earlier nudges, your earlier verdicts on it and the rounds it was sent back for failing its checks since it " +
	"last passed them: rounds that fail alike, however many commits they made, are no progress.\n" +
	"Verdicts, and what each makes the watch do:\n" +
	"- " + watchVerdictProgressing + ": real progress since the last check. The step carries on.\n" +
	"- " + watchVerdictLongCommand + ": waiting on one long command still plausibly working, such as tests or a build. " +
	"The step carries on, and a tool call that tripped the watch is asked about again after 5 more minutes.\n" +
	"- " + watchVerdictLooping + ": repeating actions without progress.\n" +
	"- " + watchVerdictWedged + ": stuck, no sign of recovery.\n" +
	"A looping or wedged verdict nudges the step: its turn is interrupted, and it is told your doing line and to " +
	"continue or return. When a nudge has landed and no verdict since has said the step carries on, as earlier_nudges " +
	"says, a looping or wedged verdict ends the step instead.\n" +
	"Also give doing: one line under 100 characters saying what the step is doing now."

// errStepMonitorVerdict reports a monitor reply whose verdict is not one of the four.
var errStepMonitorVerdict = errors.New("enginehost: monitor verdict is not one of the four")

// errStepMonitorDoing reports a monitor reply with no doing line after trimming.
var errStepMonitorDoing = errors.New("enginehost: monitor doing line is empty")

// stepMonitorNoWorktree is the work part of a step with no worktree, which a read-only step has.
const stepMonitorNoWorktree = "The step has no worktree."

// stepMonitorNoRulings is the rulings part of a step whose escalation gives no rulings, or has no escalation.
const stepMonitorNoRulings = "No rulings have been given on this step's task."

// stepMonitorParts is the material of one monitor call, a text per part: why is the trip's sentence, wall the step's
// wall time since it started, work its commits and diff stat since its start, nudges its earlier nudges with what a
// looping or wedged verdict does now, verdicts the monitor's earlier verdicts on it, tools its long main-conversation
// tool calls, rulings the rulings on its task, rounds the rounds sent back since it last passed its checks, and recent
// its recent events.
type stepMonitorParts struct {
	why, wall, work, nudges, verdicts, tools, rulings, rounds, recent string
}

// stepMonitorInput builds the monitor's stdin from its parts, each under its tag in the order stepMonitorParts lists them.
func stepMonitorInput(parts stepMonitorParts) string {
	return haikuprompt.Input(stepMonitorInstruction,
		haikuprompt.Part{Tag: "why", Text: parts.why},
		haikuprompt.Part{Tag: "wall_time", Text: parts.wall},
		haikuprompt.Part{Tag: "work_since_start", Text: parts.work},
		haikuprompt.Part{Tag: "earlier_nudges", Text: parts.nudges},
		haikuprompt.Part{Tag: "earlier_verdicts", Text: parts.verdicts},
		haikuprompt.Part{Tag: "long_tool_calls", Text: parts.tools},
		haikuprompt.Part{Tag: "rulings", Text: parts.rulings},
		haikuprompt.Part{Tag: "rounds", Text: parts.rounds},
		haikuprompt.Part{Tag: "recent_events", Text: parts.recent},
	)
}

// stepMonitorWork renders the commits a step made since the commit it started at, oldest first, and the diff stat from
// that commit to its worktree, uncommitted changes included. Both are read with git in dir on host. A git error is
// the text of its line, and does not fail the call.
func stepMonitorWork(ctx context.Context, host hostexec.Host, dir, start string) string {
	commits, err := stepGit(
		ctx, host, dir, "--no-optional-locks", "log", "--reverse", "--oneline", "--no-decorate", start+"..HEAD",
	)
	if err != nil {
		return "The commits since the step started could not be read: " + err.Error()
	}
	stat, err := stepGit(ctx, host, dir, "--no-optional-locks", "diff", "--stat", start)
	if err != nil {
		return "The diff stat since the step started could not be read: " + err.Error()
	}
	var out strings.Builder
	if commits == "" {
		out.WriteString("No commits since the step started.")
	} else {
		fmt.Fprintf(&out, "%d commits since the step started, oldest first:\n%s",
			strings.Count(commits, "\n")+1, commits)
	}
	out.WriteString("\n")
	if stat == "" {
		out.WriteString("No tracked changes since the step started.")
	} else {
		out.WriteString("Diff stat since the step started, uncommitted changes included:\n" + stat)
	}
	return out.String()
}

// stepMonitorRulings renders the rulings escalation gives for the step, one per line. A nil escalation, and one that gives
// none, have the line that says so. A call that fails is the text of the line, and does not fail the monitor call.
func stepMonitorRulings(ctx context.Context, escalation func(ctx context.Context) (StepEscalation, error)) string {
	if escalation == nil {
		return stepMonitorNoRulings
	}
	given, err := escalation(ctx)
	if err != nil {
		return "The rulings on this step's task could not be read: " + err.Error()
	}
	if len(given.Rulings) == 0 {
		return stepMonitorNoRulings
	}
	return strings.Join(given.Rulings, "\n")
}

// stepMonitorRounds renders the rounds a step was sent back for since it last passed its checks, oldest first: each
// round's number and the lines its failed checks were compared by. A step with none has one line that says so.
func stepMonitorRounds(failures []store.StepLoopFailure) string {
	if len(failures) == 0 {
		return "No round has been sent back since the step last passed its checks."
	}
	var out strings.Builder
	for i, failure := range failures {
		if i > 0 {
			out.WriteByte('\n')
		}
		fmt.Fprintf(&out, "round %d failed: %s", failure.Round, strings.Join(failure.Lines, "; "))
	}
	return out.String()
}

// parseStepMonitor reads the monitor's reply. It returns the verdict and the doing line, trimmed, reduced to its first
// line, and cut to stepMonitorDoingBytes at a rune boundary. It fails when the reply is not JSON, its verdict is not
// one of the four, or its doing line is blank.
func parseStepMonitor(raw json.RawMessage) (verdict, doing string, err error) {
	var reply struct {
		Verdict string `json:"verdict"`
		Doing   string `json:"doing"`
	}
	err = json.Unmarshal(raw, &reply)
	if err != nil {
		return "", "", fmt.Errorf("enginehost: monitor reply is not JSON: %w", err)
	}
	verdicts := []string{watchVerdictProgressing, watchVerdictLongCommand, watchVerdictLooping, watchVerdictWedged}
	if !slices.Contains(verdicts, reply.Verdict) {
		return "", "", fmt.Errorf("%w: %q", errStepMonitorVerdict, reply.Verdict)
	}
	doing = strings.TrimSpace(reply.Doing)
	if i := strings.IndexByte(doing, '\n'); i >= 0 {
		doing = strings.TrimSpace(doing[:i])
	}
	if doing == "" {
		return "", "", errStepMonitorDoing
	}
	if len(doing) > stepMonitorDoingBytes {
		n := stepMonitorDoingBytes
		for n > 0 && !utf8.RuneStart(doing[n]) {
			n--
		}
		doing = doing[:n]
	}
	return reply.Verdict, doing, nil
}

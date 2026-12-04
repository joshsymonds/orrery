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

// stepMonitorSchema is the JSON schema the monitor's reply must match for a step not offered escalate: one of the
// watch's four verdicts and a one-line account of what the step is doing now. stepMonitorSchemaEscalate is the schema
// of a step offered escalate, and stepMonitorSchemaFor picks between them.
const stepMonitorSchema = `{
	"type": "object",
	"properties": {
		"verdict": {"type": "string", "enum": ["progressing", "long_command", "looping", "wedged"]},
		"doing": {"type": "string"}
	},
	"required": ["verdict", "doing"],
	"additionalProperties": false
}`

// stepMonitorSchemaEscalate is stepMonitorSchema for a step offered escalate: its verdict enum adds escalate.
const stepMonitorSchemaEscalate = `{
	"type": "object",
	"properties": {
		"verdict": {"type": "string", "enum": ["progressing", "long_command", "looping", "wedged", "escalate"]},
		"doing": {"type": "string"}
	},
	"required": ["verdict", "doing"],
	"additionalProperties": false
}`

// stepMonitorSchemaFor returns the schema the monitor's reply must match: stepMonitorSchemaEscalate for a step offered
// escalate, and stepMonitorSchema for any other.
func stepMonitorSchemaFor(offered bool) string {
	if offered {
		return stepMonitorSchemaEscalate
	}
	return stepMonitorSchema
}

// stepMonitorDoingBytes is the longest doing line kept.
const stepMonitorDoingBytes = 200

// stepMonitorOpen opens the monitor's instruction, which closes its input after its tagged parts. It says what the
// watch judges from, and defines each verdict a step not offered escalate can get and what each makes the watch do.
const stepMonitorOpen = "A coding step has tripped a watch. Judge what it is doing from the recent events, " +
	"its earlier nudges, your earlier verdicts on it and the rounds it was sent back for failing its checks since it " +
	"last passed them: rounds that fail alike, however many commits they made, are no progress.\n" +
	"Verdicts, and what each makes the watch do:\n" +
	"- " + watchVerdictProgressing + ": real progress since the last check. The step carries on.\n" +
	"- " + watchVerdictLongCommand + ": waiting on one long command still plausibly working, such as tests or a build. " +
	"The step carries on, and a tool call that tripped the watch is asked about again after 5 more minutes.\n" +
	"- " + watchVerdictLooping + ": repeating actions without progress.\n" +
	"- " + watchVerdictWedged + ": stuck, no sign of recovery.\n"

// stepMonitorNudgeText says what a looping or wedged verdict does, after the verdicts.
const stepMonitorNudgeText = "A looping or wedged verdict nudges the step: its turn is interrupted, and it is told " +
	"your doing line and to continue or return. When a nudge has landed and no verdict since has said the step carries " +
	"on, as earlier_nudges says, a looping or wedged verdict ends the step instead.\n"

// stepMonitorDoingAsk asks for the doing line, which closes the instruction.
const stepMonitorDoingAsk = "Also give doing: one line under 100 characters saying what the step is doing now."

// stepMonitorInstruction closes the input of a step not offered escalate.
const stepMonitorInstruction = stepMonitorOpen + stepMonitorNudgeText + stepMonitorDoingAsk

// stepMonitorEscalateBullet is the escalate verdict's line among the verdicts of a step offered it.
const stepMonitorEscalateBullet = "- " + watchVerdictEscalate + ": the step stops at once and is handed to its " +
	"orchestrator with this evidence. Give it only as the paragraph after the nudges says.\n"

// stepMonitorEscalatePolicy says when a step offered escalate is given it: churn and a long command are usually wrong
// for an implementer, unless a ruling in rulings shows the orchestrator ruled that command normal.
const stepMonitorEscalatePolicy = "For this implementer step, churn and a command running over a few minutes are " +
	"usually wrong, unless a ruling in rulings shows the orchestrator ruled that command normal. Churn is no commits " +
	"for a long stretch, rewriting or restating the same work, or rerunning the same failing or hanging tests. In those " +
	"cases give escalate, with no nudge first: the orchestrator decides what the step does next.\n"

// stepMonitorInstructionEscalate closes the input of a step offered escalate: its verdicts name escalate, and it says
// when to give it.
const stepMonitorInstructionEscalate = stepMonitorOpen + stepMonitorEscalateBullet + stepMonitorNudgeText +
	stepMonitorEscalatePolicy + stepMonitorDoingAsk

// stepMonitorInstructionFor returns the instruction that closes the monitor's input for a step offered escalate or not.
func stepMonitorInstructionFor(offered bool) string {
	if offered {
		return stepMonitorInstructionEscalate
	}
	return stepMonitorInstruction
}

// errStepMonitorVerdict reports a monitor reply whose verdict is not one of the verdicts its step is offered.
var errStepMonitorVerdict = errors.New("enginehost: monitor verdict is not one of the verdicts the step is offered")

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

	// offered is whether the step is offered escalate, which picks the instruction that closes the input.
	offered bool
}

// tagged returns the parts in the order stepMonitorParts lists them, each under its tag.
func (p stepMonitorParts) tagged() []haikuprompt.Part {
	return []haikuprompt.Part{
		{Tag: "why", Text: p.why},
		{Tag: "wall_time", Text: p.wall},
		{Tag: "work_since_start", Text: p.work},
		{Tag: "earlier_nudges", Text: p.nudges},
		{Tag: "earlier_verdicts", Text: p.verdicts},
		{Tag: "long_tool_calls", Text: p.tools},
		{Tag: "rulings", Text: p.rulings},
		{Tag: "rounds", Text: p.rounds},
		{Tag: "recent_events", Text: p.recent},
	}
}

// stepMonitorInput builds the monitor's stdin from its parts, each under its tag in the order stepMonitorParts lists
// them, then the instruction for a step offered escalate or not.
func stepMonitorInput(parts stepMonitorParts) string {
	return haikuprompt.Input(stepMonitorInstructionFor(parts.offered), parts.tagged()...)
}

// stepMonitorEvidence returns the tagged parts of the monitor's input without its instruction, laid out as haikuprompt
// lays them out. It is the watch evidence an escalate ends its step with.
func stepMonitorEvidence(parts stepMonitorParts) string {
	var out strings.Builder
	for _, part := range parts.tagged() {
		fmt.Fprintf(&out, "<%s>\n%s\n</%s>\n\n", part.Tag, strings.TrimRight(part.Text, "\n"), part.Tag)
	}
	return strings.TrimRight(out.String(), "\n")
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

// stepMonitorEscalationOf asks escalation for the step's escalation. It returns whether the step is offered escalate
// and the rulings escalation gives for it, one per line. A nil escalation, and one that gives none, have the line that
// says so. A call that fails is offered nothing, and the text of the rulings line, and does not fail the monitor call.
func stepMonitorEscalationOf(
	ctx context.Context, escalation func(ctx context.Context) (StepEscalation, error),
) (offered bool, rulings string) {
	if escalation == nil {
		return false, stepMonitorNoRulings
	}
	given, err := escalation(ctx)
	if err != nil {
		return false, "The rulings on this step's task could not be read: " + err.Error()
	}
	if len(given.Rulings) == 0 {
		return given.Offered, stepMonitorNoRulings
	}
	return given.Offered, strings.Join(given.Rulings, "\n")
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
// one of the verdicts its step is offered (escalate only when offered), or its doing line is blank.
func parseStepMonitor(raw json.RawMessage, offered bool) (verdict, doing string, err error) {
	var reply struct {
		Verdict string `json:"verdict"`
		Doing   string `json:"doing"`
	}
	err = json.Unmarshal(raw, &reply)
	if err != nil {
		return "", "", fmt.Errorf("enginehost: monitor reply is not JSON: %w", err)
	}
	verdicts := []string{watchVerdictProgressing, watchVerdictLongCommand, watchVerdictLooping, watchVerdictWedged}
	if offered {
		verdicts = append(verdicts, watchVerdictEscalate)
	}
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
